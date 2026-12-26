// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Outbound's wiring (docs/design/outbound-messages.md): the local requests
// of an agent that proposes a message, and each session's rows. The book
// (outbound.go) holds the drafts; nothing here can send.

// Outbound sends one outbound request to the service whose home is root.
func Outbound(root string, c OutboundCommand) (OutboundReply, error) {
	var raw json.RawMessage
	if err := localRequest(root, struct{ Outbound OutboundCommand }{c}, &raw); err != nil {
		return OutboundReply{}, err
	}
	var reply OutboundReply
	if json.Unmarshal(raw, &reply) != nil || !reply.Outbound {
		return OutboundReply{}, errors.New("the running Jevons service does not know outbound messages (it predates them)")
	}
	if reply.Problem != "" {
		return reply, errors.New(reply.Problem)
	}
	return reply, nil
}

// openOutbound opens the service's book of drafts and verified people on
// trust.db and resumes any pending work. The fingerprint check is step-up's,
// with the keys it enrolled.
func (s *Server) openOutbound(root string) error {
	if err := s.openOutboundOnly(root); err != nil {
		return err
	}
	// What a restart left unsure is asked of the sender, and so is who
	// approves there.
	s.outbound.resume()
	return nil
}

func (s *Server) openOutboundOnly(root string) error {
	if s.trust == nil {
		store, err := openTrustStore(root + string(os.PathSeparator) + "trust.db")
		if err != nil {
			return fmt.Errorf("outbound: %w", err)
		}
		s.trust = store
	}
	book, err := openOutboundBookInStore(s.trust, root+string(os.PathSeparator)+"outbound.json")
	if err != nil {
		return err
	}
	book.send = runOutboundSignal
	s.wireOutbound(book)
	book.names = s.nicknames
	s.outbound = book
	signalOutbound := func() {
		select {
		case s.outboundChanged <- struct{}{}:
		default:
		}
	}
	// Subscribe to outbound fact tables in trust.db so pad projections and the
	// own-key notice follow committed rows directly.
	for _, q := range []string{
		"SELECT id, rev, status, settled_at FROM outbound_proposal ORDER BY id",
		"SELECT id, rev, status FROM outbound_contact_fact ORDER BY id",
		"SELECT id, delivery, dismissed FROM outbound_delivery_fact ORDER BY id",
		"SELECT id, problem FROM outbound_device_result ORDER BY id",
		"SELECT own_key_changed, approvers_known, approvers_notice_at, approvers_problem FROM outbound_meta",
	} {
		if err := s.trust.subscribe(q, signalOutbound); err != nil {
			return fmt.Errorf("outbound subscribe: %w", err)
		}
	}
	return nil
}

// openNicknames subscribes to the nickname rows in owner.db so recognition and
// every connected pad follow the rows directly, including independent writes.
func (s *Server) openNicknames() {
	s.nicknames = &nicknames{facts: s.remembered, now: time.Now}
	if s.remembered == nil {
		return
	}
	var initialized bool
	var telling sync.Mutex
	onRows := func(rows []record) {
		telling.Lock()
		terms := nicknameTermsFromRows(rows)
		s.nicknameTerms.Store(&terms)
		share := initialized
		initialized = true
		telling.Unlock()
		if share {
			// Off the caller's lock: shareRemembered takes each session's lock.
			go s.shareRemembered()
		}
	}
	if err := s.remembered.followNames(onRows); err != nil {
		log.Printf("nicknames: %v", err)
		terms := s.nicknames.terms()
		s.nicknameTerms.Store(&terms)
	}
}

func (s *Server) wireOutbound(book *outboundBook) {
	book.verify = func(device, text, signature, action string, w outboundWords, now time.Time) string {
		return s.stepup.verifyPad(device, text, signature, action, w.Subject, w.Summary, w.Detail, now)
	}
	book.enrolled = func(device string) (bool, error) {
		v := s.stepup.view(device)
		return v.state == "enrolled", v.err
	}
	book.name = s.stepUpName
	book.notice, book.noticeUp = s.changeNotice, s.standingNotice
	book.keyOf = func(device string) (string, error) {
		s.stepup.lock()
		defer s.stepup.unlock()
		if k, signs := s.stepup.signerLocked(device); signs {
			return stepUpKeyName(k.PublicKey), nil
		}
		return "", s.stepup.unread()
	}
	// The devices enrolled to approve in Jevons: the list the Signal sender
	// should hold. It is never what a key is checked against: at the first
	// install the owner compares each key with the one that device's own
	// app shows (host.step_up_show_key), and after it the sender takes a
	// change only on the fingerprint of a device it already holds.
	book.approvers = func() ([]OutboundApprover, error) {
		var out []OutboundApprover
		if err := s.stepup.begin(); err != nil {
			return nil, err
		}
		defer s.stepup.unlock()
		for _, id := range s.stepup.approversLocked("") {
			out = append(out, OutboundApprover{Name: s.stepup.name(id), PublicKey: s.stepup.device(id).PublicKey})
		}
		return out, nil
	}
	s.outboundChanged = make(chan struct{}, 1)
	book.changed = func() {
		select {
		case s.outboundChanged <- struct{}{}:
		default:
		}
	}
}

// watchOutbound retires what is settled and writes the book to the open
// sessions when it changes.
func (s *Server) watchOutbound(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	s.projectOwnKeyNotice()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.outbound.sweep()
		case <-s.outboundChanged:
			s.projectOwnKeyNotice()
			for l := range s.eachOpenSession() {
				if err := l.writeOutbound(); err != nil {
					log.Printf("outbound: %v", err)
				}
			}
		}
	}
}

// projectOwnKeyNotice puts up or takes down the notice that the owner's own
// Signal key changed, as the book has it now.
func (s *Server) projectOwnKeyNotice() {
	const id = "notice:signal/own-key"
	items, err := s.outbound.ownKeyNotice()
	if err != nil {
		return // what stands stands until it can be read (tendTrust)
	}
	s.topics.mu.Lock()
	was, up := s.topics.state.Context[id]
	s.topics.mu.Unlock()
	if up == (items != nil) && (!up || was.Revision == items[id].Revision) {
		return
	}
	if err := s.topics.replaceContext(id, false, items); err != nil {
		log.Printf("outbound: the notice of the changed key: %v", err)
		return
	}
	s.shareTopics()
}

// outboundBook is this session's book: the service's for a paired device
// with chat. The lab has none: it has no route to Signal. What a device is
// shown of it depends on whether it approves (writeOutbound).
func (l *session) outboundBook() *outboundBook {
	if l.user == nil || l.user.service == nil || !l.user.dev.Chat {
		return nil
	}
	return l.user.service.outbound
}

// outboundPerSync is the most answers one sync of a device's facts looks at.
const outboundPerSync = 20

// takeOutbound reads this device's decisions on drafts and people: rows the
// bundle writes, each worth only the signature it carries. The caller holds
// l.mu.
func (l *session) takeOutbound() error {
	book := l.outboundBook()
	if book == nil || l.device == nil {
		return nil
	}
	if l.hasDeviceColumns("outbound_answer", "pk", "id", "rev", "decision", "text", "challenge", "signature", "at") {
		var answers []outboundAnswer
		for r := range l.device.db.Rows("SELECT id, rev, decision, text, challenge, signature, at FROM outbound_answer ORDER BY pk DESC LIMIT ?", outboundPerSync) {
			if err := r.Err(); err != nil {
				return err
			}
			a := outboundAnswer{ID: r.Text(0), Rev: int(r.Int64(1)), Decision: r.Text(2), Text: r.Text(3), Challenge: r.Text(4), Signature: r.Text(5), At: r.Int64(6)}
			if len(a.ID) <= 64 && len(a.Text) <= outboundBodyBytes && len(a.Challenge) <= stepUpMaxText && len(a.Signature) <= 256 {
				answers = append(answers, a)
			}
		}
		device := l.deviceID()
		for _, a := range answers {
			book.answer(device, a)
		}
	}
	return l.writeOutbound()
}

// outboundFileText is a text file's words as the card shows them: all of
// them, since a draft holds no text file that cannot be shown whole. A
// picture is drawn by the host from the signed detail, not from here.
func outboundFileText(f *outboundFile) string {
	if f == nil || !strings.HasPrefix(f.Type, "text/") || len(f.Data) > outboundShownBytes || !utf8.Valid(f.Data) {
		return ""
	}
	return string(f.Data)
}

func outboundListJSON(list []OutboundListed) string {
	if list == nil {
		list = []OutboundListed{}
	}
	raw, _ := json.Marshal(list)
	return string(raw)
}

// writeOutbound writes the book to this pad's chat database when it holds
// an older version: each message that waits with exactly what would be
// sent, each person to verify, the words this device signs for each, and a
// topic for each. **Only a device enrolled to approve is given the rows**:
// who a message is for, what it says, numbers and safety numbers are on no
// device that could not act on them. Any other paired device has the
// topics alone, which say that something waits and name nobody. The caller
// holds l.mu.
func (l *session) writeOutbound() error {
	book := l.outboundBook()
	if book == nil || l.chat == nil || !l.hasTable(l.chat, "outbound_message") {
		return nil
	}
	v := book.view(l.deviceID())
	if v.err != nil || v.version == l.outboundWritten {
		return nil // as writeStepUps: the pad keeps the rows it has
	}
	refused := v.refused
	// The topics name nobody, so every paired device has them.
	topics := outboundTopics(v)
	can := 0
	if v.can {
		can = 1
	} else {
		// Nothing of a message or a person is on this device.
		v.contacts, v.drafts, refused = nil, nil, nil
	}
	hasApprovers := l.hasTable(l.chat, "outbound_approvers")
	if a := v.approvers; a != nil && v.can && hasApprovers {
		detail := ""
		if a.words.Subject != "" {
			detail = stepUpDetailText(a.words.Detail)
		}
		approves := 0
		if a.can {
			approves = 1
		}
		if err := l.chat.db.Exec(`INSERT INTO outbound_approvers (pk, installed, wanted, extra, missing, notice, notice_rev, problem, pending, subject, prompt, detail, detail_digest, can_approve, topic_id)
 VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
 ON CONFLICT(pk) DO UPDATE SET installed = excluded.installed, wanted = excluded.wanted, extra = excluded.extra, missing = excluded.missing, notice = excluded.notice,
   notice_rev = excluded.notice_rev, problem = excluded.problem, pending = excluded.pending, subject = excluded.subject, prompt = excluded.prompt, detail = excluded.detail,
   detail_digest = excluded.detail_digest, can_approve = excluded.can_approve`,
			outboundListJSON(a.installed), outboundListJSON(a.wanted), outboundListJSON(a.extra), outboundListJSON(a.missing), a.notice, a.noticeAt/1000, a.problem, a.pending,
			a.words.Subject, a.words.Summary, detail, stepUpDetailDigest(a.words.Detail), approves, outboundTopicPrefix+outboundApproversID); err != nil {
			return err
		}
	} else if hasApprovers {
		if err := l.chat.db.Exec(`DELETE FROM outbound_approvers`); err != nil {
			return err
		}
	}
	contacts := map[string]outboundContact{}
	ids := make([]string, 0, len(v.contacts))
	for _, c := range v.contacts {
		contacts[c.ID] = c
		ids = append(ids, c.ID)
		// The words this device signs to verify them: only once Signal has
		// said who they are.
		var w outboundWords
		detail := ""
		if c.Identity != "" && c.Status != "known" {
			w = outboundTrustWords(c.Address, c.Name, c.InContacts, c.KnownAs, c.Moved, c.Identity, c.Safety)
			detail = stepUpDetailText(w.Detail)
		}
		inContacts := 0
		if c.InContacts {
			inContacts = 1
		}
		given := c.Given
		if given == c.Name {
			given = ""
		}
		// Their number by the sender's word: the one the request gave when
		// the sender found them by it, else only how it ends.
		number := c.Number
		if number == "" && c.NumberEnd != "" {
			number = "ends in " + c.NumberEnd
		}
		changed, alike := 0, 0
		if c.Status == "known" && c.Changed {
			changed = 1
		}
		if c.Alike {
			alike = 1
		}
		if err := l.chat.db.Exec(`INSERT INTO outbound_contact (id, channel, name, given, in_contacts, known_as, number, number_given, safety_number, status, problem, subject, prompt, detail, detail_digest, can_approve, at, topic_id,
   key_changed, alike, avatar, moved_from)
 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
 ON CONFLICT(id) DO UPDATE SET name = excluded.name, given = excluded.given, in_contacts = excluded.in_contacts, known_as = excluded.known_as, number = excluded.number,
   number_given = excluded.number_given, safety_number = excluded.safety_number,
   status = excluded.status, problem = excluded.problem, subject = excluded.subject, prompt = excluded.prompt, detail = excluded.detail, detail_digest = excluded.detail_digest,
   can_approve = excluded.can_approve, key_changed = excluded.key_changed, alike = excluded.alike, avatar = excluded.avatar,
   moved_from = excluded.moved_from`,
			c.ID, c.Channel, c.Name, given, inContacts, c.KnownAs, number, c.NumberGiven, outboundGroups(c.Safety), c.Status, c.Problem, w.Subject, w.Summary, detail, stepUpDetailDigest(w.Detail), can, c.At,
			outboundTopicPrefix+"contact-"+c.ID, changed, alike, base64.StdEncoding.EncodeToString(c.Avatar), c.Moved); err != nil {
			return err
		}
	}
	if err := l.chat.db.Exec(`DELETE FROM outbound_contact WHERE id NOT IN (SELECT value FROM json_each(?))`, encoded(ids)); err != nil {
		return err
	}
	ids = ids[:0]
	for _, d := range v.drafts {
		ids = append(ids, d.ID)
		c := contacts[d.Contact]
		var w outboundWords
		detail := ""
		// The words this device signs to send it: only to one of their contacts
		// or a person they verified, and not while the owner waits for another draft.
		if c.ready() && d.Status != "changes" {
			w = c.words(&d)
			detail = stepUpDetailText(w.Detail)
		}
		var fileName, fileType, fileText string
		fileSize := 0
		if d.File != nil {
			fileName, fileType, fileSize, fileText = d.File.Name, d.File.Type, len(d.File.Data), outboundFileText(d.File)
		}
		// What approving it teaches, in the words that are signed.
		teaches, moves := "", 0
		if m := d.Teaches; m != nil && !m.Said && c.ready() {
			teaches = m.says(c.Name)
			if m.Was != "" {
				moves = 1
			}
		}
		edited := 0
		if d.Edited {
			edited = 1
		}
		if err := l.chat.db.Exec(`INSERT INTO outbound_message (id, rev, channel, contact, to_name, body, file_name, file_type, file_size, file_text, called, teaches, moves, note, proposer, subject, prompt, detail, detail_digest,
   status, problem, changes, edited, sent_by, can_approve, at, topic_id)
 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
 ON CONFLICT(id) DO UPDATE SET rev = excluded.rev, contact = excluded.contact, to_name = excluded.to_name, body = excluded.body, file_name = excluded.file_name, file_type = excluded.file_type,
   file_size = excluded.file_size, file_text = excluded.file_text, called = excluded.called, teaches = excluded.teaches, moves = excluded.moves, note = excluded.note, proposer = excluded.proposer, subject = excluded.subject, prompt = excluded.prompt, detail = excluded.detail,
   detail_digest = excluded.detail_digest, status = excluded.status, problem = excluded.problem, changes = excluded.changes, edited = excluded.edited, sent_by = excluded.sent_by,
   can_approve = excluded.can_approve`,
			d.ID, d.Rev, "signal", d.Contact, c.Name, d.Body, fileName, fileType, fileSize, fileText, d.called(&c), teaches, moves, d.Note, d.From, w.Subject, w.Summary, detail, stepUpDetailDigest(w.Detail),
			d.Status, d.Problem, d.Changes, edited, d.sentOn, can, d.At, outboundTopicPrefix+d.ID); err != nil {
			return err
		}
	}
	if err := l.chat.db.Exec(`DELETE FROM outbound_message WHERE id NOT IN (SELECT value FROM json_each(?))`, encoded(ids)); err != nil {
		return err
	}
	if l.hasTable(l.chat, "outbound_delivery") {
		ids = ids[:0]
		if v.can {
			for _, g := range v.progress {
				ids = append(ids, g.id)
				watched := 0
				if g.watched {
					watched = 1
				}
				if err := l.chat.db.Exec(`INSERT INTO outbound_delivery (id, state, problem, watched, at) VALUES (?, ?, ?, ?, ?)
 ON CONFLICT(id) DO UPDATE SET state = excluded.state, problem = excluded.problem, watched = excluded.watched, at = excluded.at
 WHERE outbound_delivery.state != excluded.state OR outbound_delivery.problem != excluded.problem OR outbound_delivery.watched != excluded.watched OR outbound_delivery.at != excluded.at`,
					g.id, g.state, g.problem, watched, g.at); err != nil {
					return err
				}
			}
		}
		if err := l.chat.db.Exec(`DELETE FROM outbound_delivery WHERE id NOT IN (SELECT value FROM json_each(?))`, encoded(ids)); err != nil {
			return err
		}
	}
	noted := make([]string, 0, len(refused))
	for _, r := range refused {
		noted = append(noted, r.Item)
		if err := l.chat.db.Exec(`INSERT INTO outbound_result (id, problem) VALUES (?, ?)
 ON CONFLICT(id) DO UPDATE SET problem = excluded.problem WHERE outbound_result.problem != excluded.problem`, r.Item, r.Problem); err != nil {
			return err
		}
	}
	if err := l.chat.db.Exec(`DELETE FROM outbound_result WHERE id NOT IN (SELECT value FROM json_each(?))`, encoded(noted)); err != nil {
		return err
	}
	if l.feed != nil {
		// As for step-up: the topics are replaced only from the book as it
		// is now, so an earlier view does not raise again what has settled.
		book.mu.Lock()
		if book.version != v.version {
			book.mu.Unlock()
			return nil
		}
		err := l.feed.replaceContext(outboundTopicPrefix, true, topics)
		book.mu.Unlock()
		if err != nil {
			return err
		}
		if err := l.projectTopics(); err != nil {
			return err
		}
	}
	l.outboundWritten = v.version
	return nil
}
