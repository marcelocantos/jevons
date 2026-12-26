// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"strings"
	"testing"
	"time"
)

type callFixture struct {
	t    *testing.T
	s    *Server
	fold *session
}

func newCallFixture(t *testing.T) callFixture {
	t.Helper()
	s, _ := locationServer(t)
	fold := s.openFor(t, "other")
	fold.mu.Lock()
	defer fold.mu.Unlock()
	fold.device.write(t, `CREATE TABLE owner_call_state (pk INTEGER PRIMARY KEY, call_id TEXT UNIQUE, state TEXT, reason TEXT NOT NULL DEFAULT '',
		mode TEXT NOT NULL DEFAULT 'talk', expected TEXT NOT NULL DEFAULT '', outcome TEXT NOT NULL DEFAULT '', answer TEXT NOT NULL DEFAULT '',
		missed_shown INTEGER NOT NULL DEFAULT 0)`)
	fold.deviceColumns = nil
	return callFixture{t, s, fold}
}

// pad writes the row the Fold's own database holds for a call.
func (f callFixture) pad(id, state, mode, outcome, answer string) {
	f.t.Helper()
	f.fold.mu.Lock()
	defer f.fold.mu.Unlock()
	f.fold.device.write(f.t, "INSERT OR REPLACE INTO owner_call_state (call_id, state, mode, outcome, answer) VALUES (?, ?, ?, ?, ?)", id, state, mode, outcome, answer)
}

func (f callFixture) do(c OwnerCallCommand, now time.Time) OwnerCall {
	f.t.Helper()
	c.Thread = "mcp:" + overseerCaller
	got, err := f.s.controlOwnerCall(c, now)
	if err != nil {
		f.t.Fatal(err)
	}
	return got
}

func (f callFixture) place(mode string, now time.Time) OwnerCall {
	f.t.Helper()
	c := OwnerCallCommand{Op: "place", Mode: mode, Reason: "Tea or coffee?"}
	if mode == CallAsk {
		c.Answers = []string{"tea", "coffee"}
	}
	return f.do(c, now)
}

func (f callFixture) sweep(now time.Time) {
	f.t.Helper()
	if err := f.s.sweepCalls(now); err != nil {
		f.t.Fatal(err)
	}
}

func (f callFixture) card(id string) bool {
	f.s.topics.mu.Lock()
	defer f.s.topics.mu.Unlock()
	_, up := f.s.topics.state.Context[callTopicPrefix+id]
	return up
}

func TestEndingAnUnansweredCallIsNotAnAcknowledgement(t *testing.T) {
	for _, c := range []struct{ mode, pad, want string }{
		{CallAlert, "", "cancelled"},
		{CallAlert, "ringing", "cancelled"},
		{CallAlert, "in_call", "acknowledged"},
		{CallAsk, "", "cancelled"},
		{CallAsk, "in_call", "cancelled"},
	} {
		f := newCallFixture(t)
		now := time.Now()
		call := f.place(c.mode, now)
		if c.pad != "" {
			f.pad(call.ID, c.pad, c.mode, "", "")
		}
		f.do(OwnerCallCommand{Op: "end", ID: call.ID}, now)
		f.pad(call.ID, "ended", c.mode, "", "")
		f.sweep(now.Add(2 * callWindow))
		got := f.do(OwnerCallCommand{Op: "status", ID: call.ID}, now.Add(2*callWindow))
		if got.Outcome != c.want || got.Card != "" || f.card(call.ID) {
			t.Errorf("%s ended while %q: outcome %q (want %q), card %q, up %v", c.mode, c.pad, got.Outcome, c.want, got.Card, f.card(call.ID))
		}
	}
}

// An answer the owner confirmed as the Overseer hung up still counts.
func TestAConfirmedAnswerOutlivesTheEnd(t *testing.T) {
	f := newCallFixture(t)
	now := time.Now()
	call := f.place(CallAsk, now)
	f.do(OwnerCallCommand{Op: "end", ID: call.ID}, now)
	f.pad(call.ID, "ended", CallAsk, "confirmed", "tea")
	got := f.do(OwnerCallCommand{Op: "status", ID: call.ID}, now)
	if got.Outcome != "confirmed" || got.Answer != "tea" {
		t.Fatalf("%+v", got)
	}
}

func TestAHeardRambleIsNoAnswer(t *testing.T) {
	f := newCallFixture(t)
	now := time.Now()
	call := f.place(CallAsk, now)
	f.pad(call.ID, "ended", CallAsk, "confirmed", strings.Repeat("and so on ", 40))
	got := f.do(OwnerCallCommand{Op: "status", ID: call.ID}, now)
	if got.Outcome != "unclear" || got.Answer != "" {
		t.Fatalf("%+v", got)
	}
}

func TestAnAskCannotBeScheduled(t *testing.T) {
	f := newCallFixture(t)
	now := time.Now()
	_, err := f.s.controlOwnerCall(OwnerCallCommand{Op: "place", Thread: "mcp:" + overseerCaller, Mode: CallAsk,
		Reason: "Tea or coffee?", Answers: []string{"tea", "coffee"}, At: now.Add(time.Hour)}, now)
	if err == nil || !strings.Contains(err.Error(), "scheduled") {
		t.Fatalf("a scheduled ask: %v", err)
	}
}

func TestAMissedAsksStatusNamesItsCard(t *testing.T) {
	f := newCallFixture(t)
	now := time.Now()
	call := f.place(CallAsk, now)
	f.pad(call.ID, "missed", CallAsk, "dnd", "")
	got := f.do(OwnerCallCommand{Op: "status", ID: call.ID}, now)
	if got.Outcome != "dnd" || got.Card != callTopicPrefix+call.ID || !f.card(call.ID) {
		t.Fatalf("%+v, card up %v", got, f.card(call.ID))
	}
}

// missedCard is an ask that was not answered, with its card up and on the pad.
func (f callFixture) missedCard(now time.Time) OwnerCall {
	f.t.Helper()
	call := f.place(CallAsk, now)
	f.sweep(now.Add(2 * callWindow))
	if !f.card(call.ID) {
		f.t.Fatal("no card")
	}
	return call
}

func TestAWaitingCardIsNotSweptEveryFiveSeconds(t *testing.T) {
	f := newCallFixture(t)
	now := time.Now()
	f.missedCard(now)
	f.s.callsPending.Store(false)
	f.sweep(now.Add(3 * callWindow))
	if f.s.callsPending.Load() {
		t.Fatal("a card that waits for the owner keeps the sweep running")
	}
}

func TestADismissedCardSettles(t *testing.T) {
	f := newCallFixture(t)
	now := time.Now()
	call := f.missedCard(now)
	topic := callTopicPrefix + call.ID
	f.fold.mu.Lock()
	f.fold.topicRevision = 0
	err := f.fold.projectTopics()
	hash := f.fold.known[topic]
	if err == nil {
		err = f.fold.snoozeTopic(topic, "dismiss", now.UnixMilli(), hash)
	}
	f.fold.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if !f.s.callsPending.Load() {
		t.Fatal("a dismissal did not wake the sweep")
	}
	f.sweep(now.Add(3 * callWindow))
	got := f.do(OwnerCallCommand{Op: "status", ID: call.ID}, now.Add(3*callWindow))
	if got.Outcome != "dismissed" || got.Card != "" || f.card(call.ID) {
		t.Fatalf("dismissed: %+v, card up %v", got, f.card(call.ID))
	}
}

func TestACardNeverOutlivesItsCall(t *testing.T) {
	f := newCallFixture(t)
	now := time.Now()
	old := f.missedCard(now)
	// Past the week a call is kept, the card goes with it.
	f.sweep(now.Add(callHorizon + time.Hour))
	if f.card(old.ID) {
		t.Fatal("a week-old card stayed")
	}
	// A card whose row has gone (a re-paired Fold, an earlier delete) goes too.
	call := f.missedCard(now.Add(callGap * 2))
	if err := f.s.padMaster("other", func(l *session) error {
		return l.chat.db.Exec("DELETE FROM owner_call WHERE call_id = ?", call.ID)
	}); err != nil {
		t.Fatal(err)
	}
	f.sweep(now.Add(callGap*2 + 3*callWindow))
	if f.card(call.ID) {
		t.Fatal("an orphaned card stayed")
	}
}

func TestOneBadRowBlocksNoOtherCard(t *testing.T) {
	f := newCallFixture(t)
	now := time.Now()
	bad := f.place(CallAsk, now)
	if err := f.s.padMaster("other", func(l *session) error {
		return l.chat.db.Exec("UPDATE owner_call SET expected = 'not json' WHERE call_id = ?", bad.ID)
	}); err != nil {
		t.Fatal(err)
	}
	good := f.place(CallAsk, now.Add(callGap))
	later := now.Add(callGap + 2*callWindow)
	f.sweep(later)
	if !f.card(good.ID) || f.card(bad.ID) {
		t.Fatalf("good %v, bad %v", f.card(good.ID), f.card(bad.ID))
	}
	f.s.callsPending.Store(false)
	f.sweep(later)
	if f.s.callsPending.Load() {
		t.Fatal("the bad row is retried for ever")
	}
}

// A reply typed days later has to be matched to its question.
func TestACallsStatusSaysWhatItAsked(t *testing.T) {
	f := newCallFixture(t)
	now := time.Now()
	call := f.missedCard(now)
	got := f.do(OwnerCallCommand{Op: "status", ID: call.ID}, now.Add(3*callWindow))
	if got.Reason != "Tea or coffee?" {
		t.Fatalf("%+v", got)
	}
}

// The Overseer withdraws a question that has gone stale.
func TestEndingAMissedAskWithdrawsItsCard(t *testing.T) {
	for _, pad := range []string{"", "unclear", "dnd", "declined"} {
		f := newCallFixture(t)
		now := time.Now()
		call := f.place(CallAsk, now)
		switch pad {
		case "unclear":
			f.pad(call.ID, "ended", CallAsk, "unclear", "")
		case "dnd":
			f.pad(call.ID, "missed", CallAsk, "dnd", "")
		case "declined":
			f.pad(call.ID, "declined", CallAsk, "", "")
		}
		later := now.Add(2 * callWindow)
		f.sweep(later)
		if !f.card(call.ID) {
			t.Fatalf("%q: no card", pad)
		}
		ended := f.do(OwnerCallCommand{Op: "end", ID: call.ID}, later)
		got := f.do(OwnerCallCommand{Op: "status", ID: call.ID}, later)
		if ended.Outcome != "cancelled" || ended.Card != "" || got.Outcome != "cancelled" || got.Card != "" || f.card(call.ID) {
			t.Errorf("%q: end %q, status %q, card %q, up %v", pad, ended.Outcome, got.Outcome, got.Card, f.card(call.ID))
		}
	}
}

// Ending after the owner has answered or put the card away changes nothing.
func TestEndingASettledAskKeepsWhatTheOwnerDid(t *testing.T) {
	f := newCallFixture(t)
	now := time.Now()
	call := f.missedCard(now)
	f.pad(call.ID, "ended", CallAsk, "confirmed", "tea")
	later := now.Add(3 * callWindow)
	f.sweep(later)
	if got := f.do(OwnerCallCommand{Op: "end", ID: call.ID}, later); got.Outcome != "confirmed" || got.Answer != "tea" {
		t.Fatalf("%+v", got)
	}
}
