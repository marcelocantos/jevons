// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const revokeRequestDDL = `CREATE TABLE revoke_request (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  device TEXT NOT NULL,
  at INTEGER NOT NULL
);`

type revokePad struct {
	l *session
	s *Server
	d Device
}

// revokeFixture is a service with these devices paired (the first is the
// pad under test) and revoke_devices naming the devices in allowed (by
// index), each with a stand-in conversation file.
type revokeFixture struct {
	t     *testing.T
	root  string
	s     *Server
	pads  []*revokePad
	nodes map[string]string // device id → tailnet node
}

func newRevokeFixture(t *testing.T, names []string, allowed ...int) *revokeFixture {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	f := &revokeFixture{t: t, root: root, nodes: map[string]string{}}
	// The second device pairs from a tailnet node, which a revoke takes off the allow-list.
	cfg := map[string]any{"tailnet_pairing": TailnetPairing{User: "owner@example.invalid", Nodes: []string{"nNODE2", "nNODE3"}}}
	if err := save(filepath.Join(root, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	r := Registry{Root: root}
	var devs []Device
	for i, name := range names {
		var d Device
		var err error
		if i == 1 {
			d, _, err = r.pairNode("nNODE2", name, func(*devices) error { return nil })
			f.nodes[d.ID] = "nNODE2"
		} else {
			code, ierr := r.Issue()
			if ierr != nil {
				t.Fatal(ierr)
			}
			d, _, err = r.redeem(code, name)
			if err == nil {
				err = r.Set(d.ID, "on")
			}
		}
		if err != nil {
			t.Fatal(err)
		}
		keepChat(t, root, d.ID)
		devs = append(devs, d)
	}
	// As the service reads them: chat on.
	again, err := r.Devices()
	if err != nil {
		t.Fatal(err)
	}
	for i, d := range devs {
		for _, g := range again {
			if g.ID == d.ID {
				devs[i] = g
			}
		}
	}
	var ids []string
	for _, i := range allowed {
		ids = append(ids, devs[i].ID)
	}
	s := &Server{config: Config{RevokeDevices: ids}, registry: r, sessions: map[string]*session{}, revokeNudge: make(chan struct{}, 1)}
	f.s = s
	for _, d := range devs {
		l := &session{
			user:   &personal{service: s, dev: d},
			chat:   clientLink(t, chatDDL, true),
			device: clientLink(t, deviceDDL+"\n"+revokeRequestDDL, false),
		}
		s.sessions[d.ID] = l
		f.pads = append(f.pads, &revokePad{l: l, s: s, d: d})
	}
	t.Cleanup(func() {
		// The goroutine a revoke starts writes into the sessions: let it end.
		time.Sleep(50 * time.Millisecond)
	})
	return f
}

func (p *revokePad) sync(t *testing.T, now time.Time) {
	t.Helper()
	p.l.mu.Lock()
	err := p.l.takeRevokeRequests(now)
	p.l.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
}

func (p *revokePad) ask(t *testing.T, id, device string, at, now time.Time) {
	t.Helper()
	p.l.device.write(t, "INSERT INTO revoke_request (id, device, at) VALUES (?, ?, ?)", id, device, at.UnixMilli())
	p.sync(t, now)
}

func (p *revokePad) answer(t *testing.T, id string) string {
	t.Helper()
	p.l.mu.Lock()
	defer p.l.mu.Unlock()
	var got string
	for r := range p.l.chat.db.Rows("SELECT state || ':' || problem FROM revoke_answer WHERE request = ?", id) {
		got = r.Text(0)
	}
	return got
}

func (p *revokePad) listed(t *testing.T) string {
	t.Helper()
	p.l.mu.Lock()
	defer p.l.mu.Unlock()
	var out []string
	for r := range p.l.chat.db.Rows("SELECT id || '=' || name || '/' || self FROM paired_device ORDER BY id") {
		out = append(out, r.Text(0))
	}
	return strings.Join(out, ",")
}

func (f *revokeFixture) tokenWorks(t *testing.T, d Device) bool {
	t.Helper()
	ok := false
	_ = f.s.registry.access(false, func(ds *devices) error {
		for _, dev := range ds.Paired {
			ok = ok || dev.ID == d.ID
		}
		return nil
	})
	return ok
}

// Only a device the owner named is shown the paired devices; it sees which
// is itself; a device that is not named sees none.
func TestARevokingDeviceIsShownThePairedDevices(t *testing.T) {
	f := newRevokeFixture(t, []string{"Fold", "iPad", "Tablet"}, 0)
	now := time.Now()
	for _, p := range f.pads {
		p.sync(t, now)
	}
	want := []string{f.pads[0].d.ID + "=Fold/1", f.pads[1].d.ID + "=iPad/0", f.pads[2].d.ID + "=Tablet/0"}
	got := f.pads[0].listed(t)
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("the named device sees %q, lacks %q", got, w)
		}
	}
	for _, p := range f.pads[1:] {
		if got := p.listed(t); got != "" {
			t.Errorf("a device not named sees %q", got)
		}
	}
}

// A tap ends the other device's pairing as `jevons revoke` does: the token
// is gone at once, its node leaves the allow-list, its conversation is
// deleted, and the list the other devices are shown no longer has it. The
// request is answered once.
func TestARevokeFromAnotherDeviceEndsThePairing(t *testing.T) {
	f := newRevokeFixture(t, []string{"Fold", "iPad", "Tablet"}, 0, 2)
	fold, ipad, tablet := f.pads[0], f.pads[1], f.pads[2]
	now := time.Now()
	fold.sync(t, now)
	tablet.sync(t, now)
	fold.ask(t, "r1", ipad.d.ID, now, now)
	if got := fold.answer(t, "r1"); got != "revoked:" {
		t.Fatalf("answer %q", got)
	}
	if f.tokenWorks(t, ipad.d) || !f.tokenWorks(t, fold.d) || !f.tokenWorks(t, tablet.d) {
		t.Error("only the revoked device is cut off")
	}
	if exists(chatDatabasePath(f.root, ipad.d.ID)) {
		t.Error("the revoked device's conversation was kept")
	}
	if !exists(chatDatabasePath(f.root, tablet.d.ID)) || !exists(chatDatabasePath(f.root, fold.d.ID)) {
		t.Error("another device's conversation was deleted")
	}
	var cfg Config
	if err := readPrivate(filepath.Join(f.root, "jevons.json"), &cfg); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(cfg.TailnetPairing.Nodes, ","), "nNODE2") || !strings.Contains(strings.Join(cfg.TailnetPairing.Nodes, ","), "nNODE3") {
		t.Errorf("the node leaves the allow-list, and only it: %v", cfg.TailnetPairing.Nodes)
	}
	// The list is written again, here and to the other named device.
	deadline := time.Now().Add(patience)
	for !(!strings.Contains(fold.listed(t), ipad.d.ID) && !strings.Contains(tablet.listed(t), ipad.d.ID)) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if strings.Contains(fold.listed(t), ipad.d.ID) || strings.Contains(tablet.listed(t), ipad.d.ID) {
		t.Errorf("the list still has the revoked device: %q / %q", fold.listed(t), tablet.listed(t))
	}
	// Answered once: the same row again does nothing, and a log of what
	// happened is not acted on twice.
	fold.sync(t, now)
	if n := fold.l.chat.scalar(t, "SELECT count(*) FROM revoke_answer"); n != "1" {
		t.Errorf("answers: %s", n)
	}
}

// What is refused, and why.
func TestARevokeRequestIsRefusedWhenItShouldBe(t *testing.T) {
	f := newRevokeFixture(t, []string{"Fold", "iPad", "Tablet"}, 0)
	fold, ipad, tablet := f.pads[0], f.pads[1], f.pads[2]
	now := time.Now()
	fold.sync(t, now)
	cases := []struct {
		id, device string
		at         time.Time
		want       string
	}{
		{"self", fold.d.ID, now, "refused:This is the device you are holding"},
		{"old", ipad.d.ID, now.Add(-revokeFresh - time.Second), "refused:That tap is too old"},
		{"ahead", ipad.d.ID, now.Add(revokeAhead + time.Minute), "refused:That tap is dated ahead"},
		{"nothing", "", now, "refused:The request was not understood"},
	}
	for _, c := range cases {
		fold.ask(t, c.id, c.device, c.at, now)
		if got := fold.answer(t, c.id); !strings.HasPrefix(got, c.want) {
			t.Errorf("%s: %q, want %q…", c.id, got, c.want)
		}
	}
	if !f.tokenWorks(t, fold.d) || !f.tokenWorks(t, ipad.d) || !f.tokenWorks(t, tablet.d) {
		t.Error("a refused request cut someone off")
	}
	// A device that is gone already is as asked, not an error.
	fold.ask(t, "gone", "no-such-device", now, now)
	if got := fold.answer(t, "gone"); got != "revoked:" {
		t.Errorf("a device already gone: %q", got)
	}
	// A device the owner did not name may not, whatever it writes.
	ipad.sync(t, now)
	ipad.ask(t, "sneak", tablet.d.ID, now, now)
	if got := ipad.answer(t, "sneak"); !strings.HasPrefix(got, "refused:This device is not set up") {
		t.Errorf("an unnamed device: %q", got)
	}
	if !f.tokenWorks(t, tablet.d) {
		t.Error("an unnamed device cut another off")
	}
}

// Dropping a request row drops its answer; a pad that is old (no table) is left alone.
func TestRevokeAnswersGoWithTheirRequests(t *testing.T) {
	f := newRevokeFixture(t, []string{"Fold", "iPad"}, 0)
	fold := f.pads[0]
	now := time.Now()
	fold.ask(t, "r1", "no-such-device", now, now)
	fold.l.device.write(t, "DELETE FROM revoke_request")
	fold.sync(t, now)
	if n := fold.l.chat.scalar(t, "SELECT count(*) FROM revoke_answer"); n != "0" {
		t.Errorf("answers kept for a dropped request: %s", n)
	}
	old := &session{user: &personal{service: f.s, dev: f.pads[1].d}, chat: clientLink(t, chatDDL, true), device: clientLink(t, deviceDDL, false)}
	old.mu.Lock()
	err := old.takeRevokeRequests(now)
	old.mu.Unlock()
	if err != nil {
		t.Errorf("a pad that has no revoke table: %v", err)
	}
	// The setting reads as the owner writes it.
	var c Config
	if err := json.Unmarshal([]byte(`{"revoke_devices":["a","b"]}`), &c); err != nil || len(c.RevokeDevices) != 2 {
		t.Errorf("revoke_devices: %v %v", c.RevokeDevices, err)
	}
}
