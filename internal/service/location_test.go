// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/marcelocantos/jevons/internal/liveloc"
)

const locationDDL = `CREATE TABLE location_share (
  pk INTEGER PRIMARY KEY,
  share_id TEXT NOT NULL UNIQUE,
  recipient TEXT NOT NULL,
  started_at INTEGER NOT NULL,
  until INTEGER NOT NULL,
  link TEXT NOT NULL DEFAULT '',
  at INTEGER NOT NULL
);
CREATE TABLE location_stop (
  pk INTEGER PRIMARY KEY,
  share_id TEXT NOT NULL UNIQUE,
  at INTEGER NOT NULL
);`

type stopCall struct{ origin, id, write string }

// hostStub stands in for the public host: it records each request to take
// a share off it, and fails the first `failures` of them.
type hostStub struct {
	mu       sync.Mutex
	calls    []stopCall
	failures int
	done     chan struct{}
}

func (h *hostStub) stop(_ context.Context, origin string, share liveloc.Share) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, stopCall{origin, share.ID, share.Write})
	if h.failures > 0 {
		h.failures--
		return errors.New("unreachable")
	}
	close(h.done)
	return nil
}

// The Fold starts a share. Pippa shows it and stops it, with the Fold out
// of reach: the service takes the share off the host with the share's
// write token, trying again when the host does not answer, and both
// devices show it stopped. The service keeps no link and no position, a
// link for any other host is not followed, and the facts outlive a restart.
func TestALocationShareIsShownOnEveryDeviceAndStoppedFromAny(t *testing.T) {
	// The retry goroutine checks time.Now against the share's expiry.
	// Keep it and the devices on one clock, independent of wall time.
	synctest.Test(t, locationShareAcrossDevices)
}

func locationShareAcrossDevices(t *testing.T) {
	const relay = "https://relay.test"
	file := filepath.Join(t.TempDir(), "location-shares.json")
	host := &hostStub{failures: 1, done: make(chan struct{})}
	open := func() *sharedLocation {
		shared, err := openLocation(file, relay)
		if err != nil {
			t.Fatal(err)
		}
		shared.stop = host.stop
		return shared
	}
	type pad struct {
		l    *session
		chat *link
	}
	device := func(name string, shared *sharedLocation) pad {
		return pad{
			l: &session{chat: clientLink(t, chatDDL, true), device: clientLink(t, deviceDDL+"\n"+locationDDL, false),
				location: shared, user: &personal{dev: Device{ID: name}}},
			chat: clientLink(t, chatDDL, false),
		}
	}
	now := time.Now()
	take := func(p pad, at time.Time) {
		t.Helper()
		if _, err := p.l.takeLocation(at); err != nil {
			t.Fatal(err)
		}
	}
	held := func(p pad) string {
		t.Helper()
		directSync(t, p.l.chat, p.chat)
		return strings.Join(p.chat.column(t, "SELECT share_id || ' ' || device_id || ' ' || recipient || ' ' || until || ' ' || stopped_at || ' ' || stopped_by FROM location_sharing ORDER BY started_at"), "; ")
	}
	shared := open()
	fold, pippa := device("fold", shared), device("pippa", shared)

	share, err := liveloc.New()
	if err != nil {
		t.Fatal(err)
	}
	elsewhere, _ := liveloc.New()
	until := now.Add(time.Hour).UnixMilli()
	if err := shared.rememberMint("fold", locationCreate{ID: share.ID, Write: share.Write, Until: until}); err != nil {
		t.Fatal(err)
	}
	fold.l.device.write(t, "INSERT INTO location_share (share_id, recipient, started_at, until, link, at) VALUES (?, 'Solomon', ?, ?, ?, ?)",
		share.ID, now.UnixMilli(), until, share.Link(relay), now.UnixMilli())
	// A share whose link names some other host, one that is longer than a
	// day, and one whose id is not the link's.
	fold.l.device.write(t, "INSERT INTO location_share (share_id, recipient, started_at, until, link, at) VALUES (?, 'Elsewhere', ?, ?, ?, ?)",
		elsewhere.ID, now.UnixMilli()+1, until, elsewhere.Link("https://other.test"), now.UnixMilli())
	fold.l.device.write(t, "INSERT INTO location_share (share_id, recipient, started_at, until, link, at) VALUES ('aaaaaaaaaaaaaaaaaaaaaa', 'Forever', ?, ?, '', ?)",
		now.UnixMilli(), now.Add(25*time.Hour).UnixMilli(), now.UnixMilli())
	take(fold, now)
	take(pippa, now)
	want := share.ID + " fold Solomon " + itoa(until) + " 0 ; " + elsewhere.ID + " fold Elsewhere " + itoa(until) + " 0 "
	if got := held(pippa); got != want {
		t.Fatalf("pippa is shown\n %s\nwant\n %s", got, want)
	}
	if len(host.calls) != 0 {
		t.Fatalf("the host was asked before any stop: %v", host.calls)
	}
	// Pippa cannot restate the Fold's share, and a stop of a share nobody
	// started is nothing.
	pippa.l.device.write(t, "INSERT INTO location_share (share_id, recipient, started_at, until, link, at) VALUES (?, 'Mallory', ?, ?, '', ?)",
		share.ID, now.UnixMilli(), now.Add(20*time.Hour).UnixMilli(), now.UnixMilli())
	pippa.l.device.write(t, "INSERT INTO location_stop (share_id, at) VALUES ('bbbbbbbbbbbbbbbbbbbbbb', ?)", now.UnixMilli())
	take(pippa, now)
	if got := held(fold); got != want {
		t.Fatalf("after another device restated the share, the fold is shown\n %s", got)
	}

	// The owner stops both on Pippa, ten minutes in. The Fold is not heard from.
	time.Sleep(10 * time.Minute)
	stopped := time.Now()
	pippa.l.device.write(t, "INSERT INTO location_stop (share_id, at) VALUES (?, ?), (?, ?)", share.ID, stopped.UnixMilli(), elsewhere.ID, stopped.UnixMilli())
	take(pippa, stopped)
	select {
	case <-host.done:
	case <-time.After(time.Until(time.UnixMilli(until))):
		t.Fatal("the stopped share was not taken off the host")
	}
	host.mu.Lock()
	calls := append([]stopCall(nil), host.calls...)
	host.mu.Unlock()
	if len(calls) != 2 || calls[0] != calls[1] || calls[0] != (stopCall{relay, share.ID, share.Write}) {
		t.Fatalf("the host was asked %v, want the one share twice (the first try failed)", calls)
	}
	want = share.ID + " fold Solomon " + itoa(until) + " " + itoa(stopped.UnixMilli()) + " pippa; " +
		elsewhere.ID + " fold Elsewhere " + itoa(until) + " " + itoa(stopped.UnixMilli()) + " pippa"
	take(fold, time.Now())
	if got := held(fold); got != want {
		t.Fatalf("the fold is shown\n %s\nwant\n %s", got, want)
	}
	// A later stop from the Fold does not replace the first.
	fold.l.device.write(t, "INSERT INTO location_stop (share_id, at) VALUES (?, ?)", share.ID, stopped.UnixMilli()+5000)
	take(fold, stopped.Add(5*time.Second))
	if got := held(pippa); got != want {
		t.Fatalf("after a second stop pippa is shown\n %s", got)
	}

	// What the service keeps: no link, no secret, and no write token once
	// the host has confirmed.
	synctest.Wait()
	data, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(data), `"off_host":true`) {
		t.Fatalf("stop confirmation not saved: %v", err)
	}
	for _, secret := range []string{share.Write, strings.SplitN(share.Link(relay), "#", 2)[1], elsewhere.Write, "relay.test"} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("the service's file holds %q:\n%s", secret, data)
		}
	}
	// After a restart a returning device is shown the same, and the host is
	// not asked again.
	again := device("fold", open())
	take(again, stopped.Add(time.Minute))
	if got := held(again); got != want {
		t.Fatalf("after a restart the fold is shown\n %s", got)
	}
	// An hour after its end a share is forgotten, on every device.
	late := time.UnixMilli(until).Add(locationKept)
	take(again, late)
	if got := held(again); got != "" {
		t.Fatalf("an hour after the end the fold is still shown\n %s", got)
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	if len(host.calls) != 2 {
		t.Fatalf("the host was asked again: %v", host.calls)
	}
}

// A share that ran its time is not stopped on the host: the host deleted
// it by its own clock, and the service forgets the write token.
func TestAnEndedLocationShareNeedsNothingFromTheService(t *testing.T) {
	const relay = "https://relay.test"
	file := filepath.Join(t.TempDir(), "location-shares.json")
	shared, err := openLocation(file, relay)
	if err != nil {
		t.Fatal(err)
	}
	shared.stop = func(context.Context, string, liveloc.Share) error {
		t.Error("the host was asked to stop a share that had ended")
		return nil
	}
	l := &session{chat: clientLink(t, chatDDL, true), device: clientLink(t, deviceDDL+"\n"+locationDDL, false), location: shared, user: &personal{dev: Device{ID: "fold"}}}
	share, _ := liveloc.New()
	now := time.UnixMilli(1_797_660_000_000)
	until := now.Add(30 * time.Minute)
	if err := shared.rememberMint("fold", locationCreate{ID: share.ID, Write: share.Write, Until: until.UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	l.device.write(t, "INSERT INTO location_share (share_id, recipient, started_at, until, link, at) VALUES (?, 'Solomon', ?, ?, ?, ?)",
		share.ID, now.UnixMilli(), until.UnixMilli(), share.Link(relay), now.UnixMilli())
	if _, err := l.takeLocation(now); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(file); !strings.Contains(string(data), share.Write) {
		t.Fatal("the write token was not kept while the share ran")
	}
	// A stop written after the end changes what is shown, and asks nothing.
	l.device.write(t, "INSERT INTO location_stop (share_id, at) VALUES (?, ?)", share.ID, until.UnixMilli()+1000)
	if _, err := l.takeLocation(until.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(file); strings.Contains(string(data), share.Write) {
		t.Fatalf("the write token outlived the share:\n%s", data)
	}
}

func TestALinkDoesNotGrantAWriteToken(t *testing.T) {
	const relay = "https://relay.test"
	shared, err := openLocation("", relay)
	if err != nil {
		t.Fatal(err)
	}
	share, err := liveloc.New()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	until := now.Add(time.Hour).UnixMilli()
	changed, err := shared.note("fold", []locationShareRow{{
		ID: share.ID, Recipient: "Solomon", StartedAt: now.UnixMilli(), Until: until, Link: share.Link(relay),
	}}, nil, now)
	if err != nil || !changed {
		t.Fatalf("note: %v %v", changed, err)
	}
	if shared.shares[share.ID].Write != "" {
		t.Fatal("a link granted a write token")
	}
}

func TestAnExpiredWriteTokenIsForgottenOnOpen(t *testing.T) {
	file := filepath.Join(t.TempDir(), "location-shares.json")
	share, err := liveloc.New()
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Minute).UnixMilli()
	if err := save(file, map[string]locationFact{
		share.ID: {Device: "fold", Until: past, Write: share.Write, Minted: true},
	}); err != nil {
		t.Fatal(err)
	}
	loc, err := openLocation(file, "https://relay.test")
	if err != nil {
		t.Fatal(err)
	}
	if loc.shares[share.ID].Write != "" {
		t.Fatal("an expired write token was kept")
	}
	data, err := os.ReadFile(file)
	if err != nil || strings.Contains(string(data), share.Write) {
		t.Fatal("the expired write token stayed on disk")
	}
}

func itoa(v int64) string { return strconv.FormatInt(v, 10) }

// A service that closes while a stop is still being asked for must end it
// and wait for it: nothing writes the facts file after close returns, and
// the stop is still owed to the next service.
func TestCloseEndsAStopStillBeingAskedFor(t *testing.T) {
	share, err := liveloc.New()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "location-shares.json")
	until := time.Now().Add(time.Hour).UnixMilli()
	if err := save(file, map[string]locationFact{
		share.ID: {Device: "fold", Until: until, StoppedAt: 1, Write: share.Write, Minted: true},
	}); err != nil {
		t.Fatal(err)
	}
	loc, err := openLocation(file, "https://relay.test")
	if err != nil {
		t.Fatal(err)
	}
	asked := make(chan struct{}, 1)
	loc.stop = func(ctx context.Context, _ string, _ liveloc.Share) error {
		asked <- struct{}{}
		<-ctx.Done() // the host never answers
		return ctx.Err()
	}
	loc.pause = func(int) time.Duration { return time.Hour }
	loc.settle(time.Now())
	select {
	case <-asked:
	case <-time.After(5 * time.Second):
		t.Fatal("the owed stop was never asked for")
	}
	finished := make(chan struct{})
	go func() { loc.close(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("close did not end a stop still being asked for")
	}
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	loc.settle(time.Now()) // a closed service starts nothing
	loc.mu.Lock()
	started := len(loc.stopping)
	loc.mu.Unlock()
	if started != 0 {
		t.Fatal("a closed service started a stop")
	}
	again, err := openLocation(file, "https://relay.test")
	if err != nil {
		t.Fatal(err)
	}
	fact := again.shares[share.ID]
	if fact.OffHost || fact.Write != share.Write || fact.StoppedAt == 0 {
		t.Fatalf("the stop is no longer owed after close: %+v", fact)
	}
	after, _ := os.ReadFile(file)
	if string(before) != string(after) {
		t.Fatal("the facts changed after close")
	}
}

func TestLocationViewerFollowsPairingAndCurrentReader(t *testing.T) {
	store, err := openLocation("", "")
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	const ddl = `CREATE TABLE location_reader(pk INTEGER PRIMARY KEY, public_key TEXT NOT NULL);
CREATE TABLE location_grant(pk INTEGER PRIMARY KEY, share_id TEXT, reader TEXT, envelope TEXT);`
	pad := func(id string, chat bool) *session {
		return &session{chat: clientLink(t, chatDDL, true), device: clientLink(t, deviceDDL+"\n"+locationDDL+"\n"+ddl, false),
			location: store, user: &personal{dev: Device{ID: id, Chat: chat}}}
	}
	fold, ipad, other := pad("phone", true), pad("ipad", true), pad("other", false)
	now := time.Now()
	take := func(l *session) {
		t.Helper()
		if _, err := l.takeLocation(now); err != nil {
			t.Fatal(err)
		}
	}
	key := func(l *session) string {
		k, err := ecdh.P256().GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := x509.MarshalPKIXPublicKey(k.PublicKey())
		if err != nil {
			t.Fatal(err)
		}
		value := base64.StdEncoding.EncodeToString(raw)
		l.device.write(t, "INSERT INTO location_reader VALUES(1,?) ON CONFLICT(pk) DO UPDATE SET public_key=excluded.public_key", value)
		take(l)
		return value
	}
	want := func(l *session, sql, expected string) {
		t.Helper()
		if got := strings.Join(l.chat.column(t, sql), ","); got != expected {
			t.Fatal("wrong location capability projection", sql)
		}
	}
	share, err := liveloc.New()
	if err != nil {
		t.Fatal(err)
	}
	end := now.Add(time.Hour).UnixMilli()
	if err := store.rememberMint("phone", locationCreate{ID: share.ID, Until: end, Write: share.Write}); err != nil {
		t.Fatal(err)
	}
	fold.device.write(t, "INSERT INTO location_share(share_id,recipient,started_at,until,at) VALUES(?,'Sam',?,?,?)", share.ID, now.UnixMilli(), end, now.UnixMilli())
	key(other)
	first := key(ipad)
	take(fold)
	want(fold, "SELECT public_key FROM location_viewer", first)
	wrapped := base64.StdEncoding.EncodeToString(make([]byte, 91+12+32+16))
	grant := func(l *session, viewer string) {
		l.device.write(t, "INSERT INTO location_grant(share_id,reader,envelope) VALUES(?,?,?)", share.ID, viewer, wrapped)
		take(l)
		take(ipad)
	}
	const access = "SELECT envelope FROM location_access"
	grant(ipad, first)
	want(ipad, access, "")
	grant(fold, first)
	want(ipad, access, wrapped)
	want(fold, access, "")
	second := key(ipad)
	take(fold)
	want(fold, "SELECT public_key FROM location_viewer", second)
	want(ipad, access, "")
	grant(fold, second)
	want(ipad, access, wrapped)
	ipad.device.write(t, "INSERT INTO location_stop(share_id,at) VALUES(?,?)", share.ID, now.UnixMilli())
	take(ipad)
	take(fold)
	want(ipad, access, "")
	want(fold, "SELECT public_key FROM location_viewer", "")
}

func TestLocationTopicsIncludeUnobservedAndExpiredWindows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store, err := openLocation("", "")
		if err != nil {
			t.Fatal(err)
		}
		defer store.close()
		f := &topicFeed{}
		share, err := liveloc.New()
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		row := locationShareRow{ID: share.ID, Recipient: "Sam", StartedAt: now.UnixMilli(), Until: now.Add(time.Minute).UnixMilli()}
		name := "context:location/" + share.ID
		if _, err := store.note("phone", []locationShareRow{row}, map[string]int64{share.ID: now.UnixMilli()}, now); err != nil {
			t.Fatal(err)
		}
		store.recordInterruption(share.ID, "gone", "phone")
		if err := store.projectShares(f); err != nil {
			t.Fatal(err)
		}
		if len(f.state.Context) != 1 || !strings.Contains(f.state.Context[name+"/ended"].Summary, "server ended") {
			t.Fatal("a whole share between snapshots was lost")
		}
		next, err := liveloc.New()
		if err != nil {
			t.Fatal(err)
		}
		row.ID = next.ID
		if _, err := store.note("phone", []locationShareRow{row}, nil, now); err != nil {
			t.Fatal(err)
		}
		if err := store.projectShares(f); err != nil {
			t.Fatal(err)
		}
		name = "context:location/" + next.ID
		if f.state.Context[name].Title != "Live location" || store.nextDeadline(0) != row.Until {
			t.Fatal("missing live topic or deadline")
		}
		time.Sleep(time.Until(time.UnixMilli(store.nextDeadline(0))))
		if changed, err := store.note("", nil, nil, time.Now()); err != nil || !changed {
			t.Fatal("alarm did not publish expiry", err)
		}
		if err := store.projectShares(f); err != nil {
			t.Fatal(err)
		}
		if _, ok := f.state.Context[name]; ok || len(f.state.Context) != 1 {
			t.Fatal("expiry left a topic for a share that ended without trouble", f.state.Context)
		}
	})
}
