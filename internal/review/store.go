// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package review

import (
	"errors"
	"fmt"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// The facts of a review. They are state, not a queue: a run, the verdict on
// each step for each device it names, and where each device's pass stands.
// Every row is keyed by what it is (docs/sqlpipe-model.md): a step by its id
// in the checklist, never by its line or its text. The ticks in the checklist
// file are worked out from these rows (ticks.go); nothing is "sent".
//
// In this slice the conductor is a command beside the service, so the rows
// live in the conductor's own database. They move into the service's
// database with the conductor (ge docs/design/review-mode.md, slice 3).
const schema = `
CREATE TABLE review_run (
    id INTEGER PRIMARY KEY,
    app TEXT NOT NULL,
    checklist TEXT NOT NULL,
    opened_at INTEGER NOT NULL,
    closed_at INTEGER
);
CREATE TABLE review_step (
    run INTEGER NOT NULL,
    step TEXT NOT NULL,
    device TEXT NOT NULL,
    section TEXT NOT NULL DEFAULT '',
    ord INTEGER NOT NULL DEFAULT 0,
    verdict TEXT NOT NULL DEFAULT 'none',
    decided_at INTEGER,
    ticked_by_run INTEGER NOT NULL DEFAULT 0,
    restarts INTEGER NOT NULL DEFAULT 0,
    cue_missing INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (run, step, device)
);
CREATE TABLE review_place (
    run INTEGER NOT NULL,
    device TEXT NOT NULL,
    step TEXT NOT NULL DEFAULT '',
    kind TEXT NOT NULL DEFAULT 'step',
    walking INTEGER NOT NULL DEFAULT 0,
    heard TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (run, device)
);
`

// A step's verdict for one device.
const (
	VerdictNone    = "none"
	VerdictPassed  = "passed"  // reached and left with "next"
	VerdictFinding = "finding" // something was said on it (slice 3)
	VerdictSkipped = "skipped" // "can't do this one now"
	VerdictByHand  = "by-hand" // cannot be done inside a run
)

// Where a pass stands: at a step, at a section's opening words, at a group
// of steps to do by hand, or past its last step.
const (
	KindStep   = "step"
	KindIntro  = "intro"
	KindByHand = "by-hand"
	KindDone   = "done"
)

// Run is one review of one app.
type Run struct {
	ID        int64
	App       string
	Checklist string
	OpenedAt  time.Time
	Closed    bool
}

// StepFact is one row of review_step.
type StepFact struct {
	Step, Device, Verdict string
	Decided               bool // the verdict was given in this run, not read from the file
	TickedByRun           bool
	Restarts              int
}

// Place is one row of review_place.
type Place struct {
	Step    string
	Kind    string
	Walking bool
	// Heard is the section headings (by first step) already spoken, so a
	// section's prose is said once.
	Heard string
}

// Store is the conductor's database.
type Store struct {
	db   *sqlpipe.Database
	path string
}

// OpenStore opens (and migrates) the facts at path.
func OpenStore(path string) (*Store, error) {
	db, err := sqlpipe.OpenDatabase(path, schema)
	if err != nil {
		return nil, fmt.Errorf("review: open %s: %w", path, err)
	}
	return &Store{db: db, path: path}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// OpenRun returns the app's open run, or nil.
func (s *Store) OpenRun(app string) (*Run, error) {
	var out *Run
	var err error
	for row := range s.db.Rows(`SELECT id, app, checklist, opened_at FROM review_run WHERE app = ? AND closed_at IS NULL ORDER BY id DESC LIMIT 1`, app) {
		if err = row.Err(); err != nil {
			break
		}
		out = &Run{ID: row.Int64(0), App: row.Text(1), Checklist: row.Text(2), OpenedAt: time.Unix(row.Int64(3), 0)}
	}
	return out, err
}

// NewRun opens a run. An app has one open run: a second is an error.
func (s *Store) NewRun(app, checklist string, now time.Time) (*Run, error) {
	if open, err := s.OpenRun(app); err != nil {
		return nil, err
	} else if open != nil {
		return nil, fmt.Errorf("review: run %d of %s is still open", open.ID, app)
	}
	if err := s.db.Exec(`INSERT INTO review_run (app, checklist, opened_at) VALUES (?, ?, ?)`, app, checklist, now.Unix()); err != nil {
		return nil, err
	}
	run, err := s.OpenRun(app)
	if err == nil && run == nil {
		err = errors.New("review: the new run cannot be read back")
	}
	return run, err
}

// CloseRun closes a run. Its rows stay: "what did build 19 fail on" has an
// answer.
func (s *Store) CloseRun(id int64, now time.Time) error {
	return s.db.Exec(`UPDATE review_run SET closed_at = ? WHERE id = ? AND closed_at IS NULL`, now.Unix(), id)
}

// Ensure makes sure a step has a row for a device, and keeps its section
// and order current with the file.
func (s *Store) Ensure(run int64, step, device, section string, ord int, verdict string) error {
	if err := s.db.Exec(`INSERT OR IGNORE INTO review_step (run, step, device, section, ord, verdict) VALUES (?, ?, ?, ?, ?, ?)`,
		run, step, device, section, ord, verdict); err != nil {
		return err
	}
	return s.db.Exec(`UPDATE review_step SET section = ?, ord = ? WHERE run = ? AND step = ? AND device = ? AND (section <> ? OR ord <> ?)`,
		section, ord, run, step, device, section, ord)
}

// SetVerdict records a verdict. decided is false for one read from the file
// (a box ticked by hand), true for one the reviewer gave in this run.
func (s *Store) SetVerdict(run int64, step, device, verdict string, decided bool, now time.Time) error {
	if decided {
		return s.db.Exec(`UPDATE review_step SET verdict = ?, decided_at = ? WHERE run = ? AND step = ? AND device = ?`,
			verdict, now.Unix(), run, step, device)
	}
	return s.db.Exec(`UPDATE review_step SET verdict = ?, decided_at = NULL WHERE run = ? AND step = ? AND device = ?`,
		verdict, run, step, device)
}

// SetTicked records whether this run ticked a step's box: it unticks only
// what it ticked.
func (s *Store) SetTicked(run int64, step string, ticked bool) error {
	v := 0
	if ticked {
		v = 1
	}
	return s.db.Exec(`UPDATE review_step SET ticked_by_run = ? WHERE run = ? AND step = ?`, v, run, step)
}

// NoteRestart counts an app restart against the step it happened in.
func (s *Store) NoteRestart(run int64, step, device string) error {
	return s.db.Exec(`UPDATE review_step SET restarts = restarts + 1 WHERE run = ? AND step = ? AND device = ?`, run, step, device)
}

// Steps is every step fact of a run, keyed by step id then device.
func (s *Store) Steps(run int64) (map[string]map[string]StepFact, error) {
	out := map[string]map[string]StepFact{}
	var err error
	for row := range s.db.Rows(`SELECT step, device, verdict, decided_at IS NOT NULL, ticked_by_run, restarts FROM review_step WHERE run = ?`, run) {
		if err = row.Err(); err != nil {
			break
		}
		f := StepFact{Step: row.Text(0), Device: row.Text(1), Verdict: row.Text(2), Decided: row.Int64(3) != 0,
			TickedByRun: row.Int64(4) != 0, Restarts: int(row.Int64(5))}
		if out[f.Step] == nil {
			out[f.Step] = map[string]StepFact{}
		}
		out[f.Step][f.Device] = f
	}
	return out, err
}

// PlaceOf is where a device's pass stands; ok is false before it began.
func (s *Store) PlaceOf(run int64, device string) (p Place, ok bool, err error) {
	for row := range s.db.Rows(`SELECT step, kind, walking, heard FROM review_place WHERE run = ? AND device = ?`, run, device) {
		if err = row.Err(); err != nil {
			break
		}
		p, ok = Place{Step: row.Text(0), Kind: row.Text(1), Walking: row.Int64(2) != 0, Heard: row.Text(3)}, true
	}
	return p, ok, err
}

// SetPlace records where a device's pass stands.
func (s *Store) SetPlace(run int64, device string, p Place) error {
	w := 0
	if p.Walking {
		w = 1
	}
	return s.db.Exec(`INSERT INTO review_place (run, device, step, kind, walking, heard) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (run, device) DO UPDATE SET step = excluded.step, kind = excluded.kind, walking = excluded.walking, heard = excluded.heard`,
		run, device, p.Step, p.Kind, w, p.Heard)
}
