// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
)

// An answer belongs to one question. The pad and message that won are
// immutable, including between the T3 commit and a crash here. ID is the
// T3 message, when there is one. An acknowledgement has no message.
type answer struct {
	questionID
	Device, Name, Message string
	Body, Option, ID      string
	// Badge is the card's short name as it stood when the owner tapped. It
	// is kept so a redelivery names the card even after the card is gone.
	Badge string `json:",omitempty"`
	// Question is what a call card asked, which its line quotes: the
	// Overseer may no longer remember asking it.
	Question string `json:",omitempty"`
	// Speaker is whether the device's speaker was on when the owner tapped
	// (nil: not known). Kept with the answer so a redelivery reads the same.
	Speaker    *bool `json:",omitempty"`
	Settled    bool
	RecordedAt time.Time `json:",omitzero"`
	Correction string    `json:",omitempty"`
	Refused    string    `json:",omitempty"`
	Aliases    []string  `json:",omitempty"`
}

// line is the message the agent reads. The first line names the card the
// owner tapped, by its badge, in the form every pad message with a topic
// uses; the second names it by id so the agent can match it exactly. An
// answer always has its topic: the question it answers is keyed by it.
func (a answer) line() string {
	words := a.Body
	if strings.HasPrefix(a.Topic, callTopicPrefix) {
		// A bare "yes" from a call card would read, once the question is out
		// of the agent's memory, as the owner approving something.
		asked := "a Jevons question"
		if a.Question != "" {
			asked = "Jevons question «" + cardName(a.Question) + "»"
		}
		words = "Answer to " + asked + ": " + words
	}
	return padMessage(withSpeaker(padMarker, a.Speaker), a.Name, a.Topic, a.Badge, words, messageRef(a.Device, a.Message))
}

func answerRequest(device, message string) string { return padRequestID(device, message) }

// padRequestID is the one name T3 is given for a message the owner wrote on
// a pad, whatever it carries (words, an answer, pictures). T3 makes the
// message id from it, so every pad message has the id form the Overseer
// checks (…:thread-send:jevons-pad-<device>-<key>), and a retry is the same
// message.
func padRequestID(device, key string) string { return "jevons-pad-" + device + "-" + key }
func (a answer) requestID() string {
	if a.Correction != "" {
		return answerRequest(a.Device, digest(encoded([]string{a.Message, a.Correction})))
	}
	return answerRequest(a.Device, a.Message)
}

const unconfirmedAnswer = "Answer saved. Delivery is unconfirmed. Tap the same answer to check."

func (a answer) problem() string {
	if a.Settled || a.Message == "" {
		return ""
	}
	return cmp.Or(a.Refused, unconfirmedAnswer)
}

type answerSlot struct {
	send  sync.Mutex // serialize T3 calls for this question only
	fresh bool       // only the first caller after creation may skip the history read
	fact  answer     // guarded by answerBook.mu, including during projection
}

type answerBook struct {
	mu       sync.RWMutex
	facts    map[questionID]*answerSlot
	tokens   map[topicToken]questionID
	messages map[string]questionID
}

func (s *Server) answersPath() string {
	return filepath.Join(s.registry.Root, "answers-"+digest(s.config.Thread)+".jsonl")
}

// resolved is whether every question of a card has an answer. The caller
// holds mu.
func (b *answerBook) resolved(set questionSet) bool {
	for _, q := range set.questions {
		if slot := b.facts[q]; slot == nil || !slot.fact.Settled {
			return false
		}
	}
	return true
}

func (b *answerBook) put(a answer) *answerSlot {
	slot := b.facts[a.questionID]
	if slot == nil {
		slot = &answerSlot{}
		b.facts[a.questionID] = slot
	}
	slot.fact = a
	b.tokens[topicToken{a.Topic, a.token()}] = a.questionID
	for _, h := range a.Aliases {
		b.tokens[topicToken{a.Topic, h}] = a.questionID
	}
	if a.Message != "" {
		b.messages[a.requestID()] = a.questionID
		if a.Correction != "" {
			b.messages[a.Correction] = a.questionID
		}
	}
	return slot
}

func (s *Server) loadAnswers() error {
	b := &s.answers
	b.facts = make(map[questionID]*answerSlot)
	b.tokens = make(map[topicToken]questionID)
	b.messages = make(map[string]questionID)
	err := journal{s.answersPath()}.load(func(raw json.RawMessage) error {
		var a answer
		if err := json.Unmarshal(raw, &a); err != nil || a.Topic == "" || a.Hash == "" || (!a.Settled && (a.Device == "" || a.Message == "" || a.Body == "")) {
			return errors.New("invalid answer")
		}
		if prev := b.facts[a.questionID]; prev != nil && (prev.fact.Device != a.Device || prev.fact.Message != a.Message || prev.fact.Body != a.Body || prev.fact.Settled) {
			return errors.New("conflicting answer history")
		}
		b.put(a)
		if _, exists := s.byID[a.ID]; a.ID != "" && !exists {
			s.byID[a.ID] = receipt{ID: a.ID, Body: a.Body}
		}
		return nil
	})
	if os.IsNotExist(err) {
		// Never start with an empty book in an installation awaiting conversion.
		for _, path := range []string{s.choicesPath(), strings.TrimSuffix(s.choicesPath(), "l")} {
			if _, e := os.Lstat(path); e == nil {
				return fmt.Errorf("run jevons migrate-answers for %s before starting", filepath.Base(path))
			} else if !os.IsNotExist(e) {
				return e
			}
		}
		return nil
	}
	return err
}

func (s *Server) answered(q questionID) answer {
	s.answers.mu.RLock()
	defer s.answers.mu.RUnlock()
	if slot := s.answers.facts[q]; slot != nil {
		return slot.fact
	}
	return answer{}
}

func (l *session) answer(a action) (int, any, error) {
	s := l.user.service
	slot, _, why := l.choose(a)
	if why != "" {
		return 409, why, nil
	}
	tap := answer{Device: l.deviceID(), Name: l.user.dev.Name, Message: a.Body.Key, Speaker: a.Body.Speaker, Body: a.Body.Text, RecordedAt: time.Now().UTC()}
	var c answer
	l.withT3(func(client *conversation.Client) {
		c = s.deliverAnswer(context.Background(), client, slot, tap)
	})
	if c.Settled {
		l.topicChanged = true
		if err := l.projectTopics(); err != nil {
			return 500, nil, err
		}
		return 200, record{"message_id": c.ID, "delivery": "shared"}, nil
	}
	l.invalidateTopics()
	return 422, c.problem(), nil
}

// choose is the only writer that can create an answer. No network operation
// or session lock is taken under the book lock. Publish only after fsync.
func (l *session) choose(a action) (*answerSlot, bool, string) {
	s := l.user.service
	req := a.Body
	topic, token := req.Topic.ID, req.Topic.AskHash
	child, option := cmp.Or(req.Ask, req.Topic.Child), cmp.Or(req.Option, req.Topic.Option)
	if !validID(topic) {
		// The agent matches an answer by its card's id. Without one it can
		// be read as nothing, so it is not sent.
		return nil, false, "That card cannot be answered. Check the current choices."
	}
	set := l.questions[topic]
	q, valid := set.resolve(token, child, option, req.Text)
	asking := l.asking[topic]
	commandHash, commandDone := strings.CutPrefix(token, terminalDonePrefix)
	if commandDone {
		q = questionID{Topic: topic, Hash: token}
		valid = false
		if child == "" && l.terminalBook() != nil {
			for _, t := range l.topics {
				if t["id"] != topic {
					continue
				}
				matches := 0
				for _, block := range topicTerminalBlocks(t) {
					if block.Run && (block.doneToken() == token || block.legacyDoneToken() == token || block.Hash == commandHash) && req.Text == "Done: `"+block.Text+"`" {
						matches++
					}
				}
				valid = matches == 1
				break
			}
		}
		asking = valid
	}
	b := &s.answers
	b.mu.Lock()
	defer b.mu.Unlock()
	// Replay also works while a card is absent. A known name can locate
	// an existing answer, never create one for a different question.
	if known, ok := b.tokens[topicToken{topic, token}]; ok && !valid && (child == "" || child == known.Child) {
		q = known
	}
	replayed := false
	if original, ok := b.messages[answerRequest(l.deviceID(), req.Key)]; ok {
		replayed = true
		if original.Topic != topic || child != "" && original.Child != child || q.Topic != "" && q != original {
			return nil, false, "That message changed."
		}
		q = original
	}
	// A check's answer can be changed while its card asks: a new message
	// with other words replaces the fact. A replay of an earlier message
	// never does, or an old tap would come back over a newer one.
	change := false
	if slot := b.facts[q]; slot != nil && !replayed && valid && asking && isCheck(set.words[q]) {
		change = slot.fact.Settled && questionText(slot.fact.Body) != questionText(req.Text) && !b.resolved(set)
	}
	if slot := b.facts[q]; slot != nil && !change {
		prior := slot.fact
		if !prior.Settled && (!valid || !asking) {
			return nil, false, "The question changed. Check the current choices."
		}
		if prior.Settled && prior.ID == "" && !asking {
			return nil, false, "That choice is no longer available."
		}
		if questionText(prior.Body) != questionText(req.Text) || prior.Option != "" && option != "" && questionText(prior.Option) != questionText(option) || prior.Settled && prior.ID == "" {
			return nil, false, "This question was already answered."
		}
		return slot, false, ""
	}
	if !asking {
		return nil, false, "That choice is no longer available."
	}
	if !valid {
		return nil, false, "The question changed. Check the current choices."
	}
	fact := answer{questionID: q}
	if token == set.whole && len(set.questions) == 1 {
		fact.Aliases = []string{token}
	}
	fact.Device, fact.Name, fact.Message = l.deviceID(), l.user.dev.Name, req.Key
	fact.Body, fact.Option = req.Text, option
	fact.Badge = l.topicName(topic)
	if strings.HasPrefix(topic, callTopicPrefix) {
		fact.Question, _ = set.words[q]["ask"].(string)
	}
	fact.Speaker = req.Speaker
	fact.RecordedAt = time.Now().UTC().Truncate(time.Millisecond)
	// Reserve room for the result in the same record. The question name
	// and labels, unlike the send text, can come from a much larger feed.
	if err := s.saveQuestion(fact); err != nil {
		if errors.Is(err, errJournalTooLarge) {
			return nil, false, answerTooLong
		}
		s.storageProblem()
		return nil, false, "Could not save the answer. Check service storage, then tap again."
	}
	slot := b.put(fact)
	slot.fresh = true
	return slot, true, ""
}

// A new pairing has a new T3 command namespace. The timeline still
// contains the exact request key from the first pairing. Hold slot.send
// across both the search and any send so two pads cannot race the result.
func (s *Server) deliverAnswer(parent context.Context, client *conversation.Client, slot *answerSlot, tap answer) answer {
	slot.send.Lock()
	defer slot.send.Unlock()
	b := &s.answers
	b.mu.RLock()
	c := slot.fact
	_, replay := b.messages[tap.requestID()]
	b.mu.RUnlock()
	if c.Settled || c.Refused != "" && (tap.Message == "" || replay) {
		return c
	}
	// A test ask is the owner trying the thing: its card's tap lands here and
	// is never sent to the Overseer.
	if strings.HasPrefix(c.Topic, callTopicPrefix+"test:") {
		c.ID, c.Settled, c.Refused = "local:"+c.requestID(), true, ""
		slot.fresh = false
		if !s.publishAnswer(slot, c) {
			return slot.fact
		}
		return c
	}
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	if !slot.fresh {
		id, err := s.findAnswer(ctx, client, c)
		if err != nil {
			log.Printf("device %s answer history failed (%T)", c.Device, err)
			c.Refused = ""
			return c
		}
		if id != "" {
			c.ID, c.Settled, c.Refused = id, true, ""
			if !s.publishAnswer(slot, c) {
				return slot.fact
			}
			return c
		}
	}
	// Recovery can learn an outcome, never authorise a send.
	if tap.Message == "" || !slot.fresh && replay {
		return c
	}
	if !slot.fresh {
		// A new tap is a new submission. Never change the original request id,
		// even when a rejection remains cached by T3.
		tap.questionID, tap.Badge, tap.Question, tap.Option, tap.Aliases = c.questionID, c.Badge, c.Question, c.Option, c.Aliases
		if err := s.replaceAnswer(c, tap); err != nil {
			s.storageProblem()
			c.Refused = "Could not save the correction. Check service storage."
			return c
		}
		b.mu.Lock()
		b.put(tap)
		b.mu.Unlock()
		c = tap
	}
	slot.fresh = false
	result, err := client.Send(ctx, s.config.Thread, c.requestID(), c.line())
	if err != nil {
		if refused, why := t3Refused(err); refused {
			c.Refused = why
		} else {
			log.Printf("device %s answer unconfirmed (%T)", c.Device, err)
			return c
		}
	} else {
		c.ID, c.Settled = result.MessageID, true
	}
	if !s.publishAnswer(slot, c) {
		return slot.fact
	}
	return c
}

func messageRequest(item conversation.Item) string {
	if item.Type != "user_message" || item.CreatedBy != "agent" {
		return ""
	}
	return messageKey(item.MessageID)
}

func messageKey(id string) string {
	_, key, ok := strings.Cut(id, ":thread-send:")
	if !ok || !strings.HasPrefix(key, "jevons-pad-") {
		return ""
	}
	key, err := url.PathUnescape(key)
	if err != nil {
		return ""
	}
	return key
}

func (s *Server) findAnswer(ctx context.Context, client *conversation.Client, c answer) (string, error) {
	key := c.requestID()
	var before *int
	for {
		page, err := client.ReadMessageIDs(ctx, s.config.Thread, before)
		if err != nil {
			return "", err
		}
		for _, item := range page.Items {
			if messageRequest(item) == key {
				return item.MessageID, nil
			}
		}
		if page.EarlierPosition == nil {
			return "", nil
		}
		if len(page.Items) == 0 || before != nil && *page.EarlierPosition >= *before {
			return "", errors.New("incomplete answer history")
		}
		before = page.EarlierPosition
		// Both clocks are on the service Mac. An edit can move the
		// timestamp later, in which case we read farther back. A missing
		// timestamp cannot establish a boundary.
		if oldest := page.Items[0].UpdatedAt; !oldest.IsZero() && oldest.Before(c.RecordedAt) {
			return "", nil
		}
	}
}

// The ordinary thread read can contain the message before (or instead of)
// its HTTP result. Match by key only. Never send from this observation.
func (s *Server) observeAnswers(page conversation.Page) {
	for _, item := range page.Items {
		key := messageRequest(item)
		if key == "" {
			continue
		}
		b := &s.answers
		b.mu.RLock()
		slot := b.facts[b.messages[key]]
		pending := slot != nil && !slot.fact.Settled
		b.mu.RUnlock()
		if pending {
			slot.send.Lock()
			c := slot.fact
			if !c.Settled && key == c.requestID() {
				c.ID, c.Settled, c.Refused = item.MessageID, true, ""
				s.publishAnswer(slot, c)
			}
			slot.send.Unlock()
		}
	}
}

// The caller holds slot.send. Publish results only for the original fact.
func (s *Server) publishAnswer(slot *answerSlot, c answer) bool {
	s.answers.mu.Lock()
	if err := s.words.answerResult(c); err != nil {
		s.answers.mu.Unlock()
		s.storageProblem()
		return false
	}
	slot.fact = c
	s.answers.mu.Unlock()
	if c.Settled && strings.HasPrefix(c.Topic, callTopicPrefix) {
		s.callsPending.Store(true) // its card can go (sweepCalls)
	}
	if c.Settled {
		s.history.Lock()
		s.byID[c.ID] = receipt{ID: c.ID, Body: c.Body}
		s.history.Unlock()
	}
	s.topics.mu.Lock()
	s.topics.revision++
	s.topics.mu.Unlock()
	go s.shareOwnerWords()
	return true
}

// Only startup and a transition back to a readable conversation evaluate
// previously recorded answers without a new tap. No feed polling or timer.
func (s *Server) recoverAnswers(ctx context.Context) {
	var incomplete []*answerSlot
	s.answers.mu.RLock()
	for _, slot := range s.answers.facts {
		if !slot.fact.Settled && slot.fact.Refused == "" {
			incomplete = append(incomplete, slot)
		}
	}
	s.answers.mu.RUnlock()
	for _, slot := range incomplete {
		if ctx.Err() != nil {
			return
		}
		s.deliverAnswer(ctx, s.newT3Client(), slot, answer{})
	}
}
