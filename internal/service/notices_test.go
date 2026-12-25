// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNoticeSocket(t *testing.T) {
	// Long macOS temporary paths may not fit sun_path.
	root, err := os.MkdirTemp("", "jn-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	s := openServerIn(t, root)
	start := func() func() {
		stop, err := s.StartNotices()
		if err != nil {
			t.Fatal(err)
		}
		return stop
	}
	n := NoticeChange{Op: "raise", Source: "spyder", Key: "device:x/approval", Title: "Approve X", Body: "Unlock X", Severity: "warning", Action: "https://example.invalid/device/x"}
	send := func(n NoticeChange) {
		t.Helper()
		if err := Notify(root, n); err != nil {
			t.Fatal(err)
		}
	}
	stop := start()
	info, err := os.Lstat(filepath.Join(root, noticeSocket))
	if err != nil || info.Mode().Perm() != 0600 || info.Mode()&os.ModeSocket == 0 {
		t.Fatal("socket is not private", err)
	}
	if other, err := s.StartNotices(); err == nil {
		other()
		t.Fatal("replaced live socket")
	}
	send(n)
	stop()
	// Reopen before any session exists. The pad's replica must catch up.
	defer start()()
	fold := s.openFor(t, "fold")
	pad := clientLink(t, chatBaseDDL, false)
	read := func(sql string) string {
		t.Helper()
		directSync(t, fold.chat, pad)
		return pad.scalar(t, sql)
	}
	const identity = "SELECT pk || '/' || raised_at FROM topic WHERE id LIKE 'notice:spyder/%'"
	first := read(identity)
	if first == "" {
		t.Fatal("no persisted notice")
	}
	n.Body = "Use Settings"
	send(n)
	if read(identity) != first || read("SELECT summary FROM topic WHERE id LIKE 'notice:spyder/%'") != n.Body {
		t.Fatal("update changed identity or did not arrive")
	}
	other := n
	other.Source = "cv"
	send(other)
	clear := NoticeChange{Op: "clear", Source: n.Source, Key: n.Key}
	send(clear)
	send(clear)
	if read("SELECT COUNT(*) FROM topic WHERE ephemeral=1") != "1" || read("SELECT title FROM topic WHERE ephemeral=1") != "cv · Approve X" {
		t.Fatal("clear affected wrong source")
	}
	send(n)
	if read("SELECT pk FROM topic WHERE id LIKE 'notice:spyder/%'") != strings.Split(first, "/")[0] {
		t.Fatal("reopen moved the topic")
	}
	pippa := s.openFor(t, "pippa")
	const id = "notice:spyder/device:x/approval"
	hash := fold.known[id]
	at := time.Now().UnixMilli()
	if err := fold.snoozeTopic(id, "1h", at, hash); err != nil {
		t.Fatal(err)
	}
	n.Body = "Still waiting"
	send(n)
	const snoozed = "SELECT COUNT(*) FROM topic WHERE snoozed_until>0 AND purpose='warning'"
	if pippa.chat.scalar(t, snoozed) != "1" {
		t.Fatal("an edit woke the other pad")
	}
	n.Severity = "critical"
	send(n)
	if read(snoozed) != "0" || fold.known[id] == hash {
		t.Fatal("escalation did not wake the topic")
	}
	if err := fold.snoozeTopic(id, "1h", at+1, fold.known[id]); err != nil {
		t.Fatal(err)
	}
	send(clear)
	if pippa.chat.scalar(t, "SELECT COUNT(*) FROM topic WHERE ephemeral=1") != "1" {
		t.Fatal("resolved snooze remains")
	}
	send(n)
	if read(snoozed) != "0" {
		t.Fatal("new occurrence inherited snooze")
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("POST", "/v1/notices", nil))
	if w.Code != 404 {
		t.Fatal("network route", w.Code)
	}
}

func TestNoticeInput(t *testing.T) {
	n := NoticeChange{Op: "raise", Source: "spyder", Key: "x", Severity: "critical", Title: "Approve X"}
	for _, bad := range []string{"http://test", "https://a:b@example.org", "javascript:alert()", "https:///x", "https://example.org\\x"} {
		n.Action = bad
		if n.validate() == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	n.Action = ""
	for _, source := range []string{"loadmon", "", "a/b", "a:b"} {
		n.Source = source
		if n.validate() == nil {
			t.Errorf("accepted %q", source)
		}
	}
}

// A notice is a topic like any other (the owner, 2026-12-23): its id is what
// the pad's divider and the agent's [topic <id>] line carry, so a key that
// could not stand there is refused at the producer.
func TestNoticeKeyMustBeATopicID(t *testing.T) {
	n := NoticeChange{Op: "raise", Source: "voice", Key: "runaway-audio", Severity: "warning", Title: "Voice may be running away"}
	if err := n.validate(); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"a b", "a]b", "a[b", "a\u2028b"} {
		n.Key = key
		if n.validate() == nil {
			t.Errorf("accepted key %q", key)
		}
	}
	if err := (&topicFeed{}).replaceContext("notice:voice/", true, map[string]contextTopic{"notice:voice/a b": {Title: "x"}}); err == nil {
		t.Error("replaceContext took an id a machine line cannot carry")
	}
}

func TestNoticeListenerRejectsUnsafePaths(t *testing.T) {
	root, err := os.MkdirTemp("", "jn-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	s := &Server{registry: Registry{Root: root}}
	if err := os.Chmod(root, 0755); err != nil {
		t.Fatal(err)
	}
	if stop, err := s.StartNotices(); err == nil {
		stop()
		t.Fatal("accepted a public directory")
	}
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, noticeSocket)
	if err := os.Symlink("unrelated", path); err != nil {
		t.Fatal(err)
	}
	if stop, err := s.StartNotices(); err == nil {
		stop()
		t.Fatal("removed an unrelated symlink")
	}
	if _, err := os.Readlink(path); err != nil {
		t.Fatal(err)
	}
}
