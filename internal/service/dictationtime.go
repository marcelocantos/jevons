// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"log"
	"net/http"
	"net/netip"
	"time"
)

// began is when this service process started. A lab session has no device
// record to keep a cursor in; for it, a row from before the process
// started is not news.
var began = time.Now()

// How quickly a dictation's first words came is a fact of the pad's own
// database (`dictation`, facts.luau): milliseconds from the tap to the
// first word, the route (direct to the provider, or relayed through the
// Mac) and whether the direct key was kept warm. The pad writes it as
// state; the service logs each one once, so real-device figures sit beside
// the lab's (the Overseer, 2026-12-15: direct voice exists to make
// dictation start faster). The service's copy of a pad's database is
// rebuilt from the pad on every start, so how far the log has got is kept
// with the device (DictationTimeAt, DictationEndAt), as for the pad's
// other lines (padvoice.go): a restart neither repeats a dictation nor
// drops one that ended while the service was down. The caller holds l.mu.
func (l *session) logDictationTimes() error {
	if l.device == nil || !l.hasDeviceColumns("dictation", "pk", "id", "started_at", "route", "warm_key", "first_words_ms") {
		return nil
	}
	device := "lab"
	timeAt, endAt := began.UnixMilli()-1, began.UnixMilli()-1
	if l.user != nil {
		device = l.user.dev.ID
		timeAt, endAt = l.user.state.DictationTimeAt, l.user.state.DictationEndAt
	}
	// A line dated ahead of the clock is left until the clock reaches it
	// (aheadOfClock): it is not voiced as a timing or an outcome, it is
	// named in the log by aheadOfClock (once a row a session, and at most four
	// lines of a kind, then one saying more are not logged), and it does not
	// move the cursors, or it would hide every later line. A cursor an earlier service left past the clock is
	// brought back (settledCursor).
	now := time.Now()
	storedTime, storedEnd := timeAt, endAt
	timeAt, endAt = settledCursor(timeAt, now), settledCursor(endAt, now)
	newTime, newEnd := timeAt, endAt
	defer func() {
		if l.user == nil || (newTime == storedTime && newEnd == storedEnd) {
			return
		}
		l.user.state.DictationTimeAt, l.user.state.DictationEndAt = newTime, newEnd
		if err := l.user.persist(); err != nil {
			log.Printf("could not record how far device %s's dictations are logged: %v", device, err)
		}
	}()
	rows := l.device.db.Rows(`SELECT pk, id, started_at, route, warm_key, first_words_ms FROM dictation
		WHERE pk > ? AND first_words_ms IS NOT NULL ORDER BY pk`, l.dictationSeen)
	for r := range rows {
		if err := r.Err(); err != nil {
			return err
		}
		l.dictationSeen = r.Int64(0)
		if r.Int64(2) <= timeAt {
			continue
		}
		if l.aheadOfClock("dictation timing", r.Text(1), r.Int64(2), now) {
			continue
		}
		newTime = max(newTime, r.Int64(2))
		warm := "unknown"
		if !r.IsNull(4) {
			warm = map[bool]string{true: "yes", false: "no"}[r.Int64(4) != 0]
		}
		log.Printf("voice timing: device %s dictation %s route=%s warm_key=%s first_words_ms=%d",
			device, r.Text(1), r.Text(3), warm, r.Int64(5))
	}
	// How each dictation ended, once it has: a failure says what failed, so
	// a dictation that dies on a device is never silent. One listen runs at a
	// time and the pad closes any still open before it starts the next, so
	// dictations end in rowid order.
	if !l.hasDeviceColumns("dictation", "ended_at", "outcome", "problem") {
		return nil
	}
	ends := l.device.db.Rows(`SELECT pk, id, ended_at, outcome, problem, route, started_at FROM dictation
		WHERE pk > ? AND ended_at IS NOT NULL AND outcome IS NOT NULL ORDER BY pk`, l.dictationEnded)
	for r := range ends {
		if err := r.Err(); err != nil {
			return err
		}
		l.dictationEnded = r.Int64(0)
		if r.Int64(2) <= endAt {
			continue
		}
		if l.aheadOfClock("dictation end", r.Text(1), r.Int64(2), now) {
			continue
		}
		newEnd = max(newEnd, r.Int64(2))
		// The way the words went and how long the listen lasted say where a
		// failure belongs: the pad's link to the Mac, or the provider's
		// stream (the route is the first words' when there were any, else
		// the failure's). Codes and times only.
		route := "unknown"
		if !r.IsNull(5) {
			route = r.Text(5)
		}
		listened := r.Int64(2) - r.Int64(6)
		if r.IsNull(4) {
			log.Printf("voice outcome: device %s dictation %s outcome=%s route=%s listened_ms=%d", device, logField(r.Text(1)), logField(r.Text(3)), logField(route), listened)
		} else {
			log.Printf("voice outcome: device %s dictation %s outcome=%s route=%s listened_ms=%d problem=%q", device, logField(r.Text(1)), logField(r.Text(3)), logField(route), listened, logCut(r.Text(4)))
		}
	}
	return nil
}

// deploymentDictation exposes only a local busy decision. Never wait on
// the session mutex while holding the registry lock.
func (s *Server) deploymentDictation(w http.ResponseWriter, r *http.Request) {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || !peer.Addr().Unmap().IsLoopback() || r.Header.Get("X-Forwarded-For") != "" {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	sessions := make([]*session, 0, len(s.sessions))
	for _, l := range s.sessions {
		sessions = append(sessions, l)
	}
	s.mu.Unlock()
	for _, l := range sessions {
		busy, err := l.dictating()
		if err != nil {
			log.Printf("deployment dictation check: %v", err)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if busy {
			w.WriteHeader(http.StatusConflict)
			return
		}
	}
	// A restart settles every owner message still on its way to T3 as
	// "Couldn't confirm this message arrived" (Server start, words.hold), so
	// a send in flight holds a deployment as a dictation does. On 2026-12-22
	// at 18:59:41 an install restarted the service 2 s after the owner's
	// spoken message, and the owner had to send it again.
	if s.words != nil {
		sending, err := s.words.waiting("")
		if err != nil {
			log.Printf("deployment dictation check: %v", err)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if sending {
			w.WriteHeader(http.StatusConflict)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// A turn spans the recogniser's individual sessions, including redials
// and the interval between microphone close and the last words.
func (l *session) dictating() (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.device == nil {
		return false, nil
	}
	for row := range l.device.db.Rows("SELECT 1 FROM pad_state WHERE key = 'dictating' LIMIT 1") {
		return true, row.Err()
	}
	// Older pads report hosted sessions only.
	if l.hasDeviceColumns("dictation", "outcome", "ended_at") {
		for row := range l.device.db.Rows("SELECT 1 FROM dictation WHERE outcome = 'listening' AND ended_at IS NULL LIMIT 1") {
			return true, row.Err()
		}
	}
	return false, nil
}
