// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// The portable names for charging, Bluetooth and keeping the pad awake
// (🎯T1483): each watches the platform's own broadcast, a broadcast reaches
// only the handlers of the event it feeds, and keep_awake asks both the
// screen and the CPU where the host has a wake lock.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'

const source = name => readFileSync(new URL('../../padmod/bundle/' + name + '.luau', import.meta.url), 'utf8')

const calls = []
let held = false
const api = {
  watch: (...args) => { calls.push(['watch', ...args]); return true },
  system_ui: (wanted) => { calls.push(['system_ui', wanted.keep_awake]); return { keep_awake: wanted.keep_awake } },
  wake_lock: (on) => { calls.push(['wake_lock', on]); held = on; return held },
  facts: (name, cb) => { calls.push(['facts', name, cb != null]); return null },
  permission: (name) => { calls.push(['permission', name]); return 'granted' },
}

async function vmFor(platform, capabilities) {
  const vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
  vm.load({
    system: source('system'),
    probe: `
local system = require("system")
system.init({ platform = "${platform}", application_id = "com.canticode.jevons",
  capabilities = { ${capabilities.map(c => `${c} = true`).join(', ')} } })
local heard = {}
return {
  on = function(event) return system.on(event, function(ev) table.insert(heard, event .. ":" .. ev.name) end) end,
  dispatch = function(source, name, data) return system.dispatch({ source = source, name = name, t = 0, data = data }) end,
  heard = function() return table.concat(heard, ",") end,
  awake = function(on) local r = system.keep_awake(on) return tostring(r.screen) .. "/" .. tostring(r.cpu) end,
  bluetooth = function() return system.bluetooth(function() end) end,
  permission = function(name) local got = "none" system.permission(name, false, function(s) got = s end) return got end,
}
`,
  }, 'probe')
  return vm
}

const android = await vmFor('android', ['watch', 'permission', 'wake_lock', 'bluetooth', 'facts_callback'])
for (const [event, action] of [
  ['power_connected', 'android.intent.action.ACTION_POWER_CONNECTED'],
  ['power_disconnected', 'android.intent.action.ACTION_POWER_DISCONNECTED'],
  ['bluetooth_connected', 'android.bluetooth.device.action.ACL_CONNECTED'],
  ['bluetooth_disconnected', 'android.bluetooth.device.action.ACL_DISCONNECTED'],
  ['bluetooth_audio', 'android.bluetooth.a2dp.profile.action.CONNECTION_STATE_CHANGED'],
  ['bluetooth_headset', 'android.bluetooth.headset.profile.action.CONNECTION_STATE_CHANGED'],
  ['bluetooth_state', 'android.bluetooth.adapter.action.STATE_CHANGED'],
]) {
  calls.splice(0)
  assert.equal(android.call('on', event), true, event)
  assert.deepEqual(calls, [['watch', 'broadcast', action, true]], `${event} watches ${action}`)
}
android.call('dispatch', 'broadcast', 'android.bluetooth.device.action.ACL_CONNECTED', { extras: {} })
android.call('dispatch', 'broadcast', 'android.intent.action.ACTION_POWER_CONNECTED', { extras: {} })
assert.equal(android.call('heard'),
  'bluetooth_connected:android.bluetooth.device.action.ACL_CONNECTED,power_connected:android.intent.action.ACTION_POWER_CONNECTED',
  'each broadcast reaches only the event it feeds')

calls.splice(0)
assert.equal(android.call('awake', true), 'true/true')
assert.deepEqual(calls, [['system_ui', true], ['wake_lock', true]])
assert.equal(android.call('awake', false), 'false/false')
assert.equal(held, false, 'keep_awake(false) lets the wake lock go')

calls.splice(0)
assert.equal(android.call('bluetooth'), true)
assert.deepEqual(calls, [['facts', 'bluetooth', true]], 'Bluetooth facts are read with a callback, never in the handler')
android.call('permission', 'bluetooth')
assert.deepEqual(calls.at(-1), ['permission', 'android.permission.BLUETOOTH_CONNECT'])

// An older host, or iOS: no wake lock, no Bluetooth facts; the screen alone stays awake.
const ios = await vmFor('ios', ['watch', 'permission'])
calls.splice(0)
assert.equal(ios.call('awake', true), 'true/false')
assert.deepEqual(calls, [['system_ui', true]], 'no wake lock is asked of a host without one')
assert.equal(ios.call('bluetooth'), false)
assert.equal(ios.call('on', 'bluetooth_connected'), false, 'iOS has no Bluetooth link event')
assert.equal(ios.call('on', 'bluetooth_audio'), true, 'iOS hears Bluetooth audio as a route change')
assert.equal(ios.call('permission', 'bluetooth'), 'undeclared')

// An Android host from before Bluetooth: the link and profile events carry a
// BluetoothDevice it cannot turn into a table, so they are not offered. The
// adapter's on/off state is plain numbers and still is; so is charging.
const older = await vmFor('android', ['watch', 'permission'])
for (const event of ['bluetooth_connected', 'bluetooth_disconnected', 'bluetooth_audio', 'bluetooth_headset']) {
  calls.splice(0)
  assert.equal(older.call('on', event), false, `${event} needs the host's bluetooth capability`)
  assert.deepEqual(calls, [], `${event} watches nothing on a host that cannot describe the device`)
}
calls.splice(0)
assert.equal(older.call('on', 'bluetooth_state'), true, 'the adapter state needs only watch')
assert.equal(older.call('on', 'power_connected'), true, 'charging needs only watch')
assert.equal(calls.length, 2)

console.log('ok system: charging, Bluetooth and keep-awake by portable names')
