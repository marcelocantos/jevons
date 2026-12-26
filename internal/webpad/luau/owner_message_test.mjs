// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// The rows themselves (compose.luau), against the service's own schema for
// where a message landed: a draft is one row a conversation, sending is one
// statement that spends one revision of it, and what became of a message is
// what the service wrote. No request, no acknowledgement and no timer.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'
const source = name => readFileSync(new URL('../../padmod/bundle/' + name + '.luau', import.meta.url), 'utf8')

const device = new DatabaseSync(':memory:')
const chat = new DatabaseSync(':memory:')
chat.exec(readFileSync(new URL('../../service/chat.sql', import.meta.url), 'utf8'))
const rows = (db, sql, args) => db.prepare(sql).all(...(Array.isArray(args) ? args : [])).map(r => ({ ...r }))
const timers = [], calls = []
let fail = false
const api = {
  now: () => 1000,
  after: (delay, fn) => timers.push({ delay, fn }),
  event: (...args) => { calls.push(args) },
  invalidate: () => {},
  pad_state: (...args) => { calls.push(args); return true },
  chat_query: (sql, args) => rows(chat, sql, args),
  device_schema: statements => { for (const s of statements) device.exec(s.replace(/^CREATE TABLE /, 'CREATE TABLE IF NOT EXISTS ')); return true },
  // fail: the statement is made, and the host then fails to say so.
  device_exec: (sql, args) => { const n = device.prepare(sql).run(...(Array.isArray(args) ? args : [])).changes; if (fail) throw new Error('cut off'); return n },
  device_query: (sql, args) => rows(device, sql, args),
}
const modules = { clock: source('clock'), json: source('json'), facts: source('facts'), exchange: source('exchange'), compose: source('compose'), state: 'return { can = function() return false end }' }
const vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
vm.load(modules, 'compose')
for (const t of timers.splice(0)) vm.invoke(t.fn)

// The draft: one row a conversation; a write must move it on.
const draft = thread => { const d = vm.call('draft', thread); return [d.rev, d.sent, d.text] }
assert.deepEqual(draft('a'), [0, false, ''])
assert.equal(vm.call('keep', 'a', 1, { text: 'for a' }), true)
assert.equal(vm.call('keep', 'b', 1, { text: 'for b' }), true)
assert.equal(vm.call('keep', 'a', 1, { text: 'an older writer' }), false, 'an older revision does not overwrite')
assert.deepEqual([draft('a'), draft('b')], [[1, false, 'for a'], [1, false, 'for b']])

// A send is written whatever the draft's state (🎯T1540). It names the revision
// it is only when that revision is there and no other message names it.
assert.equal(vm.call('send', 'm0', 'b', 2, 'not for b', false), true, 'that revision is not there: written, naming none')
assert.equal(vm.call('send', 'm1', 'a', 1, 'for a', true), true)
assert.equal(vm.call('send', 'm2', 'a', 1, 'for a again', true), true, 'that revision is sent: written, naming none')
assert.deepEqual(rows(device, 'SELECT id, thread_id, text, spoken, draft_rev FROM owner_message'),
  [{ id: 'm0', thread_id: 'b', text: 'not for b', spoken: 0, draft_rev: null }, { id: 'm1', thread_id: 'a', text: 'for a', spoken: 1, draft_rev: 1 },
    { id: 'm2', thread_id: 'a', text: 'for a again', spoken: 1, draft_rev: null }])
device.prepare("DELETE FROM owner_message WHERE id IN ('m0', 'm2')").run()
device.prepare("UPDATE owner_message SET pk = 1 WHERE id = 'm1'").run()
assert.deepEqual([draft('a'), draft('b')], [[1, true, 'for a'], [1, false, 'for b']], 'only that draft is spent')

// A newer draft is untouched by an older send, whatever its words.
assert.equal(vm.call('keep', 'a', 2, { text: 'for a' }), true)
assert.deepEqual(draft('a'), [2, false, 'for a'])

// The host fails after the write: the row is asked for, not the host's answer.
fail = true
assert.equal(vm.call('send', 'm3', 'a', 2, 'for a', false), true)
fail = false

// What became of each is the service's row.
const sent = () => vm.call('sent', 'a').map(m => [m.id, m.message_id, m.refused, m.problem])
assert.equal(vm.call('load', 'a'), true)
assert.deepEqual(sent(), [['m1', '', '', ''], ['m3', '', '', '']])
chat.prepare("INSERT INTO landing (pk, owner_message, trying_since, problem) VALUES (1, 'm1', 5, 'T3 has not taken it yet; trying again.')").run()
assert.equal(vm.call('refresh'), true)
assert.equal(vm.call('refresh'), false, 'nothing new')
assert.equal(sent()[0][3], 'T3 has not taken it yet; trying again.')
assert.equal(vm.call('on_its_way').id, 'm1')
chat.prepare("UPDATE landing SET t3_message_id = 't3-1', landed_at = 2000, trying_since = 0, problem = '' WHERE pk = 1").run()
chat.prepare("INSERT INTO landing (pk, owner_message, refused) VALUES (2, 'm3', 'above this caller''s access')").run()
vm.call('refresh')
assert.deepEqual(sent(), [['m1', 't3-1', '', ''], ['m3', '', "above this caller's access", '']])
assert.equal(vm.call('on_its_way'), null)

// A refused message goes again as another that takes its place, once.
assert.equal(vm.call('resend', 'm4', 'a', 'for a', false, 'm3'), true)
assert.equal(vm.call('resend', 'm5', 'a', 'for a', false, 'm3'), false)
vm.call('load', 'a')
assert.deepEqual(vm.call('sent', 'a').map(m => [m.id, m.replaced]), [['m1', false], ['m3', true], ['m4', false]])

// An answer to a card names the card: with no topic there is no answer, and no row.
const before = rows(device, 'SELECT id FROM owner_message').length
for (const topic of [{}, { id: '' }, { option: 'Done' }]) {
  assert.equal(vm.call('answer', 'bare', 'a', topic, 'Done'), false, 'an option reply without its topic is not written')
}
assert.equal(rows(device, 'SELECT id FROM owner_message').length, before)
assert.equal(vm.call('answer', 'named', 'a', { id: 'dimmer', ask_hash: 'd1', option: 'Done' }, 'Done'), true)
assert.deepEqual(rows(device, "SELECT topic_id, ask_hash, option FROM owner_message WHERE id='named'"), [{ topic_id: 'dimmer', ask_hash: 'd1', option: 'Done' }])

// A message written with a card selected is about it, and a send again is about the same card.
assert.equal(vm.call('keep', 'c', 1, { text: 'about a card' }), true)
assert.equal(vm.call('send', 'ab1', 'c', 1, 'about a card', false, { id: 'dimmer', name: 'Mac dimmer' }), true)
assert.equal(vm.call('resend', 'ab2', 'c', 'about a card', false, 'ab1'), true)
assert.deepEqual(rows(device, "SELECT id, about, about_name FROM owner_message WHERE id IN ('ab1','ab2') ORDER BY pk"),
  [{ id: 'ab1', about: 'dimmer', about_name: 'Mac dimmer' }, { id: 'ab2', about: 'dimmer', about_name: 'Mac dimmer' }])
assert.deepEqual(rows(device, "SELECT about, about_name FROM owner_message WHERE id = 'm1'"), [{ about: '', about_name: '' }], 'no card, none recorded')

// Whether the device's speaker was on is kept on the row as the words are written (the
// service tells the agent when it was off): 1, 0, or NULL when it was not known. A send
// again is as the speaker is now; an answer carries it too.
assert.equal(vm.call('keep', 'd', 1, { text: 'speaker on' }), true)
assert.equal(vm.call('send', 'sp1', 'd', 1, 'speaker on', false, null, true), true)
assert.equal(vm.call('keep', 'd', 2, { text: 'speaker off' }), true)
assert.equal(vm.call('send', 'sp2', 'd', 2, 'speaker off', true, null, false), true)
assert.equal(vm.call('keep', 'd', 3, { text: 'not known' }), true)
assert.equal(vm.call('send', 'sp3', 'd', 3, 'not known', false), true)
assert.equal(vm.call('resend', 'sp4', 'd', 'speaker off', true, 'sp2', true), true)
assert.equal(vm.call('answer', 'sp5', 'd', { id: 'dimmer', ask_hash: 'd1', option: 'Done' }, 'Done', false), true)
assert.equal(vm.call('answer', 'sp6', 'd', { id: 'dimmer', ask_hash: 'd2', option: 'Done' }, 'Done'), true)
assert.deepEqual(rows(device, "SELECT id, speaker FROM owner_message WHERE id LIKE 'sp%' ORDER BY pk").map(r => [r.id, r.speaker]),
  [['sp1', 1], ['sp2', 0], ['sp3', null], ['sp4', 1], ['sp5', 0], ['sp6', null]])

// The words of a device that was wiped are the service's (owner_words): shown with this
// device's own by when they were written, its own row first, and a refused one goes again
// with its pictures and its card, though this device never had its row.
const holds = chat.prepare(`INSERT INTO owner_words (pk, id, device_id, thread_id, text, spoken, written_at, pictures, about, about_name, replaced, t3_message_id, landed_at, refused, problem)
  VALUES (?, ?, 'gone', 'e', ?, 0, ?, ?, 'dimmer', 'Mac dimmer', 0, '', 0, ?, ?)`)
assert.equal(vm.call('load', 'e'), true)
assert.equal(vm.call('keep', 'e', 1, { text: 'mine' }), true)
assert.equal(vm.call('send', 'own', 'e', 1, 'mine', false), true)
const at = rows(device, "SELECT written_at FROM owner_message WHERE id='own'")[0].written_at
holds.run(1, 'h1', 'waiting', at - 2, '', '', 'T3 has not taken it yet; trying again.')
holds.run(2, 'h2', 'refused', at - 1, 'aa\nbb', 'no', '')
holds.run(3, 'own', 'the service copy', at, '', '', '')
assert.equal(vm.call('refresh'), true)
assert.equal(vm.call('refresh'), false, 'nothing new')
const held = vm.call('sent', 'e')
assert.deepEqual(held.map(m => [m.id, m.text, m.elsewhere ?? false]), [['h1', 'waiting', true], ['h2', 'refused', true], ['own', 'mine', false]])
assert.equal(vm.call('on_its_way').id, 'own', 'only its own are this device\'s to wait for')
assert.equal(vm.call('resend', 'h3', 'e', 'refused', false, 'h2', null, held[1]), true)
assert.deepEqual(rows(device, "SELECT pictures, about, about_name, resends FROM owner_message WHERE id='h3'"), [{ pictures: 'aa\nbb', about: 'dimmer', about_name: 'Mac dimmer', resends: 'h2' }])
vm.call('load', 'e')
assert.deepEqual(vm.call('sent', 'e').filter(m => m.replaced).map(m => m.id), ['h2'])
// An older service has no such table.
chat.exec('DROP TABLE owner_words')
assert.equal(vm.call('refresh'), true)
assert.deepEqual(vm.call('sent', 'e').map(m => m.id), ['own', 'h3'])

assert.deepEqual(timers, [], 'nothing waits on a timer')
assert.ok(calls.every(c => String(c[0]).startsWith('client.')), 'and nothing is asked for')
vm.close()

// An app without the device database keeps nothing, and says so to its caller.
const old = { ...api }
delete old.device_schema; delete old.device_exec; delete old.device_query
const vm2 = await createVM({ hostNames: Object.keys(old), host: (name, args) => old[name](...args) })
vm2.load(modules, 'compose')
assert.equal(vm2.call('keep', 'a', 1, { text: 'words' }), false)
assert.notEqual(vm2.call('send', 'm9', 'a', 1, 'words', false), true)
vm2.close()
console.log('Owner messages as rows: one draft a conversation, one statement to send, settled from landing passed')
