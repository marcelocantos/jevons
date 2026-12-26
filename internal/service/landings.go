// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
)

// A read-only import of the last release's chat databases.
type landings struct {
	known map[string]landing
}

type landing struct {
	T3, Refused string
	At          int64
}

func openLandings(root string) (*landings, error) {
	all := &landings{known: map[string]landing{}}
	paths, err := filepath.Glob(filepath.Join(root, "chat-*.db"))
	if err != nil {
		return nil, err
	}
	for _, path := range paths {
		if err := all.read(path); err != nil {
			// One old pairing's file must not keep the owner's other
			// devices from the service.
			log.Printf("what became of the messages in %s is not known: %v", filepath.Base(path), err)
		}
	}
	return all, nil
}

func (a *landings) read(path string) error {
	p := &link{}
	var err error
	if p.db, err = openServiceDB(path, ""); err != nil {
		return err
	}
	defer p.close()
	for r := range p.db.Rows("SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'landing'") {
		if err := r.Err(); err != nil {
			return err
		}
		for r := range p.db.Rows("SELECT owner_message, t3_message_id, refused, landed_at FROM landing WHERE t3_message_id != '' OR refused != ''") {
			if err := r.Err(); err != nil {
				return err
			}
			if a.known[r.Text(0)].T3 == "" {
				a.known[r.Text(0)] = landing{T3: r.Text(1), Refused: r.Text(2), At: r.Int64(3)}
			}
		}
	}
	return nil
}

const changedMessage = "That message changed."
const closedSubmission = "This submission was withdrawn or replaced."

// send forwards one of the owner's messages, once whatever it is paired as.
// It answers as execute does, with when the message landed.
func (l *session) send(a action, now, since int64) (status int, result any, at int64, err error) {
	if l.user == nil {
		status, result, err = l.execute(a)
		return status, result, now, err
	}
	s, id := l.user.service, a.Body.Key
	// Replies spoken after this are answers again (voicebudget.go).
	s.ownerTurn()
	// The conversation has a single writer. Leave each pad readable while
	// another exchange is at T3.
	l.mu.Unlock()
	s.submission.Lock()
	defer s.submission.Unlock()
	l.mu.Lock()
	m, err := s.words.read(id)
	if err != nil {
		return 500, nil, 0, err
	}
	if m.what.T3 != "" && m.text == "" && m.replaced {
		return 200, record{"message_id": m.what.T3}, m.what.At, nil
	}
	if m.thread != a.Body.Thread || m.binding != a.binding || m.text != a.Body.Text || m.pictures != strings.Join(a.Body.Attachments, "\n") || m.revises != a.Body.Of || m.was != a.Body.Was || m.topic != a.Body.Topic.ID || m.askHash != a.Body.Topic.AskHash || (m.option != a.Body.Option && (a.Body.Option != "" || m.what.T3 == "")) {
		// Decide it, or it holds every later message in the conversation.
		if m.what.Refused == "" && !m.replaced {
			err = s.words.settle(id, landing{Refused: changedMessage})
		}
		return 409, changedMessage, 0, err
	}
	if m.what.T3 != "" {
		return 200, record{"message_id": m.what.T3}, m.what.At, nil
	}
	if m.replaced || m.withdrawn {
		return 422, closedSubmission, 0, nil
	}
	if m.attempted > 0 && m.topic == "" && (m.what.Refused == "" || m.what.Refused == unconfirmedMessage || m.what.Refused == unconfirmedPicture) {
		t3, err := l.prove(m)
		switch {
		case t3 != "":
			return s.recordSend(id, landing{T3: t3})
		case s.keyed(m) && m.what.Refused == "" && err != nil:
			// It can't be looked for yet: it waits.
			return statusNotYet, nil, 0, nil
		case s.keyed(m) && m.what.Refused == "":
			// Not there: sending it again by name makes one copy at most.
		case err != nil || m.what.Refused == "":
			reason := unconfirmedMessage
			if m.pictures != "" {
				reason = unconfirmedPicture
			}
			return 422, reason, 0, s.words.settle(id, landing{Refused: reason})
		}
	}
	if m.what.Refused != "" {
		return 422, m.what.Refused, 0, nil
	}
	// A tap that could not read history has no attempt of its own.
	// Follow it back to the actual attempt before trusting another tap.
	seen := map[string]bool{}
	for previous := m.resends; previous != "" && m.topic == ""; {
		if seen[previous] {
			return 422, unconfirmedMessage, 0, s.words.settle(id, landing{Refused: unconfirmedMessage})
		}
		seen[previous] = true
		prior, err := s.words.read(previous)
		if err != nil {
			return 500, nil, 0, err
		}
		if prior.what.T3 != "" {
			return s.recordSend(id, prior.what)
		}
		if prior.lateT3 != "" {
			return s.recordSend(id, landing{T3: prior.lateT3})
		}
		// A refused grant never sent the message. Proving it through the
		// revoked grant would prevent an explicit resend after a rebind.
		if prior.attempted > 0 && (prior.binding == "" || prior.what.Refused != specialistUnavailable) {
			t3, err := l.prove(prior)
			if t3 != "" {
				what, err := s.record(prior.id, landing{T3: t3})
				if err != nil {
					return 500, nil, 0, err
				}
				what.T3 = cmp.Or(what.T3, t3)
				return s.recordSend(id, what)
			}
			if err != nil {
				return 422, unconfirmedMessage, 0, s.words.settle(id, landing{Refused: unconfirmedMessage})
			}
		}
		previous = prior.resends
	}
	keyed := s.redeliverable(m, time.UnixMilli(now))
	if !keyed && m.attempted > 0 && s.keyed(m) {
		// Too old to go out by itself; it may be in the thread.
		return 422, unconfirmedMessage, 0, s.words.settle(id, landing{Refused: unconfirmedMessage})
	}
	if !keyed && (time.Since(time.UnixMilli(m.accepted)) >= forwardLimit || time.Since(time.UnixMilli(m.writtenAt)).Abs() >= forwardLimit) {
		reason := "This message is no longer recent. Check it before sending again."
		return 422, reason, 0, s.words.settle(id, landing{Refused: reason})
	}
	// An edit waits for the words it rewords, and for nothing else.
	if m.awaited {
		return statusNotYet, nil, 0, nil
	}
	// What was written before a new message is tried first, so that words
	// held up together still arrive in order. Whatever T3 makes of them,
	// this one goes next.
	if m.attempted == 0 && m.thread == s.config.Thread {
		l.withT3(func(client *conversation.Client) { s.sendEarlier(context.Background(), client, m, a.tried) })
		if m, err = s.words.read(id); err != nil {
			return 500, nil, 0, err
		}
	}
	a.requestID = m.request

	// A known result always wins. Otherwise expire even if another
	// pairing is busy or a previous attempt never reached the network.
	if !keyed && since != 0 && (now < since || now-since >= forwardLimit.Milliseconds()) {
		reason := unconfirmedMessage
		if len(a.Body.Attachments) > 0 {
			reason = unconfirmedPicture
		}
		delete(l.sendRetry, digest(l.deviceID()+"\x00"+id))
		return 422, reason, 0, s.words.settle(id, landing{Refused: reason})
	}
	at = now
	status, result, err = l.execute(a)
	switch {
	case err != nil || status == statusNotYet || status >= 500:
	case status/100 == 2:
		t3 := fmt.Sprint(result.(record)["message_id"])
		status, result, at, err = s.recordSend(id, landing{T3: t3})
		if err == nil && status == 200 && result.(record)["message_id"] == t3 {
			err = s.words.passedOver(id)
		}
	default:
		// A refusal of a second try says nothing of the first.
		if m.attempted > 0 && m.topic == "" {
			if t3, _ := l.prove(m); t3 != "" {
				return s.recordSend(id, landing{T3: t3})
			}
		}
		err = s.words.settle(id, landing{Refused: refusal(status, result)})
	}
	return status, result, at, err
}

// recordSend projects the landing chosen on the shared row after T3 replies.
func (s *Server) recordSend(id string, accepted landing) (int, any, int64, error) {
	what, err := s.record(id, accepted)
	if err != nil {
		return 500, nil, 0, err
	}
	if what.T3 == "" {
		return 422, cmp.Or(what.Refused, closedSubmission), 0, nil
	}
	return 200, record{"message_id": what.T3}, what.At, nil
}

// refusal is why a message was refused, in words.
func refusal(status int, result any) string {
	if why, _ := result.(string); why != "" {
		return why
	}
	return fmt.Sprintf("T3 refused this message (%d).", status)
}
