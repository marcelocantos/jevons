// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Images in an agent's reply (replyimages.luau, markdown.luau): drawn in
// their place from the service's `reply_image` rows, said with their alt
// text while coming or when they cannot be had (never left out), a tap
// opens one whole, and a folded reply says how many it holds.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'
const source = name => readFileSync(new URL('../../padmod/bundle/' + name + '.luau', import.meta.url), 'utf8')

// The replica: rows of reply_image by src.
let rows = []
const chatQuery = ([sql, args]) => {
  if (sql.startsWith('SELECT pk, src')) return rows.map(({ data, full, ...r }) => r)
  if (sql.startsWith('SELECT data')) return rows.filter(r => r.pk === args[0]).map(r => ({ data: r.data }))
  if (sql.startsWith('SELECT full')) return rows.filter(r => r.pk === args[0]).map(r => ({ full: r.full }))
  throw new Error('no such table: reply_image')
}
const measure = ([nodes]) => nodes.map(n => ({ width: n.text.length * 8, height: 20 }))
const vm = await createVM({
  hostNames: ['measure', 'chat_query'],
  host: (name, args) => name === 'measure' ? measure(args) : name === 'chat_query' ? chatQuery(args) : null,
})
vm.load({
  links: source('links'), linkmenu: source('linkmenu'),
  system: source('system'),
  state: source('state'),
  clock: source('clock'),
  replyimages: source('replyimages'), topicart: source('topicart'),
  markdown: source('markdown'),
  probe: `
local md = require("markdown")
local ri = require("replyimages")
require("system").init({ capabilities = { measure = true } }, "test")
return {
  view = function(text, level)
    md.begin()
    ri.refresh()
    return md.view(text, { level = level, open = {}, prefix = "chat.fold.7", size = 16, color = "primary", room = 360 })
  end,
  tapped = function(id) return ri.tapped(id) end,
  whole = function(src, alt) return ri.whole(src, alt) end,
}`,
}, 'probe')

const walk = (node, fn) => {
  if (Array.isArray(node)) return node.forEach(n => walk(n, fn))
  if (node && typeof node === 'object') { fn(node); walk(node.children, fn) }
}
const nodes = tree => { const out = []; walk(tree, n => out.push(n)); return out }
const texts = tree => nodes(tree).filter(n => n.type === 'text').map(n => n.text)
const pictures = tree => nodes(tree).filter(n => n.type === 'drawing' && n.ops?.[0]?.op === 'image')

// The owner's reply of 2026-12-22, shortened: words, then two pictures on
// lines of their own.
const A = '/Users/owner/work/research/2026-12-20-rhrc-vs-gameb2-lighting/free-1.png'
const B = '/Users/owner/work/research/2026-12-20-rhrc-vs-gameb2-lighting/multiball-4-x3.png'
const reply = 'The new lighting method is fast because it approximates.\n\n**The judgement call.** Here are the renders:\n\n' +
  `![Level free-1](${A})\n\n![Four balls, 3× brightness](${B})\n\nSay if you like the AFTER look.`

// Before the service has them: each is said, with its alt text, as coming.
{
  rows = []
  const view = vm.call('view', reply, 1)
  assert.equal(pictures(view).length, 0)
  const said = texts(view).filter(t => t.startsWith('🖼'))
  assert.deepEqual(said, ['🖼 Level free-1 — loading the image…', '🖼 Four balls, 3× brightness — loading the image…'])
}

// Made: drawn in their place, as wide as there is room, with the alt text
// under each; the words around them stay.
{
  rows = [
    { pk: 1, src: A, hash: 'a', problem: '', width: 1280, height: 399, full_width: 2560, full_height: 798, at: 1, data: 'SMALL-A', full: 'FULL-A' },
    { pk: 2, src: B, hash: 'b', problem: '', width: 1280, height: 399, full_width: 0, full_height: 0, at: 1, data: 'SMALL-B', full: '' },
  ]
  const view = vm.call('view', reply, 1)
  const drawn = pictures(view)
  assert.equal(drawn.length, 2)
  assert.equal(drawn[0].ops[0].data, 'SMALL-A')
  assert.equal(drawn[0].width, 360)
  assert.equal(drawn[0].height, Math.round(360 * 399 / 1280))
  assert.ok(drawn.every(d => d.on_tap))
  const t = texts(view)
  assert.ok(t.includes('Level free-1') && t.includes('Four balls, 3× brightness'), 'captions')
  assert.ok(t.some(x => x.includes('Say if you like')), 'words after the pictures')
  assert.ok(!t.some(x => x.includes('![')), 'no Markdown left showing')
  // A tap opens it whole, the close look's copy over the one already drawn.
  const tap = vm.call('tapped', drawn[0].id)
  assert.equal(tap.src, A)
  const whole = vm.call('whole', tap.src, tap.alt)
  assert.deepEqual([whole.data, whole.small, whole.width, whole.height], ['FULL-A', 'SMALL-A', 2560, 798])
  const second = vm.call('whole', B, '')
  assert.deepEqual([second.data, second.width], ['SMALL-B', 1280])
}

// Folded (an older reply), the fold says the pictures are there.
{
  const view = vm.call('view', reply, 0)
  assert.ok(texts(view).some(t => /More · 2 images/.test(t)), JSON.stringify(texts(view)))
}

// One that cannot be had is said, with why; never left out.
{
  rows = [{ pk: 3, src: A, hash: '', problem: 'no such file', width: 0, height: 0, full_width: 0, full_height: 0, at: 2, data: '', full: '' }]
  const view = vm.call('view', reply, 1)
  assert.ok(texts(view).includes('🖼 Level free-1 — image unavailable (no such file)'))
}

// A picture inside words, and one in a list item, which cannot hold one.
{
  rows = [{ pk: 4, src: A, hash: 'a', problem: '', width: 100, height: 50, full_width: 0, full_height: 0, at: 3, data: 'S', full: '' }]
  const view = vm.call('view', `Intro.\n\nBefore ![x](<${A}> "t") after.\n\n- an item ![y](${B})`, 1)
  const t = texts(view)
  assert.ok(t.includes('Before') && t.includes('after.'), JSON.stringify(t))
  assert.equal(pictures(view)[0].width, 100, 'no wider than its pixels')
  assert.ok(t.includes('an item') && t.some(x => x.startsWith('🖼 y — ')), JSON.stringify(t)) // named once, under its row
}

// A service without the table: unavailable, with the alt text.
{
  rows = null
  const view = vm.call('view', reply, 1)
  assert.ok(texts(view).some(t => t.startsWith('🖼 Level free-1 — image unavailable')), JSON.stringify(texts(view)))
}

console.log('reply images: ok')
