// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"strings"
	"testing"
	"time"
)

// lunchChecks is the card as record.cjs writes it (record.md, "Several
// checks on one try card").
func lunchChecks() record {
	check := func(id, trial, ask string) record {
		var options []any
		for _, a := range []string{"Yes, it works", "Still wrong", assumedWorks} {
			options = append(options, record{"label": a, "send": id + ": " + a})
		}
		return record{"id": id, "try": trial, "ask": ask, "detail": "**Try:** " + trial, "options": options}
	}
	return record{"id": "lunch", "title": "Lunch", "purpose": "try", "state": "waiting_on_owner", "ask": "", "asks": []record{
		check("voice", "Say [go to lava](jevons:settings/voice).", "Did “go to lava” work by voice?"),
		check("minimap", "Open the minimap.", "Does the minimap read well?"),
	}}
}

func (p topicPad) checkHash(n int) string {
	p.t.Helper()
	p.sync("chat", p.chat)
	return p.chat.scalar(p.t, "SELECT json_extract(asks,'$["+string(rune('0'+n))+"].ask_hash') FROM topic WHERE id='lunch'")
}

func sentToThread(f fakeT3) []string {
	f.thread.Lock()
	defer f.thread.Unlock()
	var out []string
	for _, item := range f.thread.items {
		if text, _ := item["text"].(string); strings.Contains(text, "[topic lunch]") {
			out = append(out, text)
		}
	}
	return out
}

func TestTryCardChecks(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	writeTopics(t, f.server, []record{lunchChecks()})
	projectTopics(t, f.server)
	const answers = "SELECT group_concat(coalesce(json_extract(value,'$.answer'),'-'),'|') FROM topic, json_each(topic.asks) WHERE topic.id='lunch'"
	a.check(answers, "-|-")
	// Each check offers its own three answers, and no card-wide ones.
	a.check("SELECT group_concat(json_extract(value,'$.send'),'|') FROM topic, json_each(json_extract(topic.asks,'$[0].options')) WHERE topic.id='lunch'",
		"voice: Yes, it works|voice: Still wrong|voice: "+assumedWorks)
	a.check("SELECT coalesce(options,'') IN ('','null') FROM topic WHERE id='lunch'", "1")
	a.check("SELECT json_extract(asks,'$[0].detail') FROM topic", "**Try:** Say [go to lava](jevons:settings/voice).")

	voice, minimap := a.checkHash(0), a.checkHash(1)

	// One check answered: the card stays, and the other still asks.
	a.tap("one", voice, "Yes, it works", "voice: Yes, it works")
	for _, p := range []topicPad{a, b} {
		p.check(answers, "Yes, it works|-")
		p.check("SELECT state||'/'||answered_hash FROM topic WHERE id='lunch'", "waiting_on_owner/")
	}
	// An answer is changed, from the other pad.
	b.tap("two", voice, "Still wrong", "voice: Still wrong")
	a.check(answers, "Still wrong|-")
	// A replay of the older message does not bring the old answer back.
	a.replay("one", voice, "voice: Yes, it works")
	a.check(answers, "Still wrong|-")
	// And back again: the same words as the first are a new choice.
	a.tap("three", voice, "Yes, it works", "voice: Yes, it works")
	b.check(answers, "Yes, it works|-")

	sent := sentToThread(f)
	if len(sent) != 3 {
		t.Fatalf("the Overseer got %d check messages: %q", len(sent), sent)
	}
	for _, s := range sent {
		if !strings.Contains(s, "› Lunch: voice: ") {
			t.Fatalf("the message does not name the card and check: %q", s)
		}
	}
	// The card's name and ref are still read back from such a message.
	if topic, name, ref, ok := padTopic(sent[0], "voice: Yes, it works"); !ok || topic != "lunch" || name != "Lunch" || ref == "" {
		t.Fatalf("read back %q %q %q %v", topic, name, ref, ok)
	}

	// Answers and their changes are shared state: a restart keeps the last.
	f.server.Close()
	serveAgain(t, &f, &a)
	projectTopics(t, f.server)
	a.check(answers, "Yes, it works|-")

	// The last check resolves the card, and it takes no more changes.
	a.tap("four", minimap, assumedWorks, "minimap: "+assumedWorks)
	a.check("SELECT state||'/'||(answered_hash!='') FROM topic WHERE id='lunch'", "in_progress/1")
	a.tap("five", minimap, "Still wrong", "minimap: Still wrong")
	a.check("SELECT refused!='' FROM landing WHERE owner_message='five'", "1")
	if sent := sentToThread(f); len(sent) != 4 {
		t.Fatalf("%d check messages after resolving: %q", len(sent), sent)
	}
}

// A trial of a build keeps its checks and asks them again on a new build;
// any other card with questions is as before.
func TestMarkChecks(t *testing.T) {
	plain := record{"id": "p", "purpose": "try", "asks": []any{record{"id": "a", "ask": "q?"}}}
	markChecks(plain)
	if hasChecks(plain) || askList(plain["asks"])[0]["check"] != nil {
		t.Fatal("a question without a try became a check", plain)
	}
	other := record{"id": "o", "asks": []any{record{"id": "a", "try": "t", "ask": "q?"}}}
	if markChecks(other); askList(other["asks"])[0]["check"] != nil {
		t.Fatal("checks are only for try cards")
	}
	hash := func(commit string) string {
		card := lunchChecks()
		card["commit"] = commit
		markChecks(card)
		return identifyQuestions(card).questions[askList(card["asks"])[0]["ask_hash"].(string)].Hash
	}
	if hash("aaaaaaa") == hash("bbbbbbb") {
		t.Fatal("a new build kept the old answer")
	}
}

func TestBuildTrialKeepsItsChecks(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	old := revisions
	t.Cleanup(func() { revisions = old })
	const built = "abcdef0123456789abcdef0123456789abcdef01"
	revisions = parseHistory(built + ",app")
	card := lunchChecks()
	card["commit"] = built[:9]
	writeTopics(t, f.server, []record{card})
	feed := f.server.topics
	projectTopics(t, f.server)
	feed.mu.Lock()
	feed.state.Builds = map[string]padBuild{"a": {Name: "Fold", App: built}}
	feed.mu.Unlock()
	feed.checkTrials(t.Context(), time.Now())
	f.server.shareTopics()
	for _, p := range []topicPad{a, b} {
		p.check("SELECT count(*)||'/'||coalesce(sum(json_extract(value,'$.check')),0) FROM topic, json_each(topic.asks) WHERE topic.id='lunch'", "2/2")
		p.check("SELECT ask FROM topic WHERE id='lunch'", "")
	}
	// Passed, the card leaves as a trial does; with a failed check it stays
	// for the owner's words to be about.
	a.tap("one", a.checkHash(0), "Yes, it works", "voice: Yes, it works")
	a.tap("two", a.checkHash(1), "Still wrong", "minimap: Still wrong")
	a.check("SELECT state||'/'||(answered_hash!='') FROM topic WHERE id='lunch'", "in_progress/1")
	card["commit"] = built[:10]
	writeTopics(t, f.server, []record{card})
	projectTopics(t, f.server)
	feed.checkTrials(t.Context(), time.Now())
	f.server.shareTopics()
	a.tap("three", a.checkHash(0), "Yes, it works", "voice: Yes, it works")
	a.tap("four", a.checkHash(1), "Yes, it works", "minimap: Yes, it works")
	a.check("SELECT count(*) FROM topic WHERE id='lunch'", "0")
}
