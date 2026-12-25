// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/marcelocantos/jevons/internal/voice"
)

// The follow-ups of the review of the voice control plane (4f98121f4..d819f158f):
// what a device writes is untrusted, its clock and its strings included, and
// what the service remembers of it is in memory.

// rescan reads the pad's speech_fetch rows now, as a sync does.
func (r *grantRig) rescan() {
	r.t.Helper()
	r.c.sync("device", r.dev)
	r.l.mu.Lock()
	defer r.l.mu.Unlock()
	if err := r.l.takeSpeechFetches(time.Now()); err != nil {
		r.t.Fatal(err)
	}
}

// restart is the service starting again: it remembers no row as settled, and
// holds no grant. The pad's rows stay.
func (r *grantRig) restart() {
	r.t.Helper()
	r.l.mu.Lock()
	r.l.fetchesTaken = nil
	r.l.mu.Unlock()
	r.s.grants.mu.Lock()
	r.s.grants.spoken, r.s.grants.unnamed = nil, nil
	r.s.grants.mu.Unlock()
}

func (r *grantRig) writeFetch(id, grant string, outcome string, code int, at int64) {
	r.t.Helper()
	r.dev.write(r.t, "INSERT INTO speech_fetch(id,grant_id,sample,voice,outcome,code,at) VALUES(?,?,1,?,?,?,?)", id, grant, r.chosen, outcome, code, at)
}

// The service forgets what it settled when it restarts, and the pad's rows of
// the last half hour are read again. A row is the pad's account of a fetch
// made before the grants of this run, so it settles none of them: a row that
// names a grant names one of the old run (the pad's ids are its own, each
// used once), and not the unnamed grant its words happen to be as long as
// (the time of the row is all there is to tell them apart); and a replayed
// 429 does not stop hosted speech for every pad.
func TestAnOldSpeechFetchRowAfterARestartSettlesNothingNew(t *testing.T) {
	logged := captureLog(t)
	r := newGrantRig(t)
	n := utf8.RuneCountInString(voice.SampleText)
	old := time.Now().Add(-time.Minute).UnixMilli()
	r.writeFetch("old-unnamed", "", "failed", 429, old)
	r.writeFetch("old-named", "was", "failed", 429, old)
	r.c.sync("device", r.dev)
	r.restart()
	r.sample("")
	r.sample("a")
	r.rescan()
	if r.pendingUnnamed() != 1 || r.pending() != 1 || r.charged() != 2*n {
		t.Fatalf("old rows settled new grants: %d unnamed and %d named pending, %d charged, want 1, 1 and %d", r.pendingUnnamed(), r.pending(), r.charged(), 2*n)
	}
	if why := r.s.speechCappedWords(time.Now()); why != "" {
		t.Fatalf("a replayed 429 stopped hosted speech: %s", why)
	}
	if got := strings.Count(logged.String(), "written before the grant it would settle"); got != 1 {
		t.Fatalf("%d lines said an old row was left, want 1 (the unnamed one; a named row names a grant of the old run):\n%s", got, logged.String())
	}
	// Read again, the same rows say nothing more.
	r.rescan()
	if got := strings.Count(logged.String(), "written before the grant it would settle"); got != 1 {
		t.Fatalf("a row read again was logged again: %d lines", got)
	}
	// What the pad wrote after the grants settles them, in the same run.
	now := time.Now().UnixMilli()
	r.writeFetch("new-unnamed", "", "failed", 500, now)
	r.writeFetch("new-named", "a", "failed", 500, now)
	r.rescan()
	if r.pendingUnnamed() != 0 || r.pending() != 0 || r.charged() != 0 {
		t.Fatalf("true reports left grants: %d unnamed and %d named pending, %d charged", r.pendingUnnamed(), r.pending(), r.charged())
	}
}

// A pad's clock a few seconds slow does not make its true report look old.
func TestASlowPadClockStillSettlesItsGrant(t *testing.T) {
	r := newGrantRig(t)
	r.sample("a")
	r.writeFetch("f1", "a", "failed", 500, time.Now().Add(-2*time.Second).UnixMilli())
	r.rescan()
	if r.pending() != 0 || r.charged() != 0 {
		t.Fatalf("a report from a slow clock: %d pending, %d charged", r.pending(), r.charged())
	}
}

// A row dated ahead of the service's clock is not taken: it is logged once,
// not remembered (the set of rows settled stays as small as the rows the
// service takes), and taken when the service's clock reaches it. The rows
// read and remembered at once are bounded.
func TestAFutureDatedSpeechFetchRowIsLeftAloneAndTheTakenSetIsBounded(t *testing.T) {
	logged := captureLog(t)
	r := newGrantRig(t)
	r.sample("")
	r.writeFetch("ahead", "", "failed", 500, time.Now().Add(time.Hour).UnixMilli())
	r.c.sync("device", r.dev)
	for range 3 {
		r.rescan()
	}
	r.l.mu.Lock()
	taken := len(r.l.fetchesTaken)
	r.l.mu.Unlock()
	if r.pendingUnnamed() != 1 || taken != 0 {
		t.Fatalf("a row dated an hour ahead: %d unnamed pending, %d remembered", r.pendingUnnamed(), taken)
	}
	if got := strings.Count(logged.String(), "dated"); got != 1 || !strings.Contains(logged.String(), `speech fetch "ahead": dated`) {
		t.Fatalf("a skipped row logged %d times:\n%s", got, logged.String())
	}
	// A flood of rows within the window.
	r.dev.write(t, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 700)
		INSERT INTO speech_fetch(id,grant_id,sample,voice,outcome,code,at) SELECT 'flood'||i,'',1,'v','made',0,? FROM n`, time.Now().UnixMilli())
	r.c.sync("device", r.dev)
	r.rescan()
	r.l.mu.Lock()
	taken = len(r.l.fetchesTaken)
	r.l.mu.Unlock()
	if taken > maxSpeechFetches {
		t.Fatalf("%d rows remembered, at most %d", taken, maxSpeechFetches)
	}
	if got := strings.Count(logged.String(), "speech fetch accounts that name no grant in"); got != 1 {
		t.Fatalf("the flood was logged %d times", got)
	}
	// An id too long to be one is not remembered at all.
	r.writeFetch(strings.Repeat("x", 100_000), "", "made", 0, time.Now().UnixMilli())
	r.c.sync("device", r.dev)
	r.rescan()
	if strings.Contains(logged.String(), strings.Repeat("x", 200)) {
		t.Fatal("a long id reached the log whole")
	}
}

// A setting row dated ahead of the service's clock does not stand over the
// choices made on any pad until the clock reaches it; one a little ahead is
// taken, a value that is not JSON is logged, and a setting of the pad's own
// (not a voice choice) is held to the same rule.
func TestASettingDatedAheadDoesNotPinTheChoice(t *testing.T) {
	logged := captureLog(t)
	f := isolatedT3(t)
	a, b := pairPad(t, &f, "Fold"), pairPad(t, &f, "iPad")
	set := func(p topicPad, name, value string, at int64) {
		p.dev.write(t, "INSERT INTO setting(name,value,at) VALUES(?,?,?) ON CONFLICT(name) DO UPDATE SET value=excluded.value, at=excluded.at", name, value, at)
		p.both()
	}
	const hour = 3_600_000
	now := time.Now().UnixMilli()
	set(a, "jevonsVoiceRecognition", `"hosted"`, now)
	b.check("SELECT json_extract(value,'$.recognition') FROM voice_settings", "hosted")
	set(a, "jevonsVoiceRecognition", `"network"`, now+hour)
	b.check("SELECT json_extract(value,'$.recognition') FROM voice_settings", "hosted")
	// A choice made on the other pad, since, stands as any later choice does.
	set(b, "jevonsVoiceRecognition", `"device"`, now+10)
	a.check("SELECT json_extract(value,'$.recognition') FROM voice_settings", "device")
	b.check("SELECT json_extract(value,'$.recognition') FROM voice_settings", "device")
	// A little ahead is a clock a little fast: taken.
	set(a, "jevonsVoicePause", "6", now+30_000)
	b.check("SELECT json_extract(value,'$.pause') FROM voice_settings", "6")
	// The pad's own settings are held to the same rule.
	set(a, "jevonsSomethingElse", `1`, now+hour)
	a.check("SELECT count(*) FROM remembered WHERE source='setting' AND key='jevonsSomethingElse'", "0")
	set(a, "jevonsSomethingElse", `2`, now)
	a.check("SELECT value FROM remembered WHERE source='setting' AND key='jevonsSomethingElse'", `{"name":"jevonsSomethingElse","value":"2","at":`+strconv.FormatInt(now, 10)+`}`)
	if got := strings.Count(logged.String(), `voice setting "recognition": dated`); got != 1 {
		t.Fatalf("the row dated ahead logged %d times:\n%s", got, logged.String())
	}
	// A value that is not JSON is logged once, not taken.
	set(a, "jevonsVoiceFallback", `{not json`, now+20)
	set(a, "jevonsVoiceFallback", `{not json`, now+20)
	b.check("SELECT coalesce(json_extract(value,'$.fallback'),'unset') FROM voice_settings", "unset")
	if got := strings.Count(logged.String(), "voice setting fallback: not a value"); got != 1 {
		t.Fatalf("a malformed value logged %d times:\n%s", got, logged.String())
	}
}

// What a pad may still ask for by a request row is the relayed speech and the
// picture upload, and nothing else: every path retired for a row of its own
// is answered 404, whatever its body.
func TestRetiredRequestPathsAreUnavailable(t *testing.T) {
	r := newGrantRig(t)
	retired := []string{
		"GET /v1/recognition/status", "GET /v1/speech/status", "POST /v1/speech/voice", "GET /v1/speech/voices",
		"POST /v1/speech/direct", "POST /v1/speech/words", "POST /v1/voice/settings", "POST /v1/voice/credential",
		"POST /v1/voice/usage", "POST /v1/thread/send", "POST /v1/thread/edit", "GET /v1/topics",
		"POST /v1/topics/answer", "POST /v1/topics/select", "POST /v1/topics/deselect", "POST /v1/topics/snooze",
		"POST /v1/topics/wake", "POST /v1/chat/open", "GET /v1/chat/open",
	}
	for i, route := range retired {
		method, path, _ := strings.Cut(route, " ")
		if requestable(method, path) {
			t.Errorf("%s is requestable", route)
		}
		r.dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('lab',?,?,?)", "request/retired"+strconv.Itoa(i),
			`{"method":"`+method+`","path":"`+path+`","body":{"thread":"scratch","key":"k","text":"hello","voice":"`+r.chosen+`","kind":"speech","sample":true}}`, time.Now().UnixMilli()+int64(i))
	}
	for _, route := range []string{"POST /v1/speech", "POST /v1/speech/sample", "POST /v1/thread/attachment", "POST /v1/thread/attachment/crop", "POST /v1/thread/attachment/discard"} {
		method, path, _ := strings.Cut(route, " ")
		if !requestable(method, path+"?x=1") {
			t.Errorf("%s is not requestable", route)
		}
	}
	r.c.sync("device", r.dev)
	for i, route := range retired {
		got := r.l.chat.scalar(t, "SELECT status||' '||result FROM ack WHERE id='retired"+strconv.Itoa(i)+"'")
		if got != `404 "This action is unavailable."` {
			t.Errorf("%s answered %q", route, got)
		}
	}
	if r.pending() != 0 || r.pendingUnnamed() != 0 || r.charged() != 0 {
		t.Fatalf("a retired path granted or charged: %d, %d, %d", r.pending(), r.pendingUnnamed(), r.charged())
	}
}

// The hosted speech key is read through speechKey and nowhere else: a read
// of it elsewhere races the budget projection (the lock covered one reader of
// four), so the source is held to it, and requests made while the key changes
// run under the race detector.
func TestTheSpeechKeyIsReadOnlyThroughItsAccessor(t *testing.T) {
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	read := regexp.MustCompile(`(?m)^[^/\n]*\bconfig\.Speech\b`)
	copied := regexp.MustCompile(`(?m):=\s*\w+\.config\s*$`)
	reads := 0
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".go") || strings.HasSuffix(f.Name(), "_test.go") {
			continue
		}
		b, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		reads += len(read.FindAll(b, -1))
		if copied.Match(b) {
			t.Errorf("%s copies the whole config, Speech with it, outside the lock", f.Name())
		}
	}
	if reads != 1 {
		t.Fatalf("%d reads of config.Speech in the service, want the one in speechKey", reads)
	}

	r := newGrantRig(t)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range 300 {
			key := serviceGoogle
			if i%2 == 1 {
				key = ""
			}
			setSpeechKey(r.s, key)
		}
	}()
	for range 100 {
		r.uncap()
		r.perform("/v1/speech/sample", func(a *action) { a.Body.Voice = r.chosen })
		r.s.grant(t.Context(), r.l.user.dev.ID, &credentialRequest{Kind: "speech", Sample: true, Voice: r.chosen}, voice.SampleText, r.chosen, r.l)
		r.s.makeVoiceCaps()
	}
	wg.Wait()
}

// The capabilities made by a pad's first ask and by the budget projection are
// kept one at a time: whichever read the usage book last keeps what it read.
func TestTheCapabilitiesKeptAreTheLastMade(t *testing.T) {
	s := recognitionServer(t)
	setSpeechKey(s, serviceGoogle)
	for i := range 200 {
		var wg sync.WaitGroup
		for j := range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if j == 0 {
					setSpeechKey(s, "")
				}
				s.noteVoiceCaps()
			}()
		}
		wg.Wait()
		// The key is now off for good; whatever order the makers ran in, what
		// is kept says so.
		s.voice.mu.Lock()
		shown := s.voice.capsShown
		s.voice.mu.Unlock()
		caps := s.makeVoiceCaps()
		if want := encoded([]any{caps.recognition, caps.speech, caps.voices}); shown != want {
			t.Fatalf("round %d kept stale capabilities: speech is now %v", i, caps.speech)
		}
		setSpeechKey(s, serviceGoogle)
		s.noteVoiceCaps()
	}
}

// A pad's own string reaches a log bounded and quoted, and a report that
// names no grant is not a request for a spoken form.
func TestAPadsStringsReachTheLogBoundedAndQuoted(t *testing.T) {
	logged := captureLog(t)
	r := newGrantRig(t)
	long := strings.Repeat("m", 50_000) + "\nFORGED LINE"
	r.l.mu.Lock()
	words := r.l.spokenWords(r.s.config.Thread, long, r.s.config.Thread)
	r.l.mu.Unlock()
	if words != "" {
		t.Fatalf("words for a reply that is not there: %q", words)
	}
	out := logged.String()
	if len(out) > 1000 || strings.Contains(out, "\nFORGED LINE") || !strings.Contains(out, `"mmmm`) || !strings.Contains(out, "…") {
		t.Fatalf("a long message id reached the log: %d bytes:\n%.400s", len(out), out)
	}
	if got := logText("a\x00b\nc"); got != `"a\x00b\nc"` {
		t.Fatalf("logText: %s", got)
	}

	if got := logField("a b\nc\x00" + strings.Repeat("z", 500)); strings.ContainsAny(got, " \n\x00") || utf8.RuneCountInString(got) > logTextRunes+1 || !strings.HasPrefix(got, "a?b?c?zzz") {
		t.Fatalf("logField: %q", got)
	}

	// A nameless report of a reply the pad no longer has is not a request.
	before := logged.Len()
	r.sample("")
	r.fetch(speechFetch{id: "x", thread: r.s.config.Thread, message: "gone", made: true})
	if got := logged.String()[before:]; strings.Contains(got, "no spoken form") {
		t.Fatalf("a nameless report logged as a request:\n%s", got)
	}
	// A kind of credential no service issues is logged bounded, too.
	r.c.call("POST", "voice/credential", []byte(`{"kind":"`+strings.Repeat("k", 3000)+`"}`), 400)
	if strings.Contains(logged.String(), strings.Repeat("k", 200)) {
		t.Fatal("a long kind reached the log whole")
	}
}
