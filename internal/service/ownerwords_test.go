// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const writeWords = "INSERT INTO owner_message(id,thread_id,text,written_at) VALUES(?,'scratch',?,?)"

func (p topicPad) both() {
	p.sync("device", p.dev)
	p.sync("chat", p.chat)
}

// An app installed again can keep its pairing and lose its data. Its rows
// count from one again, and what became of the first message it ever wrote is
// not what becomes of this one.
func TestAReinstalledPadIsHeard(t *testing.T) {
	f := newFakeT3(t)
	pad := pairPad(t, &f, "Fold")
	now := time.Now().UnixMilli()
	pad.dev.write(t, writeWords, "one", "The first.", now)
	pad.dev.write(t, "INSERT INTO pad_log(pk,at,source,line) VALUES(500,1,'event','{}')")
	pad.both()
	pad.check("SELECT owner_message FROM landing WHERE t3_message_id != ''", "one")

	pad.dev, pad.chat = clientLink(t, topicDeviceDDL(t), true), clientLink(t, chatDDL, false)
	pad.dev.write(t, writeWords, "two", "The second.", now+1)
	pad.dev.write(t, "INSERT INTO pad_log(at,source,line) VALUES(1,'event','{}')")
	pad.both()
	pad.check("SELECT group_concat(pk || owner_message) FROM landing WHERE t3_message_id != ''", "1two")
	if n := f.landed.Load(); n != 2 {
		t.Fatalf("T3 has %d messages, want 2", n)
	}
}

// Words T3 refused are nowhere but on the pad and with the service. A wiped
// pad is shown them, and sending them again puts the first away everywhere.
func TestRefusedWordsOutliveThePad(t *testing.T) {
	f := newFakeT3(t)
	pad, other := pairPad(t, &f, "Fold"), pairPad(t, &f, "iPad")
	f.mode.Store("refuse")
	pad.dev.write(t, writeWords, "no", "Refused words.", time.Now().UnixMilli())
	pad.both()
	pad.check("SELECT refused != '' FROM landing", "1")
	const problem = "SELECT COUNT(*) FROM topic WHERE action='message:no' AND purpose='warning' AND ephemeral=1"
	pad.check(problem, "1")

	serveAgain(t, &f, &other)
	f.mode.Store("up")
	again := pairPad(t, &f, "Fold")
	const shown = "SELECT text || ':' || (refused != '') || ':' || replaced FROM owner_words WHERE id = 'no'"
	again.check(shown, "Refused words.:1:0")
	again.check(problem, "1")
	f.mode.Store("down")
	again.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,resends) VALUES('yes','scratch','Refused words.',?,'no')", time.Now().UnixMilli())
	again.both()
	again.check(shown, "Refused words.:1:1")
	const retry = "SELECT COUNT(*) FROM topic WHERE action='message:yes' AND purpose='work'"
	again.check(retry, "1")
	again.check("SELECT COUNT(*) FROM topic WHERE action LIKE 'message:%'", "1")
	f.mode.Store("up")
	again.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,resends) VALUES('fresh','scratch','Refused words.',?,'yes')", time.Now().UnixMilli())
	waitUntil(t, "the replacement landed and its topic cleared", func() bool {
		again.both() // Only a current device exchange can present the replacement.
		return f.landed.Load() == 1 && again.chat.scalar(t, retry) == "0"
	})
	again.check(problem, "0")
	waitUntil(t, "the other pad knows it was sent again", func() bool {
		other.sync("chat", other.chat)
		return other.chat.scalar(t, shown) == "Refused words.:1:1"
	})
	if n := f.landed.Load(); n != 1 {
		t.Fatalf("T3 has %d messages, want 1", n)
	}
}

// A picture the pad was told is kept, on a message T3 had not taken, goes
// with it once the pad and the process that took them are gone.
func TestAPictureOutlivesThePad(t *testing.T) {
	f := newFakeT3(t)
	pad := pairPad(t, &f, "Fold")
	pad.dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('pad','request/img',?,CAST(unixepoch('subsec')*1000 AS INTEGER))",
		`{"method":"POST","path":"/v1/thread/attachment","body":{"data":"`+tinyPNG+`","thread":"scratch"}}`)
	pad.both()
	var stored struct{ Handle string }
	if json.Unmarshal([]byte(pad.chat.scalar(t, "SELECT result FROM ack WHERE id='img'")), &stored) != nil || stored.Handle == "" {
		t.Fatal("the picture was not kept")
	}
	f.mode.Store("cannot prepare image")
	pad.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,pictures) VALUES('p','scratch','Look at this.',?,?)", time.Now().UnixMilli(), stored.Handle)
	pad.sync("device", pad.dev)
	serveAgain(t, &f)
	if n := f.images.Load(); n != 0 {
		t.Fatalf("sent %d times while T3 was away", n)
	}
	f.mode.Store("up")
	again := pairPad(t, &f, "Fold")
	again.check("SELECT refused != '' FROM owner_words WHERE id='p'", "1")
	if f.images.Load() != 0 {
		t.Fatal("restart delivered a picture without a tap")
	}
}

// A new wording is a row of the pad's own (owner_message, revises); one the
// pad took back (withdrawn) is never sent, even after the service restarts.
func TestANewWordingOutlivesThePad(t *testing.T) {
	f := newFakeT3(t)
	pad := pairPad(t, &f, "Fold")
	pad.dev.write(t, writeWords, "one", "Meet at the river at noon.", time.Now().UnixMilli())
	pad.both()
	pad.check("SELECT t3_message_id != '' FROM landing", "1")
	of := pad.chat.scalar(t, "SELECT t3_message_id FROM landing")
	<-f.messages
	waitUntil(t, "the message is in the conversation", func() bool {
		pad.sync("chat", pad.chat)
		return len(pad.chat.column(t, "SELECT pk FROM message")) == 1
	})
	ask := func(key, text string) {
		pad.dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,revises,was) VALUES(?,'scratch',?,?,?,'Meet at the river at noon.')", key, text, time.Now().UnixMilli(), of)
		pad.sync("device", pad.dev)
	}
	f.mode.Store("down")
	// One the pad took back is not sent: its owner was told it did not go.
	ask("e1", "Meet at the lake at noon.")
	pad.dev.write(t, "UPDATE owner_message SET withdrawn=1 WHERE id='e1'")
	pad.sync("device", pad.dev)
	ask("e2", "Meet at the bridge at noon.")
	pad.dev.write(t, "UPDATE owner_message SET withdrawn=1 WHERE id='e2'")
	f.mode.Store("up")
	serveAgain(t, &f, &pad)
	pad.both()
	pad.check("SELECT text FROM owner_words WHERE refused!='' AND id='e2'", "Meet at the bridge at noon.")
	if len(f.messages) != 0 {
		t.Fatal("restart sent a withdrawn edit")
	}
}

// A pad of any earlier bundle has fewer tables and columns.
func TestAnOlderPadsWordsAreKept(t *testing.T) {
	f := newFakeT3(t)
	pad := pairPad(t, &f, "Fold")
	pad.dev = clientLink(t, deviceDDL+"\n"+ownerMessageDDL, true)
	f.mode.Store("down")
	pad.dev.write(t, writeWords, "old", "From an old app.", time.Now().UnixMilli())
	pad.sync("device", pad.dev)
	serveAgain(t, &f)
	f.mode.Store("up")
	f.server.deliverPending(t.Context(), time.Now().Add(liveFirst))
	again := pairPad(t, &f, "Fold")
	again.check("SELECT (t3_message_id != '') || ':' || refused FROM owner_words WHERE id='old'", "1:")
	if n := f.landed.Load(); n != 1 {
		t.Fatalf("T3 has %d copies, want 1", n)
	}
}

// One pad's settings are not another kind's, a later choice wins, and a pad
// that has none of its own is given its kind's.
func TestSettingsAreRememberedForEachKindOfPad(t *testing.T) {
	f := newFakeT3(t)
	fold, ipad := pairPad(t, &f, "Fold"), pairPad(t, &f, "iPad")
	choose := func(p topicPad, value string, at int) {
		p.dev.write(t, "INSERT INTO setting (name, value, at) VALUES ('left_handed', ?1, ?2) ON CONFLICT(name) DO UPDATE SET value = ?1, at = ?2", value, at)
		p.both()
	}
	choose(fold, "true", 10)
	choose(ipad, "false", 20)
	second := pairPad(t, &f, "Fold")
	choose(second, "false", 5) // before the first one's
	const held = "SELECT json_extract(value, '$.value') || ':' || at FROM remembered WHERE source = 'setting'"
	pairPad(t, &f, "Fold").check(held, "true:10")
	pairPad(t, &f, "iPad").check(held, "false:20")
	// Nothing new is nothing written.
	version := f.server.remembered.version
	fold.both()
	if f.server.remembered.version != version {
		t.Fatal("a sync with nothing new wrote")
	}
}

// A replay must find the same outcome after the bubble leaves the window.
func TestOldSubmissionIdentitiesSurvive(t *testing.T) {
	db, err := openOwnerDB(filepath.Join(t.TempDir(), "owner.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	w, err := openOwnerWords(db)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	old := now.Add(-40 * 24 * time.Hour).UnixMilli()
	if err := w.keep(Device{ID: "d"}, []ownerWord{{id: "landed", writtenAt: old}, {id: "waiting", writtenAt: old}, {id: "refused", writtenAt: old}, {id: "lately", writtenAt: now.UnixMilli()}}); err != nil {
		t.Fatal(err)
	}
	w.settle("landed", landing{T3: "t", At: old})
	w.settle("refused", landing{Refused: "no"})
	w.settle("lately", landing{Refused: "no"})
	if _, err := openOwnerWords(db); err != nil {
		t.Fatal(err)
	}
	var left []string
	for r := range db.Rows("SELECT id FROM owner_words WHERE replaced=0 ORDER BY pk") {
		if err := r.Err(); err != nil {
			t.Fatal(err)
		}
		left = append(left, r.Text(0))
	}
	if strings.Join(left, " ") != "landed waiting refused lately" {
		t.Fatalf("left with %v", left)
	}
}

func TestRestartDoesNotAnswerAChangedQuestion(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	h := a.chat.scalar(t, "SELECT ask_hash FROM topic")
	f.mode.Store("down")
	a.tap("old-answer", h, "Park", "By the river.")
	writeTopics(t, f.server, []record{lunchQuestion("Where tomorrow?")})
	f.server.Close()
	f.mode.Store("up")
	serveAgain(t, &f, &b)
	b.both()
	if f.landed.Load() != 0 {
		t.Fatal("restart answered the old question")
	}
	b.check("SELECT text FROM owner_words WHERE id='old-answer' AND refused!=''", "By the river.")
}
