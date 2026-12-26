// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

// A Grant is everything a paired device needs to reach a provider itself:
// where to connect, the headers that carry the credential, and what to send
// first. The device's native host holds it in memory for one session and
// never shows it to the pad's Luau, writes it to a replica or logs it.
//
// The credential is always a short-lived one made for the one session, never
// a key of the service's own (Lends): Soniox issues a temporary key locked to
// real-time transcription, good for one stream, usable to open it for
// GrantOpenWindow and capped at the session's length. Google Cloud
// Text-to-Speech has nothing of the kind for the API key Jevons holds
// (docs.cloud.google.com, read 2026-12-25: a short-lived OAuth token needs a
// service account and carries the whole cloud-platform scope, Credential
// Access Boundaries cover Cloud Storage alone, and Gemini's ephemeral tokens
// the Live API alone), so there is no speech grant: the Mac asks Google
// itself and sends the pad the clip (service, relaySpeech).
type Grant struct {
	// ID names a grant in its host's reports on it; it is not a credential.
	ID       string            `json:"id,omitempty"`
	Provider string            `json:"provider"`
	URL      string            `json:"url"`
	Header   map[string]string `json:"header"`
	// Body is the first text message of the stream: JSON, sent as it is.
	Body string `json:"body"`
	// Expires is when the credential can no longer open a stream. A grant
	// without it is not sent (Lends) and not taken by a host.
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
}

// String is a grant in a log or an error: never its credential, whatever the verb.
func (g Grant) String() string { return "grant " + g.ID + " from " + g.Provider }

// GoString is the same for %#v.
func (g Grant) GoString() string { return g.String() }

// MaxGrantLife is the longest a grant's credential may stay usable to open a
// stream: longer than any the service asks for (warm.go), short enough that a
// copy of one is soon worth nothing.
const MaxGrantLife = 10 * time.Minute

// Lends is whether the grant may leave the Mac at now: its credential
// expires, within MaxGrantLife, and none of own, the service's long-lived
// keys, is anywhere in it.
func (g *Grant) Lends(now time.Time, own ...string) bool {
	if g.Expires.IsZero() || g.Expires.After(now.Add(MaxGrantLife)) {
		return false
	}
	carries := func(s string) bool {
		for _, key := range own {
			if key != "" && strings.Contains(s, key) {
				return true
			}
		}
		return false
	}
	for name, value := range g.Header {
		if carries(name) || carries(value) {
			return false
		}
	}
	return !carries(g.URL) && !carries(g.Body)
}

const (
	sonioxAPI = "https://api.soniox.com"
	// GrantOpenWindow is how long a temporary Soniox key can open its one
	// stream. After this window the key can only resume that existing
	// stream, with its reconnect token, until the stream itself expires.
	GrantOpenWindow = 30 * time.Second
	// sonioxMaxGrant bounds the answer to a key request.
	sonioxMaxGrant = 16 << 10
)

// errNoEnd is a key Soniox issued without saying when it lapses. The key is not used.
var errNoEnd = errors.New("Soniox gave a temporary key without saying when it ends, so it was not used")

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
	if out.Expires.IsZero() {
		// No end is made up for it: a key that may never lapse does not leave the Mac.
		return Grant{}, errNoEnd
	}
	start, err := json.Marshal(sonioxStartFor(args.Brief))
	if err != nil {
		return Grant{}, err
	}
	url := s.url
	if url == "" {
		url = sonioxURL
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
