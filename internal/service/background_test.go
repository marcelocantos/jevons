// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// A component's goroutines end with it: stop cancels their context, waits for
// each, and refuses new ones; calling it again, or on nothing, is harmless.
func TestBackgroundStopWaitsForWhatItStartedAndRefusesMore(t *testing.T) {
	synctest.Test(t, backgroundStopWaitsForWhatItStartedAndRefusesMore)
}

func backgroundStopWaitsForWhatItStartedAndRefusesMore(t *testing.T) {
	g := newBackground()
	var finished atomic.Int32
	started := make(chan struct{})
	if !g.start(func(ctx context.Context) {
		close(started)
		<-ctx.Done()
		time.Sleep(time.Second) // fake time advances only once stop is waiting
		finished.Add(1)
	}) {
		t.Fatal("a running background refused work")
	}
	<-started
	g.stop()
	if finished.Load() != 1 {
		t.Fatal("stop returned before the goroutine finished")
	}
	if g.start(func(context.Context) { finished.Add(1) }) {
		t.Fatal("a stopped background took more work")
	}
	g.stop()
	(*background)(nil).stop()
	if finished.Load() != 1 {
		t.Fatalf("finished %d", finished.Load())
	}
}

// The Mac's part of a tap can be slow (cmux, an osascript, spyder). A book
// that is stopped while it is going cancels it, waits for it, writes nothing
// to the session, and leaves the answer "opening" for the next process to
// refuse as interrupted.
func TestAStoppedTerminalBookEndsAnOpenInFlightAndWritesNothingAfter(t *testing.T) {
	pad, s := terminalFixture(t, goLiveTopics(), []string{"fold"}, "fold", nil)
	began := make(chan struct{})
	var cancelled atomic.Bool
	s.terminal.open = func(ctx context.Context, job terminalJob) (terminalOpened, error) {
		close(began)
		<-ctx.Done()
		cancelled.Store(true)
		return terminalOpened{}, ctx.Err()
	}
	pad.ask(t, "r1", "go-live", "", 1, terminalDigest(goLive, true, ""), time.Now())
	select {
	case <-began:
	case <-time.After(patience):
		t.Fatal("the open never began")
	}
	done := make(chan struct{})
	go func() { s.terminal.stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(patience):
		t.Fatal("stop did not return: the open in flight was not cancelled")
	}
	if !cancelled.Load() {
		t.Fatal("the open was not told to stop")
	}
	pad.l.mu.Lock()
	state := pad.l.chat.scalar(t, "SELECT state FROM terminal_open WHERE request = 'r1'")
	pad.l.mu.Unlock()
	if state != "opening" {
		t.Fatalf("a stopped book wrote %q to the session", state)
	}
	// And it takes no more: a tap after stop is left unanswered, not opened.
	before := len(pad.typed())
	pad.ask(t, "r2", "go-live", "q1", 1, terminalDigest("brew install jq", true, ""), time.Now().Add(3*time.Second))
	if len(pad.typed()) != before {
		t.Fatal("a stopped book opened a window")
	}
}

// The same for Play: a launch in flight when the book stops is cancelled and
// waited for, and writes nothing after.
func TestAStoppedPlayBookEndsALaunchInFlightAndWritesNothingAfter(t *testing.T) {
	pad := playFixture(t, []playGame{{Name: "kitebuggy"}}, map[string]string{"fold": "Fold"}, "fold", nil)
	began := make(chan struct{})
	pad.s.play.launch = func(ctx context.Context, device, game string) (string, error) {
		close(began)
		<-ctx.Done()
		return "", ctx.Err()
	}
	now := time.Now()
	pad.ask(t, "r1", "kitebuggy", now, now)
	select {
	case <-began:
	case <-time.After(patience):
		t.Fatal("the launch never began")
	}
	done := make(chan struct{})
	go func() { pad.s.play.stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(patience):
		t.Fatal("stop did not return: the launch in flight was not cancelled")
	}
	pad.l.mu.Lock()
	state := pad.l.chat.scalar(t, "SELECT state FROM play_launch WHERE request = 'r1'")
	pad.l.mu.Unlock()
	if !strings.HasPrefix(state, "starting") {
		t.Fatalf("a stopped book wrote %q to the session", state)
	}
}
