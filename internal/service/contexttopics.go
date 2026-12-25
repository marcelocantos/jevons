// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// The producer's key is the topic id, scoped by its source. Context is
// persisted with selection and snooze so a resolution is one atomic change.
type contextTopic struct {
	Title, Badge, Summary, Purpose, Action, Severity, Hash, Thread string
	// Detail is a notice's Run on Mac blocks (noticeDetail), and only that.
	Detail string `json:",omitempty"`
	Raised int64
	// Anew is NoticeChange's, while it is put up. It is never kept.
	Anew bool `json:"-"`
}

func contextual(id string) bool {
	return strings.HasPrefix(id, "notice:") || strings.HasPrefix(id, "context:")
}

// Every standing topic that is not the Overseer's list comes from exactly
// one of these sources, each raised, kept and cleared by the thing that owns
// it. A notice is keyed by the tool that raises it. A pad module or a
// service path cannot add a topic of its own by writing a new id: this list
// is the whole of what may exist, replaceContext refuses any other id, and
// TestEveryContextSourceIsListed fails for a source in the code that is not
// here. Adding a source is a deliberate edit here, not a side effect.
var contextSources = map[string]string{
	"notice:":           "a tool's notice, keyed and cleared by the tool that raised it",
	"context:pad/":      "a device condition from padTopicNames, scoped to its pad",
	"context:send/":     "an owner message that failed to send",
	"context:private/":  "a private request waiting for the owner",
	"context:t3/":       "a T3 request that waits for the owner's answer",
	"context:nearhome/": "a near-home note the owner has not seen",
	"context:applet/":   "an applet the owner started and is running",
	"context:location/": "a location share the owner has not answered",
	"context:stepup/":   "an approval that waits for the owner's fingerprint",
	"context:outbound/": "a message to a person, or a person to verify, that waits for the owner",
}

// A pad condition is one that can need the owner's attention and clears
// itself when it stops being true. A module's own state, history or
// settings, such as practice places and rules, is never one: say it in the
// conversation or open it from a control, not as a standing topic.
// near-home is raised on the pad but reaches the owner as context:nearhome.
var padTopicNames = map[string]bool{
	"update": true, "alerts": true, "location": true, "location-failure": true,
	"share": true, "active": true, "chat": true, "wifi": true,
}

func contextAllowed(id string) bool {
	for prefix := range contextSources {
		if strings.HasPrefix(id, prefix) {
			return true
		}
	}
	return false
}

// runnable says the topic may offer Run on Mac blocks: the Overseer's own
// topics, and a tool's notice, whose blocks come only from the commands it
// named (noticeDetail). Every other service card carries words from a
// device, T3 or a person, which are never turned into an action.
func runnable(id string) bool {
	return !contextual(id) || strings.HasPrefix(id, "notice:")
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
	for id := range items {
		if !contextAllowed(id) {
			return fmt.Errorf("%q is not a topic source", id)
		}
		// Every card the owner can select is a topic in one namespace: its id
		// has to stand in a pad message's [topic <id>] line.
		if !validID(id) {
			return fmt.Errorf("%q cannot name a topic: no spaces, brackets or control characters", id)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	next := f.state
	now := time.Now().UnixMilli()
	changes := false
	for id, c := range items {
		old, have := next.Context[id]
		// A notice whose commands changed is a new occurrence, not an edit of
		// the old one: its age, its snooze and the owner's trust in what it
		// asked do not carry over to different words to run.
		same := have && old.Detail == c.Detail && !c.Anew
		c.Anew = false
		if same {
			c.Raised = old.Raised
			c.Hash = old.Hash
		}
		if !same || c.Severity == "critical" && old.Severity != "critical" {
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
		if w := next.Snoozes[id]; (w.Until > 0 || w.Dismissed || len(w.Depends) > 0) && old.Hash != c.Hash {
			w.Dismissed = false
			w.Until, w.Depends = 0, nil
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
		if c.Detail != "" {
			t["detail"] = c.Detail
		}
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
		if !padTopicNames[name] {
			// Includes "practice", which an earlier pad wrote as a standing
			// topic. It is dropped here, so the next read clears it.
			continue
		}
		title, summary, purpose := r.Text(1), r.Text(2), r.Text(3)
		if title == "" || len(title) > 256 || len(summary) > 4096 || (purpose != "warning" && purpose != "answer" && purpose != "entry") {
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
