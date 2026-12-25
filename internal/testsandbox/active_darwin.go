// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package testsandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// Flags that make a write fail with EPERM, as the sandbox does (sys/stat.h:
// UF_IMMUTABLE, UF_APPEND, SF_IMMUTABLE, SF_APPEND).
const immutable = 0x2 | 0x4 | 0x20000 | 0x40000

// Active says this process is in the test sandbox: a write into its canary
// fails, and nothing but a sandbox can be why. It is measured, not read from
// the variable, by the rules of active() in scripts/sandbox.py: the canary is
// a folder of this account's that its owner may write (mode 700, no immutable
// flag), with the canary's words in it, and the write fails with EPERM.
func Active() bool {
	canary := os.Getenv(CanaryEnv)
	if canary == "" {
		return false
	}
	info, err := os.Lstat(canary)
	if err != nil || !info.IsDir() || info.Mode() != os.ModeDir|0o700 {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Getuid() || st.Flags&immutable != 0 {
		return false
	}
	if text, err := os.ReadFile(filepath.Join(canary, "canary")); err != nil || string(text) != canaryText {
		return false
	}
	probe := filepath.Join(canary, fmt.Sprintf("probe-%d", os.Getpid()))
	f, err := os.OpenFile(probe, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err == nil {
		f.Close()
		os.Remove(probe)
		return false
	}
	return errors.Is(err, syscall.EPERM)
}
