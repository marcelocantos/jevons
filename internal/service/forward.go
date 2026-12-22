// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"log"
	"strings"
	"time"
)

// Bound the time a live pad can keep a send pending.
const forwardLimit = 2 * time.Minute
const unconfirmedMessage = "Couldn't confirm this message arrived. Check the conversation before sending again."

// Only a live device exchange can submit its current facts to T3.
func (l *session) forwardOwnerMessages(now time.Time) error {
	if l.device == nil || l.chat == nil || !l.hasTable(l.chat, "landing") {
		return nil
	}
	said, err := l.ownerMessages()
	if err != nil {
		return err
	}
	if err := l.keepOwnerWords(said); err != nil {
		return err
	}
	if l.user != nil && l.user.service.words != nil {
		defer func() {
			if err := l.writeOwnerWords(); err != nil {
				l.user.service.storageProblem()
			}
			go l.user.service.shareOwnerWords()
		}()
	}
	for _, m := range said {
		var landed, refused string
		since := m.since
		found := false
		if m.pk != 0 {
			for r := range l.chat.db.Rows("SELECT t3_message_id, refused, trying_since FROM landing WHERE pk = ? AND owner_message = ?", m.pk, m.id) {
				if err := r.Err(); err != nil {
					return err
				}
				landed, refused, since, found = r.Text(0), r.Text(1), r.Int64(2), true
			}
		}
		if landed != "" || refused != "" {
			// copyOwnerWords projects changes to an existing landing.
			continue
		}
		if m.resends != "" && l.user != nil {
			// A recovered answer or edit must retain its meaning.
			for r := range l.user.service.ownerDB.Rows("SELECT revises, was, topic_id, ask_hash, option FROM owner_words WHERE id=?", m.id) {
				if err := r.Err(); err != nil {
					return err
				}
				m.revises, m.was, m.topic, m.askHash, m.option = r.Text(0), r.Text(1), r.Text(2), r.Text(3), r.Text(4)
			}
		}
		var a action
		a.Method, a.Path = "POST", "/v1/thread/send"
		a.Body.Thread, a.Body.Key, a.Body.Text, a.Body.Spoken = m.thread, m.id, m.text, m.spoken
		a.Body.Attachments = pictureRefs(m.pictures)
		a.Body.About.ID, a.Body.About.Name = m.about, m.aboutName
		a.Body.Topic.ID, a.Body.Topic.AskHash, a.Body.Option = m.topic, m.askHash, m.option
		a.Body.Speaker = m.speaker
		if m.revises != "" {
			a.Path, a.Body.Of, a.Body.Was = "/v1/thread/edit", m.revises, m.was
		}
		status, result, at, err := l.send(a, now.UnixMilli(), since)
		if err != nil {
			l.user.service.storageProblem()
			return err
		}
		waiting := status == statusNotYet || status >= 500
		if m.pk != 0 {
			// A device that lost its data counts its rows from one again:
			// what the old row of this number came to is not this one's.
			if err := l.chat.db.Exec("DELETE FROM landing WHERE pk = ? AND owner_message != ?", m.pk, m.id); err != nil {
				return err
			}
		}
		switch {
		case status >= 200 && status < 300:
			id := fmt.Sprint(result.(record)["message_id"])
			err = l.chat.db.Exec(`INSERT INTO landing (pk, owner_message, t3_message_id, landed_at) VALUES (?, ?, ?, ?)
				ON CONFLICT(pk) DO UPDATE SET t3_message_id = excluded.t3_message_id, landed_at = excluded.landed_at,
				refused = '', trying_since = 0, problem = ''`, m.pk, m.id, id, at)
		case waiting:
			// Not taken yet. Said once, from when it started.
			if since == 0 || !found && m.pk != 0 {
				since = now.UnixMilli()
			}
			if l.user != nil && l.user.service.words != nil {
				if err := l.user.service.words.trying(m.id, since); err != nil {
					return err
				}
			}
			if m.pk != 0 {
				err = l.chat.db.Exec(`INSERT INTO landing (pk, owner_message, trying_since, problem) VALUES (?, ?, ?, ?)
				ON CONFLICT(pk) DO UPDATE SET trying_since = excluded.trying_since, problem = excluded.problem`,
					m.pk, m.id, since, notTakenYet)
			}
		default:
			err = l.chat.db.Exec(`INSERT INTO landing (pk, owner_message, refused) VALUES (?, ?, ?)
				ON CONFLICT(pk) DO UPDATE SET refused = excluded.refused, trying_since = 0, problem = ''`, m.pk, m.id, refusal(status, result))
		}
		if err != nil {
			return err
		}
		// copyOwnerWords projects the outcome the service chose onto open
		// landings, and skips when the owner's words have not changed since
		// it last ran. A landing written here is new to it whatever the
		// words' version: a replaced Send again tap's row can appear after
		// the winner's receipt was already projected, and would otherwise
		// keep "replaced" for good (🎯T1516).
		l.wordsWritten = 0
		if waiting {
			// Later messages wait behind an earlier one, so the owner's
			// words reach the thread in the order written.
			return nil
		}
	}
	return nil
}

// ownerMessages is every message this device's database holds, in the order
// written. An older bundle has fewer columns.
func (l *session) ownerMessages() ([]ownerWord, error) {
	if !l.hasTable(l.device, "owner_message") {
		return nil, nil
	}
	col := func(name, absent string) string {
		if l.hasDeviceColumns("owner_message", name) {
			return name
		}
		return absent
	}
	query := "SELECT pk, id, thread_id, text, spoken, written_at, " + strings.Join([]string{
		col("pictures", "''"), col("about", "''"), col("about_name", "''"), col("topic_id", "''"), col("ask_hash", "''"),
		col("option", "''"), "ifnull(" + col("resends", "''") + ", '')", col("speaker", "NULL"), col("revises", "''"), col("was", "''"), col("withdrawn", "0")}, ", ") + " FROM owner_message ORDER BY pk"
	var out []ownerWord
	for r := range l.device.db.Rows(query) {
		if err := r.Err(); err != nil {
			return nil, err
		}
		m := ownerWord{pk: r.Int64(0), id: r.Text(1), thread: r.Text(2), text: r.Text(3), spoken: r.Int64(4) != 0, writtenAt: r.Int64(5),
			pictures: r.Text(6), about: r.Text(7), aboutName: r.Text(8), topic: r.Text(9), askHash: r.Text(10), option: r.Text(11), resends: r.Text(12)}
		m.revises, m.was, m.withdrawn = r.Text(14), r.Text(15), r.Int64(16) != 0
		if !r.IsNull(13) {
			on := r.Int64(13) != 0
			m.speaker = &on
		}
		out = append(out, m)
	}
	return out, nil
}

// keepOwnerWords writes what arrived and T3 is not known to have to the
// service's own table. One already refused is kept too, while it is recent:
// its words are nowhere but on the device.
func (l *session) keepOwnerWords(said []ownerWord) error {
	if l.user == nil || l.user.service.words == nil {
		return nil
	}
	s := l.user.service
	var fresh []ownerWord
	for _, m := range said {
		if s.words.has(m.id) {
			if m.withdrawn {
				old, err := s.words.read(m.id)
				if err != nil {
					return err
				}
				if !old.withdrawn && old.what.T3 == "" {
					if err := s.words.withdraw(m.id); err != nil {
						return err
					}
				}
			}
			continue
		}

		fresh = append(fresh, m)
	}
	if err := s.words.keep(l.user.dev, fresh); err != nil {
		return fmt.Errorf("keeping the owner's words: %w", err)
	}
	return nil
}

// keepEdits writes the new wordings this device asks for, before T3 is
// asked, and forgets one the device withdrew (its owner was told it did not
// go). The caller holds l.mu.
func (l *session) keepEdits(asked []action) error {
	if l.user == nil || l.user.service.words == nil {
		return nil
	}
	w := l.user.service.words
	l.lastDevice = time.Now()
	now := map[string]bool{}
	var fresh []ownerWord
	for _, a := range asked {
		key := a.Body.Key
		now[key] = true
		if !w.has(key) {
			b := a.Body
			fresh = append(fresh, ownerWord{id: key, thread: b.Thread, text: b.Text, spoken: b.Spoken, speaker: b.Speaker,
				revises: b.Of, was: b.Was, topic: b.Topic.ID, askHash: b.Topic.AskHash, option: b.Option, pictures: strings.Join(b.Attachments, "\n"), writtenAt: a.writtenAt})
		}
	}
	for key := range l.editsAsked {
		if !now[key] {
			m, err := w.read(key)
			if err != nil {
				return err
			}
			if m.what.T3 != "" || m.what.Refused != "" {
				continue
			}
			if err := w.withdraw(key); err != nil {
				return err
			}
		}
	}
	if err := w.keep(l.user.dev, fresh); err != nil {
		return err
	}
	l.editsAsked = now
	return nil
}

// Device replication uses short HTTP exchanges. If no newer exchange
// brings the current facts, a timer may stop a send, never start one.
func (l *session) holdWhenAway() {
	if l.user == nil {
		return
	}
	if l.forwardTimer != nil {
		l.forwardTimer.Stop()
	}
	last := l.lastDevice
	l.forwardTimer = time.AfterFunc(2*time.Second, func() {
		l.deviceMu.Lock()
		defer l.deviceMu.Unlock()
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.closed || last != l.lastDevice {
			return
		}
		s := l.user.service
		waiting, err := s.words.waiting(l.deviceID())
		if err != nil {
			s.storageProblem()
			return
		}
		if !waiting {
			return
		}
		if err := s.words.hold(l.deviceID()); err != nil {
			s.storageProblem()
			return
		}
		go s.shareOwnerWords()
	})
}

func (l *session) hasTable(p *link, name string) bool {
	for r := range p.db.Rows("SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?", name) {
		if err := r.Err(); err != nil {
			// Whoever asked passes this table over as one an older pad lacks.
			log.Printf("could not look for the table %s: %v", name, err)
			return false
		}
		return true
	}
	return false
}
