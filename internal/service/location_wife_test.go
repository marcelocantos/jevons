// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/liveloc"
)

// relay/vectors.json[0] again, sealed for her by Android's LiveLocSealTest.
const androidWifeEnvelope = "oKCgoKCgoKCgoKCgf5fslTwVmLNHEG8lbSVCSomr-zGM4x5msQW6yGpNqjLvrbYbyaEIt_SPNtZ_SVfI"

func wifeShare(t *testing.T, path string, now time.Time) (*sharedLocation, liveloc.Share) {
	t.Helper()
	share := shareFromVectorSecret(t)
	loc, err := openLocation(path, signalRelay)
	if err != nil {
		t.Fatal(err)
	}
	loc.stop = func(context.Context, string, liveloc.Share) error { return nil }
	// A stop the test sets off writes the shares file after its stop func
	// returns; the temporary directory is not removed until that is done.
	t.Cleanup(loc.close)
	loc.shares[share.ID] = locationFact{Device: "fold", Recipient: wifeShown, StartedAt: now.UnixMilli(), Until: vectorUntil,
		Write: share.Write, Minted: true, To: signalWife}
	return loc, share
}

// Every answer the sender can give, and what the owner is told. Anything but
// "sent" ends the share: a position no one was sent the link to is not shared.
func TestLocationWifeDelivery(t *testing.T) {
	now := time.UnixMilli(vectorUntil).Add(-time.Hour)
	for _, tc := range []struct {
		out     string
		err     error
		problem string
	}{
		{`"sent"`, nil, ""},
		{`{"refused":"no_policy"}`, errors.New("exit 1"), "Choose your wife at the Mac first"},
		{`{"refused":"malformed"}`, errors.New("exit 1"), "Choose your wife at the Mac first"},
		{`{"refused":"identity_changed"}`, errors.New("exit 1"), "safety number changed"},
		{`{"refused":"limit"}`, errors.New("exit 1"), "three times in 24 hours"},
		{`{"refused":"unavailable"}`, errors.New("exit 1"), "could not reach Signal"},
		{`"unknown"`, errors.New("exit 1"), "sharing was stopped"},
		{`private text https://example.test/s#secret`, errors.New("private"), "sharing was stopped"},
	} {
		t.Run(tc.out, func(t *testing.T) {
			loc, share := wifeShare(t, filepath.Join(t.TempDir(), "shares.json"), now)
			loc.sendSignal = func(_ context.Context, body []byte) ([]byte, error) {
				var req map[string]any
				if json.Unmarshal(body, &req) != nil || len(req) != 4 || req["recipient"] != "wife" ||
					req["template"] != "live_location" || req["link"] != share.Link(signalRelay) {
					t.Errorf("sender input was not the template for her: %v", len(req))
				}
				return []byte(tc.out), tc.err
			}
			done := make(chan struct{})
			if !loc.signal("fold", share.ID, androidWifeEnvelope, now, func() { close(done) }) {
				t.Fatal("not attempted")
			}
			<-done
			shares, _ := loc.snapshot()
			f := shares[share.ID]
			if (tc.problem == "") != (f.Signal.Problem == "") || !strings.Contains(f.Signal.Problem, tc.problem) || strings.Contains(f.Signal.Problem, "private") {
				t.Fatal(f.Signal.Problem)
			}
			if (f.StoppedAt != 0) != (tc.problem != "") {
				t.Fatal("a share must end exactly when its link did not go", f.StoppedAt)
			}
			// The fixture's deadline has passed on the wall clock, which is
			// what the topic goes by.
			loc.mu.Lock()
			f.Until = time.Now().Add(time.Hour).UnixMilli()
			loc.shares[share.ID] = f
			loc.mu.Unlock()
			feed := &topicFeed{}
			if err := loc.projectShares(feed); err != nil {
				t.Fatal(err)
			}
			for _, c := range feed.state.Context {
				if tc.problem != "" && (c.Title != "Location not shared with your wife" || c.Summary != f.Signal.Problem) {
					t.Fatal(c)
				}
			}
			if len(feed.state.Context) != 1 {
				t.Fatal("no topic for the share")
			}
		})
	}
}

// The envelope opens for the role its mint stated and for no other, so
// neither can be turned into the other on the way.
func TestLocationSignalRoleIsFixedAtMint(t *testing.T) {
	now := time.UnixMilli(vectorUntil - time.Hour.Milliseconds())
	for _, tc := range []struct{ to, sealed string }{
		{signalWife, androidEnvelope},
		{signalSelf, androidWifeEnvelope},
		{"", androidWifeEnvelope},
		{"friend", androidWifeEnvelope},
		{"friend", androidEnvelope},
	} {
		loc, share := wifeShare(t, filepath.Join(t.TempDir(), "shares.json"), now)
		loc.sendSignal = func(context.Context, []byte) ([]byte, error) { t.Error("sent"); return nil, nil }
		f := loc.shares[share.ID]
		f.To = tc.to
		loc.shares[share.ID] = f
		loc.signal("fold", share.ID, tc.sealed, now, nil)
		if d := loc.shares[share.ID].Signal; d == nil || d.Problem == "" {
			t.Fatal("accepted", tc)
		}
	}
}

// A crash between the attempt and its outcome is never retried, and her
// share does not come back up as if she had the link.
func TestLocationWifeAttemptSurvivesARestartAsEnded(t *testing.T) {
	now := time.Now()
	path := filepath.Join(t.TempDir(), "shares.json")
	loc, share := wifeShare(t, path, now)
	f := loc.shares[share.ID]
	f.Until, f.Signal = now.Add(time.Hour).UnixMilli(), &signalDelivery{AttemptedAt: now.UnixMilli()}
	loc.shares[share.ID] = f
	if err := save(path, loc.shares); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		again, err := openLocation(path, signalRelay)
		if err != nil {
			t.Fatal(err)
		}
		if f := again.shares[share.ID]; f.StoppedAt == 0 || f.Signal.Problem != signalUnsure {
			t.Fatal(f.StoppedAt, f.Signal)
		}
	}
}

// Nothing on the Mac can start a share with her: not the socket, not the
// CLI, not a request row, not a mint that answers a request. Only the owner's
// words at the configured phone mint one, and only such a share is sent.
func TestLocationWifeNeverFromTheMac(t *testing.T) {
	s, root := locationServer(t)
	for _, to := range []string{"wife", "", "Wife", "her", "your wife", "friend", "self,wife"} {
		if _, err := ControlLocation(root, LocationCommand{Op: "share", To: to, Duration: 30 * time.Minute}); err == nil {
			t.Fatalf("accepted %q", to)
		}
	}
	if _, err := ControlLocation(root, LocationCommand{Op: "share", To: "wife", Duration: 30 * time.Minute}); err == nil ||
		!strings.Contains(err.Error(), "your phone") {
		t.Fatal(err)
	}
	r, err := ControlLocation(root, LocationCommand{Op: "share", To: "self", Duration: 30 * time.Minute})
	if err != nil || r.To != "self" || r.State != "requested" {
		t.Fatal(r, err)
	}
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(201) }))
	defer relay.Close()
	mint := func(device, request, to string) (int, liveloc.Share) {
		t.Helper()
		share, err := liveloc.New()
		if err != nil {
			t.Fatal(err)
		}
		until := r.Requested + r.Duration
		blob, err := share.Seal(liveloc.Message{State: "wait", Until: until})
		if err != nil {
			t.Fatal(err)
		}
		body, _ := json.Marshal(locationCreate{ID: share.ID, Request: request, To: to, Write: share.Write, WriteHash: share.WriteHash(), Until: until, Blob: base64.RawURLEncoding.EncodeToString(blob)})
		w := httptest.NewRecorder()
		mintLocation(w, httptest.NewRequest("POST", "/v1/location/create", bytes.NewReader(body)), s.location, relay.URL,
			func() (string, error) { return "lab-create-key-not-for-production-0001", nil }, device)
		return w.Code, share
	}
	// The Mac's request cannot be turned into hers at mint, nor can another pad
	// mint for her.
	for _, bad := range []struct{ device, request, to string }{
		{"fold", r.ID, "wife"}, {"fold", r.ID, "friend"}, {"fold", "", "friend"},
		{"other", r.ID, "wife"}, {"other", "", "wife"},
	} {
		if code, _ := mint(bad.device, bad.request, bad.to); code == 200 {
			t.Fatal("minted", bad)
		}
	}
	// A request row for her, written by anything that can reach the chat
	// master, is not one the phone can mint against either.
	l := s.openFor(t, "fold")
	l.mu.Lock()
	l.chat.write(t, "UPDATE location_request SET recipient = 'wife' WHERE request_id = ?", r.ID)
	l.mu.Unlock()
	if code, _ := mint("fold", r.ID, "wife"); code == 200 {
		t.Fatal("minted a wife share on a request row")
	}
	l.mu.Lock()
	l.chat.write(t, "UPDATE location_request SET recipient = 'self' WHERE request_id = ?", r.ID)
	l.mu.Unlock()
	if code, _ := mint("fold", r.ID, ""); code != 200 {
		t.Fatal("the Mac's own Note to Self request no longer mints", code)
	}
	// The owner asking at the phone itself needs no request row. Self does not
	// need the configured phone, as before.
	code, share := mint("fold", "", "wife")
	if code != 200 {
		t.Fatal(code)
	}
	if code, _ := mint("other", "", ""); code != 200 {
		t.Fatal(code)
	}

	// The pads are told who can see it by the mint, whatever a row says.
	l.mu.Lock()
	l.device.write(t, locationDDL)
	l.device.write(t, "INSERT INTO location_share (share_id, recipient, started_at, until, at) VALUES (?, 'Signal Note to Self', ?, ?, ?)", share.ID, r.Requested, r.Requested+r.Duration, r.Requested)
	_, err = l.takeLocation(time.Now())
	who := l.chat.scalar(t, "SELECT recipient FROM location_sharing")
	l.mu.Unlock()
	if err != nil || who != wifeShown {
		t.Fatal(who, err)
	}
}

// A share minted on a Mac request is never sent to her, even if its fact
// were to say wife (a damaged or edited shares file).
func TestLocationWifeNotSentForAMacRequest(t *testing.T) {
	now := time.UnixMilli(vectorUntil).Add(-time.Hour)
	loc, share := wifeShare(t, filepath.Join(t.TempDir(), "shares.json"), now)
	f := loc.shares[share.ID]
	f.FromMac = true
	loc.shares[share.ID] = f
	loc.sendSignal = func(context.Context, []byte) ([]byte, error) { t.Error("sent"); return nil, nil }
	loc.signal("fold", share.ID, androidWifeEnvelope, now, nil)
	f = loc.shares[share.ID]
	if f.Signal == nil || f.Signal.Problem != signalNotAsked || f.StoppedAt == 0 {
		t.Fatal(f.Signal, f.StoppedAt)
	}
}

// The failed-delivery path: the request-less phone share ends, and the relay
// is told to drop it.
func TestLocationWifeUnsentEndsTheShare(t *testing.T) {
	now := time.Now()
	loc, share := wifeShare(t, filepath.Join(t.TempDir(), "shares.json"), now)
	var gone atomic.Int32
	loc.stop = func(context.Context, string, liveloc.Share) error { gone.Add(1); return nil }
	loc.mu.Lock()
	f := loc.shares[share.ID]
	f.Until = now.Add(time.Hour).UnixMilli()
	f.Signal = &signalDelivery{AttemptedAt: 1, FinishedAt: 2, Problem: signalNotHers}
	loc.shares[share.ID] = f
	loc.unsent(share.ID, now)
	loc.mu.Unlock()
	loc.settle(now)
	for end := time.Now().Add(patience); gone.Load() == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the relay still holds a share she was never sent")
		}
	}
}
