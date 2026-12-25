// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"log"
	"os"
	"sync"
	"time"
)

// A reaction is a fact about a message, and the emoji the owner uses are
// their preference. Both are the same on every device (docs/sqlpipe-model.md,
// the owner, 2026-12-14: the Fold and Pippa are two views of one
// conversation). Each pad writes its own rows (reaction, emoji_use). The
// service keeps the latest of each and writes it to every pad's chat
// database (message_reaction, emoji_choice). An empty emoji is the owner
// taking a reaction off: a missing row could not beat an older emoji from
// the other device. Nothing here is sent to T3. The copy lives in a file
// of its own, so a restart keeps it even while a device is away.
type reactionFact struct {
	Emoji  string `json:"emoji"`
	At     int64  `json:"at"`
	Device string `json:"device"`
}

type emojiFact struct {
	At     int64  `json:"at"`
	Device string `json:"device"`
}

type reactionRow struct {
	Emoji string
	At    int64
}

type reactionsDisk struct {
	Reactions map[string]reactionFact `json:"reactions"`
	Emoji     map[string]emojiFact    `json:"emoji"`
}

type sharedReactions struct {
	mu        sync.Mutex
	path      string // "" keeps it in memory (the lab)
	reactions map[string]reactionFact
	emoji     map[string]emojiFact
	version   int
}

func openReactions(path string) (*sharedReactions, error) {
	r := &sharedReactions{
		path:      path,
		reactions: map[string]reactionFact{},
		emoji:     map[string]emojiFact{},
		version:   1,
	}
	if path == "" {
		return r, nil
	}
	var disk reactionsDisk
	if err := readPrivate(path, &disk); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if disk.Reactions != nil {
		r.reactions = disk.Reactions
	}
	if disk.Emoji != nil {
		r.emoji = disk.Emoji
	}
	// Held to the clock (heldTime): a pad carries these on.
	held, now := false, time.Now()
	for id, f := range r.reactions {
		if heldTime(&f.At, now) {
			r.reactions[id] = f
			held = true
		}
	}
	for e, f := range r.emoji {
		if heldTime(&f.At, now) {
			r.emoji[e] = f
			held = true
		}
	}
	if held {
		return r, save(path, reactionsDisk{Reactions: r.reactions, Emoji: r.emoji})
	}
	return r, nil
}

// note takes one device's rows. A later stamp replaces what was known,
// an empty emoji included. It says whether the shared facts changed.
func (r *sharedReactions) note(device string, reactions map[string]reactionRow, emoji map[string]int64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	changed := false
	for id, row := range reactions {
		if id == "" {
			continue
		}
		if have, ok := r.reactions[id]; !ok || row.At > have.At {
			r.reactions[id] = reactionFact{Emoji: row.Emoji, At: row.At, Device: device}
			changed = true
		}
	}
	for glyph, at := range emoji {
		if glyph == "" {
			continue
		}
		if have, ok := r.emoji[glyph]; !ok || at > have.At {
			r.emoji[glyph] = emojiFact{At: at, Device: device}
			changed = true
		}
	}
	if !changed {
		return false, nil
	}
	r.version++
	if r.path == "" {
		return true, nil
	}
	return true, save(r.path, reactionsDisk{Reactions: r.reactions, Emoji: r.emoji})
}

func (r *sharedReactions) snapshot() (map[string]reactionFact, map[string]emojiFact, int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	reactions := make(map[string]reactionFact, len(r.reactions))
	for k, v := range r.reactions {
		reactions[k] = v
	}
	emoji := make(map[string]emojiFact, len(r.emoji))
	for k, v := range r.emoji {
		emoji[k] = v
	}
	return reactions, emoji, r.version
}

// takeReactions reads this pad's reaction rows into the shared facts and
// writes the facts to this pad's chat database when they changed. It says
// whether they changed, so the caller can have them written to every other
// device too (Server.shareReactions). The caller holds l.mu.
func (l *session) takeReactions() (bool, error) {
	if l.reactions == nil || l.device == nil {
		return false, nil
	}
	if !l.hasTable(l.device, "reaction") && !l.hasTable(l.device, "emoji_use") {
		return false, nil
	}
	reactions := map[string]reactionRow{}
	now := time.Now()
	if l.hasTable(l.device, "reaction") {
		for row := range l.device.db.Rows("SELECT message_id, emoji, at FROM reaction") {
			if err := row.Err(); err != nil {
				return false, err
			}
			if l.aheadOfClock("reaction", row.Text(0), row.Int64(2), now) {
				continue
			}
			reactions[row.Text(0)] = reactionRow{Emoji: row.Text(1), At: row.Int64(2)}
		}
	}
	emoji := map[string]int64{}
	if l.hasTable(l.device, "emoji_use") {
		for row := range l.device.db.Rows("SELECT emoji, used_at FROM emoji_use") {
			if err := row.Err(); err != nil {
				return false, err
			}
			if l.aheadOfClock("emoji use", row.Text(0), row.Int64(1), now) {
				continue
			}
			emoji[row.Text(0)] = row.Int64(1)
		}
	}
	device := "lab"
	if l.user != nil {
		device = l.user.dev.ID
	}
	changed, err := l.reactions.note(device, reactions, emoji)
	if err != nil {
		return false, err
	}
	return changed, l.writeReactions()
}

// writeReactions writes the shared facts to this pad's chat database when
// it holds an older version. A row that already matches is not written, so
// a sync with nothing new does not move the chat sequence. The caller holds l.mu.
func (l *session) writeReactions() error {
	if l.reactions == nil || l.chat == nil {
		return nil
	}
	reactions, emoji, version := l.reactions.snapshot()
	if version == l.reactionsWritten {
		return nil
	}
	if !l.hasTable(l.chat, "message_reaction") && !l.hasTable(l.chat, "emoji_choice") {
		return nil
	}
	if l.hasTable(l.chat, "message_reaction") {
		for id, fact := range reactions {
			if err := l.chat.db.Exec(`INSERT INTO message_reaction (message_id, emoji, at, device_id) VALUES (?, ?, ?, ?)
				ON CONFLICT(message_id) DO UPDATE SET emoji = excluded.emoji, at = excluded.at, device_id = excluded.device_id
				WHERE excluded.at != message_reaction.at OR excluded.emoji != message_reaction.emoji OR excluded.device_id != message_reaction.device_id`,
				id, fact.Emoji, fact.At, fact.Device); err != nil {
				return err
			}
		}
	}
	if l.hasTable(l.chat, "emoji_choice") {
		for glyph, fact := range emoji {
			if err := l.chat.db.Exec(`INSERT INTO emoji_choice (emoji, used_at, device_id) VALUES (?, ?, ?)
				ON CONFLICT(emoji) DO UPDATE SET used_at = excluded.used_at, device_id = excluded.device_id
				WHERE excluded.used_at != emoji_choice.used_at OR excluded.device_id != emoji_choice.device_id`,
				glyph, fact.At, fact.Device); err != nil {
				return err
			}
		}
	}
	l.reactionsWritten = version
	return nil
}

// shareReactions writes the shared facts to the database of every open
// session that holds an older version.
func (s *Server) shareReactions() {
	for l := range s.eachOpenSession() { // l.mu held, session open
		err := l.writeReactions()
		if err != nil {
			log.Printf("reactions: %v", err)
		}
	}
}
