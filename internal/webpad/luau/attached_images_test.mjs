// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// Images attached to a message in T3 (message.images) are drawn in its
// bubble from their reply_image rows, and a tap opens one whole (the owner,
// 2026-12-24: "I'd like to be able to see it inside Jevons").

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
    db: facts.replica.db,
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
const nodes = (root) => { const out = []; walk(root, (n) => { if (n.type) out.push(n) }); return out }
const bubble = (root, key) => { let found; walk(root, (n) => { if (n.id === 'chat.message.' + key) found = n }); return found }
const drawings = (root) => nodes(root).filter((n) => n.type === 'drawing' && n.ops?.[0]?.op === 'image')

const PASTED = '/Users/someone/.t3/userdata/attachments/pasted.png'
const SHOT = '/Users/someone/.t3/userdata/attachments/shot.png'

const session = await boot()
const { vm } = session
const db = session.db
db.prepare(`INSERT INTO reply_image (src, hash, width, height, data) VALUES (?, 'a', 400, 300, 'PASTED'), (?, 'b', 400, 300, 'SHOT')`).run(PASTED, SHOT)
vm.call('open')
session.rows({
  configured: true, thread_id: 'attached', running: false, next: 2,
  messages: [
    { id: 'only', message_id: 'm1', position: 1, from: 'owner', text: '', images: [PASTED] },
    { id: 'answer', message_id: 'm2', position: 2, from: 'agent', text: 'Here it is.', images: [SHOT] },
  ],
})
const messages = vm.call('state').messages
const sheet = vm.call('sheet')
// The owner's: the image they sent and no words at all.
const mine = bubble(sheet, messages[0].key)
assert.equal(drawings(mine).length, 1)
assert.equal(drawings(mine)[0].ops[0].data, 'PASTED')
assert.deepEqual(nodes(mine).filter((n) => n.type === 'text' && n.color !== 'secondary' && n.text === '').length, 0, 'no empty words')
// A reply's, under its words.
const reply = bubble(sheet, messages[1].key)
assert.equal(drawings(reply)[0].ops[0].data, 'SHOT')
assert.ok(nodes(reply).some((n) => n.text === 'Here it is.'))
// A tap opens it whole.
assert.equal(vm.call('act', drawings(mine)[0].id), true)
assert.ok(JSON.stringify(vm.call('sheet')).includes('PASTED'))
vm.close()
console.log('attached images: ok')
