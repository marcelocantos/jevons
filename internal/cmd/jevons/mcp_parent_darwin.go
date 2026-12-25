// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"os"

	"golang.org/x/sys/unix"
)

// parentName is the command name of the process that started this one, as
// the kernel records it: a hint at which agent called when its environment
// does not say.
func parentName() string {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", os.Getppid())
	if err != nil {
		return ""
	}
	name, _, _ := bytes.Cut(kp.Proc.P_comm[:], []byte{0})
	return string(name)
}
