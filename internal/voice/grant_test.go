// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The service asks Soniox for the narrowest key it issues: real-time
// transcription only, one stream, opened within the window, no longer than
// the session may last. Its own key goes only in that request's header.
func TestSonioxGrantAsksForTheNarrowestKey(t *testing.T) {
	var asked map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/auth/temporary-api-key" || r.Header.Get("Authorization") != "Bearer primary" {
			w.WriteHeader(401)
			return
		}
		if json.NewDecoder(r.Body).Decode(&asked) != nil {
			w.WriteHeader(400)
			return
		}
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"api_key":"snx_temp_abc","expires_at":"2026-12-14T10:00:30Z"}`))
	}))
	defer srv.Close()
	g, err := (Soniox{api: srv.URL}).Grant(t.Context(), "primary", &GrantArgs{MaxSeconds: 120, Brief: Brief{Terms: []string{"Jevons"}}})
	if err != nil {
		t.Fatal(err)
	}
	if asked["usage_type"] != "transcribe_websocket" || asked["single_use"] != true ||
		asked["expires_in_seconds"] != float64(GrantOpenWindow/time.Second) || asked["max_session_duration_seconds"] != float64(120) {
		t.Fatalf("wrong key request: %v", asked)
	}
	if g.Header["Authorization"] != "Bearer snx_temp_abc" || g.URL != sonioxURL || g.MaxSeconds != 120 || g.Expires.IsZero() {
		t.Fatalf("wrong grant: %+v", g)
	}
	if strings.Contains(g.Body, "primary") || strings.Contains(g.Body, "api_key") {
		t.Fatal("the start message carries a key")
	}
	var start sonioxStart
	if json.Unmarshal([]byte(g.Body), &start) != nil || start.Model != sonioxModel || start.SampleRate != SampleRate || start.Context == nil || start.Context.Terms[0] != "Jevons" {
		t.Fatalf("wrong start message: %s", g.Body)
	}
	// A refusal names the provider and its status, never the key.
	if _, err := (Soniox{api: srv.URL}).Grant(t.Context(), "wrong", &GrantArgs{MaxSeconds: 1}); err == nil || strings.Contains(err.Error(), "wrong") {
		t.Fatalf("refusal not reported cleanly: %v", err)
	}
}

// A speech grant carries the service's Google key only when it could ride
// in a header: nothing a stray newline or space could split.
func TestGoogleGrantChecksItsKey(t *testing.T) {
	req := &Request{Voice: Google{}.DefaultVoice(), Text: "Both routes finish by the river."}
	for _, bad := range []string{"", "key with space", "key\r\nX-Injected: 1"} {
		req.Key = bad
		if _, err := (Google{}).Grant(req); err == nil {
			t.Fatalf("a key %q was granted", bad)
		}
	}
	req.Key = "AIzaSyntheticKey"
	if g, err := (Google{}).Grant(req); err != nil || g.Header["X-Goog-Api-Key"] != req.Key {
		t.Fatalf("a good key was refused: %v", err)
	}
}
