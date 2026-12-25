// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// A view crosses from Luau to the host whole, however deep the part of it
// is. The bridges once dropped everything past 32 tables and said nothing:
// the fingerprint mark on Run on Mac, under a code block in a topic's card,
// lost its drawing's paths and was drawn as an empty white disc.

import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'

const dir = new URL('../../padmod/bundle/', import.meta.url)
const modules = Object.fromEntries(readdirSync(dir).filter((f) => f.endsWith('.luau'))
  .map((f) => [f.slice(0, -5), readFileSync(new URL(f, dir), 'utf8')]))

// A button marked for a fingerprint, `nest` stacks down, built by icons.luau.
const APP = `
local icons = require("icons")
return { view = function(nest)
	local node = { type = "button", id = "run", title = "Run on Mac", fingerprint = true }
	for i = 1, nest do node = { type = "vstack", id = "v" .. i, children = { node } } end
	return icons.resolve(node)
end, echo = function(v) return v end }`

const vm = await createVM({ hostNames: [], host: {} })
vm.load({ ...modules, main: APP }, 'main')

const paths = (node, found = []) => {
  if (Array.isArray(node)) node.forEach((n) => paths(n, found))
  else if (node && typeof node === 'object') {
    if (node.op === 'path') found.push(node.d)
    Object.values(node).forEach((n) => paths(n, found))
  }
  return found
}

// Twelve stacks: what a topic's card, its scroll, its markdown and a code
// block's extra row come to.
const view = vm.call('view', 12)
const ridges = paths(view)
assert.equal(ridges.length, 4, 'every ridge of the mark reaches the host')
assert.ok(ridges.every((d) => Array.isArray(d) && d[0] === 'M' && d.every((v) => v !== null)), 'each with its whole path')

// And back: what the host hands Luau is as whole.
assert.deepEqual(vm.call('echo', view), view)
console.log('ok    a deep view crosses the bridge whole, both ways')
