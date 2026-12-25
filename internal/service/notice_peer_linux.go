// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

func noticePeerUID(fd int) (uint32, error) {
	cred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return 0, err
	}
	return cred.Uid, nil
}

// noticePeerTTY says whether the process at the other end of the socket has
// a controlling terminal (tty_nr, the seventh field of /proc/PID/stat).
func noticePeerTTY(fd int) (bool, error) {
	cred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return false, err
	}
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", cred.Pid))
	if err != nil {
		return false, err
	}
	// The command name, in parentheses, may hold spaces: count from after it.
	end := bytes.LastIndexByte(raw, ')')
	if end < 0 {
		return false, errors.New("unreadable /proc stat")
	}
	fields := strings.Fields(string(raw[end+1:]))
	if len(fields) < 5 {
		return false, errors.New("unreadable /proc stat")
	}
	return fields[4] != "0", nil
}
