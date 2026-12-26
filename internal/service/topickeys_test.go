// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"path/filepath"
	"strings"
	"testing"
)

func (l *session) writeTopics() error {
	return l.writeTopicRows(topicFile{}, pick{}, "")
}

func (t *link) column(test *testing.T, q string) []string {
	test.Helper()
	var out []string
	for row := range t.db.Rows(q) {
		if err := row.Err(); err != nil {
			test.Fatal(err)
		}
		out = append(out, row.Text(0))
	}
	return out
}

// directSync brings a replica up to date with a master as a pad does:
// from a reset, so the master answers with a diff when it has no log.
func directSync(t *testing.T, master, replica *link) {
	t.Helper()
	if replica.up != nil { // a device's own channel, which it opens by naming its tables
		if err := replica.claim(master.tables); err != nil {
			t.Fatal(err)
		}
	}
	req, err := replica.exchange(nil)
	for range 16 {
		if err != nil {
			t.Fatal(err)
		}
		var data []byte
		if data, err = master.exchange(req); err != nil {
			t.Fatal(err)
		}
		if req, err = replica.exchange(data); err != nil {
			t.Fatal(err)
		}
		if len(req) == 4 && len(data) == 4 {
			return
		}
	}
	t.Fatal("no convergence")
}

// A pad that catches up by diff after the service restarts still takes
// the topics when one was retired from the middle of the list. With rows
// numbered by position, each later topic's id moved up a row, the last
// one onto a row only the diff's deletes (applied after its updates)
// would free, and the replica refused the diff for good (2026-12-14: both
// pads frozen for over an hour).
func TestTopicsSurviveACatchUpAfterRetiringOne(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chat.db")
	open := func() *session {
		master, err := openLink(path, chatDDL, true)
		if err != nil {
			t.Fatal(err)
		}
		return &session{chat: master}
	}
	topics := func(l *session, ids ...string) {
		l.topics = nil
		for _, id := range ids {
			l.topics = append(l.topics, record{"id": id, "title": strings.ToUpper(id)})
		}
		if err := l.writeTopics(); err != nil {
			t.Fatal(err)
		}
	}
	pad := clientLink(t, chatDDL, false)
	second := clientLink(t, chatDDL, false)
	held := func() string { return strings.Join(pad.column(t, "SELECT id FROM topic ORDER BY ord"), ",") }
	l := open()
	topics(l, "a", "b", "c", "d", "e")
	directSync(t, l.chat, pad)
	if got := held(); got != "a,b,c,d,e" {
		t.Fatalf("the pad holds topics %s", got)
	}
	directSync(t, l.chat, second)
	keys := "SELECT id || ':' || pk FROM topic ORDER BY id"
	original := strings.Join(second.column(t, keys), ",")
	// The service restarts with b retired; the pad catches up.
	l.chat.close()
	l = open()
	defer func() { l.chat.close() }()
	topics(l, "a", "c", "d", "e")
	directSync(t, l.chat, pad)
	if got := held(); got != "a,c,d,e" {
		t.Fatalf("the pad holds topics %s", got)
	}
	directSync(t, l.chat, second)
	if got := strings.Join(second.column(t, keys), ","); got != strings.Replace(original, "b:2,", "", 1) {
		t.Fatalf("renumbered: %s", got)
	}
	// And again, reordered, with one back and one new.
	l.chat.close()
	l = open()
	topics(l, "e", "b", "a", "f")
	directSync(t, l.chat, pad)
	directSync(t, l.chat, second)
	if got := strings.Join(second.column(t, keys), ","); got != "a:1,b:2,e:5,f:6" {
		t.Fatalf("reused keys: %s", got)
	}
	if got := held(); got != "e,b,a,f" {
		t.Fatalf("the pad holds topics %s", got)
	}
}

// The topic the agent marked as under discussion reaches the pad with the
// list, and clearing the mark clears it there.
func TestTopicFocusReachesThePad(t *testing.T) {
	master, err := openLink(filepath.Join(t.TempDir(), "chat.db"), chatDDL, true)
	if err != nil {
		t.Fatal(err)
	}
	l := &session{chat: master, topics: []record{{"id": "a"}, {"id": "b"}}}
	defer func() { l.chat.close() }()
	pad := clientLink(t, chatDDL, false)
	focus := func() string { return strings.Join(pad.column(t, "SELECT focus FROM topic_source WHERE pk = 1"), ",") }
	l.focus = "b"
	if err := l.writeTopics(); err != nil {
		t.Fatal(err)
	}
	directSync(t, l.chat, pad)
	if got := focus(); got != "b" {
		t.Fatalf("the pad holds focus %q", got)
	}
	l.focus = ""
	if err := l.writeTopics(); err != nil {
		t.Fatal(err)
	}
	directSync(t, l.chat, pad)
	if got := focus(); got != "" {
		t.Fatalf("a cleared focus stays as %q", got)
	}
}

// An existing chat master can have holes and a very different order.
// Its first projection must take those keys before removing old rows.
func TestTopicUpgradeKeepsExistingKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chat.db")
	const old = `CREATE TABLE topics(pk INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, ord INTEGER NOT NULL, topic_json TEXT NOT NULL);`
	master, err := openLink(path, old, true)
	if err != nil {
		t.Fatal(err)
	}
	pad := clientLink(t, old, false)
	master.write(t, "INSERT INTO topics VALUES(11,'a',0,'{}'),(3,'b',1,'{}'),(8,'c',2,'{}')")
	directSync(t, master, pad)
	master.close()
	master, err = openLink(path, chatDDL, true)
	if err != nil {
		t.Fatal(err)
	}
	defer master.close()
	l := &session{chat: master, topics: []record{{"id": "c"}, {"id": "a"}, {"id": "d"}}}
	if err := l.writeTopics(); err != nil {
		t.Fatal(err)
	}
	directSync(t, master, pad)
	if got := strings.Join(pad.column(t, "SELECT id || ':' || pk FROM topic ORDER BY ord"), ","); got != "c:8,a:11,d:12" {
		t.Fatal("keys after upgrade:", got)
	}
}

// A disconnected pad still has b at row 4. The last live service retired
// it before the upgrade, so only the old key file knows about that row.
func TestTopicKeysAreTheTopics(t *testing.T) {
	home := t.TempDir()
	master := clientLink(t, chatDDL, true)
	pad := clientLink(t, chatDDL, false)
	master.write(t, "INSERT INTO topics(pk,id,ord,topic_json) VALUES(1,'a',0,'{}'),(3,'c',1,'{}'),(4,'b',2,'{}')")
	directSync(t, master, pad)
	master.write(t, "DELETE FROM topics WHERE id='b'")
	keys := filepath.Join(home, "topic-keys-"+digest("pad")+".json")
	if err := save(keys, record{"Keys": record{"a": 1, "x": 3, "b": 4}, "Next": 4}); err != nil {
		t.Fatal(err)
	}
	l := &session{user: &personal{service: &Server{registry: Registry{Root: home}}, dev: Device{ID: "pad"}}, chat: master,
		topics: []record{{"id": "a"}, {"id": "c"}, {"id": "d"}}}
	if err := l.writeTopics(); err != nil {
		t.Fatal(err)
	}
	l.topics = append(l.topics, record{"id": "b"}, record{"id": "x"})
	if err := l.writeTopics(); err != nil {
		t.Fatal(err)
	}
	directSync(t, master, pad)
	if got := strings.Join(pad.column(t, "SELECT id || ':' || pk FROM topic ORDER BY pk"), ","); got != "a:1,c:3,b:4,d:5,x:6" {
		t.Fatal("the master must keep its active keys and adopt retired ones:", got)
	}
}
