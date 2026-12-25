// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/service"
)

// fakeOutbound is a service that answers outbound commands from a script of
// drafts, recording what it was asked.
type fakeOutbound struct {
	asked []service.OutboundCommand
	// next gives the draft for a command; nil answers no draft.
	next func(service.OutboundCommand) *service.OutboundDraftInfo
}

func (f *fakeOutbound) ask(_ string, c service.OutboundCommand) (service.OutboundReply, error) {
	f.asked = append(f.asked, c)
	return service.OutboundReply{Outbound: true, Draft: f.next(c)}, nil
}

func (f *fakeOutbound) ops() string {
	var ops []string
	for _, c := range f.asked {
		ops = append(ops, c.Op)
	}
	return strings.Join(ops, " ")
}

func quickSignal(t *testing.T) {
	old := signalPoll
	signalPoll = time.Millisecond
	t.Cleanup(func() { signalPoll = old })
}

func TestSignalStates(t *testing.T) {
	for _, c := range []struct {
		d     service.OutboundDraftInfo
		want  string
		final bool
	}{
		{service.OutboundDraftInfo{Status: "draft", Addressee: "resolving"}, signalPending, false},
		{service.OutboundDraftInfo{Status: "draft", Addressee: "unresolved"}, signalRefused, true},
		{service.OutboundDraftInfo{Status: "draft", Addressee: "verified", To: "Imogen Smith", Asked: "Imogen"}, signalPending, false},
		{service.OutboundDraftInfo{Status: "changes"}, signalPending, false},
		{service.OutboundDraftInfo{Status: "sending"}, signalApproved, false},
		{service.OutboundDraftInfo{Status: "unsure"}, signalApproved, false},
		{service.OutboundDraftInfo{Status: "sent", Delivery: "late"}, signalApproved, false},
		{service.OutboundDraftInfo{Status: "sent", Delivery: "delivered"}, signalDelivered, true},
		// Note to Self has no receipt to wait for: sent is its end.
		{service.OutboundDraftInfo{Status: "sent", Own: true}, signalSent, true},
		{service.OutboundDraftInfo{Status: "sent"}, signalApproved, false},
		// A failed send is not the end: the owner may send it again.
		{service.OutboundDraftInfo{Status: "failed"}, signalFailed, false},
		{service.OutboundDraftInfo{Status: "declined"}, signalRefused, true},
		{service.OutboundDraftInfo{Status: "withdrawn"}, signalRefused, true},
	} {
		got := signalOf(&c.d)
		if got.State != c.want || got.Final != c.final {
			t.Errorf("%+v: %s final %v, want %s final %v", c.d, got.State, got.Final, c.want, c.final)
		}
	}
}

// Refused is final: a request refused for its person does not stay behind
// as a draft that a later proposal or the owner could take up.
func TestARefusedRequestIsWithdrawn(t *testing.T) {
	quickSignal(t)
	for name, answer := range map[string]service.OutboundDraftInfo{
		"Signal cannot say who": {ID: "m1", To: "Imogen", Status: "draft", Addressee: "unresolved", AddresseeDetail: "Signal has no such contact."},
	} {
		f := &fakeOutbound{}
		f.next = func(c service.OutboundCommand) *service.OutboundDraftInfo {
			d := answer
			switch c.Op {
			case "propose":
				d.Addressee, d.To = "resolving", "Imogen"
			case "withdraw":
				d.Status = "withdrawn"
			}
			return &d
		}
		r, err := signalSend("home", signalProposal{To: "Imogen", Text: "Hello."}, f.ask)
		if err != nil {
			t.Fatal(name, err)
		}
		if r.State != signalRefused || !r.Final || r.Status != "withdrawn" {
			t.Errorf("%s: %+v", name, r)
		}
		if f.ops() != "propose status withdraw" {
			t.Errorf("%s: asked %s", name, f.ops())
		}
	}
}

// The agent tools only propose, read and withdraw: every request names
// exactly the person given, and nothing approves or sends.
func TestSignalOnlyProposesToTheNamedPerson(t *testing.T) {
	quickSignal(t)
	draft := service.OutboundDraftInfo{ID: "m1", To: "Imogen", Asked: "Imogen", Status: "draft", Addressee: "verified"}
	f := &fakeOutbound{next: func(service.OutboundCommand) *service.OutboundDraftInfo { d := draft; return &d }}
	var out bytes.Buffer
	// The newline a shell adds is not part of the message.
	if err := signalCommand("home", []string{"send", "--to", "Imogen", "--from", "Claude"}, strings.NewReader("Hello.\n"), &out, f.ask); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"state":"pending"`) {
		t.Errorf("said %s", out.String())
	}
	if len(f.asked) != 1 || f.asked[0] != (service.OutboundCommand{Op: "propose", ToName: "Imogen", Body: "Hello.", From: "Claude"}) {
		t.Fatalf("the service was asked: %+v", f.asked)
	}

	out.Reset()
	// The owner's own account is one, whatever number comes with it.
	for _, name := range []string{"self", "Me", "note to self"} {
		if _, err := signalSend("home", signalProposal{To: name, Number: "+61400000000", Address: "x", Text: "x"}, f.ask); err != nil {
			t.Error(name, err)
		}
		if got := f.asked[len(f.asked)-1]; got != (service.OutboundCommand{Op: "propose", ToName: "Note to Self", Body: "x"}) {
			t.Errorf("%s asked %+v", name, got)
		}
	}
	for _, args := range [][]string{{"approve", "m1"}, {"send", "--number", "+61400000000"}, {"status"}, {"cancel"}} {
		if err := signalCommand("home", args, strings.NewReader("x"), &out, f.ask); err == nil {
			t.Errorf("%v: taken", args)
		}
	}

	out.Reset()
	draft.Status, draft.Delivery = "sent", "delivered"
	if err := signalCommand("home", []string{"status", "m1", "--wait", "1s"}, nil, &out, f.ask); err != nil || !strings.Contains(out.String(), `"state":"delivered"`) {
		t.Fatalf("%v %s", err, out.String())
	}

	out.Reset()
	draft.Status = "withdrawn"
	if err := signalCommand("home", []string{"cancel", "m1"}, nil, &out, f.ask); err != nil || !strings.Contains(out.String(), `"state":"refused"`) {
		t.Fatalf("%v %s", err, out.String())
	}
	if last := f.asked[len(f.asked)-1]; last != (service.OutboundCommand{Op: "withdraw", ID: "m1"}) {
		t.Errorf("cancel asked %+v", last)
	}
	for _, c := range f.asked {
		switch c.Op {
		case "propose", "status", "withdraw":
		default:
			t.Errorf("asked %s", c.Op)
		}
	}
}

// A failed send is told as failed, and waiting stops there.
func TestAFailedSendIsItsOwnState(t *testing.T) {
	quickSignal(t)
	f := &fakeOutbound{next: func(service.OutboundCommand) *service.OutboundDraftInfo {
		return &service.OutboundDraftInfo{ID: "m1", To: "Imogen", Status: "failed"}
	}}
	r, err := signalStatus("home", "m1", time.Minute, f.ask)
	if err != nil || r.State != signalFailed || r.Final || r.Detail == "" {
		t.Fatalf("%v %+v", err, r)
	}
	if f.ops() != "status" {
		t.Errorf("asked %s", f.ops())
	}
}
