// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// A sideways drag on the transcript slides the bubbles left to show when
// each message was written. The times are drawn under their bubbles, still,
// at each bubble's right end; the drag is local view state in memory (never
// written anywhere), clamped to how wide the time is, and springs back.
//
// What a host decides is not tested here: that a drag is clearly sideways
// and to the left is PanScrollView's (its unit test), and the slide itself.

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
local clock = require("clock")
local app = {}
function app.open() chat.open() end
function app.close() chat.close() end
function app.act(id, v) return chat.action(id, v) end
function app.state() return S.chat end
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

// Check every rendered action against the host calendar, independently of
// the VM's civil-day arithmetic. Include both DST changes and a leap February.
function calendar(iso, left = false) {
  const now = new Date(iso)
  const [quick, legend, header, ...weeks] = vm.call('calendar', +now / 1000, left).children
  const days = weeks.flatMap(row => row.children)
  const morning = days.filter(cell => cell.id)
  const y = now.getFullYear(), m = now.getMonth(), d = now.getDate()
  const end = new Date(y, m + 1, Math.min(d, new Date(y, m + 2, 0).getDate()))
  const expected = []
  for (let day = new Date(y, m, d); day <= end; day.setDate(day.getDate() + 1)) {
    const at = new Date(+day)
    at.setHours([0, 6].includes(day.getDay()) ? 8 : 6)
    if (at > now) expected.push(+at / 1000)
  }
  assert.deepEqual(morning.map(cell => +cell.id), expected)
  for (const cell of morning) {
    const at = new Date(+cell.id * 1000)
    const weekday = at.toLocaleString('en-AU', { weekday: 'long' })
    const month = at.toLocaleString('en-AU', { month: 'long' })
    assert.ok(cell.label.endsWith(`${weekday} ${at.getDate()} ${month} ${at.getFullYear()}, ${at.getHours()} am`), cell.label)
    assert.equal(header.children[days.indexOf(cell) % 7].text, weekday.slice(0, 3))
  }
  assert.ok(morning.some(cell => cell.label.startsWith('Tomorrow, ')))
  return { first: header.children[0].text, quick: quick.children }
}
for (let day = 21; day <= 27; day++) {
  for (region of ['AU', 'US', 'EG', 'MV']) {
    const { first } = calendar(new Date(2026, 11, day, 17, 34))
    assert.equal(first, { AU: 'Mon', US: 'Sun', EG: 'Sat', MV: 'Fri' }[region])
  }
}
calendar('2026-01-31T10:43:00+11:00')
calendar('2028-01-31T06:00:00+11:00')
calendar('2026-04-04T06:00:00+11:00')
calendar('2026-12-21T06:00:00+11:00')
assert.match(calendar('2026-10-04T01:30:00+10:00').quick[0].label, /3:30 am$/)
assert.match(calendar('2026-12-25T10:01:00+11:00').quick[1].label, /2:01 pm$/)
const evening = Date.parse('2026-12-25T18:00:00+11:00') / 1000
assert.deepEqual(calendar('2026-12-25T17:00:00+11:00').quick.map(n => n.id), ['1h', '4h', String(evening), 'cancel'])
assert.deepEqual(calendar('2026-12-25T17:00:01+11:00', true).quick.map(n => n.id), ['cancel', '4h', '1h'])

// Timestamp formatting. The instant an RFC 3339 time names, whatever the zone it is written in.
const BASE = Date.parse('2026-12-17T14:05:09Z')
assert.equal(vm.call('epoch', '2026-12-17T14:05:09Z'), BASE / 1000)
assert.equal(vm.call('epoch', '2026-12-18T00:05:09+10:00'), BASE / 1000)
assert.equal(vm.call('epoch', '2026-12-17T08:35:09-05:30'), BASE / 1000)
assert.equal(vm.call('epoch', '2026-12-17T14:05:09.123456789Z'), BASE / 1000)
assert.equal(vm.call('epoch', '2028-02-29T23:59:59Z'), Date.parse('2028-02-29T23:59:59Z') / 1000, 'a leap day')
assert.equal(vm.call('epoch', '1969-12-31T23:59:59Z'), -1, 'before the epoch')
assert.equal(vm.call('epoch', 'yesterday'), null)
assert.equal(vm.call('epoch', '2026-12-17T14:05:09'), null, 'a time with no zone is not an instant')

// The same day as now: the time alone, in this device's own time.
const now = BASE / 1000 + 3600
assert.equal(vm.call('stamp', '2026-12-17T14:05:09Z', now), local(BASE))
// Either side of a local midnight (Melbourne is UTC+11 in December): 12:59 UTC on the 17th is 23:59 local, the 17th.
const justBefore = Date.parse('2026-12-17T12:59:00Z')
const justAfter = Date.parse('2026-12-17T13:01:00Z')
assert.equal(vm.call('stamp', '2026-12-17T12:59:00Z', Date.parse('2026-12-17T12:59:30Z') / 1000), local(justBefore), 'half a minute before midnight is still the same day')
const dated = vm.call('stamp', '2026-12-17T12:59:00Z', Date.parse('2026-12-17T13:30:00Z') / 1000)
assert.equal(dated, '17 Dec\n23:59', 'the day after, it carries its date on a line above')
assert.equal(vm.call('stamp', '2026-12-17T13:01:00Z', justAfter / 1000), local(justAfter), 'the first minute of the next local day shows only the time')
const earlier = Date.parse('2026-12-03T22:30:00Z')
const d = new Date(earlier)
assert.equal(vm.call('stamp', '2026-12-03T22:30:00Z', now), `${String(d.getDate()).padStart(2, '0')} ${SHORT_MONTHS[d.getMonth()]}\n${local(earlier)}`)
assert.equal(vm.call('stamp', 'nonsense', now), null)

// The transcript. Messages carry the service's own times.
const today = new Date(Date.now() - 60_000).toISOString()
const days = new Date(Date.now() - 3 * 86_400_000).toISOString()
vm.call('open')
answer(true, {
  configured: true, thread_id: 'swipe-times', running: false, next: 4,
  messages: [
    { id: 'a', message_id: 'm1', position: 1, from: 'owner', text: 'Older owner message.', at: days },
    { id: 'b', message_id: 'm2', position: 2, from: 'agent', text: 'Agent from three days ago.', at: days },
    { id: 'c', message_id: 'm3', position: 3, from: 'owner', text: 'Owner today.', at: today },
    { id: 'd', message_id: 'm4', position: 4, from: 'agent', text: 'Agent today.', at: today },
    { id: 'e', message_id: 'm5', position: 5, from: 'agent', text: 'No time on this one.' },
  ],
}, 200)
vm.call('sheet')
const sheet = vm.call('sheet')
const state = vm.call('state')
const keyOf = (text) => state.messages.find((m) => m.text === text).key

const transcript = findId(sheet, 'chatTranscript')
assert.ok(transcript, 'the transcript is on the sheet')
assert.equal(transcript.on_pan, true, 'the host is asked to report a sideways drag')
assert.equal(transcript.pan_x, 0, 'at rest nothing is slid')
assert.equal(transcript.pan_ease, false)

const timeOf = (text) => {
  const row = findId(sheet, 'chat.message.' + keyOf(text))
  assert.ok(row, 'row of ' + text)
  return { row, time: findId(row, 'chat.time.' + keyOf(text)) }
}
for (const [text, from] of [['Older owner message.', days], ['Agent from three days ago.', days], ['Owner today.', today], ['Agent today.', today]]) {
  const { row, time } = timeOf(text)
  assert.ok(time, 'every message has a time: ' + text)
  assert.equal(time.text, vm.call('stamp', from, Date.now() / 1000))
  // The time is under the bubble, at the bubble's right end, and the bubble slides off it.
  const stack = row.children[0]
  assert.equal(stack.type, 'zstack')
  assert.equal(stack.children[0], time, 'the time is drawn first, so the bubble covers it')
  const bubble = stack.children[1]
  assert.equal(bubble.pan_move, true, 'the bubble follows the drag')
  // Class rule: nothing here depends on a host reading a per-child alignment the
  // same way. The container holds the time at its trailing edge (both hosts honour
  // a stack's own align), the time has a width of its own, and the node that is
  // actually coloured is never narrower than that width plus the inset.
  assert.equal(stack.align, 'trailing', 'the container, not the child, puts the time at the trailing edge')
  assert.equal(typeof time.width, 'number', 'the time has a fixed width, so it cannot outgrow a bubble')
  const coloured = (function find(n) {
    if (!n || typeof n !== 'object') return null
    if (n.background && n.type === 'vstack') return n
    for (const c of Array.isArray(n.children) ? n.children : []) { const f = find(c); if (f) return f }
    return find(n.content)
  })(bubble)
  assert.ok(coloured, 'the coloured bubble is in the tree: ' + text)
  assert.ok(coloured.min_width >= time.width + time.padding[3], 'the coloured bubble always covers its time: ' + text)
  assert.equal(time.pan_move, undefined, 'the time stays where it is')
  assert.equal(time.pan_move, undefined, 'the time stays where it is')
}
assert.match(timeOf('Owner today.').time.text, /^\d\d:\d\d$/, 'today: the time alone')
assert.match(timeOf('Older owner message.').time.text, /^\d\d [A-Z][a-z]{2}\n\d\d:\d\d$/, 'an earlier day: its date, then the time')
assert.equal(timeOf('No time on this one.').time, null, 'a message with no time has none to show')

// The drag: follows the finger to a limit, springs back when it lifts, and is not kept.
const pan = (value) => { vm.call('act', 'chatTranscript', value); return findId(vm.call('sheet'), 'chatTranscript') }
let node = pan({ dx: 12, phase: 'began' })
assert.equal(node.pan_x, 12)
assert.equal(node.pan_ease, false, 'a finger on the screen is followed at once')
assert.equal(pan({ dx: 40, phase: 'moved' }).pan_x, 40)
assert.equal(pan({ dx: 400, phase: 'moved' }).pan_x, 64, 'no further than the time is wide')
assert.equal(pan({ dx: -30, phase: 'moved' }).pan_x, 0, 'a finger back past where it went down leaves the bubbles at rest')
assert.equal(pan({ dx: 30, phase: 'moved' }).pan_x, 30)
node = pan({ dx: 30, phase: 'ended' })
assert.equal(node.pan_x, 0, 'lifting the finger springs the bubbles back')
assert.equal(node.pan_ease, true, 'and the host eases them')
assert.equal(pan({ dx: 5, phase: 'began' }).pan_ease, false, 'the next touch follows the finger again')
vm.call('act', 'chatTranscript', 'not a drag')
vm.call('act', 'chatTranscript', null)

// Not kept: only the view's memory. Nothing is sent, and a chat that closes mid-drag opens at rest.
const sent = requests.length
pan({ dx: 50, phase: 'moved' })
assert.equal(requests.length, sent, 'a drag sends nothing')
assert.equal(JSON.stringify(vm.call('state')).includes('pan'), false, 'the drag is not part of the chat the app saves')
vm.call('close')
vm.call('open')
answer(true, { configured: true, thread_id: 'swipe-times', running: false, next: 1, messages: [{ id: 'a', message_id: 'm1', position: 1, from: 'owner', text: 'Again.', at: today }] }, 200)
assert.equal(findId(vm.call('sheet'), 'chatTranscript').pan_x, 0, 'a chat reopened after a drag is at rest')

vm.close()
console.log('swipe times: ok')
