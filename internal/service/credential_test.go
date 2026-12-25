// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
	"github.com/marcelocantos/jevons/internal/voice"
)

// The service's own keys and the temporary one Soniox would issue: none may
// appear in a replica, a file the service writes, or its log.
const (
	serviceSoniox = "service-soniox-primary"
	serviceGoogle = "service-google-primary"
	tempSoniox    = "snx_temp_synthetic"
)

// fakeGranter records the key requests made of it. Grants are asked for
// from request handlers at once, so what it records is guarded by mu and
// read through its methods.
type fakeGranter struct {
	mu   sync.Mutex
	key  string
	args voice.GrantArgs
	n    int
}

func (f *fakeGranter) Grant(_ context.Context, key string, args *voice.GrantArgs) (voice.Grant, error) {
	f.mu.Lock()
	f.key, f.args = key, *args
	f.n++
	f.mu.Unlock()
	return voice.Grant{Provider: "soniox", URL: "wss://stt-rt.soniox.com/transcribe-websocket", Header: map[string]string{"Authorization": "Bearer " + tempSoniox}, Body: `{"model":"stt-rt-v6"}`, Expires: time.Now().Add(voice.GrantOpenWindow), MaxSeconds: args.MaxSeconds}, nil
}

// calls is how many keys were asked for.
func (f *fakeGranter) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.n
}

// last is the newest key request: the service's key and its arguments.
func (f *fakeGranter) last() (string, voice.GrantArgs) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.key, f.args
}

// paceClock gives the service's credential pacing a clock the test moves, so a window of 200 ms
// is 200 ms of the test's making and not of whatever the machine is doing. The returned function
// moves it on.
func paceClock(s *Server) func(time.Duration) {
	var mu sync.Mutex
	now := time.Now()
	s.grants.mu.Lock()
	s.grants.clock = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	s.grants.mu.Unlock()
	return func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
}

func TestDirectVoiceCredentials(t *testing.T) {
	logged := &syncBuffer{}
	log.SetOutput(logged)
	defer log.SetOutput(os.Stderr)
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Thread: "scratch", Soniox: serviceSoniox, Speech: serviceGoogle,
		Connection: conversation.Credential{Origin: "http://127.0.0.1:1", EnvironmentID: "lab", AccessToken: "synthetic", ExpiresAt: time.Now().Add(time.Hour)}}
	if err := save(filepath.Join(root, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	fake := &fakeGranter{}
	s.granter = fake
	defer func(was map[string]pace) { paces = was }(paces)
	paces = map[string]pace{"recognition": {burst: 1, every: 200 * time.Millisecond}, "speech": {burst: 1, every: 200 * time.Millisecond},
		"likely": {burst: 1, every: 200 * time.Millisecond}}
	httpServer := httptest.NewServer(s)
	defer httpServer.Close()
	code, err := s.registry.Issue()
	if err != nil {
		t.Fatal(err)
	}
	d, token, err := s.registry.redeem(code, "Lab")
	if err != nil {
		t.Fatal(err)
	}
	recognition := []byte(`{"kind":"recognition","session":"dictation-1"}`)
	(&client{t: t, url: httpServer.URL}).call("POST", "voice/credential", recognition, 401)
	c := client{t: t, url: httpServer.URL, token: token}
	// A paired device without chat gets no credential.
	c.call("POST", "voice/credential", recognition, 403)
	if err := s.registry.Set(d.ID, "on"); err != nil {
		t.Fatal(err)
	}
	c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"has space"}`), 400)
	// An unknown kind is refused, and logged quoted: a device cannot forge a log line.
	c.call("POST", "voice/credential", []byte(`{"kind":"shell\nforged line"}`), 400)
	if strings.Contains(logged.String(), "\nforged line") || !strings.Contains(logged.String(), `"shell\nforged line"`) {
		t.Fatalf("the kind was not logged quoted: %q", logged.String())
	}

	advance := paceClock(s)
	wait := func() { advance(paces["recognition"].every + 20*time.Millisecond) }
	grant := func(body string) voice.Grant {
		t.Helper()
		var g voice.Grant
		if json.Unmarshal(c.call("POST", "voice/credential", []byte(body), 200), &g) != nil {
			t.Fatal("unreadable grant")
		}
		return g
	}
	report := func(id, session string, seconds float64, ended bool) {
		t.Helper()
		b, _ := json.Marshal(dictationReport{Grant: id, Session: session, Seconds: seconds, Ended: ended})
		c.call("POST", "voice/dictation", b, 204)
	}
	// What is left of a notional 600 s once the day's holds and charges
	// are taken: the audio arithmetic, apart from the start messages that
	// also cost against the month.
	left := func(want int) {
		t.Helper()
		if got := 600 - heardToday(t, s); got != want {
			t.Fatalf("allowance left %d, want %d", got, want)
		}
	}

	// A grant for a dictation holds the most its key allows, at once.
	g := grant(string(recognition))
	if g.Provider != "soniox" || g.Header["Authorization"] != "Bearer "+tempSoniox || g.MaxSeconds != 300 || len(g.ID) != 32 {
		t.Fatalf("wrong recognition grant: %+v", g)
	}
	// The service's key went to the provider only, and the stream is
	// bounded by the longest dictation.
	if key, args := fake.last(); key != serviceSoniox || args.MaxSeconds != 300 || len(args.Brief.Terms) == 0 {
		t.Fatalf("wrong key request: %+v", args)
	}
	left(300)
	// Pacing is the device's and the kind's, whatever the request says.
	c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"dictation-2"}`), 429)

	// The ending report gives back what went unused, once. A report for a
	// grant this device was not given, under another dictation's name, or
	// from Luau's outbox changes nothing.
	report(g.ID, "dictation-1", 44.2, true)
	left(555)
	report(g.ID, "dictation-1", 1, true)
	report(strings.Repeat("0", 32), "dictation-1", 1, true)
	left(555)
	c.call("POST", "voice/dictation", []byte(`{"grant":"short","session":"dictation-1","seconds":1,"ended":true}`), 400)
	c.call("POST", "voice/dictation", []byte(`{"grant":"`+strings.Repeat("z", 32)+`","session":"dictation-1","seconds":1,"ended":true}`), 400)
	c.call("POST", "voice/dictation", []byte(`{"grant":"`+g.ID+`","session":"dictation-1","seconds":-1,"ended":true}`), 400)
	dev := clientLink(t, deviceDDL, true)
	// Luau's only channel to the service is this outbox: it can neither ask
	// for a credential nor report a dictation's length.
	dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('scratch','request/c1',?,4)", `{"method":"POST","path":"/v1/voice/credential","body":{"kind":"recognition","session":"dictation-9"}}`)
	dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('scratch','request/u1',?,5)", `{"method":"POST","path":"/v1/voice/usage","body":{"session":"dictation-1","seconds":1}}`)
	c.sync("device", dev)
	s.mu.Lock()
	ses := s.sessions[d.ID]
	s.mu.Unlock()
	if got := ses.chat.scalar(t, "SELECT status||' '||result FROM ack WHERE id='c1'"); !strings.HasPrefix(got, "404 ") || strings.Contains(got, tempSoniox) {
		t.Fatalf("the outbox reached the credential: %s", got)
	}
	if got := ses.chat.scalar(t, "SELECT status FROM ack WHERE id='u1'"); got != "404" {
		t.Fatalf("the outbox reported a dictation: %s", got)
	}
	left(555)

	// A note that dictation is likely keeps a key warm on the Mac and hands
	// nothing over; the tap gets that key, with its start message made at
	// the tap, and its hold stands across a restart. The ending report
	// settles it once, no more than the key allowed.
	if body := c.call("POST", "voice/credential", []byte(`{"kind":"recognition"}`), 204); len(body) != 0 || fake.calls() != 2 {
		t.Fatalf("a note that dictation is likely answered %q, %d keys made", body, fake.calls())
	}
	left(555)
	wait()
	warm := grant(`{"kind":"recognition","session":"dictation-4"}`)
	atTap, _ := voice.SonioxStart(s.briefFor(ses))
	if !warm.Warm || fake.calls() != 2 || warm.MaxSeconds != 300 || warm.Body != atTap {
		t.Fatalf("the tap did not get the warm key with a start made at the tap: %+v, %d keys made", warm, fake.calls())
	}
	left(255)
	s.Close()
	if s, err = Open(root); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.granter = fake
	advance = paceClock(s) // the restarted service's pacing is new, and so is its clock
	httpServer.Config.Handler = s
	left(255)
	report(warm.ID, "dictation-4", 999, true)
	left(255)
	report(warm.ID, "dictation-4", 0, true)
	left(255)

	// No ending report in time: the whole hold is charged. The month's
	// budget now has as much left as the notional 600.
	leaveSeconds(t, s, 255)
	wait()
	late := grant(`{"kind":"recognition","session":"dictation-5"}`)
	if late.Warm || late.MaxSeconds != 255 {
		t.Fatalf("the stream is not bounded by what is left, or a key was warm with no note: %+v", late)
	}
	left(0)
	// The owner is told the allowance is held, not used up, and is promised
	// no time: it comes back only if the report arrives.
	if st := s.recognitionStatus(); st["available"] != false || st["reason"] != heldReason || st["back_at"] != nil {
		t.Fatalf("a standing hold looks like the day's limit, or promises a time: %v", st)
	}
	// A grant an earlier service made ahead of a tap, with no hold, never
	// reported, is waived once its open window and the hosts' retries
	// pass: its key was never handed over at a tap.
	const legacySeconds = 120
	s.meter.Lock()
	u, err := s.usageAt(time.Now())
	if err == nil {
		u.Grants[late.ID].Held = time.Now().Add(-time.Duration(late.MaxSeconds)*time.Second - reportGrace - time.Second)
		u.Grants[strings.Repeat("a", 32)] = &heldGrant{Device: d.ID, Seconds: legacySeconds, Minted: time.Now().Add(-voice.GrantOpenWindow - legacyReportGrace - time.Second)}
		err = save(s.usagePath(), u)
	}
	s.meter.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	report(late.ID, "dictation-5", 10, true)
	left(0)
	if st := s.recognitionStatus(); st["reason"] != "this month's US$30 Soniox budget is spent" || st["back_at"] == nil {
		t.Fatalf("an expired hold is not final: %v", st)
	}
	wait()
	c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"dictation-6"}`), 503)
	// The next write settles both, once (one that charges nothing).
	if !s.reserveOK(0, 0) {
		t.Fatal("the write was refused")
	}
	if u, err := s.usageAt(time.Now()); err != nil || len(u.Grants) != 0 || u.Samples != 600*voice.SampleRate || len(u.Waived) != 1 {
		t.Fatalf("an unreported legacy grant was charged, or grants were left in the book: %d samples, %+v, waived %+v", u.Samples, u.Grants, u.Waived)
	}
	if !strings.Contains(logged.String(), "waived, its 120 s not charged") || !strings.Contains(logged.String(), "the 255 s held on") {
		t.Fatal("the settlements were not logged")
	}

	// Speech: the first paragraph of a finished reply this device has
	// been served, in its chosen voice, as a Google request.
	c.sync("device", dev)
	s.mu.Lock()
	l := s.sessions[d.ID]
	s.mu.Unlock()
	l.mu.Lock()
	l.messages = []record{
		{"from": "agent", "id": "m1", "text": "Both routes finish by the river.\n\nThe ridge is longer."},
		{"from": "agent", "id": "m2", "text": "Still writing", "live": true},
	}
	l.mu.Unlock()
	c.call("POST", "voice/credential", []byte(`{"kind":"speech","thread":"scratch","message":"m2"}`), 422)
	c.call("POST", "voice/credential", []byte(`{"kind":"speech","thread":"other","message":"m1"}`), 422)
	var sg voice.Grant
	if json.Unmarshal(c.call("POST", "voice/credential", []byte(`{"kind":"speech","thread":"scratch","message":"m1","grant":"g1"}`), 200), &sg) != nil {
		t.Fatal("unreadable speech grant")
	}
	if sg.Provider != "google" || sg.Header["X-Goog-Api-Key"] != serviceGoogle || sg.Field != "audioContent" ||
		!strings.HasPrefix(sg.URL, "https://texttospeech.googleapis.com/") || !strings.Contains(sg.Body, "Both routes finish by the river.") || strings.Contains(sg.Body, "ridge") {
		t.Fatalf("wrong speech grant: %+v", sg)
	}
	if sg.ID != "g1" {
		t.Fatalf("the grant is named by the pad's id, not %q", sg.ID)
	}
	if u, err := s.usageAt(time.Now()); err != nil || u.Characters != len("Both routes finish by the river.") {
		t.Fatalf("speech characters not reserved: %+v", u)
	}
	// The relay of that grant, after the direct fetch failed, takes over the
	// grant's charge rather than add one; a second claim of it, or of a
	// grant no one made, finds nothing and is charged afresh
	// (voicebudget_test.go settles each path).
	if s.grants.claim(d.ID, "g1") == nil || s.grants.claim(d.ID, "g1") != nil || s.grants.claim(d.ID, "g2") != nil {
		t.Fatal("a relayed fallback was charged twice, or a later one not at all")
	}
	// Speech is paced by device and kind: another message is no way round it.
	c.call("POST", "voice/credential", []byte(`{"kind":"speech","sample":true,"voice":"`+voice.Google{}.DefaultVoice()+`"}`), 429)
	advance(paces["speech"].every + 20*time.Millisecond)
	c.call("POST", "voice/credential", []byte(`{"kind":"speech","sample":true,"voice":"`+voice.Google{}.DefaultVoice()+`"}`), 200)
	advance(2*paces["speech"].every + 20*time.Millisecond)
	s.grants.take("other", "speech")
	if n := len(s.grants.buckets); n != 1 {
		t.Fatalf("%d pacing entries kept, want only the one in use", n)
	}

	// None of the keys is in a replica, a file the service wrote or its log.
	replicas := []struct {
		db *link
		q  string
	}{
		{l.chat, "SELECT COALESCE(group_concat(text),'') FROM message"},
		{l.chat, "SELECT COALESCE(group_concat(result),'') FROM ack"},
		{l.chat, "SELECT COALESCE(group_concat(title || summary || ask || detail),'') FROM topic"},
		{l.device, "SELECT COALESCE(group_concat(value),'') FROM pad_state"},
	}
	files, err := filepath.Glob(filepath.Join(root, "*"))
	if err != nil || len(files) < 2 {
		t.Fatal("the service wrote no files to check")
	}
	for _, secret := range []string{serviceSoniox, tempSoniox, serviceGoogle} {
		for _, r := range replicas {
			if strings.Contains(r.db.scalar(t, r.q), secret) {
				t.Fatalf("%s in a replica", secret)
			}
		}
		for _, f := range files {
			if filepath.Base(f) == "jevons.json" {
				continue // the test's own configuration holds the service keys
			}
			if b, _ := os.ReadFile(f); bytes.Contains(b, []byte(secret)) {
				t.Fatalf("%s written to %s", secret, filepath.Base(f))
			}
		}
		if strings.Contains(logged.String(), secret) {
			t.Fatalf("%s logged", secret)
		}
	}
}

// wakeService is a service with direct voice, a provider that only counts
// the keys it makes, and a paired device with chat.
func wakeService(t *testing.T) (*Server, client) {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Thread: "scratch", Soniox: serviceSoniox, Speech: serviceGoogle,
		Connection: conversation.Credential{Origin: "http://127.0.0.1:1", EnvironmentID: "lab", AccessToken: "synthetic", ExpiresAt: time.Now().Add(time.Hour)}}
	if err := save(filepath.Join(root, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	fake := &fakeGranter{}
	s.granter = fake
	httpServer := httptest.NewServer(s)
	t.Cleanup(httpServer.Close)
	code, err := s.registry.Issue()
	if err != nil {
		t.Fatal(err)
	}
	d, token, err := s.registry.redeem(code, "Lab")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.registry.Set(d.ID, "on"); err != nil {
		t.Fatal(err)
	}
	c := client{t: t, url: httpServer.URL, token: token}
	return s, c
}

// A near-miss is heard again with a start message that names nothing. A
// term for the wake word makes the provider write a near name as that word.
// The key kept warm for a dictation stays for the dictation, and the clip's
// seconds are charged so the hold does not stand.
func TestWakeRehearBrief(t *testing.T) {
	s, c := wakeService(t)
	fake := s.granter.(*fakeGranter)
	defer func(was map[string]pace) { paces = was }(paces)
	paces = map[string]pace{
		"recognition": {burst: 1, every: 200 * time.Millisecond},
		"speech":      {burst: 1, every: 200 * time.Millisecond},
		"likely":      {burst: 1, every: 200 * time.Millisecond},
		"wake":        {burst: 1, every: 200 * time.Millisecond},
	}
	advance := paceClock(s)
	wait := func() { advance(paces["recognition"].every + 20*time.Millisecond) }
	if body := c.call("POST", "voice/credential", []byte(`{"kind":"recognition"}`), 204); len(body) != 0 || fake.calls() != 1 {
		t.Fatalf("dictation was not kept warm: %q, %d keys", body, fake.calls())
	}
	wait()
	var g voice.Grant
	if json.Unmarshal(c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"wake-1","wake":true}`), 200), &g) != nil || g.Warm || fake.calls() != 2 {
		t.Fatalf("a near-miss took the warm key or minted none: warm %v, %d keys, %+v", g.Warm, fake.calls(), g)
	}
	_, args := fake.last()
	if args.MaxSeconds != wakeSeconds || g.MaxSeconds != wakeSeconds {
		t.Fatalf("a near-miss's key streams for %d s, its grant says %d", args.MaxSeconds, g.MaxSeconds)
	}
	if len(args.Brief.Terms) != 0 || args.Brief.Topic != "" || len(args.Brief.Facts) != 0 || len(args.Brief.LearnedTerms) != 0 || len(args.Brief.ReplyTerms) != 0 {
		t.Fatalf("the room snippet was given a brief: %+v", args.Brief)
	}
	start, err := voice.SonioxStart(args.Brief)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(start, "Jevons") || strings.Contains(start, `"context"`) || strings.Contains(start, `"text"`) || strings.Contains(start, `"general"`) {
		t.Fatalf("start message names something: %s", start)
	}
	b, _ := json.Marshal(dictationReport{Grant: g.ID, Session: "wake-1", Seconds: 3, Ended: true})
	c.call("POST", "voice/dictation", b, 204)
	if got := 600 - heardToday(t, s); got != 597 {
		t.Fatalf("the clip was not charged, or the hold was kept: %d s left", got)
	}
	wait()
	var next voice.Grant
	if json.Unmarshal(c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"dictation-1"}`), 200), &next) != nil || !next.Warm || fake.calls() != 2 {
		t.Fatalf("the dictation's warm key was spent on the near-miss: warm %v, %d keys", next.Warm, fake.calls())
	}
}

// Talk that sounds like the name must cost the owner's dictation nothing:
// near-misses have their own keys and pace. A room full of them leaves a
// dictation its whole pace, and is itself
// stopped by its own cap and pace.
func TestNearMissesLeaveDictationItsKeys(t *testing.T) {
	s, c := wakeService(t)
	defer func(was map[string]pace) { paces = was }(paces)
	paces = map[string]pace{
		"recognition": {burst: 3, every: time.Hour},
		"wake":        {burst: maxLiveWakeKeys + 1, every: time.Hour},
		"context":     {burst: 1, every: time.Hour},
		"likely":      {burst: 1, every: time.Hour},
	}
	ask := func(body string, want int) []byte {
		t.Helper()
		return c.call("POST", "voice/credential", []byte(body), want)
	}
	var first voice.Grant
	for i := range maxLiveWakeKeys {
		body := ask(fmt.Sprintf(`{"kind":"recognition","session":"wake-%d","wake":true}`, i), 200)
		if i == 0 && json.Unmarshal(body, &first) != nil {
			t.Fatalf("not a grant: %s", body)
		}
	}
	// A host's report that it has finished gives back the seconds, never the
	// key's place: the key streams for its life whatever the host says.
	ended, _ := json.Marshal(dictationReport{Grant: first.ID, Session: "wake-0", Seconds: 1, Ended: true})
	c.call("POST", "voice/dictation", ended, 204)
	if got := ask(`{"kind":"recognition","session":"wake-over","wake":true}`, 429); !strings.Contains(string(got), `"quiet":true`) {
		t.Fatalf("a near-miss past the cap was not refused quietly: %s", got)
	}
	for i := range 3 {
		ask(fmt.Sprintf(`{"kind":"recognition","session":"dictation-%d"}`, i), 200)
	}
	// Past its life a wake key stops counting; dictation's own pace is spent.
	ageKeys(t, s, wakeKeyLife)
	ask(`{"kind":"recognition","session":"wake-again","wake":true}`, 200)
	ask(`{"kind":"recognition","session":"dictation-over"}`, 429)
	// The wake pace is spent: refused, quietly, and nothing stays held.
	ageKeys(t, s, wakeKeyLife)
	left := s.secondsLeft()
	if got := ask(`{"kind":"recognition","session":"wake-paced","wake":true}`, 429); !strings.Contains(string(got), "too often") {
		t.Fatalf("near-misses are not paced: %s", got)
	}
	if s.secondsLeft() != left {
		t.Fatalf("a paced near-miss stayed charged: %d s left, was %d", s.secondsLeft(), left)
	}
}
