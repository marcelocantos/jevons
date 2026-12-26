// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	_ "embed"
	"errors"
	"log"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/marcelocantos/jevons/internal/chargeplan"
	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

//go:embed carhistory.sql
var carHistoryDDL string

// carHistory writes down every value the cars send. The feed's own
// databases keep only the latest of each field, at both ends, so what is
// not written down here is gone (the owner, 2026-12-25: "record every data
// point that's available. We can figure out later what to do with it").
//
// It takes the replica's changes, not its state after a round, because one
// reply can carry several values of a field. A nil carHistory records
// nothing.
type carHistory struct {
	db  *sqlpipe.Database
	key carKey
	now func() time.Time
	// health hears when recording starts to fail (the error) and when it
	// works again (nil).
	health  func(error)
	failing bool
	// The feed's rows as of the last change taken, by primary key: an
	// update carries only the columns that changed. Nil until seeded.
	signals  map[int64]carSignal
	vehicles map[int64]carSeen
	// mu holds db, which the planner also reads (carplan.go).
	mu sync.Mutex
	// read is the newest row of the feed's "reading" log written down, so
	// a new round reads only what is new; reading is the newest taken by a
	// round not yet written.
	read, reading int64
	// wrote hears that values the planner uses were written; caughtUp that
	// they came from reading the whole feed, so past days may have changed.
	wrote func(caughtUp bool)
}

type carSignal struct {
	vin, field, kind, value string
	at                      int64
}

type carSeen struct {
	vin                      string
	connected, changed, seen int64
}

type carReading struct {
	vin, field, kind, value string
	at                      int64
}

func openCarHistory(path string, key carKey) (*carHistory, error) {
	db, err := openServiceDB(path, carHistoryDDL)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &carHistory{db: db, key: key, now: time.Now}, nil
}

func (h *carHistory) close() {
	if h != nil {
		_ = h.db.Close()
	}
}

// restart forgets the feed's rows: the next take reads them afresh. Called
// when a round starts over.
func (h *carHistory) restart() {
	if h != nil {
		h.signals, h.vehicles = nil, nil
	}
}

// take records one reply's changes to a live replica. The first after a
// restart records what the replica holds instead, which includes them.
func (h *carHistory) take(replica *sqlpipe.Database, changes []sqlpipe.ChangeEvent) {
	if h == nil {
		return
	}
	var readings []carReading
	var err error
	seeded := h.signals == nil
	h.reading = h.read
	if seeded {
		readings, err = h.seed(replica)
	} else if readings, err = h.changed(replica, changes); errors.Is(err, errCarHistoryLost) {
		seeded = true
		readings, err = h.seed(replica)
	}
	if err == nil {
		err = h.write(readings)
	}
	if err != nil {
		h.restart() // what the replica holds then is tried again
	} else {
		h.read = h.reading
		if h.wrote != nil && (seeded || slices.ContainsFunc(readings, func(r carReading) bool { return carPlanFields[r.field] })) {
			h.wrote(seeded)
		}
	}
	if (err != nil) != h.failing {
		h.failing = err != nil
		if err != nil {
			log.Printf("car history: not recording: %v", err)
		} else {
			log.Printf("car history: recording again")
		}
		if h.health != nil {
			h.health(err)
		}
	}
}

func (h *carHistory) write(readings []carReading) error {
	if len(readings) == 0 {
		return nil
	}
	heard := h.now().UnixMilli()
	h.mu.Lock()
	defer h.mu.Unlock()
	return inTx(h.db, func(tx *sqlpipe.Tx) error {
		for _, r := range readings {
			if err := tx.Exec(`INSERT INTO car_reading (car, field, kind, value, at, heard) VALUES (?, ?, ?, ?, ?, ?)
				ON CONFLICT(car, field, at) DO NOTHING`, h.key.id(r.vin), r.field, r.kind, r.value, r.at, heard); err != nil {
				return err
			}
		}
		return nil
	})
}

// seed reads the whole replica: its rows are what later changes amend.
func (h *carHistory) seed(replica *sqlpipe.Database) ([]carReading, error) {
	signals, vehicles := map[int64]carSignal{}, map[int64]carSeen{}
	var out []carReading
	res, err := replica.Query("SELECT pk, vin, field, kind, value, created_at FROM signal ORDER BY pk")
	if err != nil {
		return nil, err
	}
	for _, r := range res.Rows {
		s := carSignal{text(r[1]), text(r[2]), text(r[3]), text(r[4]), integer(r[5])}
		signals[integer(r[0])] = s
		out = append(out, carReading(s))
	}
	if res, err = replica.Query("SELECT pk, vin, connected, connected_changed_at, seen_at FROM vehicle ORDER BY pk"); err != nil {
		return nil, err
	}
	for _, r := range res.Rows {
		v := carSeen{text(r[1]), integer(r[2]), integer(r[3]), integer(r[4])}
		vehicles[integer(r[0])] = v
		out = append(out, v.connection(), v.sighting())
	}
	// The relay's log of every value, where it keeps one: what came while
	// this Mac was away, which the latest values above do not hold.
	if res, err = replica.Query("SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'reading'"); err != nil {
		return nil, err
	} else if len(res.Rows) == 1 {
		if res, err = replica.Query("SELECT max(pk) FROM reading"); err != nil {
			return nil, err
		}
		after := h.read
		if len(res.Rows) == 1 && integer(res.Rows[0][0]) < after {
			after = 0 // the relay's log started again
		}
		if res, err = replica.Query("SELECT pk, vin, field, kind, value, created_at FROM reading WHERE pk > ? ORDER BY pk", after); err != nil {
			return nil, err
		}
		h.reading = after
		for _, r := range res.Rows {
			h.reading = integer(r[0])
			out = append(out, carReading{text(r[1]), text(r[2]), text(r[3]), text(r[4]), integer(r[5])})
		}
	}
	h.signals, h.vehicles = signals, vehicles
	return out, nil
}

func (v carSeen) connection() carReading {
	return carReading{v.vin, "vehicle.connected", "bool", strconv.FormatBool(v.connected != 0), v.changed}
}

func (v carSeen) sighting() carReading {
	return carReading{v.vin, "vehicle.seen", "bool", "true", v.seen}
}

// errCarHistoryLost says a change does not fit the rows held, so they are
// read again.
var errCarHistoryLost = errors.New("a change to a row the history does not hold")

// changed is what the changes say, in the order they were made.
func (h *carHistory) changed(replica *sqlpipe.Database, changes []sqlpipe.ChangeEvent) ([]carReading, error) {
	columns := map[string]map[string]int{}
	var out []carReading
	for _, c := range changes {
		if c.Table != "signal" && c.Table != "vehicle" && c.Table != "reading" {
			continue
		}
		if c.Op == sqlpipe.OpSchema {
			return nil, errCarHistoryLost
		}
		at := columns[c.Table]
		if at == nil {
			res, err := replica.Query("SELECT name FROM pragma_table_info(?)", c.Table)
			if err != nil {
				return nil, err
			}
			at = map[string]int{}
			for i, r := range res.Rows {
				at[text(r[0])] = i
			}
			columns[c.Table] = at
		}
		row := c.NewValues
		if c.Op != sqlpipe.OpInsert {
			row = c.OldValues // the key is only there
		}
		i, ok := at["pk"]
		if !ok || len(row) != len(at) {
			return nil, errCarHistoryLost
		}
		pk := integer(row[i])
		if c.Table == "reading" {
			// The log is only appended to and trimmed from the old end.
			switch c.Op {
			case sqlpipe.OpInsert:
				var r carReading
				for name, to := range map[string]*string{"vin": &r.vin, "field": &r.field, "kind": &r.kind, "value": &r.value} {
					*to = text(c.NewValues[at[name]])
				}
				r.at = integer(c.NewValues[at["created_at"]])
				out = append(out, r)
			case sqlpipe.OpUpdate:
				return nil, errCarHistoryLost
			}
			continue
		}
		if c.Op == sqlpipe.OpDelete {
			if c.Table == "signal" {
				delete(h.signals, pk)
			} else {
				delete(h.vehicles, pk)
			}
			continue
		}
		// A column an update left alone has no value, and none is null.
		str := func(name string, was *string) {
			if v := c.NewValues[at[name]]; v != nil {
				*was = text(v)
			}
		}
		num := func(name string, was *int64) {
			if v := c.NewValues[at[name]]; v != nil {
				*was = integer(v)
			}
		}
		if c.Table == "signal" {
			s, held := h.signals[pk]
			if !held && c.Op != sqlpipe.OpInsert {
				return nil, errCarHistoryLost
			}
			str("vin", &s.vin)
			str("field", &s.field)
			str("kind", &s.kind)
			str("value", &s.value)
			num("created_at", &s.at)
			h.signals[pk] = s
			out = append(out, carReading(s))
			continue
		}
		v, held := h.vehicles[pk]
		if !held && c.Op != sqlpipe.OpInsert {
			return nil, errCarHistoryLost
		}
		was := v
		str("vin", &v.vin)
		num("connected", &v.connected)
		num("connected_changed_at", &v.changed)
		num("seen_at", &v.seen)
		h.vehicles[pk] = v
		if v.connected != was.connected || v.changed != was.changed || !held {
			out = append(out, v.connection())
		}
		if v.seen != was.seen {
			out = append(out, v.sighting())
		}
	}
	return out, nil
}

// carHistoryNotice tells the owner that the cars' history is not being kept
// (err), or takes that back (nil): a day not written down cannot be had
// again.
func (s *Server) carHistoryNotice(err error) {
	n := NoticeChange{Op: "clear", Source: "car", Key: "history"}
	if err != nil {
		n = NoticeChange{Op: "raise", Source: "car", Key: "history", Title: "Car history is not being recorded",
			Body: "The Mac cannot write it down. The service's log says why.", Severity: "warning", Kind: noticeState}
	}
	if err := s.changeNotice(n); err != nil {
		log.Printf("car notice: %v", err)
	}
}

// values is one car's values of the planner's fields, oldest first: those
// since since, after the last of each field before it.
func (h *carHistory) values(car string, since int64) ([]chargeplan.Value, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	fields := slices.Sorted(maps.Keys(carPlanFields))
	var out []chargeplan.Value
	add := func(sql string, args ...any) error {
		res, err := h.db.Query(sql, args...)
		if err != nil {
			return err
		}
		for _, r := range res.Rows {
			out = append(out, chargeplan.Value{Field: text(r[0]), Value: text(r[1]), At: time.UnixMilli(integer(r[2]))})
		}
		return nil
	}
	for _, f := range fields {
		if err := add("SELECT field, value, at FROM car_reading WHERE car = ? AND field = ? AND at < ? ORDER BY at DESC LIMIT 1", car, f, since); err != nil {
			return nil, err
		}
	}
	slices.SortStableFunc(out, func(a, b chargeplan.Value) int { return a.At.Compare(b.At) })
	args := []any{car, since}
	for _, f := range fields {
		args = append(args, f)
	}
	err := add("SELECT field, value, at FROM car_reading WHERE car = ? AND at >= ? AND field IN (?"+
		strings.Repeat(", ?", len(fields)-1)+") ORDER BY at, pk", args...)
	return out, err
}

// sentSince is how many values the cars have sent with a time from since on,
// and when this Mac first wrote anything down.
func (h *carHistory) sentSince(since int64) (n int, first int64, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	// What the receiver says of a car is not a value the car sent.
	res, err := h.db.Query("SELECT count(*), (SELECT min(heard) FROM car_reading) FROM car_reading WHERE at >= ? AND field NOT LIKE 'vehicle.%'", since)
	if err != nil || len(res.Rows) != 1 {
		return 0, 0, err
	}
	return int(integer(res.Rows[0][0])), integer(res.Rows[0][1]), nil
}
