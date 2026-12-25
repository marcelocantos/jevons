// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Local config is rows (docs/design/local-config.md): a setting's value is its `setting` row, a
// change is a write to it, and whoever shows or uses it hears of the change through a watch on
// the rows, on a host that keeps the watch in sqlpipe and on one that does not. An upgrade from a
// bundle that kept settings in host preferences loses none of them, however often it runs.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'
import { declaredNames, under } from './policy.mjs'
const source = name => readFileSync(new URL('../../padmod/bundle/' + name + '.luau', import.meta.url), 'utf8')

// hostWatch: the host has host.device_watch (as a new app does). Here it asks each watched query
// again after every write through the host, as sqlpipe's query watch does, and tells a watcher
// whose rows differ; hostWrite is a write the module did not make (the host's own, on a device).
async function pad({ prefs = {}, device = new DatabaseSync(':memory:'), hostWatch = false, refuse = null } = {}) {
  const events = [], timers = [], invalidated = { n: 0 }
  let tables = []
  const rows = (db, sql, args) => db.prepare(sql).all(...(Array.isArray(args) ? args : [])).map(r => ({ ...r }))
  const watched = new Map()
  let tokens = 0
  let vm
  const tell = () => {
    for (const w of watched.values()) {
      const now = rows(device, w.sql)
      const sig = JSON.stringify(now)
      if (sig !== w.sig) { w.sig = sig; timers.push(() => vm.invoke(w.fn, now)) }
    }
  }
  const api = {
    now: () => 1000,
    after: (_, fn) => timers.push(fn),
    event: (kind, text) => { events.push([kind, text]) },
    invalidate: () => { invalidated.n++ },
    pref: name => prefs[name] ?? null,
    set_pref: (name, value) => { assert.equal(value ?? null, null, 'a host preference is only ever deleted'); delete prefs[name] },
    chat_info: () => ({ state: 'live', seq: 1 }),
    chat_query: () => [],
    device_schema: statements => { tables = declaredNames(statements); for (const s of statements) device.exec(s.replace(/^CREATE TABLE /, 'CREATE TABLE IF NOT EXISTS ')); return true },
    device_exec: (sql, args) => {
      if (refuse && refuse.test(sql)) throw new Error('the device store is full')
      const n = under(device, 'w', tables, () => device.prepare(sql).run(...(Array.isArray(args) ? args : [])).changes)
      tell()
      return n
    },
    device_query: (sql, args) => under(device, 'r', tables, () => rows(device, sql, args)),
  }
  if (hostWatch) {
    api.device_watch = (sql, fn) => {
      const token = ++tokens
      const w = { sql, fn, sig: null }
      watched.set(token, w)
      const now = under(device, 'r', tables, () => rows(device, sql))
      w.sig = JSON.stringify(now)
      timers.push(() => vm.invoke(fn, now))
      return token
    }
    api.device_unwatch = token => { watched.delete(token); return true }
  }
  vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
  vm.load({ clock: source('clock'), json: source('json'), facts: source('facts'), settings: source('settings'),
    state: `return { can = function(name) return name == "device_watch" and ${hostWatch} end }`,
    probe: `local facts = require("facts") local settings = require("settings")
local heard, seen = 0, {}
facts.on_settings(function() heard += 1 end)
local mine
return {
  setting = facts.setting, set = facts.set_setting, heard = function() return heard end,
  watching = facts.watching, shown = settings.shown, sheet = settings.watching, problem = settings.problem,
  watch = function(sql) mine = facts.watch(sql, function(rows) table.insert(seen, #rows) end) end,
  unwatch = function() facts.unwatch(mine) end,
  seen = function() return seen end,
}` }, 'probe')
  const run = () => { for (let i = 0; i < 20 && timers.length; i++) for (const fn of timers.splice(0)) typeof fn === 'function' && fn.length === 0 && !fn.name ? fn() : vm.invoke(fn) }
  run()
  const hostWrite = (sql, ...args) => { device.prepare(sql).run(...args); tell(); run() }
  return { vm, device, events, prefs, invalidated, run, hostWrite, watched, rows: sql => rows(device, sql) }
}

for (const hostWatch of [false, true]) {
  const where = hostWatch ? 'host watch' : 'older host'
  const p = await pad({ hostWatch })

  // Every setting the app has is a row the service can read, with whose it is.
  const known = p.rows('SELECT name, scope FROM setting_known ORDER BY name')
  assert.ok(known.length >= 15, `${where}: the catalogue is written`)
  assert.deepEqual(known.find(r => r.name === 'left_handed'), { name: 'left_handed', scope: 'device' })
  assert.deepEqual(known.find(r => r.name === 'jevonsVoicePause'), { name: 'jevonsVoicePause', scope: 'global' })
  assert.deepEqual(p.rows("SELECT DISTINCT scope FROM setting_known ORDER BY scope"), [{ scope: 'device' }, { scope: 'global' }])
  assert.equal(p.vm.call('problem'), null)

  // One watch stands for the life of the bundle: every reader of a setting reads its answer.
  assert.equal(p.vm.call('watching'), 1, `${where}: the settings' own watch`)
  if (hostWatch) assert.equal(p.watched.size, 1, 'kept by the host')

  // A write is a row, read back at once, and its watchers hear of it.
  const before = p.vm.call('heard')
  assert.equal(p.vm.call('set', 'left_handed', true), true)
  assert.equal(p.vm.call('setting', 'left_handed', 'jevonsLeftHanded'), true, `${where}: read at once, before any watch is told`)
  assert.deepEqual(p.rows("SELECT value FROM setting WHERE name = 'left_handed'"), [{ value: 'true' }])
  p.run()
  assert.equal(p.vm.call('heard'), before + 1, `${where}: the watchers of the rows are told once`)
  // The same value written again changes no row and tells nobody.
  p.vm.call('set', 'left_handed', true)
  p.run()
  assert.ok(p.vm.call('heard') <= before + 2)

  // The Settings sheet watches the rows it shows while it is up, and no longer.
  assert.equal(p.vm.call('sheet'), false)
  p.vm.call('shown', true)
  p.vm.call('shown', true)
  p.run()
  assert.equal(p.vm.call('sheet'), true)
  assert.equal(p.vm.call('watching'), 7, `${where}: the sheet's watches stand beside the settings' own`)
  const drawn = p.invalidated.n
  p.vm.call('set', 'mute_media', true)
  p.run()
  assert.ok(p.invalidated.n > drawn, `${where}: a change while the sheet is up draws it again`)
  p.vm.call('shown', false)
  p.run()
  assert.equal(p.vm.call('sheet'), false)
  assert.equal(p.vm.call('watching'), 1, `${where}: the sheet's watches end when it goes`)
  if (hostWatch) assert.equal(p.watched.size, 1, 'and the host has let them go')

  // Any part may watch any of its facts, and stop.
  p.vm.call('watch', 'SELECT listening FROM ears')
  p.run()
  assert.deepEqual(p.vm.call('seen'), [0], `${where}: the rows as they stand, first`)
  p.vm.call('set', 'barge_in', false)
  p.run()
  assert.deepEqual(p.vm.call('seen'), [0], `${where}: a write to another table is not its business`)
  if (hostWatch) {
    // A write the module did not make (the host's own) is heard too: the watch is on the database.
    p.hostWrite('INSERT INTO ears (pk, listening, at) VALUES (1, 0, 5)')
    assert.deepEqual(p.vm.call('seen'), [0, 1])
    p.hostWrite("INSERT INTO setting (name, value, at) VALUES ('jevonsVoiceCue', 'false', 9)")
    assert.equal(p.vm.call('setting', 'jevonsVoiceCue', 'jevonsVoiceCue'), false, 'a row written under the module is what it reads')
  }
  p.vm.call('unwatch')
  const count = p.vm.call('seen').length
  p.hostWrite('DELETE FROM ears')
  assert.equal(p.vm.call('seen').length, count, `${where}: an ended watch is not told`)
  assert.deepEqual(p.events.filter(e => e[0] === 'client.error'), [], `${where}: nothing failed`)
  assert.equal(p.events.filter(e => e[0] === 'client.settings' && e[1].includes(hostWatch ? 'kept by the host' : 'kept by the bundle')).length, 1, `${where}: which keeps the watches is said once`)
  p.vm.close()
}

{
  // An upgrade: what an earlier bundle kept in host preferences becomes rows, and nothing is lost.
  const device = new DatabaseSync(':memory:')
  const prefs = { jevonsLeftHanded: true, jevonsVoicePause: 6, jevonsVoiceId: 'com.apple.voice."x"', jevonsVoiceCue: false, jevonsVoiceMuteMedia: true, jevonsUnrelated: 'kept' }
  // A setting that already has a row keeps the row: its preference is the older of the two.
  device.exec("CREATE TABLE setting (pk INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, value TEXT NOT NULL, at INTEGER NOT NULL)")
  device.exec("INSERT INTO setting (name, value, at) VALUES ('jevonsVoicePause', '4', 77), ('jevonsVoiceRecognition', '\"hosted\"', 78)")
  const p = await pad({ prefs, device })
  const values = () => Object.fromEntries(p.rows('SELECT name, value FROM setting').map(r => [r.name, JSON.parse(r.value)]))
  const want = { jevonsVoicePause: 4, jevonsVoiceRecognition: 'hosted', left_handed: true, device_voice: 'com.apple.voice."x"', jevonsVoiceCue: false, mute_media: true }
  assert.deepEqual(values(), want)
  assert.deepEqual(p.rows("SELECT at FROM setting WHERE name = 'jevonsVoicePause'"), [{ at: 77 }], 'the row it had is untouched')
  assert.deepEqual(p.prefs, { jevonsUnrelated: 'kept' }, 'each preference goes once its row holds it, and no other')
  assert.ok(p.events.some(e => e[0] === 'client.settings' && /moved 4 settings/.test(e[1])), JSON.stringify(p.events))
  assert.equal(p.vm.call('setting', 'left_handed', 'jevonsLeftHanded'), true)
  assert.equal(p.vm.call('problem'), null)
  const snapshot = JSON.stringify(p.rows('SELECT * FROM setting ORDER BY name')) + JSON.stringify(p.rows('SELECT * FROM setting_known ORDER BY name'))
  p.vm.close()

  // The next start, and the one after, find nothing to do and write nothing.
  for (let i = 0; i < 2; i++) {
    const again = await pad({ prefs, device })
    assert.equal(JSON.stringify(again.rows('SELECT * FROM setting ORDER BY name')) + JSON.stringify(again.rows('SELECT * FROM setting_known ORDER BY name')), snapshot, 'idempotent')
    assert.ok(!again.events.some(e => e[0] === 'client.settings' && /moved/.test(e[1])), 'nothing moved twice')
    again.vm.close()
  }
}

{
  // A setting that cannot be moved keeps its preference, says so, and is still the owner's value.
  const prefs = { jevonsLeftHanded: true }
  const p = await pad({ prefs, refuse: /INTO setting \(/ })
  assert.deepEqual(p.prefs, { jevonsLeftHanded: true }, 'the preference stays until its row holds it')
  assert.equal(p.vm.call('setting', 'left_handed', 'jevonsLeftHanded'), true, 'and is still read')
  assert.ok(p.events.some(e => e[0] === 'client.error'), 'said in the log')
  assert.match(p.vm.call('problem'), /could not be (kept|read)/, 'and on the sheet')
  p.vm.close()
}

{
  // A change that cannot be written is the owner's choice until the app restarts, and is said.
  const p = await pad({ refuse: /INTO setting \(/ })
  assert.equal(p.vm.call('set', 'left_handed', true), false)
  assert.equal(p.vm.call('setting', 'left_handed', 'jevonsLeftHanded'), true)
  assert.match(p.vm.call('problem'), /could not be kept/)
  p.vm.close()
}
console.log('settings_test: ok')
