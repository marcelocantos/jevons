// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// The brief reaches Soniox as it is: the first frame Open writes on the
// socket and the Body of a grant a device sends first are the same start
// message, with the topic and the terms in its context.
func TestSonioxSendsTheBriefFirst(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 2*time.Minute)
	defer stop()
	first := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/auth/temporary-api-key" {
			_ = json.NewEncoder(w).Encode(map[string]any{"api_key": "temp:synthetic", "expires_at": time.Now().Add(time.Minute)})
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.CloseNow()
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Error(err)
			return
		}
		first <- string(b)
	}))
	defer srv.Close()
	soniox := SonioxAt("ws"+strings.TrimPrefix(srv.URL, "http"), srv.URL)
	brief := Brief{Topic: "Selected topic: KTR 2.14\nTitle: Kite trainer release", Facts: []Fact{{Key: "topic", Value: "Kite trainer release"}}, Terms: []string{"Jevons", "Squz"}}
	want, err := SonioxStart(brief)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"Selected topic: KTR 2.14", "Kite trainer release", "Squz"} {
		if !strings.Contains(want, s) {
			t.Fatalf("the start message lacks %q: %s", s, want)
		}
	}
	stream, err := soniox.Open(ctx, "synthetic", brief)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	select {
	case got := <-first:
		if got != want {
			t.Fatalf("Open's first frame is not the brief's start message:\n got  %s\n want %s", got, want)
		}
	case <-ctx.Done():
		t.Fatal("no first frame")
	}
	g, err := soniox.Grant(ctx, "primary", &GrantArgs{MaxSeconds: 60, Brief: brief})
	if err != nil {
		t.Fatal(err)
	}
	if g.Body != want {
		t.Fatalf("the grant's body is not the brief's start message:\n got  %s\n want %s", g.Body, want)
	}
}

// Only tests move Soniox to other addresses: the service's key is sent only
// to Soniox's own.
func TestOnlyTestsMoveSoniox(t *testing.T) {
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		src := strings.ReplaceAll(string(b), "func SonioxAt(", "")
		if strings.Contains(src, "SonioxAt(") || (filepath.Base(path) != "soniox.go" && strings.Contains(src, "Soniox{url")) {
			t.Errorf("%s moves Soniox outside a test", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
