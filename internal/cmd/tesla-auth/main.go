// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Command tesla-auth connects the owner's Tesla account to Jevons, once, on
// the Mac. It runs a page on loopback (http://localhost:8787/) and then works
// through the steps by itself, showing each on that page and as a macOS
// notification:
//
//  1. The owner opens the page and signs in with Tesla. The callback stores
//     the refresh token in the login keychain.
//  2. It lists the account's cars through the Fleet API, stores their VINs
//     in the keychain (com.marcelocantos.issuepipe.tesla / vins), stages the
//     issuepipe secrets with tesla-secrets and applies them with
//     `fly secrets deploy`, so issuepipe accepts those cars.
//  3. It checks every few minutes until each car has paired the app's
//     virtual key (https://tesla.com/_ak/<domain>, opened in the Tesla app).
//  4. For each paired car it sends the telemetry config through a
//     tesla-http-proxy it starts on loopback (the proxy signs with the
//     private key in the keychain), then reads the config back until Tesla
//     says the car has it.
//
// Two further modes ask Tesla about the cars' config and exit. -status prints
// what Tesla says of each car, reading only. -reconcile sends the config again
// to each online, paired car that has not taken it (status.go, reconcile.go);
// the Jevons service runs it while a car is connected.
//
// No secret and no VIN is printed, logged or shown: VINs appear only as a
// count. The page and the log say what step it is on.
//
// Hardening (security review of cb9ac11a7):
//   - Read-only scopes: vehicle_device_data and vehicle_location. No command
//     scope until a feature needs one.
//   - Every handler checks the Host header (DNS rebinding). /start only
//     answers a browser navigation that came from this page or was typed in
//     (Sec-Fetch-Site same-origin or none), and neither /start nor the
//     callback answers once signed in.
//   - OAuth state is compared in constant time and consumed atomically; PKCE
//     (S256) binds the code to this process, so a code obtained by someone
//     else cannot be exchanged here.
//   - The helper exits after "Done" or "Stopped" (code 0 or 1), so the page
//     and its listeners do not outlive the job. A failed listen is fatal.
//
// Under launchd it is started on demand, and at login:
//
//	launchctl kickstart gui/$(id -u)/com.marcelocantos.tesla-auth
//
// A start resumes where the last one ended (see resume), so a stop, a reboot
// or a timeout costs no second sign-in. The progress file records "staged"
// (issuepipe has the cars) and "done"; delete it to start over.
//
// Keychain items it reads or writes (service / account):
//
//	com.canticode.jevons.tesla        / client-id, client-secret   (read)
//	com.canticode.jevons.tesla        / oauth-refresh              (written, rotated)
//	com.marcelocantos.issuepipe.tesla / vins                       (written)
//	com.tesla.auth                    / vehicleCommandKey.<key>    (read by tesla-http-proxy)
package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"html"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	jevonsService    = "com.canticode.jevons.tesla"
	issuepipeService = "com.marcelocantos.issuepipe.tesla"
	security         = "/usr/bin/security"
	authorizeURL     = "https://auth.tesla.com/oauth2/v3/authorize"
	tokenURL         = "https://fleet-auth.prd.vn.cloud.tesla.com/oauth2/v3/token"
	// The Fleet API base for North America and Asia-Pacific (Australia).
	defaultAudience = "https://fleet-api.prd.na.vn.cloud.tesla.com"
	// Read-only until a feature needs commands (security review F1.1).
	scopes       = "openid offline_access vehicle_device_data vehicle_location"
	listenPort   = "8787"
	callbackPath = "/tesla/callback"
	proxyPort    = "4444"
	pairPoll     = 3 * time.Minute
	// pairDeadline is how long the helper waits for the cars to pair before
	// it stops and says how to resume; the page and its listeners do not
	// stay up indefinitely.
	pairDeadline = 24 * time.Hour
	// signInDeadline is how long the helper waits for the owner to sign in.
	signInDeadline = 24 * time.Hour
	// startCommand starts the helper again; its messages quote it.
	startCommand = "launchctl kickstart gui/$(id -u)/com.marcelocantos.tesla-auth"
	staged       = "staged"
	finished     = "done"
	syncPoll     = 1 * time.Minute
	// Tesla's config expiry; renew before then (tesla-auth -configure).
	configLifetime = 300 * 24 * time.Hour
	// How long the page stays up after "Done" or "Stopped" so the owner's
	// open tab (it reloads every 15 s) shows the outcome before the helper exits.
	exitLinger      = 20 * time.Second
	httpTimeout     = 30 * time.Second
	keychainTimeout = 30 * time.Second
)

var vinPattern = regexp.MustCompile(`^[A-HJ-NPR-Z0-9]{17}$`)

type helper struct {
	audience    string
	domain      string
	issuepipe   string // issuepipe checkout: deploy/ files and tools/tesla-secrets
	flyApp      string
	keyName     string
	proxyBinary string
	secrets     string // issuepipe's tools/tesla-secrets, built
	fly         string // flyctl by absolute path; empty means findFly
	pkce        bool
	// supervised says a supervisor (launchd KeepAlive on a non-zero exit)
	// restarts the helper when it dies: a deliberate ending (Done, Stopped,
	// no sign-in in time) then exits 0, so only a kill or a crash restarts it.
	supervised bool
	// progress is the file that records how far setup got: "staged" or "done".
	progress string

	mu       sync.Mutex
	state    string // the OAuth state of the sign-in in progress
	verifier string // its PKCE code verifier
	steps    []string
	done     bool
	failed   string
	access   string
	accessAt time.Time
	vins     []string
	signedIn chan struct{}
	once     sync.Once
}

func main() { os.Exit(realMain()) }

func realMain() int {
	h := &helper{signedIn: make(chan struct{})}
	flag.StringVar(&h.audience, "audience", defaultAudience, "Fleet API base URL for the owner's region")
	flag.StringVar(&h.domain, "domain", "issuepipe.fly.dev", "the app's registered domain: telemetry hostname and key pairing link")
	flag.StringVar(&h.issuepipe, "issuepipe", filepath.Join(os.Getenv("HOME"), "work/github.com/marcelocantos/issuepipe"), "issuepipe checkout (deploy/fleet-telemetry-config.json and deploy/tesla-telemetry-ca.pem)")
	flag.StringVar(&h.flyApp, "app", "issuepipe", "Fly app")
	flag.StringVar(&h.keyName, "key-name", "jevons-fleet", "tesla-keygen key name of the app's private key")
	flag.StringVar(&h.proxyBinary, "proxy", filepath.Join(os.Getenv("HOME"), ".local/bin/tesla-http-proxy"), "tesla-http-proxy")
	flag.StringVar(&h.secrets, "tesla-secrets", filepath.Join(os.Getenv("HOME"), ".local/bin/tesla-secrets"), "issuepipe's tesla-secrets, built")
	flag.StringVar(&h.fly, "fly", "", "flyctl, by absolute path (default: found on PATH or where it installs)")
	flag.BoolVar(&h.pkce, "pkce", true, "send a PKCE S256 challenge with the sign-in (Tesla's OAuth metadata lists S256)")
	flag.BoolVar(&h.supervised, "supervised", false, "run under a restart-on-failure supervisor: Done, Stopped and a sign-in timeout exit 0 so they are not restarted")
	flag.StringVar(&h.progress, "progress", filepath.Join(os.Getenv("HOME"), ".local/share/tesla-auth/progress"), "file recording how far setup got")
	configureOnly := flag.Bool("configure", false, "skip sign-in: use the stored refresh token and VINs, wait for pairing and send the telemetry config")
	statusOnly := flag.Bool("status", false, "read only: print what Tesla says of each car and its telemetry config, then exit")
	reconcileOnly := flag.Bool("reconcile", false, "send the telemetry config again to each online, paired car that has not taken it, print one JSON report, then exit")
	flag.Parse()

	if *statusOnly || *reconcileOnly {
		raw, err := loadSecret(issuepipeService, "vins")
		if err != nil {
			return h.die("no VINs in the keychain: %v", err)
		}
		if h.vins, err = parseVINs(raw); err != nil {
			return h.die("the VINs in the keychain are not usable: %v", err)
		}
		run := h.status
		if *reconcileOnly {
			run = h.reconcileTo
		}
		if err := run(os.Stdout); err != nil {
			return h.die("%v", err)
		}
		return 0
	}

	if *configureOnly {
		raw, err := loadSecret(issuepipeService, "vins")
		if err != nil {
			return h.die("no VINs in the keychain: %v", err)
		}
		vins, err := parseVINs(raw)
		if err != nil {
			return h.die("the VINs in the keychain are not usable: %v", err)
		}
		h.vins = vins
		close(h.signedIn)
		h.once.Do(func() {})
	}

	srv := &http.Server{Handler: h.handler(), ReadHeaderTimeout: 10 * time.Second}
	// "localhost" in the registered redirect URI may resolve to either
	// loopback address, so listen on both. A failed listen is fatal: a
	// process squatting on the other address could receive the callback.
	var lns []net.Listener
	for _, addr := range []string{"127.0.0.1:" + listenPort, "[::1]:" + listenPort} {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return h.die("cannot listen on %s: %v", addr, err)
		}
		lns = append(lns, ln)
	}
	// After the listen, so a caller's connection waits rather than fails, and
	// before serving, so the page never offers a sign-in that is not needed.
	if !*configureOnly {
		h.resume(func() error { _, err := h.bearer(); return err })
	}
	for _, ln := range lns {
		go func() { _ = srv.Serve(ln) }()
	}
	switch {
	case h.done:
		h.step("Setup is already finished on this Mac. There is nothing to sign in to.")
	case *configureOnly:
		h.step("Using the stored sign-in and %d car(s).", len(h.vins))
	case h.isSignedIn():
		h.step("Already signed in: carrying on without a new sign-in.")
	default:
		h.step("Waiting for the owner to sign in at http://localhost:%s/.", listenPort)
	}
	code := 0
	if h.done {
		// Nothing left to do: just show that.
	} else if err := h.waitSignIn(signInDeadline); err != nil {
		h.fail(err)
		code = 1
	} else if err := h.run(); err != nil {
		h.fail(err)
		code = 1
	}
	// Keep the page up briefly so the open tab shows the outcome, then exit:
	// the listeners and the sign-in endpoints do not outlive the job. The
	// outcome stays in the log (every step is logged).
	time.Sleep(exitLinger)
	return h.endCode(code)
}

// resume picks up where an earlier run ended. refresh exchanges the stored
// refresh token. A finished setup stays finished; a token Tesla accepts, or
// that cannot be checked because the network is down, counts as signed in (the
// pairing loop retries); no token, or a rejected one, means signing in.
func (h *helper) resume(refresh func() error) {
	raw, _ := os.ReadFile(h.progress)
	progress := strings.TrimSpace(string(raw))
	if progress == finished {
		h.done = true
	} else {
		var offline *url.Error
		if err := refresh(); err != nil && !errors.As(err, &offline) {
			return
		}
		// Cars are reused only once issuepipe has them; otherwise run looks
		// them up again and stages them.
		if progress == staged {
			if list, err := loadSecret(issuepipeService, "vins"); err == nil {
				h.vins, _ = parseVINs(list)
			}
		}
	}
	h.once.Do(func() { close(h.signedIn) })
}

// record saves how far setup got. A failure only costs repeated work later.
func (h *helper) record(progress string) {
	if err := os.WriteFile(h.progress, []byte(progress+"\n"), 0o600); err != nil {
		h.step("Could not record progress: %v", err)
	}
}

// endCode is the exit status for an ending the helper chose.
func (h *helper) endCode(code int) int {
	if h.supervised {
		return 0
	}
	return code
}

// waitSignIn blocks until the owner has signed in, or d passes. A helper
// nobody signs in to must not hold its listeners open forever.
func (h *helper) waitSignIn(d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-h.signedIn:
		return nil
	case <-t.C:
		return fmt.Errorf("nobody signed in within %s, so the helper stopped; when you are ready to sign in, start it again: %s", d, startCommand)
	}
}

// die reports a startup failure on the log and as a notification, and
// returns the exit code.
func (h *helper) die(format string, args ...any) int {
	msg := fmt.Sprintf(format, args...)
	log.Printf("tesla-auth: STOPPED: %s", msg)
	h.notify("Tesla setup could not start: see the job log")
	return 1
}

// handler is the page, /start and the callback behind the Host check.
func (h *helper) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", h.page)
	mux.HandleFunc("/start", h.start)
	mux.HandleFunc(callbackPath, h.callback)
	return guard(mux)
}

// allowedHosts are the only Host values answered. The registered redirect
// URI is http://localhost:8787, and the page is reached by any of the three
// loopback spellings; anything else is DNS rebinding or a stray client.
var allowedHosts = map[string]bool{
	"localhost:" + listenPort: true,
	"127.0.0.1:" + listenPort: true,
	"[::1]:" + listenPort:     true,
}

func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowedHosts[strings.ToLower(r.Host)] {
			http.Error(w, "Unexpected Host.", http.StatusMisdirectedRequest)
			return
		}
		hd := w.Header()
		hd.Set("X-Frame-Options", "DENY")
		hd.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
		hd.Set("Referrer-Policy", "no-referrer")
		hd.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// parseVINs validates a stored comma-separated list: every entry must be a
// well-formed VIN, and there must be at least one.
func parseVINs(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, errors.New("the list is empty")
	}
	var vins []string
	seen := map[string]bool{}
	for _, v := range strings.Split(raw, ",") {
		v = strings.ToUpper(strings.TrimSpace(v))
		if !vinPattern.MatchString(v) {
			return nil, errors.New("an entry is not a VIN")
		}
		if !seen[v] {
			seen[v] = true
			vins = append(vins, v)
		}
	}
	sort.Strings(vins)
	return vins, nil
}

// run is everything after the sign-in.
func (h *helper) run() error {
	if len(h.vins) == 0 {
		if err := h.findCars(); err != nil {
			return err
		}
	}
	configured := map[string]bool{}
	deadline := time.Now().Add(pairDeadline)
	for len(configured) < len(h.vins) {
		if time.Now().After(deadline) {
			return fmt.Errorf("%d of %d car(s) have not paired the key after %s; pair them, then start the helper again (no new sign-in): %s", len(h.vins)-len(configured), len(h.vins), pairDeadline, startCommand)
		}
		paired, err := h.pairedVINs()
		if err != nil {
			h.step("Pairing check failed (will retry): %v", err)
		}
		var fresh []string
		for _, v := range paired {
			if !configured[v] {
				fresh = append(fresh, v)
			}
		}
		if len(fresh) > 0 {
			h.step("%d car(s) paired the key. Sending the telemetry config.", len(fresh))
			if err := h.configure(fresh); err != nil {
				h.step("Telemetry config failed (will retry): %v", err)
			} else {
				for _, v := range fresh {
					configured[v] = true
				}
				h.step("Telemetry config accepted for %d of %d car(s).", len(configured), len(h.vins))
				h.notify(fmt.Sprintf("Telemetry configured for %d of %d car(s)", len(configured), len(h.vins)))
			}
		}
		if len(configured) == len(h.vins) {
			break
		}
		time.Sleep(pairPoll)
	}
	synced := h.waitSynced()
	h.mu.Lock()
	h.done = true
	h.mu.Unlock()
	h.record(finished)
	if synced {
		h.step("Done. Every car has the telemetry config. Next: Jevons reads the feed once tesla_pipe is set in jevons.json.")
		h.notify("Tesla setup done: every car streams to issuepipe")
	} else {
		h.step("Done, but not every car has synced the telemetry config yet; a sleeping car takes it when it next wakes. Next: Jevons reads the feed once tesla_pipe is set in jevons.json.")
		h.notify("Tesla setup done; a sleeping car has yet to sync")
	}
	return nil
}

func (h *helper) step(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	log.Printf("tesla-auth: %s", msg)
	h.mu.Lock()
	h.steps = append(h.steps, time.Now().Format("15:04:05")+"  "+msg)
	h.mu.Unlock()
}

func (h *helper) fail(err error) {
	h.step("STOPPED: %v", err)
	h.mu.Lock()
	h.failed = err.Error()
	h.mu.Unlock()
	h.notify("Tesla setup stopped: " + notifyReason(err))
}

// notifyReason is a failure's reason for a notification: scrubbed and short.
func notifyReason(err error) string {
	s := redact(err.Error())
	if r := []rune(s); len(r) > 160 {
		s = string(r[:160]) + "…"
	}
	return s
}

// notify shows a macOS notification. The text never holds a secret or VIN.
func (h *helper) notify(text string) {
	script := fmt.Sprintf("display notification %q with title %q", text, "Jevons · Tesla")
	_ = exec.Command("/usr/bin/osascript", "-e", script).Run()
}

func (h *helper) page(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	h.mu.Lock()
	steps := append([]string(nil), h.steps...)
	done, failed := h.done, h.failed
	h.mu.Unlock()
	var b strings.Builder
	b.WriteString(`<!doctype html><meta charset=utf-8>`)
	if !done && failed == "" {
		b.WriteString(`<meta http-equiv=refresh content=15>`)
	}
	b.WriteString(`<title>Jevons · Tesla</title>
<style>body{font:16px -apple-system,system-ui,sans-serif;max-width:46rem;margin:3rem auto;padding:0 1rem;line-height:1.5}
a.btn{display:inline-block;background:#171a20;color:#fff;padding:.7rem 1.2rem;border-radius:6px;text-decoration:none}
pre{background:#f4f4f4;padding:1rem;white-space:pre-wrap}.bad{color:#b00}.ok{color:#070}</style>
<h1>Connect your Tesla to Jevons</h1>`)
	if !h.isSignedIn() {
		b.WriteString(`<p><a class=btn href="/start">Sign in with Tesla</a></p>
<p>Tesla asks you to sign in and approve read-only access to vehicle information and location. No commands. You come back here afterwards.</p>`)
	}
	fmt.Fprintf(&b, `<p>Then pair the app's key with each car: open <a href="https://tesla.com/_ak/%[1]s">https://tesla.com/_ak/%[1]s</a> on the phone that has the Tesla app, once per car, and approve it in the car. This page moves on by itself (it reloads every 15 s).</p>`, html.EscapeString(h.domain))
	if failed != "" {
		fmt.Fprintf(&b, `<p class=bad>Stopped: %s</p>`, html.EscapeString(failed))
	}
	if done {
		b.WriteString(`<p class=ok>All done.</p>`)
	}
	b.WriteString("<h2>Progress</h2><pre>")
	for _, s := range steps {
		b.WriteString(html.EscapeString(s) + "\n")
	}
	b.WriteString("</pre>")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, b.String())
}

func (h *helper) start(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET only.", http.StatusMethodNotAllowed)
		return
	}
	if h.isSignedIn() {
		http.Error(w, "Already signed in. Nothing to do here.", http.StatusConflict)
		return
	}
	// Only a navigation the owner made: a click on this page (same-origin)
	// or a typed or bookmarked address (none). Another site sending the
	// browser here is cross-site, and is refused.
	if !ownerNavigation(r) {
		http.Error(w, "Open http://localhost:"+listenPort+"/ yourself and press the button.", http.StatusForbidden)
		return
	}
	clientID, err := loadSecret(jevonsService, "client-id")
	if err != nil {
		http.Error(w, "The app's client id is not in the login keychain.", http.StatusInternalServerError)
		return
	}
	state := randomToken(16)
	verifier := randomToken(32)
	h.mu.Lock()
	h.state, h.verifier = state, verifier
	h.mu.Unlock()
	q := url.Values{
		"response_type":            {"code"},
		"client_id":                {clientID},
		"redirect_uri":             {"http://localhost:" + listenPort + callbackPath},
		"scope":                    {scopes},
		"state":                    {state},
		"prompt_missing_scopes":    {"true"},
		"require_requested_scopes": {"true"},
		"locale":                   {"en-AU"},
	}
	if h.pkce {
		q.Set("code_challenge", pkceChallenge(verifier))
		q.Set("code_challenge_method", "S256")
	}
	http.Redirect(w, r, authorizeURL+"?"+q.Encode(), http.StatusFound)
}

// ownerNavigation reports whether r looks like a navigation the owner made
// on this page. A browser that sends Sec-Fetch-Site is believed: only
// same-origin (a click here) or none (a typed or bookmarked address) pass.
// A client that sends none (an older browser) passes only if the Host is
// loopback (the guard has checked that) and neither Origin nor Referer names
// anywhere else.
func ownerNavigation(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" {
		return site == "same-origin" || site == "none"
	}
	if !allowedHosts[strings.ToLower(r.Host)] {
		return false
	}
	for _, name := range []string{"Origin", "Referer"} {
		v := r.Header.Get(name)
		if v == "" {
			continue
		}
		u, err := url.Parse(v)
		if err != nil || u.Scheme != "http" || !allowedHosts[strings.ToLower(u.Host)] {
			return false
		}
	}
	return true
}

// randomToken is n random bytes, base64url without padding.
func randomToken(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		panic(err) // no entropy: nothing safe to do
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

// pkceChallenge is the S256 code challenge for a verifier (RFC 7636).
func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (h *helper) isSignedIn() bool {
	select {
	case <-h.signedIn:
		return true
	default:
		return false
	}
}

// takeState checks the callback's state against the sign-in in progress and,
// in the same critical section, consumes it (and its PKCE verifier), so two
// concurrent callbacks cannot both pass. A wrong state consumes nothing.
func (h *helper) takeState(got string) (verifier string, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.state == "" || subtle.ConstantTimeCompare([]byte(got), []byte(h.state)) != 1 {
		return "", false
	}
	verifier = h.verifier
	h.state, h.verifier = "", ""
	return verifier, true
}

func (h *helper) callback(w http.ResponseWriter, r *http.Request) {
	if h.isSignedIn() {
		http.Error(w, "Already signed in. Nothing to do here.", http.StatusConflict)
		return
	}
	q := r.URL.Query()
	verifier, ok := h.takeState(q.Get("state"))
	if !ok {
		http.Error(w, "This sign-in did not start here, or is stale. Start again at http://localhost:"+listenPort+"/", http.StatusBadRequest)
		return
	}
	if e := q.Get("error"); e != "" {
		h.step("Tesla returned %q instead of a sign-in.", scrub(e))
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	code := q.Get("code")
	if code == "" {
		h.step("The sign-in came back without a code. Start again from the page.")
		http.Error(w, "No code in the callback.", http.StatusBadRequest)
		return
	}
	clientID, err1 := loadSecret(jevonsService, "client-id")
	secret, err2 := loadSecret(jevonsService, "client-secret")
	if err := errors.Join(err1, err2); err != nil {
		h.step("Client credentials are not readable (%v). Fix the keychain and start again from the page.", err)
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {clientID},
		"client_secret": {secret},
		"code":          {code},
		"audience":      {h.audience},
		"redirect_uri":  {"http://localhost:" + listenPort + callbackPath},
	}
	if h.pkce && verifier != "" {
		form.Set("code_verifier", verifier)
	}
	if err := h.token(form); err != nil {
		h.step("Code exchange failed: %v. Start again from the page.", err)
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	h.step("Signed in. Refresh token saved in the login keychain (%s / oauth-refresh).", jevonsService)
	h.notify("Signed in to Tesla")
	h.once.Do(func() { close(h.signedIn) })
	http.Redirect(w, r, "/", http.StatusFound)
}

// token runs a token request and keeps the result: the access token in
// memory, the refresh token in the keychain (it is single use, so the new
// one is stored before anything else happens).
func (h *helper) token(form url.Values) error {
	resp, err := (&http.Client{Timeout: httpTimeout}).PostForm(tokenURL, form)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var out struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Error   string `json:"error"`
	}
	_ = json.Unmarshal(body, &out)
	if resp.StatusCode != http.StatusOK || out.Access == "" {
		return fmt.Errorf("token endpoint: HTTP %d %s", resp.StatusCode, scrub(out.Error))
	}
	if out.Refresh != "" {
		if err := store(jevonsService, "oauth-refresh", out.Refresh); err != nil {
			return fmt.Errorf("saving the refresh token: %w", err)
		}
	}
	h.mu.Lock()
	h.access, h.accessAt = out.Access, time.Now()
	h.mu.Unlock()
	return nil
}

// bearer returns a usable access token, refreshing it after six hours
// (Tesla's last eight).
func (h *helper) bearer() (string, error) {
	h.mu.Lock()
	tok, at := h.access, h.accessAt
	h.mu.Unlock()
	if tok != "" && time.Since(at) < 6*time.Hour {
		return tok, nil
	}
	clientID, err := loadSecret(jevonsService, "client-id")
	if err != nil {
		return "", err
	}
	refresh, err := loadSecret(jevonsService, "oauth-refresh")
	if err != nil {
		return "", err
	}
	if err := h.token(url.Values{"grant_type": {"refresh_token"}, "client_id": {clientID}, "refresh_token": {refresh}}); err != nil {
		return "", err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.access, nil
}

// api calls the Fleet API directly (reads only; signed calls go through
// the proxy). base overrides the audience for the proxy.
func (h *helper) api(client *http.Client, base, method, path string, body any, out any) (int, error) {
	tok, err := h.bearer()
	if err != nil {
		return 0, err
	}
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, base+path, rd)
	req.Header.Set("Authorization", "Bearer "+tok)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		// Tesla's error bodies carry no secrets; VINs are cut out anyway.
		msg := scrub(string(raw))
		return resp.StatusCode, fmt.Errorf("%s %s: HTTP %d %s", method, path, resp.StatusCode, msg)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp.StatusCode, fmt.Errorf("%s %s: %v", method, path, err)
		}
	}
	return resp.StatusCode, nil
}

var hostPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*(:[0-9]{1,5})?$`)

// regionBase validates a base URL Tesla reports for the account's region:
// https, a plain DNS host (optional port), no credentials, path, query or
// fragment. It returns the canonical https://host form, safe to show.
func regionBase(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.User != nil {
		return "", errors.New("not an https address")
	}
	if p := strings.Trim(u.Path, "/"); p != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("has more than a host")
	}
	host := strings.ToLower(u.Host)
	if !hostPattern.MatchString(host) {
		return "", errors.New("not a plain host name")
	}
	return "https://" + host, nil
}

func (h *helper) findCars() error {
	var region struct {
		Response struct {
			Region  string `json:"region"`
			BaseURL string `json:"fleet_api_base_url"`
		} `json:"response"`
	}
	if _, err := h.api(nil, h.audience, "GET", "/api/1/users/region", nil, &region); err != nil {
		h.step("Region lookup not available (%v); the vehicle list below confirms the region instead.", err)
	} else {
		base, err := regionBase(region.Response.BaseURL)
		switch {
		case region.Response.BaseURL == "":
			h.step("Tesla gave no region address; the vehicle list below confirms the region instead.")
		case err != nil:
			h.step("Tesla's region address is not a plain https host (%v); the vehicle list below confirms the region instead.", err)
		default:
			h.step("Tesla says the account's region is %q (%s).", scrub(region.Response.Region), base)
			if base != strings.TrimRight(h.audience, "/") {
				return fmt.Errorf("the account is in another region (%s): the partner account must be registered there and this helper run with -audience", base)
			}
		}
	}
	var list struct {
		Response []struct {
			VIN string `json:"vin"`
		} `json:"response"`
	}
	if code, err := h.api(nil, h.audience, "GET", "/api/1/vehicles", nil, &list); err != nil {
		if code == http.StatusMisdirectedRequest {
			return fmt.Errorf("the account is not in this region (HTTP 421): %w", err)
		}
		return err
	}
	seen := map[string]bool{}
	for _, v := range list.Response {
		vin := strings.ToUpper(v.VIN)
		if vinPattern.MatchString(vin) && !seen[vin] {
			seen[vin] = true
			h.vins = append(h.vins, vin)
		}
	}
	sort.Strings(h.vins)
	if len(h.vins) == 0 {
		return errors.New("the account has no cars on the Fleet API")
	}
	h.step("Found %d car(s) on the account (region confirmed: the vehicle list answered).", len(h.vins))
	if err := store(issuepipeService, "vins", strings.Join(h.vins, ",")); err != nil {
		return fmt.Errorf("saving the VINs: %w", err)
	}
	if err := h.stageAndApply(); err != nil {
		return err
	}
	h.record(staged)
	h.step("issuepipe now accepts these %d car(s) (VINs staged and applied on Fly).", len(h.vins))
	h.step("Waiting for key pairing: open https://tesla.com/_ak/%s in the Tesla app, once per car. Checking every %s.", h.domain, pairPoll)
	h.notify(fmt.Sprintf("Found %d car(s). Pair the key: tesla.com/_ak/%s", len(h.vins), h.domain))
	return nil
}

// flyDirs are where Homebrew puts fly (a variable so a test can stand in).
var flyDirs = []string{"/opt/homebrew/bin", "/usr/local/bin"}

// findFly finds flyctl. A LaunchAgent's PATH holds only the system folders,
// so after PATH it looks where fly's installer and Homebrew put it.
func findFly() (string, error) {
	names := []string{"fly", "flyctl"}
	for _, name := range names {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	dirs := flyDirs
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append([]string{filepath.Join(home, ".fly", "bin")}, dirs...)
	}
	for _, dir := range dirs {
		for _, name := range names {
			if p, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
				return p, nil
			}
		}
	}
	return "", fmt.Errorf("fly is not on PATH or in %s", strings.Join(dirs, ", "))
}

// stageAndApply stages every issuepipe secret from the keychain, then applies
// them. tesla-secrets runs fly too, so it is told which one.
func (h *helper) stageAndApply() error {
	fly := h.fly
	if fly == "" {
		var err error
		if fly, err = findFly(); err != nil {
			return err
		}
	}
	var stageErr, applyErr tail
	stage := exec.Command(h.secrets, "stage", "-app", h.flyApp, "-fly", fly)
	stage.Stdout, stage.Stderr = io.Discard, &stageErr
	if err := stage.Run(); err != nil {
		return fmt.Errorf("tesla-secrets stage failed (%v: %s); run `tesla-secrets stage` by hand", err, stageErr.String())
	}
	apply := exec.Command(fly, "secrets", "deploy", "-a", h.flyApp)
	apply.Stdout, apply.Stderr = io.Discard, &applyErr
	if err := apply.Run(); err != nil {
		return fmt.Errorf("fly secrets deploy failed (%v: %s); run `fly secrets deploy -a %s` by hand", err, applyErr.String(), h.flyApp)
	}
	return nil
}

func (h *helper) pairedVINs() ([]string, error) {
	var st struct {
		Response struct {
			Paired []string `json:"key_paired_vins"`
		} `json:"response"`
	}
	if _, err := h.api(nil, h.audience, "POST", "/api/1/vehicles/fleet_status", map[string]any{"vins": h.vins}, &st); err != nil {
		return nil, err
	}
	return st.Response.Paired, nil
}

// configure sends the telemetry config for vins through a tesla-http-proxy
// on loopback, started for this call and stopped after it.
func (h *helper) configure(vins []string) error {
	raw, err := os.ReadFile(filepath.Join(h.issuepipe, "deploy/fleet-telemetry-config.json"))
	if err != nil {
		return err
	}
	ca, err := os.ReadFile(filepath.Join(h.issuepipe, "deploy/tesla-telemetry-ca.pem"))
	if err != nil {
		return err
	}
	// The config and CA come from files another process can edit between
	// start and pairing, and are then signed with the owner's key: say which
	// bytes were sent.
	h.step("Telemetry config inputs: fleet-telemetry-config.json sha256:%s (%d bytes), tesla-telemetry-ca.pem sha256:%s (%d bytes).",
		digest(raw), len(raw), digest(ca), len(ca))
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		return err
	}
	delete(body, "_comment")
	cfg, _ := body["config"].(map[string]any)
	if cfg == nil {
		return errors.New("fleet-telemetry-config.json has no config")
	}
	cfg["hostname"] = h.domain
	cfg["ca"] = string(ca)
	cfg["exp"] = time.Now().Add(configLifetime).Unix()
	body["vins"] = vins

	dir, err := os.MkdirTemp("", "tesla-proxy-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	certPEM, keyPEM, err := selfSigned()
	if err != nil {
		return err
	}
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certFile, certPEM, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(keyFile, keyPEM, 0o600); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	proxy := exec.CommandContext(ctx, h.proxyBinary, "-host", "127.0.0.1", "-port", proxyPort,
		"-cert", certFile, "-tls-key", keyFile, "-keyring-type", "keychain", "-key-name", h.keyName,
		"-session-cache", filepath.Join(dir, "cache.json"))
	var proxyErr tail
	proxy.Stdout, proxy.Stderr = io.Discard, &proxyErr
	if err := proxy.Start(); err != nil {
		return fmt.Errorf("starting tesla-http-proxy: %w", err)
	}
	defer func() { cancel(); _ = proxy.Wait() }()

	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(certPEM)
	client := &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	base := "https://127.0.0.1:" + proxyPort
	var lastErr error
	for i := 0; i < 20; i++ { // the proxy reads the keychain before it listens
		time.Sleep(time.Second)
		var out struct {
			Response struct {
				Updated int            `json:"updated_vehicles"`
				Skipped map[string]any `json:"skipped_vehicles"`
			} `json:"response"`
		}
		_, err := h.api(client, base, "POST", "/api/1/vehicles/fleet_telemetry_config", body, &out)
		var ne net.Error
		if err != nil && (errors.As(err, &ne) || strings.Contains(err.Error(), "connection refused")) {
			lastErr = err
			continue
		}
		if err != nil {
			return err
		}
		if out.Response.Updated != len(vins) {
			return fmt.Errorf("Tesla updated %d of %d car(s); skipped: %d reason(s)", out.Response.Updated, len(vins), len(out.Response.Skipped))
		}
		return nil
	}
	return fmt.Errorf("tesla-http-proxy did not answer: %v; its output: %s", lastErr, proxyErr.String())
}

// waitSynced reads each car's config back until Tesla says the car has it.
// A car that is asleep syncs when it next wakes, so this only reports.
func (h *helper) waitSynced() bool {
	deadline := time.Now().Add(2 * time.Hour)
	for {
		synced := 0
		for _, v := range h.vins {
			var st struct {
				Response struct {
					Synced bool `json:"synced"`
				} `json:"response"`
			}
			if _, err := h.api(nil, h.audience, "GET", "/api/1/vehicles/"+v+"/fleet_telemetry_config", nil, &st); err == nil && st.Response.Synced {
				synced++
			}
		}
		h.step("Tesla reports the config synced on %d of %d car(s).", synced, len(h.vins))
		if synced == len(h.vins) {
			return true
		}
		if time.Now().After(deadline) {
			h.step("Not every car has synced yet; a parked, sleeping car syncs when it next wakes (drive it or open the Tesla app).")
			return false
		}
		time.Sleep(syncPoll * 5)
	}
}

func selfSigned() (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "tesla-http-proxy loopback"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:         true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	kd, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kd}), nil
}

var keychainChars = regexp.MustCompile(`^[A-Za-z0-9._~+/=,-]+$`)

// store writes through `security -i`, so the secret is on standard input and
// never in an argument list.
func store(service, account, secret string) error {
	if !keychainChars.MatchString(secret) || len(secret) > 8192 {
		return errors.New("a value this helper will not quote")
	}
	cmd := exec.Command(security, "-i")
	cmd.Stdin = strings.NewReader(fmt.Sprintf("add-generic-password -U -s %s -a %s -w %s\n", service, account, secret))
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = io.Discard, &stderr
	if err := cmd.Run(); err != nil || stderr.Len() > 0 {
		return errors.New("could not save to the login keychain")
	}
	if got, err := loadSecret(service, account); err != nil || got != secret {
		return errors.New("the value did not read back from the login keychain")
	}
	return nil
}

// loadSecret reads a keychain item; tests replace it.
var loadSecret = load

func load(service, account string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), keychainTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, security, "find-generic-password", "-s", service, "-a", account, "-w").Output()
	if err != nil {
		return "", fmt.Errorf("%s / %s: not readable", service, account)
	}
	return strings.TrimSpace(string(out)), nil
}

// digest is a short SHA-256 of b, for the log.
func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:16]
}

var (
	vinAnywhere = regexp.MustCompile(`[A-HJ-NPR-Z0-9]{17}`)
	// jwtShape is three dot-joined base64url parts starting like a JWT header.
	jwtShape = regexp.MustCompile(`eyJ[A-Za-z0-9_-]*\.[A-Za-z0-9_-]+\.?[A-Za-z0-9_-]*`)
	// longToken is a long unbroken run: a "/" or "." ends it, so URLs and file
	// paths (whose segments are short) are left readable.
	longToken = regexp.MustCompile(`[A-Za-z0-9_=+-]{32,}`)
	// secretPair is a named credential: key=value, key: value or "key":"value".
	secretPair = regexp.MustCompile(`(?i)((?:access|refresh|id)[_-]?token|client[_-]?secret|code[_-]?verifier)("?\s*[:=]\s*"?)[^\s",;&]{8,}`)
	bearerAuth = regexp.MustCompile(`(?i)\b(bearer)\s+[A-Za-z0-9._~+/=-]{8,}`)
)

// scrub makes text from another process or server safe for the page, the log
// and a notification: VINs and anything token-shaped are cut out, whitespace
// collapses, and only the last 300 characters stay.
func scrub(s string) string {
	s = redact(s)
	if r := []rune(s); len(r) > 300 {
		s = "…" + string(r[len(r)-300:])
	}
	return s
}

// redact cuts VINs and token-shaped text out of s and collapses whitespace.
func redact(s string) string {
	s = vinAnywhere.ReplaceAllString(s, "<vin>")
	s = jwtShape.ReplaceAllString(s, "<redacted>")
	s = secretPair.ReplaceAllString(s, "$1$2<redacted>")
	s = bearerAuth.ReplaceAllString(s, "$1 <redacted>")
	s = longToken.ReplaceAllStringFunc(s, func(run string) string {
		// A random token of this length has a digit; a long hyphenated word
		// in a file name does not, and stays readable.
		if strings.ContainsAny(run, "0123456789") {
			return "<redacted>"
		}
		return run
	})
	return strings.Join(strings.Fields(s), " ")
}

// tail keeps the end of what a child process writes to a stream.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > 4096 {
		t.buf = t.buf[len(t.buf)-4096:]
	}
	return len(p), nil
}

// String is the scrubbed tail, or a note that there was none.
func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if s := scrub(string(t.buf)); s != "" {
		return s
	}
	return "no output"
}
