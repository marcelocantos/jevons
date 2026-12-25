// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"
)

// Fast revoke (docs/security/tailnet-pairing.md, "A lost device"). A paired
// device's messages reach a full-access agent, so a lost one is cut off the
// moment it is known to be lost:
//
//   - on the Mac, `jevons revoke` lists the paired devices and
//     `jevons revoke DEVICE` ends one (RevokeDevice);
//   - on another paired pad that is named in revoke_devices, Settings'
//     Devices sheet lists them and Revoke ends one (revokerequests.go).
//
// Both end at Revoke: the token stops working on the device's next request
// (every request is checked against devices.json, nothing is cached), its
// tailnet node leaves the allow-list so it cannot pair itself again, its
// conversation is deleted, and a running service closes its session
// (dropRevoked).

// deviceLines says the paired devices, one a line, for choosing one to revoke.
func (r Registry) deviceLines() ([]string, error) {
	list, err := r.Devices()
	if err != nil {
		return nil, err
	}
	slices.SortFunc(list, func(a, b Device) int { return strings.Compare(a.ID, b.ID) })
	var lines []string
	for _, d := range list {
		line := fmt.Sprintf("%s  %q  chat=%t", d.ID, d.Name, d.Chat)
		if d.Node != "" {
			line += "  node=" + d.Node
		}
		lines = append(lines, line)
	}
	return lines, nil
}

// RevokeList is the paired devices, one a line, as `jevons revoke` shows them.
func RevokeList(root string) ([]string, error) { return Registry{Root: root}.deviceLines() }

// RevokeDevice ends the pairing of the device a person names: by its id, by
// its tailnet node (which ends every session from it), or by its name when
// only one device has it (any case). It says which device it ended.
func RevokeDevice(root, query string) (string, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return "", errors.New("name a device")
	}
	list, err := Registry{Root: root}.Devices()
	if err != nil {
		return "", err
	}
	var match []Device
	for _, d := range list {
		if d.ID == query || (d.Node != "" && d.Node == query) {
			match = append(match, d)
		}
	}
	if len(match) == 0 {
		for _, d := range list {
			if strings.EqualFold(d.Name, query) {
				match = append(match, d)
			}
		}
		if len(match) > 1 {
			return "", fmt.Errorf("%d devices are called %q: name one by its id (jevons revoke lists them)", len(match), query)
		}
	}
	if len(match) == 0 {
		// An id that is no longer paired may still be a node left on the
		// allow-list, which Revoke takes off.
		if err := Revoke(root, query); err != nil {
			return "", fmt.Errorf("no paired device is %q (jevons revoke lists them)", query)
		}
		return "node " + query + " (no session was paired)", nil
	}
	if err := Revoke(root, match[0].ID); err != nil {
		return "", err
	}
	said := fmt.Sprintf("%s %q", match[0].ID, match[0].Name)
	if len(match) > 1 {
		said += fmt.Sprintf(" and %d more from its node", len(match)-1)
	}
	return said, nil
}

// errRevoked is why a device that has been revoked is given no session.
var errRevoked = errors.New("the device has been revoked")

// errRegistryUnread is why a device is judged neither paired nor revoked: the
// registry could not be read. It is not "not paired". Nothing destructive
// (a deleted file, a tombstone) is done on it, and a request is answered 503.
var errRegistryUnread = errors.New("the device registry could not be read")

// errPairedWork is what whilePaired wraps around an error of the work it ran:
// the registry was read, and the device was paired.
var errPairedWork = errors.New("work done while the device was paired failed")

// has says whether a device is paired now. Only a nil error makes the answer
// one to act on: a registry that cannot be read says nothing about the
// device, and a caller that deletes or tombstones on "not paired" must skip
// instead (errRegistryUnread).
func (r Registry) has(id string) (bool, error) {
	paired := false
	if err := r.access(false, func(d *devices) error {
		paired = pairedIDs(d)[id]
		return nil
	}); err != nil {
		return false, fmt.Errorf("%w: %v", errRegistryUnread, err)
	}
	return paired, nil
}

// whilePaired runs fn holding the registry lock, and only if the device is
// paired: a revoke, which takes the same lock, lands wholly before the look
// or wholly after fn. It says whether the device was paired, and returns
// errRegistryUnread, without running fn, when that cannot be judged. An error
// of fn's own comes back as errPairedWork wrapping it, so a caller can tell
// "the registry could not be read" from "the work failed".
func (r Registry) whilePaired(id string, fn func() error) (bool, error) {
	paired := false
	var failed error
	err := r.access(false, func(d *devices) error {
		if !pairedIDs(d)[id] {
			return nil
		}
		paired = true
		if failed = fn(); failed != nil {
			return failed
		}
		return nil
	})
	if failed != nil {
		return true, fmt.Errorf("%w: %w", errPairedWork, failed)
	}
	if err != nil {
		return paired, fmt.Errorf("%w: %v", errRegistryUnread, err)
	}
	return paired, nil
}

// dropRevoked closes the session of every device that authenticated and is
// no longer paired, and deletes what it left. A revoke from the Mac's
// command line is another process: this is how the service learns of it. A
// nudge on revokeNudge runs it at once (a revoke made here).
func (s *Server) dropRevoked() { s.sweepRevoked(nil) }

// sweepRevoked is dropRevoked with a gap, which a test runs between the read of
// the paired list and the walk of the vouched devices. It is an argument and
// not a field: the running watcher sweeps beside the test.
func (s *Server) sweepRevoked(gap func()) {
	list, err := s.registry.Devices()
	if err != nil {
		s.sweepFault("the paired list", err)
		return
	}
	paired := make(map[string]bool, len(list))
	for _, d := range list {
		paired[d.ID] = true
	}
	if gap != nil {
		gap()
	}
	s.mu.Lock()
	var gone []string
	var closing []*session
	var unread error
	s.vouched.Range(func(k, _ any) bool {
		id := k.(string)
		if paired[id] {
			return true
		}
		// The list was read before the lock: a device that paired and
		// authenticated since is not in it, and a tombstone is for good. Ask
		// again under the lock, as sessionFor does.
		// A registry that cannot be read now is no word that the device is
		// gone: leave it for the next pass.
		stillPaired, err := s.registry.has(id)
		if err != nil {
			unread = err
			return true
		}
		if stillPaired {
			return true
		}
		// A tombstone first, under the lock that makes sessions: from here on
		// no session or file is made for this device (sessionFor,
		// openChatMaster), whether or not it had a session now.
		gone = append(gone, id)
		s.revoked.Store(id, true)
		s.vouched.Delete(id)
		if l := s.sessions[id]; l != nil {
			closing = append(closing, l)
			delete(s.sessions, id)
		}
		return true
	})
	s.mu.Unlock()
	if unread != nil {
		s.sweepFault("a device's pairing", unread)
	} else {
		s.sweepRecovered()
	}
	for _, l := range closing {
		log.Printf("device %s was revoked: its session is closed", l.deviceID())
		l.Close()
	}
	// After the session closes, so a file it had open is not made again.
	removeDeviceFiles(s.registry.Root, gone...)
	// What a revoked phone last said of where the owner is goes with it.
	if s.store != nil {
		if err := s.store.forgetDevices(gone...); err != nil {
			log.Printf("presence: a revoked device's facts could not be deleted: %v", err)
		}
	}
}

// sweepFault logs that the revoke sweep could not judge a device, once until
// a pass succeeds (it runs every two seconds), and sweepRecovered says when it
// does. The pass did nothing destructive.
func (s *Server) sweepFault(what string, err error) {
	faultOnce(&s.sweepFailed, "revoke sweep skipped: could not read %s, so no device is judged revoked until it can: %v", what, err)
}

func (s *Server) sweepRecovered() {
	faultCleared(&s.sweepFailed, "revoke sweep: the device registry reads again")
}

// faultRepeat is how often a fault that lasts is logged again. A pass runs
// every two seconds, so the first line says what broke and one every ten
// minutes says it is still broken (a log read a day later shows the fault is
// live, not a line from an hour ago), without forty thousand more.
const faultRepeat = 10 * time.Minute

// faultClock is the clock faultOnce reads; a test sets it.
var faultClock = time.Now

// fault is a loop's record of a fault it meets on every pass: whether it holds
// now, since when, and when it was last logged.
type fault struct {
	mu            sync.Mutex
	on            bool
	since, logged time.Time
}

// Load says whether the fault holds now.
func (f *fault) Load() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.on
}

// faultOnce logs a fault that a loop meets on every pass: in full the first
// time, then once every faultRepeat while it lasts, saying since when. Until
// faultCleared says it has gone, the flag holds it, so a fault that lasts a
// day is a line every ten minutes, not forty thousand.
func faultOnce(f *fault, format string, args ...any) {
	now := faultClock()
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.on {
		f.on, f.since, f.logged = true, now, now
		log.Printf(format, args...)
		return
	}
	if now.Sub(f.logged) >= faultRepeat {
		f.logged = now
		log.Printf(format+" [still failing, for %s]", append(args, now.Sub(f.since).Round(time.Second))...)
	}
}

// faultCleared logs that a fault faultOnce logged has gone, once.
func faultCleared(f *fault, message string) {
	f.mu.Lock()
	was := f.on
	f.on = false
	f.mu.Unlock()
	if was {
		log.Print(message)
	}
}

// watchRevoked has the service notice a revoke made by another process.
func (s *Server) watchRevoked(ctx context.Context) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.dropRevoked()
			// The same look at the registry: a pairing that wants chat is
			// put up for a fingerprint (stepup_pairing.go).
			s.reviewPairings()
		case <-s.revokeNudge:
			s.dropRevoked()
			s.reviewPairings()
		}
	}
}
