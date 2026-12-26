// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Car mode (🎯T1485): on only while charging wirelessly AND connected to a
// car the device was told is the owner's; either alone is not enough, and
// it outlasts the end of either by a grace period. A car stereo is a car by
// itself; a hands-free kit (a headset says it is one) only when the owner
// switched it on, a choice kept on sqlpipe under an opaque id and the device's name, never its address.
// Addresses are never logged. The media button starts a turn, the
// audio is asked for only while a reply is said, and a reply yields to
// whatever else asks for the sound.
//
// The addresses below are made up (locally administered).

import assert from 'node:assert/strict'
import { createHmac } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'
import { deviceFacts } from './replica.mjs'
import { follower } from './wallclock.mjs'

const source = name => readFileSync(new URL('../../padmod/bundle/' + name + '.luau', import.meta.url), 'utf8')

const CAR = '02:00:00:AA:BB:01'
const OTHER_CAR = '02:00:00:AA:BB:02'
const HEADSET = '02:00:00:AA:BB:99'
const ACL = 'android.bluetooth.device.action.ACL_'
const DEVICE = 'android.bluetooth.device.extra.DEVICE'
const PRESENCE_HEARTBEAT = 60

const STEREO = { major: 'audio_video', device: 'audio_video_car_audio', device_value: 0x0420 }
const PHONE = { major: 'phone', device: 'phone_smart', device_value: 0x020c }
const HANDSFREE = { major: 'audio_video', device: 'audio_video_handsfree', device_value: 0x0408 }
const EARBUDS = { major: 'audio_video', device: 'audio_video_wearable_headset', device_value: 0x0404 }

// host.keyed_hash: each phone has a key of its own, so its ids are its own.
const hashed = (phone, text) => createHmac('sha256', phone).update(text).digest('hex')
const ADDRESS = /[0-9a-f]{2}(:[0-9a-f]{2}){5}/i

async function harness({ topics, stored, plugged = 'none', connected = [], bonded = [], device, fromService = [], phone = 'fold', oldHost = false, followWall = up => up, recording = false} = {}) {
  const facts = deviceFacts(undefined, device)
  const h = { now: 1000, specs: [], calls: [], logs: [], timers: new Map(), next: 1, connected, plugged, bonded, db: facts.db, rows: facts.query, fromService }
  const api = {
    ...facts.host,
    device_exec: (...a) => { if (h.failWrites) throw new Error('the disk is full'); return facts.host.device_exec(...a) },
    // (needs_presence: the cards that are for the car, as the replica's topic rows.)
    chat_query: sql => sql.includes('FROM car_shared') ? h.fromService : sql.includes('FROM topic_art') ? (h.art ?? [])
      : sql.includes("needs_presence = 'car'") ? (h.carCards ?? []) : [],
    ...(oldHost ? {} : { keyed_hash: text => hashed(phone, text) }),
    watch: () => true,
    system_ui: w => ({ keep_awake: w.keep_awake }),
    wake_lock: on => { h.calls.push(['wake_lock', on]); return on },
    // `unreadable`: what the host reads with no permission, or the adapter off (Bluetooth.java).
    // The chime's sound is asked for, never made: the request is what is looked at.
    play_audio: (opts, cb) => { h.calls.push(['play', opts.filename]); h.playing = cb; return null },
    stop_audio: () => { h.calls.push(['stop_audio']); return null },
    pref: () => null,
    // What the host holds (and, of an earlier version's, keeps in the keystore) until this.
    cars_kept: () => { h.kept = (h.kept ?? 0) + 1; return true },
    facts: (name, cb) => { if (name === 'audio') return h.audio; h.vm.invoke(cb, h.unreadable ? { present: true, ...h.unreadable } : { bonded: h.bonded, connected: { headset: h.connected.map(address => ({ address })) } }); return null },
    power: () => ({ plugged: h.plugged }),
    now: () => followWall(h.now),
    media_session: spec => { h.specs.push(spec); h.calls.push(['media_session', spec == null ? null : spec.actions.length]); return null },
    audio_session: spec => { h.calls.push(['focus', spec.focus]); return { ok: !h.refuseFocus } },
    open: target => { h.calls.push(['open', target.data ?? target]); return null },
    event: (stream, what, detail) => { h.logs.push(JSON.stringify([stream, what, detail])); return null },
    log: (...a) => { h.logs.push(JSON.stringify(a)); return null },
    after: (delay, fn) => { const t = h.next++; h.timers.set(t, { delay, fn }); return t },
    cancel: t => { h.timers.delete(t); return null },
    invalidate: () => null,
  }
  h.toasts = []
  h.audio = { mode: 'normal', playing: [] }
  h.vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
  h.vm.load({
    state: source('state'),
    clock: source('clock'),
    json: source('json'), facts: source('facts'),
    system: source('system'),
    nowplaying: source('nowplaying'), topicart: source('topicart'),
    ...(topics ? { topics } : {}),
    car: source('car'),
    // (The drive's record, as jevons.luau loads it beside the car; the ears only take its asking.)
    ...(recording ? { wakedrive: source('wakedrive'), ears: 'return { sync = function() end }' } : {}),
    carchime: source('carchime'), decide: source('decide'),
    soundturn: source('soundturn'), sounds: source('sounds'), picture: source('picture'),
    // Why hands-free waits, as the turn works it out (turn.luau, M.waiting).
    turn: 'return { waiting = function(c) return require("state").test_pause end }',
    voice: `
local V = { phase = "idle", did = {} }
local M = {}
function M.phase() return V.phase end
function M.talk(said) table.insert(V.did, "talk") return true end
function M.action(id) table.insert(V.did, id) return true end
function M.yield(why) table.insert(V.did, "yield") return true end
function M.sending() return false end
function M.set(phase) V.phase = phase if M.on_phase then M.on_phase(phase) end require("nowplaying").update() end
function M.did() local d = table.concat(V.did, ",") V.did = {} return d end
M.MEDIA_SETTLE = 3
V.age = math.huge
function M.session_age() return V.age end
function M.age(a) V.age = a end
function M.on_audio_session(event) table.insert(V.did, "session:" .. event) end
function M.car_changed() end
function M.skip() table.insert(V.did, "skip") return V.phase == "speaking" end
function M.replay() table.insert(V.did, "replay") return nil end
function M.stop() table.insert(V.did, "stop") return true end
V.line = nil
function M.glance(c)
  if V.phase == "speaking" then return { state = "speaking", line = V.line or "Speaking…" } end
  if V.phase == "listening" then return { state = "listening", line = "Listening…" } end
  if c and c.running then return { state = "thinking", line = "Thinking…" } end
  return { state = "idle", line = "Say “Hey Jevons”" }
end
function M.line(l) V.line = l end
return M
`,
    probe: `
local S = require("state")
local system = require("system")
local voice = require("voice")
local car = require("car")
local carchime = require("carchime")
${recording ? 'require("wakedrive")' : ''}
S.platform = "android"
S.lifecycle = "active"
S.chat = {}
S.capabilities = { audio_session = true }
system.init({ platform = "android", application_id = "com.canticode.jevons",
  capabilities = { watch = true, wake_lock = true, bluetooth = true, facts_callback = true, audio_session = true, open = true } })
return {
  asked = function() return S.wake_account == true end,
  start = function() car.start() end,
  gate = function(id) return carchime.gate(id) or "" end,
  chime_set = function(id) return carchime.action(id) end,
  chime_rows = function() local out = {} for _, b in carchime.settings_rows()[2].children do table.insert(out, b.title) end return table.concat(out, ",") end,
  power = function(plugged) car.on_power({ plugged = plugged }) end,
  url = function(u) return car.open_url(u) end,
  system = function(source, name, data) return system.dispatch({ source = source, name = name, t = 0, data = data }) end,
  on = function() return car.on() end,
  set = function(go) return car.set(go) end,
  press = function(id) return car.action(id, nil) end,
  back = function() local b = car.button() return if b then b.id else "" end,
  lit = function() local b = car.button() return if not b then "none" elseif b.tint == "accent" then "lit" elseif b.opacity and b.opacity < 0.5 then "dim" else "plain" end,
  detail = function() return car.detail() end,
  -- Every word on the car screen, and the ids of what can be tapped there.
  words = function() local s = car.screen() local out = {} local function walk(n) if n.type == "text" and n.text ~= "" and n.opacity ~= 0 then table.insert(out, n.text) elseif n.type == "button" then table.insert(out, n.title) end for _, k in n.children or {} do walk(k) end end if s then walk(s) end return table.concat(out, " | ") end,
  aside = function() local s = car.screen() if not s then return "" end local a = s.children[1].children[2].children[1] return a.text .. "@" .. tostring(a.opacity) end,
  size = function() local s = car.screen() return if s then s.children[1].children[1].font.size else 0 end,
  ended = function(how) S.chat.voice = S.chat.voice or {} S.chat.voice.ended = how end,
  paused = function(why) S.chat.voice = { sticky = why ~= nil } S.test_pause = why end,
  preview = function(on) return car.preview(on) end,
  here = function() return car.preview_here() end,
  said = function() return car.checks_said() end,
  section_start = function() local s = car.section() return if s then s.children[2].id .. ":" .. s.children[1].text else "" end,
  leave = function() local s = car.screen() return if s then s.children[2].id else "" end,
  taps = function() local s = car.screen() local out = {} for _, n in (if s then s.children else {}) do if n.type == "button" then table.insert(out, n.id) end end return table.concat(out, ",") end,
  word = function() local s = car.screen() if not s then return "" end local w = s.children[1].children[1] return if w.id == "car.status" then w.text else "" end,
  button_title = function(id) local s = car.screen() for _, n in (if s then s.children else {}) do if n.type == "button" and n.id == id then return n.title end end return "" end,
  cars = function()
    local s = car.section()
    if not s then return "none" end
    local out = {}
    for _, row in s.children do
      if row.type == "toggle" then
        table.insert(out, row.title .. (if row.value then "+" else "-"))
      elseif row.id == "car.none" then
        table.insert(out, row.text)
      end
    end
    return table.concat(out, ",")
  end,
  ids = function() local out = {} for _, row in car.section().children do table.insert(out, row.id) end return table.concat(out, ",") end,
  choose = function(name, on)
    for _, row in car.section().children do
      if row.title == name then return car.action(row.id, on) end
    end
    return false
  end,
  phase = function(p) voice.set(p) end,
  line = function(l) voice.line(l) end,
  topic = function(t, w) S.test_topic, S.test_waiting = t, w end,
  update = function() require("nowplaying").update() end,
  hands_free = function(on, age) S.background_audio = on or nil voice.age(age or math.huge) end,
  did = function() return voice.did() end,
  cap = function() return S.voice_backlog_cap or 0 end,
  behind = function() S.lifecycle = "background" end,
  running = function(on) S.chat.running = on end,
  elsewhere = function(on) S.mic_elsewhere = on end,
  listening = function(on) S.not_listening = not on end,
  hearing = function(words) S.hearing = if words == "" then nil else function() return words end end,
  toast = function() return if S.toast then S.toast.text else "" end,
}
`,
  }, 'probe')
  // What the module put off until after it loaded.
  for (const [t, { delay, fn }] of [...h.timers]) if (delay === 0) { h.timers.delete(t); h.vm.invoke(fn) }
  // `stored`: the cars the owner's Mac named, as this device's facts have them.
  for (const a of (stored ?? '').split('\n').filter(Boolean))
    h.db.prepare('INSERT OR IGNORE INTO car_listed (id, at) VALUES (?, 1)').run(hashed(phone, a))
  h.bluetooth = (kind, address, more = {}) => h.vm.call('system', 'broadcast', ACL + kind, { extras: { [DEVICE]: { address, ...more } } })
  // The clock moves on (host.now: seconds).
  h.later = s => { h.now += s }
  // Runs the timers now waiting (the grace period).
  h.uiTimers = () => new Map([...h.timers].filter(([, timer]) => timer.delay !== PRESENCE_HEARTBEAT))
  h.elapse = () => {
    const due = h.uiTimers()
    for (const [id, timer] of due) {
      if (h.timers.delete(id)) h.vm.invoke(timer.fn)
    }
  }
  return h
}

// What was asked to sound.
const sounds = h => h.calls.filter(c => c[0] === 'play').length
let failed = 0
async function check(name, fn) {
  try { await fn() } catch (e) { failed++; console.error('FAIL ' + name + '\n' + (e.stack || e)) }
}

await check('neither wireless charging nor the car alone turns it on; both do', async () => {
  const h = await harness({ stored: CAR })
  h.vm.call('start')
  h.vm.call('power', 'wireless')
  assert.equal(h.vm.call('on'), false, 'wireless charging at a desk is not a car')
  h.vm.call('power', 'none')
  h.bluetooth('CONNECTED', CAR)
  assert.equal(h.vm.call('on'), false, 'the car without the charger is not car mode')
  h.vm.call('power', 'usb')
  assert.equal(h.vm.call('on'), false, 'a cable is not the wireless charger')
  h.vm.call('power', 'wireless')
  assert.equal(h.vm.call('on'), true)
  assert.equal(h.vm.call('did'), '', 'every reply is said: the voice has no backlog policy to set')
  assert.equal(h.vm.call('cap'), 3, 'only the newest few after a long absence')
  // play, pause, play_pause; and next and previous, as a car is connected.
  assert.deepEqual(h.calls, [['wake_lock', true], ['media_session', 5]], 'the phone stays awake and takes the media buttons')
  assert.equal(h.vm.call('word'), 'Hey Jevons')
})

await check('a device that is not one of the cars never counts', async () => {
  const h = await harness({ stored: CAR, plugged: 'wireless' })
  h.vm.call('start')
  h.bluetooth('CONNECTED', HEADSET)
  assert.equal(h.vm.call('on'), false)
  assert.equal(h.vm.call('word'), '', 'no car screen outside the mode')
})

await check('it starts in the car: already connected and charging when the app loads', async () => {
  const h = await harness({ stored: CAR + '\n' + OTHER_CAR, plugged: 'wireless', connected: [HEADSET, OTHER_CAR] })
  h.vm.call('start')
  assert.equal(h.vm.call('on'), true)
})

// A new bundle put in while driving: the module starts over, car mode comes up
// again from what the phone says, and the drive's record with it.
await check('a bundle reloaded with car mode on records the drive', async () => {
  const before = await harness({ stored: CAR, plugged: 'wireless', connected: [CAR] })
  before.vm.call('start')
  assert.equal(before.vm.call('on'), true)
  const after = await harness({ recording: true, plugged: 'wireless', connected: [CAR], device: before.db })
  after.vm.call('start')
  assert.equal(after.vm.call('on'), true)
  assert.equal(after.vm.call('asked'), true)
  // And the next reload, mid-record.
  const again = await harness({ recording: true, plugged: 'wireless', connected: [CAR], device: after.db })
  again.vm.call('start')
  assert.equal(again.vm.call('asked'), true)
})

await check('it outlasts a bump off the charger, and ends after the grace period', async () => {
  const h = await harness({ stored: CAR, plugged: 'wireless', connected: [CAR] })
  h.vm.call('start')
  h.vm.call('power', 'none')
  assert.equal(h.vm.call('on'), true, 'still on within the grace period')
  assert.deepEqual([...h.uiTimers().values()].map(t => t.delay), [30])
  h.vm.call('power', 'wireless')
  assert.equal(h.uiTimers().size, 0, 'back on the charger: nothing is pending')
  h.bluetooth('DISCONNECTED', CAR)
  assert.equal(h.vm.call('on'), true)
  h.vm.call('did')
  h.calls.splice(0)
  h.elapse()
  assert.equal(h.vm.call('on'), false, 'the car went: the mode ends')
  assert.equal(h.vm.call('did'), '')
  assert.equal(h.vm.call('cap'), 0)
  assert.deepEqual(h.calls, [['wake_lock', false], ['media_session', null], ['focus', 'none']], 'everything it took is given back')
})

await check('a hands-free headset on a desk charger stays out of car mode', async () => {
  const h = await harness({
    plugged: 'wireless',
    connected: [HEADSET],
    bonded: [
      { address: CAR, name: 'Family car', class: STEREO, bond_state: 'bonded' },
      { address: HEADSET, name: 'Desk headset', class: HANDSFREE, bond_state: 'bonded' },
    ],
  })
  h.vm.call('start')
  assert.equal(h.vm.call('on'), false, 'a headset says it is a hands-free kit; it is not a car')
  h.bluetooth('CONNECTED', HEADSET, { class: HANDSFREE, bond_state: 'bonded' })
  assert.equal(h.vm.call('on'), false)
  assert.equal(h.uiTimers().size, 0)
  assert.equal(h.vm.call('cars'), 'Desk headset-,Family car+', 'Settings offers each paired audio device')
  h.bluetooth('CONNECTED', CAR)
  assert.equal(h.vm.call('on'), true, 'a car stereo is a car by itself')
  assert.deepEqual(h.rows('SELECT * FROM car_listed'), [], 'nor is any car named')
  for (const a of [CAR, HEADSET])
    assert.ok(!(h.logs.join('\n') + h.vm.call('ids')).toUpperCase().includes(a), 'an address is never logged, nor in an action')
})

await check('the owner switches a hands-free car on, and a stereo that is not theirs off, and it is kept', async () => {
  const bonded = [
    { address: CAR, name: 'Family car', class: HANDSFREE, bond_state: 'bonded' },
    { address: OTHER_CAR, name: 'Kitchen speaker', class: STEREO, bond_state: 'bonded' },
    { address: '02:00:00:AA:BB:07', name: 'A phone', class: PHONE, bond_state: 'bonded' },
  ]
  const h = await harness({ plugged: 'wireless', connected: [CAR], bonded })
  h.vm.call('start')
  assert.equal(h.vm.call('on'), false)
  assert.equal(h.vm.call('cars'), 'Family car-,Kitchen speaker+')
  assert.equal(h.vm.call('choose', 'Family car', true), true)
  assert.equal(h.vm.call('on'), true, 'at once, in the car')
  h.vm.call('choose', 'Kitchen speaker', false)
  assert.deepEqual(h.rows('SELECT name, id, counts FROM car_flag ORDER BY name'),
    [{ name: 'Family car', id: hashed('fold', CAR), counts: 1 }, { name: 'Kitchen speaker', id: hashed('fold', OTHER_CAR), counts: 0 }])
  h.vm.call('choose', 'Family car', false)
  assert.equal(h.vm.call('on'), true, 'it leaves as it does when the car goes: after the grace period')
  h.elapse()
  assert.equal(h.vm.call('on'), false)
  h.vm.call('choose', 'Family car', true)
  // The app starts again over the same facts.
  const again = await harness({ plugged: 'wireless', connected: [OTHER_CAR], bonded, device: h.db })
  again.vm.call('start')
  assert.equal(again.vm.call('on'), false, 'switched off stays off')
  assert.equal(again.vm.call('cars'), 'Family car+,Kitchen speaker-')
  assert.ok(!(h.logs.join('\n')).toUpperCase().includes(CAR))
})

// The other phone's ids are its own; it is its names that are shared.
const fromPippa = (address, name, counts, at) => ({ id: hashed('pippa', address), name, counts, at })

await check('a choice made on the other device counts here by the name, the latest winning', async () => {
  const bonded = [{ address: CAR, name: 'Family car', alias: 'Ours', class: HANDSFREE, bond_state: 'bonded' }]
  const h = await harness({ plugged: 'wireless', connected: [CAR], bonded, fromService: [fromPippa(CAR, 'Family car', 1, 5)] })
  h.vm.call('start')
  assert.equal(h.vm.call('on'), true)
  assert.equal(h.vm.call('cars'), 'Ours+', 'shown by the phone\'s own name for it')
  h.vm.call('choose', 'Ours', false)
  assert.equal(h.vm.call('cars'), 'Ours-', 'chosen here later than there')
  assert.equal(h.rows('SELECT name FROM car_flag')[0].name, 'Family car', 'shared under the name the device sends')
})

// Whose time it is (clock.luau). A choice of this device's own dated further ahead than its clock or
// the service can vouch for was made while its clock ran fast, and the service never took it. It is
// the owner's choice: it is kept and dated now, so it shows, the service takes it, and a later choice
// on any device beats it. (Dated the oldest there is, as it once was, it was lost to whatever the
// service held.) Nothing is left dated ahead for the service to take hours from now.
await check('a choice made while the clock was fast is kept and dated now', async () => {
  const bonded = [{ address: CAR, name: 'Family car', class: HANDSFREE, bond_state: 'bonded' }]
  const t0 = Date.now()
  const h = await harness({ plugged: 'wireless', connected: [CAR], bonded, fromService: [fromPippa(CAR, 'Family car', 1, t0 - 1000)] })
  h.db.prepare('INSERT INTO car_flag (id, name, counts, at) VALUES (?, ?, 0, ?)').run(hashed('fold', CAR), 'Family car', t0 + 2 * 3600_000)
  h.vm.call('start')
  assert.equal(h.vm.call('cars'), 'Family car-', 'the choice made here is kept')
  const at = h.rows('SELECT at FROM car_flag')[0].at
  assert.ok(at > t0 - 1000 && at <= Date.now() + 5000, `and dated ${at - Date.now()} ms from now`)
  // A choice a little ahead is a clock a little fast: it stands as it is.
  const fast = await harness({ plugged: 'wireless', connected: [CAR], bonded, fromService: [fromPippa(CAR, 'Family car', 1, Date.now() - 1000)] })
  const little = Date.now() + 10_000
  fast.db.prepare('INSERT INTO car_flag (id, name, counts, at) VALUES (?, ?, 0, ?)').run(hashed('fold', CAR), 'Family car', little)
  fast.vm.call('start')
  assert.equal(fast.vm.call('cars'), 'Family car-')
  assert.equal(fast.rows('SELECT at FROM car_flag')[0].at, little)
})

// A pad whose clock is slow: the other device's choice, by the service's clock, is ten minutes ahead
// of this one. The choice made here is dated one past it and stands; dated by this clock it would be
// the older, and the other device's would come back.
await check('a choice on a slow clock is later than the service\'s, and stands', async () => {
  const bonded = [{ address: CAR, name: 'Family car', class: HANDSFREE, bond_state: 'bonded' }]
  const real = Date.now, service = real()
  Date.now = () => real() - 600_000
  try {
    const h = await harness({ plugged: 'wireless', connected: [CAR], bonded, fromService: [fromPippa(CAR, 'Family car', 1, service - 1000)] })
    h.vm.call('start')
    assert.equal(h.vm.call('cars'), 'Family car+')
    h.vm.call('choose', 'Family car', false)
    assert.equal(h.vm.call('cars'), 'Family car-', 'chosen here later than there')
    const at = h.rows('SELECT at FROM car_flag')[0].at
    assert.ok(at > service - 1000 && at <= service, `dated ${at - (service - 1000)} ms past the service's`)
  } finally {
    Date.now = real
  }
})

await check('a choice for one device here does not pass to another of the same name', async () => {
  const bonded = [
    { address: CAR, name: 'Car kit', alias: 'Mine', class: HANDSFREE, bond_state: 'bonded' },
    { address: OTHER_CAR, name: 'Car kit', alias: 'Theirs', class: HANDSFREE, bond_state: 'bonded' },
  ]
  const h = await harness({ bonded })
  h.vm.call('start')
  h.vm.call('choose', 'Mine', true)
  assert.equal(h.vm.call('cars'), 'Mine+,Theirs-')
})

await check('no address leaves the phone, and one a device gives as its name is not shared', async () => {
  const bonded = [{ address: CAR, name: CAR, class: HANDSFREE, bond_state: 'bonded' }]
  const h = await harness({ bonded })
  h.vm.call('start')
  h.vm.call('choose', CAR, true)
  assert.equal(h.vm.call('cars'), CAR + '+')
  const kept = h.rows('SELECT id, name, counts, at FROM car_flag')
  assert.equal(kept.length, 1)
  assert.ok(!ADDRESS.test(JSON.stringify(kept)), JSON.stringify(kept))
})

await check('an earlier bundle\'s choices are moved to the ids, and no address stays', async () => {
  const bonded = [{ address: CAR, name: 'Family car', class: HANDSFREE, bond_state: 'bonded' }]
  const before = await harness({ bonded })
  before.db.prepare('INSERT INTO car_mark (address, counts, at) VALUES (?, 1, 7)').run(CAR)
  const h = await harness({ plugged: 'wireless', connected: [CAR], bonded, device: before.db })
  h.vm.call('start')
  assert.deepEqual(h.rows('SELECT * FROM car_mark'), [])
  assert.deepEqual(h.rows('SELECT id, name, counts, at FROM car_flag'), [{ id: hashed('fold', CAR), name: 'Family car', counts: 1, at: 7 }])
  assert.equal(h.vm.call('on'), true, 'what was chosen still holds')
})

await check('on a host that cannot make an id, a choice holds for the run and nothing is stored', async () => {
  const bonded = [{ address: CAR, name: 'Family car', class: HANDSFREE, bond_state: 'bonded' }]
  const h = await harness({ plugged: 'wireless', connected: [CAR], bonded, oldHost: true })
  h.vm.call('start')
  h.vm.call('choose', 'Family car', true)
  assert.equal(h.vm.call('on'), true)
  assert.deepEqual(h.rows('SELECT * FROM car_flag'), [])
  assert.deepEqual(h.rows('SELECT * FROM car_mark'), [])
  assert.match(h.vm.call('toast'), /lasts until the app restarts/)
})

await check('while another app has the microphone the car screen does not invite the wake word', async () => {
  const h = await harness({ stored: CAR, plugged: 'wireless', connected: [CAR] })
  h.vm.call('start')
  h.vm.call('elsewhere', true)
  assert.equal(h.vm.call('word'), 'Mic in use')
  h.vm.call('phase', 'speaking')
  assert.equal(h.vm.call('word'), 'Speaking')
  h.vm.call('phase', 'idle')
  h.vm.call('elsewhere', false)
  assert.equal(h.vm.call('word'), 'Hey Jevons')
})

await check('while nothing is listening the car screen does not mention the wake word', async () => {
  const h = await harness({ stored: CAR, plugged: 'wireless', connected: [CAR] })
  h.vm.call('start')
  h.vm.call('listening', false)
  assert.equal(h.vm.call('word'), 'Not listening')
  h.vm.call('phase', 'speaking')
  assert.equal(h.vm.call('word'), 'Speaking')
  h.vm.call('phase', 'idle')
  h.vm.call('listening', true)
  assert.equal(h.vm.call('word'), 'Hey Jevons')
})

await check('a car paired after the app started counts when it connects', async () => {
  const h = await harness({ plugged: 'wireless' })
  h.vm.call('start')
  assert.equal(h.vm.call('cars'), 'No audio device is paired with this phone.')
  h.bluetooth('CONNECTED', HEADSET, { class: EARBUDS, bond_state: 'bonded' })
  assert.equal(h.vm.call('on'), false)
  h.bluetooth('CONNECTED', OTHER_CAR, { class: STEREO, bond_state: 'none' })
  assert.equal(h.vm.call('on'), false, 'a car that is not paired is not the owner\'s')
  h.bluetooth('CONNECTED', OTHER_CAR, { class: STEREO, bond_state: 'bonded' })
  assert.equal(h.vm.call('on'), true)
})

await check('a list that was given stands instead of the paired cars', async () => {
  const h = await harness({
    stored: CAR,
    plugged: 'wireless',
    bonded: [
      { address: CAR, name: 'Family car', class: HANDSFREE, bond_state: 'bonded' },
      { address: OTHER_CAR, name: 'Hire car', class: HANDSFREE, bond_state: 'bonded' },
    ],
  })
  h.vm.call('start')
  assert.equal(h.vm.call('cars'), 'Family car+,Hire car-')
  h.bluetooth('CONNECTED', OTHER_CAR, { class: HANDSFREE, bond_state: 'bonded' })
  assert.equal(h.vm.call('on'), false, 'the paired car left off the list does not count')
})

await check('the cars arrive on the launch environment, stay as this device\'s hashed ids and are never logged', async () => {
  const h = await harness({ plugged: 'wireless', connected: [CAR] })
  h.vm.call('start')
  assert.equal(h.vm.call('on'), false, 'no car is known yet')
  assert.equal(h.vm.call('url', 'jevons://topic/1'), false, 'another link is not taken')
  assert.equal(h.vm.call('url', `jevons-env://cars?addresses=${encodeURIComponent(CAR.toLowerCase() + ',' + OTHER_CAR + ',not-an-address')}`), true)
  assert.deepEqual(h.rows('SELECT id FROM car_listed ORDER BY id').map(r => r.id),
    [hashed('fold', CAR), hashed('fold', OTHER_CAR)].sort(), 'kept as ids, malformed ones dropped')
  assert.equal(h.vm.call('on'), true, 'the car it is connected to now counts at once')
  assert.ok(!JSON.stringify(h.rows('SELECT * FROM car_listed')).toUpperCase().includes(CAR), 'no address is on sqlpipe')
  const logged = h.logs.join('\n')
  assert.ok(logged.includes('"count":2'), 'how many is logged')
  for (const a of [CAR, OTHER_CAR])
    assert.ok(!logged.toUpperCase().includes(a), 'an address is never logged')
})

await check('the host is told the cars are kept only once they are in this device\'s table', async () => {
  const told = `jevons-env://cars?addresses=${encodeURIComponent(CAR)}`
  const listed = h => h.rows('SELECT id FROM car_listed').map(r => r.id)
  // Cut short: the write is refused, and this run ends.
  const first = await harness()
  first.failWrites = true
  first.vm.call('url', told)
  assert.deepEqual(listed(first), [])
  assert.equal(first.kept, undefined, 'the host keeps its copy')
  // The next run is told again, and the list is recovered.
  const next = await harness({ device: first.db })
  next.vm.call('url', told)
  assert.deepEqual(listed(next), [hashed('fold', CAR)])
  assert.equal(next.kept, 1)
  // A refused write is tried again in the same run.
  const retried = await harness()
  retried.failWrites = true
  retried.vm.call('url', told)
  retried.failWrites = false
  retried.vm.call('power', 'wireless')
  assert.deepEqual(listed(retried), [hashed('fold', CAR)])
  assert.equal(retried.kept, 1)
})

await check('the media button starts a turn, and sends the one under way', async () => {
  const h = await harness({ stored: CAR, plugged: 'wireless', connected: [CAR] })
  h.vm.call('start')
  h.vm.call('did')
  assert.equal(h.vm.call('system', 'media', 'play', {}), true, 'the button is taken')
  assert.equal(h.vm.call('did'), '', 'not the play a car sends as it connects')
  h.later(30)
  assert.equal(h.vm.call('system', 'media', 'play', {}), true, 'the button is taken')
  assert.equal(h.vm.call('did'), 'talk')
  h.vm.call('phase', 'listening')
  assert.equal(h.vm.call('word'), 'Listening')
  h.vm.call('system', 'media', 'pause', {})
  assert.equal(h.vm.call('did'), 'voice.talk', 'pressed while listening, it sends')
})

// 2026-12-23, in the car: our call audio put the car in its call mode, the
// car paused the player (Jevons), and hands-free ended half a second after
// every start. A pause from a car, or one sent as the audio is taken, is not
// the owner's stop; each media key is logged with what was done.
await check('hands-free outlasts a pause the car sends as it takes the call audio', async () => {
  const h = await harness({ stored: CAR, plugged: 'none', connected: [CAR] })
  h.vm.call('start')
  h.vm.call('did')
  h.vm.call('hands_free', true, 100)
  assert.equal(h.vm.call('system', 'media', 'pause', {}), true, 'the key is taken')
  assert.equal(h.vm.call('system', 'media', 'stop', {}), true)
  assert.equal(h.vm.call('did'), '', 'hands-free is not ended')
  assert.ok(h.logs.some(l => l.includes('media key') && l.includes('a car')), 'the ignored key is logged with why')
})

await check('away from a car, a pause right as the audio is taken is ignored; a later one ends hands-free', async () => {
  const h = await harness({ stored: CAR, plugged: 'none', connected: [] })
  h.vm.call('start')
  h.vm.call('did')
  h.vm.call('hands_free', true, 0.4)
  h.vm.call('system', 'media', 'pause', {})
  assert.equal(h.vm.call('did'), '', 'the route settling is not the owner')
  h.vm.call('hands_free', true, 30)
  h.vm.call('system', 'media', 'pause', {})
  assert.equal(h.vm.call('did'), 'session:end', "the owner's pause on earbuds ends it")
  assert.ok(h.logs.some(l => l.includes('media key') && l.includes('"name":"pause"')), 'every key is logged')
})

await check('outside the mode the media button is left alone', async () => {
  const h = await harness({ stored: CAR, plugged: 'none', connected: [CAR] })
  h.vm.call('start')
  assert.equal(h.vm.call('system', 'media', 'play', {}), false)
  assert.equal(h.vm.call('did'), '')
})

await check('music ducks only while a reply is said; a prompt is heard over it, a call instead of it', async () => {
  const h = await harness({ stored: CAR, plugged: 'wireless', connected: [CAR] })
  h.vm.call('start')
  h.calls.splice(0)
  h.vm.call('did')
  h.vm.call('running', true)
  assert.equal(h.vm.call('word'), 'Thinking')
  h.vm.call('phase', 'speaking')
  // (The media session also says it is speaking: nowplaying's, held below.)
  assert.deepEqual(h.calls.filter(c => c[0] === 'focus'), [['focus', 'gain_transient_may_duck']])
  assert.equal(h.vm.call('word'), 'Speaking')
  h.vm.call('system', 'audio', 'focus', { change: 'LOSS_TRANSIENT_CAN_DUCK' })
  assert.equal(h.vm.call('did'), '', 'a navigation prompt ducks the reply, which goes on')
  h.vm.call('system', 'audio', 'focus', { change: 'LOSS_TRANSIENT' })
  assert.equal(h.vm.call('did'), 'yield', 'a call: the reply stops and stays owed')
  h.vm.call('phase', 'idle')
  assert.deepEqual(h.calls.filter(c => c[0] === 'focus').at(-1), ['focus', 'none'], 'the music comes back up')
  h.vm.call('system', 'audio', 'focus', { change: 'loss' })
  assert.equal(h.vm.call('did'), '', 'nothing to yield when nothing is said')
})

await check('begun with the app behind, it comes to the front', async () => {
  const h = await harness({ stored: CAR, plugged: 'none', connected: [CAR] })
  h.vm.call('start')
  h.vm.call('behind')
  h.vm.call('power', 'wireless')
  assert.deepEqual(h.calls.at(-1), ['open', 'jevons://car'])
  assert.equal(h.vm.call('url', 'jevons://car'), true, 'and the link that brought it is its own')
})

await check('the owner can leave car mode while parked, and go back in while the car is connected', async () => {
  const h = await harness({ stored: CAR, plugged: 'wireless', connected: [CAR] })
  h.vm.call('start')
  assert.equal(h.vm.call('on'), true)
  assert.equal(h.vm.call('leave'), 'car.leave', 'the way out is on the car screen itself')
  assert.equal(h.vm.call('back'), '', 'no way back in while in it')
  assert.equal(h.vm.call('press', 'car.leave'), true)
  assert.equal(h.vm.call('on'), false, 'one tap and it is off')
  assert.equal(h.vm.call('word'), '')
  assert.equal(h.vm.call('back'), 'car.enter', 'the way back in appears, the car being connected')
  h.vm.call('power', 'none')
  h.vm.call('power', 'wireless')
  assert.equal(h.vm.call('on'), false, 'the charger coming and going does not put it back')
  assert.equal(h.vm.call('press', 'car.enter'), true)
  assert.equal(h.vm.call('on'), true, 'one tap and it is on')
  assert.equal(h.vm.call('back'), '')
})

await check('the car button is always there: lit with a car, dim without', async () => {
  const none = await harness({ stored: CAR, plugged: 'wireless' })
  none.vm.call('start')
  assert.equal(none.vm.call('back'), 'car.enter')
  assert.equal(none.vm.call('lit'), 'dim')
  const found = await harness({ stored: CAR, plugged: 'none', connected: [CAR] })
  found.vm.call('start')
  assert.equal(found.vm.call('back'), 'car.enter', 'the same button in the same place')
  assert.equal(found.vm.call('lit'), 'lit')
  found.vm.call('press', 'car.enter')
  assert.equal(found.vm.call('on'), true, 'a car, but no charger: it goes in by hand')
  assert.equal(found.vm.call('back'), '', 'the car screen has no bar')
})

await check('detection says in words which half of the rule is missing', async () => {
  const a = await harness({ stored: CAR, plugged: 'wireless' })
  a.vm.call('start')
  assert.match(a.vm.call('detail'), /No car Bluetooth/)
  const b = await harness({ stored: CAR, plugged: 'none', connected: [CAR] })
  b.vm.call('start')
  assert.match(b.vm.call('detail'), /not charging wirelessly/)
  const c = await harness({ stored: CAR, plugged: 'wireless', connected: [CAR] })
  c.vm.call('start')
  assert.match(c.vm.call('detail'), /connected and the phone is charging wirelessly/)
  assert.equal(c.vm.call('words'), 'Hey Jevons | Leave car mode', 'the car screen says what Jevons is doing, not why the mode is on')
  assert.match(c.vm.call('section_start'), /^car\.enter:/, 'and Settings offers the way in')
})

await check('entered by hand with no car, it holds through the car coming and going, and a reload', async () => {
  const h = await harness({ stored: CAR, plugged: 'none' })
  h.vm.call('start')
  assert.equal(h.vm.call('press', 'car.enter'), true)
  assert.equal(h.vm.call('on'), true, 'one tap from the dim button')
  assert.equal(h.vm.call('words'), 'Hey Jevons | Leave car mode', 'not told what they did')
  assert.deepEqual(h.rows('SELECT choice, with_car FROM car_override'), [{ choice: 'on', with_car: 0 }])
  h.bluetooth('CONNECTED', CAR)
  h.bluetooth('DISCONNECTED', CAR)
  h.elapse()
  h.vm.call('power', 'wireless')
  h.vm.call('power', 'none')
  h.elapse()
  assert.equal(h.vm.call('on'), true, 'the car and the charger coming and going do not end it')
  const again = await harness({ stored: CAR, plugged: 'none', device: h.db })
  again.vm.call('start')
  assert.equal(again.vm.call('on'), true, 'a bundle reload does not end it')
  assert.equal(again.vm.call('press', 'car.leave'), true)
  assert.equal(again.vm.call('on'), false)
  assert.deepEqual(again.rows('SELECT * FROM car_override'), [], 'leaving it by hand puts the usual rule back')
})

await check('entered by hand with no car, it lapses after eight hours', async () => {
  const first = await harness({ stored: CAR })
  const now = Date.now()
  first.db.prepare("INSERT INTO car_override (pk, choice, with_car, set_at, expires_at) VALUES (1, 'on', 0, ?, ?)").run(now - 9 * 3600 * 1000, now - 3600 * 1000)
  const h = await harness({ stored: CAR, device: first.db })
  h.vm.call('start')
  assert.equal(h.vm.call('on'), false)
  assert.deepEqual(h.rows('SELECT * FROM car_override'), [])
})

await check('entered with a car there, it still ends with the car', async () => {
  const h = await harness({ stored: CAR, plugged: 'none', connected: [CAR] })
  h.vm.call('start')
  h.vm.call('press', 'car.enter')
  assert.deepEqual(h.rows('SELECT choice, with_car FROM car_override'), [{ choice: 'on', with_car: 1 }])
  h.bluetooth('DISCONNECTED', CAR)
  h.elapse()
  assert.equal(h.vm.call('on'), false)
  assert.deepEqual(h.rows('SELECT * FROM car_override'), [])
})

await check('it can be entered without the charger, by the owner, and ends with the car', async () => {
  const h = await harness({ stored: CAR, connected: [CAR] })
  h.vm.call('start')
  assert.equal(h.vm.call('on'), false)
  assert.equal(h.vm.call('set', true), 'Car mode on.')
  assert.equal(h.vm.call('on'), true)
  h.bluetooth('DISCONNECTED', CAR)
  h.elapse()
  assert.equal(h.vm.call('on'), false, 'the car went: the mode ends')
  assert.deepEqual(h.rows('SELECT * FROM car_override'), [], 'and the choice with it')
})

await check('leaving holds across a bundle reload, until the car connection ends', async () => {
  const h = await harness({ stored: CAR, plugged: 'wireless', connected: [CAR] })
  h.vm.call('start')
  h.vm.call('set', false)
  assert.match(JSON.stringify(h.rows('SELECT choice, set_at, expires_at FROM car_override')), /"choice":"off","set_at":\d+,"expires_at":\d+/)
  const again = await harness({ stored: CAR, plugged: 'wireless', connected: [CAR], device: h.db })
  again.vm.call('start')
  assert.equal(again.vm.call('on'), false, 'the new bundle does not undo it')
  assert.equal(again.vm.call('back'), 'car.enter')
  again.bluetooth('DISCONNECTED', CAR)
  assert.equal(again.vm.call('back'), 'car.enter', 'the button stays, in its place')
  assert.equal(again.vm.call('lit'), 'dim', 'dim: no car is connected')
  again.elapse()
  assert.deepEqual(again.rows('SELECT * FROM car_override'), [], 'the choice ends with the connection')
  again.bluetooth('CONNECTED', CAR)
  assert.equal(again.vm.call('on'), true, 'the next drive starts in car mode again')
})

await check('a bump in the car connection does not undo leaving', async () => {
  const h = await harness({ stored: CAR, plugged: 'wireless', connected: [CAR] })
  h.vm.call('start')
  h.vm.call('set', false)
  h.bluetooth('DISCONNECTED', CAR)
  h.bluetooth('CONNECTED', CAR)
  h.elapse()
  assert.equal(h.vm.call('on'), false)
  assert.equal(h.rows('SELECT choice FROM car_override')[0].choice, 'off')
})

await check('an old choice, from some earlier drive, is ignored and dropped', async () => {
  const first = await harness({ stored: CAR })
  first.db.prepare("INSERT INTO car_override (pk, choice, with_car, set_at, expires_at) VALUES (1, 'off', 1, 1000, 1000 + 8 * 3600 * 1000)").run()
  const h = await harness({ stored: CAR, plugged: 'wireless', connected: [CAR], device: first.db })
  h.vm.call('start')
  assert.equal(h.vm.call('on'), true)
  assert.deepEqual(h.rows('SELECT * FROM car_override'), [], 'the lapsed row is gone')
})

await check('a choice that lapses in the future is still held, one lapsing too far ahead is not', async () => {
  const first = await harness({ stored: CAR })
  const now = Date.now()
  first.db.prepare("INSERT INTO car_override (pk, choice, with_car, set_at, expires_at) VALUES (1, 'off', 1, ?, ?)").run(now, now + 60 * 1000)
  const held = await harness({ stored: CAR, plugged: 'wireless', connected: [CAR], device: first.db })
  held.vm.call('start')
  assert.equal(held.vm.call('on'), false, 'a minute left: held')
  const second = await harness({ stored: CAR })
  second.db.prepare("INSERT INTO car_override (pk, choice, with_car, set_at, expires_at) VALUES (1, 'off', 1, ?, ?)").run(now, now + 9 * 3600 * 1000)
  const absurd = await harness({ stored: CAR, plugged: 'wireless', connected: [CAR], device: second.db })
  absurd.vm.call('start')
  assert.equal(absurd.vm.call('on'), true, 'more than eight hours ahead cannot be a choice this bundle made')
})

await check('a choice the facts could not take is written once they can', async () => {
  const h = await harness({ stored: CAR, plugged: 'wireless', connected: [CAR] })
  h.vm.call('start')
  h.failWrites = true
  assert.equal(h.vm.call('set', false), 'Car mode off.')
  assert.equal(h.vm.call('on'), false, 'it holds for now')
  assert.deepEqual(h.rows('SELECT * FROM car_override'), [])
  assert.ok(h.logs.join('\n').includes('car override not kept yet'), 'and the log says it is not kept')
  h.failWrites = false
  h.bluetooth('CONNECTED', CAR)
  assert.equal(h.rows('SELECT choice FROM car_override')[0].choice, 'off', 'kept as soon as the next event finds the facts writable')
})

await check('a list the Mac names again replaces the old one: ids kept, others dropped', async () => {
  const h = await harness({ stored: CAR + '\n' + OTHER_CAR, plugged: 'wireless' })
  h.vm.call('start')
  h.vm.call('url', `jevons-env://cars?addresses=${encodeURIComponent(OTHER_CAR)}`)
  assert.deepEqual(h.rows('SELECT id FROM car_listed').map(r => r.id), [hashed('fold', OTHER_CAR)])
  h.vm.call('url', 'jevons-env://cars?addresses=')
  assert.deepEqual(h.rows('SELECT id FROM car_listed'), [], 'an empty list is no list')
})
await check('leaving and entering by voice say what they did', async () => {
  const h = await harness({ stored: CAR, plugged: 'wireless', connected: [CAR] })
  h.vm.call('start')
  assert.equal(h.vm.call('set', true), 'Car mode is already on.')
  assert.equal(h.vm.call('set', false), 'Car mode off.')
  assert.equal(h.vm.call('set', false), 'Car mode is already off.')
  const none = await harness({ stored: CAR })
  none.vm.call('start')
  assert.equal(none.vm.call('set', false), 'Car mode is not on.')
  assert.match(none.vm.call('set', true), /^Car mode on\. No car is connected/)
  assert.equal(none.vm.call('on'), true)
  assert.equal(none.vm.call('set', false), 'Car mode off.')
})

// The car's screen (2026-12-23, the owner: it showed a YouTube thumbnail when
// it connected). While a car is connected and Jevons is at work, the media
// session says what is happening, with a tile to read at a glance; when
// Jevons is idle it is let go, so the owner's music shows.
const artOps = spec => JSON.stringify(spec?.art?.ops ?? null)
await check('with a car connected, the car shows what Jevons is doing, and is let go when idle', async () => {
  const h = await harness({ stored: CAR, plugged: 'none', connected: [CAR] })
  h.vm.call('start')
  h.specs.splice(0)
  h.vm.call('phase', 'listening')
  let spec = h.specs.at(-1)
  assert.equal(spec.title, 'Listening…')
  assert.equal(spec.artist, 'Jevons', 'no topic: Jevons alone')
  assert.equal(spec.state, 'playing')
  assert.ok(spec.actions.includes('skip_to_next') && spec.actions.includes('skip_to_previous'), 'the wheel skips and repeats')
  assert.equal(spec.art.size, 256)
  assert.ok(artOps(spec).includes('"#2563EB"'), 'listening is drawn blue')
  const listeningKey = spec.art.key
  h.vm.call('running', true)
  h.vm.call('line', 'The ferry leaves at nine.')
  h.vm.call('phase', 'speaking')
  spec = h.specs.at(-1)
  assert.equal(spec.title, 'The ferry leaves at nine.', 'the first line of the reply being said')
  assert.notEqual(spec.art.key, listeningKey, 'a new state is a new tile')
  assert.ok(spec.art.ops, 'drawn when it changes')
  const n = h.specs.length
  h.vm.call('update')
  assert.equal(h.specs.length, n, 'nothing sent when nothing changed')
  h.vm.call('line', 'Another reply.')
  h.vm.call('update')
  spec = h.specs.at(-1)
  assert.equal(spec.title, 'Another reply.')
  assert.equal(spec.art.ops, undefined, 'the same tile is not sent again: the host keeps it by its key')
  h.vm.call('running', false)
  h.vm.call('phase', 'idle')
  assert.equal(h.specs.at(-1), null, 'idle: let go, so the music app shows')
  assert.ok(h.logs.some(l => l.includes('car tile') && l.includes('"state":"speaking"')), 'the tile is logged')
  // The service relays only client.* and topics.* kinds (padvoice.go padRelayed).
  assert.ok(h.logs.filter(l => l.includes('car tile') || l.includes('media session')).every(l => JSON.parse(l)[0].startsWith('client.')), "the car's lines reach the service log")
  assert.ok(!h.logs.some(l => l.includes('ferry')), "the reply's words are never logged")
})

await check('thinking keeps the screen a turn took, and does not take it otherwise', async () => {
  const h = await harness({ stored: CAR, plugged: 'none', connected: [CAR] })
  h.vm.call('start')
  h.specs.splice(0)
  h.vm.call('running', true)
  h.vm.call('update')
  assert.equal(h.specs.length, 0, 'a typed message being worked on takes nothing')
  h.vm.call('running', false)
  h.vm.call('phase', 'listening')
  h.vm.call('running', true)
  h.vm.call('phase', 'idle')
  assert.equal(h.specs.at(-1).title, 'Thinking…')
  assert.ok(artOps(h.specs.at(-1)).includes('"#D97706"'), 'thinking is drawn amber')
})

await check('without a car the session says Jevons, as before, with no art', async () => {
  const h = await harness({ stored: CAR, plugged: 'none', connected: [] })
  h.vm.call('start')
  h.specs.splice(0)
  h.vm.call('hands_free', true, 100)
  h.vm.call('update')
  const spec = h.specs.at(-1)
  assert.equal(spec.title, 'Jevons')
  assert.equal(spec.art, undefined)
  assert.ok(!spec.actions.includes('skip_to_next'), 'a headset keeps its buttons as they were')
})

await check('the wheel: next skips the reply, previous says it again, play listens when idle', async () => {
  const h = await harness({ stored: CAR, plugged: 'none', connected: [CAR] })
  h.vm.call('start')
  h.vm.call('did')
  h.later(30)
  h.vm.call('phase', 'speaking')
  assert.equal(h.vm.call('system', 'media', 'next', {}), true)
  assert.equal(h.vm.call('did'), 'skip')
  assert.equal(h.vm.call('system', 'media', 'previous', {}), true)
  assert.equal(h.vm.call('did'), 'replay')
  h.later(30)
  h.vm.call('system', 'media', 'pause', {})
  assert.equal(h.vm.call('did'), 'stop', 'a pause stops the reply being said')
  h.vm.call('phase', 'listening')
  h.later(30)
  h.vm.call('system', 'media', 'play', {})
  assert.equal(h.vm.call('did'), '', 'play while listening does nothing')
  assert.ok(h.logs.some(l => l.includes('media key') && l.includes('"name":"next"') && l.includes('skipped')), 'each key is logged with what was done')
})

await check('in hands-free with a car: play listens when idle, but not the play a car sends as it connects', async () => {
  const h = await harness({ stored: CAR, plugged: 'none', connected: [CAR] })
  h.vm.call('start')
  h.vm.call('did')
  h.vm.call('hands_free', true, 100)
  h.vm.call('update')
  h.vm.call('system', 'media', 'play', {})
  assert.equal(h.vm.call('did'), '', "the car's own")
  h.later(30)
  h.vm.call('system', 'media', 'play', {})
  assert.equal(h.vm.call('did'), 'talk')
  h.vm.call('system', 'media', 'next', {})
  assert.equal(h.vm.call('did'), 'skip')
})

await check("the tile is the topic's: its colour and symbol, the state on a disc, the count waiting on the owner", async () => {
  const topics = `
local S = require("state")
local T = {}
function T.glance(c) return { topic = S.test_topic, waiting = S.test_waiting or 0 } end
return T`
  const h = await harness({ topics, stored: CAR, plugged: 'none', connected: [CAR] })
  const set = (topic, waiting) => h.vm.call('topic', topic, waiting)
  h.vm.call('start')
  set({ id: 'ferry', badge: 'Ferry', title: 'Ferry times', symbol: '⛴️' }, 2)
  h.vm.call('phase', 'listening')
  let spec = h.specs.at(-1)
  assert.equal(spec.artist, 'Jevons · Ferry', 'the topic by its badge')
  assert.equal(spec.album, '2 topics waiting on you')
  let ops = artOps(spec)
  assert.ok(ops.includes('"text":"⛴️"'), 'the topic’s own symbol')
  assert.ok(ops.includes('"#2563EB"'), 'listening on its disc')
  assert.ok(ops.includes('"text":"2"') && ops.includes('"#C2410C"'), 'the count, in the waiting colour')
  assert.ok(ops.includes('"fill":"#'), 'a colour of its own')
  set({ id: 'revenue', kind: 'theme', badge: 'Game revenue' }, 0)
  h.vm.call('phase', 'speaking')
  ops = artOps(h.specs.at(-1))
  assert.ok(ops.includes('"#F3D07A"'), 'a theme is gold, as its chip')
  assert.ok(ops.includes('"text":"GR"'), 'no symbol: the initials of its badge')
  assert.ok(!ops.includes('"#C2410C"'), 'nothing waiting: no count')
  assert.equal(h.specs.at(-1).album, undefined)
})

await check("a topic the Mac has drawn a picture for shows it as the tile, the state's disc and the count over it", async () => {
  const topics = `
local S = require("state")
local T = {}
function T.glance(c) return { topic = S.test_topic, waiting = S.test_waiting or 0 } end
return T`
  const h = await harness({ topics, stored: CAR, plugged: 'none', connected: [CAR] })
  h.vm.call('start')
  h.vm.call('topic', { id: 'ferry', badge: 'Ferry', title: 'Ferry times', symbol: '⛴️' }, 1)
  h.vm.call('phase', 'listening')
  assert.ok(artOps(h.specs.at(-1)).includes('"text":"⛴️"'), 'no picture yet: its symbol')
  h.art = [{ pk: 1, topic_id: 'ferry', title_hash: 'f1', width: 256, height: 256, at: 1, data: 'RkVSUlk=' }]
  h.vm.call('phase', 'speaking')
  const spec = h.specs.at(-1)
  const ops = artOps(spec)
  assert.ok(ops.includes('"op":"image"') && ops.includes('"data":"RkVSUlk="'), 'the picture is the tile')
  assert.ok(!ops.includes('"text":"⛴️"'), 'instead of the symbol')
  assert.ok(ops.includes('"text":"1"'), 'the count over it')
  assert.ok(spec.art.key.includes('a:f1'), 'its key names the picture, so a new one is drawn again')
})

// The owner, 2026-12-25, of a car screen whose one large line read "Hands-free off: the owner said
// “mic off”": "I don't need to be told what I said, and the message should be an aside that fades
// away, while the current status takes centre stage immediately."
await check('the large word is only ever what Jevons is doing now; what just happened is an aside that fades', async () => {
  const h = await harness({ stored: CAR, plugged: 'wireless', connected: [CAR] })
  h.vm.call('start')
  assert.equal(h.vm.call('word'), 'Hey Jevons')
  assert.equal(h.vm.call('aside'), '@0', 'nothing to tell')
  // Hands-free ends (turn.luau says how; what the owner did themselves comes with no reason).
  h.vm.call('ended', 'Hands-free off')
  assert.equal(h.vm.call('word'), 'Hey Jevons', 'the state, at once')
  assert.equal(h.vm.call('size'), 64, 'as large as ever')
  assert.equal(h.vm.call('aside'), 'Hands-free off@1')
  assert.deepEqual([...h.uiTimers().values()].map(t => t.delay), [4], 'shown in full for four seconds')
  // The state changes under it at once.
  h.vm.call('running', true)
  assert.equal(h.vm.call('word'), 'Thinking')
  assert.equal(h.vm.call('aside'), 'Hands-free off@1')
  h.vm.call('running', false)
  // It goes a step at a time, and is then gone for good.
  const seen = []
  for (let i = 0; i < 20 && h.uiTimers().size; i++) {
    const [[, t]] = [...h.uiTimers()]
    h.later(t.delay)
    h.elapse()
    seen.push(Number(h.vm.call('aside').split('@')[1]))
  }
  assert.equal(seen.length, 6, 'the hold, then gone in six steps')
  assert.ok(seen.every((o, i) => i === 0 || o < seen[i - 1]), 'each fainter than the last: ' + seen)
  assert.equal(h.vm.call('aside'), '@0')
  assert.equal(h.uiTimers().size, 0, 'and nothing left running')
  assert.equal(h.vm.call('words'), 'Hey Jevons | Leave car mode')
  // Hands-free ended for a reason the owner did not give: the reason is the aside.
  h.vm.call('ended', 'Hands-free off: nothing said for 30 s')
  assert.equal(h.vm.call('word'), 'Hey Jevons')
  assert.equal(h.vm.call('aside'), 'Hands-free off: nothing said for 30 s@1')
  // Back on: nothing is left to tell.
  h.vm.call('ended', null)
  assert.equal(h.vm.call('aside'), '@0')
  assert.equal(h.uiTimers().size, 0)
})

await check('how hands-free ended before car mode began is old news', async () => {
  const h = await harness({ stored: CAR, plugged: 'none', connected: [CAR] })
  h.vm.call('start')
  h.vm.call('ended', 'Hands-free off: nothing said for 30 s')
  h.vm.call('power', 'wireless')
  assert.equal(h.vm.call('on'), true)
  assert.equal(h.vm.call('words'), 'Hey Jevons | Leave car mode')
})

await check('a pause is a state: the word says so, and what holds it stands under it for as long', async () => {
  const h = await harness({ stored: CAR, plugged: 'wireless', connected: [CAR] })
  h.vm.call('start')
  h.vm.call('paused', 'another app is using the microphone')
  assert.equal(h.vm.call('word'), 'Paused')
  assert.equal(h.vm.call('size'), 64)
  assert.equal(h.vm.call('aside'), 'Another app is using the microphone@1')
  assert.equal(h.uiTimers().size, 0, 'it does not fade while the pause stands')
  h.vm.call('paused', null)
  assert.equal(h.vm.call('words'), 'Hey Jevons | Leave car mode')
})

await check('the preview shows the screen and steps through its states, and changes nothing else', async () => {
  const h = await harness({ stored: CAR, plugged: 'none' })
  h.vm.call('start')
  h.calls.splice(0)
  h.vm.call('did')
  assert.equal(h.vm.call('preview', true), true)
  assert.equal(h.vm.call('on'), false, 'car mode is not on')
  assert.equal(h.vm.call('taps'), 'car.preview.next,car.preview.close')
  const seen = []
  for (let i = 0; i < 9; i++) {
    const words = h.vm.call('words')
    assert.doesNotMatch(words, /owner|[“”"]/i, 'never the owner in the third person, nor their words back')
    seen.push(words.replace(' | Next state | Preview ' + (i + 1) + ' of 9 | Close preview', ''))
    h.vm.call('press', 'car.preview.next')
  }
  assert.deepEqual(seen, ['Hey Jevons', 'Listening', 'Thinking', 'Speaking', 'Hey Jevons | Hands-free off',
    'Hey Jevons | Hands-free off: nothing said for 30 s', 'Paused | Another app is using the microphone', 'Mic in use', 'Not listening'])
  assert.match(h.vm.call('words'), /^Hey Jevons \| Next state \| Preview 1 of 9/, 'and round again')
  // An aside in the preview fades as it does on the road.
  for (let i = 0; i < 4; i++) h.vm.call('press', 'car.preview.next')
  assert.equal(h.vm.call('aside'), 'Hands-free off@1')
  h.later(4); h.elapse()
  assert.match(h.vm.call('aside'), /^Hands-free off@0\.8/)
  assert.equal(h.vm.call('press', 'car.preview.close'), true)
  assert.equal(h.vm.call('word'), '', 'the screen is gone')
  assert.equal(h.uiTimers().size, 0)
  assert.deepEqual(h.calls, [], 'the phone was not kept awake, nor the media buttons or the sound taken')
  assert.equal(h.vm.call('did'), '', 'the microphone was not touched')
  assert.deepEqual(h.rows('SELECT choice FROM car_override'), [], 'and nothing was written')
  // The mode itself takes the screen from a preview, and none starts over it.
  h.vm.call('preview', true)
  h.vm.call('press', 'car.enter')
  assert.equal(h.vm.call('on'), true)
  assert.equal(h.vm.call('words'), 'Hey Jevons | Leave car mode')
  assert.equal(h.vm.call('preview', true), false)
})

// Whether the owner is in a car is a fact this phone writes for itself (presence_report), which
// the service copies into its presence store: a card that needs the car sleeps while it says away.
const reports = h => h.rows('SELECT context, source, state, confidence, signal FROM presence_report').map(r => Object.values(r).join(' '))

await check('the phone says whether the owner is in a car: present with a car connected, away once it has gone for good', async () => {
  const h = await harness({ stored: CAR })
  h.vm.call('start')
  assert.deepEqual(reports(h), ['car car_bluetooth away 0.6 disconnected'], 'no car is connected')
  h.bluetooth('CONNECTED', HEADSET)
  assert.deepEqual(reports(h), ['car car_bluetooth away 0.6 disconnected'], 'a headset is not a car')
  h.bluetooth('CONNECTED', CAR)
  assert.deepEqual(reports(h), ['car car_bluetooth present 0.9 bluetooth'], 'with no charger: being in the car is not car mode')
  assert.equal(h.vm.call('on'), false)
  const since = h.rows('SELECT since FROM presence_report')[0].since
  // The connection drops for a moment: the cards are not put away and brought back.
  h.bluetooth('DISCONNECTED', CAR)
  assert.deepEqual(reports(h), ['car car_bluetooth present 0.9 bluetooth'], 'still in the car within the grace period')
  assert.deepEqual([...h.uiTimers().values()].map(t => t.delay), [30])
  h.bluetooth('CONNECTED', CAR)
  assert.equal(h.uiTimers().size, 0, 'back: nothing is pending')
  assert.equal(h.rows('SELECT since FROM presence_report')[0].since, since, 'and the row was not written again')
  h.bluetooth('DISCONNECTED', CAR)
  h.elapse()
  assert.deepEqual(reports(h), ['car car_bluetooth away 0.6 disconnected'])
  // And back in: it is a level, as often as the owner comes and goes.
  h.bluetooth('CONNECTED', CAR)
  assert.deepEqual(reports(h), ['car car_bluetooth present 0.9 bluetooth'])
  assert.equal(h.rows('SELECT count(*) AS n FROM presence_report')[0].n, 1, 'one row, replaced in place')
})

await check('a connected phone renews its claim without recording another arrival', async () => {
  const followWall = follower()
  const h = await harness({ stored: CAR, connected: [CAR], followWall })
  h.vm.call('start')
  const report = () => h.rows('SELECT since, expires FROM presence_report')[0]
  const before = report()
  assert.ok(before.expires > before.since)
  const fire = () => {
    const [id, timer] = [...h.timers].find(([, timer]) => timer.delay === PRESENCE_HEARTBEAT)
    h.later(timer.delay)
    h.timers.delete(id)
    h.vm.invoke(timer.fn)
  }
  fire()
  const after = report()
  assert.equal(after.since, before.since)
  assert.ok(after.expires >= before.expires + 59_000)
  h.bluetooth('DISCONNECTED', CAR)
  h.elapse()
  assert.equal(report().expires, 0)
  assert.ok(![...h.timers.values()].some(timer => timer.delay === PRESENCE_HEARTBEAT))
  followWall(1000)
})

await check('a phone already in the car when the app starts says so at once, and one that restarts at home does not wait', async () => {
  const h = await harness({ stored: CAR, connected: [CAR] })
  h.vm.call('start')
  assert.deepEqual(reports(h), ['car car_bluetooth present 0.9 bluetooth'])
  // The app is killed in the car and starts again with no car: the row it left is put right.
  const again = await harness({ stored: CAR, device: h.db })
  again.vm.call('start')
  assert.deepEqual(reports(again), ['car car_bluetooth away 0.6 disconnected'])
  assert.equal(again.timers.size, 0, 'at once: this run never saw the car')
})

await check('a phone that cannot read Bluetooth says it does not know, which keeps no card back', async () => {
  for (const unreadable of [{ permission: 'denied', enabled: true }, { permission: 'granted', enabled: false }, { error: 'no' }]) {
    const h = await harness({ stored: CAR })
    h.unreadable = unreadable
    h.vm.call('start')
    assert.deepEqual(reports(h), ['car car_bluetooth unknown 0 unreadable'], JSON.stringify(unreadable))
    // A car heard of all the same is a car.
    h.bluetooth('CONNECTED', CAR)
    assert.deepEqual(reports(h), ['car car_bluetooth present 0.9 bluetooth'])
  }
})

// "Things to check here": the cards that are for the car, on the car screen, and no other card.
const CARDS = [
  { id: 'car-screen', badge: 'Car screen', title: 'Try the car screen', snoozed_until: 0, expires_at: 0 },
  { id: 'car-mic', badge: '', title: 'Hey Jevons from the driver’s seat', snoozed_until: 0, expires_at: 0 },
]

await check('the car screen says how many cards are for the car; a tap lists them, and the state takes the screen back', async () => {
  const h = await harness({ stored: CAR, plugged: 'wireless', connected: [CAR] })
  h.vm.call('start')
  assert.equal(h.vm.call('words'), 'Hey Jevons | Leave car mode', 'nothing for the car: nothing more on the screen')
  assert.equal(h.vm.call('said'), 'Nothing is waiting for the car.')
  h.carCards = CARDS
  h.later(6)
  assert.equal(h.vm.call('taps'), 'car.checks,car.leave')
  assert.equal(h.vm.call('word'), 'Hey Jevons', 'the state is still the one large word')
  assert.equal(h.vm.call('size'), 64)
  assert.equal(h.vm.call('button_title', 'car.checks'), '2 things to check here')
  assert.equal(h.vm.call('said'), '2 things to check in the car: Car screen and Hey Jevons from the driver’s seat.')
  // It stands while Jevons works: it is not an aside, and does not fade.
  h.vm.call('phase', 'listening')
  assert.equal(h.vm.call('word'), 'Listening')
  assert.equal(h.vm.call('taps'), 'car.checks,car.leave')
  h.vm.call('phase', 'idle')
  // One tap: the cards by name, and the way back.
  assert.equal(h.vm.call('press', 'car.checks'), true)
  assert.equal(h.vm.call('words'), 'To check in the car | Car screen | Hey Jevons from the driver’s seat | Back')
  assert.equal(h.vm.call('taps'), 'car.checks.back')
  assert.deepEqual([...h.uiTimers().values()].map(t => t.delay), [30], 'it goes by itself')
  // Jevons starts listening: the state has the screen again at once.
  h.vm.call('phase', 'listening')
  assert.equal(h.vm.call('word'), 'Listening')
  h.vm.call('phase', 'idle')
  assert.equal(h.vm.call('word'), 'Hey Jevons', 'and the list does not come back by itself')
  h.vm.call('press', 'car.checks')
  h.vm.call('press', 'car.checks.back')
  assert.equal(h.vm.call('taps'), 'car.checks,car.leave')
  assert.equal(h.uiTimers().size, 0)
  h.vm.call('press', 'car.checks')
  h.elapse()
  assert.equal(h.vm.call('taps'), 'car.checks,car.leave', 'left alone, it went')
  // The list goes with the screen: leaving car mode with it up does not bring it back next time.
  h.vm.call('press', 'car.checks')
  h.vm.call('press', 'car.leave')
  assert.equal(h.uiTimers().size, 0)
  h.vm.call('press', 'car.enter')
  assert.equal(h.vm.call('taps'), 'car.checks,car.leave')
  // One card; one put away by the owner until a time is not for now.
  h.carCards = [CARDS[0], { ...CARDS[1], snoozed_until: 9e15 }]
  h.later(6)
  assert.equal(h.vm.call('button_title', 'car.checks'), '1 thing to check here')
  assert.equal(h.vm.call('said'), '1 thing to check in the car: Car screen.')
  // Many: the list names the first few and counts the rest.
  h.carCards = [1, 2, 3, 4, 5, 6].map(n => ({ id: 'c' + n, badge: 'Card ' + n, title: 'T', snoozed_until: 0, expires_at: 0 }))
  h.later(6)
  h.vm.call('press', 'car.checks')
  assert.equal(h.vm.call('words'), 'To check in the car | Card 1 | Card 2 | Card 3 | Card 4 | and 2 more | Back')
  assert.equal(h.vm.call('said'), '6 things to check in the car: Card 1, Card 2, Card 3, Card 4 and 2 more.')
  // The last card done while the list is up: back to the state.
  h.carCards = []
  h.later(6)
  assert.equal(h.vm.call('words'), 'Hey Jevons | Leave car mode')
})

await check('the in-the-car preview shows the cue with the real cards, car mode off, and changes nothing', async () => {
  const h = await harness({ stored: CAR, plugged: 'none' })
  h.vm.call('start')
  h.calls.splice(0)
  h.vm.call('did')
  const before = JSON.stringify(reports(h))
  assert.equal(h.vm.call('here'), true)
  assert.equal(h.vm.call('on'), false, 'car mode is not on')
  assert.equal(h.vm.call('words'), 'Hey Jevons | No card is waiting for the car, so nothing more would show. | Preview: as in the car | Close preview')
  assert.equal(h.vm.call('taps'), 'car.preview.close')
  h.carCards = CARDS
  h.later(6)
  assert.equal(h.vm.call('taps'), 'car.checks,car.preview.close')
  assert.equal(h.vm.call('button_title', 'car.checks'), '2 things to check here')
  h.vm.call('press', 'car.checks')
  assert.equal(h.vm.call('words'), 'To check in the car | Car screen | Hey Jevons from the driver’s seat | Back')
  h.vm.call('press', 'car.checks.back')
  assert.equal(h.vm.call('taps'), 'car.checks,car.preview.close')
  // It says what arriving would do, and sounds nothing.
  assert.match(h.vm.call('words'), /would chime once/)
  h.vm.call('chime_set', 'car.chime.off')
  assert.match(h.vm.call('words'), /would not chime: it is off/)
  h.vm.call('chime_set', 'car.chime.on')
  assert.equal(sounds(h), 0)
  // Whether "Hey Jevons" is heard is what the host says of it now, never a picture of it.
  h.vm.call('hearing', 'Listening for “Hey Jevons” now: say it to check. Last heard Fri 12:50.')
  assert.match(h.vm.call('words'), /^Hey Jevons \| Listening for “Hey Jevons” now: say it to check\. Last heard Fri 12:50\. \|/)
  h.vm.call('listening', false)
  h.vm.call('hearing', 'Not listening: listening is not running.')
  assert.match(h.vm.call('words'), /^Not listening \| Not listening: listening is not running\./)
  h.vm.call('listening', true)
  h.vm.call('hearing', '')
  // The other preview takes its place, and it takes the other's.
  assert.equal(h.vm.call('preview', true), true)
  assert.equal(h.vm.call('taps'), 'car.preview.next,car.preview.close')
  assert.equal(h.vm.call('here'), true)
  assert.equal(h.vm.call('press', 'car.preview.close'), true)
  assert.equal(h.vm.call('word'), '', 'the screen is gone')
  assert.equal(h.uiTimers().size, 0)
  assert.deepEqual(h.calls, [], 'the phone was not kept awake, nor the media buttons or the sound taken')
  assert.equal(h.vm.call('did'), '', 'the microphone was not touched')
  assert.equal(JSON.stringify(reports(h)), before, 'and the phone did not say it was in a car')
  // The mode itself takes the screen, and no preview starts over it.
  h.vm.call('here')
  h.vm.call('press', 'car.enter')
  assert.equal(h.vm.call('on'), true)
  assert.equal(h.vm.call('taps'), 'car.checks,car.leave')
  assert.equal(h.vm.call('here'), false)
})

// The chime on getting into the car (presence.md). Nothing here makes a sound: what is asked of
// the host (the audio, then the clip) is what is looked at.
const arrivals = h => h.rows('SELECT since, outcome FROM car_arrival')
// Away for `away` seconds, then into the car and onto the charger, with the cards for it.
async function arrive({ away = 700, cards = CARDS, power = true, device, before } = {}) {
  const h = await harness({ stored: CAR, device })
  h.vm.call('start')
  h.carCards = cards
  // (The wall clock follows the machine's, so time gone is put into the rows.)
  h.db.prepare('UPDATE presence_report SET since = since - ?').run(away * 1000)
  before?.(h)
  h.bluetooth('CONNECTED', CAR)
  if (power) h.vm.call('power', 'wireless')
  return h
}
// Time passes a step at a time, what is due running as it goes.
const run = (h, seconds) => {
  for (let i = 0; i < seconds; i++) {
    h.later(1)
    h.db.exec('UPDATE car_arrival SET up_at = up_at - 1000 WHERE up_at > 0')
    h.elapse()
  }
}

await check('an arrival sounds one chime, ten seconds after car mode comes up, once', async () => {
  const h = await arrive()
  assert.deepEqual(arrivals(h).map(a => a.outcome), [''])
  assert.equal(h.vm.call('gate', 'topic:car-screen'), 'silent', 'the card is posted quietly: the chime stands for it')
  assert.equal(h.vm.call('gate', 'topic:car-mic'), 'silent')
  assert.equal(h.vm.call('gate', 'topic:other'), '', 'no other card is touched')
  assert.equal(h.vm.call('gate', 'notice:disk'), '')
  run(h, 9)
  assert.equal(sounds(h), 0, 'the car has its own noises first')
  h.calls.splice(0)
  run(h, 3)
  assert.equal(sounds(h), 1)
  assert.deepEqual(h.calls.filter(c => c[0] !== 'media_session').slice(0, 2), [['focus', 'gain_transient_may_duck'], ['play', 'alert.wav']], 'the audio first, then the sound')
  assert.deepEqual(arrivals(h).map(a => a.outcome), ['chime'])
  run(h, 5)
  assert.deepEqual(h.calls.at(-1), ['focus', 'none'], 'and the audio is given back')
  // A blip, a charger bump and a restart: the same stay, nothing more.
  h.bluetooth('DISCONNECTED', CAR)
  h.bluetooth('CONNECTED', CAR)
  run(h, 20)
  assert.equal(sounds(h), 1)
  const again = await harness({ stored: CAR, plugged: 'wireless', connected: [CAR], device: h.db })
  again.carCards = CARDS
  again.vm.call('start')
  run(again, 20)
  assert.equal(sounds(again), 0, 'a restart does not say it again')
  assert.equal(again.rows('SELECT * FROM car_arrival').length, 1)
})

await check('a reconnection is not an arrival', async () => {
  const h = await arrive({ away: 500 })
  assert.deepEqual(arrivals(h), [])
  assert.equal(h.vm.call('gate', 'topic:car-screen'), '')
  run(h, 30)
  assert.equal(sounds(h), 0)
})

await check('in a pocket it says nothing, and the card alerts as ever after a moment', async () => {
  const h = await arrive({ power: false })
  assert.equal(h.vm.call('gate', 'topic:car-screen'), 'wait', 'the charger may be a moment away')
  run(h, 25)
  h.db.exec('UPDATE presence_report SET since = since - 25000; UPDATE car_arrival SET since = since - 25000')
  assert.equal(h.vm.call('gate', 'topic:car-screen'), '')
  assert.equal(sounds(h), 0)
  // Onto the charger later in the same drive: the cue first appears then.
  h.vm.call('power', 'wireless')
  run(h, 15)
  assert.equal(sounds(h), 1)
})

for (const [what, set, clear] of [
  ['a call', h => h.audio.mode = 'in_call', h => h.audio.mode = 'normal'],
  ['a navigation prompt', h => h.audio.playing = ['media', 'assistance_navigation_guidance'], h => h.audio.playing = ['media']],
  ['a turn', h => h.vm.call('phase', 'listening'), h => h.vm.call('phase', 'idle')],
  ['a reply owed', h => h.vm.call('running', true), h => h.vm.call('running', false)],
  ['a dictation app', h => h.vm.call('elsewhere', true), h => h.vm.call('elsewhere', false)],
]) await check('it waits through ' + what + ' for a quiet moment, and gives up after two minutes', async () => {
  const h = await arrive()
  set(h)
  run(h, 40)
  assert.equal(sounds(h), 0)
  clear(h)
  run(h, 5)
  assert.equal(sounds(h), 1, 'music alone does not hold it: it ducks')
  const late = await arrive()
  set(late)
  run(late, 140)
  clear(late)
  run(late, 10)
  assert.equal(sounds(late), 0)
  assert.deepEqual(arrivals(late).map(a => a.outcome), ['gave_up'])
})

await check('it sounds only when the audio is given', async () => {
  const h = await arrive()
  h.refuseFocus = true
  run(h, 20)
  assert.equal(sounds(h), 0)
  h.refuseFocus = false
  run(h, 5)
  assert.equal(sounds(h), 1)
})

await check('cut off, it stops and is not said again', async () => {
  const h = await arrive()
  run(h, 9)
  h.later(2)
  for (let i = 0; i < 4 && sounds(h) === 0; i++) h.elapse()
  assert.equal(sounds(h), 1)
  h.vm.call('system', 'audio', 'focus', { change: 'loss_transient_can_duck' })
  run(h, 30)
  assert.ok(h.calls.some(c => c[0] === 'stop_audio'))
  assert.equal(sounds(h), 1)
  assert.deepEqual(arrivals(h).map(a => a.outcome), ['dropped'])
})

await check('off, muted or nothing for the car: no chime, and the cards alert as ever', async () => {
  const off = await arrive({ before: h => assert.equal(h.vm.call('chime_set', 'car.chime.off'), true) })
  assert.equal(off.vm.call('gate', 'topic:car-screen'), '')
  assert.equal(off.vm.call('chime_rows'), 'Off,Chime')
  const muted = await arrive({ before: h => h.db.prepare('INSERT INTO output_mute (pk, muted, at) VALUES (1, 1, 1)').run() })
  assert.equal(muted.vm.call('gate', 'topic:car-screen'), '')
  const none = await arrive({ cards: [] })
  for (const h of [off, muted, none]) run(h, 140)
  assert.deepEqual([off, muted, none].map(sounds), [0, 0, 0])
  assert.deepEqual([off, muted, none].map(h => arrivals(h)[0].outcome), ['off', 'muted', 'none'])
})

if (failed) {
  console.error(`${failed} car mode check(s) failed`)
  process.exit(1)
}
console.log('car mode: ok')
