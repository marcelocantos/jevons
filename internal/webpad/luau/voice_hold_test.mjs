// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// No reply is spoken while the owner is dictating, and stopping a listen is not an edit (the owner,
// 2026-12-24, testing Wispr Flow suppression on the Fold: "a response from you started coming
// through, and it disconnected my microphone, and then treated it as if I'd edited the text. So I
// had to tap on it to start transcription again"). The Fold's log, 19:12: Wispr Flow took a tap
// listen and left its words in the draft; hands-free was turned on over them; 3 s later a reply was
// said, closing that listen; hands-free then found words in the draft and paused as after an edit.

import assert from 'node:assert/strict'
import { pad, page } from './voice_pad.mjs'

const CAPS = ['speech', 'speak', 'audio_play', 'background_audio']
const taking = { available: false, reason: 'Mac dictation', since: 1_800_000_000, app: 'Wispr Flow' }
const held = { available: false, reason: 'dictation' }
const free = { available: true }
const EARLIER = { id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }
const REPLY = { id: 'i2', position: 2, from: 'agent', text: 'Here is the answer.' }

const open = async () => {
  const h = await pad(CAPS, { jevonsVoiceSource: 'device' })
  h.vm.call('open')
  h.answer(0, true, page(false, 1, [EARLIER]), 200)
  h.sheet()
  h.vm.call('jevons')
  return h
}
const handsFree = (h) => {
  h.vm.call('act', 'voice.talk.long_press')
  if (!h.vm.call('listening')) { h.clock.t += 20; h.fire(1) }
  assert.equal(h.vm.call('listening'), true, 'hands-free listens')
}
// Long enough in silence that a reply would be said over hands-free (QUIET_BEFORE_SPEECH).
const beats = (h, n = 16) => { for (let i = 0; i < n; i++) { h.clock.t += 0.25; try { h.fire(0.25) } catch {} h.fire(1) } }
const arrives = (h) => { h.fire(1); h.answer(h.calls.request.findLastIndex((r) => r[0] === 'GET'), true, page(false, 2, [REPLY]), 200) }
const said = (h) => h.calls.speak.map((c) => c[0].text)
const sent = (h) => h.calls.request.filter((r) => r[0] === 'ROW' && r[1] === 'owner_message')
const sheet = (h) => h.sheet()

// The incident: words a Mac dictation left in the draft, hands-free over them, a reply.
{
  const h = await open()
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { started: true })
  h.vm.call('speech', { text: 'words kept in the draft', final: false })
  h.capability('listening', taking)
  h.capability('listening', free)
  handsFree(h)
  arrives(h)
  beats(h)
  assert.deepEqual(said(h), [], 'the reply waits while the owner is composing')
  assert.equal(h.vm.call('listening'), true, 'the microphone is not taken from them')
  assert.doesNotMatch(sheet(h), /the draft is yours/, 'nothing was edited')
  // Left there long enough, the words do not hold the reply for good: it is said, and stopping
  // for it is not an edit either: the listen comes back over the same words.
  beats(h, 100)
  assert.deepEqual(said(h), [REPLY.text])
  h.vm.invoke(h.calls.speak[0][1], { finished: true })
  for (let i = 0; i < 4 && !h.vm.call('listening'); i++) { h.clock.t += 1; h.fire(1) }
  assert.equal(h.vm.call('listening'), true)
  assert.doesNotMatch(sheet(h), /the draft is yours/)
  assert.equal(h.vm.call('state').draft, 'words kept in the draft')
  assert.equal(sent(h).length, 0, 'and they are not sent by themselves')
}

// Hands-free and silent with an empty draft is not dictating: the reply is said, as before, and the
// listen comes back by itself.
{
  const h = await open()
  handsFree(h)
  arrives(h)
  beats(h)
  assert.deepEqual(said(h), [REPLY.text])
}

// The Mac dictating holds the reply; it is said when the Mac stops.
{
  const h = await open()
  handsFree(h)
  h.capability('listening', taking)
  h.capability('replies', held)
  arrives(h)
  beats(h)
  assert.deepEqual(said(h), [], 'nothing is said over Wispr Flow')
  h.capability('listening', free)
  h.capability('replies', free)
  beats(h)
  assert.deepEqual(said(h), [REPLY.text], 'and it is said once the dictation ends')
}

// The same from a service that has only the `listening` row, and with a tap's override standing.
{
  const h = await open()
  handsFree(h)
  h.capability('listening', taking)
  h.vm.call('act', 'voice.talk')
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { text: '', final: true })
  arrives(h)
  beats(h)
  assert.deepEqual(said(h), [], 'the Mac is still dictating')
}

// The other pad dictating: the reply waits, and one already being said stops and is said again.
{
  const h = await open()
  handsFree(h)
  h.capability('replies', held)
  arrives(h)
  beats(h)
  assert.deepEqual(said(h), [], 'nothing is said over the other pad’s dictation')
  assert.equal(h.vm.call('listening'), true, 'and this pad’s microphone is left alone')
  h.capability('replies', free)
  beats(h)
  assert.deepEqual(said(h), [REPLY.text])
  const stops = h.calls.stop_speaking.length
  h.capability('replies', held)
  assert.ok(h.calls.stop_speaking.length > stops, 'a reply being said stops')
  h.capability('replies', free)
  beats(h)
  assert.deepEqual(said(h), [REPLY.text, REPLY.text], 'and stays owed')
}

// Hands-free with words in the turn when the Mac takes dictation: the words stay, are never sent by
// themselves, and hands-free listens again without a tap once the Mac stops.
{
  const h = await open()
  handsFree(h)
  h.vm.call('speech', { started: true })
  h.vm.call('speech', { text: 'spoken before the row came', final: false })
  h.capability('listening', taking)
  assert.equal(h.vm.call('listening'), false)
  h.capability('listening', free)
  for (let i = 0; i < 3 && !h.vm.call('listening'); i++) { h.clock.t += 1; h.fire(1) }
  assert.equal(h.vm.call('listening'), true, 'it listens again by itself')
  assert.doesNotMatch(sheet(h), /the draft is yours/)
  assert.equal(h.vm.call('state').draft, 'spoken before the row came')
  h.vm.call('speech', { started: true })
  h.vm.call('speech', { text: 'and this after', final: true })
  for (let i = 0; i < 40; i++) { h.clock.t += 0.25; try { h.fire(0.25) } catch {} }
  assert.equal(sent(h).length, 0, 'what the Mac may have been given is never sent by itself')
}

// The pad says on sqlpipe whether its owner is composing, not only that a microphone is open.
{
  const h = await open()
  handsFree(h)
  const rows = () => h.calls.pad_state.filter((a) => a[0] === 'dictating').map((a) => a[1]?.words)
  assert.equal(rows().at(-1), false, 'silent hands-free is not composing')
  h.vm.call('speech', { started: true })
  h.vm.call('speech', { text: 'now composing', final: false })
  h.fire(1)
  assert.equal(rows().at(-1), true)
}
