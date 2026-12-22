// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package conversation

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Sign-in routes on a T3 Code environment (t3code packages/contracts/src/environmentHttp.ts).
const (
	RegisterPath = "/oauth/mcp/register"
	DecisionPath = "/oauth/mcp/decision"
	TokenPath    = "/oauth/mcp/token"

	// RedirectURI is registered for the sign-in. Nothing listens there: the
	// approval answers with the redirect in its body. T3 accepts a loopback
	// redirect for a client on the owner's machine.
	RedirectURI = "http://127.0.0.1/jevons"
	// SoftwareID names this client to T3.
	SoftwareID = "jevons"
)

// Accesses are T3's access levels for an outside MCP client
// (AuthMcpClientAccess). A message sent into a conversation runs at no
// more than this level, so it must be at least the conversation's own.
var Accesses = []string{"approval-required", "auto-accept-edits", "auto", "full-access"}

// PairArgs configures Pair.
type PairArgs struct {
	// URL is the environment's address (any path is dropped).
	URL string
	// PairingCode is a one-time code from the environment's Settings →
	// Sharing & access.
	PairingCode string
	// Access is one of Accesses.
	Access string
	// ClientName is how the environment lists this client.
	ClientName string
	// HTTP defaults to http.DefaultClient; redirects are never followed.
	HTTP *http.Client
	// Now defaults to time.Now.
	Now func() time.Time
}

// Pair signs in to the environment with a pairing code and returns the
// credential. The code is spent whether or not the rest succeeds. Neither
// the code nor the token appears in any error.
func Pair(ctx context.Context, args *PairArgs) (*Credential, error) {
	if !slices.Contains(Accesses, args.Access) {
		return nil, fmt.Errorf("access %q is not one of %s", args.Access, strings.Join(Accesses, ", "))
	}
	code := strings.TrimSpace(args.PairingCode)
	if code == "" {
		return nil, errors.New("the pairing code is empty")
	}
	origin, err := Origin(args.URL)
	if err != nil {
		return nil, err
	}
	now := time.Now
	if args.Now != nil {
		now = args.Now
	}
	hc := noRedirects(args.HTTP)
	desc, err := Describe(ctx, hc, origin)
	if err != nil {
		return nil, err
	}

	clientID, err := register(ctx, hc, origin, desc.Label, args.ClientName)
	if err != nil {
		return nil, err
	}
	verifier, challenge := pkce()
	state := randomToken(16)
	resource := origin + MCPPath
	var decided struct {
		RedirectTo string `json:"redirectTo"`
	}
	if err := postJSON(ctx, hc, origin+DecisionPath, map[string]any{
		"authorization": map[string]any{
			"response_type":         "code",
			"client_id":             clientID,
			"redirect_uri":          RedirectURI,
			"code_challenge":        challenge,
			"code_challenge_method": "S256",
			"state":                 state,
			"resource":              resource,
		},
		"decision": map[string]any{"_tag": "pairing-code", "access": args.Access, "code": code},
	}, &decided); err != nil {
		return nil, fmt.Errorf("%s did not approve the sign-in: %w", desc.Label, err)
	}
	redirect, err := url.Parse(decided.RedirectTo)
	if err != nil || decided.RedirectTo == "" {
		return nil, fmt.Errorf("%s answered the sign-in with an address this version cannot read", desc.Label)
	}
	authCode, err := approvedCode(redirect.Query(), state, desc.Label, "check the pairing code and try again")
	if err != nil {
		return nil, err
	}
	token, err := exchange(ctx, hc, origin, desc.Label, clientID, RedirectURI, authCode, verifier)
	if err != nil {
		return nil, err
	}
	paired := now().UTC()
	return &Credential{
		Origin:        origin,
		EnvironmentID: desc.EnvironmentID,
		Label:         desc.Label,
		ClientID:      clientID,
		Access:        args.Access,
		AccessToken:   token.AccessToken,
		Scopes:        strings.Fields(token.Scope),
		PairedAt:      paired,
		ExpiresAt:     paired.Add(time.Duration(token.ExpiresIn) * time.Second),
	}, nil
}

// register names this client to the environment and returns its client id.
func register(ctx context.Context, hc *http.Client, origin, label, name string) (string, error) {
	var registered struct {
		ClientID string `json:"client_id"`
	}
	if err := postJSON(ctx, hc, origin+RegisterPath, map[string]any{
		"client_name":   name,
		"redirect_uris": []string{RedirectURI},
		"software_id":   SoftwareID,
	}, &registered); err != nil {
		return "", fmt.Errorf("register with %s: %w", label, err)
	}
	if registered.ClientID == "" {
		return "", fmt.Errorf("%s registered no client id", label)
	}
	return registered.ClientID, nil
}

// pkce is a fresh PKCE verifier and its S256 challenge.
func pkce() (verifier, challenge string) {
	verifier = randomToken(32)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

// approvedCode is the authorization code a sign-in's redirect carries,
// once its state matches.
func approvedCode(q url.Values, state, label, hint string) (string, error) {
	authCode := q.Get("code")
	if authCode == "" || q.Get("state") != state {
		reason := q.Get("error_description")
		if reason == "" {
			reason = hint
		}
		return "", fmt.Errorf("%s did not approve the sign-in: %s", label, reason)
	}
	return authCode, nil
}

type issued struct {
	AccessToken string  `json:"access_token"`
	TokenType   string  `json:"token_type"`
	ExpiresIn   float64 `json:"expires_in"`
	// Scope is what T3 granted, space-separated (secrets:answer among
	// them only when the owner ticked it).
	Scope string `json:"scope"`
}

// exchange spends an authorization code for the bearer token.
func exchange(ctx context.Context, hc *http.Client, origin, label, clientID, redirectURI, authCode, verifier string) (issued, error) {
	resource := origin + MCPPath
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {authCode},
		"redirect_uri":  {redirectURI},
		"client_id":     {clientID},
		"code_verifier": {verifier},
		"resource":      {resource},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+TokenPath, strings.NewReader(form.Encode()))
	if err != nil {
		return issued{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var token issued
	if err := doJSON(hc, req, &token); err != nil {
		return issued{}, fmt.Errorf("%s refused the sign-in: %w", label, err)
	}
	if token.AccessToken == "" || !strings.EqualFold(token.TokenType, "bearer") || token.ExpiresIn <= 0 {
		return issued{}, fmt.Errorf("%s issued no usable bearer token", label)
	}
	return token, nil
}

func randomToken(n int) string {
	b := make([]byte, n)
	// crypto/rand.Read never fails on the platforms Go supports.
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func postJSON(ctx context.Context, hc *http.Client, endpoint string, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return doJSON(hc, req, out)
}

// doJSON sends req and decodes a 2xx JSON answer. A refusal comes back as
// the environment's own words: its error bodies carry a message or an OAuth
// error_description.
func doJSON(hc *http.Client, req *http.Request, out any) error {
	resp, err := hc.Do(req)
	if err != nil {
		return transportError(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return transportError(err)
	}
	if resp.StatusCode/100 != 2 {
		var refusal struct {
			Message          string `json:"message"`
			ErrorDescription string `json:"error_description"`
			Error            string `json:"error"`
		}
		_ = json.Unmarshal(b, &refusal)
		for _, s := range []string{refusal.Message, refusal.ErrorDescription, refusal.Error} {
			if s != "" {
				return fmt.Errorf("%s (HTTP %d)", s, resp.StatusCode)
			}
		}
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("an answer this version does not understand: %w", err)
	}
	return nil
}
