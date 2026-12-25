// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// A watch with its own clock and timer, writing as it goes: what was raised
// and cleared, in order.
type watchedBundles struct {
	*bundleWatch
	at      time.Time
	timers  []func()
	pending []func()
	changes []NoticeChange
	fail    error
}

func watchBundles() *watchedBundles {
	t := &watchedBundles{at: time.UnixMilli(1_800_000_000_000)}
	t.bundleWatch = &bundleWatch{
		pads: map[string]*bundleDecline{},
		now:  func() time.Time { return t.at },
		after: func(_ time.Duration, f func()) func() bool {
			t.timers = append(t.timers, f)
			return func() bool { return true }
		},
		change: func(n NoticeChange) error {
			if t.fail != nil {
				return t.fail
			}
			if err := n.validate(); err != nil {
				return err
			}
			t.changes = append(t.changes, n)
			return nil
		},
		// The service writes on a goroutine of its own; here each write waits
		// for the observation that asked for it to return, as it would there.
		run: func(f func()) { t.pending = append(t.pending, f) },
	}
	return t
}

func (t *watchedBundles) see(device, name string, a bundleAccount) {
	t.observe(device, name, a)
	t.drain()
}

func (t *watchedBundles) fire(timer int) {
	t.timers[timer]()
	t.drain()
}

func (t *watchedBundles) drain() {
	for len(t.pending) > 0 {
		f := t.pending[0]
		t.pending = t.pending[1:]
		f()
	}
}

func (t *watchedBundles) ops() string {
	var ops []string
	for _, n := range t.changes {
		ops = append(ops, n.Op)
	}
	return strings.Join(ops, ",")
}

var (
	timedOut = bundleAccount{Served: "bbbbbbbbbbbbbbbb", Running: "aaaaaaaaaaaaaaaa", GapHash: "bbbbbbbbbbbbbbbb", Kind: "timeout", Stage: "view", Count: 9, At: 5, GapAt: 5}
	current  = bundleAccount{Served: "bbbbbbbbbbbbbbbb", Running: "bbbbbbbbbbbbbbbb", At: 5}
	behind   = bundleAccount{Served: "cccccccccccccccc", Running: "aaaaaaaaaaaaaaaa", At: 6}
)

// The Fold on 2026-12-25: it declined, went quiet, and nobody was told.
func TestAPadThatDeclinesAndGoesQuietIsRaisedByTheTimer(t *testing.T) {
	w := watchBundles()
	w.see("fold", "Pixel 11 Pro Fold", timedOut)
	if len(w.timers) != 1 {
		t.Fatalf("timers armed: %d", len(w.timers))
	}
	// One slow moment is not a notice (after the first clear a start makes).
	w.at = w.at.Add(bundleDeclineGrace - time.Second)
	w.see("fold", "Pixel 11 Pro Fold", timedOut)
	if got := w.ops(); strings.Contains(got, "raise") {
		t.Fatalf("raised inside the grace: %s", got)
	}
	w.at = w.at.Add(time.Second)
	w.fire(0)
	if len(w.changes) == 0 {
		t.Fatal("nothing raised when the grace ended")
	}
	n := w.changes[len(w.changes)-1]
	if n.Op != "raise" || n.Source != "jevons" || n.Key != "pad-interface-fold" || n.Severity != "warning" {
		t.Fatalf("raised %+v", n)
	}
	for _, want := range []string{"Pixel 11 Pro Fold", "ran out of time", "9 tries", "aaaaaaaa", "bbbbbbbb", "3 minutes"} {
		if !strings.Contains(n.Title+"\n"+n.Body, want) {
			t.Errorf("the notice does not say %q:\n%s\n%s", want, n.Title, n.Body)
		}
	}
	// Still declining: the fact stands, and is not raised again.
	raised := len(w.changes)
	w.at = w.at.Add(time.Hour)
	w.see("fold", "Pixel 11 Pro Fold", timedOut)
	w.see("fold", "Pixel 11 Pro Fold", behind)
	if len(w.changes) != raised {
		t.Fatalf("raised again or cleared while still not current: %s", w.ops())
	}
	w.see("fold", "Pixel 11 Pro Fold", current)
	if got := w.changes[len(w.changes)-1]; got.Op != "clear" || got.Key != "pad-interface-fold" {
		t.Fatalf("not cleared by the pad taking the bundle: %+v", got)
	}
	cleared := len(w.changes)
	w.see("fold", "Pixel 11 Pro Fold", current)
	if len(w.changes) != cleared {
		t.Fatalf("a settled notice was written again: %s", w.ops())
	}
}

// A decline carries across publishes: one every few minutes, each declined,
// must not restart the clock.
func TestTheClockRunsAcrossPublishesUntilThePadIsCurrent(t *testing.T) {
	w := watchBundles()
	w.see("fold", "Fold", timedOut)
	w.at = w.at.Add(2 * time.Minute)
	w.see("fold", "Fold", behind)
	next := timedOut
	next.Served, next.GapHash, next.At, next.GapAt, next.Count = behind.Served, behind.Served, 6, 6, 1
	w.at = w.at.Add(2 * time.Minute)
	w.see("fold", "Fold", next)
	if got := w.ops(); !strings.HasSuffix(got, "raise") {
		t.Fatalf("four minutes of declining two publishes: %q", got)
	}
}

// A pad that is only behind may be asleep. A pad that recovers inside the
// grace was never a fault.
func TestBehindAloneAndAQuickRecoveryRaiseNothing(t *testing.T) {
	w := watchBundles()
	w.see("ipad", "iPad", behind)
	w.at = w.at.Add(time.Hour)
	w.see("ipad", "iPad", behind)
	if len(w.changes) != 0 || len(w.timers) != 0 {
		t.Fatalf("behind alone: %s, %d timers", w.ops(), len(w.timers))
	}
	w.see("fold", "Fold", timedOut)
	w.at = w.at.Add(time.Minute)
	w.see("fold", "Fold", current)
	w.at = w.at.Add(time.Hour)
	w.fire(0)
	if got := w.ops(); strings.Contains(got, "raise") {
		t.Fatalf("raised for a pad that recovered: %s", got)
	}
}

// A notice the last process raised still stands after a restart: the first
// word that the pad is current clears it, once. A failed write is tried
// again at the next observation.
func TestAStartClearsWhatItCannotKnowAndAFailedWriteIsStillDue(t *testing.T) {
	w := watchBundles()
	w.fail = errors.New("the topics could not be written")
	w.see("fold", "Fold", current)
	if len(w.changes) != 0 {
		t.Fatalf("a failed write was recorded: %s", w.ops())
	}
	w.fail = nil
	w.see("fold", "Fold", current)
	w.see("fold", "Fold", current)
	if got := w.ops(); got != "clear" {
		t.Fatalf("after a start: %q", got)
	}
}

func TestARefusalNamesTheModule(t *testing.T) {
	refused := bundleAccount{Served: "bbbbbbbbbbbbbbbb", Running: "aaaaaaaaaaaaaaaa", GapHash: "bbbbbbbbbbbbbbbb", Kind: "refused", Stage: "load", Module: "topics", Error: "topics:4: syntax error\nmore", At: 5, GapAt: 5}
	_, body := bundleDeclineWords("Fold", refused, 5*time.Minute)
	if !strings.Contains(body, "failed in topics: topics:4: syntax error.") || strings.Contains(body, "more") {
		t.Fatalf("body: %s", body)
	}
}

// Android's second, warm view of a new bundle is its own stage (PadSession.load).
func TestATimeoutOnTheWarmFrameIsRead(t *testing.T) {
	a := bundleAccount{Served: "bbbbbbbbbbbbbbbb", At: 5}
	a.decode(`{"hash":"aaaaaaaaaaaaaaaa","loaded_at":1800000000000}`,
		`{"count":2,"error":"","kind":"timeout","module":"","reason":"","stage":"frame","served_at":5,"until":0}`, 1)
	if a.status() != "timeout" || a.Stage != "frame" || a.Count != 2 {
		t.Fatalf("account %+v", a)
	}
}
