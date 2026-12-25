// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"cmp"
	"context"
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
	if err := l.answerChecks(); err != nil {
		return err
	}
	if l.user != nil && l.user.service.words != nil {
		// The pad learns at once that the Mac has its words (its owner_words
		// row is the receipt the bubble reads, 🎯T1540), before T3 is asked,
		// which can take a while with the session unlocked. The deferred
		// write below brings the outcome.
		if err := l.copyOwnerWords(l.user.service.words); err != nil {
			log.Printf("forward: telling the pad its words were received: %v", err)
		}
		defer func() {
			if err := l.writeOwnerWords(); err != nil {
				l.user.service.storageProblem()
			}
			go l.user.service.shareOwnerWords()
		}()
	}
	// What T3 has not taken in this exchange, so it is not tried twice.
	tried := map[string]bool{}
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
		// One a later message has overtaken is left to the service's own
		// tries (redeliver.go), where nothing waits on it.
		if l.user != nil && l.user.service.words != nil {
			if kept, err := l.user.service.words.read(m.id); err == nil && kept.passed && l.user.service.redeliverable(kept, now) {
				// A pad paired again has no row saying it is still on its way.
				if !found && m.pk != 0 {
					problem, err := l.user.service.words.problem(m.id)
					if err != nil {
						return err
					}
					if err := l.chat.db.Exec(`INSERT INTO landing (pk, owner_message, trying_since, problem) VALUES (?, ?, ?, ?)
						ON CONFLICT(pk) DO NOTHING`, m.pk, m.id, kept.since, problem); err != nil {
						return err
					}
					l.wordsWritten = 0
				}
				continue
			}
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
		a.tried, a.binding = tried, m.binding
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
			tried[m.id] = true
			problem := notTakenYet
			if l.user != nil && l.user.service.words != nil {
				w := l.user.service.words
				if err := w.trying(m.id, since); err != nil {
					return err
				}
				if why, _ := result.(string); status == statusNotYet && why != "" {
					if err := w.why(m.id, why); err != nil {
						return err
					}
				}
				if problem, err = w.problem(m.id); err != nil {
					return err
				}
			}
			if m.pk != 0 {
				err = l.chat.db.Exec(`INSERT INTO landing (pk, owner_message, trying_since, problem) VALUES (?, ?, ?, ?)
				ON CONFLICT(pk) DO UPDATE SET trying_since = excluded.trying_since, problem = excluded.problem`,
					m.pk, m.id, since, problem)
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
		col("option", "''"), "ifnull(" + col("resends", "''") + ", '')", col("speaker", "NULL"), col("revises", "''"), col("was", "''"), col("withdrawn", "0"), col("binding", "''")}, ", ") + " FROM owner_message ORDER BY pk"
	var out []ownerWord
	for r := range l.device.db.Rows(query) {
		if err := r.Err(); err != nil {
			return nil, err
		}
		m := ownerWord{pk: r.Int64(0), id: r.Text(1), thread: r.Text(2), text: r.Text(3), spoken: r.Int64(4) != 0, writtenAt: r.Int64(5),
			pictures: r.Text(6), about: r.Text(7), aboutName: r.Text(8), topic: r.Text(9), askHash: r.Text(10), option: r.Text(11), resends: r.Text(12)}
		m.revises, m.was, m.withdrawn, m.binding = r.Text(14), r.Text(15), r.Int64(16) != 0, r.Text(17)
		if !r.IsNull(13) {
			on := r.Int64(13) != 0
			m.speaker = &on
		}
		out = append(out, m)
	}
	return out, nil
}

// answerChecks takes up each Check status tap (message_check) this
// session has not answered (message_checked). The answer is written when T3
// has given one; the exchange does not wait for it. The caller holds l.mu.
func (l *session) answerChecks() error {
	if l.user == nil || l.user.service.words == nil || !l.hasTable(l.device, "message_check") {
		return nil
	}
	answered := map[string]int64{}
	for r := range l.chat.db.Rows("SELECT owner_message, asked_at FROM message_checked") {
		if err := r.Err(); err != nil {
			return err
		}
		answered[r.Text(0)] = r.Int64(1)
	}
	for r := range l.device.db.Rows("SELECT owner_message, asked_at FROM message_check") {
		if err := r.Err(); err != nil {
			return err
		}
		id, asked := r.Text(0), r.Int64(1)
		if answered[id] == asked || l.checking[id] == asked {
			continue
		}
		if l.checking == nil {
			l.checking = map[string]int64{}
		}
		l.checking[id] = asked
		go l.answerCheck(id, asked)
	}
	return nil
}

func (l *session) answerCheck(id string, asked int64) {
	s := l.user.service
	s.submission.Lock()
	reason := s.check(context.Background(), s.newT3Client(), id)
	s.submission.Unlock()
	log.Printf("device %s submission %s checked: %s", l.user.dev.ID, digest(id), cmp.Or(reason, "settled"))
	s.shareOwnerWords()
	if !l.lockOpen(&l.mu) {
		return
	}
	defer l.mu.Unlock()
	if err := l.chat.db.Exec(`INSERT INTO message_checked (owner_message, asked_at, reason) VALUES (?, ?, ?)
		ON CONFLICT(owner_message) DO UPDATE SET asked_at=excluded.asked_at, reason=excluded.reason`, id, asked, reason); err != nil {
		s.storageProblem()
	}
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

// defaultPadAbsence is how long a device may be silent before its waiting
// words are held.
const defaultPadAbsence = 2 * time.Second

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
	absence := l.user.service.padAbsence
	if absence == 0 {
		absence = defaultPadAbsence
	}
	l.forwardTimer = time.AfterFunc(absence, func() {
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
		if err := s.words.hold(l.deviceID(), s.config.Connection.PairedAt); err != nil {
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
