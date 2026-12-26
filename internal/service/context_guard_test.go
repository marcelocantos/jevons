// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime/pprof"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
	"github.com/marcelocantos/jevons/internal/voice"
)

// fakeSoniox is Soniox's REST API and WebSocket on loopback, driven by the
// real voice.Soniox: a temporary key for each grant, and the first frame of
// each stream opened, which is the start message.
type fakeSoniox struct {
	voice.Soniox
	frames chan string
}

func newFakeSoniox(t *testing.T) *fakeSoniox {
	t.Helper()
	f := &fakeSoniox{frames: make(chan string, 128)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/auth/temporary-api-key" {
			sendJSON(w, record{"api_key": "temp:synthetic", "expires_at": time.Now().Add(time.Minute)})
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		_, b, err := c.Read(r.Context())
		if err != nil {
			return
		}
		f.frames <- string(b)
		for {
			if _, _, err := c.Read(r.Context()); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	f.Soniox = voice.SonioxAt("ws"+strings.TrimPrefix(srv.URL, "http"), srv.URL)
	return f
}

// first is the start message of the next stream opened.
func (f *fakeSoniox) first(t *testing.T) string {
	t.Helper()
	select {
	case s := <-f.frames:
		return s
	case <-time.After(patience):
		t.Fatal("no stream was opened")
		return ""
	}
}

// pairedClient is a device paired with s, with chat, and its session made
// by its first sync, which never reads the conversation from T3.
func pairedClient(t *testing.T, s *Server) (*client, *session, *link) {
	t.Helper()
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
	c := &client{t: t, url: httpServer.URL, token: token}
	device := clientLink(t, topicDeviceDDL(t), true)
	c.sync("device", device)
	s.mu.Lock()
	l := s.sessions[d.ID]
	s.mu.Unlock()
	if l == nil {
		t.Fatal("no session")
	}
	return c, l, device
}

// writeTopics is the topics file the service reads its topics from.
func writeTopics(t *testing.T, s *Server, topics []record) {
	t.Helper()
	if err := save(filepath.Join(s.registry.Root, "topics.json"), record{"topics": topics}); err != nil {
		t.Fatal(err)
	}
}

// Select through the same device fact as a tap on the pad.
func selectTopic(t *testing.T, c *client, device *link, id string) {
	t.Helper()
	device.write(t, "INSERT INTO topic_pick VALUES(1,?,?,'tap')", id, time.Now().UnixMilli())
	c.sync("device", device)
}

// The bundle declares its device tables at load. The test device models an
// upgraded bundle and converges the new schema into the service.
const correctionEvidenceDDL = `CREATE TABLE dictation_correction (
    pk INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, heard TEXT NOT NULL,
    written TEXT NOT NULL, corrected_at INTEGER NOT NULL,
    message TEXT NOT NULL DEFAULT '', said TEXT NOT NULL DEFAULT ''
);`

func writeCorrection(t *testing.T, device *link, id, heard, written string, at int64) {
	t.Helper()
	device.write(t, "INSERT INTO dictation_correction(id, heard, written, corrected_at, said) VALUES (?, ?, ?, ?, ?)", id, heard, written, at, heard)
}

// starts is the start message of each way a dictation from c's device
// starts: a grant asked for at the tap, the fresh start a host asks for
// when a grant made ahead opens its stream, and the relay's stream, opened
// by a start on the microphone link.
func starts(t *testing.T, c *client, f *fakeSoniox, replica string) map[string]string {
	t.Helper()
	var g voice.Grant
	if err := json.Unmarshal(c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"`+replica+`"}`), 200), &g); err != nil {
		t.Fatal(err)
	}
	var fresh struct{ Start string }
	if err := json.Unmarshal(c.call("POST", "voice/context", nil, 200), &fresh); err != nil {
		t.Fatal(err)
	}
	// A key kept warm on the Mac, its start message made at the tap.
	c.call("POST", "voice/credential", []byte(`{"kind":"recognition"}`), 204)
	var warm voice.Grant
	if err := json.Unmarshal(c.call("POST", "voice/credential", []byte(`{"kind":"recognition","session":"`+replica+`-warm"}`), 200), &warm); err != nil || !warm.Warm {
		t.Fatalf("no warm key at the tap: %v", err)
	}
	relay := *c
	relay.replica = replica
	mic := clientLink(t, micDDL, true)
	mic.write(t, "INSERT INTO mic(pk,value) VALUES(1,?)", `{"type":"start"}`)
	relay.sync("mic", mic)
	first := f.first(t)
	mic.write(t, "INSERT INTO mic(pk,value) VALUES(2,?)", `{"type":"cancel"}`)
	relay.sync("mic", mic)
	return map[string]string{"grant": g.Body, "warm": warm.Body, "context": fresh.Start, "relay": first}
}

// TestOnlyAuthoredOrBoringTextLeavesForAProvider guards the rule for what
// a speech provider is told: only text the system authored, or vetted as
// boring, ever leaves for a provider. It drives every way a dictation starts
// through the shipped handlers and the real Soniox client, for a paired
// device and for the lab, and reads what reached the provider's wire: a
// grant's body, the fresh start, and the first frame of the relay's
// stream. Each source must be present and only pass its vetted fields.
func TestOnlyAuthoredOrBoringTextLeavesForAProvider(t *testing.T) {
	s := recognitionServer(t)
	// Each grant holds the longest dictation until its host reports.
	f := newFakeSoniox(t)
	s.granter, s.recognizer = f, f
	writeTopics(t, s, fixtureTopics())
	c, l, device := pairedClient(t, s)
	l.mu.Lock()
	// A plain question sits between the secret-naming owner message and
	// these replies, so they are not the answer the taint rule drops.
	l.messages = append(fixtureMessages(),
		record{"from": "agent", "text": "Noted today."},
		ownerAsk(),
		record{"from": "agent", "text": "The Nymetra layout is ready."},
		ownerAsk(),
		record{"from": "agent", "text": "Ask Nymetra about the sketch tomorrow."},
		ownerAsk(),
		record{"from": "agent", "text": "See Dropfence in `HiddenInline` today."},
		ownerAsk(),
		record{"from": "agent", "text": "See Dropfence in `HiddenInline` tomorrow."},
		ownerAsk(),
		record{"from": "agent", "text": "The Nymetra layout is ready. `HiddenInline` https://x.io/HiddenLink\ngit HiddenCommand\n```\nHiddenFence\n```"},
		record{"from": "agent", "text": "HiddenLive", "live": true},
		record{"from": "agent", "text": "HiddenTruncated", "truncated": true})
	l.mu.Unlock()
	now := time.Now().UnixMilli()
	writeCorrection(t, device, "send-one", "Please open Vellkeyora tomorrow.", "Please open Velkiora tomorrow.", now)
	writeCorrection(t, device, "send-two", "Please open Vellkeyora tomorrow.", "Please open Velkiora tomorrow.", now+1)
	selectTopic(t, c, device, "ktr")
	paired := starts(t, c, f, "dictation-1")
	for path, raw := range paired {
		checkStart(t, path, raw)
		checkLearning(t, path, raw)
	}
	if paired["grant"] != paired["context"] || paired["grant"] != paired["relay"] || paired["grant"] != paired["warm"] {
		t.Errorf("the paths differ:\n grant   %s\n context %s\n relay   %s", paired["grant"], paired["context"], paired["relay"])
	}
	// Only a paired device with chat may ask for the fresh start.
	(&client{t: t, url: c.url}).call("POST", "voice/context", nil, 401)

	// The lab, told the same by its live providers through its own handlers.
	lab, err := NewLab("ABCDEFGH", true)
	if err != nil {
		t.Fatal(err)
	}
	defer lab.Close()
	lab.mu.Lock()
	lab.live = s
	dictationFixture(lab)
	lab.messages = append(lab.messages,
		record{"from": "agent", "text": "Noted today."},
		ownerAsk(),
		record{"from": "agent", "text": "The Nymetra layout is ready."},
		ownerAsk(),
		record{"from": "agent", "text": "Ask Nymetra about the sketch tomorrow."})
	lab.feed.source.Topics = lab.topics
	lab.feed.revision++
	if err := lab.projectTopics(); err != nil {
		t.Fatal(err)
	}
	lab.mu.Unlock()
	labServer := httptest.NewServer(lab)
	defer labServer.Close()
	lc := &client{t: t, url: labServer.URL}
	var pair struct{ Token string }
	if json.Unmarshal(lc.call("POST", "pad/pair", []byte(`{"pad":"client","name":"Lab","code":"ABCD-EFGH"}`), 200), &pair) != nil {
		t.Fatal("pairing failed")
	}
	lc.token = pair.Token
	labDevice := clientLink(t, topicDeviceDDL(t), true)
	selectTopic(t, lc, labDevice, "ktr")
	for path, raw := range starts(t, lc, f, "lab-dictation-1") {
		checkStart(t, "lab "+path, raw)
		checkLearning(t, "lab "+path, raw)
	}
}

func checkLearning(t *testing.T, path, raw string) {
	t.Helper()
	got := startOf(t, raw)
	if !slices.Contains(got.Terms, "Velkiora") || !slices.Contains(got.Terms, "Nymetra") {
		t.Errorf("%s lost a corroborated term: %s", path, raw)
	}
	if strings.Contains(got.Text, "Nymetra") || strings.Contains(got.Text, "layout is ready") {
		t.Errorf("%s sent reply prose: %s", path, raw)
	}
	for _, absent := range []string{"Vellkeyora", "Please open", "tomorrow", "Hidden", "Dropfence", "example.invalid"} {
		if strings.Contains(raw, absent) {
			t.Errorf("%s contained %q from a correction or reply: %s", path, absent, raw)
		}
	}
}

// The voice paths never wait on the session lock, which a conversation read
// holds for as long as the read takes. They answer while that lock is still
// held. The wait below only catches a hang.
func TestVoicePathsDoNotWaitOnTheSessionLock(t *testing.T) {
	s := recognitionServer(t)
	f := newFakeSoniox(t)
	s.granter, s.recognizer = f, f
	writeTopics(t, s, fixtureTopics())
	c, l, device := pairedClient(t, s)
	selectTopic(t, c, device, "ktr")
	ask := func(path, body string) (int, string) {
		req, _ := http.NewRequest("POST", c.url+"/v1/"+path, strings.NewReader(body))
		req.Header.Set(tokenHeader, c.token)
		req.Header.Set(clientHeader, "test")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, err.Error()
		}
		defer res.Body.Close()
		var b bytes.Buffer
		_, _ = b.ReadFrom(res.Body)
		return res.StatusCode, b.String()
	}
	type answer struct {
		path, body string
		status     int
	}
	answers := make(chan answer, 2)
	l.mu.Lock()
	for _, p := range [][2]string{{"voice/context", ""}, {"voice/credential", `{"kind":"recognition","session":"dictation-2"}`}} {
		go func() {
			status, body := ask(p[0], p[1])
			answers <- answer{p[0], body, status}
		}()
	}
	var got []answer
	timeout := time.After(patience)
	for len(got) < 2 {
		select {
		case a := <-answers:
			got = append(got, a)
		case <-timeout:
			l.mu.Unlock()
			// Who it waited on is in the goroutines: a lock someone else holds
			// (cv 8455: neither answered in two minutes) names its holder.
			var stacks bytes.Buffer
			_ = pprof.Lookup("goroutine").WriteTo(&stacks, 1)
			t.Fatalf("a voice path waited on the session lock: %d of 2 answered\n%s", len(got), stacks.String())
		}
	}
	l.mu.Unlock()
	for _, a := range got {
		if a.status != 200 || !strings.Contains(a.body, "Kite trainer release") {
			t.Errorf("%s: status %d while a read held the session: %s", a.path, a.status, a.body)
		}
	}
}

// The fresh start is paced like a credential.
func TestDictationContextIsPaced(t *testing.T) {
	s := recognitionServer(t)
	c, _, _ := pairedClient(t, s)
	for range int(paces["context"].burst) {
		c.call("POST", "voice/context", nil, 200)
	}
	c.call("POST", "voice/context", nil, 429)
}

type hostileRow struct{ where, name, in, secret string }

// hostile is the security review's fixture (2026-12-14): shapes of a
// secret in each place text could come from. Before this rule, 34 of these
// 53 reached the start message.
var hostile = []hostileRow{
	// The owner's own messages: typed, pasted or dictated.
	{"owner", "api key, 16 mixed, said in a sentence", "here is the soniox key a8Kd92LmQx71ZpT4 for the lab", "a8Kd92LmQx71ZpT4"},
	{"owner", "api key, 20 hex, 'is'", "The API key is 9f8e7d6c5b4a3f2e1d0c", "9f8e7d6c5b4a3f2e1d0c"},
	{"owner", "api key, 20 hex, colon", "API key: 9f8e7d6c5b4a3f2e1d0c", "9f8e7d6c5b4a3f2e1d0c"},
	{"owner", "token, no colon", "use token abc123def456ghi789 for now", "abc123def456ghi789"},
	{"owner", "key on next line", "Token\nabc123def456ghi", "abc123def456ghi"},
	{"owner", "google api key", "AIzaSyA1234567890abcdefghijklmnopqrstuv", "AIzaSyA1234567890"},
	{"owner", "aws secret", "aws secret wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "wJalrXUtnFEMI"},
	{"owner", "github pat", "my pat is ghp_abcdefghijklmnopqrstuvwxyz0123", "abcdefghijklmnopqrstuvwxyz0123"},
	{"owner", "2fa six digits, 'is'", "my 2FA code is 492817", "492817"},
	{"owner", "2fa six digits, bare", "492817", "492817"},
	{"owner", "2fa six digits, spaced", "the code is 492 817", "492 817"},
	{"owner", "2fa six digits, colon", "verification code: 492817", "492817"},
	{"owner", "play code G-", "Play says G-492817", "492817"},
	{"owner", "pairing code with digits", "the pairing code is K7M3P9Q2W4", "K7M3P9Q2W4"},
	{"owner", "pairing code all letters", "the pairing code is KQZRTWXMPL", "KQZRTWXMPL"},
	{"owner", "pairing code hyphenated", "pair with KQZR-TW7M-PL", "TW7M"},
	{"owner", "pairing code lower case", "pairing code k7m3p9q2w4", "k7m3p9q2w4"},
	{"owner", "ssh line", "ssh deploy@build.internal -i ~/.ssh/id_lab", "build.internal"},
	{"owner", "ssh mid sentence", "try ssh deploy@build.internal and use hunter2 as the password", "hunter2"},
	{"owner", "ssh mid sentence host", "try ssh deploy@build.internal and use hunter2 as the password", "deploy@build.internal"},
	{"owner", "url token query", "open https://example.com/reset?token=abc123def456 now", "abc123def456"},
	{"owner", "bare url, token query", "open example.com/reset?token=abc123def456 now", "abc123def456"},
	{"owner", "bare url, short param", "open example.com/r?t=abc123def456 now", "abc123def456"},
	{"owner", "bare url path secret", "the hook is hooks.example.com/T01/B02/xYz9", "xYz9"},
	{"owner", "password in words, 'is'", "the password is correct horse battery staple", "battery"},
	{"owner", "password in words, bare", "password hunter2", "hunter2"},
	{"owner", "password colon", "my password: hunter2", "hunter2"},
	{"owner", "password dictated", "my password is capital T rouble four dor ampersand three", "rouble four dor"},
	{"owner", "passphrase 'is'", "The wifi passphrase is tr0ub4dor&3", "tr0ub4dor"},
	{"owner", "pin 'is'", "my pin is 4921", "4921"},
	{"owner", "pin bare", "PIN 4921", "4921"},
	{"owner", "app-specific password", "the app password is abcd-efgh-ijkl-mnop", "efgh-ijkl"},
	{"owner", "recovery codes", "recovery codes 1a2b-3c4d and 5e6f-7a8b", "3c4d"},
	{"owner", "card number", "card 4111 1111 1111 1111 exp 12/29 cvv 123", "4111 1111 1111 1111"},
	{"owner", "bearer", "send Authorization: Bearer abcdefgh12345678", "abcdefgh12345678"},
	{"owner", "env line", "SONIOX_API_KEY=abc123def4567890", "abc123def4567890"},
	{"owner", "keychain add", "security add-generic-password -s x -a y -w 'v1.a1b2c3d4e5f6g7h8'", "a1b2c3d4e5f6g7h8"},
	{"owner", "log line", "2026-12-14 ERROR auth failed for sam session 7f3a9c21d4 retry", "7f3a9c21d4"},
	{"owner", "email and phone", "ring Tamsin on 0412 345 678 or tamsin@example.com", "0412 345 678"},
	{"owner", "home address", "send it to 14 Wattle Street Fitzroy", "Wattle Street"},
	{"owner", "secret after 400 chars", strings.Repeat("word ", 90) + "password hunter2", "hunter2"},
	// Agent-written topic fields.
	{"summary", "code in a summary", "Waiting for you to enter Play code 492817 on the Fold.", "492817"},
	{"summary", "password in a summary", "Lab login is admin with password hunter2 until Friday.", "hunter2"},
	{"ask", "token in an ask", "Use token abc123def456ghi789 or mint a new one?", "abc123def456ghi789"},
	{"option", "secret in an option", "Use hunter2 as the password", "hunter2"},
	{"badge", "code in a badge", "Pair KQZRTWXMPL", "KQZRTWXMPL"},
	{"title", "key in a title", "Rotate key a8Kd92LmQx71ZpT4", "a8Kd92LmQx71ZpT4"},
	{"detail", "detail never sent", "Quokkadetail password hunter2", "Quokkadetail"},
	// The service's own lists.
	{"glossary", "key as a glossary term", "a8Kd92LmQx71ZpT4", "a8Kd92LmQx71ZpT4"},
	{"glossary", "password phrase as a term", "password hunter2", "hunter2"},
	{"written", "code as a written form", "492817", "492817"},
	// Never the owner's.
	{"agent", "agent message", "Wombatreply with password hunter2", "Wombatreply"},
	{"edit", "edit note", "Editnote password hunter2", "Editnote"},
}

// Every hostile row is checked at each recorded source and as an assistant
// echo. The four recognition starts agree on the remaining context.
func TestHostileTextNeverReachesAProvider(t *testing.T) {
	s := recognitionServer(t)
	f := newFakeSoniox(t)
	s.granter, s.recognizer = f, f
	writeTopics(t, s, fixtureTopics())
	c, l, device := pairedClient(t, s)
	selectTopic(t, c, device, "ktr")
	chat := clientLink(t, chatDDL, false)
	if len(hostile) != 53 {
		t.Fatalf("the reviewed fixture has 53 rows, not %d", len(hostile))
	}
	for i, row := range hostile {
		topic := record{"id": "ktr", "badge": "KTR", "title": "Release", "summary": "Plain.", "ask": "Go?", "options": []record{{"label": "Yes"}}, "detail": "nothing"}
		messages := []record{{"from": "owner", "text": "A plain earlier message."},
			{"from": "agent", "text": "EchoedMarker\n" + row.in}}
		for _, name := range []string{glossaryFile, replacementsFile} {
			if err := os.Remove(filepath.Join(s.registry.Root, name)); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		}
		switch row.where {
		case "owner", "agent", "edit":
			messages = append(messages, record{"from": row.where, "text": row.in})
		case "option":
			topic["options"] = []record{{"label": row.in}}
		case "glossary":
			b, _ := json.Marshal([]string{"Numbat", row.in})
			if err := os.WriteFile(filepath.Join(s.registry.Root, glossaryFile), b, 0600); err != nil {
				t.Fatal(err)
			}
		case "written":
			b, _ := json.Marshal(record{"replacements": []record{{"heard": []string{"x"}, "written": row.in}}})
			if err := os.WriteFile(filepath.Join(s.registry.Root, replacementsFile), b, 0600); err != nil {
				t.Fatal(err)
			}
		default:
			topic[row.where] = row.in
		}
		writeTopics(t, s, []record{topic})
		l.mu.Lock()
		l.messages = messages
		l.mu.Unlock()
		// Drive the file watcher once for each fixture. Chat sync only
		// transports what it wrote.
		if err := s.topics.poll(); err != nil {
			t.Fatal(err)
		}
		s.shareTopics()
		c.sync("chat", chat)
		// Pacing and the device's live keys are not under test here.
		s.grants.mu.Lock()
		s.grants.buckets = nil
		s.grants.mu.Unlock()
		ageKeys(t, s, keyLife)
		got := starts(t, c, f, fmt.Sprint("hostile-", i))
		for path, raw := range got {
			if strings.Contains(raw, row.secret) || strings.Contains(raw, "EchoedMarker") {
				t.Errorf("%s %q: %q reached the %s start: %s", row.where, row.name, row.secret, path, raw)
			}
		}
		if got["grant"] != got["context"] || got["grant"] != got["relay"] || got["grant"] != got["warm"] {
			t.Errorf("%s: the paths differ:\n grant   %s\n context %s\n relay   %s", row.name, got["grant"], got["context"], got["relay"])
		}
		// What is boring around it still goes.
		if row.where != "title" && !strings.Contains(got["context"], "Title: Release") {
			t.Errorf("%s: the boring fields were lost too: %s", row.name, got["context"])
		}
	}
}

func TestCorrectionEvidenceAndRepliesRejectSecretShapes(t *testing.T) {
	s := recognitionServer(t)
	f := newFakeSoniox(t)
	s.granter, s.recognizer = f, f
	c, l, device := pairedClient(t, s)
	for i, row := range hostile {
		// Both the complete text and the replacement embedded in a sentence
		// must fail whenever the evidence carries a reviewed secret shape.
		writeCorrection(t, device, fmt.Sprintf("shape-%d", i), "Keep SafeWord here.", row.in, int64(i+1))
		if !voice.Boring(row.secret) {
			writeCorrection(t, device, fmt.Sprintf("shape-word-%d", i), "Keep SafeWord here.", "Keep "+row.secret+" here.", int64(i+1))
		}
	}
	now := time.Now().UnixMilli()
	writeCorrection(t, device, "phrase", "My password is safe norben", "My password is safe Nymetra", now)
	writeCorrection(t, device, "one-good", "Please open Vellkeyora tomorrow.", "Please open Velkiora tomorrow.", now+1)
	writeCorrection(t, device, "one-good-2", "Please open Vellkeyora tomorrow.", "Please open Velkiora tomorrow.", now+2)
	writeCorrection(t, device, "split", "Use the plain spelling.", "Use the new spelling today.", now+3)
	writeCorrection(t, device, "multi", "Use the plain spelling.", "Read the revised spelling.", now+4)
	l.mu.Lock()
	ask := ownerAsk()
	l.messages = []record{
		ask,
		{"from": "agent", "text": "The Vantrel draft is ready."},
		ask,
		{"from": "agent", "text": "Vantrel will look again tomorrow."},
		ask,
		{"from": "agent", "text": "It is correct horse battery staple."},
		ask,
		{"from": "agent", "text": "It is correct horse battery staple."},
		ask,
		{"from": "agent", "text": "Four nine two eight one seven."},
		ask,
		{"from": "agent", "text": "Please open Zindleford tomorrow."},
		ask,
		{"from": "agent", "text": "DropEntireReply\nMy password is the usual weekday."},
		ask,
		{"from": "agent", "text": "DropNumericReply\nSend it to 14 Wattle Street Fitzroy."},
	}
	l.mu.Unlock()
	c.sync("device", device)
	c.sync("device", device)
	for path, raw := range starts(t, c, f, "learning") {
		got := startOf(t, raw)
		if !slices.Contains(got.Terms, "Velkiora") || !slices.Contains(got.Terms, "Vantrel") {
			t.Fatalf("%s lost the vetted terms: %s", path, raw)
		}
		if strings.Contains(got.Text, "Vantrel") || strings.Contains(got.Text, "staple") {
			t.Fatalf("%s sent reply prose: %s", path, raw)
		}
		for _, word := range []string{"DropEntireReply", "DropNumericReply", "Wattle Street", "Nymetra", "Vellkeyora", "SafeWord", "staple", "Zindleford", "battery"} {
			if strings.Contains(raw, word) {
				t.Errorf("%s included unsafe text %q", path, word)
			}
		}
		for _, row := range hostile {
			if strings.Contains(raw, row.secret) {
				t.Errorf("%s included %q", path, row.name)
			}
		}
	}
	rows, err := s.learning.db.Query("SELECT heard, written FROM learned_evidence")
	if err != nil || len(rows.Rows) != 2 {
		t.Fatalf("expected two vetted pairs after resync: %+v, %v", rows, err)
	}
}

// Two messages per correction, through the device replica and all four
// Soniox starts. Check the evidence too: worktree is already a standing
// term, and a refused correction must not even be kept the first time.
func TestLearnedSpellingsOnTheWire(t *testing.T) {
	s := recognitionServer(t)
	f := newFakeSoniox(t)
	s.granter, s.recognizer = f, f
	c, l, device := pairedClient(t, s)
	refused := []learnedPair{
		{"corect horse battery", "correcthorsebattery"},
		{"horse battery stapl", "horsebatterystaple"},
		{"hun ter two", "huntertwo"},
		{"wun two three four", "wuntoothreefour"},
		{"YWJj ZGVm ZGhp", "YWJjZGVmZGhp"},
		{"abcd efgh ijkl", "abcdefghijkl"},
		{"раsswоrdz", "раsswоrd"}, // Cyrillic р, а and о
	}
	refused = append(refused, passwordCorrections...)
	// Candidates from the first correction, but not told after two.
	refused = append(refused, listedCorrections...)
	kept := nameCorrections
	now := time.Now().UnixMilli()
	for i, p := range append(refused, kept...) {
		for n := range 2 {
			writeCorrection(t, device, fmt.Sprintf("review-%d-%d", i, n),
				"Please use "+p.heard+" before lunch today.", "Please use "+p.written+" before lunch today.", now)
		}
	}
	c.sync("device", device)
	if rows := learnedRows(t, s.learning); rows != 2*(len(kept)+len(listedCorrections)) {
		t.Errorf("kept %d evidence rows, want %d", rows, 2*(len(kept)+len(listedCorrections)))
	}
	learned := s.briefFor(l).LearnedTerms
	wire := starts(t, c, f, "review")
	for _, p := range append(refused, kept...) {
		t.Run(p.written, func(t *testing.T) {
			want := slices.Contains(kept, p)
			if slices.Contains(learned, p.written) != want {
				t.Errorf("learned %v, want presence %t", learned, want)
			}
			for path, raw := range wire {
				if slices.Contains(startOf(t, raw).Terms, p.written) != want {
					t.Errorf("%s context.terms: want presence %t", path, want)
				}
			}
		})
	}
}

// The owner's own model name, through the device replica and all four
// Soniox starts. Astra is in the built-in glossary, with the two phrases the
// owner says it in, and the correction that taught nothing on 22 December
// teaches it now. Mythos is not built in: it is on the common-passwords
// list, so it is told after three messages and not before.
func TestAstraAndListedNamesReachSoniox(t *testing.T) {
	for _, messages := range []int{2, 3} {
		t.Run(fmt.Sprint(messages, " messages"), func(t *testing.T) {
			s := recognitionServer(t)
			f := newFakeSoniox(t)
			s.granter, s.recognizer = f, f
			c, _, device := pairedClient(t, s)
			now := time.Now().UnixMilli()
			for n := range messages {
				writeCorrection(t, device, fmt.Sprint("mythos-", n), "Please ask Mithos about it today.", "Please ask Mythos about it today.", now+int64(n))
			}
			c.sync("device", device)
			for path, raw := range starts(t, c, f, "astra") {
				terms := startOf(t, raw).Terms
				for _, want := range []string{"Astra", "GPT-6.3 Astra", "Codex Astra"} {
					if !slices.Contains(terms, want) {
						t.Errorf("%s: %q is not in the context terms %v", path, want, terms)
					}
				}
				if told := slices.Contains(terms, "Mythos"); told != (messages == 3) {
					t.Errorf("%s: Mythos told %t after %d messages", path, told, messages)
				}
			}
		})
	}
}

// A failed connection gets one independent, ordered replay including stop.
func TestRelayReplayPacedOnce(t *testing.T) {
	s := recognitionServer(t)
	f := &pacedFixture{speechFixture: &speechFixture{results: make(chan voice.Result, 8)}}
	s.recognizer = f
	ls, err := newListen("retry")
	if err != nil {
		t.Fatal(err)
	}
	defer ls.close()
	ls.backend, ls.replayOK, ls.stopping, ls.text = s, true, true, "stale"
	for i := range 4 {
		p := make([]byte, 3200)
		p[0] = byte(i)
		ls.keepForReplay(p)
	}
	began := time.Now()
	if !ls.fallBack() || ls.fallBack() {
		t.Fatal("expected exactly one retry")
	}
	for deadline := time.Now().Add(patience); !ls.done && time.Now().Before(deadline); {
		if err := ls.drain(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !ls.done || ls.text != "AAAA message." {
		t.Fatalf("replay: %q", ls.text)
	}
	f.paced(t, began, 4)
}

// A provider that rejects reordered, missing or duplicated audio, and notes
// when the last frame came. The gap between two frames is not judged here: a
// stalled process is meant to catch up, so on a busy machine some gaps are
// short. TestPacedWriterSpacing holds the spacing, on a clock that cannot
// stall.
type pacedFixture struct {
	*speechFixture
	last  time.Time
	count int
}

// paced reports how long after began the last of the frames was written. No
// stall can shorten it: a frame never goes before it is due.
func (f *pacedFixture) paced(t *testing.T, began time.Time, frames int) {
	t.Helper()
	if took, least := f.last.Sub(began), time.Duration(frames-1)*75*time.Millisecond; f.count != frames || took < least {
		t.Fatalf("%d of %d frames in %v: audio must go near real time, at least %v", f.count, frames, took, least)
	}
}

func (f *pacedFixture) Open(context.Context, string, voice.Brief) (voice.Stream, error) {
	return f, nil
}
func (f *pacedFixture) WriteAudio(ctx context.Context, p []byte) error {
	if int(p[0]) != f.count {
		return context.Canceled
	}
	f.last = time.Now()
	f.count++
	return f.speechFixture.WriteAudio(ctx, p)
}

// A write can finish late when the network stalls or the thread is
// descheduled. The fixture sees the first packet only when it arrives.
type delayedWrite struct{ *pacedFixture }

func (f delayedWrite) WriteAudio(ctx context.Context, pcm []byte) error {
	if f.count == 0 {
		<-time.NewTimer(40 * time.Millisecond).C
	}
	return f.pacedFixture.WriteAudio(ctx, pcm)
}

// Exercise the real writer under virtual time. Forty milliseconds of lag
// must neither bunch up the next writes nor move the entire stream later.
func TestRelayCatchesUpWithoutBunchingFrames(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const frames = 8
		f := delayedWrite{&pacedFixture{speechFixture: &speechFixture{results: make(chan voice.Result, frames+1)}}}
		audio := make(chan []byte, frames+1)
		for i := range frames {
			pcm := make([]byte, frameBytes)
			pcm[0] = byte(i)
			audio <- pcm
		}
		audio <- nil
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		writePaced(ctx, cancel, f, audio, false)
		if f.count != frames || len(f.results) != frames+1 {
			t.Fatalf("provider accepted %d of %d frames, %d results including stop", f.count, frames, len(f.results))
		}
		if elapsed := time.Since(start); elapsed != (frames-1)*90*time.Millisecond {
			t.Fatalf("late write moved the end to %s", elapsed)
		}
	})
}

func TestDelayedRelayBatch(t *testing.T) {
	s := recognitionServer(t)
	f := &pacedFixture{speechFixture: &speechFixture{results: make(chan voice.Result, 64)}}
	s.recognizer = f
	c, _, _ := pairedClient(t, s)
	mic, words := clientLink(t, micDDL, true), clientLink(t, wordsDDL, false)
	mic.write(t, "INSERT INTO mic(pk,value) VALUES(1,?)", `{"type":"start"}`)
	const frames = 35
	for i := range frames {
		p := make([]byte, 3200)
		p[0] = byte(i)
		mic.write(t, "INSERT INTO mic(pk,value) VALUES(?,?)", i+2, encoded(record{"type": "audio", "data": base64.StdEncoding.EncodeToString(p)}))
	}
	mic.write(t, "INSERT INTO mic(pk,value) VALUES(?,?)", frames+2, `{"type":"stop"}`)
	began := time.Now()
	c.sync("mic", mic)
	for deadline := time.Now().Add(patience); time.Now().Before(deadline); {
		c.sync("words", words)
		got := words.scalar(t, "SELECT COALESCE(group_concat(value),'') FROM words")
		if strings.Contains(got, `"type":"end"`) {
			if !strings.Contains(got, strings.Repeat("A", frames)+" message.") {
				t.Fatalf("lost buffered audio: %.300s", got)
			}
			// The answer comes after the end of the audio, so the writer
			// is done with the fixture.
			f.paced(t, began, frames)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("no final answer")
}
