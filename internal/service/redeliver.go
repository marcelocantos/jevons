// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"cmp"
	"context"
	"log"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
)

// A message of the owner's the Mac holds is a fact until T3 has it: there is
// no state it rests in with no way out (docs/sqlpipe-model.md, "Sending").
// T3 takes a clientRequestId once per sign-in and keeps the receipt, so a
// text sent again under the same name can never land twice. The service
// therefore sends it again by itself, whether or not the pad is there, until
// T3 answers: taken, or refused with a reason. Anything it cannot send again
// (a picture, a new wording, a sign-in since the first try, or a message too
// old to go out unasked) is answered by the owner's Check status, which
// ends in the thread, in Send again, or in the reason it is still unknown.

const (
	// deliverWithin is how long a message goes out by itself. After it, only
	// Check status sends it.
	deliverWithin = 6 * time.Hour
	// deliverEvery is how often the service looks at what T3 does not have.
	deliverEvery = 5 * time.Second
	// liveFirst leaves a message just received to the exchange that brought it.
	liveFirst = 15 * time.Second
)

const (
	notInConversation = "It isn't in the conversation."
	stillTrying       = "T3 isn't answering. The Mac keeps trying."
	cannotRead        = "T3 isn't answering, so it couldn't be checked."
)

// keyed says whether sending m again can only ever give one copy.
func (s *Server) keyed(m ownerWord) bool {
	return m.thread == s.config.Thread && m.what.T3 == "" && !m.replaced && !m.withdrawn && m.pictures == "" && m.topic == "" && m.revises == "" &&
		(m.attempted == 0 || m.attempted >= s.config.Connection.PairedAt.UnixMilli())
}

// redeliverable says whether m still goes out by itself: keyed, recent, and
// either already tried or received while it was fresh (words that reached
// the Mac late are the owner's to send again).
func (s *Server) redeliverable(m ownerWord, now time.Time) bool {
	return s.keyed(m) && now.Sub(time.UnixMilli(m.accepted)) < deliverWithin &&
		(m.attempted > 0 || time.UnixMilli(m.accepted).Sub(time.UnixMilli(m.writtenAt)).Abs() < forwardLimit)
}

func (s *Server) watchDelivery(ctx context.Context) {
	tick := time.NewTicker(deliverEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.deliverPending(ctx, time.Now())
		}
	}
}

// deliverPending sends what T3 does not have, in the order the owner wrote
// it. No message waits on another: one T3 keeps failing on is tried after
// the rest, and the lock is not held while T3 has it.
func (s *Server) deliverPending(ctx context.Context, now time.Time) {
	if s.words.unavailable {
		return
	}
	var ids []string
	s.words.mu.Lock()
	for r := range s.ownerDB.Rows(`SELECT id FROM owner_words WHERE thread_id=? AND t3_message_id='' AND replaced=0 AND withdrawn=0
 AND pictures='' AND topic_id='' AND revises='' AND refused IN ('', ?) AND accepted_at>? AND accepted_at<=? ORDER BY passed,pk`,
		s.config.Thread, unconfirmedMessage, now.Add(-deliverWithin).UnixMilli(), now.Add(-liveFirst).UnixMilli()) {
		if r.Err() != nil {
			s.words.mu.Unlock()
			s.storageProblem()
			return
		}
		ids = append(ids, r.Text(0))
	}
	s.words.mu.Unlock()
	if len(ids) == 0 {
		return
	}
	client := s.newT3Client()
	changed := false
	for _, id := range ids {
		s.submission.Lock()
		m, err := s.words.read(id)
		if err != nil {
			s.submission.Unlock()
			s.storageProblem()
			return
		}
		// Settled since the query, or waiting out its backoff.
		wait, waiting := s.redeliver[id]
		if !s.redeliverable(m, now) || waiting && now.Before(wait.at) {
			s.submission.Unlock()
			continue
		}
		s.deliver(ctx, client, m, m.passed)
		s.submission.Unlock()
		changed = true
		if ctx.Err() != nil {
			break
		}
	}
	if changed {
		s.shareOwnerWords()
	}
}

// sendEarlier tries, once each and in order, what was written before m and
// is still holding its place. The caller holds s.submission.
func (s *Server) sendEarlier(ctx context.Context, client *conversation.Client, m ownerWord, tried map[string]bool) {
	var ids []string
	s.words.mu.Lock()
	for r := range s.ownerDB.Rows(`SELECT id FROM owner_words WHERE thread_id=? AND t3_message_id='' AND refused IN ('', ?) AND passed=0
 AND pk<(SELECT pk FROM owner_words WHERE id=?) ORDER BY pk`, m.thread, unconfirmedMessage, m.id) {
		if r.Err() != nil {
			break
		}
		ids = append(ids, r.Text(0))
	}
	s.words.mu.Unlock()
	for _, id := range ids {
		earlier, err := s.words.read(id)
		if err != nil {
			s.storageProblem()
			return
		}
		if tried[id] || !s.redeliverable(earlier, time.Now()) {
			continue
		}
		// T3 is not answering it: the rest would only make m wait longer.
		if s.deliver(ctx, client, earlier, false) != "" {
			return
		}
	}
}

// deliver sends a keyed message and writes what came of it. It answers
// why it is still not known, or "". The caller holds s.submission; aside
// lets it go while T3 has the message, for one that must hold up no other
// (the name it goes by lets it land only once).
func (s *Server) deliver(ctx context.Context, client *conversation.Client, m ownerWord, aside bool) string {
	if !s.keyed(m) {
		return notInConversation
	}
	var device, name, about, aboutName string
	var spoken bool
	var speaker *bool
	s.words.mu.Lock()
	for r := range s.ownerDB.Rows("SELECT device_id,device_name,spoken,speaker,about,about_name FROM owner_words WHERE id=?", m.id) {
		if r.Err() != nil {
			break
		}
		device, name, spoken, about, aboutName = r.Text(0), r.Text(1), r.Int64(2) != 0, r.Text(4), r.Text(5)
		if !r.IsNull(3) {
			on := r.Int64(3) != 0
			speaker = &on
		}
	}
	s.words.mu.Unlock()
	if device == "" {
		s.storageProblem()
		return cannotRead
	}
	// A try whose answer was lost may be there already.
	if m.attempted > 0 {
		if aside {
			s.submission.Unlock()
		}
		t3, err := s.prove(ctx, client, m)
		if aside {
			s.submission.Lock()
			if current, why := s.resumeDelivery(m.id, t3); !current {
				return why
			}
		}
		switch {
		case t3 != "":
			if _, err := s.record(m.id, landing{T3: t3}); err != nil {
				s.storageProblem()
				return cannotRead
			}
			delete(s.redeliver, m.id)
			return ""
		case err != nil:
			return s.stillWaiting(device, m, "history unreadable", "")
		}
	}
	if m.resends != "" {
		prior, err := s.words.priorReceipt(m.resends)
		if err != nil {
			s.storageProblem()
			return cannotRead
		}
		if prior.T3 != "" {
			if _, err := s.record(m.id, prior); err != nil {
				s.storageProblem()
				return cannotRead
			}
			delete(s.redeliver, m.id)
			return ""
		}
	}
	if err := s.words.change(m.id, "UPDATE owner_words SET attempted_at=? WHERE id=?", time.Now().UnixMilli(), m.id); err != nil {
		return cannotRead
	}
	call, cancel := context.WithTimeout(ctx, s.submissionTimeout())
	defer cancel()
	body := padMessageWith(headerMarker(spoken, speaker), name, about, aboutName, m.text, messageRef(device, m.id), s.drawingTags(m.id, about))
	if aside {
		s.submission.Unlock()
	}
	result, err := client.Send(call, m.thread, m.request, body)
	if aside {
		s.submission.Lock()
	}
	refused, why := t3Refused(err)
	s.t3.observe(err == nil || refused, sendErrClass(err), time.Now())
	if aside {
		if current, why := s.resumeDelivery(m.id, result.MessageID); !current {
			return why
		}
	}
	switch {
	case err == nil:
		what, err := s.record(m.id, landing{T3: result.MessageID})
		if err == nil && what.T3 == result.MessageID {
			err = s.words.passedOver(m.id)
			if err == nil {
				log.Printf("device %s submission %s landed on a later try", device, digest(m.id))
			}
		}
		if err != nil {
			s.storageProblem()
			return cannotRead
		}
	case refused:
		// A refusal of a second try says nothing of the first.
		if t3, _ := s.prove(ctx, client, m); t3 != "" {
			if _, err := s.record(m.id, landing{T3: t3}); err != nil {
				s.storageProblem()
			}
			break
		}
		log.Printf("device %s submission %s refused (%s)", device, digest(m.id), sendErrClass(err))
		if err := s.words.settle(m.id, landing{Refused: why}); err != nil {
			s.storageProblem()
		}
	default:
		return s.stillWaiting(device, m, sendErrClass(err), waitingWhy(err))
	}
	delete(s.redeliver, m.id)
	return ""
}

// A result recorded after the lock is released must be checked against a fresh
// read. A late receipt is evidence about T3 even when the submission is final.
func (s *Server) resumeDelivery(id, t3 string) (current bool, why string) {
	m, err := s.words.read(id)
	if err != nil {
		delete(s.redeliver, id)
		s.storageProblem()
		return false, cannotRead
	}
	if t3 != "" && t3 == m.what.T3 && !m.withdrawn && !m.replaced ||
		s.keyed(m) && (t3 != "" || m.what.Refused == "" || m.what.Refused == unconfirmedMessage) {
		return true, ""
	}
	delete(s.redeliver, id)
	if t3 != "" {
		if _, err := s.record(id, landing{T3: t3}); err != nil {
			log.Printf("submission %s: could not save T3 receipt %s", digest(id), t3)
			s.storageProblem()
			return false, cannotRead
		}
	}
	return false, ""
}

// A Send again can reuse a receipt from any of the attempts it replaces.
func (w *ownerWords) priorReceipt(id string) (landing, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for r := range w.db.Rows(`WITH RECURSIVE prior(id) AS (
 SELECT ? UNION SELECT m.resends FROM owner_words AS m JOIN prior AS p ON m.id=p.id WHERE m.resends!=''
 )
 SELECT m.t3_message_id, m.late_t3_message_id, m.landed_at
 FROM owner_words AS m JOIN prior AS p ON m.id=p.id
 WHERE m.t3_message_id!='' OR m.late_t3_message_id!=''
 ORDER BY m.pk DESC LIMIT 1`, id) {
		if err := r.Err(); err != nil {
			return landing{}, err
		}
		return landing{T3: cmp.Or(r.Text(0), r.Text(1)), At: r.Int64(2)}, nil
	}
	return landing{}, nil
}

// stillWaiting paces the next try of a message T3 has not answered for, and
// puts an earlier "couldn't confirm" back on its way.
func (s *Server) stillWaiting(device string, m ownerWord, class, why string) string {
	next := s.redeliver[m.id].after()
	s.redeliver[m.id] = next
	if loggedTry(next.tries) {
		log.Printf("device %s submission %s not taken yet: try %d since %s, %s", device, digest(m.id), next.tries, next.since.Format(time.TimeOnly), class)
	}
	if err := s.words.change(m.id, `UPDATE owner_words SET refused='',trying_since=CASE WHEN trying_since=0 THEN ? ELSE trying_since END
 ,waiting_why=coalesce(nullif(?,''),waiting_why) WHERE id=? AND t3_message_id='' AND replaced=0 AND withdrawn=0`, next.since.UnixMilli(), why, m.id); err != nil {
		return cannotRead
	}
	return stillTrying
}

// check answers the owner's Check status: the message ends in the thread, in
// a refusal with Send again, or stays unknown for the reason returned. The
// caller holds s.submission.
func (s *Server) check(ctx context.Context, client *conversation.Client, id string) string {
	m, err := s.words.read(id)
	if err != nil {
		return "The Mac doesn't have this message."
	}
	if m.what.T3 != "" || m.replaced || m.withdrawn || m.what.Refused != "" && m.what.Refused != unconfirmedMessage && m.what.Refused != unconfirmedPicture {
		return ""
	}
	// The tap is the owner asking for it now, however old it is.
	if s.keyed(m) {
		return s.deliver(ctx, client, m, false)
	}
	t3, err := s.prove(ctx, client, m)
	switch {
	case t3 != "":
		if _, err := s.record(m.id, landing{T3: t3}); err != nil {
			s.storageProblem()
			return cannotRead
		}
	case err != nil:
		return cannotRead
	default:
		if err := s.words.settle(id, landing{Refused: notInConversation}); err != nil {
			s.storageProblem()
			return cannotRead
		}
	}
	return ""
}
