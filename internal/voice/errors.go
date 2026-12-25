// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// Keep provider response bodies, request details and URLs out of diagnostics.
func unreachable(provider string) error { return &UnavailableError{Provider: provider} }

// UnavailableError is a provider that could not be reached, or did not
// finish answering.
type UnavailableError struct{ Provider string }

func (e *UnavailableError) Error() string { return e.Provider + " is unavailable" }

// Transient is whether err is a provider being briefly unable to serve
// (unreachable, rate-limited, or failing on its side), which another
// route can carry without anyone acting, rather than a refusal someone
// must fix (a revoked or unpaid key, a request it rejects).
func Transient(err error) bool {
	var gone *UnavailableError
	if errors.As(err, &gone) {
		return true
	}
	var declined *DeclinedError
	return errors.As(err, &declined) && (declined.Code == http.StatusTooManyRequests || declined.Code >= 500)
}
func unusable(provider string) error { return fmt.Errorf("%s returned an invalid reply", provider) }
func refused(provider string, code int) error {
	return &DeclinedError{Provider: provider, Code: code}
}

// DeclinedError is a provider refusing a request, with its own status code.
type DeclinedError struct {
	Provider string
	Code     int
	// Why is which limit the provider named, as a few plain tokens (its
	// status, reason and quota name; never its words, a project or a
	// key), so a log says what turned speech away. Empty when unnamed.
	Why string
	// RetryAfter is how long the provider asked to be left alone, if it
	// said (a Retry-After header or its retry hint), else zero.
	RetryAfter time.Duration
}

func (e *DeclinedError) Error() string {
	if e.Why != "" {
		return fmt.Sprintf("%s declined the request (%d: %s)", e.Provider, e.Code, e.Why)
	}
	return fmt.Sprintf("%s declined the request (%d)", e.Provider, e.Code)
}

// Declined is whether err is a provider refusing what it was sent (a 4xx),
// as it does a context it will not take.
func Declined(err error) bool {
	var d *DeclinedError
	return errors.As(err, &d) && d.Code >= 400 && d.Code < 500
}

var noRedirects = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// ErrorKind is err as it may be logged: which provider, and whether it
// was unreachable or declined with which status; never a body, a URL, a
// request header or a key. Anything else is named only by its class.
func ErrorKind(err error) string {
	var gone *UnavailableError
	var declined *DeclinedError
	switch {
	case err == nil:
		return "none"
	case errors.As(err, &gone):
		return gone.Error()
	case errors.As(err, &declined):
		return declined.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	}
	return "another error"
}
