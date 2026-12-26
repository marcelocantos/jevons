// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"strings"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

func (s *Server) storageProblem() {
	log.Print("owner storage unavailable")
	s.words.troubled.Store(true)
	if s.topics == nil {
		return
	}
	n := NoticeChange{Source: "jevons", Key: "storage", Title: "Check service storage", Severity: "critical", Kind: noticeState, Body: "Messages and settings may not be saved. Restore the owner database before sending again."}
	id := "notice:jevons/storage"
	if err := s.topics.replaceContext(id, false, map[string]contextTopic{id: toolTopic(n, time.Now().UnixMilli())}); err != nil {
		log.Print("storage notice could not be saved")
	}
	if !s.words.unavailable {
		go s.shareTopics()
	}
}

// The store took a write again, so the notice is no longer true.
func (s *Server) storageWorks() {
	if err := s.topics.replaceContext("notice:jevons/storage", false, nil); err != nil {
		log.Print("storage notice could not be cleared")
	}
	s.shareTopics()
}

// The immutable fields on the row, never the current pairing, identify a
// submission. Its row number orders it against every other pad in this thread.
func (w *ownerWords) read(id string) (ownerWord, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for r := range w.db.Rows(`SELECT m.thread_id,m.text,m.pictures,m.revises,m.was,m.topic_id,m.ask_hash,m.option,
 m.resends,m.written_at,m.accepted_at,m.attempted_at,m.request_id,m.uploads,m.t3_message_id,m.landed_at,m.refused,
 m.replaced,m.withdrawn, EXISTS(SELECT 1 FROM owner_words AS earlier
 WHERE earlier.id=m.revises AND earlier.replaced=0 AND earlier.withdrawn=0
 AND earlier.t3_message_id='' AND earlier.refused=''),m.passed,m.trying_since,m.binding,m.late_t3_message_id
 FROM owner_words AS m WHERE m.id=?`, id) {
		if err := r.Err(); err != nil {
			return ownerWord{}, err
		}
		return ownerWord{id: id, thread: r.Text(0), text: r.Text(1), pictures: r.Text(2), revises: r.Text(3), was: r.Text(4), topic: r.Text(5), askHash: r.Text(6), option: r.Text(7), resends: r.Text(8), writtenAt: r.Int64(9), accepted: r.Int64(10), attempted: r.Int64(11), request: r.Text(12), uploads: r.Text(13), what: landing{T3: r.Text(14), At: r.Int64(15), Refused: r.Text(16)}, replaced: r.Int64(17) != 0, withdrawn: r.Int64(18) != 0, awaited: r.Int64(19) != 0, passed: r.Int64(20) != 0, since: r.Int64(21), binding: r.Text(22), lateT3: r.Text(23)}, nil
	}
	return ownerWord{}, errors.New("submission missing")
}

func (m ownerWord) receipt(id string) receipt {
	return receipt{ID: id, Body: m.text, Was: m.was, EditOf: m.revises, Pictures: pictureRefs(m.pictures)}
}

// record keeps the receipt and returns the submission's current outcome.
func (s *Server) record(id string, accepted landing) (landing, error) {
	if accepted.T3 == "" {
		return landing{}, errors.New("missing receipt")
	}
	if accepted.At == 0 {
		accepted.At = time.Now().UnixMilli()
	}
	// The row can change during a T3 call, even if the caller holds submission.
	// Check its current state in the same write that records the receipt.
	if err := s.words.change(id, `UPDATE owner_words SET
 late_t3_message_id=CASE WHEN replaced!=0 OR withdrawn!=0 OR t3_message_id!='' THEN ?1 ELSE late_t3_message_id END,
 t3_message_id=CASE WHEN replaced=0 AND withdrawn=0 AND t3_message_id='' THEN ?1 ELSE t3_message_id END,
 landed_at=CASE WHEN replaced=0 AND withdrawn=0 AND t3_message_id='' THEN ?2 ELSE landed_at END,
 refused=CASE WHEN replaced=0 AND withdrawn=0 AND t3_message_id='' THEN '' ELSE refused END,
 trying_since=CASE WHEN replaced=0 AND withdrawn=0 AND t3_message_id='' THEN 0 ELSE trying_since END
 WHERE id=?3 AND t3_message_id!=?1 AND late_t3_message_id!=?1`, accepted.T3, accepted.At, id); err != nil {
		return landing{}, err
	}
	kept, err := s.words.read(id)
	if err != nil {
		return landing{}, err
	}
	// The transcript tells what T3 received. A withdrawal or replacement
	// can close the submission while its words still reach the agent.
	s.history.Lock()
	s.keepReceipt(accepted.T3, kept)
	s.history.Unlock()
	if kept.lateT3 == accepted.T3 && kept.uploads != "" && kept.thread == s.config.Thread {
		i := pictureIntent{ID: id, T3: accepted.T3, At: time.UnixMilli(kept.writtenAt)}
		if err := i.name(pictureRefs(kept.pictures)); err != nil {
			return landing{}, err
		}
		s.pictures.mu.Lock()
		s.pictures.claim(i)
		s.pictures.mu.Unlock()
	}
	return kept.what, nil
}

func (s *Server) restoreSubmissions() error {
	for r := range s.ownerDB.Rows(`SELECT t3_message_id,late_t3_message_id,text,was,revises,pictures,thread_id
 FROM owner_words WHERE t3_message_id!='' OR late_t3_message_id!='' ORDER BY pk`) {
		if err := r.Err(); err != nil {
			return err
		}
		m := ownerWord{text: r.Text(2), was: r.Text(3), revises: r.Text(4), pictures: r.Text(5), thread: r.Text(6)}
		for _, id := range [...]string{r.Text(0), r.Text(1)} {
			if id != "" {
				s.keepReceipt(id, m)
			}
		}
	}
	return s.restoreDetails()
}

func (m ownerWord) matches(item conversation.Item) bool {
	if messageRequest(item) == m.request && m.request != "" {
		return true
	}
	var intent pictureIntent
	if m.uploads == "" || json.Unmarshal([]byte(m.uploads), &intent.Uploads) != nil {
		return false
	}
	return pictureLanded(item, intent)
}

// A read can prove delivery, never authorise it. In particular, a running
// turn can hide already accepted input. Only another explicit choice can
// replace an unconfirmed message.
func (l *session) prove(m ownerWord) (id string, err error) {
	if !l.user.service.padThreadAllowed(m.thread, m.binding) {
		return "", errors.New("conversation changed")
	}
	l.withT3(func(client *conversation.Client) {
		id, err = l.user.service.prove(context.Background(), client, m)
	})
	return
}

const defaultSubmissionTimeout = 12 * time.Second

func (s *Server) submissionTimeout() time.Duration {
	return cmp.Or(time.Duration(s.submissionCallLimit.Load()), defaultSubmissionTimeout)
}

// prove looks for m in the conversation. No error and no id means the whole
// of the time it could be in was read and it is not there.
func (s *Server) prove(parent context.Context, client *conversation.Client, m ownerWord) (string, error) {
	ctx, cancel := context.WithTimeout(parent, s.submissionTimeout())
	defer cancel()
	var before *int
	for {
		if !s.padThreadAllowed(m.thread, m.binding) {
			return "", conversation.ErrThreadUnavailable
		}
		page, err := client.ReadMessageIDs(ctx, m.thread, before)
		if err != nil {
			return "", err
		}
		for _, item := range page.Items {
			if m.matches(item) {
				return item.MessageID, nil
			}
		}
		// T3's clock is this Mac's; the margin is for an upgraded row, which
		// has only its pad's. Nothing older can be this message, and a long
		// conversation cannot be read whole within the limit.
		if page.EarlierPosition == nil || len(page.Items) > 0 && !page.Items[0].UpdatedAt.IsZero() &&
			page.Items[0].UpdatedAt.Before(time.UnixMilli(m.accepted).Add(-forwardLimit)) {
			return "", nil
		}
		if len(page.Items) == 0 || before != nil && *page.EarlierPosition >= *before {
			return "", errors.New("incomplete conversation")
		}
		before = page.EarlierPosition
	}
}

func (s *Server) observeSubmissions(page conversation.Page) {
	if s.words.unavailable {
		return
	}
	var found []ownerWord
	var ids []string
	s.words.mu.Lock()
	for r := range s.ownerDB.Rows(`SELECT id FROM owner_words WHERE thread_id=? AND t3_message_id='' AND late_t3_message_id='' AND attempted_at>0 AND topic_id=''`, page.Thread.ThreadID) {
		if r.Err() != nil {
			s.words.mu.Unlock()
			s.storageProblem()
			return
		}
		ids = append(ids, r.Text(0))
	}
	s.words.mu.Unlock()
	for _, id := range ids {
		m, err := s.words.read(id)
		if err != nil {
			s.storageProblem()
			return
		}
		for _, i := range page.Items {
			if m.matches(i) {
				m.what.T3 = i.MessageID
				found = append(found, m)
				break
			}
		}
	}
	for _, m := range found {
		if _, err := s.record(m.id, m.what); err != nil {
			s.storageProblem()
			return
		}
	}
	if len(found) > 0 {
		s.shareOwnerWords()
	}
}

func (s *Server) saveQuestion(c answer) error {
	if c.Message == "" {
		return (journal{s.answersPath()}).appendLimited(c, journalRecordMax-maxMessageBytes)
	}
	if len(encoded(c)) > journalRecordMax-maxMessageBytes {
		return errJournalTooLarge
	}
	meta := answer{questionID: c.questionID, Badge: c.Badge, Question: c.Question, Aliases: c.Aliases, Correction: c.Correction}
	return s.words.change(c.Message, "UPDATE owner_words SET question=?,attempted_at=?,refused='' WHERE id=?", encoded(meta), time.Now().UnixMilli(), c.Message)
}

func (s *Server) restoreDetails() error {
	for r := range s.ownerDB.Rows(`SELECT id,question,device_id,device_name,option,text,speaker,written_at,t3_message_id,refused,wire_text,uploads,pictures,late_t3_message_id
 FROM owner_words WHERE thread_id=? AND (question!='' OR wire_text!='') ORDER BY pk`, s.config.Thread) {
		if err := r.Err(); err != nil {
			return err
		}
		if r.Text(1) != "" {
			var c answer
			if err := json.Unmarshal([]byte(r.Text(1)), &c); err != nil {
				return err
			}
			c.Message, c.Device, c.Name, c.Option, c.Body = r.Text(0), r.Text(2), r.Text(3), r.Text(4), r.Text(5)
			if !r.IsNull(6) {
				on := r.Int64(6) != 0
				c.Speaker = &on
			}
			c.RecordedAt = time.UnixMilli(r.Int64(7))
			c.ID, c.Refused = r.Text(8), r.Text(9)
			c.Settled = c.ID != ""
			if c.Refused == unconfirmedAnswer || c.Refused == unconfirmedMessage {
				c.Refused = ""
			}
			s.answers.put(c)
		} else {
			body := r.Text(5)
			i := pictureIntent{ID: r.Text(0), Text: r.Text(10), T3: cmp.Or(r.Text(8), r.Text(13)), At: time.UnixMilli(r.Int64(7)), Body: &body}
			if err := i.name(pictureRefs(r.Text(12))); err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(r.Text(11)), &i.Uploads); err != nil {
				return err
			}
			s.pictureSlots[i.ID] = &pictureSlot{intent: i}
			if i.T3 != "" {
				s.pictures.claim(i)
			}
		}
	}
	return nil
}

// Pre-submission releases kept results in chat masters and journals.
// Import once per conversation. A crash before the marker repeats only
// idempotent inserts and upgrades a refusal only on positive evidence.
func (s *Server) convertSubmissions() error {
	if s.words.unavailable {
		return nil
	}
	db := s.ownerDB
	for r := range db.Rows("SELECT 1 FROM owner_import WHERE thread_id=?", s.config.Thread) {
		if err := r.Err(); err != nil {
			return err
		}
		return nil
	}
	old, err := openLandings(s.registry.Root)
	if err != nil {
		return err
	}
	for id, what := range old.known {
		if !s.words.has(id) {
			sent := s.byID[what.T3]
			if err := s.words.keep(Device{}, []ownerWord{{id: id, thread: s.config.Thread, text: sent.Body, pictures: strings.Join(sent.Pictures, "\n"), was: sent.Was, revises: sent.EditOf, writtenAt: what.At, what: what, replaced: true}}); err != nil {
				return err
			}
		} else if what.T3 != "" || what.Refused != "" {
			if err := db.Exec("UPDATE owner_words SET t3_message_id=?,landed_at=?,refused=?,trying_since=0 WHERE id=? AND t3_message_id='' AND (refused='' OR ?!='')", what.T3, what.At, what.Refused, id, what.T3); err != nil {
				return err
			}
		}
	}
	// The previous service could stop after appending a receipt and before
	// publishing a landing. Check its independent device/key digest too.
	for key, sent := range s.receipts {
		device, id, ok := strings.Cut(strings.TrimPrefix(messageKey(sent.ID), "jevons-pad-"), "-")
		if !ok || id == "" || device == "" || digest(device+"\x00"+id) != key {
			continue
		}
		what := landing{T3: sent.ID}
		if !s.words.has(id) {
			m := ownerWord{id: id, thread: s.config.Thread, text: sent.Body, pictures: strings.Join(sent.Pictures, "\n"), revises: sent.EditOf, was: sent.Was, what: what, replaced: true}
			if err := s.words.keep(Device{ID: device}, []ownerWord{m}); err != nil {
				return err
			}
		} else if err := s.words.settle(id, what); err != nil {
			return err
		}
	}
	for _, slot := range s.pictureSlots {
		i := slot.intent
		if !s.words.has(i.ID) {
			continue
		}
		if err := db.Exec("UPDATE owner_words SET uploads=?,wire_text=? WHERE id=? AND uploads=''", encoded(i.Uploads), i.Text, i.ID); err != nil {
			return err
		}
		if i.T3 != "" {
			if err := s.words.settle(i.ID, landing{T3: i.T3, At: i.At.UnixMilli()}); err != nil {
				return err
			}
		}
	}
	for _, slot := range s.answers.facts {
		c := slot.fact
		if c.Message == "" {
			continue
		}
		if !s.words.has(c.Message) {
			if err := s.words.keep(Device{ID: c.Device, Name: c.Name}, []ownerWord{{id: c.Message, thread: s.config.Thread, text: c.Body, topic: c.Topic, askHash: c.token(), option: c.Option, writtenAt: c.RecordedAt.UnixMilli()}}); err != nil {
				return err
			}
		}
		if err := s.saveQuestion(c); err != nil {
			return err
		}
		if c.ID != "" || c.Refused != "" {
			if err := s.words.settle(c.Message, landing{T3: c.ID, Refused: c.Refused, At: c.RecordedAt.UnixMilli()}); err != nil {
				return err
			}
		}
	}
	return db.Exec("INSERT INTO owner_import(thread_id) VALUES(?)", s.config.Thread)
}

func (w *ownerWords) present() bool {
	if w.unavailable {
		return false
	}
	if w.original == nil {
		return true
	}
	fi, err := os.Stat(w.path)
	return err == nil && os.SameFile(w.original, fi)
}

func (s *Server) replaceAnswer(prior, next answer) error {
	w := s.words
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.present() {
		return errMissingOwner
	}
	meta := answer{questionID: next.questionID, Aliases: next.Aliases, Badge: next.Badge, Question: next.Question}
	err := inTx(w.db, func(tx *sqlpipe.Tx) error {
		if err := tx.Exec("UPDATE owner_words SET successor=?,replaced=1 WHERE id=? AND successor='' AND t3_message_id=''", next.Message, prior.Message); err != nil {
			return err
		}
		for r := range tx.Rows("SELECT successor FROM owner_words WHERE id=?", prior.Message) {
			if err := r.Err(); err != nil {
				return err
			}
			if r.Text(0) != next.Message {
				return errors.New("answer already replaced")
			}
		}
		return tx.Exec("UPDATE owner_words SET question=?,resends=?,attempted_at=? WHERE id=?", encoded(meta), prior.Message, time.Now().UnixMilli(), next.Message)
	})
	if err == nil {
		w.wrote()
	}
	return err
}

func (w *ownerWords) answerResult(c answer) error {
	if c.ID == "" {
		return w.settle(c.Message, landing{Refused: c.Refused})
	}
	return w.change(c.Message, `WITH RECURSIVE related(id) AS (
 SELECT ? UNION SELECT m.id FROM owner_words m JOIN related r ON m.successor=r.id
 ) UPDATE owner_words SET t3_message_id=?,landed_at=?,refused='',trying_since=0
 WHERE (id IN related OR (thread_id,topic_id,ask_hash,option,text) =
 (SELECT thread_id,topic_id,ask_hash,option,text FROM owner_words WHERE id=? AND topic_id!='' AND ask_hash!=''))
 AND t3_message_id='' AND withdrawn=0`, c.Message, c.ID, time.Now().UnixMilli(), c.Message)
}
