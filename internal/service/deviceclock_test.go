// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The second round of the review of the voice control plane: a time a device
// wrote far ahead of the service's clock pins what is later-wins, hides what
// a cursor has not read, and a clock a little slow loses a refund.

// A named grant is settled by its name: the pad names each one by an id of its
// own, so its account of the fetch finds the grant whatever the pad's clock
// says. A clock more than speechReportSkew slow used to lose every refund.
func TestANamedGrantIsRefundedWhateverTheClockOfThePad(t *testing.T) {
	r := newGrantRig(t)
	r.sample("a")
	if r.charged() == 0 {
		t.Fatal("the grant was not charged")
	}
	r.writeFetch("f1", "a", "failed", 500, time.Now().Add(-time.Minute).UnixMilli())
	r.rescan()
	if r.pending() != 0 || r.charged() != 0 {
		t.Fatalf("a report from a clock a minute slow left the grant: %d pending, %d charged", r.pending(), r.charged())
	}
	// A report that names no grant has only its time to go by: a minute before
	// the grant is not about it.
	r.sample("")
	r.writeFetch("f2", "", "failed", 500, time.Now().Add(-time.Minute).UnixMilli())
	r.rescan()
	if r.pendingUnnamed() != 1 {
		t.Fatalf("an unnamed report written before the grant settled it")
	}
}

// What a session logs about rows a device wrote is bounded, and says when it
// stops: a device that writes keys without end neither grows the service's
// memory nor goes quiet without a word.
func TestWhatIsLoggedOnceIsBoundedByTheLogsCutAndSaysWhenItStops(t *testing.T) {
	logged := captureLog(t)
	l := &session{user: &personal{dev: Device{ID: "fold"}}}
	now := time.Now()
	ahead := now.Add(time.Hour).UnixMilli()
	// Two keys that differ only past what the log shows are one line, and one entry.
	long := strings.Repeat("k", logTextRunes)
	l.aheadOfClock("reaction", long+"1", ahead, now)
	l.aheadOfClock("reaction", long+"2", ahead, now)
	if got, entries := strings.Count(logged.String(), "dated"), len(l.loggedOnce); got != 1 || entries != 1 {
		t.Fatalf("keys that read the same in the log: %d lines, %d remembered", got, entries)
	}
	// A key of a hundred thousand bytes is remembered as the log shows it.
	l.aheadOfClock("reaction", strings.Repeat("x", 100_000), ahead, now)
	for k := range l.loggedOnce {
		if len(k) > 4*logTextRunes {
			t.Fatalf("a key of %d bytes is remembered", len(k))
		}
	}
	for i := range 2 * maxLoggedOnce {
		l.aheadOfClock("reaction", "row"+strconv.Itoa(i), ahead, now)
	}
	if len(l.loggedOnce) > maxLoggedOnce {
		t.Fatalf("%d remembered, at most %d", len(l.loggedOnce), maxLoggedOnce)
	}
	if got := strings.Count(logged.String(), "no more are"); got != 1 {
		t.Fatalf("the bound was announced %d times:\n%s", got, logged.String())
	}
}

// A cursor left past the clock is brought back behind it, not to the latest
// time a line may carry: left there, every true line written from now until
// the clock passed it would be skipped, and so would the lines of a pad whose
// clock runs a little slow.
func TestACursorPastTheClockIsBroughtBackBehindIt(t *testing.T) {
	now := time.Now()
	got := settledCursor(now.Add(2*time.Hour).UnixMilli(), now)
	if got != now.Add(-deviceClockSlack).UnixMilli() {
		t.Fatalf("a cursor two hours ahead is %s from the clock", time.UnixMilli(got).Sub(now))
	}
	for _, line := range []time.Duration{-30 * time.Second, 0, 30 * time.Second} {
		if now.Add(line).UnixMilli() <= got {
			t.Fatalf("a line written %s from now is skipped", line)
		}
	}
	for _, kept := range []time.Duration{-time.Hour, deviceClockSlack} {
		if got := settledCursor(now.Add(kept).UnixMilli(), now); got != now.Add(kept).UnixMilli() {
			t.Fatalf("a cursor %s from the clock moved: %d", kept, got)
		}
	}
}

// One slack, shared: the pad vouches for a time of its own as far ahead of its
// clock as the service takes one from a device (clock.SLACK_MS,
// deviceClockSlack). Were the pad's the smaller, it would treat as a stray a
// row the service had taken; were it the larger, it would carry on a time the
// service refuses.
func TestPadAndServiceShareOneClockSlack(t *testing.T) {
	src, err := os.ReadFile("../padmod/bundle/clock.luau")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^M\.SLACK_MS = (\d+)$`).FindSubmatch(src)
	if m == nil {
		t.Fatal("clock.luau names no SLACK_MS")
	}
	ms, _ := strconv.Atoi(string(m[1]))
	if time.Duration(ms)*time.Millisecond != deviceClockSlack {
		t.Fatalf("the pad's slack is %d ms; the service's is %s", ms, deviceClockSlack)
	}
	// No function of the pad's clock takes a time without saying whose it is.
	for _, blind := range []string{"function M.ahead(", "function M.carry(", "function M.after(", "function M.ceiling("} {
		if strings.Contains(string(src), blind) {
			t.Errorf("clock.luau has %s: a time is the service's (heard) or this device's (kept, stray)", blind)
		}
	}
}

// A note or a parked draft dated ahead of the service's clock is left alone:
// the later `updated` of an id would stand over every revision since, and a
// time ahead is never past the cutoff that drops one, so it would never go.
func TestANoteAndAParkedDraftDatedAheadAreLeftAlone(t *testing.T) {
	logged := captureLog(t)
	notes, err := openCommandNotes("")
	if err != nil {
		t.Fatal(err)
	}
	drafts, err := openParkedDrafts("")
	if err != nil {
		t.Fatal(err)
	}
	l := &session{chat: clientLink(t, chatDDL, true), device: clientLink(t, topicDeviceDDL(t), true), commands: notes, parked: drafts, user: &personal{dev: Device{ID: "fold"}}}
	now := time.Now().UnixMilli()
	hours := 2 * time.Hour.Milliseconds()
	l.device.write(t, "INSERT INTO command_note (id, thread_id, said, reply, at, position, updated) VALUES ('n1', 'scratch', 'This is home', 'Saved.', ?1, 1, ?1)", now)
	l.device.write(t, "INSERT INTO command_note (id, thread_id, said, reply, at, position, updated) VALUES ('n2', 'scratch', 'Never', 'Never.', ?1, 2, ?1)", now+hours)
	l.device.write(t, "INSERT INTO parked_draft (id, thread_id, text, parked_at, gone, updated) VALUES ('d1', 'scratch', 'Half', ?1, 0, ?1)", now)
	l.device.write(t, "INSERT INTO parked_draft (id, thread_id, text, parked_at, gone, updated) VALUES ('d2', 'scratch', 'Never', ?1, 0, ?1)", now+hours)
	take := func() {
		t.Helper()
		if _, err := l.takeCommandNotes(); err != nil {
			t.Fatal(err)
		}
		if _, err := l.takeParkedDrafts(); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		take()
	}
	held, _ := notes.snapshot()
	kept, _ := drafts.snapshot()
	if _, ok := held["n2"]; ok || held["n1"].Updated != now || len(held) != 1 {
		t.Fatalf("notes held: %v", held)
	}
	if _, ok := kept["d2"]; ok || len(kept) != 1 {
		t.Fatalf("drafts held: %v", kept)
	}
	// A revision dated ahead does not stand over the one that follows it.
	l.device.write(t, "UPDATE command_note SET reply = 'Pinned', updated = ? WHERE id = 'n1'", now+hours)
	l.device.write(t, "UPDATE parked_draft SET gone = 1, updated = ? WHERE id = 'd1'", now+hours)
	take()
	l.device.write(t, "UPDATE command_note SET reply = 'Revised', updated = ? WHERE id = 'n1'", now+10)
	l.device.write(t, "UPDATE parked_draft SET gone = 1, updated = ? WHERE id = 'd1'", now+10)
	take()
	held, _ = notes.snapshot()
	kept, _ = drafts.snapshot()
	if held["n1"].Reply != "Revised" || !kept["d1"].Gone {
		t.Fatalf("a revision dated ahead stood over the later one: %+v %+v", held["n1"], kept["d1"])
	}
	if got := strings.Count(logged.String(), "dated"); got != 4 {
		t.Fatalf("%d lines said a row was left, want one for each of the four rows:\n%s", got, logged.String())
	}
}

// A line a pad dated far ahead is not the cursor of what the service has
// logged of its lines: the lines that come after it are still logged.
func TestAPadLogLineDatedAheadDoesNotHideTheLinesAfterIt(t *testing.T) {
	f := newFakeT3(t)
	dev := clientLink(t, deviceDDL, true)
	now := time.Now()
	hours := 2 * time.Hour.Milliseconds()
	dev.write(t, "INSERT INTO pad_log(at,source,line) VALUES(?,'event',?)", now.UnixMilli()+hours, `{"kind":"client.voice","summary":"AHEAD-LINE"}`)
	dev.write(t, "INSERT INTO pad_log(at,source,line) VALUES(?,'exit',?)", now.UnixMilli()+hours, `{"id":"1@1","reason":"CRASH","process":"p","description":"AHEAD-EXIT"}`)
	f.c.sync("device", dev)
	dev.write(t, "INSERT INTO pad_log(at,source,line) VALUES(?,'event',?)", now.UnixMilli()-1000, `{"kind":"client.voice","summary":"LATER-LINE"}`)
	dev.write(t, "INSERT INTO pad_log(at,source,line) VALUES(?,'exit',?)", now.UnixMilli()-1000, `{"id":"2@2","reason":"LOW_MEMORY","process":"p","description":"LATER-EXIT"}`)
	f.c.sync("device", dev)
	text := f.logged.String()
	for _, want := range []string{"LATER-LINE", "LATER-EXIT"} {
		if !strings.Contains(text, want) {
			t.Fatalf("%s was hidden by a line dated ahead:\n%s", want, text)
		}
	}
	for _, not := range []string{"AHEAD-LINE", "AHEAD-EXIT"} {
		if strings.Contains(text, not) {
			t.Fatalf("%s was logged before the clock reached it:\n%s", not, text)
		}
	}
}

// A dictation dated far ahead does not hide the dictations that follow it.
func TestADictationDatedAheadDoesNotHideTheOnesAfterIt(t *testing.T) {
	f := newFakeT3(t)
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL+"\n"+dictationDDL(t), true)
	sync := func() {
		f.c.sync("device", dev)
		f.c.sync("chat", chat)
	}
	now := time.Now().UnixMilli()
	dev.write(t, "INSERT INTO dictation(id,thread_id,started_at,route,warm_key,first_words_ms) VALUES('ahead','scratch',?,'direct',1,700)", now+2*time.Hour.Milliseconds())
	sync()
	dev.write(t, "INSERT INTO dictation(id,thread_id,started_at,route,warm_key,first_words_ms) VALUES('later','scratch',?,'direct',1,900)", now+1)
	sync()
	if !strings.Contains(f.logged.String(), "dictation later route=direct") {
		t.Fatalf("a dictation after one dated ahead was not logged:\n%s", f.logged)
	}
	// The one dated ahead is left until the clock reaches it: logged now, it
	// would be logged again by every session until then.
	if strings.Contains(f.logged.String(), "dictation ahead route=") {
		t.Fatalf("a dictation dated two hours ahead was logged:\n%s", f.logged)
	}
}

// The words the owner removed are read by their time: one dated far ahead is
// left until the clock reaches it, and does not hide the removals after it.
func TestARemovalDatedAheadDoesNotHideTheOnesAfterIt(t *testing.T) {
	s := &Server{learning: openLearning(t)}
	l := &session{chat: clientLink(t, chatDDL, true), device: clientLink(t, correctionEvidenceWithSaidDDL+"\n"+removalDDL, true),
		user: &personal{service: s, dev: Device{ID: "pippa"}}, deviceColumns: map[string]map[string]bool{}}
	now := time.Now().UnixMilli()
	heard, written := "Please ask Solo Mun before lunch today.", "Please ask Solomon before lunch today."
	for i, id := range []string{"w1", "w2"} {
		l.device.write(t, `INSERT INTO dictation_correction(id, heard, written, corrected_at, said) VALUES (?, ?, ?, ?, ?)`, id, heard, written, now+int64(i), heard)
	}
	if _, err := l.takeCorrections(); err != nil {
		t.Fatal(err)
	}
	terms, _ := s.learning.snapshot()
	if len(terms) != 1 {
		t.Fatalf("learned %v", terms)
	}
	l.device.write(t, `INSERT INTO learned_term_removal(pk, learned_at, at) VALUES (99999, 1, ?)`, now+2*time.Hour.Milliseconds())
	if _, err := l.takeRemovals(); err != nil {
		t.Fatal(err)
	}
	l.device.write(t, `INSERT INTO learned_term_removal(pk, learned_at, at) VALUES (?, ?, ?)`, terms[0].pk, terms[0].learnedAt, now+5)
	if _, err := l.takeRemovals(); err != nil {
		t.Fatal(err)
	}
	if left, _ := s.learning.snapshot(); len(left) != 0 {
		t.Fatalf("the removal after one dated ahead was hidden by it: %v", left)
	}
}

// Rows with an id too long to be one do not take the room of the rows that
// are: they are filtered by the query, so a flood of them cannot push a true
// account out of the window, and they are said once.
func TestLongFetchIDsDoNotTakeTheRoomOfTheRowsThatAreIDs(t *testing.T) {
	logged := captureLog(t)
	r := newGrantRig(t)
	r.sample("a")
	now := time.Now().UnixMilli()
	r.dev.write(t, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 700)
		INSERT INTO speech_fetch(id,grant_id,sample,voice,outcome,code,at) SELECT 'flood'||i||?,'',1,'v','made',0,? FROM n`, strings.Repeat("x", maxFetchIDBytes), now-1000)
	r.writeFetch("true", "a", "failed", 500, now)
	r.rescan()
	if r.pending() != 0 || r.charged() != 0 {
		t.Fatalf("a flood of long ids pushed the true account out: %d pending, %d charged", r.pending(), r.charged())
	}
	if got := strings.Count(logged.String(), "an id longer than"); got != 1 {
		t.Fatalf("long ids were logged %d times:\n%s", got, logged.String())
	}
	r.l.mu.Lock()
	taken := len(r.l.fetchesTaken)
	r.l.mu.Unlock()
	if taken != 0 {
		t.Fatalf("%d accounts remembered: one that names its grant needs no remembering, and a long id is not read", taken)
	}
}
