// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Kind rides in the topic record the pads already sync. Promoting a topic
// to a theme, or back, does not change its id, its question, or which
// topic is selected. An omitted kind is left omitted.
func TestTopicKindIsNotTheQuestion(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "topics.json")
	topics := []record{
		{"id": "game-revenue", "badge": "Revenue", "title": "Game revenue", "state": "result_ready", "summary": "The week", "kind": "theme",
			"links": []any{record{"label": "The report", "url": "https://example.com/revenue"}}},
		{"id": "jevons", "title": "Jevons", "state": "in_progress", "summary": "Standalone"},
		{"id": "tarnby", "title": "Tarnby", "state": "waiting_on_owner", "ask": "Continue the trial?", "options": []any{record{"label": "Yes", "send": "Yes"}}},
		{"id": "focus", "title": "Focus", "state": "result_ready", "summary": "Monday", "kind": "discussion",
			"links": []any{record{"label": "The review", "url": "https://example.com/focus"}}},
	}
	if err := save(path, record{"topics": topics}); err != nil {
		t.Fatal(err)
	}
	chat, err := openLink(filepath.Join(home, "chat.db"), chatDDL, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(chat.close)
	l := &session{
		user: &personal{
			service: &Server{config: Config{Topics: path}, registry: Registry{Root: home}},
			dev:     Device{ID: "pad"},
		},
		chat: chat,
	}
	l.feed = &topicFeed{server: l.user.service, state: topicState{Selection: pick{ID: "jevons", Device: "pad", At: 1, How: "tap"}}}
	if err := l.loadTopics(); err != nil {
		t.Fatal(err)
	}
	parse := func(id string) map[string]any {
		t.Helper()
		raw := chat.scalar(t, `SELECT CASE WHEN kind='' THEN json_object('id',id,'ask',ask,'ask_hash',ask_hash,'state',state)
			ELSE json_object('id',id,'ask',ask,'ask_hash',ask_hash,'state',state,'kind',kind) END FROM topic WHERE id='`+id+"'")
		var parsed map[string]any
		if json.Unmarshal([]byte(raw), &parsed) != nil {
			t.Fatal(raw)
		}
		return parsed
	}
	if got := strings.Join(chat.column(t, "SELECT id FROM topic ORDER BY ord"), ","); got != "game-revenue,jevons,tarnby,focus" {
		t.Fatalf("order: %s", got)
	}
	if got := chat.scalar(t, "SELECT topic_id FROM topic_selected WHERE pk=1"); got != "jevons" {
		t.Fatalf("selection: %s", got)
	}
	tarnby := parse("tarnby")
	jevons := parse("jevons")
	tarnbyHash, _ := tarnby["ask_hash"].(string)
	jevonsHash, _ := jevons["ask_hash"].(string)
	if tarnbyHash == "" || jevonsHash == "" {
		t.Fatalf("missing hash tarnby=%q jevons=%q", tarnbyHash, jevonsHash)
	}
	if tarnby["ask"] != "Continue the trial?" || tarnby["state"] != "waiting_on_owner" {
		t.Fatalf("waiting topic: %v", tarnby)
	}
	if _, ok := jevons["kind"]; ok {
		t.Fatalf("omitted kind was invented: %v", jevons["kind"])
	}
	if parse("game-revenue")["kind"] != "theme" {
		t.Fatalf("theme was dropped: %v", parse("game-revenue")["kind"])
	}
	if parse("focus")["kind"] != "discussion" {
		t.Fatalf("explicit discussion was rewritten: %v", parse("focus")["kind"])
	}

	// Promote Jevons, demote Game revenue, leave the open question alone.
	topics[0]["kind"] = "discussion"
	topics[1]["kind"] = "theme"
	if err := save(path, record{"topics": topics}); err != nil {
		t.Fatal(err)
	}
	if err := l.loadTopics(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(chat.column(t, "SELECT id FROM topic ORDER BY ord"), ","); got != "game-revenue,jevons,tarnby,focus" {
		t.Fatalf("order after promotion: %s", got)
	}
	if got := chat.scalar(t, "SELECT topic_id FROM topic_selected WHERE pk=1"); got != "jevons" {
		t.Fatalf("selection after promotion: %s", got)
	}
	tarnby = parse("tarnby")
	jevons = parse("jevons")
	if tarnby["ask_hash"] != tarnbyHash || jevons["ask_hash"] != jevonsHash {
		t.Fatalf("kind rewrote the question hash tarnby %s -> %s, jevons %s -> %s", tarnbyHash, tarnby["ask_hash"], jevonsHash, jevons["ask_hash"])
	}
	if tarnby["id"] != "tarnby" || tarnby["ask"] != "Continue the trial?" || tarnby["state"] != "waiting_on_owner" {
		t.Fatalf("promotion changed the waiting topic: %v", tarnby)
	}
	if jevons["kind"] != "theme" || jevons["state"] != "in_progress" {
		t.Fatalf("jevons after promotion: %v", jevons)
	}
	if parse("game-revenue")["kind"] != "discussion" || parse("game-revenue")["id"] != "game-revenue" {
		t.Fatalf("demotion: %v", parse("game-revenue"))
	}
}
