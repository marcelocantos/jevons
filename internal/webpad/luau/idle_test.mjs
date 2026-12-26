// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// An idle pad does nothing (2026-12-19). Every callback into the bundle
// costs the host a whole view() and a comparison of the tree it gives,
// about 90 ms on the Fold, whatever the callback did. The chat read its
// replica every second whether or not it had changed: two callbacks a
// second, in front and behind the lock screen, all night, and under load
// a view ran past the pad's time limit and was cut off. A read follows a
// change (on_chat) or the app coming forward; a timer runs only while
// something on the sheet moves with the clock.
//
// Counted on a virtual clock, so no machine's speed can blur it: how many
// callbacks a minute of nothing costs, in front and behind; then that a
// change still shows at once, and a reply being written still grows each
// second without being told.

import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'
import { conversationReplica } from './replica.mjs'

// Updates a minute an idle pad may cost the host (each callback and each
// on_chat is one view and one comparison): in front, the usage meter's
// redraw every 30 s (its pace marker and ages move with the clock) and the
// service's plan-usage refresh changing the replica every 30 s (a minute on
// the Fold's emulator, 19 Dec: 4 on_chat, 11 callbacks, before reads were
// answered in the handler that asks). Behind, only the replica's changes:
// nobody sees the meter, and its redraw ran all night (22 Dec). A
// one-second poll spends 120.
const IDLE_PER_MINUTE = { front: 4, behind: 2 }
// The service changes the replica every 30 s for something other than the
// conversation (internal/service/planusage.go, planUsageRefresh).
const OTHER_CHANGE_EVERY = 30

const dir = new URL('../../padmod/bundle/', import.meta.url)
const modules = {}
for (const f of readdirSync(dir)) if (f.endsWith('.luau')) modules[f.slice(0, -5)] = readFileSync(new URL(f, dir), 'utf8')

const message = (i, extra = {}) => ({ id: 'i' + i, message_id: 'm' + i, position: i, from: i % 2 ? 'agent' : 'owner', text: `Message ${i}.`, ...extra })
const messages = []
for (let i = 0; i < 22; i++) messages.push(message(i))
const page = (list, extra = {}) => ({ configured: true, edits: true, thread_id: 'idle', title: 'Jevons', messages: list, next: list.at(-1).position, running: false, ...extra })
const replica = conversationReplica(page(messages))

let clock = 1000
let id = 0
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
    case 'request_id': return 'r' + ++id
    case 'pad_state': return true
    case 'chat_info': return { state: 'live' }
    case 'chat_query': return replica.owns(args[0]) ? replica.query(args[0], args[1]) : []
    case 'after': timers.push({ id: ++id, at: clock + Math.max(0, Number(args[0]) || 0), fn: args[1], origin: new Error().stack }); return id
    case 'cancel': { const i = timers.findIndex((t) => t.id === args[0]); if (i >= 0) timers.splice(i, 1); return null }
    default: return null
  }
}
const vm = await createVM({ hostNames: HostNames, host })
vm.load(modules, 'jevons')

// Time passes as on the host: each timer that falls due runs, and every
// 30 s the replica says it changed, each followed by the view, as
// PadSession.update does. Returns how many updates that cost the host.
let otherChange = clock + OTHER_CHANGE_EVERY
function wait(seconds) {
  const until = clock + seconds
  let n = 0
  for (;;) {
    timers.sort((a, b) => a.at - b.at || a.id - b.id)
    const t = timers[0]
    const next = Math.min(t ? t.at : Infinity, otherChange)
    if (next > until) break
    clock = Math.max(clock, next)
    if (t && t.at === next) {
      timers.shift()
      vm.invoke(t.fn)
    } else {
      otherChange += OTHER_CHANGE_EVERY
      vm.call('on_chat', { state: 'live' })
    }
    vm.call('view')
    if (++n > 10000) throw new Error('the timers never settled')
  }
  clock = until
  return n
}
const shown = () => JSON.stringify(vm.call('view'))

vm.call('init', { pad_id: 'idle', platform: 'android', capabilities: { chat_replica: true } })
vm.call('on_status', { state: 'connected' })
vm.call('on_lifecycle', 'active')
wait(5)
assert.match(shown(), /Message 21\./, 'the conversation is shown')

// A minute of nothing, in front.
wait(60)
const front = wait(60)
assert.ok(front <= IDLE_PER_MINUTE.front, `an idle pad in front cost ${front} updates in a minute (at most ${IDLE_PER_MINUTE.front})`)

// A change shows at once: the replica says so, and the thread is read.
messages.push(message(22, { text: 'A reply that landed.' }), message(23, { from: 'other', text: 'A worker report.' }))
replica.set(page(messages))
vm.call('on_chat', { state: 'live' })
wait(0.1)
assert.match(shown(), /A reply that landed\./, 'a change in the replica shows without waiting for a poll')

// A reply being written shows as it grows: each change is told, and no
// clock reads the thread between them.
const live = message(24, { from: 'agent', live: true, text: 'Writing' })
replica.set(page([...messages, live], { running: true }))
vm.call('on_chat', { state: 'live' })
wait(0.1)
for (let i = 0; i < 5; i++) {
  live.text += ` step ${i}.`
  replica.set(page([...messages, live], { running: true }))
  vm.call('on_chat', { state: 'live' })
  assert.match(shown(), new RegExp(`step ${i}\\.`), `the reply being written shows step ${i} as soon as it is told`)
  const during = wait(10)
  // (At most the 30 s change elsewhere and the timer that falls with it.)
  assert.ok(during <= 2, `ten seconds of a reply under way cost ${during} updates with nothing new`)
}
// It finishes; the pad goes quiet again.
live.live = false
messages.push(live)
replica.set(page(messages))
vm.call('on_chat', { state: 'live' })
wait(5)
wait(60)
const after = wait(60)
assert.ok(after <= IDLE_PER_MINUTE.front, `after a reply the idle pad cost ${after} updates in a minute (at most ${IDLE_PER_MINUTE.front})`)

// Behind: the screen locked, the app in the background.
vm.call('on_lifecycle', 'background')
wait(60)
const behind = wait(60)
assert.ok(behind <= IDLE_PER_MINUTE.behind, `an idle pad behind cost ${behind} updates in a minute (at most ${IDLE_PER_MINUTE.behind})`)

// What arrived while behind is there when the app comes forward.
messages.push(message(25, { text: 'Landed while the screen was off.' }))
replica.set(page(messages))
vm.call('on_chat', { state: 'live' })
wait(0.1)
vm.call('on_lifecycle', 'active')
wait(0.1)
assert.match(shown(), /Landed while the screen was off\./, 'what landed while behind shows on coming forward')
// In front again, the meter keeps time again.
wait(60)
assert.equal(wait(60), front, 'back in front, an idle minute costs what it did before')

vm.close()
console.log(`idle: ok, updates a minute: front ${front}, after a reply ${after}, behind ${behind}`)
