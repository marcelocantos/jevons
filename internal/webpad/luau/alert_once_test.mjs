// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// An alert buzzes once per (id, words), whatever restarts (alerted.luau).
// The owner, 2026-12-24: "Every time I stop Jevons, I get a flurry of
// notifications, even notifications I've already received." Each process
// below is a fresh VM over the same device database and the same shade, as
// a process the system ended, a wake push or a new bundle starts. Keeping
// "already raised" in memory again (topicnotice.luau, notices.luau) fails
// this.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'

const source = name => readFileSync(new URL('../../padmod/bundle/' + name + '.luau', import.meta.url), 'utf8')
const rowsOf = (db, sql, args) => db.prepare(sql).all(...(Array.isArray(args) ? args : [])).map(row => ({ ...row }))

// What outlives a process: the device's own database, the chat replica and
// the system's shade.
const device = new DatabaseSync(':memory:')
const chat = new DatabaseSync(':memory:')
chat.exec(`CREATE TABLE topic (id TEXT PRIMARY KEY, title TEXT, summary TEXT, severity TEXT,
  raised_at INTEGER, snoozed_until INTEGER NOT NULL DEFAULT 0, ephemeral INTEGER NOT NULL DEFAULT 1,
  ask_hash TEXT NOT NULL DEFAULT '', answered_hash TEXT NOT NULL DEFAULT '', ord INTEGER NOT NULL DEFAULT 0)`)
const shade = []
const posts = []
const channels = []

async function start({ slowTables = false } = {}) {
  let schemaDone = null
  const api = {
    now: () => 1_000,
    after: () => 1,
    cancel: () => {},
    invalidate: () => {},
    event: () => {},
    pref: () => null,
    pad_state: () => true,
    set_pref: () => {},
    notifications: () => shade.map(n => ({ ...n })),
    notify(spec, cb) {
      posts.push([spec.id, spec.title, spec.body])
      channels.push([spec.channel.id, spec.silent === true])
      const row = { id: spec.id, title: spec.title, body: spec.body }
      const at = shade.findIndex(n => n.id === spec.id)
      if (at >= 0) shade[at] = row
      else shade.push(row)
    },
    cancel_notification(id) {
      const at = shade.findIndex(n => n.id === id)
      if (at >= 0) shade.splice(at, 1)
    },
    chat_query: (sql, args) => rowsOf(chat, sql, args),
    device_schema(tables, cb) {
      const declare = () => {
        for (const ddl of tables) device.exec(String(ddl).replace(/^CREATE TABLE /, 'CREATE TABLE IF NOT EXISTS '))
      }
      if (slowTables) {
        schemaDone = () => { declare(); vm.invoke(cb, true) }
        return null
      }
      declare()
      return true
    },
    device_exec: (sql, args) => device.prepare(sql).run(...(Array.isArray(args) ? args : [])).changes,
    device_query: (sql, args) => rowsOf(device, sql, args),
  }
  const vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
  const caps = slowTables ? '{ notifications = true, device_schema_async = true }' : '{ notifications = true }'
  vm.load({
    json: source('json'), clock: source('clock'), held: source('held'), facts: source('facts'), alerted: source('alerted'),
    exchange: source('exchange'), state: source('state'), system: source('system'),
    topicpush: source('topicpush'), topicnotice: source('topicnotice'), notices: source('notices'),
    probe: `
local topicnotice = require("topicnotice")
local notices = require("notices")
local system = require("system")
local S = require("state")
system.init({ platform = "android", application_id = "com.canticode.jevons", capabilities = ${caps} })
S.capabilities = ${caps}
S.app_cli = "jevons"
S.lifecycle = "background"
S.status = { state = "ready" }
return {
  gate = function(how) (S :: any).alert_gate = function() return if how == "" then nil else how end end,
  again = function() (S :: any).alerts_again() end,
  sync = function(topics) topicnotice.sync(topics, true, false) end,
  notices = function() notices.refresh() end,
}
`,
  }, 'probe')
  return { vm, tablesOpen: () => schemaDone && schemaDone() }
}

const ask = (id, words, over = {}) => ({
  id, title: id, state: 'waiting_on_owner', ask: words, ask_hash: 'h-' + id, answered_hash: '', snoozed_until: 0, ...over,
})
const dismissAll = () => shade.splice(0)
const posted = () => posts.splice(0).map(p => p[0]).sort()

// The first process raises both questions and a warning; the owner dismisses them all.
chat.exec(`INSERT INTO topic (id, title, summary, severity, raised_at) VALUES ('notice:disk', 'Disk nearly full', '2 GB left', 'warning', 5)`)
let p = await start()
p.vm.call('sync', [ask('walk', 'Where shall we start?'), ask('lunch', 'Which café?')])
p.vm.call('notices')
assert.deepEqual(posted(), ['notice:disk', 'topic:lunch', 'topic:walk'], 'the first sight of each alert raises it')
dismissAll()
p.vm.close()

// The app is stopped and started again (or woken by a push): nothing it already raised buzzes.
p = await start()
p.vm.call('sync', [ask('walk', 'Where shall we start?'), ask('lunch', 'Which café?')])
p.vm.call('notices')
assert.deepEqual(posted(), [], 'a fresh process raises nothing it already raised')

// A changed question is a new revision and still alerts; the unchanged one does not.
p.vm.call('sync', [ask('walk', 'Where tomorrow?'), ask('lunch', 'Which café?')])
assert.deepEqual(posted(), ['topic:walk'], 'changed words alert once')
p.vm.close()

// Answered (no longer waiting), then asked again with the same words: a new occurrence alerts.
p = await start()
p.vm.call('sync', [ask('walk', 'Where tomorrow?')])
assert.deepEqual(posted(), [], 'still raised after another restart')
p.vm.call('sync', [ask('walk', 'Where tomorrow?')]) // lunch answered elsewhere
p.vm.call('sync', [ask('walk', 'Where tomorrow?'), ask('lunch', 'Which café?')])
assert.deepEqual(posted(), ['topic:lunch'], 'a question that went away and came back alerts again')
p.vm.close()

// A notice raised again later (a new raised_at) is a new occurrence.
chat.exec(`UPDATE topic SET raised_at = 9 WHERE id = 'notice:disk'`)
dismissAll()
p = await start()
p.vm.call('notices')
assert.deepEqual(posted(), ['notice:disk'], 'a notice raised again posts again')
p.vm.close()

// The device's tables open after the first read: nothing is raised until they say what was.
dismissAll()
p = await start({ slowTables: true })
p.vm.call('sync', [ask('walk', 'Where tomorrow?'), ask('lunch', 'Which café?'), ask('tea', 'Green or black?')])
p.vm.call('notices')
assert.deepEqual(posted(), [], 'nothing is raised before the device can say what it raised')
p.tablesOpen()
assert.deepEqual(posted(), ['topic:tea'], 'once the tables open, only the new question alerts')
p.vm.close()

// A card the car's chime stands for is posted on a quiet channel, one that may yet be is held
// back without being counted as raised, and the next asking raises it (carchime.luau).
dismissAll()
channels.splice(0)
p = await start()
p.vm.call('gate', 'wait')
p.vm.call('sync', [ask('boot', 'Does the boot light come on?')])
assert.deepEqual(posted(), [], 'held while car mode may yet come up')
p.vm.call('gate', 'silent')
p.vm.call('again')
assert.deepEqual(posted(), ['topic:boot'])
assert.deepEqual(channels, [['topics.folded', true]], 'no sound and no buzz of its own')
p.vm.close()

console.log('An alert buzzes once per id and words, across process restarts and late device tables')
