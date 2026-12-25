// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"log"
	"os"
	"sync"
	"time"
)

// The topic strip's order is one order across the owner's devices (the
// owner, 2026-12-14: "Pippa and fold are just two views onto the same
// conversational flow"). Each pad writes when the owner chose a topic on it
// (its device table topic_selection); the service keeps the latest choice
// of each topic, whichever device made it, and writes it to every pad's
// chat database (topic_choice). The pad orders its strip most recently
// chosen first. The service's copy lives in a file of its own, so a restart
// keeps it even while a device is away.
type topicChoice struct {
	At     int64  `json:"at"`
	Device string `json:"device"`
}

type topicOrder struct {
	mu      sync.Mutex
	path    string // "" keeps it in memory (the lab)
	choices map[string]topicChoice
	version int
}

func openTopicOrder(path string) (*topicOrder, error) {
	o := &topicOrder{path: path, choices: map[string]topicChoice{}, version: 1}
	if path == "" {
		return o, nil
	}
	if err := readPrivate(path, &o.choices); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if o.choices == nil {
		o.choices = map[string]topicChoice{}
	}
	// Held to the clock (heldTime): a pad carries these on.
	held, now := false, time.Now()
	for topic, c := range o.choices {
		if heldTime(&c.At, now) {
			o.choices[topic] = c
			held = true
		}
	}
	if held {
		return o, save(path, o.choices)
	}
	return o, nil
}

// note takes a device's choices; a later one replaces what was known. It
// says whether the shared order changed.
func (o *topicOrder) note(device string, at map[string]int64) (bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	changed := false
	for topic, when := range at {
		if have, ok := o.choices[topic]; !ok || when > have.At {
			o.choices[topic] = topicChoice{At: when, Device: device}
			changed = true
		}
	}
	if !changed {
		return false, nil
	}
	o.version++
	if o.path == "" {
		return true, nil
	}
	return true, save(o.path, o.choices)
}

func (o *topicOrder) snapshot() (map[string]topicChoice, int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make(map[string]topicChoice, len(o.choices))
	for k, v := range o.choices {
		out[k] = v
	}
	return out, o.version
}

// takeTopicChoices reads this pad's choices from its device database, as
// they arrive, into the shared order, and writes the order to this pad's
// chat database when it changed. It says whether the shared order changed,
// so the caller can have it written to every other device's database too
// (Server.shareTopicOrder): a choice made on the Fold reaches Pippa's
// database at once, not when Pippa next syncs. The caller holds l.mu.
func (l *session) takeTopicChoices() (bool, error) {
	if l.order == nil || l.device == nil || !l.hasTable(l.device, "topic_selection") {
		return false, nil
	}
	// A selection dated ahead of the clock is not taken either (aheadOfClock):
	// ordering is only ever a convenience, but taken it would put that topic
	// first on every device, past the owner's own touches there, for as long
	// as it was ahead (the owner, 2026-12-18: "Why does tarnby work topic force
	// itself to the front?"), and the pad it came from is heard again as soon
	// as its clock is right.
	at := map[string]int64{}
	now := time.Now()
	for r := range l.device.db.Rows("SELECT topic_id, selected_at FROM topic_selection") {
		if err := r.Err(); err != nil {
			return false, err
		}
		if l.aheadOfClock("topic selection", r.Text(0), r.Int64(1), now) {
			continue
		}
		at[r.Text(0)] = r.Int64(1)
	}
	device := "lab"
	if l.user != nil {
		device = l.user.dev.ID
	}
	changed, err := l.order.note(device, at)
	if err != nil {
		return false, err
	}
	return changed, l.writeTopicChoices()
}

// writeTopicChoices writes the shared order to this pad's chat database
// when it holds an older version. The caller holds l.mu.
func (l *session) writeTopicChoices() error {
	if l.order == nil || l.chat == nil {
		return nil
	}
	choices, version := l.order.snapshot()
	if version == l.orderWritten || !l.hasTable(l.chat, "topic_choice") {
		return nil
	}
	for topic, c := range choices {
		if err := l.chat.db.Exec(`INSERT INTO topic_choice (topic_id, selected_at, device_id) VALUES (?, ?, ?)
			ON CONFLICT(topic_id) DO UPDATE SET selected_at = excluded.selected_at, device_id = excluded.device_id
			WHERE excluded.selected_at != topic_choice.selected_at OR excluded.device_id != topic_choice.device_id`, topic, c.At, c.Device); err != nil {
			return err
		}
	}
	l.orderWritten = version
	return nil
}

// shareTopicOrder writes the shared order to the database of every open
// session that holds an older version.
func (s *Server) shareTopicOrder() {
	for l := range s.eachOpenSession() { // l.mu held, session open
		err := l.writeTopicChoices()
		if err != nil {
			log.Printf("topic order: %v", err)
		}
	}
}
