// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"
)

// A missed or unclear ask is a topic card on the pads, its expected answers
// as buttons. A tap reaches the Overseer as any card's answer does, and is
// then the call's result. The call's row says where it has got (carded), so
// this takes up after a restart. A card goes when it is answered or put away,
// after the week its call is kept, or when its call's row has gone.
const (
	callTopicPrefix = "context:call/"
	callSweepEvery  = 5 * time.Second
	// How often the cards are looked over with nothing to prompt it, for the
	// ones that have aged out.
	callExpiryEvery = time.Hour
	// The card the lab puts up with no call behind it (lab.go).
	callLabCard = callTopicPrefix + "lab"
)

// watchCalls looks while an ask is unfinished or something has happened to a
// card (callsPending), and hourly.
func (s *Server) watchCalls(ctx context.Context) {
	s.callsPending.Store(true)
	tick := time.NewTicker(callSweepEvery)
	defer tick.Stop()
	var swept time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if s.callsPending.Swap(false) || time.Since(swept) >= callExpiryEvery {
			swept = time.Now()
			if err := s.sweepCalls(time.Now()); err != nil {
				s.callsPending.Store(true)
				log.Printf("owner calls: %v", err)
			}
		}
	}
}

type callAskRow struct {
	id, state, question, expected, outcome string
	carded, expires                        int64
}

// sweepCalls settles the Fold's calls, puts up the card an ask needs and
// takes away one that has its answer.
func (s *Server) sweepCalls(now time.Time) error {
	fold, err := s.callDevice()
	if err != nil {
		return nil // nothing can be rung, so nothing is owed
	}
	var asks []callAskRow
	known := map[string]bool{callLabCard: true}
	// (Taken before the rows are read: a card put up after is not an orphan.)
	var cards []string
	s.topics.mu.Lock()
	for id := range s.topics.state.Context {
		if strings.HasPrefix(id, callTopicPrefix) {
			cards = append(cards, id)
		}
	}
	s.topics.mu.Unlock()
	err = s.padMaster(fold, func(l *session) error {
		if err := l.settleOwnerCalls(now); err != nil {
			return err
		}
		for row := range l.chat.db.Rows("SELECT call_id FROM owner_call") {
			if err := row.Err(); err != nil {
				return err
			}
			known[callTopicPrefix+row.Text(0)] = true
		}
		for row := range l.chat.db.Rows(`SELECT call_id, state, reason, expected, outcome, carded, expires_at
			FROM owner_call WHERE mode = 'ask' AND carded < 2`) {
			if err := row.Err(); err != nil {
				return err
			}
			asks = append(asks, callAskRow{row.Text(0), row.Text(1), row.Text(2), row.Text(3), row.Text(4), row.Int64(5), row.Int64(6)})
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, topic := range cards {
		if !known[topic] {
			if err := s.topics.replaceContext(topic, false, nil); err != nil {
				return err
			}
		}
	}
	for _, ask := range asks {
		topic := callTopicPrefix + ask.id
		answer := s.callCardAnswer(topic)
		outcome := callOutcome(CallAsk, ask.state, ask.outcome)
		var sql string
		var args []any
		switch {
		case answer != "" || outcome == "confirmed":
			if err := s.topics.replaceContext(topic, false, nil); err != nil {
				return err
			}
			if answer != "" && outcome != "confirmed" {
				sql, args = "UPDATE owner_call SET outcome = 'confirmed', answer = ?, carded = 2 WHERE call_id = ?", []any{answer, ask.id}
			} else {
				sql, args = "UPDATE owner_call SET carded = 2 WHERE call_id = ?", []any{ask.id}
			}
		case outcome == "":
			s.callsPending.Store(true) // still ringing, or in its call
			continue
		case outcome == "cancelled" || now.UnixMilli()-ask.expires > callHorizon.Milliseconds():
			if err := s.topics.replaceContext(topic, false, nil); err != nil {
				return err
			}
			sql, args = "UPDATE owner_call SET carded = 2 WHERE call_id = ?", []any{ask.id}
		case ask.carded == 1:
			// It waits for the owner: an answer or a dismissal wakes the sweep.
			if !s.callCardDismissed(topic) {
				continue
			}
			if err := s.topics.replaceContext(topic, false, nil); err != nil {
				return err
			}
			sql, args = "UPDATE owner_call SET outcome = 'dismissed', carded = 2 WHERE call_id = ?", []any{ask.id}
		default:
			item, err := callCard(ask, outcome)
			if err != nil {
				// This row can never make a card. It must not hold up the rest.
				log.Printf("owner calls: no card for %s: %v", ask.id, err)
				sql, args = "UPDATE owner_call SET carded = 2 WHERE call_id = ?", []any{ask.id}
				break
			}
			if err := s.topics.replaceContext(topic, false, map[string]contextTopic{topic: item}); err != nil {
				return err
			}
			sql, args = "UPDATE owner_call SET carded = 1 WHERE call_id = ?", []any{ask.id}
		}
		if err := s.padMaster(fold, func(l *session) error { return l.chat.db.Exec(sql, args...) }); err != nil {
			return err
		}
	}
	return nil
}

func callCard(ask callAskRow, outcome string) (contextTopic, error) {
	var answers []string
	if err := json.Unmarshal([]byte(ask.expected), &answers); err != nil {
		return contextTopic{}, err
	}
	why, badge := "Jevons rang to ask and the call was not answered.", "Missed question"
	switch outcome {
	case "unclear":
		why, badge = "Jevons rang to ask and did not get a clear answer.", "Unclear answer"
	case "dnd":
		why, badge = "Jevons had a question while Do Not Disturb was on, so it did not ring.", "Question"
	}
	return contextTopic{Title: "Jevons call · " + badge, Badge: badge, Purpose: "answer", Kind: noticeState, Revision: ask.id,
		Summary: why + " Answering here approves nothing.", Ask: ask.question, Answers: encoded(answers)}, nil
}

// callCardDismissed is whether the owner put a call's card away.
func (s *Server) callCardDismissed(topic string) bool {
	s.topics.mu.Lock()
	defer s.topics.mu.Unlock()
	w := s.topics.state.Snoozes[topic]
	return w.Dismissed && w.Hash == s.topics.state.Context[topic].Hash
}

// callCardAnswer is what the owner tapped on a call's card, or "".
func (s *Server) callCardAnswer(topic string) string {
	s.answers.mu.RLock()
	defer s.answers.mu.RUnlock()
	for q, slot := range s.answers.facts {
		if q.Topic == topic && slot.fact.Settled {
			return slot.fact.Body
		}
	}
	return ""
}
