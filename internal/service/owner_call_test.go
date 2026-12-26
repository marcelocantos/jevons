// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"testing"
	"time"
)

func TestOwnerCallConvergesOnTheFold(t *testing.T) {
	s, root := locationServer(t)
	// The shared fixture gives id "other" the Fold's display name.
	fold := s.openFor(t, "other")
	other := s.openFor(t, "fold")
	cmd := OwnerCallCommand{Op: "place", Reason: "The 13:17 reminder", Topic: "lunch", Thread: "other"}
	if _, err := ControlOwnerCall(root, cmd); err == nil {
		t.Fatal("another thread was allowed to call")
	}
	cmd.Thread = "mcp:" + overseerCaller
	now := time.Now()
	call, err := s.controlOwnerCall(cmd, now)
	if err != nil || call.State != "ringing" {
		t.Fatalf("place: %+v, %v", call, err)
	}
	if _, err := s.controlOwnerCall(cmd, now); err == nil {
		t.Fatal("a second concurrent call was allowed")
	}
	func() {
		other.mu.Lock()
		defer other.mu.Unlock()
		if got := other.chat.scalar(t, "SELECT count(*) FROM owner_call"); got != "0" {
			t.Errorf("call leaked to the other pad: %s", got)
		}
	}()
	func() {
		fold.mu.Lock()
		defer fold.mu.Unlock()
		if got := fold.chat.scalar(t, "SELECT address FROM owner_call"); got != "topic/lunch" {
			t.Errorf("Fold got address %q", got)
		}
		fold.device.write(t, "CREATE TABLE owner_call_state (pk INTEGER PRIMARY KEY, call_id TEXT UNIQUE, state TEXT, missed_shown INTEGER NOT NULL DEFAULT 0)")
		fold.device.write(t, "INSERT INTO owner_call_state (call_id, state) VALUES (?, 'in_call')", call.ID)
		fold.deviceColumns = nil
	}()
	status := OwnerCallCommand{Op: "status", Thread: cmd.Thread, ID: call.ID}
	got, err := s.controlOwnerCall(status, now)
	if err != nil || got.State != "in_call" {
		t.Fatalf("answer: %+v, %v", got, err)
	}
	// Past the spacing rule, a live call still prevents overlap for either
	// form of the command, including scheduling a near-future ring.
	later := now.Add(2 * callGap)
	for _, at := range []time.Time{{}, later, later.Add(callGap)} {
		cmd.At = at
		if _, err := s.controlOwnerCall(cmd, later); err == nil || err.Error() != "a call is already in progress" {
			t.Errorf("live overlap at %v: %v", at, err)
		}
	}
	func() {
		fold.mu.Lock()
		defer fold.mu.Unlock()
		fold.device.write(t, "UPDATE owner_call_state SET state = 'ended' WHERE call_id = ?", call.ID)
	}()
	got, err = s.controlOwnerCall(status, now)
	if err != nil || got.State != "ended" {
		t.Fatalf("hang up: %+v, %v", got, err)
	}
	testID := "test:local-call"
	fold.mu.Lock()
	fold.device.write(t, "INSERT INTO owner_call_state (call_id, state) VALUES (?, 'answered')", testID)
	fold.mu.Unlock()
	end := OwnerCallCommand{Op: "end", Thread: cmd.Thread, ID: testID}
	if call, err := s.controlOwnerCall(end, now.Add(2*callGap)); err != nil || call.State != "ended" {
		t.Fatalf("end the Fold's local test call: %+v, %v", call, err)
	}
	cmd.At = now.Add(2 * callGap)
	scheduled, err := s.controlOwnerCall(cmd, now)
	if err != nil || scheduled.State != "scheduled" {
		t.Fatalf("schedule: %+v, %v", scheduled, err)
	}
	fold.mu.Lock()
	early, earlyErr := alertFacts(fold.chat.db, scheduled.At-1)
	due, dueErr := alertFacts(fold.chat.db, scheduled.At)
	expired, expiredErr := alertFacts(fold.chat.db, scheduled.Expires)
	fold.mu.Unlock()
	key := "missed-call:" + scheduled.ID
	if expiredErr != nil || expired[key] != "missed" || expired["call:"+scheduled.ID] != "" {
		t.Fatalf("offline expiry should wake for a miss: %v, %v", expired, expiredErr)
	}
	wakes := &wakeBook{}
	address := wakeAddress{Platform: "android", Token: "example-address-for-the-test"}
	at := time.UnixMilli(scheduled.Expires)
	wakes.decide("fold", address, due, false, at)
	if send, high := wakes.decide("fold", address, expired, false, at); !send || !high {
		t.Fatal("missing high-priority wake for expired call")
	}
	wakes.accepted("fold", expired, true, at)
	if send, _ := wakes.decide("fold", address, expired, false, at.Add(wakeSpacing)); !send {
		t.Fatal("an accepted push does not establish that the notification was shown")
	}
	if earlyErr != nil || dueErr != nil || early["call:"+scheduled.ID] != "" || due["call:"+scheduled.ID] == "" {
		t.Fatalf("scheduled wake: %v %v %v %v", early, due, earlyErr, dueErr)
	}
	status.ID = scheduled.ID
	got, err = s.controlOwnerCall(status, time.UnixMilli(scheduled.Expires))
	if err != nil || got.State != "missed" {
		t.Fatalf("expire: %+v, %v", got, err)
	}
	fold.mu.Lock()
	fold.device.write(t, "INSERT INTO owner_call_state (call_id, state, missed_shown) VALUES (?, 'missed', 1)", scheduled.ID)
	fold.mu.Unlock()
	if _, err := s.controlOwnerCall(status, at); err != nil {
		t.Fatal(err)
	}
	fold.mu.Lock()
	shown, err := alertFacts(fold.chat.db, scheduled.Expires)
	fold.mu.Unlock()
	if err != nil || shown[key] != "" {
		t.Fatalf("shown miss should no longer wake: %v, %v", shown, err)
	}

	cmd.At = time.Time{}
	secondAt := now.Add(5 * callGap)
	second, err := s.controlOwnerCall(cmd, secondAt)
	if err != nil {
		t.Fatal(err)
	}
	end.ID = second.ID
	if call, err := s.controlOwnerCall(end, secondAt); err != nil || call.State != "ended" {
		t.Fatalf("end a service call: %+v, %v", call, err)
	}

}
