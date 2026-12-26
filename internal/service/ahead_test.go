// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/voice"
)

// slowGranter holds the first grants until need callers are inside Grant,
// so two grants asked for at once overlap, then answers at once. The
// product cancels Grant after 4 s, which is the only bound: a missing
// caller fails the call instead of a sleep deciding the overlap.
type slowGranter struct {
	fakeGranter
	fail     bool
	need     int
	mu       sync.Mutex
	inside   int
	together chan struct{}
}

func (g *slowGranter) Grant(ctx context.Context, key string, args *voice.GrantArgs) (voice.Grant, error) {
	g.mu.Lock()
	ch := g.together
	if ch != nil {
		g.inside++
		if g.inside >= g.need {
			close(ch)
			g.together = nil
		}
		g.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return voice.Grant{}, ctx.Err()
		}
	} else {
		g.mu.Unlock()
	}
	if g.fail {
		return voice.Grant{}, errors.New("Soniox refused the key request (500)")
	}
	return g.fakeGranter.Grant(ctx, key, args)
}

func grantOf(t *testing.T, raw []byte) voice.Grant {
	t.Helper()
	var g voice.Grant
	if json.Unmarshal(raw, &g) != nil || g.ID == "" {
		t.Fatalf("unreadable grant: %s", raw)
	}
	return g
}

// ageKeys makes every key handed over d older, as if that time had passed.
func ageKeys(t *testing.T, s *Server, d time.Duration) {
	t.Helper()
	s.meter.Lock()
	defer s.meter.Unlock()
	u, err := s.usageAt(time.Now())
	if err == nil {
		for id, k := range u.Keys {
			k.At = k.At.Add(-d)
			u.Keys[id] = k
		}
		err = save(s.usagePath(), u)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// captureLog sends the log to a buffer for the rest of the test.
func captureLog(t *testing.T) *syncBuffer {
	t.Helper()
	b := &syncBuffer{}
	log.SetOutput(b)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return b
}

// A key made ahead of the tap stays on the Mac: the note that dictation is
// likely answers nothing a thief could use, the warm key goes only to a
// tap, once, with a start message made at the tap, and a stale one is not
// handed over.
func TestWarmKeysStayOnTheMac(t *testing.T) {
	logged := captureLog(t)
	s := recognitionServer(t)
	f := &fakeGranter{}
	s.granter = f
	c, l, _ := pairedClient(t, s)
	if body := c.call("POST", "voice/credential", []byte(`{"kind":"recognition"}`), 204); len(body) != 0 || f.calls() != 1 {
		t.Fatalf("the note answered %q with %d keys made", body, f.calls())
	}
	// A second note straight after makes no second key.
	c.call("POST", "voice/credential", []byte(`{"kind":"recognition"}`), 204)
	if f.calls() != 1 {
		t.Fatalf("%d keys made for two notes in a row", f.calls())
	}
	g := grantOf(t, c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"tap-1"}`), 200))
	want, _ := voice.SonioxStart(s.briefFor(l))
	if !g.Warm || g.Body != want || f.calls() != 1 {
		t.Fatalf("the tap did not get the warm key with a start made at the tap: %+v", g)
	}
	// Taken once: the next tap's key is made for it.
	g = grantOf(t, c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"tap-2"}`), 200))
	if g.Warm || f.calls() != 2 {
		t.Fatalf("a warm key was handed over twice: %+v", g)
	}
	// A warm key too old to open its stream in time is not handed over.
	c.call("POST", "voice/credential", []byte(`{"kind":"recognition"}`), 204)
	s.warmKeys.mu.Lock()
	for _, k := range s.warmKeys.keys {
		k.minted = time.Now().Add(-warmFresh)
	}
	s.warmKeys.mu.Unlock()
	if g = grantOf(t, c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"tap-3"}`), 200)); g.Warm {
		t.Fatal("a stale warm key was handed over")
	}
	// One younger goes, with at least 15 s of its open window left for a host
	// on a slow link to connect. (The taps above' keys have lived out their
	// life, so the cap does not stand in the way.) Younger by 10 s, not 1: a
	// stall of a second between here and the request, on a busy machine, aged
	// the key past it. Too old is checked above, and only more stall can fail
	// that one.
	ageKeys(t, s, keyLife)
	c.call("POST", "voice/credential", []byte(`{"kind":"recognition"}`), 204)
	s.warmKeys.mu.Lock()
	for _, k := range s.warmKeys.keys {
		k.minted = time.Now().Add(-warmFresh + 10*time.Second)
	}
	s.warmKeys.mu.Unlock()
	if g = grantOf(t, c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"tap-4"}`), 200)); !g.Warm {
		t.Fatal("a fresh warm key was not handed over")
	}
	// Soniox's own expiry counts too: a key it says expires within 15 s
	// is not handed over, however young it looks.
	ageKeys(t, s, keyLife)
	s.grants.mu.Lock()
	s.grants.buckets = nil
	s.grants.mu.Unlock()
	c.call("POST", "voice/credential", []byte(`{"kind":"recognition"}`), 204)
	s.warmKeys.mu.Lock()
	for _, k := range s.warmKeys.keys {
		k.grant.Expires = time.Now().Add(minOpenLeft - time.Second)
	}
	s.warmKeys.mu.Unlock()
	if g = grantOf(t, c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"tap-5"}`), 200)); g.Warm {
		t.Fatal("a warm key about to expire was handed over")
	}
	if voice.GrantOpenWindow-warmFresh < 15*time.Second {
		t.Fatalf("a warm key may go with only %v of its open window left", voice.GrantOpenWindow-warmFresh)
	}
	// Every key handed over is logged, warm or fresh, by device and grant.
	if w, fr := strings.Count(logged.String(), "(warm, "), strings.Count(logged.String(), "(fresh, "); w != 2 || fr != 3 {
		t.Fatalf("%d warm and %d fresh keys logged, want 2 and 3:\n%s", w, fr, logged.String())
	}
}

// The month's Soniox budget is checked and held in one step: grants asked
// for at once never hold more than the month has left, and one the
// provider, or the pacing, does not let out holds nothing and counts as no
// key.
func TestTheMonthsBudgetIsHeldAtomically(t *testing.T) {
	s := recognitionServer(t)
	leaveSeconds(t, s, 400)
	g := &slowGranter{need: 2, together: make(chan struct{})}
	s.granter = g
	c, _, _ := pairedClient(t, s)
	var wg sync.WaitGroup
	held := make([]int, 2)
	for i := range held {
		wg.Go(func() {
			raw := c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"race-`+string(rune('a'+i))+`"}`), 200)
			held[i] = grantOf(t, raw).MaxSeconds
		})
	}
	wg.Wait()
	if held[0]+held[1] != 400 {
		t.Fatalf("grants at once held %v, want 400 s between them", held)
	}
	if left := s.secondsLeft(); left != 0 {
		t.Fatalf("allowance left %d, want none", left)
	}

	leaveSeconds(t, s, 600)
	g.fail = true
	c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"refused"}`), 502)
	if left := s.secondsLeft(); left != 600 {
		t.Fatalf("a grant the provider refused held its seconds: %d left, want 600", left)
	}
	// Dictation keys are not counted per device (no cap); only near-misses are.
	if u, err := s.usageAt(time.Now()); err != nil || len(u.Grants) != 2 || len(u.Keys) != 0 {
		t.Fatalf("the refused grant stayed in the book: %+v %+v", u.Grants, u.Keys)
	}

	// The pacing token is spent only once the hold is made, and a paced
	// refusal gives the hold back.
	defer func(was map[string]pace) { paces = was }(paces)
	paces = map[string]pace{"recognition": {burst: 0, every: time.Hour}}
	s.grants.mu.Lock()
	s.grants.buckets = nil
	s.grants.mu.Unlock()
	g.fail = false
	c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"paced"}`), 429)
	if u, err := s.usageAt(time.Now()); err != nil || len(u.Keys) != 0 || s.secondsLeft() != 600 {
		t.Fatalf("a paced refusal held seconds or counted a key: %+v, %d left", u.Keys, s.secondsLeft())
	}
}

// A reply's first paragraph is said with nothing held back (the owner,
// 2026-12-22: "No filter, please."), and nothing after it; a reply that
// opens with code is said as voice.CommandsOnScreen.
func TestSpokenRepliesAreTheirFirstParagraph(t *testing.T) {
	s := recognitionServer(t)
	setSpeechKey(s, serviceGoogle)
	_, l, _ := pairedClient(t, s)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.messages = []record{
		{"from": "agent", "id": "m", "text": "Done: mail owner@example.com, key `sk-123`.\n\nRun this on the Mac:\n\n```sh\nmake build\n```"},
		{"from": "agent", "id": "code", "text": "```sh\nmake build\n```\n\nThat builds it."},
	}
	if got := l.spokenWords(s.config.Thread, "m", s.config.Thread); got != "Done: mail owner@example.com, key sk-123." {
		t.Errorf("spoken as %q", got)
	}
	if got := l.spokenWords(s.config.Thread, "code", s.config.Thread); got != voice.CommandsOnScreen {
		t.Errorf("a reply that opens with code is spoken as %q", got)
	}
}

// An amended reply is said in its new words with no "Amended:" before them
// (voice.luau says it again when its first paragraph changed). The device's
// voice, the relay and the direct grant all take their words here.
func TestAmendedReplyIsSpokenInItsNewWords(t *testing.T) {
	s := recognitionServer(t)
	_, l, _ := pairedClient(t, s)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.messages = []record{
		{"from": "agent", "id": "kept", "text": "The square is blue.\n\nMore."},
		{"from": "agent", "id": "amended", "text": "The square is green.\n\nMore.", "edited": true, "original": "The square is blue.\n\nMore."},
		{"from": "agent", "id": "code", "text": "```\nx\n```", "edited": true},
	}
	if got := l.spokenWords(s.config.Thread, "kept", s.config.Thread); got != "The square is blue." {
		t.Errorf("unamended reply spoken as %q", got)
	}
	if got := l.spokenWords(s.config.Thread, "amended", s.config.Thread); got != "The square is green." {
		t.Errorf("amended reply spoken as %q", got)
	}
	if got := l.spokenWords(s.config.Thread, "code", s.config.Thread); got != voice.CommandsOnScreen {
		t.Errorf("an amendment that is all code is spoken as %q", got)
	}
}

// refusingGranter is Soniox refusing key requests (a rate limit), until
// told otherwise; it counts every request.
type refusingGranter struct {
	fakeGranter
	mu      sync.Mutex
	refuse  int // Soniox's status while refusing; 0 answers
	refused int
}

func (g *refusingGranter) Grant(ctx context.Context, key string, args *voice.GrantArgs) (voice.Grant, error) {
	g.mu.Lock()
	refuse := g.refuse
	if refuse != 0 {
		g.refused++
	}
	g.mu.Unlock()
	if refuse != 0 {
		return voice.Grant{}, &voice.DeclinedError{Provider: "Soniox", Code: refuse}
	}
	return g.fakeGranter.Grant(ctx, key, args)
}

func (g *refusingGranter) tries() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.refused + g.calls()
}

// When Soniox refuses or rate-limits key requests, nothing the owner sees
// changes but the relay: a warm key's failure is silent to the host and
// logged once, warm keys pause rather than ask at every note, and a tap is
// refused quietly so its host relays without a notice, holding nothing.
func TestSonioxRefusingKeysFallsBackQuietly(t *testing.T) {
	logged := captureLog(t)
	s := recognitionServer(t)
	g := &refusingGranter{refuse: 429}
	s.granter = g
	c, _, _ := pairedClient(t, s)
	note := func() {
		t.Helper()
		if body := c.call("POST", "voice/credential", []byte(`{"kind":"recognition"}`), 204); len(body) != 0 {
			t.Fatalf("a note answered %q", body)
		}
	}
	note()
	if g.tries() != 1 || strings.Count(logged.String(), "warm keys for device") != 1 {
		t.Fatalf("a refused warm key: %d requests, log:\n%s", g.tries(), logged.String())
	}
	// More notes within the pause ask Soniox nothing.
	for range 3 {
		s.grants.mu.Lock()
		s.grants.buckets = nil
		s.grants.mu.Unlock()
		note()
	}
	if g.tries() != 1 {
		t.Fatalf("warm keys asked again %d times within the pause", g.tries()-1)
	}
	// A tap is refused quietly: the host relays with no notice, and no
	// seconds are held or keys counted.
	left := s.secondsLeft()
	var refusal struct {
		Problem string
		Quiet   bool
		Failure string
	}
	if json.Unmarshal(c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"tap-1"}`), 502), &refusal) != nil ||
		!refusal.Quiet || !strings.Contains(refusal.Problem, "Soniox declined the request (429)") {
		t.Fatalf("a refused key at the tap was not quiet: %+v", refusal)
	}
	if u, err := s.usageAt(time.Now()); err != nil || s.secondsLeft() != left || len(u.Keys) != 0 || len(u.Grants) != 0 {
		t.Fatalf("a refused key held seconds or counted: %d s left, was %d; %+v", s.secondsLeft(), left, u)
	}
	// After the pause, one more try; a run of refusals is logged once.
	s.warmKeys.mu.Lock()
	for d := range s.warmKeys.failed {
		s.warmKeys.failed[d] = time.Now().Add(-warmBackoff)
	}
	s.warmKeys.mu.Unlock()
	s.grants.mu.Lock()
	s.grants.buckets = nil
	s.grants.mu.Unlock()
	before := g.tries()
	note()
	if g.tries() != before+1 || strings.Count(logged.String(), "warm keys for device") != 1 {
		t.Fatalf("after the pause: %d more requests, log:\n%s", g.tries()-before, logged.String())
	}
	// A refusal someone must fix (a revoked or unpaid key) keeps its words.
	g.mu.Lock()
	g.refuse = 401
	g.mu.Unlock()
	s.grants.mu.Lock()
	s.grants.buckets = nil
	s.grants.mu.Unlock()
	refusal.Quiet, refusal.Problem = false, ""
	if json.Unmarshal(c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"tap-loud"}`), 502), &refusal) != nil ||
		refusal.Quiet || refusal.Failure != "unavailable" || !strings.Contains(refusal.Problem, "(401)") {
		t.Fatalf("a revoked key was refused quietly: %+v", refusal)
	}
	// A refusal no host takes as permanent does not end the dictation: it
	// keeps its words, and the host still relays.
	g.mu.Lock()
	g.refuse = 400
	g.mu.Unlock()
	s.grants.mu.Lock()
	s.grants.buckets = nil
	s.grants.mu.Unlock()
	refusal.Quiet, refusal.Problem, refusal.Failure = false, "", ""
	if json.Unmarshal(c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"tap-odd"}`), 502), &refusal) != nil ||
		refusal.Quiet || refusal.Failure != "" || !strings.Contains(refusal.Problem, "(400)") {
		t.Fatalf("a request Soniox rejected was reported as permanent: %+v", refusal)
	}
	// Soniox answers again: the next note's key is made and handed over.
	g.mu.Lock()
	g.refuse = 0
	g.mu.Unlock()
	s.warmKeys.mu.Lock()
	for d := range s.warmKeys.failed {
		s.warmKeys.failed[d] = time.Now().Add(-warmBackoff)
	}
	s.warmKeys.mu.Unlock()
	s.grants.mu.Lock()
	s.grants.buckets = nil
	s.grants.mu.Unlock()
	note()
	if gr := grantOf(t, c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"tap-2"}`), 200)); !gr.Warm {
		t.Fatalf("warm keys did not resume: %+v", gr)
	}
}

// A reply the pad hides is never spoken, even when a device names it: the
// daemon refuses it by the pad's own rule (voice.Unshown, shown.luau).
func TestHiddenRepliesAreNotSpoken(t *testing.T) {
	s := recognitionServer(t)
	_, l, _ := pairedClient(t, s)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.messages = []record{
		{"from": "agent", "id": "dot", "text": "·"},
		{"from": "agent", "id": "spaced", "text": " ·\n"},
		{"from": "other", "id": "worker", "text": "Worker report: all done."},
		{"from": "agent", "id": "shown", "text": "On screen."},
	}
	for _, id := range []string{"dot", "spaced", "worker"} {
		if words := l.spokenWords(s.config.Thread, id, s.config.Thread); words != "" {
			t.Errorf("hidden reply %s is spoken as %q", id, words)
		}
	}
	if words := l.spokenWords(s.config.Thread, "shown", s.config.Thread); words != "On screen." {
		t.Errorf("the shown reply is spoken as %q", words)
	}
}

// A device has no cap on its direct keys (the owner, 2026-12-22: hands-free
// always takes the direct route). A run of short dictations, each reported
// at once, is granted key after key with no relay hint, past the three an
// earlier service allowed; what stops a loop is the pace, and its refusal
// says so in words. Every key is still charged in full until its report
// gives back what it did not use, and a warm key is made at any count.
func TestDirectKeysHaveNoPerDeviceCap(t *testing.T) {
	s := recognitionServer(t)
	f := &fakeGranter{}
	s.granter = f
	c, _, _ := pairedClient(t, s)
	burst := int(paces["recognition"].burst)
	for i := range burst {
		if i == 4 {
			made := f.calls()
			c.call("POST", "voice/credential", []byte(`{"kind":"recognition"}`), 204)
			if f.calls() != made+1 {
				t.Fatal("no warm key was made for a device holding four keys")
			}
		}
		body := c.call("POST", "voice/credential", []byte(fmt.Sprintf(`{"kind":"recognition","session":"turn-%d"}`, i)), 200)
		var route struct {
			RelayFor int  `json:"relay_for_seconds"`
			Quiet    bool `json:"quiet"`
		}
		if err := json.Unmarshal(body, &route); err != nil || route.RelayFor != 0 {
			t.Fatalf("turn %d: relay hint %d s, %v", i+1, route.RelayFor, err)
		}
		left := s.secondsLeft()
		g := grantOf(t, body)
		c.call("POST", "voice/dictation", []byte(`{"grant":"`+g.ID+`","seconds":3,"ended":true}`), 204)
		if s.secondsLeft() != left+g.MaxSeconds-3 {
			t.Fatalf("turn %d: the report did not settle the hold to 3 s", i+1)
		}
	}
	if got := c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"turn-paced"}`), 429); !strings.Contains(string(got), "too quickly") || strings.Contains(string(got), `"quiet":true`) {
		t.Fatalf("past the pace, the refusal was not said: %s", got)
	}
	if keyLife != voice.GrantOpenWindow+maxDictationSeconds*time.Second+5*time.Second {
		t.Fatalf("the stated key life is wrong: %v", keyLife)
	}
	// A near-miss still has a pool of its own, and no hint either.
	var wake struct {
		RelayFor int `json:"relay_for_seconds"`
	}
	for i := range maxLiveWakeKeys {
		if err := json.Unmarshal(c.call("POST", "voice/credential",
			[]byte(fmt.Sprintf(`{"kind":"recognition","session":"near-%d","wake":true}`, i)), 200), &wake); err != nil || wake.RelayFor != 0 {
			t.Fatalf("near-miss %d: hint %d, %v", i, wake.RelayFor, err)
		}
	}
	if got := c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"near-over","wake":true}`), 429); !strings.Contains(string(got), `"quiet":true`) {
		t.Fatalf("a near-miss past its cap was not refused quietly: %s", got)
	}
}
