// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os"
	"testing"
	"time"
)

// patience is how long a test waits for something that is going to happen: a
// reply, a landing, a poll, a lock handed back. The wait ends the moment the
// thing does, so the bound costs nothing when all is well; it exists to turn a
// hang into a failure, and it is long because a machine at load 250 (the
// gate's normal, 2026-12-22) stalls a process for tens of seconds, which is no
// fault of the code under test. 🎯T1486: five seconds, three, two and one were
// failing gates at load 80 and up.
//
// A bound that stands for a property is another matter. "The second pad was
// not held up by the first" is not "it took under two seconds"; it is "it
// finished while the first was still parked". Such a test parks the first and
// releases it only after the second is done, and patience is only how long it
// waits before calling the second stuck. Never a margin, such as "just under a
// window", measured against the real clock: move the clock (grantBook.clock,
// the now an action takes) or make the margin wider than any stall.
const patience = 2 * time.Minute

// The local socket's own exchanges are bounded at five seconds, which a process
// stalled on a busy machine overruns (TestLocationWifeNeverFromTheMac, cv 7778).
func TestMain(m *testing.M) {
	noticeTimeout = patience
	os.Exit(m.Run())
}
