// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// An edited message of the owner's shows its latest text and nothing else:
// no mark, no diff, no old words, also for a chat saved by an earlier
// bundle that had them (the owner, 2026-12-24). An amended reply keeps its
// small "edited" marker: a tap shows the word diff in place, the next hides
// it, and which diffs are open is memory on this pad only.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'
import { deviceFacts, threadRows } from './replica.mjs'

const read = (name) => readFileSync(new URL(`../../padmod/bundle/${name}.luau`, import.meta.url), 'utf8')
const modules = {
  exchange: 'return { request = host.request }',
  chat: read('chat'),
  clock: read('clock'),
  turn: read('turn'),
  liveloc: read('liveloc'),
  phrase: read('phrase'),
  owner: read('owner'),
  acknowledge: read('acknowledge'),
  nearhome: read('nearhome'),
  nearing: read('nearing'),
  crop: read('crop'),
  system: read('system'),
  doubts: read('doubts'),
  shown: read('shown'),
  json: read('json'),
  transcript: read('transcript'),
  compose: read('compose'),
  facts: read('facts'),
  viewstate: read('viewstate'),
  onscreen: read('onscreen'),
  park: read('park'),
  markdown: read('markdown'),
  replyimages: read('replyimages'), topicart: read('topicart'),
  links: read('links'), linkmenu: read('linkmenu'),
  topics: 'local T = {} function T.refresh() end function T.strip() return {} end function T.attach() end function T.step() end function T.export() return {} end function T.import() end function T.selected() return nil end function T.sent() end function T.caption() return { type = "text", text = "" } end function T.action() return false end return T',
  voice: read('voice'),
  ...Object.fromEntries(['soundturn', 'sounds', 'picture'].map((n) => [n, readFileSync(new URL(`../../padmod/bundle/${n}.luau`, import.meta.url), 'utf8')])),
  overlay: read('overlay'),
  decide: read('decide'),
  reactions: read('reactions'),
  theme: read('theme'),
  state: 'local S = { chat = nil, read_only = false } function S.can() return false end return S',
  pairing: 'local P = {} function P.paired() return true end function P.open() end function P.interrupted() end return P',
  main: `
local S = require("state")
local chat = require("chat")
local app = {}
function app.open() chat.open() end
function app.act(id, v) return chat.action(id, v) end
function app.state() return S.chat end
local voice = require("voice")
voice.speaker = function(_ready) return { type = "button", id = "voice.speaker" } end
voice.line, voice.settings = "", false
voice.status = function(_c) return nil end
function app.sheet() return chat.sheet() end
function app.landed() chat.on_chat() end
function app.save() return chat.save() end
function app.restore(s) S.chat = nil chat.restore(s) end
return app`,
}

const OWNER_BEFORE = 'Move the red square to the left.'
const OWNER_AFTER = 'Move the blue square to the left.'
const AGENT_BEFORE = 'I will move it left.'
const AGENT_AFTER = 'I will move it right.'

async function boot() {
  const requests = []
  const timers = []
  let vm
  const facts = deviceFacts((message, settle) => requests.push(['ROW', 'owner_message', message, settle]))
  const host = (name, args) => {
    if (name === 'request') { requests.push(args); return null }
    if (name === 'after') { timers.push(args); return timers.length }
    if (name === 'cancel') { timers[args[0] - 1] = null; return null }
    if (name === 'now') return Date.now() / 1000
    if (name === 'event' || name === 'invalidate') return null
    if (name === 'chat_info') return { state: 'live', seq: 1 }
    if (facts.host[name]) return facts.host[name](...args)
    throw new Error('unexpected host.' + name)
  }
  vm = await createVM({ hostNames: ['request', 'after', 'cancel', 'event', 'invalidate', 'now', 'chat_info', ...facts.names], host, variant: 'wasm' })
  vm.load(modules, 'main')
  const settle = (request, ...r) => {
    if (typeof request[3] !== 'function') return vm.invoke(request[3], ...r)
    request[3](...r)
    vm.call('landed')
  }
  return {
    vm,
    requests,
    rows: threadRows(facts.replica, () => vm.call('landed')),
    answer: (i, ...r) => settle(requests[i], ...r),
    fire: () => {
      const i = timers.findLastIndex((t) => t && t[0] !== 45)
      const t = timers[i]
      timers[i] = null
      vm.invoke(t[1])
    },
  }
}

function walk(node, visit) {
  if (!node || typeof node !== 'object') return
  visit(node)
  for (const value of Object.values(node)) walk(value, visit)
}

function textNodes(root) {
  const out = []
  walk(root, (node) => { if (node.type === 'text') out.push(node) })
  return out
}

function findId(root, id) {
  let found = null
  walk(root, (node) => { if (node.id === id) found = node })
  return found
}

function shape(node) {
  const copy = JSON.parse(JSON.stringify(node))
  delete copy.text
  return copy
}

function saying(root, text) {
  const node = textNodes(root).find((item) => item.text === text)
  assert.ok(node, `no text node says ${JSON.stringify(text)}`)
  return node
}

// The rows both devices share: the words, what they replaced, and that
// the message was edited. Not whether this pad is showing the diff.
function sharedRows(vm) {
  return vm.call('state').messages.map((m) => ({
    key: m.key, id: m.id, from: m.from, message_id: m.message_id,
    text: m.text, original: m.original, edited: m.edited === true,
  }))
}

const session = await boot()
const { vm, requests } = session
vm.call('open')
session.rows({
  configured: true, edits: true, thread_id: 'edit-presentation', running: false, next: 2,
  messages: [
    { id: 'owner', message_id: 'm1', position: 1, from: 'owner', text: OWNER_BEFORE },
    { id: 'answer', message_id: 'm2', position: 2, from: 'agent', text: AGENT_BEFORE },
  ],
})
const plain = vm.call('sheet')
const ownerPlain = shape(saying(plain, OWNER_BEFORE))
const agentPlain = shape(saying(plain, AGENT_BEFORE))

session.rows({
  configured: true, edits: true, thread_id: 'edit-presentation', running: false, next: 3,
  messages: [{ id: 'revision', message_id: 'm3', position: 3, from: 'revision', edits: 'm2', original: AGENT_BEFORE, text: AGENT_AFTER }],
})
session.rows({
  configured: true, edits: true, thread_id: 'edit-presentation', running: false, next: 4,
  messages: [{ id: 'edit', message_id: 'm4', position: 4, from: 'edit', edits: 'm1', original: OWNER_BEFORE, text: OWNER_AFTER }],
})

const rows = sharedRows(vm)
assert.deepEqual(rows.map((m) => m.text), [OWNER_AFTER, AGENT_AFTER])
assert.deepEqual(rows.map((m) => m.original), [undefined, AGENT_BEFORE])
assert.deepEqual(rows.map((m) => m.edited), [false, true])
const [ownerKey, replyKey] = rows.map((m) => m.key)

// The owner's bubble says only the latest words.
function ownerClean(root, why) {
  const bubble = findId(root, 'chat.message.' + ownerKey)
  assert.ok(bubble, 'the owner\'s bubble')
  assert.deepEqual(shape(saying(bubble, OWNER_AFTER)), ownerPlain, why + ': drawn like any other message')
  for (const node of textNodes(bubble)) {
    assert.ok(!String(node.id || '').startsWith('chat.edited'), why + ': no marker')
    assert.ok(!node.spans, why + ': no diff')
    assert.ok(!/edited|red square/.test(node.text || ''), why + ': ' + node.text)
  }
  assert.ok(!/edited/i.test(JSON.stringify(bubble).replace(/chat\.[a-z_.]+/g, '')), why + ': no label says edited')
}

const sheet = vm.call('sheet')
assert.equal(textNodes(sheet).some((node) => node.spans), false, 'the diff is hidden until the marker is tapped')
ownerClean(sheet, 'as it arrives')
assert.deepEqual(shape(saying(sheet, AGENT_AFTER)), agentPlain, 'an amended reply is drawn like any other reply')

const marker = 'chat.edited.' + replyKey
const mark = findId(sheet, marker)
assert.ok(mark, 'edited marker on the reply')
assert.equal(mark.text, 'edited')
assert.equal(mark.on_tap, true)
assert.equal(mark.lines, undefined, 'the marker wraps; it is not cut off')
assert.equal(mark.line_limit, undefined, 'the marker wraps; it is not cut off')
assert.ok(mark.font && mark.font.size < 17, 'the marker is smaller than the message')
assert.equal(mark.font.weight, 'medium')

const traffic = requests.length
assert.equal(vm.call('act', marker), true)
const open = vm.call('sheet')
const diff = textNodes(open).find((node) => node.spans && node.text === AGENT_AFTER)
assert.ok(diff, 'the diff of the reply')
assert.ok(diff.spans.some((span) => span.text === 'left.' && span.strike === true))
assert.ok(diff.spans.some((span) => span.text === 'right.' && span.strike !== true))
ownerClean(open, 'with the reply\'s diff open')
assert.deepEqual(sharedRows(vm), rows, 'opening the diff does not change the shared rows')
assert.equal(requests.length, traffic, 'opening the diff sends nothing')

// A tap aimed at a marker the owner's message no longer has opens nothing.
vm.call('act', 'chat.edited.' + ownerKey)
ownerClean(vm.call('sheet'), 'tapped where the marker was')

vm.call('act', marker)
const shut = vm.call('sheet')
assert.equal(textNodes(shut).some((node) => node.spans), false, 'the next tap hides the diff')
assert.deepEqual(shape(saying(shut, AGENT_AFTER)), agentPlain)
assert.deepEqual(sharedRows(vm), rows)
assert.equal(requests.length, traffic)

// A new session keeps the edit and starts with the latest text. The open
// diff was only this session's memory.
vm.call('act', marker)
const saved = vm.call('save')
assert.equal(JSON.stringify(saved).includes('diff_shown'), false)
vm.close()

// As an earlier bundle saved it: the owner's message still says it was
// edited and what it read first.
const older = JSON.parse(JSON.stringify(saved))
let marked = 0
walk(older, (node) => {
  if (node.from === 'owner' && node.text === OWNER_AFTER) {
    node.edited = true
    node.original = OWNER_BEFORE
    marked += 1
  }
})
assert.ok(marked > 0, 'the saved chat holds the owner\'s message')

for (const state of [saved, older]) {
  const again = await boot()
  again.vm.call('restore', state)
  const restarted = again.vm.call('sheet')
  assert.equal(textNodes(restarted).some((node) => node.spans), false, 'a restarted app shows the latest text')
  ownerClean(restarted, state === older ? 'restored from an earlier bundle' : 'restored')
  assert.ok(saying(restarted, AGENT_AFTER))
  assert.deepEqual(sharedRows(again.vm).map((m) => m.text), [OWNER_AFTER, AGENT_AFTER])
  const revived = textNodes(restarted).find((node) => typeof node.id === 'string' && node.id.startsWith('chat.edited.'))
  assert.equal(again.vm.call('act', revived.id), true)
  assert.equal(textNodes(again.vm.call('sheet')).some((node) => node.spans), true, 'the diff can be opened again from the saved amendment')
  again.vm.close()
}

console.log('edit presentation: ok')
