// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Whose words these are (owner.luau). Someone else in the room said "So I'm
// in a chair" into the owner's dictation (2026-12-23). The owner is a man and
// the others in the house are women: the device measures each span's pitch
// (VoicePitch.java) and the bundle keeps only the owner's.
//
// owner_spans.json is real: LibriVox readers (public domain; LibriSpeech
// dev-clean, gender-labelled), one man as the owner and one woman (or, once,
// another man) as the other voice, streamed through Soniox with diarization
// on, its token times and speaker labels turned into spans with pitch by the
// same VoicePitch.java the app runs. "clean" is the recordings as they are;
// "hard" pairs low-voiced women with high-voiced men and puts the owner's
// voice through a telephone band with a hiss, which raises the pitch measured.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'

const source = readFileSync(new URL('../../padmod/bundle/owner.luau', import.meta.url), 'utf8')
const clips = JSON.parse(readFileSync(new URL('./owner_spans.json', import.meta.url), 'utf8'))

const vm = await createVM({ hostNames: [], host: () => null })
vm.load({
  owner: source,
  clock: `return { wall_ms = function() return 1000 end, choice_ms = function() return 1000 end }`,
  // The device database: owner_pitch rows, kept in the VM.
  facts: `local rows = {}
local M = {}
function M.on_restored(fn) end
function M.query(sql, args) local out = {} for _, r in rows do table.insert(out, r) end return out end
function M.exec(sql, args)
  for _, r in rows do if r.slot == args[1] then r.hz, r.seconds = args[2], args[3] return true end end
  table.insert(rows, { slot = args[1], hz = args[2], seconds = args[3] }) return true
end
function M.rows() return rows end
function M.clear() table.clear(rows) end
return M`,
  probe: `local owner = require("owner")
local facts = require("facts")
return {
  judge = function(spans, hz) return owner.judge(spans, hz) end,
  filter = function(ev) local left, whole = owner.filter(ev) return { text = ev.text, left = left, whole = whole } end,
  profile = function() return owner.profile() end,
  line = function(hz) return owner.line(hz) end,
  learn = function(id, spans, mine) return owner.learn(id, spans, mine) end,
  other_phrase = function(ev) return owner.other_phrase(ev) end,
  rows = function() return #facts.rows() end,
  clear = function() facts.clear() end,
}`,
}, 'probe')

const asList = (v) => Array.isArray(v) ? v : (v ? Object.keys(v).sort((a, b) => a - b).map(k => v[k]) : [])

// The rule against what was really said, with the default line (an adult man's) and with lines learnt
// from the owners' own voices (their median pitch, from other recordings of them: chunks of 1.5 s).
function score(set, ownerHz) {
  let right = 0, n = 0, ownerLost = 0, otherKept = 0
  for (const clip of clips.filter(c => c.set === set)) {
    const hz = ownerHz ? ownerHz[clip.clip.split('-')[0]] : undefined
    const verdicts = asList(vm.call('judge', clip.spans, hz))
    clip.spans.forEach((s, i) => {
      n++
      const mine = verdicts[i] === true
      if (mine === (s.truth === 'owner')) right++
      else if (s.truth === 'owner') ownerLost++
      else otherKept++
    })
  }
  return { right, n, ownerLost, otherKept }
}
const learnt = { 1272: 118, 2086: 125, 3000: 93, 5536: 105, 2902: 137, 174: 148 }
const clean = score('clean'), cleanLearnt = score('clean', learnt)
const hard = score('hard'), hardLearnt = score('hard', learnt)
console.log('owner: clean clips', clean, 'learnt', cleanLearnt, '; hard clips', hard, 'learnt', hardLearnt)
// Every word right on the clean clips: the woman's words all left out, none of the owner's.
assert.deepEqual(clean, { right: 40, n: 40, ownerLost: 0, otherKept: 0 })
// A learnt line one low-voiced woman (166 Hz) gets under, against an owner at 125 Hz.
assert.deepEqual(cleanLearnt, { right: 39, n: 40, ownerLost: 0, otherKept: 1 })
// The ratchet on the hard clips (telephone band raises the owner's measured pitch; a male visitor):
// numbers move only by a deliberate change here.
assert.deepEqual(hard, { right: 24, n: 37, ownerLost: 10, otherKept: 3 })
assert.deepEqual(hardLearnt, { right: 28, n: 37, ownerLost: 0, otherKept: 9 })

// The incident: the owner dictating, a woman in the room, both labelled by the recogniser.
const said = [
  { text: 'I want to check the', speaker: '1', hz: 112, voiced: 1.1, final: true },
  { text: ' battery tonight.', speaker: '1', hz: 118, voiced: 0.7, final: true },
  { text: " So I'm in a chair.", speaker: '2', hz: 205, voiced: 0.8, final: true },
  { text: ' And then charge the car.', speaker: '1', hz: 109, voiced: 1.2, final: false },
]
let r = vm.call('filter', { text: "I want to check the battery tonight. So I'm in a chair. And then charge the car.", spans: said })
assert.equal(r.text, 'I want to check the battery tonight. And then charge the car.')
assert.deepEqual(asList(r.left), ["So I'm in a chair."])
assert.equal(r.whole, "I want to check the battery tonight. So I'm in a chair. And then charge the car.")

// One voice in the clip and it is not his: by pitch alone, all of it is left out.
r = vm.call('filter', { text: "So I'm in a chair.", spans: [{ text: "So I'm in a chair.", speaker: '1', hz: 198, voiced: 0.9, final: true }] })
assert.equal(r.text, '')
// The owner's own rise at a sentence's end is still his: his label is judged as a whole.
r = vm.call('filter', { text: 'Is that right? Really?', spans: [
  { text: 'Is that right?', speaker: '1', hz: 120, voiced: 1.4 }, { text: ' Really?', speaker: '1', hz: 190, voiced: 0.4 }] })
assert.equal(r.text, 'Is that right? Really?')
assert.equal(r.left, undefined)
// Too little voice to tell: the owner's.
r = vm.call('filter', { text: 'Hmm, ok.', spans: [{ text: 'Hmm, ok.', hz: 230, voiced: 0.1 }] })
assert.equal(r.text, 'Hmm, ok.')
// Spans that do not spell the text (a record without times came last): nothing is judged.
r = vm.call('filter', { text: 'Something else entirely', spans: [{ text: 'Other words', hz: 220, voiced: 1 }] })
assert.equal(r.text, 'Something else entirely')
// No spans (a recogniser without times): everything is kept.
r = vm.call('filter', { text: 'Plain words' })
assert.equal(r.text, 'Plain words')

// The owner's pitch: an adult man's until enough is learnt, then his, held to a man's range.
vm.call('clear')
assert.equal(vm.call('profile').hz, 120)
assert.equal(vm.call('line'), 162)
assert.equal(vm.call('line', 95), 150, 'never below 150')
assert.equal(vm.call('line', 160), 200, 'never above 200')
for (let i = 0; i < 4; i++) {
  assert.equal(vm.call('learn', 'dictation-' + i, [{ text: 'mine', hz: 140 + i, voiced: 6 }]), true)
}
assert.equal(vm.call('profile').hz, 141, 'his own, once there are 20 s from three dictations')
assert.equal(vm.call('learn', 'short', [{ text: 'a', hz: 140, voiced: 0.5 }]), false, 'too little voice: nothing learnt')
// Learnt only from what was judged his: a woman's span in the same dictation is not.
vm.call('clear')
vm.call('learn', 'mixed', [{ text: 'his', speaker: '1', hz: 110, voiced: 3 }, { text: 'hers', speaker: '2', hz: 210, voiced: 3 }])
assert.equal(vm.call('rows'), 1)
// Put back by the owner: his, whatever the line said.
for (let i = 0; i < 4; i++) vm.call('learn', 'back-' + i, [{ text: 'mine', hz: 170, voiced: 6 }], true)
assert.equal(vm.call('profile').hz, 165, 'a learnt pitch stays a man\'s')
// A slot per dictation: the same id rewrites its row.
const before = vm.call('rows')
vm.call('learn', 'back-0', [{ text: 'mine', hz: 150, voiced: 6 }], true)
assert.equal(vm.call('rows'), before)

// A phrase the device heard: another voice's is not taken; a short or unmeasured one is.
vm.call('clear')
assert.equal(vm.call('other_phrase', { id: 'mic_off', hz: 215, voiced: 0.6 }), true)
assert.equal(vm.call('other_phrase', { id: 'mic_off', hz: 130, voiced: 0.6 }), false)
assert.equal(vm.call('other_phrase', { id: 'wake', hz: 215, voiced: 0.1 }), false)
assert.equal(vm.call('other_phrase', { id: 'wake' }), false)

console.log('Owner: only the owner\'s words are kept; another voice in the room is left out, and can be put back')
