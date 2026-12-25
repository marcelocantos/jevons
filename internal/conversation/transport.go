// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Package conversation reads and writes a single configured T3 conversation.
package conversation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Routes on a T3 Code environment (t3code packages/contracts/src/environmentHttp.ts).
const (
	DescriptorPath = "/.well-known/t3/environment"
	MCPPath        = "/mcp"
)

const (
	// ProtocolVersion is the only MCP version a T3 /mcp registers
	// (t3code PeerMcpClient.ts).
	ProtocolVersion = "2025-06-18"

	// maxResponseBytes bounds what is read from the environment.
	maxResponseBytes = 4 << 20
)

// Descriptor is the part of an environment's public descriptor this
// package reads.
type Descriptor struct {
	EnvironmentID string `json:"environmentId"`
	Label         string `json:"label"`
}

type Credential struct {
	Origin        string `json:"origin"`
	EnvironmentID string `json:"environment_id"`
	Label         string `json:"label"`
	ClientID      string `json:"client_id"`
	Access        string `json:"access"`
	AccessToken   string `json:"t3_access_token"`
	// Scopes is what T3 granted at sign-in, as its token answer says.
	// Empty for a sign-in before Jevons kept them: such a credential holds
	// no SecretsAnswerScope.
	Scopes    []string  `json:"scopes,omitempty"`
	PairedAt  time.Time `json:"paired_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Expired reports whether the token has run out at now.
func (c *Credential) Expired(now time.Time) bool { return !now.Before(c.ExpiresAt) }

// Origin normalises a T3 address to its origin. The pairing code and then
// the token travel to it, so plain http is accepted only where the
// network already keeps them private: this machine, or a Tailscale
// address (the rule t3code PeerLinks.ts peerOrigin applies).
func Origin(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", fmt.Errorf("%q is not an http or https address", raw)
	}
	if u.User != nil {
		return "", fmt.Errorf("%q carries credentials in the address; give the plain address", raw)
	}
	if u.Scheme == "http" && !privateHost(u.Hostname()) {
		return "", fmt.Errorf("%q is plain http, which would send the sign-in unencrypted; use its https address, or its Tailscale or loopback address", raw)
	}
	return u.Scheme + "://" + u.Host, nil
}

// tailnet is Tailscale's address range (CGNAT, RFC 6598).
var tailnet = netip.MustParsePrefix("100.64.0.0/10")

func privateHost(host string) bool {
	if host == "localhost" {
		return true
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return addr.IsLoopback() || tailnet.Contains(addr.Unmap())
}

// noRedirects is hc that never follows a redirect: only the origin that
// was checked may receive a pairing code or the token.
func noRedirects(hc *http.Client) *http.Client {
	if hc == nil {
		hc = http.DefaultClient
	}
	cp := *hc
	cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &cp
}

// Describe reads the environment's descriptor at origin. It sends no
// credential.
func Describe(ctx context.Context, hc *http.Client, origin string) (Descriptor, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+DescriptorPath, nil)
	if err != nil {
		return Descriptor{}, err
	}
	resp, err := noRedirects(hc).Do(req)
	if err != nil {
		return Descriptor{}, transportError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Descriptor{}, fmt.Errorf("nothing at %s answered as a T3 Code environment (HTTP %d)", origin, resp.StatusCode)
	}
	var d Descriptor
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&d); err != nil || d.EnvironmentID == "" {
		return Descriptor{}, fmt.Errorf("nothing at %s answered as a T3 Code environment", origin)
	}
	return d, nil
}

// noAnswerKind classifies why a call got no answer (Error.Kind).
func noAnswerKind(err error) string {
	var ne net.Error
	switch {
	case errors.As(err, &ne) && ne.Timeout(), errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "refused"
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return "reset"
	}
	return "network"
}

func transportError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return errors.New("timed out")
	}
	return err
}

// Error is a failed tool call, classified for the caller's retry policy.
type Error struct {
	// Status is the HTTP status, 0 when the request never got an answer.
	Status int
	// Code is T3's failure code when it refused the tool call
	// (OrchestratorMcpFailure: invalid_request, capability_denied, …).
	Code    string
	Message string
	// Kind classifies a call that got no answer (Status 0) for logs and
	// health: "timeout", "refused", "reset" or "network". It never carries
	// what was sent or answered.
	Kind string
	// Permanent means retrying the same call cannot succeed.
	Permanent bool
	// Unauthorized means the environment no longer accepts the token:
	// pairing again fixes it.
	Unauthorized bool
}

func (e *Error) Error() string { return e.Message }

// Client calls one environment's MCP tools with a credential. It keeps
// one MCP session, opening a new one when the environment forgets it
// (T3 keeps sessions in memory, so a restart there answers 404).
type Client struct {
	cred Credential
	hc   *http.Client
	now  func() time.Time
	name string

	// mu serialises calls: they share the session and the request ids.
	mu      sync.Mutex
	session string
	nextID  int
}

// ClientArgs configures NewClient.
type ClientArgs struct {
	Credential *Credential
	// HTTP defaults to http.DefaultClient; redirects are never followed.
	HTTP *http.Client
	// ClientName goes in the MCP initialize handshake.
	ClientName string
	Now        func() time.Time
}

// NewClient returns a client for the credential's environment.
func NewClient(args *ClientArgs) *Client {
	now := args.Now
	if now == nil {
		now = time.Now
	}
	name := args.ClientName
	if name == "" {
		name = "Jevons"
	}
	return &Client{cred: *args.Credential, hc: noRedirects(args.HTTP), now: now, name: name}
}

// CallTool calls a tool and decodes its JSON result into out (which may
// be nil). Every failure is an *Error.
func (c *Client) CallTool(ctx context.Context, tool string, args map[string]any, out any) error {
	return c.CallToolChecked(ctx, tool, args, out, nil)
}

// CallToolChecked authorizes a remote command after session setup and
// before each invocation, including a reconnect after a missing session.
func (c *Client) CallToolChecked(ctx context.Context, tool string, args map[string]any, out any, allowed func() bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cred.Expired(c.now()) {
		return &Error{Unauthorized: true, Message: fmt.Sprintf(
			"the sign-in to %s expired on %s. Check the Jevons connection.",
			c.cred.Label, c.cred.ExpiresAt.Format(time.DateOnly))}
	}
	if c.session == "" {
		if err := c.openSession(ctx); err != nil {
			return err
		}
	}
	if allowed != nil && !allowed() {
		return ErrThreadUnavailable
	}
	resp, err := c.toolsCall(ctx, tool, args)
	if err != nil {
		return err
	}
	if resp.status == http.StatusNotFound {
		c.session = ""
		if err := c.openSession(ctx); err != nil {
			return err
		}
		if allowed != nil && !allowed() {
			return ErrThreadUnavailable
		}
		if resp, err = c.toolsCall(ctx, tool, args); err != nil {
			return err
		}
	}
	if err := c.httpFailure(resp.status); err != nil {
		return err
	}
	return decodeToolResult(tool, resp, out)
}

// UploadPrefix is the only path an attachment upload may be posted to
// (t3code apps/server/src/assets/AttachmentUpload.ts).
const UploadPrefix = "/api/attachments/upload/"

// uploadPath is one signed token under the prefix, as T3's contract has
// it (packages/contracts/src/assets.ts): no further path, query or dots
// that climb out.
var uploadPath = regexp.MustCompile(`^` + UploadPrefix + `[\w-]+(\.[\w-]+)*$`)

// Upload posts a file's exact bytes to an upload path the environment
// issued (t3_attachment_prepare_upload's relativeUrl). The path is
// signed, so the request carries no credential, and it is always taken
// relative to the credential's own origin: an answer cannot send the
// bytes anywhere else.
func (c *Client) Upload(ctx context.Context, relativeURL, mime string, data []byte) error {
	if !uploadPath.MatchString(relativeURL) {
		return &Error{Permanent: true, Message: fmt.Sprintf("%s gave an upload address this daemon will not use", c.cred.Label)}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cred.Origin+relativeURL, bytes.NewReader(data))
	if err != nil {
		return &Error{Permanent: true, Message: err.Error()}
	}
	req.Header.Set("Content-Type", mime)
	resp, err := c.hc.Do(req)
	if err != nil {
		return &Error{Kind: noAnswerKind(err), Message: fmt.Sprintf("%s stopped answering: %v", c.cred.Label, transportError(err))}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
	if resp.StatusCode/100 != 2 {
		return &Error{Message: fmt.Sprintf("%s refused the image upload (HTTP %d)", c.cred.Label, resp.StatusCode)}
	}
	return nil
}

// openSession checks the environment is still the one the credential is
// for, then runs the MCP handshake.
func (c *Client) openSession(ctx context.Context) error {
	desc, err := Describe(ctx, c.hc, c.cred.Origin)
	if err != nil {
		return &Error{Message: err.Error()}
	}
	if desc.EnvironmentID != c.cred.EnvironmentID {
		// Another machine has the address now (a reused LAN address, a
		// moved hostname): it must not receive the token.
		return &Error{Message: fmt.Sprintf(
			"%s now answers as a different T3 environment (%s); the sign-in was not sent. Check the Jevons connection.",
			c.cred.Origin, desc.Label)}
	}
	resp, err := c.post(ctx, "", map[string]any{
		"jsonrpc": "2.0", "id": 0, "method": "initialize",
		"params": map[string]any{
			"protocolVersion": ProtocolVersion,
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": c.name, "version": "1"},
		},
	})
	if err != nil {
		return err
	}
	if err := c.httpFailure(resp.status); err != nil {
		return err
	}
	session := resp.header.Get("Mcp-Session-Id")
	if session == "" {
		return &Error{Status: resp.status, Message: "the T3 environment did not start an MCP session"}
	}
	notified, err := c.post(ctx, session, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	if err != nil {
		return err
	}
	if err := c.httpFailure(notified.status); err != nil {
		return err
	}
	c.session = session
	return nil
}

func (c *Client) toolsCall(ctx context.Context, tool string, args map[string]any) (*rpcResponse, error) {
	c.nextID++
	return c.post(ctx, c.session, map[string]any{
		"jsonrpc": "2.0", "id": c.nextID, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args},
	})
}

type rpcResponse struct {
	status int
	header http.Header
	body   []byte
	sse    bool
}

func (c *Client) post(ctx context.Context, session string, msg any) (*rpcResponse, error) {
	b, err := json.Marshal(msg)
	if err != nil {
		return nil, &Error{Permanent: true, Message: "encode the call: " + err.Error()}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cred.Origin+MCPPath, bytes.NewReader(b))
	if err != nil {
		return nil, &Error{Permanent: true, Message: err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+c.cred.AccessToken)
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
		req.Header.Set("Mcp-Protocol-Version", ProtocolVersion)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, &Error{Kind: noAnswerKind(err), Message: fmt.Sprintf("%s stopped answering: %v", c.cred.Label, transportError(err))}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, &Error{Kind: noAnswerKind(err), Message: fmt.Sprintf("%s stopped answering: %v", c.cred.Label, transportError(err))}
	}
	return &rpcResponse{
		status: resp.StatusCode,
		header: resp.Header,
		body:   body,
		sse:    strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream"),
	}, nil
}

// httpFailure classifies a non-success status. 404 is handled by the
// caller (a forgotten session) before it gets here.
func (c *Client) httpFailure(status int) error {
	switch {
	case status/100 == 2:
		return nil
	case status == http.StatusUnauthorized:
		return &Error{Status: status, Unauthorized: true, Message: fmt.Sprintf(
			"%s no longer accepts this sign-in (revoked or expired). Check the Jevons connection.",
			c.cred.Label)}
	case status == http.StatusForbidden:
		return &Error{Status: status, Message: fmt.Sprintf("%s refused the call (HTTP 403)", c.cred.Label)}
	case status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status/100 == 5 || status == http.StatusNotFound:
		return &Error{Status: status, Message: fmt.Sprintf("%s answered HTTP %d", c.cred.Label, status)}
	default:
		return &Error{Status: status, Permanent: true, Message: fmt.Sprintf("%s rejected the call (HTTP %d)", c.cred.Label, status)}
	}
}

// rpcMessages are the JSON-RPC messages in a response: the body itself,
// or each `data:` event of a server-sent stream.
func rpcMessages(resp *rpcResponse) [][]byte {
	if !resp.sse {
		return [][]byte{resp.body}
	}
	var out [][]byte
	var event []string
	flush := func() {
		if len(event) > 0 {
			out = append(out, []byte(strings.Join(event, "\n")))
			event = nil
		}
	}
	for line := range strings.SplitSeq(string(resp.body), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			flush()
			continue
		}
		if data, ok := strings.CutPrefix(line, "data:"); ok {
			event = append(event, strings.TrimPrefix(data, " "))
		}
	}
	flush()
	return out
}

func decodeToolResult(tool string, resp *rpcResponse, out any) error {
	type content struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	var msg struct {
		Result *struct {
			Content []content `json:"content"`
			IsError bool      `json:"isError"`
		} `json:"result"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	found := false
	for _, raw := range rpcMessages(resp) {
		msg.Result, msg.Error = nil, nil
		if json.Unmarshal(raw, &msg) == nil && (msg.Result != nil || msg.Error != nil) {
			found = true
			break
		}
	}
	if !found {
		return &Error{Status: resp.status, Message: tool + ": the T3 environment answered in a shape this version does not understand"}
	}
	if msg.Error != nil {
		return &Error{Status: resp.status, Permanent: true, Message: fmt.Sprintf("%s: %s", tool, msg.Error.Message)}
	}
	var text strings.Builder
	for _, c := range msg.Result.Content {
		text.WriteString(c.Text)
	}
	if msg.Result.IsError {
		var failure struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		if json.Unmarshal([]byte(text.String()), &failure) != nil || failure.Message == "" {
			failure.Message = text.String()
		}
		return &Error{
			Status:  resp.status,
			Code:    failure.Code,
			Message: fmt.Sprintf("%s: %s", tool, failure.Message),
			// A malformed request stays malformed; anything else (a
			// busy or restarting environment) may pass on a retry.
			Permanent: failure.Code == "invalid_request",
		}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal([]byte(text.String()), out); err != nil {
		return &Error{Status: resp.status, Permanent: true, Message: fmt.Sprintf("%s: an answer this version does not understand", tool)}
	}
	return nil
}
