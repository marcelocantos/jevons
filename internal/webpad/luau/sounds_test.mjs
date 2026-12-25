// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// The alert sounds (sounds.luau), judged from their samples, and whose turn
// it is to sound (soundturn.luau). SOUNDS_OUT=DIR also writes each as a WAV.
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { readFileSync, writeFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'

const source = (n) => readFileSync(new URL(`../../padmod/bundle/${n}.luau`, import.meta.url), 'utf8')
let now = 100
const timers = new Map()
let ids = 0
const calls = []
let refuse = false
// host.facts("audio"): what is connected, and the route a call-like session holds.
let audio = { outputs: [{ type: 'builtin_speaker', sink: true }] }
const api = {
  facts: (name) => name === 'audio' ? audio : null,
  now: () => now,
  after: (s, fn) => { timers.set(++ids, { at: now + s, fn }); return ids },
  cancel: (id) => { timers.delete(id) },
  play_audio: (clip, cb) => { if (refuse) throw new Error('no audio'); calls.push({ at: now, clip, cb }) },
  stop_audio: () => { calls.push({ at: now, stop: true }) },
  haptic: (h) => { calls.push({ at: now, haptic: h }) },
}
const vm = await createVM({ hostNames: Object.keys(api), host: (n, a) => api[n](...a) })
vm.load({ sounds: source('sounds'), soundturn: source('soundturn'), picture: source('picture'), clock: source('clock'), state: 'return {}',
  system: 'return { has = function() return true end }',
  main: `
local sounds, turn = require("sounds"), require("soundturn")
local M = { log = {} }
local mic, talk, idle = false, false, false
turn.recorder(function() return mic end, function()
	if not idle then return false end
	mic = false
	table.insert(M.log, "microphone closed")
	return true
end)
turn.voice(function() return talk end)
function M.sounds() return sounds.list end
function M.make(id) local s = sounds.resolve(id) return { wav = sounds.wav(s), ms = s.ms, notes = s.notes, buzz = sounds.buzz(s), name = s.name, id = s.id, words = s.words } end
function M.state(m, t, i) mic, talk, idle = m, t, i == true end
function M.alert(key, id) turn.alert(key, sounds.resolve(id), true, function(what, why) table.insert(M.log, key .. " " .. what .. (if why then ": " .. why else "")) end) end
function M.said() local l = M.log M.log = {} return l end
function M.speak(name) turn.speak(function() talk = true table.insert(M.log, name .. " begins") end) end
M.try = function(id) turn.try("try", sounds.resolve(id)) end
M.record, M.hush, M.busy, M.silence = turn.record, turn.hush, turn.busy, turn.silence
M.cue = function(ms) turn.cue({ mime = "audio/wav", filename = "sent.wav", data = "" }, ms) end
return M` }, 'main')
const list = (v) => Object.values(v ?? {})

// ---- 1. The samples.
const RATE = 48000
const measured = []
for (const { id, name } of list(vm.call('sounds'))) {
  const s = vm.call('make', id)
  const wav = Buffer.from(s.wav, 'base64')
  if (process.env.SOUNDS_OUT) writeFileSync(`${process.env.SOUNDS_OUT}/${id}.wav`, wav)
  assert.equal(wav.toString('latin1', 0, 4) + wav.readUInt32LE(24) + '/' + wav.readUInt16LE(34), 'RIFF48000/16')
  const pcm = Array.from({ length: (wav.length - 44) / 2 }, (_, i) => wav.readInt16LE(44 + i * 2) / 32768)
  const peak = pcm.reduce((m, v) => Math.max(m, Math.abs(v)), 0)
  assert.ok(peak > 0.3 && peak < 0.97, `${name}: peak ${peak.toFixed(2)}`)
  assert.ok(pcm.length <= 2 * RATE, `${name}: too long`)
  // Loudness every 5 ms. Heard notes are the rises out of quiet, found from
  // the samples alone, not from what the synthesiser says it made.
  const hop = RATE / 200
  const loud = Array.from({ length: Math.ceil(pcm.length / hop) }, (_, i) => Math.max(...pcm.slice(i * hop, (i + 1) * hop).map(Math.abs)))
  const starts = []
  loud.forEach((v, i) => {
    const before = Math.min(...loud.slice(Math.max(0, i - 5), i), i ? 1 : 0)
    if (v > 0.35 * peak && before < 0.12 * peak && (!starts.length || i - starts.at(-1) > 9)) starts.push(i)
  })
  const times = starts.map((i) => i * 5)
  // No click: nothing but quiet at either end, and quiet before each note.
  assert.ok(Math.abs(pcm[0]) < 0.001 && Math.max(...pcm.slice(-48).map(Math.abs)) < 0.001, `${name}: hard edge`)
  // The pitch of each note: the strongest of a sweep over its first 60 ms.
  const pitch = (from) => {
    const one = pcm.slice(from, from + RATE * 0.06)
    let best = [0, 0]
    for (let hz = 300; hz < 5000; hz += 20) {
      let re = 0, im = 0
      for (let i = 0; i < one.length; i += 2) { const a = 2 * Math.PI * hz * i / RATE; re += one[i] * Math.cos(a); im += one[i] * Math.sin(a) }
      const p = re * re + im * im
      if (p > best[0]) best = [p, hz]
    }
    return best[1]
  }
  const hz = starts.map((i) => pitch(i * hop))
  // Harshness: the share of energy above 6 kHz, from the second difference
  // of a half-rate copy would be crude, so a direct sum over a coarse grid.
  let high = 0, low = 0
  const span = pcm.slice(0, RATE / 4)
  for (let f = 200; f < 16000; f += 100) {
    let re = 0, im = 0
    for (let i = 0; i < span.length; i++) { const a = 2 * Math.PI * f * i / RATE; re += span[i] * Math.cos(a); im += span[i] * Math.sin(a) }
    if (f > 6000) high += re * re + im * im; else low += re * re + im * im
  }
  assert.ok(high < low / 100, `${name}: harsh (${(high / low).toExponential(1)})`)
  assert.equal(times.length, list(s.notes).length, `${name}: ${times} heard`)
  // How long each note stays loud (above a tenth), for long against short.
  const held = starts.map((i, n) => {
    const end = starts[n + 1] ?? loud.length
    return loud.slice(i, end).filter((v) => v > 0.1 * peak).length * 5
  })
  assert.equal(list(s.buzz).length, times.length, `${name}: a pulse a note`)
  // As loud as the ear takes it: the most power in any eighth of a second or
  // so (all of them sit between 800 and 1,600 Hz, where the ear is even).
  let e = 0, most = 0
  const k = Math.exp(-1 / (0.125 * RATE))
  for (const v of pcm) { e = e * k + v * v * (1 - k); most = Math.max(most, e) }
  measured.push({ dB: 10 * Math.log10(most), id, name, ms: s.ms, times, gaps: times.slice(1).map((t, i) => t - times[i]), hz, held, peak })
}
assert.ok(measured.length >= 8)
// The sound the owner called perfect (8d7839102), to the sample.
assert.equal(createHash('sha256').update(Buffer.from(vm.call('make', 'three').wav, 'base64')).digest('hex'), '5edcd1901b71498b9df4a83adfc3a36e4d7d8060e34fa08d4b74b3c23a0f9148')
for (const m of measured) assert.ok(Math.abs(m.dB - measured[0].dB) < 3.5, `${m.name} is ${(m.dB - measured[0].dB).toFixed(1)} dB from Three beeps`)
// How each differs from every other with pitch left out: number of notes,
// rhythm (gaps as shares of the whole, or tempo), long and short, direction.
const shape = (m) => m.hz.slice(1).map((h, i) => (Math.abs(h - m.hz[i]) < 50 ? 0 : Math.sign(h - m.hz[i])))
const why = (a, b) => {
  const out = []
  if (a.times.length !== b.times.length) out.push('count')
  else {
    const share = (m) => m.gaps.map((g) => g / m.gaps.reduce((x, y) => x + y, 0))
    if (share(a).some((g, i) => Math.abs(g - share(b)[i]) > 0.12)) out.push('rhythm')
    if (shape(a).join() !== shape(b).join()) out.push('direction')
  }
  return out
}
for (const a of measured) for (const b of measured) if (a.id < b.id) assert.ok(why(a, b).length, `${a.name} and ${b.name} differ only in pitch or tone`)
if (process.env.SOUNDS_OUT) console.table(measured.map((m) => ({ name: m.name, ms: m.ms, starts: m.times.join(' '), hz: m.hz.join(' '), loudFor: m.held.join(' '), peak: m.peak.toFixed(2), dB: (m.dB - measured[0].dB).toFixed(1) })))
for (const [id, n] of [['long', 0], ['gallop', 2]]) {
  const m = measured.find((x) => x.id === id)
  assert.ok(m.held[n] > 2.2 * m.held[1], `${m.name}: its long note is not heard as long (${m.held})`)
}
assert.equal(vm.call('make', 'Long, short, short').id, 'long', 'by its plain name')
assert.equal(vm.call('make', 'nonsense').id, 'three')
const made = vm.call('make', { notes: 40, rhythm: 'gallop', pitch: 'high', pace: 'slow', character: 'wood', volume: 9 })
assert.ok(made.ms <= 2000 && list(made.notes).length >= 2, 'made to order, and kept short')

// ---- 2. Taking turns.
const run = (s) => {
  const until = now + s
  for (;;) {
    const due = [...timers].filter(([, t]) => t.at <= until + 1e-9).sort((a, b) => a[1].at - b[1].at)[0]
    if (!due) break
    timers.delete(due[0])
    now = Math.max(now, due[1].at)
    vm.invoke(due[1].fn)
  }
  now = until
}
const played = () => calls.filter((c) => c.clip)
const finish = () => vm.invoke(played().at(-1).cb, { finished: true })
const said = () => list(vm.call('said'))
const reset = () => { run(10); said(); calls.length = 0; assert.equal(timers.size, 0, 'nothing left waiting') }

vm.call('alert', 'eggs', 'three'); vm.call('alert', 'stretch', 'bell')
run(0)
assert.deepEqual(said(), ['eggs sounding'], 'one at a time')
run(0.7); finish(); run(0.4)
assert.equal(played().length, 1, 'a clear gap between them')
run(0.2)
assert.deepEqual(said(), ['stretch sounding'])
assert.ok(!calls.some((c) => c.stop), 'neither cut the other off')
finish(); reset()

// A reply being spoken is not cut off, the phone still shakes on time, and
// the alert goes before the next reply.
vm.call('state', false, true)
vm.call('alert', 'eggs', 'three'); run(2)
assert.equal(played().length, 0)
assert.equal(calls.filter((c) => c.haptic).length, 1, 'felt on time')
vm.call('state', false, false)
vm.call('speak', 'next reply')
assert.deepEqual(said(), [], 'the next reply waits')
run(0.3)
assert.deepEqual(said(), ['eggs sounding'])
assert.equal(calls.filter((c) => c.haptic).length, 1, 'and is not felt twice')
run(0.7); finish(); run(0.6)
assert.deepEqual(said(), ['next reply begins'])
// A long reply: the alert is shown, not sounded late, and never piles up.
vm.call('alert', 'eggs', 'three'); run(3); vm.call('alert', 'eggs', 'three'); run(4.9)
assert.deepEqual(said(), [], 'the newer took the older one\'s place')
run(0.4)
assert.deepEqual(said(), ['eggs missed: Jevons was talking'])
vm.call('state', false, false); run(5)
assert.equal(played().length, 1, 'nothing sounds late')
reset()

// The microphone: opening it stops an alert, and nothing sounds or shakes
// while it records.
vm.call('alert', 'eggs', 'three'); run(0)
vm.call('state', true, false); vm.call('record')
assert.ok(calls.at(-1).stop)
calls.length = 0
vm.call('alert', 'stretch', 'bell'); run(6)
assert.deepEqual(calls, [], 'silent and still')
assert.deepEqual(said(), ['eggs sounding', 'stretch missed: the microphone was on'])
vm.call('state', false, false); reset()

// Stopping the voice leaves an alert alone; stopping the ticker does not.
vm.call('alert', 'eggs', 'three'); run(0)
vm.call('hush')
assert.ok(!calls.some((c) => c.stop))
vm.call('silence', 'eggs')
assert.ok(calls.at(-1).stop)
reset()
// Alerts coming without a break do not keep a reply waiting for ever.
vm.call('alert', 'a', 'three'); run(0); vm.call('speak', 'reply')
for (let t = 0; t < 9 && !said().includes('reply begins'); t++) { finish(); vm.call('alert', 'a', 'three'); run(0.9); assert.ok(t < 8, 'the reply is starved') }
vm.call('state', false, false); finish(); reset()
// A host that never says a sound ended does not hold the rest for ever.
vm.call('alert', 'a', 'three'); run(0); vm.call('alert', 'b', 'bell'); run(2.6)
assert.ok(said().includes('b sounding'))
reset()
// A host that will not play it (the app is behind another) says so, and so
// does the topic.
said(); vm.call('alert', 'a', 'three'); run(0); vm.invoke(played().at(-1).cb, { stopped: true })
assert.deepEqual(said(), ['a sounding', 'a missed: Jevons was not on screen'])
reset()
// Trying sounds by ear: each replaces the last at once, and is no alert.
vm.call('try', 'bell'); run(0); vm.call('try', 'rising'); run(0.01)
assert.equal(played().length, 2)
finish(); reset()

// An alert is not held up by the owner trying sounds by ear (the picker's
// Play and Use): it ends the preview and sounds at once, not after it.
reset(); said()
vm.call('try', 'bell'); run(0.3)
vm.call('alert', 'eggs', 'three'); run(0.25)
assert.deepEqual(said(), ['eggs sounding'], 'the preview gives way')
assert.ok(calls.some((c) => c.stop), 'and is stopped')
assert.equal(played().length, 2)
// Neither does a preview that ends by itself leave a gap before it.
finish(); reset(); said()
vm.call('try', 'bell'); run(0.3); vm.call('alert', 'eggs', 'three')
vm.call('try', 'rising'); run(0.25)
assert.deepEqual(said(), ['eggs sounding'], 'the alert goes before a preview tried after it was due')
finish(); reset(); said()
// A preview tried over and over never starves an alert.
for (let i = 0; i < 6; i++) { vm.call('try', i % 2 ? 'bell' : 'rising'); run(0.1) }
vm.call('alert', 'eggs', 'three'); run(0.25)
assert.deepEqual(said(), ['eggs sounding'])
finish(); reset(); said()
// Two alerts due while a preview plays: both sound, in turn, none dropped.
vm.call('try', 'bell'); run(0.3)
vm.call('alert', 't15', 'three'); vm.call('alert', 't20', 'bell'); run(0.25)
assert.deepEqual(said(), ['t15 sounding'])
finish(); run(0.7)
assert.deepEqual(said(), ['t20 sounding'])
finish(); reset(); said()

// Hands-free that has heard nothing gives way to an alert; one with words
// in it, or a dictation under way, does not (it stays missed, and says why).
vm.call('state', true, false, true)
vm.call('alert', 't20', 'bell'); run(0.25)
assert.deepEqual(said(), ['microphone closed', 't20 sounding'])
finish(); vm.call('state', false, false); reset(); said()
vm.call('state', true, false, false)
vm.call('alert', 't20', 'bell'); run(6)
assert.deepEqual(said(), ['t20 missed: the microphone was on'])
vm.call('state', false, false); reset(); said()
// A try waits for an open microphone as ever: it never closes one.
vm.call('state', true, false, true)
vm.call('try', 'bell'); run(2)
assert.deepEqual(said(), [], 'a preview closes no microphone')
vm.call('state', false, false); reset(); said()

// A host that will not play at all says so at once, not never.
refuse = true
vm.call('alert', 't20', 'bell'); run(0.25)
assert.deepEqual(said(), ['t20 sounding', 't20 missed: the sound could not be played'])
refuse = false
vm.call('alert', 't20', 'bell'); run(0.25)
assert.deepEqual(said(), ['t20 sounding'], 'and the next one is not held up by it')
finish(); reset()
// Bluetooth earbuds fade in after a quiet spell (2026-12-22: "your replies start quiet", never
// without them): a sound to Bluetooth leads with an inaudible lead-in, one to the phone's own
// speaker starts at once.
vm.call('alert', 'a', 'three'); run(0)
assert.equal(played().at(-1).clip.lead, undefined, 'no delay where none is needed')
finish(); reset()
audio = { outputs: [{ type: 'builtin_speaker', sink: true }, { type: 'bluetooth_a2dp', sink: true }] }
vm.call('alert', 'a', 'three'); run(0)
assert.equal(played().at(-1).clip.lead, 0.5, 'an alert to earbuds')
finish(); reset()
vm.call('cue', 200)
assert.equal(played().at(-1).clip.lead, 0.5, 'a cue to earbuds')
finish(); reset()
audio = { outputs: [{ type: 'builtin_speaker', sink: true }], route: { type: 'bluetooth_sco', sink: true } }
vm.call('alert', 'a', 'three'); run(0)
assert.equal(played().at(-1).clip.lead, 0.5, 'a call-like session routed to a headset')
finish(); reset()
audio = { outputs: [{ type: 'builtin_speaker', sink: true }, { type: 'ble_headset', sink: true }] }
vm.call('cue', 200)
assert.equal(played().at(-1).clip.lead, 0.5, 'LE Audio earbuds')
finish(); reset()
audio = { outputs: [{ type: 'builtin_speaker', sink: true }] }
console.log('sounds ok')
