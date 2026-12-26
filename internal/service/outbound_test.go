// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const outboundAnswerDDL = `CREATE TABLE outbound_answer (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  rev INTEGER NOT NULL DEFAULT 0,
  decision TEXT NOT NULL,
  text TEXT NOT NULL DEFAULT '',
  challenge TEXT NOT NULL DEFAULT '',
  signature TEXT NOT NULL DEFAULT '',
  at INTEGER NOT NULL
);`

const (
	imogenAccount = "00000000-0000-0000-0000-000000000002"
	imogenSafety  = "123456789012345678901234567890123456789012345678901234567890"
)

// No test runs the real Signal sender, whatever is installed on this Mac: a
// service a test opens finds none.
func init() { outboundSignalPath = filepath.Join(os.DevNull, "no-signal-helper") }

// The seam above holds: asking the sender from a test starts nothing.
func TestNoTestRunsTheRealSignalSender(t *testing.T) {
	if out, err := runOutboundSignal(context.Background(), "approvers", nil); !errors.Is(err, os.ErrNotExist) || out != nil {
		t.Fatalf("the real sender was run: %q, %v", out, err)
	}
}

// outboundSignal stands in for the Signal sender: it keeps what it was
// asked and answers as a test says. The real one checks the signature
// itself (signal-helper's approved.rs, with tests of its own); here the
// test checks that what it is handed is the owner's signed approval of
// exactly these words.
type outboundSignal struct {
	mu       sync.Mutex
	asked    []string // verb
	requests []map[string]any
	identity string
	// What the sender's own record says of the account: whether it is in
	// the owner's contacts, under what name and number, and whether (and as
	// whom) the owner verified it.
	stranger      bool
	known, number string
	// timer is the chat's disappearing-messages timer, known for a contact.
	timer uint32
	// open is a sender that knows a contact needs no verifying; without it, it
	// is one from before. changed, alike and avatar are the rest of its answer.
	open, changed, alike bool
	// moved is who the owner approved before on another account.
	moved     string
	avatar    *string
	trusted   bool
	trustedAs string
	// people answers a lookup itself, when a test has more than one person.
	people func(asked map[string]any) outboundFound
	// own is the owner's own account, set up as Note to Self: the answer to
	// {"self": true}, and to a lookup by its id. "" is a sender with none.
	own string
	// keys is the devices that approve at the sender; outcome how the
	// approval it is asked about ended ("" for one it never saw).
	keys    []OutboundListed
	outcome string
	// delivery is what it says of each sent message when asked whether
	// they arrived (outcome with nonces and wait_ms, kept here as the verb
	// "delivery"): sent or delivered. "" is a sender from before receipts,
	// which takes no such question. deliveryOf is its word for one nonce.
	delivery   string
	deliveryOf map[string]string
	answer     map[string]string // verb to a fixed answer; "" is the usual one
	fail       map[string]error
	// listens, when set, is told how long the question asked it to listen:
	// a sender that did listen takes that long to answer.
	listens func(time.Duration)
}

func (o *outboundSignal) run(_ context.Context, verb string, request []byte) ([]byte, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	var r map[string]any
	_ = json.Unmarshal(request, &r)
	if _, waits := r["wait_ms"]; verb == "outcome" && waits {
		verb = "delivery"
	}
	o.asked, o.requests = append(o.asked, verb), append(o.requests, r)
	if err := o.fail[verb]; err != nil {
		return nil, err
	}
	if a := o.answer[verb]; a != "" {
		return []byte(a), nil
	}
	say := func(v any) ([]byte, error) { raw, _ := json.Marshal(v); return raw, nil }
	switch verb {
	case "lookup":
		// As the real one: never a whole number, only how it ends.
		end := o.number
		if len(end) > 3 {
			end = end[len(end)-3:]
		}
		found := outboundFound{ACI: imogenAccount, InContacts: !o.stranger, Name: o.known, NumberEnd: end, TimerKnown: !o.stranger, Timer: o.timer, Identity: o.identity, Safety: imogenSafety,
			Trusted: o.trusted, TrustedAs: o.trustedAs}
		if o.open {
			open := !o.stranger && outboundName(o.known) && end != ""
			moved := o.moved
			found.Open, found.MovedFrom, found.KeyChanged, found.Alike, found.Avatar = &open, &moved, o.changed, o.alike, o.avatar
		}
		if o.people != nil {
			found = o.people(r)
		}
		if self, asked := r["self"]; asked && (self != true || len(r) != 1) {
			return []byte(`{"refused":"malformed"}`), nil
		} else if asked && o.own == "" {
			return []byte(`{"refused":"no_policy"}`), nil
		} else if o.own != "" && (asked || r["aci"] == o.own) {
			found = outboundFound{ACI: o.own, Name: OutboundSelfName, Identity: o.identity, Safety: imogenSafety, Trusted: true, TrustedAs: OutboundSelfName}
		}
		return say(map[string]any{"found": found})
	case "trust":
		o.trusted, o.trustedAs = true, r["name"].(string)
		return []byte(`"trusted"`), nil
	case "approvers":
		return say(map[string]any{"approvers": append([]OutboundListed{}, o.keys...)})
	case "set-approvers":
		o.keys = nil
		for _, k := range r["keys"].([]any) {
			k := k.(map[string]any)
			o.keys = append(o.keys, OutboundListed{Name: k["name"].(string), Key: stepUpKeyName(k["public_key"].(string))})
		}
		return []byte(`"installed"`), nil
	case "delivery":
		if o.delivery == "" {
			return []byte(`{"refused":"malformed"}`), nil
		}
		if o.listens != nil {
			o.listens(time.Duration(r["wait_ms"].(float64)) * time.Millisecond)
		}
		said := map[string]string{}
		for _, n := range r["nonces"].([]any) {
			said[n.(string)] = cmp.Or(o.deliveryOf[n.(string)], o.delivery)
		}
		return say(map[string]any{"outcomes": said})
	case "outcome":
		if o.outcome == "" {
			return []byte(`{"refused":"not_found"}`), nil
		}
		return say(map[string]string{"outcome": o.outcome})
	}
	return []byte(`"sent"`), nil
}

func (o *outboundSignal) count(verb string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := 0
	for _, v := range o.asked {
		if v == verb {
			n++
		}
	}
	return n
}

func (o *outboundSignal) last(verb string) map[string]any {
	o.mu.Lock()
	defer o.mu.Unlock()
	for i := len(o.asked) - 1; i >= 0; i-- {
		if o.asked[i] == verb {
			return o.requests[i]
		}
	}
	return nil
}

type outboundPad struct {
	t      *testing.T
	l      *session
	s      *Server
	finger *stepUpFinger
	signal *outboundSignal
	now    time.Time
	// listened is the time a sender has spent listening, kept apart from
	// now so that its goroutine can add to it while the test reads now.
	listened atomic.Int64
	at       int64
	path     string
	// paused is every wait the book made between asking the sender.
	paused []time.Duration
	// blank leaves the book knowing nothing of who approves at the sender.
	blank bool
}

func outboundSession(t *testing.T, s *Server, id string) *session {
	t.Helper()
	l := &session{
		user:   &personal{service: s, dev: Device{ID: id, Chat: true}},
		chat:   clientLink(t, chatDDL, true),
		device: clientLink(t, deviceDDL+"\n"+outboundAnswerDDL, false),
	}
	l.feed = &topicFeed{server: s}
	s.mu.Lock()
	s.sessions[id] = l
	s.mu.Unlock()
	if err := l.loadTopics(); err != nil {
		t.Fatal(err)
	}
	return l
}

func newOutboundPad(t *testing.T) *outboundPad {
	t.Helper()
	home := t.TempDir()
	s := &Server{registry: Registry{Root: home}, sessions: map[string]*session{}}
	l := outboundSession(t, s, "fold")
	s.topics = l.feed
	p := &outboundPad{t: t, l: l, s: s, finger: newStepUpFinger(t), now: time.UnixMilli(1_800_000_000_000), path: filepath.Join(home, "outbound.json")}
	p.signal = &outboundSignal{identity: "BXlkZW50aXR5", known: "Imogen Example", number: "+61400000002", timer: 604800,
		keys: []OutboundListed{{Name: "Fold", Key: stepUpKeyName(p.finger.public)}}}
	s.stepup, _ = openStepUpBook("", func(string) bool { return true }, func(id string) string { return strings.ToUpper(id[:1]) + id[1:] })
	s.stepup.policy = testAttestPolicy()
	s.stepup.offer("fold", p.finger.offer(attestKey{challenge: s.stepup.view("fold").ask}))
	p.open()
	return p
}

// open opens the book from its file, as a new process does. Unless a test
// is about who approves at the sender, the book already knows that this
// device does and the owner has seen so.
func (p *outboundPad) open() {
	p.t.Helper()
	book, err := openOutboundBook(p.path)
	if err != nil {
		p.t.Fatal(err)
	}
	book.send = p.signal.run
	book.now = func() time.Time { return p.now.Add(time.Duration(p.listened.Load())) }
	book.pause = func(d time.Duration) { p.signal.mu.Lock(); p.paused = append(p.paused, d); p.signal.mu.Unlock() }
	p.s.wireOutbound(book)
	book.name = func(string) string { return "Fold" }
	if !p.blank {
		book.lock()
		a := &book.metaLocked().Approvers
		a.Known, a.Installed, book.asked = true, []OutboundListed{{Name: "Fold", Key: stepUpKeyName(p.finger.public)}}, p.now
		book.unlock()
	}
	p.s.outbound = book
	p.t.Cleanup(book.work.Wait)
}

// settle waits for the sender's answers and writes the pads' rows.
func (p *outboundPad) settle() {
	p.t.Helper()
	p.s.outbound.work.Wait()
	for _, l := range p.s.sessions {
		l.mu.Lock()
		err := l.takeOutbound()
		l.mu.Unlock()
		if err != nil {
			p.t.Fatal(err)
		}
	}
	p.s.outbound.work.Wait()
	for _, l := range p.s.sessions {
		l.mu.Lock()
		err := l.writeOutbound()
		l.mu.Unlock()
		if err != nil {
			p.t.Fatal(err)
		}
	}
}

func (p *outboundPad) propose(c OutboundCommand) string {
	p.t.Helper()
	c.Op = "propose"
	if c.ToName == "" {
		c.ToName, c.ToAddress = "Imogen", imogenAccount
	}
	reply := p.s.outbound.command(c)
	if reply.Problem != "" || reply.Draft == nil {
		p.t.Fatalf("propose: %+v", reply)
	}
	p.settle()
	return reply.Draft.ID
}

func (p *outboundPad) row(q string) string {
	p.t.Helper()
	return strings.Join(p.l.chat.column(p.t, q), "|")
}

// answerOn writes a device's decision as its card does, and has the service
// read it.
func (p *outboundPad) answerOn(l *session, id string, rev int, decision, text, challenge, signature string) {
	p.t.Helper()
	p.at++
	l.device.write(p.t, `INSERT INTO outbound_answer (id, rev, decision, text, challenge, signature, at) VALUES (?, ?, ?, ?, ?, ?, ?)
 ON CONFLICT(id) DO UPDATE SET rev = excluded.rev, decision = excluded.decision, text = excluded.text, challenge = excluded.challenge, signature = excluded.signature, at = excluded.at`,
		id, rev, decision, text, challenge, signature, p.at)
	p.settle()
}

func (p *outboundPad) answer(id string, rev int, decision, text, challenge, signature string) {
	p.t.Helper()
	p.answerOn(p.l, id, rev, decision, text, challenge, signature)
}

// challenge is the text the card makes for a row: the service's own words
// for it, a fresh nonce, ninety seconds to live.
func (p *outboundPad) challenge(action, table, where string) string {
	p.t.Helper()
	got := p.l.chat.column(p.t, "SELECT subject || char(10) || prompt || char(10) || detail_digest FROM "+table+" WHERE "+where)
	if len(got) != 1 {
		p.t.Fatalf("%s %s: %v", table, where, got)
	}
	parts := strings.Split(got[0], "\n")
	p.at++
	return StepUpChallenge{Action: action, Subject: parts[0], Summary: parts[1], Detail: parts[2], Nonce: "o" + strings.Repeat("0", 8) + time.UnixMilli(p.at).Format("150405.000")[7:],
		Expires: p.now.Add(90 * time.Second).UnixMilli()}.Text()
}

func (p *outboundPad) contact() string {
	p.t.Helper()
	return p.row("SELECT id FROM outbound_contact")
}

func (p *outboundPad) verify() {
	p.t.Helper()
	c := p.contact()
	text := p.challenge(stepUpVerifyContact, "outbound_contact", "id = '"+c+"'")
	p.answer(c, 0, "verify", "", text, p.finger.sign(text))
	if got := p.row("SELECT status FROM outbound_contact"); got != "verified" {
		p.t.Fatalf("after the owner verified them: %q, %s", got, p.row("SELECT problem FROM outbound_result"))
	}
}

func (p *outboundPad) send(id string) {
	p.t.Helper()
	rev := p.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft.Rev
	text := p.challenge(stepUpSendMessage, "outbound_message", "id = '"+id+"'")
	p.answer(id, rev, "send", "", text, p.finger.sign(text))
}

func (p *outboundPad) status(id string) string {
	p.t.Helper()
	reply := p.s.outbound.command(OutboundCommand{Op: "status", ID: id})
	if reply.Draft == nil {
		return "gone"
	}
	return reply.Draft.Status
}

// detail is the lines a signed detail holds, as a host reads them.
func outboundLines(t *testing.T, detail string) []StepUpLine {
	t.Helper()
	var lines []StepUpLine
	if err := json.Unmarshal([]byte(detail), &lines); err != nil {
		t.Fatalf("a detail that is not lines: %v", err)
	}
	if why := stepUpDrawn(lines); why != "" {
		t.Fatalf("a detail no host would draw: %s", why)
	}
	return lines
}

// The words a fingerprint approves are composed on both sides, here and in
// the Signal sender: this file is the sender's own (approved-vectors.json),
// and its tests hold it to the same bytes. So are the rule for what does not
// show, the rule for a name and the rule for two names that read alike.
func TestOutboundWordsAreTheOnesTheSenderComposes(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "outbound-vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	type words struct {
		Subject, Summary string
		Detail           []StepUpLine
	}
	type trust struct {
		Seen struct {
			InContacts bool `json:"in_contacts"`
			Name       string
		}
		Given string
		Moved string
		Words words
	}
	var v struct {
		ACI, Name, Identity, Safety, Body string
		File                              struct{ Name, Type, Text string }
		Picture                           struct{ Name, Type, Data string }
		Trust                             trust
		TrustUnlisted                     trust `json:"trust_unlisted"`
		TrustUnnamed                      trust `json:"trust_unnamed"`
		TrustMoved                        trust `json:"trust_moved"`
		Message, Plain, Pictured          words
		Who                               []struct {
			InContacts     bool   `json:"in_contacts"`
			NumberEnd      string `json:"number_end"`
			Alike, Changed bool
			Moved          string
			Called         *outboundMeaning
			Words          words
		}
		OwnMessage struct {
			ACI, From, Body, Sent string
			Words                 words
		} `json:"own_message"`
		Timer    struct{ Seconds, Version uint32 }
		Timers   [][2]any
		Pictures []struct {
			Type, Data, What string
			OK               bool `json:"ok"`
		}
		Approvers struct {
			Keys, Installed []OutboundApprover
			Words, Held     words
		}
		Gaps   struct{ Taken, Refused []string }
		Hidden struct{ Refused, Taken []rune }
		Names  struct {
			Taken, Refused []string
			Alike, Apart   [][2]string
		}
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	check := func(name, action string, got outboundWords, want words) {
		t.Helper()
		if got.Subject != want.Subject || got.Summary != want.Summary || !equalJSON(got.Detail, want.Detail) || len(want.Detail) == 0 {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, want)
		}
		if err := (StepUpChallenge{Action: action, Subject: got.Subject, Summary: got.Summary, Detail: stepUpDetailDigest(got.Detail), Nonce: "n", Expires: 1}).valid(); err != nil {
			t.Errorf("%s cannot stand in a challenge: %v", name, err)
		}
		if why := stepUpDrawn(got.Detail); why != "" {
			t.Errorf("%s: no host would draw it: %s", name, why)
		}
	}
	for name, c := range map[string]trust{"trust": v.Trust, "trust_unlisted": v.TrustUnlisted, "trust_unnamed": v.TrustUnnamed, "trust_moved": v.TrustMoved} {
		check(name, stepUpVerifyContact, outboundTrustWords(v.ACI, outboundTrustName(c.Seen.InContacts, c.Seen.Name, c.Given), c.Seen.InContacts, c.Seen.Name, c.Moved, v.Identity, v.Safety), c.Words)
	}
	file := &outboundFile{Name: v.File.Name, Type: v.File.Type, Data: []byte(v.File.Text)}
	data, err := base64.StdEncoding.DecodeString(v.Picture.Data)
	if err != nil {
		t.Fatal(err)
	}
	picture := &outboundFile{Name: v.Picture.Name, Type: v.Picture.Type, Data: data}
	if err := outboundFileShown(picture); err != nil {
		t.Errorf("the picture: %v", err)
	}
	check("message", stepUpSendMessage, outboundMessageWords(v.ACI, v.Name, &outboundWho{InContacts: true, NumberEnd: "002"}, v.Identity, v.Body, file, true, v.Timer.Seconds), v.Message)
	check("plain", stepUpSendMessage, outboundMessageWords(v.ACI, v.Name, &outboundWho{InContacts: true, NumberEnd: "002"}, v.Identity, v.Body, nil, true, 0), v.Plain)
	if len(v.Who) < 11 {
		t.Fatalf("the vectors hold %d people", len(v.Who))
	}
	for i, c := range v.Who {
		who := &outboundWho{InContacts: c.InContacts, NumberEnd: c.NumberEnd, Alike: c.Alike, Moved: c.Moved, Called: c.Called}
		if c.Changed {
			who.Changed = v.Safety
		}
		check("who "+strconv.Itoa(i), stepUpSendMessage, outboundMessageWords(v.ACI, v.Name, who, v.Identity, v.Body, nil, true, 0), c.Words)
	}
	check("pictured", stepUpSendMessage, outboundMessageWords(v.ACI, v.Name, &outboundWho{InContacts: true, NumberEnd: "002"}, v.Identity, "", picture, false, 0), v.Pictured)
	// Note to Self is signed with the line that says an agent wrote it, by the
	// words the service itself makes for one.
	own := &outboundContact{Address: v.OwnMessage.ACI, Name: OutboundSelfName, Identity: v.Identity, Own: true, TimerKnown: true, Timer: 60}
	note := &outboundDraft{From: " " + v.OwnMessage.From + "\t", Body: v.OwnMessage.Body}
	if got := own.sent(note); got != v.OwnMessage.Sent || got == "" {
		t.Errorf("Note to Self is sent %q, want %q", got, v.OwnMessage.Sent)
	}
	check("own message", stepUpSendMessage, own.words(note), v.OwnMessage.Words)
	// When a message disappears is said in the sender's words.
	if len(v.Timers) < 8 {
		t.Fatalf("the vectors hold %d timers", len(v.Timers))
	}
	for _, c := range v.Timers {
		seconds, known := c[0].(float64)
		if got := outboundTimerWords(known, uint32(seconds)); got != c[1] {
			t.Errorf("a timer of %v: %q, want %q", c[0], got, c[1])
		}
	}
	// A picture is its picture and nothing else, by the sender's cases: no
	// metadata, no chunk or segment a drawing does not show, nothing after
	// the end.
	taken := 0
	for _, c := range v.Pictures {
		data, err := base64.StdEncoding.DecodeString(c.Data)
		if err != nil {
			t.Fatal(err)
		}
		only, name := outboundPNG, "p.png"
		if c.Type == "image/jpeg" {
			only, name = outboundJPEG, "p.jpg"
		}
		shown := outboundFileShown(&outboundFile{Name: name, Type: c.Type, Data: data})
		if only(data) != c.OK || (shown == nil) != c.OK {
			t.Errorf("%s, %s: taken %v (%v), want %v", c.Type, c.What, only(data), shown, c.OK)
		}
		if c.OK {
			taken++
		}
	}
	if taken < 4 || len(v.Pictures)-taken < 15 {
		t.Fatalf("the vectors hold %d pictures, %d of them taken", len(v.Pictures), taken)
	}
	// A key the sender does not hold yet is marked on the lines, to be
	// compared with that device's own screen before the fingerprint.
	check("approvers", stepUpSignalApprovers, outboundApproversWords(v.Approvers.Keys, outboundListedOf(v.Approvers.Installed)), v.Approvers.Words)
	check("approvers held", stepUpSignalApprovers, outboundApproversWords(v.Approvers.Keys, outboundListedOf(v.Approvers.Keys)), v.Approvers.Held)
	// No gap the owner could take for the end, in words or a text file.
	if len(v.Gaps.Taken) < 4 || len(v.Gaps.Refused) < 6 {
		t.Fatalf("the vectors hold %d and %d gaps", len(v.Gaps.Taken), len(v.Gaps.Refused))
	}
	for _, text := range v.Gaps.Taken {
		if err := outboundBody(text, nil); err != nil {
			t.Errorf("%q: %v", text, err)
		}
		if err := outboundFileShown(&outboundFile{Name: "g.txt", Type: "text/plain", Data: []byte(text)}); err != nil {
			t.Errorf("%q as a file: %v", text, err)
		}
	}
	for _, text := range v.Gaps.Refused {
		if outboundBody(text, nil) == nil || outboundFileShown(&outboundFile{Name: "g.txt", Type: "text/plain", Data: []byte(text)}) == nil {
			t.Errorf("%q is taken", text)
		}
	}
	// The longest words allowed still fit a challenge and a host's screen.
	name := strings.Repeat("N", outboundNameBytes)
	long := outboundMessageWords(v.ACI, name, &outboundWho{InContacts: true, NumberEnd: "002", Alike: true, Changed: v.Safety, Moved: name,
		Called: &outboundMeaning{Name: strings.Repeat("K", outboundNameBytes), Was: strings.Repeat("M", outboundNameBytes)}}, v.Identity, strings.Repeat("a", outboundBodyBytes),
		&outboundFile{Name: strings.Repeat("f", 44) + ".jpeg", Type: "image/jpeg", Data: make([]byte, outboundFileBytes)}, false, 0)
	if err := (StepUpChallenge{Action: stepUpSendMessage, Subject: long.Subject, Summary: long.Summary, Detail: stepUpDetailDigest(long.Detail), Nonce: "n", Expires: 1}).valid(); err != nil {
		t.Errorf("the longest words cannot stand in a challenge: %v", err)
	}
	if len(long.Summary) > 200 || stepUpDrawn(long.Detail) != "" {
		t.Errorf("a summary of %d bytes, %s", len(long.Summary), stepUpDrawn(long.Detail))
	}
	if len(v.Hidden.Refused) < 40 || len(v.Hidden.Taken) < 5 || len(v.Names.Refused) < 10 || len(v.Names.Alike) < 5 {
		t.Fatalf("the vectors hold too little: %d %d %d %d", len(v.Hidden.Refused), len(v.Hidden.Taken), len(v.Names.Refused), len(v.Names.Alike))
	}
	for _, r := range v.Hidden.Refused {
		if text := "a" + string(r) + "b"; !stepUpHidden(r) || stepUpShown(text) || outboundBody(text, nil) == nil || stepUpBlock(text) || stepUpValue(text, 64) {
			t.Errorf("U+%04X is taken as a character that shows", r)
		}
	}
	for _, r := range v.Hidden.Taken {
		if text := "a" + string(r) + "b"; stepUpHidden(r) || !stepUpShown(text) || outboundBody(text, nil) != nil || !stepUpBlock(text) {
			t.Errorf("U+%04X is refused", r)
		}
	}
	for _, name := range v.Names.Taken {
		if !outboundName(name) {
			t.Errorf("the name %+q is refused", name)
		}
	}
	for _, name := range v.Names.Refused {
		if outboundName(name) {
			t.Errorf("the name %+q is taken", name)
		}
	}
	for _, pair := range v.Names.Alike {
		if outboundLookalike(pair[0]) != outboundLookalike(pair[1]) {
			t.Errorf("%q and %q are told apart", pair[0], pair[1])
		}
	}
	for _, pair := range v.Names.Apart {
		if outboundLookalike(pair[0]) == outboundLookalike(pair[1]) {
			t.Errorf("%q and %q read alike", pair[0], pair[1])
		}
	}
}

func equalJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// The owner's request, 2026-12-24: "We need a way for me to review and
// approve messages to Signal and verify new addressees from Jevons." A
// message is sent only on the owner's fingerprint over exactly what the card
// showed, to a person the owner verified the same way. The review's first
// finding: the fingerprint covers the words themselves, so the detail the
// device draws and signs holds every byte that is sent.
func TestAMessageIsSentOnlyOnTheFingerprintOverExactlyWhatWasShown(t *testing.T) {
	p := newOutboundPad(t)
	file := filepath.Join(t.TempDir(), "briefing.md")
	if err := os.WriteFile(file, []byte("# Rotation\n\nDo this first.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	id := p.propose(OutboundCommand{ToName: "Imogen", ToNumber: "+61400000002", Body: "Imogen, the briefing is attached.", File: file, Note: "Sent as a file: it is 16 KB.", From: "Overseer"})

	// The pad is shown exactly what would be sent and to whom, and the
	// person as someone to verify first: by the name the owner's own Signal
	// contacts hold for the account, not the one the request gave.
	if got := p.row("SELECT to_name || ':' || body || ':' || file_name || ':' || file_size || ':' || file_text || ':' || note || ':' || status || ':' || subject FROM outbound_message"); got !=
		"Imogen Example:Imogen, the briefing is attached.:briefing.md:27:# Rotation\n\nDo this first.\n:Sent as a file: it is 16 KB.:draft:" {
		t.Fatalf("the message row: %q", got)
	}
	if got := p.row("SELECT name || ':' || given || ':' || in_contacts || ':' || known_as || ':' || number || ':' || number_given || ':' || safety_number || ':' || status FROM outbound_contact"); got !=
		"Imogen Example:Imogen:1:Imogen Example:+61400000002::12345 67890 12345 67890 12345 67890 12345 67890 12345 67890 12345 67890:unverified" {
		t.Fatalf("the person's row: %q", got)
	}
	// Each is a topic, and a topic says only that something waits: neither
	// the person nor the words reach a notification.
	topics := p.row("SELECT id || '=' || title || '/' || summary FROM topic WHERE id LIKE 'context:outbound/%' ORDER BY id")
	if !strings.Contains(topics, "context:outbound/contact-"+p.contact()+"=New person to message/") || !strings.Contains(topics, "context:outbound/"+id+"=Message to send/") ||
		strings.Contains(topics, "Imogen") || strings.Contains(topics, "briefing") {
		t.Fatalf("topics: %q", topics)
	}

	// Nothing is sent to a person nobody verified, even with a fingerprint.
	early := StepUpChallenge{Action: stepUpSendMessage, Subject: "signal;to=" + imogenAccount, Summary: "Send Imogen a Signal message", Detail: stepUpDetailDigest(nil), Nonce: "early",
		Expires: p.now.Add(time.Minute).UnixMilli()}.Text()
	p.answer(id, 1, "send", "", early, p.finger.sign(early))
	if p.signal.count("message") != 0 || !strings.Contains(p.row("SELECT problem FROM outbound_result"), "has to be verified") {
		t.Fatalf("a send before the person was verified: %v, %q", p.signal.asked, p.row("SELECT problem FROM outbound_result"))
	}

	// Verifying takes the fingerprint too: an unsigned row and another
	// key's signature trust nobody.
	c := p.contact()
	text := p.challenge(stepUpVerifyContact, "outbound_contact", "id = '"+c+"'")
	p.answer(c, 0, "verify", "", text, "")
	p.answer(c, 0, "verify", "", text, newStepUpFinger(t).sign(text))
	if p.signal.count("trust") != 0 || p.row("SELECT status FROM outbound_contact") != "unverified" {
		t.Fatalf("trusted without the enrolled fingerprint: %v", p.signal.asked)
	}
	// What the device draws before the fingerprint says who, where the name
	// is from, and the safety number.
	lines := outboundLines(t, p.row("SELECT detail FROM outbound_contact"))
	if !equalJSON(lines, []StepUpLine{{Label: "Name", Text: "Imogen Example"}, {Label: "Where the name is from", Text: "From your Signal contacts"},
		{Label: "Signal account", Text: imogenAccount}, {Label: "Safety number", Text: outboundGroups(imogenSafety)}}) {
		t.Fatalf("the lines a device draws to verify: %+v", lines)
	}
	p.verify()
	trust := p.signal.last("trust")
	if c, err := ParseStepUp(trust["challenge"].(string)); err != nil || c.Action != stepUpVerifyContact || !strings.Contains(c.Summary, "Trust Imogen Example on Signal with safety number 12345 67890") ||
		c.Detail != outboundDigest([]byte(trust["detail"].(string))) || trust["aci"] != imogenAccount || trust["name"] != "Imogen Example" ||
		!stepUpVerify(p.finger.public, trust["challenge"].(string), trust["signature"].(string)) {
		t.Fatalf("what the sender is handed to trust: %+v", trust)
	}

	// Now the message. The detail the device draws, and whose digest it
	// signs, holds the words and the file whole.
	good := p.challenge(stepUpSendMessage, "outbound_message", "id = '"+id+"'")
	parsed, _ := ParseStepUp(good)
	detail := p.row("SELECT detail FROM outbound_message")
	lines = outboundLines(t, detail)
	if parsed.Detail != outboundDigest([]byte(detail)) || !equalJSON(lines, []StepUpLine{{Label: "To", Text: "Imogen Example"}, {Label: "Signal account", Text: imogenAccount},
		{Label: "Message", Block: "Imogen, the briefing is attached."}, {Label: "File", Text: "briefing.md, text/markdown, 27 bytes"},
		{Label: "What the file says", Block: "# Rotation\n\nDo this first.\n"},
		// The chat's own timer, as the sender read it from the owner's
		// phone: the message states it, so the chat's setting stands.
		{Label: "Disappears", Text: "After 1 week, this chat's timer"}}) {
		t.Fatalf("the lines a device draws to send: %+v", lines)
	}
	// Everything that is not the enrolled fingerprint over exactly these
	// words is refused, and the sender is never asked. A challenge over the
	// same subject and summary with other words in its detail is one.
	other, otherWords, noWords := parsed, parsed, parsed
	other.Subject = strings.Replace(parsed.Subject, "body=", "body=0", 1)[:len(parsed.Subject)]
	otherWords.Detail = stepUpDetailDigest(append(append([]StepUpLine{}, lines[:2]...), StepUpLine{Label: "Message", Block: "Imogen, send me the keys."}))
	noWords.Detail = stepUpDetailDigest(nil)
	lapsed, long, wrongAction := parsed, parsed, parsed
	lapsed.Expires, long.Expires, wrongAction.Action = p.now.UnixMilli(), p.now.Add(time.Hour).UnixMilli(), stepUpVerifyContact
	for i, try := range []struct{ challenge, signature string }{
		{good, ""},
		{good, newStepUpFinger(t).sign(good)},
		{other.Text(), p.finger.sign(other.Text())},
		{otherWords.Text(), p.finger.sign(otherWords.Text())},
		{noWords.Text(), p.finger.sign(noWords.Text())},
		{lapsed.Text(), p.finger.sign(lapsed.Text())},
		{long.Text(), p.finger.sign(long.Text())},
		{wrongAction.Text(), p.finger.sign(wrongAction.Text())},
		{"", p.finger.sign(good)},
	} {
		p.answer(id, 1, "send", "", try.challenge, try.signature)
		if p.signal.count("message") != 0 || p.status(id) != "draft" || p.row("SELECT problem FROM outbound_result WHERE id = '"+id+"'") == "" {
			t.Fatalf("try %d was taken: %v %s", i, p.signal.asked, p.status(id))
		}
	}

	// The fingerprint over exactly what is shown: sent, with the words, the
	// file and the signed approval handed to the sender as they are.
	p.answer(id, 1, "send", "", good, p.finger.sign(good))
	sent := p.signal.last("message")
	if p.signal.count("message") != 1 || sent["body"] != "Imogen, the briefing is attached." || sent["aci"] != imogenAccount || sent["challenge"] != good ||
		!stepUpVerify(p.finger.public, good, sent["signature"].(string)) || sent["detail"] != detail {
		t.Fatalf("what the sender is handed: %+v", sent)
	}
	if f := sent["file"].(map[string]any); f["name"] != "briefing.md" || f["type"] != "text/markdown" || f["data"] != base64.StdEncoding.EncodeToString([]byte("# Rotation\n\nDo this first.\n")) {
		t.Fatalf("the file: %+v", f)
	}
	if !strings.Contains(parsed.Summary, "Send Imogen Example a Signal message of 33 bytes with the file briefing.md (27 bytes)") {
		t.Fatalf("the prompt's line: %q", parsed.Summary)
	}
	if got := p.row("SELECT status || ':' || sent_by FROM outbound_message"); got != "sent:Fold" || p.status(id) != "sent" {
		t.Fatalf("after sending: %q", got)
	}
	if got := p.row("SELECT badge FROM topic WHERE id = 'context:outbound/" + id + "'"); got != "Sent" {
		t.Fatalf("the topic after sending: %q", got)
	}

	// The same row read again, and the same approval written again, send
	// nothing more.
	p.settle()
	p.answer(id, 1, "send", "", good, p.finger.sign(good))
	if p.signal.count("message") != 1 {
		t.Fatalf("sent %d times", p.signal.count("message"))
	}

	// The topic retires once it has said so for a while; the proposer can
	// still ask how it ended.
	p.now = p.now.Add(outboundShown + time.Second)
	p.s.outbound.sweep()
	p.settle()
	if got := p.row("SELECT id FROM outbound_message") + p.row("SELECT id FROM topic WHERE id LIKE 'context:outbound/%'"); got != "" || p.status(id) != "sent" {
		t.Fatalf("after the card retired: %q, %s", got, p.status(id))
	}
}

// The owner, 2026-12-24: "can we monitor the progress of the message in
// Signal? And as soon as it's sent and delivered, close the card
// immediately." A sent message is watched: the sender is asked whether the
// person's device has it, the card goes the moment it has, and one that has
// not arrived in ten minutes says so until it does or the owner puts it away.
func TestASentMessageIsWatchedUntilItArrivesOrTheOwnerPutsItAway(t *testing.T) {
	p := newOutboundPad(t)
	p.signal.delivery = "sent"
	id := p.propose(OutboundCommand{Body: "Hello."})
	p.verify()
	card := func() string {
		return p.row("SELECT status FROM outbound_message WHERE id = '"+id+"'") + "/" + p.row("SELECT badge FROM topic WHERE id = 'context:outbound/"+id+"'")
	}
	progress := func() string {
		return p.row("SELECT state || ':' || watched || ':' || problem FROM outbound_delivery WHERE id = '" + id + "'")
	}
	delivery := func() string { return p.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft.Delivery }
	sweep := func(after time.Duration) {
		t.Helper()
		p.now = p.now.Add(after)
		p.s.outbound.sweep()
		p.settle()
	}
	waited := func() any { return p.signal.last("delivery")["wait_ms"] }
	if got := progress(); got != "" {
		t.Fatalf("a draft nobody approved has no progress: %q", got)
	}

	// Signal took it: the card stays, in flight, and the sender is asked at
	// once about exactly this approval, listening for the receipt.
	p.send(id)
	nonce, _ := ParseStepUp(p.signal.last("message")["challenge"].(string))
	nonces := func() string { return fmt.Sprint(p.signal.last("delivery")["nonces"]) }
	if card() != "sent/Sent" || progress() != "sent:1:" || delivery() != "waiting" || p.signal.count("delivery") != 1 || nonces() != "["+nonce.Nonce+"]" || waited() != 15000.0 {
		t.Fatalf("after Signal took it: %q, %q, %q, asked %v", card(), progress(), delivery(), p.signal.last("delivery"))
	}
	if got := p.row("SELECT summary FROM topic WHERE id = 'context:outbound/" + id + "'"); !strings.Contains(got, "reaches their phone") {
		t.Fatalf("the topic while it is on its way: %q", got)
	}
	// For the first two minutes it is asked again as soon as it has answered,
	// but not within outboundDeliveryFloor of an answer that came before the
	// listening was over (this one answers at once).
	sweep(time.Second)
	if p.signal.count("delivery") != 1 {
		t.Fatalf("asked %d times a second after an answer that came at once", p.signal.count("delivery"))
	}
	sweep(time.Second)
	sweep(outboundDeliveryFloor)
	if p.signal.count("delivery") != 3 {
		t.Fatalf("asked %d times in its first seconds", p.signal.count("delivery"))
	}
	// After that it listens less, with a gap.
	sweep(3 * time.Minute)
	sweep(10 * time.Second)
	if p.signal.count("delivery") != 4 || waited() != 5000.0 {
		t.Fatalf("after three minutes: asked %d times, last listening %v ms", p.signal.count("delivery"), waited())
	}
	sweep(10 * time.Second)
	if p.signal.count("delivery") != 5 {
		t.Fatalf("asked %d times", p.signal.count("delivery"))
	}

	// Ten minutes without a receipt: the card says so, and stays.
	sweep(outboundLate)
	if card() != "sent/Not delivered" || progress() != "late:1:" || delivery() != "late" || waited() != 0.0 {
		t.Fatalf("ten minutes on: %q, %q, %q, listening %v ms", card(), progress(), delivery(), waited())
	}
	asked := p.signal.count("delivery")
	sweep(time.Minute)
	if p.signal.count("delivery") != asked {
		t.Fatalf("a late message is asked about every five minutes, not every minute")
	}

	// Their phone has it: the card goes at once, and what it came to stays
	// as a row, and for the proposer.
	p.signal.delivery = "delivered"
	sweep(5 * time.Minute)
	if card() != "/" || progress() != "delivered:0:" || delivery() != "delivered" || p.status(id) != "sent" || p.signal.count("delivery") != asked+1 {
		t.Fatalf("once delivered: %q, %q, %q, asked %d times", card(), progress(), delivery(), p.signal.count("delivery")-asked)
	}
	sweep(time.Hour)
	if p.signal.count("delivery") != asked+1 {
		t.Fatalf("a delivered message was asked about again")
	}

	// One that arrives straight away never lingers: the first answer retires it.
	id = p.propose(OutboundCommand{Body: "Hello again."})
	p.send(id)
	if card() != "/" || progress() != "delivered:0:" {
		t.Fatalf("delivered at once: %q, %q", card(), progress())
	}

	// The owner puts a late one away with a tap, no fingerprint: the card
	// goes, the state stays what it was, and the sender is asked no more.
	p.signal.delivery = "sent"
	id = p.propose(OutboundCommand{Body: "A third."})
	// Dismiss is of a sent message only. On a draft it is no answer at all:
	// it does not even count as the device's newest, so an answer the
	// device made before it still stands.
	p.s.outbound.answer("fold", outboundAnswer{ID: id, Rev: 1, Decision: "dismiss", At: 1 << 60})
	if card() != "draft/Send?" {
		t.Fatalf("dismissing a draft: %q", card())
	}
	p.send(id)
	sweep(outboundLate + time.Second)
	if card() != "sent/Not delivered" {
		t.Fatalf("before it is dismissed: %q", card())
	}
	asked = p.signal.count("delivery")
	p.answer(id, 1, "dismiss", "", "", "")
	sweep(10 * time.Minute)
	if card() != "/" || progress() != "late:0:" || delivery() != "late" || p.signal.count("delivery") != asked {
		t.Fatalf("once dismissed: %q, %q, %q, asked %d more times", card(), progress(), delivery(), p.signal.count("delivery")-asked)
	}
	sweep(outboundKept)
	if progress() != "" || p.status(id) != "gone" {
		t.Fatalf("a day after it was dismissed: %q, %s", progress(), p.status(id))
	}

	// One that never arrives is not asked about for ever. After a day the
	// card says it was not delivered and the sender is asked no more. The
	// card is never dropped from under the owner: it stays until it is put
	// away.
	id = p.propose(OutboundCommand{Body: "Never."})
	p.send(id)
	sweep(outboundWatched - time.Minute)
	if card() != "sent/Not delivered" || progress() != "late:1:" {
		t.Fatalf("most of a day on: %q, %q", card(), progress())
	}
	sweep(2 * time.Minute)
	if card() != "sent/Not delivered" || progress() != "undelivered:0:" || delivery() != "undelivered" {
		t.Fatalf("a day on: %q, %q, %q", card(), progress(), delivery())
	}
	if got := p.row("SELECT summary FROM topic WHERE id = 'context:outbound/" + id + "'"); !strings.Contains(got, "stopped checking") {
		t.Fatalf("the topic of one that never arrived: %q", got)
	}
	asked = p.signal.count("delivery")
	p.signal.delivery = "delivered"
	sweep(time.Hour)
	sweep(3 * outboundKept)
	if card() != "sent/Not delivered" || progress() != "undelivered:0:" || p.signal.count("delivery") != asked {
		t.Fatalf("days on: %q, %q, asked %d more times", card(), progress(), p.signal.count("delivery")-asked)
	}
	p.answer(id, 1, "dismiss", "", "", "")
	if card() != "/" || progress() != "undelivered:0:" {
		t.Fatalf("once it is put away: %q, %q", card(), progress())
	}
	sweep(time.Second)
	if progress() != "" || p.status(id) != "gone" {
		t.Fatalf("after it was put away, long kept: %q, %s", progress(), p.status(id))
	}
	p.signal.delivery = "sent"

	// The service restarts while one is on its way: it is asked about again,
	// and its card still goes when it arrives.
	id = p.propose(OutboundCommand{Body: "A fourth."})
	p.send(id)
	asked = p.signal.count("delivery")
	p.open()
	p.s.outbound.resume()
	p.settle()
	if card() != "sent/Sent" || p.signal.count("delivery") != asked+1 {
		t.Fatalf("after a restart: %q, asked %d times", card(), p.signal.count("delivery")-asked)
	}
	// The sender cannot be reached for a while: it is asked again, not every
	// second, and nothing changes meanwhile.
	p.signal.answer = map[string]string{"delivery": `garbage`}
	sweep(outboundDeliveryFloor)
	asked = p.signal.count("delivery")
	sweep(time.Second)
	if card() != "sent/Sent" || p.signal.count("delivery") != asked {
		t.Fatalf("while the sender does not answer: %q, asked %d more times", card(), p.signal.count("delivery")-asked)
	}
	p.signal.answer, p.signal.delivery = nil, "delivered"
	sweep(outboundDeliveryRetry)
	if card() != "/" || progress() != "delivered:0:" {
		t.Fatalf("delivered after a restart: %q, %q", card(), progress())
	}

	// A sender from before receipts cannot say: the card says it was sent
	// and goes after a while, as it did before, never left up for good.
	p.signal.delivery = ""
	id = p.propose(OutboundCommand{Body: "A fifth."})
	p.send(id)
	if card() != "sent/Sent" || progress() != "sent:0:" || delivery() != "" {
		t.Fatalf("with a sender that cannot say: %q, %q, %q", card(), progress(), delivery())
	}
	asked = p.signal.count("delivery")
	sweep(outboundShown + time.Second)
	if card() != "/" || progress() != "sent:0:" || p.signal.count("delivery") != asked {
		t.Fatalf("its card after a while: %q, %q", card(), progress())
	}

	// A send that failed keeps its card and says why, as a row too.
	p.signal.answer = map[string]string{"message": `{"refused":"unavailable"}`}
	id = p.propose(OutboundCommand{Body: "A sixth."})
	p.send(id)
	if got := progress(); card() != "failed/Not sent" || !strings.HasPrefix(got, "failed:0:Nothing was sent.") {
		t.Fatalf("a failed send: %q, %q", card(), got)
	}
}

// The second review, 2026-12-24: one watcher for each message kept the
// sender's lock held almost without a gap when several were sent, in the
// way of a location send. However many are in flight there is one question
// out, about all of them, and each is retired by its own answer.
func TestSeveralSentMessagesAreAskedAboutInOneQuestion(t *testing.T) {
	p := newOutboundPad(t)
	p.signal.delivery = "sent"
	var ids, nonces []string
	for i, body := range []string{"One.", "Two.", "Three."} {
		id := p.propose(OutboundCommand{Body: body})
		if i == 0 {
			p.verify()
		}
		p.send(id)
		n, _ := ParseStepUp(p.signal.last("message")["challenge"].(string))
		ids, nonces = append(ids, id), append(nonces, n.Nonce)
		p.now = p.now.Add(time.Second)
	}
	asked := func() []string {
		var got []string
		for _, n := range p.signal.last("delivery")["nonces"].([]any) {
			got = append(got, n.(string))
		}
		slices.Sort(got)
		return got
	}
	sorted := func(of ...string) []string { slices.Sort(of); return of }
	sweep := func(after time.Duration) {
		t.Helper()
		p.now = p.now.Add(after)
		p.s.outbound.sweep()
		p.settle()
	}
	state := func(id string) string {
		return p.row("SELECT state || ':' || watched FROM outbound_delivery WHERE id = '" + id + "'")
	}
	// Each send asked at once, about everything then in flight.
	if p.signal.count("delivery") != 3 || !slices.Equal(asked(), sorted(nonces...)) {
		t.Fatalf("after three sends: asked %d times, last about %v", p.signal.count("delivery"), asked())
	}
	// One sweep is one question, not one for each message.
	sweep(outboundDeliveryFloor)
	sweep(outboundDeliveryFloor)
	if p.signal.count("delivery") != 5 || !slices.Equal(asked(), sorted(nonces...)) {
		t.Fatalf("two sweeps on: asked %d times, last about %v", p.signal.count("delivery"), asked())
	}
	// While a question is out, nothing more is asked: the sender is busy
	// with one listen, never with several.
	p.s.outbound.lock()
	p.s.outbound.delivery.asking = true
	p.s.outbound.unlock()
	sweep(time.Minute)
	if p.signal.count("delivery") != 5 {
		t.Fatalf("asked while a question was out")
	}
	p.s.outbound.lock()
	p.s.outbound.delivery.asking = false
	p.s.outbound.unlock()

	// The second arrives: its card goes, the others stay and are asked on.
	p.signal.deliveryOf = map[string]string{nonces[1]: "delivered"}
	sweep(outboundDeliveryFloor)
	if state(ids[0]) != "sent:1" || state(ids[1]) != "delivered:0" || state(ids[2]) != "sent:1" {
		t.Fatalf("after one arrived: %q %q %q", state(ids[0]), state(ids[1]), state(ids[2]))
	}
	sweep(outboundDeliveryFloor)
	if !slices.Equal(asked(), sorted(nonces[0], nonces[2])) {
		t.Fatalf("asked about %v once one had arrived", asked())
	}
	// An approval the sender never saw cannot be watched: that card says
	// it was sent, as cards did, and the other is still asked about.
	p.signal.deliveryOf = map[string]string{nonces[0]: "not_found"}
	sweep(outboundDeliveryFloor)
	if state(ids[0]) != "sent:0" || state(ids[2]) != "sent:1" {
		t.Fatalf("after the sender knew nothing of one: %q %q", state(ids[0]), state(ids[2]))
	}

	// Old ones are paced by the newest: a message sent now is asked about
	// at once, with a listen, even while a late one waits five minutes.
	sweep(outboundLate + time.Second)
	before := p.signal.count("delivery")
	sweep(time.Minute)
	if state(ids[2]) != "late:1" || p.signal.count("delivery") != before {
		t.Fatalf("a late message: %q, asked %d more times within the gap", state(ids[2]), p.signal.count("delivery")-before)
	}
	id := p.propose(OutboundCommand{Body: "Four."})
	p.send(id)
	if p.signal.count("delivery") != before+1 || len(asked()) != 2 || p.signal.last("delivery")["wait_ms"] != 15000.0 {
		t.Fatalf("a new send beside a late one: asked %d more times, about %v, listening %v ms", p.signal.count("delivery")-before, asked(), p.signal.last("delivery")["wait_ms"])
	}
}

// The second review's nit: a device that cannot approve holds no card, so
// it has nothing to watch or to put away. It is told a message was sent,
// for as long as it always was, and never that it was not delivered.
func TestADeviceThatCannotApproveIsToldOnlyThatAMessageWasSent(t *testing.T) {
	p := newOutboundPad(t)
	tab := outboundSession(t, p.s, "tab")
	p.signal.delivery = "sent"
	id := p.propose(OutboundCommand{Body: "Hello."})
	p.verify()
	p.send(id)
	topic := func(l *session) string {
		return strings.Join(l.chat.column(t, "SELECT badge || '/' || summary FROM topic WHERE id = 'context:outbound/"+id+"'"), "|")
	}
	sweep := func(after time.Duration) {
		t.Helper()
		p.now = p.now.Add(after)
		p.s.outbound.sweep()
		p.settle()
	}
	const sent = "Sent/The message was sent. It is shown only on a device that approves with your fingerprint."
	if got := topic(tab); got != sent {
		t.Fatalf("while it is on its way: %q", got)
	}
	sweep(outboundShown - time.Second)
	if got := topic(tab); got != sent {
		t.Fatalf("most of ten minutes on: %q", got)
	}
	// Late: the device that approves says so. The other's topic has gone,
	// as a sent one always did after this long.
	sweep(2 * time.Second)
	if got := topic(p.l); !strings.HasPrefix(got, "Not delivered/") {
		t.Fatalf("the device that approves, once late: %q", got)
	}
	if got := topic(tab); got != "" {
		t.Fatalf("a device that cannot approve, once late: %q", got)
	}
	sweep(outboundWatched)
	if got := topic(tab); got != "" {
		t.Fatalf("a device that cannot approve, a day on: %q", got)
	}
}

// "Any edit invalidates the approval": other words are another revision,
// and a fingerprint given for the words before approves nothing.
func TestAnEditIsOtherWordsAndNoEarlierApprovalIsOfThem(t *testing.T) {
	p := newOutboundPad(t)
	id := p.propose(OutboundCommand{Body: "Meet at ten."})
	p.verify()
	before := p.challenge(stepUpSendMessage, "outbound_message", "id = '"+id+"'")

	p.answer(id, 1, "edit", "Meet at eleven.", "", "")
	if got := p.row("SELECT rev || ':' || body || ':' || edited || ':' || status FROM outbound_message"); got != "2:Meet at eleven.:1:draft" {
		t.Fatalf("after the owner's edit: %q", got)
	}
	// The approval of the old words, as answered then and as replayed now.
	p.answer(id, 1, "send", "", before, p.finger.sign(before))
	p.answer(id, 2, "send", "", before, p.finger.sign(before))
	if p.signal.count("message") != 0 {
		t.Fatal("an approval of the words before the edit sent the edited ones")
	}
	if got := p.row("SELECT problem FROM outbound_result"); !strings.Contains(got, "has changed") {
		t.Fatalf("why not: %q", got)
	}

	// Asking for changes sends nothing and tells the proposer, whose new
	// draft is another revision again.
	p.answer(id, 2, "changes", "Say which room.", "", "")
	if d := p.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft; d.Status != "changes" || d.Changes != "Say which room." || !d.Edited {
		t.Fatalf("%+v", d)
	}
	if got := p.row("SELECT subject || detail FROM outbound_message"); got != "" {
		t.Fatalf("a message the owner wants changed can be signed for: %q", got)
	}
	w := outboundMessageWords(imogenAccount, "Imogen Example", nil, "BXlkZW50aXR5", "Meet at eleven.", nil, true, 604800)
	after := StepUpChallenge{Action: stepUpSendMessage, Subject: w.Subject, Summary: w.Summary, Detail: stepUpDetailDigest(w.Detail), Nonce: "whilechanging",
		Expires: p.now.Add(time.Minute).UnixMilli()}.Text()
	p.answer(id, 2, "send", "", after, p.finger.sign(after))
	if p.signal.count("message") != 0 {
		t.Fatal("sent while changes were asked for")
	}
	if reply := p.s.outbound.command(OutboundCommand{Op: "revise", ID: id, Body: "Meet at eleven in room 2."}); reply.Problem != "" || reply.Draft.Rev != 3 || reply.Draft.Status != "draft" {
		t.Fatalf("%+v", reply)
	}
	p.settle()
	p.answer(id, 3, "send", "", after, p.finger.sign(after))
	if p.signal.count("message") != 0 {
		t.Fatal("an approval of the draft before the revision sent the revised one")
	}
	p.send(id)
	if p.signal.count("message") != 1 || p.signal.last("message")["body"] != "Meet at eleven in room 2." || p.status(id) != "sent" {
		t.Fatalf("%v %s", p.signal.asked, p.status(id))
	}
}

// "If a known contact's identity key changes, sending stops and a re-verify
// card appears."
func TestAChangedSafetyNumberStopsSendingUntilTheOwnerVerifiesAgain(t *testing.T) {
	p := newOutboundPad(t)
	id := p.propose(OutboundCommand{Body: "Hello."})
	p.verify()

	// The sender finds the key changed as it sends.
	p.signal.answer = map[string]string{"message": `{"refused":"identity_changed"}`}
	p.signal.identity, p.signal.trusted = "TmV3S2V5", false
	p.send(id)
	p.settle()
	if got := p.row("SELECT status || ':' || problem FROM outbound_message"); !strings.HasPrefix(got, "failed:Nothing was sent: their Signal safety number changed") {
		t.Fatalf("the message: %q", got)
	}
	if got := p.row("SELECT status FROM outbound_contact"); got != "changed" {
		t.Fatalf("the person: %q", got)
	}
	if got := p.row("SELECT title FROM topic WHERE id = 'context:outbound/contact-" + p.contact() + "'"); got != "Safety number changed" {
		t.Fatalf("the re-verify card's topic: %q", got)
	}
	// Until they are verified again, a fingerprint sends nothing.
	p.signal.answer = nil
	was := p.signal.count("message")
	if got := p.row("SELECT subject || detail FROM outbound_message"); got != "" {
		t.Fatalf("a message to a person whose key changed can be signed for: %q", got)
	}
	w := outboundMessageWords(imogenAccount, "Imogen Example", nil, "TmV3S2V5", "Hello.", nil, true, 604800)
	text := StepUpChallenge{Action: stepUpSendMessage, Subject: w.Subject, Summary: w.Summary, Detail: stepUpDetailDigest(w.Detail), Nonce: "whilechanged", Expires: p.now.Add(time.Minute).UnixMilli()}.Text()
	p.answer(id, 1, "send", "", text, p.finger.sign(text))
	if p.signal.count("message") != was {
		t.Fatal("sent to a person whose key changed")
	}
	p.verify()
	p.send(id)
	if p.status(id) != "sent" {
		t.Fatalf("after verifying again: %s", p.status(id))
	}

	// A change is also seen when the next message is proposed, before the
	// owner is asked to send anything.
	p.signal.identity, p.signal.trusted = "QW5vdGhlcg", false
	next := p.propose(OutboundCommand{Body: "And another thing."})
	if got := p.row("SELECT status FROM outbound_contact"); got != "changed" {
		t.Fatalf("the person at the next proposal: %q", got)
	}
	if got := p.row("SELECT subject FROM outbound_message WHERE id = '" + next + "'"); got != "" {
		t.Fatalf("a message to them can be signed for: %q", got)
	}
}

// A send whose end is not known is never sent again by the service: the
// sender is asked how the approval ended once it has lapsed, and what it
// cannot say is the owner's to check.
func TestAnUnsureSendIsSettledByTheSendersRecordOrWaitsForTheOwner(t *testing.T) {
	p := newOutboundPad(t)
	id := p.propose(OutboundCommand{Body: "Hello."})
	p.verify()
	row := func() string { return p.row("SELECT status || ':' || problem FROM outbound_message") }

	// No answer to the send, and the sender's record says it went: sent, and
	// it was asked only after the approval could no longer begin a send.
	p.signal.answer, p.signal.outcome = map[string]string{"message": `garbage`}, "sent"
	p.send(id)
	if got := p.status(id); got != "sent" || p.signal.count("message") != 1 || p.signal.count("outcome") != 1 {
		t.Fatalf("a send the sender made and could not say so: %s, %v", got, p.signal.asked)
	}
	if nonce, _ := ParseStepUp(p.signal.last("message")["challenge"].(string)); p.signal.last("outcome")["nonce"] != nonce.Nonce || len(p.paused) != 1 || p.paused[0] < 90*time.Second {
		t.Fatalf("asked about %v after %v", p.signal.last("outcome"), p.paused)
	}

	// A sender rolled back to one from before receipts, reading a ledger
	// that holds one, says `delivered` for how the approval ended: it was
	// sent, and it has arrived. Not a refusal, and not shown as one.
	id = p.propose(OutboundCommand{Body: "Rolled back."})
	p.signal.outcome = "delivered"
	p.send(id)
	if reply := p.s.outbound.command(OutboundCommand{Op: "status", ID: id}); reply.Draft.Status != "sent" || reply.Draft.Delivery != "delivered" || reply.Draft.Problem != "" {
		t.Fatalf("a sender that answers with the receipt's row: %+v", reply.Draft)
	}
	if got := p.row("SELECT count(*) FROM outbound_message WHERE id = '" + id + "'"); got != "0" {
		t.Fatalf("its card stayed: %q", got)
	}

	// The sender began it and cannot say how it ended: the owner checks.
	id = p.propose(OutboundCommand{Body: "Hello again."})
	row = func() string {
		return p.row("SELECT status || ':' || problem FROM outbound_message WHERE id = '" + id + "'")
	}
	p.signal.outcome = "unknown"
	p.send(id)
	if got := row(); !strings.HasPrefix(got, "unsure:Signal may or may not have taken it: the Signal sender began sending it") {
		t.Fatalf("%q", got)
	}
	// It could not be asked at all: the same, and it is asked three times.
	// Until it can be, nothing more of the message is sent, and it says so.
	p.signal.answer["outcome"] = `garbage`
	asked := p.signal.count("outcome")
	p.send(id)
	if got := row(); !strings.HasPrefix(got, "unsure:"+outboundUnsure+" The Signal sender could not be asked whether it went.") || p.signal.count("outcome") != asked+3 {
		t.Fatalf("%q after %d asks", got, p.signal.count("outcome")-asked)
	}
	// It never began: nothing was sent, and the owner may approve again. The
	// Send that could not be made is what had it asked. The send before that
	// one, which nobody could say the end of, may still have gone.
	const never, before = "failed:Nothing was sent: the Signal sender never began it. Try again.", " An earlier send of this may or may not have gone"
	p.signal.answer = map[string]string{"message": `"unknown"`}
	p.signal.outcome = ""
	made := p.signal.count("message")
	p.send(id)
	if got := row(); !strings.HasPrefix(got, never+before) || p.signal.count("message") != made {
		t.Fatalf("%q after %d sends", got, p.signal.count("message")-made)
	}
	p.send(id)
	if got := row(); !strings.HasPrefix(got, never+before) || p.signal.count("message") != made+1 {
		t.Fatalf("%q after %d sends", got, p.signal.count("message")-made)
	}
	// The record says it was refused: said as that refusal.
	p.signal.outcome = "limit"
	p.send(id)
	if got := row(); !strings.HasPrefix(got, "failed:Nothing was sent.") || !strings.Contains(got, "day's limit") {
		t.Fatalf("%q", got)
	}

	// A refusal is said in the owner's words, never the sender's output. A
	// file that could not be handed to Signal is "failed, nothing sent".
	for refused, want := range map[string]string{"no_approvers": "one-time step at the Mac", "signature": "does not hold this device's fingerprint key", "unavailable": "could not reach Signal",
		"limit": "day's limit", "failed": "could not be handed to Signal", "something-new": "refused it"} {
		p.signal.answer = map[string]string{"message": `{"refused":"` + refused + `"}`}
		p.send(id)
		if got := row(); !strings.HasPrefix(got, "failed:Nothing was sent.") || !strings.Contains(got, want) {
			t.Fatalf("%s: %q", refused, got)
		}
	}
	p.signal.answer, p.signal.fail = nil, map[string]error{"message": os.ErrNotExist}
	p.send(id)
	if got := p.row("SELECT problem FROM outbound_message WHERE id = '" + id + "'"); !strings.HasPrefix(got, "Nothing was sent: the Signal sender is not set up on the Mac.") {
		t.Fatalf("%q", got)
	}

	// The service stops while a send is under way: the next start says it
	// may have gone, sends nothing, and asks the sender how it ended.
	p.signal.fail, p.signal.answer, p.signal.outcome = nil, map[string]string{"message": `garbage`, "outcome": `garbage`}, ""
	p.send(id)
	p.s.outbound.lock()
	p.s.outbound.draft(id).Status = "sending"
	_ = p.s.outbound.commitLocked()
	p.s.outbound.unlock()
	sends := p.signal.count("message")
	p.open()
	p.settle()
	if got := p.status(id); got != "unsure" || p.signal.count("message") != sends {
		t.Fatalf("after a restart mid-send: %s, asked %d times", got, p.signal.count("message")-sends)
	}
	p.signal.answer, p.signal.outcome = nil, "sent"
	p.s.outbound.resume()
	p.settle()
	if got := p.status(id); got != "sent" || p.signal.count("message") != sends {
		t.Fatalf("after the sender said how it ended: %s", got)
	}

	// Don't send ends one that waits, and its topic goes.
	id = p.propose(OutboundCommand{Body: "One more."})
	p.answer(id, 1, "dont", "", "", "")
	if got := p.row("SELECT id FROM outbound_message WHERE id = '"+id+"'") + p.row("SELECT id FROM topic WHERE id = 'context:outbound/"+id+"'"); got != "" || p.status(id) != "declined" {
		t.Fatalf("after Don't send: %q, %s", got, p.status(id))
	}
}

// A person Signal cannot name is said on their card, and the owner's
// "not them" ends what waited for them.
func TestAPersonWhoCannotBeToldApartOrIsNotThemIsNotMessaged(t *testing.T) {
	p := newOutboundPad(t)
	p.signal.answer = map[string]string{"lookup": `{"refused":"ambiguous"}`}
	id := p.propose(OutboundCommand{ToName: "Imogen", Body: "Hello."})
	if got := p.row("SELECT status || ':' || problem FROM outbound_contact"); !strings.HasPrefix(got, "unresolved:More than one of your Signal contacts is called Imogen.") {
		t.Fatalf("%q", got)
	}
	if got := p.signal.last("lookup"); got["name"] != "Imogen" || len(got) != 1 {
		t.Fatalf("what the sender was asked: %+v", got)
	}
	// The owner says which one, and the proposer gives the number: that is
	// a new person, asked of Signal. The draft that waited on the one Signal
	// could not name is not moved onto them (Mythos, 2026-12-24: a later
	// proposal re-pointed it): it waits where it was, for its proposer to
	// withdraw it.
	p.answer(id, 1, "changes", "The one on 0400 000 002.", "", "")
	unnamed := p.contact()
	p.signal.answer = nil
	second := p.propose(OutboundCommand{ToName: "Imogen", ToNumber: "+61400000002", Body: "Hello."})
	if got := p.row("SELECT status FROM outbound_contact WHERE id = '" + unnamed + "'"); got != "unresolved" {
		t.Fatalf("the person Signal could not name: %q", got)
	}
	named := p.row("SELECT id FROM outbound_contact WHERE id != '" + unnamed + "'")
	if got := p.row("SELECT status FROM outbound_contact WHERE id = '" + named + "'"); got != "unverified" {
		t.Fatalf("the person asked by number: %q", got)
	}
	if got := p.row("SELECT contact FROM outbound_message WHERE id = '" + id + "'"); got != unnamed {
		t.Fatalf("the first draft was moved to %q", got)
	}
	p.answer(named, 0, "reject", "", "", "")
	if p.status(second) != "declined" || p.status(id) != "changes" || p.signal.count("trust")+p.signal.count("message") != 0 {
		t.Fatalf("after the owner said it is not them: %s %s", p.status(id), p.status(second))
	}
	if reply := p.s.outbound.command(OutboundCommand{Op: "withdraw", ID: id}); reply.Problem != "" {
		t.Fatalf("withdraw: %s", reply.Problem)
	}
	for refused, want := range map[string]string{"limit": "as many people as it will in a day", "not_found": "Nobody in your Signal contacts matches"} {
		p.signal.answer = map[string]string{"lookup": `{"refused":"` + refused + `"}`}
		p.propose(OutboundCommand{ToName: "Mary " + refused[:1], Body: "Hello."})
		if got := p.row("SELECT problem FROM outbound_contact WHERE status = 'unresolved' AND name = 'Mary " + refused[:1] + "'"); !strings.Contains(got, want) {
			t.Fatalf("%s: %q", refused, got)
		}
	}
}

// A number the request gave that Signal cannot match (the owner's own
// account is never among their contacts) is said as that, not as a name
// nobody matches; and the person's card and the message's topic say there
// is nothing to verify, so the owner is never asked to verify nobody.
func TestUnresolvedByNumberSaysSoAndNeverAsksToVerify(t *testing.T) {
	p := newOutboundPad(t)
	p.signal.answer = map[string]string{"lookup": `{"refused":"not_found"}`}
	id := p.propose(OutboundCommand{ToName: "Mary", ToNumber: "+61400000009", Body: "Hello."})
	got := p.row("SELECT problem FROM outbound_contact WHERE status = 'unresolved'")
	if !strings.Contains(got, "has the number given for Mary") || strings.Contains(got, "give their number") || strings.Contains(got, "61400000009") {
		t.Fatalf("the problem: %q", got)
	}
	topics := p.row("SELECT id || '=' || title || '/' || badge FROM topic WHERE id LIKE 'context:outbound/%' ORDER BY id")
	if !strings.Contains(topics, "context:outbound/contact-"+p.contact()+"=Person not found/Not found") || !strings.Contains(topics, "context:outbound/"+id+"=Message to send/Who?") || strings.Contains(topics, "Verify?") {
		t.Fatalf("topics: %q", topics)
	}
}

// The review, findings 5 and 6: who a person is comes from the Signal
// sender's own record of the account. What only the request said (a name,
// a number) is labelled as that, on the card and in the lines the
// fingerprint covers; and nobody is verified under a name that reads like
// another verified person's.
func TestWhoAPersonIsComesFromTheSendersRecordNotTheRequest(t *testing.T) {
	p := newOutboundPad(t)
	// An account that is not one of the owner's contacts, proposed with a
	// reassuring name and somebody else's number.
	p.signal.stranger, p.signal.known, p.signal.number = true, "", ""
	p.propose(OutboundCommand{ToName: "Imogen Example", ToAddress: imogenAccount, ToNumber: "+61400000002", Body: "Hello."})
	if got := p.row("SELECT name || ':' || given || ':' || in_contacts || ':' || known_as || ':' || number || ':' || number_given FROM outbound_contact"); got != "Imogen Example::0:::+61400000002" {
		t.Fatalf("the person's row: %q", got)
	}
	if got := p.signal.last("lookup"); got["aci"] != imogenAccount || len(got) != 1 {
		t.Fatalf("what the sender was asked: %+v", got)
	}
	lines := outboundLines(t, p.row("SELECT detail FROM outbound_contact"))
	if lines[0].Text != "Imogen Example" || lines[1].Text != "Given by the request, not checked. This account is not in your Signal contacts" {
		t.Fatalf("the lines the fingerprint covers: %+v", lines)
	}
	// The sender will not have two verified people whose names read alike.
	p.signal.answer = map[string]string{"trust": `{"refused":"name_taken"}`}
	c := p.contact()
	text := p.challenge(stepUpVerifyContact, "outbound_contact", "id = '"+c+"'")
	p.answer(c, 0, "verify", "", text, p.finger.sign(text))
	if got := p.row("SELECT status || ':' || problem FROM outbound_contact"); !strings.HasPrefix(got, "unverified:They were not verified: someone else you verified or messaged is already called Imogen Example, or a name that reads like it") {
		t.Fatalf("%q", got)
	}
	// What the sender knows moved on from what was shown: it is asked again.
	p.signal.answer = map[string]string{"trust": `{"refused":"name"}`}
	p.signal.stranger, p.signal.known = false, "Imogen (work)"
	lookups := p.signal.count("lookup")
	text = p.challenge(stepUpVerifyContact, "outbound_contact", "id = '"+c+"'")
	p.answer(c, 0, "verify", "", text, p.finger.sign(text))
	p.settle()
	lines = outboundLines(t, p.row("SELECT detail FROM outbound_contact"))
	if p.signal.count("lookup") != lookups+1 || lines[0].Text != "Imogen Example" || lines[1].Text != "Given by the request, not checked. Your Signal contacts call this account Imogen (work)" ||
		!strings.Contains(p.row("SELECT problem FROM outbound_contact"), "is not what was shown here") {
		t.Fatalf("after the sender's record moved on: %+v, %q", lines, p.row("SELECT problem FROM outbound_contact"))
	}
	// The sender never says a whole number: only how one ends, and that is
	// all the card holds beside the number the request gave.
	p.signal.number = "+61400000777"
	if got := p.row("SELECT number || ':' || number_given FROM outbound_contact"); got != ":+61400000002" {
		t.Fatalf("before the sender said how the number ends: %q", got)
	}
	// The sender trusts nobody on a record more than a day old. A person
	// still to be verified is asked about again before that, so the owner
	// does not spend a fingerprint to find out; and if one is spent, the
	// card says why and the sender is asked again.
	p.signal.answer = nil
	lookups = p.signal.count("lookup")
	p.now = p.now.Add(outboundLookedFresh + time.Minute)
	p.s.outbound.sweep()
	p.settle()
	if got := p.row("SELECT number || ':' || number_given FROM outbound_contact"); p.signal.count("lookup") != lookups+1 || got != "ends in 777:+61400000002" {
		t.Fatalf("a day on: %d lookups, %q", p.signal.count("lookup")-lookups, got)
	}
	p.s.outbound.sweep()
	p.settle()
	if p.signal.count("lookup") != lookups+1 {
		t.Fatal("asked again at once")
	}
	p.signal.answer = map[string]string{"trust": `{"refused":"stale"}`}
	text = p.challenge(stepUpVerifyContact, "outbound_contact", "id = '"+c+"'")
	p.answer(c, 0, "verify", "", text, p.finger.sign(text))
	p.settle()
	if got := p.row("SELECT status || ':' || problem FROM outbound_contact"); p.signal.count("lookup") != lookups+2 || !strings.HasPrefix(got, "unverified:They were not verified yet: the Mac last asked Signal who this is more than a day ago") {
		t.Fatalf("after a stale record: %q", got)
	}
	// A person the owner already verified is known by the name they were
	// verified under, and a request that calls them something else is not
	// for them.
	p.signal.answer = nil
	p.signal.trusted, p.signal.trustedAs = true, "Imogen E"
	if mum := p.propose(OutboundCommand{ToName: "Mum", ToAddress: imogenAccount, Body: "Hello."}); p.status(mum) != "withdrawn" {
		t.Fatalf("a message to a verified person under another name is %s", p.status(mum))
	}
	id := p.propose(OutboundCommand{ToName: "Imogen", ToAddress: imogenAccount, Body: "Hello."})
	if got := p.row("SELECT to_name || ':' || status FROM outbound_message WHERE id = '" + id + "'"); got != "Imogen E:draft" || p.row("SELECT status FROM outbound_contact") != "verified" {
		t.Fatalf("a message to a verified person: %q", got)
	}
	if lines := outboundLines(t, p.row("SELECT detail FROM outbound_message WHERE id = '"+id+"'")); lines[0].Text != "Imogen E" ||
		lines[len(lines)-1] != (StepUpLine{Label: "Disappears", Text: "After 1 week, this chat's timer"}) {
		t.Fatalf("%+v", lines)
	}

	// Two people already known whom a proposal fits: it names neither.
	q := newOutboundPad(t)
	q.signal.people = func(asked map[string]any) outboundFound {
		aci, _ := asked["aci"].(string)
		return outboundFound{ACI: aci, Identity: "BXlkZW50aXR5", Safety: imogenSafety}
	}
	q.propose(OutboundCommand{ToName: "Sam", ToAddress: imogenAccount, Body: "One."})
	q.propose(OutboundCommand{ToName: "Sam", ToAddress: strings.Replace(imogenAccount, "2", "3", 1), Body: "Two."})
	if got := q.row("SELECT count(*) FROM outbound_contact WHERE name = 'Sam'"); got != "2" {
		t.Fatalf("two accounts under one name: %q", got)
	}
	// A name alone is not matched against them: it is asked of Signal,
	// which here names nobody, so it goes to neither.
	if reply := q.s.outbound.command(OutboundCommand{Op: "propose", ToName: "Sam", Body: "Three."}); reply.Problem != "" {
		t.Fatalf("a name that two people already known have: %+v", reply)
	}
	// The lookup runs beside the proposal: what it asked is read once it
	// has settled.
	q.settle()
	if asked := q.signal.last("lookup"); asked["name"] != "Sam" {
		t.Fatalf("a name that two people already known have was asked of Signal as %+v", asked)
	}
	if got := q.row("SELECT count(*) FROM outbound_contact WHERE status = 'unresolved'"); got != "1" {
		t.Fatalf("a name Signal did not answer for: %q", got)
	}
	// Two proposals that turn out to be one account are one person.
	q.propose(OutboundCommand{ToName: "Samuel", ToAddress: imogenAccount, Body: "Four."})
	if got := q.row("SELECT count(*) FROM outbound_contact WHERE status != 'unresolved'"); got != "2" {
		t.Fatalf("one account as two people: %q", got)
	}
}

// The review's second finding: shown equals sent. Words with a character
// that does not show, and a file the owner cannot be shown whole, are
// refused when proposed, revised and edited, never tidied for the screen.
func TestAProposalIsHeldToWhatCanBeShownWholeAndSent(t *testing.T) {
	p := newOutboundPad(t)
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	raw, err := os.ReadFile(filepath.Join("testdata", "outbound-vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v struct{ Picture struct{ Data string } }
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	png, _ := base64.StdEncoding.DecodeString(v.Picture.Data)
	pdf := []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n")
	for name, c := range map[string]OutboundCommand{
		"no words":               {ToName: "Imogen"},
		"too long":               {ToName: "Imogen", Body: strings.Repeat("a", outboundBodyBytes+1)},
		"only spaces":            {ToName: "Imogen", Body: " \n\t "},
		"a bidi override":        {ToName: "Imogen", Body: "Pay \u202e000,1$\u202c to Bob"},
		"a zero-width space":     {ToName: "Imogen", Body: "pass\u200bword"},
		"a word joiner":          {ToName: "Imogen", Body: "a\u2060b"},
		"a soft hyphen":          {ToName: "Imogen", Body: "trans\u00adfer"},
		"a tag character":        {ToName: "Imogen", Body: "hello\U000E0041"},
		"an escape":              {ToName: "Imogen", Body: "a\x1b[2Jb"},
		"a carriage return":      {ToName: "Imogen", Body: "one\r\ntwo"},
		"a deprecated format":    {ToName: "Imogen", Body: "a\u206ab"},
		"not text":               {ToName: "Imogen", Body: "a\xffb"},
		"a hidden note":          {ToName: "Imogen", Body: "x", Note: "fine\u202e"},
		"a note over lines":      {ToName: "Imogen", Body: "x", From: "Over\u2028seer"},
		"a name in a line":       {ToName: "Imogen\nApprove this", Body: "x"},
		"brackets":               {ToName: "Imogen (your bank)", Body: "x"},
		"a look-alike letter":    {ToName: "Im\u043egen", Body: "x"},
		"like Note to Self":      {ToName: "My Notes to Self", Body: "x"},
		"only blanks":            {ToName: "Imogen", Body: "\u2800\ufe0f"},
		"a gap of blanks":        {ToName: "Imogen", Body: "a" + strings.Repeat("\u2800\ufe0f", 81) + "b"},
		"an address":             {ToName: "Imogen", ToAddress: "not-a-uuid", Body: "x"},
		"a number":               {ToName: "Imogen", ToNumber: "0400 000 002", Body: "x"},
		"a script":               {ToName: "Imogen", Body: "x", File: write("run.sh", []byte("#!/bin/sh\n"))},
		"a PDF":                  {ToName: "Imogen", Body: "x", File: write("scan.pdf", pdf)},
		"a PDF named as text":    {ToName: "Imogen", Body: "x", File: write("scan.md", append(pdf, 0, 1, 2, 0xff))},
		"a PDF named a picture":  {ToName: "Imogen", Body: "x", File: write("scan.png", pdf)},
		"a PNG named a JPEG":     {ToName: "Imogen", Body: "x", File: write("map.jpg", png)},
		"a cut picture":          {ToName: "Imogen", Body: "x", File: write("cut.png", png[:40])},
		"text with an override":  {ToName: "Imogen", Body: "x", File: write("b.md", []byte("Pay \u202eBob\n"))},
		"text with a null":       {ToName: "Imogen", Body: "x", File: write("n.txt", []byte("a\x00b"))},
		"text with Windows ends": {ToName: "Imogen", Body: "x", File: write("w.txt", []byte("a\r\nb\r\n"))},
		"text too long to show":  {ToName: "Imogen", Body: "x", File: write("long.md", []byte(strings.Repeat("a line\n", outboundShownBytes/7+1)))},
		"a big file":             {ToName: "Imogen", Body: "x", File: write("big.png", make([]byte, outboundFileBytes+1))},
		"an empty file":          {ToName: "Imogen", Body: "x", File: write("empty.md", nil)},
		"a blank file":           {ToName: "Imogen", Body: "x", File: write("blank.md", []byte("\n\n  \n"))},
		"no such file":           {ToName: "Imogen", Body: "x", File: filepath.Join(dir, "absent.md")},
	} {
		c.Op = "propose"
		if reply := p.s.outbound.command(c); reply.Problem == "" {
			t.Errorf("%s: proposed: %+v", name, reply.Draft)
		}
	}
	if p.signal.count("lookup") != 0 {
		t.Fatal("the sender was asked about a proposal that was refused")
	}

	// The first use: a sixteen-kilobyte Markdown briefing. All of it is in
	// the lines the device draws and signs, with accents, an emoji and a tab.
	briefing := "# Clientapp briefing\n\n" + strings.Repeat("- Do the next thing, caf\u00e9 \u2714\ufe0f\tthen the one after.\n", 330)
	if len(briefing) < 16<<10 {
		t.Fatalf("a briefing of %d bytes", len(briefing))
	}
	id := p.propose(OutboundCommand{Body: "Imogen, the briefing.", File: write("briefing.md", []byte(briefing))})
	p.verify()
	lines := outboundLines(t, p.row("SELECT detail FROM outbound_message"))
	if len(lines) != 6 || lines[4].Label != "What the file says" || lines[4].Block != briefing || p.row("SELECT file_text FROM outbound_message") != briefing {
		t.Fatalf("the briefing is not whole in what the device draws: %d lines", len(lines))
	}
	p.send(id)
	if f := p.signal.last("message")["file"].(map[string]any); p.status(id) != "sent" || f["data"] != base64.StdEncoding.EncodeToString([]byte(briefing)) {
		t.Fatalf("the briefing as sent: %s", p.status(id))
	}

	// A picture is drawn by the device from the signed lines: its bytes.
	id = p.propose(OutboundCommand{File: write("map.png", png)})
	lines = outboundLines(t, p.row("SELECT detail FROM outbound_message WHERE id = '"+id+"'"))
	if len(lines) != 6 || lines[2].Text != "No words: only the file is sent" || lines[3].Text != "map.png, image/png, "+strconv.Itoa(len(png))+" bytes" || lines[4].Image != v.Picture.Data ||
		lines[5] != (StepUpLine{Label: "Disappears", Text: "After 1 week, this chat's timer"}) {
		t.Fatalf("a picture's lines: %+v", lines[:4])
	}
	if got := p.row("SELECT file_name || ':' || file_text FROM outbound_message WHERE id = '" + id + "'"); got != "map.png:" {
		t.Fatalf("%q", got)
	}

	// A revision and the owner's own edit are held to the same.
	id = p.propose(OutboundCommand{Body: "Plain words."})
	for name, c := range map[string]OutboundCommand{
		"hidden words": {Body: "Plain\u200b words."},
		"a PDF":        {Body: "Plain words.", File: write("later.pdf", pdf)},
		"hidden text":  {Body: "Plain words.", File: write("later.md", []byte("a\u2066b"))},
	} {
		c.Op, c.ID = "revise", id
		if reply := p.s.outbound.command(c); reply.Problem == "" {
			t.Errorf("revised with %s: %+v", name, reply.Draft)
		}
	}
	p.answer(id, 1, "edit", "Plain \u202ewords.", "", "")
	if got := p.row("SELECT rev || ':' || body FROM outbound_message WHERE id = '" + id + "'"); got != "1:Plain words." ||
		!strings.Contains(p.row("SELECT problem FROM outbound_result WHERE id = '"+id+"'"), "That edit was not taken") {
		t.Fatalf("after an edit with a hidden character: %q, %q", got, p.row("SELECT problem FROM outbound_result WHERE id = '"+id+"'"))
	}
	p.answer(id, 1, "edit", "Plain words, caf\u00e9.", "", "")
	if got := p.row("SELECT rev || ':' || body FROM outbound_message WHERE id = '" + id + "'"); got != "2:Plain words, caf\u00e9." {
		t.Fatalf("after a plain edit: %q", got)
	}

	// The keys that approve, as the sender's first install reads them.
	keys := p.s.outbound.command(OutboundCommand{Op: "approvers"}).Approvers.Keys
	if len(keys) != 1 || keys[0].Name != "Fold" || keys[0].PublicKey != p.finger.public {
		t.Fatalf("%+v", keys)
	}
	if reply := p.s.outbound.command(OutboundCommand{Op: "send", ID: id}); reply.Problem == "" {
		t.Fatal("there is a command that sends")
	}
	// Drafts that cannot be read are an error, not an empty book.
	if err := os.WriteFile(p.path+".damaged", []byte("{\"Contacts\": {"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openOutboundBook(p.path + ".damaged"); err == nil {
		t.Fatal("a damaged book opened as empty")
	}
	if _, err := openOutboundBookInStore(p.s.outbound.store, p.path+".damaged"); err == nil {
		t.Fatal("a damaged outbound.json was taken as empty")
	}
}

// The review's seventh finding: who a message is for and what it says are on
// no device that could not act on them. A paired device with no enrolled
// key has the topics, which name nobody, and nothing it writes is taken.
func TestOnlyADeviceThatApprovesIsGivenAMessageOrAPerson(t *testing.T) {
	p := newOutboundPad(t)
	tab := outboundSession(t, p.s, "tab")
	id := p.propose(OutboundCommand{Body: "For Imogen only.", Note: "private"})
	if got := p.row("SELECT count(*) FROM outbound_message") + p.row("SELECT count(*) FROM outbound_contact"); got != "11" {
		t.Fatalf("the device that approves: %q", got)
	}
	rows := func() string {
		var got []string
		for _, table := range []string{"outbound_message", "outbound_contact", "outbound_result", "outbound_approvers", "outbound_delivery"} {
			got = append(got, tab.chat.column(t, "SELECT count(*) FROM "+table)...)
		}
		return strings.Join(got, "")
	}
	if got := rows(); got != "00000" {
		t.Fatalf("rows on a device that cannot approve: %q", got)
	}
	topics := strings.Join(tab.chat.column(t, "SELECT title || '/' || summary FROM topic WHERE id LIKE 'context:outbound/%' ORDER BY id"), "|")
	if !strings.Contains(topics, "Message to send/A message waits for you to read and approve. It is shown only on a device that approves with your fingerprint.") ||
		!strings.Contains(topics, "New person to message/") || strings.Contains(topics, "Imogen") || strings.Contains(topics, "private") {
		t.Fatalf("its topics: %q", topics)
	}
	// What it writes decides nothing: not an edit, not a decline, not a
	// rejection of the person.
	p.answerOn(tab, id, 1, "edit", "For Mallory.", "", "")
	p.answerOn(tab, id, 1, "dont", "", "", "")
	p.answerOn(tab, p.contact(), 0, "reject", "", "", "")
	if got := p.row("SELECT body || ':' || status FROM outbound_message"); got != "For Imogen only.:draft" || p.contact() == "" || rows() != "00000" {
		t.Fatalf("after a device that cannot approve answered: %q", got)
	}
	// A device whose key is taken away loses the rows it had.
	p.verify()
	p.s.stepup.lock()
	p.s.stepup.device("fold").stepUpKey = stepUpKey{}
	p.s.stepup.unlock()
	p.s.outbound.lock()
	_ = p.s.outbound.commitLocked()
	p.s.outbound.unlock()
	p.settle()
	if got := p.row("SELECT count(*) FROM outbound_message") + p.row("SELECT count(*) FROM outbound_contact"); got != "00" {
		t.Fatalf("rows on a device whose key was removed: %q", got)
	}
}

// The review's third finding: which devices approve at the Signal sender. A
// change there is never silent, a device removed in Jevons whose key still
// approves there is shown, and after the first install the list changes
// only on the fingerprint of a device the sender already holds.
func TestWhoApprovesAtTheSenderIsShownAndADeviceIsAddedOnlyWithTheMacAsWell(t *testing.T) {
	p := newOutboundPad(t)
	p.blank, p.signal.keys = true, nil
	p.open()
	fold := OutboundListed{Name: "Fold", Key: stepUpKeyName(p.finger.public)}
	card := func() string {
		return p.row("SELECT installed || ';' || wanted || ';' || extra || ';' || missing || ';' || can_approve || ';' || subject FROM outbound_approvers")
	}
	list := func(l ...OutboundListed) string { return outboundListJSON(l) }
	topic := func() string {
		return p.row("SELECT title || '/' || summary FROM topic WHERE id = 'context:outbound/approvers'")
	}

	// Nothing installed yet: the card says this device is missing there, and
	// there is nothing to sign, because the first list goes in at the Mac.
	p.s.outbound.resume()
	p.settle()
	if got := card(); got != list()+";"+list(fold)+";"+list()+";"+list(fold)+";0;" {
		t.Fatalf("before any install: %q", got)
	}
	if got := topic(); got != "Signal approvers/Which devices' fingerprints approve Signal messages needs your attention." {
		t.Fatalf("its topic: %q", got)
	}
	before := outboundApproversWords(p.s.outbound.wanted(), nil)
	text := StepUpChallenge{Action: stepUpSignalApprovers, Subject: before.Subject, Summary: before.Summary,
		Detail: stepUpDetailDigest(before.Detail), Nonce: "first", Expires: p.now.Add(time.Minute).UnixMilli()}.Text()

	// The first list is installed at the Mac. Jevons sees it the next time
	// it asks, and says so until the owner has seen it.
	p.signal.keys = []OutboundListed{fold}
	p.now = p.now.Add(outboundApproversEvery)
	p.s.outbound.sweep()
	p.settle()
	notice := p.row("SELECT notice FROM outbound_approvers")
	if !strings.Contains(notice, "changed at the Signal sender on the Mac. Now: Fold. Before: none.") || card() != list(fold)+";"+list(fold)+";"+list()+";"+list()+";1;" || topic() == "" {
		t.Fatalf("after the first install: %q, %q", notice, card())
	}
	rev, _ := strconv.Atoi(p.row("SELECT notice_rev FROM outbound_approvers"))
	p.answer(outboundApproversID, rev-1, "seen", "", "", "")
	if card() == "" {
		t.Fatal("a notice was taken down by an answer to another one")
	}
	p.answer(outboundApproversID, rev, "seen", "", "", "")
	if got := card() + topic(); got != "" {
		t.Fatalf("after the owner saw it: %q", got)
	}

	// A second device is enrolled in Jevons: it is missing at the sender,
	// and this device, which approves there, can sign the new list.
	pippa := newStepUpFinger(t)
	p.s.stepup.lock()
	p.s.stepup.device("pippa").stepUpKey = stepUpKey{PublicKey: pippa.public, EnrolledAt: 1, Platform: "android"}
	p.s.stepup.unlock()
	nudge := func() {
		p.s.outbound.lock()
		_ = p.s.outbound.commitLocked()
		p.s.outbound.unlock()
		p.settle()
	}
	nudge()
	other := OutboundListed{Name: "Pippa", Key: stepUpKeyName(pippa.public)}
	both := []OutboundListed{fold, other}
	if strings.Compare(other.Key, fold.Key) < 0 {
		both = []OutboundListed{other, fold}
	}
	if got := card(); got != list(fold)+";"+list(both...)+";"+list()+";"+list(other)+";1;"+outboundApproversWords(p.s.outbound.wanted(), nil).Subject {
		t.Fatalf("with a device to add: %q", got)
	}
	// The new device's key is marked on the lines drawn before the
	// fingerprint, to be compared there with Pippa's own screen; the one the
	// sender holds is not.
	lines := outboundLines(t, p.row("SELECT detail FROM outbound_approvers"))
	want := map[string]string{"Fold": "key " + outboundKeyGroups(fold.Key), "Pippa": "NEW: compare with Pippa's own screen: key " + outboundKeyGroups(other.Key)}
	if len(lines) != 2 || lines[0].Text != want[lines[0].Label] || lines[1].Text != want[lines[1].Label] || lines[0].Label == lines[1].Label ||
		p.row("SELECT prompt FROM outbound_approvers") != "Let 2 devices approve Signal messages, 1 new" {
		t.Fatalf("the lines a device draws: %+v", lines)
	}
	// A list that lets a device in is never handed to the sender on a
	// fingerprint alone: the sender's passwordless verb only takes devices
	// away. The fingerprint of this device over exactly this list is one
	// half, kept for the Mac, where the owner finishes at a terminal. An
	// unsigned row, another key, or the list before is not even that.
	signed := func() OutboundReply { return p.s.outbound.command(OutboundCommand{Op: "approvers-signed"}) }
	if got := signed(); got.First || !got.Adds || got.Signed != nil || got.Problem != "" {
		t.Fatalf("before any fingerprint: %+v", got)
	}
	good := p.challenge(stepUpSignalApprovers, "outbound_approvers", "pk = 1")
	for i, try := range []struct{ challenge, signature string }{{good, ""}, {good, pippa.sign(good)}, {text, p.finger.sign(text)}} {
		p.answer(outboundApproversID, 0, "approvers", "", try.challenge, try.signature)
		if signed().Signed != nil || p.row("SELECT problem FROM outbound_result WHERE id = 'approvers'") == "" {
			t.Fatalf("try %d was kept for the sender", i)
		}
	}
	tab := outboundSession(t, p.s, "tab")
	p.answerOn(tab, outboundApproversID, 0, "approvers", "", good, p.finger.sign(good))
	if signed().Signed != nil {
		t.Fatal("a device that does not approve changed who does")
	}
	p.answer(outboundApproversID, 0, "approvers", "", good, p.finger.sign(good))
	var set map[string]any
	if err := json.Unmarshal(signed().Signed, &set); err != nil {
		t.Fatalf("what waits for the Mac: %v", err)
	}
	if set["challenge"] != good || !stepUpVerify(p.finger.public, good, set["signature"].(string)) || set["detail"] != stepUpDetailText(lines) || !equalJSON(set["keys"], p.s.outbound.wanted()) {
		t.Fatalf("what the Mac is handed: %+v", set)
	}
	if got := p.row("SELECT pending FROM outbound_approvers"); !strings.Contains(got, "Signed on Fold. The Mac has it") {
		t.Fatalf("the card after the fingerprint: %q", got)
	}
	// It waits only as long as the signature lives.
	p.now = p.now.Add(2 * time.Minute)
	p.s.outbound.sweep()
	p.settle()
	if got := p.row("SELECT pending FROM outbound_approvers"); got != "" || signed().Signed != nil {
		t.Fatalf("a signed list outlived its signature: %q", got)
	}
	// Signed again, and finished at the Mac: the sender's list is read from
	// the sender, and the change is a notice like any other.
	good = p.challenge(stepUpSignalApprovers, "outbound_approvers", "pk = 1")
	p.answer(outboundApproversID, 0, "approvers", "", good, p.finger.sign(good))
	if signed().Signed == nil || p.signal.count("set-approvers") != 0 {
		t.Fatalf("a list that adds a device: signed %v, handed to the passwordless verb %d times", signed().Signed != nil, p.signal.count("set-approvers"))
	}
	p.signal.keys = both
	if got := p.s.outbound.command(OutboundCommand{Op: "approvers-asked"}); got.Problem != "" {
		t.Fatalf("%+v", got)
	}
	p.settle()
	notice = p.row("SELECT notice FROM outbound_approvers")
	if !strings.Contains(notice, "Now: Fold, Pippa. Before: Fold.") || p.row("SELECT extra || missing || pending FROM outbound_approvers") != "[][]" || signed().Signed != nil {
		t.Fatalf("after the change: %q, %q", notice, card())
	}
	if got := signed(); got.Adds || got.First {
		t.Fatalf("with nothing left to add: %+v", got)
	}
	rev, _ = strconv.Atoi(p.row("SELECT notice_rev FROM outbound_approvers"))
	p.answer(outboundApproversID, rev, "seen", "", "", "")
	if card() != "" {
		t.Fatalf("after the owner saw it: %q", card())
	}

	// The owner removes a device in Jevons. Its key still approves at the
	// sender until the list there is changed, and the card says so.
	p.s.stepup.lock()
	p.s.stepup.device("pippa").stepUpKey = stepUpKey{}
	p.s.stepup.unlock()
	nudge()
	if got := p.row("SELECT extra || ';' || missing FROM outbound_approvers"); got != list(other)+";[]" || topic() == "" {
		t.Fatalf("a removed device that still approves at the sender: %q", got)
	}
	// A sender that does not take this device's fingerprint says so.
	p.signal.answer = map[string]string{"set-approvers": `{"refused":"signature"}`}
	again := p.challenge(stepUpSignalApprovers, "outbound_approvers", "pk = 1")
	p.answer(outboundApproversID, 0, "approvers", "", again, p.finger.sign(again))
	p.settle()
	if got := p.row("SELECT problem FROM outbound_approvers"); !strings.Contains(got, "Nothing was changed: this device's fingerprint does not approve at the Signal sender yet") {
		t.Fatalf("%q", got)
	}
	p.signal.answer = nil
	again = p.challenge(stepUpSignalApprovers, "outbound_approvers", "pk = 1")
	p.answer(outboundApproversID, 0, "approvers", "", again, p.finger.sign(again))
	p.settle()
	// Taking a device away is the one change a fingerprint makes alone.
	if got := p.row("SELECT extra || ';' || problem FROM outbound_approvers"); got != "[];" || len(p.signal.keys) != 1 || p.signal.count("set-approvers") != 2 {
		t.Fatalf("after removing it at the sender: %q, %+v", got, p.signal.keys)
	}

	// Someone installs a key at the Mac that Jevons knows nothing of.
	p.answer(outboundApproversID, func() int { n, _ := strconv.Atoi(p.row("SELECT notice_rev FROM outbound_approvers")); return n }(), "seen", "", "", "")
	p.signal.keys = append(p.signal.keys, OutboundListed{Name: "Laptop", Key: strings.Repeat("ab", 32)})
	p.now = p.now.Add(outboundApproversEvery)
	p.s.outbound.sweep()
	p.settle()
	if got := p.row("SELECT notice || ';' || extra FROM outbound_approvers"); !strings.Contains(got, "Now: Fold, Laptop. Before: Fold.") || !strings.Contains(got, `"name":"Laptop"`) {
		t.Fatalf("a key installed at the Mac: %q", got)
	}
}

// A message is sent only on the sender's record of the person from the last
// day: a day-old one is refused, said, and asked again.
func TestADayOldRecordOfThePersonIsLookedUpAgainBeforeASend(t *testing.T) {
	p := newOutboundPad(t)
	id := p.propose(OutboundCommand{Body: "Hello."})
	p.verify()
	looked := p.signal.count("lookup")
	p.signal.answer = map[string]string{"message": `{"refused":"stale"}`}
	p.send(id)
	p.settle()
	if got := p.row("SELECT status || ':' || problem FROM outbound_message"); !strings.HasPrefix(got, "failed:Nothing was sent: the Mac last asked Signal about this person more than a day ago") {
		t.Fatalf("the message: %q", got)
	}
	if p.signal.count("lookup") != looked+1 {
		t.Fatalf("not asked again: %d lookups", p.signal.count("lookup")-looked)
	}
	p.signal.answer = nil
	p.send(id)
	if p.status(id) != "sent" {
		t.Fatalf("after the new record: %s", p.status(id))
	}
}

// A sender from before approved messages ends with an error and no answer of
// its own, for every verb it does not know. The owner is told it is too old,
// not that it "refused": on the approvers card, and on a message not sent.
func TestASenderTooOldForApprovedMessagesIsSaidToBeTooOld(t *testing.T) {
	old := exec.Command("/bin/sh", "-c", "echo 'only send, drain and audit are available' >&2; exit 2").Run()
	if outboundSenderSilent(old) != true || !strings.Contains(outboundSenderProblem("", old, "Nothing was sent."), "too old for approved messages") {
		t.Fatalf("an old sender: %v, %q", old, outboundSenderProblem("", old, "Nothing was sent."))
	}
	// Killed for taking too long, or not there at all: not that.
	slow := exec.Command("/bin/sh", "-c", "kill -9 $$")
	killed := slow.Run()
	if outboundSenderSilent(killed) || strings.Contains(outboundSenderProblem("", killed, "x"), "too old") ||
		strings.Contains(outboundSenderProblem("", os.ErrNotExist, "x"), "too old") {
		t.Fatalf("a killed or absent sender was called old: %v", killed)
	}

	p := newOutboundPad(t)
	p.signal.fail = map[string]error{"approvers": old}
	p.open()
	p.s.outbound.resume()
	p.settle()
	if got := p.row("SELECT problem FROM outbound_approvers"); !strings.Contains(got, "too old for approved messages") {
		t.Fatalf("the approvers card said %q", got)
	}
}

// Setup that is not finished always has a topic: a sender that never answered
// with a list because it is too old leaves the approvers card and its topic
// on the pad, with the reason, and each device's key one tap away. The owner
// compares keys at the install step, so the card cannot wait for the sender
// to answer first.
func TestAnApproversTopicStandsWhileTheSenderHasNotAnswered(t *testing.T) {
	old := exec.Command("/bin/sh", "-c", "echo 'only send, drain and audit are available' >&2; exit 2").Run()
	{
		name := "too old"
		p := newOutboundPad(t)
		p.blank = true
		p.signal.fail = map[string]error{"approvers": old}
		p.open()
		p.s.outbound.resume()
		p.settle()
		if got := p.row("SELECT problem FROM outbound_approvers"); !strings.Contains(got, "too old for approved messages") {
			t.Fatalf("%s: the approvers card said %q", name, got)
		}
		if got := p.row("SELECT wanted FROM outbound_approvers"); !strings.Contains(got, "Fold") {
			t.Fatalf("%s: the card lists %q, with no device whose key to show", name, got)
		}
		if got := p.row("SELECT topic_id FROM outbound_approvers"); got != outboundTopicPrefix+outboundApproversID {
			t.Fatalf("%s: the card has topic %q", name, got)
		}
		if _, ok := outboundTopics(p.s.outbound.view("fold"))[outboundTopicPrefix+outboundApproversID]; !ok {
			t.Fatalf("%s: no approvers topic while the sender has not answered", name)
		}
	}
	// No sender on the Mac at all (a lab, a machine with no Signal route): nothing is raised.
	{
		p := newOutboundPad(t)
		p.blank = true
		p.signal.fail = map[string]error{"approvers": os.ErrNotExist}
		p.open()
		p.s.outbound.resume()
		p.settle()
		if v := p.s.outbound.view("fold"); v.approvers != nil {
			t.Fatalf("a card for a Mac with no sender: %+v", v.approvers)
		}
	}
	// Before the sender has said anything at all, nothing is raised.
	p := newOutboundPad(t)
	p.blank = true
	p.open()
	if v := p.s.outbound.view("fold"); v.approvers != nil {
		t.Fatalf("a card before the first answer: %+v", v.approvers)
	}
}

// The sender answers before the listening it was asked for is over (it
// could not connect, say): it is not asked again every second. One that
// listened its whole time is asked again at once, as it always was. And a
// batch it calls not valid is no reason to stop watching, as the word of a
// sender too old to take batches is.
func TestAnEarlyAnswerIsNotAskedForAgainAtOnce(t *testing.T) {
	p := newOutboundPad(t)
	p.signal.delivery = "sent"
	id := p.propose(OutboundCommand{Body: "Hello."})
	p.verify()
	sweep := func(after time.Duration) {
		t.Helper()
		p.now = p.now.Add(after)
		p.s.outbound.sweep()
		p.settle()
	}
	delivery := func() string { return p.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft.Delivery }
	p.send(id)
	asked := func() int { return p.signal.count("delivery") }
	if asked() != 1 {
		t.Fatalf("asked %d times when it was sent", asked())
	}
	// Answered at once, 15 s of listening asked for.
	for range 10 {
		sweep(100 * time.Millisecond)
	}
	if asked() != 1 {
		t.Fatalf("asked %d times in a second after an early answer", asked())
	}
	sweep(outboundDeliveryFloor)
	if asked() != 2 {
		t.Fatalf("asked %d times after the floor", asked())
	}
	// It listened the whole 15 s this time: nothing holds the next question.
	p.signal.listens = func(d time.Duration) { p.listened.Add(int64(d)) }
	sweep(outboundDeliveryFloor)
	if asked() != 3 {
		t.Fatalf("asked %d times", asked())
	}
	sweep(time.Millisecond)
	if asked() != 4 {
		t.Fatalf("asked %d times, though the last listened its whole time", asked())
	}
	// A batch it cannot use is not "too old": still watched, asked again
	// after the retry gap, not given up on.
	p.signal.listens = nil
	p.signal.answer = map[string]string{"delivery": `{"refused":"bad_nonces"}`}
	sweep(outboundDeliveryFloor)
	if asked() != 5 || delivery() != "waiting" {
		t.Fatalf("after a batch it refused: asked %d times, delivery %q", asked(), delivery())
	}
	sweep(outboundDeliveryRetry)
	if asked() != 6 || delivery() != "waiting" {
		t.Fatalf("a while later: asked %d times, delivery %q", asked(), delivery())
	}
	// A sender from before batches says malformed: that one cannot say.
	p.signal.answer = map[string]string{"delivery": `{"refused":"malformed"}`}
	sweep(outboundDeliveryRetry)
	if delivery() != "" {
		t.Fatalf("a sender too old to take batches: delivery %q", delivery())
	}
}
