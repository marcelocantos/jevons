// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// What a pad shows, in words, for an agent on the Mac to read (the owner,
// 2026-12-24: "You should be able to see everything that I can see on the
// app at an informational level"). The pad writes it as its own row,
// screen_shown "screen", read from the same tree it draws (onscreen.luau);
// the service only reads that row from the pad's replica and says how old
// it is. `jevons pad view DEVICE` prints it.

// maxPadViewBytes bounds what is read of the row: a pad's facts are
// untrusted, and the pad keeps the row well under this.
const maxPadViewBytes = 256 << 10

// PadViewCommand is one call to the running service: the pad by id, name or
// node, or "" for the pad the owner used most recently.
type PadViewCommand struct {
	Device string
}

// PadView is what the service knows of what a pad shows.
type PadView struct {
	DeviceID string `json:"device_id"`
	Name     string `json:"device"`
	// Connected: the pad has synced with this service since it started, so
	// its replica is here to read. A pad that has not says nothing yet.
	Connected bool `json:"connected"`
	// Front and FrontAt: the pad's own word on whether Jevons is in the
	// foreground, and when that last changed (device_view).
	Front   bool  `json:"front"`
	FrontAt int64 `json:"front_at,omitempty"`
	// Screen is the pad's row, or nil when it has written none (a bundle
	// from before onscreen.luau, or one that has not yet settled).
	Screen *PadViewRow `json:"screen,omitempty"`
	// Kept is where the owner is, as the pad keeps it to put back after an
	// update or a restart (view_state, viewstate.luau), by fact.
	Kept map[string]string `json:"kept,omitempty"`
	// Served is the bundle the service hands out now; Running the one the
	// pad last said it runs.
	Served  string `json:"served_bundle,omitempty"`
	Running string `json:"running_bundle,omitempty"`
}

// PadViewRow is the row as the pad wrote it: the tree (onscreen.luau's
// encoding), the bundle that drew it and when, in the pad's milliseconds.
type PadViewRow struct {
	Body   json.RawMessage `json:"body"`
	Bundle string          `json:"bundle"`
	At     int64           `json:"at"`
}

// ControlPadView asks the running service what a pad shows.
func ControlPadView(root string, cmd PadViewCommand) (PadView, error) {
	var result PadView
	var reply json.RawMessage
	if err := localRequest(root, struct{ PadView PadViewCommand }{cmd}, &reply); err != nil {
		return result, err
	}
	var problem string
	if json.Unmarshal(reply, &problem) == nil {
		return result, errors.New(problem)
	}
	err := json.Unmarshal(reply, &result)
	return result, err
}

func (s *Server) controlPadView(c PadViewCommand, now time.Time) (PadView, error) {
	dev, err := s.openDevice(c.Device, now)
	if err != nil {
		return PadView{}, err
	}
	v := PadView{DeviceID: dev.ID, Name: dev.Name}
	l := s.sessionOf(dev.ID)
	if l == nil || !l.lockOpen(&l.mu) {
		return v, nil
	}
	defer l.mu.Unlock()
	v.Connected = true
	if err := l.readPadView(&v); err != nil {
		return v, fmt.Errorf("could not read what %s shows: %w", dev.Name, err)
	}
	return v, nil
}

// readPadView fills v from the pad's replica. The caller holds the
// session's lock.
func (l *session) readPadView(v *PadView) error {
	if l.device == nil {
		return nil
	}
	a := l.bundleAccount()
	v.Served, v.Running = a.Served, a.Running
	if l.hasDeviceColumns("device_view", "pk", "updated_at", "foreground") {
		for r := range l.device.db.Rows("SELECT updated_at, foreground FROM device_view WHERE pk=1") {
			if err := r.Err(); err != nil {
				return err
			}
			v.FrontAt, v.Front = r.Int64(0), r.Int64(1) == 1
		}
	}
	if l.hasDeviceColumns("view_state", "name", "value") {
		for r := range l.device.db.Rows("SELECT name, value FROM view_state WHERE length(name) <= 64 AND length(value) <= 256 ORDER BY name") {
			if err := r.Err(); err != nil {
				return err
			}
			if v.Kept == nil {
				v.Kept = map[string]string{}
			}
			v.Kept[r.Text(0)] = r.Text(1)
		}
	}
	if !l.hasDeviceColumns("screen_shown", "name", "body", "bundle", "at") {
		return nil
	}
	for r := range l.device.db.Rows(`SELECT CASE WHEN length(CAST(body AS BLOB)) <= ? THEN body END, bundle, at
		FROM screen_shown WHERE name = 'screen'`, maxPadViewBytes) {
		if err := r.Err(); err != nil {
			return err
		}
		body := r.Text(0)
		if body == "" || !json.Valid([]byte(body)) {
			// Too large or not JSON: said, never passed on.
			body = `{"v":0,"problem":"the pad's row could not be read"}`
		}
		v.Screen = &PadViewRow{Body: json.RawMessage(body), Bundle: r.Text(1), At: r.Int64(2)}
	}
	return nil
}
