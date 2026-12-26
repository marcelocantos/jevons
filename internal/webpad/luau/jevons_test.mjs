// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM as createBareVM, LuauFn } from '../app/vm.js'
import { declaredNames, under } from './policy.mjs'
import { conversationReplica, deviceFacts, threadRows } from './replica.mjs'

const dir = new URL('../../padmod/bundle/', import.meta.url)
const all = {}
for (const f of readdirSync(dir)) {
  if (f.endsWith('.luau')) all[f.slice(0, -'.luau'.length)] = readFileSync(new URL(f, dir), 'utf8')
}

// The conversation is the service's rows (replica.mjs). Journeys here were written as a read of
// the thread, answered with a page: the read is kept among a host's requests as a marker once the
// chat has asked the rows, and answering it (vm.invoke(marker, true, page, 200)) writes the page's
// rows and tells the app the replica changed. Anything but a page is a replica that cannot be read.
const READ = Symbol('the thread, as of now')
// A question of the conversation's own tables (a host that answers others itself passes these on).
const CONVERSATION = /FROM (thread|message|voice_settings|conversation|landing)\b/
// The chat replica's topic tables as the service writes them (topic_source, topic_selected, topic),
// built from topics given as the agent's own JSON: for a test that feeds the strip from a host
// stub instead of a database. Undefined for any other question.
function topicReplica(sql, topics, { version = 'v1', focus = '' } = {}) {
  const text = String(sql)
  if (text.includes('FROM topic_source')) return [{ configured: 1, version: String(version), error: '', snooze_options: '[]', focus, icons: '{}', links: '{}' }]
  if (text.includes('FROM topic_selected')) return [{ topic_id: '', at: 0, how: '' }]
  if (text.includes('FROM topic ORDER BY')) {
    return topics.map((t, i) => ({
      pk: i + 1, id: t.id, ord: i, badge: t.badge ?? '', title: t.title, state: t.state, summary: t.summary ?? '', ask: t.ask ?? '',
      ask_hash: t.ask_hash ?? '', options: JSON.stringify(t.options ?? []), detail: t.detail ?? '', answered_hash: t.answered_hash ?? '',
      snoozed_until: t.snoozed_until ?? 0, icon: t.icon ?? '', links: JSON.stringify(t.links ?? []), asks: 'null', thread: '', repo: '',
      push_key: '', needs: '', fallback: 'null', secret: 'null', snoozed_at: 0, kind: t.kind ?? '', answer_problem: '', purpose: '',
      ephemeral: 0, action: '', severity: '', raised_at: 0,
    }))
  }
  if (text.includes('FROM topic LIMIT 0')) return []
  return undefined
}
async function createVM(options) {
  // (Every host has the chat replica.)
  const vm = await createBareVM({ ...options, hostNames: [...new Set([...options.hostNames, 'chat_info', 'chat_query'])] })
  const invoke = vm.invoke.bind(vm)
  vm.invoke = (ref, ...r) => {
    if (!ref || ref[READ] === undefined) return invoke(ref, ...r)
    const [ok, body] = r
    ref[READ](ok ? body : 'not a page')
    return vm.call('on_chat', { state: 'live' })
  }
  return vm
}

const requireRE = /require\s*(?:\(\s*|,\s*)?"([a-z][a-z0-9_]*)"/g
function closure(entry) {
  const out = {}
  const queue = [entry]
  while (queue.length) {
    const name = queue.shift()
    if (out[name] !== undefined || all[name] === undefined) continue
    out[name] = all[name]
    for (const m of all[name].matchAll(requireRE)) queue.push(m[1])
  }
  return out
}

const shipped = { ...all }
all.exchange = "return { request = host.request, flush = function() end }"
const DRAWING = ['main', 'chrome', 'render', 'tools', 'arrange', 'view3d', 'kinematics', 'docs', 'push', 'replica', 'paper', 'undo', 'text']

let failures = 0
// The device's wall clock is Date.now (the VM's os.time reads it). A check that moves it (a
// fixture whose time passes, a clock set wrong) leaves it as it found it.
const trueNow = Date.now
async function check(name, fn) {
  try {
    await fn()
    console.log(`ok    ${name}`)
  } catch (e) {
    failures++
    console.log(`FAIL  ${name}\n      ${e && e.stack ? e.stack.split('\n').slice(0, 6).join('\n      ') : e}`)
  } finally {
    Date.now = trueNow
  }
}

const HostNames = ['request', 'refresh', 'after', 'cancel', 'invalidate', 'event', 'keyboard',
  'viewport', 'pan', 'pref', 'set_pref', 'open_connection', 'now', 'log', 'pencil', 'connection',
  'retry', 'screen', 'set_daemon_token', 'clipboard', 'measure_text', 'pair', 'unpair',
  'watch', 'open', 'can_open', 'journal',
  'set_journal', 'facts', 'permission', 'capture_keys', 'haptic', 'measure', 'field', 'audio', 'stop_listening', 'stop_audio', 'stop_speaking', 'device_schema', 'device_exec', 'device_query']

// The Mac's recognition capability row (internal/service/voicefacts.go), and the app told the
// replica changed.
function recognition(state, vm, value) {
  state.replica.db.prepare(`INSERT INTO capability (name, available, reason, back_at, value) VALUES ('recognition', ?, '', 0, ?)
    ON CONFLICT(name) DO UPDATE SET available = excluded.available, value = excluded.value`).run(value.available ? 1 : 0, JSON.stringify(value))
  vm.call('on_chat', { state: 'live' })
}

function makeHost(state) {
  let timer = 0
  const facts = deviceFacts()
  state.replica = facts.replica
  state.facts = facts
  let told = false
  const tell = threadRows(facts.replica, () => { told = true })
  const reading = () => {
    const marker = { [READ]: tell }
    state.requests.push(['GET', '/v1/thread', undefined, marker])
  }
  return (name, args) => {
    if (name.startsWith('device_')) return facts.host[name](...args)
    switch (name) {
      case 'chat_info': return told ? { state: 'live', seq: 1 } : { state: 'connecting', seq: 0 }
      case 'chat_query':
        // (The first time the chat asks for the thread is the read these journeys answer.)
        if (CONVERSATION.test(String(args[0])) && !state.requests.some((r) => r[3] && r[3][READ])) reading()
        return facts.host.chat_query(...args)
      case 'now': return Date.now() / 1000 + (state.skew ?? 0)
      case 'viewport': return { scale: 1, rotation: 0, x: 0, y: 0, width: 900, height: 1000 }
      case 'screen': return { width: state.width ?? 900, height: 1000, safe: { top: 24, leading: 0, bottom: 20, trailing: 0 } }
      case 'connection': return { url: 'https://example.invalid', failed: false, has_token: false, has_pad_token: state.paired }
      case 'measure_text': {
        const size = (args[1] && args[1].size) || 16
        return { width: String(args[0]).length * size * 0.55, height: size * 1.2 }
      }
      case 'retry': state.retries = (state.retries ?? 0) + 1; return null
      case 'after': return ++timer
      case 'request': state.requests.push(args); return null
      case 'open': state.opens?.push(args[0]); return null
      // The host pairs (Pairing.java, Pairing.swift): it is told by which way, never a code.
      case 'pair': (state.pairs ??= []).push({ via: args[0].via, asked: args[0], done: args[1], stored: args[2] }); return null
      case 'unpair': state.paired = false; return true
      case 'pref': return state.prefs[args[0]] ?? null
      case 'set_pref': state.prefs[args[0]] = args[1]; return null
      case 'log': state.logs.push(String(args[0])); return null
      default: return null
    }
  }
}

// An unpaired app first tries to pair as one of the owner's tailnet devices;
// a 404 says this service does not, and the code sheet follows.
function declineTailnet(vm, state) {
  for (const p of state.pairs ?? []) {
    if (p.via === 'tailnet' && !p.answered) refusePair(vm, p, 404)
  }
}
const pairBy = (state, via) => (state.pairs ?? []).findLast((p) => p.via === via && !p.answered)
// What the host says of a pairing, whole: the token is in use before Luau hears of it.
function acceptPair(vm, state, p, id, name) {
  p.answered = true
  state.paired = true
  vm.invoke(p.done, { status: 'paired', device: { id, name } })
}
function refusePair(vm, p, http, reason = '') {
  p.answered = true
  vm.invoke(p.done, { status: 'failed', http, reason })
}
// What the owner types is the host's: Luau hears that the field is filled.
function typeCode(vm) {
  vm.call('on_action', 'pairing.code', true)
  vm.call('on_action', 'pairing.submit')
}

function find(node, id) {
  if (!node || typeof node !== 'object') return null
  if (node.id === id) return node
  for (const v of Object.values(node)) {
    const hit = Array.isArray(v) ? v.map((x) => find(x, id)).find(Boolean) : (typeof v === 'object' ? find(v, id) : null)
    if (hit) return hit
  }
  return null
}

await check('every foreground view withdraws a covered watch and returning cannot restart it', async () => {
  for (const cover of ['call', 'sheet']) {
    const state = { requests: [], prefs: {}, logs: [], paired: true }
    const base = makeHost(state)
    let calling = false
    const vm = await createVM({
      hostNames: [...HostNames, 'owner_call', 'request_id', 'system_ui'],
      host: (name, args) => {
        if (name === 'owner_call') return { id: 'call-1', answered: calling, locked: true }
        if (name === 'request_id') return 'test-watch'
        if (name === 'permission') return vm.invoke(args[2], { state: 'granted' })
        return base(name, args)
      },
    })
    vm.load({ ...closure('jevons'), probe: `
      local app = require("jevons")
      local pairing = require("pairing")
      local sheet = pairing.sheet
      function app.cover(active)
        pairing.sheet = if active then function() return { id = "test-cover", node = { type = "navigation", title = "Cover", children = {} } } end else sheet
      end
      return app
    ` }, 'probe')
    try {
      vm.call('init', { platform: 'android', capabilities: { camera_view: true, permission: true } })
      vm.call('on_status', { state: 'connected' })
      vm.invoke(state.requests.find(r => r[1] === '/v1/thread')[3], true,
        { configured: true, thread_id: 'thread-1', messages: [], next: -1 }, 200)
      vm.call('on_action', 'watch.open')
      vm.call('view')
      vm.call('on_action', 'watch.start', null, 'gesture')
      assert.ok(find(vm.call('view'), 'watch.camera'), 'the watch started')
      if (cover === 'call') calling = true
      else vm.call('cover', true)
      assert.ok(find(vm.call('view'), cover === 'call' ? 'ownerCallScreen' : 'test-cover'))
      const row = state.facts.host.device_query("SELECT state, ended_by, image FROM camera_watch WHERE name = 'watch'")[0]
      assert.deepEqual({ ...row }, { state: 'off', ended_by: 'covered', image: '' }, cover)
      calling = false
      vm.call('cover', false)
      vm.call('on_action', 'watch.camera.ready')
      assert.equal(find(vm.call('view'), 'watch.camera'), null, cover)
    } finally {
      vm.close()
    }
  }
})

await check('the Jevons bundle is only what its entry requires, and no drawing module', () => {
  const mods = closure('jevons')
  for (const name of ['jevons', 'chat', 'turn', 'doubts', 'topics', 'voice', 'pairing', 'state', 'overlay', 'system', 'secrets']) {
    assert.ok(mods[name], `the Jevons bundle has ${name}`)
  }
  for (const name of DRAWING) assert.equal(mods[name], undefined, `the Jevons bundle must not have ${name}`)
})

await check('only an accepted VM declares its own loaded bundle, once per load', async () => {
  const base = makeHost({ requests: [], prefs: {}, logs: [] })
  const writes = []
  const host = (name, args) => {
    if (name === 'pad_state' && args[0] === 'running_bundle') {
      writes.push(args[1])
      return true
    }
    return base(name, args)
  }
  for (const hash of ['1111111111111111', '2222222222222222']) {
    const vm = await createVM({hostNames:[...HostNames,'pad_state'],host})
    vm.load({...shipped, bundle_hash: 'return "' + hash + '"'}, 'jevons')
    const before = writes.length
    vm.call('init', {pad_id:'lab',platform:'android'})
    vm.call('restore', null)
    vm.call('view')
    assert.equal(writes.length, before)
    vm.call('on_status', {state:'connecting'})
    vm.call('on_status', {state:'connected'})
    assert.equal(writes.length, before + 1)
    assert.equal(writes.at(-1).hash, hash)
    assert.ok(writes.at(-1).loaded_at > 1e12)
  }
})

await check('the shipped entry reads chat locally and posts settings through device rows', async () => {
  const state = { requests: [], prefs: {}, logs: [], paired: true }
  const base = makeHost(state), rows = new Map(), callbacks = []
  const replica = conversationReplica({
    configured:true, thread_id:'scratch', title:'Overseer', messages:[{id:'a1', position:1, from:'agent', text:'Reading from the journal.'}], next:1,
  })
  let ids = 0
  const host = (name, args) => {
    if (name === 'request_id') return 'id-' + ++ids
    if (name === 'pad_state') { rows.set(args[0], args[1]); return true }
    if (name === 'chat_info') return { state:'live' }
    if (name === 'chat_query') {
      if (replica.owns(args[0])) return replica.query(args[0], args[1])
      return []
    }
    if (name === 'after' && !args[0]) callbacks.push(args[1])
    return base(name, args)
  }
  const vm = await createVM({hostNames:[...HostNames,'chat_info','request_id','chat_query','pad_state'],host})
  vm.load(shipped, 'jevons')
  vm.call('init', {pad_id:'lab',platform:'android',capabilities:{chat_replica:true,speech_hosted:true}})
  vm.call('on_status', {state:'connected'})
  vm.call('view')
  for (let i = 0; callbacks.length && i < 12; i++) vm.invoke(callbacks.shift())
  const tree = vm.call('view')
  assert.match(JSON.stringify(tree), /Reading from the journal/)
  assert.equal(find(tree.root.sheet.node, 'active.open').children[0].text, 'Jevons')
  assert.ok([...rows.values()].every(r => !r?.path?.startsWith('/v1/usage')))
  assert.equal(state.requests.length, 0)
  vm.call('on_status', {state:'pairing_required'})
  declineTailnet(vm, state)
  assert.ok(find(vm.call('view'), 'pairing.code'))
  vm.close()
})

await check('a cold 401 replaces the unpaired chat and pairing opens the conversation', async () => {
  const state = { requests: [], prefs: {}, logs: [], paired: false }
  const base = makeHost(state), post = []
  const replica = conversationReplica({configured:true,thread_id:'scratch',title:'Overseer',messages:[{id:'i',from:'agent',position:0,text:'Paired chat ready.'}],next:0})
  const host = (name, args) => {
    if (name === 'request_id') return 'r-' + ++state.count
    if (name === 'after' && !args[0]) post.push(args[1])
    if (name === 'chat_info') return { state:'live' }
    if (name === 'chat_query') return replica.owns(args[0]) ? replica.query(args[0], args[1]) : []
    return base(name, args)
  }
  state.count = 0
  const vm = await createVM({hostNames:[...HostNames,'chat_info','request_id','chat_query','pad_state'],host})
  vm.load(shipped, 'jevons')
  vm.call('init', {pad_id:'lab', platform:'ios', capabilities:{chat_replica:true}})
  vm.call('view')
  vm.call('on_status', {state:'pairing_required'})
  declineTailnet(vm, state)
  const field = find(vm.call('view'), 'pairing.code')
  assert.equal(field.type, 'secret_field', 'the host keeps what is typed')
  assert.equal(field.value, undefined)
  vm.call('on_action','pairing.submit')
  assert.match(find(vm.call('view'), 'pairingError').text, /Enter the code/)
  assert.equal(pairBy(state, 'field'), undefined, 'an empty field asks for no pairing')
  vm.call('on_action', 'pairing.code', true)
  vm.call('on_status', {state:'pairing_required'})
  assert.ok(find(vm.call('view'),'pairing.code'), 'a late 401 leaves the field, and what the host holds in it')
  vm.call('on_action','pairing.submit')
  assert.deepEqual(pairBy(state, 'field').asked, { via: 'field' })
  acceptPair(vm, state, pairBy(state, 'field'), 'lab', 'Test')
  vm.call('on_status',{state:'connected'})
  vm.call('view')
  for (let i=0; post.length && i<12; i++) vm.invoke(post.shift())
  const tree = vm.call('view')
  assert.match(JSON.stringify(tree), /Paired chat ready/)
  assert.equal(find(tree.root.sheet.node, 'active.open').children[0].text, 'Jevons')
  vm.close()
})

// 🎯T1461: on a freshly wiped Android device the Keystore takes about half a second to store
// the token, and the pad stops a handler after 250 ms. Storing the token is a host call that
// answers through a callback, so the handler never waits for the Keystore. The host stores it; the
// module is told of the pairing first, and how the Keystore answered later.
const WATCHDOG = 'module exceeded its execution time limit'

async function pairingSheetVM(state, hostFor) {
  const base = makeHost(state)
  const host = (name, args) => hostFor(name, args) ?? base(name, args)
  const vm = await createVM({ hostNames: [...HostNames, 'chat_info', 'request_id', 'chat_query', 'pad_state'], host })
  vm.load(shipped, 'jevons')
  vm.call('init', { pad_id: 'lab', platform: 'android', capabilities: { chat_replica: true } })
  vm.call('view')
  vm.call('on_status', { state: 'pairing_required' })
  declineTailnet(vm, state)
  typeCode(vm)
  return vm
}

await check('the host pairs without waiting for the Keychain, and it is said later if the token was not kept (🎯T1461)', async () => {
  const state = { requests: [], prefs: {}, logs: [], paired: false }
  const vm = await pairingSheetVM(state, () => undefined)
  assert.ok(find(vm.call('view'), 'pairingBusy'), 'the sheet shows it is pairing')
  const pair = pairBy(state, 'field')
  assert.ok(pair.stored instanceof LuauFn, 'the Keychain answers later, by its own callback')
  acceptPair(vm, state, pair, 'lab', 'Test')
  const done = vm.call('view')
  assert.equal(find(done, 'pairing.code'), null, 'the sheet is gone before the Keychain has answered')
  const draft = find(done, 'chat.draft')
  assert.equal(draft.disabled, true, 'the composer cannot take input until the thread is known')
  assert.equal(draft.placeholder, 'Connecting…')
  assert.equal(JSON.stringify(done).includes('Paired as'), false, 'a ready-looking status must not show while the composer is disabled')
  vm.invoke(pair.stored, { stored: false })
  assert.match(JSON.stringify(vm.call('view')), /until the app quits/, 'a Keychain that refused the token is said')
  vm.close()
})

await check('a tap while the composer cannot take input is kept, and nothing is sent (🎯T1477)', async () => {
  const state = { requests: [], prefs: {}, logs: [], paired: false, fields: [] }
  const base = makeHost(state)
  const vm = await createVM({ hostNames: HostNames, host: (name, args) => {
    if (name === 'field') state.fields.push(args)
    return base(name, args)
  }, variant: 'wasm' })
  vm.load(closure('jevons'), 'jevons')
  vm.call('init', { pad_id: 'lab', platform: 'android', capabilities: {} })
  vm.call('view')
  vm.call('on_status', { state: 'pairing_required' })
  declineTailnet(vm, state)
  typeCode(vm)
  acceptPair(vm, state, pairBy(state, 'field'), 'lab', 'Test')
  const held = vm.call('view')
  const disabled = find(held, 'chat.draft')
  assert.equal(disabled.disabled, true)
  assert.equal(disabled.placeholder, 'Connecting…')
  assert.equal(JSON.stringify(held).includes('Paired as'), false)
  vm.call('on_action', 'chat.draft', 'kept words')
  vm.call('on_action', 'chat.send', null)
  vm.call('on_action', 'chat.draft.tap', null)
  const still = find(vm.call('view'), 'chat.draft')
  assert.equal(still.disabled, true)
  assert.equal(still.value, 'kept words')
  assert.equal(state.requests.some(r => String(r[1]).includes('/send')), false)
  const thread = state.requests.find(r => r[0] === 'GET' && r[1] === '/v1/thread')
  assert.ok(thread, 'thread discovery is in flight while the field cannot take input')
  vm.invoke(thread[3], true, { configured: true, thread_id: 'scratch', messages: [], next: 0 }, 200)
  const ready = vm.call('view')
  const field = find(ready, 'chat.draft')
  assert.equal(field.disabled, false)
  assert.equal(field.placeholder, 'Message')
  assert.equal(field.value, 'kept words')
  assert.equal(state.requests.some(r => String(r[1]).includes('/send')), false)
  const focus = state.fields.at(-1)
  assert.equal(focus[0], 'chat.draft')
  assert.equal(focus[1].command, 'focus')
  vm.close()
})

// 🎯T1476: a callback the pad stops at its time limit must be visible. The
// composer stays a live control, and the words already typed stay. Nothing
// is sent. The 250 ms limit itself is unchanged.
await check('an over-budget callback says it failed and leaves the composer usable (🎯T1476)', async () => {
  const open = async () => {
    const state = { requests: [], prefs: {}, logs: [], paired: false, timers: [] }
    let left = null
    const base = makeHost(state)
    const vm = await createVM({ hostNames: HostNames, host: (name, args) => {
      if (left !== null) {
        if (left === 0) throw new Error(WATCHDOG)
        left -= 1
      }
      if (name === 'after') state.timers.push(args[1])
      return base(name, args)
    }, variant: 'wasm' })
    vm.load(closure('jevons'), 'jevons')
    vm.call('init', { pad_id: 'lab', platform: 'android', capabilities: {} })
    vm.call('view')
    vm.call('on_status', { state: 'pairing_required' })
    declineTailnet(vm, state)
    typeCode(vm)
    acceptPair(vm, state, pairBy(state, 'field'), 'lab', 'Test')
    vm.call('view')
    vm.call('on_action', 'chat.draft', 'kept words')
    const thread = state.requests.find(r => r[0] === 'GET' && r[1] === '/v1/thread')
    if (!thread) throw new Error('thread discovery did not start: ' + state.requests.map(r => r[0] + ' ' + r[1]).join(', '))
    return { vm, state, thread, stopAt(n) { left = n } }
  }

  {
    const held = await open()
    held.stopAt(0)
    assert.throws(() => held.vm.invoke(held.thread[3], true, { configured: true, thread_id: 'scratch', messages: [], next: 0 }, 200), /execution time limit/)
    held.stopAt(null)
    held.vm.call('on_module_failure', { handler: 'callback', message: WATCHDOG, rejected: false })
    const tree = held.vm.call('view')
    assert.equal(find(tree, 'toast').text, 'Action interrupted. Check before retrying.')
    // The read had named the conversation before it was stopped, so the box is ready with its words.
    const draft = find(tree, 'chat.draft')
    assert.equal(draft.disabled, false)
    assert.equal(draft.value, 'kept words')
    assert.equal(JSON.stringify(tree).includes('Paired as'), false)
    assert.equal(held.state.requests.some(r => String(r[1]).includes('/send')), false)
    held.vm.close()
  }

  {
    const ready = await open()
    ready.vm.invoke(ready.thread[3], true, { configured: true, thread_id: 'scratch', messages: [], next: 0 }, 200)
    assert.equal(find(ready.vm.call('view'), 'chat.draft').disabled, false)
    // A change to the thread arrives, and the handler that asks the rows is stopped at its
    // second host call.
    ready.stopAt(1)
    assert.throws(() => ready.vm.invoke(ready.thread[3], true, { configured: true, thread_id: 'scratch', messages: [{ id: 'late', position: 1, from: 'agent', text: 'Arrived as the handler stopped.' }], next: 1 }, 200), /execution time limit/)
    ready.stopAt(null)
    ready.vm.call('on_module_failure', { handler: 'callback', message: WATCHDOG, rejected: false })
    const failed = ready.vm.call('view')
    assert.equal(find(failed, 'toast').text, 'Action interrupted. Check before retrying.')
    const draft = find(failed, 'chat.draft')
    assert.equal(draft.disabled, false, 'the composer is not a dead control')
    assert.equal(draft.value, 'kept words')
    ready.vm.call('on_action', 'chat.draft', 'kept words still')
    const edited = find(ready.vm.call('view'), 'chat.draft')
    assert.equal(edited.disabled, false)
    assert.equal(edited.value, 'kept words still')
    assert.equal(ready.state.requests.some(r => String(r[1]).includes('/send')), false)
    // What the stopped handler was reading is on the screen with no later change to prompt it:
    // the next view asks the rows it has not answered for.
    assert.match(JSON.stringify(ready.vm.call('view')), /Arrived as the handler stopped\./)
    ready.vm.close()
  }
})

await check('a pairing handler the pad stops never leaves the sheet on Pairing… for good (🎯T1461)', async () => {
  for (const kept of [false, true]) {
    const state = { requests: [], prefs: {}, logs: [], paired: false }
    let stop = false
    const vm = await pairingSheetVM(state, (name) => {
      if (stop && name === 'event') throw new Error(WATCHDOG)
      return undefined
    })
    if (kept) {
      // The host has the token, and then the handler told of it is stopped.
      stop = true
      assert.throws(() => acceptPair(vm, state, pairBy(state, 'field'), 'lab', 'Test'), /execution time limit/)
      stop = false
    }
    vm.call('on_module_failure', { handler: 'callback', message: WATCHDOG, rejected: false, running: 'test' })
    const tree = vm.call('view')
    assert.equal(find(tree, 'pairingBusy'), null, 'no Pairing… left running')
    if (kept) {
      assert.equal(find(tree, 'pairing.code'), null, 'the token was kept: pairing is done')
    } else {
      assert.equal(find(tree, 'pairing.code').disabled, false, 'the code can be sent again')
      assert.match(find(tree, 'pairingError').text, /interrupted/)
    }
    vm.close()
  }
})

for (const entry of ['jevons']) {
  await check(entry + ' shows a synced topic immediately, without asking the service for topics', async () => {
    const state = { requests: [], prefs: {}, logs: [], paired: true }
    const base = makeHost(state)
    let synced = false
    const host = (name, args) => {
      if (name !== 'chat_query') return base(name, args)
      if (CONVERSATION.test(String(args[0]))) return base(name, args)
      return topicReplica(args[0], synced ? [{ id: 'new', title: 'New topic', state: 'waiting_on_owner', ask: 'Go?' }] : [], { version: synced ? 'v2' : 'v1' }) ?? []
    }
    const vm = await createVM({ hostNames: [...HostNames, 'chat_query'], host, variant: 'wasm' })
    vm.load(entry === 'main' ? all : closure(entry), entry)
    vm.call('init', { pad_id: 'test', platform: 'android', capabilities: { chat_replica: true } })
    vm.call('on_status', { state: 'connected' })

    const thread = state.requests.find(r => r[1] === '/v1/thread')
    if (thread) vm.invoke(thread[3], true, { configured: true, thread_id: 'scratch', messages: [], next: -1 }, 200)
    const reads = () => state.requests.filter(r => r[1].startsWith('/v1/topics'))
    assert.ok(!find(vm.call('view'), 'topics.pick.new'))
    synced = true
    vm.call('on_chat', { state: 'live', seq: 2 })
    assert.ok(find(vm.call('view'), 'topics.pick.new'), 'new topic appeared without a poll')
    vm.call('on_lifecycle', 'background')
    assert.deepEqual(reads(), [], 'topics are rows: the pad never asks the service for them')
    vm.close()
  })
}

await check('the topic the owner chooses moves to the front and stays there across a restart, and a question\'s facts sit with it and no card folds its detail (🎯T1457)', async () => {
  const device = new DatabaseSync(':memory:')
  const deviceRows = (sql, args) => device.prepare(sql).all(...(Array.isArray(args) ? args : [])).map(r => ({ ...r }))
  const state = { requests: [], prefs: {}, logs: [], paired: true }
  const base = makeHost(state)
  const walk = { id: 'walk', title: 'Sunday walk', state: 'waiting_on_owner', ask: 'Which meeting point?', ask_hash: 'w1',
    detail: 'The loop is about 3 km.\n\n**Boathouse:** the kiosk is here.\n\n**Bridge:** quieter, no kiosk.\n\nOne more line.\n\nAnd another.',
    options: [{ label: 'Boathouse at eleven', send: 'Boathouse.' }, { label: 'Bridge at eleven', send: 'Bridge.' }] }
  const topics = [walk, { id: 'lunch', title: 'Lunch', state: 'in_progress', summary: 'Working on a roast.' }, { id: 'dessert', title: 'Dessert', state: 'result_ready', summary: 'Three options.',
    detail: 'Crumble first.\n\nThen the tart.\n\nThen the fool.\n\nThe last line of a long detail.' }]
  const host = (name, args) => {
    if (name !== 'chat_query') return base(name, args)
    if (CONVERSATION.test(String(args[0]))) return base(name, args)
    if (args[0].includes('FROM topic_choice')) return sharedChoices
    return topicReplica(args[0], topics) ?? []
  }
  // The service's topic_choice as this pad's replica holds it: the latest choice of each topic on
  // any of the owner's devices.
  let sharedChoices = []
  // This device's own database, as the hosts keep it (DeviceSync): the bundle declares its tables.
  const withDevice = (name, args) => {
    switch (name) {
      case 'device_schema': for (const ddl of args[0]) device.exec(ddl.replace(/^CREATE TABLE /, 'CREATE TABLE IF NOT EXISTS ')); return true
      case 'device_exec': return device.prepare(args[0]).run(...(Array.isArray(args[1]) ? args[1] : [])).changes
      case 'device_query': return deviceRows(args[0], args[1])
    }
    // A clock that stands still: every choice in one millisecond, and the order must still hold.
    if (name === 'now') return 1797200000
    return host(name, args)
  }
  const start = async () => {
    state.requests.length = 0
    const vm = await createVM({ hostNames: [...HostNames, 'chat_query'], host: withDevice, variant: 'wasm' })
    vm.load(closure('jevons'), 'jevons')
    vm.call('init', { pad_id: 'test', platform: 'android', capabilities: { chat_replica: true } })
    vm.call('on_status', { state: 'connected' })
    vm.invoke(state.requests.find(r => r[1] === '/v1/thread')[3], true, { configured: true, thread_id: 'scratch', messages: [], next: -1 }, 200)
    vm.call('on_chat', { state: 'live', seq: 2 })
    return vm
  }
  let vm = await start()
  const chips = tree => {
    const out = []
    const walkTree = n => {
      if (Array.isArray(n)) return n.forEach(walkTree)
      if (n && typeof n === 'object') {
        if (typeof n.id === 'string' && n.id.startsWith('topics.pick.')) out.push(n.id.slice('topics.pick.'.length))
        Object.values(n).forEach(walkTree)
      }
    }
    walkTree(tree)
    return out
  }
  const order = () => chips(vm.call('view'))
  assert.deepEqual(order(), ['walk', 'lunch', 'dessert'], 'the agent\'s order before any choice')
  vm.call('on_action', 'topics.pick.lunch', null)
  assert.deepEqual(order(), ['lunch', 'walk', 'dessert'], 'the chosen topic moves to the front')
  vm.call('on_action', 'topics.pick.dessert', null)
  assert.deepEqual(order(), ['dessert', 'walk', 'lunch'], 'the chosen topic is first, and the one waiting on the owner stays ahead of the rest')
  // (Chosen within one millisecond, and dessert's row is the newer: only the time says which.)
  assert.deepEqual(deviceRows('SELECT topic_id FROM topic_selection ORDER BY selected_at DESC').map(r => r.topic_id), ['dessert', 'lunch'],
    'the order is a fact of this device')
  // An upgrade or a kill keeps both the explicit choice and the order.
  vm.close()
  state.prefs = {}
  vm = await start()
  assert.deepEqual(order(), ['dessert', 'walk', 'lunch'], 'the chosen topic and the waiting topic survive a restart')
  assert.ok(JSON.stringify(vm.call('view')).includes('Three options.'))
  vm.call('on_action', 'topics.pick.walk', null)
  assert.deepEqual(order(), ['walk', 'dessert', 'lunch'])
  // Lunch is chosen on the owner's other device: it comes forward here too, behind only the open one.
  // A minute after this pad's own latest choice, on the wall clock both devices share.
  const newestOwn = device.prepare('SELECT MAX(selected_at) AS at FROM topic_selection').get().at
  assert.ok(Math.abs(newestOwn - Date.now()) < 5 * 60 * 1000, `a choice is stamped with the wall clock, not the host's boot clock (${newestOwn})`)
  sharedChoices = [{ topic_id: 'lunch', selected_at: newestOwn + 60000, device_id: 'pippa' }]
  vm.call('on_chat', { state: 'live', seq: 3 })
  assert.deepEqual(order(), ['walk', 'lunch', 'dessert'], 'a choice on another device moves the order here')
  const view = JSON.stringify(vm.call('view'))
  assert.ok(view.includes('Boathouse:'), 'the facts for the question are shown with it')
  assert.ok(!view.includes('topics.detail.more'), 'no More hides them')
  assert.ok(!/topics\.detail\.\d/.test(view), 'no fold of its own inside them')
  assert.ok(!view.includes('Less'), 'no Less')
  // A card that asks nothing is the same: whole, with nothing to tap open.
  vm.call('on_action', 'topics.pick.dessert', null)
  const whole = JSON.stringify(vm.call('view'))
  for (const line of ['Crumble first.', 'The last line of a long detail.']) assert.ok(whole.includes(line), `the whole detail is shown: ${line}`)
  assert.ok(!whole.includes('"More"') && !whole.includes('topics.detail.more'), 'no More')
  vm.close()
})

await check('mobile notification permission waits for explicit delivery support', async () => {
  for (const remote_notifications of [undefined, false, 'true', true]) {
    const state = { requests: [], prefs: {}, logs: [], paired: true }
    const base = makeHost(state)
    const checks = []
    const host = (name, args) => {
      if (name === 'permission') checks.push(args[0])
      if (name !== 'chat_query') return base(name, args)
      if (CONVERSATION.test(String(args[0]))) return base(name, args)
      return topicReplica(args[0], [{ id: 'lunch', title: 'Lunch', state: 'waiting_on_owner', ask: 'When?' }], { version: 'one' }) ?? []
    }
    const vm = await createVM({ hostNames: [...HostNames, 'chat_query'], host, variant: 'wasm' })
    vm.load(closure('jevons'), 'jevons')
    vm.call('init', { pad_id: 'test', platform: 'ios', capabilities: { chat_replica: true, remote_notifications: true, permission: true } })
    vm.call('on_status', { state: 'connected', remote_notifications })
    vm.invoke(state.requests.find(r => r[1] === '/v1/thread')[3], true, { configured: true, thread_id: 'scratch', messages: [], next: -1 }, 200)
    vm.call('on_chat', { state: 'live', seq: 1 })
    assert.deepEqual(checks, remote_notifications === true ? ['notifications'] : [])
  }
})

await check('Mac commands follow the screen, and a new background ask alerts once, silently', async () => {
  const state = { requests: [], prefs: {}, logs: [], paired: true }
  const base = makeHost(state)
  let version = 1
  const notices = [], cancelled = [], fields = [], permissions = []
  const shadeReads = []
  const showing = new Map()
  const host = (name, args) => {
    if (name === 'permission') permissions.push(args[2])
    if (name === 'notifications') {
      shadeReads.push(args[0])
      return null
    }
    if (name === 'notify') {
      notices.push(args[0])
      showing.set(args[0].id, args[0])
    }
    if (name === 'cancel_notification') {
      cancelled.push(args[0])
      showing.delete(args[0])
    }
    if (name === 'field') fields.push(args)
    if (name !== 'chat_query') return base(name, args)
    if (CONVERSATION.test(String(args[0]))) return base(name, args)
    return topicReplica(args[0], version >= 2 && version < 4 ? [{ id: 'walk', title: 'Sunday', state: 'waiting_on_owner', ask: 'Go?', ask_hash: 'same' }] : [], { version }) ?? []
  }
  const vm = await createVM({ hostNames: [...HostNames, 'chat_query', 'pad_state', 'notify', 'notifications', 'cancel_notification'], host, variant: 'wasm' })
  vm.load(closure('jevons'), 'jevons')
  vm.call('init', { pad_id: 'test', platform: 'mac', capabilities: { field: true, chat_replica: true, notifications: true, notification_actions: true, permission: true } })
  vm.call('on_status', { state: 'connected' })
  vm.invoke(state.requests.find(r => r[1] === '/v1/thread')[3], true, { configured: true, thread_id: 'scratch', messages: [], next: -1 }, 200)
  const root = () => vm.call('view').root
  const command = key => root().commands.find(c => c.key === key)
  assert.equal(root().sheet, undefined)
  // Send is ready whenever the chat is: a Send pressed before a render has seen the text must not be swallowed.
  assert.equal(command('return').disabled, false)
  const sendsBefore = state.requests.filter((r) => r[0] === 'POST').length
  vm.call('on_action', command('return').id, null)
  assert.equal(state.requests.filter((r) => r[0] === 'POST').length, sendsBefore, 'an empty Send sends nothing')
  assert.match(JSON.stringify(vm.call('view')), /Nothing to send/, 'and says so')
  vm.call('on_action', command('l').id, null)
  assert.equal(fields.at(-1)[0], 'chat.draft')
  vm.call('on_action', 'chat.draft', 'Send this')
  assert.equal(command('return').disabled, false)
  vm.call('on_action', command(',').id, null)
  assert.ok(find(root(), 'jevons.settings.done'))
  assert.equal(command('return'), undefined)
  vm.call('on_action', command('escape').id, null)
  assert.equal(find(root(), 'chat.draft').value, 'Send this')
  assert.ok(permissions.length)
  vm.invoke(permissions.shift(), { state: 'granted' })
  vm.call('on_lifecycle', 'inactive')
  const sync = () => {
    vm.call('on_chat', { state: 'live', seq: ++version })
    for (const cb of shadeReads.splice(0)) vm.invoke(cb, [...showing.values()])
  }
  sync()
  assert.ok(find(root(), 'topics.pick.walk'))
  sync()
  assert.equal(notices.length, 1)
  assert.equal(notices[0].silent, true)
  assert.equal(notices[0].body, 'Go?')
  assert.equal(notices[0].actions, undefined)
  sync()
  assert.deepEqual(cancelled, [notices[0].id])
  vm.close()
})

await check('a missed update is a red 1 on Settings and on About, About says so last with a way to install, and both clear when the new build runs', async () => {
  const state = { requests: [], prefs: {}, logs: [], paired: true, width: 360 }
  const info = { action: '', reason: '', behind: false, offered: 0, version: 765, name: '0.1.0', rev: 'c154c09d2', reopen: false, share_stopped: false }
  const acted = []
  const real = makeHost(state)
  const host = (name, args) => name === 'apk_update' ? (args[0] === 'act' && acted.push('act'), info) : real(name, args)
  const vm = await createVM({ hostNames: [...HostNames, 'apk_update'], host, variant: 'wasm' })
  vm.load(closure('jevons'), 'jevons')
  vm.call('init', { platform: 'android', capabilities: { speech: true, speak: true, watch: true } })
  vm.call('on_status', { state: 'connected' })
  vm.invoke(state.requests.find(r => r[1] === '/v1/thread')[3], true,
    { configured: true, thread_id: 'scratch', messages: [], next: -1 }, 200)
  const view = () => vm.call('view').root
  const sheet = () => view().sheet
  const texts = (n) => [n.text, ...Object.values(n.children ?? {}).flatMap(texts)].filter(Boolean)
  // Nothing waits: no count anywhere, and About is there with what this build is.
  assert.equal(find(view(), 'settings.badge'), null)
  vm.call('on_action', 'jevons.settings', null)
  assert.ok(find(sheet(), 'settings.section.about'), 'About is always there')
  assert.equal(find(sheet(), 'settings.section.about.badge'), null)
  vm.call('on_action', 'settings.section.about', null)
  assert.ok(texts(sheet().node).some(t => /Version 0\.1\.0 \(build 765\)/.test(t)))
  assert.equal(find(sheet(), 'about.update'), null)
  assert.equal(find(sheet(), 'apk.act'), null)
  // A dismissed prompt: the installed build is behind and the updater is waiting.
  Object.assign(info, { action: 'again', behind: true, offered: 766 })
  vm.call('on_action', 'settings.back', null)
  assert.equal(find(sheet(), 'settings.section.about.badge').text, '1')
  vm.call('on_action', 'jevons.settings.done', null)
  assert.equal(find(view(), 'settings.badge').text, '1', 'the Settings button carries the count')
  vm.call('on_action', 'jevons.settings', null)
  vm.call('on_action', 'settings.section.about', null)
  assert.match(find(sheet(), 'about.update').text, /dismissed/)
  assert.ok(JSON.stringify(sheet().node).includes('Build 766 is ready'))
  const install = find(sheet(), 'apk.act')
  assert.equal(install.title, 'Install now')
  vm.call('on_action', 'apk.act', null)
  assert.deepEqual(acted, ['act'], 'the button asks the updater to bring the installer back')
  // The new build runs: the updater has nothing behind and nothing waiting.
  Object.assign(info, { action: '', behind: false, offered: 0, version: 766 })
  vm.call('on_action', 'settings.back', null)
  assert.equal(find(sheet(), 'settings.section.about.badge'), null)
  vm.call('on_action', 'jevons.settings.done', null)
  assert.equal(find(view(), 'settings.badge'), null)
  vm.close()
})

await check('Settings follows window width and Back, including the Voice row', async () => {
  const state = { requests: [], prefs: {}, logs: [], paired: true, width: 360 }
  const vm = await createVM({ hostNames: HostNames, host: makeHost(state), variant: 'wasm' })
  vm.load(closure('jevons'), 'jevons')
  vm.call('init', { platform: 'android', capabilities: { speech: true, speak: true, watch: true } })
  vm.call('on_status', { state: 'connected' })
  vm.invoke(state.requests.find(r => r[1] === '/v1/thread')[3], true,
    { configured: true, thread_id: 'scratch', messages: [], next: -1 }, 200)
  const sheet = () => vm.call('view').root.sheet
  const tap = (id, value = null) => {
    const button = find(sheet(), id)
    assert.ok(button && !button.disabled, id)
    vm.call('on_action', id, value)
  }
  const back = () => assert.equal(vm.call('on_system', { source: 'back', data: { sheet: sheet().id } }), true)
  const list = () => find(sheet(), 'jevonsSettings.contents')
  const voice = () => find(sheet(), 'voiceSettings')
  tap('jevons.settings')
  assert.ok(list() && !voice())
  tap('settings.section.layout')
  tap('jevons.left_handed', true)
  state.width = 740
  assert.ok(list() && find(sheet(), 'jevons.left_handed').value)
  assert.equal(sheet().node.leading[0].id, 'jevons.settings.done')
  tap('voice.settings')
  assert.ok(list() && voice())
  state.width = 360
  assert.ok(!list() && voice())
  tap('voice.speaker.long_press', true)
  assert.equal(find(sheet(), 'voice.speaker.long_press').value, true)
  vm.call('on_appearance', 'dark')
  assert.ok(voice() && sheet().node.background)
  tap('voice.speaker.long_press', false)
  assert.equal(find(sheet(), 'voice.speaker.long_press').value, false)
  tap('voice.voices')
  assert.ok(find(sheet(), 'voiceVoices'))
  back()
  assert.ok(voice())
  back()
  assert.ok(list() && !voice())
  back()
  assert.equal(sheet().id, 'chat')
  assert.ok(!find(sheet(), 'voice.settings'), 'the composer has no second way into the voice settings')
  tap('jevons.settings')
  assert.ok(list() && !voice())
  tap('voice.settings')
  assert.equal(sheet().id, 'jevonsSettings')
  assert.ok(voice())
  vm.call('on_action', 'jevonsSettings.dismiss', null)
  assert.ok(list() && !voice())
  tap('jevons.settings.done')
  state.width = 1024
  tap('jevons.settings')
  assert.ok(list() && voice())
  tap('settings.section.connections')
  assert.ok(find(sheet(), 'pairing.open'))
  state.width = 375
  assert.ok(!list() && find(sheet(), 'pairing.open'))
  tap('settings.back')
  assert.ok(list())
  vm.close()
})

await check('iOS hides only the chat toolbar surround on either side', async () => {
  const state = { requests: [], prefs: {}, logs: [], paired: true }
  const vm = await createVM({ hostNames: HostNames, host: makeHost(state), variant: 'wasm' })
  vm.load(closure('jevons'), 'jevons')
  vm.call('init', { platform: 'ios', capabilities: { speech: true, speak: true } })
  vm.call('on_status', { state: 'connected' })
  vm.invoke(state.requests.find(r => r[1] === '/v1/thread')[3], true,
    { configured: true, thread_id: 'scratch', messages: [], next: -1 }, 200)
  const bar = () => vm.call('view').root.sheet.node
  for (const side of ['trailing', 'leading']) {
    const nav = bar()
    assert.equal(nav.type, 'navigation')
    assert.equal(nav.hide_toolbar_group_background, true)
    // The heading, with the icon's kept place, leads (after a left hand's buttons),
    // and the car button keeps its own place just beside it, whatever the car does.
    assert.deepEqual(nav.leading.slice(-2).map(c => c.id), ['active.open', 'car.enter'])
    const car = nav.leading.at(-1)
    assert.ok(car.label === 'Car mode' && car.background && car.opacity < 0.5, 'dim while no car is connected')
    assert.deepEqual([car.min_width, car.min_height, car.width, car.height], [48, 48, 44, 44])
    // Settings' button sits in a stack of its own size that carries the red count when something waits.
    const bare = (c) => c.type === 'zstack' ? c.children[0] : c
    const controls = nav[side].filter(c => c.id !== 'active.open' && c.id !== 'car.enter').map(bare)
    const ids = ['usage.open', 'voice.speaker', 'jevons.settings']
    assert.deepEqual(controls.map(c => c.id), side === 'trailing' ? ids : ids.reverse())
    for (const button of controls.filter(c => c.type === 'button')) {
      assert.ok(button.label && button.background)
      assert.deepEqual([button.min_width, button.min_height, button.width, button.height,
        button.content.width, button.content.height], [48, 48, 44, 44, 24, 24])
    }
    vm.call('on_action', 'jevons.settings', null)
    assert.equal(bar().hide_toolbar_group_background, undefined)
    vm.call('on_action', 'settings.section.layout', null)
    vm.call('on_action', 'jevons.left_handed', true)
    vm.call('on_action', 'jevons.settings.done', null)
  }
  vm.close()
})

await check('the Jevons app opens on the chat, full screen, with Settings where Close was', async () => {
  const state = { requests: [], prefs: {}, logs: [], paired: true }
  const vm = await createVM({ hostNames: HostNames, host: makeHost(state), variant: 'wasm' })
  vm.load(closure('jevons'), 'jevons')
  vm.call('init', { pad_id: 'test', platform: 'android', read_only: false, host_version: 'test', prefs: {}, capabilities: {} })
  vm.call('on_status', { state: 'connected', url: 'https://example.invalid', url_source: 'builtin' })
  const tree = vm.call('view')
  assert.equal(tree.root.sheet.id, 'chat')
  assert.equal(tree.root.sheet.full_bleed, true, 'the chat is the whole screen')
  assert.equal(tree.root.sheet.height, 1000)
  const nav = tree.root.sheet.node
  assert.equal(nav.type, 'navigation', `the chat is the screen: ${JSON.stringify(nav).slice(0, 200)}`)
  assert.equal(nav.hide_toolbar_group_background, undefined)
  assert.ok(find(nav, 'chat.draft'), 'the composer is there')
  assert.equal(find(tree, 'chat.close'), null, 'no close button')
  assert.ok(find(tree, 'jevons.settings'), 'a Settings button')
  // Icon buttons are drawn as icons (icons.resolve), not as long text labels
  // that squeeze the title and the composer.
  assert.ok(find(tree, 'jevons.settings').content, 'the Settings button is an icon')
  assert.ok(find(tree, 'chat.send').content, 'Send is an icon')
  assert.ok(state.requests.some((r) => r[0] === 'GET' && r[1] === '/v1/thread'), 'the chat asked for its thread')
  // Close does nothing: the chat is the app.
  vm.call('on_action', 'chat.close', null)
  assert.equal(vm.call('view').root.sheet.id, 'chat')
  // Back with nothing to close dismisses the sheet: on Android the app goes home, the chat stays.
  vm.call('on_action', 'chat.dismiss', null)
  assert.equal(vm.call('view').root.sheet.id, 'chat')
  // Settings takes the chat's place, and Done brings the chat back.
  vm.call('on_action', 'jevons.settings', null)
  assert.equal(vm.call('view').root.sheet.id, 'jevonsSettings')
  vm.call('on_action', 'jevons.settings.done', null)
  assert.equal(vm.call('view').root.sheet.id, 'chat')
  vm.close()
})

await check('Android opens settings for the installed Jevons package, including an older host', async () => {
  for (const id of [undefined, 'com.canticode.jevons.lab']) {
    const state = { requests: [], prefs: {}, logs: [], paired: false, opens: [] }
    const vm = await createVM({ hostNames: HostNames, host: makeHost(state), variant: 'wasm' })
    const mods = closure('jevons')
    mods.probe = `local app = require("jevons")
      return { init = app.init, settings = require("system").open_settings }`
    vm.load(mods, 'probe')
    vm.call('init', { platform: 'android', application_id: id, capabilities: { open: true } })
    vm.call('settings', 'app')
    vm.call('settings', 'notifications')
    const expected = id ?? 'com.canticode.jevons'
    assert.equal(state.opens[0].data, 'package:' + expected)
    assert.equal(state.opens[1].extras['android.provider.extra.APP_PACKAGE'], expected)
    vm.close()
  }
})

await check('leaving Settings cancels the private car test, including a late spoken command', async () => {
  const state = { requests: [], prefs: { jevonsVoiceRecognition: 'hosted' }, logs: [], paired: true, width: 360 }
  const base = makeHost(state)
  const audio = []
  const host = (name, args) => {
    if (name === 'request_id') return 'private-check'
    if (name === 'listen' || name === 'stop_listening') { audio.push([name, args[0]]); return null }
    return base(name, args)
  }
  const vm = await createVM({ hostNames: [...HostNames, 'listen', 'request_id', 'prepare_listen'], host, variant: 'wasm' })
  vm.load(closure('jevons'), 'jevons')
  vm.call('init', { platform: 'android', capabilities: { speech: true, speak: true, speech_hosted: true,
    speech_confirmed: true, speech_direct: true, speech_resume: true, speech_outage_check: true } })
  vm.call('on_status', { state: 'connected' })
  vm.invoke(state.requests.find(r => r[1] === '/v1/thread')[3], true,
    { configured: true, thread_id: 'scratch', messages: [], next: -1 }, 200)
  const view = () => vm.call('view')
  view()
  recognition(state, vm, { available: true, provider: 'soniox', name: 'Soniox' })
  vm.call('on_action', 'jevons.settings', null)
  view()
  vm.call('on_action', 'voice.settings', null)
  assert.ok(find(view(), 'voice.outage'))
  vm.call('on_action', 'voice.outage', null)
  assert.equal(audio.at(-1)[1].check, 'private-check')
  vm.call('on_speech', { check: 'private-check', started: true })
  assert.match(JSON.stringify(view()), /Speak now/)
  vm.call('on_action', 'settings.back', null)
  view()
  assert.deepEqual(audio.at(-1), ['stop_listening', { now: true }])
  vm.call('on_speech', { check: 'private-check', text: 'Send this now Jevons mic off', final: true, confirmed: true })
  vm.call('on_action', 'voice.settings', null)
  assert.doesNotMatch(JSON.stringify(view()), /Send this now|Cancel check/)
  assert.equal(state.requests.filter(r => r[1] === 'owner_message').length, 0)
  vm.close()
})

await check('a lost Mac is visible above a cached conversation until it reconnects', async () => {
  for (const platform of ['android', 'ios']) {
    const state = { requests: [], prefs: { jevonsVoiceRecognition: 'hosted' }, logs: [], paired: true }
    const vm = await createVM({ hostNames: HostNames, host: makeHost(state), variant: 'wasm' })
    vm.load(closure('jevons'), 'jevons')
    vm.call('init', { platform, capabilities: { speech: true, speak: true, speech_hosted: true } })
    vm.call('on_status', { state: 'connected' })
    vm.invoke(state.requests.find(r => r[1] === '/v1/thread')[3], true, {
      configured: true, thread_id: 'scratch', messages: [{ id: 'a', position: 1, from: 'agent', text: 'Earlier.' }], next: 1,
    }, 200)
    const view = () => vm.call('view')
    const line = () => find(view(), 'voiceStatus').text
    assert.ok(find(view(), 'voice.talk'))
    recognition(state, vm, { available: true })
    vm.call('on_action', 'chat.draft', 'Keep this draft')
    vm.call('on_status', { state: 'failed' })
    // A link down for a moment is the service restarting: dictation is not off for it.
    assert.doesNotMatch(line(), /Dictation is off/)
    state.skew = 21
    assert.equal(line(), 'Mac unreachable. Dictation is off.')
    assert.ok(find(view(), 'voice.off').disabled)
    assert.match(JSON.stringify(view()), /Earlier\./)
    vm.call('on_action', 'voice.recognise.device', null)
    assert.equal(line(), 'Mac unreachable.')
    assert.ok(find(view(), 'voice.talk'))
    vm.call('on_status', { state: 'connected' })
    assert.doesNotMatch(line(), /unreachable/)
    vm.call('on_action', 'voice.recognise.hosted', null)
    assert.ok(find(view(), 'voice.talk'))
    assert.match(JSON.stringify(view()), /Keep this draft/)
    // The link flaps: the Mac's row stands as it was, and nothing is asked again.
    const asked = state.requests.length
    vm.call('on_status', { state: 'failed' })
    vm.call('on_status', { state: 'connected' })
    assert.equal(state.requests.filter((r, i) => i >= asked && r[0] !== 'GET').length, 0)
    assert.ok(find(view(), 'voice.talk'), 'a reconnection leaves the microphone as the row says')
    vm.close()
  }
})

await check('a cached Jevons bundle can retry while offline without losing the pairing path', async () => {
  const state = { requests: [], prefs: {}, logs: [], paired: false }
  const vm = await createVM({ hostNames: HostNames, host: makeHost(state), variant: 'wasm' })
  vm.load(closure('jevons'), 'jevons')
  vm.call('init', { platform: 'android' })
  vm.call('on_status', { state: 'failed' })
  const offline = vm.call('view')
  assert.match(JSON.stringify(find(offline, 'chatOffline')), /Tailscale/)
  assert.equal(find(offline, 'chat.reconnect').title, 'Retry')
  vm.call('on_action', 'chat.reconnect', null)
  assert.equal(state.retries, 1)
  vm.call('on_status', { state: 'pairing_required' })
  declineTailnet(vm, state)
  vm.call('on_action', 'pairing.open', null)
  assert.ok(find(vm.call('view'), 'pairing.code'))
  vm.close()
})

await check('a jevons://pair link opens the pairing sheet and pairs nothing by itself', async () => {
  const state = { requests: [], prefs: {}, logs: [], paired: false }
  const vm = await createVM({ hostNames: HostNames, host: makeHost(state), variant: 'wasm' })
  vm.load(closure('jevons'), 'jevons')
  vm.call('init', { pad_id: 'test', platform: 'ios', read_only: false, host_version: 'test', prefs: {}, capabilities: {} })
  vm.call('on_pairing', { via: 'link', filled: true })
  vm.call('on_action', 'pairing.open', null) // a late status response
  const tree = vm.call('view')
  assert.equal(tree.root.sheet.id, 'pairing')
  assert.match(find(tree.root.sheet, 'pairingLink').text, /code came with the link/)
  assert.equal(find(tree.root.sheet, 'pairing.code'), null, 'nothing to type')
  assert.equal(state.pairs, undefined, 'nothing redeemed before the owner taps Pair')
  vm.call('on_action', 'pairing.submit', null)
  assert.deepEqual(pairBy(state, 'link')?.asked, { via: 'link' }, "Pair redeems the host's code")
  for (const [status, reason, guidance] of [
    [0, '', /Tailscale/],
    [502, '', /Tailscale/],
    [429, 'Too many tries. Wait a minute.', /Wait a minute/],
  ]) {
    refusePair(vm, pairBy(state, 'link'), status, reason)
    const sheet = vm.call('view').root.sheet
    assert.match(find(sheet, 'pairingError').text, guidance)
    assert.ok(find(sheet, 'pairingLink'), "the link's code can be tried again")
    vm.call('on_action', 'pairing.submit', null)
  }
  // The service has judged that code: the owner is asked for another.
  refusePair(vm, pairBy(state, 'link'), 403, 'old server advice')
  const sheet = vm.call('view').root.sheet
  assert.match(find(sheet, 'pairingError').text, /jevons pad pair/)
  assert.doesNotMatch(JSON.stringify(sheet), /old server advice/i)
  assert.equal(find(sheet, 'pairingLink'), null)
  assert.equal(find(sheet, 'pairing.code').type, 'secret_field')
  assert.ok(JSON.stringify(sheet).includes('jevons pad pair” and enter'), 'the sheet names the Jevons command')
  vm.close()
})

await check('an app from before the host did the pairing is told to update, and its link is never repeated', async () => {
  for (const url of ['jevons://pair?code=ABCD-EFGH', 'jevons-env://pair?code=ABCD-EFGH']) {
    const state = { requests: [], prefs: {}, logs: [], paired: false }
    const vm = await createVM({ hostNames: HostNames.filter((n) => n !== 'pair' && n !== 'unpair'), host: makeHost(state), variant: 'wasm' })
    vm.load(closure('jevons'), 'jevons')
    vm.call('init', { pad_id: 'test', platform: 'android', capabilities: {} })
    vm.call('on_open_url', url)
    const sheet = vm.call('view').root.sheet
    assert.match(find(sheet, 'pairingError').text, /Update the app/)
    assert.equal(find(sheet, 'pairing.submit').disabled, true)
    assert.doesNotMatch(JSON.stringify([sheet, state.logs, state.requests]), /ABCD/)
    vm.close()
  }
  // Nor is what any unknown link carried.
  const state = { requests: [], prefs: {}, logs: [], paired: true }
  const vm = await createVM({ hostNames: HostNames, host: makeHost(state), variant: 'wasm' })
  vm.load(closure('jevons'), 'jevons')
  vm.call('init', { pad_id: 'test', platform: 'android', capabilities: {} })
  vm.call('on_open_url', 'jevons://x?code=ABCD-EFGH')
  assert.match(state.logs.join(), /ignored a link.*jevons:\/\/x$/)
  vm.close()
})

await check('links in the Jevons chat use the same safe open policy', async () => {
  const state = { requests: [], prefs: {}, logs: [], opens: [], paired: true }
  const vm = await createVM({ hostNames: HostNames, host: makeHost(state), variant: 'wasm' })
  vm.load(closure('jevons'), 'jevons')
  vm.call('init', { pad_id: 'test', platform: 'android', capabilities: {} })
  vm.call('on_status', { state: 'connected', url: 'https://example.invalid', url_source: 'builtin' })
  vm.call('on_link', { url: 'https://example.com/link' })
  vm.call('on_link', { url: 'file:///private/notes.md' })
  assert.deepEqual(state.opens, ['https://example.com/link'])
  vm.close()
})


await check('a held address opens a menu with Open on Mac and Copy, and says how the Mac took it', async () => {
  const state = { requests: [], prefs: {}, logs: [], opens: [], paired: true }
  const base = makeHost(state), timers = []
  let replica
  const facts = []
  const topics = [{ id: 'go-live', badge: 'Go live', title: 'Go live', state: 'in_progress', summary: 'Try https://summary.example.com/x now.',
    links: [{ label: 'The plan', url: 'https://plan.example.com/p' }] }]
  let ids = 0
  const host = (name, args) => {
    if (name === 'request_id') return 'id-' + ++ids
    if (name === 'after') timers.push(args)
    if (name === 'chat_query') {
      const t = topicReplica(args[0], topics)
      if (t !== undefined) return t
      replica = state.replica
    }
    return base(name, args)
  }
  const vm = await createVM({ hostNames: [...HostNames, 'chat_info', 'request_id', 'chat_query', 'pad_state'], host })
  vm.load(shipped, 'jevons')
  vm.call('init', { pad_id: 'lab', platform: 'android', capabilities: { chat_replica: true } })
  vm.call('on_status', { state: 'connected', url: 'https://example.invalid', url_source: 'builtin' })
  vm.call('view')
  const thread = state.requests.find((r) => r[3] && r[0] === 'GET')
  vm.invoke(thread[3], true, { configured: true, thread_id: 'scratch', edits: true, next: 1, messages: [
    { id: 'o1', message_id: 'm-owner', position: 1, from: 'owner', text: 'Look at https://mine.example.com/z please' },
    { id: 'o2', message_id: 'm-owner-2', position: 2, from: 'owner', text: 'No address here' },
    { id: 'a1', position: 3, from: 'agent', text: 'See [docs](https://docs.example.com/d).' },
  ] }, 200)
  const run = () => { for (let i = 0; i < 20 && timers.some((t) => !t[0]); i++) vm.invoke(timers.splice(timers.findIndex((t) => !t[0]), 1)[0][1]) }
  vm.call('view'); run()
  const sheet = () => vm.call('view').root.sheet
  const menu = () => find(sheet(), 'linkMenu')
  const items = () => (menu()?.children ?? []).flatMap((n) => [n, ...(n.children ?? [])]).filter((n) => String(n.id).startsWith('linkmenu.item.'))
  const asked = () => state.facts.query('SELECT url FROM browse_request ORDER BY pk').map((r) => r.url)
  const answer = (id, st, problem = '') => {
    state.replica.db.prepare('INSERT INTO browse_open (request, state, problem, at) VALUES (?, ?, ?, ?)').run(id, st, problem, Date.now())
    vm.call('on_chat', { state: 'live' })
  }
  assert.equal(menu(), null, 'no menu until something is held')
  const mayOpen = (n) => state.replica.db.prepare('INSERT OR REPLACE INTO open_on_mac (pk, allowed) VALUES (1, ?)').run(n)
  mayOpen(1)

  // A link in text, held: the menu, with one item, naming the address.
  vm.call('on_link', { url: 'https://docs.example.com/d', hold: true })
  assert.ok(menu(), 'the menu is up')
  assert.equal(find(menu(), 'linkMenu.host.1').text, 'docs.example.com')
  assert.match(JSON.stringify(menu()), /https:\/\/…\/d/)
  assert.deepEqual(items().map((n) => n.title), ['Open on Mac', 'Copy', 'Insert into message'])
  assert.deepEqual(state.opens, [], 'a hold opens nothing on the pad')
  // Back puts it away without asking for anything.
  vm.call('on_action', 'linkmenu.close', null)
  assert.equal(menu(), null)

  vm.call('on_link', { url: 'https://docs.example.com/d', hold: true })
  vm.call('on_action', 'linkmenu.item.mac.1', null)
  assert.equal(menu(), null, 'choosing closes it')
  assert.deepEqual(asked(), ['https://docs.example.com/d'])
  assert.deepEqual(state.opens, [], 'the Mac opens it, not the pad')
  answer('bid1', 'opened')
  assert.match(JSON.stringify(sheet()), /Opened on Mac/)

  // A second tap while one is on its way asks nothing more.
  vm.call('on_link', { url: 'https://again.example.com/', hold: true })
  vm.call('on_action', 'linkmenu.item.mac.1', null)
  vm.call('on_link', { url: 'https://again.example.com/', hold: true })
  vm.call('on_action', 'linkmenu.item.mac.1', null)
  assert.deepEqual(asked(), ['https://docs.example.com/d', 'https://again.example.com/'])
  assert.match(JSON.stringify(sheet()), /Already opening on Mac/)
  answer('bid2', 'opened')

  // A long host is shown whole, apart from the rest.
  const host_ = 'accounts.google.com.' + 'a'.repeat(120) + '.evil.example.net'
  vm.call('on_link', { url: `https://${host_}/signin`, hold: true })
  assert.equal(find(menu(), 'linkMenu.host.1').text, host_)
  assert.equal(find(menu(), 'linkMenu.host.1').lines, undefined, 'no line limit on a host')
  vm.call('on_action', 'linkmenu.close', null)

  // A pad that may not open on the Mac is offered Copy alone.
  mayOpen(0)
  vm.call('on_link', { url: 'https://docs.example.com/d', hold: true })
  assert.deepEqual(items().map((n) => n.title), ['Copy', 'Insert into message'])
  vm.call('on_action', 'linkmenu.item.copy.1', null)
  assert.equal(menu(), null)
  mayOpen(1)

  // Refused: the Mac's reason is on the pad.
  vm.call('on_link', { url: 'https://docs.example.com/d', hold: true })
  vm.call('on_action', 'linkmenu.item.mac.1', null)
  answer('bid3', 'refused', 'Open on Mac is off for this device.')
  assert.match(JSON.stringify(sheet()), /Open on Mac is off for this device\./)

  // Not a web address: no menu, a reason.
  vm.call('on_link', { url: 'file:///etc/passwd', hold: true })
  assert.equal(menu(), null)
  assert.match(JSON.stringify(sheet()), /Only web links open from here/)

  // The owner's own message with an address: holding it offers the address, not Edit.
  const bubbles = JSON.stringify(sheet()).match(/"chat\.bubble\.\d+"/g).map((s) => s.slice(1, -1))
  const [mine, plain] = bubbles.map((id) => find(sheet(), id))
  assert.equal(mine.on_long_press, true)
  vm.call('on_action', mine.id + '.long_press', null)
  assert.match(JSON.stringify(menu()), /mine\.example\.com/)
  vm.call('on_action', 'linkmenu.dismiss', null)
  // ...and one without still opens Edit.
  vm.call('on_action', plain.id + '.long_press', null)
  assert.equal(menu(), null)
  assert.match(JSON.stringify(sheet()), /Editing an earlier message/)
  vm.call('on_action', 'chat.edit.cancel', null)

  // A topic's card: its link button held, and an address in its words.
  const chip = JSON.stringify(sheet()).match(/"id":"(topics\.[a-z]+\.go-live)"/)[1]
  vm.call('on_action', chip, null); run()
  const link = find(sheet(), 'topics.result.go-live#1')
  assert.ok(link, `the card shows the link after ${chip}`)
  assert.equal(link.on_long_press, true)
  vm.call('on_action', 'topics.result.go-live#1.long_press', null)
  assert.equal(find(menu(), 'linkMenu.host.1').text, 'plan.example.com')
  assert.deepEqual(items().map((n) => n.title), ['Open on Mac', 'Copy', 'Insert into message'])
  assert.deepEqual(state.opens, [])
  vm.call('on_action', 'linkmenu.close', null)
  assert.match(JSON.stringify(sheet()), /\[https:\/\/summary\.example\.com\/x\]\(/, 'the card words link their address')
  vm.close()
})

await check("the owner's tailnet device pairs by itself, with no sheet and no tap", async () => {
  const state = { requests: [], prefs: {}, logs: [], paired: false }
  const base = makeHost(state)
  const vm = await createVM({ hostNames: HostNames, host: base, variant: 'wasm' })
  vm.load(closure('jevons'), 'jevons')
  vm.call('init', { pad_id: 'test', platform: 'ios', read_only: false, host_version: 'test', prefs: {}, capabilities: {} })
  vm.call('on_status', { state: 'pairing_required' })
  const asked = pairBy(state, 'tailnet')
  assert.ok(asked, 'an unpaired app asks to pair over the tailnet first')
  assert.equal(find(vm.call('view'), 'pairing.code'), null, 'no sheet while it does')
  acceptPair(vm, state, asked, 'pippa', 'iPad')
  const held = vm.call('view')
  assert.equal(find(held, 'pairing.code'), null)
  assert.equal(find(held, 'chat.draft').placeholder, 'Connecting…')
  assert.equal(JSON.stringify(held).includes('Paired as'), false, 'not paired-looking while the composer cannot take input')
  const thread = state.requests.find((r) => r[0] === 'GET' && r[1] === '/v1/thread')
  vm.invoke(thread[3], true, { configured: true, thread_id: 'scratch', messages: [], next: 0 }, 200)
  const ready = vm.call('view')
  assert.match(JSON.stringify(ready), /Paired as iPad/, 'the notice shows once the composer can take input')
  assert.equal(find(ready, 'chat.draft').disabled, false)
  vm.close()
})

await check('a code a device tool delivered pairs at once, and an expired one says so plainly', async () => {
  for (const ok of [true, false]) {
    const state = { requests: [], prefs: {}, logs: [], paired: false }
    const base = makeHost(state)
    const vm = await createVM({ hostNames: HostNames, host: base, variant: 'wasm' })
    vm.load(closure('jevons'), 'jevons')
    vm.call('init', { pad_id: 'test', platform: 'android', read_only: false, host_version: 'test', prefs: {}, capabilities: {} })
    vm.call('on_pairing', { via: 'delivered', filled: true })
    const pair = pairBy(state, 'delivered')
    assert.deepEqual(pair?.asked, { via: 'delivered' }, 'redeemed with no tap')
    assert.equal(find(vm.call('view'), 'pairing.code'), null, 'no sheet')
    if (ok) {
      acceptPair(vm, state, pair, 'fold', 'Fold')
      const held = vm.call('view')
      assert.equal(find(held, 'chat.draft').placeholder, 'Connecting…')
      assert.equal(JSON.stringify(held).includes('Paired as'), false)
      const thread = state.requests.find((r) => r[0] === 'GET' && r[1] === '/v1/thread')
      vm.invoke(thread[3], true, { configured: true, thread_id: 'scratch', messages: [], next: 0 }, 200)
      assert.match(JSON.stringify(vm.call('view')), /Paired as Fold/)
    } else {
      refusePair(vm, pair, 410)
      const tree = JSON.stringify(vm.call('view'))
      assert.match(tree, /expired or was already used/, 'the failure says the code expired')
      assert.equal(find(vm.call('view'), 'pairing.code'), null, 'and offers no stale code to tap')
    }
    vm.close()
  }
})

await check('a delivered code is ignored once the device is paired', async () => {
  const state = { requests: [], prefs: {}, logs: [], paired: true }
  const vm = await createVM({ hostNames: HostNames, host: makeHost(state), variant: 'wasm' })
  vm.load(closure('jevons'), 'jevons')
  vm.call('init', { pad_id: 'test', platform: 'android', read_only: false, host_version: 'test', prefs: {}, capabilities: {} })
  vm.call('on_pairing', { via: 'delivered', filled: true })
  assert.equal(state.pairs, undefined, 'no pairing request')
  vm.close()
})

await check('a pairing link with no code leaves a paired device alone, and pairs one that is not', async () => {
  for (const [paired, status, sheet] of [[true, 'connected', false], [true, null, false], [true, 'pairing_required', true], [false, null, true]]) {
    const state = { requests: [], prefs: {}, logs: [], paired }
    const vm = await createVM({ hostNames: HostNames, host: makeHost(state), variant: 'wasm' })
    vm.load(closure('jevons'), 'jevons')
    vm.call('init', { pad_id: 'test', platform: 'ios', read_only: false, host_version: 'test', prefs: {}, capabilities: {} })
    if (status) vm.call('on_status', { state: status })
    const before = (state.pairs ?? []).length
    vm.call('on_pairing', { via: 'link', filled: false })
    assert.equal((state.pairs ?? []).length > 0, sheet, `paired ${paired}, ${status}`)
    if (!sheet) assert.equal((state.pairs ?? []).length, before)
    vm.close()
  }
})

await check('a pairing in flight holds a bundle swap, a refused token does not block a delivered code, and a transient failure retries the tailnet', async () => {
  const state = { requests: [], prefs: {}, logs: [], paired: true }
  const vm = await createVM({ hostNames: HostNames, host: makeHost(state), variant: 'wasm' })
  const mods = closure('jevons')
  mods.probe = `local app = require("jevons")
    return { init = app.init, on_status = app.on_status, on_pairing = app.on_pairing, busy = app.busy, view = app.view, on_action = app.on_action }`
  vm.load(mods, 'probe')
  vm.call('init', { pad_id: 'test', platform: 'android', read_only: false, host_version: 'test', prefs: {}, capabilities: {} })
  // The stored token was revoked: the service says pairing is required.
  vm.call('on_status', { state: 'pairing_required' })
  declineTailnet(vm, state)
  vm.call('on_pairing', { via: 'delivered', filled: true })
  const pair = pairBy(state, 'delivered')
  assert.ok(pair, 'a refused token does not block a delivered code')
  assert.equal(vm.call('busy'), true, 'a pairing in flight holds a swap')
  acceptPair(vm, state, pair, 'fold', 'Fold')
  assert.equal(vm.call('busy'), false)
  vm.close()

  const s2 = { requests: [], prefs: {}, logs: [], paired: false }
  const vm2 = await createVM({ hostNames: HostNames, host: makeHost(s2), variant: 'wasm' })
  vm2.load(closure('jevons'), 'jevons')
  vm2.call('init', { pad_id: 'test', platform: 'ios', read_only: false, host_version: 'test', prefs: {}, capabilities: {} })
  vm2.call('on_status', { state: 'pairing_required' })
  refusePair(vm2, pairBy(s2, 'tailnet'), 503)
  vm2.call('on_action', 'pairing.cancel', null)
  vm2.call('on_action', 'pairing.open', null)
  assert.equal(s2.pairs.filter((p) => p.via === 'tailnet').length, 2, 'tailnet tried again after a transient failure')
  vm2.close()
})

await check('a code delivered on a cold start with a revoked token is used once the service refuses the token', async () => {
  for (const verdict of ['pairing_required', 'connected']) {
    const state = { requests: [], prefs: {}, logs: [], paired: true }
    const vm = await createVM({ hostNames: HostNames, host: makeHost(state), variant: 'wasm' })
    vm.load(closure('jevons'), 'jevons')
    vm.call('init', { pad_id: 'test', platform: 'android', read_only: false, host_version: 'test', prefs: {}, capabilities: {} })
    vm.call('on_pairing', { via: 'delivered', filled: true })
    assert.equal(state.pairs, undefined, 'held until the service answers')
    vm.call('on_status', { state: verdict })
    const sent = (state.pairs ?? []).filter((p) => p.via === 'delivered')
    assert.equal(sent.length, verdict === 'pairing_required' ? 1 : 0, verdict)
    if (verdict === 'pairing_required') {
      assert.equal(pairBy(state, 'tailnet'), undefined, 'the delivered code goes first')
    }
    vm.close()
  }
})

await check('the composer is a fact of the device: a draft outlives a kill, and a sent one never comes back (slice 2)', async () => {
  const device = new DatabaseSync(':memory:')
  const deviceRows = (sql, args) => device.prepare(sql).all(...(Array.isArray(args) ? args : [])).map(r => ({ ...r }))
  const state = { requests: [], prefs: {}, logs: [], paired: true }
  const base = makeHost(state)
  const replica = conversationReplica({ configured: true, thread_id: 'scratch', messages: [], next: -1 })
  let ids = 0, callbacks = []
  const host = (name, args) => {
    switch (name) {
      case 'device_schema': for (const ddl of args[0]) device.exec(ddl.replace(/^CREATE TABLE /, 'CREATE TABLE IF NOT EXISTS ')); return true
      case 'device_exec': return device.prepare(args[0]).run(...(Array.isArray(args[1]) ? args[1] : [])).changes
      case 'device_query': return deviceRows(args[0], args[1])
      case 'request_id': return 'id-' + ++ids
      case 'pad_state': return true
      case 'chat_info': return { state: 'live' }
      case 'chat_query':
        { const topics = topicReplica(args[0], [{ id: 'walk', title: 'Sunday', state: 'in_progress' }]); if (topics !== undefined) return topics }
        return replica.owns(args[0]) ? replica.query(args[0], args[1]) : []
    }
    if (name === 'after' && !args[0]) callbacks.push(args[1])
    return base(name, args)
  }
  const settle = vm => { for (let i = 0; callbacks.length && i < 24; i++) vm.invoke(callbacks.shift()) }
  // An app started afresh: nothing carried in memory, only what the host keeps on disk.
  const start = async (saved = null) => {
    callbacks = []
    const vm = await createVM({ hostNames: [...HostNames, 'chat_info', 'request_id', 'chat_query', 'pad_state'], host })
    vm.load(shipped, 'jevons')
    vm.call('init', { pad_id: 'lab', platform: 'android', capabilities: { chat_replica: true } })
    vm.call('restore', saved)
    vm.call('on_status', { state: 'connected' })
    vm.call('view')
    settle(vm)
    return vm
  }
  const composer = vm => find(vm.call('view'), 'chat.draft').value ?? ''
  let vm = await start()
  vm.call('on_action', 'chat.draft', 'Half a sentence')
  settle(vm)
  vm.close()
  vm = await start()
  assert.equal(composer(vm), 'Half a sentence', 'a draft comes back after the app was killed')

  // Killed the moment the message is written, before the draft or the journal could be touched: that
  // one row is the whole send, and the draft's own row still holds the words.
  vm.call('on_action', 'chat.draft', 'Send this now')
  settle(vm)
  const draft = deviceRows("SELECT rev, text FROM thread_draft WHERE thread_id = 'scratch'")[0]
  assert.equal(draft.text, 'Send this now')
  const prefs = JSON.parse(JSON.stringify(state.prefs))
  vm.call('on_action', 'chat.send', null)
  settle(vm)
  assert.deepEqual(deviceRows('SELECT text, draft_rev FROM owner_message'), [{ text: 'Send this now', draft_rev: draft.rev }], 'the message names the draft it is')
  vm.close()
  assert.deepEqual(deviceRows("SELECT rev, text FROM thread_draft WHERE thread_id = 'scratch'"), [draft], 'a send writes nothing else')
  state.prefs = prefs
  vm = await start()
  assert.equal(composer(vm), '', 'the sent words do not come back into the composer')
  assert.equal(deviceRows('SELECT COUNT(*) AS n FROM owner_message')[0].n, 1, 'and the message is there once')
  vm.call('on_action', 'chat.draft', 'Next thought')
  settle(vm)
  vm.close()
  vm = await start()
  assert.equal(composer(vm), 'Next thought', 'a draft written after that send comes back')
  // A new VM takes over with all three facts live. Nothing has landed the send.
  const pendingBeforeSwap = deviceRows('SELECT * FROM owner_message')
  assert.equal(pendingBeforeSwap.length, 1)
  assert.ok(pendingBeforeSwap[0].id)
  vm.call('on_action', 'topics.pick.walk', null)
  assert.equal(vm.call('hold_reason'), null)
  const saved = vm.call('save')
  assert.equal(saved.chat.topics.selected.id, 'walk')
  vm.close()
  vm = await start(saved)
  assert.equal(composer(vm), 'Next thought')
  assert.equal(vm.call('save').chat.topics.selected.id, 'walk')
  assert.deepEqual(deviceRows('SELECT * FROM owner_message'), pendingBeforeSwap, 'same pending send, including ID and draft number')
  assert.deepEqual(deviceRows('SELECT text FROM owner_message'), [{ text: 'Send this now' }])
  vm.close()

  assert.equal(deviceRows('SELECT COUNT(*) AS n FROM dictation_correction')[0].n, 0, 'a typed send contributes no evidence')
  writeDraft(device, 'Open the Vellkeyora page', 'Open the Vellkeyora page')
  vm = await start()
  assert.equal(composer(vm), 'Open the Vellkeyora page')
  vm.call('on_action', 'chat.draft', 'Open the Velkiora page')
  settle(vm)
  assert.equal(deviceRows('SELECT COUNT(*) AS n FROM dictation_correction')[0].n, 0, 'editing alone writes only the draft')
  vm.call('on_action', 'chat.send', null)
  settle(vm)
  assert.deepEqual(deviceRows(`SELECT dc.heard, dc.written, om.text FROM dictation_correction AS dc
    JOIN owner_message AS om ON om.id = dc.id`), [{
    heard: 'Open the Vellkeyora page', written: 'Open the Velkiora page', text: 'Open the Velkiora page',
  }], 'the corrected send records the draft evidence under its own identity')

  writeDraft(device, 'Please open Vellkeyora tomorrow.', 'Please open Vellkeyora tomorrow.')
  vm = await start()
  vm.call('on_action', 'chat.draft', '')
  settle(vm)
  vm.call('on_action', 'chat.draft', 'Please open swordfish tomorrow.')
  settle(vm)
  vm.call('on_action', 'chat.send', null)
  settle(vm)
  assert.equal(deviceRows(`SELECT COUNT(*) AS n FROM dictation_correction WHERE written LIKE '%swordfish%'`)[0].n, 0, 'clearing the draft drops what was heard')

  const beforeDigits = deviceRows('SELECT COUNT(*) AS n FROM dictation_correction')[0].n
  writeDraft(device, 'Please check the 492817 note today.', 'Please check the 492817 note today.')
  vm = await start()
  vm.call('on_action', 'chat.draft', 'Please check the 492818 note today.')
  settle(vm)
  vm.call('on_action', 'chat.send', null)
  settle(vm)
  assert.equal(deviceRows('SELECT COUNT(*) AS n FROM dictation_correction')[0].n, beforeDigits, 'a correction with digits is not kept')

  const beforeCode = deviceRows('SELECT COUNT(*) AS n FROM dictation_correction')[0].n
  writeDraft(device, 'Please open `Hidden` tomorrow.', 'Please open `Hidden` tomorrow.')
  vm = await start()
  vm.call('on_action', 'chat.draft', 'Please open Hidden tomorrow.')
  settle(vm)
  vm.call('on_action', 'chat.send', null)
  settle(vm)
  assert.equal(deviceRows('SELECT COUNT(*) AS n FROM dictation_correction')[0].n, beforeCode, 'a correction with code is not kept')

  const now = Date.now()
  const old = now - 5 * 24 * 60 * 60 * 1000
  const ins = device.prepare('INSERT INTO dictation_correction (id, heard, written, corrected_at) VALUES (?, ?, ?, ?)')
  for (let i = 0; i < 10; i++) ins.run('old-' + i, 'Please open Ancient tomorrow.', 'Please open Anciently tomorrow.', old)
  for (let i = 0; i < 20; i++) ins.run('recent-' + i, 'Please open Recent tomorrow.', 'Please open Recently tomorrow.', now)
  writeDraft(device, 'Please open Qorvant tomorrow.', 'Please open Qorvant tomorrow.')
  vm = await start()
  vm.call('on_action', 'chat.draft', 'Please open Qorvanta tomorrow.')
  settle(vm)
  vm.call('on_action', 'chat.send', null)
  settle(vm)
  assert.equal(deviceRows('SELECT COUNT(*) AS n FROM dictation_correction WHERE corrected_at <= ?', [old])[0].n, 0, 'corrections older than 72h are dropped')
  for (let i = 0; i < 80; i++) ins.run('more-' + i, 'Please open Recent tomorrow.', 'Please open Recently tomorrow.', now)
  writeDraft(device, 'Please open Oristel tomorrow.', 'Please open Oristel tomorrow.')
  vm = await start()
  vm.call('on_action', 'chat.draft', 'Please open Oristelle tomorrow.')
  settle(vm)
  vm.call('on_action', 'chat.send', null)
  settle(vm)
  const kept = deviceRows('SELECT COUNT(*) AS n FROM dictation_correction')[0].n
  assert.ok(kept <= 64, 'the device keeps at most 64 corrections, saw ' + kept)
  vm.close()
})

await check('a finished topic shows its result as a wrapping button and lists the other links', async () => {
  const state = { requests: [], prefs: {}, logs: [], paired: true, opens: [] }
  const base = makeHost(state)
  const long = 'Read the full step-back review of where to focus next, including the Monday note'
  const ready = {
    id: 'focus', title: 'Where to focus', state: 'result_ready', summary: 'The review is up.',
    links: [
      { label: long, url: 'https://example.com/review' },
      { label: 'The weekly notes', url: 'https://example.com/notes' },
      { label: 'Do not open', url: 'javascript:alert(1)' },
    ],
  }
  const working = { id: 'work', title: 'Still going', state: 'in_progress', summary: 'Not ready.', links: [{ label: 'Draft', url: 'https://example.com/draft' }] }
  const finished = { id: 'ship', title: 'Shipped', state: 'done', links: [{ label: 'The release', url: 'https://example.com/release' }] }
  const topics = [ready, working, finished]
  const host = (name, args) => {
    if (name === 'open') { state.opens.push(args[0]); return null }
    if (name !== 'chat_query') return base(name, args)
    if (CONVERSATION.test(String(args[0]))) return base(name, args)
    return topicReplica(args[0], topics) ?? []
  }
  const vm = await createVM({ hostNames: [...HostNames, 'chat_query'], host, variant: 'wasm' })
  vm.load(closure('jevons'), 'jevons')
  vm.call('init', { pad_id: 'test', platform: 'android', capabilities: { chat_replica: true } })
  vm.call('on_status', { state: 'connected' })
  vm.invoke(state.requests.find(r => r[1] === '/v1/thread')[3], true, { configured: true, thread_id: 'scratch', messages: [], next: -1 }, 200)
  vm.call('on_chat', { state: 'live', seq: 2 })
  const open = (id) => { vm.call('on_action', 'topics.pick.' + id, null); return vm.call('view') }
  const view = open('focus')
  const button = find(view, 'topics.result.focus#1')
  assert.ok(button, 'the first link is a button')
  assert.equal(button.type, 'button')
  assert.equal(button.lines, undefined, 'the label is not cut to one line')
  assert.equal(button.line_limit, undefined)
  assert.equal(button.content.text, long, 'the label is the whole link name')
  assert.equal(button.label, long)
  const notes = find(view, 'topics.result.focus#2')
  assert.equal(notes.type, 'button', 'every link is a button')
  assert.equal(notes.content.text, 'The weekly notes')
  assert.equal(notes.content.lines, undefined)
  const flat = JSON.stringify(view)
  assert.equal(flat.includes('javascript:'), false, 'a script URL is not on the card')
  state.opens.length = 0
  vm.call('on_action', 'topics.result.focus#1', null)
  assert.deepEqual(state.opens, ['https://example.com/review'])
  vm.call('on_action', 'topics.result.focus#2', null)
  assert.deepEqual(state.opens, ['https://example.com/review', 'https://example.com/notes'])
  const workingView = open('work')
  assert.equal(find(workingView, 'topics.result.work#1')?.content.text, 'Draft', 'a topic still in progress shows its link')
  state.opens.length = 0
  vm.call('on_action', 'topics.result.work#1', null)
  assert.deepEqual(state.opens, ['https://example.com/draft'])
  const done = open('ship')
  const release = find(done, 'topics.result.ship#1')
  assert.equal(release.type, 'button')
  assert.equal(release.content.text, 'The release')
  vm.close()
})

await check('a theme is a gold chip in the same strip, and changing kind keeps its place (🎯T1474)', async () => {
  const BLUE = '#BFD4F0'
  const BLUE_OPEN = '#A8C3EC'
  const GOLD = '#F3D07A'
  const GOLD_OPEN = '#E4C36E'
  const GOLD_DARK = '#5A4614'
  const GOLD_OPEN_DARK = '#4E3C10'
  const INK_DARK = '#F8F1DC'
  const state = { requests: [], prefs: {}, logs: [], paired: true, opens: [], width: 900 }
  const base = makeHost(state)
  let version = 1
  const topics = [
    { id: 'game-revenue', badge: 'Revenue', title: 'Game revenue', state: 'result_ready', summary: 'The week', kind: 'theme',
      links: [{ label: 'The report', url: 'https://example.com/revenue' }] },
    { id: 'jevons', title: 'Jevons', state: 'in_progress', summary: 'Standalone' },
    { id: 'tarnby', title: 'Tarnby', state: 'waiting_on_owner', ask: 'Continue the trial?', kind: 'theme',
      options: [{ label: 'Yes', send: 'Yes' }] },
    { id: 'focus', title: 'Focus', state: 'result_ready', summary: 'Monday',
      links: [{ label: 'The review', url: 'https://example.com/focus' }] },
    { id: 'talk', title: 'Talk', state: 'in_progress', summary: 'Ordinary', kind: 'discussion' },
    { id: 'odd', title: 'Odd', state: 'in_progress', summary: 'Unknown kind', kind: 'rock' },
  ]
  const host = (name, args) => {
    if (name === 'screen') return { width: state.width, height: 800, safe: { top: 24, leading: 0, bottom: 20, trailing: 0 } }
    if (name === 'open') { state.opens.push(args[0]); return null }
    if (name !== 'chat_query') return base(name, args)
    if (CONVERSATION.test(String(args[0]))) return base(name, args)
    return topicReplica(args[0], topics, { version, focus: 'jevons' }) ?? []
  }
  const vm = await createVM({ hostNames: [...HostNames, 'chat_query'], host, variant: 'wasm' })
  vm.load(closure('jevons'), 'jevons')
  vm.call('init', { pad_id: 'test', platform: 'android', capabilities: { chat_replica: true } })
  vm.call('on_status', { state: 'connected' })
  vm.invoke(state.requests.find(r => r[1] === '/v1/thread')[3], true, { configured: true, thread_id: 'scratch', messages: [], next: -1 }, 200)
  const sync = () => vm.call('on_chat', { state: 'live', seq: ++version })
  sync()
  const face = (view, id) => {
    const chip = find(view, 'topics.pick.' + id)
    let found = null
    const walk = (n) => {
      if (!n || typeof n !== 'object' || found) return
      if (n !== chip && n.type === 'zstack' && n.background && n.border) found = n
      for (const v of Object.values(n)) {
        if (Array.isArray(v)) v.forEach(walk)
        else if (v && typeof v === 'object') walk(v)
      }
    }
    walk(chip)
    return found
  }
  const ink = (view, id) => {
    const chip = find(view, 'topics.pick.' + id)
    let color = null
    const walk = (n) => {
      if (!n || typeof n !== 'object' || color) return
      if (n.type === 'text' && n.color && n.color !== '#00000000' && n.text !== '▾' && n.text !== '▴') color = n.color
      for (const v of Object.values(n)) {
        if (Array.isArray(v)) v.forEach(walk)
        else if (v && typeof v === 'object') walk(v)
      }
    }
    walk(chip)
    return color
  }
  const order = (view) => {
    const out = []
    const walk = (n) => {
      if (Array.isArray(n)) return n.forEach(walk)
      if (n && typeof n === 'object') {
        if (typeof n.id === 'string' && n.id.startsWith('topics.pick.')) out.push(n.id.slice('topics.pick.'.length))
        Object.values(n).forEach(walk)
      }
    }
    walk(view)
    return out
  }
  let view = vm.call('view')
  const flat = JSON.stringify(view)
  assert.equal(flat.includes('Themes'), false, 'no Themes heading')
  assert.equal(flat.includes('Discussions'), false, 'no Discussions heading')
  assert.deepEqual(order(view), ['tarnby', 'jevons', 'game-revenue', 'focus', 'talk', 'odd'], 'the open topic, then the one under discussion, then the file order')
  const selected = face(view, 'tarnby')
  assert.equal(selected.background, GOLD_OPEN, 'the open theme stays gold')
  assert.equal(selected.border.color, 'accent')
  assert.equal(selected.border.width, 3)
  assert.equal(face(view, 'game-revenue').background, GOLD)
  assert.equal(face(view, 'jevons').background, '#FFF6D6', 'under discussion stays the pale mark, not the theme gold')
  assert.equal(face(view, 'focus').background, BLUE)
  assert.equal(face(view, 'talk').background, BLUE, 'kind discussion is a discussion')
  assert.equal(face(view, 'odd').background, BLUE, 'an unknown kind is a discussion')
  assert.match(find(view, 'topics.pick.tarnby').label, /, theme/)
  assert.match(find(view, 'topics.pick.jevons').label, /under discussion/)
  assert.equal(/, theme/.test(find(view, 'topics.pick.jevons').label), false)
  assert.equal(/, theme/.test(find(view, 'topics.pick.focus').label), false)
  const before = order(view)
  topics[1].kind = 'theme'
  sync()
  view = vm.call('view')
  assert.deepEqual(order(view), before, 'promoting a topic does not move it or select it')
  assert.equal(face(view, 'jevons').background, GOLD)
  assert.equal(face(view, 'tarnby').border.color, 'accent', 'the open topic stays the one that was open')
  assert.match(find(view, 'topics.pick.jevons').label, /, theme/)
  vm.call('on_action', 'topics.pick.focus', null)
  view = vm.call('view')
  assert.equal(face(view, 'focus').background, BLUE_OPEN)
  assert.equal(face(view, 'focus').border.color, 'accent')
  assert.equal(face(view, 'tarnby').background, GOLD, 'a waiting theme keeps its gold when it is not the open one')
  assert.equal(face(view, 'tarnby').border.color, '#C2410C', 'the waiting border stays')
  assert.equal(face(view, 'tarnby').border.width, 2)
  const review = find(view, 'topics.result.focus#1')
  assert.equal(review.type, 'button')
  assert.equal(review.content.text, 'The review', 'the weekly review stays a topic with its link')
  vm.call('on_action', 'topics.pick.game-revenue', null)
  view = vm.call('view')
  assert.equal(face(view, 'game-revenue').background, GOLD_OPEN)
  assert.equal(face(view, 'game-revenue').border.color, 'accent')
  const report = find(view, 'topics.result.game-revenue#1')
  assert.equal(report.type, 'button')
  assert.equal(report.content.text, 'The report')
  delete topics[2].kind
  sync()
  view = vm.call('view')
  assert.equal(face(view, 'game-revenue').border.color, 'accent', 'demotion does not move the selection')
  assert.equal(face(view, 'tarnby').background, BLUE)
  assert.equal(/, theme/.test(find(view, 'topics.pick.tarnby').label), false)
  assert.equal(face(view, 'tarnby').border.color, '#C2410C')
  vm.call('on_appearance', 'dark')
  view = vm.call('view')
  assert.equal(face(view, 'game-revenue').background, GOLD_OPEN_DARK)
  assert.equal(ink(view, 'game-revenue'), INK_DARK)
  assert.equal(face(view, 'jevons').background, GOLD_DARK)
  assert.equal(face(view, 'focus').background, BLUE, 'discussions stay the same blue in the dark')
  assert.equal(face(view, 'tarnby').background, BLUE)
  state.width = 344
  view = vm.call('view')
  const narrow = JSON.stringify(view)
  assert.equal(narrow.includes('Themes'), false)
  assert.equal(narrow.includes('Discussions'), false)
  if (find(view, 'topics.chevron')) vm.call('on_action', 'topics.chevron', null)
  view = vm.call('view')
  for (const id of ['game-revenue', 'jevons', 'tarnby', 'focus']) assert.ok(find(view, 'over/topics.pick.' + id), id + ' is on the narrow strip')
  assert.equal(find(view, 'over/topics.pick.focus').children[0].children[0].background, BLUE)
  vm.close()
})

// What was dictated and left unsent in the conversation, as its row.
function writeDraft(device, text, heard) {
  device.prepare(`INSERT INTO thread_draft (thread_id, rev, text, heard, voice, updated_at) VALUES ('scratch', 1, ?, ?, 1, 0)
    ON CONFLICT(thread_id) DO UPDATE SET rev = rev + 1, text = excluded.text, heard = excluded.heard, voice = 1`).run(text, heard)
}

// A composer on a device database, the harness the correction guards share.
async function openComposer(page) {
  const device = new DatabaseSync(':memory:')
  const deviceRows = (sql, args) => device.prepare(sql).all(...(Array.isArray(args) ? args : [])).map(r => ({ ...r }))
  const state = { requests: [], prefs: {}, logs: [], paired: true, padState: {}, events: [] }
  const control = { failPrune: false }
  const base = makeHost(state)
  const replica = conversationReplica(page ?? { configured: true, thread_id: 'scratch', edits: true, messages: [], next: -1 })
  let ids = 0, callbacks = []
  const host = (name, args) => {
    if (name === 'event') { state.events.push(args); return null }
    switch (name) {
      case 'device_schema': for (const ddl of args[0]) device.exec(ddl.replace(/^CREATE TABLE /, 'CREATE TABLE IF NOT EXISTS ')); return true
      case 'device_exec':
        if (control.failPrune && String(args[0]).includes('DELETE FROM dictation_correction')) throw new Error('prune refused')
        return device.prepare(args[0]).run(...(Array.isArray(args) ? args[1] : [])).changes
      case 'device_query': return deviceRows(args[0], args[1])
      case 'request_id': return 'id-' + ++ids
      case 'pad_state':
        if (args[1] == null) delete state.padState[args[0]]
        else state.padState[args[0]] = args[1]
        return true
      case 'chat_info': return { state: 'live' }
      case 'chat_query':
        return replica.owns(args[0]) ? replica.query(args[0], args[1]) : []
    }
    if (name === 'after' && !args[0]) callbacks.push(args[1])
    return base(name, args)
  }
  const settle = vm => { for (let i = 0; callbacks.length && i < 24; i++) vm.invoke(callbacks.shift()) }
  const start = async () => {
    callbacks = []
    const vm = await createVM({ hostNames: [...HostNames, 'chat_info', 'request_id', 'chat_query', 'pad_state'], host })
    vm.load(shipped, 'jevons')
    vm.call('init', { pad_id: 'lab', platform: 'android', capabilities: { chat_replica: true } })
    vm.call('on_status', { state: 'connected' })
    vm.call('view')
    settle(vm)
    return vm
  }
  return { device, deviceRows, state, control, settle, start, replica }
}

await check('a Mac request starts once, seals for Signal and offers Stop on the Fold', async () => {
  const facts = deviceFacts()
  const chat = facts.replica.db
  const ddl = readFileSync(new URL('../../service/chat.sql', import.meta.url), 'utf8')
  for (const [sql] of ddl.matchAll(/CREATE TABLE location_\w+ \([^;]+;/g)) chat.exec(sql)
  facts.replica.set({ configured: true, thread_id: 'scratch', messages: [], next: -1 })
  const base = makeHost({ requests: [], prefs: {}, logs: [], paired: true })
  const starts = []
  const idle = { on: false, request_id: '', signal_self: true }
  let status = idle
  let schemaReady
  const host = (name, args) => {
    switch (name) {
      case 'device_schema':
        schemaReady = args[1]
        return facts.host.device_schema(args[0])
      case 'chat_info': return { state: 'live' }
      case 'chat_query': return args[0].includes('location_') ? facts.replica.query(...args) : facts.host.chat_query(...args)
      case 'live_location': return status
      case 'live_location_start': starts.push(args); return null
      case 'live_location_stop': status = idle; return null
    }
    return name in facts.host ? facts.host[name](...args) : base(name, args)
  }
  const open = async (asyncSchema = false) => {
    const vm = await createVM({ hostNames: [...HostNames, 'live_location', 'live_location_start', 'live_location_stop'], host })
    vm.load(shipped, 'jevons')
    vm.call('init', { pad_id: 'android-lab', platform: 'android', capabilities: { chat_replica: true, device_schema_async: asyncSchema } })
    vm.call('on_status', { state: 'connected' })
    vm.call('view')
    return vm
  }
  let vm = await open()
  const sync = (state = 'live') => vm.call('on_chat', { state })
  const request = (id, recipient, deadline = Date.now() + 120000) => {
    chat.prepare(`INSERT INTO location_request (request_id, device_id, recipient, duration_ms, requested_at, deadline, state)
      VALUES (?, 'fold', ?, 1800000, ?, ?, 'requested')`).run(id, recipient, Date.now(), deadline)
  }
  request('expired', 'self', 1)
  sync()
  request('other', 'person')
  sync()
  request('valid', 'self')
  sync('syncing')
  assert.equal(starts.length, 0)
  sync()
  sync()
  assert.equal(starts.length, 1)
  const [options, answer] = starts[0]
  assert.deepEqual(options, { request_id: 'valid', duration_ms: 1800000, recipient: 'Signal Note to Self', signal_self: true })
  status = { ...idle, ...options, on: true, id: 'lab-share', until: Date.now() + options.duration_ms }
  vm.invoke(answer, { id: status.id, until: status.until, sealed_secret: 'opaque' })
  const sheet = () => vm.call('view').root.sheet.node
  assert.equal(find(sheet(), 'liveloc.ask'), null)
  const heading = find(sheet(), 'active.open')
  assert.equal(heading.on_tap, undefined, 'the share no longer occupies the bar')
  assert.deepEqual(facts.query('SELECT link, sealed_secret FROM location_share JOIN location_signal USING (share_id)'), [{ link: '', sealed_secret: 'opaque' }])
  chat.exec("UPDATE location_request SET state = 'ended' WHERE request_id = 'valid'")
  sync()
  assert.equal(status.on, false)
  const rest = find(sheet(), 'active.open')
  assert.equal(rest.on_tap, undefined)
  assert.equal(rest.label, 'Jevons')
  const box = (h) => [h.spacing, h.min_height, h.children.length]
  assert.deepEqual(box(rest), box(heading), 'the mark coming and going changes no size of the heading')
  assert.equal(find(sheet(), 'active.open.signal'), null, 'no mark at rest')
  assert.deepEqual(facts.query('SELECT share_id FROM location_stop'), [{ share_id: 'lab-share' }])
  request('denied', 'self')
  sync()
  vm.invoke(starts[1][1], { error: 'denied' })
  assert.deepEqual(facts.query("SELECT failure FROM location_attempt WHERE request_id = 'denied'"), [{ failure: 'permission' }])
  vm.close()
  vm = await open()
  sync()
  assert.equal(starts.length, 2, 'a VM reload cannot repeat a request')
  vm.close()
  request('cold', 'self')
  vm = await open(true)
  sync()
  assert.equal(starts.length, 2, 'the device must record the attempt first')
  vm.invoke(schemaReady, true)
  assert.equal(starts.length, 3, 'the first chat sync can precede the device schema')
  const [cold, finish] = starts[2]
  status = { ...idle, ...cold, on: true, id: 'cold-share', until: Date.now() + cold.duration_ms }
  vm.invoke(finish, { id: status.id, until: status.until, sealed_secret: 'opaque' })
  vm.call('on_action', 'liveloc.stop.cold-share', null)
  assert.equal(status.on, false)
  assert.deepEqual(facts.query("SELECT share_id FROM location_stop WHERE share_id = 'cold-share'"), [{ share_id: 'cold-share' }])
  request('refused', 'self')
  sync()
  vm.invoke(starts.at(-1)[1], { error: 'Android refused promotion', refused: true })
  assert.deepEqual(facts.query("SELECT failure FROM location_attempt WHERE request_id = 'refused'"), [{ failure: 'foreground' }])
  assert.deepEqual(facts.query('SELECT share_id FROM location_signal'), [])
  assert.deepEqual(facts.query('SELECT id FROM owner_message'), [])
  // The Mac records it failed. The problem is a topic of its own.
  chat.exec("UPDATE location_request SET state = 'failed', problem = 'Android did not let the share start.' WHERE request_id = 'refused'")
  sync()
  assert.equal(find(sheet(), 'active.open').on_tap, undefined)
  vm.call('on_action', 'liveloc.dismiss', null)
  assert.deepEqual(facts.query("SELECT failure, seen FROM location_attempt WHERE request_id = 'refused'"), [{ failure: 'foreground', seen: 1 }])
  vm.close()
})

// A Mac request on a phone that has not yet been allowed location (docs/design/live-location.md):
// the owner is asked, nothing is claimed while Android's prompt is up, and the share starts
// when access is granted. The shared harness answers host.permission from `perm`.
async function locationAccess(perm, front = true) {
  const facts = deviceFacts()
  const chat = facts.replica.db
  const ddl = readFileSync(new URL('../../service/chat.sql', import.meta.url), 'utf8')
  for (const [sql] of ddl.matchAll(/CREATE TABLE location_\w+ \([^;]+;/g)) chat.exec(sql)
  facts.replica.set({ configured: true, thread_id: 'scratch', messages: [], next: -1 })
  const base = makeHost({ requests: [], prefs: {}, logs: [], paired: true })
  const idle = { on: false, request_id: '', signal_self: true }
  const seen = { starts: [], asked: [], notices: [], opened: [], status: idle }
  const host = (name, args) => {
    switch (name) {
      case 'chat_info': return { state: 'live' }
      case 'chat_query': return args[0].includes('location_') ? facts.replica.query(...args) : facts.host.chat_query(...args)
      case 'live_location': return seen.status
      case 'live_location_start': seen.starts.push(args); return null
      case 'live_location_notice': seen.notices.push(args[0]); return null
      case 'permission': {
        const [name2, opts, cb] = args
        if (opts && opts.request) seen.asked.push({ name: name2, cb })
        return perm[name2] || 'denied'
      }
      case 'open': seen.opened.push(args[0]); return null
    }
    return name in facts.host ? facts.host[name](...args) : base(name, args)
  }
  const vm = await createVM({ hostNames: [...HostNames, 'live_location', 'live_location_start', 'live_location_notice'], host })
  vm.load(shipped, 'jevons')
  vm.call('init', { pad_id: 'android-lab', platform: 'android', capabilities: { chat_replica: true, permission: true, open: true } })
  vm.call('on_status', { state: 'connected' })
  vm.call('view')
  if (!front) vm.call('on_lifecycle', 'background')
  chat.prepare(`INSERT INTO location_request (request_id, device_id, recipient, duration_ms, requested_at, deadline, state)
    VALUES ('r1', 'fold', 'self', 1800000, ?, ?, 'requested')`).run(Date.now(), Date.now() + 120000)
  const sheet = () => vm.call('view').root.sheet.node
  return { vm, facts, seen, perm, sync: () => vm.call('on_chat', { state: 'live' }), sheet, idle }
}
const FINE = 'android.permission.ACCESS_FINE_LOCATION'
const ALWAYS = 'android.permission.ACCESS_BACKGROUND_LOCATION'

await check('a Mac request with no location access asks the owner once, holds the request, and starts on grant', async () => {
  const w = await locationAccess({})
  w.sync()
  w.sync()
  assert.equal(w.seen.asked.length, 1, 'Android is asked once, not on every sync')
  assert.equal(w.seen.asked[0].name, FINE)
  assert.equal(w.seen.starts.length, 0, 'nothing starts while the prompt is up')
  assert.deepEqual(w.facts.query('SELECT request_id FROM location_attempt'), [], 'the request is not claimed while the owner is being asked')
  assert.match(find(w.sheet(), 'liveloc.access.text').text, /Precise.*While using the app/)
  w.perm[FINE] = 'granted'
  w.vm.invoke(w.seen.asked[0].cb, { state: 'granted' })
  assert.equal(w.seen.starts.length, 1, 'access granted starts the held request')
  assert.deepEqual(w.seen.notices.slice(-1), ['clear'])
  w.vm.close()
})

await check('a Mac request the owner refuses fails at once, claimed, with the step to take in Settings', async () => {
  const w = await locationAccess({})
  w.sync()
  w.vm.invoke(w.seen.asked[0].cb, { state: 'blocked' })
  assert.equal(w.seen.starts.length, 0)
  assert.deepEqual(w.facts.query("SELECT failure FROM location_attempt WHERE request_id = 'r1'"), [{ failure: 'permission' }])
  assert.match(find(w.sheet(), 'liveloc.access.text').text, /Permissions, then Location/)
  w.vm.call('on_action', 'liveloc.access.settings', null)
  assert.equal(w.seen.opened.length, 1, 'the card opens the app\'s Settings page')
  w.sync()
  assert.equal(w.seen.asked.length, 1, 'a refused request never prompts again')
  w.vm.close()
})

await check('a Mac request that arrives with the app behind posts a notice and prompts when Jevons opens', async () => {
  const w = await locationAccess({}, false)
  w.sync()
  w.sync()
  assert.deepEqual(w.seen.notices, ['open'], 'one notice, however many syncs')
  assert.equal(w.seen.asked.length, 0, 'Android cannot prompt from behind')
  assert.deepEqual(w.facts.query('SELECT request_id FROM location_attempt'), [])
  w.vm.call('on_lifecycle', 'active')
  assert.equal(w.seen.asked.length, 1, 'the prompt comes when the app is in front')
  w.vm.close()
})

await check('after a share starts without Allow all the time, the owner is shown the one step left', async () => {
  const w = await locationAccess({ [FINE]: 'granted' })
  w.sync()
  assert.equal(w.seen.starts.length, 1)
  const [options, answer] = w.seen.starts[0]
  const live = { ...w.idle, ...options, on: true, id: 'share-1', until: Date.now() + options.duration_ms }
  w.seen.status = live
  w.vm.invoke(answer, { id: live.id, until: live.until, sealed_secret: 'opaque' })
  assert.match(find(w.sheet(), 'liveloc.access.text').text, /Allow all the time/)
  w.vm.call('on_action', 'liveloc.access.background', null)
  assert.equal(w.seen.asked.length, 1)
  assert.equal(w.seen.asked[0].name, ALWAYS)
  w.perm[ALWAYS] = 'granted'
  w.vm.invoke(w.seen.asked[0].cb, { state: 'granted' })
  assert.equal(find(w.sheet(), 'liveloc.access'), null, 'the step card leaves once it is done')
  w.vm.close()
})

function correctionCount(h, where = '') {
  const sql = 'SELECT COUNT(*) AS n FROM dictation_correction' + (where ? ' WHERE ' + where : '')
  return h.deviceRows(sql)[0].n
}

await check('a failed prune is reported on open and on send', async () => {
  const h = await openComposer()
  h.control.failPrune = true
  let vm = await h.start()
  const reported = () => h.state.events.some((e) => e[0] === 'client.error' && String(e[1]).includes('could not drop old dictation corrections'))
  assert.equal(reported(), true, 'opening reports a failed prune')
  vm.close()
  h.control.failPrune = false
  h.state.events = []
  vm = await h.start()
  assert.equal(h.state.events.some((e) => e[0] === 'client.error'), false, 'a prune that succeeds stays quiet')
  h.control.failPrune = true
  vm.call('on_action', 'chat.draft', 'A typed note after the prune failed')
  h.settle(vm)
  vm.call('on_action', 'chat.send', null)
  h.settle(vm)
  assert.equal(reported(), true, 'sending reports a failed prune')
  vm.close()
})

await check('old corrections are dropped when the chat opens, before any send', async () => {
  const h = await openComposer()
  let vm = await h.start()
  const now = Date.now()
  const old = now - 5 * 24 * 60 * 60 * 1000
  const ins = h.device.prepare('INSERT INTO dictation_correction (id, heard, written, corrected_at) VALUES (?, ?, ?, ?)')
  for (let i = 0; i < 10; i++) ins.run('old-' + i, 'Please open Ancient tomorrow.', 'Please open Anciently tomorrow.', old)
  for (let i = 0; i < 5; i++) ins.run('recent-' + i, 'Please open Recent tomorrow.', 'Please open Recently tomorrow.', now)
  vm.close()
  vm = await h.start()
  assert.equal(h.deviceRows('SELECT COUNT(*) AS n FROM dictation_correction WHERE corrected_at <= ?', [old])[0].n, 0, 'old rows go at startup')
  assert.equal(correctionCount(h), 5, 'fewer than 64 recent rows stay, so age is not the cap')
  vm.close()
})

// The owner, 2026-12-22: "This is home" saved a place and the message vanished with no
// answer. A command the pad takes itself is a conversation: the words stay as the owner's
// message, Jevons replies under them, on this device and on the others, and the agent hears
// neither (acknowledge.luau, commandnotes.go).
const everyText = (node, out = []) => {
  if (node && typeof node === 'object') {
    if (typeof node.text === 'string') out.push(node.text)
    for (const v of Object.values(node)) everyText(v, out)
  }
  return out
}
await check('a command the pad takes is answered in the conversation, here and on the other device, and never sent', async () => {
  const h = await openComposer({ configured: true, thread_id: 'scratch', edits: true, messages: [
    { id: 'm1', from: 'agent', position: 40, text: 'Earlier reply', at: '2026-12-22T07:00:00.000Z', run: 'r1', message_id: 'm1' }], next: -1 })
  let vm = await h.start()
  const posted = () => h.state.requests.filter((r) => /send|message|forward/i.test(JSON.stringify(r))).length
  const before = posted()
  vm.call('on_action', 'chat.draft', 'Stop sharing my location—')
  h.settle(vm)
  vm.call('on_action', 'chat.send', null)
  h.settle(vm)
  assert.equal(h.deviceRows('SELECT COUNT(*) AS n FROM owner_message')[0].n, 0, 'the words are not a message to the agent')
  assert.equal(posted(), before, 'nothing went to the agent')
  const [note] = h.deviceRows('SELECT said, reply, thread_id, position FROM command_note')
  assert.deepEqual({ said: note.said, reply: note.reply, thread_id: note.thread_id }, { said: 'Stop sharing my location—', reply: 'Stopped sharing your location.', thread_id: 'scratch' })
  assert.ok(note.position > 40 && note.position < 41, 'after the newest message, before any later one')
  const texts = everyText(vm.call('view'))
  const said = texts.indexOf('Stop sharing my location—'), replied = texts.indexOf('Stopped sharing your location.')
  assert.ok(said >= 0 && replied > said, 'the owner’s words and Jevons’s reply are in the conversation, in that order')
  assert.ok(texts.indexOf('Earlier reply') < said, 'after what was already said')
  assert.equal(h.deviceRows('SELECT text FROM thread_draft').every((r) => r.text === ''), true, 'the box is empty')
  // Another device has the service's copy and no row of its own.
  const other = await openComposer({ configured: true, thread_id: 'scratch', edits: true, messages: [
    { id: 'm1', from: 'agent', position: 40, text: 'Earlier reply', at: '2026-12-22T07:00:00.000Z', run: 'r1', message_id: 'm1' }], next: -1 })
  other.replica.db.prepare('INSERT INTO command_note_shared (id, thread_id, said, reply, at, position, updated) VALUES (?,?,?,?,?,?,?)')
    .run('n1', 'scratch', 'This is my home', 'Saved home.', Date.now(), 40.0002, Date.now())
  const vm2 = await other.start()
  const seen = everyText(vm2.call('view'))
  assert.ok(seen.includes('This is my home') && seen.includes('Saved home.'), 'the other device shows it too')
  // A revised reply is the one shown.
  other.replica.db.prepare('UPDATE command_note_shared SET reply = ?, updated = updated + 1').run("Couldn’t save home: no precise fix.")
  vm2.call('on_chat', { state: 'live' })
  const revised = everyText(vm2.call('view'))
  assert.ok(revised.includes("Couldn’t save home: no precise fix.") && !revised.includes('Saved home.'))
  vm.close(); vm2.close()
})

await check('a typed send drops old corrections without keeping a new one', async () => {
  const h = await openComposer()
  const vm = await h.start()
  const now = Date.now()
  const old = now - 5 * 24 * 60 * 60 * 1000
  const ins = h.device.prepare('INSERT INTO dictation_correction (id, heard, written, corrected_at) VALUES (?, ?, ?, ?)')
  for (let i = 0; i < 10; i++) ins.run('old-' + i, 'Please open Ancient tomorrow.', 'Please open Anciently tomorrow.', old)
  for (let i = 0; i < 5; i++) ins.run('recent-' + i, 'Please open Recent tomorrow.', 'Please open Recently tomorrow.', now)
  vm.call('on_action', 'chat.draft', 'A typed note for the prune')
  h.settle(vm)
  vm.call('on_action', 'chat.send', null)
  h.settle(vm)
  assert.equal(h.deviceRows('SELECT COUNT(*) AS n FROM dictation_correction WHERE corrected_at <= ?', [old])[0].n, 0, 'a typed send drops old rows')
  assert.equal(correctionCount(h), 5, 'the typed send keeps no correction of its own')
  for (let i = 0; i < 80; i++) ins.run('more-' + i, 'Please open Recent tomorrow.', 'Please open Recently tomorrow.', now)
  vm.call('on_action', 'chat.draft', 'Another typed note for the prune')
  h.settle(vm)
  vm.call('on_action', 'chat.send', null)
  h.settle(vm)
  const kept = correctionCount(h)
  assert.ok(kept <= 64, 'a typed send keeps at most 64 corrections, saw ' + kept)
  vm.close()
})

await check('a correction with an address or of a one-word message is not kept; two words heard for one are', async () => {
  const h = await openComposer()
  let vm = await h.start()
  vm.close()
  writeDraft(h.device, 'Please open Vellkeyora tomorrow.', 'Please open Vellkeyora tomorrow.')
  vm = await h.start()
  vm.call('on_action', 'chat.draft', 'Please open user@host tomorrow.')
  h.settle(vm)
  vm.call('on_action', 'chat.send', null)
  h.settle(vm)
  assert.equal(correctionCount(h), 0, 'an address is not kept')
  vm.close()
  writeDraft(h.device, 'Open Vellkeyora.', 'Open Vellkeyora.')
  vm = await h.start()
  vm.call('on_action', 'chat.draft', 'Open Velkiora.')
  h.settle(vm)
  vm.call('on_action', 'chat.send', null)
  h.settle(vm)
  assert.equal(correctionCount(h), 0, 'two words have nothing around the word to vet it by')
  vm.close()
  // The recogniser wrote two words for one name (the owner, 2026-12-19).
  writeDraft(h.device, 'Please ask Solo Mun about lunch tomorrow.', 'Please ask Solo Mun about lunch tomorrow.')
  vm = await h.start()
  vm.call('on_action', 'chat.draft', 'Please ask Solomon about lunch tomorrow.')
  h.settle(vm)
  vm.call('on_action', 'chat.send', null)
  h.settle(vm)
  assert.deepEqual(h.deviceRows('SELECT heard, written, said, message FROM dictation_correction'), [{
    heard: 'Please ask Solo Mun about lunch tomorrow.', written: 'Please ask Solomon about lunch tomorrow.',
    said: 'Please ask Solo Mun about lunch tomorrow.', message: '',
  }], 'a different word count is kept, with every word that was dictated')
  vm.close()
})

await check('an empty recovered draft does not keep what was heard', async () => {
  const h = await openComposer()
  let vm = await h.start()
  vm.close()
  writeDraft(h.device, '', 'Please open Vellkeyora tomorrow.')
  vm = await h.start()
  vm.call('on_action', 'chat.draft', 'Please open Velkiora tomorrow.')
  h.settle(vm)
  vm.call('on_action', 'chat.send', null)
  h.settle(vm)
  assert.equal(correctionCount(h), 0, 'an empty draft recovered no heard words')
  vm.close()
})

await check('a send the owner typed over entirely is not a correction', async () => {
  const h = await openComposer()
  let vm = await h.start()
  vm.close()
  writeDraft(h.device, 'Please open Vellkeyora tomorrow.', 'Please open Vellkeyora tomorrow.')
  vm = await h.start()
  vm.call('on_action', 'chat.draft', 'Ship weekly notes today.')
  h.settle(vm)
  vm.call('on_action', 'chat.send', null)
  h.settle(vm)
  assert.equal(correctionCount(h), 0, 'words with no overlap were typed, not dictated')
  vm.close()
})

await check('opening an edit clears what was heard, and cancelling restores it', async () => {
  const h = await openComposer({
    configured: true, thread_id: 'scratch', edits: true, next: 1,
    messages: [{ from: 'owner', id: 'item-1', message_id: 'msg-owner-1', text: 'Ship the weekly notes today.', position: 1 }],
  })
  let vm = await h.start()
  vm.close()
  writeDraft(h.device, 'Please open Vellkeyora tomorrow.', 'Please open Vellkeyora tomorrow.')
  vm = await h.start()
  const heard = h.deviceRows('SELECT heard FROM thread_draft WHERE thread_id = \'scratch\'')[0].heard
  assert.equal(heard, 'Please open Vellkeyora tomorrow.', 'the draft came back with what was heard')
  const view = JSON.stringify(vm.call('view'))
  const bubble = view.match(/chat\.bubble\.(\d+)/)
  assert.ok(bubble, 'the owner message can be edited')
  vm.call('on_action', 'chat.bubble.' + bubble[1] + '.long_press', null)
  h.settle(vm)
  assert.equal(h.deviceRows('SELECT heard FROM thread_draft WHERE thread_id = \'scratch\'')[0].heard, '', 'opening an edit clears what was heard')
  vm.call('on_action', 'chat.edit.cancel', null)
  h.settle(vm)
  assert.equal(h.deviceRows('SELECT heard FROM thread_draft WHERE thread_id = \'scratch\'')[0].heard, 'Please open Vellkeyora tomorrow.', 'cancelling the edit puts it back')
  vm.call('on_action', 'chat.draft', 'Please open Velkiora tomorrow.')
  h.settle(vm)
  vm.call('on_action', 'chat.send', null)
  h.settle(vm)
  assert.equal(correctionCount(h), 1, 'the restored words are the correction')
  vm.close()
})

// The owner's own case (2026-12-19): the message was sent with "Solo Mun" in
// it and corrected a minute later, as an edit.
await check('an edit of a message dictated here is evidence about that message; of a typed one, none', async () => {
  const h = await openComposer()
  let vm = await h.start()
  vm.close()
  const sent = 'Please ask Solo Mun about lunch tomorrow.'
  writeDraft(h.device, sent, sent)
  vm = await h.start()
  vm.call('on_action', 'chat.send', null)
  h.settle(vm)
  assert.equal(correctionCount(h), 0, 'sent as it was heard: nothing was corrected')
  const [row] = h.deviceRows('SELECT pk, id FROM owner_message')
  const landed = h.replica.land(row.pk, row.id)
  vm.call('on_action', 'chat.draft', 'Typed by hand, this one is.')
  h.settle(vm)
  vm.call('on_action', 'chat.send', null)
  h.settle(vm)
  const [, typed] = h.deviceRows('SELECT pk, id FROM owner_message ORDER BY pk')
  const typedLanded = h.replica.land(typed.pk, typed.id)
  h.replica.set({ configured: true, thread_id: 'scratch', edits: true, next: 2, messages: [
    { from: 'owner', id: 'item-1', message_id: landed, text: sent, position: 1 },
    { from: 'owner', id: 'item-2', message_id: typedLanded, text: 'Typed by hand, this one is.', position: 2 },
  ] })
  vm.call('on_chat', {})
  h.settle(vm)
  const bubbles = [...new Set([...JSON.stringify(vm.call('view')).matchAll(/chat\.bubble\.(\d+)/g)].map((m) => m[1]))]
  assert.ok(bubbles.length >= 2, 'both messages can be edited')
  const edit = (bubble, text) => {
    vm.call('on_action', 'chat.bubble.' + bubble + '.long_press', null)
    h.settle(vm)
    vm.call('on_action', 'chat.draft', text)
    h.settle(vm)
    vm.call('on_action', 'chat.send', null)
    h.settle(vm)
  }
  edit(bubbles[0], 'Please ask Solomon about lunch tomorrow.')
  assert.deepEqual(h.deviceRows('SELECT heard, written, said, message FROM dictation_correction'), [{
    heard: sent, written: 'Please ask Solomon about lunch tomorrow.', said: sent, message: row.id,
  }], 'the edit is evidence about the message that was dictated, with the words dictated into it')
  assert.notEqual(h.deviceRows('SELECT id FROM dictation_correction')[0].id, row.id, 'under the edit\'s own id')
  edit(bubbles[1], 'Typed by hand, this one was.')
  assert.equal(correctionCount(h), 1, 'an edit of a typed message is no evidence')
  vm.close()
})

await check('a refused message sent again is not a second correction', async () => {
  const h = await openComposer()
  let vm = await h.start()
  vm.close()
  writeDraft(h.device, 'Please open Velkiora tomorrow.', 'Please open Vellkeyora tomorrow.')
  vm = await h.start()
  vm.call('on_action', 'chat.send', null)
  h.settle(vm)
  assert.equal(correctionCount(h), 1)
  const [sent] = h.deviceRows('SELECT pk, id FROM owner_message')
  h.replica.refuse(sent.pk, sent.id, 'no')
  vm.call('on_chat', {})
  vm.call('on_action', 'chat.retry.' + sent.id, null)
  h.settle(vm)
  assert.deepEqual(h.deviceRows('SELECT resends FROM owner_message ORDER BY pk'), [{ resends: null }, { resends: sent.id }])
  assert.equal(correctionCount(h), 1, 'the same words again are not a first send')
  vm.close()
})

async function topicFixture(notifications = false, modules = shipped, wall = Date.now) {
  const shade = new Map(), reads = [], opens = [], calls = [], answerCbs = [], hooks = {}
  // Time passing on the device moves both its clocks: the wall clock (Date.now, which the VM's
  // os.time reads) and the uptime (host.now). An uptime that ran ahead of the wall clock would be
  // a clock put back, which clock.luau follows (clock_test.mjs).
  let elapsed = 0
  Date.now = () => wall() + elapsed * 1000
  const device = new DatabaseSync(':memory:')
  const deviceRows = (sql, args) => device.prepare(sql).all(...(Array.isArray(args) ? args : [])).map(r => ({ ...r }))
  const chat = new DatabaseSync(':memory:')
  chat.exec(readFileSync(new URL('../../service/chat.sql', import.meta.url), 'utf8'))
  chat.exec(readFileSync(new URL('../../service/presence.sql', import.meta.url), 'utf8'))
  chat.exec(readFileSync(new URL('../../service/hold.sql', import.meta.url), 'utf8'))
  chat.exec(`INSERT INTO topic_source VALUES(1,1,'one','','[{"id":"1h","label":"One hour"}]','','{}','{}');
    INSERT INTO topic_selected VALUES(1,'lunch',100,'other','','tap');
    INSERT INTO topic (pk,id,ord,badge,title,state,summary,ask,ask_hash,options,detail,answered_hash,snoozed_until,icon,links,asks,thread,repo,push_key,needs,fallback,secret) VALUES
      (1,'lunch',1,'','Lunch','in_progress','Beside the river','','l1','[]','','',0,'','{}','[]','','','','','null','null'),
      (2,'walk',2,'','Walk','waiting_on_owner','','Where?','w1','[{"label":"Park","send":"At the park."}]','','',0,'','{}','[]','','','','','null','null')`)
  const requests = [], queries = []
  const state = { requests: [], prefs: {}, logs: [], paired: true, fields: [], listens: [] }
  const base = makeHost(state)
  // (The conversation's rows are with the topics, in the service's own schema.)
  const replica = conversationReplica({ configured: true, thread_id: 'scratch', messages: [{ id: 'visible', from: 'agent', text: 'Hello', position: 42 }], next: 50 }, { db: chat })
  let ids = 0, callbacks = [], tables = []
  // The timers with a delay (the thread's poll), by the delay they were set for.
  const late = []
  const faults = {}
  // What the host's measure says the measured content's height is.
  const measured = {}
  const host = (name, args) => {
    calls.push(JSON.stringify([name, args]))
    switch (name) {
      case 'open': opens.push(args[0]); return null
      case 'measure': return measured.height === undefined ? null : { width: 300, height: measured.height }
      case 'now': return wall() / 1000 + elapsed
      case 'notifications': return [...shade.values()]
      case 'notify': shade.set(args[0].id, args[0]); return null
      case 'cancel_notification': shade.delete(args[0]); return null
      case 'device_schema': tables = declaredNames(args[0]); for (const ddl of args[0]) device.exec(ddl.replace(/^CREATE TABLE /, 'CREATE TABLE IF NOT EXISTS ')); hooks.schema?.(device); return true
      case 'device_exec': {
        if (faults.beforeWrite?.test(args[0])) throw new Error('disk I/O error')
        const { changes } = under(device, 'w', tables, () => device.prepare(args[0]).run(...(Array.isArray(args[1]) ? args[1] : [])))
        if (faults.afterWrite?.test(args[0])) throw new Error('disk I/O error')
        return changes
      }
      case 'device_query': return under(device, 'r', tables, () => deviceRows(args[0], args[1]))
      case 'permission': (hooks.permissionAnswers ??= []).push(args[2]); return null
      case 'request_id': return 'id-' + ++ids
      case 'field': state.fields.push(args); return hooks.field?.(args[0]) ?? null
      case 'listen': state.listens.push(args[0]); return null
      // The native host's answer to a secret card: what Luau handed it (the card and
      // which field is which), never a value; the host reads its own fields.
      case 'secret_answer': (state.secretAnswers ??= []).push(args[0]); answerCbs.push(args[1]); return null
      case 'pad_state': if (args[0].startsWith('request/')) requests.push(args); return true
      case 'chat_info': return { state: 'live' }
      case 'chat_query':
        reads.push(args[0])
        queries.push(args)
        return under(chat, 'chat', [], () => chat.prepare(args[0]).all(...(Array.isArray(args[1]) ? args[1] : [])))
    }
    if (name === 'after' && !args[0]) callbacks.push(args[1])
    else if (name === 'after') late.push(args)
    return base(name, args)
  }
  const settle = vm => { for (let i = 0; callbacks.length && i < 24; i++) vm.invoke(callbacks.shift()) }
  // The thread's poll falls due (a timer of a second): the chat reads its thread again.
  const tick = vm => { const due = late.splice(0).filter(([delay]) => delay <= 1); for (const [, fn] of due) vm.invoke(fn); settle(vm) }
  // An app started afresh: nothing carried in memory, only what the host keeps on disk.
  const start = async (caps = {}, platform = 'android') => {
    callbacks = []
    const vm = await createVM({ hostNames: [...HostNames, 'notify', 'notifications', 'cancel_notification', 'chat_info', 'request_id', 'chat_query', 'pad_state', 'device_schema', 'device_exec', 'device_query', 'listen', 'secret_answer'],
      // What each host call answers crosses into the VM as well, and is kept with the call.
      host: (name, args) => { const r = host(name, args); if (r !== null && r !== undefined) calls.push('=> ' + JSON.stringify(r)); return r } })
    vm.load(modules, 'jevons')
    vm.call('init', { pad_id: 'lab', platform, capabilities: { chat_replica: true, notifications, ...caps } })
    vm.call('on_status', { state: 'connected' })
    vm.call('view')
    settle(vm)
    return vm
  }
  return { measured, faults, start, chat, device, deviceRows, settle, tick, requests, shade, reads, queries, opens, state, replica, calls, answerCbs, hooks, advance: seconds => { elapsed += seconds } }
}

await check('a nested topic choice and its unsent confirmation survive restart for the same question', async () => {
  const { start, chat, deviceRows, advance } = await topicFixture()
  const options = [{ label: 'Outside', send: 'Outside', then: [{
    ask: 'Which park?', options: [{ label: 'West Park', send: 'West Park', confirm: true }],
  }] }]
  const update = (hash, version) => {
    const asks = [{ id: 'route', ask: 'Where will we walk?', ask_hash: hash, options }]
    chat.prepare("UPDATE topic SET ask='', options='[]', asks=? WHERE id='walk'").run(JSON.stringify(asks))
    chat.prepare('UPDATE topic_source SET version=?').run(version)
  }
  update('walk-a', 'one')
  const a = await start()
  a.call('on_action', 'topics.pick.walk', null)
  assert.ok(find(a.call('view'), 'topics.ask.walk#route#0#1'))
  a.call('on_action', 'topics.ask.walk#route#0#1', null)
  assert.ok(find(a.call('view'), 'topics.ask.walk#route#1#1'))
  a.call('on_action', 'topics.ask.walk#route#1#1', null)
  assert.ok(find(a.call('view'), 'topics.confirm.yes'))
  a.close()
  advance(11)

  const b = await start()
  assert.ok(find(b.call('view'), 'topics.ask.walk#route#1#1'))
  assert.ok(find(b.call('view'), 'topics.confirm.yes'))
  assert.deepEqual(deviceRows('SELECT topic_id FROM owner_message'), [])
  b.close()

  update('walk-b', 'two')
  const c = await start()
  assert.ok(find(c.call('view'), 'topics.ask.walk#route#0#1'))
  assert.equal(find(c.call('view'), 'topics.confirm.yes'), null)
  assert.deepEqual(deviceRows('SELECT topic_id FROM owner_message'), [])
  c.close()
})

await check('a plain answer that waits for its confirmation is asked again after a restart, for the same question only', async () => {
  const { start, chat, deviceRows, advance } = await topicFixture()
  const update = (hash, version) => {
    chat.prepare("UPDATE topic SET ask_hash=?, options=? WHERE id='walk'").run(hash, JSON.stringify([{ label: 'Park', send: 'At the park.', confirm: true }]))
    chat.prepare('UPDATE topic_source SET version=?').run(version)
  }
  update('w1', 'one')
  const a = await start()
  a.call('on_action', 'topics.pick.walk', null)
  assert.ok(find(a.call('view'), 'topics.option.walk#1'), 'the answer is drawn')
  a.call('on_action', 'topics.option.walk#1', null)
  assert.ok(find(a.call('view'), 'topics.confirm.yes'), 'the answer asks first')
  a.close()
  advance(11)

  // A cold start: nothing of the app before is in memory, only its rows.
  const b = await start()
  assert.ok(find(b.call('view'), 'topics.confirm.yes'), 'asked again')
  assert.deepEqual(deviceRows('SELECT topic_id FROM owner_message'), [], 'and nothing was answered for the owner')
  b.call('on_action', 'topics.confirm.yes', null)
  assert.deepEqual(deviceRows('SELECT topic_id, text FROM owner_message'), [{ topic_id: 'walk', text: 'At the park.' }], 'Yes answers it')
  b.close()

  // The question changed while the app was away: the old confirmation is not a question any more.
  const again = await topicFixture()
  const set = (hash, version, label) => {
    again.chat.prepare("UPDATE topic SET ask_hash=?, options=? WHERE id='walk'").run(hash, JSON.stringify([{ label, send: 'At the park.', confirm: true }]))
    again.chat.prepare('UPDATE topic_source SET version=?').run(version)
  }
  set('w1', 'one', 'Park')
  const c = await again.start()
  c.call('on_action', 'topics.pick.walk', null)
  c.call('view')
  c.call('on_action', 'topics.option.walk#1', null)
  assert.ok(find(c.call('view'), 'topics.confirm.yes'))
  c.close()
  set('w2', 'two', 'The other park')
  const e = await again.start()
  assert.equal(find(e.call('view'), 'topics.confirm.yes'), null)
  assert.deepEqual(again.deviceRows('SELECT topic_id FROM owner_message'), [])
  e.close()
})

await check('a draft that could not be kept is quoted to the owner and to nobody else', async () => {
  const { start, chat, settle, deviceRows, faults, advance } = await topicFixture()
  chat.exec(`UPDATE topic SET specialist_id='specialist', specialist_title='Scratch reviewer',
      specialist_model='Review model', specialist_provider='codex', specialist_binding='grant123' WHERE id='lunch';
    UPDATE topic_selected SET topic_id='', at=0`)
  const vm = await start()
  const view = () => vm.call('view')
  vm.call('on_action', 'topics.pick.lunch', null)
  settle(vm)
  faults.beforeWrite = /INTO thread_draft/
  vm.call('on_action', 'chat.draft', 'Unsent specialist words')
  settle(vm)
  vm.call('on_action', 'chat.back_to_overseer', null)
  settle(vm)
  faults.beforeWrite = undefined
  view()
  // What leaves the device says what happened, without the words.
  const rows = deviceRows("SELECT summary FROM pad_topic WHERE name='chat'")
  assert.match(rows[0]?.summary ?? '', /could not keep it\./)
  assert.doesNotMatch(rows[0].summary, /Unsent specialist words/)
  // The card the service makes of that row, open in front of the owner.
  chat.prepare(`INSERT INTO topic (pk,id,ord,badge,title,state,summary,ask,ask_hash,options,detail,answered_hash,snoozed_until,icon,links,asks,thread,repo,push_key,needs,fallback,secret,ephemeral,action,purpose)
      VALUES(9,'context:pad/lab/chat',0,'Conversation','Pad · Conversation','in_progress',?,'','','[]','','',0,'','{}','[]','','','','','null','null',1,'pad:chat','warning')`).run(rows[0].summary)
  chat.exec("UPDATE topic_source SET version='two'")
  vm.call('on_chat', { state: 'live' })
  vm.call('on_action', 'topics.pick.context:pad/lab/chat', null)
  settle(vm)
  advance(6)
  assert.equal(find(view(), 'chat.lost')?.text, 'Unsent specialist words', 'the owner still reads their words')
  // Choosing a conversation again, with nothing more lost, leaves the words where they are.
  vm.call('on_action', 'topics.pick.lunch', null)
  settle(vm)
  view()
  vm.call('on_action', 'topics.pick.context:pad/lab/chat', null)
  settle(vm)
  advance(6)
  assert.equal(find(view(), 'chat.lost')?.text, 'Unsent specialist words', 'another choice does not wipe them')
  const screen = deviceRows("SELECT body FROM screen_shown WHERE name='screen'")[0].body
  assert.match(screen, /could not keep it/, 'the card itself is on the screen summary')
  assert.doesNotMatch(screen, /Unsent specialist words/)
  vm.call('on_action', 'chat.acknowledge', null)
  settle(vm)
  view()
  assert.deepEqual(deviceRows("SELECT name FROM pad_topic WHERE name='chat'"), [])
  vm.close()
})

await check('a selected specialist owns the composer across a restart and the Overseer reply stays in its own view', async () => {
  const { start, chat, settle, deviceRows, advance } = await topicFixture()
  chat.exec(`UPDATE topic SET specialist_id='specialist', specialist_title='Scratch reviewer',
      specialist_model='Review model', specialist_provider='codex', specialist_binding='grant123',
      specialist_link='t3-thread://v2/lab/specialist' WHERE id='lunch';
    UPDATE topic_selected SET topic_id='', at=0;
    INSERT INTO specialist_thread(id, active_run, running, messages_rev, last_activity)
      VALUES('specialist','run-a',1,4,'2026-12-25T04:05:00Z');
    INSERT INTO message(thread_id,item_id,position,sender,text,rev)
      VALUES('specialist','specialist-item',1,'agent','Specialist transcript',4)`)
  let vm = await start()
  const view = () => vm.call('view')
  const tree = () => JSON.stringify(view())
  assert.match(tree(), /Hello/)
  assert.doesNotMatch(tree(), /Specialist transcript/)
  // Choosing a conversation and back loses nothing, so no card says anything (a blank one did).
  vm.call('on_action', 'topics.pick.lunch', null)
  settle(vm)
  view()
  vm.call('on_action', 'chat.back_to_overseer', null)
  settle(vm)
  view()
  assert.deepEqual(deviceRows("SELECT summary FROM pad_topic WHERE name='chat'"), [])
  // An earlier bundle left a blank notice in what a hot swap carries: it is not said.
  const saved = vm.call('save')
  saved.chat.notice = ''
  vm.call('restore', saved)
  view()
  assert.deepEqual(deviceRows("SELECT summary FROM pad_topic WHERE name='chat'"), [])
  vm.call('on_action', 'chat.draft', 'Overseer draft')
  settle(vm)
  vm.call('on_action', 'topics.pick.lunch', null)
  assert.match(tree(), /Scratch reviewer/)
  assert.match(tree(), /Review model/)
  assert.match(tree(), /Specialist transcript/)
  assert.doesNotMatch(tree(), /Hello/)
  assert.ok(find(view(), 'topics.specialist.link'))
  assert.ok(find(view(), 'topics.specialist.stop.grant123.run-a'))
  advance(6)
  view()
  const screen = deviceRows("SELECT body FROM screen_shown WHERE name='screen'")[0].body
  // A kept draft is said, as a sentence of its own.
  assert.deepEqual(deviceRows("SELECT summary FROM pad_topic WHERE name='chat'"), [{ summary: 'What you were writing was not sent. It is kept with the other conversation.' }])
  assert.match(screen, /private specialist conversation/)
  assert.doesNotMatch(screen, /Specialist transcript/)
  vm.call('on_action', 'chat.draft', 'Words for the specialist')
  settle(vm)
  vm.call('on_action', 'chat.send', null)
  assert.deepEqual(deviceRows('SELECT thread_id,binding,text FROM owner_message'), [
    { thread_id: 'specialist', binding: 'grant123', text: 'Words for the specialist' },
  ])
  chat.exec(`INSERT INTO message(thread_id,item_id,position,sender,text,rev)
      VALUES('scratch','new-main-reply',43,'agent','Fresh Overseer reply',12);
    UPDATE thread SET messages_rev=12`)
  vm.call('on_chat', { state: 'live' })
  assert.equal(find(view(), 'chat.back_to_overseer').title, '●  Overseer')
  assert.doesNotMatch(tree(), /Fresh Overseer reply/)
  vm.close()
  vm = await start()
  assert.match(tree(), /Specialist transcript/)
  assert.equal(find(view(), 'chat.back_to_overseer').title, '●  Overseer')
  vm.call('on_action', 'chat.back_to_overseer', null)
  assert.match(tree(), /Fresh Overseer reply/)
  assert.equal(find(view(), 'chat.draft').value, 'Overseer draft')
  chat.exec(`UPDATE topic SET specialist_id='', specialist_binding='',
    specialist_problem='This topic names the Overseer as its own specialist.' WHERE id='lunch'`)
  vm.call('on_chat', { state: 'live' })
  vm.call('on_action', 'topics.pick.lunch', null)
  assert.match(tree(), /names the Overseer as its own specialist/)
  assert.equal(find(view(), 'topics.specialist.link'), null)
  vm.close()
})

await check('what the pad shows of its pairing is the service\'s row, and an old copy on the device is deleted', async () => {
  const { start, chat, state, settle } = await topicFixture()
  state.prefs.jevonsPadDevice = { id: 'old-id', name: 'Old name' }
  chat.prepare("INSERT INTO pad_device(pk,id,name) VALUES(1,'new-id','Fold')").run()
  const vm = await start()
  assert.equal(state.prefs.jevonsPadDevice ?? null, null, 'the copy kept on the device is gone')
  const sheet = () => JSON.stringify(vm.call('view').root.sheet)
  vm.call('on_action', 'jevons.settings', null)
  vm.call('on_action', 'settings.section.connections', null)
  assert.match(sheet(), /Paired as Fold/, 'the name is the service\'s, not the old copy')
  chat.prepare("UPDATE pad_device SET name='Pixel'").run()
  assert.match(sheet(), /Paired as Pixel/, 'a rename on the Mac reaches it')
  vm.close()
})

await check('the notification permission is asked once, as a fact of the device; the old prefs are taken up and deleted', async () => {
  const { start, state, hooks, deviceRows, settle } = await topicFixture(true)
  state.prefs.jevonsPushNotificationsAsked = true
  state.prefs.jevonsTopicNotificationsAsked = true
  const vm = await start({ permission: true })
  vm.call('on_chat', { state: 'live', seq: 2 })
  for (const cb of hooks.permissionAnswers ?? []) vm.invoke(cb, { state: 'denied' })
  settle(vm)
  assert.deepEqual(deviceRows("SELECT name, value FROM setting WHERE name = 'notification_permission_asked'"), [{ name: 'notification_permission_asked', value: 'true' }])
  assert.equal(state.prefs.jevonsPushNotificationsAsked ?? null, null)
  assert.equal(state.prefs.jevonsTopicNotificationsAsked ?? null, null)
  vm.close()
})

await check('a share has a steady countdown and a Stop without a map, then says why it ended', async () => {
  const { start, chat, deviceRows, advance } = await topicFixture()
  chat.exec(`INSERT INTO topic(pk,id,ord,badge,title,state,summary,ask,ask_hash,options,detail,answered_hash,snoozed_until,icon,links,asks,thread,repo,push_key,needs,fallback,secret,purpose,ephemeral,action)
    VALUES(3,'context:location/park',3,'Location','Live location','in_progress','','','park','','','',0,'','','','','','','','','','work',1,'location:park')`)
  const now = Date.now()
  chat.prepare("INSERT INTO location_sharing(share_id,device_id,recipient,started_at,until) VALUES('park','fold','Sam',?,?)").run(now, now + 605000)
  const vm = await start()
  const pick = 'topics.pick.context:location/park'
  const chip = () => find(vm.call('view'), pick)
  const before = chip()
  assert.match(before.label, /11m/)
  advance(70)
  assert.match(chip().label, /9m/)
  assert.equal(chip().width, before.width)
  vm.call('on_action', pick, null)
  const card = vm.call('view')
  assert.match(JSON.stringify(card), /Sharing with Sam/)
  assert.equal(find(card, 'liveloc.stop.park').title, 'Stop sharing')
  vm.call('on_action', 'liveloc.stop.park', null)
  assert.deepEqual(deviceRows('SELECT share_id FROM location_stop'), [{share_id:'park'}])
  assert.match(JSON.stringify(vm.call('view')), /Stop requested/)
  advance(600)
  assert.match(JSON.stringify(vm.call('view')), /sharing period ended/)
  vm.close()
})

await check('a condition this build no longer has is removed from the phone, and practice never raises one', async () => {
  const { start, deviceRows, hooks } = await topicFixture(true)
  // An earlier build wrote a standing "practice" topic from the module's own state.
  hooks.schema = db => db.exec("INSERT OR IGNORE INTO pad_topic(name,title,summary,purpose) VALUES('practice','Practice','','entry')")
  const vm = await start()
  vm.call('on_lifecycle', 'active')
  vm.call('view')
  assert.deepEqual(deviceRows('SELECT name FROM pad_topic'), [])
  vm.close()
})

await check('a missed update handoff tells the open window or leaves a silent notice behind', async () => {
  const { start, shade, deviceRows } = await topicFixture(true)
  const vm = await start()
  vm.call('on_lifecycle', 'active')
  vm.call('on_apk_share_stopped')
  // The activity may close before its first render.
  assert.equal(deviceRows("SELECT name FROM pad_topic WHERE name='share'").length, 1)
  vm.call('view')
  assert.deepEqual(deviceRows("SELECT summary FROM pad_topic WHERE name='share'"), [{summary:'Location sharing stopped during the update.'}])
  vm.call('on_action','share.acknowledge',null)
  vm.call('view')
  assert.deepEqual(deviceRows("SELECT name FROM pad_topic WHERE name='share'"), [])
  assert.equal(shade.has('jevons-updated'), false)
  vm.call('on_lifecycle', 'background')
  vm.call('on_apk_share_stopped')
  const notice = shade.get('jevons-updated')
  assert.equal(notice.title, 'Location sharing stopped')
  assert.equal(notice.silent, true)
  vm.close()
})

function chipOrder(view) {
  const out = []
  const walk = (n) => {
    if (Array.isArray(n)) return n.forEach(walk)
    if (n && typeof n === 'object') {
      if (typeof n.id === 'string' && n.id.startsWith('topics.pick.')) out.push(n.id.slice('topics.pick.'.length))
      Object.values(n).forEach(walk)
    }
  }
  walk(view)
  return out
}

await check('a warm 25-topic strip stays a native scroll without remeasuring its chips', async () => {
  const { start, state, chat, replica, calls, settle } = await topicFixture()
  state.width = 744
  const messages = Array.from({ length: 64 }, (_, i) => ({
    id: 'item' + i, message_id: 'message' + i, from: i % 2 ? 'agent' : 'owner', position: i,
    text: i % 2 ? ('**Plan ' + i + '**\n\n' + 'Take the train and walk through the gardens to the gallery. '.repeat(6)) : 'What about Saturday ' + i + '?',
  }))
  replica.set({ configured: true, thread_id: 'scratch', messages, next: messages.length })
  const insert = chat.prepare(`INSERT INTO topic (pk,id,ord,badge,title,state,summary,ask,ask_hash,options,detail,answered_hash,snoozed_until,icon,links,asks,thread,repo,push_key,needs,fallback,secret)
    VALUES (?,?,?,'',?,'in_progress','','','x','[]','','',0,'','{}','[]','','','','','null','null')`)
  for (let i = 3; i <= 25; i++) insert.run(i, 'plan' + i, i, (i % 3 ? 'Train timetable ' : 'Weekend travel arrangements ') + i)
  const vm = await start({}, 'ios')
  vm.call('on_action', 'topics.chevron', null)
  settle(vm)
  const view = vm.call('view')
  const strip = find(view, 'over/topics.strip')
  assert.equal(strip.children.flatMap(row => row.children).filter(n => n.id.startsWith('over/topics.pick.')).length, 25)
  assert.equal(strip.type, 'scroll')
  assert.ok(strip.clip && strip.children.length > 3)
  assert.equal(find(view, 'over/topics.chevron').label, 'Fewer topics')
  assert.ok(JSON.stringify(find(view, 'chatTranscript')).includes('Plan 63'))
  calls.length = 0
  const again = vm.call('view')
  assert.deepEqual(find(again, 'over/topics.strip'), strip)
  const measures = calls.filter(line => /^\["measure(_text)?"/.test(line)).map(line => JSON.parse(line)[1][0])
  assert.deepEqual(measures, ['Widgets'], 'only the font-change probe needs the host')
  assert.ok(!strip.on_pan && !strip.anchor, 'vertical motion stays native')
  vm.close()
})

await check('the full-bleed topic strip uses its actual width through a tablet resize', async () => {
  const { start, state } = await topicFixture()
  const vm = await start()
  for (const width of [1024, 768, 380, 1000, 1024]) {
    state.width = width
    const view = vm.call('view')
    const strip = find(view, 'topics.strip')
    assert.equal(strip.room + 2 * strip.padding[1], view.root.sheet.width)
    assert.equal(view.root.sheet.width, width)
  }
  vm.close()
})

// 🎯 Log hygiene. Every client.* and topics.* line the pad writes reaches the Mac's service log
// (padvoice.go), so what the owner reads or chose never goes into one: a line says ids, counts,
// states and indices. These feed hostile values through the real modules and read what they wrote.
const OWNER_WORDS = 'Tell Dana the surgery moved to Tuesday'
const eventsOf = (calls) => calls.filter((c) => c.startsWith('["event",')).map((c) => JSON.parse(c)[1])

await check('an answer that repeats a label is logged by its place, never by its words', async () => {
  const { start, chat, calls } = await topicFixture()
  chat.exec(`UPDATE topic SET options='${JSON.stringify([{ label: OWNER_WORDS, send: 'First.' }, { label: OWNER_WORDS, send: 'Second.' }, { label: 'Other', send: 'Third.' }])}' WHERE id='walk'`)
  const vm = await start()
  vm.call('on_action', 'topics.pick.walk', null)
  vm.call('view')
  const logged = eventsOf(calls)
  const duplicate = logged.find(([kind]) => kind === 'topics.option_duplicate')
  assert.ok(duplicate, 'the repeat is logged')
  assert.deepEqual(duplicate[2], { index: 2 }, 'by the answer\'s place')
  assert.ok(!JSON.stringify(logged).includes('surgery'), `the owner's words are in a logged line: ${JSON.stringify(logged)}`)
  vm.close()
})

await check('pairing logs the device by id, not by the name the owner gave it', async () => {
  const state = { requests: [], prefs: {}, logs: [], paired: false }
  const events = []
  const vm = await pairingSheetVM(state, (name, args) => {
    if (name === 'event') { events.push(args); return null }
    return undefined
  })
  acceptPair(vm, state, pairBy(state, 'field'), 'lab', OWNER_WORDS)
  const paired = events.find(([kind]) => kind === 'client.paired')
  assert.ok(paired, 'pairing is logged')
  assert.deepEqual(paired[2], { device: 'lab' })
  assert.ok(!JSON.stringify(events).includes('surgery'), `the device's name is in a logged line: ${JSON.stringify(events)}`)
  vm.close()
})

await check('a persistent try-it question has a play mark and uses ordinary answers', async () => {
  const { start, chat } = await topicFixture()
  chat.exec("UPDATE topic SET purpose='try', options='[{\"label\":\"It works\",\"send\":\"It works\"},{\"label\":\"Still wrong\",\"send\":\"Still wrong\"}]' WHERE id='walk'")
  const vm = await start()
  const chip = find(vm.call('view'), 'topics.pick.walk')
  assert.match(chip.label, /Try it/)
  vm.call('on_action', 'topics.pick.walk', null)
  const view = JSON.stringify(vm.call('view'))
  assert.match(view, /It works/)
  assert.match(view, /Still wrong/)
  assert.match(view, /Snooze this topic/)
  vm.close()
})

await check('a try card with checks shows each with its own ask, trial and three answers, answered and changed one by one', async () => {
  const { start, chat, deviceRows, settle, state } = await topicFixture()
  const answers = id => ['Yes, it works', 'Still wrong', 'Assume it works, check later'].map(label => ({ label, send: `${id}: ${label}` }))
  const asks = [
    { id: 'voice', ask: 'Did “go to lava” work by voice?', detail: 'Say [go to lava](jevons:settings/voice).', check: true, ask_hash: 'hv', options: answers('voice') },
    { id: 'minimap', ask: 'Does the minimap read well?', detail: 'Open the minimap and look.', check: true, ask_hash: 'hm', options: answers('minimap') },
  ]
  chat.prepare("UPDATE topic SET purpose='try', ask='', ask_hash='c1', options='null', asks=? WHERE id='walk'").run(JSON.stringify(asks))
  const vm = await start()
  vm.call('on_action', 'topics.pick.walk', null)
  settle(vm)
  const view = () => vm.call('view')
  const button = (check, i) => find(view(), `topics.ask.walk#${check}#0#${i}`)
  const words = () => JSON.stringify(view())
  // Both checks at once, each with its trial and all three answers whole.
  for (const text of ['Did “go to lava” work by voice?', 'Does the minimap read well?', 'go to lava', 'Open the minimap']) assert.match(words(), new RegExp(text), text)
  for (const check of ['voice', 'minimap']) for (const [i, o] of answers(check).entries()) assert.equal(button(check, i + 1).label, o.send)
  const sent = () => deviceRows('SELECT ask_hash, option, text FROM owner_message ORDER BY pk').map(r => [r.ask_hash, r.option, r.text])
  const picked = (check, i) => /✓/.test(JSON.stringify(button(check, i).content))
  const served = (answer, version) => {
    asks[0].answer = answer
    chat.prepare("UPDATE topic SET asks=? WHERE id='walk'").run(JSON.stringify(asks))
    chat.prepare('UPDATE topic_source SET version=?').run(version)
    vm.call('on_chat', { state: 'live' })
    settle(vm)
  }
  const landed = (n) => {
    const row = deviceRows('SELECT pk, id FROM owner_message ORDER BY pk')[n]
    chat.prepare('INSERT INTO landing (pk, owner_message, t3_message_id) VALUES (?, ?, ?)').run(row.pk, row.id, 't3-' + n)
  }

  vm.call('on_action', 'topics.ask.walk#voice#0#2', null)
  settle(vm)
  assert.deepEqual(sent(), [['hv', 'Still wrong', 'voice: Still wrong']])
  // As on a one-question try card: the card makes way for the message box, on this topic.
  assert.ok(state.fields.some(f => f[0] === 'chat.draft' && f[1]?.command === 'focus'), 'the draft opens')
  assert.ok(!find(view(), 'topics.ask.walk#voice#0#1'), 'the card is put away')
  vm.call('on_action', 'topics.pick.walk', null)
  settle(vm)
  assert.ok(picked('voice', 2), 'the answer shows')
  // The other check is not held by the first one's tap being on its way.
  assert.ok(!button('minimap', 1).disabled)

  // It reached the thread; the daemon says so, and the owner changes their mind.
  landed(0)
  served('Still wrong', 'two')
  assert.ok(picked('voice', 2))
  vm.call('on_action', 'topics.ask.walk#voice#0#2', null)
  settle(vm)
  assert.equal(sent().length, 1, 'the same answer is not sent again')
  vm.call('on_action', 'topics.ask.walk#voice#0#1', null)
  settle(vm)
  assert.deepEqual(sent()[1], ['hv', 'Yes, it works', 'voice: Yes, it works'])
  assert.ok(picked('voice', 1) && !picked('voice', 2), 'the changed answer shows at once')
  // Another pad changes it after this one's tap landed: that is what shows.
  landed(1)
  served('Still wrong', 'three')
  assert.ok(picked('voice', 2) && !picked('voice', 1), 'the daemon’s newer answer')

  // The last check resolves the card.
  vm.call('on_action', 'topics.ask.walk#minimap#0#1', null)
  settle(vm)
  assert.equal(sent()[2][2], 'minimap: Yes, it works')
  assert.ok(!find(view(), 'topics.ask.walk#minimap#0#1'), 'the card has closed')
  vm.close()
})

await check("a topic's picture heads its open card, its state on the corner, and without one the symbol stands alone", async () => {
  const { start, chat } = await topicFixture()
  const vm = await start()
  vm.call('on_action', 'topics.pick.walk', null)
  // Every node, whatever holds it (a sparse list comes over as an object).
  const images = tree => { const out = []; const walk = n => { if (n && typeof n === 'object') { if (n.type === 'drawing' && n.ops?.[0]?.op === 'image') out.push(n); Object.values(n).forEach(walk) } }; walk(tree); return out }
  assert.equal(images(vm.call('view')).length, 0, 'no picture before the Mac has drawn one')
  chat.exec("INSERT INTO topic_art(topic_id,title_hash,data,width,height,at) VALUES('walk','abc','UElDVFVSRQ==',256,256,1)")
  const drawn = images(vm.call('view'))
  assert.equal(drawn.length, 1, 'the open card draws the picture')
  assert.equal(drawn[0].ops[0].data, 'UElDVFVSRQ==')
  assert.equal(drawn[0].width, 64)
  assert.ok(typeof drawn[0].label === 'string' && drawn[0].label.length > 0, 'the picture is named for a screen reader')
  chat.exec("DELETE FROM topic_art")
  assert.equal(images(vm.call('view')).length, 0, 'a picture taken away leaves the symbol')
  vm.close()
})

await check('a refused message can be read and retried even beyond the visible transcript', async () => {
  const { start, chat } = await topicFixture()
  const id = 'context:send/example'
  chat.exec(`INSERT INTO owner_words VALUES(1,'old','other','scratch','An earlier message',0,1,'','','',0,'',0,'Contact changed','');
    INSERT INTO topic(pk,id,ord,badge,title,state,summary,ask,ask_hash,options,detail,answered_hash,snoozed_until,icon,links,asks,thread,repo,push_key,needs,fallback,secret,purpose,ephemeral,action)
    VALUES(3,'context:send/example',3,'Not sent','Message not sent','in_progress','','','old','','','',0,'','','','','','','','','','warning',1,'message:old')`)
  const vm = await start()
  vm.call('on_action','topics.pick.' + id,null)
  const card = find(vm.call('view'), 'topics.panel')
  assert.match(JSON.stringify(card), /An earlier message/)
  assert.ok(find(card, 'chat.retry.old'))
  assert.ok(find(card, 'topics.dismiss.' + id))
  vm.close()
})

await check('a cancelled or expired calendar action cannot put the topic away', async () => {
  const { start, advance, deviceRows } = await topicFixture()
  const vm = await start()
  vm.call('on_action', 'topics.pick.walk', null)
  vm.call('on_action', 'topics.when.walk', null)
  let tomorrow
  walk(vm.call('view'), n => { if (n.label?.startsWith?.('Tomorrow, ')) tomorrow = n.id })
  assert.match(tomorrow, /^topics\.until\.\d+\.walk$/)
  vm.call('on_action', 'topics.when.walk', null)
  vm.call('on_action', tomorrow, null)
  assert.deepEqual(deviceRows('SELECT choice FROM snooze_wish'), [])
  vm.call('on_action', 'topics.when.walk', null)
  advance(2 * 86400)
  vm.call('on_action', tomorrow, null)
  assert.match(JSON.stringify(vm.call('view')), /That time has passed/)
  assert.deepEqual(deviceRows('SELECT choice FROM snooze_wish'), [])
  vm.call('on_action', 'topics.when.walk', null)
  const hour = find(vm.call('view'), 'topics.until.1h.walk')
  vm.call('on_action', hour.id, null)
  assert.deepEqual(deviceRows('SELECT choice FROM snooze_wish'), [{choice: '1h'}])
  assert.match(find(vm.call('view'), 'toast').text, /^Back /)
  vm.close()
})

await check('a source warning uses the topic strip, panel, selection and snooze, then leaves on clear', async () => {
  const { start, chat, settle, deviceRows } = await topicFixture()
  const id = 'notice:loadmon/incident:1'
  chat.exec(`INSERT INTO topic(pk,id,ord,badge,title,state,summary,ask,ask_hash,options,detail,answered_hash,snoozed_until,icon,links,asks,thread,repo,push_key,needs,fallback,secret,purpose,ephemeral,action)
    VALUES(3,'${id}',3,'Disk','Disk space','in_progress','Space is low','','incident','','','',0,'','','','','','','','','','warning',1,'machine')`)
  const vm = await start()
  assert.match(find(vm.call('view'), 'topics.pick.' + id).label, /Warning/)
  vm.call('on_action','topics.pick.' + id,null)
  const view = JSON.stringify(vm.call('view'))
  assert.match(view,/Open Mac status/)
  assert.match(view,/Space is low/)
  assert.deepEqual(deviceRows('SELECT topic_id FROM topic_pick'),[{topic_id:id}])
  vm.call('on_action','topics.when.' + id,null)
  const choices = []
  walk(vm.call('view'), node => { if (node.id?.startsWith('topics.until.')) choices.push(node) })
  const month = choices.at(-1)
  assert.match(month.label, /, [68] am$/)
  assert.ok(choices.some(n => /Saturday .*8 am$/.test(n.label)))
  vm.call('on_action', month.id, null)
  assert.match(find(vm.call('view'), 'toast').text, /^Back .* [68] am$/)
  assert.equal(deviceRows('SELECT choice FROM snooze_wish')[0].choice, 'until:' + month.id.split('.')[2] + '000')
  assert.deepEqual(deviceRows('SELECT topic_id,ask_hash FROM snooze_wish'),[{topic_id:id,ask_hash:'incident'}])
  chat.exec("DELETE FROM topic WHERE ephemeral=1; UPDATE topic_source SET version='resolved'")
  vm.call('on_chat',{state:'live',seq:3})
  settle(vm)
  assert.doesNotMatch(JSON.stringify(vm.call('view')), /Space is low|Disk space/)
  vm.close()
})

await check('a topic is snoozed until another is resolved, and says which', async () => {
  const { start, chat, deviceRows, settle } = await topicFixture()
  chat.exec("UPDATE topic SET badge='Lunch?' WHERE id='lunch'; UPDATE topic SET state='done' WHERE id='walk'")
  chat.exec(`INSERT INTO topic (pk,id,ord,badge,title,state,summary,ask,ask_hash,options,detail,answered_hash,snoozed_until,icon,links,asks,thread,repo,push_key,needs,fallback,secret) VALUES
    (3,'swim',3,'Swim','Swim','in_progress','','','s1','[]','','',0,'','{}','[]','','','','','null','null')`)
  const vm = await start()
  vm.call('on_action', 'topics.when.lunch', null)
  assert.ok(find(vm.call('view'), 'topics.after.lunch'), 'the snooze times offer waiting for a topic')
  vm.call('on_action', 'topics.after.lunch', null)
  // Itself and a finished topic are not offered.
  assert.ok(find(vm.call('view'), 'topics.afterpick.swim lunch'))
  assert.ok(!find(vm.call('view'), 'topics.afterpick.walk lunch'))
  assert.ok(!find(vm.call('view'), 'topics.afterpick.lunch lunch'))
  vm.call('on_action', 'topics.afterpick.swim lunch', null)
  assert.deepEqual(deviceRows('SELECT topic_id,choice,ask_hash FROM snooze_wish'), [{ topic_id: 'lunch', choice: 'after:swim', ask_hash: 'l1' }])
  assert.match(find(vm.call('view'), 'toast').text, /^Back when Swim is resolved$/)
  // The service holds it, and the hold says why in its own words: the pad reads no kind.
  chat.exec(`INSERT INTO hold (topic, kind, arg, reason, back, since, waits_for) VALUES ('lunch', 'some_kind', 'swim', 'until “Swim” is done', '“Swim” is done', 1, 'swim');
    UPDATE topic_source SET version='waiting'`)
  vm.call('on_chat', { state: 'live', seq: 2 })
  settle(vm)
  assert.ok(!find(vm.call('view'), 'topics.pick.lunch'), 'a held card is not in the strip')
  vm.call('on_action', 'topics.snoozed', null)
  assert.equal(find(vm.call('view'), 'over/topics.snoozed.after.lunch').text, 'until “Swim” is done')
  // The one it waits for is not offered it back: that would hide both for good.
  vm.call('on_action', 'topics.pick.swim', null)
  vm.call('on_action', 'topics.when.swim', null)
  vm.call('on_action', 'topics.after.swim', null)
  assert.ok(!find(vm.call('view'), 'topics.afterpick.lunch swim'))
  // Cancelling is Wake, as for any snooze.
  vm.call('on_action', 'topics.wake.lunch', null)
  assert.deepEqual(deviceRows("SELECT choice FROM snooze_wish WHERE topic_id='lunch'"), [{ choice: '' }])
  // Swim is done: the service lifts the hold, and the card says why it is back.
  chat.exec(`DELETE FROM hold; INSERT INTO hold_lifted (topic, kind, arg, back, at) VALUES ('lunch', 'some_kind', 'swim', '“Swim” is done', 2);
    UPDATE topic_source SET version='back'`)
  vm.call('on_chat', { state: 'live', seq: 3 })
  settle(vm)
  vm.call('on_action', 'topics.pick.lunch', null)
  assert.equal(find(vm.call('view'), 'topics.here.lunch').text, 'Here because “Swim” is done')
  vm.close()
})

await check('a hold with a deadline ends at it, and a card that cannot wait says so and stays', async () => {
  const { start, chat, settle, advance } = await topicFixture()
  const soon = Date.now() + 60000
  chat.exec(`INSERT INTO hold (topic, kind, arg, reason, back, since, until, waits_for) VALUES ('walk', 'k', 'lunch', 'until “Lunch” is done', '“Lunch” is done', 1, ${soon}, 'lunch');
    UPDATE topic SET wake_problem='This card was to wait for something, and Jevons cannot tell when: the “gate” check failed (no such table: gate). It stays here.' WHERE id='lunch';
    UPDATE topic_source SET version='held'`)
  const vm = await start()
  assert.ok(!find(vm.call('view'), 'topics.pick.walk'), 'held until the deadline')
  vm.call('on_action', 'topics.snoozed', null)
  const waits = (find(vm.call('view'), 'over/topics.snoozed.after.walk') || find(vm.call('view'), 'topics.snoozed.after.walk')).text
  assert.match(waits, /^until “Lunch” is done or \w{3} \d\d:\d\d$/)
  // The card whose condition cannot be checked is up, with the reason on it.
  assert.match(find(vm.call('view'), 'topics.wakeproblem.lunch').text, /cannot tell when: the “gate” check failed/)
  // The deadline passes with no word from the service: the card is back.
  advance(61)
  vm.call('on_chat', { state: 'live', seq: 1 })
  settle(vm)
  assert.ok(find(vm.call('view'), 'topics.pick.walk'), 'the deadline ended the hold')
  vm.close()
})

await check('a card that needs the owner at the Mac waits for them, and says why it is back', async () => {
  const { start, chat, settle } = await topicFixture()
  // The owner is away: the service holds the card, with no time to wake at.
  const away = "INSERT INTO hold (topic, kind, arg, reason, back, since) VALUES ('walk', 'needs_presence', 'mac', 'until you''re at the Mac', 'you''re at the Mac', 1)"
  chat.exec(`${away}; UPDATE topic_source SET version='away'`)
  const vm = await start()
  // The list of the snoozed opens over the card that is up (lunch).
  const waits = () => (find(vm.call('view'), 'over/topics.snoozed.after.walk') || find(vm.call('view'), 'topics.snoozed.after.walk')).text
  assert.ok(!find(vm.call('view'), 'topics.pick.walk'), 'it is not in the strip while they are away')
  vm.call('on_action', 'topics.snoozed', null)
  assert.equal(waits(), "until you're at the Mac")
  assert.ok(find(vm.call('view'), 'over/topics.wake.walk') || find(vm.call('view'), 'topics.wake.walk'), 'the owner can still wake it from anywhere')
  // It also waits for a topic: both are named.
  chat.exec(`INSERT INTO hold (topic, kind, arg, reason, back, since, waits_for) VALUES ('walk', 'snooze_until_resolved', 'lunch', 'until “Lunch” is done', '“Lunch” is done', 2, 'lunch');
    UPDATE topic_source SET version='both'`)
  vm.call('on_chat', { state: 'live', seq: 2 })
  settle(vm)
  assert.equal(waits(), "until you're at the Mac, and until “Lunch” is done")
  // They sit down: the service lifts the hold, and the card says why it is here.
  chat.exec(`DELETE FROM hold; INSERT INTO hold_lifted (topic, kind, arg, back, at) VALUES ('walk', 'needs_presence', 'mac', 'you''re at the Mac', 2);
    UPDATE topic_source SET version='present'`)
  vm.call('on_chat', { state: 'live', seq: 3 })
  settle(vm)
  vm.call('on_action', 'topics.pick.walk', null)
  assert.equal(find(vm.call('view'), 'topics.here.walk').text, "Here because you're at the Mac")
  // A card with no such need says nothing of where the owner is.
  vm.call('on_action', 'topics.pick.lunch', null)
  assert.ok(!find(vm.call('view'), 'topics.here.lunch'))
  // The owner woke it while away: it is here by their hand, and does not say otherwise.
  chat.exec("DELETE FROM hold_lifted; UPDATE topic_source SET version='woken'")
  vm.call('on_chat', { state: 'live', seq: 4 })
  settle(vm)
  vm.call('on_action', 'topics.pick.walk', null)
  assert.ok(find(vm.call('view'), 'topics.pick.walk') && !find(vm.call('view'), 'topics.here.walk'))
  // They lock the Mac with the card open: the service snoozes it all the
  // same, and the pad puts it in the snoozed list with the reason.
  chat.exec(`${away}; UPDATE topic_source SET version='locked'`)
  vm.call('on_chat', { state: 'live', seq: 5 })
  settle(vm)
  assert.ok(!find(vm.call('view'), 'topics.pick.walk'), 'the open card left the strip')
  vm.call('on_action', 'topics.snoozed', null)
  assert.equal(waits(), "until you're at the Mac")
  vm.close()
})

await check('a finished card in the snoozed list says when it goes, and is gone at that time', async () => {
  const { start, chat, settle } = await topicFixture()
  const day = 86400000
  const park = (id, left) => chat.exec(`UPDATE topic SET title=title || ' — Worker reported', snoozed_until=${Date.now() + left}, expires_at=${Date.now() + left} WHERE id='${id}'`)
  park('lunch', 3 * day - 60000)
  park('walk', 5 * 3600000 + 60000)
  chat.exec("UPDATE topic_source SET version='parked'")
  const vm = await start()
  vm.call('on_action', 'topics.snoozed', null)
  // Rounded down, so a card never goes sooner than it says.
  assert.equal(find(vm.call('view'), 'over/topics.snoozed.goes.lunch').text, 'goes in 2d')
  assert.equal(find(vm.call('view'), 'over/topics.snoozed.goes.walk').text, 'goes in 5h')
  assert.ok(find(vm.call('view'), 'over/topics.wake.lunch'), 'it can still be woken')
  // Its time passes before the service's delete arrives: it is gone, not woken into the strip.
  chat.exec(`UPDATE topic SET snoozed_until=${Date.now() - 1000}, expires_at=${Date.now() - 1000} WHERE id='walk'; UPDATE topic_source SET version='passed'`)
  vm.call('on_chat', { state: 'live', seq: 2 })
  settle(vm)
  const view = vm.call('view')
  assert.ok(!JSON.stringify(view).includes('walk'), 'a card past its time is shown nowhere')
  assert.ok(find(view, 'over/topics.snoozed.goes.lunch'))
  vm.close()
})

await check('a topic that needs the owner moves ahead of topics that do not', async () => {
  const { start, chat, settle } = await topicFixture()
  // notes is first in the file and does not need the owner. walk needs the
  // owner and is last. lunch is the open topic and also does not need them.
  chat.exec(`INSERT INTO topic (pk,id,ord,badge,title,state,summary,ask,ask_hash,options,detail,answered_hash,snoozed_until,icon,links,asks,thread,repo,push_key,needs,fallback,secret) VALUES
    (3,'notes',0,'','Notes','in_progress','A note','','n1','[]','','',0,'','{}','[]','','','','','null','null')`)
  chat.exec("UPDATE topic SET ord=3 WHERE id='walk'")
  chat.exec("UPDATE topic_source SET version='waiting'")
  const vm = await start()
  let order = chipOrder(vm.call('view'))
  assert.equal(order[0], 'lunch', 'the open topic stays put')
  assert.ok(order.indexOf('walk') < order.indexOf('notes'), `a topic waiting on the owner leads one that does not: ${order}`)
  // It starts waiting after the strip is already showing.
  chat.exec(`INSERT INTO topic (pk,id,ord,badge,title,state,summary,ask,ask_hash,options,detail,answered_hash,snoozed_until,icon,links,asks,thread,repo,push_key,needs,fallback,secret) VALUES
    (4,'pay',4,'','Pay','waiting_on_owner','','Pay this?','p1','[{"label":"Yes","send":"Yes"}]','','',0,'','{}','[]','','','','','null','null')`)
  chat.exec("UPDATE topic_source SET version='pay'")
  vm.call('on_chat', { state: 'live', seq: 2 })
  settle(vm)
  order = chipOrder(vm.call('view'))
  assert.ok(order.indexOf('pay') < order.indexOf('notes'), `a topic that starts waiting moves ahead: ${order}`)
  assert.ok(order.indexOf('walk') < order.indexOf('notes'), `the one already waiting stays ahead: ${order}`)
})

await check('a shared result updates in the open card and only opens the links shown', async () => {
  const { start, chat, settle, opens, deviceRows } = await topicFixture()
  const update = (name) => {
    const links = [{ label: 'Bad', url: 'file:///map' }, { label: name, url: 'https://example.com/' + name },
      { label: 'Notes', url: 'http://example.com/notes' }, { label: 'Broken', url: 'https://' }]
    chat.prepare("UPDATE topic SET state='done',links=? WHERE id='lunch'").run(JSON.stringify(links))
    chat.prepare("UPDATE topic_source SET version=?").run(name)
  }
  // A replica from before the optional kind column was appended.
  chat.exec("ALTER TABLE topic DROP COLUMN kind")
  update('First')
  const vm = await start()
  const button = 'topics.result.lunch#1'
  const view = vm.call('view')
  assert.equal(find(view, button)?.label, 'First')
  assert.equal(find(view, 'topics.result.lunch#2').label, 'Notes')
  assert.ok(!find(view, 'topics.result.lunch#3'))
  vm.call('on_action', button, null)
  assert.deepEqual(opens, ['https://example.com/First'])
  update('Second')
  vm.call('on_chat', { state: 'live', seq: 2 })
  settle(vm)
  assert.equal(find(vm.call('view'), button)?.label, 'Second')
  vm.call('on_action', button, null)
  chat.exec("UPDATE topic SET state='in_progress' WHERE id='lunch'; UPDATE topic_source SET version='working'")
  vm.call('on_chat', { state: 'live', seq: 3 })
  settle(vm)
  assert.equal(find(vm.call('view'), button)?.label, 'Second', 'the link stays on a topic that is no longer finished')
  chat.exec("UPDATE topic SET links='[]' WHERE id='lunch'; UPDATE topic_source SET version='bare'")
  vm.call('on_chat', { state: 'live', seq: 4 })
  settle(vm)
  assert.ok(!find(vm.call('view'), button))
  vm.call('on_action', button, null)
  assert.deepEqual(opens, ['https://example.com/First', 'https://example.com/Second'], 'a late tap after the link disappeared does nothing')
  assert.deepEqual(deviceRows('SELECT * FROM topic_pick'), [])
  vm.close()
})

await check('topic alerts reconcile on startup and every read from the shared rows alone', async () => {
  const { start, chat, settle, shade, reads, advance } = await topicFixture(true)
  const stale = { id: 'topic:gone', title: 'Gone', body: 'Stale' }
  shade.set(stale.id, stale)
  chat.exec(`INSERT INTO topic_list(pk,configured,version) VALUES(1,1,'old');
    INSERT INTO topics(pk,id,ord,topic_json) VALUES(1,'gone',0,'{"id":"gone","title":"Gone","state":"waiting_on_owner","ask":"Stale","ask_hash":"old"}');
    UPDATE topic SET snoozed_until=1, answered_hash='previous' WHERE id='walk'`)
  let vm = await start()
  assert.deepEqual([...shade.keys()], ['topic:walk'], 'an expired snooze and a different answer must not hide the ask on start')
  const sync = seq => { vm.call('on_chat', { state: 'live', seq }); settle(vm) }
  shade.set(stale.id, stale)
  sync(2)
  assert.deepEqual([...shade.keys()], ['topic:walk'], 'an unchanged read repairs a missed cancellation')
  chat.exec("UPDATE topic SET answered_hash=ask_hash WHERE id='walk'; UPDATE topic_source SET version='answered'")
  sync(3)
  assert.equal(shade.size, 0)
  chat.exec("UPDATE topic SET ask_hash='new', snoozed_until=" + (Date.now() + 60000) + " WHERE id='walk'; UPDATE topic_source SET version='later'")
  sync(4)
  assert.equal(shade.size, 0)
  advance(120)
  sync(5)
  assert.deepEqual([...shade.keys()], ['topic:walk'], 'expiry needs no change from the service')
  vm.close()
  chat.exec("DELETE FROM topic_source; DELETE FROM topic")
  vm = await start()
  assert.equal(shade.size, 0, 'an empty feed never revives the old blob')
  assert.deepEqual(reads.filter(sql => /FROM (topics|topic_list)\b/.test(sql)), [])
  vm.close()
})

await check('a waiting question reaches the shade before the chat view attaches', async () => {
  // Slice 3: the shade is a function of the replica. The chat view attaches
  // only once the conversation can be read; until then (a fresh process, a
  // service still catching up) a question already in the replica must still
  // be posted, and taken down when it is answered.
  const { start, chat, settle, shade, replica } = await topicFixture(true)
  replica.set('{}')
  const vm = await start()
  const sync = seq => { vm.call('on_chat', { state: 'live', seq }); settle(vm) }
  sync(1)
  assert.deepEqual([...shade.keys()], ['topic:walk'], 'the waiting question is in the shade')
  assert.equal(shade.get('topic:walk').body, 'Where?')
  sync(2)
  assert.deepEqual([...shade.keys()], ['topic:walk'], 'an unchanged replica posts nothing new and keeps it')
  chat.exec("UPDATE topic SET answered_hash=ask_hash WHERE id='walk'; UPDATE topic_source SET version='answered'")
  sync(3)
  assert.equal(shade.size, 0, 'answered elsewhere, it clears itself')
  chat.exec("UPDATE topic SET ask_hash='w2', answered_hash='' WHERE id='walk'; UPDATE topic_source SET version='again'")
  sync(4)
  assert.deepEqual([...shade.keys()], ['topic:walk'], 'a new question after the answer posts again')
  chat.exec("UPDATE topic_selected SET topic_id='walk', at=200")
  sync(5)
  assert.equal(shade.size, 0, 'opened on another pad, it comes down')
  vm.close()
})

await check('only a shared selection clears the selected ask’s alert, including on restart', async () => {
  const { start, chat, settle, shade } = await topicFixture(true)
  chat.exec("UPDATE topic_selected SET topic_id='', at=0, how=''; UPDATE topic SET state='waiting_on_owner', ask='When?' WHERE id='lunch'")
  let vm = await start()
  const alerts = () => [...shade.keys()].sort()
  assert.deepEqual(alerts(), ['topic:lunch', 'topic:walk'], 'a local automatic open leaves the alerts alone')
  const walk = shade.get('topic:walk')
  // A tap on another pad changes only the shared selection, not the feed version.
  chat.exec("UPDATE topic_selected SET topic_id='walk', at=200, how='tap'")
  const sync = seq => { vm.call('on_chat', { state: 'live', seq }); settle(vm) }
  sync(2)
  assert.deepEqual(alerts(), ['topic:lunch'], 'the other pad opened Walk')
  shade.set(walk.id, walk)
  sync(3)
  assert.deepEqual(alerts(), ['topic:lunch'], 'an unchanged read repairs a missed cancellation')
  vm.close()
  shade.set(walk.id, walk)
  vm = await start()
  assert.deepEqual(alerts(), ['topic:lunch'], 'the first read honours the shared selection')
  chat.exec("UPDATE topic SET answered_hash=ask_hash WHERE id='walk'; UPDATE topic_source SET version='answered'; UPDATE topic_selected SET topic_id='lunch', at=300")
  sync(4)
  assert.deepEqual(alerts(), [], 'switching to Lunch does not revive the answered Walk')
  vm.close()
})

await check('a card that opened itself goes when dictation starts', async () => {
  const { start, chat, deviceRows, state } = await topicFixture()
  chat.exec("UPDATE topic_selected SET topic_id='',at=0,device_id='',how=''")
  const vm = await start({ speech: true, speech_on_device: true, speak: true, field: true })
  assert.ok(find(vm.call('view'), 'topics.panel'), 'the question opens itself')
  vm.call('on_action', 'voice.talk', null)
  assert.ok(state.listens.length >= 1, 'dictation actually started')
  assert.ok(!find(vm.call('view'), 'topics.panel'), 'an automatic card is in the way of the draft')
  assert.deepEqual(deviceRows('SELECT * FROM topic_pick'), [])
  vm.close()
})

await check('an automatic open is local and folds when the question ends', async () => {
  const { start, chat, deviceRows, settle, requests } = await topicFixture()
  chat.exec("UPDATE topic_selected SET topic_id='',at=0,device_id='',how=''")
  const vm = await start()
  assert.ok(JSON.stringify(vm.call('view')).includes('Where?'), 'the question opens itself')
  assert.ok(find(vm.call('view'), 'topics.panel'), 'the panel is open')
  assert.deepEqual(deviceRows('SELECT * FROM topic_pick'), [], 'no automatic choice')
  chat.exec("UPDATE topic SET state='in_progress',ask='',options='[]' WHERE id='walk'; UPDATE topic_source SET version='done'")
  vm.call('on_chat', { state: 'live', seq: 2 })
  settle(vm)
  assert.ok(!find(vm.call('view'), 'topics.panel'), 'the automatic panel folded')
  assert.deepEqual(deviceRows('SELECT * FROM topic_pick'), [], 'the automatic fold is local too')
  assert.deepEqual(requests.filter(r => JSON.stringify(r).includes('/topics/')), [])
  vm.close()
})

await check('a rejected local pick cannot hide the shared choice', async () => {
  const { start, chat, device, settle } = await topicFixture()
  const vm = await start()
  vm.call('on_action', 'topics.pick.walk', null)
  assert.ok(JSON.stringify(vm.call('view')).includes('Where?'))
  chat.exec("UPDATE topic SET snoozed_until=1890000000000 WHERE id='walk'; UPDATE topic_source SET version='changed'")
  vm.call('on_chat', { state: 'live', seq: 3 })
  settle(vm)
  assert.ok(JSON.stringify(vm.call('view')).includes('Beside the river'), 'the current choice wins after a snooze')
  vm.close()
  device.exec("UPDATE topic_pick SET topic_id='retired'")
  const next = await start()
  assert.ok(JSON.stringify(next.call('view')).includes('Beside the river'), 'a stale pick cannot take over on restart')
  next.close()
})

// The owner, 2026-12-18: "Why does tarnby work topic force itself to the
// front?" A tap cleared the replica key, so the next read applied the
// service's older selection over it until the pick had made the round trip.
await check('a stale shared selection never takes back the owner\'s newer tap or close', async () => {
  const { start, chat, device, deviceRows, settle } = await topicFixture()
  let vm = await start()
  const refresh = (seq, version) => { chat.prepare('UPDATE topic_source SET version=?').run(version); vm.call('on_chat', { state: 'live', seq }); settle(vm) }
  assert.equal(chipOrder(vm.call('view'))[0], 'lunch', 'the other pad chose Lunch')
  vm.call('on_action', 'topics.pick.walk', null)
  refresh(2, 'unrelated')
  assert.equal(chipOrder(vm.call('view'))[0], 'walk', 'the tap stands while the service has not yet taken it')
  assert.ok(JSON.stringify(vm.call('view')).includes('Where?'), 'its card stays open')
  // The service takes the pick: the same choice comes back, newer.
  const at = deviceRows('SELECT at FROM topic_pick')[0].at
  chat.prepare("UPDATE topic_selected SET topic_id='walk', at=?, device_id='lab'").run(at)
  refresh(3, 'taken')
  assert.equal(chipOrder(vm.call('view'))[0], 'walk')
  // A later choice on the other pad still wins.
  chat.prepare("UPDATE topic_selected SET topic_id='lunch', at=?, device_id='other'").run(at + 1000)
  refresh(4, 'other')
  assert.equal(chipOrder(vm.call('view'))[0], 'lunch', 'a newer choice elsewhere is applied')
  // A close by hand is a choice too.
  vm.call('on_action', 'topics.pick.lunch', null)
  refresh(5, 'closed')
  assert.ok(!JSON.stringify(vm.call('view')).includes('Beside the river'), 'the close stands until the service takes it')
  vm.close()
  // A restart before the service took the close keeps it.
  vm = await start()
  assert.ok(!JSON.stringify(vm.call('view')).includes('Beside the river'), 'the pending close survives a restart')
  vm.close()
  void device
})

// Whose time it is (clock.luau). The review of 2026-12-23: the pad tested every time it read against
// its own clock, the service's included, so a pad whose clock ran slow dated its taps behind the
// standing choice; the service declined them and the pad took them back. A device's clock here is
// Date.now, which the VM's os.time and this fixture's uptime both read.
const withClock = async (offset, fn) => {
  const real = Date.now
  Date.now = () => real() + offset
  try { return await fn(real) } finally { Date.now = real }
}
const MIN = 60_000, HOUR = 3_600_000

await check('a pad whose clock is slow dates a pick, a snooze and a touch one past the service\'s, and keeps them', async () => {
  const { start, chat, deviceRows, settle } = await topicFixture()
  // The service's clock is right. Another device chose Lunch a second ago, snoozed something and
  // touched Lunch, all by the true time.
  const standing = Date.now() - 1000
  chat.prepare("UPDATE topic_selected SET topic_id='lunch', at=?, device_id='other'").run(standing)
  chat.prepare("INSERT INTO topic_choice(topic_id, selected_at, device_id) VALUES('lunch', ?, 'other')").run(standing + 10)
  chat.prepare("UPDATE topic SET snoozed_at = ? WHERE id = 'lunch'").run(standing + 20)
  // This pad's clock is ten minutes slow.
  await withClock(-10 * MIN, async () => {
    let vm = await start()
    const refresh = (seq, version) => { chat.prepare('UPDATE topic_source SET version=?').run(version); vm.call('on_chat', { state: 'live', seq }); settle(vm) }
    assert.equal(chipOrder(vm.call('view'))[0], 'lunch')
    vm.call('on_action', 'topics.pick.walk', null)
    const pick = deviceRows('SELECT topic_id, at FROM topic_pick')[0]
    assert.equal(pick.topic_id, 'walk')
    assert.ok(pick.at > standing + 20, `the pick is later than every time the service showed: ${pick.at - standing} ms past the selection`)
    assert.ok(pick.at <= standing + 1000, 'and no further ahead than that: the service, whose clock has passed it, takes it')
    const touch = deviceRows("SELECT selected_at AS at FROM topic_selection WHERE topic_id = 'walk'")[0].at
    assert.ok(touch > standing + 10 && touch <= standing + 1000, 'the touch that orders the strip is later than the service\'s')
    // The tap stands on the pad: the service's older row does not take it back.
    refresh(2, 'unrelated')
    assert.equal(chipOrder(vm.call('view'))[0], 'walk', 'the tap stands')
    assert.ok(JSON.stringify(vm.call('view')).includes('Where?'), 'its card stays open')
    vm.call('on_action', 'topics.when.walk', null)
    vm.call('on_action', 'topics.until.1h.walk', null)
    const wish = deviceRows("SELECT choice, at FROM snooze_wish WHERE topic_id = 'walk'")[0]
    assert.equal(wish.choice, '1h')
    assert.ok(wish.at > pick.at && wish.at <= standing + 1000, 'the snooze is later than the service\'s, and than the pick')
    vm.close()
    // A restart before the service has taken them: its own rows are ahead of its clock by ten
    // minutes, and not of what the service has told it. They are kept, not withdrawn.
    vm = await start()
    assert.deepEqual(deviceRows('SELECT topic_id FROM topic_pick'), [{ topic_id: '' }], 'the snooze closed the pick; the row is kept')
    assert.equal(deviceRows('SELECT count(*) AS n FROM snooze_wish')[0].n, 1)
    assert.equal(deviceRows('SELECT count(*) AS n FROM topic_selection')[0].n, 1)
    vm.call('on_action', 'topics.pick.lunch', null)
    assert.ok(deviceRows('SELECT at FROM topic_pick')[0].at > wish.at, 'and the next pick is later than them')
    vm.close()
  })
})

await check('a pad whose clock is fast dates by it; put right, it withdraws what it wrote then and is dated now', async () => {
  // A whole second of wall time, with matching uptime, makes the first
  // stamp exact. Each further choice in that second adds one millisecond.
  const true0 = Math.floor(Date.now() / 1000) * 1000
  const { start, chat, device, deviceRows, calls } = await topicFixture(false, shipped, () => true0)
  chat.prepare("UPDATE topic_selected SET at=?").run(true0 - 5000)
  // Two hours fast: the pad knows no better, and dates its rows by its clock. The service takes none.
  await withClock(2 * HOUR, async () => {
    const vm = await start()
    vm.call('on_action', 'topics.pick.walk', null)
    vm.call('on_action', 'topics.when.walk', null)
    vm.call('on_action', 'topics.until.1h.walk', null)
    vm.close()
  })
  for (const row of [...deviceRows('SELECT at FROM topic_pick'), ...deviceRows('SELECT at FROM snooze_wish'), ...deviceRows('SELECT selected_at AS at FROM topic_selection')]) {
    assert.ok(row.at > true0 + HOUR, 'written two hours ahead')
  }
  // The clock is put right and the app starts again. Those rows are acts the service never took:
  // taken when its clock reached them, they would move the selection and put Walk away two hours
  // after the owner did it. They are withdrawn, and said.
  const vm = await start()
  assert.deepEqual(deviceRows('SELECT * FROM topic_pick'), [])
  assert.deepEqual(deviceRows('SELECT * FROM snooze_wish'), [])
  assert.deepEqual(deviceRows('SELECT * FROM topic_selection'), [])
  assert.ok(calls.some(c => c.includes('client.clock') && c.includes('withdrew 3 topic choices')), 'the log says what was withdrawn')
  assert.equal(chipOrder(vm.call('view'))[0], 'lunch', 'the service\'s selection shows, not the pick it never took')
  // The pick and touch are successive choices. The snooze comes after both.
  vm.call('on_action', 'topics.pick.walk', null)
  const pickAt = deviceRows('SELECT at FROM topic_pick')[0].at
  const touchAt = deviceRows("SELECT selected_at AS at FROM topic_selection WHERE topic_id = 'walk'")[0].at
  assert.deepEqual([pickAt, touchAt].sort((a, b) => a - b), [true0, true0 + 1])
  vm.call('on_action', 'topics.when.walk', null)
  vm.call('on_action', 'topics.until.1h.walk', null)
  assert.equal(deviceRows("SELECT at FROM snooze_wish WHERE topic_id = 'walk'")[0].at, true0 + 2)
  // A second choice in the same instant keeps its order.
  vm.call('on_action', 'topics.pick.lunch', null)
  const first = deviceRows('SELECT at FROM topic_pick')[0].at
  vm.call('on_action', 'topics.pick.walk', null)
  assert.ok(deviceRows('SELECT at FROM topic_pick')[0].at > first, 'a later pick is later')
  vm.close()
  void device
})

await check('a clock put right while the app runs: the pick made when it was fast no longer stands, and the next is dated now', async () => {
  const true0 = Math.floor(Date.now() / 1000) * 1000
  const { start, chat, deviceRows, settle } = await topicFixture(false, shipped, () => true0)
  const real = Date.now
  let offset = 2 * HOUR
  Date.now = () => real() + offset
  try {
    chat.prepare("UPDATE topic_selected SET at=?").run(real() - 5000)
    const vm = await start()
    const refresh = (seq, version) => { chat.prepare('UPDATE topic_source SET version=?').run(version); vm.call('on_chat', { state: 'live', seq }); settle(vm) }
    vm.call('on_action', 'topics.pick.walk', null)
    assert.ok(deviceRows('SELECT at FROM topic_pick')[0].at > real() + HOUR)
    refresh(2, 'a')
    assert.equal(chipOrder(vm.call('view'))[0], 'walk', 'while its clock is fast the pad stands by its tap')
    offset = 0
    refresh(3, 'b')
    assert.deepEqual(deviceRows('SELECT * FROM topic_pick'), [], 'the pick dated two hours ahead is withdrawn')
    assert.equal(chipOrder(vm.call('view'))[0], 'lunch', 'and the service\'s selection shows')
    vm.call('on_action', 'topics.pick.walk', null)
    assert.equal(deviceRows('SELECT at FROM topic_pick')[0].at, true0, 'the next pick is dated now')
    vm.close()
  } finally {
    Date.now = real
  }
})

await check('an uptime that stopped while the device slept (iOS) does not date a pick hours ago', async () => {
  const true0 = Math.floor(Date.now() / 1000) * 1000
  const { start, chat, deviceRows } = await topicFixture(false, shipped, () => true0)
  const real = Date.now
  let slept = 0
  Date.now = () => real() + slept
  try {
    const vm = await start()
    // Eight hours pass on the wall clock; the uptime does not move (CACurrentMediaTime in a sleep).
    slept = 8 * HOUR
    // Another device chose an hour ago.
    chat.prepare("UPDATE topic_selected SET at=?").run(Date.now() - HOUR)
    vm.call('on_action', 'topics.pick.walk', null)
    assert.equal(deviceRows('SELECT at FROM topic_pick')[0].at, true0 + slept, 'the pick is dated after the sleep')
    vm.close()
  } finally {
    Date.now = real
  }
})

// The owner, 2026-12-23: when the agent corrects the topic of the newest
// message, the topic follows ("typically if I'm switching topics, I'm going
// to start talking about that more"), "just be careful not to expand the new
// topic's card. It's just a change of topic." The service's pick says how:
// "message". The choice moves; no card comes up, and the strip stays as it
// was.
await check('the topic follows the agent\'s correction without opening its card', async () => {
  const { start, chat, deviceRows, settle, advance } = await topicFixture()
  const vm = await start()
  const sync = (seq, version) => { chat.prepare('UPDATE topic_source SET version=?').run(version); vm.call('on_chat', { state: 'live', seq }); settle(vm) }
  const has = (text) => JSON.stringify(vm.call('view')).includes(text)
  const chip = (id) => { let found; const walk = n => { if (Array.isArray(n)) return n.forEach(walk); if (n && typeof n === 'object') { if (n.id === 'topics.pick.' + id) found = n; Object.values(n).forEach(walk) } }; walk(vm.call('view')); return found }
  assert.ok(has('Beside the river'), 'the other pad has Lunch open')
  const before = JSON.stringify(chip('lunch'))
  // The service's follow: Walk, stamped later than the choice it replaces.
  chat.exec("UPDATE topic_selected SET topic_id='walk', at=200, device_id='', how='message'")
  sync(2, 'followed')
  assert.ok(!has('Where?') && !has('Beside the river'), 'no card is up: not Walk\'s, and Lunch\'s has gone with its selection')
  assert.ok(!has('topics.card.dismiss'), 'no scrim')
  assert.notEqual(JSON.stringify(chip('lunch')), before, 'Lunch is no longer the chosen chip')
  const walkChip = JSON.stringify(chip('walk'))
  // The next message carries on under it, with its card still shut.
  vm.call('on_action', 'chat.draft', 'More on the walk')
  settle(vm)
  advance(30)
  vm.call('on_action', 'chat.send', null)
  settle(vm)
  assert.deepEqual(deviceRows('SELECT text, about, about_name FROM owner_message'), [{ text: 'More on the walk', about: 'walk', about_name: 'Walk' }])
  assert.ok(!has('Where?'), 'sending does not open it')
  // A tap on the chosen chip brings its card back, as for a card put away: the choice had moved.
  vm.call('on_action', 'topics.pick.walk', null)
  assert.ok(has('Where?'), 'the owner can open it')
  assert.notEqual(JSON.stringify(chip('walk')), walkChip, 'with the caret down')
  vm.close()
  // The same choice by a tap on the other pad does open it.
  const tapped = await topicFixture()
  const other = await tapped.start()
  tapped.chat.exec("UPDATE topic_selected SET topic_id='walk', at=200, device_id='other', how='tap'")
  tapped.chat.prepare('UPDATE topic_source SET version=?').run('tapped')
  other.call('on_chat', { state: 'live', seq: 2 })
  tapped.settle(other)
  assert.ok(JSON.stringify(other.call('view')).includes('Where?'), 'a tap opens the card')
  other.close()
})

// The owner, 2026-12-18: "Why the big gap? It causes needless scrolling."
// A long detail went into a scroll window of a fixed height whatever its
// text needed, leaving empty space between the text and the choices.
await check('a topic card never reserves height its detail does not fill', async () => {
  const { start, chat, measured } = await topicFixture()
  const detail = 'Before running this command:\n\n~~~sh run\n' + Array.from({ length: 15 }, (_, i) => `printf '%s' 'Layout check step ${i}: This is a harmless example command.'`).join('\n') + '\n~~~'
  assert.ok(detail.length > 700, 'long enough to have had the fixed window')
  chat.prepare("UPDATE topic SET detail=? WHERE id='walk'").run(detail)
  chat.exec("UPDATE topic_selected SET topic_id='walk', at=150")
  const scrolls = (tree) => {
    const out = []
    const walk = n => {
      if (Array.isArray(n)) return n.forEach(walk)
      if (n && typeof n === 'object') {
        if (n.type === 'scroll' && typeof n.height === 'number') out.push(n)
        Object.values(n).forEach(walk)
      }
    }
    walk(tree)
    return out
  }
  const card = (vm) => scrolls([vm.call('view'), vm.call('overlay')]).filter(n => JSON.stringify(n).includes('Layout check step 0'))
  measured.height = 140
  let vm = await start({ measure: true })
  assert.ok(JSON.stringify(vm.call('view')).includes('Layout check step 14') || JSON.stringify(vm.call('overlay')).includes('Layout check step 14'), 'the detail is shown')
  assert.deepEqual(card(vm).map(n => n.height), [], 'a detail shorter than the window is not put in a fixed-height window')
  vm.close()
  measured.height = 900
  vm = await start({ measure: true })
  const tall = card(vm)
  assert.deepEqual(tall.map(n => n.id), ['topics.card.scroll'], 'detail and answers scroll together through one clipping edge')
  assert.ok(find(tall[0], 'topics.option.walk#1'), 'the viewport includes the answers')
  vm.close()
})

await check('a remote choice opens on restart, an agent clear stays closed and a tapped answer is one owner message', async () => {
  const { start, chat, deviceRows, settle, requests } = await topicFixture()
  let vm = await start()
  const view = () => JSON.stringify(vm.call('view'))
  const refresh = seq => { vm.call('on_chat', { state: 'live', seq }); settle(vm) }
  assert.ok(view().includes('Beside the river'), 'the other pad opened Lunch')
  assert.equal(deviceRows('SELECT seen_position FROM device_view')[0].seen_position, 42, 'the last visible message, not the page cursor')
  assert.deepEqual(deviceRows('SELECT * FROM topic_pick'), [], 'a remote choice is never echoed')
  vm.close()
  vm = await start()
  assert.ok(view().includes('Beside the river'), 'a new VM opens the same topic')
  chat.exec("UPDATE topic_selected SET topic_id='', at=200, cleared_by='agent'")
  refresh(2)
  assert.ok(!view().includes('Beside the river') && !view().includes('Where?'), 'the agent cleared it')
  vm.call('on_action', 'topics.pick.walk', null)
  assert.ok(view().includes('Where?'))
  vm.call('on_action', 'topics.when.walk', null)
  vm.call('on_action', 'topics.until.1h.walk', null)
  assert.deepEqual(deviceRows('SELECT topic_id,choice FROM snooze_wish'), [{ topic_id: 'walk', choice: '1h' }])
  chat.exec("UPDATE topic SET snoozed_until=1890000000000 WHERE id='walk'; UPDATE topic_source SET version='two'")
  refresh(3)
  assert.ok(!find(vm.call('view'), 'topics.pick.walk'), 'a snoozed topic is hidden')
  vm.call('on_action', 'topics.wake.walk', null)
  assert.equal(deviceRows('SELECT choice FROM snooze_wish')[0].choice, '')
  chat.exec("UPDATE topic SET snoozed_until=0; UPDATE topic_source SET version='three'")
  refresh(4)
  assert.ok(find(vm.call('view'), 'topics.pick.walk'))
  vm.call('on_action', 'topics.pick.walk', null)
  assert.ok(find(vm.call('view'), 'topics.option.walk#1'), 'the question can still be answered')
  vm.call('on_action', 'topics.option.walk#1', null)
  settle(vm)
  assert.deepEqual(deviceRows('SELECT topic_id, ask_hash, option, text FROM owner_message'),
    [{ topic_id: 'walk', ask_hash: 'w1', option: 'Park', text: 'At the park.' }])
  assert.deepEqual(deviceRows('SELECT topic_id, how FROM topic_pick'), [{ topic_id: '', how: 'answer' }])
  assert.deepEqual(requests.filter(r => /topics|thread\/send|selected topic|cleared topic/.test(JSON.stringify(r))), [])
  vm.close()
})

await check('an option tap names the card it was tapped on, not the one selected, whatever its text', async () => {
  const { start, chat, deviceRows, settle } = await topicFixture()
  // Two cards ask the same one-word question; lunch is the shared selection.
  chat.exec(`INSERT INTO topic (pk,id,ord,badge,title,state,summary,ask,ask_hash,options,detail,answered_hash,snoozed_until,icon,links,asks,thread,repo,push_key,needs,fallback,secret) VALUES
    (3,'dimmer',3,'Mac dimmer','Dim the Mac','waiting_on_owner','','Dim it by hand','d1','[{"label":"Done","send":"Done"}]','','',0,'','{}','[]','','','','','null','null');
    UPDATE topic SET ask='Is it done?', options='[{"label":"Done","send":"Done"}]' WHERE id='walk';
    UPDATE topic_source SET version='two'`)
  const vm = await start()
  vm.call('on_chat', { state: 'live', seq: 2 })
  settle(vm)
  vm.call('on_action', 'topics.pick.dimmer', null)
  vm.call('view')
  vm.call('on_action', 'topics.option.dimmer#1', null)
  settle(vm)
  assert.deepEqual(deviceRows('SELECT topic_id, ask_hash, option, text FROM owner_message'),
    [{ topic_id: 'dimmer', ask_hash: 'd1', option: 'Done', text: 'Done' }], 'the row names the tapped card, with its question')
  vm.close()
})

await check('words sent while a card is selected record that card, by id and badge, and a send again keeps it', async () => {
  const { start, chat, deviceRows, settle } = await topicFixture()
  chat.exec("UPDATE topic SET badge='Sunday' WHERE id='lunch'")
  let vm = await start()
  vm.call('on_action', 'chat.draft', 'Make it by the river')
  settle(vm)
  vm.call('on_action', 'chat.send', null)
  settle(vm)
  assert.deepEqual(deviceRows('SELECT text, about, about_name FROM owner_message'),
    [{ text: 'Make it by the river', about: 'lunch', about_name: 'Sunday' }], 'the row names the card selected when it was written')
  const [sent] = deviceRows('SELECT pk, id FROM owner_message')
  chat.prepare('INSERT INTO landing(pk,owner_message,refused) VALUES(?,?,?)').run(sent.pk, sent.id, 'no')
  vm.call('on_chat', { state: 'live', seq: 3 })
  settle(vm)
  vm.call('on_action', 'chat.retry.' + sent.id, null)
  settle(vm)
  assert.deepEqual(deviceRows('SELECT about, about_name, resends FROM owner_message ORDER BY pk').map(r => [r.about, r.about_name, r.resends === null]),
    [['lunch', 'Sunday', true], ['lunch', 'Sunday', false]], 'the message sent in its place is about the same card')
  vm.close()
})

await check('a card the pad opened by itself never tags the words sent while it is up, however long it has been up', async () => {
  const { start, chat, deviceRows, settle, advance } = await topicFixture()
  chat.exec("UPDATE topic_selected SET topic_id='', at=0, how=''")
  const vm = await start()
  assert.ok(find(vm.call('view'), 'topics.panel'), 'the question opened itself')
  // (A dictated send is this same send of the box: spoken is the only difference, and the card is read there.)
  vm.call('on_action', 'chat.draft', 'Words while it is up')
  settle(vm)
  advance(30)
  vm.call('on_action', 'chat.send', null)
  settle(vm)
  assert.deepEqual(deviceRows('SELECT text, about, about_name FROM owner_message'), [{ text: 'Words while it is up', about: '', about_name: '' }],
    'a card nobody chose is not what the words are about')
  vm.close()
})

await check('a card the owner opened is what words sent while it is up are about', async () => {
  const { start, chat, deviceRows, settle, advance } = await topicFixture()
  chat.exec("UPDATE topic_selected SET topic_id='', at=0, how=''")
  const vm = await start()
  vm.call('view')
  // (It opens itself first; tapping its chip shuts it, and tapping again opens it as the owner's choice.)
  vm.call('on_action', 'topics.pick.walk', null)
  vm.call('view')
  vm.call('on_action', 'topics.pick.walk', null)
  assert.ok(JSON.stringify(vm.call('view')).includes('Where?'), 'the owner opened the walk')
  vm.call('on_action', 'chat.draft', 'About the walk')
  settle(vm)
  advance(30)
  vm.call('on_action', 'chat.send', null)
  settle(vm)
  assert.deepEqual(deviceRows('SELECT text, about, about_name FROM owner_message'), [{ text: 'About the walk', about: 'walk', about_name: 'Walk' }])
  vm.close()
})

await check('a card a tool raised is a topic like any other: words sent while the owner has it open are about it, and its divider shows at once', async () => {
  const { start, chat, deviceRows, settle, advance } = await topicFixture()
  // (The owner, 2026-12-23: "the topic should have changed proactively because I selected it", of the
  // service's voice-may-be-running-away warning, which went to the agent with no [topic] line.)
  const id = 'notice:voice/runaway-audio'
  chat.exec(`INSERT INTO topic(pk,id,ord,badge,title,state,summary,ask,ask_hash,options,detail,answered_hash,snoozed_until,icon,links,asks,thread,repo,push_key,needs,fallback,secret,purpose,ephemeral,action)
    VALUES(3,'${id}',3,'Voice may be running away','voice · Voice may be running away','in_progress','Dictation streamed 10 min','','w1','','','',0,'','','','','','','','','','warning',1,'')`)
  chat.exec("UPDATE topic_selected SET topic_id='', at=0, how=''")
  const vm = await start()
  vm.call('on_action', 'topics.pick.' + id, null)
  assert.ok(JSON.stringify(vm.call('view')).includes('Dictation streamed'), 'the owner opened the warning')
  assert.ok(JSON.stringify(vm.call('view')).includes('chat.topicline.next'), 'its divider stands below the last message before anything is sent')
  vm.call('on_action', 'chat.draft', 'Is there something I need to do about it?')
  settle(vm)
  advance(30)
  vm.call('on_action', 'chat.send', null)
  settle(vm)
  assert.deepEqual(deviceRows('SELECT text, about, about_name FROM owner_message'),
    [{ text: 'Is there something I need to do about it?', about: id, about_name: 'Voice may be running away' }])
  vm.close()
})

await check('opening and closing a card changes nothing the chat is laid out by', async () => {
  // (The owner, 2026-12-25: "Why does opening a card change the vertical scroll position of the chat view
  // slightly?" The next message's divider was a row that came and went at the transcript's end.) A host
  // holds the end, or the row being read, through a change of height; where no height changes there is
  // nothing to hold, wherever the reader is. So what gives the rows their heights is compared: everything
  // but the words of a line that cannot wrap, and what only colours it.
  const { start, chat, settle } = await topicFixture()
  chat.exec("UPDATE topic_selected SET topic_id='', at=0, how=''")
  const vm = await start()
  const paint = new Set(['id', 'color', 'opacity', 'background', 'align', 'frame_align', 'to_end_token', 'on_end_token'])
  const shape = (node) => {
    if (Array.isArray(node)) return node.map(shape)
    if (!node || typeof node !== 'object') return node
    return Object.fromEntries(Object.entries(node)
      .filter(([k]) => !paint.has(k) && !(k === 'text' && node.lines === 1))
      .map(([k, v]) => [k, shape(v)]))
  }
  const now = () => {
    settle(vm)
    const view = vm.call('view')
    const stage = find(view, 'chat.stage')
    return { view, transcript: shape(find(view, 'chatTranscript')), around: shape(stage.children[0]), status: shape(find(view, 'statusSlot')) }
  }
  const same = (a, b, what) => {
    assert.deepEqual(b.transcript, a.transcript, what + ': the transcript is as tall as it was')
    assert.deepEqual(b.around, a.around, what + ': and so is what stands with it')
    assert.deepEqual(b.status, a.status, what + ': and the line under it')
  }
  const opened = now()
  assert.ok(find(opened.view, 'topics.panel'), 'the question opened itself')
  vm.call('on_action', 'topics.pick.walk', null)
  const shut = now()
  assert.ok(!find(shut.view, 'topics.panel'), 'no card')
  assert.ok(!find(shut.view, 'chat.topicline.next'), 'and no divider')
  same(opened, shut, 'the card that opened itself, put away')
  for (const id of ['walk', 'lunch']) {
    vm.call('on_action', 'topics.pick.' + id, null)
    const open = now()
    assert.ok(find(open.view, 'topics.panel') && find(open.view, 'chat.topicline.next'), id + ' is open, with its divider')
    same(shut, open, id + ' opened')
    vm.call('on_action', 'topics.pick.' + id, null)
    const closed = now()
    assert.ok(!find(closed.view, 'topics.panel'), id + ' is shut')
    same(shut, closed, id + ' closed')
  }
  vm.close()
})

await check('words sent with no card selected record none', async () => {
  const { start, chat, deviceRows, settle } = await topicFixture()
  chat.exec("UPDATE topic_selected SET topic_id='', at=0, how=''")
  const vm = await start()
  vm.call('on_action', 'chat.draft', 'Just a thought')
  settle(vm)
  vm.call('on_action', 'chat.send', null)
  settle(vm)
  assert.deepEqual(deviceRows('SELECT text, about, about_name FROM owner_message'), [{ text: 'Just a thought', about: '', about_name: '' }])
  vm.close()
})

await check('the other pad shows an unconfirmed answer without a local tap', async () => {
  const { start, chat, deviceRows } = await topicFixture()
  const reason = 'Delivery is unconfirmed. Tap the same answer to check.'
  chat.prepare("UPDATE topic SET answer_problem=? WHERE id='walk'").run(reason)
  const vm = await start()
  vm.call('on_action', 'topics.pick.walk', null)
  assert.ok(JSON.stringify(vm.call('view')).includes(reason), 'show the shared problem')
  assert.equal(deviceRows('SELECT id FROM owner_message').length, 0)
  vm.close()
})

await check('a refused answer explains the next step on the card, including after restart', async () => {
  const { start, chat, deviceRows, settle, requests } = await topicFixture()
  let vm = await start()
  vm.call('on_action', 'topics.pick.walk', null)
  vm.call('view')
  vm.call('on_action', 'topics.option.walk#1', null)
  settle(vm)
  const [{ id }] = deviceRows('SELECT id FROM owner_message')
  const reason = 'This answer is too long. Choose a shorter option.'
  chat.prepare('INSERT INTO landing(pk,owner_message,refused) VALUES(1,?,?)').run(id, reason)
  chat.exec("UPDATE topic_selected SET topic_id='',at=250,how='answer'")
  vm.call('on_chat', { state: 'live', seq: 3 })
  settle(vm)
  assert.ok(JSON.stringify(vm.call('view')).includes(reason), 'show the service refusal')
  // The card offers it again, under its question. The transcript would send the words as a message of their own.
  const onlyTheCard = () => {
    const transcript = JSON.stringify(find(vm.call('view'), 'chatTranscript'))
    assert.ok(transcript.includes('Hello'))
    for (const words of ['chat.retry.', 'Not sent', 'At the park.']) assert.ok(!transcript.includes(words), `an answer is not a message in the transcript: ${words}`)
  }
  onlyTheCard()
  vm.close()
  vm = await start()
  const reopened = vm.call('view')
  assert.ok(find(reopened, 'topics.option.walk#1'), 'the restored choice opens the question after restart')
  assert.ok(JSON.stringify(reopened).includes(reason), 'keep the reason on the question')
  onlyTheCard()
  vm.call('on_action', 'topics.option.walk#1', null)
  settle(vm)
  assert.equal(deviceRows('SELECT * FROM owner_message').length, 2, 'a new explicit tap can correct a failure')
  assert.deepEqual(requests.filter(r => JSON.stringify(r).includes('thread/send')), [])
  vm.close()
})

await check('an answer whose write is reported as failed is what its row says', async () => {
  const { start, deviceRows, settle, faults } = await topicFixture()
  const vm = await start()
  vm.call('on_action', 'topics.pick.walk', null)
  vm.call('view')
  faults.afterWrite = /INTO owner_message/
  vm.call('on_action', 'topics.option.walk#1', null)
  settle(vm)
  faults.afterWrite = undefined
  assert.equal(deviceRows('SELECT id FROM owner_message').length, 1)
  assert.deepEqual(deviceRows('SELECT how FROM topic_pick'), [{ how: 'answer' }], 'it went, so the card is done with')
  vm.call('on_action', 'topics.pick.walk', null)
  vm.call('on_action', 'topics.option.walk#1', null)
  settle(vm)
  assert.equal(deviceRows('SELECT id FROM owner_message').length, 1, 'and is not given again while it is on its way')
  vm.close()
})

function walk(node, fn) {
  if (Array.isArray(node)) return node.forEach((child) => walk(child, fn))
  if (!node || typeof node !== 'object') return
  fn(node)
  for (const value of Object.values(node)) walk(value, fn)
}

await check('a topic popup is modal, and dismissing it keeps the selected topic', async () => {
  const { start, chat, deviceRows, state, settle } = await topicFixture()
  const vm = await start({ speech: true, speech_on_device: true, speak: true, field: true })
  const chosen = () => chat.prepare('SELECT topic_id FROM topic_selected').get().topic_id
  const picks = () => deviceRows('SELECT topic_id, how FROM topic_pick')
  const caret = (id) => {
    let color
    walk(find(vm.call('view'), id), (node) => { if (node.text === '▾') color = node.color })
    return color
  }
  const border = (id) => {
    let width
    walk(find(vm.call('view'), id), (node) => { if (node.border?.width) width = node.border.width })
    return width
  }
  let view = vm.call('view')
  const scrim = find(view, 'topics.layer')
  assert.equal(find(scrim, 'topics.card.dismiss')?.on_tap, true, 'the open card has a scrim')
  assert.equal(scrim.frame_align, 'top')
  assert.equal(scrim.align, 'top')
  assert.equal(scrim.max_height, 'infinity')
  assert.ok(find(scrim, 'topics.panel'), 'the card sits on the scrim')
  assert.ok(!find(scrim, 'topics.pick.walk'), 'a chip is not part of the card')
  assert.ok(!find(scrim, 'chatTranscript'), 'the transcript is not part of the card')
  assert.ok(!find(scrim, 'chat.draft'), 'the composer is not under the scrim')
  const stage = find(view, 'chat.stage')
  assert.equal(stage?.type, 'zstack')
  assert.ok(!find(stage, 'topics.pick.walk'), 'the strip sits above the card')
  assert.ok(find(view, 'topics.pick.walk'), 'the chips stay on the screen')
  assert.ok(find(stage.children[0], 'chatTranscript'), 'the transcript is behind the scrim')
  assert.ok(find(stage.children.at(-1), 'topics.card.dismiss'), 'the scrim is the front layer')
  // Only the transcript is under the scrim: the status line, the attach
  // tray and the edit bar (Cancel, Discard) stay live beside the composer.
  for (const id of ['chatSaid', 'chatAttach', 'chatAbout', 'chat.draft']) {
    assert.ok(find(view, id), id + ' is on the screen')
    assert.ok(!find(stage, id), id + ' is not under the scrim')
  }
  assert.equal(chosen(), 'lunch')
  assert.equal(caret('topics.pick.lunch'), 'accent', 'the open card marks its chip')
  assert.equal(border('topics.pick.lunch'), 3, 'the selected chip keeps its border')

  // What the card covers is out of reach because the scrim lies over it,
  // not because the app drops its actions: a message's press is in the layer
  // behind the scrim, and no tap reaches it.
  const press = JSON.stringify(view).match(/chat\.react\.press\/[^"\\]+/)
  assert.ok(press, 'a message sits behind the card')
  assert.ok(JSON.stringify(stage.children[0]).includes(press[0]), 'the message is in the layer the scrim covers')
  assert.ok(!JSON.stringify(stage.children.at(-1)).includes(press[0]), 'the message is not on the scrim')
  assert.equal(chosen(), 'lunch')
  assert.deepEqual(picks(), [])

  // Enough topics that the strip has to fold, so the chevron is a real control behind the card.
  for (let i = 0; i < 6; i++) {
    chat.prepare(`INSERT INTO topic (pk,id,ord,badge,title,state,summary,ask,ask_hash,options,detail,answered_hash,snoozed_until,icon,links,asks,thread,repo,push_key,needs,fallback,secret) VALUES (?,?,?,'',?,'in_progress','','','x','[]','','',0,'','{}','[]','','','','','null','null')`)
      .run(10 + i, 'extra' + i, 10 + i, 'A long topic title number ' + i)
  }
  chat.exec("UPDATE topic_source SET version='wide'")
  vm.call('on_chat', { state: 'live', seq: 2 })
  settle(vm)
  view = vm.call('view')
  const chevron = () => (find(vm.call('view'), 'over/topics.chevron') ?? find(vm.call('view'), 'topics.chevron'))?.label ?? ''
  assert.match(chevron(), /^More topics/)
  vm.call('on_action', 'topics.chevron', null)
  assert.equal(chevron(), 'Fewer topics', 'the topic list stays usable while the card is up')
  assert.ok(find(vm.call('view'), 'over/topics.strip').children.length >= 3)
  assert.ok(find(vm.call('view'), 'topics.panel'), 'unfolding the list leaves the card up')

  vm.call('on_action', 'over/topics.list.dismiss', null)
  vm.call('on_action', 'topics.card.dismiss', null)
  view = vm.call('view')
  assert.ok(!find(view, 'topics.panel'), 'a tap outside closes the card')
  assert.ok(!find(view, 'topics.card.dismiss'))
  assert.equal(chosen(), 'lunch', 'the topic stays selected')
  assert.deepEqual(picks(), [], 'dismissing the card writes no choice')
  assert.equal(caret('topics.pick.lunch'), '#00000000', 'the caret goes with the card')
  assert.equal(border('topics.pick.lunch'), 3, 'the chip still says this topic is the context')

  vm.call('on_action', 'topics.pick.walk', null)
  assert.ok(JSON.stringify(find(vm.call('view'), 'topics.panel')).includes('Where?'), 'a chip still opens its card')
  vm.call('on_action', 'topics.pick.lunch', null)
  view = vm.call('view')
  assert.ok(JSON.stringify(find(view, 'topics.panel')).includes('Beside the river'), 'switching chips switches the card')
  assert.equal(chosen(), 'lunch')

  vm.call('on_action', 'chat.draft.focus', null)
  view = vm.call('view')
  assert.ok(find(view, 'topics.panel'), 'focusing the composer leaves a chosen card up')
  assert.equal(chosen(), 'lunch')
  assert.deepEqual(picks(), [{ topic_id: 'lunch', how: 'tap' }], 'focusing does not clear the choice')
  assert.equal(border('topics.pick.lunch'), 3)
  assert.ok(state.fields.some((call) => call[0] === 'chat.draft' && call[1]?.command === 'focus'), 'the same tap focuses the composer')

  vm.call('on_action', 'chat.draft', 'hello')
  view = vm.call('view')
  assert.equal(find(view, 'chat.draft')?.value, 'hello', 'the keystroke lands')
  assert.ok(find(view, 'topics.panel'), 'typing leaves a chosen card up')
  assert.equal(chosen(), 'lunch')
  assert.deepEqual(picks(), [{ topic_id: 'lunch', how: 'tap' }])
  assert.equal(border('topics.pick.lunch'), 3)

  state.listens.length = 0
  vm.call('on_action', 'voice.talk', null)
  view = vm.call('view')
  assert.ok(find(view, 'topics.panel'), 'starting dictation leaves a chosen card up')
  assert.equal(chosen(), 'lunch')
  assert.deepEqual(picks(), [{ topic_id: 'lunch', how: 'tap' }])
  assert.equal(border('topics.pick.lunch'), 3)
  assert.ok(state.listens.length >= 1, 'dictation actually started')

  vm.call('on_action', 'topics.clear', null)
  view = vm.call('view')
  assert.ok(!find(view, 'topics.panel'), 'Close topic still puts the card away')
  assert.deepEqual(picks(), [{ topic_id: '', how: 'tap' }], 'only the explicit clear writes a clear')
  assert.notEqual(border('topics.pick.lunch'), 3, 'the chip is no longer the context')
  vm.close()
})

await check('a card the owner chose stays through typing, dictation and the agent; one that opened itself goes', async () => {
  const { start, chat, deviceRows, state, settle } = await topicFixture()
  const vm = await start({ speech: true, speech_on_device: true, speak: true, field: true })
  const chosen = () => chat.prepare('SELECT topic_id FROM topic_selected').get().topic_id
  const sync = (seq) => { vm.call('on_chat', { state: 'live', seq }); settle(vm) }
  assert.ok(find(vm.call('view'), 'topics.panel'), 'the shared choice opens its card')
  // Dictation (the phase hook runs for a tap, a held key and hands-free alike).
  vm.call('on_action', 'voice.talk', null)
  assert.ok(find(vm.call('view'), 'topics.panel'), 'dictation leaves the chosen card up')
  assert.ok(state.listens.length >= 1, 'dictation actually started')
  // The agent clears the selection, or the lists change: the service does not
  // take the clear from the agent, and a new or changed topic changes nothing.
  chat.exec("UPDATE topic SET summary='Changed', ask_hash='l2' WHERE id='lunch'; UPDATE topic_source SET version='two'")
  sync(2)
  assert.equal(chosen(), 'lunch')
  assert.ok(find(vm.call('view'), 'topics.panel'), 'a changed topic leaves the card up')
  chat.exec("INSERT INTO topic (pk,id,ord,badge,title,state,summary,ask,ask_hash,options,detail,answered_hash,snoozed_until,icon,links,asks,thread,repo,push_key,needs,fallback,secret) VALUES (3,'extra',0,'','Extra','waiting_on_owner','','Now?','x1','[{\"label\":\"Yes\",\"send\":\"Yes.\"}]','','',0,'','{}','[]','','','','','null','null'); UPDATE topic_source SET version='three'")
  sync(3)
  assert.ok(find(vm.call('view'), 'topics.panel'), 'a new topic that asks does not replace the chosen card')
  assert.ok(JSON.stringify(find(vm.call('view'), 'topics.panel')).includes('Beside the river') || JSON.stringify(find(vm.call('view'), 'topics.panel')).includes('Changed'), 'it is still Lunch')
  assert.equal(chosen(), 'lunch')
  assert.deepEqual(deviceRows('SELECT * FROM topic_pick'), [], 'no automatic write')
  // A bundle reload keeps the choice: it is the shared row.
  vm.close()
  const again = await start({ speech: true, speech_on_device: true, speak: true, field: true })
  assert.ok(find(again.call('view'), 'topics.panel'), 'a reload still shows the chosen topic')
  again.close()
})

await check('choosing a topic from the expanded topic bar opens its card', async () => {
  const { start, chat, deviceRows, settle, tick } = await topicFixture()
  const vm = await start({ speech: true, speech_on_device: true, speak: true, field: true })
  for (let i = 0; i < 6; i++) {
    chat.prepare(`INSERT INTO topic (pk,id,ord,badge,title,state,summary,ask,ask_hash,options,detail,answered_hash,snoozed_until,icon,links,asks,thread,repo,push_key,needs,fallback,secret) VALUES (?,?,?,'',?,'in_progress','Summary of ' || ?,'','x','[]','','',0,'','{}','[]','','','','','null','null')`)
      .run(10 + i, 'extra' + i, 10 + i, 'A long topic title number ' + i, 'extra' + i)
  }
  chat.exec("UPDATE topic_source SET version='wide'")
  vm.call('on_chat', { state: 'live', seq: 2 })
  settle(vm)
  const chosen = () => chat.prepare('SELECT topic_id FROM topic_selected').get().topic_id
  const expand = () => { vm.call('on_action', 'topics.chevron', null); assert.equal(find(vm.call('view'), 'over/topics.chevron')?.label, 'Fewer topics', 'the bar is expanded') }
  const cardText = () => { const n = find(vm.call('view'), 'topics.panel'); return n ? JSON.stringify(n) : '' }
  const sync = (seq) => { vm.call('on_chat', { state: 'live', seq }); settle(vm) }
  const tap = (id) => { vm.call('on_action', 'topics.pick.' + id, null); sync(chat.prepare("SELECT 1").get() ? 90 + Math.floor(Math.random() * 1e6) : 0) }
  const settleShared = () => {
    // The service takes the pick: the shared row now says what the pad chose.
    const mine = deviceRows('SELECT topic_id, at FROM topic_pick')[0]
    if (mine) chat.exec(`UPDATE topic_selected SET topic_id='${mine.topic_id}', at=${mine.at}, device_id='fold', how='tap'`)
    chat.exec("UPDATE topic_source SET version='v" + Math.random() + "'")
    sync(100 + Math.floor(Math.random() * 1e6))
  }
  // A card standing, put away by the owner, the bar expanded, another topic chosen.
  vm.call('on_action', 'topics.card.dismiss', null)
  assert.ok(!find(vm.call('view'), 'topics.panel'))
  expand()
  assert.ok(find(vm.call('view'), 'over/topics.pick.extra5'), 'the expanded bar lists every topic')
  vm.call('on_action', 'over/topics.pick.extra5', null)
  assert.match(cardText(), /Summary of extra5/, 'the card opens at once')
  assert.ok(!find(vm.call('view'), 'over/topics.list'), 'and the list is not left over it')
  tick(vm)
  assert.match(cardText(), /Summary of extra5/, 'and the card is still up')
  settleShared()
  assert.match(cardText(), /Summary of extra5/, 'and stays open when the service takes the pick')
  assert.equal(chosen(), 'extra5')
  // The bar expanded again with the card up: choosing another topic switches it.
  expand()
  vm.call('on_action', 'topics.pick.extra4', null)
  assert.match(cardText(), /Summary of extra4/)
  tick(vm)
  settleShared()
  assert.match(cardText(), /Summary of extra4/, 'the replica catching up does not take the card back')
  // The card put away, the bar expanded, the same topic chosen again.
  vm.call('on_action', 'topics.card.dismiss', null)
  expand()
  vm.call('on_action', 'topics.pick.extra4', null)
  assert.match(cardText(), /Summary of extra4/, 'the chosen topic’s chip brings its card back')
  // The open topic, its card up under the list: its chip there shows the card, and does not shut it.
  expand()
  vm.call('on_action', 'over/topics.pick.extra4', null)
  assert.match(cardText(), /Summary of extra4/)
  assert.ok(!find(vm.call('view'), 'over/topics.list'))
  vm.call('on_action', 'topics.chevron', null)
  vm.call('on_action', 'topics.pick.extra3', null)
  vm.call('on_action', 'topics.pick.extra2', null)
  tick(vm)
  assert.match(cardText(), /Summary of extra2/)
  assert.ok(!find(vm.call('view'), 'over/topics.list'))
  vm.close()
})

await check('tapping a topic’s notification opens its card, whatever the pad was doing', async () => {
  const { start, chat, deviceRows, settle, tick, advance } = await topicFixture(true)
  const cardText = (vm) => { const n = find(vm.call('view'), 'topics.panel'); return n ? JSON.stringify(n) : '' }
  const tapped = (vm, id) => { vm.call('on_notification', 'topic:' + id, {}); settle(vm); tick(vm) }
  // Warm: the app is open on another topic's card, the replica unchanged since.
  let vm = await start({ speech: true, speak: true, field: true })
  assert.ok(find(vm.call('view'), 'topics.panel'), 'Lunch is up')
  tapped(vm, 'walk')
  assert.match(cardText(vm), /Where\?/, 'the tap on Walk’s notification opens Walk’s card')
  assert.deepEqual(deviceRows('SELECT topic_id, how FROM topic_pick'), [{ topic_id: 'walk', how: 'tap' }], 'as a hand pick')
  // Warm, with the card put away and the bar expanded.
  for (let i = 0; i < 6; i++) {
    chat.prepare(`INSERT INTO topic (pk,id,ord,badge,title,state,summary,ask,ask_hash,options,detail,answered_hash,snoozed_until,icon,links,asks,thread,repo,push_key,needs,fallback,secret) VALUES (?,?,?,'',?,'in_progress','Summary of ' || ?,'','x','[]','','',0,'','{}','[]','','','','','null','null')`)
      .run(10 + i, 'extra' + i, 10 + i, 'A long topic title number ' + i, 'extra' + i)
  }
  chat.exec("UPDATE topic_source SET version='wide'")
  vm.call('on_chat', { state: 'live', seq: 2 }); settle(vm)
  vm.call('on_action', 'topics.card.dismiss', null)
  vm.call('on_action', 'topics.chevron', null)
  assert.equal(find(vm.call('view'), 'over/topics.chevron')?.label, 'Fewer topics')
  tapped(vm, 'extra3')
  assert.match(cardText(vm), /Summary of extra3/, 'a topic that is not asking anything opens its card too')
  tapped(vm, 'lunch')
  assert.match(cardText(vm), /Beside the river/, 'and again, from the expanded bar')
  vm.close()
  // Cold: the app starts from the tap.
  vm = await start({ speech: true, speak: true, field: true })
  chat.exec("UPDATE topic_selected SET topic_id='',at=0,device_id='',how=''; UPDATE topic_source SET version='cold'")
  vm.close()
  vm = await start({ speech: true, speak: true, field: true })
  tapped(vm, 'walk')
  assert.match(cardText(vm), /Where\?/, 'a cold start opens the card')
  // A topic that is gone says so.
  tapped(vm, 'nothere')
  advance(60)
  vm.call('on_chat', { state: 'live', seq: 9 }); settle(vm); tick(vm)
  assert.match(find(vm.call('view'), 'toast')?.text ?? '', /no longer here/, 'a topic that never comes says so')
  vm.close()
})

await check('the top bar above an open topic card still answers a tap', async () => {
  // The card's scrim covers the transcript only. The speaker, settings and
  // usage sit above it in plain sight, so a tap on them is never dropped
  // as if it were behind the card (the speaker tap did nothing, 2026-12-17).
  const { start, settle } = await topicFixture()
  const vm = await start({ speech: true, speech_on_device: true, speak: true, field: true })
  let view = vm.call('view')
  assert.ok(find(view, 'topics.panel'), 'the card is up')
  const stage = find(view, 'chat.stage')
  for (const id of ['voice.speaker', 'jevons.settings', 'usage.open']) {
    if (find(view, id)) assert.ok(!find(stage, id), id + ' is not behind the card')
  }
  assert.match(find(view, 'voice.speaker')?.label ?? '', /^Speak to me/)
  vm.call('on_action', 'voice.speaker', null)
  settle(vm)
  view = vm.call('view')
  assert.match(find(view, 'voice.speaker')?.label ?? '', /^Stop speaking to me/, 'the speaker turns on with the card up')
  assert.ok(find(view, 'topics.panel'), 'the card stays up')
  vm.call('on_action', 'voice.speaker.long_press', null)
  settle(vm)
  assert.match(find(vm.call('view'), 'voice.speaker')?.label ?? '', /muted/, 'a hold mutes Jevons with the card up')
  vm.call('on_action', 'voice.speaker.long_press', null)
  settle(vm)
  vm.call('on_action', 'jevons.settings', null)
  settle(vm)
  assert.ok(JSON.stringify(vm.call('view')).includes('Left-handed') || JSON.stringify(vm.call('view')).includes('Settings'), 'settings open with the card up')
  vm.close()
})

// Every control the owner can reach while a topic card is up does something.
// The card once dropped every action not on its allowlist, and each control
// it forgot failed silently: Settings would not close, the private secret
// card's field, Send and Cancel did nothing, re-pairing was swallowed and
// Escape did not even close the card (2026-12-19). The scrim is what covers;
// only what lies in the layer under it is out of reach. So: from each screen
// the owner can be on with a card up, fire every control that is not under
// the scrim, each in an app of its own, and fail for any that changes
// nothing at all: not the screen, not the host, not the device's rows.
function reachable(view) {
  const stage = find(view, 'chat.stage')
  const covered = new Set()
  if (stage) walk(stage.children[0], (n) => covered.add(n))
  const out = []
  walk(view, (n) => {
    if (typeof n.id !== 'string' || covered.has(n) || n.disabled === true) return
    if (n.type === 'button' || n.on_tap) out.push([n.id, null])
    if (n.on_long_press) out.push([n.id + '.long_press', null])
    if (n.type === 'toggle') out.push([n.id, !n.value])
    if (n.type === 'text_field') out.push([n.id, 'typed'])
  })
  const sheet = view?.root?.sheet
  if (sheet?.id) out.push([sheet.id + '.dismiss', null])
  for (const c of view?.root?.commands ?? []) if (!c.disabled) out.push([c.id, null])
  return [...new Map(out.map((a) => [a[0], a])).values()]
}

async function cardUpScreens() {
  const caps = { speech: true, speech_on_device: true, speak: true, field: true }
  // Each screen is made from a fresh app, the card up on its topic.
  const screens = {
    chat: async () => { const f = await topicFixture(); return { f, vm: await f.start(caps) } },
    settings: async () => {
      const f = await topicFixture(); const vm = await f.start(caps)
      vm.call('on_action', 'jevons.settings', null); f.settle(vm)
      return { f, vm }
    },
    pairing: async () => {
      const f = await topicFixture(); const vm = await f.start(caps)
      vm.call('on_status', { state: 'pairing_required' }); f.settle(vm)
      declineTailnet(vm, f.state); f.settle(vm)
      return { f, vm }
    },
    // An agent's secret prompt: its card on the chat, outside the topic card's scrim.
    secrets: async () => {
      const f = await topicFixture()
      f.chat.exec(`UPDATE topic SET secret='{"thread_id":"th","item_id":"it"}' WHERE id='walk'; UPDATE topic_selected SET topic_id='walk';
        INSERT INTO secret_card (thread_id, item_id, thread_title, label, reason, url, delivery, fields, status, at)
        VALUES ('th', 'it', 'Overseer', 'API key', 'To call the API.', '', 'secretRef', '[{"name":"value","label":"API key","secret":true}]', 'pending', 1)`)
      const vm = await f.start(caps)
      vm.call('on_chat', { state: 'live', seq: 9 }); f.settle(vm)
      return { f, vm }
    },
  }
  return screens
}

function footprint(f, vm) {
  const tables = f.deviceRows("SELECT name FROM sqlite_master WHERE type='table'").map((r) => r.name)
  const rows = Object.fromEntries(tables.map((t) => [t, f.deviceRows(`SELECT * FROM "${t}"`)]))
  const { logs, ...host } = f.state
  return JSON.stringify([vm.call('view'), host, rows, f.requests, f.opens])
}

await check('with a topic card up, every control the owner can reach does something', async () => {
  const screens = await cardUpScreens()
  const silent = []
  let fired = 0
  for (const [name, make] of Object.entries(screens)) {
    const { f, vm } = await make()
    const view = vm.call('view')
    assert.ok(name === 'chat' ? find(view, 'topics.panel') : view.root.sheet?.id, name + ' is on screen')
    const controls = reachable(view)
    assert.ok(controls.length > 0, name + ' has controls')
    vm.close()
    for (const [id, value] of controls) {
      const { f, vm } = await make()
      const before = footprint(f, vm)
      vm.call('on_action', id, value)
      f.settle(vm)
      if (footprint(f, vm) === before) silent.push(name + ': ' + id)
      fired++
      vm.close()
    }
  }
  assert.ok(fired > 10, 'enough controls were fired: ' + fired)
  // (A tap on the panel makes an automatically opened topic the owner's choice. This one is their
  // choice already, so the tap changes nothing: before the conversation was rows it only seemed to,
  // because the thread was first read after it and the voice kept its place then.)
  // (The secret card's screen is the chat too, with its card on top.)
  assert.deepEqual(silent.filter((s) => s !== 'chat: topics.panel' && s !== 'secrets: topics.panel'), [], 'controls that did nothing with a card up')
})

// An agent's secret prompt (docs/design/secret-cards.md): the card is drawn from the
// service's secret_card row, and what the owner types stays in the native host. The host
// here does what PadViews.java and ViewTree.swift do with a secret_field: it keeps the
// text in its own view, tells Luau only whether the field is filled, and on Save reads its
// fields and posts them to the service itself. The marker typed into the passphrase must
// never cross into the VM, nor reach a row, a host call (the log, speech, a request), the
// screen or the saved state. Each seeded fault below is a way a host or the bundle could
// leak it; the scan must catch every one, or it proves nothing.
const SECRET_MARKER = 'SYNTHETIC-pass-7f3a9c21'
const SECRET_FAULTS = {
  // The host reports a secret field's text as a text_field's (session.typed).
  'host sends the text': {},
  // The host echoes what it posted in its answer to Luau.
  'host echoes the values': {},
  // The host lets host.field read a secret field, and the bundle shows what it reads.
  'bundle reads the field': {
    mutate: (src) => src.replace('filled[id] = value == true', 'filled[id] = value == true; local got: any = (host :: any).field(id, {}); if got then problem["th/it"] = got.text end'),
  },
}
async function secretScenario(fault) {
  const modules = fault && SECRET_FAULTS[fault].mutate ? { ...shipped, secrets: SECRET_FAULTS[fault].mutate(shipped.secrets) } : shipped
  if (fault && SECRET_FAULTS[fault].mutate) assert.notEqual(modules.secrets, shipped.secrets, 'the fault applies')
  const f = await topicFixture(false, modules)
  f.chat.exec(`INSERT INTO secret_card (thread_id, item_id, thread_title, label, reason, url, delivery, fields, status, at)
    VALUES ('th', 'it', 'Overseer', 'Home Wi-Fi', 'To put the inverters on the network.', '', 'secretRef',
    '[{"name":"ssid","label":"Network name","secret":false},{"name":"passphrase","label":"Passphrase","secret":true}]', 'pending', 1)`)
  f.chat.exec("UPDATE secret_card SET topic_id='lunch'; UPDATE topic SET title='Private request',badge='Private input',purpose='entry',action='private',ephemeral=1 WHERE id='lunch'")
  const vm = await f.start({ speech: true, speech_on_device: true, speak: true, field: true })
  // Everything that crosses into the VM, from here on.
  const crossings = []
  for (const m of ['call', 'invoke']) {
    const real = vm[m].bind(vm)
    vm[m] = (...a) => { crossings.push(JSON.stringify(a)); return real(...a) }
  }
  vm.call('on_chat', { state: 'live', seq: 9 }); f.settle(vm)
  const typed = {}
  if (fault === 'bundle reads the field') f.hooks.field = (id) => (id in typed ? { text: typed[id] } : null)
  const type = (id, text) => {
    typed[id] = text
    vm.call('on_action', id, fault === 'host sends the text' ? text : text !== '')
    f.settle(vm)
  }
  const view = vm.call('view')
  const ssid = find(view, 'secrets.field.th/it.1'), pass = find(view, 'secrets.field.th/it.2')
  assert.equal(ssid?.type, 'secret_field', 'the network name is an input the host keeps')
  assert.equal(ssid.secret, true, 'a requesting agent cannot disable masking')
  assert.equal(pass?.secret, true, 'the passphrase is masked')
  for (const shown of ['Overseer', 'Home Wi-Fi', 'To put the inverters on the network.'])
    assert.ok(JSON.stringify(view).includes(shown), 'the card shows ' + shown)
  const row = find(view, 'secrets.buttons.th/it')
  assert.ok(row.type === 'hstack' && row.spacing >= 16 && row.children.length === 2, 'Save and Decline sit apart')
  assert.ok(row.children.every((b) => b.max_width === 'infinity' && !b.lines), 'each takes its share and its words wrap')
  assert.equal(find(view, 'secrets.save.th/it').disabled, true, 'Save waits for every field')
  type('secrets.field.th/it.1', 'Lab Home')
  assert.equal(find(vm.call('view'), 'secrets.save.th/it').disabled, true, 'one field is not enough')
  type('secrets.field.th/it.2', SECRET_MARKER)
  vm.call('on_action', 'secrets.save.th/it', null); f.settle(vm)
  // The host's half: it reads its own fields by the ids Luau named and posts the values.
  // (A faulty host may never get this far; the scan still runs.)
  const [ask] = f.state.secretAnswers ?? []
  if (ask || !fault) {
    const values = Object.fromEntries(ask.fields.map((x) => [x.name, typed[x.field]]))
    const posted = JSON.stringify({ thread_id: ask.thread_id, item_id: ask.item_id, values })
    assert.ok(posted.includes(SECRET_MARKER) && posted.includes('Lab Home'), 'the host posts both values')
    vm.invoke(f.answerCbs[0], fault === 'host echoes the values' ? { status: 'saved', values } : { status: 'saved' }); f.settle(vm)
    assert.ok(fault || find(vm.call('view'), 'secrets.busy.th/it'), 'the card waits for the row')
  }
  // The service settles the row; the card goes from the chat.
  f.chat.exec(`UPDATE secret_card SET status = 'saved' WHERE item_id = 'it'`)
  vm.call('on_chat', { state: 'live', seq: 10 }); f.settle(vm)
  const after = vm.call('view')
  assert.equal(find(after, 'secrets.card.th/it'), null, 'a saved card clears itself')
  // Where the marker went. The host's calls hold the log, speech (speak, audio and the
  // speech requests) and every row write; the transcript is the device's owner_message
  // rows and the chat replica's message rows; the screen is every view drawn.
  const dump = (db) => db.prepare("SELECT name FROM sqlite_master WHERE type='table'").all()
    .map(({ name }) => JSON.stringify(db.prepare(`SELECT * FROM "${name}"`).all())).join('')
  const places = {
    'into Luau (calls, callbacks and host answers)': crossings.join('\n') + f.calls.filter((c) => c.startsWith('=> ')).join('\n'),
    'host calls (log, speech, requests, rows)': f.calls.join('\n'),
    'device rows (transcript, outbox)': dump(f.device),
    'chat replica': dump(f.chat),
    screen: JSON.stringify(view) + JSON.stringify(vm.call('view')) + JSON.stringify(after),
    'saved state': JSON.stringify(vm.call('save')),
  }
  vm.close()
  return Object.keys(places).filter((p) => places[p].includes(SECRET_MARKER))
}

await check('a secret card answers from host-held fields, clears when the row settles, and its value reaches nothing', async () => {
  assert.deepEqual(await secretScenario(null), [], 'the value reached')
})

await check('the secret leak scan catches every seeded leak', async () => {
  for (const fault of Object.keys(SECRET_FAULTS))
    assert.notDeepEqual(await secretScenario(fault), [], 'missed: ' + fault)
})

await check('a host without secret_answer shows the card and where to answer it, with no inputs', async () => {
  const f = await topicFixture()
  f.chat.exec(`INSERT INTO secret_card (thread_id, item_id, thread_title, label, reason, url, delivery, fields, status, at)
    VALUES ('th', 'it', 'Overseer', 'API key', '', '', 'secretRef', '[{"name":"value","label":"API key","secret":true}]', 'pending', 1)`)
  // A VM whose host names leave out secret_answer is an older host.
  const base = makeHost(f.state)
  const old = await createVM({ hostNames: [...HostNames, 'chat_info', 'request_id', 'chat_query', 'pad_state'],
    host: (name, args) => name === 'chat_query' ? f.chat.prepare(args[0]).all(...(Array.isArray(args[1]) ? args[1] : []))
      : name === 'chat_info' ? { state: 'live' } : base(name, args) })
  old.load(shipped, 'jevons')
  old.call('init', { pad_id: 'lab', platform: 'android', capabilities: { chat_replica: true } })
  old.call('on_status', { state: 'connected' })
  old.call('on_chat', { state: 'live', seq: 2 })
  const view = old.call('view')
  assert.ok(find(view, 'secrets.update.th/it'), 'it says where to answer')
  assert.equal(find(view, 'secrets.field.th/it.1'), null, 'and offers no input')
  old.close()
})

// The window is there for a card that fits too: the keyboard shortens the chat, and a card laid
// straight in it was squeezed until the field being typed into had no height (and lost focus).
await check('a secret card is in a scroll window no taller than itself nor than its share of the screen', async () => {
  const f = await topicFixture()
  f.chat.exec(`INSERT INTO secret_card (thread_id, item_id, thread_title, label, reason, url, delivery, fields, status, at)
    VALUES ('th', 'it', 'Overseer', 'API key', 'A long reason.', '', 'secretRef', '[{"name":"value","label":"API key","secret":true}]', 'pending', 1)`)
  const open = async height => {
    f.measured.height = height
    const vm = await f.start({ measure: true })
    vm.call('on_chat', { state: 'live', seq: 2 }); f.settle(vm)
    return vm
  }
  let vm = await open(900)
  let view = vm.call('view')
  const scroll = find(view, 'secrets.scroll')
  assert.ok(scroll, 'a tall card scrolls')
  assert.equal(scroll.type, 'scroll')
  assert.equal(scroll.height, 600, 'in 60% of the 1000-point viewport')
  assert.ok(find(scroll, 'secrets.buttons.th/it') && find(scroll, 'secrets.field.th/it.1'), 'with its field and buttons inside')
  vm.close()
  vm = await open(300)
  view = vm.call('view')
  assert.equal(find(view, 'secrets.scroll')?.height, 300, 'a card that fits has a window its own height')
  assert.ok(find(view, 'secrets.buttons.th/it'))
  vm.close()
  vm = await open(0)
  assert.equal(find(vm.call('view'), 'secrets.scroll')?.height, 600, 'a measure of nothing does not hide the card')
  vm.close()
})

await check('opening the snoozed list asks the strip to scroll to it, and closing it does not', async () => {
  const f = await topicFixture()
  for (let i = 0; i < 5; i++) {
    f.chat.prepare(`INSERT INTO topic (pk,id,ord,badge,title,state,summary,ask,ask_hash,options,detail,answered_hash,snoozed_until,icon,links,asks,thread,repo,push_key,needs,fallback,secret) VALUES (?,?,?,'',?,'in_progress','','','x','[]','','',9000000000000,'','{}','[]','','','','','null','null')`)
      .run(20 + i, 'asleep' + i, 20 + i, 'Sleeper number ' + i)
  }
  f.chat.exec("UPDATE topic_source SET version='asleep'")
  const vm = await f.start({})
  vm.call('on_chat', { state: 'live', seq: 2 }); f.settle(vm)
  // Enough awake that they do not fit one line: the list is opened first, and the button is in it.
  f.state.width = 380
  for (let i = 0; i < 6; i++) {
    f.chat.prepare(`INSERT INTO topic (pk,id,ord,badge,title,state,summary,ask,ask_hash,options,detail,answered_hash,snoozed_until,icon,links,asks,thread,repo,push_key,needs,fallback,secret) VALUES (?,?,?,'',?,'in_progress','','','x','[]','','',0,'','{}','[]','','','','','null','null')`)
      .run(40 + i, 'awake' + i, 40 + i, 'A long topic title number ' + i)
  }
  f.chat.exec("UPDATE topic_source SET version='awake'")
  vm.call('on_chat', { state: 'live', seq: 3 }); f.settle(vm)
  const strip = () => find(vm.call('view'), 'over/topics.strip')
  vm.call('on_action', 'topics.chevron', null)
  const token = strip().reveal_token
  assert.equal(typeof token, 'number', 'the list always carries a token, so a host sees the first one as shown')
  assert.equal(strip().reveal, undefined, 'nothing is asked for yet')
  vm.call('on_action', 'over/topics.snoozed', null)
  let open = strip()
  assert.equal(open.reveal_token, token + 1, 'opening the list is a new ask')
  const header = open.children.find(row => JSON.stringify(row).includes('topics.snoozed"'))
  assert.equal(open.reveal, header.id, 'the ask is the row holding the "N snoozed" button')
  assert.ok(open.children.some(row => row.id === 'over/topics.snoozed.row.asleep0'), 'the snoozed rows follow it')
  vm.call('on_action', 'over/topics.snoozed', null)
  open = strip()
  assert.equal(open.reveal_token, token + 1, 'closing the list asks for nothing')
  assert.equal(open.reveal, undefined)
  vm.close()
})

// The owner, 2026-12-25: "a modal that hovers over the UI, not something that takes up more space
// over the top of the chat. The chat itself shouldn't move when I expand and collapse"; and "I don't
// want the collapse expand chevron to scroll up as I scroll up through the topics".
await check('opening the list of topics changes nothing the chat is laid out by', async () => {
  for (const [width, platform] of [[380, 'android'], [820, 'android'], [820, 'ios']]) {
    const f = await topicFixture()
    f.state.width = width
    for (let i = 0; i < 26; i++) {
      f.chat.prepare(`INSERT INTO topic (pk,id,ord,badge,title,state,summary,ask,ask_hash,options,detail,answered_hash,snoozed_until,icon,links,asks,thread,repo,push_key,needs,fallback,secret) VALUES (?,?,?,'',?,?,'',?,'x','[]','','',0,'','{}','[]','','','','','null','null')`)
        .run(40 + i, 'plan' + i, 40 + i, 'Plan number ' + i, i === 25 ? 'waiting_on_owner' : 'in_progress', i === 25 ? 'Well?' : '')
    }
    f.chat.exec("UPDATE topic_source SET version='long'")
    const vm = await f.start({ field: true }, platform)
    vm.call('on_chat', { state: 'live', seq: 2 }); f.settle(vm)
    vm.call('on_action', 'topics.card.dismiss', null)
    // Everything on the sheet but what the open list's own slot holds.
    const under = () => JSON.stringify(vm.call('view').root.sheet, (k, v) => v && v.id === 'topics.list.slot' ? v.id : v)
    const list = () => find(vm.call('view'), 'over/topics.list')
    const shut = under()
    vm.call('on_action', 'topics.chevron', null)
    assert.ok(list(), 'the list is open')
    assert.equal(under(), shut, `${platform} ${width}: the bar, the chat and the composer are laid out as they were`)

    // It lies over the bar and the chat, the last child of their stack, and never over the composer.
    const upper = find(vm.call('view'), 'chat.upper')
    assert.equal(upper.children.at(-1).id, 'topics.list.slot')
    assert.ok(find(upper, 'topics.strip') && find(upper, 'chatTranscript'))
    assert.ok(!find(upper, 'chat.draft') && !find(upper, 'voice.talk'), 'the composer and the microphone are outside it')
    const ids = []
    ;(function walk(n) { if (n && typeof n === 'object') { if (typeof n.id === 'string') ids.push(n.id); Object.values(n).forEach(walk) } })(upper)
    assert.equal(new Set(ids.filter(id => /^(over\/)?topics\./.test(id))).size, ids.filter(id => /^(over\/)?topics\./.test(id)).length, 'no id is on the sheet twice')

    // The chevron is beside the scroll, not in it, in a box as tall as the bar and as far from the edge.
    const scroll = find(list(), 'over/topics.strip'), bar = find(upper, 'topics.strip')
    assert.ok(!find(scroll, 'over/topics.chevron'), 'the chevron does not scroll')
    const beside = find(list(), 'over/topics.list.panel').children[0]
    assert.equal(beside.children[0].id, 'over/topics.strip')
    assert.equal(beside.children[1].height, bar.height)
    assert.equal(beside.children[1].children[0].id, 'over/topics.chevron')
    assert.equal(beside.padding[3], bar.padding[1])
    // No row reaches into its column.
    for (const row of scroll.children) {
      const wide = row.children.reduce((sum, n) => sum + n.width, 0) + row.spacing * (row.children.length - 1)
      assert.ok(wide <= scroll.room, `a row is ${wide} wide in ${scroll.room}`)
    }
    assert.equal(scroll.room, bar.room - 48 - beside.spacing)
    assert.equal(scroll.children.flatMap(row => row.children).filter(n => n.id.startsWith('over/topics.pick.')).length, 28)

    // A tap beside it shuts it and does nothing else; so do the arrow and a tap on the composer.
    for (const id of ['over/topics.list.dismiss', 'over/topics.chevron', 'chat.draft.tap']) {
      if (!list()) vm.call('on_action', 'topics.chevron', null)
      assert.ok(list())
      vm.call('on_action', id, null)
      assert.ok(!list(), id + ' shuts it')
      assert.equal(under(), shut, id + ' changes nothing else')
    }
    vm.close()
  }
})

await check('a snoozed private topic forgets the editor and a pending file confirmation', async () => {
  const f = await topicFixture()
  f.chat.exec(`INSERT INTO secret_card (thread_id,item_id,thread_title,label,reason,url,delivery,fields,status,at,topic_id)
    VALUES ('th','it','Overseer','Wi-Fi','To join the network','','file','[{"name":"value","label":"Key"}]','pending',1,'lunch');
    UPDATE topic SET title='Private request',badge='Private input',purpose='entry',action='private',ephemeral=1 WHERE id='lunch'`)
  const vm = await f.start({})
  vm.call('on_chat', { state: 'live', seq: 2 }); f.settle(vm)
  const editor = 'secrets.field.th/it.1'
  assert.equal(find(vm.call('view'), editor).secret, true)
  vm.call('on_action', editor, true)
  vm.call('on_action', 'secrets.send_file.th/it', null)
  assert.equal(f.state.secretAnswers, undefined)
  vm.call('on_action', 'secrets.save.th/it', null)
  assert.ok(find(vm.call('view'), 'secrets.file.th/it'))
  vm.call('on_action', 'topics.when.lunch', null)
  assert.ok(find(vm.call('view'), 'topics.until.1h.lunch'))
  vm.call('on_action', 'topics.until.1h.lunch', null)
  assert.equal(find(vm.call('view'), editor), null, 'editor leaves the native tree immediately')
  vm.call('on_action', editor, true)
  vm.call('on_action', 'secrets.send_file.th/it', null)
  assert.equal(f.state.secretAnswers, undefined, 'late callbacks cannot send')
  f.chat.exec("UPDATE topic SET snoozed_until=9000000000000 WHERE id='lunch'; UPDATE topic_source SET version='asleep'")
  vm.call('on_chat', { state: 'live', seq: 3 }); f.settle(vm)
  assert.equal(find(vm.call('view'), editor), null, 'no duplicate inline card')
  f.chat.exec("UPDATE topic SET snoozed_until=0 WHERE id='lunch'; UPDATE topic_source SET version='awake'; UPDATE topic_selected SET topic_id=''")
  vm.call('on_chat', { state: 'live', seq: 4 }); f.settle(vm)
  vm.call('on_action', 'topics.pick.lunch', null)
  assert.equal(find(vm.call('view'), 'secrets.save.th/it').disabled, true, 'empty editor after wake')
  assert.equal(find(vm.call('view'), 'secrets.file.th/it'), null)
  vm.close()
})

await check('a private request marks its chip, says how long the agent waits, and an ended one can be dismissed', async () => {
  const f = await topicFixture()
  f.chat.exec(`INSERT INTO secret_card (thread_id,item_id,thread_title,label,reason,url,delivery,fields,status,at,topic_id)
    VALUES ('th','it','Overseer','Wi-Fi','To join the network','','secretRef','[{"name":"value","label":"Key"}]','pending',1,'lunch');
    UPDATE topic SET title='Private request',badge='Private input',purpose='entry',action='private',ephemeral=1 WHERE id='lunch'`)
  const vm = await f.start({})
  vm.call('on_chat', { state: 'live', seq: 2 }); f.settle(vm)
  assert.match(find(vm.call('view'), 'secrets.wait.th/it').text, /never more than an hour, even while snoozed/)
  f.chat.exec("UPDATE topic_selected SET topic_id=''")
  vm.call('on_chat', { state: 'live', seq: 3 }); f.settle(vm)
  const quiet = JSON.stringify(find(vm.call('view'), 'topics.pick.lunch'))
  f.chat.exec("UPDATE topic SET action='' WHERE id='lunch'; UPDATE topic_source SET version='plain'")
  vm.call('on_chat', { state: 'live', seq: 4 }); f.settle(vm)
  assert.notEqual(quiet, JSON.stringify(find(vm.call('view'), 'topics.pick.lunch')), 'a private request looks like one that waits')
  const ended = 'context:private/ended/x'
  f.chat.exec(`UPDATE topic SET id='${ended}',title='Private request ended',badge='Request ended',purpose='warning',summary='No value was saved.' WHERE id='lunch';
    UPDATE topic_source SET version='ended'; UPDATE topic_selected SET topic_id='${ended}',at=at+1`)
  vm.call('on_chat', { state: 'live', seq: 5 }); f.settle(vm)
  assert.ok(find(vm.call('view'), 'topics.dismiss.' + ended), 'the ended topic can be dismissed')
  vm.call('on_action', 'topics.dismiss.' + ended, null)
  assert.equal(find(vm.call('view'), 'topics.dismiss.' + ended), null)
  vm.close()
})

await check('every kind of card can be dismissed from the card itself', async () => {
  // The owner, 2026-12-25: "I have no way to dismiss it without talking to you".
  // Every source a card can come from is read from the service's own list, so
  // a new one is held to this without being added here.
  const go = readFileSync(new URL('../../service/contexttopics.go', import.meta.url), 'utf8')
  const sources = [...go.match(/var contextSources = map\[string\]string\{([\s\S]*?)\n\}/)[1].matchAll(/^\s*"([^"]+)":/gm)].map(m => m[1])
  assert.ok(sources.includes('notice:') && sources.length >= 10, `sources: ${sources}`)
  const actions = { 'context:send/': 'message:x', 'context:private/': 'private', 'context:nearhome/': 'nearhome:x',
    'context:applet/': 'applet:x', 'context:location/': 'location:x', 'context:stepup/': 'stepup', 'context:outbound/': 'outbound' }
  const cards = sources.map(prefix => ({ id: prefix + (prefix === 'notice:' ? 'car/abc/low' : 'mabc'), ephemeral: 1, action: actions[prefix] ?? '' }))
  cards.push({ id: 'notice:signal/own-key', ephemeral: 1, action: '' }, { id: 'context:pad/abc/update', ephemeral: 1, action: 'pad:update' },
    { id: 'lunch', ephemeral: 0, action: '' })
  const f = await topicFixture()
  const vm = await f.start({})
  let was = 'lunch', seq = 2
  for (const card of cards) {
    f.chat.exec(`UPDATE topic SET id='${card.id}',title='A card',badge='A card',ephemeral=${card.ephemeral},action='${card.action}' WHERE id='${was}';
      UPDATE topic_source SET version='${seq}'; UPDATE topic_selected SET topic_id='${card.id}',at=${Date.now() + seq * 60000}`)
    was = card.id
    vm.call('on_chat', { state: 'live', seq: seq++ }); f.settle(vm)
    const panel = find(vm.call('view'), 'topics.panel')
    assert.ok(panel, card.id + ' is open')
    const button = find(panel, 'topics.dismiss.' + card.id)
    assert.ok(button && button.title === 'Dismiss', card.id + ' has Dismiss')
    assert.equal(JSON.stringify(panel).split('"title":"Dismiss"').length - 1, 1, card.id + ' has one Dismiss')
  }
  // One tap is the whole act: the device writes its wish, keyed by the card and
  // the words it was on, for the service to keep for every pad.
  vm.call('on_action', 'topics.dismiss.lunch', null)
  const wish = f.deviceRows('SELECT topic_id, choice, ask_hash FROM snooze_wish', [])
  assert.deepEqual(wish.map(r => [r.topic_id, r.choice]), [['lunch', 'dismiss']])
  assert.ok(wish[0].ask_hash, 'the wish names the revision')
  assert.equal(find(vm.call('view'), 'topics.panel'), null, 'the card closes')
  // A warning about who approves takes a fingerprint, which its own card asks.
  const warning = 'context:stepup/key-abc'
  f.chat.exec(`UPDATE topic SET id='${warning}',action='stepup',ephemeral=1 WHERE id='${was}';
    UPDATE topic_source SET version='w'; UPDATE topic_selected SET topic_id='${warning}',at=${Date.now() + 900000000}`)
  vm.call('on_chat', { state: 'live', seq: seq++ }); f.settle(vm)
  assert.equal(find(vm.call('view'), 'topics.dismiss.' + warning), null)
  assert.ok(find(vm.call('view'), 'stepup.card.key-abc'), 'it says how it is dismissed')
  vm.close()
})

await check('a card’s car/low link asks the service for a sample low-charge card', async () => {
  // The try card carries the trial: its words hold the link, and a tap writes
  // the one row the service answers (carlow.go).
  const f = await topicFixture()
  f.chat.exec("UPDATE topic SET summary='Tap [[car/low]], then Dismiss the card it raises.' WHERE id='walk'")
  const vm = await f.start({})
  vm.call('on_action', 'topics.pick.walk', null)
  const panel = JSON.stringify(find(vm.call('view'), 'topics.panel'))
  assert.match(panel, /Try the low-charge card\]\(https:\/\/jevons\.invalid\/car\/low\)/, panel)
  vm.call('on_link', { url: 'https://jevons.invalid/car/low', hold: false })
  assert.equal(f.deviceRows('SELECT at FROM car_sample', []).length, 1)
  vm.close()
})

await check('the bar and topic card buttons are dark on a dark iPad, and only there', async () => {
  for (const platform of ['ios', 'android']) {
    const f = await topicFixture()
    const vm = await f.start({ speech: true, speech_on_device: true, speak: true, field: true }, platform)
    vm.call('on_chat', { state: 'live', seq: 2 }); f.settle(vm)
    const faces = mode => {
      vm.call('on_appearance', mode)
      const view = vm.call('view')
      return ['jevons.settings', 'topics.clear', 'voice.talk'].map(id => {
        const button = find(view, id)
        assert.ok(button, id)
        assert.equal(button.on_dark, undefined)
        return button.background
      })
    }
    const [bar, close, composer] = faces('light'), night = faces('dark')
    assert.equal(night[0] !== bar, platform === 'ios', platform + ' bar')
    assert.equal(night[1] !== close, platform === 'ios', platform + ' card')
    assert.equal(night[2], composer, 'the composer sits on a pale bar in both')
    vm.close()
  }
})

await check('a card for a file the agent reads is confirmed on its own before it is sent', async () => {
  const f = await topicFixture()
  f.chat.exec(`INSERT INTO secret_card (thread_id, item_id, thread_title, label, reason, url, delivery, fields, status, at)
    VALUES ('th', 'it', 'Overseer', 'Token', 'For the deploy script.', 'https://example.com/tokens', 'file', '[{"name":"value","label":"Token","secret":true}]', 'pending', 1)`)
  const vm = await f.start({})
  vm.call('on_chat', { state: 'live', seq: 2 }); f.settle(vm)
  assert.match(JSON.stringify(vm.call('view')), /It gave a link to example.com/)
  vm.call('on_action', 'secrets.field.th/it.1', true)
  vm.call('on_action', 'secrets.save.th/it', null)
  assert.equal(f.state.secretAnswers, undefined, 'Next asks first')
  assert.equal(find(vm.call('view'), 'secrets.field.th/it.1')?.disabled, true, 'the native editor survives the confirmation')
  assert.ok(find(vm.call('view'), 'secrets.file.th/it'), 'the confirmation says the agent will see it')
  vm.call('on_action', 'secrets.field.th/it.1', false)
  assert.equal(find(vm.call('view'), 'secrets.save.th/it')?.disabled, true, 'a screen made again has an empty field and nothing to confirm')
  vm.call('on_action', 'secrets.field.th/it.1', true)
  vm.call('on_action', 'secrets.save.th/it', null)
  vm.call('on_action', 'secrets.send_file.th/it', null)
  assert.equal(f.state.secretAnswers.length, 1, 'confirmed, it is sent')
  // A refusal is said on the card and the field stays for another try.
  vm.invoke(f.answerCbs[0], { problem: 'T3 Code did not take the answer. Try again.' }); f.settle(vm)
  const v = vm.call('view')
  assert.match(find(v, 'secrets.problem.th/it')?.text ?? '', /did not take/)
  assert.equal(find(v, 'secrets.field.th/it.1')?.disabled, false)
  vm.close()
})

await check('with a topic card up, the sheets close, the secret card sends, re-pairing opens and Escape closes the card', async () => {
  const screens = await cardUpScreens()
  const card = (vm) => find(vm.call('view'), 'topics.panel') !== null
  // Settings: Done, the swipe and the hand toggle.
  for (const closer of ['jevons.settings.done', 'jevonsSettings.dismiss']) {
    const { vm } = await screens.settings()
    assert.equal(vm.call('view').root.sheet?.id, 'jevonsSettings')
    vm.call('on_action', closer, null)
    assert.notEqual(vm.call('view').root.sheet?.id, 'jevonsSettings', closer + ' closes Settings')
    vm.close()
  }
  {
    const { f, vm } = await screens.settings()
    vm.call('on_action', 'settings.section.layout', null)
    vm.call('on_action', 'jevons.left_handed', true)
    assert.deepEqual(f.deviceRows("SELECT name, value FROM setting"), [{ name: 'left_handed', value: 'true' }], 'the hand toggle is kept')
    vm.close()
  }
  // The private secret card: its field (filled, as the host says), Save, and Decline.
  {
    const { f, vm } = await screens.secrets()
    assert.equal(find(vm.call('view'), 'secrets.field.th/it.1')?.type, 'secret_field', 'the secret card is up')
    assert.equal(find(vm.call('view'), 'secrets.save.th/it')?.disabled, true, 'Save waits for the field')
    vm.call('on_action', 'secrets.field.th/it.1', true)
    vm.call('on_action', 'secrets.save.th/it', null)
    f.settle(vm)
    assert.deepEqual(f.state.secretAnswers, [{ thread_id: 'th', item_id: 'it', fields: [{ name: 'value', field: 'secrets.field.th/it.1' }] }], 'Save hands the host the card and its field')
    vm.close()
  }
  {
    const { f, vm } = await screens.secrets()
    assert.ok(find(vm.call('view'), 'secrets.decline.th/it'))
    vm.call('on_action', 'secrets.decline.th/it', null)
    assert.deepEqual(f.state.secretAnswers, [{ thread_id: 'th', item_id: 'it', decline: true }], 'Decline declines')
    vm.close()
  }
  // Re-pairing: the service asks, the pairing sheet opens over the card.
  {
    const { vm } = await screens.pairing()
    assert.ok(find(vm.call('view'), 'pairing.code'), 'pairing_required opens the pairing sheet with a card up')
    vm.close()
  }
  // Escape (the Mac's Back command, and Android's back) closes the card itself.
  for (const back of ['jevons.back']) {
    const { vm } = await screens.chat()
    assert.ok(card(vm), 'the card is up')
    vm.call('on_action', back, null)
    assert.ok(!card(vm), back + ' closes the card')
    vm.close()
  }
})

await check('a meter panel opened above an open topic card answers its own buttons', async () => {
  const { start, settle } = await topicFixture()
  const vm = await start({ speech: true, speech_on_device: true, speak: true, field: true })
  assert.ok(find(vm.call('view'), 'topics.panel'), 'the card is up')
  const open = () => find(vm.call('view'), 'usage.dismiss') !== null
  for (const closer of ['usage.close', 'usage.dismiss']) {
    vm.call('on_action', 'usage.open', null)
    settle(vm)
    assert.ok(open(), 'the usage panel opens with the card up')
    vm.call('on_action', closer, null)
    settle(vm)
    assert.ok(!open(), closer + ' closes it')
  }
  vm.close()
})

// The owner's words, once shown, leave the transcript only as the thread's own copy of the same message
// (matched by its id) takes their place. Played as it ran on the Fold, 2026-12-17: a dictated message was
// sent; the service's page, built between T3 recording it and answering the send, left it out yet moved
// `next` past it; the Overseer then answered for two and a half minutes, and the first reply to be read
// (which the owner met opening a topic) ended the pad's showing of the message from its row.
await check('a sent message stays in the transcript when the thread skips it, and is replaced by the thread\'s own copy', async () => {
  const { start, chat, deviceRows, settle, tick, replica } = await topicFixture()
  const T0 = Date.now()
  const iso = (ms) => new Date(T0 + ms).toISOString()
  const WORDS = 'I just had another idea. Can we implement a hey Jevons activation feature?'
  const REPLY = 'Six Tarnby streams are running now.'
  const page = (messages, next) => ({ configured: true, thread_id: 'scratch', title: 'Scratch', running: true, edits: true, messages, next })
  const old = { id: 'visible', from: 'agent', text: 'Hello', position: 42, at: iso(-60000) }
  const reply = { id: 'agent-1', from: 'agent', text: REPLY, position: 80, at: iso(148000) }
  replica.set(page([old], 50))
  const vm = await start({ speech: true, speech_on_device: true, speak: true, field: true })
  const tree = () => JSON.stringify(vm.call('view'))
  const read = () => { vm.call('on_chat', { state: 'live', seq: Math.floor(Math.random() * 1e6) }); settle(vm); tick(vm) }
  const count = () => tree().split(WORDS).length - 1
  const stays = (when) => assert.equal(count(), 1, `the sent message is on the screen once ${when}`)
  vm.call('on_action', 'chat.draft', WORDS)
  settle(vm)
  vm.call('on_action', 'chat.send', null)
  settle(vm)
  const sent = deviceRows('SELECT pk, id FROM owner_message')
  assert.equal(sent.length, 1)
  stays('as soon as it is sent')
  // The service's landing comes first; T3 stamps the message a moment later.
  const t3 = `message:mcp:client%3Aabc:thread-send:jevons-pad-d-${sent[0].id}`
  chat.prepare('INSERT INTO landing (pk, owner_message, t3_message_id, landed_at) VALUES (?, ?, ?, ?)').run(sent[0].pk, sent[0].id, t3, T0)
  read()
  stays('when it lands')
  // The page that reaches the pad names next 84 and does not carry the message.
  replica.set(page([old, reply], 84))
  read()
  assert.ok(tree().includes(REPLY), 'the reply is read')
  stays('when the Overseer has replied and the page does not carry the message')
  // Later pages do carry it, at a position behind next.
  const owner = { id: 'owner-1', from: 'owner', text: WORDS, position: 51, at: iso(800), message_id: t3 }
  const dot = { id: 'dot-1', from: 'agent', text: '·', position: 83, at: iso(149000) }
  replica.set(page([old, owner, reply, dot], 84))
  read()
  stays('when a page carries it behind the cursor')
  // The page names it, so the pad takes it at once: no wait, no whole page.
  stays('once its copy is read')
  assert.ok(tree().indexOf(WORDS) < tree().indexOf(REPLY), 'in its place in the thread, before the reply it was answered by')
  for (const [step, action] of [['a topic opens', 'topics.pick.walk'], ['it is switched', 'topics.pick.lunch'], ['its card is put away', 'topics.card.dismiss'], ['it is closed', 'topics.clear']]) {
    vm.call('on_action', action, null)
    settle(vm)
    stays(`after ${step}`)
  }
  vm.close()
})

// A message that landed and that no page carries yet stays on screen. T3 takes a message sent during a turn as
// queued and lists it in the thread only when the turn ends (2026-12-19, the Fold: "Where did we get to…" was sent
// at 07:42:17 while the Overseer's turn ran, listed at 07:42:49, and hidden by a ten-second give-up in between).
// While a turn is under way it is simply sent; with none under way and still not listed after a while, it stays
// and says so. Nothing reads the whole page for it.
await check('a landed message the thread does not list stays on screen: unmarked while a turn runs, marked once idle a while', async () => {
  // The device's clock stands still but for advance(): the check below is "unmarked 8 s after it
  // landed, marked by 30 s", against a 10 s rule, and on a busy machine the real seconds this check
  // takes would otherwise be added to the 8 (cv 9289: marked early at load 270). check() puts
  // Date.now back.
  const stopped = Date.now()
  Date.now = () => stopped
  const { start, chat, deviceRows, settle, tick, advance, replica, queries } = await topicFixture()
  const T0 = Date.now()
  const iso = (ms) => new Date(T0 + ms).toISOString()
  const WORDS = 'Where did we get to with the idea?'
  const page = (messages, next, running = true) => ({ configured: true, thread_id: 'scratch', title: 'Scratch', running, edits: true, messages, next })
  const old = { id: 'visible', from: 'agent', text: 'Hello', position: 42, at: iso(-60000) }
  replica.set(page([old], 50))
  const vm = await start({ speech: true, speech_on_device: true, speak: true, field: true })
  const tree = () => JSON.stringify(vm.call('view'))
  const read = () => { vm.call('on_chat', { state: 'live', seq: Math.floor(Math.random() * 1e6) }); settle(vm); tick(vm) }
  vm.call('on_action', 'chat.draft', WORDS)
  settle(vm)
  vm.call('on_action', 'chat.send', null)
  settle(vm)
  const sent = deviceRows('SELECT pk, id FROM owner_message')
  const t3 = `x:thread-send:jevons-pad-d-${sent[0].id}`
  chat.prepare('INSERT INTO landing (pk, owner_message, t3_message_id, landed_at) VALUES (?, ?, ?, ?)').run(sent[0].pk, sent[0].id, t3, T0)
  // Queued behind the turn under way: the turn writes on, the thread does not list the message.
  const work = { id: 'agent-1', from: 'agent', text: 'Still working.', position: 80, at: iso(1000) }
  replica.set(page([old, work], 84))
  const marked = () => /not in the conversation yet/i.test(tree())
  for (let seconds = 1; seconds <= 32; seconds++) {
    advance(1)
    read()
    assert.ok(tree().includes(WORDS), `shown ${seconds} s after it landed, queued behind the turn`)
    assert.ok(!marked(), `and not marked while the turn runs (${seconds} s)`)
  }
  // The turn ends and the next one takes it: the thread's copy replaces the bubble in place.
  const copy = { id: 'owner-1', from: 'owner', text: WORDS, position: 85, at: iso(32000), message_id: t3 }
  replica.set(page([old, work, copy], 86))
  advance(1)
  read()
  assert.equal(tree().split(WORDS).length - 1, 1, 'shown once, as the thread\'s copy')
  assert.ok(!marked())

  // A second message that never reaches the thread: with no turn under way it stays, and after a while says so.
  const LOST = 'This one never shows in the thread.'
  vm.call('on_action', 'chat.draft', LOST)
  settle(vm)
  vm.call('on_action', 'chat.send', null)
  settle(vm)
  const second = deviceRows('SELECT pk, id FROM owner_message').find((r) => r.id !== sent[0].id)
  chat.prepare('INSERT INTO landing (pk, owner_message, t3_message_id, landed_at) VALUES (?, ?, ?, ?)').run(second.pk, second.id, `x:thread-send:jevons-pad-d-${second.id}`, T0 + 34000)
  replica.set(page([old, work, copy], 86, false))
  for (let seconds = 1; seconds <= 8; seconds++) { advance(1); read() }
  assert.ok(tree().includes(LOST) && !marked(), 'shown and unmarked while it may still be on its way')
  for (let seconds = 9; seconds <= 30; seconds++) { advance(1); read() }
  assert.ok(tree().includes(LOST), 'never hidden by a clock')
  assert.ok(marked(), 'marked once the idle thread has gone a while without it')
  // The page said so itself: no read of the whole conversation was needed, now or after.
  const whole = () => queries.filter(([sql, args]) => /json_each/.test(sql) && Array.isArray(args) && args[0] === -1).length
  const was = whole()
  for (let seconds = 0; seconds < 30; seconds++) { advance(1); read() }
  assert.equal(was, 0, 'marking it took no whole-page read')
  assert.equal(whole(), 0, 'and nothing reads the whole page every few seconds after')
  assert.ok(tree().includes(LOST), 'still shown')
  vm.close()
})

// The Fold as it is (19 Dec): some two hundred messages of the owner's sent over days, each landed, and a page of
// the thread's latest two dozen, the Overseer's replies among them, with a turn under way. Only what the page reaches
// back to is shown: every reply, and none of the older sends (4f1192602 showed all of those and trimmed the replies).
await check('a real-shaped conversation: hundreds of earlier sends stay history, every reply shows, turn or no turn', async () => {
  const T0 = Date.now()
  const iso = (ms) => new Date(T0 + ms).toISOString()
  const latest = []
  for (let i = 0; i < 24; i++) {
    latest.push(i % 3 === 0
      ? { id: `owner-${i}`, from: 'owner', text: `Recent question ${i}?`, position: 1000 + i, at: iso(-24000 + i * 1000), message_id: `t3-recent-${i}` }
      : { id: `reply-${i}`, from: 'agent', text: `Reply number ${i}.`, position: 1000 + i, at: iso(-24000 + i * 1000) })
  }
  for (const running of [true, false]) {
    const { start, chat, device, settle, tick, advance, replica } = await topicFixture()
    // (The rows are read once a conversation is first shown: start on another, write them, then show this one.)
    replica.set({ configured: true, thread_id: 'before', title: 'Before', running: false, edits: true, messages: [], next: 0 })
    const vm = await start({ speech: true, speech_on_device: true, speak: true, field: true })
    settle(vm)
    {
      device.exec('BEGIN')
      for (let i = 0; i < 200; i++) {
        const written = T0 - 86400000 * 2 + i * 600000
        device.prepare('INSERT INTO owner_message (pk, id, thread_id, text, written_at) VALUES (?, ?, ?, ?, ?)').run(5000 + i, `old-${i}`, 'scratch', `Old send ${i}.`, written)
        chat.prepare('INSERT INTO landing (pk, owner_message, t3_message_id, landed_at) VALUES (?, ?, ?, ?)').run(5000 + i, `old-${i}`, `t3-old-${i}`, written + 500)
      }
      device.exec('COMMIT')
    }
    replica.set({ configured: true, thread_id: 'scratch', title: 'Scratch', running, edits: true, messages: latest, next: 1024 })
    for (let seconds = 0; seconds < 15; seconds++) {
      advance(1)
      vm.call('on_chat', { state: 'live', seq: seconds })
      settle(vm)
      tick(vm)
    }
    const tree = JSON.stringify(vm.call('view'))
    for (const m of latest) assert.ok(tree.includes(m.text), `${m.text} shows (${running ? 'a turn under way' : 'idle'})`)
    assert.ok(!/Old send \d+\./.test(tree), `no earlier send comes back as a bubble (${running ? 'a turn under way' : 'idle'})`)
    assert.ok(!/not in the conversation yet/i.test(tree))
    vm.close()
  }
})

// 19 Dec, the Fold: a message sent while the Overseer was in a long turn left the screen after 30 s (T3 lists a
// message queued behind a turn only when the turn ends, and a timer had given it up). It is the owner's row and
// the service's landing that show it, for as long as the thread holds no copy: never a clock.
await check('a message sent during a long turn stays on screen until its copy is in the thread, however long that takes', async () => {
  const { start, chat, device, settle, tick, advance, replica } = await topicFixture()
  const T0 = Date.now()
  const WORDS = 'Queued behind the turn.'
  const page = (running, messages) => ({ configured: true, thread_id: 'scratch', title: 'Scratch', running, edits: true, idle_since: running ? 0 : T0 + 600000, messages })
  const working = { id: 'reply-1', from: 'agent', text: 'Working on it.', position: 60, at: new Date(T0 - 5000).toISOString(), live: true }
  replica.set(page(true, [{ id: 'visible', from: 'agent', text: 'Hello', position: 42, at: new Date(T0 - 60000).toISOString() }, working]))
  const vm = await start({ speech: true, speech_on_device: true, speak: true, field: true })
  const tree = () => JSON.stringify(vm.call('view'))
  const told = () => { vm.call('on_chat', { state: 'live', seq: Math.floor(Math.random() * 1e6) }); settle(vm); tick(vm) }
  // The owner writes and sends it; the service lands it in T3, which queues it behind the turn.
  vm.call('on_action', 'chat.draft', WORDS)
  vm.call('on_action', 'chat.send', null)
  settle(vm)
  const sent = device.prepare('SELECT pk, id FROM owner_message WHERE text = ?').get(WORDS)
  assert.ok(sent, 'the send is a row of the device')
  assert.ok(tree().includes(WORDS), 'shown while it is on its way')
  chat.prepare('INSERT INTO landing (pk, owner_message, t3_message_id, landed_at) VALUES (?, ?, ?, ?)').run(sent.pk, sent.id, 't3-queued-1', Date.now())
  told()
  assert.ok(tree().includes(WORDS), 'shown once it has landed')
  // Ten minutes of the turn, the reply growing: it is there at every look, and nothing says it is missing.
  for (let minute = 1; minute <= 10; minute++) {
    advance(60)
    working.text += ` Minute ${minute}.`
    replica.set(page(true, [working]))
    told()
    assert.ok(tree().includes(WORDS), `still shown ${minute} min into the turn`)
    assert.equal(tree().split(WORDS).length - 1, 1, 'once')
    assert.ok(!/not in the conversation yet/i.test(tree()), 'a turn under way is reason enough for the thread not to list it')
  }
  // The turn ends and T3 lists it: the same message, once, in its place in the thread.
  working.live = false
  replica.set(page(false, [working, { id: 'owner-q', from: 'owner', text: WORDS, position: 61, at: new Date().toISOString(), message_id: 't3-queued-1' }]))
  told()
  assert.equal(tree().split(WORDS).length - 1, 1, 'its copy takes its place: one bubble')
  assert.ok(!/not in the conversation yet/i.test(tree()))
  vm.close()
})

// The other device: it has no row of the message, so only the thread can tell it. A receipt journaled long after
// (the service retries for two minutes) puts the message before a reply the pad already shows: the transcript is
// the rows in the thread's order, so it is shown in its place.
await check('a message that reaches the thread late, before what is already shown, is shown on a device that did not send it', async () => {
  const { start, settle, tick, advance, replica, queries } = await topicFixture()
  const T0 = Date.now()
  const iso = (ms) => new Date(T0 + ms).toISOString()
  const WORDS = 'Sent from the other pad.'
  const page = (messages, next) => ({ configured: true, thread_id: 'scratch', title: 'Scratch', running: false, edits: true, messages, next })
  const old = { id: 'visible', from: 'agent', text: 'Hello', position: 42, at: iso(-60000) }
  const reply = { id: 'agent-1', from: 'agent', text: 'Replying.', position: 80, at: iso(1000) }
  replica.set(page([old], 50))
  const vm = await start({ speech: true, speech_on_device: true, speak: true, field: true })
  const tree = () => JSON.stringify(vm.call('view'))
  const read = () => { vm.call('on_chat', { state: 'live', seq: Math.floor(Math.random() * 1e6) }); settle(vm); tick(vm) }
  replica.set(page([old, reply], 84))
  read()
  assert.ok(tree().includes('Replying.'))
  assert.ok(!tree().includes(WORDS))
  advance(170)
  replica.set(page([old, { id: 'owner-9', from: 'owner', text: WORDS, position: 51, at: iso(800), message_id: 'x:thread-send:jevons-pad-other-p9' }, reply], 84))
  read()
  assert.ok(tree().includes(WORDS), 'the message that came late is shown')
  assert.equal(tree().split(WORDS).length - 1, 1, 'once')
  assert.ok(tree().indexOf(WORDS) < tree().indexOf('Replying.'), 'in its place in the thread')
  // An edit of it is an item of the owner's too, and is applied once: it leaves no message of its own.
  const edit = { id: 'edit-9', from: 'edit', text: 'Edited words.', edits: 'x:thread-send:jevons-pad-other-p9', position: 52, at: iso(900), message_id: 'x:thread-send:jevons-pad-other-e9' }
  replica.set(page([old, { id: 'owner-9', from: 'owner', text: WORDS, position: 51, at: iso(800), message_id: 'x:thread-send:jevons-pad-other-p9' }, edit, reply], 84))
  read()
  // (No message is read again while nothing of the thread has changed.)
  const back = () => queries.filter(([sql]) => /FROM message\b/.test(sql)).length
  const once = back()
  for (let i = 0; i < 5; i++) read()
  assert.equal(back(), once, 'a message taken is not asked for again')
  assert.equal(tree().split(WORDS).length - 1, 0, 'the edit changed its words')
  assert.equal(tree().split('Edited words.').length - 1, 1, 'once')
  vm.close()
})

await check('unpairing gives back an inverter network and the passphrase with it', async () => {
  const state = { requests: [], prefs: {}, logs: [], paired: true }
  const base = makeHost(state)
  let leaves = 0
  const host = (name, args) => {
    if (name === 'wifi_leave') { leaves++; return null }
    if (name === 'wifi_network' || name === 'wifi_module') return null
    return base(name, args)
  }
  const vm = await createVM({ hostNames: [...HostNames, 'wifi_leave', 'wifi_network', 'wifi_module', 'pad_state'], host })
  vm.load(shipped, 'jevons')
  vm.call('init', { pad_id: 'lab', platform: 'android', capabilities: { local_wifi: true, wifi_module_key: true } })
  vm.call('on_action', 'inverterwifi.open')
  const before = leaves
  vm.call('on_action', 'pairing.unpair')
  assert.equal(leaves, before + 1)
  vm.close()
})

// The owner, 2026-12-22: "start with a fairly restricted set of commands and expand it over time":
// "Show topic voice commands" or "Show voice commands topic", but not "voice commands" on its own,
// "because then we have to open it up to ... an open-ended set of possible phrases that don't
// conform to a well defined template". Said after "Hey Jevons" (ears.luau) or as the whole of a
// dictation (turn.luau), a whole utterance that fits a template (voicecmd.luau's TEMPLATES) is a
// command; each stays in the conversation with a short reply. Anything else, or typed, is a message.
await check('voice commands: templates only, each answered in the conversation', async () => {
  const state = { requests: [], prefs: {}, logs: [], paired: true, opens: [] }
  const base = makeHost(state)
  const topics = [
    { id: 'hf', title: 'HF ticks', state: 'in_progress', summary: 'Ticks are being tuned.' },
    { id: 'maze', title: 'GameB lighting', badge: 'Maze', state: 'in_progress', summary: 'Lights.' },
    { id: 'game', title: 'Game revenue', state: 'in_progress', summary: 'Numbers.' },
    { id: 'voice', title: 'Voice commands', state: 'in_progress', summary: 'What can be said.' },
    { id: 'ship', title: 'Jevons 0.9', state: 'waiting_on_owner', summary: 'Ready.', ask: 'Release v0.9 now?',
      options: [{ label: 'Yes', send: 'Yes, release it.' }, { label: 'Later', send: 'Not yet.' }] },
  ]
  const later = []
  const host = (name, args) => {
    if (name === 'after' && !args[0]) { later.push(args[1]); return later.length }
    if (name === 'event') { (state.events ??= []).push(args[1]); return null }
    if (name !== 'chat_query') return base(name, args)
    if (CONVERSATION.test(String(args[0])) || /command_note/.test(String(args[0]))) return base(name, args)
    return topicReplica(args[0], topics) ?? []
  }
  const vm = await createVM({ hostNames: [...HostNames, 'chat_query', 'listen'], host, variant: 'wasm' })
  vm.load(closure('jevons'), 'jevons')
  vm.call('init', { pad_id: 'test', platform: 'android', capabilities: { chat_replica: true, speech: true, speech_on_device: true, speak: true } })
  vm.call('on_status', { state: 'connected' })
  vm.invoke(state.requests.find(r => r[1] === '/v1/thread')[3], true, { configured: true, thread_id: 'scratch', messages: [
    { id: 'm1', from: 'agent', position: 40, text: 'Earlier reply', at: '2026-12-22T07:00:00.000Z', run: 'r1', message_id: 'm1' }], next: -1 }, 200)
  vm.call('on_chat', { state: 'live', seq: 2 })
  const settle = () => { for (let i = 0; later.length && i < 24; i++) vm.invoke(later.shift()) }
  const say = (words) => { vm.call('view'); vm.call('on_phrase', { id: 'wake', rest: words, said: 'hey jevons ' + words }); settle(); return vm.call('view') }
  const notes = () => vm.call('view') && base('device_query', ['SELECT said, reply FROM command_note ORDER BY position', []])
  const lastReply = () => { const n = notes(); return n.length ? n[n.length - 1].reply : null }
  const open = () => { const panel = find(vm.call('view'), 'topics.panel'); return panel ? topics.find(t => everyText(panel).includes(t.title))?.id : undefined }
  // Words that are no command leave no note: they went to the turn as a message.
  // (They are sent to the agent, which has the pad read the thread again: checked at the end.)
  const messages = []
  const message = (words) => { messages.push(words) }

  // Repeat, and read this: the newest reply is owed aloud again, said as any reply is (masked, by the daemon). First, while the thread still has it.
  say('Repeat')
  assert.equal(lastReply(), 'Saying it again.')
  const owedAgain = () => state.events.filter((e) => /reply owed again: the owner asked to hear it again/.test(String(e))).length
  assert.equal(owedAgain(), 1, 'owed aloud again')
  say('stop')
  assert.equal(lastReply(), 'Stopped.')
  assert.deepEqual(base('device_query', ["SELECT state FROM reply_voice WHERE message_id = 'm1'", []]), [{ state: 'skipped' }], 'what was owed aloud is let go')
  say('Read this')
  assert.equal(lastReply(), 'Saying it again.')
  say('stop')
  say('stop')
  assert.equal(lastReply(), 'Nothing is being said.')
  // The owner's own examples, in both templates, with either verb.
  say('Show topic voice commands')
  assert.equal(lastReply(), 'Opened Voice commands.')
  assert.equal(open(), 'voice')
  assert.equal(notes().at(-1).said, 'Show topic voice commands', 'the words stay as said')
  say('Show voice commands topic.')
  assert.equal(lastReply(), 'Voice commands is open.')
  say('Open topic HF ticks.')
  assert.equal(lastReply(), 'Opened HF ticks.')
  assert.equal(open(), 'hf', 'its card is open')
  // Case, punctuation and filler do not matter; a topic is its badge or its title.
  say('um, show the Game-Revenue topic please')
  assert.equal(lastReply(), 'Opened Game revenue.')
  assert.equal(open(), 'game')
  say('Show topic maze')
  assert.equal(lastReply(), 'Opened GameB lighting.')
  say('Show topic gameb lighting')
  assert.equal(lastReply(), 'GameB lighting is open.')
  assert.equal(open(), 'maze')
  // Undo takes back the last thing voice did.
  say('Show topic Game revenue')
  say('Undo')
  assert.equal(lastReply(), 'Undid “Opened Game revenue”.')
  assert.equal(open(), 'maze')
  // A name that is not on the list is answered, not sent to the agent; so is a bare name.
  say('Show topic the pod bay doors')
  assert.match(lastReply(), /^There is no topic called “the pod bay doors”\./)
  message('voice commands')
  message('HF ticks')
  message('Open HF ticks')
  message('Show topic')
  // Fitting a template but naming nothing is answered, once it is short enough to be a name.
  say('Show me the voice commands topic')
  assert.match(lastReply(), /^There is no topic called “me the voice commands”\./)
  message('Show the topic that I asked the agent about yesterday')
  message('Press release notes for the weekly summary to Sam before tomorrow')

  // Next and previous walk the topics in the bar's order as it stood when the walk began (the
  // bar itself puts the one just opened first).
  say('Show topic HF ticks')
  const seen = [open()]
  for (let i = 0; i < topics.length; i++) {
    say('Next')
    if (lastReply() === 'That is the last topic.') break
    assert.match(lastReply(), /^Opened /)
    assert.ok(!seen.includes(open()), 'next goes on to a topic not yet seen: ' + seen.join(',') + ' then ' + open())
    seen.push(open())
  }
  assert.equal(lastReply(), 'That is the last topic.')
  for (let i = seen.length - 2; i >= 0; i--) {
    say('Previous')
    assert.equal(open(), seen[i])
  }
  // The old synonyms are gone: only the declared words are commands.
  message('previous topic')
  message('go back')
  // Close puts the card away and says which.
  say('Close.')
  assert.equal(lastReply(), 'Closed HF ticks.')
  assert.equal(open(), undefined)
  say('close')
  assert.equal(lastReply(), 'Nothing to close.')
  // "What can I say?" lists the templates, then the topics and the buttons on the screen.
  say('What can I say?')
  assert.match(lastReply(), /^Say “Show topic …”, “Press …” or just close, back, next, previous, undo, car mode, stop, repeat, read this, expand topic bar, collapse topic bar, what can I say\./)
  assert.match(lastReply(), /Topics here: .*HF ticks.*Game revenue/)
  assert.match(lastReply(), /Buttons here: /)
  assert.doesNotMatch(lastReply(), /hold for|Hold to/, 'each button is its first clause')
  assert.doesNotMatch(lastReply().replace(/^.*Topics here: /, ''), /[^.]…/, 'no transient labels')
  // "What's here?" has the cards that are for the car said (car.luau); none is, on this board.
  for (const words of ["What's here?", 'What is here', "What's to check here?", 'What is to check', 'Car checks']) {
    say(words)
    assert.equal(lastReply(), 'Nothing is waiting for the car.', words)
  }
  // Typed, a template is a message, never obeyed.
  const count = notes().length
  vm.call('on_action', 'chat.draft', 'Show topic HF ticks')
  vm.call('on_action', 'chat.send', null)
  settle()
  assert.equal(notes().length, count, 'typed words are a message')
  assert.equal(open(), undefined)
  // Dictated, the whole of what was said is the command: the tap that ends it runs it.
  const dictate = (text) => {
    vm.call('on_action', 'voice.talk', null); settle()
    vm.call('on_speech', { started: true }); settle()
    vm.call('on_speech', { text, final: false }); settle()
    vm.call('on_action', 'voice.talk', null); settle()
    vm.call('on_speech', { text: '', final: true }); settle()
    vm.call('view'); settle()
  }
  dictate('Show topic Game revenue')
  assert.equal(lastReply(), 'Opened Game revenue.', JSON.stringify(notes()))
  assert.equal(open(), 'game')
  // (Hands-free keeps "Hey Jevons" in what it hears.)
  dictate('Hey Jevons. Show topic HF ticks')
  assert.equal(lastReply(), 'Opened HF ticks.')
  dictate('Show topic Game revenue')
  // The topic bar, by the general command, whatever its chevron says.
  dictate('Expand the topic bar')
  assert.equal(lastReply(), 'All the topics are showing.', 'topics fit on one row')
  state.width = 330
  vm.call('view')
  dictate('Expand the topic bar')
  assert.equal(lastReply(), 'Expanded the topic bar.')
  dictate('collapse topic bar')
  assert.equal(lastReply(), 'Collapsed the topic bar.')
  dictate('collapse topic bar')
  assert.equal(lastReply(), 'The topic bar is already collapsed.')
  // Press a button by its name; a bare name is not enough, and a button that deletes, releases,
  // spends or approves needs a tap.
  // (A message the owner sent that says "Settings" is not a second Settings button.)
  vm.call('on_action', 'chat.draft', 'Settings')
  vm.call('on_action', 'chat.send', null)
  settle()
  assert.ok(everyText(vm.call('view')).includes('Settings'))
  say('Press Settings')
  assert.equal(lastReply(), 'Pressed “Settings”.')
  message('Connections')
  say('Press Connections')
  assert.equal(lastReply(), 'Pressed “Connections”.')
  assert.ok(find(vm.call('view'), 'pairing.unpair'), 'the settings section the owner named is open')
  say('Tap the Unpair button')
  assert.equal(lastReply(), '“Unpair” deletes, so it needs a tap.')
  assert.ok(find(vm.call('view'), 'pairing.unpair'), 'not pressed')
  say('Press the pod bay doors')
  assert.match(lastReply(), /^There is no button called “the pod bay doors” on the screen\./)
  say('back')
  assert.equal(lastReply(), 'Back in settings.')
  say('close')
  assert.equal(lastReply(), 'Closed settings.')
  assert.ok(!find(vm.call('view'), 'pairing.unpair'), 'settings closed')
  // A topic is shown, not pressed.
  say('Press HF ticks')
  assert.equal(lastReply(), '“HF ticks” is a topic. Say “Show topic HF ticks”.')
  assert.equal(open(), 'game', 'not opened')
  // An answer is as dangerous as its question: any answer to a release needs a tap.
  say('Show topic Jevons 0.9')
  assert.equal(open(), 'ship')
  say('what can I say')
  assert.match(lastReply(), /Topics here: .*Jevons 0\.9/, 'a name with a full stop in it is said whole')
  assert.doesNotMatch(lastReply(), /Later|Yes/, 'answers that need a tap are not offered')
  say('Press Yes')
  assert.equal(lastReply(), '“Yes” releases, so it needs a tap.')
  assert.ok(!base('device_query', ['SELECT text FROM owner_message', []]).some(r => /release it/.test(r.text)), 'no answer was sent')
  // Whatever fits no template is a message: sent to the agent, never pressed, never answered.
  message('close the loop on HF ticks before lunch and tell me how it went')
  message('Open the pod bay doors')
  for (const words of messages) {
    const count = notes().length
    say(words)
    assert.equal(notes().length, count, `“${words}” is a message, not a command`)
  }
  assert.ok(!find(vm.call('view'), 'pairing.unpair'), 'a bare name presses nothing')
  // Dictated, a bare name is a message too: nothing opens, and no note answers it.
  say('Close')
  assert.equal(open(), undefined)
  const notesBefore = notes().length
  dictate('Game revenue')
  assert.equal(notes().length, notesBefore, 'a bare name dictated is a message')
  assert.equal(open(), undefined, 'and it opened nothing')
  vm.close()
})

// Two topics that answer to one name: the reply asks which, naming the full titles.
await check('voice commands: a name two topics answer to asks which, and a chip’s transient words are never listed', async () => {
  const { start, chat, deviceRows } = await topicFixture()
  chat.exec(`INSERT INTO topic(pk,id,ord,badge,title,state,summary,ask,ask_hash,options,detail,answered_hash,snoozed_until,icon,links,asks,thread,repo,push_key,needs,fallback,secret,purpose,ephemeral,action)
    VALUES(3,'context:location/park',3,'Location','Live location','in_progress','','','park','','','',0,'','','','','','','','','','work',1,'location:park'),
          (4,'lunch2',4,'Lunch','Lunch with Sam','in_progress','','','l2','[]','','',0,'','{}','[]','','','','','null','null','',0,'')`)
  const now = Date.now()
  chat.prepare("INSERT INTO location_sharing(share_id,device_id,recipient,started_at,until) VALUES('park','fold','Sam',?,?)").run(now, now + 605000)
  const vm = await start({ speech: true, speech_on_device: true, speak: true })
  const say = (words) => { vm.call('view'); vm.call('on_phrase', { id: 'wake', rest: words, said: 'hey jevons ' + words }); settle(); return vm.call('view') }
  const settle = () => {}
  const reply = () => deviceRows('SELECT reply FROM command_note ORDER BY position').at(-1)?.reply
  // The chip says "Live location, 11m"; what can be said is the topic's badge.
  assert.match(find(vm.call('view'), 'topics.pick.context:location/park').label, /11m/)
  say('What can I say?')
  assert.match(reply(), /Topics here: .*Location/)
  assert.doesNotMatch(reply(), /11m|Live location,/, 'the countdown is the chip’s, not its name')
  // "Lunch" is one topic's title and another's badge.
  say('Show topic lunch')
  assert.match(reply(), /^Which topic\? 2 are called “lunch”: “Lunch” or “Lunch with Sam”\. Say the full title\./)
  say('Settings')
  say('Press Settings')
  assert.equal(reply(), 'Pressed “Settings”.')
  say('Show topic lunch with sam')
  assert.equal(reply(), 'Opened Lunch with Sam.')
  vm.close()
})

if (failures) {
  console.log(`${failures} failed`)
  process.exit(1)
}
