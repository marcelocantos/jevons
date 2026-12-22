// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/marcelocantos/jevons/internal/liveloc"
)

const (
	signalRelay       = "https://share-relay.open-share-host.workers.dev"
	signalUnknown     = "Delivery unconfirmed. Check Signal Note to Self."
	signalUnavailable = "Signal sender unavailable on the Mac."

	// Who a link can go to over Signal: the owner's own Note to Self, and
	// one person the owner pinned at the Mac in the Signal sender, which holds
	// who that is and refuses anyone else. This service knows the role and
	// never the name. There is no third role.
	signalSelf = "self"
	signalWife = "wife"
	// What a pad shows for the pinned person, and what stopped a share that
	// did not reach them.
	wifeShown      = "your wife"
	stoppedUnsent  = "signal"
	signalNotHers  = "Choose your wife at the Mac first. It is a one-time step."
	signalNotAsked = "Only your words at your phone can share your location with your wife."
	signalUnsure   = "The link may not have arrived, so sharing was stopped. Check your chat, then ask again."
)

func signalRole(to string) bool { return to == signalSelf || to == signalWife }

type signalDelivery struct {
	AttemptedAt int64  `json:"attempted_at"`
	FinishedAt  int64  `json:"finished_at,omitempty"`
	Problem     string `json:"problem,omitempty"`
}

// Only the real server wires this function. The lab has no route to Signal.
func runSignal(ctx context.Context, request []byte) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "/usr/local/libexec/jevons-signal-helper", "send")
	cmd.Stdin = bytes.NewReader(request)
	cmd.WaitDelay = time.Second
	return cmd.Output()
}

// Android seals only for a share to one of the two roles, and for that role
// alone: the role stated at mint opens it, so neither can become the other. The token from the
// authenticated mint never enters the pad database. Reconstruct the link
// from validated components, never a URL supplied by a device.
func signalLink(id string, f locationFact, sealed string) string {
	b64 := base64.RawURLEncoding.Strict()
	if len(sealed) != b64.EncodedLen(12+32+16) || len(f.Write) != b64.EncodedLen(32) {
		return ""
	}
	blob, err := b64.DecodeString(sealed)
	if err != nil {
		return ""
	}
	token, err := b64.DecodeString(f.Write)
	if err != nil {
		return ""
	}
	key, err := hkdf.Key(sha256.New, token, nil, "jevons-live-location/v1/signal-"+f.role(), 32)
	if err != nil {
		return ""
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return ""
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return ""
	}
	secret, err := aead.Open(nil, nil, blob, []byte(id+":"+strconv.FormatInt(f.Until, 10)))
	if err != nil {
		return ""
	}
	share, err := liveloc.FromSecret(secret)
	// The envelope opens only under the minted write token, and the opened
	// secret must name this share. The token is not a function of the secret.
	if err != nil || share.ID != id {
		return ""
	}
	return share.Link(signalRelay)
}

// Save the attempt before the irreversible call. Even a crash after Signal
// accepted it but before we saved the outcome must never cause another send.
func (s *sharedLocation) signal(device, id, sealed string, now time.Time, changed func()) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.shares[id]
	if !ok || f.Device != device || f.Recipient == "" || f.Signal != nil || f.StoppedAt != 0 || f.Until <= now.UnixMilli() {
		return false
	}
	d := &signalDelivery{AttemptedAt: now.UnixMilli()}
	f.Signal = d
	s.shares[id] = f
	s.version++
	link := signalLink(id, f, sealed)
	switch {
	case s.sendSignal == nil || s.path == "" || s.relay != signalRelay:
		d.Problem = signalUnavailable
	case !signalRole(f.role()) || !f.Minted || link == "":
		d.Problem = "The Mac could not verify this share."
	case f.role() == signalWife && f.FromMac:
		// Hers only on the owner's words at the phone, never a Mac request.
		d.Problem = signalNotAsked
	}
	if d.Problem != "" {
		d.FinishedAt = d.AttemptedAt
		s.unsent(id, now)
	}
	if s.path == "" {
		return true
	}
	if err := save(s.path, s.shares); err != nil {
		log.Printf("location: cannot record Signal attempt: %v", err)
		d.Problem, d.FinishedAt = "The Mac could not save the Signal request.", d.AttemptedAt
		s.unsent(id, now)
	}
	if d.Problem != "" {
		return true
	}
	// No pad or location lock is held over the sender's network calls.
	go func() {
		request, err := json.Marshal(record{"template": "live_location", "recipient": f.role(), "until_ms": f.Until, "link": link})
		problem := signalUnknown
		if err == nil {
			// The sender bounds prepare and submit at 30s each. Allow
			// another phase for opening, closing and auditing the store.
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			out, runErr := s.sendSignal(ctx, request)
			cancel()
			problem = signalProblem(f.role(), out, runErr)
		}
		s.mu.Lock()
		d.Problem, d.FinishedAt = problem, time.Now().UnixMilli()
		s.version++
		if problem != "" {
			s.unsent(id, time.Now())
		}
		if err := save(s.path, s.shares); err != nil {
			log.Printf("location: cannot record Signal result: %v", err)
		}
		s.mu.Unlock()
		s.settle(time.Now())
		if changed != nil {
			changed()
		}
	}()
	return true
}

// Whatever kept the link from her, the share ends with it: a phone giving
// out a position no one was sent is not sharing, and must not look it.
// The caller holds s.mu. Note to Self keeps running without its link, as it
// always has: only the owner was to see it.
func (s *sharedLocation) unsent(id string, now time.Time) {
	f := s.shares[id]
	if f.role() != signalWife || f.StoppedAt != 0 {
		return
	}
	f.StoppedAt, f.StoppedBy = now.UnixMilli(), stoppedUnsent
	s.shares[id] = f
	s.version++
	s.notify()
}

// signalProblem says what became of a send, in words for the owner.
func signalProblem(to string, out []byte, err error) string {
	if to != signalWife {
		return signalSelfProblem(out, err)
	}
	if err == nil && string(bytes.TrimSpace(out)) == `"sent"` {
		return ""
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
		return signalUnavailable
	}
	var response struct {
		Refused string `json:"refused"`
	}
	if json.Unmarshal(out, &response) != nil {
		return signalUnsure
	}
	switch response.Refused {
	case "limit":
		return "You have shared with her three times in 24 hours, the most allowed."
	// A sender from before she could be chosen calls the request malformed.
	case "no_policy", "untrusted_policy", "invalid_policy", "recipient", "malformed":
		return signalNotHers
	case "identity_changed":
		return "Her Signal safety number changed. Check it with her, then choose her again at the Mac."
	case "unavailable":
		return "The Mac could not reach Signal."
	case "duplicate", "":
		return signalUnsure
	default:
		return "Signal refused this share."
	}
}

// Never forward command output or errors (which may contain the link).
func signalSelfProblem(out []byte, err error) string {
	if err == nil && string(bytes.TrimSpace(out)) == `"sent"` {
		return ""
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
		return signalUnavailable
	}
	var response struct {
		Refused string `json:"refused"`
	}
	if json.Unmarshal(out, &response) != nil {
		return signalUnknown
	}
	switch response.Refused {
	case "limit":
		return "Signal's three-share daily limit was reached."
	case "no_policy", "untrusted_policy", "invalid_policy", "recipient":
		return "Check the Mac's Note to Self policy."
	case "identity_changed":
		return "Signal identity changed. Check the Mac's policy."
	case "unavailable":
		return signalUnavailable
	case "duplicate", "":
		return signalUnknown
	default:
		return "Signal refused this share."
	}
}
