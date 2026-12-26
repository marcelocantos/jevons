// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	leeAccount   = "0b0e5c7a-3d0f-4a53-9c1e-0a4f5a6b7c8d"
	leahAccount  = "1c1f6d8b-4e10-4b64-8d2f-1b506b7c8d9e"
	leahsNewName = "Leah Newname"
)

// nicknamePad is a pad whose owner has two contacts called Lee, and the
// owner's facts.
func nicknamePad(t *testing.T) *outboundPad {
	t.Helper()
	p := newOutboundPad(t)
	db, err := openOwnerDB(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	p.s.ownerDB = db
	p.s.remembered = &rememberedFacts{db: db, mu: &sync.Mutex{}, version: 1}
	names := &nicknames{facts: p.s.remembered, now: func() time.Time { return p.now }}
	p.s.nicknames, p.s.outbound.names = names, names
	yes, nobody := true, ""
	person := func(aci, name, end string) outboundFound {
		return outboundFound{ACI: aci, InContacts: true, Name: name, NumberEnd: end, Identity: p.signal.identity, Safety: imogenSafety, Open: &yes, MovedFrom: &nobody}
	}
	p.signal.people = func(r map[string]any) outboundFound {
		all := []outboundFound{person(leeAccount, "Lee Example", "003"), person(leahAccount, "Lee Another", "004")}
		var found []outboundFound
		for _, f := range all {
			name, _ := r["name"].(string)
			if r["aci"] == f.ACI || name != "" && outboundNames(f.Name, name) {
				found = append(found, f)
			}
		}
		if len(found) != 1 {
			return outboundFound{}
		}
		return found[0]
	}
	return p
}

func (p *outboundPad) to(id string) string {
	return p.row("SELECT to_name || ':' || called FROM outbound_message WHERE id = '" + id + "'")
}

// learned is a message the owner approved, whose prompt said what it teaches.
func (p *outboundPad) learned(alias, name, account string) {
	p.t.Helper()
	n, err := p.s.nicknames.known(alias)
	if err == nil {
		err = p.s.nicknames.learn(alias, name, account, false, n.teaches(alias, name, account, false))
	}
	if err != nil {
		p.t.Fatal(err)
	}
}

// teaches is what the message's signed lines say about a name, and whether
// the system's own prompt opens with a warning of it.
func (p *outboundPad) teaches(id string) string {
	p.t.Helper()
	line := outboundLabel(outboundLines(p.t, p.row("SELECT detail FROM outbound_message WHERE id = '"+id+"'")), "What you call them")
	if card := p.row("SELECT teaches FROM outbound_message WHERE id = '" + id + "'"); card != line {
		p.t.Fatalf("the card says %q, the prompt %q", card, line)
	}
	warned := strings.HasPrefix(p.row("SELECT prompt FROM outbound_message WHERE id = '"+id+"'"), "CHECK NAME. ")
	if warned != (p.row("SELECT moves FROM outbound_message WHERE id = '"+id+"'") == "1") {
		p.t.Fatal("the card and the summary disagree")
	}
	if warned {
		return "CHECK " + line
	}
	return line
}

// nicknameNotices is the notices of names that changed, as every device has them.
func (p *outboundPad) nicknameNotices() string {
	var out []string
	p.s.topics.mu.Lock()
	defer p.s.topics.mu.Unlock()
	for id, c := range p.s.topics.state.Context {
		if strings.HasPrefix(id, "notice:signal/nickname-") {
			out = append(out, c.Severity+" "+strings.TrimPrefix(id, "notice:signal/nickname-")+": "+strings.ReplaceAll(c.Summary, "\n\n", " "))
		}
	}
	slices.Sort(out)
	return strings.Join(out, "|")
}

func (p *outboundPad) meant(alias string) string {
	who, several := p.s.nicknames.who(alias)
	if who == nil {
		return "?" + strings.Join(nicknameNames(several), ",")
	}
	return who.Name
}

func (p *outboundPad) say(c OutboundCommand) {
	p.t.Helper()
	if reply := p.s.outbound.command(c); reply.Problem != "" {
		p.t.Fatal(reply.Problem)
	}
}

// The owner: "I never say [the full name]. I just say [a short one] (with a K, but I
// guess it'll have to recognise both)."
func TestANicknameIsWhoTheOwnerSaidAndTheCardSaysTheirOwnName(t *testing.T) {
	p := nicknamePad(t)
	p.say(OutboundCommand{Op: "nickname", Spoken: "Kit", ToName: "Lee Example"})
	id := p.propose(OutboundCommand{ToName: "kit", Body: "Hello."})
	if got := p.to(id); got != "Lee Example:kit" {
		t.Fatalf("the card: %q", got)
	}
	lines := outboundLines(t, p.row("SELECT detail FROM outbound_message"))
	if outboundLabel(lines, "To") != "Lee Example" || !strings.HasPrefix(outboundLabel(lines, "Number"), "Ends in 003") {
		t.Fatalf("the prompt: %+v", lines)
	}
	p.send(id)
	if all, _ := p.s.nicknames.all(); len(all) != 1 || all[0].People[0].Account != leeAccount || all[0].People[0].Uses != 1 || !all[0].People[0].Entered {
		t.Fatalf("%+v", all)
	}
	// A program enters a name and only the owner approves: approving it for
	// someone else moves it, and the prompt says so first.
	id = p.propose(OutboundCommand{ToName: "Lee Another", Spoken: "Kit", Body: "Hello."})
	if got := p.teaches(id); got != `CHECK "Kit" has meant Lee Example. Approving makes it Lee Another` {
		t.Fatalf("the prompt: %q", got)
	}
	p.send(id)
	if got := p.meant("KIT"); got != "Lee Another" {
		t.Fatalf("not moved: %q", got)
	}
	p.say(OutboundCommand{Op: "nickname", Spoken: "Kit", ToName: "Lee Example"})
	if got := p.meant("Kit"); got != "Lee Example" {
		t.Fatalf("not entered: %q", got)
	}
	p.say(OutboundCommand{Op: "nickname", Spoken: "Kit", ToName: "Lee Another"})
	if got := p.meant("Kit"); got != "Lee Another" {
		t.Fatalf("not moved: %q", got)
	}
	p.say(OutboundCommand{Op: "nickname-remove", Spoken: "Kit"})
	if got := p.meant("Kit"); got != "?" {
		t.Fatalf("not forgotten: %q", got)
	}
}

// The owner: "Whenever I say [a first name], I almost always mean [one person]
// ... Could we have a kind of self-learning system."
func TestAFirstNameIsLearnedFromWhatTheOwnerApproved(t *testing.T) {
	p := nicknamePad(t)
	p.signal.answer = map[string]string{"lookup": `{"refused":"ambiguous"}`}
	id := p.propose(OutboundCommand{ToName: "Lee", Body: "Hello."})
	if got := p.row("SELECT status FROM outbound_contact"); got != "unresolved" {
		t.Fatalf("two people of the name: %q", got)
	}
	p.say(OutboundCommand{Op: "withdraw", ID: id})
	p.signal.answer = nil
	// The owner says which, and declines the message: nothing is learned.
	id = p.propose(OutboundCommand{ToName: "Lee Example", Spoken: "Lee", Body: "Hello."})
	p.answer(id, 1, "dont", "", "", "")
	if got := p.meant("Lee"); got != "?" {
		t.Fatalf("learned from a declined message: %q", got)
	}
	id = p.propose(OutboundCommand{ToName: "Lee Example", Spoken: "Lee", Body: "Hello again."})
	p.send(id)
	id = p.propose(OutboundCommand{ToName: "Lee", Body: "Hello."})
	if got := p.to(id); got != "Lee Example:Lee" {
		t.Fatalf("learned: %q", got)
	}
	p.send(id)
	// "Not that Lee, Lee Another", approved, moves it.
	p.send(p.propose(OutboundCommand{ToName: "Lee Another", Spoken: "Lee", Body: "Hello."}))
	if got := p.meant("lee"); got != "Lee Another" {
		t.Fatalf("not moved: %q", got)
	}
}

func TestANameThatCouldBeSeveralProposesNothingAndSaysWho(t *testing.T) {
	p := nicknamePad(t)
	learn := func(name, account string, times int) {
		for range times {
			p.learned("Lee", name, account)
		}
	}
	learn("Lee Example", leeAccount, 1)
	learn("Lee Another", leahAccount, 2)
	before := p.signal.count("lookup")
	reply := p.s.outbound.command(OutboundCommand{Op: "propose", ToName: "Lee", Body: "Hello."})
	if reply.Draft != nil || !strings.Contains(reply.Problem, "Lee Another, or Lee Example (most messaged first)") || p.signal.count("lookup") != before {
		t.Fatalf("%+v", reply)
	}
	learn("Lee Another", leahAccount, 1)
	if got := p.meant("Lee"); got != "Lee Another" {
		t.Fatalf("three to one is not plain: %q", got)
	}
}

// A name holds the person's account, so their new name in the contacts does
// not lose them; an account that is gone is looked for by name, and the prompt
// says that this one is another before the name is theirs.
func TestANicknameOutlivesAChangedNameAndAChangedAccount(t *testing.T) {
	p := nicknamePad(t)
	p.learned("Kit", "Lee Example", leeAccount)
	old := p.signal.people
	p.signal.people = func(r map[string]any) outboundFound {
		f := old(r)
		f.Name = leahsNewName
		return f
	}
	if got := p.to(p.propose(OutboundCommand{ToName: "Kit", Body: "Hello."})); got != leahsNewName+":Kit" {
		t.Fatalf("a new name: %q", got)
	}
	p = nicknamePad(t)
	gone := "2d207e9c-5f21-4c75-9e30-2c617c8d9eaf"
	p.learned("Kit", "Lee Example", gone)
	old = p.signal.people
	p.signal.people = func(r map[string]any) outboundFound {
		if r["aci"] == gone {
			f := old(map[string]any{"aci": leeAccount})
			f.ACI, f.InContacts, f.Name, f.NumberEnd = gone, false, "", ""
			return f
		}
		return old(r)
	}
	id := p.propose(OutboundCommand{ToName: "Kit", Body: "Hello."})
	if got := p.to(id); got != "Lee Example:Kit" || p.row("SELECT status FROM outbound_contact") != "known" {
		t.Fatalf("a new account: %q", got)
	}
	if got := p.teaches(id); got != `CHECK "Kit" has meant another Signal account of Lee Example. Approving makes it this one` {
		t.Fatalf("the prompt: %q", got)
	}
	account := func() string { n, _ := p.s.nicknames.known("Kit"); return n.People[0].Account }
	if account() != gone {
		t.Fatal("the account moved before the owner approved it")
	}
	p.send(id)
	if n, _ := p.s.nicknames.known("Kit"); account() != leeAccount || len(n.People) != 1 {
		t.Fatalf("%+v", n)
	}
	// Known now: the next one says nothing of it.
	if got := p.teaches(p.propose(OutboundCommand{ToName: "Kit", Body: "Again."})); got != "" {
		t.Fatalf("said again: %q", got)
	}
}

// The sender's own line about the account says it already, on the same prompt.
func TestAMovedAccountIsSaidOnce(t *testing.T) {
	p := nicknamePad(t)
	p.learned("Lee Example", "Lee Example", "2d207e9c-5f21-4c75-9e30-2c617c8d9eaf")
	was, old := "Lee Example", p.signal.people
	p.signal.people = func(r map[string]any) outboundFound {
		if r["aci"] != nil && r["aci"] != leeAccount {
			f := old(map[string]any{"aci": leeAccount})
			f.ACI, f.InContacts, f.Name, f.NumberEnd = r["aci"].(string), false, "", ""
			return f
		}
		f := old(r)
		f.MovedFrom = &was
		return f
	}
	id := p.propose(OutboundCommand{ToName: "Lee Example", Body: "Hello."})
	lines := outboundLines(t, p.row("SELECT detail FROM outbound_message"))
	if outboundLabel(lines, "DIFFERENT ACCOUNT") == "" || outboundLabel(lines, "What you call them") != "" {
		t.Fatalf("%+v", lines)
	}
	p.send(id)
	if _, said := p.signal.last("message")["called"]; said {
		t.Fatal("the sender was handed a line that is not on the prompt")
	}
	if n, _ := p.s.nicknames.known("Lee Example"); n.People[0].Account != leeAccount {
		t.Fatalf("%+v", n)
	}
}

// The security review's second finding: a program enters a name, or says the
// owner meant someone by it. The owner is told of the first, and the prompt
// of a message says what approving it changes against what they approved.
func TestANameAProgramMovesIsSaidBeforeItIsApproved(t *testing.T) {
	p := nicknamePad(t)
	id := p.propose(OutboundCommand{ToName: "Lee Example", Spoken: "Kit", Body: "Hello."})
	if got := p.teaches(id); got != `"Kit" is a new name to Jevons: no message you approved has used it. Approving makes it Lee Example` {
		t.Fatalf("a first use: %q", got)
	}
	p.send(id)
	if got := p.signal.last("message")["called"]; !equalJSON(got, map[string]string{"name": "Kit", "was": ""}) {
		t.Fatalf("the sender was handed %v", got)
	}
	if got := p.teaches(p.propose(OutboundCommand{ToName: "Kit", Body: "Hello again."})); got != "" {
		t.Fatalf("a name used as before: %q", got)
	}
	// Entered for someone else: who is proposed changes, the owner is told,
	// and the prompt says whom it has meant.
	p.say(OutboundCommand{Op: "nickname", Spoken: "Kit", ToName: "Lee Another", From: "helper"})
	if got := p.nicknameNotices(); got != `warning kit: "Kit" now means Lee Another in your Signal messages. It meant Lee Example before. helper (its own word, not checked) changed it. Nothing was sent. If you didn't ask for this, tell any agent who "Kit" is.` {
		t.Fatalf("the notice: %q", got)
	}
	const moves = `CHECK "Kit" has meant Lee Example. Approving makes it Lee Another`
	for _, c := range []OutboundCommand{{ToName: "Kit", Body: "One."}, {ToName: "Lee Another", Spoken: "Kit", Body: "Two."}} {
		id = p.propose(c)
		if got := p.to(id) + " " + p.teaches(id); got != "Lee Another:Kit "+moves {
			t.Fatalf("%+v: %q", c, got)
		}
	}
	// A message that waited says it from the moment the name was entered.
	p.say(OutboundCommand{Op: "nickname", Spoken: "Kit", ToName: "Lee Example"})
	p.settle()
	if got := p.teaches(id); got != moves {
		t.Fatalf("entered back: %q", got)
	}
	// Not approved, nothing moved.
	if got := p.meant("Kit"); got != "Lee Example" {
		t.Fatalf("%q", got)
	}
	p.send(id)
	if n, _ := p.s.nicknames.known("Kit"); p.meant("Kit") != "Lee Another" || n.entered() != nil {
		t.Fatalf("approved, and not moved: %+v", n)
	}
	// Asked for by a number, the short name in the request moves nothing.
	id = p.propose(OutboundCommand{ToName: "Lee", ToAddress: leeAccount, Body: "Hello."})
	p.send(id)
	p.send(p.propose(OutboundCommand{ToName: "Lee", ToAddress: leahAccount, Body: "Hello."}))
	if got := p.meant("Lee"); got == "Lee Another" {
		t.Fatal("moved with nothing said")
	}
	// The next review's blocker: removed first, the name is no newer for it.
	// Whatever is done with it, and however it is written, the prompt says
	// whom the owner approved it for, and so does the notice that stands.
	remove := func(name string) OutboundCommand { return OutboundCommand{Op: "nickname-remove", Spoken: name} }
	enter := func(name, person string) OutboundCommand {
		return OutboundCommand{Op: "nickname", Spoken: name, ToName: person}
	}
	kit, another := OutboundCommand{ToName: "Kit", Body: "Hello."}, OutboundCommand{ToName: "Lee Another", Spoken: "Kit", Body: "Hello."}
	for way, does := range map[string]struct {
		changes []OutboundCommand
		propose OutboundCommand
		notice  string
	}{
		"removed and entered":          {[]OutboundCommand{remove("Kit"), enter("Kit", "Lee Another")}, kit, "now means Lee Another in your Signal messages. It meant Lee Example before."},
		"in another case":              {[]OutboundCommand{remove("KIT"), enter("kIT", "Lee Another")}, kit, "now means Lee Another in your Signal messages. It meant Lee Example before."},
		"twice":                        {[]OutboundCommand{remove("Kit"), enter("Kit", "Lee Third"), remove("Kit"), enter("Kit", "Lee Another")}, kit, "now means Lee Another in your Signal messages. It meant Lee Example and Lee Third before."},
		"removed, and said to be them": {[]OutboundCommand{remove("Kit")}, another, "no longer means anyone to Jevons. It meant Lee Example before."},
	} {
		p := nicknamePad(t)
		for range 2 {
			p.send(p.propose(OutboundCommand{ToName: "Lee Example", Spoken: "Kit", Body: "Hello."}))
		}
		for _, c := range does.changes {
			p.say(c)
		}
		if got := p.nicknameNotices(); !strings.HasPrefix(got, `warning kit: "Kit" `+does.notice+" ") {
			t.Fatalf("%s: the notice: %q", way, got)
		}
		id := p.propose(does.propose)
		if got := p.to(id) + " " + p.teaches(id); got != "Lee Another:Kit "+moves {
			t.Fatalf("%s: %q", way, got)
		}
		p.send(id)
		if got := p.meant("Kit"); got != "Lee Another" {
			t.Fatalf("%s: approved, and means %q", way, got)
		}
	}
	// A message the entered name already sent their way goes on saying it
	// when the name is removed, or put back, behind it.
	for _, after := range []OutboundCommand{remove("Kit"), enter("Kit", "Lee Example")} {
		p := nicknamePad(t)
		for range 2 {
			p.send(p.propose(OutboundCommand{ToName: "Lee Example", Spoken: "Kit", Body: "Hello."}))
		}
		p.say(enter("Kit", "Lee Another"))
		id := p.propose(kit)
		p.say(after)
		p.settle()
		if got := p.teaches(id); got != moves {
			t.Fatalf("%s: %q", after.Op, got)
		}
	}
	// A removed name used for the same person again says nothing, and means
	// them again.
	p = nicknamePad(t)
	p.send(p.propose(OutboundCommand{ToName: "Lee Example", Spoken: "Kit", Body: "Hello."}))
	p.say(remove("Kit"))
	if got := p.meant("Kit"); got != "?" {
		t.Fatalf("removed, and means %q", got)
	}
	id = p.propose(OutboundCommand{ToName: "Lee Example", Spoken: "Kit", Body: "Hello again."})
	if got := p.teaches(id); got != "" {
		t.Fatalf("the same person: %q", got)
	}
	p.send(id)
	if got := p.meant("Kit"); got != "Lee Example" {
		t.Fatalf("used again, and means %q", got)
	}
}

// A notice of a name says all that the one it replaces said, until the owner
// dismisses it, and a dismissed one hides no later change.
func TestANamesNoticeIsNeverReplacedByAWeakerOne(t *testing.T) {
	p := nicknamePad(t)
	const id = "notice:signal/nickname-kit"
	say := func(op, person, want string) {
		t.Helper()
		p.say(OutboundCommand{Op: op, Spoken: "Kit", ToName: person})
		if got := p.nicknameNotices(); !strings.HasPrefix(got, want+" A command on the Mac changed it.") {
			t.Fatalf("%s %s: %q", op, person, got)
		}
	}
	shown := func() bool {
		p.l.mu.Lock()
		defer p.l.mu.Unlock()
		if err := p.l.projectTopics(); err != nil {
			t.Fatal(err)
		}
		return p.row("SELECT count(*) FROM topic WHERE id = '"+id+"'") == "1"
	}
	// Nobody was approved by it, so only the notices know whom it meant.
	say("nickname", "Lee Example", `info kit: "Kit" now means Lee Example in your Signal messages.`)
	say("nickname-remove", "", `warning kit: "Kit" no longer means anyone to Jevons. It meant Lee Example before.`)
	say("nickname", "Lee Another", `warning kit: "Kit" now means Lee Another in your Signal messages. It meant Lee Example before.`)
	// A change that could not be kept puts back what was said.
	stood := p.nicknameNotices()
	if err := p.s.outbound.tellNickname(OutboundCommand{Op: "nickname", Spoken: "Kit", ToName: "Lee Third"}, func([]string) error { return errors.New("no") }); err == nil || p.nicknameNotices() != stood {
		t.Fatalf("%v: %q", err, p.nicknameNotices())
	}
	// The owner's tap on the card of an earlier change is not for this one.
	if !shown() {
		t.Fatal("no card")
	}
	old, at := p.l.known[id], time.Now().UnixMilli()
	say("nickname", "Lee Third", `warning kit: "Kit" now means Lee Third in your Signal messages. It meant Lee Example and Lee Another before.`)
	shown()
	dismiss := func(hash string) {
		t.Helper()
		at++
		p.l.mu.Lock()
		defer p.l.mu.Unlock()
		if err := p.l.snoozeTopic(id, "dismiss", at, hash); err != nil {
			t.Fatal(err)
		}
	}
	if dismiss(old); !shown() {
		t.Fatal("a tap on what was there before took it down")
	}
	if dismiss(p.l.known[id]); shown() {
		t.Fatal("not dismissed")
	}
	// The next change is shown, and says what it meant since then.
	say("nickname", "Lee Another", `warning kit: "Kit" now means Lee Another in your Signal messages. It meant Lee Third before.`)
	if !shown() {
		t.Fatal("a dismissed notice hid a later change")
	}
	// Dismissed again, it stays away while nothing changes, and going back to
	// the person it meant then is a change like any other.
	if dismiss(p.l.known[id]); shown() {
		t.Fatal("not dismissed a second time")
	}
	p.say(OutboundCommand{Op: "nickname", Spoken: "Kit", ToName: "Lee Another"})
	if shown() {
		t.Fatal("entering what already holds brought it back")
	}
	p.say(OutboundCommand{Op: "nickname-remove", Spoken: "Kit"})
	if !shown() {
		t.Fatal("a dismissed notice hid the name's removal")
	}
}

// One name's card is not mistaken for another's: dismissing one leaves the
// others, and what is left says which name it is about where the card's name
// shows, not only in its words.
func TestEachNamesNoticeIsToldApart(t *testing.T) {
	p := nicknamePad(t)
	for _, name := range []string{"Kat", "Cat"} {
		p.say(OutboundCommand{Op: "nickname", Spoken: name, ToName: "Lee Example"})
	}
	names := func() string {
		t.Helper()
		p.l.mu.Lock()
		defer p.l.mu.Unlock()
		if err := p.l.projectTopics(); err != nil {
			t.Fatal(err)
		}
		return p.row("SELECT group_concat(badge, '; ') FROM (SELECT badge FROM topic WHERE id LIKE 'notice:signal/nickname-%' ORDER BY id)")
	}
	if got := names(); got != `Who "Cat" means changed; Who "Kat" means changed` {
		t.Fatalf("both: %s", got)
	}
	const kat = "notice:signal/nickname-kat"
	p.l.mu.Lock()
	err := p.l.snoozeTopic(kat, "dismiss", time.Now().UnixMilli(), p.l.known[kat])
	p.l.mu.Unlock()
	if got := names(); err != nil || got != `Who "Cat" means changed` {
		t.Fatalf("after Kat was dismissed: %v: %s", err, got)
	}
}

// A row that cannot be read is not a name with no history to say.
func TestANameThatCannotBeReadIsNotWrittenOver(t *testing.T) {
	p := nicknamePad(t)
	p.learned("Kit", "Lee Example", leeAccount)
	if err := p.s.remembered.db.Exec("UPDATE remembered SET value = 'damaged' WHERE key = 'kit'"); err != nil {
		t.Fatal(err)
	}
	if reply := p.s.outbound.command(OutboundCommand{Op: "nickname", Spoken: "Kit", ToName: "Lee Another"}); reply.Problem == "" {
		t.Fatal("entered over it")
	}
}

// What the approved prompt did not say is not learned, whatever changed while
// the message was on its way, or whoever wrote the file.
func TestNothingIsLearnedThatThePromptDidNotSay(t *testing.T) {
	p := nicknamePad(t)
	p.learned("Kit", "Lee Example", leeAccount)
	for _, signed := range []*outboundMeaning{nil, {Name: "Kit"}, {Name: "Kit", Was: "Lee Another"}} {
		if err := p.s.nicknames.learn("Kit", "Lee Another", leahAccount, true, signed); err != nil {
			t.Fatal(err)
		}
		if got := p.meant("Kit"); got != "Lee Example" {
			t.Fatalf("%+v: moved to %q", signed, got)
		}
	}
}

// Entering, removing and entering again are each told. Saying what already
// holds is not, and a change that cannot be told is not made.
func TestAChangedNameIsTold(t *testing.T) {
	p := nicknamePad(t)
	p.say(OutboundCommand{Op: "nickname", Spoken: "Kit Bo", ToName: "Lee Example"})
	if got := p.nicknameNotices(); !strings.HasPrefix(got, `info kit_bo: "Kit Bo" now means Lee Example in your Signal messages. A command on the Mac changed it.`) {
		t.Fatalf("%q", got)
	}
	told := 0
	raise := p.s.outbound.notice
	p.s.outbound.notice = func(n NoticeChange) error { told++; return raise(n) }
	p.say(OutboundCommand{Op: "nickname", Spoken: "kit bo", ToName: "lee example"})
	if told != 0 {
		t.Fatal("no change was told")
	}
	p.say(OutboundCommand{Op: "nickname-remove", Spoken: "Kit Bo"})
	if got := p.nicknameNotices(); told != 1 || !strings.HasPrefix(got, `warning kit_bo: "Kit Bo" no longer means anyone to Jevons. It meant Lee Example before.`) {
		t.Fatalf("%d: %q", told, got)
	}
	p.s.outbound.notice = func(NoticeChange) error { return errors.New("no") }
	if reply := p.s.outbound.command(OutboundCommand{Op: "nickname", Spoken: "Kit", ToName: "Lee Example"}); reply.Problem == "" || p.meant("Kit") != "?" {
		t.Fatalf("made in silence: %+v", reply)
	}
}

// Every device is given the names, with no account and nobody who was only
// ever asked for by their full name, and the recogniser their words.
func TestNicknamesReachDevicesWithoutAccounts(t *testing.T) {
	p := nicknamePad(t)
	for alias, name := range map[string]string{"Kit": "Lee Example", "Lee Another": "Lee Another"} {
		p.learned(alias, name, leeAccount)
	}
	if err := p.l.writeRemembered(); err != nil {
		t.Fatal(err)
	}
	if got := p.row("SELECT group_concat(key || '=' || json_extract(value, '$.name')) FROM remembered WHERE source = 'nickname'"); got != "kit=Lee Example" {
		t.Fatalf("%q", got)
	}
	// Whether the owner approved a message by it goes with it: a pad offers a
	// name that was only entered, and does not take it (liveloc.luau).
	approved := func() string {
		if err := p.l.writeRemembered(); err != nil {
			t.Fatal(err)
		}
		return p.row("SELECT coalesce(json_extract(value, '$.approved'), 0) FROM remembered WHERE key = 'kit'")
	}
	if got := approved(); got != "1" {
		t.Fatalf("approved: %q", got)
	}
	if err := p.s.nicknames.enter("Kit", "Lee Another", nil); err != nil {
		t.Fatal(err)
	}
	if got := approved(); got != "0" {
		t.Fatalf("entered only, and said to be approved: %q", got)
	}
	if err := p.s.nicknames.enter("Kit", "Lee Example", nil); err != nil {
		t.Fatal(err)
	}
	if got := p.row("SELECT count(*) FROM remembered WHERE value LIKE '%" + leeAccount + "%'"); got != "0" {
		t.Fatal("an account id left the Mac")
	}
	if got := p.s.nicknames.terms(); !slices.Contains(got, "Kit") || !slices.Contains(got, "Example") {
		t.Fatalf("%q", got)
	}
	// Removed, a device's copy goes and the Mac says nothing of whom it meant.
	if err := p.s.nicknames.forget("Kit", nil); err != nil {
		t.Fatal(err)
	}
	if err := p.l.writeRemembered(); err != nil {
		t.Fatal(err)
	}
	if got := p.row("SELECT json_extract(value, '$.removed') || instr(value, 'Lee') FROM remembered WHERE key = 'kit'"); got != "10" || slices.Contains(p.s.nicknames.terms(), "Kit") {
		t.Fatalf("removed: %q", got)
	}
	if err := p.s.nicknames.enter("Kit", "Lee Example", nil); err != nil {
		t.Fatal(err)
	}
	p.s.openNicknames()
	if got := p.s.briefFor(p.l).LearnedTerms; !slices.Contains(got, "Kit") {
		t.Fatalf("the recogniser: %q", got)
	}
}
