// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// The inverter Wi-Fi setup (inverterwifi.luau) against a module that speaks
// as the maker's manual says, and against ones that do not. The host here
// does what LocalWifi.java does: Luau names a purpose, the host composes the
// datagram and answers with a typed result (LocalWifiTest holds the Java to
// that). Nothing Luau is handed, and no row it writes, may hold the
// passphrase.

import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'
import { follower } from './wallclock.mjs'
const follow = follower()

const source = name => readFileSync(new URL('../../padmod/bundle/' + name + '.luau', import.meta.url), 'utf8')
// The host takes the tables a bundle may touch from its last declaration, so only one module
// declares: a second one shut every other table of the owner's Fold (2026-12-19).
assert.deepEqual(readdirSync(new URL('../../padmod/bundle/', import.meta.url))
  .filter(file => file.endsWith('.luau') && readFileSync(new URL('../../padmod/bundle/' + file, import.meta.url), 'utf8').includes('h.device_schema'))
  , ['facts.luau'])
const KEY = 'lab-passphrase-0001', SSID = 'Lab Home'
const MAC = 'AABBCCDDEEFF', NAME = 'Solar-WiFi9KEH1234'

// A module as the HF-LPB100 manual describes it, with the ways it may differ.
function fakeModule(quirk = {}) {
  const m = { ssid: 'OldNet', key: 'WPA2PSK,AES,oldoldold', mode: quirk.mode ?? 'APSTA', at: false,
              restarted: false, writes: 0, heard: [], onHome: false }
  m.datagram = text => {
    m.heard.push(text)
    if (quirk.silent) return null
    if (text === 'WIFIKIT-214028-READ') { m.armed = true; return `10.10.100.253,${MAC},${NAME}` }
    if (text === '+ok') { m.at = m.armed && !quirk.noAT; return null }
    if (!m.at || !text.endsWith('\r')) return null
    const line = text.slice(0, -1), ok = v => (v === undefined ? '+ok' : '+ok=' + v) + '\r\n\r\n'
    const [cmd, value] = line.includes('=') ? [line.slice(0, line.indexOf('=')), line.slice(line.indexOf('=') + 1)] : [line]
    switch (cmd) {
      case 'AT+WSSSID':
        if (value === undefined) return ok(m.ssid)
        m.ssid = value; m.writes++; return ok()
      case 'AT+WSKEY': {
        if (value === undefined) return ok(m.key)
        if (quirk.refuseKey) return '+ERR=-4\r\n\r\n'
        const [auth, encry, ...rest] = value.split(',')
        m.key = [auth, encry, rest.join(',')].join(','); m.writes++
        return ok()
      }
      case 'AT+WMODE':
        if (value === undefined) return ok(m.mode)
        m.mode = value; m.writes++; return ok()
      case 'AT+Z':
        m.restarted = true; m.at = false
        m.onHome = !quirk.neverJoins && m.ssid === SSID && m.key === 'WPA2PSK,AES,' + KEY && m.mode !== 'AP'
        return null
    }
    return '+ERR=-2\r\n\r\n'
  }
  return m
}

const ERRORS = { '+ERR=-4': 'invalid parameter' }
const found = text => {
  const m = /^\s*([\d.]+),([0-9A-Fa-f:-]{12,17}),([^,\x00-\x1f]*)/.exec(text)
  return m && { address: m[1], mac: m[2].replace(/[:-]/g, '').toUpperCase(), name: m[3].trim() }
}
// LocalWifi.words and LocalWifi.answered, in miniature.
const WORDS = { search: 'WIFIKIT-214028-READ', open: '+ok', ssid: 'AT+WSSSID\r', set_ssid: 'AT+WSSSID=' + SSID + '\r',
                set_key: 'AT+WSKEY=WPA2PSK,AES,' + KEY + '\r', check_key: 'AT+WSKEY\r', mode: 'AT+WMODE\r',
                set_mode: 'AT+WMODE=APSTA\r', restart: 'AT+Z\r' }
function answered(ask, reply) {
  if (ask === 'search') return { found: found(reply) }
  const text = reply.replace(/[\r\n]+$/, '')
  if (text !== '+ok' && !text.startsWith('+ok=')) return { refused: ERRORS[text] ?? 'unrecognised answer' }
  const value = text.slice(4)
  if (ask === 'ssid') return { ok: true, matches: value === SSID }
  if (ask === 'check_key') return { ok: true, matches: value === 'WPA2PSK,AES,' + KEY }
  if (ask === 'mode') return { ok: true, mode: value }
  return { ok: true }
}

async function world(quirk = {}, env = {}) {
  const w = { module: fakeModule(quirk), now: 100, timers: [], pending: [], told: [], rows: {}, joined: false,
              leaves: 0, fetched: 0, named: 0, asked: [], credential: env.credential ?? { ssid: SSID }, join: env.join ?? { joined: true, gateway: '10.10.100.253' },
              onWifi: env.onWifi ?? true, invalidations: 0 }
  const tell = (cb, result) => { w.told.push(JSON.stringify(result)); w.pending.push(() => w.vm.invoke(cb, result)) }
  const api = {
    now: () => follow(w.now),
    after: (delay, fn) => { w.timers.push({ at: w.now + delay, fn }); return w.timers.length },
    cancel: () => {},
    invalidate: () => { w.invalidations++ },
    event: (...args) => { w.told.push(JSON.stringify(args)) },
    wifi_network: cb => { w.named++; tell(cb, w.credential) },
    wifi_credential: cb => { w.fetched++; tell(cb, w.credential) },
    wifi_join: (options, cb) => {
      assert.deepEqual(options, { prefix: 'Solar-WiFi', passphrase: '12345678', timeout: 90 })
      w.joined = w.join.joined === true
      tell(cb, w.join)
    },
    wifi_leave: () => { w.joined = false; w.leaves++ },
    wifi_module: (options, cb) => {
      // A purpose, never words: nothing of the module's protocol is Luau's.
      assert.deepEqual(Object.keys(options).filter(k => k !== 'timeout').sort(), ['ask', 'to'])
      assert.ok(options.ask in WORDS, 'a purpose the host knows: ' + options.ask)
      w.asked.push(options.ask)
      if (!w.joined) return tell(cb, { error: 'not joined' })
      const reply = options.to === '10.10.100.253' ? w.module.datagram(WORDS[options.ask]) : null
      if (options.ask === 'open') return tell(cb, { sent: true })
      tell(cb, reply == null ? { error: 'timeout' } : answered(options.ask, reply))
    },
    wifi_find: (options, cb) => {
      if (!w.onWifi) return tell(cb, { error: 'no wifi' })
      const list = [{ address: '192.168.1.50', mac: '112233445566', name: 'Solar-WiFiOTHER000' }]
      if (w.module.onHome) list.push({ address: '192.168.1.77', mac: MAC, name: NAME })
      tell(cb, { found: list })
    },
    device_schema: statements => {
      for (const table of ['inverter_module', 'inverter_setup'])
        assert.ok(statements.some(ddl => ddl.startsWith(`CREATE TABLE ${table} (`)), table + ' is declared')
      return true
    },
    device_exec: (sql, args) => {
      const table = /INSERT INTO (\w+)/.exec(sql)[1]
      ;(w.rows[table] ??= new Map()).set(args[0], args)
      return 1
    },
    device_query: (sql, args) => {
      const table = /FROM (\w+)/.exec(sql)[1], rows = [...(w.rows[table]?.values() ?? [])]
      if (table === 'inverter_module')
        return rows.map(([mac, name, home_ssid, sent_at, seen_at, address]) => ({ mac, name, home_ssid, sent_at, seen_at, address }))
      return rows.filter(r => r[0] === args[0]).map(([, mac, step, outcome, reason, at]) => ({ mac, step, outcome, reason, at }))
    },
  }
  w.vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
  // Runs every callback and every timer that is due, moving the clock on by
  // `seconds` in all.
  w.settle = (seconds = 0) => {
    const until = w.now + seconds
    for (;;) {
      while (w.pending.length) w.pending.shift()()
      const due = w.timers.filter(t => t.at <= until).sort((a, b) => a.at - b.at)[0]
      if (!due) break
      w.timers.splice(w.timers.indexOf(due), 1)
      w.now = Math.max(w.now, due.at)
      w.vm.invoke(due.fn)
    }
    w.now = until
  }
  w.load = () => {
    w.vm.load({ state: source('state'), decide: source('decide'), clock: source('clock'), json: source('json'), facts: source('facts'), inverterwifi: source('inverterwifi'), probe: `
local S = require("state")
S.capabilities = { local_wifi = true }
S.pad_id = "fold"
local iw = require("inverterwifi")
return { action = iw.action, sheet = iw.sheet, state = iw.state, section = iw.settings_section,
  unpaired = iw.unpaired, is_open = iw.is_open }` }, 'probe')
    w.settle()
  }
  w.load()
  w.setup = () => w.vm.call('state').setup
  w.row = () => { const r = w.rows.inverter_setup?.get('fold'); return r && { mac: r[1], step: r[2], outcome: r[3], reason: r[4] } }
  w.moduleRow = () => { const r = w.rows.inverter_module?.get(MAC); return r && { name: r[1], home_ssid: r[2], sent_at: r[3], seen_at: r[4], address: r[5] } }
  w.texts = () => JSON.stringify(w.vm.call('sheet'))
  w.noSecret = () => {
    for (const said of [...w.told, JSON.stringify([...Object.values(w.rows)].map(t => [...t.values()])), w.texts(), JSON.stringify(w.vm.call('state'))])
      assert.ok(!said.includes(KEY), 'the passphrase reached Luau, a row or the screen: ' + said.slice(0, 120))
  }
  return w
}

// The module's words are the host's: the bundle holds no datagram and no placeholder.
{
  const bundle = source('inverterwifi')
  assert.ok(!/\{\{home_|AT\+WSKEY[=\\]|wifi_send|udp_probe|WIFIKIT-214028-READ"/.test(bundle), 'no words on the wire in Luau')
}

// Opening the screen asks only for the network's name; the passphrase is fetched at Start.
// Closing it gives back whatever the host holds.
{
  const w = await world()
  w.vm.call('action', 'inverterwifi.open'); w.settle()
  assert.deepEqual([w.named, w.fetched], [1, 0], 'opening the screen fetches no passphrase')
  const leaves = w.leaves
  w.vm.call('action', 'inverterwifi.done'); w.settle()
  assert.equal(w.leaves, leaves + 1, 'closing the screen leaves')
  w.vm.call('action', 'inverterwifi.open'); w.settle()
  w.vm.call('action', 'inverterWifi.dismiss'); w.settle()
  assert.equal(w.leaves, leaves + 2, 'so does dismissing it')
  w.vm.close()
}

// Closed while the passphrase is still needed, the run stops and says so; closed during the
// wait at home, when nothing is held, the wait goes on.
{
  const w = await world()
  w.vm.call('action', 'inverterwifi.open'); w.settle()
  w.vm.call('action', 'inverterwifi.start')
  w.pending.shift()() // the passphrase arrives, and the join is asked
  const leaves = w.leaves
  w.vm.call('action', 'inverterwifi.done'); w.settle()
  assert.ok(w.leaves > leaves)
  assert.deepEqual([w.row().step, w.row().outcome], ['joining', 'failed'])
  assert.match(w.row().reason, /screen was closed/)
  assert.equal(w.module.heard.length, 0, 'an abandoned run sends the module nothing')
  w.vm.close()
  const home = await world({ neverJoins: true })
  home.vm.call('action', 'inverterwifi.open'); home.settle()
  home.vm.call('action', 'inverterwifi.start'); home.settle(20)
  home.vm.call('action', 'inverterwifi.done'); home.settle()
  assert.deepEqual([home.row().step, home.row().outcome], ['confirming', ''])
  home.module.onHome = true
  home.settle(10)
  assert.equal(home.row().outcome, 'done')
  home.vm.close()
}

// Unpaired: the host is told to drop what it holds, and a run goes no further.
{
  const w = await world()
  w.vm.call('action', 'inverterwifi.open'); w.settle()
  w.vm.call('action', 'inverterwifi.start')
  w.pending.shift()()
  const leaves = w.leaves
  w.vm.call('unpaired'); w.settle()
  assert.ok(w.leaves > leaves)
  assert.equal(w.module.heard.length, 0)
  assert.equal(w.vm.call('sheet') ?? null, null)
  w.vm.close()
}

// The whole way: reset pressed, one tap, and the screen ends on the inverter
// seen on the home network.
{
  const w = await world()
  assert.ok(JSON.stringify(w.vm.call('section')).includes('inverterwifi.open'))
  w.vm.call('action', 'inverterwifi.open'); w.settle()
  assert.ok(w.texts().includes('“Lab Home”') && w.texts().includes('Set up the first inverter'), w.texts())
  w.vm.call('action', 'inverterwifi.start'); w.settle()
  assert.equal(w.module.restarted, true)
  assert.equal(w.module.ssid, SSID)
  assert.equal(w.module.key, 'WPA2PSK,AES,' + KEY, 'the host filled the passphrase in')
  assert.equal(w.module.mode, 'APSTA', 'a module already able to join is left as it is')
  assert.deepEqual(w.row(), { mac: MAC, step: 'confirming', outcome: 'done', reason: '' })
  const kept = w.moduleRow()
  assert.deepEqual([kept.name, kept.home_ssid, kept.address], [NAME, SSID, '192.168.1.77'])
  assert.ok(kept.sent_at > 0 && kept.seen_at >= kept.sent_at)
  assert.equal(w.joined, false, 'the inverter’s network is given back')
  assert.ok(w.texts().includes('Inverter …9KEH1234 is on “Lab Home” at 192.168.1.77'), w.texts())
  assert.ok(w.texts().includes('"Set up an inverter"'), 'the second inverter is one tap away')
  // The first thing written follows a question the module answered.
  const firstWrite = w.module.heard.findIndex(t => /^AT\+\w+=/.test(t))
  assert.deepEqual(w.module.heard.slice(0, firstWrite), ['WIFIKIT-214028-READ', '+ok', 'AT+WSSSID\r'])
  assert.equal(w.fetched, 1)
  w.noSecret()
  w.vm.close()
}

// A module in access-point-only mode is given its station side as well.
{
  const w = await world({ mode: 'AP' })
  w.vm.call('action', 'inverterwifi.open'); w.settle()
  w.vm.call('action', 'inverterwifi.start'); w.settle()
  assert.equal(w.module.mode, 'APSTA')
  assert.equal(w.row().outcome, 'done')
  w.vm.close()
}

// A module that answers the search but takes no commands is left untouched,
// and the owner is told the other way in.
{
  const w = await world({ noAT: true })
  w.vm.call('action', 'inverterwifi.open'); w.settle()
  w.vm.call('action', 'inverterwifi.start'); w.settle()
  assert.equal(w.module.writes, 0)
  assert.equal(w.module.restarted, false)
  assert.equal(w.row().outcome, 'failed')
  assert.match(w.row().reason, /Nothing on the inverter was changed.*10\.10\.100\.253/)
  assert.equal(w.joined, false)
  assert.ok(w.texts().includes('inverterProblem') && w.texts().includes('inverterwifi.start'), 'the reason and a way to retry')
  w.vm.close()
}

// A module that does not answer at all.
{
  const w = await world({ silent: true })
  w.vm.call('action', 'inverterwifi.open'); w.settle()
  w.vm.call('action', 'inverterwifi.start'); w.settle()
  assert.deepEqual([w.row().step, w.row().outcome], ['identifying', 'failed'])
  assert.equal(w.module.heard.filter(t => t === 'WIFIKIT-214028-READ').length, 2, 'asked twice at its address')
  w.vm.close()
}

// A module that refuses the passphrase, or stores it other than as sent, is
// never restarted.
{
  const w = await world({ refuseKey: true })
  w.vm.call('action', 'inverterwifi.open'); w.settle()
  w.vm.call('action', 'inverterwifi.start'); w.settle()
  assert.equal(w.module.restarted, false)
  assert.deepEqual([w.row().step, w.row().outcome], ['sending', 'failed'])
  assert.match(w.row().reason, /invalid parameter.*not been restarted/)
  w.noSecret()
  w.vm.close()
  const cut = await world()
  const stored = cut.module.datagram
  cut.module.datagram = text => {
    const reply = stored(text)
    if (text.startsWith('AT+WSKEY=')) cut.module.key = 'WPA2PSK,AES,' + KEY.slice(0, 5)
    return reply
  }
  cut.vm.call('action', 'inverterwifi.open'); cut.settle()
  cut.vm.call('action', 'inverterwifi.start'); cut.settle()
  assert.equal(cut.module.restarted, false)
  assert.deepEqual([cut.row().step, cut.row().outcome], ['checking', 'failed'])
  assert.match(cut.row().reason, /did not store the passphrase as sent.*not been restarted/)
  cut.noSecret()
  cut.vm.close()
}

// No network chosen, and no home network on the Mac.
{
  const w = await world({}, { join: { error: 'unavailable' } })
  w.vm.call('action', 'inverterwifi.open'); w.settle()
  w.vm.call('action', 'inverterwifi.start'); w.settle()
  assert.deepEqual([w.row().step, w.row().outcome], ['joining', 'failed'])
  assert.equal(w.module.heard.length, 0)
  w.vm.close()
  const none = await world({}, { credential: { problem: 'The Mac has no home Wi-Fi details to give. Ask the Overseer to set them.' } })
  none.vm.call('action', 'inverterwifi.open'); none.settle()
  assert.ok(none.texts().includes('The Mac has no home Wi-Fi details') && none.texts().includes('inverterwifi.home'))
  assert.ok(!none.texts().includes('inverterwifi.start'), 'no setup is offered without a network to give')
  none.vm.close()
}

// Restarted but never seen: said so after three minutes, and one tap checks
// again, which finds it once it is there.
{
  const w = await world({ neverJoins: true })
  w.vm.call('action', 'inverterwifi.open'); w.settle()
  w.vm.call('action', 'inverterwifi.start'); w.settle(60)
  assert.deepEqual([w.row().step, w.row().outcome], ['confirming', ''])
  assert.ok(w.texts().includes('Waiting for the inverter on the home network') && w.texts().includes('inverterwifi.stop'))
  w.settle(200)
  assert.equal(w.row().outcome, 'unconfirmed')
  assert.match(w.row().reason, /has not appeared on the home network/)
  assert.ok(w.texts().includes('inverterwifi.check.' + MAC), w.texts())
  w.module.onHome = true
  w.vm.call('action', 'inverterwifi.check.' + MAC); w.settle()
  assert.equal(w.row().outcome, 'done')
  assert.equal(w.moduleRow().address, '192.168.1.77')
  w.vm.close()
}

// The wait survives the app being updated under it; a run cut off earlier
// says so instead of sitting on a step for ever.
{
  const w = await world({ neverJoins: true })
  w.vm.call('action', 'inverterwifi.open'); w.settle()
  w.vm.call('action', 'inverterwifi.start'); w.settle(20)
  assert.equal(w.row().step, 'confirming')
  w.timers.length = 0; w.pending.length = 0
  w.module.onHome = true
  w.load(); w.settle(10)
  assert.equal(w.row().outcome, 'done', 'a reloaded bundle picks the wait up from the row')
  w.rows.inverter_setup.set('fold', ['fold', MAC, 'sending', '', '', 1])
  w.timers.length = 0; w.pending.length = 0
  const leaves = w.leaves
  w.load()
  assert.equal(w.row().outcome, 'failed')
  assert.match(w.row().reason, /restarted during setup/)
  assert.ok(w.leaves > leaves, 'a network still held from before the reload is given back')
  w.vm.close()
}

console.log('Inverter Wi-Fi setup: the whole way, each refusal, the wait and its resumption passed')
