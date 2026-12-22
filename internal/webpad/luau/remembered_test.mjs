// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// A wiped device takes back each choice and keeps following newer values.
// Local choices and dated removals win over older replicas.

import { execFileSync } from 'node:child_process'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'
import { declaredNames, under } from './policy.mjs'
const source = name => readFileSync(new URL('../../padmod/bundle/' + name + '.luau', import.meta.url), 'utf8')

async function pad({ remembered, prefs = {}, device = new DatabaseSync(':memory:'), live = true } = {}) {
  const chat = new DatabaseSync(':memory:')
  if (remembered) {
    chat.exec(readFileSync(new URL('../../service/chat.sql', import.meta.url), 'utf8'))
    for (const [source, key, value] of remembered) chat.prepare('INSERT INTO remembered (source, key, value, at) VALUES (?, ?, ?, 1)').run(source, key, typeof value === 'string' ? value : JSON.stringify(value))
  }
  const events = [], timers = [], state = { live }
  let tables = [], ddl = ""
  const rows = (db, sql, args) => db.prepare(sql).all(...(Array.isArray(args) ? args : [])).map(r => ({ ...r }))
  const api = {
    now: () => 1000,
    after: (_, fn) => timers.push(fn),
    event: (kind, text) => { events.push([kind, text]) },
    invalidate: () => {},
    pref: name => prefs[name] ?? null,
    chat_info: () => ({ state: state.live ? 'live' : 'connecting', seq: 1 }),
    chat_query: (sql, args) => under(chat, 'chat', [], () => rows(chat, sql, args)),
    device_schema: statements => { ddl = statements.join(";\n") + ";"; tables = declaredNames(statements); for (const s of statements) device.exec(s.replace(/^CREATE TABLE /, 'CREATE TABLE IF NOT EXISTS ')); return true },
    device_exec: (sql, args) => under(device, 'w', tables, () => device.prepare(sql).run(...(Array.isArray(args) ? args : [])).changes),
    device_query: (sql, args) => under(device, 'r', tables, () => rows(device, sql, args)),
  }
  const vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
  vm.load({ clock: source('clock'), json: source('json'), facts: source('facts'), exchange: source('exchange'), state: 'return { can = function() return false end }',
    probe: `local facts = require("facts") local exchange = require("exchange") local told = 0
local result = 0
local function edit()
  exchange.request("POST", "/v1/thread/edit", {key="edit",thread="scratch",of="m",was="was",text="is"}, function(_,_,status) result=status end)
end
facts.on_restored(function() told += 1 end)
return { edit=edit, flush=exchange.flush, result=function() return result end, remove = facts.remove, restore = facts.restore, setting = facts.setting, set = facts.set_setting, told = function() return told end }` }, 'probe')
  for (const fn of timers.splice(0)) vm.invoke(fn)
  return { vm, chat, ddl, device, events, state, rows: sql => rows(device, sql) }
}

const remembered = [
  ['setting', 'left_handed', { name: 'left_handed', value: 'true', at: 5 }],
  ['setting', 'device_voice', { name: 'device_voice', value: '"com.apple.voice.\\"x\\""', at: 5 }],
  ['ears', '1', { pk: 1, listening: 0, at: 5 }],
  ['location_person', 'Sam', { name: 'Sam', spoken: 'sam', channel: 'signal', at: 5 }],
  ['reaction', 'm', { message_id: 'm', emoji: 'x', at: 5 }],
  ['setting', 'bad', { 'name) VALUES (1); --': 'x' }],
  ['setting', 'worse', 'not json'],
]

{
  const p = await pad({ remembered, live: false })
  p.vm.call('edit')
  p.vm.call('edit')
  assert.deepEqual(p.rows("SELECT id,revises,was,text FROM owner_message"), [{id:'edit',revises:'m',was:'was',text:'is'}])
  assert.equal(p.vm.call('result'), 0)
  p.chat.exec("INSERT INTO landing(owner_message,t3_message_id) VALUES('edit','t3')")
  p.vm.call('flush')
  assert.equal(p.vm.call('result'), 200)
  // Feed the Go inventory exactly what the bundled VM declared.
  execFileSync("go", ["test", "./service", "-run", "^TestEveryPadTableIsDeclared$", "-count=1"], {
    cwd: new URL("../../", import.meta.url), stdio:"inherit", env:{...process.env,GOWORK:"off",JEVONS_TEST_DEVICE_DDL:p.ddl}
  })
  p.vm.call('restore')
  assert.equal(p.rows('SELECT * FROM ears').length, 0, 'not before the replica is live')
  assert.equal(p.vm.call('setting', 'left_handed', 'old'), null, 'read before it comes back')
  p.state.live = true
  p.vm.call('restore')
  assert.equal(p.vm.call('told'), 1, 'whoever read these before is told')
  assert.equal(p.vm.call('setting', 'left_handed', 'old'), true)
  assert.equal(p.vm.call('setting', 'device_voice', 'old'), 'com.apple.voice."x"')
  assert.deepEqual(p.rows('SELECT listening FROM ears'), [{ listening: 0 }])
  assert.deepEqual(p.rows('SELECT name, spoken FROM location_person'), [{ name: 'Sam', spoken: 'sam' }])
  assert.equal(p.rows('SELECT * FROM reaction').length, 0, 'a table it does not name is not written')
  assert.equal(p.rows('SELECT * FROM setting').length, 2)
  p.vm.call('restore')
  assert.equal(p.vm.call('told'), 1, 'unchanged rows are inert')
  assert.equal(p.vm.call('remove', 'location_person', 'Sam'), true)
  p.vm.call('restore')
  assert.deepEqual(p.rows("SELECT name FROM location_person WHERE name='Sam'"), [])
  assert.deepEqual(p.rows("SELECT key FROM setting_removal WHERE source='location_person'"), [{key:'Sam'}])
  const write = p.chat.prepare("INSERT OR REPLACE INTO remembered (source,key,value,at) VALUES ('location_person','Lee',?,?)")
  write.run(JSON.stringify({name:'Lee',spoken:'lee',channel:'signal',at:7}),7)
  p.vm.call('restore')
  assert.deepEqual(p.rows("SELECT name FROM location_person WHERE name='Lee'"), [{name:'Lee'}])
  write.run(JSON.stringify({name:'Lee',removed:true,at:8}),8)
  p.vm.call('restore')
  assert.deepEqual(p.rows("SELECT name FROM location_person WHERE name='Lee'"), [])
  p.vm.close()
}
{
  // What it has stands.
  const p = await pad({ remembered })
  assert.equal(p.vm.call('set', 'left_handed', false), true)
  p.vm.call('restore')
  assert.equal(p.vm.call('setting', 'left_handed', 'old'), false)
  // Every name is read back as it was written.
  for (const v of ['', 'a"b\\c', 'é\n', 1.5, true]) {
    p.vm.call('set', 'probe', v)
    assert.equal(p.vm.call('setting', 'probe', 'old'), v)
  }
  p.vm.close()
}
{
  // A service from before it remembers nothing; the earlier bundle's preference is taken up once.
  const prefs = { old: true }
  const p = await pad({ prefs })
  p.vm.call('restore')
  assert.equal(p.vm.call('told'), 0)
  assert.deepEqual(p.events, [], 'and that is no error')
  assert.equal(p.vm.call('setting', 'left_handed', 'old'), true)
  assert.deepEqual(p.rows('SELECT name, value FROM setting'), [{ name: 'left_handed', value: 'true' }])
  prefs.old = false
  assert.equal(p.vm.call('setting', 'left_handed', 'old'), true)
  p.vm.close()
}
console.log('remembered: a wiped device takes back what it had, and nothing else: ok')
