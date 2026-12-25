// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// An agent's applets on the pad (applets.luau, docs/design/applets.md): the
// sandbox an applet runs in, the agent's state driving it, this device's
// status rows, the sheet, and the first applet, the beeper.
import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'
import { deviceFacts } from './replica.mjs'
import { follower } from './wallclock.mjs'
const follow = follower()

const dir = new URL('../../padmod/bundle/', import.meta.url)
const modules = {}
for (const f of readdirSync(dir)) if (f.endsWith('.luau')) modules[f.slice(0, -5)] = readFileSync(new URL(f, dir), 'utf8')
modules.probe = `local m = require("applets")
function m.dictating(on)
  require("state").chat = if on then { turn = {} } else nil
  if not on then m.dictation_ended() end
end
function m.listed()
  local out = {}
  for _, i in m.active() do table.insert(out, { key = i.key, text = i.text, detail = i.detail, attention = i.attention == true, title = i.stop_title or "Stop" }) end
  return out
end
function m.stop_one(key) for _, i in m.active() do if i.key == key then i.stop() end end end
return m`
const beeper = readFileSync(new URL('../../../applets/beeper.luau', import.meta.url), 'utf8')

const chat = new DatabaseSync(':memory:')
chat.exec(readFileSync(new URL('../../service/applet.sql', import.meta.url), 'utf8'))
const device = deviceFacts()
let now = 1_000_000
const timers = new Map()
let nextTimer = 1
const played = []
const buzzes = []
let stops = 0
// The applets' own timers, without the host's sounds and hand-overs.
const waiting = () => [...timers.values()].filter((t) => !t.host).length
const awake = []
const logs = []
const api = {
  ...device.host,
  chat_query: (sql, args) => chat.prepare(sql).all(...(Array.isArray(args) ? args : [])).map(r => ({ ...r })),
  after: (s, fn) => { const t = nextTimer++; timers.set(t, { at: now + s * 1000, fn }); return t },
  cancel: (t) => { timers.delete(t) },
  invalidate: () => null,
  log: (m) => { logs.push(m) },
  now: () => follow(now / 1000),
  // A sound ends when its samples do, and the host says so.
  play_audio: (src, cb) => { played.push(src); const ms = Buffer.from(src.data, 'base64').readUInt32LE(40) / 96; timers.set(nextTimer++, { at: now + ms, fn: cb, host: true }); return null },
  stop_audio: () => { stops++ },
  haptic: (h) => { buzzes.push(h) },
  system_ui: (w) => { awake.push(w.keep_awake); return { keep_awake: w.keep_awake } },
  request: () => { throw new Error('an applet reached host.request') },
  keychain_get: () => { throw new Error('an applet reached the keychain') },
}
const vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
vm.load(modules, 'probe')
// clock.wall_ms reads os.time unless the host says otherwise; the beeper
// times from applet.now, so the test moves time by firing timers in order.
const run = (ms) => {
  const until = now + ms
  for (;;) {
    let next
    for (const [t, v] of timers) if (v.at <= until && (!next || v.at < next[1].at)) next = [t, v]
    if (!next) break
    timers.delete(next[0])
    now = Math.max(now, next[1].at)
    vm.invoke(next[1].fn, { finished: true })
  }
  now = until
}
// A sound starts in a call of the host's own, just after.
const refresh = () => { vm.call('refresh'); run(1) }
const status = (name) => device.query('SELECT * FROM applet_status WHERE name = ?', [name])[0]
const put = (name, source, extra = {}) => {
  chat.prepare(`INSERT INTO applet (name, title, source, hash, updated_at, running, state, state_at, shown_at, hidden_at)
    VALUES (?, ?, ?, ?, 1, ?, ?, ?, ?, 0) ON CONFLICT(name) DO UPDATE SET source = excluded.source, hash = excluded.hash,
    running = excluded.running, state = excluded.state, state_at = excluded.state_at, shown_at = excluded.shown_at`)
    .run(name, extra.title ?? name, source, extra.hash ?? String(source.length), extra.running ?? 1,
      extra.state ?? '{}', extra.state_at ?? 0, extra.shown_at ?? 0)
}

put('clockface', `return {
  badge = function() return {label = "9", icon = "⌚", reserve = "88"} end,
  view = function() return {type="button", id="stop", title="Pause"} end,
}`, {state:'{"topic":true}'})
refresh()
assert.deepEqual(vm.call('badge','clockface'), {label:'9',icon:'⌚',reserve:'88'})
assert.match(JSON.stringify(vm.call('card','clockface')), /applet.do.clockface.stop/)
vm.call('dictating', true)
put('clockface', 'return {badge = function() return {label="10"} end}')
refresh()
assert.equal(vm.call('badge','clockface').label, '9')
put('clockface', 'return {badge = function() return {label="11"} end}', {hash:'next'})
refresh()
vm.call('dictating', false)
assert.equal(vm.call('badge','clockface').label, '11')
vm.call('stop_one','clockface')
assert.equal(vm.call('badge','clockface'),null)
assert.equal(vm.call('card','clockface'),null)
chat.exec("DELETE FROM applet WHERE name='clockface'")
refresh()

// 1. The sandbox: an applet sees the libraries and `applet`, nothing else.
put('probe', `
local reach = {}
reach.host = type(host)
reach.require = type(require)
reach.loadapplet = type(loadapplet)
reach.getfenv = type(getfenv)
reach.debug = type(debug)
reach.G = type(_G)
reach.applet = type(applet)
reach.math = type(math.floor)
reach.frozen = not pcall(function() (applet :: any).beep = nil end)
reach.strlib = not pcall(function() (string :: any).upper = nil end)
reach.global = pcall(function() x = 1 end)
applet.report(reach)
return {}`)
refresh()
const reach = JSON.parse(status('probe').status)
assert.deepEqual(reach, { host: 'nil', require: 'nil', loadapplet: 'nil', getfenv: 'nil', debug: 'nil', G: 'nil',
  applet: 'table', math: 'function', frozen: true, strlib: true, global: true }, 'an applet reaches only what it is given')
assert.equal(status('probe').running, 1)
// A host function reached by name through any global is not there.
put('sneak', 'return { start = function() host.request("GET", "/x") end }')
refresh()
assert.match(status('sneak').problem, /index nil with 'request'/, 'touching host stops the applet with the reason')
assert.equal(status('sneak').running, 0)

// 2. A broken applet is said, not thrown at the pad, and stays stopped
// until its source changes.
put('broken', 'this is not luau')
refresh()
assert.match(status('broken').problem, /Did not compile/)
put('loop', 'return { start = function() error("boom") end }')
refresh()
assert.match(status('loop').problem, /boom/)
put('loop', 'return { start = function() applet.report({ ok = true }) end }')
refresh()
assert.equal(status('loop').problem, '', 'a new source runs again')
assert.equal(status('loop').status, '{"ok":true}')
// Stopped by the agent, it goes, timers and all.
chat.exec("UPDATE applet SET running = 0 WHERE name IN ('probe', 'sneak', 'broken', 'loop')")
refresh()
assert.equal(status('loop').running, 0)

// 3. The beeper, headless: started by the agent, it beeps once, keeps the
// pad awake and beeps every 90 s; the agent's poke beeps; stop lets go.
put('beeper', beeper, { state: '{}', state_at: 1 })
refresh()
assert.equal(played.length, 1, 'it beeps as it starts')
assert.equal(played[0].mime, 'audio/wav')
assert.match(played[0].data, /^UklGR/, 'a WAV')
{
  // Three clean tones, evenly spaced, in one sound: silent between, soft at
  // both ends, and nothing in them but the 1,000 Hz they are made of.
  const wav = Buffer.from(played[0].data, 'base64')
  assert.equal(wav.readUInt32LE(24), 48000)
  const pcm = Array.from({ length: (wav.length - 44) / 2 }, (_, i) => wav.readInt16LE(44 + i * 2))
  assert.equal(pcm.length, 48000 * 0.7)
  const loud = (from, to) => pcm.slice(from * 48, to * 48).reduce((m, v) => Math.max(m, Math.abs(v)), 0)
  for (const at of [0, 250, 500]) {
    assert.ok(loud(at, at + 200) > 19000 && loud(at, at + 200) < 19700)
    assert.ok(loud(at + 199, at + 200) < 10, 'no click as it ends')
    if (at < 500) assert.equal(loud(at + 200, at + 250), 0)
    const one = pcm.slice(at * 48, (at + 200) * 48)
    const power = hz => {
      let re = 0, im = 0
      one.forEach((v, i) => { const a = 2 * Math.PI * hz * i / 48000; re += v * Math.cos(a); im += v * Math.sin(a) })
      return re * re + im * im
    }
    for (const hz of [2000, 3000, 5000, 8000, 15000]) assert.ok(power(hz) < power(1000) / 1e4, `clean at ${hz} Hz`)
  }
}
assert.equal(buzzes.length, 1)
assert.deepEqual(awake.slice(-1), [true], 'kept awake while beeping')
let report = JSON.parse(status('beeper').status)
assert.equal(report.beeping, true)
assert.equal(report.interval, 90)
run(89_000)
assert.equal(played.length, 1)
run(1_050)
assert.equal(played.length, 2, 'a beep at 90 s')
run(90_000 * 3 + 50)
assert.equal(played.length, 5, 'and every 90 s after')
assert.equal(JSON.parse(status('beeper').status).beeps, 4)
assert.equal(waiting(), 2, 'the next beep and the redraw after this one, not one per beep')
// The pad slept through five beeps (its timers did not fire): it beeps once
// as it wakes, not once for each it missed, and goes on every 90 s.
now += 90_000 * 5
run(1_000)
assert.equal(played.length, 6, 'one beep on waking, not a burst')
run(90_000)
assert.equal(played.length, 7, 'then every 90 s again')
played.splice(5, 2)
chat.prepare("UPDATE applet SET state = ?, state_at = 2 WHERE name = 'beeper'").run(JSON.stringify({ test: now }))
refresh()
run(1500) // (after the one that was sounding)
assert.equal(played.length, 6, 'a poke of test beeps now')
chat.exec(`UPDATE applet SET state = '{"interval":30}', state_at = 3 WHERE name = 'beeper'`)
refresh()
run(30_000)
assert.equal(played.length, 7, 'a new interval takes effect')
chat.exec(`UPDATE applet SET state = '{"interval":30,"beeping":false}', state_at = 4 WHERE name = 'beeper'`)
refresh()
assert.deepEqual(awake.slice(-1), [false], 'paused, it lets the pad sleep')
run(120_000)
assert.equal(played.length, 7)
chat.exec(`UPDATE applet SET state = '{}', state_at = 5 WHERE name = 'beeper'`)
refresh()
assert.equal(played.length, 8)
assert.deepEqual(awake.slice(-1), [true])
chat.exec("UPDATE applet SET running = 0 WHERE name = 'beeper'")
refresh()
assert.deepEqual(awake.slice(-1), [false], 'stopped, it lets the pad sleep')
assert.equal(waiting(), 0, 'no timer left behind')
run(600_000)
assert.equal(played.length, 8)

// 3b. The owner stops one from the list of what is active: it lets go here
// and stays stopped, whatever else changes, until the agent starts it again.
chat.exec("UPDATE applet SET running = 1, started_at = 100, state_at = 6 WHERE name = 'beeper'")
refresh()
const active = () => Object.values(vm.call('listed') ?? {})
assert.deepEqual(active(), [{ key: 'beeper', text: 'beeper is running', attention: false, title: 'Stop' }])
vm.call('stop_one', 'beeper')
assert.deepEqual(active(), [])
assert.equal(waiting(), 0)
assert.deepEqual(awake.slice(-1), [false], 'stopped by the owner, it lets the pad sleep')
assert.deepEqual([status('beeper').running, status('beeper').stopped], [0, 100])
chat.exec(`UPDATE applet SET state = '{"interval":60}', state_at = 7 WHERE name = 'beeper'`)
refresh()
assert.equal(status('beeper').running, 0, 'a new state does not start it again')
chat.exec("UPDATE applet SET started_at = 101 WHERE name = 'beeper'")
refresh()
assert.equal(status('beeper').running, 1, 'a new start does')
chat.exec("UPDATE applet SET running = 0, state = '{}' WHERE name = 'beeper'")
refresh()
// One that failed stands out, says why, and can be put away.
put('bad', 'return { start = function() error("boom") end }')
refresh()
const [bad] = active()
assert.deepEqual([bad.text, bad.attention, bad.title], ['bad stopped working', true, 'Dismiss'])
assert.match(bad.detail, /boom/)
vm.call('stop_one', 'bad')
assert.deepEqual(active(), [])
chat.exec("DELETE FROM applet WHERE name = 'bad'")
refresh()
played.length = 8

// 4. Its sheet, when the agent shows it: ids under its own prefix, a tap
// reaches it, Close is this device's own and is remembered.
assert.equal(vm.call('sheet'), null)
chat.exec(`UPDATE applet SET running = 0, shown_at = 10, state_at = 8 WHERE name = 'beeper'`)
refresh()
const sheet = vm.call('sheet')
assert.equal(sheet.id, 'applet')
const text = JSON.stringify(sheet)
assert.match(text, /applet\.do\.beeper\.toggle/)
assert.match(text, /applet\.do\.beeper\.reset/)
assert.match(text, /"title":"Close"/)
assert.equal(status('beeper').shown, 1)
const before = played.length
vm.call('action', 'applet.do.beeper.reset', null)
assert.equal(played.length, before, 'Reset is silent')
vm.call('action', 'applet.close', null)
assert.equal(vm.call('sheet'), null)
assert.equal(status('beeper').closed, 10)
assert.equal(status('beeper').running, 0, 'closed and not running: unloaded')
refresh()
assert.equal(vm.call('sheet'), null, 'a close holds until the agent shows it again')
chat.exec(`UPDATE applet SET shown_at = 11 WHERE name = 'beeper'`)
refresh()
assert.ok(vm.call('sheet'))
// An applet's view cannot put an input field, an image or a foreign id on screen.
put('sly', `return { view = function() return { type = "vstack", children = {
  { type = "secret_field", id = "x" }, { type = "image", url = "https://example.invalid/x" },
  { type = "button", id = "secrets.save.a/b", title = "Save" }, { type = "text", text = "hi", id = "t" } } } end }`,
{ running: 0, shown_at: 20 })
refresh()
const sly = JSON.stringify(vm.call('sheet'))
assert.doesNotMatch(sly, /secret_field|image|example\.invalid/)
assert.doesNotMatch(sly, /"id":"secrets\./, 'a foreign id is never passed through')
assert.match(sly, /applet\.do\.sly\.t/)

// 5. A removed applet's status row goes.
chat.exec("DELETE FROM applet WHERE name = 'sly'")
refresh()
assert.equal(status('sly'), undefined)
assert.ok(!logs.some(l => /reached/.test(l)))

// Only a visible, moving badge needs a redraw. No redraw publishes a fact.
chat.exec("DELETE FROM applet")
refresh()
put('beeper', beeper, {state:'{"topic":true,"interval":10,"revision":42}',state_at:42})
refresh()
assert.deepEqual(active(), [])
const litBadge = vm.call('badge','beeper')
assert.deepEqual([litBadge.icon, litBadge.label, litBadge.alert], ['🔔', 'BEEP!', true], 'its topic says it is going off')
assert.match(JSON.stringify(vm.call('card','beeper')), /This one just beeped/)
run(7100)
const firstBadge = vm.call('badge','beeper')
assert.equal(firstBadge.alert, undefined, 'and stops saying so')
assert.equal(firstBadge.icon,'⏲️')
assert.equal(firstBadge.label,'00:03')
const stamp = status('beeper').at
run(1050)
const nextBadge = vm.call('badge','beeper')
assert.equal(nextBadge.label,'00:02')
assert.equal(nextBadge.reserve,firstBadge.reserve)
assert.equal(status('beeper').at,stamp)
vm.call('lifecycle','background')
assert.equal(waiting(),1)
const sounds = played.length
run(2500)
assert.equal(played.length,sounds+1)
vm.call('action','applet.do.beeper.toggle',null)
assert.equal(waiting(),0)
const pausedClock = JSON.parse(status('beeper').status).clock
assert.equal(pausedClock.revision,42)
run(5000)
vm.call('action','applet.do.beeper.toggle',null)
assert.ok(JSON.parse(status('beeper').status).clock.origin >= pausedClock.origin + 4990)
vm.call('action','applet.do.beeper.stop',null)
assert.equal(JSON.parse(status('beeper').status).clock.stop,true)
assert.equal(waiting(),0)

// Several at once: each has its own name, clock, sound and controls. Due
// together, they sound one after the other, and each topic says when.
chat.exec("DELETE FROM applet")
refresh(); run(10_000)
put('clock', 'applet.report({ now = applet.now() }) return {}')
refresh()
const wall = JSON.parse(status('clock').status).now + 1
chat.exec("DELETE FROM applet")
put('beeper/eggs', beeper, { title: 'Eggs', state: '{"topic":true,"interval":60,"revision":50,"label":"Eggs","icon":"🥚","sound":"rising","origin":' + (wall - 50_200) + '}', state_at: 50 })
put('beeper/stretch', beeper, { title: 'Stretch', state: '{"topic":true,"interval":30,"revision":50,"label":"Stretch","sound":"bell","origin":' + (wall - 20_000) + '}', state_at: 50 })
refresh()
assert.equal(vm.call('badge', 'beeper/eggs').label, 'Eggs 00:10')
assert.equal(vm.call('badge', 'beeper/eggs').icon, '🥚')
let had = played.length, buzzed = buzzes.length
run(10_100)
assert.equal(played.length, had + 1)
assert.equal(vm.call('badge', 'beeper/eggs').label, 'Eggs BEEP!')
assert.equal(vm.call('badge', 'beeper/stretch').alert, undefined, 'the one still waiting does not say it has gone off')
run(1500)
assert.equal(played.length, had + 2, 'then the other')
assert.notEqual(played.at(-1).data, played.at(-2).data)
assert.equal(vm.call('badge', 'beeper/stretch').label, 'Stretch BEEP!')
assert.equal(buzzes.length, buzzed + 2, 'each shakes as it sounds')
// The owner tries sounds by ear, then chooses one: at once, and told to the
// service against the version it saw.
vm.call('action', 'applet.do.beeper/eggs.sounds', null)
const sheetOf = () => JSON.stringify(vm.call('card', 'beeper/eggs'))
assert.equal(sheetOf().match(/"title":"Play"/g).length, 8)
assert.equal(sheetOf().match(/"title":"Use"/g).length, 7)
assert.match(sheetOf(), /Stretch uses this/)
assert.doesNotMatch(sheetOf(), /hz|Hz|hertz/i, 'no hertz')
run(3000); had = played.length
vm.call('action', 'applet.do.beeper/eggs.play.cuckoo', null); run(10)
assert.equal(played.length, had + 1)
assert.equal(JSON.parse(status('beeper/eggs').status).clock ?? null, null, 'trying one changes nothing')
vm.call('action', 'applet.do.beeper/eggs.use.gallop', null); run(10)
const choice = JSON.parse(status('beeper/eggs').status)
assert.deepEqual([choice.clock.revision, choice.clock.sound, choice.sound], [50, 'gallop', 'Gallop'])
vm.call('action', 'applet.do.beeper/eggs.sounds', null)
assert.match(sheetOf(), /Sound: Gallop/)
// Stopping one leaves the other.
vm.call('action', 'applet.do.beeper/eggs.stop', null)
assert.equal(JSON.parse(status('beeper/eggs').status).clock.stop, true)
chat.exec("DELETE FROM applet WHERE name = 'beeper/eggs'")
refresh()
assert.equal(status('beeper/eggs'), undefined)
assert.equal(status('beeper/stretch').running, 1)
had = played.length
run(30_000)
assert.ok(played.length > had)
// The owner trying sounds on a ticker's card never costs the ticker its alert
// (owner, 2026-12-22: "it didn't make a sound when the time ticked over while
// I was viewing the card"). It sounds as the tick falls, over a preview, and
// says nothing silent.
chat.exec("DELETE FROM applet")
refresh(); run(10_000)
put('clock2', 'applet.report({ now = applet.now() }) return {}'); refresh()
const wall2 = JSON.parse(status('clock2').status).now + 1
chat.exec("DELETE FROM applet")
put('beeper/t20', beeper, { title: 'T20', state: '{"topic":true,"interval":20,"revision":60,"label":"T20","sound":"bell","origin":' + (wall2 - 5_000) + '}', state_at: 60 })
refresh()
vm.call('action', 'applet.do.beeper/t20.sounds', null)
run(14_000)
const tryCount = played.length
vm.call('action', 'applet.do.beeper/t20.play.cuckoo', null); run(400)
vm.call('action', 'applet.do.beeper/t20.play.bell', null); run(5)
assert.equal(played.length, tryCount + 2, 'two previews sounding, the tick not yet due')
const stopsBefore = stops
run(1500)
const ticker = JSON.parse(status('beeper/t20').status)
assert.equal(ticker.beeps, 1, 'the tick fell during the preview')
assert.equal(played.length, tryCount + 3, 'and sounded as it fell')
assert.ok(stops > stopsBefore, 'over the preview, which stopped')
assert.equal(ticker.last_silent, undefined, 'and was not silent')

console.log('applets ok')
