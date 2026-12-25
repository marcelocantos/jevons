// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

// A Grant is everything a paired device needs to reach a provider itself:
// where to connect, the headers that carry the credential, and what to send
// first. The device's native host holds it in memory for one session and
// never shows it to the pad's Luau, writes it to a replica or logs it.
//
// The credential is the narrowest the provider offers. Soniox issues a
// temporary key locked to real-time transcription, good for one stream,
// usable to open it for GrantOpenWindow and capped at the session's
// length. Google Cloud Text-to-Speech has no short-lived form of an API
// key (a short-lived OAuth token needs a service account, which Jevons
// does not hold), so a speech grant carries the service's own key.
type Grant struct {
	// ID names a grant in its host's reports on it (a recognition grant) or
	// in the pad's (a speech grant: the pad's own name for the fetch, kept
	// by the Mac as the charge's name); it is not a credential.
	ID       string            `json:"id,omitempty"`
	Provider string            `json:"provider"`
	URL      string            `json:"url"`
	Header   map[string]string `json:"header"`
	// Body is the first text message of a stream (recognition) or the
	// request body (speech): JSON, sent as it is.
	Body string `json:"body"`
	// Expires is when the credential can no longer open a stream; zero
	// when the provider sets no limit.
	Expires time.Time `json:"expires,omitzero"`
	// MaxSeconds bounds one recognition stream; the provider ends it there.
	MaxSeconds int `json:"max_seconds,omitempty"`
	// RelayForSeconds once routed subsequent dictations through the relay
	// while a device's direct slots were occupied. The service no longer
	// caps direct keys (credential.go) and never sets it; hosts still read it.
	RelayForSeconds int `json:"relay_for_seconds,omitempty"`
	// Warm says the key was made ahead of the tap and kept on the Mac:
	// metadata for the host's timing log.
	Warm bool `json:"warm,omitempty"`
	// Mime and Field describe a speech answer: the JSON field that holds
	// the audio, as base64, and its type.
	Mime  string `json:"mime,omitempty"`
	Field string `json:"field,omitempty"`
}

const (
	sonioxAPI = "https://api.soniox.com"
	// GrantOpenWindow is how long a temporary Soniox key can open its one
	// stream: the device asks for it as dictation starts and connects at
	// once, so a key that leaks later is already useless.
	GrantOpenWindow = 30 * time.Second
	// sonioxMaxGrant bounds the answer to a key request.
	sonioxMaxGrant = 16 << 10
)

// GrantArgs shapes a Soniox grant.
type GrantArgs struct {
	// MaxSeconds is the longest the one stream may last: the dictation
	// limit, or what is left of the day's allowance if that is less.
	MaxSeconds int
	Brief      Brief
}

// Grant asks Soniox for a temporary key (docs.soniox.com/authentication/
// temporary-api-keys, read 2026-12-14): usage_type transcribe_websocket,
// single_use, expires_in_seconds 1..3600 (how long it can open a stream),
// max_session_duration_seconds 1..18000 (how long that stream may run).
// The service's own key goes only to Soniox, in this request's header.
func (s Soniox) Grant(ctx context.Context, key string, args *GrantArgs) (Grant, error) {
	api := s.api
	if api == "" {
		api = sonioxAPI
	}
	if args.MaxSeconds < 1 {
		return Grant{}, unusable("Soniox")
	}
	body, err := json.Marshal(map[string]any{
		"usage_type":                   "transcribe_websocket",
		"expires_in_seconds":           int(GrantOpenWindow / time.Second),
		"single_use":                   true,
		"max_session_duration_seconds": args.MaxSeconds,
	})
	if err != nil {
		return Grant{}, err
	}
	call, err := http.NewRequestWithContext(ctx, http.MethodPost, api+"/v1/auth/temporary-api-key", bytes.NewReader(body))
	if err != nil {
		return Grant{}, err
	}
	call.Header.Set("Authorization", "Bearer "+key)
	call.Header.Set("Content-Type", "application/json")
	res, err := noRedirects.Do(call)
	if err != nil {
		return Grant{}, unreachable("Soniox")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusCreated {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, maxErrorBody))
		return Grant{}, refused("Soniox", res.StatusCode)
	}
	var out struct {
		Key     string    `json:"api_key"`
		Expires time.Time `json:"expires_at"`
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, sonioxMaxGrant))
	if err != nil {
		return Grant{}, unreachable("Soniox")
	}
	if json.Unmarshal(raw, &out) != nil || out.Key == "" || !keychainLike(out.Key) {
		return Grant{}, unusable("Soniox")
	}
	start, err := json.Marshal(sonioxStartFor(args.Brief))
	if err != nil {
		return Grant{}, err
	}
	url := s.url
	if url == "" {
		url = sonioxURL
	}
	if out.Expires.IsZero() {
		out.Expires = time.Now().Add(GrantOpenWindow)
	}
	return Grant{
		Provider: "soniox", URL: url,
		Header:  map[string]string{"Authorization": "Bearer " + out.Key},
		Body:    string(start),
		Expires: out.Expires, MaxSeconds: args.MaxSeconds,
	}, nil
}

// keychainLike is a credential that can travel in a header: printable
// ASCII without spaces, of a sane length.
func keychainLike(s string) bool {
	if len(s) == 0 || len(s) > 1024 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] > '~' {
			return false
		}
	}
	return true
}

// Grant is a Google speech request for the device to make itself: the
// same request Synthesize makes, with the service's key in its header.
func (g Google) Grant(req *Request) (Grant, error) {
	if !keychainLike(req.Key) {
		return Grant{}, unusable("Google")
	}
	base := g.baseURL
	if base == "" {
		base = googleURL
	}
	body, err := g.body(req)
	if err != nil {
		return Grant{}, err
	}
	return Grant{
		Provider: "google", URL: base + "/v1/text:synthesize",
		Header: map[string]string{"X-Goog-Api-Key": req.Key, "Content-Type": "application/json"},
		Body:   string(body), Mime: g.Mime(), Field: "audioContent",
	}, nil
}
