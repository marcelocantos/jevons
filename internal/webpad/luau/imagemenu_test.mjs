// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// The menu a held picture opens (imagemenu.luau, imagerole.luau; docs/design/image-menu.md). The
// owner, 2026-12-26: "Long pressing most images/svgs should offer a context menu with save, copy,
// and attach... It should not include small stuff like emoji, button icons, inline icons, or badge
// tags." The whole app runs here, with the service's rows in SQLite.

import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'
import { conversationReplica, deviceFacts } from './replica.mjs'

const dir = new URL('../../padmod/bundle/', import.meta.url)
const bundle = Object.fromEntries(readdirSync(dir).filter((f) => f.endsWith('.luau'))
  .map((f) => [f.slice(0, -5), readFileSync(new URL(f, dir), 'utf8')]))
bundle.exchange = 'return { request = host.request, flush = function() end, keep = function(id, method, path, body, done) host.request(method, path, body, id) done(true) end, drop = function() end }'
// Taps on the rule itself, for drawings no screen has today.
bundle.probe = `local app = require("jevons")
local role, icons = require("imagerole"), require("icons")
function app.role(node) icons.resolve(node) return node end
return app`

const ddl = readFileSync(new URL('../../service/chat.sql', import.meta.url), 'utf8')
const table = (name) => ddl.match(new RegExp(`CREATE TABLE ${name} \\([\\s\\S]*?\\);\\n`))[0]
const TABLES = [...ddl.matchAll(/^CREATE TABLE (\w+) \(/gm)].map((m) => m[1])

const PNG = 'iVBORw0KGgoAAAANSUhEUg=='
const JPEG = '/9j/4AAQSkZJRg=='
const HASH = 'a'.repeat(64) + '.png'
const ALL = { chat_replica: true, clipboard_write: true, save_image: true, draw_image: true, fetch_image: true, drawing_images: true, photo_library: true, image_area: true }

async function pad({ capabilities = ALL, platform = 'android' } = {}) {
  const chat = new DatabaseSync(':memory:')
  for (const name of TABLES) if (!/^(message|conversation|thread_)/.test(name)) try { chat.exec(table(name)) } catch { /* the conversation's own */ }
  const conversation = conversationReplica(undefined, { db: chat })
  const facts = deviceFacts(undefined)
  const calls = []
  const timers = []
  const state = { now: 1766700000 }
  const host = (name, args) => {
    switch (name) {
      case 'chat_info': return { state: 'live', seq: 1 }
      case 'chat_query': try { return chat.prepare(args[0]).all(...(Array.isArray(args[1]) ? args[1] : [])).map((r) => ({ ...r })) } catch { return facts.host.chat_query(...args) }
      case 'now': return state.now
      case 'screen': return { width: 420, height: 900, safe: { top: 24, leading: 0, bottom: 20, trailing: 0 } }
      case 'connection': return { url: 'https://example.invalid', failed: false, has_token: false, has_pad_token: true }
      case 'measure_text': return { width: String(args[0]).length * 8, height: 19 }
      case 'request_id': return 'r' + Math.random().toString(16).slice(2)
      case 'after': timers.push({ delay: args[0], fn: args[1] }); return timers.length
      case 'cancel': if (timers[args[0] - 1]) timers[args[0] - 1].done = true; return null
      case 'pad_state': return true
      case 'request': case 'save_image': case 'set_clipboard': case 'fetch_image': case 'draw_image': calls.push({ name, args }); return null
      default: return name in facts.host ? facts.host[name](...args) : null
    }
  }
  const names = [...new Set(['request', 'request_id', 'pref', 'set_pref', 'refresh', 'facts', 'permission', 'open', 'can_open', 'haptic', 'measure', 'play_audio', 'after', 'cancel', 'invalidate', 'event', 'keyboard', 'now', 'log', 'connection', 'screen', 'measure_text', 'field', 'watch', 'pad_state', 'chat_info', 'chat_query', ...facts.names, 'save_image', 'set_clipboard', 'fetch_image', 'draw_image'])]
  const vm = await createVM({ hostNames: names, host, variant: 'wasm' })
  vm.load(bundle, 'probe')
  vm.call('init', { pad_id: 'lab', platform, appearance: 'light', device_name: 'Fold', capabilities })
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
  const act = (id, value = null) => vm.call('on_action', id, value)
  return {
    vm, chat, calls, nodes, act, state, changed,
    say: (messages, thread = 'scratch') => { conversation.set({ configured: true, thread_id: thread, title: 'Jevons', running: false, messages }); changed() },
    node: (id) => nodes().find((n) => n.id === id),
    items: () => nodes().filter((n) => String(n.id).startsWith('imagemenu.item.')).map((n) => n.content.text),
    last: (name) => calls.findLast((c) => c.name === name),
    answer: (call, res) => { const fn = call.args.at(-1); vm.invoke(fn, res); vm.call('view') },
    said: () => vm.call('view') && nodes().filter((n) => n.id === 'toast' || n.id === 'sheetNoticeText').map((n) => n.text).find((t) => t),
after: (delay) => { const due = timers.filter((t) => t.delay === delay && !t.done); assert.ok(due.length, `nothing waits ${delay} s`); for (const t of due) { if (t.done) continue; t.done = true; vm.invoke(t.fn) } vm.call('view') },
    // The service has it, and says so in the way of a request (exchange.luau).
    arrived: (upload, handle) => { chat.prepare('INSERT INTO ack (id, status, result) VALUES (?, 200, ?)').run(upload.args[3], JSON.stringify({ handle })); changed() },
    revisions: () => facts.host.device_query('SELECT rev FROM thread_draft', [])[0]?.rev ?? 0,
    draft: () => facts.host.device_query('SELECT attachments FROM thread_draft', [])[0]?.attachments ?? '',
  }
}

let failures = 0
async function check(name, fn) {
  try { await fn(); console.log(`ok    ${name}`) } catch (e) {
    failures++
    console.log(`FAIL  ${name}\n      ${e && e.stack ? e.stack.split('\n').slice(0, 6).join('\n      ') : e}`)
  }
}

const SRC = '/shot.png'
const picture = (p, src = SRC, data = PNG, w = 400, h = 300) =>
  p.chat.prepare('INSERT INTO reply_image (src, hash, width, height, data) VALUES (?, ?, ?, ?, ?)').run(src, 'h' + src, w, h, data)
const reply = async (o) => {
  const p = await pad(o)
  picture(p)
  p.say([{ id: 'm1', position: 1, from: 'agent', text: `Here:\n\n![A graph](${SRC})\n` }])
  p.id = p.nodes().find((n) => n.type === 'drawing' && String(n.id).startsWith('rimg.'))?.id
  assert.ok(p.id, 'the reply drew its picture')
  return p
}

await check('the rule: a drawing that stands alone and is big enough is content; an icon, a badge, a button\'s picture are not', async () => {
  const p = await pad()
  const role = (o) => p.vm.call('role', { type: 'drawing', id: 'x', width: 200, height: 100, ops: [], ...o })
  assert.equal(role({}).on_long_press, true, 'a figure nobody told of')
  assert.equal(role({ width: 350, height: 35 }).on_long_press, true, 'a wide, low strip')
  for (const [what, o] of Object.entries({
    'an icon': { width: 24, height: 24 }, 'a finger\'s target': { width: 48, height: 48 }, 'a README badge': { width: 110, height: 20 },
    'one with no id': { id: undefined }, 'one that says so': { role: 'decor' }, 'one that follows the finger': { on_pointer: true },
    'one touches pass through': { passthrough: true },
  })) assert.equal(role(o).on_long_press, undefined, what)
  const button = p.vm.call('role', { type: 'button', id: 'b', label: 'B', content: { type: 'hstack', children: [{ type: 'drawing', id: 'x', width: 64, height: 64, ops: [] }] } })
  assert.equal(button.content.children[0].on_long_press, undefined, 'the picture in a button')
  const bubble = p.vm.call('role', { type: 'button', id: 'b', content: { type: 'vstack', children: [{ type: 'drawing', id: 'x', width: 120, height: 120, ops: [], on_tap: true }] } })
  assert.equal(bubble.content.children[0].on_long_press, true, 'a picture with its own tap, in the bubble that is a button')
})

await check('a picture in a reply, held, offers three items that stand apart, whole', async () => {
  const p = await reply()
  assert.equal(p.node(p.id).on_long_press, true)
  assert.deepEqual(p.items(), [])
  p.act(p.id + '.long_press')
  assert.deepEqual(p.items(), ['Save to photos', 'Copy', 'Attach to message'])
  const column = p.nodes().find((n) => n.children?.some?.((c) => c?.id === 'imagemenu.item.save'))
  assert.ok(column.spacing >= 16)
  for (const b of column.children) assert.ok(b.min_height >= 48 && b.content.type === 'text' && b.content.lines === undefined && b.title === undefined)
  p.act('imagemenu.dismiss')
  assert.deepEqual(p.items(), [])
  assert.equal(p.calls.filter((c) => c.name !== 'request').length, 0, 'looking at the menu does nothing')
})

await check('save hands the picture itself to the host, and says how it went either way', async () => {
  const p = await reply()
  p.act(p.id + '.long_press')
  p.act('imagemenu.item.save')
  assert.deepEqual(p.items(), [], 'the menu goes')
  const { args: [media] } = p.last('save_image')
  assert.equal(media.data, PNG)
  assert.equal(media.mime, 'image/png')
  p.answer(p.last('save_image'), { saved: true })
  assert.match(p.said(), /Saved to your photos/)
  p.act(p.id + '.long_press')
  p.act('imagemenu.item.save')
  p.answer(p.last('save_image'), { error: 'denied' })
  assert.match(p.said(), /Not saved.*Allow it in Settings/)
})

await check('copy says so, and why not', async () => {
  const p = await reply()
  p.act(p.id + '.long_press')
  p.act('imagemenu.item.copy')
  assert.equal(p.last('set_clipboard').args[0].image.data, PNG)
  p.answer(p.last('set_clipboard'), { ok: true })
  assert.match(p.said(), /Image copied/)
  p.act(p.id + '.long_press')
  p.act('imagemenu.item.copy')
  p.answer(p.last('set_clipboard'), { error: 'too_large' })
  assert.match(p.said(), /Not copied: the image is too large/)
})

await check('attach puts the picture on the message, which is the draft\'s row', async () => {
  const p = await reply()
  p.act(p.id + '.long_press')
  p.act('imagemenu.item.attach')
  const upload = p.last('request')
  assert.equal(upload.args[1], '/v1/thread/attachment')
  assert.equal(upload.args[2].data, PNG)
  p.arrived(upload, HASH)
  assert.ok(p.draft().includes(HASH), p.draft())
  // On the message now: held there, it is not offered to it again.
  const tile = p.nodes().find((n) => String(n.id).startsWith('chat.staged.'))
  p.act(tile.id + '.long_press')
  assert.deepEqual(p.items(), ['Save to photos', 'Copy'])
  p.act('imagemenu.item.copy')
  assert.equal(p.last('fetch_image').args[0], '/v1/thread/attachment?handle=' + HASH, 'the whole picture, not its tile')
})

await check('a picture the owner sent has the menu too, and hands over what was sent', async () => {
  const p = await pad()
  p.say([{ id: 'm1', message_id: 'm1', position: 1, from: 'owner', text: 'Look', images: 1, pictures: [HASH + '#10,20,300,200'] }])
  const sent = p.nodes().find((n) => String(n.id).startsWith('chat.picture.'))
  assert.equal(sent?.on_long_press, true, JSON.stringify(sent))
  p.act(sent.id + '.long_press')
  assert.deepEqual(p.items(), ['Save to photos', 'Copy', 'Attach to message'])
  p.act('imagemenu.item.save')
  assert.equal(p.last('fetch_image').args[0], '/v1/thread/attachment?crop=10,20,300,200&handle=' + HASH)
})

await check('a sent picture attached again is written with its crop at once', async () => {
  const p = await pad()
  p.say([{ id: 'm1', message_id: 'm1', position: 1, from: 'owner', text: 'Look', images: 1, pictures: [HASH + '#10,20,300,200'] }])
  p.act(p.nodes().find((n) => String(n.id).startsWith('chat.picture.')).id + '.long_press')
  const before = p.revisions()
  p.act('imagemenu.item.attach')
  assert.equal(p.draft(), HASH + '#10,20,300,200')
  assert.equal(p.revisions(), before + 1, 'no revision between holds the whole picture')
})

await check('attach goes to the conversation the menu was opened in, or says that it changed', async () => {
  const chart = async () => {
    const p = await pad()
    p.say([])
    p.chat.prepare("INSERT INTO machine_status (machine, revision) VALUES ('mac', 1)").run()
    p.chat.prepare("INSERT INTO machine_sample (machine, start, seconds, cpu, gpu, net, disk_io, mem) VALUES ('mac', ?, 60, 30, 5, 1, 2, 50)").run(p.state.now - 600)
    for (const [m, v] of [['cpu', 40], ['mem', 55], ['storage_internal', 70], ['disk_io', 3]]) p.chat.prepare("INSERT INTO machine_metric (machine, metric, value) VALUES ('mac', ?, ?)").run(m, v)
    p.state.now += 10
    p.changed()
    p.act('machine.open')
    p.changed()
    p.act('machine.history.long_press')
    assert.equal(p.items().length, 3)
    return p
  }
  // While the menu is up.
  let p = await chart()
  p.say([], 'elsewhere')
  p.act('imagemenu.item.attach')
  assert.match(p.said() ?? '', /Not attached: the conversation changed/)
  assert.equal(p.last('draw_image'), undefined)
  // While the picture is made.
  p = await chart()
  p.act('imagemenu.item.attach')
  p.say([], 'elsewhere')
  p.answer(p.last('draw_image'), { image: { data: PNG, mime: 'image/png' } })
  assert.equal(p.last('request'), undefined, 'not on the other conversation\'s message')
  assert.match(p.said() ?? '', /Not attached: the conversation changed/)
  // One the service has already.
  p = await pad()
  p.say([{ id: 'm1', message_id: 'm1', position: 1, from: 'owner', text: 'Look', images: 1, pictures: [HASH] }])
  p.act(p.nodes().find((n) => String(n.id).startsWith('chat.picture.')).id + '.long_press')
  p.say([], 'elsewhere')
  p.act('imagemenu.item.attach')
  assert.equal(p.draft(), '')
  assert.match(p.said() ?? '', /Not attached: the conversation changed/)
})

await check('a picture that is slow says so, one that never comes is said, and a late one does nothing', async () => {
  const p = await reply()
  p.act(p.id + '.long_press')
  p.act('imagemenu.item.attach')
  p.arrived(p.last('request'), HASH)
  const tile = p.nodes().find((n) => String(n.id).startsWith('chat.staged.')).id
  p.act(tile + '.long_press')
  p.act('imagemenu.item.save')
  p.after(1)
  assert.match(p.said(), /Getting the image/)
  p.after(40)
  assert.match(p.said(), /Not saved: the image didn’t arrive/)
  p.answer(p.last('fetch_image'), { image: { data: JPEG, mime: 'image/jpeg' } })
  assert.equal(p.last('save_image'), undefined)
})

await check('the picture opened whole, held still, has the menu; a pinch or a drag does not', async () => {
  const p = await reply()
  p.act(p.id)
  p.vm.call('view')
  const touch = (phase, x, y = 0.5) => p.act('crop.canvas', { phase, x, y })
  // Held on the dark round the picture: nothing is held.
  touch('began', 0.5, 0.01)
  assert.throws(() => p.after(0.5), /nothing waits/)
  touch('ended', 0.5, 0.01)
  assert.deepEqual(p.items(), [])
  touch('began', 0.5)
  touch('moved', 0.8)
  p.after(0.5)
  touch('ended', 0.8)
  assert.deepEqual(p.items(), [])
  touch('began', 0.5)
  p.after(0.5)
  assert.deepEqual(p.items(), ['Save to photos', 'Copy', 'Attach to message'])
  p.act('imagemenu.item.save')
  p.answer(p.last('save_image'), { saved: true })
  assert.match(p.said(), /Saved/, 'said over the picture\'s own screen')
  touch('ended', 0.5)
  touch('began', 0.5)
  p.after(0.5)
  p.act('imagemenu.item.attach')
  assert.equal(p.node('crop.canvas'), undefined, 'the message is in view')
  assert.equal(p.last('request').args[1], '/v1/thread/attachment')
})

await check('the Mac\'s chart is a picture with its title and legend, made from its display list', async () => {
  const p = await pad()
  p.say([])
  p.chat.prepare("INSERT INTO machine_status (machine, revision) VALUES ('mac', 1)").run()
  p.chat.prepare("INSERT INTO machine_sample (machine, start, seconds, cpu, gpu, net, disk_io, mem) VALUES ('mac', ?, 60, 30, 5, 1, 2, 50)").run(p.state.now - 600)
  for (const [m, v] of [['cpu', 40], ['mem', 55], ['storage_internal', 70], ['disk_io', 3]]) p.chat.prepare("INSERT INTO machine_metric (machine, metric, value) VALUES ('mac', ?, ?)").run(m, v)
  p.state.now += 10
  p.changed()
  p.act('machine.open')
  p.changed()
  assert.notEqual(p.node('machine.open')?.on_long_press, true, 'the meter in the bar is a button')
  const chart = p.node('machine.history')
  assert.equal(chart?.on_long_press, true)
  p.act('machine.history.long_press')
  assert.equal(p.items().length, 3)
  assert.ok(p.node('machinePanel'), 'the panel stays under the menu')
  p.act('imagemenu.item.save')
  const spec = p.last('draw_image').args[0]
  const words = JSON.stringify(spec.ops)
  for (const w of ['Mac, last week', 'CPU', '40%']) assert.ok(words.includes(w), w)
  // A series with no line says why in the picture too.
  assert.ok(words.includes('No line: no history for it.'))
  assert.ok(spec.height > chart.height && spec.background)
  p.answer(p.last('draw_image'), { image: { data: PNG, mime: 'image/png' } })
  assert.equal(p.last('save_image').args[0].data, PNG)
  p.answer(p.last('save_image'), { saved: true })
  p.act('machine.history.long_press')
  p.act('imagemenu.item.attach')
  assert.equal(p.node('machinePanel'), undefined, 'the panel goes, so the message shows')
  p.answer(p.last('draw_image'), { image: { data: PNG, mime: 'image/png' } })
  assert.equal(p.last('request').args[1], '/v1/thread/attachment')
})

await check('an app from before says it needs a newer one', async () => {
  const p = await reply({ capabilities: { chat_replica: true, clipboard_write: true, drawing_images: true } })
  p.act(p.id + '.long_press')
  p.act('imagemenu.item.save')
  assert.match(p.said(), /Not saved: this needs a newer version of the app/)
})

if (failures) { console.log(`FAILED (${failures})`); process.exit(1) }
