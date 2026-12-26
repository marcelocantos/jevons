// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"

	"github.com/marcelocantos/jevons/internal/voice"
)

// correctedWord is the one word a message taught, and what was heard for
// it; empty when it taught none, or more than one.
func correctedWord(heard, written string) (string, string) {
	pairs := correctedTerms(heard, written, heard)
	if len(pairs) != 1 {
		return "", ""
	}
	return pairs[0].heard, pairs[0].written
}

func TestSimilarWordEditLimits(t *testing.T) {
	// Isolate the two bounds even when the sound keys would match.
	if similarWord("aaaaabbbbbccccc", "aaaaabbbbbddddd") {
		t.Error("five changes in fifteen letters passed the absolute limit")
	}
	if similarWord("ab", "abcd") {
		t.Error("two changes in four letters passed the proportional limit")
	}
}

func TestCorrectionWordShape(t *testing.T) {
	cases := []struct{ name, heard, written, want string }{
		{"kept", "Please open Vellkeyora tomorrow.", "Please open Velkiora tomorrow.", "Velkiora"},
		{"short", "See Wattel", "See Wattle", ""},
		{"unlike", "Please send Yeah tomorrow morning.", "Please send swordfish tomorrow morning.", ""},
		{"digits", "See 2468 Qorvant today please.", "See 2468 Qorvanta today please.", ""},
		{"spaced digits", "Dial 2 4 6 8 Qorvant today please.", "Dial 2 4 6 8 Qorvanta today please.", ""},
		{"mixed", "See T3x Qorvant today please.", "See T3x Qorvanta today please.", ""},
		{"common", "Please open teh door tomorrow.", "Please open the door tomorrow.", ""},
		{"long", "Please open Vellkeyora tomorrow.", "Please open " + strings.Repeat("Velkiora", 5) + " tomorrow.", ""},
		{"heard", "Please open secret tomorrow.", "Please open secrex tomorrow.", ""},
		{"written", "Please open secrex tomorrow.", "Please open secret tomorrow.", ""},
		{"shape", "Check the foo_bar update today.", "Check the foobar update today.", ""},
		{"hyphen", "Check the foo-bar update today.", "Check the foobar update today.", ""},
		{"two", "Please open Vellkeyora tomorrow.", "Please opon Velkiora tomorrow.", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, got := correctedWord(c.heard, c.written)
			if got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func openLearning(t *testing.T) *recognitionLearning {
	t.Helper()
	r, err := openRecognitionLearning(filepath.Join(t.TempDir(), "recognition.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.close)
	return r
}

func TestACorrectionIsToldAfterTwoSends(t *testing.T) {
	now := time.Now().UnixMilli()
	onceHeard, once := correctedWord("Please open Solomen tomorrow.", "Please open Solomon tomorrow.")
	keptHeard, kept := correctedWord("Please open Vellkeyora tomorrow.", "Please open Velkiora tomorrow.")
	if once == "" || kept == "" {
		t.Fatalf("fixtures were rejected: %q %q", once, kept)
	}
	r := openLearning(t)
	if err := r.record("pad", []correction{{"once", onceHeard, once, now}, {"kept", keptHeard, kept, now}}); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(*r.terms.Load(), once) || slices.Contains(*r.terms.Load(), kept) {
		t.Fatalf("a single send was told: %v", *r.terms.Load())
	}
	if err := r.record("pad", []correction{{"kept-2", keptHeard, kept, now + 1}}); err != nil {
		t.Fatal(err)
	}
	got := *r.terms.Load()
	if slices.Contains(got, once) || !slices.Contains(got, kept) {
		t.Fatalf("terms: %v", got)
	}
}

// A word on the common-passwords list is a candidate at once and is told
// after three messages, not two. A built-in term on the list needs only
// two, and so does a word that is not on it.
func TestAListedWordNeedsThreeMessages(t *testing.T) {
	now := time.Now().UnixMilli()
	for _, p := range listedCorrections {
		t.Run(p.written, func(t *testing.T) {
			if !commonPasswords()[strings.ToLower(p.written)] || authoredWord(p.written) {
				t.Fatalf("%s is not a listed word outside the built-in vocabulary", p.written)
			}
			_, word := correctedWord("Please ask "+p.heard+" about it today.", "Please ask "+p.written+" about it today.")
			if word == "" {
				t.Fatal("not a candidate on the first correction")
			}
			r := openLearning(t)
			for n := 1; n <= 3; n++ {
				if err := r.record("pad", []correction{{fmt.Sprint("m", n), p.heard, p.written, now + int64(n)}}); err != nil {
					t.Fatal(err)
				}
				if told := slices.Contains(*r.terms.Load(), p.written); told != (n == 3) {
					t.Fatalf("after %d messages: told %t, terms %v", n, told, *r.terms.Load())
				}
			}
		})
	}
	// Solomon is on no list: two messages.
	r := openLearning(t)
	if err := r.record("pad", []correction{{"a", "Solo Mun", "Solomon", now}, {"b", "Solo Mun", "Solomon", now + 1}}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(*r.terms.Load(), "Solomon") {
		t.Fatalf("an unlisted name waited for a third message: %v", *r.terms.Load())
	}
}

// The owner's edit of 22 December 2026, as it is in the replica
// (message 2016, dictated in one turn): one word of a long message. It was
// refused because Astra is on the common-passwords list; nothing else was
// wrong with it.
func TestTheOwnersAstroEditIsACandidate(t *testing.T) {
	heard := "Get Astro 6.3 to have a look at Kite Buggy. I want to turn it into a full-blown app to release into both stores. Get it to think super creatively about what we can turn it into. There's a world of possibilities here."
	written := strings.Replace(heard, "Astro", "Astra", 1)
	pairs := correctedTerms(heard, written, heard)
	if !slices.Equal(pairs, []learnedPair{{"Astro", "Astra"}}) {
		t.Fatalf("pairs %v", pairs)
	}
}

func TestOldCorrectionsAreForgotten(t *testing.T) {
	heard, word := correctedWord("Please open Ancientlo tomorrow.", "Please open Ancientla tomorrow.")
	if word == "" {
		t.Fatal("fixture was rejected")
	}
	old := time.Now().Add(-learnedKeep - time.Hour).UnixMilli()
	r := openLearning(t)
	if err := r.record("pad", []correction{{"old", heard, word, old}, {"old-2", heard, word, old + 1}}); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(*r.terms.Load(), word) {
		t.Fatalf("an old correction was told: %v", *r.terms.Load())
	}
}

func TestPoisonedRowsAreRevetted(t *testing.T) {
	r := openLearning(t)
	now := time.Now().UnixMilli()
	// A bad shape, a secret's name, a name for a secret that no small
	// dictionary has, a dictionary word, the joins the rule of 1b506b996
	// stored, a word unlike what was heard, and mixed-script lookalikes.
	// Solomon is the control, told as it is.
	poisoned := [][2]string{{"foobar baz", "foobar_baz"}, {"secrit", "secret"}, {"Totpp", "Totp"}, {"Thinkin", "Thinking"},
		{"pass word", "passwrod"}, {"my pass word", "mypassword"}, {"co de", "kode"},
		{"correct horse battery", "correcthorsebattery"}, {"dead beef", "deadbeef"}, {"cafe babe", "cafebabe"},
		{"Yeah", "Qorvanta"}, {"Solo Mun", "Solomun"}, {"Sоlo Mun", "Solomot"}, {"Solomen", "Sоlomon"}}
	for _, p := range passwordCorrections {
		poisoned = append(poisoned, [2]string{p.heard, p.written})
	}
	// Two messages are not enough for a listed word.
	for _, p := range listedCorrections {
		poisoned = append(poisoned, [2]string{p.heard, p.written})
	}
	rows := append(poisoned, [2]string{"Solo Mun", "Solomon"})
	for i, p := range rows {
		for n := range 2 {
			if err := r.db.Exec(`INSERT INTO learned_evidence(device_id, message_id, heard, written, folded, corrected_at)
VALUES (?, ?, ?, ?, ?, ?)`, "pad", fmt.Sprintf("%s-%d", p[1], n), p[0], p[1], strings.ToLower(p[1]), now+int64(i*10+n)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := r.record("pad", nil); err != nil {
		t.Fatal(err)
	}
	got := *r.terms.Load()
	for _, p := range poisoned {
		if slices.Contains(got, p[1]) {
			t.Fatalf("a poisoned row was told: %v", got)
		}
	}
	if !slices.Equal(got, []string{"Solomon"}) {
		t.Fatalf("the re-vet refused a plain row: %v", got)
	}
}

func TestLearnedRowsAreCapped(t *testing.T) {
	r := openLearning(t)
	now := time.Now().UnixMilli()
	for i := range maxLearnedRows + 20 {
		if err := r.db.Exec(`INSERT INTO learned_evidence(device_id, message_id, heard, written, folded, corrected_at)
VALUES (?, ?, ?, ?, ?, ?)`, "pad", fmt.Sprint(i), "Numbatt", "Numbat", "numbat", now+int64(i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.record("pad", nil); err != nil {
		t.Fatal(err)
	}
	var n int
	for row := range r.db.Rows(`SELECT COUNT(*) FROM learned_evidence`) {
		if err := row.Err(); err != nil {
			t.Fatal(err)
		}
		n = int(row.Int64(0))
	}
	if n > maxLearnedRows {
		t.Fatalf("kept %d rows", n)
	}
}

func learnedRows(t *testing.T, r *recognitionLearning) int {
	t.Helper()
	var n int
	for row := range r.db.Rows(`SELECT COUNT(*) FROM learned_evidence`) {
		if err := row.Err(); err != nil {
			t.Fatal(err)
		}
		n = int(row.Int64(0))
	}
	return n
}

func TestOneMessageIsOneCorrection(t *testing.T) {
	now := time.Now().UnixMilli()
	heard, word := correctedWord("Please open Vellkeyora tomorrow.", "Please open Velkiora tomorrow.")
	if word == "" {
		t.Fatal("fixture was rejected")
	}
	r := openLearning(t)
	if err := r.record("pad-a", []correction{{"m", heard, word, now}, {"m", heard, word, now + 1}}); err != nil {
		t.Fatal(err)
	}
	if learnedRows(t, r) != 1 || slices.Contains(*r.terms.Load(), word) {
		t.Fatalf("one message stored twice: rows %d terms %v", learnedRows(t, r), *r.terms.Load())
	}
	if err := r.record("pad-b", []correction{{"m", heard, word, now + 2}}); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(*r.terms.Load(), word) {
		t.Fatalf("the same message on another device counted again: %v", *r.terms.Load())
	}
	if err := r.record("pad-b", []correction{{"m2", heard, word, now + 3}}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(*r.terms.Load(), word) {
		t.Fatalf("a second message was not told: %v", *r.terms.Load())
	}
}

func TestAFutureDeviceClockIsStoredAsNow(t *testing.T) {
	r := openLearning(t)
	device := clientLink(t, correctionEvidenceDDL, true)
	l := &session{
		user:          &personal{service: &Server{learning: r}, dev: Device{ID: "pad"}},
		device:        device,
		deviceColumns: map[string]map[string]bool{},
	}
	future := time.Now().Add(48 * time.Hour).UnixMilli()
	past := time.Now().Add(-learnedKeep - time.Hour).UnixMilli()
	device.write(t, `INSERT INTO dictation_correction(id, heard, written, corrected_at, said) VALUES (?, ?, ?, ?, ?)`,
		"future", "Please open Vellkeyora tomorrow.", "Please open Velkiora tomorrow.", future, "Please open Vellkeyora tomorrow.")
	for _, id := range []string{"old-a", "old-b"} {
		device.write(t, `INSERT INTO dictation_correction(id, heard, written, corrected_at, said) VALUES (?, ?, ?, ?, ?)`,
			id, "Please open Ancientlo tomorrow.", "Please open Ancientla tomorrow.", past, "Please open Ancientlo tomorrow.")
	}
	before := time.Now().UnixMilli()
	if _, err := l.takeCorrections(); err != nil {
		t.Fatal(err)
	}
	after := time.Now().UnixMilli()
	var stored int64
	var rows int
	for row := range r.db.Rows(`SELECT corrected_at FROM learned_evidence WHERE message_id = ?`, "future") {
		if err := row.Err(); err != nil {
			t.Fatal(err)
		}
		stored = row.Int64(0)
		rows++
	}
	if rows != 1 {
		t.Fatalf("future row stored %d times", rows)
	}
	if stored < before || stored > after {
		t.Fatalf("future stamp stored as %d, outside [%d, %d]", stored, before, after)
	}
	if slices.Contains(*r.terms.Load(), "Ancientla") {
		t.Fatal("a past correction was kept by storing it as now")
	}
}

// The owner's own example, and the changes of the same week that are not
// worth a term (docs/design/learned-terms.md): each is from an edit of a
// sent message in the Overseer's thread, 14 to 19 December 2026.
func TestAMishearingIsToldFromAChangeOfMind(t *testing.T) {
	cases := []struct{ name, heard, written, said, was, want string }{
		{"two words heard for one", "the person I normally communicate with is Solo Mun. I actually use", "the person I normally communicate with is Solomon. I actually use", "", "Solo Mun", "Solomon"},
		{"a possessive", "Please ask about Solo Mun's plan before lunch.", "Please ask about Solomon's plan before lunch.", "", "Solo Mun", "Solomon"},
		{"spacing alone", "Make a new work tree for the fix today.", "Make a new worktree for the fix today.", "", "work tree", "worktree"},
		{"a capital alone", "Please open vellum before lunch today.", "Please open Vellum before lunch today.", "", "vellum", "Vellum"},
		{"a capital on a dictionary word", "Please open it on monday before lunch today.", "Please open it on Monday before lunch today.", "", "", ""},
		{"a common word misheard", "I'm taking devices with no intelligence at all", "I'm thinking devices with no intelligence at all", "", "", ""},
		{"two common words for one", "create a product on it to build it and run it", "create a product owner to build it and run it", "", "", ""},
		{"a change of mind", "at the time that's the only way I could figure out", "at the time wifi was the only way I could figure out", "", "", ""},
		{"more said, not misheard", "It should take about an hour to finish this.", "It should take about two hours to finish this.", "", "", ""},
		{"unlike", "Please move the Quorvex square to the left side.", "Please move the Zalmuth square to the left side.", "", "", ""},
		{"punctuation alone", "You can't have a dependency on something like Tailscale?", "You can't have a dependency on something like Tailscale.", "", "", ""},
		{"added words", "Please ask her before lunch today.", "Please ask her and Qorvanta before lunch today.", "", "", ""},
		{"a rewrite", "Please ask her before lunch today.", "Qorvanta should hear about this from us first.", "", "", ""},
		{"dictated", "Please ask Solo Mun before lunch today.", "Please ask Solomon before lunch today.", "please ask solo mun before lunch today", "Solo Mun", "Solomon"},
		{"typed, not dictated", "Please ask Solo Mun before lunch today.", "Please ask Solomon before lunch today.", "please ask before lunch today", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var was, got string
			said := c.said
			if said == "" {
				said = c.heard
			}
			if pairs := correctedTerms(c.heard, c.written, said); len(pairs) == 1 {
				was, got = pairs[0].heard, pairs[0].written
			} else if len(pairs) > 1 {
				t.Fatalf("taught %v", pairs)
			}
			if got != c.want || was != c.was {
				t.Fatalf("got %q for %q, want %q for %q", got, was, c.want, c.was)
			}
		})
	}
}

// One message can teach a few words, each once. More like changes than
// that is a rewrite and teaches nothing.
func TestAMessageTeachesAFewWordsAtMost(t *testing.T) {
	got := correctedTerms("Tell Solo Mun and Vellkeyora that Solo Mun is late today.", "Tell Solomon and Velkiora that Solomon is late today.", "Tell Solo Mun and Vellkeyora that Solo Mun is late today.")
	if len(got) != 2 || got[0].written != "Solomon" || got[1].written != "Velkiora" {
		t.Fatalf("got %v", got)
	}
	many := correctedTerms("Ask Vellkeyora then Qorvant then Oristel then Numbatt before lunch today please.",
		"Ask Velkiora then Qorvanta then Oristelle then Numbatta before lunch today please.",
		"Ask Vellkeyora then Qorvant then Oristel then Numbatt before lunch today please.")
	if len(many) != 0 {
		t.Fatalf("a rewrite taught %v", many)
	}
}

// Nothing next to a secret is learned, and nothing that looks like one.
// The words around a correction (vetWords either side) are vetted with it,
// in what was heard and in what was written: a secret word or a number
// among them refuses the correction, and one further away does not (the
// last case). A credential's shape anywhere in either text (a key, a
// token) refuses the whole message, since MaskSecrets would change it.
func TestNothingBesideASecretIsLearned(t *testing.T) {
	filler := strings.Repeat("and then we walked along the river for a while ", 3)
	for name, c := range map[string][2]string{
		"lookalike label":  {"My раsswоrd is Vellkeyora today.", "My раsswоrd is Velkiora today."},
		"password before":  {"My password is safe Vellkeyora today.", "My password is safe Velkiora today."},
		"passphrase after": {"Use Vellkeyora as the passphrase from now on.", "Use Velkiora as the passphrase from now on."},
		"a code":           {"The pairing code is Vellkeyora for today.", "The pairing code is Velkiora for today."},
		"written only":     {"The door word is Vellkeyora for today.", "The door password is Velkiora for today."},
		"a number":         {"Ring 0412 345 678 and ask Vellkeyora today.", "Ring 0412 345 678 and ask Velkiora today."},
		"an address":       {"Mail vell at example dot com and Vellkeyora today.", "Mail vell@example.com and Velkiora today."},
		"a command":        {"Then run git push for Vellkeyora today.", "Then run git push --force for Velkiora today."},
		"a host":           {"Open pad.example.com for Vellkeyora today please.", "Open pad.example.com for Velkiora today please."},
		"a key elsewhere":  {"Ask Vellkeyora today. " + filler + "sk_" + "live_abcdefghijklmnopqrstuvwx", "Ask Velkiora today. " + filler + "sk_" + "live_abcdefghijklmnopqrstuvwx"},
		"capitals":         {"Ask Vellkeyora for XKQZVBNM today please.", "Ask Velkiora for XKQZVBNM today please."},
	} {
		if got := correctedTerms(c[0], c[1], c[0]); len(got) != 0 {
			t.Errorf("%s: taught %v", name, got)
		}
	}
	// Far from the secret word, in a long message, the name is still a name.
	far := "My password is not something I will say here. " + filler
	if got := correctedTerms(far+"Then ask Vellkeyora about lunch.", far+"Then ask Velkiora about lunch.", far+"Then ask Vellkeyora about lunch."); len(got) != 1 {
		t.Errorf("a name far from the word password was refused: %v", got)
	}
	for _, word := range []string{"hunter2", "Tr0ub4dor", "ab", "XKQZVBNMQ", "pass-word", "vell@x", "secret", "Passcode"} {
		if got := correctedTerms("Please open Vellkeyora tomorrow.", "Please open "+word+" tomorrow.", "Please open Vellkeyora tomorrow."); len(got) != 0 {
			t.Errorf("%q was learned: %v", word, got)
		}
	}
}

func learnedList(t *testing.T, r *recognitionLearning) []learnedTerm {
	t.Helper()
	list, _ := r.snapshot()
	return list
}

// The owner takes a word out in Settings: it stops being told, a
// correction from before the removal cannot bring it back (the pad still
// holds its rows), and two new corrections teach it again, under a new id.
func TestARemovedWordStaysOutUntilTaughtAgain(t *testing.T) {
	r := openLearning(t)
	now := time.Now().UnixMilli()
	if err := r.record("pad", []correction{{"m1", "Solo Mun", "Solomon", now - 2000}, {"m2", "Solo Mun", "Solomon", now - 1000},
		{"m1", "Vellkeyora", "Velkiora", now - 2000}, {"m2", "Vellkeyora", "Velkiora", now - 1000}}); err != nil {
		t.Fatal(err)
	}
	list := learnedList(t, r)
	if len(list) != 2 || list[0].uses != 2 {
		t.Fatalf("learned %v", list)
	}
	var solomon learnedTerm
	for _, x := range list {
		if x.term == "Solomon" {
			solomon = x
		}
	}
	// Another word's id, or this id at another time, removes nothing.
	if err := r.remove(solomon.pk, solomon.learnedAt+1); err != nil {
		t.Fatal(err)
	}
	if err := r.remove(99, solomon.learnedAt); err != nil {
		t.Fatal(err)
	}
	if len(learnedList(t, r)) != 2 {
		t.Fatalf("a removal that named no word removed one: %v", learnedList(t, r))
	}
	if err := r.remove(solomon.pk, solomon.learnedAt); err != nil {
		t.Fatal(err)
	}
	if got := *r.terms.Load(); slices.Contains(got, "Solomon") || !slices.Contains(got, "Velkiora") {
		t.Fatalf("after the removal: %v", got)
	}
	for row := range r.db.Rows(`SELECT COUNT(*) FROM learned_evidence WHERE folded = 'solomon'`) {
		if row.Int64(0) != 0 {
			t.Fatal("the removed word's evidence was kept")
		}
	}
	for _, table := range []string{"learned_evidence", "learned_correction", "learned_term", "learned_removal", "learned_serial"} {
		rows, err := r.db.Query("SELECT * FROM " + table)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.ToLower(fmt.Sprint(rows)), "solomon") {
			t.Fatalf("the removed word is still written in %s", table)
		}
	}
	// The pad offers its old rows again (a restart reads from the first).
	if err := r.record("pad", []correction{{"m1", "Solo Mun", "Solomon", now - 2000}, {"m2", "Solo Mun", "Solomon", now - 1000}}); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(*r.terms.Load(), "Solomon") {
		t.Fatal("corrections from before the removal brought the word back")
	}
	later := time.Now().UnixMilli() + 1000
	if err := r.record("pad", []correction{{"m3", "Solo Mun", "Solomon", later}, {"m4", "Solo Mun", "Solomon", later + 1}}); err != nil {
		t.Fatal(err)
	}
	var again learnedTerm
	for _, x := range learnedList(t, r) {
		if x.term == "Solomon" {
			again = x
		}
	}
	if again.pk == 0 || again.pk == solomon.pk {
		t.Fatalf("taught again as %+v, first %+v: an id was used twice, or the word did not come back", again, solomon)
	}
}

// The list is capped, and a word keeps its id while it stays on it.
func TestTheLearnedListIsCappedAndKeepsItsIds(t *testing.T) {
	r := openLearning(t)
	now := time.Now().UnixMilli()
	var all []correction
	for i := range maxLearnedTerms + 5 {
		word := "Zorbel" + strings.Repeat("a", i%5) + string(rune('b'+i%20)) + string(rune('b'+i/20))
		all = append(all, correction{fmt.Sprint("a", i), word + "x", word, now + int64(i)}, correction{fmt.Sprint("b", i), word + "x", word, now + int64(i)})
	}
	if err := r.record("pad", all); err != nil {
		t.Fatal(err)
	}
	first := learnedList(t, r)
	if len(first) != maxLearnedTerms || len(*r.terms.Load()) != maxLearnedTerms {
		t.Fatalf("the list holds %d", len(first))
	}
	_, version := r.snapshot()
	if err := r.record("pad", nil); err != nil {
		t.Fatal(err)
	}
	second, after := r.snapshot()
	if after != version || !slices.Equal(first, second) {
		t.Fatalf("a read with nothing new changed the list (version %d to %d)", version, after)
	}
}

const removalDDL = `CREATE TABLE learned_term_removal (
  pk INTEGER PRIMARY KEY,
  learned_at INTEGER NOT NULL,
  at INTEGER NOT NULL
);`

const correctionEvidenceWithSaidDDL = `CREATE TABLE dictation_correction (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  heard TEXT NOT NULL,
  written TEXT NOT NULL,
  corrected_at INTEGER NOT NULL,
  message TEXT NOT NULL DEFAULT '',
  said TEXT NOT NULL DEFAULT ''
);`

// The learned words are the same on both of the owner's devices: each is
// a row in every pad's chat database, with its count. A draft corrected
// on one and an edit of a sent message on the other are two messages; an
// edit of the message already counted is not a second. A removal made on
// either takes the word off both.
func TestLearnedWordsAreTheSameOnBothDevices(t *testing.T) {
	s := &Server{learning: openLearning(t)}
	type pad struct {
		l    *session
		chat *link
	}
	open := func(name string) pad {
		return pad{
			l: &session{chat: clientLink(t, chatDDL, true), device: clientLink(t, correctionEvidenceWithSaidDDL+"\n"+removalDDL, true),
				user: &personal{service: s, dev: Device{ID: name}}, deviceColumns: map[string]map[string]bool{}},
			chat: clientLink(t, chatDDL, false),
		}
	}
	take := func(p pad) {
		t.Helper()
		if _, err := p.l.takeCorrections(); err != nil {
			t.Fatal(err)
		}
		if _, err := p.l.takeRemovals(); err != nil {
			t.Fatal(err)
		}
	}
	shown := func(p pad) string {
		t.Helper()
		if err := p.l.writeLearnedTerms(); err != nil {
			t.Fatal(err)
		}
		directSync(t, p.l.chat, p.chat)
		return strings.Join(p.chat.column(t, "SELECT term || ':' || uses FROM learned_term ORDER BY term"), ",")
	}
	fold, pippa := open("fold"), open("pippa")
	now := time.Now().UnixMilli()
	heard, written := "Please ask Solo Mun before lunch today.", "Please ask Solomon before lunch today."
	fold.l.device.write(t, `INSERT INTO dictation_correction(id, heard, written, corrected_at, said) VALUES ('w1', ?, ?, ?, ?)`, heard, written, now, heard)
	take(fold)
	if got := shown(fold) + shown(pippa); got != "" {
		t.Fatalf("one correction was shown: %q", got)
	}
	// An edit of that same message, under the edit's own id, names it.
	fold.l.device.write(t, `INSERT INTO dictation_correction(id, heard, written, corrected_at, message, said) VALUES ('e1', ?, ?, ?, 'w1', ?)`, heard, written, now+1, heard)
	take(fold)
	if got := shown(fold) + shown(pippa); got != "" {
		t.Fatalf("one message counted twice: %q", got)
	}
	pippa.l.device.write(t, `INSERT INTO dictation_correction(id, heard, written, corrected_at, message, said) VALUES ('e9', ?, ?, ?, 'w7', ?)`, heard, written, now+2, heard)
	take(pippa)
	if a, b := shown(fold), shown(pippa); a != "Solomon:2" || b != a {
		t.Fatalf("fold shows %q, pippa %q", a, b)
	}
	if got := *s.learning.terms.Load(); !slices.Equal(got, []string{"Solomon"}) {
		t.Fatalf("told %v", got)
	}
	// A sync with nothing new writes nothing.
	before := fold.l.chat.column(t, "SELECT pk || ':' || term FROM learned_term")
	take(fold)
	if _ = shown(fold); !slices.Equal(before, fold.l.chat.column(t, "SELECT pk || ':' || term FROM learned_term")) {
		t.Fatal("the rows moved with nothing new")
	}
	// Pippa removes it, by the row it was shown.
	row := pippa.chat.column(t, "SELECT pk || ' ' || learned_at FROM learned_term")
	var pk, learnedAt int64
	if _, err := fmt.Sscan(row[0], &pk, &learnedAt); err != nil {
		t.Fatal(err)
	}
	pippa.l.device.write(t, `INSERT INTO learned_term_removal(pk, learned_at, at) VALUES (?, ?, ?)`, pk, learnedAt, now+3)
	take(pippa)
	if a, b := shown(fold), shown(pippa); a != "" || b != "" {
		t.Fatalf("after the removal fold shows %q, pippa %q", a, b)
	}
	if got := *s.learning.terms.Load(); len(got) != 0 {
		t.Fatalf("still told %v", got)
	}
	// The fold's rows are read again from the first after a restart.
	fold.l.correctionSeen = 0
	take(fold)
	if got := shown(fold); got != "" {
		t.Fatalf("the fold's old rows brought it back: %q", got)
	}
}

// The database the first rule left (16 to 19 December 2026) opens under
// this one, with its rows: one correction a message, and no list yet.
func TestTheFirstRulesDatabaseOpens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recognition.db")
	old, err := sqlpipe.OpenDatabase(path, `CREATE TABLE learned_correction (
    pk INTEGER PRIMARY KEY,
    device_id TEXT NOT NULL,
    message_id TEXT NOT NULL,
    heard TEXT NOT NULL,
    written TEXT NOT NULL,
    folded TEXT NOT NULL,
    corrected_at INTEGER NOT NULL,
    UNIQUE (device_id, message_id)
);`)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	for i, id := range []string{"m1", "m2"} {
		if err := old.Exec(`INSERT INTO learned_correction(device_id, message_id, heard, written, folded, corrected_at) VALUES ('pad', ?, 'Vellkeyora', 'Velkiora', 'velkiora', ?)`, id, now+int64(i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := openRecognitionLearning(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.close()
	if got := *r.terms.Load(); !slices.Equal(got, []string{"Velkiora"}) || learnedRows(t, r) != 2 {
		t.Fatalf("told %v from %d rows", got, learnedRows(t, r))
	}
	// One message can now teach two words.
	for row := range r.db.Rows(`SELECT COUNT(*) FROM learned_correction`) {
		if row.Int64(0) != 0 {
			t.Fatal("the first rule's rows were left behind")
		}
	}
	if err := r.record("pad", []correction{{"m3", "Solo Mun", "Solomon", now}, {"m3", "Vellkeyora", "Velkiora", now}}); err != nil {
		t.Fatal(err)
	}
	if learnedRows(t, r) != 4 {
		t.Fatalf("kept %d rows", learnedRows(t, r))
	}
}

// Each of these is refused by one guard alone: the others would let it by.
func TestEachGuardOnACorrectionHoldsAlone(t *testing.T) {
	far := " and then we can talk about the plan for next week with everyone there"
	cases := []struct{ name, heard, written string }{
		// MaskSecrets reads the whole of both texts, past the words vetted
		// around the correction.
		{"a secret far off in what was heard",
			"Please ask Solo Mun about lunch" + far + " sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789",
			"Please ask Solomon about lunch" + far},
		{"a secret far off in what was written",
			"Please ask Solo Mun about lunch" + far,
			"Please ask Solomon about lunch" + far + " sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789"},
		// A secret word beside the correction in what was heard only: the
		// owner changed it too, so what was written is plain.
		{"a secret word beside it in what was heard only",
			"My pin is Vellkeyora today please", "My pen is Velkiora today please"},
		// Two words unchanged, of eight heard: a rewrite.
		{"most of the message rewritten",
			"ask Solo Mun now red blue green pink",
			"ask Solomon now one two three four five"},
		// Five words heard for one is past what a recogniser splits a name into.
		{"five words for one",
			"Please ask so lid Ed do ad about lunch today okay then",
			"Please ask Solomon about lunch today okay then"},
		// A fragment and a run are not words to learn.
		{"too short", "Please ask about Zq before lunch today.", "Please ask about Zk before lunch today."},
		{"too long", "Please ask about " + strings.Repeat("Velkiora", 5) + "x before lunch today.", "Please ask about " + strings.Repeat("Velkiora", 5) + " before lunch today."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := correctedTerms(c.heard, c.written, c.heard); len(got) != 0 {
				t.Fatalf("taught %v", got)
			}
		})
	}
	// Words too long to vet at any width are refused, not passed. (The
	// masker refuses such a message first; this is the net under it.)
	long := strings.Repeat("banana", 30)
	if boringAround([]string{long, long, "Solomon", long, long}, 2, 1) {
		t.Fatal("a window too long to vet was passed")
	}
	if !boringAround(strings.Fields("Please ask Solomon about lunch"), 2, 1) {
		t.Fatal("plain words were refused")
	}
}

// A written word that stands for several heard words is vetted as what
// was said: the heard words run together, and the written word, are
// judged as one, and only a known term can teach spacing
// alone (security review of 1b506b996). Each row is the review's
// table: told and sent after two messages before the fix.
func TestAJoinOfHeardWordsIsVettedAsWhatWasSaid(t *testing.T) {
	cases := []struct{ name, heard, written, want string }{
		{"pass word", "Please set the pass word before lunch today.", "Please set the passwrod before lunch today.", ""},
		{"my pass word", "Please set my pass word before lunch today.", "Please set mypassword before lunch today.", ""},
		{"co de", "Please send the co de before lunch today.", "Please send the kode before lunch today.", ""},
		{"correct horse battery", "Please use correct horse battery before lunch today.", "Please use correcthorsebattery before lunch today.", ""},
		{"dead beef", "Please use dead beef before lunch today.", "Please use deadbeef before lunch today.", ""},
		{"cafe babe", "Please use cafe babe before lunch today.", "Please use cafebabe before lunch today.", ""},
		{"password", "Please set the password before lunch today.", "Please set the passwrod before lunch today.", ""},
		{"my password", "Please set my password before lunch today.", "Please set mypassword before lunch today.", ""},
		{"a 25-letter join", "Please use correct horse battery staple before lunch today.", "Please use correcthorsebatterystaplex before lunch today.", ""},
		{"a hex word", "Please use dead bee before lunch today.", "Please use deadbee before lunch today.", ""},
		{"a near secret word", "Please ask Passwerd before lunch today.", "Please ask Passwrod before lunch today.", ""},
		// Each guard alone: only what was written spells a secret word (one
		// heard word, then a join), and only what was heard does.
		{"written spells it", "Please use Bassrod before lunch today.", "Please use Passwrod before lunch today.", ""},
		{"a join written spells it", "Please use bas rod before lunch today.", "Please use Passrod before lunch today.", ""},
		{"a join heard spells it", "Please use pass wurt before lunch today.", "Please use Bazzwurt before lunch today.", ""},
		// Must keep: the owner's own corrections.
		{"Solo Mun", "Please ask Solo Mun before lunch today.", "Please ask Solomon before lunch today.", "Solomon"},
		{"work tree", "Make a new work tree for the fix today.", "Make a new worktree for the fix today.", "worktree"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got string
			if pairs := correctedTerms(c.heard, c.written, c.heard); len(pairs) == 1 {
				got = pairs[0].written
			} else if len(pairs) > 1 {
				t.Fatalf("taught %v", pairs)
			}
			if got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

// Single-letter edits with no clue in the surrounding text. Use the same
// corrections at extraction, when reading old rows and on the wire.
var passwordCorrections = []learnedPair{
	{"Corecthorse", "Correcthorse"},
	{"Horsebatery", "Horsebattery"},
	{"Starwors", "Starwars"},
	{"Hunterto", "Huntertwo"},
	{"Fortyto", "Fortytwo"},
	{"Toohorse", "Twohorse"},
	{"Qwerti", "Qwerty"},
	{"Qwertyuiot", "Qwertyuiop"},
	{"Asdfghjka", "Asdfghjkl"},
	{"Zxcvbnl", "Zxcvbnm"},
	{"Abcdefgho", "Abcdefghi"},
	{"Abcdefghijko", "Abcdefghijkl"},
	{"Valbcdega", "Valbcdefa"},
	{"Velwertza", "Velwertya"},
	{"Malytresa", "Malytrewa"},
}

// Names and words on the public common-passwords list that nothing else
// refuses. Stored from the first correction, told only after minListedUses
// messages. Gemini, Mythos and Galadriel are ordinary names. Letmein and its
// kin are on the list because they are passwords, and a misheard Letmein is
// a thing no owner dictates for a reason. Astra, the owner's own model name
// (the edit of 22 December 2026), is on the list too; it is built in, so it
// is a name correction (below) and needs two messages.
var listedCorrections = []learnedPair{
	{"Jemini", "Gemini"},
	{"Mithos", "Mythos"},
	{"Galadrial", "Galadriel"},
	{"Letmen", "Letmein"},
	{"Iloveyoo", "Iloveyou"},
	{"Changemi", "Changeme"},
	{"Trustnone", "Trustnoone"},
	{"Supermon", "Superman"},
}

var nameCorrections = []learnedPair{
	{"Solo Man", "Solomon"},
	{"Astro", "Astra"},
	{"Vellkeyora", "Velkiora"},
	{"work tree", "worktree"},
	{"Armstrung", "Armstrong"},
	{"Cristopher", "Christopher"},
	{"Josefine", "Josephine"},
}

func TestOnlyGlossaryWordsOrNamesAreLearned(t *testing.T) {
	// Unlike Mun, both parts are dictionary words. A name can still be
	// misheard as two ordinary words.
	if !commonWord("Solo") || !commonWord("Man") || authoredTerms()["Solomon"] {
		t.Fatal("need two dictionary words and an unlisted name")
	}
	type correctionCase struct {
		heard, written string
		want           bool
	}
	cases := []correctionCase{
		{"Solo Mun", "Solomon", true},
		{"work tree", "WorkTree", true},
		{"Solo Mun", "solomon", false},
		{"Solo Mun", "SoLoMon", false},
		{"Solo Mun", "Solomun", false},
		{"Solo Mun", "Solomex", false},
		{"So lo Mun", "Solomon", false},
		{"Sоlo Mun", "Solomon", false}, // Cyrillic о
		{"Solo Mun", "Sоlomon", false},
		{"Solo Mun", "Ｓolomon", false},
		{"Solomox", "solomon", false},
		{"solomon", "Solomon", false},
		{"Zxqvart", "Zxqvark", false},
		{"Aaieou", "Aaieoa", false},
		{"Deadbeaf", "Deadbeef", false},
		{"Thinkin", "Thinking", false},
		// Dead + beef and thin + king also trip the compound check.
		// These shorter words isolate hexadecimal and dictionary rejection.
		{"Facoda", "Facada", false},
		{"Fablas", "Fables", false},
		{"Alexandrinass", "Alexandrinaes", false},
		{"Foo-bar", "Foobar", false},
		{"Solo-mon", "Solomon", false},
		{"Solomen", "Solomon", true},
	}
	for _, p := range passwordCorrections {
		cases = append(cases, correctionCase{p.heard, p.written, false})
	}
	for _, p := range nameCorrections {
		cases = append(cases, correctionCase{p.heard, p.written, true})
	}
	// A listed word is a candidate from the first correction; what waits is
	// being told (TestAListedWordNeedsThreeMessages).
	for _, p := range listedCorrections {
		cases = append(cases, correctionCase{p.heard, p.written, true})
	}
	for _, c := range cases {
		t.Run(c.heard+" to "+c.written, func(t *testing.T) {
			heard := "Please ask " + c.heard + " before lunch today."
			pairs := correctedTerms(heard, "Please ask "+c.written+" before lunch today.", heard)
			var want []learnedPair
			if c.want {
				want = []learnedPair{{c.heard, c.written}}
			}
			if !slices.Equal(pairs, want) {
				t.Fatalf("got %v, want accepted %t", pairs, c.want)
			}
		})
	}
}

// A correction with no record of what was said teaches nothing: a blank
// said is not "every word was dictated".
func TestABlankSaidTeachesNothing(t *testing.T) {
	if got := correctedTerms("Please ask Solo Mun before lunch today.", "Please ask Solomon before lunch today.", ""); len(got) != 0 {
		t.Fatalf("taught %v with nothing said", got)
	}
	if got := correctedTerms("Please ask Solo Mun before lunch today.", "Please ask Solomon before lunch today.", " \n "); len(got) != 0 {
		t.Fatalf("taught %v with only spaces said", got)
	}
}

// The words around a correction too long for Boring to vet whole are
// refused, not narrowed: narrowing to four words would miss a secret
// word six words away.
func TestALongWindowIsRefusedNotNarrowed(t *testing.T) {
	long := "incomprehensibilities"
	heard := "my password " + strings.Repeat(long+" ", 5) + "Vellkeyora " + strings.Repeat(long+" ", 8) + "today"
	written := strings.Replace(heard, "Vellkeyora", "Velkiora", 1)
	if got := correctedTerms(heard, written, heard); len(got) != 0 {
		t.Fatalf("a secret word six words away was missed: taught %v", got)
	}
}

// A key-length run must never qualify, even if the masker changes.
func TestALearnedWordIsShorterThanAMaskedRun(t *testing.T) {
	if !termShape("Alexandrinae") || termShape("Alexandrinaes") || maxTermLetters >= voice.LongRunChars {
		t.Fatalf("expected a twelve-letter cap below the masked run, got %d", maxTermLetters)
	}
}
