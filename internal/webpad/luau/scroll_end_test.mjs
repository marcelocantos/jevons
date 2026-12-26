// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// The scroll-to-bottom button (the owner, 2026-12-23): on the transcript's
// corner while it is scrolled away from its end, gone at the end. The host
// says where the end is (chatTranscript.end, {at_end: its bottom is in view, following: the next
// message will be scrolled to}); a tap
// asks it to ease to the end (to_end_token). All of it is the view's memory:
// nothing is sent or saved, and a chat reopened starts at the end.
//
// What a host does is not tested here: it reports the end by the rule it
// already follows the end by, and eases when the token changes.

process.env.TZ = 'Australia/Melbourne'

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'
import { deviceFacts, threadRows } from './replica.mjs'

const read = (name) => readFileSync(new URL(`../../padmod/bundle/${name}.luau`, import.meta.url), 'utf8')
const modules = {
  exchange: 'return { request = host.request }',
  chat: read('chat'),
  clock: read('clock'),
  calendar: read('calendar'),
  icons: read('icons'), imagerole: read('imagerole'),
  buttons: read('buttons'),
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
  replyimages: read('replyimages'),
  links: read('links'), linkmenu: read('linkmenu'),
  topics: 'local T = {} function T.refresh() end function T.strip() return {} end function T.attach() end function T.step() end function T.export() return {} end function T.import() end function T.selected() return nil end function T.sent() end function T.caption() return { type = "text", text = "" } end function T.action() return false end return T',
  voice: read('voice'),
  ...Object.fromEntries(['soundturn', 'sounds', 'picture'].map((n) => [n, readFileSync(new URL(`../../padmod/bundle/${n}.luau`, import.meta.url), 'utf8')])),
  overlay: read('overlay'),
  decide: read('decide'),
  reactions: read('reactions'),
  theme: read('theme'),
  state: 'local S = { chat = nil, read_only = false, end_row = true } function S.can(name) return name == "end_row" and S.end_row end return S',
  pairing: 'local P = {} function P.paired() return true end function P.open() end function P.interrupted() end return P',
  main: `
local S = require("state")
local chat = require("chat")
local clock = require("clock")
local app = {}
function app.open() chat.open() end
function app.close() chat.close() end
function app.act(id, v) return chat.action(id, v) end
function app.state() return S.chat end
function app.old_host() S.end_row = false end
local voice = require("voice")
voice.speaker = function(_ready) return { type = "button", id = "voice.speaker" } end
voice.line, voice.settings = "", false
voice.status = function(_c) return nil end
function app.sheet() return chat.sheet() end
function app.calendar(now, left)
  return require("calendar").view(now, {width=360, left=left, cancel="cancel",
    action=function(at, duration) return duration or tostring(at) end})
end
function app.stamp(at, now) return clock.stamp(at, now) end
function app.epoch(at) return clock.epoch(at) end
function app.landed() chat.on_chat() end
return app`,
}

let region = "AU"
async function boot() {
  const requests = []
  const timers = []
  const facts = deviceFacts((message, settle) => requests.push(['ROW', 'owner_message', message, settle]))
  const host = (name, args) => {
    if (name === 'facts') return {region}
    if (name === 'request') { requests.push(args); return null }
    if (name === 'after') { timers.push(args); return timers.length }
    if (name === 'cancel') { timers[args[0] - 1] = null; return null }
    if (name === 'now') return Date.now() / 1000
    if (name === 'event' || name === 'invalidate') return null
    if (name === 'chat_info') return { state: 'live', seq: 1 }
    if (facts.host[name]) return facts.host[name](...args)
    throw new Error('unexpected host.' + name)
  }
  const vm = await createVM({ hostNames: ['facts', 'request', 'after', 'cancel', 'event', 'invalidate', 'now', 'chat_info', ...facts.names], host, variant: 'wasm' })
  vm.load(modules, 'main')
  return { vm, requests, rows: threadRows(facts.replica, () => vm.call('landed')) }
}

function walk(node, visit) {
  if (!node || typeof node !== 'object') return
  visit(node)
  for (const value of Object.values(node)) walk(value, visit)
}
const findId = (root, id) => { let found = null; walk(root, (n) => { if (n.id === id) found = n }); return found }
const local = (ms) => {
  const d = new Date(ms)
  return String(d.getHours()).padStart(2, '0') + ':' + String(d.getMinutes()).padStart(2, '0')
}
const SHORT_MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec']

const { vm, requests, rows } = await boot()
const answer = (_ok, page) => rows(page)


const today = new Date(Date.now() - 60_000).toISOString()
const page = (messages) => ({ configured: true, thread_id: 'to-end', running: false, next: messages.length, messages })
const say = (n, from) => ({ id: 'i' + n, message_id: 'm' + n, position: n, from, text: `Message ${n}.`, at: today })
vm.call('open')
rows(page([say(1, 'owner'), say(2, 'agent'), say(3, 'agent')]))
const sheet = () => vm.call('sheet')
const transcript = () => findId(sheet(), 'chatTranscript')
const button = () => findId(sheet(), 'chat.toend')
const count = () => findId(sheet(), 'chat.toend.count')?.text ?? null

assert.equal(transcript().on_end, true, 'the host is asked to report the end')
assert.equal(typeof transcript().to_end_token, 'number', 'and carries a token from the start, so the first is taken as shown')
assert.equal(button(), null, 'at the end there is no button')
assert.equal(Object.keys(findId(sheet(), 'chat.toend.slot').children).length, 0, 'its slot is in the tree all the same, empty, so a host changes nothing around the transcript')

// Scrolled up: the button is on the sheet, a comfortable tap, over the transcript's corner.
const token = transcript().to_end_token
vm.call('act', 'chatTranscript.end', { at_end: false })
assert.ok(button(), 'scrolled away from the end, the button is there')
assert.ok(button().width >= 44 && button().height >= 44, 'a comfortable tap target')
// One surface, and it is the button's own: a complete circle (its corner is half its side) in a solid
// fill with a shadow to float it. (A second surface over it, the tile every icon button gets unless it
// states a background, showed the circle round its edge as arcs: button_rules_test.mjs holds the rule.)
const round = button()
assert.equal(round.width, round.height, 'a circle: as wide as high')
assert.equal(round.corner, round.width / 2, 'whose corner is half its side, so no corner is left square')
assert.equal(round.background, 'accent', 'a solid fill')
assert.ok(round.shadow && round.shadow.radius > 0, 'lifted by a shadow, so it reads as floating above the cards')
assert.equal(round.tint, '#FFFFFF', 'with a white chevron on it')
assert.equal(round.border.color, '#FFFFFF', 'and a ring that sets it off a card of any colour, the owner\'s blue bubbles included')
assert.equal(button().type, 'button')
const slot = findId(sheet(), 'chat.toend.slot')
assert.equal(slot.frame_align, 'bottomTrailing', 'in the transcript\'s bottom corner, by the right hand')
assert.deepEqual([slot.align, slot.max_width, slot.max_height], ['bottomTrailing', 'infinity', 'infinity'], 'on a host that aligns only what has a frame, too')
let frame = null
walk(sheet(), (n) => { if (Array.isArray(n.children) && n.children.some((c) => c && c.id === 'chatTranscript') && n.children.some((c) => c && c.id === 'chat.toend.slot')) frame = n })
assert.ok(frame, 'the button shares the transcript\'s frame, over it, so nothing moves for it')
assert.equal(count(), null, 'nothing new, no count')
assert.equal(transcript().to_end_token, token, 'showing the button asks for nothing')

// Replies that come while reading above are counted; the owner\'s own are not.
rows(page([say(1, 'owner'), say(2, 'agent'), say(3, 'agent'), say(4, 'agent'), say(5, 'owner'), say(6, 'agent')]))
assert.equal(count(), '2', 'two replies came after the reader left the end')
rows(page([...[1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14].map((n) => say(n, n === 1 ? 'owner' : 'agent'))]))
assert.equal(count(), '9+', 'many are 9+')

// The tap asks for the end; the button stays until the host says the end is reached.
vm.call('act', 'chat.toend', null)
const asked = transcript().to_end_token
assert.ok(asked > token, 'a tap is a new ask')
assert.ok(button(), 'it goes when the end is reached, not before')
vm.call('act', 'chatTranscript.end', { at_end: true })
assert.equal(button(), null, 'at the end again, it is gone')
assert.equal(transcript().to_end_token, asked, 'reaching the end asks for nothing')
vm.call('act', 'chatTranscript.end', { at_end: true })
vm.call('act', 'chatTranscript.end', 'junk')
vm.call('act', 'chatTranscript.end', null)
assert.equal(button(), null, 'repeats and junk change nothing')

// Leaving again counts from the newest message then.
vm.call('act', 'chatTranscript.end', { at_end: false })
assert.equal(count(), null, 'a fresh departure has nothing new')

// A message taller than the view (the owner, 2026-12-23): the host stops with its top at the top
// of the view. Its bottom is out of view, so the button is there, but it is still followed: the
// message is on screen, and so will the next be, so nothing is counted.
vm.call('act', 'chatTranscript.end', { at_end: true, following: true })
const upTo = (last, from = 'agent') => rows(page(Array.from({ length: last }, (_, i) => say(i + 1, i === 0 ? 'owner' : i + 1 === last ? from : 'agent'))))
const keyed = (text) => { let row = null; walk(transcript(), (n) => { if (/^chat\.message\./.test(n.id ?? '') && JSON.stringify(n).includes(text)) row = n.id }); return row }
assert.ok(keyed('Message 14.'), 'the newest message has a row')
assert.equal(transcript().end_row, keyed('Message 14.'), 'the host is told which row is the newest message')
assert.equal(transcript().end_row_pulls, false, 'a reply does not pull a reader out of the one before it')
vm.call('act', 'chatTranscript.end', { at_end: false, following: true })
assert.ok(button(), 'stopped at a tall message\'s top, its bottom is out of view: the button is there')
assert.equal(count(), null, 'with nothing counted')
upTo(15)
assert.equal(transcript().end_row, keyed('Message 15.'), 'the next message is the newest now')
assert.equal(count(), null, 'and is not counted: it was scrolled to')
vm.call('act', 'chatTranscript.end', { at_end: false, following: false })
assert.equal(count(), null, 'the owner scrolls away: nothing new yet')
upTo(16)
assert.equal(count(), '1', 'what comes now is counted')
upTo(17, 'owner')
assert.equal(transcript().end_row_pulls, true, 'the owner\'s own message is followed from part way down a tall one')
vm.call('act', 'chatTranscript.end', { at_end: true, following: true })
assert.equal(button(), null, 'the bottom in view: no button')
assert.equal(typeof transcript().on_end_token, 'number', 'a bundle that takes over is told again')
assert.equal(transcript().on_end_token, transcript().on_end_token, 'once')
vm.call('old_host')
assert.equal(transcript().end_row, undefined, 'a host that does not know the keys is not sent them')
assert.equal(transcript().on_end_token, undefined)

// Memory only: nothing sent or saved, and a reopened chat starts at the end.
const sent = requests.length
vm.call('act', 'chatTranscript.end', { at_end: true })
vm.call('act', 'chatTranscript.end', { at_end: false })
assert.equal(requests.length, sent, 'the scroll position sends nothing')
assert.equal(JSON.stringify(vm.call('state')).includes('toend'), false, 'and is not part of the chat the app saves')
vm.call('close')
vm.call('open')
rows(page([say(1, 'owner'), say(2, 'agent')]))
assert.equal(button(), null, 'a chat reopened is at its end, with no button')

vm.close()
console.log('scroll to end: ok')
