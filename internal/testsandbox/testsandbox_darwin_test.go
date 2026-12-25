// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package testsandbox

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// The gate runs this in the sandbox, so what Active looks for is what
// scripts/sandbox.py makes.
func TestItKnowsTheSandboxItIsIn(t *testing.T) {
	if os.Getenv(CanaryEnv) == "" {
		t.Skip("not started by scripts/sandbox.py")
	}
	if !Active() {
		t.Fatalf("not taken as the sandbox: the canary is %s", os.Getenv(CanaryEnv))
	}
}

// A folder that cannot be written for a reason of its own is not a sandbox,
// whatever the variable says.
func TestAFolderThatRefusesAWriteIsNotASandbox(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, dir string){
		"one that can be written": func(*testing.T, string) {},
		"one its owner may not write": func(t *testing.T, dir string) {
			if err := os.Chmod(dir, 0o500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(dir, 0o700) })
		},
		"one that is immutable": func(t *testing.T, dir string) {
			if err := syscall.Chflags(dir, 0x2); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { syscall.Chflags(dir, 0) })
		},
		"one with other words in it": func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "canary"), []byte("x\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"one that is gone": func(t *testing.T, dir string) {
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
		},
	} {
		dir := filepath.Join(t.TempDir(), "canary")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "canary"), []byte(canaryText), 0o600); err != nil {
			t.Fatal(err)
		}
		spoil(t, dir)
		t.Setenv(CanaryEnv, dir)
		if Active() {
			t.Errorf("%s is taken as the sandbox", name)
		}
	}
	t.Setenv(CanaryEnv, "")
	if Active() {
		t.Error("no canary is taken as the sandbox")
	}
}
