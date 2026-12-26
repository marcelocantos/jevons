// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Tailnet pairing: an unpaired app on one of the owner's own devices pairs
// with no code. The device must be a tailnet node the owner has listed,
// signed in as the owner, inside a pairing window the Mac opened for that
// node, and its request must have come through Tailscale itself. The
// reasoning is in docs/security/tailnet-pairing.md.
type TailnetPairing struct {
	// User is the tailnet login every allowed node must be signed in as.
	User string `json:"user"`
	// Nodes are Tailscale stable node ids (n…CNTRL), from `tailscale whois`.
	Nodes []string `json:"nodes"`
}

// A request's tailnet caller, as Tailscale itself reports it.
type tailnetPeer struct {
	Node, Name, User string
}

const (
	// Tailscale's sandboxed network extension, which `tailscale serve` runs
	// in on this Mac. It is checked as a running process by its signature.
	tailscaleProxyRequirement = `anchor apple generic and identifier "io.tailscale.ipn.macos.network-extension" and ` +
		`(certificate leaf[field.1.2.840.113635.100.6.1.9] or certificate leaf[subject.OU] = "W5364U7YZB")`
	tailscaleTeam = "W5364U7YZB"
	// Tailscale's command-line wrapper. Calling the app binary directly
	// stalls while a request is in flight through the extension; the
	// wrapper does not. It is trusted only while root owns it and nobody
	// else can write it (checked on each use).
	tailscaleCLI = "/usr/local/bin/tailscale"
	// (Signature checks, lsof and tailscale's own command: at load 100+
	// ten seconds killed them and refused a genuine node.)
	tailnetPairTimeout = 30 * time.Second
	// Native clients send this; a browser cannot send it cross-site
	// without a preflight the service never answers.
	clientHeader = "X-Jevons-Client"
	// Longest pairing window the Mac may open for a node.
	pairWindowMax = 24 * time.Hour
)

var (
	errNotTailscale = errors.New("not from Tailscale")
	errNotAllowed   = errors.New("not on the allow-list, or no pairing window is open for it")
	tailnetV4       = netip.MustParsePrefix("100.64.0.0/10")
	tailnetV6       = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
	loopback4       = netip.MustParseAddr("127.0.0.1")
)

// nativeRequest refuses what a web page could send: a request not marked
// as JSON, without the client header, or from a cross-site browser context.
func nativeRequest(r *http.Request) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || r.Header.Get(clientHeader) == "" {
		return false
	}
	if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	return true
}

// identify reports who is calling. It trusts X-Forwarded-For only when the
// process at the other end of this exact loopback connection is Tailscale's
// own network extension, checked as running code by its signature; any other
// local process gets errNotTailscale, whatever headers or name it uses. The
// node and user come from Tailscale's whois, never from headers.
func identify(ctx context.Context, r *http.Request) (tailnetPeer, error) {
	remote, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || remote.Addr() != loopback4 {
		return tailnetPeer{}, errNotTailscale
	}
	local, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	if !ok || !local.IP.Equal(net.IPv4(127, 0, 0, 1)) {
		return tailnetPeer{}, errNotTailscale
	}
	pid, err := peerProcess(ctx, remote.Port(), local.Port)
	if err != nil {
		return tailnetPeer{}, errNotTailscale
	}
	if exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "-R="+tailscaleProxyRequirement, pid).Run() != nil {
		return tailnetPeer{}, errNotTailscale
	}
	if out, err := exec.CommandContext(ctx, "/usr/bin/codesign", "-dv", pid).CombinedOutput(); err != nil ||
		!bytes.Contains(out, []byte("TeamIdentifier="+tailscaleTeam+"\n")) {
		return tailnetPeer{}, errNotTailscale
	}
	if !systemExtension(ctx, pid) {
		return tailnetPeer{}, errNotTailscale
	}
	forwarded := r.Header.Values("X-Forwarded-For")
	if len(forwarded) != 1 || strings.Contains(forwarded[0], ",") {
		return tailnetPeer{}, errNotTailscale
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(forwarded[0]))
	if err != nil || !(tailnetV4.Contains(ip) || tailnetV6.Contains(ip)) {
		return tailnetPeer{}, errNotTailscale
	}
	return whois(ctx, ip)
}

// peerProcess finds the one process holding the client end of the loopback
// connection 127.0.0.1:clientPort -> 127.0.0.1:servicePort, matched on all
// four parts, and returns its pid.
func peerProcess(ctx context.Context, clientPort uint16, servicePort int) (string, error) {
	out, err := exec.CommandContext(ctx, "/usr/sbin/lsof", "-nP", "-a", fmt.Sprintf("-iTCP@127.0.0.1:%d", clientPort), "-sTCP:ESTABLISHED", "-Fpn").Output()
	if err != nil {
		return "", err
	}
	want := fmt.Sprintf("n127.0.0.1:%d->127.0.0.1:%d", clientPort, servicePort)
	pid := ""
	var found []string
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "p") {
			pid = line[1:]
		} else if line == want && !slices.Contains(found, pid) {
			found = append(found, pid)
		}
	}
	if len(found) != 1 || found[0] == "" {
		return "", errors.New("no single peer process")
	}
	return found[0], nil
}

// systemExtension reports whether pid is the extension the system runs: a
// child of launchd, neither stopped nor traced, and the longest-running of
// the processes that carry Tailscale's extension signature. A process that
// execs or spawns a copy of the extension around a socket of its own is
// newer, or not launchd's child, or stopped.
func systemExtension(ctx context.Context, pid string) bool {
	info := func(p string) (ppid, stat string, start time.Time, ok bool) {
		out, err := exec.CommandContext(ctx, "/bin/ps", "-o", "ppid=,stat=,lstart=", "-p", p).Output()
		if err != nil {
			return "", "", time.Time{}, false
		}
		f := strings.Fields(string(out))
		if len(f) < 7 {
			return "", "", time.Time{}, false
		}
		t, err := time.ParseInLocation("Mon Jan 2 15:04:05 2006", strings.Join(f[2:7], " "), time.Local)
		return f[0], f[1], t, err == nil
	}
	ppid, stat, start, ok := info(pid)
	if !ok || ppid != "1" || strings.ContainsAny(stat, "TX") {
		return false
	}
	out, err := exec.CommandContext(ctx, "/bin/ps", "-axo", "pid=,comm=").Output()
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] == pid || !strings.HasSuffix(line, "/IPNExtension") {
			continue
		}
		if _, _, other, ok := info(f[0]); ok && !other.After(start) &&
			exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "-R="+tailscaleProxyRequirement, f[0]).Run() == nil {
			return false // an older genuine extension is running: this one is not the system's
		}
	}
	return true
}

// Tailscale's app, which the wrapper runs, checked by signature like the
// extension.
const tailscaleAppRequirement = `anchor apple generic and identifier "io.tailscale.ipn.macos" and ` +
	`(certificate leaf[field.1.2.840.113635.100.6.1.9] or certificate leaf[subject.OU] = "W5364U7YZB")`

const tailscaleApp = "/Applications/Tailscale.app/Contents/MacOS/Tailscale"

// rootOnly reports whether path is owned by root and writable by nobody else.
func rootOnly(path string, dir bool) bool {
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode().Perm()&0022 != 0 || (dir && !fi.IsDir()) || (!dir && !fi.Mode().IsRegular()) {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Uid == 0
}

func whois(ctx context.Context, ip netip.Addr) (tailnetPeer, error) {
	if !rootOnly(tailscaleCLI, false) || !rootOnly("/usr/local/bin", true) || !rootOnly("/usr/local", true) {
		return tailnetPeer{}, errors.New("tailscale CLI or its directories are not root-only")
	}
	if exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "-R="+tailscaleAppRequirement, tailscaleApp).Run() != nil {
		return tailnetPeer{}, errors.New("the Tailscale app behind the CLI is not Tailscale's")
	}
	if out, err := exec.CommandContext(ctx, "/usr/bin/codesign", "-dv", tailscaleApp).CombinedOutput(); err != nil ||
		!bytes.Contains(out, []byte("TeamIdentifier="+tailscaleTeam+"\n")) {
		return tailnetPeer{}, errors.New("the Tailscale app behind the CLI is not Tailscale's")
	}
	cmd := exec.CommandContext(ctx, tailscaleCLI, "whois", "--json", ip.String())
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	out, err := cmd.Output()
	if err != nil {
		return tailnetPeer{}, fmt.Errorf("tailscale whois: %w", err)
	}
	var w struct {
		Node struct {
			StableID, Name string
			Tags           []string
		}
		UserProfile struct{ LoginName string }
	}
	if json.Unmarshal(out, &w) != nil || w.Node.StableID == "" || w.UserProfile.LoginName == "" {
		return tailnetPeer{}, errors.New("tailscale whois: unreadable answer")
	}
	if len(w.Node.Tags) > 0 {
		// A tagged node belongs to no user; it is never one of the owner's devices.
		return tailnetPeer{}, errors.New("tagged node")
	}
	return tailnetPeer{Node: w.Node.StableID, Name: w.Node.Name, User: w.UserProfile.LoginName}, nil
}

// pairLimit bounds the costly checks, for code and tailnet pairing alike:
// four at a time in all, and ten a minute from any one caller. The body is
// read before a slot is taken, so a slow sender holds nothing.
type pairLimit struct {
	slots chan struct{}
	mu    sync.Mutex
	times map[string][]time.Time
}

func newPairLimit() *pairLimit {
	return &pairLimit{slots: make(chan struct{}, 4), times: map[string][]time.Time{}}
}

func (l *pairLimit) take(caller string) (release func(), ok bool) {
	select {
	case l.slots <- struct{}{}:
	default:
		return nil, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	for k, ts := range l.times {
		l.times[k] = slices.DeleteFunc(ts, func(t time.Time) bool { return now.Sub(t) > time.Minute })
		if len(l.times[k]) == 0 {
			delete(l.times, k)
		}
	}
	// The caller key is not trusted (a local process can vary it), so the
	// map is bounded: past that, new callers wait for old ones to age out.
	if len(l.times[caller]) >= 10 || (l.times[caller] == nil && len(l.times) >= 256) {
		<-l.slots
		return nil, false
	}
	l.times[caller] = append(l.times[caller], now)
	return func() { <-l.slots }, true
}

// caller names who is asking, for rate limiting only (never for trust): the
// forwarded tailnet address when there is one, else the peer address.
func caller(r *http.Request) string {
	if f := r.Header.Get("X-Forwarded-For"); f != "" {
		return f
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}

func (s *Server) pairTailnet(w http.ResponseWriter, r *http.Request) {
	if !nativeRequest(r) {
		w.WriteHeader(403)
		return
	}
	var body struct{ Name string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil {
		w.WriteHeader(400)
		return
	}
	release, ok := s.pairing.take(caller(r))
	if !ok {
		w.WriteHeader(429)
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), tailnetPairTimeout)
	defer cancel()
	peer, err := s.identify(ctx, r)
	if err != nil {
		log.Printf("tailnet pairing refused: %v", err)
		w.WriteHeader(403)
		return
	}
	root := s.registry.Root
	dev, token, err := s.registry.pairNode(peer.Node, body.Name, func(d *devices) error {
		// Checked under the registry lock, after the slow identify: a revoke
		// that finished meanwhile is seen here.
		var current Config
		if err := readPrivate(filepath.Join(root, "jevons.json"), &current); err != nil {
			return err
		}
		allow := current.TailnetPairing
		if allow.User == "" || peer.User != allow.User || !slices.Contains(allow.Nodes, peer.Node) {
			return errNotAllowed
		}
		w, open := d.Expect[peer.Node]
		if !open || !time.Now().Before(w.Until) {
			return errNotAllowed
		}
		// The session the window was waiting for gives way to the new one:
		// one session per device, even when the old one was paired by code.
		for hash, old := range d.Paired {
			if w.Device != "" && old.ID == w.Device {
				delete(d.Paired, hash)
			}
		}
		delete(d.Expect, peer.Node)
		return nil
	})
	if errors.Is(err, errNotAllowed) {
		log.Printf("tailnet pairing refused: node %s (%s): %v", peer.Node, peer.Name, err)
		w.WriteHeader(403)
		return
	}
	if err != nil {
		w.WriteHeader(503)
		return
	}
	log.Printf("paired device %s from tailnet node %s (%s); earlier pairings of that node revoked", dev.ID, peer.Node, peer.Name)
	// The device is told what every later request will tell it: chat only
	// once this pairing has its approval (stepup_pairing.go).
	dev, _ = s.gateChat(dev, digest(token), false)
	sendJSON(w, record{"device": dev, "token": token, "bundle_hash": s.bundle.Hash})
}

// A pairing window for one node. When Device is set, the window is waiting
// for that device to come back after an install: its first authenticated
// request shows the pairing survived, and the service closes the window
// then (see closeWindows). Otherwise it lasts until Until.
type window struct {
	Until  time.Time
	Device string `json:",omitempty"`
}

// UnmarshalJSON also reads the earlier form, a bare expiry time, so a
// devices.json written before windows named a device still loads (a load
// failure would lock every device out, revoke included).
func (w *window) UnmarshalJSON(b []byte) error {
	var until time.Time
	if json.Unmarshal(b, &until) == nil {
		*w = window{Until: until}
		return nil
	}
	type plain window
	return json.Unmarshal(b, (*plain)(w))
}

// prune drops lapsed windows, so they do not pile up in devices.json.
func prune(ds *devices) {
	for node, w := range ds.Expect {
		if !time.Now().Before(w.Until) {
			delete(ds.Expect, node)
		}
	}
}

// Expect opens a pairing window for one allow-listed node: the next tailnet
// pairing from it within the window succeeds, once. Install flows open it
// when they put Jevons on a device, naming the device they expect back, so
// the owner does nothing and the window shuts as soon as it is not needed.
func Expect(root, node string, d time.Duration, device ...string) error {
	if d <= 0 || d > pairWindowMax {
		return fmt.Errorf("a pairing window is between a second and %s", pairWindowMax)
	}
	return Registry{Root: root}.access(true, func(ds *devices) error {
		// Under the lock, so a revoke cannot slip between check and write.
		var cfg Config
		if err := readPrivate(filepath.Join(root, "jevons.json"), &cfg); err != nil {
			return err
		}
		if !slices.Contains(cfg.TailnetPairing.Nodes, node) {
			return fmt.Errorf("node %s is not on the allow-list", node)
		}
		id := strings.Join(device, "")
		if id != "" {
			// The device waited for must be paired, and not from another node.
			known := false
			for _, dev := range ds.Paired {
				if dev.ID == id {
					known = dev.Node == "" || dev.Node == node
				}
			}
			if !known {
				return fmt.Errorf("device %s is not paired, or belongs to another node", id)
			}
		}
		prune(ds)
		if ds.Expect == nil {
			ds.Expect = map[string]window{}
		}
		ds.Expect[node] = window{Until: time.Now().Add(d), Device: id}
		return nil
	})
}

// closeWindows shuts every window waiting for this device: it has made an
// authenticated request, so its pairing survived and no window is needed.
// The caller has seen, under a read of the registry, that a window waits
// for id.
func (r Registry) closeWindows(id string) {
	if id == "" {
		return
	}
	err := r.access(true, func(ds *devices) error {
		prune(ds)
		for node, w := range ds.Expect {
			if w.Device == id {
				delete(ds.Expect, node)
				log.Printf("device %s is back after an install; closed node %s's pairing window", id, node)
			}
		}
		return nil
	})
	if err != nil {
		log.Printf("could not close the pairing window for device %s: %v", id, err)
	}
}

// Code is the pairing code's state, as `jevons pad list --json` shows it.
type Code struct {
	Active   bool
	Expires  time.Time
	Redeemed time.Time
	// For is the node the live code is bound to; Used says whether the
	// last code issued has been redeemed, and UsedFor the node it was
	// bound to.
	For     string `json:",omitempty"`
	Used    bool
	UsedFor string `json:",omitempty"`
}

// CodeState reports whether a code is live and when the last was used.
func CodeState(root string) (Code, error) {
	var c Code
	err := Registry{Root: root}.access(false, func(ds *devices) error {
		active := ds.Issued != "" && time.Now().Before(ds.Expires)
		c = Code{Active: active, Expires: ds.Expires, Redeemed: ds.Redeemed,
			Used: ds.Used, UsedFor: ds.UsedFor}
		if active {
			c.For = ds.For
		}
		return nil
	})
	return c, err
}

// Window is an open pairing window, as `jevons pad list` shows it.
type Window struct {
	Node, Device string
	Until        time.Time
}

// Windows lists the open pairing windows.
func Windows(root string) ([]Window, error) {
	var out []Window
	err := Registry{Root: root}.access(false, func(ds *devices) error {
		for node, w := range ds.Expect {
			if time.Now().Before(w.Until) {
				out = append(out, Window{Node: node, Device: w.Device, Until: w.Until})
			}
		}
		return nil
	})
	return out, err
}

// Close shuts a node's pairing window, if one is open.
func Close(root, node string) error {
	return Registry{Root: root}.access(true, func(ds *devices) error {
		prune(ds)
		delete(ds.Expect, node)
		return nil
	})
}

// Revoke cuts a device off in one step. Given a device id it ends that
// session; given a tailnet node id (n…CNTRL) it ends every session from that
// node. Either way any node involved leaves the allow-list and loses its
// pairing window, so it cannot pair itself again. Both files change under
// the registry lock, and a failure in one does not stop the other.
func Revoke(root, target string) error {
	if strings.TrimSpace(target) == "" {
		return errors.New("unknown device or node")
	}
	path := filepath.Join(root, "jevons.json")
	var allowErr error
	var before map[string]bool
	var after map[string]bool
	err := Registry{Root: root}.access(true, func(d *devices) error {
		before = pairedIDs(d)
		defer func() { after = pairedIDs(d) }()
		prune(d) // a lapsed window must not take a node off the list
		cfg := map[string]json.RawMessage{}
		cfgErr := readPrivate(path, &cfg)
		var allow TailnetPairing
		if raw, ok := cfg["tailnet_pairing"]; ok && cfgErr == nil {
			cfgErr = json.Unmarshal(raw, &allow)
		}
		nodes := map[string]bool{}
		found := false
		for hash, dev := range d.Paired {
			if dev.ID == target || (dev.Node != "" && dev.Node == target) {
				found = true
				if dev.Node != "" {
					nodes[dev.Node] = true
				}
				delete(d.Paired, hash)
			}
		}
		if _, open := d.Expect[target]; open || slices.Contains(allow.Nodes, target) {
			nodes[target] = true
		}
		// A window waiting for this device closes with it.
		for n, w := range d.Expect {
			if w.Device != "" && w.Device == target {
				nodes[n] = true
				found = true
			}
		}
		// A live code bound for this node, or to replace this device,
		// takes its node off the list too.
		if d.Issued != "" && time.Now().Before(d.Expires) && d.For != "" && (d.For == target || (d.Replaces != "" && d.Replaces == target)) {
			nodes[d.For] = true
			found = true
		}
		if !found && len(nodes) == 0 {
			return errors.New("unknown device or node")
		}
		// A node off the list keeps no session: neither those recorded
		// with it nor a code-paired one that its window or live code names
		// as the same device (Expect and Issue allow only those).
		linked := map[string]bool{}
		for n, w := range d.Expect {
			if nodes[n] && w.Device != "" {
				linked[w.Device] = true
			}
		}
		if d.Issued != "" && time.Now().Before(d.Expires) && nodes[d.For] && d.Replaces != "" {
			linked[d.Replaces] = true
		}
		// A live code goes too: it may be on its way to the device being
		// cut off, or bound to its node.
		clearCode(d)
		for n := range nodes {
			delete(d.Expect, n)
		}
		for hash, dev := range d.Paired {
			if (dev.Node != "" && nodes[dev.Node]) || linked[dev.ID] {
				delete(d.Paired, hash)
			}
		}
		if len(nodes) == 0 {
			return nil
		}
		// The sessions and windows above are committed whatever happens
		// to the allow-list below; its failure is reported after.
		if cfgErr != nil {
			allowErr = fmt.Errorf("sessions ended, but the allow-list could not be read: %w", cfgErr)
			return nil
		}
		allow.Nodes = slices.DeleteFunc(allow.Nodes, func(n string) bool { return nodes[n] })
		cfg["tailnet_pairing"], _ = json.Marshal(allow)
		if err := save(path, cfg); err != nil {
			allowErr = fmt.Errorf("sessions ended, but the allow-list was not changed: %w", err)
		}
		return nil
	})
	// A device cut off by revoke keeps none of its conversation. (Not one
	// that was merely replaced by a newer pairing from its node.)
	var gone []string
	for id := range before {
		if !after[id] {
			gone = append(gone, id)
		}
	}
	slices.Sort(gone)
	if err == nil { // only what was written down is gone
		removeDeviceFiles(root, gone...)
	}
	return errors.Join(err, allowErr)
}
