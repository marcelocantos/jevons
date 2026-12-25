// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// The Mac taking dictation (internal/service/macmic.go; the owner, 2026-12-23, "I was using Wispr
// Flow to talk to T3 Code on the laptop, and I forgot that I had the microphone turned on on
// Jevons"). While another app has the Mac's microphone the service says so in the pad's `listening`
// capability row, and the pad's open microphone waits: what it hears is not sent, hands-free says
// why in two words, and it listens again by itself once the row clears. A tap on the microphone is
// the owner's and overrides it until the Mac has stopped.

import assert from 'node:assert/strict'
import { pad, page } from './voice_pad.mjs'

const CAPS = ['speech', 'speak', 'audio_play', 'background_audio']
const taking = { available: false, reason: 'Mac dictation', since: 1_800_000_000, app: 'Wispr Flow' }
const free = { available: true }

const handsFree = async () => {
  const p = await pad(CAPS, { jevonsVoiceSource: 'device' })
  const { vm, answer, fire, sheet, clock } = p
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('jevons')
  vm.call('act', 'voice.talk.long_press')
  if (!vm.call('listening')) { clock.t += 20; fire(1) }
  assert.equal(vm.call('listening'), true, 'hands-free listens before the Mac dictates')
  return p
}
// The messages the pad wrote for the service to send (the owner_message rows).
const sent = (calls) => calls.request.filter((r) => r[0] === 'ROW' && r[1] === 'owner_message')

// Nothing heard yet: the listen closes, the line above the draft says why, nothing is sent, and the
// microphone opens again by itself a beat after the row clears.
{
  const { vm, calls, fire, sheet, capability, clock } = await handsFree()
  capability('listening', taking)
  assert.equal(vm.call('listening'), false, 'the Mac took the microphone: this pad stops listening')
  assert.match(sheet(), /Hands-free paused: Mac dictation/)
  // Late words from the recogniser it had open are not a turn.
  vm.call('speech', { text: 'words meant for the Mac', final: true })
  for (let i = 0; i < 20; i++) { clock.t += 1; fire(1) }
  assert.equal(vm.call('listening'), false, 'it stays shut while the Mac dictates')
  assert.equal(sent(calls).length, 0, 'nothing is sent while the Mac dictates')
  assert.equal(vm.call('hands_free_selected'), true, 'hands-free is still on: it is waiting, not off')
  capability('listening', free)
  for (let i = 0; i < 3 && !vm.call('listening'); i++) { clock.t += 1; fire(1) }
  assert.equal(vm.call('listening'), true, 'it listens again once the Mac has stopped')
  assert.doesNotMatch(sheet(), /Mac dictation/)
}

// Words already heard when the row arrives: kept in the draft, never sent, never lost. The Mac
// stopping does not send them, and hands-free listens again without a tap (2026-12-24: a stop is
// not an edit).
{
  const { vm, calls, fire, sheet, capability, clock } = await handsFree()
  vm.call('speech', { started: true })
  vm.call('speech', { text: 'spoken a moment before the row came', final: false })
  capability('listening', taking)
  assert.equal(vm.call('listening'), false)
  assert.equal(vm.call('state').draft, 'spoken a moment before the row came', 'what was heard stays in the draft')
  for (let i = 0; i < 20; i++) { clock.t += 1; fire(1) }
  capability('listening', free)
  for (let i = 0; i < 20; i++) { clock.t += 1; fire(1) }
  assert.equal(sent(calls).length, 0, 'what the Mac may have been given is never sent by itself')
  assert.equal(vm.call('state').draft, 'spoken a moment before the row came')
  // Stopping was not an edit: it listens again, after those words.
  assert.equal(vm.call('listening'), true)
  assert.doesNotMatch(sheet(), /the draft is yours/)
}

// A tap on the microphone overrides the pause, until the Mac has stopped: the turn it begins is
// heard and sent though the row still says the Mac is dictating.
{
  const { vm, calls, fire, capability, clock, tapSend } = await handsFree()
  capability('listening', taking)
  assert.equal(vm.call('listening'), false)
  vm.call('act', 'voice.talk')
  assert.equal(vm.call('listening'), true, 'a tap opens the microphone over the Mac dictation')
  vm.call('speech', { started: true })
  vm.call('speech', { text: 'this one is for Jevons', final: false })
  for (let i = 0; i < 4; i++) { clock.t += 1; fire(1) }
  assert.equal(vm.call('listening'), true, 'the turn is not closed again while the tap stands')
  assert.equal(vm.call('state').draft, 'this one is for Jevons')
  tapSend()
  assert.equal(sent(calls).at(-1)?.[2].text, 'this one is for Jevons', 'what the owner said after the tap is sent')
  // The next dictation is a new fact: the override does not outlast the one it was for.
  capability('listening', free)
  capability('listening', taking)
  assert.equal(vm.call('listening'), false, 'a new dictation pauses it again')
}

// A Mac that is out of reach is not heard from: a row it left behind holds nothing.
{
  const { vm, fire, sheet, capability, clock } = await handsFree()
  capability('listening', taking)
  assert.match(sheet(), /Mac dictation/)
  vm.call('disconnected')
  clock.t += 30
  fire(1)
  assert.doesNotMatch(sheet(), /Mac dictation/, 'a stale row is not the owner dictating')
}

// A listen the owner opened with a tap (hands-free off) is the same: the Mac starting to dictate
// (Wispr Flow, 2026-12-24 08:59, the Fold) closes it, nothing is sent, and what it heard stays in
// the draft. A tap listen is not reopened by itself when the Mac stops.
{
  const p = await pad(CAPS, { jevonsVoiceSource: 'device' })
  const { vm, calls, answer, fire, sheet, capability, clock } = p
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('jevons')
  vm.call('act', 'voice.talk')
  if (!vm.call('listening')) { clock.t += 20; fire(1) }
  assert.equal(vm.call('listening'), true, 'a tap listens before the Mac dictates')
  assert.equal(vm.call('hands_free_selected'), false, 'this is a tap listen, not hands-free')
  vm.call('speech', { started: true })
  vm.call('speech', { text: 'words that were for the Mac', final: false })
  capability('listening', taking)
  assert.equal(vm.call('listening'), false, 'the Mac took the microphone: the tap listen stops')
  for (let i = 0; i < 20; i++) { clock.t += 1; fire(1) }
  assert.equal(sent(calls).length, 0, 'nothing is sent from a tap listen the Mac took over')
  assert.equal(vm.call('state').draft, 'words that were for the Mac', 'what it heard stays in the draft')
  capability('listening', free)
  for (let i = 0; i < 5; i++) { clock.t += 1; fire(1) }
  assert.equal(vm.call('listening'), false, 'a tap listen is not reopened by itself')
  assert.equal(sent(calls).length, 0)
}
