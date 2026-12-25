// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// holdStore is a store of the test's own, with the service's kinds and any
// more, whose clock the test moves: no test here waits for a time.
func holdStore(t *testing.T, path string, clock *int64, more ...wakeKind) *factStore {
	t.Helper()
	if path == "" {
		path = filepath.Join(t.TempDir(), "presence.db")
	}
	p, err := openFactStore(path, append(more, wakeKinds...)...)
	if err != nil {
		t.Fatal(err)
	}
	if clock != nil {
		p.now = func() int64 { return *clock }
	}
	t.Cleanup(func() { _ = p.close() })
	return p
}

// boardHolds is what a pad would be given for these topics, this state and
// these presence facts: the feed's own cards and requests, written to a
// store as the feed writes them, and the store's answer read back.
func boardHolds(t *testing.T, topics []record, state topicState, facts ...presenceFact) given {
	t.Helper()
	p := holdStore(t, "", nil)
	for _, f := range facts {
		if err := p.put(f); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.publishBoard(cardFacts(topics, state), func([]liftedRow) ([]wakeRequest, error) { return wakeRequests(topics, state), nil }); err != nil {
		t.Fatal(err)
	}
	g, err := p.given()
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func holdCount(t *testing.T, p *factStore, table, where string) int {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	rows, err := query(p.db, "SELECT count(*) AS n FROM "+table+" WHERE "+where)
	if err != nil {
		t.Fatal(err)
	}
	return int(rowInt(rows[0], "n"))
}

func givenOf(t *testing.T, p *factStore) given {
	t.Helper()
	g, err := p.given()
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func publish(t *testing.T, p *factStore, cards []cardFact, requests ...wakeRequest) {
	t.Helper()
	if err := p.publishBoard(cards, func([]liftedRow) ([]wakeRequest, error) { return requests, nil }); err != nil {
		t.Fatal(err)
	}
}

func macFactOf(state, signal string, since int64) presenceFact {
	return presenceFact{Context: presenceMac, Source: sourceMacInput, State: state, Since: since, Confidence: 0.9, Signal: signal}
}

// The engine, a row in and a row out: a request and a fact make a hold with
// its reason; the fact changing lifts it and says why the card is back; a
// request that is withdrawn leaves nothing. No test here waits: the clock is
// the test's own.
func TestAFactChangeLiftsTheHold(t *testing.T) {
	clock := int64(1_000)
	p := holdStore(t, "", &clock)
	cards := []cardFact{{ID: "sudo", Name: "Install the helper"}, {ID: "lunch", Name: "Lunch"}, {ID: "dinner", Name: "Dinner"}}
	atMac := wakeRequest{Topic: "sudo", Kind: needsPresence, Arg: presenceMac, Asker: "overseer"}
	afterDinner := wakeRequest{Topic: "lunch", Kind: snoozeUntilResolved, Arg: "dinner", Asker: "overseer"}
	publish(t, p, cards, atMac, afterDinner)

	// Nothing reports the Mac: a context nothing reports holds nothing. The
	// card that waits for another is held from the moment it asks.
	g := givenOf(t, p)
	want := []holdRow{{Topic: "lunch", Kind: snoozeUntilResolved, Arg: "dinner", Reason: "until “Dinner” is done", Back: "“Dinner” is done", Since: 1_000, WaitsFor: "dinner"}}
	if !reflect.DeepEqual(g.Holds, want) || len(g.Lifted) != 0 {
		t.Fatalf("before any fact of the Mac the holds are %+v (lifted %+v), want %+v", g.Holds, g.Lifted, want)
	}

	// The owner leaves: one row in, one row out.
	clock = 2_000
	if err := p.put(macFactOf(presenceAway, "locked", 1_900)); err != nil {
		t.Fatal(err)
	}
	g = givenOf(t, p)
	held := holdRow{Topic: "sudo", Kind: needsPresence, Arg: presenceMac, Reason: "until you're at the Mac", Back: "you're at the Mac", Since: 2_000}
	if len(g.Holds) != 2 || g.Holds[1] != held || !g.asleep(clock)["sudo"] || !g.asleep(clock)["lunch"] || g.asleep(clock)["dinner"] {
		t.Fatalf("with the owner away the holds are %+v", g.Holds)
	}
	// The same fact seen again changes nothing, the hold's time least of all.
	clock = 2_500
	if err := p.put(macFactOf(presenceAway, "locked", 2_400)); err != nil {
		t.Fatal(err)
	}
	if g = givenOf(t, p); g.Holds[1] != held {
		t.Fatalf("an unchanged fact rewrote the hold: %+v", g.Holds[1])
	}

	// They come back: the hold is lifted, in its own words, at that time.
	clock = 3_000
	if err := p.put(macFactOf(presencePresent, "input", 2_990)); err != nil {
		t.Fatal(err)
	}
	g = givenOf(t, p)
	back := liftedRow{Topic: "sudo", Kind: needsPresence, Arg: presenceMac, Back: "you're at the Mac", At: 3_000}
	if len(g.Holds) != 1 || g.asleep(clock)["sudo"] || !reflect.DeepEqual(g.Lifted, []liftedRow{back}) {
		t.Fatalf("with the owner back: holds %+v, lifted %+v", g.Holds, g.Lifted)
	}
	// And go again: held again from now, and no longer "back".
	clock = 4_000
	if err := p.put(macFactOf(presenceAway, "idle", 4_000)); err != nil {
		t.Fatal(err)
	}
	if g = givenOf(t, p); len(g.Holds) != 2 || g.Holds[1].Since != 4_000 || len(g.Lifted) != 0 {
		t.Fatalf("away again: holds %+v, lifted %+v", g.Holds, g.Lifted)
	}

	// The other card is done: the card waiting for it is back, and says so.
	clock = 5_000
	cards[2].Resolved = true
	publish(t, p, cards, atMac, afterDinner)
	g = givenOf(t, p)
	if g.asleep(clock)["lunch"] || len(g.Lifted) != 1 || g.Lifted[0] != (liftedRow{Topic: "lunch", Kind: snoozeUntilResolved, Arg: "dinner", Back: "“Dinner” is done", At: 5_000}) {
		t.Fatalf("with dinner done: holds %+v, lifted %+v", g.Holds, g.Lifted)
	}

	// A request the owner ended by waking the card was withdrawn, not met:
	// the hold goes and nothing says the card is back for a reason.
	woken := atMac
	woken.Ended = wokenByOwner
	publish(t, p, cards, woken, afterDinner)
	if g = givenOf(t, p); g.asleep(clock)["sudo"] || len(g.Lifted) != 1 || g.Lifted[0].Topic != "lunch" {
		t.Fatalf("woken by the owner: holds %+v, lifted %+v", g.Holds, g.Lifted)
	}
	// Asked again, it is held again; taken off the card, the hold goes too.
	publish(t, p, cards, atMac, afterDinner)
	if g = givenOf(t, p); !g.asleep(clock)["sudo"] {
		t.Fatalf("asked again, nothing holds it: %+v", g.Holds)
	}
	publish(t, p, cards, afterDinner)
	if g = givenOf(t, p); len(g.Holds) != 0 || len(g.Lifted) != 1 {
		t.Fatalf("with the request gone: holds %+v, lifted %+v", g.Holds, g.Lifted)
	}
	// Why a card is back goes with its request, and with the card.
	publish(t, p, cards)
	if g = givenOf(t, p); len(g.Lifted) != 0 {
		t.Fatalf("with every request gone the store still says %+v", g.Lifted)
	}
}

// A request that goes in the same breath as its condition is met was met:
// the Overseer's script takes a dependency off a card as it finishes the
// other one (record.cjs, wakeWaiting), and the card still says why it is
// back. A request about a deadline holds until then and no longer.
func TestARequestMetAsItGoesStillSaysWhy(t *testing.T) {
	clock := int64(1_000)
	p := holdStore(t, "", &clock)
	cards := []cardFact{{ID: "lunch", Name: "Lunch"}, {ID: "dinner", Name: "Dinner"}}
	afterDinner := wakeRequest{Topic: "lunch", Kind: snoozeUntilResolved, Arg: "dinner", Asker: "overseer", Until: 9_000}
	publish(t, p, cards, afterDinner)
	g := givenOf(t, p)
	if len(g.Holds) != 1 || g.Holds[0].Until != 9_000 || !g.asleep(8_999)["lunch"] || g.asleep(9_000)["lunch"] {
		t.Fatalf("a request with a deadline holds %+v", g.Holds)
	}
	clock = 2_000
	publish(t, p, cards[:1])
	want := liftedRow{Topic: "lunch", Kind: snoozeUntilResolved, Arg: "dinner", Back: "“Dinner” is done", At: 2_000, Kept: true}
	if g = givenOf(t, p); len(g.Holds) != 0 || !reflect.DeepEqual(g.Lifted, []liftedRow{want}) {
		t.Fatalf("retired and taken off the card at once: holds %+v, lifted %+v", g.Holds, g.Lifted)
	}
	// It stands through later writes of the board, and goes with the card.
	clock = 3_000
	publish(t, p, append(cards[:1:1], cardFact{ID: "tea", Name: "Tea"}))
	if g = givenOf(t, p); !reflect.DeepEqual(g.Lifted, []liftedRow{want}) {
		t.Fatalf("a later write lost why the card is back: %+v", g.Lifted)
	}
	publish(t, p, []cardFact{{ID: "tea", Name: "Tea"}})
	if g = givenOf(t, p); len(g.Lifted) != 0 {
		t.Fatalf("the card went and its row stayed: %+v", g.Lifted)
	}
}

// The holds are rows in a file: a service that restarts finds a held card
// held, since when it was, before it has read a single topic. A feed that
// has not read its file knows no cards, and writes none.
func TestARestartLeavesAHeldCardHeld(t *testing.T) {
	path := filepath.Join(t.TempDir(), "presence.db")
	clock := int64(1_000)
	p := holdStore(t, path, &clock)
	cards := []cardFact{{ID: "sudo", Name: "Install the helper"}, {ID: "lunch", Name: "Lunch"}, {ID: "dinner", Name: "Dinner"}}
	publish(t, p, cards, wakeRequest{Topic: "sudo", Kind: needsPresence, Arg: presenceMac}, wakeRequest{Topic: "lunch", Kind: snoozeUntilResolved, Arg: "dinner"})
	if err := p.put(macFactOf(presenceAway, "locked", 900)); err != nil {
		t.Fatal(err)
	}
	before := givenOf(t, p)
	if len(before.Holds) != 2 {
		t.Fatalf("before the restart the holds are %+v", before.Holds)
	}
	if err := p.close(); err != nil {
		t.Fatal(err)
	}

	clock = 50_000
	p = holdStore(t, path, &clock)
	if after := givenOf(t, p); !reflect.DeepEqual(after.Holds, before.Holds) || len(after.Lifted) != 0 {
		t.Fatalf("after the restart the holds are %+v, want %+v as they were", after.Holds, before.Holds)
	}
	// The feed of a service that has just started has read no file yet.
	f := &topicFeed{server: &Server{}, store: p, revision: 3}
	if err := f.publish(); err != nil {
		t.Fatal(err)
	}
	if after := givenOf(t, p); !reflect.DeepEqual(after.Holds, before.Holds) {
		t.Fatalf("a feed that had read nothing changed the holds to %+v", after.Holds)
	}
	// What happened while it was down is seen as soon as it is written.
	if err := p.put(macFactOf(presencePresent, "input", 49_000)); err != nil {
		t.Fatal(err)
	}
	if after := givenOf(t, p); after.asleep(clock)["sudo"] || !after.asleep(clock)["lunch"] || len(after.Lifted) != 1 || after.Lifted[0].At != 50_000 {
		t.Fatalf("with the owner back after the restart: holds %+v, lifted %+v", after.Holds, after.Lifted)
	}
}

// A circle of cards waiting on each other would hide them all for good, so
// it holds none of them, and none is said to be back for a reason. Nor does
// a card wait for itself.
func TestACircleOfCardsHoldsNone(t *testing.T) {
	clock := int64(1_000)
	p := holdStore(t, "", &clock)
	cards := []cardFact{{ID: "a", Name: "A"}, {ID: "b", Name: "B"}, {ID: "c", Name: "C"}, {ID: "d", Name: "D"}}
	after := func(topic, on string) wakeRequest {
		return wakeRequest{Topic: topic, Kind: snoozeUntilResolved, Arg: on, Asker: "overseer"}
	}
	// d waits on the circle from outside it, and is held: a is not done.
	circle := []wakeRequest{after("a", "b"), after("b", "c"), after("c", "a"), after("d", "a"), after("d", "d")}
	publish(t, p, cards, circle...)
	g := givenOf(t, p)
	if len(g.Holds) != 1 || g.Holds[0].Topic != "d" || g.Holds[0].Arg != "a" || len(g.Lifted) != 0 {
		t.Fatalf("a circle of three, and one waiting on it: holds %+v, lifted %+v", g.Holds, g.Lifted)
	}
	// Why says what the circle is, from the kind's own answer.
	r, err := p.why("a", clock)
	if err != nil || r.Asleep || len(r.Kinds) != 1 || len(r.Kinds[0].Answer) != 1 || rowText(r.Kinds[0].Answer[0], "reason") != "nothing: “B” waits for this card too" {
		t.Fatalf("why says %+v (%v)", r.Kinds, err)
	}
	// Whether a new request would hold is the same question, asked without
	// writing anything.
	for _, c := range []struct {
		topic, on string
		holds     bool
	}{{"d", "b", true}, {"b", "d", false}, {"a", "d", false}, {"d", "d", false}, {"d", "nobody", false}} {
		if holds, why, err := p.wouldHold(snoozeUntilResolved, c.topic, c.on); err != nil || holds != c.holds {
			t.Errorf("would %s wait for %s: %v (%s, %v), want %v", c.topic, c.on, holds, why, err, c.holds)
		}
	}
	if n := holdCount(t, p, "wake_when", "1"); n != len(circle) {
		t.Fatalf("asking wrote requests: %d, want %d", n, len(circle))
	}
	// The circle broken, the rest of it holds; made again, it holds nothing,
	// and a card that leaves a circle is not "back" for any reason.
	clock = 2_000
	publish(t, p, cards, circle[0], circle[1], circle[3])
	if g = givenOf(t, p); len(g.Holds) != 3 || !g.asleep(clock)["a"] || !g.asleep(clock)["b"] || g.asleep(clock)["c"] {
		t.Fatalf("with the circle broken: holds %+v", g.Holds)
	}
	publish(t, p, cards, circle...)
	if g = givenOf(t, p); len(g.Holds) != 1 || len(g.Lifted) != 0 {
		t.Fatalf("with the circle made again: holds %+v, lifted %+v", g.Holds, g.Lifted)
	}
}

// One kind that cannot be prepared, and one whose table goes away under it,
// hold nothing and stop nobody: their cards stay up and say why, every other
// kind goes on answering, and a kind whose table comes back answers again.
func TestABrokenKindHoldsNothingAndTheRestGoOn(t *testing.T) {
	clock := int64(1_000)
	broken := wakeKind{Name: "broken", Owner: "test", Question: "SELECT r.topic, r.arg, 'never' AS reason FROM request r JOIN no_such_table n ON n.id = r.arg"}
	gate := wakeKind{Name: "gate", Owner: "test",
		Question: "SELECT r.topic, r.arg, 'until the gate opens' AS reason, 'the gate opened' AS back FROM request r JOIN gate g ON g.id = r.arg WHERE g.shut = 1"}
	mute := wakeKind{Name: "mute", Owner: "test", Question: "SELECT r.topic, r.arg FROM request r"}
	p := holdStore(t, "", &clock, broken, gate, mute)
	exec := func(sql string) {
		t.Helper()
		p.mu.Lock()
		defer p.mu.Unlock()
		if err := p.db.Exec(sql); err != nil {
			t.Fatal(err)
		}
		// A subscriber of another query is told all the same: no kind's
		// failure is anyone else's error.
		if err := p.tell(); err != nil {
			t.Fatalf("after %s the store's telling failed: %v", sql, err)
		}
	}
	problem := func(kind string) string {
		t.Helper()
		p.mu.Lock()
		defer p.mu.Unlock()
		rows, err := query(p.db, "SELECT problem FROM wake_kind WHERE kind = ?", kind)
		if err != nil || len(rows) != 1 {
			t.Fatalf("the %s kind's row: %v (%v)", kind, rows, err)
		}
		return rowText(rows[0], "problem")
	}
	var told int
	if err := p.subscribe("SELECT context, state FROM presence ORDER BY context", func(*sqlpipe.Database, []record) error {
		told++
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	cards := []cardFact{{ID: "sudo", Name: "Install the helper"}, {ID: "ship", Name: "Ship it"}, {ID: "odd", Name: "Odd one"}}
	publish(t, p, cards,
		wakeRequest{Topic: "sudo", Kind: needsPresence, Arg: presenceMac},
		wakeRequest{Topic: "ship", Kind: "gate", Arg: "g1"},
		wakeRequest{Topic: "ship", Kind: "broken", Arg: "x"},
		wakeRequest{Topic: "odd", Kind: "mute", Arg: "x"},
		wakeRequest{Topic: "odd", Kind: "until_the_moon", Arg: "full"})
	if problem("broken") != "no such table: no_such_table" || problem("gate") != "no such table: gate" || problem(needsPresence) != "" {
		t.Fatalf("the kinds' problems are %q, %q and %q", problem("broken"), problem("gate"), problem(needsPresence))
	}
	// A question that does not say what the engine needs is a problem too.
	if got := problem("mute"); got != "its question does not say reason" {
		t.Fatalf("a question with no reason: %q", got)
	}
	// The healthy kind holds; the cards of the others stay up and say why.
	if err := p.put(macFactOf(presenceAway, "locked", 900)); err != nil {
		t.Fatal(err)
	}
	g := givenOf(t, p)
	if len(g.Holds) != 1 || g.Holds[0].Topic != "sudo" || told != 2 {
		t.Fatalf("with two kinds broken: holds %+v, and the presence subscriber was told %d times", g.Holds, told)
	}
	wantShip := "This card was to wait for something, and Jevons cannot tell when: the “broken” check failed (no such table: no_such_table); the “gate” check failed (no such table: gate). It stays here."
	if g.Problems["ship"] != wantShip || g.Problems["sudo"] != "" ||
		!strings.Contains(g.Problems["odd"], "there is no “until_the_moon” condition in this build of Jevons") || !strings.Contains(g.Problems["odd"], "the “mute” check failed") {
		t.Fatalf("the cards say %q", g.Problems)
	}

	// The table arrives: the kind answers, and its card is held.
	clock = 2_000
	exec("CREATE TABLE gate (pk INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, shut INTEGER NOT NULL)")
	exec("INSERT INTO gate (id, shut) VALUES ('g1', 1)")
	g = givenOf(t, p)
	if problem("gate") != "" || len(g.Holds) != 2 || g.Holds[0].Topic != "ship" || g.Holds[0].Reason != "until the gate opens" || g.Holds[0].Since != 2_000 {
		t.Fatalf("with its table there the gate kind: problem %q, holds %+v", problem("gate"), g.Holds)
	}
	if want := "This card was to wait for something, and Jevons cannot tell when: the “broken” check failed (no such table: no_such_table). It stays here."; g.Problems["ship"] != want {
		t.Fatalf("the card with one kind mended says %q", g.Problems["ship"])
	}

	// The table goes away under a question that was running. The kind holds
	// nothing from then: its card is up, not "back", and says why. The other
	// kind goes on: the owner comes back and that hold is lifted.
	clock = 3_000
	exec("DROP TABLE gate")
	g = givenOf(t, p)
	if problem("gate") != "no such table: gate" || len(g.Holds) != 1 || g.Holds[0].Topic != "sudo" || len(g.Lifted) != 0 || !strings.Contains(g.Problems["ship"], "the “gate” check failed") {
		t.Fatalf("with its table gone the gate kind: problem %q, holds %+v, lifted %+v, card %q", problem("gate"), g.Holds, g.Lifted, g.Problems["ship"])
	}
	clock = 4_000
	if err := p.put(macFactOf(presencePresent, "input", 3_990)); err != nil {
		t.Fatalf("a fact written beside a broken kind: %v", err)
	}
	g = givenOf(t, p)
	if len(g.Holds) != 0 || len(g.Lifted) != 1 || g.Lifted[0].Topic != "sudo" || told != 3 {
		t.Fatalf("with the owner back beside a broken kind: holds %+v, lifted %+v, told %d", g.Holds, g.Lifted, told)
	}
	// And it comes back a second time.
	exec("CREATE TABLE gate (pk INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, shut INTEGER NOT NULL)")
	exec("INSERT INTO gate (id, shut) VALUES ('g1', 1)")
	if g = givenOf(t, p); problem("gate") != "" || len(g.Holds) != 1 || g.Holds[0].Topic != "ship" {
		t.Fatalf("with its table back again: problem %q, holds %+v", problem("gate"), g.Holds)
	}
	exec("UPDATE gate SET shut = 0")
	if g = givenOf(t, p); len(g.Holds) != 0 || len(g.Lifted) != 2 || g.Lifted[0].Back != "the gate opened" {
		t.Fatalf("with the gate open: holds %+v, lifted %+v", g.Holds, g.Lifted)
	}

	// Two kinds of one name, or a kind with no name, is not a set of kinds.
	if _, err := openFactStore(":memory:", gate, gate); err == nil {
		t.Fatal("two kinds of one name were registered")
	}
	if _, err := openFactStore(":memory:", wakeKind{Name: "Bad Name", Question: "SELECT 1"}); err == nil {
		t.Fatal("a kind with a name no request could carry was registered")
	}
}
