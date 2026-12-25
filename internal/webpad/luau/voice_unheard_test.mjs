// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// A reply the owner could not have heard is never dropped, and never stopped for them.
//
// The Fold, 2026-12-24 14:00: the owner dictated "Say something. So I can test barge-in.", tapped
// the microphone to be ready to speak over the answer, and waited. The answer landed 3 s later,
// while that microphone was open and silent, so it was held back (a tapped microphone holds
// speech). After 20 s they said "It's not saying it." and the send of those words overtook the
// answer: composing was taken to begin at their first word, by when the answer was on the page,
// "there to be heard". It was never said and nothing in the log said why.
//
// The class: "the owner could have heard it" was decided from where a reply stood on the page, not
// from whether any of it had sounded. The rules here:
//   - a reply still owed aloud of which nothing has ever sounded is not overtaken by a message the
//     owner then composes: it is said after the send, in order;
//   - the owner beginning a turn of their own does not "stop" a reply still being prepared: it is
//     put off until their turn is over (one they have heard any of is stopped, as before);
//   - barge-in does not watch a reply before it sounds, and its settling second starts with the sound;
//   - a reply that waited and is then overtaken anyway (a message from another pad) says so.

import assert from 'node:assert/strict'
import { pad, page } from './voice_pad.mjs'

const CAPS = ['speech', 'speech_on_device', 'speech_confirmed', 'speech_started', 'level_meter', 'speak', 'audio_play', 'playback_started']
const logged = (h, re) => h.calls.event.filter((e) => re.test(JSON.stringify(e)))
const read = (h, running, next, messages) =>
  h.answer(h.calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(running, next, messages), 200)
const cues = (h) => { for (const c of h.calls.play_audio) if (c && c[1] && !c.done) { c.done = true; h.vm.invoke(c[1], { finished: true }) } }
const settle = (h) => { cues(h); h.clock.t += 0.6; h.vm.call('landed'); cues(h) }
// The owner taps the microphone and says these words; a second tap sends them.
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
const Q = { id: 'i2', position: 2, from: 'owner', text: 'say something', message_id: 'm2' }
const A = { id: 'i3', position: 3, from: 'agent', text: 'Here is a longer passage for you to talk over.' }
const Q2 = { id: 'i4', position: 4, from: 'owner', text: 'it is not saying it', message_id: 'm4' }
const A2 = { id: 'i5', position: 5, from: 'agent', text: 'That is a bug.' }
async function asked(patch) {
  const h = await pad(CAPS, { jevonsVoiceSource: 'device' }, patch ? { patch } : undefined)
  h.vm.call('open')
  h.answer(h.calls.request.length - 1, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Hello.' }]), 200)
  dictate(h, 'say something', 'm2')
  read(h, true, 2, [Q])
  settle(h)
  return h
}
const state = (h, id) => h.rows('SELECT state, why FROM reply_voice WHERE message_id = ?', [id])[0]

// The incident, as it stands once a tapped microphone that has heard nothing says a reply
// (voice_tapbarge_test.mjs): the owner's voice has begun, with no word recognised yet, when the
// reply lands. It is held, and must not be dropped by the send that follows.
async function incident(patch) {
  const h = await asked(patch)
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { started: true })
  assert.equal(h.vm.call('listening'), true)
  for (let i = 0; i < 12; i++) h.fire(0.25)
  for (let i = 0; i < 4; i++) h.vm.call('level', { level: 0.01 })
  for (let i = 0; i < 8; i++) h.vm.call('level', { level: 0.5 })
  h.clock.t += 0.5
  h.fire(0)
  read(h, false, 3, [Q, A])
  assert.equal(h.calls.speak.length, 0, 'a tapped microphone holds the reply back while the owner speaks')
  h.clock.t += 20
  dictate(h, 'it is not saying it', 'm4')
  read(h, true, 4, [Q, A, Q2])
  settle(h)
  return h
}
{
  const h = await incident()
  assert.equal(h.calls.speak.length, 1, 'the reply that waited for the microphone is said after the send')
  assert.equal(h.calls.speak[0][0].text, A.text)
  assert.equal(logged(h, /reply not spoken/).length, 0, 'nothing was dropped')
  // (The log's line for a send carries the length of what went, not of the box it emptied.)
  assert.deepEqual(logged(h, /listening ended: .*, sent/).map((e) => e[2].chars), ['say something'.length, 'it is not saying it'.length])
  // It is heard, and finished; then the answer to the new message, in order.
  h.vm.call('playback', { id: h.calls.speak[0][0].playback, state: 'started' })
  h.vm.invoke(h.calls.speak[0][1], { finished: true })
  assert.equal(state(h, 'i3').state, 'spoken')
  h.fire(0)
  read(h, false, 5, [Q, A, Q2, A2])
  settle(h)
  assert.equal(h.calls.speak.at(-1)[0].text, A2.text, 'then the answer to what they said')
  assert.equal(h.calls.speak.length, 2)
}
// The rule as it was (the place just below what is unheard, taken out): the same steps drop the
// reply, so the test above is a test of the rule.
{
  const h = await incident({ voice: [['\treturn below or lowest - 1', '\treturn over']] })
  assert.equal(h.calls.speak.length, 0, 'as it was on the Fold: never said')
  assert.equal(logged(h, /reply not spoken: the owner sent a message after it/).length, 1, 'and now, at least, with a word of why')
  assert.equal(state(h, 'i3').state, 'skipped')
}

// A reply still being prepared when the owner taps the microphone is not "stopped by the owner":
// they heard none of it. It is said when their turn is over, whether or not they sent anything.
for (const sends of [false, true]) {
  const h = await asked()
  h.fire(0)
  read(h, false, 3, [Q, A])
  settle(h)
  assert.equal(h.calls.speak.length, 1, 'the reply is asked of the host')
  assert.equal(h.vm.call('phase'), 'speaking')
  const stops = h.calls.stop_speaking.length
  h.vm.call('act', 'voice.talk')
  assert.ok(h.calls.stop_speaking.length > stops, 'the sound on its way is dropped: the microphone is theirs')
  assert.equal(h.vm.call('listening'), true)
  assert.equal(logged(h, /reply not spoken/).length, 0, 'not stopped by the owner: they heard nothing')
  assert.equal(logged(h, /reply not yet heard: still owed/).length, 1)
  assert.equal(state(h, 'i3'), undefined, 'its end is not written')
  // A late word of the sound that was dropped changes nothing.
  h.vm.call('playback', { id: h.calls.speak[0][0].playback, state: 'started' })
  if (sends) {
    dictate(h, 'it is not saying it', 'm4')
    read(h, true, 4, [Q, A, Q2])
  } else {
    h.vm.call('speech', { started: true })
    h.vm.call('act', 'voice.talk')
    h.vm.call('speech', { text: '', final: true, confirmed: true })
    h.fire(0)
    read(h, false, 3, [Q, A])
  }
  settle(h)
  assert.equal(h.calls.speak.length, 2, `said once their turn is over (${sends ? 'a message sent' : 'nothing said'})`)
  assert.equal(h.calls.speak[1][0].text, A.text)
}
// One they have heard any of is stopped by the same tap, as it always was, and stays stopped.
{
  const h = await asked()
  h.fire(0)
  read(h, false, 3, [Q, A])
  settle(h)
  h.vm.call('playback', { id: h.calls.speak[0][0].playback, state: 'started' })
  h.vm.call('act', 'voice.talk')
  assert.deepEqual({ ...state(h, 'i3') }, { state: 'skipped', why: 'the owner stopped it' })
  dictate(h, 'enough of that', 'm4')
  read(h, true, 4, [Q, A, { ...Q2, text: 'enough of that' }])
  settle(h)
  assert.equal(h.calls.speak.length, 1, 'a reply the owner stopped is not said again')
}

// A reply that waited and is overtaken all the same (a message from another pad is after it) says so.
{
  const h = await asked()
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { started: true })
  h.fire(0)
  read(h, false, 3, [Q, A])
  assert.equal(h.calls.speak.length, 0)
  h.clock.t += 1
  h.fire(0)
  read(h, true, 4, [Q, A, { id: 'i4', position: 4, from: 'owner', text: 'from the other pad', message_id: 'other-1' }])
  assert.equal(logged(h, /reply not spoken: the owner sent a message after it/).length, 1, 'no reply goes unsaid without a word of why')
  assert.equal(state(h, 'i3').state, 'skipped')
}

// Barge-in (hands-free, the one microphone): nothing breaks in on a reply before it sounds, and the
// echo floor is learnt from the sound, not from the quiet before it.
async function preparing(patch) {
  // (As voice_test.mjs's speaking(), on a host that says when a sound is heard.)
  const h = await pad(['speech', 'speak', 'mic_stream', 'playback_started'], {}, patch ? { patch } : undefined)
  h.vm.call('open')
  h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  h.sheet()
  h.vm.call('act', 'voice.talk.long_press')
  h.hear('say something')
  for (let i = 0; i < 12; i++) h.fire(0.25)
  h.vm.call('speech', { text: '', final: true })
  h.answer(h.calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)
  h.fire(0)
  read(h, true, 2, [Q])
  const second = (running, messages) => { h.clock.t += 1; h.fire(1); read(h, running, 1 + messages.length, messages) }
  second(true, [Q])
  second(true, [Q])
  for (let i = 0; i < 12; i++) h.fire(0.25)
  second(false, [Q, A])
  assert.equal(h.calls.speak.length, 1, 'the reply is asked of the host')
  assert.equal(h.vm.call('phase'), 'speaking')
  h.vm.call('mic', { info: 'echo canceller on', echo_cancelled: true })
  const stops = h.calls.stop_speaking.length
  const reports = (...levels) => { for (const level of levels) { h.clock.t += 0.1; h.vm.call('mic', { level }) } }
  // Two seconds of preparing, and a cough in them, as loud as a voice and as long as one.
  reports(...Array(12).fill(0.01), ...Array(8).fill(0.4))
  return { h, stops, reports }
}
{
  const { h, stops, reports } = await preparing()
  assert.equal(h.calls.stop_speaking.length, stops, 'nothing breaks in on a reply nobody has heard')
  assert.equal(h.vm.call('phase'), 'speaking')
  assert.equal(logged(h, /barge-in: the owner spoke over/).length, 0)
  // It sounds. The first second is the canceller settling; then the owner is heard over it.
  h.vm.call('playback', { id: h.calls.speak[0][0].playback, state: 'started' })
  reports(...Array(10).fill(0.02))
  assert.equal(h.calls.stop_speaking.length, stops)
  reports(...Array(10).fill(0.02), 0.4, 0.4, 0.4)
  assert.ok(h.calls.stop_speaking.length > stops, 'once it sounds, the owner breaks in')
  assert.equal(logged(h, /barge-in: the owner spoke over/).length, 1)
}
// As it was (the watch began when the reply was asked for): the cough stops a reply nobody has heard.
{
  const { h, stops } = await preparing({ voice: [['\tif not M.sounding() then\n\t\tb.unheard', '\tif false then\n\t\tb.unheard']] })
  assert.ok(h.calls.stop_speaking.length > stops, 'the old rule stops it before it sounds')
}

console.log('unheard replies: ok')
