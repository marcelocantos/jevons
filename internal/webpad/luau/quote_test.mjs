// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// The quote button under the emoji rail (the owner, 2026-12-24: "a little quotation mark button
// underneath the list of emojis"): a tap puts the words selected in the reply, else the whole
// reply, in the draft as a Markdown quote ("> " before each line) on lines of their own, with
// the caret on a fresh line after it. The draft is the owner's at once, as a paste would make it.
//
// And the rail is not closed by what the host says on its own about where the transcript
// stands (<id>.end, <id>.place): a long press that starts a selection can move the transcript,
// and on 24 Dec at 11:47 the rail opened and closed 85 ms later on "action chatTranscript.end".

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
  const fields = []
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
    if (name === 'invalidate') return null
    if (name === 'field') { fields.push(args); return opts.field ? opts.field(args[0], args[1]) : null }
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
    hostNames: ['event', 'field', 'invalidate', 'request', 'after', 'cancel', 'pref', 'set_pref', 'watch', 'now', 'device_schema', 'device_exec', 'device_query', 'chat_query'],
    host,
    variant: 'wasm',
  })
  vm.load(modules, 'main')
  vm.call('open')
  // The thread's rows, as the service writes them (a second boot on the same databases writes the same).
  conversationReplica(opts.page ?? PAGE, { db: dbs.chat })
  vm.call('landed')
  return { vm, requests, watches, prefs, dbs, reactionPref, events, fields }
}

function deviceExec(db, ddl) {
  db.exec(String(ddl).replace(/^CREATE TABLE /, 'CREATE TABLE IF NOT EXISTS '))
}

const sheet = (vm) => vm.call('sheet').node
const rail = (vm, id) => byId(sheet(vm), id)
const press = (vm, gesture = 4) => {
  const target = nodes(sheet(vm)).find((n) => typeof n.id === 'string' && n.id.startsWith('chat.react.press/i1/'))
  assert.ok(target, 'assistant text has a press target')
  assert.equal(vm.call('act', target.id + '.long_press', { phase: 'recognized', gesture }), true)
  return target
}
const draft = (vm) => vm.call('state').draft
const selectionOf = (vm) => byId(sheet(vm), 'chat.draft').selection

// What the host says is selected: nothing, until a test says otherwise.
let selected = null
const { vm, fields } = await boot({
  field: (id) => {
    if (selected && id === selected.id) return { text: selected.text, start: selected.start, end: selected.end, unit: 'utf8', focused: true }
    return null
  },
})

// 1. The quote button is under the emoji list, apart from it, whole, and only while the rail is open.
assert.equal(rail(vm, 'chat.react.quote'), undefined, 'no quote button at rest')
press(vm)
const strip = rail(vm, 'chat.react.strip')
const kids = strip.children
const quote = kids.at(-1)
assert.equal(quote.id, 'chat.react.quote')
assert.equal(quote.type, 'button')
assert.equal(quote.label, 'Quote in your message')
assert.equal(quote.content.text, '\u201C', 'a quotation mark')
assert.ok(quote.min_width >= 48 && quote.min_height >= 48, 'a whole touch target')
assert.equal(kids.at(-3).id, 'chat.react.more', 'under the emoji list and its All emoji button')
assert.ok(kids.at(-2).height >= 12, 'a gap between the last emoji and the quote button')
const buttonsIn = kids.filter((n) => n.type === 'button').length
assert.equal(strip.height, buttonsIn * 52 + kids.at(-2).height, 'the strip is tall enough for every button and the gap')

// 2. The host's own reports of where the transcript stands do not close the rail.
vm.call('act', 'chatTranscript.end', { at_end: false, following: true })
vm.call('act', 'chatTranscript.place', { row: 'chat.message.2', offset: 4 })
assert.ok(rail(vm, 'chat.react.strip').height > 0, 'the rail stays through the host saying where the transcript is')

// 3. With nothing selected the whole reply is quoted, and the caret waits on a fresh line.
assert.equal(vm.call('act', 'chat.react.quote'), true)
assert.equal(draft(vm), '> Answered once.\n\n')
assert.deepEqual(selectionOf(vm), { start: draft(vm).length, end: draft(vm).length, unit: 'utf8' }, 'the caret is put after it, said to the host')
assert.equal(rail(vm, 'chat.react.strip').height, 0, 'the rail closes')
assert.ok(fields.some((f) => f[0] === 'chat.draft' && f[1] && f[1].command === 'focus'), 'the composer is given the caret')

// The owner types: the caret is theirs again, and the words follow the quote on their own line.
vm.call('act', 'chat.draft', '> Answered once.\n\nWhy?')
assert.equal(draft(vm), '> Answered once.\n\nWhy?')
assert.equal(selectionOf(vm), undefined, 'the field keeps its own caret once the owner types')

// 4. A selection in the reply is what is quoted, after what is there, on a line of its own.
press(vm, 6)
const target = nodes(sheet(vm)).find((n) => typeof n.id === 'string' && n.id.startsWith('chat.react.press/i1/'))
selected = { id: target.id, text: 'Answered once.', start: 9, end: 13 }
assert.equal(vm.call('act', 'chat.react.quote'), true)
assert.equal(draft(vm), '> Answered once.\n\nWhy?\n> once\n\n')

// 5. The caret in the middle of the draft: the quote goes in there, and what followed it starts
//    a line of its own after the caret.
vm.call('act', 'chat.draft', 'Before after')
vm.call('act', 'chat.draft.selection', { start: 7, end: 7, unit: 'utf8' })
press(vm, 7)
selected = null
assert.equal(vm.call('act', 'chat.react.quote'), true)
assert.equal(draft(vm), 'Before \n> Answered once.\n\n\nafter')
const at = 'Before \n> Answered once.\n\n'.length
assert.deepEqual(selectionOf(vm), { start: at, end: at, unit: 'utf8' })

// 6. A selection in another message is not this reply's: the whole reply is quoted.
vm.call('act', 'chat.draft', '')
press(vm, 8)
selected = { id: 'chat.react.press/i9/1', text: 'Something else', start: 0, end: 9 }
vm.call('act', 'chat.react.quote')
assert.equal(draft(vm), '> Answered once.\n\n')

// 7. A quote with the rail closed does nothing.
vm.call('act', 'chat.draft', '')
assert.equal(vm.call('act', 'chat.react.quote'), true)
assert.equal(draft(vm), '')

// 8. Several lines: every line quoted, a blank line a bare ">", none at either end, no trailing
//    spaces, a Windows line end read as one.
press(vm, 9)
const lines = '\nfirst line  \r\n\nsecond line\n\n'
selected = { id: target.id, text: lines, start: 0, end: lines.length }
vm.call('act', 'chat.react.quote')
assert.equal(draft(vm), '> first line\n>\n> second line\n\n')
console.log('quote test passed')

// Quotes are drawn as quote blocks (the owner, 2026-12-24: "Format quote blocks appropriately. Both
// in my questions and your responses"): a bar, muted words set in, a nested quote with a bar of its
// own, ended by a blank line or a line without ">". No ">" is shown, except in a fenced block.
{
  const WORDS = [
    '> Outer one',
    '> > Inner two',
    '> Outer again',
    'Plain after.',
    '',
    '> Second quote',
    '',
    '```',
    '> code line',
    '```',
  ].join('\n')
  // A quoted line is a row: three hairlines of bar for each quote it is inside, then its words.
  const bars = (n) => list(n.children).filter((c) => c.type === 'divider').length
  const isRow = (n) => n.type === 'hstack' && list(n.children)[0]?.type === 'divider'
  const textOf = (n) => n.text ?? list(n.spans).map((s) => s.text).join('')
  const words = (root) => nodes(root).filter((n) => n.type === 'text').map(textOf)
  const quoted = (root) => nodes(root).filter(isRow).flatMap((row) => words(row).length ? [[bars(row) / 3, words(row).join(' / ')]] : [])
  const depthOf = (n, d = 1) => Math.max(d, ...[...list(n.children), ...(n.content ? [n.content] : [])].map((c) => depthOf(c, d + 1)))
  const check = (root, who) => {
    assert.deepEqual(quoted(root), [[1, 'Outer one'], [2, 'Inner two'], [1, 'Outer again'], [1, 'Second quote']], who + ': the quoted lines, at their depths')
    // A quote in a quote is no deeper in the tree: the hosts drop what lies too far down.
    for (const row of nodes(root).filter(isRow)) assert.ok(depthOf(row) <= 2, who + ': a row and its words')
    const shown = words(root)
    assert.ok(shown.includes('Plain after.'), who + ': the line after a quote is not in it: ' + JSON.stringify(shown))
    assert.ok(shown.some((t) => t.includes('> code line')), who + ': ">" in a fenced block stays')
    assert.ok(!shown.some((t) => !t.includes('code line') && /(^|\n)\s*>/.test(t)), who + ': no ">" shown: ' + JSON.stringify(shown))
  }
  const page = (messages) => ({ ...PAGE, next: messages.length, messages })
  const bubble = async (message) => (await boot({ page: page([{ id: 'i0', position: 0, ...message }]) })).vm

  check(sheet(await bubble({ from: 'owner', text: WORDS })), 'the owner')
  check(sheet(await bubble({ from: 'agent', text: 'Said.\n\n' + WORDS })), 'a reply')

  // A reply that opens with a quote shows it, and its first answer, while folded.
  const folded = sheet(await bubble({ from: 'agent', text: '> You asked why.\n\nBecause.\n\n## More\nDetail.' }))
  assert.deepEqual(quoted(folded), [[1, 'You asked why.']])
  assert.ok(words(folded).includes('Because.') && !words(folded).some((t) => t.startsWith('>')), JSON.stringify(words(folded)))

  // The diff of an amended reply keeps the quote a quote. (The owner's own
  // edited messages have no diff.)
  const vm2 = await bubble({ from: 'agent', text: '> Quoted words\n\nThe new answer', original: '> Quoted words\n\nThe old answer', edited: true })
  const marker = nodes(sheet(vm2)).find((n) => n.on_tap && String(n.id).startsWith('chat.edited'))
  assert.ok(marker, 'the edited marker')
  vm2.call('act', marker.id)
  const diffed = sheet(vm2)
  assert.deepEqual(quoted(diffed), [[1, 'Quoted words']], 'the diff')
  assert.ok(words(diffed).some((t) => t.includes('old') && t.includes('new')), 'both wordings')
}
console.log('quote blocks: ok')
