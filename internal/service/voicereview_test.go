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
	if r.charged() != 0 {
		t.Fatalf("a retired path charged %d", r.charged())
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
		r.s.forgetSamples()
		r.speak("/v1/speech/sample", func(a *action) { a.Body.Voice = r.chosen })
		r.s.lends(&voice.Grant{Provider: "soniox"})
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

// A pad's own string reaches a log bounded and quoted.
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

	// A kind of credential no service issues is logged bounded, too.
	r.c.call("POST", "voice/credential", []byte(`{"kind":"`+strings.Repeat("k", 3000)+`"}`), 400)
	if strings.Contains(logged.String(), strings.Repeat("k", 200)) {
		t.Fatal("a long kind reached the log whole")
	}
}
