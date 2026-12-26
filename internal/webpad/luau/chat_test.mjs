// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// The chat module as a view of a T3 thread (🎯T147), in the browser
// host's Luau VM against the service's rows in a real SQLite (replica.mjs):
// the thread's messages in order, a send and its copy, a message growing as
// it is written, failures in words, a hot swap, and the old chat when no
// thread is named. The transcript is a query over the rows, asked again when
// they change: this test never fires a timer to make the chat read.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'
import { deviceFacts, threadRows } from './replica.mjs'

const chat = readFileSync(new URL('../../padmod/bundle/chat.luau', import.meta.url), 'utf8')
const reactions = readFileSync(new URL('../../padmod/bundle/reactions.luau', import.meta.url), 'utf8')
const voice = readFileSync(new URL('../../padmod/bundle/voice.luau', import.meta.url), 'utf8')
const modules = {
  // An edit is a row of the pad's own, as in exchange.luau; the test answers it.
  exchange: `return { request = host.request, edit = function(e, done)
    require("facts").exec("INSERT INTO owner_message (id, thread_id, text, written_at, revises, was) VALUES (?, ?, ?, ?, ?, ?)", { e.key, e.thread, e.text, 0, e.of, e.was })
    host.request('EDIT', e, done)
  end }`,
  chat,
  clock: readFileSync(new URL('../../padmod/bundle/clock.luau', import.meta.url), 'utf8'),
  turn: readFileSync(new URL('../../padmod/bundle/turn.luau', import.meta.url), 'utf8'),
  liveloc: readFileSync(new URL('../../padmod/bundle/liveloc.luau', import.meta.url), 'utf8'),
  phrase: readFileSync(new URL('../../padmod/bundle/phrase.luau', import.meta.url), 'utf8'),
  owner: readFileSync(new URL('../../padmod/bundle/owner.luau', import.meta.url), 'utf8'),
  acknowledge: readFileSync(new URL('../../padmod/bundle/acknowledge.luau', import.meta.url), 'utf8'),
  nearhome: readFileSync(new URL('../../padmod/bundle/nearhome.luau', import.meta.url), 'utf8'),
  nearing: readFileSync(new URL('../../padmod/bundle/nearing.luau', import.meta.url), 'utf8'),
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
// The test's clocks stand still, so a run that a loaded machine stalls for a minute sees what a quick
// one does. With the real clock, a stall between a landing and the thread's newest 64 put the landing
// before the oldest shown, and one after a landing ran out the 20 s reply wait before "Waiting for a
// reply…" was asked for: 1.5% of runs at load 218. The pad's uptime never moves, so its wall clock
// stays where Luau's os.time() put it at load (clock.luau); the landings and the thread's messages are
// stamped at NOW_MS, read after the load, which is never before that.
const UPTIME = 1000
let NOW_MS = 0
let vm
const facts = deviceFacts((message, settle) => requests.push(['ROW', 'owner_message', message, settle]), undefined, { now: () => NOW_MS })
const host = (name, args) => {
  if (name === 'request') { requests.push(args); return null }
  if (name === 'after') { timers.push(args); return timers.length }
  if (name === 'cancel') { timers[args[0] - 1] = null; return null }
  if (name === 'now') return UPTIME
  if (name === 'event' || name === 'invalidate') return null
  if (name === 'chat_info') return { state: 'live', seq: 1 }
  if (facts.host[name]) return facts.host[name](...args)
  throw new Error('unexpected host.' + name)
}
vm = await createVM({ hostNames: ['request', 'after', 'cancel', 'event', 'invalidate', 'now', 'chat_info', ...facts.names], host, variant: 'wasm' })
vm.load(modules, 'main')
NOW_MS = Date.now()
const settle = (request, ...r) => {
  if (typeof request[3] !== 'function') return vm.invoke(request[3], ...r)
  request[3](...r)
  vm.call('landed')
}
const answer = (i, ...r) => settle(requests[i], ...r)
// The service's rows say this of the thread now: a page's messages are added to those the thread
// already has (by id, as T3 does), another thread starts afresh, and the app is told the replica changed.
const rows = threadRows(facts.replica, () => vm.call('landed'))
// The chat's own timers, by their delay in whole seconds (the clock's moments only).
const armed = () => timers.filter(Boolean).map((t) => Math.round(t[0]))
const texts = () => vm.call('state').messages.map((m) => `${m.from}:${m.text}${m.pending ? ' (pending)' : ''}${m.live ? ' (live)' : ''}`)

vm.call('open')
assert.equal(requests.length, 0, 'opening asks nobody: the rows are read where they are')
// Until the rows have said which thread this is, nothing can be sent: the
// daemon refuses a send that does not name its thread.
vm.call('act', 'chat.draft', 'Too early.')
vm.call('act', 'chat.send')
assert.equal(requests.length, 0)
assert.match(JSON.stringify(vm.call('sheet').node.children[0].children.at(-1)), /"disabled":true/)
vm.call('act', 'chat.draft', '')
rows({ configured: true, thread_id: 'thread-jevons', title: 'Jevons', running: false, messages: [
  { id: 'i0', position: 0, from: 'owner', text: 'Typed in T3.' },
  { id: 'i1', position: 1, from: 'agent', text: 'Answered.' },
  { id: 'i2', position: 2, from: 'other', text: 'Worker report.' } ] })
// A worker's report (from "other") is in the rows and not on the sheet.
assert.deepEqual(texts(), ['owner:Typed in T3.', 'agent:Answered.'])
assert.equal(vm.call('sheet').node.title, 'Jevons')
assert.ok(armed().every((t) => t === 0), 'an idle chat sets no clock: ' + armed())

// Send: pending at once, one row, then the thread's copy replaces it.
vm.call('act', 'chat.draft', 'Show me the brief.')
vm.call('act', 'chat.send')
assert.deepEqual(requests[0].slice(0, 2), ['ROW', 'owner_message'])
assert.equal(requests[0][2].text, 'Show me the brief.')
assert.equal(texts().at(-1), 'owner:Show me the brief. (pending)')
const key0 = vm.call('state').messages.at(-1).key
answer(0, true, { message_id: 'm3', delivery: 'started' }, 200)
assert.equal(texts().at(-1), 'owner:Show me the brief.', 'landed: still shown, from its own row')
rows({ configured: true, thread_id: 'thread-jevons', title: 'Jevons', running: true, messages: [
  { id: 'i3', position: 3, from: 'owner', text: 'Show me the brief.', message_id: 'm3' },
  { id: 'i4', position: 4, from: 'agent', text: 'Here is', live: true } ] })
assert.deepEqual(texts().slice(-2), ['owner:Show me the brief.', 'agent:Here is (live)'])
assert.equal(texts().length, 4)
assert.equal(vm.call('state').messages.at(-2).key, key0, 'the copy is the same bubble the message was sent from')

// A message being written grows in place, in the same bubble.
const key4 = vm.call('state').messages.at(-1).key
rows({ configured: true, thread_id: 'thread-jevons', title: 'Jevons', running: false, messages: [
  { id: 'i4', position: 4, from: 'agent', text: 'Here is the brief.' } ] })
assert.equal(texts().at(-1), 'agent:Here is the brief.')
assert.equal(texts().length, 4)
assert.equal(vm.call('state').messages.at(-1).key, key4)

// The copy arriving before the send's landing leaves one copy.
vm.call('act', 'chat.draft', 'Second.')
vm.call('act', 'chat.send')
const second0 = requests.at(-1)
rows({ configured: true, thread_id: 'thread-jevons', title: 'Jevons', running: true, messages: [
  { id: 'i5', position: 5, from: 'owner', text: 'Second.', message_id: 'm5' } ] })
assert.equal(texts().length, 6)
settle(second0, true, { message_id: 'm5', delivery: 'steered' }, 200)
assert.equal(texts().length, 5)
assert.equal(texts().at(-1), 'owner:Second.')

// A replica that cannot be read says so, and what was shown stands; a failed send marks the message.
const good = facts.replica.query
facts.replica.query = () => { throw new Error('database disk image is malformed') }
vm.call('landed')
assert.match(JSON.stringify(vm.call('sheet')), /Couldn’t read this conversation/)
assert.equal(texts().length, 5, 'what was shown stands')
facts.replica.query = good
vm.call('landed')
assert.doesNotMatch(JSON.stringify(vm.call('sheet')), /Couldn’t read/)
vm.call('act', 'chat.draft', 'Lost.')
vm.call('act', 'chat.send')
answer(requests.length - 1, false, 'T3 refused this message: the thread is gone', 422)
assert.match(JSON.stringify(vm.call('sheet')), /Not sent: T3 refused/)

// One tap sends a refused message again, as a message of its own that takes its place; words typed are
// a new message, the same words included. Every message names the conversation it was written in.
const lost = requests.at(-1)[2]
assert.equal(lost.thread, 'thread-jevons')
vm.call('act', 'chat.retry.' + lost.key)
assert.equal(requests.at(-1)[2].resends, lost.key)
assert.equal(requests.at(-1)[2].text, 'Lost.')
assert.equal(texts().filter((t) => t.startsWith('owner:Lost.')).length, 1)
answer(requests.length - 1, false, 'T3 refused', 422)
vm.call('act', 'chat.draft', 'Something else.')
vm.call('act', 'chat.send')
assert.equal(requests.at(-1)[2].resends, undefined)
answer(requests.length - 1, true, { message_id: 'm9', delivery: 'started' }, 200)

// The chat thread changed on the Mac: the old transcript goes, with the
// messages sent in it, and the new thread's own rows are shown at once.
rows({ configured: true, thread_id: 'thread-other', title: 'Other', running: false, messages: [
  { id: 'o1', position: 1, from: 'agent', text: 'Another thread.' } ] })
assert.deepEqual(texts(), ['agent:Another thread.'])
assert.equal(vm.call('sheet').node.title, 'Other')
assert.match(JSON.stringify(vm.call('sheet')), /The conversation changed/)
vm.call('act', 'chat.draft', 'For this thread.')
vm.call('act', 'chat.send')
assert.equal(requests.at(-1)[2].thread, 'thread-other')
answer(requests.length - 1, true, { message_id: 'm10', delivery: 'started' }, 200)
assert.deepEqual(texts().filter((t) => t.startsWith('owner:For this')), ['owner:For this thread.'])

// A hot swap keeps the view, each bubble with its key; closing ends it.
const keys = () => vm.call('state').messages.map((m) => m.key)
const kept = keys()
const saved = vm.call('save')
vm.call('restore', saved)
const shown = texts().length
assert.deepEqual(keys(), kept, 'every bubble is the same bubble after the swap')
rows({ configured: true, thread_id: 'thread-other', title: 'Other', running: false, messages: [] })
assert.equal(texts().length, shown)
const before = requests.length
vm.call('act', 'chat.close')
assert.equal(vm.call('state'), null)
assert.equal(requests.length, before)

// A message the service has not taken yet is on its way, and says nothing until it has taken longer than
// normal traffic does (chat.luau, cue_of); closing the chat changes nothing.
// Nothing asks again: the row is there, and its landing says when it went.
vm.call('open')
vm.call('act', 'chat.draft', 'Did this arrive?')
vm.call('act', 'chat.send')
const unsure = requests.at(-1)
const timersBefore = timers.filter(Boolean).length
answer(requests.length - 1, false, 'T3 is not answering.', 0)
const waiting = vm.call('state').messages.at(-1)
assert.deepEqual([waiting.text, waiting.pending, waiting.failed], ['Did this arrive?', true, undefined])
assert.doesNotMatch(JSON.stringify(vm.call('sheet')), /Not sent/)
assert.doesNotMatch(JSON.stringify(vm.call('sheet')), /On the Mac|not on the Mac/)
assert.ok(timers.filter(Boolean).length <= timersBefore, 'no timer sends it again')
const asked0 = requests.length
vm.call('act', 'chat.close')
settle(unsure, true, { message_id: 'm12', delivery: 'started' }, 200)
vm.call('open')
assert.ok(requests.slice(asked0).every((r) => r[0] !== 'ROW'))
assert.doesNotMatch(JSON.stringify(vm.call('sheet')), /Sending…/)

// The same words sent twice while the first is on its way are that one
// message (🎯T1540): one row, one delivery.
for (let i = 0; i < 2; i++) {
  vm.call('act', 'chat.draft', 'Same words.')
  vm.call('act', 'chat.send')
}
const first = requests.at(-1)
assert.equal(requests.filter((r) => r[0] === 'ROW' && r[2]?.text === 'Same words.').length, 1)
assert.equal(vm.call('state').messages.filter((m) => m.text === 'Same words.').length, 1)
settle(first, false, 'T3 refused this message: try again', 422)
// Refused: the same words typed again are a new message of their own.
vm.call('act', 'chat.draft', 'Same words.')
vm.call('act', 'chat.send')
const second = requests.at(-1)
assert.notEqual(first[2].key, second[2].key)
settle(second, true, { message_id: 'm20', delivery: 'started' }, 200)
assert.deepEqual(vm.call('state').messages.filter((m) => m.text === 'Same words.').map((m) => m.failed !== undefined), [true, false])
vm.call('act', 'chat.close')

// The sheet shows the thread's newest 64 messages and nothing older: as more arrive the oldest go, with
// no way back to them.
vm.call('open')
rows({ configured: true, thread_id: 'thread-other', title: 'Other', running: false, messages:
  Array.from({ length: 70 }, (_, i) => ({ id: 'z' + i, position: i, from: i % 2 ? 'agent' : 'owner', text: 'message ' + i, at: new Date(NOW_MS + (i - 60) * 1000).toISOString() })) })
// (The owner's own messages that the thread does not hold are shown too, after it, from their rows: the one
// refused, and those that landed and have no copy among the thread's rows yet. They are beside the 64, never
// in place of a reply: the 64 are the thread's.)
const own = () => vm.call('state').messages.filter((m) => m.name && !m.id)
assert.deepEqual(own().map((m) => [m.text, m.failed]), [['For this thread.', undefined], ['Did this arrive?', undefined], ['Same words.', true], ['Same words.', undefined]])
const read = () => texts().filter((_, i) => !vm.call('state').messages[i].name || vm.call('state').messages[i].id)
const oldest = (i) => (i % 2 ? 'agent' : 'owner') + ':message ' + i
assert.equal(read().length, 64)
assert.equal(read()[0], oldest(6))
assert.equal(read().at(-1), 'agent:message 69')
rows({ configured: true, thread_id: 'thread-other', title: 'Other', running: false, messages: [{ id: 'z70', position: 70, from: 'owner', text: 'message 70' }] })
assert.equal(read().length, 64)
assert.equal(read()[0], oldest(7))
vm.call('act', 'chat.close')

// A dictation in progress does not follow the owner into another conversation: when the chat
// changes thread, or stops being a thread, the listening session is ended and its words dropped.
vm.call('open')
rows({ configured: true, thread_id: 'thread-a', title: 'A', running: false, messages: [] })
const abandoned0 = vm.call('abandoned')
rows({ configured: true, thread_id: 'thread-b', title: 'B', running: false, messages: [] })
assert.equal(vm.call('abandoned'), abandoned0 + 1, 'a rebind ends the dictation')
vm.call('act', 'chat.close')

// The speaker sits in the header just inside the close X, which stays outermost; mirrored when left-handed.
vm.call('open')
rows({ configured: true, thread_id: 'thread-f', title: 'F', running: true, active_run: 'run-2', messages: [
  { id: 'f1', position: 1, from: 'owner', text: 'Asked.', run: 'run-1' },
  { id: 'f2', position: 2, from: 'agent', text: 'Answered.', run: 'run-2', live: true } ] })
const header = () => vm.call('sheet').node
assert.deepEqual(header().trailing.map((b) => b.id), ['voice.speaker', 'chat.close'])
assert.equal(header().leading, undefined)
vm.call('left', true)
assert.deepEqual(header().leading.map((b) => b.id), ['chat.close', 'voice.speaker'])
assert.equal(header().trailing, undefined)
vm.call('left', false)
// The thread's runs are on the messages and the thread, for voice to match an answer to its turn.
assert.deepEqual(Object.values(vm.call('state').messages).map((m) => m.run), ['run-1', 'run-2'])
assert.equal(vm.call('state').active_run, 'run-2')
rows({ configured: true, thread_id: 'thread-f', title: 'F', running: false, messages: [] })
assert.equal(vm.call('state').active_run, undefined, 'idle: no active run')
vm.call('act', 'chat.close')

// The status ("Working…", and voice's listening, countdown, sending, speaking and failures) has one permanent
// place, a slot of fixed height between the transcript and the composer, always in the tree; nothing moves
// when it appears, changes or goes. Voice takes it while the microphone or speaker is active.
vm.call('open')
rows({ configured: true, thread_id: 'thread-g', title: 'G', running: false, messages: [
  { id: 'g1', position: 1, from: 'owner', text: 'Hi.' }] })
// (What is said above the composer has places of its own, which a host refills where they stand.)
// The chat's rows are the sheet's body, with the stage (the transcript and what sits under the topic card, over
// which the card's scrim lies: chat.stage, f5b381613) opened up to its first layer, the column behind the scrim.
const column = () => vm.call('sheet').node.children[0].children
  .flatMap((n) => n.id === 'chat.stage' ? n.children[0].children : [n])
  .flatMap((n) => ['chatSaid', 'chatAbout'].includes(n.id) ? n.children ?? [] : [n])
const slotOf = () => column().find((n) => n.id === 'statusSlot')
const shape = (n) => JSON.stringify((function walk(x) { return Array.isArray(x) ? x.map(walk) : x && typeof x === 'object' ? [x.type, x.id ?? '', x.height ?? '', walk(x.children ?? [])] : x })(n))
const slotText = () => JSON.stringify(slotOf()).match(/"id":"voiceStatus"[^}]*"text":"([^"]*)"|"text":"([^"]*)"[^}]*"id":"voiceStatus"/)
const textIn = (n) => { const t = []; (function w(x) { if (Array.isArray(x)) x.forEach(w); else if (x && typeof x === 'object') { if (x.type === 'text') t.push(x.text); w(x.children); if (x.content) w(x.content) } })(n); return t.join('') }
// The status slot keeps its height while it has nothing to say: when it folded to nothing on a touch screen,
// "Working…" coming and going at every turn moved the end of the transcript up and down (the owner, 18 Dec).
// Everything, the slot included, keeps its shape.
const body = () => shape(column())
const idle = body()
const idleSlot = slotOf()
assert.ok(idleSlot, 'the slot is always in the tree')
assert.ok(idleSlot.height > 0, 'and keeps its room while it has nothing to say')
assert.equal(textIn(idleSlot), '')
// Working: the line is in the slot, not in the transcript, and nothing else changed shape.
rows({ configured: true, thread_id: 'thread-g', title: 'G', running: true, messages: [] })
assert.equal(textIn(slotOf()), 'Working…')
assert.equal(body(), idle, 'the sheet has the same shape while working')
assert.ok(!JSON.stringify(vm.call('sheet')).includes('chatWaiting'), 'nothing is added to the transcript')
assert.equal(slotOf().height, idleSlot.height, 'the slot is as tall while it speaks as when it is quiet')
// Voice takes the slot while it is active, and gives it back.
vm.call('voiceline', '🎙 Listening')
assert.equal(textIn(slotOf()), '🎙 Listening')
assert.equal(body(), idle)
vm.call('voiceline', '🔊 Speaking · tap to stop')
assert.equal(textIn(slotOf()), '🔊 Speaking · tap to stop')
vm.call('voiceline', '')
assert.equal(textIn(slotOf()), 'Working…')
rows({ configured: true, thread_id: 'thread-g', title: 'G', running: false, messages: [] })
assert.equal(textIn(slotOf()), '')
assert.equal(body(), idle)
// A toast (a link copied) is drawn on the canvas, which the chat covers: the slot carries it for its moment,
// in place, after voice's own line; an error toast in red.
vm.call('toast', 'Link copied')
assert.equal(textIn(slotOf()), 'Link copied')
assert.equal(body(), idle, 'a toast does not change the sheet\'s shape')
vm.call('voiceline', '🎙 Listening')
assert.equal(textIn(slotOf()), '🎙 Listening', 'voice\'s line comes first')
vm.call('voiceline', '')
vm.call('toast', 'Only web links open from here', true)
assert.match(JSON.stringify(slotOf()), /"color":"red"/)
vm.call('toast', null)
assert.equal(textIn(slotOf()), '')
// Changes in the slot cross-fade where the host allows.
assert.ok(slotOf().animate_key !== undefined)
// A failure of the chat's own (a message not sent, a replica that cannot be read) is in the slot too, in
// red, and nothing is appended to the transcript as a pseudo-message.
facts.replica.query = () => { throw new Error('database disk image is malformed') }
vm.call('landed')
assert.match(textIn(slotOf()), /Couldn’t read this conversation/)
assert.equal(body(), idle)
const findNode = (n, id) => {
  if (!n || typeof n !== 'object') return null
  if (n.id === id) return n
  for (const child of n.children || []) {
    const hit = findNode(child, id)
    if (hit) return hit
  }
  return n.content ? findNode(n.content, id) : null
}
assert.ok(!JSON.stringify(findNode(vm.call('sheet').node, 'chatTranscript')).includes('Couldn’t read'))
facts.replica.query = good
vm.call('landed')
assert.equal(textIn(slotOf()), '')
vm.call('act', 'chat.close')

// A message that got through and has no reply yet says a reply is awaited (the thread's own "Working…" may be
// a moment away), and one that has not got through after a while says it is still going.
vm.call('open')
rows({ configured: true, thread_id: 'thread-e', title: 'E', running: false, messages: [] })
vm.call('act', 'chat.draft', 'Does anybody hear?')
vm.call('act', 'chat.send')
assert.equal(Object.values(vm.call('state').messages).at(-1).pending, true)
assert.doesNotMatch(JSON.stringify(vm.call('sheet')), /Not sent/)
answer(requests.length - 1, true, { message_id: 'm40', delivery: 'started' }, 200)
const last = Object.values(vm.call('state').messages).at(-1)
assert.deepEqual([last.pending, last.failed], [undefined, undefined], 'delivered')
assert.equal(textIn(slotOf()), 'Waiting for a reply…')
vm.call('act', 'chat.close')

// Messages still on their way never stand in the way of the next one (🎯T155).
vm.call('open')
rows({ configured: true, thread_id: 'thread-c', title: 'C', running: false, messages: [] })
for (let i = 1; i <= 9; i++) {
  vm.call('act', 'chat.draft', 'unsure ' + i)
  vm.call('act', 'chat.send')
  assert.deepEqual(requests.at(-1).slice(0, 2), ['ROW', 'owner_message'])
  assert.equal(requests.at(-1)[2].text, 'unsure ' + i)
  assert.equal(vm.call('state').draft, '')
  answer(requests.length - 1, false, 'timed out', 502)
}
assert.deepEqual(Object.values(vm.call('state').messages).map((m) => m.text), Array.from({ length: 9 }, (_, i) => 'unsure ' + (i + 1)))
vm.call('act', 'chat.close')

// The chat is the owner's conversation with the Overseer. What other agents, tasks and daemons send to
// the thread is not shown, nor an Overseer reply that is only ·, whatever whitespace is around it; hidden
// items are not counted, not kept, and an Overseer reply to one of them is shown.
vm.call('open')
const reports = Array.from({ length: 100 }, (_, i) => ({ id: 'r' + i, position: i, from: 'other', text: 'Worker report ' + i }))
rows({ configured: true, thread_id: 'thread-d', title: 'D', running: false, messages: [
  ...reports,
  { id: 'q1', position: 100, from: 'owner', text: 'Owner asks.' },
  { id: 'q2', position: 101, from: 'agent', text: '\u00B7' },
  { id: 'q3', position: 102, from: 'agent', text: '  \u00B7 \n' },
  { id: 'q4', position: 103, from: 'agent', text: '\u00A0\u00B7\u00A0' },
  { id: 'q5', position: 104, from: 'agent', text: 'Real answer.' },
  { id: 'q6', position: 105, from: 'agent', text: '\u00B7 but more' },
  { id: 'q7', position: 106, from: 'agent', text: '\u00B7\u00B7' },
  { id: 'q8', position: 107, from: 'someone-new', text: 'Unknown sender.' },
  { id: 'q9', position: 108, from: 'agent', text: 'Reply to a hidden report.' } ] })
assert.deepEqual(texts(), ['owner:Owner asks.', 'agent:Real answer.', 'agent:\u00B7 but more', 'agent:\u00B7\u00B7', 'agent:Reply to a hidden report.'])
// One shown while it was being written, which turns out to be only ·, goes.
rows({ configured: true, thread_id: 'thread-d', title: 'D', running: true, messages: [
  { id: 'q10', position: 109, from: 'agent', text: 'Hm', live: true }] })
assert.equal(texts().at(-1), 'agent:Hm (live)')
rows({ configured: true, thread_id: 'thread-d', title: 'D', running: false, messages: [
  { id: 'q10', position: 109, from: 'agent', text: '\u00B7' }] })
assert.equal(texts().at(-1), 'agent:Reply to a hidden report.')
vm.call('act', 'chat.close')

{
  vm.call('open')
  rows({ configured: true, edits: true, thread_id: 'revision-demo', running: false, messages: [
    { id: 'owner', message_id: 'm1', position: 1, from: 'owner', text: 'Move the red square to the left.' },
    { id: 'answer', message_id: 'm2', position: 2, from: 'agent', text: 'I will move it left.' },
  ] })
  const page = (_next, messages) => rows({ configured: true, edits: true, thread_id: 'revision-demo', running: false, messages })
  const bubbles = vm.call('state').messages.map((m) => m.key)
  page(3, [{ id: 'revision', message_id: 'm3', position: 3, from: 'revision', edits: 'm2', original: 'I will move it left.', text: 'I will move it right.' }])
  assert.deepEqual(texts(), ['owner:Move the red square to the left.', 'agent:I will move it right.'])
  page(4, [{ id: 'edit', message_id: 'm4', position: 4, from: 'edit', edits: 'm1', original: 'Move the red square to the left.', text: 'Move the blue square to the left.' }])
  const collect = () => {
    const nodes = []
    const walk = (node) => {
      if (!node || typeof node !== 'object') return
      if (node.type === 'text') nodes.push(node)
      Object.values(node).forEach(walk)
    }
    walk(vm.call('sheet'))
    return nodes
  }
  let nodes = collect()
  assert.equal(nodes.filter((node) => node.spans).length, 0, 'an edit shows the latest text until its marker is tapped')
  const marks = nodes.filter((node) => node.text === 'edited' && String(node.id || '').startsWith('chat.edited.'))
  assert.equal(marks.length, 1, 'only the amended reply is marked: the owner\'s edit leaves no mark')
  for (const mark of marks) vm.call('act', mark.id)
  nodes = collect()
  const revisions = nodes.filter((node) => node.spans)
  assert.equal(revisions.length, 1)
  const words = (node, old, current) => {
    assert(node.spans.some((span) => span.text === old && span.strike === true && span.color))
    assert(node.spans.some((span) => span.text === current && !span.strike && span.color))
    assert.equal(node.color, undefined)
    assert(node.spans.every((span) => span.color))
  }
  words(revisions[0], 'left.', 'right.')
  assert(nodes.some((node) => node.text === 'edited'))
  assert.deepEqual(texts(), ['owner:Move the blue square to the left.', 'agent:I will move it right.'])
  if (process.env.JEVONS_RENDER_FIXTURE) {
    const { writeFileSync } = await import('node:fs')
    writeFileSync(process.env.JEVONS_RENDER_FIXTURE, JSON.stringify(revisions))
  }
  assert.deepEqual(vm.call('state').messages.map((m) => m.key), bubbles, 'an edit and an amendment change a bubble where it stands')
  // An amendment still being written shows nothing; once written, it is shown, though the reply it amends
  // is not among the rows.
  page(5, [{ id: 'old-revision', position: 5, from: 'revision', live: true }])
  assert.equal(texts().length, 2)
  const fallback = { id: 'old-revision', position: 5, from: 'revision', edits: 'outside-window', original: 'It shipped Tuesday.', text: 'It shipped Wednesday.' }
  page(5, [fallback])
  assert.equal(texts().at(-1), 'agent:It shipped Wednesday.')
  const amended = vm.call('state').messages.at(-1).key
  page(6, [fallback, { ...fallback, id: 'old-revision-2', position: 6, text: 'It shipped Thursday.' }])
  assert.deepEqual(texts().slice(2), ['agent:It shipped Thursday.'])
  assert.equal(vm.call('state').messages.at(-1).key, amended, 'a second amendment of the same reply is the same bubble')

}
vm.call('act', 'chat.close')

// A message the thread has and no page lists (queued behind a turn) is held to edit like any other. The
// edit changes the queued message itself, so it lands as that message, and the bubble has the new words.
{
  vm.call('open')
  rows({ configured: true, edits: true, thread_id: 'queued-demo', running: true, messages: [
    { id: 'r1', position: 1, from: 'agent', text: 'Working.', live: true } ] })
  vm.call('act', 'chat.draft', 'Paint the gate red.')
  vm.call('act', 'chat.send')
  const sent = requests.at(-1)
  const landedAs = `x:thread-send:jevons-pad-d-${sent[2].key}`
  answer(requests.length - 1, true, { message_id: landedAs, delivery: 'queued' }, 200)
  const bubble = () => vm.call('state').messages.find((m) => m.from === 'owner')
  assert.equal(bubble().text, 'Paint the gate red.')
  vm.call('act', `chat.bubble.${bubble().key}.long_press`)
  assert.equal(vm.call('state').editing?.ref, landedAs, 'a queued message opens to be edited')
  vm.call('act', 'chat.draft', 'Paint the gate blue.')
  vm.call('act', 'chat.send')
  const edit = requests.at(-1)
  assert.equal(edit[0], 'EDIT')
  assert.deepEqual([edit[1].of, edit[1].was], [landedAs, 'Paint the gate red.'])
  assert.equal(edit[1].text, 'Paint the gate blue.')
  // The service's landing of the edit's row names the very message it changed.
  answer(requests.length - 2, true, { message_id: landedAs, delivery: 'edited' }, 200)
  settle([0, 0, 0, edit[2]], true, { message_id: landedAs, delivery: 'edited' }, 200)
  vm.call('landed')
  assert.equal(bubble().text, 'Paint the gate blue.', 'the queued bubble has the new words before the thread lists it')
  assert.equal(texts().filter((t) => t.startsWith('owner:')).length, 1)
  assert.doesNotMatch(JSON.stringify(vm.call('sheet')), /Edit not sent|"edited"/)
  rows({ configured: true, edits: true, thread_id: 'queued-demo', running: true, messages: [
    { id: 'r2', position: 2, from: 'owner', text: 'Paint the gate blue.', message_id: landedAs } ] })
  assert.deepEqual(texts().slice(-1), ['owner:Paint the gate blue.'])
  vm.call('act', 'chat.close')
}

console.log('chat thread view: ok,', requests.length, 'requests')
