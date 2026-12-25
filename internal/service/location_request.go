// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log"
	"time"
)

// A short opportunity to start, independent of the time spent sharing.
// Coming online hours later must never start an old request.
const locationStartWindow = 2 * time.Minute

type LocationCommand struct {
	Op, To   string
	Duration time.Duration
}

// No link, token, envelope or device-supplied diagnostic crosses the socket.
type LocationStatus struct {
	ID               string `json:"request_id,omitempty"`
	Device           string `json:"device_id,omitempty"`
	To               string `json:"recipient,omitempty"`
	Duration         int64  `json:"duration_ms,omitempty"`
	Requested        int64  `json:"requested_at,omitempty"`
	Deadline         int64  `json:"deadline,omitempty"`
	Until            int64  `json:"until,omitempty"`
	State            string `json:"state"`
	Problem          string `json:"problem,omitempty"`
	Advice           string `json:"advice,omitempty"`
	RelayStopPending bool   `json:"relay_stop_pending,omitempty"`
	share            string
}

func ControlLocation(root string, cmd LocationCommand) (LocationStatus, error) {
	var result LocationStatus
	var reply json.RawMessage
	if err := localRequest(root, struct{ Location LocationCommand }{cmd}, &reply); err != nil {
		return result, err
	}
	var problem string
	if json.Unmarshal(reply, &problem) == nil {
		return result, errors.New(problem)
	}
	err := json.Unmarshal(reply, &result)
	return result, err
}

// As in projectOfflineTopics, an absent pad has a master. Do not create
// an online session, start any T3 work or open a second writer.
func (s *Server) locationMaster(fn func(*session) error) error {
	id := s.config.LocationDevice
	if id == "" {
		return errors.New("set location_device to the Fold's pairing ID in jevons.json")
	}
	return s.padMaster(id, fn)
}

// padMaster runs fn with the chat master of a paired pad: its open session,
// under the session's lock, or else the master opened for the call alone.
func (s *Server) padMaster(id string, fn func(*session) error) error {
	if l := s.sessionOf(id); l != nil {
		return s.locationOn(l, fn)
	}
	s.mu.Lock()
	if s.hasSession(id) {
		// One made since, or closed and not yet removed.
		s.mu.Unlock()
		if l := s.sessionOf(id); l != nil {
			return s.locationOn(l, fn)
		}
		return errors.New("pad session closed")
	}
	defer s.mu.Unlock()
	chat, err := s.openPairedChatMaster(id)
	if err != nil {
		return err
	}
	defer chat.close()
	seen := Received(s.registry.Root, []string{id})[id]
	return fn(&session{chat: chat, location: s.location, user: &personal{dev: Device{ID: id}, state: settings{Synced: seen.Synced}}})
}

func (s *Server) locationOn(l *session, fn func(*session) error) error {
	if !l.lockOpen(&l.mu) {
		return errors.New("location session closed")
	}
	defer l.mu.Unlock()
	return fn(l)
}

// Count an outstanding read as present. After a disconnect, allow
// the foreground retry interval before suggesting the owner open it.
const locationQuiet = 30 * time.Second

func (l *session) openPadAdvice() string {
	const open = "Open Jevons on the Fold."
	if !l.lastChat.IsZero() {
		return open + " Last seen " + l.lastChat.Local().Format(time.RFC3339) + "."
	}
	if l.user != nil && !l.user.state.Synced.IsZero() {
		return open + " Last recorded sync " + l.user.state.Synced.Local().Format(time.RFC3339) + "."
	}
	return open + " No sync recorded yet."
}

func (s *Server) locationAllowed() error {
	devices, err := s.chatDevices()
	if err != nil {
		return err
	}
	for _, dev := range devices {
		if dev.ID == s.config.LocationDevice && dev.Chat {
			return nil
		}
	}
	return errors.New("the configured location device must be paired with chat enabled")
}

func (s *Server) controlLocation(c LocationCommand, now time.Time) (LocationStatus, error) {
	var result LocationStatus
	switch c.Op {
	case "share":
		// The Mac asks only for the owner's own Note to Self. A share for
		// the owner's wife starts from the owner's words at the phone and
		// from nothing on this Mac: any process of this uid can reach the
		// socket, and none of them is the owner.
		if c.To == signalWife {
			return result, errors.New("a share with your wife starts only from your words at your phone")
		}
		if c.To != signalSelf || c.Duration < 5*time.Minute || c.Duration > locationLongest || c.Duration%time.Millisecond != 0 {
			return result, errors.New("use --to self and --for 5m to 24h")
		}
		if s.config.LocationRelay != signalRelay {
			return result, errors.New("Signal live location is not configured")
		}
	case "stop", "status":
		if c.Duration != 0 || c.To != "" {
			return result, errors.New("unexpected location options")
		}
	default:
		return result, errors.New("unknown location operation")
	}
	err := s.locationMaster(func(l *session) error {
		r, err := l.reconcileRequest(now)
		if err != nil {
			return err
		}
		switch c.Op {
		case "share":
			if err := s.locationAllowed(); err != nil {
				return err
			}
			if r.ID != "" && !r.terminal() {
				return errors.New("location already requested or active; use location status or stop")
			}
			r = LocationStatus{
				ID: rand.Text(), Device: l.deviceID(), To: c.To, State: "requested",
				Duration: c.Duration.Milliseconds(), Requested: now.UnixMilli(),
				Deadline: now.Add(locationStartWindow).UnixMilli(),
			}
			err = l.chat.db.Exec(`INSERT INTO location_request
				(request_id, device_id, recipient, duration_ms, requested_at, deadline, state)
				VALUES (?, ?, ?, ?, ?, ?, 'requested')`, r.ID, r.Device, r.To, r.Duration, r.Requested, r.Deadline)
		case "stop":
			if r.ID != "" && !r.terminal() {
				r.State = "ended"
				err = l.saveRequest(r, now)
			}
		}
		result = r
		// Advice is transient. Never persist it as a failure or invalidate a
		// request the phone can still start during the two-minute window.
		if r.State == "requested" && l.chat.watch.waiting == nil && (l.lastChat.IsZero() || now.Sub(l.lastChat) >= locationQuiet) {
			result.Advice = l.openPadAdvice()
		}
		return err
	})
	if err == nil && c.Op != "status" {
		select {
		case s.locationChanged <- struct{}{}:
		default:
		}
		if c.Op == "stop" {
			s.shareLocation()
		}
	}
	if result.terminal() && result.share != "" && now.UnixMilli() < result.Until {
		s.location.mu.Lock()
		f := s.location.shares[result.share]
		result.RelayStopPending = !f.OffHost
		s.location.mu.Unlock()
	}
	return result, err
}

// Rebuild the next expiry from the facts at startup and on change.
// No polling or online phone is needed to end an unanswered request.
func (s *Server) watchLocation(ctx context.Context) {
	// Resume a relay stop interrupted by a service restart, even if
	// the phone stays offline.
	s.location.settle(time.Now())
	for {
		now := time.Now()
		_, err := s.location.note("", nil, nil, now)
		if err != nil {
			log.Printf("location expiry: %v", err)
		}
		s.location.noteNearHome("", nil, nil, now, nil)
		s.shareLocation()
		var r LocationStatus
		if s.config.LocationDevice != "" {
			r, err = s.controlLocation(LocationCommand{Op: "status"}, now)
		}
		var at int64
		if err != nil {
			log.Printf("location request: %v", err)
			at = now.Add(time.Minute).UnixMilli()
		} else if r.ID != "" && !r.terminal() {
			at = r.Deadline
			if at <= now.UnixMilli() || r.State == "sent" {
				at = r.Until
			}
		}
		var expiry <-chan time.Time
		if at = s.location.nextNearHome(s.location.nextDeadline(at)); at != 0 {
			expiry = time.After(time.Until(time.UnixMilli(at)))
		}
		select {
		case <-ctx.Done():
			return
		case <-s.locationChanged:
		case <-expiry:
		}
	}
}

func (r LocationStatus) terminal() bool { return r.State == "failed" || r.State == "ended" }

func (l *session) refreshRequest(now time.Time) error {
	if l.user == nil || l.user.service == nil || l.user.service.config.LocationDevice != l.deviceID() {
		return nil
	}
	_, err := l.reconcileRequest(now)
	return err
}

func (l *session) latestRequest() (LocationStatus, error) {
	for row := range l.chat.db.Rows(`SELECT request_id, device_id, recipient, duration_ms, requested_at, deadline, share_id, until, state, problem
		FROM location_request WHERE device_id = ? ORDER BY pk DESC LIMIT 1`, l.deviceID()) {
		if err := row.Err(); err != nil {
			return LocationStatus{}, err
		}
		return LocationStatus{
			ID: row.Text(0), Device: row.Text(1), To: row.Text(2),
			Duration: row.Int64(3), Requested: row.Int64(4), Deadline: row.Int64(5),
			share: row.Text(6), Until: row.Int64(7), State: row.Text(8), Problem: row.Text(9),
		}, nil
	}
	return LocationStatus{State: "idle"}, nil
}

// The request id is a correlation key, never a credential. The HTTP
// handler has already authenticated the pairing. Check before relay I/O
// and bind exactly one successful mint afterwards, under the same lock
// as stop. A delayed or replayed replica cannot override a cancellation.
func (s *Server) authorizeLocation(device string, req locationCreate, bind bool) error {
	if device != s.config.LocationDevice || s.locationAllowed() != nil {
		return errRequest
	}
	if req.Request == "" {
		return nil // the owner asked at the phone itself
	}
	if req.To == signalWife {
		return errRequest // never on the Mac's request
	}
	return s.locationMaster(func(l *session) error {
		r, err := l.latestRequest()
		if err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		start := req.Until - r.Duration
		// Bound the end against the Mac clock as well as the device's.
		// The two wall clocks need not agree to the millisecond.
		const skew = 5 * time.Second
		// A request from the Mac is for Note to Self only, whatever an
		// older row or a mint says (controlLocation).
		if r.State != "requested" || r.To != signalSelf || (locationFact{To: req.To}).role() != signalSelf || r.ID != req.Request || r.share != "" || now >= r.Deadline ||
			start < r.Requested-skew.Milliseconds() || start >= r.Deadline || start > now+skew.Milliseconds() {
			return errRequest
		}
		if !bind {
			return nil
		}
		return l.chat.db.Exec("UPDATE location_request SET share_id = ?, until = ? WHERE request_id = ?", req.ID, req.Until, r.ID)
	})
}

var errRequest = errors.New("location request is no longer valid")

// Stop the relay even if the phone went offline after mint. Only the
// authenticated mint can supply r.share, never a device result row.
func (l *session) saveRequest(r LocationStatus, now time.Time) error {
	if r.terminal() && r.share != "" && now.UnixMilli() < r.Until {
		if _, err := l.location.note("local", nil, map[string]int64{r.share: now.UnixMilli()}, now); err != nil {
			return err
		}
		l.location.settle(now)
	}
	return l.chat.db.Exec(`UPDATE location_request SET state = ?, problem = ?
		WHERE request_id = ?`, r.State, r.Problem, r.ID)
}

// A request and a finished Signal attempt are distinct facts. Neither
// minting nor the presence of an envelope means Signal accepted the link.
func (l *session) reconcileRequest(now time.Time) (LocationStatus, error) {
	r, err := l.latestRequest()
	if err != nil || r.ID == "" || r.terminal() {
		return r, err
	}
	before := r
	facts, _ := l.location.snapshot()
	f := facts[r.share]
	if l.device != nil && l.hasDeviceColumns("location_attempt", "request_id", "failure") {
		for row := range l.device.db.Rows("SELECT failure FROM location_attempt WHERE request_id = ?", r.ID) {
			if err := row.Err(); err != nil {
				return r, err
			}
			switch row.Text(0) {
			case "":
			case "unsupported":
				r.Problem = "Update Jevons on the Fold to share."
			case "busy":
				r.Problem = "The Fold is already sharing."
			case "permission":
				r.Problem = "Allow location access on the Fold."
			case "background":
				r.Problem = "Open Jevons on the Fold and retry. To start while locked, choose Settings > Apps > Jevons > Permissions > Location > Allow all the time."
			case "foreground":
				r.Problem = "Android did not let the share start. Open Jevons on the Fold and try again."
			case "storage":
				r.Problem = "The Fold could not save the share."
			default:
				r.Problem = "The Fold could not start the share. Check the phone."
			}
		}
	}
	switch {
	case r.Problem != "":
		r.State = "failed"
	case f.StoppedBy == stoppedUnsent && f.Signal != nil:
		r.State, r.Problem = "failed", f.Signal.Problem
	case f.StoppedAt > 0 || (r.Until > 0 && now.UnixMilli() >= r.Until):
		r.State = "ended"
	case f.Signal != nil && f.Signal.FinishedAt != 0:
		if f.Signal.Problem != "" {
			r.State, r.Problem = "failed", f.Signal.Problem
		} else {
			r.State = "sent"
		}
	case f.Signal != nil:
		r.State = "sharing"
	case now.UnixMilli() >= r.Deadline:
		r.State, r.Problem = "failed", "The share did not start in time. "+l.openPadAdvice()
	case f.StartedAt != 0:
		r.State = "sharing"
	}
	if r != before {
		err = l.saveRequest(r, now)
	}
	return r, err
}
