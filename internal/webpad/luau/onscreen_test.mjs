// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// What the pad shows, in words, for agents on the Mac (onscreen.luau;
// `jevons pad view`). The shipped app on a long conversation: the row is
// read from the tree that is drawn, written only once a change has held,
// and the timer that reads it stays cheap on 400 messages.

import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { pathToFileURL } from 'node:url'
import { createVM } from '../app/vm.js'
import { conversationReplica, deviceFacts } from './replica.mjs'

// What reading the screen adds to a view, [steps, bytes], on 400 messages:
// the conversation, and Settings open on Connections; and one
// viewstate.sync, which ends every event. Measured 2026-12-24.
const MEASURED = { chat: [2_273, 10_636], settings: [2_422, 13_740], sync: [33, 32] }
const STEP_MARGIN = 64
const BYTE_MARGIN = 4096
const MESSAGES = 400

const dir = process.env.JEVONS_BUNDLE_DIR ? pathToFileURL(process.env.JEVONS_BUNDLE_DIR + '/') : new URL('../../padmod/bundle/', import.meta.url)
const serviceSchema = readFileSync(new URL('../../service/chat.sql', import.meta.url), 'utf8')
const modules = {}
for (const f of readdirSync(dir)) if (f.endsWith('.luau')) modules[f.slice(0, -5)] = readFileSync(new URL(f, dir), 'utf8')
modules.bundle_hash = "return 'abc123'"
modules.probe = `
local app = table.clone(require("jevons"))
local onscreen = require("onscreen")
local viewstate = require("viewstate")
function app.writes() return onscreen.writes() end
function app.read(node) local out = onscreen.read(node); return onscreen.encode(out) end
-- The view without reading the screen, to measure what reading it costs.
local screen = onscreen.screen
function app.bare(on) onscreen.screen = if on then function() return {} end else screen end
function app.sync() viewstate.sync() end
function app.kept_writes() return viewstate.writes() end
function app.fact_names() return viewstate.names() end
function app.view_waiting() return viewstate.waiting() end
-- A meter in the screen: numbers only, or words.
local where = onscreen.where
local meter = nil
function onscreen.where() local w = where(); if meter then w.meter = meter end; return w end
function app.meter(v) meter = v end
return app`

const messages = []
for (let i = 0; i < MESSAGES; i++) {
  messages.push(i % 2
    ? { id: 'i' + i, message_id: 'a' + i, position: i, from: 'agent', text: `**Answer ${i}.**\n\n## Detail\n- a bullet about job ${i}\n` }
    : { id: 'i' + i, message_id: 'q' + i, position: i, from: 'owner', text: `Owner message ${i}, an ordinary question.` })
}
const page = (extra) => ({ configured: true, edits: true, thread_id: 'onscreen', title: 'Jevons', messages: extra ? [...messages, extra] : messages, next: MESSAGES - 1 + (extra ? 1 : 0), running: !!extra })

let failed = 0
async function check(name, fn) {
  if (process.argv[2] && !name.includes(process.argv[2])) return
  try { await fn(); console.log('ok    ' + name) } catch (e) { failed += 1; console.log('FAIL  ' + name); console.log(e.stack ?? String(e)) }
}

// schema: how the device's database opens. Left out, it is open at once (iOS). 'late' is Android's
// way: the declaration is answered later, by a callback that is no event, 'before' the replica is
// told to the app or 'after' it.
async function boot({ db = new DatabaseSync(':memory:'), caps = {}, saved, deviceListReady = true, faults = {}, panels = false, topics = false, extraReply, schema } = {}) {
  const replica = conversationReplica(page(extraReply))
  const device = deviceFacts(null, db)
  const service = new DatabaseSync(':memory:')
  service.exec(serviceSchema)
  if (topics) service.exec(`INSERT INTO topic_source VALUES (1, 1, 'one', '', '[]', '', '{}', '{}');
    INSERT INTO topic_selected VALUES (1, 'lunch', 100, 'other', '', 'tap');
    INSERT INTO topic (id, ord, badge, title, state, summary, ask, ask_hash, options, detail, answered_hash,
      snoozed_until, icon, links, asks, thread, repo, push_key, needs, fallback, secret) VALUES
      ('lunch', 1, '', 'Lunch', 'in_progress', '', '', 'l1', '[]', '', '', 0, '', '{}', '[]', '', '', '', '', 'null', 'null'),
      ('walk', 2, '', 'Walk', 'waiting_on_owner', '', 'Where?', 'w1',
       '[{"label":"Park","send":"At the park.","confirm":true}]', '', '', 0, '', '{}', '[]', '', '', '', '', 'null', 'null');`)
  service.exec(`INSERT INTO paired_device (id, name, self) VALUES ('fold1', 'Fold', 1), ('pad1', 'iPad', 0);
    INSERT INTO pad_device (pk, id, name) VALUES (1, 'fold1', 'Fold');`)
  if (panels) service.exec(`INSERT INTO machine_status (machine, revision, level) VALUES ('mac', 1, 'ok');
    INSERT INTO usage_trend_source (pk, ready, version) VALUES (1, 1, 1);`)
  let clock = 1_000
  let timer = 0
  const timers = []
  const views = { n: 0 }
  const fields = []
  const host = (name, args) => {
    switch (name) {
      case 'now': return clock
      case 'screen': return { width: 700, height: 1000, safe: { top: 24, leading: 0, bottom: 20, trailing: 0 } }
      case 'connection': return { url: 'https://example.invalid', failed: false, has_token: true, has_pad_token: true }
      case 'measure_text': { const size = (args[1] && args[1].size) || 16; return { width: String(args[0]).length * size * 0.55, height: size * 1.2 } }
      case 'request_id': return 'r' + ++timer
      case 'pad_state': return true
      case 'chat_info': return { state: 'live' }
      case 'chat_query': {
        const sql = String(args[0])
        if (/paired_device|revoke_answer|pad_device/.test(sql)) {
          return deviceListReady ? service.prepare(sql).all(...(Array.isArray(args[1]) ? args[1] : [])).map((r) => ({ ...r })) : null
        }
        if (/FROM (machine_|usage_trend)/.test(sql)) return service.prepare(sql).all(...(Array.isArray(args[1]) ? args[1] : [])).map((r) => ({ ...r }))
        if (topics && /FROM topic(?:_|\b)/.test(sql)) return service.prepare(sql).all(...(Array.isArray(args[1]) ? args[1] : [])).map((r) => ({ ...r }))
        return replica.owns(sql) ? replica.query(sql, args[1]) : []
      }
      case 'after': timers.push({ id: ++timer, at: clock + Number(args[0] || 0), fn: args[1] }); return timer
      case 'cancel': { const i = timers.findIndex((t) => t.id === args[0]); if (i >= 0) timers.splice(i, 1); return null }
      case 'invalidate': views.n += 1; return null
      case 'field': fields.push(args); return null
    }
    if (name === 'device_exec' && faults.viewWrite && args[0].startsWith('INSERT INTO view_state')) {
      throw new Error('view state write refused')
    }
    if (name === 'device_schema' && schema && args[1]) {
      declare = () => { declare = null; device.host.device_schema(args[0]); vm.invoke(args[1], true, null); vm.call('view') }
      return true
    }
    if (device.host[name]) return device.host[name](...args)
    return null
  }
  let declare = null
  const vm = await createVM({ hostNames: ['request', 'after', 'cancel', 'invalidate', 'event', 'pref', 'set_pref', 'now', 'log', 'connection',
    'retry', 'screen', 'measure_text', 'pair', 'unpair', 'open', 'can_open', 'journal', 'set_journal', 'permission',
    'capture_keys', 'field', 'watch', 'chat_info', 'request_id', 'chat_query', 'pad_state', ...device.names.filter((n) => n !== 'chat_query')], host })
  const took = []
  // Runs what is due by the clock: each timer, then the view, as a host does.
  const run = (seconds = 0, measure = false) => {
    clock += seconds
    for (let i = 0; i < 50; i++) {
      const due = timers.filter((t) => t.at <= clock)
      if (!due.length) break
      for (const t of due) {
        timers.splice(timers.indexOf(t), 1)
        const before = vm.work()
        vm.invoke(t.fn)
        const after = vm.work()
        if (measure) took.push({ steps: after.steps - before.steps, allocated: after.allocated - before.allocated })
        vm.call('view')
      }
    }
  }
  vm.measure(true)
  vm.load(modules, 'probe')
  vm.call('init', { pad_id: 'fold1', platform: 'android', capabilities: { chat_replica: true, end_row: true, ...(schema ? { device_schema_async: true } : {}), ...caps } })
  // A bundle taking over from another, as the hosts do it: init, restore, then the first view.
  if (saved !== undefined) { vm.call('restore', saved); vm.call('view') }
  vm.call('on_status', { state: 'connected' })
  // (The declaration is asked for by a timer of the bundle's own, at load.)
  if (schema) { run(); assert.ok(declare, 'the bundle asked for its tables without waiting') }
  if (schema === 'before') declare()
  vm.call('on_chat', { state: 'live' })
  vm.call('view')
  if (schema === 'after') declare()
  run()
  const rows = () => Object.fromEntries(device.query('SELECT name, body, bundle FROM screen_shown').map((r) => [r.name, { ...JSON.parse(r.body), bundle: r.bundle }]))
  const state = () => Object.fromEntries(device.query('SELECT name, value FROM view_state').map((r) => [r.name, r.value]))
  const connectDeviceList = () => { deviceListReady = true; vm.call('on_chat', { state: 'live' }) }
  return { vm, run, rows, took, replica, timers, views, db, state, fields, connectDeviceList }
}

// Every entry of a row, flattened, for searching.
const flat = (body) => {
  const out = []
  const walk = (list, path) => { for (const e of list ?? []) { out.push({ ...e, path }); if (e.bar) walk(e.bar, [...path, 'bar']); if (e.c) walk(e.c, [...path, e.h ?? e.nav ?? '']) } }
  walk(body.c, [])
  return out
}

await check('the chat is read as its sheet, a summary of the transcript and its controls; never every message', async () => {
  const h = await boot()
  h.run(3)
  const screen = h.rows().screen
  assert.ok(screen, 'a screen row was written')
  assert.equal(screen.bundle, 'abc123', 'the row names the bundle that drew it')
  assert.equal(screen.sheet, 'chat')
  const entries = flat(screen)
  const t = entries.find((e) => e.transcript !== undefined)
  assert.ok(t, 'the transcript is summarised')
  assert.ok(t.transcript > 0 && t.transcript <= MESSAGES, `${t.transcript} messages drawn`)
  assert.ok(t.total >= t.transcript, `${t.total} held, ${t.transcript} drawn`)
  assert.equal(t.newest.length, 3)
  assert.match(t.newest.at(-1).t, /Answer 399/)
  assert.equal(t.newest.at(-1).from, 'agent')
  assert.equal(t.newest.at(-1).id, 'a399', 'a message is named by the id the thread knows it by')
  assert.ok(!JSON.stringify(screen).includes('Owner message 10,'), 'an old message is not in the row')
  assert.ok(entries.some((e) => e.b === 'Settings' || e.id === 'jevons.settings'), 'the Settings button is there')
  assert.ok(JSON.stringify(screen).length < 16_000, `the row is ${JSON.stringify(screen).length} bytes`)
  h.vm.close()
})

await check('a topic chip is read by the badge it draws, with its full title beside it, never instead', async () => {
  const h = await boot()
  const chip = { type: 'zstack', id: 'topics.pick.t1', on_tap: true, label: 'Message to send: Waiting for you, waiting',
    children: [{ type: 'zstack', children: [{ type: 'hstack', children: [
      { type: 'text', text: 'Send?', lines: 1 }, { type: 'text', text: '▾', color: '#00000000' }] }] }] }
  const btn = { type: 'button', id: 'b', title: 'Turn on', label: 'Turn on notifications' }
  const meter = { type: 'drawing', id: 'usage.open', on_tap: true, label: 'Usage, 40 percent' }
  const got = JSON.parse(h.vm.call('read', { type: 'vstack', children: [chip, btn, meter] }))
  assert.deepEqual(got[0], { b: 'Send?', id: 'topics.pick.t1', say: 'Message to send: Waiting for you, waiting' })
  assert.deepEqual(got[1], { b: 'Turn on', id: 'b', say: 'Turn on notifications' })
  assert.deepEqual(got[2], { b: 'Usage, 40 percent', id: 'usage.open' }, 'a picture with no words is named by its label')
  h.vm.close()
})

await check('opening Settings is written at once, with where the owner is', async () => {
  const h = await boot()
  h.run(3)
  const before = h.vm.call('writes')
  h.vm.call('on_action', 'jevons.settings', null)
  h.vm.call('on_action', 'settings.section.connections', null)
  h.run(5)
  h.vm.call('view')
  const screen = h.rows().screen
  assert.equal(screen.sheet, 'jevonsSettings')
  assert.deepEqual(screen.settings, ['Settings', 'Connections'])
  assert.ok(JSON.stringify(screen).includes('Paired devices…'))
  assert.ok(h.vm.call('writes') - before <= 2, `${h.vm.call('writes') - before} writes for one change`)
  h.vm.call('on_action', 'devices.open', null)
  h.run(5)
  h.vm.call('view')
  const sheet = h.rows().screen
  assert.equal(sheet.sheet, 'devices')
  assert.ok(flat(sheet).some((e) => e.b === 'Revoke iPad'), JSON.stringify(sheet))
  h.vm.close()
})

await check('nothing changing writes nothing and asks for no timer; a reply being written is written at most every 5 s', async () => {
  const h = await boot()
  h.run(3)
  const settled = h.vm.call('writes')
  for (let i = 0; i < 30; i++) { h.vm.call('view'); h.run(2) }
  assert.equal(h.vm.call('writes'), settled, 'an unchanged screen is not written again')
  // Nothing changed asks for no timer: each one costs the host a whole view.
  h.vm.call('view')
  const timers = h.timers.length
  h.vm.call('view')
  assert.equal(h.timers.length, timers, 'an unchanged screen asked for a timer')
  let live = 'Working'
  const start = h.vm.call('writes')
  for (let i = 0; i < 30; i++) {
    live += ` w${i}`
    h.replica.set(page({ id: 'live', message_id: 'live', position: MESSAGES, from: 'agent', live: true, text: live }))
    h.vm.call('on_chat', { state: 'live' })
    h.vm.call('view')
    h.run(1, true)
  }
  const during = h.vm.call('writes') - start
  assert.ok(during <= 7, `${during} writes in 30 s of a reply being written`)
  h.run(5)
  assert.match(JSON.stringify(h.rows().screen), /w29/, 'the reply as it ended is written once it holds')
  h.vm.close()
})

await check('a change only of numbers waits five minutes; a change of words goes at once', async () => {
  const h = await boot()
  h.run(6)
  h.vm.call('meter', 'CPU 10%')
  h.vm.call('view')
  h.run(6)
  const start = h.vm.call('writes')
  for (let i = 0; i < 60; i++) { h.vm.call('meter', `CPU ${20 + i}%`); h.vm.call('view'); h.run(2) }
  const meters = h.vm.call('writes') - start
  assert.ok(meters <= 1, `${meters} writes in two minutes of a meter's numbers`)
  h.vm.call('meter', 'CPU busy')
  h.vm.call('view')
  h.run(6)
  h.vm.call('view')
  assert.equal(h.rows().screen.meter, 'CPU busy', 'a change of words is written within the gap')
  h.vm.close()
})

await check('reading the screen in each view stays within its measured cost on 400 messages', async () => {
  const h = await boot()
  h.run(6)
  const cost = (bare) => {
    h.vm.call('bare', bare)
    const before = h.vm.work()
    h.vm.call('view')
    const after = h.vm.work()
    return { steps: after.steps - before.steps, allocated: after.allocated - before.allocated }
  }
  const sample = () => { cost(false); const read = cost(false); const bare = cost(true); h.vm.call('bare', false); return { steps: read.steps - bare.steps, allocated: read.allocated - bare.allocated } }
  const chat = sample()
  h.vm.call('on_action', 'jevons.settings', null)
  h.vm.call('on_action', 'settings.section.connections', null)
  const settings = sample()
  // viewstate.sync after every event, with the device database there.
  const before = h.vm.work()
  h.vm.call('sync')
  const after = h.vm.work()
  const sync = { steps: after.steps - before.steps, allocated: after.allocated - before.allocated }
  console.log(`onscreen read: chat steps=${chat.steps} allocated=${chat.allocated}; settings steps=${settings.steps} allocated=${settings.allocated}; viewstate.sync steps=${sync.steps} allocated=${sync.allocated}`)
  for (const [name, got] of Object.entries({ chat, settings, sync })) {
    const [steps, bytes] = MEASURED[name]
    assert.ok(got.steps <= steps + STEP_MARGIN, `${name}: ${got.steps} steps, over ${steps + STEP_MARGIN}`)
    assert.ok(got.allocated <= bytes + BYTE_MARGIN, `${name}: ${got.allocated} bytes, over ${bytes + BYTE_MARGIN}`)
  }
  h.vm.close()
})

await check('where the owner is comes back after a restart: Settings on its page, a sheet over it, the cursor', async () => {
  const h = await boot()
  h.run(3)
  h.vm.call('on_action', 'jevons.settings', null)
  h.vm.call('on_action', 'settings.section.connections', null)
  assert.equal(h.state().settings, 'settings.section.connections', 'written straight through, with no timer')
  h.vm.call('on_action', 'devices.open', null)
  assert.equal(h.state().sheet, 'devices')
  // A restart: a new VM over the same device database.
  h.vm.close()
  const again = await boot({ db: h.db })
  const root = again.vm.call('view').root
  assert.equal(root.sheet?.id, 'devices', 'the sheet over Settings is open again')
  again.vm.call('on_action', 'devices.done', null)
  const settings = again.vm.call('view').root
  assert.equal(settings.sheet?.id, 'jevonsSettings')
  again.run(6)
  again.vm.call('view')
  assert.deepEqual(again.rows().screen.settings, ['Settings', 'Connections'], 'on the page it was on')
  assert.equal(again.state().sheet, '', 'closing the sheet is kept too')
  again.vm.call('on_action', 'jevons.settings.done', null)
  again.vm.call('on_action', 'chat.draft.focus', null)
  assert.equal(again.state().focus, 'chat.draft')
  assert.equal(again.state().settings, '')
  again.vm.close()
  const third = await boot({ db: h.db })
  third.run(3)
  assert.equal(third.vm.call('view').root.sheet?.id, 'chat')
  assert.ok(third.fields.some(([id, o]) => id === 'chat.draft' && o?.command === 'focus'), 'the cursor is given back')
  third.vm.close()
})

// Every fact of the view (viewstate.luau), put back by a new app and by a new bundle, on a host whose
// database opens late, with the replica told before it opens and after: what was kept is what the
// view says again once twelve quiet seconds have passed, and nothing is left waiting. A fact joins
// a scenario here when it is registered, or says below why this file cannot hold it.
const SCENARIOS = [
  { name: 'Settings on a page under the devices sheet', facts: ['settings', 'sheet'],
    arrange: (h) => { h.vm.call('on_action', 'jevons.settings', null); h.vm.call('on_action', 'settings.section.connections', null); h.vm.call('on_action', 'devices.open', null) } },
  { name: 'the cursor in the composer, with a selection', facts: ['focus', 'composer_range'],
    arrange: (h) => { h.vm.call('on_action', 'chat.draft', 'a café nearby'); h.vm.call('on_action', 'chat.draft.focus', null); h.vm.call('on_action', 'chat.draft.selection', { start: 2, end: 7, unit: 'utf8' }) } },
  { name: 'the attachment tray and the question about clearing', opts: { caps: { photo_library: true } }, facts: ['composer_tray', 'composer_clear_question'],
    arrange: (h) => { h.vm.call('on_action', 'chat.draft', 'Keep these words'); h.vm.call('on_action', 'chat.attach', null); h.vm.call('on_action', 'chat.clear', null) } },
  { name: 'Usage on its measure above the Mac panel', opts: { panels: true }, facts: ['layer.machine.panel', 'layer.usage.charts'],
    arrange: (h) => { h.vm.call('on_action', 'machine.open', null); h.vm.call('on_action', 'usage.open', null); h.vm.call('on_action', 'usage.tab.trend', null); h.vm.call('on_action', 'usagetrend.measure.tokens', null) } },
  { name: 'an open reply diff', opts: { extraReply: { id: 'edited', message_id: 'agent-edit', position: MESSAGES, from: 'agent', text: 'The door is green.', edited: true, original: 'The door is blue.' } }, facts: ['reply_diffs'],
    arrange: (h) => { h.vm.call('on_action', JSON.stringify(h.vm.call('view').root).match(/"id":"(chat\.edited\.\d+)"/)[1], null) } },
  { name: 'a topic confirmation', opts: { topics: true }, facts: ['topic_question'],
    arrange: ({ vm }) => {
      vm.call('on_action', 'topics.pick.walk', null)
      vm.call('view')
      vm.call('on_action', 'topics.option.walk#1', null)
      assert.ok(find(vm.call('view').root, 'topics.confirm.yes'))
    },
    verify: ({ vm }) => {
      assert.ok(find(vm.call('view').root, 'topics.confirm.yes'))
    } },
  { name: 'the hidden topic card and expanded strip', opts: { topics: true }, facts: ['topic_card', 'topic_strip'],
    arrange: ({ vm }) => {
      vm.call('on_action', 'topics.pick.walk', null)
      vm.call('on_action', 'topics.card.dismiss', null)
      vm.call('on_action', 'topics.chevron', null)
    } },
]
// Facts this file's pad cannot bring about, and where the same late opening is held for them.
const ELSEWHERE = {
  settings_child: 'needs a host that speaks (the voices list)',
  crop_edit: 'needs a picture on the message: composer_rules_test.mjs',
  scroll: 'its own checks below: the host places the row',
}
await check('every fact of the view comes back when the database opens late, before the replica and after it, in a new app and a new bundle', async () => {
  const names = (await boot()).vm.call('fact_names')
  const held = new Set([...SCENARIOS.flatMap((s) => s.facts), ...Object.keys(ELSEWHERE)])
  assert.deepEqual(names.filter((n) => !held.has(n)), [], 'a fact of the view that no scenario brings back')
  for (const s of SCENARIOS) {
    for (const how of ['restart', 'bundle']) {
      for (const schema of ['before', 'after']) {
        const first = await boot(s.opts)
        s.arrange(first)
        first.vm.call('view')
        const kept = first.state()
        for (const f of s.facts) assert.ok(kept[f], `${s.name}: ${f} was kept (${JSON.stringify(kept)})`)
        const saved = how === 'bundle' ? first.vm.call('save') : undefined
        first.vm.close()
        const next = await boot({ ...s.opts, db: first.db, saved, schema })
        next.run(12)
        next.vm.call('view')
        const where = `${s.name}, ${how}, database open ${schema} the replica`
        assert.equal(next.vm.call('view_waiting'), false, `${where}: something still waits to be put back`)
        for (const f of s.facts) assert.equal(next.state()[f], kept[f], `${where}: ${f}`)
        s.verify?.(next)
        next.vm.close()
      }
    }
  }
})

await check('focus waits for the composer to return even after Settings covered it for more than ten seconds', async () => {
  const db = new DatabaseSync(':memory:')
  const h = await boot({ db })
  h.vm.call('on_action', 'chat.draft.focus', null)
  h.vm.call('on_action', 'jevons.settings', null)
  h.vm.close()
  const again = await boot({ db })
  again.run(11)
  assert.ok(!again.fields.some(([id]) => id === 'chat.draft'), 'Settings still covers the composer')
  assert.equal(again.state().focus, 'chat.draft', 'the durable choice is still there')
  again.vm.call('on_action', 'jevons.settings.done', null)
  assert.ok(again.fields.some(([id, o]) => id === 'chat.draft' && o?.command === 'focus'), 'focus is restored when the composer returns')
  again.vm.close()
})

await check('bundle replacement waits for an unwritten view change', async () => {
  const faults = { viewWrite: false }
  const first = await boot({ faults })
  faults.viewWrite = true
  first.vm.call('on_action', 'jevons.settings', null)
  first.vm.call('on_action', 'settings.section.connections', null)
  assert.equal(first.state().settings, '')
  assert.throws(() => first.vm.call('save'), /The open view could not be saved yet/)
  faults.viewWrite = false
  assert.ok(first.vm.call('save'))
  assert.equal(first.state().settings, 'settings.section.connections')
  first.vm.close()
})

// The transcript's place (the "scroll" fact, chat.luau's TRANSCRIPT_PLACE):
// the host says where the reader stands once their scrolling settles, and is
// asked to put a row back at an offset after a restart.
function find(node, id) {
  if (!node || typeof node !== 'object') return null
  if (node.id === id) return node
  for (const v of Object.values(node)) {
    const hit = Array.isArray(v) ? v.map((c) => find(c, id)).find(Boolean) : (v && typeof v === 'object' ? find(v, id) : null)
    if (hit) return hit
  }
  return null
}

await check('a held-link menu still offers the same choice after a long shutdown', async () => {
  const first = await boot()
  const url = 'https://docs.example.com/plan'
  first.vm.call('on_link', { url, hold: true })
  assert.equal(find(first.vm.call('view'), 'linkMenu.host.1')?.text, 'docs.example.com')
  const { db } = first
  first.vm.close()
  db.exec('UPDATE link_menu SET at = at - 3600000')
  const again = await boot({ db })
  assert.equal(find(again.vm.call('view'), 'linkMenu.host.1')?.text, 'docs.example.com')
  assert.equal(db.prepare('SELECT COUNT(*) AS count FROM browse_request').get().count, 0)
  again.vm.call('on_action', 'linkmenu.close', null)
  assert.equal(db.prepare('SELECT COUNT(*) AS count FROM link_menu').get().count, 0)
  again.vm.close()
})

const transcript = (vm) => find(vm.call('view').root, 'chatTranscript')
// The row of the message the thread knows by id, as the transcript names it.
const rowOf = (vm, id) => {
  const t = transcript(vm)
  const rows = t.children.filter((r) => typeof r.id === 'string' && r.id.startsWith('chat.message.'))
  const hit = rows.find((r) => JSON.stringify(r).includes(`Answer ${id.slice(1)}.`) || JSON.stringify(r).includes(`Owner message ${id.slice(1)},`))
  return hit?.id
}
const PLACE = { scroll_place: true }

await check('the divider slot keeps the newest message in its own conversation', async () => {
  const h = await boot({ caps: PLACE })
  h.run(3)
  const conversation = transcript(h.vm).scroll_context
  h.vm.call('on_action', 'chatTranscript.place', { row: 'chat.topicline.slot', offset: 12, conversation })
  const before = h.state().scroll
  assert.equal(JSON.parse(before).message, 'i399')
  assert.equal(JSON.parse(before).offset, 0)

  h.replica.set({ ...page(), thread_id: 'another-conversation' })
  h.vm.call('on_chat', { state: 'live' })
  h.run(3)
  const next = transcript(h.vm).scroll_context
  assert.notEqual(next, conversation)
  h.vm.call('on_action', 'chatTranscript.place', { at_end: true, conversation })
  assert.equal(h.state().scroll, before, 'a delayed report from the old scroll has no effect')
  h.vm.call('on_action', 'chatTranscript.place', { row: 'chat.topicline.slot', offset: 12, conversation: next })
  assert.equal(JSON.parse(h.state().scroll).thread, 'another-conversation')
  h.vm.close()
})

await check('a reply diff reopens on the same message after restart', async () => {
  const extraReply = { id: 'edited', message_id: 'agent-edit', position: MESSAGES, from: 'agent',
    text: 'The door is green.', edited: true, original: 'The door is blue.' }
  const root = h => JSON.stringify(h.vm.call('view').root)
  const marker = h => root(h).match(/"id":"(chat\.edited\.\d+)"/)[1]
  const first = await boot({ extraReply })
  first.vm.call('on_action', marker(first), null)
  assert.match(root(first), /"text":"blue\."[^}]*"strike":true|"strike":true[^}]*"text":"blue\."/)
  assert.equal(JSON.parse(first.state().reply_diffs).open.edited, true)
  first.vm.close()

  const reopened = await boot({ db: first.db, extraReply })
  assert.match(root(reopened), /"text":"blue\."[^}]*"strike":true|"strike":true[^}]*"text":"blue\."/)
  reopened.vm.call('on_action', marker(reopened), null)
  assert.equal(reopened.state().reply_diffs, '')
  reopened.vm.close()
})

await check('the Usage tab and measure return above the Mac panel, and Back reveals the panel', async () => {
  const first = await boot({ panels: true })
  first.vm.call('on_action', 'machine.open', null)
  first.vm.call('on_action', 'usage.open', null)
  first.vm.call('on_action', 'usage.tab.trend', null)
  first.vm.call('on_action', 'usagetrend.measure.tokens', null)
  assert.equal(find(first.vm.call('view').root, 'usagetrend.measure.tokens').style, 'prominent')
  first.vm.close()

  const again = await boot({ db: first.db, panels: true })
  let root = again.vm.call('view').root
  assert.equal(find(root, 'usagetrend.measure.tokens').style, 'prominent')
  assert.equal(find(root, 'machine.dismiss'), null)
  again.vm.call('on_key', { kind: 'escape' })
  root = again.vm.call('view').root
  assert.ok(find(root, 'machine.dismiss'))
  assert.equal(find(root, 'usage.dismiss'), null)
  again.vm.close()
})

await check('a composer selection returns with its draft and never applies to another revision', async () => {
  const first = await boot()
  first.vm.call('on_action', 'chat.draft', 'a café nearby')
  first.vm.call('on_action', 'chat.draft.selection', { start: 2, end: 7, unit: 'utf8' })
  assert.match(first.state().composer_range, /^\d+:2:7:onscreen$/)
  first.vm.close()

  const restarted = await boot({ db: first.db })
  const box = find(restarted.vm.call('view').root, 'chat.draft')
  assert.equal(box.value, 'a café nearby')
  assert.deepEqual(box.selection, { start: 2, end: 7, unit: 'utf8' })
  restarted.vm.close()

  first.db.prepare("UPDATE thread_draft SET rev = rev + 1, text = ? WHERE thread_id = ?").run('other words here', 'onscreen')
  const changed = await boot({ db: first.db })
  const next = find(changed.vm.call('view').root, 'chat.draft')
  assert.equal(next.value, 'other words here')
  assert.equal(next.selection, undefined)
  changed.vm.close()
})

await check('restart restores the attachment tray and asks again before clearing the draft', async () => {
  const caps = { photo_library: true }
  const first = await boot({ caps })
  first.vm.call('on_action', 'chat.draft', 'Keep these words')
  first.vm.call('on_action', 'chat.attach', null)
  first.vm.call('on_action', 'chat.clear', null)
  assert.ok(find(first.vm.call('view').root, 'chat.attach.photos'))
  assert.ok(find(first.vm.call('view').root, 'chat.clear.yes'))
  first.vm.close()

  const restarted = await boot({ caps, db: first.db })
  const root = restarted.vm.call('view').root
  assert.ok(find(root, 'chat.attach.photos'))
  assert.ok(find(root, 'chat.clear.yes'))
  assert.equal(find(root, 'chat.draft').value, 'Keep these words')
  restarted.vm.call('on_action', 'chat.clear.no', null)
  restarted.vm.call('on_key', { kind: 'escape' })
  assert.equal(restarted.state().composer_clear_question, '')
  assert.equal(restarted.state().composer_tray, '')
  restarted.vm.close()
})

await check('an interrupted revoke question waits for its device and requires a fresh decision', async () => {
  const first = await boot()
  first.vm.call('on_action', 'devices.open', null)
  first.vm.call('on_action', 'devices.revoke.pad1', null)
  assert.equal(first.state().sheet, 'devices:pad1')
  first.vm.close()

  const restarted = await boot({ db: first.db, deviceListReady: false })
  restarted.run(11)
  assert.equal(restarted.vm.call('view').root.sheet?.id, 'devices')
  assert.equal(restarted.state().sheet, 'devices:pad1')
  restarted.connectDeviceList()
  assert.ok(find(restarted.vm.call('view').root, 'devices.sure.pad1'))
  assert.equal(first.db.prepare('SELECT COUNT(*) AS n FROM revoke_request').get().n, 0)
  restarted.vm.close()

  const dismissed = await boot({ db: first.db, deviceListReady: false })
  dismissed.vm.call('on_action', 'devices.done', null)
  dismissed.connectDeviceList()
  assert.equal(dismissed.vm.call('view').root.sheet?.id, 'chat')
  assert.equal(dismissed.state().sheet, '')
  dismissed.vm.close()
})

await check('where the owner was reading in the transcript is kept, and comes back after a restart', async () => {
  const db = new DatabaseSync(':memory:')
  const h = await boot({ db, caps: PLACE })
  h.run(3)
  const t = transcript(h.vm)
  assert.equal(t.on_place, true, 'the host is asked to say where the reader stands')
  assert.equal(t.place, undefined, 'and asked for no place with nothing kept')
  h.vm.call('on_action', 'chatTranscript.place', { at_end: true })
  assert.equal(h.state().scroll, '', 'at the end is kept as ""')
  const row = rowOf(h.vm, 'a371')
  assert.ok(row, 'a371 has a row')
  // The owner scrolls up, and stops at several places; each stop is one write.
  const before = h.vm.call('kept_writes')
  const kept = () => Number(h.db.prepare("SELECT count(*) AS n FROM view_state WHERE name = 'scroll'").get().n)
  let stops = 0
  for (const [id, offset] of [['a391', -12], ['a385', 0], ['q380', -200], ['a371', -40]]) {
    h.vm.call('on_action', 'chatTranscript.place', { row: rowOf(h.vm, id), offset })
    stops += 1
  }
  const placed = JSON.parse(h.state().scroll)
  assert.equal(placed.message, 'i371', 'the message at the top of the view is kept by the id the thread knows it by')
  assert.equal(placed.offset, -40)
  assert.equal(placed.thread, 'onscreen')
  assert.equal(placed.position, 371)
  // The same place said again (a message arriving while the reader is held) writes nothing.
  const atRest = h.db.prepare("SELECT at FROM view_state WHERE name = 'scroll'").get().at
  for (let i = 0; i < 10; i++) h.vm.call('on_action', 'chatTranscript.place', { row, offset: -40 })
  assert.equal(h.db.prepare("SELECT at FROM view_state WHERE name = 'scroll'").get().at, atRest, 'the same place is not written again')
  assert.equal(kept(), 1)
  const writes = h.vm.call('kept_writes') - before
  console.log(`scroll place: ${stops} settled stops and 10 repeats, ${writes} view_state writes`)
  assert.equal(writes, stops, 'one write for each place the reader settled at, none for a place said again')
  h.vm.close()

  // A restart: the transcript is asked to put that message back where it was.
  const again = await boot({ db, caps: PLACE })
  again.run(3)
  const ask = transcript(again.vm).place
  assert.ok(ask, 'a place is asked for once the conversation is there')
  assert.equal(ask.row, rowOf(again.vm, 'a371'), 'the same message, by its row in this bundle')
  assert.equal(ask.offset, -40)
  assert.equal(typeof ask.token, 'number')
  assert.equal(JSON.parse(again.state().scroll).message, 'i371', 'what is kept is not written over while it is put back')
  // The host carries it out and says where the reader now stands: the ask goes.
  again.vm.call('on_action', 'chatTranscript.place', { row: ask.row, offset: -40 })
  assert.equal(transcript(again.vm).place, undefined, 'the ask is carried out once')
  assert.equal(JSON.parse(again.state().scroll).message, 'i371')
  // Back at the end, the end is kept.
  again.vm.call('on_action', 'chatTranscript.place', { at_end: true })
  assert.equal(again.state().scroll, '')
  again.vm.close()
  const third = await boot({ db, caps: PLACE })
  third.run(3)
  assert.equal(transcript(third.vm).place, undefined, 'at the end, nothing is asked: the transcript opens at its end')
  third.vm.close()
})

// A new bundle taking over in place (an OTA bundle publish: no restart). The host keeps its
// transcript and remembers the last `to_end_token` it saw, so any other value is an ask to jump to
// the end. (The owner, 2026-12-24: "the view scrolled to the bottom spontaneously".)
// Every `*_token` in a view, by node id: a host acts on a change of one, so a new bundle may change
// none it was not asked to. (on_end_token only asks the host to say where it stands again.)
const tokens = (node, out = {}) => {
  if (node && typeof node === 'object') {
    for (const [k, v] of Object.entries(node)) {
      if (k.endsWith('_token') && k !== 'on_end_token') out[`${node.id}.${k}`] = v
      else tokens(v, out)
    }
  }
  return out
}
const messageRows = (vm) => transcript(vm).children.map((r) => r.id).filter((id) => typeof id === 'string' && id.startsWith('chat.message.'))
for (const [name, taps] of [['with no tap before it', 0], ['after the owner had tapped scroll-to-end', 2]]) {
  await check('a new bundle taking over in place asks for no scroll, ' + name, async () => {
    const db = new DatabaseSync(':memory:')
    let h = await boot({ db, caps: PLACE })
    h.run(3)
    // What the host last saw of each token it acts on a change of.
    let seen = transcript(h.vm).to_end_token
    for (let i = 0; i < taps; i++) {
      h.vm.call('on_action', 'chat.toend', null)
      assert.notEqual(transcript(h.vm).to_end_token, seen, 'a tap is a new ask')
      seen = transcript(h.vm).to_end_token
    }
    // The owner scrolls up and reads; the host says so.
    const row = rowOf(h.vm, 'a371')
    h.vm.call('on_action', 'chatTranscript.end', { at_end: false, following: false })
    h.vm.call('on_action', 'chatTranscript.place', { row, offset: -40 })
    const rows = messageRows(h.vm)
    // Two reloads running: the second takes over from a bundle that itself took over.
    const held = tokens(h.vm.call('view').root)
    for (const reload of [1, 2]) {
      const saved = h.vm.call('save')
      h.vm.close()
      h = await boot({ db, caps: PLACE, saved })
      const t = transcript(h.vm)
      // (A host that is sent no token keeps the one it has.)
      assert.ok(t.to_end_token === undefined || t.to_end_token === seen, `reload ${reload}: to_end_token ${t.to_end_token}, the host last saw ${seen}: that scrolls to the end`)
      assert.deepEqual(messageRows(h.vm), rows, 'the rows keep their names, so the host holds the one being read')
      for (const [key, value] of Object.entries(tokens(h.vm.call('view').root))) {
        assert.equal(value, held[key], `reload ${reload}: ${key} changed with no tap`)
      }
      assert.equal(t.place, undefined, 'a host that kept its transcript is not moved')
      h.vm.call('on_action', 'chatTranscript.end', { at_end: false, following: false })
      h.vm.call('on_action', 'chatTranscript.place', { row, offset: -40 })
      h.run(3)
      assert.equal(transcript(h.vm).place, undefined)
      assert.equal(JSON.parse(h.state().scroll).message, 'i371', 'where the owner reads is still kept')
    }
    // Their next tap on the button still goes to the end.
    h.vm.call('on_action', 'chat.toend', null)
    const after = transcript(h.vm).to_end_token
    assert.equal(typeof after, 'number')
    assert.notEqual(after, seen, 'a tap after a reload is a new ask')
    h.vm.close()
  })
}

// The bundle before this one did not say what token its host last saw: none is sent, so the host
// keeps what it has, and the next tap still asks.
await check('a new bundle taking over from one that kept no token asks for no scroll', async () => {
  const db = new DatabaseSync(':memory:')
  let h = await boot({ db, caps: PLACE })
  h.run(3)
  const saved = h.vm.call('save')
  h.vm.close()
  delete saved.chat.to_end_token
  h = await boot({ db, caps: PLACE, saved })
  assert.equal(transcript(h.vm).to_end_token, undefined)
  h.vm.call('on_action', 'chat.toend', null)
  assert.ok(transcript(h.vm).to_end_token > 1e12, 'a tap asks, with a number no host has seen')
  h.vm.close()
})

// Settings on its page, the cursor, and the chosen card come through the same reload.
await check('a new bundle taking over in place keeps Settings, its page and the cursor', async () => {
  const db = new DatabaseSync(':memory:')
  let h = await boot({ db, caps: PLACE })
  h.run(3)
  h.vm.call('on_action', 'chat.draft.focus', null)
  h.vm.call('on_action', 'jevons.settings', null)
  h.vm.call('on_action', 'settings.section.connections', null)
  h.run(1)
  const kept = h.state()
  assert.ok(kept.settings !== undefined && kept.settings !== '', JSON.stringify(kept))
  const saved = h.vm.call('save')
  h.vm.close()
  h = await boot({ db, caps: PLACE, saved })
  h.run(1)
  assert.deepEqual(h.state(), kept, 'nothing is written over')
  assert.equal(h.rows && JSON.stringify(h.vm.call('view').root).includes('jevons.settings.done'), true, 'Settings is still open')
  h.vm.call('on_action', 'jevons.settings.done', null)
  h.run(1)
  assert.ok(h.fields.some(([id]) => id === 'chat.draft'), 'and the cursor comes back once the field is on screen')
  h.vm.close()
})

// A host builds the transcript afresh when another screen takes the chat's place, at its end.
await check('the reader comes back to their place after Settings, and at the end stays at the end', async () => {
  const h = await boot({ caps: PLACE })
  h.run(3)
  const visit = () => {
    h.vm.call('on_action', 'jevons.settings', null)
    assert.equal(transcript(h.vm), null, 'Settings takes the transcript\'s place')
    h.vm.call('on_action', 'jevons.settings.done', null)
    return transcript(h.vm).place
  }
  h.vm.call('on_action', 'chatTranscript.place', { at_end: true })
  assert.equal(visit(), undefined, 'at the end, nothing is asked')
  const row = rowOf(h.vm, 'a371')
  h.vm.call('on_action', 'chatTranscript.place', { row, offset: -40 })
  const ask = visit()
  assert.deepEqual([ask?.row, ask?.offset], [row, -40], 'asked to put the reader back')
  assert.equal(JSON.parse(h.state().scroll).message, 'i371')
  h.vm.call('on_action', 'chatTranscript.place', { row, offset: -40 })
  assert.equal(transcript(h.vm).place, undefined, 'once')
  assert.notEqual(visit().token, ask.token, 'and again at the next visit')
  h.vm.close()
})

await check('a message that is no longer shown gives way to the nearest one, and the owner is told', async () => {
  const db = new DatabaseSync(':memory:')
  const h = await boot({ db })
  h.run(3)
  h.vm.close()
  // Kept while reading q10, which the transcript no longer shows (only the newest are drawn).
  db.prepare("INSERT INTO view_state(name, value, at) VALUES('scroll', ?, 1)").run(JSON.stringify({ thread: 'onscreen', message: 'i10', position: 10, offset: -30 }))
  const again = await boot({ db, caps: PLACE })
  again.run(3)
  const t = transcript(again.vm)
  const first = t.children.find((r) => typeof r.id === 'string' && r.id.startsWith('chat.message.'))
  assert.equal(t.place?.row, first.id, 'the oldest message shown is the nearest')
  assert.equal(t.place.offset, 0, 'at its top')
  assert.match(JSON.stringify(again.vm.call('view').root), /no longer shown/, 'the owner is told it is not the message they were reading')
  again.vm.close()
  // Another conversation's place is not put on this one.
  db.prepare("UPDATE view_state SET value = ? WHERE name = 'scroll'").run(JSON.stringify({ thread: 'other', message: 'i371', offset: 0 }))
  const third = await boot({ db, caps: PLACE })
  third.run(3)
  assert.equal(transcript(third.vm).place, undefined)
  third.vm.close()
})

await check('a host that cannot place a scroll is asked for nothing, and the rest is still put back', async () => {
  const db = new DatabaseSync(':memory:')
  const h = await boot({ db })
  h.run(3)
  db.prepare("INSERT INTO view_state(name, value, at) VALUES('scroll', ?, 1)").run(JSON.stringify({ thread: 'onscreen', message: 'i371', offset: -30 }))
  h.vm.close()
  const again = await boot({ db })
  again.run(3)
  const t = transcript(again.vm)
  assert.equal(t.place, undefined)
  assert.equal(t.on_place, undefined)
  again.vm.close()
})

await check('the very top of the transcript (a row that is no message) is kept as the oldest message', async () => {
  const h = await boot({ caps: PLACE })
  h.run(3)
  h.vm.call('on_action', 'chatTranscript.place', { row: 'vstack.0', offset: 0 })
  const first = transcript(h.vm).children.find((r) => typeof r.id === 'string' && r.id.startsWith('chat.message.'))
  const kept = JSON.parse(h.state().scroll)
  assert.equal(kept.offset, 0)
  const n = Number(kept.message.slice(1))
  assert.ok(JSON.stringify(first).includes(n % 2 ? `Answer ${n}.` : `Owner message ${n},`), `${kept.message} is the oldest shown`)
  h.vm.close()
})

if (failed) { console.log(`onscreen: ${failed} failed`); process.exit(1) }
console.log('onscreen: ok')
