// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos


// The end of the transcript holds still through events that show nothing new
// (the owner, 18 Dec, on the Fold: "any time something happens, it seems to
// scroll back up a bit"). Most of the Overseer's turns answer a worker's
// report with ·, and each such turn starts as a reply with no words yet: that
// drew an empty bubble at the end and folded the reply above it shut, then
// took both back. A hidden reply never changes what the transcript draws.
// Shares chat_test.mjs's harness (its first 97 lines are the VM and daemon).
// The chat module as a view of a T3 thread (🎯T147), in the browser
// host's Luau VM against a scripted daemon (make luau-web-test): the
// thread's messages in order, a send and its echo, a message growing as
// it is written, failures in words, a hot swap, and the old chat when no
// thread is named.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'
import { deviceFacts, threadRows } from './replica.mjs'

const chat = readFileSync(new URL('../../padmod/bundle/chat.luau', import.meta.url), 'utf8')
const reactions = readFileSync(new URL('../../padmod/bundle/reactions.luau', import.meta.url), 'utf8')
const voice = readFileSync(new URL('../../padmod/bundle/voice.luau', import.meta.url), 'utf8')
const modules = {
  exchange: "return { request = host.request }",
  chat,
  clock: readFileSync(new URL('../../padmod/bundle/clock.luau', import.meta.url), 'utf8'),
  turn: readFileSync(new URL('../../padmod/bundle/turn.luau', import.meta.url), 'utf8'),
  liveloc: readFileSync(new URL('../../padmod/bundle/liveloc.luau', import.meta.url), 'utf8'),
  phrase: readFileSync(new URL('../../padmod/bundle/phrase.luau', import.meta.url), 'utf8'),
  owner: readFileSync(new URL('../../padmod/bundle/owner.luau', import.meta.url), 'utf8'),
  acknowledge: readFileSync(new URL('../../padmod/bundle/acknowledge.luau', import.meta.url), 'utf8'),
  crop: readFileSync(new URL('../../padmod/bundle/crop.luau', import.meta.url), 'utf8'),
  system: readFileSync(new URL('../../padmod/bundle/system.luau', import.meta.url), 'utf8'),
  doubts: readFileSync(new URL('../../padmod/bundle/doubts.luau', import.meta.url), 'utf8'),
  shown: readFileSync(new URL('../../padmod/bundle/shown.luau', import.meta.url), 'utf8'),
  json: readFileSync(new URL('../../padmod/bundle/json.luau', import.meta.url), 'utf8'),
  transcript: readFileSync(new URL('../../padmod/bundle/transcript.luau', import.meta.url), 'utf8'),
  compose: readFileSync(new URL('../../padmod/bundle/compose.luau', import.meta.url), 'utf8'),
  facts: readFileSync(new URL('../../padmod/bundle/facts.luau', import.meta.url), 'utf8'),
  viewstate: readFileSync(new URL('../../padmod/bundle/viewstate.luau', import.meta.url), 'utf8'),
  onscreen: readFileSync(new URL('../../padmod/bundle/onscreen.luau', import.meta.url), 'utf8'),
  park: readFileSync(new URL('../../padmod/bundle/park.luau', import.meta.url), 'utf8'),
  markdown: readFileSync(new URL('../../padmod/bundle/markdown.luau', import.meta.url), 'utf8'),
  replyimages: readFileSync(new URL('../../padmod/bundle/replyimages.luau', import.meta.url), 'utf8'),
  topicart: readFileSync(new URL('../../padmod/bundle/topicart.luau', import.meta.url), 'utf8'),
  links: readFileSync(new URL('../../padmod/bundle/links.luau', import.meta.url), 'utf8'), linkmenu: readFileSync(new URL('../../padmod/bundle/linkmenu.luau', import.meta.url), 'utf8'),
  // The pinned topics have their own test (topics_test.mjs).
  topics: 'local T = {} function T.refresh() end function T.strip() return {} end function T.attach() end function T.step() end function T.export() return {} end function T.import() end function T.selected() return nil end function T.sent() end function T.caption() return { type = "text", text = "" } end function T.action() return false end return T',
  voice,
  ...Object.fromEntries(['soundturn', 'sounds', 'picture'].map((n) => [n, readFileSync(new URL(`../../padmod/bundle/${n}.luau`, import.meta.url), 'utf8')])),
  overlay: readFileSync(new URL('../../padmod/bundle/overlay.luau', import.meta.url), 'utf8'),
  decide: readFileSync(new URL('../../padmod/bundle/decide.luau', import.meta.url), 'utf8'),
  reactions,
  theme: readFileSync(new URL('../../padmod/bundle/theme.luau', import.meta.url), 'utf8'),
  // A host that cannot speak: the chat is as it was before voice (🎯T148).
  state: 'local S = { chat = nil, read_only = false } function S.can() return false end return S',
  pairing: 'local P = {} function P.paired() return true end function P.open() end function P.interrupted() end return P',
  main: `
local S = require("state")
local chat = require("chat")
local app = {}
function app.open() chat.open() end
function app.act(id, v) return chat.action(id, v) end
function app.state() return S.chat end
-- Counts the dictation sessions the chat abandons, whether or not the voice module has abandon yet.
local abandons = 0
local voice = require("voice")
local original = voice.abandon
voice.abandon = function(c) abandons += 1 if original then original(c) end end
-- A host that cannot speak has no speaker button; this test is of where the chat puts one.
voice.speaker = function(_ready) return { type = "button", id = "voice.speaker" } end
-- The status line voice would give, under the test's control: what the chat does with it is under test.
voice.line, voice.settings = "", false
voice.status = function(_c)
	if voice.settings then
		return { type = "vstack", id = "voicePanel", children = { { type = "text", text = "settings" }, { type = "button", id = "voice.quiet", content = { type = "text", id = "voiceStatus", text = voice.line } } } }
	end
	if voice.line == "" then
		return nil
	end
	return { type = "vstack", id = "voicePanel", children = { { type = "button", id = "voice.quiet", content = { type = "text", id = "voiceStatus", text = voice.line, color = "red" } } } }
end
function app.abandoned() return abandons end
function app.sheet() return chat.sheet() end
function app.left(on) S.left_handed = on end
function app.voiceline(text, settings) local v = require("voice") v.line = text v.settings = settings or false S.chat.voice = S.chat.voice or {} S.chat.voice.settings = settings or false end
function app.toast(text, err) S.toast = if text then { text = text, error = err == true } else nil end
function app.landed() chat.on_chat() end
function app.save() return chat.save() end
function app.restore(s) S.chat = nil chat.restore(s) end
return app`,
}
// A message the owner sends is a row of the device's database, seen among the requests as
// ['ROW', 'owner_message', {text, key, thread}]: answering it is the service writing where it landed.
const requests = [], timers = []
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
const answer = (i, ...r) => settle(requests[i], ...r)
const fire = () => { const i = timers.findLastIndex((t) => t && t[0] !== 45); const t = timers[i]; timers[i] = null; vm.invoke(t[1]) }
const texts = () => vm.call('state').messages.map((m) => `${m.from}:${m.text}${m.pending ? ' (pending)' : ''}${m.live ? ' (live)' : ''}`)


const transcriptNode = () => {
  const find = (x) => {
    if (Array.isArray(x)) { for (const y of x) { const r = find(y); if (r) return r } return null }
    if (x && typeof x === 'object') { if (x.type === 'scroll' && x.anchor === 'bottom') return x; return find(x.children) || find(x.content) }
    return null
  }
  return find(vm.call('sheet').node)
}
const drawn = () => JSON.stringify(transcriptNode().children)
const tell = threadRows(facts.replica, () => vm.call('landed'))
const page = (messages, running) => tell({ configured: true, thread_id: 't', title: 'J', running, messages })
vm.call('open')
const long = '# Plan\n\nFirst paragraph.\n\n## Step one\n\nDetail one.\n\n## Step two\n\nDetail two.'
tell({ configured: true, thread_id: 't', title: 'J', running: false, messages: [
  { id: 'i0', position: 0, from: 'owner', text: 'Ask.' },
  { id: 'i1', position: 1, from: 'agent', text: long } ] })
const before = drawn()
const steps = [
  ['a worker report', [{ id: 'w1', position: 2, from: 'other', text: 'Worker report.' }], true],
  ['a reply with no words yet', [{ id: 'd1', position: 3, from: 'agent', text: '', live: true }], true],
  ['a reply of only whitespace', [{ id: 'd1', position: 3, from: 'agent', text: ' \n', live: true }], true],
  ['a · being written', [{ id: 'd1', position: 3, from: 'agent', text: '·', live: true }], true],
  ['a · finished', [{ id: 'd1', position: 3, from: 'agent', text: '·' }], false],
]
for (const [what, messages, running] of steps) {
  page(messages, running)
  assert.equal(drawn(), before, `${what} changed the transcript`)
}
// The newest reply the transcript shows stays open: a hidden one after it does not count.
assert.match(drawn(), /"id":"chat.fold.2","text":"▾ Less"/)
// A real reply still arrives at the end, and the one before it folds.
page([{ id: 'r2', position: 4, from: 'agent', text: 'A real answer.' }], false)
const rows = transcriptNode().children.map((r) => r.id ?? '')
assert.deepEqual(rows.slice(1, -1), ['chat.message.1', 'chat.message.2', 'chat.message.3'])
assert.notEqual(drawn(), before)
console.log('tail_steady_test: ok')
