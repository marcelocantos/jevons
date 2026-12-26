// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// The conversation as rows (docs/sqlpipe-model.md, `thread` and `message`):
// one row per message of the thread, by T3's own id for it, saying what is
// true of it now. A pad's transcript is a query over these rows and its own,
// run again when either changes: it holds no cursor and no page.

// messageKeep is how many of a thread's newest items the service holds.
// T3's own latest page is at most a hundred items, far fewer of them
// messages; a pad shows the newest 64 messages. The rest is so that a
// message of the owner's that is queued behind a long turn is told from one
// the thread has long had: a landed message with no row here is not in the
// thread yet.
const messageKeep = 400

// threadView is what the service holds of its thread: the newest items,
// oldest first, T3's latest page last. Floor is the lowest position of that
// page; the items below it were read earlier. Items never straddle a
// gap. Whole is false while a read back to the start or the retention
// limit still needs to be retried.
type threadView struct {
	Thread struct {
		ThreadID, Title, ActiveRunID string
		UpdatedAt                    time.Time
		PendingRequestCount          int
	}
	Items []conversation.Item
	Floor int
	Whole bool
}

// extend keeps a prefix only when the new page overlaps it. After a
// burst we rebuild from the new page, so a failed read cannot leave an
// older owner message on the other side of a hole.
func (v *threadView) extend(page conversation.Page) *threadView {
	next := &threadView{Thread: page.Thread, Whole: page.EarlierPosition == nil} // guard:history-cursor
	if len(page.Items) == 0 {
		return next
	}
	next.Floor = page.Items[0].Position
	if !next.Whole && v != nil && v.Thread.ThreadID == page.Thread.ThreadID &&
		len(v.Items) > 0 && v.Items[len(v.Items)-1].Position >= next.Floor { // guard:history-overlap
		for _, i := range v.Items {
			if i.Position < next.Floor {
				next.Items = append(next.Items, i)
			}
		}
		next.Whole = v.Whole // guard:history-retry
	}
	next.Items = append(next.Items, page.Items...)
	next.trim()
	return next
}

func (v *threadView) trim() {
	if n := len(v.Items) - messageKeep; n > 0 {
		v.Items = append([]conversation.Item(nil), v.Items[n:]...)
	}
}

// fill resumes at the oldest retained item, even if the latest page
// moved since a failed read. T3's beforePosition is exclusive.
func (s *Server) fill(ctx context.Context, client *conversation.Client, v *threadView, quiet bool) {
	for !v.Whole && len(v.Items) > 0 {
		if len(v.Items) >= messageKeep { // guard:history-retained
			v.Whole = true
			return
		}
		before := v.Items[0].Position
		page, err := client.ReadEarlier(ctx, v.Thread.ThreadID, &before)
		if err != nil {
			if !quiet {
				log.Printf("reading earlier conversation: %v", err)
			}
			return
		}
		if len(page.Items) == 0 || // guard:history-empty
			page.Items[len(page.Items)-1].Position >= before { // guard:history-progress
			if !quiet {
				log.Printf("reading earlier conversation: no progress before position %d", before)
			}
			return
		}
		v.Items = append(page.Items, v.Items...)
		v.trim()
		v.Whole = page.EarlierPosition == nil // guard:history-start
	}
}

// threadFacts is the `thread` row.
type threadFacts struct {
	ID, Title, ActiveRun string
	Running, Editable    bool
	IdleSince            int64
	LastActivity         time.Time
	Specialist           bool
}

// plain is a record as its JSON reads: strings, numbers, booleans.
func plain(m record) map[string]any {
	var out map[string]any
	if err := json.Unmarshal([]byte(encoded(m)), &out); err != nil {
		return map[string]any{}
	}
	return out
}

func textOf(v any) string {
	s, _ := v.(string)
	return s
}

func flag(v any) int {
	if v == true {
		return 1
	}
	return 0
}

// writeFacts makes the thread's row and its messages' rows say what the
// records do, in one transaction: a row for each record, by its item id,
// changed only where it differs, and no row for an item that is not among
// them. The caller holds l.mu.
func (l *session) writeFacts(t threadFacts, records []record) error {
	return l.writeThreadFacts(&l.threadWrite, t, records)
}

func (l *session) writeThreadFacts(cache *threadWrite, t threadFacts, records []record) error {
	if cache.wrote == nil || cache.wroteThread != t.ID {
		// What an earlier run of the service left: rows this run has not
		// compared yet.
		cache.wrote, cache.wroteThread = map[string]string{}, t.ID
		for r := range l.chat.db.Rows("SELECT item_id FROM message WHERE thread_id = ?", t.ID) {
			if err := r.Err(); err != nil {
				return err
			}
			cache.wrote[r.Text(0)] = ""
		}
	}
	type change struct {
		id, enc string
		m       map[string]any
	}
	var changes []change
	now := map[string]bool{}
	for _, m := range records {
		id := textOf(m["id"])
		if id == "" {
			continue
		}
		now[id] = true
		enc := encoded(m)
		if had, ok := cache.wrote[id]; ok && had == enc {
			continue
		}
		changes = append(changes, change{id, enc, plain(m)})
	}
	var gone []string
	for id := range cache.wrote {
		if !now[id] {
			gone = append(gone, id)
		}
	}
	// When the agent was last seen to stop: now, the first time this run
	// sees it idle, and from then until it runs again.
	switch {
	case t.Running:
		cache.idleSince = 0
	case cache.idleSince == 0 || cache.idleThread != t.ID:
		cache.idleSince = time.Now().UnixMilli()
	}
	cache.idleThread = t.ID
	t.IdleSince = cache.idleSince
	facts := encoded(t)
	if len(changes) == 0 && len(gone) == 0 && facts == cache.wroteFacts {
		return nil
	}
	// The change's number: later than any this database has had.
	rev := cache.wroteRev
	if rev == 0 {
		for r := range l.chat.db.Rows("SELECT max(coalesce((SELECT max(messages_rev) FROM thread), 0), coalesce((SELECT max(rev) FROM message), 0), coalesce((SELECT max(messages_rev) FROM specialist_thread), 0))") {
			if err := r.Err(); err != nil {
				return err
			}
			rev = r.Int64(0)
		}
	}
	if len(changes) > 0 || len(gone) > 0 || cache.wroteFacts == "" {
		rev = max(rev+1, time.Now().UnixMilli())
	}
	err := inTx(l.chat.db, func(tx *sqlpipe.Tx) error {
		// (A row for another thread says nothing of this one's messages:
		// the number moves with the thread too.)
		if t.Specialist {
			if err := tx.Exec(`INSERT INTO specialist_thread(id,active_run,running,idle_since,messages_rev,last_activity)
				VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(id) DO UPDATE SET active_run=excluded.active_run,
				running=excluded.running,idle_since=excluded.idle_since,messages_rev=excluded.messages_rev,last_activity=excluded.last_activity,
				problem=CASE WHEN specialist_thread.active_run != excluded.active_run THEN '' ELSE specialist_thread.problem END`,
				t.ID, t.ActiveRun, flag(t.Running), t.IdleSince, rev, t.LastActivity.Format(time.RFC3339Nano)); err != nil {
				return err
			}
		} else if err := tx.Exec(`INSERT INTO thread (pk, id, title, active_run, running, editable, idle_since, messages_rev) VALUES (1, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(pk) DO UPDATE SET id = excluded.id, title = excluded.title, active_run = excluded.active_run,
				running = excluded.running, editable = excluded.editable, idle_since = excluded.idle_since, messages_rev = excluded.messages_rev
			WHERE thread.id IS NOT excluded.id OR thread.title IS NOT excluded.title OR thread.active_run IS NOT excluded.active_run
				OR thread.running IS NOT excluded.running OR thread.editable IS NOT excluded.editable
				OR thread.idle_since IS NOT excluded.idle_since OR thread.messages_rev IS NOT excluded.messages_rev`,
			t.ID, t.Title, t.ActiveRun, flag(t.Running), flag(t.Editable), t.IdleSince, rev); err != nil {
			return err
		}
		for _, c := range changes {
			m := c.m
			var text any
			if s, ok := m["text"].(string); ok {
				text = s
			}
			var pictures []string
			if list, ok := m["pictures"].([]any); ok {
				for _, p := range list {
					pictures = append(pictures, textOf(p))
				}
			}
			var images []string
			if list, ok := m["images"].([]any); ok {
				for _, p := range list {
					images = append(images, textOf(p))
				}
			}
			revises := textOf(m["edits"])
			if revises == "" {
				revises = textOf(m["revises"])
			}
			position, _ := m["position"].(float64)
			if err := tx.Exec(`INSERT INTO message (thread_id, item_id, position, message_id, sender, at, run_id, text, truncated, live, edited, original, revises, pictures, rev, cards, images)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(thread_id, item_id) DO UPDATE SET position = excluded.position, message_id = excluded.message_id, sender = excluded.sender,
					at = excluded.at, run_id = excluded.run_id, text = excluded.text, truncated = excluded.truncated, live = excluded.live,
					edited = excluded.edited, original = excluded.original, revises = excluded.revises, pictures = excluded.pictures, rev = excluded.rev, cards = excluded.cards, images = excluded.images
				WHERE message.position IS NOT excluded.position OR message.message_id IS NOT excluded.message_id OR message.sender IS NOT excluded.sender
					OR message.at IS NOT excluded.at OR message.run_id IS NOT excluded.run_id OR message.text IS NOT excluded.text
					OR message.truncated IS NOT excluded.truncated OR message.live IS NOT excluded.live OR message.edited IS NOT excluded.edited
					OR message.original IS NOT excluded.original OR message.revises IS NOT excluded.revises OR message.pictures IS NOT excluded.pictures
					OR message.cards IS NOT excluded.cards OR message.images IS NOT excluded.images`,
				t.ID, c.id, int(position), textOf(m["message_id"]), textOf(m["from"]), textOf(m["at"]), textOf(m["run"]), text,
				flag(m["truncated"]), flag(m["live"]), flag(m["edited"]), textOf(m["original"]), revises, strings.Join(pictures, "\n"), rev, textOf(m["cards"]), strings.Join(images, "\n")); err != nil {
				return err
			}
		}
		for _, id := range gone {
			if err := tx.Exec("DELETE FROM message WHERE thread_id = ? AND item_id = ?", t.ID, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		// What the rows now hold is not known: compare them all again.
		cache.wrote, cache.wroteFacts, cache.wroteRev = nil, "", 0
		return err
	}
	for _, c := range changes {
		cache.wrote[c.id] = c.enc
	}
	for _, id := range gone {
		delete(cache.wrote, id)
	}
	cache.wroteFacts, cache.wroteRev = facts, rev
	return nil
}

// writeVoiceSettings keeps this device's voice settings in their own row,
// written when they change.
func (l *session) writeVoiceSettings() error {
	value := encoded(l.voice)
	if value == l.wroteVoice {
		return nil
	}
	if err := l.chat.db.Exec("INSERT INTO voice_settings (pk, value) VALUES (1, ?) ON CONFLICT(pk) DO UPDATE SET value = excluded.value WHERE voice_settings.value != excluded.value", value); err != nil {
		return err
	}
	l.wroteVoice = value
	return nil
}
