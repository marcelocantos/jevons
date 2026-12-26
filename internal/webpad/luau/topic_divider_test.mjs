// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// A change of topic in the transcript is a faint divider with the new
// topic's name under it (the owner, 2026-12-23). Dividers are derived from
// message_topic: the card each message was sent about and the agent's
// correction, which moves or removes them. A chosen topic shows its divider
// before anything is sent.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'
import { conversationReplica } from './replica.mjs'

const source = (name) => readFileSync(new URL(`../../padmod/bundle/${name}.luau`, import.meta.url), 'utf8')
const topics = `local T = {}
T.next = nil
function T.snapshot() return T.next end
function T.short_name(_c, id, title) if id == "gamea" then return "GameA" end return title or id end
function T.refresh() end
function T.strip() return {} end
function T.attach() end
function T.step() end
function T.export() return {} end
function T.import() end
function T.selected() return nil end
function T.sent() end
function T.caption() return { type = "text", text = "" } end
function T.action() return false end
return T`
const modules = {
  exchange: 'return { request = host.request }',
  chat: source('chat'),
  reactions: source('reactions'),
  theme: source('theme'),
  chat_events: source('chat_events'),
  ears: source('ears'),
  liveloc: source('liveloc'),
  phrase: source('phrase'),
  owner: source('owner'),
  acknowledge: source('acknowledge'),
  nearhome: source('nearhome'),
  nearing: source('nearing'),
  crop: source('crop'),
  car: source('car'),
  nowplaying: source('nowplaying'),
  system: source('system'),
  clock: source('clock'),
  compose: source('compose'),
  turn: source('turn'),
  park: source('park'),
  doubts: source('doubts'),
  shown: source('shown'),
  json: source('json'),
  transcript: source('transcript'),
  facts: source('facts'),
  viewstate: source('viewstate'),
  onscreen: source('onscreen'),
  voice: source('voice'),
  soundturn: source('soundturn'),
  sounds: source('sounds'),
  picture: source('picture'),
  overlay: source('overlay'),
  decide: source('decide'),
  markdown: source('markdown'),
  replyimages: source('replyimages'), topicart: source('topicart'),
  links: source('links'), linkmenu: source('linkmenu'),
  topics,
  state: 'local S = { chat = nil, read_only = false } function S.can() return false end function S.show_toast(text) S.toast = text end return S',
  pairing: 'local P = {} function P.paired() return true end function P.open() end function P.interrupted() end return P',
  main: `
local S = require("state")
local chat = require("chat")
local overlay = require("overlay")
local events = require("chat_events")
overlay.init({ source = "back", watch = false })
local app = {}
-- (What earlier bundles saved is removed once a run, by doubts.luau: voice_test.mjs has that. Here the
-- preference is watched for what reactions do with it, which is nothing.)
require("doubts").forget_saved = function() end
function app.open() chat.open() end
function app.landed() chat.on_chat() end
function app.act(id, v) return chat.action(id, v) end
function app.system(ev) return events.on_system(ev) end
function app.sheet() return chat.sheet() end
function app.state() return S.chat end
function app.toast() return S.toast end
function app.retarget(id) S.chat.thread_id = id end
function app.choose(id, chosen) require("topics").next = if id then { id = id, name = id, chosen = chosen } else nil end
function app.drop(id)
	local kept = {}
	for _, m in S.chat.messages do
		if m.id ~= id then table.insert(kept, m) end
	end
	S.chat.messages = kept
end
return app`,
}

const list = (value) => Array.isArray(value) ? value
  : value && typeof value === 'object' ? Object.values(value)
  : []
const walk = (node, fn) => {
  if (!node || typeof node !== 'object' || Array.isArray(node)) return
  fn(node)
  for (const child of list(node.children)) walk(child, fn)
  if (node.content && typeof node.content === 'object') walk(node.content, fn)
}
const nodes = (root) => {
  const found = []
  walk(root, (n) => found.push(n))
  return found
}
const byId = (root, id) => nodes(root).find((n) => n.id === id)
const buttons = (root, prefix) => nodes(root).filter((n) => n.type === 'button' && typeof n.id === 'string' && n.id.startsWith(prefix))

const pad = (k) => `x:thread-send:jevons-pad-d-${k}`
const PAGE = {
  configured: true,
  thread_id: 'thread-jevons',
  title: 'Jevons',
  running: false,
  next: 6,
  messages: [
    { id: 'i0', position: 0, from: 'owner', message_id: pad('p0'), text: 'About GameA.' },
    { id: 'i1', position: 1, from: 'agent', text: 'Noted.' },
    { id: 'i2', position: 2, from: 'owner', message_id: pad('p2'), text: 'Still GameA, though the talk-over card was open.' },
    { id: 'i3', position: 3, from: 'agent', text: 'Yes.' },
    { id: 'i4', position: 4, from: 'owner', message_id: pad('p4'), text: 'Something else.' },
    { id: 'i5', position: 5, from: 'agent', text: 'OK.' },
  ],
}

const CHAT_DDL = readFileSync(new URL('../../service/chat.sql', import.meta.url), 'utf8').match(/CREATE TABLE message_topic \([^;]+;/)[0] + `
CREATE TABLE message_reaction (
  pk INTEGER PRIMARY KEY,
  message_id TEXT NOT NULL UNIQUE,
  emoji TEXT NOT NULL,
  at INTEGER NOT NULL,
  device_id TEXT NOT NULL DEFAULT ''
);
CREATE TABLE emoji_choice (
  pk INTEGER PRIMARY KEY,
  emoji TEXT NOT NULL UNIQUE,
  used_at INTEGER NOT NULL,
  device_id TEXT NOT NULL DEFAULT ''
);`
const rowsOf = (db, sql, args) => db.prepare(sql).all(...(Array.isArray(args) ? args : [])).map((row) => ({ ...row }))
function openDbs() {
  const device = new DatabaseSync(':memory:')
  const chat = new DatabaseSync(':memory:')
  chat.exec(CHAT_DDL)
  return { device, chat }
}
async function boot(opts = {}) {
  const dbs = opts.dbs ?? openDbs()
  const prefs = opts.prefs ?? {}
  const requests = []
  const watches = []
  const reactionPref = []
  const events = []
  // The clock's baseline is its first read. Later reads move the wall
  // clock by `ahead` seconds, so a second boot's facts are later than
  // the first boot's (a restart in the same second would not be).
  const ahead = opts.ahead ?? 0
  let reads = 0
  const host = (name, args) => {
    if (name === 'request') { requests.push(args); return null }
    if (name === 'after') return 1
    if (name === 'cancel') return null
    if (name === 'now') {
      reads += 1
      return reads === 1 ? 0 : ahead + reads
    }
    if (name === 'pref') {
      if (args[0] === 'jevons.reactions') reactionPref.push('pref')
      return prefs[args[0]] ?? null
    }
    if (name === 'set_pref') {
      if (args[0] === 'jevons.reactions') reactionPref.push('set_pref')
      prefs[args[0]] = args[1]
      return null
    }
    if (name === 'watch') { watches.push(args); return true }
    if (name === 'device_schema') {
      for (const ddl of args[0]) deviceExec(dbs.device, ddl)
      return true
    }
    if (name === 'event') { events.push(args); return null }
    if (name === 'device_exec') {
      if (opts.full?.() && /INTO reaction/.test(args[0])) throw new Error('disk full')
      return dbs.device.prepare(args[0]).run(...(Array.isArray(args[1]) ? args[1] : [])).changes
    }
    if (name === 'device_query') return rowsOf(dbs.device, args[0], args[1])
    if (name === 'chat_query') {
      try { return rowsOf(dbs.chat, args[0], args[1]) } catch { return [] }
    }
    if (name === 'screen') return opts.screen
    if (name === 'measure_text') return { width: [...args[0]].length * 6, height: 14 }
    throw new Error('unexpected host.' + name)
  }
  const vm = await createVM({
    hostNames: [...(opts.screen ? ['screen', 'measure_text'] : []), 'event', 'request', 'after', 'cancel', 'pref', 'set_pref', 'watch', 'now', 'device_schema', 'device_exec', 'device_query', 'chat_query'],
    host,
    variant: 'wasm',
  })
  vm.load(modules, 'main')
  vm.call('open')
  // The thread's rows, as the service writes them (a second boot on the same databases writes the same).
  conversationReplica(PAGE, { db: dbs.chat })
  vm.call('landed')
  return { vm, requests, watches, prefs, dbs, reactionPref, events }
}

function deviceExec(db, ddl) {
  db.exec(String(ddl).replace(/^CREATE TABLE /, 'CREATE TABLE IF NOT EXISTS '))
}


const sheet = (vm) => vm.call('sheet').node
// (The place kept for the next divider, and what holds it open while there is none, are not dividers.)
const isLine = (n) => typeof n.id === 'string' && n.id.startsWith('chat.topicline.') && !/\.(label|slot|none)$/.test(n.id)
const lines = (vm) => nodes(sheet(vm)).filter(isLine)
const labels = (vm) => lines(vm).map((n) => (list(n.children).find((c) => c.type === 'text')?.text) ?? '')
const sides = (vm) => lines(vm).map((n) => list(n.children).find((c) => c.type === 'text')?.align ?? '')
const order = (vm) => lines(vm).map((n) => n.id)
const setTopic = (db, id, sent, sentName, agent = null, agentName = '') => db.prepare(`INSERT INTO message_topic (message_id, sent, sent_name, agent, agent_name) VALUES (?, ?, ?, ?, ?)
  ON CONFLICT(message_id) DO UPDATE SET sent = excluded.sent, sent_name = excluded.sent_name, agent = excluded.agent, agent_name = excluded.agent_name`).run(id, sent, sentName, agent, agentName)
const touch = (dbs, vm) => {
  // A change the service writes moves the thread's number, as messages.go does.
  dbs.chat.prepare('UPDATE thread SET messages_rev = messages_rev + 1').run()
  dbs.chat.prepare('UPDATE message SET rev = rev + 1 WHERE item_id = ?').run('i0')
  vm.call('landed')
}

// No rows (a service from before message_topic): no dividers.
const { vm, dbs } = await boot()
assert.deepEqual(labels(vm), [])

// As sent: GameA, then the talk-over card (opened to answer), then no topic.
setTopic(dbs.chat, pad('p0'), 'gamea', 'GameA')
setTopic(dbs.chat, pad('p2'), 'talkover', 'Try talk-over')
setTopic(dbs.chat, pad('p4'), '', '')
touch(dbs, vm)
assert.deepEqual(labels(vm), ['GameA', 'Try talk-over', ''])
const divider = lines(vm)[1]
assert.equal(list(divider.children)[0].type, 'divider')
assert.ok(list(divider.children)[0].opacity < 1, 'the line is faint')
assert.equal(list(divider.children)[1].font, 'caption')

// Who caused each: the owner chose the cards the pad sent, so their names
// stand on the right, like something sent; the line alone has no side.
assert.deepEqual(sides(vm), ['trailing', 'trailing', ''])
{
  const label = list(lines(vm)[0].children).find((c) => c.type === 'text')
  assert.equal(label.frame_align, 'trailing')
}

// The agent moves the second to another card: that change is the system's,
// so its name stands on the left; the first, still as sent, stays on the right.
setTopic(dbs.chat, pad('p2'), 'talkover', 'Try talk-over', 'elsewhere', 'Elsewhere')
touch(dbs, vm)
assert.deepEqual(labels(vm), ['GameA', 'Elsewhere', ''])
assert.deepEqual(sides(vm), ['trailing', 'leading', ''])
assert.equal(list(lines(vm)[1].children).find((c) => c.type === 'text').frame_align, 'leading')

// A message the owner sent about no card that the agent placed under one is
// the system's too; the agent confirming what was sent leaves it the owner's.
setTopic(dbs.chat, pad('p0'), '', '', 'gamea', 'GameA')
touch(dbs, vm)
assert.deepEqual(sides(vm), ['leading', 'leading', ''])
setTopic(dbs.chat, pad('p0'), 'gamea', 'GameA', 'gamea', 'GameA')
touch(dbs, vm)
assert.deepEqual(sides(vm), ['trailing', 'leading', ''])

// The agent says the second was still about GameA: its divider goes.
setTopic(dbs.chat, pad('p2'), 'talkover', 'Try talk-over', 'gamea', 'GameA')
touch(dbs, vm)
assert.deepEqual(labels(vm), ['GameA', ''])

// And that the third was too: no change of topic is left after the first.
setTopic(dbs.chat, pad('p4'), '', '', 'gamea', 'GameA')
touch(dbs, vm)
assert.deepEqual(labels(vm), ['GameA'])

// A correction to no topic is a change back to none: the line alone.
setTopic(dbs.chat, pad('p4'), '', '', '', '')
touch(dbs, vm)
assert.deepEqual(labels(vm), ['GameA', ''])

// Eager: a topic the owner chooses shows its divider at once, below the last
// message, before anything is sent; one that opened by itself shows none;
// closing it takes it away; choosing the topic already going shows none.
vm.call('choose', 'talkover', true)
vm.call('landed')
assert.deepEqual(labels(vm), ['GameA', '', 'talkover'])
assert.equal(order(vm).at(-1), 'chat.topicline.next')
assert.equal(sides(vm).at(-1), 'trailing', 'a chosen topic is the owner\'s, before it is sent')
vm.call('choose', 'talkover', false)
vm.call('landed')
assert.deepEqual(labels(vm), ['GameA', ''])
vm.call('choose', null)
vm.call('landed')
assert.deepEqual(labels(vm), ['GameA', ''])
setTopic(dbs.chat, pad('p4'), '', '', 'gamea', 'GameA')
touch(dbs, vm)
vm.call('choose', 'gamea', true)
vm.call('landed')
assert.deepEqual(labels(vm), ['GameA'])

// A name too long for the divider's one line is cut to it: Android wraps a text whatever its `lines`
// says, and the place kept for the next divider would then grow as a card opens (2026-12-25).
{
  const { vm } = await boot({ screen: { width: 400, height: 800 } })
  vm.call('choose', 'a topic with a name '.repeat(8).trim(), true)
  vm.call('landed')
  const [label] = labels(vm)
  assert.match(label, /^a topic with a name .*[^ ]…$/)
  assert.ok([...label].length * 6 <= 400 - 48, `it fits its line: ${label}`)
  assert.ok([...label].length * 6 > 400 - 48 - 100, `and fills it: ${label}`)
  vm.call('choose', 'talkover', true)
  vm.call('landed')
  assert.deepEqual(labels(vm), ['talkover'], 'one that fits is whole')
}

console.log('topic dividers: ok')
