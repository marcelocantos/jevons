// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"
)

// The producer's key is the topic id, scoped by its source. Context is
// persisted with selection and snooze so a resolution is one atomic change.
type contextTopic struct {
	Title, Badge, Summary, Purpose, Action, Severity, Hash, Thread string
	Raised                                                         int64
}

func contextual(id string) bool {
	return strings.HasPrefix(id, "notice:") || strings.HasPrefix(id, "context:")
}

func cloneContext(old map[string]contextTopic) map[string]contextTopic {
	m := make(map[string]contextTopic, len(old))
	maps.Copy(m, old)
	return m
}

// Replace one assertion or one source's complete snapshot. An incomplete
// read never calls this. A critical escalation ends a snooze once. Edits
// and de-escalation keep the occurrence token, including after restart.
func (f *topicFeed) replaceContext(scope string, group bool, items map[string]contextTopic) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	next := f.state
	now := time.Now().UnixMilli()
	changes := false
	for id, c := range items {
		old, have := next.Context[id]
		if have {
			c.Raised = old.Raised
			c.Hash = old.Hash
		}
		if !have || c.Severity == "critical" && old.Severity != "critical" {
			if c.Raised == 0 {
				c.Raised = now
			}
			c.Hash = digest(encoded([]any{id, c.Raised, now, old.Hash, next.Snoozes[id].At}))
		}
		items[id] = c
		changes = changes || c != old
	}
	for id := range next.Context {
		if id == scope || group && strings.HasPrefix(id, scope) {
			if _, ok := items[id]; !ok {
				changes = true
				break
			}
		}
	}
	if !changes {
		return nil
	}
	next.Context = cloneContext(next.Context)
	next.Snoozes = maps.Clone(next.Snoozes)
	for id, old := range next.Context {
		if id != scope && !(group && strings.HasPrefix(id, scope)) {
			continue
		}
		c, ok := items[id]
		if !ok {
			delete(next.Context, id)
			if next.Selection.ID == id {
				next.Selection = pick{At: next.Selection.retired(), ClearedBy: "agent"}
			}
		}
		if w := next.Snoozes[id]; (w.Until > 0 || w.Dismissed) && old.Hash != c.Hash {
			w.Dismissed = false
			w.Until = 0
			next.Snoozes[id] = w
		}
	}
	maps.Copy(next.Context, items)
	return f.commit(next)
}

func withContext(base []record, items map[string]contextTopic) []record {
	if len(items) == 0 {
		return base
	}
	keys := slices.Sorted(maps.Keys(items))
	slices.SortStableFunc(keys, func(a, b string) int {
		rank := func(c contextTopic) int {
			if c.Severity == "critical" {
				return 0
			}
			if c.Purpose == "answer" || c.Purpose == "entry" {
				return 1
			}
			if c.Purpose == "warning" {
				return 2
			}
			return 3
		}
		return cmp.Or(cmp.Compare(rank(items[a]), rank(items[b])), cmp.Compare(items[a].Raised, items[b].Raised))
	})
	out := slices.Clone(base)
	for _, id := range keys {
		c := items[id]
		t := record{"id": id, "title": c.Title, "badge": c.Badge, "summary": c.Summary, "purpose": c.Purpose, "action": c.Action, "severity": c.Severity, "raised_at": c.Raised, "state": "in_progress", "ephemeral": true, "ask_hash": c.Hash, "thread": c.Thread}
		out = append(out, t)
	}
	return out
}

// Device conditions are scoped to their originating pad. Only that pad
// can supply their controls. Never turn text from a replica into an action.
func padTopicPrefix(id string) string { return "context:pad/" + digest(id) + "/" }

func (l *session) takePadTopics() error {
	prefix := padTopicPrefix(l.deviceID())
	items := map[string]contextTopic{}
	for r := range l.device.db.Rows("SELECT name, title, summary, purpose FROM pad_topic") {
		if err := r.Err(); err != nil {
			return err
		}
		name := r.Text(0)
		switch name {
		case "update", "alerts", "location", "location-failure", "share", "active", "chat", "wifi", "attachment", "practice":
		default:
			continue
		}
		title, summary, purpose := r.Text(1), r.Text(2), r.Text(3)
		if name == "practice" {
			// Never put private content in the topic feed, even on an
			// older pad. The observing pad renders the private controls.
			title, summary, purpose = "Practice", "", "work"
		}
		if title == "" || len(title) > 256 || len(summary) > 4096 || (purpose != "warning" && purpose != "answer" && purpose != "entry" && name != "practice") {
			continue
		}
		badge := title
		if l.user != nil {
			title = l.user.dev.Name + " · " + title
		}
		items[prefix+name] = contextTopic{Title: title, Badge: badge, Purpose: purpose, Summary: summary, Action: "pad:" + name}
	}
	return l.feed.replaceContext(prefix, true, items)
}
