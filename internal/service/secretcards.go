// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
)

// Agents' secret prompts on the pad (docs/design/secret-cards.md). When an
// agent in the conversation asks with T3's request_secret, the service reads
// the card with t3_secret_request and writes what it asks for, and its
// status, as a secret_card row in each device's chat database. The pad draws
// the card from that row; the row never holds a value.
//
// The owner's values go another way: the device's native host reads them
// from its own input fields and posts them to POST /v1/secrets/answer over
// the authenticated pad HTTPS session, and this answers T3 with them at once
// (t3_secret_request respond). They are never written to sqlpipe, a file or
// the log, never handed to the pad's Luau, and not kept here after the call.
// The card clears itself on every device when T3 says it is saved, declined
// or cancelled, whoever answered it.
//
// All of this needs a T3 sign-in that holds secrets:answer (`jevons connect
// --browser`). Without one the service never asks and the table stays empty.

// secretPoll is how often the conversation is asked for pending cards.
const secretPoll = 2 * time.Second

// secretKeep is how long a finished card stays in the rows: long enough for
// every device to see it close, then it is gone.
const secretKeep = 24 * time.Hour

// maxSecretAnswer bounds an answer's body: a card has a few short fields.
const maxSecretAnswer = 16 << 10

// secretAsker is T3's side: conversation.Client, or a test's or the lab's.
type secretAsker interface {
	PendingSecrets(ctx context.Context, thread string) ([]string, error)
	ReadSecret(ctx context.Context, thread, item string) (conversation.SecretCard, error)
	AnswerSecret(ctx context.Context, thread, item string, values map[string]string) (string, error)
}

type secretCard struct {
	Thread, ThreadTitle string
	Card                conversation.SecretCard
	// At is when the service last saw the card change, in Unix ms.
	At int64
}

func secretKey(thread, item string) string { return thread + "\x00" + item }

const privateTopicPrefix = "context:private/"

// privateEndedPrefix is a request T3 closed with no answer: it stops waiting
// after ten minutes unless the agent asked for longer, an hour at most.
const privateEndedPrefix = privateTopicPrefix + "ended/"

// secretBook is the cards the service knows, shared by every device's
// session. version counts its changes; a session writes its rows when it
// holds an older one.
type secretBook struct {
	mu       sync.Mutex
	cards    map[string]*secretCard
	version  int
	observed bool // At least one complete T3 list, including an empty one.
	// answering: the cards with an answer on its way to T3.
	answering map[string]bool
	now       func() time.Time
	validate  func([]conversation.SecretField, map[string]string) bool
	// failing: the last poll failed, already logged.
	failing bool
}

func newSecretBook() *secretBook {
	return &secretBook{version: 1, cards: map[string]*secretCard{}, answering: map[string]bool{}, now: time.Now, validate: validSecretValues}
}

func (b *secretBook) snapshot() (map[string]secretCard, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make(map[string]secretCard, len(b.cards))
	for k, c := range b.cards {
		out[k] = *c
	}
	return out, b.version
}

// adopt takes a card a device's rows still show as pending, from before
// this process started, so the next poll settles it.
func (b *secretBook) adopt(c secretCard) {
	b.mu.Lock()
	defer b.mu.Unlock()
	k := secretKey(c.Thread, c.Card.TurnItemID)
	if _, ok := b.cards[k]; !ok {
		b.cards[k] = &c
		b.version++
	}
}

// settle records a card's status and reports whether it changed.
func (b *secretBook) settle(thread, item, status string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	c := b.cards[secretKey(thread, item)]
	if c == nil || c.Card.Status == status {
		return false
	}
	c.Card.Status = status
	// One from days ago (a pad long away still had it pending) is not news:
	// it keeps its time, and the next poll forgets it.
	if now := b.now(); c.At >= now.Add(-secretKeep).UnixMilli() {
		c.At = now.UnixMilli()
	}
	b.version++
	return true
}

// poll asks T3 for the thread's pending cards, reads each new one, settles
// each that is no longer pending, and forgets finished ones past secretKeep.
// It reports whether anything changed.
func (b *secretBook) poll(ctx context.Context, t3 secretAsker, thread, title string) bool {
	ids, err := t3.PendingSecrets(ctx, thread)
	if err != nil {
		b.mu.Lock()
		if !b.failing {
			log.Printf("secret prompts: %v", err)
		}
		b.failing = true
		b.mu.Unlock()
		return false
	}
	b.mu.Lock()
	b.failing = false
	var fresh, gone []string
	for _, id := range ids {
		if c := b.cards[secretKey(thread, id)]; c == nil {
			fresh = append(fresh, id)
		}
	}
	for _, c := range b.cards {
		if c.Thread == thread && c.Card.Status == "pending" && !slices.Contains(ids, c.Card.TurnItemID) {
			gone = append(gone, c.Card.TurnItemID)
		}
	}
	changed := !b.observed
	b.observed = true
	cutoff := b.now().Add(-secretKeep).UnixMilli()
	for k, c := range b.cards {
		if c.Card.Status != "pending" && c.At < cutoff {
			delete(b.cards, k)
			changed = true
		}
	}
	if c := b.cards; title != "" {
		for _, card := range c {
			if card.Thread == thread && card.ThreadTitle != title && card.Card.Status == "pending" {
				card.ThreadTitle = title
				changed = true
			}
		}
	}
	if changed {
		b.version++
	}
	b.mu.Unlock()
	for _, id := range fresh {
		card, err := t3.ReadSecret(ctx, thread, id)
		if err != nil {
			log.Printf("secret prompt %s: %v", id, err)
			continue
		}
		b.mu.Lock()
		if b.cards[secretKey(thread, id)] == nil {
			b.cards[secretKey(thread, id)] = &secretCard{Thread: thread, ThreadTitle: title, Card: card, At: b.now().UnixMilli()}
			b.version++
			changed = true
			log.Printf("secret prompt %s in %s: %s, %d field(s)", id, thread, card.Status, len(card.Fields))
		}
		b.mu.Unlock()
	}
	for _, id := range gone {
		status := closedStatus(ctx, t3, thread, id)
		if status == "" {
			continue // asked again next time
		}
		if b.settle(thread, id, status) {
			changed = true
			log.Printf("secret prompt %s in %s: %s", id, thread, status)
		}
	}
	return changed
}

// closedStatus is how T3 says a card no longer waiting ended, or "" when it
// could not be asked.
func closedStatus(ctx context.Context, t3 secretAsker, thread, item string) string {
	card, err := t3.ReadSecret(ctx, thread, item)
	if err == nil {
		return card.Status
	}
	// T3 no longer has it (the thread was reset or the card went with its
	// run): nothing can answer it.
	if t3err := (*conversation.Error)(nil); errors.As(err, &t3err) && t3err.Code == "invalid_request" {
		return "cancelled"
	}
	return ""
}

// validSecretValues checks that each field is filled, without holding the book.
func validSecretValues(fields []conversation.SecretField, values map[string]string) bool {
	if len(values) != len(fields) {
		return false
	}
	for _, f := range fields {
		if v, ok := values[f.Name]; !ok || strings.TrimSpace(v) == "" {
			return false
		}
	}
	return true
}

// claim takes the card for one answer. Validation can take time; the card's
// status and the claim are checked together after it, before anything reaches T3.
func (b *secretBook) claim(k string, values map[string]string) (int, string) {
	const settled = "This request is no longer waiting: it was answered, declined or cancelled."
	b.mu.Lock()
	c := b.cards[k]
	if c == nil || c.Card.Status != "pending" {
		b.mu.Unlock()
		return 410, settled
	}
	if values != nil {
		fields := c.Card.Fields // assigned when the card is adopted, never mutated
		b.mu.Unlock()
		valid := b.validate(fields, values)
		b.mu.Lock()
		if b.cards[k] != c || c.Card.Status != "pending" {
			b.mu.Unlock()
			return 410, settled
		}
		if !valid {
			b.mu.Unlock()
			return 400, "Fill in every field."
		}
	}
	defer b.mu.Unlock()
	if b.answering[k] {
		return 409, "An answer to this request is already on its way. Wait a moment."
	}
	b.answering[k] = true
	return 0, ""
}

// answer passes the owner's answer to T3: values by field name, or a
// decline (values nil). It answers the status, or the HTTP status and words
// for the owner. Neither ever holds a value.
func (b *secretBook) answer(ctx context.Context, t3 secretAsker, thread, item string, values map[string]string) (string, int, string) {
	k := secretKey(thread, item)
	if code, problem := b.claim(k, values); code != 0 {
		return "", code, problem
	}
	defer func() {
		b.mu.Lock()
		delete(b.answering, k)
		b.mu.Unlock()
	}()
	status, err := t3.AnswerSecret(ctx, thread, item, values)
	if err != nil {
		var t3err *conversation.Error
		code, words := 502, "T3 Code did not take the answer. Try again."
		if errors.As(err, &t3err) && t3err.Code == "invalid_request" && strings.Contains(t3err.Message, "no longer pending") {
			code, words = 410, "This request is no longer waiting: it was answered, declined or cancelled."
			// Perhaps answered in T3 Code a moment ago, not ended.
			if status := closedStatus(ctx, t3, thread, item); status != "" {
				b.settle(thread, item, status)
			}
		}
		// T3's refusals are fixed sentences, but what reaches the log and
		// the owner is checked for the values all the same.
		reason := err.Error()
		for _, v := range values {
			if v != "" && strings.Contains(reason, v) {
				reason = "a refusal that repeated what was sent"
			}
		}
		log.Printf("secret prompt %s in %s: not answered: %s", item, thread, reason)
		return "", code, words
	}
	b.settle(thread, item, status)
	log.Printf("secret prompt %s in %s: %s from the pad", item, thread, status)
	return status, 200, ""
}

// writeSecretCards writes the book to this pad's chat database when it holds
// an older version: each card by (thread_id, item_id), a row the book no
// longer has deleted, and a pending row the book never had (written before
// this process started) handed to the book to settle. The caller holds l.mu.
func (l *session) writeSecretCards() error {
	if l.secrets == nil || l.chat == nil || !l.hasTable(l.chat, "secret_card") {
		return nil
	}
	cards, version := l.secrets.snapshot()
	if version == l.secretsWritten {
		return nil
	}
	type row struct{ thread, item, status string }
	var rows []row
	var stale []secretCard
	for r := range l.chat.db.Rows("SELECT thread_id, item_id, status, thread_title, label, reason, url, delivery, fields, at FROM secret_card") {
		if err := r.Err(); err != nil {
			return err
		}
		rows = append(rows, row{r.Text(0), r.Text(1), r.Text(2)})
		// An ended one is kept too: a restart must not take its topic away.
		if _, ok := cards[secretKey(r.Text(0), r.Text(1))]; !ok && (r.Text(2) == "pending" || r.Text(2) == "cancelled") {
			c := secretCard{Thread: r.Text(0), ThreadTitle: r.Text(3), At: r.Int64(9), Card: conversation.SecretCard{
				TurnItemID: r.Text(1), Status: r.Text(2), Label: r.Text(4), Reason: r.Text(5), URL: r.Text(6), Delivery: r.Text(7)}}
			_ = json.Unmarshal([]byte(r.Text(8)), &c.Card.Fields)
			stale = append(stale, c)
		}
	}
	for _, c := range stale {
		l.secrets.adopt(c)
	}
	if len(stale) > 0 {
		cards, version = l.secrets.snapshot()
	}
	for _, r := range rows {
		if _, ok := cards[secretKey(r.thread, r.item)]; !ok {
			if err := l.chat.db.Exec("DELETE FROM secret_card WHERE thread_id = ? AND item_id = ?", r.thread, r.item); err != nil {
				return err
			}
		}
	}
	// Only the opaque identity and an invitation are shared through the
	// topic. Untrusted request text stays in the labelled agent boxes.
	items := map[string]contextTopic{}
	for k, c := range cards {
		id := privateTopicPrefix + digest(k)
		switch {
		case c.Card.Status == "pending":
			items[id] = contextTopic{Title: "Private request", Badge: "Private input", Purpose: "entry", Action: "private", Raised: c.At, Kind: noticeState, Revision: "pending"}
		case c.Card.Status == "cancelled" && c.At >= l.secrets.now().Add(-secretKeep).UnixMilli():
			// A topic of its own: a snooze or a selection of the request is
			// not one of the news that it ended.
			items[privateEndedPrefix+digest(k)] = contextTopic{Title: "Private request ended", Badge: "Request ended", Purpose: "warning", Raised: c.At, Kind: noticeEvent, Revision: "ended",
				Summary: "The agent stopped waiting before the request was answered, so no value was saved. If it is still needed, ask the agent to ask again."}
		}
		fields, err := json.Marshal(c.Card.Fields)
		if err != nil {
			return err
		}
		if err := l.chat.db.Exec(`INSERT INTO secret_card (thread_id, item_id, thread_title, label, reason, url, delivery, fields, status, at, topic_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(thread_id, item_id) DO UPDATE SET thread_title = excluded.thread_title, status = excluded.status, at = excluded.at, topic_id = excluded.topic_id
			WHERE excluded.topic_id != secret_card.topic_id OR excluded.status != secret_card.status OR excluded.thread_title != secret_card.thread_title`,
			c.Thread, c.Card.TurnItemID, c.ThreadTitle, c.Card.Label, c.Card.Reason, c.Card.URL, c.Card.Delivery, string(fields), c.Card.Status, c.At, id); err != nil {
			return err
		}
	}
	if l.feed != nil {
		// A session writing an earlier snapshot must not resurrect a
		// request another pad has already settled.
		l.secrets.mu.Lock()
		if version != l.secrets.version || !l.secrets.observed {
			l.secrets.mu.Unlock()
			return nil
		}
		err := l.feed.replaceContext(privateTopicPrefix, true, items)
		l.secrets.mu.Unlock()
		if err != nil {
			return err
		}
		if err := l.projectTopics(); err != nil {
			return err
		}
	}
	l.secretsWritten = version
	return nil
}

// shareSecretCards writes the book to every open session that holds an older
// version.
func (s *Server) shareSecretCards() {
	for l := range s.eachOpenSession() { // l.mu held, session open
		var err error
		if !l.closed {
			err = l.writeSecretCards()
		}
		if err != nil {
			log.Printf("secret prompts: %v", err)
		}
	}
}

// logSecretsOff says why the service shows no secret prompts: when it starts
// following the conversation, and when a pad tries to answer one.
func logSecretsOff() {
	log.Printf("secret prompts: off (the T3 sign-in does not hold %s; `jevons connect --browser` asks for it)", conversation.SecretsAnswerScope)
}

// watchSecrets follows the conversation's secret prompts while devices are
// served. It runs only for a sign-in that holds secrets:answer.
func (s *Server) watchSecrets(ctx context.Context) {
	client := s.newT3Client()
	ticker := time.NewTicker(secretPoll)
	defer ticker.Stop()
	for {
		read, cancel := context.WithTimeout(ctx, 8*time.Second)
		title := ""
		if page := s.page.Load(); page != nil {
			title = page.Thread.Title
		}
		s.secrets.poll(read, client, s.config.Thread, title)
		cancel()
		if ctx.Err() != nil {
			return
		}
		// Sessions compare versions. A failed projection still needs to
		// converge even if T3 has nothing new on the next observation.
		s.shareSecretCards()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// secretAnswer is the native host's body. Exactly one of Decline and Values.
type secretAnswer struct {
	ThreadID string            `json:"thread_id"`
	ItemID   string            `json:"item_id"`
	Decline  bool              `json:"decline,omitempty"`
	Values   map[string]string `json:"values,omitempty"`
}

// readSecretAnswer reads a host's answer. Only a native host's JSON is read
// (a web page cannot send it); its words are never logged.
func readSecretAnswer(w http.ResponseWriter, r *http.Request) (secretAnswer, bool) {
	var a secretAnswer
	if !nativeRequest(r) {
		sendProblem(w, 403, "Only the Jevons app can answer a private request.")
		return a, false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSecretAnswer))
	dec.DisallowUnknownFields()
	if dec.Decode(&a) != nil || a.ThreadID == "" || a.ItemID == "" || a.Decline == (a.Values != nil) {
		clear(a.Values)
		sendProblem(w, 400, "The answer was not readable. Try again.")
		return secretAnswer{}, false
	}
	return a, true
}

func sendSecretOutcome(w http.ResponseWriter, status string, code int, problem string) {
	if code != 200 {
		sendProblem(w, code, problem)
		return
	}
	sendJSON(w, record{"status": status})
}

// secretAnswer is POST /v1/secrets/answer for a paired device with chat.
func (s *Server) secretAnswer(w http.ResponseWriter, r *http.Request) {
	dev, status := s.paired(r)
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	if !dev.Chat {
		w.WriteHeader(403)
		return
	}
	if s.secrets == nil {
		logSecretsOff()
		sendProblem(w, 404, "This Mac's sign-in to T3 Code cannot answer private requests.")
		return
	}
	a, ok := readSecretAnswer(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	got, code, problem := s.secrets.answer(ctx, s.secretClient(), a.ThreadID, a.ItemID, a.Values)
	clear(a.Values)
	if code == 200 {
		log.Printf("secret prompt %s answered from device %s", a.ItemID, dev.ID)
	}
	if code == 200 || code == 410 {
		go s.shareSecretCards()
	}
	sendSecretOutcome(w, got, code, problem)
}

// secretClient is the T3 session answers go through: its own, so an answer
// never waits behind a read.
func (s *Server) secretClient() *conversation.Client {
	s.secretMu.Lock()
	defer s.secretMu.Unlock()
	if s.secretT3 == nil {
		s.secretT3 = s.newT3Client()
	}
	return s.secretT3
}
