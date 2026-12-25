// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os"
	"path/filepath"
	"testing"
)

// A topic's symbol (an emoji the agent gives it) rides in the topic row the
// pads sync, for where there is no room for words: a car's screen
// (nowplaying.luau). Setting or changing it alone updates the row and leaves
// the question as it was; an omitted symbol is stored empty.
func TestTopicSymbolReachesThePads(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "topics.json")
	topics := []record{
		{"id": "ferry", "badge": "Ferry", "title": "Ferry times", "state": "waiting_on_owner", "ask": "Which sailing?", "symbol": "⛴️"},
		{"id": "jevons", "title": "Jevons", "state": "in_progress", "summary": "Standalone"},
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
	l.feed = &topicFeed{server: l.user.service}
	if err := l.loadTopics(); err != nil {
		t.Fatal(err)
	}
	if got := chat.scalar(t, "SELECT symbol FROM topic WHERE id='ferry'"); got != "⛴️" {
		t.Fatalf("ferry's symbol: %q", got)
	}
	if got := chat.scalar(t, "SELECT symbol FROM topic WHERE id='jevons'"); got != "" {
		t.Fatalf("an omitted symbol was invented: %q", got)
	}
	hash := chat.scalar(t, "SELECT ask_hash FROM topic WHERE id='ferry'")

	topics[0]["symbol"] = "🚢"
	topics[1]["symbol"] = "🤖"
	if err := save(path, record{"topics": topics}); err != nil {
		t.Fatal(err)
	}
	if err := l.loadTopics(); err != nil {
		t.Fatal(err)
	}
	if got := chat.scalar(t, "SELECT symbol FROM topic WHERE id='ferry'"); got != "🚢" {
		t.Fatalf("a changed symbol did not reach the row: %q", got)
	}
	if got := chat.scalar(t, "SELECT symbol FROM topic WHERE id='jevons'"); got != "🤖" {
		t.Fatalf("a symbol set later did not reach the row: %q", got)
	}
	if got := chat.scalar(t, "SELECT ask_hash FROM topic WHERE id='ferry'"); got != hash {
		t.Fatalf("the symbol rewrote the question hash %s -> %s", hash, got)
	}
}
