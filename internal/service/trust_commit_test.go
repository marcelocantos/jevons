// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// holdOff has a second connection read trust.db until the function it
// answers is called. A commit then fails where a full disk's would: BEGIN and
// every statement have worked, and COMMIT has not.
func holdOff(t *testing.T, store *trustStore) (release func()) {
	t.Helper()
	return holdOffDB(t, store.db, store.path)
}

func holdOffDB(t *testing.T, db *sqlpipe.Database, path string) (release func()) {
	t.Helper()
	// Straight away, not after the second the service would wait.
	if err := db.Exec("PRAGMA busy_timeout = 0"); err != nil {
		t.Fatal(err)
	}
	other, err := sqlpipe.OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Exec("BEGIN"); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Query("SELECT count(*) FROM sqlite_master"); err != nil {
		t.Fatal(err)
	}
	return func() { _ = other.Close() }
}

// A commit that fails leaves nothing of itself: not to the connection it was
// made on, and not in the way of the next.
func TestAFailedCommitLeavesNoTransactionOpen(t *testing.T) {
	store, err := openTrustStore(filepath.Join(t.TempDir(), "trust.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	write := func(id string) error {
		return store.write(func(tx *sqlpipe.Tx) error {
			return tx.Exec("INSERT INTO service_store (id) VALUES (?)", id)
		})
	}
	release := holdOff(t, store)
	if err := write("lost"); err == nil {
		t.Fatal("a commit beside a reader succeeded: this tests nothing")
	}
	if n := store.count(t, "SELECT count(*) FROM service_store"); n != 0 {
		t.Fatalf("%d rows of a write that failed are read", n)
	}
	release()
	if err := write("kept"); err != nil {
		t.Fatalf("the next write: %v", err)
	}
	if n := store.count(t, "SELECT count(*) FROM service_store WHERE id = 'lost'"); n != 0 {
		t.Fatal("the write that failed was committed with the next")
	}
}

// An enrolment whose commit fails is no enrolment: its key signs nothing,
// then or once the disk is well.
func TestAnEnrolmentWhoseCommitFailsApprovesNothing(t *testing.T) {
	f := newStepUpFixture(t)
	if _, err := f.book.forget("fold"); err != nil {
		t.Fatal(err)
	}
	again := newStepUpFinger(t)
	ask := f.book.view("fold").ask
	release := holdOff(t, f.book.store)
	f.book.offer("fold", again.offer(attestKey{challenge: ask}))
	run := StepUpChallenge{Action: stepUpRunOnMac, Subject: "s", Summary: "Run make", Detail: stepUpDetailDigest(terminalDetail("make", "")), Nonce: "n1",
		Expires: f.now.Add(stepUpRunLife).UnixMilli()}
	try := func() string {
		return f.book.verifyRun("fold", run.Text(), again.sign(run.Text()), "s", "Run make", terminalDetail("make", ""), "n1", f.now, f.now)
	}
	if why := try(); why == "" {
		t.Fatal("a key the device was told was not taken ran a command")
	}
	release()
	if why := try(); why == "" {
		t.Fatal("it runs one once the store can be written")
	}
}

// A pairing whose approval could not be committed has no chat.
func TestAPairingWhoseCommitFailsHasNoChat(t *testing.T) {
	f := newPairingFixture(t)
	phone := f.pair(t, "Phone")
	f.s.reviewPairings()
	card := f.card(phone.ID)
	if card == nil {
		t.Fatal("no card")
	}
	release := holdOff(t, f.s.stepup.store)
	if problem := f.approve(card); problem == "" {
		t.Fatal("it was approved")
	}
	if f.chat(t, phone.ID) {
		t.Fatal("the pad was told it failed, and the pairing has chat")
	}
	release()
	if f.chat(t, phone.ID) {
		t.Fatal("the pairing has chat once the store can be written")
	}
	if problem := f.approve(f.card(phone.ID)); problem != "" || !f.chat(t, phone.ID) {
		t.Fatalf("approved again: %q", problem)
	}
}

// A look at the pairings that cannot be committed changes nothing of them.
func TestAReviewWhoseCommitFailsChangesNothing(t *testing.T) {
	f := newPairingFixture(t)
	phone := f.pair(t, "Phone")
	release := holdOff(t, f.s.stepup.store)
	f.s.reviewPairings()
	if _, have := f.s.stepup.heldPairing(phone.ID); have {
		t.Fatal("a pairing that could not be recorded is in the book")
	}
	release()
	f.s.reviewPairings()
	if f.card(phone.ID) == nil {
		t.Fatal("it is not asked once it can be recorded")
	}
}

// A message whose proposal or send cannot be committed is neither there nor
// sent.
func TestAMessageWhoseCommitFailsIsNeitherKeptNorSent(t *testing.T) {
	f := newTrustRestartFixture(t)
	release := holdOff(t, f.s.trust)
	if r := f.s.outbound.command(OutboundCommand{Op: "propose", ToName: "Imogen Example", Body: "Lost."}); r.Problem == "" {
		t.Fatal("it was proposed")
	}
	if r := f.s.outbound.command(OutboundCommand{Op: "list"}); len(r.Drafts) != 0 {
		t.Fatalf("a proposal that failed is listed: %+v", r.Drafts)
	}
	release()
	id := f.propose(OutboundCommand{Body: "Kept."})
	ch := f.challenge(stepUpSendMessage, "outbound_message", "id = '"+id+"'")
	release = holdOff(t, f.s.trust)
	f.answer(id, 1, "send", "", ch, f.finger.sign(ch))
	if n := f.s.trust.count(t, "SELECT count(*) FROM outbound_decision"); n != 0 || f.signal.count("message") != 0 {
		t.Fatalf("%d approvals kept and %d messages sent", n, f.signal.count("message"))
	}
	release()
	ch = f.challenge(stepUpSendMessage, "outbound_message", "id = '"+id+"'")
	if got := f.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft; got.Status != "failed" || !strings.Contains(got.Problem, "could not record") {
		t.Fatalf("%+v", got)
	}
}
