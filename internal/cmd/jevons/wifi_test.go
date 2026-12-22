// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

type readFunc func([]byte) (int, error)

func (f readFunc) Read(p []byte) (int, error) { return f(p) }

func TestAPassphraseTypedAtATerminalIsNeverEchoed(t *testing.T) {
	const typed = "made-up passphrase"
	echoing, read := true, false
	line := strings.NewReader(typed + "\n")
	in := readFunc(func(p []byte) (int, error) {
		if echoing {
			t.Error("read while the terminal echoes")
		}
		read = true
		return line.Read(p)
	})
	var said bytes.Buffer
	got, err := readPassphrase(in, true, func(on bool) error { echoing = on; return nil }, &said)
	if err != nil || got != typed || !read || !echoing || strings.Contains(said.String(), typed) {
		t.Fatalf("read %v, echo restored %v, err %v", read, echoing, err)
	}
	// A terminal whose echo cannot be turned off is refused unread.
	read = false
	_, err = readPassphrase(in, true, func(bool) error { return errors.New("no tty") }, io.Discard)
	if err == nil || read {
		t.Fatalf("an echoing terminal was read: %v", err)
	}
	// A pipe is read as it is, and no terminal is touched.
	got, err = readPassphrase(strings.NewReader(typed+"\r\n"), false, func(bool) error {
		t.Error("echo set on a pipe")
		return nil
	}, io.Discard)
	if err != nil || got != typed {
		t.Fatalf("piped: %v", err)
	}
}
