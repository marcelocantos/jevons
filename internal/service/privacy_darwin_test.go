// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marcelocantos/jevons/internal/testsandbox"
)

// A denied read must fail the test even if the caller ignores the error.
// Run from an internal temporary directory, never the source checkout.
func TestRuntimePrivacy(t *testing.T) {
	if os.Getenv("JEVONS_PRIVACY_CHILD") == "" {
		if testsandbox.Active() {
			// macOS refuses a second sandbox with other rules inside a first. The gate runs this
			// test on its own, outside the test sandbox (scripts/gate.py, "runtime privacy"), and
			// there it says so: that run may not pass by skipping.
			if os.Getenv("JEVONS_PRIVACY_REQUIRED") != "" {
				t.Fatal("the gate's own run of this test is in the test sandbox, where it checks nothing: run the gate outside one")
			}
			t.Skip("in the test sandbox, where this test's own sandbox cannot be applied")
		}
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		home, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		profile := fmt.Sprintf(`(version 1)(allow default)
            (deny file-read* process-exec (with send-signal SIGKILL)
                (subpath "/Volumes") (subpath "%s/Documents")
                (subpath "%s/Downloads") (subpath "%s/Desktop")
                (subpath "%s/Library/CloudStorage") (subpath "%s/Library/Mobile Documents"))`, home, home, home, home, home)
		cmd := exec.Command("/usr/bin/sandbox-exec", "-p", profile, exe, "-test.run=^TestRuntimePrivacy$")
		cmd.Dir = home
		// go test sets PWD to the package directory. On a checkout under
		// /Volumes the sandbox kills the child for reading it, and the child
		// would be looking at the source tree the test means to leave.
		env := make([]string, 0, len(os.Environ())+2)
		for _, e := range os.Environ() {
			if strings.HasPrefix(e, "PWD=") || strings.HasPrefix(e, "OLDPWD=") {
				continue
			}
			env = append(env, e)
		}
		cmd.Env = append(env, "HOME="+home, "PWD="+home, "JEVONS_PRIVACY_CHILD=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return
	}
	home := os.Getenv("HOME")
	for _, dir := range []string{"/Volumes/Storage", filepath.Join(home, "Documents")} {
		if _, err := Open(dir); err == nil {
			t.Fatal("accepted protected home")
		}
		feed := topicFeed{server: &Server{config: Config{Topics: filepath.Join(dir, "topics.json")}}}
		if err := feed.poll(); err == nil {
			t.Fatal("accepted protected topics")
		}
	}
	volumeFree("/Volumes/Storage")
	runningRevision = strings.Repeat("a", 40)
	revisions = parseHistory(runningRevision + ",service")
	if !containsBuild(record{"commit": runningRevision}, map[string]padBuild{"scratch": {Service: runningRevision}}, "current") {
		t.Fatal("trial failed without a checkout")
	}
}
