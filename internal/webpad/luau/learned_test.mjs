// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// Learned words in Settings (learned.luau, 🎯T1487). The list is the chat
// replica's learned_term rows, the most corrected first, and is absent
// while there are none. A tap on a word's Remove writes this device's
// learned_term_removal row, naming the replica's row and never the word,
// and the word leaves the list at once. A row the service has since given
// to nothing (another time on the same id) hides nothing. A write that
// fails leaves the word on the list and says so.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'

const source = (name) => readFileSync(new URL(`../../padmod/bundle/${name}.luau`, import.meta.url), 'utf8')
const modules = {
  learned: source('learned'),
  json: source('json'), facts: source('facts'),
  clock: source('clock'),
  decide: source('decide'),
  state: 'local S = {} function S.show_toast(text) S.toast = text end return S',
  main: `
local S = require("state")
local learned = require("learned")
local app = {}
function app.section() return learned.section() end
function app.act(id) return learned.action(id, nil) end
function app.toast() return S.toast end
return app`,
}

const CHAT_DDL = `CREATE TABLE learned_term (
  pk INTEGER PRIMARY KEY,
  term TEXT NOT NULL,
  uses INTEGER NOT NULL,
  learned_at INTEGER NOT NULL,
  last_at INTEGER NOT NULL
);`

async function boot({ chatTable = true, full = () => false, device = true } = {}) {
  const dbs = { device: new DatabaseSync(':memory:'), chat: new DatabaseSync(':memory:') }
  if (chatTable) dbs.chat.exec(CHAT_DDL)
  const rowsOf = (db, sql, args) => db.prepare(sql).all(...(Array.isArray(args) ? args : [])).map((row) => ({ ...row }))
  const host = (name, args) => {
    if (name === 'after') { if (args[0] === 0) pending.push(args[1]); return 1 }
    if (name === 'now') return 1_800_000_000
    if (name === 'event') return null
    if (name === 'invalidate') return null
    if (name === 'device_schema') {
      for (const ddl of args[0]) dbs.device.exec(String(ddl).replace(/^CREATE TABLE /, 'CREATE TABLE IF NOT EXISTS '))
      return true
    }
    if (name === 'device_exec') {
      if (full()) throw new Error('disk full')
      return dbs.device.prepare(args[0]).run(...(Array.isArray(args[1]) ? args[1] : [])).changes
    }
    if (name === 'device_query') return rowsOf(dbs.device, args[0], args[1])
    if (name === 'chat_query') return rowsOf(dbs.chat, args[0], args[1])
    throw new Error('unexpected host.' + name)
  }
  const pending = []
  const hostNames = ['after', 'now', 'event', 'invalidate', 'chat_query']
  if (device) hostNames.push('device_schema', 'device_exec', 'device_query')
  const vm = await createVM({ hostNames, host, variant: 'wasm' })
  vm.load(modules, 'main')
  for (const fn of pending.splice(0)) vm.invoke(fn)
  return { vm, dbs }
}

const learn = (h, pk, term, uses, learnedAt, lastAt) =>
  h.dbs.chat.prepare('INSERT INTO learned_term (pk, term, uses, learned_at, last_at) VALUES (?, ?, ?, ?, ?)').run(pk, term, uses, learnedAt, lastAt)
const list = (value) => Array.isArray(value) ? value : value && typeof value === 'object' ? Object.values(value) : []
const shown = (h) => list(h.vm.call('section')?.children).map((row) => list(row.children)[0].text)
const removals = (h) => h.dbs.device.prepare('SELECT pk, learned_at FROM learned_term_removal ORDER BY pk').all().map((r) => ({ ...r }))

let failed = 0
async function check(name, fn) {
  try {
    await fn()
    console.log('ok    ' + name)
  } catch (e) {
    failed += 1
    console.log('FAIL  ' + name)
    console.log(e.stack ?? String(e))
  }
}

await check('nothing learned: Settings has no section', async () => {
  const h = await boot()
  assert.equal(h.vm.call('section'), null)
  // An earlier service has no such table: still nothing, and no failure.
  const old = await boot({ chatTable: false })
  assert.equal(old.vm.call('section'), null)
})

await check('the learned words are listed, the most corrected first, each with its own Remove', async () => {
  const h = await boot()
  learn(h, 3, 'Solomon', 2, 1000, 5000)
  learn(h, 4, 'Canticode', 5, 1100, 4000)
  learn(h, 7, 'worktree', 2, 1200, 6000)
  const section = h.vm.call('section')
  assert.equal(section.type, 'section')
  assert.equal(section.header, 'Learned words')
  assert.match(section.footer, /sent to the speech service/)
  assert.deepEqual(shown(h), ['Canticode', 'worktree', 'Solomon'])
  const rows = list(section.children)
  const buttons = rows.map((row) => list(row.children)[1])
  assert.deepEqual(buttons.map((b) => b.id), ['learned.remove.4.1100', 'learned.remove.7.1200', 'learned.remove.3.1000'])
  for (const b of buttons) {
    assert.equal(b.type, 'button')
    assert.equal(b.title, 'Remove')
    assert.ok(b.min_height >= 44, 'a thumb can hit it')
  }
  assert.equal(buttons[2].label, 'Remove Solomon')
  assert.equal(new Set(rows.map((r) => r.id)).size, rows.length, 'each row has an id of its own')
})

await check('a tap removes the word: the row is named, never the word, and it leaves the list at once', async () => {
  const h = await boot()
  learn(h, 3, 'Solomon', 2, 1000, 5000)
  learn(h, 4, 'Canticode', 5, 1100, 4000)
  assert.equal(h.vm.call('act', 'learned.remove.3.1000'), true)
  assert.deepEqual(removals(h), [{ pk: 3, learned_at: 1000 }])
  assert.deepEqual(shown(h), ['Canticode'])
  assert.equal(h.vm.call('toast'), null)
  const written = JSON.stringify(h.dbs.device.prepare('SELECT * FROM learned_term_removal').all())
  assert.ok(!/solomon/i.test(written), 'the word is not written in the removal')
  // The service takes the row away; the last word going takes the section with it.
  h.dbs.chat.prepare('DELETE FROM learned_term WHERE pk = 3').run()
  h.vm.call('act', 'learned.remove.4.1100')
  assert.equal(h.vm.call('section'), null)
})

await check('a word taught again after a removal is shown: its row is another', async () => {
  const h = await boot()
  learn(h, 3, 'Solomon', 2, 1000, 5000)
  h.vm.call('act', 'learned.remove.3.1000')
  h.dbs.chat.prepare('DELETE FROM learned_term WHERE pk = 3').run()
  learn(h, 9, 'Solomon', 2, 9000, 9500)
  assert.deepEqual(shown(h), ['Solomon'])
  // The same id at another time (a service whose database was made anew) is another word.
  learn(h, 3, 'Velkiora', 2, 7000, 7500)
  assert.deepEqual(shown(h), ['Solomon', 'Velkiora'])
})

await check('another action is not this module\'s, and a malformed one changes nothing', async () => {
  const h = await boot()
  learn(h, 3, 'Solomon', 2, 1000, 5000)
  assert.equal(h.vm.call('act', 'ears.listen'), false)
  assert.equal(h.vm.call('act', 'learned.remove.x'), true)
  assert.equal(h.vm.call('act', "learned.remove.3.1000; DROP TABLE learned_term_removal"), true)
  assert.deepEqual(removals(h), [])
  assert.deepEqual(shown(h), ['Solomon'])
})

await check('a removal that cannot be written leaves the word and says so', async () => {
  let full = false
  const h = await boot({ full: () => full })
  learn(h, 3, 'Solomon', 2, 1000, 5000)
  full = true
  assert.equal(h.vm.call('act', 'learned.remove.3.1000'), true)
  assert.equal(h.vm.call('toast'), 'Could not remove that word. Try again.')
  full = false
  assert.deepEqual(shown(h), ['Solomon'])
  // A host with no device database: the same.
  const none = await boot({ device: false })
  learn(none, 3, 'Solomon', 2, 1000, 5000)
  none.vm.call('act', 'learned.remove.3.1000')
  assert.equal(none.vm.call('toast'), 'Could not remove that word. Try again.')
  assert.deepEqual(shown(none), ['Solomon'])
})

if (failed) {
  console.log(`FAILED (${failed})`)
  process.exit(1)
}
