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

// The mark the clerk writes is "focus": true on the topic; it reaches
// topic_source.focus, and a mark anywhere else is named.
func TestTopicFocusFromTheFile(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "topics.json")
	if err := save(path, record{"topics": []record{{"id": "a", "title": "A"}, {"id": "b", "title": "B", "focus": true}}}); err != nil {
		t.Fatal(err)
	}
	chat, err := openLink(filepath.Join(home, "chat.db"), chatDDL, true)
	if err != nil {
		t.Fatal(err)
	}
	defer chat.close()
	server := &Server{config: Config{Topics: path}, registry: Registry{Root: home}}
	l := &session{user: &personal{service: server, dev: Device{ID: "pad"}}, chat: chat, feed: &topicFeed{server: server}}
	if err := l.loadTopics(); err != nil {
		t.Fatal(err)
	}
	if got := chat.scalar(t, "SELECT focus FROM topic_source WHERE pk = 1"); got != "b" {
		t.Fatalf("focus %q", got)
	}
	if err := CheckTopicFile(path); err != nil {
		t.Fatal(err)
	}
}

func TestMisplacedTopicFocusIsRefused(t *testing.T) {
	topic := func(id string, focus any) record { return record{"id": id, "focus": focus} }
	for name, c := range map[string]struct {
		top    string
		topics []record
		want   string
		id     string
	}{
		"top of the file": {top: `"a"`, topics: []record{{"id": "a"}}, want: "top of the topics file"},
		"not a flag":      {topics: []record{topic("a", "yes")}, want: "true or false"},
		"two topics":      {topics: []record{topic("a", true), topic("b", true)}, want: "already on a", id: "a"},
		"on a question":   {topics: []record{{"id": "a", "asks": []any{record{"focus": true}}}}, want: "on a question"},
	} {
		id, problems := topicFocus(c.topics, json.RawMessage(c.top))
		if id != c.id || !strings.Contains(strings.Join(problems, "\n"), c.want) {
			t.Errorf("%s: %q %q", name, id, problems)
		}
	}
	// The clerk's check fails on it.
	path := filepath.Join(t.TempDir(), "topics.json")
	if err := os.WriteFile(path, []byte(`{"focus":"a","topics":[{"id":"a"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckTopicFile(path); err == nil || !strings.Contains(err.Error(), "focus") {
		t.Fatalf("check: %v", err)
	}
}
