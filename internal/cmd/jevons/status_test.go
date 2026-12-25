// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// `jevons status` says why pads fail when the registry cannot be read, and
// fails, so a script notices.
func TestStatusSaysWhyPadsFail(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := status(root, nil, &out); err != nil || !strings.Contains(out.String(), "ok, 0 paired") {
		t.Errorf("a fresh directory: %q, %v", out.String(), err)
	}

	if err := os.WriteFile(filepath.Join(root, "device-abc.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := status(root, nil, &out); err == nil || !strings.Contains(out.String(), "UNREADABLE") ||
		!strings.Contains(out.String(), "devices.json is missing") || !strings.Contains(out.String(), "stop the Jevons service") {
		t.Errorf("a lost registry: %q, %v", out.String(), err)
	}
	if err := status(root, []string{"extra"}, &out); err == nil {
		t.Error("status took an argument")
	}
}
