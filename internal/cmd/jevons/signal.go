// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// The agent-facing way to send a Signal message: `jevons signal` here, and
// the message_* tools of `jevons mcp` (mcp_tools.go), which share the states
// below. Both only propose an outbound draft
// (docs/design/outbound-messages.md), read its state and withdraw it.
// Nothing here can send or approve: the owner's fingerprint on a pad does.

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"io"
	"strings"
	"time"

	"github.com/marcelocantos/jevons/internal/service"
)

const signalUsage = `usage: jevons signal send --to NAME [--spoken NICKNAME] [--number +61...] [--from WHO] [--wait 300s] < message.txt
       jevons signal status ID [--wait 300s]
       jevons signal cancel ID

Asks the owner to approve a Signal message to the person named NAME in their
Signal contacts (or, with --number, the person on that number), or to their own
Note to Self when NAME is self, me or "note to self". NAME may be what the
owner calls them (jevons outbound nicknames). When it could be several
people nothing is asked, and they are listed: ask the owner which, then send
to that full name with --spoken the name they used. It prints
the request id and its state: pending (waiting for the owner), approved
(fingerprinted; on its way), delivered, sent (Note to Self only, and
final: no delivery receipt is expected there), failed (the send failed; the owner
may send it again or decline it), or refused (with why: final, and the
request is withdrawn). Nothing is sent without the owner's fingerprint.
cancel withdraws a request that has not been sent. A message to Note to Self
starts with a line saying an agent wrote it, naming --from; the line counts
towards the 2,000 bytes.`

const (
	signalPending   = "pending"
	signalApproved  = "approved"
	signalDelivered = "delivered"
	// signalSent is the end of a message to Note to Self, which nothing
	// says the arrival of.
	signalSent    = "sent"
	signalFailed  = "failed"
	signalRefused = "refused"

	// The longest one call waits for a request to settle.
	signalMaxWait = 5 * time.Minute
	// How long a proposal waits for Signal to say who the person is, so
	// that its answer says whether they are the one asked for.
	signalResolveWait = 20 * time.Second
)

var signalPoll = time.Second

type signalAsk func(string, service.OutboundCommand) (service.OutboundReply, error)

// signalResult is what an agent is told. Status is the draft's own word.
// Final says the state will not change again.
type signalResult struct {
	ID     string `json:"id,omitempty"`
	To     string `json:"to"`
	State  string `json:"state"`
	Final  bool   `json:"final"`
	Status string `json:"status,omitempty"`
	Detail string `json:"detail,omitempty"`
}

func signalOf(d *service.OutboundDraftInfo) signalResult {
	r := signalResult{ID: d.ID, To: d.To, State: signalPending, Status: d.Status, Detail: d.Problem}
	switch d.Status {
	case "sending", "unsure":
		r.State = signalApproved
	case "sent":
		r.State = signalApproved
		if d.Own {
			r.State, r.Final, r.Detail = signalSent, true, "Signal took it. No delivery receipt is expected for Note to Self, so whether it shows there is not checked."
		} else if d.Delivery == "delivered" {
			r.State, r.Final = signalDelivered, true
		} else if d.Delivery != "" {
			r.Detail = "delivery: " + d.Delivery
		}
	case "failed":
		// Not the end: the owner's card offers to send it again.
		r.State = signalFailed
		if r.Detail == "" {
			r.Detail = "The send failed. The owner may send it again or decline it; withdraw it if it should not go."
		}
	case "declined", "withdrawn":
		r.State, r.Final = signalRefused, true
	case "changes":
		r.Detail = "the owner asked for changes: " + d.Changes
	case "draft":
		if d.Addressee == "unresolved" {
			// Signal could not name them, so no fingerprint can be given.
			r.State, r.Final, r.Detail = signalRefused, true, d.AddresseeDetail
		}
	}
	if r.Detail == "" && d.Addressee == "unverified" && r.State == signalPending {
		r.Detail = "The owner is asked to verify " + d.To + " first, then to approve the message."
	}
	return r
}

// signalSelf says a name is one the owner's own account is asked for by.
func signalSelf(to string) bool {
	switch strings.ToLower(strings.TrimSpace(to)) {
	case "self", "me", "myself", "note to self", "note-to-self":
		return true
	}
	return false
}

// signalSettle ends what a refused request leaves behind: a draft refused
// for its person is still a draft, and a later proposal or the owner could
// take it up. It is withdrawn here, so refused is final.
func signalSettle(root string, r signalResult, ask signalAsk) signalResult {
	if r.State != signalRefused || r.ID == "" || r.Status != "draft" {
		return r
	}
	if reply, err := ask(root, service.OutboundCommand{Op: "withdraw", ID: r.ID}); err != nil || reply.Draft == nil {
		r.Detail += " (It could not be withdrawn: withdraw it with its id.)"
		r.Final = false
	} else {
		r.Status = reply.Draft.Status
	}
	return r
}

// signalProposal is one message to propose: the person by name, and by
// number or account when the name alone does not say who.
type signalProposal struct {
	To, Spoken, Number, Address, Text, File, Note, From string
}

func signalSend(root string, p signalProposal, ask signalAsk) (signalResult, error) {
	if signalSelf(p.To) {
		p.To, p.Spoken, p.Number, p.Address = service.OutboundSelfName, "", "", ""
	}
	if p.To == "" || (p.Text == "" && p.File == "") {
		return signalResult{}, errors.New("say who it is to and what it says")
	}
	reply, err := ask(root, service.OutboundCommand{Op: "propose", ToName: p.To, Spoken: p.Spoken, ToNumber: p.Number, ToAddress: p.Address, Body: p.Text, File: p.File, Note: p.Note, From: p.From})
	if err != nil {
		return signalResult{}, err
	}
	if reply.Draft == nil {
		return signalResult{}, errors.New("the Jevons service gave no request back")
	}
	// Signal is asked who they are: wait a little for its answer, so the
	// caller learns at once whether this is the person it meant.
	deadline := time.Now().Add(signalResolveWait)
	d := reply.Draft
	for d.Status == "draft" && d.Addressee == "resolving" && time.Now().Before(deadline) {
		time.Sleep(signalPoll)
		if reply, err = ask(root, service.OutboundCommand{Op: "status", ID: d.ID}); err != nil || reply.Draft == nil {
			break
		}
		d = reply.Draft
	}
	return signalSettle(root, signalOf(d), ask), nil
}

// signalStatus reads a request, waiting up to wait for it to be delivered,
// refused, failed or asked to change. When the wait runs out it says the
// state as it stands.
func signalStatus(root, id string, wait time.Duration, ask signalAsk) (signalResult, error) {
	if id == "" {
		return signalResult{}, errors.New("say which request, by its id")
	}
	deadline := time.Now().Add(min(wait, signalMaxWait))
	for {
		reply, err := ask(root, service.OutboundCommand{Op: "status", ID: id})
		if err != nil {
			return signalResult{}, err
		}
		if reply.Draft == nil {
			return signalResult{}, errors.New("the Jevons service gave no request back")
		}
		r := signalOf(reply.Draft)
		if r.Final || r.State == signalFailed || reply.Draft.Status == "changes" || !time.Now().Before(deadline) {
			return signalSettle(root, r, ask), nil
		}
		time.Sleep(signalPoll)
	}
}

// signalCancel withdraws a request that has not been sent.
func signalCancel(root, id string, ask signalAsk) (signalResult, error) {
	if id == "" {
		return signalResult{}, errors.New("say which request, by its id")
	}
	reply, err := ask(root, service.OutboundCommand{Op: "withdraw", ID: id})
	if err != nil {
		return signalResult{}, err
	}
	if reply.Draft == nil {
		return signalResult{}, errors.New("the Jevons service gave no request back")
	}
	return signalOf(reply.Draft), nil
}

// signalText is a message read from standard input: the one newline a shell
// adds at its end is not part of it.
func signalText(in io.Reader) (string, error) {
	raw, err := io.ReadAll(io.LimitReader(in, maxOutboundInput+1))
	if err != nil {
		return "", err
	}
	if len(raw) > maxOutboundInput {
		return "", errors.New("a message read from standard input is at most 8 KiB")
	}
	return strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r"), nil
}

func signalCommand(root string, args []string, in io.Reader, out io.Writer, ask signalAsk) error {
	usage := errors.New(signalUsage)
	if len(args) == 0 {
		return usage
	}
	fs := flag.NewFlagSet("signal "+args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	wait := fs.Duration("wait", 0, "wait this long for delivery or refusal")
	var r signalResult
	var err error
	switch args[0] {
	case "send":
		var p signalProposal
		fs.StringVar(&p.To, "to", "", "the person's name in the owner's Signal contacts")
		fs.StringVar(&p.Spoken, "spoken", "", "the shorter name the owner used, once they said who they meant")
		fs.StringVar(&p.Number, "number", "", "their number, when the name alone does not say who")
		fs.StringVar(&p.From, "from", "", "who asks, for the owner (shown as unchecked)")
		if fs.Parse(args[1:]) != nil || fs.NArg() != 0 {
			return usage
		}
		if p.Text, err = signalText(in); err != nil {
			return err
		}
		r, err = signalSend(root, p, ask)
		if err == nil && r.ID != "" && !r.Final && *wait > 0 {
			r, err = signalStatus(root, r.ID, *wait, ask)
		}
	case "status", "cancel":
		if len(args) < 2 || strings.HasPrefix(args[1], "-") || fs.Parse(args[2:]) != nil || fs.NArg() != 0 {
			return usage
		}
		if args[0] == "cancel" {
			r, err = signalCancel(root, args[1], ask)
		} else {
			r, err = signalStatus(root, args[1], *wait, ask)
		}
	default:
		return usage
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(r)
}
