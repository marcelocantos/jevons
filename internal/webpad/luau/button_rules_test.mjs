// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// How the app's buttons are drawn (make test-ui), from two owner
// corrections:
//
//   1. A button always has words (2026-12-14: a blank "Do it" button, and
//      the file delivery's "Send it to the agent" in white on white). A
//      button's words are never cut off: they wrap onto more lines.
//   2. Buttons whose outcomes differ (send and back, confirm and cancel)
//      sit side by side with a clear gap, never stacked tight ("very easy
//      to mistap"): decide.luau's row, 16 points apart.
//
// buttons.luau is the one place every button in every view goes through
// (icons.resolve), so these are checked three ways: the rule itself on
// hand-built views, every view the shipped app builds, and the source of
// every module (a table written outside the rules is caught at its line).

import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'

const dir = new URL('../../padmod/bundle/', import.meta.url)
const all = {}
for (const f of readdirSync(dir)) if (f.endsWith('.luau')) all[f.slice(0, -5)] = readFileSync(new URL(f, dir), 'utf8')

let failures = 0
async function check(name, fn) {
  try { await fn(); console.log(`ok    ${name}`) } catch (e) {
    failures++
    console.log(`FAIL  ${name}\n      ${e && e.stack ? e.stack.split('\n').slice(0, 6).join('\n      ') : e}`)
  }
}

// ---- What the rules say, over a built view tree ----
const MIN_GAP = 12
const isButton = (n) => n && typeof n === 'object' && n.type === 'button'
const weighty = (n) => n.style === 'prominent' || n.role === 'destructive'
const wordsOf = (n) => String(n.title ?? n.label ?? '')
const DISMISSAL = /^(cancel|back|decline|discard|dismiss|not now|no thanks|don't|do not|stop|close)\b/i
const VERTICAL = new Set(['section', 'vstack', 'form', 'list'])

/** Ids of the buttons and menus in a built tree that say nothing, or are cut off. */
export function labelProblems(node, path = '') {
  const found = []
  if (Array.isArray(node)) { node.forEach((c) => found.push(...labelProblems(c, path))); return found }
  if (node === null || typeof node !== 'object') return found
  const here = `${path}/${node.type ?? '?'}${node.id ? '#' + node.id : ''}`
  if (node.type === 'button' || node.type === 'menu') {
    const said = [node.title, node.label].some((v) => typeof v === 'string' && v.trim() !== '')
    const artwork = node.content != null || (node.icon != null && node.icon !== '')
    if (!said) found.push(here + (artwork ? ' (artwork with no label)' : ' (nothing written)'))
    if (node.type === 'button' && (node.lines !== undefined || node.line_limit !== undefined)) found.push(here + ' (line limit)')
    if (node.type === 'button' && typeof node.title === 'string' && node.title !== '' && node.height !== undefined) found.push(here + ' (fixed height)')
  }
  for (const v of Object.values(node)) if (v && typeof v === 'object') found.push(...labelProblems(v, here))
  return found
}

/** Pairs of adjacent buttons in a built tree that are too close, or stacked, for what they decide. */
export function decisionProblems(node, path = '') {
  const found = []
  if (Array.isArray(node)) { node.forEach((c) => found.push(...decisionProblems(c, path))); return found }
  if (node === null || typeof node !== 'object') return found
  const here = `${path}/${node.type ?? '?'}${node.id ? '#' + node.id : ''}`
  const kids = Array.isArray(node.children) ? node.children : []
  for (let i = 0; i + 1 < kids.length; i++) {
    const [a, b] = [kids[i], kids[i + 1]]
    if (!isButton(a) || !isButton(b)) continue
    const decides = [a, b].some((n) => n.role === 'destructive') ||
      ([a, b].some((n) => n.style === 'prominent') && [a, b].some((n) => n.role === 'cancel' || (!weighty(n) && DISMISSAL.test(wordsOf(n).trim()))))
    if (!decides) continue
    const gap = node.type === 'section' ? 0 : (node.spacing ?? 8)
    const pair = `${a.id ?? wordsOf(a)} | ${b.id ?? wordsOf(b)}`
    if (gap < MIN_GAP) found.push(`${here}: ${pair} are ${gap} points apart, under ${MIN_GAP}`)
    if (VERTICAL.has(node.type) && gap < 16) found.push(`${here}: ${pair} are stacked tight; put them side by side`)
  }
  for (const v of Object.values(node)) if (v && typeof v === 'object') found.push(...decisionProblems(v, here))
  return found
}

/** The owner's white on white: a prominent button directly in a section row. */
export function inkProblems(node, path = '') {
  const found = []
  if (Array.isArray(node)) { node.forEach((c) => found.push(...inkProblems(c, path))); return found }
  if (node === null || typeof node !== 'object') return found
  const here = `${path}/${node.type ?? '?'}${node.id ? '#' + node.id : ''}`
  if (node.type === 'section' && Array.isArray(node.children)) {
    for (const c of node.children) {
      if (isButton(c) && c.style === 'prominent' && c.role !== 'destructive' && !c.color) found.push(`${here}: ${c.id} is white words on a card's white`)
    }
  }
  for (const v of Object.values(node)) if (v && typeof v === 'object') found.push(...inkProblems(v, here))
  return found
}

const problems = (tree) => [...labelProblems(tree), ...decisionProblems(tree), ...inkProblems(tree)]

// ---- The rules, on hand-built views, through the shipped resolver ----
const logs = []
const host = (name, args) => { if (name === 'log') { logs.push(String(args[0])); return null } return null }
const mini = {
  theme: all.theme, icons: all.icons, buttons: all.buttons, phrase: all.phrase, decide: all.decide,
  main: `local icons = require("icons")
local decide = require("decide")
local app = {}
function app.resolve(tree) return icons.resolve(tree) end
function app.row(buttons, row) return decide.row(buttons, row) end
function app.gap() return decide.GAP end
return app`,
}
const vm = await createVM({ hostNames: ['log'], host, variant: 'wasm' })
vm.load(mini, 'main')
const resolve = (tree) => vm.call('resolve', tree)

// What the checks above would say about the same trees unsettled: they must be able to fail.
await check('the checks catch each fault (the rules are held by something that can fail)', () => {
  assert.equal(labelProblems({ type: 'button', id: 'x' }).length, 1)
  assert.equal(labelProblems({ type: 'button', id: 'x', icon: 'gear' }).length, 1)
  assert.equal(labelProblems({ type: 'button', id: 'x', title: 'A very long label', lines: 1 }).length, 1)
  assert.equal(labelProblems({ type: 'button', id: 'x', title: 'A very long label', height: 30 }).length, 1)
  assert.deepEqual(labelProblems({ type: 'button', id: 'x', icon: 'gear', label: 'Settings' }), [])
  const send = { type: 'button', id: 's', title: 'Send', style: 'prominent' }
  const back = { type: 'button', id: 'b', title: "Back, don't send yet", style: 'bordered' }
  assert.equal(decisionProblems({ type: 'vstack', children: [send, back] }).length, 2)
  assert.equal(decisionProblems({ type: 'section', children: [send, back] }).length, 2)
  assert.equal(decisionProblems({ type: 'hstack', spacing: 4, children: [send, back] }).length, 1)
  assert.deepEqual(decisionProblems({ type: 'hstack', spacing: 16, children: [send, back] }), [])
  assert.equal(inkProblems({ type: 'section', children: [send] }).length, 1)
})

await check('a button with nothing written on it shows its id and the log names it', () => {
  logs.length = 0
  const out = resolve({ type: 'vstack', children: [
    { type: 'button', id: 'chat.do_it' },
    { type: 'button', id: 'chat.blank', title: '   ', label: '' },
    { type: 'menu', id: 'chat.pick' },
    { type: 'button' },
  ] })
  const [a, b, m, anon] = out.children
  assert.equal(a.title, 'chat do it')
  assert.equal(b.title, 'chat blank')
  assert.equal(m.title, 'chat pick')
  assert.equal(anon.title, 'Unlabelled button')
  assert.deepEqual(problems(out), [])
  assert.equal(logs.length, 4, 'each is named in the log')
  assert.match(logs[0], /chat\.do_it/)
})

await check('a button whose visible words are drawn in its content speaks those words, not its id', () => {
  const caption = 'Hands-free paused: another app is using the microphone. It goes on by itself when that is over.'
  const other = 'Working…'
  const out = resolve({ type: 'vstack', children: [
    { type: 'button', id: 'voice.quiet', style: 'plain', content: { type: 'text', id: 'voiceStatus', text: caption } },
    { type: 'button', id: 'status.other', content: { type: 'hstack', children: [
      { type: 'text', text: other },
    ] } },
    { type: 'button', id: 'chat.gear', icon: 'gear' },
    { type: 'button', id: 'chat.close', icon: 'close', label: 'Close', content: { type: 'text', text: '✕' } },
  ] })
  assert.equal(out.children[0].label, caption)
  assert.equal(out.children[0].title, undefined, 'the sentence stays in the content; the label is what is spoken')
  assert.equal(out.children[1].label, other)
  assert.notEqual(out.children[0].label, 'voice quiet')
  assert.equal(out.children[2].label, 'chat gear', 'artwork with no words still takes the id')
  assert.equal(out.children[3].label, 'Close', 'an explicit label is not replaced by the drawn text')
  assert.deepEqual(problems(out), [])
})

await check('a button that may ask for a fingerprint is drawn with a mark in its corner, and takes no more room', () => {
  const out = resolve({ type: 'vstack', children: [
    { type: 'hstack', children: [
      { type: 'button', id: 'go', title: 'Send with fingerprint', style: 'prominent', fingerprint: true, max_width: 'infinity' },
      { type: 'button', id: 'no', title: "Don't send", role: 'destructive', max_width: 'infinity' },
    ] },
    // Stacked buttons that decide are put in a row by buttons.luau, then marked.
    { type: 'vstack', spacing: 4, children: [
      { type: 'button', id: 'ok', title: 'Approve', style: 'prominent', fingerprint: true },
      { type: 'button', id: 'refuse', title: 'Refuse', role: 'destructive' },
    ] },
    { type: 'button', id: 'run', title: 'Run on Mac', fingerprint: true, disabled: true },
  ] })
  const found = {}
  const look = (n) => {
    if (Array.isArray(n)) return n.forEach(look)
    if (!n || typeof n !== 'object') return
    if (n.type === 'zstack' && n.id?.endsWith('.marked')) found[n.children[0].id] = n
    Object.values(n).forEach(look)
  }
  look(out)
  assert.deepEqual(Object.keys(found).sort(), ['go', 'ok', 'run'])
  const stacked = out.children[1].children
  assert.equal(stacked.length, 1, 'the two that decide are still put in one row')
  assert.equal(stacked[0].type, 'hstack')
  const [button, mark] = found.go.children
  assert.equal(button.title, 'Send with fingerprint')
  assert.equal(found.go.max_width, 'infinity', 'it keeps its share of the row')
  assert.equal(mark.frame_align, 'topTrailing')
  assert.equal(mark.passthrough, true, 'a tap on the mark presses the button')
  assert.equal(mark.children[0].type, 'drawing')
  assert.ok(found.run.children[1].opacity < 1, 'the mark dims with a disabled button')
  assert.equal(labelProblems(out).length, 0)
})

await check('only stepup.luau asks the host for a fingerprint, so every such control goes through stepup.button', () => {
  for (const [name, text] of Object.entries(all)) {
    if (name !== 'stepup') assert.doesNotMatch(text, /[.]step_up_sign\(|h\.step_up_sign|host\.authenticate|[.]authenticate\(/, `${name} asks for a fingerprint past stepup.button`)
  }
})

await check('a button made of artwork alone carries a label, and one with words keeps its own', () => {
  const out = resolve({ type: 'hstack', children: [
    { type: 'button', id: 'chat.gear', icon: 'gear' },
    { type: 'button', id: 'chat.close', icon: 'close', label: 'Close' },
    { type: 'button', id: 'chat.send', title: 'Send' },
  ] })
  assert.equal(out.children[0].label, 'chat gear')
  assert.equal(out.children[0].title, undefined, 'never a visible title for artwork')
  assert.equal(out.children[1].label, 'Close')
  assert.equal(out.children[2].title, 'Send')
  assert.deepEqual(problems(out), [])
})

await check('a button whose words would be cut off wraps instead: no line limit, no fixed height', () => {
  const long = 'Send it to the agent and let it read the file, then tell me when it is done'
  const out = resolve({ type: 'vstack', children: [
    { type: 'button', id: 'a', title: long, lines: 1, line_limit: 1, height: 30 },
    { type: 'button', id: 'b', title: long, height: 60, min_height: 44 },
  ] })
  const [a, b] = out.children
  assert.equal(a.lines, undefined)
  assert.equal(a.line_limit, undefined)
  assert.equal(a.height, undefined)
  assert.equal(a.min_height, 30)
  assert.equal(a.title, long, 'the words are untouched')
  assert.equal(b.min_height, 60)
  assert.equal(b.height, undefined)
  assert.deepEqual(problems(out), [])
})

await check('a prominent button in a section row keeps words you can read', () => {
  const out = resolve({ type: 'section', children: [
    { type: 'label', id: 'l', title: 'The file goes to the agent' },
    { type: 'button', id: 'p', title: 'Send it to the agent', style: 'prominent' },
  ] })
  assert.deepEqual(inkProblems(out), [])
  assert.equal(out.children[1].style, 'plain', 'the host keeps no fill for a row, so the words take the accent')
  const kept = resolve({ type: 'hstack', children: [{ type: 'button', id: 'p', title: 'Send', style: 'prominent' }] })
  assert.equal(kept.children[0].style, 'prominent', 'a button that keeps its fill keeps its style')
  const red = resolve({ type: 'section', children: [{ type: 'button', id: 'd', title: 'Decline', style: 'prominent', role: 'destructive' }] })
  assert.equal(red.children[0].role, 'destructive')
  assert.equal(red.children[0].style, 'prominent', 'destructive ink is already readable')
})

await check('an icon button gets the tile unless it states its own surface, and then it is drawn on that alone', () => {
  const [tile, round] = resolve({ type: 'hstack', children: [
    { type: 'button', id: 't', icon: 'send', label: 'Send' },
    { type: 'button', id: 'r', icon: 'chevron', label: 'Down', tint: '#FFFFFF', width: 48, height: 48, corner: 24, background: 'accent', shadow: { radius: 6 } },
  ] }).children
  assert.deepEqual([tile.width, tile.height, tile.corner], [44, 44, 13], 'the tile every icon button has')
  assert.notEqual(tile.background, undefined)
  // The scroll-to-bottom circle: a second surface (the tile) over its own showed the fill round the
  // tile's edge as four arcs, and the tile's dark ink was drawn on the accent.
  assert.deepEqual([round.width, round.height, round.corner, round.background], [48, 48, 24, 'accent'], 'its own size, corner and fill, kept')
  assert.deepEqual(round.shadow, { radius: 6 }, 'and its shadow')
  assert.equal(round.content.type, 'drawing')
  assert.equal(JSON.stringify(round.content.ops).includes('#FFFFFF'), true, 'its chevron is white, as it said')
  assert.equal(round.color, '#FFFFFF')
})

await check('two outcomes in a section sit side by side, 16 apart, each taking half', () => {
  const out = resolve({ type: 'section', children: [
    { type: 'label', id: 'who', title: 'Paired' },
    { type: 'button', id: 'send', title: 'Send it to the agent', style: 'prominent' },
    { type: 'button', id: 'back', title: "Back, don't send yet" },
  ] })
  assert.equal(out.children.length, 2, 'the two buttons became one row')
  const row = out.children[1]
  assert.equal(row.type, 'hstack')
  assert.equal(row.spacing, 16)
  assert.deepEqual(row.children.map((c) => c.id), ['send', 'back'])
  for (const b of row.children) {
    assert.equal(b.max_width, 'infinity', 'an equal share')
    assert.ok(b.min_height >= 48, 'a thumb tall')
  }
  assert.deepEqual(problems(out), [])
})

await check('a destructive button beside another in a stack that leaves less than a gap is a row', () => {
  for (const tree of [
    { type: 'vstack', children: [{ type: 'button', id: 'a', title: 'Pair again…' }, { type: 'button', id: 'b', title: 'Unpair', role: 'destructive' }] },
    { type: 'vstack', spacing: 4, children: [{ type: 'button', id: 'a', title: 'Send', style: 'prominent' }, { type: 'button', id: 'b', title: 'Cancel', role: 'cancel' }] },
    { type: 'form', children: [{ type: 'button', id: 'a', title: 'Decline', role: 'destructive' }, { type: 'button', id: 'b', title: 'Keep' }] },
  ]) {
    const out = resolve(tree)
    assert.equal(out.children.length, 1)
    assert.equal(out.children[0].type, 'hstack')
    assert.equal(out.children[0].spacing, 16)
    assert.deepEqual(problems(out), [], JSON.stringify(out))
  }
})

await check('side by side but tight is spread to a gap; already spaced, stacked with room, and plain choices are left alone', () => {
  const tight = resolve({ type: 'hstack', spacing: 4, children: [
    { type: 'button', id: 'a', title: 'Send', style: 'prominent' }, { type: 'button', id: 'b', title: 'Cancel' }] })
  assert.equal(tight.spacing, 16)
  const unset = resolve({ type: 'hstack', children: [
    { type: 'button', id: 'a', title: 'Save', style: 'prominent' }, { type: 'button', id: 'b', title: 'Delete', role: 'destructive' }] })
  assert.equal(unset.spacing, 16)
  const roomy = resolve({ type: 'vstack', spacing: 16, children: [
    { type: 'button', id: 'a', title: 'Send', style: 'prominent' }, { type: 'button', id: 'b', title: 'Cancel' }] })
  assert.equal(roomy.children.length, 2, 'a stack with room is not rewritten')
  const choices = resolve({ type: 'hstack', spacing: 8, children: [
    { type: 'button', id: 'v1', title: 'Quick', style: 'prominent' }, { type: 'button', id: 'v2', title: 'Slow', style: 'bordered' }] })
  assert.equal(choices.spacing, 8, 'a chosen option beside others is a choice, not a decision')
})

await check('decide.row gives a decision its gap and each button an equal share', () => {
  const row = vm.call('row', [{ type: 'button', id: 'a', title: 'A', style: 'prominent' }, { type: 'button', id: 'b', title: 'B', min_height: 60 }], { id: 'r' })
  assert.equal(row.id, 'r')
  assert.equal(row.spacing, 16)
  assert.equal(row.children[0].min_height, 48)
  assert.equal(row.children[1].min_height, 60, 'a button keeps the height it asked for')
  assert.equal(vm.call('gap'), 16)
})

await check('settling is idempotent', () => {
  const tree = () => ({ type: 'section', children: [
    { type: 'button', id: 'send', title: 'Send', style: 'prominent' },
    { type: 'button', id: 'cancel', title: 'Cancel' }, { type: 'button', id: 'x' }] })
  const once = resolve(tree())
  assert.deepEqual(resolve(JSON.parse(JSON.stringify(once))), once)
})

// ---- Every view the shipped app builds ----
function walkHost(state) {
  return (name, args) => {
    switch (name) {
      case 'now': return Date.now() / 1000
      case 'viewport': return { scale: 1, rotation: 0, x: 0, y: 0, width: 900, height: 1000 }
      case 'screen': return { width: 900, height: 1000, safe: { top: 24, leading: 0, bottom: 20, trailing: 0 } }
      case 'connection': return { url: 'https://example.invalid', failed: false, has_token: false, has_pad_token: true }
      case 'measure_text': { const size = (args[1] && args[1].size) || 16; return { width: String(args[0]).length * size * 0.55, height: size * 1.2 } }
      case 'pref': return state.prefs[args[0]] ?? null
      case 'set_pref': state.prefs[args[0]] = args[1]; return null
      case 'after': return ++state.timer
      case 'request_id': return 'id-' + ++state.timer
      case 'chat_info': return { state: 'live' }
      case 'chat_query': return []
      case 'set_pad_token': return true
      default: return null
    }
  }
}
const HostNames = ['request', 'refresh', 'after', 'cancel', 'invalidate', 'event', 'keyboard',
  'viewport', 'pan', 'pref', 'set_pref', 'open_connection', 'now', 'log', 'pencil', 'connection',
  'retry', 'screen', 'set_daemon_token', 'clipboard', 'measure_text', 'set_pad_token',
  'keychain_get', 'keychain_set', 'keychain_delete', 'watch', 'open', 'can_open', 'journal',
  'set_journal', 'facts', 'permission', 'capture_keys', 'haptic', 'measure', 'field', 'audio', 'stop_listening', 'stop_audio', 'stop_speaking',
  'chat_info', 'request_id', 'chat_query', 'pad_state']

await check('every sheet the shipped app builds holds the rules', async () => {
  const state = { prefs: {}, timer: 0 }
  const shipped = { ...all }
  shipped.exchange = 'return { request = host.request, flush = function() end }'
  const app = await createVM({ hostNames: HostNames, host: walkHost(state), variant: 'wasm' })
  app.load(shipped, 'jevons')
  app.call('init', { pad_id: 'lab', platform: 'android', capabilities: { chat_replica: true, speech_hosted: true } })
  app.call('on_status', { state: 'connected' })
  const seen = []
  const look = (what) => {
    const tree = app.call('view')
    seen.push(what)
    assert.deepEqual(problems(tree), [], what)
    return tree
  }
  look('the chat')
  app.call('on_action', 'jevons.settings')
  look('settings')
  app.call('on_action', 'settings.section.connections')
  const settings = look('connections')
  const flat = JSON.stringify(settings)
  assert.ok(flat.includes('pairing.unpair'), 'the settings sheet shows the pairing buttons')
  const text = JSON.stringify(settings)
  assert.ok(/"id":"pairing\.open"/.test(text))
  const pairing = (function find(n) { if (!n || typeof n !== 'object') return null; if (Array.isArray(n.children) && n.children.some((c) => c && c.id === 'pairing.open')) return n; for (const v of Object.values(n)) { const h = find(v); if (h) return h } return null })(settings)
  assert.equal(pairing.type, 'hstack', 'Pair again and Unpair are one row')
  assert.equal(pairing.spacing, 16)
})

// ---- The source of every module ----
await check('no module writes two buttons that decide outside decide.row, or a button with nothing on it', () => {
  const bad = []
  let count = 0
  for (const [name, source] of Object.entries(all)) {
    const lits = []
    const re = /type\s*=\s*"(button|menu)"/g
    let m
    while ((m = re.exec(source)) !== null) {
      let depth = 0, start = -1
      for (let i = m.index; i >= 0; i--) {
        const c = source[i]
        if (c === '}') depth++
        else if (c === '{') { if (depth === 0) { start = i; break } depth-- }
      }
      if (start < 0) continue
      let end = start
      depth = 0
      for (let i = start; i < source.length; i++) {
        if (source[i] === '{') depth++
        else if (source[i] === '}') { depth--; if (depth === 0) { end = i; break } }
      }
      lits.push({ line: source.slice(0, m.index).split('\n').length, text: source.slice(start, end + 1), start, end })
    }
    lits.forEach((lit, i) => {
      count++
      const next = lits[i + 1]
      if (!next || !/^[\s,]*$/.test(source.slice(lit.end + 1, next.start))) return
      const heavy = (t) => /style\s*=\s*"prominent"|role\s*=\s*"destructive"/.test(t)
      if (heavy(lit.text) || heavy(next.text)) {
        const dismissal = /title\s*=\s*"(Cancel|Back|Decline|Not now|Discard|Close|Stop)/.test(lit.text + next.text) || /role\s*=\s*"destructive"/.test(lit.text + next.text)
        if (dismissal && !/decide\.row\(\{\s*$/.test(source.slice(0, lit.start))) {
          bad.push(`${name}.luau:${lit.line}  two buttons that decide, not in decide.row: ${lit.text.replace(/\s+/g, ' ').slice(0, 70)}`)
        }
      }
    })
  }
  assert.ok(count > 30, `the check should see the bundle's buttons, saw ${count}`)
  assert.deepEqual(bad, [])
})

vm.close()
if (failures) process.exit(1)
