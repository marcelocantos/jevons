// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"log"
	"sync"
	"time"
)

// The Mac's own dictation (Wispr Flow into T3 Code, the owner, 2026-12-23: "I
// forgot that I had the microphone turned on on Jevons") is a fact the service
// keeps for every pad: while another app on this Mac has the microphone open,
// the `listening` capability row says it is not available, and why. The pad
// holds its open microphone on that row (voice.luau, turn.luau) and goes on
// by itself when the row says available again. The row is shared state, not a
// request: the source (a probe of CoreAudio, which the service is handed)
// raises and clears it, and every pad reads the one fact.

// macMicPoll is how often the probe is read; macMicQuiet is how long the Mac's
// microphone must stay free before the fact is cleared, so a dictation key
// let go and pressed again, or a word's gap, does not hand the pad the
// microphone for an instant and take it back.
const (
	macMicPoll  = 200 * time.Millisecond
	macMicQuiet = 1500 * time.Millisecond
)

// macDictationReason is what a pad says while the fact stands.
const macDictationReason = "Mac dictation"

// MacMicReading is what the probe saw: whether an app other than Jevons has
// the Mac's microphone open, and its name when the system tells it.
type MacMicReading struct {
	Active bool
	App    string
}

// macMicState is the fact as the service keeps it. It raises on the first
// reading that shows another app recording and clears only after macMicQuiet
// of readings that do not.
type macMicState struct {
	mu     sync.Mutex
	active bool
	since  time.Time // when the fact was raised
	app    string
	quiet  time.Time // when the readings last stopped showing a recording; zero while they do
}

// observe takes a reading at now and says whether the fact changed.
func (m *macMicState) observe(r MacMicReading, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.Active {
		m.quiet = time.Time{}
		if m.active && (r.App == "" || r.App == m.app) {
			return false
		}
		wasActive := m.active
		m.active = true
		if r.App != "" {
			m.app = r.App
		}
		if !wasActive {
			m.since = now
		}
		return true
	}
	if !m.active {
		return false
	}
	if m.quiet.IsZero() {
		m.quiet = now
	}
	if now.Sub(m.quiet) < macMicQuiet {
		return false
	}
	m.active, m.app, m.quiet, m.since = false, "", time.Time{}, time.Time{}
	return true
}

// record is the capability row for it.
func (m *macMicState) record() record {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.active {
		return record{"available": true}
	}
	r := record{"available": false, "reason": macDictationReason, "since": m.since.Unix()}
	if m.app != "" {
		r["app"] = m.app
	}
	return r
}

// listeningRecord is the `listening` capability: whether this pad may keep
// its microphone open for the owner while the Mac does not.
func (s *Server) listeningRecord() record { return s.macMic.record() }

// UseMacMic reads probe until ctx ends and keeps the fact in every pad's
// capability rows. A probe that errors is read as nothing recording, and its
// first error is logged once.
func (s *Server) UseMacMic(ctx context.Context, probe func() (MacMicReading, error)) {
	go func() {
		timer := time.NewTicker(macMicPoll)
		defer timer.Stop()
		failed := false
		for {
			r, err := probe()
			if err != nil {
				if !failed {
					log.Printf("mac microphone probe: %v", err)
				}
				failed, r = true, MacMicReading{}
			} else {
				failed = false
			}
			if s.macMic.observe(r, time.Now()) {
				s.shareMacMic()
			}
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
		}
	}()
}

// shareMacMic writes the fact into each open pad's chat database.
func (s *Server) shareMacMic() {
	// Said once a change, for whoever asks why a pad paused.
	if r := s.macMic.record(); r["available"] == false {
		log.Printf("mac microphone: another app is recording (%v): pads hold their microphones", r["app"])
	} else {
		log.Printf("mac microphone: free: pads may listen")
	}
	for l := range s.eachOpenSession() { // l.mu held, session open
		err := l.writeCapability()
		if err != nil {
			log.Printf("share mac microphone: %v", err)
		}
	}
}
