// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

package service

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const ownAccount = "0b7e1c52-6f5d-4a3e-9d1c-2f8a7b6c5d4e"

func (p *outboundPad) proposeSelf(from, body string) string {
	p.t.Helper()
	// A name that reads as it, with a person's number and account: it is the
	// owner's own account all the same, and those are dropped.
	return p.propose(OutboundCommand{ToName: "note to self", ToNumber: "+61400000002", ToAddress: imogenAccount, From: from, Body: body})
}

// A message to Note to Self asks for the owner's own account as that, needs no
// card to verify anyone, is approved and sent under a line saying an agent
// wrote it, and ends when Signal takes it.
func TestNoteToSelfIsSentUnderALineThatSaysAnAgentWroteIt(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	p := newOutboundPad(t)
	p.signal.own, p.signal.delivery = ownAccount, "sent"
	id := p.proposeSelf(" Claude in jevons ", "The build is green.")
	if asked := p.signal.last("lookup"); len(asked) != 1 || asked["self"] != true {
		t.Fatalf("the sender was asked for %v", asked)
	}
	if got := p.row("SELECT name || ':' || status || ':' || number_given FROM outbound_contact"); got != "Note to Self:verified:" {
		t.Fatalf("the contact is %q", got)
	}
	const sent = "[From an agent, not typed by you: Claude in jevons]\nThe build is green."
	shows := func(id, want string) {
		t.Helper()
		lines := outboundLines(t, p.row("SELECT detail FROM outbound_message WHERE id = '"+id+"'"))
		if lines[2].Label != "Message" || lines[2].Block != want {
			t.Errorf("the owner approves %+v, want %q", lines[2], want)
		}
	}
	shows(id, sent)
	if got := p.row("SELECT body FROM outbound_message"); got != "The build is green." {
		t.Errorf("the words to edit are %q", got)
	}
	p.answer(id, 1, "edit", "The build is red.", "", "")
	shows(id, strings.Replace(sent, "green", "red", 1))
	p.send(id)
	got := p.signal.last("message")
	if got["body"] != "The build is red." || got["from"] != "Claude in jevons" || got["aci"] != ownAccount {
		t.Fatalf("the sender was handed %v", got)
	}
	d := p.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft
	if d.Status != "sent" || d.Delivery != "" || !d.Own || p.signal.count("delivery") != 0 {
		t.Errorf("after Signal took it: %+v, asked about its delivery %d times", d, p.signal.count("delivery"))
	}
	if !strings.Contains(logged.String(), "no delivery receipt is expected there (assumed, not verified)") {
		t.Errorf("the log says nothing of the receipt: %s", logged.String())
	}
	// Asked again it is the same contact; and a person's message has no from.
	shows(p.proposeSelf("", "Again."), "[From an agent, not typed by you]\nAgain.")
	if n := p.s.outbound.store.count(t, "SELECT count(*) FROM outbound_contact_fact"); n != 1 {
		t.Errorf("%d contacts", n)
	}
	q := newOutboundPad(t)
	id = q.propose(OutboundCommand{Body: "Hello.", From: "Claude"})
	q.verify()
	q.send(id)
	if got := q.signal.last("message"); got == nil || got["from"] != nil {
		t.Errorf("for a person the sender was handed %v", got)
	}
}

// Who asks always passes the sender's rule (approved.rs, from_ok), and reads
// as near to what it was as ASCII does, proposed or revised.
func TestWhoAsksAlwaysPassesTheSender(t *testing.T) {
	for from, want := range map[string]string{
		"Claude in jevons (thread 5d2c1e0f)": "Claude in jevons (thread 5d2c1e0f)",
		"Codex in café-señor-Łódź":           "Codex in cafe-senor-Lodz",
		"Straße":                             "Strasse",
		"me] typed by you [":                 "me typed by you",
		"Cl\u0430ude":                        "Cl?ude",
		"東京 repo":                            "? repo",
		"\uff3bx\uff3d":                      "x",
		"a\n\tb\u200b\xff":                   "a b?",
		"[]":                                 "",
		strings.Repeat("é", 100):             strings.Repeat("e", 64),
	} {
		got := OutboundFrom(from)
		if got != want || len(got) > 64 || strings.IndexFunc(got, func(r rune) bool { return r < ' ' || r > '~' || r == '[' || r == ']' }) >= 0 {
			t.Errorf("%q is %q, want %q", from, got, want)
		}
	}
	p := newOutboundPad(t)
	p.signal.own = ownAccount
	id := p.proposeSelf("Codex in café [x] "+strings.Repeat("é", 60), "x")
	p.send(id)
	if got := p.signal.last("message")["from"]; got != "Codex in cafe x "+strings.Repeat("e", 48) {
		t.Errorf("the sender was handed from %q", got)
	}
	id = p.proposeSelf("Claude", "y")
	if reply := p.s.outbound.command(OutboundCommand{Op: "revise", ID: id, From: "Zoë]", Body: "z"}); reply.Problem != "" {
		t.Fatal(reply.Problem)
	}
	p.settle()
	p.send(id)
	if got := p.signal.last("message")["from"]; got != "Zoe" {
		t.Errorf("revised, the sender was handed from %q", got)
	}
}

// A changed key of the owner's own is a notice with the command that accepts
// it, typed and never run by a tap, until the sender answers for the account.
func TestTheOwnersChangedKeyIsANoticeWithTheCommand(t *testing.T) {
	const id = "notice:signal/own-key"
	const changed = `{"refused":"own_identity_changed"}`
	card := func(p *outboundPad) *contextTopic {
		p.settle()
		p.s.projectOwnKeyNotice()
		if c, up := p.s.topics.state.Context[id]; up {
			return &c
		}
		return nil
	}
	newPad := func() *outboundPad {
		p := newOutboundPad(t)
		p.signal.own = ownAccount
		p.s.topics.path = filepath.Join(t.TempDir(), "topic-state.json")
		return p
	}
	p := newPad()
	p.proposeSelf("Claude", "x")
	if card(p) != nil {
		t.Fatal("a notice with nothing wrong")
	}
	p.signal.answer = map[string]string{"lookup": changed}
	p.proposeSelf("Claude", "y")
	c := card(p)
	if c == nil {
		t.Fatal("no notice")
	}
	if !strings.Contains(c.Summary, "run install-self at the Mac") || c.Detail != "```sh run\nsudo -u signalhelper /usr/local/libexec/signal-helper install-self\n```" {
		t.Errorf("the notice is %+v", c)
	}
	blocks := topicTerminalBlocks(withContext(nil, map[string]contextTopic{id: *c})[0])
	if len(blocks) != 1 || blocks[0].Text != outboundInstallSelf || blocks[0].Run {
		t.Errorf("a pad is offered %+v", blocks)
	}
	// It outlives a restart, and goes with no message proposed: the sender is
	// asked again, but not at every sweep.
	p.open()
	asked := p.signal.count("lookup")
	p.s.outbound.sweep()
	if card(p) == nil || p.signal.count("lookup") != asked {
		t.Errorf("after a restart: asked %d times more", p.signal.count("lookup")-asked)
	}
	p.now = p.now.Add(outboundOwnKeyEvery)
	p.s.outbound.sweep()
	if card(p) == nil || p.signal.count("lookup") != asked+1 {
		t.Errorf("still changed, and asked %d times", p.signal.count("lookup")-asked)
	}
	p.signal.answer = nil
	p.now = p.now.Add(outboundOwnKeyEvery)
	p.s.outbound.sweep()
	if card(p) != nil {
		t.Error("the notice stays after install-self")
	}
	// A send that meets the change says so too.
	p = newPad()
	m := p.proposeSelf("Claude", "x")
	p.signal.answer = map[string]string{"message": changed, "lookup": changed}
	p.send(m)
	if card(p) == nil {
		t.Error("no notice after the send was refused")
	}
}

// The first line counts towards the limit, however the words come.
func TestTheLineOverANoteToSelfIsWithinTheLimits(t *testing.T) {
	p := newOutboundPad(t)
	p.signal.own = ownAccount
	room := outboundBodyBytes - len(outboundMarked("Claude", "")) - 1
	id := p.proposeSelf("Claude", strings.Repeat("a", room))
	over := strings.Repeat("a", room+1)
	for name, c := range map[string]OutboundCommand{
		"too long":         {Op: "propose", ToName: "Note to Self", From: "Claude", Body: over},
		"revised too long": {Op: "revise", ID: id, From: "Claude", Body: over},
	} {
		if reply := p.s.outbound.command(c); reply.Problem == "" {
			t.Errorf("%s: taken", name)
		} else if strings.Contains(name, "long") && !strings.Contains(reply.Problem, "2,000 bytes with its first line") {
			t.Errorf("%s: %s", name, reply.Problem)
		}
	}
	p.answer(id, 1, "edit", over, "", "")
	if got := p.row("SELECT problem FROM outbound_result"); !strings.Contains(got, "2,000 bytes with its first line") {
		t.Errorf("a long edit: %q", got)
	}
	if got := p.row("SELECT rev FROM outbound_message"); got != "1" {
		t.Errorf("revision %s", got)
	}
}

// Every way the sender turns Note to Self down says what to do about it, when
// it is looked up and when it is sent to.
func TestNoteToSelfNotReadySaysWhatToDoAtTheMac(t *testing.T) {
	for refused, want := range map[string]string{
		"no_policy":            outboundInstallSelf,
		"own_identity_changed": "run install-self at the Mac",
		"malformed":            "too old for Note to Self",
	} {
		p := newOutboundPad(t)
		p.signal.answer = map[string]string{"lookup": `{"refused":"` + refused + `"}`}
		id := p.proposeSelf("Claude", "x")
		if d := p.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft; d.Addressee != "unresolved" || !strings.Contains(d.AddresseeDetail, want) {
			t.Errorf("%s at the lookup: %+v", refused, d)
		}
	}
	for refused, want := range map[string]string{
		"no_policy":            "signal-helper install-self",
		"own_identity_changed": "key changed",
		"own_account":          "goes to Note to Self",
		"from":                 "name of who asked",
	} {
		p := newOutboundPad(t)
		p.signal.own = ownAccount
		id := p.proposeSelf("Claude", "x")
		p.signal.answer = map[string]string{"message": `{"refused":"` + refused + `"}`}
		latched := refused == "no_policy" || refused == "own_identity_changed"
		if latched {
			p.signal.answer["lookup"] = p.signal.answer["message"]
		}
		p.send(id)
		if got := p.row("SELECT status || ':' || problem FROM outbound_message"); !strings.HasPrefix(got, "failed:Nothing was sent.") || !strings.Contains(got, want) {
			t.Errorf("%s at the send: %q", refused, got)
		}
		if !latched {
			continue
		}
		if got := p.row("SELECT status FROM outbound_contact"); got != "unresolved" {
			t.Errorf("%s: the card still offers Send: %q", refused, got)
		}
		// Set up again at the Mac, the next proposal finds it.
		p.signal.answer = nil
		id = p.proposeSelf("Claude", "y")
		p.send(id)
		if got := p.status(id); got != "sent" {
			t.Errorf("%s, once it is set up again: %s", refused, got)
		}
	}
}

// No person stands for the owner's own account, or it for a person.
func TestNoteToSelfIsNobodyElse(t *testing.T) {
	// Imogen's request gives the owner's own account id.
	p := newOutboundPad(t)
	p.signal.own = ownAccount
	id := p.propose(OutboundCommand{ToName: "Imogen", ToAddress: ownAccount, Body: "x", From: "a]"})
	if got := p.status(id); got != "withdrawn" {
		t.Errorf("a message to Imogen on the owner's own account is %s", got)
	}
	// The sender's answer for Note to Self is somebody.
	p = newOutboundPad(t)
	p.signal.answer = map[string]string{"lookup": `{"found":{"aci":"` + imogenAccount + `","in_contacts":true,"name":"Imogen","number_end":"002","identity":"BXlkZW50aXR5","safety_number":"` + imogenSafety + `","trusted":true,"trusted_as":"Imogen"}}`}
	p.proposeSelf("", "x")
	if got := p.row("SELECT status FROM outbound_contact"); got != "unresolved" {
		t.Errorf("Note to Self answered with Imogen is %s", got)
	}
	// A verification of it is told as what it is.
	p = newOutboundPad(t)
	p.propose(OutboundCommand{Body: "x"})
	p.signal.answer = map[string]string{"trust": `{"refused":"own_account"}`}
	c := p.contact()
	text := p.challenge(stepUpVerifyContact, "outbound_contact", "id = '"+c+"'")
	p.answer(c, 0, "verify", "", text, p.finger.sign(text))
	if got := p.row("SELECT problem FROM outbound_contact"); !strings.Contains(got, "your own Signal account") {
		t.Errorf("own_account is told as %q", got)
	}
}
