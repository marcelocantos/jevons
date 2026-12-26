// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// openTrustFixture opens a Server with step-up, outbound Signal, owner.db
// (remembered + nicknames), recognition.db and an enrolled Fold session, all
// backed by root. Reopening with openTrustFixture simulates a service restart
// with the same private root and fake Signal sender.
type trustRestartFixture struct {
	t      *testing.T
	root   string
	fold   Device
	finger *stepUpFinger
	signal *outboundSignal
	now    time.Time
	at     int64
	s      *Server
	l      *session
	paused []time.Duration
}

func newTrustRestartFixture(t *testing.T) *trustRestartFixture {
	t.Helper()
	root := privateTestRoot(t)
	reg := Registry{Root: root}
	fold, _ := pairForRevoke(t, reg, "Fold")
	finger := newStepUpFinger(t)
	sig := &outboundSignal{
		identity: "BXlkZW50aXR5",
		known:    "Imogen Example",
		number:   "+61400000002",
		timer:    604800,
		open:     true,
		keys:     []OutboundListed{{Name: "Fold", Key: stepUpKeyName(finger.public)}},
	}
	f := &trustRestartFixture{
		t:      t,
		root:   root,
		fold:   fold,
		finger: finger,
		signal: sig,
		now:    time.UnixMilli(1_800_000_000_000),
	}
	f.start(true)
	return f
}

func (f *trustRestartFixture) start(enrol bool) {
	f.t.Helper()
	if f.s != nil {
		f.stop()
	}
	s := &Server{
		registry: Registry{Root: f.root},
		sessions: map[string]*session{},
		config: Config{
			StepUpDevices: []string{f.fold.ID},
		},
	}
	ownerDB, err := openOwnerDB(filepath.Join(f.root, "owner.db"), nil)
	if err != nil {
		f.t.Fatal(err)
	}
	s.ownerDB = ownerDB
	if s.words, err = openOwnerWords(ownerDB); err != nil {
		f.t.Fatal(err)
	}
	s.remembered = &rememberedFacts{db: ownerDB, mu: &s.words.mu, version: 1}
	s.openNicknames()
	if s.learning, err = openRecognitionLearning(filepath.Join(f.root, "recognition.db")); err != nil {
		f.t.Fatal(err)
	}
	l := outboundSession(f.t, s, f.fold.ID)
	s.topics = l.feed
	if err := s.openStepUp(f.root); err != nil {
		f.t.Fatal(err)
	}
	s.stepup.now = func() time.Time { return f.now }
	s.stepup.policy = testAttestPolicy()
	if enrol {
		s.stepup.offer(f.fold.ID, f.finger.offer(attestKey{challenge: s.stepup.view(f.fold.ID).ask}))
	}
	if err := s.openOutboundOnly(f.root); err != nil {
		f.t.Fatal(err)
	}
	s.outbound.send = f.signal.run
	s.outbound.now = func() time.Time { return f.now }
	s.outbound.pause = func(d time.Duration) {
		f.signal.mu.Lock()
		f.paused = append(f.paused, d)
		f.signal.mu.Unlock()
	}
	s.outbound.lock()
	s.outbound.metaLocked().Approvers.Known = true
	s.outbound.metaLocked().Approvers.Installed = []OutboundListed{{Name: "Fold", Key: stepUpKeyName(f.finger.public)}}
	s.outbound.asked = f.now
	s.outbound.unlock()
	f.s, f.l = s, l
	f.t.Cleanup(f.stop)
}

func (f *trustRestartFixture) stop() {
	if f.s == nil {
		return
	}
	if f.s.outbound != nil {
		f.s.outbound.work.Wait()
	}
	f.s.Close()
	f.s = nil
	f.l = nil
}

func (f *trustRestartFixture) settle() {
	f.t.Helper()
	f.s.outbound.work.Wait()
	for _, l := range f.s.sessions {
		l.mu.Lock()
		err := l.takeOutbound()
		l.mu.Unlock()
		if err != nil {
			f.t.Fatal(err)
		}
	}
	f.s.outbound.work.Wait()
	for _, l := range f.s.sessions {
		l.mu.Lock()
		err := l.writeOutbound()
		l.mu.Unlock()
		if err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *trustRestartFixture) propose(c OutboundCommand) string {
	f.t.Helper()
	c.Op = "propose"
	if c.ToName == "" {
		c.ToName, c.ToAddress = "Imogen", imogenAccount
	}
	reply := f.s.outbound.command(c)
	if reply.Problem != "" || reply.Draft == nil {
		f.t.Fatalf("propose: %+v", reply)
	}
	f.settle()
	return reply.Draft.ID
}

func (f *trustRestartFixture) row(q string) string {
	f.t.Helper()
	return strings.Join(f.l.chat.column(f.t, q), "|")
}

func (f *trustRestartFixture) challenge(action, table, where string) string {
	f.t.Helper()
	got := f.l.chat.column(f.t, "SELECT subject || char(10) || prompt || char(10) || detail_digest FROM "+table+" WHERE "+where)
	if len(got) != 1 {
		f.t.Fatalf("%s %s: %v", table, where, got)
	}
	parts := strings.Split(got[0], "\n")
	f.at++
	return StepUpChallenge{
		Action:  action,
		Subject: parts[0],
		Summary: parts[1],
		Detail:  parts[2],
		Nonce:   "t1598n" + strings.Repeat("0", 6) + time.UnixMilli(f.at).Format("150405.000")[7:],
		Expires: f.now.Add(90 * time.Second).UnixMilli(),
	}.Text()
}

func (f *trustRestartFixture) answer(id string, rev int, decision, text, challenge, signature string) {
	f.t.Helper()
	f.at++
	f.l.device.write(f.t, `INSERT INTO outbound_answer (id, rev, decision, text, challenge, signature, at) VALUES (?, ?, ?, ?, ?, ?, ?)
 ON CONFLICT(id) DO UPDATE SET rev = excluded.rev, decision = excluded.decision, text = excluded.text, challenge = excluded.challenge, signature = excluded.signature, at = excluded.at`,
		id, rev, decision, text, challenge, signature, f.at)
	f.settle()
}

func (f *trustRestartFixture) assertNoSideLedgers() {
	f.t.Helper()
	for _, legacy := range []string{"step-up.json", "step-up-attestation-status.json", "outbound.json"} {
		raw, err := os.ReadFile(filepath.Join(f.root, legacy))
		if errors.Is(err, os.ErrNotExist) || string(raw) == `{"moved_to":"trust.db"}` {
			continue
		}
		f.t.Fatalf("%s holds something (%v); trust.db is the only place", legacy, err)
	}
	if _, err := os.Stat(filepath.Join(f.root, "trust.db")); err != nil {
		f.t.Fatalf("trust.db missing: %v", err)
	}
}

// Restart point 1: restart BEFORE owner approval.
// Proposal, contact revision and immutable attachment survive in trust.db with
// no side ledger, and approving after restart sends exactly once.
func TestT1598RestartBeforeApproval(t *testing.T) {
	f := newTrustRestartFixture(t)
	att := filepath.Join(t.TempDir(), "note.md")
	if err := os.WriteFile(att, []byte("Briefing text.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	id := f.propose(OutboundCommand{Body: "Hello before restart.", File: att, Note: "Check this.", From: "Overseer"})
	// Delete the source file before restart: the immutable attachment must live
	// in trust.db, not depend on the original path.
	if err := os.Remove(att); err != nil {
		t.Fatal(err)
	}
	f.assertNoSideLedgers()

	// Restart before approval.
	f.start(false)
	f.settle()
	f.assertNoSideLedgers()

	if got := f.row("SELECT status || ':' || body || ':' || file_name || ':' || file_text FROM outbound_message WHERE id = '" + id + "'"); got != "draft:Hello before restart.:note.md:Briefing text.\n" {
		t.Fatalf("after restart before approval: %q", got)
	}
	rev := f.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft.Rev
	ch := f.challenge(stepUpSendMessage, "outbound_message", "id = '"+id+"'")
	f.answer(id, rev, "send", "", ch, f.finger.sign(ch))

	if got := f.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft.Status; got != "sent" || f.signal.count("message") != 1 {
		t.Fatalf("after approving post-restart: status=%s sends=%d", got, f.signal.count("message"))
	}
}

// Restart point 2: restart AFTER owner approval is recorded, BEFORE send runs.
// Approval facts (device, time, nonce, message/contact rev) are durable in
// trust.db; on restart before signal-helper runs, nothing is sent twice and
// no side ledger exists.
func TestT1598RestartAfterApprovalBeforeSend(t *testing.T) {
	f := newTrustRestartFixture(t)
	id := f.propose(OutboundCommand{Body: "Hello after approval."})
	f.assertNoSideLedgers()

	// Simulate a crash after the approval was received and before signal-helper
	// executed the send: the fake sender never records a send (outcome is
	// not_found) and returns a cancelled call as if the process died before
	// invoking the helper.
	f.signal.fail = map[string]error{"message": context.Canceled}
	f.signal.outcome = ""
	rev := f.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft.Rev
	ch := f.challenge(stepUpSendMessage, "outbound_message", "id = '"+id+"'")
	f.answer(id, rev, "send", "", ch, f.finger.sign(ch))

	// Restart the service and resume.
	f.signal.fail = nil
	f.start(false)
	f.s.outbound.resume()
	f.settle()
	f.assertNoSideLedgers()

	// Because signal-helper never began the send, reconciliation settles it to
	// failed ("never began it") with zero duplicate sends, and trust.db holds
	// the durable decision and delivery facts keyed by stable message id.
	st := f.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft
	if st == nil || st.Status != "failed" || !strings.Contains(st.Problem, "never began") {
		t.Fatalf("after restart before send began: %+v", st)
	}
	if f.signal.count("message") != 1 {
		t.Fatalf("expected no duplicate external send, got %d message calls", f.signal.count("message"))
	}
}

// Restart point 3: restart AFTER signal-helper sent the message, BEFORE the
// service recorded the "sent" outcome.
// On restart, trust.db sees the in-flight send, reconciles via signal-helper
// outcome, records "sent" durably with zero duplicate sends, and keeps no side
// ledger.
func TestT1598RestartAfterSendBeforeRecord(t *testing.T) {
	f := newTrustRestartFixture(t)
	id := f.propose(OutboundCommand{Body: "Hello after send before record."})
	f.assertNoSideLedgers()

	// Fake sender actually sent the message (so its ledger has outcome="sent"),
	// but the service died before reading/recording the response.
	f.signal.answer = map[string]string{"message": "garbage", "outcome": "garbage"}
	f.signal.outcome = ""
	rev := f.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft.Rev
	ch := f.challenge(stepUpSendMessage, "outbound_message", "id = '"+id+"'")
	f.answer(id, rev, "send", "", ch, f.finger.sign(ch))

	// Force the durable state to "sending" as if the crash happened right after
	// signal-helper sent and before the service wrote any outcome.
	f.s.outbound.lock()
	f.s.outbound.draft(id).Status = "sending"
	_ = f.s.outbound.commitLocked()
	f.s.outbound.unlock()

	sendsBeforeRestart := f.signal.count("message")
	if sendsBeforeRestart != 1 {
		t.Fatalf("expected 1 send before restart, got %d", sendsBeforeRestart)
	}

	// Restart: signal-helper ledger now reports "sent" on outcome.
	f.signal.answer = nil
	f.signal.outcome = "sent"
	f.start(false)
	f.s.outbound.resume()
	f.settle()
	f.assertNoSideLedgers()

	st := f.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft
	if st == nil || st.Status != "sent" {
		t.Fatalf("after restart post-send reconciliation: %+v", st)
	}
	if f.signal.count("message") != sendsBeforeRestart {
		t.Fatalf("duplicate send after restart: before=%d after=%d", sendsBeforeRestart, f.signal.count("message"))
	}
}

// Step-up enrollment, challenge, rejection reason, and redemption survive
// restart in trust.db with no side ledger and no raw redemption secret in DB.
func TestT1598StepUpRestartPreservesEnrolmentChallengeRefusalReasonAndRedemption(t *testing.T) {
	f := newTrustRestartFixture(t)
	f.assertNoSideLedgers()

	asked := f.s.stepup.command(StepUpCommand{
		Op:      "request",
		Action:  "publish",
		Subject: "repo=jevons;head=abc",
		Summary: "Publish jevons",
		Detail:  []StepUpLine{{Label: "Match", Text: "README.md:1"}},
		From:    "Claude in jevons",
	})
	if asked.Problem != "" || asked.Status != "pending" || asked.Secret == "" {
		t.Fatalf("request: %+v", asked)
	}
	// A bad signature records a rejection reason for Fold on this challenge.
	if problem := f.s.stepup.answer(f.fold.ID, asked.ID, "approve", "", "bad-sig"); problem == "" {
		t.Fatal("bad signature was accepted")
	}
	if refusalsOf(f.s.stepup.view(f.fold.ID).refused)[asked.ID] == "" {
		t.Fatal("rejection reason missing before restart")
	}

	// Restart #1: enrolled key, pending challenge AND rejection reason must survive!
	f.start(false)
	f.assertNoSideLedgers()

	v := f.s.stepup.view(f.fold.ID)
	if v.state != "enrolled" {
		t.Fatalf("enrolment lost across restart: %+v", v)
	}
	if refusalsOf(f.s.stepup.view(f.fold.ID).refused)[asked.ID] == "" {
		t.Fatal("step-up rejection reason was lost across restart (f42)")
	}
	// Redemption proof must NOT appear anywhere in trust.db.
	rawDB, err := os.ReadFile(filepath.Join(f.root, "trust.db"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawDB), asked.Secret) {
		t.Fatal("raw redemption secret leaked into trust.db")
	}

	// Approve with valid fingerprint, then restart #2 before redemption.
	rec, ok, _ := f.s.stepup.status(asked.ID)
	if !ok {
		t.Fatal("challenge lost across restart")
	}
	if problem := f.s.stepup.answer(f.fold.ID, asked.ID, "approve", "", f.finger.sign(rec.Text)); problem != "" {
		t.Fatalf("approve: %s", problem)
	}

	f.start(false)
	// Without proof, status and redeem fail closed.
	if r := f.s.stepup.command(StepUpCommand{Op: "redeem", ID: asked.ID}); r.Redeemed || r.Status != "unknown" {
		t.Fatalf("redeemed without proof: %+v", r)
	}
	// With proof, redeem succeeds exactly once.
	if r := f.s.stepup.command(StepUpCommand{Op: "redeem", ID: asked.ID, Secret: asked.Secret}); !r.Redeemed || r.Status != "approved" {
		t.Fatalf("first redeem after restart: %+v", r)
	}
	// Restart #3: already spent cannot be redeemed again.
	f.start(false)
	if r := f.s.stepup.command(StepUpCommand{Op: "redeem", ID: asked.ID, Secret: asked.Secret}); r.Redeemed || r.Status != "spent" {
		t.Fatalf("second redeem after restart: %+v", r)
	}
}

// Finding f45: Nicknames and learned words propagate by sqlpipe subscription,
// so an independent write to remembered or learned_term reaches recognition
// immediately without a manual callback.
func TestT1598IndependentWriteUpdatesRecognitionImmediately(t *testing.T) {
	f := newTrustRestartFixture(t)
	now := f.now.UnixMilli()

	// Independent write directly to owner.db's remembered table (bypassing nicknames.change).
	val, _ := json.Marshal(nickname{
		Alias:  "Zorba",
		At:     now,
		People: []nicknamePerson{{Name: "Zorba Example", Entered: true}},
	})
	if err := f.s.ownerDB.Exec(
		`INSERT INTO remembered (device, source, key, value, at) VALUES ('', ?, 'zorba', ?, ?)
		 ON CONFLICT(device, source, key) DO UPDATE SET value = excluded.value, at = excluded.at`,
		nicknameSource, string(val), now,
	); err != nil {
		t.Fatal(err)
	}

	// Independent write directly to recognition.db's learned_term table (bypassing updateTerms).
	if err := f.s.learning.db.Exec(
		`INSERT INTO learned_term (folded, term, uses, learned_at, last_at) VALUES ('quasar', 'Quasar', 3, ?, ?)`,
		now, now,
	); err != nil {
		t.Fatal(err)
	}

	// Recognition must see both immediately via subscription, with no manual callback.
	brief := f.s.briefFor(f.l)
	if !slices.Contains(brief.LearnedTerms, "Zorba") {
		t.Fatalf("independent nickname write did not reach recognition immediately: %v", brief.LearnedTerms)
	}
	if !slices.Contains(brief.LearnedTerms, "Quasar") {
		t.Fatalf("independent learned_term write did not reach recognition immediately: %v", brief.LearnedTerms)
	}
	// A second pad receives the updated nickname and learned term without manual callbacks.
	second := outboundSession(t, f.s, "second")
	if err := second.writeRemembered(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(second.chat.column(t, "SELECT key FROM remembered WHERE source = 'nickname'"), ","); got != "zorba" {
		t.Fatalf("second pad nicknames: %q", got)
	}
	if err := second.writeLearnedTerms(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(second.chat.column(t, "SELECT term FROM learned_term"), ","); got != "Quasar" {
		t.Fatalf("second pad learned_term: %q", got)
	}
}

// A send is written down, with what was signed, before the sender is asked to
// make it. The store as it stood at that moment is what a crash would leave: a
// service started on it sends nothing more, and says what the sender says.
func TestT1598ACrashAsASendIsHandedOverNeverSendsTwice(t *testing.T) {
	for outcome, want := range map[string]string{"": "failed", "sent": "sent"} {
		f := newTrustRestartFixture(t)
		id := f.propose(OutboundCommand{Body: "Once."})
		crashed := filepath.Join(t.TempDir(), "trust.db")
		run := f.signal.run
		f.s.outbound.send = func(ctx context.Context, verb string, request []byte) ([]byte, error) {
			if verb == "message" {
				if err := f.s.trust.read(func(db *sqlpipe.Database) error { return db.Exec("VACUUM INTO ?", crashed) }); err != nil {
					t.Error(err)
				}
			}
			return run(ctx, verb, request)
		}
		ch := f.challenge(stepUpSendMessage, "outbound_message", "id = '"+id+"'")
		f.answer(id, 1, "send", "", ch, f.finger.sign(ch))
		if f.signal.count("message") != 1 {
			t.Fatalf("%d sends", f.signal.count("message"))
		}
		store, err := openTrustStore(crashed)
		if err != nil {
			t.Fatal(err)
		}
		if n := store.count(t, `SELECT count(*) FROM outbound_decision JOIN outbound_delivery_fact d ON d.nonce = outbound_decision.id
			WHERE message_id = ? AND message_rev = 1 AND contact_rev > 0 AND challenge_text = ? AND signature != ''`, id, ch); n != 1 {
			t.Fatalf("what was signed was not kept before the send: %d", n)
		}
		book, err := openOutboundBookInStore(store, "")
		if err != nil {
			t.Fatal(err)
		}
		f.signal.outcome = outcome
		book.send, book.now, book.pause = run, f.s.outbound.now, func(time.Duration) {}
		f.s.wireOutbound(book)
		if got := book.command(OutboundCommand{Op: "status", ID: id}).Draft; got.Status != "unsure" {
			t.Fatalf("after the crash: %+v", got)
		}
		book.resume()
		book.work.Wait()
		if got := book.command(OutboundCommand{Op: "status", ID: id}).Draft; got.Status != want || f.signal.count("message") != 1 {
			t.Fatalf("outcome %q: %+v after %d sends", outcome, got, f.signal.count("message"))
		}
		if err := store.close(); err != nil {
			t.Fatal(err)
		}
	}
}

// One fingerprint approves one send, whatever became of it.
func TestT1598AnApprovalIsSpentOnce(t *testing.T) {
	f := newTrustRestartFixture(t)
	id := f.propose(OutboundCommand{Body: "Once."})
	f.signal.answer = map[string]string{"message": `{"refused":"unavailable"}`}
	ch := f.challenge(stepUpSendMessage, "outbound_message", "id = '"+id+"'")
	f.answer(id, 1, "send", "", ch, f.finger.sign(ch))
	f.signal.answer = nil
	f.start(false)
	f.settle()
	f.answer(id, 1, "send", "", ch, f.finger.sign(ch))
	if got := f.row("SELECT problem FROM outbound_result WHERE id = '" + id + "'"); f.signal.count("message") != 1 || !strings.Contains(got, "already used") {
		t.Fatalf("%d sends, told %q", f.signal.count("message"), got)
	}
}

// An approval that cannot be written down is not acted on.
func TestT1598ASendThatCannotBeKeptIsNotMade(t *testing.T) {
	f := newTrustRestartFixture(t)
	id := f.propose(OutboundCommand{Body: "Not on a full disk."})
	ch := f.challenge(stepUpSendMessage, "outbound_message", "id = '"+id+"'")
	f.s.trust.refuse = errTestDisk
	f.answer(id, 1, "send", "", ch, f.finger.sign(ch))
	f.s.trust.refuse = nil
	if got := f.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft; got.Status != "failed" || f.signal.count("message") != 0 {
		t.Fatalf("%+v after %d sends", got, f.signal.count("message"))
	}
}

// An edit does not get round an uncertain send: the words before it may be
// with the person already.
func TestT1598AnEditWaitsForTheUncertainSendBeforeIt(t *testing.T) {
	f := newTrustRestartFixture(t)
	id := f.propose(OutboundCommand{Body: "First words."})
	f.s.outbound.lock()
	d := f.s.outbound.draft(id)
	d.Status, d.SentBy, d.Nonce, d.Checking = "unsure", f.fold.ID, "earlier", true
	f.s.outbound.unlock()
	f.answer(id, 1, "edit", "Other words.", "", "")
	ch := f.challenge(stepUpSendMessage, "outbound_message", "id = '"+id+"'")
	f.answer(id, 2, "send", "", ch, f.finger.sign(ch))
	if got := f.row("SELECT problem FROM outbound_result WHERE id = '" + id + "'"); f.signal.count("message") != 0 || !strings.Contains(got, "Still checking") {
		t.Fatalf("%d sends, told %q", f.signal.count("message"), got)
	}
	f.signal.outcome = "sent"
	f.s.outbound.resume()
	f.settle()
	if got := f.row("SELECT status || ':' || problem FROM outbound_message WHERE id = '" + id + "'"); !strings.HasPrefix(got, "draft:The words before this change were sent") {
		t.Fatalf("told %q", got)
	}
	ch = f.challenge(stepUpSendMessage, "outbound_message", "id = '"+id+"'")
	f.answer(id, 2, "send", "", ch, f.finger.sign(ch))
	if f.signal.count("message") != 1 {
		t.Fatalf("once it was known: %d sends", f.signal.count("message"))
	}
}

// owner.db lost is said, not started again as an empty one, by the row in
// trust.db and by the file an earlier build left.
func TestALostOwnerStoreIsNotStartedEmpty(t *testing.T) {
	for _, earlier := range []bool{false, true} {
		dir := t.TempDir()
		path := filepath.Join(dir, "owner.db")
		trust, err := openTrustStore("")
		if err != nil {
			t.Fatal(err)
		}
		db, err := openOwnerDB(path, trust)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		if earlier {
			trust = nil
			if err := os.WriteFile(path+".created", nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if db, err = openOwnerDB(path, trust); err != nil {
			t.Fatal(err)
		}
		_ = db.Close()
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if _, err := openOwnerDB(path, trust); !errors.Is(err, errMissingOwner) {
				t.Fatalf("earlier %v: opened again with %v", earlier, err)
			}
		}
	}
}

// Finding f44: an uncertain delivery from a restart mid-send MUST reconcile
// with signal-helper before another external send is permitted.
func TestT1598UncertainDeliveryReconcilesBeforeAnotherSend(t *testing.T) {
	f := newTrustRestartFixture(t)
	id := f.propose(OutboundCommand{Body: "Uncertain send."})
	f.signal.answer = map[string]string{"message": "garbage", "outcome": "garbage"}
	rev := f.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft.Rev
	ch := f.challenge(stepUpSendMessage, "outbound_message", "id = '"+id+"'")
	f.answer(id, rev, "send", "", ch, f.finger.sign(ch))

	// Put back into sending to simulate crash mid-send.
	f.s.outbound.lock()
	f.s.outbound.draft(id).Status = "sending"
	_ = f.s.outbound.commitLocked()
	f.s.outbound.unlock()

	// Restart WITHOUT running resume() yet: status is unsure with reconciled=false.
	f.signal.answer = nil
	f.signal.outcome = "sent"
	f.start(false)
	f.settle()

	// Trying to approve another send before reconciliation must be refused.
	ch2 := f.challenge(stepUpSendMessage, "outbound_message", "id = '"+id+"'")
	f.answer(id, rev, "send", "", ch2, f.finger.sign(ch2))
	if f.signal.count("message") != 1 {
		t.Fatalf("second external send happened before reconciling uncertain delivery: %d", f.signal.count("message"))
	}
	if got := f.row("SELECT problem FROM outbound_result WHERE id = '" + id + "'"); !strings.Contains(got, "Still checking with Signal") {
		t.Fatalf("expected reconciliation hold message, got %q", got)
	}

	// Reconciling via resume() discovers the first send succeeded and marks sent.
	f.s.outbound.resume()
	f.settle()
	if st := f.s.outbound.command(OutboundCommand{Op: "status", ID: id}).Draft; st == nil || st.Status != "sent" || f.signal.count("message") != 1 {
		t.Fatalf("after reconciliation: %+v sends=%d", st, f.signal.count("message"))
	}
}

// Finding f43: nonsecret claimant identity is bound durably across restart,
// while redemption proof stays out of trust.db and missing proof requires
// explicit reauthorization.
func TestT1598ApprovalClaimantBindingAcrossRestart(t *testing.T) {
	f := newTrustRestartFixture(t)
	asked := f.s.stepup.command(StepUpCommand{
		Op:       "request",
		Action:   "publish",
		Subject:  "repo=jevons;head=def",
		Summary:  "Publish jevons release",
		From:     "Claude in jevons",
		Claimant: "mcp-thread-A",
	})
	if asked.Problem != "" || asked.Status != "pending" || asked.Secret == "" || asked.Claimant != "mcp-thread-A" {
		t.Fatalf("request: %+v", asked)
	}
	rec, _, _ := f.s.stepup.status(asked.ID)
	if problem := f.s.stepup.answer(f.fold.ID, asked.ID, "approve", "", f.finger.sign(rec.Text)); problem != "" {
		t.Fatal(problem)
	}

	f.start(false)
	// Wrong claimant even with right secret fails closed.
	if r := f.s.stepup.command(StepUpCommand{Op: "redeem", ID: asked.ID, Secret: asked.Secret, Claimant: "mcp-thread-B"}); r.Redeemed || r.Status != "unknown" {
		t.Fatalf("another claimant spent it: %+v", r)
	}
	if r := f.s.stepup.command(StepUpCommand{Op: "redeem", ID: asked.ID, Secret: asked.Secret}); r.Redeemed || r.Status != "unknown" {
		t.Fatalf("wrong claimant redeemed: %+v", r)
	}
	// Right claimant with missing proof fails closed (requires explicit reauthorization).
	if r := f.s.stepup.command(StepUpCommand{Op: "redeem", ID: asked.ID, Claimant: "mcp-thread-A"}); r.Redeemed || r.Status != "unknown" {
		t.Fatalf("missing proof redeemed: %+v", r)
	}
	// Right claimant + right proof sees durable nonsecret outcome and redeems once.
	st := f.s.stepup.command(StepUpCommand{Op: "status", ID: asked.ID, Secret: asked.Secret, Claimant: "mcp-thread-A"})
	if st.Status != "approved" || st.Claimant != "mcp-thread-A" || st.DecidedBy != "Fold" || st.DecidedAt == 0 {
		t.Fatalf("status with valid proof+claimant: %+v", st)
	}
	if r := f.s.stepup.command(StepUpCommand{Op: "redeem", ID: asked.ID, Secret: asked.Secret, Claimant: "mcp-thread-A"}); !r.Redeemed || r.Status != "approved" {
		t.Fatalf("valid redeem: %+v", r)
	}
}
