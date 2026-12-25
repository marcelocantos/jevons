// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheTailnetIsWithheldFromTheLog(t *testing.T) {
	for in, want := range map[string]string{
		"node n1 (pixel-fold.example.ts.net.): not on the allow-list": "node n1 (pixel-fold.<tailnet>.): not on the allow-list",
		"served at https://mac.example.ts.net:18750/x":                "served at https://mac.<tailnet>:18750/x",
		"BIG.TAIL1.TS.NET and a.tail2.ts.net":                         "BIG.<tailnet> and a.<tailnet>",
		"nothing of the kind: ts.net alone, tsnet, host.example.com":  "nothing of the kind: ts.net alone, tsnet, host.example.com",
	} {
		if got := withholdTailnet(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	var out bytes.Buffer
	l := log.New(withholdingTailnet{&out}, "", 0)
	l.Printf("tailnet pairing refused: node %s (%s)", "nX", "pad.tail9.ts.net.")
	if got := out.String(); strings.Contains(got, "tail9") || !strings.Contains(got, "pad.<tailnet>.") {
		t.Errorf("log line: %q", got)
	}
}

func TestTheLogFileAndItsFolderAreMadePrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "log")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "service.log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := securePrivateLog(f, path); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]os.FileMode{path: 0o600, dir: 0o700} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %v", p, fi.Mode().Perm(), err, want)
		}
	}
	// A pipe is not a log file, and is left alone.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if err := securePrivateLog(w, ""); err != nil {
		t.Errorf("a pipe: %v", err)
	}
	if got := logFilePath(f); got == "" || filepath.Base(got) != "service.log" {
		t.Errorf("the path of an open file: %q", got)
	}
}

// The lines written straight to standard error (an error ending a command, a
// topic link problem) do not pass through the log package; ErrWriter is what
// they go through.
func TestStandardErrorWrittenDirectlyNamesNoTailnet(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	was := os.Stderr
	os.Stderr = f
	defer func() { os.Stderr = was }()
	if _, err := ErrWriter().Write([]byte("topics: https://mac.example.ts.net:18750/x was dropped\n")); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "example") || !strings.Contains(string(got), "mac.<tailnet>:18750") {
		t.Errorf("stderr: %q", got)
	}
}
