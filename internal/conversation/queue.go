// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package conversation

import (
	"context"
	"errors"
)

// Queued is a message waiting in a thread's queue: T3 has it and no turn has
// taken it up (t3_queue). It is in no page of the thread until one does.
type Queued struct {
	QueuedRunID, Text string
	Truncated         bool
}

// Queue lists the thread's queued messages in the order they will be sent.
// The list cuts long texts short; ReadQueued gives one whole.
func (c *Client) Queue(ctx context.Context, thread string) ([]Queued, error) {
	var out []Queued
	for cursor := 0; ; {
		var page struct {
			Items      []Queued
			NextCursor *int
		}
		if err := c.CallTool(ctx, "t3_queue", map[string]any{"action": "list", "threadId": thread, "cursor": cursor, "limit": 100}, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if page.NextCursor == nil {
			return out, nil
		}
		if *page.NextCursor <= cursor {
			return nil, errors.New("invalid queue cursor")
		}
		cursor = *page.NextCursor
	}
}

// ReadQueued is one queued message with up to 16,000 characters of its text.
func (c *Client) ReadQueued(ctx context.Context, thread, run string) (Queued, error) {
	var out Queued
	err := c.CallTool(ctx, "t3_queue", map[string]any{"action": "read", "threadId": thread, "queuedRunId": run}, &out)
	return out, err
}

// EditQueued replaces a queued message's text. Its attachments stay. T3
// refuses once the message has left the queue.
func (c *Client) EditQueued(ctx context.Context, thread, run, text string) error {
	return c.CallTool(ctx, "t3_queue", map[string]any{"action": "edit", "threadId": thread, "queuedRunId": run, "text": text}, nil)
}
