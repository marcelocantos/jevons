// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/marcelocantos/jevons/internal/voice"
)

// A warm key is a Soniox key the service makes ahead of a tap and keeps on
// the Mac, so a dictation's credential is one round trip to the Mac, not a
// key request to Soniox as well (the Overseer, 2026-12-14). A device's host
// says, while dictation is likely, that it is ({"kind":"recognition"} with
// no session, about every 20 s); the service keeps one key ready for that
// device and replaces it before it can no longer open a stream. The key
// leaves the Mac only as a tap's own credential, which counts against the
// device's keys like any other (keysAt), with the start message made at the
// tap. A warm key never handed over exposes nothing: it never left the Mac.
//
// Key requests: Soniox limits temporary-key requests per minute, per
// project and per organisation, at a value set in its Console (Limits)
// that its documentation does not state. While dictation is likely, a
// device costs at most one warm key per note (three a minute), plus one
// at a tap that finds no warm key fresh enough; a device at its cap costs
// none. Two devices make at most about eight a minute.

// warmFresh is how old a warm key may be when it is handed over: its stream
// must open within voice.GrantOpenWindow of its mint, and a host on a slow
// link needs time to connect, so it goes with at least minOpenLeft of that
// window left. An older one is dropped and the tap's key is made fresh.
const warmFresh = voice.GrantOpenWindow - minOpenLeft

const minOpenLeft = 15 * time.Second

// rewarmAfter is when a "dictation likely" note replaces the warm key, so
// one younger than warmFresh is always ready while the notes keep coming.
const rewarmAfter = 8 * time.Second

// likelyFor is how long one "dictation likely" note keeps the device warm.
const likelyFor = 45 * time.Second

type warmKey struct {
	grant  voice.Grant
	minted time.Time
}

// warmBackoff is how long warm keys pause for a device after Soniox
// refuses one: a refusal (a rate limit, an outage) is not answered by
// asking again at every note. A tap meanwhile asks for its own key.
const warmBackoff = time.Minute

// warmBook holds each device's warm key, in memory only.
type warmBook struct {
	mu      sync.Mutex
	keys    map[string]*warmKey
	likely  map[string]time.Time
	minting map[string]bool
	// failed is when Soniox last refused a device's warm key, cleared when
	// one is made; a run of refusals is logged once, at its first.
	failed map[string]time.Time
}

// warm records that dictation is likely on device and, unless a fresh
// enough key is ready or already being made, makes one. The caller has
// checked the device and paced the note.
func (s *Server) warm(ctx context.Context, device string) {
	w := &s.warmKeys
	now := time.Now()
	w.mu.Lock()
	if w.keys == nil {
		w.keys, w.likely, w.minting, w.failed = map[string]*warmKey{}, map[string]time.Time{}, map[string]bool{}, map[string]time.Time{}
	}
	w.likely[device] = now.Add(likelyFor)
	k := w.keys[device]
	failed, refused := w.failed[device]
	if w.minting[device] || (k != nil && now.Sub(k.minted) < rewarmAfter) || (refused && now.Sub(failed) < warmBackoff) {
		w.mu.Unlock()
		return
	}
	w.minting[device] = true
	w.mu.Unlock()

	// A device at its cap dictates through the relay: a key made for it
	// would never leave the Mac, and would cost a key request.
	seconds := 0
	if s.liveKeys(device) < maxLiveKeys {
		seconds = min(maxDictationSeconds, s.secondsLeft())
	}
	var made *warmKey
	var err error
	if seconds >= 1 {
		provider := s.granter
		if provider == nil {
			provider = voice.Soniox{}
		}
		// Made whether or not the host that sent the note stays to hear
		// the answer: the key is for its next tap.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
		// Its age counts from the request, since Soniox's open window may
		// start any time before its answer arrives.
		asked := time.Now()
		// The start message is made at the tap, so this key's carries nothing.
		var g voice.Grant
		g, err = provider.Grant(ctx, s.config.Soniox, &voice.GrantArgs{MaxSeconds: seconds})
		cancel()
		if err == nil {
			made = &warmKey{grant: g, minted: asked}
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.minting[device] = false
	if err != nil {
		// Silent to the host, which asks for its own key at the tap.
		if _, already := w.failed[device]; !already {
			log.Printf("voice: warm keys for device %s pause: %v; tried again at most once a minute", device, err)
		}
		w.failed[device] = time.Now()
	} else if made != nil {
		delete(w.failed, device)
	}
	if made != nil && time.Now().Before(w.likely[device]) {
		w.keys[device] = made
		// A key request, so said like every other; no key material.
		log.Printf("voice: warm key ready for device %s (%d s)", device, made.grant.MaxSeconds)
	}
}

// takeWarm is device's warm key for a dictation held for seconds, taken
// out of the book (a key opens one stream), or nil when none is fresh or
// it would allow a longer stream than the hold.
func (s *Server) takeWarm(device string, seconds int) *voice.Grant {
	w := &s.warmKeys
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now()
	for d, k := range w.keys {
		if now.Sub(k.minted) >= warmFresh || now.After(w.likely[d]) {
			delete(w.keys, d)
		}
	}
	for d, until := range w.likely {
		if now.After(until) && !w.minting[d] {
			delete(w.likely, d)
			delete(w.minting, d)
		}
	}
	k := w.keys[device]
	delete(w.keys, device)
	// Soniox's own expiry too: a key goes with minOpenLeft to open its
	// stream, however its age was counted.
	if k == nil || k.grant.MaxSeconds != seconds || time.Until(k.grant.Expires) < minOpenLeft {
		return nil
	}
	g := k.grant
	return &g
}
