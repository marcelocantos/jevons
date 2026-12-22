// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
)

// Connecting spends a pairing code for a token, keeps the token in the
// keychain and nowhere on disk, and the service then opens with it.
func TestConnectKeepsTheTokenInTheKeychain(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the login keychain is a macOS service")
	}
	keychainTests(t)
	keychainService = "com.canticode.jevons.t3.test-" + digest(t.Name() + time.Now().String())[:12]
	defer func() {
		exec.Command(securityTool, "delete-generic-password", "-s", keychainService, "-a", "client-1").Run()
		keychainService = "com.canticode.jevons.t3"
	}()
	const code, token = "PAIR-CODE-42", "tok-SECRET-123"
	t3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case conversation.DescriptorPath:
			w.Write([]byte(`{"environmentId":"env-1","label":"Lab"}`))
		case conversation.RegisterPath:
			w.Write([]byte(`{"client_id":"client-1"}`))
		case conversation.DecisionPath:
			var body struct {
				Authorization struct{ State string }
				Decision      struct{ Code, Access string }
			}
			json.NewDecoder(r.Body).Decode(&body)
			if body.Decision.Code != code || body.Decision.Access != "full-access" {
				w.WriteHeader(400)
				w.Write([]byte(`{"message":"That pairing code is not valid."}`))
				return
			}
			w.Write([]byte(`{"redirectTo":"` + conversation.RedirectURI + `?code=auth-1&state=` + url.QueryEscape(body.Authorization.State) + `"}`))
		case conversation.TokenPath:
			r.ParseForm()
			if r.Form.Get("code") != "auth-1" || r.Form.Get("code_verifier") == "" {
				w.WriteHeader(400)
				return
			}
			w.Write([]byte(`{"access_token":"` + token + `","token_type":"Bearer","expires_in":3600}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer t3.Close()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	topics := filepath.Join(t.TempDir(), "topics.json")
	if err := os.WriteFile(topics, []byte(`{"topics":[{"id":"lunch","title":"Lunch"}]}`), 0644); err != nil {
		t.Fatal(err)
	}
	pair := func(c string) *conversation.PairArgs {
		return &conversation.PairArgs{URL: t3.URL, PairingCode: c, Access: "full-access", ClientName: "Jevons test"}
	}
	if _, err := Connect(context.Background(), root, pair(code), "", ""); err == nil {
		t.Fatal("connected without naming a conversation")
	}
	if _, err := Connect(context.Background(), root, pair("WRONG"), "scratch", topics); err == nil || strings.Contains(err.Error(), "WRONG") {
		t.Fatal("a refused code connected, or the code reached the error", err)
	}
	if _, err := os.Stat(filepath.Join(root, "jevons.json")); !os.IsNotExist(err) {
		t.Fatal("a refused code wrote a configuration", err)
	}
	cred, err := Connect(context.Background(), root, pair(code), "scratch", topics)
	if err != nil {
		t.Fatal(err)
	}
	if cred.AccessToken != "" || cred.ClientID != "client-1" || cred.Access != "full-access" {
		t.Fatal("unexpected credential", cred.ClientID, cred.Access)
	}
	raw, err := os.ReadFile(filepath.Join(root, "jevons.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), token) || strings.Contains(string(raw), code) {
		t.Fatal("the token or pairing code reached jevons.json")
	}
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.config.Connection.AccessToken != token || s.config.Thread != "scratch" || s.config.Topics != topics {
		t.Fatal("the service did not open with the keychain token and settings")
	}
}
