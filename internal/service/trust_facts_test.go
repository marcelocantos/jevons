// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// errTestDisk is what a trust store that cannot be written answers, when a
// test has it refuse.
var errTestDisk = errors.New("the disk is full")

// What a test reads of a book, or puts in it, each an operation of its own.

func (b *stepUpBook) heldKey(id string) stepUpKey {
	b.lock()
	defer b.unlock()
	return b.device(id).stepUpKey
}

func (b *stepUpBook) putKey(id string, k stepUpKey) {
	b.lock()
	defer b.unlock()
	b.device(id).stepUpKey = k
}

func (b *stepUpBook) heldPairing(id string) (stepUpPairing, bool) {
	b.lock()
	defer b.unlock()
	return b.pairing(id)
}

func (b *stepUpBook) heldGate() int64 {
	b.lock()
	defer b.unlock()
	return b.metaLocked().PairingGate
}

func (b *stepUpBook) heldKeys() []StepUpKeyInfo {
	keys, err := b.keys()
	if err != nil {
		panic(err)
	}
	return keys
}

func (b *stepUpBook) hasChat(id, cred string, knock bool) bool {
	has, err := b.chatTrusted(id, cred, knock)
	return has && err == nil
}

func (b *outboundBook) wanted() []OutboundApprover {
	keys, err := b.wantedLocked()
	if err != nil {
		panic(err)
	}
	return keys
}

func refusalsOf(list []trustRefusal) map[string]string {
	out := map[string]string{}
	for _, r := range list {
		out[r.Item] = r.Problem
	}
	return out
}

func (t *trustStore) count(tb testing.TB, query string, args ...any) (n int) {
	tb.Helper()
	if err := t.read(func(db *sqlpipe.Database) error {
		for r := range db.Rows(query, args...) {
			if err := r.Err(); err != nil {
				return err
			}
			n = int(r.Int64(0))
		}
		return nil
	}); err != nil {
		tb.Fatal(err)
	}
	return n
}

// Every kind of fact comes back from its rows as it was written, with nothing
// left behind in memory between.
func TestTrustFactsComeBackAsTheyWereWritten(t *testing.T) {
	store, err := openTrustStore("")
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	s := newStepUpFacts(store)
	s.device.add(&stepUpDevice{ID: "d", stepUpKey: stepUpKey{PublicKey: "p", EnrolledAt: 1, Proof: "tee", Serials: "1,2", Platform: "android", Offered: "o",
		OfferedAt: 2, OfferedProof: "tee", Challenge: "c", OfferedSerials: "3", OfferedAttest: "a", OfferedPlatform: "ios"}, Ask: "ask", Forgotten: 3, Problem: "why"})
	s.challenge.add(&stepUpRecord{ID: "c", Action: "publish", Subject: "s", Summary: "m", Detail: []StepUpLine{{Label: "l", Text: "t"}, {Label: "i", Image: "aa"}},
		DetailDigest: "dd", Text: "text", Expires: 4, Status: "approved", By: "d", At: 5, Signature: "sig", Redeemed: true, RedeemedAt: 6, SecretHash: "h",
		Claimant: "who", Enrols: "e", Pairs: "p", Forgets: "f"})
	s.refusal.add(&stepUpRefusal{Kind: stepUpRefused, Pair: "x", At: 7})
	s.warning.add(&stepUpWarning{ID: "w", Device: "d", Name: "n", Key: "k", Pairing: "p", Kind: "enrolled", After: true, Why: "y", Proof: "tee", StaleList: 8, By: "b",
		At: 9, Seen: 10, SeenBy: "z"})
	s.pairing.add(&stepUpPairing{Device: "d", Cred: "c", Name: "n", Node: "o", State: "trusted", How: "mac", By: "b", At: 11, Challenge: "c", Asked: 12, Knocked: 13,
		Problem: "p", Text: "t", Signature: "s"})
	s.result.add(&trustRefusal{ID: "d/c", Device: "d", Item: "c", Problem: "no"})
	s.meta.add(&stepUpMeta{PairingGate: 14, Approving: true, NobodySince: 15})
	o := newOutboundFacts(store)
	o.contact.add(&outboundContact{ID: "c", Channel: "signal", Name: "n", Given: "g", InContacts: true, KnownAs: "k", Number: "1", NumberEnd: "2", NumberGiven: "3",
		TimerKnown: true, Timer: 4, Looked: 5, Address: "a", Identity: "i", Safety: "s", Status: "known", Problem: "p", Lines: true, Moved: "m", Changed: true,
		Alike: true, Avatar: []byte{1, 2}, Rev: 1, Pinned: true, Own: true, At: 6, VerifiedAt: 7, VerifiedBy: "v", Answered: map[string]int64{"d": 8}})
	o.draft.add(&outboundDraft{ID: "m", Rev: 2, Contact: "c", Body: "b", File: &outboundFile{Name: "f.md", Type: "text/markdown", Data: []byte("words")}, Note: "n",
		From: "f", Asked: "a", Request: "r", Called: "l", Picked: true, Teaches: &outboundMeaning{Name: "l", Was: "w", Said: true}, Taught: &outboundMeaning{Name: "l", Said: true}, Status: "unsure", Problem: "p",
		Changes: "h", Edited: true, At: 1, SettledAt: 2, SentBy: "d", Nonce: "nonce", Expires: 3, Answered: map[string]int64{"d": 4}, Delivery: "late",
		DeliveredAt: 5, Dismissed: true, Checking: true, Earlier: "maybe"})
	o.decision.add(&outboundDecision{Nonce: "nonce", Message: "m", MessageRev: 2, Contact: "c", ContactRev: 1, Device: "d", At: 6, Expires: 7, Challenge: "ch",
		Signature: "si", Detail: "de"})
	o.proposed.add(&outboundProposed{Draft: "m", At: 8})
	o.result.add(&trustRefusal{ID: "d/m", Device: "d", Item: "m", Problem: "no"})
	o.meta.add(&outboundMeta{Approvers: outboundApprovers{Known: true, Installed: []OutboundListed{{Name: "a", Key: "b"}}, Notice: "n", NoticeAt: 9, Problem: "p",
		Answered: map[string]int64{"d": 10}}, OwnKeyChanged: 11, OwnKeyAsked: 12})
	all := func() []any {
		return []any{s.device.all(), s.challenge.all(), s.refusal.all(), s.warning.all(), s.pairing.all(), s.result.all(), s.meta.all(),
			o.contact.all(), o.draft.all(), o.decision.all(), o.proposed.all(), o.result.all(), o.meta.all()}
	}
	each := func() []factKeeper { return append(s.each(), o.each()...) }
	sets := each()
	want := all()
	book := &factBook{store: store, sets: each}
	if err := book.keep(); err != nil {
		t.Fatal(err)
	}
	book.lock()
	book.unlock()
	for _, f := range sets {
		if f.dirty() {
			t.Fatalf("%T still holds something", f)
		}
	}
	// By value, not as JSON: a field that JSON leaves out must come back too.
	if got := all(); !reflect.DeepEqual(got, want) {
		t.Fatalf("came back as\n%s\nnot\n%s", encoded(got), encoded(want))
	}
	for _, f := range sets {
		if f.dirty() {
			t.Fatalf("%T would be written again as it was read", f)
		}
	}
}

// A snapshot puts back every kind of fact, and shares nothing with what goes
// on being changed: neither a fact in hand nor one read, made or dropped
// since.
func TestASnapshotPutsBackTheWholeState(t *testing.T) {
	f := newStepUpFixture(t)
	f.enrolApproved(t, "pippa", newStepUpFinger(t))
	r, err := f.book.request("publish", "repo=app", "Publish app", []StepUpLine{{Label: "a", Text: "b"}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	b := f.book
	b.lock()
	defer b.unlock()
	b.hold(stepUpRefused, "x", f.now.UnixMilli())
	b.keepPairing(stepUpPairing{Device: "fold", State: "trusted"})
	b.noteLocked("fold", r.ID, "why")
	if err := b.commitLocked(); err != nil {
		t.Fatal(err)
	}
	b.challenge(r.ID) // in hand; the rest is read after the snapshot
	facts := func() string {
		x := &b.facts
		return encoded([]any{x.device.all(), x.challenge.all(), x.refusal.all(), x.warning.all(), x.pairing.all(), x.result.all(), x.meta.all(), len(b.made)})
	}
	for _, f := range b.facts.each() {
		f.release()
	}
	b.challenge(r.ID)
	restore := b.snapshotLocked()
	want := facts()
	c := b.challenge(r.ID)
	c.Status, c.Detail[0].Text = "approved", "changed"
	b.device("fold").stepUpKey = stepUpKey{}
	b.device("new").Ask = "more"
	b.let(stepUpRefused, "x")
	b.facts.warning.all()[0].Seen = 1
	b.warnLocked(stepUpWarning{Kind: "forgotten", Device: "fold"})
	b.keepPairing(stepUpPairing{Device: "fold", State: "refused"})
	b.noteLocked("fold", r.ID, "")
	b.metaLocked().PairingGate, b.metaLocked().Approving = 99, false
	b.made = nil
	restore()
	if got := facts(); got != want {
		t.Fatalf("put back:\n%s\nwanted:\n%s", got, want)
	}
	for i, f := range b.facts.each() {
		if f.dirty() {
			t.Fatalf("after it was put back, kind %d would still be written", i)
		}
	}
}

// Facts that cannot be read are never taken for none: nothing is written over
// them, and nobody approves or has chat meanwhile.
func TestFactsThatCannotBeReadAreNotAnEmptyBook(t *testing.T) {
	f := newStepUpFixture(t)
	f.book.devices = func() []string { return []string{"fold"} }
	f.book.lock()
	f.book.metaLocked().PairingGate = 1
	f.book.keepPairing(stepUpPairing{Device: "fold", Cred: "c", State: "trusted"})
	f.book.unlock()
	run := func(sql string) {
		t.Helper()
		if err := f.book.store.read(func(db *sqlpipe.Database) error { return db.Exec(sql) }); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"step_up_key", "step_up_pairing", "step_up_meta", "step_up_challenge"} {
		run("ALTER TABLE " + table + " RENAME TO away")
		if keys, err := f.book.keys(); err == nil || keys != nil {
			t.Fatalf("with no %s the keys are %+v, %v", table, keys, err)
		}
		if table != "step_up_key" && table != "step_up_challenge" && f.book.hasChat("fold", "another", false) {
			t.Fatalf("with no %s a pairing has chat", table)
		}
		if table == "step_up_key" || table == "step_up_meta" {
			if reply := f.book.askForget("fold"); reply.Status != "" || !strings.HasPrefix(reply.Problem, "nothing was dropped") {
				t.Fatalf("with no %s: %+v", table, reply)
			}
		}
		f.book.sweep()
		f.book.prune()
		run("ALTER TABLE away RENAME TO " + table)
	}
	if len(f.book.heldKeys()) != 1 || !f.book.hasChat("fold", "c", false) || f.book.heldGate() != 1 {
		t.Fatal("what could be read again is not what was there")
	}
}

// What an earlier build kept in its two files is taken into the rows once, and
// the files are left saying so: with the rows lost, or an earlier build run
// again, nothing of them comes back.
func TestTheEarlierFilesAreTakenOnce(t *testing.T) {
	f := newTrustRestartFixture(t)
	paired, err := f.s.pairedDevices()
	if err != nil || len(paired) != 1 {
		t.Fatalf("%v %v", paired, err)
	}
	cred := paired[0].Cred
	f.stop()
	key, old := newStepUpFinger(t).public, time.UnixMilli(f.now.UnixMilli()-1000).UnixMilli()
	stepUp := f.root + "/step-up.json"
	outbound := f.root + "/outbound.json"
	for path, value := range map[string]any{
		stepUp: map[string]any{"Keys": map[string]stepUpKey{f.fold.ID: {PublicKey: key, EnrolledAt: old, Proof: "tee"}},
			"Challenges": map[string]*stepUpRecord{}, "Pairings": map[string]stepUpPairing{f.fold.ID: {Cred: cred, Name: "Fold", State: "trusted", How: "mac", At: old}}, "PairingGate": old,
			"Refused": map[string]int64{"r": old}, "Warnings": []stepUpWarning{{ID: "w", Kind: "forgotten", At: old}}},
		outbound: map[string]any{"Contacts": map[string]*outboundContact{"c1": {ID: "c1", Channel: "signal", Name: "Imogen", Status: "known"}},
			"Drafts": map[string]*outboundDraft{"m1": {ID: "m1", Rev: 1, Contact: "c1", Body: "Under way.", Status: "sending", SentBy: f.fold.ID, Nonce: "n1", At: old,
				File: &outboundFile{Name: "a.md", Type: "text/markdown", Data: []byte("a")}}}, "Proposed": []int64{old, old}},
	} {
		if err := save(path, value); err != nil {
			t.Fatal(err)
		}
	}
	f.start(false)
	check := func(when string) {
		t.Helper()
		if got := f.s.stepup.heldKey(f.fold.ID).PublicKey; got != key {
			t.Fatalf("%s: the key is %.12q", when, got)
		}
		d := f.s.outbound.command(OutboundCommand{Op: "status", ID: "m1"}).Draft
		if d == nil || d.Status != "unsure" {
			t.Fatalf("%s: the message under way: %+v", when, d)
		}
	}
	check("taken")
	if n := f.s.trust.count(t, "SELECT count(*) FROM outbound_rate"); n != 2 {
		t.Fatalf("%d proposals counted", n)
	}
	f.assertNoSideLedgers()
	f.start(false)
	check("after a restart")
	// Forgotten since: the file does not bring it back.
	if _, err := f.s.stepup.forget(f.fold.ID); err != nil {
		t.Fatal(err)
	}
	f.start(false)
	if len(f.s.stepup.heldKeys()) != 0 {
		t.Fatal("a forgotten key came back")
	}
	f.stop()
	// One that is not a book stops the service.
	if err := save(stepUp, "not a book"); err != nil {
		t.Fatal(err)
	}
	store, err := openTrustStore(f.root + "/trust.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	if _, err := openStepUpBookInStore(store, stepUp, func(string) bool { return true }, func(string) string { return "" }); err == nil {
		t.Fatal("a damaged step-up.json opened as an empty book")
	}
	// Nor is part of one taken: what is here stays.
	warned := "SELECT count(*) FROM step_up_warning_fact"
	before := store.count(t, warned)
	if err := save(stepUp, map[string]any{"Keys": map[string]stepUpKey{"other": {PublicKey: key}}, "Pairings": 5}); err != nil {
		t.Fatal(err)
	}
	if _, err := openStepUpBookInStore(store, stepUp, func(string) bool { return true }, func(string) string { return "" }); err == nil {
		t.Fatal("a step-up.json damaged in part was taken")
	}
	if before == 0 || store.count(t, warned) != before || store.count(t, "SELECT count(*) FROM step_up_key WHERE id = 'other'") != 0 {
		t.Fatalf("part of a damaged file was kept (%d warnings before)", before)
	}
	if fi, err := os.Stat(f.root + "/trust.db"); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("others can read trust.db: %v, %v", fi, err)
	}
}

// An approval names a person as they were, by a count of their changes: what
// an approval rests on moves it, and nothing else does.
func TestAPersonsRevisionCountsWhatAnApprovalRestsOn(t *testing.T) {
	book, err := openOutboundBook("")
	if err != nil {
		t.Fatal(err)
	}
	edit := func(fn func(*outboundContact)) int {
		book.lock()
		if book.contact("c") == nil {
			book.facts.contact.add(&outboundContact{ID: "c", Channel: "signal", Status: "known"})
		}
		fn(book.contact("c"))
		book.unlock()
		book.lock()
		defer book.unlock()
		return book.contact("c").Rev
	}
	if got := edit(func(*outboundContact) {}); got != 1 {
		t.Fatalf("made at %d", got)
	}
	if got := edit(func(c *outboundContact) { c.Looked, c.Problem = 5, "p" }); got != 1 {
		t.Fatalf("looked at again: %d", got)
	}
	if got := edit(func(c *outboundContact) { c.Identity = "other" }); got != 2 {
		t.Fatalf("another key: %d", got)
	}
}
