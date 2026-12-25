// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"net"
	"strings"
	"testing"
	"time"
)

// The audit of agent tools (2026-12-24): a device's first chat, where no
// device can approve it, was given on the Mac's word, and that word was a
// field any process of the owner's could send over the socket. It now comes
// only from a process with a terminal, as `jevons pad trust` is run; from
// none (an agent's tool, an MCP server, as they are started) it gives
// nothing. A speed bump: a process can make itself a terminal.
func TestTheMacsWordOverTheSocketComesFromATerminal(t *testing.T) {
	root := privateTestRoot(t)
	f := &pairingFixture{s: openServerIn(t, root), token: map[string]string{}, hand: newStepUpFinger(t)}
	f.fold = f.pair(t, "Fold")
	f.s.setStepUpDevices([]string{f.fold.ID})
	f.s.reviewPairings()
	phone := f.pair(t, "Phone")
	f.s.reviewPairings()
	// Nobody can approve: the fold is gone, and long enough ago.
	if err := Revoke(root, f.fold.ID); err != nil {
		t.Fatal(err)
	}
	f.s.reviewPairings()
	later := time.Now().Add(stepUpCoolOff + time.Minute)
	f.s.stepup.mu.Lock()
	f.s.stepup.now = func() time.Time { return later }
	f.s.stepup.mu.Unlock()
	stop, err := f.s.StartNotices()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	// The test runs with no terminal, as an agent's process does.
	if reply, err := StepUp(root, StepUpCommand{Op: "trust", Device: phone.ID, Confirm: true}); err == nil || !strings.Contains(err.Error(), "owner at a terminal") || f.chat(t, phone.ID) {
		t.Fatalf("the Mac's word from no terminal: %+v %v", reply, err)
	}
	// Asked without the word, it is asked as before.
	if reply, err := StepUp(root, StepUpCommand{Op: "trust", Device: phone.ID}); err != nil || reply.Status != "bootstrap" {
		t.Fatalf("asked: %+v %v", reply, err)
	}
	// From a terminal, the word is taken.
	was := noticeAtTerminal
	noticeAtTerminal = func(*net.UnixConn) bool { return true }
	defer func() { noticeAtTerminal = was }()
	if reply, err := StepUp(root, StepUpCommand{Op: "trust", Device: phone.ID, Confirm: true}); err != nil || reply.Status != "trusted" || !f.chat(t, phone.ID) {
		t.Fatalf("the Mac's word from a terminal: %+v %v", reply, err)
	}
}
