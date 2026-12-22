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

// What a stolen pad token can take rests on no report from its host: a
// key handed over counts for its whole life (keyLife: the window to open
// its stream, then the longest stream), and a device holds at most three.
// A hostile host that reports every dictation as 0 s, and asks again, is
// refused quietly (the honest host dictates through the relay instead)
// until a key's life has passed. So a stolen token streams at most three
// uncharged dictations at once; sustained use is bounded by those three
// streams and by Soniox's own spend cap.
func TestAStolenTokenStreamsAtMostThreeAtOnce(t *testing.T) {
	logged := captureLog(t)
	s := recognitionServer(t)
	s.config.DailySeconds = 100_000
	f := &fakeGranter{}
	s.granter = f
	c, _, _ := pairedClient(t, s)
	ask := func(i, status int) []byte {
		return c.call("POST", "voice/credential", []byte(fmt.Sprintf(`{"kind":"recognition","session":"stolen-%d"}`, i)), status)
	}
	for i := range maxLiveKeys {
		g := grantOf(t, ask(i, 200))
		c.call("POST", "voice/dictation", []byte(`{"grant":"`+g.ID+`","seconds":0,"ended":true}`), 204)
	}
	// Reported as unused, and asked again: refused, quietly, with no new key.
	for i := range 5 {
		var refusal struct {
			Problem string
			Quiet   bool
		}
		if json.Unmarshal(ask(10+i, 429), &refusal) != nil || !refusal.Quiet || refusal.Problem != capReason {
			t.Fatalf("a fourth live key was not refused quietly: %+v", refusal)
		}
	}
	// Notes that dictation is likely hand nothing over either, and make
	// no key for a device at its cap: it would never leave the Mac.
	made := f.calls()
	c.call("POST", "voice/credential", []byte(`{"kind":"recognition"}`), 204)
	if f.calls() != made {
		t.Fatal("a warm key was made for a device at its cap")
	}
	ask(20, 429)
	// Until the keys' life has passed: just short of it, still refused.
	ageKeys(t, s, keyLife-time.Second)
	ask(21, 429)
	// Seven refusals, one line: logged once per key life.
	if n := strings.Count(logged.String(), "live direct keys; it dictates through the relay"); n != 1 {
		t.Fatalf("the cap was logged %d times for one key life", n)
	}
	ageKeys(t, s, time.Second)
	ask(22, 200)
	if keyLife != voice.GrantOpenWindow+maxDictationSeconds*time.Second+5*time.Second || maxLiveKeys > 3 {
		t.Fatalf("the stated bound is wrong: %d keys for %v", maxLiveKeys, keyLife)
	}
}

// captureLog sends the log to a buffer for the rest of the test.
func captureLog(t *testing.T) *strings.Builder {
	t.Helper()
	var b strings.Builder
	var mu sync.Mutex
	log.SetOutput(writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return b.Write(p)
	}))
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &b
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// A key made ahead of the tap stays on the Mac: the note that dictation is
// likely answers nothing a thief could use, the warm key goes only to a
// tap, once, with a start message made at the tap, and a stale one is not
// handed over.
func TestWarmKeysStayOnTheMac(t *testing.T) {
	logged := captureLog(t)
	s := recognitionServer(t)
	s.config.DailySeconds = 10_000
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
	// One just younger goes, with at least 15 s of its open window left
	// for a host on a slow link to connect. (The taps above' keys have
	// lived out their life, so the cap does not stand in the way.)
	ageKeys(t, s, keyLife)
	c.call("POST", "voice/credential", []byte(`{"kind":"recognition"}`), 204)
	s.warmKeys.mu.Lock()
	for _, k := range s.warmKeys.keys {
		k.minted = time.Now().Add(-warmFresh + time.Second)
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

// The day's allowance is checked and held in one step: grants asked for at
// once never hold more than the day has, and one the provider, or the
// pacing, does not let out holds nothing and counts as no key.
func TestTheDaysAllowanceIsHeldAtomically(t *testing.T) {
	s := recognitionServer(t)
	s.config.DailySeconds = 400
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

	s.config.DailySeconds = 1000
	g.fail = true
	c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"refused"}`), 502)
	if left := s.secondsLeft(); left != 600 {
		t.Fatalf("a grant the provider refused held its seconds: %d left, want 600", left)
	}
	if u, err := s.usageAt(time.Now()); err != nil || len(u.Grants) != 2 || len(u.Keys) != 2 {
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
	if u, err := s.usageAt(time.Now()); err != nil || len(u.Keys) != 2 || s.secondsLeft() != 600 {
		t.Fatalf("a paced refusal held seconds or counted a key: %+v, %d left", u.Keys, s.secondsLeft())
	}
}

// A reply read aloud never carries a credential or a code: not to the
// speech provider, nor to whoever is in the room. Every way a reply is
// spoken takes its words from spokenWords; the direct grant is checked on
// the wire.
func TestSpokenRepliesAreMasked(t *testing.T) {
	s := recognitionServer(t)
	s.config.Speech, s.config.MonthlyCharacters = serviceGoogle, 100_000
	c, l, _ := pairedClient(t, s)
	secrets := []struct{ text, secret string }{
		{"The lab password: hunter2 until Friday.", "hunter2"},
		{"Enter 492817 on the Fold to finish.", "492817"},
		{"Enter 492 817 on the Fold to finish.", "492 817"},
		{"Use the token ghp_abcdefghijklmnopqrstuvwxyz0123 for now.", "ghp_abcdef"},
		{"Set SONIOX_API_KEY=sk-live-abcdefghijklmnop1234 and restart.", "abcdefghijklmnop"},
		{"Card 4111 1111 1111 1111 was declined.", "4111"},
		{"Your code is ４９２８１７ now.", "４９２"},
	}
	l.mu.Lock()
	l.messages = nil
	for i, sc := range secrets {
		l.messages = append(l.messages, record{"from": "agent", "id": fmt.Sprint("m", i), "text": sc.text})
	}
	l.mu.Unlock()
	for i, sc := range secrets {
		l.mu.Lock()
		words := l.spokenWords(s.config.Thread, fmt.Sprint("m", i), s.config.Thread)
		l.mu.Unlock()
		// Nothing of the reply is said (voice.Speech): only the fixed
		// sentence, the same for all.
		if words != voice.OnScreen {
			t.Errorf("%q is spoken as %q", sc.text, words)
		}
		s.grants.mu.Lock()
		s.grants.buckets = nil
		s.grants.mu.Unlock()
		raw := c.call("POST", "voice/credential", []byte(fmt.Sprintf(`{"kind":"speech","thread":%q,"message":"m%d"}`, s.config.Thread, i)), 200)
		if strings.Contains(string(raw), sc.secret) {
			t.Errorf("%q reached the speech request: %s", sc.secret, raw)
		}
	}
	// Plain words and short numbers are spoken as written.
	l.mu.Lock()
	l.messages = []record{{"from": "agent", "id": "plain", "text": "Release 3.29 is ready, 12 tests ran in 2026."}}
	words := l.spokenWords(s.config.Thread, "plain", s.config.Thread)
	l.mu.Unlock()
	if !strings.Contains(words, "3.29") || !strings.Contains(words, "2026") {
		t.Errorf("plain words were masked: %q", words)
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
	if got := l.spokenWords(s.config.Thread, "code", s.config.Thread); got != voice.OnScreen {
		t.Errorf("an amendment with no paragraph is spoken as %q", got)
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
	s.config.DailySeconds = 10_000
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
		refusal.Quiet || !strings.Contains(refusal.Problem, "(401)") {
		t.Fatalf("a revoked key was refused quietly: %+v", refusal)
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

// A normal series of short turns should not need a refusal to choose
// the relay. The hint expires with the oldest direct slot, even when
// the last grant came from the warm pool.
func TestThirdShortTurnPlansRelay(t *testing.T) {
	s := recognitionServer(t)
	s.config.DailySeconds = 100_000
	f := &fakeGranter{}
	s.granter = f
	c, _, _ := pairedClient(t, s)
	for i := range 3 {
		if i == 1 {
			ageKeys(t, s, time.Minute)
		}
		if i == 2 {
			c.call("POST", "voice/credential", []byte(`{"kind":"recognition"}`), 204)
		}
		body := c.call("POST", "voice/credential", []byte(fmt.Sprintf(`{"kind":"recognition","session":"short-%d"}`, i)), 200)
		var route struct {
			RelayFor int `json:"relay_for_seconds"`
		}
		if err := json.Unmarshal(body, &route); err != nil {
			t.Fatal(err)
		}
		want := 0
		if i == 2 {
			want = int((keyLife - time.Minute) / time.Second)
		}
		if route.RelayFor > want || route.RelayFor < max(0, want-3) {
			t.Fatalf("turn %d: relay for %d s, want %d", i+1, route.RelayFor, want)
		}
		g := grantOf(t, body)
		c.call("POST", "voice/dictation", []byte(`{"grant":"`+g.ID+`","seconds":3,"ended":true}`), 204)
	}
}

// The waiting time the third grant carries is the service's own: the
// direct route is refused for every second of it and open the second it is
// over, so a pad that waits exactly that long loses neither a dictation
// nor a direct slot. A near-miss's key carries none, and a hint is only
// ever a number of seconds.
func TestTheRelayHintIsExactlyWhenTheServiceFreesASlot(t *testing.T) {
	s := recognitionServer(t)
	s.config.DailySeconds = 100_000
	s.granter = &fakeGranter{}
	c, _, _ := pairedClient(t, s)
	ask := func(session string, status int) (int, []byte) {
		body := c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"`+session+`"}`), status)
		var hint struct {
			RelayFor int `json:"relay_for_seconds"`
		}
		_ = json.Unmarshal(body, &hint)
		return hint.RelayFor, body
	}
	for i := range maxLiveKeys - 1 {
		if hint, _ := ask(fmt.Sprintf("exact-%d", i), 200); hint != 0 {
			t.Fatalf("grant %d carried a hint of %d s with a slot to spare", i+1, hint)
		}
		ageKeys(t, s, 20*time.Second)
	}
	hint, body := ask("exact-third", 200)
	// 40 s old and 20 s old keys: the oldest goes at keyLife - 40 s.
	if want := int((keyLife - 40*time.Second) / time.Second); hint < want || hint > want+1 {
		t.Fatalf("the third grant says relay for %d s, the oldest slot frees in %d s", hint, want)
	}
	if strings.Contains(string(body), "token") {
		t.Fatalf("the grant carries a token: %s", body)
	}
	// Short of the hint the service still refuses; at it, it grants.
	ageKeys(t, s, time.Duration(hint-1)*time.Second)
	ask("exact-early", 429)
	ageKeys(t, s, 2*time.Second)
	// The slot that freed was the oldest; the grant that takes it is the
	// third again, and waits for the next-oldest key (20 s old at the third
	// grant, so 19-20 s from now).
	if again, _ := ask("exact-after", 200); again < 18 || again > 21 {
		t.Fatalf("the grant that took the freed slot says relay for %d s, want about 19", again)
	}
	// A near-miss has a pool and a hint-free answer of its own.
	var wake struct {
		RelayFor int `json:"relay_for_seconds"`
	}
	for i := range maxLiveWakeKeys {
		if err := json.Unmarshal(c.call("POST", "voice/credential",
			[]byte(fmt.Sprintf(`{"kind":"recognition","session":"near-%d","wake":true}`, i)), 200), &wake); err != nil || wake.RelayFor != 0 {
			t.Fatalf("near-miss %d: hint %d, %v", i, wake.RelayFor, err)
		}
	}
}
