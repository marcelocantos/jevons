// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package liveloc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ProductionOrigin is the only origin whose create key lives in the login
// keychain. A lab or loopback relay uses a key piped on standard input.
const ProductionOrigin = "https://share-relay.open-share-host.workers.dev"

// CredentialBound reports whether origin is a bare origin a create key or
// write token may be sent to. https is allowed. http is allowed only for
// loopback, so a lab can run on this machine. A user, a query, a fragment
// or a path is rejected before any request is made.
func CredentialBound(origin string) error {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return errors.New("a live location host must be a bare https origin")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		switch u.Hostname() {
		case "127.0.0.1", "localhost", "::1":
			return nil
		}
	}
	return errors.New("a live location host must be a bare https origin")
}

// ErrGone is the host's one answer for a share it does not serve: ended,
// stopped or never there. A publisher that gets it stops.
var ErrGone = errors.New("the share is gone from the host")

// Relay is the public host, by its origin.
type Relay struct {
	Origin string
	Client *http.Client
}

func (r Relay) do(ctx context.Context, method, id, token string, body []byte, header map[string]string) (int, []byte, error) {
	if err := CredentialBound(r.Origin); err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(r.Origin, "/")+"/b/"+id, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	base := r.Client
	if base == nil {
		base = &http.Client{Timeout: 15 * time.Second}
	}
	// A redirect would carry the bearer to somewhere this credential was
	// not minted for. The caller sees the redirect and stops.
	client := &http.Client{Transport: base.Transport, CheckRedirect: refuseRedirect, Jar: base.Jar, Timeout: base.Timeout}
	res, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 4096))
	return res.StatusCode, data, err
}

func refuseRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// Start puts a share on the host until the given time, holding the first
// sealed message. createKey is the owner's key for this host.
func (r Relay) Start(ctx context.Context, s Share, createKey string, until time.Time, blob []byte) error {
	status, _, err := r.do(ctx, "POST", s.ID, createKey, blob, map[string]string{
		"X-Until":      strconv.FormatInt(until.UnixMilli(), 10),
		"X-Write-Hash": s.WriteHash(),
	})
	if err != nil {
		return err
	}
	switch status {
	case 201:
		return nil
	case 404:
		return errors.New("the host refused to start a share (check the create key, request and share limit)")
	}
	return fmt.Errorf("the host refused to start a share: status %d", status)
}

// Put replaces the share's sealed message.
func (r Relay) Put(ctx context.Context, s Share, blob []byte) error {
	status, _, err := r.do(ctx, "PUT", s.ID, s.Write, blob, nil)
	if err != nil {
		return err
	}
	if status == 404 {
		return ErrGone
	}
	if status != 204 {
		return fmt.Errorf("the host refused a position: status %d", status)
	}
	return nil
}

// Stop deletes the share from the host. A share already gone is stopped.
func (r Relay) Stop(ctx context.Context, s Share) error {
	status, _, err := r.do(ctx, "DELETE", s.ID, s.Write, nil, nil)
	if err != nil {
		return err
	}
	if status != 204 && status != 404 {
		return fmt.Errorf("the host refused to stop a share: status %d", status)
	}
	return nil
}

// Get fetches the share's blob as the page does, with no credential.
func (r Relay) Get(ctx context.Context, id string) ([]byte, error) {
	status, body, err := r.do(ctx, "GET", id, "", nil, nil)
	if err != nil {
		return nil, err
	}
	if status == 404 {
		return nil, ErrGone
	}
	if status != 200 {
		return nil, fmt.Errorf("status %d", status)
	}
	return body, nil
}
