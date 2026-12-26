// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"log"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/marcelocantos/jevons/internal/voice"
	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// Dictation evidence (the owner, 2026-12-25: "can we make sure that the logs
// capture enough information for us to data-mine my historical
// corrections?"). A pad writes, on each dictation's own row, what the
// recogniser wrote (raw) and what the dictation then left in the draft
// (composed), with the recogniser's model and the version of the tidying
// rules that ran (phrase.luau, TIDY), and names in dictation_message the
// dictations each message's words came from. The pad keeps the words 72
// hours and the service's copy of the pad's database is in memory, so the
// rows are copied here, to owner.db, as they arrive: one row a dictation
// and message, with the words that were sent beside them. A message sent
// with no change is kept too: it is the control a correction is read
// against.
//
// This is the owner's private text. It stays in owner.db on this Mac,
// which already holds every message they send (owner_words). Nothing reads
// it but a person or an agent asking this database: it is no part of the
// learned words (recognition.db), the voice brief, the log, or anything a
// speech provider is told. Words are kept dictationEvidenceKeep and then
// blanked; the row, with no words, stays until the table is over
// maxDictationEvidence rows.
const (
	dictationEvidenceKeep  = 30 * 24 * time.Hour
	maxDictationEvidence   = 20000
	maxDictationText       = 8000
	maxDictationTokens     = 16000
	dictationEvidencePrune = time.Hour
)

type dictationEvidence struct {
	mu     *sync.Mutex // owner.db's own (ownerWords.mu)
	db     *sqlpipe.Database
	pruned time.Time
}

type dictationRow struct {
	dictation, message          string
	ordinal, from, to           int64
	startedAt, sentAt           int64
	route, model                string
	cleanup, rawFinal           int64
	raw, composed, sent, tokens string
}

// dictationDigits is four digits together, or parted by single spaces or
// hyphens: a code, a PIN, a card or a phone number (chat.luau,
// correction_kept, has the same rule for the corrections a pad keeps).
var dictationDigits = regexp.MustCompile(`\d[ -]?\d[ -]?\d[ -]?\d`)

// dictationWithheld is why a row's words are not kept, or "" when they
// are. The same shapes a pad refuses to keep as a correction (an address,
// code, a run of digits), and anything that looks like a credential
// (voice.MaskSecrets). The row is kept without its words, so the counts
// still add up.
func dictationWithheld(texts ...string) string {
	for _, s := range texts {
		if len(s) > maxDictationText {
			return "long"
		}
		if !utf8.ValidString(s) || strings.ContainsAny(s, "@`") || dictationDigits.MatchString(s) || voice.MaskSecrets(s) != s {
			return "sensitive"
		}
	}
	return ""
}

// holdsWords is whether the words of part stand in text, whole and in
// order ("of" is not in "off").
func holdsWords(text, part string) bool {
	in, want := strings.Fields(text), strings.Fields(part)
	for i := 0; i+len(want) <= len(in); i++ {
		same := true
		for j, w := range want {
			if in[i+j] != w {
				same = false
				break
			}
		}
		if same {
			return true
		}
	}
	return false
}

// keep writes the rows a device has said, each once: a dictation's words
// for a message never change after the message is written.
func (e *dictationEvidence) keep(device string, rows []dictationRow) error {
	if len(rows) == 0 {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return inTx(e.db, func(tx *sqlpipe.Tx) error {
		for _, r := range rows {
			if r.sent == "" {
				// A new wording of an earlier message is in owner_words alone.
				for row := range tx.Rows(`SELECT text FROM owner_words WHERE id = ?`, r.message) {
					if err := row.Err(); err != nil {
						return err
					}
					r.sent = row.Text(0)
				}
			}
			withheld := dictationWithheld(r.raw, r.composed, r.sent)
			if len(r.tokens) > maxDictationTokens {
				r.tokens = ""
			}
			// The words this dictation left (what it heard, when what it left
			// was not kept) are not in what was sent.
			left := strings.TrimSpace(r.composed)
			if left == "" {
				left = strings.TrimSpace(r.raw)
			}
			changed := 0
			if !holdsWords(r.sent, left) {
				changed = 1
			}
			if withheld != "" {
				r.raw, r.composed, r.sent, r.tokens = "", "", "", ""
			}
			if err := tx.Exec(`INSERT INTO dictation_evidence (device_id, dictation_id, message_id, ordinal, span_from, span_to,
 started_at, sent_at, route, model, cleanup, raw_final, changed, raw, composed, sent, tokens, withheld)
 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
 ON CONFLICT(device_id, dictation_id, message_id) DO NOTHING`,
				device, r.dictation, r.message, r.ordinal, r.from, r.to, r.startedAt, r.sentAt, r.route, r.model,
				r.cleanup, r.rawFinal, changed, r.raw, r.composed, r.sent, r.tokens, withheld); err != nil {
				return err
			}
		}
		return nil
	})
}

// prune blanks the words of rows older than dictationEvidenceKeep and
// drops the oldest rows over maxDictationEvidence, at most once in
// dictationEvidencePrune.
func (e *dictationEvidence) prune(now time.Time) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.pruned.IsZero() && now.Sub(e.pruned) < dictationEvidencePrune && !now.Before(e.pruned) {
		return nil
	}
	e.pruned = now
	return inTx(e.db, func(tx *sqlpipe.Tx) error {
		if err := tx.Exec(`UPDATE dictation_evidence SET raw = '', composed = '', sent = '', tokens = '', withheld = 'expired'
 WHERE withheld = '' AND sent_at < ?`, now.Add(-dictationEvidenceKeep).UnixMilli()); err != nil {
			return err
		}
		return tx.Exec(`DELETE FROM dictation_evidence WHERE pk <= (SELECT max(pk) FROM dictation_evidence) - ?`, maxDictationEvidence)
	})
}

// takeDictationEvidence copies the rows this pad has written since the
// last read into owner.db. Never logs a word of them.
func (l *session) takeDictationEvidence() error {
	e := l.user.service.evidence
	if e == nil {
		return nil
	}
	now := time.Now()
	if err := e.prune(now); err != nil {
		return err
	}
	if l.device == nil || !l.hasDeviceColumns("dictation_message", "pk", "dictation_id", "message_id", "ordinal", "span_from", "span_to", "at") ||
		!l.hasDeviceColumns("dictation", "id", "started_at", "route", "raw", "raw_final", "composed", "model", "cleanup", "tokens") {
		return nil
	}
	sent := "''"
	if l.hasDeviceColumns("owner_message", "id", "text") {
		sent = "ifnull((SELECT o.text FROM owner_message o WHERE o.id = m.message_id), '')"
	}
	var rows []dictationRow
	seen := l.evidenceSeen
	for row := range l.device.db.Rows(`SELECT m.pk, m.dictation_id, m.message_id, m.ordinal, m.span_from, m.span_to, m.at,
 d.started_at, ifnull(d.route, ''), ifnull(d.model, ''), ifnull(d.cleanup, 0), ifnull(d.raw_final, 0),
 ifnull(d.raw, ''), ifnull(d.composed, ''), ifnull(d.tokens, ''), `+sent+`
 FROM dictation_message m JOIN dictation d ON d.id = m.dictation_id WHERE m.pk > ? ORDER BY m.pk`, seen) {
		if err := row.Err(); err != nil {
			return err
		}
		seen = row.Int64(0)
		r := dictationRow{
			dictation: row.Text(1), message: row.Text(2), ordinal: row.Int64(3), from: row.Int64(4), to: row.Int64(5),
			sentAt: row.Int64(6), startedAt: row.Int64(7), route: row.Text(8), model: row.Text(9), cleanup: row.Int64(10),
			rawFinal: row.Int64(11), raw: row.Text(12), composed: row.Text(13), tokens: row.Text(14), sent: row.Text(15),
		}
		if r.dictation == "" || r.message == "" || len(r.dictation) > 128 || len(r.message) > 128 || len(r.route) > 16 || len(r.model) > 64 {
			continue
		}
		if r.raw == "" && r.composed == "" {
			// Its words have already left the pad: there is nothing to keep.
			continue
		}
		// A device clock set ahead would keep the words past their time.
		if ms := now.UnixMilli(); r.sentAt > ms {
			r.sentAt = ms
		}
		rows = append(rows, r)
	}
	if err := e.keep(l.user.dev.ID, rows); err != nil {
		return err
	}
	if len(rows) != 0 {
		log.Printf("dictation evidence: kept %d from device %s", len(rows), l.user.dev.ID)
	}
	l.evidenceSeen = seen
	return nil
}
