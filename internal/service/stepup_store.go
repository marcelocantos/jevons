// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// The step-up book's facts, as trust.db keeps them (trust.sql). A key's
// public half, a challenge, its decision and its spending are here; the
// secret a requester redeems with is only here as a digest, and no private
// key is anywhere but in its device's secure hardware.

// stepUpDevice is what the book holds of one device: its key, enrolled or
// offered, and what goes with its next.
type stepUpDevice struct {
	ID string
	stepUpKey
	// Ask is the challenge its next key must be made for: the service's own
	// random words, which the key's attestation must carry. A forget makes a
	// new one.
	Ask string
	// Forgotten is when its key was last forgotten, until its next enrolment.
	Forgotten int64
	// Problem is why the key it offers was not taken.
	Problem string
}

// stepUpRefusal is a time that holds something back: when the owner last
// refused an action and subject (refused), or when a card to give a pairing
// chat was last put up (pair_asked), by the digest of the two. The pairing
// itself forgets the latter when chat is turned off (it is dropped), so it is
// kept here, where turning chat off and on cannot reset it.
type stepUpRefusal struct {
	Kind, Pair string
	At         int64
}

const (
	stepUpRefused   = "refused"
	stepUpPairAsked = "pair_asked"
)

// stepUpMeta is what the book holds of no one device.
type stepUpMeta struct {
	// PairingGate is when pairings first came to be asked for an approval
	// (stepup_pairing.go).
	PairingGate int64
	// Approving says a device could approve when the service last looked, and
	// NobodySince when that last went from some device to none: the Mac's word
	// is not taken for stepUpCoolOff after.
	Approving   bool
	NobodySince int64
}

// stepUpFacts is everything the book holds, read and written as it is asked
// for (factSet).
type stepUpFacts struct {
	device    factSet[stepUpDevice]
	challenge factSet[stepUpRecord]
	refusal   factSet[stepUpRefusal]
	warning   factSet[stepUpWarning]
	pairing   factSet[stepUpPairing]
	result    factSet[trustRefusal]
	meta      factSet[stepUpMeta]
}

func newStepUpFacts(store *trustStore) stepUpFacts {
	return stepUpFacts{
		device: factSet[stepUpDevice]{store: store, table: func() factTable[stepUpDevice] {
			t := rowTable("step_up_key", `public_key enrolled_at proof serials platform offered_public_key offered_at offered_proof
				offered_challenge offered_serials offered_attest offered_platform enrol_ask forgotten_at problem`,
				func(d *stepUpDevice) string { return d.ID },
				func(r *sqlpipe.Row) (*stepUpDevice, error) {
					return &stepUpDevice{ID: r.Text(0), stepUpKey: stepUpKey{
						PublicKey: r.Text(1), EnrolledAt: r.Int64(2), Proof: r.Text(3), Serials: r.Text(4), Platform: r.Text(5),
						Offered: r.Text(6), OfferedAt: r.Int64(7), OfferedProof: r.Text(8), Challenge: r.Text(9),
						OfferedSerials: r.Text(10), OfferedAttest: r.Text(11), OfferedPlatform: r.Text(12),
					}, Ask: r.Text(13), Forgotten: r.Int64(14), Problem: r.Text(15)}, nil
				},
				func(d *stepUpDevice) []any {
					return []any{d.PublicKey, d.EnrolledAt, d.Proof, d.Serials, d.Platform, d.Offered, d.OfferedAt, d.OfferedProof,
						d.Challenge, d.OfferedSerials, d.OfferedAttest, d.OfferedPlatform, d.Ask, d.Forgotten, d.Problem}
				})
			t.empty = func(d *stepUpDevice) bool { return *d == stepUpDevice{ID: d.ID} }
			return t
		}()},
		challenge: factSet[stepUpRecord]{store: store, table: func() factTable[stepUpRecord] {
			t := rowTable("step_up_challenge", `action subject summary detail detail_digest challenge_text expires status decided_by
				decided_at signature redeemed redeemed_at claim_hash claimant enrols pairs forgets`,
				func(c *stepUpRecord) string { return c.ID },
				func(r *sqlpipe.Row) (*stepUpRecord, error) {
					c := &stepUpRecord{ID: r.Text(0), Action: r.Text(1), Subject: r.Text(2), Summary: r.Text(3), DetailDigest: r.Text(5),
						Text: r.Text(6), Expires: r.Int64(7), Status: r.Text(8), By: r.Text(9), At: r.Int64(10), Signature: r.Text(11),
						Redeemed: r.Int64(12) != 0, RedeemedAt: r.Int64(13), SecretHash: r.Text(14), Claimant: r.Text(15),
						Enrols: r.Text(16), Pairs: r.Text(17), Forgets: r.Text(18)}
					if detail := r.Text(4); detail != "[]" {
						if err := json.Unmarshal([]byte(detail), &c.Detail); err != nil {
							return nil, fmt.Errorf("the detail of step-up %s: %w", stepUpRef(c.ID), err)
						}
					}
					return c, nil
				},
				func(c *stepUpRecord) []any {
					return []any{c.Action, c.Subject, c.Summary, stepUpDetailText(c.Detail), c.DetailDigest, c.Text, c.Expires, c.Status, c.By,
						c.At, c.Signature, boolInt(c.Redeemed), c.RedeemedAt, c.SecretHash, c.Claimant, c.Enrols, c.Pairs, c.Forgets}
				})
			t.clone = func(c *stepUpRecord) { c.Detail = slices.Clone(c.Detail) }
			return t
		}()},
		refusal: factSet[stepUpRefusal]{store: store, table: rowTable("step_up_refusal", "kind pair_digest at",
			func(f *stepUpRefusal) string { return f.Kind + "/" + f.Pair },
			func(r *sqlpipe.Row) (*stepUpRefusal, error) {
				return &stepUpRefusal{Kind: r.Text(1), Pair: r.Text(2), At: r.Int64(3)}, nil
			},
			func(f *stepUpRefusal) []any { return []any{f.Kind, f.Pair, f.At} })},
		warning: factSet[stepUpWarning]{store: store, table: rowTable("step_up_warning_fact", `device name key_name pairing_digest kind
				after_forget why proof stale_list approved_by at seen_at seen_by`,
			func(w *stepUpWarning) string { return w.ID },
			func(r *sqlpipe.Row) (*stepUpWarning, error) {
				return &stepUpWarning{ID: r.Text(0), Device: r.Text(1), Name: r.Text(2), Key: r.Text(3), Pairing: r.Text(4), Kind: r.Text(5),
					After: r.Int64(6) != 0, Why: r.Text(7), Proof: r.Text(8), StaleList: r.Int64(9), By: r.Text(10), At: r.Int64(11),
					Seen: r.Int64(12), SeenBy: r.Text(13)}, nil
			},
			func(w *stepUpWarning) []any {
				return []any{w.Device, w.Name, w.Key, w.Pairing, w.Kind, boolInt(w.After), w.Why, w.Proof, w.StaleList, w.By, w.At, w.Seen, w.SeenBy}
			})},
		pairing: factSet[stepUpPairing]{store: store, table: rowTable("step_up_pairing", `pair_digest name node state how approved_by at
				challenge_id asked_at knocked_at problem signed_text signature`,
			func(p *stepUpPairing) string { return p.Device },
			func(r *sqlpipe.Row) (*stepUpPairing, error) {
				return &stepUpPairing{Device: r.Text(0), Cred: r.Text(1), Name: r.Text(2), Node: r.Text(3), State: r.Text(4), How: r.Text(5),
					By: r.Text(6), At: r.Int64(7), Challenge: r.Text(8), Asked: r.Int64(9), Knocked: r.Int64(10), Problem: r.Text(11),
					Text: r.Text(12), Signature: r.Text(13)}, nil
			},
			func(p *stepUpPairing) []any {
				return []any{p.Cred, p.Name, p.Node, p.State, p.How, p.By, p.At, p.Challenge, p.Asked, p.Knocked, p.Problem, p.Text, p.Signature}
			})},
		result: factSet[trustRefusal]{store: store, table: trustRefusals("step_up_device_result")},
		meta: factSet[stepUpMeta]{store: store, table: func() factTable[stepUpMeta] {
			t := rowTable("step_up_meta", "pairing_gate approving nobody_since", func(*stepUpMeta) string { return "book" },
				func(r *sqlpipe.Row) (*stepUpMeta, error) {
					return &stepUpMeta{PairingGate: r.Int64(1), Approving: r.Int64(2) != 0, NobodySince: r.Int64(3)}, nil
				},
				func(m *stepUpMeta) []any { return []any{m.PairingGate, boolInt(m.Approving), m.NobodySince} })
			t.empty = func(m *stepUpMeta) bool { return *m == stepUpMeta{} }
			return t
		}()},
	}
}

// each is every kind of fact, for what is done to all of them.
func (f *stepUpFacts) each() []factKeeper {
	return []factKeeper{&f.device, &f.challenge, &f.refusal, &f.warning, &f.pairing, &f.result, &f.meta}
}

// device is what the book holds of a device, to read or to change.
func (b *stepUpBook) device(id string) *stepUpDevice {
	if d := b.facts.device.get(id); d != nil {
		return d
	}
	if id == "" {
		return &stepUpDevice{}
	}
	return b.facts.device.add(&stepUpDevice{ID: id})
}

func (b *stepUpBook) challenge(id string) *stepUpRecord { return b.facts.challenge.get(id) }

// pairing is a pairing as the book holds it, or an empty one; keepPairing
// replaces it.
func (b *stepUpBook) pairing(device string) (stepUpPairing, bool) {
	if p := b.facts.pairing.get(device); p != nil {
		return *p, true
	}
	return stepUpPairing{Device: device}, false
}

func (b *stepUpBook) keepPairing(p stepUpPairing) { b.facts.pairing.add(&p) }

// heldAt is when a refusal of that kind was made, or 0; hold makes one, and
// let ends it.
func (b *stepUpBook) heldAt(kind, pair string) int64 {
	if r := b.facts.refusal.get(kind + "/" + pair); r != nil {
		return r.At
	}
	return 0
}

func (b *stepUpBook) hold(kind, pair string, at int64) {
	b.facts.refusal.add(&stepUpRefusal{Kind: kind, Pair: pair, At: at})
}

func (b *stepUpBook) let(kind, pair string) { b.facts.refusal.drop(kind + "/" + pair) }

// metaLocked is the book's own facts, to read or to change. When they cannot
// be read pairings are asked for an approval: a gate that cannot be read is
// not an open one. (Nothing is written after a read that failed.)
func (b *stepUpBook) metaLocked() *stepUpMeta {
	if m := b.facts.meta.get("book"); m != nil {
		return m
	}
	m := &stepUpMeta{}
	if b.facts.meta.failed() != nil {
		m.PairingGate = 1
	}
	return b.facts.meta.add(m)
}

// takeLegacyStepUp makes the book what a step-up.json from before trust.db
// says, in place of whatever is here: the file is taken when it holds facts,
// and an earlier build wrote those after anything here was written
// (takeLegacy). When there was anything here every pad is warned, until a
// fingerprint dismisses it. A file that is not a book is an error, never an
// empty book.
func (b *stepUpBook) takeLegacyStepUp(path string) error {
	return takeLegacy(path, func(raw []byte) error {
		// All of it is read before any of it is taken.
		var (
			parts                         map[string]json.RawMessage
			keys                          map[string]stepUpKey
			challenges                    map[string]*stepUpRecord
			refused, pairAsked, forgotten map[string]int64
			asks                          map[string]string
			warnings                      []stepUpWarning
			pairings                      map[string]stepUpPairing
			meta                          stepUpMeta
		)
		if err := json.Unmarshal(raw, &parts); err != nil {
			return err
		}
		if err := errors.Join(partOf(parts, "Keys", &keys), partOf(parts, "Challenges", &challenges), partOf(parts, "Refused", &refused),
			partOf(parts, "PairAsked", &pairAsked), partOf(parts, "Forgotten", &forgotten), partOf(parts, "Asks", &asks),
			partOf(parts, "Warnings", &warnings), partOf(parts, "Pairings", &pairings), partOf(parts, "PairingGate", &meta.PairingGate),
			partOf(parts, "Approving", &meta.Approving), partOf(parts, "NobodySince", &meta.NobodySince)); err != nil {
			return err
		}
		if err := b.begin(); err != nil {
			return err
		}
		defer b.unlock()
		f := &b.facts
		// Whoever can write the file can put it there to have this happen, so
		// a book with anything in it is not replaced without a word.
		held := fmt.Sprintf("%d keys, %d pairings, %d requests", len(f.device.all()), len(f.pairing.all()), len(f.challenge.all()))
		replaced := len(f.device.all())+len(f.challenge.all())+len(f.refusal.all())+len(f.warning.all())+len(f.pairing.all()) > 0 || f.meta.get("book") != nil
		dropAll(&f.device)
		dropAll(&f.challenge)
		dropAll(&f.refusal)
		dropAll(&f.warning)
		dropAll(&f.pairing)
		dropAll(&f.result)
		*b.metaLocked() = meta
		for id, k := range keys {
			b.device(id).stepUpKey = k
		}
		for id, ask := range asks {
			b.device(id).Ask = ask
		}
		for id, at := range forgotten {
			b.device(id).Forgotten = at
		}
		for id, c := range challenges {
			if c != nil {
				c.ID = id
				f.challenge.add(c)
			}
		}
		for pair, at := range refused {
			b.hold(stepUpRefused, pair, at)
		}
		for pair, at := range pairAsked {
			b.hold(stepUpPairAsked, pair, at)
		}
		slices.SortStableFunc(warnings, func(a, c stepUpWarning) int { return cmp.Compare(a.At, c.At) })
		for _, w := range warnings {
			f.warning.add(&w)
		}
		for id, p := range pairings {
			p.Device = id
			f.pairing.add(&p)
		}
		if replaced {
			b.warnLocked(stepUpWarning{Kind: stepUpWarnReplaced, Proof: "mac"})
			log.Printf("step-up: a step-up.json from an earlier build replaced the approvals in trust.db (%s) with its own (%d keys, %d pairings, %d requests), and every pad is warned",
				held, len(keys), len(pairings), len(challenges))
		}
		return b.keep()
	})
}

func (b *stepUpBook) close() error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.ownsStore {
		return nil
	}
	return b.store.close()
}
