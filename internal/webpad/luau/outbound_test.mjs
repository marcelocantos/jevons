// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// Outbound messages on the pad (outbound.luau, docs/design/outbound-messages.md).
// The service writes each message an agent proposed as an outbound_message
// row and each person to verify as an outbound_contact row; the card under
// its topic shows exactly what would be sent and to whom, with Send and
// Don't send, and a way to edit the words or ask for changes. Sending and
// verifying show the host's fingerprint prompt on the service's own words
// for the row and write the host's signature as this device's fact;
// nothing in Luau can send without it. What is sent is drawn as it is, and
// the host is handed the lines that hold every byte of it, to draw on its
// own screen before the fingerprint.

import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'

const source = (name) => readFileSync(new URL(`../../padmod/bundle/${name}.luau`, import.meta.url), 'utf8')
const sha = (text) => createHash('sha256').update(text).digest('hex')

// The service's own tables, as chat.sql declares them.
const chatSQL = readFileSync(new URL('../../service/chat.sql', import.meta.url), 'utf8')
const table = (name) => {
  const found = new RegExp(`CREATE TABLE ${name} \\([^;]*\\);`).exec(chatSQL)
  assert.ok(found, `chat.sql declares ${name}`)
  return found[0]
}
const CHAT_TABLES = ['outbound_message', 'outbound_contact', 'outbound_approvers', 'outbound_result', 'outbound_delivery', 'step_up_device']
const CHAT_DDL = CHAT_TABLES.map(table).join('\n')
// A Mac from before a sent message's delivery was watched.
const OLD_CHAT_DDL = CHAT_TABLES.filter((name) => name !== 'outbound_delivery').map(table).join('\n')

const NOW = 1_800_000_000
const SAFETY = '12345 67890 12345 67890 12345 67890 12345 67890 12345 67890 12345 67890'
const BODY = 'Imogen, the briefing is attached.\nRead section 1 first.'
const DETAIL = JSON.stringify([{ label: 'To', text: 'Imogen' }, { label: 'Signal account', text: 'aci' }, { label: 'Message', block: BODY }])
const PERSON = JSON.stringify([{ label: 'Name', text: 'Imogen' }, { label: 'Where the name is from', text: 'From your Signal contacts' }, { label: 'Signal account', text: 'aci' },
  { label: 'Safety number', text: SAFETY }])
const FOLD = { name: 'Fold', key: 'a96d5a07c8e272d83c2a'.padEnd(64, '0') }
const PIPPA = { name: 'Pippa', key: '0f1e2d3c'.padEnd(64, '9') }
const KEYS = JSON.stringify([{ label: 'Fold', text: 'key a96d 5a07' }, { label: 'Pippa', text: 'key 0f1e 2d3c' }])
const APPROVERS = 'context:outbound/approvers'
const MESSAGE = 'context:outbound/m1abc'
const CONTACT = 'context:outbound/contact-c1abc'

async function boot({ finger = 'sign', state = 'enrolled', readOnly = false, oldMac = false } = {}) {
  const dbs = { device: new DatabaseSync(':memory:'), chat: new DatabaseSync(':memory:') }
  dbs.chat.exec(oldMac ? OLD_CHAT_DDL : CHAT_DDL)
  dbs.chat.prepare("INSERT INTO step_up_device (pk, state, key_name, approvers, enrol_challenge, problem) VALUES (1, ?, 'k', 'Fold', '', '')").run(state)
  const rowsOf = (db, sql, args) => db.prepare(sql).all(...(Array.isArray(args) ? args : [])).map((row) => ({ ...row }))
  const pending = []
  const prompts = []
  const signed = []
  let keyShown = 0
  let requests = 0
  let vm
  const host = (name, args) => {
    if (name === 'after') { if (args[0] === 0) pending.push(args[1]); return 1 }
    if (name === 'cancel') return null
    if (name === 'now') return NOW
    if (name === 'request_id') return `0000-${++requests}`
    if (name === 'event' || name === 'invalidate') return null
    if (name === 'device_schema') {
      for (const ddl of args[0]) dbs.device.exec(String(ddl).replace(/^CREATE TABLE /, 'CREATE TABLE IF NOT EXISTS '))
      return true
    }
    if (name === 'device_exec') {
      if (/pad_state/i.test(args[0])) throw new Error('pad_state is not the bundle\'s to write')
      return dbs.device.prepare(args[0]).run(...(Array.isArray(args[1]) ? args[1] : [])).changes
    }
    if (name === 'device_query') return rowsOf(dbs.device, args[0], args[1])
    if (name === 'chat_query') return rowsOf(dbs.chat, args[0], args[1])
    if (name === 'step_up_key') { vm.invoke(args[0], { public_key: 'PUBLIC' }); return null }
    if (name === 'step_up_show_key') { assert.deepEqual(args, [], 'the bundle hands the host nothing to show'); keyShown += 1; return null }
    if (name === 'step_up_sign') {
      prompts.push(() => {
        // As the hosts do: only a challenge that holds the digest of the detail it was handed.
        const held = /\ndetail=([0-9a-f]{64})\n/.exec(args[0])
        if (!held || held[1] !== sha(args[1])) vm.invoke(args[2], { problem: 'That is not a request this device can approve.', code: 'invalid' })
        else if (finger === 'sign') { signed.push({ challenge: args[0], shown: args[1] }); vm.invoke(args[2], { signature: 'SIGNATURE' }) }
        else vm.invoke(args[2], { cancelled: true })
      })
      return null
    }
    throw new Error('unexpected host.' + name)
  }
  vm = await createVM({
    hostNames: ['after', 'cancel', 'now', 'event', 'invalidate', 'request_id', 'chat_query', 'device_schema', 'device_exec', 'device_query',
      ...(finger === 'none' ? [] : ['step_up_key', 'step_up_sign', 'step_up_show_key'])],
    host,
  })
  vm.load({
    state: source('state'), json: source('json'), clock: source('clock'), facts: source('facts'), decide: source('decide'), stepup: source('stepup'),
    outbound: source('outbound'),
    probe: `
local outbound = require("outbound")
local stepup = require("stepup")
local S = require("state")
S.read_only = ${readOnly ? 'true' : 'false'}
return {
  refresh = function() stepup.refresh() outbound.refresh() return outbound.pending() end,
  card = function(topic) stepup.refresh() outbound.refresh() return outbound.topic(topic) end,
  tap = function(id, value) return outbound.action(id, value) end,
}`,
  }, 'probe')
  for (const fn of pending.splice(0)) vm.invoke(fn)
  const touch = () => { const up = prompts.splice(0); for (const fn of up) fn(); return up.length }
  const person = (over = {}) => {
    const row = { id: 'c1abc', channel: 'signal', name: 'Imogen', given: '', in_contacts: 1, known_as: 'Imogen', number: '+61400000002', number_given: '', safety_number: SAFETY,
      status: 'unverified', problem: '', subject: 'signal;to=aci;key=k;name=n', prompt: `Trust Imogen on Signal with safety number ${SAFETY}`, detail: PERSON,
      can_approve: 1, at: NOW * 1000, topic_id: CONTACT, key_changed: 0, alike: 0, avatar: '', moved_from: '', ...over }
    row.detail_digest = over.detail_digest ?? sha(row.detail)
    dbs.chat.prepare(`INSERT OR REPLACE INTO outbound_contact (id, channel, name, given, in_contacts, known_as, number, number_given, safety_number, status, problem, subject, prompt, detail,
      detail_digest, can_approve, at, topic_id, key_changed, alike, avatar, moved_from) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`).run(row.id, row.channel, row.name, row.given, row.in_contacts, row.known_as,
      row.number, row.number_given, row.safety_number, row.status, row.problem, row.subject, row.prompt, row.detail, row.detail_digest, row.can_approve, row.at, row.topic_id,
      row.key_changed, row.alike, row.avatar, row.moved_from)
  }
  const message = (over = {}) => {
    const row = { id: 'm1abc', rev: 1, channel: 'signal', contact: 'c1abc', to_name: 'Imogen', body: BODY, file_name: '', file_type: '', file_size: 0, file_text: '',
      called: '', teaches: '', moves: 0, note: '', proposer: 'Overseer', subject: 'signal;to=aci;key=k;body=b;file=none', prompt: 'Send Imogen a Signal message of 55 bytes', detail: DETAIL,
      status: 'draft', problem: '', changes: '', edited: 0, sent_by: '', can_approve: 1, at: NOW * 1000, topic_id: MESSAGE, ...over }
    row.detail_digest = over.detail_digest ?? sha(row.detail)
    dbs.chat.prepare(`INSERT OR REPLACE INTO outbound_message (id, rev, channel, contact, to_name, body, file_name, file_type, file_size, file_text, called, teaches, moves, note, proposer, subject, prompt, detail,
      detail_digest, status, problem, changes, edited, sent_by, can_approve, at, topic_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
      .run(row.id, row.rev, row.channel, row.contact, row.to_name, row.body, row.file_name, row.file_type, row.file_size, row.file_text, row.called, row.teaches, row.moves, row.note, row.proposer, row.subject, row.prompt,
        row.detail, row.detail_digest, row.status, row.problem, row.changes, row.edited, row.sent_by, row.can_approve, row.at, row.topic_id)
  }
  const approvers = (over = {}) => {
    const row = { installed: [FOLD], wanted: [FOLD, PIPPA], extra: [], missing: [PIPPA], notice: '', notice_rev: 0, problem: '', pending: '', subject: 'signal-approvers;keys=k',
      prompt: 'Let 2 devices approve Signal messages', detail: KEYS, can_approve: 1, ...over }
    dbs.chat.prepare(`INSERT OR REPLACE INTO outbound_approvers (pk, installed, wanted, extra, missing, notice, notice_rev, problem, pending, subject, prompt, detail, detail_digest, can_approve, topic_id)
      VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`).run(JSON.stringify(row.installed), JSON.stringify(row.wanted), JSON.stringify(row.extra), JSON.stringify(row.missing), row.notice,
      row.notice_rev, row.problem, row.pending, row.subject, row.prompt, row.detail, sha(row.detail), row.can_approve, APPROVERS)
  }
  const answers = () => dbs.device.prepare('SELECT id, rev, decision, text, challenge, signature FROM outbound_answer ORDER BY pk').all().map((r) => ({ ...r }))
  // How the send is getting on, as the service writes it beside the message.
  const delivery = (state, watched = 1) => dbs.chat.prepare(`INSERT INTO outbound_delivery (id, state, watched, at) VALUES ('m1abc', ?, ?, ?)
    ON CONFLICT(id) DO UPDATE SET state = excluded.state, watched = excluded.watched`).run(state, watched, NOW * 1000)
  return { vm, dbs, touch, person, message, approvers, answers, delivery, signed, keyShown: () => keyShown }
}

const walk = (node, fn) => {
  if (Array.isArray(node)) return node.forEach((n) => walk(n, fn))
  if (node && typeof node === 'object') { fn(node); walk(Array.isArray(node.children) ? node.children : node.children && Object.values(node.children), fn) }
}
const all = (tree, type) => { const out = []; walk(tree, (n) => { if (n.type === type) out.push(n) }); return out }
const texts = (tree) => all(tree, 'text').map((n) => n.text)
const titles = (tree) => all(tree, 'button').map((n) => n.title)
const rows = (tree) => all(tree, 'hstack').filter((n) => n.children.some((b) => b.type === 'button')).map((n) => n.children.map((b) => b.title))

let failed = 0
async function check(name, fn) {
  try {
    await fn()
    console.log('ok    ' + name)
  } catch (e) {
    failed += 1
    console.log('FAIL  ' + name)
    console.log(e.stack ?? String(e))
  }
}

await check('a message asked for by a nickname has the person\'s own name, and says what they were called', async () => {
  const h = await boot()
  h.person({ status: 'known' })
  h.message({ called: 'Geo' })
  const said = texts(h.vm.call('card', MESSAGE))
  assert.ok(said.includes('Imogen') && said.includes('Asked for as "Geo".'), said.join('|'))
  h.message()
  assert.ok(!texts(h.vm.call('card', MESSAGE)).some((t) => /Asked for as/.test(t)))
})

await check('what approving teaches about a name is on the card, in red when the name has meant someone else', async () => {
  const h = await boot()
  h.person({ status: 'known' })
  const line = (over) => { h.message(over); return all(h.vm.call('card', MESSAGE), 'text').find((n) => n.id === 'outbound.teaches.m1abc') }
  const moves = '"Geo" has meant Ann Lee. Approving makes it Imogen'
  assert.deepEqual([line({ called: 'Geo', teaches: moves, moves: 1 }).text, line({ called: 'Geo', teaches: moves, moves: 1 }).color], [moves + '.', 'red'])
  // It says the name already, so "Asked for as" is not said beside it.
  assert.ok(!texts(h.vm.call('card', MESSAGE)).some((t) => /Asked for as/.test(t)))
  assert.notEqual(line({ called: 'Geo', teaches: '"Geo" is a new name to Jevons', moves: 0 }).color, 'red')
  assert.equal(line({ called: 'Geo', teaches: moves, moves: 1, status: 'sent' }), undefined, 'a sent one asks nothing')
})

await check('another account under a name the owner approved is said in red, on the message and on the person', async () => {
  const h = await boot()
  h.message()
  for (const [status, topic] of [['known', MESSAGE], ['unverified', CONTACT]]) {
    h.person({ status, moved_from: 'Imogen' })
    const red = all(h.vm.call('card', topic), 'text').filter((n) => n.color === 'red').map((n) => n.text)
    assert.ok(red.some((t) => /^DIFFERENT ACCOUNT\. You approved Imogen before/.test(t)), topic + ': ' + red.join('|'))
    h.person({ status })
    assert.ok(!texts(h.vm.call('card', topic)).some((t) => /DIFFERENT ACCOUNT/.test(t)))
  }
})

await check('the card shows exactly what would be sent and to whom, with Send and Don\'t send side by side', async () => {
  const h = await boot()
  h.person({ status: 'verified' })
  h.message({ note: 'Sent as a file: it is 16 KB.', file_name: 'briefing.md', file_type: 'text/markdown', file_size: 16174, file_text: '# Rotation\n\nDo this first.\n' })
  const card = h.vm.call('card', MESSAGE)
  const said = texts(card)
  assert.ok(said.includes('Imogen'), 'who it is for')
  assert.ok(said.includes(BODY), 'the words whole, line breaks and all')
  assert.ok(said.includes('briefing.md (15.8 KB)'), 'the file by name and size')
  assert.ok(said.includes('# Rotation\n\nDo this first.\n'), 'what the file says')
  assert.ok(said.includes('What the file says, all of it:'))
  assert.equal(all(card, 'scroll').length, 1, 'a long file scrolls inside the card')
  assert.ok(said.some((t) => /this device shows all of it again on its own screen\. That screen is what your fingerprint approves/.test(t)))
  assert.ok(said.includes('Sent as a file: it is 16 KB.'), 'the note to the owner')
  assert.ok(said.some((t) => /Note to you from the agent \(not sent\)/.test(t)), 'the note is marked as not sent')
  // Who asked is the request's word, in a box of its own, marked unchecked.
  assert.ok(said.some((t) => /Asked for by \(the request's word, not checked\)/.test(t)), 'the proposer is marked as unchecked')
  assert.ok(said.includes('Overseer'), 'the proposer as the request gave it')
  assert.ok(said.includes('You verified them with your fingerprint.'))
  // Buttons whose outcomes differ sit side by side, each with a full share of the row.
  assert.deepEqual(rows(card), [['Send with fingerprint', 'Don\'t send'], ['Edit the words', 'Ask for changes']])
  assert.deepEqual(all(card, 'button').filter((b) => b.fingerprint).map((b) => b.title), ['Send with fingerprint'], 'only the send is marked')
  for (const b of all(card, 'button')) assert.equal(b.max_width, 'infinity', `${b.title} takes its share of the row and is not cut off`)
})

await check('one of the owner\'s contacts is sent to from the message\'s own card, with their face, number and any warning', async () => {
  const h = await boot()
  h.person({ status: 'known', name: 'Ann Example', number: 'ends in 417', subject: '', prompt: '', detail: '' })
  h.message({ to_name: 'Ann Example' })
  let card = h.vm.call('card', MESSAGE)
  let said = texts(card)
  assert.ok(said.includes('Ann Example') && said.includes('Number ends in 417') && said.includes('In your Signal contacts.'))
  assert.ok(!said.some((t) => /CHANGED|reads like/.test(t)))
  // No picture: their initials.
  assert.deepEqual(all(card, 'drawing').map((d) => d.ops.map((o) => o.text ?? o.op)), [['circle', 'AE']])
  // A picture is drawn from the row, and a whole number shows only its end.
  h.person({ status: 'known', name: 'Ann Example', avatar: 'SlBFRw==', number: '+61400000417' })
  card = h.vm.call('card', MESSAGE)
  assert.deepEqual(all(card, 'drawing').map((d) => [d.ops[0].op, d.ops[0].data, d.label]), [['image', 'SlBFRw==', 'Picture of Ann Example']])
  assert.ok(texts(card).includes('Number ends in 417') && !JSON.stringify(card).includes('61400000417'))
  // A changed safety number and a namesake are in red on the card, and it can still be sent.
  h.person({ status: 'known', key_changed: 1, alike: 1 })
  card = h.vm.call('card', MESSAGE)
  const red = all(card, 'text').filter((n) => n.color === 'red').map((n) => n.text)
  assert.ok(red.some((t) => /safety number CHANGED/.test(t)) && red.some((t) => /reads like this one/.test(t)))
  assert.ok(texts(card).includes(SAFETY))
  h.vm.call('tap', 'outbound.send.m1abc')
  assert.equal(h.touch(), 1)
  assert.equal(h.answers()[0].decision, 'send')
})

await check('a message to Note to Self is drawn with the line it is sent under, and only its own words are edited', async () => {
  const h = await boot()
  const own = (over = {}) => h.message({ to_name: 'Note to Self', body: 'Green.', detail: JSON.stringify([{ label: 'To', text: 'Note to Self' },
    { label: 'Message', block: '[From an agent, not typed by you: Claude]\nGreen.' }]), ...over })
  h.person({ name: 'Note to Self', status: 'verified' })
  own()
  let said = texts(h.vm.call('card', MESSAGE))
  assert.ok(said.includes('[From an agent, not typed by you: Claude]\nGreen.'), 'what is sent, whole')
  assert.ok(said.includes('Your own Signal account, as it was set up at the Mac.'))
  assert.ok(!said.some((t) => /verified them/.test(t)))
  h.vm.call('tap', 'outbound.edit.m1abc')
  const card = h.vm.call('card', MESSAGE)
  assert.equal(all(card, 'text_field')[0].value, 'Green.', 'the first line is not the owner\'s to edit')
  assert.ok(texts(card).some((t) => /The first line, which says an agent wrote it, is added again/.test(t)))
  h.vm.call('tap', 'outbound.cancel.m1abc')
  // Only a file: the line is still sent.
  own({ body: '', file_name: 'a.md', file_type: 'text/markdown', file_size: 2, file_text: 'x\n', detail: JSON.stringify([{ label: 'Message', block: '[From an agent, not typed by you]' }]) })
  said = texts(h.vm.call('card', MESSAGE))
  assert.ok(said.includes('[From an agent, not typed by you]') && !said.some((t) => /No words/.test(t)))
  // Not ready: what to do is on its card, which asks nobody to be verified.
  h.person({ name: 'Note to Self', status: 'unresolved', problem: 'Run install-self at the Mac.' })
  own({ detail: '', prompt: '', subject: '' })
  said = texts(h.vm.call('card', MESSAGE))
  assert.ok(said.includes('Green.') && said.some((t) => /under a first line that says an agent wrote it/.test(t)))
  const who = h.vm.call('card', CONTACT)
  assert.ok(texts(who).includes('Jevons cannot write to your Note to Self now.') && texts(who).includes('Run install-self at the Mac.'))
  assert.deepEqual(titles(who), ["Don't send it"])
})

await check('Send asks for the fingerprint on the service\'s own words for this message, and writes the signed answer', async () => {
  const h = await boot()
  h.person({ status: 'verified' })
  h.message()
  h.vm.call('card', MESSAGE)
  const before = Date.now()
  h.vm.call('tap', 'outbound.send.m1abc')
  const after = Date.now()
  assert.deepEqual(h.answers(), [], 'nothing is written before the fingerprint')
  assert.equal(h.touch(), 1)
  const [a] = h.answers()
  assert.equal(a.id + ':' + a.rev + ':' + a.decision + ':' + a.signature, 'm1abc:1:send:SIGNATURE')
  const lines = a.challenge.split('\n')
  assert.deepEqual(lines.slice(0, 5), ['jevons-step-up/1', 'action=send-message', 'subject=signal;to=aci;key=k;body=b;file=none',
    'summary=Send Imogen a Signal message of 55 bytes', 'detail=' + sha(DETAIL)])
  assert.match(lines[5], /^nonce=o[0-9A-Za-z]+$/)
  // Ninety seconds on the pad's own clock: as long as a tap lives.
  const expires = Number(/^expires=(\d+)$/.exec(lines[6])[1])
  assert.ok(expires >= before + 89_000 && expires <= after + 91_000, `expires at ${expires}, tap was between ${before} and ${after}`)
  assert.equal(h.signed[0].shown, DETAIL, 'the host is handed the lines the digest is of')
  assert.equal(JSON.parse(h.signed[0].shown)[2].block, BODY, 'and they hold the words themselves, for the host to draw')
  assert.ok(all(h.vm.call('card', MESSAGE), 'progress').some((p) => /Telling the Mac/.test(p.title)))
})

await check('a cancelled fingerprint, a pad that cannot approve and a person not yet verified send nothing', async () => {
  const cancelled = await boot({ finger: 'cancel' })
  cancelled.person({ status: 'verified' })
  cancelled.message()
  cancelled.vm.call('card', MESSAGE)
  cancelled.vm.call('tap', 'outbound.send.m1abc')
  cancelled.touch()
  assert.deepEqual(cancelled.answers(), [])

  const off = await boot({ state: 'off' })
  off.person({ status: 'verified' })
  off.message({ can_approve: 0 })
  const card = off.vm.call('card', MESSAGE)
  assert.ok(!titles(card).includes('Send with fingerprint'), 'no Send on a pad that cannot approve')
  assert.ok(titles(card).includes('Don\'t send'), 'it can still decline')
  assert.ok(texts(card).some((t) => /Sending takes a fingerprint\..*It can be sent from: Fold\./.test(t)))
  off.vm.call('tap', 'outbound.send.m1abc')
  assert.equal(off.touch(), 0)

  const unverified = await boot()
  unverified.person()
  unverified.message({ subject: '', prompt: '', detail: '' })
  const waiting = unverified.vm.call('card', MESSAGE)
  assert.ok(!titles(waiting).includes('Send with fingerprint'))
  assert.ok(texts(waiting).some((t) => /You have not verified them yet/.test(t)))
  unverified.vm.call('tap', 'outbound.send.m1abc')
  assert.equal(unverified.touch(), 0)
  assert.deepEqual(unverified.answers(), [])
})

await check('an edit is written as the owner\'s words for a new draft, and asks for no fingerprint', async () => {
  const h = await boot()
  h.person({ status: 'verified' })
  h.message()
  h.vm.call('card', MESSAGE)
  h.vm.call('tap', 'outbound.edit.m1abc')
  let card = h.vm.call('card', MESSAGE)
  const [field] = all(card, 'text_field')
  assert.equal(field.value, BODY, 'the field starts from the words as they are')
  assert.deepEqual(rows(card), [['Save my edit', 'Cancel']], 'while editing there is nothing to send')
  h.vm.call('tap', 'outbound.send.m1abc')
  assert.equal(h.touch(), 0, 'Send does nothing while the words are being edited')
  h.vm.call('tap', field.id, 'Imogen, see the attached.')
  h.vm.call('tap', 'outbound.save.m1abc')
  assert.equal(h.touch(), 0)
  assert.deepEqual(h.answers().map((a) => [a.rev, a.decision, a.text, a.signature]), [[1, 'edit', 'Imogen, see the attached.', '']])
  // The service makes it revision 2; words typed over revision 1 are gone.
  h.message({ rev: 2, body: 'Imogen, see the attached.', edited: 1, subject: 'signal;to=aci;key=k;body=b2;file=none' })
  card = h.vm.call('card', MESSAGE)
  assert.ok(texts(card).includes('Message, exactly as it is sent (you edited it)'))
  h.vm.call('tap', 'outbound.send.m1abc')
  h.touch()
  const last = h.answers().at(-1)
  assert.equal(last.rev + ':' + last.decision, '2:send')
  assert.match(last.challenge, /subject=signal;to=aci;key=k;body=b2;file=none\n/)
})

await check('asking for changes and Don\'t send write the owner\'s answer and send nothing', async () => {
  const h = await boot()
  h.person({ status: 'verified' })
  h.message()
  h.vm.call('card', MESSAGE)
  h.vm.call('tap', 'outbound.changes.m1abc')
  h.vm.call('tap', 'outbound.save.m1abc')
  assert.deepEqual(h.answers(), [], 'an empty request is not sent')
  h.vm.call('tap', 'outbound.field.m1abc', '  Say which section first. ')
  h.vm.call('tap', 'outbound.save.m1abc')
  assert.deepEqual(h.answers().map((a) => [a.decision, a.text]), [['changes', 'Say which section first.']])
  h.message({ status: 'changes', changes: 'Say which section first.', subject: '', prompt: '', detail: '' })
  const card = h.vm.call('card', MESSAGE)
  assert.ok(texts(card).includes('Say which section first.'))
  assert.ok(!titles(card).includes('Send with fingerprint'), 'nothing to send while a new draft is awaited')
  h.vm.call('tap', 'outbound.dont.m1abc')
  assert.deepEqual(h.answers().map((a) => [a.decision, a.signature]), [['dont', '']])
  assert.equal(h.touch(), 0)
})

await check('a sent message says it is on its way, then that it has not arrived, with a way to put it away', async () => {
  const h = await boot()
  h.person({ status: 'verified' })
  h.message({ status: 'sending', sent_by: 'Fold' })
  h.delivery('sending')
  let card = h.vm.call('card', MESSAGE)
  assert.ok(all(card, 'progress').some((p) => p.title === 'Sending…'))
  // Signal has it: the card waits for their phone, and asks nothing.
  h.message({ status: 'sent', sent_by: 'Fold' })
  h.delivery('sent')
  card = h.vm.call('card', MESSAGE)
  assert.ok(texts(card).includes('Sent by Signal.'))
  assert.deepEqual(all(card, 'progress').map((p) => p.title), ['Sent. Waiting for it to reach their phone…'])
  assert.ok(!texts(card).some((t) => /goes in a few minutes/.test(t)), 'it goes when the message arrives, not by the clock')
  assert.deepEqual(titles(card), [], 'nothing to decide while it is on its way')
  // Ten minutes on, the Mac says it has not arrived: said plainly, with Dismiss.
  h.delivery('late')
  card = h.vm.call('card', MESSAGE)
  assert.ok(texts(card).includes('Sent, not delivered yet.'))
  assert.ok(texts(card).some((t) => /their phone has not received it.*goes by itself when it arrives/.test(t)))
  assert.deepEqual(titles(card), ['Dismiss'])
  assert.deepEqual(all(card, 'progress'), [])
  // A day on, the Mac has stopped asking: said as final, still with Dismiss,
  // and with no promise that the card goes by itself.
  h.delivery('undelivered', 0)
  card = h.vm.call('card', MESSAGE)
  assert.ok(texts(card).includes('Sent, not delivered.'))
  assert.ok(texts(card).some((t) => /did not receive it within a day\. Jevons has stopped checking/.test(t)))
  assert.ok(!texts(card).some((t) => /goes by itself|goes in a few minutes/.test(t)))
  assert.deepEqual(titles(card), ['Dismiss'])
  assert.deepEqual(all(card, 'progress'), [])
  // Dismiss is this device's plain fact: no fingerprint, nothing signed.
  h.vm.call('tap', 'outbound.dismiss.m1abc')
  assert.equal(h.touch(), 0, 'no fingerprint prompt')
  assert.deepEqual(h.answers(), [{ id: 'm1abc', rev: 1, decision: 'dismiss', text: '', challenge: '', signature: '' }])
  card = h.vm.call('card', MESSAGE)
  assert.deepEqual(titles(card), [], 'the button goes once it is tapped')
  assert.ok(all(card, 'progress').some((p) => p.title === 'Putting this away…'))
  // The service takes the row away, when it is delivered or dismissed: no card.
  h.dbs.chat.exec("DELETE FROM outbound_message; UPDATE outbound_delivery SET state = 'delivered', watched = 0")
  assert.equal(h.vm.call('card', MESSAGE), null)

  // A message the Mac cannot ask about says only that it was sent.
  const unwatched = await boot()
  unwatched.person({ status: 'verified' })
  unwatched.message({ status: 'sent', sent_by: 'Fold' })
  unwatched.delivery('sent', 0)
  card = unwatched.vm.call('card', MESSAGE)
  assert.ok(texts(card).some((t) => /It was sent, approved on Fold\. This card goes in a few minutes\./.test(t)))
  assert.deepEqual(all(card, 'progress'), [])
  // Dismiss does nothing to a message that is not sent.
  unwatched.message({ status: 'draft' })
  unwatched.vm.call('card', MESSAGE)
  unwatched.vm.call('tap', 'outbound.dismiss.m1abc')
  assert.deepEqual(unwatched.answers(), [])

  // A Mac from before delivery was watched has no such table at all.
  const old = await boot({ oldMac: true })
  old.person({ status: 'verified' })
  old.message({ status: 'sent', sent_by: 'Fold' })
  card = old.vm.call('card', MESSAGE)
  assert.ok(texts(card).some((t) => /It was sent, approved on Fold\./.test(t)))
})

await check('the card says how it ended: sent, or not sent and why', async () => {
  const h = await boot()
  h.person({ status: 'verified' })
  h.message({ status: 'sent', sent_by: 'Fold' })
  let card = h.vm.call('card', MESSAGE)
  assert.ok(texts(card).includes('Sent by Signal.'))
  assert.ok(texts(card).some((t) => /It was sent, approved on Fold\./.test(t)))
  assert.deepEqual(titles(card), [], 'nothing left to decide')
  h.message({ status: 'failed', problem: 'Nothing was sent. The Mac could not reach Signal. Try again.' })
  card = h.vm.call('card', MESSAGE)
  assert.ok(texts(card).includes('Nothing was sent. The Mac could not reach Signal. Try again.'))
  assert.deepEqual(rows(card)[0], ['Send again with fingerprint', 'Don\'t send'])
  // A draft whose earlier words may have gone says so, beside its Send.
  const before = 'An earlier send of this may or may not have gone, and the Signal sender cannot say. Check Signal before you send this, or they may get both.'
  for (const status of ['draft', 'changes']) {
    h.message({ status, problem: before, changes: status === 'changes' ? 'Shorter.' : '' })
    assert.ok(texts(h.vm.call('card', MESSAGE)).includes(before), status)
  }
  h.message({ status: 'sending' })
  card = h.vm.call('card', MESSAGE)
  assert.ok(all(card, 'progress').some((p) => p.title === 'Sending…'))
  assert.deepEqual(titles(card), [])
  h.dbs.chat.prepare("INSERT INTO outbound_result (id, problem) VALUES ('m1abc', 'This message changed after you answered it. Read it again.')").run()
  h.message()
  assert.ok(texts(h.vm.call('card', MESSAGE)).includes('This message changed after you answered it. Read it again.'))
})

await check('a new person\'s card shows the name, number and safety number, and verifying takes the fingerprint on those words', async () => {
  const h = await boot()
  h.person()
  const card = h.vm.call('card', CONTACT)
  const said = texts(card)
  for (const want of ['Imogen', 'Name, from your Signal contacts', '+61400000002', 'Number, from your Signal contacts', SAFETY]) assert.ok(said.includes(want), want)
  assert.ok(!said.some((t) => /not checked/.test(t)), 'nothing here is only the request\'s word')
  assert.deepEqual(rows(card), [['It matches: verify with fingerprint', 'Not them: don\'t message']])
  assert.deepEqual(all(card, 'button').filter((b) => b.fingerprint).map((b) => b.title), ['It matches: verify with fingerprint'])
  h.vm.call('tap', 'outbound.verify.c1abc')
  assert.equal(h.touch(), 1)
  const [a] = h.answers()
  assert.equal(a.id + ':' + a.decision + ':' + a.signature, 'c1abc:verify:SIGNATURE')
  assert.deepEqual(a.challenge.split('\n').slice(1, 5), ['action=verify-contact', 'subject=signal;to=aci;key=k;name=n',
    `summary=Trust Imogen on Signal with safety number ${SAFETY}`, 'detail=' + sha(PERSON)])
  assert.equal(h.signed[0].shown, PERSON)
  h.vm.call('tap', 'outbound.reject.c1abc')
  assert.deepEqual(h.answers().map((x) => [x.decision, x.signature]), [['reject', '']])
})

await check('what only the request said of a person is labelled as that, not checked', async () => {
  // An account that is not in the owner's contacts, proposed with a name and a number.
  const h = await boot()
  h.person({ name: 'Imogen Example', in_contacts: 0, known_as: '', number: '', number_given: '+61400000002' })
  let said = texts(h.vm.call('card', CONTACT))
  for (const want of ['Name, given by the request, not checked', 'Number, given by the request, not checked', '+61400000002']) assert.ok(said.includes(want), want)
  assert.ok(said.some((t) => /is not in your Signal contacts\. Nothing on the Mac vouches for the name/.test(t)))
  assert.ok(!said.includes('Name, from your Signal contacts') && !said.includes('Number, from your Signal contacts'))
  // In the contacts under a name that cannot stand at a prompt: the request's name, and theirs beside it.
  h.person({ name: 'Imogen Example', in_contacts: 1, known_as: 'Imogen (work)', number: '+61400000002' })
  said = texts(h.vm.call('card', CONTACT))
  for (const want of ['Name, given by the request, not checked', 'In your Signal contacts as', 'Imogen (work)', 'Number, from your Signal contacts']) assert.ok(said.includes(want), want)
  // Known by their contacts' name, with what the request called them beside it.
  h.person({ name: 'Imogen Example', given: 'Mum', known_as: 'Imogen Example' })
  said = texts(h.vm.call('card', CONTACT))
  for (const want of ['Name, from your Signal contacts', 'The request called them', 'Mum']) assert.ok(said.includes(want), want)
})

await check('a person Signal could not name, and one whose safety number changed, say so', async () => {
  const h = await boot()
  h.person({ status: 'unresolved', problem: 'More than one of your Signal contacts is called Imogen. Ask for changes and say which one: their number settles it.', safety_number: '', subject: '', prompt: '', detail: '' })
  let card = h.vm.call('card', CONTACT)
  assert.ok(texts(card).some((t) => /More than one of your Signal contacts is called Imogen/.test(t)))
  assert.deepEqual(titles(card), ['Don\'t message them'], 'nobody to verify, one way forward')
  assert.ok(texts(card).includes('Signal could not tell who Jevons should message.'))
  h.vm.call('tap', 'outbound.verify.c1abc')
  assert.equal(h.touch(), 0)
  h.person({ status: 'changed', problem: 'Imogen\'s Signal safety number changed since you verified them. Compare it with them again before anything is sent.' })
  card = h.vm.call('card', CONTACT)
  assert.ok(texts(card).includes('Someone you verified has a new Signal safety number.'))
  assert.ok(titles(card).includes('It matches: verify with fingerprint'))
  h.message()
  assert.ok(texts(h.vm.call('card', MESSAGE)).some((t) => /safety number changed since you verified them/.test(t)))
  assert.ok(!titles(h.vm.call('card', MESSAGE)).includes('Send with fingerprint'))
})

await check('what is sent is drawn as it is; only words that are not sent are tidied', async () => {
  // The service takes no message with a character that does not show. Were one to reach the
  // card, it is not tidied away here: what is drawn is what is sent.
  const h = await boot()
  h.person({ status: 'verified' })
  const odd = 'Pay \u202Eeno on\u202C now\u200B.\nSecond line.'
  h.message({ body: odd, note: 'ok\u2066', file_name: 'a.md', file_type: 'text/markdown', file_size: 9, file_text: 'x\u200By' })
  const said = texts(h.vm.call('card', MESSAGE))
  assert.ok(said.includes(odd), JSON.stringify(said))
  assert.ok(said.includes('x\u200By'), 'a file\'s words too')
  assert.ok(said.includes('ok'), 'a note is not sent, and cannot pass as the card\'s own')
  // A picture is the host's to draw, from the signed bytes.
  h.message({ body: '', file_name: 'map.png', file_type: 'image/png', file_size: 73, file_text: '' })
  const card = texts(h.vm.call('card', MESSAGE))
  assert.ok(card.includes('No words: only the file below is sent.'))
  assert.ok(card.some((t) => /A picture\. This device draws it on the next screen, before your fingerprint/.test(t)))
})

await check('read-only mode, and a device given no rows, draw nothing of a message or a person', async () => {
  const quiet = await boot({ readOnly: true })
  quiet.person({ status: 'verified' })
  quiet.message()
  quiet.approvers()
  for (const topic of [MESSAGE, CONTACT, APPROVERS]) assert.equal(quiet.vm.call('card', topic) ?? null, null, topic)
  // A device that is not enrolled to approve is given no rows: only the topic's own words show.
  const bare = await boot({ state: 'off' })
  for (const topic of [MESSAGE, CONTACT, APPROVERS]) assert.equal(bare.vm.call('card', topic) ?? null, null, topic)
})

await check('who approves at the Signal sender: a change is said until seen, drift is shown, a device is taken off on a fingerprint and added only with the Mac as well', async () => {
  const h = await boot()
  h.approvers({ notice: 'The devices whose fingerprints approve Signal messages changed at the Signal sender on the Mac. Now: Fold. Before: none.', notice_rev: 1800000 })
  let card = h.vm.call('card', APPROVERS)
  let said = texts(card)
  assert.ok(said.some((t) => /changed at the Signal sender on the Mac\. Now: Fold\. Before: none\./.test(t)), 'the notice')
  for (const want of ['The Signal sender on the Mac takes', 'Jevons has enrolled', 'Fold', 'Pippa', 'key a96d 5a07 c8e2 72d8 3c2a' + ' 0000'.repeat(11),
    'Pippa can approve in Jevons, but not yet Signal messages.']) assert.ok(said.includes(want), want)
  // A device to add: one tap never lets a key in. The card says it is finished at the Mac, gives the one command, and the
  // fingerprint here is said to be for the Mac.
  assert.ok(said.some((t) => /^Adding a device takes two things: your fingerprint here, and you at the Mac/.test(t)), JSON.stringify(said))
  assert.ok(said.includes('~/.local/bin/jevons-standalone outbound install-approvers'), 'the one command, to copy')
  // The new key is compared here, before the fingerprint, with the new device's own screen: the lines drawn then mark it NEW.
  assert.ok(said.some((t) => /^Before your fingerprint here, open this card on the new device and tap Show this device's key\. .*marked NEW.*If any group differs, cancel/.test(t)), JSON.stringify(said))
  assert.deepEqual(titles(card), ['I have seen this', 'Approve this list for the Mac with fingerprint', 'Show this device\'s key'])
  h.vm.call('tap', 'outbound.approvers.seen')
  assert.deepEqual(h.answers().map((a) => [a.id, a.rev, a.decision, a.signature]), [['approvers', 1800000, 'seen', '']])
  assert.equal(h.touch(), 0, 'seeing a notice takes no fingerprint')

  h.vm.call('tap', 'outbound.approvers')
  assert.equal(h.touch(), 1)
  const last = h.answers().at(-1)
  assert.equal(last.id + ':' + last.decision + ':' + last.signature, 'approvers:approvers:SIGNATURE')
  assert.deepEqual(last.challenge.split('\n').slice(1, 5), ['action=signal-approvers', 'subject=signal-approvers;keys=k', 'summary=Let 2 devices approve Signal messages', 'detail=' + sha(KEYS)])
  assert.equal(h.signed[0].shown, KEYS, 'the host draws each device and its key before the fingerprint')

  // Signed, and waiting for the Mac: said plainly, not as a failure.
  h.approvers({ pending: 'Signed on Fold. The Mac has it for the next minute or so: finish in the terminal there, where it asks for Touch ID and shows the new device\'s key.' })
  assert.ok(texts(h.vm.call('card', APPROVERS)).some((t) => /^Signed on Fold\. The Mac has it/.test(t)))
  h.approvers()

  // The key this device holds is shown by the host, in the host's own drawing.
  h.vm.call('tap', 'outbound.approvers.key')
  assert.equal(h.keyShown(), 1)

  // A device removed in Jevons whose key still approves at the sender.
  h.approvers({ installed: [FOLD, PIPPA], wanted: [FOLD], extra: [PIPPA], missing: [], prompt: 'Let 1 device approve Signal messages' })
  card = h.vm.call('card', APPROVERS)
  said = texts(card)
  // Taking a device off is the one change a fingerprint makes alone: no step at the Mac.
  assert.ok(titles(card).includes('Make the sender\'s list this: approve with fingerprint') && !said.some((t) => /install-approvers/.test(t)), JSON.stringify(said))
  assert.ok(said.some((t) => /^Pippa still approves Signal messages at the sender, but no longer in Jevons\. Until the sender's list is changed, that fingerprint key can still send\./.test(t)), JSON.stringify(said))

  // A device that does not approve at the sender cannot change who does.
  h.approvers({ can_approve: 0 })
  card = h.vm.call('card', APPROVERS)
  assert.ok(!titles(card).includes('Make the sender\'s list this: approve with fingerprint'))
  assert.ok(texts(card).some((t) => /takes the fingerprint of a device that already approves there: Fold\./.test(t)))
  h.vm.call('tap', 'outbound.approvers')
  assert.equal(h.touch(), 0)

  // No device approves there yet: the first list goes in at the Mac, each key compared with the one its device shows.
  h.approvers({ installed: [], wanted: [FOLD], missing: [FOLD], subject: '', prompt: '', detail: '', can_approve: 0, problem: '' })
  card = h.vm.call('card', APPROVERS)
  said = texts(card)
  assert.ok(said.includes('No device yet: nothing can be sent or verified.'))
  assert.ok(said.some((t) => /install-approvers/.test(t)), 'the one command, to copy')
  assert.ok(said.some((t) => /Compare each with the key that device itself shows .*not with anything else the Mac prints/.test(t)))
  assert.deepEqual(titles(card), ['Show this device\'s key'])
  h.vm.call('tap', 'outbound.approvers')
  assert.equal(h.touch(), 0, 'there is nothing to sign for a first install')

  // A sender not installed or too old: why comes first, the first step and the key still follow.
  h.approvers({ installed: [], wanted: [FOLD], missing: [FOLD], subject: '', prompt: '', detail: '', can_approve: 0,
    problem: 'The Signal sender on the Mac did not answer: it is probably too old for approved messages. Update it at the Mac.' })
  card = h.vm.call('card', APPROVERS)
  said = texts(card)
  assert.ok(/too old for approved messages/.test(said[1]), 'what is wrong is said first, under the heading')
  assert.ok(said.some((t) => /install-approvers/.test(t)))
  assert.deepEqual(titles(card), ['Show this device\'s key'])

  // Why a change was not taken is said.
  h.approvers({ problem: 'Nothing was changed: the Signal sender would not take that list of devices.' })
  assert.ok(texts(h.vm.call('card', APPROVERS)).includes('Nothing was changed: the Signal sender would not take that list of devices.'))
})

await check('a module cannot send by writing an answer of its own: an answer is only the signature it carries', async () => {
  // The bundle can write any row here; what it cannot do is sign. This holds the card to
  // never writing a send or a verify with no signature (the service refuses one anyway).
  const h = await boot({ finger: 'none' })
  h.person()
  h.message()
  h.vm.call('card', MESSAGE)
  for (const id of ['outbound.send.m1abc', 'outbound.verify.c1abc']) h.vm.call('tap', id)
  assert.deepEqual(h.answers().filter((a) => a.decision === 'send' || a.decision === 'verify'), [])
})

if (failed > 0) {
  console.log(`${failed} failed`)
  process.exit(1)
}
