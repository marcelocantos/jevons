// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marcelocantos/jevons/internal/service"
)

// The command as a producer runs it: the flags reach the service, and what it
// left out is said on stderr with the raise still succeeding. The service here
// is a socket that records the request; nothing runs a command.
func TestNotifySaysWhatWasLeftOut(t *testing.T) {
	// Long macOS temporary paths may not fit sun_path.
	root, err := os.MkdirTemp("", "jn-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	ln, err := net.Listen("unix", filepath.Join(root, "notices.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan service.NoticeChange, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		var n service.NoticeChange
		data, _ := io.ReadAll(c)
		_ = json.Unmarshal(data, &n)
		got <- n
		_ = json.NewEncoder(c).Encode("ok")
	}()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr := os.Stderr
	os.Stderr = w
	err = notify(root, []string{"raise", "--source", "backup", "--key", "home", "--title", "Stale", "--kind", "event", "--revision", "r1",
		"--run", "echo one", "--run", "echo a\x1b[2J", "--type-only"})
	os.Stderr = stderr
	w.Close()
	said, _ := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	n := <-got
	if n.Kind != "event" || n.Revision != "r1" || !n.TypeOnly || len(n.Run) != 1 || n.Run[0] != "echo one" || len(n.Withheld) != 1 {
		t.Fatalf("sent %+v", n)
	}
	if !strings.Contains(string(said), "backup/home was raised, but: Command 2 has no button.") {
		t.Fatalf("stderr %q", said)
	}
}
