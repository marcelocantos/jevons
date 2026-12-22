// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
)

// labSecrets stands in for T3's t3_secret_request in the lab: cards a
// journey raises with the `secret` control, answered as T3 would answer
// them. What an answer carried is kept only as each value's SHA-256, so a
// journey can check that its synthetic value arrived (GET /lab/secrets)
// without the lab holding or showing it.
type labSecrets struct {
	mu      sync.Mutex
	cards   map[string]*conversation.SecretCard
	order   []string
	answers map[string]map[string]string // item -> field -> sha256 hex
}

func (f *labSecrets) PendingSecrets(_ context.Context, _ string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := []string{}
	for _, id := range f.order {
		if f.cards[id].Status == "pending" {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (f *labSecrets) ReadSecret(_ context.Context, _, item string) (conversation.SecretCard, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.cards[item]
	if c == nil {
		return conversation.SecretCard{}, &conversation.Error{Code: "invalid_request", Permanent: true, Message: "No secret request has that turnItemId in this thread."}
	}
	return *c, nil
}

func (f *labSecrets) AnswerSecret(_ context.Context, _, item string, values map[string]string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.cards[item]
	if c == nil || c.Status != "pending" {
		return "", &conversation.Error{Code: "invalid_request", Permanent: true, Message: "This secret request is no longer pending."}
	}
	c.Status = "declined"
	if values != nil {
		c.Status = "saved"
		digests := map[string]string{}
		for name, v := range values {
			sum := sha256.Sum256([]byte(strings.TrimSpace(v)))
			digests[name] = hex.EncodeToString(sum[:])
		}
		f.answers[item] = digests
	}
	return c.Status, nil
}

// raise adds a pending card: `secret <item> <label> | <reason> | <fields>`,
// fields comma-separated `name:label`, with a leading `*` for a secret one.
func (f *labSecrets) raise(spec string) error {
	item, rest, _ := strings.Cut(spec, " ")
	parts := strings.Split(rest, " | ")
	if item == "" || len(parts) != 3 {
		return errors.New("secret <item> <label> | <reason> | [*]name:label,...")
	}
	card := &conversation.SecretCard{TurnItemID: item, Label: strings.TrimSpace(parts[0]), Reason: strings.TrimSpace(parts[1]), Delivery: "secretRef", Status: "pending"}
	for _, field := range strings.Split(parts[2], ",") {
		field = strings.TrimSpace(field)
		secret := strings.HasPrefix(field, "*")
		name, label, ok := strings.Cut(strings.TrimPrefix(field, "*"), ":")
		if !ok || name == "" {
			return fmt.Errorf("field %q is not [*]name:label", field)
		}
		card.Fields = append(card.Fields, conversation.SecretField{Name: name, Label: label, Secret: secret})
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cards == nil {
		f.cards, f.answers = map[string]*conversation.SecretCard{}, map[string]map[string]string{}
	}
	if f.cards[item] == nil {
		f.order = append(f.order, item)
	}
	f.cards[item] = card
	return nil
}

// cancel closes a card as T3 does when its run ends or it is answered in T3 Code.
func (f *labSecrets) cancel(item, status string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.cards[item]
	if c == nil {
		return fmt.Errorf("no secret prompt %s", item)
	}
	c.Status = status
	return nil
}

func (f *labSecrets) report() []record {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []record{}
	ids := append([]string(nil), f.order...)
	sort.Strings(ids)
	for _, id := range ids {
		out = append(out, record{"item": id, "status": f.cards[id].Status, "sha256": f.answers[id]})
	}
	return out
}

// labSecretControl is the lab's `secret`, `secret-cancel` and
// `secret-answered` controls. The caller holds l.mu.
func (l *session) labSecretControl(cmd, rest string) error {
	if l.labT3Secrets == nil {
		l.labT3Secrets = &labSecrets{}
		l.secrets = newSecretBook()
	}
	var err error
	switch cmd {
	case "secret":
		err = l.labT3Secrets.raise(rest)
	case "secret-cancel":
		err = l.labT3Secrets.cancel(rest, "cancelled")
	case "secret-answered":
		// Answered in T3 Code itself, not from the pad.
		err = l.labT3Secrets.cancel(rest, "saved")
	}
	if err != nil {
		return err
	}
	return l.pollLabSecrets()
}

// pollLabSecrets is the service's poll, against the lab's stand-in. The
// caller holds l.mu.
func (l *session) pollLabSecrets() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	l.secrets.poll(ctx, l.labT3Secrets, l.conversation(), "Lab conversation")
	return l.writeSecretCards()
}

func (l *session) secretAnswer(w http.ResponseWriter, r *http.Request) {
	l.mu.Lock()
	ok := l.allow(w, r)
	book, t3 := l.secrets, l.labT3Secrets
	l.mu.Unlock()
	if !ok {
		return
	}
	if book == nil {
		sendProblem(w, 404, "This Mac's sign-in to T3 Code cannot answer private requests.")
		return
	}
	a, ok := readSecretAnswer(w, r)
	if !ok {
		return
	}
	got, code, problem := book.answer(r.Context(), t3, a.ThreadID, a.ItemID, a.Values)
	clear(a.Values)
	l.mu.Lock()
	err := l.writeSecretCards()
	l.mu.Unlock()
	if err != nil {
		sendProblem(w, 500, "The card could not be updated.")
		return
	}
	sendSecretOutcome(w, got, code, problem)
}

func (l *session) labSecretReport(w http.ResponseWriter, _ *http.Request) {
	l.mu.Lock()
	t3 := l.labT3Secrets
	l.mu.Unlock()
	if t3 == nil {
		sendJSON(w, []record{})
		return
	}
	sendJSON(w, t3.report())
}
