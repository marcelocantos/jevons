// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// Paired devices (devices.luau): a device the owner named in revoke_devices
// is shown the paired devices and may end another's pairing, after a second
// tap that asks. The tap writes one request naming the device (a pairing id,
// never a token); what is drawn under the device is the service's answer.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'

const source = (name) => readFileSync(new URL(`../../padmod/bundle/${name}.luau`, import.meta.url), 'utf8')

const CHAT_DDL = `CREATE TABLE paired_device (pk INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, name TEXT NOT NULL, self INTEGER NOT NULL DEFAULT 0);
CREATE TABLE revoke_answer (pk INTEGER PRIMARY KEY, request TEXT NOT NULL UNIQUE, device TEXT NOT NULL, state TEXT NOT NULL, problem TEXT NOT NULL, at INTEGER NOT NULL);`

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
    system: source('system'), state: source('state'), json: source('json'), clock: source('clock'), facts: source('facts'), viewstate: source('viewstate'), devices: source('devices'),
    probe: `
local devices = require("devices")
local S = require("state")
return {
  read = function() devices.read() end,
  section = function(extra, key) return devices.settings_section(extra, key) end,
  available = function() return devices.available() end,
  open = function() return devices.action("devices.open", nil) end,
  isOpen = function() return devices.is_open() end,
  sheet = function() devices.read(); return devices.sheet() end,
  tap = function(id) return devices.action(id, nil) end,
  revoke = function(id) local ok, said = devices.revoke(id); return { ok = ok, said = said } end,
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
const requests = (h) => h.dbs.device.prepare('SELECT id, device FROM revoke_request ORDER BY pk').all().map((r) => ({ ...r }))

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

const pair = (h) => h.dbs.chat.exec("INSERT INTO paired_device (id, name, self) VALUES ('fold1', 'Pixel Fold', 1), ('pad1', 'iPad', 0), ('tab1', 'Tablet', 0)")

await check('nothing is offered where the service lists no devices: an older service, or a device that may not revoke', async () => {
  const old = await boot({ chatTables: false })
  old.vm.call('read')
  assert.equal(old.vm.call('section') ?? null, null)
  assert.equal(old.vm.call('available'), false)
  const off = await boot()
  off.vm.call('read')
  assert.equal(off.vm.call('section') ?? null, null)
  assert.deepEqual(off.vm.call('revoke', 'pad1'), { ok: false, said: "This device can't end another's pairing." })
  assert.equal(requests(off).length, 0)
})

await check('Devices also shows what else is said of this device (its fingerprint approval), with or without the list', async () => {
  const row = { type: 'text', id: 'devicesStepUp', text: 'This device is named to approve with your fingerprint, and cannot yet.' }
  const off = await boot()
  off.vm.call('read')
  const alone = off.vm.call('section', row)
  assert.equal(alone.header, 'Devices')
  assert.deepEqual(alone.children.map((c) => c.id), ['devicesStepUp'])
  const h = await boot()
  pair(h)
  h.vm.call('read')
  assert.deepEqual(h.vm.call('section', row).children.map((c) => c.id), ['devices.open', 'devicesStepUp'])
  assert.deepEqual(h.vm.call('section').children.map((c) => c.id), ['devices.open'])
})

await check('the devices are listed; this one has no Revoke; a tap asks first and the second writes the request', async () => {
  const h = await boot()
  pair(h)
  h.vm.call('read')
  const entry = h.vm.call('section')
  assert.equal(entry.header, 'Devices')
  assert.equal(entry.children[0].id, 'devices.open')
  h.vm.call('open')
  let sheet = h.vm.call('sheet')
  assert.equal(sheet.node.title, 'Paired devices')
  const revokes = () => nodes(h.vm.call('sheet').node, 'button').filter((n) => n.id.startsWith('devices.revoke.'))
  assert.deepEqual(revokes().map((n) => n.id), ['devices.revoke.pad1', 'devices.revoke.tab1'])
  assert.ok(revokes().every((n) => n.min_height >= 44), 'a thumb can hit them')
  assert.ok(texts(sheet.node).includes('Pixel Fold (this device)'))

  // The first tap asks; nothing is written.
  h.vm.call('tap', 'devices.revoke.pad1')
  assert.equal(requests(h).length, 0)
  sheet = h.vm.call('sheet')
  const sure = nodes(sheet.node, 'button').filter((n) => n.id.startsWith('devices.sure.'))
  assert.deepEqual(sure.map((n) => n.id), ['devices.sure.pad1'])
  assert.equal(sure[0].role, 'destructive')
  assert.ok(texts(sheet.node).some((t) => t.startsWith('Revoke iPad? It stops working at once')))
  // Keep backs out.
  h.vm.call('tap', 'devices.keep')
  assert.equal(nodes(h.vm.call('sheet').node, 'button').filter((n) => n.id.startsWith('devices.sure.')).length, 0)
  // A confirm that was never asked for does nothing.
  h.vm.call('tap', 'devices.sure.pad1')
  assert.equal(requests(h).length, 0)
  // Ask again and confirm.
  h.vm.call('tap', 'devices.revoke.pad1')
  h.vm.call('tap', 'devices.sure.pad1')
  assert.deepEqual(requests(h).map((r) => r.device), ['pad1'])
  const id = requests(h)[0].id
  assert.ok(texts(h.vm.call('sheet').node).includes('Asking the Mac…'))
  h.dbs.chat.prepare("INSERT INTO revoke_answer (request, device, state, problem, at) VALUES (?, 'pad1', 'revoked', '', 1)").run(id)
  h.dbs.chat.exec("DELETE FROM paired_device WHERE id = 'pad1'")
  sheet = h.vm.call('sheet')
  assert.deepEqual(nodes(sheet.node, 'button').filter((n) => n.id.startsWith('devices.revoke.')).map((n) => n.id), ['devices.revoke.tab1'])
  assert.ok(texts(sheet.node).some((t) => t.startsWith('Revoked. It can no longer reach the Mac')))
})

await check('this device is never asked about, even by a tap that names it', async () => {
  const h = await boot()
  pair(h)
  h.vm.call('read')
  h.vm.call('open')
  h.vm.call('tap', 'devices.revoke.fold1')
  h.vm.call('tap', 'devices.sure.fold1')
  assert.equal(requests(h).length, 0)
})

await check('a refusal is said in red with what to do', async () => {
  const h = await boot()
  pair(h)
  h.vm.call('read')
  h.vm.call('open')
  h.vm.call('tap', 'devices.revoke.tab1')
  h.vm.call('tap', 'devices.sure.tab1')
  const id = requests(h)[0].id
  h.dbs.chat.prepare("INSERT INTO revoke_answer (request, device, state, problem, at) VALUES (?, 'tab1', 'refused', 'The Mac could not end that device''s pairing. Do it on the Mac: jevons revoke.', 1)").run(id)
  const failed = nodes(h.vm.call('sheet').node, 'text').find((n) => n.id === 'devicesState.tab1')
  assert.equal(failed.color, 'red')
  assert.match(failed.text, /^Not revoked\. The Mac could not end that device's pairing\. Do it on the Mac: jevons revoke\./)
})

await check('a device that is revoked elsewhere while its confirm is showing is not asked about', async () => {
  const h = await boot()
  pair(h)
  h.vm.call('read')
  h.vm.call('open')
  h.vm.call('tap', 'devices.revoke.tab1')
  h.dbs.chat.exec("DELETE FROM paired_device WHERE id = 'tab1'")
  h.vm.call('sheet') // read again
  h.vm.call('tap', 'devices.sure.tab1')
  assert.equal(requests(h).length, 0)
})

await check('Done closes the sheet and forgets a half-made choice', async () => {
  const h = await boot()
  pair(h)
  h.vm.call('read')
  h.vm.call('open')
  h.vm.call('tap', 'devices.revoke.pad1')
  h.vm.call('tap', 'devices.done')
  assert.equal(h.vm.call('isOpen'), false)
  h.vm.call('open')
  assert.equal(nodes(h.vm.call('sheet').node, 'button').filter((n) => n.id.startsWith('devices.sure.')).length, 0)
})

await check('the device keeps only its newest requests', async () => {
  const h = await boot()
  pair(h)
  h.vm.call('read')
  for (let i = 0; i < 25; i++) h.vm.call('revoke', 'pad1')
  assert.equal(requests(h).length, 20)
})

await check('the key row is drawn under Devices even with no paired-devices row', async () => {
  const h = await boot({ chatTables: false })
  const key = { type: 'button', id: 'outbound.approvers.key', title: "Show this device's key" }
  const section = h.vm.call('section', null, key)
  assert.equal(section.header, 'Devices')
  assert.deepEqual(section.children.map((c) => c.id), ['outbound.approvers.key'])
  assert.equal(h.vm.call('section', null, null), null)
})

if (failed > 0) {
  console.log(`${failed} failed`)
  process.exit(1)
}
