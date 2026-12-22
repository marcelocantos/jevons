// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/marcelocantos/jevons/internal/service"
)

// A real service with a paired but absent phone. No T3, relay or Signal calls.
func TestLocationCommand(t *testing.T) {
	root, err := os.MkdirTemp("", "jl-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	t.Setenv("JEVONS_HOME", root)
	for name, body := range map[string]string{
		"jevons.json":  `{"thread":"scratch","connection":{"origin":"http://127.0.0.1:9","environment_id":"test","t3_access_token":"synthetic","expires_at":"2099-01-01T00:00:00Z"},"location_device":"fold","location_relay":"https://share-relay.open-share-host.workers.dev"}`,
		"devices.json": `{"Paired":{"lab":{"id":"fold","chat":true}}}`,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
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
	for _, args := range [][]string{{"share", "--for", "30m", "--to", "self"}, {"status"}, {"stop"}} {
		if err := location(args); err != nil {
			t.Fatal(err)
		}
	}
	got, err := service.ControlLocation(root, service.LocationCommand{Op: "status"})
	if err != nil || got.State != "ended" || got.Duration != 1800000 || got.To != "self" {
		t.Fatal(got, err)
	}
}
