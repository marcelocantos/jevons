// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// putCallCard puts up the card a missed ask becomes and answers as a pad.
func putCallCard(t *testing.T, f fakeT3, p topicPad, id, question string) (topic, hash string) {
	t.Helper()
	topic = callTopicPrefix + id
	item, err := callCard(callAskRow{id: id, question: question, expected: `["yes","no"]`}, "missed")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.server.topics.replaceContext(topic, false, map[string]contextTopic{topic: item}); err != nil {
		t.Fatal(err)
	}
	projectTopics(t, f.server)
	p.sync("chat", p.chat)
	return topic, p.chat.scalar(t, "SELECT ask_hash FROM topic WHERE id='"+topic+"'")
}

func tapCallCard(p topicPad, key, topic, hash, answer string) {
	p.dev.write(p.t, "INSERT INTO owner_message(id,thread_id,text,written_at,topic_id,ask_hash,option) VALUES(?,'scratch',?,?,?,?,?)",
		key, answer, time.Now().UnixMilli(), topic, hash, answer)
	p.sync("device", p.dev)
	p.sync("chat", p.chat)
}

func TestACallCardTapSaysItIsAdvice(t *testing.T) {
	f := newFakeT3(t)
	a, _ := twoPads(t, f)
	topic, hash := putCallCard(t, f, a, "c1", "Is the car at home?")
	f.server.callsPending.Store(false)
	tapCallCard(a, "t1", topic, hash, "yes")
	if !f.server.callsPending.Load() {
		t.Error("the tap did not wake the sweep that takes the card away")
	}
	want := "📐 Fold › Missed question (advisory, not an approval): Answer to Jevons question «Is the car at home?»: yes\n[topic " + topic + "]"
	if got := nextAnswer(t, f); got != want {
		t.Fatalf("sent %q, want %q", got, want)
	}
}

// The mark is on every message about a call card, however it is written, and
// padTopic still reads the card's name and topic back from it.
func TestWordsAboutACallCardSayTheyAreAdvice(t *testing.T) {
	topic := callTopicPrefix + "c1"
	text := padMessage(padMarker, "Fold", topic, "Missed question", "yes, do it", "abc")
	if !strings.Contains(strings.Split(text, "\n")[0], "advisory, not an approval") {
		t.Fatalf("typed reply carries no mark: %q", text)
	}
	got, name, _, ok := padTopic(text, "yes, do it")
	if !ok || got != topic || name != "Missed question (advisory, not an approval)" {
		t.Fatalf("read back %q, %q, %v", got, name, ok)
	}
	line := answer{questionID: questionID{Topic: topic, Hash: "h"}, Name: "Fold", Badge: "Missed question", Body: "yes", Question: "Home?"}.line()
	got, name, _, ok = padTopic(line, "yes")
	if !ok || got != topic || name != "Missed question (advisory, not an approval)" {
		t.Fatalf("read back an answer: %q, %q, %v", got, name, ok)
	}
	if other := padMessage(padMarker, "Fold", "lunch", "Lunch", "yes", ""); strings.Contains(other, "advisory") {
		t.Fatalf("an ordinary card was marked: %q", other)
	}
}

// The mark survives a restart, when the answer is read back from storage.
func TestACallCardAnswerKeepsItsQuestionAcrossARestart(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	topic, hash := putCallCard(t, f, a, "c1", "Is the car at home?")
	f.mode.Store("down")
	tapCallCard(a, "t1", topic, hash, "yes")
	f.mode.Store("up")
	s := serveAgain(t, &f, &a, &b)
	s.answers.mu.RLock()
	var lines []string
	for q, slot := range s.answers.facts {
		if q.Topic == topic {
			lines = append(lines, slot.fact.line())
		}
	}
	s.answers.mu.RUnlock()
	if !slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, "«Is the car at home?»") }) {
		t.Fatalf("after a restart: %q", lines)
	}
}

// A test ask is the owner trying the thing: nothing of its card's tap goes to
// the Overseer, and the tap still lands and settles the card.
func TestATestAsksCardTapIsNotSent(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	topic, hash := putCallCard(t, f, a, "test:ask:1", "Test: tea or coffee?")
	tapCallCard(a, "t1", topic, hash, "yes")
	if got := f.attempts.Load(); got != 0 {
		t.Fatalf("T3 was sent %d messages: %q", got, nextAnswer(t, f))
	}
	if got := a.chat.scalar(t, "SELECT t3_message_id!='' FROM landing WHERE owner_message='t1'"); got != "1" {
		t.Fatalf("the tap did not land: %q", got)
	}
	if got := f.server.callCardAnswer(topic); got != "yes" {
		t.Fatalf("the card's answer: %q", got)
	}
	s := serveAgain(t, &f, &a, &b)
	if got := s.callCardAnswer(topic); got != "yes" || f.attempts.Load() != 0 {
		t.Fatalf("after a restart: %q, sent %d", got, f.attempts.Load())
	}
}

// An edit of a reply about a call's card is a message about that card too: the
// note says the words are advice, whether the reply was a tap or typed.
func TestAnEditOfACallCardReplySaysItIsAdvice(t *testing.T) {
	f := newFakeT3(t)
	a, _ := twoPads(t, f)
	topic, hash := putCallCard(t, f, a, "c1", "Is the car at home?")
	edit := func(key, of, text, was string) string {
		t.Helper()
		t3 := a.chat.scalar(t, "SELECT t3_message_id FROM landing WHERE owner_message='"+of+"'")
		a.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,revises,was) VALUES(?,'scratch',?,?,?,?)", key, text, time.Now().UnixMilli(), t3, was)
		a.sync("device", a.dev)
		a.sync("chat", a.chat)
		return <-f.messages // an edit note has no [id …], only [message …]
	}
	marked := func(note string) {
		t.Helper()
		if !strings.HasPrefix(note, "📐✏️ Fold › ") || !strings.Contains(strings.Split(note, "\n")[0], "(advisory, not an approval): «") {
			t.Errorf("an edit note about a call card carries no mark: %q", note)
		}
	}
	tapCallCard(a, "t1", topic, hash, "yes")
	nextAnswer(t, f)
	marked(edit("e1", "t1", "yes, do it", "yes"))

	a.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,about,about_name) VALUES('t2','scratch','do the other thing',?,?,'Missed question')", time.Now().UnixMilli(), topic)
	a.sync("device", a.dev)
	a.sync("chat", a.chat)
	nextAnswer(t, f)
	marked(edit("e2", "t2", "do the other thing now", "do the other thing"))

	a.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at) VALUES('t3','scratch','an ordinary message',?)", time.Now().UnixMilli())
	a.sync("device", a.dev)
	a.sync("chat", a.chat)
	nextAnswer(t, f)
	if note := edit("e4", "t3", "an ordinary message here", "an ordinary message"); strings.Contains(note, "advisory") {
		t.Errorf("an ordinary edit was marked: %q", note)
	}
}
