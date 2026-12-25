// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// A card's pictures are drawn, or say why not (the service writes a row for
// each, cardimages_test.go); "loading" is said only while one may still be
// coming.
//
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
const chat = new DatabaseSync(':memory:')
for (const name of ['topic_identity', 'topic', 'topic_source', 'topic_selected', 'topic_choice', 'terminal_block']) {
  chat.exec(ddl.match(new RegExp(`CREATE TABLE ${name} \\([\\s\\S]*?\\);\\n`))[0])
}
const conversation = conversationReplica(undefined, { db: chat })

let later = 0
let version = 0
function topics(list) {
  version++
  chat.exec('DELETE FROM topic')
  list.forEach((t, i) => {
    chat.prepare('INSERT OR IGNORE INTO topic_identity (id) VALUES (?)').run(t.id)
    chat.prepare(`INSERT INTO topic (id, ord, badge, title, state, summary, ask, ask_hash, options, detail, answered_hash, snoozed_until, icon, links, asks, thread, repo, push_key, needs, fallback, secret)
      VALUES (?, ?, '', ?, 'waiting_on_owner', ?, ?, ?, ?, ?, '', 0, '', '[]', 'null', '', '', '', '', 'null', 'null')`)
      .run(t.id, i, t.title, t.summary ?? '', t.ask, 'h-' + t.id, JSON.stringify(t.options ?? []), t.detail ?? '')
  })
  chat.prepare(`INSERT INTO topic_source (pk, configured, version, error, snooze_options, focus, icons, links) VALUES (1, 1, ?, '', '[]', '', '{}', '{}')
    ON CONFLICT(pk) DO UPDATE SET version = excluded.version`).run('v' + version)
}
chat.prepare("INSERT INTO topic_selected (pk, topic_id, at, device_id, cleared_by, how) VALUES (1, '', 0, '', '', '')").run()
const facts = deviceFacts(undefined)
const requests = []
const callbacks = []
const state = { prefs: {} }
const host = (name, args) => {
  switch (name) {
    case 'chat_info': return { state: 'live', seq: 1 }
    case 'chat_query': try { return chat.prepare(args[0]).all(...(Array.isArray(args[1]) ? args[1] : [])).map((r) => ({ ...r })) } catch { return facts.host.chat_query(...args) }
    case 'now': return (Date.now() + later) / 1000
    case 'viewport': return { scale: 1, rotation: 0, x: 0, y: 0, width: 1200, height: 900 }
    case 'screen': return { width: 1200, height: 900, safe: { top: 24, leading: 0, bottom: 20, trailing: 0 } }
    case 'connection': return { url: 'https://example.invalid', failed: false, has_token: false, has_pad_token: true }
    case 'measure_text': return { width: String(args[0]).length * 8, height: 19 }
    case 'request': requests.push(args); return null
    case 'request_id': return 'r' + requests.length + Math.random().toString(16).slice(2)
    case 'after': if (typeof args[1] !== 'undefined') callbacks.push({ delay: args[0], fn: args[1] }); return 1
    case 'pref': return state.prefs[args[0]] ?? null
    case 'set_pref': state.prefs[args[0]] = args[1]; return null
    case 'pad_state': return true
    default: return name in facts.host ? facts.host[name](...args) : null
  }
}
const names = ['request', 'request_id', 'refresh', 'after', 'cancel', 'invalidate', 'event', 'keyboard', 'viewport', 'pan', 'pref', 'set_pref', 'now', 'log', 'connection', 'screen', 'measure_text', 'measure', 'field', 'watch', 'open', 'can_open', 'journal', 'set_journal', 'facts', 'permission', 'haptic', 'pad_state', 'chat_info', 'chat_query', 'device_schema', 'device_exec', 'device_query']

const say = (messages) => conversation.set({ configured: true, thread_id: 'scratch', title: 'Jevons', running: false, messages })
say([{ id: 'm1', position: 1, from: 'agent', text: 'Morning.' }])

const vm = await createVM({ hostNames: names, host, variant: 'wasm' })
vm.load(bundle, 'jevons')
vm.call('init', { pad_id: 'lab', platform: 'android', capabilities: { chat_replica: true } })
vm.call('on_status', { state: 'connected' })
const changed = () => { vm.call('on_chat', { state: 'live' }); vm.call('view'); vm.call('view') }
const view = () => vm.call('view')
const nodes = (root) => {
  const out = []
  const walk = (n) => {
    if (!n || typeof n !== 'object') return
    if (!Array.isArray(n)) out.push(n)
    Object.values(n).forEach((v) => typeof v === 'object' && walk(v))
  }
  walk(root)
  return out
}
const find = (id) => nodes(view()).find((n) => n.id === id)
const chips = () => nodes(find('topics.strip')).filter((n) => typeof n.id === 'string' && n.id.startsWith('topics.pick.')).map((n) => n.id.slice('topics.pick.'.length))
const selected = () => vm.call('save').chat.topics.selected?.id
const allIds = () => nodes(view()).map((n) => n.id).filter((id) => typeof id === 'string')

changed()

const IN = '/Users/someone/.local/share/owner-pages/try/before.png'
const ASKED = '/Users/someone/.local/share/owner-pages/try/asked.png'
const SUMMED = '/Users/someone/.local/share/owner-pages/try/summed.png'
const LISTED = '/Users/someone/.local/share/owner-pages/try/listed.png'
const CELL = '/Users/someone/.local/share/owner-pages/try/cell.png'
const QUOTED = '/Users/someone/.local/share/owner-pages/try/quoted.png'
const OUT = '/Users/someone/Documents/scan.png'
const LATE = '/Users/someone/.local/share/owner-pages/try/late.png'
const SPACED = '/Users/someone/.local/share/owner-pages/try/a (1).png'
const OUTSIDE = "outside the folders a reply's pictures are shown from"
const card = {
  id: 'try', title: 'Try the new look', summary: `In short. ![Summed](${SUMMED})`, ask: `Which one? ![Asked](${ASKED})`,
  detail: `Before:\n\n![Before](${IN})\n\n![Scan](${OUT})\n\n- after ![Listed](${LISTED})\n\n| what | picture |\n|---|---|\n| new | ![Cell](${CELL}) |\n\n> then ![Quoted](${QUOTED})\n\n![Late](${LATE})\n\n![Spaced](<${SPACED}>)`,
  options: [{ label: 'Keep', send: 'keep' }],
}
const row = (src, data, problem = '') => chat.prepare('INSERT INTO reply_image (src, hash, width, height, data, problem, at) VALUES (?, ?, 400, 300, ?, ?, 1)')
  .run(src, problem ? '' : 'h' + data, data, problem)
topics([card])
for (const [src, data] of [[IN, 'BEFORE'], [ASKED, 'ASKED'], [SUMMED, 'SUMMED'], [LISTED, 'LISTED'], [CELL, 'CELL'], [QUOTED, 'QUOTED'], [SPACED, 'SPACED']]) row(src, data)
row(OUT, '', OUTSIDE)
changed()
// The pad opens the front-most asking card by itself.

const pictures = () => nodes(view()).filter((n) => n.type === 'drawing' && n.ops?.[0]?.op === 'image')
const drawn = () => pictures().map((n) => n.ops[0].data).sort()
const said = () => nodes(view()).filter((n) => n.type === 'text' && String(n.text).startsWith('🖼 ') && String(n.text).includes(' — ')).map((n) => n.text)
assert.deepEqual(drawn(), ['ASKED', 'BEFORE', 'CELL', 'LISTED', 'QUOTED', 'SPACED', 'SUMMED'])
assert.deepEqual(said().sort(), ['🖼 Late — loading the image…', `🖼 Scan — image unavailable (${OUTSIDE})`])
const ids = nodes(view()).map((n) => n.id).filter((id) => typeof id === 'string')
assert.equal(new Set(ids).size, ids.length, 'no id is drawn twice: ' + ids.filter((id, i) => ids.indexOf(id) !== i))
assert.ok(!nodes(view()).some((n) => String(n.text).includes('![')), 'no Markdown left showing')
// The picture's caption names it; its list row does not say the name again.
assert.ok(nodes(view()).some((n) => n.text === 'after'), 'the list row keeps its words alone')
// A tap opens that picture.
for (const p of pictures()) assert.ok(p.on_tap && p.id.startsWith('rimg.'))

// (The picture opened is a sheet of its own over the chat.)
assert.ok(!JSON.stringify(view()).includes('crop.dismiss'))
vm.call('on_action', pictures().find((p) => p.ops[0].data === 'CELL').id, null)
const sheet = JSON.stringify(view())
assert.ok(sheet.includes('crop.dismiss') && sheet.includes('CELL'), 'the tapped picture is opened whole')
vm.call('on_action', 'crop.dismiss', null)
changed()
// What never comes says so, after a bounded time, without anything else changing.
const due = callbacks.filter((c) => c.delay >= 30 && c.delay <= 120)
assert.ok(due.length > 0, 'a redraw is asked for when the wait ends: ' + callbacks.map((c) => c.delay))
later = 121_000
for (const c of due) vm.invoke(c.fn)
assert.deepEqual(said().sort(), ['🖼 Late — image unavailable (it didn\'t arrive)', `🖼 Scan — image unavailable (${OUTSIDE})`])
// And it is drawn if it comes after all.
row(LATE, 'LATE')
changed()
assert.ok(drawn().includes('LATE'))

// A message's attached image whose row comes after the message was drawn:
// the message has no Markdown of its own, and was left saying "loading".
const ATTACHED = '/Users/someone/.t3/userdata/attachments/shot.png'
say([{ id: 'm9', position: 9, from: 'agent', text: 'Here it is.', images: [ATTACHED] }])
changed()
assert.ok(said().includes('🖼 Image — loading the image…'), said().join())
row(ATTACHED, 'ATTACHED')
changed()
assert.ok(drawn().includes('ATTACHED'), 'the message is drawn again: ' + said().join())
console.log('ok    a card\'s pictures are drawn or say why not')
