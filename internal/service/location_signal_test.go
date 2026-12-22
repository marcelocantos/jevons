// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/liveloc"
)

// relay/vectors.json[0], sealed by Android's LiveLocSealTest.
const androidEnvelope = "oKCgoKCgoKCgoKCg-Ey-5aUIvUUnFwIwSbHjbGRNyLmLVdc6ywyZC84Ccb_PKm86Thm03NKwa7WnVMFx"
const vectorUntil = int64(1797663600000)

// fixtureWrite is the token that androidEnvelope was sealed under. It is
// not a derivation of the secret. FromSecret must not produce it.
const fixtureWrite = "pwxlTCi5k9zDhA0BAr03qLb3TaHeJRrqkrpkxAC4QKM"

func shareFromVectorSecret(t *testing.T) liveloc.Share {
	t.Helper()
	share, err := liveloc.FromSecret(bytes.Repeat([]byte{0x11}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if share.Write != "" {
		t.Fatal("the secret yielded a write token")
	}
	share.Write = fixtureWrite
	return share
}

func TestLocationSignal(t *testing.T) {
	for _, tc := range []struct{ out, problem string }{
		{`"sent"`, ""},
		{`{"refused":"limit"}`, "daily limit"},
		{`"unknown"`, "unconfirmed"},
		{"unexpected private text", "unconfirmed"},
	} {
		t.Run(tc.out, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "shares.json")
			now := time.UnixMilli(vectorUntil).Add(-time.Hour)
			share := shareFromVectorSecret(t)
			ddl := deviceDDL + "\n" + locationDDL + `
                CREATE TABLE location_signal (pk INTEGER PRIMARY KEY, share_id TEXT NOT NULL UNIQUE, sealed_secret TEXT NOT NULL);`
			phone := clientLink(t, ddl, true)
			phone.write(t, "INSERT INTO location_signal (share_id, sealed_secret) VALUES (?, ?)", share.ID, androidEnvelope)
			var calls atomic.Int32
			done := make(chan struct{}, 2)
			open := func() *session {
				loc, err := openLocation(file, signalRelay)
				if err != nil {
					t.Fatal(err)
				}
				// The sealed deadline is in the past on the wall clock, so
				// opening forgets the write token. This test's clock is an
				// hour before that deadline. Put the minted token back.
				if fact, ok := loc.shares[share.ID]; ok && fact.Until == vectorUntil {
					fact.Write = fixtureWrite
					loc.shares[share.ID] = fact
				}
				loc.sendSignal = func(_ context.Context, body []byte) ([]byte, error) {
					calls.Add(1)
					var req struct {
						Recipient, Template, Link string
						Until                     int64 `json:"until_ms"`
					}
					if json.Unmarshal(body, &req) != nil || req.Recipient != "self" || req.Template != "live_location" || req.Until != vectorUntil || req.Link != share.Link(signalRelay) {
						t.Error("wrong sender input")
					}
					// Reopen the on-disk attempt before returning the result:
					// this is the crash window after the irreversible operation.
					restarted, err := openLocation(file, signalRelay)
					if err != nil {
						t.Error(err)
					} else {
						restarted.sendSignal = func(context.Context, []byte) ([]byte, error) { calls.Add(1); return nil, nil }
						d := restarted.shares[share.ID].Signal
						if d == nil || d.Problem != signalUnknown || restarted.signal("fold", share.ID, androidEnvelope, now, nil) {
							t.Error("ambiguous attempt replayed or not visible")
						}
					}
					if tc.problem != "" {
						return []byte(tc.out), errors.New("private stderr")
					}
					return []byte(tc.out), nil
				}
				l := &session{chat: clientLink(t, chatDDL, true), device: clientLink(t, ddl, false), location: loc, user: &personal{dev: Device{ID: "fold", Chat: true}}, locationChanged: func() { done <- struct{}{} }}
				return l
			}
			take := func(l *session) {
				directSync(t, phone, l.device)
				if _, err := l.takeLocation(now); err != nil {
					t.Fatal(err)
				}
			}
			l := open()
			if err := l.location.rememberMint("fold", locationCreate{ID: share.ID, Write: share.Write, Until: vectorUntil}); err != nil {
				t.Fatal(err)
			}
			l = open()
			take(l)
			if l.location.shares[share.ID].Signal != nil {
				t.Fatal("sent without share")
			}
			phone.write(t, "INSERT INTO location_share (share_id,recipient,started_at,until,at) VALUES (?, 'Signal Note to Self', ?, ?, ?)", share.ID, now.UnixMilli(), vectorUntil, now.UnixMilli())
			take(l)
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("no result")
			}
			for _, session := range []*session{l, open()} {
				take(session)
				chat := clientLink(t, chatDDL, false)
				directSync(t, session.chat, chat)
				got := chat.column(t, "SELECT problem FROM location_signal_delivery WHERE finished_at > 0")
				if len(got) != 1 || (tc.problem == "" && got[0] != "") || !strings.Contains(got[0], tc.problem) {
					t.Fatalf("unexpected result %q", got)
				}
			}
			if calls.Load() != 1 {
				t.Fatalf("sent %d times", calls.Load())
			}
			// The same real Android envelope drives the Mac request status.
			// A sender failure also retires the unattended share.
			// Keep asynchronous relay cleanup off the persisted delivery fixture.
			l.location.path = ""
			l.location.stop = func(context.Context, string, liveloc.Share) error { return nil }
			l.chat.write(t, `INSERT INTO location_request
				(request_id, device_id, recipient, duration_ms, requested_at, deadline, share_id, until, state)
				VALUES ('test', 'fold', 'self', ?, ?, ?, ?, ?, 'sharing')`,
				time.Hour.Milliseconds(), now.UnixMilli(), now.Add(locationStartWindow).UnixMilli(), share.ID, vectorUntil)
			result, err := l.reconcileRequest(now)
			want := "sent"
			if tc.problem != "" {
				want = "failed"
			}
			if err != nil || result.State != want || !strings.Contains(result.Problem, tc.problem) {
				t.Fatal(result, err)
			}
			data, err := os.ReadFile(file)
			if err != nil || bytes.Contains(data, []byte(share.Link(signalRelay))) || bytes.Contains(data, []byte("private")) || bytes.Contains(data, []byte(androidEnvelope)) {
				t.Fatal("unsafe stored delivery")
			}
		})
	}
}

func TestProductionOriginIsTheSignalRelay(t *testing.T) {
	if liveloc.ProductionOrigin != signalRelay {
		t.Fatal("the production origin and the signal relay diverged")
	}
}

func TestLocationSignalRequiresActiveMatchingMint(t *testing.T) {
	share := shareFromVectorSecret(t)
	now := time.UnixMilli(vectorUntil - 1)
	for _, bad := range []string{"device", "deadline", "forged", "legacy", "expired", "stopped", "origin", "disk"} {
		t.Run(bad, func(t *testing.T) {
			loc, _ := openLocation(filepath.Join(t.TempDir(), "shares.json"), signalRelay)
			loc.sendSignal = func(context.Context, []byte) ([]byte, error) { t.Error("unauthorised send"); return nil, nil }
			fact := locationFact{Device: "fold", Recipient: "self", Write: share.Write, Until: vectorUntil, Minted: true}
			sealed := androidEnvelope
			switch bad {
			case "device":
				fact.Device = "other"
			case "deadline":
				fact.Until++
			case "forged":
				sealed = "A" + sealed[1:]
			case "legacy":
				fact.Minted = false
			case "expired":
				fact.Until--
			case "stopped":
				fact.StoppedAt = 1
			case "origin":
				loc.relay = "https://other.test"
			case "disk":
				loc.path = filepath.Join(t.TempDir(), "absent", "share")
			}
			loc.shares[share.ID] = fact
			loc.signal("fold", share.ID, sealed, now, nil)
			if d := loc.shares[share.ID].Signal; d != nil && d.Problem == "" {
				t.Fatal("sender was allowed")
			}
		})
	}
}
