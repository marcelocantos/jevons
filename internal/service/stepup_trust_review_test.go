// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// What the review of step-up for pairing found (2026-12-23), each as a
// test: the reviewer's three probes, and the faults read out of the code.

// Probe 1. The first look at the pairings cannot be saved (a full disk, at
// the first start of a service that asks pairings for a fingerprint). Then
// nothing of it stands, the gate included: no device loses its chat, the
// Mac's word is not opened, and the next look does it all again.
func TestAFirstReviewThatCannotBeKeptLeavesEveryPairingAsItWas(t *testing.T) {
	root := privateTestRoot(t)
	s := &Server{registry: Registry{Root: root}, sessions: map[string]*session{}}
	fold, _ := pairForRevoke(t, s.registry, "Fold")
	pippa, _ := pairForRevoke(t, s.registry, "Pippa")
	s.config.StepUpDevices = []string{fold.ID}
	if err := s.openStepUp(root); err != nil {
		t.Fatal(err)
	}
	// As a service that has never looked: the book openStepUp made, emptied.
	book := s.stepup
	fresh := func() {
		book.lock()
		dropAll(&book.facts.pairing)
		dropAll(&book.facts.warning)
		book.metaLocked().PairingGate = 0
		book.unlock()
	}
	fresh()
	chat := func(id string) bool {
		list, err := s.chatDevices()
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range list {
			if d.ID == id {
				return d.Chat
			}
		}
		t.Fatalf("device %s is not paired", id)
		return false
	}
	book.store.refuse = errTestDisk // the save fails
	s.reviewPairings()
	book.lock()
	gate, held, warned := book.metaLocked().PairingGate, len(book.facts.pairing.all()), len(book.facts.warning.all())
	book.unlock()
	if gate != 0 || held != 0 || warned != 0 {
		t.Fatalf("after a look that was not kept: gate %d, %d pairings, %d warnings", gate, held, warned)
	}
	if !chat(fold.ID) || !chat(pippa.ID) {
		t.Fatal("a device lost its chat to a look that could not be saved")
	}
	// The Mac's word is not what stands in for the lost look.
	for _, confirm := range []bool{false, true} {
		if reply := book.trust(fold.ID, confirm); reply.Status != "open" {
			t.Fatalf("jevons pad trust (confirm %t) was answered %+v", confirm, reply)
		}
	}
	// Still failing: still as it was, however often it looks.
	for range 3 {
		s.reviewPairings()
	}
	if !chat(fold.ID) || !chat(pippa.ID) {
		t.Fatal("a device lost its chat to a look that could not be saved")
	}
	// The disk is back: the next look takes stock, as the first would have.
	book.store.refuse = nil
	s.reviewPairings()
	book.lock()
	p, _ := book.pairing(fold.ID)
	q, _ := book.pairing(pippa.ID)
	ok := book.metaLocked().PairingGate != 0 && p.How == "existing" && p.State == "trusted" && q.How == "existing"
	book.unlock()
	if !ok || !chat(fold.ID) || !chat(pippa.ID) {
		t.Fatalf("once it could be saved: %+v %+v", p, q)
	}
	reopened, err := openStepUpBook(filepath.Join(root, "trust.db"), nil, s.stepUpName)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.close()
	if n := reopened.store.count(t, "SELECT count(*) FROM step_up_pairing"); reopened.heldGate() == 0 || n != 2 {
		t.Fatalf("the store holds %d pairings", n)
	}
}

// Probe 3. A refusal on a pad stands against the Mac asking again, as it
// does against any requester: `jevons pad trust` in a loop makes no card,
// and leaves the other step-ups their room. Chat turned off and on is the
// same pairing, and no way round. A card that lapsed is put up again only
// half an hour after it was.
func TestThePadsRefusalStandsAgainstTheMacAskingAgain(t *testing.T) {
	f := newPairingFixture(t)
	phone := f.pair(t, "Phone")
	f.s.reviewPairings()
	c := f.card(phone.ID)
	if c == nil {
		t.Fatal("no card")
	}
	f.s.stepup.answer(f.fold.ID, c.ID, "refuse", "", "")
	refused := f.now
	cards := func() int {
		n := 0
		for _, r := range f.s.stepup.view("").records {
			if r.Pairs == phone.ID {
				n++
			}
		}
		return n
	}
	for range 20 {
		f.now = f.now.Add(time.Second)
		reply := f.s.stepup.command(StepUpCommand{Op: "trust", Device: phone.ID, Confirm: true})
		if reply.Status != "refused" || !strings.Contains(reply.Note, "stands until "+refused.Add(stepUpStands).Format("15:04")) || f.card(phone.ID) != nil {
			t.Fatalf("asked again a moment after a refusal: %+v", reply)
		}
	}
	if n := cards(); n != 1 {
		t.Fatalf("%d cards were made of one refused pairing", n)
	}
	// Chat off and on again, with the service looking between: the same
	// pairing, and the same refusal.
	for range 3 {
		for _, to := range []string{"off", "on"} {
			if err := f.s.registry.Set(phone.ID, to); err != nil {
				t.Fatal(err)
			}
			f.s.reviewPairings()
		}
		f.asks(t, phone.ID)
		f.s.reviewPairings()
		if reply := f.s.stepup.trust(phone.ID, false); reply.Status != "refused" || f.card(phone.ID) != nil || f.chat(t, phone.ID) {
			t.Fatalf("chat off and on put a refused pairing up again: %+v", reply)
		}
	}
	// Nothing else was starved: another approval can still be asked for.
	if r, err := f.s.stepup.request("publish", "repo=x", "Publish x", nil, 0); err != nil || r.Status != "pending" {
		t.Fatalf("a publish could not be asked for: %+v %v", r, err)
	}
	if list, _, _ := f.s.stepup.pairings(); !strings.Contains(list[0].Words+list[1].Words, "that stands until "+refused.Add(stepUpStands).Format("15:04")) {
		t.Fatalf("the Mac's list does not say until when: %+v", list)
	}
	// Once the refusal has stood its time, the Mac may ask again.
	f.now = refused.Add(stepUpStands)
	reply := f.s.stepup.trust(phone.ID, false)
	again := f.card(phone.ID)
	if reply.Status != "pending" || again == nil || f.chat(t, phone.ID) {
		t.Fatalf("after the refusal stood its time: %+v", reply)
	}
	asked := f.now
	// It lapses unanswered. The Mac asking at once gets no new card.
	f.now = f.now.Add(stepUpMaxTTL + time.Second)
	f.s.stepup.sweep()
	for range 5 {
		f.now = f.now.Add(time.Second)
		reply = f.s.stepup.trust(phone.ID, true)
		if reply.Status != "blocked" || !strings.Contains(reply.Note, "lapsed unanswered") ||
			!strings.Contains(reply.Note, "again from "+asked.Add(stepUpPairAgain).Format("15:04")) || f.card(phone.ID) != nil {
			t.Fatalf("asked again a moment after a lapse: %+v", reply)
		}
	}
	f.now = asked.Add(stepUpPairAgain)
	if reply = f.s.stepup.trust(phone.ID, false); reply.Status != "pending" || f.card(phone.ID) == nil {
		t.Fatalf("half an hour after the lapsed card: %+v", reply)
	}
	if problem := f.approve(f.card(phone.ID)); problem != "" || !f.chat(t, phone.ID) {
		t.Fatal(problem)
	}
}

// Probe 2. Turning the only approver's chat off and on (which drops the
// approval of its own chat, with its pairing left as it is) is no way to
// the Mac's word for another device: the approver is still named and paired
// with chat on, by the registry's word, and that is what the rule asks.
func TestTheApproversChatTurnedOffAndOnIsNoWayToTheMacsWord(t *testing.T) {
	f := newPairingFixture(t)
	rogue := f.pair(t, "Rogue")
	f.s.reviewPairings()
	for _, to := range []string{"off", "on"} {
		if err := f.s.registry.Set(f.fold.ID, to); err != nil {
			t.Fatal(err)
		}
		f.s.reviewPairings()
	}
	turned := f.now
	for _, confirm := range []bool{false, true} {
		reply := f.s.stepup.command(StepUpCommand{Op: "trust", Device: rogue.ID, Confirm: confirm})
		if reply.Status != "blocked" || !strings.Contains(reply.Note, "Fold ("+f.fold.ID+") is named to approve") ||
			!strings.Contains(reply.Note, "the Mac's word is not taken for another device") || f.chat(t, rogue.ID) {
			t.Fatalf("with the fold's chat turned off and on, trust (confirm %t) answered %+v", confirm, reply)
		}
	}
	// The way back is the fold's own chat, and that is not at once either:
	// a device approved until a moment ago.
	if reply := f.s.stepup.trust(f.fold.ID, true); reply.Status != "blocked" || !strings.Contains(reply.Note, "not taken until "+turned.Add(stepUpCoolOff).Format("15:04")) || f.chat(t, f.fold.ID) {
		t.Fatalf("the fold, at once: %+v", reply)
	}
	f.now = turned.Add(stepUpCoolOff)
	if reply := f.s.stepup.trust(rogue.ID, true); reply.Status != "blocked" || f.chat(t, rogue.ID) {
		t.Fatalf("an hour on, the rogue device is still not the Mac's to give chat: %+v", reply)
	}
	if reply := f.s.stepup.trust(f.fold.ID, false); reply.Status != "bootstrap" || f.chat(t, f.fold.ID) {
		t.Fatalf("the fold, unconfirmed: %+v", reply)
	}
	if reply := f.s.stepup.trust(f.fold.ID, true); reply.Status != "trusted" || !f.chat(t, f.fold.ID) {
		t.Fatalf("the fold, confirmed: %+v", reply)
	}
	// Loud: the fold's own return is warned of. And the other device now
	// waits for the fold's fingerprint, as it always should have.
	ws := f.s.stepup.view("").warnings
	if w := ws[len(ws)-1]; w.Kind != stepUpWarnPaired || w.Device != f.fold.ID || w.Seen != 0 {
		t.Fatalf("%+v", w)
	}
	if reply := f.s.stepup.trust(rogue.ID, true); reply.Status != "pending" || f.chat(t, rogue.ID) {
		t.Fatalf("with the fold back: %+v", reply)
	}
}

// The cool-off. When the devices that approve go from some to none (the
// only approver revoked, which is how a process on the Mac reaches the
// Mac's word), the Mac's word is refused for an hour, and says until when.
// A restart does not shorten it, and a first setup, where no device ever
// approved, does not wait.
func TestTheMacsWordWaitsAnHourAfterTheLastApproverGoes(t *testing.T) {
	f := newPairingFixture(t)
	phone := f.pair(t, "Phone")
	f.s.reviewPairings()
	if err := Revoke(f.s.registry.Root, f.fold.ID); err != nil {
		t.Fatal(err)
	}
	gone := f.now
	// Asked before the service has looked again: trust sees it for itself.
	until := "not taken until " + gone.Add(stepUpCoolOff).Format("15:04")
	for _, confirm := range []bool{false, true} {
		if reply := f.s.stepup.trust(phone.ID, confirm); reply.Status != "blocked" || !strings.Contains(reply.Note, until) || !strings.Contains(reply.Note, "none does now") || f.chat(t, phone.ID) {
			t.Fatalf("at once (confirm %t): %+v", confirm, reply)
		}
	}
	f.s.reviewPairings()
	f.now = gone.Add(stepUpCoolOff - time.Second)
	if reply := f.s.stepup.trust(phone.ID, true); reply.Status != "blocked" || !strings.Contains(reply.Note, until) || f.chat(t, phone.ID) {
		t.Fatalf("a second short of the hour: %+v", reply)
	}
	// The service restarted: the hour is the file's, not the process's.
	again := &Server{registry: f.s.registry, sessions: map[string]*session{}}
	again.config.StepUpDevices = f.s.config.StepUpDevices
	if err := again.openStepUp(f.s.registry.Root); err != nil {
		t.Fatal(err)
	}
	again.stepup.now = func() time.Time { return f.now }
	if reply := again.stepup.trust(phone.ID, true); reply.Status != "blocked" || !strings.Contains(reply.Note, until) {
		t.Fatalf("after a restart: %+v", reply)
	}
	f.now = gone.Add(stepUpCoolOff)
	if reply := again.stepup.trust(phone.ID, false); reply.Status != "bootstrap" {
		t.Fatalf("after the hour, unconfirmed: %+v", reply)
	}
	if reply := again.stepup.trust(phone.ID, true); reply.Status != "trusted" {
		t.Fatalf("after the hour, confirmed: %+v", reply)
	}

	// A first setup: a device is named that is not paired, and never was.
	root := privateTestRoot(t)
	s := &Server{registry: Registry{Root: root}, sessions: map[string]*session{}}
	s.config.StepUpDevices = []string{"notpairedyet"}
	if err := s.openStepUp(root); err != nil {
		t.Fatal(err)
	}
	first, _ := pairForRevoke(t, s.registry, "First")
	s.reviewPairings()
	if reply := s.stepup.trust(first.ID, false); reply.Status != "bootstrap" {
		t.Fatalf("a first setup waits: %+v", reply)
	}
	if reply := s.stepup.trust(first.ID, true); reply.Status != "trusted" {
		t.Fatalf("a first setup waits: %+v", reply)
	}
}

// dismissWarning is the owner's Dismiss of a warning on a device, with its
// finger: the pad's own challenge for it, signed.
func (f *pairingFixture) dismissWarning(device string, w stepUpWarning) string {
	text := StepUpChallenge{Action: stepUpDismiss, Subject: w.subject(), Summary: w.prompt(), Detail: stepUpDetailDigest(nil), Nonce: "w" + w.ID,
		Expires: f.now.Add(90 * time.Second).UnixMilli()}.Text()
	return f.s.stepup.answer(device, "key-"+w.ID, "seen", text, f.hand.sign(text))
}

func warningsOf(b *stepUpBook, kind string) []stepUpWarning {
	var out []stepUpWarning
	for _, w := range b.view("").warnings {
		if w.Kind == kind && w.Seen == 0 {
			out = append(out, w)
		}
	}
	return out
}

// Taking stock is not silent. Each pairing that keeps its chat with no
// fingerprint, and is not a device named to approve, is a warning on every
// pad that only a fingerprint dismisses. So the book taken away
// (step-up.json deleted, and the service started again), which makes a
// pairing that was still waiting one that "had chat before", is seen.
func TestKeepingChatWithNoFingerprintIsWarnedOfAndSoIsTheBookTakenAway(t *testing.T) {
	root := privateTestRoot(t)
	f := &pairingFixture{now: time.UnixMilli(1_800_000_000_000), token: map[string]string{}, hand: newStepUpFinger(t)}
	open := func() {
		f.s = &Server{registry: Registry{Root: root}, sessions: map[string]*session{}}
		f.s.config.StepUpDevices = []string{f.fold.ID}
		if err := f.s.openStepUp(root); err != nil {
			t.Fatal(err)
		}
		f.s.stepup.now = func() time.Time { return f.now }
		f.s.stepup.policy = testAttestPolicy()
	}
	f.s = &Server{registry: Registry{Root: root}}
	f.fold = f.pair(t, "Fold")
	pippa := f.pair(t, "Pippa")
	open()
	// The real first time: Pippa is warned of, once. The fold is the device
	// the owner named; its key is warned of when it enrols.
	kept := warningsOf(f.s.stepup, stepUpWarnKept)
	if len(kept) != 1 || kept[0].Device != pippa.ID || kept[0].Key != "" || kept[0].Pairing == "" {
		t.Fatalf("%+v", kept)
	}
	w := kept[0]
	for _, want := range []string{"Pippa (pairing " + pippa.ID + ") kept the chat it had", "No fingerprint approved it", "jevons revoke " + pippa.ID, "trust.db"} {
		if !strings.Contains(w.words(), want) {
			t.Fatalf("%q is not said: %s", want, w.words())
		}
	}
	if !stepUpValue(w.prompt(), 200) || !strings.Contains(w.prompt(), "(pairing "+pippa.ID+")") || !stepUpValue(w.subject(), 512) {
		t.Fatalf("%q / %q", w.prompt(), w.subject())
	}
	if _, ok := stepUpTopics(nil, f.s.stepup.view("").warnings)[stepUpTopicPrefix+"key-"+w.ID]; !ok {
		t.Fatal("the warning is not a topic on the pads")
	}
	f.s.reviewPairings()
	if n := len(warningsOf(f.s.stepup, stepUpWarnKept)); n != 1 {
		t.Fatalf("a second look warned again: %d", n)
	}
	// Nobody is enrolled yet: no pad has a Dismiss, and each says why.
	for _, d := range f.s.stepup.view(pippa.ID).dismissals {
		if !strings.HasPrefix(d.Cannot, "This cannot be dismissed yet.") {
			t.Fatalf("%+v", d)
		}
	}
	f.s.stepup.offer(f.fold.ID, f.hand.offer(attestKey{challenge: f.s.stepup.view(f.fold.ID).ask}))
	// Pippa has no key: its card names the device to go to, and nothing it
	// sends dismisses the warning.
	for _, d := range f.s.stepup.view(pippa.ID).dismissals {
		if !strings.HasPrefix(d.Cannot, "Dismiss this on Fold. ") {
			t.Fatalf("pippa is told %+v", d)
		}
	}
	if why := f.s.stepup.answer(pippa.ID, "key-"+w.ID, "seen", "", ""); !strings.HasPrefix(why, "Dismiss this on Fold. ") || len(warningsOf(f.s.stepup, stepUpWarnKept)) != 1 {
		t.Fatalf("pippa dismissed it: %q", why)
	}
	if why := f.dismissWarning(f.fold.ID, w); why != "" || len(warningsOf(f.s.stepup, stepUpWarnKept)) != 0 {
		t.Fatalf("the fold's fingerprint did not dismiss it: %q", why)
	}

	// Later a device is paired, and waits for a fingerprint it does not get.
	rogue := f.pair(t, "Rogue")
	f.s.reviewPairings()
	if f.chat(t, rogue.ID) || f.card(rogue.ID) == nil {
		t.Fatal("the new pairing has chat, or no card")
	}
	// The book is taken away and the service started again.
	_ = f.s.trust.close()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(filepath.Join(root, "trust.db"+suffix))
	}
	if _, err := os.Stat(filepath.Join(root, "trust.db")); !os.IsNotExist(err) {
		t.Fatalf("trust.db still exists: %v", err)
	}
	open()
	again := warningsOf(f.s.stepup, stepUpWarnKept)
	if len(again) != 2 {
		t.Fatalf("the replay is warned of as %+v", again)
	}
	devices := map[string]bool{}
	for _, w := range again {
		devices[w.Device] = true
	}
	if !devices[rogue.ID] || !devices[pippa.ID] || devices[f.fold.ID] {
		t.Fatalf("%+v", again)
	}
	// And it stays until the fold, enrolled again, dismisses it by fingerprint.
	if why := f.s.stepup.answer(rogue.ID, "key-"+again[0].ID, "seen", "", ""); why == "" {
		t.Fatal("a warning was dismissed with no fingerprint")
	}
}

// step_up_devices emptied turns every fingerprint off. That is said on
// every pad, once, and stock is taken afresh (with its warnings) when a
// device is named again.
func TestEmptyingTheListOfApproversIsWarnedOf(t *testing.T) {
	f := newPairingFixture(t)
	phone := f.pair(t, "Phone")
	f.s.reviewPairings()
	if f.chat(t, phone.ID) || f.card(phone.ID) == nil {
		t.Fatal("the new pairing has chat, or no card")
	}
	f.s.setStepUpDevices(nil)
	for range 3 {
		f.s.reviewPairings()
	}
	open := warningsOf(f.s.stepup, stepUpWarnOpen)
	if len(open) != 1 {
		t.Fatalf("%+v", f.s.stepup.view("").warnings)
	}
	w := open[0]
	if !strings.Contains(w.words(), "Fingerprint approval was turned off on the Mac") || !strings.Contains(w.words(), "step_up_devices") ||
		w.prompt() != "Dismiss the warning that fingerprint approval was turned off on the Mac" || !stepUpValue(w.subject(), 512) {
		t.Fatalf("%q / %q / %q", w.words(), w.prompt(), w.subject())
	}
	if _, ok := stepUpTopics(nil, f.s.stepup.view(phone.ID).warnings)[stepUpTopicPrefix+"key-"+w.ID]; !ok {
		t.Fatal("the warning is not a topic on the pads")
	}
	// As the rule has always been with nobody named: chat needs no approval,
	// and the card that waited is withdrawn.
	if !f.chat(t, phone.ID) || f.card(phone.ID) != nil {
		t.Fatal("with nobody named, the pairing waits for a fingerprint nobody can give")
	}
	// Nothing on the Mac, and no pad without a fingerprint, takes it down.
	if why := f.s.stepup.answer(phone.ID, "key-"+w.ID, "seen", "", ""); why == "" || len(warningsOf(f.s.stepup, stepUpWarnOpen)) != 1 {
		t.Fatal("the warning was dismissed with no fingerprint")
	}
	// Named again: what has chat now keeps it, and is warned of.
	f.s.setStepUpDevices([]string{f.fold.ID})
	f.s.reviewPairings()
	kept := warningsOf(f.s.stepup, stepUpWarnKept)
	if len(kept) != 1 || kept[0].Device != phone.ID || !f.chat(t, phone.ID) {
		t.Fatalf("%+v", kept)
	}
	if why := f.dismissWarning(f.fold.ID, w); why != "" || len(warningsOf(f.s.stepup, stepUpWarnOpen)) != 0 {
		t.Fatalf("the fold's fingerprint did not dismiss it: %q", why)
	}
}

// The line a fingerprint prompt shows names the pairing by the id the Mac
// gave it, not only by the name the device chose: two devices that call
// themselves the same differ there. So does a key's enrolment and a forget.
func TestTheLineAtThePromptNamesThePairingById(t *testing.T) {
	f := newPairingFixture(t)
	one, two := f.pair(t, "Pippa"), f.pair(t, "Pippa")
	f.s.reviewPairings()
	a, b := f.card(one.ID), f.card(two.ID)
	if a == nil || b == nil || a.Summary == b.Summary || a.Summary != "Give Pippa (pairing "+one.ID+") chat with your agents" || b.Summary != "Give Pippa (pairing "+two.ID+") chat with your agents" {
		t.Fatalf("%+v %+v", a, b)
	}
	for _, c := range []*stepUpRecord{a, b} {
		if parsed, err := ParseStepUp(c.Text); err != nil || parsed.Summary != c.Summary {
			t.Fatalf("the signed text does not hold the line shown: %v", err)
		}
		if problem := f.approve(c); problem != "" {
			t.Fatal(problem)
		}
	}
	// Each offers a key with no proof (as an iPad's): a card on the fold.
	f.s.setStepUpDevices([]string{f.fold.ID, one.ID, two.ID})
	var lines []string
	for _, d := range []Device{one, two} {
		f.s.stepup.offer(d.ID, newStepUpFinger(t).bare())
		for _, c := range f.s.stepup.view("").records {
			if c.Status == "pending" && c.Enrols == d.ID {
				lines = append(lines, c.Summary)
			}
		}
	}
	if len(lines) != 2 || lines[0] != "Trust a new fingerprint key for Pippa (pairing "+one.ID+")" || lines[1] != "Trust a new fingerprint key for Pippa (pairing "+two.ID+")" {
		t.Fatalf("%q", lines)
	}
	// A forget, while another device approves.
	second := newStepUpFinger(t)
	f.s.stepup.putKey(one.ID, stepUpKey{PublicKey: second.public, EnrolledAt: f.now.UnixMilli(), Proof: "approved"})
	reply := f.s.stepup.askForget(one.ID)
	c, ok, _ := f.s.stepup.status(reply.ID)
	if reply.Status != "pending" || !ok || !strings.HasPrefix(c.Summary, "Forget Pippa's fingerprint key ") || !strings.HasSuffix(c.Summary, " (pairing "+one.ID+")") {
		t.Fatalf("%+v %+v", reply, c)
	}
}

// The registry's longest name, with the pairing's id beside it, is still a
// line the hosts show (200 bytes): for a pairing's card, and for each
// warning's dismissal.
func TestTheLongestNameWithItsPairingIdStillFitsThePrompt(t *testing.T) {
	f := newPairingFixture(t)
	long := f.pair(t, strings.Repeat("n", stepUpNameBytes))
	f.s.reviewPairings()
	c := f.card(long.ID)
	if c == nil || !stepUpValue(c.Summary, 200) || !strings.Contains(c.Summary, "(pairing "+long.ID+")") {
		t.Fatalf("%+v: %+v", c, fmt.Sprint(f.s.stepup.heldPairing(long.ID)))
	}
	if _, err := ParseStepUp(c.Text); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{stepUpWarnPaired, stepUpWarnKept, stepUpWarnOpen, "enrolled", "forgotten", "revoked"} {
		w := stepUpWarning{ID: "MT3BZXFXD3N455DI4XLEHFXPOI", Device: long.ID, Name: long.Name, Kind: kind, Key: strings.Repeat("0f", 32)}
		if kind == stepUpWarnPaired || kind == stepUpWarnKept {
			w.Key, w.Pairing = "", strings.Repeat("0f", 32)
		}
		if !stepUpValue(w.prompt(), 200) || !stepUpValue(w.subject(), 512) {
			t.Fatalf("%s: %q (%d bytes) / %q", kind, w.prompt(), len(w.prompt()), w.subject())
		}
	}
}

// The name on a card is the registry's as it is when the card is put up,
// not as it was when the pairing was first seen.
func TestACardPutUpAgainHasTheNameTheRegistryHasNow(t *testing.T) {
	f := newPairingFixture(t)
	phone := f.pair(t, "Phone")
	f.s.reviewPairings()
	asked := f.now
	f.now = f.now.Add(stepUpMaxTTL + time.Second)
	f.s.stepup.sweep()
	if err := f.s.registry.access(true, func(d *devices) error {
		for hash, dev := range d.Paired {
			if dev.ID == phone.ID {
				dev.Name = "Marcelo's phone"
				d.Paired[hash] = dev
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.s.reviewPairings()
	if list, _, _ := f.s.stepup.pairings(); list[0].Name != "Marcelo's phone" && list[1].Name != "Marcelo's phone" {
		t.Fatalf("the Mac's list still says %+v", list)
	}
	f.now = asked.Add(stepUpPairAgain)
	f.asks(t, phone.ID)
	f.s.reviewPairings()
	c := f.card(phone.ID)
	if c == nil || c.Summary != "Give Marcelo's phone (pairing "+phone.ID+") chat with your agents" || c.Detail[0].Text != "Marcelo's phone" {
		t.Fatalf("%+v", c)
	}
}

// Two devices named to approve that have both lost the approval of their
// chat do not wait on each other for ever: each is the owner's own choice,
// and the Mac's word (after the hour) is taken for either.
func TestTwoNamedDevicesThatLostTheirApprovalDoNotWaitOnEachOther(t *testing.T) {
	f := newPairingFixture(t)
	tab := f.pair(t, "Tab")
	f.s.reviewPairings()
	if problem := f.approve(f.card(tab.ID)); problem != "" {
		t.Fatal(problem)
	}
	f.s.setStepUpDevices([]string{f.fold.ID, tab.ID})
	for _, id := range []string{f.fold.ID, tab.ID} {
		for _, to := range []string{"off", "on"} {
			if err := f.s.registry.Set(id, to); err != nil {
				t.Fatal(err)
			}
			f.s.reviewPairings()
		}
	}
	other := f.pair(t, "Other")
	f.s.reviewPairings()
	f.now = f.now.Add(stepUpCoolOff)
	if reply := f.s.stepup.trust(other.ID, true); reply.Status != "blocked" || f.chat(t, other.ID) {
		t.Fatalf("a device that is not named: %+v", reply)
	}
	if reply := f.s.stepup.trust(f.fold.ID, true); reply.Status != "trusted" || !f.chat(t, f.fold.ID) {
		t.Fatalf("the fold: %+v", reply)
	}
	// The fold approves again, so the tablet now waits for its fingerprint.
	if reply := f.s.stepup.trust(tab.ID, true); reply.Status != "pending" || f.chat(t, tab.ID) {
		t.Fatalf("the tablet: %+v", reply)
	}
}
