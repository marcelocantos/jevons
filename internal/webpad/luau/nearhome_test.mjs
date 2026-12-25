// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// "tell my wife when I'm 5 minutes from home" on the pad (nearhome.luau):
// which words start and stop a watch, that only a phone that can watch
// starts one, what it writes (a watch and one end, never a position), and
// what the owner is told. The estimate itself is nearing_test.mjs; the
// service's side is internal/service/near_home_test.go.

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
modules.nearhometest = `
local nearhome = require("nearhome")
local practice = require("practice")
local S = require("state")
local app = {}
function app.parse(text) return nearhome.parse(text) end
function app.take(text) S.toast = nil; local took = nearhome.take(text); return { took = took, toast = S.toast } end
function app.sync() S.toast = nil; practice.sync(); nearhome.sync(); return S.toast end
function app.fix(ev) S.toast = nil; nearhome.on_fix(ev); return S.toast end
function app.action(id) S.toast = nil; return { took = nearhome.action(id), toast = S.toast } end
function app.problem() local why = nearhome.problem() return why end
function app.card(id) return nearhome.card(id) end
return app`

const chatDDL = readFileSync(new URL('../../service/chat.sql', import.meta.url), 'utf8')
const practiceDDL = readFileSync(new URL('../../service/practice.sql', import.meta.url), 'utf8')
const HOME = { north: 10000, east: 20000, radius: 200 } // thousandths of a degree; nowhere
const METRES = 111195
const at = (x, y) => ({ lat: 10 + y / METRES, lon: 20 + x / (METRES * Math.cos(10 * Math.PI / 180)) })

// One pad: its own facts, the chat rows the Mac would write, a clock the
// test moves, and (on a phone) the host's fix watch.
async function pad({ phone = true, device = deviceFacts(), chat = new DatabaseSync(':memory:'), home = true, t0 = 1000 } = {}) {
  if (!chat.prepare("SELECT 1 FROM sqlite_master WHERE name = 'near_home_note'").get()) {
    chat.exec(practiceDDL)
    chat.exec(chatDDL.match(/CREATE TABLE near_home_note \([^;]+;/)[0])
  }
  const p = { device, chat, t: t0, watches: [], rate: 0, refuse: '' }
  const api = {
    ...device.host,
    chat_query: (sql, args) => chat.prepare(sql).all(...(Array.isArray(args) ? args : [])).map((r) => ({ ...r })),
    after: () => 1, cancel: () => {}, now: () => follow(p.t), invalidate: () => {},
    region_watch: () => 'off', fix_burst: () => '',
  }
  if (phone) {
    api.random_bytes = (n) => Array.from({ length: n }, (_, i) => (i * 37 + p.watches.length * 11 + 5) % 256)
    api.fix_watch = (seconds, every) => {
      p.watches.push([Math.round(seconds), every]) // the clock moves a millisecond a reading
      if (seconds > 0 && p.refuse) return p.refuse
      p.rate = seconds > 0 ? every : 0
      return ''
    }
  }
  p.vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
  p.vm.load(modules, 'nearhometest')
  p.vm.call('sync')
  if (home) {
    device.db.prepare("INSERT OR REPLACE INTO practice_observation(kind,name,epoch,at,value) VALUES('place','home',0,1,?)").run(JSON.stringify(HOME))
    p.vm.call('sync')
  }
  p.rows = (table) => device.query('SELECT * FROM ' + table)
  p.take = (text) => p.vm.call('take', text)
  p.fix = (x, y, acc = 8) => { const out = p.vm.call('fix', { at: p.t, age: 0.5, acc, ...at(x, y) }); return out }
  // Drives a straight road to home at a steady speed, giving the fixes the
  // pad asked for, until it stops asking or the car is home.
  p.drive = (from, speed) => {
    let d = from
    const toasts = []
    while (p.rate > 0 && d > 0) {
      const toast = p.fix(0, d)
      if (toast) toasts.push(toast.text)
      if (p.rate === 0) break
      p.t += p.rate
      d = Math.max(0, d - speed * p.rate)
    }
    return { left: d, toasts }
  }
  // What the Mac shows of a watch.
  p.mac = (id, fields = {}) => {
    const w = device.query('SELECT * FROM near_home_watch WHERE arm_id = ?', [id])[0] ?? { armed_at: 1, expires_at: 2 }
    const row = { device_id: 'phone', words: 'I am about 5 minutes from home.', armed_at: w.armed_at, expires_at: w.expires_at,
      ended_at: 0, reason: '', warning: '', attempted_at: 0, finished_at: 0, problem: '', ...fields }
    chat.prepare('DELETE FROM near_home_note WHERE arm_id = ?').run(id)
    chat.prepare(`INSERT INTO near_home_note (arm_id, device_id, words, armed_at, expires_at, ended_at, reason, warning, attempted_at, finished_at, problem)
      VALUES (?,?,?,?,?,?,?,?,?,?,?)`).run(id, row.device_id, row.words, row.armed_at, row.expires_at, row.ended_at, row.reason, row.warning, row.attempted_at, row.finished_at, row.problem)
    return p.vm.call('sync')
  }
  return p
}

// The words.
{
  const p = await pad()
  const arm = [
    "tell my wife when I'm 5 minutes from home",
    'Tell my wife when I’m five minutes from home.',
    'Hey Jevons, tell my wife when I am about 5 minutes from home please',
    "let my wife know when I'm 5 minutes away",
    "Send my wife a note to say when I'm 5 minutes from home",
    "text my wife when I'm five mins from home",
    "message my wife once I'm 5 minutes out",
    "notify my wife when I'm 5min from home",
    "When I'm 5 minutes from home, tell my wife",
    "can you tell my wife when I'm nearly home",
    "let my wife know when we're almost home",
  ]
  for (const words of arm) assert.equal(p.vm.call('parse', words), 'arm', words)
  for (const words of ["tell my wife when I'm 10 minutes from home", "let my wife know when I'm two minutes away"]) {
    assert.equal(p.vm.call('parse', words), 'other', words)
  }
  const disarm = [
    "don't tell my wife", "Don’t tell my wife when I’m 5 minutes from home", 'do not text my wife',
    'cancel the note to my wife', 'stop the message to my wife', 'stop telling my wife', "never mind telling my wife when I'm nearly home",
    "don't let my wife know",
  ]
  for (const words of disarm) assert.equal(p.vm.call('parse', words), 'disarm', words)
  // What a recogniser adds is no part of the command: a dash, an ellipsis, a full stop, a curly
  // apostrophe, spaces about it (2026-12-22, "This is my home—").
  for (const [words, want] of [
    ["tell my wife when I'm 5 minutes from home—", 'arm'], ["Tell my wife when I’m 5 minutes from home…", 'arm'],
    ["tell my wife when I'm 5 minutes from home.", 'arm'], ['  tell my wife when I’m 5 minutes from home  ', 'arm'],
    ["tell my wife when I'm 5 minutes from home – ", 'arm'], ["“Tell my wife when I'm 5 minutes from home”", 'arm'],
    ["Um, tell my wife when I'm 5 minutes from home", 'arm'],
    ["don’t tell my wife", 'disarm'], ["Don’t tell my wife—", 'disarm'], ["don't tell my wife…", 'disarm'],
    ["don't tell my wife.", 'disarm'], ['   don’t tell my wife   ', 'disarm'], ["Don't tell my wife -", 'disarm'],
  ]) assert.equal(p.vm.call('parse', words), want, words)
  // Still exact: the same words with more said beside them are a message.
  for (const words of ["don't tell my wife—or my mother", "tell my wife when I'm 5 minutes from home… and that I love her"]) {
    assert.equal(p.vm.call('parse', words), null, words)
  }
  // Not this: someone else, somewhere else, words of the owner's own for
  // her, or anything said beside the phrase. These go on as a message.
  const other = [
    "tell my mother when I'm 5 minutes from home", "tell my wife when I'm 5 minutes from work", 'tell my wife I love her',
    "tell my wife when I'm 5 minutes from home and that I love her", "tell my wife I'm 5 minutes from home",
    "tell my wife when I'm 5 minutes from home http://example.com", 'cancel the message', 'when am I 5 minutes from home',
    "should I tell my wife when I'm 5 minutes from home?", "tell my wife when I'm 5 hours from home", '',
  ]
  for (const words of other) {
    assert.equal(p.vm.call('parse', words), null, words)
    assert.equal(p.take(words).took, false, words)
  }
  assert.equal(p.rows('near_home_watch').length, 0)
  assert.deepEqual(p.watches, [])
  // Another number is refused in words, and is not a message either.
  const ten = p.take("tell my wife when I'm 10 minutes from home")
  assert.equal(ten.took, true)
  assert.match(ten.toast.text, /Only “5 minutes from home”/)
  assert.equal(p.rows('near_home_watch').length, 0)
}

// A pad that cannot watch (the Mac, a browser) starts nothing, and says where to say it.
{
  const p = await pad({ phone: false })
  const said = p.take("tell my wife when I'm 5 minutes from home")
  assert.equal(said.took, true)
  assert.deepEqual(said.toast, { text: 'Say that on your phone.', error: true })
  assert.equal(p.rows('near_home_watch').length, 0)
}

// Home not named yet: nothing starts, and the owner is told what to say.
{
  const p = await pad({ home: false })
  const said = p.take("tell my wife when I'm 5 minutes from home")
  assert.match(said.toast.text, /this is home/)
  assert.equal(said.toast.error, true)
  assert.equal(p.rows('near_home_watch').length, 0)
  assert.deepEqual(p.watches, [])
}

// Location the phone may not use: nothing starts.
{
  const p = await pad()
  p.refuse = 'Allow precise location'
  const said = p.take("tell my wife when I'm 5 minutes from home")
  assert.deepEqual(said.toast, { text: 'Your wife will not be told. Allow precise location.', error: true })
  assert.equal(p.rows('near_home_watch').length, 0)
}

// The drive home: a watch, a quiet word that it is on, one "near" at about
// five minutes, and then no more fixes asked for.
{
  const p = await pad()
  const said = p.take("Tell my wife when I'm 5 minutes from home")
  assert.deepEqual(said.toast, { text: 'Your wife will be told when you are about 5 minutes from home.', error: false })
  const [w] = p.rows('near_home_watch')
  assert.match(w.arm_id, /^[A-Za-z0-9_-]{22}$/)
  assert.equal(w.expires_at - w.armed_at, 4 * 60 * 60 * 1000)
  assert.deepEqual(p.watches, [[4 * 60 * 60, 10]])
  // Said again: the same watch.
  assert.match(p.take("tell my wife when I'm 5 minutes from home").toast.text, /already/)
  assert.equal(p.rows('near_home_watch').length, 1)

  const speed = 14
  const { left, toasts } = p.drive(12000, speed)
  assert.deepEqual(toasts, [], 'nothing is said while driving')
  const ends = p.rows('near_home_end')
  assert.equal(ends.length, 1)
  assert.equal(ends[0].arm_id, w.arm_id)
  assert.equal(ends[0].reason, 'near')
  // 1.5 km of streets at 9 m/s and the rest at 12: about five minutes.
  const minutes = (Math.min(left, 1500) / 9 + Math.max(0, left - 1500) / 12) / 60
  assert.ok(minutes > 4 && minutes < 5.5, `told with ${minutes.toFixed(1)} minutes to go`)
  assert.deepEqual(p.watches.at(-1), [0, 0])
  assert.ok(p.watches.some(([, every]) => every > 10), 'far from home it looks less often')
  assert.ok(p.watches.length < 12, 'the rate changes in steps: ' + JSON.stringify(p.watches))
  // A fix that was already on its way changes nothing.
  p.fix(0, left - 100)
  p.fix(0, 50)
  assert.equal(p.rows('near_home_end').length, 1)
  // No position is written anywhere on the device.
  const all = JSON.stringify(p.device.db.prepare("SELECT name FROM sqlite_master WHERE type = 'table' AND name LIKE 'near_home%'").all()
    .map(({ name }) => p.device.db.prepare('SELECT * FROM ' + name).all()))
  assert.doesNotMatch(all, /10\.\d{3}|20\.\d{3}|lat|lon/)

  // The Mac says she was told: a quiet word, once.
  assert.equal(p.vm.call('problem'), null)
  assert.equal(p.mac(w.arm_id, { ended_at: 5, reason: 'near', attempted_at: 5 }), null, 'sending is not yet an answer')
  assert.deepEqual(p.mac(w.arm_id, { ended_at: 5, reason: 'near', attempted_at: 5, finished_at: 6 }),
    { text: 'Your wife was told you are about 5 minutes from home.', error: false })
  assert.equal(p.vm.call('sync'), null)
  assert.equal(p.vm.call('problem'), null)
  // The next drive needs the words again.
  p.t += 3600
  assert.equal(p.vm.call('sync'), null)
  assert.equal(p.rate, 0)
}

// The Mac says she was not told: the owner is told, and it stays until dismissed.
{
  const p = await pad()
  p.take("tell my wife when I'm 5 minutes from home")
  const [w] = p.rows('near_home_watch')
  p.drive(6000, 14)
  assert.equal(p.rows('near_home_end')[0].reason, 'near')
  const toast = p.mac(w.arm_id, { ended_at: 5, reason: 'near', attempted_at: 5, finished_at: 6, problem: 'Choose your wife at the Mac first. It is a one-time step.' })
  assert.deepEqual(toast, { text: 'Your wife was not told. Choose your wife at the Mac first. It is a one-time step.', error: true })
  assert.match(p.vm.call('problem'), /^Your wife was not told\. Choose your wife/)
  assert.equal(p.vm.call('action', 'nearhome.dismiss').took, true)
  assert.equal(p.vm.call('problem'), null)
}

// The Mac never answers (no signal on the road): after two and a half minutes the pad says so.
{
  const p = await pad()
  p.take("tell my wife when I'm 5 minutes from home")
  p.drive(6000, 14)
  assert.equal(p.rows('near_home_end')[0].reason, 'near')
  p.t += 149
  assert.equal(p.vm.call('problem'), null)
  p.t += 2
  assert.equal(p.vm.call('problem'), 'Your phone has not heard back from the Mac. Your wife may not have been told.')
  p.vm.call('action', 'nearhome.dismiss')
  assert.equal(p.vm.call('problem'), null)
}

// Called off by words: one end, "cancelled", and nothing more is watched.
{
  const p = await pad()
  p.take("tell my wife when I'm 5 minutes from home")
  assert.deepEqual(p.take("don't tell my wife").toast, { text: 'Your wife will not be told.', error: false })
  assert.equal(p.rows('near_home_end')[0].reason, 'cancelled')
  assert.equal(p.rate, 0)
  p.fix(0, 2000)
  p.t += 60
  p.fix(0, 1200)
  assert.equal(p.rows('near_home_end').length, 1)
  assert.match(p.take("don't tell my wife").toast.text, /No note to your wife is waiting/)
}

// Called off from another pad, by the button under the Mac's topic. That
// pad writes only "cancelled"; the phone sees the Mac's row and stops.
{
  const chat = new DatabaseSync(':memory:')
  const phone = await pad({ chat })
  phone.take("tell my wife when I'm 5 minutes from home")
  const [w] = phone.rows('near_home_watch')
  phone.mac(w.arm_id)
  const desk = await pad({ phone: false, chat })
  assert.equal(desk.vm.call('card', w.arm_id).id, 'nearhome.cancel.' + w.arm_id)
  assert.deepEqual(desk.vm.call('action', 'nearhome.cancel.' + w.arm_id), { took: true, toast: { text: 'Your wife will not be told.', error: false } })
  assert.deepEqual(desk.rows('near_home_end').map((r) => [r.arm_id, r.reason]), [[w.arm_id, 'cancelled']])
  assert.equal(desk.vm.call('card', w.arm_id).text, 'Cancelling…')
  assert.equal(phone.rate, 10)
  phone.mac(w.arm_id, { ended_at: 9, reason: 'cancelled' })
  assert.equal(phone.rate, 0)
  assert.equal(phone.rows('near_home_end')[0].reason, 'cancelled')
  assert.equal(desk.vm.call('card', w.arm_id), null)
  // And by words there: "don't tell my wife" on the desk cancels a waiting one.
  phone.take("tell my wife when I'm 5 minutes from home")
  const again = phone.rows('near_home_watch').at(-1)
  phone.mac(again.arm_id)
  assert.equal(desk.take("don't tell my wife").toast.text, 'Your wife will not be told.')
  assert.ok(desk.rows('near_home_end').some((r) => r.arm_id === again.arm_id && r.reason === 'cancelled'))
}

// Asked at home: off at the first fix, as "home".
{
  const p = await pad()
  p.take("tell my wife when I'm 5 minutes from home")
  p.fix(20, -30)
  assert.equal(p.rows('near_home_end')[0].reason, 'home')
  assert.equal(p.rate, 0)
}

// Home before five minutes could be judged (GPS came late): "arrived", and she is not told.
{
  const p = await pad()
  p.take("tell my wife when I'm 5 minutes from home")
  p.fix(0, 900)
  p.t += 400
  p.fix(0, 40)
  assert.equal(p.rows('near_home_end')[0].reason, 'arrived')
}

// The host loses location: "blocked", said and kept on the pad.
{
  const p = await pad()
  p.take("tell my wife when I'm 5 minutes from home")
  const toast = p.vm.call('fix', { end: 'Location unavailable' })
  assert.deepEqual(toast, { text: 'Your phone could not use its location. Your wife will not be told.', error: true })
  assert.equal(p.rows('near_home_end')[0].reason, 'blocked')
  assert.match(p.vm.call('problem'), /could not use its location/)
}

// The host's own deadline with time still on the watch: asked for again.
{
  const p = await pad()
  p.take("tell my wife when I'm 5 minutes from home")
  p.t += 600
  assert.equal(p.vm.call('fix', { end: 'ended' }), null)
  assert.equal(p.rows('near_home_end').length, 0)
  assert.deepEqual(p.watches.at(-1), [4 * 3600 - 600, 10])
}

// Four hours pass: the watch is over, with nothing sent.
{
  const p = await pad()
  p.take("tell my wife when I'm 5 minutes from home")
  p.fix(0, 30000)
  p.t += 4 * 3600 + 1
  p.fix(0, 3000)
  assert.equal(p.rows('near_home_end')[0].reason, 'expired')
  assert.equal(p.rate, 0)
}

// The app was stopped mid-watch: the next start watches again, the same watch.
{
  const device = deviceFacts(), chat = new DatabaseSync(':memory:')
  const first = await pad({ device, chat })
  first.take("tell my wife when I'm 5 minutes from home")
  const [w] = first.rows('near_home_watch')
  const second = await pad({ device, chat })
  assert.equal(second.rate, 10)
  assert.equal(second.watches.length, 1)
  second.drive(6000, 14)
  assert.deepEqual(second.rows('near_home_end').map((r) => [r.arm_id, r.reason]), [[w.arm_id, 'near']])
}

// The Mac refused the watch (this is not the phone it takes one from): off, and said.
{
  const p = await pad()
  p.take("tell my wife when I'm 5 minutes from home")
  const [w] = p.rows('near_home_watch')
  const toast = p.mac(w.arm_id, { ended_at: 3, reason: 'refused' })
  assert.match(toast.text, /Only your words at your own phone/)
  assert.equal(p.rate, 0)
  assert.equal(p.rows('near_home_end').length, 1)
}

console.log('nearhome_test: ok')
