// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"log"
	"slices"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// Revoking a device from another one (docs/security/tailnet-pairing.md, "A
// lost or stolen device"). The pad's Settings lists the paired devices
// (paired_device), only on a device named in revoke_devices; a tap, confirmed
// by a second tap, writes one fact naming the device asked about
// (revoke_request: a pairing id, never a token). The service answers it once
// (revoke_answer) by doing what `jevons revoke` does (Revoke): the token
// stops working at once, the node leaves the allow-list, the conversation is
// deleted, and the session closes. A device cannot revoke itself from here
// (it can be done on the Mac, or from the other device), and a request is
// acted on only when it is fresh, so a replayed row does nothing.

const (
	// A tap older than this is not acted on: a row the pad kept (or a clock far
	// out) must not cut a device off later.
	revokeFresh = 2 * time.Minute
	// A tap dated further ahead than this is refused.
	revokeAhead = 30 * time.Second
	// At most this many requests are acted on in one sync.
	revokePerSync = 3
	// The pad keeps this many requests; older answers are dropped.
	revokeKept = 20

	revokeRevoked = "revoked"
	revokeRefused = "refused"
)

// revokeAllowed says this session's device is named in revoke_devices.
func (l *session) revokeAllowed() bool {
	if l.user == nil || l.user.service == nil || !l.user.dev.Chat {
		return false
	}
	return slices.Contains(l.user.service.config.RevokeDevices, l.user.dev.ID)
}

// writePairedDevices writes the devices paired now into this device's chat
// database, or none when it may not revoke. The caller holds l.mu.
func (l *session) writePairedDevices() error {
	if l.closed || l.chat == nil || !l.hasTable(l.chat, "paired_device") {
		return nil
	}
	var list []Device
	if !l.revokeAllowed() {
		// Nothing to write, and nothing to take away if none was written.
		none := true
		for r := range l.chat.db.Rows("SELECT 1 FROM paired_device LIMIT 1") {
			if err := r.Err(); err != nil {
				return err
			}
			none = false
		}
		if none {
			return nil
		}
	} else {
		var err error
		if list, err = l.user.service.registry.Devices(); err != nil {
			return err
		}
	}
	self := l.deviceID()
	keep := make([]string, 0, len(list))
	for _, d := range list {
		keep = append(keep, d.ID)
	}
	return l.chat.dashboard(func(tx *sqlpipe.Tx) error {
		for _, d := range list {
			me := 0
			if d.ID == self {
				me = 1
			}
			if err := tx.Exec(`INSERT INTO paired_device (id, name, self) VALUES (?, ?, ?)
 ON CONFLICT(id) DO UPDATE SET name = excluded.name, self = excluded.self
 WHERE paired_device.name != excluded.name OR paired_device.self != excluded.self`, d.ID, d.Name, me); err != nil {
				return err
			}
		}
		return tx.Exec(`DELETE FROM paired_device WHERE id NOT IN (SELECT value FROM json_each(?))`, encoded(keep))
	})
}

// sharePairedDevices writes the list to every open session: after a pairing
// or a revoke the other devices see it at once.
func (s *Server) sharePairedDevices() {
	for l := range s.eachOpenSession() { // l.mu held, session open
		err := l.writePairedDevices()
		if err != nil {
			log.Printf("revoke: %v", err)
		}
	}
}

// takeRevokeRequests answers the pad's requests that have no answer yet,
// each once. The caller holds l.mu.
func (l *session) takeRevokeRequests(now time.Time) error {
	if l.user == nil || !l.hasDeviceColumns("revoke_request", "pk", "id", "device", "at") || !l.hasTable(l.chat, "revoke_answer") {
		return nil
	}
	if err := l.writePairedDevices(); err != nil {
		return err
	}
	answered := map[string]bool{}
	for r := range l.chat.db.Rows("SELECT request FROM revoke_answer") {
		if err := r.Err(); err != nil {
			return err
		}
		answered[r.Text(0)] = true
	}
	type request struct {
		id, device string
		at         int64
	}
	var asked []request
	present := map[string]bool{}
	for r := range l.device.db.Rows("SELECT id, device, at FROM revoke_request ORDER BY pk DESC") {
		if err := r.Err(); err != nil {
			return err
		}
		q := request{id: r.Text(0), device: r.Text(1), at: r.Int64(2)}
		present[q.id] = true
		asked = append(asked, q)
	}
	// An answer to a request the pad has dropped goes with it.
	for id := range answered {
		if !present[id] {
			if err := l.chat.db.Exec("DELETE FROM revoke_answer WHERE request = ?", id); err != nil {
				return err
			}
		}
	}
	s := l.user.service
	me := l.deviceID()
	acted := false
	looked := 0
	// Newest first: when more arrive at once than are looked at, the owner's
	// latest tap is among those that are.
	for _, q := range asked {
		if answered[q.id] {
			continue
		}
		if looked++; looked > revokePerSync {
			log.Printf("revoke: device %s: more than %d new requests at once; the rest wait", me, revokePerSync)
			break
		}
		state, problem := revokeRevoked, ""
		switch {
		case !l.revokeAllowed():
			state, problem = revokeRefused, "This device is not set up to end another's pairing. Do it on the Mac: jevons revoke."
		case q.id == "" || len(q.id) > 128 || q.device == "" || len(q.device) > 128:
			state, problem = revokeRefused, "The request was not understood."
		case now.Sub(time.UnixMilli(q.at)) > revokeFresh:
			state, problem = revokeRefused, "That tap is too old to act on now. Tap again."
		case time.UnixMilli(q.at).Sub(now) > revokeAhead:
			state, problem = revokeRefused, "That tap is dated ahead of the Mac's clock. Check the device's time and tap again."
		case q.device == me:
			state, problem = revokeRefused, "This is the device you are holding. End it from the other device, or on the Mac (jevons revoke)."
		default:
			state, problem = l.revokeDevice(s, me, q.device)
			acted = acted || state == revokeRevoked
		}
		if err := l.chat.db.Exec(`INSERT INTO revoke_answer (request, device, state, problem, at) VALUES (?, ?, ?, ?, ?)
 ON CONFLICT(request) DO NOTHING`, q.id, q.device, state, problem, now.UnixMilli()); err != nil {
			return err
		}
	}
	if acted {
		// Outside this session's lock: the other sessions are written, and the
		// revoked one closed, by goroutines that take their own.
		go func() {
			select {
			case s.revokeNudge <- struct{}{}:
			default:
			}
			s.sharePairedDevices()
		}()
	}
	return nil
}

// revokeDevice ends the pairing of the device named, as `jevons revoke` does,
// and says how it went in the owner's words.
func (l *session) revokeDevice(s *Server, by, target string) (string, string) {
	list, err := s.registry.Devices()
	if err != nil {
		log.Printf("revoke: device %s: %v", by, err)
		return revokeRefused, "The Mac could not read its paired devices. Try again, or do it on the Mac: jevons revoke."
	}
	var name string
	found := false
	for _, d := range list {
		if d.ID == target {
			name, found = d.Name, true
		}
	}
	if !found {
		// Gone already (revoked on the Mac, or by another tap): what was asked for is so.
		return revokeRevoked, ""
	}
	if err := Revoke(s.registry.Root, target); err != nil {
		log.Printf("revoke: device %s asked to end %s: %v", by, target, err)
		return revokeRefused, "The Mac could not end that device's pairing. Do it on the Mac: jevons revoke."
	}
	log.Printf("revoke: device %s ended device %s (%q)", by, target, name)
	return revokeRevoked, ""
}
