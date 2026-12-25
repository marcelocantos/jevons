// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

//go:build darwin

package service

import (
	"os"
	"syscall"
	"unsafe"
)

// logFilePath is the path of an open file, or "" when the system will not
// say (fcntl F_GETPATH).
func logFilePath(f *os.File) string {
	const fGetPath = 50
	var buf [1024]byte
	if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), fGetPath, uintptr(unsafe.Pointer(&buf[0]))); errno != 0 {
		return ""
	}
	for i, b := range buf {
		if b == 0 {
			return string(buf[:i])
		}
	}
	return ""
}
