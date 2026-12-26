// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// Step-up on the pad (stepup.luau, docs/design/step-up.md). The service
// writes each approval that waits as a step_up row; the card under its
// topic shows what is asked, in the requester's own words, with Approve with
// fingerprint and Refuse. Approving shows the host's fingerprint prompt and
// writes the host's signature as this device's fact; nothing in Luau can
// approve without it. A device that cannot approve says why and can still
// refuse.

import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'

const source = (name) => readFileSync(new URL(`../../padmod/bundle/${name}.luau`, import.meta.url), 'utf8')

const CHAT_DDL = `CREATE TABLE step_up (pk INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, action TEXT NOT NULL, summary TEXT NOT NULL, detail TEXT NOT NULL,
  challenge TEXT NOT NULL, expires INTEGER NOT NULL, status TEXT NOT NULL, decided_by TEXT NOT NULL DEFAULT '', can_approve INTEGER NOT NULL DEFAULT 0,
  at INTEGER NOT NULL, topic_id TEXT NOT NULL DEFAULT '');
CREATE TABLE step_up_device (pk INTEGER PRIMARY KEY, state TEXT NOT NULL, key_name TEXT NOT NULL DEFAULT '', approvers TEXT NOT NULL DEFAULT '',
  enrol_challenge TEXT NOT NULL DEFAULT '', problem TEXT NOT NULL DEFAULT '');
CREATE TABLE step_up_result (pk INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, problem TEXT NOT NULL);
CREATE TABLE step_up_warning (pk INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, subject TEXT NOT NULL, prompt TEXT NOT NULL, cannot TEXT NOT NULL DEFAULT '');`

const NOW = 1_800_000_000
const sha = (text) => createHash('sha256').update(text).digest('hex')
// A challenge as the service writes it: what is asked, and the digest of the detail's text.
const challengeOf = ({ action = 'publish', summary, detail, id, expires }) =>
  `jevons-step-up/1\naction=${action}\nsubject=repo=app;head=abc\nsummary=${summary}\ndetail=${sha(detail)}\nnonce=${id}\nexpires=${expires}\n`
const DETAIL = JSON.stringify([{ label: 'README.md:3', text: 'Project Nightjar' }])
const TOPIC = 'context:stepup/c1'

const ASKED = 'ASKEDBYTHEMAC0123456789AB'

async function boot({ tables = true, finger = 'sign', state = 'enrolled', key = { public_key: 'PUBLIC' }, asked = ASKED, problem = '', approvers = 'Fold, Pippa' } = {}) {
  const dbs = { device: new DatabaseSync(':memory:'), chat: new DatabaseSync(':memory:') }
  if (tables) {
    dbs.chat.exec(CHAT_DDL)
    dbs.chat.prepare("INSERT INTO step_up_device (pk, state, key_name, approvers, enrol_challenge, problem) VALUES (1, ?, 'k', ?, ?, ?)").run(state, approvers, asked, problem)
  }
  const rowsOf = (db, sql, args) => db.prepare(sql).all(...(Array.isArray(args) ? args : [])).map((row) => ({ ...row }))
  const pending = []
  const prompts = []
  const signed = []
  const shown = []
  let keys = 0
  let requests = 0
  const madeFor = []
  const handed = []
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
      // As the hosts do: the host's own table is not a bundle's to write.
      if (/pad_state/i.test(args[0])) throw new Error('pad_state is not the bundle\'s to write')
      return dbs.device.prepare(args[0]).run(...(Array.isArray(args[1]) ? args[1] : [])).changes
    }
    if (name === 'device_query') return rowsOf(dbs.device, args[0], args[1])
    if (name === 'chat_query') return rowsOf(dbs.chat, args[0], args[1])
    // host.step_up_key(cb): the host makes the key for what the service asked and
    // tells the service itself. The bundle hears only the public key.
    if (name === 'step_up_key') {
      // host.step_up_key(cb): as the hosts do, what the key is made for is the host's own
      // reading of the Mac's row. The bundle hands it nothing but the callback.
      keys += 1
      handed.push(args.length)
      madeFor.push(dbs.chat.prepare('SELECT enrol_challenge FROM step_up_device WHERE pk = 1').get().enrol_challenge)
      vm.invoke(args[0], typeof key === 'function' ? key(keys) : key)
      return null
    }
    if (name === 'step_up_sign') {
      prompts.push(() => {
        // host.step_up_sign(challenge, detail, cb). As the hosts do, it signs only a
        // challenge that holds the digest of the detail it was handed.
        const held = /\ndetail=([0-9a-f]{64})\n/.exec(args[0])
        if (!held || held[1] !== sha(args[1])) vm.invoke(args[2], { problem: 'That is not a request this device can approve.', code: 'invalid' })
        else if (finger === 'sign') { signed.push(args[0]); shown.push(args[1]); vm.invoke(args[2], { signature: 'SIGNATURE' }) }
        else if (finger === 'cancel') vm.invoke(args[2], { cancelled: true })
        else if (finger === 'rekeyed') vm.invoke(args[2], { problem: "This device's fingerprints changed, so it made a new key.", code: 'rekeyed' })
        else vm.invoke(args[2], { problem: 'Too many attempts. Try again later.', code: 'lockout' })
      })
      return null
    }
    throw new Error('unexpected host.' + name)
  }
  vm = await createVM({
    hostNames: ['after', 'cancel', 'now', 'event', 'invalidate', 'request_id', 'chat_query', 'device_schema', 'device_exec', 'device_query',
      ...(finger === 'none' ? [] : ['step_up_key', 'step_up_sign'])],
    host,
  })
  vm.load({
    state: source('state'), json: source('json'), clock: source('clock'), facts: source('facts'), decide: source('decide'), stepup: source('stepup'),
    probe: `
local stepup = require("stepup")
return {
  refresh = function() stepup.refresh() return stepup.pending() end,
  card = function(topic) stepup.refresh() return stepup.topic(topic) end,
  tap = function(id) return stepup.action(id) end,
  cannot = function() return stepup.cannot() end,
  settings = function() stepup.refresh() return stepup.settings_row() end,
  challenge = function(...) return stepup.challenge(...) end,
  parse = function(text) return stepup.parse(text) end,
  none = function() return { text = stepup.NO_DETAIL, digest = stepup.NO_DETAIL_DIGEST } end,
}`,
  }, 'probe')
  for (const fn of pending.splice(0)) vm.invoke(fn)
  const touch = () => { const up = prompts.splice(0); for (const fn of up) fn(); return up.length }
  const ask = (over = {}) => {
    const row = { id: 'c1', action: 'publish', summary: 'Publish app at abc1234: 1 sensitive-term match',
      detail: DETAIL, expires: Date.now() + 479_000,
      status: 'pending', can_approve: 1, at: NOW * 1000, topic_id: TOPIC, ...over }
    // The challenge says what the row says, unless a test gives it another.
    row.challenge = over.challenge ?? challengeOf(row)
    dbs.chat.prepare(`INSERT INTO step_up (id, action, summary, detail, challenge, expires, status, can_approve, at, topic_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
      .run(row.id, row.action, row.summary, row.detail, row.challenge, row.expires, row.status, row.can_approve, row.at, row.topic_id)
  }
  // A warning still up, as the service tells this device to dismiss it.
  const warn = ({ id = 'W1abc', subject = `warning=${id};key=${'00ff'.repeat(16)};kind=enrolled`,
    prompt = 'Dismiss the warning that Fold can now approve with key 00ff00ff00ff00ff', cannot = '' } = {}) =>
    dbs.chat.prepare('INSERT INTO step_up_warning (id, subject, prompt, cannot) VALUES (?, ?, ?, ?)').run(id, subject, prompt, cannot)
  const dismissals = () => dbs.device.prepare("SELECT id, decision, signature, challenge FROM step_up_answer WHERE decision = 'seen' ORDER BY pk").all().map((r) => ({ ...r }))
  const answers = () => dbs.device.prepare('SELECT id, decision, signature FROM step_up_answer ORDER BY pk').all().map((r) => ({ ...r }))
  const challenge = (id = 'c1') => dbs.chat.prepare('SELECT challenge FROM step_up WHERE id = ?').get(id).challenge
  const tables_ = () => dbs.device.prepare("SELECT name FROM sqlite_master WHERE type = 'table'").all().map((r) => r.name)
  return { vm, dbs, touch, ask, warn, dismissals, answers, signed, shown, challenge, madeFor, handed, deviceTables: tables_, keys: () => keys }
}

const walk = (node, fn) => {
  if (Array.isArray(node)) return node.forEach((n) => walk(n, fn))
  if (node && typeof node === 'object') { fn(node); walk(Array.isArray(node.children) ? node.children : node.children && Object.values(node.children), fn) }
}
const buttons = (tree) => { const out = []; walk(tree, (n) => { if (n.type === 'button') out.push(n) }); return out }
const texts = (tree) => { const out = []; walk(tree, (n) => { if (n.type === 'text') out.push(n.text) }); return out }
const progress = (tree) => { const out = []; walk(tree, (n) => { if (n.type === 'progress') out.push(n.title) }); return out }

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

await check('an older service has no approvals, and a device it does not list makes no key', async () => {
  const old = await boot({ tables: false })
  assert.equal(old.vm.call('refresh'), 0)
  assert.equal(old.vm.call('card', TOPIC), null)
  assert.equal(old.keys(), 0)
  const off = await boot({ state: 'off' })
  off.vm.call('refresh')
  assert.equal(off.keys(), 0, 'no key is made on a device that is not one that approves')
})

await check('a device the Mac holds no key of has the host make one for what the Mac asked, once for each asking; the bundle writes no key', async () => {
  const h = await boot({ state: 'waiting' })
  h.vm.call('refresh')
  h.vm.call('refresh')
  assert.deepEqual(h.madeFor, [ASKED], 'the host is asked once, for the Mac\'s challenge')
  assert.deepEqual(h.handed, [1], 'the bundle hands the host its callback and no words to make the key for')
  assert.match(h.vm.call('cannot'), /has not reached the Mac yet/)
  // The key is the host's fact. The bundle keeps no table for one, and writes none.
  assert.ok(!h.deviceTables().some((t) => /key/.test(t)), h.deviceTables().join(','))
  // The Mac asks for another (the owner forgot the key there): the host is asked again.
  h.dbs.chat.prepare("UPDATE step_up_device SET enrol_challenge = 'ANOTHERASKING0123456789AB'").run()
  h.vm.call('refresh')
  assert.deepEqual(h.madeFor, [ASKED, 'ANOTHERASKING0123456789AB'])
  // A device that is enrolled, or whose key waits for approval, is not asked to make one.
  for (const state of ['enrolled', 'approval', 'changed']) {
    const e = await boot({ state })
    e.vm.call('refresh')
    assert.equal(e.keys(), 0, state)
  }
  // With nothing asked there is nothing to make a key for.
  const n = await boot({ state: 'waiting', asked: '' })
  n.vm.call('refresh')
  assert.equal(n.keys(), 0)
  // The host says its key no longer signs (a fingerprint was added): it is asked for a new one.
  const r = await boot({ finger: 'rekeyed', key: (k) => ({ public_key: 'PUBLIC-' + k }) })
  r.ask()
  r.vm.call('card', TOPIC)
  r.vm.call('tap', 'stepup.approve.c1')
  assert.equal(r.touch(), 1)
  assert.deepEqual(r.madeFor, [ASKED])
  assert.deepEqual(r.answers(), [], 'nothing was approved')
  assert.ok(texts(r.vm.call('card', TOPIC)).some((t) => t.includes('made a new key')))
})

await check('the card shows what is asked in the requester\'s own words, set apart, with both buttons', async () => {
  const h = await boot()
  h.ask()
  assert.equal(h.vm.call('card', 'context:stepup/other'), null)
  const card = h.vm.call('card', TOPIC)
  const said = texts(card)
  assert.ok(said.includes('Publish app at abc1234: 1 sensitive-term match'))
  assert.ok(said.includes('README.md:3') && said.includes('Project Nightjar'))
  assert.ok(said.some((t) => t.startsWith('It waits 8 more minutes')))
  const b = buttons(card)
  assert.deepEqual(b.map((x) => x.title), ['Approve with fingerprint', 'Refuse'])
  assert.deepEqual(b.map((x) => x.fingerprint === true), [true, false], 'only the tap that asks for a fingerprint is marked')
  assert.ok(b.every((x) => x.min_height >= 44), 'a thumb can hit each')
  // What a requester wrote cannot hide or reorder itself on the card.
  const t = await boot()
  t.ask({ summary: 'Publish \u202eppa\u200b now', detail: JSON.stringify([{ label: 'a\nb', text: 'x\u2066y' }, 'not a line', { label: 7 }]) })
  const hostile = texts(t.vm.call('card', TOPIC))
  assert.ok(hostile.includes('Publish ppa now'))
  assert.ok(hostile.includes('a b') && hostile.includes('xy'))
  assert.ok(!hostile.join('').match(/[\u202a-\u202e\u2066-\u2069\u200b-\u200f]/))
  // Detail that is not JSON cannot be read, so it cannot be approved: only refused.
  const j = await boot()
  j.ask({ detail: '{not json' })
  assert.deepEqual(buttons(j.vm.call('card', TOPIC)).map((x) => x.title), ['Refuse'])
})

await check('the card says what the signed text says, whatever the columns beside it say', async () => {
  // A row whose columns say something harmless and whose challenge says what is really asked.
  const h = await boot()
  const real = { action: 'publish', summary: 'Publish app: 3 places with Project Nightjar', detail: DETAIL, id: 'c1', expires: Date.now() + 479_000 }
  h.ask({ action: 'enrol-key', summary: 'Publish app: a typo fix', expires: 1, challenge: challengeOf(real) })
  const said = texts(h.vm.call('card', TOPIC))
  assert.ok(said.includes('Publish app: 3 places with Project Nightjar'), said.join(' | '))
  assert.ok(!said.join(' ').includes('typo fix'))
  assert.ok(said.some((t) => t.startsWith('Something on the Mac wants to publish')), 'the heading is the signed action\'s')
  assert.ok(said.some((t) => t.startsWith('It waits 8 more minutes')), 'the lapse is the signed expiry\'s')
  // The host is handed the very text of the lines the card drew.
  h.vm.call('tap', 'stepup.approve.c1')
  assert.equal(h.touch(), 1)
  assert.deepEqual(h.shown, [DETAIL])
  // Detail other than what the challenge was made over: the host signs nothing, and the card says so.
  const d = await boot()
  d.ask({ challenge: challengeOf({ summary: 'Publish app at abc1234: 1 sensitive-term match', detail: '[]', id: 'c1', expires: Date.now() + 479_000 }) })
  d.vm.call('card', TOPIC)
  d.vm.call('tap', 'stepup.approve.c1')
  assert.equal(d.touch(), 1)
  assert.deepEqual(d.answers(), [], 'nothing was signed')
  // The host's words, and what to do if the app is the reason: one that predates a kind of approval cannot read it.
  assert.ok(texts(d.vm.call('card', TOPIC)).some((t) => t.startsWith('That is not a request this device can approve.') && t.includes('older than the Mac') && t.includes('update it')))
  // A text that is not a challenge, or is another request's, is never offered for approval.
  for (const challenge of ['approve this', challengeOf({ ...real, id: 'c2' }), challengeOf(real).replace('detail=', 'detail=X'),
    'jevons-step-up/1\naction=publish\nsubject=s\nsummary=x\nnonce=c1\nexpires=1800000600000\n']) {
    const m = await boot()
    m.ask({ challenge })
    const card = m.vm.call('card', TOPIC)
    assert.deepEqual(buttons(card).map((x) => x.title), ['Refuse'], challenge)
    assert.ok(!texts(card).join(' ').includes('sensitive-term'), 'nothing of it is shown as what is asked')
    m.vm.call('tap', 'stepup.approve.c1')
    assert.equal(m.touch(), 0)
    m.vm.call('tap', 'stepup.refuse.c1')
    assert.deepEqual(m.answers(), [{ id: 'c1', decision: 'refuse', signature: '' }])
  }
})

await check('Approve shows the fingerprint prompt for the row\'s own challenge, and only a signature is written as an approval', async () => {
  const h = await boot()
  h.ask()
  h.vm.call('card', TOPIC)
  assert.equal(h.vm.call('tap', 'stepup.approve.c1'), true)
  assert.deepEqual(h.answers(), [], 'nothing is written while the prompt is up')
  assert.ok(progress(h.vm.call('card', TOPIC)).includes('Waiting for your fingerprint…'))
  assert.ok(buttons(h.vm.call('card', TOPIC)).every((b) => b.disabled === true))
  h.vm.call('tap', 'stepup.approve.c1')
  assert.equal(h.touch(), 1, 'one prompt, however often it is tapped')
  assert.deepEqual(h.signed, [h.challenge()], 'the host signs the text the service wrote, byte for byte')
  assert.deepEqual(h.answers(), [{ id: 'c1', decision: 'approve', signature: 'SIGNATURE' }])
  assert.ok(progress(h.vm.call('card', TOPIC)).includes('Approved here. Telling the Mac…'))
  // The service did not take it: its words are on the card, in red, and the owner may try again.
  h.dbs.chat.prepare("INSERT INTO step_up_result (id, problem) VALUES ('c1', 'The fingerprint approval did not verify with this device''s enrolled key. Nothing was approved.')").run()
  let red = null
  walk(h.vm.call('card', TOPIC), (n) => { if (n.type === 'text' && n.text.includes('did not verify')) red = n.color })
  assert.equal(red, 'red')
  assert.equal(buttons(h.vm.call('card', TOPIC))[0].disabled, false)
  // Settled: the row is no longer pending and the card goes.
  h.dbs.chat.prepare("UPDATE step_up SET status = 'approved'").run()
  assert.equal(h.vm.call('card', TOPIC), null)
})

await check('a cancelled or failed fingerprint writes nothing', async () => {
  for (const [finger, said] of [['cancel', null], ['fail', 'Too many attempts. Try again later.']]) {
    const h = await boot({ finger })
    h.ask()
    h.vm.call('card', TOPIC)
    h.vm.call('tap', 'stepup.approve.c1')
    assert.equal(h.touch(), 1)
    assert.deepEqual(h.answers(), [], finger)
    const card = h.vm.call('card', TOPIC)
    if (said) assert.ok(texts(card).includes(said))
    assert.equal(buttons(card)[0].disabled, false, 'the owner can try again')
  }
})

await check('Refuse needs no fingerprint, and an approval cannot follow it here', async () => {
  const h = await boot()
  h.ask()
  h.vm.call('card', TOPIC)
  h.vm.call('tap', 'stepup.refuse.c1')
  assert.equal(h.touch(), 0)
  assert.deepEqual(h.answers(), [{ id: 'c1', decision: 'refuse', signature: '' }])
  const card = h.vm.call('card', TOPIC)
  assert.ok(progress(card).includes('Refused here. Telling the Mac…'))
  assert.ok(buttons(card).every((b) => b.disabled === true))
})

await check('a device that cannot approve says why and where it can be approved, and can still refuse', async () => {
  for (const [options, over, why] of [
    [{ finger: 'none' }, {}, 'too old to approve with a fingerprint'],
    [{ state: 'off' }, { can_approve: 0 }, 'not one that approves'],
    [{ state: 'waiting' }, { can_approve: 0 }, 'has not reached the Mac yet'],
    [{ state: 'changed' }, { can_approve: 0 }, 'made a new key'],
    [{ state: 'approval' }, { can_approve: 0 }, 'has to be approved on a device that already approves'],
    [{ state: 'waiting', problem: "This device's fingerprint key was not taken: the key is not kept in the device's secure hardware." }, { can_approve: 0 }, 'not kept in the device\'s secure hardware'],
    [{ state: 'waiting', key: { problem: 'No fingerprint is set up on this device.', code: 'no_biometric' } }, { can_approve: 0 }, 'no fingerprint or face set up'],
    [{}, { can_approve: 0, action: 'enrol-key' }, 'cannot approve its own new key'],
  ]) {
    const h = await boot(options)
    h.ask(over)
    const card = h.vm.call('card', TOPIC)
    assert.deepEqual(buttons(card).map((b) => b.title), ['Refuse'], why)
    // A pad with no key enrolled is told where to go first; one that holds a key is never sent to itself by name alone.
    const keyless = ['off', 'waiting', 'approval'].includes(options.state)
    assert.ok(texts(card).some((t) => t.includes(why) && (keyless ? t.startsWith('Approve this on Fold or Pippa. ') && t.endsWith(' It can be refused here.')
      : t.includes('It can be approved on: Fold, Pippa.'))), why + ': ' + texts(card).join(' | '))
    // A tap on an Approve that was not drawn does nothing.
    h.vm.call('tap', 'stepup.approve.c1')
    assert.equal(h.touch(), 0)
    assert.deepEqual(h.answers(), [])
    h.vm.call('tap', 'stepup.refuse.c1')
    assert.deepEqual(h.answers(), [{ id: 'c1', decision: 'refuse', signature: '' }])
  }
})

await check('the challenge a pad makes for its own action is the form the service parses', async () => {
  const h = await boot()
  assert.equal(h.vm.call('challenge', 'run-on-mac', 'a'.repeat(64), 'Run on the Mac: make', 'm0123', 1800000060000),
    'jevons-step-up/1\naction=run-on-mac\nsubject=' + 'a'.repeat(64) + '\nsummary=Run on the Mac: make\ndetail=' + sha('[]') + '\nnonce=m0123\nexpires=1800000060000\n')
  // A tap has no detail: the digest it writes is of the text the host is handed for it.
  assert.deepEqual({ ...h.vm.call('none') }, { text: '[]', digest: sha('[]') })
})

await check('ids that are not this module\'s are not taken, and the device keeps only its newest answers', async () => {
  const h = await boot()
  assert.equal(h.vm.call('tap', 'secrets.save.c1'), false)
  assert.equal(h.vm.call('tap', 'stepup.approve.unknown'), true)
  for (let i = 0; i < 25; i++) h.ask({ id: 'c' + i, topic_id: 'context:stepup/c' + i })
  h.vm.call('refresh')
  for (let i = 0; i < 25; i++) h.vm.call('tap', 'stepup.refuse.c' + i)
  assert.equal(h.dbs.device.prepare('SELECT count(*) AS n FROM step_up_answer').get().n, 20)
})

await check('Settings says how this device stands: that it approves, or why its key was not taken; nothing on a device not named', async () => {
  const refused = "This device's fingerprint key was not taken: the key is not kept in the device's secure hardware."
  const no = await boot({ state: 'waiting', problem: refused })
  const row = no.vm.call('settings')
  assert.equal(row.id, 'devicesStepUp')
  assert.equal(row.color, 'red')
  assert.ok(row.text.includes('cannot yet') && row.text.includes(refused), row.text)
  const yes = await boot()
  assert.deepEqual([yes.vm.call('settings').text, yes.vm.call('settings').color], ['This device approves with your fingerprint (key k).', 'secondary'])
  const off = await boot({ state: 'off' })
  assert.equal(off.vm.call('settings'), null)
  const older = await boot({ tables: false })
  assert.equal(older.vm.call('settings'), null)
  // A named device whose app cannot sign says that.
  const old = await boot({ finger: 'none', state: 'waiting' })
  assert.ok(old.vm.call('settings').text.includes('too old'))
})

await check('a warning stays until Dismiss, which takes the fingerprint on a challenge for that warning', async () => {
  const h = await boot()
  const topic = 'context:stepup/key-W1abc'
  // Until the Mac has said what to sign for it, there is nothing to tap.
  let card = h.vm.call('card', topic)
  assert.deepEqual(buttons(card), [])
  assert.ok(texts(card).some((t) => t.includes('takes a fingerprint')))
  h.vm.call('tap', 'stepup.seen.W1abc')
  assert.equal(h.touch(), 0)
  h.warn()
  card = h.vm.call('card', topic)
  assert.deepEqual(buttons(card).map((b) => b.title), ['Dismiss with fingerprint'])
  assert.equal(buttons(card)[0].fingerprint, true, 'marked: it asks for the fingerprint')
  const beforeTap = Date.now()
  h.vm.call('tap', 'stepup.seen.W1abc')
  const afterTap = Date.now()
  // Nothing is written before the fingerprint.
  assert.deepEqual(h.dismissals(), [])
  assert.ok(progress(h.vm.call('card', topic)).includes('Waiting for your fingerprint…'))
  assert.equal(h.touch(), 1)
  const [said] = h.dismissals()
  assert.deepEqual({ id: said.id, decision: said.decision, signature: said.signature }, { id: 'key-W1abc', decision: 'seen', signature: 'SIGNATURE' })
  // What was signed is a challenge for this warning, in the Mac's words, with no detail, for a tap's life.
  assert.equal(h.signed[0], said.challenge)
  assert.equal(h.shown[0], '[]')
  const signed = h.vm.call('parse', said.challenge)
  assert.equal(signed.action, 'dismiss-warning')
  assert.equal(signed.subject, `warning=W1abc;key=${'00ff'.repeat(16)};kind=enrolled`)
  assert.equal(signed.summary, 'Dismiss the warning that Fold can now approve with key 00ff00ff00ff00ff')
  assert.equal(signed.detail, sha('[]'))
  assert.match(signed.nonce, /^w[0-9]+$/)
  assert.ok(signed.expires >= beforeTap + 89_000 && signed.expires <= afterTap + 91_000,
    `expires at ${signed.expires}, tap was between ${beforeTap} and ${afterTap}`)
  const after = h.vm.call('card', topic)
  assert.deepEqual(buttons(after), [])
  assert.ok(progress(after).includes('Dismissed here. Telling the Mac…'))
  // The Mac did not take it: the card says why, and Dismiss is there again.
  h.dbs.chat.prepare("INSERT INTO step_up_result (id, problem) VALUES ('key-W1abc', 'The fingerprint approval had lapsed, so the warning was not dismissed. Tap Dismiss again.')").run()
  const refused = h.vm.call('card', topic)
  assert.ok(texts(refused).some((t) => t.includes('had lapsed')))
  assert.deepEqual(buttons(refused).map((b) => b.title), ['Dismiss with fingerprint'])
  assert.deepEqual(progress(refused), [])
  // An id that is not a warning's asks for nothing and writes nothing.
  h.vm.call('tap', "stepup.seen.x' OR 1")
  assert.equal(h.touch(), 0)
  assert.equal(h.dismissals().length, 1)
})

await check('a dismissal waiting on a fingerprint is forgotten when its warning is gone, so a warning that comes back can be dismissed', async () => {
  const h = await boot()
  const topic = 'context:stepup/key-W1abc'
  h.warn()
  h.vm.call('card', topic)
  h.vm.call('tap', 'stepup.seen.W1abc')
  assert.ok(progress(h.vm.call('card', topic)).includes('Waiting for your fingerprint…'))
  // Dismissed on another pad: the row goes, and the fingerprint here is never given.
  h.dbs.chat.prepare('DELETE FROM step_up_warning').run()
  h.vm.call('refresh')
  h.warn()
  const card = h.vm.call('card', topic)
  assert.deepEqual(progress(card), [])
  assert.deepEqual(buttons(card).map((b) => b.title), ['Dismiss with fingerprint'])
  // A warning that is still there keeps its dismissal in flight.
  h.vm.call('tap', 'stepup.seen.W1abc')
  h.vm.call('refresh')
  assert.ok(progress(h.vm.call('card', topic)).includes('Waiting for your fingerprint…'))
})

await check('a cancelled or failed fingerprint dismisses nothing', async () => {
  for (const [finger, says] of [['cancel', null], ['lockout', 'Too many attempts']]) {
    const h = await boot({ finger })
    h.warn()
    h.vm.call('card', 'context:stepup/key-W1abc')
    h.vm.call('tap', 'stepup.seen.W1abc')
    assert.equal(h.touch(), 1)
    assert.deepEqual(h.dismissals(), [])
    const card = h.vm.call('card', 'context:stepup/key-W1abc')
    assert.deepEqual(buttons(card).map((b) => b.title), ['Dismiss with fingerprint'])
    assert.equal(texts(card).some((t) => says !== null && t.includes(says)), says !== null)
  }
})

await check('a device that may not dismiss a warning has no button, and says why', async () => {
  const about = 'Dismiss this on Fold. The warning is about this device, so it is not this one\'s to dismiss.'
  const h = await boot()
  h.warn({ cannot: about })
  let card = h.vm.call('card', 'context:stepup/key-W1abc')
  assert.deepEqual(buttons(card), [])
  assert.ok(texts(card).includes(about))
  h.vm.call('tap', 'stepup.seen.W1abc')
  assert.equal(h.touch(), 0)
  assert.deepEqual(h.dismissals(), [])
  // A device that cannot sign at all says so in its own words.
  const old = await boot({ finger: 'none' })
  old.warn()
  card = old.vm.call('card', 'context:stepup/key-W1abc')
  assert.deepEqual(buttons(card), [])
  assert.ok(texts(card).some((t) => t.includes('takes a fingerprint') && t.includes('too old')))
  old.vm.call('tap', 'stepup.seen.W1abc')
  assert.deepEqual(old.dismissals(), [])
})

await check('a pairing that wants chat, and a key to be forgotten, are cards of their own', async () => {
  for (const [action, heading, summary] of [
    ['pair-device', 'A device paired on the Mac wants chat with your agents.', 'Give Phone chat with your agents'],
    ['forget-key', "Something on the Mac wants a device's fingerprint key forgotten.", "Forget Pippa's fingerprint key 00ff00ff00ff00ff"],
  ]) {
    const h = await boot()
    const detail = JSON.stringify([{ label: 'Device', text: 'Phone' }, { label: 'Pairing', text: 'b2c3d4e5f6g7' }])
    h.ask({ action, summary, detail, challenge: challengeOf({ action, summary, detail, id: 'c1', expires: Date.now() + 479_000 }) })
    const card = h.vm.call('card', TOPIC)
    const said = texts(card)
    assert.ok(said.includes(heading), said.join(' | '))
    assert.ok(said.includes(summary) && said.includes('b2c3d4e5f6g7'), said.join(' | '))
    assert.deepEqual(buttons(card).map((x) => x.title), ['Approve with fingerprint', 'Refuse'])
    h.vm.call('tap', 'stepup.approve.c1')
    assert.equal(h.touch(), 1)
    assert.equal(h.signed.length, 1)
    assert.ok(h.signed[0].includes(`\naction=${action}\n`))
  }
  // A slug that only looks like one is no card to approve.
  const l = await boot()
  l.ask({ challenge: challengeOf({ action: 'pair-devlce', summary: 'Give Phone chat', detail: '[]', id: 'c1', expires: Date.now() + 479_000 }), detail: '[]' })
  assert.deepEqual(buttons(l.vm.call('card', TOPIC)).map((x) => x.title), ['Refuse'])
})

// Owner-found, 2026-12-24: on a pad with no key enrolled (an iPad not named to approve) a warning
// card left the owner with nothing to do there and no word of where to go.
await check('a pad with no key enrolled names the device to act on, for every kind of card, and has no button that does nothing', async () => {
  const where = 'Dismiss this on Pixel 11 Pro Fold. It takes the fingerprint of a device that approves, and this device has no fingerprint key enrolled.'
  for (const state of ['off', 'waiting', 'approval']) {
    // A warning: the Mac's words say where, and there is no button at all.
    const h = await boot({ state, approvers: 'Pixel 11 Pro Fold' })
    h.warn({ cannot: where })
    let card = h.vm.call('card', 'context:stepup/key-W1abc')
    assert.deepEqual(buttons(card), [], state)
    assert.equal(texts(card)[0], where, state)
    h.vm.call('tap', 'stepup.seen.W1abc')
    assert.equal(h.touch(), 0, state)
    assert.deepEqual(h.dismissals(), [], state)
    // An approval, a pairing, a key's enrolment and a key's forgetting: the device to approve on
    // by name, first; no Approve; and the Refuse that is there refuses.
    for (const action of ['publish', 'pair-device', 'enrol-key', 'forget-key']) {
      const k = await boot({ state, approvers: 'Pixel 11 Pro Fold' })
      const summary = 'Something asked for', detail = '[]'
      k.ask({ action, summary, detail, can_approve: 0, challenge: challengeOf({ action, summary, detail, id: 'c1', expires: Date.now() + 479_000 }) })
      card = k.vm.call('card', TOPIC)
      const said = texts(card).find((t) => t.startsWith('Approve this on '))
      assert.ok(said && said.startsWith('Approve this on Pixel 11 Pro Fold. ') && said.endsWith(' It can be refused here.'), `${state} ${action}: ${texts(card).join(' | ')}`)
      assert.deepEqual(buttons(card).map((x) => x.title), ['Refuse'], `${state} ${action}`)
      k.vm.call('tap', 'stepup.approve.c1')
      assert.equal(k.touch(), 0, `${state} ${action}`)
      assert.deepEqual(k.answers(), [], `${state} ${action}`)
      k.vm.call('tap', 'stepup.refuse.c1')
      assert.deepEqual(k.answers().map((a) => [a.id, a.decision]), [['c1', 'refuse']], `${state} ${action}`)
    }
  }
  // Two devices approve: either, by name.
  const two = await boot({ state: 'off', approvers: 'Fold, Tab' })
  two.ask({ can_approve: 0 })
  assert.ok(texts(two.vm.call('card', TOPIC)).some((t) => t.startsWith('Approve this on Fold or Tab. ')))
  // An enrolled device that cannot approve one card (its own new key) is not told to go to itself.
  const own = await boot({ approvers: 'Fold, Pippa' })
  own.ask({ action: 'enrol-key', can_approve: 0, summary: 'Trust a new fingerprint key for Fold (pairing b2c3d4e5f6g7)', detail: '[]',
    challenge: challengeOf({ action: 'enrol-key', summary: 'Trust a new fingerprint key for Fold (pairing b2c3d4e5f6g7)', detail: '[]', id: 'c1', expires: Date.now() + 479_000 }) })
  assert.ok(texts(own.vm.call('card', TOPIC)).includes('A device cannot approve its own new key. It can be approved on: Fold, Pippa.'))
})

if (failed > 0) {
  console.log(`${failed} failed`)
  process.exit(1)
}
