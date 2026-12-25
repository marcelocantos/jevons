// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"cmp"
	"log"
	"maps"
	"slices"
	"time"
)

// A dependency is a card's request to stay asleep while a condition holds:
// a kind (holds.go's wakeKinds) and what it is about, which is another
// topic's stable id or a context of the owner's. The Overseer's are in the
// topic file ("depends_on", "needs_presence"); the owner's are in the pad's
// snooze (topicState.Snoozes). The feed writes them to the service's store
// as wake_when rows (publish), and nothing here decides whether one holds:
// the kind's standing question does, and the answer is the store's hold
// rows, which are what a pad is given.
type dependency struct {
	Topic string `json:"topic"`
	Kind  string `json:"kind"`
	// Context is what a needs_presence dependency waits for the owner to
	// be in (presence.go). It names no topic.
	Context string `json:"context,omitempty"`
}

// arg is what the dependency is about, as its request's argument.
func (d dependency) arg() string { return cmp.Or(d.Topic, d.Context) }

const (
	// snoozeUntilResolved keeps the topic snoozed until the other one is
	// resolved: gone from the topics, or its state is done.
	snoozeUntilResolved = "snooze_until_resolved"
	// afterWish is a pad's snooze_wish choice for it: "after:<topic id>".
	afterWish = "after:"
	// wokenByOwner is why a request the owner ended no longer asks.
	wokenByOwner = "woken by the owner"
)

// overseerDependencies are the dependencies in the topic file: the topics
// it waits for ("depends_on"), and the context it needs the owner in
// ("needs_presence").
func overseerDependencies(topic record) []dependency {
	var out []dependency
	for _, raw := range askList(topic["depends_on"]) {
		on, _ := raw["topic"].(string)
		kind, _ := raw["kind"].(string)
		if on != "" && kind != "" {
			out = append(out, dependency{Topic: on, Kind: kind})
		}
	}
	if context := neededPresence(topic); context != "" {
		out = append(out, dependency{Kind: needsPresence, Context: context})
	}
	return out
}

// cardFacts are the cards on the board as the conditions need them: each
// one's name, whether it is resolved (done, or dismissed by the owner; one
// that is gone is not listed), whether it is the card the owner has open,
// and when the owner last put it away or woke it. A selection that only
// followed a message opened no card.
func cardFacts(topics []record, state topicState) []cardFact {
	open := ""
	if state.Selection.manual() && state.Selection.How != "message" {
		open = state.Selection.ID
	}
	out := make([]cardFact, 0, len(topics))
	for _, t := range topics {
		id, _ := t["id"].(string)
		badge, _ := t["badge"].(string)
		title, _ := t["title"].(string)
		out = append(out, cardFact{ID: id, Name: cmp.Or(cardName(badge), cardName(title), id),
			Resolved: t["state"] == "done" || state.Snoozes[id].Dismissed, Open: id == open, Acted: state.Snoozes[id].At})
	}
	return out
}

// wakeRequests are every card's requests, from both sides. The Overseer's
// carry its snooze_until as their deadline (the card comes back at the
// first of the two), and one the owner ended by waking the card stands as
// ended, so that it can be said why the card is not asleep. The owner's own
// belong to the question they snoozed, and hold over the Overseer's of the
// same thing.
func wakeRequests(topics []record, state topicState) []wakeRequest {
	var out []wakeRequest
	at := map[holdKey]int{}
	add := func(r wakeRequest) {
		i, seen := at[r.key()]
		if !seen {
			at[r.key()] = len(out)
			out = append(out, r)
		} else if r.Ended == "" {
			out[i] = r
		}
	}
	for _, t := range topics {
		id, _ := t["id"].(string)
		hash, _ := t["ask_hash"].(string)
		w := state.Snoozes[id]
		over := overseerSnooze(t)
		for _, d := range overseerDependencies(t) {
			r := wakeRequest{Topic: id, Kind: d.Kind, Arg: d.arg(), Asker: "overseer", Until: over}
			if over > 0 && over == w.Woke || slices.Contains(w.WokeOn, d) {
				r.Ended = wokenByOwner
			}
			add(r)
		}
		if w.Hash == hash {
			for _, d := range w.Depends {
				add(wakeRequest{Topic: id, Kind: d.Kind, Arg: d.arg(), Asker: "owner", Asked: w.At})
			}
		}
	}
	return out
}

// forgetMet is the state without each request of the owner's that has been
// met: a hold of it was lifted. It is forgotten for good, so that the other
// topic's id coming back does not snooze this one again.
func forgetMet(state topicState, lifted []liftedRow) (topicState, bool) {
	changed := false
	for _, l := range lifted {
		w, snoozed := state.Snoozes[l.Topic]
		if !snoozed || l.Asked != w.At || len(w.Depends) == 0 {
			continue
		}
		rest := slices.DeleteFunc(slices.Clone(w.Depends), func(d dependency) bool { return d.Kind == l.Kind && d.arg() == l.Arg })
		if len(rest) == len(w.Depends) {
			continue
		}
		if !changed {
			state.Snoozes = maps.Clone(state.Snoozes)
			changed = true
		}
		w.Depends = rest
		if len(rest) == 0 {
			w.Depends = nil
		}
		state.Snoozes[l.Topic] = w
	}
	return state, changed
}

// publish writes the board to the service's store when the feed has changed
// since it last did: the cards as facts, and each card's requests. The
// store's hold engine answers at once, so on return the holds are those of
// the feed's state as it stands. A request of the owner's that the facts
// have met is forgotten here, between the two (forgetMet). The caller holds
// the feed's lock; a feed with no store (a test's, an older lab's) has no
// holds.
//
// Before the topic file has been read once the feed knows no cards, which
// says nothing about them: nothing is written, and the store's rows from
// before the restart stand, so a held card stays held.
func (f *topicFeed) publish() error {
	if f.store == nil || !(f.loaded || f.server == nil) {
		return nil
	}
	// Forgetting a request is a change of the feed's own, and a card's
	// leaving for good can follow from it: twice settles it.
	for range 3 {
		if f.published == f.revision+1 {
			return nil
		}
		topics := withContext(f.source.present(f.source.Topics, f.state, time.Now().UnixMilli()), f.state.Context)
		rev := f.revision
		if err := f.store.publishBoard(cardFacts(topics, f.state), func(lifted []liftedRow) ([]wakeRequest, error) {
			if next, changed := forgetMet(f.state, lifted); changed {
				if err := f.commit(next); err != nil {
					return nil, err
				}
			}
			return wakeRequests(topics, f.state), nil
		}); err != nil {
			return err
		}
		f.published = rev + 1
	}
	return nil
}

// asleep is whether the topic is asleep at now: by a time of its own
// (snooze.timedWake) or by a hold. The caller holds the feed's lock.
func (f *topicFeed) asleep(topic record, hash string, now int64) bool {
	id, _ := topic["id"].(string)
	if f.state.Snoozes[id].timedWake(topic, hash, now) > 0 {
		return true
	}
	if f.store == nil {
		return false
	}
	if err := f.publish(); err != nil {
		log.Printf("holds: the board could not be written to the store: %v", err)
	}
	g, err := f.store.given()
	if err != nil {
		log.Printf("holds: the store could not be read: %v", err)
		return false
	}
	return g.asleep(now)[id]
}

// boardTopic is the topic id as it stands on the board (the service's own
// cards among them), if it is there. The caller holds the feed's lock.
func (f *topicFeed) boardTopic(id string) (record, bool) {
	for _, t := range withContext(f.source.present(f.source.Topics, f.state, time.Now().UnixMilli()), f.state.Context) {
		if t["id"] == id {
			return t, true
		}
	}
	return nil, false
}
