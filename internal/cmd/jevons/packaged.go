// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
)

// version is the release this build was cut from. Release builds set it with
// -ldflags "-X main.version=0.20.0"; any other build says "dev".
var version = "dev"

// The home a packaged install uses when JEVONS_HOME is not set. The Homebrew
// service sets nothing, so a fresh install keeps its data here.
const defaultHomeUnder = "Library/Application Support/Jevons"

// notSetUp is what `jevons serve` says before `jevons connect` has run. Under
// `brew services` it lands in the service log and the service stays stopped.
const notSetUp = `Jevons is not set up yet: %s has no jevons.json.
Connect it to a T3 Code conversation first:

    jevons connect --browser --url T3_ADDRESS --access LEVEL --thread THREAD_ID

then start the service again (brew services restart jevons).
`

// packaged handles what an installed binary needs before the commands run:
// the version, a default home, and a first run that has nothing to serve.
// It reports whether it has already answered the invocation.
func packaged(args []string, stdout, stderr io.Writer) (bool, error) {
	if len(args) == 1 && (args[0] == "version" || args[0] == "--version") {
		fmt.Fprintln(stdout, "jevons", describeVersion())
		return true, nil
	}
	root := os.Getenv("JEVONS_HOME")
	if root == "" && len(args) > 0 && args[0] != "lab" && args[0] != "speech" && args[0] != "location" && args[0] != "migrate-answers" {
		home, err := os.UserHomeDir()
		if err != nil {
			return false, fmt.Errorf("set JEVONS_HOME: %w", err)
		}
		root = filepath.Join(home, defaultHomeUnder)
		// Mkdir, not MkdirAll: the parent is the user's own Application
		// Support, and a home that already exists keeps its mode, which the
		// service then checks.
		if err := os.Mkdir(root, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return false, err
		}
		if err := os.Setenv("JEVONS_HOME", root); err != nil {
			return false, err
		}
	}
	if len(args) > 0 && args[0] == "serve" && root != "" {
		if _, err := os.Lstat(filepath.Join(root, "jevons.json")); errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(stderr, notSetUp, root)
			return true, nil
		}
	}
	return false, nil
}

func describeVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return version
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" && len(s.Value) >= 12 {
			return version + " (" + s.Value[:12] + ")"
		}
	}
	return version
}
