// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// nearHomeSender stands in for the Signal sender: it keeps what it was asked
// and answers as told.
type nearHomeSender struct {
	mu     sync.Mutex
	sends  []map[string]any
	checks int
	answer string // to a send; "" is sent
	ready  string // to a check; "" is ready
	done   chan struct{}
}

func (f *nearHomeSender) run(_ context.Context, body []byte) ([]byte, error) {
	var req map[string]any
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	answer := f.answer
	if req["check"] == true {
		f.checks++
		answer = f.ready
		if answer == "" {
			return []byte(`"ready"`), nil
		}
	} else {
		f.sends = append(f.sends, req)
	}
	if answer == "" {
		return []byte(`"sent"`), nil
	}
	return []byte(answer), errors.New("exit 1")
}

func (f *nearHomeSender) sent() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.sends...)
}

func nearHomeServer(t *testing.T) (*Server, *nearHomeSender) {
	t.Helper()
	s, _ := locationServer(t)
	f := &nearHomeSender{done: make(chan struct{}, 16)}
	s.location.sendSignal = f.run
	return s, f
}

func nearID(i int) string { return fmt.Sprintf("%022d", i) }

// arm writes a watch from a device as the phone does, and waits for the
// sender to have been asked whether it would send.
func armNearHome(t *testing.T, s *Server, f *nearHomeSender, device string, i int, now time.Time) {
	t.Helper()
	f.mu.Lock()
	before := f.checks
	f.mu.Unlock()
	row := nearHomeRow{ID: nearID(i), At: now.UnixMilli(), Ends: now.Add(nearHomeLongest).UnixMilli()}
	if !s.location.noteNearHome(device, []nearHomeRow{row}, nil, now, func() { f.done <- struct{}{} }) {
		t.Fatal("the watch changed nothing")
	}
	if device != "fold" {
		return
	}
	deadline := time.After(patience)
	for {
		f.mu.Lock()
		asked := f.checks > before
		f.mu.Unlock()
		if asked {
			return
		}
		select {
		case <-deadline:
			t.Fatal("the sender was not asked whether it would send")
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// end writes how a watch ended, as a device does, and waits for a send to
// finish if one was started.
func endNearHome(t *testing.T, s *Server, f *nearHomeSender, device string, i int, reason string, at, now time.Time) nearHomeNote {
	t.Helper()
	for len(f.done) > 0 {
		<-f.done
	}
	s.location.noteNearHome(device, nil, []nearHomeRow{{ID: nearID(i), At: at.UnixMilli(), Reason: reason}}, now, func() { f.done <- struct{}{} })
	note := s.location.nearHomeSnapshot()[nearID(i)]
	if note.Send != nil && note.Send.FinishedAt == 0 {
		select {
		case <-f.done:
		case <-time.After(patience):
			t.Fatal("the send did not finish")
		}
		note = s.location.nearHomeSnapshot()[nearID(i)]
	}
	return note
}

// The phone says the owner is near home: she is sent the one note, once,
// and the request is the compiled shape with no words in it.
func TestNearHomeSendsTheNoteOnce(t *testing.T) {
	s, f := nearHomeServer(t)
	now := time.Now()
	armNearHome(t, s, f, "fold", 1, now)
	if note := s.location.nearHomeSnapshot()[nearID(1)]; note.Device != "fold" || note.EndedAt != 0 || note.Send != nil {
		t.Fatalf("armed: %+v", note)
	}
	if len(f.sent()) != 0 {
		t.Fatal("arming sent something")
	}
	near := now.Add(20 * time.Minute)
	note := endNearHome(t, s, f, "fold", 1, nearHomeNear, near, near.Add(time.Second))
	if note.Send == nil || note.Send.Problem != "" || note.Send.FinishedAt == 0 || note.Reason != nearHomeNear {
		t.Fatalf("not sent: %+v %+v", note, note.Send)
	}
	sends := f.sent()
	if len(sends) != 1 {
		t.Fatalf("sent %d times", len(sends))
	}
	sum := sha256.Sum256([]byte("I am about 5 minutes from home."))
	want := map[string]any{"template": "near_home", "recipient": "wife", "id": nearID(1), "words_sha256": hex.EncodeToString(sum[:])}
	if len(sends[0]) != len(want) {
		t.Fatalf("the request has other fields: %v", sends[0])
	}
	for k, v := range want {
		if sends[0][k] != v {
			t.Fatalf("%s is %v", k, sends[0][k])
		}
	}
	// The same rows again, as every replica change brings them, and a second
	// end of any kind, send nothing more. The bubble waits until a send
	// that did start has reached the sender, so a late one cannot hide.
	row := nearHomeRow{ID: nearID(1), At: now.UnixMilli(), Ends: now.Add(nearHomeLongest).UnixMilli()}
	synctest.Test(t, func(t *testing.T) {
		s.location.noteNearHome("fold", []nearHomeRow{row}, []nearHomeRow{{ID: nearID(1), At: near.UnixMilli(), Reason: nearHomeNear}}, near.Add(2*time.Second), nil)
		s.location.noteNearHome("fold", nil, []nearHomeRow{{ID: nearID(1), At: near.Add(time.Second).UnixMilli(), Reason: nearHomeNear}}, near.Add(3*time.Second), nil)
		synctest.Wait()
		if len(f.sent()) != 1 {
			t.Fatal("a repeated row sent again")
		}
	})
}

// Only a watch from the configured phone, ended as near home by that
// phone, while it runs and while that is still news, has her told.
func TestNearHomeOnlyThePhoneAndOnlyInTime(t *testing.T) {
	s, f := nearHomeServer(t)
	now := time.Now()
	sendsAfter := func(what string, want int) {
		t.Helper()
		// endNearHome has already waited out a send it started, and a refusal
		// starts none. The count is final when this is called.
		if got := len(f.sent()); got != want {
			t.Fatalf("%s: %d sends, want %d", what, got, want)
		}
	}

	// Another paired device writes the same rows the phone would.
	armNearHome(t, s, f, "other", 1, now)
	if note := s.location.nearHomeSnapshot()[nearID(1)]; note.Reason != nearHomeRefused || note.EndedAt == 0 {
		t.Fatalf("another device armed a watch: %+v", note)
	}
	endNearHome(t, s, f, "other", 1, nearHomeNear, now, now)
	sendsAfter("another device's watch", 0)

	// The phone's watch, and another device saying the owner is near home.
	armNearHome(t, s, f, "fold", 2, now)
	if note := endNearHome(t, s, f, "other", 2, nearHomeNear, now, now); note.EndedAt != 0 {
		t.Fatalf("another device ended the phone's watch as near: %+v", note)
	}
	sendsAfter("another device's near", 0)
	// Any device may cancel, and then the phone's near sends nothing.
	if note := endNearHome(t, s, f, "other", 2, nearHomeCancelled, now, now); note.Reason != nearHomeCancelled {
		t.Fatalf("cancel did not stand: %+v", note)
	}
	if note := endNearHome(t, s, f, "fold", 2, nearHomeNear, now, now); note.Reason != nearHomeCancelled || note.Send != nil {
		t.Fatalf("a cancelled watch sent: %+v", note)
	}
	sendsAfter("a cancelled watch", 0)

	// The phone was out of reach when it got near: what it says arrives late.
	armNearHome(t, s, f, "fold", 3, now)
	late := now.Add(10 * time.Minute)
	note := endNearHome(t, s, f, "fold", 3, nearHomeNear, late, late.Add(nearHomeFresh+time.Second))
	if note.Send == nil || note.Send.Problem != nearHomeLate || note.Send.FinishedAt == 0 {
		t.Fatalf("a late near: %+v %+v", note, note.Send)
	}
	sendsAfter("a late near", 0)

	// A near after the watch ran out, and one stamped before it began.
	for i, at := range []time.Time{now.Add(nearHomeLongest + time.Second), now.Add(-time.Second)} {
		armNearHome(t, s, f, "fold", 4+i, now)
		note := endNearHome(t, s, f, "fold", 4+i, nearHomeNear, at, at.Add(time.Second))
		if note.Send != nil && note.Send.Problem == "" {
			t.Fatalf("a near outside its watch sent: %+v", note)
		}
	}
	sendsAfter("a near outside its watch", 0)

	// A watch that says it runs longer than a watch can is not a watch.
	long := nearHomeRow{ID: nearID(9), At: now.UnixMilli(), Ends: now.Add(nearHomeLongest + time.Minute).UnixMilli()}
	s.location.noteNearHome("fold", []nearHomeRow{long, {ID: "not an id", At: now.UnixMilli(), Ends: now.Add(time.Hour).UnixMilli()}}, nil, now, nil)
	if len(s.location.nearHomeSnapshot()) != 5 {
		t.Fatal("a malformed watch was taken")
	}

	// The pairing is turned off while the watch runs.
	armNearHome(t, s, f, "fold", 6, now)
	s.config.LocationDevice = "other"
	if note := endNearHome(t, s, f, "fold", 6, nearHomeNear, now, now); note.Send == nil || note.Send.Problem != nearHomeNotPhone {
		t.Fatalf("no longer the phone: %+v %+v", note, note.Send)
	}
	sendsAfter("no longer the phone", 0)
}

// Each answer the sender can give, and what the owner is told.
func TestNearHomeSaysWhatBecameOfTheNote(t *testing.T) {
	for _, tc := range []struct{ answer, problem string }{
		{``, ""},
		{`{"refused":"no_policy"}`, "Choose your wife at the Mac first"},
		{`{"refused":"malformed"}`, "Choose your wife at the Mac first"},
		{`{"refused":"not_approved"}`, "Choose your wife at the Mac again"},
		{`{"refused":"wording"}`, "different words"},
		{`{"refused":"identity_changed"}`, "safety number changed"},
		{`{"refused":"limit"}`, "three times in 24 hours"},
		{`{"refused":"unavailable"}`, "could not reach Signal"},
		{`{"refused":"duplicate"}`, "may not have reached her"},
		{`"unknown"`, "may not have reached her"},
		{`private text the owner is at 1 Example St`, "may not have reached her"},
	} {
		t.Run(tc.answer, func(t *testing.T) {
			s, f := nearHomeServer(t)
			now := time.Now()
			armNearHome(t, s, f, "fold", 1, now)
			f.mu.Lock()
			f.answer = tc.answer
			f.mu.Unlock()
			note := endNearHome(t, s, f, "fold", 1, nearHomeNear, now, now)
			got := note.Send.Problem
			if (tc.problem == "") != (got == "") || !strings.Contains(got, tc.problem) || strings.Contains(got, "private") {
				t.Fatal(got)
			}
			_, badge, summary := nearHomeOutcome(note, nearHomeWordsFor(""))
			if (badge == "Sent") != (tc.problem == "") || (tc.problem != "" && summary != got) {
				t.Fatal(badge, summary)
			}
			if tc.problem == "" && !strings.Contains(summary, nearHomeWordsFor("")) {
				t.Fatal("the topic does not show what she was sent:", summary)
			}
		})
	}
}

// The sender is asked at arming, so a missing approval shows then.
func TestNearHomeWarnsAtArming(t *testing.T) {
	s, f := nearHomeServer(t)
	f.ready = `{"refused":"no_policy"}`
	now := time.Now()
	armNearHome(t, s, f, "fold", 1, now)
	deadline := time.Now().Add(patience)
	for s.location.nearHomeSnapshot()[nearID(1)].Warning == "" {
		if time.Now().After(deadline) {
			t.Fatal("no warning")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := s.location.nearHomeSnapshot()[nearID(1)].Warning; got != nearHomeNotHers {
		t.Fatal(got)
	}
	if len(f.sent()) != 0 {
		t.Fatal("asking sent something")
	}
}

// Three in 24 hours, kept across a restart and past the hour a watch is
// remembered for.
func TestNearHomeDailyLimitAndRestart(t *testing.T) {
	s, f := nearHomeServer(t)
	now := time.Now()
	for i := 1; i <= 4; i++ {
		at := now.Add(time.Duration(i) * 5 * time.Hour)
		armNearHome(t, s, f, "fold", i, at)
		note := endNearHome(t, s, f, "fold", i, nearHomeNear, at, at)
		if i <= 3 && (note.Send == nil || note.Send.Problem != "") {
			t.Fatalf("note %d: %+v", i, note.Send)
		}
		if i == 4 && (note.Send == nil || note.Send.Problem != nearHomeTooMany) {
			t.Fatalf("a fourth in 24 hours: %+v", note.Send)
		}
	}
	if len(f.sent()) != 3 || len(s.location.nearHomeSnapshot()) > 2 {
		t.Fatal(len(f.sent()), len(s.location.nearHomeSnapshot()))
	}
	// 24 hours after the first, there is room for one.
	at := now.Add(5*time.Hour + 24*time.Hour + time.Second)
	armNearHome(t, s, f, "fold", 5, at)
	if note := endNearHome(t, s, f, "fold", 5, nearHomeNear, at, at); note.Send.Problem != "" {
		t.Fatal(note.Send.Problem)
	}

	// The service stops between recording an attempt and hearing of it.
	armNearHome(t, s, f, "fold", 6, at)
	s.location.mu.Lock()
	note := s.location.near.Notes[nearID(6)]
	note.EndedAt, note.Reason, note.EndedBy = at.UnixMilli(), nearHomeNear, "fold"
	note.Send = &signalDelivery{AttemptedAt: at.UnixMilli()}
	s.location.near.Notes[nearID(6)] = note
	path := s.location.near.path
	if err := s.location.near.save(); err != nil {
		t.Fatal(err)
	}
	s.location.mu.Unlock()
	var again nearHome
	if err := again.open(path, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if d := again.Notes[nearID(6)].Send; d == nil || d.Problem != nearHomeUnsure || d.FinishedAt == 0 {
		t.Fatalf("an attempt nobody saw finish: %+v", d)
	}
	if len(again.Sent) != len(s.location.near.Sent) {
		t.Fatal("the count did not survive the restart")
	}
	if len(f.sent()) != 4 {
		t.Fatal("a restart sent again")
	}
}

// A watch nobody ended is over when its time is, by this Mac's clock, and
// is forgotten an hour later.
func TestNearHomeExpires(t *testing.T) {
	s, f := nearHomeServer(t)
	now := time.Now()
	armNearHome(t, s, f, "fold", 1, now)
	if at := s.location.nextNearHome(0); at != now.Add(nearHomeLongest).UnixMilli() {
		t.Fatal("the alarm is not at the watch's end")
	}
	after := now.Add(nearHomeLongest + time.Second)
	s.location.noteNearHome("", nil, nil, after, nil)
	note := s.location.nearHomeSnapshot()[nearID(1)]
	if note.Reason != nearHomeExpired || note.EndedBy != "service" {
		t.Fatalf("%+v", note)
	}
	if got := endNearHome(t, s, f, "fold", 1, nearHomeNear, after, after); got.Send != nil {
		t.Fatal("an expired watch sent")
	}
	s.location.noteNearHome("", nil, nil, after.Add(nearHomeKept), nil)
	if len(s.location.nearHomeSnapshot()) != 0 {
		t.Fatal("an ended watch was not forgotten")
	}
	// The same row again, from a phone that still holds it, is too old to
	// be a watch.
	armed := nearHomeRow{ID: nearID(1), At: now.UnixMilli(), Ends: now.Add(nearHomeLongest).UnixMilli()}
	s.location.noteNearHome("fold", []nearHomeRow{armed}, nil, after.Add(nearHomeKept), nil)
	if len(s.location.nearHomeSnapshot()) != 0 || len(f.sent()) != 0 {
		t.Fatal("a forgotten watch came back")
	}
}

// Nothing on the Mac can ask for the note: the local command knows only
// shares, and those not for her.
func TestNoMacCommandSendsTheNote(t *testing.T) {
	s, f := nearHomeServer(t)
	for _, op := range []string{"near", "near_home", "note", "arm"} {
		if _, err := s.controlLocation(LocationCommand{Op: op, To: signalWife}, time.Now()); err == nil {
			t.Fatalf("the Mac accepted %q", op)
		}
	}
	if len(f.sent()) != 0 || len(s.location.nearHomeSnapshot()) != 0 {
		t.Fatal("something was armed or sent")
	}
}

// An owner's own cancel needs no attention and leaves no topic; a watch that
// ended without her being told, or with her told, still does.
func TestNearHomeCancelLeavesNoTopic(t *testing.T) {
	store, err := openLocation("", "")
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	now := time.Now().UnixMilli()
	store.mu.Lock()
	store.near.Notes = map[string]nearHomeNote{
		"cancelled": {ArmedAt: now, EndedAt: now, Reason: nearHomeCancelled},
		"expired":   {ArmedAt: now, EndedAt: now, Reason: nearHomeExpired},
		"live":      {ArmedAt: now},
	}
	store.mu.Unlock()
	feed := &topicFeed{}
	if err := store.projectNearHome(feed); err != nil {
		t.Fatal(err)
	}
	if _, ok := feed.state.Context["context:nearhome/cancelled/ended"]; ok {
		t.Fatal("a cancelled watch left a topic")
	}
	if _, ok := feed.state.Context["context:nearhome/expired/ended"]; !ok || len(feed.state.Context) != 2 {
		t.Fatalf("topics: %+v", feed.state.Context)
	}
}
