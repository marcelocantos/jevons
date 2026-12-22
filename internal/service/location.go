// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/marcelocantos/jevons/internal/liveloc"
)

// A live location share is a fact: who it is for, from when, until when
// (docs/design/live-location.md). The device that started it writes the
// fact (location_share) and publishes its position straight to the public
// host, so the share runs with this service down. Any device may write
// that the owner stopped it (location_stop). This service reacts outside
// the position's path:
//
//   - it shows every device the owner's shares (location_sharing in each
//     chat database), so the stop control is on all of them;
//   - when a share is stopped, it takes it off the host itself, in case
//     the device that started it is out of reach;
//   - for an explicit location_signal fact, it opens the envelope once
//     and submits the link to the owner's Note to Self, or to the one
//     person the owner pinned, whichever the mint said (location_signal.go).
//
// It never holds a position, and it does not keep the link. What it keeps
// to stop a share is the share's write token, which cannot open a
// position, and only until the share is off the host.
type locationFact struct {
	Device    string `json:"device"`
	Recipient string `json:"recipient"`
	StartedAt int64  `json:"started_at"`
	Until     int64  `json:"until"`
	StoppedAt int64  `json:"stopped_at,omitempty"`
	StoppedBy string `json:"stopped_by,omitempty"`
	Cause     string `json:"cause,omitempty"`
	expired   bool   // expiry has been projected since boot
	Write     string `json:"write,omitempty"`
	// OffHost is set once the host has confirmed the stopped share is gone.
	OffHost bool   `json:"off_host,omitempty"`
	Minted  bool   `json:"minted,omitempty"`
	To      string `json:"to,omitempty"` // role stated at mint; see role()
	// The mint answered a request from the Mac (location_request), not
	// the owner at the phone. Such a share is never sent to the wife.
	FromMac bool            `json:"from_mac,omitempty"`
	Signal  *signalDelivery `json:"signal,omitempty"`
}

// Before there were two, every sealed link was for the owner.
func (f locationFact) role() string {
	if f.To == "" {
		return signalSelf
	}
	return f.To
}

type locationShareRow struct {
	ID, Recipient, Link string
	StartedAt, Until    int64
}

const (
	// A share lasts a day at most, which the host also enforces.
	locationLongest = 24 * time.Hour
	// An ended share stays listed this long, so a device that was away sees
	// that it ended, and is then forgotten.
	locationKept = time.Hour
)

var locationID = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)

type sharedLocation struct {
	mu   sync.Mutex
	path string // "" keeps it in memory (the lab)
	// relay is the one host this service will ask to stop a share
	// (Config.LocationRelay). A link that names another host is not
	// followed, so a device's row cannot send the service elsewhere.
	relay      string
	shares     map[string]locationFact
	sendSignal func(context.Context, []byte) ([]byte, error)
	authorize  func(device string, req locationCreate, bind bool) error
	readers    map[string]string            // current public key by paired reader
	grants     map[string]map[string]string // share -> public key -> wrapped read capability
	version    int
	wake       chan struct{} // recalculate the service expiry alarm
	stopping   map[string]bool
	stop       func(ctx context.Context, origin string, share liveloc.Share) error
	pause      func(attempt int) time.Duration
	// ctx ends when the service closes; owed stops started by settle
	// run under it and close waits for them, so none writes the facts
	// file after the service has been closed.
	ctx    context.Context
	cancel context.CancelFunc
	closed bool
	owing  sync.WaitGroup
	// near is the owner's "tell my wife when I'm 5 minutes from home"
	// watches and what became of each (near_home.go), under the same lock.
	near nearHome
}

func openLocation(path, relay string) (*sharedLocation, error) {
	s := &sharedLocation{readers: map[string]string{}, grants: map[string]map[string]string{}, path: path, relay: relay, shares: map[string]locationFact{}, version: 1, stopping: map[string]bool{},
		stop: func(ctx context.Context, origin string, share liveloc.Share) error {
			return liveloc.Relay{Origin: origin}.Stop(ctx, share)
		},
		pause: func(attempt int) time.Duration { return min(time.Minute, time.Duration(attempt)*5*time.Second) },
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	nearPath := ""
	if path != "" {
		nearPath = filepath.Join(filepath.Dir(path), "near-home.json")
	}
	if err := s.near.open(nearPath, time.Now()); err != nil {
		return nil, err
	}
	if path == "" {
		return s, nil
	}
	if err := readPrivate(path, &s.shares); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if s.shares == nil {
		s.shares = map[string]locationFact{}
	}
	nowMs := time.Now().UnixMilli()
	pruned := false
	for id, fact := range s.shares {
		if d := fact.Signal; d != nil && d.FinishedAt == 0 {
			d.Problem, d.FinishedAt = signalUnknown, nowMs
			if fact.role() == signalWife {
				d.Problem = signalUnsure
				s.unsent(id, time.Now())
				fact = s.shares[id]
				pruned = true
			}
		}
		if fact.Until <= nowMs && fact.Write != "" {
			fact.Write = ""
			s.shares[id] = fact
			pruned = true
		}
	}
	if pruned {
		if err := save(path, s.shares); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Persist the authenticated mint before answering the phone. Until the
// device states the share's recipient, keep it out of every chat.
func (s *sharedLocation) rememberMint(device string, req locationCreate) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.shares[req.ID]; exists {
		return errString("share already known")
	}
	s.shares[req.ID] = locationFact{Device: device, Until: req.Until, Write: req.Write, Minted: true, To: req.To,
		FromMac: req.Request != ""}
	if s.path != "" {
		if err := save(s.path, s.shares); err != nil {
			delete(s.shares, req.ID)
			return err
		}
	}
	return nil
}

// note takes one device's rows. It says whether what the devices are shown
// changed. A share's who and when are fixed by the first row that states
// it, and no later row changes them. A stop may come from any device, and
// the first one stands.
func (s *sharedLocation) note(device string, shares []locationShareRow, stops map[string]int64, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	shown := false
	nowMs := now.UnixMilli()
	for _, row := range shares {
		have, known := s.shares[row.ID]
		if !known || have.Recipient == "" {
			if known && (have.Device != device || have.Until != row.Until) {
				continue
			}
			if !locationID.MatchString(row.ID) || row.Recipient == "" || len(row.Recipient) > 200 ||
				row.Until <= row.StartedAt || row.Until-row.StartedAt > locationLongest.Milliseconds() ||
				row.Until+locationKept.Milliseconds() <= nowMs {
				continue
			}
			have.Device, have.Recipient, have.StartedAt, have.Until = device, row.Recipient, row.StartedAt, row.Until
			// Who can see it is what the mint said, not what a pad calls it.
			if have.role() == signalWife {
				have.Recipient = wifeShown
			}
			shown = true
		}
		// A link does not grant a write token. The token is the one stored
		// at mint, and only until the share is off the host or has ended.
		s.shares[row.ID] = have
	}
	for id, at := range stops {
		have, known := s.shares[id]
		if !known || have.StoppedAt != 0 || at <= 0 {
			continue
		}
		have.StoppedAt, have.StoppedBy = at, device
		s.shares[id] = have
		shown = true
	}
	for id, have := range s.shares {
		if have.Until <= nowMs || have.StoppedAt != 0 {
			delete(s.grants, id)
		}
		if have.Until+locationKept.Milliseconds() <= nowMs {
			delete(s.shares, id)
			shown = true
		} else if have.Until <= nowMs && !have.expired {
			have.expired = true
			// The host deleted the share at its end time by its own clock.
			have.Write = ""
			s.shares[id] = have
			shown = true
		}
	}
	if shown {
		s.version++
		s.notify()
	}
	if !shown || s.path == "" {
		return shown, nil
	}
	return shown, save(s.path, s.shares)
}

// settle takes every stopped share that the host may still hold off the
// host. Each is asked for until the host confirms, or the share's own end
// time passes (when the host has deleted it anyway). This is not a queue:
// what is owed is read from the facts each time, and a restart reads it
// again.
func (s *sharedLocation) settle(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	nowMs := now.UnixMilli()
	pruned := false
	for id, have := range s.shares {
		if have.Until <= nowMs && have.Write != "" {
			have.Write = ""
			s.shares[id] = have
			pruned = true
		}
	}
	if pruned && s.path != "" {
		if err := save(s.path, s.shares); err != nil {
			log.Printf("location: could not drop an expired write token: %v", err)
		}
	}
	for id, have := range s.shares {
		if have.StoppedAt == 0 || have.OffHost || have.Write == "" || have.Until <= now.UnixMilli() || s.stopping[id] || s.relay == "" || s.closed {
			continue
		}
		s.stopping[id] = true
		s.owing.Add(1)
		go s.takeOffHost(id, have)
	}
}

// close ends every stop still being asked for and waits for them to
// finish, so nothing is written after it returns. A stop it ends is still
// owed: the facts say so, and the next service reads them again.
func (s *sharedLocation) close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.cancel()
	s.owing.Wait()
}

func (s *sharedLocation) takeOffHost(id string, have locationFact) {
	defer s.owing.Done()
	share := liveloc.Share{ID: id, Write: have.Write}
	for attempt := 1; ; attempt++ {
		ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
		err := s.stop(ctx, s.relay, share)
		cancel()
		if err == nil {
			break
		}
		if s.ctx.Err() != nil {
			// Closing, not the host's answer: the stop is still owed.
			s.mu.Lock()
			delete(s.stopping, id)
			s.mu.Unlock()
			return
		}
		// The id is public and names nothing; the token is never logged.
		log.Printf("location: the host has not confirmed that stopped share %s is gone (attempt %d): %v", id, attempt, err)
		if time.Now().UnixMilli() >= have.Until {
			break
		}
		wait := time.NewTimer(s.pause(attempt))
		select {
		case <-wait.C:
		case <-s.ctx.Done():
			wait.Stop()
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.stopping, id)
	if now, ok := s.shares[id]; ok {
		now.OffHost, now.Write = true, ""
		s.shares[id] = now
		s.version++
		s.notify()
		if s.path != "" {
			if err := save(s.path, s.shares); err != nil {
				log.Printf("location: %v", err)
			}
		}
	}
}

func (s *sharedLocation) snapshot() (map[string]locationFact, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	shares := make(map[string]locationFact, len(s.shares))
	for k, v := range s.shares {
		if v.Recipient != "" {
			if v.Signal != nil {
				d := *v.Signal
				v.Signal = &d
			}
			shares[k] = v
		}
	}
	return shares, s.version
}

// takeLocation reads this pad's share and stop rows into the shared facts,
// has a stopped share taken off the host, and writes the facts to this
// pad's chat database. It says whether they changed, so the caller can
// have them written to every other device too (Server.shareLocation). The
// caller holds l.mu.
func (l *session) takeLocation(now time.Time) (bool, error) {
	if l.location == nil || l.device == nil {
		return false, nil
	}
	var shares []locationShareRow
	if l.hasTable(l.device, "location_share") {
		for row := range l.device.db.Rows("SELECT share_id, recipient, started_at, until, link FROM location_share") {
			if err := row.Err(); err != nil {
				return false, err
			}
			shares = append(shares, locationShareRow{ID: row.Text(0), Recipient: row.Text(1), StartedAt: row.Int64(2), Until: row.Int64(3), Link: row.Text(4)})
		}
	}
	stops := map[string]int64{}
	if l.hasTable(l.device, "location_stop") {
		for row := range l.device.db.Rows("SELECT share_id, at FROM location_stop") {
			if err := row.Err(); err != nil {
				return false, err
			}
			stops[row.Text(0)] = row.Int64(1)
		}
	}
	device := l.deviceID()
	changed, err := l.location.note(device, shares, stops, now)
	if err != nil {
		return false, err
	}
	if l.hasDeviceColumns("location_interruption", "share_id", "cause") {
		for r := range l.device.db.Rows("SELECT share_id, cause FROM location_interruption") {
			if err := r.Err(); err != nil {
				return false, err
			}
			if l.location.recordInterruption(r.Text(0), r.Text(1), device) {
				changed = true
			}
		}
	}
	l.location.settle(now)
	// Apply cancellation, device failure and expiry before accepting an
	// envelope, including after an offline stretch.
	if err := l.refreshRequest(now); err != nil {
		return false, err
	}
	if (l.user == nil || l.user.dev.Chat) && l.hasDeviceColumns("location_signal", "share_id", "sealed_secret") {
		for row := range l.device.db.Rows("SELECT share_id, sealed_secret FROM location_signal") {
			if err := row.Err(); err != nil {
				return false, err
			}
			if l.location.signal(device, row.Text(0), row.Text(1), now, l.locationChanged) {
				changed = true
			}
		}
	}
	if changed {
		l.location.settle(now) // a link that could not go ends its share
	}
	accessChanged, err := l.takeLocationAccess(now)
	if err != nil {
		return false, err
	}
	nearChanged, err := l.takeNearHome(now)
	if err != nil {
		return false, err
	}
	return changed || accessChanged || nearChanged, l.writeLocation()
}

// writeLocation writes the shared facts to this pad's chat database when
// it holds an older version: each share by its id, and a forgotten share's
// row deleted by its id. A row that already matches is not written. The
// caller holds l.mu.
func (l *session) writeLocation() error {
	if l.location == nil || l.chat == nil || !l.hasTable(l.chat, "location_sharing") {
		return nil
	}
	if err := l.refreshRequest(time.Now()); err != nil {
		return err
	}
	shares, version := l.location.snapshot()
	if version == l.locationWritten {
		return nil
	}
	var forgotten []string
	for row := range l.chat.db.Rows("SELECT share_id FROM location_sharing") {
		if err := row.Err(); err != nil {
			return err
		}
		if _, ok := shares[row.Text(0)]; !ok {
			forgotten = append(forgotten, row.Text(0))
		}
	}
	for _, id := range forgotten {
		if err := l.chat.db.Exec("DELETE FROM location_signal_delivery WHERE share_id = ?", id); err != nil {
			return err
		}
		if err := l.chat.db.Exec("DELETE FROM location_sharing WHERE share_id = ?", id); err != nil {
			return err
		}
	}
	for id, fact := range shares {
		if err := l.chat.db.Exec(`INSERT INTO location_sharing (share_id, device_id, recipient, started_at, until, stopped_at, stopped_by) VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(share_id) DO UPDATE SET stopped_at = excluded.stopped_at, stopped_by = excluded.stopped_by
			WHERE excluded.stopped_at != location_sharing.stopped_at OR excluded.stopped_by != location_sharing.stopped_by`,
			id, fact.Device, fact.Recipient, fact.StartedAt, fact.Until, fact.StoppedAt, fact.StoppedBy); err != nil {
			return err
		}
		if d := fact.Signal; d != nil {
			if err := l.chat.db.Exec(`INSERT INTO location_signal_delivery (share_id, attempted_at, finished_at, problem)
                VALUES (?, ?, ?, ?)
                ON CONFLICT(share_id) DO UPDATE SET finished_at = excluded.finished_at, problem = excluded.problem
                WHERE excluded.finished_at != location_signal_delivery.finished_at OR excluded.problem != location_signal_delivery.problem`,
				id, d.AttemptedAt, d.FinishedAt, d.Problem); err != nil {
				return err
			}
		}
	}
	if err := l.writeLocationAccess(shares); err != nil {
		return err
	}
	if err := l.writeNearHome(); err != nil {
		return err
	}
	if l.feed != nil {
		if err := l.location.projectShares(l.feed); err != nil {
			return err
		}
		if err := l.location.projectNearHome(l.feed); err != nil {
			return err
		}
		if err := l.projectTopics(); err != nil {
			return err
		}
	}
	l.locationWritten = version
	return nil
}

// shareLocation writes the shared facts to the database of every open
// session that holds an older version.
func (s *Server) shareLocation() {
	for _, l := range s.openSessions() {
		l.mu.Lock()
		err := l.writeLocation()
		l.mu.Unlock()
		if err != nil {
			log.Printf("location: %v", err)
		}
	}
}
