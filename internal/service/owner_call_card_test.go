// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAnAskAboutAReservedActionIsRefused(t *testing.T) {
	for _, question := range []string{
		"Shall I push the branch?", "Can I release version two?", "OK to deploy now?",
		"Should I buy the subscription?", "May I spend twenty dollars?", "What is the password?",
		"Shall I delete the old builds?", "Should I send Sam the note?", "Do you approve?",
		"Can I reply to Lee?", "Should I remove the worktree?", "Which API key should I use?",
	} {
		if _, err := askAnswers(question, []string{"yes", "no"}); err == nil || !strings.Contains(err.Error(), "approval card") {
			t.Errorf("%q: %v", question, err)
		}
	}
	if _, err := askAnswers("Which should it be?", []string{"Delete it", "Keep it"}); err == nil {
		t.Error("an answer that deletes was allowed")
	}
	for _, question := range []string{"Test: tea or coffee?", "Which room shall I book the meeting in?", "Lunch at noon or one?", "Is the car parked at home?"} {
		if _, err := askAnswers(question, []string{"tea", "coffee"}); err != nil {
			t.Errorf("%q: %v", question, err)
		}
	}
}

// The rule itself: a call's answer is advice. Only these files read or write
// a call, and none of them is an approval: a step-up or an outbound message
// is decided by the pad's fingerprint rows alone.
func TestNoApprovalReadsACall(t *testing.T) {
	allowed := []string{"owner_call.go", "owner_call_card.go", "lab.go", "wake.go", "localops.go", "notice_socket.go", "server.go", "http.go", "contexttopics.go", "topics.go"}
	// These only word a message as advice: of all that the call files declare,
	// they may name the prefix of a call card's id and nothing else.
	wording := []string{"answers.go", "padmessage.go"}
	calls := map[string]bool{}
	for _, name := range []string{"owner_call.go", "owner_call_card.go"} {
		for _, d := range parseSource(t, name).Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				calls[d.Name.Name] = true
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch spec := spec.(type) {
					case *ast.TypeSpec:
						calls[spec.Name.Name] = true
					case *ast.ValueSpec:
						for _, n := range spec.Names {
							calls[n.Name] = true
						}
					}
				}
			}
		}
	}
	delete(calls, "callTopicPrefix")
	if !calls["callCardAnswer"] || !calls["ControlOwnerCall"] {
		t.Fatalf("the call files' declarations were not read: %v", calls)
	}
	for _, name := range wording {
		ast.Inspect(parseSource(t, name), func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && calls[id.Name] {
				t.Errorf("%s names %s: it may name callTopicPrefix only", name, id.Name)
			}
			return true
		})
	}
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, f := range files {
		name := f.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.ToLower(string(source))
		if slices.Contains(wording, name) {
			text = strings.ReplaceAll(text, "calltopicprefix", "")
		}
		if strings.Contains(text, "owner_call") || strings.Contains(text, "ownercall") || strings.Contains(text, "calltopicprefix") {
			seen++
			if !slices.Contains(allowed, name) {
				t.Errorf("%s reads calls. A call's answer approves nothing: keep it out of anything that acts on an approval", name)
			}
		}
		if strings.HasPrefix(name, "stepup") || strings.HasPrefix(name, "outbound") || strings.HasPrefix(name, "message") {
			if strings.Contains(text, "callcardanswer") {
				t.Errorf("%s reads a call card's answer", name)
			}
		}
	}
	if seen < 3 {
		t.Fatalf("the check found only %d files", seen)
	}
}

func TestAMissedAskBecomesACardAndItsTapIsTheResult(t *testing.T) {
	s, root := locationServer(t)
	fold := s.openFor(t, "other")
	thread := "mcp:" + overseerCaller
	ask := OwnerCallCommand{Op: "place", Thread: thread, Mode: CallAsk, Reason: "Test: tea or coffee?", Answers: []string{"tea", "coffee"}}
	for _, bad := range []OwnerCallCommand{
		{Op: "place", Thread: thread, Mode: CallAsk, Reason: "Shall I push it?", Answers: []string{"yes", "no"}},
		{Op: "place", Thread: thread, Mode: CallAsk, Reason: "Tea?"},
		{Op: "place", Thread: thread, Mode: CallAlert, Reason: "Tea.", Answers: []string{"a", "b"}},
		{Op: "place", Thread: thread, Mode: "shout", Reason: "Tea."},
		{Op: "place", Thread: thread, Urgency: "urgent", Reason: "Tea."},
	} {
		if _, err := s.controlOwnerCall(bad, time.Now()); err == nil {
			t.Errorf("placed %+v", bad)
		}
	}
	now := time.Now()
	call, err := s.controlOwnerCall(ask, now)
	if err != nil || call.Mode != CallAsk || call.Note != CallAdvisory {
		t.Fatalf("place: %+v, %v", call, err)
	}
	if _, err := ControlOwnerCall(root, OwnerCallCommand{Op: "status", Thread: "mcp:worker", ID: call.ID}); err == nil {
		t.Error("a worker read a call")
	}
	// Nobody answers: past its life the call is missed and asks on a card.
	later := now.Add(2 * callWindow)
	if err := s.sweepCalls(later); err != nil {
		t.Fatal(err)
	}
	status := OwnerCallCommand{Op: "status", Thread: thread, ID: call.ID}
	got, err := s.controlOwnerCall(status, later)
	topic := callTopicPrefix + call.ID
	if err == nil && got.Note != CallAdvisory {
		t.Errorf("an ask's status does not say it is advice: %q", got.Note)
	}
	if err != nil || got.Outcome != "missed" || got.Card != topic || got.Answer != "" {
		t.Fatalf("missed: %+v, %v", got, err)
	}
	s.topics.mu.Lock()
	cards := withContext(nil, s.topics.state.Context)
	s.topics.mu.Unlock()
	var card record
	for _, c := range cards {
		if c["id"] == topic {
			card = c
		}
	}
	if card == nil || card["ask"] != "Test: tea or coffee?" || card["state"] != "waiting_on_owner" || len(askList(card["options"])) != 2 {
		t.Fatalf("card: %v", card)
	}
	// The pad is given it as a card with buttons, and the tap is taken.
	fold.mu.Lock()
	fold.topicRevision = 0
	err = fold.projectTopics()
	_, asking := fold.asking[topic], fold.asking[topic]
	set := fold.questions[topic]
	hash := fold.known[topic]
	fold.mu.Unlock()
	if err != nil || !asking {
		t.Fatalf("projected: asking %v, %v", asking, err)
	}
	if _, ok := set.resolve(hash, "", "", "tea"); !ok {
		t.Fatalf("the card's question cannot be answered: %q in %+v", hash, set)
	}
	q := questionID{Topic: topic, Hash: hash}
	s.answers.mu.Lock()
	s.answers.put(answer{questionID: q, Body: "tea", Settled: true})
	s.answers.mu.Unlock()
	if err := s.sweepCalls(later); err != nil {
		t.Fatal(err)
	}
	got, err = s.controlOwnerCall(status, later)
	if err != nil || got.Outcome != "confirmed" || got.Answer != "tea" || got.Card != "" {
		t.Fatalf("answered on its card: %+v, %v", got, err)
	}
	s.topics.mu.Lock()
	_, still := s.topics.state.Context[topic]
	s.topics.mu.Unlock()
	if still {
		t.Error("an answered card stayed")
	}
}

func TestWhatThePadHeardIsTheAsksResult(t *testing.T) {
	s, _ := locationServer(t)
	fold := s.openFor(t, "other")
	thread := "mcp:" + overseerCaller
	now := time.Now()
	call, err := s.controlOwnerCall(OwnerCallCommand{Op: "place", Thread: thread, Mode: CallAsk, Reason: "Tea or coffee?", Answers: []string{"tea", "coffee"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	fold.mu.Lock()
	fold.device.write(t, `CREATE TABLE owner_call_state (pk INTEGER PRIMARY KEY, call_id TEXT UNIQUE, state TEXT, reason TEXT NOT NULL DEFAULT '',
		mode TEXT NOT NULL DEFAULT 'talk', expected TEXT NOT NULL DEFAULT '', outcome TEXT NOT NULL DEFAULT '', answer TEXT NOT NULL DEFAULT '',
		missed_shown INTEGER NOT NULL DEFAULT 0)`)
	fold.device.write(t, "INSERT INTO owner_call_state (call_id, state, mode, outcome, answer) VALUES (?, 'ended', 'ask', 'confirmed', 'coffee')", call.ID)
	fold.device.write(t, `INSERT INTO owner_call_state (call_id, state, mode, reason, expected, outcome)
		VALUES ('test:ask:1', 'ended', 'ask', 'Test: tea or coffee?', '["tea","coffee"]', 'unclear')`)
	fold.deviceColumns = nil
	fold.mu.Unlock()
	got, err := s.controlOwnerCall(OwnerCallCommand{Op: "status", Thread: thread, ID: call.ID}, now)
	if err != nil || got.Outcome != "confirmed" || got.Answer != "coffee" {
		t.Fatalf("confirmed: %+v, %v", got, err)
	}
	if err := s.sweepCalls(now); err != nil {
		t.Fatal(err)
	}
	s.topics.mu.Lock()
	_, confirmed := s.topics.state.Context[callTopicPrefix+call.ID]
	_, test := s.topics.state.Context[callTopicPrefix+"test:ask:1"]
	s.topics.mu.Unlock()
	if confirmed {
		t.Error("a confirmed ask put up a card")
	}
	if !test {
		t.Error("an unclear test ask put up no card")
	}
}

func parseSource(t *testing.T, name string) *ast.File {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	return f
}
