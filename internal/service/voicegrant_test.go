// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/marcelocantos/jevons/internal/voice"
)

// A direct speech grant is settled by its own id, the name the pad gave the
// fetch, and never by the voice and words it was for: the pad's report and
// its relayed retry name the grant, so grants of the same words coexist, and
// a voice change or an edited paragraph between the grant and the report
// does not lose it.
type grantRig struct {
	t       *testing.T
	s       *Server
	c       *client
	l       *session
	dev     *link
	advance func(time.Duration)
	chosen  string
}

func newGrantRig(t *testing.T) *grantRig {
	t.Helper()
	s := recognitionServer(t)
	setSpeechKey(s, serviceGoogle)
	c, l, dev := pairedClient(t, s)
	r := &grantRig{t: t, s: s, c: c, l: l, dev: dev, advance: paceClock(s), chosen: voice.Google{}.DefaultVoice()}
	s.speaker = speakerFunc(func() error { return nil })
	return r
}

// charged is the month's Google characters.
func (r *grantRig) charged() int {
	r.t.Helper()
	u, err := r.s.usageAt(time.Now())
	if err != nil {
		r.t.Fatal(err)
	}
	return u.Characters
}

// uncap lets the next grant through: past the pace, and not in a minute Google capped.
func (r *grantRig) uncap() {
	r.advance(time.Hour)
	r.s.voice.mu.Lock()
	r.s.voice.cappedUntil = time.Time{}
	r.s.voice.mu.Unlock()
}

// sample grants the voice sample in direct to the device as grant id.
func (r *grantRig) sample(id string) {
	r.t.Helper()
	r.uncap()
	r.c.call("POST", "voice/credential", []byte(`{"kind":"speech","sample":true,"voice":"`+r.chosen+`","grant":"`+id+`"}`), 200)
}

// reply grants the reply message of the thread to the device as grant id.
func (r *grantRig) reply(message, id string) {
	r.t.Helper()
	r.uncap()
	r.c.call("POST", "voice/credential", []byte(`{"kind":"speech","thread":"`+r.s.config.Thread+`","message":"`+message+`","grant":"`+id+`"}`), 200)
}

func (r *grantRig) perform(path string, body func(*action)) (int, any) {
	r.t.Helper()
	var a action
	a.Method, a.Path = "POST", path
	body(&a)
	r.l.mu.Lock()
	status, result, err := r.l.perform(a)
	r.l.mu.Unlock()
	if err != nil {
		r.t.Fatal(err)
	}
	return status, result
}

// fetch is a pad's speech_fetch row that names no grant, as the service settles it.
func (r *grantRig) fetch(f speechFetch) {
	r.t.Helper()
	if f.at == 0 {
		f.at = time.Now().UnixMilli()
	}
	r.l.mu.Lock()
	r.l.settleUnnamedFetch(r.s, r.l.user.dev.ID, f)
	r.l.mu.Unlock()
}

// report is the pad's account of grant id's fetch.
func (r *grantRig) report(id, outcome string, code int) {
	r.t.Helper()
	r.s.grants.reportSpeech(r.l.user.dev.ID, id, outcome != "failed", code)
}

// relay is the pad's relayed retry of grant id, for message m1 of the thread.
func (r *grantRig) relay(id string) int {
	r.t.Helper()
	status, _ := r.perform("/v1/speech", func(a *action) { a.Body.Thread, a.Body.Message, a.Body.Grant = r.s.config.Thread, "m1", id })
	return status
}

// pending is how many direct grants wait for their report.
func (r *grantRig) pending() int {
	r.s.grants.mu.Lock()
	defer r.s.grants.mu.Unlock()
	return len(r.s.grants.spoken)
}

func (r *grantRig) setMessages(m ...record) {
	r.l.mu.Lock()
	r.l.messages = m
	r.l.mu.Unlock()
}

func (r *grantRig) setVoice(v string) {
	r.l.mu.Lock()
	r.l.voice["voice"] = v
	r.l.mu.Unlock()
}

// Two grants of the same words (a sample tapped twice, two replies with the
// same paragraph) are two pending charges, each settled by its own grant's
// report, in whatever order the reports come.
func TestTwoGrantsOfTheSameWordsAreSettledEachByItsOwnReport(t *testing.T) {
	n := utf8.RuneCountInString(voice.SampleText)
	for _, inOrder := range []bool{true, false} {
		name := "out of order"
		if inOrder {
			name = "in order"
		}
		t.Run(name, func(t *testing.T) {
			r := newGrantRig(t)
			r.sample("a")
			r.sample("b")
			if r.pending() != 2 || r.charged() != 2*n {
				t.Fatalf("two grants of the same words: %d pending, %d charged, want 2 and %d", r.pending(), r.charged(), 2*n)
			}
			if inOrder {
				r.report("a", "made", 0)
				if r.pending() != 1 || r.charged() != 2*n {
					t.Fatalf("grant a made: %d pending, %d charged, want 1 and %d", r.pending(), r.charged(), 2*n)
				}
				r.report("b", "failed", 429)
			} else {
				r.report("b", "failed", 429)
				if r.pending() != 1 || r.charged() != n {
					t.Fatalf("grant b failed first: %d pending, %d charged, want 1 and %d", r.pending(), r.charged(), n)
				}
				r.report("a", "made", 0)
			}
			// a's clip was made and b's was refused with 429, whichever was reported first.
			if r.pending() != 0 || r.charged() != n {
				t.Fatalf("both reported: %d pending, %d charged, want 0 and %d", r.pending(), r.charged(), n)
			}
			if r.s.speechCappedWords(time.Now()) == "" {
				t.Fatal("the second fetch's 429 never reached noteSpeechFailure")
			}
		})
	}
}

// The reply's own grant is settled by its report after the voice has been
// changed and the paragraph edited, and after the message is gone: the
// report names the grant and the Mac reads nothing else of it.
func TestAReportSettlesItsGrantAfterTheVoiceAndTheParagraphChange(t *testing.T) {
	r := newGrantRig(t)
	r.setMessages(record{"from": "agent", "id": "m1", "text": "The square is blue.\n\nMore."})
	r.reply("m1", "r1")
	n := utf8.RuneCountInString("The square is blue.")
	if r.charged() != n {
		t.Fatalf("the grant charged %d, want %d", r.charged(), n)
	}
	r.setVoice("en-AU-Chirp3-HD-Leda")
	r.setMessages(record{"from": "agent", "id": "m1", "text": "The square is now red and quite large.\n\nMore."})
	r.report("r1", "failed", 500)
	if r.pending() != 0 || r.charged() != 0 {
		t.Fatalf("a report after a voice change and an edit: %d pending, %d charged, want none", r.pending(), r.charged())
	}
	// A reply no longer in the conversation: its report is answered, and settles its grant.
	r.setMessages(record{"from": "agent", "id": "m1", "text": "The square is blue.\n\nMore."})
	r.reply("m1", "r2")
	r.setMessages()
	r.report("r2", "made", 0)
	if r.pending() != 0 {
		t.Fatal("a report for a reply no longer in the conversation left its grant pending")
	}
}

// The relay of a grant takes over that grant's charge, whatever the voice
// has become: the speech is charged once.
func TestARelayTakesOverItsGrantAfterTheVoiceChanges(t *testing.T) {
	r := newGrantRig(t)
	r.setMessages(record{"from": "agent", "id": "m1", "text": "The square is blue."})
	r.reply("m1", "r1")
	n := utf8.RuneCountInString("The square is blue.")
	r.setVoice("en-AU-Chirp3-HD-Leda")
	if r.relay("r1") != 200 || r.charged() != n || r.pending() != 0 {
		t.Fatalf("a relay after a voice change: %d charged, %d pending, want %d and none", r.charged(), r.pending(), n)
	}
	// The pad's report, after the relay, changes nothing.
	r.report("r1", "failed", 0)
	if r.charged() != n {
		t.Fatalf("the report after the relay undid its charge: %d", r.charged())
	}
	// A relay naming no grant (the pad made no direct try) is charged as asked.
	if r.relay("") != 200 || r.charged() != 2*n {
		t.Fatalf("a relay with no grant charged %d, want %d", r.charged(), 2*n)
	}
}

// A paragraph edited between the grant and its relay is charged for the words
// the relay speaks, not the words the grant was for.
func TestARelayOfAnEditedParagraphIsChargedForWhatItSpeaks(t *testing.T) {
	r := newGrantRig(t)
	r.setMessages(record{"from": "agent", "id": "m1", "text": "The square is blue."})
	r.reply("m1", "r1")
	edited := "The square is now red and quite large."
	r.setMessages(record{"from": "agent", "id": "m1", "text": edited})
	if r.relay("r1") != 200 {
		t.Fatal("the relay was refused")
	}
	if want := utf8.RuneCountInString(edited); r.charged() != want || r.pending() != 0 {
		t.Fatalf("an edited paragraph: %d charged, %d pending, want %d and none", r.charged(), r.pending(), want)
	}
	if u, _ := r.s.usageAt(time.Now()); u.Unanswered != 1 {
		t.Fatalf("the grant's reply was counted again: %d unanswered", u.Unanswered)
	}
}

// A grant is its device's: another device's report or relay names a grant
// it does not have.
func TestAGrantIsSettledOnlyByItsOwnDevice(t *testing.T) {
	r := newGrantRig(t)
	r.sample("a")
	n := r.charged()
	r.s.grants.reportSpeech("another-device", "a", false, 0)
	if r.s.grants.claim("another-device", "a") != nil || r.charged() != n || r.pending() != 1 {
		t.Fatalf("another device settled the grant: %d charged, %d pending", r.charged(), r.pending())
	}
}

// pendingUnnamed is how many devices have a direct grant with no name waiting
// for a nameless report or relay.
func (r *grantRig) pendingUnnamed() int {
	r.s.grants.mu.Lock()
	defer r.s.grants.mu.Unlock()
	return len(r.s.grants.unnamed)
}

// reportBare is a host built before the grant name: its pad's report names
// no grant, only the words it fetched (message m1 of the thread, or the
// sample).
func (r *grantRig) reportBare(sample bool, outcome string, code int) {
	r.t.Helper()
	f := speechFetch{sample: sample, voice: r.chosen, made: outcome != "failed", code: code}
	if !sample {
		f.thread, f.message = r.s.config.Thread, "m1"
	}
	r.fetch(f)
}

const blue = "The square is blue."

// A host built before the grant name sends none, and its pad (which gives the
// name only to a host that passes it on) sends none in the report or the relay.
// The grant is kept in the device's unnamed slot and settled by those. The
// direct fetch failing and the relay standing in is charged once, and the
// report of the failed fetch that comes before or after it changes nothing
// more.
func TestAGrantWithNoNameIsSettledByANamelessRelay(t *testing.T) {
	r := newGrantRig(t)
	r.setMessages(record{"from": "agent", "id": "m1", "text": blue})
	n := utf8.RuneCountInString(blue)
	r.reply("m1", "")
	if r.pending() != 0 || r.pendingUnnamed() != 1 || r.charged() != n {
		t.Fatalf("a grant with no name: %d named, %d unnamed pending, %d charged, want 0, 1 and %d", r.pending(), r.pendingUnnamed(), r.charged(), n)
	}
	// The direct fetch failed: the pad reports it and the relay speaks the reply.
	r.reportBare(false, "failed", 0)
	if r.pendingUnnamed() != 0 || r.charged() != 0 {
		t.Fatalf("the report of the failed fetch: %d pending, %d charged, want none", r.pendingUnnamed(), r.charged())
	}
	if r.relay("") != 200 || r.charged() != n {
		t.Fatalf("the relay after the report charged %d, want %d", r.charged(), n)
	}
	// The other order (the relay stands in before the report is heard): one charge, and the
	// report after it changes nothing.
	r.reply("m1", "")
	if r.charged() != 2*n {
		t.Fatalf("the second grant charged %d, want %d", r.charged(), 2*n)
	}
	if r.relay("") != 200 || r.charged() != 2*n || r.pendingUnnamed() != 0 {
		t.Fatalf("the relay of a grant with no name charged %d with %d pending, want %d and none: the reply was charged twice", r.charged(), r.pendingUnnamed(), 2*n)
	}
	r.reportBare(false, "failed", 0)
	if r.charged() != 2*n {
		t.Fatalf("the report after the relay undid its charge: %d", r.charged())
	}
	if u, _ := r.s.usageAt(time.Now()); u.Unanswered != 2 {
		t.Fatalf("a relay of a grant with no name counted its reply again: %d unanswered, want 2", u.Unanswered)
	}
}

// The report of a grant with no name settles it by what Google did, as the
// report of a named one does.
func TestAGrantWithNoNameIsSettledByANamelessReport(t *testing.T) {
	r := newGrantRig(t)
	n := utf8.RuneCountInString(voice.SampleText)
	r.sample("")
	r.reportBare(true, "made", 0)
	if r.pendingUnnamed() != 0 || r.charged() != n {
		t.Fatalf("a made fetch: %d pending, %d charged, want none and %d", r.pendingUnnamed(), r.charged(), n)
	}
	r.sample("")
	r.reportBare(true, "failed", 429)
	if r.pendingUnnamed() != 0 || r.charged() != n {
		t.Fatalf("a refused fetch: %d pending, %d charged, want none and %d", r.pendingUnnamed(), r.charged(), n)
	}
	if r.s.speechCappedWords(time.Now()) == "" {
		t.Fatal("the 429 never reached noteSpeechFailure")
	}
}

// A report or a relay that names a grant never settles the unnamed one, whether
// the name is unknown or not: a grant is settled by its name or, if it has
// none, by a message that names none.
func TestANamedReportOrRelayNeverTakesTheUnnamedGrant(t *testing.T) {
	r := newGrantRig(t)
	r.setMessages(record{"from": "agent", "id": "m1", "text": blue})
	n := utf8.RuneCountInString(blue)
	r.reply("m1", "")
	r.report("gone", "failed", 500)
	if r.pendingUnnamed() != 1 || r.charged() != n {
		t.Fatalf("a named report took the unnamed grant: %d pending, %d charged, want 1 and %d", r.pendingUnnamed(), r.charged(), n)
	}
	// A relay naming a grant the Mac does not have (it was kept, or the Mac restarted) is
	// charged as asked, and leaves the unnamed grant for its own report.
	if r.relay("gone") != 200 || r.pendingUnnamed() != 1 || r.charged() != 2*n {
		t.Fatalf("a named relay: %d unnamed pending, %d charged, want 1 and %d", r.pendingUnnamed(), r.charged(), 2*n)
	}
	r.reportBare(false, "failed", 0)
	if r.pendingUnnamed() != 0 || r.charged() != n {
		t.Fatalf("the nameless report: %d pending, %d charged, want none and %d", r.pendingUnnamed(), r.charged(), n)
	}
}

// A device that has an old host's grant and a new host's side by side
// (the same device, a host updated between two replies) keeps each settled by
// its own kind of message.
func TestAnUnnamedAndANamedGrantAreSettledEachByItsOwnKind(t *testing.T) {
	r := newGrantRig(t)
	r.setMessages(record{"from": "agent", "id": "m1", "text": blue})
	n := utf8.RuneCountInString(blue)
	r.reply("m1", "")
	r.reply("m1", "g1")
	if r.pending() != 1 || r.pendingUnnamed() != 1 || r.charged() != 2*n {
		t.Fatalf("one of each: %d named, %d unnamed, %d charged, want 1, 1 and %d", r.pending(), r.pendingUnnamed(), r.charged(), 2*n)
	}
	r.reportBare(false, "failed", 0)
	if r.pending() != 1 || r.pendingUnnamed() != 0 || r.charged() != n {
		t.Fatalf("the nameless report: %d named, %d unnamed, %d charged, want 1, 0 and %d", r.pending(), r.pendingUnnamed(), r.charged(), n)
	}
	r.report("g1", "failed", 0)
	if r.pending() != 0 || r.charged() != 0 {
		t.Fatalf("the named report: %d named, %d charged, want none", r.pending(), r.charged())
	}
}

// The unnamed grant is its device's; a nameless relay or report of other words is not
// that grant's retry or account: the superseded fetch of an earlier utterance does not
// refund the grant that replaced it.
func TestTheUnnamedGrantIsSettledOnlyByItsOwnDeviceAndWords(t *testing.T) {
	r := newGrantRig(t)
	r.setMessages(record{"from": "agent", "id": "m1", "text": blue}, record{"from": "agent", "id": "m2", "text": "The square is now red and quite large."})
	n := utf8.RuneCountInString(blue)
	r.reply("m1", "")
	r.s.grants.reportUnnamed("another-device", n, false, 0, time.Now().UnixMilli())
	if r.s.grants.claimUnnamed("another-device", n) != nil || r.pendingUnnamed() != 1 || r.charged() != n {
		t.Fatalf("another device settled the grant: %d pending, %d charged", r.pendingUnnamed(), r.charged())
	}
	// A report of words of another length (m2's), as a superseded fetch's would be.
	if r.fetch(speechFetch{thread: r.s.config.Thread, message: "m2"}); r.pendingUnnamed() != 1 || r.charged() != n {
		t.Fatalf("the report of other words settled the grant: %d pending, %d charged", r.pendingUnnamed(), r.charged())
	}
	// A relay of other words is charged as asked and leaves the grant for its own report.
	if status, _ := r.perform("/v1/speech", func(a *action) { a.Body.Thread, a.Body.Message = r.s.config.Thread, "m2" }); status != 200 ||
		r.pendingUnnamed() != 1 || r.charged() != n+utf8.RuneCountInString("The square is now red and quite large.") {
		t.Fatalf("a relay of other words: %d pending, %d charged", r.pendingUnnamed(), r.charged())
	}
}

// A second grant with no name before the first was settled takes the slot, and the
// first is taken to have been made.
func TestASecondUnnamedGrantKeepsTheFirst(t *testing.T) {
	r := newGrantRig(t)
	n := utf8.RuneCountInString(voice.SampleText)
	r.sample("")
	r.sample("")
	if r.pendingUnnamed() != 1 || r.charged() != 2*n {
		t.Fatalf("two grants with no name: %d pending, %d charged, want 1 and %d", r.pendingUnnamed(), r.charged(), 2*n)
	}
}

// A charge nobody settled in spokenFor is kept, whichever slot it is in.
func TestAnUnnamedGrantNobodySettledIsKept(t *testing.T) {
	r := newGrantRig(t)
	n := utf8.RuneCountInString(voice.SampleText)
	r.sample("")
	r.s.grants.mu.Lock()
	for d, p := range r.s.grants.unnamed {
		p.at = time.Now().Add(-spokenFor - time.Minute)
		r.s.grants.unnamed[d] = p
	}
	r.s.grants.mu.Unlock()
	r.s.grants.pend("another-device", "x", &speechCharge{s: r.s, characters: 0})
	if r.pendingUnnamed() != 0 || r.charged() != n {
		t.Fatalf("an unreported grant: %d pending, %d charged, want none and %d", r.pendingUnnamed(), r.charged(), n)
	}
	r.reportBare(true, "failed", 0)
	if r.charged() != n {
		t.Fatalf("a report after the grant was kept gave it back: %d", r.charged())
	}
}

// A name that cannot be one is refused before anything is charged: the pad would report on a
// grant the Mac never kept.
func TestAnUnusableGrantNameIsRefused(t *testing.T) {
	r := newGrantRig(t)
	r.uncap()
	r.c.call("POST", "voice/credential", []byte(`{"kind":"speech","sample":true,"voice":"`+r.chosen+`","grant":"has a space"}`), 400)
	if r.charged() != 0 || r.pending() != 0 || r.pendingUnnamed() != 0 {
		t.Fatalf("a refused name left %d charged, %d and %d pending", r.charged(), r.pending(), r.pendingUnnamed())
	}
	var g voice.Grant
	if err := json.Unmarshal(r.c.call("POST", "voice/credential", []byte(`{"kind":"speech","sample":true,"voice":"`+r.chosen+`"}`), 200), &g); err != nil {
		t.Fatal(err)
	}
	if g.ID != "" {
		t.Fatalf("a grant with no name was given one: %q", g.ID)
	}
}

// A refund takes the reply it was for out of the unanswered count, and the
// sign says the latest reply that stands, not the one given back.
func TestARefundLeavesTheSignsLatestAsTheLatestThatStands(t *testing.T) {
	s := recognitionServer(t)
	setSpeechKey(s, serviceGoogle)
	var charges []*speechCharge
	const replies = runawayUnanswered + 3
	for i := range replies {
		time.Sleep(2 * time.Millisecond) // each reply is counted at a time of its own
		c, status, why := s.chargeSpeech(&speechAsk{Device: "d", Words: words(10), Reply: true})
		if c == nil {
			t.Fatalf("reply %d refused: %d %s", i, status, why)
		}
		charges = append(charges, c)
	}
	sign := func() runawaySign {
		t.Helper()
		u, err := s.usageAt(time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return u.Signs["unanswered"]
	}
	if got := sign(); got.Count != replies || got.Latest.UnixMilli() != charges[replies-1].at {
		t.Fatalf("the sign before any refund: %+v", got)
	}
	// An earlier reply given back: the latest is still the last.
	charges[replies-2].settle(errNotAsked)
	if got := sign(); got.Count != replies-1 || got.Latest.UnixMilli() != charges[replies-1].at {
		t.Fatalf("an earlier reply refunded: %+v, want the last still the latest", got)
	}
	// The latest given back: the latest that stands is the one before the reply already given back.
	charges[replies-1].settle(errNotAsked)
	if got := sign(); got.Count != replies-2 || got.Latest.UnixMilli() != charges[replies-3].at {
		t.Fatalf("the latest refunded: count %d, latest %d, want %d and %d", got.Count, got.Latest.UnixMilli(), replies-2, charges[replies-3].at)
	}
}

// A refund of a reply counted at a time the book no longer keeps leaves the other
// replies alone: it is never taken for the latest.
func TestARefundOfAReplyWhoseTimeIsGoneTakesNoOtherRepliesTime(t *testing.T) {
	// Cleared by the owner's turn: the reply counted before it is not in the count now standing.
	u := usage{Unanswered: 2, AnsweredAt: 5000, SpokeAt: []int64{6000, 7000}}
	unnoteSpoken(&u, 4000)
	if u.Unanswered != 2 || len(u.SpokeAt) != 2 || u.SpokeAt[1] != 7000 {
		t.Fatalf("a refund of a reply before the owner's turn: %d unanswered, times %v, want the count and times left alone", u.Unanswered, u.SpokeAt)
	}
	// Trimmed past spokeKept: still counted, but not the latest.
	u = usage{Unanswered: spokeKept + 4, AnsweredAt: 1000}
	for i := range spokeKept {
		u.SpokeAt = append(u.SpokeAt, int64(5000+i))
	}
	unnoteSpoken(&u, 2000)
	if u.Unanswered != spokeKept+3 || len(u.SpokeAt) != spokeKept || u.SpokeAt[spokeKept-1] != int64(5000+spokeKept-1) {
		t.Fatalf("a refund of a trimmed reply: %d unanswered, %d times, last %d, want the count one less and the times kept", u.Unanswered, len(u.SpokeAt), u.SpokeAt[len(u.SpokeAt)-1])
	}
	// Not known (at zero): the latest, as a refund by characters alone has it.
	unnoteSpoken(&u, 0)
	if len(u.SpokeAt) != spokeKept-1 || u.SpokeAt[len(u.SpokeAt)-1] != int64(5000+spokeKept-2) {
		t.Fatalf("a refund with no time: %v, want the latest gone", u.SpokeAt)
	}
}

// The same through the book: the sign's latest after a refund of a reply cleared by a new
// owner message, and after one trimmed away, is the latest reply that stands.
func TestASignKeepsItsLatestWhenARefundedRepliesTimeIsGone(t *testing.T) {
	s := recognitionServer(t)
	setSpeechKey(s, serviceGoogle)
	charge := func() *speechCharge {
		t.Helper()
		time.Sleep(2 * time.Millisecond)
		c, status, why := s.chargeSpeech(&speechAsk{Device: "d", Words: words(10), Reply: true})
		if c == nil {
			t.Fatalf("refused: %d %s", status, why)
		}
		return c
	}
	sign := func() (int, int64) {
		t.Helper()
		u, err := s.usageAt(time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return u.Unanswered, u.Signs["unanswered"].Latest.UnixMilli()
	}
	// Cleared: a reply of one turn is given back after the owner spoke and another reply was counted.
	old := charge()
	time.Sleep(2 * time.Millisecond)
	s.ownerTurn()
	time.Sleep(2 * time.Millisecond)
	var last *speechCharge
	for range runawayUnanswered + 1 {
		last = charge()
	}
	if n, latest := sign(); n != runawayUnanswered+1 || latest != last.at {
		t.Fatalf("before the refund: %d unanswered, latest %d, want %d and %d", n, latest, runawayUnanswered+1, last.at)
	}
	old.settle(errNotAsked)
	if n, latest := sign(); n != runawayUnanswered+1 || latest != last.at {
		t.Fatalf("a refund of a reply cleared by the owner's turn: %d unanswered, latest %d, want %d and %d", n, latest, runawayUnanswered+1, last.at)
	}
	// Trimmed: more replies than spokeKept, then the oldest given back: the latest stays.
	var all []*speechCharge
	for range spokeKept + 2 {
		all = append(all, charge())
	}
	latest := all[len(all)-1]
	all[0].settle(errNotAsked)
	if _, got := sign(); got != latest.at {
		t.Fatalf("a refund of a reply whose time was trimmed: latest %d, want %d", got, latest.at)
	}
}
