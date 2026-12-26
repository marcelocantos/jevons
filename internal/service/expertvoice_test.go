// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/marcelocantos/jevons/internal/voice"
)

func TestExpertVoicesUseAvailableVoicesAndRememberThreadIDs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "owner.db")
	open := func() *rememberedFacts {
		t.Helper()
		db, err := openOwnerDB(path, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if db != nil {
				_ = db.Close()
			}
		})
		return &rememberedFacts{db: db, mu: &sync.Mutex{}}
	}
	facts := open()
	google := voice.Google{}
	overseer := "en-GB-Chirp3-HD-Kore"
	if err := facts.importVoice(record{"voice": overseer}, 1); err != nil {
		t.Fatal(err)
	}
	var pool, threads []string
	for _, candidate := range google.Voices() {
		if strings.HasPrefix(candidate, "en-GB-") && candidate != overseer {
			pool = append(pool, candidate)
			threads = append(threads, "expert-"+google.VoiceLabel(candidate))
		}
	}
	read := func(f *rememberedFacts) map[string]string {
		t.Helper()
		choices := map[string]string{}
		for r := range f.db.Rows(`SELECT key, json_extract(value, '$.voice') FROM remembered WHERE device = '' AND source = ?`, expertVoiceSource) {
			if err := r.Err(); err != nil {
				t.Fatal(err)
			}
			choices[r.Text(0)] = r.Text(1)
		}
		return choices
	}
	if err := facts.assignExpertVoices(append(slices.Clone(threads), threads[0], "overflow")); err != nil {
		t.Fatal(err)
	}
	first := read(facts)
	used := map[string]bool{}
	for _, thread := range threads {
		chosen := first[thread]
		if used[chosen] || !slices.Contains(pool, chosen) {
			t.Fatalf("voice %q must still be available for %s", chosen, thread)
		}
		used[chosen] = true
	}
	if !slices.Contains(pool, first["overflow"]) {
		t.Fatal("overflow must reuse a provider voice distinct from the Overseer")
	}
	if err := facts.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := open()
	// Reverse the topic order, leave some experts inactive, and bind an old
	// expert twice. Their choices are still attached to each stable thread.
	slices.Reverse(threads)
	if err := reopened.assignExpertVoices([]string{threads[0], threads[1], threads[0]}); err != nil {
		t.Fatal(err)
	}
	after := read(reopened)
	for id, want := range first {
		if after[id] != want {
			t.Fatalf("%s changed from %q to %q", id, want, after[id])
		}
	}
}
