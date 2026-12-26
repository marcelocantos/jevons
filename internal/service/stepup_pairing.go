// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"log"
	"slices"
	"strings"
	"time"
)

// Who is trusted (docs/design/step-up.md, "Who is trusted"). Two things
// decide what a step-up is worth: which devices have chat, and whose
// fingerprint approves. Each grant of either needs the fingerprint of a
// device that already approves:
//
//   - a pairing has chat only while the book holds an approval of exactly
//     that pairing (its id, its credential, its tailnet node). devices.json
//     says a pairing wants chat; the book says it has it. Every way a device
//     comes to want chat (a delivered code, a tailnet window, `pad chat ID
//     on`, a pairing made again) ends at the same check, in the one place
//     the service turns a token into a device (gateChat);
//   - a key is forgotten, while another device approves, only on a
//     fingerprint (askForget). A first key's enrolment is stepup.go's offer.
//
// With nobody to ask, the rule is said, not skipped: see trust. What no
// fingerprint approved is warned of on every pad until one dismisses it: a
// pairing given chat on the Mac's word (paired), one that kept the chat it
// had when pairings first needed an approval (kept), and fingerprint
// approval turned off (open).

const (
	// stepUpPairDevice is the approval of a pairing's chat; stepUpForgetKey
	// of dropping an enrolled key. The service makes both: a local requester
	// cannot ask for them.
	stepUpPairDevice = "pair-device"
	stepUpForgetKey  = "forget-key"
	// stepUpWarnPaired is the warning that a pairing was given chat on the
	// Mac's word, with no fingerprint.
	stepUpWarnPaired = "paired"
	// stepUpWarnKept is the warning that a pairing kept the chat it had when
	// pairings first needed an approval: nothing approved it either. The
	// first time it is the owner's other pads; a second time for the same
	// device says the book was lost or removed.
	stepUpWarnKept = "kept"
	// stepUpWarnOpen is the warning that step_up_devices came to name no
	// device, so that nothing asks for a fingerprint any more.
	stepUpWarnOpen = "open"
	// stepUpWarnReplaced is the warning that the whole record of who approves
	// was replaced by a step-up.json found beside it (takeLegacyStepUp).
	stepUpWarnReplaced = "replaced"
	// stepUpPairAgain is how long a pairing whose card lapsed unanswered
	// waits before it is put up again: when its device asks for chat, or
	// when the Mac does (jevons pad trust).
	stepUpPairAgain = stepUpStands
	// stepUpCoolOff is how long the Mac's word is not taken after the
	// devices that approve went from some to none. Ending the only
	// approver's pairing is how a process on the Mac reaches the Mac's word:
	// the owner then has this long to see that device stop approving before
	// another is given chat.
	stepUpCoolOff = time.Hour
)

// The actions of this file join the one list a challenge may name. They
// are added here, not on stepup.go's line, so that another action added
// there merges cleanly; the hosts and the card hold the same slugs.
func init() { stepUpActions = append(stepUpActions, stepUpPairDevice, stepUpForgetKey) }

// stepUpTrustAction says the action is one of this file's.
func stepUpTrustAction(action string) bool {
	return action == stepUpPairDevice || action == stepUpForgetKey
}

// stepUpPairing is one paired device that wants chat, and whether it has
// it.
type stepUpPairing struct {
	Device string
	// Cred is the pairing's credential (stepUpPairCred), Name and Node what
	// the registry calls the device and the tailnet node it paired from.
	Cred, Name, Node string
	// State is asked (it waits for a fingerprint), trusted or refused.
	State string
	// How it came to be trusted: fingerprint (By, the device that approved,
	// with Text and Signature, what it signed), mac (the Mac's word, when
	// nobody could approve) or existing (it had chat when pairings first
	// needed an approval).
	How string `json:",omitempty"`
	By  string `json:",omitempty"`
	At  int64
	// Challenge is the card it waits on, Asked when that was put up, and
	// Problem why it could not be.
	Challenge string `json:",omitempty"`
	Asked     int64  `json:",omitempty"`
	// Knocked is when its device asked for chat, once enough time had passed
	// after Asked for the card to be put up again.
	Knocked   int64  `json:",omitempty"`
	Problem   string `json:",omitempty"`
	Text      string `json:",omitempty"`
	Signature string `json:",omitempty"`
}

// pairedDevice is a pairing as the registry holds it, with its credential.
type pairedDevice struct {
	Device
	Cred string
}

// stepUpPairCred names a pairing's credential without being it: a digest
// of the digest the registry keeps of the device's token. A pairing made
// again has another, so an approval is of one pairing and no later one.
func stepUpPairCred(tokenDigest string) string { return digest("jevons-pairing\x00" + tokenDigest) }

// stepUpPairSubject is what an approval of a pairing signs for: the
// device's identity as the Mac holds it.
func stepUpPairSubject(id, cred, node string) string {
	if node == "" {
		node = "none"
	}
	return "device=" + id + ";cred=" + cred + ";node=" + node
}

func stepUpForgetSubject(device, publicKey string) string {
	return "device=" + device + ";key=" + stepUpKeyName(publicKey)
}

// gateOnLocked says pairings need an approval: fingerprint approval is set
// up (a device is named in step_up_devices) and the pairings there were
// then have been taken stock of (reviewPairings). The caller holds b.mu.
func (b *stepUpBook) gateOnLocked() bool {
	return b.devices != nil && len(b.devices()) > 0 && b.metaLocked().PairingGate != 0
}

// pairingOKLocked says the device's chat stands, by its id: for the book's
// own question of who may approve. The caller holds b.mu.
func (b *stepUpBook) pairingOKLocked(id string) bool {
	p, _ := b.pairing(id)
	return !b.gateOnLocked() || p.State == "trusted"
}

// chatTrusted says this pairing has chat. knock says the device itself is
// asking: one that has no chat is then noted as having asked, so a card
// that lapsed is put up again. An error is a book that cannot be read: the
// pairing has no chat then, and it is not known to have lost it.
func (b *stepUpBook) chatTrusted(id, cred string, knock bool) (bool, error) {
	b.lock()
	defer b.unlock()
	gated := b.gateOnLocked()
	p, have := b.pairing(id)
	if err := b.unread(); err != nil {
		return false, err
	}
	if !gated || p.State == "trusted" && p.Cred == cred {
		return true, nil
	}
	if knock && have {
		// Only the first time it would put the card up again: a device that
		// asks and asks writes one row.
		now, due := b.now().UnixMilli(), b.pairAskedLocked(id, p)+stepUpPairAgain.Milliseconds()
		if p.Knocked < due && now >= due {
			p.Knocked = now
			b.keepPairing(p)
		}
	}
	return false, nil
}

// pendingLocked is the waiting challenge with this id, or nil.
func (b *stepUpBook) pendingLocked(id string) *stepUpRecord {
	if c := b.challenge(id); c != nil && c.Status == "pending" {
		return c
	}
	return nil
}

// namedLocked is the registry's word for a device named to approve: it is
// paired with chat on, whatever the book holds of that chat. The caller
// holds b.mu.
func (b *stepUpBook) namedLocked(device string) bool {
	if b.named != nil {
		return b.named(device)
	}
	return b.listed(device)
}

// noteApproversLocked keeps when the devices that approve last went from
// some to none (stepUpCoolOff). It is asked at every commit, every review
// of the pairings and every trust, so no way from someone to nobody is
// missed: a revoke, chat off, a forgotten or revoked key, a list emptied.
// It reports whether it changed the state. The caller holds b.mu and
// commits.
func (b *stepUpBook) noteApproversLocked() bool {
	if b.listed == nil {
		return false
	}
	has := len(b.approversLocked("")) > 0
	if has == b.metaLocked().Approving {
		return false
	}
	b.metaLocked().Approving = has
	if !has {
		b.metaLocked().NobodySince = b.now().UnixMilli()
		log.Printf("step-up: no device approves with a fingerprint any more; the Mac's word is not taken for %s", stepUpCoolOff)
	}
	return true
}

// reviewPairings sets the book against the registry as it stands: paired
// is every pairing there. A pairing that wants chat and has no approval is
// put up for one; an approval of a pairing that is gone, has chat off, or
// has another credential is dropped, so that chat turned on again, or a
// pairing put back, is asked afresh. The first time (when fingerprint
// approval is first set up) the pairings that have chat keep it: the log
// says which, and each that is not a device named to approve is warned of
// on every pad, so that a book taken away to have this happen again is not
// silent.
func (b *stepUpBook) reviewPairings(paired []pairedDevice) {
	if b.begin() != nil {
		return // the service looks every two seconds
	}
	now := b.now().UnixMilli()
	restore := b.snapshotLocked()
	changed := false
	var named []string
	if b.devices != nil {
		named = b.devices()
	}
	chat := map[string]pairedDevice{}
	var ids []string
	for _, d := range paired {
		if d.Chat {
			chat[d.ID] = d
			ids = append(ids, d.ID)
		}
	}
	slices.Sort(ids)
	switch {
	case len(named) == 0 && b.metaLocked().PairingGate != 0:
		// Fingerprint approval was set up and no longer is. Nothing asks for
		// a fingerprint now, so that is said where the owner sees it, and
		// stock is taken afresh (with its warnings) when a device is named
		// again: what was paired meanwhile had nothing to pass.
		for _, p := range b.facts.pairing.all() {
			if c := b.pendingLocked(p.Challenge); c != nil {
				c.Status, c.At, c.Detail = "cancelled", now, nil
			}
		}
		dropAll(&b.facts.pairing)
		b.metaLocked().PairingGate = 0
		b.warnLocked(stepUpWarning{Kind: stepUpWarnOpen, Proof: "mac"})
		log.Printf("step-up: step_up_devices names no device any more: pairings need no fingerprint, and every pad is warned")
		changed = true
	case len(named) == 0:
		// Never set up: pairing is as it was.
	default:
		if b.metaLocked().PairingGate == 0 {
			for _, id := range ids {
				d := chat[id]
				b.keepPairing(stepUpPairing{Device: id, Cred: d.Cred, Name: d.Name, Node: d.Node, State: "trusted", How: "existing", At: now})
				log.Printf("step-up: device %s (%q) keeps the chat it had before pairings needed a fingerprint", id, d.Name)
				if !slices.Contains(named, id) {
					// A device named to approve is the owner's own choice, and
					// its key is warned of when it enrols. Any other is chat that
					// no fingerprint approved.
					b.warnLocked(stepUpWarning{Device: id, Pairing: d.Cred, Kind: stepUpWarnKept, Proof: "mac"})
				}
			}
			b.metaLocked().PairingGate = now
			changed = true
		}
		for _, p := range b.facts.pairing.all() {
			id := p.Device
			if d, ok := chat[id]; ok && d.Cred == p.Cred {
				continue
			}
			if c := b.pendingLocked(p.Challenge); c != nil {
				c.Status, c.At, c.Detail = "cancelled", now, nil
			}
			b.facts.pairing.drop(id)
			changed = true
			log.Printf("step-up: device %s is no longer paired with chat as it was; what was held of its chat (%s) is dropped", id, p.State)
		}
		for _, id := range ids {
			d := chat[id]
			old, have := b.pairing(id)
			p := old
			if !have {
				p = stepUpPairing{Device: id, Cred: d.Cred, Name: d.Name, Node: d.Node, State: "asked", At: now}
			}
			// The name as the registry has it now: a card put up from here on,
			// and the Mac's lists, say that one.
			p.Name = d.Name
			// Never put up yet (nobody could be asked), or its card lapsed (or was
			// cancelled with the pairing's chat turned off) and the device has
			// asked for chat since, long enough after it.
			if last := b.pairAskedLocked(id, p); p.State == "asked" && b.pendingLocked(p.Challenge) == nil && (last == 0 || p.Knocked-last >= stepUpPairAgain.Milliseconds() || b.refusedAtLocked(id, p) != 0) {
				p = b.askPairingLocked(id, p)
			}
			if p != old {
				b.keepPairing(p)
				changed = true
			}
		}
	}
	if b.noteApproversLocked() {
		changed = true
	}
	if changed {
		if err := b.commitLocked(); err != nil {
			// Not kept is not asked, not trusted and not taken stock of: the
			// whole book is as it was before this look, the gate with it, and
			// the next look (the service's, every two seconds) does all of it
			// again. Until one is kept, pairings stand as they did before it.
			log.Printf("step-up: the pairings could not be recorded, so nothing of them stands: %v", err)
			restore()
		}
	}
	b.unlock()
	if changed {
		b.notify()
	}
}

// pairAskedLocked is when a card for this pairing was last put up: its own
// record, or the book's record of its subject, whichever is later. The
// subject outlives the pairing (chat turned off drops the pairing, and on
// again makes it anew with nothing asked), so turning chat off and on
// cannot bring a new card sooner than the device's own asking would. 0 is
// never. The caller holds b.mu.
func (b *stepUpBook) pairAskedLocked(id string, p stepUpPairing) int64 {
	return max(p.Asked, b.heldAt(stepUpPairAsked, stepUpPair(stepUpPairDevice, stepUpPairSubject(id, p.Cred, p.Node))))
}

// refusedAtLocked is when a refusal of this pairing, which still stands, was
// made, or 0. A refusal comes before the throttle on asking: a pairing under
// one is answered as refused however recently its card was put up. The
// caller holds b.mu.
func (b *stepUpBook) refusedAtLocked(id string, p stepUpPairing) int64 {
	refused := b.heldAt(stepUpRefused, stepUpPair(stepUpPairDevice, stepUpPairSubject(id, p.Cred, p.Node)))
	if p.State == "refused" {
		refused = max(refused, p.At)
	}
	if refused != 0 && b.now().UnixMilli()-refused < stepUpStands.Milliseconds() {
		return refused
	}
	return 0
}

// askPairingLocked puts a pairing up for a fingerprint, and answers it as
// it then stands: with the card it waits on, or why there is none. The
// caller holds b.mu and commits.
//
// A refusal stands (stepUpStands) whoever asks again: the pairing's device,
// the Mac (jevons pad trust), or chat turned off and on, which makes the
// same pairing anew. The pairing is then answered as refused, and no card
// is made.
func (b *stepUpBook) askPairingLocked(id string, p stepUpPairing) stepUpPairing {
	was := p.Problem
	p.Challenge, p.Problem = "", ""
	if refused := b.refusedAtLocked(id, p); refused != 0 {
		p.State, p.At = "refused", refused
		return p
	}
	p.State = "asked"
	name := stepUpShownName(p.Name)
	if name == "" {
		p.Problem = "Its name on the Mac cannot be shown at a fingerprint prompt (it has to be one plain line). Revoke it and pair it again under a plain name."
	} else {
		node := p.Node
		if node == "" {
			node = "None: it paired with a code."
		}
		detail := []StepUpLine{{Label: "Device", Text: name}, {Label: "Pairing", Text: id}, {Label: "Tailnet node", Text: node},
			{Label: "What it gets", Text: "It reads every conversation and can send messages to your agents, which have full access to the Mac."},
			// True of a new pairing and of chat turned off and on alike: the
			// book does not keep what an earlier approval of it was.
			{Label: "Why", Text: "Chat was turned on for it on the Mac (a new pairing, or chat switched on again), and no fingerprint has approved this pairing. " +
				"The name is the one the device gave itself. Approve it only if you are setting up this device now."}}
		// The name is the device's own choice. The pairing's id is the Mac's,
		// and is on the Mac's lists (jevons pad list): it is in the line the
		// fingerprint prompt shows, so two cards under one name differ there.
		c, err := b.makeLocked(stepUpPairDevice, stepUpPairSubject(id, p.Cred, p.Node), "Give "+name+" (pairing "+id+") chat with your agents", detail, stepUpMaxTTL, "")
		switch {
		case errors.Is(err, errStepUpUnavailable):
			p.Problem = "No device can approve with a fingerprint now. On the Mac: jevons pad trust " + id
		case errors.Is(err, errStepUpBusy):
			p.Problem = "Too many approvals are waiting. It is put up again shortly."
		case err != nil:
			p.Problem = "It cannot be put up for approval: " + err.Error() + "."
		default:
			c.Pairs = id
			p.Challenge, p.Asked = c.ID, b.now().UnixMilli()
			b.hold(stepUpPairAsked, stepUpPair(stepUpPairDevice, stepUpPairSubject(id, p.Cred, p.Node)), p.Asked)
			log.Printf("step-up: device %s (%q) wants chat; waiting for a fingerprint (step-up %s)", id, p.Name, stepUpRef(c.ID))
		}
	}
	if p.Problem != "" && p.Problem != was {
		log.Printf("step-up: device %s (%q) wants chat and is not put up for a fingerprint: %s", id, p.Name, p.Problem)
	}
	return p
}

// trustWhyNotLocked says why an approval of a pairing or of a forget is of
// something that is no longer so ("" when it stands, or the challenge is of
// neither). The caller holds b.mu.
func (b *stepUpBook) trustWhyNotLocked(c *stepUpRecord) string {
	if c.Pairs != "" {
		p, _ := b.pairing(c.Pairs)
		if p.State != "asked" || p.Challenge != c.ID || c.Subject != stepUpPairSubject(c.Pairs, p.Cred, p.Node) {
			return "That device is no longer paired as it was when this was asked."
		}
	}
	if c.Forgets != "" {
		k := b.device(c.Forgets).stepUpKey
		if k.PublicKey == "" || c.Subject != stepUpForgetSubject(c.Forgets, k.PublicKey) {
			return "That device's key is no longer the one this was asked about."
		}
	}
	return ""
}

// trustApprovedLocked is what an approval that verified does when its
// challenge is one of this file's: the pairing has chat, or the key is
// forgotten. The caller (answer) holds b.mu, has checked trustWhyNotLocked,
// and commits.
func (b *stepUpBook) trustApprovedLocked(c *stepUpRecord, device, signature string) {
	if c.Pairs != "" {
		p, _ := b.pairing(c.Pairs)
		p.State, p.How, p.By, p.At = "trusted", "fingerprint", b.name(device), b.now().UnixMilli()
		p.Challenge, p.Problem, p.Text, p.Signature = "", "", c.Text, signature
		b.keepPairing(p)
		// An answered card holds nothing back: the throttle is for a card
		// nobody answered. Chat turned off and on after an approval is asked
		// afresh, and that card, unanswered, is then what the throttle holds.
		b.let(stepUpPairAsked, stepUpPair(stepUpPairDevice, c.Subject))
		c.Redeemed = true
		log.Printf("step-up: device %s (%q) has chat, approved with a fingerprint on device %s", c.Pairs, p.Name, device)
	}
	if c.Forgets != "" {
		b.forgetLocked(c.Forgets, b.name(device))
		c.Redeemed = true
	}
}

// pairingRefusedLocked: a refused pairing stays refused. It is not put up
// again at every request of its device; `jevons pad trust` asks again, once
// the refusal has stood its time (askPairingLocked). The caller holds b.mu
// and commits.
func (b *stepUpBook) pairingRefusedLocked(c *stepUpRecord) {
	if c.Pairs == "" {
		return
	}
	if p, ok := b.pairing(c.Pairs); ok && p.Challenge == c.ID {
		p.State, p.Challenge, p.At = "refused", "", b.now().UnixMilli()
		b.keepPairing(p)
		log.Printf("step-up: device %s (%q) was refused chat on a pad", c.Pairs, p.Name)
	}
}

// trust is `jevons pad trust ID`: the Mac asking that a pairing have chat.
// It never gives chat while a fingerprint can be asked for: it puts the
// pairing up and answers pending. Asking again is no way to nag: a refusal
// stands its time against the Mac too (refused), and a card that lapsed is
// put up again only stepUpPairAgain after it was (blocked, with when).
//
// The bootstrap rule. With no device that approves, the Mac's word is
// taken, and only then:
//
//   - when no other device named in step_up_devices is paired with chat on,
//     by the registry's word. While one is, the Mac's word is refused: it
//     enrols its key when Jevons is next open on it (or, where its own chat
//     has lost its approval, is itself trusted first), and the pairing waits
//     for that fingerprint. A forgotten key, or the approver's chat turned
//     off and on, is no way round. (A device that is itself named is not
//     held up by another named device that has lost its approval too);
//   - and not within stepUpCoolOff of the devices that approve going from
//     some to none, which is what ending the approver's pairing does.
//
// The word is explicit: this answers bootstrap, and gives chat only when
// asked again with confirm. confirm is a field of a local request. The
// command sends it after the owner types the device's id at the terminal.
// The socket takes it only from a process that has a terminal
// (stepUpNeedsTerminal), and that is a speed bump: any process of the
// owner's can give itself one (script, a pty) and send it. The Mac's word is
// loud, not prevented. Every pad is warned, and the warning stays until a
// fingerprint dismisses it.
//
// The caller has just reviewed the pairings.
func (b *stepUpBook) trust(id string, confirm bool) StepUpReply {
	reply := StepUpReply{StepUp: true}
	if err := b.begin(); err != nil {
		reply.Problem = stepUpUnreadError(err).Error()
		return reply
	}
	if !b.gateOnLocked() {
		b.unlock()
		reply.Status, reply.Note = "open", "Fingerprint approval is not set up (step_up_devices names no device), so chat needs no approval."
		return reply
	}
	p, ok := b.pairing(id)
	if !ok {
		b.unlock()
		reply.Problem = "no device with that id is paired with chat on (jevons pad list; jevons pad chat ID on)"
		return reply
	}
	if p.State == "trusted" {
		b.unlock()
		reply.Status, reply.Note = "trusted", p.Name+" has chat: "+p.words(nil, "")+"."
		return reply
	}
	restore := b.snapshotLocked()
	old, now := p, b.now().UnixMilli()
	noted := b.noteApproversLocked()
	clock := func(ms int64) string { return time.UnixMilli(ms).Format("15:04") }
	finish := func() StepUpReply {
		changed := p != old || noted
		if changed {
			b.keepPairing(p)
			if err := b.commitLocked(); err != nil {
				restore()
				reply = StepUpReply{StepUp: true, Problem: "the Mac could not record it (" + err.Error() + "); nothing changed"}
			}
		}
		b.unlock()
		if changed {
			b.notify()
		}
		return reply
	}
	if approvers := b.approversLocked(""); len(approvers) > 0 {
		c := b.pendingLocked(p.Challenge)
		if c == nil {
			if last := b.pairAskedLocked(id, p); p.State == "asked" && last != 0 && now < last+stepUpPairAgain.Milliseconds() && b.refusedAtLocked(id, p) == 0 {
				again := last + stepUpPairAgain.Milliseconds()
				// Its card is not waiting: it lapsed unanswered, or was
				// cancelled (chat turned off). The Mac asking again waits as
				// the device's own asking does: a process that asks in a loop,
				// or turns chat off and on, gets one card in that time, not
				// one after another.
				reply.Status = "blocked"
				reply.Note = "The request to give " + p.Name + " chat was put up at " + clock(last) + " and is not waiting now (it lapsed unanswered, or was withdrawn). It can be put up again from " +
					clock(again) + ": jevons pad trust " + id + " then."
				return finish()
			}
			p = b.askPairingLocked(id, p)
			if p.State == "refused" {
				reply.Status = "refused"
				reply.Note = "Giving " + p.Name + " chat was refused on a pad at " + clock(p.At) + ". The refusal stands until " +
					clock(p.At+stepUpStands.Milliseconds()) + ": jevons pad trust " + id + " asks again then. jevons revoke " + id + " ends the pairing."
				return finish()
			}
			c = b.pendingLocked(p.Challenge)
		}
		if c == nil {
			reply.Status, reply.Note = "blocked", p.Name+" cannot be put up for a fingerprint. "+p.Problem
			return finish()
		}
		var names []string
		for _, a := range approvers {
			names = append(names, b.name(a))
		}
		reply.ID, reply.Status, reply.Expires, reply.Approvers = c.ID, "pending", c.Expires, strings.Join(names, ", ")
		return finish()
	}
	// Who else could approve, by the registry's word (named, paired, chat
	// on), not the book's: could has its chat and no key yet, waits has lost
	// the approval of its own chat. Either blocks the Mac's word for id.
	var could, waits []string
	for _, d := range b.devices() {
		if d == id || !b.namedLocked(d) {
			continue
		}
		if said := b.name(d) + " (" + d + ")"; !b.pairingOKLocked(d) {
			if !slices.Contains(waits, said) {
				waits = append(waits, said)
			}
		} else if !slices.Contains(could, said) {
			could = append(could, said)
		}
	}
	if len(could) > 0 {
		reply.Status = "blocked"
		reply.Note = strings.Join(could, ", ") + " is named to approve with a fingerprint and has no key enrolled yet. Open Jevons on it: once its key is enrolled, " +
			p.Name + " waits for its fingerprint. Or revoke it (jevons revoke ID): the Mac's word is then taken once an hour has passed since a device last approved; jevons pad trust says when. " +
			"The Mac's word is not taken while a device that can approve is paired (jevons stepup keys says why a key is not taken)."
		return finish()
	}
	// A device that is itself named to approve is the owner's own choice
	// (jevons.json): another named device in the same state does not hold
	// it up, or two of them would wait on each other for ever.
	if len(waits) > 0 && !slices.Contains(b.devices(), id) {
		reply.Status = "blocked"
		reply.Note = strings.Join(waits, ", ") + " is named to approve with a fingerprint and is paired with chat on, so the Mac's word is not taken for another device. " +
			"Its own chat has no approval now (it was turned off and on, or it was paired again). Settle that first with jevons pad trust and its id; " +
			p.Name + " then waits for its fingerprint."
		return finish()
	}
	if since := b.metaLocked().NobodySince; since != 0 && now-since < stepUpCoolOff.Milliseconds() {
		reply.Status = "blocked"
		reply.Note = "A device approved with a fingerprint until " + clock(since) + ", and none does now. The Mac's word is not taken until " +
			clock(since+stepUpCoolOff.Milliseconds()) + ", an hour after, so that you see that device stop approving before another is given chat. " +
			"If you did not end its pairing or turn its chat off yourself, something on the Mac did: find out what before you run this again."
		return finish()
	}
	if !confirm {
		reply.Status = "bootstrap"
		reply.Note = "No device can approve with a fingerprint: none named in step_up_devices is paired with chat. " + p.Name + " (" + id +
			") can be given chat on the Mac's word alone. Every pad is then warned, and the warning stays until a fingerprint dismisses it."
		return finish()
	}
	p.State, p.How, p.By, p.At, p.Challenge, p.Problem = "trusted", "mac", "", now, "", ""
	b.warnLocked(stepUpWarning{Device: id, Pairing: p.Cred, Kind: stepUpWarnPaired, Proof: "mac"})
	log.Printf("step-up: device %s (%q) was given chat on the Mac's word (jevons pad trust): no device could approve with a fingerprint", id, p.Name)
	reply.Status, reply.Note = "trusted", p.Name+" has chat, on the Mac's word. Every pad shows a warning of it until a fingerprint dismisses it."
	return finish()
}

// trustWords is a warning about who has chat as the owner reads it, or ""
// for a warning about a key (stepup.go's words).
func (w stepUpWarning) trustWords() string {
	switch w.Kind {
	case stepUpWarnPaired:
		return w.pairedWords()
	case stepUpWarnKept:
		return w.Name + " (pairing " + w.Device + ") kept the chat it had when pairings first needed a fingerprint, on " +
			time.UnixMilli(w.At).Format("2 January 2006 at 15:04") + ". No fingerprint approved it. " +
			"It reads every conversation and can send messages to your agents. If you do not know this device, end it now (jevons revoke " + w.Device +
			" on the Mac, or Devices in Settings). If you have dismissed this warning for it before, the Mac's record of approvals (trust.db) was lost or removed since: find out what did that."
	case stepUpWarnOpen:
		return "Fingerprint approval was turned off on the Mac on " + time.UnixMilli(w.At).Format("2 January 2006 at 15:04") +
			": step_up_devices in jevons.json came to name no device. Until one is named again, a newly paired device has chat with no fingerprint, and nothing else asks for one. " +
			"If that was not you, something on the Mac did it: name your device again and find out what."
	case stepUpWarnReplaced:
		return "The Mac's record of whose fingerprints approve, and of which devices have chat, was replaced on " + time.UnixMilli(w.At).Format("2 January 2006 at 15:04") +
			" by an older kind of file (step-up.json). That is expected only when Jevons was just put back to an earlier version and then updated again. " +
			"If it was not, something on the Mac did it: run jevons stepup keys and jevons pad list there, and approve nothing until every device they name is yours."
	}
	return ""
}

// trustPrompt is the line a fingerprint prompt shows for dismissing a
// warning about who has chat, or "" for a warning about a key. name is the
// device's name as a prompt can show it.
func (w stepUpWarning) trustPrompt(name string) string {
	switch w.Kind {
	case stepUpWarnPaired:
		return "Dismiss the warning that " + name + " (pairing " + w.Device + ") was given chat on the Mac's word"
	case stepUpWarnKept:
		return "Dismiss the warning that " + name + " (pairing " + w.Device + ") kept its chat with no fingerprint"
	case stepUpWarnOpen:
		return "Dismiss the warning that fingerprint approval was turned off on the Mac"
	case stepUpWarnReplaced:
		return "Dismiss the warning that the Mac's record of who approves was replaced"
	}
	return ""
}

// pairedWords is the warning that a pairing was given chat on the Mac's
// word, as the owner reads it.
func (w stepUpWarning) pairedWords() string {
	return w.Name + " was given chat on the Mac's word alone (jevons pad trust), with no fingerprint, because no device could approve then. " +
		"It reads every conversation and can send messages to your agents. If that was not you, end it now (jevons revoke " + w.Device +
		" on the Mac, or Devices in Settings) and find out what did it."
}

// words says how a pairing stands, for the Mac's lists. c is the card it
// waits on (nil for none) and approvers who can approve it.
func (p stepUpPairing) words(c *stepUpRecord, approvers string) string {
	day := time.UnixMilli(p.At).Format("2006-01-02 15:04")
	switch {
	case p.State == "trusted" && p.How == "fingerprint":
		return "approved with a fingerprint on " + p.By + ", " + day
	case p.State == "trusted" && p.How == "mac":
		return "given on the Mac's word (no device could approve), " + day
	case p.State == "trusted":
		return "it had chat before pairings needed a fingerprint"
	case p.State == "refused":
		return "refused on a pad, " + day + "; that stands until " + time.UnixMilli(p.At+stepUpStands.Milliseconds()).Format("15:04") +
			" (jevons pad trust ID asks again then; jevons revoke ID ends the pairing)"
	case c != nil:
		return "waits for your fingerprint on " + approvers + " until " + time.UnixMilli(c.Expires).Format("15:04")
	case p.Problem != "":
		return "waits for approval, and is not put up: " + p.Problem
	}
	return "waits for a fingerprint; its request is not waiting (it lapsed unanswered, or was withdrawn). It is asked again when the device next opens Jevons or with jevons pad trust ID, from " +
		time.UnixMilli(p.Asked+stepUpPairAgain.Milliseconds()).Format("15:04")
}

// StepUpPairingInfo is one pairing that wants chat, for the Mac's lists:
// Chat says it has it, Words how that stands.
type StepUpPairingInfo struct {
	Device, Name, Words string
	Chat                bool
}

// pairings is every pairing that wants chat, and Gate whether they need an
// approval at all.
func (b *stepUpBook) pairings() ([]StepUpPairingInfo, bool, error) {
	if err := b.begin(); err != nil {
		return nil, false, err
	}
	defer b.unlock()
	if !b.gateOnLocked() {
		return nil, false, nil
	}
	var names []string
	for _, a := range b.approversLocked("") {
		names = append(names, b.name(a))
	}
	out := []StepUpPairingInfo{}
	for _, held := range b.facts.pairing.all() {
		p, id := *held, held.Device
		p.Asked = b.pairAskedLocked(id, p)
		out = append(out, StepUpPairingInfo{Device: id, Name: p.Name, Chat: p.State == "trusted",
			Words: strings.ReplaceAll(p.words(b.pendingLocked(p.Challenge), strings.Join(names, ", ")), " ID", " "+id)})
	}
	slices.SortFunc(out, func(a, c StepUpPairingInfo) int { return strings.Compare(a.Device, c.Device) })
	return out, true, nil
}

// askForget is `jevons stepup forget DEVICE`. While another device
// approves, dropping an enrolled key is that device's (or its own) to
// approve: it answers pending, with the card to wait on, and the key is
// dropped when a fingerprint approves. With no other approver it is
// dropped at once, as before: that is how a lone device whose key changed
// is recovered, it enrols nothing by itself, and every pad is warned.
func (b *stepUpBook) askForget(device string) StepUpReply {
	reply := StepUpReply{StepUp: true}
	if err := b.begin(); err != nil {
		reply.Problem = "nothing was dropped: " + stepUpUnreadError(err).Error()
		return reply
	}
	k := b.device(device).stepUpKey
	if k.PublicKey == "" || len(b.approversLocked(device)) == 0 {
		// In the operation that saw that nobody else approves.
		found, err := b.dropLocked(device)
		b.unlock()
		if found {
			b.notify()
		}
		switch {
		case !found:
			reply.Problem = "no key is enrolled for that device"
		case err != nil:
			reply.Problem = "the key is dropped, but the drop was not saved (" + err.Error() + "): it is tried again, and a restart before then would bring the key back"
		default:
			reply.Status = "forgotten"
		}
		return reply
	}
	subject := stepUpForgetSubject(device, k.PublicKey)
	var names []string
	for _, a := range b.approversLocked("") {
		names = append(names, b.name(a))
	}
	reply.Approvers = strings.Join(names, ", ")
	for _, c := range b.facts.challenge.all() {
		if c.Status == "pending" && c.Forgets == device && c.Subject == subject {
			reply.ID, reply.Status, reply.Expires = c.ID, "pending", c.Expires
			b.unlock()
			return reply
		}
	}
	if at := b.heldAt(stepUpRefused, stepUpPair(stepUpForgetKey, subject)); at != 0 && b.now().UnixMilli()-at < stepUpStands.Milliseconds() {
		b.unlock()
		reply.Status = "refused"
		return reply
	}
	name, key := stepUpShownName(b.name(device)), stepUpKeyName(k.PublicKey)[:16]
	if name == "" {
		name = "pairing " + device
	}
	detail := []StepUpLine{{Label: "Device", Text: name}, {Label: "Pairing", Text: device}, {Label: "Key", Text: key},
		{Label: "What happens", Text: "It stops approving. Its next key is enrolled as its first, and waits for a fingerprint on another device."},
		{Label: "Why", Text: "jevons stepup forget was run on the Mac."}}
	restore := b.snapshotLocked()
	c, err := b.makeLocked(stepUpForgetKey, subject, "Forget "+name+"'s fingerprint key "+key+" (pairing "+device+")", detail, stepUpMaxTTL, "")
	if err == nil {
		c.Forgets = device
		if err = b.commitLocked(); err != nil {
			restore()
		}
	}
	if err != nil {
		b.unlock()
		reply.Problem = "the forget could not be put up for a fingerprint: " + err.Error()
		return reply
	}
	reply.ID, reply.Status, reply.Expires = c.ID, "pending", c.Expires
	log.Printf("step-up: forgetting device %s's key waits for a fingerprint (step-up %s)", device, stepUpRef(c.ID))
	b.unlock()
	b.notify()
	return reply
}

// pairedDevices is every pairing in the registry, each with its credential.
func (s *Server) pairedDevices() ([]pairedDevice, error) {
	var out []pairedDevice
	err := s.registry.access(false, func(d *devices) error {
		for hash, dev := range d.Paired {
			out = append(out, pairedDevice{Device: dev, Cred: stepUpPairCred(hash)})
		}
		return nil
	})
	return out, err
}

// reviewPairings sets the book against the registry (the book's
// reviewPairings). A registry that cannot be read says nothing of any
// pairing: nothing is asked and nothing dropped until it reads.
func (s *Server) reviewPairings() {
	if s.stepup == nil {
		return
	}
	if paired, err := s.pairedDevices(); err == nil {
		s.stepup.reviewPairings(paired)
	}
}

// gateChat is a device as the service treats it: chat only if this pairing
// has an approval. tokenDigest is the registry's key for it, and asking
// says the device itself made the request. It is never called under the
// registry's lock: the book reads the registry under its own. On an error
// (the approvals cannot be read) it has no chat in what is answered, and
// whoever would take something from it for that must not.
func (s *Server) gateChat(dev Device, tokenDigest string, asking bool) (Device, error) {
	if !dev.Chat || s.stepup == nil {
		return dev, nil
	}
	var err error
	dev.Chat, err = s.stepup.chatTrusted(dev.ID, stepUpPairCred(tokenDigest), asking)
	return dev, err
}

// chatDevices is the paired devices as the service treats them (gateChat):
// what anything that acts on "paired with chat" reads, in place of the
// registry's own list.
func (s *Server) chatDevices() ([]Device, error) {
	hashes := map[string]Device{}
	if err := s.registry.access(false, func(d *devices) error {
		for hash, dev := range d.Paired {
			hashes[hash] = dev
		}
		return nil
	}); err != nil {
		return nil, err
	}
	out := make([]Device, 0, len(hashes))
	for hash, dev := range hashes {
		dev, err := s.gateChat(dev, hash, false)
		if err != nil {
			return nil, err
		}
		out = append(out, dev)
	}
	return out, nil
}
