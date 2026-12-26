// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// One drive's record of what "Hey Jevons" heard (wakedrive.luau): it begins with car mode, ends
// with it, never begins again, and its words go a week after they were said or an hour after
// they were read.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'
import { deviceFacts } from './replica.mjs'

const source = name => readFileSync(new URL('../../padmod/bundle/' + name + '.luau', import.meta.url), 'utf8')
const START = Date.UTC(2026, 11, 26, 8) / 1000

// `device`: the database an earlier run of the app left.
async function harness({ device, at = START, read = [] } = {}) {
  const facts = deviceFacts(undefined, device)
  const h = { now: at, specs: [], logs: [], timers: new Map(), next: 1, rows: facts.query, db: facts.db, read,
    audio: { mode: 'normal', speech: { usage: 'media', outputs: ['bluetooth_a2dp'] } } }
  const api = {
    ...facts.host,
    chat_query: sql => sql.includes('wake_drive_read') ? h.read : [],
    phrases: s => { if (s) h.specs.push(s); return { on: true, patterns: true, busy: true } },
    rehear: cb => { h.rehear = cb; return null },
    confirm_phrase: () => false,
    now: () => h.now,
    event: (...a) => { h.logs.push(JSON.stringify(a)); return null },
    log: (...a) => { h.logs.push(JSON.stringify(a)); return null },
    after: (delay, fn) => { const t = h.next++; h.timers.set(t, { delay, fn }); return t },
    cancel: t => { h.timers.delete(t); return null },
    invalidate: () => null,
    facts: () => h.audio,
    watch: () => true,
  }
  h.vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
  h.vm.load({
    ears: source('ears'), phrase: source('phrase'), owner: source('owner'), acknowledge: source('acknowledge'),
    facts: source('facts'), json: source('json'), wakedrive: source('wakedrive'),
    state: 'return { chat = {}, platform = "android", app_name = "Jevons" }',
    system: 'return { has = function() return true end, on = function(_, fn) require("probe_route").fn = fn return true end }',
    probe_route: 'return {}',
    clock: 'local M = {} function M.wall_ms() return math.floor(host.now() * 1000) end M.choice_ms = M.wall_ms function M.uptime() return host.now() end return setmetatable(M, { __index = function() return function() return 0 end end })',
    car: 'local M = { up = false } function M.on() return M.up end return M',
    voice: 'return { transcribing = function() return false end, talk = function() return true end, phase = function() return "idle" end }',
    turn: 'return {}',
    liveloc: 'return { take = function() return false end }',
    probe: `
local car, ears, wakedrive = require("car"), require("ears"), require("wakedrive")
return {
  car = function(on) car.up = on car.mode_changed(on) end,
  stretch = function(s) wakedrive.stretch(s) end,
  car_mic = function(i) wakedrive.car_mic(i) end,
  route = function() require("probe_route").fn({}) end,
  phrase = function(ev) ears.on_phrase(ev) end,
  sync = function() ears.sync() wakedrive.sync() end,
}`,
  }, 'probe')
  for (const [t, { delay, fn }] of [...h.timers]) if (delay === 0) { h.timers.delete(t); h.vm.invoke(fn) }
  h.vm.call('sync')
  h.say = (readings, more = {}) => h.vm.call('stretch', {
    at: h.now * 1000, ms: 1300, answer_ms: 210, ended: 'quiet', busy: false, readings, written: readings, partials: '300 hey', match: 'none',
    matched: '', said: '', near: '', trouble: '', mic: 'lab', level: 900, peak: 2000, room: 300, room_after: 310, ...more })
  h.asked = () => h.specs.at(-1).account === true
  h.kept = () => h.rows('SELECT * FROM wake_stretch ORDER BY at', [])
  h.drive = () => h.rows('SELECT * FROM wake_drive', [])[0]
  h.run = delay => { for (const [t, x] of [...h.timers]) if (x.delay === delay) { h.timers.delete(t); h.vm.invoke(x.fn) } }
  return h
}

{
  const h = await harness()
  assert.equal(h.asked(), false, 'nothing is told of outside car mode')
  h.say('private talk at home')
  assert.equal(h.kept().length, 0, 'and nothing is kept')

  h.vm.call('car', true)
  assert.equal(h.asked(), true)
  h.now += 5
  h.say('hey seven')
  h.now += 5
  // A near miss: the module hears of it first, then of its stretch, then the Mac answers.
  h.vm.call('phrase', { near: true, id: 'wake' })
  h.say('hey evans', { match: 'near', said: 'hey evans', near: 'asked' })
  assert.equal(h.kept()[1].checked, 'asked, no answer yet')
  h.vm.invoke(h.rehear, { text: 'Hey Evan', ms: 3 })
  assert.equal(h.kept()[1].checked, 'ran, not the phrase: Hey Evan')
  h.now += 5
  h.say('', { match: '', trouble: 'the recogniser made out no words' })
  // The car refuses voice recognition: speech goes over the call link, and comes back from it.
  h.vm.call('car_mic', { route: 'call', reason: 'the phone refused voice recognition', how: '', asked: 'BluetoothHeadset.startVoiceRecognition answered false' })
  h.audio = { mode: 'normal', route: { type: 'bluetooth_sco' }, speech: { usage: 'voice_communication', outputs: ['bluetooth_sco'] } }
  h.vm.call('route')
  h.vm.call('route')
  h.audio = { mode: 'normal', speech: { usage: 'media', outputs: ['bluetooth_a2dp'] } }
  h.run(1)
  const routes = h.rows('SELECT what, detail FROM wake_route ORDER BY pk', []).map(r => r.what + ': ' + r.detail)
  assert.equal(routes.length, 4, routes.join('\n'))
  assert.match(routes[0], /^audio: speech goes to bluetooth_a2dp as media, communication device none, audio mode normal, Jevons idle, hands-free off$/)
  assert.equal(routes[1], 'car mic: call link instead: the phone refused voice recognition. BluetoothHeadset.startVoiceRecognition answered false')
  assert.match(routes[2], /^audio: onto the call link: speech goes to bluetooth_sco as voice_communication, communication device bluetooth_sco/)
  assert.match(routes[3], /^audio: back from the call link: speech goes to bluetooth_a2dp/)
  const [first, , last] = h.kept()
  assert.deepEqual([first.readings, first.match, first.ms, first.level, first.room, first.partials], ['hey seven', 'none', 1300, 900, 300, '300 hey'])
  assert.equal(last.trouble, 'the recogniser made out no words')

  h.vm.call('car', false)
  assert.equal(h.asked(), false, 'the host is asked to stop with car mode')
  h.say('after the drive')
  assert.equal(h.kept().length, 3)
  assert.equal(h.drive().why, 'car mode ended')
  assert.ok(h.drive().ended_at > 0)
  h.vm.call('car', true)
  assert.equal(h.asked(), false, 'one drive: the next is not recorded')
  h.say('the next drive')
  assert.equal(h.kept().length, 3)
  assert.ok(!h.logs.some(l => l.includes('could not')), h.logs.join('\n'))
  for (const word of ['seven', 'evans', 'Evan"', 'private', 'made out'])
    assert.ok(!h.logs.some(l => l.includes(word)), `${word} is in a log`)

  // After a restart as well.
  const again = await harness({ device: h.db, at: h.now + 3600 })
  again.vm.call('car', true)
  assert.equal(again.asked(), false)
  // Read on the Mac: the words go at the time it names, and not before.
  again.read = [{ drive: '2026-12-25', forget_at: (again.now + 60) * 1000 }]
  again.vm.call('sync')
  assert.equal(again.kept().length, 3)
  again.now += 62
  again.run(61)
  assert.equal(again.kept().length, 0, 'gone once read')
  assert.equal(again.rows('SELECT * FROM wake_route', []).length, 0, 'and the routes with them')
  assert.ok(again.drive().forgotten_at > 0)
}

{ // A week later, unread, by its own timer.
  const h = await harness()
  h.vm.call('car', true)
  h.say('hey jeevan')
  h.vm.call('car', false)
  h.vm.call('sync')
  h.now += 7 * 86400 - 10
  h.run(3600)
  assert.equal(h.kept().length, 1)
  h.now += 20
  h.run(3600)
  assert.equal(h.kept().length, 0)
}

{ // Car mode put on and off with nothing heard is not the drive.
  const h = await harness()
  h.vm.call('car', true)
  h.vm.call('car', false)
  assert.equal(h.drive(), undefined)
  h.vm.call('car', true)
  assert.equal(h.asked(), true)
  // The app restarts mid-drive (an update): the same drive goes on.
  h.say('one')
  const soon = await harness({ device: h.db, at: h.now + 100 })
  soon.vm.call('car', true)
  soon.say('two')
  assert.equal(soon.kept().length, 2)
  // It dies there. The next day's drive is another one.
  const next = await harness({ device: soon.db, at: soon.now + 86400 })
  next.vm.call('car', true)
  assert.equal(next.asked(), false)
  assert.equal(next.drive().why, 'the app stopped during the drive')
}

{ // The agreement lapses.
  const h = await harness({ at: Date.UTC(2027, 0, 9) / 1000 })
  h.vm.call('car', true)
  assert.equal(h.asked(), false)
  assert.equal(h.drive(), undefined)
}
// A stretch the recogniser made no words of: levels and the microphone only.
const hush = (h, match = '') => h.say('', { written: '', partials: '', match, trouble: match ? '' : 'the recogniser made out no words' })

{ // 2026-12-26 10:00: 52 s in car mode, four stretches, no words. That is not the drive.
  const h = await harness()
  h.vm.call('car', true)
  hush(h, 'none')
  for (let i = 0; i < 3; i++) { h.now += 12; hush(h) }
  h.vm.call('car', false)
  assert.equal(h.drive().why, 'no words heard (car mode ended)')
  h.now += 7 * 3600
  h.vm.call('car', true)
  assert.equal(h.asked(), true, 'a time with no words does not end the recording')
  assert.equal(h.drive().ended_at, 0)
  assert.equal(h.drive().began_at, h.now * 1000)
  assert.equal(h.kept().length, 4, 'and its levels are kept beside the next')
  h.now += 5
  h.say('hey seven')
  h.vm.call('car', false)
  assert.equal(h.drive().why, 'car mode ended')
  h.vm.call('car', true)
  assert.equal(h.asked(), false, 'a time with words is the drive')
  // Its words going does not make it wordless again.
  h.now += 7 * 86400 + 1
  h.vm.call('sync')
  assert.equal(h.kept().length, 0)
  h.vm.call('car', false)
  h.vm.call('car', true)
  assert.equal(h.asked(), false)
}

{ // Words of any sort, or a wake or near miss, make it the drive.
  for (const [readings, more] of [['', { written: 'radio', partials: '' }], ['', { written: '', partials: '300 hey' }], ['', { written: '', partials: '', match: 'near' }], ['', { written: '', partials: '', match: 'matched' }]]) {
    const h = await harness()
    h.vm.call('car', true)
    h.say(readings, more)
    h.vm.call('car', false)
    h.vm.call('car', true)
    assert.equal(h.asked(), false, JSON.stringify(more))
  }
}

{ // The record an earlier bundle ended as the drive, with no words in it: it blocks nothing.
  const old = await harness()
  old.vm.call('car', true)
  hush(old, 'none')
  old.vm.call('car', false)
  old.db.exec("UPDATE wake_drive SET why = 'car mode ended'")
  const h = await harness({ device: old.db, at: old.now + 3600 })
  assert.equal(h.drive().why, 'no words heard (car mode ended)', 'said so at once, for `jevons pad heard`')
  h.vm.call('car', true)
  assert.equal(h.asked(), true)
}

{ // A wordless time cut off by the app stopping: the next one is recorded.
  const h = await harness()
  h.vm.call('car', true)
  hush(h)
  const next = await harness({ device: h.db, at: h.now + 86400 })
  next.vm.call('car', true)
  assert.equal(next.asked(), true)
  assert.equal(next.drive().ended_at, 0)
}

{ // Wordless times never fill the record: the oldest make way. Words that fill it end it.
  const h = await harness()
  h.vm.call('car', true)
  hush(h)
  const fill = readings => h.db.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 2998)
    INSERT INTO wake_stretch (drive, at, ms, answer_ms, ended, busy, readings, written, partials, match, matched, said, trouble, near, checked, mic, level, peak, room, room_after)
    SELECT '2026-12-25', ${h.now * 1000} + i, 1, 1, '', 0, '${readings}', '', '', '', '', '', '', '', '', '', 0, 0, 0, 0 FROM n`)
  fill('')
  h.now += 10
  hush(h)
  assert.equal(h.asked(), true, 'still recording')
  assert.ok(h.kept().length < 3000)
  h.db.exec('DELETE FROM wake_stretch')
  h.say('one')
  fill('radio')
  h.now += 10
  h.say('two')
  assert.equal(h.asked(), false)
  assert.equal(h.drive().why, 'the record is full')
}

console.log('wake drive: ok')
