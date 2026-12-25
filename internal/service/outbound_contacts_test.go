// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"
	"time"
)

func outboundLabel(lines []StepUpLine, label string) string {
	for _, l := range lines {
		if l.Label == label {
			return l.Text
		}
	}
	return ""
}

// The owner, 2026-12-25: "Why do we need to approve every individual person?
// A regular Signal client doesn't need to do that." One of their own contacts
// is messaged on the message's fingerprint: no card asks who they are, and
// the message's own says it.
func TestAContactIsMessagedWithNothingToVerifyFirst(t *testing.T) {
	p := newOutboundPad(t)
	p.signal.open = true
	id := p.propose(OutboundCommand{Body: "Hello."})
	if got := p.row("SELECT id FROM topic WHERE id LIKE 'context:outbound/%'"); got != "context:outbound/"+id {
		t.Fatalf("the cards: %q", got)
	}
	if got := p.row("SELECT status || ':' || key_changed || ':' || alike || ':' || subject FROM outbound_contact"); got != "known:0:0:" {
		t.Fatalf("the person: %q", got)
	}
	lines := outboundLines(t, p.row("SELECT detail FROM outbound_message"))
	if outboundLabel(lines, "To") != "Imogen Example" || outboundLabel(lines, "Number") != "Ends in 002, from your Signal contacts" {
		t.Fatalf("the prompt: %+v", lines)
	}
	p.send(id)
	if p.status(id) != "sent" || p.signal.count("trust") != 0 {
		t.Fatalf("%s, %d trusts", p.status(id), p.signal.count("trust"))
	}
}

// Everyone else still has their own card first, whatever the sender claims.
func TestOnlyAContactSkipsVerifying(t *testing.T) {
	yes, nobody := true, ""
	for name, found := range map[string]outboundFound{
		"not a contact":        {Name: "Imogen Example", NumberEnd: "002"},
		"no number":            {InContacts: true, Name: "Imogen Example"},
		"a name no prompt has": {InContacts: true, Name: "Zoë", NumberEnd: "002"},
		"reads as the owner":   {InContacts: true, Name: "Notes to Self", NumberEnd: "002"},
	} {
		p := newOutboundPad(t)
		found.ACI, found.Identity, found.Safety, found.Open, found.MovedFrom = imogenAccount, p.signal.identity, imogenSafety, &yes, &nobody
		p.signal.people = func(map[string]any) outboundFound { return found }
		id := p.propose(OutboundCommand{Body: "Hello."})
		if got := p.row("SELECT status FROM outbound_contact"); got == "known" || got == "verified" {
			t.Errorf("%s: %q", name, got)
		}
		if got := p.row("SELECT subject FROM outbound_message WHERE id = '" + id + "'"); got != "" {
			t.Errorf("%s: the message can be signed for: %q", name, got)
		}
	}
}

// A contact's changed safety number is on the message's card and prompt. One
// that changes under a waiting card sends nothing, and the card then says so.
func TestAContactsChangedSafetyNumberIsOnTheMessage(t *testing.T) {
	p := newOutboundPad(t)
	p.signal.open = true
	id := p.propose(OutboundCommand{Body: "Hello."})
	if got := outboundLabel(outboundLines(t, p.row("SELECT detail FROM outbound_message")), "Safety number CHANGED"); got != "" {
		t.Fatalf("said to have changed: %q", got)
	}
	p.signal.answer = map[string]string{"message": `{"refused":"identity_changed"}`}
	p.signal.identity, p.signal.changed = "TmV3S2V5", true
	p.send(id)
	p.signal.answer = nil
	if got := p.row("SELECT status || ':' || problem FROM outbound_message"); !strings.HasPrefix(got, "failed:Nothing was sent: Imogen Example's Signal safety number has just changed.") {
		t.Fatalf("the message: %q", got)
	}
	if got := p.row("SELECT status || ':' || key_changed FROM outbound_contact"); got != "known:1" {
		t.Fatalf("the person: %q", got)
	}
	if got := p.row("SELECT count(*) FROM topic WHERE id LIKE 'context:outbound/contact-%'"); got != "0" {
		t.Fatalf("%s cards for the person", got)
	}
	if got := outboundLabel(outboundLines(t, p.row("SELECT detail FROM outbound_message")), "Safety number CHANGED"); !strings.Contains(got, outboundGroups(imogenSafety)) {
		t.Fatalf("the prompt: %q", got)
	}
	p.send(id)
	if p.status(id) != "sent" {
		t.Fatalf("approved with the change on the prompt: %s", p.status(id))
	}
}

// The security review's first finding: another account under a contact's name
// and number has no earlier key to differ from, so the sender compares the
// account, and the card, the signed lines and the system prompt all say it.
func TestAnotherAccountUnderAContactsNameIsOnTheMessage(t *testing.T) {
	p := newOutboundPad(t)
	p.signal.open, p.signal.moved = true, "Imogen Example"
	id := p.propose(OutboundCommand{Body: "Hello."})
	if got := outboundLabel(outboundLines(t, p.row("SELECT detail FROM outbound_message")), "DIFFERENT ACCOUNT"); !strings.HasPrefix(got, "You approved Imogen Example before, on another Signal account") {
		t.Fatalf("the prompt: %q", got)
	}
	if got := p.row("SELECT prompt FROM outbound_message"); !strings.HasPrefix(got, "CHECK ACCOUNT. Send Imogen Example ") {
		t.Fatalf("the summary: %q", got)
	}
	if got := p.row("SELECT moved_from FROM outbound_contact"); got != "Imogen Example" {
		t.Fatalf("the card: %q", got)
	}
	p.send(id)
	if p.status(id) != "sent" {
		t.Fatal(p.status(id))
	}
	// A sender that knows contacts but not this is one from before: nobody is
	// messaged without verifying on what it leaves out.
	yes := true
	if outboundOpen(&outboundFound{Open: &yes, InContacts: true, Name: "Imogen Example", NumberEnd: "002"}) {
		t.Fatal("open on the word of a sender that does not compare accounts")
	}
}

// Verifying ends that warning, so the prompt to verify says it as well.
func TestAnotherAccountIsOnThePromptToVerifyIt(t *testing.T) {
	p := newOutboundPad(t)
	// A contact with no number to show is verified first.
	p.signal.open, p.signal.moved, p.signal.number = true, "Imogen Example", ""
	p.propose(OutboundCommand{Body: "Hello."})
	if got := p.row("SELECT status || ':' || moved_from || ':' || prompt FROM outbound_contact"); !strings.HasPrefix(got, "unverified:Imogen Example:CHECK ACCOUNT. Trust Imogen Example ") {
		t.Fatalf("the person: %q", got)
	}
	if got := outboundLabel(outboundLines(t, p.row("SELECT detail FROM outbound_contact")), "DIFFERENT ACCOUNT"); !strings.HasPrefix(got, "You approved Imogen Example before, on another Signal account") {
		t.Fatalf("the prompt: %q", got)
	}
	c := p.contact()
	text := p.challenge(stepUpVerifyContact, "outbound_contact", "id = '"+c+"'")
	p.answer(c, 0, "verify", "", text, p.finger.sign(text))
	if got := p.row("SELECT status FROM outbound_contact"); got != "verified" {
		t.Fatalf("approved with it there: %q", got)
	}
}

func TestANameThatReadsLikeAnothersIsOnTheMessage(t *testing.T) {
	p := newOutboundPad(t)
	p.signal.open, p.signal.alike = true, true
	p.propose(OutboundCommand{Body: "Hello."})
	if outboundLabel(outboundLines(t, p.row("SELECT detail FROM outbound_message")), "Check who this is") == "" || p.row("SELECT alike FROM outbound_contact") != "1" {
		t.Fatal("nothing says so")
	}
}

// The request that was waiting when this was made: a contact on a "Verify?"
// card, by a sender too old to know they need none. Once a newer sender is
// there, the service asks again when it starts, and only the message's own
// card is left.
func TestAContactWaitingToBeVerifiedMovesToTheMessagesCard(t *testing.T) {
	p := newOutboundPad(t)
	id := p.propose(OutboundCommand{Body: "Hello."})
	card := "SELECT count(*) FROM topic WHERE id LIKE 'context:outbound/contact-%'"
	if p.row(card) != "1" || p.row("SELECT status FROM outbound_contact") != "unverified" {
		t.Fatal("the old sender's contact has no card")
	}
	// The old one still: asked again at a start, and nothing moves.
	p.open()
	p.s.outbound.resume()
	p.settle()
	if p.row(card) != "1" {
		t.Fatal("moved without a sender that says so")
	}
	// A newer one, and hours later with no restart it is asked too.
	p.signal.open = true
	asked := p.signal.count("lookup")
	p.s.outbound.sweep()
	p.settle()
	if p.signal.count("lookup") != asked {
		t.Fatal("asked again at once")
	}
	p.now = p.now.Add(outboundOpenEvery + time.Minute)
	p.s.outbound.sweep()
	p.settle()
	if p.row(card) != "0" || p.row("SELECT status FROM outbound_contact") != "known" {
		t.Fatalf("%s cards, %s", p.row(card), p.row("SELECT status FROM outbound_contact"))
	}
	p.send(id)
	if p.status(id) != "sent" {
		t.Fatal(p.status(id))
	}
}

// Words the sender composes otherwise than they were signed (a contact
// renamed, a newer sender) are refused once: it is asked again, and the next
// approval is of what it says now.
func TestAMismatchAsksTheSenderAgain(t *testing.T) {
	p := newOutboundPad(t)
	p.signal.open = true
	id := p.propose(OutboundCommand{Body: "Hello."})
	p.signal.answer = map[string]string{"message": `{"refused":"mismatch"}`}
	p.signal.known = "Imogen Q Example"
	p.send(id)
	p.signal.answer = nil
	if got := p.row("SELECT status || ':' || to_name FROM outbound_message"); got != "failed:Imogen Q Example" {
		t.Fatalf("%q", got)
	}
}

// The owner, 2026-12-25: "Can we grab their icons?" The picture reaches the
// pad small and made again on the Mac, and only a device that approves.
func TestAContactsPictureIsOnTheCard(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 640, 400))
	for i := range img.Pix {
		img.Pix[i] = 200
	}
	img.Set(5, 5, color.Black)
	var raw bytes.Buffer
	if err := png.Encode(&raw, img); err != nil {
		t.Fatal(err)
	}
	sent := base64.StdEncoding.EncodeToString(raw.Bytes())
	p := newOutboundPad(t)
	p.signal.open, p.signal.avatar = true, &sent
	p.propose(OutboundCommand{Body: "Hello."})
	shown := p.row("SELECT avatar FROM outbound_contact")
	data, _ := base64.StdEncoding.DecodeString(shown)
	config, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width != outboundAvatarSize || config.Height != outboundAvatarSize || len(data) > 32<<10 {
		t.Fatalf("%v %+v, %d bytes", err, config, len(data))
	}
	// An answer that does not say leaves it; one that says there is none
	// takes it away.
	p.signal.avatar = nil
	p.propose(OutboundCommand{Body: "Again."})
	if p.row("SELECT avatar FROM outbound_contact") != shown {
		t.Fatal("the picture went")
	}
	none := ""
	p.signal.avatar = &none
	p.propose(OutboundCommand{Body: "Once more."})
	if p.row("SELECT avatar FROM outbound_contact") != "" {
		t.Fatal("the picture stayed")
	}
	for _, bad := range []string{"", "%%%", base64.StdEncoding.EncodeToString([]byte("not a picture")), strings.Repeat("A", 2*outboundAvatarBytes)} {
		if outboundAvatar(bad) != nil {
			t.Fatalf("%.20q is a picture", bad)
		}
	}
}
