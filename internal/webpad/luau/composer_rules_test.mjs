// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// The composer against real rows: the device's database and the chat replica
// are SQLite, and outlive the VM, as they do on a device. The app can be
// killed, take a new bundle, pair again, or have a handler cut off at any
// host call, and the owner's words must then be in exactly one place: the
// draft, or a message that is shown (docs/sqlpipe-model.md, "Sending").
//
// JEVONS_BUNDLE_DIR runs these rules against another bundle.

import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { pathToFileURL } from 'node:url'
import { createVM } from '../app/vm.js'
import { declaredNames, under } from './policy.mjs'
import { conversationReplica } from './replica.mjs'

const dir = process.env.JEVONS_BUNDLE_DIR ? pathToFileURL(process.env.JEVONS_BUNDLE_DIR + '/') : new URL('../../padmod/bundle/', import.meta.url)
const shipped = {}
for (const f of readdirSync(dir)) {
  if (f.endsWith('.luau')) shipped[f.slice(0, -'.luau'.length)] = readFileSync(new URL(f, dir), 'utf8')
}
const WATCHDOG = 'module exceeded its execution time limit'
const NAMES = ['read_image', 'file_release', 'request', 'refresh', 'after', 'cancel', 'invalidate', 'event', 'keyboard',
  'viewport', 'pan', 'pref', 'set_pref', 'open_connection', 'now', 'log', 'pencil', 'connection',
  'retry', 'screen', 'set_daemon_token', 'clipboard', 'measure_text', 'set_pad_token',
  'keychain_get', 'keychain_set', 'keychain_delete', 'watch', 'open', 'can_open', 'journal',
  'set_journal', 'facts', 'permission', 'capture_keys', 'haptic', 'measure', 'field', 'audio',
  'stop_listening', 'stop_audio', 'stop_speaking', 'chat_info', 'request_id', 'chat_query',
  'pad_state', 'device_schema', 'device_exec', 'device_query', 'legacy_composer']

const START = 1_700_000_000
const iso = (seconds) => new Date(seconds * 1000).toISOString()

function find(node, id) {
  if (!node || typeof node !== 'object') return null
  if (node.id === id) return node
  for (const v of Object.values(node)) {
    const hit = Array.isArray(v) ? v.map((x) => find(x, id)).find(Boolean) : (typeof v === 'object' ? find(v, id) : null)
    if (hit) return hit
  }
  return null
}
function texts(node, out = []) {
  if (!node || typeof node !== 'object') return out
  if (typeof node.text === 'string') out.push(node.text)
  for (const v of Object.values(node)) if (v && typeof v === 'object') texts(v, out)
  return out
}

// What outlives the app: the device's rows, the replica, preferences.
function device({ page, paired = true, chatQuery, info = { state: 'live' }, capabilities = {} } = {}) {
  const db = new DatabaseSync(':memory:')
  const replica = conversationReplica(page)
  // A request is answered by its ack row.
  const acks = new DatabaseSync(':memory:')
  acks.exec('CREATE TABLE ack (pk INTEGER PRIMARY KEY, id TEXT UNIQUE NOT NULL, status INTEGER NOT NULL, result TEXT NOT NULL)')
  const rowsOf = (d, sql, args) => d.prepare(sql).all(...(Array.isArray(args) ? args : [])).map((r) => ({ ...r }))
  // A change in the replica is told to the running app (app.on_chat), as both hosts do after
  // every sync that changed it: the chat asks the rows on a change, never on a clock (chat.luau, refresh).
  for (const name of ['set', 'land', 'refuse', 'trouble']) {
    const write = replica[name]
    replica[name] = (...args) => { const r = write(...args); d.changed?.(); return r }
  }
  const d = {
    db, replica, acks, rowsOf, prefs: {}, paired, pending: new Map(), chatQuery, info, capabilities, clock: START, schemas: 0,
    rows: (sql, args) => rowsOf(db, sql, args),
    messages: () => rowsOf(db, 'SELECT pk, id, thread_id, text FROM owner_message ORDER BY pk'),
  }
  return d
}

// One run of the app, or of one bundle in it.
async function start(d, saved, entry) {
  const timers = []
  const app = { d, timers, fields: [], logs: [], calls: [], trap: null, wall: d.clock, tables: [] }
  const host = (name, args) => {
    app.calls.push([name, args])
    const act = () => {
      switch (name) {
        case 'now': return d.clock
        case 'viewport': return { scale: 1, rotation: 0, x: 0, y: 0, width: 900, height: 1000 }
        case 'screen': return { width: 900, height: 1000, safe: { top: 24, leading: 0, bottom: 20, trailing: 0 } }
        case 'connection': return { url: 'https://example.invalid', failed: false, has_token: false, has_pad_token: d.paired }
        case 'measure_text': return { width: 40, height: 16 }
        case 'after': timers.push({ delay: args[0], at: d.clock + args[0], fn: args[1], done: false }); return timers.length
        case 'cancel': if (timers[args[0] - 1]) timers[args[0] - 1].done = true; return null
        case 'request_id': d.ids = (d.ids ?? 0) + 1; return 'id-' + d.ids
        case 'pad_state':
          if (args[1] == null) d.pending.delete(args[0])
          else d.pending.set(args[0], args[1])
          return true
        case 'chat_info': return d.info
        case 'chat_query':
          if (d.chatQuery) return d.chatQuery(args)
          if (d.replica.owns(args[0])) return d.replica.query(args[0], args[1])
          if (String(args[0]).includes('ack')) return d.rowsOf(d.acks, args[0], args[1])
          return []
        case 'device_schema': {
          d.schemas++
          const apply = () => {
            app.tables = declaredNames(args[0])
            for (const ddl of args[0]) {
              const table = /^CREATE TABLE (\w+)/.exec(ddl)[1]
              const have = d.rows('SELECT name FROM pragma_table_info(?)', [table]).map((r) => r.name)
              if (have.length === 0) { d.db.exec(ddl); continue }
              const scratch = new DatabaseSync(':memory:')
              scratch.exec(ddl)
              for (const c of d.rowsOf(scratch, `PRAGMA table_info(${table})`)) {
                if (have.includes(c.name)) continue
                d.db.exec(`ALTER TABLE ${table} ADD COLUMN ${c.name} ${c.type}${c.notnull ? ' NOT NULL' : ''}${c.dflt_value != null ? ` DEFAULT ${c.dflt_value}` : ''}`)
              }
            }
            return true
          }
          if (args[1]) { app.declare = (why) => { const ok = why ? false : apply(); app.vm.invoke(args[1], ok, why ?? null) }; return true }
          return apply()
        }
        case 'device_exec': return under(d.db, 'w', app.tables, () => d.db.prepare(args[0]).run(...(Array.isArray(args[1]) ? args[1] : []))).changes
        case 'device_query': return under(d.db, 'r', app.tables, () => d.rows(args[0], args[1]))
        case 'pref': return d.prefs[args[0]] ?? null
        case 'legacy_composer':
          if (args[0] === 'retire') delete d.legacy
          return d.legacy ?? null
        case 'set_pref': d.prefs[args[0]] = args[1] == null ? undefined : structuredClone(args[1]); return null
        case 'set_pad_token': d.paired = args[0] != null; return true
        case 'field': app.fields.push(args); return null
        case 'log': app.logs.push(String(args[0])); return null
        default: return null
      }
    }
    return app.trap ? app.trap(name, args, act) : act()
  }
  const vm = await createVM({ hostNames: NAMES, host })
  app.vm = vm
  vm.load(entry ? { ...shipped, rows_entry: entry } : shipped, entry ? 'rows_entry' : 'jevons')
  vm.call('init', { pad_id: 'lab', platform: 'android', capabilities: { chat_replica: true, ...d.capabilities } })
  if (saved !== undefined) vm.call('restore', saved)
  vm.call('view')
  vm.call('on_status', { state: d.paired ? 'connected' : 'pairing_required' })

  app.view = () => vm.call('view')
  app.act = (id, value = null) => { vm.call('on_action', id, value); app.view() }
  // Time passes: every timer due in it fires, in order.
  app.wait = (seconds) => {
    const until = d.clock + seconds
    for (let i = 0; i < 2000; i++) {
      const due = timers.filter((t) => !t.done && t.at <= until).sort((a, b) => a.at - b.at)[0]
      if (!due) { d.clock = until; app.view(); return }
      due.done = true
      d.clock = Math.max(d.clock, due.at)
      vm.invoke(due.fn)
    }
    throw new Error('the timers never settled')
  }
  app.type = (text) => { app.act('chat.draft', text); app.wait(0) }
  app.box = () => find(app.view(), 'chat.draft')
  app.says = (text) => texts(app.view()).some((t) => t.includes(text))
  // How often the transcript shows these words as the owner's.
  app.shown = (text) => texts(find(app.view(), 'chatTranscript')).filter((t) => t === text).length
  app.focused = () => app.fields.filter((f) => f[1] && f[1].command === 'focus').length
  // The host stops a handler that has run too long, then says so.
  app.failed = () => { vm.call('on_module_failure', { handler: 'callback', message: WATCHDOG, rejected: false }); app.view() }
  let closed = false
  d.changed = () => { if (!closed) vm.call('on_chat', d.info) }
  app.kill = () => { closed = true; vm.close() }
  app.reload = async () => {
    const state = vm.call('save')
    closed = true
    vm.close()
    return start(d, state)
  }
  return app
}

// Cuts a handler off at its n-th host call: before the call is made, or
// after it. Android raises the error again at every later point of the
// handler; iOS raises it once, where a pcall can catch it. Returns how many
// host calls the handler made, and whether it was cut.
function cutAt(app, n, { after, sticky }, run) {
  let calls = 0
  let cut = false
  app.trap = (_name, _args, act) => {
    calls++
    if (cut && sticky) throw new Error(WATCHDOG)
    if (calls === n) {
      cut = true
      if (after) act()
      throw new Error(WATCHDOG)
    }
    return act()
  }
  let threw = false
  try { run() } catch { threw = true }
  app.trap = null
  if (cut) app.failed()
  return { calls, cut, threw }
}
const CUTS = [{ after: false, sticky: true }, { after: true, sticky: true }, { after: false, sticky: false }, { after: true, sticky: false }]
const describe = (n, how) => `cut ${how.after ? 'after' : 'before'} host call ${n}, ${how.sticky ? 'for good' : 'once'}`

let failures = 0
async function check(name, fn) {
  if (process.argv[2] && !name.includes(process.argv[2])) return
  try {
    await fn()
    console.log(`ok    ${name}`)
  } catch (e) {
    failures++
    console.log(`FAIL  ${name}\n      ${e && e.stack ? e.stack.split('\n').slice(0, 10).join('\n      ') : e}`)
  }
}

const thread = (id, messages = []) => ({ configured: true, thread_id: id, title: id, messages, next: messages.length })
const message = (position, text, at, extra = {}) => ({ position, id: 'i' + position, message_id: 'm' + position, from: 'agent', text, at: iso(at), ...extra })

// --- What the field says -------------------------------------------------

await check('a populated field still says why it cannot take input', async () => {
  const app = await start(device())
  app.act('chat.draft', 'kept words')
  assert.equal(app.box().disabled, true)
  assert.equal(app.box().value, 'kept words')
  assert.equal(find(app.view(), 'chat.hold').text, 'Connecting…')
  app.kill()
})

await check('Chat ended stays beside a draft', async () => {
  const d = device({ page: { configured: false, messages: [] } })
  const app = await start(d)
  const answer = (path, status, result) => {
    const hit = [...d.pending.entries()].find(([, body]) => body && String(body.path || '').startsWith(path))
    assert.ok(hit, `no pending request ${path}`)
    d.acks.prepare('INSERT INTO ack (id, status, result) VALUES (?, ?, ?)').run(hit[0].replace(/^request\//, ''), status, JSON.stringify(result))
    app.vm.call('on_chat', {})
  }
  app.wait(0)
  answer('/v1/chat/open', 200, { id: 'chat-1' })
  app.act('chat.draft', 'left unsent')
  app.vm.call('on_status', { state: 'failed' })
  app.vm.call('on_status', { state: 'connected' })
  answer('/v1/chat/messages', 404, null)
  assert.equal(app.box().value, 'left unsent')
  assert.equal(find(app.view(), 'chat.hold').text, 'Chat ended')
  app.kill()
})

await check('only the pairing-success notice is hidden while the field cannot take input', async () => {
  const app = await start(device())
  assert.equal(JSON.stringify(app.view()).includes('Paired as'), false)
  app.act('pairing.unpair')
  assert.match(JSON.stringify(app.view()), /no longer paired/)
  app.kill()
})

await check('one tap removes a picture staged on the other pad', async () => {
  const d = device({ page: thread('a') })
  const app = await start(d)
  app.wait(0)
  // The replica still shows the shared picture while the discard is in flight.
  d.chatQuery = ([sql, args]) => sql.includes('FROM picture') ? [{ hash: 'ab'.repeat(32) }]
    : d.replica.owns(sql) ? d.replica.query(sql, args) : []
  assert.ok(find(app.view(), 'chat.unstage.1'))
  app.act('chat.unstage.1')
  assert.ok(!find(app.view(), 'chat.unstage.1'), 'the image returned after Remove')
  app.type('only words')
  app.act('chat.send')
  assert.deepEqual(d.rows('SELECT pictures FROM owner_message'), [{ pictures: '' }])
  app.kill()
})

await check('a shared picture goes with one draft even while its row is stale', async () => {
  const d = device({ page: thread('a') })
  const app = await start(d)
  app.wait(0)
  const hash = 'ab'.repeat(32)
  let shared = [{ hash }]
  d.chatQuery = ([sql, args]) => sql.includes('FROM picture') ? shared
    : d.replica.owns(sql) ? d.replica.query(sql, args) : []
  app.type('picture')
  app.act('chat.send')
  app.type('only words')
  app.act('chat.send')
  assert.deepEqual(d.rows('SELECT pictures FROM owner_message ORDER BY pk'), [{ pictures: hash }, { pictures: '' }])
  shared = []
  app.wait(1)
  shared = [{ hash }]
  app.type('the same picture again')
  app.act('chat.send')
  assert.equal(d.rows('SELECT pictures FROM owner_message ORDER BY pk DESC LIMIT 1')[0].pictures, hash)
  app.kill()
})

await check('pending, refused, resent and landed picture messages show their pictures', async () => {
  const d = device({ page: thread('a') })
  let app = await start(d)
  app.wait(0)
  app.kill()
  const pictures = ['ab'.repeat(32), 'cd'.repeat(32)].join('\n')
  d.db.prepare("INSERT INTO owner_message (id, thread_id, text, written_at, pictures) VALUES ('img', 'a', '', ?, ?)").run(START * 1000, pictures)
  app = await start(d)
  app.wait(0)
  // The owner, 2026-12-18: "Did the image send? I can't see it on the message."
  const shown = () => {
    const urls = JSON.stringify(app.view()).match(/handle=[0-9a-f]{64}/g) || []
    return ['ab'.repeat(32), 'cd'.repeat(32)].every((h) => urls.includes('handle=' + h))
  }
  assert.ok(shown(), 'pending')
  d.replica.refuse(1, 'img', 'Check the conversation.')
  app.vm.call('on_chat', {})
  app.wait(2)
  assert.ok(app.says('Not sent: Check the conversation.'))
  assert.ok(shown(), 'refused')
  assert.ok(app.says('Send again'))
  app.act('chat.retry.img')
  assert.deepEqual(d.rows("SELECT pictures FROM owner_message WHERE resends = 'img'"), [{ pictures }])
  assert.ok(shown(), 'sent again')
  app.kill()
  // Landed: the thread's copy takes the bubble's place, and names its pictures.
  const other = device({ page: thread('a', [message(1, '', START, { from: 'owner', message_id: 'm-img', pictures: pictures.split('\n') })]) })
  app = await start(other)
  app.wait(0)
  assert.ok(shown(), 'on the thread\'s copy, on a device that did not send it')
  app.kill()
})

// --- Cropping (crop.luau) ------------------------------------------------

const PIC = 'ab'.repeat(32)
const WIDE = { hash: PIC, mime: 'image/jpeg', width: 4000, height: 3000, crop: '' }
// A pad with the service's picture rows, and what it asked of the service.
function pictured(rows, page = thread('a')) {
  const d = device({ page, capabilities: { drawing_images: true } })
  d.pictures = rows
  d.chatQuery = ([sql, args]) => sql.includes('FROM picture')
    ? d.pictures.filter((r) => sql.includes('hash = ?') ? r.hash === args[0] : !r.sent)
    : d.replica.owns(sql) ? d.replica.query(sql, args) : sql.includes('ack') ? d.rowsOf(d.acks, sql, args) : []
  d.asked = () => [...d.pending.values()].map((r) => [r.path, r.body])
  return d
}
const kept = (d) => d.rows("SELECT attachments FROM thread_draft WHERE thread_id = 'a'")[0]?.attachments ?? ''
const sheetOf = (app) => app.view().root.sheet
// The canvas and where the crop lies on it, in points: read off what is drawn.
function canvas(app) {
  const n = find(app.view(), 'crop.canvas')
  const size = n.ops.filter((o) => o.op === 'text').at(-1).text
  return { n, w: n.width, h: n.height, size, box: n.ops.filter((o) => o.op === 'rect' && o.stroke === '#FFFFFF').at(-1) }
}
const at = (c, x, y) => ({ x: x / c.w, y: y / c.h })
function slide(app, from, to) {
  const c = canvas(app)
  app.act('crop.canvas', { ...at(c, ...from), phase: 'began' })
  app.act('crop.canvas', { ...at(c, (from[0] + to[0]) / 2, (from[1] + to[1]) / 2), phase: 'moved' })
  app.act('crop.canvas', { ...at(c, ...to), phase: 'moved' })
  app.act('crop.canvas', { ...at(c, ...to), phase: 'ended' })
}

await check('the draft takes images from a keyboard or a paste, but never offers its GIF search', async () => {
  const app = await start(pictured([]))
  app.wait(0)
  const accepts = find(app.view(), 'chat.draft').accepts
  assert.ok(Array.isArray(accepts) && accepts.length > 0, 'the draft still takes pasted and offered images')
  assert.ok(accepts.includes('image/png') && accepts.includes('image/jpeg'))
  for (const type of accepts) {
    assert.ok(type.startsWith('image/') && !type.includes('*') && type !== 'image/gif',
      `a keyboard that is told "${type}" would offer GIFs`)
  }
})

await check('a tap on an attached picture crops it, and the message names the crop', async () => {
  const d = pictured([WIDE])
  const app = await start(d)
  app.wait(0)
  assert.equal(find(app.view(), 'chat.staged.1').on_tap, true)
  app.act('chat.staged.1')
  assert.equal(sheetOf(app).id, 'crop')
  let c = canvas(app)
  assert.equal(c.size, '4000 × 3000')
  // The picture's own corner is clear of the strip where Android's back begins.
  assert.ok(c.box.x >= 40 && c.box.x + c.box.w <= c.w - 40)
  const k = c.box.w / 4000
  slide(app, [c.box.x, c.box.y], [c.box.x + 1000 * k, c.box.y + 600 * k])
  assert.equal(canvas(app).size, '3000 × 2400 of 4000 × 3000')
  assert.equal(kept(d), `${PIC}~1000,600,3000,2400`, 'a crop being made is in the draft')
  // The box, moved by its middle, past the picture's edge: it stops there whole.
  c = canvas(app)
  const mid = [c.box.x + c.box.w / 2, c.box.y + c.box.h / 2]
  slide(app, mid, [mid[0] - 500 * k, mid[1] - 5000 * k])
  assert.equal(kept(d), `${PIC}~500,0,3000,2400`)
  // An edge moves alone.
  c = canvas(app)
  slide(app, [c.box.x + c.box.w, c.box.y + c.box.h / 2], [c.box.x + c.box.w - 1500 * k, c.box.y + 7])
  assert.equal(kept(d), `${PIC}~500,0,1500,2400`)
  app.act('crop.done')
  assert.notEqual(sheetOf(app).id, 'crop')
  assert.equal(kept(d), `${PIC}#500,0,1500,2400`)
  assert.deepEqual(d.asked().at(-1), ['/v1/thread/attachment/crop', { handle: PIC, crop: '500,0,1500,2400' }])
  assert.match(JSON.stringify(find(app.view(), 'chat.staged.1').ops), /crop=500,0,1500,2400/)
  assert.equal(JSON.stringify(app.view()).match(/"chat\.staged\.\d+"/g).length, 1, 'one tile: the shared picture is the same one')
  app.type('this part')
  app.act('chat.send')
  assert.deepEqual(d.rows('SELECT pictures FROM owner_message'), [{ pictures: `${PIC}#500,0,1500,2400` }])
  assert.ok(!find(app.view(), 'chat.staged.1'), 'sent, it is off the composer')
  app.kill()
})

await check('a crop being made is there after a reload and a restart; Cancel leaves what was', async () => {
  const d = pictured([WIDE])
  let app = await start(d)
  app.wait(0)
  app.act('chat.staged.1')
  let c = canvas(app)
  const k = c.box.w / 4000
  slide(app, [c.box.x, c.box.y], [c.box.x + 1000 * k, c.box.y + 600 * k])
  app = await app.reload()
  assert.equal(canvas(app).size, '3000 × 2400 of 4000 × 3000', 'after an update')
  app.kill()
  app = await start(d)
  app.wait(0)
  assert.equal(canvas(app).size, '3000 × 2400 of 4000 × 3000', 'after the app was killed')
  app.act('crop.done')
  app.act('chat.staged.1')
  c = canvas(app)
  slide(app, [c.box.x + c.box.w, c.box.y + c.box.h], [c.box.x + c.box.w - 900 * k, c.box.y + c.box.h - 900 * k])
  assert.equal(kept(d), `${PIC}#1000,600,3000,2400~1000,600,2100,1500`)
  app.act('crop.dismiss')
  assert.equal(kept(d), `${PIC}#1000,600,3000,2400`)
  // Reset and Done give the whole picture back.
  app.act('chat.staged.1')
  app.act('crop.reset')
  app.act('crop.done')
  assert.equal(kept(d), PIC)
  app.kill()
})

await check('looking at the other pad\'s picture does not take it into this draft', async () => {
  const d = pictured([{ ...WIDE, crop: '10,20,300,400' }])
  const app = await start(d)
  app.wait(0)
  assert.match(JSON.stringify(find(app.view(), 'chat.staged.1').ops), /crop=10,20,300,400/, 'its crop shows here')
  app.act('chat.staged.1')
  assert.equal(canvas(app).size, '300 × 400 of 4000 × 3000')
  app.act('crop.cancel')
  assert.equal(kept(d), '')
  // Sent from here it goes as the other pad cropped it.
  app.type('look')
  app.act('chat.send')
  assert.deepEqual(d.rows('SELECT pictures FROM owner_message'), [{ pictures: `${PIC}#10,20,300,400` }])
  app.kill()
})

await check('two pictures are cropped each for itself, and one removed goes with its crop', async () => {
  const other = 'cd'.repeat(32)
  const d = pictured([WIDE, { hash: other, mime: 'image/png', width: 1080, height: 9000, crop: '' }])
  const app = await start(d)
  app.wait(0)
  app.act('chat.staged.2')
  let c = canvas(app)
  const k = c.box.h / 9000
  slide(app, [c.box.x + c.box.w / 2, c.box.y + c.box.h], [c.box.x + c.box.w / 2, c.box.y + 4500 * k])
  app.act('crop.done')
  assert.equal(kept(d), `${other}#0,0,1080,4500`)
  app.act('chat.staged.1')
  assert.equal(canvas(app).size, '4000 × 3000')
  app.act('crop.dismiss')
  app.act('chat.unstage.2')
  assert.equal(kept(d), '')
  assert.ok(!find(app.view(), 'chat.staged.2') && find(app.view(), 'chat.staged.1'))
  app.kill()
})

await check('a pinch comes closer, moves nothing, and lets a crop be set to the pixel', async () => {
  const d = pictured([WIDE])
  const app = await start(d)
  app.wait(0)
  app.act('chat.staged.1')
  const c = canvas(app)
  const fingers = (phase, ...pts) => app.act('crop.canvas', { ...at(c, ...pts[0]), phase, touches: pts.map((p) => at(c, ...p)) })
  const { x, y } = c.box
  // The first finger lands on the corner and slips a little before the second.
  fingers('began', [x + 5, y + 5])
  fingers('moved', [x + 9, y + 9])
  fingers('moved', [x + 5, y + 5], [x + 45, y + 5])
  fingers('moved', [x + 5, y + 5], [x + 405, y + 5])
  // The finger left behind does nothing.
  fingers('moved', [x + 300, y + 200])
  app.act('crop.canvas', { ...at(c, x + 300, y + 200), phase: 'ended', touches: [] })
  assert.equal(canvas(app).size, '4000 × 3000', 'the crop did not move')
  const now = canvas(app)
  const k = now.box.w / 4000
  assert.ok(k > 5 * (c.box.w / 4000), 'closer')
  assert.match(JSON.stringify(now.n.ops), /area=2000000&crop=/, 'what is in view is asked for sharp')
  slide(app, [now.box.x, now.box.y], [now.box.x + 7 * k, now.box.y + 3 * k])
  assert.equal(kept(d), `${PIC}~7,3,3993,2997`)
  app.kill()
})

await check('a quick drag goes as far as the finger did, though only its lift says so', async () => {
  const d = pictured([WIDE])
  const app = await start(d)
  app.wait(0)
  app.act('chat.staged.1')
  const c = canvas(app)
  const { x, y } = c.box
  const k = c.box.w / 4000
  const one = (px, py) => at(c, px, py)
  app.act('crop.canvas', { ...one(x, y), phase: 'began', touches: [one(x, y)] })
  app.act('crop.canvas', { ...one(x + 900 * k, y + 500 * k), phase: 'moved', touches: [one(x + 900 * k, y + 500 * k)] })
  app.act('crop.canvas', { ...one(x + 1000 * k, y + 600 * k), phase: 'ended', touches: [] })
  assert.equal(kept(d), `${PIC}~1000,600,3000,2400`)
  app.kill()
})

await check('a crop has a least size, and folding the pad mid-crop keeps it', async () => {
  const d = pictured([{ ...WIDE, width: 90, height: 60 }])
  const app = await start(d)
  app.wait(0)
  app.act('chat.staged.1')
  let c = canvas(app)
  slide(app, [c.box.x, c.box.y], [c.box.x + 5000, c.box.y + 5000])
  assert.equal(kept(d), `${PIC}~58,28,32,32`)
  const screen = app.trap
  c = canvas(app)
  app.act('crop.canvas', { ...at(c, c.box.x + c.box.w / 2, c.box.y + c.box.h / 2), phase: 'began' })
  app.trap = (name, args, act) => name === 'screen' ? { width: 380, height: 800, safe: { top: 24, leading: 0, bottom: 20, trailing: 0 } } : act()
  c = canvas(app)
  assert.equal(c.w, 380)
  assert.equal(c.size, '32 × 32 of 90 × 60')
  assert.ok(c.box.x >= 40 && c.box.x + c.box.w <= 340 && c.box.y >= 0 && c.box.y + c.box.h <= c.h)
  app.trap = screen
  app.kill()
})

await check('pictures shared from another app join the message, one upload at a time', async () => {
  const d = pictured([])
  d.capabilities = { drawing_images: true, image_area: true }
  const app = await start(d)
  app.wait(0)
  app.trap = (name, args, act) => {
    if (name === 'read_image') { app.wants = args[1]; app.vm.invoke(args[2], { image: { data: 'data-' + args[0], mime: 'image/png' } }); return null }
    if (name === 'file_release') { (app.released ??= []).push(args[0]); return null }
    return act()
  }
  app.vm.call('on_intent', { kind: 'share', items: [{ file: 'file:1', mime: 'image/png' }, { file: 'file:2', mime: 'image/jpeg' }] })
  app.wait(0)
  assert.deepEqual(app.released, ['file:1', 'file:2'])
  assert.deepEqual([app.wants.clean, app.wants.max_area], [true, 12600000])
  const uploads = () => d.asked().filter(([path]) => path === '/v1/thread/attachment').map(([, body]) => body.data)
  assert.deepEqual(uploads(), ['data-file:1'])
  const [id] = [...d.pending].find(([, r]) => r.path === '/v1/thread/attachment')
  d.acks.prepare('INSERT INTO ack (id, status, result) VALUES (?, 200, ?)').run(id.replace('request/', ''), JSON.stringify({ handle: PIC }))
  d.pictures = [WIDE]
  app.vm.call('on_chat', d.info)
  app.wait(0)
  assert.equal(kept(d), PIC)
  assert.deepEqual(uploads(), ['data-file:2'], 'the next goes when the first is in')
  app.vm.call('on_intent', { kind: 'share', items: [{ error: 'no access', uri: 'content://x' }] })
  assert.ok(app.says('could not be read'))
  app.vm.call('on_intent', { kind: 'share', items: [{ text: 'words' }] })
  assert.ok(app.says('Only images can be attached'))
  app.trap = null
  app.kill()
})

await check('a sent picture shows its crop, opens whole, and can go again cropped otherwise', async () => {
  const ref = `${PIC}#100,200,800,600`
  const d = pictured([{ ...WIDE, sent: true }], thread('a', [message(1, 'here', START, { from: 'owner', message_id: 'm-img', pictures: [ref] })]))
  const app = await start(d)
  app.wait(0)
  const ids = JSON.stringify(app.view()).match(/chat\.picture\.\d+\.1/g)
  assert.ok(ids, 'the tile')
  assert.match(JSON.stringify(find(app.view(), ids[0]).ops), /crop=100,200,800,600/)
  app.act(ids[0])
  assert.equal(sheetOf(app).id, 'crop')
  assert.equal(canvas(app).size, '800 × 600 of 4000 × 3000')
  const c = canvas(app)
  slide(app, [c.box.x, c.box.y], [c.box.x + 50, c.box.y + 50])
  assert.equal(canvas(app).size, '800 × 600 of 4000 × 3000', 'only looked at')
  assert.ok(!find(app.view(), 'crop.done'))
  app.act('crop.again')
  assert.ok(find(app.view(), 'crop.done'), 'open to be cropped')
  app.act('crop.reset')
  app.act('crop.done')
  assert.equal(kept(d), PIC)
  assert.ok(find(app.view(), 'chat.staged.1'))
  app.kill()
})

// --- The draft -----------------------------------------------------------

await check('re-pairing keeps an unsent draft, and so does cancelling it', async () => {
  const d = device({ page: thread('a') })
  const app = await start(d)
  app.wait(0)
  app.type('keep me')
  app.act('pairing.open')
  app.act('pairing.cancel')
  app.wait(0)
  assert.equal(app.box().value, 'keep me')
  app.act('pairing.open')
  app.kill()
  const next = await start(d)
  next.wait(0)
  assert.equal(next.box().value, 'keep me', 'killed with the pairing sheet up')
  next.kill()
})

await check('a draft is only ever in its own conversation', async () => {
  const d = device({ page: thread('a') })
  let app = await start(d)
  app.wait(0)
  app.type('for A')
  app.kill()

  // Two starts that never find a conversation, then one that finds B.
  d.replica.set(thread('b'))
  const page = d.replica
  d.chatQuery = () => []
  for (let i = 0; i < 2; i++) {
    app = await start(d)
    app.wait(12)
    assert.equal(app.box().value ?? '', '', 'no conversation, no draft to show')
    app.kill()
  }
  d.chatQuery = undefined
  app = await start(d)
  app.act('chat.draft.tap')
  app.wait(0)
  assert.equal(app.box().disabled, false)
  assert.equal(app.box().value ?? '', '', "B's composer does not hold A's words")
  app.type('for B')
  app.kill()

  page.set(thread('a'))
  app = await start(d)
  app.wait(0)
  assert.equal(app.box().value, 'for A', "A's draft was neither erased nor overwritten")
  // And the conversation changing under the open chat keeps both.
  app.type('for A, and more')
  page.set(thread('b'))
  app.wait(3)
  assert.equal(app.box().value, 'for B')
  assert.ok(app.says('kept with the other conversation'))
  page.set(thread('a'))
  app.wait(3)
  assert.equal(app.box().value, 'for A, and more')
  // So does a message still on its way: each conversation shows its own.
  app.act('chat.send')
  page.set(thread('b'))
  app.wait(3)
  assert.equal(app.shown('for A, and more'), 0)
  app.act('chat.send')
  assert.equal(app.shown('for B'), 1)
  page.set(thread('a'))
  app.wait(3)
  assert.equal(app.shown('for A, and more'), 1)
  assert.equal(app.shown('for B'), 0)
  app.kill()
})

await check('typing cut off anywhere keeps what was typed', async () => {
  for (const how of CUTS) {
    for (let n = 1; ; n++) {
      const d = device({ page: thread('a') })
      let app = await start(d)
      app.wait(0)
      app.type('one')
      const r = cutAt(app, n, how, () => app.vm.call('on_action', 'chat.draft', 'one two'))
      if (!r.cut) { app.kill(); break }
      const held = app.box().value
      assert.ok(held === 'one two' || held === 'one', `${describe(n, how)}: ${held}`)
      app.kill()
      app = await start(d)
      app.wait(0)
      assert.equal(app.box().value, held, `${describe(n, how)}: killed, what was on the screen is what comes back`)
      app.kill()
    }
  }
})

// --- Sending -------------------------------------------------------------

await check('an ordinary send is one row, and no request, timer or preference', async () => {
  const d = device({ page: thread('a') })
  const app = await start(d)
  app.wait(0)
  app.type('hello')
  const before = { prefs: JSON.stringify(d.prefs), timers: app.timers.filter((t) => !t.done).length, calls: app.calls.length }
  app.act('chat.send')
  const made = app.calls.slice(before.calls)
  assert.deepEqual(made.filter(([n]) => n === 'set_pref' || n === 'pad_state' || n === 'request').map(([n, a]) => [n, a[0]]), [])
  // (The one timer is the clock's, for the moment the bubble will say it has been a while: 45 s.
  // Nothing waits for an answer or asks again.)
  assert.deepEqual(made.filter(([n]) => n === 'after').map(([, a]) => Math.round(a[0])), [45], 'nothing waits for an answer')
  assert.equal(JSON.stringify(d.prefs), before.prefs)
  assert.deepEqual(d.messages().map((m) => m.text), ['hello'])
  assert.equal(made.filter(([n, a]) => n === 'device_exec' && /owner_message|draft/.test(a[0])).length, 1, 'one statement sends and spends the draft')
  assert.equal(app.box().value ?? '', '')
  assert.equal(app.shown('hello'), 1)
  app.kill()
})

await check('a send cut off at any point leaves the words in one place, and never goes by itself later', async () => {
  let points = 0
  for (const how of CUTS) {
    for (let n = 1; ; n++) {
      for (const then of ['stay', 'reload', 'kill', 'pair']) {
        const d = device({ page: thread('a') })
        let app = await start(d)
        app.wait(0)
        app.type('only once')
        const r = cutAt(app, n, how, () => app.vm.call('on_action', 'chat.send'))
        if (!r.cut) { points = -1; app.kill(); break }
        points++
        const where = `${describe(n, how)}, then ${then}`
        const sent = d.messages().length
        assert.ok(sent <= 1, where)
        const told = (a) => {
          assert.equal(a.box().value ?? '', sent ? '' : 'only once', `${where}: the box`)
          assert.equal(a.shown('only once'), sent, `${where}: the transcript`)
          assert.ok(!a.says('Not sent:') || !sent, `${where}: a written message is never called unsent`)
        }
        told(app)
        if (then === 'reload') app = await app.reload()
        if (then === 'kill') { app.kill(); app = await start(d) }
        if (then === 'pair') { app.act('pairing.open'); app.act('pairing.cancel') }
        app.wait(120)
        told(app)
        assert.equal(d.messages().length, sent, `${where}: nothing was sent later by itself`)
        // The owner presses Send (again): the words go once in all.
        app.act('chat.send')
        app.wait(0)
        assert.deepEqual(d.messages().map((m) => m.text), ['only once'], `${where}: once`)
        assert.equal(app.box().value ?? '', '', where)
        app.kill()
      }
      if (points === -1) { points = 0; break }
    }
  }
})

await check('a press before the interruption is told of asks the rows first', async () => {
  const d = device({ page: thread('a') })
  const app = await start(d)
  app.wait(0)
  app.type('once only')
  app.trap = (name, args, act) => {
    if (name === 'device_exec' && args[0].includes('INSERT INTO owner_message')) { act(); app.trap = () => { throw new Error(WATCHDOG) }; throw new Error(WATCHDOG) }
    return act()
  }
  assert.throws(() => app.vm.call('on_action', 'chat.send', null))
  app.trap = null
  app.act('chat.send')
  assert.equal(app.box().value ?? '', '')
  assert.ok(!app.says('Not sent') && !app.says('could not save'))
  assert.equal(d.messages().length, 1)
  app.kill()
})

// The statements by themselves: what each refuses whoever asks.
await check('a row keeps its own rules', async () => {
  const d = device({ page: thread('a') })
  const app = await start(d, undefined, `local app, compose = require("jevons"), require("compose")
    function app.t_keep(thread, rev, text) return compose.keep(thread, rev, { text = text }) end
    function app.t_send(id, thread, rev, words) return compose.send(id, thread, rev, words, false) end
    function app.t_resend(id, refused) return compose.resend(id, "t", "again", false, refused) end
    return app`)
  app.wait(0)
  const call = (name, ...args) => app.vm.call(name, ...args)
  const draft = () => d.rows("SELECT rev, text FROM thread_draft WHERE thread_id = 't'")[0]
  assert.equal(call('t_keep', 't', 3, 'three'), true)
  for (const rev of [2, 3]) assert.equal(call('t_keep', 't', rev, 'older'), false)
  assert.deepEqual(draft(), { rev: 3, text: 'three' }, 'a revision is written once, and never goes back')
  assert.equal(call('t_send', 'm1', 't', 2, 'two'), false, 'only the revision that is there is sent')
  assert.equal(call('t_send', 'm1', 'other', 3, 'three'), false)
  assert.equal(call('t_send', 'm1', 't', 3, 'three'), true)
  assert.equal(call('t_send', 'm2', 't', 3, 'three'), false, 'and once')
  assert.equal(call('t_resend', 'm3', 'm1'), true)
  assert.equal(call('t_resend', 'm4', 'm1'), false, 'one message takes the place of a refused one')
  assert.deepEqual(d.messages().map((m) => m.id), ['m1', 'm3'])
  // The host says it failed; the row says whether it did.
  call('t_keep', 't', 4, 'four')
  app.trap = (name, _args, act) => { const out = act(); if (name === 'device_exec') throw new Error('disk I/O error'); return out }
  assert.equal(call('t_send', 'm5', 't', 4, 'four'), true)
  app.trap = (name, _args, act) => { if (name === 'device_exec') throw new Error('disk I/O error'); return act() }
  assert.equal(call('t_send', 'm6', 't', 4, 'four'), false)
  app.trap = null
  app.kill()
})

await check('a send never touches a draft written after it', async () => {
  const d = device({ page: thread('a') })
  let app = await start(d)
  app.wait(0)
  app.type('first')
  app.act('chat.send')
  app.type('first')
  app.wait(120)
  assert.equal(app.box().value, 'first', 'the same words typed again are a draft of their own')
  d.replica.land(1, d.messages()[0].id, d.clock * 1000)
  app.vm.call('on_chat', {})
  app.wait(5)
  assert.equal(app.box().value, 'first', 'and stay when the first lands')
  app.kill()
  app = await start(d)
  app.wait(0)
  assert.equal(app.box().value, 'first')
  app.act('chat.send')
  assert.equal(d.messages().length, 2, 'sending them is a second message')
  assert.notEqual(d.messages()[0].id, d.messages()[1].id)
  app.kill()
})

await check('a send whose row cannot be written says so, and loses nothing written since', async () => {
  for (const [next, restart] of [['edit', true], ['send', true], ['send', false]]) {
    const d = device({ page: thread('a') })
    let app = await start(d)
    app.wait(0)
    app.type('first')
    app.trap = (name, args, act) => {
      if (name === 'device_exec' && String(args[0]).includes('INSERT INTO owner_message')) throw new Error('disk I/O error')
      return act()
    }
    app.act('chat.send')
    app.trap = null
    assert.equal(app.box().value, 'first')
    assert.ok(app.says('Not sent'), 'the sheet says it did not go')
    app.type('second')
    if (next === 'send') {
      app.act('chat.send')
      app.type('third')
    }
    app.wait(120)
    if (restart) { app.kill(); app = await start(d); app.wait(120) }
    assert.equal(app.box().value, next === 'send' ? 'third' : 'second')
    assert.deepEqual(d.messages().map((m) => m.text), next === 'send' ? ['second'] : [], 'the failed send never went by itself')
    app.kill()
  }
})

await check('what became of a message is its row and its landing, at every start', async () => {
  const d = device({ page: thread('a', [message(1, 'hi', START - 100)]) })
  let app = await start(d)
  app.wait(0)
  app.type('where is it')
  app.act('chat.send')
  for (let i = 0; i < 2; i++) {
    assert.equal(app.shown('where is it'), 1)
    assert.ok(!app.says('Not sent'), 'a message that is written is never called unsent')
    app.wait(50)
    assert.ok(app.says('Sending… it goes when the service answers.'))
    if (i === 0) { app.kill(); app = await start(d); app.wait(0) }
  }
  const { id } = d.messages()[0]
  d.replica.trouble(1, id, 'T3 is restarting.')
  app.wait(2)
  assert.ok(app.says('Sending… T3 is restarting.'))
  const mid = d.replica.land(1, id, d.clock * 1000)
  app.vm.call('on_chat', {})
  assert.equal(app.shown('where is it'), 1)
  assert.ok(!app.says('Sending…'))
  app.kill()
  app = await start(d)
  app.wait(0)
  assert.equal(app.shown('where is it'), 1, 'landed, and not read back yet')
  const read = [message(1, 'hi', START - 100), message(2, 'where is it', d.clock, { from: 'owner', message_id: mid })]
  d.replica.set(thread('a', read))
  app.wait(2)
  assert.equal(app.shown('where is it'), 1, 'one bubble once the thread has it')
  app.kill()
  // The transcript now starts after it: it is history, not a message to show.
  d.replica.set(thread('a', [message(90, 'much later', d.clock + 500)]))
  app = await start(d)
  app.wait(0)
  assert.equal(app.shown('where is it'), 0)
  app.kill()
})

for (const outcome of ['landed', 'refused']) {
  await check(`mixed times keep a ${outcome} bubble until the transcript starts after it`, async () => {
    const d = device({ page: thread('a') })
    let app = await start(d)
    app.wait(0)
    app.type('still here')
    app.act('chat.send')
    app.kill()
    const { pk, id } = d.messages()[0]
    const stamp = START * 1000 + 100
    d.db.prepare('UPDATE owner_message SET written_at = ? WHERE id = ?').run(stamp, id)
    if (outcome === 'landed') d.replica.land(pk, id, stamp)
    else d.replica.refuse(pk, id, 'declined')
    for (const [suffix, count] of [['Z', 1], ['.09Z', 1], ['.099999999Z', 1], ['.1Z', 1],
      ['.100000001Z', 0], ['+01:00', 1], ['-01:00', 0]]) {
      const at = iso(START).replace('.000Z', suffix)
      d.replica.set(thread('a', [message(1, 'other', START, { at })]))
      app = await start(d)
      app.wait(0)
      assert.equal(app.shown('still here'), count, at)
      app.kill()
    }
  })
}

await check('a refused message says why, at every start, and goes again once', async () => {
  const d = device({ page: thread('a', [message(1, 'hi', START - 100)]) })
  let app = await start(d)
  app.wait(0)
  app.type('take this')
  app.act('chat.send')
  const { id } = d.messages()[0]
  d.replica.refuse(1, id, 'that thread is archived.')
  app.wait(2)
  for (let i = 0; i < 2; i++) {
    assert.ok(app.says('Not sent: that thread is archived.'))
    assert.ok(find(app.view(), `chat.retry.${id}`), 'one tap sends it again')
    if (i === 0) { app.kill(); app = await start(d); app.wait(0) }
  }
  app.vm.call('on_action', `chat.retry.${id}`, null)
  app.vm.call('on_action', `chat.retry.${id}`, null)
  app.wait(0)
  assert.deepEqual(d.messages().map((m) => m.text), ['take this', 'take this'], 'two taps are one message')
  assert.notEqual(d.messages()[1].id, id, 'T3 would answer the refused name with its refusal')
  for (let i = 0; i < 2; i++) {
    assert.equal(app.shown('take this'), 1, 'it takes the place of the refused one')
    assert.ok(!app.says('Not sent'))
    if (i === 0) { app.kill(); app = await start(d); app.wait(0) }
  }
  app.kill()
})

// --- A bundle reload -----------------------------------------------------

await check('a reload keeps the draft, a send on its way, and an edit being made', async () => {
  const mine = message(1, 'as it was', START - 50, { from: 'owner' })
  const d = device({ page: { ...thread('a', [mine]), edits: true } })
  let app = await start(d)
  app.wait(0)
  app.type('on its way')
  app.act('chat.send')
  app.type('half a thought')
  app = await app.reload()
  app.wait(2)
  assert.equal(app.box().value, 'half a thought')
  assert.equal(app.shown('on its way'), 1)
  assert.equal(d.messages().length, 1)
  // An earlier message opened to be edited, with the draft set aside.
  const bubble = JSON.stringify(app.view()).match(/chat\.bubble\.\d+/)[0]
  app.act(bubble + '.long_press')
  app.type('as it will be')
  for (const how of ['reload', 'kill']) {
    if (how === 'reload') app = await app.reload()
    else { app.kill(); app = await start(d) }
    app.wait(2)
    assert.equal(app.box().value, 'as it will be', how)
    assert.ok(find(app.view(), 'chatEditing'), how)
  }
  app.act('chat.edit.cancel')
  assert.equal(app.box().value, 'half a thought')
  app.kill()
})

await check('a saved state older than the rows does not bring a sent draft back', async () => {
  const d = device({ page: thread('a') })
  let app = await start(d)
  app.wait(0)
  app.type('sent since')
  const old = app.vm.call('save')
  app.act('chat.send')
  app.kill()
  app = await start(d, old)
  app.wait(2)
  assert.equal(app.box().value ?? '', '')
  assert.equal(app.shown('sent since'), 1)
  app.kill()
  app = await start(d)
  app.wait(0)
  app.type('newer')
  app.kill()
  app = await start(d, old)
  app.wait(2)
  assert.equal(app.box().value, 'newer')
  app.kill()
})

// --- Finding the conversation --------------------------------------------

await check('finding the conversation survives being cut off anywhere, and says so on the sheet', async () => {
  // The rows are asked when the host says the replica changed, and when the sheet is built over a
  // replica that has moved. Each is cut at every point. Nothing else arrives afterwards: no change
  // in the replica, no timer of the chat's. The sheet asks again when it is next built.
  let points = 0
  for (const how of CUTS) {
    for (const stage of ['told of the change', 'building the sheet']) {
      for (let n = 1; n < 400; n++) {
        const d = device()
        const app = await start(d)
        app.wait(0)
        assert.equal(app.box().disabled, true, 'no conversation yet')
        // (Written without telling the app: the handler under test is what finds it.)
        const tell = d.changed
        d.changed = undefined
        d.replica.set(thread('a'))
        d.changed = tell
        d.info = { state: 'live', seq: 2 }
        const r = cutAt(app, n, how, () => (stage === 'told of the change' ? app.vm.call('on_chat', d.info) : app.vm.call('view')))
        if (!r.cut) { app.kill(); break }
        points++
        const where = `${stage}, ${describe(n, how)}`
        if (r.threw) assert.ok(app.says('Action interrupted'), `${where}: the sheet says so`)
        app.wait(1)
        assert.equal(app.box().disabled, false, `${where}: the composer became usable`)
        app.type('works')
        app.act('chat.send')
        assert.equal(d.messages().length, 1, where)
        app.kill()
      }
    }
  }
  assert.ok(points > 40, `only ${points} points were cut`)
})

await check('saving the state does not stop the app that goes on running', async () => {
  const d = device()
  const app = await start(d)
  app.wait(0)
  app.vm.call('on_lifecycle', 'background')
  app.vm.call('save')
  app.vm.call('on_lifecycle', 'active')
  d.replica.set(thread('a'))
  app.wait(6)
  assert.equal(app.box().disabled, false)
  app.vm.call('save')
  d.replica.set(thread('a', [message(1, 'news', d.clock)]))
  app.wait(6)
  assert.equal(app.shown('news'), 1, 'and the thread goes on being read')
  app.kill()
})

await check('an interruption is said on whichever sheet is in front, in every mode', async () => {
  const cases = {
    'finding the conversation': [undefined, () => {}],
    'a thread': [thread('a'), (a) => a.wait(0)],
    'the usage charts': [thread('a'), (a) => { a.wait(0); a.act('usage.open'); assert.equal(find(a.view(), 'chatTranscript') !== null, true) }],
    'the voice settings': [thread('a'), (a) => { a.wait(0); a.act('voice.settings') }, { speech: true, speech_on_device: true, speak: true }],
    'settings': [thread('a'), (a) => a.act('jevons.settings')],
    'pairing': [thread('a'), (a) => { a.vm.call('on_open_url', 'jevons://pair?code=ABCD-EFGH'); assert.ok(find(a.view(), 'pairing.code')) }],
  }
  for (const [name, [page, show, capabilities]] of Object.entries(cases)) {
    const app = await start(device({ page, capabilities }))
    show(app)
    const front = () => app.view().root.sheet
    const bare = JSON.stringify(front(), (k, v) => (k === 'id' || k === 'type' ? v : typeof v === 'object' ? v : undefined))
    app.failed()
    assert.ok(texts(front()).some((t) => t.includes('Action interrupted')), name)
    if (name === 'settings' || name === 'pairing') {
      assert.equal(JSON.stringify(front(), (k, v) => (k === 'id' || k === 'type' ? v : typeof v === 'object' ? v : undefined)), bare, `${name}: the line rebuilds nothing under the keyboard`)
    }
    app.kill()
  }
})

// What of a sheet decides that Android builds it again (PadViews.structure), and with that takes the
// field off the keyboard. What is left out here is set, or refilled, where it stands.
const BOUND = new Set(['value', 'disabled', 'ops', 'text', 'animate_key', 'placeholder'])
function outline(node) {
  if (Array.isArray(node)) return node.map(outline)
  if (!node || typeof node !== 'object') return node
  const scroll = node.id && node.type === 'scroll' && node.axis !== 'horizontal'
  const refilled = scroll || (node.id && node.animate_children)
  return Object.fromEntries(Object.entries(node).sort(([a], [b]) => (a < b ? -1 : 1))
    .filter(([k]) => !BOUND.has(k) && !(node.id && k === 'opacity') && !(refilled && k === 'children') && !(scroll && (k === 'height' || k === 'padding')))
    .map(([k, v]) => [k, outline(v)]))
}

await check('nothing that is said to the owner takes the field off the keyboard', async () => {
  // (From when it takes input: the pass that enables it also brings in the conversation's own rows.)
  const d = device({ page: thread('a') })
  const app = await start(d)
  const sheet = () => JSON.stringify(outline(app.view().root.sheet.node))
  app.wait(120)
  assert.equal(app.box().disabled, false)
  const still = sheet()
  assert.ok(still.includes('chat.draft'))
  app.act('chat.draft', 'half')
  assert.equal(sheet(), still, 'typing')
  app.failed()
  assert.ok(app.says('Action interrupted'))
  assert.equal(sheet(), still, 'an interruption is said')
  app.wait(10)
  assert.ok(!app.says('Action interrupted'))
  assert.equal(sheet(), still, 'and goes')
  d.replica.set({ ...thread('a'), running: true })
  app.wait(120)
  assert.ok(app.says('Working…'))
  assert.equal(sheet(), still, 'the agent is working')
  app.kill()
})

await check('a read that fails is said on the sheet; waiting for the conversation is not a failure', async () => {
  const broken = await start(device({ chatQuery: () => { throw new Error('down') } }))
  broken.wait(0)
  assert.ok(texts(broken.view().root.sheet).some((t) => /read this conversation/.test(t)))
  broken.kill()
  const waiting = await start(device())
  waiting.wait(0)
  assert.equal(waiting.box().placeholder, 'Connecting…')
  assert.equal(find(waiting.view(), 'chat.hold'), null, 'said once, in the empty field')
  assert.ok(!waiting.says('Waiting for the conversation'))
  waiting.kill()
  // Nothing has come from the service yet: there is no table, and on iOS no replica to ask.
  for (const info of [null, { state: 'init' }, { state: 'syncing' }]) {
    const first = await start(device({ info, chatQuery: () => { throw new Error('no such table: conversation') } }))
    first.wait(0)
    assert.equal(first.box().placeholder, 'Connecting…')
    assert.ok(!first.says('read this conversation'), `${info && info.state}: waiting is not a failure`)
    first.kill()
  }
})

// --- The tap that could not be honoured yet ------------------------------

await check('an early tap is focus once the field can take it, and only there', async () => {
  const d = device()
  let app = await start(d)
  app.act('chat.draft.tap')
  app.wait(1)
  assert.equal(app.focused(), 0)
  d.replica.set(thread('a'))
  app.wait(6)
  assert.equal(app.box().disabled, false)
  assert.equal(app.focused(), 1)
  app.wait(6)
  assert.equal(app.focused(), 1, 'once')
  app.kill()

  // Pairing in between does not lose it.
  const p = device()
  app = await start(p)
  app.act('chat.draft.tap')
  app.act('pairing.open')
  app.act('pairing.cancel')
  p.replica.set(thread('a'))
  app.wait(6)
  assert.equal(app.focused(), 1)
  app.kill()
})

await check('an early tap is in memory only', async () => {
  const d = device()
  let app = await start(d)
  app.act('chat.draft.tap')
  const saved = app.vm.call('save')
  assert.ok(!/focus/.test(JSON.stringify(saved)), 'not in the state a host may write down')
  assert.ok(!/focus/.test(JSON.stringify(d.prefs)))
  app.kill()
  d.replica.set(thread('a'))
  saved.chat.focus_pending = { thread: 'a', editor: 'composer' }
  app = await start(d, saved)
  app.wait(6)
  assert.equal(app.box().disabled, false)
  assert.equal(app.focused(), 0, 'nor taken up from one')
  app.kill()
})

await check('an early tap does not focus another conversation, or another editor', async () => {
  // Tapped in A while its field could not take input (the chat was asked to
  // pair again); B is what is found.
  const d = device({ page: thread('a') })
  let app = await start(d)
  app.wait(0)
  d.chatQuery = (args) => (d.replica.owns(args[0]) ? [] : [])
  const state = app.vm.call('save')
  state.chat.unpaired = true
  app.kill()
  app = await start(d, state)
  app.act('chat.draft.tap')
  app.act('pairing.open')
  app.act('pairing.cancel')
  d.chatQuery = undefined
  d.replica.set(thread('b'))
  app.wait(6)
  assert.equal(app.box().disabled, false)
  assert.equal(app.focused(), 0, "A's tap is not B's")
  app.kill()

  // An edit was open when the app died: the empty field that was tapped is
  // not the editor of that earlier message.
  const mine = message(1, 'as it was', START - 50, { from: 'owner' })
  const e = device({ page: { ...thread('a', [mine]), edits: true } })
  app = await start(e)
  app.wait(0)
  app.act(JSON.stringify(app.view()).match(/chat\.bubble\.\d+/)[0] + '.long_press')
  app.type('as it will be')
  app.kill()
  app = await start(e)
  app.act('chat.draft.tap')
  app.wait(6)
  assert.equal(app.box().value, 'as it will be')
  assert.equal(app.focused(), 0, 'a tap on the message box does not open the keyboard on an earlier message')
  app.kill()
})

// --- The device's tables -------------------------------------------------

await check('the tables are declared once a start, off the handler where the host can', async () => {
  const d = device({ page: thread('a') })
  let app = await start(d)
  app.wait(0)
  assert.equal(d.schemas, 1)
  app.type('kept')
  app.kill()
  app = await start(d)
  app.wait(0)
  assert.equal(d.schemas, 2, 'the host lets the bundle read only what this run of it declared')
  assert.equal(app.box().value, 'kept')
  app.kill()

  const slow = device({ page: thread('a'), capabilities: { device_schema_async: true } })
  app = await start(slow)
  app.wait(0)
  assert.equal(app.box().disabled, true, 'no draft is shown before it can be read')
  assert.equal(app.box().placeholder, 'Connecting…')
  app.declare('disk full')
  assert.equal(find(app.view(), 'chat.hold').text, 'This device could not open its storage.')
  app.wait(2)
  app.declare()
  app.wait(2)
  assert.equal(app.box().disabled, false)
  app.type('now')
  app.act('chat.send')
  assert.equal(slow.messages().length, 1)
  app.kill()
})

// --- What an earlier bundle left ------------------------------------------

await check('recovery without an identity never assumes the words are already there', async () => {
  const d = device({ page: thread('a') })
  const app = await start(d, undefined, `local app, compose = require("jevons"), require("compose")
    function app.recover()
      assert(compose.keep("t", 1, { text = "thinking" }))
      return compose.give_back("t", { text = "hi" })
    end
    return app`)
  app.wait(0)
  assert.equal(app.vm.call('recover'), true)
  assert.equal(d.rows("SELECT text FROM thread_draft WHERE thread_id = 't'")[0].text, 'thinking\nhi')
  app.kill()
})

for (const text of ['hi', 'thinking', 'think', 'ing', '']) {
  await check(`recovery of ${JSON.stringify(text)} beside "thinking" keeps each source once`, async () => {
    const d = device({ page: thread('t') })
    let app = await start(d)
    app.wait(0)
    app.type('thinking')
    app.kill()
    const entry = (name) => ({ name, thread: 't', text, gen: 1, waiting: true })
    const open = async (outbox) => {
      d.prefs.jevonsChatJournal = { outbox }
      app = await start(d)
      app.wait(0)
    }
    const expected = text ? 'thinking\n' + text : 'thinking'
    await open([entry('p1')])
    assert.equal(app.box().value, expected)
    app.kill()
    // The app stopped before the journal changed. A second row has the
    // same words, and a replay can arrive after both were recovered.
    await open([entry('p1'), entry('p2')])
    const both = text ? expected + '\n' + text : expected
    assert.equal(app.box().value, both)
    app.type('edited')
    app.kill()
    await open([entry('p2'), entry('p1')])
    assert.equal(app.box().value, 'edited')
    assert.deepEqual(d.messages(), [])
    app.kill()
  })
}

await check('recovery of a draft interrupted before blanking follows its revision across restarts', async () => {
  const d = device({ page: thread('t') })
  let app = await start(d)
  app.wait(0)
  app.type('thinking')
  app.kill()
  const restore = (rev) => d.db.prepare("INSERT OR REPLACE INTO draft (pk, thread_id, text, rev, updated_at) VALUES (1, 't', 'hi', ?, 1)").run(rev)
  for (const [rev, expected] of [[1, 'thinking\nhi'], [1, 'thinking\nhi'], [3, 'thinking\nhi\nhi']]) {
    restore(rev)
    app = await start(d)
    app.wait(0)
    assert.equal(app.box().value, expected)
    assert.equal(d.rows('SELECT text FROM draft')[0].text, '')
    app.kill()
  }
})

await check("an earlier bundle's draft and unsent words come back to the owner, and are never sent for them", async () => {
  const old = `CREATE TABLE draft (pk INTEGER PRIMARY KEY, thread_id TEXT, text TEXT NOT NULL DEFAULT '', voice INTEGER NOT NULL DEFAULT 0,
    heard TEXT NOT NULL DEFAULT '', attachments TEXT NOT NULL DEFAULT '', edit_key TEXT, edit_ref TEXT, edit_was TEXT, edit_stash TEXT,
    edit_note TEXT, edit_attachments TEXT NOT NULL DEFAULT '', drafts INTEGER NOT NULL DEFAULT 0, rev INTEGER NOT NULL DEFAULT 0, updated_at INTEGER NOT NULL)`
  const sent = `CREATE TABLE owner_message (pk INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, thread_id TEXT NOT NULL, text TEXT NOT NULL,
    spoken INTEGER NOT NULL DEFAULT 0, written_at INTEGER NOT NULL, draft_no INTEGER)`
  const entry = (name, text) => ({ name, thread: 'a', text, gen: 1, waiting: true, draft_no: 1 })
  const world = (draftThread, text, outbox) => {
    const d = device({ page: thread('a') })
    d.db.exec(old); d.db.exec(sent)
    d.db.prepare('INSERT INTO draft (pk, thread_id, text, drafts, updated_at) VALUES (1, ?, ?, 0, 1)').run(draftThread, text)
    d.prefs.jevonsChatJournal = { drafts: 0, seq: 3, outbox }
    return d
  }
  const opened = async (d) => { const app = await start(d); app.wait(120); return app }

  let d = world('a', 'half written', [])
  let app = await opened(d)
  assert.equal(app.box().value, 'half written')
  assert.equal(d.rows('SELECT text FROM draft')[0].text, '', 'taken up once')
  app.kill()

  d = world('b', 'for b', [])
  app = await opened(d)
  assert.equal(app.box().value ?? '', '')
  app.kill()
  d.replica.set(thread('b'))
  app = await opened(d)
  assert.equal(app.box().value, 'for b')
  app.kill()

  // One that names no conversation is this one's: there is nobody else to give it to.
  d = world('', 'for nobody', [])
  app = await opened(d)
  assert.equal(app.box().value, 'for nobody')
  app.kill()

  // A send that never reached its row goes back after what was being written.
  d = world('a', 'half written', [entry('p1', 'never went')])
  app = await opened(d)
  assert.equal(app.box().value, 'half written\nnever went')
  assert.equal(d.messages().length, 0)
  app.kill()

  // A send count does not identify the revision. Without proof that these
  // are the same source, keep both for the owner to decide.
  d = world('a', 'never went', [entry('p1', 'never went')])
  app = await opened(d)
  assert.equal(app.box().value, 'never went\nnever went')
  assert.equal(d.messages().length, 0)
  app.kill()
  app = await opened(d)
  assert.equal(app.box().value, 'never went\nnever went', 'each source once')
  app.kill()

  // Written: it is a message, whatever the journal says.
  d = world('a', '', [entry('p1', 'did go')])
  d.db.prepare("INSERT INTO owner_message (id, thread_id, text, written_at, draft_no) VALUES ('p1', 'a', 'did go', ?, 1)").run(START * 1000)
  app = await opened(d)
  assert.equal(app.box().value ?? '', '')
  assert.equal(app.shown('did go'), 1)
  assert.equal(d.messages().length, 1)
  app.kill()
})

await check('upgrade keeps both composers before retiring the saved UI, even across a failed write', async () => {
  const d = device({ page: thread('west') })
  let app = await start(d)
  app.wait(0)
  app.kill()
  d.db.exec(`INSERT INTO draft (pk, thread_id, text, rev, updated_at) VALUES (1, 'west', 'West note', 7, 1);
    CREATE TRIGGER interrupt BEFORE INSERT ON thread_draft WHEN NEW.thread_id = 'west' BEGIN SELECT RAISE(IGNORE); END`)
  d.legacy = { session: { thread: 'east', text: 'East note', rev: 4, drafts: 0,
    outbox: [{ name: 'pending', thread: 'east', text: 'also mine' }] } }
  app = await start(d)
  app.wait(0)
  assert.ok(d.legacy)
  assert.equal(d.rows('SELECT text FROM draft')[0].text, 'West note')
  app.kill()
  d.db.exec('DROP TRIGGER interrupt')
  app = await start(d)
  app.wait(0)
  assert.equal(app.box().value, 'West note')
  assert.deepEqual(d.rows("SELECT text FROM thread_draft WHERE thread_id = 'east'"), [{ text: 'East note\nalso mine' }])
  assert.equal(d.legacy, undefined)
  assert.deepEqual(d.messages(), [])
  app.kill()
})

await check('upgrade with the bundle first keeps the old host’s saved composer too', async () => {
  const d = device({ page: thread('west') })
  let app = await start(d)
  app.wait(0)
  app.kill()
  d.db.exec("INSERT INTO draft (pk, thread_id, text, rev, updated_at) VALUES (1, 'west', 'West note', 7, 1)")
  app = await start(d, { chat: { thread_id: 'east', messages: [], draft: 'East note', turn_state: { live_rev: 4, drafts: 0 } } })
  app.wait(2)
  assert.deepEqual(d.rows('SELECT thread_id, text FROM thread_draft ORDER BY thread_id'),
    [{ thread_id: 'east', text: 'East note' }, { thread_id: 'west', text: 'West note' }])
  app.kill()
})

await check('a later edit, clearing the box, and a send supersede the saved composer', async () => {
  for (const [current, expected] of [['edited', 'edited'], ['', ''], [null, '']]) {
    const d = device({ page: thread('east') })
    let app = await start(d)
    app.wait(0)
    app.kill()
    d.legacy = { session: { thread: 'east', text: 'stale', rev: 4, drafts: 0 } }
    if (current != null) {
      d.db.prepare("INSERT INTO draft (pk, thread_id, text, rev, updated_at) VALUES (1, 'east', ?, 5, 1)").run(current)
    } else {
      d.db.exec("INSERT INTO owner_message (id, thread_id, text, written_at, draft_no) VALUES ('sent', 'east', 'stale', 1, 1)")
    }
    app = await start(d)
    app.wait(0)
    assert.equal(app.box().value ?? '', expected)
    assert.equal(d.legacy, undefined)
    app.kill()
  }
})

await check('an older preference is still a draft when no draft row was written', async () => {
  const d = device({ page: thread('east') })
  d.legacy = { pref: { thread: 'east', text: 'before rows', rev: 4, drafts: 0 } }
  const app = await start(d)
  app.wait(0)
  assert.equal(app.box().value, 'before rows')
  assert.equal(d.legacy, undefined)
  app.kill()
})

if (failures) {
  console.error(`${failures} failed`)
  process.exit(1)
}
console.log('composer rules passed')
