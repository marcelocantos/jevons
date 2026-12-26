// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// A long press on an assistant message keeps the system's selection and
// shows a transient rail of recent emoji (🎯T1458). The rail is absent at
// rest, after a tap, and while nothing has been held. The finger that
// opened it can lift without closing it. Any later interaction that is
// not a tap on the rail dismisses it and still does that interaction.
// A reaction stays on the message's id, as a row both devices read.
// Nothing is sent to the thread.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'
import { conversationReplica } from './replica.mjs'

const source = (name) => readFileSync(new URL(`../../padmod/bundle/${name}.luau`, import.meta.url), 'utf8')
const topics = `local T = {}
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
  doubts: source('doubts'),
  shown: source('shown'),
  json: source('json'),
  transcript: source('transcript'),
  facts: source('facts'),
  viewstate: source('viewstate'),
  onscreen: source('onscreen'),
  park: source('park'),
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

const PAGE = {
  configured: true,
  thread_id: 'thread-jevons',
  title: 'Jevons',
  running: false,
  next: 5,
  messages: [
    { id: 'i0', position: 0, from: 'owner', text: 'Typed in T3.' },
    { id: 'i1', position: 1, from: 'agent', text: 'Answered.' },
    { id: 'i1', position: 1, from: 'agent', text: 'Answered once.' },
    { id: 'i2', position: 2, from: 'other', text: 'Worker report.' },
    { id: 'i3', position: 3, from: 'agent', text: '·' },
  ],
}

const CHAT_DDL = `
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
    throw new Error('unexpected host.' + name)
  }
  const vm = await createVM({
    hostNames: ['event', 'request', 'after', 'cancel', 'pref', 'set_pref', 'watch', 'now', 'device_schema', 'device_exec', 'device_query', 'chat_query'],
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
const rail = (vm, id) => byId(sheet(vm), id)
const open = (vm, gesture = 4) => {
  const press = nodes(sheet(vm)).find((n) => typeof n.id === 'string' && n.id.startsWith('chat.react.press/i1/'))
  assert.ok(press, 'assistant text has a press target')
  assert.equal(vm.call('act', press.id + '.long_press', { phase: 'recognized', gesture }), true)
  return press
}
const release = (vm, gesture = 4) => {
  assert.equal(vm.call('system', { source: 'pointer', name: 'up', data: { phase: 'up', gesture, id: 'chat.react.press/i1/1' } }), false)
}

const { vm, requests, watches, dbs, reactionPref } = await boot()
const emojiOf = (id) => dbs.device.prepare('SELECT emoji FROM reaction WHERE message_id = ?').get(id)?.emoji
const recent = () => dbs.device.prepare('SELECT emoji FROM emoji_use ORDER BY used_at DESC').all().map((row) => row.emoji)
const root = sheet(vm)
const column = root.children[0].children
assert.equal(column.at(-1).type === 'hstack' || column.at(-1).id === 'chat.composer' || nodes(column.at(-1)).some((n) => n.id === 'chat.draft') || nodes(column.at(-1)).some((n) => n.id === 'chat.send'), true)
assert.ok(nodes(column.at(-1)).some((n) => n.id === 'chat.draft' || n.id === 'chat.send'), 'composer stays the last column child')

const strip = rail(vm, 'chat.react.strip')
const picker = rail(vm, 'chat.react.picker')
assert.equal(strip.height, 0)
assert.equal(strip.opacity, 0)
assert.equal(picker.height, 0)
assert.equal(picker.opacity, 0)
assert.equal(buttons(root, 'chat.react.use/').length, 0)
assert.equal(buttons(root, 'chat.react.choice/').length, 0)
assert.equal(byId(root, 'chat.react.more'), undefined)

const presses = nodes(root).filter((n) => typeof n.id === 'string' && n.id.startsWith('chat.react.press/'))
assert.ok(presses.length > 0)
for (const n of presses) {
  assert.equal(n.selectable, true)
  assert.equal(n.selection_press, true)
  assert.equal(n.on_long_press, undefined)
  assert.ok(n.id.startsWith('chat.react.press/i1/'), n.id)
}
assert.equal(nodes(root).some((n) => n.id === 'chat.react.press/i0/1'), false)
assert.equal(nodes(root).some((n) => typeof n.id === 'string' && n.id.includes('/i3/')), false)
assert.equal(vm.call('state').messages.filter((m) => m.id === 'i1').length, 1)
assert.equal(vm.call('state').messages.find((m) => m.id === 'i1').text, 'Answered once.')

// A tap, a pointer and a scroll do not raise the rail. Typing still takes.
vm.call('act', 'chat.draft', 'nope')
assert.equal(vm.call('state').draft, 'nope')
vm.call('act', 'chat.draft', '')
assert.equal(vm.call('system', { source: 'pointer', name: 'down', data: { phase: 'down', gesture: 1, id: '' } }), false)
assert.equal(vm.call('system', { source: 'pointer', name: 'scroll', data: { phase: 'scroll', gesture: 1, id: 'chatTranscript' } }), false)
assert.equal(rail(vm, 'chat.react.strip').height, 0)

// The opening finger's lift, scroll and a nameless move are the same gesture.
open(vm, 4)
assert.ok(rail(vm, 'chat.react.strip').height > 0)
assert.equal(rail(vm, 'chat.react.strip').opacity, 1)
assert.equal(rail(vm, 'chat.react.strip').width, 56)
assert.equal(buttons(sheet(vm), 'chat.react.use/').length, 6)
assert.equal(byId(sheet(vm), 'chat.react.more').label, 'All emoji')
assert.ok(watches.some((w) => w[0] === 'pointer' && w[1] === true))
assert.ok(watches.some((w) => w[0] === 'clipboard' && w[1] === true))
assert.equal(vm.call('system', { source: 'pointer', name: 'move', data: { phase: 'move', gesture: 4, id: '' } }), false)
assert.equal(vm.call('system', { source: 'pointer', name: 'scroll', data: { phase: 'scroll', gesture: 4, id: 'chatTranscript' } }), false)
assert.equal(vm.call('system', { source: 'pointer', name: 'down', data: { phase: 'down', gesture: 0, id: '' } }), false)
release(vm, 4)
assert.ok(rail(vm, 'chat.react.strip').height > 0)

// Copy takes the rail down even during the opening hold, and is not consumed.
open(vm, 8)
assert.equal(vm.call('system', { source: 'clipboard', name: 'changed', data: {} }), false)
assert.equal(rail(vm, 'chat.react.strip').height, 0)
assert.ok(watches.some((w) => w[0] === 'pointer' && w[1] === false))

// A later touch, scroll, key or navigation dismisses and still happens.
open(vm, 5)
release(vm, 5)
assert.equal(vm.call('system', { source: 'pointer', name: 'down', data: { phase: 'down', gesture: 6, id: '' } }), false)
assert.equal(rail(vm, 'chat.react.strip').height, 0)

open(vm, 5)
release(vm, 5)
assert.equal(vm.call('system', { source: 'pointer', name: 'scroll', data: { phase: 'scroll', gesture: 6, id: 'chat.react.strip' } }), false)
assert.ok(rail(vm, 'chat.react.strip').height > 0)
assert.equal(vm.call('system', { source: 'pointer', name: 'scroll', data: { phase: 'scroll', gesture: 7, id: 'chat.react.picker' } }), false)
assert.ok(rail(vm, 'chat.react.strip').height > 0)
assert.equal(vm.call('system', { source: 'pointer', name: 'scroll', data: { phase: 'scroll', gesture: 8, id: 'chatTranscript' } }), false)
assert.equal(rail(vm, 'chat.react.strip').height, 0)

open(vm, 5)
release(vm, 5)
assert.equal(vm.call('act', 'chat.draft', 'still typed'), true)
assert.equal(vm.call('state').draft, 'still typed')
assert.equal(rail(vm, 'chat.react.strip').height, 0)
vm.call('act', 'chat.draft', '')

open(vm, 5)
release(vm, 5)
assert.equal(vm.call('act', 'chat.attach'), true)
assert.equal(vm.call('state').attach_open, true)
assert.equal(rail(vm, 'chat.react.strip').height, 0)
vm.call('act', 'chat.attach')

open(vm, 5)
release(vm, 5)
const handle = nodes(sheet(vm)).find((n) => typeof n.id === 'string' && n.id.startsWith('chat.react.press/i1/'))
assert.equal(vm.call('system', { source: 'pointer', name: 'down', data: { phase: 'down', gesture: 9, id: handle.id } }), false)
assert.equal(rail(vm, 'chat.react.strip').height, 0)

// The picker is a grid the owner can search and choose from. Search does not eat keys.
open(vm, 5)
release(vm, 5)
assert.equal(vm.call('act', 'chat.react.more'), true)
assert.ok(rail(vm, 'chat.react.picker').height > 0)
assert.equal(rail(vm, 'chat.react.strip').height, 0)
assert.ok(buttons(sheet(vm), 'chat.react.choice/').length > 8)
assert.equal(vm.call('act', 'chat.react.search', 'thumbs'), false)
assert.ok(byId(sheet(vm), 'chat.react.choice/1f44d'))
assert.equal(buttons(sheet(vm), 'chat.react.choice/').every((n) => n.label.toLowerCase().includes('thumbs')), true)
assert.equal(vm.call('act', 'chat.react.search.key', 's'), false)
assert.ok(rail(vm, 'chat.react.picker').height > 0)
assert.equal(vm.call('act', 'chat.react.search.focus'), false)
assert.equal(vm.call('act', 'chat.react.search.tap'), false)
assert.ok(rail(vm, 'chat.react.picker').height > 0)
// The composer reporting focus is a rebuild moving the caret, not a tap.
// A tap on the composer still closes the picker.
vm.call('act', 'chat.draft.focus')
assert.ok(rail(vm, 'chat.react.picker').height > 0)
vm.call('act', 'chat.draft.selection', { start: 0, end: 0 })
assert.ok(rail(vm, 'chat.react.picker').height > 0)
vm.call('act', 'chat.draft.blur')
assert.ok(rail(vm, 'chat.react.picker').height > 0)
vm.call('act', 'chat.draft.tap')
assert.equal(rail(vm, 'chat.react.picker').height, 0)
open(vm, 5)
release(vm, 5)
assert.equal(vm.call('act', 'chat.react.more'), true)
assert.equal(vm.call('act', 'chat.react.search', 'zzz'), false)
assert.ok(nodes(sheet(vm)).some((n) => n.text === 'No emoji matches that.'))
assert.equal(vm.call('act', 'chat.react.search', ''), false)
const before = requests.length
const count = vm.call('state').messages.length
assert.equal(vm.call('act', 'chat.react.choice/1f44d'), true)
assert.equal(requests.length, before)
assert.equal(vm.call('state').messages.length, count)
assert.equal(byId(sheet(vm), 'chat.react.mark/i1').text, '👍')
// The mark sits on the bubble's bottom-right corner, half outside it, in room kept under every
// reply: the reply's row is the same with the reaction as without it, but for the mark itself.
const rowOf = (root, markId) => nodes(root).find((n) => typeof n.id === 'string' && n.id.startsWith('chat.message.') && nodes(n).some((x) => x.id === markId))
const reactedRow = rowOf(sheet(vm), 'chat.react.mark/i1')
const corner = nodes(reactedRow).find((n) => n.type === 'zstack' && n.align === 'bottomTrailing')
assert.ok(corner, 'the reply and its mark share a frame aligned bottom-right')
assert.equal(corner.children.length, 2)
assert.ok(nodes(corner.children[1]).some((n) => n.id === 'chat.react.mark/i1'), 'the mark is laid over the bubble, not inside it')
assert.ok(!nodes(corner.children[0]).some((n) => n.id === 'chat.react.mark/i1'))
const overhang = corner.children[0].padding[2]
assert.ok(overhang > 0, 'room for the overhang is kept under the bubble')
const withoutMark = JSON.parse(JSON.stringify(reactedRow))
nodes(withoutMark).find((n) => n.type === 'zstack' && n.align === 'bottomTrailing').children.pop()
assert.equal(rail(vm, 'chat.react.picker').height, 0)
assert.equal(emojiOf('i1'), '👍')
assert.equal(recent()[0], '👍')
assert.deepEqual(reactionPref, [])

// The same emoji removes it. Another replaces it and leads the recent list.
open(vm, 2)
release(vm, 2)
assert.equal(buttons(sheet(vm), 'chat.react.use/')[0].id, 'chat.react.use/1f44d')
assert.equal(vm.call('act', 'chat.react.use/1f44d'), true)
assert.equal(byId(sheet(vm), 'chat.react.mark/i1'), undefined)
const bareRow = nodes(sheet(vm)).find((n) => n.id === reactedRow.id)
assert.deepEqual(bareRow, withoutMark, 'taking the reaction off changes nothing in the row but the mark: no height, no move')
assert.equal(emojiOf('i1'), '')
assert.equal(recent()[0], '👍')

open(vm, 2)
release(vm, 2)
assert.equal(vm.call('act', 'chat.react.use/1f602'), true)
assert.equal(byId(sheet(vm), 'chat.react.mark/i1').text, '😂')
assert.equal(recent()[0], '😂')
assert.equal(emojiOf('i1'), '😂')

const again = await boot({ dbs, ahead: 1000000 })
open(again.vm, 3)
release(again.vm, 3)
assert.equal(buttons(sheet(again.vm), 'chat.react.use/')[0].id, 'chat.react.use/1f602')
assert.equal(byId(sheet(again.vm), 'chat.react.mark/i1').text, '😂')
assert.equal(again.vm.call('act', 'chat.react.use/1f44d'), true)
assert.equal(byId(sheet(again.vm), 'chat.react.mark/i1').text, '👍')
assert.equal(emojiOf('i1'), '👍')
assert.deepEqual(again.reactionPref, [])

// Back closes the rail and leaves the chat. A context change does too.
open(vm, 11)
release(vm, 11)
assert.equal(vm.call('system', { source: 'back', name: 'back', data: { sheet: 'chat' } }), true)
assert.equal(rail(vm, 'chat.react.strip').height, 0)
assert.equal(vm.call('state').thread_id, 'thread-jevons')
assert.ok(vm.call('sheet'))

open(vm, 11)
release(vm, 11)
vm.call('retarget', 'thread-other')
assert.equal(rail(vm, 'chat.react.strip').height, 0)

open(vm, 11)
release(vm, 11)
vm.call('drop', 'i1')
assert.equal(rail(vm, 'chat.react.strip').height, 0)

// A control that is not on screen does not open the rail by itself.
assert.equal(vm.call('act', 'chat.react.more'), true)
assert.equal(rail(vm, 'chat.react.strip').height, 0)
assert.equal(vm.call('act', 'chat.react.press/missing/1.long_press', { phase: 'recognized', gesture: 1 }), true)
assert.equal(rail(vm, 'chat.react.strip').height, 0)

// An old device preference is not the store. A row the other device wrote
// is the mark, with nothing written here, and an empty emoji is no mark.
const junk = { 'jevons.reactions': { nope: true } }
const shared = openDbs()
shared.chat.prepare("INSERT INTO message_reaction (message_id, emoji, at, device_id) VALUES ('i1', '😀', 50, 'pippa')").run()
shared.chat.prepare("INSERT INTO emoji_choice (emoji, used_at, device_id) VALUES ('😀', 50, 'pippa')").run()
const seen = await boot({ dbs: shared, prefs: junk })
assert.equal(byId(sheet(seen.vm), 'chat.react.mark/i1').text, '😀')
open(seen.vm, 1)
release(seen.vm, 1)
assert.equal(buttons(sheet(seen.vm), 'chat.react.use/')[0].id, 'chat.react.use/1f600')
assert.equal(shared.device.prepare('SELECT COUNT(*) AS n FROM reaction').get().n, 0)
assert.deepEqual(junk['jevons.reactions'], { nope: true })
assert.deepEqual(seen.reactionPref, [])
shared.chat.prepare("UPDATE message_reaction SET emoji = '', at = 90 WHERE message_id = 'i1'").run()
const gone = await boot({ dbs: shared })
assert.equal(byId(sheet(gone.vm), 'chat.react.mark/i1'), undefined)

// Whose time it is (clock.luau). A reaction of this device's own dated further ahead than its clock or
// the service can vouch for was made while its clock ran fast, and the service never took it. It is
// the owner's reaction: it is kept, dated now, and shown, and the service takes it as made now. (Dated
// the oldest there is, as it once was, it was lost to any reaction the service held.) Nothing is left
// dated ahead for the service to take hours from now.
{
  const dbs = openDbs()
  dbs.chat.prepare("INSERT INTO message_reaction (message_id, emoji, at, device_id) VALUES ('i1', '😀', 50, 'pippa')").run()
  dbs.chat.prepare("INSERT INTO emoji_choice (emoji, used_at, device_id) VALUES ('😀', 50, 'pippa')").run()
  ;(await boot({ dbs })).vm.close?.()
  const HOUR = 3600_000, t0 = Date.now()
  dbs.device.prepare("INSERT INTO reaction (message_id, emoji, at) VALUES ('i1', '\u{1F389}', ?)").run(t0 + 2 * HOUR)
  dbs.device.prepare("INSERT INTO reaction (message_id, emoji, at) VALUES ('i2', '\u{1F44D}', ?)").run(t0 + 2 * HOUR + 1)
  dbs.device.prepare("INSERT INTO emoji_use (emoji, used_at) VALUES ('\u{1F389}', ?)").run(t0 + 2 * HOUR)
  const ahead = await boot({ dbs })
  assert.equal(byId(sheet(ahead.vm), 'chat.react.mark/i1').text, '\u{1F389}', 'the reaction made here is kept and shown')
  const kept = dbs.device.prepare("SELECT message_id, emoji, at FROM reaction ORDER BY message_id").all().map(r => ({ ...r }))
  assert.deepEqual(kept.map(r => r.emoji), ['\u{1F389}', '\u{1F44D}'])
  for (const r of [...kept, ...dbs.device.prepare("SELECT used_at AS at FROM emoji_use").all()]) {
    // (This fixture's uptime runs a second for every read, so its wall clock is within a few seconds.)
    assert.ok(r.at >= t0 - 1000 && r.at <= Date.now() + 5000, `dated ${r.at - Date.now()} ms from now`)
  }
  assert.ok(kept[0].at < kept[1].at, 'in the order they were made')
  assert.ok(ahead.events.some((e) => e[0] === 'client.clock' && /dated 3 reaction choices again/.test(e[1])), JSON.stringify(ahead.events))
  // A later reaction here is later than them.
  open(ahead.vm, 2)
  release(ahead.vm, 2)
  ahead.vm.call('act', 'chat.react.use/1f602')
  const next = dbs.device.prepare("SELECT emoji, at FROM reaction WHERE message_id = 'i1'").get()
  assert.equal(next.emoji, '😂')
  assert.ok(next.at > kept[1].at && next.at <= Date.now() + 5000)
}

// A pad whose clock is slow: the service's reaction, made on another device a moment ago, is dated ten
// minutes ahead of this clock. The owner's reaction here is dated one past it, shows, and is the one
// the service takes; dated by this clock it would be the older, and the mark would go back.
{
  const real = Date.now, service = real()
  Date.now = () => real() - 600_000
  try {
    const dbs = openDbs()
    dbs.chat.prepare("INSERT INTO message_reaction (message_id, emoji, at, device_id) VALUES ('i1', '😀', ?, 'pippa')").run(service - 1000)
    dbs.chat.prepare("INSERT INTO emoji_choice (emoji, used_at, device_id) VALUES ('😀', ?, 'pippa')").run(service - 1000)
    const slow = await boot({ dbs })
    assert.equal(byId(sheet(slow.vm), 'chat.react.mark/i1').text, '😀')
    open(slow.vm, 2)
    release(slow.vm, 2)
    slow.vm.call('act', 'chat.react.use/1f44d')
    const mine = dbs.device.prepare("SELECT emoji, at FROM reaction WHERE message_id = 'i1'").get()
    assert.equal(mine.emoji, '\u{1F44D}')
    assert.ok(mine.at > service - 1000 && mine.at <= service, `the reaction is dated ${mine.at - (service - 1000)} ms past the service's`)
    assert.equal(byId(sheet(slow.vm), 'chat.react.mark/i1').text, '\u{1F44D}', 'and shows')
    assert.ok(dbs.device.prepare("SELECT used_at FROM emoji_use WHERE emoji = '\u{1F44D}'").get().used_at > service - 1000, 'the recent list is dated the same way')
    // A restart before the service has taken it: the row is ahead of this clock, and no stray.
    const again = await boot({ dbs })
    assert.equal(byId(sheet(again.vm), 'chat.react.mark/i1').text, '\u{1F44D}')
    assert.deepEqual({ ...dbs.device.prepare("SELECT emoji, at FROM reaction WHERE message_id = 'i1'").get() }, { ...mine })
    assert.ok(!again.events.some((e) => e[0] === 'client.clock'), 'nothing was dated again')
  } finally {
    Date.now = real
  }
}

// A clock put right while the app runs: the reaction made when it was fast does not stop the next.
{
  const real = Date.now
  let offset = 2 * 3600_000
  Date.now = () => real() + offset
  try {
    const h = await boot()
    open(h.vm, 2)
    release(h.vm, 2)
    h.vm.call('act', 'chat.react.use/1f389')
    assert.ok(h.dbs.device.prepare("SELECT at FROM reaction WHERE message_id = 'i1'").get().at > real() + 3600_000, 'made two hours ahead')
    offset = 0
    open(h.vm, 2)
    release(h.vm, 2)
    h.vm.call('act', 'chat.react.use/1f44d')
    const row = h.dbs.device.prepare("SELECT emoji, at FROM reaction WHERE message_id = 'i1'").get()
    assert.equal(row.emoji, '\u{1F44D}', 'the next reaction is applied')
    assert.ok(Math.abs(row.at - real()) < 5000, `and dated now: ${row.at - real()} ms`)
  } finally {
    Date.now = real
  }
}

// A write that changes no row is not logged as applied (a newer reaction is already there),
// and one that fails tells the owner.
{
  let full = false
  const h = await boot({ full: () => full })
  const said = () => h.events.filter((e) => e[0] === 'client.reaction').map((e) => e[1])
  open(h.vm, 1)
  release(h.vm, 1)
  h.dbs.device.prepare("INSERT INTO reaction (message_id, emoji, at) VALUES ('i1', '\u{1F389}', 9000000000000000)").run()
  h.vm.call('act', 'chat.react.use/1f44d')
  assert.equal(h.dbs.device.prepare("SELECT emoji FROM reaction WHERE message_id = 'i1'").get().emoji, '\u{1F389}')
  assert.ok(said().includes('reaction: reaction not applied: a newer one is already there'), said().join('; '))
  assert.ok(!said().some((line) => line === 'reaction: \u{1F44D}'), 'a 0-row upsert is not an applied one')
  full = true
  open(h.vm, 2)
  release(h.vm, 2)
  h.vm.call('act', 'chat.react.use/1f602')
  assert.equal(h.vm.call('toast'), 'Could not save your reaction. Try again.')
}
