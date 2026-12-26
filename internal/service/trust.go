// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// trustStore is trust.db (trust.sql), the service's own and never a pad's:
// who approves, what they approved, who has chat, and the outbound Signal
// messages with the people they are for (🎯T1598). The rows are the only
// place any of it is held. A book (stepUpBook, outboundBook) reads what an
// operation needs and writes what it changed (factSet), and keeps none of it
// from one operation to the next.
type trustStore struct {
	mu    sync.Mutex
	path  string // "" is in memory (the lab, tests)
	db    *sqlpipe.Database
	watch *sqlpipe.QueryWatch
	subs  *trustSub
	// refuse, set by a test, is the error every write ends with, and blind
	// says of each read whether it fails.
	refuse error
	blind  func() error
}

type trustSub struct {
	id   sqlpipe.SubscriptionID
	fn   func()
	next *trustSub
}

func openTrustStore(path string) (*trustStore, error) {
	at := path
	if at == "" {
		at = ":memory:"
	}
	db, watch, err := openFactStore(at, trustDDL)
	if err != nil {
		return nil, err
	}
	// A message is recorded as being sent before Signal is handed it, so that
	// record must outlast a power cut. On macOS a plain fsync leaves it in the
	// drive's cache: fullfsync empties that. A commit is the journal ending,
	// and TRUNCATE ends it with a sync of the same kind, where deleting the
	// file does not: a journal that came back would undo the commit.
	for _, pragma := range []string{"PRAGMA synchronous = FULL", "PRAGMA fullfsync = ON", "PRAGMA journal_mode = TRUNCATE"} {
		if err := db.Exec(pragma); err != nil {
			_ = watch.Close()
			_ = db.Close()
			return nil, fmt.Errorf("%s: %w", pragma, err)
		}
	}
	return &trustStore{path: path, db: db, watch: watch}, nil
}

func (t *trustStore) close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.db == nil {
		return nil
	}
	_ = t.watch.Close()
	err := t.db.Close()
	t.db, t.watch, t.subs = nil, nil, nil
	return err
}

// subscribe has fn told each time the rows of query change. It is called with
// a book's lock held, so it only signals.
func (t *trustStore) subscribe(query string, fn func()) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.db == nil {
		return errStoreClosed
	}
	first, err := t.watch.Subscribe(query)
	if err != nil {
		return err
	}
	t.subs = &trustSub{id: first.ID, fn: fn, next: t.subs}
	return nil
}

func (t *trustStore) read(fn func(*sqlpipe.Database) error) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.db == nil {
		return errStoreClosed
	}
	if t.blind != nil {
		if err := t.blind(); err != nil {
			return err
		}
	}
	return fn(t.db)
}

// write runs fn in one transaction, and tells whoever subscribed.
func (t *trustStore) write(fn func(*sqlpipe.Tx) error) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case t.db == nil:
		return errStoreClosed
	case t.refuse != nil:
		return t.refuse
	}
	if err := inTx(t.db, fn); err != nil {
		return err
	}
	changed, err := t.watch.Notify()
	if err != nil {
		// It is written. The books tell the pads of what they change too.
		log.Printf("trust store: %v", err)
	}
	for _, r := range changed {
		for s := t.subs; s != nil; s = s.next {
			if s.id == r.ID {
				s.fn()
			}
		}
	}
	return nil
}

// works says the store takes a write, by making one and taking it back.
func (t *trustStore) works() error {
	return t.write(func(tx *sqlpipe.Tx) error {
		if err := tx.Exec("INSERT INTO service_store (id) VALUES ('works')"); err != nil {
			return err
		}
		return tx.Exec("DELETE FROM service_store WHERE id = 'works'")
	})
}

// made says a store of the service's was once made, and make writes that it
// was. A nil trust knows of none.
func (t *trustStore) made(name string) (made bool, err error) {
	if t == nil {
		return false, nil
	}
	err = t.read(func(db *sqlpipe.Database) error {
		for r := range db.Rows("SELECT 1 FROM service_store WHERE id = ?", name) {
			made = r.Err() == nil
			return r.Err()
		}
		return nil
	})
	return made, err
}

func (t *trustStore) make(name string) error {
	if made, err := t.made(name); t == nil || made || err != nil {
		return err
	}
	return t.write(func(tx *sqlpipe.Tx) error { return tx.Exec("INSERT INTO service_store (id) VALUES (?)", name) })
}

// factTable is how one kind of fact is kept: a row (or a few) under the
// fact's own id.
type factTable[T any] struct {
	// load selects every fact, and key is the column of its id in it.
	load, key string
	scan      func(*sqlpipe.Row) (*T, error)
	id        func(*T) string
	// kept is everything of the fact that is written: two that agree in it
	// are the same.
	kept func(*T) []any
	put  func(*sqlpipe.Tx, *T) error
	drop func(*sqlpipe.Tx, string) error
	// empty says a fact holds nothing and needs no row (nil: none does), and
	// clone copies what a plain copy would share and code changes in place.
	empty func(*T) bool
	clone func(*T)
}

// rowTable is a factTable of one table: id, then columns, which scan reads
// from 1 on and kept gives in order.
func rowTable[T any](table, columns string, id func(*T) string, scan func(*sqlpipe.Row) (*T, error), kept func(*T) []any) factTable[T] {
	names := strings.Fields(columns)
	set := make([]string, 0, len(names))
	for _, name := range names {
		set = append(set, name+" = excluded."+name)
	}
	list := "id, " + strings.Join(names, ", ")
	upsert := "INSERT INTO " + table + " (" + list + ") VALUES (?" + strings.Repeat(", ?", len(names)) + ") ON CONFLICT(id) DO UPDATE SET " + strings.Join(set, ", ")
	return factTable[T]{
		load: "SELECT " + list + " FROM " + table, key: table + ".id", scan: scan, id: id, kept: kept,
		put: func(tx *sqlpipe.Tx, v *T) error {
			return tx.Exec(upsert, append([]any{id(v)}, kept(v)...)...)
		},
		drop: func(tx *sqlpipe.Tx, id string) error { return tx.Exec("DELETE FROM "+table+" WHERE id = ?", id) },
	}
}

// fact is one fact in the hands of the operation that reads it. was is what
// the row holds ("" for none).
type fact[T any] struct {
	id, was string
	v       *T
	dropped bool
	next    *fact[T]
}

// factSet is the facts of one kind an operation has read, changed, made or
// dropped. The operation holds its book's lock throughout: it changes a fact
// through the pointer it is given, the book writes every one that differs
// from its row in one transaction (keepFacts), and at the end of the operation
// none is held any more, so the next reads the rows (factBook). Only facts that
// could not be written outlast it, until they can be: a key that is dropped
// must not approve again because the disk was full.
type factSet[T any] struct {
	table factTable[T]
	store *trustStore
	held  *fact[T]
	// whole says every row has been read.
	whole bool
	// err is a read that failed. Nothing the operation did is then written.
	err error
}

func (s *factSet[T]) find(id string) *fact[T] {
	for f := s.held; f != nil; f = f.next {
		if f.id == id {
			return f
		}
	}
	return nil
}

func (s *factSet[T]) print(v *T) string { return encoded(s.table.kept(v)) }

func (s *factSet[T]) rows(where string, args ...any) *fact[T] {
	var first *fact[T]
	last := &first
	err := s.store.read(func(db *sqlpipe.Database) error {
		for r := range db.Rows(s.table.load+where, args...) {
			if err := r.Err(); err != nil {
				return err
			}
			v, err := s.table.scan(r)
			if err != nil {
				return err
			}
			*last = &fact[T]{id: s.table.id(v), was: s.print(v), v: v}
			last = &(*last).next
		}
		return nil
	})
	if err != nil {
		s.err = err
		return nil
	}
	return first
}

// get is the fact with this id, or nil.
func (s *factSet[T]) get(id string) *T {
	f := s.find(id)
	if f == nil && !s.whole && id != "" {
		if f = s.rows(" WHERE "+s.table.key+" = ?", id); f != nil {
			f.next, s.held = s.held, f
		}
	}
	if f == nil || f.dropped {
		return nil
	}
	return f.v
}

// all is every fact, oldest row first.
func (s *factSet[T]) all() []*T {
	if !s.whole {
		read := s.rows(" ORDER BY " + strings.TrimSuffix(s.table.key, "id") + "pk")
		if s.err != nil {
			return nil
		}
		last := &read
		for *last != nil {
			if f := s.find((*last).id); f != nil {
				// What the operation has already changed stands, in its place.
				g := *f
				g.next = (*last).next
				*last = &g
			}
			last = &(*last).next
		}
		for f := s.held; f != nil; f = f.next {
			if f.was == "" {
				g := *f
				g.next = nil
				*last = &g
				last = &g.next
			}
		}
		s.held, s.whole = read, true
	}
	var out []*T
	for f := s.held; f != nil; f = f.next {
		if !f.dropped {
			out = append(out, f.v)
		}
	}
	return out
}

// add puts a fact in place of any with its id.
func (s *factSet[T]) add(v *T) *T {
	id := s.table.id(v)
	s.get(id)
	if f := s.find(id); f != nil {
		f.v, f.dropped = v, false
		return v
	}
	last := &s.held
	for *last != nil {
		last = &(*last).next
	}
	*last = &fact[T]{id: id, v: v}
	return v
}

func (s *factSet[T]) drop(id string) {
	if s.get(id) != nil {
		s.find(id).dropped = true
	}
}

func dropAll[T any](s *factSet[T]) {
	for _, v := range s.all() {
		s.drop(s.table.id(v))
	}
}

// gone says the fact needs no row.
func (s *factSet[T]) gone(f *fact[T]) bool {
	return f.dropped || s.table.empty != nil && s.table.empty(f.v)
}

func (s *factSet[T]) changed(f *fact[T]) bool {
	if s.gone(f) {
		return f.was != ""
	}
	return f.was != s.print(f.v)
}

func (s *factSet[T]) dirty() bool {
	for f := s.held; f != nil; f = f.next {
		if s.changed(f) {
			return true
		}
	}
	return false
}

func (s *factSet[T]) failed() error { return s.err }

func (s *factSet[T]) flush(tx *sqlpipe.Tx) error {
	for f := s.held; f != nil; f = f.next {
		if !s.changed(f) {
			continue
		}
		write := func() error { return s.table.put(tx, f.v) }
		if s.gone(f) {
			write = func() error { return s.table.drop(tx, f.id) }
		}
		if err := write(); err != nil {
			return err
		}
	}
	return nil
}

// written: the rows are as the facts in hand are.
func (s *factSet[T]) written() {
	for f := s.held; f != nil; f = f.next {
		f.was = ""
		if !s.gone(f) {
			f.was = s.print(f.v)
		}
	}
}

func (s *factSet[T]) release() { s.held, s.whole, s.err = nil, false, nil }

// retain lets go of all but what the rows do not hold yet.
func (s *factSet[T]) retain() {
	last := &s.held
	for f := s.held; f != nil; f = f.next {
		if s.changed(f) {
			*last = f
			last = &f.next
		}
	}
	*last = nil
	s.whole, s.err = false, nil
}

// readAll reads every row there is, so that nothing the operation goes on to
// ask for can fail to be read.
func (s *factSet[T]) readAll() error {
	s.all()
	return s.err
}

// snapshot is the facts in hand as they stand, as a function that puts them
// back. A pointer taken before it is put back is of the facts put aside.
func (s *factSet[T]) snapshot() func() {
	var first *fact[T]
	last := &first
	for f := s.held; f != nil; f = f.next {
		g, v := *f, *f.v
		if s.table.clone != nil {
			s.table.clone(&v)
		}
		g.v, g.next = &v, nil
		*last = &g
		last = &g.next
	}
	whole := s.whole
	return func() { s.held, s.whole = first, whole }
}

// factKeeper is a factSet of any kind.
type factKeeper interface {
	dirty() bool
	failed() error
	flush(*sqlpipe.Tx) error
	written()
	release()
	retain()
	readAll() error
	snapshot() func()
}

// keepFacts writes what an operation changed, all of it or none. After a read
// that failed nothing is written: what was decided was decided without it.
func keepFacts(store *trustStore, sets ...factKeeper) error {
	dirty := false
	for _, s := range sets {
		if err := s.failed(); err != nil {
			return fmt.Errorf("%w: %w", errTrustRead, err)
		}
		dirty = dirty || s.dirty()
	}
	if !dirty {
		return nil
	}
	if err := store.write(func(tx *sqlpipe.Tx) error {
		for _, s := range sets {
			if err := s.flush(tx); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	for _, s := range sets {
		s.written()
	}
	return nil
}

func snapshotFacts(sets ...factKeeper) func() {
	back := make([]func(), 0, len(sets))
	for _, s := range sets {
		back = append(back, s.snapshot())
	}
	return func() {
		for _, f := range back {
			f()
		}
	}
}

var errTrustRead = errors.New("the trust store could not be read")

// factBook is what a book of trust.db's facts is made on: the lock an
// operation holds, and what becomes of the facts it had in hand. A fact is in
// hand only between lock and unlock, but for one that could not be written.
type factBook struct {
	mu        sync.Mutex
	store     *trustStore
	ownsStore bool
	title     string // for the log
	sets      func() []factKeeper
	// version counts the book's changes; a session writes its rows when it
	// holds an older one.
	version int
	// unsaved says facts in hand are not what the rows hold, because a write
	// failed. The next write, or the next sweep, writes them again.
	unsaved bool
	// carried puts back those facts as they were left, for an operation that
	// then cannot read the store: what it decided goes, and they stay.
	carried func()
	// trouble is why the store last could not be read or written, until it
	// has been seen to do both again (mend).
	trouble error
}

// lock begins an operation on the book, and unlock ends it: what it changed
// and has not written is written, and what it read is let go, so the next
// reads the rows as they then stand.
func (b *factBook) lock() {
	b.mu.Lock()
	b.carried = nil
	if b.unsaved {
		b.carried = snapshotFacts(b.sets()...)
	}
}

// begin is lock for an operation that says or decides anything on what is not
// there: it reads the whole book first, so that no read can fail after it. On
// an error the book is not locked and there is nothing to end.
func (b *factBook) begin() error {
	b.lock()
	for _, s := range b.sets() {
		if err := s.readAll(); err != nil {
			b.unlock()
			return fmt.Errorf("%w: %w", errTrustRead, err)
		}
	}
	return nil
}

func (b *factBook) unlock() {
	defer b.mu.Unlock()
	err := b.keep()
	switch {
	case err == nil:
		for _, s := range b.sets() {
			s.release()
		}
	case errors.Is(err, errTrustRead):
		for _, s := range b.sets() {
			s.release()
		}
		if b.carried != nil {
			b.carried()
			for _, s := range b.sets() {
				s.retain()
			}
		}
	default:
		for _, s := range b.sets() {
			s.retain()
		}
	}
	b.unsaved, b.carried = err != nil && b.carried != nil, nil
}

// keep writes what the operation has changed so far (keepFacts). The caller
// holds the lock.
func (b *factBook) keep() error {
	err := keepFacts(b.store, b.sets()...)
	switch {
	case err == nil:
		b.carried = nil
	case !errors.Is(err, errTrustRead):
		// Decided with everything read: it stands though a later read fails.
		b.carried = snapshotFacts(b.sets()...)
	}
	b.unsaved = err != nil && b.carried != nil
	if err != nil {
		if b.trouble == nil {
			log.Printf("%s: not kept: %v", b.title, err)
		}
		b.trouble = err
	}
	return err
}

// snapshot is the facts in hand as they stand, as a function that puts them
// back, at most once.
func (b *factBook) snapshot() func() {
	facts, carried := snapshotFacts(b.sets()...), b.carried
	return func() {
		facts()
		b.carried = carried
	}
}

// unread is why something the operation asked for could not be read, or nil:
// a fact it did not find may then be there, and nothing is to be said or done
// for the want of it.
func (b *factBook) unread() error {
	for _, s := range b.sets() {
		if err := s.failed(); err != nil {
			return fmt.Errorf("%w: %w", errTrustRead, err)
		}
	}
	return nil
}

// mend tries a store that failed again, by reading all of the book and
// writing what is unsaved. It reports whether anything was wrong before, and
// what still is. What the pads show is then written afresh.
func (b *factBook) mend() (was bool, still error) {
	b.mu.Lock()
	was = b.trouble != nil
	b.mu.Unlock()
	if !was {
		return false, nil
	}
	if err := b.begin(); err != nil {
		return true, err
	}
	defer b.unlock()
	if err := errors.Join(b.store.works(), b.keep()); err != nil {
		b.trouble = err
		return true, err
	}
	b.trouble = nil
	b.version++
	log.Printf("%s: trust.db reads and writes again", b.title)
	return true, nil
}

// trustRefusal is why something a device answered was not taken, until it is
// taken or what it was about is gone.
type trustRefusal struct{ ID, Device, Item, Problem string }

func trustRefusals(table string) factTable[trustRefusal] {
	t := rowTable(table, "device item problem", func(r *trustRefusal) string { return r.ID },
		func(r *sqlpipe.Row) (*trustRefusal, error) {
			return &trustRefusal{ID: r.Text(0), Device: r.Text(1), Item: r.Text(2), Problem: r.Text(3)}, nil
		},
		func(r *trustRefusal) []any { return []any{r.Device, r.Item, r.Problem} })
	t.empty = func(r *trustRefusal) bool { return r.Problem == "" }
	return t
}

func trustRefusalOf(s *factSet[trustRefusal], device, item string) string {
	if r := s.get(device + "/" + item); r != nil {
		return r.Problem
	}
	return ""
}

// noteTrustRefusal keeps why ("" is no more), and says whether it is news.
func noteTrustRefusal(s *factSet[trustRefusal], device, item, problem string) bool {
	if trustRefusalOf(s, device, item) == problem {
		return false
	}
	s.add(&trustRefusal{ID: device + "/" + item, Device: device, Item: item, Problem: problem})
	return true
}

// refusalsFor is what device has been told no about, and why.
func refusalsFor(s *factSet[trustRefusal], device string) (told []trustRefusal) {
	for _, r := range s.all() {
		if r.Device == device && r.Problem != "" {
			told = append(told, *r)
		}
	}
	return told
}

// legacyMoved is what a JSON file whose facts trust.db now holds is left as.
// The file is read only while it says anything else: once, or again after an
// earlier build has run and written it. It is not kept as it was, so facts
// that have changed since (a key forgotten, a message sent) cannot come back
// from it, neither here if trust.db is lost nor in an earlier build.
type legacyMoved struct {
	MovedTo string `json:"moved_to"`
}

// takeLegacy hands the file at path to take, once, and marks it as moved.
func takeLegacy(path string, take func([]byte) error) error {
	raw, err := readPrivateFile(path, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var moved legacyMoved
	if err == nil {
		err = json.Unmarshal(raw, &moved)
	}
	if err != nil || moved.MovedTo != "" {
		return err
	}
	if err := take(raw); err != nil {
		return err
	}
	return save(path, legacyMoved{MovedTo: "trust.db"})
}

// partOf reads one part of such a file into out; a file written without that
// part leaves out as it is.
func partOf(parts map[string]json.RawMessage, name string, out any) error {
	raw, ok := parts[name]
	if !ok {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
