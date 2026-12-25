// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package review

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
)

// flock is syscall.Flock; a test replaces it to make the lock itself fail.
var flock = syscall.Flock

// lockRun takes the lock that says "this process conducts run id": a second
// `jevons review conduct` of the same open run would speak over the first
// and write the same checklist. The lock is an advisory flock on a file
// beside the facts, so it goes when the process does, however it ends.
// release is safe to call more than once.
func (s *Store) lockRun(id int64, app string) (release func(), err error) {
	path := fmt.Sprintf("%s.run%d.lock", s.path, id)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("review: the run's lock %s: %w", path, err)
	}
	if err := flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			// Not "someone else holds it": the lock itself failed, and the
			// run must not be called conducted by another process.
			f.Close()
			return nil, fmt.Errorf("review: the run's lock %s: %w", path, err)
		}
		holder := ""
		if b, rerr := os.ReadFile(path); rerr == nil {
			if pid := strings.TrimSpace(string(b)); pid != "" {
				holder = " (pid " + pid + ")"
			}
		}
		f.Close()
		return nil, fmt.Errorf("review: run %d of %s is already being conducted by another `jevons review` process%s", id, app, holder)
	}
	f.Truncate(0)
	fmt.Fprintf(f, "%d\n", os.Getpid())
	released := false
	return func() {
		if released {
			return
		}
		released = true
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}
