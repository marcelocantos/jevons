// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
)

// sqlpipe is shared state, not a message queue (docs/sqlpipe-model.md):
// the service writes a fact when it changes, and convergence delivers it.
// Nothing is written because a pad happened to sync. These tests hold that
// rule from three sides: a sync with nothing new writes nothing; a choice
// made on one device reaches another device's database with no sync from
// it; and an owner's message T3 did not take needs a fresh tap when the pad goes away.

// waitUntil polls cond for up to five seconds.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !cond(); {
		if time.Now().After(deadline) {
			t.Fatalf("after five seconds: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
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
	settled := chat.sink.CurrentSeq()
	for range 5 {
		sync()
	}
	if now := chat.sink.CurrentSeq(); now != settled {
		t.Fatalf("five syncs with nothing new moved the chat database from change %d to %d", settled, now)
	}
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

func TestAWaitingMessageNeedsATapWhenThePadGoesAway(t *testing.T) {
	f := newFakeT3(t)
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL+"\n"+ownerMessageDDL, true)
	dev.write(t, "INSERT INTO owner_message(id,thread_id,text,spoken,written_at) VALUES('m1','scratch','Still there?',0,CAST(unixepoch('subsec')*1000 AS INTEGER))")
	f.c.sync("device", dev)
	if n := f.landed.Load(); n != 0 {
		t.Fatalf("%d sends landed while T3 was down", n)
	}
	// T3 comes back. No pad syncs.
	f.mode.Store("up")
	waitUntil(t, "the waiting message needs a tap", func() bool {
		f.c.sync("chat", chat)
		return len(chat.column(t, "SELECT id FROM owner_words WHERE refused!=''")) == 1
	})
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	if f.landed.Load() != 0 || chat.scalar(t, "SELECT refused!='' FROM landing") != "1" {
		t.Fatal("a disconnected send was resumed")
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
