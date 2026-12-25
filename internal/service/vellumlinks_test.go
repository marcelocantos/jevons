// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestParseVellumReader(t *testing.T) {
	config := "viewer:\n  remote:\n    url: https://mac.example.ts.net:18749\n    folders:\n      - ~/work\n      - /private/tmp/claude-501\n      - relative\n"
	got, err := parseVellumReader([]byte(config), "/Users/x")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/Users/x/work", "/private/tmp/claude-501", "/tmp/claude-501"}
	if got.URL != "https://mac.example.ts.net:18749" || !slices.Equal(got.Roots, want) {
		t.Fatalf("got %+v", got)
	}
	// No reader is not a fault; a broken one is named.
	if got, err := parseVellumReader([]byte("viewer: {}\n"), "/Users/x"); got != nil || err != nil {
		t.Fatalf("no reader: %v %v", got, err)
	}
	for _, bad := range []string{"viewer: [", "viewer:\n  remote:\n    url: ftp://h\n    folders: [/a]\n", "viewer:\n  remote:\n    url: https://h\n"} {
		if got, err := parseVellumReader([]byte(bad), "/Users/x"); got != nil || err == nil {
			t.Fatalf("%q: %v %v", bad, got, err)
		}
	}
}

// Vellum's reader reaches the pad in topic_source.links, follows the
// configuration when it changes and goes when it does.
func TestVellumReaderReachesThePad(t *testing.T) {
	home := t.TempDir()
	config := filepath.Join(home, "config.yaml")
	write := func(folder string) {
		t.Helper()
		data := "viewer:\n  remote:\n    url: https://mac.example\n    folders: [" + folder + "]\n"
		if err := os.WriteFile(config, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	master, err := openLink(filepath.Join(home, "chat.db"), chatDDL, true)
	if err != nil {
		t.Fatal(err)
	}
	defer master.close()
	pad := clientLink(t, chatDDL, false)
	f := &topicFeed{source: topicFile{Topics: []record{{"id": "a", "title": "A"}}}, revision: 1, vellum: vellumBook{path: config}}
	l := &session{chat: master, feed: f}
	links := func() string {
		t.Helper()
		f.vellum.looked = time.Time{}
		f.lookForVellumReader()
		if err := l.projectTopics(); err != nil {
			t.Fatal(err)
		}
		directSync(t, l.chat, pad)
		return pad.scalar(t, "SELECT links FROM topic_source WHERE pk = 1")
	}
	reader := func(got string) []string {
		t.Helper()
		var parsed struct{ Vellum vellumReader }
		if err := json.Unmarshal([]byte(got), &parsed); err != nil {
			t.Fatal(got)
		}
		return parsed.Vellum.Roots
	}
	write("/srv/one")
	if got := reader(links()); !slices.Equal(got, []string{"/srv/one"}) {
		t.Fatalf("roots %v", got)
	}
	write("/srv/two-changed")
	if got := reader(links()); !slices.Equal(got, []string{"/srv/two-changed"}) {
		t.Fatalf("a changed configuration: %v", got)
	}
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	if got := links(); got != "null" && got != "{}" {
		t.Fatalf("no configuration: %s", got)
	}
}
