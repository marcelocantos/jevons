// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The review of the second round (2026-12-23): a pad tested the service's own
// times against its own clock, so a pad whose clock was slow dated its taps
// behind the standing choice and lost every one. The rule now has two halves.
// The pad's: a time the service shows it is carried on whatever its own clock
// says, and a choice is dated one past the latest it has seen (clock.luau,
// held by the Luau tests). The service's, held here: it takes such a time, and
// no time it shows a pad is ahead of its own clock.

// A pad whose clock runs ten minutes slow, against a selection another device
// made a moment ago. Dated by its own clock its pick is older than the
// selection and is declined; dated one past the selection, as the pad dates it,
// it is taken, though that is ten minutes ahead of the pad's clock.
func TestASlowPadIsHeardWhenItDatesItsChoiceOnePastTheServices(t *testing.T) {
	f := newFakeT3(t)
	slow, right := twoPads(t, f)
	now := time.Now().UnixMilli()
	right.dev.write(t, "INSERT INTO topic_pick VALUES(1,'lunch',?,'tap')", now)
	right.sync("device", right.dev)
	slow.check(selectedSQL, "lunch")
	standing, err := strconv.ParseInt(slow.chat.scalar(t, "SELECT at FROM topic_selected WHERE pk=1"), 10, 64)
	if err != nil || standing != now {
		t.Fatalf("the service shows the selection at %d (%v), made at %d", standing, err, now)
	}
	slow.dev.write(t, "INSERT INTO topic_pick VALUES(1,'',?,'tap')", now-10*time.Minute.Milliseconds())
	slow.sync("device", slow.dev)
	right.check(selectedSQL, "lunch")
	slow.dev.write(t, "UPDATE topic_pick SET at=?", standing+1)
	slow.sync("device", slow.dev)
	right.check(selectedSQL, "")
	slow.check(selectedSQL, "")
}

// A pad whose clock runs two hours fast: its pick is not taken and stands over
// nothing, a line says so, and the other device's choices go on being taken.
// One within the slack is a clock a little fast, and is taken. When the pad's
// clock is put right it withdraws the row and picks again by its clock
// (topics.luau, withdraw_strays), and is heard at once.
func TestAFastPadIsNotHeardUntilItsClockIsRightAndThenAtOnce(t *testing.T) {
	f := newFakeT3(t)
	fast, right := twoPads(t, f)
	now := time.Now().UnixMilli()
	fast.dev.write(t, "INSERT INTO topic_pick VALUES(1,'lunch',?,'tap')", now+2*time.Hour.Milliseconds())
	fast.sync("device", fast.dev)
	right.check(selectedSQL, "")
	if !strings.Contains(f.logged.String(), `topic pick "lunch": dated`) {
		t.Fatalf("a pick dated two hours ahead was left without a word:\n%s", f.logged)
	}
	right.dev.write(t, "INSERT INTO topic_pick VALUES(1,'lunch',?,'tap')", now)
	right.sync("device", right.dev)
	fast.check(selectedSQL, "lunch")
	right.dev.write(t, "UPDATE topic_pick SET topic_id='', at=?", now+1)
	right.sync("device", right.dev)
	fast.check(selectedSQL, "")
	// The clock put right: the row dated ahead is withdrawn, and the next pick is by the clock.
	fast.dev.write(t, "DELETE FROM topic_pick")
	fast.sync("device", fast.dev)
	fast.dev.write(t, "INSERT INTO topic_pick VALUES(1,'lunch',?,'tap')", now+2)
	fast.sync("device", fast.dev)
	right.check(selectedSQL, "lunch")
	// A clock half a minute fast is within the slack.
	fast.dev.write(t, "UPDATE topic_pick SET topic_id='', at=?", now+30_000)
	fast.sync("device", fast.dev)
	right.check(selectedSQL, "")
}

// Every time the service stores and shows a pad is held to its clock when it
// is loaded: one that an earlier service took far ahead is brought back to
// now, and the file is written again, so a later start does not move it again.
// A pad carries these times on without testing them (clock.heard).
func TestStoredTimesAreHeldToTheClockWhenLoaded(t *testing.T) {
	dir := t.TempDir()
	before := time.Now().UnixMilli()
	ahead := before + 10*24*time.Hour.Milliseconds()
	within := before + 30_000
	held := func(what string, at int64) {
		t.Helper()
		if now := time.Now().UnixMilli(); at < before || at > now {
			t.Errorf("%s: loaded as %d ms from now, want now", what, at-now)
		}
	}
	same := func(what string, at, want int64) {
		t.Helper()
		if at != want {
			t.Errorf("%s: moved from %d to %d", what, want, at)
		}
	}
	write := func(name string, value any) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := save(path, value); err != nil {
			t.Fatal(err)
		}
		return path
	}

	path := write("order.json", map[string]topicChoice{"a": {At: ahead, Device: "fold"}, "b": {At: within, Device: "fold"}})
	order, err := openTopicOrder(path)
	if err != nil {
		t.Fatal(err)
	}
	held("order", order.choices["a"].At)
	same("order", order.choices["b"].At, within)
	again, err := openTopicOrder(path)
	if err != nil {
		t.Fatal(err)
	}
	same("order, loaded again", again.choices["a"].At, order.choices["a"].At)

	state := topicState{Selection: pick{ID: "a", At: ahead}, Snoozes: map[string]snooze{"a": {At: ahead, Until: ahead + 1}, "b": {At: within}}}
	if !state.held(time.Now()) {
		t.Fatal("a selection and a snooze dated ahead were not held")
	}
	held("selection", state.Selection.At)
	held("snooze", state.Snoozes["a"].At)
	same("snooze", state.Snoozes["b"].At, within)
	same("a snooze's end", state.Snoozes["a"].Until, ahead+1)
	if state.held(time.Now()) {
		t.Fatal("held times were held again")
	}

	path = write("reactions.json", reactionsDisk{Reactions: map[string]reactionFact{"m": {Emoji: "x", At: ahead}}, Emoji: map[string]emojiFact{"x": {At: ahead}, "y": {At: within}}})
	reactions, err := openReactions(path)
	if err != nil {
		t.Fatal(err)
	}
	held("reaction", reactions.reactions["m"].At)
	held("emoji", reactions.emoji["x"].At)
	same("emoji", reactions.emoji["y"].At, within)

	id := strings.Repeat("a", 64)
	path = write("cars.json", map[string]carChoice{id: {Counts: true, At: ahead}})
	cars, err := openCars(path)
	if err != nil {
		t.Fatal(err)
	}
	held("car", cars.choices[id].At)

	// A note and a parked draft dated ahead were never past the time they are
	// dropped at; held to the clock they age as any other.
	path = write("notes.json", commandNotesDisk{Notes: map[string]commandNote{"n": {Said: "s", At: ahead, Updated: ahead}}})
	notes, err := openCommandNotes(path)
	if err != nil {
		t.Fatal(err)
	}
	held("note", notes.notes["n"].At)
	held("note's revision", notes.notes["n"].Updated)
	if _, err = notes.note("fold", nil, time.Now().Add(commandNotesKept+time.Hour)); err != nil {
		t.Fatal(err)
	}
	if len(notes.notes) != 0 {
		t.Errorf("a note once dated ahead is never dropped: %v", notes.notes)
	}
	path = write("drafts.json", parkedDraftsDisk{Drafts: map[string]parkedDraft{"d": {Text: "t", ParkedAt: ahead, Updated: ahead}}})
	drafts, err := openParkedDrafts(path)
	if err != nil {
		t.Fatal(err)
	}
	held("draft", drafts.drafts["d"].Updated)
	if _, err = drafts.note("fold", nil, time.Now().Add(parkedKept+time.Hour)); err != nil {
		t.Fatal(err)
	}
	if len(drafts.drafts) != 0 {
		t.Errorf("a draft once dated ahead is never dropped: %v", drafts.drafts)
	}
}

// What the service remembers of a pad's choices is held the same way, the time
// in the value with the row's: the pad compares its own row with the value's.
func TestRememberedTimesAreHeldToTheClockWhenTheServiceStarts(t *testing.T) {
	db, err := openOwnerDB(filepath.Join(t.TempDir(), "owner.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	words, err := openOwnerWords(db)
	if err != nil {
		t.Fatal(err)
	}
	f := &rememberedFacts{db: db, mu: &words.mu, version: 1}
	now := time.Now()
	ahead, within := now.Add(240*time.Hour).UnixMilli(), now.Add(30*time.Second).UnixMilli()
	rows := []rememberedRow{
		{source: "setting", key: "left", at: ahead, value: encoded(record{"name": "left", "value": "true", "at": ahead})},
		{source: "setting", key: "kept", at: within, value: encoded(record{"name": "kept", "value": "1", "at": within})},
		{source: "setting", key: "gone", at: ahead, value: encoded(record{"removed": true, "at": ahead})},
		{source: "inverter_module", key: "mac", at: ahead, shared: true, value: encoded(record{"mac": "mac", "sent_at": ahead, "seen_at": 5})},
		{source: voiceSettings, key: "voice", at: ahead, shared: true, value: `"Aoede"`},
	}
	if _, err = f.note("Fold", rows); err != nil {
		t.Fatal(err)
	}
	if err = f.hold(now); err != nil {
		t.Fatal(err)
	}
	want := strconv.FormatInt(now.UnixMilli(), 10)
	for r := range db.Rows("SELECT source, key, at, CAST(coalesce(json_extract(value,'$.at'), json_extract(value,'$.sent_at'), at) AS TEXT), value FROM remembered ORDER BY source, key") {
		if err := r.Err(); err != nil {
			t.Fatal(err)
		}
		name := r.Text(0) + "/" + r.Text(1)
		if name == "setting/kept" {
			if r.Int64(2) != within || r.Text(3) != strconv.FormatInt(within, 10) {
				t.Errorf("%s, within the slack, moved: %d, %s", name, r.Int64(2), r.Text(3))
			}
			continue
		}
		if r.Int64(2) != now.UnixMilli() || r.Text(3) != want {
			t.Errorf("%s: held as %d with %s in its value (%s), want %s", name, r.Int64(2), r.Text(3), r.Text(4), want)
		}
	}
	if v, err := f.voice(); err != nil || v["voice"] != "Aoede" {
		t.Fatalf("the voice chosen was lost: %v %v", v, err)
	}
}

// A named grant's account is found by the grant's name, whatever time the pad
// wrote on it: two hours old (outside any window of time) or an hour ahead
// (not taken as a time), the refund is made.
func TestANamedGrantsAccountIsReadByNameNotByItsTime(t *testing.T) {
	for name, skew := range map[string]time.Duration{"two hours slow": -2 * time.Hour, "an hour fast": time.Hour, "right": 0} {
		t.Run(name, func(t *testing.T) {
			r := newGrantRig(t)
			r.sample("a")
			if r.pending() != 1 || r.charged() == 0 {
				t.Fatalf("the grant: %d pending, %d charged", r.pending(), r.charged())
			}
			r.writeFetch("f1", "a", "failed", 500, time.Now().Add(skew).UnixMilli())
			r.rescan()
			if r.pending() != 0 || r.charged() != 0 {
				t.Fatalf("the account left the grant: %d pending, %d charged", r.pending(), r.charged())
			}
			// Read again, it settles nothing more; and an account that names a
			// grant this run never made finds none.
			r.sample("b")
			r.writeFetch("f0", "old-run", "failed", 500, time.Now().UnixMilli())
			r.rescan()
			if r.pending() != 1 {
				t.Fatalf("an account of another grant settled this one: %d pending", r.pending())
			}
		})
	}
}

// Every pending grant of a device is looked for in one read of the pad's
// accounts, and each is settled by the first row that names it.
func TestSeveralNamedGrantsAreSettledInOneReadByTheirFirstAccount(t *testing.T) {
	r := newGrantRig(t)
	r.sample("a")
	r.sample("b")
	r.sample("c")
	if r.pending() != 3 {
		t.Fatalf("%d grants pending, want 3", r.pending())
	}
	now := time.Now().UnixMilli()
	r.writeFetch("f1", "a", "failed", 500, now)
	r.writeFetch("f2", "c", "failed", 500, now-int64(2*time.Hour/time.Millisecond))
	// A second account of a grant already named by an earlier row is not read.
	r.writeFetch("f3", "a", "made", 0, now)
	r.rescan()
	if r.pending() != 1 {
		t.Fatalf("%d grants pending after the accounts of two, want the one that has none", r.pending())
	}
	r.rescan()
	if r.pending() != 1 {
		t.Fatalf("read again, %d pending", r.pending())
	}
}

// A pad whose clock runs steadily fast dates every line it writes ahead. What
// is logged about them is bounded by kind, so they do not use up what the
// session may log about the device's other rows.
func TestAFastPadsLinesDoNotUseUpWhatMayBeLogged(t *testing.T) {
	logged := captureLog(t)
	l := &session{user: &personal{dev: Device{ID: "fold"}}}
	now := time.Now()
	ahead := now.Add(time.Hour).UnixMilli()
	for i := range 4 * maxLoggedOnce {
		if !l.aheadOfClock("pad log line", strconv.Itoa(i), ahead, now) {
			t.Fatal("a line an hour ahead was taken")
		}
	}
	if got := strings.Count(logged.String(), "pad log line"); got != maxAheadLogged+1 {
		t.Fatalf("%d lines about pad log lines, want %d and one that says there are more:\n%s", got, maxAheadLogged, logged)
	}
	if len(l.loggedOnce) > maxAheadLogged+1 {
		t.Fatalf("%d remembered", len(l.loggedOnce))
	}
	l.aheadOfClock("reaction", "m1", ahead, now)
	if !strings.Contains(logged.String(), `reaction "m1": dated`) {
		t.Fatalf("a reaction dated ahead went unlogged after the lines:\n%s", logged)
	}
	if strings.Contains(logged.String(), "have been logged about") {
		t.Fatalf("the session's whole allowance was used up:\n%s", logged)
	}
}
