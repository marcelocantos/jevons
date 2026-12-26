// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"cmp"
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// liftedSaid is how long a card says why it is back (hold_lifted).
const liftedSaid = 24 * time.Hour

// Holds (docs/design/holds.md): waiting is state.
//
// A card that is to stay asleep until something is true asks for it with a
// request, a wake_when row: a kind of condition and an argument ("card
// try-dictate needs_presence mac"). Nobody wakes a card. For each kind there
// is one standing question over the requests and the facts, registered with
// the store by the subsystem that owns the facts, and the engine here turns
// its answer into hold rows: a card is asleep while it has a hold, and the
// hold says why in words. When what a hold waited for has happened the hold
// goes and a hold_lifted row says why the card is back.
//
// Ten kinds are ten standing questions whether there are five cards or five
// thousand. An agent names a kind and its argument (record.cjs) and never
// writes SQL; a pad reads the hold rows and no kind.
//
// It fails towards showing the card. A kind whose question cannot be
// prepared or run holds nothing: its cards stay up and say why (wake_kind's
// problem, shown on the card), and every other kind goes on.

// A wakeKind is one kind of condition a card can wait for.
type wakeKind struct {
	// Name is what a request calls it: the topic file's own word.
	Name string
	// Owner is the subsystem whose facts it reads.
	Owner string
	// Question is the standing question: SQL that follows the engine's own
	// `WITH RECURSIVE request(topic, arg, until) AS (…)`, which is this
	// kind's standing requests and nothing else. It is a SELECT, or more
	// common table expressions (", name AS (…)") and then a SELECT, of one
	// row for each request that holds its card:
	//
	//	topic, arg  the request
	//	reason      what the card waits for, as the owner reads it
	//	back        what to say once it has happened
	//	until       the request's deadline (ms), 0 or NULL for none
	//	waits_for   the other card it waits for, '' for none
	//	void        1 when the request stands but holds nothing, with the
	//	            reason saying why (a circle of cards): the card is
	//	            not held, and not said to be back either
	//
	// A request with no row is not held: what it waited for is so.
	Question string
	// Facts are the queries `jevons why` shows as what answers the
	// question for one request: ?1 is the argument and ?2 the card.
	Facts []string
	// Private says the argument is the owner's own business (where they
	// are, other than at this Mac): the log does not name it, and `jevons
	// why` does not show its facts.
	Private func(arg string) bool
}

var wakeKindName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// requests is the head every question follows. extra is more requests to
// ask the question of, for wouldHold.
func (k wakeKind) requests(extra string) string {
	return "WITH RECURSIVE request(topic, arg, until) AS (SELECT topic, arg, until FROM wake_when WHERE kind = '" + k.Name + "' AND ended = ''" + extra + ") "
}

// standing is the question as the store subscribes to it.
func (k wakeKind) standing() string { return k.requests("") + k.Question }

// wakeKinds are the kinds the service answers. A new kind is a new entry
// here, registered by the subsystem that owns the facts it reads.
var wakeKinds = []wakeKind{needsPresenceKind, untilResolvedKind}

// placeWords is a context in the words a card uses, as SQL over column arg.
const placeWords = `CASE arg WHEN 'mac' THEN 'at the Mac' WHEN 'car' THEN 'in the car' ELSE 'at ' || arg END`

// needsPresenceKind keeps a card asleep while the owner is known to be away
// from the context it needs them in (presence.go). A context nothing
// reports, or one whose source cannot read, is not away and holds nothing.
//
// The card the owner has open is not taken from under them because they
// stopped typing: an away that is only inferred from quiet (the source's
// "idle") holds nothing for it. An away the owner made (the screen locked,
// the display off) takes it too. "Open" is the last card they tapped, on any
// pad, however long ago, so it says nothing of where they are now; and a
// card that stayed while every other one left would look like presence not
// working.
var needsPresenceKind = wakeKind{
	Name:  needsPresence,
	Owner: "presence",
	Question: `, reading AS (
  SELECT r.topic, r.arg, r.until,
         EXISTS (SELECT 1 FROM card c WHERE c.id = r.topic AND c.open = 1)
           AND EXISTS (SELECT 1 FROM presence_fact f WHERE f.context = p.context AND f.source = p.source
                         AND f.state = 'away' AND f.signal = 'idle') AS reading
  FROM request r JOIN presence p ON p.context = r.arg
  WHERE p.state = 'away')
SELECT topic, arg,
       CASE WHEN reading THEN 'nothing: you have this card open and have only gone quiet'
            ELSE 'until you''re ' || ` + placeWords + ` END AS reason,
       'you''re ' || ` + placeWords + ` AS back,
       until, '' AS waits_for, reading AS void
FROM reading`,
	Facts: []string{
		"SELECT context, state, since, source, confidence FROM presence WHERE context = ?1",
		"SELECT context, source, state, signal, since, confidence FROM presence_fact WHERE context = ?1",
		"SELECT id, open FROM card WHERE id = ?2",
	},
	Private: func(arg string) bool { return arg != presenceMac },
}

// untilResolvedKind keeps a card asleep until another card is resolved:
// gone from the board, done, or dismissed by the owner. A circle of cards
// waiting on each other would hide them all for good, so a request that is
// part of one stands and holds nothing; nor does a card wait for itself.
var untilResolvedKind = wakeKind{
	Name:  snoozeUntilResolved,
	Owner: "topics",
	Question: `, waits(topic, arg, until) AS (
  SELECT r.topic, r.arg, r.until FROM request r JOIN card c ON c.id = r.arg
  WHERE c.resolved = 0 AND r.arg <> r.topic),
reach(a, b) AS (
  SELECT topic, arg FROM waits
  UNION
  SELECT reach.a, waits.arg FROM reach JOIN waits ON waits.topic = reach.b),
circled AS (
  SELECT w.topic, w.arg, w.until, c.name,
         EXISTS (SELECT 1 FROM reach WHERE reach.a = w.arg AND reach.b = w.topic) AS circle
  FROM waits w JOIN card c ON c.id = w.arg)
SELECT topic, arg,
       CASE WHEN circle THEN 'nothing: “' || name || '” waits for this card too'
            ELSE 'until “' || name || '” is done' END AS reason,
       '“' || name || '” is done' AS back,
       until, arg AS waits_for, circle AS void
FROM circled`,
	Facts: []string{
		"SELECT id, name, resolved FROM card WHERE id = ?1",
		"SELECT topic, kind, arg, ended FROM wake_when WHERE topic = ?1 AND kind = 'snooze_until_resolved'",
	},
}

// kindState is a registered kind as the store runs it.
type kindState struct {
	wakeKind
	id         sqlpipe.SubscriptionID
	subscribed bool
	problem    string
}

type holdKey struct{ Topic, Kind, Arg string }

// A holdRow is one condition keeping one card asleep (hold.sql).
type holdRow struct {
	Topic    string `json:"topic"`
	Kind     string `json:"kind"`
	Arg      string `json:"arg"`
	Reason   string `json:"reason"`
	Back     string `json:"back"`
	Since    int64  `json:"since"`
	Until    int64  `json:"until"`
	WaitsFor string `json:"waits_for"`
	Asked    int64  `json:"asked"`
}

func (h holdRow) key() holdKey { return holdKey{h.Topic, h.Kind, h.Arg} }

// holds is whether it keeps its card asleep at now: its deadline, if it has
// one, is still ahead. It is the pad's rule (topics.luau, holds.luau).
func (h holdRow) holds(now int64) bool { return h.Until == 0 || h.Until > now }

// A liftedRow is why a card is back (hold_lifted).
type liftedRow struct {
	Topic string `json:"topic"`
	Kind  string `json:"kind"`
	Arg   string `json:"arg"`
	Back  string `json:"back"`
	At    int64  `json:"at"`
	Asked int64  `json:"asked"`
	Kept  bool   `json:"kept"`
}

func (l liftedRow) key() holdKey { return holdKey{l.Topic, l.Kind, l.Arg} }

// A cardFact is a card on the board as the conditions need it (card).
type cardFact struct {
	ID, Name       string
	Resolved, Open bool
	// Acted is when the owner last put the card away or woke it (ms), or
	// 0: why the card came back before that is no longer why it is here.
	Acted int64
}

// A wakeRequest is a card asking to stay asleep while a condition holds
// (wake_when).
type wakeRequest struct {
	Topic string `json:"topic"`
	Kind  string `json:"kind"`
	Arg   string `json:"arg"`
	Asker string `json:"asker"`
	Until int64  `json:"until"`
	Asked int64  `json:"asked"`
	Ended string `json:"ended"`
}

func (r wakeRequest) key() holdKey { return holdKey{r.Topic, r.Kind, r.Arg} }

const holdColumns = "topic, kind, arg, reason, back, since, until, waits_for, asked"

func holdsOf(rows []record) []holdRow {
	out := make([]holdRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, holdRow{rowText(r, "topic"), rowText(r, "kind"), rowText(r, "arg"), rowText(r, "reason"), rowText(r, "back"),
			rowInt(r, "since"), rowInt(r, "until"), rowText(r, "waits_for"), rowInt(r, "asked")})
	}
	return out
}

func liftedOf(rows []record) []liftedRow {
	out := make([]liftedRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, liftedRow{rowText(r, "topic"), rowText(r, "kind"), rowText(r, "arg"), rowText(r, "back"),
			rowInt(r, "at"), rowInt(r, "asked"), rowInt(r, "kept") != 0})
	}
	return out
}

func requestsOf(rows []record) []wakeRequest {
	out := make([]wakeRequest, 0, len(rows))
	for _, r := range rows {
		out = append(out, wakeRequest{rowText(r, "topic"), rowText(r, "kind"), rowText(r, "arg"), rowText(r, "asker"),
			rowInt(r, "until"), rowInt(r, "asked"), rowText(r, "ended")})
	}
	return out
}

// query is a read through the handle or a transaction, as records.
func query(db interface {
	Query(string, ...any) (sqlpipe.QueryResult, error)
}, sql string, args ...any) ([]record, error) {
	r, err := db.Query(sql, args...)
	if err != nil {
		return nil, err
	}
	return rowsOf(r), nil
}

// register makes kinds the kinds the store answers, each written to
// wake_kind and its question subscribed. A kind whose question cannot be
// prepared is still a kind: it has a problem, holds nothing, and is tried
// again whenever the store is next written (retryKinds). Only a kind that
// is not a kind at all (no name, two of a name) is an error. The caller
// holds no lock: the store is not yet shared.
func (p *factStore) register(kinds []wakeKind) error {
	seen := map[string]bool{}
	names := make([]string, 0, len(kinds))
	for _, k := range kinds {
		if !wakeKindName.MatchString(k.Name) || seen[k.Name] || strings.TrimSpace(k.Question) == "" {
			return fmt.Errorf("wake kind %q: a kind has a name of its own in lower-case letters, digits and underscores, and a question", k.Name)
		}
		seen[k.Name] = true
		names = append(names, k.Name)
		p.kinds = append(p.kinds, &kindState{wakeKind: k})
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := inTx(p.db, func(tx *sqlpipe.Tx) error {
		for _, k := range kinds {
			if err := tx.Exec(`INSERT INTO wake_kind (kind, owner, question) VALUES (?, ?, ?)
 ON CONFLICT(kind) DO UPDATE SET owner=excluded.owner, question=excluded.question
 WHERE wake_kind.owner!=excluded.owner OR wake_kind.question!=excluded.question`, k.Name, k.Owner, k.standing()); err != nil {
				return err
			}
		}
		// A kind this build no longer answers holds nothing.
		for _, table := range []string{"wake_kind", "hold"} {
			if err := tx.Exec("DELETE FROM "+table+" WHERE kind NOT IN (SELECT value FROM json_each(?))", encoded(names)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	for _, k := range p.kinds {
		p.subscribeKind(k)
	}
	if err := p.prune(nil); err != nil {
		return err
	}
	return p.tell()
}

// subscribeKind subscribes k's question and takes its first answer. A
// question that cannot be prepared, or whose answer cannot be read, is the
// kind's problem. The caller holds the lock.
func (p *factStore) subscribeKind(k *kindState) {
	first, err := p.watch.Subscribe(k.standing())
	if err != nil {
		p.failKind(k, err.Error())
		return
	}
	k.id, k.subscribed = first.ID, true
	p.kindOf[k.id] = k
	p.subs[k.id] = func(db *sqlpipe.Database, rows []record) error { return p.answered(k, db, rows) }
	if err := p.answered(k, p.db, rowsOf(first)); err != nil {
		log.Printf("holds: %v", err)
	}
}

// retryKinds tries again each kind whose question could not be prepared: the
// table it lacked may be there now. The caller holds the lock.
func (p *factStore) retryKinds() {
	for _, k := range p.kinds {
		if !k.subscribed {
			p.subscribeKind(k)
		}
	}
}

// dropBrokenKinds sets aside every subscribed kind whose question no longer
// runs, and says whether there was one: the watch as a whole refused to
// notify, and with those gone it can tell the others. The caller holds the
// lock.
func (p *factStore) dropBrokenKinds() bool {
	dropped := false
	for _, k := range p.kinds {
		if !k.subscribed {
			continue
		}
		if _, err := p.db.Query(k.standing()); err != nil {
			_ = p.watch.Unsubscribe(k.id)
			delete(p.kindOf, k.id)
			delete(p.subs, k.id)
			k.subscribed = false
			p.failKind(k, err.Error())
			dropped = true
		}
	}
	return dropped
}

// failKind is a kind's question failing to prepare or run: the kind holds
// nothing from now, and its row says why, which every card that asked for
// it shows (given). Its lifted rows stand: they are about what happened. The
// caller holds the lock.
func (p *factStore) failKind(k *kindState, problem string) {
	// The same failure reads the same however it was met (subscribing, a
	// notification, a plain run), so the row is written once.
	problem = cmp.Or(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(problem), "subscription query:")), "its question failed")
	if k.problem == problem {
		return
	}
	if k.problem == "" {
		log.Printf("holds: the %s condition holds nothing, and its cards stay up: %s", k.Name, problem)
	}
	if err := inTx(p.db, func(tx *sqlpipe.Tx) error {
		if err := tx.Exec("UPDATE wake_kind SET problem = ?, problem_since = CASE WHEN problem = '' THEN ? ELSE problem_since END WHERE kind = ?",
			problem, p.now(), k.Name); err != nil {
			return err
		}
		return tx.Exec("DELETE FROM hold WHERE kind = ?", k.Name)
	}); err != nil {
		// Written the next time it fails: the row still says what it said.
		log.Printf("holds: the %s condition's problem could not be written: %v", k.Name, err)
		return
	}
	k.problem = problem
}

// answered is the engine: rows is kind k's question as it now answers, and
// the kind's holds are made to match. A request with a row is held (since
// now, if it was not); a hold whose request still stands and has no row has
// had what it waited for, and is lifted with its own words; a hold whose
// request is gone, ended or void was only withdrawn, and leaves nothing. It
// reads the requests and holds as they stand, so it is right however often
// and in whatever order it is told. The caller holds the lock.
func (p *factStore) answered(k *kindState, db *sqlpipe.Database, rows []record) error {
	for _, column := range []string{"topic", "arg", "reason"} {
		if len(rows) > 0 && rows[0][column] == nil {
			p.failKind(k, "its question does not say "+column)
			return nil
		}
	}
	now := p.now()
	var lifted []liftedRow
	var said []string
	err := inTx(db, func(tx *sqlpipe.Tx) error {
		lifted, said = nil, nil
		standing, err := query(tx, "SELECT topic, arg, asked FROM wake_when WHERE kind = ? AND ended = ''", k.Name)
		if err != nil {
			return err
		}
		asked := map[holdKey]int64{}
		for _, r := range standing {
			asked[holdKey{rowText(r, "topic"), k.Name, rowText(r, "arg")}] = rowInt(r, "asked")
		}
		held, err := query(tx, "SELECT "+holdColumns+" FROM hold WHERE kind = ?", k.Name)
		if err != nil {
			return err
		}
		have := map[holdKey]holdRow{}
		for _, h := range holdsOf(held) {
			have[h.key()] = h
		}
		want, void := map[holdKey]bool{}, map[holdKey]bool{}
		for _, r := range rows {
			h := holdRow{Topic: rowText(r, "topic"), Kind: k.Name, Arg: rowText(r, "arg"), Reason: rowText(r, "reason"), Back: rowText(r, "back"),
				Since: now, Until: rowInt(r, "until"), WaitsFor: rowText(r, "waits_for")}
			at, stands := asked[h.key()]
			if !stands {
				continue
			}
			if rowInt(r, "void") != 0 {
				// It holds nothing, and what it said of the card being back
				// is no longer why the card is here.
				void[h.key()] = true
				if err := tx.Exec("DELETE FROM hold_lifted WHERE topic = ? AND kind = ? AND arg = ?", h.Topic, h.Kind, h.Arg); err != nil {
					return err
				}
				continue
			}
			h.Asked = at
			want[h.key()] = true
			was, holding := have[h.key()]
			if holding {
				h.Since = was.Since
				if h == was {
					continue
				}
			} else {
				said = append(said, fmt.Sprintf("holds: %s is held: %s", logText(h.Topic), p.words(k, h.Arg, h.Reason)))
			}
			if err := tx.Exec(`INSERT INTO hold (`+holdColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
 ON CONFLICT(topic, kind, arg) DO UPDATE SET reason=excluded.reason, back=excluded.back, since=excluded.since,
 until=excluded.until, waits_for=excluded.waits_for, asked=excluded.asked`,
				h.Topic, h.Kind, h.Arg, h.Reason, h.Back, h.Since, h.Until, h.WaitsFor, h.Asked); err != nil {
				return err
			}
			if err := tx.Exec("DELETE FROM hold_lifted WHERE topic = ? AND kind = ? AND arg = ?", h.Topic, h.Kind, h.Arg); err != nil {
				return err
			}
		}
		for key, h := range have {
			if want[key] {
				continue
			}
			if err := tx.Exec("DELETE FROM hold WHERE topic = ? AND kind = ? AND arg = ?", h.Topic, h.Kind, h.Arg); err != nil {
				return err
			}
			if _, stands := asked[key]; !stands || void[key] {
				said = append(said, fmt.Sprintf("holds: %s is no longer held by %s", logText(h.Topic), k.Name))
				continue
			}
			l := liftedRow{Topic: h.Topic, Kind: h.Kind, Arg: h.Arg, Back: h.Back, At: now, Asked: h.Asked}
			if err := tx.Exec(`INSERT INTO hold_lifted (topic, kind, arg, back, at, asked, kept) VALUES (?, ?, ?, ?, ?, ?, 0)
 ON CONFLICT(topic, kind, arg) DO UPDATE SET back=excluded.back, at=excluded.at, asked=excluded.asked, kept=0`,
				l.Topic, l.Kind, l.Arg, l.Back, l.At, l.Asked); err != nil {
				return err
			}
			lifted = append(lifted, l)
			said = append(said, fmt.Sprintf("holds: %s is back: %s", logText(h.Topic), p.words(k, h.Arg, h.Back)))
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("the %s condition's holds could not be written: %w", k.Name, err)
	}
	for _, l := range lifted {
		p.lifted = append(p.lifted, l.key())
	}
	for _, line := range said {
		log.Print(line)
	}
	// It answered: a problem it had is over.
	if k.problem != "" {
		if err := db.Exec("UPDATE wake_kind SET problem = '', problem_since = 0 WHERE kind = ?", k.Name); err != nil {
			return err
		}
		k.problem = ""
		log.Printf("holds: the %s condition is answered again", k.Name)
	}
	return nil
}

// words is a hold's words for the log: the kind alone where the argument is
// the owner's own business.
func (p *factStore) words(k *kindState, arg, words string) string {
	if k.Private != nil && k.Private(arg) {
		return "(" + k.Name + ")"
	}
	return words + " (" + k.Name + " " + logText(arg) + ")"
}

// prune takes away what no request stands behind: a hold whose request is
// gone or ended, and why a card is back once the card or the request has
// gone. A request that went in the same breath as its condition was met
// (met names the holds lifted by the facts this publication brought) was
// met, not withdrawn: its lifted row is kept, and stays with the card. Why
// a card is back is said for a day (liftedSaid), or until the owner next
// puts the card away or wakes it (card.acted; a request of the owner's own
// is as old as that act, and stays): after either the card is here for
// another reason, or simply here. The caller holds the lock.
func (p *factStore) prune(met []holdKey) error {
	return inTx(p.db, func(tx *sqlpipe.Tx) error {
		if err := tx.Exec(`DELETE FROM hold WHERE NOT EXISTS (SELECT 1 FROM wake_when w
 WHERE w.topic = hold.topic AND w.kind = hold.kind AND w.arg = hold.arg AND w.ended = '')`); err != nil {
			return err
		}
		if err := tx.Exec(`DELETE FROM hold_lifted WHERE topic NOT IN (SELECT id FROM card) OR at < ?
 OR EXISTS (SELECT 1 FROM card c WHERE c.id = hold_lifted.topic AND hold_lifted.at < c.acted AND hold_lifted.asked < c.acted)`,
			p.now()-liftedSaid.Milliseconds()); err != nil {
			return err
		}
		orphans, err := query(tx, `SELECT topic, kind, arg FROM hold_lifted WHERE kept = 0 AND NOT EXISTS (SELECT 1 FROM wake_when w
 WHERE w.topic = hold_lifted.topic AND w.kind = hold_lifted.kind AND w.arg = hold_lifted.arg AND w.ended = '')`)
		if err != nil {
			return err
		}
		for _, r := range orphans {
			key := holdKey{rowText(r, "topic"), rowText(r, "kind"), rowText(r, "arg")}
			sql := "DELETE FROM hold_lifted WHERE topic = ? AND kind = ? AND arg = ?"
			if slices.Contains(met, key) {
				sql = "UPDATE hold_lifted SET kept = 1 WHERE topic = ? AND kind = ? AND arg = ?"
			}
			if err := tx.Exec(sql, key.Topic, key.Kind, key.Arg); err != nil {
				return err
			}
		}
		return nil
	})
}

// publishBoard is the topic feed writing its own rows: the cards as they
// stand, and then their requests. Between the two, requests is given every
// lifted hold, so that the feed can forget a request of the owner's that
// has been met before it says what the requests are. A row is written only
// when it differs.
func (p *factStore) publishBoard(cards []cardFact, requests func(lifted []liftedRow) ([]wakeRequest, error)) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.db == nil {
		return errStoreClosed
	}
	p.lifted = nil
	defer func() { p.lifted = nil }()
	ids := make([]string, 0, len(cards))
	if err := inTx(p.db, func(tx *sqlpipe.Tx) error {
		for _, c := range cards {
			ids = append(ids, c.ID)
			if err := tx.Exec(`INSERT INTO card (id, name, resolved, open, acted) VALUES (?, ?, ?, ?, ?)
 ON CONFLICT(id) DO UPDATE SET name=excluded.name, resolved=excluded.resolved, open=excluded.open, acted=excluded.acted
 WHERE card.name!=excluded.name OR card.resolved!=excluded.resolved OR card.open!=excluded.open OR card.acted!=excluded.acted`,
				c.ID, c.Name, bit(c.Resolved), bit(c.Open), c.Acted); err != nil {
				return err
			}
		}
		return tx.Exec("DELETE FROM card WHERE id NOT IN (SELECT value FROM json_each(?))", encoded(ids))
	}); err != nil {
		return err
	}
	// The facts first: a hold they lift is lifted, whatever the requests
	// then say.
	failed := p.tell()
	rows, err := query(p.db, "SELECT topic, kind, arg, back, at, asked, kept FROM hold_lifted ORDER BY topic, kind, arg")
	if err != nil {
		return errors.Join(failed, err)
	}
	wanted, err := requests(liftedOf(rows))
	if err != nil {
		return errors.Join(failed, err)
	}
	if err := inTx(p.db, func(tx *sqlpipe.Tx) error {
		keys := make([]string, 0, len(wanted))
		for _, r := range wanted {
			keys = append(keys, r.Topic+"|"+r.Kind+"|"+r.Arg)
			if err := tx.Exec(`INSERT INTO wake_when (topic, kind, arg, asker, until, asked, ended) VALUES (?, ?, ?, ?, ?, ?, ?)
 ON CONFLICT(topic, kind, arg) DO UPDATE SET asker=excluded.asker, until=excluded.until, asked=excluded.asked, ended=excluded.ended
 WHERE wake_when.asker!=excluded.asker OR wake_when.until!=excluded.until OR wake_when.asked!=excluded.asked OR wake_when.ended!=excluded.ended`,
				r.Topic, r.Kind, r.Arg, r.Asker, r.Until, r.Asked, r.Ended); err != nil {
				return err
			}
		}
		return tx.Exec("DELETE FROM wake_when WHERE topic || '|' || kind || '|' || arg NOT IN (SELECT value FROM json_each(?))", encoded(keys))
	}); err != nil {
		return errors.Join(failed, err)
	}
	met := p.lifted
	failed = errors.Join(failed, p.tell())
	if err := p.prune(met); err != nil {
		return errors.Join(failed, err)
	}
	return errors.Join(failed, p.tell())
}

func bit(b bool) int {
	if b {
		return 1
	}
	return 0
}

// wouldHold is whether a request of kind for topic and arg would hold the
// card as the facts stand, and if not, why not: the kind's own question,
// asked with the request added to those that stand. Nothing is written.
func (p *factStore) wouldHold(kind, topic, arg string) (bool, string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.db == nil {
		return false, "", errStoreClosed
	}
	for _, k := range p.kinds {
		if k.Name != kind {
			continue
		}
		rows, err := query(p.db, k.requests(" UNION SELECT ?1, ?2, 0")+k.Question, topic, arg)
		if err != nil {
			return false, "", err
		}
		for _, r := range rows {
			if rowText(r, "topic") == topic && rowText(r, "arg") == arg {
				return rowInt(r, "void") == 0, rowText(r, "reason"), nil
			}
		}
		return false, "what it would wait for is already so", nil
	}
	return false, "", fmt.Errorf("%q is not a wake condition", kind)
}

// given is what a pad is given of the store: the presence rows, the holds,
// why cards are back, and for each card whose request cannot be answered
// (a kind with a problem, or a kind this service does not have) the words
// its card says.
type given struct {
	presenceRows
	Revision  uint64
	Completed map[string]bool
	Holds     []holdRow
	Lifted    []liftedRow
	Problems  map[string]string
}

// asleep is the cards a hold keeps asleep at now.
func (g given) asleep(now int64) map[string]bool {
	out := map[string]bool{}
	for _, h := range g.Holds {
		if h.holds(now) {
			out[h.Topic] = true
		}
	}
	return out
}

func (p *factStore) given() (given, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.givenLocked()
}

func (p *factStore) givenLocked() (given, error) {
	var out given
	var err error
	if out.presenceRows, err = p.readPresence(); err != nil {
		return out, err
	}
	completed, err := query(p.db, terminalCompletionQuery)
	if err != nil {
		return out, err
	}
	out.Completed = make(map[string]bool, len(completed))
	for _, r := range completed {
		key := terminalBlockKey
		if rowInt(r, "stable") == 1 {
			key = terminalOccurrenceKey
		}
		out.Completed[key(rowText(r, "topic_id"), rowText(r, "part"), int(rowInt(r, "position")), rowText(r, "hash"))] = true
	}
	rows, err := query(p.db, "SELECT "+holdColumns+" FROM hold ORDER BY topic, kind, arg")
	if err != nil {
		return out, err
	}
	out.Holds = holdsOf(rows)
	if rows, err = query(p.db, "SELECT topic, kind, arg, back, at, asked, kept FROM hold_lifted ORDER BY topic, kind, arg"); err != nil {
		return out, err
	}
	out.Lifted = liftedOf(rows)
	if rows, err = query(p.db, `SELECT w.topic, w.kind, k.problem, k.kind AS known FROM wake_when w LEFT JOIN wake_kind k ON k.kind = w.kind
 WHERE w.ended = '' AND (k.kind IS NULL OR k.problem <> '') ORDER BY w.topic, w.kind`); err != nil {
		return out, err
	}
	for _, r := range rows {
		why := "there is no “" + rowText(r, "kind") + "” condition in this build of Jevons"
		if rowText(r, "known") != "" {
			why = "the “" + rowText(r, "kind") + "” check failed (" + rowText(r, "problem") + ")"
		}
		if out.Problems == nil {
			out.Problems = map[string]string{}
		}
		topic := rowText(r, "topic")
		if out.Problems[topic] != "" {
			why = out.Problems[topic] + "; " + why
		}
		out.Problems[topic] = why
	}
	for topic, why := range out.Problems {
		out.Problems[topic] = "This card was to wait for something, and Jevons cannot tell when: " + why + ". It stays here."
	}
	return out, nil
}

// writeHolds copies the store's holds into a pad's database, as they are: a
// pad derives nothing. A row is rewritten only when it differs.
func writeHolds(tx *sqlpipe.Tx, g given) error {
	keys := make([]string, 0, len(g.Holds))
	for _, h := range g.Holds {
		keys = append(keys, h.Topic+"|"+h.Kind+"|"+h.Arg)
		if err := tx.Exec(`INSERT INTO hold (`+holdColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
 ON CONFLICT(topic, kind, arg) DO UPDATE SET reason=excluded.reason, back=excluded.back, since=excluded.since,
 until=excluded.until, waits_for=excluded.waits_for, asked=excluded.asked
 WHERE hold.reason!=excluded.reason OR hold.back!=excluded.back OR hold.since!=excluded.since OR hold.until!=excluded.until
 OR hold.waits_for!=excluded.waits_for OR hold.asked!=excluded.asked`,
			h.Topic, h.Kind, h.Arg, h.Reason, h.Back, h.Since, h.Until, h.WaitsFor, h.Asked); err != nil {
			return err
		}
	}
	if err := tx.Exec("DELETE FROM hold WHERE topic || '|' || kind || '|' || arg NOT IN (SELECT value FROM json_each(?))", encoded(keys)); err != nil {
		return err
	}
	keys = keys[:0]
	for _, l := range g.Lifted {
		keys = append(keys, l.Topic+"|"+l.Kind+"|"+l.Arg)
		if err := tx.Exec(`INSERT INTO hold_lifted (topic, kind, arg, back, at, asked, kept) VALUES (?, ?, ?, ?, ?, ?, ?)
 ON CONFLICT(topic, kind, arg) DO UPDATE SET back=excluded.back, at=excluded.at, asked=excluded.asked, kept=excluded.kept
 WHERE hold_lifted.back!=excluded.back OR hold_lifted.at!=excluded.at OR hold_lifted.asked!=excluded.asked OR hold_lifted.kept!=excluded.kept`,
			l.Topic, l.Kind, l.Arg, l.Back, l.At, l.Asked, bit(l.Kept)); err != nil {
			return err
		}
	}
	return tx.Exec("DELETE FROM hold_lifted WHERE topic || '|' || kind || '|' || arg NOT IN (SELECT value FROM json_each(?))", encoded(keys))
}
