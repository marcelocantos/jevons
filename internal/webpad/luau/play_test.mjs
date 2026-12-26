// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// Play (play.luau): the games the Mac's spyder streams, shown only on a
// device the service lists them for. A tap writes one request naming the
// game, never a device; what is drawn under the game is the service's
// answer, a failure with what to do in red.

import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'

const source = (name) => readFileSync(new URL(`../../padmod/bundle/${name}.luau`, import.meta.url), 'utf8')

const CHAT_DDL = `CREATE TABLE play_game (pk INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, orientation TEXT NOT NULL);
CREATE TABLE play_status (pk INTEGER PRIMARY KEY, problem TEXT NOT NULL, at INTEGER NOT NULL);
CREATE TABLE play_launch (pk INTEGER PRIMARY KEY, request TEXT NOT NULL UNIQUE, game TEXT NOT NULL, state TEXT NOT NULL, problem TEXT NOT NULL, at INTEGER NOT NULL);`

const bundleDir = new URL('../../padmod/bundle/', import.meta.url)
const bundle = Object.fromEntries(readdirSync(bundleDir).filter((f) => f.endsWith('.luau'))
  .map((f) => [f.slice(0, -5), readFileSync(new URL(f, bundleDir), 'utf8')]))

// The system's packages as a device has them: { id: { version, code, installer, updated } }.
async function boot({ chatTables = true, platform = 'android', packages = {}, schemes = [], openError = null, box = true, width = 400 } = {}) {
  const system = { packages: { ...packages }, opened: [], watched: [], icons: [], fail: {}, schemes: [...schemes], width }
  const dbs = { device: new DatabaseSync(':memory:'), chat: new DatabaseSync(':memory:') }
  if (chatTables) dbs.chat.exec(CHAT_DDL)
  const rowsOf = (db, sql, args) => db.prepare(sql).all(...(Array.isArray(args) ? args : [])).map((row) => ({ ...row }))
  let requests = 0
  const pending = []
  const host = (name, args) => {
    if (name === 'after') { if (args[0] === 0) pending.push(args[1]); return 1 }
    if (name === 'cancel') return null
    if (name === 'now') return 1_800_000_000
    if (name === 'event' || name === 'invalidate') return null
    if (name === 'request_id') return `0000-${++requests}`
    if (name === 'device_schema') {
      for (const ddl of args[0]) dbs.device.exec(String(ddl).replace(/^CREATE TABLE /, 'CREATE TABLE IF NOT EXISTS '))
      return true
    }
    if (name === system.fail.host) throw new Error('storage broke')
    if (name === 'device_exec' && system.fail.writes) throw new Error('disk full')
    if (name === 'chat_query' && system.fail.chat && String(args[0]).includes(system.fail.chat)) throw new Error('replica busy')
    if (name === 'device_exec') return dbs.device.prepare(args[0]).run(...(Array.isArray(args[1]) ? args[1] : [])).changes
    if (name === 'device_query') return rowsOf(dbs.device, args[0], args[1])
    if (name === 'chat_query') return rowsOf(dbs.chat, args[0], args[1])
    if (name === 'packages') return Object.fromEntries(args[0].filter((p) => p in system.packages).map((p) => [p, system.packages[p]]))
    if (name === 'app_icon') { system.icons.push(args[0]); return 'iVBORw0KGgo=' }
    if (name === 'can_open') return platform === 'android' ? args[0].package in system.packages : system.schemes.includes(args[0])
    if (name === 'open') { system.opened.push(args[0]); if (args[1] !== undefined) pending.push([args[1], openError ? { error: openError } : { ok: true }]); return null }
    if (name === 'watch') { system.watched.push(args.join(' ')); return true }
    if (name === 'screen') return { width: system.width, height: 900 }
    if (name === 'field') return null
    throw new Error('unexpected host.' + name)
  }
  const vm = await createVM({
    hostNames: ['after', 'cancel', 'now', 'event', 'invalidate', 'request_id', 'chat_query', 'device_schema', 'device_exec', 'device_query', 'can_open', 'open', 'watch', 'field', 'screen', ...(platform === 'android' ? ['packages', 'app_icon'] : [])],
    host,
  })
  vm.load({ ...bundle, probe: `
local play = require("play")
local S = require("state")
local linkmenu = require("linkmenu")
local system = require("system")
local inserted
require("deeplink").kind("game", play.link)
require("deeplink").kind("play", function(rest) return play.place_link(rest, function() end) end)
return {
  init = function(platform, box)
    S.platform = platform
    system.init({ platform = platform, capabilities = { watch = true, open = true } }, "com.canticode.jevons")
    if box then linkmenu.box = { ready = function() return true end, insert = function(text) inserted = text return true end } end
    play.watch()
  end,
  read = function() play.read() end,
  button = function() return play.button(44, 44) end,
  open = function() return play.action("play.open", nil) end,
  sheet = function() play.read(); return play.sheet() end,
  view_fact = play.view_place,
  restore_view = play.restore,
  tap = function(id) return play.action(id, nil) end,
  start = function(name) local ok, said = play.start(name); return { ok = ok, said = said } end,
  toast = function() return S.toast and S.toast.text end,
  scan = function() play.scan() end,
  link = function(id) local t = play.link(id, "link") if not t then return nil end return { label = t.label, address = t.address, glyph = t.glyph } end,
  follow = function(id) play.link(id, "link").act("link") end,
  hold = function(url) linkmenu.open({ url }) end,
  menu = function(id) return linkmenu.action(id, nil) end,
  written = function(address) return require("deeplink").written(address) end,
  agent = function(address) local ok, words = require("deeplink").open(address, "agent") return { ok = ok, words = words } end,
  write = function(sql) return (require("facts").exec(sql, {})) end,
  inserted = function() return inserted end,
}` }, 'probe')
  vm.call('init', platform, box)
  const settle = () => { while (pending.length) { const item = pending.shift(); if (Array.isArray(item)) vm.invoke(item[0], item[1]); else vm.invoke(item) } }
  settle()
  return { vm, dbs, system, settle }
}

const walk = (node, fn) => {
  if (Array.isArray(node)) return node.forEach((n) => walk(n, fn))
  if (node && typeof node === 'object') { fn(node); walk(Array.isArray(node.children) ? node.children : node.children && Object.values(node.children), fn) }
}
const nodes = (tree, type) => { const out = []; walk(tree, (n) => { if (n.type === type) out.push(n) }); return out }
const texts = (tree) => nodes(tree, 'text').map((n) => n.text)
const requests = (h) => h.dbs.device.prepare('SELECT id, game FROM play_request ORDER BY pk').all().map((r) => ({ ...r }))

const columns = (tree) => Object.fromEntries(nodes(tree, 'hstack').filter((n) => n.id?.startsWith('play.card.'))
  .map((n) => [n.id.slice('play.card.'.length), n.children.at(-1).children.map((slot) => buttons(slot)[0]?.title ?? null)]))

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

await check('no Play button where the service says nothing: an older service, or Play off for this device', async () => {
  const old = await boot({ chatTables: false })
  old.vm.call('read')
  assert.equal(old.vm.call('button') ?? null, null)
  const off = await boot()
  off.vm.call('read')
  assert.equal(off.vm.call('button') ?? null, null)
  assert.deepEqual(off.vm.call('start', 'kitebuggy'), { ok: false, said: "Games can't be started from this device." })
  assert.equal(requests(off).length, 0)
})

await check('the games are listed; a tap asks for that game on this device and shows the answer', async () => {
  const h = await boot()
  h.dbs.chat.exec("INSERT INTO play_status (pk, problem, at) VALUES (1, '', 1); INSERT INTO play_game (name, orientation) VALUES ('kitebuggy', 'landscape'), ('gameb', '')")
  h.vm.call('read')
  const b = h.vm.call('button')
  assert.equal(b.id, 'play.open')
  assert.equal(b.icon, 'game')
  h.vm.call('open')
  let sheet = h.vm.call('sheet')
  assert.equal(sheet.node.title, 'Play')
  const games = nodes(sheet.node, 'button').filter((n) => n.id.startsWith('play.pick.'))
  assert.deepEqual(games.map((n) => n.title), ['gameb', 'kitebuggy'])
  assert.ok(games.every((n) => n.min_height >= 44), 'a thumb can hit them')

  h.vm.call('tap', 'play.pick.kitebuggy')
  assert.deepEqual(requests(h).map((r) => r.game), ['kitebuggy'])
  const id = requests(h)[0].id
  assert.ok(texts(h.vm.call('sheet').node).includes('Asking the Mac…'))
  h.dbs.chat.prepare("INSERT INTO play_launch (request, game, state, problem, at) VALUES (?, 'kitebuggy', 'starting', '', 1)").run(id)
  assert.ok(texts(h.vm.call('sheet').node).includes('Starting kitebuggy…'))
  h.dbs.chat.prepare("UPDATE play_launch SET state = 'playing'").run()
  assert.ok(texts(h.vm.call('sheet').node).includes('Playing kitebuggy on this device.'))
  h.dbs.chat.prepare("UPDATE play_launch SET state = 'failed', problem = 'The Mac can''t reach this device right now. Plug it into the Mac, or put it on the same Wi-Fi, then tap again.'").run()
  sheet = h.vm.call('sheet')
  const fail = nodes(sheet.node, 'text').find((n) => n.id === 'playState')
  assert.equal(fail.color, 'red')
  assert.match(fail.text, /^Didn't start kitebuggy\. The Mac can't reach this device right now\. Plug it into the Mac/)
})

await check('why no games can be listed is said in red; with none running, how to get one', async () => {
  const h = await boot()
  h.dbs.chat.exec("INSERT INTO play_status (pk, problem, at) VALUES (1, 'Spyder isn''t answering on the Mac, so the games can''t be listed. Start it there (svc start spyder).', 1)")
  h.vm.call('read')
  h.vm.call('open')
  const sheet = h.vm.call('sheet')
  const problem = nodes(sheet.node, 'text').find((n) => n.id === 'playProblem')
  assert.equal(problem.color, 'red')
  assert.match(problem.text, /svc start spyder/)
  h.dbs.chat.exec("UPDATE play_status SET problem = ''")
  assert.ok(texts(h.vm.call('sheet').node).includes('No games are running on the Mac. Start one there and it shows up here.'))
})

await check('a game that stopped since the tap still shows why it did not start', async () => {
  const h = await boot()
  h.dbs.chat.exec("INSERT INTO play_status (pk, problem, at) VALUES (1, '', 1); INSERT INTO play_game (name, orientation) VALUES ('kitebuggy', '')")
  h.vm.call('read')
  h.vm.call('open')
  h.vm.call('tap', 'play.pick.kitebuggy')
  const id = requests(h)[0].id
  h.dbs.chat.exec('DELETE FROM play_game')
  h.dbs.chat.prepare("INSERT INTO play_launch (request, game, state, problem, at) VALUES (?, 'kitebuggy', 'failed', 'kitebuggy has stopped on the Mac. Start it there again, then tap it here.', 1)").run(id)
  assert.ok(texts(h.vm.call('sheet').node).some((t) => t.startsWith("Didn't start kitebuggy. kitebuggy has stopped on the Mac")))
})

await check('the device keeps only its newest requests', async () => {
  const h = await boot()
  h.dbs.chat.exec("INSERT INTO play_status (pk, problem, at) VALUES (1, '', 1); INSERT INTO play_game (name, orientation) VALUES ('kitebuggy', '')")
  h.vm.call('read')
  for (let i = 0; i < 25; i++) h.vm.call('start', 'kitebuggy')
  assert.equal(requests(h).length, 20)
})

const PLAY = 'com.android.vending'
const app = (version, installer = '') => ({ version, code: 7, installer, updated: 1_790_000_000_000 })
const installedRows = (h) => h.dbs.device.prepare('SELECT package, version, installer FROM installed_game ORDER BY package').all().map((r) => ({ ...r }))
const buttons = (tree) => nodes(tree, 'button')
const cardsOf = (h) => { h.vm.call('open'); return h.vm.call('sheet').node }

await check('a restored game detail remembers its list and does not launch the game', async () => {
  const packages = { 'com.squz.gamea': app('4.0.0', PLAY) }
  const first = await boot({ packages })
  first.vm.call('open')
  first.vm.call('tap', 'play.card.game-a.long_press')
  const kept = first.vm.call('view_fact')
  assert.equal(kept, 'play/game-a/details')
  first.vm.close()

  const reopened = await boot({ packages })
  assert.equal(reopened.vm.call('restore_view', kept), true)
  assert.equal(reopened.vm.call('sheet').node.title, 'Game')
  assert.deepEqual(reopened.system.opened, [])
  reopened.vm.call('tap', 'play.back')
  assert.equal(reopened.vm.call('sheet').node.title, 'Play')
  reopened.vm.close()
})

await check('installed games are listed, one entry a game, a button a build, told apart and never truncated', async () => {
  const h = await boot({ packages: {
    'com.squz.gamea.dev': app('4.1.0'), 'com.squz.gamea': app('4.0.0', PLAY),
    'com.quillfern.kitetrainers': app('1.2'), 'com.squz.gamec': app('2.0'),
  } })
  h.vm.call('scan')
  assert.equal(h.vm.call('button').id, 'play.open', 'a game installed shows the button even where Play from the Mac is off')
  const sheet = cardsOf(h)
  assert.deepEqual(nodes(sheet, 'hstack').filter((n) => n.id?.startsWith('play.card.')).map((n) => n.id),
    ['play.card.game-a', 'play.card.gamec', 'play.card.game-e'])
  const titles = (id) => buttons(nodes(sheet, 'hstack').find((n) => n.id === 'play.card.' + id)).map((b) => b.title)
  assert.deepEqual(titles('game-a'), ['Dev', 'Store'])
  assert.deepEqual(titles('game-e'), ['Dev'], 'one id, not from Play: the dev build')
  assert.deepEqual(titles('gamec'), ['Release'], 'a store id put on by hand is not the store build')
  const yw = nodes(sheet, 'hstack').find((n) => n.id === 'play.card.game-a')
  // A phone width (the Fold shut is one): a small icon just before the name.
  const [lead] = yw.children
  assert.deepEqual(yw.children.map((c) => c.type), ['hstack', 'hstack'])
  assert.deepEqual(lead.children.map((c) => [c.type, c.width]), [['drawing', 20], ['text', undefined], ['drawing', 20]])
  // Two fixed columns: every Dev button in one, every Store button in the other, an empty slot where a build is missing.
  assert.deepEqual(columns(sheet), { 'game-a': ['Dev', 'Store'], gamec: [null, 'Release'], 'game-e': ['Dev', null] })
  for (const card of nodes(sheet, 'hstack').filter((n) => n.id?.startsWith('play.card.'))) {
    assert.equal(new Set(card.children.at(-1).children.map((c) => c.width)).size, 1, 'both columns, every row, one width')
  }
  assert.equal(lead.max_width, 'infinity', 'the name takes the room, so the buttons sit at the right')
  assert.ok(lead.children[1].lines === undefined && lead.children[1].truncation === undefined, 'a name wraps, never cut')
  assert.ok(buttons(yw).every((b) => b.min_height >= 44))
  assert.ok(!texts(sheet).some((t) => t.includes('4.1.0')))
  const row = yw.children.at(-1)
  assert.ok(row.spacing >= 16, 'the two sit well apart')
  // One row a game: its icon and name, then the buttons at the right hand end; versions are the held sheet's.
  assert.deepEqual(installedRows(h).map((r) => r.package), ['com.quillfern.kitetrainers', 'com.squz.gamea', 'com.squz.gamea.dev', 'com.squz.gamec'])
  assert.ok(!texts(sheet).some((t) => t.includes('Games on the Mac')))
})

await check('on a wide screen the icon is full size at the left of the row; on a phone it is a prefix', async () => {
  const h = await boot({ width: 790, packages: { 'com.squz.gamec.dev': app('1') } })
  h.vm.call('scan')
  const row = () => nodes(cardsOf(h), 'hstack').find((n) => n.id === 'play.card.gamec')
  const head = () => row().children[0]
  assert.deepEqual(head().children.map((c) => c.type), ['drawing', 'text', 'drawing'])
  assert.equal(head().children[0].width, 56)
  assert.equal(head().children[0].height, 56)
  h.system.width = 384
  assert.deepEqual(row().children.map((c) => c.type), ['hstack', 'hstack'], 'folded: the same width rule, not the model')
  assert.equal(head().children[0].width, 20)
})

await check('a Quillfern game from Google Play is the store build; installs and removals rewrite the rows', async () => {
  const h = await boot({ packages: { 'com.quillfern.kitetrainers': app('1.3', PLAY) } })
  h.vm.call('scan')
  assert.deepEqual(buttons(cardsOf(h)).filter((b) => b.id.startsWith('play.launch.')).map((b) => b.title), ['Store'])
  assert.ok(h.system.watched.some((w) => w.includes('android.intent.action.PACKAGE_ADDED')), 'told of installs')
  assert.ok(h.system.watched.some((w) => w.includes('android.intent.action.PACKAGE_REMOVED')))
  h.system.packages = { 'com.squz.gameb.dev': app('9') }
  h.vm.call('scan')
  assert.deepEqual(installedRows(h), [{ package: 'com.squz.gameb.dev', version: '9', installer: '' }])
})

await check('a button starts that build; a failure and a game gone since are said', async () => {
  const h = await boot({ packages: { 'com.squz.gamea.dev': app('1'), 'com.squz.gamea': app('1', PLAY) } })
  h.vm.call('scan'); h.vm.call('open')
  h.vm.call('tap', 'play.launch.com.squz.gamea')
  h.settle()
  const t = h.system.opened.at(-1)
  assert.equal(t.package, 'com.squz.gamea')
  assert.equal(t.action, 'android.intent.action.MAIN')
  assert.deepEqual(t.categories, ['android.intent.category.LAUNCHER'])
  assert.equal(h.vm.call('toast') ?? null, null, 'a launch that worked says nothing')
  h.system.packages = {}
  h.vm.call('tap', 'play.launch.com.squz.gamea')
  assert.equal(h.vm.call('toast'), 'Game A (Store) is no longer installed on this device.')
  assert.equal(h.system.opened.length, 1)

  const bad = await boot({ packages: { 'com.squz.gamea.dev': app('1') }, openError: 'no activity' })
  bad.vm.call('scan'); bad.vm.call('tap', 'play.launch.com.squz.gamea.dev')
  bad.settle()
  assert.equal(bad.vm.call('toast'), 'Game A (Dev) did not start: no activity')
})

await check('a tap on a game\'s row, anywhere but a button, opens its details; the row says so', async () => {
  const h = await boot({ packages: { 'com.squz.kiterally.dev': app('1.0') } })
  h.vm.call('scan')
  const card = nodes(cardsOf(h), 'hstack').find((n) => n.id === 'play.card.kite-rally')
  const taps = []
  walk(card, (n) => { if (n.on_tap) taps.push(n) })
  // The icon-and-name part, and the empty Store column.
  assert.equal(taps.length, 2)
  for (const n of taps) assert.ok(n.on_long_press && n.min_height >= 44, 'a hold on it still works, and a thumb hits it')
  assert.ok(nodes(taps[0], 'drawing').some((d) => d.artwork?.startsWith('chevron_right/')), 'it looks tappable')
  assert.equal(nodes(taps[0], 'button').length, 0, 'no button inside what a tap opens')
  for (const n of taps) {
    for (const id of [n.id, n.id + '.long_press']) {
      h.vm.call('tap', id)
      assert.equal(h.vm.call('view_fact'), 'play/kite-rally/details')
      assert.equal(h.vm.call('sheet').node.title, 'Game')
      h.vm.call('tap', 'play.back')
      assert.equal(h.vm.call('sheet').node.title, 'Play')
    }
  }
  assert.deepEqual(h.system.opened, [], 'opening details starts nothing')
  h.vm.call('tap', 'play.launch.com.squz.kiterally.dev')
  assert.equal(h.system.opened.at(-1).package, 'com.squz.kiterally.dev', 'Dev is still its own target')
  assert.equal(h.vm.call('sheet').node.title, 'Play')
})

await check('a link to a game starts its dev build, else the store one; an absent game is no link', async () => {
  const h = await boot({ packages: { 'com.squz.kiterally.dev': app('1'), 'com.squz.kiterally': app('2', PLAY), 'com.squz.gamec': app('2', PLAY) } })
  h.vm.call('scan')
  assert.deepEqual(h.vm.call('link', 'kite-rally'), { label: 'Kite Rally', address: 'game/kite-rally', glyph: '🎮' })
  h.vm.call('follow', 'kite-rally')
  assert.equal(h.system.opened.at(-1).package, 'com.squz.kiterally.dev')
  h.vm.call('follow', 'gamec')
  assert.equal(h.system.opened.at(-1).package, 'com.squz.gamec')
  assert.equal(h.vm.call('link', 'game-a') ?? null, null)
  assert.equal(h.vm.call('link', 'no-such') ?? null, null)
})

await check('a hold opens the game\'s sheet: icon, versions, both buttons and Insert link', async () => {
  const h = await boot({ packages: { 'com.squz.kiterally.dev': app('1.0'), 'com.squz.kiterally': app('1.1', PLAY) } })
  h.vm.call('scan'); h.vm.call('open')
  h.vm.call('tap', 'play.card.kite-rally.long_press')
  let sheet = h.vm.call('sheet')
  assert.equal(sheet.node.title, 'Game')
  const canvas = nodes(sheet.node, 'drawing')[0]
  assert.equal(canvas.ops[0].data, 'iVBORw0KGgo=')
  assert.deepEqual(h.system.icons, ['com.squz.kiterally.dev'])
  const body = texts(sheet.node).join('\n')
  assert.match(body, /Dev build\nVersion 1\.0 \(7\)/)
  assert.match(body, /Store build\nVersion 1\.1 \(7\)/)
  assert.match(body, /Installed from Google Play/)
  assert.deepEqual(buttons(sheet.node).filter((b) => b.id.startsWith('play.launch.')).map((b) => b.title), ['Dev', 'Store'])
  h.vm.call('tap', 'play.insert')
  assert.equal(h.vm.call('inserted'), '[[game/kite-rally|Kite Rally]]')
  assert.equal(h.vm.call('sheet') ?? null, null)

  // A held link (linkmenu.luau) is the same sheet, with no list behind it.
  h.vm.call('hold', 'https://jevons.invalid/game/kite-rally')
  sheet = h.vm.call('sheet')
  assert.equal(sheet.node.title, 'Game')
  assert.equal(sheet.node.leading ?? null, null)
})

await check('an iPad says it cannot list games, and offers only one that answers its own scheme', async () => {
  const h = await boot({ platform: 'ios', schemes: ['gamec://'] })
  h.vm.call('scan')
  const sheet = cardsOf(h)
  assert.ok(texts(sheet).some((t) => t.startsWith("An iPad or iPhone doesn't let Jevons see")))
  assert.deepEqual(buttons(sheet).filter((b) => b.id.startsWith('play.launch.')).map((b) => [b.title, b.label]), [['Open', 'Open GameC']])
  assert.deepEqual(columns(sheet), { gamec: ['Open'] })
  assert.equal(h.vm.call('agent', 'play/gamec/dev').ok, false)
  assert.equal(h.vm.call('agent', 'play/gamec/store').ok, false)
  assert.equal(h.vm.call('agent', 'play/gamec/open').ok, true)
  assert.deepEqual(h.system.opened, ['gamec://'])
  const none = await boot({ platform: 'ios' })
  none.vm.call('scan')
  assert.equal(none.vm.call('button') ?? null, null, 'nothing to open and no Play from the Mac: no button')
})

const listed = (h) => nodes(h.vm.call('sheet')?.node, 'hstack').filter((n) => n.id?.startsWith('play.card.')).map((n) => n.id.slice('play.card.'.length))
const plist = readFileSync(new URL('../../../ios/Jevons/Info.plist', import.meta.url), 'utf8')
const queried = [...plist.match(/<key>LSApplicationQueriesSchemes<\/key>\s*<array>([\s\S]*?)<\/array>/)[1].matchAll(/<string>([^<]+)<\/string>/g)].map((m) => m[1])
const IOS_GAMES = { 'game-f': 'quillferngamef', 'game-h': 'quillfernmobilegameh', gamec: 'gamec', 'game-d': 'quillferngamed', 'game-e': 'quillfernkitetrainerracing' }

await check('an agent may start an installed game on either platform', async () => {
  for (const platform of ['android', 'ios']) {
    const h = await boot({ platform, schemes: ['gamec://'], packages: { 'com.squz.gamec.dev': app('1') } })
    h.vm.call('scan')
    const r = h.vm.call('agent', 'game/gamec')
    assert.equal(r.ok, true, platform)
    assert.equal(h.system.opened.length, 1)
  }
})

await check('an iPad asks for every game that registers a scheme, and the app may ask for each', async () => {
  const h = await boot({ platform: 'ios', schemes: Object.values(IOS_GAMES).map((s) => s + '://') })
  h.vm.call('scan')
  cardsOf(h)
  assert.deepEqual(listed(h).sort(), Object.keys(IOS_GAMES).sort())
  for (const scheme of Object.values(IOS_GAMES)) assert.ok(queried.includes(scheme), `${scheme} is in LSApplicationQueriesSchemes`)
  const declared = [...bundle.games.matchAll(/"([a-z0-9]+):\/\/"/g)].map((m) => m[1]).sort()
  assert.deepEqual(declared, Object.values(IOS_GAMES).sort())
})

await check('Game H is one game under both its Android ids; games keep their old links', async () => {
  const h = await boot({ packages: { 'com.quillfern.GameH2': app('1.3', PLAY), 'com.quillfern.GameH': app('0.9'), 'gamed.quillfernmobile.com': app('1') } })
  h.vm.call('scan')
  const sheet = cardsOf(h)
  assert.deepEqual(listed(h), ['game-d', 'game-h'])
  assert.deepEqual(buttons(nodes(sheet, 'hstack').find((n) => n.id === 'play.card.game-h')).map((b) => b.title), ['Store'], 'the earlier id is in the sheet while the current one is installed')
  for (const [old, now] of [['gameh', 'game-h'], ['gameh2', 'game-h'], ['old-game-d', 'game-d']]) {
    assert.equal(h.vm.call('link', old)?.address, 'game/' + now, old)
  }
  h.vm.call('tap', 'play.card.game-h.long_press')
  assert.deepEqual(buttons(h.vm.call('sheet').node).filter((b) => b.id.startsWith('play.launch.')).map((b) => b.title), ['Store', 'Old'])
  const only = await boot({ packages: { 'com.quillfern.GameH': app('0.9') } })
  only.vm.call('scan')
  assert.deepEqual(columns(cardsOf(only)), { 'game-h': ['Old', null] })
  h.vm.call('follow', 'game-h')
  assert.equal(h.system.opened.at(-1).package, 'com.quillfern.GameH2', 'the current one, not the old id')
})

await check('an iPad writes what it finds to its rows, and the list follows the rows', async () => {
  const h = await boot({ platform: 'ios', schemes: ['gamec://'] })
  h.vm.call('scan')
  assert.deepEqual(installedRows(h), [{ package: 'gamec://', version: '', installer: '' }])
  h.vm.call('open')
  assert.deepEqual(listed(h), ['gamec'])
  h.vm.call('write', 'DELETE FROM installed_game'); h.settle()
  assert.deepEqual(listed(h), [])
  h.vm.call('write', "INSERT INTO installed_game (package, version, version_code, installer, updated, at) VALUES ('quillferngamed://', '', 0, '', 0, 1)"); h.settle()
  assert.deepEqual(listed(h), ['game-d'])
})

await check('a game gone at launch leaves the list; a held sheet follows the rows, icon and all', async () => {
  const h = await boot({ packages: { 'com.squz.gamea.dev': app('1'), 'com.squz.gamea': app('1', PLAY) }, openError: 'no activity' })
  h.vm.call('scan'); h.vm.call('open')
  h.vm.call('tap', 'play.card.game-a.long_press')
  h.vm.call('sheet')
  assert.deepEqual(h.system.icons, ['com.squz.gamea.dev'])
  delete h.system.packages['com.squz.gamea.dev']
  h.vm.call('tap', 'play.launch.com.squz.gamea.dev'); h.settle()
  const sheet = h.vm.call('sheet')
  assert.deepEqual(buttons(sheet.node).filter((b) => b.id.startsWith('play.launch.')).map((b) => b.title), ['Store'])
  assert.equal(h.system.icons.at(-1), 'com.squz.gamea', 'the icon is the build now preferred')
  assert.match(h.vm.call('toast'), /no longer installed/)
  h.vm.call('write', 'DELETE FROM installed_game'); h.settle()
  assert.deepEqual(listed(h), [])
  assert.notEqual(h.vm.call('sheet')?.node.title, 'Game')

  // A sheet up from a link, with no list behind it, says why it went.
  const l = await boot({ packages: { 'com.squz.gamec': app('1', PLAY) } })
  l.vm.call('scan'); l.vm.call('hold', 'https://jevons.invalid/game/gamec')
  l.vm.call('write', 'DELETE FROM installed_game'); l.settle()
  assert.equal(l.vm.call('sheet') ?? null, null)
  assert.equal(l.vm.call('toast'), 'GameC is no longer installed on this device.')
})

await check('a check that fails keeps the last list and says so; it never reads as none installed', async () => {
  for (const platform of ['android', 'ios']) {
    for (const fail of [{ host: platform === 'android' ? 'packages' : 'can_open' }, { writes: true }, { host: 'device_query' }]) {
      const h = await boot({ platform, schemes: ['gamec://'], packages: { 'com.squz.gamec.dev': app('1') } })
      h.vm.call('scan')
      h.system.fail = fail
      h.system.packages = { 'com.squz.gameb.dev': app('1') }
      h.system.schemes.splice(0, 1, 'quillferngamed://')
      h.vm.call('open')
      const words = texts(h.vm.call('sheet').node)
      const why = `${platform} ${JSON.stringify(fail)}`
      assert.deepEqual(listed(h), ['gamec'], why)
      assert.ok(words.some((t) => t.startsWith('Can’t check which games are installed')), why + ': ' + words.join(' | '))
      h.system.fail = {}
      h.vm.call('open')
      assert.ok(!texts(h.vm.call('sheet').node).some((t) => t.startsWith('Can’t check')), why + ': recovered')
    }
  }
  const h = await boot()
  h.system.fail = { host: 'packages' }
  h.vm.call('scan')
  assert.equal(h.vm.call('button')?.id, 'play.open', 'there is still somewhere to read why')
  const words = texts(cardsOf(h))
  assert.ok(words.some((t) => t.startsWith('Can’t check which games are installed')))
  assert.ok(!words.includes('None of your games are installed on this device.'))
})

await check('the Mac\'s games that cannot be read are not shown as none running', async () => {
  const h = await boot()
  h.dbs.chat.exec("INSERT INTO play_status (pk, problem, at) VALUES (1, '', 1); INSERT INTO play_game (name, orientation) VALUES ('kitebuggy', '')")
  h.vm.call('read'); h.vm.call('open')
  h.system.fail = { chat: 'play_game' }
  const sheet = h.vm.call('sheet')
  assert.ok(buttons(sheet.node).some((b) => b.id === 'play.pick.kitebuggy'))
})

await check('every way of writing a game\'s link carries its name, installed or not', async () => {
  const h = await boot({ packages: { 'com.squz.gamec': app('1', PLAY) } })
  h.vm.call('scan')
  assert.equal(h.vm.call('written', 'game/kite-rally'), '[[game/kite-rally|Kite Rally]]')
  assert.equal(h.vm.call('written', 'topic/x'), '[[topic/x]]')
  // The link menu (a game gone between the drawing and the hold).
  h.vm.call('hold', 'https://jevons.invalid/game/kite-rally')
  h.vm.call('menu', 'linkmenu.item.insert.1')
  assert.equal(h.vm.call('inserted'), '[[game/kite-rally|Kite Rally]]')
})

await check('every package in the games list is declared to Android, and nothing else is', async () => {
  const manifest = readFileSync(new URL('../../../android/app/src/main/AndroidManifest.xml', import.meta.url), 'utf8')
  const declared = [...manifest.matchAll(/<package android:name="([^"]+)"/g)].map((m) => m[1]).sort()
  const lua = bundle.games
  const squz = [...lua.matchAll(/squz\("[a-z0-9-]+", "[^"]+", "([a-z0-9]+)"/g)].flatMap((m) => [`com.squz.${m[1]}.dev`, `com.squz.${m[1]}`])
  const quillfern = [...lua.matchAll(/quillfern\("[a-z0-9-]+", "[^"]+", "([^"]+)"(?:, "[^"]+"(?:, "([^"]+)")?)?\)/g)].flatMap((m) => m.slice(1).filter(Boolean))
  assert.ok(squz.length >= 10 && quillfern.length >= 6, 'the list was read')
  assert.deepEqual(declared, [...squz, ...quillfern].sort())
  assert.ok(!manifest.includes('QUERY_ALL_PACKAGES'))
})

if (failed > 0) {
  console.log(`${failed} failed`)
  process.exit(1)
}
