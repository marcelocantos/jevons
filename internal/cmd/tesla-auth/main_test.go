// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func testHelper(t *testing.T) *helper {
	t.Helper()
	old := loadSecret
	loadSecret = func(service, account string) (string, error) { return "test-" + account, nil }
	t.Cleanup(func() { loadSecret = old })
	return &helper{signedIn: make(chan struct{}), pkce: true, audience: defaultAudience, domain: "issuepipe.fly.dev"}
}

func do(h *helper, method, target, host string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	req.Host = host
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.handler().ServeHTTP(rec, req)
	return rec
}

func TestScopesAreReadOnly(t *testing.T) {
	for _, bad := range []string{"vehicle_cmds", "vehicle_charging_cmds", "user_data", "energy"} {
		if strings.Contains(scopes, bad) {
			t.Errorf("scopes %q must not include %s", scopes, bad)
		}
	}
	for _, want := range []string{"vehicle_device_data", "vehicle_location", "offline_access", "openid"} {
		if !strings.Contains(scopes, want) {
			t.Errorf("scopes %q lack %s", scopes, want)
		}
	}
}

func TestHostAllowlist(t *testing.T) {
	h := testHelper(t)
	for _, host := range []string{"localhost:8787", "127.0.0.1:8787", "[::1]:8787", "LOCALHOST:8787"} {
		if rec := do(h, "GET", "/", host, nil); rec.Code != http.StatusOK {
			t.Errorf("Host %q: got %d, want 200", host, rec.Code)
		}
	}
	for _, host := range []string{"evil.example", "evil.example:8787", "localhost", "localhost:8788", "127.0.0.1", "localhost.evil.example:8787", ""} {
		for _, path := range []string{"/", "/start", callbackPath} {
			rec := do(h, "GET", path, host, map[string]string{"Sec-Fetch-Site": "same-origin"})
			if rec.Code != http.StatusMisdirectedRequest {
				t.Errorf("Host %q %s: got %d, want 421", host, path, rec.Code)
			}
		}
	}
	rec := do(h, "GET", "/", "localhost:8787", nil)
	if rec.Header().Get("X-Frame-Options") != "DENY" || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Errorf("page lacks framing headers: %v", rec.Header())
	}
}

func TestStartOnlyForTheOwnersNavigation(t *testing.T) {
	h := testHelper(t)
	for _, site := range []string{"cross-site", "same-site", "bogus"} {
		hdr := map[string]string{"Sec-Fetch-Site": site}
		if rec := do(h, "GET", "/start", "localhost:8787", hdr); rec.Code != http.StatusForbidden {
			t.Errorf("Sec-Fetch-Site %q: got %d, want 403", site, rec.Code)
		}
	}
	if h.state != "" {
		t.Error("a refused /start must not start a sign-in")
	}
	if rec := do(h, "POST", "/start", "localhost:8787", map[string]string{"Sec-Fetch-Site": "same-origin"}); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /start: got %d, want 405", rec.Code)
	}
	for _, site := range []string{"same-origin", "none"} {
		rec := do(h, "GET", "/start", "localhost:8787", map[string]string{"Sec-Fetch-Site": site})
		if rec.Code != http.StatusFound {
			t.Fatalf("Sec-Fetch-Site %q: got %d, want 302", site, rec.Code)
		}
		loc, err := url.Parse(rec.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		q := loc.Query()
		if q.Get("scope") != scopes {
			t.Errorf("scope = %q", q.Get("scope"))
		}
		if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") != pkceChallenge(h.verifier) {
			t.Errorf("PKCE parameters wrong: %v", q)
		}
		if q.Get("state") != h.state || len(h.state) < 20 {
			t.Errorf("state %q not the one stored (%q) or too short", q.Get("state"), h.state)
		}
	}
	h.pkce = false
	rec := do(h, "GET", "/start", "localhost:8787", map[string]string{"Sec-Fetch-Site": "none"})
	if loc, _ := url.Parse(rec.Header().Get("Location")); loc.Query().Get("code_challenge") != "" {
		t.Error("-pkce=false must send no challenge")
	}
}

func TestSignedInRefusesStartAndCallback(t *testing.T) {
	h := testHelper(t)
	h.state, h.verifier = "abc", "v"
	close(h.signedIn)
	if rec := do(h, "GET", "/start", "localhost:8787", map[string]string{"Sec-Fetch-Site": "none"}); rec.Code != http.StatusConflict {
		t.Errorf("/start after sign-in: got %d, want 409", rec.Code)
	}
	if rec := do(h, "GET", callbackPath+"?state=abc&code=x", "localhost:8787", nil); rec.Code != http.StatusConflict {
		t.Errorf("callback after sign-in: got %d, want 409", rec.Code)
	}
	if h.access != "" {
		t.Error("a refused callback must not touch the token")
	}
}

func TestCallbackStateChecks(t *testing.T) {
	h := testHelper(t)
	// No sign-in in progress.
	if rec := do(h, "GET", callbackPath+"?state=&code=x", "localhost:8787", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("no state in progress: got %d, want 400", rec.Code)
	}
	h.state, h.verifier = "right", "ver"
	// A wrong state is refused and consumes nothing.
	if rec := do(h, "GET", callbackPath+"?state=wrong&code=x", "localhost:8787", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("wrong state: got %d, want 400", rec.Code)
	}
	if h.state != "right" {
		t.Error("a wrong state must leave the sign-in in progress")
	}
	// The right state with a Tesla error is consumed: one use.
	if rec := do(h, "GET", callbackPath+"?state=right&error=access_denied", "localhost:8787", nil); rec.Code != http.StatusFound {
		t.Errorf("error callback: got %d, want 302", rec.Code)
	}
	if h.state != "" || h.verifier != "" {
		t.Error("state and verifier must be consumed by the first matching callback")
	}
	if rec := do(h, "GET", callbackPath+"?state=right&error=access_denied", "localhost:8787", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("replayed state: got %d, want 400", rec.Code)
	}
}

func TestTakeStateIsAtomic(t *testing.T) {
	for range 50 {
		h := &helper{state: "s", verifier: "v"}
		var wg sync.WaitGroup
		var mu sync.Mutex
		wins := 0
		for range 16 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, ok := h.takeState("s"); ok {
					mu.Lock()
					wins++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if wins != 1 {
			t.Fatalf("%d callbacks passed the state check, want exactly 1", wins)
		}
	}
}

func TestPKCEChallengeRFC7636(t *testing.T) {
	// RFC 7636 appendix B.
	if got := pkceChallenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"); got != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" {
		t.Errorf("challenge = %q", got)
	}
	if a, b := randomToken(32), randomToken(32); a == b || len(a) != 43 {
		t.Errorf("verifiers %q %q: want distinct, 43 characters", a, b)
	}
}

func TestParseVINs(t *testing.T) {
	good := "5YJ3E1EA7KF317000"
	other := "5YJ3E1EA7KF317001"
	got, err := parseVINs(" " + other + "," + good + "," + strings.ToLower(good) + " ")
	if err != nil || len(got) != 2 || got[0] != good || got[1] != other {
		t.Errorf("parseVINs = %v, %v", got, err)
	}
	for _, bad := range []string{"", " ", ",", good + ",", "short", good + ",../x", "5YJ3E1EA7KF31700I", good + "\n" + other, "a/b?c=d"} {
		if v, err := parseVINs(bad); err == nil {
			t.Errorf("parseVINs(%q) = %v, want an error", bad, v)
		}
	}
}

func TestStartWithoutFetchMetadata(t *testing.T) {
	cases := []struct {
		name string
		hdr  map[string]string
		want int
	}{
		{"bare loopback request", nil, http.StatusFound},
		{"same-origin Origin", map[string]string{"Origin": "http://localhost:8787"}, http.StatusFound},
		{"same-origin Referer", map[string]string{"Referer": "http://127.0.0.1:8787/"}, http.StatusFound},
		{"foreign Origin", map[string]string{"Origin": "https://evil.example"}, http.StatusForbidden},
		{"foreign Referer", map[string]string{"Referer": "https://evil.example/page"}, http.StatusForbidden},
		{"other loopback port Referer", map[string]string{"Referer": "http://localhost:9999/"}, http.StatusForbidden},
		{"null Origin", map[string]string{"Origin": "null"}, http.StatusForbidden},
		{"good Origin, foreign Referer", map[string]string{"Origin": "http://localhost:8787", "Referer": "https://evil.example/"}, http.StatusForbidden},
	}
	for _, c := range cases {
		h := testHelper(t)
		if rec := do(h, "GET", "/start", "localhost:8787", c.hdr); rec.Code != c.want {
			t.Errorf("%s: got %d, want %d", c.name, rec.Code, c.want)
		}
	}
	// The Host check still comes first.
	h := testHelper(t)
	if rec := do(h, "GET", "/start", "evil.example", nil); rec.Code != http.StatusMisdirectedRequest {
		t.Errorf("foreign Host: got %d, want 421", rec.Code)
	}
}

func TestWaitSignInDeadline(t *testing.T) {
	h := testHelper(t)
	err := h.waitSignIn(20 * time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "nobody signed in") {
		t.Fatalf("waitSignIn with no sign-in = %v, want a timeout error", err)
	}
	h = testHelper(t)
	close(h.signedIn)
	if err := h.waitSignIn(time.Hour); err != nil {
		t.Errorf("waitSignIn after sign-in = %v", err)
	}
	if signInDeadline != 24*time.Hour {
		t.Errorf("signInDeadline = %v, want 24h", signInDeadline)
	}
}

func TestNotifyReasonCarriesTheCauseSafely(t *testing.T) {
	got := notifyReason(fmt.Errorf("nobody signed in within 24h0m0s; vin 5YJ3E1EA7KF317000 %s", strings.Repeat("x ", 200)))
	if !strings.Contains(got, "nobody signed in") || strings.Contains(got, "5YJ3E1EA7KF317000") || len([]rune(got)) > 170 {
		t.Errorf("notifyReason = %q", got)
	}
}

func TestEndCodeUnderASupervisor(t *testing.T) {
	h := testHelper(t)
	if h.endCode(1) != 1 || h.endCode(0) != 0 {
		t.Error("unsupervised exit codes must pass through")
	}
	h.supervised = true
	if h.endCode(1) != 0 {
		t.Error("a supervised, deliberate ending must exit 0 so launchd does not restart it")
	}
}

func TestRegionBase(t *testing.T) {
	good := map[string]string{
		"https://fleet-api.prd.na.vn.cloud.tesla.com":  "https://fleet-api.prd.na.vn.cloud.tesla.com",
		"https://fleet-api.prd.eu.vn.cloud.tesla.com/": "https://fleet-api.prd.eu.vn.cloud.tesla.com",
		"HTTPS://Fleet-API.example.com:443":            "https://fleet-api.example.com:443",
	}
	for in, want := range good {
		if got, err := regionBase(in); err != nil || got != want {
			t.Errorf("regionBase(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "http://fleet-api.example.com", "ftp://x.example.com", "https://user:pw@x.example.com",
		"https://x.example.com/path", "https://x.example.com?q=1", "https://x.example.com/#f", "https://", "https://a b.example.com",
		"https://x.example.com:99999999", "https://[::1]", "javascript:alert(1)", "//x.example.com", "https://-bad.example.com"} {
		if got, err := regionBase(in); err == nil {
			t.Errorf("regionBase(%q) = %q, want an error", in, got)
		}
	}
}

func TestScrubKeepsURLsAndPaths(t *testing.T) {
	for _, keep := range []string{
		"https://fleet-api.prd.na.vn.cloud.tesla.com",
		"/Users/owner/work/github.com/marcelocantos/issuepipe/deploy/fleet-telemetry-config.json",
		"/Users/owner/.local/share/tesla-auth/tesla-http-proxy-with-a-very-long-directory-name-here.pem",
		"listen tcp 127.0.0.1:4444: address already in use",
	} {
		if got := scrub(keep); got != keep {
			t.Errorf("scrub(%q) = %q, want it unchanged", keep, got)
		}
	}
}

func TestScrubCutsTokens(t *testing.T) {
	jwt := "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.c2lnbmF0dXJlc2lnbmF0dXJl"
	opaque := "NA_0123456789abcdef0123456789abcdef0123456789abcdef"
	for in, secret := range map[string]string{
		"Bearer " + jwt:                       jwt[:20],
		"token is " + jwt + " ok":             jwt[:20],
		"refresh_token=" + "short_but_secret": "short_but_secret",
		`{"access_token":"abc123def456"}`:     "abc123def456",
		"got " + opaque:                       opaque[:20],
		"Authorization: Bearer abcdefgh12345": "abcdefgh12345",
	} {
		if got := scrub(in); strings.Contains(got, secret) || !strings.Contains(got, "<redacted>") {
			t.Errorf("scrub(%q) = %q: secret survives or no marker", in, got)
		}
	}
}

func TestScrub(t *testing.T) {
	jwt := "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.c2lnbmF0dXJlc2lnbmF0dXJl"
	got := scrub("failed for 5YJ3E1EA7KF317000 with Bearer " + jwt + "\n\tmore")
	if strings.Contains(got, "5YJ3E1EA7KF317000") || strings.Contains(got, "eyJ") || strings.Contains(got, "\n") {
		t.Errorf("scrub left a secret or newline: %q", got)
	}
	if long := scrub(strings.Repeat("ab cd ", 500)); len([]rune(long)) > 302 {
		t.Errorf("scrub kept %d characters", len([]rune(long)))
	}
}

func TestTail(t *testing.T) {
	var tl tail
	if tl.String() != "no output" {
		t.Errorf("empty tail = %q", tl.String())
	}
	_, _ = tl.Write([]byte(strings.Repeat("x\n", 5000)))
	_, _ = tl.Write([]byte("listen tcp 127.0.0.1:4444: address already in use for 5YJ3E1EA7KF317000"))
	got := tl.String()
	if !strings.Contains(got, "address already in use") || strings.Contains(got, "5YJ3E1EA7KF317000") {
		t.Errorf("tail = %q", got)
	}
	tl.mu.Lock()
	n := len(tl.buf)
	tl.mu.Unlock()
	if n > 4096 {
		t.Errorf("tail buffer holds %d bytes", n)
	}
}

func TestDigestIsStable(t *testing.T) {
	if digest([]byte("a")) != digest([]byte("a")) || digest([]byte("a")) == digest([]byte("b")) || len(digest(nil)) != 16 {
		t.Error("digest misbehaves")
	}
}

func TestResume(t *testing.T) {
	rejected := errors.New("token endpoint: HTTP 401 invalid_grant")
	offline := &url.Error{Op: "Post", URL: tokenURL, Err: errors.New("no route to host")}
	for _, c := range []struct {
		name, progress string
		refresh        error
		signedIn, done bool
		cars           int
	}{
		{"first run", "", errors.New("oauth-refresh: not readable"), false, false, 0},
		{"token rejected", staged, rejected, false, false, 0},
		{"signed in, issuepipe not told", "", nil, true, false, 0},
		{"waiting for pairing", staged, nil, true, false, 1},
		{"offline at login", staged, offline, true, false, 1},
		{"finished", finished, rejected, true, true, 0},
	} {
		h := testHelper(t)
		loadSecret = func(string, string) (string, error) { return "5YJ3E1EA7KF000001", nil }
		h.progress = filepath.Join(t.TempDir(), "progress")
		if c.progress != "" {
			h.record(c.progress)
		}
		h.resume(func() error { return c.refresh })
		if h.isSignedIn() != c.signedIn || h.done != c.done || len(h.vins) != c.cars {
			t.Errorf("%s: signedIn=%v done=%v cars=%d", c.name, h.isSignedIn(), h.done, len(h.vins))
		}
		page := do(h, "GET", "/", "localhost:8787", nil).Body.String()
		if strings.Contains(page, "Sign in with Tesla</a>") == c.signedIn {
			t.Errorf("%s: sign-in button wrong on the page", c.name)
		}
		if strings.Contains(page, "http-equiv=refresh") == c.done {
			t.Errorf("%s: a final page must not reload, a live one must", c.name)
		}
	}
}

func TestSignInTimeoutSaysHowToStartAgain(t *testing.T) {
	err := testHelper(t).waitSignIn(time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), startCommand) {
		t.Errorf("got %v", err)
	}
}

// Under launchd's PATH, which holds only the system folders, staging and
// applying both find fly where its installer puts it.
func TestStageAndApplyUnderLaunchdsPath(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".fly", "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	// Fakes that only record what they were run with.
	script := []byte("#!/bin/sh\necho \"${0##*/} $*\" >> \"$HOME/ran\"\n")
	secrets := filepath.Join(home, "tesla-secrets")
	fly := filepath.Join(bin, "fly")
	for _, name := range []string{secrets, fly} {
		if err := os.WriteFile(name, script, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")
	h := &helper{secrets: secrets, flyApp: "issuepipe"}
	if err := h.stageAndApply(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(home, "ran"))
	want := "tesla-secrets stage -app issuepipe -fly " + fly + "\nfly secrets deploy -a issuepipe\n"
	if err != nil || string(got) != want {
		t.Fatalf("ran %q (%v), want %q", got, err, want)
	}
}

func TestMissingFlySaysWhereItLooked(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")
	old := flyDirs
	flyDirs = []string{filepath.Join(home, "brew")}
	defer func() { flyDirs = old }()
	err := (&helper{secrets: filepath.Join(home, "none")}).stageAndApply()
	if err == nil || !strings.Contains(err.Error(), filepath.Join(home, ".fly", "bin")) {
		t.Fatalf("error = %v", err)
	}
}
