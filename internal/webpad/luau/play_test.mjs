// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// Play (play.luau): the games the Mac's spyder streams, shown only on a
// device the service lists them for. A tap writes one request naming the
// game, never a device; what is drawn under the game is the service's
// answer, a failure with what to do in red.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'

const source = (name) => readFileSync(new URL(`../../padmod/bundle/${name}.luau`, import.meta.url), 'utf8')

const CHAT_DDL = `CREATE TABLE play_game (pk INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, orientation TEXT NOT NULL);
CREATE TABLE play_status (pk INTEGER PRIMARY KEY, problem TEXT NOT NULL, at INTEGER NOT NULL);
CREATE TABLE play_launch (pk INTEGER PRIMARY KEY, request TEXT NOT NULL UNIQUE, game TEXT NOT NULL, state TEXT NOT NULL, problem TEXT NOT NULL, at INTEGER NOT NULL);`

async function boot({ chatTables = true } = {}) {
  const dbs = { device: new DatabaseSync(':memory:'), chat: new DatabaseSync(':memory:') }
  if (chatTables) dbs.chat.exec(CHAT_DDL)
  const rowsOf = (db, sql, args) => db.prepare(sql).all(...(Array.isArray(args) ? args : [])).map((row) => ({ ...row }))
  let requests = 0
  const pending = []
  const host = (name, args) => {
    if (name === 'after') { if (args[0] === 0) pending.push(args[1]); return 1 }
    if (name === 'cancel') return null
    if (name === 'now') return 1_800_000_000
    if (name === 'event' || name === 'invalidate') return null
    if (name === 'request_id') return `0000-${++requests}`
    if (name === 'device_schema') {
      for (const ddl of args[0]) dbs.device.exec(String(ddl).replace(/^CREATE TABLE /, 'CREATE TABLE IF NOT EXISTS '))
      return true
    }
    if (name === 'device_exec') return dbs.device.prepare(args[0]).run(...(Array.isArray(args[1]) ? args[1] : [])).changes
    if (name === 'device_query') return rowsOf(dbs.device, args[0], args[1])
    if (name === 'chat_query') return rowsOf(dbs.chat, args[0], args[1])
    throw new Error('unexpected host.' + name)
  }
  const vm = await createVM({
    hostNames: ['after', 'cancel', 'now', 'event', 'invalidate', 'request_id', 'chat_query', 'device_schema', 'device_exec', 'device_query'],
    host,
  })
  vm.load({
    system: source('system'), state: source('state'), json: source('json'), clock: source('clock'), facts: source('facts'), play: source('play'),
    probe: `
local play = require("play")
local S = require("state")
return {
  read = function() play.read() end,
  button = function() return play.button(44, 44) end,
  open = function() return play.action("play.open", nil) end,
  sheet = function() play.read(); return play.sheet() end,
  tap = function(id) return play.action(id, nil) end,
  start = function(name) local ok, said = play.start(name); return { ok = ok, said = said } end,
  toast = function() return S.toast and S.toast.text end,
}`,
  }, 'probe')
  for (const fn of pending.splice(0)) vm.invoke(fn)
  return { vm, dbs }
}

const walk = (node, fn) => {
  if (Array.isArray(node)) return node.forEach((n) => walk(n, fn))
  if (node && typeof node === 'object') { fn(node); walk(Array.isArray(node.children) ? node.children : node.children && Object.values(node.children), fn) }
}
const nodes = (tree, type) => { const out = []; walk(tree, (n) => { if (n.type === type) out.push(n) }); return out }
const texts = (tree) => nodes(tree, 'text').map((n) => n.text)
const requests = (h) => h.dbs.device.prepare('SELECT id, game FROM play_request ORDER BY pk').all().map((r) => ({ ...r }))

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

await check('no Play button where the service says nothing: an older service, or Play off for this device', async () => {
  const old = await boot({ chatTables: false })
  old.vm.call('read')
  assert.equal(old.vm.call('button') ?? null, null)
  const off = await boot()
  off.vm.call('read')
  assert.equal(off.vm.call('button') ?? null, null)
  assert.deepEqual(off.vm.call('start', 'kitebuggy'), { ok: false, said: "Games can't be started from this device." })
  assert.equal(requests(off).length, 0)
})

await check('the games are listed; a tap asks for that game on this device and shows the answer', async () => {
  const h = await boot()
  h.dbs.chat.exec("INSERT INTO play_status (pk, problem, at) VALUES (1, '', 1); INSERT INTO play_game (name, orientation) VALUES ('kitebuggy', 'landscape'), ('gameb', '')")
  h.vm.call('read')
  const b = h.vm.call('button')
  assert.equal(b.id, 'play.open')
  assert.equal(b.icon, 'game')
  h.vm.call('open')
  let sheet = h.vm.call('sheet')
  assert.equal(sheet.node.title, 'Play')
  const games = nodes(sheet.node, 'button').filter((n) => n.id.startsWith('play.pick.'))
  assert.deepEqual(games.map((n) => n.title), ['gameb', 'kitebuggy'])
  assert.ok(games.every((n) => n.min_height >= 44), 'a thumb can hit them')

  h.vm.call('tap', 'play.pick.kitebuggy')
  assert.deepEqual(requests(h).map((r) => r.game), ['kitebuggy'])
  const id = requests(h)[0].id
  assert.ok(texts(h.vm.call('sheet').node).includes('Asking the Mac…'))
  h.dbs.chat.prepare("INSERT INTO play_launch (request, game, state, problem, at) VALUES (?, 'kitebuggy', 'starting', '', 1)").run(id)
  assert.ok(texts(h.vm.call('sheet').node).includes('Starting kitebuggy…'))
  h.dbs.chat.prepare("UPDATE play_launch SET state = 'playing'").run()
  assert.ok(texts(h.vm.call('sheet').node).includes('Playing kitebuggy on this device.'))
  h.dbs.chat.prepare("UPDATE play_launch SET state = 'failed', problem = 'The Mac can''t reach this device right now. Plug it into the Mac, or put it on the same Wi-Fi, then tap again.'").run()
  sheet = h.vm.call('sheet')
  const fail = nodes(sheet.node, 'text').find((n) => n.id === 'playState')
  assert.equal(fail.color, 'red')
  assert.match(fail.text, /^Didn't start kitebuggy\. The Mac can't reach this device right now\. Plug it into the Mac/)
})

await check('why no games can be listed is said in red; with none running, how to get one', async () => {
  const h = await boot()
  h.dbs.chat.exec("INSERT INTO play_status (pk, problem, at) VALUES (1, 'Spyder isn''t answering on the Mac, so the games can''t be listed. Start it there (svc start spyder).', 1)")
  h.vm.call('read')
  h.vm.call('open')
  const sheet = h.vm.call('sheet')
  const problem = nodes(sheet.node, 'text').find((n) => n.id === 'playProblem')
  assert.equal(problem.color, 'red')
  assert.match(problem.text, /svc start spyder/)
  h.dbs.chat.exec("UPDATE play_status SET problem = ''")
  assert.ok(texts(h.vm.call('sheet').node).includes('No games are running on the Mac. Start one there and it shows up here.'))
})

await check('a game that stopped since the tap still shows why it did not start', async () => {
  const h = await boot()
  h.dbs.chat.exec("INSERT INTO play_status (pk, problem, at) VALUES (1, '', 1); INSERT INTO play_game (name, orientation) VALUES ('kitebuggy', '')")
  h.vm.call('read')
  h.vm.call('open')
  h.vm.call('tap', 'play.pick.kitebuggy')
  const id = requests(h)[0].id
  h.dbs.chat.exec('DELETE FROM play_game')
  h.dbs.chat.prepare("INSERT INTO play_launch (request, game, state, problem, at) VALUES (?, 'kitebuggy', 'failed', 'kitebuggy has stopped on the Mac. Start it there again, then tap it here.', 1)").run(id)
  assert.ok(texts(h.vm.call('sheet').node).some((t) => t.startsWith("Didn't start kitebuggy. kitebuggy has stopped on the Mac")))
})

await check('the device keeps only its newest requests', async () => {
  const h = await boot()
  h.dbs.chat.exec("INSERT INTO play_status (pk, problem, at) VALUES (1, '', 1); INSERT INTO play_game (name, orientation) VALUES ('kitebuggy', '')")
  h.vm.call('read')
  for (let i = 0; i < 25; i++) h.vm.call('start', 'kitebuggy')
  assert.equal(requests(h).length, 20)
})

if (failed > 0) {
  console.log(`${failed} failed`)
  process.exit(1)
}
