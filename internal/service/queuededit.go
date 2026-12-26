// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"log"
	"strings"

	"github.com/marcelocantos/jevons/internal/conversation"
)

// The owner's edit of a message still waiting in T3's queue changes the
// queued message itself, so the agent only ever reads the new words. Once a
// turn has taken the message up, the edit is an edit note (editnote.go).

// sentAs is the names (messageRef) the pad message that T3 knows as id went
// out under: none when id is not one of the owner's pad messages in this
// thread. A message sent again has a row, and a name, for each try.
func (s *Server) sentAs(id string) (refs []string, err error) {
	s.words.mu.Lock()
	defer s.words.mu.Unlock()
	for r := range s.ownerDB.Rows("SELECT device_id,id FROM owner_words WHERE thread_id=? AND (t3_message_id=? OR late_t3_message_id=?) AND revises=''", s.config.Thread, id, id) {
		if err := r.Err(); err != nil {
			return nil, err
		}
		refs = append(refs, messageRef(r.Text(0), r.Text(1)))
	}
	return refs, nil
}

// sentText is a pad message as T3 holds it, cut into the header padMessage
// wrote, the owner's words and the machine line.
func sentText(text string) (head, words, tags string, ok bool) {
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text)
	at := strings.LastIndex(text, "\n[")
	if at < 0 || !strings.HasPrefix(text, padMarker[:len(padMarker)-1]) {
		return "", "", "", false
	}
	head, words, ok = strings.Cut(text[:at], ": ")
	return head + ": ", words, text[at:], ok
}

func taggedWith(text string, refs []string) bool {
	_, _, tags, ok := sentText(text)
	for _, ref := range refs {
		if ok && strings.Contains(tags, machineLine("id", ref)) {
			return true
		}
	}
	return false
}

// editQueued puts words in place of was in the message id, if it is still
// queued. done: the thread has the new words. Neither done nor an error: no
// turn will read them from the message itself, so the edit note says them. An
// error: it cannot be told yet, so nothing is sent and the edit is tried
// again; making the same change twice leaves the same text.
func (s *Server) editQueued(ctx context.Context, client *conversation.Client, id, was, words string) (done bool, err error) {
	refs, err := s.sentAs(id)
	if err != nil || len(refs) == 0 {
		return false, err
	}
	thread := s.config.Thread
	was, words = escapeMachine(was), escapeMachine(words)
	// A call T3 refuses (the message left the queue) settles the question;
	// one it did not answer does not.
	unknown := func(err error) bool {
		refused, _ := t3Refused(err)
		if err != nil && refused {
			log.Printf("queued edit: T3 refused (%s)", sendErrClass(err))
		}
		return err != nil && !refused
	}
	queue, err := client.Queue(ctx, thread)
	if unknown(err) {
		return false, err
	}
	for _, q := range queue {
		if q.Truncated {
			// The name is on the last line, which the list has cut off.
			if q, err = readQueued(ctx, client, thread, q.QueuedRunID); unknown(err) {
				return false, err
			}
		}
		if q.Truncated || !taggedWith(q.Text, refs) {
			continue
		}
		head, have, tags, _ := sentText(q.Text)
		switch have {
		case words:
			return true, nil
		case was:
			err = client.EditQueued(ctx, thread, q.QueuedRunID, head+words+tags)
			if err == nil {
				return true, nil
			}
			if unknown(err) {
				return false, err
			}
		}
		break
	}
	// Not queued. An earlier try whose answer was lost may have changed it
	// before its turn began: the thread then has the new words already.
	page, err := client.Read(ctx, thread)
	if err != nil {
		return false, err
	}
	for _, item := range page.Items {
		if item.MessageID == id {
			_, have, _, ok := sentText(item.Text)
			return ok && have == words, nil
		}
	}
	return false, nil
}

func readQueued(ctx context.Context, client *conversation.Client, thread, run string) (conversation.Queued, error) {
	q, err := client.ReadQueued(ctx, thread, run)
	q.QueuedRunID = run
	return q, err
}

// keepReceipt is what writePage shows for the T3 message id, now that m has
// landed there. An edit made to the queued message itself lands as the
// message it edited: the same message with new words, not a revision of it.
// The caller holds s.history.
func (s *Server) keepReceipt(id string, m ownerWord) {
	byID := s.byID
	if m.thread != "" && m.thread != s.config.Thread {
		if s.specialistReceipts == nil {
			s.specialistReceipts = map[string]map[string]receipt{}
		}
		byID = s.specialistReceipts[m.thread]
		if byID == nil {
			byID = map[string]receipt{}
			s.specialistReceipts[m.thread] = byID
		}
	}
	if m.revises != id {
		byID[id] = m.receipt(id)
		return
	}
	kept := byID[id]
	kept.ID, kept.Body, kept.EditOf, kept.Was = id, m.text, "", ""
	byID[id] = kept
}
