// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package conversation

import (
	"context"
	"errors"
)

// SecretTool reads and answers agents' secret prompts (T3's request_secret
// cards) for the owner. T3 shows it only to a client holding
// SecretsAnswerScope (t3code apps/server/src/mcp/toolkits/secretRequest).
const SecretTool = "t3_secret_request"

// SecretField is one value a card asks for. Secret says whether the app
// masks it as it is typed.
type SecretField struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	Placeholder string `json:"placeholder,omitempty"`
	Secret      bool   `json:"secret"`
}

// SecretCard is a card as T3 reads it: never a value.
type SecretCard struct {
	TurnItemID string `json:"turnItemId"`
	Label      string `json:"label"`
	Reason     string `json:"reason"`
	URL        string `json:"url,omitempty"`
	// Delivery is "secretRef" (the agent gets a one-use reference) or
	// "file" (an owner-only file its commands read).
	Delivery string `json:"delivery"`
	// Status is pending, saved, declined or cancelled.
	Status string        `json:"status"`
	Fields []SecretField `json:"fields"`
}

// PendingSecrets lists the thread's cards still waiting for an answer.
func (c *Client) PendingSecrets(ctx context.Context, thread string) ([]string, error) {
	var out struct {
		Requests []struct {
			TurnItemID string `json:"turnItemId"`
		} `json:"requests"`
	}
	if err := c.CallTool(ctx, SecretTool, map[string]any{"action": "list", "threadId": thread}, &out); err != nil {
		return nil, err
	}
	if out.Requests == nil {
		return nil, &Error{Permanent: true, Message: SecretTool + ": no list in the answer"}
	}
	ids := make([]string, 0, len(out.Requests))
	for _, r := range out.Requests {
		if r.TurnItemID != "" {
			ids = append(ids, r.TurnItemID)
		}
	}
	return ids, nil
}

// ReadSecret reads one card: what it asks for and its status.
func (c *Client) ReadSecret(ctx context.Context, thread, item string) (SecretCard, error) {
	var card SecretCard
	if err := c.CallTool(ctx, SecretTool, map[string]any{"action": "read", "threadId": thread, "turnItemId": item}, &card); err != nil {
		return SecretCard{}, err
	}
	if card.TurnItemID != item || card.Status == "" || len(card.Fields) == 0 {
		return SecretCard{}, &Error{Permanent: true, Message: SecretTool + ": an incomplete card"}
	}
	return card, nil
}

// AnswerSecret answers a card: values by field name, or a decline when
// values is nil. It returns T3's status, saved or declined. T3 never
// records, logs or echoes the values, and neither does this: no error here
// carries them (T3's refusals are fixed sentences, and CallTool's errors
// are built from T3's answer, never from the arguments).
func (c *Client) AnswerSecret(ctx context.Context, thread, item string, values map[string]string) (string, error) {
	answer := map[string]any{"type": "decline"}
	if values != nil {
		answer = map[string]any{"type": "save", "values": values}
	}
	var out struct {
		Status string `json:"status"`
	}
	err := c.CallTool(ctx, SecretTool, map[string]any{"action": "respond", "threadId": thread, "turnItemId": item, "answer": answer}, &out)
	clear(answer)
	if err != nil {
		return "", err
	}
	if out.Status != "saved" && out.Status != "declined" {
		return "", errors.New(SecretTool + ": no status in the answer")
	}
	return out.Status, nil
}
