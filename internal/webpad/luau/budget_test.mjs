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
  on_status: [7_009, 941_321], // the conversation is read
  on_action: [1_260, 59_177], // a keystroke
  view: [141_922, 638_175], // the heading, and what is active read for its icon
  callback: [10_691, 258_404], // a change told, or a timer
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

let timer = 0
let clock = 1_000
const timers = []
const HostNames = ['request', 'after', 'cancel', 'invalidate', 'event', 'pref', 'set_pref', 'now', 'log', 'connection',
  'retry', 'screen', 'measure_text', 'set_pad_token', 'open', 'can_open', 'journal', 'set_journal', 'permission',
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
    case 'chat_query': return replica.owns(args[0]) ? replica.query(args[0], args[1]) : []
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

counted('init', () => vm.call('init', { pad_id: 'budget', platform: 'android', capabilities: { chat_replica: true } }))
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
