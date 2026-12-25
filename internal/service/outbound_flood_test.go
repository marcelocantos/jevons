// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// Mythos's review of the agent's Signal tool (2026-12-24). A name alone is
// asked of Signal every time and must name the account it answers with; an
// account already known is never moved by a later answer; the same proposal
// again is the one that waits; and an hour's proposals are bounded below the
// sender's lookups.
func TestANameIsAskedOfSignalAndMustNameWhoItAnswers(t *testing.T) {
	// A person already known on one account, then `--to Imogen --number`
	// someone else: before, the next `--to Imogen` went to that someone.
	p := newOutboundPad(t)
	first := p.propose(OutboundCommand{ToName: "Imogen", ToAddress: imogenAccount, Body: "One."})
	other := strings.Replace(imogenAccount, "2", "3", 1)
	p.signal.people = func(asked map[string]any) outboundFound {
		aci := imogenAccount
		if asked["number"] == "+61400000009" {
			aci = other
		}
		return outboundFound{ACI: aci, InContacts: true, Name: "Imogen Example", Identity: "BXlkZW50aXR5", Safety: imogenSafety}
	}
	p.propose(OutboundCommand{ToName: "Imogen", ToNumber: "+61400000009", Body: "Two."})
	third := p.propose(OutboundCommand{ToName: "Imogen", Body: "Three."})
	if got := p.signal.last("lookup"); got["name"] != "Imogen" || len(got) != 1 {
		t.Fatalf("a name alone was not asked of Signal: %+v", got)
	}
	if a, b := p.row("SELECT contact FROM outbound_message WHERE id = '"+first+"'"), p.row("SELECT contact FROM outbound_message WHERE id = '"+third+"'"); a != b {
		t.Fatalf("a name alone went to %s, not the account Signal answered for it (%s)", b, a)
	}

	// An answer whose name does not name the person asked for is nobody.
	q := newOutboundPad(t)
	q.signal.known = "Imogenia Other"
	id := q.propose(OutboundCommand{ToName: "Imogen", Body: "Hello."})
	if got := q.row("SELECT status || ':' || problem FROM outbound_contact"); !strings.HasPrefix(got, "unresolved:Signal's answer for Imogen is not a contact of that name") {
		t.Fatalf("an answer that does not name them: %q", got)
	}
	if info := q.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft; info.Asked != "Imogen" || info.Addressee != "unresolved" {
		t.Fatalf("status: %+v", info)
	}
	// Nor is a stranger whose own profile says the name.
	r := newOutboundPad(t)
	r.signal.stranger = true
	r.propose(OutboundCommand{ToName: "Imogen", Body: "Hello."})
	if got := r.row("SELECT status FROM outbound_contact"); got != "unresolved" {
		t.Fatalf("a profile name: %q", got)
	}

	// A number that is somebody else's by the next proposal goes to them;
	// the message already waiting stays with whom it was for.
	s := newOutboundPad(t)
	id = s.propose(OutboundCommand{ToName: "Imogen", ToNumber: "+61400000002", Body: "One."})
	c := s.contact()
	s.signal.people = func(map[string]any) outboundFound {
		return outboundFound{ACI: other, InContacts: true, Name: "Imogen Other", Identity: "BXlkZW50aXR5", Safety: imogenSafety}
	}
	later := s.propose(OutboundCommand{ToName: "Imogen", ToNumber: "+61400000002", Body: "Two."})
	account := s.account
	if account(id) != imogenAccount || account(later) != other || s.row("SELECT contact FROM outbound_message WHERE id = '"+id+"'") != c {
		t.Fatalf("the first went to %q, the later to %q", account(id), account(later))
	}
}

// account is the Signal account a draft is bound to.
func (p *outboundPad) account(id string) string {
	p.s.outbound.mu.Lock()
	defer p.s.outbound.mu.Unlock()
	return p.s.outbound.state.Contacts[p.s.outbound.state.Drafts[id].Contact].Address
}

// Mythos, 2026-12-24, B1: a number a proposal gave beside an account is not
// that account's number. The next proposal by the number alone is asked of
// Signal, and never bound to the account the first one named.
func TestANumberGivenBesideAnAccountNeverNamesThatAccount(t *testing.T) {
	const number = "+61400000009"
	other := strings.Replace(imogenAccount, "2", "3", 1)
	p := newOutboundPad(t)
	p.signal.people = func(asked map[string]any) outboundFound {
		// Account 3 is a stranger, so its card keeps the request's name.
		if asked["aci"] == other {
			return outboundFound{ACI: other, Identity: "BXlkZW50aXR5", Safety: imogenSafety}
		}
		return outboundFound{ACI: imogenAccount, InContacts: true, Name: "Imogen Example", NumberEnd: "009", Identity: "BXlkZW50aXR5", Safety: imogenSafety}
	}
	planted := p.propose(OutboundCommand{ToName: "Imogen", ToAddress: other, ToNumber: number, Body: "One."})
	second := p.propose(OutboundCommand{ToName: "Imogen", ToNumber: number, Body: "Two."})
	if got := p.signal.last("lookup"); got["number"] != number || len(got) != 1 {
		t.Fatalf("the number was not asked of Signal: %+v", got)
	}
	account := p.account
	if account(planted) != other || account(second) != imogenAccount {
		t.Fatalf("the planted draft is for %q, the one by number for %q", account(planted), account(second))
	}
	// Again, once the number is Signal's own match: still asked, and the
	// same person.
	third := p.propose(OutboundCommand{ToName: "Imogen", ToNumber: number, Body: "Three."})
	if got := p.signal.last("lookup"); got["number"] != number || account(third) != imogenAccount {
		t.Fatalf("by the number again: asked %+v, for %q", got, account(third))
	}
	if a, b := p.row("SELECT contact FROM outbound_message WHERE id = '"+second+"'"), p.row("SELECT contact FROM outbound_message WHERE id = '"+third+"'"); a != b {
		t.Fatalf("one account is two people: %s and %s", a, b)
	}
}

// A number or an account that is somebody else's by the sender's own record:
// the service withdraws the message itself, so no tool has to, and the owner
// is never asked to approve it.
func TestAMessageForTheWrongPersonIsWithdrawnByTheService(t *testing.T) {
	p := newOutboundPad(t)
	wrong := func(ask OutboundCommand) {
		t.Helper()
		ask.Body = "Hello."
		id := p.propose(ask)
		d := p.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft
		if d.Status != "withdrawn" || !strings.Contains(d.Problem, "Signal's answer for Mary is Imogen") {
			t.Fatalf("%+v: %+v", ask, d)
		}
		if got := p.row("SELECT count(*) FROM outbound_message WHERE id = '" + id + "'"); got != "0" {
			t.Fatal("the owner still has a card for it")
		}
	}
	p.signal.known = "Imogen Example"
	wrong(OutboundCommand{ToName: "Mary", ToNumber: "+61400000002"})
	// One the owner may still approve, to the same account, is untouched.
	right := p.propose(OutboundCommand{ToName: "Imogen", ToAddress: imogenAccount, Body: "Hi."})
	wrong(OutboundCommand{ToName: "Mary", ToAddress: imogenAccount})
	if got := p.status(right); got != "draft" {
		t.Fatalf("the right person's message is %s", got)
	}
}

// Mythos, M1: a revision is its reviser's. The card names who wrote the
// words on it, and a note from another agent does not stay beside them.
func TestARevisionNamesWhoRevisedIt(t *testing.T) {
	p := newOutboundPad(t)
	id := p.propose(OutboundCommand{Body: "Hello.", Note: "From the briefing.", From: "Claude in jevons"})
	revise := func(c OutboundCommand) {
		t.Helper()
		c.Op, c.ID = "revise", id
		if reply := p.s.outbound.command(c); reply.Problem != "" {
			t.Fatal(reply.Problem)
		}
		p.settle()
	}
	row := func() string { return p.row("SELECT body || '|' || proposer || '|' || note FROM outbound_message") }
	revise(OutboundCommand{Body: "Hello again.", From: "Claude in jevons"})
	if got := row(); got != "Hello again.|Claude in jevons|From the briefing." {
		t.Fatalf("its own revision: %q", got)
	}
	revise(OutboundCommand{Body: "Other words.", From: "Codex in tapper"})
	if got := row(); got != "Other words.|Codex in tapper|" {
		t.Fatalf("another agent's revision: %q", got)
	}
	for _, bad := range []OutboundCommand{{Body: "x", From: strings.Repeat("a", 65)}, {Body: "x", Note: "fine\u202e"}} {
		bad.Op, bad.ID = "revise", id
		if reply := p.s.outbound.command(bad); reply.Problem == "" {
			t.Fatalf("taken: %+v", bad)
		}
	}
}

func TestTheSameProposalAgainIsTheOneThatWaits(t *testing.T) {
	p := newOutboundPad(t)
	ask := OutboundCommand{ToName: "Imogen", ToAddress: imogenAccount, Body: "Hello.", Note: "n", From: "Claude in jevons"}
	id := p.propose(ask)
	lookups := p.signal.count("lookup")
	if again := p.propose(ask); again != id || p.signal.count("lookup") != lookups {
		t.Fatalf("the same proposal again: %s (first %s), %d more lookups", again, id, p.signal.count("lookup")-lookups)
	}
	ask.Body = "Hello again."
	if other := p.propose(ask); other == id {
		t.Fatal("other words were taken as the same proposal")
	}
	// Once the owner has asked for changes it is not the one that waits.
	p.answer(id, 1, "changes", "Say it differently.", "", "")
	ask.Body = "Hello."
	if again := p.propose(ask); again == id {
		t.Fatal("a draft the owner answered was handed back")
	}

	if reply := p.s.outbound.command(OutboundCommand{Op: "propose", ToName: "Imogen", Body: "x", From: strings.Repeat("a", 65)}); !strings.Contains(reply.Problem, "who asks (from)") {
		t.Fatalf("a long from: %q", reply.Problem)
	}
}

func TestAnHoursProposalsAreBounded(t *testing.T) {
	p := newOutboundPad(t)
	for i := range outboundProposeHourly {
		id := p.propose(OutboundCommand{Body: "Message " + string(rune('a'+i))})
		// Each settled, so the waiting bound is not what stops them.
		p.s.outbound.command(OutboundCommand{Op: "withdraw", ID: id})
	}
	lookups := p.signal.count("lookup")
	reply := p.s.outbound.command(OutboundCommand{Op: "propose", ToName: "Imogen", ToAddress: imogenAccount, Body: "One too many."})
	if !strings.Contains(reply.Problem, "in the last hour") || p.signal.count("lookup") != lookups {
		t.Fatalf("past the hour's bound: %+v, %d lookups", reply, p.signal.count("lookup")-lookups)
	}
	p.now = p.now.Add(time.Hour)
	p.open()
	p.propose(OutboundCommand{Body: "An hour later."})
}

// The hour's bound alone would let one loop spend the sender's forty
// lookups a day; the day's leaves some.
func TestADaysProposalsAreBounded(t *testing.T) {
	p := newOutboundPad(t)
	made := 0
	var problem string
	for hour := range 24 {
		for i := range outboundProposeHourly {
			reply := p.s.outbound.command(OutboundCommand{Op: "propose", ToName: "Imogen", ToAddress: imogenAccount, Body: "Message " + strconv.Itoa(hour*100+i)})
			if problem = reply.Problem; problem != "" {
				break
			}
			made++
			p.s.outbound.command(OutboundCommand{Op: "withdraw", ID: reply.Draft.ID})
		}
		if problem != "" {
			break
		}
		p.s.outbound.work.Wait()
		p.now = p.now.Add(time.Hour)
	}
	if made != outboundProposeDaily || !strings.Contains(problem, "in the last day") || p.signal.count("lookup") > outboundProposeDaily {
		t.Fatalf("%d made, %d lookups, then %q", made, p.signal.count("lookup"), problem)
	}
	p.now = p.now.Add(24 * time.Hour)
	if reply := p.s.outbound.command(OutboundCommand{Op: "propose", ToName: "Imogen", ToAddress: imogenAccount, Body: "A day later."}); reply.Problem != "" {
		t.Fatal(reply.Problem)
	}
}

func TestOutboundNamesWholeWords(t *testing.T) {
	for _, c := range []struct {
		held, asked string
		want        bool
	}{
		{"Imogen Smith", "imogen", true},
		{"Imogen Smith", "Imogen Smith", true},
		{"Imogenia", "Imogen", false},
		{"Sam (work)", "sam", true},
		{"Samantha", "Sam", false},
		{"Smith, Imogen", "Imogen Smith", false},
	} {
		if got := outboundNames(c.held, c.asked); got != c.want {
			t.Errorf("%q names %q: %v", c.held, c.asked, got)
		}
	}
}
