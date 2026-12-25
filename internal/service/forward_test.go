// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The pad's declaration of the owner's messages (exchange.luau,
// OWNER_MESSAGE); the service's replica adopts it.
const ownerMessageDDL = `CREATE TABLE owner_message (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  thread_id TEXT NOT NULL,
  text TEXT NOT NULL,
  spoken INTEGER NOT NULL DEFAULT 0,
  written_at INTEGER NOT NULL
);`

// The owner's message is a fact the pad writes; where it landed is a fact
// the service writes. While T3 does not answer, each landing says so and
// carries no refusal. When T3
// answers, both land, once each, in the order written. A refusal is
// written with T3's reason. Nothing is acknowledged, retried or timed out
// between pad and service: the pad reads landing from its replica.
func TestOwnerMessagesLandInOrderOnceEach(t *testing.T) {
	f := newFakeT3(t)
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL+"\n"+ownerMessageDDL, true)
	landing := func() string {
		return strings.Join(chat.column(t, "SELECT owner_message || ':' || (t3_message_id != '') || ':' || (refused != '') || ':' || (trying_since != 0) FROM landing ORDER BY pk"), ",")
	}
	sync := func() {
		f.c.sync("device", dev)
		f.c.sync("chat", chat)
	}

	dev.write(t, "INSERT INTO owner_message(id,thread_id,text,spoken,written_at) VALUES('m1','scratch','Is Spyder work still pending?',0,CAST(unixepoch('subsec')*1000 AS INTEGER))")
	dev.write(t, "INSERT INTO owner_message(id,thread_id,text,spoken,written_at) VALUES('m2','scratch','And the tunnel port?',1,CAST(unixepoch('subsec')*1000 AS INTEGER))")
	sync()
	sync()
	if got := landing(); got != "m1:0:0:1,m2:0:0:1" {
		t.Fatalf("waiting messages: %s", got)
	}
	f.mode.Store("up")
	waitUntil(t, "both waiting messages land without a tap", func() bool {
		sync()
		return f.landed.Load() == 2
	})
	if !strings.Contains(<-f.messages, "Spyder") || !strings.Contains(<-f.messages, "tunnel port") {
		t.Fatal("out of order or repeated")
	}
	dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at) VALUES('a','scratch','First',?),('b','scratch','Second',?)", time.Now().UnixMilli(), time.Now().UnixMilli())
	sync()
	sync()
	if f.landed.Load() != 4 || !strings.Contains(<-f.messages, "First") || !strings.Contains(<-f.messages, "Second") {
		t.Fatal("out of order or repeated")
	}
	f.mode.Store("refuse")
	dev.write(t, "INSERT INTO owner_message(id,thread_id,text,spoken,written_at) VALUES('m3','scratch','Is this allowed?',0,CAST(unixepoch('subsec')*1000 AS INTEGER))")
	sync()
	sync()
	if got := chat.scalar(t, "SELECT refused FROM landing WHERE owner_message='m3'"); !strings.Contains(got, "Check access to this conversation") {
		t.Fatalf("m3's refusal %q does not carry T3's reason", got)
	}
}

// A pairing gives the device a new id and an empty chat master, and the
// device keeps its own database: every message it ever wrote arrives again.
// None of them is sent again. Each landing is as it was, a refusal included,
// and a message the first pairing had not landed goes once.
func TestPairingAgainSendsNothingAgain(t *testing.T) {
	f := newFakeT3(t)
	dev := clientLink(t, deviceDDL+"\n"+ownerMessageDDL, true)
	const landings = "SELECT pk || ':' || owner_message || ':' || t3_message_id || ':' || landed_at || ':' || refused FROM landing ORDER BY pk"
	write := func(id string) {
		dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at) VALUES(?,'scratch',?,CAST(unixepoch('subsec')*1000 AS INTEGER))", id, "words of "+id)
	}
	sync := func(c client, chat *link) []string {
		c.sync("device", dev)
		c.sync("chat", chat)
		return chat.column(t, landings)
	}

	first := clientLink(t, chatDDL, false)
	f.mode.Store("up")
	write("m1")
	write("m2")
	sync(f.c, first)
	f.mode.Store("refuse")
	write("m3")
	sync(f.c, first)
	before := sync(f.c, first)
	if len(before) != 3 || !strings.Contains(before[2], "Check access to this conversation") {
		t.Fatalf("before: %q", before)
	}
	f.mode.Store("down")
	write("m4")
	sync(f.c, first)

	f.mode.Store("up")
	sent := f.landed.Load()
	// The device now holds another token. (Its replica of the old pairing's
	// chat is dropped with the pairing.)
	again := f.pair()
	dev = reopened(t, dev)
	chat := clientLink(t, chatDDL, false)
	var after []string
	waitUntil(t, "the message the first pairing had not landed goes", func() bool {
		after = sync(again, chat)
		return len(after) == 4 && strings.Contains(after[3], "thread-send")
	})
	if !slices.Equal(after[:3], before) || !strings.Contains(after[3], ":m4:") {
		t.Fatalf("after pairing again: %q, want %q and m4", after, before)
	}
	sync(again, chat)
	if n := f.landed.Load() - sent; n != 1 {
		t.Fatalf("%d sends reached T3 after pairing again, want m4 once", n)
	}
}

// reopened is a device's database as a new connection syncs it: the same
// rows, from the start.
func reopened(t *testing.T, old *link) *link {
	t.Helper()
	dev := clientLink(t, deviceDDL+"\n"+ownerMessageDDL, true)
	for r := range old.db.Rows("SELECT pk, id, thread_id, text, spoken, written_at FROM owner_message ORDER BY pk") {
		if err := r.Err(); err != nil {
			t.Fatal(err)
		}
		dev.write(t, "INSERT INTO owner_message VALUES(?,?,?,?,?,?)", r.Int64(0), r.Text(1), r.Text(2), r.Text(3), r.Int64(4), r.Int64(5))
	}
	return dev
}

// What T3 did not answer goes as soon as it does, ahead of what was written
// after it, once each.
func TestAnUnansweredSendGoesWhenT3Returns(t *testing.T) {
	f := newFakeT3(t)
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL+"\n"+ownerMessageDDL, true)
	f.c.sync("chat", chat)
	dev.write(t, writeWords, "old", "old", time.Now().UnixMilli())
	f.c.sync("device", dev)
	f.mode.Store("up")
	dev.write(t, writeWords, "fresh", "fresh", time.Now().UnixMilli())
	waitUntil(t, "both land", func() bool {
		f.c.sync("device", dev)
		f.c.sync("chat", chat)
		return f.landed.Load() == 2
	})
	if !strings.Contains(<-f.messages, "old") || !strings.Contains(<-f.messages, "fresh") {
		t.Fatal("out of order or repeated")
	}
}

// The owner's stuck message (2026-12-24): T3 did not answer the one send,
// the app went, and the service restarted. No pad asks for anything: the
// service sends it by name once T3 answers, and a try whose answer was lost
// never makes a second copy.
func TestAWaitingMessageGoesWithNoPadAndNoTap(t *testing.T) {
	for _, mode := range []string{"down", "lost"} {
		t.Run(mode, func(t *testing.T) {
			f := newFakeT3(t)
			f.mode.Store(mode)
			pad := pairPad(t, &f, "Fold")
			pad.dev.write(t, writeWords, "m1", "Have you freed up space?", time.Now().UnixMilli())
			pad.sync("device", pad.dev)
			serveAgain(t, &f)
			if got := f.server.words.db; got == nil {
				t.Fatal("no store")
			}
			f.mode.Store("down")
			f.server.deliverPending(t.Context(), time.Now().Add(liveFirst))
			f.mode.Store("up")
			f.server.deliverPending(t.Context(), time.Now().Add(liveFirst))
			f.server.deliverPending(t.Context(), time.Now().Add(liveFirst))
			if n := f.landed.Load(); n != 1 {
				t.Fatalf("T3 has %d copies", n)
			}
			again := pairPad(t, &f, "Fold")
			again.check("SELECT (t3_message_id != '') || ':' || refused FROM owner_words WHERE id='m1'", "1:")
		})
	}
}

// Past the age a message goes out by itself, only the owner's Check status
// sends it, once; and the check says why while T3 does not answer.
func TestCheckStatusAlwaysAnswers(t *testing.T) {
	f := newFakeT3(t)
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL+"\n"+ownerMessageDDL+"\nCREATE TABLE message_check (pk INTEGER PRIMARY KEY, owner_message TEXT NOT NULL UNIQUE, asked_at INTEGER NOT NULL);", true)
	dev.write(t, writeWords, "m1", "An old question.", time.Now().UnixMilli())
	f.c.sync("device", dev)
	if err := f.server.words.db.Exec("UPDATE owner_words SET accepted_at=accepted_at-?, refused=?, trying_since=0", (deliverWithin + time.Hour).Milliseconds(), unconfirmedMessage); err != nil {
		t.Fatal(err)
	}
	f.mode.Store("up")
	f.server.deliverPending(t.Context(), time.Now().Add(liveFirst))
	if f.landed.Load() != 0 {
		t.Fatal("an old message went out unasked")
	}
	f.mode.Store("down")
	ask := func(at int) (reason string) {
		dev.write(t, "INSERT INTO message_check (owner_message, asked_at) VALUES ('m1', ?1) ON CONFLICT(owner_message) DO UPDATE SET asked_at=?1", at)
		waitUntil(t, "the check is answered", func() bool {
			f.c.sync("device", dev)
			f.c.sync("chat", chat)
			rows := chat.column(t, "SELECT reason FROM message_checked WHERE asked_at="+fmt.Sprint(at))
			if len(rows) == 1 {
				reason = rows[0]
			}
			return len(rows) == 1
		})
		return reason
	}
	if got := ask(1); got != stillTrying {
		t.Fatalf("checked with T3 down: %q", got)
	}
	f.mode.Store("up")
	if got := ask(2); got != "" {
		t.Fatalf("checked with T3 up: %q", got)
	}
	ask(3)
	if n := f.landed.Load(); n != 1 {
		t.Fatalf("T3 has %d copies", n)
	}
}

// A table looked for in a database that cannot be read is not one an older pad lacks: forwarding
// passes over both, so the one that is a fault is said.
func TestATableThatCannotBeLookedForIsSaid(t *testing.T) {
	said := captureLog(t)
	path := filepath.Join(t.TempDir(), "device.db")
	p, err := openLink(path, deviceDDL, true)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	l := &session{}
	if !l.hasTable(p, "pad_log") || l.hasTable(p, "owner_message") || said.String() != "" {
		t.Fatalf("a readable database: %q", said)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte("not a database "), 4096), 0o600); err != nil {
		t.Fatal(err)
	}
	if l.hasTable(p, "pad_log") || !strings.Contains(said.String(), "could not look for the table pad_log") {
		t.Fatalf("an unreadable database: %q", said)
	}
}

// One message T3 keeps failing on holds back none of the ones after it
// (2026-12-24, the residue of the six-hour retry): they land at once, in
// order, on the same pad or another; the failing one keeps being tried, its
// bubble says why, and it lands once when T3 takes it.
func TestAMessageT3KeepsFailingOnHoldsNothingBack(t *testing.T) {
	f := newFakeT3(t)
	f.mode.Store("up")
	f.poison.Store("POISON")
	pad := pairPad(t, &f, "Fold")
	pad.dev.write(t, writeWords, "bad", "POISON", time.Now().UnixMilli())
	pad.sync("device", pad.dev)
	pad.dev.write(t, writeWords, "g1", "First good one.", time.Now().UnixMilli())
	pad.dev.write(t, writeWords, "g2", "Second good one.", time.Now().UnixMilli())
	pad.sync("device", pad.dev)
	if n := f.landed.Load(); n != 2 {
		t.Fatalf("T3 took %d of the two good messages behind the failing one", n)
	}
	if !strings.Contains(<-f.messages, "First good") || !strings.Contains(<-f.messages, "Second good") {
		t.Fatal("out of order")
	}
	// Another pad is not held either.
	ipad := pairPad(t, &f, "Pippa")
	ipad.dev.write(t, writeWords, "g3", "From the other pad.", time.Now().UnixMilli())
	ipad.sync("device", ipad.dev)
	if n := f.landed.Load(); n != 3 {
		t.Fatalf("T3 took %d, the other pad's message was held", n)
	}
	const said = "SELECT problem FROM owner_words WHERE id='bad'"
	pad.sync("device", pad.dev)
	pad.check(said, "Not sent yet: T3 failed on it (HTTP 500). Later messages went ahead. The Mac keeps trying.")
	pad.check("SELECT problem FROM landing WHERE owner_message='bad'", "Not sent yet: T3 failed on it (HTTP 500). Later messages went ahead. The Mac keeps trying.")
	// It is still being tried, and goes once T3 takes it.
	tried := f.attempts.Load()
	f.server.deliverPending(t.Context(), time.Now().Add(liveFirst))
	if f.attempts.Load() == tried {
		t.Fatal("the failing message is no longer tried")
	}
	f.poison.Store("")
	f.server.deliverPending(t.Context(), time.Now().Add(liveFirst))
	f.server.deliverPending(t.Context(), time.Now().Add(liveFirst))
	if n := f.landed.Load(); n != 4 {
		t.Fatalf("T3 has %d messages, want 4 once each", n)
	}
	pad.sync("device", pad.dev)
	pad.check(said, "")
}
