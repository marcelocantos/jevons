// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"encoding/json"
	"fmt"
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

// A key Soniox gives no end for is refused: the Mac does not make one up.
func TestSonioxKeyWithNoEndIsRefused(t *testing.T) {
	for name, answer := range map[string]string{
		"none": `{"api_key":"snx_temp_abc"}`,
		"null": `{"api_key":"snx_temp_abc","expires_at":null}`,
		"zero": `{"api_key":"snx_temp_abc","expires_at":"0001-01-01T00:00:00Z"}`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(201)
			_, _ = w.Write([]byte(answer))
		}))
		g, err := (Soniox{api: srv.URL}).Grant(t.Context(), "primary", &GrantArgs{MaxSeconds: 120})
		srv.Close()
		if err == nil || len(g.Header) != 0 {
			t.Errorf("%s: a key with no end was granted", name)
			continue
		}
		if !strings.Contains(err.Error(), "without saying when it ends") || strings.Contains(err.Error(), "snx_temp_abc") {
			t.Errorf("%s: said %q", name, err)
		}
	}
}

// However a grant is printed, its credential is not.
func TestAPrintedGrantShowsNoCredential(t *testing.T) {
	g := Grant{ID: "g1", Provider: "soniox", Header: map[string]string{"Authorization": "Bearer snx_temp_abc"}}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		if one, held := fmt.Sprintf(verb, g), fmt.Sprintf(verb, &g); strings.Contains(one+held, "snx_temp_abc") {
			t.Errorf("%s shows it", verb)
		}
	}
}

// What may leave the Mac expires, soon, and has no key of the service's own
// anywhere in it.
func TestAGrantLendsOnlyWhatExpires(t *testing.T) {
	now := time.Now()
	good := func() Grant {
		return Grant{Provider: "soniox", URL: "wss://x", Header: map[string]string{"Authorization": "Bearer temporary"}, Body: "{}", Expires: now.Add(GrantOpenWindow)}
	}
	if g := good(); !g.Lends(now, "own", "") {
		t.Fatal("a temporary key was kept back")
	}
	for name, spoil := range map[string]func(*Grant){
		"no end":          func(g *Grant) { g.Expires = time.Time{} },
		"a distant end":   func(g *Grant) { g.Expires = now.Add(MaxGrantLife + time.Second) },
		"own in a value":  func(g *Grant) { g.Header["Authorization"] = "Bearer own" },
		"own in a name":   func(g *Grant) { g.Header["own"] = "x" },
		"own in the URL":  func(g *Grant) { g.URL += "?key=own" },
		"own in the body": func(g *Grant) { g.Body = `{"key":"own"}` },
	} {
		g := good()
		if spoil(&g); g.Lends(now, "", "own") {
			t.Errorf("%s: lent", name)
		}
	}
}
