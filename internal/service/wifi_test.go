// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
)

func TestHomeWifiChecksNameAndPassphrase(t *testing.T) {
	for _, c := range []struct {
		ssid, key string
		ok        bool
	}{
		{"Home IoT", "correct horse", true},
		{"", "correct horse", false},
		{strings.Repeat("s", 33), "correct horse", false},
		{" Home", "correct horse", false},
		{"Home\r", "correct horse", false},
		{"Home", "short", false},
		{"Home", strings.Repeat("k", 64), false},
		{"Home", "line\nbreak99", false},
		{"Home", "caf\u00e9-passphrase", false},
	} {
		if err := CheckHomeWifi(c.ssid, c.key); (err == nil) != c.ok {
			t.Errorf("CheckHomeWifi(%q, %q) = %v, want ok=%v", c.ssid, c.key, err, c.ok)
		}
	}
	if AwkwardHomeWifi("Home", "plain-pass_1") != "" || AwkwardHomeWifi("Home", "has,comma") == "" {
		t.Error("only an awkward passphrase is called one")
	}
}

func TestHomeWifiSurvivesTheKeychainsAlphabet(t *testing.T) {
	h := HomeWifi{SSID: `My "Net", 2.4`, Key: `p@ss word!,'\`, Until: time.Unix(1800000000, 0).UTC()}
	kept, err := encodeHomeWifi(h)
	if err != nil || !keychainSafe(kept) {
		t.Fatalf("kept form %q is not the keychain's to store: %v", kept, err)
	}
	if got, err := decodeHomeWifi(kept + "\n"); err != nil || got != h {
		t.Fatalf("read back %+v, %v", got, err)
	}
	if _, err := decodeHomeWifi("not it"); err == nil {
		t.Error("an unreadable item must be refused")
	}
}

func TestHomeWifiIsGivenOnlyWhileKept(t *testing.T) {
	now := time.Unix(1800000000, 0)
	kept := HomeWifi{SSID: "Home IoT", Key: "correct horse", Until: now.Add(time.Hour)}
	var loadErr error
	cleared := 0
	k := &homeWifi{
		load:  func() (HomeWifi, error) { return kept, loadErr },
		clear: func() error { cleared++; return nil },
		now:   func() time.Time { return now },
	}
	ask := func(device string) (int, map[string]any) {
		w := httptest.NewRecorder()
		k.answer(w, device, true)
		var body map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		return w.Code, body
	}
	if code, body := ask("fold"); code != 200 || body["ssid"] != "Home IoT" || body["key"] != "correct horse" {
		t.Fatalf("kept network: %d %v", code, body)
	}
	if code, body := ask("fold"); code != 429 || body["key"] != nil {
		t.Fatalf("a second ask at once: %d %v", code, body)
	}
	if code, _ := ask("pippa"); code != 200 {
		t.Fatalf("another device is paced on its own: %d", code)
	}
	now = now.Add(2 * time.Hour)
	if code, body := ask("fold"); code != 404 || body["key"] != nil || body["problem"] == nil || cleared != 1 {
		t.Fatalf("expired: %d %v cleared=%d", code, body, cleared)
	}
	now = now.Add(time.Minute)
	loadErr = errNoHomeWifi
	if code, body := ask("fold"); code != 404 || body["problem"] == nil {
		t.Fatalf("nothing kept: %d %v", code, body)
	}
	now = now.Add(time.Minute)
	loadErr = errors.New("unreadable")
	if code, body := ask("fold"); code != 500 || body["key"] != nil {
		t.Fatalf("unreadable: %d %v", code, body)
	}
}

// standInSecurity puts a script where the security tool is, so no test here
// reaches a keychain. body sees the subcommand as $1.
func standInSecurity(t *testing.T, body string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "security")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	was := securityTool
	securityTool = path
	t.Cleanup(func() { securityTool = was })
}

func TestHomeWifiTellsNothingKeptFromAKeychainThatWouldNotSay(t *testing.T) {
	standInSecurity(t, "exit 44")
	if _, err := LoadHomeWifi(); !errors.Is(err, errNoHomeWifi) {
		t.Errorf("nothing kept read as %v", err)
	}
	if err := ClearHomeWifi(); err != nil {
		t.Errorf("clearing nothing = %v", err)
	}
	// Locked, refused or broken: not "nothing kept", and never "removed".
	standInSecurity(t, "exit 36")
	if _, err := LoadHomeWifi(); err == nil || errors.Is(err, errNoHomeWifi) {
		t.Errorf("a locked keychain read as %v", err)
	}
	if err := ClearHomeWifi(); err == nil {
		t.Error("clearing a locked keychain reported success")
	}
}

func TestAnExpiredHomeWifiIsRemovedWhenShownAndSwept(t *testing.T) {
	now := time.Unix(1800000000, 0)
	removed := make(chan struct{}, 8)
	var clearErr error
	k := &homeWifi{
		load:  func() (HomeWifi, error) { return HomeWifi{SSID: "Home", Key: "correct horse", Until: now}, nil },
		clear: func() error { removed <- struct{}{}; return clearErr },
		now:   func() time.Time { return now },
	}
	if h, err := k.current(); !errors.Is(err, errHomeWifiExpired) || h.Key != "" || len(removed) != 1 {
		t.Fatalf("shown after its time: %q %v", h.SSID, err)
	}
	clearErr = errors.New("locked")
	if _, err := k.current(); err == nil || !strings.Contains(err.Error(), "still kept") {
		t.Fatalf("a failed removal must be said: %v", err)
	}
	clearErr = nil
	for len(removed) > 0 {
		<-removed
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { k.sweep(ctx, time.Millisecond); close(done) }()
	for range 2 { // at once, and again on the tick
		select {
		case <-removed:
		case <-time.After(patience):
			t.Fatal("not swept")
		}
	}
	cancel()
	for {
		select {
		case <-removed:
		case <-done:
			return
		}
	}
}

func TestHomeWifiGoesOnlyToAHostThatCanSetItUpAndSaysForHowLong(t *testing.T) {
	now := time.Unix(1800000000, 0)
	left := 3 * time.Minute
	was := keptHomeWifi
	keptHomeWifi = &homeWifi{
		load: func() (HomeWifi, error) {
			return HomeWifi{SSID: "Home IoT", Key: "correct horse", Until: now.Add(left)}, nil
		},
		clear: func() error { return nil },
		now:   func() time.Time { return now },
	}
	defer func() { keptHomeWifi = was }()
	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Thread: "scratch", Connection: conversation.Credential{Origin: "http://127.0.0.1:1", EnvironmentID: "lab",
		AccessToken: "synthetic", ExpiresAt: time.Now().Add(time.Hour)}}
	if err := save(filepath.Join(root, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	code, err := s.registry.Issue()
	if err != nil {
		t.Fatal(err)
	}
	d, token, err := s.registry.redeem(code, "Fold")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.registry.Set(d.ID, "on"); err != nil {
		t.Fatal(err)
	}
	ask := func(path, client, body string, header ...string) (int, map[string]any) {
		now = now.Add(time.Minute)
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		r.Header.Set(tokenHeader, token)
		r.Header.Set("Content-Type", "application/json")
		if client != "" {
			r.Header.Set(clientHeader, client)
		}
		for i := 0; i+1 < len(header); i += 2 {
			r.Header.Set(header[i], header[i+1])
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		var got map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		return w.Code, got
	}
	host := `{"local_wifi":` + strconv.Itoa(wifiHostVersion) + `}`
	// A pad token is not enough: the device must be named in wifi_devices.
	// This one is paired with chat and says everything a host would, and
	// gets nothing until the owner names it.
	for _, path := range []string{"/v1/wifi/credential", "/v1/wifi/network"} {
		if code, got := ask(path, "android", host); code != 403 || got["key"] != nil || got["ssid"] != nil || got["problem"] != wifiDeviceProblem {
			t.Errorf("an unnamed device to %s: %d %v", path, code, got)
		}
	}
	s.config.WifiDevices = []string{"someone-else"}
	if code, got := ask("/v1/wifi/credential", "android", host); code != 403 || got["key"] != nil {
		t.Errorf("another device named: %d", code)
	}
	s.config.WifiDevices = []string{d.ID}
	for _, path := range []string{"/v1/wifi/credential", "/v1/wifi/network"} {
		for name, c := range map[string]struct{ client, body, origin string }{
			"an iPad":             {"ios", host, ""},
			"no client":           {"", host, ""},
			"an older Android":    {"android", `{}`, ""},
			"the first Wi-Fi one": {"android", `{"local_wifi":1}`, ""},
			"a web page":          {"android", host, "https://example.invalid"},
		} {
			header := []string{}
			if c.origin != "" {
				header = []string{"Origin", c.origin}
			}
			if code, got := ask(path, c.client, c.body, header...); code != 403 || got["key"] != nil || got["ssid"] != nil {
				t.Errorf("%s to %s: %d %v", name, path, code, got["problem"])
			}
		}
	}
	code2, got := ask("/v1/wifi/network", "android", host)
	if code2 != 200 || got["ssid"] != "Home IoT" || got["key"] != nil {
		t.Fatalf("the name alone: %d, key present %v", code2, got["key"] != nil)
	}
	code2, got = ask("/v1/wifi/credential", "android", host)
	if code2 != 200 || got["key"] != "correct horse" || got["ttl"] != float64(left/time.Second) ||
		got["until"] != float64(now.Add(left).UnixMilli()) {
		t.Fatalf("the passphrase: %d ttl=%v until=%v", code2, got["ttl"], got["until"])
	}
	left = 24 * time.Hour
	if _, got = ask("/v1/wifi/credential", "android", host); got["ttl"] != float64(wifiTTL/time.Second) {
		t.Fatalf("a long-kept one is held no longer than %v: ttl=%v", wifiTTL, got["ttl"])
	}
}
