// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// No choice that the later of two devices stands for is stamped from this
// device's wall clock alone (the review of 2026-12-23, follow-up 3).
//
// A row with a time that is resolved by comparison (an upsert that sets a
// time column from excluded, or a table the service keeps by time) is a
// last-writer row. A pad whose clock runs slow (an iOS uptime that stopped
// in a sleep, a clock set wrong) stamps it earlier than the service's or
// the other pad's, so the owner's choice loses and is overwritten. Such a
// row is stamped with clock.choice_ms() (facts.choice_ms()): later than
// everything this device has heard, whatever its clock says. This reads the
// bundle's source and fails when a statement of that kind takes its time
// from clock.wall_ms() or facts.now_ms(), unless it is on the list below with
// the reason it is not a choice.
import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'

const dir = new URL('../../padmod/bundle/', import.meta.url)

// The time columns that last-writer rows are compared by.
const TIME_COLUMN = '(?:at|updated|sent_at|seen_at|selected_at|used_at|fitted_at|rejected_at|learned_at)'
// An upsert that takes a time from the row offered, or a table the service
// keeps by time whatever the statement says (the tables of remembered.go,
// reactions, cars, topic order, parked drafts).
const UPSERTS_A_TIME = new RegExp(`DO UPDATE SET[^;]*\\b${TIME_COLUMN}\\s*=\\s*excluded\\.${TIME_COLUMN}\\b`, 'is')
const KEPT_BY_TIME = /\b(?:INTO|UPDATE)\s+(?:setting|setting_removal|ears|output_mute|voice_check|location_person|inverter_module|owner_pitch|parked_draft|reaction|emoji_use|car_flag|topic_selection|topic_snooze)\b/i
const WALL = /\b(?:clock\.wall_ms|facts\.now_ms)\s*\(/

// Statements that carry a time but make no choice for another device to
// lose to: a record of when it happened here, kept for this device alone.
const NOT_A_CHOICE = [
  ['voice.luau', 'speech_wish', 'a request to the service, answered by the reply it names; its time only ages it out'],
  ['voice.luau', 'reply_voice', 'the state of one reply read aloud, written and read here alone'],
  ['onscreen.luau', 'screen_shown', 'what this device shows, one writer, read by agents with its age; never compared with another device'],
  ['watch.luau', 'camera_watch', 'the camera watch on this device, one writer, read by the service as it stands; its time is never compared'],
  ['viewstate.luau', 'view_state', 'where the owner is on this device, one writer, put back here alone; its time is never compared'],
  ['applets.luau', 'applet_status', 'a report of what runs here: one writer, the service reads it as it stands'],
  ['car.luau', 'car_listed', 'the addresses this device last listed: one writer, read back here'],
  ['inverterwifi.luau', 'inverter_setup', 'the setup this pad is running, a row per pad'],
  ['teach.luau', 'voice_take', 'the numbers of a recording made here, by its own name'],
  ['learned.luau', 'learned_term_removal', 'a removal the service takes by time past its own cursor over this device\'s rows (deviceclock.go), against no other device'],
]

// The arguments of a call: the text from its opening parenthesis to the
// matching one, passing over Luau strings and comments.
function callText(text, open) {
  let depth = 0
  for (let i = open; i < text.length; i++) {
    const c = text[i]
    if (c === '-' && text[i + 1] === '-') {
      const long = /^--\[(=*)\[/.exec(text.slice(i))
      if (long) {
        const end = text.indexOf(`]${long[1]}]`, i)
        i = end < 0 ? text.length : end + long[1].length + 1
      } else {
        const end = text.indexOf('\n', i)
        i = end < 0 ? text.length : end
      }
    } else if (c === '"' || c === "'") {
      for (i++; i < text.length && text[i] !== c; i++) if (text[i] === '\\') i++
    } else if (c === '[' && /^\[=*\[/.test(text.slice(i))) {
      const level = /^\[(=*)\[/.exec(text.slice(i))[1]
      const end = text.indexOf(`]${level}]`, i)
      i = end < 0 ? text.length : end + level.length + 1
    } else if (c === '(') {
      depth++
    } else if (c === ')' && --depth === 0) {
      return text.slice(open, i + 1)
    }
  }
  return text.slice(open)
}

// Every exec call of a module: [line, text, wall], where wall holds the names
// of the locals in scope that were taken from a wall stamp
// (`local at = clock.wall_ms()`), so a statement that passes one on is
// seen to carry it. Scope is the lines since the last unindented one.
const WALL_LOCAL = /\blocal\s+(\w+)\s*=.*\b(?:clock\.wall_ms|facts\.now_ms)\s*\(/
// Helpers of a module that write a last-writer table for their caller, by
// the name the callers use: [module, name, table].
const WRITERS = [['inverterwifi.luau', 'module_row', 'inverter_module']]

function execCalls(text, name) {
  const calls = []
  const lines = text.split('\n')
  const names = ['facts\\.exec', 'exec', ...WRITERS.filter(([file]) => file === name).map(([, helper]) => helper)]
  const re = new RegExp(`\\b(?:${names.join('|')})\\s*\\(`, 'g')
  for (let m; (m = re.exec(text)); ) {
    const open = m.index + m[0].length - 1
    const line = text.slice(0, m.index).split('\n').length
    if (/\bfunction\s+\w*\s*$/.test(text.slice(Math.max(0, m.index - 40), m.index)) || /^\s*local\s+function\s/.test(lines[line - 1])) continue
    const locals = []
    for (let n = line - 1; n >= 0 && line - n < 80; n--) {
      const found = WALL_LOCAL.exec(lines[n])
      if (found) locals.push(found[1])
      if (/^\S/.test(lines[n]) && !/^end\b/.test(lines[n])) break
    }
    let call = callText(text, open)
    const helper = WRITERS.find(([file, fn]) => file === name && m[0].startsWith(fn))
    if (helper) call = `INTO ${helper[2]} ${call}`
    // A statement kept in a constant of the module (exec(KEEP_MUTE, ...)).
    const constant = /^\(\s*(\w+)\s*,/.exec(call)
    if (constant) {
      const def = new RegExp(`^local\\s+${constant[1]}\\s*=\\s*(\\[=*\\[[\\s\\S]*?\\]=*\\])`, 'm').exec(text)
      if (def) call = `${def[1]} ${call}`
    }
    calls.push([line, call, locals])
  }
  return calls
}

// Code with comments taken out, so that a time named in a comment is not one.
const code = (call) => call.replace(/--\[(=*)\[[\s\S]*?\]\1\]/g, '').replace(/--[^\n]*/g, '')

const used = new Set()
export function lastWriterWallStamps(files) {
  const found = []
  for (const [name, text] of files) {
    for (const [line, call, names] of execCalls(text, name)) {
      const body = code(call)
      if (!(UPSERTS_A_TIME.test(body) || KEPT_BY_TIME.test(body))) continue
      if (!WALL.test(body) && !names.some((id) => new RegExp(`\\b${id}\\b`).test(body.replace(/^[^{]*\{?/, '')))) continue
      const kept = NOT_A_CHOICE.find(([file, table]) => file === name && new RegExp(`\\b${table}\\b`).test(body))
      if (kept) {
        used.add(kept)
        continue
      }
      found.push(`${name}:${line}`)
    }
  }
  return found
}

const files = readdirSync(dir).filter((f) => f.endsWith('.luau') && f !== 'clock.luau').map((f) => [f, readFileSync(new URL(f, dir), 'utf8')])
const found = lastWriterWallStamps(files)
assert.deepEqual(found, [], `a last-writer row is stamped from this device's wall clock, which a slow clock loses with (use facts.choice_ms()):\n  ${found.join('\n  ')}`)

for (const entry of NOT_A_CHOICE) assert.ok(used.has(entry), `${entry[0]} ${entry[1]} is kept apart as no choice, but no statement of it takes a wall stamp: take it off the list`)

// The check catches what it says it does, and passes what it does not.
const bad = (src) => lastWriterWallStamps([['x.luau', src]])
assert.deepEqual(bad('facts.exec([[INSERT INTO t (k, at) VALUES (?, ?) ON CONFLICT(k) DO UPDATE SET at = excluded.at]], { k, clock.wall_ms() })'), ['x.luau:1'])
assert.deepEqual(bad('facts.exec("INSERT INTO ears (pk, at) VALUES (1, ?)", { facts.now_ms() })'), ['x.luau:1'])
assert.deepEqual(bad('local a = 1\nexec([[UPDATE parked_draft SET updated = ?]],\n  { clock.wall_ms() })'), ['x.luau:2'])
assert.deepEqual(bad('facts.exec([[INSERT INTO t (k, sent_at) VALUES (?, ?) ON CONFLICT(k) DO UPDATE SET sent_at = excluded.sent_at]], { k, facts.now_ms() })'), ['x.luau:1'])
assert.deepEqual(bad('facts.exec([[INSERT INTO t (k, at) VALUES (?, ?) ON CONFLICT(k) DO UPDATE SET at = excluded.at]], { k, facts.choice_ms() })'), [])
assert.deepEqual(bad('facts.exec([[INSERT INTO t (k, at) VALUES (?, ?) ON CONFLICT(k) DO UPDATE SET at = excluded.at]], { k, clock.choice_ms() })'), [])
assert.deepEqual(bad('facts.exec("INSERT OR IGNORE INTO location_stop (share_id, at) VALUES (?, ?)", { id, clock.wall_ms() })'), [])
assert.deepEqual(bad('facts.exec([[INSERT INTO t (k, at) VALUES (?, ?) ON CONFLICT(k) DO UPDATE SET at = excluded.at]], { k, 5 }) -- clock.wall_ms()'), [])
console.log(`last_writer: ok, ${files.length} modules read; ${NOT_A_CHOICE.length} statements kept apart as no choice`)
