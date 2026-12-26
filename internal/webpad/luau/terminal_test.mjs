// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// Open on Mac in a topic's detail (terminal.luau, markdown.luau). A shell
// block has the button only when the service offers that block (its chat
// row, written for an allowed device) with the very words drawn. A tap
// writes one request naming the block and the digest it was shown, never
// the words. What is drawn under the button is the service's answer.
//
// A block the service would run is run from a pad only with the owner's
// fingerprint on the tap (stepup.luau): the tap shows the host's prompt and
// the request carries the challenge and its signature. A pad that cannot
// sign draws Open on Mac and asks only for the words to be typed.

import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'

const source = (name) => readFileSync(new URL(`../../padmod/bundle/${name}.luau`, import.meta.url), 'utf8')

const CHAT_DDL = `CREATE TABLE terminal_block (pk INTEGER PRIMARY KEY, topic_id TEXT NOT NULL, part TEXT NOT NULL, n INTEGER NOT NULL,
  text TEXT NOT NULL, hash TEXT NOT NULL, run INTEGER NOT NULL DEFAULT 0, prompt TEXT NOT NULL DEFAULT '',
  detail TEXT NOT NULL DEFAULT '', detail_digest TEXT NOT NULL DEFAULT '', done INTEGER NOT NULL DEFAULT 0, UNIQUE (topic_id, part, n));
CREATE TABLE terminal_open (pk INTEGER PRIMARY KEY, request TEXT NOT NULL UNIQUE, state TEXT NOT NULL, problem TEXT NOT NULL, at INTEGER NOT NULL);`
const RUN_DDL = `CREATE TABLE terminal_run (pk INTEGER PRIMARY KEY, request TEXT NOT NULL UNIQUE, via TEXT NOT NULL, note TEXT NOT NULL,
  ended INTEGER NOT NULL, code INTEGER NOT NULL, took INTEGER NOT NULL, mode TEXT NOT NULL DEFAULT 'type', completion_problem TEXT NOT NULL DEFAULT '');`
// A service that predates the run mode: neither column exists.
const LEGACY_CHAT_DDL = CHAT_DDL.replace(" run INTEGER NOT NULL DEFAULT 0, prompt TEXT NOT NULL DEFAULT '',\n  detail TEXT NOT NULL DEFAULT '', detail_digest TEXT NOT NULL DEFAULT '', done INTEGER NOT NULL DEFAULT 0,", '')
// A service that offers a block to run with a line for the prompt, and not the command whole for the host to draw.
const NO_DETAIL_CHAT_DDL = CHAT_DDL.replace("\n  detail TEXT NOT NULL DEFAULT '', detail_digest TEXT NOT NULL DEFAULT '',", '')
// Whether this device may approve with its fingerprint (stepup.luau).
const STEP_UP_DDL = `CREATE TABLE step_up_device (pk INTEGER PRIMARY KEY, state TEXT NOT NULL, key_name TEXT NOT NULL DEFAULT '', approvers TEXT NOT NULL DEFAULT '',
  enrol_challenge TEXT NOT NULL DEFAULT '', problem TEXT NOT NULL DEFAULT '');`
const PROMPT = 'Run on the Mac: cd ~/work/github.com/canticode/storetool (and 1 more line)'
const LEGACY_RUN_DDL = RUN_DDL.replace(", mode TEXT NOT NULL DEFAULT 'type', completion_problem TEXT NOT NULL DEFAULT ''", '')

const GO_LIVE = 'cd ~/work/github.com/canticode/storetool\nuv run python tools/go_live.py --tenant gamea2'
const HASH = 'a'.repeat(64)
const DETAIL = '**In Terminal:**\n\n```\n' + GO_LIVE + '\n```\n\nThe config:\n\n```json\n{"a": 1}\n```\n\n```bash\nunclosed'

// finger: what the host's fingerprint prompt does ('sign', 'cancel', 'fail',
// 'rekeyed', or 'none' for a host without the primitive). enrolled: what the
// service says of this device.
async function boot({ chatTables = true, runTable = false, legacy = false, noDetail = false, device = new DatabaseSync(':memory:'), finger = 'sign', enrolled = 'enrolled' } = {}) {
  const dbs = { device, chat: new DatabaseSync(':memory:') }
  if (chatTables) dbs.chat.exec(legacy ? LEGACY_CHAT_DDL : noDetail ? NO_DETAIL_CHAT_DDL : CHAT_DDL)
  if (chatTables && runTable) dbs.chat.exec(legacy ? LEGACY_RUN_DDL : RUN_DDL)
  if (chatTables && !legacy) {
    dbs.chat.exec(STEP_UP_DDL)
    dbs.chat.prepare("INSERT INTO step_up_device (pk, state, key_name, approvers) VALUES (1, ?, 'k', 'Fold')").run(enrolled)
  }
  const signed = []
  const shown = []
  const prompts = []
  let vm
  const rowsOf = (db, sql, args) => db.prepare(sql).all(...(Array.isArray(args) ? args : [])).map((row) => ({ ...row }))
  let requests = 0
  const pending = []
  const host = (name, args) => {
    if (name === 'after') { if (args[0] === 0) pending.push(args[1]); return 1 }
    if (name === 'cancel') return null
    if (name === 'now') return 1_800_000_000
    if (name === 'event' || name === 'invalidate') return null
    if (name === 'request_id') return `0000-${++requests}`
    if (name === 'measure') return args[0].map(() => ({ width: 100, height: 20 }))
    if (name === 'device_schema') {
      for (const ddl of args[0]) dbs.device.exec(String(ddl).replace(/^CREATE TABLE /, 'CREATE TABLE IF NOT EXISTS '))
      return true
    }
    if (name === 'device_exec') return dbs.device.prepare(args[0]).run(...(Array.isArray(args[1]) ? args[1] : [])).changes
    if (name === 'device_query') return rowsOf(dbs.device, args[0], args[1])
    if (name === 'chat_query') return rowsOf(dbs.chat, args[0], args[1])
    if (name === 'step_up_key') { vm.invoke(args[args.length - 1], { public_key: 'PUBLIC' }); return null }
    if (name === 'step_up_sign') {
      // The prompt stays up until the test lets the finger touch (h.touch).
      prompts.push(() => {
        // host.step_up_sign(challenge, detail, cb): the detail is the command whole, as the
        // service wrote it, and the challenge holds its digest. The host draws it and signs.
        const held = /\ndetail=([0-9a-f]{64})\n/.exec(args[0])
        assert.equal(held && held[1], createHash('sha256').update(args[1]).digest('hex'), 'the challenge holds the digest of what the host is handed to draw')
        shown.push(args[1])
        if (finger === 'sign') { signed.push(args[0]); vm.invoke(args[2], { signature: 'SIG:' + signed.length }) }
        else if (finger === 'cancel') vm.invoke(args[2], { cancelled: true })
        else if (finger === 'rekeyed') vm.invoke(args[2], { problem: 'This device\'s fingerprints changed.', code: 'rekeyed' })
        else vm.invoke(args[2], { problem: 'Too many attempts. Try again later.', code: 'lockout' })
      })
      return null
    }
    throw new Error('unexpected host.' + name)
  }
  vm = await createVM({
    hostNames: ['after', 'cancel', 'now', 'event', 'invalidate', 'request_id', 'measure', 'chat_query', 'device_schema', 'device_exec', 'device_query',
      ...(finger === 'none' ? [] : ['step_up_key', 'step_up_sign'])],
    host,
  })
  vm.load({
    links: source('links'), linkmenu: source('linkmenu'), system: source('system'), state: source('state'), replyimages: source('replyimages'), topicart: source('topicart'), markdown: source('markdown'),
    json: source('json'), clock: source('clock'), exchange: source('exchange'), compose: source('compose'), facts: source('facts'), terminal: source('terminal'), stepup: source('stepup'), decide: source('decide'),
    probe: `
local md = require("markdown")
local terminal = require("terminal")
local stepup = require("stepup")
local S = require("state")
local compose = require("compose")
local facts = require("facts")
terminal.attach(function(ans)
  return compose.answer(host.request_id(), "scratch", ans.topic, ans.words)
end, function(topic, hash)
  local rows = facts.query("SELECT id FROM owner_message WHERE topic_id=? AND ask_hash=?", { topic, hash })
  return if rows and rows[1] then { waiting = true } else nil
end)
return {
  view = function(text, topic, part, options)
    stepup.refresh()
    terminal.read()
    md.begin()
    return md.view(text, { level = 1, expand_all = true, bare = true, open = {}, prefix = "d", size = 16, color = "primary", room = 600,
      code_extra = terminal.extra(topic, part, options) })
  end,
  tap = function(id) return terminal.action(id) end,
  toast = function() return S.toast and S.toast.text end,
}`,
  }, 'probe')
  for (const fn of pending.splice(0)) vm.invoke(fn)
  // touch: the owner's finger on the prompt that is up, if one is.
  const touch = () => { const up = prompts.splice(0); for (const fn of up) fn(); return up.length }
  return { vm, dbs, legacy, noDetail, signed, shown, touch }
}

const walk = (node, fn) => {
  if (Array.isArray(node)) return node.forEach((n) => walk(n, fn))
  if (node && typeof node === 'object') { fn(node); walk(Array.isArray(node.children) ? node.children : node.children && Object.values(node.children), fn) }
}
const buttons = (tree) => { const out = []; walk(tree, (n) => { if (n.type === 'button') out.push(n) }); return out }
// An answer says when its tap was; the checks below are about what it says
// after that (the tap's time has a check of its own).
const answer = (text) => text.replace(/^Tapped \d\d:\d\d\. /, '')
const rawTexts = (tree) => { const out = []; walk(tree, (n) => { if (n.type === 'text') out.push(n.text) }); return out }
const texts = (tree) => rawTexts(tree).map(answer)
// A block offered as typed only, unless run is 1.
const COMMAND = (text) => JSON.stringify([{ label: 'Command', block: text }])
const offer = (h, text = GO_LIVE, n = 1, part = '', run = 0) => {
  const more = h.legacy ? [] : h.noDetail ? [run, PROMPT] : [run, PROMPT, COMMAND(text), createHash('sha256').update(COMMAND(text)).digest('hex')]
  const names = h.legacy ? '' : h.noDetail ? ', run, prompt' : ', run, prompt, detail, detail_digest'
  h.dbs.chat.prepare(`INSERT INTO terminal_block (topic_id, part, n, text, hash${names}) VALUES (?, ?, ?, ?, ?${', ?'.repeat(more.length)})`).run('go-live', part, n, text, HASH, ...more)
}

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

await check('no button where the service offers none: an older service, a device not allowed', async () => {
  const old = await boot({ chatTables: false })
  assert.equal(buttons(old.vm.call('view', DETAIL, 'go-live', '')).length, 0)
  const h = await boot()
  assert.equal(buttons(h.vm.call('view', DETAIL, 'go-live', '')).length, 0)
})

await check('the offered shell block has Open on Mac under it, whole words, and no other block does', async () => {
  const h = await boot()
  offer(h)
  const view = h.vm.call('view', DETAIL, 'go-live', '')
  const b = buttons(view)
  assert.equal(b.length, 1)
  assert.equal(b[0].id, 'topics.mac.7:go-live:0::1')
  assert.equal(b[0].title, 'Open on Mac')
  assert.ok(!b[0].fingerprint, 'typing a command asks for no fingerprint, so no mark')
  assert.ok(b[0].min_height >= 44, 'a thumb can hit it')
  assert.ok(texts(view).includes(GO_LIVE), 'the command is drawn as it will be typed')
  // Another topic, or a question's detail, is not this block.
  assert.equal(buttons(h.vm.call('view', DETAIL, 'other', '')).length, 0)
  assert.equal(buttons(h.vm.call('view', DETAIL, 'go-live', 'q1')).length, 0)
})

await check('two blocks whose names would run together under a separator are two buttons, each asking for its own', async () => {
  // topic "proj", question "q#2", block 1 and topic "proj#q", detail part "2", block 1
  // both read proj#q#2#1 when joined with #.
  const h = await boot()
  const A = 'echo first'
  const B = 'echo second'
  const hashA = 'a'.repeat(64)
  const hashB = 'b'.repeat(64)
  const ins = h.dbs.chat.prepare('INSERT INTO terminal_block (topic_id, part, n, text, hash) VALUES (?, ?, ?, ?, ?)')
  ins.run('proj', 'q#2', 1, A, hashA)
  ins.run('proj#q', '2', 1, B, hashB)
  const idA = buttons(h.vm.call('view', '```\n' + A + '\n```', 'proj', 'q#2'))[0].id
  const idB = buttons(h.vm.call('view', '```\n' + B + '\n```', 'proj#q', '2'))[0].id
  assert.notEqual(idA, idB)
  assert.equal(h.vm.call('tap', idA), true)
  assert.equal(h.vm.call('tap', idB), true)
  const rows = h.dbs.device.prepare('SELECT topic_id, part, n, hash FROM terminal_request ORDER BY rowid').all().map((r) => ({ ...r }))
  assert.deepEqual(rows, [
    { topic_id: 'proj', part: 'q#2', n: 1, hash: hashA },
    { topic_id: 'proj#q', part: '2', n: 1, hash: hashB },
  ])
})

await check('words drawn that differ from the service\'s by a character have no button', async () => {
  const h = await boot()
  offer(h, GO_LIVE + ' ')
  assert.equal(buttons(h.vm.call('view', DETAIL, 'go-live', '')).length, 0)
  // An unclosed block is never offered, even if the service named it.
  const u = await boot()
  offer(u, 'unclosed', 3)
  assert.equal(buttons(u.vm.call('view', DETAIL, 'go-live', '')).length, 0)
})

await check('a tap writes the block and its digest, never the words, and says what the Mac answered', async () => {
  const h = await boot()
  offer(h)
  h.vm.call('view', DETAIL, 'go-live', '')
  assert.equal(h.vm.call('tap', 'topics.mac.7:go-live:0::1'), true)
  const rows = h.dbs.device.prepare('SELECT * FROM terminal_request').all().map((r) => ({ ...r }))
  assert.equal(rows.length, 1)
  assert.deepEqual({ topic: rows[0].topic_id, part: rows[0].part, n: rows[0].n, hash: rows[0].hash }, { topic: 'go-live', part: '', n: 1, hash: HASH })
  for (const v of Object.values(rows[0])) assert.ok(!String(v).includes('go_live'), 'the words are not in the request')
  const id = rows[0].id
  assert.ok(texts(h.vm.call('view', DETAIL, 'go-live', '')).includes('Asking the Mac…'))
  h.dbs.chat.prepare("INSERT INTO terminal_open (request, state, problem, at) VALUES (?, 'opening', '', 1)").run(id)
  assert.ok(texts(h.vm.call('view', DETAIL, 'go-live', '')).includes('Opening on the Mac…'))
  h.dbs.chat.prepare("UPDATE terminal_open SET state = 'opened'").run()
  assert.ok(texts(h.vm.call('view', DETAIL, 'go-live', '')).includes('Starting on the Mac…'))
  h.dbs.chat.exec(RUN_DDL.replace('CREATE TABLE', 'CREATE TABLE IF NOT EXISTS'))
  h.dbs.chat.prepare("INSERT INTO terminal_run (request, via, note, ended, code, took) VALUES (?, 'Terminal', '', 0, 0, 0)").run(id)
  assert.ok(texts(h.vm.call('view', DETAIL, 'go-live', '')).some((t) => t.startsWith('Opened in Terminal on the Mac, not run.')))
  h.dbs.chat.prepare("UPDATE terminal_open SET state = 'refused', problem = 'Terminal didn''t answer in time.'").run()
  assert.ok(texts(h.vm.call('view', DETAIL, 'go-live', '')).includes("Not opened. Terminal didn't answer in time."))
  // The words changed since: the old answer is not shown against new words.
  h.dbs.chat.prepare("UPDATE terminal_block SET hash = ?").run('b'.repeat(64))
  assert.ok(!texts(h.vm.call('view', DETAIL, 'go-live', '')).some((t) => t.startsWith('Not opened')))
})

await check('where it opened, why not cmux, and how the command ended are what is drawn once the service says so', async () => {
  const h = await boot({ runTable: true })
  offer(h)
  h.vm.call('view', DETAIL, 'go-live', '')
  h.vm.call('tap', 'topics.mac.7:go-live:0::1')
  const id = h.dbs.device.prepare('SELECT id FROM terminal_request').get().id
  h.dbs.chat.prepare("INSERT INTO terminal_open (request, state, problem, at) VALUES (?, 'opened', '', 1)").run(id)
  const said = () => texts(h.vm.call('view', DETAIL, 'go-live', ''))
  // No row yet: where it went is not guessed.
  assert.ok(said().includes('Starting on the Mac…'))
  assert.ok(!said().some((t) => t.includes('Terminal on the Mac')), said().join(' | '))
  h.dbs.chat.prepare("INSERT INTO terminal_run (request, via, note, ended, code, took) VALUES (?, 'cmux', '', 0, 0, 0)").run(id)
  assert.ok(said().includes('Opened in cmux on the Mac, not run. Press Return there to run it.'))
  h.dbs.chat.prepare("UPDATE terminal_run SET via = 'Terminal', note = 'cmux isn''t running.'").run()
  assert.ok(said().includes("Opened in Terminal on the Mac, not run. Press Return there to run it. cmux isn't running."))
  const colour = () => { let c; walk(h.vm.call('view', DETAIL, 'go-live', ''), (n) => { if (n.type === 'text' && answer(n.text).startsWith('Ran in')) c = n.color }); return c }
  h.dbs.chat.prepare("UPDATE terminal_run SET via = 'cmux', note = '', ended = 5, code = 0, took = 12400").run()
  assert.ok(said().includes('Ran in cmux on the Mac. It succeeded, in 12 s.'))
  assert.equal(colour(), 'secondary')
  h.dbs.chat.prepare("UPDATE terminal_run SET code = 2, took = 185000").run()
  assert.ok(said().includes('Ran in cmux on the Mac. It failed with exit status 2, after 3 min 5 s.'))
  assert.equal(colour(), 'red')
  h.dbs.chat.prepare("UPDATE terminal_run SET code = 1, took = 40").run()
  assert.ok(said().includes('Ran in cmux on the Mac. It failed with exit status 1, after under a second.'))
  // Why it was not cmux stays on the card after the command has ended.
  h.dbs.chat.prepare("UPDATE terminal_run SET via = 'Terminal', note = 'Not in cmux: cmux didn''t answer in time.', code = 0, took = 2000").run()
  assert.ok(said().includes("Ran in Terminal on the Mac. It succeeded, in 2 s. Not in cmux: cmux didn't answer in time."))
})

await check('Done writes one topic answer and survives a bundle restart', async () => {
  const h = await boot()
  offer(h, GO_LIVE, 1, '', 1)
  const view = (p) => p.vm.call('view', DETAIL, 'go-live', '')
  assert.deepEqual(buttons(view(h)).map(({ title }) => title), ['Run on Mac', 'Done'])
  const done = buttons(view(h))[1].id
  h.vm.call('tap', done)
  h.vm.call('tap', done)
  assert.deepEqual(buttons(view(h)).map(({ title }) => title), ['Run again on Mac'])
  assert.ok(texts(view(h)).includes('✓ Done'))
  const restarted = await boot({ device: h.dbs.device })
  offer(restarted, GO_LIVE, 1, '', 1)
  assert.ok(texts(view(restarted)).includes('✓ Done'))
  assert.deepEqual(buttons(view(restarted)).map(({ title }) => title), ['Run again on Mac'])
  restarted.vm.call('tap', done)
  const rows = h.dbs.device.prepare('SELECT topic_id, ask_hash, text FROM owner_message').all()
  assert.deepEqual(rows.map((r) => ({ ...r })), [{
    topic_id: 'go-live', ask_hash: 'command-done:' + HASH, text: 'Done: `' + GO_LIVE + '`',
  }])
})

await check('only an explicit completion answer replaces the command’s Done button', async () => {
  const h = await boot()
  offer(h, GO_LIVE, 1, '', 1)
  const actions = (label, send = label) => buttons(h.vm.call('view', DETAIL, 'go-live', '', [{ label, send }, { label: 'Later', send: 'Later' }]))
  const done = actions('Not installed')[1].id
  assert.deepEqual(actions('Yes').map(({ title }) => title), ['Run on Mac', 'Done'])
  for (const label of ['Installed', 'Done', 'Yes, it works!']) {
    const drawn = actions(label)
    assert.deepEqual(drawn.map(({ title }) => title), ['Run on Mac'])
    assert.equal(drawn[0].fingerprint, true)
  }
  h.vm.call('tap', done)
  assert.equal(h.dbs.device.prepare('SELECT count(*) AS n FROM owner_message').get().n, 0)
})

await check('a block a tap runs says Run on Mac, and the pad says it is running, then how it ended; a block marked type-only does not', async () => {
  const h = await boot({ runTable: true })
  offer(h, GO_LIVE, 1, '', 1)
  const view = () => h.vm.call('view', DETAIL, 'go-live', '')
  assert.equal(buttons(view())[0].title, 'Run on Mac')
  assert.equal(buttons(view())[0].fingerprint, true, 'Run on Mac asks for a fingerprint, so it is marked')
  assert.ok(!buttons(view())[0].label.includes('not run'))
  h.vm.call('tap', 'topics.mac.7:go-live:0::1')
  assert.equal(h.touch(), 1, 'the fingerprint prompt came up')
  const id = h.dbs.device.prepare('SELECT id FROM terminal_request').get().id
  h.dbs.chat.prepare("INSERT INTO terminal_open (request, state, problem, at) VALUES (?, 'opened', '', 1)").run(id)
  h.dbs.chat.prepare("INSERT INTO terminal_run (request, via, note, ended, code, took, mode) VALUES (?, 'cmux', '', 0, 0, 0, 'run')").run(id)
  assert.ok(texts(view()).includes('Running in cmux on the Mac…'))
  assert.ok(!texts(view()).some((t) => t.includes('not run')), 'a command that runs is never said to be not run')
  h.dbs.chat.prepare("UPDATE terminal_run SET mode = 'held'").run()
  assert.ok(texts(view()).includes("Typed in cmux on the Mac, but it didn't start. Press Return there to run it."))
  h.dbs.chat.prepare("UPDATE terminal_run SET mode = 'run', ended = 5, code = 0, took = 2000").run()
  assert.ok(texts(view()).includes('Ran in cmux on the Mac. It succeeded, in 2 s.'))
  assert.ok(texts(view()).includes('✓ Done'))
  assert.deepEqual(buttons(view()).map(({ title }) => title), ['Run again on Mac'])
  h.vm.call('tap', buttons(view())[0].id)
  assert.equal(h.touch(), 1, 'running again asks for a fresh fingerprint')
  assert.equal(h.signed.length, 2)
  const retry = h.dbs.device.prepare('SELECT id FROM terminal_request ORDER BY pk DESC LIMIT 1').get().id
  assert.notEqual(retry, id)
  h.dbs.chat.prepare("INSERT INTO terminal_open (request, state, problem, at) VALUES (?, 'opened', '', 1)").run(retry)
  h.dbs.chat.prepare("INSERT INTO terminal_run (request, via, note, ended, code, took, mode, completion_problem) VALUES (?, 'cmux', '', 6, 0, 500, 'run', ?)").run(retry, "Jevons couldn't save Done across your pads.")
  assert.ok(texts(view()).some((text) => text.includes("Jevons couldn't save Done across your pads.")))
  assert.ok(!texts(view()).includes('Running in cmux on the Mac…'))
  // Marked type-only: the button says it is only opened.
  const t = await boot()
  offer(t)
  assert.equal(buttons(t.vm.call('view', DETAIL, 'go-live', ''))[0].title, 'Open on Mac')
  assert.ok(buttons(t.vm.call('view', DETAIL, 'go-live', ''))[0].label.includes('not run'))
})

await check('a service that predates running offers its blocks as typed only', async () => {
  const h = await boot({ runTable: true, legacy: true })
  offer(h)
  assert.equal(buttons(h.vm.call('view', DETAIL, 'go-live', ''))[0].title, 'Open on Mac')
  h.vm.call('tap', 'topics.mac.7:go-live:0::1')
  const id = h.dbs.device.prepare('SELECT id FROM terminal_request').get().id
  h.dbs.chat.prepare("INSERT INTO terminal_open (request, state, problem, at) VALUES (?, 'opened', '', 1)").run(id)
  h.dbs.chat.prepare("INSERT INTO terminal_run (request, via, note, ended, code, took) VALUES (?, 'cmux', '', 0, 0, 0)").run(id)
  assert.ok(texts(h.vm.call('view', DETAIL, 'go-live', '')).includes('Opened in cmux on the Mac, not run. Press Return there to run it.'))
})

await check('a tap on a button that was not drawn writes nothing; the device keeps only its newest requests', async () => {
  const h = await boot()
  offer(h)
  assert.equal(h.vm.call('tap', 'topics.mac.7:go-live:0::1'), true, 'its own id, even unbound')
  assert.equal(h.dbs.device.prepare('SELECT count(*) AS n FROM terminal_request').get().n, 0)
  assert.equal(h.vm.call('tap', 'topics.other'), false)
  h.vm.call('view', DETAIL, 'go-live', '')
  for (let i = 0; i < 25; i++) h.vm.call('tap', 'topics.mac.7:go-live:0::1')
  assert.equal(h.dbs.device.prepare('SELECT count(*) AS n FROM terminal_request').get().n, 20)
})

await check('a tap says whether its button ran: run 1 under Run on Mac, run 0 under Open on Mac (the service runs only on a 1)', async () => {
  const h = await boot({ runTable: true })
  offer(h, GO_LIVE, 1, '', 1)
  h.vm.call('view', DETAIL, 'go-live', '')
  h.vm.call('tap', 'topics.mac.7:go-live:0::1')
  h.touch()
  const t = await boot()
  offer(t)
  t.vm.call('view', DETAIL, 'go-live', '')
  t.vm.call('tap', 'topics.mac.7:go-live:0::1')
  assert.equal(h.dbs.device.prepare('SELECT run FROM terminal_request').get().run, 1)
  assert.equal(t.dbs.device.prepare('SELECT run FROM terminal_request').get().run, 0)
})

await check('a button drawn before its block changed asks for nothing: the owner is told to look again', async () => {
  const h = await boot({ runTable: true })
  offer(h)
  h.vm.call('view', DETAIL, 'go-live', '')
  // The service now offers it to run (or with other words): the drawn button
  // said "not run".
  h.dbs.chat.prepare('UPDATE terminal_block SET run = 1').run()
  const vm = h.vm
  // A read between the draw and the tap (another part of the app redrew).
  vm.call('view', 'nothing here', 'go-live', '')
  assert.equal(vm.call('tap', 'topics.mac.7:go-live:0::1'), true)
  assert.equal(h.dbs.device.prepare('SELECT count(*) AS n FROM terminal_request').get().n, 0)
  assert.equal(vm.call('toast'), 'That command has changed. Look at it again.')
})

for (const mode of ['nodir', 'notrun']) await check(`a command that did not run (${mode}) is told, in red, never as ran`, async () => {
  const h = await boot({ runTable: true })
  offer(h, GO_LIVE, 1, '', 1)
  h.vm.call('view', DETAIL, 'go-live', '')
  h.vm.call('tap', 'topics.mac.7:go-live:0::1')
  h.touch()
  const id = h.dbs.device.prepare('SELECT id FROM terminal_request').get().id
  h.dbs.chat.prepare("INSERT INTO terminal_open (request, state, problem, at) VALUES (?, 'opened', '', 1)").run(id)
  h.dbs.chat.prepare("INSERT INTO terminal_run (request, via, note, ended, code, took, mode) VALUES (?, 'Terminal', '', 0, 0, 0, ?)").run(id, mode)
  let red = null
  walk(h.vm.call('view', DETAIL, 'go-live', ''), (n) => { if (n.type === 'text' && answer(n.text).startsWith('Not run')) red = n.color })
  assert.equal(red, 'red')
})

await check('a block of four backticks holds an example of three, numbered as the service numbers it', async () => {
  const h = await boot()
  const text = '````sh\n```sh\nnested\n```\n````\n\n```sh\nafter\n```'
  h.dbs.chat.prepare('INSERT INTO terminal_block (topic_id, part, n, text, hash) VALUES (?, ?, ?, ?, ?)').run('go-live', '', 1, '```sh\nnested\n```', HASH)
  h.dbs.chat.prepare('INSERT INTO terminal_block (topic_id, part, n, text, hash) VALUES (?, ?, ?, ?, ?)').run('go-live', '', 2, 'after', HASH)
  const b = buttons(h.vm.call('view', text, 'go-live', ''))
  assert.deepEqual(b.map((x) => x.id), ['topics.mac.7:go-live:0::1', 'topics.mac.7:go-live:0::2'])
})

await check('Run on Mac asks for the fingerprint, and the request carries the challenge it signed: this block, this request', async () => {
  const h = await boot({ runTable: true })
  offer(h, GO_LIVE, 1, '', 1)
  const view = () => h.vm.call('view', DETAIL, 'go-live', '')
  assert.ok(texts(view()).includes('Runs after your fingerprint.'))
  h.vm.call('tap', 'topics.mac.7:go-live:0::1')
  // Nothing is asked of the Mac while the prompt is up, and a second tap does not raise a second prompt.
  assert.equal(h.dbs.device.prepare('SELECT count(*) AS n FROM terminal_request').get().n, 0)
  assert.equal(buttons(view())[0].disabled, true)
  h.vm.call('tap', 'topics.mac.7:go-live:0::1')
  assert.equal(h.touch(), 1)
  const row = { ...h.dbs.device.prepare('SELECT * FROM terminal_request').get() }
  assert.equal(row.run, 1)
  assert.equal(row.signature, 'SIG:1')
  assert.equal(row.challenge, h.signed[0], 'what the host signed is what the Mac is sent')
  const lines = row.challenge.split('\n')
  assert.deepEqual(lines.slice(0, 6), ['jevons-step-up/1', 'action=run-on-mac', 'subject=' + HASH, 'summary=' + PROMPT,
    'detail=' + createHash('sha256').update(COMMAND(GO_LIVE)).digest('hex'), 'nonce=' + row.id])
  // The host is handed the command whole to draw before the fingerprint: the prompt's line can be cut short, this cannot.
  assert.deepEqual(h.shown, [COMMAND(GO_LIVE)])
  assert.equal(JSON.parse(h.shown[0])[0].block, GO_LIVE)
  const expires = Number(lines[6].replace('expires=', ''))
  assert.ok(expires > row.at - 1000 && expires - row.at <= 90_000, 'it lapses within a minute and a half of the tap')
  assert.equal(lines[7], '')
  assert.ok(!row.challenge.includes('go_live'), 'the words are not in the challenge either')
  assert.equal(buttons(view())[0].disabled, false)
})

await check('a cancelled or failed fingerprint asks the Mac for nothing, and says so', async () => {
  for (const [finger, said] of [['cancel', 'Not run.'], ['fail', 'Too many attempts. Try again later.'], ['rekeyed', "This device's fingerprints changed."]]) {
    const h = await boot({ runTable: true, finger })
    offer(h, GO_LIVE, 1, '', 1)
    h.vm.call('view', DETAIL, 'go-live', '')
    h.vm.call('tap', 'topics.mac.7:go-live:0::1')
    assert.equal(h.touch(), 1)
    assert.equal(h.dbs.device.prepare('SELECT count(*) AS n FROM terminal_request').get().n, 0, finger)
    assert.equal(h.vm.call('toast'), said)
    // A refusal stays under the button after the toast has gone (a cancel is the owner's own, and does not).
    assert.equal(texts(h.vm.call('view', DETAIL, 'go-live', '')).includes(said), finger !== 'cancel', finger)
  }
})

await check('a pad that cannot sign draws Open on Mac, says why, and only asks for the words to be typed', async () => {
  for (const [options, why] of [
    [{ finger: 'none' }, 'too old to approve with a fingerprint'],
    [{ enrolled: 'off' }, 'not one that approves'],
    [{ enrolled: 'waiting' }, 'has not reached the Mac yet'],
    [{ enrolled: 'changed' }, 'made a new key'],
  ]) {
    const h = await boot({ runTable: true, ...options })
    offer(h, GO_LIVE, 1, '', 1)
    const view = h.vm.call('view', DETAIL, 'go-live', '')
    assert.equal(buttons(view)[0].title, 'Open on Mac', why)
    assert.ok(texts(view).some((t) => t.startsWith('It will be typed, not run.') && t.includes(why)), why + ': ' + texts(view).join(' | '))
    h.vm.call('tap', 'topics.mac.7:go-live:0::1')
    assert.equal(h.touch(), 0, 'no prompt')
    const row = { ...h.dbs.device.prepare('SELECT run, challenge, signature FROM terminal_request').get() }
    assert.deepEqual(row, { run: 0, challenge: '', signature: '' })
  }
  // A Mac that gives no command for the host to draw: nothing is run from here.
  const old = await boot({ runTable: true, noDetail: true })
  offer(old, GO_LIVE, 1, '', 1)
  const drawn = old.vm.call('view', DETAIL, 'go-live', '')
  assert.equal(buttons(drawn)[0].title, 'Open on Mac')
  assert.ok(texts(drawn).some((t) => t.includes('too old to check a fingerprint')), texts(drawn).join(' | '))
  old.vm.call('tap', 'topics.mac.7:go-live:0::1')
  assert.equal(old.touch(), 0, 'no prompt without the command to draw')
  // A block that only ever types says nothing of fingerprints.
  const t = await boot({ finger: 'none' })
  offer(t)
  assert.ok(!texts(t.vm.call('view', DETAIL, 'go-live', '')).some((x) => x.includes('fingerprint')))
})

await check('an earlier tap\'s answer is never read as the new one\'s', async () => {
  const h = await boot({ runTable: true })
  offer(h, GO_LIVE, 1, '', 1)
  const view = () => texts(h.vm.call('view', DETAIL, 'go-live', ''))
  view()
  h.vm.call('tap', 'topics.mac.7:go-live:0::1')
  h.touch()
  const id = h.dbs.device.prepare('SELECT id FROM terminal_request').get().id
  h.dbs.chat.prepare("INSERT INTO terminal_open (request, state, problem, at) VALUES (?, 'opened', '', 1)").run(id)
  h.dbs.chat.prepare("INSERT INTO terminal_run (request, via, note, ended, code, took, mode) VALUES (?, 'Terminal', 'Not in cmux: cmux didn''t answer in time.', 5, 1, 200, 'run')").run(id)
  assert.ok(rawTexts(h.vm.call('view', DETAIL, 'go-live', '')).some((t) => /^Tapped \d\d:\d\d\. Ran in Terminal/.test(t)), view().join(' | '))
  // Tapped again: while the fingerprint prompt is up, the old answer is gone.
  h.vm.call('tap', 'topics.mac.7:go-live:0::1')
  assert.ok(view().includes('Waiting for your fingerprint…'), view().join(' | '))
  assert.ok(!view().some((t) => t.includes('Not in cmux')), view().join(' | '))
  h.touch()
  assert.ok(view().some((t) => t.endsWith('Asking the Mac…')), view().join(' | '))
  assert.ok(!view().some((t) => t.includes('Not in cmux')), view().join(' | '))
  // Before the shell reports, and when it has said nothing.
  const second = h.dbs.device.prepare('SELECT id FROM terminal_request ORDER BY pk DESC').get().id
  h.dbs.chat.prepare("INSERT INTO terminal_open (request, state, problem, at) VALUES (?, 'opened', '', 2)").run(second)
  h.dbs.chat.prepare("INSERT INTO terminal_run (request, via, note, ended, code, took, mode) VALUES (?, 'cmux', '', 0, 0, 0, 'starting')").run(second)
  assert.ok(view().some((t) => t.endsWith('Starting in cmux on the Mac…')), view().join(' | '))
  h.dbs.chat.prepare("UPDATE terminal_run SET mode = 'unheard' WHERE request = ?").run(second)
  assert.ok(view().some((t) => t.endsWith('Opened in cmux on the Mac. Not heard yet whether it started. Look there.')), view().join(' | '))
})

if (failed > 0) {
  console.log(`${failed} failed`)
  process.exit(1)
}
