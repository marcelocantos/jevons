// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// The Mac's status in the chat's bar (loadmon 🎯T99), drawn from the replica
// rows of the real schema: the four bars of Loadmon's menu bar, a slash when
// Loadmon is silent, a mark when something is wrong, and a panel that opens
// on a tap and closes on a tap outside it.

import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'

const dir = new URL('../../padmod/bundle/', import.meta.url)
const modules = {}
for (const f of readdirSync(dir)) if (f.endsWith('.luau')) modules[f.slice(0, -5)] = readFileSync(new URL(f, dir), 'utf8')
modules.machinetest = `
local machine = require("machine")
local app = {}
function app.step() machine.step() end
function app.meter() return machine.meter() end
function app.overlay() return machine.overlay() end
function app.action(id) return machine.action(id) end
return app`

const db = new DatabaseSync(':memory:')
db.exec(readFileSync(new URL('../../service/chat.sql', import.meta.url), 'utf8'))
let connection = 'live'
// An unfolded Fold's width; 412 is a folded one.
let screenWidth = 900
const host = (name, args) => {
  switch (name) {
    case 'now': return 1000
    case 'screen': return { width: screenWidth, height: 1000 }
    case 'chat_info': return { state: connection }
    case 'chat_query': return db.prepare(args[0]).all(...(Array.isArray(args[1]) ? args[1] : [])).map((r) => ({ ...r }))
    default: return null
  }
}
const vm = await createVM({ hostNames: ['now', 'log', 'screen', 'chat_info', 'chat_query', 'invalidate'], host })
vm.load(modules, 'machinetest')

// Nothing from the service: no widget at all.
vm.call('step')
assert.equal(vm.call('meter'), null)

let revision = 0
const status = (over = {}) => {
  const s = { level: 'ok', cpu_state: 'ok', memory_state: 'ok', disk_state: 'ok', advice: '', problem: '', problem_since: 0, ...over }
  db.prepare('DELETE FROM machine_status').run()
  db.prepare('INSERT INTO machine_status (machine, revision, level, cpu_state, memory_state, disk_state, advice, problem, problem_since) VALUES (?,?,?,?,?,?,?,?,?)')
    .run('mac', ++revision, s.level, s.cpu_state, s.memory_state, s.disk_state, s.advice, s.problem, s.problem_since)
}
const metrics = { cpu: 70, gpu: 0, net: 5, disk_io: 20, disk_io_external: 12, mem: 68, mem_pressure: 1, disk_free_gib: 223, disk_hours_to_full: 59,
  storage_internal: 84, storage_external: 92, storage_external_free_gib: 88 }
for (const [k, v] of Object.entries(metrics)) db.prepare('INSERT INTO machine_metric (machine, metric, value) VALUES (?,?,?)').run('mac', k, v)
db.prepare('INSERT INTO machine_workload (machine, workload, name, cpu_cores, written_bytes) VALUES (?,?,?,?,?)').run('mac', 't3:a', 'Tarnby: build server', 3, 36e6)
db.prepare('INSERT INTO machine_workload (machine, workload, name, cpu_cores, written_bytes) VALUES (?,?,?,?,?)').run('mac', 'svc:b', 'bullseye', 0.5, 850e6)
db.prepare('INSERT INTO machine_incident (machine, incident, severity, rule, opened, name, finding) VALUES (?,?,?,?,?,?,?)').run('mac', 520, 'warn', 'orphan', 1000 * 1000, 'go-build-cache', 'It grew 43.6 GiB since 21:15.')
status()
vm.call('step')

const meter = () => vm.call('meter')
// A fill is a rectangle, or (a half of the storage bar) a path: its box.
const box = (o) => {
  if (o.op !== 'path') return o
  const xs = [], ys = []
  for (let i = 0; i < o.d.length; i++) if (typeof o.d[i] === 'number') { xs.push(o.d[i]); ys.push(o.d[++i]) }
  return { fill: o.fill, x: Math.min(...xs), w: Math.max(...xs) - Math.min(...xs), y: Math.min(...ys), h: Math.max(...ys) - Math.min(...ys) }
}
const bars = () => meter().ops.filter((o) => /^#(4D8CFF|B06BFF|3DB899|E0A33B|994D21|ED5C73|408600|8C7800)/.test(o.fill ?? '')).map(box)
assert.equal(meter().id, 'machine.open')
// Bars with something to show (GPU is at nothing); heights follow the values.
// Order is Loadmon's popover legend: CPU, GPU, memory, net, disk I/O, storage;
// the last two are split, internal then external.
const shown = () => bars().map((o) => [o.fill, Math.round(o.h * 10) / 10])
assert.deepEqual(shown(), [['#4D8CFF', 19.6], ['#ED5C73', 19], ['#3DB899', 3], ['#E0A33B', 5.6], ['#994D21', 3.4], ['#408600', 23.5], ['#8C7800', 25.8]])
assert.match(meter().label, /CPU 70%, GPU 0%, Memory 68%, Net 5%, Disk I\/O 20% internal, 12% external, Storage 84% internal, 92% external/)
// Storage is one bar in two halves that meet: 30% wider than the others, no
// line or gap between them.
const [plain, left, right] = [bars()[0], bars().at(-2), bars().at(-1)]
assert.ok(Math.abs(left.w + right.w - 1.3 * plain.w) < 1e-9, 'storage is 30% thicker')
assert.ok(Math.abs(left.x + left.w - right.x) < 1e-9, 'the halves meet')
// Disk I/O is split the same way: the same width, the halves meeting, and in
// front of storage with a plain gap between.
const [ioLeft, ioRight] = [bars().find((o) => o.fill === '#E0A33B'), bars().find((o) => o.fill === '#994D21')]
assert.ok(Math.abs(ioLeft.w + ioRight.w - 1.3 * plain.w) < 1e-9, 'disk I/O is 30% thicker')
assert.ok(Math.abs(ioLeft.x + ioLeft.w - ioRight.x) < 1e-9, 'the I/O halves meet')
assert.ok(ioRight.x + ioRight.w < left.x, 'disk I/O comes before storage')
assert.ok(!meter().ops.some((o) => o.op === 'line'), 'no dividing line')
assert.ok(right.x + right.w <= meter().width, 'it fits the widget')
// No external volume: the left half only, the right a faint track.
const external = db.prepare("UPDATE machine_metric SET value = ? WHERE metric = ?")
external.run(-1, 'storage_external')
status()
vm.call('step')
assert.ok(!bars().some((o) => o.fill === '#8C7800') && bars().some((o) => o.fill === '#408600'))
assert.match(meter().label, /84% internal, none external/)
assert.ok(meter().ops.some((o) => o.fill === '#26364B0B'), 'the absent half is faint')
external.run(92, 'storage_external')
// No external disk: disk I/O keeps its left half and a faint right one, as storage does.
const externalIO = db.prepare("UPDATE machine_metric SET value = ? WHERE metric = 'disk_io_external'")
externalIO.run(-1)
status()
vm.call('step')
assert.ok(!bars().some((o) => o.fill === '#994D21') && bars().some((o) => o.fill === '#E0A33B'))
assert.match(meter().label, /Disk I\/O 20% internal, none external/)
// An older Loadmon says nothing of external disk I/O: one plain bar, as before the split.
externalIO.run(-2)
status()
vm.call('step')
const old = bars().find((o) => o.fill === '#E0A33B')
assert.ok(!bars().some((o) => o.fill === '#994D21'))
assert.ok(Math.abs(old.w - plain.w) < 1e-9, 'disk I/O is one plain bar')
assert.match(meter().label, /Net 5%, Disk I\/O 20%, Storage 84% internal/)
assert.ok(bars().at(-1).x + bars().at(-1).w <= meter().width, 'it fits the widget')
externalIO.run(12)
status()
vm.call('step')
assert.ok(!meter().ops.some((o) => o.r === 3.5), 'no mark while all is well')

status({ level: 'critical', memory_state: 'critical', advice: 'Hold heavy work.' })
vm.call('step')
assert.ok(meter().ops.some((o) => o.r === 3.5 && o.fill === '#EF4444'), 'a critical machine is marked')

status({ problem: "Loadmon isn't answering." })
vm.call('step')
assert.ok(meter().ops.some((o) => o.op === 'line'), 'a silent Loadmon is slashed')
assert.ok(bars().every((o) => o.fill.endsWith('80')), 'its last bars are faded')

status()
connection = 'error'
vm.call('step')
assert.ok(bars().every((o) => o.fill.endsWith('80')), 'offline from Jevons, the bars are last known')
connection = 'live'

// The panel.
const texts = (node, out = []) => {
  if (!node || typeof node !== 'object') return out
  if (node.type === 'text') out.push(node.text)
  for (const c of Array.isArray(node.children) ? node.children : []) texts(c, out)
  return out
}
assert.equal(vm.call('overlay'), null)
assert.equal(vm.call('action', 'machine.open'), true)
const panel = vm.call('overlay')
const said = texts(panel).join('\n')
// The scrim lies beside the card and holds nothing; the card keeps its own taps.
const [scrim, holder] = panel.children
assert.deepEqual([scrim.id, scrim.on_tap, Object.keys(scrim.children ?? {}).length], ['machine.dismiss', true, 0])
assert.deepEqual([holder.children[0].id, holder.children[0].on_tap], ['machinePanel', true])
assert.equal(vm.call('action', 'machinePanel'), true)
assert.ok(vm.call('overlay'), 'a tap on the card leaves it up')
assert.match(said, /Fine\./)
assert.match(said, /CPU\n70%\nGPU\n0%\nMemory, pressure normal\n68%\nNet\n5%\nDisk I\/O, internal\n20%\nDisk I\/O, external\n12%\nStorage, internal/)
assert.match(said, /Storage, internal\n223 GiB free · 84%\nStorage, external\n88 GiB free · 92%\nInternal full in about 2 days at this rate\./)
// The legend is two columns where there is room, one on a folded screen.
const all_nodes = (n, out = []) => {
  if (!n || typeof n !== 'object') return out
  out.push(n)
  for (const c of Array.isArray(n.children) ? n.children : []) all_nodes(c, out)
  return out
}
const legendRows = (p) => all_nodes(p).filter((n) => n.id?.startsWith('machine.legend.')).map((n) => n.children.map((c) => texts(c)[0]))
assert.deepEqual(legendRows(panel), [['CPU', 'GPU'], ['Memory, pressure normal', 'Net'], ['Disk I/O, internal', 'Disk I/O, external'], ['Storage, internal', 'Storage, external']])
screenWidth = 412
status()
vm.call('step')
const folded = vm.call('overlay')
assert.deepEqual(legendRows(folded), [])
assert.match(texts(folded).join('\n'), /Storage, internal\n223 GiB free · 84%\nInternal full in about 2 days at this rate\.\nStorage, external\n88 GiB free · 92%/)
screenWidth = 900
assert.doesNotMatch(said, /Free space/)
assert.match(said, /Tarnby: build server\n3 cores\nbullseye\n0\.5 cores/)
assert.match(said, /Top disk writes[\s\S]*bullseye\n811 MiB\nTarnby: build server\n34 MiB/)
assert.match(said, /Open incidents \(1\)/)
assert.match(said, /It grew 43\.6 GiB since 21:15\./)
assert.equal(vm.call('action', 'machine.dismiss'), true)
assert.equal(vm.call('overlay'), null)

// The history chart: first in the panel, above the free space, as high as
// the sections under it.
const chartOf = () => {
  const find = (n) => n?.id === 'machine.history' ? n : (Array.isArray(n?.children) ? n.children : []).map(find).find(Boolean)
  vm.call('action', 'machine.open')
  const found = find(vm.call('overlay'))
  vm.call('action', 'machine.dismiss')
  return found
}
const cpuLines = (c) => c.ops.filter((o) => o.op === 'path' && o.stroke === '#4D8CFF')
const points = (path) => Array.from({ length: path.d.length / 3 }, (_, i) => ({ x: path.d[i * 3 + 1], y: path.d[i * 3 + 2] }))
let chart = chartOf()
assert.equal(chart.height, 190)
assert.ok(chart.ops.some((o) => o.op === 'text' && o.text === 'No history yet'), 'a history not yet told is said')
assert.equal(cpuLines(chart).length, 0)

// The pad's wall clock is this machine's. A minute a time for the last quarter hour, ten
// minutes before that, two hours before that, with two hours missing (the Mac
// asleep), and a coarse interval the fine ones cover, which is not drawn.
const now = Math.floor(Date.now() / 1000)
const sample = (start, seconds, cpu) => db.prepare('INSERT INTO machine_sample (machine, start, seconds, cpu, gpu, net, disk_io, mem, disk_io_external, storage_internal, storage_external) VALUES (?,?,?,?,?,?,?,?,?,?,?)')
  .run('mac', start, seconds, cpu, 1, 2, 3, 70, 12, 84, 92)
for (let i = 15; i >= 1; i--) sample(now - 60 * i, 60, 40)
sample(now - 600, 600, 99)
for (let i = 3; i <= 20; i++) sample(now - 600 * i, 600, 20)
for (const i of [3, 4, 6, 7, 8]) sample(now - 7200 * i, 7200, 80)
status()
vm.call('step')
chart = chartOf()
const lines = cpuLines(chart)
assert.equal(lines.length, 2, 'a missing interval breaks the line rather than dropping it')
const all = lines.flatMap(points)
assert.ok(all.every((p, i) => i === 0 || p.x > all[i - 1].x), 'old to new, left to right')
assert.ok(Math.abs(all.at(-1).x - (chart.width - 2)) < 1, 'the newest ended interval is at the right edge')
const bottom = chart.height - 14
const top = 6
const level = (p) => Math.round((bottom - p.y) / (bottom - top) * 100)
assert.equal(level(all.at(-1)), 40, 'the newest point is a whole interval, not a part-filled one')
assert.ok(!all.some((p) => level(p) > 80), 'a coarse interval the fine ones cover is not drawn')
assert.deepEqual([...new Set(all.map(level))].filter((v) => [20, 40, 80].includes(v)).sort(), [20, 40, 80])
// Every name in the legend has a line in its key's colour, and says nothing
// of having none.
const legendColours = () => {
  vm.call('action', 'machine.open')
  const p = vm.call('overlay')
  vm.call('action', 'machine.dismiss')
  return { keys: all_nodes(p).filter((n) => n.id?.startsWith('machine.key.')).map((n) => [n.label, n.ops[0].fill]), said: texts(p).join('\n') }
}
let key = legendColours()
assert.equal(key.keys.length, 8)
for (const [name, colour] of key.keys) assert.ok(chart.ops.some((o) => o.op === 'path' && o.stroke === colour), `${name} has its line`)
assert.doesNotMatch(key.said, /No line/)
// A series with nothing to draw says so beside its name; the rest keep theirs.
db.prepare('UPDATE machine_sample SET storage_external = -1').run()
status()
vm.call('step')
chart = chartOf()
key = legendColours()
assert.ok(!chart.ops.some((o) => o.stroke === '#8C7800'), 'no line for a drive with no history')
assert.ok(chart.ops.some((o) => o.stroke === '#408600'))
assert.match(key.said, /Storage, external\n88 GiB free · 92%\nNo line: no history for it\./)
assert.equal(key.said.match(/No line/g).length, 1)
assert.doesNotMatch(chart.label, /Storage, external/)
// A service from before storage was kept: the chart still draws, and the
// three it lacks say so.
for (const column of ['disk_io_external', 'storage_internal', 'storage_external']) db.exec(`ALTER TABLE machine_sample DROP COLUMN ${column}`)
status()
vm.call('step')
chart = chartOf()
assert.ok(cpuLines(chart).length > 0)
assert.equal(legendColours().said.match(/No line/g).length, 3)
assert.deepEqual(chart.ops.filter((o) => o.op === 'text' && /^\d+[mhd]$/.test(o.text)).map((o) => o.text), ['7d', '1d', '6h', '1h', '10m', '1m'])
assert.ok(chart.ops.every((o) => o.x === undefined || o.x + (o.w ?? 0) <= chart.width + 0.5), 'nothing past the width')

console.log('machine: ok')
