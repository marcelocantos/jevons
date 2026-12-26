// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// The outbound book's facts, as trust.db keeps them (trust.sql): the people,
// the messages with their files, what the owner's fingerprint approved, and
// how each send got on.

// outboundDecision is the owner's fingerprint approval of one send, as it was
// signed: these words of this message to this person as they then were. It is
// written before the send begins and never changed.
type outboundDecision struct {
	// Nonce is the challenge's own, by which the sender takes an approval once.
	Nonce, Message, Contact, Device string
	MessageRev, ContactRev          int
	At, Expires                     int64
	Challenge, Signature, Detail    string
}

// outboundProposed is one proposal that counts towards the hour's and the
// day's most, by its draft.
type outboundProposed struct {
	Draft string
	At    int64
}

// outboundMeta is what the book holds of no one message or person.
type outboundMeta struct {
	// Approvers is what the Signal sender said of which devices approve
	// there, when it was last asked.
	Approvers outboundApprovers
	// OwnKeyChanged is when the sender first refused Note to Self because the
	// owner's own key changed (Unix ms), 0 once it answers for it again: a
	// notice stands meanwhile (ownKeyNotice). OwnKeyAsked is when it was last
	// asked.
	OwnKeyChanged, OwnKeyAsked int64
}

// outboundFacts is everything the book holds, read and written as it is asked
// for (factSet).
type outboundFacts struct {
	contact  factSet[outboundContact]
	draft    factSet[outboundDraft]
	decision factSet[outboundDecision]
	proposed factSet[outboundProposed]
	result   factSet[trustRefusal]
	meta     factSet[outboundMeta]
}

func newOutboundFacts(store *trustStore) outboundFacts {
	return outboundFacts{
		contact: factSet[outboundContact]{store: store, table: outboundContactTable()},
		draft:   factSet[outboundDraft]{store: store, table: outboundDraftTable()},
		decision: factSet[outboundDecision]{store: store, table: rowTable("outbound_decision", `message_id message_rev contact_id contact_rev
				device_id approved_at expires_at challenge_text signature detail_text`,
			func(d *outboundDecision) string { return d.Nonce },
			func(r *sqlpipe.Row) (*outboundDecision, error) {
				return &outboundDecision{Nonce: r.Text(0), Message: r.Text(1), MessageRev: int(r.Int64(2)), Contact: r.Text(3), ContactRev: int(r.Int64(4)),
					Device: r.Text(5), At: r.Int64(6), Expires: r.Int64(7), Challenge: r.Text(8), Signature: r.Text(9), Detail: r.Text(10)}, nil
			},
			func(d *outboundDecision) []any {
				return []any{d.Message, d.MessageRev, d.Contact, d.ContactRev, d.Device, d.At, d.Expires, d.Challenge, d.Signature, d.Detail}
			})},
		proposed: factSet[outboundProposed]{store: store, table: rowTable("outbound_rate", "proposed_at",
			func(p *outboundProposed) string { return p.Draft },
			func(r *sqlpipe.Row) (*outboundProposed, error) {
				return &outboundProposed{Draft: r.Text(0), At: r.Int64(1)}, nil
			},
			func(p *outboundProposed) []any { return []any{p.At} })},
		result: factSet[trustRefusal]{store: store, table: trustRefusals("outbound_device_result")},
		meta:   factSet[outboundMeta]{store: store, table: outboundMetaTable()},
	}
}

func (f *outboundFacts) each() []factKeeper {
	return []factKeeper{&f.contact, &f.draft, &f.decision, &f.proposed, &f.result, &f.meta}
}

// answeredText is the newest answer acted on, by device, as a row holds it.
func answeredText(m map[string]int64) string {
	if len(m) == 0 {
		return "{}"
	}
	return encoded(m)
}

// unanswered reads JSON columns, naming what they are of when one is not.
func unanswered(of string, columns ...any) error {
	for i := 0; i < len(columns); i += 2 {
		if text := columns[i].(string); text != "" && text != "{}" {
			if err := json.Unmarshal([]byte(text), columns[i+1]); err != nil {
				return fmt.Errorf("outbound %s: %w", of, err)
			}
		}
	}
	return nil
}

func outboundContactTable() factTable[outboundContact] {
	t := rowTable("outbound_contact_fact", `channel name given in_contacts known_as number number_end number_given timer_known timer looked_at
			address identity_pub safety_number status problem lines moved_from key_changed alike avatar pinned own at verified_at verified_by answered`,
		func(c *outboundContact) string { return c.ID },
		func(r *sqlpipe.Row) (*outboundContact, error) {
			c := &outboundContact{ID: r.Text(0), Channel: r.Text(1), Name: r.Text(2), Given: r.Text(3), InContacts: r.Int64(4) != 0, KnownAs: r.Text(5),
				Number: r.Text(6), NumberEnd: r.Text(7), NumberGiven: r.Text(8), TimerKnown: r.Int64(9) != 0, Timer: uint32(r.Int64(10)), Looked: r.Int64(11),
				Address: r.Text(12), Identity: r.Text(13), Safety: r.Text(14), Status: r.Text(15), Problem: r.Text(16), Lines: r.Int64(17) != 0,
				Moved: r.Text(18), Changed: r.Int64(19) != 0, Alike: r.Int64(20) != 0, Avatar: slices.Clone(r.Blob(21)), Pinned: r.Int64(22) != 0,
				Own: r.Int64(23) != 0, At: r.Int64(24), VerifiedAt: r.Int64(25), VerifiedBy: r.Text(26), Rev: int(r.Int64(28))}
			return c, unanswered("contact "+c.ID, r.Text(27), &c.Answered)
		},
		func(c *outboundContact) []any {
			return []any{c.Channel, c.Name, c.Given, boolInt(c.InContacts), c.KnownAs, c.Number, c.NumberEnd, c.NumberGiven, boolInt(c.TimerKnown), int64(c.Timer),
				c.Looked, c.Address, c.Identity, c.Safety, c.Status, c.Problem, boolInt(c.Lines), c.Moved, boolInt(c.Changed), boolInt(c.Alike),
				append([]byte{}, c.Avatar...), boolInt(c.Pinned), boolInt(c.Own), c.At, c.VerifiedAt, c.VerifiedBy, answeredText(c.Answered)}
		})
	// rev is the table's own count: it goes up when anything an approval of a
	// message to them rests on is not what it was, whoever changed it.
	t.load = "SELECT " + t.load[len("SELECT "):len(t.load)-len(" FROM outbound_contact_fact")] + ", rev FROM outbound_contact_fact"
	put := t.put
	t.put = func(tx *sqlpipe.Tx, c *outboundContact) error {
		if err := tx.Exec(`UPDATE outbound_contact_fact SET rev = rev + 1 WHERE id = ? AND
			(name, in_contacts, number_end, timer_known, timer, address, identity_pub, safety_number, status, lines, moved_from, key_changed, alike, own)
			IS NOT (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			c.ID, c.Name, boolInt(c.InContacts), c.NumberEnd, boolInt(c.TimerKnown), int64(c.Timer), c.Address, c.Identity, c.Safety, c.Status,
			boolInt(c.Lines), c.Moved, boolInt(c.Changed), boolInt(c.Alike), boolInt(c.Own)); err != nil {
			return err
		}
		return put(tx, c)
	}
	t.clone = func(c *outboundContact) { c.Answered = maps.Clone(c.Answered) }
	return t
}

// outboundDraftTable keeps a message as three rows: what was proposed
// (outbound_proposal), its file by its digest (outbound_attachment, never
// changed once written), and, once the owner has approved a send, how that
// got on (outbound_delivery_fact).
func outboundDraftTable() factTable[outboundDraft] {
	// What a meaning is to the sender leaves out Said (outboundMeaning), which
	// the prompt a waiting message is signed on goes by: it is kept too.
	type kept struct {
		Name, Was string
		Said      bool
	}
	meaning := func(m *outboundMeaning) string {
		if m == nil {
			return ""
		}
		return encoded(kept(*m))
	}
	meant := func(text string, into **outboundMeaning) error {
		var k *kept
		err := unanswered("meaning", text, &k)
		*into = (*outboundMeaning)(k)
		return err
	}
	proposal := func(d *outboundDraft) []any {
		file := ""
		if d.File != nil {
			file = d.File.kept()
		}
		return []any{d.Rev, d.Contact, d.Body, file, d.Note, d.From, d.Asked, d.Request, d.Called, boolInt(d.Picked), meaning(d.Teaches), meaning(d.Taught),
			d.Status, d.Problem, d.Changes, boolInt(d.Edited), d.At, d.SettledAt, answeredText(d.Answered)}
	}
	delivery := func(d *outboundDraft) []any {
		return []any{d.Nonce, d.Expires, d.SentBy, d.Delivery, d.DeliveredAt, boolInt(d.Dismissed), boolInt(d.Checking), d.Earlier}
	}
	row := rowTable("outbound_proposal", `rev contact_id body attachment_digest note proposer asked request_digest called picked teaches taught
			status problem changes edited proposed_at settled_at answered`, func(d *outboundDraft) string { return d.ID }, nil, proposal)
	sent := rowTable("outbound_delivery_fact", "nonce expires_at device_id delivery delivered_at dismissed checking earlier", row.id, nil, delivery)
	return factTable[outboundDraft]{
		key: row.key, id: row.id,
		load: `SELECT outbound_proposal.id, rev, contact_id, body, attachment_digest, note, proposer, asked, request_digest, called, picked, teaches, taught,
				status, problem, changes, edited, proposed_at, settled_at, answered, a.name, a.media_type, a.data,
				coalesce(f.nonce, ''), coalesce(f.expires_at, 0), coalesce(f.device_id, ''), coalesce(f.delivery, ''), coalesce(f.delivered_at, 0),
				coalesce(f.dismissed, 0), coalesce(f.checking, 0), coalesce(f.earlier, '')
			FROM outbound_proposal LEFT JOIN outbound_attachment a ON a.id = attachment_digest
			LEFT JOIN outbound_delivery_fact f ON f.id = outbound_proposal.id`,
		scan: func(r *sqlpipe.Row) (*outboundDraft, error) {
			d := &outboundDraft{ID: r.Text(0), Rev: int(r.Int64(1)), Contact: r.Text(2), Body: r.Text(3), Note: r.Text(5), From: r.Text(6), Asked: r.Text(7),
				Request: r.Text(8), Called: r.Text(9), Picked: r.Int64(10) != 0, Status: r.Text(13), Problem: r.Text(14), Changes: r.Text(15),
				Edited: r.Int64(16) != 0, At: r.Int64(17), SettledAt: r.Int64(18), Nonce: r.Text(23), Expires: r.Int64(24), SentBy: r.Text(25),
				Delivery: r.Text(26), DeliveredAt: r.Int64(27), Dismissed: r.Int64(28) != 0, Checking: r.Int64(29) != 0, Earlier: r.Text(30)}
			if digest := r.Text(4); digest != "" {
				d.File = &outboundFile{Name: r.Text(20), Type: r.Text(21), Data: slices.Clone(r.Blob(22)), digest: digest}
				if d.File.Name == "" {
					// Shown and sent without its file it would be another message.
					return nil, fmt.Errorf("outbound message %s: its file is not in the store", d.ID)
				}
			}
			return d, errors.Join(meant(r.Text(11), &d.Teaches), meant(r.Text(12), &d.Taught), unanswered("message "+d.ID, r.Text(19), &d.Answered))
		},
		kept: func(d *outboundDraft) []any { return append(proposal(d), delivery(d)...) },
		put: func(tx *sqlpipe.Tx, d *outboundDraft) error {
			if d.File != nil {
				if err := tx.Exec("INSERT INTO outbound_attachment (id, name, media_type, data) VALUES (?, ?, ?, ?) ON CONFLICT(id) DO NOTHING",
					d.File.kept(), d.File.Name, d.File.Type, append([]byte{}, d.File.Data...)); err != nil {
					return err
				}
			}
			if err := row.put(tx, d); err != nil {
				return err
			}
			if d.SentBy != "" {
				if err := sent.put(tx, d); err != nil {
					return err
				}
			}
			return dropLooseFiles(tx)
		},
		drop: func(tx *sqlpipe.Tx, id string) error {
			if err := tx.Exec("DELETE FROM outbound_decision WHERE message_id = ?", id); err != nil {
				return err
			}
			if err := sent.drop(tx, id); err != nil {
				return err
			}
			if err := row.drop(tx, id); err != nil {
				return err
			}
			return dropLooseFiles(tx)
		},
		clone: func(d *outboundDraft) { d.Answered = maps.Clone(d.Answered) },
	}
}

// dropLooseFiles drops the files no message has any more.
func dropLooseFiles(tx *sqlpipe.Tx) error {
	return tx.Exec("DELETE FROM outbound_attachment WHERE id NOT IN (SELECT attachment_digest FROM outbound_proposal)")
}

func outboundMetaTable() factTable[outboundMeta] {
	t := rowTable("outbound_meta", `own_key_changed own_key_asked approvers_known approvers_installed approvers_notice approvers_notice_at
			approvers_problem approvers_answered`,
		func(*outboundMeta) string { return "book" },
		func(r *sqlpipe.Row) (*outboundMeta, error) {
			m := &outboundMeta{OwnKeyChanged: r.Int64(1), OwnKeyAsked: r.Int64(2),
				Approvers: outboundApprovers{Known: r.Int64(3) != 0, Notice: r.Text(5), NoticeAt: r.Int64(6), Problem: r.Text(7)}}
			return m, unanswered("approvers", r.Text(4), &m.Approvers.Installed, r.Text(8), &m.Approvers.Answered)
		},
		func(m *outboundMeta) []any {
			a := m.Approvers
			return []any{m.OwnKeyChanged, m.OwnKeyAsked, boolInt(a.Known), encoded(append([]OutboundListed{}, a.Installed...)), a.Notice, a.NoticeAt, a.Problem,
				answeredText(a.Answered)}
		})
	none := encoded(t.kept(&outboundMeta{}))
	t.empty = func(m *outboundMeta) bool { return encoded(t.kept(m)) == none }
	t.clone = func(m *outboundMeta) {
		m.Approvers.Installed, m.Approvers.Answered = slices.Clone(m.Approvers.Installed), maps.Clone(m.Approvers.Answered)
	}
	return t
}

func (b *outboundBook) draft(id string) *outboundDraft     { return b.facts.draft.get(id) }
func (b *outboundBook) contact(id string) *outboundContact { return b.facts.contact.get(id) }

// metaLocked is the book's own facts, to read or to change.
func (b *outboundBook) metaLocked() *outboundMeta {
	if m := b.facts.meta.get("book"); m != nil {
		return m
	}
	return b.facts.meta.add(&outboundMeta{})
}

// takeLegacyOutbound takes what an outbound.json from before trust.db holds
// into the book. Its messages and people replace the ones here of the same id
// and leave the rest: ids are random, so an earlier build that ran since
// (a rollback) made others, and nothing it did not know of is lost. A file
// that is not a book is an error, never an empty book.
func (b *outboundBook) takeLegacyOutbound(path string) error {
	return takeLegacy(path, func(raw []byte) error {
		// All of it is read before any of it is taken.
		var (
			parts    map[string]json.RawMessage
			contacts map[string]*outboundContact
			drafts   map[string]*outboundDraft
			proposed []int64
			meta     outboundMeta
		)
		if err := json.Unmarshal(raw, &parts); err != nil {
			return err
		}
		if err := errors.Join(partOf(parts, "Contacts", &contacts), partOf(parts, "Drafts", &drafts), partOf(parts, "Proposed", &proposed),
			partOf(parts, "Approvers", &meta.Approvers), partOf(parts, "OwnKeyChanged", &meta.OwnKeyChanged), partOf(parts, "OwnKeyAsked", &meta.OwnKeyAsked)); err != nil {
			return err
		}
		if err := b.begin(); err != nil {
			return err
		}
		defer b.unlock()
		if people, messages := len(b.facts.contact.all()), len(b.facts.draft.all()); people+messages > 0 {
			log.Printf("outbound: an outbound.json from an earlier build (%d people, %d messages) is taken into trust.db, which has %d and %d: its own replace the ones of the same id",
				len(contacts), len(drafts), people, messages)
		}
		for id, c := range contacts {
			if c != nil {
				c.ID = id
				b.facts.contact.add(c)
			}
		}
		for id, d := range drafts {
			if d != nil {
				d.ID = id
				d.Checking = d.Nonce != "" && (d.Status == "sending" || d.Status == "unsure")
				b.facts.draft.add(d)
			}
		}
		for i, at := range proposed {
			b.facts.proposed.add(&outboundProposed{Draft: fmt.Sprintf("before-%d-%d", at, i), At: at})
		}
		*b.metaLocked() = meta
		return b.keep()
	})
}

func (b *outboundBook) close() error {
	if b == nil {
		return nil
	}
	b.work.Wait()
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.ownsStore {
		return nil
	}
	return b.store.close()
}
