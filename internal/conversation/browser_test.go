// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package conversation

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// fakeConsent is T3's sign-in as the owner's browser meets it: the authorize
// page sends the browser on to the app's redirect with a code once the owner
// approves, and the token answer says what was granted.
func fakeConsent(t *testing.T, tick bool) *httptest.Server {
	var redirect string
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case DescriptorPath:
			w.Write([]byte(`{"environmentId":"env-1","label":"Lab"}`))
		case RegisterPath:
			w.Write([]byte(`{"client_id":"client-1"}`))
		case AuthorizePath:
			q := r.URL.Query()
			scope := strings.Fields(q.Get("scope"))
			want := []string{"orchestration:read", "orchestration:operate", SecretsAnswerScope}
			if strings.Join(scope, " ") != strings.Join(want, " ") || q.Get("code_challenge_method") != "S256" || q.Get("client_id") != "client-1" {
				t.Errorf("authorize asked for %v", q)
			}
			u, err := url.Parse(q.Get("redirect_uri"))
			if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Path != "/jevons" || u.Port() == "" {
				t.Errorf("redirect %q is not a loopback listener", q.Get("redirect_uri"))
			}
			redirect = q.Get("redirect_uri")
			http.Redirect(w, r, redirect+"?code=auth-1&state="+url.QueryEscape(q.Get("state")), http.StatusFound)
		case TokenPath:
			r.ParseForm()
			if r.Form.Get("code") != "auth-1" || r.Form.Get("code_verifier") == "" || r.Form.Get("redirect_uri") != redirect {
				w.WriteHeader(400)
				w.Write([]byte(`{"error":"invalid_grant","error_description":"The authorization code is invalid or expired."}`))
				return
			}
			scope := "orchestration:read orchestration:operate"
			if tick {
				scope += " " + SecretsAnswerScope
			}
			w.Write([]byte(`{"access_token":"tok-1","token_type":"Bearer","expires_in":3600,"scope":"` + scope + `"}`))
		default:
			w.WriteHeader(404)
		}
	}))
}

// browse is the owner's browser: it opens the address and follows T3 back to
// the listener.
func browse(t *testing.T) func(string) error {
	return func(address string) error {
		go func() {
			res, err := http.Get(address)
			if err != nil {
				t.Errorf("browser: %v", err)
				return
			}
			res.Body.Close()
		}()
		return nil
	}
}

func TestBrowserSignInAsksForSecretsAnswer(t *testing.T) {
	for _, tick := range []bool{true, false} {
		t3 := fakeConsent(t, tick)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		cred, err := PairInBrowser(ctx, &BrowserArgs{URL: t3.URL, Access: "auto", ClientName: "Jevons test", Show: browse(t)})
		cancel()
		t3.Close()
		if err != nil {
			t.Fatal(err)
		}
		if cred.AccessToken != "tok-1" || cred.ClientID != "client-1" || cred.AnswersSecrets() != tick {
			t.Fatalf("ticked %v: credential %+v", tick, cred.Scopes)
		}
	}
}

// Only the answer to this sign-in is taken: a stray request to the listener
// is refused and the sign-in goes on waiting.
func TestBrowserSignInIgnoresAStrangersAnswer(t *testing.T) {
	t3 := fakeConsent(t, true)
	defer t3.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cred, err := PairInBrowser(ctx, &BrowserArgs{URL: t3.URL, Access: "auto", ClientName: "Jevons test", Show: func(address string) error {
		u, _ := url.Parse(address)
		listener := u.Query().Get("redirect_uri")
		res, err := http.Get(listener + "?code=forged&state=wrong")
		if err != nil {
			return err
		}
		res.Body.Close()
		if res.StatusCode != 400 {
			t.Errorf("a forged answer: %d", res.StatusCode)
		}
		return browse(t)(address)
	}})
	if err != nil || !cred.AnswersSecrets() {
		t.Fatalf("after a forged answer: %v", err)
	}
}

// A sign-in nobody approves ends with the context, and says so.
func TestBrowserSignInTimesOut(t *testing.T) {
	t3 := fakeConsent(t, true)
	defer t3.Close()
	// The context ends once the browser has been asked, not after a set time
	// that a busy machine can spend before the asking.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := PairInBrowser(ctx, &BrowserArgs{URL: t3.URL, Access: "auto", ClientName: "Jevons test", Show: func(string) error { cancel(); return nil }})
	if err == nil || !strings.Contains(err.Error(), "no answer from the browser") {
		t.Fatalf("unapproved sign-in: %v", err)
	}
}
