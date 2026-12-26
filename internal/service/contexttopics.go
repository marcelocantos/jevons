// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"cmp"
	"encoding/json"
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
	// Kind is event or state (NoticeChange.Kind), and Revision which one of
	// them this is: what a dismissal is of. "" is a card kept by a build from
	// before kinds, and only that.
	Kind, Revision string `json:",omitempty"`
	// Level is how bad the state is, where that is a scale: more than it has
	// been while the card stands is a changed state, less is not.
	Level int `json:",omitempty"`
	// Ask and Answers are a call's question and, as a JSON list, the answers
	// its buttons give. No other source sets them: a card asks only what the
	// Overseer put to a call.
	Ask, Answers string `json:",omitempty"`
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
	callTopicPrefix:     "a call's question the owner missed or did not answer clearly",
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

// severityRank orders severities. A card without one is below them all.
func severityRank(s string) int {
	return slices.Index([]string{"", "info", "warning", "critical"}, s)
}

// eventHash is the token of an event its source names (a declared revision).
// It is the same however often the event is raised, cleared or not, so that
// a dismissal of it holds for good (snooze.Gone).
func eventHash(id string, c contextTopic) string {
	return digest(encoded([]any{noticeEvent, id, c.Revision, c.Detail}))
}

// Replace one assertion or one source's complete snapshot. An incomplete
// read never calls this.
//
// A dismissal and a snooze are of a card's token (Hash). The token changes,
// so that a dismissed card shows again, when the card is about something
// else: another revision, a higher level or a worse severity of a state,
// another event, other commands to run, or the same state after it was
// cleared. An edit of the words and a state that gets better keep the token,
// also after a restart. A snooze by time or until a topic is resolved ends by
// itself, so a changed state leaves it alone: only new commands, a new
// occurrence (Anew) or an escalation to critical end it.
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
	ended := map[string]bool{} // the cards whose snoozes end now
	for id, c := range items {
		if c.Kind != noticeEvent {
			c.Kind = noticeState
		}
		named := c.Kind == noticeEvent && c.Revision != "" && !c.Anew
		c.Revision = cmp.Or(c.Revision, c.Title)
		old, have := next.Context[id]
		// A notice whose commands changed is a new occurrence, not an edit of
		// the old one: its age, its snooze and the owner's trust in what it
		// asked do not carry over to different words to run.
		anew := !have || old.Detail != c.Detail || c.Anew
		c.Anew = false
		// A card from before kinds takes on the kind and revision it is given,
		// unless its title says it is about something else.
		changed := have && old.Kind == "" && old.Title != c.Title || have && old.Kind != "" && (old.Kind != c.Kind || old.Revision != c.Revision || c.Kind == noticeState && c.Level > old.Level)
		worse := have && severityRank(c.Severity) > severityRank(old.Severity)
		ended[id] = anew || worse && c.Severity == "critical"
		if !anew && !changed {
			c.Raised = old.Raised
			c.Level = max(c.Level, old.Level)
		}
		if c.Raised == 0 {
			c.Raised = now
		}
		switch {
		case !anew && !changed && !(worse && c.Kind == noticeState):
			c.Hash = old.Hash
		case named:
			c.Hash = eventHash(id, c)
		default:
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
	for id := range next.Context {
		if id != scope && !(group && strings.HasPrefix(id, scope)) {
			continue
		}
		_, ok := items[id]
		if !ok {
			delete(next.Context, id)
			if next.Selection.ID == id {
				next.Selection = pick{At: next.Selection.retired(), ClearedBy: "agent"}
			}
		}
		if w := next.Snoozes[id]; !ok && (w.Until > 0 || w.Dismissed || len(w.Depends) > 0) {
			w.Dismissed = false
			w.Until, w.Depends = 0, nil
			next.Snoozes[id] = w
		}
	}
	for id, c := range items {
		w, put := next.Snoozes[id]
		if !put {
			continue
		}
		gone := slices.Contains(w.Gone, c.Hash)
		if !gone && w.Hash == c.Hash && !ended[id] {
			continue
		}
		if gone || ended[id] || w.Hash != next.Context[id].Hash {
			w.Until, w.Depends = 0, nil
		}
		w.Dismissed, w.Hash = gone, c.Hash
		next.Snoozes[id] = w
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
	items = toldApart(items)
	for _, id := range keys {
		c := items[id]
		t := record{"id": id, "title": c.Title, "badge": c.Badge, "summary": c.Summary, "purpose": c.Purpose, "action": c.Action, "severity": c.Severity, "raised_at": c.Raised, "state": "in_progress", "ephemeral": true, "ask_hash": c.Hash, "thread": c.Thread, "notice_kind": c.Kind, "revision": c.Revision}
		if c.Detail != "" {
			t["detail"] = c.Detail
		}
		if c.Ask != "" && strings.HasPrefix(id, callTopicPrefix) {
			var answers []string
			if json.Unmarshal([]byte(c.Answers), &answers) == nil {
				options := []any{}
				for _, a := range answers {
					options = append(options, record{"label": a, "send": a})
				}
				t["ask"], t["options"], t["state"] = c.Ask, options, "waiting_on_owner"
			}
		}
		out = append(out, t)
	}
	return out
}

// toldApart gives cards that would read the same the time each was raised.
// Under one title for several, dismissing the first shows the owner the next
// and Dismiss looks broken (2026-12-25). A dismissed one counts, so putting
// one away renames no other. A source that can say which is which in its own
// title does: this is for those that cannot (an approval says nothing of what
// it is for), and for the ones nobody thought of.
func toldApart(items map[string]contextTopic) map[string]contextTopic {
	alike := map[[2]string][]string{}
	for id, c := range items {
		k := [2]string{c.Title, c.Badge}
		alike[k] = append(alike[k], id)
	}
	if len(alike) == len(items) {
		return items
	}
	out := cloneContext(items)
	for _, ids := range alike {
		if len(ids) < 2 {
			continue
		}
		slices.SortFunc(ids, func(a, b string) int {
			return cmp.Or(cmp.Compare(items[a].Raised, items[b].Raised), cmp.Compare(a, b))
		})
		at := func(id string, layout string) string {
			return time.UnixMilli(items[id].Raised).In(time.Local).Format(layout)
		}
		layout := "3:04 pm"
		if at(ids[0], time.DateOnly) != at(ids[len(ids)-1], time.DateOnly) {
			layout = "2 Jan 3:04 pm"
		}
		same := map[string]int{}
		for _, id := range ids {
			c, when := out[id], at(id, layout)
			if same[when]++; same[when] > 1 {
				when += fmt.Sprintf(" (%d)", same[when])
			}
			c.Title += " · " + when
			if c.Badge != "" {
				c.Badge += " · " + when
			}
			out[id] = c
		}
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
		items[prefix+name] = contextTopic{Title: title, Badge: badge, Purpose: purpose, Summary: summary, Action: "pad:" + name,
			Kind: noticeState, Revision: digest(summary)}
	}
	return l.feed.replaceContext(prefix, true, items)
}
