// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"log"
	"math/rand/v2"
	"strings"

	"github.com/marcelocantos/jevons/internal/voice"
	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

const expertVoiceSource = "expert_voice"

// assignExpertVoices fills only missing choices. Every active thread reserves
// its existing voice before we pick one for a new binding. Inactive choices
// stay in remembered, so binding the same thread again restores its voice.
func (f *rememberedFacts) assignExpertVoices(threads []string) error {
	if len(threads) == 0 {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	google := voice.Google{}
	overseer := google.DefaultVoice()
	for r := range f.db.Rows(`SELECT json_extract(value, '$') FROM remembered
		WHERE device = '' AND source = ? AND key = 'voice'`, voiceSettings) {
		if err := r.Err(); err != nil {
			return err
		}
		if google.VoiceValid(r.Text(0)) {
			overseer = r.Text(0)
		}
	}
	locale, _, _ := strings.Cut(overseer, "-Chirp3-HD-")
	overseerName := google.VoiceLabel(overseer)
	var pool []string
	for _, v := range google.Voices() {
		if strings.HasPrefix(v, locale+"-") && google.VoiceLabel(v) != overseerName {
			pool = append(pool, v)
		}
	}
	assigned := make(map[string]bool, len(threads))
	used := make(map[string]bool, len(threads))
	for r := range f.db.Rows(`SELECT key, json_extract(value, '$.voice')
		FROM remembered
		WHERE device = '' AND source = ? AND key IN (SELECT value FROM json_each(?))`,
		expertVoiceSource, encoded(threads)) {
		if err := r.Err(); err != nil {
			return err
		}
		assigned[r.Text(0)] = true
		used[google.VoiceLabel(r.Text(1))] = true
	}
	var choices []rememberedRow
	for _, thread := range threads {
		if assigned[thread] {
			continue
		}
		var available []string
		for _, candidate := range pool {
			if !used[google.VoiceLabel(candidate)] {
				available = append(available, candidate)
			}
		}
		if len(available) == 0 {
			available = pool
		}
		chosen := available[rand.IntN(len(available))]
		assigned[thread], used[google.VoiceLabel(chosen)] = true, true
		// A default has no owner decision time. A choice from either pad
		// supersedes it and is ordered by the time of the owner's tap.
		choices = append(choices, rememberedRow{key: thread, value: encoded(record{"thread_id": thread, "voice": chosen, "at": 0})})
	}
	if len(choices) == 0 {
		return nil
	}
	if err := inTx(f.db, func(tx *sqlpipe.Tx) error {
		for _, c := range choices {
			if err := tx.Exec(`INSERT INTO remembered (device, source, key, value, at) VALUES ('', ?, ?, ?, 0)`,
				expertVoiceSource, c.key, c.value); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	f.version++
	return nil
}

// replyVoice resolves the same owner-wide choice for the direct grant and
// relay, even if the requesting device has yet to see the latest projection.
func (l *session) replyVoice(thread, overseer string) string {
	google := voice.Google{}
	if thread == overseer || l.user == nil {
		if chosen, _ := l.voice["voice"].(string); chosen != "" {
			return chosen
		}
		return google.DefaultVoice()
	}
	for r := range l.user.service.ownerDB.Rows(`SELECT json_extract(value, '$.voice')
		FROM remembered
		WHERE device = '' AND source = ? AND key = ?`, expertVoiceSource, thread) {
		if err := r.Err(); err != nil {
			log.Printf("speech: could not read the expert voice: %v", err)
			return ""
		}
		return r.Text(0)
	}
	return ""
}
