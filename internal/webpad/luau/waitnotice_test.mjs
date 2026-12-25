// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// A condition that waits for the owner reaches the shade once it has waited
// a short while and the owner is away; it goes when the condition goes, when the owner
// opens the app, and while the topic is snoozed (waitnotice.luau, 22 Dec 2026: an update that
// needed one grant sat for hours behind a card nobody opened).

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'
import { follower } from './wallclock.mjs'
const follow = follower()

const source = name => readFileSync(new URL('../../padmod/bundle/' + name + '.luau', import.meta.url), 'utf8')

let up = 100
let snooze = 0
let nextTimer = 1
let timers = new Map()
const calls = []
let refuse = false
const api = {
  now: () => follow(up),
  after(delay, fn) {
    const id = nextTimer++
    timers.set(id, { delay, fn })
    return id
  },
  cancel(id) { timers.delete(id) },
  invalidate() {},
  notify(spec, cb) {
    calls.push(['notify', spec])
    if (refuse) vm.invoke(cb, { error: 'denied' })
  },
  cancel_notification(id) { calls.push(['cancel', id]) },
  chat_query(sql) {
    if (sql.includes('FROM topic WHERE action')) return [{ snoozed_until: snooze }]
    return []
  },
}
const vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
vm.load({
  clock: source('clock'),
  held: source('held'),
  state: source('state'),
  waitnotice: source('waitnotice'),
  probe: `
local w = require("waitnotice")
local S = require("state")
S.capabilities = { notifications = true }
S.lifecycle = "background"
return {
  sync = function(want) w.sync("update", want) end,
  seen = function() w.seen() end,
  opened = function() w.opened("update") end,
  lifecycle = function(state) S.lifecycle = state end,
  wall_ms = function() return require("clock").wall_ms() end,
  grace = function() return w.GRACE end,
  is_wait = function(id) return w.is_wait(id) end,
}
`,
}, 'probe')

const want = (key = 'grant') => ({ key, title: 'Jevons can’t update yet', body: 'Allow it.', snooze: 'pad:update' })
const notifies = () => calls.filter(c => c[0] === 'notify')
const cancels = () => calls.filter(c => c[0] === 'cancel').map(c => c[1])
// Time passes: the clocks move and the due timer runs.
function pass(seconds) {
  up += seconds
  const due = [...timers.entries()].sort((a, b) => a[1].delay - b[1].delay)[0]
  assert.ok(due, 'a timer is pending')
  timers.delete(due[0])
  vm.invoke(due[1].fn)
}

const grace = vm.call('grace')
assert.ok(grace > 0 && grace <= 60, 'a short while')

// Nothing at once: a state that clears in seconds says nothing.
vm.call('sync', want())
assert.deepEqual(notifies(), [])
pass(grace)
assert.equal(notifies().length, 1, 'posted after the wait')
const spec = notifies()[0][1]
assert.equal(spec.id, 'wait:update')
assert.equal(spec.level, 'active')
assert.equal(spec.channel.importance, 'high', 'a notification that can be heard')
assert.ok(vm.call('is_wait', spec.id))

// Every later view does not post again.
vm.call('sync', want())
vm.call('sync', want())
assert.equal(notifies().length, 1)

// The condition clears: the notification goes with it.
vm.call('sync', null)
assert.deepEqual(cancels(), ['wait:update'])
assert.equal(timers.size, 0)

// A different ask restarts the wait, and replaces rather than adds.
calls.length = 0
vm.call('sync', want('grant'))
pass(grace)
vm.call('sync', want('confirm'))
assert.deepEqual(cancels(), ['wait:update'])
pass(grace)
assert.equal(notifies().length, 2)
vm.call('sync', null)

// The owner in the app sees the card: nothing is said, and it is said once they leave.
calls.length = 0
vm.call('lifecycle', 'active')
vm.call('sync', want())
pass(grace)
assert.deepEqual(notifies(), [])
pass(30)
assert.deepEqual(notifies(), [], 'still in the app')
vm.call('lifecycle', 'background')
pass(30)
assert.equal(notifies().length, 1, 'the owner left with the update still waiting')

// Opening the app takes it down; it is not said again until the wait has run out again.
vm.call('lifecycle', 'active')
vm.call('seen')
assert.deepEqual(cancels(), ['wait:update'])
vm.call('lifecycle', 'background')
pass(10)
assert.equal(notifies().length, 1, 'not at once')
pass(20)
assert.equal(notifies().length, 2, 'but not forgotten')

// Opening the notification itself.
vm.call('opened')
assert.equal(cancels().at(-1), 'wait:update')
vm.call('sync', null)

// A snooze silences it until the snooze ends.
calls.length = 0
snooze = vm.call('wall_ms') + 600_000
vm.call('sync', want())
pass(grace)
assert.deepEqual(notifies(), [], 'snoozed')
assert.ok(timers.size === 1, 'it looks again')
pass(600)
assert.equal(notifies().length, 1, 'the snooze ended')
vm.call('sync', null)
snooze = 0

// A refused post (notifications off) is tried again later, not given up on.
calls.length = 0
refuse = true
vm.call('sync', want())
pass(grace)
assert.equal(notifies().length, 1)
refuse = false
pass(300)
assert.equal(notifies().length, 2)
vm.call('sync', null)
console.log('ok')
