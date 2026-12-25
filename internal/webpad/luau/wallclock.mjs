// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// A test fixture's wall clock, moved with its fake uptime.
//
// The VM's os.time reads Date.now. On a device the wall clock and the uptime
// pass together, and clock.luau follows the wall clock when the two part (a
// sleep, or a clock put right). A fixture that moves only host.now would look
// to it like a device whose clock was put back at every read. A fixture
// passes each uptime it answers through follower(), and Date.now moves by as
// much. clock.luau reads the uptime before os.time, so the two agree within
// one read.

export const trueNow = Date.now
let offset = 0
Date.now = () => trueNow() + offset

// follower() is one fixture's clock: follow(up) moves the wall clock to that
// uptime (seconds), counted from the first uptime it was given, and returns it.
export function follower() {
  let first
  return (up) => {
    first ??= up
    offset = (up - first) * 1000
    return up
  }
}
