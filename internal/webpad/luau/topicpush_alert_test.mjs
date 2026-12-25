// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// What the iOS notification extension shows for an alert wake
// (docs/design/wake.md, "Alert wakes"): topicpush.alert on the row the
// service sends. It is run alone (the extension loads only this module),
// so it may require nothing.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'

const topicpush = readFileSync(new URL('../../padmod/bundle/topicpush.luau', import.meta.url), 'utf8')
assert.doesNotMatch(topicpush, /\brequire\s*\(/, 'topicpush.luau requires another module, which the extension does not have')

const vm = await createVM({ hostNames: [], host: () => null })
vm.load({ topicpush }, 'topicpush')
const alert = (row, platform = 'ios') => vm.call('alert', row, platform)

const row = (over = {}) => ({
  id: 'walk', title: 'Sunday walk', badge: 'Sunday', state: 'waiting_on_owner', summary: 'About the walk',
  ask: 'Where shall we start?', ask_hash: 'h1',
  options: [{ label: 'Park', send: 'park' }, { label: 'Beach', send: 'beach' }], ...over,
})

// The same words and buttons as the pad's own post (topicpush.spec).
let spec = alert(row())
assert.equal(spec.id, 'topic:walk')
assert.equal(spec.title, 'Sunday')
assert.equal(spec.body, 'Where shall we start?')
assert.equal(spec.group, 'topics')
assert.equal(spec.level, 'active')
assert.equal(spec.category, 'topic.h1')
assert.deepEqual(spec.actions.map(a => a.title), ['Park', 'Beach'])

// No badge: the title; no ask: the summary.
spec = alert(row({ badge: '', ask: '' }))
assert.equal(spec.title, 'Sunday walk')
assert.equal(spec.body, 'About the walk')

// Questions of its own: no answers of its own on the notification.
spec = alert(row({ asks: [{ id: 'q1' }] }))
assert.equal(spec.actions, undefined)

// A topic that needs something this device may not have: the fallback's
// words, no buttons.
spec = alert(row({ needs: 'camera', fallback: { title: 'Look at the walk', ask: 'Open it on the Mac' } }))
assert.equal(spec.title, 'Sunday')
assert.equal(spec.body, 'Open it on the Mac')
assert.equal(spec.actions, undefined)
spec = alert(row({ badge: '', needs: 'camera', fallback: { title: 'Look at the walk', ask: 'Open it on the Mac' } }))
assert.equal(spec.title, 'Look at the walk')

// A notice: its own id, quiet.
spec = alert({ id: 'notice:disk', title: 'Disk nearly full', summary: '3 GB left', severity: 'critical' })
assert.equal(spec.id, 'notice:disk')
assert.equal(spec.title, 'Disk nearly full')
assert.equal(spec.body, '3 GB left')
assert.equal(spec.level, 'passive')
assert.equal(spec.silent, true)

// A row it cannot read gives nothing, and the extension keeps its fixed line.
assert.equal(alert({}), null)
assert.equal(alert({ id: '' }), null)
console.log('topicpush alert: ok')
