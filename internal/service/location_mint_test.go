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
	"path/filepath"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/liveloc"
)

func TestMintKeepsTheWriteTokenWithoutTheLink(t *testing.T) {
	share, err := liveloc.New()
	if err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(time.Hour)
	blob, err := share.Seal(liveloc.Message{State: "wait", Until: until.UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	var posted bool
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/b/"+share.ID {
			t.Errorf("relay got %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer lab-create-key-not-for-production-0001" {
			t.Error("the create key was not the one the Mac holds")
		}
		posted = true
		w.WriteHeader(201)
	}))
	t.Cleanup(relay.Close)

	location, err := openLocation("", relay.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(locationCreate{
		ID: share.ID, Write: share.Write, WriteHash: share.WriteHash(),
		Until: until.UnixMilli(), Blob: base64.RawURLEncoding.EncodeToString(blob),
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/location/create", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	mintLocation(rec, req, location, relay.URL, func() (string, error) {
		return "lab-create-key-not-for-production-0001", nil
	}, "fold")
	if rec.Code != 200 {
		t.Fatalf("mint status %d: %s", rec.Code, rec.Body.String())
	}
	if !posted {
		t.Fatal("the relay was not asked to start the share")
	}
	now := time.Now()
	changed, err := location.note("fold", []locationShareRow{{
		ID: share.ID, Recipient: "Solomon", StartedAt: now.UnixMilli(), Until: until.UnixMilli(), Link: "",
	}}, nil, now)
	if err != nil || !changed {
		t.Fatalf("note: %v %v", changed, err)
	}
	got := location.shares[share.ID]
	if got.Write != share.Write {
		t.Fatal("the Mac did not keep the write token from the mint")
	}
}

func TestMintRefusesABlobThatIsNotAShare(t *testing.T) {
	location, _ := openLocation("", "https://relay.test")
	body, _ := json.Marshal(locationCreate{ID: "aaaaaaaaaaaaaaaaaaaaaa", Write: "x", WriteHash: "y", Until: time.Now().Add(time.Hour).UnixMilli(), Blob: "nope"})
	req := httptest.NewRequest(http.MethodPost, "/v1/location/create", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	mintLocation(rec, req, location, "https://relay.test", func() (string, error) { return "k", nil }, "fold")
	if rec.Code == 200 {
		t.Fatal("a bad blob was accepted")
	}
}

func TestTheCreateKeyIsOnlyForTheProductionRelay(t *testing.T) {
	called := false
	if _, err := createKeyForRelay("https://relay.test", func() (string, error) {
		called = true
		return "held", nil
	}); err == nil || called {
		t.Fatal("a lab origin read the production create key")
	}
	called = false
	got, err := createKeyForRelay(signalRelay, func() (string, error) {
		called = true
		return "held", nil
	})
	if err != nil || !called || got != "held" {
		t.Fatal("the production origin did not use its create key")
	}
}

func TestMintDoesNotSendTheCreateKeyOffItsOrigin(t *testing.T) {
	share, err := liveloc.New()
	if err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(time.Hour)
	blob, err := share.Seal(liveloc.Message{State: "wait", Until: until.UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	location, err := openLocation("", "http://evil.example")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(locationCreate{
		ID: share.ID, Write: share.Write, WriteHash: share.WriteHash(),
		Until: until.UnixMilli(), Blob: base64.RawURLEncoding.EncodeToString(blob),
	})
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, "/v1/location/create", bytes.NewReader(body)).WithContext(ctx)
	rec := httptest.NewRecorder()
	called := false
	mintLocation(rec, req, location, "http://evil.example", func() (string, error) {
		called = true
		return "k", nil
	}, "fold")
	if called {
		t.Fatal("the create key was read for an origin it was not issued for")
	}
	if rec.Code == 200 {
		t.Fatal("a share was minted off its origin")
	}
}

func TestMintStopsAShareItCouldNotSave(t *testing.T) {
	share, err := liveloc.New()
	if err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(time.Hour)
	blob, err := share.Seal(liveloc.Message{State: "wait", Until: until.UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	var methods []string
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		if r.Method == http.MethodDelete && r.Header.Get("Authorization") != "Bearer "+share.Write {
			t.Error("authorization did not match")
		}
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(relay.Close)
	location, err := openLocation(filepath.Join(t.TempDir(), "missing", "location-shares.json"), relay.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(locationCreate{
		ID: share.ID, Write: share.Write, WriteHash: share.WriteHash(),
		Until: until.UnixMilli(), Blob: base64.RawURLEncoding.EncodeToString(blob),
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/location/create", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	mintLocation(rec, req, location, relay.URL, func() (string, error) { return "lab-key", nil }, "fold")
	if rec.Code != 500 {
		t.Fatalf("status %d, want the save failure", rec.Code)
	}
	if len(methods) != 2 || methods[0] != http.MethodPost || methods[1] != http.MethodDelete {
		t.Fatalf("the host saw %v, want a start and then a stop", methods)
	}
}

func TestOpenSettlesAStopTheWatcherWouldMiss(t *testing.T) {
	share, err := liveloc.New()
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 1)
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			got <- r.Header.Get("Authorization")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(relay.Close)
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := `{"thread":"scratch","connection":{"origin":"http://127.0.0.1:9","environment_id":"test","t3_access_token":"synthetic","expires_at":"2099-01-01T00:00:00Z"},"location_relay":"` + relay.URL + `"}`
	if err := os.WriteFile(filepath.Join(root, "jevons.json"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(time.Hour).UnixMilli()
	if err := save(filepath.Join(root, "location-shares.json"), map[string]locationFact{
		share.ID: {Device: "fold", Until: until, StoppedAt: 1, Write: share.Write, Minted: true},
	}); err != nil {
		t.Fatal(err)
	}
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	select {
	case auth := <-got:
		if auth != "Bearer "+share.Write {
			t.Fatal("authorization did not match")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("opening the service did not stop a share the watcher does not watch")
	}
}
