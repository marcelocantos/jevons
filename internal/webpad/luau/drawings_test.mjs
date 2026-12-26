// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// A topic's drawings, and the way back from one (drawings.luau, inbound.luau;
// docs/design/topic-drawings.md). The owner, 2026-12-25: "be able to point me across so that I can
// fiddle with the drawings ... and then come back and talk to you about it." The whole app runs
// here, with the service's rows in SQLite: a topic with a drawing has Otherapp's mark in the corner
// of its card, which opens Otherapp at that document and nothing else; a reply can link to it; an agent cannot
// throw the owner into another app; and jevons://topic/<id> from another app opens that topic's
// card, at once or as soon as the topics are read, and never throws a switch.

import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'
import { conversationReplica, deviceFacts } from './replica.mjs'

const dir = new URL('../../padmod/bundle/', import.meta.url)
const bundle = Object.fromEntries(readdirSync(dir).filter((f) => f.endsWith('.luau'))
  .map((f) => [f.slice(0, -5), readFileSync(new URL(f, dir), 'utf8')]))
bundle.exchange = 'return { request = host.request, flush = function() end }'

const ddl = readFileSync(new URL('../../service/chat.sql', import.meta.url), 'utf8')
const table = (name) => ddl.match(new RegExp(`CREATE TABLE ${name} \\([\\s\\S]*?\\);\\n`))[0]
const TABLES = ['topic_identity', 'topic', 'topic_source', 'topic_selected', 'topic_choice', 'terminal_block', 'specialist_thread', 'remembered', 'open_request', 'command_note_shared',
  'machine_status', 'machine_metric', 'machine_workload', 'machine_incident', 'machine_sample']

const DOC = '01M8TH6MER99M9RR0R83TAXSCV'
const DOC2 = '01M8TH6MER99M9RR0R83TAXSD0'

// A pad of its own for each check: with the drawing table or without (an older service), and with
// its topics there from the start or arriving later (a cold start).
async function pad({ withTable = true, topicsNow = true, width = 420, platform = 'android', appearance = 'light' } = {}) {
  const chat = new DatabaseSync(':memory:')
  for (const name of TABLES) chat.exec(table(name))
  if (withTable) chat.exec(table('topic_drawing'))
  const conversation = conversationReplica(undefined, { db: chat })
  let version = 0
  const topics = (list) => {
    version++
    chat.exec('DELETE FROM topic')
    list.forEach((t, i) => {
      chat.prepare('INSERT OR IGNORE INTO topic_identity (id) VALUES (?)').run(t.id)
      chat.prepare(`INSERT INTO topic (id, ord, badge, title, state, summary, ask, ask_hash, options, detail, answered_hash, snoozed_until, icon, links, asks, thread, repo, push_key, needs, fallback, secret, specialist_id, specialist_title, specialist_model)
        VALUES (?, ?, ?, ?, 'in_progress', '', '', ?, '[]', '', '', 0, '', ?, 'null', '', '', '', '', 'null', 'null', '', '', '')`)
        .run(t.id, i, t.badge ?? '', t.title, 'h-' + t.id, JSON.stringify(t.links ?? []))
    })
    chat.prepare(`INSERT INTO topic_source (pk, configured, version, error, snooze_options, focus, icons, links) VALUES (1, 1, ?, '', '[]', '', '{}', '{}')
      ON CONFLICT(pk) DO UPDATE SET version = excluded.version`).run('v' + version)
  }
  const drawings = (rows) => {
    chat.exec('DELETE FROM topic_drawing')
    rows.forEach(([topic, doc, title, ord]) => chat.prepare('INSERT INTO topic_drawing (topic, doc, title, ord) VALUES (?, ?, ?, ?)').run(topic, doc, title ?? '', ord ?? 0))
  }
  chat.prepare("INSERT INTO topic_selected (pk, topic_id, at, device_id, cleared_by, how) VALUES (1, '', 0, '', '', '')").run()
  const facts = deviceFacts(undefined)
  const callbacks = []
  const state = { prefs: {}, opened: [], now: 1000 }
  const host = (name, args) => {
    switch (name) {
      case 'chat_info': return { state: 'live', seq: 1 }
      case 'chat_query': try { return chat.prepare(args[0]).all(...(Array.isArray(args[1]) ? args[1] : [])).map((r) => ({ ...r })) } catch { return facts.host.chat_query(...args) }
      case 'now': return state.now
      case 'viewport': return { scale: 1, rotation: 0, x: 0, y: 0, width, height: 900 }
      case 'screen': return { width, height: 900, safe: { top: 24, leading: 0, bottom: 20, trailing: 0 } }
      case 'connection': return { url: 'https://example.invalid', failed: false, has_token: false, has_pad_token: true }
      case 'measure_text': return { width: String(args[0]).length * 8, height: 19 }
      case 'request_id': return 'r' + Math.random().toString(16).slice(2)
      case 'after': if (typeof args[1] !== 'undefined') callbacks.push({ delay: args[0], fn: args[1] }); return callbacks.length
      case 'pref': return state.prefs[args[0]] ?? null
      case 'set_pref': state.prefs[args[0]] = args[1]; return null
      case 'pad_state': return true
      case 'open': state.opened.push({ target: args[0], cb: args[1] }); return null
      default: return name in facts.host ? facts.host[name](...args) : null
    }
  }
  const names = ['request', 'request_id', 'refresh', 'after', 'cancel', 'invalidate', 'event', 'keyboard', 'viewport', 'pan', 'pref', 'set_pref', 'now', 'log', 'connection', 'screen', 'measure_text', 'measure', 'field', 'watch', 'open', 'can_open', 'journal', 'set_journal', 'facts', 'permission', 'haptic', 'pad_state', 'chat_info', 'chat_query', 'device_schema', 'device_exec', 'device_query', 'play_audio']
  const say = (messages) => conversation.set({ configured: true, thread_id: 'scratch', title: 'Jevons', running: false, messages })
  const LIST = [
    { id: 'ortho-pages', badge: 'Drawings', title: 'Otherapp pages for topics', links: [{ label: 'Report', url: 'https://example.com/report' }] },
    { id: 'drive-backup', badge: 'Drive backup', title: 'Off-site backup to Google Drive' },
  ]
  if (topicsNow) topics(LIST)
  if (withTable) drawings([['ortho-pages', DOC, '', 0]])
  say([{ id: 'm1', position: 1, from: 'agent', text: 'Morning.' }])
  const vm = await createVM({ hostNames: names, host, variant: 'wasm' })
  vm.load(bundle, 'jevons')
  vm.call('init', { pad_id: 'lab', platform, appearance, device_name: 'Fold', capabilities: { chat_replica: true, speech: true, speech_on_device: true, speak: true } })
  vm.call('on_status', { state: 'connected' })
  const changed = () => { vm.call('on_chat', { state: 'live' }); vm.call('view'); vm.call('view') }
  const nodes = () => {
    const out = []
    const walk = (n) => {
      if (!n || typeof n !== 'object') return
      if (!Array.isArray(n)) out.push(n)
      Object.values(n).forEach((v) => typeof v === 'object' && walk(v))
    }
    walk(vm.call('view'))
    return out
  }
  changed()
  vm.call('on_action', 'topics.clear', null)
  return {
    vm, state, changed, nodes, topics, drawings, say, LIST,
    reply: (text) => { say([{ id: 'm1', position: 1, from: 'agent', text }]); changed() },
    buttons: () => nodes().filter((n) => (n.type === 'button' || n.type === 'menu') && typeof n.id === 'string' && n.id.startsWith('drawings.open.')),
    texts: () => nodes().filter((n) => n.type === 'text' && typeof n.text === 'string').map((n) => n.text),
    toast: () => nodes().find((n) => n.id === 'toast')?.text,
    selected: () => vm.call('save').chat.topics.selected?.id,
    open: (id) => { vm.call('on_action', 'topics.pick.' + id, null); changed() },
    // The kept link's own timer (inbound.luau, TICK), apart from every other module's.
    tick: () => { const i = callbacks.findIndex((c) => c.delay === 0.4); if (i >= 0) vm.invoke(callbacks.splice(i, 1)[0].fn) },
    settle: (seconds = 0) => { state.now += seconds; for (let n = 0; n < 200; n++) { const i = callbacks.findIndex((c) => c.delay === 0.4); if (i < 0) break; vm.invoke(callbacks.splice(i, 1)[0].fn) } },
    pending: () => callbacks.filter((c) => c.delay === 0.4).length,
  }
}

let failures = 0
async function check(name, fn) {
  try { await fn(); console.log(`ok    ${name}`) } catch (e) {
    failures++
    console.log(`FAIL  ${name}\n      ${e && e.stack ? e.stack.split('\n').slice(0, 6).join('\n      ') : e}`)
  }
}

await check('a topic with a drawing has one bare mark on its card, a full touch target, that opens Otherapp at that document', async () => {
  const p = await pad()
  assert.deepEqual(p.buttons(), [], 'a drawing button showed with no card open')
  p.open('ortho-pages')
  const [button, ...more] = p.buttons()
  assert.equal(more.length, 0)
  assert.equal(button.type, 'button')
  assert.equal(button.label, 'Open drawing')
  assert.equal(button.title, undefined, 'the mark is bare: no words')
  assert.equal(button.background, undefined, 'the mark is bare: nothing behind it')
  // Both hosts take the touch where the content is, so the content is the size of the target.
  for (const n of [button, button.content]) assert.ok(n.width >= 48 && n.height >= 48, `${n.width}x${n.height} is no target for a finger`)
  assert.equal(button.on_long_press, undefined, 'a hold on a drawing offers a menu with nothing in it')
  p.vm.call('on_action', button.id, null)
  assert.deepEqual(p.state.opened.map((o) => o.target), [`otherapp://doc/${DOC}`])
  assert.equal(p.toast(), undefined)
  // The app is not there: said, not silent.
  p.vm.invoke(p.state.opened[0].cb, { error: 'no activity' })
  assert.match(p.toast(), /Otherapp did not open/)
})

await check('a topic with no drawing, and a service from before drawings, show no button', async () => {
  const p = await pad()
  p.open('drive-backup')
  assert.deepEqual(p.buttons(), [])
  const old = await pad({ withTable: false })
  old.open('ortho-pages')
  assert.deepEqual(old.buttons(), [])
  assert.ok(old.nodes().some((n) => n.type === 'button' && n.label === 'Report'), 'the card lost its link')
})

// Where the mark is: the row or column that holds it, and what else is in that.
const beside = (p) => p.nodes().find((n) => Array.isArray(n.children) && n.children.some((c) => String(c?.id).startsWith('drawings.open.')))

await check('the mark takes no row of its own: in the top row of a wide card, under Snooze and Close on a phone', async () => {
  const wide = await pad({ width: 850 })
  wide.open('ortho-pages')
  const row = beside(wide)
  assert.equal(row.type, 'hstack')
  assert.deepEqual(row.children.map((c) => c.id).slice(-3), ['drawings.open.ortho-pages', 'topics.when.ortho-pages', 'topics.clear'])
  const phone = await pad({ width: 411 })
  phone.open('ortho-pages')
  const column = beside(phone)
  assert.equal(column.type, 'vstack')
  assert.equal(column.align, 'trailing')
  assert.deepEqual(column.children[0].children.map((c) => c.id), ['topics.when.ortho-pages', 'topics.clear'])
  // The column is in the card's top row, beside the title, not under it.
  assert.ok(phone.nodes().some((n) => n.type === 'hstack' && n.children?.some((c) => c?.children?.some?.((k) => String(k?.id).startsWith('drawings.open.')))))
})

await check('the mark is light on a dark card and dark on a light one', async () => {
  const ring = async (o) => { const p = await pad(o); p.open('ortho-pages'); return p.buttons()[0].content.ops[0].ops[1].fill }
  assert.equal(await ring({ platform: 'ios', appearance: 'dark' }), '#ECEFF4')
  // An Android card is always light.
  assert.equal(await ring({ platform: 'android', appearance: 'dark' }), '#1A1A1A')
})

await check('several drawings are one mark that lists them by title, and a row that is no document is not shown', async () => {
  const p = await pad()
  p.drawings([['ortho-pages', DOC, 'Layout', 0], ['ortho-pages', DOC2, '', 1], ['ortho-pages', 'x/../y', 'Bad', 2], ['ortho-pages', 'a b', 'Bad', 3]])
  p.open('ortho-pages')
  const [menu, ...more] = p.buttons()
  assert.equal(more.length, 0)
  assert.equal(menu.type, 'menu')
  assert.equal(menu.label, 'Open a drawing')
  assert.deepEqual(menu.options.map((o) => o.title), ['Layout', 'Drawing 2'])
  assert.ok(menu.options.every((o) => o.id === o.value), 'the hosts would send back different answers')
  p.vm.call('on_action', menu.id, menu.options[1].id)
  assert.deepEqual(p.state.opened.map((o) => o.target), [`otherapp://doc/${DOC2}`])
})

await check('a button opens what it showed, or says the drawing is gone, never another document', async () => {
  const p = await pad()
  p.open('ortho-pages')
  const id = p.buttons()[0].id
  // The record changed under the finger: the same place now holds another document.
  p.drawings([['ortho-pages', DOC2, '', 0]])
  p.vm.call('on_action', id, null)
  assert.deepEqual(p.state.opened, [], 'a tap opened a document the button never showed')
  // (the card is drawn again before the toast is read, so say only that nothing opened)
  p.vm.call('on_action', 'drawings.open.nowhere', null)
  assert.deepEqual(p.state.opened, [])
  // A list left up while the record changes opens what it said, or nothing.
  const other = await pad()
  other.drawings([['ortho-pages', DOC, 'Layout', 0], ['ortho-pages', DOC2, 'Wiring', 1]])
  other.open('ortho-pages')
  const [layout, wiring] = other.buttons()[0].options
  other.drawings([['ortho-pages', DOC2, 'Wiring', 0]])
  other.changed()
  other.vm.call('on_action', other.buttons()[0].id, layout.id)
  assert.deepEqual(other.state.opened, [], 'a choice opened a document it did not name')
  other.vm.call('on_action', other.buttons()[0].id, wiring.id)
  assert.deepEqual(other.state.opened.map((o) => o.target), [`otherapp://doc/${DOC2}`])
})

await check('a reply links to a topic\'s drawing, by id or chip words, and the tap opens it', async () => {
  const p = await pad()
  p.reply('See [[drawing/ortho-pages|the sketch]] or [[drawing/Drawings]], not [[drawing/drive-backup|that one]].')
  const text = p.texts().find((t) => t.includes('See'))
  assert.equal(text, 'See [✏️\u00a0Drawing: Drawings](https://jevons.invalid/drawing/ortho-pages) or [✏️\u00a0Drawing: Drawings](https://jevons.invalid/drawing/ortho-pages), not that one.')
  p.vm.call('on_link', { url: 'https://jevons.invalid/drawing/ortho-pages', hold: false })
  assert.deepEqual(p.state.opened.map((o) => o.target), [`otherapp://doc/${DOC}`])
})

await check('the second of several drawings has its own address', async () => {
  const p = await pad()
  p.drawings([['ortho-pages', DOC, 'Layout', 0], ['ortho-pages', DOC2, 'Wiring', 1]])
  p.reply('Now [[drawing/ortho-pages/2]] and [[drawing/ortho-pages/3|none]].')
  assert.equal(p.texts().find((t) => t.includes('Now')), 'Now [✏️\u00a0Drawing: Drawings (Wiring)](https://jevons.invalid/drawing/ortho-pages/2) and none.')
  p.vm.call('on_link', { url: 'https://jevons.invalid/drawing/ortho-pages/2', hold: false })
  assert.deepEqual(p.state.opened.map((o) => o.target), [`otherapp://doc/${DOC2}`])
})

await check('any Otherapp document is an app link, and one the app does not take says so and opens nothing else', async () => {
  const p = await pad()
  p.reply(`See [the page](app:otherapp/doc/${DOC2}) and [nothing](app:otherapp/doc/a%2Fb).`)
  const url = /\[the page\]\(([^)]+)\)/.exec(p.texts().find((t) => t.includes('See')))?.[1]
  assert.ok(url, 'the reply has no link for the document: ' + p.texts().find((t) => t.includes('See')))
  p.vm.call('on_link', { url, hold: false })
  assert.deepEqual(p.state.opened.map((o) => o.target), [`otherapp://doc/${DOC2}`])
  p.vm.invoke(p.state.opened[0].cb, { error: 'no activity' })
  assert.equal(p.toast(), 'Otherapp did not open the link')
  assert.equal(p.state.opened.length, 1, 'a document with no place on the web opened something else')
})

await check('jevons://topic/<id> from another app opens that topic\'s card', async () => {
  const p = await pad()
  assert.equal(p.selected(), undefined)
  p.vm.call('on_open_url', 'jevons://topic/ortho-pages')
  assert.equal(p.selected(), 'ortho-pages')
  assert.equal(p.pending(), 0, 'a link that opened left a timer running')
  // Escaped, with a query, and to the card already open: the same card.
  p.vm.call('on_open_url', 'jevons://topic/drive%2Dbackup?from=otherapp')
  assert.equal(p.selected(), 'drive-backup')
  p.vm.call('on_open_url', 'jevons://topic/drive-backup')
  assert.equal(p.selected(), 'drive-backup')
})

await check('a link that starts the app waits for the topics, then opens the card', async () => {
  const p = await pad({ topicsNow: false })
  p.vm.call('on_open_url', 'jevons://topic/ortho-pages')
  assert.equal(p.selected(), undefined)
  p.tick()
  assert.equal(p.selected(), undefined)
  p.topics(p.LIST)
  p.changed()
  p.state.now += 1
  p.tick()
  assert.equal(p.selected(), 'ortho-pages')
  assert.equal(p.toast(), undefined)
})

await check('a link to a topic that never comes says so, once the wait is up', async () => {
  const p = await pad()
  p.vm.call('on_open_url', 'jevons://topic/long-gone')
  assert.equal(p.toast(), undefined)
  p.state.now += 10
  p.tick()
  assert.equal(p.toast(), undefined, 'the wait gave up early')
  p.state.now += 40
  p.tick()
  assert.equal(p.toast(), 'That isn’t on this pad now.')
  assert.equal(p.pending(), 0)
})

await check('a link from another app never throws a switch, opens another app, or is taken for a place', async () => {
  const p = await pad()
  const car = () => p.vm.call('save').chat?.car
  const before = JSON.stringify(car())
  for (const url of ['jevons://speaker/off', 'jevons://speaker', 'jevons://drawing/ortho-pages', 'jevons://Topic%0a/x', 'jevons://', 'jevons://nowhere/at/all']) {
    p.vm.call('on_open_url', url)
    p.settle(60)
  }
  assert.deepEqual(p.state.opened, [], 'a link from outside opened another app')
  assert.equal(JSON.stringify(car()), before)
  assert.equal(p.selected(), undefined)
  assert.equal(p.toast(), undefined, 'a link that is not a place was held as one')
})

if (failures) {
  console.log(`\n${failures} failed`)
  process.exit(1)
}
