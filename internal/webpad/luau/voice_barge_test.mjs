// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// The rule that says the owner is speaking over a reply (voice.luau, Watch), run over the levels a
// device's microphone reported through real replies (barge_traces.json: the lab Pixel Tablet behind
// its echo canceller, 2026-12-24, the owner's recorded voice played over twelve replies).
//
// That night 11 of 24 interruptions were never heard. The canceller takes the reply out (what is left
// is 0.007 to 0.008) and chops the owner's voice while both sound: 237 66 287 44 152 44 65 16 248
// 251, in thousandths. The rule of the day wanted three loud reports in a row and let every quieter
// one raise the echo floor, so the threshold climbed to two and a half times the owner's own level.
// The class: a detector that learns from the very signal it is there to detect. The rule now learns
// the floor only from reports that cannot be a voice, and counts loud reports among the last eight (the canceller left as few as one in three of the owner's).
//
// Here, for every recorded reply: the rule as it was (ported below, as at 74df4bd45) on the same
// levels, so the three misses are seen to be misses of the rule and not of the room; and the rule as
// it is, which must hear the owner in all twelve within half a second of their first loud report and
// say nothing of any reply with nobody speaking.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { pad } from './voice_pad.mjs'

const { traces } = JSON.parse(readFileSync(new URL('./barge_traces.json', import.meta.url), 'utf8'))
const h = await pad(['speech', 'speak', 'mic_stream'])
const replay = (levels) => {
  const r = h.vm.call('barge_replay', levels)
  const at = r.said.indexOf('barge')
  return { ...r, at, loud: r.said.indexOf('loud') }
}

// The rule before this change: the index of the report that stopped the reply, or -1.
function before(levels) {
  const OVER = 2.5, MIN = 0.08, FRAMES = 3, DECAY = 0.98
  let floor = 0, loud = 0
  const warm = levels.slice(0, 10).map((l) => l / 1000).sort((a, b) => a - b)
  floor = warm[Math.ceil(warm.length / 2) - 1] ?? 0
  for (let i = 10; i < levels.length; i++) {
    const level = levels[i] / 1000
    if (level <= Math.max(MIN, OVER * floor)) {
      floor = Math.max(floor * DECAY, level)
      loud = 0
      continue
    }
    if (++loud >= FRAMES) return i
  }
  return -1
}

const barges = traces.filter((t) => t.kind === 'barge'), replies = traces.filter((t) => t.kind === 'reply')
assert.equal(barges.length, 12, 'twelve replies the owner spoke over')
assert.equal(barges.filter((t) => !t.heard_then).length, 3, 'three of them never heard that night')
assert.equal(replies.length, 12)

const table = []
for (const t of barges) {
  const was = before(t.levels), now = replay(t.levels)
  table.push(`${t.name.padEnd(9)} onset ${t.onset}  before: ${was < 0 ? 'never' : 'report ' + was + ' (+' + (was - t.onset) * 100 + ' ms)'}  now: ${now.at < 0 ? 'never' : 'report ' + now.at + ' (+' + (now.at - t.onset) * 100 + ' ms)'}`)
  // The port is the rule that ran on the device: it stops where the device stopped, and misses what the device missed.
  if (t.heard_then) assert.equal(was, t.levels.length - 1, `${t.name}: the old rule stops at the report the device stopped at`)
  else assert.equal(was, -1, `${t.name}: the old rule never hears the owner, as the device did not`)
  // Now: every one is heard, within half a second of the owner's first loud report, and never
  // later than before.
  assert.ok(now.at >= 0, `${t.name}: the owner is heard`)
  assert.ok(now.at - t.onset <= 4, `${t.name}: within half a second of their first loud report (took ${now.at - t.onset} more)`)
  if (was >= 0) assert.ok(now.at <= was, `${t.name}: no later than before`)
  // The reply is turned down at their first loud report, before the rule is sure.
  assert.equal(now.loud, t.onset, `${t.name}: the first loud report is the owner's first (the reply is turned down there)`)
  // What the misses did to the floor before, and cannot now: at the report that hears the owner
  // the threshold is still the least a voice can be.
  assert.ok(now.limit <= 0.08 + 1e-9, `${t.name}: the owner's own voice has not raised the threshold (${now.limit})`)
}
console.log(table.join('\n'))

// Only the reply playing, as the canceller leaves it (its first second included, while it
// converges: up to 0.079 here): nothing is loud, so the reply is neither stopped nor turned down.
for (const t of replies) {
  const now = replay(t.levels)
  assert.equal(now.at, -1, `${t.name}: a reply with nobody speaking is not stopped`)
  assert.equal(now.loud, -1, `${t.name}: nor turned down`)
  assert.equal(before(t.levels), -1)
}
// A quiet room through a whole long reply, at the level these recordings sat at.
{
  const quiet = Array.from({ length: 600 }, (_, i) => 7 + (i * 7) % 3)
  assert.deepEqual([replay(quiet).at, replay(quiet).loud], [-1, -1])
}

// The class, not the case. However the owner's voice is chopped, and however long they speak, the
// floor does not move while they do: every report at a voice's level, and every dip in the second
// after one, is kept from it.
{
  const room = Array(20).fill(8)
  // A voice of which the canceller leaves one report in three, for a minute: the old rule's floor
  // rose to the voice's own level at once.
  const chopped = Array.from({ length: 600 }, (_, i) => (i % 3 === 0 ? 150 : 60))
  const r = h.vm.call('barge_replay', [...room, ...chopped.slice(0, 2)])
  assert.ok(Math.abs(r.limit - 0.08) < 1e-9)
  assert.equal(before([...room, ...chopped]), -1, 'the old rule never heard this voice')
  const now = replay([...room, ...chopped])
  assert.equal(now.at, 20 + 6, 'one report in three is loud: heard at the third of them')
  // The same voice with the rule never allowed to stop (each loud report alone in its window):
  // after a minute of it the floor is where the quiet room left it.
  const sparse = Array.from({ length: 600 }, (_, i) => (i % 7 === 0 ? 150 : 60))
  const long = h.vm.call('barge_replay', [...room, ...sparse])
  assert.ok(!long.said.includes('barge'))
  assert.ok(long.floor < 0.009, `a minute of speech-level sound left the floor at the room's (${long.floor})`)
  assert.ok(Math.abs(long.limit - 0.08) < 1e-9)
  // What the canceller leaves of the reply does teach it, once nothing voice-like has sounded for
  // a second: a floor of 0.05 puts the threshold at 0.125.
  const echo = h.vm.call('barge_replay', [...room, ...Array(30).fill(50), 100, 100, 100, 100])
  assert.ok(!echo.said.includes('barge') && !echo.said.includes('loud'), 'a level under two and a half times the echo is the echo')
  assert.ok(Math.abs(echo.limit - 0.125) < 1e-9)
}
// A cough, a door: one or two loud reports are not the owner, alone or a second apart.
{
  const r = h.vm.call('barge_replay', [...Array(20).fill(8), 300, 300, ...Array(10).fill(8), 300, 300, ...Array(10).fill(8)])
  assert.ok(!r.said.includes('barge'))
  assert.equal(r.said.filter((s) => s === 'loud').length, 4)
}
