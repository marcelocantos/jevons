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

const source = name => readFileSync(new URL('../../padmod/bundle/' + name + '.luau', import.meta.url), 'utf8')

const CAR = '02:00:00:AA:BB:01'
const OTHER_CAR = '02:00:00:AA:BB:02'
const HEADSET = '02:00:00:AA:BB:99'
const ACL = 'android.bluetooth.device.action.ACL_'
const DEVICE = 'android.bluetooth.device.extra.DEVICE'

const STEREO = { major: 'audio_video', device: 'audio_video_car_audio', device_value: 0x0420 }
const PHONE = { major: 'phone', device: 'phone_smart', device_value: 0x020c }
const HANDSFREE = { major: 'audio_video', device: 'audio_video_handsfree', device_value: 0x0408 }
const EARBUDS = { major: 'audio_video', device: 'audio_video_wearable_headset', device_value: 0x0404 }

// host.keyed_hash: each phone has a key of its own, so its ids are its own.
const hashed = (phone, text) => createHmac('sha256', phone).update(text).digest('hex')
const ADDRESS = /[0-9a-f]{2}(:[0-9a-f]{2}){5}/i

async function harness({ stored, plugged = 'none', connected = [], bonded = [], device, fromService = [], phone = 'fold', oldHost = false } = {}) {
  const facts = deviceFacts(undefined, device)
  const h = { calls: [], logs: [], timers: new Map(), next: 1, keystore: new Map(), connected, plugged, bonded, db: facts.db, rows: facts.query, fromService }
  if (stored) h.keystore.set('cars', stored)
  const api = {
    ...facts.host,
    chat_query: sql => sql.includes('FROM car_shared') ? h.fromService : [],
    ...(oldHost ? {} : { keyed_hash: text => hashed(phone, text) }),
    watch: () => true,
    system_ui: w => ({ keep_awake: w.keep_awake }),
    wake_lock: on => { h.calls.push(['wake_lock', on]); return on },
    facts: (name, cb) => { h.vm.invoke(cb, { bonded: h.bonded, connected: { headset: h.connected.map(address => ({ address })) } }); return null },
    power: () => ({ plugged: h.plugged }),
    keychain_get: (name, cb) => { h.vm.invoke(cb, h.keystore.has(name) ? { value: h.keystore.get(name) } : {}); return null },
    keychain_set: (name, value, cb) => { h.keystore.set(name, value); h.vm.invoke(cb, { stored: true }); return null },
    media_session: spec => { h.calls.push(['media_session', spec == null ? null : spec.actions.length]); return null },
    audio_session: spec => { h.calls.push(['focus', spec.focus]); return { ok: true } },
    open: target => { h.calls.push(['open', target.data ?? target]); return null },
    event: (stream, what, detail) => { h.logs.push(JSON.stringify([stream, what, detail])); return null },
    log: (...a) => { h.logs.push(JSON.stringify(a)); return null },
    after: (delay, fn) => { const t = h.next++; h.timers.set(t, { delay, fn }); return t },
    cancel: t => { h.timers.delete(t); return null },
    invalidate: () => null,
  }
  h.toasts = []
  h.vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
  h.vm.load({
    state: source('state'),
    clock: source('clock'),
    json: source('json'), facts: source('facts'),
    system: source('system'),
    car: source('car'),
    voice: `
local V = { phase = "idle", did = {} }
local M = {}
function M.phase() return V.phase end
function M.set_backlog(p) table.insert(V.did, "backlog:" .. p) end
function M.talk(said) table.insert(V.did, "talk") return true end
function M.action(id) table.insert(V.did, id) return true end
function M.yield(why) table.insert(V.did, "yield") return true end
function M.sending() return false end
function M.set(phase) V.phase = phase if M.on_phase then M.on_phase(phase) end end
function M.did() local d = table.concat(V.did, ",") V.did = {} return d end
return M
`,
    probe: `
local S = require("state")
local system = require("system")
local voice = require("voice")
local car = require("car")
S.platform = "android"
S.lifecycle = "active"
S.chat = {}
S.capabilities = { audio_session = true }
system.init({ platform = "android", application_id = "com.canticode.jevons",
  capabilities = { watch = true, wake_lock = true, bluetooth = true, facts_callback = true, audio_session = true, open = true } })
return {
  start = function() car.start() end,
  power = function(plugged) car.on_power({ plugged = plugged }) end,
  url = function(u) return car.open_url(u) end,
  system = function(source, name, data) return system.dispatch({ source = source, name = name, t = 0, data = data }) end,
  on = function() return car.on() end,
  word = function() local s = car.screen() return if s then s.children[1].text else "" end,
  cars = function()
    local s = car.section()
    if not s then return "none" end
    local out = {}
    for _, row in s.children do
      table.insert(out, if row.type == "toggle" then row.title .. (if row.value then "+" else "-") else row.text)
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
  did = function() return voice.did() end,
  cap = function() return S.voice_backlog_cap or 0 end,
  behind = function() S.lifecycle = "background" end,
  running = function(on) S.chat.running = on end,
  elsewhere = function(on) S.mic_elsewhere = on end,
  listening = function(on) S.not_listening = not on end,
  toast = function() return if S.toast then S.toast.text else "" end,
}
`,
  }, 'probe')
  // What the module put off until after it loaded.
  for (const [t, { delay, fn }] of [...h.timers]) if (delay === 0) { h.timers.delete(t); h.vm.invoke(fn) }
  h.bluetooth = (kind, address, more = {}) => h.vm.call('system', 'broadcast', ACL + kind, { extras: { [DEVICE]: { address, ...more } } })
  // Runs the timers now waiting (the grace period).
  h.elapse = () => { const due = [...h.timers.values()]; h.timers.clear(); for (const t of due) h.vm.invoke(t.fn) }
  return h
}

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
  assert.equal(h.vm.call('did'), 'backlog:all', 'every reply is said')
  assert.equal(h.vm.call('cap'), 3, 'only the newest few after a long absence')
  assert.deepEqual(h.calls, [['wake_lock', true], ['media_session', 3]], 'the phone stays awake and takes the media buttons')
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

await check('it outlasts a bump off the charger, and ends after the grace period', async () => {
  const h = await harness({ stored: CAR, plugged: 'wireless', connected: [CAR] })
  h.vm.call('start')
  h.vm.call('power', 'none')
  assert.equal(h.vm.call('on'), true, 'still on within the grace period')
  assert.deepEqual([...h.timers.values()].map(t => t.delay), [30])
  h.vm.call('power', 'wireless')
  assert.equal(h.timers.size, 0, 'back on the charger: nothing is pending')
  h.bluetooth('DISCONNECTED', CAR)
  assert.equal(h.vm.call('on'), true)
  h.vm.call('did')
  h.calls.splice(0)
  h.elapse()
  assert.equal(h.vm.call('on'), false, 'the car went: the mode ends')
  assert.equal(h.vm.call('did'), 'backlog:recent')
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
  assert.equal(h.timers.size, 0)
  assert.equal(h.vm.call('cars'), 'Desk headset-,Family car+', 'Settings offers each paired audio device')
  h.bluetooth('CONNECTED', CAR)
  assert.equal(h.vm.call('on'), true, 'a car stereo is a car by itself')
  assert.equal(h.keystore.size, 0, 'nothing is stored: the paired list is read each time')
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

await check('the cars arrive on the launch environment, stay in the keystore and are never logged', async () => {
  const h = await harness({ plugged: 'wireless', connected: [CAR] })
  h.vm.call('start')
  assert.equal(h.vm.call('on'), false, 'no car is known yet')
  assert.equal(h.vm.call('url', 'jevons://topic/1'), false, 'another link is not taken')
  assert.equal(h.vm.call('url', `jevons-env://cars?addresses=${encodeURIComponent(CAR.toLowerCase() + ',' + OTHER_CAR + ',not-an-address')}`), true)
  assert.equal(h.keystore.get('cars'), CAR + '\n' + OTHER_CAR, 'kept on the device, malformed ones dropped')
  assert.equal(h.vm.call('on'), true, 'the car it is connected to now counts at once')
  const logged = h.logs.join('\n')
  assert.ok(logged.includes('"count":2'), 'how many is logged')
  for (const a of [CAR, OTHER_CAR])
    assert.ok(!logged.toUpperCase().includes(a), 'an address is never logged')
})

await check('the media button starts a turn, and sends the one under way', async () => {
  const h = await harness({ stored: CAR, plugged: 'wireless', connected: [CAR] })
  h.vm.call('start')
  h.vm.call('did')
  assert.equal(h.vm.call('system', 'media', 'play', {}), true, 'the button is taken')
  assert.equal(h.vm.call('did'), 'talk')
  h.vm.call('phase', 'listening')
  assert.equal(h.vm.call('word'), 'Listening')
  h.vm.call('system', 'media', 'pause', {})
  assert.equal(h.vm.call('did'), 'voice.talk', 'pressed while listening, it sends')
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
  assert.deepEqual(h.calls, [['focus', 'gain_transient_may_duck']])
  assert.equal(h.vm.call('word'), 'Speaking')
  h.vm.call('system', 'audio', 'focus', { change: 'LOSS_TRANSIENT_CAN_DUCK' })
  assert.equal(h.vm.call('did'), '', 'a navigation prompt ducks the reply, which goes on')
  h.vm.call('system', 'audio', 'focus', { change: 'LOSS_TRANSIENT' })
  assert.equal(h.vm.call('did'), 'yield', 'a call: the reply stops and stays owed')
  h.vm.call('phase', 'idle')
  assert.deepEqual(h.calls.at(-1), ['focus', 'none'], 'the music comes back up')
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

if (failed) {
  console.error(`${failed} car mode check(s) failed`)
  process.exit(1)
}
console.log('car mode: ok')
