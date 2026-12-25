// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

// noticePeerTTY reads the kernel's word on the peer, which here is this
// test's own process: it has a controlling terminal exactly when it can open
// /dev/tty. Run under `script` that is so; under the gate it is not.
func TestThePeersTerminalIsTheKernelsWord(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fds[0])
	defer unix.Close(fds[1])
	got, err := noticePeerTTY(fds[0])
	if err != nil {
		t.Fatal(err)
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err == nil {
		tty.Close()
	}
	if want := err == nil; got != want {
		t.Fatalf("the peer has a terminal: %t, but /dev/tty opens: %t", got, want)
	}
	t.Logf("controlling terminal: %t", got)
}
