// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Parking the draft while a dictation is under way (park.luau, turn.luau): the
// microphone stops, the words heard so far are kept and are the owner's, and
// they are what is parked; nothing is lost and nothing is sent. Bringing the
// draft back puts the same words in the box, with nothing listening.
// The pad with its voice modules, as owner_voice_test.mjs runs it.

import assert from 'node:assert/strict'
import { pad, page } from './voice_pad.mjs'

const caps = ['speech', 'speech_on_device', 'speech_hosted', 'speech_confirmed', 'speak']
const prefs = { jevonsVoiceRecognition: 'hosted' }

const h = await pad(caps, prefs)
h.vm.call('open')
h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
h.sheet()
h.capability('recognition', { available: true, name: 'Soniox' })
for (const at of h.calls.after.keys()) if (h.calls.after[at] && h.calls.after[at][0] === 0) { const t = h.calls.after[at]; h.calls.after[at] = null; h.vm.invoke(t[1]) }

h.vm.call('act', 'voice.talk')
h.vm.call('speech', { text: 'Can you also check the logs', final: false, engine: 'direct' })
assert.equal(h.vm.call('state').draft, 'Can you also check the logs', 'the words are in the draft while they are said')
const stopped = h.calls.stop_listening.length

h.vm.call('act', 'chat.park')
// The slide takes its moments.
for (let i = 0; i < 20; i++) for (const at of h.calls.after.keys()) { const t = h.calls.after[at]; if (t) { h.calls.after[at] = null; h.vm.invoke(t[1]) } }
assert.equal(h.vm.call('state').draft, '', 'the box gave the words up')
assert.deepEqual(h.rows('SELECT text, gone FROM parked_draft').map((r) => [r.text, r.gone]), [['Can you also check the logs', 0]], 'the words heard so far are parked')
assert.ok(h.calls.stop_listening.length > stopped, 'the microphone is closed')
assert.equal(h.vm.call('state').turn ?? null, null, 'and the dictation is over')
assert.equal(h.rows('SELECT COUNT(*) AS n FROM owner_message')[0].n, 0, 'nothing was sent')

// More speech from the turn that was open is not written into the empty box.
h.vm.call('speech', { text: 'Can you also check the logs and the', final: false, engine: 'direct' })
assert.equal(h.vm.call('state').draft, '', 'a late result of the dictation parked does not come back')

// Bring it back: the same words, in the box.
const id = h.rows('SELECT id FROM parked_draft')[0].id
h.vm.call('act', 'park.restore.' + id)
assert.equal(h.vm.call('state').draft, 'Can you also check the logs')
h.vm.close()
console.log('park voice: ok')
