// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import "golang.org/x/sys/unix"

func noticePeerUID(fd int) (uint32, error) {
	cred, err := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	if err != nil {
		return 0, err
	}
	return cred.Uid, nil
}

// noticePeerTTY says whether the process at the other end of the socket has
// a controlling terminal: the kernel's record of the peer's pid, and of that
// process's terminal device. A process started by an agent's tool, an MCP
// server or a LaunchAgent has none.
func noticePeerTTY(fd int) (bool, error) {
	pid, err := unix.GetsockoptInt(fd, unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	if err != nil {
		return false, err
	}
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return false, err
	}
	// NODEV (-1) is no controlling terminal.
	return kp.Eproc.Tdev != -1 && kp.Eproc.Tdev != 0, nil
}
