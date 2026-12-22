// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/marcelocantos/jevons/internal/service"
)

// Run the real local command dispatcher and service socket in a private
// home. No pad is paired and the synthetic conversation cannot route.
func TestNotifyCommand(t *testing.T) {
	root, err := os.MkdirTemp("", "jn-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	t.Setenv("JEVONS_HOME", root)
	cfg := `{"thread":"scratch","connection":{"origin":"http://127.0.0.1:9","environment_id":"test","t3_access_token":"synthetic","expires_at":"2099-01-01T00:00:00Z"}}`
	if err = os.WriteFile(filepath.Join(root, "jevons.json"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := service.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	stop, err := s.StartNotices()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	raise := []string{"notify", "raise", "--source", "spyder", "--key", "device:x/approval", "--title", "Approve X"}
	if err = local(raise); err != nil {
		t.Fatal(err)
	}
	if err = local(append(raise, "--severity", "unknown")); err == nil {
		t.Fatal("accepted invalid severity")
	}
	paths, err := filepath.Glob(filepath.Join(root, "topic-state-*.json"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("topic state paths %v: %v", paths, err)
	}
	check := func(want bool) {
		t.Helper()
		var state struct {
			Context map[string]struct{ Title, Severity, Purpose string }
		}
		body, err := os.ReadFile(paths[0])
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(body, &state); err != nil {
			t.Fatal(err)
		}
		topic, ok := state.Context["notice:spyder/device:x/approval"]
		if ok != want || ok && (topic.Title != "spyder · Approve X" || topic.Severity != "warning" || topic.Purpose != "warning") {
			t.Fatalf("topic %+v, present %v, want %v", topic, ok, want)
		}
	}
	check(true)
	if err = local([]string{"notify", "clear", "--source", "spyder", "--key", "device:x/approval"}); err != nil {
		t.Fatal(err)
	}
	check(false)
}
