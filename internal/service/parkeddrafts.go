// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"log"
	"os"
	"sync"
	"time"
)

// Words the owner parked (the owner, 2026-12-23: "I often want to park a
// half completed message to focus momentarily on something else"): a draft
// set aside by a swipe, to be brought back from the same place on whichever
// device they pick up. A parked draft is a fact keyed by its own id, not a
// message in flight. A pad writes a row (parked_draft) when it parks one, and
// another later when it brings it back or clears it (gone). The service keeps
// the latest row of each id in a file of its own, as it keeps reactions, and
// writes them to every pad's chat database, where the pads read them with
// their own. Nothing here is sent to T3: the agent never hears them.
type parkedDraft struct {
	Thread    string `json:"thread"`
	Text      string `json:"text"`
	About     string `json:"about"`
	AboutName string `json:"about_name"`
	ParkedAt  int64  `json:"parked_at"`
	Gone      bool   `json:"gone"`
	// Updated is when the row last changed: the later one stands.
	Updated int64  `json:"updated"`
	Device  string `json:"device"`
}

// A parked draft that is brought back or cleared stays a week as the fact
// that it is, so that a device that was away does not bring it back. One
// that is not is the owner's until they decide; it goes only after a long
// time, by which the words are not the thing they set aside.
const (
	parkedGoneKept = 7 * 24 * time.Hour
	parkedKept     = 180 * 24 * time.Hour
)

type parkedDraftsDisk struct {
	Drafts map[string]parkedDraft `json:"drafts"`
}

type sharedParkedDrafts struct {
	mu      sync.Mutex
	path    string // "" keeps it in memory (the lab)
	drafts  map[string]parkedDraft
	version int
}

func openParkedDrafts(path string) (*sharedParkedDrafts, error) {
	p := &sharedParkedDrafts{path: path, drafts: map[string]parkedDraft{}, version: 1}
	if path == "" {
		return p, nil
	}
	var disk parkedDraftsDisk
	if err := readPrivate(path, &disk); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if disk.Drafts != nil {
		p.drafts = disk.Drafts
	}
	// Held to the clock (heldTime): a row an earlier service took with a time
	// far ahead would stand over every restore, and never be past its time
	// to be dropped.
	held, now := false, time.Now()
	for id, d := range p.drafts {
		parked, updated := heldTime(&d.ParkedAt, now), heldTime(&d.Updated, now)
		if parked || updated {
			p.drafts[id] = d
			held = true
		}
	}
	if held {
		return p, save(path, parkedDraftsDisk{Drafts: p.drafts})
	}
	return p, nil
}

// expired is whether a row is past its time.
func (d parkedDraft) expired(now time.Time) bool {
	if d.Gone {
		return d.Updated < now.Add(-parkedGoneKept).UnixMilli()
	}
	return d.Updated < now.Add(-parkedKept).UnixMilli()
}

// note takes one device's rows. The later `updated` of an id stands, so a
// restore on one device and a restore on the other converge on one row. The
// words and the card a row names never change: only whether it is gone does.
// Rows past their time are dropped. It says whether the shared facts changed.
func (p *sharedParkedDrafts) note(device string, rows map[string]parkedDraft, now time.Time) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	changed := false
	for id, row := range rows {
		if id == "" || row.expired(now) {
			continue
		}
		have, ok := p.drafts[id]
		if ok && row.Updated <= have.Updated {
			continue
		}
		if ok {
			row.Thread, row.Text, row.About, row.AboutName, row.ParkedAt = have.Thread, have.Text, have.About, have.AboutName, have.ParkedAt
		}
		row.Device = device
		p.drafts[id] = row
		changed = true
	}
	for id, row := range p.drafts {
		if row.expired(now) {
			delete(p.drafts, id)
			changed = true
		}
	}
	if !changed {
		return false, nil
	}
	p.version++
	if p.path == "" {
		return true, nil
	}
	return true, save(p.path, parkedDraftsDisk{Drafts: p.drafts})
}

func (p *sharedParkedDrafts) snapshot() (map[string]parkedDraft, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	drafts := make(map[string]parkedDraft, len(p.drafts))
	for k, v := range p.drafts {
		drafts[k] = v
	}
	return drafts, p.version
}

// takeParkedDrafts reads this pad's parked-draft rows into the shared facts
// and writes the facts to this pad's chat database. It says whether they
// changed, so the caller can have them written to every other device too
// (Server.shareParkedDrafts). The caller holds l.mu.
func (l *session) takeParkedDrafts() (bool, error) {
	if l.parked == nil || l.device == nil || !l.hasTable(l.device, "parked_draft") {
		return false, nil
	}
	rows := map[string]parkedDraft{}
	now := time.Now()
	for row := range l.device.db.Rows("SELECT id, thread_id, text, about, about_name, parked_at, gone, updated FROM parked_draft") {
		if err := row.Err(); err != nil {
			return false, err
		}
		// A row dated ahead is left alone, not taken: the later `updated` of
		// an id stands, so it would stand over every restore, and it would not
		// be past its time to be dropped.
		if l.aheadOfClock("parked draft", row.Text(0), max(row.Int64(5), row.Int64(7)), now) {
			continue
		}
		rows[row.Text(0)] = parkedDraft{Thread: row.Text(1), Text: row.Text(2), About: row.Text(3), AboutName: row.Text(4),
			ParkedAt: row.Int64(5), Gone: row.Int64(6) != 0, Updated: row.Int64(7)}
	}
	device := "lab"
	if l.user != nil {
		device = l.user.dev.ID
	}
	changed, err := l.parked.note(device, rows, now)
	if err != nil {
		return false, err
	}
	return changed, l.writeParkedDrafts()
}

// writeParkedDrafts writes the shared rows to this pad's chat database when
// it holds an older version, and removes the ones that are past their time.
// The caller holds l.mu.
func (l *session) writeParkedDrafts() error {
	if l.parked == nil || l.chat == nil {
		return nil
	}
	drafts, version := l.parked.snapshot()
	if version == l.parkedWritten || !l.hasTable(l.chat, "parked_draft_shared") {
		return nil
	}
	var gone []string
	for row := range l.chat.db.Rows("SELECT id FROM parked_draft_shared") {
		if err := row.Err(); err != nil {
			return err
		}
		if _, ok := drafts[row.Text(0)]; !ok {
			gone = append(gone, row.Text(0))
		}
	}
	for _, id := range gone {
		if err := l.chat.db.Exec("DELETE FROM parked_draft_shared WHERE id = ?", id); err != nil {
			return err
		}
	}
	for id, d := range drafts {
		goneFlag := 0
		if d.Gone {
			goneFlag = 1
		}
		if err := l.chat.db.Exec(`INSERT INTO parked_draft_shared (id, thread_id, text, about, about_name, parked_at, gone, updated, device_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET gone = excluded.gone, updated = excluded.updated, device_id = excluded.device_id
			WHERE excluded.updated > parked_draft_shared.updated`, id, d.Thread, d.Text, d.About, d.AboutName, d.ParkedAt, goneFlag, d.Updated, d.Device); err != nil {
			return err
		}
	}
	l.parkedWritten = version
	return nil
}

// shareParkedDrafts writes the shared rows to the database of every open
// session that holds an older version.
func (s *Server) shareParkedDrafts() {
	for l := range s.eachOpenSession() { // l.mu held, session open
		err := l.writeParkedDrafts()
		if err != nil {
			log.Printf("parked drafts: %v", err)
		}
	}
}
