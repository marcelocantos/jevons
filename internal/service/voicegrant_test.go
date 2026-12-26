// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/marcelocantos/jevons/internal/voice"
)

// A grantRig is a service with both voice providers and one paired pad, for
// what a pad is lent and what is charged for what it asks.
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

// uncap lets the next speech through: past the pace, and not in a minute Google capped.
func (r *grantRig) uncap() {
	r.advance(time.Hour)
	r.s.voice.mu.Lock()
	r.s.voice.cappedUntil = time.Time{}
	r.s.voice.mu.Unlock()
}

const blue = "The square is blue."

// speak has the pad ask for a clip by its path, as a request row does, and
// waits for Google's answer.
func speak(l *session, path string, body func(*action)) (int, any) {
	a := action{Method: "POST", Path: path}
	body(&a)
	l.mu.Lock()
	ask, status, result := l.speech(&a)
	l.mu.Unlock()
	if ask == nil {
		return status, result
	}
	return ask()
}

func (r *grantRig) speak(path string, body func(*action)) (int, any) {
	r.t.Helper()
	return speak(r.l, path, body)
}

func (r *grantRig) setMessages(m ...record) {
	r.l.mu.Lock()
	r.l.messages = m
	r.l.mu.Unlock()
}

// No request a pad can make has the service's own keys in its answer: Google
// has no short-lived credential to lend, so there is no speech credential, and
// a bundle that still asks for one is told so in the words its host takes as
// "not offered", whatever else it names. Nothing is charged for asking.
func TestThereIsNoSpeechCredential(t *testing.T) {
	logged := captureLog(t)
	r := newGrantRig(t)
	r.setMessages(record{"from": "agent", "id": "m1", "text": "The square is blue."})
	for _, body := range []string{
		`{"kind":"speech"}`,
		`{"kind":"speech","sample":true,"voice":"` + r.chosen + `","grant":"g1"}`,
		`{"kind":"speech","thread":"` + r.s.config.Thread + `","message":"m1"}`,
	} {
		if got := string(r.c.call("POST", "voice/credential", []byte(body), 404)); strings.Contains(got, serviceGoogle) {
			t.Fatal("the service's Google key is in an answer to a pad")
		}
	}
	if r.charged() != 0 {
		t.Fatalf("%d characters charged for speech nobody was asked for", r.charged())
	}
	if strings.Contains(logged.String(), serviceGoogle) {
		t.Fatal("the service's Google key is in the log")
	}
}

// Whatever makes a grant, one with no end, one that stays good for long, and
// one with a key of the service's own in it stay on the Mac, the seconds held
// for it are given back, and the pad is told so that it relays.
func TestAGrantWithNoEndStaysOnTheMac(t *testing.T) {
	good := voice.Grant{Provider: "soniox", URL: "wss://stt-rt.soniox.com/x", Header: map[string]string{"Authorization": "Bearer " + tempSoniox}, Body: "{}"}
	for name, spoil := range map[string]func(*voice.Grant){
		"no end":            func(g *voice.Grant) { g.Expires = time.Time{} },
		"good for a day":    func(g *voice.Grant) { g.Expires = time.Now().Add(24 * time.Hour) },
		"the Soniox key":    func(g *voice.Grant) { g.Header = map[string]string{"Authorization": "Bearer " + serviceSoniox} },
		"the Google key":    func(g *voice.Grant) { g.Header = map[string]string{"X-Goog-Api-Key": serviceGoogle} },
		"a key in the body": func(g *voice.Grant) { g.Body = `{"api_key":"` + serviceSoniox + `"}` },
	} {
		t.Run(name, func(t *testing.T) {
			logged := captureLog(t)
			r := newGrantRig(t)
			g := good
			g.Expires = time.Now().Add(voice.GrantOpenWindow)
			spoil(&g)
			r.s.granter = granterFunc(func() voice.Grant { return g })
			got := string(r.c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"d1"}`), 500))
			for _, key := range []string{serviceSoniox, serviceGoogle, tempSoniox} {
				if strings.Contains(got, key) || strings.Contains(logged.String(), key) {
					t.Fatal("a key left the Mac or was logged")
				}
			}
			if !strings.Contains(got, unlendable) {
				t.Fatalf("the pad was told %q", got)
			}
			u, err := r.s.usageAt(time.Now())
			if err != nil || len(u.Grants) != 0 || u.Samples != 0 {
				t.Fatalf("the seconds held for it stand: %+v %v", u, err)
			}
		})
	}
}

// Soniox answering with a key and no end: the key is not used, the pad is told in words it shows
// (not quietly) so that it relays, and the seconds held for it are given back.
func TestASonioxKeyWithNoEndStaysOnTheMac(t *testing.T) {
	logged := captureLog(t)
	r := newGrantRig(t)
	soniox := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sendJSON(w, record{"api_key": tempSoniox})
	}))
	defer soniox.Close()
	r.s.granter = voice.SonioxAt("ws"+strings.TrimPrefix(soniox.URL, "http"), soniox.URL)
	got := string(r.c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"d1"}`), 502))
	if !strings.Contains(got, "without saying when it ends") || strings.Contains(got, "quiet") {
		t.Fatalf("the pad was told %q", got)
	}
	if strings.Contains(got+logged.String(), tempSoniox) || !strings.Contains(logged.String(), "without saying when it ends") {
		t.Fatal("the key was told or logged, or the refusal was not")
	}
	if u, err := r.s.usageAt(time.Now()); err != nil || len(u.Grants) != 0 {
		t.Fatalf("the seconds held for it stand: %+v %v", u, err)
	}
}

type granterFunc func() voice.Grant

func (f granterFunc) Grant(context.Context, string, *voice.GrantArgs) (voice.Grant, error) {
	return f(), nil
}

// Google takes seconds to make a clip, and every spoken reply now comes this
// way: the pad's own facts and its conversation go on meanwhile, a row read
// again asks Google no second time, and the answer reaches the pad when it is
// there.
func TestAClipBeingMadeHoldsNothingElse(t *testing.T) {
	r := newGrantRig(t)
	r.setMessages(record{"from": "agent", "id": "m1", "text": "The square is blue."})
	making, made := make(chan struct{}, 4), make(chan struct{})
	r.s.speaker = speakerFunc(func() error { making <- struct{}{}; <-made; return nil })
	r.dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('lab','request/clip',?,1)",
		`{"method":"POST","path":"/v1/speech","body":{"thread":"`+r.s.config.Thread+`","message":"m1"}}`)
	r.c.sync("device", r.dev)
	<-making
	// Google has not answered: another fact of the pad's is taken, and the
	// clip's row, read again with it, starts nothing.
	r.dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('lab','request/other',?,2)", `{"method":"POST","path":"/v1/none"}`)
	r.c.sync("device", r.dev)
	acks := func() string {
		r.l.mu.Lock()
		defer r.l.mu.Unlock()
		return r.l.chat.scalar(t, "SELECT coalesce(group_concat(id||' '||status,', '),'') FROM (SELECT id,status FROM ack ORDER BY id)")
	}
	if got := acks(); got != "other 404" {
		t.Fatalf("answered while a clip was made: %q", got)
	}
	// The answer wakes the pad's held read of the conversation (chatWatch).
	woken := make(chan struct{}, 1)
	r.l.mu.Lock()
	r.l.chat.watch.waiting = woken
	r.l.mu.Unlock()
	close(made)
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	select {
	case <-woken:
	case <-ctx.Done():
		t.Fatalf("the clip was not answered: %q", acks())
	}
	if got := acks(); got != "clip 200, other 404" {
		t.Fatalf("woken with %q", got)
	}
	if len(making) != 0 || r.charged() != utf8.RuneCountInString("The square is blue.") {
		t.Fatalf("asked %d more times, %d characters charged", len(making), r.charged())
	}
}

// A pad that asks for replies in a loop is paced, and Google is not asked: it
// bills for each. The pad is told in words it shows, not that the reply is
// not to be read.
func TestRepliesAskedForInALoopArePaced(t *testing.T) {
	r := newGrantRig(t)
	r.setMessages(record{"from": "agent", "id": "m1", "text": "The square is blue."})
	ask := func() (int, any) {
		return r.speak("/v1/speech", func(a *action) { a.Body.Thread, a.Body.Message = r.s.config.Thread, "m1" })
	}
	n := int(paces["speech"].burst)
	for i := range n {
		if status, result := ask(); status != 200 {
			t.Fatalf("reply %d: %d %v", i, status, result)
		}
	}
	charged := r.charged()
	status, result := ask()
	if why, _ := result.(record); status != 503 || why["reason"] == nil || r.charged() != charged {
		t.Fatalf("one too many: %d %v, %d charged, want %d", status, result, r.charged(), charged)
	}
	r.uncap()
	if status, _ := ask(); status != 200 {
		t.Fatalf("after a wait: %d", status)
	}
}

// A refund takes the reply it was for out of the unanswered count, and the
// sign says the latest reply that stands, not the one given back.
func TestARefundLeavesTheSignsLatestAsTheLatestThatStands(t *testing.T) {
	s := recognitionServer(t)
	setSpeechKey(s, serviceGoogle)
	stepVoiceClock(s)
	var charges []*speechCharge
	const replies = runawayUnanswered + 3
	for i := range replies {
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
	stepVoiceClock(s)
	charge := func() *speechCharge {
		t.Helper()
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
	s.ownerTurn()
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
