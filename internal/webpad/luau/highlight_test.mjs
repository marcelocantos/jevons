// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// The pad has one temporary highlight, highlight.luau (the owner, 2026-12-25: "The brief highlight
// should highlight the entire section ... This should apply wherever the temporary highlight is
// used"). A mark made anywhere else would leave the body out, so this fails on one: its tints, the
// form sections' mark and card tint, and the idioms of a timed tint written by hand.

import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'

const dir = new URL('../../padmod/bundle/', import.meta.url)
const OWNER = 'highlight.luau'
const PAINT = '(background|fill|border|tint|color|card_tint)'
const RULES = [
  ['a highlight tint', /#(2563EB(26|13)|FFFFFF(33|1A))\b/i],
  ['the form sections\' mark or card tint', /👉|\bcard_tint\b/],
  ['paint on a condition named for a mark', new RegExp(`\\b${PAINT}\\s*=\\s*if\\b[^\\n]*?\\b(lit|flash\\w*|highlight\\w*|linked)\\b[^\\n]*?\\bthen\\b`)],
  ['paint on a timed condition', new RegExp(`\\b${PAINT}\\s*=\\s*if\\b[^\\n]*?(clock\\.|uptime|now_ms|_at\\b|\\.at\\b)[^\\n]*?\\bthen\\b`)],
  ['a mark\'s own duration', /\b\w*(FLASH|HIGHLIGHT|MARKED|TINT)\w*_(SECONDS|SHOWN|FOR)\b\s*=/],
]
const broken = (source) => source.split('\n').flatMap((line, i) => {
  const code = line.replace(/^\s*--.*$/, '')
  return RULES.filter(([, re]) => re.test(code)).map(([what]) => `${i + 1}: ${what}: ${line.trim()}`)
})

// The rules catch what they are for (each is a way this was written before).
for (const line of [
  'local MARK = "#2563EB26"',
  'local ROW_MARK = "#FFFFFF33"',
  'row.header = "👉 " .. row.header',
  'background = if lit then MARK else nil,',
  'background = if clock.uptime() - at < 4 then "accent" else nil,',
  'local FLASH_SECONDS = 4',
]) {
  assert.ok(broken(line).length > 0, `not caught: ${line}`)
}

const found = readdirSync(dir).filter((f) => f.endsWith('.luau') && f !== OWNER)
  .flatMap((f) => broken(readFileSync(new URL(f, dir), 'utf8')).map((m) => `${f}:${m}`))
assert.deepEqual(found, [], `a temporary highlight is made outside ${OWNER}:\n${found.join('\n')}`)
console.log('ok    every temporary highlight goes through highlight.luau')
