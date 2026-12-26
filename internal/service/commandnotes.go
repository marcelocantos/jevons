// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"log"
	"os"
	"sync"
	"time"
)

// What the owner said that the pad took as a command, and what Jevons
// answered (docs/sqlpipe-model.md, "Commands the pad answers itself"): the
// owner, 2026-12-22, "as far as the user's concerned, it's just a
// conversation". "This is home" saved a place and left no trace in the
// conversation; now the words and a short reply are two messages in it, on
// every device. The pad writes a row (command_note) when it takes a command;
// the service keeps them in a file of its own, as reactions are kept, and
// writes them to every pad's chat database, where the transcript shows them
// in their place by position. Nothing here is sent to T3: the agent never
// hears them.
type commandNote struct {
	Thread string  `json:"thread"`
	Said   string  `json:"said"`
	Reply  string  `json:"reply"`
	At     int64   `json:"at"`
	Place  float64 `json:"position"`
	// Updated is when the reply last changed: a pad revises it once the
	// outcome is known ("Saving home…", then "Saved home.").
	Updated int64  `json:"updated"`
	Device  string `json:"device"`
}

// commandNotesKept is how long a note stays: the transcript only shows the
// newest messages, and a week is far more than reaches it.
const commandNotesKept = 7 * 24 * time.Hour

type commandNotesDisk struct {
	Notes map[string]commandNote `json:"notes"`
}

type sharedCommandNotes struct {
	mu      sync.Mutex
	path    string // "" keeps it in memory (the lab)
	notes   map[string]commandNote
	version int
}

func openCommandNotes(path string) (*sharedCommandNotes, error) {
	c := &sharedCommandNotes{path: path, notes: map[string]commandNote{}, version: 1}
	if path == "" {
		return c, nil
	}
	var disk commandNotesDisk
	if err := readPrivate(path, &disk); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if disk.Notes != nil {
		c.notes = disk.Notes
	}
	// Held to the clock (heldTime): a note an earlier service took with a
	// time far ahead would stand over every revision, and never be past the
	// time at which notes are dropped.
	held, now := false, time.Now()
	for id, n := range c.notes {
		at, updated := heldTime(&n.At, now), heldTime(&n.Updated, now)
		if at || updated {
			c.notes[id] = n
			held = true
		}
	}
	if held {
		return c, save(path, commandNotesDisk{Notes: c.notes})
	}
	return c, nil
}

// note takes one device's rows. A note's words never change; its reply does
// when a pad revises it, and the later revision stands. Notes past their time
// are dropped.
// It says whether the shared facts changed.
func (c *sharedCommandNotes) note(device string, rows map[string]commandNote, now time.Time) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	changed := false
	cutoff := now.Add(-commandNotesKept).UnixMilli()
	for id, row := range rows {
		if id == "" || row.At < cutoff {
			continue
		}
		have, ok := c.notes[id]
		if !ok || row.Updated > have.Updated {
			row.Device = device
			if ok {
				// The words and place stay as first written.
				row.Thread, row.Said, row.At, row.Place, row.Device = have.Thread, have.Said, have.At, have.Place, have.Device
			}
			c.notes[id] = row
			changed = true
		}
	}
	for id, row := range c.notes {
		if row.At < cutoff {
			delete(c.notes, id)
			changed = true
		}
	}
	if !changed {
		return false, nil
	}
	c.version++
	if c.path == "" {
		return true, nil
	}
	return true, save(c.path, commandNotesDisk{Notes: c.notes})
}

func (c *sharedCommandNotes) snapshot() (map[string]commandNote, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	notes := make(map[string]commandNote, len(c.notes))
	for k, v := range c.notes {
		notes[k] = v
	}
	return notes, c.version
}

// takeCommandNotes reads this pad's command rows into the shared facts and
// writes the facts to this pad's chat database. It says whether they
// changed, so the caller can have them written to every other device too
// (Server.shareCommandNotes). The caller holds l.mu.
func (l *session) takeCommandNotes() (bool, error) {
	if l.commands == nil || l.device == nil || !l.hasTable(l.device, "command_note") {
		return false, nil
	}
	rows := map[string]commandNote{}
	now := time.Now()
	for row := range l.device.db.Rows("SELECT id, thread_id, said, reply, at, position, updated FROM command_note") {
		if err := row.Err(); err != nil {
			return false, err
		}
		// A note dated ahead is left alone, not taken: its revision would
		// stand over every later one (the later `updated` wins), and its time
		// would never be past the cutoff that drops a note, so it would never
		// be dropped.
		if l.aheadOfClock("command note", row.Text(0), max(row.Int64(4), row.Int64(6)), now) {
			continue
		}
		rows[row.Text(0)] = commandNote{Thread: row.Text(1), Said: row.Text(2), Reply: row.Text(3), At: row.Int64(4), Place: row.Float64(5), Updated: row.Int64(6)}
	}
	device := "lab"
	if l.user != nil {
		device = l.user.dev.ID
	}
	changed, err := l.commands.note(device, rows, now)
	if err != nil {
		return false, err
	}
	return changed, l.writeCommandNotes()
}

// writeCommandNotes writes the shared notes to this pad's chat database when
// it holds an older version, and removes the ones that are past their time.
// The caller holds l.mu.
func (l *session) writeCommandNotes() error {
	if l.commands == nil || l.chat == nil {
		return nil
	}
	notes, version := l.commands.snapshot()
	if version == l.commandsWritten || !l.hasTable(l.chat, "command_note_shared") {
		return nil
	}
	var gone []string
	for row := range l.chat.db.Rows("SELECT id FROM command_note_shared") {
		if err := row.Err(); err != nil {
			return err
		}
		if _, ok := notes[row.Text(0)]; !ok {
			gone = append(gone, row.Text(0))
		}
	}
	for _, id := range gone {
		if err := l.chat.db.Exec("DELETE FROM command_note_shared WHERE id = ?", id); err != nil {
			return err
		}
	}
	for id, n := range notes {
		if err := l.chat.db.Exec(`INSERT INTO command_note_shared (id, thread_id, said, reply, at, position, updated, device_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET reply = excluded.reply, updated = excluded.updated
			WHERE excluded.updated > command_note_shared.updated`, id, n.Thread, n.Said, n.Reply, n.At, n.Place, n.Updated, n.Device); err != nil {
			return err
		}
	}
	l.commandsWritten = version
	return nil
}

// shareCommandNotes writes the shared notes to the database of every open
// session that holds an older version.
func (s *Server) shareCommandNotes() {
	for l := range s.eachOpenSession() { // l.mu held, session open
		err := l.writeCommandNotes()
		if err != nil {
			log.Printf("command notes: %v", err)
		}
	}
}
