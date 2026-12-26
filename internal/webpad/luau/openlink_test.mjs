// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// A web page an agent asks the pad to open (openlink.luau, docs/design/open-links.md): the pad acts
// on a request once, only while it is still asked for and Jevons is in front, claims it before it
// touches the host, writes how it ended, says so in the conversation, and never replays one.

import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'
import { deviceFacts } from './replica.mjs'

const dir = new URL('../../padmod/bundle/', import.meta.url)
const modules = {}
for (const f of readdirSync(dir)) if (f.endsWith('.luau')) modules[f.slice(0, -5)] = readFileSync(new URL(f, dir), 'utf8')
modules.opentest = `
local openlink = require("openlink")
local acknowledge = require("acknowledge")
local facts = require("facts")
local S = require("state")
S.chat = { thread_id = "scratch", q = { top = 40 }, messages = {} }
S.lifecycle = "active"
S.device_name = "Fold"
local app = {}
function app.setup() facts.when_ready(function() end) end
function app.sync() openlink.sync() end
function app.lifecycle(state) S.lifecycle = state if state == "active" then openlink.sync() end end
function app.pick(topic) openlink.on_topic_pick(topic) end
function app.card() return openlink.card() end
function app.tap(id) return openlink.action(id) end
function app.read_only(on) S.read_only = on end
function app.site(url) return openlink.site(url) end
function app.messages() return acknowledge.messages("scratch") end
return app`

const chat = new DatabaseSync(':memory:')
const schema = readFileSync(new URL('../../service/chat.sql', import.meta.url), 'utf8')
for (const name of ['open_request', 'command_note_shared']) chat.exec(schema.match(new RegExp(`CREATE TABLE ${name} \\([^;]+;`))[0])
const device = deviceFacts()
let t = 0
const epoch = Math.floor(Date.now() / 1000) * 1000
Date.now = () => epoch + t * 1000
const opened = []
const timers = []
// The host answers after the call returns, as it does on a device (the main thread, a moment later).
let pending = null
let answer = { ok: true }
const api = {
  ...device.host,
  chat_query: (sql, args) => chat.prepare(sql).all(...(Array.isArray(args) ? args : [])).map((r) => ({ ...r })),
  open: (url, cb) => { opened.push(url); pending = cb; return null },
  after: (seconds) => { timers.push(seconds); return 1 }, cancel: () => {}, now: () => t, invalidate: () => {}, log: () => {},
}
const vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
vm.load(modules, 'opentest')
vm.call('setup')

const settle = () => { const cb = pending; pending = null; if (cb) vm.invoke(cb, answer) }
const sync = () => { vm.call('sync'); settle() }
const ask = (id, url, { deadline = Date.now() + 120_000, state = 'requested' } = {}) =>
  chat.prepare('INSERT INTO open_request (request_id, device_id, url, host, requested_at, deadline, state) VALUES (?, ?, ?, ?, ?, ?, ?)')
    .run(id, 'fold', url, 'x', Date.now(), deadline, state)
const outcome = (id) => device.query('SELECT outcome, reason FROM open_outcome WHERE request_id = ?', [id])[0]
const lines = () => device.query('SELECT said, reply FROM command_note ORDER BY at, id')

// Only an https address with a host and no credentials has a site.
assert.equal(vm.call('site', 'https://Vellum.Example.ts.net:18750/view?path=a.md#x'), 'vellum.example.ts.net')
for (const bad of ['http://example.com/', 'javascript:alert(1)', 'intent://x#Intent;end', 'https://u:p@example.com/', 'https://u@example.com/',
  'https:///x', 'https://example.com/a b', 'ftp://example.com', '', 'https://']) {
  assert.equal(vm.call('site', bad), null, bad)
}

// A request is opened once: claimed, host asked, outcome written, the line said.
ask('r1', 'https://vellum.example.ts.net/view?path=a.md')
sync()
assert.deepEqual(opened, ['https://vellum.example.ts.net/view?path=a.md'])
assert.deepEqual({ ...outcome('r1') }, { outcome: 'opened', reason: '' })
assert.deepEqual(lines().map((l) => ({ ...l })), [{ said: '', reply: 'Opened vellum.example.ts.net on Fold.' }])
// A sync, a reload, or a pad that hears the same row again opens nothing more.
vm.call('sync'); sync()
vm.load(modules, 'opentest'); vm.call('setup'); sync()
assert.equal(opened.length, 1)
assert.equal(lines().length, 1)
// The line is the pad's own, with no words of the owner's before it.
assert.deepEqual(vm.call('messages').map((m) => [m.from, m.text]), [['agent', 'Opened vellum.example.ts.net on Fold.']])

// What the host cannot open is refused, with a reason, and said.
answer = { error: 'No Activity found to handle Intent' }
ask('r2', 'https://nothing.example.com/')
sync()
assert.equal(outcome('r2').outcome, 'refused')
assert.equal(outcome('r2').reason, 'no Activity found to handle Intent')
assert.match(lines().at(-1).reply, /^Could not open nothing\.example\.com on Fold: no Activity found/)
answer = { ok: true }

// A request that is not https is refused without touching the host.
const before = opened.length
chat.prepare("UPDATE open_request SET state = 'opened'").run()
ask('r3', 'http://plain.example.com/')
sync()
assert.equal(opened.length, before)
assert.deepEqual({ ...outcome('r3') }, { outcome: 'refused', reason: 'only https addresses open' })

// An old row is never replayed: past its deadline the pad leaves it alone and writes nothing.
chat.prepare("UPDATE open_request SET state = 'opened'").run()
ask('r4', 'https://old.example.com/', { deadline: Date.now() - 5000 })
sync()
assert.equal(opened.length, before)
assert.equal(outcome('r4'), undefined)

// A row the service has settled (opened, refused, lapsed) is not acted on.
for (const state of ['opened', 'refused', 'lapsed']) ask('s-' + state, 'https://settled.example.com/', { state })
sync()
assert.equal(opened.length, before)

// Behind another app nothing starts; coming in front does it.
chat.prepare("UPDATE open_request SET state = 'opened'").run()
vm.call('lifecycle', 'background')
ask('r5', 'https://later.example.com/')
sync()
assert.equal(opened.length, before)
assert.equal(outcome('r5'), undefined)
vm.call('lifecycle', 'active'); settle()
assert.equal(opened.length, before + 1)
assert.equal(outcome('r5').outcome, 'opened')

// A topic whose link says open opens its page when the owner picks it, and says so; no row, no replay.
// A link an agent asks for is never opened by the pad itself: a card shows the whole address, and
// the owner's tap opens it, once.
const find = (n, id) => !n || typeof n !== 'object' ? null : n.id === id ? n
  : (Array.isArray(n.children) ? n.children : []).reduce((got, c) => got ?? find(c, id), null)
const card = () => vm.call('card')
const long = 'https://Example.com/' + 'a-long-path/'.repeat(30) + '?next=https%3A%2F%2Fevil.example#end'
const asked = (id, url, opts) => ask(id, url, { state: 'asked', deadline: Date.now() + 600_000, ...opts })
let had = opened.length
assert.equal(card(), null)
t += 1 // Leave room for the wall clock's increasing stamps from previous requests.
asked('a1', long)
sync(); sync()
vm.call('lifecycle', 'background'); vm.call('lifecycle', 'active'); settle()
assert.equal(opened.length, had, 'an asked link opened with no tap')
assert.equal(outcome('a1'), undefined)
assert.equal(find(card(), 'openlink.address').text, long, 'the whole address, as it would be opened')
assert.equal(find(card(), 'openlink.site').text, 'example.com')
// The timer is the time left plus 0.1 s.
assert.equal(timers.at(-1), 600.1, 'the card goes at its deadline')
// The buttons stand apart, and a tap for another request answers nothing.
assert.ok(find(card(), 'openlink.buttons').spacing >= 16)
vm.call('tap', 'openlink.open.a0'); settle()
assert.equal(opened.length, had)
assert.ok(card())
// A pad in read-only mode shows no card and takes no tap.
vm.call('read_only', true)
assert.equal(card(), null)
vm.call('tap', 'openlink.open.a1'); settle()
assert.equal(opened.length, had)
vm.call('read_only', false)
vm.call('tap', 'openlink.open.a1'); settle()
assert.deepEqual(opened.slice(had), [long])
assert.equal(outcome('a1').outcome, 'opened')
assert.equal(lines().at(-1).reply, 'Opened example.com on Fold.')
// The card is gone, and a second tap, a sync or a reload opens nothing more.
assert.equal(card(), null)
vm.call('tap', 'openlink.open.a1'); settle(); sync()
vm.load(modules, 'opentest'); vm.call('setup'); sync()
assert.equal(card(), null)
assert.equal(opened.length, had + 1)
// Declined, it is refused and nothing opens.
had = opened.length
chat.prepare("UPDATE open_request SET state = 'opened'").run()
asked('a2', 'https://example.com/2'); sync()
vm.call('tap', 'openlink.dont.a2'); settle(); sync()
assert.equal(opened.length, had)
assert.deepEqual({ ...outcome('a2') }, { outcome: 'refused', reason: 'the owner chose not to open it' })
assert.equal(card(), null)
// Past its deadline there is no card, and a late tap opens nothing.
chat.prepare("UPDATE open_request SET state = 'opened'").run()
asked('a3', 'https://example.com/3', { deadline: Date.now() + 1500 }); sync()
assert.ok(card())
t += 2
vm.call('tap', 'openlink.open.a3'); settle()
assert.equal(opened.length, had)
assert.equal(outcome('a3'), undefined)
assert.equal(card(), null)
sync()
assert.equal(card(), null)
// What is not https is never on a card.
chat.prepare("UPDATE open_request SET state = 'opened'").run()
asked('a4', 'http://example.com/4'); sync()
assert.equal(card(), null)

const count = lines().length
vm.call('pick', { id: 't', links: [{ label: 'Read', url: 'https://vellum.example.ts.net/x', open: true }] }); settle()
assert.equal(opened.at(-1), 'https://vellum.example.ts.net/x')
assert.equal(lines().length, count + 1)
assert.equal(lines().at(-1).reply, 'Opened vellum.example.ts.net on Fold.')
// A plain link is only a link; an address that cannot open does not, whatever the topic says.
const n = opened.length
vm.call('pick', { id: 'u', links: [{ label: 'Read', url: 'https://vellum.example.ts.net/x' }] })
vm.call('pick', { id: 'v', links: [{ label: 'Read', url: 'http://vellum.example.ts.net/x', open: true }] })
assert.equal(opened.length, n)

console.log('Open link: once per request, claimed first, refused with a reason, never replayed, said in the conversation')
