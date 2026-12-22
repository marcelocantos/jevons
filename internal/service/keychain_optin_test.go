// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// keychainTests skips unless this run opted in. Anything that reads or
// writes the login keychain, or runs the security tool, calls this first.
// make gate does not set the variable, so a bare go test never reaches
// the keychain daemon and never raises an unlock dialog.
func keychainTests(t *testing.T) {
	t.Helper()
	if os.Getenv("JEVONS_KEYCHAIN_TESTS") != "1" {
		t.Skip("reaches the login keychain and can raise an unlock dialog: set JEVONS_KEYCHAIN_TESTS=1 to run it")
	}
}

// A test reaches the keychain when its body calls the secret store or the
// security tool. The strings live here, not in the test, so the test's own
// source is not a reach.
func keychainReachNeedles() []string {
	return []string{"loadSecret(", "storeSecret(", "securityTool", `"/usr/bin/security"`,
		"LoadHomeWifi(", "SetHomeWifi(", "ClearHomeWifi(", "ShowHomeWifi("}
}

func securityCommandNeedles() []string {
	return []string{`["security"`, `['security'`}
}

// TestKeychainReachesAreOptIn fails when a test or journey can run the
// security tool without JEVONS_KEYCHAIN_TESTS=1. It reads source only.
func TestKeychainReachesAreOptIn(t *testing.T) {
	root := repoRoot(t)
	var faults []string
	walk(t, root, func(path string) {
		rel, err := filepath.Rel(root, path)
		if err != nil || strings.HasPrefix(rel, "vendor/") {
			return
		}
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		body := string(text)
		switch {
		case strings.HasSuffix(path, "_test.go"):
			for name, fn := range testFuncs(body) {
				if name == "TestKeychainReachesAreOptIn" {
					continue
				}
				for _, needle := range keychainReachNeedles() {
					// standInSecurity (wifi_test.go) puts a script where the tool is.
					if strings.Contains(fn, needle) && !strings.Contains(fn, "keychainTests(t)") &&
						!strings.Contains(fn, "standInSecurity(t") {
						faults = append(faults, rel+" "+name+" reaches the keychain ("+needle+") without keychainTests")
						break
					}
				}
			}
		case strings.HasSuffix(path, ".py"):
			for _, needle := range securityCommandNeedles() {
				at := strings.Index(body, needle)
				if at < 0 {
					continue
				}
				if strings.Index(body, "JEVONS_KEYCHAIN_TESTS") < 0 || strings.Index(body, "JEVONS_KEYCHAIN_TESTS") > at {
					faults = append(faults, rel+" runs security without JEVONS_KEYCHAIN_TESTS first")
				}
			}
		}
	})
	for _, rel := range []string{"Makefile", "scripts/context_mutations.py", "scripts/check.py", "scripts/install_service.py"} {
		body, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			t.Fatal(err)
		}
		text := stripComments(string(body))
		if strings.Contains(text, "JEVONS_KEYCHAIN_TESTS") {
			faults = append(faults, rel+" sets the keychain opt-in")
		}
		if strings.Contains(text, "TestTrustedBinaryIsTheOnlyReader") || strings.Contains(text, "TestConnectKeepsTheTokenInTheKeychain") {
			faults = append(faults, rel+" still skips a keychain test by name")
		}
	}
	if len(faults) > 0 {
		t.Fatalf("keychain reaches that are not opt-in:\n%s", strings.Join(faults, "\n"))
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("no caller")
	}
	dir := filepath.Dir(file)
	for {
		if _, err := os.Stat(filepath.Join(dir, "AGENTS.md")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("repo root not found")
		}
		dir = parent
	}
}

func walk(t *testing.T, root string, fn func(string)) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			base := filepath.Base(path)
			if base == "vendor" || base == ".git" || base == "build" {
				return filepath.SkipDir
			}
			return nil
		}
		fn(path)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// testFuncs returns each Test function's source, from its func line to the
// next top-level func.
// stripComments drops whole-line shell and Python comments so a note that
// names the opt-in is not the gate setting it.
func stripComments(src string) string {
	var b strings.Builder
	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

func testFuncs(src string) map[string]string {
	lines := strings.Split(src, "\n")
	out := map[string]string{}
	var name string
	var b strings.Builder
	flush := func() {
		if name != "" {
			out[name] = b.String()
		}
	}
	for _, line := range lines {
		if strings.HasPrefix(line, "func ") {
			flush()
			name, b = "", strings.Builder{}
			if strings.HasPrefix(line, "func Test") && strings.Contains(line, "(t *testing.T)") {
				rest := strings.TrimPrefix(line, "func ")
				name = rest[:strings.Index(rest, "(")]
			}
		}
		if name != "" {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	flush()
	return out
}
