// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// A wake is "sync now" and nothing else (docs/design/wake.md). Only the
// device's push address crosses to Google or Apple: no title, text, topic
// id or name. The device fetches the facts over its own replica and raises
// its own notification from them.
//
// wakeMessage is all a wake says. High asks the provider to deliver at once
// (FCM HIGH). It is set when an alert appeared or changed; a wake that only
// takes alerts down is NORMAL, so a provider that sees too many
// high-priority pushes that show nothing does not start delaying the ones
// that do. Ref is set on a high wake: an opaque name for the alert that
// changed (wakeBook.ref), which says nothing to anyone without the
// service's key. iOS turns a wake with a Ref into a visible alert whose
// extension asks the service what it is (GET /v1/pad/alert); Android's
// wake stays "sync now", since its app raises the alert itself.
type wakeMessage struct {
	High bool
	Ref  string
}

type wakeSender func(ctx context.Context, a wakeAddress, m wakeMessage) error

// wakeKeys names the provider credentials in the login keychain, each as
// "service/account" (jevons.json wake_fcm and wake_apns). The FCM item is
// the Firebase service account's JSON, the APNs item the token-signing key
// (.p8 PEM), each base64-encoded, as the Otherapp push stored them.
type wakeKeys struct {
	FCM  string `json:"wake_fcm,omitempty"`
	APNs string `json:"wake_apns,omitempty"`
	// APNsTeam is the Apple team that owns the APNs key. Not a secret.
	APNsTeam string `json:"wake_apns_team,omitempty"`
	// APNsProduction sends to Apple's production gateway an address whose
	// row does not say which environment its build is signed for (a build
	// from before the app wrote its aps-environment with the token). An
	// address that says so is sent where it says. A token from one
	// environment is refused by the other, so the default is the sandbox the
	// development-signed app uses.
	APNsProduction bool `json:"wake_apns_production,omitempty"`
}

// wakeBundle is the app the pushes are for (APNs topic).
const wakeBundle = "com.canticode.jevons"

var (
	errFCM  = errors.New("FCM wake credential unavailable or invalid")
	errAPNs = errors.New("APNs wake credential unavailable or invalid")
)

var fcmProject = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
var apnsKeyID = regexp.MustCompile(`^[A-Z0-9]{10}$`)

// keychainItem splits "service/account".
func keychainItem(name string) (string, string, bool) {
	service, account, ok := strings.Cut(name, "/")
	return service, account, ok && keychainSafe(service) && keychainSafe(account)
}

// readWakeItem reads one base64 keychain item. A read that fails says only
// which item; the value never reaches a log or an error.
func readWakeItem(load func(string, string) (string, error), name string) ([]byte, string, error) {
	service, account, ok := keychainItem(name)
	if !ok {
		return nil, "", errors.New("invalid keychain item name")
	}
	value, err := load(service, account)
	if err != nil {
		return nil, "", errors.New("keychain item unreadable")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(value))
	if err != nil {
		return nil, "", errors.New("keychain item is not base64")
	}
	return raw, account, nil
}

// wakeProviders makes a sender per platform whose credential reads and
// parses. Never called on the start-up path: a keychain that hangs or
// refuses only leaves that platform without wakes (startWakes).
func wakeProviders(ctx context.Context, keys wakeKeys, load func(string, string) (string, error), client *http.Client) (map[string]wakeSender, []error) {
	providers := map[string]wakeSender{}
	var problems []error
	if keys.FCM != "" {
		raw, _, err := readWakeItem(load, keys.FCM)
		var send wakeSender
		if err == nil {
			send, err = fcmSender(ctx, client, raw)
		}
		if err != nil {
			problems = append(problems, fmt.Errorf("%w: %v", errFCM, err))
		} else {
			providers["android"] = send
		}
	}
	if keys.APNs != "" {
		raw, keyID, err := readWakeItem(load, keys.APNs)
		var send wakeSender
		if err == nil {
			send, err = apnsSender(client, raw, keyID, keys.APNsTeam, keys.APNsProduction)
		}
		if err != nil {
			problems = append(problems, fmt.Errorf("%w: %v", errAPNs, err))
		} else {
			providers["ios"] = send
		}
	}
	return providers, problems
}

func apnsSender(client *http.Client, raw []byte, keyID, team string, production bool) (wakeSender, error) {
	key, ok := apnsKey(string(raw))
	if !ok {
		return nil, errors.New("not a P-256 signing key")
	}
	if !apnsKeyID.MatchString(keyID) || !apnsKeyID.MatchString(team) {
		return nil, errors.New("key id or team id malformed")
	}
	// Apple wants the provider token reused for at least 20 minutes and
	// refused after an hour.
	var mu sync.Mutex
	var token string
	var issued time.Time
	bearer := func() (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if token != "" && time.Since(issued) < 45*time.Minute {
			return token, nil
		}
		now := time.Now()
		enc := base64.RawURLEncoding.EncodeToString
		data := enc([]byte(encoded(record{"alg": "ES256", "kid": keyID}))) + "." +
			enc([]byte(encoded(record{"iss": team, "iat": now.Unix()})))
		hash := sha256.Sum256([]byte(data))
		r, s, err := ecdsa.Sign(rand.Reader, key, hash[:])
		if err != nil {
			return "", errors.New("APNs signing failed")
		}
		var sig [64]byte
		r.FillBytes(sig[:32])
		s.FillBytes(sig[32:])
		token, issued = data+"."+enc(sig[:]), now
		return token, nil
	}
	return func(ctx context.Context, a wakeAddress, m wakeMessage) error {
		b, err := bearer()
		if err != nil {
			return err
		}
		req, err := apnsRequest(ctx, apnsHost(a.Env, production), a.Token, m)
		if err != nil {
			return errors.New("wake transport unavailable")
		}
		err = postWake(client, req, b)
		// Apple refused the provider token (expired, or not this key's): drop
		// it so the next wake signs a new one. A 403 for any other reason
		// (BadCertificate, Forbidden, ...) is not about the token, and a new
		// token would only spend a signature and the provider's patience.
		var refusal wakeStatus
		if errors.As(err, &refusal) && refusal.code == http.StatusForbidden &&
			(refusal.reason == "ExpiredProviderToken" || refusal.reason == "InvalidProviderToken") {
			mu.Lock()
			token = ""
			mu.Unlock()
		}
		return err
	}, nil
}

// fcmSender exchanges the service account for an access token (RFC 7523,
// Google's documented flow) and sends FCM v1 data messages.
func fcmSender(ctx context.Context, client *http.Client, raw []byte) (wakeSender, error) {
	var account struct {
		Project  string `json:"project_id"`
		Email    string `json:"client_email"`
		Key      string `json:"private_key"`
		TokenURI string `json:"token_uri"`
	}
	if json.Unmarshal(raw, &account) != nil || account.Email == "" || !fcmProject.MatchString(account.Project) {
		return nil, errors.New("not a service account")
	}
	if account.TokenURI != "" && account.TokenURI != googleToken {
		return nil, errors.New("unexpected token endpoint")
	}
	key, ok := rsaKey(account.Key)
	if !ok {
		return nil, errors.New("not an RSA key")
	}
	var mu sync.Mutex
	var access string
	var expires time.Time
	bearer := func(call context.Context) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if access != "" && time.Until(expires) > 5*time.Minute {
			return access, nil
		}
		if ctx.Err() != nil {
			return "", errors.New("FCM authorization failed")
		}
		now := time.Now()
		enc := base64.RawURLEncoding.EncodeToString
		claims := enc([]byte(encoded(record{"alg": "RS256", "typ": "JWT"}))) + "." + enc([]byte(encoded(record{
			"iss": account.Email, "scope": "https://www.googleapis.com/auth/firebase.messaging",
			"aud": googleToken, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
		})))
		hash := sha256.Sum256([]byte(claims))
		sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, hash[:])
		if err != nil {
			return "", errors.New("FCM authorization failed")
		}
		form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {claims + "." + enc(sig)}}
		req, err := http.NewRequestWithContext(call, http.MethodPost, googleToken, strings.NewReader(form.Encode()))
		if err != nil {
			return "", errors.New("FCM authorization failed")
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := client.Do(req)
		if err != nil {
			return "", errors.New("FCM authorization failed")
		}
		defer resp.Body.Close()
		var reply struct {
			Token   string `json:"access_token"`
			Expires int64  `json:"expires_in"`
		}
		if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&reply) != nil || reply.Token == "" {
			return "", fmt.Errorf("FCM authorization refused (HTTP %d)", resp.StatusCode)
		}
		access, expires = reply.Token, now.Add(fcmLifetime(reply.Expires))
		return access, nil
	}
	return func(call context.Context, a wakeAddress, m wakeMessage) error {
		b, err := bearer(call)
		if err != nil {
			return err
		}
		req, err := fcmRequest(call, account.Project, a.Token, m.High)
		if err != nil {
			return errors.New("wake transport unavailable")
		}
		return postWake(client, req, b)
	}, nil
}

// fcmLifetime is how long to trust an access token whose reply says it
// lasts this many seconds. A reply without a sane figure is taken to last
// the hour Google's tokens last; a figure below a minute, or above an hour,
// is held to those. (The sender asks for a new one when under five minutes
// remain, so a short one is simply asked for again.)
func fcmLifetime(seconds int64) time.Duration {
	if seconds <= 0 {
		seconds = 3600
	}
	return time.Duration(min(max(seconds, 60), 3600)) * time.Second
}

const googleToken = "https://oauth2.googleapis.com/token"

func rsaKey(pemText string) (*rsa.PrivateKey, bool) {
	block, _ := pem.Decode([]byte(pemText))
	if block == nil {
		return nil, false
	}
	if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		k, ok := key.(*rsa.PrivateKey)
		return k, ok
	}
	k, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	return k, err == nil
}

func apnsKey(pemText string) (*ecdsa.PrivateKey, bool) {
	block, _ := pem.Decode([]byte(pemText))
	if block == nil {
		return nil, false
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	key, ok := parsed.(*ecdsa.PrivateKey)
	return key, err == nil && ok && key.Curve == elliptic.P256()
}

// The message is the constant {"sync":"1"}. collapse_key keeps at most one
// waiting on the device: they all say the same thing.
func fcmRequest(ctx context.Context, project, address string, high bool) (*http.Request, error) {
	priority := "NORMAL"
	if high {
		priority = "HIGH"
	}
	msg := record{"token": address, "data": record{"sync": "1"}, "android": record{
		"priority": priority, "collapse_key": "sync", "ttl": "3600s"}}
	return http.NewRequestWithContext(ctx, http.MethodPost, "https://fcm.googleapis.com/v1/projects/"+project+"/messages:send",
		strings.NewReader(encoded(record{"message": msg})))
}

// apnsHost is the gateway for an address: the environment its build is
// signed for (the app reads its own aps-environment entitlement and sends
// it with the token), else the service's configured default.
func apnsHost(env string, production bool) string {
	if env == "production" || env == "" && production {
		return "api.push.apple.com"
	}
	return "api.sandbox.push.apple.com"
}

// wakeAlertLine is the only text an alert wake carries through Apple. The
// extension replaces it with the alert's own words; when it cannot reach
// the service in time, this is what shows.
const wakeAlertLine = "Jevons needs you"

// An alert push for a wake with a Ref: the fixed line, mutable-content so
// iOS runs the notification extension (which it does even for an app the
// owner swiped away), and the opaque ref, which is also the collapse id so
// a later alert for the same topic replaces this one. No sound key: the
// alert is silent unless the extension's words say otherwise.
//
// Without a Ref, a background push: content-available and nothing else.
// Apple requires priority 5 for it, and may hold or drop it (docs/design/
// wake.md says what that means for an iPad).
func apnsRequest(ctx context.Context, host, address string, m wakeMessage) (*http.Request, error) {
	body, kind, priority, collapse := `{"aps":{"content-available":1}}`, "background", "5", "sync"
	if m.Ref != "" {
		if !wakeRefPattern.MatchString(m.Ref) {
			return nil, errors.New("malformed alert reference")
		}
		body = encoded(record{"aps": record{"alert": record{"body": wakeAlertLine}, "mutable-content": 1}, "ref": m.Ref})
		kind, priority, collapse = "alert", "10", m.Ref
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+host+"/3/device/"+address, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("apns-topic", wakeBundle)
	req.Header.Set("apns-push-type", kind)
	req.Header.Set("apns-priority", priority)
	req.Header.Set("apns-collapse-id", collapse)
	req.Header.Set("apns-expiration", fmt.Sprint(time.Now().Add(time.Hour).Unix()))
	return req, nil
}

// wakeStatus is the provider's HTTP status and its reason word, nothing
// else. The body, the URL and the bearer stay off the error, so a log of it
// cannot leak them; the reason is kept only when it is one plain word from
// the provider's fixed vocabulary (BadDeviceToken, INVALID_ARGUMENT, ...).
type wakeStatus struct {
	code   int
	reason string
}

func (e wakeStatus) Error() string {
	if e.reason == "" {
		return fmt.Sprintf("wake refused (HTTP %d)", e.code)
	}
	return fmt.Sprintf("wake refused (HTTP %d %s)", e.code, e.reason)
}

var reasonWord = regexp.MustCompile(`^[A-Za-z_]{1,40}$`)

// refusalReason picks APNs's "reason" or FCM's error status from a reply.
func refusalReason(body []byte) string {
	var reply struct {
		Reason string
		Error  struct{ Status string }
	}
	if json.Unmarshal(body, &reply) != nil {
		return ""
	}
	for _, word := range []string{reply.Reason, reply.Error.Status} {
		if reasonWord.MatchString(word) {
			return word
		}
	}
	return ""
}

var errUnregistered = errors.New("wake address is no longer registered")

func wakeGone(err error) bool { return errors.Is(err, errUnregistered) }

// Only the provider's own "this address is dead" retires one. A missing
// FCM project or a bad APNs path also give 404 or 400, and those keep it.
// https://firebase.google.com/docs/cloud-messaging/error-codes
// https://developer.apple.com/documentation/usernotifications/handling-notification-responses-from-apns
func unregistered(host string, status int, body []byte) bool {
	switch host {
	case "api.sandbox.push.apple.com", "api.push.apple.com":
		var reply struct{ Reason string }
		return status == http.StatusGone && json.Unmarshal(body, &reply) == nil &&
			(reply.Reason == "Unregistered" || reply.Reason == "ExpiredToken")
	case "fcm.googleapis.com":
		var reply struct {
			Error struct {
				Details []struct {
					Type      string `json:"@type"`
					ErrorCode string
				}
			}
		}
		if status != http.StatusNotFound || json.Unmarshal(body, &reply) != nil {
			return false
		}
		for _, detail := range reply.Error.Details {
			if detail.Type == "type.googleapis.com/google.firebase.fcm.v1.FcmError" && detail.ErrorCode == "UNREGISTERED" {
				return true
			}
		}
	}
	return false
}

func postWake(client *http.Client, req *http.Request, bearer string) error {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := client.Do(req)
	if err != nil {
		// A transport error carries the URL, which carries the address.
		return errors.New("wake transport unavailable")
	}
	defer resp.Body.Close()
	const limit = 64 << 10
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if resp.StatusCode != http.StatusOK {
		if readErr == nil && len(body) <= limit && unregistered(req.URL.Host, resp.StatusCode, body) {
			return errUnregistered
		}
		refusal := wakeStatus{code: resp.StatusCode}
		if readErr == nil && len(body) <= limit {
			refusal.reason = refusalReason(body)
		}
		return refusal
	}
	return nil
}

var wakeHosts = map[string]bool{
	"fcm.googleapis.com":         true,
	"oauth2.googleapis.com":      true,
	"api.sandbox.push.apple.com": true,
	"api.push.apple.com":         true,
}

// newWakeClient talks only to the providers, over TLS, with no proxy and
// no redirects: nothing in the environment sees an address or a bearer.
func newWakeClient() *http.Client {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		base = &http.Transport{}
	}
	transport := base.Clone()
	transport.Proxy = nil
	transport.ForceAttemptHTTP2 = true
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	return &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     hostPinned{base: transport},
	}
}

type hostPinned struct{ base http.RoundTripper }

func (h hostPinned) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL == nil || req.URL.Scheme != "https" || !wakeHosts[req.URL.Host] || req.URL.User != nil ||
		req.URL.Host == "oauth2.googleapis.com" && req.URL.String() != googleToken {
		return nil, errors.New("wake transport unavailable")
	}
	return h.base.RoundTrip(req)
}
