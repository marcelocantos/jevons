// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/service"
)

// `jevons outbound` proposes and asks after a message. It has no verb that
// sends: only the owner's fingerprint on a pad does.
func TestOutboundProposesAndNeverSends(t *testing.T) {
	var asked []service.OutboundCommand
	ask := func(_ string, c service.OutboundCommand) (service.OutboundReply, error) {
		asked = append(asked, c)
		return service.OutboundReply{Outbound: true, Draft: &service.OutboundDraftInfo{ID: "m1", Rev: 1, To: c.ToName, Status: "draft", Addressee: "unverified"},
			Approvers: &struct {
				Keys []service.OutboundApprover `json:"keys"`
			}{Keys: []service.OutboundApprover{{Name: "Fold", PublicKey: "KEY"}}}}, nil
	}
	var out bytes.Buffer
	run := func(in string, args ...string) error {
		out.Reset()
		return outbound("home", args, strings.NewReader(in), &out, ask)
	}
	if err := run("Hello Imogen.\n", "propose", "--to", "Imogen", "--number", "+61400000002", "--file", "briefing.md", "--note", "As a file.", "--from", "Overseer"); err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.Abs("briefing.md")
	if c := asked[0]; c.Op != "propose" || c.ToName != "Imogen" || c.ToNumber != "+61400000002" || c.Body != "Hello Imogen." || c.File != want || c.Note != "As a file." || c.From != "Overseer" {
		t.Fatalf("%+v", c)
	}
	if !strings.Contains(out.String(), `"Status": "draft"`) || !strings.Contains(out.String(), `"Addressee": "unverified"`) {
		t.Fatalf("what the proposer is told: %s", out.String())
	}
	if err := run("New words.", "revise", "m1"); err != nil || asked[1].Op != "revise" || asked[1].ID != "m1" || asked[1].Body != "New words." {
		t.Fatalf("%v %+v", err, asked[1])
	}
	if err := run("", "approvers"); err != nil || !strings.Contains(out.String(), `"public_key": "KEY"`) {
		t.Fatalf("%v %s", err, out.String())
	}
	n := len(asked)
	for _, args := range [][]string{{}, {"send", "m1"}, {"approve", "m1"}, {"status"}, {"revise"}, {"propose", "--to", "Imogen", "extra"}} {
		if err := run("x", args...); err == nil {
			t.Errorf("%v: taken", args)
		}
	}
	if err := run(strings.Repeat("a", maxOutboundInput+1), "propose", "--to", "Imogen"); err == nil {
		t.Error("an oversize message was read")
	}
	if len(asked) != n {
		t.Fatalf("the service was asked: %+v", asked[n:])
	}
}

// `jevons outbound install-approvers` is the Mac's half of adding a device:
// it waits for an approving device's fingerprint over the new list, hands
// exactly that signed list to the sender's admin-only verb, and has the
// service read the list from the sender whatever happened.
func TestOutboundInstallApproversWaitsForTheFingerprintThenRunsTheSender(t *testing.T) {
	wait, poll, install := outboundInstallWait, outboundInstallPoll, outboundInstall
	t.Cleanup(func() { outboundInstallWait, outboundInstallPoll, outboundInstall = wait, poll, install })
	outboundInstallPoll = time.Millisecond
	var ops []string
	var handed [][]byte
	var refuses error
	outboundInstall = func(signed []byte, _ io.Writer) error {
		handed = append(handed, signed)
		return refuses
	}
	reply := service.OutboundReply{Outbound: true}
	arrives := 0
	ask := func(_ string, c service.OutboundCommand) (service.OutboundReply, error) {
		ops = append(ops, c.Op)
		got := reply
		if arrives > 0 && len(ops) >= arrives && c.Op == "approvers-signed" {
			got.Signed = []byte("SIGNED LIST")
		}
		return got, nil
	}
	var out bytes.Buffer
	run := func() error {
		ops, handed = nil, nil
		out.Reset()
		return outbound("home", []string{"install-approvers"}, strings.NewReader(""), &out, ask)
	}
	// No device approves there yet: the first list is the other command.
	reply.First = true
	if err := run(); err == nil || !strings.Contains(err.Error(), "jevons outbound approvers | sudo") || handed != nil {
		t.Fatalf("with no approving device: %v", err)
	}
	// Nothing to add: said, and the sender is not run.
	reply.First = false
	if err := run(); err == nil || !strings.Contains(err.Error(), "there is none to add") || handed != nil {
		t.Fatalf("with nothing to add: %v", err)
	}
	// A device to add: it waits for the fingerprint, then runs the sender
	// with exactly the signed list, and has the service ask the sender.
	reply.Adds, arrives = true, 3
	if err := run(); err != nil || len(handed) != 1 || string(handed[0]) != "SIGNED LIST" || ops[len(ops)-1] != "approvers-asked" ||
		!strings.Contains(out.String(), "Waiting for your fingerprint") {
		t.Fatalf("%v, handed %q, asked %v, said %q", err, handed, ops, out.String())
	}
	// The sender refused, the owner cancelled, or it failed part way: this
	// command cannot tell which, so it says what it knows and where to look,
	// never that nothing changed. The service still asks the sender.
	refuses = errors.New("exit status 1")
	if err := run(); err == nil || strings.Contains(err.Error(), "Nothing was changed") || !strings.Contains(err.Error(), "exit status 1") ||
		!strings.Contains(err.Error(), "printed above") || ops[len(ops)-1] != "approvers-asked" {
		t.Fatalf("after the sender refused: %v, %v", err, ops)
	}
	// No fingerprint comes: it stops, and the sender is never run.
	arrives, outboundInstallWait = 0, 5*time.Millisecond
	if err := run(); err == nil || !strings.Contains(err.Error(), "no fingerprint approval came") || handed != nil {
		t.Fatalf("with no fingerprint: %v", err)
	}
	if err := outbound("home", []string{"install-approvers", "extra"}, strings.NewReader(""), &out, ask); err == nil {
		t.Fatal("an argument was taken")
	}
}
