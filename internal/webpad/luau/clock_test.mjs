// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// The pad's clocks (internal/padmod/bundle/clock.luau), on a device whose two clocks this test
// sets: the wall clock (os.time, which the VM reads from Date.now) and the uptime (host.now).
// What is held here: the wall clock follows the device's own across a sleep and a correction, and
// a time is carried on or not by whose it is.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'

const source = readFileSync(new URL('../../padmod/bundle/clock.luau', import.meta.url), 'utf8')
const realNow = Date.now
const T0 = 1_800_000_000_000 // the true time when each device starts, ms
const SLACK = 60_000
const MINUTE = 60_000, HOUR = 3_600_000

// A device: wall is what its own clock says (ms), up its uptime (s). The two run together unless
// a test moves one.
async function device({ wall = T0 } = {}) {
  const d = { wall, up: 500, state: 'live' }
  Date.now = () => d.wall
  const vm = await createVM({ hostNames: ['now', 'chat_info'], host: (name) => (name === 'now' ? d.up : name === 'chat_info' ? { state: d.state, seq: 1 } : null) })
  vm.load({ clock: source, probe: `local clock = require("clock")
return {
  wall = clock.wall, wall_ms = clock.wall_ms, heard = clock.heard, replicated = clock.replicated, kept = clock.kept, stray = clock.stray,
  vouched = clock.vouched, choice = clock.choice_ms, turned_back = clock.turned_back, slack = function() return clock.SLACK_MS end,
}` }, 'probe')
  // Time passes: both clocks run.
  d.pass = (ms) => { d.wall += ms; d.up += ms / 1000 }
  // The device sleeps: its wall clock runs; an iOS uptime (CACurrentMediaTime) does not.
  d.sleep = (ms) => { d.wall += ms }
  // The owner, or the network, sets the device's clock.
  d.set = (ms) => { d.wall = ms }
  d.call = (...a) => vm.call(...a)
  return d
}

const checks = []
const check = (name, fn) => checks.push([name, fn])

check('the slack is the one the service takes', async () => {
  const d = await device()
  assert.equal(d.call('slack'), SLACK)
})

check('the wall clock follows the device\'s through a sleep: an uptime that stops does not slow it', async () => {
  const d = await device()
  d.pass(5_000)
  assert.ok(Math.abs(d.call('wall') * 1000 - d.wall) < 1000)
  d.sleep(8 * HOUR)
  const after = d.call('wall') * 1000
  assert.ok(Math.abs(after - d.wall) < 1000, `after eight hours asleep the wall clock is ${(d.wall - after) / 1000} s behind`)
  assert.ok(Math.abs(d.call('wall_ms') - d.wall) < 1000)
  // Awake again, it runs on with a fraction from the uptime.
  d.pass(1_500)
  assert.ok(Math.abs(d.call('wall') * 1000 - d.wall) < 1000)
  // A choice made on waking is dated by the real time, not eight hours ago.
  assert.ok(Math.abs(d.call('choice') - d.wall) < 1000)
})

check('the wall clock follows a correction while the app runs, forward or back', async () => {
  const d = await device({ wall: T0 + 2 * HOUR }) // two hours fast
  d.pass(3_000)
  assert.ok(Math.abs(d.call('wall_ms') - d.wall) < 1000)
  d.set(T0 + 3_000) // put right
  assert.ok(Math.abs(d.call('wall') * 1000 - d.wall) < 1000, 'put back')
  assert.ok(Math.abs(d.call('wall_ms') - d.wall) < 1000, 'a stamp is not held two hours ahead by the last one')
  assert.equal(d.call('turned_back'), 1)
  d.set(T0 + 30 * MINUTE)
  assert.ok(Math.abs(d.call('wall') * 1000 - d.wall) < 1000, 'put forward')
  assert.equal(d.call('turned_back'), 1)
  // A step back within the slack (the network trims a clock) keeps stamps in order.
  const before = d.call('wall_ms')
  d.set(d.wall - 5_000)
  assert.ok(d.call('wall_ms') > before, 'a later stamp is later')
  assert.equal(d.call('turned_back'), 1)
})

check('a slow pad carries on the service\'s time, and its choice is later than it', async () => {
  const d = await device({ wall: T0 - 10 * MINUTE }) // ten minutes slow
  const standing = T0 - 1_000 // another device chose a second ago, by the service's clock
  assert.equal(d.call('heard', 'service', standing), standing)
  const mine = d.call('choice')
  assert.equal(mine, standing + 1, 'one past the standing choice, though that is ten minutes ahead of this clock')
  assert.equal(d.call('choice'), standing + 2, 'and the next is later again')
  // Its own row, read back after a restart, is not ahead of what the service told it.
  assert.equal(d.call('stray', mine), false)
  assert.equal(d.call('kept', mine), mine)
  // The service's time is never tested against this clock, however far ahead.
  assert.equal(d.call('heard', 'service', T0 + 30_000), T0 + 30_000)
  assert.equal(d.call('choice'), T0 + 30_001)
})

check('a fast pad dates by its own clock, and what it wrote is a stray once the clock is right', async () => {
  const d = await device({ wall: T0 + 2 * HOUR })
  d.call('heard', 'service', T0 - 1_000)
  const fast = d.call('choice')
  assert.ok(Math.abs(fast - d.wall) < 1000, 'dated by its clock: it knows no better')
  assert.equal(d.call('stray', fast), false)
  d.pass(1_000)
  d.set(T0 + 1_000) // the clock put right, the app still running
  assert.equal(d.call('stray', fast), true, 'the row it wrote is ahead of its clock and of the service')
  assert.equal(d.call('kept', fast), null)
  const now = d.call('choice')
  assert.ok(Math.abs(now - d.wall) < 1000, `the next choice is dated now, not carried from the fast one: ${now - d.wall} ms`)
})

check('a pad that restarts after its clock was fast does not carry the times it wrote then', async () => {
  const d = await device()
  d.call('heard', 'service', T0 - 5_000)
  const written = T0 + 2 * HOUR // a row of its own, from when the clock ran fast
  assert.equal(d.call('kept', written), null)
  assert.ok(d.call('choice') <= d.wall + 1000)
  // One within the slack is a clock a little fast: kept, and the next choice is later than it.
  const little = d.wall + 40_000
  assert.equal(d.call('kept', little), little)
  assert.equal(d.call('choice'), little + 1)
  // Past the slack ahead of the clock, but not of what the service has told it: kept.
  d.call('heard', 'service', T0 + 10 * MINUTE)
  assert.equal(d.call('stray', T0 + 10 * MINUTE + SLACK), false)
  assert.equal(d.call('stray', T0 + 10 * MINUTE + SLACK + 1), true)
  assert.equal(d.call('vouched'), T0 + 10 * MINUTE + SLACK)
})

check('a time the service lowers is no longer heard: the next choice is not stamped past it', async () => {
  const d = await device({ wall: T0 - 10 * MINUTE }) // slow, so what is heard decides the stamp
  const ahead = T0 + 50_000 // a time the service held, within its slack of its own clock
  d.call('heard', 'reaction', ahead)
  assert.equal(d.call('choice'), ahead + 1)
  const before = d.call('turned_back')
  // The service restarts and holds that time to its clock.
  d.call('heard', 'reaction', T0 - 20_000)
  assert.equal(d.call('turned_back'), before + 1, 'a row this device wrote may be a stray now: look again')
  assert.equal(d.call('vouched'), T0 - 20_000 + SLACK)
  assert.equal(d.call('choice'), T0 - 19_999, 'dated one past what the service holds now, not past what it held')
  // Told again, the same, it is not a second lowering.
  d.call('heard', 'reaction', T0 - 20_000)
  assert.equal(d.call('turned_back'), before + 1)
})

check('what the service holds is its latest over every source, and a source that is read again replaces its own', async () => {
  const d = await device({ wall: T0 - 10 * MINUTE })
  d.call('heard', 'reaction', T0 - 5_000)
  d.call('heard', 'selection', T0 - 1_000)
  assert.equal(d.call('vouched'), T0 - 1_000 + SLACK)
  const before = d.call('turned_back')
  d.call('heard', 'reaction', 0) // reactions cleared: another source still holds the latest
  assert.equal(d.call('vouched'), T0 - 1_000 + SLACK)
  assert.equal(d.call('turned_back'), before)
  d.call('heard', 'selection', 0)
  assert.equal(d.call('turned_back'), before + 1)
  assert.equal(d.call('vouched'), T0 - 10 * MINUTE + SLACK)
})

check('a replica that is not live tells nothing; one that is live says what it holds now', async () => {
  const d = await device({ wall: T0 - 10 * MINUTE })
  d.state = 'syncing'
  d.call('replicated', 'topic_choice', T0 - 1_000) // the copy the device kept
  assert.equal(d.call('vouched'), T0 - 10 * MINUTE + SLACK, 'not heard')
  assert.ok(d.call('choice') <= d.wall + 1000)
  d.state = 'live'
  d.call('replicated', 'topic_choice', T0 - 1_000)
  assert.equal(d.call('vouched'), T0 - 1_000 + SLACK)
  d.call('replicated', 'topic_choice', T0 - 40_000) // the service lowered it
  assert.equal(d.call('vouched'), T0 - 40_000 + SLACK)
  d.state = 'syncing' // the connection drops: what was last told stands
  d.call('replicated', 'topic_choice', 0)
  assert.equal(d.call('vouched'), T0 - 40_000 + SLACK)
  d.state = 'error'
  d.call('replicated', 'topic_choice', T0 + 30_000)
  assert.equal(d.call('vouched'), T0 - 40_000 + SLACK)
})

check('nothing that is not a time is carried', async () => {
  const d = await device()
  assert.equal(d.call('heard', 'service', null), 0)
  assert.equal(d.call('heard', 'service', 'x'), 0)
  assert.equal(d.call('kept', null), 0)
  assert.ok(Math.abs(d.call('choice') - d.wall) < 1000)
})

let failed = 0
for (const [name, fn] of checks) {
  try {
    await fn()
    console.log('ok   ', name)
  } catch (e) {
    failed++
    console.log('FAIL ', name)
    console.log(e)
  } finally {
    Date.now = realNow
  }
}
if (failed) {
  console.log(`${failed} clock check(s) failed`)
  process.exit(1)
}
console.log('clock: ok')
