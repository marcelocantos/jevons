// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// The usage pop-up has two tabs, and the bar has only bars (owner,
// 2026-12-15: "The trend graph should be in a tab alongside the usage
// graphs, under the usage bars, which is the only thing that should appear
// on the main bar next to the speaker icon"):
//
//   - the bar is drawn from the replica, with an unavailable state
//     until there are readings; the trend is confined to its tab;
//   - opening it shows a row of two tabs, Limits (the burn charts) and
//     Trend (the year), side by side with a clear gap, the chosen one
//     standing out;
//   - which tab is chosen is local view state: in memory, never anywhere
//     else, and the pop-up opens on the limits unless there are none.

import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'

const DAY = 86400
const NOW = 1797292800

const dir = new URL('../../padmod/bundle/', import.meta.url)
const modules = {}
for (const f of readdirSync(dir)) if (f.endsWith('.luau')) modules[f.slice(0, -5)] = readFileSync(new URL(f, dir), 'utf8')
modules.tabtest = `
local trend = require("usagetrend")
local usage = require("usage")
trend._set_clock(${NOW})
local clock = require("clock")
clock.wall = function() return ${NOW} + clock.uptime() - 1000 end
local app = {}
function app.step() usage.step() end
function app.meter() return usage.meter() end
function app.overlay() return usage.overlay(900) end
function app.action(id) return usage.action(id) end
function app.show(tab, measure, provider) return usage.show(tab, measure, provider) end
function app.providers() return usage.providers() end
function app.begin() require("intoview").begin() end
return app`

const db = new DatabaseSync(':memory:')
db.exec(readFileSync(new URL('../../service/chat.sql', import.meta.url), 'utf8'))
const insert = db.prepare('INSERT INTO usage_trend (provider, start, seconds, dollars, tokens, code) VALUES (?, ?, ?, ?, ?, ?)')
for (let t = NOW - 30 * DAY; t < NOW; t += DAY) insert.run('claude', t, DAY, 240, 2.4e8, 24)
db.prepare('INSERT INTO usage_trend_source (pk, ready, version, updated_at, hourly_from, missing) VALUES (1, 1, 1, ?, ?, ?)')
  .run(NOW, NOW, '{}')

let mono = 1000
const host = (name, args) => {
  switch (name) {
    case 'now': return mono
    case 'screen': return { width: 900, height: 1000 }
    case 'measure_text': { const size = (args[1] && args[1].size) || 16; return { width: String(args[0]).length * size * 0.55, height: size * 1.2 } }
    case 'chat_query': return db.prepare(args[0]).all(...(Array.isArray(args[1]) ? args[1] : [])).map((r) => ({ ...r }))
    default: return null
  }
}
const HostNames = ['now', 'log', 'screen', 'measure_text', 'chat_query', 'invalidate', 'after', 'cancel']

function find(node, pred) {
  if (!node || typeof node !== 'object') return null
  if (pred(node)) return node
  for (const c of Array.isArray(node.children) ? node.children : []) { const f = find(c, pred); if (f) return f }
  return null
}
const byId = (id) => (n) => n.id === id

async function pad() {
  const vm = await createVM({ hostNames: HostNames, host })
  vm.load(modules, 'tabtest')
  vm.call('step')
  return vm
}

// ---- A daemon that serves no readings: the trend is the pop-up's, and
// the bar shows usage is unavailable ----
{
  const vm = await pad()
  const meter = vm.call('meter')
  assert.ok(meter, 'the bar still has a meter to open the pop-up with')
  assert.equal(meter.id, 'usage.open')
  assert.ok(meter.on_tap, 'and it is tappable')
  assert.equal(meter.label, 'Usage unavailable')
  assert.equal(meter.ops[0].op, 'text', 'the unavailable state is visible')
  assert.doesNotMatch(JSON.stringify(meter), /trend/i, 'the bar says nothing of the trend')
  assert.ok(meter.height >= 44, 'a thumb can hit it')

  assert.equal(vm.call('action', 'usage.open'), true)
  const panel = vm.call('overlay')
  const tabs = find(panel, byId('usageTabs'))
  assert.ok(tabs, 'the pop-up has a row of tabs')
  assert.deepEqual(tabs.children.map((b) => [b.id, b.title]), [['usage.tab.limits', 'Limits'], ['usage.tab.trend', 'Trend']])
  assert.ok(tabs.spacing >= 16, 'the tabs sit apart')
  assert.ok(tabs.children.every((b) => b.min_height >= 48 && b.max_width === 'infinity'), 'comfortable taps')
  assert.equal(tabs.children[1].style, 'prominent', 'with no limits to show, it opens on the trend')
  assert.ok(find(panel, byId('usagetrend')), 'the trend is in the pop-up')
  assert.ok(!find(panel, byId('usage.charts.claude')), 'and the limits are not drawn under it')

  // Limits: why there are none, where the owner looks for them.
  assert.equal(vm.call('action', 'usage.tab.limits'), true)
  const limits = vm.call('overlay')
  assert.equal(find(limits, byId('usageTabs')).children[0].style, 'prominent')
  assert.ok(!find(limits, byId('usagetrend')), 'the trend is a tab of its own')
  assert.match(find(limits, byId('usageStanding')).text, /readings unavailable/)
  vm.close()
}

db.prepare(`INSERT INTO usage_limit_backend
  (provider, active, ord, display_name, driver, label, company, status, reason, stale, stale_reason, as_of, stale_after)
  VALUES ('claude', 1, 0, 'Claude', '', 'Claude', 'anthropic', 'available', '', 0, '', ?, ?)`).run(NOW * 1000, (NOW + 60) * 1000)
db.prepare(`INSERT INTO usage_limit
  (provider, name, model, active, ord, used_percent, remaining_percent, band, resets_at, limit_seconds, state, label, short_label, family, history, pace_line)
  VALUES ('claude', 'weekly', '', 1, 0, 40, 60, 'ok', ?, ?, 'normal', 'Week', 'W', '', ?, ?)`)
  .run((NOW + 3 * DAY) * 1000, 7 * DAY, JSON.stringify([[(NOW - DAY) * 1000, 20, 'ok'], [NOW * 1000, 40, 'ok']]),
    JSON.stringify([[(NOW - 4 * DAY) * 1000, 0], [NOW * 1000, 35], [(NOW + 3 * DAY) * 1000, 100]]))
db.exec("INSERT INTO usage_limit_source VALUES (1, 'first', 0, '', 0)")

// ---- A daemon with readings: bars on the bar, the limits first, the
// trend a tab away; the chosen tab is remembered while the app runs ----
{
  const vm = await pad()
  const meter = vm.call('meter')
  assert.equal(meter.id, 'usage.open')
  assert.match(meter.label, /^Usage: Claude Week 40%/)
  assert.doesNotMatch(JSON.stringify(meter), /trend/i, 'the bar is the usage bars and nothing of the trend')
  assert.ok(!meter.ops.some((op) => op.op === 'text'), 'no words or figures on it')
  assert.equal(vm.call('action', 'usage.open'), true)

  let panel = vm.call('overlay')
  assert.deepEqual(find(panel, byId('usageTabs')).children.map((b) => b.title), ['Limits', 'Trend'])
  assert.equal(find(panel, byId('usageTabs')).children[0].style, 'prominent', 'it opens on the limits')
  const charts = find(panel, byId('usage.charts.claude'))
  assert.match(charts.label, /Claude Week 40%, on pace.*resets/)
  assert.match(charts.label, /pace 35%, gap -5 pts/, 'pace and gap come from the pace line and the pad clock')
  assert.ok(charts.ops.some((op) => op.op === 'path'), 'the burn history is drawn')
  assert.ok(!find(panel, byId('usagetrend')))

  assert.equal(vm.call('action', 'usage.tab.trend'), true)
  panel = vm.call('overlay')
  assert.equal(find(panel, byId('usageTabs')).children[1].style, 'prominent')
  assert.ok(find(panel, byId('usagetrend')), 'the trend is a tab away')
  assert.ok(find(panel, byId('usagetrend.chart')), 'with its chart')
  assert.ok(!find(panel, byId('usage.charts.claude')))
  assert.ok(find(panel, byId('usagetrend.measure.dollars')), 'and its measures still switch it')

  // A link to a provider of the limits (usage/limits/claude), from the trend: the limits come up,
  // that provider's charts are a row of the scroll, asked for and its name tinted. The pop-up was
  // on screen, so it is asked at once.
  assert.deepEqual(vm.call('providers'), [{ key: 'claude', title: 'Claude' }])
  const scroll = () => find(vm.call('overlay'), byId('usageCharts'))
  const token = scroll().reveal_token
  assert.equal(vm.call('show', 'limits', null, 'nobody'), false, 'a provider that is not shown is nowhere')
  assert.equal(vm.call('show', 'trend', null, 'claude'), false)
  assert.equal(vm.call('show', 'limits', null, 'claude'), true)
  let asked = scroll()
  assert.equal(asked.reveal, 'usage.charts.claude')
  assert.equal(asked.reveal_token, token + 1)
  assert.equal(asked.children[0].id, 'usage.charts.claude', 'a row of the scroll itself, which is what the hosts can scroll to')
  const [name, rest] = asked.children[0].ops
  assert.deepEqual([name.op, name.fill, rest.op, rest.fill], ['rect', '#2563EB26', 'rect', '#2563EB13'], 'its name is tinted, and the rest of it at half that')
  assert.equal(rest.y, name.h, 'from under the name')
  assert.ok(rest.h > 40 && rest.y + rest.h <= asked.children[0].height, 'to its end')
  // A mode of the trend: that measure, from the top, and nothing marked.
  assert.equal(vm.call('show', 'trend', 'tokens', null), true)
  asked = scroll()
  assert.equal(find(asked, byId('usagetrend.measure.tokens')).style, 'prominent')
  assert.equal(asked.reveal, asked.children[0].id)
  assert.equal(asked.reveal_token, token + 2)
  // The pop-up shut, then opened by a link: drawn as it stood, and asked after (a timer).
  vm.call('action', 'usage.close')
  vm.call('begin')
  assert.equal(vm.call('show', 'limits', null, 'claude'), true)
  assert.equal(scroll().reveal_token, token + 2, 'the hosts take a first token as shown')
  vm.call('action', 'usage.tab.trend')

  // The choice is kept in memory while the pop-up closes and opens again.
  vm.call('action', 'usage.close')
  assert.equal(vm.call('overlay'), null)
  vm.call('action', 'usage.open')
  assert.equal(find(vm.call('overlay'), byId('usageTabs')).children[1].style, 'prominent')
  vm.close()

  // A new app starts on the limits again: nothing was kept anywhere.
  const fresh = await pad()
  fresh.call('action', 'usage.open')
  assert.equal(find(fresh.call('overlay'), byId('usageTabs')).children[0].style, 'prominent')
  db.exec("UPDATE usage_limit SET used_percent = 85, remaining_percent = 15, band = 'hot'; UPDATE usage_limit_source SET revision = 'next'")
  fresh.call('step')
  assert.match(fresh.call('meter').label, /Claude Week 85%/)
  assert.match(find(fresh.call('overlay'), byId('usage.charts.claude')).label, /Claude Week 85%, hot/)
  db.exec("UPDATE usage_limit_source SET problem = 'Usage feed unavailable.'")
  fresh.call('step')
  assert.match(fresh.call('meter').label, /85% \(last known/)
  assert.match(find(fresh.call('overlay'), byId('usageStanding')).text, /Last known.*unavailable/)
  db.exec("UPDATE usage_limit_source SET problem = ''")
  fresh.call('step')
  assert.doesNotMatch(fresh.call('meter').label, /last known/)
  mono += 91
  assert.match(fresh.call('meter').label, /85% \(last known/, 'expiry uses wall time without any write')
  fresh.close()
}

console.log('usage tabs: ok')
