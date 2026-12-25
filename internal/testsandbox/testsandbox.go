// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Package testsandbox says whether a test runs in the test sandbox
// (scripts/sandbox.py), and keeps the tests of what removes, runs or refuses
// commands from running anywhere else. On 2026-12-24 such a test, with the
// guard it tests removed on purpose, ran `rm -rf` on the owner's home folder.
// `make test-go` is in the sandbox; `go test` by hand is not.
package testsandbox

import (
	"fmt"
	"os"
	"testing"
)

// CanaryEnv names the folder scripts/sandbox.py makes for a run and does not
// let the run write.
const CanaryEnv = "JEVONS_SANDBOX_CANARY"

// canaryText is what the file "canary" in it holds (CANARY_TEXT there).
const canaryText = "jevons sandbox canary: nothing may change this file\n"

const how = "it runs only in the test sandbox: `make test-go`, or, from the repository's top, " +
	"`uv run --no-project python -B scripts/sandbox.py -- sh -c 'cd internal && GOWORK=off go test ./PACKAGE'`. " +
	"With a guard broken on purpose, add --strict before the --."

// Require fails t at once unless it is in the test sandbox.
func Require(t testing.TB) {
	t.Helper()
	if !Active() {
		t.Fatal(how)
	}
}

// Main is a TestMain for a package whose every test needs the sandbox: outside
// it, none starts.
func Main(m *testing.M) {
	if !Active() {
		fmt.Fprintln(os.Stderr, "no test of this package was run:", how)
		os.Exit(1)
	}
	os.Exit(m.Run())
}
