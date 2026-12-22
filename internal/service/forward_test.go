// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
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
// the service writes. While T3 does not answer, the landing says so and
// carries no refusal, and a later message waits behind it. When T3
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
	if got := landing(); got != "m1:0:1:0,m2:0:1:0" {
		t.Fatalf("unconfirmed messages: %s", got)
	}
	f.mode.Store("up")
	sync()
	if f.landed.Load() != 0 {
		t.Fatal("unconfirmed words sent without a tap")
	}
	dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at) VALUES('a','scratch','First',?),('b','scratch','Second',?)", time.Now().UnixMilli(), time.Now().UnixMilli())
	sync()
	sync()
	if f.landed.Load() != 2 || !strings.Contains(<-f.messages, "First") || !strings.Contains(<-f.messages, "Second") {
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
	after := sync(again, clientLink(t, chatDDL, false))
	if len(after) != 4 || !slices.Equal(after[:3], before) {
		t.Fatalf("after pairing again: %q, want %q and m4", after, before)
	}
	if n := f.landed.Load() - sent; n != 0 || !strings.Contains(after[3], ":m4:") || !strings.Contains(after[3], "confirm") {
		t.Fatalf("%d sends reached T3 after pairing again, want none", n)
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

func TestForwardWaitHasAnEnd(t *testing.T) {
	f := newFakeT3(t)
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL+"\n"+ownerMessageDDL, true)
	f.c.sync("chat", chat)

	dev.write(t, writeWords, "busy", "busy", time.Now().UnixMilli())
	f.c.sync("device", dev)
	f.mode.Store("up")
	dev.write(t, writeWords, "next", "next", time.Now().UnixMilli())
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	if chat.scalar(t, "SELECT refused FROM landing WHERE owner_message='busy'") == "" || f.landed.Load() != 1 {
		t.Fatal("another pairing blocked forwarding indefinitely")
	}
}

func TestExpiredSendIsNotRestartedWhenT3Returns(t *testing.T) {
	f := newFakeT3(t)
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL+"\n"+ownerMessageDDL, true)
	f.c.sync("chat", chat)
	dev.write(t, writeWords, "old", "old", time.Now().UnixMilli())
	f.c.sync("device", dev)
	f.mode.Store("up")
	dev.write(t, writeWords, "fresh", "fresh", time.Now().UnixMilli())
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	if chat.scalar(t, "SELECT refused FROM landing WHERE owner_message='old'") != unconfirmedMessage ||
		!strings.HasSuffix(chat.scalar(t, "SELECT t3_message_id FROM landing WHERE owner_message='fresh'"), "-fresh") || f.landed.Load() != 1 {
		t.Fatal("the expired send was started again or blocked the later one")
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
