// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// The conversation is rows (docs/sqlpipe-model.md, `thread` and `message`):
// one per message, by T3's id for it. These hold that a message keeps its
// row as it changes, that the rows reach further back than T3's latest
// page, that a gap in them is read again, and that nothing is written when
// nothing changed.

func reply(position int, text, status string) record {
	return record{"position": position, "type": "assistant_message", "itemId": fmt.Sprint("item-", position), "messageId": fmt.Sprint("msg-", position),
		"status": status, "text": text, "updatedAt": time.Unix(int64(1700000000+position), 0).UTC()}
}

func (f *fakeThread) set(items ...record) {
	f.Lock()
	defer f.Unlock()
	f.items = items
}

func TestAMessageKeepsItsRowAsItChanges(t *testing.T) {
	f := newFakeT3(t)
	f.mode.Store("up")
	chat := clientLink(t, chatDDL, false)
	f.thread.set(reply(1, "First.", "completed"), reply(2, "Writing", "running"))
	rows := func() string {
		f.c.sync("chat", chat)
		return chat.scalar(t, "SELECT coalesce(group_concat(pk || '|' || item_id || '|' || position || '|' || sender || '|' || live || '|' || text, ' ; '), '') FROM (SELECT * FROM message ORDER BY position)")
	}
	revs := func() (first, second, all int64) {
		for r := range chat.db.Rows("SELECT (SELECT rev FROM message WHERE item_id = 'item-1'), (SELECT rev FROM message WHERE item_id = 'item-2'), (SELECT messages_rev FROM thread)") {
			first, second, all = r.Int64(0), r.Int64(1), r.Int64(2)
		}
		return
	}
	waitUntil(t, "the two replies as rows", func() bool {
		return rows() == "1|item-1|1|agent|0|First. ; 2|item-2|2|agent|1|Writing"
	})
	if got := chat.scalar(t, "SELECT id || '|' || title || '|' || running || '|' || editable || '|' || (idle_since > 0) FROM thread"); got != "scratch|Scratch|0|1|1" {
		t.Fatalf("thread row %q", got)
	}
	first, second, all := revs()
	if first == 0 || all < first || all < second {
		t.Fatalf("revisions %d, %d; the thread's %d", first, second, all)
	}
	// The reply is written on: the same row, at a later revision, and the
	// thread's own number says something of its messages changed.
	f.thread.set(reply(1, "First.", "completed"), reply(2, "Writing on.", "completed"), reply(3, "Third.", "completed"))
	waitUntil(t, "the reply's row updated in place and the new one added", func() bool {
		return rows() == "1|item-1|1|agent|0|First. ; 2|item-2|2|agent|0|Writing on. ; 3|item-3|3|agent|0|Third."
	})
	if f2, s2, a2 := revs(); f2 != first || s2 <= all || a2 != s2 {
		t.Fatalf("after the change: the untouched row's revision %d (was %d), the changed row's %d, the thread's %d (was %d)", f2, first, s2, a2, all)
	}
	all = func() int64 { _, _, a := revs(); return a }()
	// Nothing changed: nothing is written, however long it is watched.
	settled := chat.sink.CurrentSeq()
	reads := f.reads.Load()
	waitUntil(t, "two more reads of the thread", func() bool { return f.reads.Load() >= reads+2 })
	f.c.sync("chat", chat)
	if now := chat.sink.CurrentSeq(); now != settled {
		t.Fatalf("reads with nothing new moved the chat database from change %d to %d", settled, now)
	}
	// An item T3 no longer lists in its page has no row.
	f.thread.set(reply(1, "First.", "completed"), reply(3, "Third.", "completed"))
	waitUntil(t, "the unlisted reply's row gone", func() bool {
		return rows() == "1|item-1|1|agent|0|First. ; 3|item-3|3|agent|0|Third."
	})
	if _, _, a := revs(); a <= all {
		t.Fatalf("a removal did not move the thread's number: %d, was %d", a, all)
	}
}

func TestMessageRowsReachBehindTheLatestPage(t *testing.T) {
	f := newFakeT3(t)
	f.mode.Store("up")
	chat := clientLink(t, chatDDL, false)
	var items []record
	for i := 1; i <= 250; i++ {
		items = append(items, reply(i, fmt.Sprint("Reply ", i, "."), "completed"))
	}
	f.thread.set(items...)
	span := func() string {
		f.c.sync("chat", chat)
		return chat.scalar(t, "SELECT count(*) || ' rows, ' || coalesce(min(position), 0) || ' to ' || coalesce(max(position), 0) FROM message")
	}
	// T3's latest page is a hundred items; the rows hold the thread behind it.
	waitUntil(t, "every message as a row", func() bool { return span() == "250 rows, 1 to 250" })
	older := func() int {
		f.thread.Lock()
		defer f.thread.Unlock()
		return f.thread.olderReads
	}
	// Once held, the earlier history is not read again.
	settled, reads := older(), f.reads.Load()
	waitUntil(t, "two more reads of the thread", func() bool { return f.reads.Load() >= reads+2+int32(older()-settled) })
	if now := older(); now != settled {
		t.Fatalf("earlier history was read again with nothing new: %d reads, then %d", settled, now)
	}
	// The page moves on by one message: the old rows stay, by their own ids.
	f.thread.set(append(items, reply(251, "One more.", "completed"))...)
	waitUntil(t, "the new message beside the old", func() bool { return span() == "251 rows, 1 to 251" })
	if got := chat.scalar(t, "SELECT pk || '|' || (rev < (SELECT messages_rev FROM thread)) FROM message WHERE item_id = 'item-7'"); got != "7|1" {
		t.Fatalf("an old message moved or was rewritten: %q", got)
	}
}

func TestAGapBehindThePageIsReadAgain(t *testing.T) {
	f := newFakeT3(t)
	f.mode.Store("broken history")
	chat := clientLink(t, chatDDL, false)
	var items []record
	for i := 1; i <= 150; i++ {
		items = append(items, reply(i, fmt.Sprint("Reply ", i, "."), "completed"))
	}
	f.thread.set(items...)
	span := func() string {
		f.c.sync("chat", chat)
		return chat.scalar(t, "SELECT count(*) || ' rows, ' || coalesce(min(position), 0) || ' to ' || coalesce(max(position), 0) FROM message")
	}
	// The latest page is shown though the history behind it cannot be read.
	waitUntil(t, "the latest page as rows", func() bool { return span() == "100 rows, 51 to 150" })
	waitUntil(t, "the failure said in the log", func() bool { return strings.Contains(f.logged.String(), "reading earlier conversation") })
	f.mode.Store("up")
	waitUntil(t, "the gap filled once history can be read", func() bool { return span() == "150 rows, 1 to 150" })
	if n := strings.Count(f.logged.String(), "reading earlier conversation"); n != 1 {
		t.Fatalf("the failed read of earlier history was logged %d times, want once", n)
	}
}
