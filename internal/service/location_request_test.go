// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/liveloc"
)

func locationServer(t *testing.T) (*Server, string) {
	t.Helper()
	root, err := os.MkdirTemp("", "jl-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	s := openServerIn(t, root)
	s.config.LocationDevice = "fold"
	s.config.LocationRelay = signalRelay
	s.location.relay = signalRelay
	s.location.stop = func(context.Context, string, liveloc.Share) error { return nil }
	s.location.sendSignal = func(context.Context, []byte) ([]byte, error) { return []byte(`"sent"`), nil }
	if err := s.registry.access(true, func(d *devices) error {
		d.Paired[digest("test")] = Device{ID: "fold", Chat: true}
		d.Paired[digest("other")] = Device{ID: "other", Name: "Fold", Chat: true}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	closeSocket, err := s.StartNotices()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeSocket)
	return s, root
}

func TestLocationLocalRequest(t *testing.T) {
	s, root := locationServer(t)
	run := func(cmd LocationCommand) LocationStatus {
		t.Helper()
		r, err := ControlLocation(root, cmd)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	start := LocationCommand{Op: "share", To: "self", Duration: 30 * time.Minute}
	status := LocationCommand{Op: "status"}
	for _, cmd := range []LocationCommand{
		{Op: "share", To: "other", Duration: time.Hour},
		{Op: "share", To: "self", Duration: time.Minute},
		{Op: "share", To: "self", Duration: 25 * time.Hour},
		{Op: "stop", To: "self"},
	} {
		if _, err := ControlLocation(root, cmd); err == nil {
			t.Fatalf("accepted %+v", cmd)
		}
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/v1/location/share", nil)
	req.Header.Set(tokenHeader, "test")
	s.ServeHTTP(w, req)
	if w.Code != 404 || run(status).State != "idle" {
		t.Fatal("network start")
	}
	r := run(start)
	if !strings.Contains(r.Advice, "Open Jevons on the Fold.") || r.Problem != "" {
		t.Fatal("missing immediate offline advice", r)
	}
	if r.ID == "" || r.Device != "fold" || r.State != "requested" || r.Duration != 1800000 || r.To != "self" || r.Deadline <= r.Requested {
		t.Fatal(r)
	}
	if _, err := ControlLocation(root, start); err == nil {
		t.Fatal("overlapping request")
	}
	// Open after the request, with a second pad that claims the same name.
	fold, other := s.openFor(t, "fold"), s.openFor(t, "other")
	fold.mu.Lock()
	fold.lastChat = time.Now()
	seen := fold.lastChat
	fold.mu.Unlock()
	if got := run(status); got.Advice != "" || got.State != "requested" {
		t.Fatal("active phone still has a warning", got)
	}
	if got, err := s.controlLocation(status, seen.Add(locationQuiet)); err != nil || !strings.Contains(got.Advice, seen.Format(time.RFC3339)) {
		t.Fatal("missing last contact", got, err)
	}
	read := func(l *session, sql string) string {
		t.Helper()
		l.mu.Lock()
		defer l.mu.Unlock()
		pad := clientLink(t, chatBaseDDL, false)
		directSync(t, l.chat, pad)
		return pad.scalar(t, sql)
	}
	if read(fold, "SELECT request_id FROM location_request") != r.ID || read(other, "SELECT count(*) FROM location_request") != "0" {
		t.Fatal("wrong projection")
	}
	created := locationCreate{Request: r.ID, ID: "aaaaaaaaaaaaaaaaaaaaaa", Until: r.Requested + r.Duration}
	if s.authorizeLocation("other", created, false) == nil {
		t.Fatal("wrong pairing")
	}
	if err := s.authorizeLocation("fold", created, false); err != nil {
		t.Fatal(err)
	}
	changed := created
	changed.Until += time.Hour.Milliseconds()
	if s.authorizeLocation("fold", changed, false) == nil {
		t.Fatal("duration extended")
	}
	if run(LocationCommand{Op: "stop"}).State != "ended" || s.authorizeLocation("fold", created, true) == nil {
		t.Fatal("late mint after stop")
	}
	r = run(start)
	expired, err := s.controlLocation(status, time.UnixMilli(r.Deadline))
	if err != nil || expired.State != "failed" || !strings.Contains(expired.Problem, "Open Jevons on the Fold. Last seen "+seen.Format(time.RFC3339)) || run(status).State != "failed" {
		t.Fatal(expired, err)
	}
	r = run(start)
	fold.mu.Lock()
	fold.device.write(t, "CREATE TABLE location_attempt (pk INTEGER PRIMARY KEY, request_id TEXT NOT NULL UNIQUE, failure TEXT NOT NULL)")
	fold.device.write(t, "INSERT INTO location_attempt(request_id, failure) VALUES (?, 'permission')", r.ID)
	fold.mu.Unlock()
	if got := run(status); got.State != "failed" || got.Problem != "Allow location access on the Fold." {
		t.Fatal(got)
	}
	r = run(start)
	fold.mu.Lock()
	fold.device.write(t, "INSERT INTO location_attempt(request_id, failure) VALUES (?, 'foreground')", r.ID)
	fold.mu.Unlock()
	if got := run(status); got.State != "failed" || !strings.Contains(got.Problem, "Open Jevons on the Fold") {
		t.Fatal(got)
	}
	if err := s.registry.Set("fold", "off"); err != nil {
		t.Fatal(err)
	}
	if _, err := ControlLocation(root, start); err == nil {
		t.Fatal("chat revoked")
	}
}

func TestLocationRequestMintAndStop(t *testing.T) {
	s, root := locationServer(t)
	l := s.openFor(t, "fold")
	run := func(op string) LocationStatus {
		t.Helper()
		cmd := LocationCommand{Op: op}
		if op == "share" {
			cmd.To = "self"
			cmd.Duration = 30 * time.Minute
		}
		r, err := ControlLocation(root, cmd)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(201) }))
	defer relay.Close()
	r := run("share")
	share, err := liveloc.New()
	if err != nil {
		t.Fatal(err)
	}
	until := r.Requested + r.Duration
	blob, err := share.Seal(liveloc.Message{State: "wait", Until: until})
	if err != nil {
		t.Fatal(err)
	}
	mint := locationCreate{ID: share.ID, Request: r.ID, Write: share.Write, WriteHash: share.WriteHash(), Until: until, Blob: base64.RawURLEncoding.EncodeToString(blob)}
	body, _ := json.Marshal(mint)
	create := func() int {
		w := httptest.NewRecorder()
		mintLocation(w, httptest.NewRequest("POST", "/v1/location/create", bytes.NewReader(body)), s.location, relay.URL, func() (string, error) { return "lab-create-key-not-for-production-0001", nil }, "fold")
		return w.Code
	}
	if create() != 200 || create() != 403 {
		t.Fatal("mint missing or replayed")
	}
	l.mu.Lock()
	l.device.write(t, locationDDL)
	l.device.write(t, "INSERT INTO _device_table (name) SELECT name FROM sqlite_master WHERE type = 'table' AND name IN ('location_share', 'location_stop')")
	l.device.write(t, "INSERT INTO location_share (share_id, recipient, started_at, until, at) VALUES (?, 'Signal Note to Self', ?, ?, ?)", share.ID, r.Requested, until, r.Requested)
	_, err = l.takeLocation(time.Now())
	l.mu.Unlock()
	if err != nil || run("status").State != "sharing" {
		t.Fatal("missing active share", err)
	}
	if got := run("stop"); got.State != "ended" || got.ID != r.ID {
		t.Fatal(got)
	}
	s.location.mu.Lock()
	stopped := s.location.shares[share.ID].StoppedAt
	s.location.mu.Unlock()
	if stopped == 0 {
		t.Fatal("CLI did not stop relay")
	}
	// Reopening the offline master gives the same terminal state.
	s.mu.Lock()
	delete(s.sessions, "fold")
	l.Close()
	s.mu.Unlock()
	if got := run("status"); got.ID != r.ID || got.State != "ended" {
		t.Fatal(got)
	}
}
