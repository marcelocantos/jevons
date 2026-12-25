// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

/*
#include <libproc.h>

// What the process holds, GPU buffers and compressed pages included: the
// number Activity Monitor shows. 0 when it cannot be read; errno says why.
static uint64_t held(int pid) {
	struct rusage_info_v4 info;
	if (proc_pid_rusage(pid, RUSAGE_INFO_V4, (rusage_info_t *)&info) != 0)
		return 0;
	return info.ri_phys_footprint;
}
*/
import "C"

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func processMemory(pid int) (uint64, error) {
	b, err := C.held(C.int(pid))
	if b == 0 {
		return 0, errors.Join(errors.New("proc_pid_rusage"), err)
	}
	return uint64(b), nil
}

// startedPrograms is every live process descended from pid. One that ends
// between the two looks, or is another user's, is left out.
func startedPrograms(pid int) ([]MemoryProgram, error) {
	all, err := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Getuid())
	if err != nil {
		return nil, err
	}
	children := map[int][]*unix.KinfoProc{}
	for i := range all {
		parent := int(all[i].Eproc.Ppid)
		children[parent] = append(children[parent], &all[i])
	}
	var out []MemoryProgram
	next := []int{pid}
	for seen := map[int]bool{pid: true}; len(next) > 0; next = next[1:] {
		for _, p := range children[next[0]] {
			id := int(p.Proc.P_pid)
			if seen[id] {
				continue
			}
			seen[id] = true
			next = append(next, id)
			if b, err := processMemory(id); err == nil {
				out = append(out, MemoryProgram{Name: unix.ByteSliceToString(p.Proc.P_comm[:]), PID: id, Bytes: b})
			}
		}
	}
	return out, nil
}
