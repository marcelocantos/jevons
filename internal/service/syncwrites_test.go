// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// sqlpipe is shared state, not a message queue (docs/sqlpipe-model.md):
// the service writes a fact when it changes, and convergence delivers it.
// Nothing is written because a pad happened to sync. These tests hold that
// rule from three sides: a sync with nothing new writes nothing; a choice
// made on one device reaches another device's database with no sync from
// it; and an owner's message T3 did not take needs a fresh tap when the pad goes away.

// waitUntil polls cond for up to a minute. It costs nothing when cond comes true, and a gate on a
// machine at load 80 saw a chat sync take over five seconds (cv 7728), which is no fault.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); !cond(); {
		if time.Now().After(deadline) {
			t.Fatalf("after a minute: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestProtocolNineGetsLargeCommitsByDiff(t *testing.T) {
	const ddl = "CREATE TABLE large_fact (pk INTEGER PRIMARY KEY, value BLOB)"
	const rowBytes = 32 << 20
	master, pad := clientLink(t, ddl, true), clientLink(t, ddl, false)
	directSync(t, master, pad)
	if master.protocol != sqlpipe.PartialDiffProtocolVersion {
		t.Fatalf("pad advertised protocol %d, want 9", master.protocol)
	}
	master.write(t, "INSERT INTO large_fact VALUES (1, zeroblob(?)), (2, zeroblob(?))", rowBytes, rowBytes)
	reply, err := master.exchange(nil)
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := unpack(reply)
	if err != nil {
		t.Fatal(err)
	}
	askedToConverge := false
	for _, msg := range msgs {
		switch msg := msg.(type) {
		case sqlpipe.ChangesetMsg:
			if msg.Parts > 1 {
				t.Fatalf("protocol 9 received part %d of %d", msg.Part, msg.Parts)
			}
		case sqlpipe.ErrorMsg:
			askedToConverge = askedToConverge || msg.Code == sqlpipe.ErrResyncNeeded
		}
	}
	if !askedToConverge || master.carried {
		t.Fatalf("asked to converge = %v, marked as delivered = %v", askedToConverge, master.carried)
	}
	for range 16 {
		request, err := pad.exchange(reply)
		if err != nil {
			t.Fatal(err)
		}
		reply, err = master.exchange(request)
		if err != nil {
			t.Fatal(err)
		}
		if len(reply) == 4 && pad.sink.State() == sqlpipe.ReplicaLive {
			if got := pad.scalar(t, "SELECT sum(length(value)) FROM large_fact"); got != "67108864" {
				t.Fatalf("pad received %s bytes, want both rows", got)
			}
			return
		}
	}
	t.Fatal("pad did not recover by diff")
}

func TestASyncWithNothingNewWritesNothing(t *testing.T) {
	f := newFakeT3(t)
	f.mode.Store("up")
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL+"\n"+ownerMessageDDL+"\n"+topicSelectionDDL, true)
	sync := func() {
		f.c.sync("device", dev)
		f.c.sync("chat", chat)
	}
	dev.write(t, "INSERT INTO owner_message(id,thread_id,text,spoken,written_at) VALUES('m1','scratch','Morning.',0,CAST(unixepoch('subsec')*1000 AS INTEGER))")
	dev.write(t, "INSERT INTO topic_selection(topic_id,selected_at) VALUES('lunch',100)")
	for range 3 {
		sync()
	}
	if got := chat.scalar(t, "SELECT owner_message || ':' || (t3_message_id != '') FROM landing"); got != "m1:1" {
		t.Fatalf("landing %q, want m1 landed", got)
	}
	if got := chat.scalar(t, "SELECT topic_id FROM topic_choice"); got != "lunch" {
		t.Fatalf("topic_choice %q, want lunch", got)
	}
	// The service reads its thread back once a second (watchThread) and writes
	// what it finds into the chat database: the message just sent, once. That
	// is not a sync's write, and on a loaded machine it comes in the middle of
	// the syncs below (cv 8303, 8386: change 1 to 2), so wait for it, and count
	// only what is written after.
	for deadline := time.Now().Add(patience); chat.scalar(t, "SELECT count(*) FROM message") != "1"; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the thread's reader never wrote back the message that was sent")
		}
		sync()
	}
	sync()
	settled, before := chat.sink.CurrentSeq(), tableDump(t, chat)
	for range 5 {
		sync()
	}
	if now := chat.sink.CurrentSeq(); now != settled {
		for table, rows := range tableDump(t, chat) {
			if rows != before[table] {
				t.Logf("%s was\n%s\nand is now\n%s", table, before[table], rows)
			}
		}
		t.Fatalf("five syncs with nothing new moved the chat database from change %d to %d", settled, now)
	}
}

// tableDump is every table's rows, as text, by table: what a change to the
// database changed, when only its number is known.
func tableDump(t *testing.T, l *link) map[string]string {
	t.Helper()
	dump := map[string]string{}
	for _, table := range l.column(t, "SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE '\\_%' ESCAPE '\\' ORDER BY name") {
		var quoted []string
		for _, col := range l.column(t, "SELECT name FROM pragma_table_info('"+table+"')") {
			quoted = append(quoted, `quote("`+col+`")`)
		}
		if len(quoted) == 0 {
			continue
		}
		rows := l.column(t, "SELECT "+strings.Join(quoted, "||'|'||")+` FROM "`+table+`"`)
		slices.Sort(rows)
		dump[table] = strings.Join(rows, "\n")
	}
	return dump
}

// openServer is a service on a fresh home whose T3 is unreachable.
func openServer(t *testing.T) *Server {
	t.Helper()
	return openServerIn(t, t.TempDir())
}

func openServerIn(t *testing.T, home string) *Server {
	t.Helper()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Thread: "scratch", Connection: conversation.Credential{Origin: "http://127.0.0.1:9", EnvironmentID: "lab", AccessToken: "synthetic", ExpiresAt: time.Now().Add(time.Hour)}}
	if err := save(filepath.Join(home, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	// The stand-in sessions these tests open have conversation files and no
	// pairing. A folder with device files and no registry is a lost registry
	// (errRegistryUnread), so the harness's registry is there, and empty.
	if err := save(filepath.Join(home, "devices.json"), devices{Paired: map[string]Device{}}); err != nil {
		t.Fatal(err)
	}
	s, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func (s *Server) openFor(t *testing.T, id string) *session {
	t.Helper()
	l, err := s.sessionFor(Device{ID: id, Chat: true}, false)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestAChoiceOnOneDeviceReachesTheOtherWithoutItSyncing(t *testing.T) {
	s := openServer(t)
	fold, pippa := s.openFor(t, "fold"), s.openFor(t, "pippa")
	held := func(l *session) string {
		l.mu.Lock()
		defer l.mu.Unlock()
		var ids []string
		for r := range l.chat.db.Rows("SELECT topic_id || ':' || device_id FROM topic_choice ORDER BY selected_at DESC") {
			ids = append(ids, r.Text(0))
		}
		return strings.Join(ids, ",")
	}
	// The owner chooses lunch on the Fold; its device facts arrive.
	fold.mu.Lock()
	if err := fold.device.db.Exec(topicSelectionDDL); err != nil {
		t.Fatal(err)
	}
	if err := fold.device.db.Exec("INSERT INTO topic_selection(topic_id,selected_at) VALUES('lunch',100)"); err != nil {
		t.Fatal(err)
	}
	err := fold.consume()
	fold.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "Pippa's database holds the Fold's choice", func() bool { return held(pippa) == "lunch:fold" })
	// A device whose database comes under the service later holds it as
	// it opens.
	if got := held(s.openFor(t, "late")); got != "lunch:fold" {
		t.Fatalf("a session opened later holds %q", got)
	}
}

func TestAReactionOnOneDeviceReachesTheOtherWithoutItSyncing(t *testing.T) {
	s := openServer(t)
	fold, pippa := s.openFor(t, "fold"), s.openFor(t, "pippa")
	held := func(l *session) string {
		l.mu.Lock()
		defer l.mu.Unlock()
		var ids []string
		for r := range l.chat.db.Rows("SELECT message_id || ':' || emoji || ':' || device_id FROM message_reaction ORDER BY message_id") {
			ids = append(ids, r.Text(0))
		}
		return strings.Join(ids, ",")
	}
	fold.mu.Lock()
	if err := fold.device.db.Exec(reactionDDL); err != nil {
		t.Fatal(err)
	}
	if err := fold.device.db.Exec(emojiUseDDL); err != nil {
		t.Fatal(err)
	}
	if err := fold.device.db.Exec("INSERT INTO reaction(message_id,emoji,at) VALUES('i1','👍',100)"); err != nil {
		t.Fatal(err)
	}
	if err := fold.device.db.Exec("INSERT INTO emoji_use(emoji,used_at) VALUES('👍',100)"); err != nil {
		t.Fatal(err)
	}
	err := fold.consume()
	seq := fold.chat.source.CurrentSeq()
	fold.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "Pippa's database holds the Fold's reaction", func() bool { return held(pippa) == "i1:👍:fold" })
	if got := held(s.openFor(t, "late")); got != "i1:👍:fold" {
		t.Fatalf("a session opened later holds %q", got)
	}
	// The same rows again write nothing.
	fold.mu.Lock()
	err = fold.consume()
	now := fold.chat.source.CurrentSeq()
	fold.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if now != seq {
		t.Fatalf("a second consume moved the fold's chat database from change %d to %d", seq, now)
	}
	// A later empty emoji takes it off on the other device, still with no sync from it.
	fold.mu.Lock()
	if err = fold.device.db.Exec("UPDATE reaction SET emoji = '', at = 200 WHERE message_id = 'i1'"); err != nil {
		t.Fatal(err)
	}
	err = fold.consume()
	fold.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "Pippa's database shows the reaction taken off", func() bool { return held(pippa) == "i1::fold" })
}

func TestAWaitingMessageIsNotGivenUpWhenThePadGoesAway(t *testing.T) {
	f := newFakeT3(t)
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL+"\n"+ownerMessageDDL, true)
	dev.write(t, "INSERT INTO owner_message(id,thread_id,text,spoken,written_at) VALUES('m1','scratch','Still there?',0,CAST(unixepoch('subsec')*1000 AS INTEGER))")
	f.c.sync("device", dev)
	if n := f.landed.Load(); n != 0 {
		t.Fatalf("%d sends landed while T3 was down", n)
	}
	// What the absence timer does, once the pad has gone.
	if err := f.server.words.hold("", f.server.config.Connection.PairedAt); err != nil {
		t.Fatal(err)
	}
	f.c.sync("chat", chat)
	if got := chat.column(t, "SELECT id FROM owner_words WHERE refused!=''"); len(got) != 0 {
		t.Fatalf("given up when the pad went: %q", got)
	}
	// T3 comes back. No pad syncs.
	f.mode.Store("up")
	f.server.deliverPending(t.Context(), time.Now().Add(liveFirst))
	f.c.sync("chat", chat)
	if f.landed.Load() != 1 || chat.scalar(t, "SELECT t3_message_id!='' FROM landing") != "1" {
		t.Fatalf("landed %d times", f.landed.Load())
	}
}

func TestOneChatWriterPerPad(t *testing.T) {
	t.Parallel()
	s := openServer(t)
	first := s.openFor(t, "fold")
	second := s.openFor(t, "fold")
	if first != second {
		first.Close()
		t.Error("opened two writers for one pad")
	}
	if second.chat.scalar(t, "PRAGMA busy_timeout") == "0" {
		t.Error("chat commits fail immediately on a concurrent reader")
	}
}
