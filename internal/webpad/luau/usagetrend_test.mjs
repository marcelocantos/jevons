// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// The year-long usage trend (🎯T1469) draws what the service counted, the
// way Loadmon draws its history: a log age axis whose finest unit is a day,
// each column the mean rate over the span it covers, then a time-weighted
// mean over a window that grows with age, so a few days' change shows and
// a single day does not dominate: never zero where there was work, a gap
// only where there was none.
// It switches measure in memory, marks a provider with no data instead of
// drawing it as zero, fills the height it is given, and fits the pad's time
// limit (budget_test.mjs).

import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'

// About twice what the first view of this year of data costs (17,166 steps,
// 80,172 bytes), counted with measure() on: seeded random, collector off
// the clock, a realloc counted only for its growth.
const FIRST_VIEW_STEPS = 33_000
const FIRST_VIEW_BYTES = 200_000
const HOUR = 3600
const DAY = 86400
// A fixed now, at a UTC midnight, so days and hours line up.
const NOW = 1797292800

const dir = new URL('../../padmod/bundle/', import.meta.url)
const modules = {}
for (const f of readdirSync(dir)) if (f.endsWith('.luau')) modules[f.slice(0, -5)] = readFileSync(new URL(f, dir), 'utf8')
modules.trendtest = `
local trend = require("usagetrend")
local usage = require("usage")
trend._set_clock(${NOW})
local app = {}
function app.view(width, height) return trend.view(width, height) end
function app.action(id) return usage.action(id) end
function app.columns(list, measure, n, t, first, through) local samples = trend._columns(list, measure, n, t, first, through) return samples end
function app.trended(list, measure, n, t, first, through)
	local samples, spans = trend._columns(list, measure, n, t, first, through)
	local out = trend._smoothed(samples, n, trend._smoothing, spans)
	local marked = {}
	for i = 1, n do marked[i] = out[i] == nil and -1 or out[i] end
	return marked
end
function app.smoothed(samples, n, width_ln) return trend._smoothed(samples, n, width_ln) end
function app.fraction(age) return trend._fraction(age) end
function app.recent() return trend._recent end
function app.smoothing() return trend._smoothing end
function app.available() return trend.available() end
return app`

// The service's tables, as the chat replica holds them (chat.sql).
const db = new DatabaseSync(':memory:')
db.exec(`CREATE TABLE usage_trend (pk INTEGER PRIMARY KEY, provider TEXT NOT NULL, start INTEGER NOT NULL, seconds INTEGER NOT NULL,
  dollars REAL NOT NULL DEFAULT 0, tokens REAL NOT NULL DEFAULT 0, code INTEGER NOT NULL DEFAULT 0, UNIQUE (provider, start, seconds));
CREATE TABLE usage_trend_source (pk INTEGER PRIMARY KEY, ready INTEGER NOT NULL DEFAULT 0, version INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL DEFAULT 0, hourly_from INTEGER NOT NULL DEFAULT 0, missing TEXT NOT NULL DEFAULT '{}', problem TEXT NOT NULL DEFAULT '')`)
const insert = db.prepare('INSERT INTO usage_trend (provider, start, seconds, dollars, tokens, code) VALUES (?, ?, ?, ?, ?, ?)')
const hourlyFrom = NOW - 13 * DAY
// Claude: $240 a day, steady, for the year: daily rows, then hourly.
// Codex: only in the last week, $24 an hour. Code: one commit an hour.
for (let t = NOW - 365 * DAY; t < hourlyFrom; t += DAY) insert.run('claude', t, DAY, 240, 2.4e8, 24)
for (let t = hourlyFrom; t < NOW; t += HOUR) {
  insert.run('claude', t, HOUR, 10, 1e7, 1)
  if (t >= NOW - 7 * DAY) insert.run('codex', t, HOUR, 24, 5e7, 0)
}
db.prepare('INSERT INTO usage_trend_source (pk, ready, version, updated_at, hourly_from, missing) VALUES (1, 1, 1, ?, ?, ?)')
  .run(NOW, hourlyFrom, JSON.stringify({ dollars: ['grok', 'cursor'], tokens: ['grok', 'cursor'] }))

let invalidated = 0
// The monotonic clock the module paces its replica reads by.
let mono = 1234.5
const HostNames = ['now', 'log', 'screen', 'measure_text', 'chat_query', 'invalidate', 'after', 'cancel']
const host = (name, args) => {
  switch (name) {
    // As on the devices, host.now() is a monotonic clock (Android: seconds
    // since boot), never the wall clock the buckets are stamped by.
    case 'now': return mono
    case 'screen': return { width: 900, height: 1000 }
    case 'measure_text': { const size = (args[1] && args[1].size) || 16; return { width: String(args[0]).length * size * 0.55, height: size * 1.2 } }
    case 'chat_query': return db.prepare(args[0]).all(...(Array.isArray(args[1]) ? args[1] : [])).map((r) => ({ ...r }))
    case 'invalidate': invalidated++; return null
    default: return null
  }
}
const vm = await createVM({ hostNames: HostNames, host })
// Same counting rules as budget_test: seeded random, collector off the clock.
vm.measure(true)
vm.load(modules, 'trendtest')

function find(node, id) {
  if (!node || typeof node !== 'object') return null
  if (node.id === id) return node
  for (const c of node.children || []) { const f = find(c, id); if (f) return f }
  return null
}
assert.equal(vm.call('available'), true, 'the trend is there to show')

// The first view reads the replica and draws: within its budget of work,
// counted and never timed (budget_test.mjs says why).
const before = vm.work()
const first = vm.call('view', 600)
const after = vm.work()
const steps = after.steps - before.steps, allocated = after.allocated - before.allocated
assert.ok(steps > 0 && allocated > 0, 'the first view was counted')
assert.ok(steps <= FIRST_VIEW_STEPS, `the first view ran ${steps} calls and loop back edges, over ${FIRST_VIEW_STEPS}`)
assert.ok(allocated <= FIRST_VIEW_BYTES, `the first view allocated ${allocated} bytes, over ${FIRST_VIEW_BYTES}`)
const chart = find(first, 'usagetrend.chart')
assert.ok(chart, 'the chart is drawn')
const lines = chart.ops.filter((op) => op.op === 'path')
assert.equal(lines.length >= 2, true, 'Claude and Codex each have a line')
assert.ok(lines.some((op) => op.stroke === '#D97757') && lines.some((op) => op.stroke === '#10A37F'), 'one colour per provider')
for (const label of ['1y', '30d', '7d', '1d']) {
  assert.ok(chart.ops.some((op) => op.op === 'text' && op.text === label), `the age axis is labelled ${label}`)
}
for (const label of ['1h', '6h']) {
  assert.ok(!chart.ops.some((op) => op.op === 'text' && op.text === label), `the age axis has no ${label} tick`)
}
// One day is the finest unit: the right edge, and any younger age sits there.
assert.equal(vm.call('recent'), DAY, 'the finest unit is one day')
assert.equal(vm.call('fraction', DAY), 1, 'one day ago is the right edge')
assert.equal(vm.call('fraction', HOUR), 1, 'an hour ago is not a finer place than a day')
assert.equal(vm.call('smoothing'), 0.175, 'the smoothing kernel is half its previous width')
// A provider with no data for the measure is named as such, not drawn.
const legend = JSON.stringify(find(first, 'usagetrend.legend'))
assert.match(legend, /Grok · no data/, 'Grok is marked missing for dollars')
assert.match(legend, /Cursor · no data/, 'Cursor is marked missing for dollars')
// The measures sit apart, and the chosen one stands out.
const buttons = first.children.find((c) => c.type === 'hstack' && (c.children || []).some((b) => b.id === 'usagetrend.measure.code'))
assert.ok(buttons && buttons.spacing >= 16, 'the measure buttons sit apart')
assert.equal(buttons.children.find((b) => b.id === 'usagetrend.measure.dollars').style, 'prominent')

// Each column is the mean rate over the span it covers: a steady $240 a
// day, whether counted by the day or by the hour, reads $240 a day
// everywhere it is drawn from.
const claude = db.prepare("SELECT start, seconds, dollars, tokens, code FROM usage_trend WHERE provider = 'claude' ORDER BY start").all()
const cols = vm.call('columns', claude.map((r) => ({ ...r })), 'dollars', 200, NOW, claude[0].start)
for (let i = 0; i < cols.length; i++) {
  if (cols[i] == null) continue
  assert.ok(Math.abs(cols[i] - 240) < 0.5, `column ${i} reads ${cols[i]} a day, not 240`)
}
// The trend at each point is a time-weighted mean, so a steady rate stays
// exactly that rate, and a spike spreads to its neighbours.
const SMOOTHING = 0.175
const N = 200
const steady = vm.call('smoothed', cols, N, SMOOTHING)
for (let i = 0; i < N; i++) {
  if (steady[i] == null) continue
  assert.ok(Math.abs(steady[i] - 240) < 0.5, `a steady $240 a day reads ${steady[i]} at column ${i} once smoothed`)
}
const spike = new Array(60).fill(0)
spike[30] = 1000
const spread = vm.call('smoothed', spike, 60, 2 * Math.log(365 * 24) / 60)
assert.ok(spread[30] < 1000 && spread[29] > 0 && spread[31] > 0, 'a spike spreads to its neighbours')

// What the owner saw (trio.png): lines diving to the floor and back with
// each night, and Codex, at work all week, falling to zero. Work on a day
// and night cycle, twelve hours on and twelve off, for a fortnight:
const colOf = (age) => Math.min(N - 1, Math.floor(vm.call('fraction', age) * N))
const shifts = []
for (let t = NOW - 14 * DAY; t < NOW; t += HOUR) {
  if (Math.floor((t % DAY) / HOUR) < 12) shifts.push({ start: t, seconds: HOUR, dollars: 20, tokens: 0, code: 0 })
}
const shiftTrend = vm.call('smoothed', vm.call('columns', shifts, 'dollars', N, NOW, null), N, SMOOTHING)
// The last few days can show the shift. It does not dominate: across the
// fortnight the trend stays between half and one and a half times the
// $240 a day mean, never a drop to the floor and never the raw shift.
for (let i = colOf(13 * DAY); i <= colOf(DAY); i++) {
  const v = shiftTrend[i]
  if (v == null) continue
  assert.ok(v > 240 * 0.5 && v < 240 * 1.5, `at column ${i} the trend reads ${v}, a single day dominating the mean`)
}
// A few days further back the same cycle has washed out.
for (let i = colOf(6 * DAY); i <= colOf(4 * DAY); i++) {
  assert.ok(shiftTrend[i] > 240 * 0.8 && shiftTrend[i] < 240 * 1.2, `at column ${i} the trend reads ${shiftTrend[i]}, not near 240`)
}
// ...and nowhere from a day back does work every day read as none.
// Nothing finer than a day is drawn, so the last twelve idle hours are
// part of that day's rate, not a place of their own.
for (let i = colOf(13 * DAY); i <= colOf(DAY); i++) {
  if (shiftTrend[i] == null) continue
  assert.ok(shiftTrend[i] > 0, `column ${i} reads zero in a fortnight of daily work`)
}
// Codex worked only in the last week: at a week back it reads above zero.
const codex = db.prepare("SELECT start, seconds, dollars, tokens, code FROM usage_trend WHERE provider = 'codex' ORDER BY start").all().map((r) => ({ ...r }))
const codexTrend = vm.call('smoothed', vm.call('columns', codex, 'dollars', N, NOW, claude[0].start), N, SMOOTHING)
assert.ok(codexTrend[colOf(7 * DAY)] > 1, `Codex reads ${codexTrend[colOf(7 * DAY)]} a week back, though it worked all that week`)
// A real gap stays honest: nothing at all from 300 days back to 20 days
// back reads exactly zero in the middle of that span.
const gappy = [
  { start: NOW - 320 * DAY, seconds: 20 * DAY, dollars: 2000, tokens: 0, code: 0 },
  { start: NOW - 20 * DAY, seconds: 20 * DAY, dollars: 2000, tokens: 0, code: 0 },
]
const gapTrend = vm.call('smoothed', vm.call('columns', gappy, 'dollars', N, NOW, null), N, SMOOTHING)
assert.equal(gapTrend[colOf(77 * DAY)], 0, 'a span with no work at all reads zero')

// Time the service has not counted yet is unknown, not idle. A steady $240 a
// day counted only up to 12 hours, or 3 days, before now reads $240 right up
// to where the counts reach, and nothing after it (-1: not drawn).
for (const behind of [300, 12 * HOUR, 3 * DAY]) {
  const through = NOW - behind
  // The interval in progress holds only what was done up to then.
	const known = claude.filter((r) => r.start < through).map((r) => ({ ...r, dollars: r.dollars * Math.min(1, (through - r.start) / r.seconds) }))
  const line = vm.call('trended', known, 'dollars', N, NOW, claude[0].start, through)
  const end = line.findLastIndex((v) => v !== -1)
  for (let i = 0; i <= end; i++) assert.ok(Math.abs(line[i] - 240) < 0.5, `counts ${behind / HOUR}h old: column ${i} reads ${line[i]}, not 240`)
  if (behind < DAY) assert.equal(end, N - 1, 'under a day behind, the line still reaches the right edge')
  else assert.ok(end >= colOf(behind + 6 * HOUR) && end <= colOf(behind - 6 * HOUR), `the line ends at column ${end}, not where the counts do`)
}
// A real stop inside counted time still falls: nothing for the last two days.
const stopped = claude.filter((r) => r.start < NOW - 2 * DAY).map((r) => ({ ...r }))
assert.equal(vm.call('trended', stopped, 'dollars', N, NOW, claude[0].start, NOW)[N - 1], 0, 'work that stopped reads zero')

// On the chart, a provider whose trend falls below the floor drops to it
// once and stops; it never runs along the floor or spikes off it.
for (const op of lines) {
  const ys = op.d.filter((_, k) => k % 3 === 2)
  const floor = Math.max(...chart.ops.filter((o) => o.op === 'rect').map((o) => o.y + o.h))
  for (let k = 1; k < ys.length; k++) {
    assert.ok(!(ys[k] >= floor - 0.01 && ys[k - 1] >= floor - 0.01), 'a line never runs along the floor')
  }
}

// The chart fills the height it is given, and the trend's rows together
// fit within it.
const tall = vm.call('view', 600, 900)
const tallChart = find(tall, 'usagetrend.chart')
assert.ok(tallChart.height > chart.height, `given 900 points, the chart is ${tallChart.height} tall, no taller than ${chart.height}`)
const tallLegend = find(tall, 'usagetrend.legend')
const used = 24 + 44 + tallChart.height + tallLegend.height + 3 * tall.spacing
assert.ok(used <= 900 && used >= 900 - 4, `the trend's rows take ${used} of 900 points`)
const short = vm.call('view', 600, 100)
assert.equal(find(short, 'usagetrend.chart').height, chart.height, 'a short space keeps the chart at its least height, to scroll')

// Every measure's chart reads how far the counts reach from the service: with
// them three days old, no line reaches the right three days, and none falls
// to the floor on the way there.
const right = (c) => { const r = c.ops.find((o) => o.op === 'rect'); return r.x + r.w }
const floorOf = (c) => { const r = c.ops.find((o) => o.op === 'rect'); return r.y + r.h }
const ended = []
db.prepare('UPDATE usage_trend_source SET updated_at = ? WHERE pk = 1').run(NOW)
for (const [i, measure] of ['dollars', 'tokens', 'code'].entries()) {
  vm.call('action', `usagetrend.measure.${measure}`)
  const saved = db.prepare('SELECT * FROM usage_trend WHERE start >= ?').all(NOW - 3 * DAY)
  db.prepare('DELETE FROM usage_trend WHERE start >= ?').run(NOW - 3 * DAY)
  db.prepare('UPDATE usage_trend_source SET updated_at = ? WHERE pk = 1').run(NOW - 3 * DAY + i)
  mono += 60
  const behind = find(vm.call('view', 600), 'usagetrend.chart')
  const paths = behind.ops.filter((o) => o.op === 'path')
  assert.ok(paths.length > 0, `${measure}: lines are drawn`)
  for (const op of paths) {
    assert.ok(op.d.at(-2) < right(behind) - 3, `${measure}: a line runs on past the counts`)
    assert.ok(op.d.at(-1) < floorOf(behind) - 1, `${measure}: uncounted time is drawn as a fall`)
  }
  ended.push(measure)
  for (const r of saved) insert.run(r.provider, r.start, r.seconds, r.dollars, r.tokens, r.code)
}
assert.equal(ended.length, 3)
db.prepare('UPDATE usage_trend_source SET updated_at = ? WHERE pk = 1').run(NOW)
mono += 60
vm.call('action', 'usagetrend.measure.dollars')

// Switching measure is local state: the chart redraws in code volume, and
// Grok is no longer called missing there.
assert.equal(vm.call('action', 'usagetrend.measure.code'), true)
assert.ok(invalidated > 0, 'the switch redraws')
const code = vm.call('view', 600)
assert.equal(find(code, 'usagetrend.measure.code').style, 'prominent')
assert.doesNotMatch(JSON.stringify(find(code, 'usagetrend.legend')), /no data/)
assert.match(find(code, 'usagetrend.chart').label, /commits a day/)

// Until the service's first count, the replica holds the source row with
// ready = 0 and perhaps no rows: the trend keeps its place and says it is
// still counting, never shows nothing.
db.exec('DELETE FROM usage_trend')
db.prepare('UPDATE usage_trend_source SET ready = 0, updated_at = ? WHERE pk = 1').run(NOW + 1)
mono += 60
assert.equal(vm.call('available'), true, 'a trend still being counted keeps its place')
const counting = vm.call('view', 600)
assert.match(find(counting, 'usagetrendStanding').text, /Counting the last year/)
assert.ok(find(counting, 'usagetrend.chart').ops.some((op) => op.op === 'text' && op.text === 'No data yet'), 'the chart says it has no data yet')
assert.ok(!find(counting, 'usagetrend.chart').ops.some((op) => op.op === 'text' && op.text.startsWith('$')), 'no figures on an empty axis')

console.log(`usage trend: ok (first view ${steps} steps, ${allocated} bytes)`)
