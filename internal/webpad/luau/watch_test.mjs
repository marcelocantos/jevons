// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// Camera watch (watch.luau, docs/design/camera-watch.md): the camera left
// watching a screen. The module keeps one picture, the latest, as rows; it
// takes a new one only when the coarse grid the host hands over says the
// picture changed, and stops by itself. The host here is a camera whose
// grid, words and failures the test sets.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'

const source = (name) => readFileSync(new URL(`../../padmod/bundle/${name}.luau`, import.meta.url), 'utf8')

const CELLS = 32 * 24
const flat = (v) => v.toString(16).padStart(2, '0').repeat(CELLS)
// A grid with `n` of its cells brighter by `by`.
const marked = (n, by = 80, of = 60) => (of + by).toString(16).padStart(2, '0').repeat(n) + of.toString(16).padStart(2, '0').repeat(CELLS - n)
const line = (text, x, y) => ({ text, x, y, width: 10 * text.length, height: 20 })

async function boot({ permission = 'granted', capabilities = 'camera_view = true, camera_text = true, permission = true, open = true', seed = null } = {}) {
  const db = new DatabaseSync(':memory:')
  const rowsOf = (sql, args) => db.prepare(sql).all(...(Array.isArray(args) ? args : [])).map((row) => ({ ...row }))
  const h = { db, now: 1000, timers: new Map(), next: 0, frames: [], grid: flat(60), lines: [line('BIOS', 10, 10)], awake: null, requests: 0, settings: 0, asked: 0, permission, fail: false }
  const host = (name, args) => {
    if (name === 'after') { h.timers.set(++h.next, args[1]); return h.next }
    if (name === 'cancel') { h.timers.delete(args[0]); return null }
    if (name === 'now') return h.now
    if (name === 'event' || name === 'invalidate') return null
    if (name === 'request_id') return `0000-${++h.requests}`
    if (name === 'screen') return { width: 800, height: 900 }
    if (name === 'system_ui') { if (args[0] && 'keep_awake' in args[0]) h.awake = args[0].keep_awake; return { keep_awake: h.awake } }
    if (name === 'permission') { h.asked += 1; if (h.deferPermission && args[1]?.request) { h.pendingPermission = args[2]; return null }; vm.invoke(args[2], { state: h.permission }); return h.permission }
    if (name === 'open') { h.settings += 1; return true }
    if (name === 'camera_frame') {
      const [options, cb] = args
      h.frames.push({ ...options })
      if (h.dropFrame) return null
      if (h.fail) { vm.invoke(cb, { error: 'The camera stopped.' }); return null }
      const out = { grid: h.grid, grid_width: 32, grid_height: 24, zoom: 1 }
      if (options.image) Object.assign(out, { data: '/9j/' + 'A'.repeat(40), mime: 'image/jpeg', bytes: 30, width: 1152, height: 864 })
      if (options.text) out.lines = h.lines
      vm.invoke(cb, out)
      return null
    }
    if (name === 'device_schema') {
      for (const ddl of args[0]) db.exec(String(ddl).replace(/^CREATE TABLE /, 'CREATE TABLE IF NOT EXISTS '))
      // Rows a run before this one left.
      if (seed) { seed(db); seed = null }
      return true
    }
    if (name === 'device_exec') {
      if (h.rejectWrite?.(args[0])) throw new Error('storage unavailable')
      return db.prepare(args[0]).run(...(Array.isArray(args[1]) ? args[1] : [])).changes
    }
    if (name === 'device_query') return rowsOf(args[0], args[1])
    throw new Error('unexpected host.' + name)
  }
  const vm = await createVM({
    hostNames: ['after', 'cancel', 'now', 'event', 'invalidate', 'request_id', 'screen', 'system_ui', 'permission', 'open', 'camera_frame', 'device_schema', 'device_exec', 'device_query'],
    host,
  })
  vm.load({
    system: source('system'), state: source('state'), json: source('json'), clock: source('clock'), facts: source('facts'), watch: source('watch'),
    probe: `
local system = require("system")
system.init({ platform = "android", capabilities = { ${capabilities} } }, "com.canticode.jevons")
local watch = require("watch")
local S = require("state")
S.chat = { thread_id = "mcp:thread-1", title = "PC setup", attach_open = true }
return {
  tap = function(id, value) return watch.action(id, value, "gesture") end,
  simulated = function(id, value) return watch.action(id, value, "voice") end,
  shown = function(value) if watch.shown then watch.shown(value) end end,
  sheet = function() return watch.sheet() end,
  on = function() return watch.on() end,
  open = function() return watch.is_open() end,
  lifecycle = function(state) watch.lifecycle(state) end,
  restore = function() watch.restore() end,
  choice = function() local id, title = watch.choice(); return { id = id, title = title } end,
  attach = function() return S.chat.attach_open == true end,
  layout = function(lines) return watch.layout(lines) end,
  differently = function(a, b) return watch.reads_differently(a, b) end,
  link = function(rest, by)
    local t = watch.link(rest, by, "📷", function(id) watch.action(id, nil) end)
    if not t then return nil end
    local did, said
    if t.act then did, said = t.act() end
    return { label = t.label, address = t.address, refuse = t.refuse, settled = t.settled, did = did, said = said, way = t.way }
  end,
}`,
  }, 'probe')
  h.vm = vm
  // One second passes and the timers due fire, as the host's would.
  h.tick = (seconds = 1) => {
    for (let i = 0; i < seconds; i++) {
      h.now += 1
      for (const [id, fn] of [...h.timers]) { h.timers.delete(id); vm.invoke(fn) }
    }
  }
  h.watch = () => ({ ...db.prepare("SELECT * FROM camera_watch WHERE name = 'watch'").get() })
  h.frame = () => db.prepare("SELECT frame, seq, changes AS change, score, captured_at, width, height, bytes, mime, text, text_read, image FROM camera_watch WHERE name = 'watch' AND frame != ''").get()
  h.start = () => {
    vm.call('tap', 'watch.open')
    vm.call('shown', true)
    vm.call('tap', 'watch.start')
    vm.call('tap', 'watch.camera.ready', { zoom: 1, zoom_max: 8 })
  }
  return h
}

const walk = (node, fn) => {
  if (Array.isArray(node)) return node.forEach((n) => walk(n, fn))
  if (node && typeof node === 'object') { fn(node); walk(Array.isArray(node.children) ? node.children : node.children && Object.values(node.children), fn) }
}
const nodes = (tree, type) => { const out = []; walk(tree, (n) => { if (n.type === type) out.push(n) }); return out }
const texts = (tree) => nodes(tree, 'text').map((n) => n.text)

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

await check('the attach row offers the watch only where the host can show its camera', async () => {
  const h = await boot()
  assert.deepEqual(h.vm.call('choice'), { id: 'watch.open', title: 'Watch a screen' })
  const none = await boot({ capabilities: 'permission = true' })
  assert.deepEqual(none.vm.call('choice') ?? {}, {})
  assert.equal(none.vm.call('link', '', 'link') ?? null, null)
})

await check('the owner sees who can look before a Start tap, and the camera starts only then', async () => {
  const h = await boot()
  h.vm.call('tap', 'watch.open')
  assert.equal(h.vm.call('attach'), false, 'the attach row is put away')
  h.vm.call('shown', true)
  assert.equal(h.asked, 0)
  assert.ok(texts(h.vm.call('sheet').node).some(t => t.includes('Stopping withdraws the shared picture.')))
  h.vm.call('tap', 'watch.start')
  assert.equal(h.asked, 1)
  assert.equal(h.vm.call('on'), true)
  assert.equal(h.awake, true)
  const sheet = h.vm.call('sheet')
  assert.equal(sheet.id, 'watch')
  assert.equal(nodes(sheet.node, 'camera').length, 1)
  assert.ok(texts(sheet.node).some((t) => t.includes('Watching.') && t.includes('PC setup')), 'a plain sign that the camera is watching')
  assert.ok(nodes(sheet.node, 'button').some((b) => b.id === 'watch.stop' && b.min_height >= 44 && !b.role))
  const w = h.watch()
  assert.equal(w.state, 'on')
  assert.equal(w.thread, 'thread-1')
  assert.ok(w.session.startsWith('w') && w.started_at > 0 && w.ended_at === 0)
  // No picture is asked for until the camera says it is ready.
  h.tick(3)
  assert.equal(h.frames.length, 0)
})

await check('a watch keeps its first picture at once: its id, the words laid out as on the screen, and the JPEG', async () => {
  const h = await boot()
  h.lines = [line('Enabled', 400, 52), line('Secure Boot', 10, 50), line('Main', 10, 10), line('Disabled', 400, 91), line('SVM Mode', 10, 90)]
  h.start()
  h.tick()
  const f = h.frame()
  assert.equal(f.frame, h.watch().session + '/1')
  assert.equal(f.seq, 1)
  assert.equal(f.change, 1)
  assert.equal(f.text, 'Main\nSecure Boot   Enabled\nSVM Mode   Disabled')
  assert.equal(f.text_read, 1)
  assert.equal(f.mime, 'image/jpeg')
  assert.equal(f.width, 1152)
  assert.ok(f.image.startsWith('/9j/') && f.captured_at > 0)
  assert.equal(h.watch().changes, 1)
  assert.deepEqual(h.frames.at(-1), { image: true, text: true, max_pixels: 1000000, quality: 70 })
})

await check('an unchanging picture is compared once a second and never taken again', async () => {
  const h = await boot()
  h.start()
  h.tick(40)
  assert.equal(h.frame().seq, 1)
  assert.equal(h.frames.filter((f) => f.image).length, 1)
  const samples = h.frames.filter((f) => !f.image).length
  assert.ok(samples >= 38 && samples <= 41, `one comparison a second, not ${samples} in 40 s`)
})

await check('the camera’s exposure drifting is not a change', async () => {
  const h = await boot()
  h.start()
  h.tick(5)
  h.grid = flat(90)
  h.tick(30)
  assert.equal(h.frame().seq, 1)
})

await check('a changed picture is taken once it has settled, counted, and scored by how much of it differed', async () => {
  const h = await boot()
  h.start()
  h.tick(5)
  h.grid = marked(96)
  h.lines = [line('Installing', 10, 10)]
  h.tick(1)
  assert.equal(h.frame().seq, 1, 'not on the sample that first sees it: the screen may be mid-draw')
  h.tick(2)
  const f = h.frame()
  assert.equal(f.seq, 2)
  assert.equal(f.change, 2)
  assert.ok(Math.abs(f.score - 96 / CELLS) < 0.001, `score ${f.score}`)
  assert.equal(f.text, 'Installing')
  assert.equal(h.watch().changes, 2)
  h.tick(30)
  assert.equal(h.frame().seq, 2, 'and not again while it stays as it is')
})

await check('a picture that never settles is still taken, a few seconds apart at most', async () => {
  const h = await boot()
  h.start()
  h.tick(4)
  for (let i = 0; i < 30; i++) {
    h.grid = marked(100 + (i % 2) * 200, 80 + (i % 3) * 30)
    h.tick(1)
  }
  const taken = h.frames.filter((f) => f.image).length
  assert.ok(taken >= 4 && taken <= 11, `${taken} pictures in 30 s of a moving picture`)
})

await check('a little change (a counter) refreshes the picture after a quarter of a minute, and counts only when the words differ', async () => {
  const h = await boot()
  h.lines = [line('Copying files', 10, 10), line('47 percent', 10, 40), line('Do not turn off', 10, 70)]
  h.start()
  h.tick(3)
  h.grid = marked(6)
  h.tick(8)
  assert.equal(h.frame().seq, 1, 'not yet')
  h.tick(10)
  assert.equal(h.frame().seq, 2)
  assert.equal(h.watch().changes, 1, 'one line differing is a reading’s wobble')
  h.lines = [line('Copying files', 10, 10), line('93 percent', 10, 40), line('Almost done', 10, 70)]
  h.grid = marked(12)
  h.tick(18)
  assert.equal(h.frame().seq, 3)
  assert.equal(h.watch().changes, 2)
})

await check('Stop ends it: the row says off and by whom, the screen may sleep, nothing more is asked of the camera', async () => {
  const h = await boot()
  h.start()
  h.tick(2)
  h.vm.call('tap', 'watch.stop')
  assert.equal(h.vm.call('on'), false)
  assert.equal(h.awake, false)
  const w = h.watch()
  assert.equal(w.state, 'off')
  assert.equal(w.ended_by, 'owner')
  assert.ok(w.ended_at > 0)
  const asked = h.frames.length
  h.tick(10)
  assert.equal(h.frames.length, asked)
  assert.equal(h.timers.size, 0, 'no timer runs for a watch that is off')
  const sheet = h.vm.call('sheet')
  assert.equal(nodes(sheet.node, 'camera').length, 0)
  assert.ok(nodes(sheet.node, 'button').some((b) => b.id === 'watch.start'))
})

await check('closing the sheet, leaving the app and a failed camera each end it and say why', async () => {
  const closed = await boot()
  closed.start()
  closed.vm.call('tap', 'watch.dismiss')
  assert.equal(closed.vm.call('open'), false)
  assert.equal(closed.watch().ended_by, 'closed')

  const left = await boot()
  left.start()
  left.vm.call('lifecycle', 'inactive')
  assert.equal(left.vm.call('on'), true, 'the system’s own prompt over the app is not leaving it')
  left.vm.call('lifecycle', 'background')
  assert.equal(left.watch().ended_by, 'background')
  assert.equal(left.awake, false)
  assert.ok(texts(left.vm.call('sheet').node).includes('Stopped: Jevons was no longer in front.'))

  const broke = await boot()
  broke.start()
  broke.vm.call('tap', 'watch.camera.failed', 'Another app took the camera.')
  assert.equal(broke.watch().ended_by, 'camera')
  assert.ok(texts(broke.vm.call('sheet').node).includes('Another app took the camera.'))
})

await check('ten minutes of an unchanging picture ends the watch', async () => {
  const h = await boot()
  h.start()
  h.tick(590)
  assert.equal(h.vm.call('on'), true)
  h.tick(15)
  assert.equal(h.vm.call('on'), false)
  assert.equal(h.watch().ended_by, 'idle')
  assert.equal(h.awake, false)
  assert.ok(texts(h.vm.call('sheet').node).includes('Stopped: the picture did not change for ten minutes.'))
})

await check('the camera refused: nothing starts, and a blocked camera offers Settings', async () => {
  const h = await boot({ permission: 'blocked' })
  h.start()
  assert.equal(h.vm.call('on'), false)
  const sheet = h.vm.call('sheet')
  assert.equal(nodes(sheet.node, 'camera').length, 0)
  assert.ok(texts(sheet.node).some((t) => t.includes('not allowed to use the camera')))
  h.vm.call('tap', 'watch.settings')
  assert.equal(h.settings, 1)
})

await check('a pinch’s zoom is kept in the row, drawn back into the camera, and the next picture is taken anew', async () => {
  const h = await boot()
  h.start()
  h.tick(2)
  h.vm.call('tap', 'watch.camera.zoom', 2.4567)
  assert.equal(h.watch().zoom, 2.46)
  assert.equal(nodes(h.vm.call('sheet').node, 'camera')[0].zoom, 2.46)
  assert.ok(texts(h.vm.call('sheet').node).some((t) => t.startsWith('Zoom 2.5×')))
  h.tick(2)
  assert.equal(h.frame().seq, 2, 'what the camera frames changed, so the picture is taken again')
})

await check('a restart: the zoom is kept, and a watch that was on is off and says so; the camera does not start by itself', async () => {
  const h = await boot()
  h.start()
  h.vm.call('tap', 'watch.camera.zoom', 3)
  const w = h.watch()
  assert.equal(w.zoom, 3)
  // The same row under a new run of the module.
  const fresh = await boot({ seed: (db) => {
    db.prepare("INSERT INTO camera_watch(name, session, state, thread, started_at, zoom, changes, at, frame, text, image) VALUES('watch', ?, 'on', ?, ?, ?, ?, ?, 'old', 'BIOS', 'base64')")
      .run(w.session, w.thread, w.started_at, w.zoom, w.changes, w.at)
    db.exec("INSERT INTO camera_frame(name, frame, session, seq, captured_at, text, image) VALUES('latest', 'legacy/1', 'legacy', 1, 1, 'setup', 'base64')")
  } })
  fresh.vm.call('tap', 'watch.open')
  assert.equal(fresh.vm.call('on'), false)
  assert.equal(fresh.watch().state, 'off')
  assert.equal(fresh.watch().ended_by, 'restart')
  assert.equal(fresh.watch().image, '')
  assert.equal(fresh.watch().text, '')
  assert.equal(fresh.db.prepare("SELECT count(*) AS count FROM camera_frame").get().count, 0)
  assert.equal(fresh.watch().zoom, 3)
  assert.equal(fresh.asked, 0)
  assert.ok(texts(fresh.vm.call('sheet').node).includes('Stopped: Jevons restarted.'))
  fresh.start()
  assert.equal(nodes(fresh.vm.call('sheet').node, 'camera')[0].zoom, 3)
})

await check('links: watch opens the sheet without the camera; watch/on is the owner’s tap only; watch/off is anyone’s', async () => {
  const h = await boot()
  const place = h.vm.call('link', '', 'agent')
  assert.equal(place.label, 'Camera watch')
  assert.equal(place.did, true)
  assert.equal(h.vm.call('open'), true)
  assert.equal(h.vm.call('on'), false)
  assert.equal(h.asked, 0, 'no camera, no prompt: an agent only opened the sheet')
  h.vm.call('shown', true)
  assert.equal(nodes(h.vm.call('sheet').node, 'button').find(b => b.id === 'watch.start').disabled, true)
  h.vm.call('tap', 'watch.start')
  assert.equal(h.asked, 0, 'a tap before the disclosure has been visible for a second is refused')
  h.tick()
  assert.equal(nodes(h.vm.call('sheet').node, 'button').find(b => b.id === 'watch.start').disabled, false)
  const refused = h.vm.call('link', 'on', 'agent')
  assert.ok(refused.refuse.includes('Only the owner’s tap'))
  assert.equal(h.vm.call('on'), false)
  assert.equal(h.vm.call('link', 'off', 'agent').settled, true)
  const on = h.vm.call('link', 'on', 'link')
  assert.equal(on.label, 'Camera watch: start…')
  assert.equal(h.vm.call('on'), false)
  h.start()
  assert.equal(h.vm.call('link', 'on', 'link').settled, true)
  const off = h.vm.call('link', 'off', 'agent')
  assert.equal(off.did, true)
  assert.equal(h.watch().ended_by, 'agent')
  assert.equal(h.vm.call('link', 'sideways', 'link') ?? null, null)
})

await check('words differ by more than a reading’s wobble: two rows, or a tenth of them', async () => {
  const h = await boot()
  assert.equal(h.vm.call('differently', 'a\nb\nc', 'a\nb\nd'), false)
  assert.equal(h.vm.call('differently', 'a\nb\nc', 'a\nx\ny'), true)
  assert.equal(h.vm.call('differently', '', 'a\nb'), true)
  assert.equal(h.vm.call('layout', null), '')
})

await check('a spoken or synthetic Start is refused at the action boundary', async () => {
  const h = await boot()
  h.vm.call('tap', 'watch.open')
  h.vm.call('shown', true)
  h.vm.call('simulated', 'watch.start')
  assert.equal(h.asked, 0)
  assert.equal(h.vm.call('on'), false)
})

await check('a permission reply belongs only to the start which asked for it', async () => {
  for (const leave of ['background', 'dismiss', 'covered']) {
    const h = await boot()
    h.deferPermission = true
    h.vm.call('tap', 'watch.open')
    h.vm.call('shown', true)
    h.vm.call('tap', 'watch.start')
    const permission = h.pendingPermission
    assert.ok(permission, leave)
    if (leave === 'background') {
      h.vm.call('lifecycle', 'background')
      h.vm.call('lifecycle', 'active')
    } else if (leave === 'dismiss') {
      h.vm.call('tap', 'watch.dismiss')
      h.vm.call('tap', 'watch.open')
    } else {
      h.vm.call('shown', false)
    }
    h.vm.call('shown', true)
    h.vm.invoke(permission, { state: 'granted' })
    assert.equal(h.vm.call('on'), false, leave)
  }
})

await check('a covering sheet ends the watch, while a rebuild leaves it running', async () => {
  const h = await boot()
  h.start()
  h.tick()
  h.vm.call('shown', true)
  assert.equal(h.vm.call('on'), true)
  h.vm.call('shown', false)
  h.vm.call('shown', true)
  assert.equal(h.vm.call('on'), false)
  assert.equal(h.frame(), undefined)
})

await check('an idle watch without a first picture still ends', async () => {
  const h = await boot()
  h.start()
  h.fail = true
  h.tick(601)
  assert.equal(h.vm.call('on'), false)
})

await check('there is only one outstanding sample, and a hung capture ends visibly', async () => {
  const h = await boot()
  h.start()
  h.dropFrame = true
  h.tick(4)
  assert.equal(h.frames.length, 1)
  h.tick(60)
  assert.equal(h.vm.call('on'), false)
  assert.ok(texts(h.vm.call('sheet').node).some(t => t.includes('did not answer')))
})

await check('a failed picture write leaves the count and comparison free to try again', async () => {
  const h = await boot()
  h.start()
  h.rejectWrite = sql => sql.includes("SET frame =")
  h.tick()
  assert.equal(h.watch().changes, 0)
  assert.ok(texts(h.vm.call('sheet').node).some(t => t.includes('could not be kept')))
  h.rejectWrite = null
  h.tick()
  assert.equal(h.frame().seq, 1)
  assert.equal(h.watch().changes, 1)
})

await check('Done withdraws the current picture', async () => {
  const h = await boot()
  h.start()
  h.tick()
  assert.ok(h.frame()?.image)
  h.vm.call('tap', 'watch.done')
  assert.equal(h.frame(), undefined)
})

await check('a failed stop write is visible and withdrawal resumes when storage returns', async () => {
  const h = await boot()
  h.start()
  h.tick()
  h.rejectWrite = sql => sql.includes("state = 'off'")
  h.vm.call('tap', 'watch.stop')
  assert.equal(h.vm.call('on'), false)
  assert.equal(h.awake, false)
  assert.ok(texts(h.vm.call('sheet').node).some(t => t.includes('could not withdraw')))
  h.tick(10)
  h.rejectWrite = null
  h.tick(5)
  assert.equal(h.watch().state, 'off')
  assert.equal(h.frame(), undefined)
})

await check('returning from Settings refreshes a blocked permission without starting', async () => {
  const h = await boot({ permission: 'blocked' })
  h.start()
  h.vm.call('tap', 'watch.settings')
  h.vm.call('lifecycle', 'background')
  h.permission = 'granted'
  h.vm.call('lifecycle', 'active')
  assert.equal(h.vm.call('on'), false)
  assert.ok(nodes(h.vm.call('sheet').node, 'button').some(b => b.id === 'watch.start'))
})

await check('an OCR failure is visible while sharing the picture', async () => {
  const h = await boot()
  h.start()
  h.lines = null
  h.tick()
  assert.equal(h.frame().text_read, 0)
  assert.ok(texts(h.vm.call('sheet').node).some(t => t.includes('could not read text')))
})

if (failed) {
  console.log(`${failed} failed`)
  process.exit(1)
}
