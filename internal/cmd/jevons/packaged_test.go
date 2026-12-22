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

func TestPackagedVersion(t *testing.T) {
	for _, arg := range []string{"version", "--version"} {
		var out bytes.Buffer
		done, err := packaged([]string{arg}, &out, &out)
		if !done || err != nil || !strings.HasPrefix(out.String(), "jevons ") {
			t.Fatalf("%s: done=%v err=%v out=%q", arg, done, err, out.String())
		}
	}
}

// A fresh install has no JEVONS_HOME and no data: serve makes the private
// home, says how to set it up and stops without an error.
func TestPackagedFirstServe(t *testing.T) {
	home := t.TempDir()
	// macOS gives every account its Application Support folder.
	if err := os.MkdirAll(filepath.Join(home, filepath.Dir(defaultHomeUnder)), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("JEVONS_HOME", "")
	var out bytes.Buffer
	done, err := packaged([]string{"serve", "--addr", "127.0.0.1:0"}, &out, &out)
	root := filepath.Join(home, defaultHomeUnder)
	if !done || err != nil || !strings.Contains(out.String(), "jevons connect") || !strings.Contains(out.String(), root) {
		t.Fatalf("done=%v err=%v out=%q", done, err, out.String())
	}
	fi, err := os.Stat(root)
	if err != nil || fi.Mode().Perm() != 0o700 || os.Getenv("JEVONS_HOME") != root {
		t.Fatalf("home %v %v %q", fi, err, os.Getenv("JEVONS_HOME"))
	}
}

// A home that is set up is served as before, and a home named by
// JEVONS_HOME is never created or changed here.
func TestPackagedLeavesSetUpHomeAlone(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "jevons.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JEVONS_HOME", root)
	var out bytes.Buffer
	if done, err := packaged([]string{"serve"}, &out, &out); done || err != nil || out.Len() != 0 {
		t.Fatalf("done=%v err=%v out=%q", done, err, out.String())
	}
	missing := filepath.Join(t.TempDir(), "absent")
	t.Setenv("JEVONS_HOME", missing)
	if done, err := packaged([]string{"pad", "list"}, &out, &out); done || err != nil {
		t.Fatalf("done=%v err=%v", done, err)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("created a named home: %v", err)
	}
}
