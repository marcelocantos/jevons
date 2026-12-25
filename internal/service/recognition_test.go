// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
	"github.com/marcelocantos/jevons/internal/voice"
)

// Words in the fixture that must never reach a recogniser: a topic's
// detail, an unselected topic, the owner's messages, a sensitive agent reply, a
// URL, code and a secret.
const (
	detailMarker = "Quokkadetail"
	otherMarker  = "Numbatthing"
	ownerMarker  = "Wallabyowner"
	olderMarker  = "Bilbyword"
	agentMarker  = "Wombatreply"
	urlMarker    = "example.invalid"
	codeMarker   = "makegatenow"
	secretValue  = "hunter2"
)

func recognitionServer(t *testing.T) *Server {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Thread: "scratch", Soniox: serviceSoniox,
		Connection: conversation.Credential{Origin: "http://127.0.0.1:1", EnvironmentID: "lab", AccessToken: "synthetic", ExpiresAt: time.Now().Add(time.Hour)}}
	if err := save(filepath.Join(root, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func TestLearnedTermsRankAndSurviveRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recognition.db")
	oldMask := syscall.Umask(0)
	r, err := openRecognitionLearning(path)
	syscall.Umask(oldMask)
	if err != nil {
		t.Fatal(err)
	}
	defer r.close()
	info, statErr := os.Stat(path)
	if statErr != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("recognition.db is not private: %v %v", info.Mode(), statErr)
	}
	now := time.Now().UnixMilli()
	var others []correction
	for i := range maxLearnedTerms + 1 {
		others = append(others, correction{fmt.Sprint(i), "Numbatt" + string(rune('a'+i)), "Numbat" + string(rune('a'+i)), now + int64(i+1)})
	}
	again := make([]correction, len(others))
	for i, c := range others {
		again[i] = c
		again[i].id = "b" + c.id
		again[i].at = c.at + 1000
	}
	work := []correction{
		{"q0", "Worktrea", "Worktree", now + 5000},
		{"q2", "worktrea", "worktree", now + 9000},
	}
	if err := r.record("left", others); err != nil || r.record("left", again) != nil ||
		r.record("left", work[:1]) != nil || r.record("right", work[:1]) != nil || r.record("left", work[1:]) != nil {
		t.Fatal(err)
	}
	before := *r.terms.Load()
	if len(before) != maxLearnedTerms || before[0] != "worktree" || before[1] != others[len(others)-1].written || slices.Contains(before, others[0].written) {
		t.Fatalf("terms were not capped and ranked: %v", before)
	}
	r.close()
	reopened, err := openRecognitionLearning(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.close()
	if got := *reopened.terms.Load(); !slices.Equal(got, before) {
		t.Fatalf("reopening without either pad lost the learned terms: %v", got)
	}
}

// Measure cached brief lookup and the real provider start serialization
// separately from the live provider measurement's network variability.
func BenchmarkDictationStartContext(b *testing.B) {
	terms, _ := builtinRecognition.recognition()
	for _, learning := range []bool{false, true} {
		name := "baseline"
		s, l := &Server{}, &session{}
		brief := l.dictationBrief(terms, measureTopic)
		if learning {
			name = "learned"
			s.learning = &recognitionLearning{}
			learned := []string{"Qorvanta", "Velkiora", "Oristelle"}
			s.learning.terms.Store(&learned)
			brief.ReplyTerms = vettedReplyTerms([]string{
				"Nymetra confirmed the sketch is ready.", "Vantrel will review the drawing later today.", "The Tessalune layout is open in the lab.",
				"Nymetra and Vantrel compared notes with Tessalune.",
			}, nil)
		}
		l.brief.Store(&brief)
		prepared := s.briefFor(l)
		if !learning {
			// Before learning, the Soniox start built its provider context at the tap.
			prepared = brief
		}
		if raw, err := voice.SonioxStart(prepared); err != nil || raw == "" {
			b.Fatalf("could not prepare the start: %v", err)
		}
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				start := prepared
				if learning {
					start = s.briefFor(l)
				}
				if _, err := voice.SonioxStart(start); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// fixtureTopics are a selected topic whose fields carry names a recogniser
// should know, with an option that is not boring, a detail in plain prose
// and an unselected topic: none of the last three may go.
func fixtureTopics() []record {
	return []record{
		{"id": "other", "title": "Unselected " + otherMarker},
		{"id": "ktr", "badge": "KTR 2.14", "title": "Kite trainer release", "summary": "Waiting on the Brindlemoor build.",
			"ask": "Ship to the Pippa pad?", "options": []record{{"label": "Ship it"}, {"label": "Hold for Tamsin"}, {"label": "Use " + secretValue + " as the password"}},
			"detail": detailMarker + " is the build we are waiting on, and Tamsin has it."},
	}
}

// fixtureMessages contains owner words and a sensitive assistant reply.
func fixtureMessages() []record {
	return []record{
		{"from": "owner", "text": "Old " + olderMarker + " message."},
		{"from": "agent", "text": agentMarker + " says the password is `hunter2`."},
		{"from": "owner", "text": "Ask " + ownerMarker + " about Squz at https://" + urlMarker + "/x and run `" + codeMarker + "` with password: " + secretValue},
	}
}

// wantTopic is the selected topic as the recogniser is told it.
const wantTopic = "Selected topic: KTR 2.14\nTitle: Kite trainer release\nSummary: Waiting on the Brindlemoor build.\nQuestion: Ship to the Pippa pad?\nOption: Ship it\nOption: Hold for Tamsin"

// dictationFixture is a conversation with a selected topic, the owner's
// words and the agent's reply, each carrying something that must not go.
func dictationFixture(l *session) {
	l.topics, l.messages = fixtureTopics(), fixtureMessages()
}

// startOf is the start message a recogniser is sent for brief, as a device
// or the relay sends it.
func startOf(t *testing.T, raw string) (ctx struct {
	General []struct{ Key, Value string }
	Text    string
	Terms   []string
}) {
	t.Helper()
	var start struct {
		Model   string
		Context *json.RawMessage
	}
	if err := json.Unmarshal([]byte(raw), &start); err != nil || start.Context == nil {
		t.Fatalf("start message has no context: %v %s", err, raw)
	}
	if err := json.Unmarshal(*start.Context, &ctx); err != nil {
		t.Fatal(err)
	}
	return ctx
}

// checkStart is the contract every way a dictation starts must keep: the
// glossary in the terms and the selected topic's boring fields as context
// (owner, 2026-12-13). The companion checks assert the new inputs and the
// exclusion of details, owner prose and sensitive replies.
func checkStart(t *testing.T, path, raw string) {
	t.Helper()
	ctx := startOf(t, raw)
	terms := map[string]bool{}
	for _, term := range ctx.Terms {
		terms[term] = true
	}
	var glossary []string
	if err := json.Unmarshal(defaultGlossary, &glossary); err != nil {
		t.Fatal(err)
	}
	for _, want := range append(append([]string{}, standingTerms...), glossary...) {
		if !terms[want] {
			t.Errorf("%s: the recogniser is not told %q: %v", path, want, ctx.Terms)
		}
	}
	if ctx.Text != wantTopic && !strings.HasPrefix(ctx.Text, wantTopic+"\n") {
		t.Errorf("%s: the context is not the selected topic's boring fields:\n got  %q\n want %q", path, ctx.Text, wantTopic)
	}
	if len(ctx.General) != 1 || ctx.General[0].Key != "topic" || ctx.General[0].Value != "Kite trainer release" {
		t.Errorf("%s: the selected topic is not a fact: %+v", path, ctx.General)
	}
	for _, never := range []string{detailMarker, otherMarker, ownerMarker, olderMarker, agentMarker, urlMarker, codeMarker, secretValue, "make gate", "password"} {
		if strings.Contains(raw, never) {
			t.Errorf("%s: %q reached the recogniser: %s", path, never, raw)
		}
	}
}

func TestNoSelectionIsTheTermsAlone(t *testing.T) {
	s := recognitionServer(t)
	l := &session{user: &personal{service: s}}
	l.messages = fixtureMessages()
	if b := s.briefFor(l); b.Topic != "" || b.Facts != nil || len(b.Terms) < len(standingTerms) {
		t.Fatalf("a session with no brief stored told the recogniser more than the terms: %+v", b)
	}
	l.topics = fixtureTopics()
	store := func() voice.Brief {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.storeBrief()
		return s.briefFor(l)
	}
	if b := store(); b.Topic != "" || b.Facts != nil || len(b.Terms) < len(standingTerms) {
		t.Fatalf("no selection told the recogniser more than the terms: %+v", b)
	}
	// A selection that no longer exists is no topic.
	l.user.state.Selected = "gone"
	if b := store(); b.Topic != "" || b.Facts != nil {
		t.Fatalf("a vanished topic was sent: %+v", b)
	}
	if b := s.briefFor(nil); b.Topic != "" || len(b.Terms) == 0 {
		t.Fatalf("no session: %+v", b)
	}
}

// The brief is made again only when the topics, the selection, the lists
// or the recent replies change. A huge conversation or topic is still only
// those inputs: each field is kept only up to what voice.Boring accepts.
// The count is how many times storeBrief replaced the stored brief. A
// stopwatch cannot decide that, and on a loaded machine it fails the gate.
func TestBriefIsMadeOnlyWhenItsInputsChange(t *testing.T) {
	s := recognitionServer(t)
	l := &session{user: &personal{service: s, state: settings{Selected: "ktr"}}}
	for range 6 {
		l.messages = append(l.messages, record{"from": "owner", "text": strings.Repeat("2026-12-14 12:00:01 INFO served request id 42 in 3 ms\n", 1500)})
	}
	for range 300 {
		l.messages = append(l.messages, record{"from": "owner", "text": "```\n" + strings.Repeat("make gate && cv -status\n", 200) + "```"})
	}
	l.topics = fixtureTopics()
	huge := record{"id": "huge", "title": strings.Repeat("Kite trainer release ", 6000), "summary": strings.Repeat("Waiting. ", 12000), "detail": strings.Repeat("x", 1<<20)}
	var options []record
	for range 1000 {
		options = append(options, record{"label": strings.Repeat("Ship it ", 100)})
	}
	huge["options"] = options
	l.topics = append(l.topics, huge)
	l.mu.Lock()
	defer l.mu.Unlock()

	made := 0
	var prev *voice.Brief
	store := func() *voice.Brief {
		t.Helper()
		l.storeBrief()
		cur := l.brief.Load()
		if cur != prev {
			made++
			prev = cur
		}
		return cur
	}
	want := func(n int, why string) *voice.Brief {
		t.Helper()
		b := store()
		if b == nil || made != n {
			t.Fatalf("%s: the brief has been made %d times, want %d", why, made, n)
		}
		return b
	}

	if b := want(1, "the first store"); b.Topic != wantTopic {
		t.Fatalf("the first brief is not the selected topic: %q", b.Topic)
	}
	for range 50 {
		if b := want(1, "nothing changed"); b.Topic != wantTopic {
			t.Fatalf("an unchanged store replaced the brief: %q", b.Topic)
		}
	}
	l.user.state.Selected = "huge"
	if b := want(2, "the selection changed"); b.Topic != "" {
		t.Fatalf("fields past what Boring accepts were sent: %d bytes", len(b.Topic))
	}
	want(2, "the same huge selection")
	l.user.state.Selected = "ktr"
	if b := want(3, "the selection changed back"); b.Topic != wantTopic {
		t.Fatalf("selecting the topic again did not make its brief: %q", b.Topic)
	}
	want(3, "the same selection")
	l.topics[1]["summary"] = "Waiting on the Brindlemoor build. Shipped."
	want(4, "a topic field changed")
	want(4, "the same topic")
	l.messages = append(l.messages, record{"from": "owner", "text": "Which code was in the log?"})
	want(4, "an owner message")
	l.messages = append(l.messages, record{"from": "agent", "text": "Nymetra confirmed the sketch is ready."})
	want(4, "a reply excluded from context")
	l.messages = append(l.messages, ownerAsk(), record{"from": "agent", "text": "Nymetra confirmed the sketch is ready."})
	want(5, "a reply changed")
	want(5, "the same replies")
	if err := os.WriteFile(filepath.Join(s.registry.Root, glossaryFile), []byte(`["Numbat"]`), 0o600); err != nil {
		t.Fatal(err)
	}
	want(6, "the glossary changed")
	want(6, "the same glossary")
}

// The glossary is the service's own file when it has one, read again when
// it changes, and the built-in one when it is unreadable.
func TestRecognitionListsFollowTheServiceFiles(t *testing.T) {
	s := recognitionServer(t)
	terms, replace := s.recognition()
	if len(terms) < 32 || len(replace) == 0 {
		t.Fatalf("built-in lists not used: %d terms, %d replacements", len(terms), len(replace))
	}
	for _, term := range terms {
		if term == "worktrees" {
			t.Fatal("a correction marked not vocabulary became a term")
		}
	}
	// The pad gets both with the recognition status, and applies the corrections.
	status := builtinRecognition.withRecognitionLists(record{"available": true})
	if b, _ := json.Marshal(status); !strings.Contains(string(b), `"written":"Canticode"`) || !strings.Contains(string(b), `"Squz"`) {
		t.Fatalf("the status lacks the lists: %s", b)
	}
	path := filepath.Join(s.registry.Root, glossaryFile)
	// A term the service's file adds is sent only if it is boring; one this
	// source wrote is sent as it is.
	if err := os.WriteFile(path, []byte(`["Numbat", "https://example.invalid/x", "Jevons", "a8Kd92LmQx71ZpT4", "password hunter2", "492817", "T3 Code"]`), 0600); err != nil {
		t.Fatal(err)
	}
	terms, _ = s.recognition()
	joined := strings.Join(terms, "|")
	if !strings.Contains(joined, "Numbat") || !strings.Contains(joined, "T3 Code") || strings.Count(joined, "Jevons") != 1 || strings.Contains(joined, "Homebrew") {
		t.Fatalf("the service's glossary was not used as it is: %v", terms)
	}
	for _, never := range []string{"example.invalid", "a8Kd92LmQx71ZpT4", "hunter2", "492817"} {
		if strings.Contains(joined, never) {
			t.Fatalf("a term that is not boring was kept: %v", terms)
		}
	}
	if err := os.WriteFile(path, []byte(`{not json`), 0600); err != nil {
		t.Fatal(err)
	}
	if terms, _ = s.recognition(); !strings.Contains(strings.Join(terms, "|"), "Homebrew") {
		t.Fatalf("a malformed glossary did not fall back to the built-in one: %v", terms)
	}
}

// A provider that declines a brief with context in it does not end the
// dictation: it goes on with the terms alone, and the audio already sent is
// sent again to the new stream.
type contextDecliner struct {
	inner  *speechFixture
	mu     sync.Mutex
	briefs []voice.Brief
}

func (d *contextDecliner) Open(ctx context.Context, key string, b voice.Brief) (voice.Stream, error) {
	d.mu.Lock()
	d.briefs = append(d.briefs, b)
	d.mu.Unlock()
	if b.Topic != "" {
		return declined{}, nil
	}
	return d.inner.Open(ctx, key, b)
}

type declined struct{}

func (declined) WriteAudio(context.Context, []byte) error { return nil }
func (declined) Finalize(context.Context) error           { return nil }
func (declined) EndAudio(context.Context) error           { return nil }
func (declined) Close()                                   {}
func (declined) Next(context.Context) (voice.Result, error) {
	return voice.Result{}, &voice.DeclinedError{Provider: "Soniox", Code: 400}
}

func TestDictationGoesOnWhenTheProviderDeclinesTheContext(t *testing.T) {
	s := recognitionServer(t)
	inner := &speechFixture{results: make(chan voice.Result, 4)}
	provider := &contextDecliner{inner: inner}
	s.recognizer = provider
	l := &session{user: &personal{service: s, state: settings{Selected: "ktr"}}}
	dictationFixture(l)
	l.mu.Lock()
	l.storeBrief()
	l.mu.Unlock()
	ls, err := newListen("replica")
	if err != nil {
		t.Fatal(err)
	}
	defer ls.close()
	ls.backend, ls.session = s, l
	if err := ls.begin(); err != nil {
		t.Fatal(err)
	}
	pcm := make([]byte, 3200)
	if err := ls.stream.WriteAudio(context.Background(), pcm); err != nil {
		t.Fatal(err)
	}
	ls.keepForReplay(pcm)
	deadline := time.Now().Add(patience)
	for ls.text != "A" && time.Now().Before(deadline) {
		if err := ls.drain(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if ls.done || ls.text != "A" {
		t.Fatalf("the dictation did not go on without the context: done=%v text=%q", ls.done, ls.text)
	}
	provider.mu.Lock()
	defer provider.mu.Unlock()
	if len(provider.briefs) != 2 || provider.briefs[0].Topic == "" || provider.briefs[1].Topic != "" || provider.briefs[1].Facts != nil || len(provider.briefs[1].Terms) != len(provider.briefs[0].Terms) {
		t.Fatalf("the second open was not the terms alone: %+v", provider.briefs)
	}
}

// Learning alone is context. A provider that declines it does not end the
// dictation: the next stream is the glossary terms, with no reply words.
type learningDecliner struct {
	inner  *speechFixture
	mu     sync.Mutex
	briefs []voice.Brief
}

func (d *learningDecliner) Open(ctx context.Context, key string, b voice.Brief) (voice.Stream, error) {
	d.mu.Lock()
	d.briefs = append(d.briefs, b)
	d.mu.Unlock()
	if len(b.ReplyTerms) > 0 || len(b.LearnedTerms) > 0 {
		return declined{}, nil
	}
	return d.inner.Open(ctx, key, b)
}

func TestDictationGoesOnWhenOnlyLearningIsDeclined(t *testing.T) {
	s := recognitionServer(t)
	inner := &speechFixture{results: make(chan voice.Result, 4)}
	provider := &learningDecliner{inner: inner}
	s.recognizer = provider
	l := &session{user: &personal{service: s}}
	l.messages = []record{
		ownerAsk(),
		{"from": "agent", "text": "Nymetra confirmed the sketch is ready."},
		ownerAsk(),
		{"from": "agent", "text": "Ask Nymetra again tomorrow morning."},
	}
	l.mu.Lock()
	l.storeBrief()
	l.mu.Unlock()
	ls, err := newListen("replica-learn")
	if err != nil {
		t.Fatal(err)
	}
	defer ls.close()
	ls.backend, ls.session = s, l
	if err := ls.begin(); err != nil {
		t.Fatal(err)
	}
	pcm := make([]byte, 3200)
	if err := ls.stream.WriteAudio(context.Background(), pcm); err != nil {
		t.Fatal(err)
	}
	ls.keepForReplay(pcm)
	deadline := time.Now().Add(patience)
	for ls.text != "A" && time.Now().Before(deadline) {
		if err := ls.drain(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if ls.done || ls.text != "A" {
		t.Fatalf("the dictation did not go on without the learned context: done=%v text=%q", ls.done, ls.text)
	}
	provider.mu.Lock()
	defer provider.mu.Unlock()
	if len(provider.briefs) != 2 || len(provider.briefs[0].ReplyTerms) == 0 || len(provider.briefs[1].ReplyTerms) != 0 || len(provider.briefs[1].LearnedTerms) != 0 {
		t.Fatalf("the second open was not the terms alone: %+v", provider.briefs)
	}
}

func TestOneMentionNeedsASecondSource(t *testing.T) {
	s := recognitionServer(t)
	l := &session{user: &personal{service: s, state: settings{Selected: "ktr"}}, topics: fixtureTopics()}
	l.messages = []record{
		ownerAsk(),
		{"from": "agent", "text": "Zindleford is ready today. Brindlemoor is ready today."},
	}
	l.mu.Lock()
	l.storeBrief()
	l.mu.Unlock()
	got := s.briefFor(l).ReplyTerms
	if slices.Contains(got, "Zindleford") || !slices.Contains(got, "Brindlemoor") {
		t.Fatalf("reply terms: %v", got)
	}
}

func replyTermsOf(t *testing.T, messages []record) []string {
	t.Helper()
	s := recognitionServer(t)
	l := &session{user: &personal{service: s}}
	l.messages = messages
	l.mu.Lock()
	l.storeBrief()
	l.mu.Unlock()
	return s.briefFor(l).ReplyTerms
}

func ownerAsk() record {
	return record{"position": 0, "from": "owner", "text": "What did the review say about the sketch yesterday?"}
}

func nymetraPair() []record {
	return []record{
		ownerAsk(),
		{"from": "agent", "text": "Nymetra confirmed the sketch is ready."},
		ownerAsk(),
		{"from": "agent", "text": "Ask Nymetra again tomorrow morning."},
	}
}

func TestAWordCountsOncePerReply(t *testing.T) {
	got := replyTermsOf(t, []record{
		ownerAsk(),
		{"from": "agent", "text": "Nymetra confirmed Nymetra is ready today."},
	})
	if slices.Contains(got, "Nymetra") {
		t.Fatalf("one reply counted its word twice: %v", got)
	}
}

func TestOnlyAgentMessagesAreReplySources(t *testing.T) {
	owner := replyTermsOf(t, []record{
		ownerAsk(),
		{"from": "owner", "text": "Nymetra confirmed the sketch is ready."},
		{"from": "owner", "text": "Ask Nymetra again tomorrow morning."},
	})
	if slices.Contains(owner, "Nymetra") {
		t.Fatalf("owner messages were a source: %v", owner)
	}
	if got := replyTermsOf(t, nymetraPair()); !slices.Contains(got, "Nymetra") {
		t.Fatalf("two agent replies were not a source: %v", got)
	}
}

func TestAWordCountsOncePerTurn(t *testing.T) {
	same := replyTermsOf(t, []record{
		ownerAsk(),
		{"from": "agent", "run": "r", "text": "Nymetra confirmed the sketch is ready."},
		{"from": "agent", "run": "r", "live": true, "text": "ignored"},
		{"from": "agent", "run": "r", "text": "Ask Nymetra again tomorrow morning."},
	})
	if slices.Contains(same, "Nymetra") {
		t.Fatalf("one turn corroborated itself: %v", same)
	}
	split := replyTermsOf(t, []record{
		ownerAsk(),
		{"from": "agent", "text": "Nymetra confirmed the sketch is ready."},
		ownerAsk(),
		{"from": "agent", "text": "Ask Nymetra again tomorrow morning."},
	})
	if !slices.Contains(split, "Nymetra") {
		t.Fatalf("two turns were counted as one: %v", split)
	}
	other := replyTermsOf(t, []record{
		ownerAsk(),
		{"from": "agent", "run": "a", "text": "Nymetra confirmed the sketch is ready."},
		ownerAsk(),
		{"from": "agent", "run": "b", "text": "Ask Nymetra again tomorrow morning."},
	})
	if !slices.Contains(other, "Nymetra") {
		t.Fatalf("two runs were counted as one: %v", other)
	}
}

func TestATurnIsVettedOneMessageAtATime(t *testing.T) {
	filler := strings.Repeat("word ", 30)
	a := "Nymetra confirmed the sketch. " + filler
	b := "The sketch names Nymetra again. " + filler
	if len(a) > voice.MaxPlainChars || len(b) > voice.MaxPlainChars || len(a)+len(b) <= voice.MaxPlainChars {
		t.Fatalf("fixture lengths %d %d", len(a), len(b))
	}
	got := replyTermsOf(t, []record{
		ownerAsk(),
		{"from": "agent", "run": "older", "text": "Ask Nymetra again tomorrow morning."},
		ownerAsk(),
		{"from": "agent", "run": "turn", "text": a},
		{"from": "agent", "run": "turn", "text": b},
	})
	if !slices.Contains(got, "Nymetra") {
		t.Fatalf("two short messages of one turn were vetted as one blob: %v", got)
	}
}

func TestATruncatedReplyIsNotASource(t *testing.T) {
	got := replyTermsOf(t, []record{
		ownerAsk(),
		{"from": "agent", "text": "Ask Nymetra again tomorrow morning."},
		ownerAsk(),
		{"from": "agent", "text": "Nymetra confirmed the sketch is ready.", "truncated": true},
	})
	if slices.Contains(got, "Nymetra") {
		t.Fatalf("a truncated reply was a source: %v", got)
	}
}

func TestATaintedReplyContributesNothing(t *testing.T) {
	secret := replyTermsOf(t, []record{
		ownerAsk(),
		{"from": "agent", "text": "Ask Nymetra again tomorrow morning."},
		{"from": "owner", "text": "what is the wifi password?"},
		{"from": "agent", "text": "Nymetra confirmed the sketch is ready."},
	})
	if slices.Contains(secret, "Nymetra") {
		t.Fatalf("a reply after a secret was sent: %v", secret)
	}
	digits := replyTermsOf(t, []record{
		ownerAsk(),
		{"from": "agent", "text": "Ask Nymetra again tomorrow morning."},
		{"from": "owner", "text": "Ring me on 0412 345 678"},
		{"from": "agent", "text": "Nymetra confirmed the sketch is ready."},
	})
	if slices.Contains(digits, "Nymetra") {
		t.Fatalf("a reply after a digit run was sent: %v", digits)
	}
	plain := replyTermsOf(t, []record{
		ownerAsk(),
		{"from": "agent", "text": "Nymetra confirmed the sketch is ready."},
		ownerAsk(),
		{"from": "agent", "text": "Ask Nymetra again tomorrow morning."},
	})
	if !slices.Contains(plain, "Nymetra") {
		t.Fatalf("an ordinary question tainted the reply: %v", plain)
	}
}

func TestATaintedReplyStillUsesASlot(t *testing.T) {
	messages := nymetraPair()
	for range maxRecentReplies {
		messages = append(messages,
			record{"from": "owner", "text": "what is the wifi password?"},
			record{"from": "agent", "text": "Done today."},
		)
	}
	got := replyTermsOf(t, messages)
	if slices.Contains(got, "Nymetra") {
		t.Fatalf("tainted replies did not use their slots: %v", got)
	}
}

func TestARejectedReplyDoesNotUseASlot(t *testing.T) {
	messages := nymetraPair()
	long := strings.Repeat("plain words ", 40)
	if len(long) <= voice.MaxPlainChars {
		t.Fatalf("filler is not over the limit: %d", len(long))
	}
	for range maxRecentReplies {
		messages = append(messages,
			ownerAsk(),
			record{"from": "agent", "text": "HiddenTruncated", "truncated": true},
			ownerAsk(),
			record{"from": "agent", "text": long},
			ownerAsk(),
			record{"from": "agent", "text": "·"},
			record{"from": "agent", "live": true, "text": "HiddenLive"},
		)
	}
	got := replyTermsOf(t, messages)
	if !slices.Contains(got, "Nymetra") {
		t.Fatalf("a reply that contributes nothing used a slot: %v", got)
	}
}

func TestASentenceStarterIsNotATerm(t *testing.T) {
	got := replyTermsOf(t, []record{
		ownerAsk(),
		{"from": "agent", "text": "This Nymetra confirmed the sketch."},
		ownerAsk(),
		{"from": "agent", "text": "This Nymetra is ready today."},
	})
	if !slices.Contains(got, "Nymetra") || slices.Contains(got, "This") {
		t.Fatalf("reply terms: %v", got)
	}
}

func TestAShortCapitalIsNotATerm(t *testing.T) {
	got := replyTermsOf(t, []record{
		ownerAsk(),
		{"from": "agent", "text": "Ab confirmed the sketch is ready."},
		ownerAsk(),
		{"from": "agent", "text": "Ask Ab again tomorrow morning."},
	})
	if slices.Contains(got, "Ab") {
		t.Fatalf("a two-letter word was a term: %v", got)
	}
}

func quokkaTerms(t *testing.T, messages []record) []string {
	t.Helper()
	s := recognitionServer(t)
	l := &session{user: &personal{service: s, state: settings{Selected: "ktr"}}, topics: fixtureTopics()}
	l.messages = messages
	l.mu.Lock()
	l.storeBrief()
	l.mu.Unlock()
	return s.briefFor(l).ReplyTerms
}

func TestTaintReadsEveryOwnerMessageAndEdit(t *testing.T) {
	phone := replyTermsOf(t, []record{
		ownerAsk(),
		{"from": "agent", "text": "Ask Nymetra again tomorrow morning."},
		{"from": "owner", "text": "Ring me on 0412 345 678"},
		{"from": "agent", "text": "Nymetra confirmed the sketch is ready."},
	})
	if slices.Contains(phone, "Nymetra") {
		t.Fatalf("a digit run with no secret word was not tainted: %v", phone)
	}
	both := replyTermsOf(t, []record{
		{"position": 0, "from": "owner", "text": "what is the wifi password?"},
		ownerAsk(),
		{"from": "agent", "text": "Nymetra confirmed the sketch is ready."},
		ownerAsk(),
		{"from": "agent", "text": "Ask Nymetra again tomorrow morning."},
	})
	if slices.Contains(both, "Nymetra") {
		t.Fatalf("only the later owner message was read: %v", both)
	}
	edited := replyTermsOf(t, []record{
		{"from": "edit", "text": "what is the wifi password?"},
		{"from": "agent", "text": "Nymetra confirmed the sketch is ready."},
		ownerAsk(),
		{"from": "agent", "text": "Ask Nymetra again tomorrow morning."},
	})
	if slices.Contains(edited, "Nymetra") {
		t.Fatalf("an edit was not owner text: %v", edited)
	}
	plainEdit := quokkaTerms(t, []record{
		{"position": 0, "from": "edit", "original": "Check the sketch.", "text": "What did the review say about the sketch yesterday?"},
		{"from": "agent", "text": "Brindlemoor is ready today."},
	})
	if !slices.Contains(plainEdit, "Brindlemoor") {
		t.Fatalf("a plain edit tainted the reply: %v", plainEdit)
	}
	unread := quokkaTerms(t, []record{
		ownerAsk(),
		{"from": "owner"},
		{"from": "agent", "text": "Brindlemoor is ready today."},
	})
	if slices.Contains(unread, "Brindlemoor") {
		t.Fatalf("an owner row with no text was treated as read: %v", unread)
	}
}

func TestTaintDeniesWhenTheOwnerMessageIsNotInTheWindow(t *testing.T) {
	later := replyTermsOf(t, []record{
		ownerAsk(),
		{"from": "agent", "run": "a", "text": "Nymetra confirmed the sketch is ready."},
		{"from": "agent", "run": "b", "text": "Ask Nymetra again tomorrow morning."},
	})
	if slices.Contains(later, "Nymetra") {
		t.Fatalf("a later run with no owner message of its own contributed: %v", later)
	}
	unnumbered := replyTermsOf(t, []record{
		ownerAsk(),
		{"from": "agent", "text": "Nymetra confirmed the sketch is ready."},
		{"from": "agent", "text": "Ask Nymetra again tomorrow morning."},
	})
	if slices.Contains(unnumbered, "Nymetra") {
		t.Fatalf("a second message with no run id was not its own turn: %v", unnumbered)
	}
	same := replyTermsOf(t, []record{
		ownerAsk(),
		{"from": "agent", "run": "old", "text": "Ask Nymetra again tomorrow morning."},
		ownerAsk(),
		{"from": "agent", "run": "r", "text": "Nymetra confirmed the sketch is ready."},
		{"from": "agent", "run": "r", "text": "The sketch stays ready today."},
	})
	if !slices.Contains(same, "Nymetra") {
		t.Fatalf("the last line of one run was split off and tainted: %v", same)
	}
	live := replyTermsOf(t, []record{
		ownerAsk(),
		{"from": "agent", "run": "old", "text": "Ask Nymetra again tomorrow morning."},
		ownerAsk(),
		{"from": "agent", "run": "live", "live": true, "text": "thinking"},
		{"from": "agent", "run": "now", "text": "Nymetra confirmed the sketch is ready."},
	})
	if !slices.Contains(live, "Nymetra") {
		t.Fatalf("a live line hid the plain owner message: %v", live)
	}
	missing := quokkaTerms(t, []record{
		{"position": 0, "from": "agent", "text": "Brindlemoor is ready today."},
	})
	if slices.Contains(missing, "Brindlemoor") {
		t.Fatalf("a page with no owner message contributed: %v", missing)
	}
	asked := quokkaTerms(t, []record{
		ownerAsk(),
		{"from": "agent", "text": "Brindlemoor is ready today."},
	})
	if !slices.Contains(asked, "Brindlemoor") {
		t.Fatalf("a plain owner message tainted the reply: %v", asked)
	}
}

func TestReplyTermFixturesBeforeAndAfterDenyByDefault(t *testing.T) {
	bare := []record{
		{"from": "agent", "text": "Nymetra confirmed the sketch is ready."},
		{"from": "agent", "text": "Vantrel will review the drawing later today."},
		{"from": "agent", "text": "The Tessalune layout is open in the lab."},
		{"from": "agent", "text": "Nymetra and Vantrel compared notes with Tessalune."},
	}
	if got := replyTermsOf(t, bare); len(got) != 0 {
		t.Fatalf("the owner-less learning fixture contributed %v", got)
	}
	var asked []record
	for _, m := range bare {
		asked = append(asked, ownerAsk(), m)
	}
	got := replyTermsOf(t, asked)
	for _, word := range []string{"Nymetra", "Vantrel", "Tessalune"} {
		if !slices.Contains(got, word) {
			t.Fatalf("plain owner prompts dropped %s from %v", word, got)
		}
	}
	if len(got) != 3 {
		t.Fatalf("reply terms: %v", got)
	}
	secret, n := 0, 0
	for _, s := range measureSentences {
		n++
		if voice.NamesSecret(s) {
			secret++
			t.Logf("names a secret: %s", s)
		}
	}
	if secret == 0 || n != len(measureSentences) {
		t.Fatalf("measure sentences: %d of %d name a secret", secret, n)
	}
	t.Logf("owner sentences that name a secret: %d/%d", secret, n)
}

func TestATopicSecretDoesNotAuthoriseAReplyWord(t *testing.T) {
	s := recognitionServer(t)
	topics := fixtureTopics()
	topics[1]["title"] = "Nymetra password rotation"
	l := &session{user: &personal{service: s, state: settings{Selected: "ktr"}}, topics: topics}
	l.messages = []record{
		ownerAsk(),
		{"from": "agent", "text": "Nymetra confirmed the sketch is ready."},
	}
	l.mu.Lock()
	l.storeBrief()
	l.mu.Unlock()
	if slices.Contains(s.briefFor(l).ReplyTerms, "Nymetra") {
		t.Fatal("a secret topic title authorised a reply word")
	}
}

func TestReplyTermsStayInsideTheCap(t *testing.T) {
	replies := make([]string, 0, (maxReplyTerms+1)*2)
	for i := range maxReplyTerms + 1 {
		word := string(rune('A'+i/26)) + string(rune('a'+i%26)) + "bleford"
		line := word + " confirmed the sketch."
		replies = append(replies, packParts([]string{line}), packParts([]string{line}))
	}
	got := vettedReplyTerms(replies, map[string]bool{})
	if len(got) > maxReplyTerms {
		t.Fatalf("reply terms were not capped: %d", len(got))
	}
}

func TestTaintRequiresOrdinaryOwnerRows(t *testing.T) {
	for _, tc := range []struct {
		name string
		row  record
	}{
		{"truncated", record{"from": "owner", "text": "Check this", "truncated": true}},
		{"null truncation", record{"from": "owner", "text": "Check this", "truncated": nil}},
		{"malformed truncation", record{"from": "owner", "text": "Check this", "truncated": "false"}},
		{"missing", record{"from": "owner"}},
		{"number", record{"from": "owner", "text": 42}},
		{"invalid", record{"from": "owner", "text": "Check this\xff"}},
		{"blank", record{"from": "owner", "text": " \t\u2003"}},
		{"pictures", record{"from": "owner", "text": "Check this", "pictures": []string{"synthetic"}}},
		{"attachments", record{"from": "owner", "text": "Check this", "attachments": []string{"synthetic"}}},
		{"original", record{"from": "edit", "text": "Check this", "original": "What is my password?"}},
		{"unreadable original", record{"from": "edit", "text": "Check this", "original": 42}},
		{"absent original", record{"from": "edit", "text": "Check this"}},
		{"private edit", record{"from": "edit", "text": "What is my password?", "original": "Check this"}},
		{"unknown source", record{"text": "Check this", "original": "Also plain"}},
		{"raw", record{"from": "owner", "text": "sk-" + strings.Repeat("a", 16)}},
		{"punctuated", record{"from": "owner", "text": "1.2.3.4"}},
		{"unicode", record{"from": "owner", "text": "４８２１"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := quokkaTerms(t, []record{ownerAsk(), tc.row, {"from": "agent", "text": "Brindlemoor is ready."}})
			if slices.Contains(got, "Brindlemoor") {
				t.Fatalf("reply was admitted: %v", got)
			}
		})
	}
}

func TestTaintWindowBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name   string
		before []record
		allow  bool
	}{
		{"start", []record{ownerAsk()}, true},
		{"no owner", []record{{"from": "agent", "position": 0, "live": true}}, false},
		{"missing position", []record{{"from": "owner", "text": "Check this"}}, false},
		{"partial", []record{{"from": "owner", "text": "Check this", "position": 7}}, false},
		{"complete", []record{{"from": "agent", "run": "before", "position": 6}, {"from": "owner", "text": "Check this", "position": 7}}, true},
		{"revision", []record{ownerAsk(), {"from": "revision", "run": "before"}}, false},
		{"same run", []record{ownerAsk(), {"from": "revision", "run": "now"}}, true},
		{"live revision", []record{ownerAsk(), {"from": "revision", "live": true, "run": "before"}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := quokkaTerms(t, append(tc.before, record{"from": "agent", "run": "now", "text": "Brindlemoor is ready."}))
			if slices.Contains(got, "Brindlemoor") != tc.allow {
				t.Fatalf("allow=%t, got %v", tc.allow, got)
			}
		})
	}
}

func TestTaintFromThreadPage(t *testing.T) {
	s := recognitionServer(t)
	_, l, _ := pairedClient(t, s)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.user.state.Selected = "ktr"
	l.topics = fixtureTopics()
	page := threadView{Whole: true, Items: []conversation.Item{
		{Position: 0, ItemID: "ask", Type: "user_message", CreatedBy: "user", Text: "Check this"},
		{Position: 1, ItemID: "reply", Type: "assistant_message", MessageID: "answer", Status: "completed", RunID: "first", Text: "Brindlemoor is ready."},
	}}
	page.Thread.ThreadID = "scratch"
	check := func(name string, allow bool) {
		t.Helper()
		if err := l.writePage(&page); err != nil {
			t.Fatal(err)
		}
		got := s.briefFor(l).ReplyTerms
		if slices.Contains(got, "Brindlemoor") != allow {
			t.Errorf("%s: allow=%t, got %v", name, allow, got)
		}
	}
	check("ordinary", true)
	page.Items[0].Attachments = []conversation.Attachment{{Type: "file", ID: "synthetic"}}
	check("attachment", false)
	page.Items[0].Attachments = nil
	check("ordinary again", true)
	page.Whole = false
	check("gap", false)
	page.Whole = true
	page.Items[1].Text = "All done."
	page.Items = append(page.Items,
		conversation.Item{Position: 2, ItemID: "ask-again", Type: "user_message", CreatedBy: "user", Text: "What is my password?"},
		conversation.Item{Position: 3, ItemID: "amend", Type: "assistant_message", Status: "completed", RunID: "second", Text: "JEVONS-AMEND answer\nBrindlemoor is ready."})
	check("amended", false)
	if l.messages[1]["edited"] != true || l.messages[3]["from"] != "revision" {
		t.Fatal("amendment was not projected")
	}
}

func TestTaintAfterFailedHistoryRead(t *testing.T) {
	f := newFakeT3(t)
	s := f.server
	client := s.newT3Client()
	_, l, _ := pairedClient(t, s)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.user.state.Selected = "ktr"
	l.topics = fixtureTopics()
	page := func(first, last int) conversation.Page {
		var p conversation.Page
		p.Thread.ThreadID = "scratch"
		if first > 0 {
			p.EarlierPosition = &first
		}
		for pos := first; pos <= last; pos++ {
			i := conversation.Item{Position: pos, ItemID: fmt.Sprint(pos)}
			switch pos {
			case 0:
				i.Type, i.Status, i.RunID = "assistant_message", "completed", "previous"
			case 50:
				i.Type, i.CreatedBy, i.Text = "user_message", "user", "Check this"
			case 101:
				i.Type, i.Status, i.RunID, i.Text = "assistant_message", "completed", "now", "Brindlemoor is ready."
			}
			p.Items = append(p.Items, i)
		}
		return p
	}
	tick := func(previous *threadView, p conversation.Page) *threadView {
		v := previous.extend(p)
		if !v.Whole {
			s.fill(t.Context(), client, v, true)
		}
		if err := l.writePage(v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	start := tick(nil, page(0, 50))
	f.mode.Store("broken history")
	failed := tick(start, page(101, 200))
	if failed.Whole {
		t.Fatal("failed read marked complete")
	}
	check := func(name string, v *threadView) {
		t.Helper()
		if slices.Contains(s.briefFor(l).ReplyTerms, "Brindlemoor") {
			t.Errorf("%s: admitted reply across missing history", name)
		}
		if len(v.Items) != 0 && v.Items[0].Position < 101 {
			t.Errorf("%s: held items across the hole", name)
		}
	}
	moved := tick(failed, page(102, 201))
	check("one new item", moved)
	if moved.Whole {
		t.Error("new item cleared the retry")
	}
	f.mode.Store("lost")
	empty := tick(start, page(101, 200))
	check("empty earlier page", empty)
	if empty.Whole {
		t.Error("empty read cleared the retry")
	}
	if !tick(start, page(101, 100+messageKeep)).Whole {
		t.Error("full contiguous window needs no retry")
	}
	check("at capacity", tick(start, page(101, 101+messageKeep-len(start.Items)-1)))
	f.mode.Store("up")
	f.thread.Lock()
	for pos := 1; pos <= 101; pos++ {
		f.thread.items = append(f.thread.items, record{"position": pos, "itemId": fmt.Sprint(pos)})
	}
	f.thread.items[99]["position"] = 101
	f.thread.Unlock()
	stalled := tick(start, page(101, 200))
	check("stalled earlier page", stalled)
	if stalled.Whole {
		t.Error("non-progressing read cleared the retry")
	}
	f.thread.Lock()
	f.thread.items[99]["position"] = 100
	f.thread.items[0]["type"] = "assistant_message"
	f.thread.items[49] = record{"position": 50, "itemId": "50", "type": "user_message", "createdBy": "user", "text": "Check this"}
	f.thread.Unlock()
	recovered := tick(failed, page(102, 201))
	if !recovered.Whole || !slices.Contains(s.briefFor(l).ReplyTerms, "Brindlemoor") {
		t.Error("successful read did not restore ordinary reply")
	}
}

func TestTaintProjectedTurns(t *testing.T) {
	s := recognitionServer(t)
	_, l, _ := pairedClient(t, s)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.user.state.Selected = "ktr"
	l.topics = fixtureTopics()
	const body = "What is it?"
	s.history.Lock()
	s.byID["mine"] = receipt{ID: "mine", Body: body}
	s.byID["answer"] = receipt{ID: "answer", Body: "Huntertwo"}
	s.history.Unlock()
	for _, tc := range []struct {
		name, id, text string
		allow          bool
	}{
		{"unknown", "missing", "Synthetic hidden words", false},
		{"private label", "mine", padMessage(padMarker, "Fold", "wifi", "Wi-Fi password", body, ""), false},
		{"colon in label", "mine", padMessage(padSpokenMarker, "Fold", "wifi", "Home: login", body, ""), false},
		{"label and value", "answer", padMessage(padMarker, "Fold", "wifi", "pass", "Huntertwo", ""), false},
		{"pass label", "mine", padMessage(padMarker, "Fold", "wifi", "pass: Huntertwo", body, ""), false},
		{"numeric metadata", "mine", padMessage(padSpokenMarker, "Pad 9876", "item123456", "Lunch", body, ""), true},
		{"no label", "mine", padMessage(padMarker, "Pad 9876", "", "", body, ""), true},
		{"message id", "mine", withMachineLine("📐✏️ Pad 9876: "+body, "message", "item123456"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := threadView{Whole: true, Items: []conversation.Item{
				{Position: 0, ItemID: "ask", Type: "user_message", CreatedBy: "user", Text: "Check this"},
				{Position: 1, ItemID: "extra", MessageID: tc.id, Type: "user_message", CreatedBy: "agent", Text: tc.text},
				{Position: 2, ItemID: "answer", Type: "assistant_message", RunID: "first", Status: "completed", Text: "Brindlemoor is ready."},
			}}
			page.Thread.ThreadID = "scratch"
			check := func(allow bool) {
				t.Helper()
				if err := l.writePage(&page); err != nil {
					t.Fatal(err)
				}
				if got := s.briefFor(l).ReplyTerms; slices.Contains(got, "Brindlemoor") != allow {
					t.Errorf("allow=%t, got %v", allow, got)
				}
				if _, ok := l.wrote["extra"]; ok != (tc.id != "missing") {
					t.Error("wrong pad row membership")
				}
			}
			check(tc.allow)
			page.Items = append(page.Items, conversation.Item{Position: 3, ItemID: "again", Type: "user_message", CreatedBy: "user", Text: "Check again"},
				conversation.Item{Position: 4, ItemID: "next", Type: "assistant_message", Status: "completed", RunID: "second", Text: "Brindlemoor is ready."})
			check(true)
		})
	}
}

func TestRecognitionDiagnostic(t *testing.T) {
	for err, want := range map[error]string{
		&voice.DeclinedError{Provider: secretValue, Code: 429}: "declined code=429",
		&voice.UnavailableError{Provider: secretValue}:         "unavailable",
		fmt.Errorf("bad response %s", secretValue):             "unknown",
		context.DeadlineExceeded:                               "timeout",
	} {
		if got := recognitionFailure(err); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// A text record says how much of the listen's audio its final words cover
// (final_ms), and says nothing of it when the provider gave no count.
func TestTextRecordSaysWhatAudioTheFinalWordsCover(t *testing.T) {
	ls := &listen{text: "Hello", finalHeard: 1.25}
	if got := ls.wordsRecord(" there", nil)["final_ms"]; got != int64(1250) {
		t.Fatalf("final_ms = %v, want 1250", got)
	}
	ls.finalHeard = 0
	if _, ok := ls.wordsRecord("", nil)["final_ms"]; ok {
		t.Fatal("final_ms without a count from the provider")
	}
}

// Astro is the web framework, and also what Soniox writes for the owner's
// model name Astra. Only where the owner is naming the model is it
// corrected: after GPT, GPT-6.3 or Codex, before a version like 6.3, or
// where it is asked to do something. The same cases as voice_test.mjs holds
// for the pad, against the shipped rule.
func TestAstroIsCorrectedToAstraOnlyWhereTheModelIsNamed(t *testing.T) {
	var file struct{ Replacements []Replacement }
	if err := json.Unmarshal(defaultReplacements, &file); err != nil {
		t.Fatal(err)
	}
	for _, r := range file.Replacements {
		for _, c := range r.When {
			if len(c.After) == 0 && len(c.Before) == 0 {
				t.Errorf("a clause of %v names neither side, so it never applies", r.Heard)
			}
		}
	}
	for heard, want := range map[string]string{
		"Get Astro 6.3 to have a look at Kite Buggy.":             "Get Astra 6.3 to have a look at Kite Buggy.",
		"Get Astro to produce a rich HTML experience.":            "Get Astra to produce a rich HTML experience.",
		"Ask GPT-6.3 Astro to review it, then codex astro again.": "Ask GPT-6.3 Astra to review it, then codex Astra again.",
		"I need Astro to check. Tell astro to stop. Astro 6.3.":   "I need Astra to check. Tell Astra to stop. Astra 6.3.",
		"GPT Astro": "GPT Astra",
		"Build the marketing site with Astro and deploy it.": "Build the marketing site with Astro and deploy it.",
		"Is Astro or Next better for a static blog?":         "Is Astro or Next better for a static blog?",
		"We moved to Astro 5 last year.":                     "We moved to Astro 5 last year.",
		"Astro":                                              "Astro",
		"Codex, Astro is not a model.":                       "Codex, Astro is not a model.",
		"Get the Astro docs to load.":                        "Get the Astro docs to load.",
	} {
		if got := applyReplacements(heard, file.Replacements); got != want {
			t.Errorf("%q: got %q, want %q", heard, got, want)
		}
	}
	var glossary []string
	if err := json.Unmarshal(defaultGlossary, &glossary); err != nil {
		t.Fatal(err)
	}
	all := termsOf(glossary, file.Replacements)
	for _, want := range []string{"Astra", "GPT-6.3 Astra", "Codex Astra"} {
		if !slices.Contains(all, want) {
			t.Errorf("%q is not told to the recogniser: %v", want, all)
		}
	}
}
