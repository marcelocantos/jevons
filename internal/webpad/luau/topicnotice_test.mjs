// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// A topic alert is the replica's open asks, reconciled as a set.
// Removing host.cancel_notification from topicnotice.luau fails this.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'

const source = name => readFileSync(new URL('../../padmod/bundle/' + name + '.luau', import.meta.url), 'utf8')

const showing = []
const calls = []
let deferred = false
let held = null
let posted = null
let columnRows = null
const api = {
  now: () => 1_000,
  after: () => 1,
  cancel: () => {},
  invalidate: () => {},
  pref: () => null,
  pad_state: () => true,
  set_pref: () => {},
  notifications(cb) {
    calls.push('list')
    if (deferred) {
      held = cb
      return null
    }
    return showing.map(n => ({ ...n }))
  },
  notify(spec, cb) {
    posted = cb
    calls.push(['notify', spec.id, spec.title, spec.body])
    const row = { id: spec.id, title: spec.title, body: spec.body, channel: 'topics' }
    const at = showing.findIndex(n => n.id === spec.id)
    if (at >= 0) showing[at] = row
    else showing.push(row)
  },
  cancel_notification(id) {
    calls.push(['cancel', id])
    const at = showing.findIndex(n => n.id === id)
    if (at >= 0) showing.splice(at, 1)
  },
  chat_query(sql) {
    if (sql.includes('FROM topic')) return columnRows
    return null
  },
}

const vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
vm.load({
  json: source('json'),
  clock: source('clock'),
  held: source('held'),
  facts: source('facts'),
  alerted: source('alerted'),
  exchange: source('exchange'),
  state: source('state'),
  system: source('system'),
  topicpush: source('topicpush'),
  topicnotice: source('topicnotice'),
  probe: `
local notice = require("topicnotice")
local system = require("system")
local S = require("state")
system.init({ platform = "android", application_id = "com.canticode.jevons", capabilities = { notifications = true } })
S.capabilities = { notifications = true }
S.app_cli = "jevons"
S.lifecycle = "background"
S.status = { state = "ready" }
return {
  sync = function(topics, changed, front)
    notice.sync(topics, changed == true, front == true)
  end,
  shown = function()
    notice.shown()
  end,
}
`,
}, 'probe')

function reset() {
  showing.splice(0)
  calls.splice(0)
  deferred = false
  held = null
  posted = null
  columnRows = null
}
const ask = (over = {}) => ({
  id: 'walk', title: 'Sunday walk', badge: 'Sunday', state: 'waiting_on_owner',
  ask: 'Where shall we start?', ask_hash: 'h1', ...over,
})
const notifies = () => calls.filter(c => Array.isArray(c) && c[0] === 'notify')
const cancels = () => calls.filter(c => Array.isArray(c) && c[0] === 'cancel').map(c => c[1])

reset()
vm.call('sync', [ask()], true, false)
assert.deepEqual(notifies(), [['notify', 'topic:walk', 'Sunday', 'Where shall we start?']])
assert.deepEqual(cancels(), [])

calls.splice(0)
vm.call('sync', [ask()], false, true)
assert.deepEqual(notifies(), [], 'an unchanged alert is not posted again, in front or not')
vm.call('shown')
assert.deepEqual(cancels(), [], 'coming to the front does not take an open ask down')

calls.splice(0)
vm.call('sync', [ask({ answered: true })], false, false)
assert.ok(cancels().includes('topic:walk'), 'answering cancels topic:walk')
assert.equal(showing.find(n => n.id === 'topic:walk'), undefined)

calls.splice(0)
vm.call('sync', [ask({ ask: 'Where tomorrow?' })], true, false)
assert.equal(notifies().length, 1, 'a new ask posts again')
assert.equal(notifies()[0][3], 'Where tomorrow?')
assert.equal(notifies()[0][1], 'topic:walk')

calls.splice(0)
vm.call('sync', [], false, false)
assert.ok(cancels().includes('topic:walk'), 'leaving the served list cancels')

reset()
vm.call('sync', [ask({ ask_hash: '' })], true, false)
assert.deepEqual(notifies(), [], 'an empty ask_hash is not an ask')

reset()
vm.call('sync', [ask({ answered: false, answered_hash: 'h1' })], true, false)
assert.deepEqual(notifies(), [], 'answered_hash matching ask_hash is answered')

reset()
vm.call('sync', [ask({ answered: true, answered_hash: 'old', ask_hash: 'h2' })], true, false)
assert.equal(notifies().length, 1, 'a new ask_hash is open even when the boolean still says answered')

calls.splice(0)
vm.call('sync', [ask({ answered: true, answered_hash: 'old', ask_hash: 'h2', snoozed_until: 9e12 })], false, false)
assert.ok(cancels().includes('topic:walk'), 'a future snoozed_until cancels')

reset()
vm.call('sync', [ask({ snoozed_until: 1 })], true, false)
assert.equal(notifies().length, 1, 'a snooze that has already passed is open')

reset()
showing.push({ id: 'topic:old', title: 'Old', body: 'Still here', channel: 'topics' })
vm.call('sync', [ask({ id: 'fresh', ask_hash: 'hf' })], true, false)
assert.ok(cancels().includes('topic:old'), 'a reconcile cancels a topic the replica does not want')
assert.deepEqual(notifies(), [['notify', 'topic:fresh', 'Sunday', 'Where shall we start?']])

reset()
columnRows = [{ id: 'walk', ask_hash: 'h1', answered_hash: 'h1', snoozed_until: 0 }]
vm.call('sync', [ask({ answered: false })], true, false)
assert.deepEqual(notifies(), [], 'the topic table answered_hash wins over the boolean')

reset()
columnRows = [{ id: 'walk', ask_hash: 'h1', answered_hash: '', snoozed_until: 9e12 }]
vm.call('sync', [ask()], true, false)
assert.deepEqual(notifies(), [], 'a topic-table snoozed_until in the future is snoozed')

reset()
deferred = true
vm.call('sync', [ask({ id: 'later' })], true, false)
assert.deepEqual(notifies(), [], 'a nil shade list does not post before the callback')
assert.ok(held, 'the host was given the reconcile callback')
vm.invoke(held, [])
assert.deepEqual(notifies(), [['notify', 'topic:later', 'Sunday', 'Where shall we start?']], 'the callback posts the open ask')

// A slow notification-list callback must not bring back an answered ask.
reset()
deferred = true
vm.call('sync', [ask()], true, false)
const beforeAnswer = held
vm.call('sync', [ask({ answered: true })], true, false)
vm.invoke(held, [])
vm.invoke(beforeAnswer, [])
assert.deepEqual(notifies(), [], 'an older shade read cannot resurrect the ask')

reset()
vm.call('sync', [ask()], true, false)
const delayed = showing.pop()
assert.ok(delayed && posted)
vm.call('sync', [ask({ answered: true })], true, false)
showing.push(delayed)
vm.invoke(posted, { ok: true })
assert.deepEqual(showing, [], 'a post completed after the answer is taken down')

// Expanding or collapsing a card is view state. One waiting question posts once.
reset()
vm.call('sync', [ask()], true, false)
assert.equal(notifies().length, 1, 'the waiting question posts once')
const once = notifies().length
vm.call('sync', [ask({ shared_open: true })], false, false) // the card is open
vm.call('sync', [ask({ shared_open: false })], false, false) // collapsed
vm.call('sync', [ask()], false, true) // a scroll, still in front
vm.call('sync', [ask({ id: 'other', ask_hash: 'hx', state: 'in_progress' }), ask({ shared_open: false })], true, false)
vm.call('shown')
assert.equal(notifies().length, once, `expand, collapse, scroll and switching topics posted ${notifies().length}, want ${once}`)
// A reload of the bundle reads the same replica. The shade already has the one alert.
const kept = showing.map(n => ({ ...n }))
calls.splice(0)
vm.call('sync', [ask()], true, false)
assert.deepEqual(notifies(), [], 'reloading the same waiting question does not post again')
assert.deepEqual(showing.map(n => n.id), kept.map(n => n.id))

// The service's cards that wait for the owner alert too: an approval raised
// on 2026-12-25 reached the Fold and lit nothing. Which cards do is one
// table, held by this and by the closed-app wake (wake_cards_test.go).
const cards = JSON.parse(readFileSync(new URL('../../service/testdata/card-alerts.json', import.meta.url), 'utf8')).cards
assert.ok(cards.length > 0)
const card = c => ({
  id: c.id, title: 'Approval needed', badge: 'Approve?', state: 'in_progress', ephemeral: true,
  purpose: c.purpose, severity: c.severity, summary: 'Your fingerprint is asked for.',
  ask_hash: 'c1', answered_hash: '',
})
for (const c of cards) {
  reset()
  vm.call('sync', [card(c)], true, false)
  assert.deepEqual(notifies().map(n => n[1]), c.alerts ? ['topic:' + c.id] : [], c.name)
}

const approval = card(cards[0])
reset()
vm.call('sync', [approval], true, false)
assert.deepEqual(notifies(), [['notify', 'topic:' + approval.id, 'Approve?', 'Your fingerprint is asked for.']])
calls.splice(0)
vm.call('sync', [approval], false, true)
assert.deepEqual(notifies(), [], 'a card already said is not said again')
vm.call('sync', [], true, false)
assert.ok(cancels().includes('topic:' + approval.id), 'a settled card leaves the shade')

reset()
vm.call('sync', [{ ...approval, snoozed_until: 9e12 }], true, false)
assert.deepEqual(notifies(), [], 'a card put away is not said')

reset()
vm.call('sync', [card({ id: 'context:private/p1', purpose: 'entry', severity: '' })].map(c => ({ ...c, badge: 'Private input', title: 'Private request', summary: undefined })), true, false)
assert.deepEqual(notifies(), [['notify', 'topic:context:private/p1', 'Private input', 'Private request']], 'a card with no words still says what it is')

vm.close()
console.log('Topic alerts track the replica: post, replace, answer, snooze, and a missed cancel')
