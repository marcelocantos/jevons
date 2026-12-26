// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// Presence (docs/design/presence.md): where the owner is, as facts.
//
// A context is a place or a situation the owner can be in: "mac" (at this
// Mac's keyboard), and later "car:<car>", "driving", "home", "work",
// "work_parking". A source says what it sees of one context, as one fact
// of its own: present, away or unknown, since when, how sure, and by what
// signal. Sources never write each other's facts. The resolver
// (resolvePresence) reads every fact of a context and says what the
// context's state is.
//
// The facts are state, in the service's store (factStore, presence.db: the
// tables of presence.sql). Nothing here is an event and nobody is called
// because presence changed: a consumer subscribes to the rows. A topic that
// needs a context ("needs_presence" in the topic file) asks for it as a
// wake_when request, and the hold engine's standing question for that kind
// (holds.go) keeps it asleep while the context's row says away, so the card
// comes back when the owner does and leaves again when they go. The same
// rows are copied to every pad.
//
// Two sources today. This Mac's own input (mac_input) says whether the
// owner is at it: no radio, no network and no position. A phone near the
// Mac says nothing about the owner being at it (its Bluetooth reaches the
// Mac from other rooms and from outside), so no such signal may say
// "present" of the Mac. A phone's connection to one of the owner's cars
// (car_bluetooth, one fact a phone, written by the phone itself: car.luau,
// takePresenceReports) says whether the owner is in a car.
const (
	presencePresent = "present"
	presenceAway    = "away"
	presenceUnknown = "unknown"

	presenceMac    = "mac"
	sourceMacInput = "mac_input"

	// presenceCar is being in one of the owner's cars, and
	// sourceCarBluetooth a phone's Bluetooth connection to one: the kind of
	// a source whose whole name ends with the phone ("car_bluetooth:<id>").
	presenceCar        = "car"
	sourceCarBluetooth = "car_bluetooth"

	// needsPresence is the dependency of a topic on the owner being in a
	// context: the topic file's "needs_presence".
	needsPresence = "needs_presence"
)

// presenceAsserts is, by kind of context (the id up to any colon), the
// kinds of source (the name up to any colon) that may say the owner is in
// it. Any other source's "present" counts for nothing; any source may say
// "away".
var presenceAsserts = map[string][]string{
	presenceMac: {sourceMacInput},
	presenceCar: {sourceCarBluetooth},
}

// padSources is what a pad may report of where the owner is, by kind of
// source: the one context it speaks of. A pad's row of any other source or
// context is not taken, so no pad can say the owner is at the Mac.
var padSources = map[string]string{
	sourceCarBluetooth: presenceCar,
}

type presenceFact struct {
	Context string `json:"context"`
	Source  string `json:"source"`
	State   string `json:"state"`
	// Since is when the state began (ms): for present, the input that
	// showed it; for away, when the source saw it.
	Since      int64   `json:"since"`
	Confidence float64 `json:"confidence"`
	// Signal is what the source saw: for mac_input, "input", "idle",
	// "locked", "display_off" or "unreadable".
	Signal  string `json:"signal"`
	Expires int64  `json:"expires"`
}

// presenceContext is a context's resolved state, and the fact it rests on.
type presenceContext struct {
	Context    string  `json:"context"`
	State      string  `json:"state"`
	Since      int64   `json:"since"`
	Source     string  `json:"source"`
	Confidence float64 `json:"confidence"`
	Expires    int64   `json:"expires"`
}

// presenceKind is the kind of a context or of a source: its name up to any
// colon ("car:tesla" is a car, "car_bluetooth:<phone>" a car's Bluetooth).
func presenceKind(name string) string {
	kind, _, _ := strings.Cut(name, ":")
	return kind
}

// resolvePresence is each context's state, by context. The surest claim
// holds: a "present" from a source that may assert the context, or an
// "away" from any source. Equally sure claims resolve to away, because
// away only keeps a card back, and present may start something. A context
// with claims of neither kind is unknown.
func resolvePresence(facts []presenceFact) []presenceContext {
	best := map[string]presenceContext{}
	for _, f := range facts {
		claim := presenceContext{f.Context, f.State, f.Since, f.Source, f.Confidence, f.Expires}
		switch {
		case f.State == presencePresent && slices.Contains(presenceAsserts[presenceKind(f.Context)], presenceKind(f.Source)):
		case f.State == presenceAway:
		default:
			claim.State, claim.Confidence = presenceUnknown, 0
		}
		was, seen := best[f.Context]
		if !seen || claim.Confidence > was.Confidence ||
			claim.Confidence == was.Confidence && claim.State == presenceAway && was.State != presenceAway {
			best[f.Context] = claim
		}
	}
	out := make([]presenceContext, 0, len(best))
	for _, c := range best {
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b presenceContext) int { return cmp.Compare(a.Context, b.Context) })
	return out
}

// presenceRows is the store's two tables as a consumer last read them.
type presenceRows struct {
	Facts    []presenceFact
	Contexts []presenceContext
}

// signalIdle is a source's signal for an away it only inferred: nothing
// was heard from the owner for a while, and they may still be there. The
// needs_presence question (holds.go) leaves the open card where it is for
// such an away.
const signalIdle = "idle"

// neededPresence is the context a topic needs the owner in, or "".
func neededPresence(topic record) string {
	context, _ := topic[needsPresence].(string)
	return context
}

// factStore is the service's store (presence.db, named for the first
// tables it held): what is true and what follows from it, in sqlpipe. It is
// the one place presence, the cards' wake requests and their holds live. A
// source writes its own rows (put for a presence fact, publishBoard for the
// cards and their requests); everything else is a subscriber of a query
// over the tables (subscribe), told the query's rows as they stand and
// again whenever they change:
//
//   - a source's fact and each context resolved from the facts are written
//     together (changeFacts); the resolver also subscribes to presence_fact,
//     for the facts a store opens with;
//   - the hold engine subscribes each kind's standing question and writes
//     hold and hold_lifted (holds.go);
//   - the topic feed subscribes to what a pad is given, and projects every
//     pad's topics again when any of it changes;
//   - the log subscribes to presence and says each change once.
//
// Nothing calls a consumer because a fact changed: a consumer is only ever
// told rows. A subscriber runs under the store's lock, in the order the
// changes were made, and may write through the handle it is given; it must
// not call the store's own methods, and it must not take the topic feed's
// lock (the feed writes the store while holding its own).
type factStore struct {
	mu    sync.Mutex
	db    *sqlpipe.Database
	watch *sqlpipe.QueryWatch
	subs  map[sqlpipe.SubscriptionID]func(*sqlpipe.Database, []record) error
	// kinds are the kinds of wake condition, by name and by subscription
	// (holds.go). now is the clock a hold's times are read from.
	kinds  []*kindState
	kindOf map[sqlpipe.SubscriptionID]*kindState
	now    func() int64
	// lifted are the holds lifted during the publication under way.
	lifted             []holdKey
	nextPresenceExpiry int64
}

const presenceLease = 3 * time.Minute
const presenceRenew = time.Minute

// openFactStore opens a database of facts at path, which only the owner can
// read, and what watches its rows.
func openFactStore(path, ddl string) (*sqlpipe.Database, *sqlpipe.QueryWatch, error) {
	db, err := openServiceDB(path, ddl)
	if err != nil {
		return nil, nil, err
	}
	if path != ":memory:" {
		if err := os.Chmod(path, 0o600); err != nil {
			_ = db.Close()
			return nil, nil, err
		}
	}
	watch, err := sqlpipe.NewQueryWatch(db)
	if err != nil {
		_ = db.Close()
		return nil, nil, err
	}
	return db, watch, nil
}

// openPresence opens the store at path with the kinds of wake condition
// its hold engine answers; a test passes kinds of its own.
func openPresence(path string, kinds ...wakeKind) (*factStore, error) {
	db, watch, err := openFactStore(path, presenceDDL)
	if err != nil {
		return nil, err
	}
	p := &factStore{db: db, watch: watch, subs: map[sqlpipe.SubscriptionID]func(*sqlpipe.Database, []record) error{},
		kindOf: map[sqlpipe.SubscriptionID]*kindState{}, now: func() int64 { return time.Now().UnixMilli() }}
	if err := p.expirePresence(); err != nil {
		_ = p.close()
		return nil, err
	}
	// The resolver is the first subscriber: each context's state follows
	// from the facts, whoever wrote them.
	if err := p.subscribe(factColumns, resolveInto); err != nil {
		_ = p.close()
		return nil, err
	}
	if err := p.register(kinds); err != nil {
		_ = p.close()
		return nil, err
	}
	return p, nil
}

func (p *factStore) close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.db == nil {
		return nil
	}
	_ = p.watch.Close()
	err := p.db.Close()
	p.db = nil
	return err
}

// rowsOf is a query's result as records, by column name.
func rowsOf(r sqlpipe.QueryResult) []record {
	out := make([]record, 0, len(r.Rows))
	for _, row := range r.Rows {
		rec := make(record, len(r.Columns))
		for i, name := range r.Columns {
			rec[name] = row[i]
		}
		out = append(out, rec)
	}
	return out
}

// subscribe has fn told the rows of query now, and again each time they
// change. An error from fn now fails the subscription; one from a later
// telling is logged, and the next change tells it again.
func (p *factStore) subscribe(query string, fn func(*sqlpipe.Database, []record) error) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.db == nil {
		return errStoreClosed
	}
	first, err := p.watch.Subscribe(query)
	if err != nil {
		return err
	}
	p.subs[first.ID] = fn
	if err := fn(p.db, rowsOf(first)); err != nil {
		return err
	}
	return p.tell()
}

// tell gives every subscriber whose rows changed its rows, until nothing
// more changes: a subscriber's own write (the resolver's, the hold engine's)
// is told on in the next round. The caller holds the lock.
//
// One question that cannot run stops nobody else being told. A kind of wake
// condition whose question fails is set aside with its problem (failKind)
// and the rest go on; any other subscriber's failure is returned once every
// round has run.
func (p *factStore) tell() error {
	var failures []error
	p.retryKinds()
	// The resolver follows the facts, the hold engine the resolver, and
	// everyone else the holds: three rounds, and a kind coming back makes
	// another. More is a subscriber writing what it reads.
	for round := 0; round < 8; round++ {
		results, err := p.watch.Notify()
		if err != nil {
			// The watch could not run at all. If a kind's question is why,
			// it is set aside and the others are told; if not, say so.
			if p.dropBrokenKinds() {
				continue
			}
			return errors.Join(append(failures, err)...)
		}
		if results == nil {
			return errors.Join(failures...)
		}
		// Failures are those of this notification: the watch keeps its last
		// list when it has nothing to say, so it is read only with results.
		for _, f := range p.watch.Failures() {
			if k := p.kindOf[f.ID]; k != nil {
				p.failKind(k, f.Message)
			} else {
				failures = append(failures, fmt.Errorf("store query: %s", f.Message))
			}
		}
		if len(results) == 0 {
			return errors.Join(failures...)
		}
		for _, r := range results {
			if fn := p.subs[r.ID]; fn != nil {
				if err := fn(p.db, rowsOf(r)); err != nil {
					failures = append(failures, err)
				}
			}
		}
	}
	return errors.Join(append(failures, errors.New("store: the subscribers did not settle"))...)
}

// put records a source's observation. Renewing its lease preserves when
// the current state began.
func (p *factStore) put(f presenceFact) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.db == nil {
		return errStoreClosed
	}
	if f.State == presencePresent && f.Expires == 0 {
		f.Expires = p.now() + presenceLease.Milliseconds()
	}
	if f.Expires > 0 && (p.nextPresenceExpiry == 0 || f.Expires < p.nextPresenceExpiry) {
		p.nextPresenceExpiry = f.Expires
	}
	return p.changeFacts(func(tx *sqlpipe.Tx) error {
		return tx.Exec(`INSERT INTO presence_fact (context, source, state, since, confidence, signal, expires) VALUES (?, ?, ?, ?, ?, ?, ?)
 ON CONFLICT(context, source) DO UPDATE SET state=excluded.state, confidence=excluded.confidence, signal=excluded.signal,
 since=CASE WHEN presence_fact.state!=excluded.state OR presence_fact.signal!=excluded.signal THEN excluded.since ELSE presence_fact.since END,
 expires=excluded.expires
 WHERE presence_fact.state!=excluded.state OR presence_fact.signal!=excluded.signal OR presence_fact.expires!=excluded.expires`,
			f.Context, f.Source, f.State, f.Since, f.Confidence, f.Signal, f.Expires)
	})
}

// Expiry is evaluated even while no pad is syncing. Unknown cannot beat
// a fresh away report, and an expired claim cannot reappear after restart.
func (p *factStore) expirePresence() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.db == nil {
		return errStoreClosed
	}
	now := p.now()
	if p.nextPresenceExpiry > now {
		return nil
	}
	if err := p.changeFacts(func(tx *sqlpipe.Tx) error {
		return tx.Exec("UPDATE presence_fact SET state='unknown', confidence=0, signal='expired', expires=0 WHERE state='present' AND expires <= ?", now)
	}); err != nil {
		return err
	}
	rows, err := query(p.db, "SELECT coalesce(min(expires), ?) AS next FROM presence_fact WHERE state='present'", int64(math.MaxInt64))
	if err == nil {
		p.nextPresenceExpiry = rowInt(rows[0], "next")
	}
	return err
}

// changeFacts makes change to the facts and resolves each context from them
// in one transaction, then tells the subscribers. A subscriber is told rows
// as they stand together, so no question that reads both a context and its
// facts (holds.go) is answered with a new fact beside the old state: that
// held a card for an instant and let it go again, and the card then said it
// had come back when it had never left. The caller holds the lock.
func (p *factStore) changeFacts(change func(*sqlpipe.Tx) error) error {
	if err := inTx(p.db, func(tx *sqlpipe.Tx) error {
		if err := change(tx); err != nil {
			return err
		}
		facts, err := query(tx, factColumns)
		if err != nil {
			return err
		}
		return writeContexts(tx, resolvePresence(factsOf(facts)))
	}); err != nil {
		return err
	}
	return p.tell()
}

const factColumns = "SELECT context, source, state, since, confidence, signal, expires FROM presence_fact ORDER BY context, source"
const contextColumns = "SELECT context, state, since, source, confidence, expires FROM presence ORDER BY context"

var errStoreClosed = errors.New("the service's store is closed")

// read is the two presence tables as they stand.
func (p *factStore) read() (presenceRows, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.readPresence()
}

// readPresence is read for a caller that holds the lock.
func (p *factStore) readPresence() (presenceRows, error) {
	if p.db == nil {
		return presenceRows{}, errStoreClosed
	}
	var out presenceRows
	facts, err := p.db.Query(factColumns)
	if err != nil {
		return out, err
	}
	out.Facts = factsOf(rowsOf(facts))
	contexts, err := p.db.Query(contextColumns)
	if err != nil {
		return out, err
	}
	out.Contexts = contextsOf(rowsOf(contexts))
	return out, nil
}

func rowText(r record, key string) string { v, _ := r[key].(string); return v }
func rowInt(r record, key string) int64 {
	switch v := r[key].(type) {
	case int64:
		return v
	case float64:
		return int64(v)
	}
	return 0
}
func rowFloat(r record, key string) float64 {
	switch v := r[key].(type) {
	case float64:
		return v
	case int64:
		return float64(v)
	}
	return 0
}

func factsOf(rows []record) []presenceFact {
	out := make([]presenceFact, 0, len(rows))
	for _, r := range rows {
		out = append(out, presenceFact{rowText(r, "context"), rowText(r, "source"), rowText(r, "state"), rowInt(r, "since"), rowFloat(r, "confidence"), rowText(r, "signal"), rowInt(r, "expires")})
	}
	return out
}

func contextsOf(rows []record) []presenceContext {
	out := make([]presenceContext, 0, len(rows))
	for _, r := range rows {
		out = append(out, presenceContext{rowText(r, "context"), rowText(r, "state"), rowInt(r, "since"), rowText(r, "source"), rowFloat(r, "confidence"), rowInt(r, "expires")})
	}
	return out
}

// resolveInto is the resolver as a subscriber of presence_fact: it writes
// each context's state to presence, and a row only when it differs.
func resolveInto(db *sqlpipe.Database, facts []record) error {
	return inTx(db, func(tx *sqlpipe.Tx) error { return writeContexts(tx, resolvePresence(factsOf(facts))) })
}

func writeContexts(tx *sqlpipe.Tx, contexts []presenceContext) error {
	ids := make([]string, 0, len(contexts))
	for _, c := range contexts {
		ids = append(ids, c.Context)
		if err := tx.Exec(`INSERT INTO presence (context, state, since, source, confidence, expires) VALUES (?, ?, ?, ?, ?, ?)
 ON CONFLICT(context) DO UPDATE SET state=excluded.state, since=excluded.since, source=excluded.source, confidence=excluded.confidence, expires=excluded.expires
 WHERE presence.state!=excluded.state OR presence.since!=excluded.since OR presence.source!=excluded.source OR presence.confidence!=excluded.confidence OR presence.expires!=excluded.expires`,
			c.Context, c.State, c.Since, c.Source, c.Confidence, c.Expires); err != nil {
			return err
		}
	}
	return tx.Exec("DELETE FROM presence WHERE context NOT IN (SELECT value FROM json_each(?))", encoded(ids))
}

// writePresence copies the store's rows into a pad's database, as they are:
// a pad resolves nothing. A row is rewritten only when it differs.
func writePresence(tx *sqlpipe.Tx, rows presenceRows) error {
	keys := make([]string, 0, len(rows.Facts))
	for _, f := range rows.Facts {
		keys = append(keys, f.Context+"|"+f.Source)
		if err := tx.Exec(`INSERT INTO presence_fact (context, source, state, since, confidence, signal, expires) VALUES (?, ?, ?, ?, ?, ?, ?)
 ON CONFLICT(context, source) DO UPDATE SET state=excluded.state, since=excluded.since, confidence=excluded.confidence, signal=excluded.signal, expires=excluded.expires
 WHERE presence_fact.state!=excluded.state OR presence_fact.since!=excluded.since OR presence_fact.confidence!=excluded.confidence OR presence_fact.signal!=excluded.signal OR presence_fact.expires!=excluded.expires`,
			f.Context, f.Source, f.State, f.Since, f.Confidence, f.Signal, f.Expires); err != nil {
			return err
		}
	}
	if err := tx.Exec("DELETE FROM presence_fact WHERE context || '|' || source NOT IN (SELECT value FROM json_each(?))", encoded(keys)); err != nil {
		return err
	}
	return writeContexts(tx, rows.Contexts)
}

// followStore subscribes the topic feed to the store: every pad's topics
// are projected again when anything a pad is given changes (the presence
// rows, the holds and why they lifted, a kind's problem). The feed is told
// by a count alone (storeChanges), which a subscriber may bump without the
// feed's lock; the rows themselves are read from the store at projection
// (factStore.given), where they reach the pads.
func (f *topicFeed) followStore(p *factStore) error {
	f.store = p
	bump := func(*sqlpipe.Database, []record) error {
		f.storeChanges.Add(1)
		return nil
	}
	var failures []error
	for _, query := range []string{
		factColumns,
		contextColumns,
		"SELECT topic, kind, arg, reason, back, since, until, waits_for FROM hold ORDER BY topic, kind, arg",
		"SELECT topic, kind, arg, back, at FROM hold_lifted ORDER BY topic, kind, arg",
		"SELECT kind, problem FROM wake_kind ORDER BY kind",
		terminalCompletionQuery,
	} {
		failures = append(failures, p.subscribe(query, bump))
	}
	return errors.Join(failures...)
}

// logPresence subscribes the log to the store: each context's change of
// state is said once, by a reader of the rows and not by the source. Where
// the owner is, other than at this Mac, is theirs: a context a phone
// reports is not named here, nor its state said.
func logPresence(p *factStore) error {
	said := map[string]string{}
	return p.subscribe("SELECT context, state, since, source FROM presence ORDER BY context", func(_ *sqlpipe.Database, rows []record) error {
		for _, r := range rows {
			context, state := rowText(r, "context"), rowText(r, "state")
			if said[context] == state || context != presenceMac {
				continue
			}
			said[context] = state
			log.Printf("presence: %s is %s since %s (%s)", context, state,
				time.UnixMilli(rowInt(r, "since")).Format("15:04:05"), rowText(r, "source"))
		}
		return nil
	})
}

// MacActivity is what this Mac says of hands on it now.
type MacActivity struct {
	// Idle is the time since the last input from hardware: a key, the
	// trackpad, a mouse. Input a program made up does not count, so an
	// agent driving the screen, or a remote session, is not the owner.
	Idle time.Duration
	// Locked and DisplayOff are read only on a deep probe.
	Locked, DisplayOff bool
}

const (
	// macArriveWithin is how recent the last input must be for an owner
	// who was away to be at the Mac. In practice it is the input of the
	// moment: the probe runs every macPresencePoll.
	macArriveWithin = 2 * time.Minute
	// macLeaveAfter is how long without input, with the screen on and
	// unlocked, before an owner who was at the Mac counts as away. It is
	// longer than macArriveWithin so that reading, thinking or talking at
	// the desk does not put a card away and bring it back (each return
	// buzzes the phone). Locking the screen, or the display going off, is
	// away at once.
	macLeaveAfter = 5 * time.Minute
	// macPresencePoll is how often the Mac is asked (Server.presencePoll
	// is a test's shorter one). While the owner is away only the idle
	// time is read (under a microsecond of CPU); the lock and the display
	// are read only when there has been input, and while the owner is
	// present (about 0.1 ms a read: 0.01 % of a core).
	macPresencePoll = time.Second
)

// macFact is the Mac's fact after one probe, given the fact before it.
func macFact(prev presenceFact, a MacActivity, err error, now time.Time) presenceFact {
	fact := presenceFact{Context: presenceMac, Source: sourceMacInput, Since: now.UnixMilli()}
	within := macArriveWithin
	if prev.State == presencePresent {
		within = macLeaveAfter
	}
	switch {
	case err != nil:
		fact.State, fact.Signal = presenceUnknown, "unreadable"
	case a.Locked:
		fact.State, fact.Signal, fact.Confidence = presenceAway, "locked", 0.95
	case a.DisplayOff:
		fact.State, fact.Signal, fact.Confidence = presenceAway, "display_off", 0.95
	case a.Idle < within:
		fact.State, fact.Signal, fact.Confidence = presencePresent, "input", 0.9
		fact.Since = now.Add(-a.Idle).UnixMilli()
	default:
		fact.State, fact.Signal, fact.Confidence = presenceAway, signalIdle, 0.7
	}
	// An owner already away for being quiet who then locks the screen, or
	// whose display goes off, is known to have gone: the fact says so. It
	// is never the other way: a locked Mac that wakes untouched is no
	// likelier to have its owner at it.
	left := prev.State == presenceAway && prev.Signal == signalIdle && fact.State == presenceAway && fact.Signal != signalIdle
	if fact.State == prev.State && !left {
		return prev
	}
	return fact
}

// UseMacPresence reads probe until ctx ends and writes the Mac's fact of the
// owner being at it to the presence store. probe(false) reads the idle time
// alone; probe(true) also reads the lock and the display. A probe that
// errors makes the fact unknown, which keeps no card back, and its first
// error is logged.
func (s *Server) UseMacPresence(ctx context.Context, probe func(deep bool) (MacActivity, error)) {
	s.watchers.Go(func() {
		tick := time.NewTicker(cmp.Or(s.presencePoll, macPresencePoll))
		defer tick.Stop()
		var prev presenceFact
		if rows, err := s.store.read(); err != nil {
			log.Printf("presence: the store could not be read at start: %v", err)
		} else {
			for _, f := range rows.Facts {
				if f.Context == presenceMac && f.Source == sourceMacInput {
					prev = f
				}
			}
		}
		failed := false
		for {
			a, err := probe(false)
			// An owner who is known to have gone and has touched nothing
			// is still away: nothing else needs reading. One who only went
			// quiet may yet lock the screen, or the display may go off,
			// with no input at all (Touch ID, the lid, the display's timer).
			if err != nil || prev.State != presenceAway || prev.Signal == signalIdle || a.Idle < macArriveWithin {
				if err == nil {
					a, err = probe(true)
				}
				if err != nil && !failed {
					log.Printf("presence: this Mac's input cannot be read, so no card waits for the owner to be at it: %v", err)
				}
				failed = err != nil
				now := time.Now()
				next := macFact(prev, a, err, now)
				if next.State == presencePresent && next.Expires <= now.Add(presenceLease-presenceRenew).UnixMilli() {
					next.Expires = now.Add(presenceLease).UnixMilli()
				}
				if next != prev {
					if err := s.store.put(next); err != nil {
						faultOnce(&s.presenceFailed, "presence: the Mac's fact could not be written: %v", err)
					} else {
						faultCleared(&s.presenceFailed, "presence: the Mac's fact is written again")
						prev = next
					}
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	})
}

// PresenceCommand asks whether the owner is in a context. Only "mac" is
// answered: it is what any program on this Mac could read for itself.
// Where else the owner is (a car, home, work) is told to no program.
type PresenceCommand struct {
	Context string `json:",omitempty"`
}

// PresenceReading is the answer: State is present, away or unknown, Since
// when (ms; for present, the input that showed it), and Signal what the
// source saw (presenceFact.Signal).
type PresenceReading struct {
	Context string `json:"context"`
	State   string `json:"state"`
	Since   int64  `json:"since"`
	Signal  string `json:"signal"`
}

var errPresenceContext = errors.New(`only "mac" can be asked about: where else the owner is, is told to no program`)

func (s *Server) presenceReading(c PresenceCommand) (PresenceReading, error) {
	context := cmp.Or(c.Context, presenceMac)
	if context != presenceMac {
		return PresenceReading{}, errPresenceContext
	}
	out := PresenceReading{Context: context, State: presenceUnknown}
	rows, err := s.store.read()
	if err != nil {
		return out, err
	}
	for _, r := range rows.Contexts {
		if r.Context != context {
			continue
		}
		out.State, out.Since = r.State, r.Since
		for _, f := range rows.Facts {
			if f.Context == r.Context && f.Source == r.Source {
				out.Signal = f.Signal
			}
		}
	}
	return out, nil
}

// Presence asks the service running at root whether the owner is at the Mac.
func Presence(root string, c PresenceCommand) (PresenceReading, error) {
	var reply struct {
		Presence *PresenceReading `json:"presence"`
		Error    string           `json:"error"`
	}
	if err := localRequest(root, struct{ Presence PresenceCommand }{c}, &reply); err != nil {
		return PresenceReading{}, err
	}
	if reply.Presence == nil {
		return PresenceReading{}, errors.New(reply.Error)
	}
	return *reply.Presence, nil
}

// takePresenceReports reads what this pad says of where the owner is (its
// device table presence_report, written by the pad itself: car.luau) into
// the service's store, as facts of that pad's own: the source's name ends
// with the device, so two phones never write one row, and the resolver
// reads them together (a phone connected to a car outweighs another that is
// not). Only what a pad may speak of is taken (padSources). The caller
// holds l.mu.
//
// A phone's positive claim stands only until its lease expires, even if
// the device disconnects and never writes another observation.
//
// Only a device database that cannot be read is an error here. A store
// that will not take a fact is logged and passed over: presence never
// stops a pad's messages being taken.
func (l *session) takePresenceReports() error {
	if l.feed == nil || l.feed.store == nil || l.user == nil || l.device == nil ||
		!l.hasDeviceColumns("presence_report", "context", "source", "state", "since", "confidence", "signal") {
		return nil
	}
	now := time.Now()
	query := "SELECT context, source, state, since, confidence, signal, 0 FROM presence_report ORDER BY context, source"
	if l.hasDeviceColumns("presence_report", "expires") {
		query = "SELECT context, source, state, since, confidence, signal, expires FROM presence_report ORDER BY context, source"
	}
	for r := range l.device.db.Rows(query) {
		if err := r.Err(); err != nil {
			return err
		}
		f := presenceFact{Context: r.Text(0), Source: r.Text(1), State: r.Text(2), Since: r.Int64(3), Confidence: r.Float64(4), Signal: logCut(r.Text(5))}
		if context, known := padSources[f.Source]; !known || presenceKind(f.Context) != context {
			continue
		}
		switch f.State {
		case presencePresent:
			end := r.Int64(6)
			if end <= now.UnixMilli() || end > now.Add(presenceLease+time.Minute).UnixMilli() {
				f.State, f.Confidence, f.Signal, f.Expires = presenceUnknown, 0, "expired", 0
				break
			}
			f.Expires = min(end, now.Add(presenceLease).UnixMilli())
			f.Confidence = min(max(f.Confidence, 0), 1)
		case presenceAway:
			f.Confidence = min(max(f.Confidence, 0), 1)
		default:
			f.State, f.Confidence = presenceUnknown, 0
		}
		// A time ahead of the clock is the pad's clock running fast: the
		// state is what matters here, and it is dated now.
		if f.Since > now.UnixMilli() {
			f.Since = now.UnixMilli()
		}
		f.Source += ":" + l.user.dev.ID
		// A store that will not take the fact costs the cards that wait for
		// it, and nothing else: the rest of what the pad said (its messages,
		// its taps) is taken all the same.
		if err := l.feed.store.put(f); err != nil {
			faultOnce(&padPresenceFailed, "presence: what a pad says of where the owner is could not be written, so a card that waits for it does not follow: %v", err)
		} else {
			faultCleared(&padPresenceFailed, "presence: what a pad says of where the owner is, is written again")
		}
	}
	return nil
}

// padPresenceFailed is the standing fault of a pad's presence report not
// reaching the store (takePresenceReports).
var padPresenceFailed fault

// forgetDevices deletes the facts the given devices wrote: a phone that is
// no longer paired says nothing of where the owner is. (A fact left behind
// saying "present" would keep every card that waits for that place awake.)
func (p *factStore) forgetDevices(ids ...string) error {
	if len(ids) == 0 {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.db == nil {
		return errStoreClosed
	}
	return p.changeFacts(func(tx *sqlpipe.Tx) error {
		for _, id := range ids {
			if err := tx.Exec("DELETE FROM presence_fact WHERE substr(source, instr(source, ':') + 1) = ? AND instr(source, ':') > 0", id); err != nil {
				return err
			}
		}
		return nil
	})
}
