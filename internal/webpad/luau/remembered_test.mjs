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

async function pad({ remembered, prefs = {}, device = new DatabaseSync(':memory:'), live = true, replace = {} } = {}) {
  const chat = new DatabaseSync(':memory:')
  if (remembered) {
    chat.exec(readFileSync(new URL('../../service/chat.sql', import.meta.url), 'utf8'))
    for (const [source, key, value] of remembered) chat.prepare('INSERT INTO remembered (source, key, value, at) VALUES (?, ?, ?, 1)').run(source, key, typeof value === 'string' ? value : JSON.stringify(value))
  }
  const events = [], timers = [], state = { live, up: 1000, fail: false, strayReads: 0 }
  let tables = [], ddl = ""
  const rows = (db, sql, args) => db.prepare(sql).all(...(Array.isArray(args) ? args : [])).map(r => ({ ...r }))
  const api = {
    now: () => state.up,
    after: (_, fn) => timers.push(fn),
    event: (kind, text) => { events.push([kind, text]) },
    invalidate: () => {},
    pref: name => prefs[name] ?? null,
    chat_info: () => ({ state: state.live ? 'live' : 'connecting', seq: 1 }),
    chat_query: (sql, args) => under(chat, 'chat', [], () => rows(chat, sql, args)),
    device_schema: statements => { ddl = statements.join(";\n") + ";"; tables = declaredNames(statements); for (const s of statements) device.exec(s.replace(/^CREATE TABLE /, 'CREATE TABLE IF NOT EXISTS ')); return true },
    device_exec: (sql, args) => under(device, 'w', tables, () => device.prepare(sql).run(...(Array.isArray(args) ? args : [])).changes),
    device_query: (sql, args) => {
      if (/^SELECT rowid AS id,/.test(sql)) state.strayReads++
      if (state.fail && /^SELECT rowid AS id,/.test(sql)) throw new Error('the device store did not answer')
      return under(device, 'r', tables, () => rows(device, sql, args))
    },
  }
  const vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
  vm.load({ clock: source('clock'), json: source('json'), facts: source('facts'), exchange: source('exchange'), state: 'return { can = function() return false end }',
    probe: `local facts = require("facts") local exchange = require("exchange") local told = 0
local result = 0
local function edit()
  exchange.edit({key="edit",thread="scratch",of="m",was="was",text="is"}, function(_,_,status) result=status end)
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
  // Which side keeps the watches is said once (facts.luau, client.settings): a note, not an error.
  assert.deepEqual(p.events.filter(e => e[0] !== 'client.settings'), [], 'and that is no error')
  assert.equal(p.vm.call('setting', 'left_handed', 'old'), true)
  assert.deepEqual(p.rows('SELECT name, value FROM setting'), [{ name: 'left_handed', value: 'true' }])
  prefs.old = false
  assert.equal(p.vm.call('setting', 'left_handed', 'old'), true)
  p.vm.close()
}
{
  // Whose time it is (clock.luau). A row of this device's own, or a removal, dated further ahead than
  // its clock or the service can vouch for was written while its clock ran fast, and the service never
  // took it. It is a choice the owner made here: it is kept, dated now, so the service takes it and a
  // later choice anywhere beats it. Left as it was, it would stand over every choice until its time
  // came, and the service would take it then over what was chosen in between.
  const HOUR = 3_600_000, now = Date.now()
  const p = await pad({ remembered: [
    ['setting', 'left_handed', { name: 'left_handed', value: 'true', at: now - 1000 }],
    ['ears', '1', { pk: 1, listening: 0, at: now - 1000 }],
    ['setting', 'kept', { name: 'kept', value: '1', at: now - 1000 }],
    ['setting', 'back', { name: 'back', value: '1', at: now - 1000 }],
  ] })
  p.device.prepare("INSERT INTO setting(name,value,at) VALUES('left_handed','false',?)").run(now + 2 * HOUR)
  p.device.prepare("INSERT INTO ears(pk,listening,at) VALUES(1,1,?)").run(now + 2 * HOUR + 5)
  // Removed while the clock was fast (R2): the removal is the owner's too.
  p.device.prepare("INSERT INTO setting_removal(source,key,at) VALUES('setting','kept',?)").run(now + 2 * HOUR + 10)
  // Removed and then chosen again, both while it was fast: the order they were written in is kept.
  p.device.prepare("INSERT INTO setting_removal(source,key,at) VALUES('setting','back',?)").run(now + 3 * HOUR)
  p.device.prepare("INSERT INTO setting(name,value,at) VALUES('back','2',?)").run(now + 3 * HOUR + 1)
  p.vm.call('restore')
  const near = (at, what) => assert.ok(at >= now - 1000 && at <= Date.now() + 1000, `${what} is dated ${at - Date.now()} ms from now`)
  const left = p.rows("SELECT value, at FROM setting WHERE name = 'left_handed'")[0]
  assert.equal(left.value, 'false', 'the choice made here is kept')
  near(left.at, 'the setting')
  const ears = p.rows('SELECT listening, at FROM ears')[0]
  assert.equal(ears.listening, 1)
  near(ears.at, 'the ears')
  const removal = p.rows("SELECT at FROM setting_removal WHERE key = 'kept'")[0]
  near(removal.at, 'the removal')
  assert.deepEqual(p.rows("SELECT name FROM setting WHERE name = 'kept'"), [], 'the removal stands over the service\'s older value: nothing is put back')
  const back = p.rows("SELECT value, at FROM setting WHERE name = 'back'")[0]
  assert.equal(back.value, '2', 'chosen again after it was removed: the choice stands')
  assert.ok(back.at > p.rows("SELECT at FROM setting_removal WHERE key = 'back'")[0].at, 'and is still later than the removal')
  assert.ok(left.at < ears.at && ears.at < removal.at && removal.at < back.at, 'the strays keep the order they were written in')
  assert.ok(p.events.some(e => e[0] === 'client.clock' && /dated 5 remembered choices again/.test(e[1])), JSON.stringify(p.events))
  // Nothing is left ahead for the service to take hours from now.
  for (const t of ['setting', 'ears', 'setting_removal']) assert.deepEqual(p.rows(`SELECT at FROM ${t} WHERE at > ${Date.now() + 60_000}`), [], t)
  // Once is enough: a second pass writes nothing.
  const told = p.vm.call('told')
  p.vm.call('restore')
  assert.equal(p.vm.call('told'), told)
  // Dated a little ahead (a clock a little fast), a row of the pad's is its choice, and stands as it is.
  p.device.prepare("UPDATE setting SET value = 'true', at = ? WHERE name = 'left_handed'").run(Date.now() + 10_000)
  const little = p.rows("SELECT at FROM setting WHERE name = 'left_handed'")[0].at
  p.vm.call('restore')
  assert.deepEqual(p.rows("SELECT value, at FROM setting WHERE name = 'left_handed'"), [{ value: 'true', at: little }])
  p.vm.close()
}
{
  // A pad whose clock is slow (R1). What the service remembers is dated by the service's clock, ten
  // minutes ahead of this pad's. It is the service's time: taken back as it is, never tested against
  // this clock, and not written again on every change to the chat. A choice made here is dated one
  // past it, so the service, which takes the later of two, takes it.
  const MIN = 60_000, real = Date.now, service = real()
  Date.now = () => real() - 10 * MIN
  try {
    const p = await pad({ remembered: [
      ['setting', 'left_handed', { name: 'left_handed', value: 'true', at: service - 1000 }],
      ['ears', '1', { pk: 1, listening: 0, at: service - 500 }],
    ] })
    p.vm.call('restore')
    assert.deepEqual(p.rows("SELECT value, at FROM setting WHERE name = 'left_handed'"), [{ value: 'true', at: service - 1000 }])
    assert.equal(p.vm.call('told'), 1)
    for (let i = 0; i < 3; i++) p.vm.call('restore')
    assert.equal(p.vm.call('told'), 1, 'what was put back is not put back again on every change')
    assert.ok(!p.events.some(e => e[0] === 'client.clock'), 'the service\'s times are no strays')
    assert.equal(p.vm.call('set', 'left_handed', false), true)
    const mine = p.rows("SELECT value, at FROM setting WHERE name = 'left_handed'")[0]
    assert.equal(mine.value, 'false')
    assert.equal(mine.at, service - 500 + 1, 'one past the latest time the service has shown, though that is ten minutes ahead of this clock')
    p.vm.call('restore')
    assert.deepEqual(p.rows("SELECT value, at FROM setting WHERE name = 'left_handed'"), [mine], 'the service\'s older value does not take the choice back')
    assert.equal(p.vm.call('remove', 'setting', 'left_handed'), true)
    assert.ok(p.rows("SELECT at FROM setting_removal WHERE key = 'left_handed'")[0].at > mine.at, 'a removal is later than the choice it removes')
    p.vm.call('restore')
    assert.deepEqual(p.rows("SELECT name FROM setting WHERE name = 'left_handed'"), [], 'and the service\'s value is not put back over it')
    p.vm.close()
  } finally {
    Date.now = real
  }
}
{
  // What the service holds is read as it holds it now (follow-up 1 of 2026-12-23). A time dated days
  // ahead is heard, and a choice is dated past it; when the service lowers it (it holds its stored
  // times to its clock when it starts) the next choice is dated now, not past the old time, which
  // the service would refuse until the app restarted.
  const DAY = 86_400_000, now = Date.now()
  const stored = [['setting', 'far', { name: 'far', value: '1', at: now + 3 * DAY }]]
  const p = await pad({ remembered: stored, live: false })
  p.vm.call('restore')
  p.vm.call('set', 'early', 'a')
  assert.ok(p.rows("SELECT at FROM setting WHERE name = 'early'")[0].at < now + DAY, 'a replica that is not live tells nothing: its copy is not heard')
  p.state.live = true
  p.vm.call('restore')
  p.vm.call('set', 'near', 'a')
  assert.equal(p.rows("SELECT at FROM setting WHERE name = 'near'")[0].at, now + 3 * DAY + 1, 'a live replica is heard: one past what it holds')
  // The service lowers it.
  const lowered = JSON.stringify({ name: 'far', value: '1', at: Date.now() - 5000 })
  p.chat.prepare("UPDATE remembered SET value = ?, at = ? WHERE source = 'setting' AND key = 'far'").run(lowered, Date.now() - 5000)
  p.vm.call('restore')
  p.vm.call('set', 'after', 'a')
  const after = p.rows("SELECT at FROM setting WHERE name = 'after'")[0].at
  assert.ok(after <= Date.now() + 1000, `the next choice is dated ${after - Date.now()} ms from now, not past the time the service held`)
  // What this pad wrote past the old time is a stray under the new one, and is dated now.
  assert.deepEqual(p.rows(`SELECT name FROM setting WHERE at > ${Date.now() + 60_000}`), [], 'nothing is left ahead for the service to refuse')
  p.vm.close()
}
{
  // facts.settle that cannot read the device's tables says so once, and tries again later, not on
  // every change of the chat.
  const HOUR = 3_600_000, now = Date.now()
  const p = await pad({ remembered: [['setting', 'x', { name: 'x', value: '1', at: now - 1000 }]] })
  p.device.prepare("INSERT INTO setting(name,value,at) VALUES('stray','1',?)").run(now + 2 * HOUR)
  p.state.fail = true
  for (let i = 0; i < 4; i++) p.vm.call('restore')
  assert.equal(p.state.strayReads, 1, 'a failed read is not repeated on every change')
  assert.equal(p.events.filter(e => e[0] === 'client.error' && /could not date the remembered choices/.test(e[1])).length, 1, JSON.stringify(p.events))
  p.state.fail = false
  p.vm.call('restore')
  assert.equal(p.state.strayReads, 1, 'it waits')
  p.state.up += 31
  p.vm.call('restore')
  assert.ok(p.state.strayReads > 1, 'then tries again')
  assert.ok(p.rows("SELECT at FROM setting WHERE name = 'stray'")[0].at <= Date.now() + 1000, 'and dates what it could not')
  p.vm.close()
}
console.log('remembered: a wiped device takes back what it had, and nothing else: ok')
