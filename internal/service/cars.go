// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"log"
	"os"
	"regexp"
	"sync"
	"time"
)

// Which paired Bluetooth devices are the owner's cars is the owner's say,
// and the same on every device (docs/sqlpipe-model.md). Each pad writes
// the devices its owner switched in Settings (its device table car_flag);
// the service keeps the latest choice for each id, whichever device made
// it, and writes it to every pad's chat database (car_shared). The copy
// lives in a private file of its own, so a restart keeps it even while a
// device is away.
//
// A hardware address stays on the phone: the id is the choosing device's
// keyed hash of it, and only such an id is taken or kept here.
type carChoice struct {
	Name   string `json:"name,omitempty"`
	Counts bool   `json:"counts"`
	At     int64  `json:"at"`
	Device string `json:"device"`
}

var (
	carID = regexp.MustCompile(`^[0-9a-f]{64}$`)
	// A name that carries an address is no name (some devices give theirs).
	addressLike = regexp.MustCompile(`(?:[0-9A-Fa-f]{2}[:_-]){5}[0-9A-Fa-f]{2}|[0-9A-Fa-f]{12}`)
)

func carName(name string) string {
	if addressLike.MatchString(name) {
		return ""
	}
	return name
}

type sharedCars struct {
	mu      sync.Mutex
	path    string // "" keeps it in memory (the lab)
	choices map[string]carChoice
	version int
}

func openCars(path string) (*sharedCars, error) {
	c := &sharedCars{path: path, choices: map[string]carChoice{}, version: 1}
	if path == "" {
		return c, nil
	}
	if err := readPrivate(path, &c.choices); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if c.choices == nil {
		c.choices = map[string]carChoice{}
	}
	// An earlier build kept the choices by address. They are dropped and the
	// file written again; each pad sends its own again under its ids.
	old := 0
	for id := range c.choices {
		if !carID.MatchString(id) {
			delete(c.choices, id)
			old++
		}
	}
	// Held to the clock (heldTime): a pad carries these on.
	now := time.Now()
	for id, choice := range c.choices {
		if heldTime(&choice.At, now) {
			c.choices[id] = choice
			old++
		}
	}
	if old > 0 {
		return c, save(path, c.choices)
	}
	return c, nil
}

// note takes a device's choices; a later one replaces what was known. It
// says whether the shared choices changed.
func (c *sharedCars) note(device string, marks map[string]carChoice) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	changed := false
	for id, mark := range marks {
		if have, ok := c.choices[id]; carID.MatchString(id) && (!ok || mark.At > have.At) {
			c.choices[id] = carChoice{Name: carName(mark.Name), Counts: mark.Counts, At: mark.At, Device: device}
			changed = true
		}
	}
	if !changed {
		return false, nil
	}
	c.version++
	if c.path == "" {
		return true, nil
	}
	return true, save(c.path, c.choices)
}

func (c *sharedCars) snapshot() (map[string]carChoice, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]carChoice, len(c.choices))
	for k, v := range c.choices {
		out[k] = v
	}
	return out, c.version
}

// takeCarMarks reads this pad's choices from its device database into the
// shared ones, and writes those to this pad's chat database when they
// changed. It says whether they changed, so the caller can have them
// written to every other device too (Server.shareCars). The caller holds
// l.mu.
func (l *session) takeCarMarks() (bool, error) {
	if l.cars == nil || l.device == nil || !l.hasTable(l.device, "car_flag") {
		return false, nil
	}
	marks := map[string]carChoice{}
	now := time.Now()
	for r := range l.device.db.Rows("SELECT id, name, counts, at FROM car_flag") {
		if err := r.Err(); err != nil {
			return false, err
		}
		if l.aheadOfClock("car flag", r.Text(0), r.Int64(3), now) {
			continue
		}
		marks[r.Text(0)] = carChoice{Name: r.Text(1), Counts: r.Int64(2) != 0, At: r.Int64(3)}
	}
	device := "lab"
	if l.user != nil {
		device = l.user.dev.ID
	}
	changed, err := l.cars.note(device, marks)
	if err != nil {
		return false, err
	}
	return changed, l.writeCarChoices()
}

// writeCarChoices writes the shared choices to this pad's chat database
// when it holds an older version. The caller holds l.mu.
func (l *session) writeCarChoices() error {
	if l.cars == nil || l.chat == nil {
		return nil
	}
	choices, version := l.cars.snapshot()
	if version == l.carsWritten || !l.hasTable(l.chat, "car_shared") {
		return nil
	}
	// Any address an earlier build wrote here goes, on the pad too.
	if l.carsWritten == 0 && l.hasTable(l.chat, "car_choice") {
		if err := l.chat.db.Exec("DELETE FROM car_choice"); err != nil {
			return err
		}
	}
	for id, c := range choices {
		counts := 0
		if c.Counts {
			counts = 1
		}
		if err := l.chat.db.Exec(`INSERT INTO car_shared (id, name, counts, at, device_id) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET name = excluded.name, counts = excluded.counts, at = excluded.at, device_id = excluded.device_id
			WHERE excluded.at != car_shared.at OR excluded.counts != car_shared.counts OR excluded.device_id != car_shared.device_id OR excluded.name != car_shared.name`,
			id, c.Name, counts, c.At, c.Device); err != nil {
			return err
		}
	}
	l.carsWritten = version
	return nil
}

// shareCars writes the shared choices to the database of every open session
// that holds an older version.
func (s *Server) shareCars() {
	for l := range s.eachOpenSession() { // l.mu held, session open
		err := l.writeCarChoices()
		if err != nil {
			log.Printf("car choices: %v", err)
		}
	}
}
