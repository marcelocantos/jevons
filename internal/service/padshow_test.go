// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"strings"
	"testing"
	"time"
)

func TestPadAddress(t *testing.T) {
	for _, tc := range []struct{ raw, address, bad string }{
		{"topic/spec-battery", "topic/spec-battery", ""},
		{"jevons:settings/voice/pause", "settings/voice/pause", ""},
		{" car/on ", "car/on", ""},
		{"Battery expert", "Battery expert", ""},
		{"topic/notice:jevons/disk", "topic/notice:jevons/disk", ""},
		{"", "", "give the address"},
		{"jevons:", "", "give the address"},
		{"https://example.com/", "", "web address"},
		{"topic/a\nb", "", "character"},
		{"topic/a\u202eb", "", "character"},
		{"[[car]]", "", "character"},
		{"topic/x|words", "", "character"},
		{strings.Repeat("a", maxPadAddress+1), "", "too long"},
	} {
		address, problem := padAddress(tc.raw)
		if address != tc.address || (tc.bad == "") != (problem == "") || !strings.Contains(problem, tc.bad) {
			t.Errorf("%q: address %q, problem %q; want %q, problem with %q", tc.raw, address, problem, tc.address, tc.bad)
		}
	}
}

// A place to show is a row in the pad's chat database that the pad answers
// in its own, as a page to open is, in a state of its own: no pad opens a
// browser for it, an older bundle leaves it alone, and it holds up nothing.
func TestAPlaceToShowIsAFactThePadAnswers(t *testing.T) {
	s, root := openLinksServer(t)
	fold := s.openFor(t, "fold")
	run := func(cmd OpenCommand) (OpenStatus, error) { return ControlOpen(root, cmd) }
	for _, bad := range []string{"", "https://example.com/", "topic/a\tb"} {
		if r, err := run(OpenCommand{Op: "show", URL: bad, Device: "fold"}); err == nil {
			t.Errorf("%q was asked for: %+v", bad, r)
		}
	}
	r, err := run(OpenCommand{Op: "show", URL: "jevons:topic/spec-battery", Device: "fold"})
	if err != nil || r.State != openShow || r.Done() || r.Host != "topic/spec-battery" || r.Deadline-r.Requested != openWindow.Milliseconds() {
		t.Fatalf("%+v %v", r, err)
	}
	read := func(sql string) string {
		t.Helper()
		fold.mu.Lock()
		defer fold.mu.Unlock()
		pad := clientLink(t, chatBaseDDL, false)
		directSync(t, fold.chat, pad)
		return pad.scalar(t, sql)
	}
	if got := read("SELECT url || '|' || state FROM open_request WHERE request_id = '" + r.ID + "'"); got != "jevons:topic/spec-battery|show" {
		t.Fatalf("pad sees %q", got)
	}
	// It is not a page: nothing a pad opens by itself, or puts on a card, is written.
	if got := read("SELECT count(*) FROM open_request WHERE state IN ('requested', 'asked')"); got != "0" {
		t.Fatalf("%s rows a pad would open in a browser", got)
	}
	// It holds up neither kind of page, and neither holds it up.
	if own, err := run(OpenCommand{Op: "open", URL: "https://example.com/own", Device: "fold"}); err != nil || own.State != openRequested {
		t.Fatalf("%+v %v", own, err)
	}

	// A later request takes the place of one the pad has not taken.
	r2, err := run(OpenCommand{Op: "show", URL: "settings/voice", Device: "fold"})
	if err != nil || r2.State != openShow {
		t.Fatalf("%+v %v", r2, err)
	}
	if got, _ := run(OpenCommand{Op: "status", ID: r.ID}); got.State != openLapsed || !strings.Contains(got.Reason, "later request") {
		t.Fatalf("the first: %+v", got)
	}
	if got := read("SELECT count(*) FROM open_request WHERE state = 'show'"); got != "1" {
		t.Fatalf("%s requests wait", got)
	}

	// A claim is not an end; opened may come with a word of how.
	padOutcome(t, fold, r2.ID, "claimed", "")
	if got, _ := run(OpenCommand{Op: "status", ID: r2.ID}); got.State != openShow {
		t.Fatal("claimed", got)
	}
	padOutcome(t, fold, r2.ID, "opened", "“Old thing” is put away. Wake it from this list.\n")
	if got, _ := run(OpenCommand{Op: "status", ID: r2.ID}); got.State != openOpened || got.Reason != "“Old thing” is put away. Wake it from this list." {
		t.Fatalf("%+v", got)
	}

	// A refusal says why.
	r3, err := run(OpenCommand{Op: "show", URL: "topic/gone", Device: "fold"})
	if err != nil {
		t.Fatal(err)
	}
	padOutcome(t, fold, r3.ID, "refused", "That isn’t on this pad now.")
	if got, _ := run(OpenCommand{Op: "status", ID: r3.ID}); got.State != openRefused || got.Reason != "That isn’t on this pad now." {
		t.Fatalf("%+v", got)
	}

	// Nobody took it in two minutes: it lapses.
	r4, err := run(OpenCommand{Op: "show", URL: "car/on", Device: "fold"})
	if err != nil {
		t.Fatal(err)
	}
	if late, err := s.controlOpen(OpenCommand{Op: "status", ID: r4.ID}, time.UnixMilli(r4.Deadline)); err != nil || late.State != openLapsed || late.Reason == "" {
		t.Fatalf("%+v %v", late, err)
	}
}
