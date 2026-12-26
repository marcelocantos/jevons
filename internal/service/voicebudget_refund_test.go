// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/voice"
)

// A refund unwinds what the charge announced. The levels a month has
// reached, the notices that say so, the reach the raise is judged against
// and the runaway signs are derived from what is spent now, up and down,
// never latched: a charge given back (speech Google did not make, a key's
// unused seconds) takes them back, and a limit reached again is reached
// again.

// words is n characters of speech.
func words(n int) string { return strings.Repeat("a", n) }

// Google: speech charged across 80% of the month's limit says so; the
// request fails, the charge is given back, and the level and the notice go
// with it. A limit only a whole reply can cross is never reached exactly
// (a character costs US$0.00003), so the stop itself is reached by a count
// restored or set (the month in owner.db, a raise); a refund unwinds that too.
func TestAGoogleRefundUnwindsWhatTheChargeAnnounced(t *testing.T) {
	s := recognitionServer(t)
	setSpeechKey(s, serviceGoogle)
	setMonth(t, s, func(u *usage) { u.Characters = googleFreeChars + 263_000 }) // US$7.89

	charge, status, why := s.chargeSpeech(&speechAsk{Device: "d", Words: words(5000), Reply: false})
	if charge == nil {
		t.Fatalf("speech within the limit refused: %d %s", status, why)
	}
	if n, ok := notice(t, s, "google-budget"); !ok || n.Severity != "warning" || !strings.Contains(n.Title, "80%") {
		t.Fatalf("the charge across 80%%: %+v (%v)", n, ok)
	}
	// Google did not make it: the charge goes back, and so does what it said.
	charge.settle(&voice.DeclinedError{Provider: "Google", Code: 500})
	if n, ok := notice(t, s, "google-budget"); !ok || n.Severity != "info" || !strings.Contains(n.Title, "half") {
		t.Fatalf("the notice after the refund is the half-way one: %+v (%v)", n, ok)
	}
	if u, _ := s.usageAt(time.Now()); u.Crossed["google"] != 50 {
		t.Fatalf("the level survived the refund: %v", u.Crossed)
	}
	// And from half to none.
	setMonth(t, s, func(u *usage) { u.Characters = googleFreeChars + 163_000 }) // US$4.89
	charge, _, _ = s.chargeSpeech(&speechAsk{Device: "d", Words: words(5000), Reply: false})
	if n, ok := notice(t, s, "google-budget"); !ok || n.Severity != "info" {
		t.Fatalf("the charge across half: %+v (%v)", n, ok)
	}
	charge.settle(&voice.DeclinedError{Provider: "Google", Code: 500})
	if n, ok := notice(t, s, "google-budget"); ok {
		t.Fatalf("a notice for a month below half the limit: %+v", n)
	}
	if u, _ := s.usageAt(time.Now()); len(u.Crossed) != 0 {
		t.Fatalf("the level survived the refund: %v", u.Crossed)
	}

	// The stop: a count at the limit says "Google speech off"; the refund of
	// what carried it there takes the stop and the reach with it, and speech
	// works.
	setMonth(t, s, func(u *usage) { u.Characters = googleFreeChars + 334_000 })
	if n, ok := notice(t, s, "google-budget"); !ok || n.Severity != "critical" || !strings.Contains(n.Title, "Google speech off") {
		t.Fatalf("the stop: %+v (%v)", n, ok)
	}
	if s.speechBudgetReason() == "" {
		t.Fatal("speech is not stopped at the limit")
	}
	if u, _ := s.usageAt(time.Now()); u.Reached["google"] == 0 {
		t.Fatal("the limit reached is not recorded")
	}
	s.unreserve(1000, true)
	n, ok := notice(t, s, "google-budget")
	if !ok || n.Severity != "warning" || strings.Contains(n.Title, "off") {
		t.Fatalf("the notice after the refund is the 80%% warning, not the stop: %+v (%v)", n, ok)
	}
	if why := s.speechBudgetReason(); why != "" {
		t.Fatalf("speech is still stopped after the refund: %q", why)
	}
	if u, _ := s.usageAt(time.Now()); u.Reached["google"] != 0 || u.Crossed["google"] != 80 {
		t.Fatalf("the reach survived the refund: %+v %+v", u.Reached, u.Crossed)
	}
	if st := speechIn(s.makeVoiceCaps().speech, voice.Google{}.DefaultVoice()); st["available"] != true {
		t.Fatalf("speech status after the refund: %v", st)
	}
	if why := s.reserveSpeech(300, false); why != "" {
		t.Fatalf("speech after the refund: %q", why)
	}
}

// The same through the relay, whole: Google fails the relayed request that
// crossed a level, and nothing it announced is left; made, it stays.
func TestARelayThatFailsTakesBackTheLevelItCrossed(t *testing.T) {
	s := recognitionServer(t)
	setSpeechKey(s, serviceGoogle)
	var mu sync.Mutex
	var fail error = &voice.DeclinedError{Provider: "Google", Code: 500}
	s.speaker = speakerFunc(func() error { mu.Lock(); defer mu.Unlock(); return fail })
	setMonth(t, s, func(u *usage) { u.Characters = googleFreeChars + 263_000 })

	if status, _ := s.relaySpeech(t.Context(), "d", voice.Google{}.DefaultVoice(), words(5000), false); status != 503 {
		t.Fatalf("a relay Google failed answered %d", status)
	}
	if n, ok := notice(t, s, "google-budget"); !ok || n.Severity != "info" {
		t.Fatalf("a warning for speech that was never made: %+v (%v)", n, ok)
	}
	mu.Lock()
	fail = nil
	mu.Unlock()
	if status, _ := s.relaySpeech(t.Context(), "d", voice.Google{}.DefaultVoice(), words(5000), false); status != 200 {
		t.Fatalf("a relay Google made answered %d", status)
	}
	if n, ok := notice(t, s, "google-budget"); !ok || n.Severity != "warning" {
		t.Fatalf("the warning after speech was made: %+v (%v)", n, ok)
	}
}

// The runaway sign raised by the reply that crossed the threshold goes
// when that reply's speech is not made, and the sign a run earlier in the
// day raised comes back as it was.
func TestARefundedReplyTakesBackTheRunawaySignItRaised(t *testing.T) {
	s := recognitionServer(t)
	setSpeechKey(s, serviceGoogle)
	stepVoiceClock(s)
	reply := func() *speechCharge {
		t.Helper()
		c, status, why := s.chargeSpeech(&speechAsk{Device: "d", Words: words(10), Reply: true})
		if c == nil {
			t.Fatalf("a reply refused: %d %s", status, why)
		}
		return c
	}
	for range runawayUnanswered {
		reply()
	}
	if _, ok := notice(t, s, "runaway-unanswered"); ok {
		t.Fatal("a sign at the threshold")
	}
	sixth := reply()
	n, ok := notice(t, s, "runaway-unanswered")
	if !ok || !strings.Contains(n.Summary, "spoken 6 replies") {
		t.Fatalf("the sixth reply: %+v (%v)", n, ok)
	}
	// Google did not speak it: the sign is withdrawn with the charge.
	sixth.settle(errors.New("Google failed"))
	if n, ok := notice(t, s, "runaway-unanswered"); ok {
		t.Fatalf("the sign stays after the sixth reply was refunded: %+v", n)
	}
	if u, _ := s.usageAt(time.Now()); u.Unanswered != runawayUnanswered {
		t.Fatalf("%d unanswered, want %d", u.Unanswered, runawayUnanswered)
	}
	// Spoken for real this time: it stays, and a seventh that fails takes only itself back.
	sixth = reply()
	seventh := reply()
	if n, _ := notice(t, s, "runaway-unanswered"); !strings.Contains(n.Summary, "spoken 7 replies") {
		t.Fatalf("the seventh reply: %+v", n)
	}
	seventh.settle(errors.New("Google failed"))
	if n, ok := notice(t, s, "runaway-unanswered"); !ok || !strings.Contains(n.Summary, "spoken 6 replies") {
		t.Fatalf("the sign after the seventh was refunded: %+v (%v)", n, ok)
	}

	// The owner's message answers the replies: the sign that said they went
	// unanswered no longer holds and goes with them (a refund of a later run
	// has no earlier sign to bring back).
	s.ownerTurn()
	s.projectVoiceBudget()
	if n, ok := notice(t, s, "runaway-unanswered"); ok {
		t.Fatalf("the sign stays after the owner's message: %+v", n)
	}
	for range runawayUnanswered {
		reply()
	}
	again := reply()
	if n, ok := notice(t, s, "runaway-unanswered"); !ok || !strings.Contains(n.Summary, "spoken 6 replies") {
		t.Fatalf("the second run's sign: %+v (%v)", n, ok)
	}
	again.settle(errors.New("Google failed"))
	if n, ok := notice(t, s, "runaway-unanswered"); ok {
		t.Fatalf("the second run's sign after the refund: %+v", n)
	}
}

// Soniox: a key's hold that carried the month to its limit says "Soniox off";
// the host's ending report, or the grant being given back, gives seconds
// back and the notice goes with them. The day's three-hour sign goes the
// same way.
func TestASonioxRefundUnwindsTheStopItAnnounced(t *testing.T) {
	s := recognitionServer(t)
	hold := func(id string, seconds int) {
		t.Helper()
		setMonth(t, s, func(u *usage) {
			u.Grants[id] = &heldGrant{Device: "d", Session: id, Seconds: seconds, Minted: time.Now(), Held: time.Now(), Day: u.Day}
			u.charge(seconds*voice.SampleRate, u.Day)
		})
	}
	// The month stands US$0.002 under its limit; a 300 s hold, US$0.01, carries it over.
	setMonth(t, s, func(u *usage) { u.MonthSamples = samplesCosting(29.998) })
	hold("held", 300)
	n, ok := notice(t, s, "soniox-budget")
	if !ok || n.Severity != "critical" || !strings.Contains(n.Title, "Soniox off") {
		t.Fatalf("the hold across the limit: %+v (%v)", n, ok)
	}
	if st := s.recognitionStatus(); st["available"] != false {
		t.Fatalf("dictation at the limit: %v", st)
	}
	// The host reports 10 s used of the 300: 290 s come back.
	if err := s.reportDictation("d", &dictationReport{Grant: "held", Session: "held", Seconds: 10, Ended: true}); err != nil {
		t.Fatal(err)
	}
	n, ok = notice(t, s, "soniox-budget")
	if !ok || n.Severity == "critical" || strings.Contains(n.Title, "off") {
		t.Fatalf("the notice after the host's report: %+v (%v)", n, ok)
	}
	if st := s.recognitionStatus(); st["available"] != true {
		t.Fatalf("dictation after the report: %v", st)
	}
	if u, _ := s.usageAt(time.Now()); u.Reached["soniox"] != 0 {
		t.Fatalf("the reach survived the report: %v", u.Reached)
	}

	// A grant given back (the provider refused the key) is the same.
	setMonth(t, s, func(u *usage) { u.MonthSamples = samplesCosting(29.998) - 300*voice.SampleRate })
	hold("refused", 300)
	hold("refused-too", 300)
	if n, ok := notice(t, s, "soniox-budget"); !ok || n.Severity != "critical" {
		t.Fatalf("the holds across the limit: %+v (%v)", n, ok)
	}
	s.release("refused-too")
	if n, ok := notice(t, s, "soniox-budget"); ok && n.Severity == "critical" {
		t.Fatalf("the stop after the key was given back: %+v", n)
	}

	// The day's audio past three hours: a sign, and gone when the seconds come back.
	setMonth(t, s, func(u *usage) { u.Samples = (3*3600 + 60) * voice.SampleRate })
	if _, ok := notice(t, s, "runaway-audio"); !ok {
		t.Fatal("no sign past three hours")
	}
	setMonth(t, s, func(u *usage) { u.charge(-120*voice.SampleRate, u.Day) })
	if n, ok := notice(t, s, "runaway-audio"); ok {
		t.Fatalf("the sign stays after the seconds were given back: %+v", n)
	}
}

// setCharged puts the month's Google characters at n.
func (s *Server) setCharged(t *testing.T, n int) {
	t.Helper()
	setMonth(t, s, func(u *usage) { u.Characters = n })
}

// A raise row counts only for the month it names, and only if the Mac first
// saw it after that month's limit was reached. A row naming next month is a
// sighting in the month it is seen in, so it is not a fresh one when that
// month begins, even if the pad syncs it only after the limit is reached.
func TestARaiseRowForNextMonthIsNotFreshAtRollover(t *testing.T) {
	s := recognitionServer(t)
	dec := time.Date(2026, 12, 20, 12, 0, 0, 0, time.Local)
	jan := time.Date(2027, 1, 2, 12, 0, 0, 0, time.Local)
	janMonth := "2027-01"
	raisedAt := func(at time.Time, key string) bool {
		t.Helper()
		u, err := s.usageAt(at)
		if err != nil {
			t.Fatal(err)
		}
		return u.Raised[key] != 0
	}
	reach := func(at time.Time) {
		t.Helper()
		s.meter.Lock()
		defer s.meter.Unlock()
		u, err := s.usageAt(at)
		if err != nil {
			t.Fatal(err)
		}
		u.MonthSamples = samplesCosting(30.5)
		if err := s.saveUsage(u, at); err != nil {
			t.Fatal(err)
		}
	}

	// A planted row names January, and is seen in December.
	if err := s.raiseBudgetAt("soniox", janMonth, "planted", dec); err != nil {
		t.Fatal(err)
	}
	// January begins, and its Soniox limit is reached before the pad syncs
	// anything new; the row is seen again, as every sync sees it.
	reach(jan)
	if err := s.raiseBudgetAt("soniox", janMonth, "planted", jan.Add(time.Hour)); err != nil || raisedAt(jan.Add(time.Hour), "soniox") {
		t.Fatalf("a row for January, first seen in December, raised January's limit (%v)", err)
	}
	// A pad that was never seen before, with a row for January, first seen
	// after the limit was reached, is the owner's tap.
	if err := s.raiseBudgetAt("soniox", janMonth, "owner", jan.Add(2*time.Hour)); err != nil || !raisedAt(jan.Add(2*time.Hour), "soniox") {
		t.Fatalf("the owner's tap in January was not taken (%v)", err)
	}
	// A row for a month already past is noted nowhere and raises nothing.
	if err := s.raiseBudgetAt("google", "2026-12", "old", jan); err != nil || raisedAt(jan, "google") {
		t.Fatalf("a row for last month was taken (%v)", err)
	}
	if u, _ := s.usageAt(jan); len(u.RaiseSeen) != 2 {
		t.Fatalf("the sightings after the rollover: %v", u.RaiseSeen)
	}
}
