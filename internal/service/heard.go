// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"fmt"
	"log"
	"slices"
	"time"
)

// One drive's record of what "Hey Jevons" heard in car mode, words and all
// (the owner agreed to it on 2026-12-25, to find out why the phrase misses
// there). The pad writes it as rows of its own (wakedrive.luau: wake_drive
// and wake_stretch) and the service only holds the pad's replica of them, in
// memory: no word of it is written to a file or a log here. `jevons pad
// heard` prints it. Once a drive that is over has been read, wake_drive_read
// tells the pad to delete the words heardForget later.

// heardForget is how long a record stays after it was first read, so that
// whoever read it can look again.
const heardForget = time.Hour

// HeardCommand asks for the record of a drive: of one pad, by id, name or
// node, or "" for every pad this service has heard from. Keep leaves the
// words where they are (a look that is not the reading).
type HeardCommand struct {
	Device string `json:",omitempty"`
	Keep   bool   `json:",omitempty"`
}

// HeardDrive is a pad's record. Times are the pad's, in ms.
type HeardDrive struct {
	DeviceID string `json:"device_id"`
	Name     string `json:"device"`
	// Connected: the pad has synced with this service since it started.
	Connected bool `json:"connected"`
	// Knows: its bundle can keep a record.
	Knows bool `json:"knows"`
	// Drive is the record's name, "" while no drive has begun.
	Drive     string `json:"drive,omitempty"`
	Began     int64  `json:"began_at,omitempty"`
	Seen      int64  `json:"seen_at,omitempty"`
	Ended     int64  `json:"ended_at,omitempty"`
	Why       string `json:"why,omitempty"`
	Forgotten int64  `json:"forgotten_at,omitempty"`
	// Forget is when the pad deletes the words because they were read; 0 when
	// this was not the reading.
	Forget    int64          `json:"forget_at,omitempty"`
	Stretches []HeardStretch `json:"stretches,omitempty"`
	Routes    []HeardRoute   `json:"routes,omitempty"`
}

// HeardRoute is one change of the sound's route (wake_route): the car's
// microphone opened or refused ("car mic"), or where speech goes ("audio").
type HeardRoute struct {
	At     int64  `json:"at"`
	What   string `json:"what"`
	Detail string `json:"detail"`
}

// HeardNoWords is how Why begins for a time in car mode that is not the
// drive, so the pad records the next one too (wakedrive.luau, NO_WORDS).
const HeardNoWords = "no words heard"

// hasWords: the recogniser made something of this stretch.
func (s HeardStretch) hasWords() bool {
	return s.Readings != "" || s.Written != "" || s.Partials != "" || s.Match == "matched" || s.Match == "near"
}

// HeardStretch is one stretch of speech, as facts.luau (wake_stretch) says.
type HeardStretch struct {
	At       int64  `json:"at"`
	Ms       int64  `json:"ms"`
	AnswerMs int64  `json:"answer_ms"`
	Ended    string `json:"ended"`
	Busy     bool   `json:"busy,omitempty"`
	Readings string `json:"readings"`
	Written  string `json:"written"`
	Partials string `json:"partials"`
	Match    string `json:"match"`
	Matched  string `json:"matched,omitempty"`
	Said     string `json:"said,omitempty"`
	Trouble  string `json:"trouble,omitempty"`
	Near     string `json:"near,omitempty"`
	Checked  string `json:"checked,omitempty"`
	Mic      string `json:"mic"`
	Level    int64  `json:"level"`
	Peak     int64  `json:"peak"`
	Room     int64  `json:"room"`
	RoomEnd  int64  `json:"room_after"`
}

type heardAnswer struct {
	Drives []HeardDrive `json:"drives,omitempty"`
	Error  string       `json:"error,omitempty"`
}

// ControlHeard asks the running service for a drive's record.
func ControlHeard(root string, cmd HeardCommand) ([]HeardDrive, error) {
	var answer heardAnswer
	if err := localRequest(root, struct{ Heard HeardCommand }{cmd}, &answer); err != nil {
		return nil, err
	}
	if answer.Error != "" {
		return nil, errors.New(answer.Error)
	}
	return answer.Drives, nil
}

func (s *Server) heard(c HeardCommand, now time.Time) ([]HeardDrive, error) {
	var out []HeardDrive
	if c.Device != "" {
		dev, err := s.openDevice(c.Device, now)
		if err != nil {
			return nil, err
		}
		d := HeardDrive{DeviceID: dev.ID, Name: dev.Name}
		if l := s.sessionOf(dev.ID); l != nil && l.lockOpen(&l.mu) {
			defer l.mu.Unlock()
			d.Connected = true
			if err := l.readHeard(&d, c.Keep, now); err != nil {
				return nil, fmt.Errorf("could not read what %s heard: %w", dev.Name, err)
			}
		}
		return append(out, d), nil
	}
	for l := range s.eachOpenSession() {
		if l.user == nil {
			continue
		}
		d := HeardDrive{DeviceID: l.user.dev.ID, Name: l.user.dev.Name, Connected: true}
		if err := l.readHeard(&d, c.Keep, now); err != nil {
			return nil, fmt.Errorf("could not read what %s heard: %w", d.Name, err)
		}
		out = append(out, d)
	}
	return out, nil
}

// readHeard fills d from the pad's replica, and records the reading. The
// caller holds the session's lock.
func (l *session) readHeard(d *HeardDrive, keep bool, now time.Time) error {
	if l.device == nil || !l.hasTable(l.device, "wake_drive") || !l.hasTable(l.device, "wake_stretch") {
		return nil
	}
	d.Knows = true
	for r := range l.device.db.Rows("SELECT name, began_at, seen_at, ended_at, why, forgotten_at FROM wake_drive ORDER BY began_at DESC LIMIT 1") {
		if err := r.Err(); err != nil {
			return err
		}
		d.Drive, d.Began, d.Seen, d.Ended, d.Why, d.Forgotten = r.Text(0), r.Int64(1), r.Int64(2), r.Int64(3), r.Text(4), r.Int64(5)
	}
	if d.Drive == "" {
		return nil
	}
	for r := range l.device.db.Rows(`SELECT at, ms, answer_ms, ended, busy, readings, written, partials, match, matched, said, trouble, near, checked, mic, level, peak, room, room_after
		FROM wake_stretch WHERE drive = ? ORDER BY at, pk`, d.Drive) {
		if err := r.Err(); err != nil {
			return err
		}
		d.Stretches = append(d.Stretches, HeardStretch{
			At: r.Int64(0), Ms: r.Int64(1), AnswerMs: r.Int64(2), Ended: r.Text(3), Busy: r.Int64(4) != 0,
			Readings: r.Text(5), Written: r.Text(6), Partials: r.Text(7), Match: r.Text(8), Matched: r.Text(9), Said: r.Text(10),
			Trouble: r.Text(11), Near: r.Text(12), Checked: r.Text(13), Mic: r.Text(14),
			Level: r.Int64(15), Peak: r.Int64(16), Room: r.Int64(17), RoomEnd: r.Int64(18),
		})
	}
	if l.hasTable(l.device, "wake_route") {
		for r := range l.device.db.Rows("SELECT at, what, detail FROM wake_route WHERE drive = ? ORDER BY at, pk", d.Drive) {
			if err := r.Err(); err != nil {
				return err
			}
			d.Routes = append(d.Routes, HeardRoute{At: r.Int64(0), What: r.Text(1), Detail: r.Text(2)})
		}
	}
	// A drive under way is not over with: only the reading of a whole one ends
	// it. One with no words has nothing to delete, and the clock, which is by
	// the drive's name, would take the words recorded under it later.
	if keep || d.Ended == 0 || !slices.ContainsFunc(d.Stretches, HeardStretch.hasWords) {
		return nil
	}
	if err := l.chat.db.Exec("INSERT INTO wake_drive_read (drive, forget_at) VALUES (?, ?) ON CONFLICT(drive) DO NOTHING",
		d.Drive, now.Add(heardForget).UnixMilli()); err != nil {
		return err
	}
	for r := range l.chat.db.Rows("SELECT forget_at FROM wake_drive_read WHERE drive = ?", d.Drive) {
		if err := r.Err(); err != nil {
			return err
		}
		d.Forget = r.Int64(0)
	}
	log.Printf("device %s: the drive's record was read: %d stretches", d.DeviceID, len(d.Stretches))
	return nil
}
