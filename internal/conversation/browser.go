// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package conversation

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// AuthorizePath is where an MCP sign-in starts in the owner's browser
// (t3code packages/contracts/src/environmentHttp.ts).
const AuthorizePath = "/oauth/mcp/authorize"

// SecretsAnswerScope lets this client answer agents' secret prompts with
// t3_secret_request. T3 grants it only to a sign-in that asks for it in its
// scope and that the owner approves from a signed-in browser with "Also let
// it answer secret prompts" ticked (t3code AuthSecretsAnswerScope). A
// pairing code never carries it.
const SecretsAnswerScope = "secrets:answer"

// accessScopes are the scopes T3 gives an outside client at each access
// level (t3code mcpClientScopes): what Jevons holds today, asked for by
// name beside SecretsAnswerScope.
func accessScopes(access string) []string {
	if access == "full-access" {
		return []string{"orchestration:read", "orchestration:operate", "settings:write", "source-control:write"}
	}
	return []string{"orchestration:read", "orchestration:operate"}
}

// AnswersSecrets reports whether the credential holds SecretsAnswerScope.
func (c *Credential) AnswersSecrets() bool { return slices.Contains(c.Scopes, SecretsAnswerScope) }

// BrowserArgs configures PairInBrowser.
type BrowserArgs struct {
	// URL is the environment's address (any path is dropped).
	URL string
	// Access is one of Accesses: the level the owner is asked to choose.
	Access string
	// ClientName is how the environment lists this client.
	ClientName string
	// Show puts the sign-in page in front of the owner (opens a browser,
	// prints the address). It gets the full authorize address.
	Show func(address string) error
	// HTTP defaults to http.DefaultClient; redirects are never followed.
	HTTP *http.Client
	// Now defaults to time.Now.
	Now func() time.Time
}

// PairInBrowser signs in through the owner's browser, asking T3 for
// SecretsAnswerScope with the access level's own scopes. The owner chooses
// the access, may tick "Also let it answer secret prompts", and approves;
// T3 then sends the browser to a one-shot listener on this machine's
// loopback, which takes the code. A sign-in approved without the box is a
// good sign-in all the same: the credential's Scopes say what was granted,
// and Jevons answers secret prompts only when they hold SecretsAnswerScope.
// No code or token appears in any error.
func PairInBrowser(ctx context.Context, args *BrowserArgs) (*Credential, error) {
	if !slices.Contains(Accesses, args.Access) {
		return nil, fmt.Errorf("access %q is not one of %s", args.Access, strings.Join(Accesses, ", "))
	}
	if args.Show == nil {
		return nil, errors.New("nothing to show the sign-in page with")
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
	// T3 matches a loopback redirect on host and path, not port (RFC 8252
	// §7.3), so the registered address takes this listener's port.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen for the browser's answer: %w", err)
	}
	defer ln.Close()
	redirect := fmt.Sprintf("http://%s%s", ln.Addr().String(), strings.TrimPrefix(RedirectURI, "http://127.0.0.1"))
	verifier, challenge := pkce()
	state := randomToken(16)
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {redirect},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"state":                 {state},
		"resource":              {origin + MCPPath},
		"scope":                 {strings.Join(append(accessScopes(args.Access), SecretsAnswerScope), " ")},
	}
	got := make(chan url.Values, 1)
	srv := &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(RedirectURI, "http://127.0.0.1")
			if r.Method != http.MethodGet || r.URL.Path != path {
				http.NotFound(w, r)
				return
			}
			answer := r.URL.Query()
			// Only the answer to this sign-in is taken; anything else on the
			// port (a stale tab, a guess) is told no and changes nothing.
			if answer.Get("state") != state {
				w.WriteHeader(400)
				fmt.Fprint(w, page("This is not the sign-in Jevons is waiting for. Start it again from the Mac."))
				return
			}
			select {
			case got <- answer:
			default:
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if answer.Get("code") == "" {
				fmt.Fprint(w, page("Jevons was not signed in. You can close this tab."))
				return
			}
			fmt.Fprint(w, page("Jevons has the sign-in. You can close this tab and look at the Mac."))
		}),
	}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	if err := args.Show(origin + AuthorizePath + "?" + q.Encode()); err != nil {
		return nil, err
	}
	var answer url.Values
	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("no answer from the browser: %w", ctx.Err())
	case answer = <-got:
	}
	authCode, err := approvedCode(answer, state, desc.Label, "it was declined in the browser")
	if err != nil {
		return nil, err
	}
	token, err := exchange(ctx, hc, origin, desc.Label, clientID, redirect, authCode, verifier)
	if err != nil {
		return nil, err
	}
	scopes := strings.Fields(token.Scope)
	if !slices.Contains(scopes, "orchestration:operate") {
		return nil, fmt.Errorf("%s approved read-only access, which cannot send messages; sign in again and choose %s", desc.Label, args.Access)
	}
	paired := now().UTC()
	return &Credential{
		Origin:        origin,
		EnvironmentID: desc.EnvironmentID,
		Label:         desc.Label,
		ClientID:      clientID,
		Access:        args.Access,
		AccessToken:   token.AccessToken,
		Scopes:        scopes,
		PairedAt:      paired,
		ExpiresAt:     paired.Add(time.Duration(token.ExpiresIn) * time.Second),
	}, nil
}

func page(words string) string {
	return "<!doctype html><meta charset=utf-8><title>Jevons</title><p style=\"font:17px system-ui;margin:2em\">" + html.EscapeString(words) + "</p>"
}
