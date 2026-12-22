// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Invented drives home, replayed through the pad VM's own estimator
// (nearing.luau). The drive is ground truth: where the car is each second
// and when it reaches home. The estimator sees only noisy fixes, at the
// times it asked for them. Each drive must have her told once, at about
// five minutes from home, and the ones that never get near, not at all.
//
// The roads, speeds, lights and noise are made up. This shows the rule
// behaves as designed on them. It is not a claim about any real road.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'

const vm = await createVM({ hostNames: [], host: () => assert.fail('unexpected host call') })
vm.load({
  nearing: readFileSync(new URL('../../padmod/bundle/nearing.luau', import.meta.url), 'utf8'),
  replay: `
local nearing = require("nearing")
local s
return {
  begin = function(radius) s = nearing.new(radius) end,
  step = function(f) return nearing.step(s, f) end,
  target = function() return nearing.TARGET end,
}`,
}, 'replay')
const TARGET = vm.call('target')
assert.equal(TARGET, 300)
const RADIUS = 200

function random(seed) {
  let a = seed >>> 0
  const next = () => {
    a = (a + 0x6d2b79f5) >>> 0
    let t = Math.imul(a ^ (a >>> 15), 1 | a)
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296
  }
  next.normal = () => Math.sqrt(-2 * Math.log(1 - next())) * Math.cos(2 * Math.PI * next())
  return next
}

const KMH = 1 / 3.6
// A drive is legs: to a point at a cruising speed, with traffic lights
// (every so many metres, a chance of red, how long) or a wait on arriving.
// Returns where the car is at each whole second, and when it gets home.
function drive(start, legs, rnd) {
  const at = []
  let [x, y] = start
  let t = 0
  const put = () => { at[t] = [x, y]; t++ }
  for (const leg of legs) {
    const [tx, ty] = leg.to
    let left = Math.hypot(tx - x, ty - y)
    const ux = (tx - x) / (left || 1), uy = (ty - y) / (left || 1)
    let nextLight = leg.lights ? leg.lights.every * (0.5 + rnd()) : Infinity
    while (left > 0) {
      const v = leg.speed * (0.9 + 0.2 * rnd())
      const step = Math.min(v, left)
      x += ux * step; y += uy * step; left -= step
      put()
      nextLight -= step
      if (nextLight <= 0) {
        nextLight = leg.lights.every * (0.5 + rnd())
        if (rnd() < leg.lights.red) {
          const wait = leg.lights.wait[0] + rnd() * (leg.lights.wait[1] - leg.lights.wait[0])
          for (let i = 0; i < wait; i++) put()
        }
      }
    }
    for (let i = 0; i < (leg.wait || 0); i++) put()
  }
  return { at, arrives: t - 1 }
}

// What the phone would report of the drive: fixes at the times the
// estimator asks for, each off by the receiver's error, some lost, a few
// wild, and none at all in a tunnel.
function replay(trip, rnd, { sigma = 8, lost = 0.05, wild = 0.01, tunnel = null, rough = 0 } = {}) {
  vm.call('begin', RADIUS)
  const seen = { fires: [], arrived: null, looks: 0 }
  let t = 0
  const end = trip.at.length - 1
  while (t <= end) {
    const second = Math.round(t)
    const [x, y] = trip.at[Math.min(second, end)]
    let every = 10
    const dark = tunnel && second >= tunnel[0] && second < tunnel[1]
    if (!dark && rnd() >= lost) {
      // Looks further apart than 30 s are taken from Wi-Fi and masts, as
      // the phone takes them (FixSampler): much rougher, and they say so.
      const coarse = rough > 0 && seen.every >= 30
      const error = coarse ? rough : sigma
      const off = rnd() < wild ? 400 + 400 * rnd() : 0
      const fix = {
        t: second, age: 0.5,
        x: x + error * rnd.normal() + off, y: y + error * rnd.normal() - off,
        acc: coarse ? rough * 1.5 : Math.max(4, sigma * 1.3),
      }
      const out = vm.call('step', fix)
      seen.looks++
      every = out.every
      assert.ok(every >= 10 && every <= 120, 'asked to look again in ' + every)
      if (out.fire) { seen.fires.push(second); break } // nearhome.luau stops watching on the first
      if (out.arrived) { seen.arrived = second; break }
    }
    seen.every = every
    t += every
  }
  return seen
}

// The owner's commute, invented: 11 km of main road with lights, then
// 1.3 km of streets with two turns.
const commute = () => [
  { to: [-2500, 6200], speed: 60 * KMH, lights: { every: 900, red: 0.45, wait: [15, 70] } },
  { to: [-900, 900], speed: 60 * KMH, lights: { every: 900, red: 0.45, wait: [15, 70] } },
  { to: [-900, 300], speed: 40 * KMH },
  { to: [0, 300], speed: 35 * KMH },
  { to: [0, 0], speed: 25 * KMH },
]
// A motorway to an exit 4 km out, then main road and streets.
const motorway = () => [
  { to: [3500, -2000], speed: 100 * KMH },
  { to: [800, -600], speed: 55 * KMH, lights: { every: 700, red: 0.5, wait: [20, 60] } },
  { to: [0, -600], speed: 40 * KMH },
  { to: [0, 0], speed: 30 * KMH },
]
const minutes = (s) => (s / 60).toFixed(1)

// Each scenario, over many invented days: [name, start, legs, noise, what must hold].
const DAYS = 60
function run(name, start, legs, noise, check) {
  const left = []
  let looks = 0
  for (let day = 1; day <= DAYS; day++) {
    const rnd = random(day * 7919 + name.length)
    const trip = drive(start, legs(rnd), rnd)
    const seen = replay(trip, rnd, typeof noise === 'function' ? noise(trip) : noise)
    looks += seen.looks
    assert.ok(seen.fires.length <= 1, name + ': told her more than once')
    check(seen, trip, day)
    if (seen.fires.length) left.push(trip.arrives - seen.fires[0])
  }
  left.sort((a, b) => a - b)
  const pick = (q) => left[Math.min(left.length - 1, Math.floor(q * left.length))]
  const within = left.filter((s) => s >= 210 && s <= 390).length
  console.log(`${name}: told on ${left.length}/${DAYS} days` + (left.length
    ? `; minutes still to drive when told: least ${minutes(left[0])}, middle ${minutes(pick(0.5))}, most ${minutes(left.at(-1))}; ` +
      `${within}/${left.length} within 3.5 to 6.5; about ${Math.round(looks / DAYS)} fixes a drive`
    : ''))
  return { left, within }
}
const told = (name) => (seen, trip, day) => {
  assert.equal(seen.fires.length, 1, `${name}, day ${day}: she was not told`)
  const left = trip.arrives - seen.fires[0]
  assert.ok(left >= 120 && left <= 540, `${name}, day ${day}: told with ${minutes(left)} minutes to go`)
}
const mostly = (r, share, name) =>
  assert.ok(r.within >= share * r.left.length, `${name}: only ${r.within}/${r.left.length} were told at about five minutes`)

mostly(run('commute, lights', [-2500, 11500], commute, {}, told('commute')), 0.85, 'commute')
mostly(run('motorway then streets', [22000, -9000], motorway, {}, told('motorway')), 0.85, 'motorway')
mostly(run('commute, poor GPS', [-2500, 11500], commute, { sigma: 25, lost: 0.15, wild: 0.03 }, told('poor GPS')), 0.8, 'poor GPS')
mostly(run('motorway, far looks from masts', [22000, -9000], motorway, { rough: 90 }, told('masts')), 0.85, 'masts')

// A long red light just where five minutes falls: 90 s stopped at 3.2 km.
// She is not told while the car waits there, and is told after it.
{
  const stopAt = [-1500, 2800]
  const legs = () => [
    { to: stopAt, speed: 60 * KMH, wait: 90 },
    { to: [-900, 900], speed: 60 * KMH },
    { to: [-900, 300], speed: 40 * KMH },
    { to: [0, 300], speed: 35 * KMH },
    { to: [0, 0], speed: 25 * KMH },
  ]
  const r = run('red light at five minutes', [-2500, 9000], legs, {}, (seen, trip, day) => {
    told('red light')(seen, trip, day)
    const reached = trip.at.findIndex(([x, y]) => x === stopAt[0] && y === stopAt[1])
    // Not during the wait, past its first seconds (when the car had not
    // yet been seen to stop).
    assert.ok(!(seen.fires[0] > reached + 25 && seen.fires[0] <= reached + 90), `day ${day}: told her while stopped at the light`)
  })
  mostly(r, 0.85, 'red light')
}

// Towards home, then away to the shops for ten minutes, then home. Told
// once, on the way that ends at home.
{
  const legs = () => [
    { to: [-2500, 5200], speed: 60 * KMH, lights: { every: 900, red: 0.4, wait: [15, 60] } },
    { to: [-6000, 6500], speed: 50 * KMH, wait: 600 },
    { to: [-2500, 5200], speed: 50 * KMH },
    { to: [-900, 900], speed: 60 * KMH, lights: { every: 900, red: 0.4, wait: [15, 60] } },
    { to: [-900, 300], speed: 40 * KMH },
    { to: [0, 0], speed: 30 * KMH },
  ]
  mostly(run('detour to the shops', [-2500, 11500], legs, {}, told('detour')), 0.85, 'detour')
}

// Parked 2 km from home for half an hour, then home. Nothing while parked.
{
  const legs = () => [
    { to: [1400, 1500], speed: 30 * KMH, wait: 1800 },
    { to: [1400, 300], speed: 50 * KMH },
    { to: [0, 300], speed: 40 * KMH },
    { to: [0, 0], speed: 25 * KMH },
  ]
  run('parked nearby, then home', [1500, 1500], legs, { sigma: 15 }, (seen, trip, day) => {
    assert.equal(seen.fires.length, 1, `day ${day}: she was not told`)
    assert.ok(seen.fires[0] > 1800, `day ${day}: told her while parked`)
  })
}

// A tunnel: no fixes for three minutes of the main road.
mostly(run('tunnel', [-2500, 11500], commute, (trip) => ({ tunnel: [200, 380] }), told('tunnel')), 0.8, 'tunnel')

// Armed two minutes from home: told at once, with what is left.
run('asked when nearly home', [-900, 900], () => [
  { to: [-900, 300], speed: 40 * KMH }, { to: [0, 300], speed: 35 * KMH }, { to: [0, 0], speed: 25 * KMH },
], {}, (seen, trip, day) => {
  assert.equal(seen.fires.length, 1, `day ${day}: she was not told`)
  assert.ok(seen.fires[0] <= 90, `day ${day}: took ${seen.fires[0]} s to tell her`)
})

// On foot, a kilometre and a half from home.
mostly(run('walking home', [1100, 1000], () => [{ to: [0, 1000], speed: 1.4 }, { to: [0, 0], speed: 1.4 }], { sigma: 6 }, told('walking')), 0.85, 'walking')

// Never told: at home already, driving away, parked, and passing the far
// side of town.
const never = (name) => (seen, trip, day) => assert.equal(seen.fires.length, 0, `${name}, day ${day}: told her`)
run('asked at home', [30, -40], () => [{ to: [35, -40], speed: 0.2, wait: 600 }], {}, (seen, trip, day) => {
  never('at home')(seen, trip, day)
  assert.ok(seen.arrived !== null && seen.arrived <= 30, `day ${day}: did not see that this is home`)
})
run('driving away', [400, 300], () => [{ to: [9000, 12000], speed: 60 * KMH, lights: { every: 900, red: 0.4, wait: [15, 60] } }], {}, never('driving away'))
run('parked 3 km away', [2100, 2100], () => [{ to: [2110, 2100], speed: 0.1, wait: 3600 }], { sigma: 20, wild: 0.03 }, never('parked'))
run('passing 9 km away', [-20000, 9000], () => [{ to: [20000, 9000], speed: 100 * KMH }], {}, never('passing'))

// What the rule cannot know without a route: a motorway that passes 2.5 km
// from home, taken to somewhere else, looks like the way home until it
// does not. Recorded, not required either way; the design says so.
{
  let wrong = 0
  for (let day = 1; day <= DAYS; day++) {
    const rnd = random(day)
    const trip = drive([-20000, 2500], [{ to: [20000, 2500], speed: 100 * KMH }], rnd)
    wrong += replay(trip, rnd).fires.length
  }
  console.log(`passing 2.5 km from home on a motorway, not going home: told on ${wrong}/${DAYS} days (a known limit)`)
}

// One wild fix beside home, in a run of fixes far away, tells her nothing.
{
  vm.call('begin', RADIUS)
  let fired = false
  for (let t = 0; t <= 600; t += 10) {
    const wild = t === 300 || t === 310
    const out = vm.call('step', { t, age: 0, acc: 8, x: wild ? 900 - (t - 300) * 20 : 15000 - 14 * t, y: 0 })
    fired ||= out.fire === true
  }
  assert.ok(!fired, 'two wild fixes near home told her')
}

// Fixes too rough or too old to judge by are not judged by, and still
// bring the next look forward when home may be close.
{
  vm.call('begin', RADIUS)
  for (let t = 0; t <= 300; t += 10) {
    const out = vm.call('step', { t, age: 0, acc: 400, x: 2600 - 9 * t, y: 0 })
    assert.equal(out.reason, 'poor')
    assert.ok(!out.fire && !out.arrived && out.every === 10)
  }
  assert.equal(vm.call('step', { t: 400, age: 90, acc: 8, x: 100, y: 0 }).reason, 'poor')
  assert.equal(vm.call('step', { t: 410, age: 0, acc: 900, x: 60000, y: 0 }).every, 120)
}
console.log('nearing_test: ok')
