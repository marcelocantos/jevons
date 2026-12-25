// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
)

func revokeRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Thread: "scratch", Connection: conversation.Credential{Origin: "http://127.0.0.1:1", EnvironmentID: "lab",
		AccessToken: "synthetic", ExpiresAt: time.Now().Add(time.Hour)}}
	if err := save(filepath.Join(root, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	return root
}

func pairForRevoke(t *testing.T, r Registry, name string) (Device, string) {
	t.Helper()
	code, err := r.Issue()
	if err != nil {
		t.Fatal(err)
	}
	d, token, err := r.redeem(code, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Set(d.ID, "on"); err != nil {
		t.Fatal(err)
	}
	return d, token
}

// keepChat writes a stand-in conversation file (and the files sqlite keeps
// beside it) for a device.
func keepChat(t *testing.T, root, id string) []string {
	t.Helper()
	p := chatDatabasePath(root, id)
	names := []string{p, p + "-wal", p + "-shm"}
	for _, n := range names {
		if err := os.WriteFile(n, []byte("a conversation"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return names
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// The Mac's command: a lost device is named by id, node or name, and from
// that moment its token is refused and its conversation is gone. A device
// that is merely replaced by a newer pairing from its node keeps its file.
func TestRevokeDeviceEndsTheTokenAndDeletesTheConversation(t *testing.T) {
	root := revokeRoot(t)
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// The stand-in conversations below are not databases. The topic watcher
	// opens every chat device's file as one whenever devices.json changes, and
	// closing a file that is no database makes sqlite remove its -wal and
	// -shm: on a busy machine that landed between keepChat and the check that
	// the other device's files are untouched (the gate, 2026-12-24). Nothing
	// else here needs a watcher, so stop them before any device is paired.
	s.stopTopics()
	s.watchers.Wait()
	fold, foldToken := pairForRevoke(t, s.registry, "Pixel Fold")
	pad, padToken := pairForRevoke(t, s.registry, "iPad")
	foldFiles, padFiles := keepChat(t, root, fold.ID), keepChat(t, root, pad.ID)
	status := func(token string) int {
		r := httptest.NewRequest(http.MethodGet, "/v1/status", nil)
		r.Header.Set(tokenHeader, token)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w.Code
	}
	if status(foldToken) != 200 || status(padToken) != 200 {
		t.Fatal("both are paired")
	}
	lines, err := RevokeList(root)
	if err != nil || len(lines) != 2 || !strings.Contains(strings.Join(lines, "\n"), fold.ID) {
		t.Fatalf("the list: %v %v", lines, err)
	}
	if _, err := RevokeDevice(root, "nobody"); err == nil {
		t.Error("a name nobody has")
	}
	said, err := RevokeDevice(root, "pixel FOLD") // a name, any case
	if err != nil || !strings.Contains(said, fold.ID) {
		t.Fatalf("revoke: %q %v", said, err)
	}
	if got := status(foldToken); got != 401 {
		t.Errorf("the revoked token: %d, want 401 on its very next request", got)
	}
	if status(padToken) != 200 {
		t.Error("the other device is untouched")
	}
	for _, n := range foldFiles {
		if exists(n) {
			t.Errorf("%s was kept", filepath.Base(n))
		}
	}
	for _, n := range padFiles {
		if !exists(n) {
			t.Errorf("%s of another device was deleted", filepath.Base(n))
		}
	}
	// Two devices with one name are not guessed between.
	again, _ := pairForRevoke(t, s.registry, "iPad")
	if _, err := RevokeDevice(root, "ipad"); err == nil || !strings.Contains(err.Error(), "2 devices") {
		t.Errorf("an ambiguous name: %v", err)
	}
	if _, err := RevokeDevice(root, again.ID); err != nil {
		t.Fatal(err)
	}
	if status(padToken) != 200 {
		t.Error("the first iPad is untouched")
	}
	// Revoke by id through Registry.Set deletes the conversation too.
	if err := s.registry.Set(pad.ID, "revoke"); err != nil {
		t.Fatal(err)
	}
	if exists(padFiles[0]) {
		t.Error("Set(revoke) kept the conversation")
	}
}

// A newer pairing from the same node replaces the old one; that is not a
// revoke, and the conversation stays where it is.
func TestPairingAgainKeepsTheOldConversation(t *testing.T) {
	root := revokeRoot(t)
	r := Registry{Root: root}
	old, _, err := r.pairNode("nNODE", "Fold", func(*devices) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	files := keepChat(t, root, old.ID)
	if _, _, err := r.pairNode("nNODE", "Fold", func(*devices) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if !exists(files[0]) {
		t.Error("a replaced pairing's conversation is deleted only by a revoke")
	}
}

// A revoke made by another process (the Mac's command) is noticed by the
// running service, which closes the device's session and deletes the file
// the session may have made again.
func TestAServiceDropsTheSessionOfARevokedDevice(t *testing.T) {
	root := revokeRoot(t)
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	gone, goneToken := pairForRevoke(t, s.registry, "Lost")
	kept, keptToken := pairForRevoke(t, s.registry, "Mine")
	standIn := Device{ID: "stand-in", Name: "Lab", Chat: true}
	// The two real devices authenticate with their tokens, as a request does;
	// the stand-in a test gives a session never does.
	for _, token := range []string{goneToken, keptToken} {
		r := httptest.NewRequest(http.MethodGet, "/v1/status", nil)
		r.Header.Set(tokenHeader, token)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("status %d", w.Code)
		}
	}
	for _, d := range []Device{gone, kept, standIn} {
		if _, err := s.sessionFor(d, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := Revoke(root, gone.ID); err != nil {
		t.Fatal(err)
	}
	// The open session writes its file again before the service notices.
	keepChat(t, root, gone.ID)
	s.dropRevoked()
	s.mu.Lock()
	_, hasGone := s.sessions[gone.ID]
	_, hasKept := s.sessions[kept.ID]
	_, hasStandIn := s.sessions[standIn.ID]
	s.mu.Unlock()
	if hasGone || !hasKept || !hasStandIn {
		t.Errorf("sessions after: revoked %v, paired %v, stand-in %v", hasGone, hasKept, hasStandIn)
	}
	if exists(chatDatabasePath(root, gone.ID)) {
		t.Error("the revoked device's conversation was left")
	}
	// A request that was already in flight when the revoke landed is given no
	// session, so no conversation file is made again for a device that is
	// gone: not before the service dropped the session (it authenticated), and
	// not after it did (its tombstone). A second request in flight at the same
	// moment gets the same answer, not a new session and a new file.
	for range 2 {
		if _, err := s.sessionFor(gone, false); !errors.Is(err, errRevoked) {
			t.Errorf("a revoked device was given a session: %v", err)
		}
		if exists(chatDatabasePath(root, gone.ID)) {
			t.Error("a revoked device's conversation was made again")
		}
	}
	// The list of devices a projection read before the revoke names it.
	if err := s.projectOfflineTopics(); err != nil {
		t.Error(err)
	}
	if exists(chatDatabasePath(root, gone.ID)) {
		t.Error("a projection made a revoked device's conversation again")
	}
	if _, err := s.openChatMaster(gone.ID); !errors.Is(err, errRevoked) {
		t.Errorf("a revoked device's conversation was opened: %v", err)
	}
	// The stand-in was never paired and is never dropped.
	if _, err := s.sessionFor(standIn, false); err != nil {
		t.Errorf("the stand-in was refused: %v", err)
	}
	if !exists(chatDatabasePath(root, kept.ID)) {
		t.Error("the other device's conversation was deleted")
	}
}

// A device that pairs (and authenticates) between the sweep's read of the
// paired list and its walk of the vouched devices is not in that list, and is
// no more revoked than one paired a moment earlier: a tombstone is for good,
// and would refuse it a session until the service restarts.
func TestADevicePairedDuringTheSweepIsNotTombstoned(t *testing.T) {
	root := revokeRoot(t)
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var late Device
	gap := func() {
		var token string
		late, token = pairForRevoke(t, s.registry, "Late")
		r := httptest.NewRequest(http.MethodGet, "/v1/status", nil)
		r.Header.Set(tokenHeader, token)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Errorf("status %d", w.Code)
		}
	}
	s.sweepRevoked(gap)
	if late.ID == "" {
		t.Fatal("the gap did not run")
	}
	if _, gone := s.revoked.Load(late.ID); gone {
		t.Error("a device that paired during the sweep was tombstoned")
	}
	if _, ok := s.vouched.Load(late.ID); !ok {
		t.Error("a device that paired during the sweep lost its vouching")
	}
	if _, err := s.sessionFor(late, false); err != nil {
		t.Errorf("a device that paired during the sweep was refused a session: %v", err)
	}
}

// A request that was let in as a paired device and finds it revoked a moment
// later is told the device is gone (410), not that the service is unwell (503)
// or that it should wait (409): the device must not retry.
func TestARequestInFlightWhenTheDeviceIsRevokedIsToldItIsGone(t *testing.T) {
	root := revokeRoot(t)
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dev, token := pairForRevoke(t, s.registry, "Lost")
	// Let in (paired), and tombstoned before the session or the grant.
	s.revoked.Store(dev.ID, true)
	pipe := httptest.NewRequest(http.MethodPost, "/v1/pipe/device", strings.NewReader(""))
	pipe.SetPathValue("kind", "device")
	pipe.Header.Set(tokenHeader, token)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, pipe)
	if w.Code != http.StatusGone {
		t.Errorf("pipe: status %d, want 410", w.Code)
	}
	cred := httptest.NewRequest(http.MethodPost, "/v1/voice/credential", strings.NewReader(`{"kind":"speech"}`))
	cred.Header.Set(tokenHeader, token)
	w = httptest.NewRecorder()
	s.ServeHTTP(w, cred)
	if w.Code != http.StatusGone {
		t.Errorf("speech credential: status %d, want 410", w.Code)
	}
	// A device that is not revoked and has no session yet is still told to wait.
	other, otherToken := pairForRevoke(t, s.registry, "Mine")
	_ = other
	cred = httptest.NewRequest(http.MethodPost, "/v1/voice/credential", strings.NewReader(`{"kind":"speech"}`))
	cred.Header.Set(tokenHeader, otherToken)
	w = httptest.NewRecorder()
	s.ServeHTTP(w, cred)
	if w.Code != http.StatusConflict {
		t.Errorf("speech credential of a device without a session: status %d, want 409", w.Code)
	}
}
