// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/marcelocantos/jevons/internal/conversation"
	"github.com/marcelocantos/jevons/internal/voice"
)

// The prices are the providers' published ones (voicebudget.go): an hour of
// Soniox real-time audio about US$0.12, its start message US$4 per million
// tokens at 0.3 tokens a character, and Google's Chirp 3 HD free for the
// first million characters a month, then US$30 a million.
func TestVoicePricesAsPublished(t *testing.T) {
	near := func(got, want float64, what string) {
		t.Helper()
		if math.Abs(got-want) > 1e-9 {
			t.Errorf("%s: US$%.6f, want US$%.6f", what, got, want)
		}
	}
	u := usage{MonthSamples: 3600 * voice.SampleRate}
	near(u.spent("soniox"), 0.12, "an hour of audio")
	u = usage{MonthContext: 1000}
	near(u.spent("soniox"), 0.0012, "a thousand characters of start messages")
	u = usage{Characters: 1_000_000}
	near(u.spent("google"), 0, "the free million characters")
	u = usage{Characters: 1_100_000}
	near(u.spent("google"), 3, "a hundred thousand characters past them")
	if sonioxBudget.limit != 30 || googleBudget.limit != 10 {
		t.Fatalf("the owner's limits are US$30 Soniox and US$10 Google, not %v and %v", sonioxBudget.limit, googleBudget.limit)
	}
}

// setMonth puts the month's counts as a test wants them, through the
// service's own write.
func setMonth(t *testing.T, s *Server, edit func(*usage)) {
	t.Helper()
	s.meter.Lock()
	defer s.meter.Unlock()
	now := time.Now()
	u, err := s.usageAt(now)
	if err != nil {
		t.Fatal(err)
	}
	edit(&u)
	if err := s.saveUsage(u, now); err != nil {
		t.Fatal(err)
	}
}

// leaveSeconds sets the month's Soniox spend so that n seconds of audio
// are left of the budget.
func leaveSeconds(t *testing.T, s *Server, n int) {
	t.Helper()
	setMonth(t, s, func(u *usage) {
		u.MonthSamples = samplesCosting(sonioxBudget.limit) - n*voice.SampleRate - voice.SampleRate/2
		u.MonthContext = 0
	})
	if left := s.secondsLeft(); left != n {
		t.Fatalf("%d s left of the budget, want %d", left, n)
	}
}

// heardToday is the day's recognition audio, held or charged, in seconds:
// what a test of holds and reports counts, apart from the start messages
// that also cost against the month.
func heardToday(t *testing.T, s *Server) int {
	t.Helper()
	u, err := s.usageAt(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return u.Samples / voice.SampleRate
}

// The daily caps are gone (the owner, 2026-12-22): a jevons.json that
// still sets daily_seconds, monthly_characters or daily_characters is read
// as before and they bound nothing; a key is as long as a dictation may be.
func TestTheDailyCapsAreIgnored(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]any{"thread": "scratch", "soniox": serviceSoniox, "speech": serviceGoogle,
		"daily_seconds": 1, "monthly_characters": 1, "daily_characters": 1,
		"connection": conversation.Credential{Origin: "http://127.0.0.1:1", EnvironmentID: "lab", AccessToken: "synthetic", ExpiresAt: time.Now().Add(time.Hour)}}
	if err := save(filepath.Join(root, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if st := s.recognitionStatus(); st["available"] != true {
		t.Fatalf("dictation: %v", st)
	}
	if st := speechIn(s.makeVoiceCaps().speech, voice.Google{}.DefaultVoice()); st["available"] != true {
		t.Fatalf("speech: %v", st)
	}
	if _, seconds, status, why := s.hold("d", "s", false); status != 200 || seconds != maxDictationSeconds {
		t.Fatalf("a key held %d s (%d %v), want %d", seconds, status, why, maxDictationSeconds)
	}
	if why := s.reserveSpeech(5000, true); why != "" {
		t.Fatalf("speech past the old daily cap: %q", why)
	}
}

// notice is the voice notice key as every pad is shown it, after the
// service brings its notices up to date.
func notice(t *testing.T, s *Server, key string) (contextTopic, bool) {
	t.Helper()
	s.projectVoiceBudget()
	s.topics.mu.Lock()
	defer s.topics.mu.Unlock()
	c, ok := s.topics.state.Context["notice:voice/"+key]
	return c, ok
}

// samplesCosting is the recognition audio that costs dollars.
func samplesCosting(dollars float64) int {
	return int(math.Ceil(dollars / sonioxPerSecond * voice.SampleRate))
}

func padBudgetRow(t *testing.T, l *session, provider string) string {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.writeVoiceBudget(); err != nil {
		t.Fatal(err)
	}
	got := ""
	for r := range l.chat.db.Rows("SELECT spent_cents, limit_cents, raised, stopped FROM voice_budget WHERE provider = ?", provider) {
		if err := r.Err(); err != nil {
			t.Fatal(err)
		}
		got = strings.Join([]string{itoa(r.Int64(0)), itoa(r.Int64(1)), itoa(r.Int64(2)), itoa(r.Int64(3))}, " ")
	}
	return got
}

// Soniox's month: a notice at half and at 80% with what it has cost, and at
// the limit dictation alone stops, said in words wherever it is asked for,
// with a critical notice and the raise. The owner's one tap on a pad
// doubles the limit for the month, and dictation works again. Spoken
// replies are untouched throughout.
func TestSonioxBudgetStopsOnlyDictation(t *testing.T) {
	s := recognitionServer(t)
	setSpeechKey(s, "speech-key")
	s.granter = &fakeGranter{}
	c, l, device := pairedClient(t, s)

	setMonth(t, s, func(u *usage) { u.MonthSamples = samplesCosting(14.9) })
	if _, ok := notice(t, s, "soniox-budget"); ok {
		t.Fatal("a notice below half the limit")
	}
	setMonth(t, s, func(u *usage) { u.MonthSamples = samplesCosting(15.5) })
	half, ok := notice(t, s, "soniox-budget")
	if !ok || !strings.Contains(half.Title, "half this month's limit") || !strings.Contains(half.Summary, "Dictation has cost US$15.50 of this month's US$30 limit") || half.Severity != "info" {
		t.Fatalf("the half-way notice: %+v", half)
	}
	if got := padBudgetRow(t, l, "soniox"); got != "1550 3000 0 0" {
		t.Fatalf("the pad's row: %s", got)
	}
	setMonth(t, s, func(u *usage) { u.MonthSamples = samplesCosting(24.2) })
	if n, _ := notice(t, s, "soniox-budget"); !strings.Contains(n.Title, "80%") || !strings.Contains(n.Summary, "US$24.20") || n.Severity != "warning" {
		t.Fatalf("the 80%% notice: %+v", n)
	}
	// A key past what the budget has left is shortened to it.
	setMonth(t, s, func(u *usage) { u.MonthSamples = samplesCosting(30) - 100*voice.SampleRate })
	if g := grantOf(t, c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"last"}`), 200)); g.MaxSeconds > 100 || g.MaxSeconds < 99 {
		t.Fatalf("the last key allows %d s with about 100 s of budget left", g.MaxSeconds)
	}

	setMonth(t, s, func(u *usage) { u.MonthSamples = samplesCosting(30.01) })
	st := s.recognitionStatus()
	if st["available"] != false || st["reason"] != "this month's US$30 Soniox budget is spent" {
		t.Fatalf("status at the limit: %v", st)
	}
	if got := string(c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"over"}`), 503)); !strings.Contains(got, "US$30 Soniox budget is spent") || strings.Contains(got, `"quiet"`) {
		t.Fatalf("a key at the limit: %s", got)
	}
	if why := s.reserve(voice.SampleRate); why != "This month's US$30 Soniox budget is spent. Typing still works." {
		t.Fatalf("relayed audio at the limit: %q", why)
	}
	if why := s.reserveSpeech(500, true); why != "" {
		t.Fatalf("speech stopped with Soniox's budget: %q", why)
	}
	off, _ := notice(t, s, "soniox-budget")
	if off.Severity != "critical" || off.Action != "voicebudget:soniox" || !strings.Contains(off.Title, "Soniox off") ||
		!strings.Contains(off.Summary, "Typing still works") || !strings.Contains(off.Summary, "Raise this month's limit to US$60") {
		t.Fatalf("the notice at the limit: %+v", off)
	}
	if got := padBudgetRow(t, l, "soniox"); got != "3001 3000 0 1" {
		t.Fatalf("the pad's row at the limit: %s", got)
	}

	// The owner's tap.
	device.write(t, "INSERT INTO voice_budget_raise (provider, month, at) VALUES ('soniox', ?, ?)", time.Now().Format("2006-01"), time.Now().UnixMilli())
	c.sync("device", device)
	if st := s.recognitionStatus(); st["available"] != true {
		t.Fatalf("dictation is still off after the raise: %v", st)
	}
	grantOf(t, c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"raised"}`), 200))
	if n, _ := notice(t, s, "soniox-budget"); !strings.Contains(n.Summary, "of this month's US$60 limit") || n.Severity != "info" {
		t.Fatalf("after the raise: %+v", n)
	}
	if got := padBudgetRow(t, l, "soniox"); !strings.HasSuffix(got, " 6000 1 0") {
		t.Fatalf("the pad's row after the raise: %s", got)
	}
	// Raised once: at the raised limit there is no second raise.
	setMonth(t, s, func(u *usage) { u.MonthSamples = samplesCosting(60.01) })
	if n, _ := notice(t, s, "soniox-budget"); !strings.Contains(n.Title, "the raised limit is spent") || strings.Contains(n.Summary, "Raise") {
		t.Fatalf("at the raised limit: %+v", n)
	}
	if s.recognitionStatus()["available"] != false {
		t.Fatal("dictation past the raised limit")
	}
}

// Google's month is its own: at its limit spoken replies stop, said in
// words, while dictation goes on.
func TestGoogleBudgetStopsOnlySpeech(t *testing.T) {
	s := recognitionServer(t)
	setSpeechKey(s, "speech-key")
	setMonth(t, s, func(u *usage) { u.Characters = googleFreeChars + 333_000 })
	if why := s.reserveSpeech(300, true); why != "" {
		t.Fatalf("speech within the limit: %q", why)
	}
	if why := s.reserveSpeech(1000, true); why != "This month's US$10 Google speech budget is spent. Replies still appear in the chat." {
		t.Fatalf("speech past the limit: %q", why)
	}
	setMonth(t, s, func(u *usage) { u.Characters = googleFreeChars + 334_000 })
	if why := s.speechBudgetReason(); why != "This month's US$10 Google speech budget is spent." {
		t.Fatalf("speech status at the limit: %q", why)
	}
	if st := s.recognitionStatus(); st["available"] != true {
		t.Fatalf("dictation stopped with Google's budget: %v", st)
	}
	n, _ := notice(t, s, "google-budget")
	if n.Severity != "critical" || !strings.Contains(n.Summary, "Spoken replies have cost US$10.02 of this month's US$10 limit (the first million characters each month are free)") ||
		!strings.Contains(n.Summary, "Raise this month's limit to US$20") {
		t.Fatalf("Google's notice: %+v", n)
	}
	if _, ok := notice(t, s, "soniox-budget"); ok {
		t.Fatal("Soniox has a notice for Google's spend")
	}
}

// What a month has spent is mirrored in owner.db: a lost usage file does
// not give the month back its budget, nor forget a raise.
func TestTheMonthOutlivesALostUsageFile(t *testing.T) {
	s := recognitionServer(t)
	setMonth(t, s, func(u *usage) {
		u.MonthSamples, u.MonthContext, u.Characters = samplesCosting(31), 5000, 1_400_000
	})
	if err := s.raiseBudget("soniox", time.Now().Format("2006-01"), "test"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(s.usagePath()); err != nil {
		t.Fatal(err)
	}
	u, err := s.usageAt(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if u.MonthSamples != samplesCosting(31) || u.MonthContext != 5000 || u.Characters != 1_400_000 || u.Raised["soniox"] == 0 {
		t.Fatalf("the month after the file was lost: %d samples, %d context, %d characters, raised %v", u.MonthSamples, u.MonthContext, u.Characters, u.Raised)
	}
}

// The runaway signs are each a notice that says what was seen: a day's
// audio past three hours, Jevons speaking reply after reply with no message
// from the owner in between (the screen being off is not one), and a
// device's dictations streaming ten minutes with no words.
func TestRunawaySignsAreSaid(t *testing.T) {
	s := recognitionServer(t)
	setSpeechKey(s, "speech-key")
	c, l, device := pairedClient(t, s)

	setMonth(t, s, func(u *usage) { u.Samples = (3*3600 + 120) * voice.SampleRate })
	if n, ok := notice(t, s, "runaway-audio"); !ok || !strings.Contains(n.Summary, "3 h 02 min of audio today") {
		t.Fatalf("a day past three hours: %+v", n)
	}

	// The owner's message in between makes the replies answers again; a
	// voice's sample is no reply.
	for range runawayUnanswered {
		s.reserveSpeech(10, true)
	}
	s.reserveSpeech(10, false)
	s.ownerTurn()
	for i := range runawayUnanswered {
		s.reserveSpeech(10, true)
		if _, ok := notice(t, s, "runaway-unanswered"); ok {
			t.Fatalf("a sign after %d replies", i+1)
		}
	}
	s.reserveSpeech(10, true)
	if n, ok := notice(t, s, "runaway-unanswered"); !ok || !strings.Contains(n.Summary, "Jevons has spoken 6 replies with no message from you in between") {
		t.Fatalf("replies with no owner turn: %+v", n)
	}
	if _, ok := notice(t, s, "runaway-unfronted"); ok {
		t.Fatal("the screen being off is still a sign")
	}

	start := time.Now().Add(-12 * time.Minute)
	for i := range 4 {
		at := start.Add(time.Duration(i) * 3 * time.Minute)
		device.write(t, "INSERT INTO dictation (id, started_at, ended_at, outcome) VALUES (?, ?, ?, 'stopped')",
			"d"+itoa(int64(i)), at.UnixMilli(), at.Add(170*time.Second).UnixMilli())
	}
	c.sync("device", device)
	id := l.user.dev.ID
	if n, ok := notice(t, s, "runaway-silent:"+id); !ok || !strings.Contains(n.Summary, "streamed 11 min with no words recognised: 4 dictations since") {
		t.Fatalf("silent dictations: %+v (%v)", n, ok)
	}
}

// An owner's message resets the count of unanswered replies.
func TestAnOwnerMessageAnswersTheSpokenReplies(t *testing.T) {
	s := recognitionServer(t)
	setSpeechKey(s, "speech-key")
	for range 3 {
		s.reserveSpeech(10, true)
	}
	if u, _ := s.usageAt(time.Now()); u.Unanswered != 3 {
		t.Fatalf("%d unanswered, want 3", u.Unanswered)
	}
	s.ownerTurn()
	s.reserveSpeech(10, true)
	if u, _ := s.usageAt(time.Now()); u.Unanswered != 1 {
		t.Fatalf("%d unanswered after the owner's message and a reply, want 1", u.Unanswered)
	}
}

// A raise is taken only while that provider is at its limit in the current
// month, from a pad whose raise the Mac first saw after the limit was
// reached. A row written early, or for a month still to come, never doubles
// a limit by itself later, whatever time the pad stamped on it.
func TestARaiseIsTakenOnlyAtTheLimit(t *testing.T) {
	s := recognitionServer(t)
	month := time.Now().Format("2006-01")
	raised := func(key string) bool {
		t.Helper()
		u, err := s.usageAt(time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return u.Raised[key] != 0
	}

	// Seen below the limit: refused, and still refused once it is reached.
	if err := s.raiseBudget("soniox", month, "early"); err != nil || raised("soniox") {
		t.Fatalf("a raise below the limit was taken (%v)", err)
	}
	setMonth(t, s, func(u *usage) { u.MonthSamples = samplesCosting(30.5) })
	if err := s.raiseBudget("soniox", month, "early"); err != nil || raised("soniox") {
		t.Fatalf("a raise first seen before the limit was reached was taken (%v)", err)
	}
	// A row for a month to come is not this month's.
	if err := s.raiseBudget("soniox", nextMonth(time.Now()).Format("2006-01"), "planted"); err != nil || raised("soniox") {
		t.Fatalf("a raise for next month was taken (%v)", err)
	}
	// Google is not at its limit: its raise is refused while Soniox is at its own.
	if err := s.raiseBudget("google", month, "owner"); err != nil || raised("google") {
		t.Fatalf("Google's limit was raised below its limit (%v)", err)
	}
	// The owner's tap at the limit, from a pad first seen now.
	if err := s.raiseBudget("soniox", month, "owner"); err != nil || !raised("soniox") {
		t.Fatalf("the owner's tap at the limit was not taken (%v)", err)
	}
}

// speakerFunc is a Google synthesis a test controls.
type speakerFunc func() error

func (f speakerFunc) Synthesize(ctx context.Context, req *voice.Request, w io.Writer) error {
	if err := f(); err != nil {
		return err
	}
	_, err := w.Write([]byte("mp3"))
	return err
}

// Every speech charge is settled by what Google answered, on every path: a
// direct grant's charge is given back when the pad's fetch failed and the
// relayed retry fails too, or is turned away at Google's per-minute limit;
// it is kept once when either was answered; relayed speech that fails is
// not charged; and a refusal for the pace takes nothing.
func TestSpeechChargesAreSettledOnEveryPath(t *testing.T) {
	s := recognitionServer(t)
	setSpeechKey(s, serviceGoogle)
	c, l, _ := pairedClient(t, s)
	var fail error
	var mu sync.Mutex
	s.speaker = speakerFunc(func() error { mu.Lock(); defer mu.Unlock(); return fail })
	failWith := func(err error) { mu.Lock(); fail = err; mu.Unlock() }
	chosen := voice.Google{}.DefaultVoice()
	// Each grant is named by the pad's own id, which its relayed retry names.
	grants := 0
	var id string
	grant := func(status int) {
		t.Helper()
		s.forgetSamples()
		grants++
		id = fmt.Sprint("grant-", grants)
		c.call("POST", "voice/credential", []byte(`{"kind":"speech","sample":true,"voice":"`+chosen+`","grant":"`+id+`"}`), status)
	}
	n := utf8.RuneCountInString(voice.SampleText)
	charged := func() int {
		t.Helper()
		u, err := s.usageAt(time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return u.Characters
	}
	relay := func() (int, any) {
		t.Helper()
		var a action
		a.Method, a.Path, a.Body.Voice, a.Body.Grant = "POST", "/v1/speech/sample", chosen, id
		l.mu.Lock()
		status, result, err := l.perform(a)
		l.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		return status, result
	}
	unpaced := func() {
		s.grants.mu.Lock()
		s.grants.buckets = nil
		s.grants.mu.Unlock()
	}
	uncapped := func() {
		s.voice.mu.Lock()
		s.voice.cappedUntil = time.Time{}
		s.voice.mu.Unlock()
	}

	// The pad's own fetch hit Google's per-minute limit and so does the
	// relayed retry: nothing is charged, and the owner's sentence comes back.
	grant(200)
	if got := charged(); got != n {
		t.Fatalf("a direct grant charged %d, want %d", got, n)
	}
	failWith(&voice.DeclinedError{Provider: "Google", Code: 429})
	status, result := relay()
	if got := charged(); got != 0 {
		t.Fatalf("speech Google refused kept %d characters charged", got)
	}
	if r, ok := result.(record); status != 503 || !ok || !strings.Contains(r["reason"].(string), "Google speech is paused") || !strings.Contains(r["reason"].(string), "Typing still works") {
		t.Fatalf("the relay at Google's limit answered %d %v", status, result)
	}
	// While the minute lasts, a direct grant is turned away with the same
	// sentence and charges nothing.
	unpaced()
	grants++
	if got := string(c.call("POST", "voice/credential", []byte(`{"kind":"speech","sample":true,"voice":"`+chosen+`"}`), 503)); !strings.Contains(got, "Google speech is paused") {
		t.Fatalf("a grant while capped: %s", got)
	}
	if got := charged(); got != 0 {
		t.Fatalf("a refused grant charged %d", got)
	}

	// A direct grant whose retry arrives while capped is given back.
	uncapped()
	unpaced()
	grant(200)
	s.noteSpeechFailure(&voice.DeclinedError{Provider: "Google", Code: 429}, time.Now())
	if status, _ := relay(); status != 503 || charged() != 0 {
		t.Fatalf("a pending charge turned away at the limit: %d, %d charged", status, charged())
	}

	// The relayed retry answered: charged once.
	uncapped()
	unpaced()
	failWith(nil)
	grant(200)
	if status, _ := relay(); status != 200 || charged() != n {
		t.Fatalf("a retry answered: %d, %d charged, want %d", status, charged(), n)
	}
	// Relayed speech with no grant before it that Google fails is not charged,
	// and a failure with nothing for the owner to know is one plain answer.
	failWith(&voice.DeclinedError{Provider: "Google", Code: 500})
	id = ""
	s.forgetSamples()
	if status, result := relay(); status != 503 || result != "Hosted speech is unavailable." || charged() != n {
		t.Fatalf("a failed relay: %d %v, %d charged", status, result, charged())
	}
	// A direct grant whose fetch the pad never retried is kept.
	failWith(nil)
	unpaced()
	grant(200)
	if charged() != 2*n {
		t.Fatalf("a direct grant: %d charged, want %d", charged(), 2*n)
	}
	// Past the pace: refused, charging nothing.
	s.grants.mu.Lock()
	for _, b := range s.grants.buckets {
		b.tokens = 0
	}
	s.grants.mu.Unlock()
	grant(429)
	if charged() != 2*n {
		t.Fatalf("a paced refusal charged: %d, want %d", charged(), 2*n)
	}
}

// The month's Google budget spent: speech is said to be off wherever a pad
// asks, the voice choice included, and in the lab.
func TestSpeechStatusSaysTheBudgetIsSpent(t *testing.T) {
	s := recognitionServer(t)
	setSpeechKey(s, "speech-key")
	setMonth(t, s, func(u *usage) { u.Characters = googleFreeChars + 334_000 })
	if st := speechIn(s.makeVoiceCaps().speech, voice.Google{}.DefaultVoice()); st["available"] != false || st["reason"] != "This month's US$10 Google speech budget is spent." {
		t.Fatalf("speech status with the budget spent: %v", st)
	}
	_, l, _ := pairedClient(t, s)
	s.noteVoiceCaps()
	l.mu.Lock()
	caps := l.capabilities()
	l.mu.Unlock()
	if sp := caps["speech"]; sp["available"] != false || sp["reason"] != "This month's US$10 Google speech budget is spent." {
		t.Fatalf("the speech capability with the budget spent: %+v", caps["speech"])
	}
}

type limitGranter struct {
	mu   sync.Mutex
	code int
}

func (f *limitGranter) Grant(ctx context.Context, key string, args *voice.GrantArgs) (voice.Grant, error) {
	f.mu.Lock()
	code := f.code
	f.mu.Unlock()
	if code != 0 {
		return voice.Grant{}, &voice.DeclinedError{Provider: "Soniox", Code: code}
	}
	return (&fakeGranter{}).Grant(ctx, key, args)
}

// Soniox stopping at its own limit is said as that, not as a recognition
// failure, and the notice goes when Soniox accepts again.
func TestSonioxRefusalIsSaid(t *testing.T) {
	s := recognitionServer(t)
	g := &limitGranter{code: 402}
	s.granter = g
	c, _, _ := pairedClient(t, s)
	c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"refused"}`), 502)
	waitUntil(t, "the refusal is said", func() bool {
		n, ok := notice(t, s, "soniox-refused")
		return ok && n.Badge == "Soniox monthly limit reached" && n.Severity == "critical"
	})
	g.mu.Lock()
	g.code = 0
	g.mu.Unlock()
	c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"accepted"}`), 200)
	waitUntil(t, "the refusal notice goes", func() bool {
		_, ok := notice(t, s, "soniox-refused")
		return !ok
	})
}

// Google's quota (a 429, RESOURCE_EXHAUSTED) closes speech to Google until
// the minute rolls over: a device asking meanwhile is told so, in the
// owner's sentence, without Google being asked; the first request after the
// minute is the one retry. It is a state, said on every request it turns
// away, never a runaway sign.
func TestGoogleRateCapsAreHeldToTheMinute(t *testing.T) {
	s := recognitionServer(t)
	setSpeechKey(s, "speech-key")
	c, _, _ := pairedClient(t, s)
	sample := []byte(`{"kind":"speech","sample":true,"voice":"` + voice.Google{}.DefaultVoice() + `"}`)
	c.call("POST", "voice/credential", sample, 200)

	capped := &voice.DeclinedError{Provider: "Google", Code: 429}
	now := time.Now()
	s.noteSpeechFailure(capped, now)
	got := string(c.call("POST", "voice/credential", sample, 503))
	if !strings.Contains(got, "Google speech is paused: Google is limiting how often it is asked. It tries again by itself at ") || !strings.Contains(got, "Typing still works.") {
		t.Fatalf("speech while capped: %s", got)
	}
	if s.speechCappedWords(now.Truncate(time.Minute).Add(time.Minute+2*time.Second)) != "" {
		t.Fatal("still capped after the minute rolled over")
	}
	for id := range s.voiceNotices(t) {
		if strings.Contains(id, "capped") {
			t.Fatalf("Google's limit is a runaway notice: %s", id)
		}
	}
}

// A 429 that comes again after the minute (the owner, 2026-12-23: Google
// still refusing a minute and a half on) is waited out longer each time, to
// a limit, with Google's own request to wait honoured, and a clip made ends
// the run. A quiet quarter hour forgets it.
func TestGoogleRateCapsBackOffAndClear(t *testing.T) {
	s := recognitionServer(t)
	capped := &voice.DeclinedError{Provider: "Google", Code: 429}
	start := time.Date(2026, 12, 23, 22, 13, 34, 0, time.Local)
	wait := func(at time.Time) time.Duration {
		s.voice.mu.Lock()
		defer s.voice.mu.Unlock()
		return s.voice.cappedUntil.Sub(at)
	}
	s.noteSpeechFailure(capped, start)
	if d := wait(start); d < 25*time.Second || d > 30*time.Second {
		t.Fatalf("the first 429 waited %v, want to the minute's end", d)
	}
	second := start.Add(97 * time.Second)
	s.noteSpeechFailure(capped, second)
	if d := wait(second); d < 90*time.Second || d > 130*time.Second {
		t.Fatalf("a second 429 in a row waited %v, want about two minutes", d)
	}
	third := second.Add(3 * time.Minute)
	s.noteSpeechFailure(capped, third)
	if d := wait(third); d < 3*time.Minute || d > 5*time.Minute {
		t.Fatalf("a third 429 in a row waited %v, want about four minutes", d)
	}
	for i := range 20 {
		s.noteSpeechFailure(capped, third.Add(time.Duration(i+1)*time.Minute))
	}
	if d := wait(third.Add(20 * time.Minute)); d > capBackoffMax+time.Minute {
		t.Fatalf("a long run of 429s waited %v, past the limit", d)
	}
	// A clip made ends the run.
	s.noteSpeechMade()
	again := third.Add(time.Hour)
	s.noteSpeechFailure(capped, again)
	if d := wait(again); d > time.Minute {
		t.Fatalf("a 429 after a clip made waited %v, want to the minute's end", d)
	}
	// Google's own request to wait is honoured, to a limit.
	asked := again.Add(time.Hour)
	s.noteSpeechMade()
	s.noteSpeechFailure(&voice.DeclinedError{Provider: "Google", Code: 429, RetryAfter: 7 * time.Minute}, asked)
	if d := wait(asked); d < 7*time.Minute || d > 8*time.Minute {
		t.Fatalf("a 429 that asked for 7 minutes waited %v", d)
	}
	// A quiet quarter hour forgets a run that was not ended by a clip.
	s.noteSpeechFailure(capped, asked.Add(time.Minute))
	quiet := asked.Add(time.Hour)
	s.noteSpeechFailure(capped, quiet)
	if d := wait(quiet); d > time.Minute {
		t.Fatalf("a 429 after a quiet hour waited %v, want to the minute's end", d)
	}
}

// forgetSamples drops the samples kept, for a test of charges, which asks
// for the same sample again and again.
func (s *Server) forgetSamples() {
	_ = os.RemoveAll(filepath.Join(s.registry.Root, "speech-samples"))
}

// clipSpeaker is a speaker that makes the clip its function answers.
type clipSpeaker func(*voice.Request) []byte

func (f clipSpeaker) Synthesize(_ context.Context, req *voice.Request, w io.Writer) error {
	_, err := w.Write(f(req))
	return err
}

// A voice's sample, once made, is kept: tried again it plays without Google
// and without a charge, even while Google's quota is spent, and trying voices
// back and forth asks Google once for each (the owner, 2026-12-23: voices
// tried in Settings stopped playing).
func TestSamplesAreKeptOnceMade(t *testing.T) {
	s := recognitionServer(t)
	setSpeechKey(s, "speech-key")
	asked := 0
	s.speaker = clipSpeaker(func(req *voice.Request) []byte { asked++; return []byte("clip of " + req.Voice) })
	ctx := context.Background()
	words := voice.SampleText
	voiceA, voiceB := voice.Google{}.DefaultVoice(), voice.Google{}.Voices()[1]
	ask := func(v string) (int, any) {
		t.Helper()
		status, result, err := s.relaySpeech(ctx, "dev", v, words, "", false)
		if err != nil {
			t.Fatal(err)
		}
		return status, result
	}
	for range 3 {
		for _, v := range []string{voiceA, voiceB} {
			status, result := ask(v)
			r, ok := result.(record)
			if status != 200 || !ok {
				t.Fatalf("a sample of %s answered %d %v", v, status, result)
			}
			got, _ := base64.StdEncoding.DecodeString(r["data"].(string))
			if string(got) != "clip of "+v {
				t.Fatalf("the sample of %s was %q", v, got)
			}
		}
	}
	if asked != 2 {
		t.Fatalf("Google was asked %d times for two voices tried three times each", asked)
	}
	// Google's quota is spent: a voice heard before still plays; one not
	// heard says why, and a reply is turned away.
	s.noteSpeechFailure(&voice.DeclinedError{Provider: "Google", Code: 429}, time.Now())
	if status, _ := ask(voiceA); status != 200 {
		t.Fatalf("a kept sample while capped answered %d", status)
	}
	voiceC := voice.Google{}.Voices()[2]
	if status, result := ask(voiceC); status != 503 || !strings.Contains(fmt.Sprint(result), "Google speech is paused") {
		t.Fatalf("a new sample while capped answered %d %v", status, result)
	}
	if asked != 2 {
		t.Fatalf("Google was asked while capped: %d", asked)
	}
	// The quota opens: the next tap makes the sample and keeps it.
	s.voice.mu.Lock()
	s.voice.cappedUntil = time.Time{}
	s.voice.mu.Unlock()
	if status, _ := ask(voiceC); status != 200 || asked != 3 {
		t.Fatalf("a sample after the cap lifted: %d, Google asked %d times", status, asked)
	}
	// The month's characters were charged only for what Google made.
	u, err := s.usageAt(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if want := 3 * utf8.RuneCountInString(words); u.Characters != want {
		t.Fatalf("charged %d characters, want %d (three samples made)", u.Characters, want)
	}
}

// voiceNotices is the voice notices up now, by topic id.
func (s *Server) voiceNotices(t *testing.T) map[string]contextTopic {
	t.Helper()
	s.projectVoiceBudget()
	s.topics.mu.Lock()
	defer s.topics.mu.Unlock()
	out := map[string]contextTopic{}
	for id, c := range s.topics.state.Context {
		if strings.HasPrefix(id, "notice:voice/") {
			out[id] = c
		}
	}
	return out
}

// A dictation the pad never closed (a listen that sent nothing used to leave
// its row open) streamed only until the next one began; it is no sign of a
// microphone left running (2026-12-23: a 2 min listen was reported as 10 min
// of silence).
func TestADictationLeftOpenEndsWhereTheNextBegins(t *testing.T) {
	s := recognitionServer(t)
	setSpeechKey(s, "speech-key")
	c, l, device := pairedClient(t, s)
	now := time.Now()
	device.write(t, "INSERT INTO dictation (id, started_at, outcome) VALUES ('open', ?, 'listening')", now.Add(-20*time.Minute).UnixMilli())
	device.write(t, "INSERT INTO dictation (id, started_at, ended_at, outcome) VALUES ('later', ?, ?, 'stopped')",
		now.Add(-18*time.Minute).UnixMilli(), now.Add(-17*time.Minute).UnixMilli())
	c.sync("device", device)
	if n, ok := notice(t, s, "runaway-silent:"+l.user.dev.ID); ok {
		t.Fatalf("a sign for a row left open and followed by another: %+v", n)
	}
}

// A runaway sign is a fact about what is happening, kept only while it holds
// (the owner, 2026-12-23: a warning raised at 07:38 by a false alarm was
// still up at 10:00). Each sign goes as soon as what it said stops being
// true.
func TestARunawaySignGoesWhenItNoLongerHolds(t *testing.T) {
	s := recognitionServer(t)
	setSpeechKey(s, "speech-key")
	c, l, device := pairedClient(t, s)
	id := l.user.dev.ID
	key := "runaway-silent:" + id

	// Dictations that streamed eleven minutes with no words: the sign.
	start := time.Now().Add(-12 * time.Minute)
	for i := range 4 {
		at := start.Add(time.Duration(i) * 3 * time.Minute)
		device.write(t, "INSERT INTO dictation (id, started_at, ended_at, outcome) VALUES (?, ?, ?, 'stopped')",
			"d"+itoa(int64(i)), at.UnixMilli(), at.Add(170*time.Second).UnixMilli())
	}
	c.sync("device", device)
	if _, ok := notice(t, s, key); !ok {
		t.Fatal("no sign for eleven silent minutes")
	}
	// The next dictation has words: the stretch is over, and the sign goes
	// with the pad's write, not the end of the day.
	device.write(t, "INSERT INTO dictation (id, started_at, ended_at, first_words_ms, outcome) VALUES ('words', ?, ?, 800, 'stopped')",
		time.Now().Add(-time.Minute).UnixMilli(), time.Now().UnixMilli())
	c.sync("device", device)
	if n, ok := notice(t, s, key); ok {
		t.Fatalf("the silent sign stays after a dictation with words: %+v", n)
	}

	// A sign already in the day's book when the service starts, for a pad
	// whose dictations show no such stretch (the false alarm that stuck): the
	// first projection takes it back.
	setMonth(t, s, func(u *usage) {
		addSign(u, "silent:"+id, time.Now().Add(-3*time.Hour), "Dictation on a pad streamed 10 min with no words recognised: 2 dictations since 07:28.")
	})
	if n, ok := notice(t, s, key); ok {
		t.Fatalf("a stale silent sign survives the start: %+v", n)
	}
	if u, _ := s.usageAt(time.Now()); len(u.Signs) != 0 {
		t.Fatalf("signs left in the day's book: %+v", u.Signs)
	}
}

// A sign for a pad that cannot be read now (no open session) is withdrawn
// once what it counted is older than the look-back, and not before.
func TestASilentSignOfAPadNotConnectedExpires(t *testing.T) {
	now := time.Now()
	u := usage{Signs: map[string]runawaySign{
		"silent:fresh":  {At: now.Add(-time.Hour), Latest: now.Add(-silenceLookBack + time.Minute), Said: "x"},
		"silent:old":    {At: now.Add(-time.Hour), Latest: now.Add(-silenceLookBack - time.Minute), Said: "x"},
		"silent:read":   {At: now.Add(-time.Hour), Latest: now.Add(-time.Hour), Said: "x"},
		"silent:legacy": {At: now.Add(-3 * time.Hour), Said: "x"},
		"audio":         {At: now.Add(-3 * time.Hour), Said: "x"},
	}}
	reconcileSigns(&u, 0, map[string]bool{"read": true}, now)
	for _, kind := range []string{"silent:fresh", "silent:read", "audio"} {
		if _, ok := u.Signs[kind]; !ok {
			t.Fatalf("%s withdrawn too soon: %+v", kind, u.Signs)
		}
	}
	for _, kind := range []string{"silent:old", "silent:legacy"} {
		if _, ok := u.Signs[kind]; ok {
			t.Fatalf("%s is still up: %+v", kind, u.Signs)
		}
	}
}

// The owner's message withdraws the sign of unanswered replies at once, not
// at the next reply.
func TestAnOwnerMessageWithdrawsTheUnansweredSign(t *testing.T) {
	s := recognitionServer(t)
	setSpeechKey(s, "speech-key")
	for range runawayUnanswered + 1 {
		s.reserveSpeech(10, true)
	}
	if _, ok := notice(t, s, "runaway-unanswered"); !ok {
		t.Fatal("no sign after six unanswered replies")
	}
	time.Sleep(2 * time.Millisecond)
	s.ownerTurn()
	time.Sleep(2 * time.Millisecond)
	if n, ok := notice(t, s, "runaway-unanswered"); ok {
		t.Fatalf("the sign stays after the owner's message: %+v", n)
	}
	// And a count that starts again is not the old sign.
	s.reserveSpeech(10, true)
	if n, ok := notice(t, s, "runaway-unanswered"); ok {
		t.Fatalf("one reply after the owner's message: %+v", n)
	}
}

// A sign for a count the owner's message already answered, kept in the book
// across a restart (the process's own note of the owner's turn is gone), is
// withdrawn by the first projection.
func TestAnUnansweredSignOutlivesNoRestart(t *testing.T) {
	s := recognitionServer(t)
	setSpeechKey(s, "speech-key")
	setMonth(t, s, func(u *usage) {
		now := time.Now().Add(-time.Hour)
		addSign(u, "unanswered", now, unansweredSaid(6, now))
		u.Unanswered, u.AnsweredAt = 2, now.UnixMilli()
	})
	if n, ok := notice(t, s, "runaway-unanswered"); ok {
		t.Fatalf("an answered count's sign survives: %+v", n)
	}
}
