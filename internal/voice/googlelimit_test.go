// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"net/http"
	"testing"
	"time"
)

// A 429 names its limit and how long to wait in a few plain tokens; nothing
// else Google says (a project, a sentence, a key) is kept.
func TestGoogleLimitKeepsOnlyQuotaTokens(t *testing.T) {
	body := []byte(`{"error":{"code":429,"message":"Quota exceeded for project 123456789 key AIzaSECRET","status":"RESOURCE_EXHAUSTED",
		"details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"RATE_LIMIT_EXCEEDED",
		"metadata":{"quota_limit":"Chirp3HDRequestsPerMinutePerProject","quota_metric":"texttospeech.googleapis.com/chirp3_hd_requests","consumer":"projects/123456789","quota_limit_value":"200"}},
		{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"34s"}]}}`)
	why, wait := googleLimit(http.Header{}, body)
	if why != "RESOURCE_EXHAUSTED RATE_LIMIT_EXCEEDED limit=Chirp3HDRequestsPerMinutePerProject metric=texttospeech.googleapis.com/chirp3_hd_requests" {
		t.Fatalf("kept %q", why)
	}
	if wait != 34*time.Second {
		t.Fatalf("waited %v", wait)
	}
	h := http.Header{}
	h.Set("Retry-After", "90")
	if _, wait := googleLimit(h, []byte("<html>not json AIzaSECRET</html>")); wait != 90*time.Second {
		t.Fatalf("a Retry-After header waited %v", wait)
	}
	if why, _ := googleLimit(http.Header{}, []byte("<html>not json AIzaSECRET</html>")); why != "" {
		t.Fatalf("a body that is not JSON kept %q", why)
	}
	if _, wait := googleLimit(http.Header{}, []byte(`{"error":{"details":[{"retryDelay":"99999h"}]}}`)); wait != maxRetryAfter {
		t.Fatalf("a hint of 99999h waited %v", wait)
	}
}
