// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Check the assertion of the actual serving process. Other applications on
// the test machine may be keeping it awake too.
func TestServePreventsIdleSleep(t *testing.T) {
	if os.Getenv("JEVONS_TEST_SERVE") == "1" {
		t.Fatal(local([]string{"serve"}))
	}
	root, err := os.MkdirTemp("", "jp-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	cfg := `{"thread":"scratch","connection":{"origin":"http://127.0.0.1:9","environment_id":"test","t3_access_token":"synthetic","expires_at":"2099-01-01T00:00:00Z"}}`
	if err := os.WriteFile(filepath.Join(root, "jevons.json"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestServePreventsIdleSleep$")
	cmd.Env = append(os.Environ(), "JEVONS_TEST_SERVE=1", "JEVONS_HOME="+root, "HOME="+root)
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		cmd.Wait() // cancelled above
	}()
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "READY ") {
		t.Fatalf("service startup: %q (%v)", line, err)
	}
	report, err := exec.CommandContext(ctx, "/usr/bin/pmset", "-g", "assertions").Output()
	if err != nil {
		t.Fatal(err)
	}
	pid := "pid " + strconv.Itoa(cmd.Process.Pid) + "("
	held := false
	for line := range strings.Lines(string(report)) {
		if strings.HasPrefix(strings.TrimSpace(line), pid) {
			if strings.Contains(line, "PreventUserIdleDisplaySleep") {
				t.Fatal("service kept the display awake")
			}
			held = held || strings.Contains(line, "PreventUserIdleSystemSleep")
		}
	}
	if !held {
		t.Fatal("service ready without an idle sleep assertion")
	}
}
