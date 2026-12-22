// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Hostile applets (docs/design/applets.md, "Hostile applets"). An agent's
// applet is cooperative but may be buggy: it must never hang the pad, leak
// a timer or the pad's wake, escape being stopped, or put an input or
// secret field on screen, however it misuses metatables, pcall, timers or
// what it throws. First the VM's own primitives (applet_vm_cases.luau, the
// same cases the Android and iOS VMs run), then applets.luau on top.
import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'
import { deviceFacts } from './replica.mjs'

// 1. The VM: each case answers "ok"; a module's own runaway in a pcall
// loop fails with the limit instead of holding the thread.
{
  const vm = await createVM({ hostNames: [], host: () => null })
  vm.load({ cases: readFileSync(new URL('applet_vm_cases.luau', import.meta.url), 'utf8') }, 'cases')
  for (const name of vm.call('list')) assert.equal(vm.call(name), 'ok', `VM case ${name}`)
  assert.throws(() => vm.call('host_loop'), /time limit/, 'a pcall loop in a module is stopped by its limit')
}

const dir = new URL('../../padmod/bundle/', import.meta.url)
const bundle = {}
for (const f of readdirSync(dir)) if (f.endsWith('.luau')) bundle[f.slice(0, -5)] = readFileSync(new URL(f, dir), 'utf8')
const appletSchema = bundle.facts.match(/CREATE TABLE applet_status \([^]*?\n\)/)[0]
// The longest delay a host can be handed: past it, Swift's UInt64 of the
// nanoseconds traps and Android's uptime sum wraps to now.
const MAX_HOST_DELAY = 7 * 86400

async function pad({ async = false, deviceDb } = {}) {
  const chat = new DatabaseSync(':memory:')
  chat.exec(readFileSync(new URL('../../service/applet.sql', import.meta.url), 'utf8'))
  const device = deviceFacts(undefined, deviceDb)
  let now = 1_000_000
  const timers = new Map()
  let nextTimer = 1
  const t = { chat, device, timers, played: [], awake: [], logs: [], schema: null, car: false, failRelease: 0 }
  const api = {
    ...device.host,
    chat_query: (sql, args) => chat.prepare(sql).all(...(Array.isArray(args) ? args : [])).map(r => ({ ...r })),
    after: (s, fn) => {
      if (!(Number.isFinite(s) && s >= 0 && s <= MAX_HOST_DELAY)) throw new Error(`the host cannot hold a delay of ${s} s`)
      const id = nextTimer++
      timers.set(id, { at: now + s * 1000, fn, s })
      return id
    },
    cancel: (id) => { timers.delete(id) },
    invalidate: () => null,
    log: (m) => { t.logs.push(m) },
    now: () => now / 1000,
    play_audio: (src) => { t.played.push(src); return null },
    haptic: () => null,
    system_ui: (w) => {
      if (!w.keep_awake && t.failRelease > 0) {
        t.failRelease--
        throw new Error('the pad did not let go this time')
      }
      t.awake.push(w.keep_awake)
      return { keep_awake: w.keep_awake }
    },
    car_on: () => t.car,
  }
  if (async) {
    // The device's tables are declared off the main thread: the facts are
    // not ready until the host answers.
    api.device_schema = (statements, done) => { t.schema = () => { device.host.device_schema(statements); vm.invoke(done, true) } }
  }
  const modules = { ...bundle }
  // Car mode as the host says, so a test can drive.
  modules.car = 'local M = {} function M.on() return host.car_on() == true end return M'
  modules.probe = async
    ? 'require("state").capabilities = { device_schema_async = true } return require("applets")'
    : 'return require("applets")'
  const vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
  vm.load(modules, 'probe')
  t.vm = vm
  t.run = (ms) => {
    const until = now + ms
    for (;;) {
      let next
      for (const [id, v] of timers) if (v.at <= until && (!next || v.at < next[1].at)) next = [id, v]
      if (!next) break
      timers.delete(next[0])
      now = Math.max(now, next[1].at)
      vm.invoke(next[1].fn)
    }
    now = until
  }
  // The facts' own declaration timer, so every timer left after is an applet's.
  t.run(0)
  t.refresh = () => vm.call('refresh')
  t.sheet = () => vm.call('sheet')
  t.status = (name) => device.query('SELECT * FROM applet_status WHERE name = ?', [name])[0]
  t.put = (name, source, extra = {}) => {
    chat.prepare(`INSERT INTO applet (name, title, source, hash, updated_at, running, state, state_at, shown_at, hidden_at)
      VALUES (?, ?, ?, ?, 1, ?, '{}', 0, ?, 0) ON CONFLICT(name) DO UPDATE SET source = excluded.source, hash = excluded.hash,
      running = excluded.running, shown_at = excluded.shown_at`)
      .run(name, name, source, String(source.length), extra.running ?? 1, extra.shown_at ?? 0)
  }
  t.stop = (name) => chat.prepare('UPDATE applet SET running = 0, shown_at = 0 WHERE name = ?').run(name)
  return t
}

const p = await pad()
// Every hostile applet below must leave the pad answering: refresh and the
// sheet never throw, and nothing an applet set up outlives it.
const stoppedClean = (name, why, what) => {
  assert.doesNotThrow(() => p.refresh(), `${what}: the pad still answers`)
  const s = p.status(name)
  assert.equal(s.running, 0, `${what}: stopped`)
  assert.match(s.problem, why, `${what}: says why`)
  assert.equal(p.awake.at(-1) ?? false, false, `${what}: lets the pad sleep`)
  assert.equal(p.timers.size, 0, `${what}: no timer left`)
}

// 2. Runaways under the applet's own limit, wherever they run: the pad still
// cancels their timers and lets go of the wake (the host's own limit is
// not spent by the applet).
const wakes = 'applet.keep_awake(true) applet.every(1, function() end)'
p.put('loop', `return { start = function() ${wakes} while true do pcall(function() while true do end end) end end }`)
stoppedClean('loop', /time limit/, 'a pcall loop in start')
p.put('toplevel', `${wakes} while true do end`)
stoppedClean('toplevel', /time limit/, 'a runaway at the top level')
p.put('timer', `return { start = function() applet.keep_awake(true) applet.after(1, function() while true do pcall(error) end end) end }`)
p.refresh()
p.run(1000)
stoppedClean('timer', /time limit/, 'a runaway timer')
p.put('three1', 'while true do end')
p.put('three2', 'while true do pcall(function() while true do end end) end')
p.put('three3', `${wakes} return { start = function() while true do end end }`)
// The third has no time left in that refresh: it is not stopped for it,
// but started again in a call of its own, where it runs away and is.
p.refresh()
assert.equal(p.status('three3').problem, '', 'an applet with no time left to run is not at fault')
p.run(0)
stoppedClean('three3', /time limit/, 'three runaways in one refresh')
assert.equal(p.status('three1').running, 0)
assert.equal(p.status('three2').running, 0)
for (const n of ['loop', 'toplevel', 'timer', 'three1', 'three2', 'three3']) p.stop(n)
p.refresh()

// 3. What an applet throws is never run: a table whose __tostring loops.
p.put('thrower', `${wakes} return { start = function() error(setmetatable({}, { __tostring = function() while true do end end })) end }`)
stoppedClean('thrower', /threw a table/, 'a thrown table')
p.stop('thrower')

// 4. The applet's table is read raw: an __index that loops never runs, and
// such an applet can still be stopped.
p.put('meta', `${wakes} return setmetatable({}, { __index = function() while true do end end })`)
assert.doesNotThrow(() => p.refresh(), 'an __index on the applet table')
assert.equal(p.status('meta').running, 1, 'it runs (it has no functions of its own)')
p.stop('meta')
assert.doesNotThrow(() => p.refresh(), 'it is stopped')
assert.equal(p.status('meta')?.running ?? 0, 0)
assert.equal(p.awake.at(-1), false, 'and lets go')
assert.equal(p.timers.size, 0)

// 5. Timers: no delay a host cannot hold, and no NaN.
p.put('far', 'return { start = function() applet.after(1e308, function() end) applet.every(1e300, function() end) end }')
p.refresh()
assert.equal(p.status('far').running, 1, 'a huge delay is held to a day, not handed to the host')
assert.ok([...p.timers.values()].every(v => v.s <= 86400), 'every delay at most a day')
p.stop('far')
p.refresh()
p.put('nan', `${wakes} return { start = function() applet.after(0/0, function() end) end }`)
stoppedClean('nan', /finite/, 'a NaN delay')
p.put('inf', 'return { start = function() applet.every(math.huge, function() end) end }')
p.refresh()
assert.match(p.status('inf').problem, /finite/, 'an infinite delay')
for (const n of ['nan', 'inf']) p.stop(n)

// 6. A chunk that fails, or returns no table, lets go of what it set up.
p.put('badchunk', `${wakes} error("top")`)
stoppedClean('badchunk', /top/, 'a failing chunk')
p.put('notable', `${wakes} return 5`)
stoppedClean('notable', /must return a table/, 'a chunk that returns no table')
p.put('longerr', `error(string.rep("é", 2000))`)
p.refresh()
assert.ok(Buffer.byteLength(p.status('longerr').problem) <= 500, 'a long problem is cut')
assert.ok(!p.status('longerr').problem.includes('\uFFFD'), 'never inside a character')
for (const n of ['badchunk', 'notable', 'longerr']) p.stop(n)
p.refresh()

// 7. Beeps: NaN is the default, a burst plays once, and the made beeps
// kept are bounded.
p.put('beeps', `local i = 0 return { start = function()
  applet.beep({ hz = 0/0, ms = 0/0, volume = 0/0 })
  for i = 1, 40 do applet.beep({ hz = 100 + i * 37 }) end
  applet.every(0.05, function() i += 1 applet.beep({ hz = 100 + i * 37 }) end)
end }`)
const before = p.played.length
p.refresh()
p.run(1)
assert.equal(p.status('beeps').running, 1, 'NaN beeps play the default')
assert.equal(p.played.length, before + 1, 'a burst of 41 beeps in one call plays one')
p.run(2000)
// This host never says a sound has ended: the next waits for when it should
// have, and forty raised meanwhile leave one waiting, not forty.
const sounded = p.played.length - before
assert.ok(sounded >= 2 && sounded <= 3, `beeps raised faster than they play do not pile up (${sounded})`)
p.run(60000)
assert.ok(p.played.length > before + 12, 'and they go on')
assert.ok(p.vm.call('tone_count') <= 10, `at most 10 made sounds kept, not ${p.vm.call('tone_count')}`)
p.stop('beeps')
p.refresh()

// 8. The sheet: a view that tricks the checks with metamethods never puts a
// field on screen, and never runs the applet's code outside its limit.
p.put('toctou', `
local reads = 0
local sly = setmetatable({}, { __index = function(_, k)
  if k == "type" then
    reads += 1
    if reads == 1 then return "text" end
    return "secret_field"
  end
  if k == "id" then return "x" end
end })
local kids = setmetatable({}, { __index = function(_, i) if i == 1 then return { type = "secret_field", id = "s" } end end })
local spin = setmetatable({}, { __iter = function() while true do end end, __len = function() while true do end end })
return { view = function() return { type = "vstack", children = {
  sly,
  { type = "vstack", children = kids },
  { type = "text", text = "ok", padding = spin, font = spin, id = "t" },
  { type = "text", text = string.rep("é", 3000), width = 0/0, height = 1e308 },
} } end }`, { running: 0, shown_at: 30 })
p.refresh()
let sheet
assert.doesNotThrow(() => { sheet = JSON.stringify(p.sheet()) }, 'a sly view never hangs the sheet')
assert.doesNotMatch(sheet, /secret_field|text_field/, 'no field on screen')
assert.match(sheet, /applet\.do\.toctou\.t/, 'the plain node is drawn')
assert.doesNotMatch(sheet, /"padding":\{|"font":\{/, 'a padding or font with a metatable is dropped')
assert.doesNotMatch(sheet, /null|1e\+308/, 'numbers are finite and bounded')
p.put('viewloop', 'return { view = function() while true do pcall(function() while true do end end) end end }', { running: 0, shown_at: 31 })
p.refresh()
assert.doesNotThrow(() => { sheet = JSON.stringify(p.sheet()) }, 'a runaway view never hangs the sheet')
assert.match(sheet, /appletProblem/, 'its sheet says why')
assert.match(p.status('viewloop').problem, /time limit/, 'and so does its row')

// 9. While driving the sheet stays down, and Escape does not close it unseen.
p.car = true
assert.equal(p.sheet(), null, 'no applet sheet in car mode')
assert.equal(p.vm.call('is_open'), false)
p.car = false
assert.ok(p.sheet(), 'it comes back after')

// 10. An empty report is an object.
p.put('empty', 'return { start = function() applet.report({ a = 1 }) applet.report({}) end }')
p.refresh()
assert.equal(p.status('empty').status, '{}')

// 11. A restart before the device's facts are open: a sheet the owner
// closed stays closed, its close is never written back as 0, and the
// status rows not written while waiting are written once they open.
{
  const db = new DatabaseSync(':memory:')
  db.exec(appletSchema)
  db.exec("INSERT INTO applet_status (name, hash, running, shown, closed, at) VALUES ('kept', 'old', 0, 1, 10, 1)")
  const q = await pad({ async: true, deviceDb: db })
  q.put('kept', 'return { start = function() applet.every(1, function() end) end, view = function() return { type = "text", text = "hi" } end }', { shown_at: 10 })
  q.refresh()
  assert.equal(q.sheet(), null, 'a closed sheet does not pop up before the closes are read')
  q.run(1000)
  assert.ok(q.schema, 'the facts are being declared')
  q.schema()
  const row = q.status('kept')
  assert.equal(row.closed, 10, 'the close is kept')
  assert.equal(row.running, 1, 'the status waiting to be written is written')
  assert.notEqual(row.hash, 'old', 'with the source this pad runs')
  q.run(3000)
  assert.equal(q.status('kept').closed, 10, 'a later write keeps the close')
  q.refresh()
  assert.equal(q.sheet(), null, 'and the sheet stays closed')
}

// 12. Too many values answered is a failure like any other, and the pad
// lets go of what the applet set up.
p.put('many', `${wakes} return { start = function() local t = {} for i = 1, 7999 do t[i] = i end return table.unpack(t) end }`)
stoppedClean('many', /too many values/, 'an applet answering 7999 values')
p.put('manytop', `${wakes} local t = {} for i = 1, 7999 do t[i] = i end return table.unpack(t)`)
stoppedClean('manytop', /too many values/, 'a chunk answering 7999 values')
for (const n of ['many', 'manytop']) p.stop(n)
p.refresh()

// 13. No time left is not a fault: an applet started, or told its state,
// after two runaways spent the refresh is not stopped, and gets its turn
// in a call of its own.
p.put('hog0', 'while true do end')
p.put('hog1', 'while true do end')
p.put('hog2', 'return { state = function() while true do end end }')
p.put('hog3', 'return { state = function() while true do end end }')
p.put('healthy', 'return { start = function(s) applet.report({ started = true }) end, state = function(s) applet.report({ told = s.n }) end }')
p.refresh()
assert.equal(p.status('hog1').running, 0)
let h = p.status('healthy')
assert.equal(h.problem, '', `a healthy applet with no time left is not stopped (${h.problem})`)
p.run(0)
h = p.status('healthy')
assert.equal(h.running, 1, 'it starts in a refresh of its own')
assert.equal(h.status, '{"started":true}')
assert.equal(p.status('hog3').running, 1, 'so do the others it was refused with')
// Two runaway states spend the refresh before the healthy one is told.
const tell = p.chat.prepare("UPDATE applet SET state = ?, state_at = ? WHERE name = ?")
tell.run('{"n":1}', 5, 'hog2')
tell.run('{"n":1}', 5, 'hog3')
tell.run('{"n":7}', 5, 'healthy')
p.refresh()
assert.equal(p.status('hog2').running, 0, 'a runaway state is stopped')
h = p.status('healthy')
assert.equal(h.running, 1, 'the healthy one is not stopped for having no time left')
assert.equal(h.problem, '')
assert.equal(h.status, '{"started":true}', 'it was not told yet')
p.run(0)
assert.equal(p.status('healthy').status, '{"told":7}', 'and is told its state in a call of its own')
for (const n of ['hog0', 'hog1', 'hog2', 'hog3', 'healthy']) p.stop(n)
p.refresh()

// 14. Letting go of the wake: when the pad fails to let go, the applet still
// holds it, and stopping the applet lets go.
p.put('wake', 'return { start = function() applet.keep_awake(true) applet.keep_awake(false) end }')
p.failRelease = 1
stoppedClean('wake', /did not let go/, 'a wake the pad failed to let go')
p.stop('wake')
p.refresh()

assert.ok(!p.logs.some(l => /reached/.test(l)))
console.log('applets hostile ok')
