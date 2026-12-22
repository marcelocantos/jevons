// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

// Read only the kernel's cached mount table. Even stat on the named
// mount can block behind a removable-volume privacy prompt.
import "golang.org/x/sys/unix"

func volumeFree(path string) (float64, bool) {
	count, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil || count == 0 {
		return 0, false
	}
	mounts := make([]unix.Statfs_t, count)
	n, err := unix.Getfsstat(mounts, unix.MNT_NOWAIT)
	if err != nil {
		return 0, false
	}
	for _, m := range mounts[:min(n, count)] {
		if unix.ByteSliceToString(m.Mntonname[:]) == path {
			return float64(m.Bavail) * float64(m.Bsize), true
		}
	}
	return 0, false
}
