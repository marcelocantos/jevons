// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// The test VM stops a call for its work, never for waiting (bridge.cpp,
// timeLimit). On a machine at load 60 to 240 a call that does a few
// milliseconds of work waits hundreds for a core, and the limit stopped it
// for that: the budget, composer and voice tests failed under load with
// nothing wrong (2026-12-17, 18). Here a call waits 400 ms without working,
// as a starved one does, and is not stopped; nor is one that waits while
// another thread of the same process works (the CPU counted is the calling
// thread's, not the process's: under load the test runner's other threads
// burn the process's CPU); a loop that runs away still is, and so is one that
// waits past the limit and then spins (the wait does not excuse it). A call
// that mostly waits, on the other hand, spends no CPU for the limit to
// count, so it is stopped by a ceiling by the clock alone (bridge.cpp,
// ClockCeilingMilliseconds), as the pads' are before the system's own limit.

import assert from 'node:assert/strict'
import { Worker } from 'node:worker_threads'
import { createVM } from '../app/vm.js'

const WAIT_MS = 400
// CPU other threads burn while the call waits: more than the limit (vm.cpp, 250 ms), so a
// limit that counted the process's CPU would stop the call.
const BURN_MS = 400
// ... burnt by this many threads, not one. The call is also stopped by the clock alone, at 2.5 s
// (ClockCeilingMilliseconds), and a thread on a machine at load 100 to 250 gets a fiftieth of a
// core: one thread takes 20 s of wall clock to burn 400 ms, and the ceiling stopped the call, as it
// should (cv 7748). A process's threads share what it gets, so BURNERS of them burn the same CPU
// in a BURNERS-th of the wall clock.
const BURNERS = 16
// Only so that a burner that never runs cannot hang the test: far longer
// than any load makes it wait.
const HANG_MS = 600_000
// The limit is 250 ms of this thread's CPU (vm.cpp). This is not a budget.
// It only fails a runaway loop the limit did not stop.
const HANG_SCALE_MS = 2_000
// The clock ceiling (bridge.cpp, 2500 ms), and the naps a call that mostly
// waits takes: NAPS of NAP_MS is far past it, so only the ceiling ends the
// call, and the count is what says it did not run to its end.
const CEILING_MS = 2_500
// A call that waited and then spins is stopped by its CPU, 250 ms of it (vm.cpp):
// a stop left to the ceiling would have spun for most of 2.1 s more.
const SPIN_STOP_MS = 1_000
const NAP_MS = 20
const NAPS = 400
let naps = 0
const pause = (ms) => Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, ms)
// [0] set to stop the burners, [1..BURNERS] each one's own CPU in ms.
const shared = new Int32Array(new SharedArrayBuffer(4 * (1 + BURNERS)))
const burntSoFar = () => { let n = 0; for (let i = 1; i <= BURNERS; i++) n += Atomics.load(shared, i); return n }
let burnt = 0
const host = (name) => {
  if (name === 'wait') pause(WAIT_MS)
  if (name === 'nap') { naps++; pause(NAP_MS) }
  if (name === 'burn') {
    // Waits until the other thread has burnt BURN_MS of its own CPU, however starved it is.
    const from = burntSoFar(), start = performance.now()
    while (burntSoFar() - from < BURN_MS || performance.now() - start < WAIT_MS) {
      if (performance.now() - start > HANG_MS) break
      pause(10)
    }
    burnt = burntSoFar() - from
  }
  return null
}
const vm = await createVM({ hostNames: ['wait', 'burn', 'nap'], host, clockCeilingMs: 2500 })
vm.load({ main: `
local app = {}
local function work() local n = 0 for i = 1, 1000 do n += i end return n end
function app.waits() host.wait() return work() end
function app.burns() host.burn() return work() end
function app.spins() while true do end end
function app.waits_then_spins() host.wait() while true do end end
function app.naps_on() for _ = 1, ${NAPS} do host.nap() end return work() end
function app.applet_naps_on()
  local chunk = loadapplet("for _ = 1, ${NAPS} do nap() end return 1", "naps", { nap = function() host.nap() end })
  local ok, err = appletcall(chunk)
  return { ok = ok, err = tostring(err) }
end
function app.applet_waits_then_spins()
  local chunk = loadapplet("wait() while true do end", "spins", { wait = function() host.wait() end })
  local ok, err = appletcall(chunk)
  return { ok = ok, err = tostring(err) }
end
return app` }, 'main')

assert.equal(vm.call('waits'), 500500, `a call that waited ${WAIT_MS} ms without working ran to its end`)

const burners = Array.from({ length: BURNERS }, (_, i) => new Worker(`
const { workerData } = require('node:worker_threads')
const s = new Int32Array(workerData.buffer)
while (Atomics.load(s, 0) === 0) {
  for (let i = 0; i < 1e5; i++);
  const u = process.threadCpuUsage()
  Atomics.store(s, workerData.slot, Math.max(1, Math.floor((u.user + u.system) / 1000)))
}`, { eval: true, workerData: { buffer: shared.buffer, slot: i + 1 } }))
for (const start = performance.now(); burntSoFar() === 0 && performance.now() - start < HANG_MS;) pause(10)
try {
  assert.equal(vm.call('burns'), 500500, 'a call that waited while another thread of the process worked ran to its end')
} finally {
  Atomics.store(shared, 0, 1)
  await Promise.all(burners.map((w) => w.terminate()))
}
assert.ok(burnt >= BURN_MS, `the other thread burnt ${burnt} ms of CPU during the wait (${BURN_MS} needed for the check to mean anything)`)
// Soon after the limit by this thread's own CPU, which is what the limit
// counts: by the wall clock a starved call takes as long as the machine
// makes it.
const cpu = process.threadCpuUsage()
assert.throws(() => vm.call('spins'), /execution time limit/, 'a loop that runs away is stopped')
const spent = process.threadCpuUsage(cpu)
const took = (spent.user + spent.system) / 1000
assert.ok(took < HANG_SCALE_MS, `a runaway loop was not stopped near the limit (${took.toFixed(0)} ms of CPU; the hang line is ${HANG_SCALE_MS})`)

// Waiting past the clock limit does not excuse a loop that then spins: it is
// stopped by the CPU it spends, not left to the ceiling. By its CPU: a call
// stopped only by the ceiling would have spun for all of it.
const cpu2 = process.threadCpuUsage()
assert.throws(() => vm.call('waits_then_spins'), /execution time limit/, 'a call that waited past the limit and then spun is stopped')
const spent2 = process.threadCpuUsage(cpu2)
const took2 = (spent2.user + spent2.system) / 1000
assert.ok(took2 < SPIN_STOP_MS, `a call that waited and then spun was left to the ceiling (${took2.toFixed(0)} ms of CPU; the limit is 250 and the ceiling ${CEILING_MS})`)
const cpu3 = process.threadCpuUsage()
const applet = vm.call('applet_waits_then_spins')
const spent3 = process.threadCpuUsage(cpu3)
const took3 = (spent3.user + spent3.system) / 1000
assert.equal(applet.ok, false, 'an applet that waited past its limit and then spun is stopped')
assert.match(applet.err, /applet exceeded its time limit/)
assert.ok(took3 < SPIN_STOP_MS, `an applet that waited and then spun was left to the ceiling (${took3.toFixed(0)} ms of CPU; the limit is 100 and the ceiling ${CEILING_MS})`)

// A call that mostly waits spends almost no CPU, so only the ceiling stops it.
naps = 0
let began = performance.now()
assert.throws(() => vm.call('naps_on'), /execution time limit/, 'a call that only waits is stopped by the ceiling')
const napped = performance.now() - began, napsTaken = naps
assert.ok(napsTaken < NAPS, `a call that waited ${NAPS} times ran to its end (${napped.toFixed(0)} ms); the ceiling is ${CEILING_MS} ms`)
assert.ok(napped >= CEILING_MS - 100, `a call that only waited was stopped after ${napped.toFixed(0)} ms, before the ceiling (${CEILING_MS} ms)`)
naps = 0
began = performance.now()
let stoppedApplet
try {
  stoppedApplet = vm.call('applet_naps_on')
} catch (e) {
  // Past the applet's ceiling by more than the reserve (a stall), so the module's own went too.
  assert.match(e.message, /execution time limit/)
}
if (stoppedApplet) {
  assert.equal(stoppedApplet.ok, false, 'an applet that only waits is stopped')
  assert.match(stoppedApplet.err, /applet exceeded its time limit/)
}
assert.ok(naps < NAPS, `an applet that waited ${NAPS} times ran to its end`)
vm.close()
console.log(`time limit: ok, a ${WAIT_MS} ms wait runs on, and one while another thread burnt ${burnt} ms; a runaway loop stops after ${took.toFixed(0)} ms of CPU, a wait then a spin after ${took2.toFixed(0)} ms, and one that only waits at the ${CEILING_MS} ms ceiling (${napped.toFixed(0)} ms)`)
