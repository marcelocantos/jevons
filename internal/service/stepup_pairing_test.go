// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// pairingFixture is a service with a real registry in a home of its own,
// and the fold: paired with chat, named to approve, and enrolled. A test
// moves the clock.
type pairingFixture struct {
	s     *Server
	now   time.Time
	fold  Device
	token map[string]string
	hand  *stepUpFinger
}

func newPairingFixture(t *testing.T) *pairingFixture {
	t.Helper()
	root := privateTestRoot(t)
	f := &pairingFixture{now: time.UnixMilli(1_800_000_000_000), token: map[string]string{}, hand: newStepUpFinger(t)}
	f.s = &Server{registry: Registry{Root: root}, sessions: map[string]*session{}}
	f.fold = f.pair(t, "Fold")
	f.s.config.StepUpDevices = []string{f.fold.ID}
	if err := f.s.openStepUp(root); err != nil {
		t.Fatal(err)
	}
	f.s.stepup.now = func() time.Time { return f.now }
	f.s.stepup.policy = testAttestPolicy()
	f.s.stepup.appleApproves = true // as newStepUpFixture does
	// The fold had chat when fingerprint approval was set up: it keeps it,
	// and its first key is taken on its attestation, there being nobody to ask.
	f.s.stepup.offer(f.fold.ID, f.hand.offer(attestKey{challenge: f.s.stepup.view(f.fold.ID).ask}))
	if v := f.s.stepup.view(f.fold.ID); v.state != "enrolled" {
		t.Fatalf("the fold is not enrolled: %+v", v)
	}
	return f
}

func privateTestRoot(t *testing.T) string {
	t.Helper()
	// Short: the service's socket is made in it, and a long macOS temporary
	// path may not fit sun_path.
	root, err := os.MkdirTemp("", "jp-")
	if err == nil {
		t.Cleanup(func() { os.RemoveAll(root) })
		root, err = filepath.EvalSymlinks(root)
	}
	if err == nil {
		err = os.Chmod(root, 0o700)
	}
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// pair pairs a device by code and turns its chat on, as the Mac does.
func (f *pairingFixture) pair(t *testing.T, name string) Device {
	t.Helper()
	d, token := pairForRevoke(t, f.s.registry, name)
	f.token[d.ID] = token
	return d
}

// asks is a request from the device, as the service reads who it is from.
func (f *pairingFixture) asks(t *testing.T, id string) Device {
	t.Helper()
	r, _ := http.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set(tokenHeader, f.token[id])
	dev, status := f.s.paired(r)
	if status != 0 {
		t.Fatalf("device %s: status %d", id, status)
	}
	return dev
}

// card is the card that waits for the pairing's chat, or nil.
func (f *pairingFixture) card(id string) *stepUpRecord {
	for _, c := range f.s.stepup.view("").records {
		if c.Status == "pending" && c.Action == stepUpPairDevice && c.Pairs == id {
			return &c
		}
	}
	return nil
}

func (f *pairingFixture) approve(c *stepUpRecord) string {
	return f.s.stepup.answer(f.fold.ID, c.ID, "approve", "", f.hand.sign(c.Text))
}

func (f *pairingFixture) chat(t *testing.T, id string) bool {
	t.Helper()
	list, err := f.s.chatDevices()
	if err != nil {
		t.Fatal(err)
	}
	listed := false
	for _, d := range list {
		if d.ID == id {
			listed = d.Chat
		}
	}
	if own := f.asks(t, id).Chat; own != listed {
		t.Fatalf("device %s: its own requests say chat=%t and the service's list says %t", id, own, listed)
	}
	return listed
}

// A pairing has chat only on the fingerprint of a device that approves,
// signed over that pairing: its id, its credential and its node. The Mac
// turning chat on (a delivered code, a tailnet window, `pad chat ID on`)
// only asks.
func TestAPairingHasChatOnlyOnAnEnrolledDevicesFingerprint(t *testing.T) {
	f := newPairingFixture(t)
	if !f.chat(t, f.fold.ID) {
		t.Fatal("the fold lost the chat it had")
	}
	phone := f.pair(t, "Phone")
	// From its very first request, before the service has looked again.
	if f.asks(t, phone.ID).Chat {
		t.Fatal("a new pairing has chat with no fingerprint")
	}
	f.s.reviewPairings()
	c := f.card(phone.ID)
	if c == nil || f.chat(t, phone.ID) {
		t.Fatalf("no card waits for the new pairing, or it has chat: %+v", f.s.stepup.view("").records)
	}
	// What is signed names the device as the Mac holds it, and what the
	// owner reads says what chat is.
	var cred string
	paired, _ := f.s.pairedDevices()
	for _, d := range paired {
		if d.ID == phone.ID {
			cred = d.Cred
		}
	}
	parsed, err := ParseStepUp(c.Text)
	if err != nil || parsed.Subject != "device="+phone.ID+";cred="+cred+";node=none" || parsed.Detail != stepUpDetailDigest(c.Detail) || !stepUpDigest.MatchString(cred) {
		t.Fatalf("%+v %v", parsed, err)
	}
	if strings.Contains(c.Text, f.token[phone.ID]) || strings.Contains(c.Text, digest(f.token[phone.ID])) {
		t.Fatal("the challenge holds the device's token or the registry's digest of it")
	}
	shown := c.Summary + stepUpDetailText(c.Detail)
	for _, want := range []string{"Give Phone (pairing " + phone.ID + ") chat with your agents", "no fingerprint has approved this pairing", "reads every conversation", "full access to the Mac"} {
		if !strings.Contains(shown, want) {
			t.Fatalf("%q is not shown: %s", want, shown)
		}
	}
	if topics := stepUpTopics(f.s.stepup.view("").records, nil); len(topics) != 1 {
		t.Fatalf("the card is not a topic: %+v", topics)
	}
	// Nothing on the Mac approves it: no local request, and asking for
	// trust again only finds the same card.
	for _, action := range []string{stepUpPairDevice, stepUpForgetKey} {
		if _, err := f.s.stepup.request(action, parsed.Subject, c.Summary, c.Detail, 0); err == nil {
			t.Fatalf("a local requester asked for %s", action)
		}
	}
	for _, confirm := range []bool{false, true} {
		if reply := f.s.stepup.trust(phone.ID, confirm); reply.Status != "pending" || reply.ID != c.ID || reply.Approvers != "Fold" {
			t.Fatalf("jevons pad trust (confirm %t) answered %+v", confirm, reply)
		}
	}
	if done, _ := f.s.stepup.cancel(c.ID); done || f.chat(t, phone.ID) {
		t.Fatal("the Mac withdrew a pairing's card, or it has chat")
	}
	// Nor a signature that is not the fold's over exactly this text.
	stranger := newStepUpFinger(t)
	other := strings.Replace(c.Text, "cred="+cred, "cred="+strings.Repeat("0", 64), 1)
	for name, try := range map[string]struct{ device, signature string }{
		"the new device itself":      {phone.ID, stranger.sign(c.Text)},
		"a key that is not enrolled": {f.fold.ID, stranger.sign(c.Text)},
		"another credential":         {f.fold.ID, f.hand.sign(other)},
		"no signature":               {f.fold.ID, ""},
	} {
		if problem := f.s.stepup.answer(try.device, c.ID, "approve", "", try.signature); problem == "" || f.chat(t, phone.ID) {
			t.Fatalf("%s gave the pairing chat (%q)", name, problem)
		}
	}
	if problem := f.approve(c); problem != "" {
		t.Fatal(problem)
	}
	if !f.chat(t, phone.ID) {
		t.Fatal("approved with the fold's fingerprint, and it has no chat")
	}
	p, _ := f.s.stepup.heldPairing(phone.ID)
	if p.How != "fingerprint" || p.By != "Fold" || p.Text != c.Text || !stepUpVerify(f.hand.public, p.Text, p.Signature) {
		t.Fatalf("what was signed is not kept: %+v", p)
	}
	// It is kept: a new process finds the approval, and no other.
	again := &Server{registry: f.s.registry, sessions: map[string]*session{}, config: f.s.config}
	if err := again.openStepUp(f.s.registry.Root); err != nil {
		t.Fatal(err)
	}
	if !again.stepup.hasChat(phone.ID, cred, false) || again.stepup.hasChat(phone.ID, strings.Repeat("0", 64), false) || again.stepup.hasChat("nobody", cred, false) {
		t.Fatal("the approval was not kept as of this pairing alone")
	}
	// Having chat does not make it an approver.
	if got := f.s.stepup.approvers(); got != "Fold" {
		t.Fatalf("who approves: %q", got)
	}
}

// Every way a device comes to want chat again is asked afresh: chat turned
// off and on, and the same id put back under another credential (a pairing
// made again, or a revoke undone by hand).
func TestChatTurnedOnAgainOrAPairingPutBackIsAskedAfresh(t *testing.T) {
	f := newPairingFixture(t)
	phone := f.pair(t, "Phone")
	f.s.reviewPairings()
	first := f.card(phone.ID)
	if problem := f.approve(first); problem != "" || !f.chat(t, phone.ID) {
		t.Fatal(problem)
	}
	set := func(mode string) {
		t.Helper()
		if err := f.s.registry.Set(phone.ID, mode); err != nil {
			t.Fatal(err)
		}
		f.s.reviewPairings()
	}
	set("off")
	set("on")
	second := f.card(phone.ID)
	if f.chat(t, phone.ID) || second == nil || second.ID == first.ID {
		t.Fatalf("chat turned on again was not asked afresh: %+v", second)
	}
	// The first approval's signature is not one of the second card.
	was, _ := f.s.stepup.heldPairing(phone.ID)
	if problem := f.s.stepup.answer(f.fold.ID, second.ID, "approve", "", was.Signature); problem == "" || f.chat(t, phone.ID) {
		t.Fatal("an old signature approved a new card")
	}
	if problem := f.approve(second); problem != "" || !f.chat(t, phone.ID) {
		t.Fatal(problem)
	}
	// The same id under another token: not the pairing that was approved.
	if err := f.s.registry.access(true, func(d *devices) error {
		for hash, dev := range d.Paired {
			if dev.ID == phone.ID {
				delete(d.Paired, hash)
				d.Paired[digest("another token")] = dev
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.token[phone.ID] = "another token"
	if f.asks(t, phone.ID).Chat {
		t.Fatal("an approval of one credential gave another chat")
	}
	f.s.reviewPairings()
	if f.chat(t, phone.ID) || f.card(phone.ID) == nil {
		t.Fatal("a pairing put back under another credential was not asked afresh")
	}
	// An approval of the card as it was asked, after the pairing changed
	// again, approves nothing.
	stale := f.card(phone.ID)
	set("off")
	set("on")
	if problem := f.s.stepup.answer(f.fold.ID, stale.ID, "approve", "", f.hand.sign(stale.Text)); f.chat(t, phone.ID) {
		t.Fatalf("a withdrawn card gave chat (%q)", problem)
	}
	// A revoked pairing leaves nothing behind.
	if err := Revoke(f.s.registry.Root, phone.ID); err != nil {
		t.Fatal(err)
	}
	f.s.reviewPairings()
	if _, held := f.s.stepup.heldPairing(phone.ID); held || f.card(phone.ID) != nil {
		t.Fatal("a revoked pairing is still held, or its card still waits")
	}
}

// A refusal stands until the Mac asks again, and a card that lapses is put
// up again only when the device comes back, not on a timer.
func TestARefusedOrLapsedPairingDoesNotNag(t *testing.T) {
	f := newPairingFixture(t)
	phone := f.pair(t, "Phone")
	f.s.reviewPairings()
	c := f.card(phone.ID)
	// Any paired pad may refuse; the phone itself has no chat to refuse with.
	f.s.stepup.answer(f.fold.ID, c.ID, "refuse", "", "")
	for range 3 {
		f.now = f.now.Add(time.Hour)
		f.asks(t, phone.ID)
		f.s.reviewPairings()
	}
	if f.card(phone.ID) != nil || f.chat(t, phone.ID) {
		t.Fatal("a refused pairing was put up again, or has chat")
	}
	if list, gated, _ := f.s.stepup.pairings(); !gated || len(list) != 2 || list[0].Device > list[1].Device {
		t.Fatalf("%+v", list)
	} else {
		for _, p := range list {
			if p.Device == phone.ID && (p.Chat || !strings.Contains(p.Words, "refused on a pad") || !strings.Contains(p.Words, "jevons pad trust "+phone.ID)) {
				t.Fatalf("the Mac's list says %+v", p)
			}
			if p.Device == f.fold.ID && (!p.Chat || !strings.Contains(p.Words, "before pairings needed a fingerprint")) {
				t.Fatalf("the Mac's list says %+v", p)
			}
		}
	}
	// The Mac asks again: a new card, and still no chat without the finger.
	reply := f.s.stepup.trust(phone.ID, true)
	if reply.Status != "pending" || f.chat(t, phone.ID) {
		t.Fatalf("%+v", reply)
	}
	// It lapses unanswered. Time alone does not put it up again.
	f.now = f.now.Add(stepUpMaxTTL + time.Second)
	f.s.stepup.sweep()
	f.now = f.now.Add(2 * stepUpPairAgain)
	f.s.reviewPairings()
	if f.card(phone.ID) != nil {
		t.Fatal("a lapsed card was put up again with the device silent")
	}
	// The device comes back: it is.
	f.asks(t, phone.ID)
	f.s.reviewPairings()
	again := f.card(phone.ID)
	if again == nil {
		t.Fatal("a lapsed card was not put up again when the device asked")
	}
	if problem := f.approve(again); problem != "" || !f.chat(t, phone.ID) {
		t.Fatal(problem)
	}
}

// The bootstrap rule. The Mac's word gives chat only when no device named
// to approve is paired with chat; it has to be said twice (confirm); and
// every pad is warned until a fingerprint dismisses the warning.
func TestTheMacsWordIsTakenOnlyWhenNobodyCanApprove(t *testing.T) {
	f := newPairingFixture(t)
	phone := f.pair(t, "Phone")
	f.s.reviewPairings()
	// The fold's key is forgotten on the Mac (it is the only approver, so
	// that needs no fingerprint). That is no way round: the fold is still
	// paired and named, so the pairing waits for the key it enrols next.
	if reply := f.s.stepup.askForget(f.fold.ID); reply.Status != "forgotten" {
		t.Fatalf("%+v", reply)
	}
	f.s.reviewPairings()
	for _, confirm := range []bool{false, true} {
		reply := f.s.stepup.trust(phone.ID, confirm)
		if reply.Status != "blocked" || !strings.Contains(reply.Note, "Fold ("+f.fold.ID+") is named to approve") || !strings.Contains(reply.Note, "no key enrolled yet") || !strings.Contains(reply.Note, "revoke it") || !strings.Contains(reply.Note, "once an hour has passed") || f.chat(t, phone.ID) {
			t.Fatalf("after a forget, jevons pad trust (confirm %t) answered %+v", confirm, reply)
		}
	}
	// The fold enrols again, as its first key, and then it is the fold's
	// fingerprint that is asked.
	again := newStepUpFinger(t)
	f.s.stepup.offer(f.fold.ID, again.offer(attestKey{challenge: f.s.stepup.view(f.fold.ID).ask}))
	if reply := f.s.stepup.trust(phone.ID, true); reply.Status != "pending" || f.chat(t, phone.ID) {
		t.Fatalf("%+v", reply)
	}
	// The fold is gone for good: revoked. Now nobody can approve.
	if err := Revoke(f.s.registry.Root, f.fold.ID); err != nil {
		t.Fatal(err)
	}
	f.s.reviewPairings()
	// Not at once: a device approved a moment ago (TestTheMacsWordWaitsAnHour...).
	f.now = f.now.Add(stepUpCoolOff)
	reply := f.s.stepup.trust(phone.ID, false)
	if reply.Status != "bootstrap" || !strings.Contains(reply.Note, "Mac's word alone") || f.chat(t, phone.ID) {
		t.Fatalf("unconfirmed: %+v", reply)
	}
	before := len(f.s.stepup.view("").warnings)
	if reply = f.s.stepup.trust(phone.ID, true); reply.Status != "trusted" || !f.chat(t, phone.ID) {
		t.Fatalf("confirmed: %+v", reply)
	}
	v := f.s.stepup.view(phone.ID)
	if len(v.warnings) != before+1 {
		t.Fatalf("no warning of chat given on the Mac's word: %+v", v.warnings)
	}
	w := v.warnings[len(v.warnings)-1]
	p, _ := f.s.stepup.heldPairing(phone.ID)
	if w.Kind != stepUpWarnPaired || w.Device != phone.ID || w.Key != "" || w.Pairing != p.Cred ||
		!strings.Contains(w.subject(), ";pairing="+w.Pairing+";kind=paired") || !strings.Contains(w.prompt(), "(pairing "+phone.ID+")") ||
		!strings.Contains(w.words(), "Phone was given chat on the Mac's word alone") ||
		!strings.Contains(w.words(), "jevons revoke "+phone.ID) || !stepUpValue(w.prompt(), 200) {
		t.Fatalf("%+v: %q / %q", w, w.words(), w.prompt())
	}
	if _, ok := stepUpTopics(nil, v.warnings)[stepUpTopicPrefix+"key-"+w.ID]; !ok {
		t.Fatal("the warning is not a topic on the pads")
	}
	// Nothing but a fingerprint dismisses it, and the phone has none.
	if why := f.s.stepup.answer(phone.ID, "key-"+w.ID, "seen", "", ""); why == "" {
		t.Fatal("the warning was dismissed with no fingerprint")
	}
	if p, _ := f.s.stepup.heldPairing(phone.ID); p.How != "mac" || !strings.Contains(p.words(nil, ""), "Mac's word") {
		t.Fatalf("%+v", p)
	}
}

// With no device named to approve there is no fingerprint to ask for:
// pairing is as it was. Naming one later keeps the chat that was there.
func TestWithFingerprintApprovalNotSetUpPairingIsAsItWas(t *testing.T) {
	f := newPairingFixture(t)
	f.s.setStepUpDevices(nil)
	phone := f.pair(t, "Phone")
	f.s.reviewPairings()
	if !f.chat(t, phone.ID) || f.card(phone.ID) != nil {
		t.Fatal("a pairing waits for a fingerprint nobody can give")
	}
	if reply := f.s.stepup.trust(phone.ID, false); reply.Status != "open" {
		t.Fatalf("%+v", reply)
	}
	if _, gated, _ := f.s.stepup.pairings(); gated {
		t.Fatal("pairings are said to need an approval")
	}
	// A service that never had it set up takes stock when it is.
	root := privateTestRoot(t)
	s := &Server{registry: Registry{Root: root}, sessions: map[string]*session{}}
	old, _ := pairForRevoke(t, s.registry, "Old")
	if err := s.openStepUp(root); err != nil {
		t.Fatal(err)
	}
	s.reviewPairings()
	if s.stepup.heldGate() != 0 {
		t.Fatal("stock was taken with nobody named to approve")
	}
	s.setStepUpDevices([]string{old.ID})
	s.reviewPairings()
	late, _ := pairForRevoke(t, s.registry, "Late")
	s.reviewPairings()
	p, _ := s.stepup.heldPairing(old.ID)
	if q, _ := s.stepup.heldPairing(late.ID); p.How != "existing" || p.State != "trusted" || q.State != "asked" {
		t.Fatalf("%+v", p)
	}
}

// A decision on a pairing that cannot be written down does not stand.
func TestAPairingApprovalThatCannotBeKeptDoesNotStand(t *testing.T) {
	f := newPairingFixture(t)
	phone := f.pair(t, "Phone")
	f.s.reviewPairings()
	c := f.card(phone.ID)
	f.s.stepup.store.refuse = errTestDisk
	if problem := f.approve(c); !strings.Contains(problem, "could not record") || f.chat(t, phone.ID) {
		t.Fatalf("an approval the file does not hold gave chat: %q", problem)
	}
	tablet := f.pair(t, "Tablet")
	f.s.reviewPairings()
	if _, held := f.s.stepup.heldPairing(tablet.ID); held || f.card(tablet.ID) != nil {
		t.Fatal("a pairing is held, or asked for, that the file does not hold")
	}
	f.s.stepup.store.refuse = nil
	f.s.reviewPairings()
	if f.card(tablet.ID) == nil {
		t.Fatal("it was not asked once the file could be written")
	}
	if problem := f.approve(c); problem != "" || !f.chat(t, phone.ID) {
		t.Fatal(problem)
	}
}

// While another device approves, forgetting a key on the Mac waits for a
// fingerprint; the last approver's is dropped at once, with a warning.
func TestForgettingAKeyTakesAFingerprintWhileAnotherDeviceApproves(t *testing.T) {
	f := newStepUpFixture(t)
	pippa := newStepUpFinger(t)
	f.enrolApproved(t, "pippa", pippa)
	reply := f.book.command(StepUpCommand{Op: "forget", Device: "pippa"})
	if reply.Status != "pending" || reply.ID == "" || reply.Approvers != "Fold, Pippa" || len(f.book.heldKeys()) != 2 || len(f.warnings("forgotten")) != 0 {
		t.Fatalf("%+v", reply)
	}
	c, _, _ := f.book.status(reply.ID)
	if c.Action != stepUpForgetKey || c.Forgets != "pippa" || c.Subject != "device=pippa;key="+stepUpKeyName(pippa.public) || !strings.Contains(c.Summary, "Forget Pippa's fingerprint key") {
		t.Fatalf("%+v", c)
	}
	// Asked again, it is the same card. The Mac cannot withdraw... it can:
	// withdrawing a forget is the safe way, and approves nothing.
	if again := f.book.command(StepUpCommand{Op: "forget", Device: "pippa"}); again.ID != reply.ID {
		t.Fatalf("%+v", again)
	}
	// A signature that is not an enrolled key's over this text forgets nothing.
	if problem := f.book.answer("fold", c.ID, "approve", "", newStepUpFinger(t).sign(c.Text)); problem == "" || len(f.book.heldKeys()) != 2 {
		t.Fatal("a stranger's signature forgot a key")
	}
	// Refused, it stands, and is not asked again at once.
	f.book.answer("fold", c.ID, "refuse", "", "")
	if again := f.book.command(StepUpCommand{Op: "forget", Device: "pippa"}); again.Status != "refused" || len(f.book.heldKeys()) != 2 {
		t.Fatalf("%+v", again)
	}
	f.now = f.now.Add(stepUpStands + time.Second)
	reply = f.book.command(StepUpCommand{Op: "forget", Device: "pippa"})
	c, _, _ = f.book.status(reply.ID)
	if reply.Status != "pending" {
		t.Fatalf("%+v", reply)
	}
	if problem := f.book.answer("fold", c.ID, "approve", "", f.fold.sign(c.Text)); problem != "" {
		t.Fatal(problem)
	}
	if keys := f.book.heldKeys(); len(keys) != 1 || keys[0].Device != "fold" {
		t.Fatalf("%+v", keys)
	}
	if st := f.book.command(StepUpCommand{Op: "status", ID: reply.ID}); st.Status != "spent" {
		t.Fatalf("%+v", st)
	}
	w := f.warnings("forgotten")
	if len(w) != 1 || w[0].By != "Fold" || !strings.Contains(w[0].words(), "approved with a fingerprint on Fold") {
		t.Fatalf("%+v", w)
	}
	// Pippa's next key is its first, and fold's to approve: forgetting
	// opened no way in.
	f.enrol("pippa", newStepUpFinger(t))
	if v := f.book.view("pippa"); v.state != "approval" || len(f.book.heldKeys()) != 1 {
		t.Fatalf("%+v", v)
	}
	// The key the card named is replaced before the approval: nothing is forgotten.
	g := newStepUpFixture(t)
	other := newStepUpFinger(t)
	g.enrolApproved(t, "pippa", other)
	asked := g.book.command(StepUpCommand{Op: "forget", Device: "fold"})
	card, _, _ := g.book.status(asked.ID)
	next := newStepUpFinger(t)
	g.enrol("fold", next)
	offer := g.pendingEnrol(t, "fold")
	if problem := g.book.answer("pippa", offer.ID, "approve", "", other.sign(offer.Text)); problem != "" {
		t.Fatal(problem)
	}
	if problem := g.book.answer("pippa", card.ID, "approve", "", other.sign(card.Text)); !strings.Contains(problem, "no longer the one") || len(g.book.heldKeys()) != 2 {
		t.Fatalf("a forget of a key that had been replaced was carried out: %q", problem)
	}
	// The only approver: at once, as before, and warned of.
	h := newStepUpFixture(t)
	if reply := h.book.command(StepUpCommand{Op: "forget", Device: "fold"}); reply.Status != "forgotten" || len(h.book.heldKeys()) != 0 || len(h.warnings("forgotten")) != 1 {
		t.Fatalf("%+v", reply)
	}
	if reply := h.book.command(StepUpCommand{Op: "forget", Device: "fold"}); reply.Problem == "" {
		t.Fatal("forgetting no key said nothing")
	}
}

// The Mac's commands reach the same rules over the service's own socket,
// and are answered from the registry as it is at that moment: a pairing
// made an instant ago is known, and asked for.
func TestTheSocketAnswersTrustFromTheRegistryAsItIs(t *testing.T) {
	// The service as it is opened and run, its watchers included.
	root := privateTestRoot(t)
	f := &pairingFixture{s: openServerIn(t, root), token: map[string]string{}, hand: newStepUpFinger(t)}
	f.fold = f.pair(t, "Fold")
	f.s.setStepUpDevices([]string{f.fold.ID})
	f.s.reviewPairings()
	// The fold as enrolled (how a key comes to be is the other tests'; this
	// service checks attestations against Google's roots, which no test has).
	f.s.stepup.putKey(f.fold.ID, stepUpKey{PublicKey: f.hand.public, EnrolledAt: time.Now().UnixMilli(), Proof: "tee"})
	f.s.stepup.lock()
	f.s.stepup.version++
	f.s.stepup.unlock()
	stop, err := f.s.StartNotices()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	phone := f.pair(t, "Phone")
	// What the phone's own app is answered: paired, and no chat.
	answered := func(id, method string) (int, string) {
		r := httptest.NewRequest(method, "/", nil)
		r.Header.Set(tokenHeader, f.token[id])
		w := httptest.NewRecorder()
		f.s.authorized(w, r)
		return w.Code, w.Body.String()
	}
	if code, body := answered(phone.ID, http.MethodGet); code != 200 || !strings.Contains(body, `"chat":false`) {
		t.Fatalf("the new pairing is told %d %s", code, body)
	}
	if code, _ := answered(phone.ID, http.MethodPost); code != 403 {
		t.Fatalf("the new pairing's sync was answered %d", code)
	}
	if code, body := answered(f.fold.ID, http.MethodGet); code != 200 || !strings.Contains(body, `"chat":true`) {
		t.Fatalf("the fold is told %d %s", code, body)
	}
	reply, err := StepUp(root, StepUpCommand{Op: "trust", Device: phone.ID, Confirm: true})
	if err != nil || reply.Status != "pending" || reply.Approvers != "Fold" || f.chat(t, phone.ID) {
		t.Fatalf("%+v %v", reply, err)
	}
	for _, op := range []string{"pairings", "keys"} {
		reply, err := StepUp(root, StepUpCommand{Op: op})
		if err != nil || !reply.Gated || len(reply.Pairings) != 2 {
			t.Fatalf("%s: %+v %v", op, reply, err)
		}
		for _, p := range reply.Pairings {
			if p.Chat != (p.Device == f.fold.ID) || (p.Device == phone.ID && !strings.Contains(p.Words, "waits for your fingerprint on Fold")) {
				t.Fatalf("%s: %+v", op, p)
			}
		}
	}
	if _, err := StepUp(root, StepUpCommand{Op: "trust", Device: "nobody"}); err == nil {
		t.Fatal("a device that is not paired was answered")
	}
	// No request of the socket's approves, whatever it claims.
	for _, c := range []StepUpCommand{{Op: "approve", ID: reply.ID}, {Op: "redeem", ID: reply.ID}, {Op: "cancel", ID: reply.ID},
		{Op: "request", Action: stepUpPairDevice, Subject: "device=" + phone.ID, Summary: "Give Phone chat"}} {
		_, _ = StepUp(root, c)
		if f.chat(t, phone.ID) {
			t.Fatalf("%+v gave the pairing chat", c)
		}
	}
	if problem := f.approve(f.card(phone.ID)); problem != "" || !f.chat(t, phone.ID) {
		t.Fatal(problem)
	}
	if st, err := StepUp(root, StepUpCommand{Op: "status", ID: reply.ID}); err != nil || st.Status != "spent" {
		t.Fatalf("%+v %v", st, err)
	}
	if code, body := answered(phone.ID, http.MethodGet); code != 200 || !strings.Contains(body, `"chat":true`) {
		t.Fatalf("approved, the pairing is told %d %s", code, body)
	}
}

// Turning a device's chat off and on makes its pairing anew, with nothing
// asked, but it is the same pairing as the card was for: a card is put up
// for it no sooner than the device's own asking would have brought one, and
// the Mac asking does not either. A loop of off and on makes one card, not
// one each time, and so does not use up the burst that real approvals need.
func TestChatTurnedOffAndOnDoesNotRaiseACardSoonerThanTheThrottle(t *testing.T) {
	f := newPairingFixture(t)
	phone := f.pair(t, "Phone")
	f.s.reviewPairings()
	if f.card(phone.ID) == nil {
		t.Fatal("a new pairing was not put up")
	}
	asked := f.now
	set := func(mode string) {
		t.Helper()
		if err := f.s.registry.Set(phone.ID, mode); err != nil {
			t.Fatal(err)
		}
		f.s.reviewPairings()
	}
	for range 10 {
		set("off")
		f.now = f.now.Add(time.Second)
		set("on")
		// The device asks for chat each time, as a pad that is open does.
		f.asks(t, phone.ID)
		f.s.reviewPairings()
		if f.card(phone.ID) != nil || f.chat(t, phone.ID) {
			t.Fatal("chat turned off and on put up a new card within the time between cards")
		}
	}
	if len(f.s.stepup.made) != 1 {
		t.Fatalf("%d cards were made, of which the burst is shared with real approvals", len(f.s.stepup.made))
	}
	// The Mac's list and the Mac asking say when it is put up again, and
	// that the earlier card is not waiting (it was withdrawn, not lapsed).
	again := asked.Add(stepUpPairAgain).Format("15:04")
	reply := f.s.stepup.trust(phone.ID, false)
	if reply.Status != "blocked" || !strings.Contains(reply.Note, "withdrawn") || !strings.Contains(reply.Note, "again from "+again) || f.card(phone.ID) != nil {
		t.Fatalf("the Mac asked: %+v", reply)
	}
	list, _, _ := f.s.stepup.pairings()
	for _, p := range list {
		if p.Device == phone.ID && !strings.Contains(p.Words, "from "+again) {
			t.Fatalf("the Mac's list says %q", p.Words)
		}
	}
	// Once the time is up the device's asking brings the card, off and on
	// or not.
	f.now = asked.Add(stepUpPairAgain)
	set("off")
	set("on")
	f.asks(t, phone.ID)
	f.s.reviewPairings()
	if f.card(phone.ID) == nil {
		t.Fatal("the card was not put up once the time had passed")
	}
	// The record of the time kept goes with time.
	f.now = f.now.Add(stepUpPairAgain)
	f.s.stepup.sweep()
	if n := f.s.trust.count(t, "SELECT count(*) FROM step_up_refusal WHERE kind = 'pair_asked'"); n != 0 {
		t.Fatalf("%d records of a card put up long ago are kept", n)
	}
}

// A card that could not be kept is not made, and is not counted either: the
// burst is shared with real approvals, so a failing disk must not use it up.
func TestACardThatCannotBeKeptIsNeitherMadeNorCounted(t *testing.T) {
	f := newStepUpFixture(t)
	pippa := newStepUpFinger(t)
	f.enrolApproved(t, "pippa", pippa)
	before, challenges := len(f.book.made), f.book.store.count(t, "SELECT count(*) FROM step_up_challenge")
	f.book.store.refuse = errTestDisk
	for range 2 * stepUpBurst {
		if _, err := f.book.request("publish", "repo=app", "Publish app", nil, 0); err == nil {
			t.Fatal("a request the file does not hold was answered")
		}
		if reply := f.book.askForget("pippa"); reply.Problem == "" || reply.Status == "pending" {
			t.Fatalf("a forget the file does not hold was put up: %+v", reply)
		}
	}
	if len(f.book.made) != before || f.book.store.count(t, "SELECT count(*) FROM step_up_challenge") != challenges {
		t.Fatalf("made %d (was %d), challenges %d (was %d)", len(f.book.made), before, f.book.store.count(t, "SELECT count(*) FROM step_up_challenge"), challenges)
	}
	f.book.store.refuse = nil
	if r := f.ask(t, "repo=app"); r.Status != "pending" {
		t.Fatalf("the burst was used up by cards that were never made: %+v", r)
	}
	if reply := f.book.askForget("pippa"); reply.Status != "pending" {
		t.Fatalf("%+v", reply)
	}
}
