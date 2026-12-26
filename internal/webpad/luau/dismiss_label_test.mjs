// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// iOS gives a container's accessibility label to everything in it, so a panel that lies inside the
// scrim that names "Close …" has every one of its rows and buttons read as "Close …". A container
// with such a name therefore holds nothing: the scrim lies beside the card (overlay.scrimmed).
// This reads every module's tables, so an overlay written tomorrow is held to it too.

import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'

const dir = new URL('../../padmod/bundle/', import.meta.url)

// Every table constructor in a module, as {line, own}: its text without the tables inside it,
// each of which is left as "{}" (empty) or "{…}" (not).
function tables(source) {
  const out = []
  const stack = [{ own: '', full: false }]
  let line = 1
  const skip = (from, to) => { line += source.slice(from, to).split('\n').length - 1; return to }
  const past = (from, end) => { const at = source.indexOf(end, from); return at < 0 ? source.length : at + end.length }
  for (let i = 0; i < source.length;) {
    const rest = source.slice(i, i + 4)
    const top = stack[stack.length - 1]
    if (rest === '--[[') { i = skip(i, past(i + 4, ']]')); continue }
    if (rest.startsWith('--')) { const at = source.indexOf('\n', i); i = at < 0 ? source.length : at; continue }
    if (rest.startsWith('[[')) { const j = past(i + 2, ']]'); top.own += '""'; top.full = true; i = skip(i, j); continue }
    const c = source[i]
    if (c === '"' || c === "'" || c === '`') {
      let j = i + 1
      while (j < source.length && source[j] !== c && source[j] !== '\n') j += source[j] === '\\' ? 2 : 1
      top.own += source.slice(i, j + 1)
      top.full = true
      i = j + 1
      continue
    }
    if (c === '{') stack.push({ own: '', full: false, line })
    else if (c === '}') {
      const done = stack.pop()
      out.push(done)
      const into = stack[stack.length - 1]
      into.own += done.full ? '{…}' : '{}'
      into.full = true
    } else {
      top.own += c
      if (c === '\n') line++
      else if (c.trim()) top.full = true
    }
    i++
  }
  return out
}

export function named_holders(source) {
  return tables(source).filter(({ own }) =>
    /\btype\s*=\s*"(zstack|vstack|hstack|scroll)"/.test(own)
    && /\blabel\s*=[^,\n]*"(Close|Dismiss)\b/.test(own)
    && /\bchildren\s*=(?!\s*\{\})/.test(own)).map((t) => t.line)
}

// The rule sees the shape it is for, and not the scrim beside a card.
assert.deepEqual(named_holders('return { type = "zstack", on_tap = true, label = "Close usage", children = { card } }'), [1])
assert.deepEqual(named_holders('x = { type = "vstack", label = if a then "Dismiss" else "Close", children = rows }'), [1])
assert.deepEqual(named_holders('x = { type = "vstack", on_tap = true, label = "Close", children = {} } -- { label = "Close" }'), [])
assert.deepEqual(named_holders('x = { type = "button", label = "Close" }'), [])

const bad = readdirSync(dir).filter((f) => f.endsWith('.luau'))
  .flatMap((f) => named_holders(readFileSync(new URL(f, dir), 'utf8')).map((line) => `${f}:${line}`))
assert.deepEqual(bad, [], 'a container named "Close …" or "Dismiss …" holds other views')
console.log('dismiss labels: ok')
