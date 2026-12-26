// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// eachRead runs op again and again, with its first read of the store failing,
// then only its second, and so on until op makes no read that fails. A disk
// that fails once and then answers is the one that has a fact missing from a
// decision nobody sees was made without it.
func eachRead(t *testing.T, store *trustStore, op func(failed func() bool)) {
	t.Helper()
	defer func() { store.blind = nil }()
	for fail := 1; ; fail++ {
		reads, hit := 0, false
		store.blind = func() error {
			reads++
			if reads == fail {
				hit = true
				return errTestDisk
			}
			return nil
		}
		op(func() bool { return hit })
		store.blind = nil
		if !hit {
			if fail == 1 {
				t.Fatal("the operation reads nothing: this tests nothing")
			}
			return
		}
	}
}

// Whatever read fails, a key goes only by a fingerprint while another device
// approves (Mythos, finding 2), and the Mac is told it could not be read.
func TestAForgetThatCannotReadTheApproversDropsNothing(t *testing.T) {
	f := newStepUpFixture(t)
	f.enrolApproved(t, "pippa", newStepUpFinger(t))
	eachRead(t, f.book.store, func(failed func() bool) {
		reply := f.book.command(StepUpCommand{Op: "forget", Device: "pippa"})
		if failed() && (reply.Status != "" || !strings.Contains(reply.Problem, "nothing was dropped")) || !failed() && reply.Status != "pending" {
			t.Fatalf("%+v", reply)
		}
		f.book.store.blind = nil
		if n := len(f.book.heldKeys()); n != 2 {
			t.Fatalf("a key was dropped with no fingerprint: %d are left", n)
		}
	})
}

// A look at who may approve that could not be read is made again.
func TestARecheckThatCannotReadIsMadeAgain(t *testing.T) {
	f := newStepUpFixture(t)
	listed := true
	f.book.listed = func(string) bool { return listed }
	unreadable := errTestDisk
	f.book.registered = func() error { return unreadable }
	listed = false // as when the registry cannot be read
	f.book.prune()
	if len(f.book.heldKeys()) != 1 {
		t.Fatal("a registry that cannot be read dropped a key")
	}
	unreadable = nil
	f.book.store.blind = func() error { return errTestDisk }
	f.book.prune()
	f.book.recheck()
	f.book.store.blind = nil
	if len(f.book.heldKeys()) != 1 || !f.book.again.prune || !f.book.again.recheck {
		t.Fatalf("not noted to be done again: %+v", f.book.again)
	}
	f.book.sweep()
	if len(f.book.heldKeys()) != 0 {
		t.Fatal("the key of a device that may not approve stays")
	}
}

// No read that fails is told to the Mac as there being nothing.
func TestTheMacIsToldWhatCannotBeRead(t *testing.T) {
	f := newTrustRestartFixture(t)
	id := f.propose(OutboundCommand{Body: "Hello."})
	asked := f.s.stepup.command(StepUpCommand{Op: "request", Action: "publish", Subject: "repo=app", Summary: "Publish app"})
	if asked.Problem != "" {
		t.Fatal(asked.Problem)
	}
	for _, c := range []StepUpCommand{{Op: "keys"}, {Op: "pairings"}, {Op: "status", ID: asked.ID, Secret: asked.Secret},
		{Op: "redeem", ID: asked.ID, Secret: asked.Secret}, {Op: "trust", Device: f.fold.ID}, {Op: "cancel", ID: asked.ID, Secret: asked.Secret}} {
		eachRead(t, f.s.trust, func(failed func() bool) {
			reply := f.s.stepup.command(c)
			// A read may fail that the answer does not rest on.
			if failed() && reply.Problem == "" && (reply.Status == "unknown" || c.Op == "keys" && len(reply.Keys) != 1 || c.Op == "cancel" && reply.Status != "cancelled") {
				t.Fatalf("%s: %+v", c.Op, reply)
			}
		})
	}
	for _, c := range []OutboundCommand{{Op: "list"}, {Op: "status", ID: id}, {Op: "approvers"}, {Op: "approvers-signed"},
		{Op: "revise", ID: id, Body: "Other."}, {Op: "withdraw", ID: id}} {
		eachRead(t, f.s.trust, func(failed func() bool) {
			reply := f.s.outbound.command(c)
			if failed() && (reply.Problem == "" || strings.Contains(reply.Problem, "no such draft") || strings.Contains(reply.Problem, "no draft of that id")) {
				t.Fatalf("%s: %+v", c.Op, reply)
			}
			if failed() && c.Op == "withdraw" {
				f.s.trust.blind = nil
				if got := f.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft; got.Status != "draft" {
					t.Fatalf("%q, and it is %s", reply.Problem, got.Status)
				}
			}
		})
	}
	f.s.outbound.work.Wait()
}

// A pad keeps its cards while trust.db cannot be read, the owner is told, and
// both are put right once it can.
func TestAPadKeepsItsCardsWhileTheStoreCannotBeRead(t *testing.T) {
	f := newTrustRestartFixture(t)
	id := f.propose(OutboundCommand{Body: "Hello."})
	asked := f.s.stepup.command(StepUpCommand{Op: "request", Action: "publish", Subject: "repo=app", Summary: "Publish app"})
	write := func() {
		t.Helper()
		f.l.mu.Lock()
		defer f.l.mu.Unlock()
		if err := f.l.writeStepUps(); err != nil {
			t.Fatal(err)
		}
		if err := f.l.writeOutbound(); err != nil {
			t.Fatal(err)
		}
	}
	shown := func() string {
		return f.row("SELECT id FROM step_up") + ";" + f.row("SELECT state FROM step_up_device") + ";" + f.row("SELECT id FROM outbound_message") + ";" +
			f.row("SELECT id FROM topic WHERE id LIKE 'context:stepup/%' OR id LIKE 'context:outbound/%' ORDER BY id")
	}
	// The card itself and its topic.
	both := func() bool { return strings.Count(shown(), id) == 2 && strings.Contains(shown(), ";enrolled;") }
	const notice = "notice:jevons/trust"
	up := func() bool {
		f.s.topics.mu.Lock()
		defer f.s.topics.mu.Unlock()
		_, up := f.s.topics.state.Context[notice]
		return up
	}
	write()
	was := shown()
	if !strings.HasPrefix(was, asked.ID+";enrolled;"+id+";") || strings.Count(was, "context:") != 3 {
		t.Fatalf("on the pad: %s", was)
	}
	// Something changes, so that the next write is due.
	f.s.stepup.command(StepUpCommand{Op: "cancel", ID: asked.ID, Secret: asked.Secret})
	second := f.propose(OutboundCommand{Body: "Another.", ToName: "Imogen"})
	was = shown()
	f.s.outbound.command(OutboundCommand{Op: "withdraw", ID: second})
	f.s.tendTrust()
	if up() {
		t.Fatal("a store that works has a notice")
	}
	eachRead(t, f.s.trust, func(failed func() bool) {
		f.l.stepUpWritten, f.l.outboundWritten = -1, -1
		write()
		if !both() {
			t.Fatalf("the pad lost what could not be read: %s", shown())
		}
	})
	f.s.trust.blind = func() error { return errTestDisk }
	f.l.stepUpWritten, f.l.outboundWritten = -1, -1
	write()
	f.s.stepup.sweep()
	f.s.tendTrust()
	if !up() || !both() || f.l.outboundWritten != -1 || f.l.stepUpWritten != -1 {
		t.Fatalf("notice up: %v, on the pad: %s", up(), shown())
	}
	f.s.trust.blind = nil
	f.s.tendTrust()
	write()
	if up() || !both() || strings.Contains(shown(), second) {
		t.Fatalf("once it reads, notice up: %v, on the pad: %s", up(), shown())
	}
}

// Nothing that acts on which devices have chat acts while that cannot be read.
func TestChatThatCannotBeReadIsNotChatTakenAway(t *testing.T) {
	f := newPairingFixture(t)
	phone := f.pair(t, "Phone")
	f.s.reviewPairings()
	eachRead(t, f.s.stepup.store, func(failed func() bool) {
		devices, err := f.s.chatDevices()
		if failed() != (err != nil) || err == nil && len(devices) != 2 {
			t.Fatalf("%+v, %v", devices, err)
		}
	})
	eachRead(t, f.s.stepup.store, func(failed func() bool) {
		f.s.reviewPairings()
		f.s.stepup.store.blind = nil
		if !f.chat(t, f.fold.ID) || f.chat(t, phone.ID) || f.card(phone.ID) == nil {
			t.Fatal("a look that could not read changed who has chat")
		}
	})
}

// A drop the disk did not take stays a drop, though the next operation cannot
// read (Mythos, finding 5).
func TestAnUnsavedDropOutlastsAReadThatFails(t *testing.T) {
	f := newStepUpFixture(t)
	f.book.store.refuse = errTestDisk
	if found, err := f.book.forget("fold"); !found || err == nil {
		t.Fatalf("%v, %v", found, err)
	}
	f.book.store.blind = func() error { return errTestDisk }
	f.book.sweep()
	if v := f.book.view("fold"); v.err == nil {
		t.Fatal("the book was read")
	}
	f.book.lock()
	if _, signs := f.book.signerLocked("fold"); signs {
		t.Error("the dropped key approves")
	}
	f.book.unlock()
	f.book.store.blind = nil
	if len(f.book.heldKeys()) != 0 {
		t.Fatal("the dropped key is back")
	}
	f.book.store.refuse = nil
	f.book.sweep()
	f.open(t)
	if len(f.book.heldKeys()) != 0 {
		t.Fatal("the drop was never saved")
	}
}

// An older file that takes the place of a book with something in it is told
// on every pad (Mythos, finding 6). The first move into an empty one is not.
func TestAReplacedBookIsWarnedOf(t *testing.T) {
	f := newStepUpFixture(t)
	old := filepath.Join(t.TempDir(), "step-up.json")
	put := func() {
		t.Helper()
		if err := os.WriteFile(old, []byte(`{"Keys":{"pippa":{"PublicKey":"p","Proof":"tee"}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	empty, err := openTrustStore("")
	if err != nil {
		t.Fatal(err)
	}
	defer empty.close()
	put()
	first, err := openStepUpBookInStore(empty, old, func(string) bool { return true }, func(id string) string { return id })
	if err != nil || len(first.view("").warnings) != 0 || len(first.heldKeys()) != 1 {
		t.Fatalf("%v, %+v", err, first.view("").warnings)
	}
	put()
	f.book.name = func(id string) string { return id }
	if err := f.book.takeLegacyStepUp(old); err != nil {
		t.Fatal(err)
	}
	warned := f.warnings(stepUpWarnReplaced)
	if len(warned) != 1 || !strings.Contains(warned[0].words(), "was replaced") || !strings.Contains(warned[0].prompt(), "was replaced") {
		t.Fatalf("%+v", f.book.view("").warnings)
	}
	if keys := f.book.heldKeys(); len(keys) != 1 || keys[0].Device != "pippa" {
		t.Fatalf("%+v", keys)
	}
}

// A committed row is on the disk itself, not in its cache (Mythos, finding 7).
func TestTheTrustStoreOutlastsAPowerCut(t *testing.T) {
	store, err := openTrustStore(filepath.Join(t.TempDir(), "trust.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	for pragma, want := range map[string]string{"fullfsync": "1", "journal_mode": "truncate", "synchronous": "2"} {
		if err := store.read(func(db *sqlpipe.Database) error {
			for r := range db.Rows("PRAGMA " + pragma) {
				if r.Err() != nil || r.Text(0) != want {
					t.Errorf("%s is %q (%v), not %s", pragma, r.Text(0), r.Err(), want)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// Every transaction of the service's is inTx, which leaves none open when its
// commit fails (Mythos, finding 1).
func TestEveryTransactionIsRolledBackWhenItsCommitFails(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	raw := regexp.MustCompile(`\.(Tx|Begin)\(`)
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(src), "\n") {
			if raw.MatchString(line) && !(file == "sync.go" && strings.Contains(line, "err := db.Tx(")) {
				t.Errorf("%s:%d: use inTx: %s", file, i+1, strings.TrimSpace(line))
			}
		}
	}
}

// The owner's words are the same class in another store: one not kept is not
// there, and does not keep the next from being.
func TestAnOwnerWriteWhoseCommitFailsIsNotReadBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "presence.db")
	store, err := openPresence(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	write := func(name string) error {
		return inTx(store.db, func(tx *sqlpipe.Tx) error {
			return tx.Exec("INSERT INTO card (id, name, resolved, open, acted) VALUES (?, ?, 0, 1, 0)", name, name)
		})
	}
	release := holdOffDB(t, store.db, path)
	if write("lost") == nil {
		t.Fatal("a commit beside a reader succeeded: this tests nothing")
	}
	release()
	if err := write("kept"); err != nil {
		t.Fatal(err)
	}
	if rows, err := query(store.db, "SELECT id FROM card"); err != nil || len(rows) != 1 || rowText(rows[0], "id") != "kept" {
		t.Fatalf("%v, %v", rows, err)
	}
}

// editedUnsure is a message whose send nobody has said the end of, edited since.
func editedUnsure(t *testing.T, f *trustRestartFixture) string {
	t.Helper()
	id := f.propose(OutboundCommand{Body: "First words."})
	f.signal.answer = map[string]string{"message": "garbage", "outcome": "garbage"}
	ch := f.challenge(stepUpSendMessage, "outbound_message", "id = '"+id+"'")
	f.answer(id, 1, "send", "", ch, f.finger.sign(ch))
	f.answer(id, 1, "edit", "Other words.", "", "")
	return id
}

// An edited message says that the words before it may have gone for as long as
// that is so, and is not sent while the sender may yet say (Mythos, finding 3).
func TestAnEditedMessageSaysTheOneBeforeItMayHaveGone(t *testing.T) {
	f := newTrustRestartFixture(t)
	id := editedUnsure(t, f)
	said := func() string {
		t.Helper()
		f.settle()
		return f.row("SELECT status || ':' || problem FROM outbound_message WHERE id = '" + id + "'")
	}
	send := func() {
		t.Helper()
		ch := f.challenge(stepUpSendMessage, "outbound_message", "id = '"+id+"'")
		f.answer(id, 2, "send", "", ch, f.finger.sign(ch))
	}
	const may = "draft:The words before this change may or may not have gone."
	if got := said(); !strings.HasPrefix(got, may) || !strings.Contains(got, "could not be asked") {
		t.Fatalf("%q", got)
	}
	if got := f.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft; !strings.Contains(got.Problem, "may or may not have gone") {
		t.Fatalf("its proposer is told %+v", got)
	}
	send()
	if f.signal.count("message") != 1 || !strings.HasPrefix(said(), may) {
		t.Fatalf("%d sends; %q", f.signal.count("message"), said())
	}
	// Through a restart, with the sender still not answering.
	f.start(false)
	f.s.outbound.resume()
	if got := said(); !strings.HasPrefix(got, may) {
		t.Fatalf("after a restart: %q", got)
	}
	// With no sender at all it says that, and does not seem to be asking.
	run := f.s.outbound.send
	f.s.outbound.send = nil
	if got := f.s.outbound.view(f.fold.ID).drafts[0].Problem; !strings.HasPrefix(got, may[6:]) || !strings.Contains(got, "not set up") {
		t.Fatalf("with no sender: %q", got)
	}
	f.s.outbound.send = run
	// The sweep asks again by itself, not every second.
	asked := f.signal.count("outcome")
	f.s.outbound.sweep()
	f.settle()
	if f.signal.count("outcome") != asked {
		t.Fatal("it is asked again at once")
	}
	f.signal.answer, f.signal.outcome = map[string]string{"message": `{"refused":"unavailable"}`}, "unknown"
	f.now = f.now.Add(outboundSettleEvery)
	f.s.outbound.sweep()
	if got := said(); f.signal.count("outcome") != asked+1 || !strings.HasPrefix(got, "draft:An earlier send of this may or may not have gone, and the Signal sender cannot say.") {
		t.Fatalf("%d questions; %q", f.signal.count("outcome")-asked, got)
	}
	// The owner may send it now, and what they were told stands beside why it
	// failed, until one goes.
	send()
	if got := said(); f.signal.count("message") != 2 || !strings.HasPrefix(got, "failed:Nothing was sent.") || !strings.Contains(got, "An earlier send of this may or may not have gone") {
		t.Fatalf("%d sends; %q", f.signal.count("message"), got)
	}
	f.signal.answer = nil
	send()
	if got := f.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft; got.Status != "sent" || got.Problem != "" {
		t.Fatalf("%+v", got)
	}
}

// The sender's answer to a send is given once. When it cannot be taken in, the
// sender is asked how the send ended, and it is not made again.
func TestAnAnswerThatCouldNotBeTakenInIsAskedForAgain(t *testing.T) {
	f := newTrustRestartFixture(t)
	id := f.propose(OutboundCommand{Body: "Hello."})
	run := f.s.outbound.send
	f.signal.outcome = "sent"
	f.s.outbound.send = func(ctx context.Context, verb string, request []byte) ([]byte, error) {
		defer func() {
			f.s.trust.mu.Lock()
			defer f.s.trust.mu.Unlock()
			f.s.trust.blind = func() error { return errTestDisk }
		}()
		return run(ctx, verb, request)
	}
	f.at++
	ch := f.challenge(stepUpSendMessage, "outbound_message", "id = '"+id+"'")
	f.s.outbound.answer(f.fold.ID, outboundAnswer{ID: id, Rev: 1, Decision: "send", Challenge: ch, Signature: f.finger.sign(ch), At: f.at})
	f.s.outbound.work.Wait()
	f.s.trust.blind = nil
	f.s.outbound.send = run
	if got := f.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft; got.Status != "sending" {
		t.Fatalf("%+v", got)
	}
	f.now = f.now.Add(2 * time.Minute)
	f.s.outbound.sweep()
	f.settle()
	if got := f.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft; got.Status != "sent" || f.signal.count("message") != 1 {
		t.Fatalf("%+v after %d sends", got, f.signal.count("message"))
	}
}

// What a restart left uncertain is asked about though the store could not be
// read just then.
func TestAStartThatCannotReadAsksLater(t *testing.T) {
	f := newTrustRestartFixture(t)
	id := editedUnsure(t, f)
	f.start(false)
	f.signal.answer, f.signal.outcome = nil, "sent"
	f.s.trust.blind = func() error { return errTestDisk }
	f.s.outbound.resume()
	f.s.trust.blind = nil
	f.s.outbound.sweep()
	f.settle()
	if got := f.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft; !strings.HasPrefix(got.Problem, "The words before this change were sent after all.") {
		t.Fatalf("%+v", got)
	}
}

// A check that failed is said to have, though the row could not be written the
// first time it did.
func TestAFailedCheckIsWrittenOnceItCanBe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "presence.db")
	store, err := openPresence(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	if err := store.register([]wakeKind{{Name: "test_kind", Owner: "test", Question: "SELECT topic, '' AS reason FROM wake_when WHERE kind = 'test_kind'"}}); err != nil {
		t.Fatal(err)
	}
	fail := func() string {
		store.mu.Lock()
		defer store.mu.Unlock()
		store.failKind(store.kinds[0], "no such table")
		rows, err := query(store.db, "SELECT problem FROM wake_kind WHERE kind = 'test_kind'")
		if err != nil || len(rows) != 1 {
			t.Fatalf("%v, %v", rows, err)
		}
		return rowText(rows[0], "problem")
	}
	release := holdOffDB(t, store.db, path)
	if got := fail(); got != "" {
		t.Fatalf("written beside a reader: %q", got)
	}
	release()
	if got := fail(); got != "no such table" {
		t.Fatalf("%q", got)
	}
}

// Words the Mac says it changed or withdrew are changed or withdrawn.
func TestARevisionThatCannotBeKeptIsNotClaimed(t *testing.T) {
	f := newTrustRestartFixture(t)
	id := f.propose(OutboundCommand{Body: "Hello."})
	f.s.trust.refuse = errTestDisk
	for _, c := range []OutboundCommand{{Op: "revise", ID: id, Body: "Other."}, {Op: "withdraw", ID: id}} {
		if reply := f.s.outbound.command(c); reply.Problem == "" || reply.Draft != nil {
			t.Fatalf("%s: %+v", c.Op, reply)
		}
	}
	f.s.trust.refuse = nil
	if got := f.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft; got.Status != "draft" || got.Rev != 1 {
		t.Fatalf("%+v", got)
	}
}
