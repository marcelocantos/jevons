// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"log"
)

// No reply is spoken while the owner is speaking, on any device (2026-12-24:
// "It's the one human brain doing all the speaking"). The `replies`
// capability row says so to each pad: unavailable while the Mac takes
// dictation (macmic.go) or another pad says its owner is composing by voice
// (the `words` of its pad_state `dictating` row, voice.luau). The pad judges
// its own dictation itself.

// repliesReason is what a held pad's row says.
const repliesReason = "dictation"

// ownerWords says whether l's device reports its owner composing by voice.
// The caller holds l.mu.
func (l *session) ownerWords() (bool, error) {
	if l.closed || l.device == nil || !l.hasTable(l.device, "pad_state") {
		return false, nil
	}
	for row := range l.device.db.Rows("SELECT value FROM pad_state WHERE key = 'dictating' LIMIT 1") {
		var v struct {
			Words bool `json:"words"`
		}
		// A pad from before `words` holds nobody else's replies.
		if err := json.Unmarshal([]byte(row.Text(0)), &v); err != nil {
			log.Printf("dictating row: %v", err)
		}
		return v.Words, row.Err()
	}
	return false, nil
}

// noteOwnerWords keeps what l's device last said among the server's
// speakers, and reports a change. The caller holds l.mu.
func (l *session) noteOwnerWords() (bool, error) {
	words, err := l.ownerWords()
	if err != nil || l.user == nil {
		return false, err
	}
	if words {
		_, was := l.user.service.speakers.LoadOrStore(l, true)
		return !was, nil
	}
	_, was := l.user.service.speakers.LoadAndDelete(l)
	return was, nil
}

// speakingElsewhere says whether another pad than self reports its owner
// composing. It takes no lock: a row is built with a session's lock held, and
// with the registry's too while the session is being made.
func (s *Server) speakingElsewhere(self *session) bool {
	found := false
	s.speakers.Range(func(o, _ any) bool {
		found = o.(*session) != self
		return !found
	})
	return found
}

// repliesRecord is l's `replies` capability: whether a reply may start on it.
func (s *Server) repliesRecord(l *session) record {
	if s.macMic.record()["available"] == false || s.speakingElsewhere(l) {
		return record{"available": false, "reason": repliesReason}
	}
	return record{"available": true}
}

// shareReplies writes the fact into each open pad's chat database. The caller
// holds no session's lock.
func (s *Server) shareReplies() {
	for l := range s.eachOpenSession() { // l.mu held, session open
		if err := l.writeCapability(); err != nil {
			log.Printf("share held replies: %v", err)
		}
	}
}
