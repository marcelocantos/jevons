// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"strings"
	"testing"
	"time"
)

func TestOpenURLProblem(t *testing.T) {
	for _, tc := range []struct {
		raw, host string
		bad       string // part of the problem, "" when it is fine
	}{
		{"https://vellum.example.ts.net/view?path=a", "vellum.example.ts.net", ""},
		{"HTTPS://Example.COM:8443/x#y", "example.com", ""},
		{"https://[::1]:3000/", "::1", ""},
		{"http://example.com/", "", "only https"},
		{"ftp://example.com/", "", "only https"},
		{"javascript:alert(1)", "", "only https"},
		{"intent://scan/#Intent;scheme=zxing;end", "", "only https"},
		{"file:///etc/passwd", "", "only https"},
		{"https://user:pw@example.com/", "", "credentials"},
		{"https://user@example.com/", "", "credentials"},
		{"https:///path", "", "no host"},
		{"https://example.com/a b", "", "space"},
		{"https://example.com/\n", "", "space"},
		{"", "", "give the address"},
		{"https://" + strings.Repeat("a", maxOpenURL), "", "too long"},
	} {
		host, problem := openURLProblem(tc.raw)
		if (tc.bad == "") != (problem == "") || (tc.bad != "" && !strings.Contains(problem, tc.bad)) || (tc.bad == "" && host != tc.host) {
			t.Errorf("%.40q: host %q, problem %q; want host %q, problem with %q", tc.raw, host, problem, tc.host, tc.bad)
		}
		// A problem never repeats the address: it can carry a secret.
		if strings.Contains(problem, "pw@") || strings.Contains(problem, "passwd") {
			t.Errorf("problem repeats the address: %q", problem)
		}
	}
}

func openLinksServer(t *testing.T) (*Server, string) {
	t.Helper()
	s, root := locationServer(t)
	return s, root
}

// padOutcome is what the pad writes in its own database.
func padOutcome(t *testing.T, l *session, id, outcome, reason string) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.device.write(t, "CREATE TABLE IF NOT EXISTS open_outcome (pk INTEGER PRIMARY KEY, request_id TEXT NOT NULL UNIQUE, outcome TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '', at INTEGER NOT NULL)")
	l.device.write(t, "INSERT INTO open_outcome(request_id, outcome, reason, at) VALUES (?, ?, ?, 1) ON CONFLICT(request_id) DO UPDATE SET outcome = excluded.outcome, reason = excluded.reason", id, outcome, reason)
	l.deviceColumns = nil
}

func TestOpenRequestIsAFactThePadAnswers(t *testing.T) {
	s, root := openLinksServer(t)
	run := func(cmd OpenCommand) (OpenStatus, error) { return ControlOpen(root, cmd) }
	fold := s.openFor(t, "fold")
	s.openFor(t, "other")
	const page = "https://vellum.example.ts.net/view?path=notes.md"

	for _, bad := range []OpenCommand{
		{Op: "open", URL: "http://vellum.example.ts.net/"},
		{Op: "open", URL: "https://user:pw@vellum.example.ts.net/"},
		{Op: "open", URL: ""},
		{Op: "open", URL: page, Device: "nobody"},
		{Op: "status"},
		{Op: "status", ID: "nothing"},
		{Op: "delete", URL: page},
	} {
		if r, err := run(bad); err == nil {
			t.Fatalf("accepted %+v: %+v", bad, r)
		}
	}

	// Fold is in front; the other pad was used earlier.
	other := s.openFor(t, "other")
	now := time.Now()
	for l, view := range map[*session][2]int64{fold: {now.UnixMilli(), 1}, other: {now.Add(-time.Hour).UnixMilli(), 0}} {
		l.mu.Lock()
		l.device.write(t, "CREATE TABLE IF NOT EXISTS device_view (pk INTEGER PRIMARY KEY, seen_position INTEGER NOT NULL, updated_at INTEGER NOT NULL, foreground INTEGER NOT NULL DEFAULT 0)")
		l.device.write(t, "INSERT INTO device_view(pk, seen_position, updated_at, foreground) VALUES (1, 0, ?, ?)", view[0], view[1])
		l.deviceColumns = nil
		if err := l.observeUse(); err != nil {
			t.Fatal(err)
		}
		l.mu.Unlock()
	}
	r, err := run(OpenCommand{Op: "open", URL: page})
	if err != nil {
		t.Fatal(err)
	}
	if r.Device != "fold" || r.State != openRequested || r.Host != "vellum.example.ts.net" || r.ID == "" || r.Deadline-r.Requested != openWindow.Milliseconds() {
		t.Fatalf("%+v", r)
	}
	// The status line never repeats the address.
	if strings.Contains(r.Host, "notes") {
		t.Fatal(r)
	}

	// The row is in the pad's chat database, with the address; the other pad's has none.
	read := func(l *session, sql string) string {
		t.Helper()
		l.mu.Lock()
		defer l.mu.Unlock()
		pad := clientLink(t, chatBaseDDL, false)
		directSync(t, l.chat, pad)
		return pad.scalar(t, sql)
	}
	if got := read(fold, "SELECT url || '|' || state FROM open_request WHERE request_id = '"+r.ID+"'"); got != page+"|requested" {
		t.Fatalf("pad sees %q", got)
	}
	if got := read(other, "SELECT count(*) FROM open_request"); got != "0" {
		t.Fatalf("other pad sees %s", got)
	}

	// One at a time.
	if _, err := run(OpenCommand{Op: "open", URL: page}); err == nil || !strings.Contains(err.Error(), "already waiting") {
		t.Fatalf("second request: %v", err)
	}
	if got, err := run(OpenCommand{Op: "status", ID: r.ID}); err != nil || got.State != openRequested {
		t.Fatal(got, err)
	}

	// A claim is not an end.
	padOutcome(t, fold, r.ID, "claimed", "")
	if got, _ := run(OpenCommand{Op: "status", ID: r.ID}); got.State != openRequested {
		t.Fatal("claimed", got)
	}
	padOutcome(t, fold, r.ID, "opened", "")
	got, err := run(OpenCommand{Op: "status", ID: r.ID})
	if err != nil || got.State != openOpened {
		t.Fatal(got, err)
	}
	if got := read(fold, "SELECT state FROM open_request WHERE request_id = '"+r.ID+"'"); got != "opened" {
		t.Fatalf("row says %q", got)
	}

	// A refusal says why; the next request is allowed again.
	r2, err := run(OpenCommand{Op: "open", URL: page, Device: "fold"})
	if err != nil {
		t.Fatal(err)
	}
	padOutcome(t, fold, r2.ID, "refused", "nothing on this device opened it\n")
	if got, _ := run(OpenCommand{Op: "status", ID: r2.ID}); got.State != openRefused || got.Reason != "nothing on this device opened it" {
		t.Fatalf("%+v", got)
	}

	// Nobody took it in two minutes: it lapses, and an outcome that arrives
	// after that still counts.
	r3, err := run(OpenCommand{Op: "open", URL: page, Device: "fold"})
	if err != nil {
		t.Fatal(err)
	}
	late, err := s.controlOpen(OpenCommand{Op: "status", ID: r3.ID}, time.UnixMilli(r3.Deadline))
	if err != nil || late.State != openLapsed || late.Reason == "" {
		t.Fatalf("%+v %v", late, err)
	}
	if got := read(fold, "SELECT state FROM open_request WHERE request_id = '"+r3.ID+"'"); got != "lapsed" {
		t.Fatalf("row says %q", got)
	}
	padOutcome(t, fold, r3.ID, "opened", "")
	if got, _ := run(OpenCommand{Op: "status", ID: r3.ID}); got.State != openOpened {
		t.Fatalf("late outcome: %+v", got)
	}
}

// Mythos, B2: a link an agent wants opened waits for the owner's tap. The
// service writes it in a state no pad opens by itself, and it lapses.
func TestAnAgentsLinkWaitsForATap(t *testing.T) {
	s, root := openLinksServer(t)
	fold := s.openFor(t, "fold")
	run := func(cmd OpenCommand) (OpenStatus, error) { return ControlOpen(root, cmd) }
	for _, bad := range []string{"http://example.com/", "https://ex\u0430mple.com/", "https://example.com/\u202etxt", "https://example.com/\u200b", "https://user:pw@example.com/", ""} {
		if r, err := run(OpenCommand{Op: "ask", URL: bad, Device: "fold"}); err == nil {
			t.Errorf("%q was put on a card: %+v", bad, r)
		}
	}
	r, err := run(OpenCommand{Op: "ask", URL: "https://example.com/a?b=c", Device: "fold"})
	if err != nil || r.State != openAsked || r.Done() || r.Deadline-r.Requested != openAskWindow.Milliseconds() {
		t.Fatalf("%+v %v", r, err)
	}
	requested := func() int {
		fold.mu.Lock()
		defer fold.mu.Unlock()
		rows, err := fold.openRequests("WHERE state = ?", openRequested)
		if err != nil {
			t.Fatal(err)
		}
		return len(rows)
	}
	if requested() != 0 {
		t.Fatal("the pad would open it by itself")
	}
	if _, err := run(OpenCommand{Op: "ask", URL: "https://example.com/2", Device: "fold"}); err == nil || !strings.Contains(err.Error(), "owner's tap") {
		t.Fatalf("a second card: %v", err)
	}
	// It does not hold up a page the owner asked for, nor become one.
	if own, err := run(OpenCommand{Op: "open", URL: "https://example.com/own", Device: "fold"}); err != nil || own.State != openRequested {
		t.Fatalf("%+v %v", own, err)
	}
	if got, _ := run(OpenCommand{Op: "status", ID: r.ID}); got.State != openAsked {
		t.Fatalf("%+v", got)
	}
	padOutcome(t, fold, r.ID, "refused", "the owner chose not to open it")
	if got, _ := run(OpenCommand{Op: "status", ID: r.ID}); got.State != openRefused || got.Reason != "the owner chose not to open it" {
		t.Fatalf("%+v", got)
	}
	// Untapped, it lapses and says so.
	r, err = run(OpenCommand{Op: "ask", URL: "https://example.com/3", Device: "fold"})
	if err != nil {
		t.Fatal(err)
	}
	if late, err := s.controlOpen(OpenCommand{Op: "status", ID: r.ID}, time.UnixMilli(r.Deadline)); err != nil || late.State != openLapsed || !strings.Contains(late.Reason, "did not tap") {
		t.Fatalf("%+v %v", late, err)
	}
}

func TestOpenGoesToThePadUsedMostRecently(t *testing.T) {
	s, _ := openLinksServer(t)
	fold, other := s.openFor(t, "fold"), s.openFor(t, "other")
	now := time.Now()
	mark := func(l *session, used time.Time, front int) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.device.write(t, "CREATE TABLE IF NOT EXISTS device_view (pk INTEGER PRIMARY KEY, seen_position INTEGER NOT NULL, updated_at INTEGER NOT NULL, foreground INTEGER NOT NULL DEFAULT 0)")
		l.device.write(t, "INSERT INTO device_view(pk, seen_position, updated_at, foreground) VALUES (1, 0, ?1, ?2) ON CONFLICT(pk) DO UPDATE SET updated_at = ?1, foreground = ?2", used.UnixMilli(), front)
		l.deviceColumns = nil
		if err := l.observeUse(); err != nil {
			t.Fatal(err)
		}
	}
	pick := func(want string) string {
		t.Helper()
		d, err := s.openDevice(want, now)
		if err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	mark(fold, now.Add(-time.Hour), 0)
	mark(other, now.Add(-time.Minute), 0)
	if got := pick(""); got != "other" {
		t.Fatalf("left most recently: %s", got)
	}
	// In front beats having left a moment ago, while the pad is in touch.
	mark(fold, now.Add(-time.Hour), 1)
	fold.mu.Lock()
	fold.lastChat = now
	fold.mu.Unlock()
	if got := pick(""); got != "fold" {
		t.Fatalf("in front: %s", got)
	}
	// A pad that said it was in front and has not been heard from since was
	// killed there, or is gone: it counts from when it came to the front.
	fold.mu.Lock()
	fold.lastChat = now.Add(-openInTouch - time.Minute)
	fold.mu.Unlock()
	if got := pick(""); got != "other" {
		t.Fatalf("in front but silent: %s", got)
	}
	fold.mu.Lock()
	fold.lastChat = now
	fold.mu.Unlock()
	// A name or an id chooses, whatever was used last.
	if pick("other") != "other" || pick("fold") != "fold" || pick("fOLD") != "other" /* a name, not an id */ {
		t.Fatal("named pad")
	}
	// A clock far in the future does not win.
	mark(other, now.Add(24*time.Hour), 0)
	if got := pick(""); got != "fold" {
		t.Fatalf("clock ahead: %s", got)
	}
}

func TestOpenRequestsAreForgottenAfterADay(t *testing.T) {
	s, root := openLinksServer(t)
	r, err := ControlOpen(root, OpenCommand{Op: "open", URL: "https://example.com/", Device: "fold"})
	if err != nil {
		t.Fatal(err)
	}
	later := time.UnixMilli(r.Requested).Add(openKept + time.Minute)
	if _, err := s.controlOpen(OpenCommand{Op: "status", ID: r.ID}, later); err != nil {
		t.Fatal(err)
	}
	// Settled as lapsed, then a new request clears the old one out.
	if _, err := s.controlOpen(OpenCommand{Op: "open", URL: "https://example.com/", Device: "fold"}, later); err != nil {
		t.Fatal(err)
	}
	if _, err := s.controlOpen(OpenCommand{Op: "status", ID: r.ID}, later); err == nil {
		t.Fatal("a day-old request is still kept")
	}
}
