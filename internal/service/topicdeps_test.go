// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"strings"
	"testing"
	"time"
)

func dependencyTopics(extra ...record) []record {
	lunch := overseerTopic(time.Time{})
	dinner := record{"id": "dinner", "title": "Dinner", "state": "in_progress"}
	for _, e := range extra {
		for k, v := range e {
			if e["id"] == "dinner" {
				dinner[k] = v
			} else if k != "id" {
				lunch[k] = v
			}
		}
	}
	return []record{lunch, dinner}
}

// What a pad is given: whether a hold keeps lunch asleep, and its words.
const (
	lunchSnoozed = "SELECT CAST(count(*) AS TEXT) FROM hold WHERE topic='lunch' AND until=0"
	lunchWaits   = "SELECT coalesce(group_concat(reason || '|' || waits_for), '') FROM hold WHERE topic='lunch'"
	waitsDinner  = "until “Dinner” is done|dinner"
	lunchBack    = "SELECT coalesce(group_concat(back), '') FROM hold_lifted WHERE topic='lunch'"
)

func dependsOn(id string) []any {
	return []any{record{"topic": id, "kind": snoozeUntilResolved}}
}

// The owner snoozes one topic until another is resolved, from a pad. It
// stands while the Overseer rewrites the file, ends when the other topic is
// retired or done, and is not set on a topic already resolved.
func TestOwnerSnoozesUntilResolved(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	write := func(topics []record) {
		writeTopics(t, f.server, topics)
		projectTopics(t, f.server)
	}
	wish := func(choice string, at int64) {
		a.dev.write(t, "INSERT OR REPLACE INTO snooze_wish VALUES(1,'lunch',?,?,'')", choice, at)
		a.sync("device", a.dev)
	}
	at := time.Now().UnixMilli()

	write(dependencyTopics())
	wish("after:dinner", at)
	for _, p := range []topicPad{a, b} {
		p.check(lunchSnoozed, "1")
		p.check(lunchWaits, waitsDinner)
	}
	// The Overseer writing the file again does not lose it.
	write(dependencyTopics(record{"id": "lunch", "summary": "Edited."}, record{"id": "dinner", "state": "result_ready"}))
	b.check(lunchSnoozed, "1")
	// Waking it ends it.
	wish("", at+1)
	a.check(lunchSnoozed, "0")
	a.check(lunchWaits, "")

	// Retiring the other topic wakes it, for good: the id coming back
	// does not snooze it again.
	wish("after:dinner", at+2)
	a.check(lunchSnoozed, "1")
	write(dependencyTopics()[:1])
	for _, p := range []topicPad{a, b} {
		p.check(lunchSnoozed, "0")
		p.check(lunchWaits, "")
	}
	write(dependencyTopics())
	b.check(lunchSnoozed, "0")

	// Done counts as resolved, both when it happens and when asked for.
	wish("after:dinner", at+3)
	a.check(lunchSnoozed, "1")
	write(dependencyTopics(record{"id": "dinner", "state": "done"}))
	a.check(lunchSnoozed, "0")
	wish("after:dinner", at+4)
	a.check(lunchSnoozed, "0")
	// Nor can a topic wait for itself, or for one which is not there.
	write(dependencyTopics())
	wish("after:lunch", at+5)
	wish("after:breakfast", at+6)
	a.check(lunchSnoozed, "0")
}

// The Overseer's dependency, its own time with it, and the two sides
// together.
func TestOverseerSnoozesUntilResolved(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	write := func(topics []record) {
		writeTopics(t, f.server, topics)
		projectTopics(t, f.server)
	}
	write(dependencyTopics(record{"id": "lunch", "depends_on": dependsOn("dinner")}))
	for _, p := range []topicPad{a, b} {
		p.check(lunchSnoozed, "1")
		p.check(lunchWaits, waitsDinner)
	}
	write(dependencyTopics(record{"id": "lunch", "depends_on": dependsOn("dinner")})[:1])
	a.check(lunchSnoozed, "0")

	// The owner waking it ends it, through later edits of the card.
	write(dependencyTopics(record{"id": "lunch", "depends_on": dependsOn("dinner")}))
	a.dev.write(t, "INSERT INTO snooze_wish VALUES(1,'lunch','',?,'')", time.Now().UnixMilli())
	a.sync("device", a.dev)
	a.check(lunchSnoozed, "0")
	write(dependencyTopics(record{"id": "lunch", "depends_on": dependsOn("dinner"), "summary": "Edited."}))
	b.check(lunchSnoozed, "0")

	// A circle, one side from each, hides neither.
	write(dependencyTopics(record{"id": "dinner", "depends_on": dependsOn("lunch")}))
	b.dev.write(t, "INSERT INTO snooze_wish VALUES(1,'lunch','after:dinner',?,'')", time.Now().UnixMilli()+1)
	b.sync("device", b.dev)
	b.check(lunchSnoozed, "0")
	b.check("SELECT CAST(count(*) AS TEXT) FROM hold WHERE topic='dinner' AND until=0", "1")
}

// The Overseer's dependency with its own time beside it: the card comes
// back at the first of the two. The dependency is a hold, and the time is
// that hold's deadline.
func TestDependencyWakeAt(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	hour := now.Add(time.Hour)
	with := func(until time.Time) record {
		topic := overseerTopic(until)
		topic["depends_on"] = dependsOn("dinner")
		return topic
	}
	open := record{"id": "dinner", "state": "in_progress"}
	closed := record{"id": "dinner", "state": "done"}
	for name, c := range map[string]struct {
		topic, other record
		held         bool
		until        int64
	}{
		"no time":                     {with(time.Time{}), open, true, 0},
		"the time first":              {with(hour), open, true, hour.UnixMilli()},
		"resolved before the time":    {with(hour), closed, false, 0},
		"the time passed, unresolved": {with(now.Add(-time.Minute)), open, false, 0},
		"resolved":                    {with(time.Time{}), closed, false, 0},
	} {
		g := boardHolds(t, []record{c.topic, c.other}, topicState{})
		if got := g.asleep(now.UnixMilli())["lunch"]; got != c.held {
			t.Errorf("%s: held = %v, want %v (holds %+v)", name, got, c.held, g.Holds)
		}
		if c.held && (len(g.Holds) != 1 || g.Holds[0].Until != c.until || g.Holds[0].WaitsFor != "dinner") {
			t.Errorf("%s: the hold is %+v, want it to wait for dinner until %d", name, g.Holds, c.until)
		}
		// The time is the dependency's deadline, never a snooze of its own.
		if got := (snooze{}).timedWake(c.topic, "h", now.UnixMilli()); got != 0 {
			t.Errorf("%s: snoozed by time until %d, though it waits for a topic", name, got)
		}
	}
}

// A card back from a dependency says why, on every pad: when the Overseer's
// script finishes the other card and takes the dependency off this one in
// the same write (record.cjs wakeWaiting), and when the owner's own is met.
// `jevons why` says the same of it.
func TestCardBackFromADependencySaysWhy(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	write := func(topics []record) {
		t.Helper()
		writeTopics(t, f.server, topics)
		projectTopics(t, f.server)
	}
	write(dependencyTopics(record{"id": "lunch", "depends_on": dependsOn("dinner")}))
	for _, p := range []topicPad{a, b} {
		p.check(lunchSnoozed, "1")
		p.check(lunchBack, "")
	}
	held, err := f.server.why(WhyCommand{Topic: "lunch"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{": asleep", "held until “Dinner” is done", "snooze_until_resolved dinner, asked by the overseer", "name=Dinner  resolved=0"} {
		if !strings.Contains(held.Text, want) {
			t.Errorf("why does not say %q:\n%s", want, held.Text)
		}
	}
	write(dependencyTopics(record{"id": "dinner", "state": "done"}))
	for _, p := range []topicPad{a, b} {
		p.check(lunchSnoozed, "0")
		p.check(lunchBack, "“Dinner” is done")
	}
	back, err := f.server.why(WhyCommand{Topic: "Lunch"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(back.Text, ": awake") || !strings.Contains(back.Text, "back because “Dinner” is done") {
		t.Errorf("why does not say why it is back:\n%s", back.Text)
	}

	// The owner's own, from a pad. Putting the card away again ends what
	// it said of the last time it came back.
	write(dependencyTopics())
	a.dev.write(t, "INSERT OR REPLACE INTO snooze_wish VALUES(1,'lunch','after:dinner',?,'')", time.Now().UnixMilli())
	a.sync("device", a.dev)
	b.check(lunchSnoozed, "1")
	b.check(lunchBack, "")
	write(dependencyTopics(record{"id": "dinner", "state": "done"}))
	for _, p := range []topicPad{a, b} {
		p.check(lunchSnoozed, "0")
		p.check(lunchBack, "“Dinner” is done")
	}
}

// A card that asks for a kind of condition this build does not know is not
// held: it stays up and says why, and the card beside it is held as ever.
func TestCardWithAnUnknownConditionStaysAndSaysSo(t *testing.T) {
	f := newFakeT3(t)
	a, _ := twoPads(t, f)
	topics := dependencyTopics(record{"id": "lunch", "depends_on": []any{record{"topic": "dinner", "kind": "until_tuesday"}}})
	topics = append(topics, record{"id": "supper", "title": "Supper", "state": "in_progress", "depends_on": dependsOn("dinner")})
	writeTopics(t, f.server, topics)
	projectTopics(t, f.server)
	a.check("SELECT CAST(count(*) AS TEXT) FROM hold WHERE topic='lunch'", "0")
	a.check("SELECT CAST(wake_problem LIKE '%cannot tell when%until_tuesday%It stays here.' AS TEXT) FROM topic WHERE id='lunch'", "1")
	a.check("SELECT reason FROM hold WHERE topic='supper'", "until “Dinner” is done")
	a.check("SELECT wake_problem FROM topic WHERE id='supper'", "")
}
