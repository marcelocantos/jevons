// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"strconv"
	"testing"
	"time"
)

func overseerTopic(until time.Time) record {
	topic := record{"id": "lunch", "title": "Lunch", "state": "waiting_on_owner", "ask": "Where?", "options": []record{{"label": "Park", "send": "By the river."}}}
	if !until.IsZero() {
		topic["snooze_until"] = until.Format(time.RFC3339)
	}
	return topic
}

func TestAutomaticParkFollowsHandPickAndWake(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	now := time.Now()
	const title = "SELECT title FROM topic WHERE id='lunch'"
	const hidden = "SELECT CAST(snoozed_until>0 AS TEXT) FROM topic WHERE id='lunch'"
	a.dev.write(t, "INSERT INTO topic_pick VALUES(1,'lunch',100,'tap')")
	a.sync("device", a.dev)
	b.check(selectedSQL, "lunch")
	topic := record{"id": "lunch", "title": "Lunch", "state": "in_progress", "updated": now.Add(-time.Hour).Format(time.RFC3339),
		"auto_park": record{"until": now.Add(time.Hour).Format(time.RFC3339), "reason": "Worker reported"}}
	writeTopics(t, f.server, []record{topic})
	projectTopics(t, f.server)
	for _, pad := range []topicPad{a, b} {
		pad.check(selectedSQL, "lunch")
		pad.check(hidden, "0")
		pad.check(title, "Lunch")
	}
	b.dev.write(t, "INSERT INTO topic_pick VALUES(1,'',200,'tap')")
	b.sync("device", b.dev)
	a.check(hidden, "1")
	a.check(title, "Lunch — Worker reported")
	// A late tap from a pad that still had the card also wins.
	a.dev.write(t, "UPDATE topic_pick SET at=300 WHERE pk=1")
	a.sync("device", a.dev)
	b.check(selectedSQL, "lunch")
	b.check(hidden, "0")
	b.dev.write(t, "UPDATE topic_pick SET at=400 WHERE pk=1")
	b.sync("device", b.dev)
	a.check(hidden, "1")
	a.dev.write(t, "INSERT INTO snooze_wish VALUES(1,'lunch','',?,'')", now.UnixMilli())
	a.sync("device", a.dev)
	projectTopics(t, f.server)
	for _, pad := range []topicPad{a, b} {
		pad.check(hidden, "0")
		pad.check(title, "Lunch")
	}
}

func TestAutomaticParkRespectsTrialArrival(t *testing.T) {
	now := time.Now()
	card := record{"id": "t", "purpose": "try", "commit": "abcdef0", "state": "waiting_on_owner",
		"updated":   now.Add(-48 * time.Hour).Format(time.RFC3339),
		"auto_park": record{"until": now.Add(48 * time.Hour).Format(time.RFC3339), "reason": "Trial unchanged for a day"}}
	state := topicState{Trials: map[string]trial{trialKey(card): {Visible: true, VisibleSince: now}}}
	for _, elapsed := range []time.Duration{0, 24 * time.Hour, 49 * time.Hour} {
		until, _, _ := autoPark(card, state, now.Add(elapsed).UnixMilli())
		if (until > 0) != (elapsed == 24*time.Hour) {
			t.Fatalf("at %v after arrival got wake time %d", elapsed, until)
		}
	}
}

// The Overseer's snooze_until and the owner's own snooze are separate
// facts. The later time holds; waking ends the Overseer's snooze of that
// time, and a different time snoozes again.
func TestOverseerSnoozeWakeAt(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	nowMS := now.UnixMilli()
	hour := now.Add(time.Hour)
	day := now.Add(24 * time.Hour)
	topic := overseerTopic(hour)
	for name, c := range map[string]struct {
		w     snooze
		topic record
		want  time.Time
	}{
		"no snooze at all":                   {snooze{}, overseerTopic(time.Time{}), time.Time{}},
		"the Overseer's alone":               {snooze{}, topic, hour},
		"the owner's alone":                  {snooze{Until: day.UnixMilli(), Hash: "h"}, overseerTopic(time.Time{}), day},
		"the later one wins (owner)":         {snooze{Until: day.UnixMilli(), Hash: "h"}, topic, day},
		"the later one wins (Overseer)":      {snooze{Until: hour.UnixMilli(), Hash: "h"}, overseerTopic(day), day},
		"waking ends that time":              {snooze{Woke: hour.UnixMilli()}, topic, time.Time{}},
		"a new time snoozes again":           {snooze{Woke: hour.UnixMilli()}, overseerTopic(day), day},
		"a time already past":                {snooze{}, overseerTopic(now.Add(-time.Minute)), time.Time{}},
		"a changed ask ends the owner's":     {snooze{Until: day.UnixMilli(), Hash: "old"}, overseerTopic(time.Time{}), time.Time{}},
		"a changed ask keeps the Overseer's": {snooze{Until: day.UnixMilli(), Hash: "old"}, topic, hour},
	} {
		got := c.w.timedWake(c.topic, "h", nowMS)
		var want int64
		if !c.want.IsZero() {
			want = c.want.UnixMilli()
		}
		if got != want {
			t.Errorf("%s: wakeAt = %d, want %d", name, got, want)
		}
	}
	if overseerSnooze(record{"snooze_until": "Saturday"}) != 0 || overseerSnooze(record{"snooze_until": 5}) != 0 {
		t.Error("an unreadable snooze_until must mean none")
	}
}

func TestOverseerSnoozeHidesThenWakes(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	const snoozed = "SELECT CAST(snoozed_until AS TEXT) FROM topic WHERE id='lunch'"
	const hidden = "SELECT CAST(snoozed_until>0 AS TEXT) FROM topic WHERE id='lunch'"
	until := time.Now().Add(time.Hour).Truncate(time.Second)
	writeTopics(t, f.server, []record{overseerTopic(until)})
	projectTopics(t, f.server)
	want := strconv.FormatInt(until.UnixMilli(), 10)
	for _, p := range []topicPad{a, b} {
		p.check(snoozed, want)
	}

	// The owner snoozes it for longer: the later time wins.
	later := time.Now().Add(48 * time.Hour).UnixMilli()
	a.dev.write(t, "INSERT INTO snooze_wish VALUES(1,'lunch',?,?,'')", "until:"+strconv.FormatInt(later, 10), time.Now().UnixMilli())
	a.sync("device", a.dev)
	for _, p := range []topicPad{b, a} {
		p.check(snoozed, strconv.FormatInt(later, 10))
	}

	// The owner wakes it: shown, though the Overseer's time is still ahead.
	b.dev.write(t, "INSERT INTO snooze_wish VALUES(1,'lunch','',?,'')", time.Now().UnixMilli()+1)
	b.sync("device", b.dev)
	for _, p := range []topicPad{a, b} {
		p.check(snoozed, "0")
	}
	// An edit to the card that keeps the same time does not snooze it again.
	topic := overseerTopic(until)
	topic["summary"] = "Edited while woken."
	writeTopics(t, f.server, []record{topic})
	projectTopics(t, f.server)
	a.check(snoozed, "0")

	// A later Overseer snooze (a different time) is a new fact.
	again := until.Add(2 * time.Hour)
	writeTopics(t, f.server, []record{overseerTopic(again)})
	projectTopics(t, f.server)
	for _, p := range []topicPad{a, b} {
		p.check(snoozed, strconv.FormatInt(again.UnixMilli(), 10))
	}
	// Clearing the field brings it back.
	writeTopics(t, f.server, []record{overseerTopic(time.Time{})})
	projectTopics(t, f.server)
	for _, p := range []topicPad{a, b} {
		p.check(hidden, "0")
	}
}

func TestOverseerSnoozeEndsByTheClock(t *testing.T) {
	f := newFakeT3(t)
	a, _ := twoPads(t, f)
	until := time.Now().Add(2 * time.Second).Truncate(time.Second).Add(time.Second)
	writeTopics(t, f.server, []record{overseerTopic(until)})
	projectTopics(t, f.server)
	// Snoozed, if the snooze was still running when it was read. It is
	// projected by the real clock, which on a busy machine can pass a time
	// 1 to 3 s ahead before the test looks; the check is made only when the
	// clock, read after the topic was read, is still short of it (so the
	// projection, made before that, was too).
	a.sync("chat", a.chat)
	if got := a.chat.scalar(t, "SELECT CAST(snoozed_until>0 AS TEXT) FROM topic WHERE id='lunch'"); got != "1" && time.Now().Before(until) {
		t.Fatalf("the snooze, with %v to run, is shown as %q", time.Until(until), got)
	}
	waitUntil(t, "the snooze ends by itself", func() bool {
		projectTopics(t, f.server)
		a.sync("chat", a.chat)
		return a.chat.scalar(t, "SELECT CAST(snoozed_until AS TEXT) FROM topic WHERE id='lunch'") == "0"
	})
}

func finishedCard(id string, updated, expires time.Time) record {
	stamp := expires.Format(time.RFC3339)
	return record{"id": id, "title": id, "state": "in_progress", "updated": updated.Format(time.RFC3339),
		"auto_park": record{"until": stamp, "expires": stamp, "reason": "Worker reported"}}
}

// A card parked because its work finished says when it goes, and then is
// gone from every pad: a topic waiting for it wakes. The owner's hand pick
// or Wake keeps it, whatever the time.
func TestFinishedCardGoesWhenItsTimeIsUp(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	now := time.Now().Truncate(time.Second)
	const there = "SELECT CAST(COUNT(*) AS TEXT) FROM topic WHERE id='lunch'"
	const hidden = "SELECT CAST(snoozed_until>0 AS TEXT) FROM topic WHERE id='lunch'"
	const goes = "SELECT CAST(expires_at AS TEXT) || ' ' || CAST(snoozed_until AS TEXT) FROM topic WHERE id='lunch'"
	const dinnerWaits = "SELECT CAST(count(*) AS TEXT) FROM hold WHERE topic='dinner' AND until=0"
	write := func(expires time.Time) {
		t.Helper()
		writeTopics(t, f.server, []record{finishedCard("lunch", now.Add(-time.Hour), expires),
			{"id": "dinner", "title": "Dinner", "state": "in_progress", "depends_on": dependsOn("lunch")}})
		projectTopics(t, f.server)
	}
	ahead, past := now.Add(time.Hour), now.Add(-time.Minute)
	write(ahead)
	for _, pad := range []topicPad{a, b} {
		pad.check(goes, fmt.Sprint(ahead.UnixMilli(), " ", ahead.UnixMilli()))
		pad.check(dinnerWaits, "1")
	}
	write(past)
	for _, pad := range []topicPad{a, b} {
		pad.check(there, "0")
		pad.check(dinnerWaits, "0")
	}
	// A card the owner has open is never taken away; it goes when they leave it.
	write(ahead)
	a.dev.write(t, "INSERT INTO topic_pick VALUES(1,'lunch',100,'tap')")
	a.sync("device", a.dev)
	write(past)
	for _, pad := range []topicPad{a, b} {
		pad.check(there, "1")
		pad.check(goes, "0 0")
	}
	b.dev.write(t, "INSERT INTO topic_pick VALUES(1,'',200,'tap')")
	b.sync("device", b.dev)
	a.check(there, "0")
	// Wake ends the expiry with the park.
	write(ahead)
	a.check(hidden, "1")
	a.dev.write(t, "INSERT INTO snooze_wish VALUES(1,'lunch','',?,'')", time.Now().UnixMilli())
	a.sync("device", a.dev)
	projectTopics(t, f.server)
	b.check(hidden, "0")
	write(past)
	for _, pad := range []topicPad{a, b} {
		pad.check(there, "1")
		pad.check(goes, "0 0")
	}
}

// What expires and what does not, by the facts alone.
func TestOnlyFinishedWorkExpires(t *testing.T) {
	now := time.Now()
	at := now.UnixMilli()
	past := now.Add(-time.Minute)
	gone := func(card record, state topicState) bool {
		_, _, gone := autoPark(card, state, at)
		return gone
	}
	card := finishedCard("c", now.Add(-time.Hour), past)
	if !gone(card, topicState{}) {
		t.Fatal("a finished card past its time is still there")
	}
	edit := func(key string, value any) record {
		c := finishedCard("c", now.Add(-time.Hour), past)
		c[key] = value
		return c
	}
	trial := edit("state", "waiting_on_owner")
	trial["auto_park"].(record)["reason"] = "Trial unchanged for a day"
	unreadable := edit("auto_park", record{"until": past.Format(time.RFC3339), "expires": "soon", "reason": "Worker reported"})
	for name, c := range map[string]struct {
		card  record
		state topicState
	}{
		"picked by hand":             {card, topicState{Selection: pick{ID: "c"}}},
		"woken":                      {card, topicState{Snoozes: map[string]snooze{"c": {At: at}}}},
		"snoozed by the owner":       {card, topicState{Snoozes: map[string]snooze{"c": {At: 1, Until: at + 1000}}}},
		"waiting, by the owner":      {card, topicState{Snoozes: map[string]snooze{"c": {At: 1, Depends: []dependency{{Topic: "x", Kind: snoozeUntilResolved}}}}}},
		"a theme":                    {edit("kind", "theme"), topicState{}},
		"snoozed until a time":       {edit("snooze_until", now.Add(time.Hour).Format(time.RFC3339)), topicState{}},
		"waiting for another topic":  {edit("depends_on", dependsOn("x")), topicState{}},
		"asking the owner":           {edit("state", "waiting_on_owner"), topicState{}},
		"a build trial":              {trial, topicState{}},
		"no time it expires at":      {edit("auto_park", record{"until": past.Format(time.RFC3339), "reason": "Worker reported"}), topicState{}},
		"a time that cannot be read": {unreadable, topicState{}},
	} {
		if gone(c.card, c.state) {
			t.Errorf("%s: the card was taken away", name)
		}
	}
	// The topic under discussion stays, though its time is up.
	if left := (topicFile{Focus: "c"}).present([]record{card}, topicState{}, at); len(left) != 1 {
		t.Error("the topic under discussion was taken away")
	}
}

// The snoozed list is bounded by the rule, not by luck: however long cards
// keep finishing, no more are put away than finish within one expiry.
func TestFinishedCardsLeaveASteadyList(t *testing.T) {
	const every, keep = 6 * time.Hour, 72 * time.Hour
	start := time.Now()
	var topics []record
	most := 0
	for i := range 400 {
		now := start.Add(time.Duration(i) * every)
		topics = append(topics, finishedCard(fmt.Sprint("card-", i), now.Add(-time.Hour), now.Add(keep)))
		left := topicFile{}.present(topics, topicState{}, now.UnixMilli())
		for _, c := range left {
			if until, _, _ := autoPark(c, topicState{}, now.UnixMilli()); until == 0 {
				t.Fatalf("after %d cards %v came back instead of going", i+1, c["id"])
			}
		}
		most = max(most, len(left))
	}
	if limit := int(keep / every); most != limit {
		t.Fatalf("the list reached %d cards, want it steady at %d", most, limit)
	}
}
