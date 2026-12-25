// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// The pad draws every usage-bar state the way the meter's presentation spec
// says (t3-plugins usage/usage-states.md), from the meter's served contract
// (pace_contract.json, a copy of usage/testdata/pace-contract.json):
//
//   - the marker sits where the served pace line stands at the pad's own clock,
//     not at elapsed time, and it moves with that clock without any new row;
//   - a reading, 0% and 0.3% included, always draws a divot of at least 3 points,
//     and its number stays true;
//   - an exhausted window is an empty bar with a red outline, marker kept;
//   - a window with no reading is a dashed empty outline, no marker;
//   - a stale provider's bars are the last known reading in its band colour at
//     half strength, no outline, marker kept (only the fill is dimmed); the one
//     stale rule moves a provider to that look when the served stale_at deadline
//     passes;
//   - every name, vendor and state is the meter's, served: the pad keeps no
//     name table and no state rule (the source is scanned for them);
//   - there is no separate look for a window with almost nothing used.

import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'

const contract = JSON.parse(readFileSync(new URL('./pace_contract.json', import.meta.url), 'utf8'))
const NOW = Date.parse(contract.computed_at) / 1000
const BAR_TOP = 6
const BAR_HEIGHT = 28
const MIN_FILL = 1.5

const dir = new URL('../../padmod/bundle/', import.meta.url)
const modules = {}
for (const f of readdirSync(dir)) if (f.endsWith('.luau')) modules[f.slice(0, -5)] = readFileSync(new URL(f, dir), 'utf8')
modules.statetest = `
local usage = require("usage")
local clock = require("clock")
clock.wall = function() return ${NOW} + clock.uptime() - 1000 end
local app = {}
function app.step() usage.step() end
function app.meter() return usage.meter() end
return app`

const db = new DatabaseSync(':memory:')
db.exec(readFileSync(new URL('../../service/chat.sql', import.meta.url), 'utf8'))
const ms = (iso) => (iso ? Date.parse(iso) : 0)
contract.backends.forEach((b, i) => {
  db.prepare(`INSERT INTO usage_limit_backend
    (provider, active, ord, display_name, driver, label, company, status, reason, stale, stale_reason, as_of, stale_after)
    VALUES (?, 1, ?, '', '', ?, ?, ?, ?, ?, '', ?, ?)`)
    .run(b.provider, i, b.label, b.company, b.status, b.reason, b.stale ? 1 : 0, ms(b.success_at || b.fetched_at), ms(b.stale_at))
  b.windows.forEach((w, j) => {
    // The replica holds the pace line, never the point on it (that moves each
    // minute). The contract's pace is the line's value at its own clock.
    const start = ms(w.resets_at) - w.limit_window_seconds * 1000
    const line = w.pace_percent == null ? [] : [[start, 0], [NOW * 1000, w.pace_percent], [ms(w.resets_at), 100]]
    db.prepare(`INSERT INTO usage_limit
      (provider, name, model, active, ord, used_percent, remaining_percent, band, resets_at, limit_seconds, state, label, short_label, family, history, pace_line)
      VALUES (?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '[]', ?)`)
      .run(b.provider, w.name, w.model, j, w.used_percent ?? null, w.remaining_percent ?? null, w.band, ms(w.resets_at),
        w.limit_window_seconds, w.state, w.label, w.short_label, w.group ?? '', JSON.stringify(line))
  })
})
db.exec("INSERT INTO usage_limit_source VALUES (1, 'contract', 0, '', 0)")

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
const vm = await createVM({ hostNames: ['now', 'log', 'screen', 'measure_text', 'chat_query', 'invalidate', 'after', 'cancel'], host })
vm.load(modules, 'statetest')
vm.call('step')
const ops = vm.call('meter').ops

// The bars in drawing order: a bar starts at each track rect (the only rect
// drawn with a fill and no stroke at full bar height); the ops that follow
// until the next track are its own.
const tracks = ops.filter((op) => op.op === 'rect' && op.h === BAR_HEIGHT && op.fill && !op.stroke)
const bars = tracks.map((t) => {
  const own = ops.filter((op) => {
    const x = op.x ?? op.x1
    return typeof x === 'number' && x >= t.x - 0.01 && x < t.x + t.w - 0.01 && op !== t
  })
  return {
    fill: own.find((op) => op.op === 'rect' && op.fill && !op.stroke && op.y + op.h === BAR_TOP + BAR_HEIGHT),
    outline: own.find((op) => op.op === 'rect' && op.stroke && !op.dash),
    dashed: own.find((op) => op.op === 'rect' && op.dash),
    tick: own.find((op) => op.op === 'line'),
  }
})
const windows = contract.backends.flatMap((b) => b.windows.map((w) => ({ ...w, stale: b.stale })))
assert.equal(bars.length, windows.length, 'one bar per served window')
const barOf = (label) => bars[windows.findIndex((w) => w.label === label)]
const tickAt = (bar) => 100 * (1 - (bar.tick.y1 - BAR_TOP) / BAR_HEIGHT)

// The marker is the meter's pace, not elapsed time.
{
  const w = windows.find((x) => x.label === 'Week')
  assert.ok(Math.abs(tickAt(barOf('Week')) - w.pace_percent) < 0.01, 'the tick sits at the pace line\'s value now')
  assert.ok(Math.abs(tickAt(barOf('Week')) - (100 * 130) / 168) > 10, 'and not at the elapsed share')
}
// Pace moves with the pad's clock alone: no row changes, the marker does.
{
  const w = windows.find((x) => x.label === 'Week')
  const before = tickAt(barOf('Week'))
  const rows = JSON.stringify(db.prepare('SELECT * FROM usage_limit').all())
  mono += 600 // inside the provider's served freshness, so the marker is still drawn
  const moved = vm.call('meter').ops
  assert.equal(JSON.stringify(db.prepare('SELECT * FROM usage_limit').all()), rows, 'the replica did not change')
  const tick = moved.filter((op) => op.op === 'line')[0]
  const after = 100 * (1 - (tick.y1 - BAR_TOP) / BAR_HEIGHT)
  const expected = (100 - w.pace_percent) * 600 / (Date.parse(w.resets_at) / 1000 - NOW)
  assert.ok(after > before && Math.abs(after - before - expected) < 0.001, `the marker advanced ${after - before} points in ten minutes; the line says ${expected}`)
  mono -= 600
}
// Normal: filled to used in the band colour, marker shown.
{
  const bar = barOf('Week')
  assert.ok(Math.abs(bar.fill.h - BAR_HEIGHT * 0.6) < 0.01)
  assert.ok(!bar.outline && bar.tick)
}
// Exhausted: empty, red outline, marker shown.
{
  const bar = barOf('Fable')
  assert.ok(!bar.fill, 'an exhausted bar is empty')
  assert.ok(bar.outline, 'with an outline')
  assert.ok(bar.tick, 'and its marker')
}
// A reading always shows a divot, and never the old green outline.
for (const label of ['Opus', 'Haiku']) {
  const bar = barOf(label)
  assert.ok(bar.fill && bar.fill.h >= MIN_FILL, `${label} draws a divot of at least ${MIN_FILL}`)
  assert.ok(!bar.outline, `${label} has no separate low-usage outline`)
  assert.ok(bar.tick, `${label} keeps its marker`)
}
// Missing: dashed empty outline, no marker, no fill.
{
  const bar = barOf('Gone')
  assert.ok(bar.dashed && !bar.fill && !bar.tick)
}
// Stale: the last known fill in its band colour at half strength, no outline, marker kept.
const BAND_HEX = { ok: '#10B981', ahead: '#D97706', hot: '#EF4444', under: '#2563EB', locked: '#7C3AED' }
{
  const stale = windows.findIndex((w) => w.stale)
  const bar = bars[stale]
  assert.ok(bar.fill && !bar.outline, 'a stale provider draws the last reading, with no outline')
  assert.ok(bar.tick, 'and keeps its pace marker')
  assert.ok(Math.abs(tickAt(bar) - windows[stale].pace_percent) < 0.01, 'at the served pace')
  assert.equal(bar.fill.fill, BAND_HEX[windows[stale].band] + '80', 'in its band colour, dimmed')
  assert.notEqual(bars[windows.findIndex((w) => w.label === 'Week')].fill.fill.length, bar.fill.fill.length, 'a fresh bar is not dimmed')
}
// The number stays true: the label carries the real figures.
{
  const meter = vm.call('meter')
  assert.match(meter.label, /Claude Haiku 0%/)
}
// The one stale rule: the served stale_after deadline reached by the clock turns a
// fresh provider into the stale look, without a new reading.
{
  mono += 20 * 60
  const later = vm.call('meter').ops
  const ticks = later.filter((op) => op.op === 'line').length
  assert.equal(ticks, ops.filter((op) => op.op === 'line').length, 'a bar going stale keeps its marker')
}
// A grey mark is the bar's only sign of a reading that is not current: the
// meter draws no words (owner, 2026-12-24).
assert.deepEqual(vm.call('meter').ops.filter((op) => op.op === 'text'), [])
// The source holds no name table, state rule or provider filter.
{
  const source = readFileSync(new URL('usage.luau', dir), 'utf8')
  for (const forbidden of [/PROVIDER_NAMES/, /"weekly"/, /"monthly"/, /bedrock/i, /status ~= "available"/, /remaining_percent\) then/]) {
    assert.ok(!forbidden.test(source), `usage.luau must not contain ${forbidden}`)
  }
}
vm.close()
console.log('usage states: ok')
