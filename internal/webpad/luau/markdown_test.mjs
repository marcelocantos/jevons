// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// The folding Markdown view (markdown.luau): a reply's closing words are never
// behind a section's fold, and a panel's detail (bare, expanded) carries no
// control of its own: nothing that looks tappable does nothing (🎯T1457).

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'
const source = name => readFileSync(new URL('../../padmod/bundle/' + name + '.luau', import.meta.url), 'utf8')
// Each character is 8 points wide, 9 in bold: a stand-in for the device's own measure.
let asked = 0
const shownWords = t => t.replace(/\[([^\]]*)\]\([^)]*\)/g, '$1').replace(/[*`]/g, '')
const measure = ([nodes]) => {
  asked += nodes.length
  return nodes.map(n => ({ width: shownWords(n.text).length * (n.font.weight === 'bold' || n.text.includes('**') ? 9 : 8), height: 20 }))
}
const vm = await createVM({ hostNames: ['measure'], host: (name, args) => name === 'measure' ? measure(args) : null })
vm.load({
  links: source('links'), linkmenu: source('linkmenu'),
  system: source('system'),
  state: source('state'),
  markdown: source('markdown'),
  clock: source('clock'), replyimages: source('replyimages'), topicart: source('topicart'),
  probe: `
local md = require("markdown")
require("system").init({ capabilities = { measure = true } }, "test")
require("state").platform = "android"
return {
  platform = function(name) require("state").platform = name end,
  view = function(text, o)
    o.open = o.open or {}
    o.prefix = o.prefix or "m"
    o.size = 16
    o.color = "primary"
    md.begin()
    return md.view(text, o)
  end,
}`,
}, 'probe')

const walk = (node, fn) => {
  if (Array.isArray(node)) return node.forEach(n => walk(n, fn))
  if (node && typeof node === 'object') { fn(node); walk(node.children, fn) }
}
const nodes = tree => { const out = []; walk(tree, n => out.push(n)); return out }
const taps = tree => nodes(tree).filter(n => n.on_tap)
const texts = tree => nodes(tree).filter(n => n.type === 'text').map(n => n.text)

const reply = 'That fits two good options.\n\n## Riverside loop\nFlat and shaded, about **3 km**.\n\n## Ridge walk\nBetter views but steeper.\n\nI would pick the riverside loop.'

// Opened to its sections, the closing line is shown at the reply's level and no
// heading carries a fold of its own (each section is only its conclusion).
{
  const view = vm.call('view', reply, { level: 1 })
  assert.ok(texts(view).includes('I would pick the riverside loop.'), 'closing line shown')
  const folds = taps(view)
  assert.equal(folds.length, 1, 'only the reply\'s own fold is a control: ' + JSON.stringify(folds.map(f => f.text)))
  assert.match(folds[0].text, /Less/)
}

// A section's own further paragraphs stay behind it.
{
  const view = vm.call('view', '## A\nconclusion.\n\nMore detail about A that goes on.\n\n- one\n- two', { level: 1 })
  const shown = texts(view)
  assert.ok(shown.some(t => t.includes('conclusion')))
  assert.ok(taps(view).length >= 1)
}

// A panel's detail: bare and expanded, so there is no control at all.
{
  const detail = 'The loop is flat.\n\n## Options\n- **Posset:** easy.\n- **Crumble:** reheats well.\n\nMake ahead.'
  const view = vm.call('view', detail, { level: 1, expand_all: true, bare: true })
  assert.equal(taps(view).length, 0, 'no tappable fold in a bare, expanded detail')
  const shown = texts(view).join('|')
  assert.ok(shown.includes('Options') && shown.includes('Posset') && shown.includes('Make ahead.'))
  assert.ok(!shown.includes('Less') && !shown.includes('More'), 'no Less/More of its own')
}

// --- Tables ------------------------------------------------------------

const tableOf = (text, o = {}) => {
  const view = vm.call('view', text, { level: 1, bare: true, room: 290, ...o })
  return nodes(view).find(n => n.type === 'vstack' && n.children.some(r => r.type === 'hstack' && r.background))
}
const rowsOf = table => table.children.filter(n => n.type === 'hstack')
const wordsOf = row => row.children.map(c => c.text)
const widthsOf = row => row.children.map(c => c.width)
const sum = list => list.reduce((a, b) => a + b, 0)
const fitted = (table, room) => {
  assert.ok(table.width <= room, `table ${table.width} wider than its room ${room}`)
  for (const n of nodes(table)) if (n.type === 'hstack') assert.ok(sum(widthsOf(n)) + (table.padding?.[1] ?? 0) <= table.width, 'a row wider than its table')
}

// The owner's table (2026-12-21): it came out as one column on the Fold, whose
// host has no grid. It is rows of cells now, so no host needs one.
const owners = `| What you're doing | An update about every |
|---|---|
| Staying still | 5 minutes |
| Walking | 1 minute |
| Driving in town | 20 seconds |
| On the motorway | 10 seconds |`
{
  const table = tableOf('Here it is.\n\n' + owners)
  const rows = rowsOf(table)
  assert.equal(nodes(table).filter(n => n.type === 'grid').length, 0)
  assert.deepEqual(rows.map(wordsOf), [["What you're doing", 'An update about every'], ['Staying still', '5 minutes'],
    ['Walking', '1 minute'], ['Driving in town', '20 seconds'], ['On the motorway', '10 seconds']])
  for (const row of rows) assert.deepEqual(widthsOf(row), widthsOf(rows[0]), 'every row has the same columns')
  assert.ok(rows[0].background && !rows[1].background, 'the header is told apart')
  assert.ok(rows[0].children.every(c => c.font.weight === 'bold') && rows[1].children.every(c => !c.font.weight))
  assert.ok(rows.every(r => r.children.every(c => c.selectable && c.markdown)))
  fitted(table, 290)
  // With room, each column is as wide as its words, and the table no wider.
  const wide = tableOf(owners, { room: 900 })
  assert.deepEqual(widthsOf(rowsOf(wide)[0]), [17 * 9 + 21, 21 * 9 + 21])
}

// Alignment, inline Markdown, a pipe of the cell's own, short and long rows.
{
  const table = tableOf('| L | C | R |\n|:--|:-:|--:|\n| **b** | `a \\| b` | [w](https://example.com) |\n| one |\n| 1 | 2 | 3 | 4 |', { room: 600 })
  const rows = rowsOf(table)
  assert.deepEqual(rows[1].children.map(c => c.align), ['leading', 'center', 'trailing'])
  assert.deepEqual(rows[1].children.map(c => c.frame_align), ['topLeading', 'top', 'topTrailing'])
  assert.deepEqual(wordsOf(rows[1]), ['**b**', '`a | b`', '[w](https://example.com)'])
  assert.deepEqual(wordsOf(rows[2]), ['one', '', ''])
  assert.deepEqual(wordsOf(rows[3]), ['1', '2', '3'])
}

// Long cells wrap inside their columns; the short column keeps its own width.
{
  const long = 'a sentence that goes on for a good while and has to wrap to be read '.repeat(2).trim()
  const table = tableOf(`| Name | Notes |\n|--|--|\n| River | ${long} |`)
  assert.equal(widthsOf(rowsOf(table)[1])[0], 5 * 8 + 21)
  fitted(table, 290)
}

// Five columns do not fit a folded phone: a block for each row, each value
// beside its column's name, and nothing missing. Open, it is a table again.
{
  const wide = '| City | Weather | Temperature | Rainfall | Advice |\n|--|--|--|--|--|\n| Sydney | Sunny | 28 degrees | None | Sunscreen |\n| Hobart | Showers | 14 degrees |  | Umbrella |'
  const stacked = tableOf(wide)
  fitted(stacked, 290)
  const shown = texts(stacked)
  assert.deepEqual(shown, ['Sydney', 'Weather', 'Sunny', 'Temperature', '28 degrees', 'Rainfall', 'None', 'Advice', 'Sunscreen',
    'Hobart', 'Weather', 'Showers', 'Temperature', '14 degrees', 'Advice', 'Umbrella'])
  const open = tableOf(wide, { room: 700 })
  assert.equal(rowsOf(open).length, 3)
  assert.equal(rowsOf(open)[0].children.length, 5)
  fitted(open, 700)
}

// Under a heading or an item there is less room, and the table is laid out to it.
{
  const view = vm.call('view', '- one\n- two\n\n## Rates\nIn short.\n\n' + owners, { level: 1, bare: true, expand_all: true, room: 290 })
  const table = nodes(view).find(n => n.type === 'vstack' && n.children.some(r => r.type === 'hstack' && r.background))
  assert.deepEqual(table.padding, [0, 22, 0, 0])
  fitted(table, 290)
}

// However deep a reply nests, its view does not: a host drops what is more than
// 32 levels down, and the chat's frame takes most of them.
{
  const depth = v => v && typeof v === 'object' ? 1 + Math.max(0, ...Object.values(v).map(depth)) : 0
  const o = { level: 1, bare: true, expand_all: true, room: 290 }
  const flat = depth(vm.call('view', 'a\n\n' + owners, o))
  const deep = 'a\n\n# A\nOne.\n\nTwo.\n\n## B\n### C\n#### D\n' + owners + '\n\n- 1\n  - 2\n    - 3\n      - 4\n        - 5\n\n```\ncode\n```\n> q'
  const view = vm.call('view', deep, o)
  assert.equal(depth(view), flat, 'nesting in the text nests the view')
  assert.ok(['5', 'code', 'q', 'Walking'].every(t => texts(view).includes(t)))
  // Each list level is further in than the one above it.
  const rows = nodes(view).filter(n => n.type === 'hstack' && /^[1-5]$/.test(n.children[1]?.text ?? ''))
  const at = rows.map(r => r.padding[1])
  assert.deepEqual(at, [88, 110, 132, 154, 176])
}

// While it is written, letter by letter: a table from its first cell on, its
// pipes never shown as words, never fewer rows than before, never too wide.
{
  let before = 0
  const text = 'Here it is.\n\n' + owners
  for (let end = text.indexOf('|') + 3; end <= text.length; end++) {
    const view = vm.call('view', text.slice(0, end), { level: 1, bare: true, room: 290 })
    const table = nodes(view).find(n => n.type === 'vstack' && n.children.some(r => r.type === 'hstack' && r.background))
    const at = JSON.stringify(text.slice(0, end).split('\n').pop())
    assert.ok(table, 'no table at ' + at)
    assert.ok(!texts(view).some(t => t.includes('|')), 'pipes shown at ' + at)
    assert.ok(rowsOf(table).length >= before, 'a row went away at ' + at)
    before = rowsOf(table).length
    fitted(table, 290)
  }
  assert.equal(before, 5)
}

// The iPad centres what is in a fixed width, so its cells ask for a least and
// a most one: the same columns.
{
  const android = widthsOf(rowsOf(tableOf(owners))[1])
  vm.call('platform', 'ios')
  const cells = rowsOf(tableOf(owners))[1].children
  vm.call('platform', 'android')
  assert.ok(cells.every(c => c.width == null && c.min_width === c.max_width))
  assert.deepEqual(cells.map(c => c.min_width), android)
}

// Drawn again unchanged, nothing is measured again; a long table measures few of its cells.
{
  asked = 0
  tableOf('a\n\n' + owners)
  assert.equal(asked, 0, 'measured again')
  const many = '| N | Word |\n|--|--|\n' + Array.from({ length: 150 }, (_, i) => `| ${i} | word number ${i} |`).join('\n')
  tableOf(many)
  assert.ok(asked < 20, 'measured ' + asked)
}

// A table far too long for one view says how many rows it left out.
{
  const text = '| N | Word |\n|--|--|\n' + Array.from({ length: 300 }, (_, i) => `| ${i} | word |`).join('\n')
  const shown = texts(vm.call('view', text, { level: 1, bare: true, room: 290 }))
  assert.match(shown.at(-1), /^… \d+ more rows$/)
}

// A numbered item that folds keeps its number beside the chevron.
{
  const shown = texts(vm.call('view', 'Steps.\n\n1. one\n2. two\n   - more', { level: 1, bare: true }))
  assert.deepEqual(shown.slice(1), ['1.', 'one', '▸', '2. two'])
}

// A task's box stands in the marker's place.
{
  const shown = texts(vm.call('view', 'Jobs.\n\n- [x] packed\n- [ ] posted\n- [link](https://example.com)', { level: 1, bare: true }))
  assert.deepEqual(shown.slice(1), ['☑', 'packed', '☐', 'posted', '•', '[link](https://example.com)'])
}
vm.close()
console.log('markdown folds and tables: ok')
