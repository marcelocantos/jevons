// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Step-up's wiring (docs/design/step-up.md): the local requests of whatever
// on the Mac wants an approval, and each session's rows. The book
// (stepup.go) decides everything; nothing here can approve.

// StepUpCommand is one local request, over the notice socket. Op is
// request (Action, Subject, Summary, Detail, From, TTL in seconds), status,
// redeem or cancel (ID, Secret), keys, forget (Device), pairings, or trust (Device,
// and Confirm for the Mac's word when nobody can approve). Confirm is a
// field like any other: whoever can reach the socket (any process of this
// user's) can send it. That the owner typed the device's id at a terminal
// is the command's doing, and nothing here knows it.
type StepUpCommand struct {
	Op                       string
	Action, Subject, Summary string       `json:",omitempty"`
	Detail                   []StepUpLine `json:",omitempty"`
	TTL                      int          `json:",omitempty"`
	ID, Device               string       `json:",omitempty"`
	Confirm                  bool         `json:",omitempty"`
	// Secret is what the reply to a request gave with its ID: status, redeem
	// and cancel of that challenge take both. An id alone is on the pads and
	// proves nothing.
	Secret string `json:",omitempty"`
	// From is who asks, for the card, which shows it as not checked.
	From string `json:",omitempty"`
	// Claimant is the durable nonsecret identity of the waiting caller (e.g.
	// MCP instance/agent). Stored alongside the nonsecret outcome; a challenge
	// asked for with one is answered only to it, and still requires Secret.
	Claimant string `json:",omitempty"`
}

// StepUpKeyInfo is one enrolled device, for `jevons stepup keys`.
type StepUpKeyInfo struct {
	Device, Name, Key string
	// Proof is why the key is trusted: strongbox or tee (attested by the
	// device's hardware), software (a lab) or approved (by another device's
	// fingerprint).
	Proof      string
	EnrolledAt int64
	// Listed: it may approve now. Changed: it offers a different key, which
	// waits for another device's approval.
	Listed, Changed bool
	// Platform is what the device's host said it is (ios, android, other;
	// "" until its next sync for a key kept before this was recorded).
	// Blocked: the key approves nothing while the Apple host is not an
	// approver, because it is that host's or has not said whose it is.
	Platform string `json:",omitempty"`
	Blocked  bool   `json:",omitempty"`
}

// StepUpUnenrolled is a device named to approve that has no key enrolled,
// and why, for `jevons stepup keys`: a refused enrolment is not silent on
// the Mac.
type StepUpUnenrolled struct {
	Device, Name, Why string
}

// StepUpReply answers a StepUpCommand. Status is pending, approved,
// refused, expired, cancelled, spent (approved and already redeemed),
// unknown (no such challenge, or not with that secret) or unavailable (no device can approve). A
// trust also answers refused (a refusal on a pad still stands, with until
// when in Note).
// Redeemed is true exactly once, for the caller that spent the approval.
type StepUpReply struct {
	ID, Status string          `json:",omitempty"`
	Expires    int64           `json:",omitempty"`
	Approvers  string          `json:",omitempty"`
	Redeemed   bool            `json:",omitempty"`
	Keys       []StepUpKeyInfo `json:",omitempty"`
	// Unenrolled are the devices named to approve that have no key, each
	// with why.
	Unenrolled []StepUpUnenrolled `json:",omitempty"`
	// Changes is what changed in who approves, oldest first, as the owner
	// was warned of it.
	Changes []string `json:",omitempty"`
	// Revocation is how Google's list of revoked attestation certificates
	// stands: how many entries, when fetched, and whether it is out of date.
	Revocation string `json:",omitempty"`
	Problem    string `json:",omitempty"`
	// Pairings is every pairing that wants chat and how that stands; Gated
	// says pairings need an approval at all. Note is what a trust or a
	// forget has to say beside its status (open, trusted, pending, blocked,
	// bootstrap; forgotten).
	Pairings []StepUpPairingInfo `json:",omitempty"`
	Gated    bool                `json:",omitempty"`
	Note     string              `json:",omitempty"`
	// StepUp marks the reply as this service's: a service that predates
	// step-up answers with something else, and the caller fails closed.
	StepUp bool
	// Secret goes with ID in the reply to a request, and in no other.
	Secret string `json:",omitempty"`
	// Claimant, DecidedBy and DecidedAt carry the durable nonsecret waiter
	// binding and decision outcome for callers holding the request's proof.
	Claimant  string `json:",omitempty"`
	DecidedBy string `json:",omitempty"`
	DecidedAt int64  `json:",omitempty"`
}

func (b *stepUpBook) keys() ([]StepUpKeyInfo, error) {
	if err := b.begin(); err != nil {
		return nil, err
	}
	defer b.unlock()
	var out []StepUpKeyInfo
	for _, d := range b.facts.device.all() {
		id, k := d.ID, d.stepUpKey
		if k.PublicKey == "" {
			continue // a first key that waits for another device's approval
		}
		out = append(out, StepUpKeyInfo{Device: id, Name: b.name(id), Key: stepUpKeyName(k.PublicKey), Proof: k.Proof, EnrolledAt: k.EnrolledAt, Listed: b.listed(id), Changed: k.Offered != "",
			Platform: k.Platform, Blocked: b.blockedLocked(k.Platform, k.Proof)})
	}
	slices.SortFunc(out, func(a, c StepUpKeyInfo) int { return strings.Compare(a.Device, c.Device) })
	return out, nil
}

// unenrolled is every device named to approve that has no key enrolled,
// with why: its key was refused (the reason the pad shows too), it waits for
// another device's fingerprint, the device is not paired with chat, or no
// key has come from it.
func (b *stepUpBook) unenrolled() ([]StepUpUnenrolled, error) {
	if b.devices == nil {
		return nil, nil
	}
	if err := b.begin(); err != nil {
		return nil, err
	}
	defer b.unlock()
	var out []StepUpUnenrolled
	for _, id := range b.devices() {
		k := b.device(id)
		if k.PublicKey != "" || slices.ContainsFunc(out, func(u StepUpUnenrolled) bool { return u.Device == id }) {
			continue
		}
		why := "No key has reached the Mac from it since the service started. It makes one when Jevons is open on it, with a fingerprint or face set up."
		switch {
		case !b.listed(id):
			why = "It is not paired with chat, so it cannot approve."
		case k.Problem != "":
			// The Mac's own words to the device, which the pad shows too.
			why = "Refused. As the device is told: " + k.Problem
		case k.Offered != "":
			why = "Its key waits for the fingerprint of a device that already approves."
		}
		out = append(out, StepUpUnenrolled{Device: id, Name: b.name(id), Why: why})
	}
	return out, nil
}

// approvers is the devices that approve now, by name, for whoever waits on
// one: "" too when they cannot be read, since the request stands without it.
func (b *stepUpBook) approvers() string { return b.view("").approvers }

// command answers one local request. There is no op that approves. When the
// book cannot be read the reply has a problem and no status: never that there
// is no such request, key or pairing.
func (b *stepUpBook) command(c StepUpCommand) StepUpReply {
	reply := StepUpReply{StepUp: true}
	unread := func(err error) StepUpReply {
		return StepUpReply{StepUp: true, Problem: stepUpUnreadError(err).Error()}
	}
	switch c.Op {
	case "request":
		err := stepUpDetail(c.Detail)
		if err == nil && !outboundAside(c.From, outboundFromBytes) {
			err = errOutboundFrom
		}
		var r stepUpRecord
		if err == nil {
			r, err = b.requestBy(c.Action, c.Subject, c.Summary, c.Claimant, append([]StepUpLine{stepUpAskedLine(c.From)}, c.Detail...), time.Duration(c.TTL)*time.Second)
		}
		switch {
		case errors.Is(err, errStepUpUnavailable):
			reply.Status, reply.Problem = "unavailable", err.Error()
		case err != nil:
			reply.Problem = err.Error()
		default:
			reply.ID, reply.Secret, reply.Status, reply.Expires, reply.Approvers, reply.Claimant = r.ID, r.secret, r.Status, r.Expires, b.approvers(), r.Claimant
		}
	case "status":
		r, ok, err := b.status(c.ID)
		if ok {
			ok, err = b.heldClaimant(c.ID, c.Secret, c.Claimant, true)
		}
		if err != nil {
			return unread(err)
		}
		if !ok {
			reply.Status = "unknown"
		} else {
			reply.ID, reply.Status, reply.Expires, reply.Claimant, reply.DecidedAt = r.ID, r.Status, r.Expires, r.Claimant, r.At
			if r.By != "" {
				reply.DecidedBy = b.name(r.By)
			}
			if r.Status == "pending" {
				reply.Approvers = b.approvers() // whoever waits names the device
			}
			if r.Status == "approved" && r.Redeemed {
				reply.Status = "spent"
			}
		}
	case "redeem":
		reply.ID, reply.Status = c.ID, "unknown"
		held, err := b.heldClaimant(c.ID, c.Secret, c.Claimant, false)
		if err != nil {
			return unread(err)
		}
		if held {
			reply.Redeemed, reply.Status = b.redeem(c.ID)
		}
	case "cancel":
		reply.ID, reply.Status = c.ID, "unknown"
		held, err := b.heldClaimant(c.ID, c.Secret, c.Claimant, false)
		if held {
			held, err = b.cancel(c.ID)
		}
		if err != nil {
			return unread(err)
		}
		if held {
			reply.Status = "cancelled"
		}
	case "keys":
		v := b.view("")
		var errs [3]error
		reply.Keys, errs[0] = b.keys()
		reply.Unenrolled, errs[1] = b.unenrolled()
		reply.Pairings, reply.Gated, errs[2] = b.pairings()
		if err := errors.Join(v.err, errs[0], errs[1], errs[2]); err != nil {
			return unread(err)
		}
		reply.Approvers = v.approvers
		if b.policy.status != nil {
			reply.Revocation = b.policy.status.state().words()
		}
		for _, w := range v.warnings {
			said := time.UnixMilli(w.At).Format("2006-01-02 15:04") + "  " + w.words()
			if w.Seen != 0 {
				said += " (Dismissed on " + w.SeenBy + ", " + time.UnixMilli(w.Seen).Format("2006-01-02 15:04") + ".)"
			} else {
				said += " (Not dismissed: it shows on the pads until it is.)"
			}
			reply.Changes = append(reply.Changes, said)
		}
	case "forget":
		reply = b.askForget(c.Device)
	case "pairings":
		var err error
		if reply.Pairings, reply.Gated, err = b.pairings(); err != nil {
			return unread(err)
		}
		reply.Approvers = b.approvers()
	case "trust":
		reply = b.trust(c.Device, c.Confirm)
	default:
		reply.Problem = "expected request, status, redeem, cancel, keys, forget, pairings or trust"
	}
	return reply
}

// StepUp sends one step-up request to the service whose home is root.
func StepUp(root string, c StepUpCommand) (StepUpReply, error) {
	var raw json.RawMessage
	if err := localRequest(root, struct{ StepUp StepUpCommand }{c}, &raw); err != nil {
		return StepUpReply{}, err
	}
	var reply StepUpReply
	if json.Unmarshal(raw, &reply) != nil || !reply.StepUp {
		return StepUpReply{}, errors.New("the running Jevons service does not know step-up (it predates it)")
	}
	if reply.Problem != "" && reply.Status == "" {
		return reply, errors.New(reply.Problem)
	}
	return reply, nil
}

// stepUpListed says the device may approve: named in step_up_devices and
// still paired with chat (the registry's word; that the pairing's chat was
// approved is the book's own, pairingOKLocked, joined to this in
// openStepUp). A registry that cannot be read lists no one.
func (s *Server) stepUpListed(device string) bool {
	if !slices.Contains(s.stepUpDeviceList(), device) {
		return false
	}
	devices, err := s.registry.Devices()
	if err != nil {
		return false
	}
	return slices.ContainsFunc(devices, func(d Device) bool { return d.ID == device && d.Chat })
}

// stepUpDeviceList is step_up_devices as it stands, a copy the caller may
// keep.
func (s *Server) stepUpDeviceList() []string {
	s.stepUpDevicesMu.RLock()
	defer s.stepUpDevicesMu.RUnlock()
	return slices.Clone(s.config.StepUpDevices)
}

// setStepUpDevices replaces step_up_devices while the service runs.
func (s *Server) setStepUpDevices(devices []string) {
	s.stepUpDevicesMu.Lock()
	defer s.stepUpDevicesMu.Unlock()
	s.config.StepUpDevices = slices.Clone(devices)
}

func (s *Server) stepUpName(device string) string {
	if devices, err := s.registry.Devices(); err == nil {
		for _, d := range devices {
			if d.ID == device && d.Name != "" {
				return d.Name
			}
		}
	}
	return "a paired device"
}

// openStepUp opens the service's book on trust.db. A database that cannot be
// read leaves step-up with no enrolled device (every approval is then refused),
// never unguarded.
func (s *Server) openStepUp(root string) error {
	if s.trust == nil {
		store, err := openTrustStore(root + string(os.PathSeparator) + "trust.db")
		if err != nil {
			return fmt.Errorf("step-up: %w", err)
		}
		s.trust = store
	}
	book, err := openStepUpBookInStore(s.trust, root+string(os.PathSeparator)+"step-up.json", s.stepUpListed, s.stepUpName)
	if err != nil {
		return err
	}
	s.stepup = book
	book.devices = s.stepUpDeviceList
	// Who is named and paired with chat on, by the registry's word alone
	// (not the book's): set here, not left to openStepUpBook's order.
	book.named = s.stepUpListed
	book.registered = func() error { _, err := s.registry.Devices(); return err }
	// The book asks this with its lock held. A device approves only while
	// its own pairing's chat stands (stepup_pairing.go).
	book.listed = func(device string) bool { return s.stepUpListed(device) && book.pairingOKLocked(device) }
	s.stepupChanged = make(chan struct{}, 1)
	signalStepUp := func() {
		select {
		case s.stepupChanged <- struct{}{}:
		default:
		}
	}
	book.changed = signalStepUp
	// Subscribe to the step-up fact tables in trust.db so pad projections
	// react to committed rows rather than only manual callbacks.
	for _, q := range []string{
		"SELECT id, status, decided_by, decided_at, redeemed FROM step_up_challenge ORDER BY id",
		"SELECT id, public_key, offered_public_key, enrol_ask, problem FROM step_up_key ORDER BY id",
		"SELECT id, seen_at FROM step_up_warning_fact ORDER BY id",
		"SELECT id, state, challenge_id FROM step_up_pairing ORDER BY id",
		"SELECT id, problem FROM step_up_device_result ORDER BY id",
	} {
		if err := s.trust.subscribe(q, signalStepUp); err != nil {
			return fmt.Errorf("step-up subscribe: %w", err)
		}
	}
	// Which app's keys are taken (stepup_attest.go). Without it no Android
	// key is: the book says so to the device that offers one.
	book.policy.pkg = s.config.StepUpApp.Package
	for _, signer := range s.config.StepUpApp.Signers {
		digest, ok := stepUpSigner(signer)
		if !ok {
			return errors.New("step_up_app.signers: a signer is the SHA-256 of the app's signing certificate, 64 hex digits")
		}
		book.policy.signers = append(book.policy.signers, digest)
	}
	// Google's list of revoked attestation certificates: kept in trust.db now,
	// refreshed by watchStepUpStatus. A key it has come to revoke is dropped.
	book.policy.status = openStepUpStatusInStore(s.trust, root+string(os.PathSeparator)+"step-up-attestation-status.json", time.Now)
	// Before the prune: the first review is what says the pairings there
	// are keep their chat, and so that an enrolled device still approves.
	s.reviewPairings()
	book.prune()
	book.recheck()
	return nil
}

// watchStepUpStatus keeps Google's revocation list fresh. With each new
// copy the enrolled keys are checked again, and every open session's key is
// read again: one refused because there was no list yet is then taken.
func (s *Server) watchStepUpStatus(ctx context.Context) {
	s.stepup.policy.status.watch(ctx, func() {
		s.stepup.recheck()
		for l := range s.eachOpenSession() {
			if err := l.takeStepUp(); err != nil {
				log.Printf("step-up: %v", err)
			}
		}
	})
}

// watchStepUps lapses challenges when their time comes and writes the book
// to the open sessions when it changes.
func (s *Server) watchStepUps(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.stepup.sweep()
			s.tendTrust()
		case <-s.stepupChanged:
			s.shareStepUps()
		}
	}
}

// tendTrust sees trust.db through a failure. A book that could not read or
// write it says nothing new to the pads, so while that lasts the owner is told
// in a notice, which goes, with every pad written afresh, once it works. The
// first look also takes down one that a restart left up.
func (s *Server) tendTrust() {
	var failing error
	mended := false
	books := []*factBook{&s.stepup.factBook}
	if s.outbound != nil {
		books = append(books, &s.outbound.factBook)
	}
	for _, book := range books {
		was, still := book.mend()
		failing = errors.Join(failing, still)
		mended = mended || was && still == nil
	}
	if mended {
		s.shareStepUps()
		if s.outbound != nil && s.outbound.changed != nil {
			s.outbound.changed()
		}
	}
	said := trustNoticeDown
	var items map[string]contextTopic
	const id = "notice:jevons/trust"
	if failing != nil {
		said = trustNoticeUp
		n := NoticeChange{Source: "jevons", Key: "trust", Title: "Check approvals storage", Severity: "critical", Kind: noticeState,
			Body: "The Mac cannot read or save its record of fingerprint approvals and Signal messages (trust.db). Their cards here may be out of date, and approving or sending may not work until it can. Check the Mac's disk. This goes when it works again."}
		items = map[string]contextTopic{id: toolTopic(n, time.Now().UnixMilli())}
	}
	if s.trustNotice == said || s.topics == nil {
		return
	}
	if err := s.topics.replaceContext(id, false, items); err != nil {
		log.Printf("the notice about trust.db: %v", err)
		return // again at the next look
	}
	s.trustNotice = said
	s.shareTopics()
}

// What the owner was last told of trust.db (tendTrust): nothing since the
// service started, that it does not work, or that it does.
const (
	trustNoticeUp = 1 + iota
	trustNoticeDown
)

// shareStepUps writes the book to every open session that holds an older
// version.
func (s *Server) shareStepUps() {
	for l := range s.eachOpenSession() {
		if err := l.writeStepUps(); err != nil {
			log.Printf("step-up: %v", err)
		}
	}
}

// stepUp is this session's book: the service's for a paired device with
// chat, the lab's own, or nil.
func (l *session) stepUp() *stepUpBook {
	if l.user == nil {
		if l.labStepUp == nil {
			// The lab's one pad is listed unless a journey says otherwise.
			l.labStepUp, _ = openStepUpBook("", func(string) bool { return !l.labStepUpOff.Load() }, func(string) string { return "the lab pad" })
			l.labStepUp.devices = func() []string { return []string{l.deviceID()} }
			// An emulator's keystore is software under a root of its own.
			// Everything else an attestation must say, it must say here too.
			l.labStepUp.policy = stepUpAttestPolicy{lab: true}
		}
		return l.labStepUp
	}
	if l.user.service == nil || !l.user.dev.Chat {
		return nil
	}
	return l.user.service.stepup
}

// stepUpPerSync is the most answers one sync of a device's facts looks at:
// the pad keeps its newest twenty.
const stepUpPerSync = 20

// stepUpKeyBytes bounds a device's key fact: a key and a chain of a few
// certificates.
const stepUpKeyBytes = 48 << 10

// takeStepUp reads what this device says of step-up: its key, and its
// decisions. The key is its host's fact (pad_state, which a bundle cannot
// write: the hosts' write scope and lab.go's bundleChecks); the decisions
// are rows the bundle writes, each worth only the signature it carries. The
// caller holds l.mu.
func (l *session) takeStepUp() error {
	book := l.stepUp()
	if book == nil || l.device == nil {
		return nil
	}
	device := l.deviceID()
	if l.hasDeviceColumns("pad_state", "key", "value", "at") {
		raw := ""
		for r := range l.device.db.Rows("SELECT value FROM pad_state WHERE key = 'step_up_key' ORDER BY at DESC LIMIT 1") {
			if err := r.Err(); err != nil {
				return err
			}
			raw = r.Text(0)
		}
		var o stepUpOffer
		if raw != "" && len(raw) <= stepUpKeyBytes && json.Unmarshal([]byte(raw), &o) == nil && o.PublicKey != "" && len(o.PublicKey) <= 512 {
			book.offer(device, o)
		}
	}
	if l.hasDeviceColumns("step_up_answer", "pk", "id", "decision", "signature") {
		type answer struct{ id, decision, challenge, signature string }
		var answers []answer
		// challenge is the pad's own challenge for the Dismiss of a warning.
		challenge := "''"
		if l.hasDeviceColumns("step_up_answer", "challenge") {
			challenge = "challenge"
		}
		for r := range l.device.db.Rows("SELECT id, decision, "+challenge+", signature FROM step_up_answer ORDER BY pk DESC LIMIT ?", stepUpPerSync) {
			if err := r.Err(); err != nil {
				return err
			}
			if len(r.Text(0)) <= 64 && len(r.Text(2)) <= stepUpMaxText && len(r.Text(3)) <= 256 {
				answers = append(answers, answer{r.Text(0), r.Text(1), r.Text(2), r.Text(3)})
			}
		}
		for _, a := range answers {
			book.answer(device, a.id, a.decision, a.challenge, a.signature)
		}
	}
	return l.writeStepUps()
}

// writeStepUps writes the book to this pad's chat database when it holds an
// older version: the challenges, whether this device may approve, why an
// approval of its was not taken, and a topic for each waiting challenge.
// The caller holds l.mu.
func (l *session) writeStepUps() error {
	book := l.stepUp()
	if book == nil || l.chat == nil || !l.hasTable(l.chat, "step_up") {
		return nil
	}
	device := l.deviceID()
	v := book.view(device)
	if v.err != nil || v.version == l.stepUpWritten {
		// A book that cannot be read says nothing of what is on the pad: its
		// rows stay as they are, and are written once it reads (tendTrust,
		// which tells the owner meanwhile).
		return nil
	}
	ids := make([]string, 0, len(v.records))
	for _, c := range v.records {
		ids = append(ids, c.ID)
		// Exactly the bytes the challenge's digest is of, while it waits.
		detail := stepUpDetailText(c.Detail)
		can := 0
		if v.state == "enrolled" && c.Enrols != device {
			can = 1
		}
		by := ""
		if c.By != "" {
			by = book.name(c.By)
		}
		if err := l.chat.db.Exec(`INSERT INTO step_up (id, action, summary, detail, challenge, expires, status, decided_by, can_approve, at, topic_id)
 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
 ON CONFLICT(id) DO UPDATE SET detail = excluded.detail, status = excluded.status, decided_by = excluded.decided_by, can_approve = excluded.can_approve, at = excluded.at
 WHERE step_up.status != excluded.status OR step_up.detail != excluded.detail OR step_up.decided_by != excluded.decided_by OR step_up.can_approve != excluded.can_approve`,
			c.ID, c.Action, c.Summary, detail, c.Text, c.Expires, c.Status, by, can, c.At, stepUpTopicPrefix+c.ID); err != nil {
			return err
		}
	}
	if err := l.chat.db.Exec(`DELETE FROM step_up WHERE id NOT IN (SELECT value FROM json_each(?))`, encoded(ids)); err != nil {
		return err
	}
	if err := l.chat.db.Exec(`INSERT INTO step_up_device (pk, state, key_name, approvers, enrol_challenge, problem) VALUES (1, ?, ?, ?, ?, ?)
 ON CONFLICT(pk) DO UPDATE SET state = excluded.state, key_name = excluded.key_name, approvers = excluded.approvers,
   enrol_challenge = excluded.enrol_challenge, problem = excluded.problem
 WHERE step_up_device.state != excluded.state OR step_up_device.key_name != excluded.key_name OR step_up_device.approvers != excluded.approvers
   OR step_up_device.enrol_challenge != excluded.enrol_challenge OR step_up_device.problem != excluded.problem`,
		v.state, v.key, v.approvers, v.ask, v.problem); err != nil {
		return err
	}
	noted := make([]string, 0, len(v.refused))
	for _, r := range v.refused {
		noted = append(noted, r.Item)
		if err := l.chat.db.Exec(`INSERT INTO step_up_result (id, problem) VALUES (?, ?)
 ON CONFLICT(id) DO UPDATE SET problem = excluded.problem WHERE step_up_result.problem != excluded.problem`, r.Item, r.Problem); err != nil {
			return err
		}
	}
	if err := l.chat.db.Exec(`DELETE FROM step_up_result WHERE id NOT IN (SELECT value FROM json_each(?))`, encoded(noted)); err != nil {
		return err
	}
	// What this device signs to dismiss each warning still up, or why it
	// cannot (a replica from before the table has none: its Dismiss says so).
	if l.hasTable(l.chat, "step_up_warning") {
		up := make([]string, 0, len(v.dismissals))
		for _, d := range v.dismissals {
			up = append(up, d.ID)
			if err := l.chat.db.Exec(`INSERT INTO step_up_warning (id, subject, prompt, cannot) VALUES (?, ?, ?, ?)
 ON CONFLICT(id) DO UPDATE SET subject = excluded.subject, prompt = excluded.prompt, cannot = excluded.cannot
 WHERE step_up_warning.subject != excluded.subject OR step_up_warning.prompt != excluded.prompt OR step_up_warning.cannot != excluded.cannot`,
				d.ID, d.Subject, d.Prompt, d.Cannot); err != nil {
				return err
			}
		}
		if err := l.chat.db.Exec(`DELETE FROM step_up_warning WHERE id NOT IN (SELECT value FROM json_each(?))`, encoded(up)); err != nil {
			return err
		}
	}
	if l.feed != nil {
		// A session writing an earlier view must not raise again a topic
		// another has since settled: the topics are replaced only from the
		// book as it is now.
		book.mu.Lock()
		if book.version != v.version {
			book.mu.Unlock()
			return nil // written again, from the newer book, at the next change
		}
		err := l.feed.replaceContext(stepUpTopicPrefix, true, stepUpTopics(v.records, v.warnings))
		book.mu.Unlock()
		if err != nil {
			return err
		}
		if err := l.projectTopics(); err != nil {
			return err
		}
	}
	l.stepUpWritten = v.version
	return nil
}

// LabStepUp serves the lab's step-up to local requesters on the notice
// socket in home, as the service does, and lapses its challenges. Only
// StepUp requests are answered. It returns what stops it.
func (l *session) LabStepUp(home string) (func(), error) {
	path, err := noticePath(home)
	if err != nil {
		return nil, err
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0600); err != nil {
		ln.Close()
		return nil, err
	}
	l.mu.Lock()
	book := l.stepUp()
	l.mu.Unlock()
	write := func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if !l.closed {
			if err := l.writeStepUps(); err != nil {
				log.Printf("step-up: %v", err)
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{}, 2)
	go func() {
		defer func() { done <- struct{}{} }()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				book.sweep()
				write()
			}
		}
	}()
	go func() {
		defer func() { done <- struct{}{} }()
		for {
			conn, err := ln.AcceptUnix()
			if err != nil {
				return
			}
			serveStepUp(conn, book)
			write()
		}
	}()
	return func() {
		cancel()
		ln.Close()
		<-done
		<-done
	}, nil
}

// readLocal reads one bounded local request from a peer of this user's.
func readLocal(c *net.UnixConn) ([]byte, bool) {
	if c.SetDeadline(time.Now().Add(noticeTimeout)) != nil || checkNoticePeer(c) != nil {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(c, maxNoticeBytes+1))
	if err != nil || len(data) > maxNoticeBytes || !utf8.Valid(data) {
		return nil, false
	}
	return data, true
}

func serveStepUp(c *net.UnixConn, book *stepUpBook) {
	defer c.Close()
	data, ok := readLocal(c)
	var n struct{ StepUp *StepUpCommand }
	if !ok || json.Unmarshal(data, &n) != nil || n.StepUp == nil {
		_ = json.NewEncoder(c).Encode("the lab answers only step-up requests")
		return
	}
	_ = json.NewEncoder(c).Encode(book.command(*n.StepUp))
}

// labStepUpReport is GET /lab/stepup: how the lab's step-up stands, for a
// journey to check. It holds no challenge text and no signature.
func (l *session) labStepUpReport(w http.ResponseWriter, _ *http.Request) {
	l.mu.Lock()
	book := l.stepUp()
	// What the lab's Mac, which opens nothing, answered each tap on a
	// command: mode is run only when it would have started the command.
	taps := []record{}
	if l.chat != nil && l.hasTable(l.chat, "terminal_open") && l.hasTable(l.chat, "terminal_run") {
		for r := range l.chat.db.Rows(`SELECT o.state, o.problem, coalesce(r.mode, ''), coalesce(r.note, '')
	FROM terminal_open o LEFT JOIN terminal_run r ON r.request = o.request ORDER BY o.pk`) {
			if r.Err() != nil {
				break
			}
			taps = append(taps, record{"state": r.Text(0), "problem": r.Text(1), "mode": r.Text(2), "note": r.Text(3)})
		}
	}
	l.mu.Unlock()
	v := book.view(l.deviceID())
	challenges := []record{}
	for _, c := range v.records {
		challenges = append(challenges, record{"id": c.ID, "action": c.Action, "status": c.Status, "redeemed": c.Redeemed})
	}
	warnings := []record{}
	for _, w := range v.warnings {
		warnings = append(warnings, record{"kind": w.Kind, "after": w.After, "key": w.Key, "proof": w.Proof, "words": w.words(), "seen": w.Seen != 0})
	}
	proof := ""
	keys, _ := book.keys()
	for _, k := range keys {
		if k.Device == l.deviceID() {
			proof = k.Proof
		}
	}
	sendJSON(w, record{"device": l.deviceID(), "state": v.state, "key": v.key, "proof": proof, "problem": v.problem, "challenges": challenges, "results": len(v.refused),
		"taps": taps, "warnings": warnings})
}

// labStepUpControl is the lab's `stepup-off` (the pad is no longer listed),
// `stepup-on` and `stepup-forget` (its key is dropped). The caller holds
// l.mu.
func (l *session) labStepUpControl(cmd string) error {
	book := l.stepUp()
	switch cmd {
	case "stepup-off":
		l.labStepUpOff.Store(true)
		book.prune()
	case "stepup-on":
		l.labStepUpOff.Store(false)
	case "stepup-forget":
		_, _ = book.forget(l.deviceID())
	}
	book.mu.Lock()
	book.version++
	book.mu.Unlock()
	// As a session's start does: a pad listed again has already offered its key.
	if err := l.takeStepUp(); err != nil {
		return err
	}
	return l.writeStepUps()
}
