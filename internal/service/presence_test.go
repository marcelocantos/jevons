// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"log"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

func TestResolvePresence(t *testing.T) {
	mac := func(source, state string, confidence float64) presenceFact {
		return presenceFact{Context: presenceMac, Source: source, State: state, Since: 7, Confidence: confidence}
	}
	for name, c := range map[string]struct {
		facts []presenceFact
		want  string
	}{
		"nothing reports it":                        {nil, ""},
		"the Mac's own input says present":          {[]presenceFact{mac(sourceMacInput, presencePresent, 0.9)}, presencePresent},
		"the Mac's own input says away":             {[]presenceFact{mac(sourceMacInput, presenceAway, 0.7)}, presenceAway},
		"the Mac cannot be read":                    {[]presenceFact{mac(sourceMacInput, presenceUnknown, 0)}, presenceUnknown},
		"a phone may not say present of the Mac":    {[]presenceFact{mac("fold_bluetooth", presencePresent, 1)}, presenceUnknown},
		"nor outvote the Mac saying away":           {[]presenceFact{mac("fold_bluetooth", presencePresent, 1), mac(sourceMacInput, presenceAway, 0.7)}, presenceAway},
		"a surer away from elsewhere holds":         {[]presenceFact{mac(sourceMacInput, presencePresent, 0.9), mac("fold_in_car", presenceAway, 0.95)}, presenceAway},
		"a less sure away does not":                 {[]presenceFact{mac(sourceMacInput, presencePresent, 0.9), mac("fold_guess", presenceAway, 0.5)}, presencePresent},
		"equally sure claims resolve to away":       {[]presenceFact{mac(sourceMacInput, presencePresent, 0.9), mac("fold_in_car", presenceAway, 0.9)}, presenceAway},
		"the order of the facts changes nothing":    {[]presenceFact{mac("fold_in_car", presenceAway, 0.9), mac(sourceMacInput, presencePresent, 0.9)}, presenceAway},
		"an unknown fact takes nothing from away":   {[]presenceFact{mac(sourceMacInput, presenceAway, 0.7), mac("fold_guess", presenceUnknown, 0)}, presenceAway},
		"nor may a phone's car source, by any name": {[]presenceFact{mac(sourceCarBluetooth+":fold", presencePresent, 1)}, presenceUnknown},
	} {
		got := ""
		for _, context := range resolvePresence(c.facts) {
			if context.Context == presenceMac {
				got = context.State
			}
		}
		if got != c.want {
			t.Errorf("%s: the Mac is %q, want %q", name, got, c.want)
		}
	}
	// Each context is resolved by itself, and named in order.
	got := resolvePresence([]presenceFact{{Context: "home", Source: "fold_geofence", State: presenceAway, Confidence: 0.8}, mac(sourceMacInput, presencePresent, 0.9)})
	if len(got) != 2 || got[0].Context != "home" || got[0].State != presenceAway || got[1].Context != presenceMac || got[1].State != presencePresent || got[1].Since != 7 {
		t.Fatalf("two contexts resolved as %+v", got)
	}
}

func TestSilentCarClaimExpiresAndNewSnapshotWins(t *testing.T) {
	p, err := openPresence(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.close() })
	now := time.Now().UnixMilli()
	p.now = func() int64 { return now }
	f := &topicFeed{}
	if err := f.followStore(p); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(
		p.put(presenceFact{Context: presenceCar, Source: sourceCarBluetooth + ":live", State: presenceAway, Since: now, Confidence: 0.6}),
		p.put(presenceFact{Context: presenceCar, Source: sourceCarBluetooth + ":silent", State: presencePresent, Since: now - 60_000, Confidence: 0.9, Expires: now + 1000}),
	); err != nil {
		t.Fatal(err)
	}
	before := f.publishLogged()
	now += 1001
	if err := p.expirePresence(); err != nil {
		t.Fatal(err)
	}
	after := f.publishLogged()
	if len(before.Contexts) != 1 || before.Contexts[0].State != presencePresent || len(after.Contexts) != 1 ||
		after.Contexts[0].State != presenceAway || before.Revision >= after.Revision {
		t.Fatalf("the expired claim or the snapshot won: before %+v, after %+v", before, after)
	}
}

func TestMacFactFollowsTheOwnersHands(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	var fact presenceFact
	step := func(after time.Duration, a MacActivity, err error) presenceFact {
		now = now.Add(after)
		fact = macFact(fact, a, err, now)
		return fact
	}
	want := func(what, state, signal string, since time.Time) {
		t.Helper()
		if fact.Context != presenceMac || fact.Source != sourceMacInput || fact.State != state || fact.Signal != signal || fact.Since != since.UnixMilli() {
			t.Fatalf("%s: %+v, want %s by %s since %d", what, fact, state, signal, since.UnixMilli())
		}
	}
	// The service starts with nobody at the Mac for an hour.
	step(0, MacActivity{Idle: time.Hour}, nil)
	want("idle at start", presenceAway, "idle", now)
	left := now
	// A key is pressed: present, since the key and not since the probe.
	step(time.Minute, MacActivity{Idle: 400 * time.Millisecond}, nil)
	arrived := now.Add(-400 * time.Millisecond)
	want("a key", presencePresent, "input", arrived)
	if fact.Since == left.UnixMilli() {
		t.Fatal("arriving kept the time of leaving")
	}
	// Reading at the desk for four minutes is still being there.
	step(4*time.Minute, MacActivity{Idle: 4 * time.Minute}, nil)
	want("four idle minutes", presencePresent, "input", arrived)
	// Five is not.
	step(time.Minute, MacActivity{Idle: macLeaveAfter}, nil)
	want("five idle minutes", presenceAway, "idle", now)
	// Input from three minutes ago does not bring an away owner back...
	step(time.Second, MacActivity{Idle: 3 * time.Minute}, nil)
	if fact.State != presenceAway {
		t.Fatalf("stale input made the owner present: %+v", fact)
	}
	// ...and a key does. Locking the screen is away at once.
	step(time.Second, MacActivity{Idle: time.Second}, nil)
	want("a key again", presencePresent, "input", now.Add(-time.Second))
	step(time.Second, MacActivity{Idle: time.Second, Locked: true}, nil)
	want("locked", presenceAway, "locked", now)
	// Typing the password at the locked screen is not yet being there.
	step(time.Second, MacActivity{Idle: 0, Locked: true}, nil)
	want("typing at the lock", presenceAway, "locked", now.Add(-time.Second))
	step(time.Second, MacActivity{Idle: 0}, nil)
	want("unlocked", presencePresent, "input", now)
	step(time.Second, MacActivity{Idle: time.Second, DisplayOff: true}, nil)
	want("display off", presenceAway, "display_off", now)
	// An owner who went quiet and then locked the screen is known to have
	// gone, and a locked Mac that wakes untouched says no less.
	step(time.Second, MacActivity{Idle: 0}, nil)
	step(macLeaveAfter, MacActivity{Idle: macLeaveAfter}, nil)
	want("quiet", presenceAway, "idle", now)
	step(time.Minute, MacActivity{Idle: macLeaveAfter + time.Minute, Locked: true}, nil)
	want("quiet, then locked", presenceAway, "locked", now)
	locked := now
	step(time.Minute, MacActivity{Idle: macLeaveAfter + 2*time.Minute}, nil)
	want("unlocked by nobody", presenceAway, "locked", locked)
	// A Mac that cannot be read says nothing either way.
	step(time.Second, MacActivity{}, errors.New("no session"))
	want("unreadable", presenceUnknown, "unreadable", now)
	if fact.Confidence != 0 {
		t.Fatalf("an unreadable Mac is sure of something: %+v", fact)
	}
}

// A consumer is told rows, and only when they change: the resolver, and
// any other subscriber, here one that counts.
func TestPresenceStoreTellsItsSubscribers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "presence.db")
	p, err := openPresence(path)
	if err != nil {
		t.Fatal(err)
	}
	var told [][]record
	if err := p.subscribe("SELECT context, state, source FROM presence ORDER BY context", func(_ *sqlpipe.Database, rows []record) error {
		told = append(told, rows)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(told) != 1 || len(told[0]) != 0 {
		t.Fatalf("a new subscriber was told %v, want the rows as they stand: none", told)
	}
	away := presenceFact{Context: presenceMac, Source: sourceMacInput, State: presenceAway, Since: 10, Confidence: 0.95, Signal: "locked"}
	if err := p.put(away); err != nil {
		t.Fatal(err)
	}
	wantRows := []record{{"context": presenceMac, "state": presenceAway, "source": sourceMacInput}}
	if len(told) != 2 || !reflect.DeepEqual(told[1], wantRows) {
		t.Fatalf("after the Mac's fact the subscriber had been told %v", told)
	}
	// The same state seen the same way is the same fact: its time stands,
	// nobody is told. (What was seen changing is a change: macFact.)
	again := away
	again.Since, again.Confidence = 99, 0.5
	if err := p.put(again); err != nil {
		t.Fatal(err)
	}
	rows, err := p.read()
	if err != nil {
		t.Fatal(err)
	}
	if len(told) != 2 || len(rows.Facts) != 1 || rows.Facts[0] != away {
		t.Fatalf("an unchanged state told %d times and left %+v", len(told), rows.Facts)
	}
	if want := []presenceContext{{presenceMac, presenceAway, 10, sourceMacInput, 0.95, 0}}; !reflect.DeepEqual(rows.Contexts, want) {
		t.Fatalf("the resolver wrote %+v, want %+v", rows.Contexts, want)
	}
	// Another source may only say away of the Mac, and a surer away holds
	// over the Mac's own present.
	if err := errors.Join(p.put(presenceFact{Context: presenceMac, Source: sourceMacInput, State: presencePresent, Since: 20, Confidence: 0.9, Signal: "input"}),
		p.put(presenceFact{Context: presenceMac, Source: "fold_in_car", State: presenceAway, Since: 30, Confidence: 0.95})); err != nil {
		t.Fatal(err)
	}
	if n := len(told); n != 4 || told[2][0]["state"] != presencePresent || told[3][0]["state"] != presenceAway || told[3][0]["source"] != "fold_in_car" {
		t.Fatalf("the subscriber was told %v", told)
	}
	// The rows are in the database, not in the process: a new one reads them.
	if err := p.close(); err != nil {
		t.Fatal(err)
	}
	if err := p.put(away); err == nil {
		t.Fatal("a closed store took a fact")
	}
	p, err = openPresence(path)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	if rows, err = p.read(); err != nil || len(rows.Facts) != 2 || len(rows.Contexts) != 1 || rows.Contexts[0].State != presenceAway {
		t.Fatalf("reopened, the store holds %+v (%v)", rows, err)
	}
}

func TestNeedsPresenceWakeAt(t *testing.T) {
	now := time.Now().UnixMilli()
	card := record{"id": "sudo", "state": "waiting_on_owner", needsPresence: presenceMac}
	need := dependency{Kind: needsPresence, Context: presenceMac}
	if got := overseerDependencies(card); !reflect.DeepEqual(got, []dependency{need}) {
		t.Fatalf("the card's dependencies are %+v", got)
	}
	// What the Mac's own source said last, as its fact in the store.
	mac := func(state, signal string) []presenceFact {
		return []presenceFact{{Context: presenceMac, Source: sourceMacInput, State: state, Since: 1, Confidence: 0.9, Signal: signal}}
	}
	away, quiet, present := mac(presenceAway, "locked"), mac(presenceAway, "idle"), mac(presencePresent, "input")
	timed := func(at time.Time) record {
		c := record{"id": "sudo", needsPresence: presenceMac, "snooze_until": at.Format(time.RFC3339)}
		return c
	}
	picked := topicState{Selection: pick{ID: "sudo", At: 5, How: "tap"}}
	for name, c := range map[string]struct {
		topic    record
		state    topicState
		presence []presenceFact
		held     bool
	}{
		"away":                        {card, topicState{}, away, true},
		"quiet":                       {card, topicState{}, quiet, true},
		"present":                     {card, topicState{}, present, false},
		"a context nothing reports":   {card, topicState{}, nil, false},
		"a Mac that cannot be read":   {card, topicState{}, mac(presenceUnknown, "unreadable"), false},
		"away, and the owner woke it": {card, topicState{Snoozes: map[string]snooze{"sudo": {At: 1, WokeOn: []dependency{need}}}}, away, false},
		// The owner who locks the Mac, or whose display goes off, has left:
		// the card they last opened goes too (the owner, 2026-12-25, locked
		// the Mac with the card open and it stayed).
		"locked, with the card open":      {card, picked, away, true},
		"display off, with the card open": {card, picked, mac(presenceAway, "display_off"), true},
		// Only a quiet keyboard leaves the open card: they may be reading it.
		"quiet, with the card open": {card, picked, quiet, false},
		// A source that says away without saying it only guessed is believed.
		"away by another source, with the card open": {card, picked, []presenceFact{{Context: presenceMac, Source: "fold", State: presenceAway, Since: 1, Confidence: 0.8}}, true},
		"away, selected only by a message":           {card, topicState{Selection: pick{ID: "sudo", At: 5, How: "message"}}, quiet, true},
		"away, another card open":                    {card, topicState{Selection: pick{ID: "other", At: 5, How: "tap"}}, quiet, true},
		"away, its time still ahead":                 {timed(time.Now().Add(time.Hour)), topicState{}, away, true},
		"away, its time passed":                      {timed(time.Now().Add(-time.Hour)), topicState{}, away, false},
		"no need of the owner anywhere":              {record{"id": "sudo"}, topicState{}, away, false},
	} {
		g := boardHolds(t, []record{c.topic}, c.state, c.presence...)
		if got := g.asleep(now)["sudo"]; got != c.held {
			t.Errorf("%s: held = %v, want %v (holds %+v)", name, got, c.held, g.Holds)
		}
		if c.held && (len(g.Holds) != 1 || g.Holds[0].Reason != "until you're at the Mac" || g.Holds[0].Back != "you're at the Mac" || g.Holds[0].WaitsFor != "") {
			t.Errorf("%s: it says it waits for %+v", name, g.Holds)
		}
		if name == "away" && g.Holds[0].Until != 0 {
			t.Errorf("away: held until %d, want no time to wake at", g.Holds[0].Until)
		}
		// Where the owner is never snoozes a card by time.
		if got := c.state.Snoozes["sudo"].timedWake(c.topic, "", now); got != 0 {
			t.Errorf("%s: snoozed by time until %d", name, got)
		}
	}
	// A card that waits for the owner is not also parked for being quiet.
	parked := record{"id": "sudo", "state": "in_progress", needsPresence: presenceMac, "updated": time.Now().Add(-48 * time.Hour).Format(time.RFC3339),
		"auto_park": record{"until": time.Now().Add(time.Hour).Format(time.RFC3339), "reason": "No update for a day"}}
	if until, _, _ := autoPark(parked, topicState{}, now); until != 0 {
		t.Fatalf("a card that needs the owner at the Mac was parked until %d", until)
	}
}

// The whole path: the Mac's probe writes a fact to the store, and both
// pads' cards and presence rows follow from the rows alone.
func TestCardWaitsForTheOwnerAtTheMac(t *testing.T) {
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	// What a pad is given of the card: its row's own snooze (none: it is
	// held, not snoozed by a time), the words of what holds it, and the
	// words of why it is back.
	const snoozed = `SELECT CAST(t.snoozed_until AS TEXT) || '|' ||
		coalesce((SELECT group_concat(reason) FROM hold WHERE topic = t.id AND until = 0), '') || '|' ||
		coalesce((SELECT group_concat(back) FROM hold_lifted WHERE topic = t.id), '') FROM topic t WHERE t.id='sudo'`
	const asleep, shown, back = "0|until you're at the Mac|", "0||", "0||you're at the Mac"
	const mac = "SELECT state || '|' || source FROM presence WHERE context='mac'"
	const fact = "SELECT state || '|' || signal FROM presence_fact WHERE context='mac' AND source='mac_input'"
	topics := []record{
		{"id": "sudo", "title": "Install the helper", "state": "waiting_on_owner", "ask": "Run it?", needsPresence: presenceMac},
		{"id": "lunch", "title": "Lunch", "state": "in_progress"},
	}
	writeTopics(t, f.server, topics)
	projectTopics(t, f.server)
	// Nothing reports the Mac yet: the card is shown, not kept back.
	for _, p := range []topicPad{a, b} {
		p.check(snoozed, shown)
		p.check("SELECT CAST(count(*) AS TEXT) FROM presence", "0")
	}

	var mu sync.Mutex
	hands := MacActivity{Idle: time.Hour}
	set := func(to MacActivity) {
		mu.Lock()
		hands = to
		mu.Unlock()
	}
	f.server.presencePoll = 5 * time.Millisecond
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	f.server.UseMacPresence(ctx, func(bool) (MacActivity, error) {
		mu.Lock()
		defer mu.Unlock()
		return hands, nil
	})
	// The pads follow the store: wait for the rows, not for a time.
	settle := func(state string) {
		t.Helper()
		waitUntil(t, "the store says the Mac is "+state, func() bool {
			rows, err := f.server.store.read()
			if err != nil {
				t.Fatal(err)
			}
			return len(rows.Contexts) == 1 && rows.Contexts[0].State == state
		})
		projectTopics(t, f.server)
	}
	settle(presenceAway)
	for _, p := range []topicPad{a, b} {
		p.check(snoozed, asleep)
		p.check(mac, "away|mac_input")
		p.check(fact, "away|idle")
		p.check("SELECT CAST(snoozed_until AS TEXT) FROM topic WHERE id='lunch'", "0")
	}
	// A pad that is not connected is given the same rows.
	set(MacActivity{Idle: time.Second})
	settle(presencePresent)
	for _, p := range []topicPad{a, b} {
		p.check(snoozed, back)
		p.check(mac, "present|mac_input")
		p.check(fact, "present|input")
	}
	// They open the card on the phone, lock the screen and go: the card
	// goes with them, off both pads, though it is the one they had open.
	b.dev.write(t, "INSERT INTO topic_pick VALUES(1,'sudo',?,'tap')", time.Now().UnixMilli())
	b.sync("device", b.dev)
	a.check("SELECT topic_id || '|' || how FROM topic_selected", "sudo|tap")
	set(MacActivity{Idle: time.Second, Locked: true})
	settle(presenceAway)
	for _, p := range []topicPad{a, b} {
		p.check(snoozed, asleep)
		p.check(fact, "away|locked")
	}
	// Back, and then only quiet: the open card stays, for they may be
	// reading it. The display then goes off with no input at all, which
	// the probe still reads, and the card goes.
	set(MacActivity{Idle: time.Second})
	settle(presencePresent)
	a.check(snoozed, back)
	set(MacActivity{Idle: time.Hour})
	settle(presenceAway)
	for _, p := range []topicPad{a, b} {
		p.check(fact, "away|idle")
		p.check(snoozed, shown)
	}
	set(MacActivity{Idle: time.Hour, DisplayOff: true})
	waitUntil(t, "the store says the display went off", func() bool {
		rows, err := f.server.store.read()
		if err != nil {
			t.Fatal(err)
		}
		return len(rows.Facts) == 1 && rows.Facts[0].Signal == "display_off"
	})
	projectTopics(t, f.server)
	for _, p := range []topicPad{a, b} {
		p.check(fact, "away|display_off")
		p.check(snoozed, asleep)
	}
	// Waking it from the phone keeps it, through the owner's coming and going.
	b.dev.write(t, "INSERT INTO snooze_wish VALUES(1,'sudo','',?,'')", time.Now().UnixMilli())
	b.sync("device", b.dev)
	a.check(snoozed, shown)
	set(MacActivity{Idle: time.Second})
	settle(presencePresent)
	set(MacActivity{Idle: time.Second, DisplayOff: true})
	settle(presenceAway)
	a.check(snoozed, shown)
	// The socket's answer is the same rows.
	r, err := f.server.presenceReading(PresenceCommand{})
	if err != nil || r.Context != presenceMac || r.State != presenceAway || r.Signal != "display_off" || r.Since == 0 {
		t.Fatalf("asked, the service says %+v (%v)", r, err)
	}
	if _, err := f.server.presenceReading(PresenceCommand{Context: "home"}); !errors.Is(err, errPresenceContext) {
		t.Fatalf("asked where else the owner is, the service said %v", err)
	}
	stop()
}

// A phone says for itself whether one of the owner's cars is connected to
// it, as a row of its own device database, and the cards that need the car
// follow from the rows: asleep while every phone says away, back while one
// says present, as often as the owner comes and goes.
func TestCardWaitsForTheOwnerInTheCar(t *testing.T) {
	f := newFakeT3(t)
	fold, spare := twoPads(t, f)
	const snoozed = `SELECT CAST(t.snoozed_until AS TEXT) || '|' ||
		coalesce((SELECT group_concat(reason) FROM hold WHERE topic = t.id AND until = 0), '') || '|' ||
		coalesce((SELECT group_concat(back) FROM hold_lifted WHERE topic = t.id), '') FROM topic t WHERE t.id='car-screen'`
	const asleep, shown, back = "0|until you're in the car|", "0||", "0||you're in the car"
	const car = "SELECT state FROM presence WHERE context='car'"
	const needs = "SELECT needs_presence FROM topic WHERE id='car-screen'"
	writeTopics(t, f.server, []record{
		{"id": "car-screen", "title": "Try the car screen", "state": "waiting_on_owner", "ask": "How does it read?", needsPresence: presenceCar},
		{"id": "lunch", "title": "Lunch", "state": "in_progress"},
	})
	projectTopics(t, f.server)
	// No phone has said anything: the card is shown, not kept back. A pad
	// is told which context the card is for (the car screen counts them).
	for _, p := range []topicPad{fold, spare} {
		p.check(snoozed, shown)
		p.check(needs, presenceCar)
	}
	// What a phone writes (car.luau, write_report), and what the store then
	// holds of it: one fact a phone, under the phone's own name.
	says := func(p topicPad, state, signal string, sure float64) {
		t.Helper()
		now := time.Now()
		p.dev.write(t, `INSERT INTO presence_report (context, source, state, since, confidence, signal, expires) VALUES ('car', 'car_bluetooth', ?, ?, ?, ?, ?)
			ON CONFLICT(context, source) DO UPDATE SET state=excluded.state, since=excluded.since, confidence=excluded.confidence, signal=excluded.signal, expires=excluded.expires`,
			state, now.UnixMilli(), sure, signal, now.Add(presenceLease).UnixMilli())
		p.sync("device", p.dev)
		projectTopics(t, f.server)
	}
	facts := func() map[string]string {
		t.Helper()
		rows, err := f.server.store.read()
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, fact := range rows.Facts {
			out[fact.Source] = fact.Context + " " + fact.State + " " + fact.Signal
		}
		return out
	}
	says(fold, presenceAway, "disconnected", 0.6)
	if got, want := facts(), map[string]string{sourceCarBluetooth + ":" + fold.id: "car away disconnected"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("the store holds %v, want %v", got, want)
	}
	for _, p := range []topicPad{fold, spare} {
		p.check(snoozed, asleep)
		p.check(car, presenceAway)
		p.check("SELECT CAST(snoozed_until AS TEXT) FROM topic WHERE id='lunch'", "0")
	}
	// The car connects: the card is back on both pads, and says why.
	says(fold, presencePresent, "bluetooth", 0.9)
	for _, p := range []topicPad{fold, spare} {
		p.check(snoozed, back)
		p.check(car, presencePresent)
	}
	// Another of the owner's phones, left at home, says no car is connected
	// to it: that takes nothing from the one in the car.
	says(spare, presenceAway, "disconnected", 0.6)
	fold.check(snoozed, back)
	// Out of the car: asleep again. And in again: it is a level, not once.
	says(fold, presenceAway, "disconnected", 0.6)
	fold.check(snoozed, asleep)
	says(fold, presencePresent, "bluetooth", 0.9)
	spare.check(snoozed, back)
	says(fold, presenceAway, "disconnected", 0.6)
	spare.check(snoozed, asleep)
	// A phone that cannot read its Bluetooth does not know, which keeps no
	// card back: with every phone unsure, the card is shown.
	says(fold, presenceUnknown, "unreadable", 0)
	says(spare, presenceUnknown, "unreadable", 0)
	fold.check(car, presenceUnknown)
	fold.check("SELECT CAST(count(*) AS TEXT) FROM hold WHERE topic='car-screen'", "0")
	says(fold, presenceAway, "disconnected", 0.6)
	fold.check(snoozed, asleep)

	// A pad speaks only of what a pad can see. It cannot say the owner is
	// at the Mac, under the Mac's source or its own, nor write a context a
	// source of its kind does not report.
	for _, row := range []string{"'mac', 'mac_input'", "'mac', 'car_bluetooth'", "'home', 'car_bluetooth'", "'car', 'someone_else'"} {
		spare.dev.write(t, "INSERT INTO presence_report (context, source, state, since, confidence, signal) VALUES ("+row+", 'present', 1, 1, 'made up')")
	}
	spare.sync("device", spare.dev)
	if got := facts(); len(got) != 2 || got[sourceCarBluetooth+":"+spare.id] != "car unknown unreadable" {
		t.Fatalf("after a pad wrote rows that are not its to write, the store holds %v", got)
	}
	// Where the owner is, other than at this Mac, is told to no program.
	if _, err := f.server.presenceReading(PresenceCommand{Context: presenceCar}); !errors.Is(err, errPresenceContext) {
		t.Fatalf("asked whether the owner is in the car, the service said %v", err)
	}
	// A phone that is no longer paired says nothing: its fact goes with it.
	says(spare, presencePresent, "bluetooth", 0.9)
	fold.check(snoozed, back)
	if err := f.server.store.forgetDevices(spare.id); err != nil {
		t.Fatal(err)
	}
	projectTopics(t, f.server)
	if got := facts(); len(got) != 1 || got[sourceCarBluetooth+":"+fold.id] != "car away disconnected" {
		t.Fatalf("after the spare phone was revoked the store holds %v", got)
	}
	fold.check(snoozed, asleep)
}

// The log says each change of the Mac's state, and nothing of any place a
// phone reports: where the owner is, is theirs.
func TestTheLogDoesNotSayWhereTheOwnerIs(t *testing.T) {
	store, err := openPresence(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.close() })
	var out strings.Builder
	was := log.Writer()
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(was) })
	if err := logPresence(store); err != nil {
		t.Fatal(err)
	}
	for _, fact := range []presenceFact{
		{Context: presenceMac, Source: sourceMacInput, State: presencePresent, Since: 1, Confidence: 0.9, Signal: "input"},
		{Context: presenceCar, Source: sourceCarBluetooth + ":fold", State: presencePresent, Since: 1, Confidence: 0.9, Signal: "bluetooth"},
		{Context: presenceCar, Source: sourceCarBluetooth + ":fold", State: presenceAway, Since: 2, Confidence: 0.6, Signal: "disconnected"},
	} {
		if err := store.put(fact); err != nil {
			t.Fatal(err)
		}
	}
	log.SetOutput(was)
	if got := out.String(); !strings.Contains(got, "presence: mac is present") || strings.Contains(got, "car") || strings.Count(got, "\n") != 1 {
		t.Fatalf("the log says:\n%s", got)
	}
}
