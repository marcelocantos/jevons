// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// Every handler stays cheap enough for the pad's time limit on a long
// conversation (🎯T1460). The pad stops a call into Luau after 250 ms
// (vm.cpp), and a phone runs Luau several times slower than a desktop.
// Nothing here is timed. Each call's work is counted: calls, loop back
// edges, the element count of a table builtin whose call reaches its
// wrapper, and bytes requested.
// measure() seeds math.random, takes the collector off the clock and
// collects before each call, and this file freezes the wall clock, so
// the counts do not move with load. They are not a wall-clock measurement
// and are not comparable across Luau builds, word sizes, locales or
// timezones. Work that grows with the conversation must grow with what
// changed instead, and that is counted too: what an idle poll decodes,
// and how many replies a view builds again.
import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'
import { conversationReplica } from './replica.mjs'

// Measured cost of the busiest call of each handler, [steps, bytes].
// Spread, ten back-to-back runs and three beside eight busy cores: 0 steps, 0 bytes.
const MEASURED = {
  init: [60, 1_169],
  on_status: [7_075, 941_321], // the conversation is read, and what Open on Mac says of each command
  on_action: [1_358, 59_177], // a keystroke; measured again (2026-12-25, 1,352 to 1,358): every event is asked whether it is a topic's Drawing button (drawings.action, one match of the id), none of it per message, and the earlier additions below had used all but three steps of the margin over 1,291; +4 steps (2026-12-25, 1,348 to 1,352 measured): every event is asked whether it is the open_url card's Open or Don't open (openlink.action, two compares of the id), none of it per message; +27 steps (2026-12-24, 1,311 to 1,338 measured): every event notes which field has the cursor and asks viewstate.sync, which returns at once here (no device database; onscreen_test.mjs measures it with one)
  view: [142_626, 713_447], // +61 steps (2026-12-26, 142,565 to 142,626 measured; the 23 between 142,542 and 142,565 were earlier changes inside the margin): the place kept at the transcript's end for the next message's divider, always in the tree so that opening a card moves nothing; the same 61 at 200 messages as at 400; +32 steps (2026-12-25, 142,510 to 142,542 measured; the 48 between 142,462 and 142,510 were earlier changes inside the margin): each owner bubble is looked at for a "[[" (one plain string.find, 32 bubbles), since a link to a place the owner put in a message is drawn as a link (linkmenu.luau, Insert into message); +75 steps (2026-12-25, 142,387 to 142,462 measured): the open topic list's slot over the bar and the chat (always in the tree, as the card's is), none of it per message; +70 steps (2026-12-24, 142,317 to 142,387 measured): a reply's row is looked at for the cards it names (replycard.go); +70 steps (2026-12-24, 142,247 to 142,317 measured): quote blocks: each owner bubble is looked at for a ">" (one string.find, 32 bubbles), and a reply's leading quotes and first paragraph are a list; +64,720 bytes (2026-12-24, 648,727 to 713,447 measured) in the first view only (the second is 592,130 and each after falls): it appears once jevons.luau requires the outbound module beside the settings one, and is not per message; +111 steps (2026-12-24, 142,114 to 142,225 measured): each owner bubble's delivery label from the rows, the newest turn's "In thread", and the heading's sync line (🎯T1540); the newest message's row told to the host (end_row: 8 steps), the scroll-to-bottom button's slot (always in the tree: 85 steps), the heading, what is active read for its icon, a fence closed only by as many backticks, and the car button drawn for the first time (about 6,100 bytes once; icons.keep hands it back after); +15 steps (2026-12-23, 142,121 to 142,136 measured): the service's times are heard by source, replacing what each held
  callback: [10_993, 257_672], // Reads and indexes command rows with the terminal read, and reads and schedules the current presence leases with the topic read.
  present_callback: [3_840, 594_651], // Fresh topic source with 25 topics, 100 terminal blocks and one outstanding part, on the 400-message conversation.
  present_view: [11_289, 209_268], // The same populated replica, with the final topic's chip brought to the front.
}
// Room above that measurement. 64 steps is below one step per message, so a
// loop that adds a step for every message fails. 4,096 bytes is below the
// bytes one extra copy of the keystroke's per-message work would allocate
// (about 50 bytes a message across 400 messages). A handler that has
// honestly grown gets a new measurement here.
const STEP_MARGIN = 64
const BYTE_MARGIN = 4096
const BUDGETS = Object.fromEntries(Object.entries(MEASURED).map(
  ([name, [steps, bytes]]) => [name, [steps + STEP_MARGIN, bytes + BYTE_MARGIN]]))
// What an idle poll may decode in Luau, in bytes: the page's own fields,
// never its messages.
const IDLE_DECODE_BYTES = 1024
// Long enough that a per-message regression shows in one keystroke.
// At 100 messages a keystroke was 660 steps and the old cap of 1,400
// let a step per message through (762).
const MESSAGES = 400
const STREAMED = 30
const TOPICS = 25
// table.find over this many elements, six times, must finish under the
// 250 ms limit and still cost more steps than a view is allowed.
const SCAN = 100_000

const dir = new URL('../../padmod/bundle/', import.meta.url)
const modules = {}
for (const f of readdirSync(dir)) if (f.endsWith('.luau')) modules[f.slice(0, -5)] = readFileSync(new URL(f, dir), 'utf8')
// The shipped entry, with the work it does counted.
modules.budget = `
math.randomseed(1)
local clock = require("clock")
-- host.now() starts at 1000 and steps by 1. Wall time is this fixed
-- instant plus that, so a formatted time does not depend on when the
-- process started. measure() seeds math.random again, before load.
local NOW = 1700000000
local BOOTED = 1000
function clock.wall()
	return NOW + math.max(0, clock.uptime() - BOOTED)
end
local json = require("json")
local markdown = require("markdown")
local counts = { decoded = 0, replies = 0 }
local decode, view = json.decode, markdown.view
json.decode = function(text, ...)
	counts.decoded += if type(text) == "string" then #text else 0
	return decode(text, ...)
end
markdown.view = function(...)
	counts.replies += 1
	return view(...)
end
local app = table.clone(require("jevons"))
-- The next read is stopped part way, as the pad stops a handler at its
-- time limit.
function app.stop_next_read()
	local turn = require("turn")
	local dispatch = turn.dispatch
	turn.dispatch = function(ev, ...)
		if type(ev) == "table" and ev.type == "thread_read" then
			turn.dispatch = dispatch
			error("module exceeded its execution time limit")
		end
		return dispatch(ev, ...)
	end
end
function app.counts()
	local c = table.clone(counts)
	counts.decoded, counts.replies = 0, 0
	return c
end
-- Filled with one value, then scanned for a value that is not there, so
-- every element is visited. find has no fastcall, so the wrapper adds
-- that length.
function app.scan(n)
	local t = table.create(n, 0)
	for _ = 1, 6 do
		table.find(t, -1)
	end
	return n
end
return app`

// A reply as the Overseer writes one: a bold answer, sections with
// bullets, a table, code and links.
function reply(i) {
  let s = `**Answer ${i}: the fix is in and the gate is green.**\n\nSee [chat.luau](/x/chat.luau:2234) and https://example.invalid/pull/${i}.\n\n`
  for (let h = 0; h < 4; h++) {
    s += `## Point ${h}: a conclusion\n\nA line with \`code\`, *emphasis* and a path /tmp/x/y.go:12.\n\n`
    for (let b = 0; b < 5; b++) s += `- Bullet ${b} about job ${1000 + b} and commit \`abc${b}\`, https://example.invalid/${i}/${b}\n  - detail ${b}\n`
    s += `\n| a | b | c |\n|---|---|---|\n| 1 | 2 | 3 |\n\n\`\`\`\ncode 1\ncode 2\n\`\`\`\n\n`
  }
  return s
}
const messages = []
for (let i = 0; i < MESSAGES; i++) {
  messages.push(i % 2
    ? { id: 'i' + i, message_id: 'a' + i, position: i, from: 'agent', text: reply(i) }
    : { id: 'i' + i, message_id: 'q' + i, position: i, from: 'owner', text: `Owner message ${i}, an ordinary question.` })
}
const page = (extra) => ({ configured: true, edits: true, thread_id: 'budget', title: 'Jevons', messages: extra ? [...messages, extra] : messages, next: MESSAGES - 1 + (extra ? 1 : 0), running: !!extra })
const replica = conversationReplica(page())
let populated = false

let timer = 0
let clock = 1_000
const timers = []
const HostNames = ['request', 'after', 'cancel', 'invalidate', 'event', 'pref', 'set_pref', 'now', 'log', 'connection',
  'retry', 'screen', 'measure_text', 'pair', 'unpair', 'open', 'can_open', 'journal', 'set_journal', 'permission',
  'capture_keys', 'field', 'watch', 'chat_info', 'request_id', 'chat_query', 'pad_state']
const host = (name, args) => {
  switch (name) {
    case 'now': return clock
    case 'screen': return { width: 900, height: 1000, safe: { top: 24, leading: 0, bottom: 20, trailing: 0 } }
    case 'connection': return { url: 'https://example.invalid', failed: false, has_token: true, has_pad_token: true }
    case 'measure_text': { const size = (args[1] && args[1].size) || 16; return { width: String(args[0]).length * size * 0.55, height: size * 1.2 } }
    case 'request_id': return 'r' + ++timer
    case 'pad_state': return true
    case 'chat_info': return { state: 'live' }
    case 'chat_query': return populated || replica.owns(args[0]) ? replica.query(args[0], args[1]) : []
    case 'after': timers.push({ id: ++timer, delay: args[0], fn: args[1] }); return timer
    case 'cancel': { const i = timers.findIndex((t) => t.id === args[0]); if (i >= 0) timers.splice(i, 1); return null }
    default: return null
  }
}

const vm = await createVM({ hostNames: HostNames, host })
vm.measure(true)
vm.load(modules, 'budget')

// What each call cost, by handler. (Timing calls instead failed gates on a
// loaded machine with nothing wrong, 76 ms against 25 on 2026-12-18 at load
// 100: starved or slowed cores stretch CPU time as well as wall time.)
const took = {}
function counted(name, fn) {
  const before = vm.work()
  const result = fn()
  const after = vm.work()
  ;(took[name] ??= []).push({ steps: after.steps - before.steps, allocated: after.allocated - before.allocated })
  return result
}
// Runs what is due as the host would: each callback, then the view.
function tick() {
  clock += 1
  const due = timers.splice(0, timers.length)
  for (const t of due) {
    counted('callback', () => vm.invoke(t.fn))
    counted('view', () => vm.call('view'))
  }
}

counted('init', () => vm.call('init', { pad_id: 'budget', platform: 'android', capabilities: { chat_replica: true, end_row: true } }))
counted('on_status', () => vm.call('on_status', { state: 'connected' }))
counted('view', () => vm.call('view'))
for (let i = 0; i < 4; i++) tick()
const opened = JSON.stringify(vm.call('view'))
assert.match(opened, new RegExp(`Answer ${MESSAGES - 1}:`), 'the newest reply is shown')
vm.call('counts')

// The replica changed, and the app is told (ChatSync.chatChanged, SceneModel): the handler, then the view.
function told() {
  counted('callback', () => vm.call('on_chat', { state: 'live' }))
  counted('view', () => vm.call('view'))
}

// Idle: the replica changes and nothing of the conversation did. No message is read again.
for (let i = 0; i < 10; i++) told()
let c = vm.call('counts')
assert.ok(c.decoded <= 10 * IDLE_DECODE_BYTES, `ten changes elsewhere decoded ${c.decoded} bytes in Luau`)
assert.equal(c.replies, 0, 'an unchanged reply is not built again')

// A reply being written: each change brings only it, and each view builds only it again.
let live = 'Working on it.'
for (let i = 0; i < STREAMED; i++) {
  live += `\n\n## Step ${i}\nStill writing step ${i}, with \`code\` and a [link](https://example.invalid/${i}).`
  replica.set(page({ id: 'live', message_id: 'live', position: MESSAGES, from: 'agent', live: true, text: live }))
  told()
  c = vm.call('counts')
  assert.ok(c.decoded <= IDLE_DECODE_BYTES * 2, `a change with one reply growing decoded ${c.decoded} bytes in Luau`)
  assert.ok(c.replies <= 2 * 2, `a change with one reply growing built ${c.replies} replies again`)
}
assert.match(JSON.stringify(vm.call('view')), /Step \d+/, 'the reply being written is shown as it grows')

// A handler the pad stops part way loses nothing: the rows are asked again
// (the pad reports the stop, app.on_module_failure), with no later change to
// prompt it.
vm.call('stop_next_read')
live += '\n\n## After the stop\nResumed.'
replica.set(page({ id: 'live', message_id: 'live', position: MESSAGES, from: 'agent', live: true, text: live }))
let stopped = false
try { vm.call('on_chat', { state: 'live' }) } catch (e) { stopped = /time limit/.test(String(e)) }
assert.ok(stopped, 'a read was stopped part way')
vm.call('on_module_failure', { module: 'chat', message: 'module exceeded its execution time limit' })
for (let i = 0; i < 3; i++) tick()
assert.match(JSON.stringify(vm.call('view')), /After the stop/, 'what the stopped handler was reading is shown')
vm.call('counts')

// Typing: a keystroke builds no reply again.
for (const ch of 'typing a draft') {
  counted('on_action', () => vm.call('on_action', 'chat.draft', ch))
  counted('view', () => vm.call('view'))
}
c = vm.call('counts')
assert.equal(c.replies, 0, 'a keystroke builds no reply again')

// A second measurement uses the same conversation with the full topic
// reader active, a fresh Mac lease, and commands spread across the board.
// Only the last card has work left. It must visibly move ahead of the
// completed cards for this measurement to count.
const service = (name) => readFileSync(new URL('../../service/' + name, import.meta.url), 'utf8')
const schema = service('chat.sql')
for (const table of ['topic_identity', 'topic', 'topic_source', 'topic_selected', 'topic_choice', 'terminal_block', 'terminal_command']) {
  replica.db.exec(schema.match(new RegExp(`CREATE TABLE ${table} \\([\\s\\S]*?\\);\\n`))[0])
}
replica.db.exec(service('presence.sql'))
const desk = JSON.parse(service('testdata/presence-arrival.json')).find(({ name }) => name === 'at the desk')
const sample = desk.tables.topic.find(({ id }) => id === 'try-cmd')
const insert = (table, row) => {
  const cols = Object.keys(row)
  replica.db.prepare(`INSERT INTO ${table} (${cols.join(',')}) VALUES (${cols.map(() => '?').join(',')})`).run(...Object.values(row))
}
insert('topic_source', desk.tables.topic_source[0])
insert('topic_selected', { pk: 1, topic_id: '', at: 0, device_id: '', cleared_by: '', how: '' })
insert('presence', { context: 'mac', state: 'present', since: 1_700_000_000_000, source: 'mac_input', confidence: 0.9, expires: 1_700_000_180_000 })
for (let i = 1; i <= TOPICS; ++i) {
  const id = 'command-' + i
  insert('topic_identity', { id })
  insert('topic', { ...sample, id, ord: i, title: 'Command ' + i, badge: 'Command ' + i })
  for (let n = 1; n <= 4; ++n) {
    const hash = id + '-' + n
    const done = i < TOPICS || n < 4 ? 1 : 0
    insert('terminal_block', { topic_id: id, part: '', n, text: 'echo hi', hash, run: 1, done })
    insert('terminal_command', { topic_id: id, part: '', n, hash, done })
  }
}
populated = true
counted('present_callback', () => vm.call('on_chat', { state: 'live' }))
const presentView = JSON.stringify(counted('present_view', () => vm.call('view')))
assert.match(presentView, /topics\.pick\.command-25"/)
assert.ok(presentView.indexOf('topics.pick.command-25"') < presentView.indexOf('topics.pick.command-1"'))

const lines = []
for (const [name, [steps, bytes]] of Object.entries(BUDGETS)) {
  const list = took[name]
  assert.ok(list?.length, `${name} was never measured`)
  const most = { steps: Math.max(...list.map((x) => x.steps)), allocated: Math.max(...list.map((x) => x.allocated)) }
  lines.push(`${name} n=${list.length} steps=${most.steps} allocated=${most.allocated}`)
  // A count that reads nothing would pass every budget.
  assert.ok(most.steps > 0 && most.allocated > 0, `${name}: nothing was counted`)
  assert.ok(most.steps <= steps, `${name} ran ${most.steps} steps, over its budget of ${steps}`)
  assert.ok(most.allocated <= bytes, `${name} allocated ${most.allocated} bytes, over its budget of ${bytes}`)
}
// A scan that neither calls nor allocates used to cost two steps, so it
// passed every budget. This one is larger than the view is allowed.
const scanBefore = vm.work()
assert.equal(vm.call('scan', SCAN), SCAN, 'the scan runs to the end')
const scanSteps = vm.work().steps - scanBefore.steps
assert.ok(scanSteps >= 6 * SCAN, `six scans of ${SCAN} elements cost ${scanSteps} steps`)
assert.ok(scanSteps > BUDGETS.view[0], `six scans of ${SCAN} elements (${scanSteps} steps) did not pass the view budget of ${BUDGETS.view[0]}`)
lines.push(`scan steps=${scanSteps}`)
vm.close()
console.log(`budget: ok, ${MESSAGES} messages, ${STREAMED} streamed; ${lines.join('; ')}`)
