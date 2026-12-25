// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPrepareTopicLinksDropsWhatAPadMustNotOpen(t *testing.T) {
	topic := record{"id": "focus", "links": []any{
		record{"label": " Read it ", "url": " https://example.com/review "},
		record{"label": "script", "url": "javascript:alert(1)"},
		record{"label": "disk", "url": "file:///etc/passwd"},
		record{"label": "intent", "url": "intent://open"},
		record{"label": "bare", "url": "example.com"},
		record{"label": "empty-host", "url": "https://"},
		record{"url": "https://example.com/no-label"},
		record{"label": "   ", "url": "https://example.com/blank"},
		record{"label": "notes", "url": "http://notes.example/a"},
		"not-an-object",
		nil,
		1,
	}}
	problems := prepareTopicLinks(topic)
	text := strings.Join(problems, "\n")
	// Each refusal says why (never which link: logsafe.go).
	for _, want := range []string{"links[1] is not an http(s) url (its scheme is not http or https)", "links[5] is not an http(s) url (it has no host)", "no label", "not an object"} {
		if !strings.Contains(text, want) && !strings.Contains(strings.ToLower(text), strings.ToLower(want)) {
			t.Errorf("dropped entry not named in %q (missing %q)", text, want)
		}
	}
	links, _ := topic["links"].([]record)
	if len(links) != 2 || links[0]["label"] != "Read it" || links[0]["url"] != "https://example.com/review" || links[1]["url"] != "http://notes.example/a" {
		t.Fatalf("kept %+v", links)
	}
	// The same list a second time changes nothing: a reload does not drop a good link.
	if again := prepareTopicLinks(topic); len(again) != 0 {
		t.Fatal(again)
	}
	if len(topic["links"].([]record)) != 2 {
		t.Fatal(topic["links"])
	}
}

func TestPrepareTopicLinksTakesALoneLink(t *testing.T) {
	topic := record{"id": "step", "link": " https://example.com/audit "}
	if problems := prepareTopicLinks(topic); len(problems) != 0 {
		t.Fatal(problems)
	}
	links, _ := topic["links"].([]record)
	if len(links) != 1 || links[0]["url"] != "https://example.com/audit" || links[0]["label"] != "Open page" || topic["link"] != nil {
		t.Fatalf("%+v", topic)
	}
	both := record{"id": "step", "link": "https://example.com/a", "links": []any{record{"label": "A", "url": "https://example.com/a"}}}
	prepareTopicLinks(both)
	if links, _ = both["links"].([]record); len(links) != 1 || links[0]["label"] != "A" {
		t.Fatalf("%+v", links)
	}
}

func TestPrepareTopicLinksNeverPanics(t *testing.T) {
	for _, links := range []any{nil, "x", 1, true, map[string]any{"label": 1, "url": true}, []any{nil, 1, true, map[string]any{"label": "a", "url": 2}}} {
		topic := record{"id": "t", "links": links}
		prepareTopicLinks(topic)
	}
	topic := record{"id": "t", "links": "nope"}
	problems := prepareTopicLinks(topic)
	if len(problems) != 1 || topic["links"] != nil {
		t.Fatalf("%v %+v", problems, topic)
	}
}

func TestCheckTopicsFailsOnlyAReadyTopicWithNoLink(t *testing.T) {
	ready := record{"id": "focus", "state": "result_ready"}
	done := record{"id": "ship", "state": "done", "links": []any{record{"label": "x", "url": "javascript:alert(1)"}}}
	working := record{"id": "work", "state": "in_progress"}
	prepareTopicLinks(ready)
	prepareTopicLinks(done)
	prepareTopicLinks(working)
	err := CheckTopics([]record{ready, done, working})
	if err == nil || !strings.Contains(err.Error(), "focus") || !strings.Contains(err.Error(), "ship") || strings.Contains(err.Error(), "work") {
		t.Fatalf("%v", err)
	}
	ready["links"] = []record{{"label": "Read it", "url": "https://example.com/review"}}
	done["state"] = "in_progress"
	if err := CheckTopics([]record{ready, done, working}); err != nil {
		t.Fatal(err)
	}
}

func TestCheckTopicFileIsTheClerkCheck(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "topics.json")
	body := []byte(`{"topics":[
		{"id":"focus","title":"Focus","state":"result_ready","links":[{"label":"bad","url":"javascript:alert(1)"}]},
		{"id":"work","title":"Work","state":"in_progress"}
	]}`)
	if err := os.WriteFile(path, body, 0644); err != nil {
		t.Fatal(err)
	}
	err := CheckTopicFile(path)
	if err == nil || !strings.Contains(err.Error(), "focus") {
		t.Fatalf("%v", err)
	}
	body = []byte(`{"topics":[
		{"id":"focus","title":"Focus","state":"result_ready","links":[
			{"label":"Read it","url":"https://example.com/review"},
			{"label":"bad","url":"file:///tmp/x"}
		]}
	]}`)
	if err := os.WriteFile(path, body, 0644); err != nil {
		t.Fatal(err)
	}
	if err := CheckTopicFile(path); err != nil {
		t.Fatal(err)
	}
}

func TestLoadTopicsStoresOnlyWebLinks(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "topics.json")
	if err := save(path, record{"topics": []record{
		{"id": "focus", "title": "Focus", "state": "result_ready", "summary": "Read it", "links": []any{
			record{"label": "Read the review", "url": "https://example.com/review"},
			record{"label": "bad", "url": "javascript:alert(1)"},
			"nope",
		}},
		{"id": "work", "title": "Work", "state": "in_progress", "links": []any{
			record{"label": "notes", "url": "http://notes.example/a"},
		}},
		{"id": "bare", "title": "Bare", "state": "result_ready", "summary": "Nothing to open"},
	}}); err != nil {
		t.Fatal(err)
	}
	logged := &syncBuffer{}
	log.SetOutput(logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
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
	l.feed = &topicFeed{server: l.user.service}
	if err := l.loadTopics(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logged.String(), "javascript") || !strings.Contains(logged.String(), "its scheme is not http or https") || !strings.Contains(logged.String(), "not an object") || !strings.Contains(logged.String(), "bare") {
		t.Fatalf("drop was silent: %s", logged.String())
	}
	if !strings.Contains(chat.scalar(t, "SELECT json_object('title',title,'summary',summary,'detail',detail,'state',state,'links',links,'ask_hash',ask_hash) FROM topic WHERE id='bare'"), "Nothing to open") {
		t.Fatal("a ready topic with no link was not served")
	}
	stored := chat.scalar(t, "SELECT json_object('title',title,'summary',summary,'detail',detail,'state',state,'links',links,'ask_hash',ask_hash) FROM topic WHERE id='focus'")
	if strings.Contains(stored, "javascript") || strings.Contains(stored, "nope") || !strings.Contains(stored, "https://example.com/review") {
		t.Fatalf("topic row: %s", stored)
	}
	column := chat.scalar(t, "SELECT links FROM topic WHERE id='focus'")
	if column != `[{"label":"Read the review","url":"https://example.com/review"}]` {
		t.Fatalf("links column: %s", column)
	}
	if !strings.Contains(chat.scalar(t, "SELECT json_object('title',title,'summary',summary,'detail',detail,'state',state,'links',links,'ask_hash',ask_hash) FROM topic WHERE id='work'"), "http://notes.example/a") {
		t.Fatal("in-progress link was dropped")
	}
	// The question hash ignores links: the same topic with another link is the same question.
	before := chat.scalar(t, "SELECT json_object('title',title,'summary',summary,'detail',detail,'state',state,'links',links,'ask_hash',ask_hash) FROM topic WHERE id='focus'")
	var parsed map[string]any
	if json.Unmarshal([]byte(before), &parsed) != nil {
		t.Fatal(before)
	}
	hash, _ := parsed["ask_hash"].(string)
	if err := save(path, record{"topics": []record{
		{"id": "focus", "title": "Focus", "state": "result_ready", "summary": "Read it", "links": []any{
			record{"label": "Read the review", "url": "https://example.com/review"},
			record{"label": "Notes", "url": "https://example.com/notes"},
		}},
		{"id": "work", "title": "Work", "state": "in_progress"},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := l.loadTopics(); err != nil {
		t.Fatal(err)
	}
	after := chat.scalar(t, "SELECT json_object('title',title,'summary',summary,'detail',detail,'state',state,'links',links,'ask_hash',ask_hash) FROM topic WHERE id='focus'")
	parsed = nil
	if json.Unmarshal([]byte(after), &parsed) != nil {
		t.Fatal(after)
	}
	if parsed["ask_hash"] != hash {
		t.Fatalf("link change rewrote the question hash %s -> %s", hash, parsed["ask_hash"])
	}
	if !strings.Contains(after, "https://example.com/notes") {
		t.Fatalf("second link not stored: %s", after)
	}
}

func TestLinksColumnIsAdditive(t *testing.T) {
	old := strings.Replace(chatDDL, ",\n  links TEXT NOT NULL DEFAULT '[]'\n", "\n", 1)
	if old == chatDDL {
		t.Fatal("the links column is not where the migration test expects it")
	}
	path := filepath.Join(t.TempDir(), "chat.db")
	first, err := openLink(path, old, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.db.Exec("INSERT INTO topics(pk,id,ord,topic_json) VALUES(1,'lunch',0,?)", `{"id":"lunch","title":"Lunch"}`); err != nil {
		t.Fatal(err)
	}
	first.close()
	next, err := openLink(path, chatDDL, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(next.close)
	if got := next.scalar(t, "SELECT topic_json FROM topics"); !strings.Contains(got, "Lunch") {
		t.Fatalf("old topic lost: %s", got)
	}
	if got := next.scalar(t, "SELECT links FROM topics"); got != "[]" {
		t.Fatalf("new column: %q", got)
	}
}

func TestLinkChangeKeepsTheOpenQuestion(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	hash := a.chat.scalar(t, "SELECT ask_hash FROM topic")
	a.dev.write(t, "INSERT INTO topic_pick VALUES(1,'lunch',100,'tap')")
	a.sync("device", a.dev)
	b.check(selectedSQL, "lunch")
	topic := record{"id": "lunch", "kind": "theme", "title": "Lunch", "state": "waiting_on_owner", "ask": "Where?", "options": []record{{"label": "Park", "send": "By the river."}}}
	for _, url := range []string{"https://example.com/1", "http://example.com/2"} {
		topic["links"] = []record{{"label": "Map", "url": url}, {"label": "Invalid", "url": "file:///map"}}
		writeTopics(t, f.server, []record{topic})
		if err := f.server.topics.poll(); err != nil {
			t.Fatal(err)
		}
		f.server.shareTopics()
		for _, pad := range []topicPad{a, b} {
			pad.check("SELECT links FROM topic", encoded([]record{{"label": "Map", "url": url}}))
			pad.check("SELECT kind FROM topic", "theme")
			pad.check("SELECT ask_hash FROM topic", hash)
			pad.check("SELECT topic_id || ':' || at FROM topic_selected", "lunch:100")
		}
	}
}

// A standing topic problem is logged when it appears and when it clears,
// not on every re-read (notes/log-gaps-2026-12-18.md item 13).
func TestTopicProblemsAreLoggedOnTransition(t *testing.T) {
	out := &syncBuffer{}
	log.SetOutput(out)
	defer log.SetOutput(os.Stderr)
	var p problemLog
	start := time.Now()
	for range 3 {
		p.begin()
		p.seen("links[0] is not an http(s) url")
		p.settle(start)
	}
	p.begin()
	p.settle(start.Add(90 * time.Second))
	got := out.String()
	if strings.Count(got, "topics: problem: links[0]") != 1 || strings.Count(got, "topics: cleared after 1m30s: links[0]") != 1 {
		t.Fatalf("want one problem line and one cleared line:\n%s", got)
	}
}

func TestTopicLinkOpensOnSelectionOnlyWhenItCan(t *testing.T) {
	topic := record{"id": "go", "links": []any{
		map[string]any{"label": "Vellum", "url": "https://vellum.example.ts.net/view", "open": true},
		map[string]any{"label": "Plain", "url": "https://example.com/a", "open": false},
		map[string]any{"label": "Unmarked", "url": "https://example.com/b"},
		map[string]any{"label": "Insecure", "url": "http://example.com/c", "open": true},
		map[string]any{"label": "Credentials", "url": "https://u:p@example.com/d", "open": true},
		map[string]any{"label": "Odd", "url": "https://example.com/e", "open": "yes"},
	}}
	problems := prepareTopicLinks(topic)
	kept, _ := topic["links"].([]record)
	if len(kept) != 3 || kept[0]["open"] != true || kept[1]["open"] != nil || kept[2]["open"] != nil {
		t.Fatalf("kept %+v", kept)
	}
	if len(problems) != 3 {
		t.Fatalf("problems %v", problems)
	}
	for _, p := range problems {
		if strings.Contains(p, "u:p") {
			t.Fatalf("a problem repeats a credential: %q", p)
		}
	}
}
