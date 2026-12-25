// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// A tapped microphone that has heard nothing of the owner says the reply that lands, and the owner may talk over it.
//
// The Fold, 2026-12-24 14:00: the owner dictated "Say something so I can test barge-in", tapped the
// microphone to be ready to speak over the answer, and waited, in silence. The tapped microphone held
// every reply until their turn ended, and barge-in existed only in hands-free, so nothing was said.
//
// The rule (voice.luau, consider and breaks_in), one for both modes:
//   - the owner has not yet spoken in the turn: the reply is said, the listen closes for it, and the
//     microphone is armed to hear them over it exactly as in hands-free (only once the reply is audible,
//     a second to settle from the sound, the echo floor from that second);
//   - they speak over it: it stops, a listen of theirs begins with what the microphone heard, and their
//     words go into the draft;
//   - they have begun to speak in the turn: a reply waits for the end of it, as before;
//   - nothing broke in: the reply ends and the tapped microphone listens again.

import assert from 'node:assert/strict'
import { pad, page } from './voice_pad.mjs'

const CAPS = ['speech', 'speech_on_device', 'speech_confirmed', 'speech_started', 'level_meter', 'speak', 'audio_play', 'playback_started', 'mic_stream']
const logged = (h, re) => h.calls.event.filter((e) => re.test(JSON.stringify(e)))
const read = (h, running, next, messages) =>
  h.answer(h.calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(running, next, messages), 200)
const cues = (h) => { for (const c of h.calls.play_audio) if (c && c[1] && !c.done) { c.done = true; h.vm.invoke(c[1], { finished: true }) } }
const settle = (h) => { cues(h); h.clock.t += 0.6; h.vm.call('landed'); cues(h) }
const dictate = (h, words, mid) => {
  if (!h.vm.call('listening')) h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { started: true })
  h.vm.call('speech', { text: words, final: true, confirmed: true })
  h.vm.call('speech', { started: true })
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { text: '', final: true, confirmed: true })
  h.answer(h.calls.request.findLastIndex((r) => r[1] === 'owner_message'), true, { message_id: mid, delivery: 'started' }, 200)
  h.fire(0)
}
const Q = { id: 'i2', position: 2, from: 'owner', text: 'say something so i can test barge-in', message_id: 'm2' }
const A = { id: 'i3', position: 3, from: 'agent', text: 'Here is a longer passage for you to talk over.' }

// The owner dictated and sent a question, then taps the microphone to be ready, and says nothing.
async function waiting(patch) {
  const h = await pad(CAPS, { jevonsVoiceSource: 'device' }, patch ? { patch } : undefined)
  h.vm.call('open')
  h.answer(h.calls.request.length - 1, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Hello.' }]), 200)
  dictate(h, 'say something so i can test barge-in', 'm2')
  read(h, true, 2, [Q])
  settle(h)
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { started: true })
  assert.equal(h.vm.call('listening'), true, 'the tapped microphone is open')
  for (let i = 0; i < 12; i++) h.fire(0.25)
  return h
}
const reports = (h, ...levels) => { for (const level of levels) { h.clock.t += 0.1; h.vm.call('mic', { level }) } }
const micOn = (h) => h.calls.mic.findLast((m) => m)?.[0] === true

// Tap, silence, the reply lands: it is said, with the owner's microphone open behind the echo canceller.
async function spoken(patch) {
  const h = await waiting(patch)
  read(h, false, 3, [Q, A])
  settle(h)
  return h
}
{
  const h = await spoken()
  assert.equal(h.calls.speak.length, 1, 'the reply is said over the tapped microphone that heard nothing')
  assert.equal(h.calls.speak[0][0].text, A.text)
  assert.equal(h.vm.call('phase'), 'speaking')
  assert.equal(h.vm.call('listening'), false, 'its listen closed for the reply, as in hands-free')
  assert.equal(micOn(h), true, 'the microphone is open for the owner to break in')
  h.vm.call('mic', { info: 'echo canceller on', echo_cancelled: true })
  const stops = h.calls.stop_speaking.length
  // Armed only once it is audible: a cough while it is prepared stops nothing.
  reports(h, ...Array(10).fill(0.01), ...Array(8).fill(0.5))
  assert.equal(h.calls.stop_speaking.length, stops, 'nothing breaks in on a reply nobody has heard')
  h.vm.call('playback', { id: h.calls.speak[0][0].playback, state: 'started' })
  // The echo: the speaker is in the microphone's ear, the canceller leaves 0.2 through the reply's
  // first second and after it. That is the floor, and the reply never stops itself.
  reports(h, ...Array(10).fill(0.2))
  reports(h, ...Array(40).fill(0.2), ...Array(10).fill(0.3))
  assert.equal(h.calls.stop_speaking.length, stops, 'its own echo does not stop it')
  assert.equal(logged(h, /barge-in: the owner spoke over/).length, 0)
  assert.equal(h.vm.call('phase'), 'speaking')
  // The owner speaks over it.
  reports(h, 0.9, 0.9, 0.9)
  assert.ok(h.calls.stop_speaking.length > stops, 'the owner talks over it and it stops')
  assert.equal(logged(h, /barge-in: the owner spoke over/).length, 1)
  assert.equal(h.vm.call('listening'), true, 'their listen begins')
  // Their words go into the draft.
  h.vm.call('speech', { started: true })
  h.vm.call('speech', { text: 'wait that is enough', final: false })
  assert.equal(h.vm.call('state').draft, 'wait that is enough')
  const row = h.rows('SELECT state, why FROM reply_voice WHERE message_id = ?', ['i3'])[0]
  assert.deepEqual({ ...row }, { state: 'skipped', why: 'the owner stopped it' })
}

// Nothing broke in: the reply ends and the tapped microphone listens again, ready for the owner.
{
  const h = await spoken()
  h.vm.call('mic', { info: 'echo canceller on', echo_cancelled: true })
  h.vm.call('playback', { id: h.calls.speak[0][0].playback, state: 'started' })
  reports(h, ...Array(30).fill(0.02))
  h.vm.invoke(h.calls.speak[0][1], { finished: true })
  assert.equal(h.rows('SELECT state FROM reply_voice WHERE message_id = ?', ['i3'])[0].state, 'spoken')
  h.fire(0)
  assert.equal(h.vm.call('listening'), true, 'the tapped microphone is open again')
}

// Once the owner has begun to speak in the turn, a reply waits for the end of it, as before.
{
  const h = await waiting()
  h.vm.call('speech', { text: 'actually', final: false })
  for (let i = 0; i < 12; i++) h.fire(0.25)
  read(h, false, 3, [Q, A])
  settle(h)
  assert.equal(h.calls.speak.length, 0, 'held back while they speak')
  assert.equal(h.vm.call('listening'), true)
}

// As it was (a tapped microphone holds every reply): the first case fails, so it is the rule that is tested.
{
  const h = await spoken({ voice: [['\t\tlocal tapped = not st.sticky and t.how == "tap"', '\t\tlocal tapped = false']] })
  assert.equal(h.calls.speak.length, 0, 'the old rule says nothing, as on the Fold')
}

console.log('tapped microphone barge-in: ok')
