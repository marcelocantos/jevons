// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// The one icon for what is active (active.luau): one icon however many are
// running, its place kept at rest, a failure first and of another shape, a
// source that cannot be read said rather than hidden, and a Stop that stops
// only what it was drawn for.
import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'

const dir = new URL('../../padmod/bundle/', import.meta.url)
const modules = {}
for (const f of readdirSync(dir)) if (f.endsWith('.luau')) modules[f.slice(0, -5)] = readFileSync(new URL(f, dir), 'utf8')
modules.probe = `
local active = require("active")
local icons = require("icons")
local running, stopped, broken = {}, {}, false
active.source("one", function()
  if broken then error("no rows") end
  local out = {}
  for _, k in running do
    table.insert(out, { key = k, text = k .. " runs", detail = "5 minutes left", attention = k == "bad", stop = function()
      table.insert(stopped, k)
      table.remove(running, table.find(running, k))
    end })
  end
  return out
end)
active.source("two", function() return {} end)
local app = {}
function app.set(list, broke) running, broken = list, broke == true end
function app.look() active.refresh() return icons.resolve({ type = "vstack", children = { active.heading("Jevons"), active.signal() or { type = "spacer" }, active.overlay(390) } }).children end
function app.act(id) return active.action(id) end
function app.stopped() return stopped end
function app.back() return require("overlay").back("chat") end
return app`
const logs = []
const api = { now: () => 1, log: (m) => { logs.push(m) }, invalidate: () => null, after: () => 1 }
const vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
vm.load(modules, 'probe')
// The mark is a node of its own after the heading (nothing at rest: a spacer stands in), so its coming and going moves nothing before it.
const look = () => { const [heading, mark, sheet] = vm.call('look'); return { heading, icon: mark.type === 'hstack' ? mark.children[0] : undefined, mark, sheet } }
const texts = (n) => [n.text, ...Object.values(n.children ?? {}).flatMap(texts)].filter(Boolean)

const rest = look()
assert.equal(rest.heading.on_tap, undefined)
assert.equal(rest.icon, undefined, 'at rest there is no mark')
assert.equal(rest.heading.children.length, 1, 'the heading is only its name')
vm.call('act', 'active.open')
assert.equal(look().sheet, undefined, 'at rest there is nothing to open')

vm.call('set', ['a', 'b', 'bad'])
const on = look()
assert.equal(on.heading.children.length, rest.heading.children.length, 'three running: the heading is unchanged')
assert.match(on.icon.artwork, /^warning/)
assert.equal(on.heading.min_height, rest.heading.min_height)
assert.equal(on.mark.id, 'active.open.signal')
assert.ok(on.mark.on_tap && on.mark.min_width >= 48 && on.mark.min_height >= 48, 'the mark opens the list and is a thumb\'s size')
assert.ok(on.heading.min_height >= 48)
vm.call('act', 'active.open')
let { sheet } = look()
assert.deepEqual(texts(sheet).filter(t => /runs/.test(t)), ['bad runs', 'a runs', 'b runs'], 'what failed is first')
const stops = []
;(function walk(n) { if (n.id?.startsWith('active.stop.')) stops.push(n); Object.values(n.children ?? {}).forEach(walk) })(sheet)
assert.equal(stops.length, 3)
;(function walk(n, within) {
  assert.ok(!within || !Object.keys(n.children ?? {}).length, 'what has the scrim\'s name holds nothing: iOS reads a container\'s label for all it holds')
  ;Object.values(n.children ?? {}).forEach(c => walk(c, within || c.id === 'active.dismiss'))
})(sheet, false)
assert.ok(stops.every(s => (s.min_height ?? s.content.min_height) >= 48 && s.title === 'Stop'))

vm.call('act', 'activePanel')
assert.ok(look().sheet, 'a tap between the rows leaves the sheet open')
vm.call('act', 'active.stop.one.gone')
assert.equal(Object.keys(vm.call('stopped') ?? {}).length, 0, 'a Stop for something that has ended stops nothing else')
vm.call('act', 'active.stop.one.bad')
assert.deepEqual(vm.call('stopped'), ['bad'])
assert.match(look().icon.artwork, /^active/)
assert.equal(vm.call('back'), true, 'back closes the sheet')
assert.equal(look().sheet, undefined)
vm.call('act', 'active.open')
assert.ok(look().sheet)
vm.call('act', 'usage.open')
assert.equal(look().sheet, undefined, 'it gives way to what else the bar opens')
vm.call('act', 'active.open')
vm.call('set', [])
assert.equal(look().sheet, undefined, 'it closes with nothing left to list')
vm.call('set', ['a'], true)
const broke = look()
assert.match(broke.icon.artwork, /^warning/)
assert.match(broke.heading.label, /Could not check one/)
assert.ok(logs.some(l => /no rows/.test(l)))
vm.close()
console.log('active: ok')
