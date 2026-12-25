// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// Talking to the chat's thread (🎯T148), in the browser host's Luau VM
// against a scripted host and daemon (make luau-web-test): the words
// appear in the draft as they are heard, the final words are sent as a
// typed message is, the reply's first paragraph is spoken once the agent
// has finished, a tap stops the voice and takes the turn, and a host
// that cannot both listen and speak on the device shows no microphone.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { SPEECH_NOTICE, shownWords } from './speech_notice.mjs'
import { COMMANDS_ON_SCREEN, modules, pad, page, source } from './voice_pad.mjs'

// The Mac's Unix time, which a status's back_at is read against: the pad's wall clock, not its uptime
// (the host's now(), which the tests move by clock.t, and which a back_at is never compared with).
const wallNow = () => Math.floor(Date.now() / 1000)

// Hands-free's one tone beside an open microphone: it is listening (880 Hz). The pause before a
// turn sends itself was once counted aloud with ticks; the owner found them more annoying than
// useful (2026-12-22), so nothing sounds while it runs down, in hands-free or on a tap.
const listenTones = (calls) => calls.tone.filter(([t]) => t.hz === 880).length

{
  const { vm, calls, answer, fire, sheet, clock } = await pad(['speech', 'speak', 'audio_play', 'background_audio'], { jevonsVoiceSource: 'device' })
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('jevons')
  const beats = (n) => { for (let i = 0; i < n; i++) fire(0.25) }
  // A tap: the pause runs down in silence.
  vm.call('act', 'voice.talk')
  vm.call('speech', { started: true })
  vm.call('speech', { text: 'typed by voice with the screen in hand', final: false })
  beats(11)
  assert.equal(calls.tone.length, 0, 'a tapped turn makes no sound while the pause runs down')
  beats(1)
  vm.call('speech', { text: 'typed by voice with the screen in hand', final: true })
  vm.invoke(calls.play_audio.at(-1)[1], { finished: true })
  answer(calls.request.length - 1, true, { message_id: 'm0', delivery: 'started' }, 200)
  // Hands-free: the same, whatever the pause does.
  vm.call('act', 'voice.talk.long_press')
  assert.equal(vm.call('hands_free_selected'), true)
  if (!vm.call('listening')) { clock.t += 20; fire(1) }
  assert.equal(vm.call('listening'), true)
  vm.call('speech', { started: true })
  const tones = calls.tone.length
  vm.call('speech', { text: 'one two three', final: false })
  beats(7)
  vm.call('speech', { text: 'one two three four five six seven', final: false })
  beats(11)
  assert.equal(calls.tone.length, tones, 'hands-free does not count the pause aloud')
  beats(1)
  assert.equal(calls.stop_listening.length, 2, 'the pause still ends the turn')
}

// 🎯T1522. Only a host that granted background audio can continue a turn.
// Exercise the production reducer, reply order and device rows, without
// treating the scripted lifecycle or the captured host calls as Android.
{
  const { vm, calls, answer, fire, sheet, hear, clock } = await pad(['speech', 'speak', 'audio_play', 'background_audio'], { jevonsVoiceSource: 'device' })
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('act', 'voice.talk.long_press')
  assert.equal(calls.background_audio[0][0].end, 'End')
  vm.call('lifecycle', 'inactive')
  vm.call('lifecycle', 'background')
  assert.ok(vm.call('readTimer'))
  vm.call('on_audio_session', 'interrupted')
  assert.equal(vm.call('listening'), false)
  fire(1)
  assert.equal(vm.call('listening'), false)
  vm.call('on_audio_session', 'resumed')
  for (let position = 2; position <= 6; position += 2) {
    assert.equal(vm.call('listening'), true)
    vm.call('speech', { started: true })
    vm.call('speech', { started: true })
    assert.equal(listenTones(calls), position / 2)
    const text = 'Question number ' + position
    const reply = 'Answer number ' + position
    hear(text)
    // The 3 s pause runs down behind the keyguard in silence.
    const before = calls.tone.length
    for (let tick = 1; tick <= 12; tick++) fire(0.25)
    assert.equal(calls.tone.length, before, 'no tick sounds')
    vm.call('speech', { text: '', final: true })
    assert.equal(calls.request.at(-1)[2].text, text)
    assert.equal(calls.play_audio.at(-1)[0].filename, 'sent.wav')
    vm.invoke(calls.play_audio.at(-1)[1], { finished: true })
    const id = 'm' + position
    answer(calls.request.length - 1, true, { message_id: id, delivery: 'started' }, 200)
    fire(0)
    answer(calls.request.length - 1, true, page(false, position + 1, [
      { id: 'owner' + position, position, from: 'owner', text, message_id: id },
      { id: 'agent' + position, position: position + 1, from: 'agent', text: reply } ]), 200)
    assert.equal(calls.speak.at(-1)[0].text, reply)
    vm.invoke(calls.speak.at(-1)[1], { finished: true })
    clock.t += 1
    fire(0.7)
  }
  assert.equal(calls.speak.length, 3)
  vm.call('lifecycle', 'active')
  assert.match(sheet(), /Answer number 6/)
  assert.equal(vm.call('hands_free_selected'), true)
  // One grant, never asked again on return. The notice it shows said
  // paused only while the call had the audio.
  assert.deepEqual(calls.background_audio.map(([spec]) => spec.live), [true, false, true])
  vm.call('lifecycle', 'background')
  vm.call('disconnected')
  fire(1)
  fire(1)
  assert.equal(calls.play_audio.filter(([clip]) => clip.filename === 'off.wav').length, 1)
  assert.equal(vm.call('listening'), false)
  // Nothing listens while the Mac is out of reach: the lock screen says paused.
  assert.equal(calls.background_audio.at(-1)[0].live, false)
  assert.equal(vm.call('hands_free_selected'), true)
  vm.invoke(calls.play_audio.at(-1)[1], { finished: true })
  vm.call('reconnected')
  fire(1)
  assert.equal(vm.call('listening'), true)
  assert.equal(calls.background_audio.at(-1)[0].live, true)
  vm.call('speech', { started: true })
  assert.equal(listenTones(calls), 4)
  vm.call('speech', { text: 'keep these words', final: false })
  vm.call('on_audio_session', 'end')
  vm.call('speech', { text: 'a stale final', final: true })
  vm.call('lifecycle', 'active')
  assert.equal(vm.call('state').draft, 'keep these words')
  assert.equal(vm.call('hands_free_selected'), false)
  assert.equal(vm.call('listening'), false)
  assert.equal(calls.background_audio.at(-1)[0] ?? null, null)
  assert.equal(calls.request.filter(r => r[0] === 'ROW').length, 3)
}

// The car's mic without a call. With one of the owner's cars connected, or car mode on, the
// notice asks the host to open a Bluetooth route's mic in voice-recognition mode (CarMic.java),
// and says so again when the car comes or goes mid-session. The host's account of which route it
// took, and why, is a client.voice line the service log relays.
{
  const { vm, calls, answer, sheet } = await pad(['speech', 'speak', 'audio_play', 'background_audio'], { jevonsVoiceSource: 'device' })
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('act', 'voice.talk.long_press')
  assert.equal(calls.background_audio[0][0].car_mic ?? null, null, 'no car: the call route, as before')
  vm.call('car', false, true)
  assert.equal(calls.background_audio.at(-1)[0].car_mic, 'voice_recognition', 'the car connected mid-session')
  assert.equal(calls.background_audio.at(-1)[0].live, true, 'the notice still says live')
  const told = calls.background_audio.length
  vm.call('car', true, true)
  assert.equal(calls.background_audio.length, told, 'car mode on as well changes nothing the host is told')
  vm.call('car', false, false)
  assert.equal(calls.background_audio.at(-1)[0].car_mic ?? null, null, 'the car went')
  vm.call('car', true, false)
  assert.equal(calls.background_audio.at(-1)[0].car_mic, 'voice_recognition', 'car mode by hand')
  vm.call('on_car_mic', { route: 'voice_recognition', reason: 'opened', how: 'system', reopens: 0, mode: 0 })
  vm.call('on_car_mic', { route: 'call', reason: 'the car opened no audio within 4 s', how: '', reopens: 1, mode: 0 })
  const lines = calls.event.filter(([kind, summary]) => kind === 'client.voice' && summary.startsWith('car mic'))
    .map(([, summary, detail]) => [summary, detail.reason, detail.how ?? null, detail.reopens])
  assert.deepEqual(lines, [
    ['car mic: voice-recognition', 'opened', 'system', 0],
    ['car mic: call fallback', 'the car opened no audio within 4 s', null, 1],
  ])
}

// 🎯T1522. A call or a duck after words, behind the keyguard: the turn
// is not closed. The microphone stops, the lock screen says paused, and
// when the audio is back the same turn hears again and sends itself with
// both parts. Words still waiting in an unsendable draft end hands-free
// audibly instead of a silent pause under a notice that says live.
{
  const { vm, calls, answer, fire, sheet, hear } = await pad(['speech', 'speak', 'audio_play', 'background_audio'], { jevonsVoiceSource: 'device' })
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.talk.long_press')
  vm.call('lifecycle', 'inactive')
  vm.call('lifecycle', 'background')
  assert.equal(vm.call('listening'), true)
  vm.call('speech', { started: true })
  hear('first part')
  vm.call('speech', { text: 'and then', final: false })
  const before = calls.request.length
  vm.call('on_audio_session', 'interrupted')
  assert.equal(vm.call('listening'), false)
  assert.equal(calls.background_audio.at(-1)[0].live, false)
  // The closed session answers late; the call goes on for a while.
  vm.call('speech', { text: 'a stale final', final: true })
  // (No tick is left running: the pause and the quiet limit wait too.)
  assert.throws(() => fire(0.25), /no 0.25 s timer/)
  for (let second = 0; second < 10; second++) fire(1)
  assert.equal(vm.call('listening'), false)
  assert.equal(calls.request.slice(before).filter(r => r[2] && r[2].text).length, 0)
  assert.equal(vm.call('hands_free_selected'), true)
  vm.call('on_audio_session', 'resumed')
  assert.equal(vm.call('listening'), true)
  assert.equal(calls.background_audio.at(-1)[0].live, true)
  fire(0.3)
  vm.call('speech', { started: true })
  hear('second part')
  for (let tick = 0; tick < 12; tick++) fire(0.25)
  vm.call('speech', { text: '', final: true })
  const sent = calls.request.slice(before).filter(r => r[2] && r[2].text)
  assert.equal(sent.length, 1)
  assert.match(sent[0][2].text, /first part and then second part/i)
  assert.doesNotMatch(sent[0][2].text, /stale/)
  assert.equal(vm.call('hands_free_selected'), true)
  assert.equal(calls.background_audio.at(-1)[0].live, true)
}

{
  const { vm, calls, answer, fire, sheet, hear, rows } = await pad(['speech', 'speak', 'audio_play', 'background_audio'], { jevonsVoiceSource: 'device' })
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.talk.long_press')
  vm.call('lifecycle', 'inactive')
  vm.call('lifecycle', 'background')
  vm.call('speech', { started: true })
  vm.call('speech', { text: 'words that never become final', final: false })
  // The recogniser fails under them: they are kept, unconfirmed, and the
  // turn cannot send itself. Locked, nobody can send them either, and
  // hands-free goes on all the same.
  vm.call('speech', { error: 'network' })
  fire(0.3)
  vm.call('speech', { started: true })
  for (let tick = 0; tick < 12; tick++) fire(0.25)
  vm.call('speech', { text: '', final: true })
  assert.equal(calls.request.filter(r => r[1] === 'owner_message').length, 0, 'a broken dictation was sent')
  for (const wait of [0.7, 1, 1]) if (!vm.call('listening')) fire(wait)
  assert.equal(vm.call('hands_free_selected'), true, 'hands-free waited for a hand')
  assert.equal(vm.call('state').draft, '', 'the broken words are out of the way of the next')
  assert.equal(rows("SELECT text FROM parked_draft WHERE gone = 0")[0].text, 'words that never become final', 'and are kept')
}

// 🎯T1522. A call ends while the link to the Mac is down: the suspended
// turn does not hear again until the link is back, the lock screen says
// paused meanwhile, and then the same turn hears again and sends one
// message with both parts.
{
  const { vm, calls, answer, fire, sheet, hear } = await pad(['speech', 'speak', 'audio_play', 'background_audio'], { jevonsVoiceSource: 'device' })
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.talk.long_press')
  vm.call('lifecycle', 'inactive')
  vm.call('lifecycle', 'background')
  vm.call('speech', { started: true })
  hear('first part')
  const before = calls.request.length
  vm.call('on_audio_session', 'interrupted')
  vm.call('disconnected')
  fire(1)
  vm.call('on_audio_session', 'resumed')
  for (let second = 0; second < 5; second++) fire(1)
  assert.equal(vm.call('listening'), false, 'nothing listens while the Mac is out of reach')
  assert.equal(calls.background_audio.at(-1)[0].live, false)
  assert.equal(vm.call('hands_free_selected'), true)
  assert.equal(calls.request.slice(before).filter(r => r[2] && r[2].text).length, 0)
  vm.call('reconnected')
  fire(1)
  assert.equal(vm.call('listening'), true, 'the same turn hears again once the link is back')
  assert.equal(calls.background_audio.at(-1)[0].live, true)
  fire(0.3)
  vm.call('speech', { started: true })
  hear('second part')
  for (let tick = 0; tick < 12; tick++) fire(0.25)
  vm.call('speech', { text: '', final: true })
  const sent = calls.request.slice(before).filter(r => r[2] && r[2].text)
  assert.equal(sent.length, 1)
  assert.match(sent[0][2].text, /first part second part/i)
  assert.equal(vm.call('hands_free_selected'), true)
}

// 🎯T1522. A module fails behind the keyguard: hands-free ends audibly and
// the host lets the grant (and its notice) go. In front, the grant stays
// known, so the notice still follows and the next lock still listens.
{
  const { vm, calls, answer, sheet } = await pad(['speech', 'speak', 'audio_play', 'background_audio'], { jevonsVoiceSource: 'device' })
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.talk.long_press')
  vm.call('lifecycle', 'inactive')
  vm.call('lifecycle', 'background')
  assert.equal(vm.call('listening'), true)
  vm.call('on_module_failure', { handler: 'on_speech', rejected: false })
  assert.deepEqual(calls.background_audio.at(-1).slice(0, 2).map(v => v ?? null), [null, 'prop_nack'])
  assert.equal(vm.call('hands_free_selected'), false)
  assert.equal(vm.call('listening'), false)
}
{
  const { vm, calls, answer, sheet, fire, clock } = await pad(['speech', 'speak', 'audio_play', 'background_audio'], { jevonsVoiceSource: 'device' })
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.talk.long_press')
  assert.equal(vm.call('listening'), true)
  vm.call('on_module_failure', { handler: 'on_speech', rejected: false })
  assert.notEqual(calls.background_audio.at(-1)[0] ?? null, null, 'in front the grant is kept')
  assert.equal(calls.background_audio.at(-1)[0].live, false, 'and says paused while hands-free waits')
  assert.equal(vm.call('hands_free_selected'), true)
  vm.call('lifecycle', 'inactive')
  vm.call('lifecycle', 'background')
  clock.t += 30
  for (let second = 0; second < 3; second++) fire(1)
  assert.equal(vm.call('listening'), true, 'locked after the back-off, it listens again under the same grant')
  assert.equal(calls.background_audio.at(-1)[0].live, true)
}

// 🎯T1522. A pause a speech event causes reaches the lock screen at once,
// not on the next beat.
{
  const { vm, calls, answer, sheet } = await pad(['speech', 'speak', 'audio_play', 'background_audio'], { jevonsVoiceSource: 'device' })
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.talk.long_press')
  vm.call('lifecycle', 'inactive')
  vm.call('lifecycle', 'background')
  vm.call('speech', { started: true })
  assert.equal(calls.background_audio.at(-1)[0].live, true)
  vm.call('speech', { error: 'denied' })
  assert.equal(vm.call('listening'), false)
  assert.equal(calls.background_audio.at(-1)[0].live, false)
}

{
  const h = await pad(['speech', 'speak', 'background_audio'], {}, { refuseBackground: true })
  h.vm.call('open')
  h.answer(0, true, page(false, 1, []), 200)
  h.sheet()
  h.vm.call('act', 'voice.talk.long_press')
  h.vm.call('lifecycle', 'background')
  assert.equal(h.vm.call('listening'), false)
  assert.match(h.vm.call('toast'), /notification/)
}

// Teardown cancels queued playback. A terminal failure asks for one
// platform tone on release, even if the service reports it twice.
{
  const { vm, calls, answer, sheet } = await pad(['speech', 'speak', 'audio_play', 'background_audio'])
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.talk.long_press')
  vm.call('lifecycle', 'background')
  vm.call('on_audio_session', 'failed')
  vm.call('on_audio_session', 'failed')
  assert.deepEqual(calls.background_audio.slice(1), [[null, 'prop_nack']])
  assert.equal(vm.call('hands_free_selected'), false)
  assert.equal(vm.call('listening'), false)
}

// Neither ending gesture waits for a final or submits a draft.
for (const end of ['long press', 'silence']) {
  const { vm, calls, answer, sheet, fire } = await pad(['speech', 'speak', 'background_audio'])
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.quiet_limit.120')
  vm.call('act', 'voice.talk.long_press')
  if (end === 'silence') {
    vm.call('lifecycle', 'background')
    for (let i = 0; i < 480; i++) fire(0.25)
  } else {
    vm.call('speech', { text: 'this is a draft', final: false })
    vm.call('act', 'voice.talk.long_press')
  }
  assert.equal(vm.call('hands_free_selected'), false, end)
  assert.equal(vm.call('listening'), false, end)
  assert.equal(calls.background_audio.at(-1)[0] ?? null, null)
  assert.equal(calls.request.filter(r => r[0] === 'ROW').length, 0)
}

// 🎯T1515: the Mac restarts between a partial and the retry.
{
  const h = await pad(['speech', 'speech_on_device', 'speech_hosted', 'speak'])
  const vm = h.vm
  vm.call('open')
  h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  h.sheet()
  h.capability('recognition', { available: true, name: 'Soniox' })
  h.prefs.jevonsVoiceRecognition = 'hosted'
  const words = 'a thought '.repeat(22) + 'OK'
  vm.call('act', 'voice.talk')
  vm.call('speech', { text: words, final: false, engine: 'hosted' })
  vm.call('speech', { error: 'hosted: the Mac could not be reached for hosted recognition' })
  // The Mac restarts: the link is down, and its rows stand as they were.
  vm.call('disconnected')
  vm.call('act', 'voice.settings')
  vm.call('act', 'voice.settings')
  h.fire(0.5)
  const check = () => {
    assert.equal(vm.call('listening'), false)
    assert.equal(h.calls.pad_state.at(-1)[1] ?? null, null)
    assert.equal(h.rows("SELECT text FROM thread_draft WHERE thread_id = 'thread-jevons'")[0].text, words)
    assert.equal(h.sheet().split(words).length, 2, 'one visible copy')
    assert.doesNotMatch(h.sheet(), /lost its connection|missing/, 'nothing is said of it')
  }
  check()
  vm.call('restore', vm.call('save'))
  check()
  vm.call('reconnected')
  vm.call('act', 'voice.settings')
  h.capability('recognition', { available: true, name: 'Soniox' })
  vm.call('act', 'voice.settings')
  vm.call('act', 'voice.talk')
  vm.call('imminent')
  assert.deepEqual(h.calls.pad_state.at(-1), ['dictating', { active: true, words: true }])
  assert.equal(vm.call('listening'), true)
  vm.call('speech', { text: 'continued', final: false, engine: 'direct' })
  vm.call('disconnected')
  const stops = h.calls.stop_listening.length
  vm.call('act', 'voice.talk')
  assert.equal(h.calls.stop_listening.length, stops + 1, 'an open direct stream can finish without the Mac')
  vm.call('imminent')
  assert.deepEqual(h.calls.pad_state.at(-1), ['dictating', { active: true, words: true }])
  assert.equal(vm.call('listening'), true)
  vm.call('speech', { text: 'continued here', final: true, confirmed: true, engine: 'direct' })
  // What was broken off is parked, whole, and what was said next is a message of its own.
  assert.equal(vm.call('state').draft, '')
  assert.deepEqual(h.rows('SELECT text FROM parked_draft WHERE gone = 0').map((r) => r.text), [words])
  assert.deepEqual(h.calls.request.filter(r => r[1] === 'owner_message').map((r) => r[2].text), ['continued here'])
  vm.close()
}

// The spoken form: the reply's first block, as the daemon says it (voice.Speech), to the same table.
{
  const { vm } = await pad(['speech', 'speak'])
  const table = JSON.parse(readFileSync(new URL('../../voice/testdata/spoken.json', import.meta.url), 'utf8'))
  for (const [reply, want] of table) assert.equal(vm.call('spoken', reply), want, JSON.stringify(reply))
  // Said whole, however long, in parts the daemon splits the same way (voice.Parts).
  const long = 'First sentence here. ' + 'word '.repeat(200)
  assert.equal(vm.call('spoken', long), long.trim(), 'a long first block is not cut')
  const parts = JSON.parse(readFileSync(new URL('../../voice/testdata/spoken_parts.json', import.meta.url), 'utf8'))
  for (const c of parts) assert.deepEqual(vm.call('spoken_parts', vm.call('spoken', c.text)), c.parts, JSON.stringify(c.text.slice(0, 40)))
}

// An effect can fail after posting capture and queuing a callback.
{
  const { vm, calls, answer, sheet } = await pad(['speech', 'speech_on_device'])
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('inject')
  assert.throws(() => vm.call('act', 'voice.talk'), /injected handler failure/)
  vm.call('on_module_failure', { handler: 'on_action', rejected: false })
  assert.equal(calls.listen.length, 1)
  assert.equal(vm.call('listening'), false)
  assert.equal(vm.call('state').draft, '')
  assert.match(sheet(), /Voice stopped/)
  assert.equal(calls.request.some(r => r[1] === 'owner_message'), false)
}

// A host that cannot listen: no microphone.
{
  const { vm, answer, sheet, clock } = await pad([])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Hello.' }]), 200)
  assert.doesNotMatch(sheet(), /voice\.talk/)
}

// A host that can listen but does not promise to keep the audio on the device (an app from
// before 🎯T148): the microphone shows, cannot be used, and nothing ever listens.
{
  const { vm, calls, answer, sheet, clock } = await pad(['speech'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Hello.' }]), 200)
  assert.match(sheet(), /voice\.unavailable/)
  assert.doesNotMatch(sheet(), /voice\.talk/)
  vm.call('act', 'voice.talk')
  vm.call('act', 'voice.talk.long_press')
  vm.call('act', 'voice.unavailable')
  assert.equal(calls.listen.length, 0)
}

// The voice says exactly the replies the transcript shows (shown.luau; the owner,
// 2026-12-18, heard replies between the ones on screen): with the speaker on, a reply that is
// only ·, a worker's report and a daemon's note are neither shown nor said; the reply after
// them is both.
{
  const caps = ['speech', 'speech_on_device', 'speak', 'audio_play']
  const { vm, calls, answer, fire, sheet } = await pad(caps, { jevonsVoiceSource: 'device' })
  vm.call('jevons')
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.speaker')
  const read = (msg) => {
    fire(1)
    answer(calls.request.length - 1, true, page(false, msg.position, [msg]), 200)
  }
  read({ id: 'i2', position: 2, from: 'agent', text: '·' })
  read({ id: 'i3', position: 3, from: 'other', text: 'Worker report: all done.' })
  read({ id: 'i4', position: 4, from: 'system', text: 'Task finished.' })
  read({ id: 'i5', position: 5, from: 'agent', text: ' \u00b7\n' })
  assert.equal(calls.speak.length + calls.words.length + calls.play_audio.length, 0, 'nothing hidden is said')
  read({ id: 'i6', position: 6, from: 'agent', text: 'On screen.' })
  assert.equal(calls.speak.at(-1)?.[0].text, 'On screen.', 'the shown reply is said')
  assert.equal(calls.speak.length, 1)
  for (const hidden of ['Worker report', 'Task finished']) assert.doesNotMatch(sheet(), new RegExp(hidden))
}

// A hold mutes this device. Silence consumes replies instead of
// pausing the queue, even when a turn streams through the next hold.
{
  const caps = ['speech', 'speech_on_device', 'speak', 'audio_play']
  const { vm, calls, answer, fire, sheet, prefs } = await pad(caps, { jevonsVoiceSource: 'device' })
  vm.call('jevons')
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  const speaker = () => vm.call('sheet').speaker
  const hold = () => vm.call('act', 'voice.speaker.long_press')
  const read = (position, text, run, live = false) => {
    fire(1)
    const msg = { id: 'i' + position, position, from: 'agent', text, live, run }
    answer(calls.request.length - 1, true, { ...page(live, position, [msg]), active_run: live ? run : undefined }, 200)
  }
  assert.equal(speaker().on_long_press, true)
  vm.call('act', 'voice.speaker')
  read(2, 'Speaking.')
  read(3, 'Queued.')
  assert.equal(calls.speak.length, 1)
  const before = [calls.stop_speaking.length, calls.stop_audio.length]
  hold()
  assert.deepEqual([calls.stop_speaking.length, calls.stop_audio.length], before.map(n => n + 1))
  assert.equal(speaker().icon, 'speaker_muted')
  assert.match(speaker().label, /muted.*restore sound/)
  // A tap on the crossed-out speaker gives the sound back, as a hold does; what the hold silenced stays unsaid.
  vm.call('act', 'voice.speaker')
  assert.equal(speaker().icon, 'speaker_on')
  assert.equal(calls.speak.length, 1)
  hold()
  assert.equal(speaker().icon, 'speaker_muted')
  read(4, 'Streaming', 'old', true)
  hold()
  assert.equal(speaker().icon, 'speaker_on')
  vm.invoke(calls.speak[0][1], { finished: true })
  read(5, 'Final.', 'old')
  assert.equal(calls.speak.length, 1)
  assert.doesNotMatch(sheet(), /not spoken/, 'replies the owner muted or stopped are not reported')
  read(6, 'Fresh.', 'new')
  assert.equal(calls.speak.at(-1)[0].text, 'Fresh.')
  vm.call('act', 'voice.speaker')
  assert.equal(speaker().icon, 'speaker')
  hold()
  vm.call('lifecycle', 'inactive')
  hold()
  vm.call('lifecycle', 'active')
  assert.equal(speaker().icon, 'speaker_muted')
  assert.equal(calls.adjust_volume.length, 0)

  const h = await pad(caps, { ...prefs, jevonsOutputMute: 'auto' })
  h.vm.call('jevons')
  h.vm.call('open')
  h.answer(0, true, page(false, 1, []), 200)
  assert.match(h.sheet(), /speaker_muted/)
  h.vm.call('act', 'voice.talk')
  h.hear('Any news?')
  h.vm.call('act', 'voice.test.0')
  assert.equal(h.vm.call('listening'), true)
  h.tapSend()
  assert.equal(h.calls.request.at(-1)[2].text, 'Any news?')
  // Jevons was muted when it was written: the agent is told the speaker was off.
  assert.equal(h.calls.request.at(-1)[2].speaker, false)
  h.answer(h.calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)
  h.fire(0)
  h.answer(h.calls.request.length - 1, true, page(false, 3, [
    { id: 'i2', position: 2, from: 'owner', text: 'Any news?', message_id: 'm2' },
    { id: 'i3', position: 3, from: 'agent', text: 'Text only.' } ]), 200)
  h.vm.call('act', 'voice.cue.on')
  assert.match(h.sheet(), /Text only/)
  assert.equal(h.calls.speak.length + h.calls.play_audio.length + h.calls.words.length, 0)
  h.vm.call('act', 'voice.speaker.long_press')
  assert.equal(h.vm.call('sheet').speaker.icon, 'speaker_live')
  h.vm.call('act', 'voice.test.0')
  assert.equal(h.calls.speak.length, 1)
}

// The mute is a fact of the device (facts.luau, output_mute): it outlives the app, which is
// updated at any time, and nothing of it stays in the preferences. A pad muted by an older
// bundle stays muted, and unmuting it sticks.
{
  const caps = ['speech', 'speech_on_device', 'speak', 'audio_play']
  const start = async (prefs, device) => {
    const h = await pad(caps, prefs, { device })
    h.vm.call('jevons')
    h.vm.call('open')
    h.answer(0, true, page(false, 1, []), 200)
    h.icon = () => h.vm.call('sheet').speaker.icon
    return h
  }
  const first = await start({})
  assert.equal(first.icon(), 'speaker')
  first.vm.call('act', 'voice.speaker.long_press')
  assert.deepEqual(first.prefs, {}, 'nothing goes into the preferences')
  const restarted = await start({}, first.device)
  assert.equal(restarted.icon(), 'speaker_muted', 'muted still after the app restarts')
  restarted.vm.call('act', 'voice.speaker')
  assert.equal((await start({}, first.device)).icon(), 'speaker', 'and unmuted still')

  const older = await start({ jevonsOutputMute: 'auto' })
  assert.equal(older.icon(), 'speaker_muted')
  assert.equal(older.prefs.jevonsOutputMute, null, 'the old preference is cleared once kept')
  older.vm.call('act', 'voice.speaker')
  assert.equal((await start(older.prefs, older.device)).icon(), 'speaker')
}

// What the agent is told (🔇 is speaker false) is whether the reply will be spoken: a dictated
// send is answered aloud though the latch is off, a typed one is not. A turn dictated after a
// hold was lifted is answered aloud, though it steers the run the hold silenced.
{
  const caps = ['speech', 'speech_on_device', 'speak', 'audio_play']
  const h = await pad(caps, { jevonsVoiceSource: 'device' })
  const { vm, calls, answer, fire } = h
  vm.call('jevons')
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  h.vm.call('sheet')
  const sent = () => calls.request.filter((r) => r[0] === 'ROW').at(-1)[2]
  vm.call('act', 'chat.draft', 'Typed.')
  vm.call('act', 'chat.send')
  assert.equal(sent().speaker, false, 'typed with the speaker off: not spoken')
  vm.call('act', 'voice.talk')
  h.hear('Dictated.')
  h.tapSend()
  assert.equal(sent().text, 'Dictated.')
  assert.equal(sent().speaker, true, 'dictated with the speaker off: its reply is spoken')
  for (let i = 1; i <= 3; i++) {
    vm.call('act', 'chat.draft', 'Typed again ' + i)
    vm.call('act', 'chat.send')
    assert.equal(sent().speaker, i < 3, 'spoken conversation, typed reply ' + i)
  }

  for (const [on, connected] of [[false, true], [true, false]]) {
    vm.call('car', on, connected)
    vm.call('act', 'chat.draft', 'In the car ' + on)
    vm.call('act', 'chat.send')
    assert.equal(sent().speaker, true)
  }
  vm.call('act', 'voice.speaker.long_press')
  vm.call('act', 'voice.talk')
  h.hear('Muted words.')
  h.tapSend()
  assert.equal(sent().speaker, false, 'muted: not spoken')
}
{
  const caps = ['speech', 'speech_on_device', 'speak', 'audio_play']
  const h = await pad(caps, { jevonsVoiceSource: 'device' })
  const { vm, calls, answer, fire } = h
  vm.call('jevons')
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  h.vm.call('sheet')
  const read = (messages, running, position) => {
    fire(1)
    answer(calls.request.length - 1, true, { ...page(running, position, messages), active_run: running ? 'r1' : undefined }, 200)
  }
  read([{ id: 'i2', position: 2, from: 'agent', text: 'Working.', live: true, run: 'r1' }], true, 2)
  vm.call('act', 'voice.speaker.long_press')
  vm.call('act', 'voice.speaker.long_press')
  vm.call('act', 'voice.talk')
  h.hear('And the other thing?')
  h.tapSend()
  const row = calls.request.filter((r) => r[0] === 'ROW').at(-1)
  assert.equal(row[2].speaker, true)
  row[3](true, { message_id: 'm2', delivery: 'steered' }, 200)
  vm.call('landed')
  read([{ id: 'i2', position: 2, from: 'agent', text: 'Working.', run: 'r1' },
    { id: 'i3', position: 3, from: 'owner', text: 'And the other thing?', message_id: 'm2', run: 'r1' },
    { id: 'i4', position: 4, from: 'agent', text: 'Here it is.', run: 'r1' }], false, 4)
  assert.deepEqual(calls.speak.map((s) => s[0].text), ['Here it is.'])
}

// Every control answers a tap: it acts, or says why it cannot.
{
  const h = await pad(['speech'])
  h.vm.call('open')
  h.answer(0, true, page(false, 1, []), 200)
  assert.match(h.sheet(), /voice\.unavailable/)
  assert.doesNotMatch(h.sheet(), /"id":"voice\.unavailable"[^}]*"disabled":true/)
  h.vm.call('act', 'voice.unavailable')
  assert.equal(h.vm.call('toast'), 'Dictation needs the app update')
}

// A send that lands and whose copy is in the thread by the same read (the replica brought both,
// as on a pad that was not reading meanwhile) leaves no moment behind for its bubble to say it
// has been a while: the chat reads next at its idle backstop, not at the 45 s mark.
{
  const h = await pad(['speech', 'speak'])
  h.vm.call('open')
  h.answer(0, true, page(false, 1, []), 200)
  h.vm.call('act', 'voice.talk')
  h.hear('Anything new?')
  h.tapSend()
  const row = h.calls.request.at(-1)
  assert.deepEqual(row.slice(0, 2), ['ROW', 'owner_message'])
  const slow = h.vm.call('due')
  // (Its one moment is when its bubble would say it is not on the Mac yet: 5 s.)
  assert.ok(slow > 4 && slow <= 5, `a send on its way has its 5 s moment (${slow})`)
  // A read goes out while it is on its way; it lands before the read is answered, and the answer
  // brings the thread's copy of it, so that one pass sees both.
  h.clock.t += 1
  h.fire(1)
  const read = h.calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread'))
  row[3](true, { message_id: 'm2', delivery: 'started' }, 200) // the replica, not the VM
  h.answer(read, true, page(false, 3, [
    { id: 'i2', position: 2, from: 'owner', text: 'Anything new?', message_id: 'm2' },
    { id: 'i3', position: 3, from: 'agent', text: 'Nothing yet.' } ]), 200)
  assert.match(h.sheet(), /Nothing yet/)
  const due = h.vm.call('due')
  assert.ok(due == null || due > 45, `nothing is left due at the 45 s mark once the copy is in (${due})`)
}

// Replies that arrive while the pad is muted are not said then; when the
// owner gives the sound back (a tap or a hold), the newest of them is said,
// and every reply after it is said as usual (2026-12-18, the owner driving:
// "I haven't heard anything from you, even after I've re-enabled the speaker").
for (const restore of ['voice.speaker', 'voice.speaker.long_press']) {
  const caps = ['speech', 'speech_on_device', 'speak', 'audio_play']
  const { vm, calls, answer, fire, sheet } = await pad(caps, { jevonsVoiceSource: 'device' })
  vm.call('jevons')
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  const speaker = () => vm.call('sheet').speaker
  const read = (position, text) => {
    fire(1)
    answer(calls.request.length - 1, true, page(false, position, [{ id: 'i' + position, position, from: 'agent', text }]), 200)
  }
  vm.call('act', 'voice.speaker')
  assert.equal(speaker().icon, 'speaker_on')
  vm.call('act', 'voice.speaker.long_press')
  assert.equal(speaker().icon, 'speaker_muted')
  read(2, 'Missed first.')
  read(3, 'Missed last.')
  assert.equal(calls.speak.length, 0, 'nothing is said while muted')
  vm.call('act', restore)
  assert.equal(speaker().icon, 'speaker_on', restore + ' gives the sound back')
  read(3, 'Missed last.')
  assert.deepEqual(calls.speak.map(s => s[0].text), ['Missed last.'], restore + ': the newest missed reply is said, only it')
  vm.invoke(calls.speak[0][1], { finished: true })
  read(4, 'Next one.')
  assert.deepEqual(calls.speak.map(s => s[0].text), ['Missed last.', 'Next one.'], restore + ': the next reply is said')
  assert.match(JSON.stringify(calls.event), /sound restored/)
}

// A host that keeps recognition on the device but cannot speak: the owner talks, the reply is text.
{
  const { vm, calls, answer, fire, sheet, hear, tapSend, clock } = await pad(['speech', 'speech_on_device'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Hello.' }]), 200)
  assert.match(sheet(), /voice\.talk/)
  vm.call('act', 'voice.talk')
  hear('Any news?')
  tapSend()
  assert.equal(calls.request.at(-1)[2].text, 'Any news?')
  answer(calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)
  fire(0)
  answer(calls.request.length - 1, true, page(false, 3, [
    { id: 'i2', position: 2, from: 'owner', text: 'Any news?', message_id: 'm2' },
    { id: 'i3', position: 3, from: 'agent', text: 'None.' } ]), 200)
  assert.equal(calls.speak.length, 0)
  assert.match(sheet(), /None\./)
  assert.doesNotMatch(sheet(), /not spoken/, 'whether a reply was spoken is never shown')
  assert.match(JSON.stringify(calls.event), /reply not spoken: this device cannot speak/)
  vm.call('act', 'chat.close')
}

const { vm, calls, answer, fire, sheet, hear, tapSend, clock, rows } = await pad(['speech', 'speak'])
vm.call('open')
answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier answer.' }]), 200)
assert.match(sheet(), /voice\.talk/)
assert.equal(calls.speak.length, 0, 'what was already in the thread is not spoken')

// Tap, speak: on the device only, the words show in the draft as they come.
vm.call('act', 'voice.talk')
assert.equal(calls.listen[0][0].on_device, true)
assert.equal(calls.listen[0][0].require_on_device, true)
assert.ok(calls.listen[0][0].hints.includes('Jevons') && calls.listen[0][0].hints.includes('Spyder'), 'the recogniser is told the owner\'s own words')
// Never a topic's own words: they can carry a code or a key (the Overseer, 2026-12-14).
assert.ok(!calls.listen[0][0].hints.some(h => h.includes('a8Kd92LmQx71ZpT4')), JSON.stringify(calls.listen[0][0].hints))
assert.match(sheet(), /"voiceDots"/)
vm.call('speech', { text: 'what is', final: false })
assert.equal(vm.call('state').draft, 'what is')

// The recogniser ends its session at a short pause (Android): nothing is sent, listening starts
// again at once and the next words follow the first.
hear('What is')
assert.equal(calls.listen.length, 2)
assert.equal(calls.request.filter((r) => r[0] === 'POST').length, 0, 'a session ending is not the turn ending')
// It hears nothing for a while and gives up: listening starts again, the words stay.
vm.call('speech', { error: 'no speech was heard' })
fire(0.3)
assert.equal(calls.listen.length, 3)
assert.equal(vm.call('state').draft, 'What is')
vm.call('speech', { text: 'in progress', final: false })
assert.equal(vm.call('state').draft, 'What is in progress')
assert.match(sheet(), /🎙 Sends on pause · tap to cancel/)
assert.match(sheet(), /"label":"14 of 14 left"/)

// A recogniser that gives up with words it had not made final, and is started again: those words are
// all that will come of that listen, and the next listen's words follow them. They are never taken for a
// revision of them, however alike they begin (🎯T155, found by the random runs).
{
  const h = await pad(['speech', 'speech_on_device', 'speak'])
  h.vm.call('open')
  h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { text: 'The build is green', final: false })
  h.vm.call('speech', { error: 'no speech was heard' })
  h.fire(0.3)
  h.vm.call('speech', { text: 'The tests', final: false })
  assert.equal(h.vm.call('state').draft, 'The build is green The tests')
  h.vm.call('speech', { text: 'The tests pass', final: false })
  assert.equal(h.vm.call('state').draft, 'The build is green The tests pass')
  h.vm.call('act', 'chat.draft.tap')
}

// The module's own pause (3 s as installed) ends the turn: the host is told to stop, and its
// final words are sent as typed ones are.
for (let i = 0; i < 11; i++) fire(0.25)
assert.equal(calls.stop_listening.length, 0)
assert.match(sheet(), /"label":"2 of 14 left"/)
fire(0.25)
assert.equal(calls.stop_listening.length, 1)
vm.call('speech', { text: 'in progress?', final: true })
const sent = calls.request.at(-1)
assert.deepEqual(sent.slice(0, 2), ['ROW', 'owner_message'])
assert.equal(sent[2].text, 'What is in progress?')
assert.equal(vm.call('state').draft, '')
assert.equal(vm.call('marked'), 0, 'the owner is not shown how a message was entered')
answer(calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)

// The agent is working: what it has finished writing is said as it lands, while the run goes on
// (2026-12-23: only a run's last message was said, and an answer before a worker's report in the
// same run was dropped).
fire(0)
answer(calls.request.length - 1, true, page(true, 3, [
  { id: 'i2', position: 2, from: 'owner', text: 'What is in progress?', message_id: 'm2' },
  { id: 'i3', position: 3, from: 'agent', text: 'Checking the ledger.' } ]), 200)
assert.equal(calls.speak.length, 1)
assert.equal(calls.speak[0][0].text, 'Checking the ledger.')
vm.invoke(calls.speak[0][1], { finished: true })

// A new bundle arrives while the agent works: the reply is still spoken.
vm.call('restore', vm.call('save'))
fire(0)
answer(calls.request.length - 1, true, page(true, 3, []), 200)

// The turn is over: the first paragraph of the last reply is spoken, the whole reply is text.
fire(1)
answer(calls.request.length - 1, true, page(false, 4, [
  { id: 'i4', position: 4, from: 'agent', text: 'Two workers are **in progress**.\n\n## Voice\nDetail the owner reads.' } ]), 200)
assert.equal(calls.speak[1][0].text, 'Two workers are in progress.')
assert.match(sheet(), /Detail the owner reads/)
assert.match(sheet(), /Speaking/)
fire(1)
answer(calls.request.length - 1, true, page(false, 4, []), 200)
assert.equal(calls.speak.length, 2, 'a reply is spoken once')

// A tap on the microphone stops the voice at once and the owner has the turn.
const listens = calls.listen.length, hushes = calls.stop_speaking.length
vm.call('act', 'voice.talk')
assert.equal(calls.stop_speaking.length, hushes + 1)
assert.equal(calls.listen.length, listens + 1)
vm.invoke(calls.speak[1][1], { stopped: true })
assert.match(sheet(), /"voiceDots"/, 'the stopped speech answering late does not end the listening')

// A second tap sends; nothing heard sends nothing.
const before = calls.request.length
tapSend()
assert.equal(calls.request.length, before)
assert.doesNotMatch(sheet(), /"voiceDots"/)

// Typed words stay ahead of spoken ones in the same message.
vm.call('act', 'chat.draft', 'Re the brief:')
vm.call('act', 'voice.talk')
hear('shorten it')
const typedFirst = calls.request.length
tapSend()
// Words said into a draft that already holds something are an edit of it: the turn does not send it.
assert.equal(calls.request.length, typedFirst, 'words said into a draft were sent by the turn')
assert.equal(vm.call('state').draft, 'Re the brief: shorten it')
vm.call('act', 'chat.send')
assert.equal(calls.request.at(-1)[2].text, 'Re the brief: shorten it')

// A picture the owner attached by hand is part of the message like any other draft content: a
// dictated message on an empty box sends with it. Nothing refuses it or says "Not sent" (the owner
// attached it a moment before; 2026-12-22 19:17).
{
  const PICTURE = 'ab'.repeat(32)
  vm.call('stage', PICTURE)
  const before = calls.request.length
  vm.call('act', 'voice.talk')
  hear('What triggers this message?')
  tapSend()
  assert.equal(calls.request.length, before + 1, 'a dictated message with a picture attached was held')
  const sent = calls.request.at(-1)[2]
  assert.equal(sent.text, 'What triggers this message?')
  assert.doesNotMatch(sheet(), /Not sent|image is attached/)
  assert.equal(vm.call('state').draft, '', 'the sent words are gone from the draft')
  assert.ok(!(vm.call('state').attachments?.length > 0), 'the picture went with the message')
}

// A tap on the status line while listening cancels: the words stay in the draft, unsent.
vm.call('act', 'voice.talk')
hear('never mind')
const unsent = calls.request.length
vm.call('act', 'voice.quiet')
vm.call('speech', { text: '', final: true })
assert.equal(calls.request.length, unsent)
assert.equal(vm.call('state').draft, 'never mind')
assert.doesNotMatch(sheet(), /"voiceDots"/)
vm.call('act', 'chat.draft', '')

// A host that never answers the stop still ends the turn, but its last words are not known:
// nothing is sent and the words stay in the draft, with nothing said (review finding 5).
{
  vm.call('act', 'voice.talk')
  hear('are you there')
  const before = calls.request.length
  vm.call('act', 'voice.talk')
  for (let i = 0; i < 6; i++) fire(0.25)
  assert.equal(calls.request.length, before, 'an unanswered stop sends nothing')
  assert.equal(vm.call('listening'), false)
  assert.equal(vm.call('state').draft, 'are you there')
  assert.doesNotMatch(sheet(), /did not arrive/)
  vm.call('act', 'chat.draft', '')
}

// A recogniser failure no retry cures is said in words and keeps what was heard.
vm.call('act', 'voice.talk')
vm.call('speech', { text: 'half a', final: false })
vm.call('speech', { error: 'this device cannot recognise speech without the network' })
assert.match(sheet(), /no speech recognition of its own/)
assert.equal(vm.call('state').draft, 'half a')
vm.call('act', 'chat.draft', '')

// A refused microphone is said in plain words (nothing was heard, nothing is in the draft), and the line is a
// way to the app's settings. "Listening" is not claimed before the host says the microphone is open.
vm.call('act', 'voice.talk')
assert.equal(vm.call('listening'), true)
vm.call('speech', { error: 'denied' })
assert.equal(vm.call('listening'), false)
assert.match(sheet(), /Microphone access is off/)
vm.call('act', 'voice.quiet')
vm.call('act', 'chat.draft', '')
// The same refusal arriving after the turn was put away (the permission prompt took the foreground).
vm.call('speech', { error: 'denied' })
assert.match(sheet(), /Microphone access is off/)

// Typing in the draft while it listens gives the draft back to the owner: nothing is sent.
vm.call('act', 'voice.talk')
hear('dictated')
vm.call('act', 'chat.draft', 'dictated and typed')
const typedAt = calls.request.length
assert.equal(vm.call('listening'), false, 'the edit stops listening at once')
vm.call('speech', { text: '', final: true })
assert.equal(calls.request.length, typedAt)
assert.equal(vm.call('state').draft, 'dictated and typed')
vm.call('act', 'chat.draft', '')

// One rule: the owner reaching for the draft while it is dictated into hands the words over. A tap
// on the box stops the listening at once, cancels the pause, keeps every word heard so far (the
// interim ones too), and the message goes only when the owner sends it, still marked as dictated.
{
  const sends = () => calls.request.filter((r) => r[1] === 'owner_message')
  vm.call('act', 'voice.talk')
  vm.call('speech', { text: 'move the strip', final: false })
  vm.call('speech', { text: 'move the strip to the top', final: false })
  const stops = calls.stop_listening.length, nsent = sends().length, placed = calls.field.length
  vm.call('act', 'chat.draft.tap')
  assert.equal(calls.field.length, placed, 'the tap moves no caret: it is where the finger fell')
  assert.equal(calls.stop_listening.length, stops + 1, 'the tap stops listening at once')
  assert.equal(vm.call('listening'), false)
  assert.equal(vm.call('state').draft, 'move the strip to the top', 'pending interim words are in the box')
  // The caret is the field's: the tap put it where the finger fell, and nothing asks for it at the end (🎯T169).
  assert.doesNotMatch(sheet(), /caret_end/, 'no node option moves the caret')
  assert.doesNotMatch(sheet(), /"voiceDots"/)
  // The pause that was running never sends it, and late words from the host are dropped.
  for (let i = 0; i < 40; i++) { const t = calls.after.findLastIndex((x) => x && x[0] === 0.25); if (t === -1) break; fire(0.25) }
  vm.call('speech', { text: 'move the strip to the top now', final: true })
  assert.equal(sends().length, nsent)
  assert.equal(vm.call('state').draft, 'move the strip to the top')
  // Edited by hand, then sent by the owner: a dictated turn.
  vm.call('act', 'chat.draft', 'move the strip to the bottom')
  vm.call('act', 'chat.send')
  assert.equal(sends().length, nsent + 1)
  assert.equal(sends().at(-1)[2].text, 'move the strip to the bottom')
  assert.equal(sends().at(-1)[2].spoken, true, 'words that came from speech stay marked as dictated')
  answer(calls.request.length - 1, true, { message_id: 'mh', delivery: 'started' }, 200)
  // The hand-over is spent: the next typed message is not dictated.
  vm.call('act', 'chat.draft', 'something else entirely')
  vm.call('act', 'chat.send')
  assert.equal(sends().at(-1)[2].spoken, undefined)
  answer(calls.request.length - 1, true, { message_id: 'mt', delivery: 'started' }, 200)

  // A tap on the box with nothing heard yet just stops listening; what is typed is not dictated.
  vm.call('act', 'voice.talk')
  vm.call('act', 'chat.draft.tap')
  assert.equal(vm.call('listening'), false)
  vm.call('act', 'chat.draft', 'typed words')
  vm.call('act', 'chat.send')
  assert.equal(sends().at(-1)[2].spoken, undefined)
  answer(calls.request.length - 1, true, { message_id: 'mt2', delivery: 'started' }, 200)

  // A tap on the box when nothing is listening does nothing.
  const stopped = calls.stop_listening.length
  vm.call('act', 'chat.draft.tap')
  assert.equal(calls.stop_listening.length, stopped)

  // Typing into the draft is the same hand-over, and the turn stays dictated.
  vm.call('act', 'voice.talk')
  hear('dictated first')
  vm.call('act', 'chat.draft', 'dictated first then typed')
  assert.equal(vm.call('listening'), false)
  vm.call('act', 'chat.send')
  assert.equal(sends().at(-1)[2].text, 'dictated first then typed')
  assert.equal(sends().at(-1)[2].spoken, true)
  answer(calls.request.length - 1, true, { message_id: 'mt3', delivery: 'started' }, 200)

  // A turn cancelled on the status line leaves its words for the owner to send: still dictated.
  vm.call('act', 'voice.talk')
  hear('cancel but keep')
  vm.call('act', 'voice.quiet')
  vm.call('speech', { text: '', final: true })
  vm.call('act', 'chat.send')
  assert.equal(sends().at(-1)[2].text, 'cancel but keep')
  assert.equal(sends().at(-1)[2].spoken, true)
  answer(calls.request.length - 1, true, { message_id: 'mt4', delivery: 'started' }, 200)
}

// A message dictated in several turns is corrected against all of them (🎯T1487). The owner,
// 2026-12-19: four turns, one send, and the name misheard was not in the last. The words heard
// in every turn since the box was last empty are the evidence, whatever was typed between.
{
  const corrections = () => rows('SELECT heard, written, said, message FROM dictation_correction ORDER BY pk')
  const before = corrections().length
  vm.call('act', 'chat.draft', '')
  vm.call('act', 'voice.talk')
  hear('please ask Solo Mun about lunch')
  vm.call('act', 'chat.draft.tap')
  vm.call('speech', { text: '', final: true })
  vm.call('act', 'voice.talk')
  hear('and tell her the plan tomorrow')
  vm.call('act', 'chat.draft.tap')
  vm.call('speech', { text: '', final: true })
  assert.equal(vm.call('state').draft, 'please ask Solo Mun about lunch and tell her the plan tomorrow')
  vm.call('act', 'chat.draft', 'please ask Solomon about lunch and tell her the plan tomorrow')
  vm.call('act', 'chat.send')
  assert.deepEqual(corrections().slice(before), [{
    heard: 'please ask Solo Mun about lunch and tell her the plan tomorrow',
    written: 'please ask Solomon about lunch and tell her the plan tomorrow',
    said: 'please ask Solo Mun about lunch and tell her the plan tomorrow', message: '',
  }], 'the first turn is evidence too')
  answer(calls.request.length - 1, true, { message_id: 'mm1', delivery: 'started' }, 200)
  // The box was emptied by the send: the next message starts with nothing said.
  vm.call('act', 'voice.talk')
  hear('one more thing for Vellkeyora today')
  vm.call('act', 'chat.draft', 'one more thing for Velkiora today')
  vm.call('act', 'chat.send')
  assert.equal(corrections().at(-1).heard, 'one more thing for Vellkeyora today', 'nothing of the message before it')
  answer(calls.request.length - 1, true, { message_id: 'mm2', delivery: 'started' }, 200)
  // Typed alone: no evidence.
  const typed = corrections().length
  vm.call('act', 'chat.draft', 'typed by hand and never said')
  vm.call('act', 'chat.send')
  assert.equal(corrections().length, typed, 'typed words are not evidence')
  answer(calls.request.length - 1, true, { message_id: 'mm3', delivery: 'started' }, 200)
}

// 🎯T1519: only a hands-free turn nobody has spoken in yet asks the host to wait for a voice. A tap
// does not, and nor does hands-free once it has words: the pause is counted from them.
{
  const h = await pad(['speech', 'speech_on_device', 'speech_hosted', 'speech_confirmed', 'speak'],
    { jevonsVoiceRecognition: 'hosted' })
  h.vm.call('open')
  h.answer(0, true, page(false, 1, []), 200)
  h.sheet()
  h.capability('recognition', { available: true, name: 'Soniox' })
  const last = () => h.calls.listen.at(-1)[0]
  h.vm.call('act', 'voice.talk')
  assert.equal(last().hosted, true)
  assert.equal(last().wait, undefined, 'a tap streams from the first moment')
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { text: '', final: true })
  h.vm.call('act', 'voice.talk.long_press')
  assert.equal(h.vm.call('listening'), true)
  assert.equal(last().hosted, true)
  assert.equal(last().wait, true, 'hands-free waits for a voice')
  assert.match(h.sheet(), /"voiceDots"/, 'and says it is listening')
  const listens = h.calls.listen.length
  h.vm.call('speech', { text: 'Please keep', final: false, confirmed: true, engine: 'direct' })
  h.vm.call('speech', { text: 'Please keep', final: true, confirmed: true, engine: 'direct' })
  for (let i = 0; i < 4 && h.calls.listen.length === listens; i++) h.fire(0.25)
  assert.ok(h.calls.listen.length > listens, 'the turn goes on in a second listen')
  assert.equal(last().wait, undefined, 'which streams at once')
}

// A service restart is never visible in hands-free (the owner, 2026-12-22: "transcription was
// interrupted again due to the Mac being unavailable"). The host keeps the audio while the relay is
// dialled again (MendedLink, asked for with mend) and says so (mending): the pause is not counted
// while words cannot come back, so a dictation that spans the restart goes on and sends itself whole.
{
  const h = await pad(['speech', 'speech_on_device', 'speech_hosted', 'speech_confirmed', 'speak', 'audio_play', 'background_audio'],
    { jevonsVoiceRecognition: 'hosted' })
  h.vm.call('open')
  h.answer(0, true, page(false, 1, []), 200)
  h.sheet()
  h.capability('recognition', { available: true, name: 'Soniox' })
  h.vm.call('act', 'voice.talk.long_press')
  assert.equal(h.calls.listen.at(-1)[0].mend, true, 'a hosted listen asks the host to mend its relay')
  h.vm.call('lifecycle', 'inactive')
  h.vm.call('lifecycle', 'background')
  h.vm.call('speech', { started: true })
  const before = h.calls.request.length
  h.vm.call('speech', { text: 'Please check the build', final: false, confirmed: true })
  // The service restarts: the link to the Mac drops, and the relay with it.
  h.vm.call('restarting')
  h.vm.call('speech', { mending: true })
  const listens = h.calls.listen.length
  for (let i = 0; i < 40; i++) { h.clock.t += 0.25; h.fire(0.25) }
  for (let i = 0; i < 3; i++) h.fire(1)
  assert.equal(h.vm.call('listening'), true, 'ten seconds of mending neither paused nor stopped the listen')
  assert.equal(h.calls.listen.length, listens, 'and nothing listened again over it')
  assert.equal(h.calls.background_audio.at(-1)[0].live, true, 'the lock screen still says live')
  assert.doesNotMatch(h.sheet(), /paused|unreachable/i)
  assert.equal(h.calls.request.slice(before).filter(r => r[2] && r[2].text).length, 0)
  // Back: the new relay's words follow the old ones, and the pause is counted afresh from here.
  h.vm.call('reconnected')
  h.vm.call('speech', { mending: false })
  h.vm.call('speech', { text: 'Please check the build and the tests', final: false, confirmed: true })
  for (let i = 0; i < 12; i++) h.fire(0.25)
  h.vm.call('speech', { text: 'Please check the build and the tests', final: true, confirmed: true })
  const sent = h.calls.request.slice(before).filter(r => r[2] && r[2].text)
  assert.equal(sent.length, 1)
  assert.equal(sent[0][2].text, 'Please check the build and the tests')
  assert.equal(h.vm.call('hands_free_selected'), true)
}
// Locked, with nobody speaking: a link down for less than S.MAC_AWAY_AFTER seconds is a restart and
// hands-free goes on as it was; only one down for longer pauses it (the lock screen says paused), and
// it listens again by itself when the Mac is back.
{
  const h = await pad(['speech', 'speech_on_device', 'speech_hosted', 'speech_confirmed', 'speak', 'audio_play', 'background_audio'],
    { jevonsVoiceRecognition: 'hosted' })
  h.vm.call('open')
  h.answer(0, true, page(false, 1, []), 200)
  h.sheet()
  h.capability('recognition', { available: true, name: 'Soniox' })
  h.vm.call('act', 'voice.talk.long_press')
  h.vm.call('lifecycle', 'inactive')
  h.vm.call('lifecycle', 'background')
  h.vm.call('speech', { started: true })
  h.vm.call('restarting')
  for (let second = 0; second < 15; second++) { h.clock.t += 1; h.fire(1) }
  assert.equal(h.vm.call('listening'), true, 'a restart paused hands-free')
  assert.equal(h.calls.background_audio.at(-1)[0].live, true)
  assert.doesNotMatch(h.sheet(), /unreachable/i)
  for (let second = 0; second < 7; second++) { h.clock.t += 1; h.fire(1) }
  assert.equal(h.vm.call('listening'), false, 'an outage pauses it')
  assert.equal(h.calls.background_audio.at(-1)[0].live, false)
  h.vm.call('reconnected')
  h.fire(1)
  assert.equal(h.vm.call('listening'), true, 'and it listens again when the Mac is back')
}

// A bundle just loaded does not yet know whether the Mac's recogniser is there. Hands-free with the
// hosted one chosen (and no device stand-in) waits for the answer, paused once; it does not open
// a listen that fails on every beat (2026-12-22 22:24:10-14: "listening ended: voice is off:
// hosted recognition cannot be used" three times a second, "paused" flapping between reasons).
{
  const h = await pad(['speech', 'speech_on_device', 'speech_hosted', 'speech_confirmed', 'speak'],
    { jevonsVoiceRecognition: 'hosted' })
  h.vm.call('open')
  h.answer(0, true, page(false, 1, []), 200)
  h.sheet()
  h.capability('recognition', { available: true, name: 'Soniox' })
  h.vm.call('act', 'voice.talk.long_press')
  assert.equal(h.vm.call('listening'), true)
  // The app starts again (as at 22:24:10, after a send): a new module, its state restored, and
  // nothing yet heard from the Mac about recognition.
  h.vm.call('speech', { text: '', final: true, ended: true })
  const handover = h.vm.call('save')
  const g = await pad(['speech', 'speech_on_device', 'speech_hosted', 'speech_confirmed', 'speak'],
    { jevonsVoiceRecognition: 'hosted' })
  g.vm.call('restore', handover)
  g.vm.call('open')
  g.answer(0, true, page(false, 1, []), 200)
  g.sheet()
  // Every timer due, a second at a time, for four seconds.
  const beat = () => {
    g.clock.t += 1
    const due = g.calls.after.map((x, k) => [k, x]).filter(([, x]) => x && x[0] <= 1)
    for (const [k, x] of due) if (g.calls.after[k] === x) { g.calls.after[k] = null; g.vm.invoke(x[1]) }
  }
  for (let i = 0; i < 4; i++) beat()
  assert.doesNotMatch(JSON.stringify(g.calls.event), /voice is off/,
    'a listen was opened before the recogniser was known, and failed')
  assert.equal(g.vm.call('state').voice.sticky, true, 'hands-free is still on')
  g.capability('recognition', { available: true, name: 'Soniox' })
  for (let i = 0; i < 3; i++) beat()
  assert.equal(g.vm.call('listening'), true, 'hands-free listens once the recogniser is there')
}
// A fresh connection can take longer than the configured pause to return words.
for (const edge of ['level', 'final', 'relay', 'failed', 'empty']) {
  const h = await pad(['speech', 'speech_on_device', 'speech_hosted', 'speech_confirmed', 'speak'],
    { jevonsVoiceRecognition: 'hosted' })
  h.vm.call('open')
  h.answer(0, true, page(false, 1, []), 200)
  h.sheet()
  h.capability('recognition', { available: true, name: 'Soniox' })
  h.vm.call('act', 'voice.talk')
  const words = (text, final = false) => h.vm.call('speech', { text, final, confirmed: true, engine: 'direct' })
  const ticks = n => { for (let i = 0; i < n; i++) h.fire(0.25) }
  words('Please keep')
  ticks(11)
  if (edge === 'level') {
    // Sound is no word (the owner's cough reset the pause, 2026-12-23): the pause runs out on its own
    // however loud the room got...
    for (const level of [0.05, 0.05, 0.3, 0.4]) h.vm.call('level', { level })
    ticks(1)
    assert.equal(h.vm.call('state').turn.phase, 'stopping', 'a sound with no word does not extend the pause')
    // ...and if it was the owner speaking again, the words the stop flushes carry the turn on.
    words('Please keep talking', true)
    assert.equal(h.vm.call('state').turn.phase, 'listening', 'speech resumed before the words arrived')
    assert.equal(h.vm.call('state').draft, 'Please keep talking')
  } else {
    ticks(1)
    words('Please keep talking', true)
    ticks(16)
    assert.equal(h.vm.call('state').turn.phase, 'listening', 'second stream needs time for its first words')
    if (edge === 'empty') {
      ticks(8)
      words('', true)
      // Silence, and the provider said so: the owner had finished, and it goes (2026-12-25).
      assert.doesNotMatch(h.sheet(), /missing/)
      assert.equal(h.calls.request.filter(r => r[1] === 'owner_message').at(-1)[2].text, 'Please keep talking')
      assert.equal(h.vm.call('state').draft, '')
      continue
    }
    words('to me')
    ticks(12)
    if (edge === 'failed') {
      h.vm.call('speech', { error: 'hosted: The recording could not be transcribed.' })
      // The host has done all it can: it is not sent, and nothing is said of it.
      assert.doesNotMatch(h.sheet(), /missing/)
      assert.equal(h.calls.request.filter(r => r[1] === 'owner_message').length, 0)
      assert.equal(h.vm.call('state').draft, 'Please keep talking to me')
      continue
    }
    if (edge === 'relay') ticks(25)
    words('to me', true)
    assert.equal(h.calls.request.filter(r => r[1] === 'owner_message').at(-1)[2].text, 'Please keep talking to me')
  }
}

// Hands-free is a device fact (step 6): a cold process (an app restart or an update) takes it up
// from the device database, and the installer's own callback adds nothing. A reload keeps the
// selection. Background and another recorder both fence an automatic open.
{
  const first = await pad(['speech', 'speak', 'audio_play'])
  first.vm.call('open')
  first.answer(0, true, page(false, 1, []), 200)
  first.vm.call('act', 'voice.talk.long_press')
  assert.equal(first.vm.call('listening'), true)
  const h = await pad(['speech', 'speak', 'audio_play'], {}, { device: first.device })
  const { vm, calls } = h
  vm.call('open')
  const read = () => h.answer(calls.request.findLastIndex(r => r[1].startsWith('/v1/thread')), true, page(false, 1, []), 200)
  read()
  h.sheet()
  assert.equal(vm.call('hands_free_selected'), true, 'the new process took hands-free from the device')
  vm.call('on_hands_free_update')
  h.fire(1)
  read()
  assert.equal(vm.call('listening'), true)
  vm.call('lifecycle', 'background')
  vm.call('restore', vm.call('save'))
  assert.equal(vm.call('hands_free_selected'), true)
  assert.equal(vm.call('listening'), false)
  vm.call('lifecycle', 'active')
  read()
  assert.equal(vm.call('listening'), true)
  vm.call('on_phrase', { other_recording: true })
  assert.equal(vm.call('listening'), false)
  assert.match(h.sheet(), /Hands-free paused.*another app/)
  // (Worked out, not stored: no cue, and nothing to clear. Only the owner's draft is held.)
  vm.call('on_phrase', { other_recording: false })
  h.fire(1)
  read()
  assert.equal(vm.call('listening'), true)
}

// Restarts are state (step 6): the held draft is a device fact too. A process that starts over an
// edited draft is still held, not listening, until the owner taps the microphone; one that starts
// with hands-free off stays off.
{
  const first = await pad(['speech', 'speak'])
  first.vm.call('open')
  first.answer(0, true, page(false, 1, []), 200)
  first.vm.call('act', 'voice.talk.long_press')
  first.vm.call('act', 'chat.draft', 'Mine.')
  assert.equal(first.vm.call('listening'), false)
  const again = await pad(['speech', 'speak'], {}, { device: first.device })
  again.vm.call('open')
  again.answer(0, true, page(false, 1, []), 200)
  again.sheet()
  for (let i = 0; i < 3; i++) { again.clock.t += 1; again.fire(1) }
  assert.equal(again.vm.call('hands_free_selected'), true, 'hands-free came back on')
  assert.equal(again.vm.call('listening'), false, 'the draft is still held after the restart')
  assert.match(again.sheet(), /Hands-free paused.*draft is yours/)
  again.vm.call('act', 'voice.talk')
  assert.equal(again.vm.call('listening'), true, 'the owner clears it')
  again.vm.call('act', 'voice.talk.long_press') // off
  const third = await pad(['speech', 'speak'], {}, { device: first.device })
  third.vm.call('open')
  third.answer(0, true, page(false, 1, []), 200)
  third.sheet()
  assert.equal(third.vm.call('hands_free_selected'), false, 'off stays off across a restart')
}

// In hands-free a touch on the box is not an edit (2026-12-22: listens ended at 20:58, 21:00 and
// 21:03 on touches, "the system thinking I was editing"). Listening goes on. The caret in the draft
// with the keyboard up for three seconds is editing: the listen ends, and the draft is held until the
// owner clears it (the toggle, a tap on the microphone, a send or an empty draft).
// A host that says the keyboard is down has focus alone count for nothing.
for (const keyboard of [undefined, true, false]) {
  const h = await pad(['speech', 'speak'], {}, keyboard === undefined ? {} : { screen: () => ({ width: 400, height: 800, keyboard: { visible: keyboard, height: keyboard ? 300 : 0 } }) })
  h.vm.call('open')
  h.answer(0, true, page(false, 1, []), 200)
  h.vm.call('act', 'voice.talk.long_press')
  h.vm.call('act', 'chat.draft.tap')
  assert.equal(h.vm.call('listening'), true, 'a touch on the box ended the listen')
  assert.doesNotMatch(h.sheet(), /Hands-free paused/)
  h.vm.call('act', 'chat.draft.focus')
  h.fire(0.25)
  h.clock.t += 2
  h.fire(0.25)
  assert.equal(h.vm.call('listening'), true, 'two seconds of focus is not yet editing')
  h.clock.t += 1.5
  h.fire(0.25)
  if (keyboard === false) {
    assert.equal(h.vm.call('listening'), true, 'focus with the keyboard down is not editing')
    continue
  }
  assert.equal(h.vm.call('listening'), false, 'the keyboard held up is editing')
  assert.match(h.sheet(), /Hands-free paused.*draft is yours/)
  assert.match(h.sheet(), /mic_sticky_paused/, 'paused has a look of its own')
  // The draft is held until the owner says otherwise: a blur is not that; a tap on the microphone is.
  h.vm.call('act', 'chat.draft.blur')
  h.fire(1)
  assert.equal(h.vm.call('listening'), false, 'only the owner clears the held draft')
  h.vm.call('act', 'voice.talk')
  assert.equal(h.vm.call('listening'), true)
  assert.match(h.sheet(), /mic_sticky_on/)
  h.vm.call('act', 'voice.talk.long_press')
  assert.equal(h.vm.call('state').voice.sticky, false)
}
// An edit pauses hands-free once, when it happens; the owner's turn-on wins and holds until a new
// edit or focus (2026-12-22 21:44: after an edit every attempt to listen jumped straight back to
// "hands-free paused, editing the draft", the caret still in the box with the keyboard up). The
// edited words stay, and what is said next goes after them and sends with them.
for (const how of ['toggle', 'tap']) {
  const h = await pad(['speech', 'speak'], {}, { screen: () => ({ width: 400, height: 800, keyboard: { visible: true, height: 300 } }) })
  // Each beat: whatever of the tick and the one-second beat is waiting.
  const beats = (n) => { for (let i = 0; i < n; i++) { h.clock.t += 0.25; for (const d of [0.25, 1]) if (h.calls.after.some((x) => x && x[0] === d)) h.fire(d) } }
  h.vm.call('open')
  h.answer(0, true, page(false, 1, []), 200)
  h.vm.call('act', 'voice.talk.long_press')
  assert.equal(h.vm.call('listening'), true)
  h.vm.call('act', 'chat.draft.focus')
  h.vm.call('act', 'chat.draft', 'Edited by hand.')
  beats(20)
  assert.equal(h.vm.call('listening'), false, 'the edit paused hands-free')
  assert.match(h.sheet(), /Hands-free paused/)
  if (how === 'toggle') {
    h.vm.call('act', 'voice.talk.long_press')
    assert.equal(h.vm.call('state').voice.sticky, false)
    h.vm.call('act', 'voice.talk.long_press')
  } else {
    h.vm.call('act', 'voice.talk')
  }
  assert.equal(h.vm.call('state').voice.sticky, true)
  beats(24)
  assert.equal(h.vm.call('listening'), true, `${how}: turned on after an edit, hands-free stayed on`)
  assert.doesNotMatch(h.sheet(), /Hands-free paused/)
  h.hear('and then this')
  assert.equal(h.vm.call('state').draft, 'Edited by hand. and then this', 'the dictation goes after the edited words')
  // A new focus is a new claim: held with the keyboard up, it pauses again.
  h.vm.call('act', 'chat.draft.blur')
  h.vm.call('act', 'chat.draft.focus')
  beats(20)
  assert.equal(h.vm.call('listening'), false, 'a new focus held is editing again')
}
// One stored pause: the owner's typing and the beat finding words in the draft are the same pause,
// logged once, however they take turns (21:13:35-40 and 21:49 on 2026-12-22: "the owner typed in the
// draft" and "words are waiting in the draft" alternated once a second).
{
  const h = await pad(['speech', 'speak'])
  h.vm.call('open')
  h.answer(0, true, page(false, 1, []), 200)
  h.vm.call('act', 'voice.talk.long_press')
  assert.equal(h.vm.call('listening'), true)
  for (let i = 0; i < 6; i++) {
    h.vm.call('act', 'chat.draft', 'Typed ' + i)
    h.clock.t += 1
    h.fire(1)
  }
  const pauses = h.calls.event.filter((e) => /hands-free paused/.test(JSON.stringify(e)))
  assert.equal(pauses.length, 1, `one pause, not one per beat: ${JSON.stringify(pauses)}`)
  assert.equal(h.vm.call('listening'), false)
  // Emptying the draft is the owner clearing it: hands-free listens again.
  h.vm.call('act', 'chat.draft', '')
  h.clock.t += 1
  h.fire(1)
  h.answer(h.calls.request.findLastIndex(r => r[1].startsWith('/v1/thread')), true, page(false, 1, []), 200)
  assert.equal(h.vm.call('listening'), true, 'an empty draft holds nothing')
}
// Between turns too: a touch on the box holds nothing, and focus held holds the draft until the owner
// taps the microphone (a blur is not the owner clearing it).
for (const focused of [false, true]) {
  const h = await pad(['speech', 'speak'])
  h.vm.call('open')
  h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  h.vm.call('act', 'voice.talk.long_press')
  h.hear('a question')
  for (let i = 0; i < 12; i++) h.fire(0.25)
  h.vm.call('speech', { text: '', final: true })
  h.answer(h.calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)
  h.fire(0)
  h.answer(h.calls.request.length - 1, true, page(false, 3, [
    { id: 'i2', position: 2, from: 'owner', text: 'a question', message_id: 'm2' },
    { id: 'i3', position: 3, from: 'agent', text: 'An answer.' } ]), 200)
  h.vm.call('act', 'chat.draft.tap')
  if (focused) h.vm.call('act', 'chat.draft.focus')
  h.fire(1)
  h.clock.t += 60 // the reply ends long after the tap
  const listens = h.calls.listen.length
  h.vm.invoke(h.calls.speak.at(-1)[1], { finished: true })
  for (let i = 0; i < 20; i++) { if (h.calls.after.findLastIndex((x) => x && x[0] === 0.7) === -1) break; h.fire(0.7) }
  if (focused) {
    assert.equal(h.calls.listen.length, listens, 'the caret is in the draft: the microphone stays shut')
    assert.match(h.sheet(), /Hands-free paused.*draft is yours/)
    h.vm.call('act', 'chat.draft.blur')
    h.fire(1)
    assert.equal(h.vm.call('listening'), false, 'a blur does not clear the held draft')
    h.vm.call('act', 'voice.talk')
    assert.equal(h.vm.call('listening'), true, 'a tap on the microphone does')
  } else {
    assert.equal(h.calls.listen.length, listens + 1, 'a touch with no focus held hands-free')
    assert.doesNotMatch(h.sheet(), /Hands-free paused.*draft is yours/)
  }
}

// A picture on the draft does not stop hands-free from listening: voice sends what the draft holds,
// as the Send button does, and the picture is on the screen as a tile.
{
  const h = await pad(['speech', 'speak'])
  h.vm.call('open')
  h.answer(0, true, page(false, 1, []), 200)
  h.vm.call('stage', 'cd'.repeat(32))
  h.vm.call('act', 'voice.talk.long_press')
  assert.equal(h.vm.call('listening'), true, 'hands-free with a picture attached did not listen')
  assert.doesNotMatch(h.sheet(), /Hands-free paused/)
}
// The ring says what is so. Paused, nothing listens and nothing will until the owner acts: that is
// not the three dots, which promise the microphone comes back by itself (2026-12-22: "the dot dot
// dots don't seem to go away").
{
  const h = await pad(['speech', 'speak'])
  h.vm.call('open')
  h.answer(0, true, page(false, 1, []), 200)
  h.vm.call('act', 'voice.talk.long_press')
  assert.match(h.sheet(), /mic_sticky_on/)
  h.vm.call('act', 'chat.draft.focus')
  h.fire(0.25)
  h.clock.t += 4
  h.fire(0.25)
  assert.match(h.sheet(), /Hands-free paused.*draft is yours/)
  assert.match(h.sheet(), /mic_sticky_paused/, 'paused has a look of its own')
  assert.doesNotMatch(h.sheet(), /mic_sticky_busy|mic_sticky_on/)
  h.vm.call('act', 'chat.draft.blur')
  h.vm.call('act', 'voice.talk')
  assert.equal(h.vm.call('listening'), true)
  assert.match(h.sheet(), /mic_sticky_on/)
  assert.doesNotMatch(h.sheet(), /mic_sticky_paused/)
}
// On a host that says when its microphone is open, the ring shows listening from that moment and
// not before, and that is the moment the listening tone sounds: the screen and the sound are told
// by one event and cannot disagree.
{
  const h = await pad(['speech', 'speak', 'audio_play', 'background_audio', 'speech_started'], { jevonsVoiceSource: 'device' })
  h.vm.call('open')
  h.answer(0, true, page(false, 1, []), 200)
  h.sheet()
  h.vm.call('act', 'voice.talk.long_press')
  assert.equal(h.vm.call('listening'), true)
  assert.match(h.sheet(), /mic_sticky_busy/, 'asked for, not yet open')
  assert.equal(listenTones(h.calls), 0)
  h.vm.call('speech', { started: true })
  assert.match(h.sheet(), /mic_sticky_on/, 'open: it says listening')
  assert.equal(listenTones(h.calls), 1, 'and the tone says so at the same moment')
}
// Typing in the draft keeps the words and pauses hands-free. (A touch alone does not: the words go
// on, and send themselves after the pause as ever.)
{
  const h = await pad(['speech', 'speech_on_device', 'speak'])
  h.vm.call('open')
  h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Hello.' }]), 200)
  h.vm.call('act', 'voice.talk.long_press')
  assert.equal(h.vm.call('listening'), true)
  h.hear('hands free words')
  h.vm.call('act', 'chat.draft.tap')
  assert.equal(h.vm.call('listening'), true, 'a touch is not an edit')
  h.vm.call('act', 'chat.draft', 'hands free words!')
  assert.equal(h.vm.call('listening'), false)
  assert.equal(h.vm.call('state').voice.sticky, true)
  assert.equal(h.vm.call('state').draft, 'hands free words!')
  // Long past the pause: nothing is sent and the microphone stays shut until the owner starts it.
  const listens = h.calls.listen.length
  const posts = () => h.calls.request.filter((r) => r[1] === 'owner_message').length
  const before = posts()
  const drain = (sec, n) => { for (let i = 0; i < n; i++) { if (h.calls.after.findLastIndex((x) => x && x[0] === sec) === -1) break; h.fire(sec) } }
  drain(0.25, 80)
  drain(0.7, 5)
  h.vm.call('speech', { text: 'hands free words and more', final: true })
  assert.equal(posts(), before, 'nothing is sent after the edit')
  assert.equal(h.calls.listen.length, listens, 'listening does not start again by itself')
  assert.equal(h.vm.call('listening'), false)
  h.vm.call('speech', { error: 'hosted: What you said last could not be transcribed, so it is not in the draft. Say it again.' })
  assert.match(h.sheet(), /What you said last could not be transcribed, so it is not in the draft\. Say it again\./)
  assert.doesNotMatch(h.sheet(), /hosted:/)
}

// A tap while the turn is already ending ("Sending…": the pause ran out, the host's final words
// are awaited) still cancels it: nothing goes, the words stay.
{
  const h = await pad(['speech', 'speech_on_device', 'speak'])
  h.vm.call('open')
  h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Hello.' }]), 200)
  const posts = () => h.calls.request.filter((r) => r[1] === 'owner_message').length
  const before = posts()
  h.vm.call('act', 'voice.talk')
  h.hear('almost gone')
  for (let i = 0; i < 12; i++) h.fire(0.25)
  assert.match(h.sheet(), /Sending/)
  h.vm.call('act', 'chat.draft.tap')
  h.vm.call('speech', { text: 'almost gone', final: true })
  for (let i = 0; i < 40; i++) { if (h.calls.after.findLastIndex((x) => x && x[0] === 0.25) === -1) break; h.fire(0.25) }
  assert.equal(posts(), before)
  assert.equal(h.vm.call('listening'), false)
  assert.equal(h.vm.call('state').draft, 'almost gone')
}

// Hands-free between turns: the caret put in the box while the reply is being said, or while the
// microphone is shut for a moment, pauses hands-free until blur.
{
  const h = await pad(['speech', 'speak'])
  h.vm.call('open')
  h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  h.vm.call('act', 'voice.talk.long_press')
  h.hear('a question')
  for (let i = 0; i < 12; i++) h.fire(0.25)
  h.vm.call('speech', { text: '', final: true })
  h.answer(h.calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)
  h.fire(0)
  h.answer(h.calls.request.length - 1, true, page(false, 3, [
    { id: 'i2', position: 2, from: 'owner', text: 'a question', message_id: 'm2' },
    { id: 'i3', position: 3, from: 'agent', text: 'An answer.' } ]), 200)
  assert.equal(h.calls.speak.at(-1)[0].text, 'An answer.')
  const listens = h.calls.listen.length
  h.vm.call('act', 'chat.draft.tap')
  h.vm.call('act', 'chat.draft.focus')
  h.fire(1)
  h.clock.t += 4
  assert.equal(h.vm.call('state').voice.sticky, true)
  h.vm.invoke(h.calls.speak.at(-1)[1], { finished: true })
  for (let i = 0; i < 20; i++) { if (h.calls.after.findLastIndex((x) => x && x[0] === 0.7) === -1) break; h.fire(0.7) }
  assert.equal(h.calls.listen.length, listens, 'the microphone stays shut')
  assert.match(h.sheet(), /Hands-free paused/)
}

// The pause is the owner's choice: "only when I tap" never sends by itself.
vm.call('act', 'voice.settings')
assert.match(sheet(), /Only when I tap/)
vm.call('act', 'voice.pause.0')
vm.call('act', 'voice.talk')
hear('take your time')
for (let i = 0; i < 40; i++) fire(0.25)
assert.match(sheet(), /"voiceDots"/)
tapSend()
assert.equal(calls.request.at(-1)[2].text, 'take your time')
vm.call('act', 'voice.pause.3')

// Closing the chat while listening lets the microphone go.
vm.call('act', 'voice.talk')
const stops = calls.stop_listening.length
vm.call('act', 'chat.close')
assert.equal(calls.stop_listening.length, stops + 1)

// A reply that opens with code is said by the device's own voice as the one sentence for code.
{
  const { vm, calls, answer, fire, sheet, hear, tapSend, clock } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('act', 'voice.talk')
  hear('show me the command')
  tapSend()
  answer(calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)
  fire(0)
  answer(calls.request.length - 1, true, page(false, 3, [
    { id: 'i2', position: 2, from: 'owner', text: 'show me the command', message_id: 'm2' },
    { id: 'i3', position: 3, from: 'agent', text: '```sh\nmake gate\n```\n\nThat runs the checks.' } ]), 200)
  assert.deepEqual(calls.speak.map((c) => c[0].text), [COMMANDS_ON_SCREEN], 'the code is not read out, nor what follows it')
  vm.invoke(calls.speak[0][1], { finished: true })
  assert.doesNotMatch(sheet(), /Speaking/)
  assert.doesNotMatch(sheet(), /not spoken/, 'whether a reply was spoken is never shown')
}

// A reply owed aloud that holds no paragraph (a list, a heading) is said too, in the reply's own
// turn: once, for a spoken turn or with the speaker on, and for nothing else.
{
  const scene = async (caps = ['speech', 'speak']) => {
    const h = await pad(caps)
    h.vm.call('open')
    h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
    h.sheet()
    let at = 1
    const messages = []
    h.poll = (more = []) => {
      messages.push(...more)
      h.fire(1)
      h.answer(h.calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, at, messages), 200)
      h.sheet()
    }
    h.turn = (text, reply, spoken = true) => {
      if (spoken) { h.vm.call('act', 'voice.talk'); h.hear(text); h.tapSend() }
      else { h.vm.call('act', 'chat.draft', text); h.vm.call('act', 'chat.send') }
      h.answer(h.calls.request.length - 1, true, { message_id: 'm' + (at + 1), delivery: 'started' }, 200)
      at += 2
      const owner = { id: 'i' + (at - 1), position: at - 1, from: 'owner', text, message_id: 'm' + (at - 1), run: 'r' + at }
      h.poll([owner, { id: 'i' + at, position: at, from: 'agent', text: reply, run: 'r' + at }])
      return 'i' + at
    }
    h.amend = (id, text) => {
      const m = messages.find((x) => x.id === id)
      Object.assign(m, { original: m.text, text, edited: true })
      h.poll()
    }
    h.said = () => h.calls.speak.map((c) => c[0].text)
    h.end = (how = { finished: true }) => h.vm.invoke(h.calls.speak.at(-1)[1], how)
    h.verdict = (id) => h.rows('SELECT state FROM reply_voice WHERE message_id = ?', [id])[0]?.state
    return h
  }
  // A spoken turn: a list, said item by item, and again in its new words when amended.
  {
    const h = await scene()
    const id = h.turn('what is left', '- one\n- two')
    assert.deepEqual(h.said(), ['one. two'])
    assert.match(h.sheet(), /Speaking/)
    h.end()
    assert.equal(h.verdict(id), 'spoken')
    for (let i = 0; i < 5; i++) h.poll()
    assert.deepEqual(h.said(), ['one. two'], 'said once')
    h.amend(id, '- one\n- three')
    assert.deepEqual(h.said(), ['one. two', 'one. three'], 'and again in its new words')
    h.end()
    h.poll()
    assert.equal(h.said().length, 2)
    // A dot is never spoken.
    h.turn('nothing', '·')
    h.poll()
    assert.equal(h.said().length, 2, 'silent for a dot')
    h.vm.close()
  }
  // Nor is what answers a typed turn, with the speaker off and nothing said aloud before it.
  {
    const h = await scene()
    const id = h.turn('a typed one', '- three', false)
    h.poll()
    assert.deepEqual([h.said().length, h.calls.words.length, h.verdict(id)], [0, 0, 'skipped'])
    h.vm.close()
  }
  // The owner tapped the speaker off (it had been on) and later speaks a turn, outside hands-free:
  // the tap stopped what was owed when they made it, and a message sent afterwards is answered
  // aloud as any dictated one is (the reply-queue journey's dictated switch).
  {
    const h = await scene()
    h.vm.call('act', 'voice.speaker')
    h.vm.call('act', 'voice.speaker')
    assert.match(h.sheet(), /"Speak to me/, 'the speaker is off')
    const id = h.turn('what is left', '- one\n- two')
    assert.deepEqual(h.said(), ['one. two'], 'the turn dictated after the tap is answered aloud')
    assert.equal(h.rows('SELECT speaker FROM owner_message WHERE text = ?', ['what is left'])[0].speaker, 1)
    h.end()
    assert.equal(h.verdict(id), 'spoken')
    h.vm.close()
  }
  // In hands-free the tap stands: the speaker stays off until it is tapped again.
  {
    const h = await scene()
    h.vm.call('act', 'voice.talk.long_press')
    h.vm.call('act', 'voice.speaker')
    const id = h.turn('what is left', '- one\n- two')
    assert.deepEqual([h.said().length, h.verdict(id)], [0, 'skipped'], 'hands-free with the speaker tapped off is not answered aloud')
    h.vm.close()
  }
  // Typed, with the speaker on.
  {
    const h = await scene()
    h.vm.call('act', 'voice.speaker')
    h.turn('a typed one', '# Three', false)
    assert.deepEqual(h.said(), ['Three'])
    h.end()
    h.vm.close()
  }
  // The voice fails: tried once more after a wait, as any reply is, then given up.
  {
    const h = await scene()
    const id = h.turn('what is left', '- one')
    h.end({ error: 'no voice' })
    for (let i = 0; i < 40; i++) {
      h.clock.t += 1
      h.poll()
      if (h.said().length === 2 && h.verdict(id) === undefined) h.end({ error: 'no voice' })
    }
    assert.deepEqual(h.said(), ['one', 'one'])
    assert.equal(h.verdict(id), 'skipped')
    h.vm.close()
  }
  // The service is not reached at all: nothing is said, and it is asked twice, not for ever.
  {
    const h = await scene()
    h.daemonWords.text = null
    const id = h.turn('what is left', '- one')
    for (let i = 0; i < 40; i++) { h.clock.t += 1; h.poll() }
    assert.deepEqual([h.said().length, h.calls.words.length, h.verdict(id)], [0, 2, 'skipped'])
    h.vm.close()
  }
  // Never over an alert, nor over the microphone; and the microphone hearing it sends nothing.
  {
    const h = await scene(['speech', 'speak', 'audio_play'])
    h.vm.call('alert')
    h.fire(0)
    assert.equal(h.calls.play_audio.at(-1)[0].filename, 'alert.wav')
    h.vm.call('act', 'voice.speaker')
    // The hosted voice, which is told the reply by name.
    const asked = () => h.calls.request.filter((r) => r[1] === '/v1/speech')
    const id = h.turn('a typed one', '- three things are left over', false)
    assert.equal(asked().length, 0, 'the alert is sounding')
    h.vm.invoke(h.calls.play_audio.at(-1)[1], { finished: true })
    h.clock.t += 0.6
    h.fire(0.2)
    assert.deepEqual(asked().map((r) => r[2]), [{ thread: 'thread-jevons', message: id }], 'said after it')
    h.vm.invoke(asked()[0][3], true, { data: 'YWJj' }, 200)
    assert.equal(h.calls.play_audio.at(-1)[0].filename, 'reply.mp3')
    h.vm.invoke(h.calls.play_audio.at(-1)[1], { finished: true })
    assert.equal(h.verdict(id), 'spoken')
    h.vm.call('act', 'voice.talk')
    h.poll([{ id: 'i98', position: 98, from: 'owner', text: 'x', message_id: 'm98' }, { id: 'i99', position: 99, from: 'agent', text: '- four' }])
    assert.deepEqual([asked().length, h.said().length], [1, 0], 'the microphone is open')
    h.hear('three things are left over')
    const sends = () => h.calls.request.filter((r) => r[1] === 'owner_message').length
    const before = sends()
    h.tapSend()
    assert.equal(sends(), before, 'its own words, heard by the microphone, are not a turn')
    h.vm.close()
  }
}

// The agent's private "·" to a worker is never spoken and never stands in for the real reply.
{
  const { vm, calls, answer, fire, sheet, hear, tapSend, clock } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('act', 'voice.talk')
  hear('what is running')
  tapSend()
  answer(calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)
  fire(0)
  answer(calls.request.length - 1, true, page(false, 5, [
    { id: 'i2', position: 2, from: 'owner', text: 'what is running', message_id: 'm2' },
    { id: 'i3', position: 3, from: 'agent', text: 'Two workers.' },
    { id: 'i4', position: 4, from: 'other', text: 'Worker report.' },
    { id: 'i5', position: 5, from: 'agent', text: '·' } ]), 200)
  assert.equal(calls.speak.length, 1)
  assert.equal(calls.speak[0][0].text, 'Two workers.')
  vm.invoke(calls.speak[0][1], { finished: true })
  // With every reply spoken, a later "·" alone is still silence.
  vm.call('act', 'voice.speaker')
  const spoke = calls.speak.length
  fire(1)
  answer(calls.request.length - 1, true, page(false, 7, [
    { id: 'i6', position: 6, from: 'other', text: 'Another report.' },
    { id: 'i7', position: 7, from: 'agent', text: '·' } ]), 200)
  assert.equal(calls.speak.length, spoke)
}

// A typed turn's reply is not spoken, and the status line says why; set to "Always" it is.
{
  const { vm, calls, answer, fire, sheet, clock } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet() // the sheet is drawn, as it is on a pad, before anything is sent
  const typed = (text, at) => {
    vm.call('act', 'chat.draft', text)
    vm.call('act', 'chat.send')
    answer(calls.request.length - 1, true, { message_id: 'm' + at, delivery: 'started' }, 200)
    fire(0)
    answer(calls.request.length - 1, true, page(false, at + 1, [
      { id: 'i' + at, position: at, from: 'owner', text, message_id: 'm' + at },
      { id: 'i' + (at + 1), position: at + 1, from: 'agent', text: 'Answer to ' + text } ]), 200)
  }
  typed('one', 2)
  assert.equal(calls.speak.length, 0)
  assert.doesNotMatch(sheet(), /Not spoken/)
  assert.match(JSON.stringify(calls.event.at(-1)), /reply not spoken: not asked for aloud/)
  // The speaker, turned on by a tap, stays on: replies to typed turns are spoken, and so is
  // what the agent says unprompted; a tap turns it off and stops the voice at once.
  assert.match(sheet(), /"speaker"/)
  vm.call('act', 'voice.speaker')
  assert.equal(calls.speak.length, 0, 'turning it on says nothing by itself')
  assert.match(sheet(), /speaker_on/)
  typed('two', 4)
  assert.equal(calls.speak.at(-1)[0].text, 'Answer to two')
  assert.equal(vm.call('marked'), 0)
  // Replies arrive while the first is being said: the first finishes, then each is said in
  // order; none is dropped (2026-12-23).
  fire(1)
  answer(calls.request.length - 1, true, page(false, 9, [
    { id: 'i6', position: 6, from: 'other', text: 'Worker report.' },
    { id: 'i7', position: 7, from: 'agent', text: 'In between.' },
    { id: 'i8', position: 8, from: 'other', text: 'Another report.' },
    { id: 'i9', position: 9, from: 'agent', text: 'The newest.' } ]), 200)
  const during = calls.speak.length
  assert.equal(calls.speak.at(-1)[0].text, 'Answer to two', 'the one being said is not cut off')
  vm.invoke(calls.speak.at(-1)[1], { finished: true })
  assert.equal(calls.speak.length, during + 1)
  assert.equal(calls.speak.at(-1)[0].text, 'In between.')
  vm.invoke(calls.speak.at(-1)[1], { finished: true })
  assert.equal(calls.speak.length, during + 2)
  assert.equal(calls.speak.at(-1)[0].text, 'The newest.')
  // A tap turns it off and stops the voice; it is back to following the microphone.
  const stops = calls.stop_speaking.length
  vm.call('act', 'voice.speaker')
  assert.ok(calls.stop_speaking.length > stops)
  assert.doesNotMatch(sheet(), /speaker_on|speaker_live/)
  const quiet = calls.speak.length
  typed('three', 10)
  assert.equal(calls.speak.length, quiet)
  // The manual latch stays on when the app goes behind.
  vm.call('act', 'voice.speaker')
  vm.call('lifecycle', 'background')
  vm.call('lifecycle', 'active')
  assert.match(sheet(), /speaker_on/)
}

// The speaker follows the microphone: lit for the reply to a spoken turn, off again after it.
{
  const { vm, calls, answer, fire, sheet, hear, tapSend, clock } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  assert.doesNotMatch(sheet(), /speaker_live|speaker_on/)
  vm.call('act', 'voice.talk')
  hear('a spoken turn')
  tapSend()
  assert.match(sheet(), /speaker_live/)
  answer(calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)
  fire(0)
  answer(calls.request.length - 1, true, page(false, 3, [
    { id: 'i2', position: 2, from: 'owner', text: 'a spoken turn', message_id: 'm2' },
    { id: 'i3', position: 3, from: 'agent', text: 'Its answer.' } ]), 200)
  assert.equal(calls.speak.at(-1)[0].text, 'Its answer.')
  assert.match(sheet(), /speaker_live/)
  vm.invoke(calls.speak.at(-1)[1], { finished: true })
  assert.match(sheet(), /speaker_live/, 'the conversation is still spoken')
  // A tap while it is lit for a reply still to come: that reply is not spoken.
  vm.call('act', 'voice.talk')
  hear('another spoken turn')
  tapSend()
  answer(calls.request.length - 1, true, { message_id: 'm4', delivery: 'started' }, 200)
  vm.call('act', 'voice.speaker')
  const spoke = calls.speak.length
  fire(0)
  answer(calls.request.length - 1, true, page(false, 5, [
    { id: 'i4', position: 4, from: 'owner', text: 'another spoken turn', message_id: 'm4' },
    { id: 'i5', position: 5, from: 'agent', text: 'Not said.' } ]), 200)
  assert.equal(calls.speak.length, spoke)
}

// Every finished reply after a spoken turn is said, oldest first: one the agent gave a worker's
// report in another run as well as the answer (rule 3 of docs/design/voice-simplification.md;
// before it, only the turn's own run was said). The answer, in a run still going, waits for it.
{
  const { vm, calls, answer, fire, sheet, hear, tapSend, clock } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('act', 'voice.talk')
  hear('how is the build')
  tapSend()
  answer(calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)
  fire(0)
  // A worker's report was answered first, in another run that has finished; the owner's turn is
  // in a run still going.
  answer(calls.request.length - 1, true, { ...page(true, 4, [
    { id: 'i2', position: 2, from: 'owner', text: 'how is the build', message_id: 'm2', run: 'r2' },
    { id: 'i3', position: 3, from: 'other', text: 'Worker report.', run: 'r1' },
    { id: 'i4', position: 4, from: 'agent', text: 'Noted, worker.', run: 'r1' } ]), active_run: 'r2' }, 200)
  fire(1)
  answer(calls.request.length - 1, true, { ...page(true, 4, []), active_run: 'r2' }, 200)
  assert.deepEqual(calls.speak.map((c) => c[0].text), ['Noted, worker.'], 'a finished reply after the turn is said')
  vm.invoke(calls.speak.at(-1)[1], { finished: true })
  fire(1)
  answer(calls.request.length - 1, true, { ...page(true, 5, [
    { id: 'i5', position: 5, from: 'agent', text: 'The build is green.', run: 'r2' } ]), active_run: 'r3' }, 200)
  fire(1)
  answer(calls.request.length - 1, true, { ...page(true, 5, []), active_run: 'r3' }, 200)
  assert.equal(calls.speak.at(-1)[0].text, 'The build is green.')
}

// Hands-free has the speaker on, steadily, for as long as it lasts; a tap turns speech off and
// leaves the microphone in hands-free; started afresh, it speaks again.
{
  const { vm, calls, answer, fire, sheet, hear, clock } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('act', 'voice.talk.long_press')
  assert.match(sheet(), /speaker_on/)
  // Something unprompted arrives while the microphone waits in silence: it closes, the message
  // is said, and it reopens.
  const read = (at, text) => { fire(1); answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, at, [{ id: 'i' + at, position: at, from: 'agent', text }]), 200) }
  const closed = calls.stop_listening.length
  // The microphone has only just opened: the owner may be about to speak, so it waits.
  read(2, 'A worker finished.')
  assert.equal(calls.speak.length, 0, 'not in the instant the microphone opened')
  for (let i = 0; i < 8; i++) fire(0.25)
  fire(1)
  answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, 2, []), 200)
  // Nothing is sent, so the microphone is shut at once, its tail dropped, before the voice starts.
  assert.deepEqual(calls.stop_listening.at(-1), [{ now: true }], 'shut at once, not drained')
  assert.equal(calls.speak.at(-1)[0].text, 'A worker finished.')
  assert.ok(calls.stop_listening.length > closed)
  assert.equal(vm.call('listening'), false)
  vm.invoke(calls.speak.at(-1)[1], { finished: true })
  clock.t += 1
  fire(0.7)
  assert.equal(vm.call('listening'), true)
  // A tap on the speaker: speech off, hands-free stays, the ring stays.
  vm.call('act', 'voice.speaker')
  assert.doesNotMatch(sheet(), /speaker_on|speaker_live/)
  assert.match(sheet(), /mic_sticky/)
  const spoke = calls.speak.length
  for (let i = 0; i < 8; i++) fire(0.25)
  read(3, 'Another worker finished.')
  assert.equal(calls.speak.length, spoke)
  // Tapped again: on by hand, and it stays on after hands-free ends.
  vm.call('act', 'voice.speaker')
  assert.match(sheet(), /speaker_on/)
  vm.call('act', 'voice.talk.long_press')
  vm.call('speech', { text: '', final: true })
  assert.doesNotMatch(sheet(), /mic_sticky/)
  assert.match(sheet(), /speaker_on/)
  // Explicit speaker mute survives a fresh hands-free session.
  vm.call('act', 'voice.speaker')
  assert.doesNotMatch(sheet(), /speaker_on/)
  vm.call('act', 'voice.talk.long_press')
  assert.doesNotMatch(sheet(), /speaker_on/)
  vm.call('act', 'voice.talk.long_press')
  vm.call('speech', { text: '', final: true })
  assert.doesNotMatch(sheet(), /speaker_on/)
}
// A recogniser that begins again after a pause, with only the new words and no final for the
// old (the iPad's): the earlier words are kept, in the draft and in the turn sent.
{
  const { vm, calls, answer, sheet, clock } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('act', 'voice.talk')
  vm.call('speech', { text: 'The premium voices sound much', final: false })
  vm.call('speech', { text: 'The premium voices sound much better to me', final: false })
  vm.call('speech', { text: 'Is there', final: false })
  assert.equal(vm.call('state').draft, 'The premium voices sound much better to me Is there')
  vm.call('speech', { text: 'Is there somewhere I can go to trial them', final: false })
  vm.call('act', 'voice.talk')
  vm.call('speech', { text: 'Is there somewhere I can go to trial them', final: true })
  assert.equal(calls.request.at(-1)[2].text, 'The premium voices sound much better to me Is there somewhere I can go to trial them')
  const kept = calls.event.filter((e) => /began a new passage/.test(JSON.stringify(e)))
  assert.equal(kept.length, 1)
  assert.doesNotMatch(JSON.stringify(kept), /premium|trial/, 'the log carries lengths, never the words')
  answer(calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)

  // A revision keeps its beginning and replaces: nothing is doubled.
  vm.call('act', 'voice.talk')
  vm.call('speech', { text: 'recognise speech', final: false })
  vm.call('speech', { text: 'recognize speech', final: false })
  vm.call('speech', { text: 'Recognize speech on a beach', final: false })
  assert.equal(vm.call('state').draft, 'Recognize speech on a beach')
  // A final that comes back empty does not take the words already heard with it.
  vm.call('act', 'voice.talk')
  vm.call('speech', { text: '', final: true })
  assert.equal(calls.request.at(-1)[2].text, 'Recognize speech on a beach')
}

// Hands-free: a long press on the microphone, and the conversation needs no further taps.
{
  const { vm, calls, answer, fire, sheet, hear, clock } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('act', 'voice.talk.long_press')
  assert.equal(calls.listen.length, 1)
  assert.match(sheet(), /mic_sticky/)
  hear('first question')
  for (let i = 0; i < 12; i++) fire(0.25)
  vm.call('speech', { text: '', final: true })
  assert.equal(calls.request.at(-1)[2].text, 'first question')
  answer(calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)
  fire(0)
  answer(calls.request.length - 1, true, page(false, 3, [
    { id: 'i2', position: 2, from: 'owner', text: 'first question', message_id: 'm2' },
    { id: 'i3', position: 3, from: 'agent', text: 'First answer.' } ]), 200)
  assert.equal(calls.speak.at(-1)[0].text, 'First answer.')
  const whileSpeaking = calls.listen.length
  fire(1)
  answer(calls.request.length - 1, true, page(false, 3, []), 200)
  assert.equal(calls.listen.length, whileSpeaking, 'it does not listen while it speaks')
  vm.invoke(calls.speak.at(-1)[1], { finished: true })
  fire(0.7)
  assert.equal(calls.listen.length, whileSpeaking + 1, 'the microphone opens again by itself')

  // Nobody speaks for a long while: it goes on listening. There is no standby.
  const quietAt = calls.request.filter((r) => r[0] === 'POST').length, stopsAt = calls.stop_listening.length
  for (let i = 0; i < 480; i++) fire(0.25)
  assert.equal(calls.stop_listening.length, stopsAt)
  assert.equal(vm.call('listening'), true)
  assert.match(sheet(), /mic_sticky_on/)

  // The recogniser gives up on the silence, again and again: it is started again each time.
  for (let i = 0; i < 60; i++) {
    clock.t += 8
    vm.call('speech', { error: 'no speech was heard' })
    fire(0.3)
  }
  assert.equal(vm.call('listening'), true)
  assert.doesNotMatch(sheet(), /Didn't catch|recognition/)

  // A cough is no word, whatever the recogniser wrote for it (2026-12-23): it never reaches the draft,
  // starts no pause, sends nothing, and the microphone stays open (the quiet limit runs on regardless).
  for (const cough of ['Um.', '[cough]', '<coughing>', 'Ahem.', '...', '(clears throat)', '*coughs*', 'Hm, ha']) {
    hear(cough)
    for (let i = 0; i < 12; i++) fire(0.25)
    assert.equal(vm.call('state').draft, '', 'a cough written as ' + cough + ' is not in the draft')
    assert.equal(vm.call('state').turn.phase, 'listening', cough + ' does not end the turn')
  }
  assert.equal(calls.request.filter((r) => r[0] === 'POST').length, quietAt)
  assert.equal(calls.stop_listening.length, stopsAt)
  assert.equal(vm.call('listening'), true)

  const partial = (text) => vm.call('speech', { text, final: false })
  // A cough beside words is clipped from them, and never starts the pause again: three seconds after the
  // last real word the turn is sent, however much was coughed since.
  partial('second question')
  for (let i = 0; i < 8; i++) fire(0.25)
  partial('second question [cough]')
  assert.equal(vm.call('state').draft, 'second question')
  partial('second question Ahem, um')
  for (let i = 0; i < 2; i++) fire(0.25)
  partial('second question Ahem.')
  assert.equal(vm.call('state').draft, 'second question')
  for (let i = 0; i < 2; i++) fire(0.25)
  vm.call('speech', { text: '', final: true })
  assert.equal(calls.request.at(-1)[2].text, 'second question')

  // While the turn is with the agent the ring shows it is busy, never a dark microphone.
  answer(calls.request.length - 1, true, { message_id: 'm4', delivery: 'started' }, 200)
  assert.match(sheet(), /mic_sticky_busy/)
  assert.equal(vm.call('listening'), false)
  fire(0)
  answer(calls.request.length - 1, true, page(false, 5, [
    { id: 'i4', position: 4, from: 'owner', text: 'second question', message_id: 'm4' },
    { id: 'i5', position: 5, from: 'agent', text: 'A long second answer.' } ]), 200)
  const interrupted = calls.listen.length, spokeStops = calls.stop_speaking.length
  vm.call('act', 'voice.quiet')
  assert.ok(calls.stop_speaking.length > spokeStops)
  assert.equal(calls.listen.length, interrupted + 1)

  // The app leaves the foreground: the microphone closes and hands-free pauses.
  vm.call('lifecycle', 'background')
  vm.call('speech', { text: '', final: true })
  assert.equal(vm.call('state').voice.sticky, true)
  assert.equal(vm.call('listening'), false)
}

// Two pads in a room: this one hears the other speaking the agent's reply. That is not sent, but
// it may be the owner answering in the reply's words, so it stays in the draft, with a note
// (review finding 2): never erased.
{
  const { vm, calls, answer, fire, sheet, hear, tapSend, clock } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 2, [
    { id: 'i1', position: 1, from: 'agent', text: 'Earlier.' },
    { id: 'i2', position: 2, from: 'agent', text: 'The flicker has stopped on the Fold, and **two workers** are still running.\n\n- detail' } ]), 200)
  sheet()
  const sends = () => calls.request.filter((r) => r[1] === 'owner_message').length
  vm.call('act', 'voice.talk')
  hear('the flicker has stopped on the fold and to workers are still running')
  tapSend()
  assert.equal(sends(), 0, 'misheard in places, it is still the reply')
  assert.equal(vm.call('state').draft, 'the flicker has stopped on the fold and to workers are still running', 'kept, not erased')
  assert.match(sheet(), /sounded like the reply being read out/)
  assert.ok(calls.event.some((e) => /agent's own reply being spoken \(kept in the draft\), not sent/.test(JSON.stringify(e))))
  vm.call('act', 'chat.draft', '')
  // Part of it, straight out of the reply.
  vm.call('act', 'voice.talk')
  hear('two workers are still running')
  tapSend()
  assert.equal(sends(), 0)
  assert.equal(vm.call('state').draft, 'two workers are still running')
  vm.call('act', 'chat.draft', '')
  // The owner talking about the same thing in their own words goes.
  vm.call('act', 'voice.talk')
  hear('which two workers and when will they finish')
  tapSend()
  assert.equal(sends(), 1)
  answer(calls.request.length - 1, true, { message_id: 'm3', delivery: 'started' }, 200)
  // A short answer is never taken for an echo.
  vm.call('act', 'voice.talk')
  hear('still running')
  tapSend()
  assert.equal(sends(), 2)
}

// Hands-free: a reply that arrives while the owner is mid-sentence waits for their turn, however
// long they go on, and is said once their turn is sent (the owner, 2026-12-17: queue replies up
// rather than drop them). It landed after they began composing, so the turn they send does not
// overtake it (the refinement of rule 3 of docs/design/voice-simplification.md). Until 2026-12-17
// one that waited more than 30 s was dropped.
{
  const { vm, calls, answer, fire, sheet, hear, clock, rows } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('act', 'voice.talk.long_press')
  vm.call('speech', { text: 'I am in the middle of', final: false })
  fire(1)
  answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, 2, [{ id: 'i2', position: 2, from: 'agent', text: 'Unasked news.' }]), 200)
  assert.equal(calls.speak.length, 0, 'never over an open microphone')
  clock.t += 31
  vm.call('speech', { text: 'I am in the middle of a long thought', final: false })
  for (let i = 0; i < 12; i++) fire(0.25)
  vm.call('speech', { text: 'I am in the middle of a long thought', final: true })
  assert.equal(calls.request.at(-1)[2].text, 'I am in the middle of a long thought')
  assert.equal(calls.speak.length, 1, 'said once the owner has finished, not dropped')
  assert.equal(calls.speak[0][0].text, 'Unasked news.')
  vm.invoke(calls.speak[0][1], { finished: true })
  assert.deepEqual(rows("SELECT message_id, state FROM reply_voice WHERE message_id = 'i2'"), [{ message_id: 'i2', state: 'spoken' }])
}

// Replies that arrive while one is being said wait their turn and are said oldest first, each
// by its own id: none is dropped because a newer one came (2026-12-17: the Fold, with hands-free
// and the speaker on, said only the newest of the replies that came during one). Whether each was
// said is a row of this device's reply_voice, not a position held in memory.
{
  const { vm, calls, answer, fire, sheet, rows } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.speaker')
  const read = (msgs, running = false, active = undefined) => {
    fire(1)
    answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true,
      { ...page(running, msgs.at(-1).position, msgs), active_run: active }, 200)
  }
  read([{ id: 'a', position: 2, from: 'agent', text: 'First answer.', run: 'r1' }])
  assert.equal(calls.speak.length, 1)
  assert.equal(calls.speak[0][0].text, 'First answer.')
  // Two more land while it is said, one of them a run that ends with the private acknowledgement.
  read([{ id: 'b', position: 3, from: 'agent', text: 'Second answer.', run: 'r2' }, { id: 'b2', position: 4, from: 'agent', text: '·', run: 'r2' }])
  read([{ id: 'c', position: 5, from: 'agent', text: 'Third answer.', run: 'r3' }])
  assert.equal(calls.speak.length, 1, 'one voice at a time')
  assert.match(sheet(), /2 more/, 'the owner can see that more is coming')
  vm.invoke(calls.speak[0][1], { finished: true })
  assert.equal(calls.speak.length, 2)
  assert.equal(calls.speak[1][0].text, 'Second answer.', 'the oldest waiting reply is next, not the newest')
  vm.invoke(calls.speak[1][1], { finished: true })
  assert.equal(calls.speak.length, 3)
  assert.equal(calls.speak[2][0].text, 'Third answer.')
  vm.invoke(calls.speak[2][1], { finished: true })
  assert.deepEqual(rows('SELECT message_id, state FROM reply_voice ORDER BY message_id'),
    [{ message_id: 'a', state: 'spoken' }, { message_id: 'b', state: 'spoken' }, { message_id: 'c', state: 'spoken' }])
  fire(1)
  answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, 5, []), 200)
  assert.equal(calls.speak.length, 3, 'each reply is said once')
  // Every message of a run is said, each as it lands, in order, whether or not the run goes on
  // (2026-12-23: a story followed in the same run by a worker's report was dropped, because only a
  // run's last message was said).
  read([{ id: 'd1', position: 6, from: 'agent', text: 'Here is the story.', run: 'r4' }, { id: 'd2', position: 7, from: 'agent', text: 'Fourth answer.', run: 'r4' }], true, 'r4')
  assert.equal(calls.speak.length, 4, 'a finished message is said while its run goes on')
  assert.equal(calls.speak[3][0].text, 'Here is the story.')
  read([{ id: 'd2', position: 7, from: 'agent', text: 'Fourth answer.', run: 'r4' }])
  assert.equal(calls.speak.length, 4, 'the next waits for the one being said')
  vm.invoke(calls.speak[3][1], { finished: true })
  assert.equal(calls.speak.length, 5)
  assert.equal(calls.speak[4][0].text, 'Fourth answer.')
}

// The app leaving the foreground cuts a reply off without the owner stopping it: it stays owed and
// is said when the app is back. A reply the owner talks over is let go.
{
  const { vm, calls, answer, fire, sheet, rows } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.speaker')
  fire(1)
  answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, 2, [{ id: 'away', position: 2, from: 'agent', text: 'Said twice.', run: 'r1' }]), 200)
  assert.equal(calls.speak.length, 1)
  vm.call('lifecycle', 'inactive')
  vm.invoke(calls.speak[0][1], { stopped: true })
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'away'")[0]?.state, undefined)
  vm.call('lifecycle', 'active')
  fire(1)
  answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, 2, []), 200)
  assert.equal(calls.speak.length, 2, 'said when the app is back')
  assert.equal(calls.speak[1][0].text, 'Said twice.')
  // The owner taps the microphone over it: it is skipped visibly.
  vm.call('act', 'voice.talk')
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'away'")[0].state, 'skipped')
}

// A reply owed aloud outlives the app: one that was being said when the app went away is said
// when it is back, from the device's own facts.
{
  const first = await pad(['speech', 'speak'])
  first.vm.call('open')
  first.answer(0, true, page(false, 1, []), 200)
  first.sheet()
  first.vm.call('act', 'voice.speaker')
  first.fire(1)
  const msgs = [{ id: 'kept', position: 2, from: 'agent', text: 'Owed aloud.', run: 'r1' }]
  first.answer(first.calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, 2, msgs), 200)
  assert.equal(first.calls.speak.length, 1)
  // The app is killed mid-sentence: no callback ever comes.
  const again = await pad(['speech', 'speak'], {}, { device: first.device })
  again.vm.call('open')
  again.answer(0, true, page(false, 2, msgs), 200)
  again.sheet()
  again.fire(1)
  again.answer(again.calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, 2, []), 200)
  assert.equal(again.calls.speak.length, 1, 'said again after the restart')
  assert.equal(again.calls.speak[0][0].text, 'Owed aloud.')
  // Said to its end, by a start that never saw its place in the page: the verdict is kept.
  again.vm.invoke(again.calls.speak[0][1], { finished: true })
  assert.equal(again.rows("SELECT state FROM reply_voice WHERE message_id = 'kept'")[0].state, 'spoken')
}

// A reply stops being owed only by the owner's own act or with a visible reason on its row
// (review of 33828c042, 2026-12-17). What the system does to it leaves it due.
const lastRead = (calls) => calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread'))

// The host reports the voice stopped under it (iOS's audio interruption, a call) while the app stays in front:
// the reply stays due and is said again once the voice is free, after a short wait.
{
  const { vm, calls, answer, fire, sheet, clock, rows } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.speaker')
  fire(1)
  answer(lastRead(calls), true, page(false, 2, [{ id: 'cut', position: 2, from: 'agent', text: 'Cut off by a call.', run: 'r1' }]), 200)
  assert.equal(calls.speak.length, 1)
  vm.invoke(calls.speak[0][1], { stopped: true })
  const [row] = rows("SELECT state, why FROM reply_voice WHERE message_id = 'cut'")
  assert.equal(row, undefined, 'a stop the owner did not make leaves the reply owed: no end is written')
  assert.ok(calls.event.some((e) => /interrupted/.test(JSON.stringify(e))))
  fire(1)
  answer(lastRead(calls), true, page(false, 2, []), 200)
  assert.equal(calls.speak.length, 1, 'not straight back into the call')
  // Nothing new arrives: the next read, which tries it again, is armed for the end of the wait
  // (5 s), not the idle backstop (30 s).
  const armed = calls.after[vm.call('readTimer') - 1]
  assert.ok(armed && armed[0] <= 5, `the next read comes when the wait ends, not ${armed && armed[0]} s later`)
  clock.t += 6
  fire(1)
  answer(lastRead(calls), true, page(false, 2, []), 200)
  assert.equal(calls.speak.length, 2, 'said again once the wait is over')
  assert.equal(calls.speak[1][0].text, 'Cut off by a call.')
  vm.invoke(calls.speak[1][1], { finished: true })
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'cut'")[0].state, 'spoken')
}

// Interrupted as often as it is begun, it is given up, with its reason: never read from its
// start for ever (2026-12-19 review).
{
  const { vm, calls, answer, fire, sheet, clock, rows } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.speaker')
  fire(1)
  answer(lastRead(calls), true, page(false, 2, [{ id: 'again', position: 2, from: 'agent', text: 'Cut off every time.', run: 'r1' }]), 200)
  for (let n = 0; n < 6; n++) {
    if (calls.speak.length === n + 1) vm.invoke(calls.speak[n][1], { stopped: true })
    clock.t += 90
    fire(1)
    answer(lastRead(calls), true, page(false, 2, []), 200)
  }
  assert.equal(calls.speak.length, 2, 'begun twice and no more')
  const [row] = rows("SELECT state, why FROM reply_voice WHERE message_id = 'again'")
  assert.equal(row.state, 'skipped')
  assert.match(row.why, /interrupted/)
}

// A new bundle takes over mid-reply: the system's doing, so the reply stays due and is said
// again by the new bundle.
{
  const { vm, calls, answer, fire, sheet, rows } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.speaker')
  fire(1)
  answer(lastRead(calls), true, page(false, 2, [{ id: 'swap', position: 2, from: 'agent', text: 'Across a swap.', run: 'r1' }]), 200)
  assert.equal(calls.speak.length, 1)
  vm.call('restore', vm.call('save'))
  vm.invoke(calls.speak[0][1], { stopped: true })
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'swap'")[0]?.state, undefined, 'a swap is not the owner stopping it')
  fire(1)
  answer(lastRead(calls), true, page(false, 2, []), 200)
  assert.equal(calls.speak.length, 2, 'the new bundle says it')
  assert.equal(calls.speak[1][0].text, 'Across a swap.')
}

// The conversation changes mid-reply: not the owner stopping it, so it stays due for its own
// conversation (said there, or given up visibly, when that conversation is shown again).
{
  const { vm, calls, answer, fire, sheet, rows } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.speaker')
  fire(1)
  answer(lastRead(calls), true, page(false, 2, [{ id: 'moved', position: 2, from: 'agent', text: 'Before the move.', run: 'r1' }]), 200)
  assert.equal(calls.speak.length, 1)
  vm.call('abandon')
  vm.call('rebind', 'thread-other')
  vm.invoke(calls.speak[0][1], { stopped: true })
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'moved'")[0]?.state, undefined)
}

// What is owed is per conversation and outlives the app (review of round 2, cv 5236, 5239): the
// boundary and the owner's choice are this device's facts for each thread, and a reply is never
// judged against the page of a conversation it is not in.
const NOT_ASKED = 'not asked for aloud'
const OVERTAKEN = 'the owner sent a message after it'
const pageOf = (thread, running, next, messages) => ({ ...page(running, next, messages), thread_id: thread, title: thread })

// The model owns the transcript and the owner's choices. SQLite and the
// pad's speech/status outputs are observations of the implementation.
async function speakerScenario({ runs = true } = {}) {
  const makeThread = (id) => ({
    id, speaker: false, awaiting: new Map(), pending: [], last: 'history',
    messages: [{ id: id + '-old', position: 1, from: 'agent', text: 'An old answer.' }],
  })
  const threads = [makeThread('thread-jevons'), makeThread('thread-y')]
  let current = 0, visible = true, h, device, read, schema, resumeCase
  const replies = new Map()
  const unexpected = []
  const overlaps = new Set()
  let speechIndex = 0
  const exercised = new Set()
  const observedReasons = new Set()
  const shownChoices = new Set()
  const row = (sql, args) => device.prepare(sql).get(...args)
  const currentThread = () => threads[current]
  const pageNow = () => {
    const t = currentThread()
    return { ...pageOf(t.id, t.pending.length > 0, t.messages.length, t.messages), active_run: runs ? t.pending[0]?.run : undefined }
  }
  const respond = () => {
    read = lastRead(h.calls)
    h.answer(read, true, pageNow(), 200)
    h.sheet()
  }
  const load = async (failSchema = false) => {
    h = await pad(['speech', 'speak', ...(failSchema ? ['device_schema_async'] : [])], {}, { device })
    device = h.device
    speechIndex = 0
    if (failSchema) {
      schema = []
      h.hooks.schema = (statements, done) => { schema.push({ statements, done }); return null }
      h.fire(0)
      h.vm.invoke(schema[0].done, false, 'storage is temporarily unavailable')
    }
    visible = true
    h.vm.call('open')
    respond()
  }
  await load()
  const finish = () => {
    while (speechIndex < h.calls.speak.length) {
      const [speech, done] = h.calls.speak[speechIndex++]
      const outcome = [...replies.values()].find((r) => r.text === speech.text ||
        (speech.text === COMMANDS_ON_SCREEN && r.code && r.owed && r.read && !r.reason && !r.finished))
      if (!outcome?.owed || outcome.finished || outcome.reason) unexpected.push('unexpected speech: ' + speech.text)
      if (outcome) outcome.finished = true
      h.vm.invoke(done, { finished: true })
    }
  }
  const poll = (delay = 1) => {
    h.fire(delay)
    assert.notEqual(lastRead(h.calls), read)
    respond()
    if (visible && !schema) {
      const t = currentThread()
      for (const reply of replies.values()) {
        if (reply.thread === t.id) reply.read = true
      }
      for (const [id, turn] of t.awaiting) {
        if (turn.answer) t.awaiting.delete(id)
      }
      finish()
      const status = h.sheet()
      // Nothing on screen says whether a reply was spoken (speech_notice.mjs).
      for (const words of [...shownWords(h.vm.call('sheet')), String(h.vm.call('toast') ?? '')]) {
        if (SPEECH_NOTICE.test(words)) unexpected.push('a notice about speech was shown: ' + words)
      }
      for (const reply of replies.values()) {
        if (reply.thread === t.id && reply.reason && status.includes(reply.reason)) observedReasons.add(reply.id)
        // The owner's own choice is not news (2026-12-18: "I don't need a
        // note telling me replies were not spoken while in mute").
        if (reply.thread === t.id && reply.chosen && /the owner turned off reply audio|the owner stopped it|muted\b/.test(status.replace(/speaker_muted|muted[^"]*restore sound/g, ''))) shownChoices.add(reply.id)
      }
    }
  }
  const send = (spoken) => {
    const before = h.calls.request.length
    const t = currentThread()
    const id = t.id + '-' + (t.messages.length + 1)
    if (spoken) {
      h.vm.call('act', 'voice.talk')
      h.hear('Dictated ' + id)
      h.tapSend()
    } else {
      h.vm.call('act', 'chat.draft', 'Typed ' + id)
      h.vm.call('act', 'chat.send')
    }
    const sent = h.calls.request.findLastIndex((r) => r[1] === 'owner_message')
    assert.ok(sent >= before, 'a new owner message was written')
    assert.equal(!!h.calls.request[sent][2].spoken, spoken)
    const key = h.calls.request[sent][2].key
    const message_id = 'x:thread-send:jevons-pad-d-' + key
    h.answer(sent, true, { message_id, delivery: 'started' }, 200)
    if (spoken) t.typed = 0
    else if (t.typed != null) t.typed++
    if (!spoken) for (const turn of t.awaiting.values()) turn.typed = true
    // A tap on the speaker holds what is owed and what is typed (hands-free is no part of this
    // model); a turn spoken afterwards is a fresh ask, and lifts the tap's hold with it.
    const audible = spoken || (!t.muted && (t.speaker || t.typed < 3))
    if (spoken) t.muted = false
    assert.equal(h.calls.request[sent][2].speaker, audible, JSON.stringify([id, spoken, t.muted, t.typed, t.speaker, h.calls.request[sent][2].speaker]))
    if (spoken || audible) {
      for (const turn of t.awaiting.values()) {
        if (turn.switched) turn.variants.add('switch between dictates')
        if (turn.typed) turn.variants.add('interleaved typing')
        turn.overlap = true
      }
      t.awaiting.set(id, { key, spoken, cancelled: !audible, variants: new Set() })
    }
    // Rule 3: what is owed aloud follows the owner's latest message.
    t.latest = { asked: audible, cancelled: false, answered: false }
    // A reply not yet said is older than this message now: it is given up.
    for (const reply of replies.values()) {
      if (reply.thread === t.id && reply.owed && !reply.finished && !reply.reason) {
        reply.reason = OVERTAKEN
        reply.chosen = false
      }
    }
    const owner = { id, position: t.messages.length + 1, message_id, from: 'owner', text: 'Ask ' + id, run: runs ? id : undefined }
    t.pending.push(owner)
    t.messages.push(owner)
    poll(0)
  }
  const reply = (code, newest) => {
    const t = currentThread()
    const id = t.id + '-' + (t.messages.length + 1)
    const text = code ? '```sh\nexample\n```' : 'Answer ' + id + '.'
    const owner = newest ? t.pending.pop() : t.pending.shift()
    const msg = { id, position: t.messages.length + 1, from: 'agent', run: runs ? owner?.run ?? id : undefined, text }
    const turn = t.awaiting.get(owner?.id)
    // Owed when the speaker is on or the owner's latest message asked; which turn it answers
    // does not matter (rule 3 of docs/design/voice-simplification.md).
    const latest = t.latest
    const owed = t.speaker || !!latest?.asked
    const reason = !t.speaker && latest?.asked && latest.cancelled ? 'the owner turned off reply audio' : undefined
    const variants = turn && !t.speaker && !reason ? [...turn.variants] : []
    for (const variant of variants) overlaps.add(variant)
    replies.set(id, { id, thread: t.id, text, code, owed, reason: owed && reason, chosen: owed && !!reason, variants })
    if (latest) latest.answered = true
    if (turn) turn.answer = id
    t.last = owed ? reason ? 'skipped' : 'spoken' : 'silent'
    t.messages.push(msg)
    if (h && visible && !schema) poll()
  }
  const step = async (action, code = false, newest = false) => {
    const t = currentThread()
    switch (action) {
      case 'dictate': send(true); break
      case 'type': send(false); break
      case 'speaker on':
      case 'speaker off':
        t.speaker = action === 'speaker on'
        t.muted = !t.speaker
        if (!t.speaker) for (const turn of t.awaiting.values()) turn.cancelled = true
        if (!t.speaker && t.latest) t.latest.cancelled = true
        h.vm.call('act', 'voice.speaker')
        break
      case 'switch away':
      case 'switch back':
        for (const turn of t.awaiting.values()) {
          turn.switched = true
          if (turn.overlap) turn.variants.add('switch before replies')
        }
        current = action === 'switch away' ? 1 : 0
        poll()
        poll(0)
        break
      case 'background':
        visible = false
        h.vm.call('lifecycle', 'background')
        resumeCase = t.speaker && !t.pending.length ? t.last : undefined
        break
      case 'foreground':
        visible = true
        h.vm.call('lifecycle', 'active')
        poll()
        if (resumeCase) exercised.add(resumeCase)
        const returned = resumeCase
        resumeCase = undefined
        return returned
      case 'kill':
        for (const thread of threads) {
          thread.typed = undefined
          thread.muted = false
        }
        for (const turn of t.awaiting.values()) if (turn.overlap) turn.variants.add('kill before replies')
        h.vm.close()
        h = undefined
        visible = false
        schema = undefined
        break
      case 'restart':
      case 'schema failure':
        await load(action === 'schema failure')
        if (!schema) poll()
        break
      case 'poll':
        if (schema) {
          const retry = schema[1]
          assert.ok(retry, 'the device has started reopening its database')
          h.declare(retry.statements)
          h.vm.invoke(retry.done, true)
          schema = undefined
        }
        poll()
        break
      case 'reply arrives':
      case 'reply arrives while dead': reply(code, newest); break
      default: assert.fail(action)
    }
  }
  const problems = () => {
    const result = [...unexpected]
    for (const t of threads) {
      const saved = row('SELECT speaker FROM voice_thread WHERE thread_id = ?', [t.id])
      if ((saved?.speaker === 1) !== t.speaker) result.push(`${t.id}: saved speaker ${saved?.speaker} differs from owner choice ${t.speaker}`)
      for (const { key, spoken } of t.awaiting.values()) {
        const fact = row('SELECT spoken FROM owner_message WHERE thread_id = ? AND id = ?', [t.id, key])
        if (fact?.spoken !== Number(spoken)) result.push(`${t.id}: lost dictation ${key}`)
      }
    }
    for (const reply of replies.values()) {
      const verdict = row('SELECT state, why FROM reply_voice WHERE message_id = ?', [reply.id])
      if (!reply.owed) {
        if (reply.read && verdict?.state !== 'skipped') result.push(`${reply.id}: unowed reply ${JSON.stringify(verdict)}`)
        continue
      }
      // Overtaken by a message of the owner's: no longer owed, whether or not an end was written.
      if (reply.reason === OVERTAKEN) {
        if (verdict && verdict.state !== 'skipped') result.push(`${reply.id}: overtaken reply ${JSON.stringify(verdict)}`)
        continue
      }
      if ((!reply.reason && verdict?.state === 'skipped' && verdict.why === NOT_ASKED) || (reply.read && !verdict)) {
        result.push(`${reply.id}: owed reply ${JSON.stringify(verdict)}`)
        for (const variant of reply.variants) result.push(`${reply.id}: ${variant} lost an answer`)
      }
      if (reply.read && reply.chosen) {
        if (verdict?.state !== 'skipped') result.push(`${reply.id}: owner-cancelled reply ${JSON.stringify(verdict)}`)
        if (shownChoices.has(reply.id)) result.push(`${reply.id}: a reply the owner cancelled was reported as not spoken`)
      } else if (reply.read && reply.reason && verdict?.state !== 'skipped') {
        result.push(`${reply.id}: missing reason ${reply.reason} in its row`)
      }
      // Whether a reply was spoken, and why not, is metadata: never on
      // screen (the owner, 2026-12-18: "I can read the screen").
      if (observedReasons.has(reply.id)) result.push(`${reply.id}: the reason it was not spoken was shown`)
      if (reply.read && !reply.reason && (!reply.finished || verdict?.state !== 'spoken')) {
        result.push(`${reply.id}: speech did not finish with a spoken verdict`)
      }
    }
    return result
  }
  const actions = () => {
    const t = currentThread()
    if (!h) return ['restart', 'schema failure', 'reply arrives while dead']
    if (schema) return ['poll']
    if (!visible) return ['foreground', 'kill', 'poll', 'reply arrives']
    return [
      'poll', 'background', 'kill', current === 0 ? 'switch away' : 'switch back',
      'dictate', 'type',
      t.speaker || (!t.muted && (t.typed < 2 || (t.latest?.asked && !t.latest.cancelled && !t.latest.answered))) ? 'speaker off' : 'speaker on',
      'reply arrives',
    ]
  }
  return { step, problems, actions, exercised, overlaps, device, close: () => { h?.vm.close(); device.close() } }
}

const directedOverlaps = new Set()
const overlapCases = {
  'switch before replies': ['dictate', 'dictate', 'switch away', 'switch back'],
  'switch between dictates': ['dictate', 'switch away', 'switch back', 'dictate'],
  'kill before replies': ['dictate', 'dictate', 'kill', 'restart'],
}
for (const [name, setup] of Object.entries(overlapCases)) {
  await test(`two unanswered dictated turns both speak once (${name})`, async () => {
    const model = await speakerScenario()
    try {
      for (const action of [...setup, 'reply arrives', 'reply arrives', 'poll']) await model.step(action)
      assert.deepEqual(model.problems(), [])
      for (const kind of model.overlaps) directedOverlaps.add(kind)
    } finally {
      model.close()
    }
  })
}

// Which dictate a reply answers is no longer kept (owner_message.voice_reply, voice_thread.await_after):
// the replies owed are those after the owner's latest message (rule 3 of
// docs/design/voice-simplification.md), checked over random runs by voice_rules_test.mjs.

for (const [name, setup] of [
  ['an old agent message', ['speaker on']],
  ['an earlier silent verdict', ['reply arrives', 'speaker on']],
  ['an earlier spoken verdict', ['speaker on', 'type', 'reply arrives']],
]) {
  await test(`${name} cannot clear the speaker latch after returning`, async () => {
    const model = await speakerScenario()
    try {
      for (const action of [...setup, 'background', 'foreground', 'type', 'reply arrives']) await model.step(action)
      assert.deepEqual(model.problems(), [])
    } finally {
      model.close()
    }
  })
}

// Real WASM pad restarts dominate the cost here. The short reproductions
// above run first and each model history has an independent SQLite store.
await test('generated voice histories keep the speaker latch and account for owed replies', async () => {
  const seed = 0x53eec819
  const runs = 64, steps = 48
  let state = seed
  const pick = (n) => {
    state ^= state << 13
    state ^= state >>> 17
    state ^= state << 5
    return (state >>> 0) % n
  }
  const failures = new Map(), actions = new Set(), returns = new Set(), overlaps = new Set(directedOverlaps)
  for (let run = 0; run < runs; run++) {
    const model = await speakerScenario()
    const trace = []
    try {
      for (let i = 0; i < steps; i++) {
        const available = model.actions()
        const action = available[pick(available.length)]
        const code = action.startsWith('reply') && pick(5) === 0
        actions.add(action)
        const newest = action.startsWith('reply') && pick(2) === 1
        trace.push(action + (code ? ' (code)' : '') + (newest ? ' (newest)' : ''))
        let returned
        try {
          returned = await model.step(action, code, newest)
        } catch (e) {
          console.error(`voice model run ${run + 1} step ${i + 1}: ${trace.join(' → ')}`)
          throw e
        }
        for (const problem of model.problems()) {
          const kind = problem.split(': ')[1].split(' ').slice(0, 3).join(' ')
          const key = returned ? `${kind} after ${returned}` : kind
          if (!failures.has(key)) failures.set(key, `run ${run + 1} step ${i + 1}: ${key}: ${problem}; ${trace.join(' → ')}`)
        }
      }
      for (const kind of model.exercised) returns.add(kind)
      for (const kind of model.overlaps) overlaps.add(kind)
    } finally {
      model.close()
    }
  }
  console.log(`voice model seed 0x${seed.toString(16)}, ${runs} runs × ${steps} steps; returns after ${[...returns].sort().join(', ')}; overlaps ${[...overlaps].sort().join(', ')}`)
  assert.deepEqual([...actions].sort(), [
    'background', 'dictate', 'foreground', 'kill', 'poll', 'reply arrives', 'reply arrives while dead',
    'restart', 'schema failure', 'speaker off', 'speaker on', 'switch away', 'switch back', 'type',
  ])
  for (const kind of ['history', 'silent', 'spoken']) assert.ok(returns.has(kind), `never returned after ${kind}`)
  assert.deepEqual([...failures.values()], [])
  for (const kind of [...Object.keys(overlapCases), 'interleaved typing']) assert.ok(overlaps.has(kind), `never exercised ${kind}`)
})

for (const scenario of ['dictated', 'hands-free before running', 'dictated then killed']) {
  await test(`a reply remains owed after switching conversations (${scenario})`, async () => {
    const first = await pad(['speech', 'speak'])
    first.vm.call('open')
    first.answer(0, true, page(false, 1, []), 200)
    first.sheet()
    const words = 'Answer after I leave.'
    const handsFree = scenario.startsWith('hands-free')
    if (handsFree) {
      first.vm.call('act', 'voice.talk.long_press')
      // Leave before a read says that the agent is running, with output
      // on from hands-free alone and an owner turn still unanswered.
      first.fire(1)
    } else {
      first.vm.call('act', 'voice.talk')
      first.hear(words)
      first.tapSend()
      const sent = first.calls.request.findLastIndex((r) => r[1] === 'owner_message')
      assert.equal(first.calls.request[sent][2].spoken, true)
      first.answer(sent, true, { message_id: 'asked', delivery: 'started' }, 200)
      first.fire(0)
    }
    const asked = { id: 'q', position: 2, from: 'owner', text: words, message_id: 'asked', run: 'r' }
    first.answer(lastRead(first.calls), true, page(!handsFree, 2, [asked]), 200)
    first.fire(1)
    first.answer(lastRead(first.calls), true, pageOf('thread-y', false, 7, []), 200)
    first.fire(0)
    first.answer(lastRead(first.calls), true, pageOf('thread-y', false, 7, []), 200)
    assert.equal(first.calls.speak.length, 0, 'nothing is said in the other conversation')
    const done = { id: 'answer-after-switch', position: 3, from: 'agent', text: 'Your answer.', run: 'r' }
    let back = first
    if (scenario.endsWith('killed')) {
      back = await pad(['speech', 'speak'], {}, { device: first.device })
      back.vm.call('open')
    } else {
      back.fire(1)
      back.answer(lastRead(back.calls), true, page(false, 3, []), 200)
      back.fire(0)
    }
    back.answer(lastRead(back.calls), true, page(false, 3, [asked, done]), 200)
    back.sheet()
    if (handsFree && back.vm.call('listening')) for (let i = 0; i < 8; i++) back.fire(0.25)
    back.fire(1)
    back.answer(lastRead(back.calls), true, page(false, 3, []), 200)
    const [row] = back.rows('SELECT state, why FROM reply_voice WHERE message_id = ?', [done.id])
    assert.equal(back.calls.speak.at(-1)?.[0].text, done.text, JSON.stringify(row ?? {}))
    back.vm.invoke(back.calls.speak.at(-1)[1], { finished: true })
    assert.equal(back.rows('SELECT state FROM reply_voice WHERE message_id = ?', [done.id])[0].state, 'spoken')
  })
}

await test('a schema failure and retry leave the saved voice choice in charge', async () => {
  const first = await pad(['speech', 'speak'])
  first.vm.call('open')
  first.answer(0, true, page(false, 1, []), 200)
  first.sheet()
  first.vm.call('act', 'voice.speaker')
  first.fire(1)
  const asked = { id: 'q', position: 2, from: 'owner', text: 'While I am away.', run: 'r' }
  first.answer(lastRead(first.calls), true, page(true, 2, [asked]), 200)
  const back = await pad(['speech', 'speak', 'device_schema_async'], {}, { device: first.device })
  const schema = []
  back.hooks.schema = (statements, done) => { schema.push({ statements, done }); return null }
  back.fire(0)
  back.vm.invoke(schema[0].done, false, 'storage is temporarily unavailable')
  back.vm.call('open')
  const done = { id: 'answer-after-retry', position: 3, from: 'agent', text: 'Finished while away.', run: 'r' }
  back.answer(lastRead(back.calls), true, page(false, 3, [asked, done]), 200)
  back.sheet()
  back.fire(1)
  back.answer(lastRead(back.calls), true, page(false, 3, []), 200)
  assert.equal(schema.length, 2, 'schema declaration is being retried')
  back.declare(schema[1].statements)
  back.vm.invoke(schema[1].done, true)
  back.fire(1)
  back.answer(lastRead(back.calls), true, page(false, 3, []), 200)
  assert.equal(back.calls.speak.at(-1)?.[0].text, done.text)
  assert.equal(back.rows('SELECT upto FROM voice_thread WHERE thread_id = ?', ['thread-jevons'])[0].upto, 1)
})

// The conversation changes on the Mac (a read names another thread): what is owed in the one left
// stays owed there, and is said when that one is shown again.
{
  const { vm, calls, answer, fire, sheet, rows } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.speaker')
  fire(1)
  const inX = [
    { id: 'x1', position: 2, from: 'agent', text: 'First in X.', run: 'r1' },
    { id: 'x2', position: 3, from: 'agent', text: 'Second in X.', run: 'r2' }]
  answer(lastRead(calls), true, page(false, 3, inX), 200)
  assert.equal(calls.speak.length, 1)
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'x2'")[0]?.state, undefined)
  fire(1)
  answer(lastRead(calls), true, pageOf('thread-y', false, 7, []), 200)
  fire(0)
  answer(lastRead(calls), true, pageOf('thread-y', false, 7, []), 200)
  // Owed is the absence of an end: none is written while it waits.
  assert.deepEqual(rows("SELECT message_id, state, why FROM reply_voice WHERE message_id IN ('x1', 'x2')"), [], 'both stay owed in their own conversation')
  assert.doesNotMatch(sheet(), /not spoken/, 'nothing was given up')
  // The other conversation has its own latch.
  assert.doesNotMatch(sheet(), /speaker_on/)
  vm.call('act', 'voice.speaker')
  fire(1)
  answer(lastRead(calls), true, pageOf('thread-y', false, 8, [{ id: 'y1', position: 8, from: 'agent', text: 'In Y.', run: 'ry' }]), 200)
  assert.equal(calls.speak.length, 2)
  assert.equal(calls.speak[1][0].text, 'In Y.')
  vm.invoke(calls.speak[1][1], { finished: true })
  // Back to the first: what it owed is said, oldest first.
  fire(1)
  answer(lastRead(calls), true, page(false, 3, []), 200)
  fire(0)
  answer(lastRead(calls), true, page(false, 3, inX), 200)
  assert.equal(calls.speak.length, 3)
  assert.equal(calls.speak[2][0].text, 'First in X.')
  vm.invoke(calls.speak[2][1], { finished: true })
  fire(1)
  answer(lastRead(calls), true, page(false, 3, []), 200)
  assert.equal(calls.speak.length, 4)
  assert.equal(calls.speak[3][0].text, 'Second in X.')
}

// The sheet opens on a long conversation (position 400), then the Mac switches it to a short one:
// the short one's replies are decided from its own first read, not the long one's.
{
  const { vm, calls, answer, fire, sheet, rows } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, pageOf('thread-long', false, 400, []), 200)
  sheet()
  vm.call('act', 'voice.speaker')
  fire(1)
  answer(lastRead(calls), true, pageOf('thread-short', false, 2, []), 200)
  fire(0)
  answer(lastRead(calls), true, pageOf('thread-short', false, 2, []), 200)
  vm.call('act', 'voice.speaker')
  fire(1)
  answer(lastRead(calls), true, pageOf('thread-short', false, 3, [{ id: 's3', position: 3, from: 'agent', text: 'Short and new.', run: 'r1' }]), 200)
  assert.equal(calls.speak.length, 1, 'the reply at position 3 is owed')
  assert.equal(calls.speak[0][0].text, 'Short and new.')
  vm.invoke(calls.speak[0][1], { finished: true })
  const [row] = rows("SELECT state, thread_id FROM reply_voice WHERE message_id = 's3'")
  assert.equal(row?.state, 'spoken')
  assert.equal(row.thread_id, 'thread-short')
}

// The app is killed straight after the owner's message lands, before the agent has started on it:
// on the next start nothing is running yet, but their turn still awaits its answer, so the choice
// they had made stands until the reply comes (the emulator, cv 5257: sent, killed, started again).
{
  const first = await pad(['speech', 'speak'])
  first.vm.call('open')
  first.answer(0, true, page(false, 1, []), 200)
  first.sheet()
  first.vm.call('act', 'voice.speaker')
  first.fire(1)
  const asked = { id: 'q', position: 2, from: 'owner', text: 'Answer later.', run: 'r1' }
  first.answer(lastRead(first.calls), true, page(false, 2, [asked]), 200)
  const again = await pad(['speech', 'speak'], {}, { device: first.device })
  again.vm.call('open')
  again.answer(0, true, page(false, 2, [asked]), 200)
  again.sheet()
  // A read or two before the agent starts: nothing is running, and the owner's turn is unanswered.
  again.fire(1)
  again.answer(lastRead(again.calls), true, page(false, 2, []), 200)
  again.fire(1)
  again.answer(lastRead(again.calls), true, page(false, 3, [{ id: 'answer', position: 3, from: 'agent', text: 'The answer, after the start.', run: 'r1' }]), 200)
  const [row] = again.rows("SELECT state, why FROM reply_voice WHERE message_id = 'answer'")
  assert.equal(row?.state === 'silent' ? row.why : 'said', 'said', 'the reply to the turn the owner left is owed')
  assert.equal(again.calls.speak.length, 1)
  assert.equal(again.calls.speak[0][0].text, 'The answer, after the start.')
}

// The app is killed while the agent works on a turn, with the speaker on; the reply finishes while
// nothing runs. On the next start it is decided by what the owner had chosen, and said.
{
  const first = await pad(['speech', 'speak'])
  first.vm.call('open')
  first.answer(0, true, page(false, 1, []), 200)
  first.sheet()
  first.vm.call('act', 'voice.speaker')
  first.fire(1)
  const asked = { id: 'q', position: 2, from: 'owner', text: 'Work on this.', run: 'r1' }
  first.answer(lastRead(first.calls), true, page(true, 2, [asked]), 200)
  assert.equal(first.calls.speak.length, 0)
  // Killed: no lifecycle event, no callback. The reply lands while the app is gone.
  const again = await pad(['speech', 'speak'], {}, { device: first.device })
  again.vm.call('open')
  const done = { id: 'late', position: 3, from: 'agent', text: 'Finished while closed.', run: 'r1' }
  again.answer(0, true, page(false, 3, [asked, done]), 200)
  again.sheet()
  again.fire(1)
  again.answer(lastRead(again.calls), true, page(false, 3, []), 200)
  const [row] = again.rows("SELECT state, why FROM reply_voice WHERE message_id = 'late'")
  assert.equal(again.calls.speak.length, 1, `said on the next start (${JSON.stringify(row)})`)
  assert.equal(again.calls.speak[0][0].text, 'Finished while closed.')
  // A later reply is spoken too. Restarting leaves the manual latch on.
  again.vm.invoke(again.calls.speak[0][1], { finished: true })
  again.fire(1)
  again.answer(lastRead(again.calls), true, page(false, 5, [{ id: 'q2', position: 4, from: 'owner', text: 'Next.', run: 'r2' }, { id: 'later', position: 5, from: 'agent', text: 'Still speaking.', run: 'r2' }]), 200)
  assert.equal(again.calls.speak.length, 2)
  again.vm.invoke(again.calls.speak[1][1], { finished: true })
  assert.equal(again.rows("SELECT state FROM reply_voice WHERE message_id = 'later'")[0].state, 'spoken')
}

// A failing voice: the reply is tried again before it is given up, and then visibly.
{
  const { vm, calls, answer, fire, sheet, clock, rows } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.speaker')
  fire(1)
  answer(lastRead(calls), true, page(false, 2, [{ id: 'flaky', position: 2, from: 'agent', text: 'A flaky voice.', run: 'r1' }]), 200)
  vm.invoke(calls.speak[0][1], { error: 'engine busy' })
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'flaky'")[0]?.state, undefined, 'one failure is tried again')
  clock.t += 6
  fire(1)
  answer(lastRead(calls), true, page(false, 2, []), 200)
  assert.equal(calls.speak.length, 2)
  vm.invoke(calls.speak[1][1], { error: 'engine busy' })
  const [row] = rows("SELECT state, why FROM reply_voice WHERE message_id = 'flaky'")
  assert.equal(row.state, 'skipped')
  assert.match(row.why, /engine busy/)
  assert.doesNotMatch(sheet(), /not spoken/, 'given up in the log, never on screen')
}

// The app goes behind (the screen locks in hands-free) and a reply lands meanwhile: nothing is
// decided while the app cannot speak, and the reply is said when it is back, as the owner had
// the speaker on when it went.
{
  const { vm, calls, answer, fire, sheet, rows } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.speaker')
  vm.call('lifecycle', 'background')
  fire(1)
  answer(lastRead(calls), true, page(false, 2, [{ id: 'locked', position: 2, from: 'agent', text: 'Landed while locked.', run: 'r1' }]), 200)
  assert.deepEqual(rows("SELECT state FROM reply_voice WHERE message_id = 'locked'"), [], 'not decided while away')
  assert.equal(calls.speak.length, 0)
  vm.call('lifecycle', 'active')
  fire(1)
  answer(lastRead(calls), true, page(false, 2, []), 200)
  assert.equal(calls.speak.length, 1, 'said on return')
  assert.equal(calls.speak[0][0].text, 'Landed while locked.')
  vm.invoke(calls.speak[0][1], { finished: true })
  // A later reply is spoken without another tap.
  fire(1)
  answer(lastRead(calls), true, page(false, 3, [{ id: 'after', position: 3, from: 'agent', text: 'After return.', run: 'r2' }]), 200)
  assert.equal(calls.speak.length, 2)
  assert.equal(calls.speak[1][0].text, 'After return.')
}

// However long the owner talks, a reply that landed meanwhile is not lost: a long dictation never
// costs the reply it was waiting for (the owner, 2026-12-17).
{
  const { vm, calls, answer, fire, sheet, clock } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.talk.long_press')
  vm.call('speech', { text: 'A very long', final: false })
  fire(1)
  answer(lastRead(calls), true, page(false, 2, [{ id: 'waited', position: 2, from: 'agent', text: 'Worth the wait.' }]), 200)
  clock.t += 240
  vm.call('speech', { text: 'A very long thought 3', final: false })
  for (let i = 0; i < 12; i++) fire(0.25)
  vm.call('speech', { text: 'A very long thought 3', final: true })
  assert.equal(calls.speak.length, 1, 'four minutes of the owner talking is not waiting')
  assert.equal(calls.speak[0][0].text, 'Worth the wait.')
}

// A reply held off by the system (a long call) is tried twice, then given up, in the log and
// for good: a restart does not say it.
{
  const first = await pad(['speech', 'speak'])
  const { vm, calls, answer, fire, sheet, clock, rows } = first
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.speaker')
  fire(1)
  const msgs = [{ id: 'held', position: 2, from: 'agent', text: 'Held off.', run: 'r1' }]
  answer(lastRead(calls), true, page(false, 2, msgs), 200)
  // A long call: every try is cut off by the system. The second is the last.
  vm.invoke(calls.speak[0][1], { stopped: true })
  for (let i = 0; i < 100; i++) {
    const n = calls.speak.length
    clock.t += 1
    fire(1)
    answer(lastRead(calls), true, page(false, 2, []), 200)
    if (calls.speak.length > n) vm.invoke(calls.speak.at(-1)[1], { stopped: true })
  }
  const [row] = rows("SELECT state, why FROM reply_voice WHERE message_id = 'held'")
  assert.equal(calls.speak.length, 2)
  assert.equal(row.state, 'skipped')
  assert.match(row.why, /interrupted/)
  assert.doesNotMatch(sheet(), /not spoken/, 'given up in the log, never on screen')
  const again = await pad(['speech', 'speak'], {}, { device: first.device })
  again.vm.call('open')
  again.answer(0, true, page(false, 2, msgs), 200)
  again.fire(1)
  again.answer(lastRead(again.calls), true, page(false, 2, []), 200)
  assert.doesNotMatch(again.sheet(), /not spoken/, 'nor after a restart')
  assert.equal(again.calls.speak.length, 0, 'a reply given up is not said after a restart')
}
// Car mode's cap (🎯T1485): only the newest few replies
// are said after a long absence; the older ones are given up, each with its reason. And a reply
// that yields to another app's sound (a call) stops at once, stays owed, and is
// said again from its start, once.
{
  const { vm, calls, answer, fire, sheet, clock, rows } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('cap', 3)
  vm.call('act', 'voice.speaker')
  fire(1)
  answer(lastRead(calls), true, page(false, 2, [{ id: 'first', position: 2, from: 'agent', text: 'Being said.', run: 'r1' }]), 200)
  assert.equal(calls.speak.length, 1)
  fire(1)
  answer(lastRead(calls), true, page(false, 7, [3, 4, 5, 6, 7].map(n => ({ id: 'late' + n, position: n, from: 'agent', text: `Reply ${n}.`, run: 'r' + n }))), 200)
  const states = () => Object.fromEntries(rows("SELECT message_id, state FROM reply_voice WHERE message_id LIKE 'late%'").map(r => [r.message_id, r.state]))
  assert.deepEqual(states(), { late3: 'skipped', late4: 'skipped' }, 'only the newest three wait')
  assert.match(rows("SELECT why FROM reply_voice WHERE message_id = 'late3'")[0].why, /more than 3 replies were waiting/)
  vm.invoke(calls.speak[0][1], { finished: true })
  fire(1)
  answer(lastRead(calls), true, page(false, 7, []), 200)
  assert.equal(calls.speak.at(-1)[0].text, 'Reply 5.', 'the oldest still owed is said next')
  // A call: the reply yields.
  assert.equal(vm.call('phase'), 'speaking')
  const stops = calls.stop_speaking.length
  assert.equal(vm.call('yield'), true)
  assert.equal(calls.stop_speaking.length, stops + 1, 'it stops at once')
  assert.equal(vm.call('phase'), 'idle')
  assert.equal(states().late5, undefined, 'and stays owed')
  const said = calls.speak.length
  for (let i = 0; i < 40 && calls.speak.length === said; i++) {
    clock.t += 1
    fire(1)
    answer(lastRead(calls), true, page(false, 7, []), 200)
  }
  assert.equal(calls.speak.at(-1)[0].text, 'Reply 5.', 'said again from its start once the prompt is over')
  assert.equal(calls.speak.length, said + 1)
  assert.equal(vm.call('yield') && vm.call('yield'), false, 'nothing to yield twice')
  assert.equal(states().late5, 'skipped', 'stopped as often as it may be begun: given up')
}

// A reply amended after it was said, or while it is said: the new wording is owed and said
// in its new words. An amendment below the first paragraph changes
// nothing that was heard.
{
  const { vm, calls, answer, fire, sheet, rows } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.speaker')
  fire(1)
  answer(lastRead(calls), true, page(false, 2, [{ id: 'am', position: 2, from: 'agent', text: 'Version one.\n\nMore.', run: 'r1', message_id: 'mam' }]), 200)
  vm.invoke(calls.speak[0][1], { finished: true })
  const revise = (pos, text) => {
    fire(1)
    answer(lastRead(calls), true, page(false, pos, [
      { id: 'am', position: 2, from: 'agent', text, run: 'r1', message_id: 'mam', edited: true, original: 'Version one.\n\nMore.' },
      { id: 'rev' + pos, position: pos, from: 'revision', revises: 'mam', edits: 'mam', text, original: 'Version one.\n\nMore.', run: 'r' + pos }]), 200)
  }
  revise(3, 'Version two.\n\nMore.')
  assert.equal(calls.speak.length, 2, 'an amendment to what was heard is said')
  assert.equal(calls.speak[1][0].text, 'Version two.')
  // Amended again while that is being said: said once more afterwards.
  revise(4, 'Version three.\n\nMore.')
  vm.invoke(calls.speak[1][1], { finished: true })
  assert.equal(calls.speak.length, 3)
  assert.equal(calls.speak[2][0].text, 'Version three.')
  vm.invoke(calls.speak[2][1], { finished: true })
  revise(5, 'Version three.\n\nMore, put better.')
  assert.equal(calls.speak.length, 3, 'nothing heard changed')
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'am'")[0].state, 'spoken')
}

// A verdict that cannot be written does not trap the voice in a loop: this device's own word in
// memory stands over a row it could not change.
{
  const { vm, calls, answer, fire, sheet, clock, rows, device } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.speaker')
  fire(1)
  answer(lastRead(calls), true, page(false, 2, [{ id: 'stuck', position: 2, from: 'agent', text: 'Cannot be marked.', run: 'r1' }]), 200)
  device.exec("CREATE TRIGGER no_verdict BEFORE UPDATE ON reply_voice BEGIN SELECT RAISE(ABORT, 'disk full'); END")
  for (let i = 0; i < 4; i++) {
    const n = calls.speak.length
    if (n > 0 && i > 0) { clock.t += 70; fire(1); answer(lastRead(calls), true, page(false, 2, []), 200) }
    if (calls.speak.length > 0) vm.invoke(calls.speak.at(-1)[1], { error: 'engine busy' })
  }
  assert.ok(calls.speak.length <= 3, 'tried a bounded number of times, not in a loop')
  assert.doesNotMatch(sheet(), /not spoken/)
}

// Old verdicts go with the transcript: rows of replies below the conversation's page are pruned,
// except one still owed or a skip the owner has not seen.
{
  const { vm, calls, answer, fire, sheet, rows } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.speaker')
  fire(1)
  answer(lastRead(calls), true, page(false, 2, [{ id: 'gone', position: 2, from: 'agent', text: 'Long ago.', run: 'r1' }]), 200)
  vm.invoke(calls.speak[0][1], { finished: true })
  assert.equal(rows("SELECT COUNT(*) AS n FROM reply_voice WHERE message_id = 'gone'")[0].n, 1)
  fire(1)
  // Seventy messages later the transcript (64 messages) no longer holds it.
  const later = []
  for (let p = 3; p < 72; p++) later.push({ id: 'o' + p, position: p, from: 'agent', text: 'Step ' + p + '.', run: 'r9' })
  later.push({ id: 'now', position: 72, from: 'agent', text: 'Much later.', run: 'r9' })
  answer(lastRead(calls), true, page(false, 72, later), 200)
  // Each is said in turn (every message the agent finishes is a reply).
  for (let said = 0; said < calls.speak.length && said < 200; said++) vm.invoke(calls.speak[said][1], { finished: true })
  assert.equal(calls.speak.at(-1)[0].text, 'Much later.')
  assert.equal(rows("SELECT COUNT(*) AS n FROM reply_voice WHERE message_id = 'gone'")[0].n, 0, 'pruned with the transcript')
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'now'")[0].state, 'spoken')
}

// A microphone the owner opened by a tap blocks speech from the moment it opens, before any
// word is recognised, even with the speaker turned on.
{
  const { vm, calls, answer, fire, sheet, hear, tapSend, clock } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('act', 'voice.speaker')
  vm.call('act', 'voice.talk')
  fire(1)
  answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, 2, [{ id: 'i2', position: 2, from: 'agent', text: 'Unasked news.' }]), 200)
  assert.equal(calls.speak.length, 0)
  assert.equal(vm.call('listening'), true)
  // Their turn ends (nothing said): now it is spoken.
  tapSend()
  assert.equal(calls.speak.at(-1)[0].text, 'Unasked news.')
}

// Where speech is recognised is the owner's choice, per pad: on the device unless they pick the
// network recogniser in the gear, on a host that offers it; nothing else asks for the network.
{
  const { vm, calls, answer, sheet, hear, tapSend, clock } = await pad(['speech', 'speech_on_device', 'speech_network', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('act', 'voice.talk')
  assert.equal(calls.listen.at(-1)[0].require_on_device, true)
  assert.equal(calls.listen.at(-1)[0].network, undefined)
  tapSend()
  vm.call('act', 'voice.settings')
  assert.match(sheet(), /What you say stays on this device\./)
  vm.call('act', 'voice.recognise.network')
  assert.match(sheet(), /What you say is sent to Apple to be transcribed\./)
  vm.call('act', 'voice.settings')
  vm.call('act', 'voice.talk')
  assert.equal(calls.listen.at(-1)[0].network, true)
  assert.equal(calls.listen.at(-1)[0].require_on_device, false)
  assert.ok(calls.listen.at(-1)[0].hints.includes('Jevons'), 'the hints go with either recogniser')
  // The host says which was used; the log carries it.
  vm.call('speech', { text: 'one two three four', final: false, engine: 'network' })
  vm.call('act', 'voice.talk')
  vm.call('speech', { text: 'one two three four', final: true, engine: 'network' })
  assert.match(JSON.stringify(calls.event.find((e) => /listening ended/.test(JSON.stringify(e)) && /network/.test(JSON.stringify(e)))), /"engine":"network"/)
}
// A host that does not offer the choice is never asked for the network, whatever the preference.
{
  const { vm, calls, answer, sheet, clock } = await pad(['speech', 'speech_on_device', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('act', 'voice.recognise.network')
  vm.call('act', 'voice.talk')
  assert.equal(calls.listen.at(-1)[0].network, undefined)
  assert.equal(calls.listen.at(-1)[0].require_on_device, true)
  vm.call('act', 'voice.settings')
  assert.doesNotMatch(sheet(), /voice\.recognise\.network/)
}

// Hands-free with a quiet limit set: when it passes, hands-free ends altogether.
{
  const { vm, calls, answer, fire, sheet, clock } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('act', 'voice.settings')
  assert.match(sheet(), /Hands-free stops listening after/)
  vm.call('act', 'voice.quiet_limit.120')
  vm.call('act', 'voice.settings')
  vm.call('act', 'voice.talk.long_press')
  for (let i = 0; i < 479; i++) fire(0.25)
  assert.equal(vm.call('listening'), true)
  fire(0.25)
  vm.call('speech', { text: '', final: true })
  assert.equal(vm.call('listening'), false)
  assert.doesNotMatch(sheet(), /mic_sticky/, 'the ring goes: there is no third state')
  // And the watchdog does not reopen it.
  fire(1)
  answer(calls.request.length - 1, true, page(false, 1, []), 200)
  assert.equal(vm.call('listening'), false)
}

// Hands-free: an answer that never comes does not keep the microphone shut; and the thread read
// puts a microphone that was left shut back.
{
  const { vm, calls, answer, fire, sheet, hear, clock, capability } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('act', 'voice.talk.long_press')
  hear('anyone there')
  for (let i = 0; i < 12; i++) fire(0.25)
  vm.call('speech', { text: '', final: true })
  answer(calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)
  fire(0)
  const read = () => answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, 2, [
    { id: 'i2', position: 2, from: 'owner', text: 'anyone there', message_id: 'm2' } ]), 200)
  read()
  for (let i = 0; i < 4; i++) { fire(1); read() }
  assert.equal(vm.call('listening'), false, 'still the agent\'s turn for a few reads')
  for (let i = 0; i < 3; i++) { fire(1); read() }
  clock.t += 1
  fire(0.7)
  assert.equal(vm.call('listening'), true)
}
// Hands-free never waits on the agent (2026-12-22: the owner, driving, found the microphone in its
// waiting state for over a minute while the Overseer was busy; later, once more, for a whole
// working indicator). Whatever the agent is doing, the microphone is the owner's as soon as a turn
// is sent; the turn stays owed, so a reply that comes later is still said, once the owner has
// stopped speaking. Only a voice speaking, or a dictation still being sent, shuts it.
async function handsFreeSent(question, caps = ['speech', 'speak'], prefs = {}) {
  const h = await pad(caps, prefs)
  const { vm, calls, answer, fire, sheet, hear, clock } = h
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('act', 'voice.talk.long_press')
  hear(question)
  for (let i = 0; i < 12; i++) fire(0.25)
  vm.call('speech', { text: '', final: true })
  answer(calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)
  fire(0)
  const owner = { id: 'i2', position: 2, from: 'owner', text: question, message_id: 'm2' }
  const read = (running, messages = [], next = 2 + messages.length) =>
    answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(running, next, [owner, ...messages]), 200)
  // One second passes: the voice's beat, then a read of the thread.
  const second = (running, messages) => { clock.t += 1; fire(1); read(running, messages) }
  read(true)
  return { ...h, read, second, owner, posts: () => calls.request.filter((r) => r[1] === 'owner_message').length }
}

// A busy agent: nothing has come back for a minute. The microphone is open at once, showing
// listening, not the waiting dots. The reply, when it comes, closes it once the owner has been
// quiet, and is said.
{
  const { vm, calls, sheet, second, fire, clock, rows } = await handsFreeSent('what is the plan')
  const opened = calls.listen.length
  second(true)
  second(true)
  assert.equal(vm.call('listening'), true, 'the agent is working and the microphone is the owner\'s')
  assert.equal(calls.listen.length, opened + 1)
  assert.match(sheet(), /mic_sticky_on/)
  // It stays open, however long the agent takes, without another turn being made of it.
  for (let i = 0; i < 40; i++) second(true)
  for (let i = 0; i < 12; i++) fire(0.25) // three quiet seconds on the open microphone
  assert.equal(vm.call('listening'), true)
  assert.equal(calls.speak.length, 0)
  // The reply comes at last. The owner is quiet, so it is said, never over an open microphone.
  second(false, [{ id: 'i3', position: 3, from: 'agent', text: 'The plan, after a minute.', run: 'r1' }])
  // The microphone is shut at once, its tail dropped: nothing of it is wanted.
  assert.deepEqual(calls.stop_listening.at(-1), [{ now: true }], 'the microphone is shut at once')
  assert.equal(calls.speak.length, 1, 'the late reply is still said')
  assert.equal(calls.speak[0][0].text, 'The plan, after a minute.')
  assert.equal(vm.call('listening'), false, 'the microphone closes for it')
  vm.invoke(calls.speak[0][1], { finished: true })
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'i3'")[0].state, 'spoken')
  fire(0.7)
  assert.equal(vm.call('listening'), true, 'and opens again after it')
}

// A reply that never comes: the owner can speak again, and that is simply another turn, which
// the microphone does not wait on either.
{
  const { vm, calls, sheet, second, fire, hear, posts, answer, clock } = await handsFreeSent('hello?')
  for (let i = 0; i < 10; i++) second(true)
  assert.equal(vm.call('listening'), true)
  const before = posts()
  hear('are you still there')
  for (let i = 0; i < 12; i++) fire(0.25)
  vm.call('speech', { text: '', final: true })
  assert.equal(posts(), before + 1, 'a new utterance while a reply is pending is another turn')
  answer(calls.request.length - 1, true, { message_id: 'm3', delivery: 'started' }, 200)
  for (let i = 0; i < 12; i++) {
    clock.t += 1
    fire(1)
    answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(true, 2, [
      { id: 'i2', position: 2, from: 'owner', text: 'hello?', message_id: 'm2' },
      { id: 'i4', position: 3, from: 'owner', text: 'are you still there', message_id: 'm3' } ]), 200)
  }
  assert.equal(vm.call('listening'), true, 'no answer to the second turn either: it listens again')
}

// The owner can break in while Jevons speaks (hands-free, a host with the one microphone:
// mic_stream). The microphone stays open through the reply, behind the platform's echo canceller
// (host.mic), and reports its level (on_mic); the device's own voice, mostly cancelled, is the
// floor, and the owner is a good deal over it for a third of a second.
async function speaking(caps = ['speech', 'speak', 'mic_stream'], prefs = {}) {
  const h = await handsFreeSent('what is the plan', caps, prefs)
  h.second(true)
  h.second(true)
  for (let i = 0; i < 12; i++) h.fire(0.25)
  h.second(false, [{ id: 'i3', position: 3, from: 'agent', text: 'The plan is to ship the fix tonight and then test it on both devices.', run: 'r1' }])
  assert.equal(h.calls.speak.length, 1, 'the reply is being said')
  h.stops = h.calls.stop_speaking.length
  h.reports = (...levels) => { for (const level of levels) { h.clock.t += 0.1; h.vm.call('mic', { level }) } }
  // The 0.4 s timers that have come due (the reply turned up again after being turned down).
  h.due = () => h.calls.after.forEach((t, i) => {
    if (t && t[0] === 0.4 && h.calls.afterAt[i] + 0.4 <= h.clock.t + 1e-9) { h.calls.after[i] = null; h.vm.invoke(t[1]) }
  })
  return h
}
// A car's screen and wheel (nowplaying.luau, car.luau): what the voice is doing, at a glance, and
// the wheel's next and previous on the reply being said.
{
  const h = await speaking()
  const { vm, calls, clock, rows } = h
  assert.deepEqual(vm.call('glance'), { state: 'speaking', line: 'The plan is to ship the fix tonight and then test it on both devices.', queued: 0 })
  vm.call('car', false, true)
  vm.call('nowplaying')
  const spec = calls.media_session.at(-1)[0]
  assert.equal(spec.title, 'The plan is to ship the fix tonight and then test it on both devices.', "the car shows the reply's first line")
  assert.ok(spec.art?.ops, 'and its tile')
  // Next: the reply stops, settled as skipped, and is not said again.
  assert.equal(vm.call('skip'), true)
  assert.equal(vm.call('phase') === 'speaking', false)
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'i3'")[0].state, 'skipped')
  assert.equal(vm.call('skip'), false, 'nothing to skip')
  const said = calls.speak.length
  for (let i = 0; i < 6; i++) { clock.t += 1; h.fire(1) }
  assert.equal(calls.speak.length, said, 'a skipped reply is not said again')
}
{
  const h = await speaking()
  const { vm, calls, clock } = h
  // Previous: the reply being said starts again from its start.
  assert.equal(vm.call('replay'), null)
  for (let i = 0; i < 6 && calls.speak.length === 1; i++) { clock.t += 1; h.fire(1) }
  assert.equal(calls.speak.length, 2, 'said again')
  assert.match(calls.speak.at(-1)[0].text, /^The plan is to ship/)
}

{
  const h = await speaking()
  const { vm, calls, clock, rows } = h
  assert.equal(calls.mic.at(-1)[0], true, 'the microphone is open while the reply is said')
  // The echo the canceller leaves, over the first second and after: nothing triggers.
  h.reports(...Array(10).fill(0.05), ...Array(30).fill(0.06))
  assert.equal(calls.stop_speaking.length, h.stops, 'the device\'s own echo does not stop it')
  // A loud moment of two reports is not a voice yet.
  h.reports(0.3, 0.3, 0.06)
  assert.equal(calls.stop_speaking.length, h.stops)
  // The owner: three reports well over the floor.
  const listens = calls.listen.length
  h.reports(0.3, 0.3, 0.3)
  assert.ok(calls.stop_speaking.length > h.stops, 'the voice stops at once')
  assert.equal(calls.listen.length, listens + 1, 'and the microphone is theirs')
  assert.equal(vm.call('listening'), true)
  assert.ok(calls.event.some((e) => /barge-in: the owner spoke over the reply/.test(JSON.stringify(e))))
  // Their words: the barge-in stands, the reply they cut is not said again.
  vm.call('speech', { started: true })
  vm.call('speech', { text: 'wait stop that is wrong', final: false })
  for (let i = 0; i < 10; i++) { clock.t += 0.25; h.fire(0.25) }
  assert.equal(calls.speak.length, 1, 'the cut reply is not said again')
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'i3'")[0].state, 'skipped')
}
// Not at the first second of a reply (the canceller settles), nor with no echo floor to compare:
// a sustained level is judged against the floor of this reply.
{
  const h = await speaking()
  const { calls } = h
  h.reports(0.3, 0.3, 0.3, 0.3)
  assert.equal(calls.stop_speaking.length, h.stops, 'a loud first second is the canceller settling')
  h.reports(...Array(8).fill(0.2))
  // The floor is the middle of what settled, 0.2: a level as loud as that is not over it.
  h.reports(0.3, 0.3, 0.3, 0.3)
  assert.equal(calls.stop_speaking.length, h.stops, 'a level near what settled is the reply\'s own')
}
// An owner who begins to speak at once, inside the first second, does not raise the floor out
// of reach: the middle of that second is the echo, and they are over it after it.
{
  const h = await speaking()
  const { calls } = h
  h.reports(0.05, 0.05, 0.05, 0.05, 0.3, 0.3, 0.3, 0.05, 0.05, 0.05)
  assert.equal(calls.stop_speaking.length, h.stops, 'nothing triggers while the canceller settles')
  h.reports(0.3, 0.3, 0.3)
  assert.ok(calls.stop_speaking.length > h.stops, 'and they are heard as soon as it has')
}
// A host that cannot listen says why, in the service\'s log, and the reply is said as ever.
{
  const h = await speaking()
  h.vm.call('mic', { error: 'the microphone could not start: busy' })
  assert.ok(h.calls.event.some((e) => /microphone could not open: the microphone could not start: busy/.test(JSON.stringify(e))))
  h.reports(...Array(10).fill(0.05), 0.5, 0.5, 0.5)
  assert.equal(h.calls.stop_speaking.length, h.stops, 'with no microphone there is nothing to hear the owner')
}
// A level that was not the owner: the words that come back are the reply's own, so it is said
// again from the start; and with no words at all the reply is said again too.
for (const echoed of [true, false]) {
  const h = await speaking()
  const { vm, calls, clock } = h
  h.reports(...Array(10).fill(0.05), ...Array(5).fill(0.06), 0.3, 0.3, 0.3)
  assert.ok(calls.stop_speaking.length > h.stops)
  vm.call('speech', { started: true })
  if (echoed) vm.call('speech', { text: 'the plan is to ship the fix tonight', final: false })
  // Nothing came back at all: after four seconds the owner's silence is the answer.
  if (!echoed) { clock.t += 4; h.fire(4) }
  for (let i = 0; i < 4; i++) h.second(false, [{ id: 'i3', position: 3, from: 'agent', text: 'The plan is to ship the fix tonight and then test it on both devices.', run: 'r1' }])
  assert.equal(calls.speak.length, 2, 'it was not the owner: the reply is said again' + (echoed ? ' (its own words came back)' : ' (nothing was said)'))
}
// The interruptions the lab Pixel Tablet never heard (2026-12-24: 11 of 24), from the levels its
// microphone reported (barge_traces.json; voice_barge_test.mjs runs the rule alone over all of
// them, and the rule as it was). The canceller chops the owner's voice while the reply plays; the
// reply stops all the same, within half a second of their first loud report.
{
  const { traces } = JSON.parse(readFileSync(new URL('./barge_traces.json', import.meta.url), 'utf8'))
  const missed = traces.filter((t) => t.kind === 'barge' && !t.heard_then)
  assert.equal(missed.length, 3)
  for (const t of missed) {
    const h = await speaking()
    let stopped = -1
    for (let i = 0; i < t.levels.length && stopped < 0; i++) {
      h.reports(t.levels[i] / 1000)
      if (h.calls.stop_speaking.length > h.stops) stopped = i
    }
    assert.ok(stopped >= 0 && stopped - t.onset <= 4, `${t.name}: the reply stops within half a second of the owner's first loud report (report ${stopped}, onset ${t.onset})`)
    assert.equal(h.vm.call('listening'), true, 'and the microphone is theirs')
    assert.equal(h.calls.listen.at(-1)[0].preroll_ms, undefined, '(the device recogniser here takes no pre-roll)')
  }
  // And a reply nobody speaks over is said to its end.
  for (const t of traces.filter((t) => t.kind === 'reply')) {
    const h = await speaking(['speech', 'speak', 'mic_stream', 'audio_gain'])
    h.reports(...t.levels.map((l) => l / 1000))
    assert.equal(h.calls.stop_speaking.length, h.stops, `${t.name}: what the canceller leaves of the reply does not stop it`)
    assert.equal(h.calls.audio_gain.length, 0, 'nor turn it down')
  }
}
// The reply is turned down at the first loud report, before anything says it is the owner, so
// the canceller has less to take out of their first words (host.audio_gain, where the host has
// it); 0.4 s with no other loud report and it is turned up again.
{
  const h = await speaking(['speech', 'speak', 'mic_stream', 'audio_gain'])
  const { calls, clock } = h
  const tick = (level) => { h.reports(level); h.due() }
  for (let i = 0; i < 20; i++) tick(0.008)
  assert.equal(calls.audio_gain.length, 0, 'nothing is turned down for the room')
  // A door: one loud report.
  tick(0.3)
  assert.deepEqual(calls.audio_gain, [[0.3]], 'turned down at the first loud report')
  tick(0.008); tick(0.008); tick(0.008)
  assert.equal(calls.audio_gain.length, 1, 'held for 0.4 s')
  tick(0.008)
  assert.deepEqual(calls.audio_gain.at(-1), [1], 'nobody spoke: turned up again')
  assert.equal(calls.audio_gain.length, 2)
  assert.equal(calls.stop_speaking.length, h.stops, 'and the reply goes on')
  assert.match(JSON.stringify(calls.event), /the reply is turned down.*the reply is turned up again; nobody spoke/)
  // A chopped voice: it stays down from the first loud report to the stop, and is not turned up
  // and down between the reports the canceller left.
  for (let i = 0; i < 12; i++) tick(0.008)
  tick(0.237); tick(0.066); tick(0.287); tick(0.044)
  assert.equal(calls.audio_gain.length, 3, 'down once, and held through the dips')
  assert.deepEqual(calls.audio_gain.at(-1), [0.3])
  tick(0.152)
  assert.ok(calls.stop_speaking.length > h.stops, 'the owner: the reply stops')
  const after = calls.audio_gain.length
  for (let i = 0; i < 10; i++) { clock.t += 0.1; h.due() }
  assert.ok(calls.audio_gain.slice(3).every((g) => g[0] === 1), 'nothing turns a stopped reply down again')
  assert.ok(calls.audio_gain.length <= after + 1)
}
// A reply that ends while it is turned down is turned up as it ends: the host starts each clip at
// full volume, and the module does not rely on it.
{
  const h = await speaking(['speech', 'speak', 'mic_stream', 'audio_gain'])
  const { vm, calls } = h
  h.reports(...Array(20).fill(0.008), 0.3)
  assert.deepEqual(calls.audio_gain, [[0.3]])
  vm.invoke(calls.speak[0][1], { finished: true })
  assert.deepEqual(calls.audio_gain.at(-1), [1], 'turned up as the reply ends')
  for (let i = 0; i < 10; i++) { h.clock.t += 0.1; h.due() }
  assert.equal(calls.audio_gain.length, 2, 'and the timer left over does nothing')
}
// A host that cannot turn a clip down (one from before host.audio_gain) is never asked to.
{
  const h = await speaking()
  h.reports(...Array(20).fill(0.008), 0.3, 0.008, 0.3)
  assert.equal(h.calls.audio_gain.length, 0)
}
// With no echo canceller (the host says so as it opens the microphone) the reply's own sound is
// as loud as a voice: nothing breaks in, and the log says why, once.
{
  const h = await speaking(['speech', 'speak', 'mic_stream', 'audio_gain'])
  h.vm.call('mic', { info: 'echo canceller missing, noise suppressor missing', echo_cancelled: false })
  h.reports(...Array(20).fill(0.05), 0.5, 0.5, 0.5, 0.5)
  assert.equal(h.calls.stop_speaking.length, h.stops)
  assert.equal(h.calls.audio_gain.length, 0)
  assert.equal(h.calls.event.filter((e) => /nothing breaks in on this reply: the microphone has no echo canceller/.test(JSON.stringify(e))).length, 1)
  // The canceller back (another microphone): the next loud voice is the owner.
  h.vm.call('mic', { info: 'echo canceller on, noise suppressor on', echo_cancelled: true })
  h.reports(...Array(20).fill(0.008), 0.5, 0.5, 0.5)
  assert.ok(h.calls.stop_speaking.length > h.stops)
}
// A reply cut off by what was not the owner is said again whole: the same sound does not cut it
// off a second time.
{
  const h = await speaking()
  const { calls, clock } = h
  const reply = [{ id: 'i3', position: 3, from: 'agent', text: 'The plan is to ship the fix tonight and then test it on both devices.', run: 'r1' }]
  h.reports(...Array(15).fill(0.05), 0.3, 0.3, 0.3)
  assert.ok(calls.stop_speaking.length > h.stops)
  h.vm.call('speech', { started: true })
  clock.t += 4; h.fire(4)
  for (let i = 0; i < 4; i++) h.second(false, reply)
  assert.equal(calls.speak.length, 2, 'said again')
  const stops = calls.stop_speaking.length
  h.reports(...Array(15).fill(0.05), 0.3, 0.3, 0.3, 0.3)
  assert.equal(calls.stop_speaking.length, stops, 'and not cut off again')
  assert.ok(calls.event.some((e) => /nothing breaks in on this reply: it was cut off once by what was not the owner/.test(JSON.stringify(e))))
}
// The listen a barge-in opens is the hosted recogniser's, direct or relayed, and it starts with what
// the microphone had already heard (preroll_ms), so the owner's first words, said before the trigger, are sent first
// (2026-12-22, the Fold: "my sentence actually started 'Let me test this by interrupting you'" and
// those words were lost). While the reply plays the microphone shows listening, as it is: the owner
// can speak over it.
// Hands-free through the hosted recogniser on a host with the one microphone, up to a reply being
// said: h.before is how many times the host had been told of the microphone when hands-free began.
async function hostedSpeaking(direct, prefs = {}, opts = {}) {
  const REC = 'jevonsVoiceRecognition', FALLBACK = 'jevonsVoiceFallback'
  const caps = ['speech', 'speech_on_device', 'speech_hosted', 'speech_started', 'speak', 'audio_play', 'mic_stream', ...(direct ? ['speech_direct'] : []), ...(opts.phrases ? ['phrases'] : [])]
  const h = await pad(caps, { [REC]: 'hosted', [FALLBACK]: 'off', jevonsVoiceSource: 'device', ...prefs }, opts)
  const { vm, calls, answer, fire, sheet, clock, capability } = h
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  capability('recognition', { available: true, name: 'Soniox' })
  sheet()
  assert.ok(calls.mic.every((m) => m[0] === false), 'before hands-free nothing asks for the microphone')
  const before = calls.mic.length
  vm.call('act', 'voice.talk.long_press')
  assert.equal(calls.listen.at(-1)[0].hosted, true, 'hands-free listens through the hosted recogniser')
  vm.call('speech', { started: true })
  vm.call('speech', { text: 'what is the plan', final: false, engine: direct ? 'direct' : 'hosted' })
  for (let i = 0; i < 12; i++) fire(0.25)
  vm.call('speech', { text: 'what is the plan', final: true, confirmed: true, engine: direct ? 'direct' : 'hosted' })
  answer(calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)
  fire(0)
  const owner = { id: 'i2', position: 2, from: 'owner', text: 'what is the plan', message_id: 'm2' }
  const read = (running, messages = []) =>
    answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(running, 2 + messages.length, [owner, ...messages]), 200)
  const second = (running, messages) => { clock.t += 1; fire(1); read(running, messages) }
  read(true)
  second(true)
  second(true)
  for (let i = 0; i < 12; i++) fire(0.25)
  const reply = [{ id: 'i3', position: 3, from: 'agent', text: 'The plan is to ship the fix tonight and then test it on both devices.', run: 'r1' }]
  second(false, reply)
  assert.equal(calls.speak.length, 1, 'the reply is being said')
  const reports = (...levels) => { for (const level of levels) { clock.t += 0.1; vm.call('mic', { level }) } }
  return { ...h, before, second, reply, reports }
}
for (const direct of [true, false]) {
  const h = await hostedSpeaking(direct)
  const { vm, calls, fire, sheet, clock, before, reports } = h
  assert.equal(calls.mic[before][0], true, 'the microphone is open from the moment hands-free is on')
  assert.ok(calls.mic.slice(before).every((m) => m[0] === true), 'and has not been closed since: not for the send, not for the reply')
  assert.match(sheet(), /mic_sticky_on/, 'while the reply plays the microphone shows listening, not the dots')
  assert.doesNotMatch(sheet(), /mic_sticky_busy/)
  const stops = calls.stop_speaking.length, listens = calls.listen.length
  reports(...Array(10).fill(0.02), 0.03, 0.15, 0.3, 0.3, 0.3)
  assert.ok(calls.stop_speaking.length > stops, 'the voice stops at once')
  assert.equal(calls.listen.length, listens + 1)
  const asked = calls.listen.at(-1)[0]
  assert.equal(asked.hosted, true, 'the barge-in listen is the hosted recogniser\'s')
  assert.equal(asked.direct, direct ? true : undefined, direct ? 'direct, as every hosted listen here' : 'relayed')
  assert.equal(asked.preroll_ms, 1500, 'and it starts with what the microphone heard before the trigger')
  assert.match(JSON.stringify(calls.event), /barge-in: the owner spoke over the reply.*0\.03,0\.15,0\.3,0\.3\]/, 'the log has the levels the pre-roll spans')
  assert.match(sheet(), /mic_sticky_on/, 'while the listen opens it shows listening: nothing said is lost')
  vm.call('speech', { started: true, preroll_ms: 1500 })
  assert.match(JSON.stringify(calls.event), /barge-in: the listen began with what the microphone had heard.*1500/)
  vm.call('speech', { text: 'let me test this by interrupting you', final: false, engine: direct ? 'direct' : 'hosted' })
  clock.t += 4
  fire(4)
  assert.equal(calls.speak.length, 1, 'the owner\'s words came: the cut reply is not said again')
  assert.match(JSON.stringify(vm.call('state').draft), /let me test this/, 'from the first word')
}
// Barge-in is for hands-free on a host with the capability: a tapped turn's reply, and a host
// without it, are said as before.
{
  // (A host from before the one microphone, with its barge-in watch: never asked for either.)
  const h = await speaking(['speech', 'speak', 'barge_in_v2'])
  assert.equal(h.calls.mic.length, 0, 'a host without mic_stream is not asked for the microphone')
  h.reports(...Array(10).fill(0.05), 0.5, 0.5, 0.5, 0.5)
  assert.equal(h.calls.stop_speaking.length, h.stops)
}

// The reply ends: hands-free listens again at once, with no dead time after the voice (the
// microphone hears through the device's own sound, so there is nothing to wait out). A voice that
// was rising as it ended, not yet for long enough to be taken for the owner, is in what the
// microphone kept, and the listen begins with it.
for (const rising of [false, true]) {
  const h = await hostedSpeaking(true)
  const { vm, calls, fire, reports } = h
  reports(...Array(10).fill(0.02), ...Array(5).fill(0.03), ...(rising ? [0.3, 0.3] : []))
  const listens = calls.listen.length
  // (One may be left from the send before the reply: it opens nothing once the turn has moved on.)
  const waits = () => calls.after.filter((t) => t && t[0] === 0.7).length
  const waiting = waits()
  vm.invoke(calls.speak.at(-1)[1], { finished: true })
  assert.equal(waits(), waiting, 'nothing waits 0.7 s for the voice to die away')
  fire(0)
  assert.equal(calls.listen.length, listens + 1, 'it listens again at once')
  assert.equal(calls.listen.at(-1)[0].preroll_ms, rising ? 1500 : undefined, rising ? 'from before the voice that was rising' : 'from now: nobody was speaking')
  assert.equal(calls.listen.at(-1)[0].wait, true)
  assert.equal(calls.mic.at(-1)[0], true)
}
// A host without the one microphone has one side at a time, as before: it waits for its own voice
// to die away before it listens.
{
  const h = await speaking(['speech', 'speak'])
  h.vm.invoke(h.calls.speak.at(-1)[1], { finished: true })
  assert.ok(h.calls.after.some((t) => t && t[0] === 0.7))
  assert.equal(h.calls.mic.length, 0)
}
// An alert that falls due while hands-free listens and has heard nothing plays over the open
// microphone: it does not close it, and the listen goes on.
{
  const h = await hostedSpeaking(true)
  const { vm, calls, fire } = h
  vm.invoke(calls.speak.at(-1)[1], { finished: true })
  fire(0)
  assert.equal(vm.call('listening'), true)
  const listens = calls.listen.length, plays = calls.play_audio.length
  vm.call('alert')
  fire(0)
  assert.equal(calls.play_audio.length, plays + 1, 'the alert sounds')
  assert.equal(calls.play_audio.at(-1)[0].filename, 'alert.wav')
  assert.equal(vm.call('listening'), true, 'and the microphone stays the owner\'s')
  assert.equal(calls.listen.length, listens, 'the listen was not closed and opened for it')
  assert.ok(!calls.event.some((e) => /an alert was due/.test(JSON.stringify(e))))
}
// Hands-free off: the host is told to close the microphone in the same moment.
{
  const h = await hostedSpeaking(true)
  h.vm.call('act', 'voice.talk.long_press')
  assert.equal(h.calls.mic.at(-1)[0], false, 'the microphone closes with hands-free')
}
// After a turn is sent the next listen waits as it does on any host (the sent tone, then a moment),
// though the microphone stays open: an answer that is ready at once is said first, not held back
// behind a listen opened in that instant, and a noisy room opens no connection only to close it for
// the reply (cv 8401: handsfree_quiet_journey.py's car made four connections where three are due).
{
  const REC = 'jevonsVoiceRecognition', FALLBACK = 'jevonsVoiceFallback'
  const caps = ['speech', 'speech_on_device', 'speech_hosted', 'speech_started', 'speak', 'audio_play', 'speech_direct', 'mic_stream']
  const { vm, calls, answer, fire, sheet, clock, capability } = await pad(caps, { [REC]: 'hosted', [FALLBACK]: 'off', jevonsVoiceSource: 'device' })
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  capability('recognition', { available: true, name: 'Soniox' })
  sheet()
  vm.call('act', 'voice.talk.long_press')
  vm.call('speech', { started: true })
  vm.call('speech', { text: 'what is the plan', final: false, engine: 'direct' })
  for (let i = 0; i < 12; i++) fire(0.25)
  vm.call('speech', { text: 'what is the plan', final: true, confirmed: true, engine: 'direct' })
  answer(calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)
  fire(0)
  assert.equal(calls.mic.at(-1)[0], true, 'the microphone is still open after the send')
  assert.equal(calls.listen.length, 1, 'no listen opens in the instant a turn is sent')
  assert.equal(vm.call('listening'), false)
  // The answer is ready within the moment: it is said, and nothing was opened to be closed for it.
  const owner = { id: 'i2', position: 2, from: 'owner', text: 'what is the plan', message_id: 'm2' }
  const reply = { id: 'i3', position: 3, from: 'agent', text: 'The plan is to ship the fix tonight.', run: 'r1' }
  answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, 3, [owner, reply]), 200)
  assert.equal(calls.speak.length, 1, 'an answer that is ready at once is said at once')
  assert.equal(calls.listen.length, 1, 'and no listen was opened only to be closed for it')
}
// The Mac takes dictation (macmic.go): the open microphone is closed for as long as it does, a
// reply being said included, and opens again by itself when the Mac has stopped.
{
  const h = await hostedSpeaking(true)
  assert.equal(h.calls.mic.at(-1)[0], true)
  h.capability('listening', { available: false, reason: 'Mac dictation', app: 'Wispr Flow' })
  h.fire(0)
  assert.equal(h.calls.mic.at(-1)[0], false, 'the microphone closes while the Mac takes dictation')
  h.capability('listening', { available: true })
  h.clock.t += 1
  h.fire(1)
  assert.equal(h.calls.mic.at(-1)[0], true, 'and opens again once the Mac has stopped')
}
// Sound going to Bluetooth: the microphone stays open through a reply there too (the owner,
// 2026-12-23: call-quality sound during replies is accepted), unless this device's setting says
// not to, in which case it closes for the reply, the owner cannot break in, and it opens after.
for (const through of [true, false]) {
  const audio = { now: { outputs: [{ type: 'builtin_speaker', sink: true }, { type: 'bluetooth_a2dp', sink: true }] } }
  const h = await hostedSpeaking(true, through ? {} : { jevonsVoiceMicOverBluetooth: false }, { audio })
  const { vm, calls, fire, sheet, reports } = h
  assert.equal(calls.mic.at(-1)[0], through, through ? 'open through the reply on earbuds' : 'closed for the reply on earbuds, as set')
  if (through) assert.match(sheet(), /mic_sticky_on/)
  else assert.doesNotMatch(sheet(), /mic_sticky_on/, 'and the ring does not say it listens')
  const stops = calls.stop_speaking.length
  reports(...Array(10).fill(0.02), 0.3, 0.3, 0.3)
  assert.equal(calls.stop_speaking.length > stops, through, through ? 'the owner breaks in' : 'nothing listens for the owner')
  if (!through) {
    vm.invoke(calls.speak.at(-1)[1], { finished: true })
    fire(0)
    assert.equal(calls.mic.at(-1)[0], true, 'it opens again after the reply')
    assert.equal(vm.call('listening'), true)
  }
}
// The plain microphone, as set (jevonsVoiceMicRaw): no echo canceller, so one side at a time. The
// host is never asked to hold it open, and is told each listen is to be plain.
{
  const h = await hostedSpeaking(true, { jevonsVoiceMicRaw: true })
  const { calls, reports } = h
  assert.ok(calls.mic.length > 0 && calls.mic.every((m) => m[0] === false && m[1].raw === true))
  const stops = calls.stop_speaking.length
  reports(...Array(10).fill(0.02), 0.3, 0.3, 0.3)
  assert.equal(calls.stop_speaking.length, stops)
  h.vm.invoke(calls.speak.at(-1)[1], { finished: true })
  assert.ok(calls.after.some((t) => t && t[0] === 0.7), 'and it waits for its own voice to die away')
}

// The owner's speech comes first, from its first sound and not its first word (2026-12-22: a reply
// cut the owner off four seconds into a sentence of which no word had come back). The microphone's
// level says a voice has begun: nothing closes the microphone until it has been quiet for two
// seconds, and never once words are there.
{
  const { vm, calls, second, fire } = await handsFreeSent('what is the plan')
  for (let i = 0; i < 10; i++) second(true)
  for (let i = 0; i < 12; i++) fire(0.25) // three quiet seconds on the open microphone
  assert.equal(vm.call('listening'), true)
  const level = (...levels) => { for (const l of levels) vm.call('level', { level: l }) }
  const reply = [{ id: 'i3', position: 3, from: 'agent', text: 'The plan, at last.', run: 'r1' }]
  level(0.03, 0.03, 0.03)
  level(0.3, 0.35) // the owner begins to speak; no word is back
  second(false, reply)
  assert.equal(calls.speak.length, 0, 'a reply does not start over a voice that has begun')
  assert.equal(vm.call('listening'), true, 'and the microphone stays open')
  level(0.3, 0.3)
  second(false, reply)
  assert.equal(calls.speak.length, 0)
  // An alert that is due waits as well: it is shown, not sounded over the owner.
  const plays = calls.play_audio.length
  vm.call('alert')
  fire(0)
  assert.equal(calls.play_audio.length, plays, 'nor does an alert close the microphone on a voice')
  assert.equal(vm.call('listening'), true)
  // The words arrive: from here they hold the microphone, as they always have.
  vm.call('speech', { text: 'and another thing', final: false })
  second(false, reply)
  second(false, reply)
  second(false, reply)
  assert.equal(calls.speak.length, 0, 'a dictation under way is never ended by a reply')
  assert.equal(vm.call('state').draft, 'and another thing')
  assert.ok(!calls.event.some((e) => /a voice was about to speak/.test(JSON.stringify(e))))
}
// A sound that was not the owner (a door, a cough that became no word): two quiet seconds after it
// the reply is said.
{
  const { vm, calls, second, fire } = await handsFreeSent('what is the plan')
  for (let i = 0; i < 10; i++) second(true)
  for (let i = 0; i < 12; i++) fire(0.25)
  const level = (...levels) => { for (const l of levels) vm.call('level', { level: l }) }
  const reply = [{ id: 'i3', position: 3, from: 'agent', text: 'The plan, at last.', run: 'r1' }]
  level(0.03, 0.03, 0.4, 0.4, 0.03)
  second(false, reply)
  assert.equal(calls.speak.length, 0, 'within two seconds of the sound it waits')
  level(0.03, 0.03)
  second(false, reply)
  assert.equal(calls.speak.length, 1, 'two quiet seconds later it is said')
}
// A road or a radio is loud for as long as it likes and is no word: a reply waits behind it for
// eight seconds, not for ever.
{
  const { vm, calls, second, fire } = await handsFreeSent('what is the plan')
  for (let i = 0; i < 10; i++) second(true)
  for (let i = 0; i < 12; i++) fire(0.25)
  const level = (...levels) => { for (const l of levels) vm.call('level', { level: l }) }
  const reply = [{ id: 'i3', position: 3, from: 'agent', text: 'The plan, at last.', run: 'r1' }]
  level(0.03, 0.03)
  let waited = 0
  while (calls.speak.length === 0 && waited < 20) {
    level(0.4, 0.5, 0.4)
    second(false, reply)
    waited++
  }
  assert.equal(calls.speak.length, 1, 'noise with no words does not hold a reply back for good')
  assert.ok(waited >= 7 && waited <= 9, 'it waited about eight seconds: ' + waited)
}

// A reply that lands while the owner is mid-sentence, after the microphone reopened: it waits for
// the end of their turn and is not lost; the new turn is sent first, and the reply is said after it
// (it landed after they began composing, so their message does not overtake it).
{
  const { vm, calls, second, fire, posts, answer, clock, rows } = await handsFreeSent('status please')
  for (let i = 0; i < 10; i++) second(true)
  assert.equal(vm.call('listening'), true)
  vm.call('speech', { text: 'and another thing about', final: false })
  second(false, [{ id: 'i3', position: 3, from: 'agent', text: 'The status, finally.', run: 'r1' }])
  assert.equal(calls.speak.length, 0, 'never over the owner speaking')
  vm.call('speech', { text: 'and another thing about the deploy', final: false })
  for (let i = 0; i < 12; i++) fire(0.25)
  vm.call('speech', { text: 'and another thing about the deploy', final: true })
  assert.equal(posts(), 2, 'their sentence is a turn of its own')
  assert.equal(calls.speak.length, 1, 'the reply held back is said after it, not lost')
  assert.equal(calls.speak[0][0].text, 'The status, finally.')
  vm.invoke(calls.speak[0][1], { finished: true })
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'i3'")[0].state, 'spoken')
}

// A send that has not landed (the daemon is slow to take it): the same bound, from the send.
{
  const h = await pad(['speech', 'speak'])
  const { vm, calls, answer, fire, sheet, hear, clock } = h
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('act', 'voice.talk.long_press')
  hear('is anyone there')
  for (let i = 0; i < 12; i++) fire(0.25)
  vm.call('speech', { text: '', final: true })
  // The send is never answered, and the page never shows it.
  for (let i = 0; i < 12; i++) {
    clock.t += 1
    fire(1)
    answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(true, 1, []), 200)
  }
  assert.equal(vm.call('listening'), true, 'a send in flight does not shut the owner out either')
}

// A voice whose end is never reported: after SPEAK_LIMIT it is taken as failed, and the microphone
// is back; the reply is tried once more, as any failed voice's is.
{
  const { vm, calls, answer, fire, second, clock, sheet, rows } = await handsFreeSent('say something long')
  // (The microphone is open while the agent works: the reply waits for two quiet seconds on it.)
  second(true)
  second(true)
  for (let i = 0; i < 12; i++) fire(0.25)
  second(false, [{ id: 'i3', position: 3, from: 'agent', text: 'Something long.', run: 'r1' }])
  assert.equal(calls.speak.length, 1)
  assert.match(sheet(), /Speaking/)
  // The host never calls back. Ordinary time passes and nothing is stuck yet.
  clock.t += 100
  assert.equal(vm.call('phase'), 'speaking')
  clock.t += 25
  fire(120)
  assert.equal(vm.call('phase'), 'idle', 'the voice is taken as failed')
  assert.ok(calls.stop_speaking.length >= 1)
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'i3'")[0]?.state, undefined, 'and the reply is tried again')
  // A late callback from the host is of no account.
  vm.invoke(calls.speak[0][1], { finished: true })
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'i3'")[0]?.state, undefined)
}
// The hosted voice: the owner sets it on the Mac; a pad's only choice is whether to use it. It
// is offered only while the daemon can use it, a reply is named and never sent as text, and a
// failed clip never switches the owner’s chosen output to local speech.
{
  const { vm, calls, answer, fire, sheet, hear, tapSend, clock, rows, capability } = await pad(['speech', 'speak', 'audio_play'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  capability('speech', { available: false, reason: 'the hosted voice is off' })
  vm.call('act', 'voice.settings')
  assert.match(sheet(), /Hosted voice: the hosted voice is off/)
  assert.doesNotMatch(sheet(), /voice\.source\.hosted/)
  vm.call('act', 'voice.source.hosted')
  capability('speech', { available: true, name: 'Google Charon' })
  assert.match(sheet(), /Google Charon/)
  const before = calls.request.length
  vm.call('act', 'voice.source.hosted')
  assert.equal(calls.request.length, before, 'choosing the hosted voice asks the daemon for nothing')
  vm.call('act', 'voice.settings')
  assert.ok(!calls.request.some((r) => r[1] === '/v1/speech/select'))
  assert.ok(!calls.request.some((r) => r[1] === '/v1/speech' && (r[2].text !== undefined || r[2].sample !== undefined)))

  // A spoken turn: the reply is named to the daemon by thread and item id; no text is sent.
  vm.call('rebind', 'thread-jevons')
  vm.call('act', 'voice.talk')
  hear('how are we doing')
  tapSend()
  answer(calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)
  fire(0)
  answer(calls.request.length - 1, true, page(false, 3, [
    { id: 'i2', position: 2, from: 'owner', text: 'how are we doing', message_id: 'm2' },
    { id: 'i3', position: 3, from: 'agent', text: 'All is **well**.\n\nDetail.', message_id: 'm3' } ]), 200)
  const said = calls.request.at(-1)
  assert.deepEqual(said.slice(0, 3), ['POST', '/v1/speech', { thread: 'thread-jevons', message: 'i3' }], 'a reply is named by its item id, never sent as text')
  assert.match(sheet(), /Speaking/)

  // Leave the hosted selection intact even after a server failure. The reply is tried once more,
  // then given up (in the log; never on screen).
  const spoken = calls.speak.length
  vm.invoke(said[3], false, 'the hosted voice is off', 503)
  assert.doesNotMatch(String(vm.call("toast") ?? ''), /hosted reply/)
  assert.equal(calls.speak.length, spoken)
  assert.doesNotMatch(sheet(), /Speaking/)
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'i3'")[0]?.state, undefined)
  clock.t += 6
  fire(1)
  answer(lastRead(calls), true, page(false, 3, []), 200)
  const retry = calls.request.at(-1)
  assert.deepEqual(retry.slice(0, 3), ['POST', '/v1/speech', { thread: 'thread-jevons', message: 'i3' }], 'tried again')
  vm.invoke(retry[3], false, 'the hosted voice is off', 503)
  assert.equal(calls.speak.length, spoken, 'never in the device voice instead')
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'i3'")[0].state, 'skipped')
  assert.doesNotMatch(sheet(), /not spoken/)

  // The next reply: the inline clip is played, once.
  vm.call('act', 'voice.talk')
  hear('and now')
  tapSend()
  answer(calls.request.length - 1, true, { message_id: 'm4', delivery: 'started' }, 200)
  fire(0)
  answer(calls.request.length - 1, true, page(false, 5, [
    { id: 'i4', position: 4, from: 'owner', text: 'and now', message_id: 'm4' },
    { id: 'i5', position: 5, from: 'agent', text: 'Still well.' } ]), 200)
  const next = calls.request.at(-1)
  assert.deepEqual(next[2], { thread: 'thread-jevons', message: 'i5' })
  const plays = calls.play_audio.length
  vm.invoke(next[3], true, { data: 'YWJj', mime: 'audio/mpeg', filename: 'reply.mp3' }, 200)
  assert.equal(calls.play_audio.length, plays + 1)
  assert.deepEqual(calls.play_audio.at(-1)[0], { data: 'YWJj', mime: 'audio/mpeg', filename: 'reply.mp3' })
  vm.invoke(calls.play_audio.at(-1)[1], { finished: true })

  // The daemon declines (422 no spoken paragraph, 409 the conversation changed, 403, 404):
  // nothing is said at all, by the service or by this device, and the reply is marked skipped,
  // with the daemon's reason, so the status line says so (review of 33828c042).
  let at = 6
  for (const code of [422, 403, 404, 409]) {
    vm.call('act', 'voice.talk')
    hear('again ' + code)
    tapSend()
    answer(calls.request.length - 1, true, { message_id: 'm' + at, delivery: 'started' }, 200)
    fire(0)
    answer(calls.request.length - 1, true, page(false, at + 1, [
      { id: 'i' + at, position: at, from: 'owner', text: 'again ' + code, message_id: 'm' + at },
      { id: 'i' + (at + 1), position: at + 1, from: 'agent', text: 'Reply ' + code }]), 200)
    const ask = calls.request.at(-1)
    assert.equal(ask[1], '/v1/speech')
    const spokeBefore = calls.speak.length, playedBefore = calls.play_audio.length
    vm.invoke(ask[3], false, 'declined', code)
    assert.equal(calls.speak.length, spokeBefore, code + ': the device does not read it either')
    assert.equal(calls.play_audio.length, playedBefore)
    assert.doesNotMatch(sheet(), /Speaking/)
    const [row] = rows('SELECT state, why FROM reply_voice WHERE message_id = ?', ['i' + (at + 1)])
    assert.equal(row.state, 'skipped', code + ': given up, with its reason in the row')
    assert.match(row.why, new RegExp('declined it \\(' + code))
    assert.doesNotMatch(sheet(), /not spoken/)
    assert.ok(!sheet().includes(row.why), 'the reason is metadata, never on screen')
    at += 2
  }
}

// Earbuds fade in after a quiet spell, and took a reply's first word (2026-12-22, the owner: "your
// replies start quiet, and I almost missed the first word"; never without them). A reply to
// Bluetooth leads with an inaudible lead-in; one to the phone's own speaker starts at once.
{
  const audio = { now: { outputs: [{ type: 'builtin_speaker', sink: true }] } }
  const { vm, calls, answer, fire, sheet, clock } = await pad(['speech', 'speak'], {}, { audio })
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('act', 'voice.talk.long_press')
  const read = (at, text) => { fire(1); answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, at, [{ id: 'i' + at, position: at, from: 'agent', text }]), 200) }
  const said = (at, text) => {
    read(at, text)
    for (let i = 0; i < 8; i++) fire(0.25)
    fire(1)
    answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, at, []), 200)
    const spoken = calls.speak.at(-1)
    assert.equal(spoken[0].text, text)
    vm.invoke(spoken[1], { finished: true })
    clock.t += 1
    fire(0.7)
    assert.equal(vm.call('listening'), true)
    return spoken[0]
  }
  assert.equal(said(2, 'On the speaker.').lead, undefined, 'no delay where none is needed')
  audio.now = { outputs: [{ type: 'builtin_speaker', sink: true }, { type: 'bluetooth_a2dp', sink: true }] }
  assert.equal(said(3, 'In the earbuds.').lead, 0.5, 'the earbuds wake on the lead-in, not the first word')
}

// The microphone and the device's sound never overlap.
{
  const { vm, calls, answer, fire, sheet, hear, rows } = await pad(['speech', 'speech_on_device', 'speak', 'audio_play', 'voices'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.invoke(calls.voices[0][0], { language: 'en-AU', voices: [{ id: 'karen', name: 'Karen', language: 'en-AU', quality: 'compact', usual: true }] })

  // Trying a voice while dictating: the microphone closes first, the words stay in the draft
  // unsent, and what the recogniser says afterwards is dropped.
  vm.call('act', 'voice.talk')
  hear('half a thought')
  const posts = () => calls.request.filter((r) => r[1] === 'owner_message').length
  const sentBefore = posts(), stopsBefore = calls.stop_listening.length
  vm.call('act', 'voice.settings')
  vm.call('act', 'voice.test.1')
  assert.equal(calls.stop_listening.length, stopsBefore + 1, 'the microphone closes before the voice starts')
  assert.deepEqual(calls.stop_listening.at(-1), [{ now: true }], 'at once, its tail dropped')
  assert.equal(vm.call('listening'), false)
  assert.equal(calls.speak.at(-1)[0].voice, 'karen')
  vm.call('speech', { text: 'and the rest', final: true })
  assert.equal(posts(), sentBefore, 'a result after the microphone closed is not sent')
  assert.equal(vm.call('state').draft, 'half a thought')

  // Opening the microphone stops whatever is sounding, first.
  const quietBefore = calls.stop_speaking.length, audioBefore = calls.stop_audio.length
  vm.call('act', 'voice.talk')
  assert.equal(calls.stop_speaking.length, quietBefore + 1)
  assert.equal(calls.stop_audio.length, audioBefore + 1)
  assert.equal(vm.call('listening'), true)

  // The sent cue's sound never plays while the microphone is open.
  const cues = calls.play_audio.length
  vm.call('act', 'voice.cue.on')
  assert.equal(calls.play_audio.length, cues)

  // The chat leaves its conversation: the dictation ends without sending, is not taken up
  // again, and its late result goes nowhere.
  vm.call('abandon')
  assert.equal(vm.call('listening'), false)
  vm.call('speech', { text: 'for the old thread', final: true })
  for (let i = 0; i < 8; i++) { try { fire(0.3) } catch {} }
  assert.equal(posts(), sentBefore)
  assert.equal(vm.call('listening'), false, 'an abandoned dictation is not resumed')

  // Words dictated for one conversation are not sent to another, even without abandon.
  vm.call('act', 'chat.draft', '')
  vm.call('act', 'voice.talk')
  hear('meant for the first')
  vm.call('rebind', 'another-thread')
  vm.call('act', 'voice.talk')
  vm.call('speech', { text: '', final: true })
  assert.equal(posts(), sentBefore)
  assert.ok(calls.event.some((e) => /the conversation changed, not sent/.test(JSON.stringify(e))))
  assert.equal(rows("SELECT text FROM thread_draft WHERE thread_id = 'thread-jevons'")[0].text, 'meant for the first', 'the words stay with the first')
  assert.equal(vm.call('state').draft, '')

  // Closing the sheet stops the microphone, the voice and any clip.
  vm.call('act', 'voice.talk')
  const s1 = calls.stop_listening.length, s2 = calls.stop_speaking.length, s3 = calls.stop_audio.length
  vm.call('act', 'chat.close')
  assert.ok(calls.stop_listening.length > s1 && calls.stop_speaking.length > s2 && calls.stop_audio.length > s3)
}

// A pad where the owner has chosen nothing takes the hosted voice while the daemon has one, and
// its own when it has not; "This device" chosen in the settings wins.
{
  const { vm, calls, answer, fire, sheet, hear, tapSend, clock, capability } = await pad(['speech', 'speak', 'audio_play'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  capability('speech', { available: false, reason: 'the hosted voice is off' })
  vm.call('rebind', 'thread-jevons')
  let at = 2
  const turn = (words, reply) => {
    vm.call('act', 'voice.talk')
    hear(words)
    tapSend()
    answer(calls.request.findLastIndex((r) => r[1] === 'owner_message'), true, { message_id: 'm' + at, delivery: 'started' }, 200)
    fire(0)
    answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, at + 1, [
      { id: 'i' + at, position: at, from: 'owner', text: words, message_id: 'm' + at },
      { id: 'i' + (at + 1), position: at + 1, from: 'agent', text: reply }]), 200)
    at += 2
  }
  turn('first', 'Off, so the device says this.')
  assert.equal(calls.speak.at(-1)[0].text, 'Off, so the device says this.')
  vm.invoke(calls.speak.at(-1)[1], { finished: true })

  // The owner turns it on at the Mac: within half a minute the pad knows, with no tap.
  clock.t += 31
  fire(1)
  answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, at - 1, []), 200)
  capability('speech', { available: true, name: 'Google Charon' })
  const spoke = calls.speak.length
  turn('second', 'On, so the service says this.')
  assert.equal(calls.request.at(-1)[1], '/v1/speech')
  assert.equal(calls.speak.length, spoke)
  vm.invoke(calls.request.at(-1)[3], true, { data: 'YWJj', mime: 'audio/mpeg', filename: 'reply.mp3' }, 200)
  vm.invoke(calls.play_audio.at(-1)[1], { finished: true })

  // "This device", chosen, wins while the hosted voice is available.
  vm.call('act', 'voice.settings')
  vm.call('act', 'voice.source.device')
  vm.invoke(calls.speak.at(-1)[1], { finished: true })
  vm.call('act', 'voice.settings')
  const asks = calls.request.filter((r) => r[1] === '/v1/speech').length
  turn('third', 'Chosen, so the device says this.')
  assert.equal(calls.request.filter((r) => r[1] === '/v1/speech').length, asks)
  assert.equal(calls.speak.at(-1)[0].text, 'Chosen, so the device says this.')
}

// The hosted voice stays the voice the owner hears through a cold start before the Mac's speech row
// has come, and while the Mac restarts: neither is the service saying it has none (2026-12-18,
// replies were on the device's voice all morning). A hosted reply that fails is said in the
// device's voice that once, the owner is told once, and the next reply tries the hosted voice
// again. A reply the service declines to have read is not shown as a failure on either voice.
{
  const { vm, calls, answer, fire, sheet, hear, tapSend, clock, daemonWords, capability } = await pad(['speech', 'speak', 'audio_play'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  // No speech row has come yet.
  vm.call('rebind', 'thread-jevons')
  let at = 2
  const turn = (words, reply) => {
    vm.call('act', 'voice.talk')
    hear(words)
    tapSend()
    answer(calls.request.findLastIndex((r) => r[1] === 'owner_message'), true, { message_id: 'm' + at, delivery: 'started' }, 200)
    fire(0)
    answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, at + 1, [
      { id: 'i' + at, position: at, from: 'owner', text: words, message_id: 'm' + at },
      { id: 'i' + (at + 1), position: at + 1, from: 'agent', text: reply }]), 200)
    at += 2
  }
  const spoke = calls.speak.length
  turn('first', 'Unknown, so the hosted voice is tried.')
  assert.equal(calls.request.at(-1)[1], '/v1/speech', 'no speech row yet does not put replies on the device voice')
  assert.equal(calls.speak.length, spoke)
  vm.invoke(calls.request.at(-1)[3], true, { data: 'YWJj', mime: 'audio/mpeg', filename: 'reply.mp3' }, 200)
  vm.invoke(calls.play_audio.at(-1)[1], { finished: true })

  // The row comes; the Mac then restarts, and the row stands as it was.
  clock.t += 31
  fire(1)
  answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, at - 1, []), 200)
  capability('speech', { available: true, name: 'Google Charon' })
  clock.t += 31
  fire(1)
  answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, at - 1, []), 200)
  turn('second', 'Still the hosted voice.')
  assert.equal(calls.request.at(-1)[1], '/v1/speech', 'a restart of the Mac does not switch voices')

  // That reply's clip fails: it is said in the device's voice now, and the owner is told once.
  vm.invoke(calls.request.at(-1)[3], false, 'Hosted speech is unavailable.', 503)
  assert.equal(calls.speak.at(-1)[0].text, 'Still the hosted voice.', 'the reply is heard, in the device voice')
  assert.doesNotMatch(String(vm.call('toast') ?? ''), /Cloud voice unavailable/, 'which voice spoke is never shown')
  vm.invoke(calls.speak.at(-1)[1], { finished: true })
  const told = vm.call('toast')

  // The next reply tries the hosted voice again, and its success ends the fallback.
  turn('third', 'Back on the hosted voice.')
  assert.equal(calls.request.at(-1)[1], '/v1/speech')
  vm.invoke(calls.request.at(-1)[3], true, { data: 'YWJj', mime: 'audio/mpeg', filename: 'reply.mp3' }, 200)
  vm.invoke(calls.play_audio.at(-1)[1], { finished: true })
  assert.equal(vm.call('toast'), told, 'nothing more is shown')

  // Google's per-minute limit (the review, 2026-12-22): the relay answers the Mac's sentence for
  // the state. The reply is said in the device's voice, and the owner is shown that sentence on
  // the first refusal, as the Mac words it, once until the hosted voice speaks again.
  const capped = 'Google speech is paused: Google is limiting how often it is asked. It tries again by itself at 22:16. Typing still works.'
  turn('capped', 'Capped, so the device says this.')
  vm.invoke(calls.request.at(-1)[3], false, { reason: capped }, 503)
  assert.equal(calls.speak.at(-1)[0].text, 'Capped, so the device says this.', 'the reply is heard')
  assert.equal(vm.call('toast'), capped, 'the state is shown on the first refusal')
  vm.invoke(calls.speak.at(-1)[1], { finished: true })
  const shownCaps = vm.call('toasts')
  turn('capped again', 'Still capped.')
  vm.invoke(calls.request.at(-1)[3], false, { reason: capped }, 503)
  vm.invoke(calls.speak.at(-1)[1], { finished: true })
  assert.equal(vm.call('toasts'), shownCaps, 'shown once while it lasts')
  turn('uncapped', 'Back again.')
  vm.invoke(calls.request.at(-1)[3], true, { data: 'YWJj', mime: 'audio/mpeg', filename: 'reply.mp3' }, 200)
  vm.invoke(calls.play_audio.at(-1)[1], { finished: true })
  turn('capped later', 'Capped once more.')
  vm.invoke(calls.request.at(-1)[3], false, { reason: capped }, 503)
  vm.invoke(calls.speak.at(-1)[1], { finished: true })
  assert.equal(vm.call('toasts'), shownCaps + 1, 'a new stop is shown again')

  // The month's speech budget spent, from the status (a stop has back_at): the device's voice
  // speaks, and the owner is shown why, once.
  clock.t += 31
  fire(1)
  answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, at - 1, []), 200)
  const spent = "This month's US$10 Google speech budget is spent."
  capability('speech', { available: false, reason: spent, back_at: 1e10 })
  turn('spent', 'Spent, so the device says this.')
  assert.equal(calls.speak.at(-1)[0].text, 'Spent, so the device says this.')
  assert.equal(vm.call('toast'), spent)
  vm.invoke(calls.speak.at(-1)[1], { finished: true })

  // The service answers that it has no hosted voice: the device's voice speaks, and the owner
  // is told once. A reply the service then declines (422) is not shown as a failure.
  clock.t += 31
  fire(1)
  answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, at - 1, []), 200)
  capability('speech', { available: false, reason: 'Hosted speech is not configured' })
  turn('fourth', 'Off, so the device says this.')
  assert.equal(calls.speak.at(-1)[0].text, 'Off, so the device says this.')
  assert.doesNotMatch(String(vm.call('toast') ?? ''), /Cloud voice unavailable/)
  vm.invoke(calls.speak.at(-1)[1], { finished: true })
  daemonWords.text = () => null
  daemonWords.status = 422
  const toastBefore = vm.call('toast')
  const n = calls.speak.length
  turn('fifth', 'Declined by the service.')
  assert.equal(calls.words.at(-1)[2].message, 'i' + (at - 1))
  assert.equal(calls.speak.length, n, 'a declined reply is not read')
  assert.equal(vm.call('toast'), toastBefore, 'a decline is not shown as a failure')
  daemonWords.text = undefined
  daemonWords.status = undefined
}

// While the hosted voice is in use the gear lists its voices, by accent: one to hear, one to
// keep; the pad keeps only the voice's id, as its setting row, and never turns the hosted voice
// on or off.
{
  const { vm, calls, answer, fire, sheet, hear, tapSend, clock, capability, rows } = await pad(['speech', 'speak', 'audio_play'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  capability('speech', { available: true, name: 'Google Charon', voice: 'au-charon', voice_scope: 'all pads' })
  capability('voices', { voices: [
    { id: 'au-charon', name: 'Charon', accent: 'Australian', gender: 'male' },
    { id: 'au-kore', name: 'Kore', accent: 'Australian', gender: 'female' },
    { id: 'gb-puck', name: 'Puck', accent: 'British', gender: 'male' } ] })
  vm.call('act', 'voice.settings')
  // The settings name the voice in one row; the list is a page of its own behind it.
  assert.match(sheet(), /Google Charon  ›/)
  assert.doesNotMatch(sheet(), /Kore/)
  vm.call('act', 'voice.voices')
  const shown = sheet()
  assert.match(shown, /Voice, for all pads/)
  assert.ok(shown.indexOf('Australian') < shown.indexOf('Kore') && shown.indexOf('Kore') < shown.indexOf('British') && shown.indexOf('British') < shown.indexOf('Puck'))
  // Hearing one and keeping one leave the sheet the same shape (only texts change), so a host
  // that rebuilds on a change of shape keeps the list where the owner scrolled it.
  const shape = () => JSON.stringify(vm.call('sheet'), (k, v) => (k === 'text' || k === 'value' || k === 'disabled' ? undefined : v))
  const before = shape()
  // Hear one: the daemon's sample, by voice id only; its clip is played.
  vm.call('act', 'voice.htest.3')
  assert.equal(shape(), before, 'trying a voice changes nothing on the sheet')
  assert.deepEqual(calls.request.at(-1).slice(0, 3), ['POST', '/v1/speech/sample', { voice: 'gb-puck' }])
  vm.invoke(calls.request.at(-1)[3], true, { data: 'YWJj', mime: 'audio/mpeg', filename: 'reply.mp3' }, 200)
  assert.deepEqual(calls.play_audio.at(-1)[0], { data: 'YWJj', mime: 'audio/mpeg', filename: 'reply.mp3' })
  vm.invoke(calls.play_audio.at(-1)[1], { finished: true })
  // Asked too fast: nothing plays, the owner is told so in the Mac's words (not in the sheet),
  // and the next tap goes through.
  const plays = calls.play_audio.length
  vm.call('act', 'voice.htest.2')
  vm.invoke(calls.request.at(-1)[3], false, 'a sample was asked for a moment ago', 429)
  assert.equal(calls.play_audio.length, plays)
  assert.equal(vm.call('toast'), 'a sample was asked for a moment ago')
  assert.doesNotMatch(sheet(), /moment ago|Speaking/)
  // Google's limit: nothing plays, and the owner is shown the Mac's sentence - on every tap
  // that is turned away, not once (2026-12-23: voices tried in Settings stopped playing and
  // only the first tap said why).
  const capped = 'Google speech is paused: Google is limiting how often it is asked. It tries again by itself at 22:16. Typing still works.'
  for (const voiceTap of ['voice.htest.2', 'voice.htest.3', 'voice.htest.2']) {
    const shown = vm.call('toasts')
    vm.call('act', voiceTap)
    vm.invoke(calls.request.at(-1)[3], false, { reason: capped }, 503)
    assert.equal(calls.play_audio.length, plays)
    assert.equal(vm.call('toast'), capped)
    assert.equal(vm.call('toasts'), shown + 1, 'each refused tap says why')
  }
  // Keep one: only the id is kept, as this pad's setting row, and it is marked at once.
  const asked = calls.request.length
  vm.call('act', 'voice.hpick.3')
  assert.equal(calls.request.length, asked, 'keeping a voice asks the Mac for nothing')
  assert.equal(rows("SELECT value FROM setting WHERE name = 'jevonsVoiceHosted'")[0]?.value, '"gb-puck"')
  assert.match(sheet(), /"voiceCurrent"[^}]*Puck|Puck[^}]*"voiceCurrent"/, 'the voice chosen is named at the top before the Mac has it')
  // The Mac adopts it, and its speech row names it.
  capability('speech', { available: true, name: 'Google Puck', voice: 'gb-puck', voice_scope: 'all pads' })
  assert.match(sheet(), /"voiceCurrent"[^}]*Google Puck|Google Puck[^}]*"voiceCurrent"/, 'the voice in use is named at the top')
  assert.equal(shape(), before, 'keeping a voice moves the mark and nothing else')
  assert.match(sheet(), /"id":"voiceHostedMark.3","text":"✓"|"text":"✓","id":"voiceHostedMark.3"|voiceHostedMark\.3[^}]*✓|✓[^}]*voiceHostedMark\.3/)
  assert.ok(!calls.request.some((r) => r[1] === '/v1/speech/select' || r[1] === '/v1/speech/use'))
  // The filter: one gender only.
  vm.call('act', 'voice.gender.female')
  assert.match(sheet(), /Kore/)
  assert.doesNotMatch(sheet(), /"Puck"|"Charon"/)
  vm.call('act', 'voice.gender.all')
  // Back to the settings: one scrolling region, recognition first, the voice row last.
  vm.call('act', 'voice.voices.back')
  const gear = sheet()
  assert.match(gear, /"voiceSettings"/)
  assert.doesNotMatch(gear, /voiceHostedVoices/, 'never one scroller inside another')
  assert.ok(gear.indexOf('Hands-free stops listening after') < gear.indexOf('Send after a pause of'))
  assert.ok(gear.indexOf('Send after a pause of') < gear.indexOf('Voice from'))
}

// Unmuting while a hosted clip is in flight cannot revive it or its fallback.
{
  const { vm, calls, answer, fire, sheet, capability } = await pad(['speech', 'speech_on_device', 'speak', 'audio_play'])
  vm.call('jevons')
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  capability('speech', { available: true, name: 'Hosted' })
  vm.call('act', 'voice.source.hosted')
  vm.call('act', 'voice.speaker')
  fire(1)
  answer(calls.request.length - 1, true, page(false, 2, [{ id: 'i2', position: 2, from: 'agent', text: 'Before.' }]), 200)
  const asked = calls.request.at(-1)
  assert.equal(asked[1], '/v1/speech')
  vm.call('act', 'voice.speaker.long_press')
  vm.call('act', 'voice.speaker.long_press')
  vm.invoke(asked[3], true, { data: 'YWJj', mime: 'audio/mpeg', filename: 'reply.mp3' }, 200)
  assert.equal(calls.play_audio.length + calls.speak.length, 0)
}

// A hosted clip that is interrupted while the service answers never plays.
{
  const { vm, calls, answer, fire, sheet, hear, tapSend, clock, capability } = await pad(['speech', 'speech_on_device', 'speak', 'audio_play'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  capability('speech', { available: true, name: 'Google Charon' })
  vm.call('act', 'voice.source.hosted')
  vm.call('rebind', 'thread-jevons')
  vm.call('act', 'voice.talk')
  hear('a question')
  tapSend()
  answer(calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)
  fire(0)
  answer(calls.request.length - 1, true, page(false, 3, [
    { id: 'i2', position: 2, from: 'owner', text: 'a question', message_id: 'm2' },
    { id: 'i3', position: 3, from: 'agent', text: 'An answer.' } ]), 200)
  const asked = calls.request.at(-1)
  assert.equal(asked[1], '/v1/speech')
  vm.call('act', 'voice.talk') // the owner takes the turn while the clip is being made
  const plays = calls.play_audio.length
  vm.invoke(asked[3], true, { data: 'YWJj', mime: 'audio/mpeg', filename: 'reply.mp3' }, 200)
  assert.equal(calls.play_audio.length, plays, 'a superseded clip is not played')
  assert.equal(vm.call('listening'), true)
}
// 🎯T148: a pad's voice settings are shared by the owner's pads, through the Mac. A choice is the
// pad's own setting row, with when it was made; the Mac adopts it into voice_settings, which says
// when each value was chosen (at). A value there applies at once, without the gear open, when it is
// no older than the pad's own row, and is kept with the Mac's time; a later choice on this pad
// stands until the Mac has it. Nothing is sent and nothing waits on an answer. The network
// recogniser is used only when the setting says so.
{
  const NETWORK = 'jevonsVoiceNetwork', RECOG = 'jevonsVoiceRecognition', PAUSE = 'jevonsVoicePause', LIMIT = 'jevonsHandsFreeQuiet', CUE = 'jevonsVoiceCue', SOURCE = 'jevonsVoiceSource'
  const voicePage = (voice, next = 1) => ({ ...page(false, next, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), voice })
  const lastRead = (calls) => calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread'))
  const poll = (h, voice, next = 1) => { h.fire(1); h.answer(lastRead(h.calls), true, voicePage(voice, next), 200) }
  // The Mac's time for each value: later than anything a pad wrote here, unless given.
  let later = Date.now() + 3600_000
  const at = (v, when) => {
    const out = {}
    for (const k of Object.keys(v)) if (k !== 'rev') out[k] = when ?? (later += 1000)
    return { ...v, at: out }
  }
  const rowAt = (h, name) => h.rows('SELECT at FROM setting WHERE name = ?', [name])[0]?.at
  const posts = (calls) => calls.request.filter((r) => r[0] === 'POST').length

  // A new bundle reads the chat before its device database has finished declaring its tables
  // (a hot swap with a schema change, as on the Fold on 2026-12-23): the settings wait for the
  // facts, are kept with the Mac's time once they are ready, and no write fails on the way.
  {
    const h = await pad(['speech', 'speech_on_device', 'speech_network', 'speak', 'device_schema_async'])
    const schema = []
    h.hooks.schema = (statements, done) => { schema.push({ statements, done }); return null }
    h.fire(0)
    h.vm.call('open')
    const first = at({ rev: 1, recognition: 'network', pause: 4, quiet_limit: 120, cue: 'off', source: 'device' })
    h.answer(0, true, voicePage(first), 200)
    const failed = () => h.calls.event.filter((e) => e[0] === 'client.error' && /voice setting/.test(e[1]))
    assert.equal(schema.length, 1, 'the device database is still being declared')
    assert.deepEqual(failed(), [], 'nothing is written, so nothing fails, before the facts are ready')
    h.declare(schema[0].statements)
    h.vm.invoke(schema[0].done, true)
    h.fire(0)
    assert.deepEqual(failed(), [])
    assert.equal(rowAt(h, PAUSE), first.at.pause, 'the waiting settings are kept, with the Mac\'s time, once the facts are ready')
    assert.equal(rowAt(h, CUE), first.at.cue)
  }

  // A value in voice_settings applies with the sheet never opened.
  {
    const h = await pad(['speech', 'speech_on_device', 'speech_network', 'speak'])
    const { vm, calls, answer, tapSend, prefs } = h
    vm.call('open')
    const first = at({ rev: 1, recognition: 'network', pause: 4, quiet_limit: 120, cue: 'off', source: 'device' })
    answer(0, true, voicePage(first), 200)
    assert.equal(prefs[RECOG], 'network')
    assert.equal(prefs[PAUSE], 4)
    assert.equal(prefs[LIMIT], 120)
    assert.equal(prefs[CUE], false)
    assert.equal(prefs[SOURCE], 'device')
    assert.equal(rowAt(h, CUE), first.at.cue, 'a value from the Mac is kept with the Mac\'s time for it')
    vm.call('act', 'voice.talk')
    assert.equal(calls.listen.at(-1)[0].network, true, 'the network recogniser is used because the setting says so')
    assert.equal(calls.listen.at(-1)[0].require_on_device, false)
    tapSend()
    // The next change on the Mac changes it back and the very next listen is on the device.
    poll(h, at({ rev: 2, recognition: 'device', pause: 6, quiet_limit: 0, cue: 'on', source: 'hosted' }))
    assert.equal(prefs[RECOG], 'device')
    assert.equal(prefs[PAUSE], 6)
    assert.equal(prefs[LIMIT], 0)
    assert.equal(prefs[CUE], true)
    assert.equal(prefs[SOURCE], 'hosted')
    vm.call('act', 'voice.talk')
    assert.equal(calls.listen.at(-1)[0].network, undefined)
    assert.equal(calls.listen.at(-1)[0].require_on_device, true)
    tapSend()
    // A setting the Mac does not hold is left as the pad has it; an older revision changes nothing.
    poll(h, at({ rev: 3, cue: 'off' }))
    assert.equal(prefs[CUE], false)
    assert.equal(prefs[PAUSE], 6)
    poll(h, at({ rev: 2, cue: 'on', pause: 4 }))
    assert.equal(prefs[CUE], false, 'a revision older than the one applied is ignored')
    assert.equal(prefs[PAUSE], 6)
    // Values outside the allowed set are not taken from the Mac either.
    poll(h, at({ rev: 4, recognition: 'cloud', pause: 2.5, quiet_limit: 61, cue: 'loud', source: 'mars' }))
    assert.equal(prefs[RECOG], 'device')
    assert.equal(prefs[PAUSE], 6)
    assert.equal(prefs[LIMIT], 0)
    assert.equal(prefs[CUE], false)
    assert.equal(prefs[SOURCE], 'hosted')
    assert.equal(posts(calls), 0, 'nothing is sent')
    // The gear shows what is in force.
    vm.call('act', 'voice.settings')
    const lit = (id) => new RegExp('"id":"' + id.replace(/\./g, '\\.') + '"[^}]*"style":"prominent"|"style":"prominent"[^}]*"id":"' + id.replace(/\./g, '\\.') + '"').test(JSON.stringify(vm.call('sheet')))
    assert.equal(lit('voice.recognise.device'), true, 'the gear shows the setting in force')
    assert.equal(lit('voice.recognise.network'), false)
    assert.equal(lit('voice.cue.off'), true)
    assert.equal(lit('voice.pause.6'), true)
    // With the gear open, a value that arrives shows at once, and says nothing of who set it.
    poll(h, at({ rev: 5, recognition: 'network', cue: 'on' }))
    assert.equal(lit('voice.recognise.network'), true)
    assert.equal(lit('voice.cue.on'), true)
    assert.doesNotMatch(JSON.stringify(vm.call('sheet')), /\bMac\b|changed by|set by|remote/i)
  }

  // A change in the gear is the pad's setting row, at once, with when it was made; nothing is sent.
  // The Mac's older value does not undo it, before or after the Mac has it; a later choice made
  // elsewhere wins.
  {
    const h = await pad(['speech', 'speech_on_device', 'speech_network', 'speak'])
    const { vm, calls, answer, sheet, prefs } = h
    vm.call('open')
    answer(0, true, voicePage({ rev: 1, recognition: 'device', pause: 3, quiet_limit: 0, cue: 'on', at: { recognition: 1, pause: 1, quiet_limit: 1, cue: 1 } }), 200)
    sheet()
    vm.call('act', 'voice.settings')
    let last = 0
    for (const [id, pref, value] of [
      ['voice.recognise.network', RECOG, 'network'], ['voice.recognise.device', RECOG, 'device'],
      ['voice.pause.4', PAUSE, 4], ['voice.pause.0', PAUSE, 0], ['voice.quiet_limit.600', LIMIT, 600],
      ['voice.cue.off', CUE, false], ['voice.source.device', SOURCE, 'device'],
    ]) {
      vm.call('act', id)
      assert.equal(prefs[pref], value, id)
      assert.ok(rowAt(h, pref) > last, id + ' is kept with when it was chosen')
      last = rowAt(h, pref)
    }
    assert.equal(posts(calls), 0, 'a choice asks the Mac for nothing')
    // voice_settings from before the change (the Mac has not adopted it yet) does not undo it.
    const mine = rowAt(h, CUE)
    poll(h, { rev: 2, recognition: 'device', pause: 3, quiet_limit: 0, cue: 'on', at: { recognition: 1, pause: 1, quiet_limit: 1, cue: mine - 1 } })
    assert.equal(prefs[CUE], false, 'the owner\'s change stands until the Mac has it')
    assert.equal(prefs[PAUSE], 0)
    // The Mac has it: the same value, at the same time.
    poll(h, { rev: 3, cue: 'off', at: { cue: mine } })
    assert.equal(prefs[CUE], false)
    assert.equal(rowAt(h, CUE), mine)
    // A later choice on another pad wins, here too.
    poll(h, at({ rev: 4, recognition: 'network', pause: 6, quiet_limit: 120, cue: 'on', source: 'hosted' }))
    assert.equal(prefs[RECOG], 'network')
    assert.equal(prefs[PAUSE], 6)
    assert.equal(prefs[LIMIT], 120)
    assert.equal(prefs[CUE], true)
    assert.equal(prefs[SOURCE], 'hosted')
    assert.equal(posts(calls), 0, 'what the Mac holds is not sent back')
  }

  // Whose time it is (clock.luau). A choice made here while this pad's clock ran fast is dated ahead of
  // what the pad can vouch for once its clock is put right, and the Mac never took it. It is the
  // owner's choice: it is kept and dated now, so the Mac takes it, and a later choice anywhere beats
  // it. Left as it was, the Mac would take it when its clock got there, over choices made in between.
  {
    const h = await pad(['speech', 'speech_on_device', 'speech_network', 'speak'])
    const { vm, answer, prefs } = h
    vm.call('open')
    answer(0, true, voicePage({ rev: 1, recognition: 'device', pause: 3, quiet_limit: 0, cue: 'on', at: { recognition: 1, pause: 1, quiet_limit: 1, cue: 1 } }), 200)
    vm.call('act', 'voice.settings')
    const real = Date.now
    try {
      Date.now = () => real() + 2 * 3600_000
      vm.call('act', 'voice.pause.4')
      vm.call('act', 'voice.cue.off')
      assert.ok(rowAt(h, PAUSE) > real() + 3600_000, 'chosen with the clock two hours fast')
    } finally {
      Date.now = real
    }
    // The clock is right again. Another device chose a pause five seconds ago.
    const theirs = Date.now() - 5000
    poll(h, { rev: 2, pause: 6, at: { pause: theirs } })
    assert.equal(prefs[PAUSE], 4, 'the choice made here is kept')
    assert.ok(rowAt(h, PAUSE) > theirs && rowAt(h, PAUSE) <= Date.now() + 1000, 'and dated now: ' + (rowAt(h, PAUSE) - Date.now()))
    assert.equal(prefs[CUE], false)
    assert.ok(rowAt(h, CUE) <= Date.now() + 1000, 'the cue too: ' + (rowAt(h, CUE) - Date.now()))
    assert.ok(rowAt(h, PAUSE) < rowAt(h, CUE), 'in the order they were chosen')
    // A choice made elsewhere after that is the later one.
    const after = Date.now() + 2000
    poll(h, { rev: 3, pause: 3, at: { pause: after } })
    assert.equal(prefs[PAUSE], 3)
    assert.equal(rowAt(h, PAUSE), after)
  }

  // A pad whose clock is slow: the Mac's time for a setting is ten minutes ahead of this clock. It is
  // the Mac's, so it is taken as it is; a choice made here is dated one past it, and the Mac's older
  // value does not undo it.
  {
    const real = Date.now, mac = real()
    Date.now = () => real() - 600_000
    try {
      const h = await pad(['speech', 'speech_on_device', 'speech_network', 'speak'])
      const { vm, answer, prefs } = h
      vm.call('open')
      const theirs = mac - 1000
      answer(0, true, voicePage({ rev: 1, recognition: 'device', pause: 3, quiet_limit: 0, cue: 'on', at: { recognition: theirs, pause: theirs, quiet_limit: theirs, cue: theirs } }), 200)
      assert.equal(prefs[PAUSE], 3)
      assert.equal(rowAt(h, PAUSE), theirs, 'the Mac\'s value is kept with the Mac\'s time')
      vm.call('act', 'voice.settings')
      vm.call('act', 'voice.pause.4')
      assert.ok(rowAt(h, PAUSE) > theirs && rowAt(h, PAUSE) <= mac, 'the choice is dated ' + (rowAt(h, PAUSE) - theirs) + ' ms past the Mac\'s')
      poll(h, { rev: 2, pause: 3, cue: 'off', at: { pause: theirs, cue: theirs + 1 } })
      assert.equal(prefs[PAUSE], 4, 'the Mac\'s older value does not undo it')
      assert.equal(prefs[CUE], false, 'while a newer value of the Mac\'s is taken')
    } finally {
      Date.now = real
    }
  }

  // What a pad chose before the Mac kept it is its row, which the Mac adopts; a value the Mac chose
  // later is applied instead.
  {
    const h = await pad(['speech', 'speech_on_device', 'speech_network', 'speak'])
    const { vm, answer, prefs } = h
    prefs[NETWORK] = true // the Fold, set from the Mac before the daemon held it
    prefs[PAUSE] = 4
    vm.call('open')
    answer(0, true, voicePage(at({ rev: 1, pause: 6 })), 200)
    assert.equal(prefs[PAUSE], 6, 'the Mac\'s later value is applied')
    assert.equal(prefs[NETWORK], true, 'the pad keeps recognising with Google meanwhile')
    assert.equal(prefs[RECOG], 'network', 'the older boolean is carried into the three-way choice')
    assert.ok(rowAt(h, RECOG) > 0, 'and is a row for the Mac to adopt')
  }

  // A Mac from before it kept them sends nothing: the pad goes on as it was, and sends nothing.
  {
    const h = await pad(['speech', 'speech_on_device', 'speech_network', 'speak'])
    const { vm, calls, answer, sheet, prefs } = h
    prefs[NETWORK] = true
    vm.call('open')
    answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
    sheet()
    vm.call('act', 'voice.settings')
    vm.call('act', 'voice.cue.off')
    vm.call('act', 'voice.recognise.device')
    assert.equal(posts(calls), 0)
    assert.equal(prefs[RECOG], 'device')
    assert.equal(prefs[CUE], false)
  }

  // Nothing in the module changes a pad's recogniser by itself any more: not by its name either.
  {
    const h = await pad(['speech', 'speech_on_device', 'speech_network', 'speak'])
    h.vm.call('open')
    h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
    h.sheet()
    h.vm.call('act', 'voice.settings')
    h.sheet()
    assert.equal(h.prefs[NETWORK], undefined)
    assert.equal(h.prefs[RECOG], undefined)
  }
}
// 🎯T148: the daemon's hosted recognition (Soniox) is a third choice. It is offered only while the
// daemon says it is available, listens through host.listen({hosted = true}), writes the draft from the
// words as they come exactly as the platform recogniser does, and never falls back to the platform's
// network recogniser: a failure falls back to the device's own, with a line saying why.
{
  const caps = ['speech', 'speech_on_device', 'speech_network', 'speech_hosted', 'speak']
  const REC = 'jevonsVoiceRecognition'
  // The owner's choice when hosted is unavailable: these tests are of the device standing in, which
  // is "device"; voice off (the default) has its own below.
  const FALLBACK = 'jevonsVoiceFallback'
  // state is the Mac's recognition row, as [true, row] (the old answer's shape); anything else is
  // a Mac that has written none.
  const open = async (state) => {
    const h = await pad(caps)
    h.vm.call('open')
    h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
    h.sheet()
    if (state[0] === true) h.capability('recognition', state[1])
    return h
  }

  // A rejected replacement leaves the working bundle untouched. An abort
  // keeps the draft, stops hands-free, and cannot spend a pending tap.
  {
    const h = await open([true, { available: true }, 200])
    h.prefs[REC] = 'hosted'
    h.prefs[FALLBACK] = 'off'
    h.vm.call('act', 'voice.talk.long_press')
    h.vm.call('speech', { text: 'keep these words', final: false })
    h.vm.call('on_module_failure', { rejected: true })
    assert.equal(h.vm.call('listening'), true)
    h.vm.call('on_module_failure', { handler: 'on_speech', rejected: false })
    h.hear('late words')
    h.vm.call('lifecycle', 'inactive')
    h.vm.call('lifecycle', 'active')
    h.fire(1)
    h.answer(h.calls.request.length - 1, true, page(false, 1, []), 200)
    assert.equal(h.vm.call('state').draft, 'keep these words')
    assert.equal(h.vm.call('listening'), false)
    assert.equal(h.calls.listen.length, 1)
    assert.doesNotMatch(h.sheet(), /listening was interrupted/)
    assert.equal(h.calls.request.some(r => r[1] === 'owner_message'), false)
    assert.equal(h.prefs[REC], 'hosted')
    assert.equal(h.prefs[FALLBACK], 'off')
    h.vm.call('act', 'voice.talk')
    assert.equal(h.calls.listen.length, 2)
    assert.equal(h.calls.listen.at(-1)[0].hosted, true)
  }

  {
    const h = await pad(caps, { [REC]: 'hosted', [FALLBACK]: 'off' })
    h.vm.call('open')
    h.answer(0, true, page(false, 1, []), 200)
    h.sheet()
    h.vm.call('act', 'voice.talk')
    assert.equal(h.calls.listen.length, 0)
    h.vm.call('on_module_failure', { handler: 'on_action', rejected: false })
    h.capability('recognition', { available: true })
    assert.equal(h.calls.listen.length, 0)
    h.vm.call('act', 'voice.talk')
    assert.equal(h.calls.listen.length, 1)
    assert.equal(h.calls.listen[0][0].hosted, true)
  }

  // Not offered while the daemon says it is off; the gear says nothing of it.
  {
    const h = await open([true, { available: false, reason: 'hosted recognition is off' }, 200])
    h.vm.call('act', 'voice.settings')
    assert.doesNotMatch(h.sheet(), /voice\.recognise\.hosted/)
    // A choice made earlier (from the Mac) while it is off still listens on the device, never on the network.
    h.prefs[REC] = 'hosted'
    h.prefs[FALLBACK] = 'device'
    h.vm.call('act', 'voice.settings')
    h.vm.call('act', 'voice.talk')
    assert.equal(h.calls.listen.at(-1)[0].hosted, undefined)
    assert.equal(h.calls.listen.at(-1)[0].require_on_device, true)
    assert.equal(h.calls.listen.at(-1)[0].network, undefined)
    h.vm.call('act', 'voice.settings')
    assert.match(h.sheet(), /Soniox is not available now \(hosted recognition is off\)/)
  }

  // Chosen, and unavailable before the listen starts (today's allowance used): the listening line says the
  // device is listening and why, not only the settings. The device's recogniser is worse, and the owner
  // took it for Soniox's accuracy (2026-12-13).
  {
    const h = await open([true, { available: false, reason: "today's allowance of hosted recognition is used up", terms: ['Squz', 'Canticode'] }, 200])
    h.prefs[REC] = 'hosted'
    h.prefs[FALLBACK] = 'device'
    h.vm.call('act', 'voice.talk')
    assert.equal(h.calls.listen.at(-1)[0].hosted, undefined)
    // The device's recogniser is given the owner's glossary from the daemon, beside the standing words.
    const hints = h.calls.listen.at(-1)[0].hints
    assert.ok(hints.includes('Squz') && hints.includes('Canticode') && hints.includes('Jevons'), JSON.stringify(hints))
    assert.match(h.sheet(), /Soniox: today's allowance of hosted recognition is used up\. Using this device\./)
  }

  // The month's budget spent: the service's own words, and the date it is back.
  {
    const SPENT = "this month's US$30 Soniox budget is spent"
    const h = await open([true, { available: false, reason: SPENT, back_at: wallNow() + 10 * 86400 }, 200])
    h.prefs[REC] = 'hosted'
    assert.match(h.sheet(), /Voice off: this month's US\$30 Soniox budget is spent \(back on \d+ [A-Z][a-z]+\)/)
  }

  // back_at is the Mac's Unix time, read against the pad's wall clock and never its uptime (clock.luau):
  // a value that is only ahead of the uptime the tests move (100 s and counting) is long past, so no
  // date is promised, and voice stays off with the service's words.
  {
    const SPENT = "this month's US$30 Soniox budget is spent"
    const h = await open([true, { available: false, reason: SPENT, back_at: 100 + 10 * 86400 }, 200])
    h.prefs[REC] = 'hosted'
    assert.match(h.sheet(), /Voice off: this month's US\$30 Soniox budget is spent/)
    assert.doesNotMatch(h.sheet(), /\(back /)
  }

  // A held allowance says the service's own words, promises no time, and a reason that ends a sentence
  // is not ended twice.
  {
    const HELD = "today's allowance is held by a dictation that has not reported its length yet, and comes back when it does"
    const h = await open([true, { available: false, reason: HELD }, 200])
    h.prefs[REC] = 'hosted'
    assert.match(h.sheet(), new RegExp('Voice off: ' + HELD))
    assert.doesNotMatch(h.sheet(), /back at/)
    const d = await open([true, { available: false, reason: 'the Mac is busy.' }, 200])
    d.prefs[REC] = 'hosted'
    d.prefs[FALLBACK] = 'device'
    d.vm.call('act', 'voice.talk')
    assert.match(d.sheet(), /Soniox: the Mac is busy\. Using this device\./)
    assert.doesNotMatch(d.sheet(), /busy\.\./)
  }

  // Chosen and unavailable is not said while device recognition is the choice.
  {
    const h = await open([true, { available: false, reason: "today's allowance of hosted recognition is used up" }, 200])
    h.prefs[REC] = 'device'
    h.vm.call('act', 'voice.talk')
    assert.doesNotMatch(h.sheet(), /allowance/)
  }

  // A daemon from before it (404) reads as not available.
  {
    const h = await open([false, 'not found', 404])
    h.vm.call('act', 'voice.settings')
    assert.doesNotMatch(h.sheet(), /voice\.recognise\.hosted/)
  }

  // Available: offered, with the line saying where the words go; the choice is written to the daemon.
  {
    const h = await open([true, { available: true, name: 'Soniox' }, 200])
    const { vm, calls, sheet, prefs } = h
    h.vm.call('act', 'voice.settings')
    assert.match(sheet(), /voice\.recognise\.hosted/)
    assert.match(sheet(), /With Soniox/)
    assert.match(sheet(), /What you say stays on this device\./)
    // The daemon takes the settings: say so with a poll, then choose.
    h.fire(1)
    h.answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true,
      { ...page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), voice: { rev: 1 } }, 200)
    vm.call('act', 'voice.recognise.hosted')
    assert.equal(prefs[REC], 'hosted')
    assert.match(sheet(), /What you say is sent to Soniox to be transcribed\./)
    assert.equal(h.rows("SELECT value FROM setting WHERE name = 'jevonsVoiceRecognition'")[0]?.value, '"hosted"', 'the choice is this pad\'s row, for the Mac to adopt')
    assert.equal(calls.request.filter((r) => r[0] === 'POST').length, 0, 'and nothing is sent')
    // Listening is hosted: one continuous listen through the daemon, nothing on the platform's recogniser.
    vm.call('act', 'voice.settings')
    vm.call('act', 'voice.talk')
    const l = calls.listen.at(-1)[0]
    assert.equal(l.hosted, true)
    assert.equal(l.network, undefined)
    assert.equal(l.on_device, undefined)
    assert.equal(l.hints, undefined, 'the daemon makes the brief; the pad sends no words')
    assert.equal(l.thread, 'thread-jevons', 'the bound thread goes with the listen: the daemon briefs only for it')
    // Words come back as everything heard so far and fill the draft as the platform recogniser's do.
    vm.call('speech', { text: 'Check the', final: false, engine: 'hosted' })
    vm.call('speech', { text: 'Check the Spyder worktree', final: false, engine: 'hosted' })
    assert.match(sheet(), /Check the Spyder worktree/)
    vm.call('speech', { text: 'Check the Spyder worktree.', final: false, engine: 'hosted' })
    // The level is taken and shown nowhere.
    vm.call('level', { level: 0.4 })
    // A second tap sends it: the host is told to stop, and its final words end the turn.
    const posts = () => calls.request.filter((r) => r[1] === 'owner_message').length
    const before = posts()
    vm.call('act', 'voice.talk')
    assert.ok(calls.stop_listening.length > 0)
    vm.call('speech', { text: 'Check the Spyder worktree.', final: true, engine: 'hosted' })
    assert.equal(posts(), before + 1, 'the spoken turn is sent')
    assert.equal(vm.call('listening'), false)
  }

  // The hosted session ends by itself on a long quiet or ten minutes: that is not the turn's end, and it starts again.
  {
    const h = await open([true, { available: true, name: 'Soniox' }, 200])
    h.prefs[REC] = 'hosted'
    h.vm.call('act', 'voice.talk')
    const n = h.calls.listen.length
    h.vm.call('speech', { text: 'one two', final: false, engine: 'hosted' })
    h.vm.call('speech', { text: 'one two', final: true, engine: 'hosted' })
    assert.equal(h.calls.listen.length, n + 1)
    assert.equal(h.calls.listen.at(-1)[0].hosted, true)
    assert.equal(h.vm.call('listening'), true)
  }

  // It fails (the Mac is out of reach, or today's allowance is used): the device's own recogniser takes over
  // at once, with a line saying why, and the network recogniser is never used in its place.
  {
    const h = await open([true, { available: true, name: 'Soniox' }, 200])
    h.prefs[REC] = 'hosted'
    h.prefs[FALLBACK] = 'device'
    h.vm.call('act', 'voice.talk')
    assert.equal(h.calls.listen.at(-1)[0].hosted, true)
    h.vm.call('speech', { error: "hosted: today's allowance of hosted recognition is used up" })
    const l = h.calls.listen.at(-1)[0]
    assert.equal(l.hosted, undefined)
    assert.equal(l.network, undefined)
    assert.equal(l.require_on_device, true)
    assert.match(h.sheet(), /Soniox: today's allowance of hosted recognition is used up\. Using this device\./)
    assert.equal(h.vm.call('listening'), true)
    // A minute later it is tried again.
    h.vm.call('act', 'voice.talk')
    h.vm.call('speech', { text: '', final: true })
    h.clock.t += 61
    h.vm.call('act', 'voice.talk')
    assert.equal(h.calls.listen.at(-1)[0].hosted, true)
  }

  // Until the Mac's row says whether it has hosted recognition, nothing is streamed to it on a
  // guess: the listen is the device's own, and only a later one (after "available") is hosted.
  {
    const h = await pad(caps)
    h.prefs[REC] = 'hosted'
    h.prefs[FALLBACK] = 'device'
    h.vm.call('open')
    h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
    h.sheet()
    h.vm.call('act', 'voice.talk')
    const early = h.calls.listen.at(-1)[0]
    assert.equal(early.hosted, undefined, 'hosted was started before the daemon said it is available')
    assert.equal(early.require_on_device, true)
    assert.equal(early.network, undefined)
    h.vm.call('act', 'voice.talk') // ends that listen
    h.vm.call('speech', { text: '', final: true })
    h.capability('recognition', { available: true, name: 'Soniox' })
    h.vm.call('act', 'voice.talk')
    assert.equal(h.calls.listen.at(-1)[0].hosted, true, 'hosted once the daemon says it is available')
  }

  // Once the daemon has said it is not available, the choice is not offered, even to a pad that has it
  // chosen; the line says why it is not in use, and the device's recogniser listens.
  {
    const h = await open([true, { available: false, reason: 'hosted recognition is off' }, 200])
    h.prefs[REC] = 'hosted'
    h.prefs[FALLBACK] = 'device'
    h.vm.call('act', 'voice.settings')
    const gear = h.sheet()
    assert.doesNotMatch(gear, /voice\.recognise\.hosted/, 'hosted is offered after the daemon said it is not available')
    assert.match(gear, /Soniox is not available now \(hosted recognition is off\): this device's recogniser is used\./)
    h.vm.call('act', 'voice.talk')
    assert.equal(h.calls.listen.at(-1)[0].hosted, undefined)
  }

  // The time from the tap to the first words is logged once per listen, with the engine: the number
  // that says whether listening starts slowly.
  {
    const h = await open([true, { available: true, name: 'Soniox' }, 200])
    h.prefs[REC] = 'hosted'
    h.vm.call('act', 'voice.talk')
    h.clock.t += 1.25
    h.vm.call('speech', { text: 'Check', final: false, engine: 'hosted' })
    h.clock.t += 1
    h.vm.call('speech', { text: 'Check the', final: false, engine: 'hosted' })
    const first = h.calls.event.filter((e) => e[1] === 'voice: first words')
    assert.equal(first.length, 1, 'logged once')
    assert.equal(first[0][2].ms, 1250)
    assert.equal(first[0][2].engine, 'hosted')
  }

  // The link to the Mac drops under a hosted listen (the pad was reconnecting): hosted is dialled
  // again at once, up to three times in a turn, with the words so far kept and the pause started
  // afresh, instead of the device's own recogniser (which loses words and ends the turn early) taking
  // over for a minute.
  {
    const UNREACHED = 'hosted: the Mac could not be reached for hosted recognition'
    const h = await open([true, { available: true, name: 'Soniox' }, 200])
    h.prefs[REC] = 'hosted'
    h.prefs[FALLBACK] = 'device'
    h.vm.call('act', 'voice.talk')
    h.vm.call('speech', { text: "I've been using", final: false, engine: 'hosted' })
    let n = h.calls.listen.length
    h.vm.call('speech', { error: UNREACHED })
    assert.equal(h.calls.listen.length, n, 'the dial waits for the link to come back')
    h.fire(0.5)
    assert.equal(h.calls.listen.length, n + 1, 'hosted is dialled again')
    assert.equal(h.calls.listen.at(-1)[0].hosted, true)
    assert.equal(h.vm.call('listening'), true)
    // What was heard before the drop stays, and the new session's words follow it.
    h.vm.call('speech', { text: 'the Soniox build', final: false, engine: 'hosted' })
    assert.match(h.sheet(), /I've been using the Soniox build/)
    // Three redials per turn; the fourth failure is the device's.
    for (let i = 0; i < 2; i++) {
      h.vm.call('speech', { error: UNREACHED })
      h.fire(0.5)
      assert.equal(h.calls.listen.at(-1)[0].hosted, true, `redial ${i + 2}`)
    }
    h.vm.call('speech', { error: UNREACHED })
    assert.equal(h.calls.listen.at(-1)[0].hosted, undefined, 'after three redials the device takes over')
    assert.equal(h.calls.listen.at(-1)[0].require_on_device, true)
    assert.match(h.sheet(), /I've been using the Soniox build/)
  }

  // A drop of the link does not end the turn: the pause counts from the redial, not from the words
  // heard before it.
  {
    const UNREACHED = 'hosted: the Mac could not be reached for hosted recognition'
    const h = await open([true, { available: true, name: 'Soniox' }, 200])
    h.prefs[REC] = 'hosted'
    h.vm.call('act', 'voice.talk')
    h.vm.call('speech', { text: 'half a sentence', final: false, engine: 'hosted' })
    for (let i = 0; i < 8; i++) h.fire(0.25) // 2 s of the 3 s pause
    h.vm.call('speech', { error: UNREACHED })
    h.fire(0.5)
    assert.equal(h.calls.listen.at(-1)[0].hosted, true)
    for (let i = 0; i < 8; i++) h.fire(0.25)
    assert.equal(h.vm.call('listening'), true, 'the outage was counted into the pause')
  }

  // Any failure of a hosted listen (whatever code the host gave it, a host's own word) falls back to the
  // device's recogniser: never a second hosted attempt, never the network's. (Not the microphone's own:
  // the device's recogniser needs the same microphone, so a busy one is waited for; see "A busy microphone".)
  for (const error of ['hosted: Soniox stopped the dictation (400)', 'hosted: something the host said']) {
    const h = await open([true, { available: true, name: 'Soniox' }, 200])
    h.prefs[REC] = 'hosted'
    h.prefs[FALLBACK] = 'device'
    h.vm.call('act', 'voice.talk')
    assert.equal(h.calls.listen.at(-1)[0].hosted, true, error)
    const hosted = h.calls.listen.length
    h.vm.call('speech', { error })
    assert.equal(h.calls.listen.length, hosted + 1, `${error}: listening goes on, once`)
    const l = h.calls.listen.at(-1)[0]
    assert.equal(l.hosted, undefined, `${error}: a second hosted attempt`)
    assert.equal(l.network, undefined, `${error}: the network recogniser was used`)
    assert.equal(l.require_on_device, true, `${error}: not the device's own recogniser`)
    assert.equal(h.vm.call('listening'), true)
    // And the next listen within the minute is the device's too.
    h.vm.call('speech', { text: '', final: true })
    h.vm.call('act', 'voice.talk')
    h.vm.call('act', 'voice.talk')
    assert.equal(h.calls.listen.at(-1)[0].hosted, undefined, `${error}: hosted again within the minute`)
  }

  // Voice off (the owner, 2026-12-13: "disable voice when it runs out instead of switching to local"). As
  // installed, an owner who chose hosted recognition gets no voice while it cannot be used, never the
  // device's recogniser: the microphone says voice is off, the line says why and when it is back, and it
  // comes back by itself. Every way into listening is held to it.
  {
    const ALLOWANCE = "today's allowance of hosted recognition is used up"
    const UNREACHED = 'hosted: the Mac could not be reached for hosted recognition'
    const lastRead = (h) => h.calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread'))
    const devices = (h) => h.calls.listen.filter((l) => l[0].hosted !== true).length

    // The allowance is spent before the tap: no listen at all, by tap or by hands-free; the microphone
    // is the voice-off one and the line says when it is back (the daemon's back_at, in local time).
    {
      const back = wallNow() + 3 * 3600
      const h = await open([true, { available: false, reason: ALLOWANCE, back_at: back }, 200])
      h.prefs[REC] = 'hosted'
      const sheet = h.sheet()
      assert.match(sheet, /"id":"voice\.off"/)
      assert.doesNotMatch(sheet, /"id":"voice\.talk"/)
      assert.match(sheet, /Voice off: today's allowance of hosted recognition is used up \(back at \d\d:\d\d\)/)
      assert.match(sheet, /"disabled":true[^}]*"id":"voice\.off"|"id":"voice\.off"[^}]*"disabled":true/)
      h.vm.call('act', 'voice.talk')
      h.vm.call('act', 'voice.talk.long_press')
      h.vm.call('act', 'voice.off')
      assert.equal(h.calls.listen.length, 0, 'nothing listens while voice is off')
      assert.equal(h.vm.call('listening'), false)
      assert.notEqual(h.vm.call('state').voice.sticky, true, 'hands-free did not start')
      // The keyboard stays: typing and sending a message works.
      h.vm.call('act', 'chat.draft', 'typed instead')
      assert.match(h.sheet(), /typed instead/)
      // The settings keep Soniox chosen, say voice is off, and offer the choice, voice off chosen.
      h.vm.call('act', 'voice.settings')
      const gear = h.sheet()
      assert.match(gear, /voice\.recognise\.hosted/)
      assert.match(gear, /When Soniox is unavailable/)
      assert.match(gear, /"id":"voice\.fallback\.off"[^}]*"style":"prominent"|"style":"prominent"[^}]*"id":"voice\.fallback\.off"/)
      assert.doesNotMatch(gear, /this device's recogniser is used/)
      // Choosing "Use this device" there is the old behaviour: the device's recogniser listens.
      h.vm.call('act', 'voice.fallback.device')
      assert.equal(h.prefs[FALLBACK], 'device')
      h.vm.call('act', 'voice.settings')
      h.vm.call('act', 'voice.talk')
      assert.equal(h.calls.listen.length, 1)
      assert.equal(h.calls.listen.at(-1)[0].hosted, undefined)
      assert.equal(h.calls.listen.at(-1)[0].require_on_device, true)
    }

    // Other reasons say themselves: no key; the Mac cannot be reached at all.
    {
      const h = await open([true, { available: false, reason: 'hosted recognition has no key on the Mac' }, 200])
      h.prefs[REC] = 'hosted'
      assert.match(h.sheet(), /Voice off: hosted recognition has no key on the Mac/)
      h.vm.call('act', 'voice.talk')
      assert.equal(h.calls.listen.length, 0)
    }
    {
      const h = await open([true, { available: true, name: 'Soniox' }, 200])
      h.prefs[REC] = 'hosted'
      h.vm.call('disconnected')
      assert.match(h.sheet(), /Mac unreachable\. Dictation is off\./)
      h.vm.call('act', 'voice.talk')
      assert.equal(h.calls.listen.length, 0)
      // It comes back by itself: the link is back, and the rows with it.
      h.vm.call('reconnected')
      h.fire(1)
      h.answer(lastRead(h), true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
      const sheet = h.sheet()
      assert.match(sheet, /"id":"voice\.talk"/)
      assert.doesNotMatch(sheet, /Voice off/)
      h.vm.call('act', 'voice.talk')
      assert.equal(h.calls.listen.at(-1)[0].hosted, true)
    }

    // A hosted listen fails partway: the device's recogniser does not take over. The turn ends unsent,
    // with what was heard left in the draft; voice is off for the minute, and on again after it.
    // What each failure says (the owner, 2026-12-23: "What does 'can't reach recognition' mean? It seems to
    // happen a lot"): the words of what failed, never that recognition is out of reach unless the Mac says so.
    const SAYS = new Map([
      [UNREACHED.replace('could not be reached', 'is busy'), /Voice off: the Mac is busy for hosted recognition\. Back in a minute\./],
      [`hosted: ${ALLOWANCE}`, new RegExp(`Voice off: ${ALLOWANCE}\\. Back in a minute\\.`)],
      ['hosted: the last words did not arrive', /Voice off: lost the link to the Mac\. Back in a minute\./],
      ['hosted: What you said last could not be transcribed, so it is not in the draft. Say it again.', /Voice off: nothing came back for the last dictation\. Back in a minute\./],
      ['hosted: Soniox stopped the dictation (400)', /Voice off: Soniox stopped the dictation \(400\)\. Back in a minute\./],
      ['hosted: the voice connection fell behind, so the dictation stopped', /Voice off: the voice link fell behind\. Back in a minute\./],
    ])
    for (const [error, says] of SAYS) {
      const h = await open([true, { available: true, name: 'Soniox' }, 200])
      h.prefs[REC] = 'hosted'
      h.vm.call('act', 'voice.talk')
      assert.equal(h.calls.listen.at(-1)[0].hosted, true)
      h.vm.call('speech', { text: 'half a thought', final: false, engine: 'hosted' })
      const n = h.calls.listen.length
      const sends = h.calls.request.filter((r) => r[1] === 'owner_message').length
      h.vm.call('speech', { error })
      assert.equal(h.calls.listen.length, n, `${error}: the device's recogniser was started`)
      assert.equal(h.vm.call('listening'), false, error)
      assert.equal(h.calls.request.filter((r) => r[1] === 'owner_message').length, sends, `${error}: sent`)
      const sheet = h.sheet()
      assert.match(sheet, /half a thought/, `${error}: the words left the draft`)
      assert.match(sheet, says, error)
      assert.doesNotMatch(sheet, /can't reach recognition/, error)
      // The service log says what failed, as a code, and what the owner was then shown.
      const failed = h.calls.event.findLast((e) => /voice: hosted recognition failed: /.test(JSON.stringify(e)))
      assert.ok(failed, `${error}: the failure was not logged`)
      assert.match(JSON.stringify(failed), /"kind":"(link|no_words|pacing|provider|other)"/, JSON.stringify(failed))
      assert.match(JSON.stringify(failed), /"shown":"Voice off: /, error)
      h.vm.call('act', 'voice.talk')
      assert.equal(h.calls.listen.length, n, `${error}: a tap listened while voice is off`)
      h.clock.t += 61
      assert.match(h.sheet(), /"id":"voice\.talk"/, `${error}: voice did not come back`)
      h.vm.call('act', 'voice.talk')
      assert.equal(h.calls.listen.at(-1)[0].hosted, true, error)
      assert.equal(devices(h), 0, `${error}: the device's recogniser listened`)
    }

    // A busy microphone is not recognition failing (the owner, 2026-12-23): no voice-off window, no
    // device recogniser. A tap says the microphone is busy and the next tap tries it again at once;
    // hands-free waits for the microphone, as it does for another app's recording, and listens again by
    // itself. What was heard stays in the draft. (A busy microphone reaches a hosted turn as these.)
    for (const error of ['unavailable', 'audio_failed', 'hosted: the microphone could not be opened']) {
      // A tap: the line says what is the matter, and a second tap listens hosted at once.
      {
        const h = await open([true, { available: true, name: 'Soniox' }, 200])
        h.prefs[REC] = 'hosted'
        h.vm.call('act', 'voice.talk')
        h.vm.call('speech', { text: 'half a thought', final: false, engine: 'hosted' })
        const n = h.calls.listen.length
        const sends = h.calls.request.filter((r) => r[1] === 'owner_message').length
        h.vm.call('speech', { error })
        assert.equal(h.calls.listen.length, n, `${error}: the device's recogniser was started`)
        assert.equal(h.vm.call('listening'), false, error)
        assert.equal(h.calls.request.filter((r) => r[1] === 'owner_message').length, sends, `${error}: sent`)
        const sheet = h.sheet()
        assert.match(sheet, /half a thought/, `${error}: the words left the draft`)
        assert.match(sheet, /The microphone is busy\. Tap to try again\./, error)
        assert.doesNotMatch(sheet, /Voice off/, `${error}: voice went off for a busy microphone`)
        assert.match(sheet, /"id":"voice\.talk"/, `${error}: the microphone button is gone`)
        const log = h.calls.event.map((e) => JSON.stringify(e)).join('\n')
        assert.doesNotMatch(log, /voice: hosted recognition failed/, `${error}: logged as a recognition failure`)
        assert.match(log, /voice: the microphone is busy/, `${error}: not logged`)
        h.vm.call('act', 'voice.talk')
        assert.equal(h.calls.listen.length, n + 1, `${error}: the next tap did not listen`)
        assert.equal(h.calls.listen.at(-1)[0].hosted, true, error)
        assert.doesNotMatch(h.sheet(), /The microphone is busy/, `${error}: the note outlived the tap`)
        assert.equal(devices(h), 0, `${error}: the device's recogniser listened`)
      }
      // Hands-free, nothing heard yet: it waits for the microphone and listens again by itself.
      {
        const h = await open([true, { available: true, name: 'Soniox' }, 200])
        h.prefs[REC] = 'hosted'
        h.vm.call('act', 'voice.talk.long_press')
        assert.equal(h.vm.call('state').voice.sticky, true)
        const n = h.calls.listen.length
        h.vm.call('speech', { error })
        assert.equal(h.vm.call('state').voice.sticky, true, `${error}: hands-free ended`)
        assert.equal(h.vm.call('listening'), false, error)
        const sheet = h.sheet()
        assert.match(sheet, /Hands-free paused: waiting for the microphone/, error)
        assert.doesNotMatch(sheet, /Voice off/, `${error}: voice went off for a busy microphone`)
        assert.equal(h.calls.listen.length, n, `${error}: listened at once, under the same fault`)
        h.clock.t += 6
        h.fire(1)
        h.answer(lastRead(h), true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
        assert.equal(h.calls.listen.length, n + 1, `${error}: hands-free did not come back by itself`)
        assert.equal(h.calls.listen.at(-1)[0].hosted, true, error)
        assert.equal(devices(h), 0, `${error}: the device's recogniser listened`)
        assert.doesNotMatch(h.sheet(), /waiting for the microphone/, error)
      }
      // Hands-free with words heard: they stay, the turn waits, and it goes on when the microphone is back.
      {
        const h = await open([true, { available: true, name: 'Soniox' }, 200])
        h.prefs[REC] = 'hosted'
        h.vm.call('act', 'voice.talk.long_press')
        h.vm.call('speech', { text: 'half a thought', final: false, engine: 'hosted' })
        const n = h.calls.listen.length
        h.vm.call('speech', { error })
        assert.equal(h.vm.call('state').voice.sticky, true, `${error}: hands-free ended`)
        assert.match(h.sheet(), /half a thought/, `${error}: the words left the draft`)
        assert.doesNotMatch(h.sheet(), /Voice off/, `${error}: voice went off for a busy microphone`)
        assert.equal(h.calls.listen.length, n, error)
        h.clock.t += 6
        h.fire(1)
        h.answer(lastRead(h), true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
        h.fire(0.3) // the resumed turn hears again after its short delay
        assert.equal(h.calls.listen.length, n + 1, `${error}: hands-free did not come back by itself`)
        assert.equal(devices(h), 0, `${error}: the device's recogniser listened`)
      }
    }

    // The owner's choice to use this device when hosted recognition is unavailable does not make a busy
    // microphone the device's to open: the same microphone is busy for it too.
    {
      const h = await open([true, { available: true, name: 'Soniox' }, 200])
      h.prefs[REC] = 'hosted'
      h.prefs[FALLBACK] = 'device'
      h.vm.call('act', 'voice.talk')
      const n = h.calls.listen.length
      h.vm.call('speech', { error: 'audio_failed' })
      assert.equal(h.calls.listen.length, n, 'the device recogniser was started for a busy microphone')
      assert.match(h.sheet(), /The microphone is busy\. Tap to try again\./)
    }

    // The link drops and the redial waits; meanwhile the daemon says the allowance is spent. The redial
    // does not become the device's listen.
    {
      const h = await open([true, { available: true, name: 'Soniox' }, 200])
      h.prefs[REC] = 'hosted'
      h.vm.call('act', 'voice.talk')
      h.vm.call('speech', { text: 'so far', final: false, engine: 'hosted' })
      h.vm.call('speech', { error: UNREACHED })
      h.capability('recognition', { available: false, reason: ALLOWANCE, back_at: wallNow() + 3600 })
      h.fire(0.5)
      assert.equal(devices(h), 0, 'the redial was the device recogniser')
      assert.equal(h.vm.call('listening'), false)
      assert.match(h.sheet(), /so far/)
    }

    // Hands-free pauses when recognition is unavailable.
    {
      const h = await open([true, { available: true, name: 'Soniox' }, 200])
      h.prefs[REC] = 'hosted'
      h.vm.call('act', 'voice.talk.long_press')
      assert.equal(h.vm.call('state').voice.sticky, true)
      assert.equal(h.calls.listen.at(-1)[0].hosted, true)
      h.vm.call('speech', { error: `hosted: ${ALLOWANCE}` })
      assert.equal(h.vm.call('state').voice.sticky, true)
      const n = h.calls.listen.length
      h.clock.t += 61
      h.fire(1)
      h.answer(lastRead(h), true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
      assert.equal(h.calls.listen.length, n + 1, 'recognition recovered')
      assert.equal(devices(h), 0)
    }
    {
      const h = await open([true, { available: true, name: 'Soniox' }, 200])
      h.prefs[REC] = 'hosted'
      h.vm.call('act', 'voice.talk.long_press')
      h.vm.call('speech', { text: '', final: true, engine: 'hosted' })
      // The turn is closed from outside (as a voice about to speak would) and the allowance runs out
      // before the next read reopens it.
      h.vm.call('act', 'voice.talk')
      h.vm.call('speech', { text: '', final: true, engine: 'hosted' })
      h.vm.call('act', 'voice.settings')
      h.capability('recognition', { available: false, reason: ALLOWANCE, back_at: wallNow() + 3600 })
      h.vm.call('act', 'voice.settings')
      h.fire(1)
      h.answer(lastRead(h), true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
      assert.equal(h.vm.call('state').voice.sticky, true)
      assert.equal(devices(h), 0)
    }

    // A tap waiting for hosted recognition belongs to this foreground interval only.
    for (const phase of ['inactive', 'background']) {
      const h = await pad(caps)
      h.prefs[REC] = 'hosted'
      h.vm.call('open')
      h.answer(0, true, page(false, 1, []), 200)
      h.sheet()
      h.vm.call('act', 'voice.talk')
      h.vm.call('lifecycle', phase)
      h.vm.call('lifecycle', 'active')
      h.capability('recognition', { available: true, name: 'Soniox' })
      assert.equal(h.calls.listen.length, 0, 'a late recognition row opened the microphone after ' + phase)
      h.vm.call('act', 'voice.talk')
      assert.equal(h.calls.listen.length, 1, 'fresh foreground tap listens')
      h.vm.call('speech', { text: 'keep these words', final: false, engine: 'hosted' })
      const before = h.calls.request.length
      h.vm.call('lifecycle', phase)
      h.vm.call('act', 'voice.test.0')
      h.vm.call('act', 'voice.talk.long_press')
      h.vm.call('speech', { text: 'late words', final: true, confirmed: true, engine: 'hosted' })
      h.vm.call('lifecycle', 'active')
      h.sheet()
      assert.equal(h.calls.listen.length, 1)
      assert.equal(h.calls.speak.length, 0)
      assert.equal(h.calls.play_audio.length, 0)
      assert.equal(h.vm.call('state').draft, 'keep these words')
      assert.equal(h.vm.call('listening'), false)
      assert.equal(h.calls.request.slice(before).filter(r => r[0] === 'POST').length, 0, 'no background send')
    }

    // Before the Mac's recognition row has come: a tap waits for it, and then listens hosted, or not at all.
    for (const [res, hosted] of [[{ available: true, name: 'Soniox' }, true], [{ available: false, reason: ALLOWANCE, back_at: wallNow() + 3600 }, false]]) {
      const h = await pad(caps)
      h.prefs[REC] = 'hosted'
      h.vm.call('open')
      h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
      h.sheet()
      h.vm.call('act', 'voice.talk')
      assert.equal(h.calls.listen.length, 0, 'listened on a guess')
      h.capability('recognition', res)
      if (hosted) {
        assert.equal(h.calls.listen.length, 1)
        assert.equal(h.calls.listen[0][0].hosted, true)
      } else {
        assert.equal(h.calls.listen.length, 0)
        assert.match(h.sheet(), /Voice off/)
      }
    }

    // The setting is shared, like the others: a row when chosen here, taken from the Mac when chosen later there.
    {
      const h = await open([true, { available: false, reason: ALLOWANCE, back_at: wallNow() + 3600 }, 200])
      h.prefs[REC] = 'hosted'
      h.fire(1)
      h.answer(lastRead(h), true, { ...page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), voice: { rev: 1, recognition: 'hosted' } }, 200)
      h.vm.call('act', 'voice.settings')
      h.vm.call('act', 'voice.fallback.device')
      assert.equal(h.rows("SELECT value FROM setting WHERE name = 'jevonsVoiceFallback'")[0]?.value, '"device"')
      // An hour after the choice here, which is dated past the Mac's time for the settings it gave
      // (replica.mjs dates those ahead of this pad's clock).
      const later = h.rows("SELECT at FROM setting WHERE name = 'jevonsVoiceFallback'")[0].at + 3600_000
      h.fire(1)
      h.answer(lastRead(h), true, { ...page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), voice: { rev: 3, recognition: 'hosted', fallback: 'off', at: { recognition: later, fallback: later } } }, 200)
      assert.equal(h.prefs[FALLBACK], 'off')
      h.vm.call('act', 'voice.settings')
      h.vm.call('act', 'voice.talk')
      assert.equal(h.calls.listen.length, 0)
    }

    // Push-to-talk: holding the talk key while voice is off opens nothing.
    {
      const h = await pad([...caps, 'hardware_keys', 'haptics'])
      h.prefs[REC] = 'hosted'
      h.vm.call('open')
      h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
      h.sheet()
      h.capability('recognition', { available: false, reason: ALLOWANCE, back_at: wallNow() + 3600 })
      h.sheet()
      h.vm.call('key', { key: 'volume_down', phase: 'down', repeat: 0, t: h.clock.t })
      h.clock.t += 0.4
      if (h.calls.after.some((t) => t && t[0] === 0.4)) h.fire(0.4)
      h.vm.call('key', { key: 'volume_down', phase: 'up', repeat: 0, t: h.clock.t })
      assert.equal(h.calls.listen.length, 0, 'the talk key listened while voice is off')
    }
  }

  // Changing the recognition source while a hosted listen runs stops its capture and socket at once, and
  // nothing more is sent: from the gear, or from the Mac in the chat's poll.
  {
    const lastRead = (h) => h.calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread'))
    const mid = async (change) => {
      const h = await open([true, { available: true, name: 'Soniox' }, 200])
      h.prefs[REC] = 'hosted'
      h.vm.call('act', 'voice.talk')
      assert.equal(h.calls.listen.at(-1)[0].hosted, true)
      h.vm.call('speech', { text: 'half a sentence', final: false, engine: 'hosted' })
      const stops = h.calls.stop_listening.length
      change(h)
      assert.equal(h.calls.stop_listening.length, stops + 1, 'the hosted capture is stopped at once')
      assert.equal(h.vm.call('listening'), false)
      assert.equal(h.calls.listen.filter((l) => l[0].hosted).length, 1, 'no hosted listen is started again')
      // What the daemon still sends is dropped.
      h.vm.call('speech', { text: 'half a sentence more', final: true, engine: 'hosted' })
      assert.equal(h.vm.call('listening'), false)
    }
    await mid((h) => h.vm.call('act', 'voice.recognise.device'))
    await mid((h) => {
      h.fire(1)
      h.answer(lastRead(h), true, { ...page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), voice: { rev: 1, recognition: 'device' } }, 200)
      assert.equal(h.prefs[REC], 'device', 'the Mac changed it')
    })
    // A host that answers the stop before stop_listening returns: its final words are not taken, because
    // the module is already idle (they would have been sent as a turn, or written over the draft).
    {
      const h = await open([true, { available: true, name: 'Soniox' }, 200])
      h.prefs[REC] = 'hosted'
      h.vm.call('act', 'voice.talk')
      h.vm.call('speech', { text: 'not for sending', final: false, engine: 'hosted' })
      const sends = () => h.calls.request.filter((r) => r[1] === 'owner_message').length
      const before = sends()
      h.hooks.stop = () => h.vm.call('speech', { text: 'not for sending more', final: true, engine: 'hosted' })
      h.vm.call('act', 'voice.recognise.device')
      assert.equal(h.vm.call('listening'), false)
      assert.equal(sends(), before, 'a final that arrived inside stop_listening was sent as a turn')
      assert.doesNotMatch(h.sheet(), /not for sending more/)
    }
    // Choosing hosted again while it listens is no change.
    const h = await open([true, { available: true, name: 'Soniox' }, 200])
    h.prefs[REC] = 'hosted'
    h.vm.call('act', 'voice.talk')
    const stops = h.calls.stop_listening.length
    h.vm.call('act', 'voice.recognise.hosted')
    assert.equal(h.calls.stop_listening.length, stops)
    assert.equal(h.vm.call('listening'), true)
  }

  // A host that does not declare it is never asked, whatever the daemon holds.
  {
    const h = await pad(['speech', 'speech_on_device', 'speak'])
    h.prefs[REC] = 'hosted'
    h.vm.call('open')
    h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
    h.sheet()
    h.capability('recognition', { available: true, name: 'Soniox' })
    h.vm.call('act', 'voice.talk')
    assert.equal(h.calls.listen.length, 0, "a saved hosted choice must never silently use the local recogniser")
    assert.match(h.sheet(), /Voice off/)
  }
}
// The talk key (🎯T148.1): the module asks the host for volume-down only while the microphone can
// be used; a hold talks and letting go sends; every other press does the key's own job, from here.
{
  const h = await pad(['speech', 'speech_on_device', 'speak', 'hardware_keys', 'haptics'])
  const { vm, calls, clock } = h
  const sends = () => calls.request.filter((r) => r[1] === 'owner_message')
  const key = (phase, repeat = 0, extra = {}) => vm.call('key', { key: 'volume_down', phase, repeat, t: clock.t, ...extra })
  const hold = () => { key('down'); clock.t += 0.4; h.fire(0.4) }
  vm.call('open')
  h.sheet()
  assert.equal(calls.capture_keys.length, 0, 'no key is asked for before the chat can listen')
  h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  h.sheet()
  assert.deepEqual(calls.capture_keys.at(-1)[0], ['volume_down'])
  h.sheet()
  assert.equal(calls.capture_keys.length, 1, 'asked once, not at every redraw')

  // A short press: one volume step down, on release, and no microphone.
  key('down'); clock.t += 0.1; key('up')
  assert.deepEqual(calls.adjust_volume.map((a) => a[0]), [-1])
  assert.equal(vm.call('listening'), false)
  assert.equal(calls.after.some((t) => t && t[0] === 0.4), false, 'the hold timer went with the release')

  // A hold: the microphone opens with a tick, the volume does not move, a pause does not end the
  // turn while the key is down, and letting go sends what was said.
  const listens = calls.listen.length
  hold()
  assert.equal(vm.call('listening'), true)
  assert.equal(calls.listen.length, listens + 1)
  assert.deepEqual(calls.haptic.at(-2), ['heavy'])
  key('down', 1); key('down', 2)
  vm.call('speech', { text: 'ship the build', final: false })
  for (let i = 0; i < 40; i++) h.fire(0.25)
  assert.equal(vm.call('listening'), true, 'a long pause mid-hold is not the end of the turn')
  const nsent = sends().length
  key('up')
  vm.call('speech', { text: 'ship the build', final: true })
  assert.equal(vm.call('listening'), false)
  assert.equal(sends().length, nsent + 1)
  assert.equal(sends().at(-1)[2].text, 'ship the build')
  assert.equal(calls.adjust_volume.length, 1, 'a hold never moves the volume')
  h.answer(calls.request.length - 1, true, { message_id: 'k1', delivery: 'started' }, 200)

  // A hold in which nothing is heard, over words already typed, does not send them.
  vm.call('act', 'chat.draft', 'half a thought')
  hold(); key('up')
  vm.call('speech', { text: '', final: true })
  assert.equal(sends().length, nsent + 1)
  assert.equal(vm.call('state').draft, 'half a thought')
  vm.call('act', 'chat.draft', '')

  // A release the host never saw (the app lost the keys): nothing is sent, the words stay.
  hold()
  vm.call('speech', { text: 'do not send this', final: false })
  key('up', 0, { canceled: true })
  vm.call('speech', { text: 'do not send this', final: true })
  assert.equal(sends().length, nsent + 1)
  assert.equal(vm.call('state').draft, 'do not send this')
  vm.call('act', 'chat.draft', '')

  // The draft tapped mid-hold hands the words over; the release then does nothing.
  hold()
  vm.call('speech', { text: 'edit me first', final: false })
  vm.call('act', 'chat.draft.tap')
  key('up')
  assert.equal(sends().length, nsent + 1)
  assert.equal(vm.call('state').draft, 'edit me first')
  assert.equal(calls.adjust_volume.length, 1)
  vm.call('act', 'chat.draft', '')

  // While the microphone is open by a tap the key is only a volume key: a hold steps at each
  // repeat, as the system does, and a short press steps once.
  vm.call('act', 'voice.talk')
  key('down'); key('down', 1); key('down', 2); key('up')
  assert.equal(calls.adjust_volume.length, 3)
  key('down'); key('up')
  assert.equal(calls.adjust_volume.length, 4)
  assert.equal(vm.call('listening'), true)
  vm.call('act', 'chat.draft.tap')

  // Another key is not this module's, and the app leaving the front gives the key back.
  vm.call('key', { key: 'volume_up', phase: 'down', repeat: 0, t: clock.t })
  assert.equal(calls.adjust_volume.length, 4)
  vm.call('lifecycle', 'background')
  assert.equal(Object.keys(calls.capture_keys.at(-1)[0]).length, 0)
}

// A host without hardware keys is never asked for one.
{
  const h = await pad(['speech', 'speech_on_device', 'speak'])
  h.vm.call('open')
  h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  h.sheet()
  assert.equal(h.calls.capture_keys.length, 0)
}

// Review findings 1-3 and 5: one owner of the draft. Only the voice turn that owns the draft may
// send it, with words it heard itself, on a real final; an edit, a tap, a key let go or the app
// going behind takes it at once and calls off every scheduled restart.
{
  const h = await pad(['speech', 'speech_on_device', 'speak', 'hardware_keys', 'haptics'])
  const { vm, calls, clock } = h
  const sends = () => calls.request.filter((r) => r[1] === 'owner_message')
  const pending = (sec) => calls.after.some((t) => t && t[0] === sec)
  const drain = (sec, n = 60) => { for (let i = 0; i < n && pending(sec); i++) h.fire(sec) }
  vm.call('open')
  h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Should I merge the branch today?' }]), 200)
  h.sheet()
  let nsent = sends().length

  // 1a. A silent turn over typed words: the mic is tapped to stop, nothing was said. The typed words
  // are not sent: no speech came from this turn.
  vm.call('act', 'chat.draft', 'typed but not finished')
  vm.call('act', 'voice.talk')
  vm.call('act', 'voice.talk')
  vm.call('speech', { text: '', final: true })
  assert.equal(sends().length, nsent, '1a: a silent turn sent typed words')
  assert.equal(vm.call('state').draft, 'typed but not finished')
  vm.call('act', 'chat.draft', '')

  // 1b. An edit after the stop and before the final: the final does not send the edited draft.
  vm.call('act', 'voice.talk')
  vm.call('speech', { text: 'ship it', final: false })
  vm.call('act', 'voice.talk') // stop: the turn is ending, the final is awaited
  vm.call('act', 'chat.draft', 'ship it, but not yet')
  vm.call('speech', { text: 'ship it', final: true })
  drain(0.25)
  assert.equal(sends().length, nsent, '1b: an edit made while ending was sent by the late final')
  assert.equal(vm.call('state').draft, 'ship it, but not yet')
  assert.equal(vm.call('listening'), false)
  vm.call('act', 'chat.draft', '')

  // 2. "Don't merge the branch today" after "Should I merge the branch today?" is not erased.
  vm.call('act', 'voice.talk')
  h.hear("Don't merge the branch today")
  h.tapSend()
  assert.equal(vm.call('state').draft, "Don't merge the branch today", '2: the answer was erased as an echo')
  assert.match(h.sheet(), /Send it if you said it/)
  vm.call('act', 'chat.send')
  assert.equal(sends().length, nsent + 1)
  assert.equal(sends().at(-1)[2].text, "Don't merge the branch today")
  h.answer(calls.request.length - 1, true, { message_id: 'o1', delivery: 'started' }, 200)
  nsent = sends().length

  // 3a. A hold whose first words arrive after the release: they are sent once the final arrives. Over
  // typed words they are added to the draft and it is not sent: that is an edit, and the owner's to send.
  const key = (phase, repeat = 0) => vm.call('key', { key: 'volume_down', phase, repeat, t: clock.t })
  key('down'); clock.t += 0.4; h.fire(0.4)
  assert.equal(vm.call('listening'), true)
  key('up') // nothing heard yet
  vm.call('speech', { text: 'hold it until Monday', final: true })
  assert.equal(sends().length, nsent + 1, '3a: the first words after the release were dropped')
  assert.equal(sends().at(-1)[2].text, 'hold it until Monday')
  h.answer(calls.request.length - 1, true, { message_id: 'o2', delivery: 'started' }, 200)
  nsent = sends().length
  vm.call('act', 'chat.draft', 'About the release:')
  key('down'); clock.t += 0.4; h.fire(0.4)
  key('up')
  vm.call('speech', { text: 'hold it until Monday', final: true })
  assert.equal(sends().length, nsent, '3a: words said into a typed draft were sent by the turn')
  assert.equal(vm.call('state').draft, 'About the release: hold it until Monday')
  vm.call('act', 'chat.send')
  assert.equal(sends().at(-1)[2].text, 'About the release: hold it until Monday')
  h.answer(calls.request.length - 1, true, { message_id: 'o3', delivery: 'started' }, 200)
  nsent = sends().length

  // 3b. A new bundle takes up a listen it found under way; a tap on the box before it does calls
  // that off. So does the app going behind.
  for (const interrupt of [() => vm.call('act', 'chat.draft.tap'), () => vm.call('lifecycle', 'background')]) {
    vm.call('lifecycle', 'active')
    vm.call('act', 'voice.talk')
    assert.equal(vm.call('listening'), true)
    vm.call('restore', vm.call('save'))
    const listens = calls.listen.length
    interrupt()
    drain(0.3)
    assert.equal(calls.listen.length, listens, '3b: a scheduled restart listened after it was called off')
    assert.equal(vm.call('listening'), false)
    drain(1, 3)
  }
  vm.call('lifecycle', 'active')
  vm.call('act', 'chat.draft', '')

  // 5. The recogniser fails instead of giving the final (a hosted socket lost while ending): the
  // words heard so far are kept, unsent.
  vm.call('act', 'voice.talk')
  vm.call('speech', { text: 'deploy to the Fold', final: false })
  vm.call('act', 'voice.talk')
  vm.call('speech', { error: 'hosted: the last words did not arrive' })
  assert.equal(sends().length, nsent, '5: a lost final sent partial words')
  assert.equal(vm.call('state').draft, 'deploy to the Fold')
  assert.doesNotMatch(h.sheet(), /did not arrive/)
  vm.call('act', 'chat.draft', '')
}

// Review finding 1: an edit between hands-free turns is never sent with the next speech. Typing
// while the reply is said pauses hands-free; the microphone does not reopen over the typed words.
{
  const h = await pad(['speech', 'speak'])
  const { vm, calls } = h
  const sends = () => calls.request.filter((r) => r[1] === 'owner_message')
  vm.call('open')
  h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  vm.call('act', 'voice.talk.long_press')
  h.hear('first question')
  for (let i = 0; i < 12; i++) h.fire(0.25)
  vm.call('speech', { text: '', final: true })
  h.answer(calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)
  h.fire(0)
  h.answer(calls.request.length - 1, true, page(false, 3, [
    { id: 'i2', position: 2, from: 'owner', text: 'first question', message_id: 'm2' },
    { id: 'i3', position: 3, from: 'agent', text: 'An answer.' } ]), 200)
  assert.equal(calls.speak.at(-1)[0].text, 'An answer.')
  const nsent = sends().length, listens = calls.listen.length
  vm.call('act', 'chat.draft', 'half typed')
  vm.invoke(calls.speak.at(-1)[1], { finished: true })
  for (let i = 0; i < 5 && calls.after.some((t) => t && t[0] === 0.7); i++) h.fire(0.7)
  assert.equal(calls.listen.length, listens, '1c: hands-free reopened over a typed draft')
  assert.equal(sends().length, nsent)
  assert.equal(vm.call('state').draft, 'half typed')
  assert.match(h.sheet(), /Hands-free paused/)
}

// The device's own voice says a reply in the daemon's spoken form (🎯T160), asked for by name as
// a clip is, and never as text from the pad; without an answer it says the plain words.
{
  const { vm, calls, answer, fire, hear, tapSend, daemonWords } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  let at = 2
  const turn = (words, reply) => {
    vm.call('act', 'voice.talk')
    hear(words)
    tapSend()
    answer(calls.request.findLastIndex((r) => r[1] === 'owner_message'), true, { message_id: 'm' + at, delivery: 'started' }, 200)
    fire(0)
    answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, at + 1, [
      { id: 'i' + at, position: at, from: 'owner', text: words, message_id: 'm' + at },
      { id: 'i' + (at + 1), position: at + 1, from: 'agent', text: reply }]), 200)
    at += 2
  }
  daemonWords.text = () => 'The question mark or ellipsis sits in a little circle.'
  turn('first', 'The `?` or `…` sits in a little circle.')
  assert.deepEqual(calls.words.at(-1).slice(0, 3), ['WISH', 'speech_wish', { thread: 'thread-jevons', message: 'i3' }], 'the reply is named, never sent as text')
  assert.equal(calls.speak.at(-1)[0].text, 'The question mark or ellipsis sits in a little circle.')
  vm.invoke(calls.speak.at(-1)[1], { finished: true })
  // The daemon did not answer: the reply is not said in its own words, which are unmasked (a
  // code in it would be read aloud), and the owner is told it was not said.
  daemonWords.text = null
  const spoke = calls.speak.length
  turn('second', 'Your code is 492817.')
  assert.equal(calls.speak.length, spoke, 'no unmasked words are said')
  assert.doesNotMatch(String(vm.call('toast') ?? ''), /speak/, 'whether it was said is never shown')
}
// A hot swap waits for idle (docs/pad-modules.md): the host asks app.busy() before it swaps. Busy while
// listening, while a turn ends, while a reply is said, and while unsent words are in the box; not
// otherwise. A swap that arrives during a listen is held until the listen ends, and nothing is lost:
// the turn goes once, as dictated, and the new bundle carries on from there.
{
  const h = await pad(['speech', 'speak'])
  const { vm, calls } = h
  const sends = () => calls.request.filter((r) => r[1] === 'owner_message')
  vm.call('open')
  h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  assert.equal(vm.call('busy'), false, 'idle')
  vm.call('act', 'chat.draft', 'typed, not sent')
  assert.equal(vm.call('busy'), true, 'unsent words')
  vm.call('act', 'chat.draft', '')
  assert.equal(vm.call('busy'), false)
  // The host's rule, as PadSession/PadRuntime keep it: hold a new bundle while busy, swap at the first idle.
  let held = null
  const swaps = []
  const arrive = (name) => { held = name; settle() }
  const settle = () => { if (held && !vm.call('busy')) { swaps.push(held); held = null; vm.call('restore', vm.call('save')) } }
  const n = sends().length
  vm.call('act', 'voice.talk')
  vm.call('speech', { text: 'ship the build', final: false })
  arrive('bundle B')
  assert.deepEqual(swaps, [], 'a swap arriving mid-listen is held')
  assert.equal(vm.call('listening'), true, 'and the listen goes on')
  vm.call('speech', { text: 'ship the build today', final: false })
  settle()
  assert.deepEqual(swaps, [], 'still held while the owner talks')
  vm.call('act', 'voice.talk')
  settle()
  assert.deepEqual(swaps, [], 'held while the turn ends')
  vm.call('speech', { text: 'ship the build today', final: true })
  settle()
  assert.deepEqual(swaps, ['bundle B'], 'swapped once the listen ended')
  assert.equal(sends().length, n + 1, 'the turn went once')
  assert.equal(sends().at(-1)[2].text, 'ship the build today', 'whole')
  assert.equal(sends().at(-1)[2].spoken, true, 'as dictated')
  assert.equal(vm.call('listening'), false, 'and the new bundle did not open the microphone again')
}
// What was said stays with the message it became, in memory only: the words the recogniser was
// unsure of are named only on the edit bar. No audio is kept or offered (the owner,
// 2026-12-15), and what earlier bundles saved of it goes.
for (const finalDoubts of [['t3'], undefined]) {
  const caps = ['speech', 'speech_on_device', 'speech_hosted', 'speak', 'audio_play', 'speech_doubts']
  const OLD = 'jevonsVoiceClips'
  const saved = { by_name: { old: { clips: ['00112233aabbccdd'], doubts: ['secret'], at: 1 } }, order: ['old'] }
  const h = await pad(caps, { jevonsVoiceRecognition: 'hosted', [OLD]: saved })
  h.vm.call('open')
  h.answer(0, true, { ...page(false, 1, [{ id: 'i1', position: 0, from: 'agent', text: 'Earlier.' }]), edits: true }, 200)
  h.sheet()
  h.capability('recognition', { available: true })
  // The first read of the thread removes what earlier bundles saved.
  h.fire(1)
  h.answer(h.calls.request.length - 1, true, { ...page(false, 1, [{ id: 'i1', position: 0, from: 'agent', text: 'Earlier.' }]), edits: true }, 200)
  assert.ok(h.prefs[OLD] == null, 'the old clips preference is gone')

  // Words the owner takes over and leaves in the draft say which of them the recogniser doubted.
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { text: 'ask jevons now', final: false, engine: 'hosted', doubts: ['jevons'] })
  h.vm.call('act', 'chat.draft', 'ask jevons now please')
  assert.match(h.sheet(), /Not sure of: jevons/, 'the draft says which words were doubted')
  h.vm.call('act', 'chat.draft', '')
  assert.doesNotMatch(h.sheet(), /Not sure of/)

  // A dictation of two listens: the recogniser doubted "jevons" in the first, and "t3" in the
  // second. A clip id from an older host is ignored.
  h.vm.call('act', 'voice.talk')
  assert.equal(h.calls.listen.at(-1)[0].hosted, true)
  h.vm.call('speech', { text: 'ask jevons', final: false, engine: 'hosted', doubts: ['jevons'] })
  h.vm.call('speech', { text: 'ask jevons', final: true, confirmed: true, engine: 'hosted', clip: '00112233aabbccdd', doubts: ['jevons'] })
  h.vm.call('speech', { text: 'about t3 code', final: false, engine: 'hosted', doubts: ['t3'] })
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { text: 'about t3 code', final: true, confirmed: true, engine: 'hosted', doubts: finalDoubts })
  const send = h.calls.request.findLast((r) => r[1] === 'owner_message')
  assert.ok(send, 'the turn was sent')
  assert.equal(send[2].text, 'ask jevons about t3 code')
  assert.equal(send[2].spoken, true)
  assert.doesNotMatch(JSON.stringify(send[2]), /00112233|clip/, 'no clip goes to the daemon')
  assert.doesNotMatch(JSON.stringify(h.prefs), /doubts|00112233/, 'nothing of the dictation but its words is saved on the device')

  // It arrives in the thread under the name this pad gave it.
  const id = 'mcp:lab:thread-send:jevons-pad-' + send[2].key
  h.vm.invoke(send[3], true, { message_id: id, delivery: 'steered' }, 200)
  h.fire(0)
  h.answer(h.calls.request.length - 1, true, { ...page(false, 2, [
    { id: 'i1', position: 0, from: 'agent', text: 'Earlier.' },
    { id: 'i2', position: 1, from: 'owner', text: 'ask jevons about t3 code', message_id: id },
  ]), edits: true }, 200)
  const bubbles = []
  JSON.parse(h.sheet(), (_, node) => {
    if (node?.type === 'text' && node.text?.startsWith('ask ')) bubbles.push(node)
    return node
  })
  assert.deepEqual(bubbles.map(n => n.text), [send[2].text], 'confidence must never change the displayed words')
  assert.ok(!bubbles[0].markdown && !bubbles[0].font.italic, 'dictation stays plain text')

  // A bundle swap transfers the edit hints in memory with the open chat.
  const handover = h.vm.call('save')
  h.vm.call('fresh_module')
  h.vm.call('restore', handover)
  // The edit bar of that message names the doubted words on a row of its own, and offers no audio.
  const owner = h.vm.call('state').messages.find((m) => m.from === 'owner')
  h.vm.call('act', `chat.bubble.${owner.key}.long_press`)
  const bar = h.sheet()
  assert.match(bar, /Editing an earlier message/)
  assert.match(bar, finalDoubts ? /Not sure of: jevons, t3"/ : /Not sure of: jevons"/,
    'a confident final clears provisional doubts without losing those of earlier listens')
  assert.doesNotMatch(bar, /voice\.replay|Play what I said/)
  assert.ok(bar.indexOf('chatEditBar') < bar.indexOf('voiceDoubtsRow'), 'on its own row')
  assert.doesNotMatch(bar.slice(bar.indexOf('voiceDoubtsRow')), /chat\.edit\.cancel/)
  assert.ok(h.calls.play_audio.every((c) => !('clip' in c[0])), 'nothing of the owner\'s voice is played')

  // The settings say nothing of clips.
  h.vm.call('act', 'chat.edit.cancel')
  h.vm.call('act', 'voice.settings')
  assert.doesNotMatch(h.sheet(), /voice clips|voice\.clips/i)
}

// How quickly a dictation's first words came is state on the device database (the Overseer,
// 2026-12-15): the dictation's own row, keyed by its id (the direct link's session), carries the
// route, whether the key was warm, and the milliseconds from the tap to the first word, written
// once. None of it is shown.
{
  const caps = ['speech', 'speech_on_device', 'speech_hosted', 'speak', 'audio_play', 'speech_direct']
  const h = await pad(caps, { jevonsVoiceRecognition: 'hosted' })
  h.vm.call('open')
  h.answer(0, true, page(false, 1, [{ id: 'i1', position: 0, from: 'agent', text: 'Earlier.' }]), 200)
  h.sheet()
  h.capability('recognition', { available: true })
  for (const at of h.calls.after.keys()) if (h.calls.after[at] && h.calls.after[at][0] === 0) { const t = h.calls.after[at]; h.calls.after[at] = null; h.vm.invoke(t[1]) }
  h.vm.call('rebind', 'thread-jevons')

  // Direct, with a warm key.
  h.vm.call('act', 'voice.talk')
  const listen = h.calls.listen.at(-1)[0]
  assert.equal(listen.hosted, true)
  const started = h.rows('SELECT id, thread_id, route, warm_key, first_words_ms FROM dictation')
  assert.equal(started.length, 1, 'the dictation is a row from the tap')
  assert.equal(started[0].first_words_ms, null)
  if (listen.direct) assert.equal(listen.session, started[0].id, 'keyed by the direct link\'s session id')
  h.vm.call('speech', { text: 'ship', final: false, engine: 'direct', first_words_ms: 812, warm: true })
  h.vm.call('speech', { text: 'ship it', final: false, engine: 'direct', first_words_ms: 999, warm: false })
  let row = h.rows('SELECT route, warm_key, first_words_ms FROM dictation WHERE id = ?', [started[0].id])[0]
  assert.deepEqual(row, { route: 'direct', warm_key: 1, first_words_ms: 812 }, 'written once, from the first words')
  assert.doesNotMatch(h.sheet(), /812|first_words/, 'never on the owner\'s screen')
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { text: 'ship it', final: true, confirmed: true, engine: 'direct' })

  // The relay standing in, with no key: route relay, warm unknown.
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { text: 'and test', final: false, engine: 'hosted', relayed: 'Soniox refused', first_words_ms: 1650 })
  const all = h.rows('SELECT route, warm_key, first_words_ms FROM dictation ORDER BY pk')
  assert.equal(all.length, 2, 'each dictation its own row')
  assert.deepEqual(all[1], { route: 'relay', warm_key: null, first_words_ms: 1650 })
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { text: 'and test', final: true, confirmed: true, engine: 'hosted' })

  // How each ended is on its row, once: both stopped with their words.
  const ends = () => h.rows('SELECT outcome, problem, ended_at IS NOT NULL AS ended FROM dictation ORDER BY pk')
  assert.deepEqual(ends(), [{ outcome: 'stopped', problem: null, ended: 1 }, { outcome: 'stopped', problem: null, ended: 1 }])

  // A listen that ends without sending (the app leaves the foreground) gets no final from the
  // host, yet its row is closed: an open row reads to the service as a microphone still streaming
  // (2026-12-23: a 2 min listen was reported as 10 min of silence).
  h.vm.call('act', 'voice.talk')
  assert.equal(ends().at(-1).outcome, 'listening')
  h.vm.call('lifecycle', 'background')
  assert.equal(h.vm.call('listening'), false)
  assert.deepEqual(ends().at(-1), { outcome: 'stopped', problem: null, ended: 1 }, 'a listen that sent nothing still ended its row')
  h.vm.call('lifecycle', 'active')

  // A module failure stops the listen, and says so.
  h.vm.call('act', 'voice.talk')
  h.vm.call('on_module_failure', { handler: 'on_action', rejected: false })
  assert.deepEqual(ends().at(-1), { outcome: 'interrupted', problem: 'a module failed', ended: 1 })

  // One left open (the app was killed mid-sentence) is closed as interrupted when the next starts.
  h.device.prepare("INSERT INTO dictation (id, thread_id, started_at) VALUES ('legacy', 'thread-jevons', 1)").run()
  h.device.prepare("INSERT INTO dictation (id, thread_id, started_at, outcome) VALUES ('killed', 'thread-jevons', 2, 'listening')").run()
  h.vm.call('act', 'voice.talk')
  assert.deepEqual(h.rows("SELECT outcome, ended_at FROM dictation WHERE id = 'legacy'"), [{ outcome: null, ended_at: null }], 'old timing-only rows have no known outcome')
  assert.deepEqual(h.rows("SELECT outcome, problem FROM dictation WHERE id = 'killed'"), [{ outcome: 'interrupted', problem: 'the app stopped while it listened' }])
  assert.equal(ends().at(-1).outcome, 'listening', 'the new one is under way')

  // A failure says what failed. The first end wins: words after it do not rewrite it.
  h.vm.call('speech', { error: 'Soniox did not answer within 4 s', engine: 'direct' })
  h.vm.call('speech', { text: 'late', final: true, confirmed: true, engine: 'direct' })
  assert.deepEqual(ends().at(-1), { outcome: 'failed', problem: 'Soniox did not answer within 4 s', ended: 1 })
}

// 🎯T1473: a recognition link that dropped for good (a host that cannot hear the audio again, or
// that tried for minutes) leaves the draft editable and unsent, and says nothing of it. A later
// confirmed final is another segment: it does not send the earlier audio. A turn that never
// dropped still sends.
{
  const UNREACHED = 'hosted: the Mac could not be reached for hosted recognition'
  const caps = ['speech', 'speech_on_device', 'speech_hosted', 'speech_confirmed', 'speak']
  const prefs = { jevonsVoiceRecognition: 'hosted' }
  const h = await pad(caps, prefs)
  const sends = () => h.calls.request.filter((r) => r[1] === 'owner_message')
  const walk = (node, visit) => {
    if (!node || typeof node !== 'object') return
    visit(node)
    for (const value of Object.values(node)) {
      if (Array.isArray(value)) value.forEach((item) => walk(item, visit))
      else walk(value, visit)
    }
  }
  const node = (id) => {
    let found = null
    walk(JSON.parse(h.sheet()), (item) => { if (item.id === id) found = item })
    return found
  }
  h.vm.call('open')
  h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  h.sheet()
  h.capability('recognition', { available: true, name: 'Soniox' })
  for (const at of h.calls.after.keys()) if (h.calls.after[at] && h.calls.after[at][0] === 0) { const t = h.calls.after[at]; h.calls.after[at] = null; h.vm.invoke(t[1]) }

  const quiet = () => { for (let i = 0; i < 12; i++) h.fire(0.25) }
  const finish = (text, confirmed) => {
    quiet()
    h.vm.call('speech', { text, final: true, confirmed, engine: 'hosted' })
  }

  // The link drops after a partial. The turn ends with those words still
  // unconfirmed: the draft stays and nothing is sent.
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { text: 'On the focus topic', final: false, engine: 'hosted' })
  const before = sends().length
  h.vm.call('speech', { error: UNREACHED })
  h.fire(0.5)
  finish('', true)
  assert.equal(sends().length, before, 'a dropped link sent the partial')
  assert.equal(h.vm.call('state').draft, 'On the focus topic')
  assert.equal(h.vm.call('listening'), false)
  assert.equal(node('chat.send').label, 'Send')
  assert.doesNotMatch(h.sheet(), /missing|lost its connection|listening was interrupted|Recovered after the app restarted|last words did not arrive/)

  // A bundle swap and a cold start both bring the words back, and say nothing.
  const row = h.rows("SELECT text, voice FROM thread_draft WHERE thread_id = 'thread-jevons'")[0]
  assert.equal(row.text, 'On the focus topic')
  assert.equal(row.voice, 1, 'they are still a dictation’s, for the next listen to park')
  h.vm.call('restore', h.vm.call('save'))
  assert.equal(h.vm.call('state').draft, 'On the focus topic')
  assert.doesNotMatch(h.sheet(), /missing|lost its connection/)
  const again = await pad(caps, prefs, { device: h.device })
  again.vm.call('open')
  again.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  again.sheet()
  assert.equal(again.vm.call('state').draft, 'On the focus topic', 'the draft comes back after a restart')
  assert.doesNotMatch(again.sheet(), /lost its connection|listening was interrupted|Recovered after the app restarted/)
  again.vm.close()

  // Typed words are not a broken dictation's: a dictation into them that the app is killed under
  // leaves them all in the box when the owner next speaks, and parks nothing.
  {
    const start = async (device) => {
      const p = await pad(caps, prefs, device ? { device } : {})
      p.vm.call('open')
      p.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
      p.sheet()
      p.capability('recognition', { available: true, name: 'Soniox' })
      return p
    }
    for (const [typed, kept] of [['Typed first.', true], ['', false]]) {
      const killed = await start()
      if (typed) killed.vm.call('act', 'chat.draft', typed)
      killed.vm.call('act', 'voice.talk')
      killed.vm.call('speech', { text: 'then said', final: false, engine: 'hosted' })
      const words = String(killed.vm.call('state').draft)
      assert.match(words, /then said/)
      const back = await start(killed.device)
      assert.equal(back.vm.call('state').draft, words)
      back.vm.call('act', 'voice.talk')
      assert.equal(back.vm.call('state').draft.trim(), kept ? words : '', kept ? 'the typed words were moved' : 'a broken dictation is parked')
      assert.equal(back.rows('SELECT text FROM parked_draft WHERE gone = 0').length, kept ? 0 : 1)
      back.vm.close()
    }
  }

  // The owner edits the whole draft and sends it once.
  h.vm.call('act', 'chat.draft', 'On the focus topic today')
  assert.equal(h.vm.call('state').draft, 'On the focus topic today')
  assert.equal(sends().length, before, 'editing the draft sent it')
  h.vm.call('act', 'chat.send')
  assert.equal(sends().length, before + 1, 'the manual send did not go once')
  assert.equal(sends().at(-1)[2].text, 'On the focus topic today')
  assert.equal(h.vm.call('state').draft, '')
  assert.doesNotMatch(h.sheet(), /lost its connection/)
  assert.equal(sends().length, before + 1, 'the manual send went again')

  // A confirmed final of a different segment does not prove the audio lost
  // in the gap, and does not send.
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { text: 'On the focus', final: false, engine: 'hosted' })
  h.vm.call('speech', { error: UNREACHED })
  h.fire(0.5)
  const mid = sends().length
  h.vm.call('speech', { text: 'Please review Monday', final: true, confirmed: true, engine: 'hosted' })
  assert.equal(sends().length, mid, 'a confirmed final of the next segment sent the earlier audio')
  assert.equal(h.vm.call('state').draft, 'On the focus Please review Monday')
  assert.equal(h.vm.call('listening'), true)
  finish('', true)
  assert.equal(sends().length, mid, 'ending the turn after that final sent it')
  assert.equal(h.vm.call('state').draft, 'On the focus Please review Monday')
  assert.doesNotMatch(h.sheet(), /missing|lost its connection/)
  h.vm.call('act', 'chat.draft', '')

  // The same pause, with no drop, still sends the confirmed words once.
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { text: 'Ship the build today', final: false, engine: 'hosted' })
  const normal = sends().length
  finish('Ship the build today', true)
  assert.equal(sends().length, normal + 1, 'a complete dictation was not sent')
  assert.equal(sends().at(-1)[2].text, 'Ship the build today')
  assert.equal(h.vm.call('state').draft, '')
  assert.doesNotMatch(h.sheet(), /lost its connection|listening was interrupted/)
}

// Draft and edit hints still match whole words in order and preserve spelling.
{
  const h = await pad([])
  const found = (text, doubts) => h.vm.call('doubted', text, doubts)
  assert.deepEqual(found('Send it to Jevons, please.', ['jevons']), ['Jevons'])
  assert.deepEqual(found("It's there", ["it's"]), ["It's"])
  assert.deepEqual(found('one two one', ['one', 'one']), ['one', 'one'])
  assert.deepEqual(found('café menu', ['café']), ['café'])
}

// Alerts take turns with the voice (soundturn.luau).
{
  const { vm, calls, answer, fire, sheet, hear, tapSend, clock, capability } = await pad(['speech', 'speak', 'audio_play', 'speech_direct'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  capability('speech', { available: true, name: 'Google Charon' })
  vm.call('act', 'voice.settings')
  vm.call('act', 'voice.source.hosted')
  vm.call('act', 'voice.settings')
  vm.call('rebind', 'thread-jevons')
  let at = 2
  const reply = (text) => {
    vm.call('act', 'voice.talk')
    hear('turn ' + at)
    tapSend()
    answer(calls.request.length - 1, true, { message_id: 'm' + at, delivery: 'started' }, 200)
    fire(0)
    answer(calls.request.length - 1, true, page(false, at + 1, [
      { id: 'i' + at, position: at, from: 'owner', text: 'turn ' + at, message_id: 'm' + at },
      { id: 'i' + (at + 1), position: at + 1, from: 'agent', text }]), 200)
    const id = 'i' + (at + 1)
    at += 2
    return id
  }
  const relayed = () => calls.request.filter((r) => r[1] === '/v1/speech').length

  // An alert that falls due while a reply is spoken neither cuts it off nor plays over it; it
  // sounds as soon as the reply ends. One that is sounding holds the next reply back, and the
  // owner opening the microphone stops it.
  reply('A long reply.')
  const plays = calls.play_audio.length, cuts = calls.stop_audio.length
  vm.call('alert')
  fire(0)
  assert.deepEqual([calls.play_audio.length, calls.stop_audio.length], [plays, cuts], 'the reply is said to its end')
  vm.invoke(calls.play_audio.at(-1)[1], { finished: true })
  fire(0.2)
  assert.equal(calls.play_audio.at(-1)[0].filename, 'alert.wav', 'then the alert')
  assert.equal(calls.stop_audio.length, cuts)
  vm.call('act', 'voice.talk')
  assert.equal(calls.stop_audio.length, cuts + 1, 'the microphone opens: the alert stops')
  const during = calls.play_audio.length
  vm.call('alert')
  fire(0)
  assert.equal(calls.play_audio.length, during, 'and none sounds while it records')
  vm.call('act', 'voice.talk')
}

// A ticker's alert is not lost to hands-free listening that has heard nothing: the microphone
// closes for it and opens again once it has sounded. Words being said are never cut off by one.
{
  const { vm, calls, answer, fire, sheet, hear, clock } = await pad(['speech', 'speak', 'audio_play'], { jevonsVoiceSource: 'device' })
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('act', 'voice.talk.long_press')
  assert.equal(vm.call('listening'), true, 'hands-free waits to hear the owner')
  const plays = calls.play_audio.length
  vm.call('alert')
  fire(0)
  assert.equal(calls.play_audio.at(-1)[0].filename, 'alert.wav', 'the alert sounds on time')
  assert.equal(calls.play_audio.length, plays + 1)
  assert.equal(vm.call('listening'), false, 'the microphone is shut while it does')
  vm.invoke(calls.play_audio.at(-1)[1], { finished: true })
  clock.t += 1
  fire(0.7)
  assert.equal(vm.call('listening'), true, 'and hands-free listens again after it')
  // Once the owner has begun to speak, the alert waits its turn and is shown, not sounded.
  vm.call('speech', { started: true })
  hear('half a sentence')
  const during = calls.play_audio.length
  vm.call('alert')
  fire(0.25)
  assert.equal(calls.play_audio.length, during, 'words being said are not cut off')
  assert.equal(vm.call('listening'), true)
}

// The direct voice link (owner, 2026-12-14): on a host that offers it, a hosted reply is fetched
// and played by the host itself and a hosted dictation streams from the host to the provider.
// Luau names what is wanted (the reply by thread and item, the dictation by its own id) and never
// sees, asks for or passes a credential. When the direct link cannot be made the relay through
// the Mac stands in, and the owner is told once why.
{
  const { vm, calls, answer, fire, sheet, hear, tapSend, capability, fetches } = await pad(['speech', 'speak', 'audio_play', 'speech_direct', 'speech_grant_id'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  capability('speech', { available: true, name: 'Google Charon' })
  vm.call('act', 'voice.settings')
  vm.call('act', 'voice.source.hosted')
  vm.call('act', 'voice.settings')
  vm.call('rebind', 'thread-jevons')
  let at = 2
  const reply = (text) => {
    vm.call('act', 'voice.talk')
    hear('turn ' + at)
    tapSend()
    answer(calls.request.length - 1, true, { message_id: 'm' + at, delivery: 'started' }, 200)
    fire(0)
    answer(calls.request.length - 1, true, page(false, at + 1, [
      { id: 'i' + at, position: at, from: 'owner', text: 'turn ' + at, message_id: 'm' + at },
      { id: 'i' + (at + 1), position: at + 1, from: 'agent', text }]), 200)
    const id = 'i' + (at + 1)
    at += 2
    return id
  }
  const relayed = () => calls.request.filter((r) => r[1] === '/v1/speech').length

  // Each fetch the host makes has a name of its own, which the Mac keeps for the grant it gives: the
  // report and the relayed retry carry it, so the Mac settles that grant and no other.
  const grantOf = () => calls.play_audio.at(-1)[0].speech.grant
  let id = reply('All is well.')
  const first = id, firstGrant = grantOf()
  assert.equal(typeof firstGrant, 'string')
  assert.deepEqual(calls.play_audio.at(-1)[0], { speech: { thread: 'thread-jevons', message: id, grant: firstGrant } }, 'the host is asked for the reply by name')
  assert.equal(relayed(), 0, 'the relay is not asked')
  assert.match(sheet(), /Speaking/)
  vm.invoke(calls.play_audio.at(-1)[1], { finished: true })
  assert.doesNotMatch(sheet(), /Speaking/)

  // The host could not make the link: the relay speaks the reply, and the owner is told why.
  id = reply('Still well.')
  const second = id, secondGrant = grantOf()
  assert.notEqual(secondGrant, firstGrant, 'each fetch has a name of its own')
  vm.invoke(calls.play_audio.at(-1)[1], { error: 'direct: the Mac could not be reached for the voice link' })
  assert.equal(relayed(), 1)
  assert.deepEqual(calls.request.at(-1).slice(0, 3), ['POST', '/v1/speech', { thread: 'thread-jevons', message: id, grant: secondGrant }], 'the relay names the grant it retries')
  vm.invoke(calls.request.at(-1)[3], true, { data: 'YWJj', mime: 'audio/mpeg' }, 200)
  vm.invoke(calls.play_audio.at(-1)[1], { finished: true })
  // Said on voice's own line once the speaker is quiet, where a toast would be hidden.
  assert.doesNotMatch(sheet(), /Direct voice link failed|Using the Mac/, 'the route is metadata, never shown')

  // A reply the Mac declines to have read is not read at all, by the relay or the device.
  const spoke = calls.speak.length
  reply('Reply declined')
  vm.invoke(calls.play_audio.at(-1)[1], { error: 'declined: No spoken paragraph.' })
  assert.equal(relayed(), 1)
  assert.equal(calls.speak.length, spoke)
  assert.doesNotMatch(sheet(), /Speaking/)

  // Nothing Luau handed the host names a credential.
  assert.doesNotMatch(JSON.stringify(calls.play_audio.filter((c) => c[0].speech).map((c) => c[0])), /key|header|authorization|token/i)

  // The Mac is told how each fetch of the host's own came out, so the charge it made when it gave the
  // credential is kept or given back by what Google did: a clip made, played or not; a failure with
  // Google's status; none for one the Mac declined, which was never charged.
  const direct = fetches
  assert.deepEqual(direct().map((d) => d.outcome), ['made', 'failed'], 'the first reply was made, the second failed')
  assert.deepEqual(direct()[0], { thread: 'thread-jevons', message: first, grant: firstGrant, outcome: 'made' })
  assert.deepEqual(direct()[1], { thread: 'thread-jevons', message: second, grant: secondGrant, outcome: 'failed' }, 'a failure with no status says none')
  id = reply('Over the minute.')
  const overGrant = grantOf()
  vm.invoke(calls.play_audio.at(-1)[1], { error: 'direct: Google declined the reply (429)' })
  assert.deepEqual(direct().at(-1), { thread: 'thread-jevons', message: id, grant: overGrant, outcome: 'failed', code: 429 })
  vm.invoke(calls.request.at(-1)[3], true, { data: 'YWJj', mime: 'audio/mpeg' }, 200) // the relay stands in
  vm.invoke(calls.play_audio.at(-1)[1], { finished: true })

  // An utterance the owner superseded while the host fetched it still has its fetch reported, as it
  // failed, and no relay follows: nothing else would tell the Mac.
  id = reply('Superseded.')
  const fetching = calls.play_audio.at(-1)[1], supersededGrant = grantOf()
  const sent = relayed()
  vm.call('act', 'voice.talk')
  vm.invoke(fetching, { error: 'direct: Google declined the reply (429)' })
  assert.deepEqual(direct().at(-1), { thread: 'thread-jevons', message: id, grant: supersededGrant, outcome: 'failed', code: 429 })
  assert.equal(relayed(), sent, 'a superseded utterance is not relayed')
}
// Every reply the agent finishes is said, in order, whole (2026-12-23). The Overseer answered with a
// story of one 974-character paragraph and then, in the same run, reported a worker's result: only
// the report was said, because only a run's last message was owed, and the story would have been
// cut to 500 characters. Now the story is said first, part by part (each part one fetch, named
// "<id>#part=N"), and the report waits for it: a newer reply never cuts one off. A part the system
// stops is taken up again at that part, not from the start.
{
  const { vm, calls, answer, fire, sheet, hear, tapSend, clock, capability } = await pad(['speech', 'speak', 'audio_play', 'speech_direct', 'speech_grant_id'])
  const story = JSON.parse(readFileSync(new URL('../../voice/testdata/spoken_parts.json', import.meta.url), 'utf8'))[1]
  assert.equal(story.parts.length, 3)
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  capability('speech', { available: true, name: 'Google Charon' })
  vm.call('act', 'voice.settings')
  vm.call('act', 'voice.source.hosted')
  vm.call('act', 'voice.settings')
  vm.call('rebind', 'thread-jevons')
  vm.call('act', 'voice.talk')
  hear('tell the story again')
  tapSend()
  answer(calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)
  fire(0)
  const owner = { id: 'i2', position: 2, from: 'owner', text: 'tell the story again', message_id: 'm2', run: 'r1' }
  const tale = { id: 'i3', position: 3, from: 'agent', text: story.text, run: 'r1' }
  // The story lands while the run goes on: it is said at once, not when the run ends.
  answer(calls.request.length - 1, true, page(true, 3, [owner, tale]), 200)
  const asked = () => calls.play_audio.filter((c) => c[0].speech).map((c) => c[0].speech.message)
  assert.deepEqual(asked(), ['i3#part=1'], 'the first part is asked for as soon as the story lands')
  // The report lands in the same run while the story is said: it waits.
  fire(0)
  const report = { id: 'i4', position: 4, from: 'agent', text: 'Run on Mac now starts cmux.', run: 'r1' }
  answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1] === '/v1/thread'), true, page(false, 4, [owner, tale, report]), 200)
  assert.deepEqual(asked(), ['i3#part=1'], 'a newer reply does not cut off the one being said')
  assert.match(sheet(), /Speaking/)
  vm.invoke(calls.play_audio.at(-1)[1], { finished: true })
  assert.deepEqual(asked(), ['i3#part=1', 'i3#part=2'], 'the next part follows the first')
  // The system stops the second part (a call): it is taken up again at that part, after the wait.
  vm.invoke(calls.play_audio.at(-1)[1], { finished: true, stopped: true })
  clock.t += 6
  fire(1)
  answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1] === '/v1/thread'), true, page(false, 4, [owner, tale, report]), 200)
  assert.deepEqual(asked(), ['i3#part=1', 'i3#part=2', 'i3#part=2'], 'resumed at the part it stopped in')
  vm.invoke(calls.play_audio.at(-1)[1], { finished: true })
  vm.invoke(calls.play_audio.at(-1)[1], { finished: true })
  assert.deepEqual(asked(), ['i3#part=1', 'i3#part=2', 'i3#part=2', 'i3#part=3', 'i4'], 'then the report, whole')
  vm.invoke(calls.play_audio.at(-1)[1], { finished: true })
  assert.doesNotMatch(sheet(), /Speaking/)
  vm.close()
}
// A voice's sample is never fetched from Google by the pad: the Mac keeps each sample once made, so
// a voice tried again plays at once and trying voices back and forth asks Google once for each. A
// pad whose host can fetch direct still asks the Mac, with no grant to name.
{
  const { vm, calls, answer, sheet, capability, fetches } = await pad(['speech', 'speak', 'audio_play', 'speech_direct', 'speech_grant_id'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  const status = { available: true, name: 'Google Charon', voice: 'au-charon', voice_scope: 'all pads' }
  const voices = { voices: [{ id: 'au-charon', name: 'Charon', accent: 'Australian', gender: 'male' },
    { id: 'gb-puck', name: 'Puck', accent: 'British', gender: 'male' }] }
  capability('speech', status)
  vm.call('act', 'voice.settings')
  capability('speech', status)
  capability('voices', voices)
  vm.call('act', 'voice.voices')
  capability('voices', voices)
  sheet()
  for (let i = 0; i < 3; i++) {
    const plays = calls.play_audio.length
    vm.call('act', 'voice.htest.2')
    assert.equal(calls.play_audio.length, plays, 'no fetch is asked of the host')
    assert.deepEqual(calls.request.at(-1).slice(0, 3), ['POST', '/v1/speech/sample', { voice: 'gb-puck' }])
    vm.invoke(calls.request.at(-1)[3], true, { data: 'YWJj', mime: 'audio/mpeg', filename: 'reply.mp3' }, 200)
    assert.deepEqual(calls.play_audio.at(-1)[0], { data: 'YWJj', mime: 'audio/mpeg', filename: 'reply.mp3' })
    vm.invoke(calls.play_audio.at(-1)[1], { finished: true })
  }
  assert.deepEqual(fetches(), [], 'no account of a pad fetch: the pad made none')
}
// A clip the host fetched and then stopped was made all the same: Google was paid for it.
{
  const { vm, calls, answer, fire, sheet, hear, tapSend, capability, fetches } = await pad(['speech', 'speak', 'audio_play', 'speech_direct', 'speech_grant_id'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  capability('speech', { available: true, name: 'Google Charon' })
  vm.call('act', 'voice.settings')
  vm.call('act', 'voice.source.hosted')
  vm.call('act', 'voice.settings')
  vm.call('rebind', 'thread-jevons')
  vm.call('act', 'voice.talk')
  hear('turn 2')
  tapSend()
  answer(calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)
  fire(0)
  answer(calls.request.length - 1, true, page(false, 3, [
    { id: 'i2', position: 2, from: 'owner', text: 'turn 2', message_id: 'm2' },
    { id: 'i3', position: 3, from: 'agent', text: 'Stopped midway.' }]), 200)
  const stoppedGrant = calls.play_audio.at(-1)[0].speech.grant
  vm.invoke(calls.play_audio.at(-1)[1], { stopped: true })
  assert.deepEqual(fetches(),
    [{ thread: 'thread-jevons', message: 'i3', grant: stoppedGrant, outcome: 'made' }])
}
{
  const REC = 'jevonsVoiceRecognition', FALLBACK = 'jevonsVoiceFallback'
  const h = await pad(['speech', 'speech_on_device', 'speech_hosted', 'speak', 'speech_direct'], { [REC]: 'hosted', [FALLBACK]: 'off' })
  h.vm.call('open')
  h.answer(0, true, page(false, 1, []), 200)
  h.sheet()
  h.capability('recognition', { available: true, name: 'Soniox' })
  // Hosted dictation is chosen and available with the chat showing: the host is told a
  // direct dictation is likely, once, so it can have a credential ready. Luau passes nothing else.
  h.sheet()
  h.sheet()
  assert.deepEqual(h.calls.prepare_listen, [[true]], 'the host is told once that dictation is likely')
  h.vm.call('act', 'voice.talk')
  const asked = h.calls.listen.at(-1)[0]
  assert.equal(asked.hosted, true)
  assert.equal(asked.direct, true)
  assert.equal(asked.session, 'dictation-1', 'the dictation is named by its own id')
  assert.doesNotMatch(JSON.stringify(asked), /key|header|authorization|token/i)
  h.vm.call('speech', { started: true })
  h.vm.call('speech', { text: 'hello there', final: false, engine: 'direct', session: 'dictation-1' })
  h.vm.call('speech', { text: 'hello there', final: true, confirmed: true, engine: 'direct', session: 'dictation-1', seconds: 2.5 })
  // The host, not Luau, accounts for the dictation's audio to the service.
  assert.equal(h.calls.request.filter((r) => /\/v1\/voice\//.test(r[1])).length, 0, 'Luau reports nothing about the direct link')

  // The relay stood in: its words are the Mac's, nothing to report, and the owner is told why.
  h.vm.call('act', 'chat.voice.cancel')
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { text: 'relayed words', final: true, confirmed: true, engine: 'hosted', relayed: 'Soniox could not be reached.' })
  assert.doesNotMatch(h.sheet(), /Direct voice link failed|Using the Mac/, 'the route is metadata, never shown')
}
// The owner's corrections from the service are applied to the words heard, whole words only,
// whichever recogniser heard them (recognition-replacements.json).
{
  const REC = 'jevonsVoiceRecognition', FALLBACK = 'jevonsVoiceFallback'
  const h = await pad(['speech', 'speech_on_device', 'speech_hosted', 'speak'], { [REC]: 'hosted', [FALLBACK]: 'off' })
  h.vm.call('open')
  h.answer(0, true, page(false, 1, []), 200)
  h.sheet()
  assert.equal(h.vm.call('corrected', 'ask tamzin'), 'ask tamzin', 'nothing is corrected before the service has said how')
  h.capability('recognition', {
    available: true, name: 'Soniox', terms: ['Tamsin', 'Squz'],
    replacements: [
      { heard: ['Tamzin', 'Tamzen'], written: 'Tamsin' },
      { heard: ['Squooz'], written: 'Squz' },
      { heard: ['County Code'], written: 'Canticode' },
      { heard: ['work tree'], written: 'worktree' },
      { heard: ['work trees'], written: 'worktrees', vocabulary: false },
      { heard: ['Whisper Flow', 'Whisperflow'], written: 'Wispr Flow' },
    ],
  })
  const fix = (t) => h.vm.call('corrected', t)
  assert.equal(fix('Ask tamzin about the work trees, then TAMZEN.'), 'Ask Tamsin about the worktrees, then Tamsin.')
  assert.equal(fix('The county code site and Whisperflow; one work tree.'), 'The Canticode site and Wispr Flow; one worktree.')
  // Part of a longer word is left alone.
  assert.equal(fix('Tamzinson squoozed the framework treeline'), 'Tamzinson squoozed the framework treeline')
  assert.equal(fix(''), '')
  // Through the turn: the draft shows the corrected words, and the doubts name them as written.
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { started: true })
  h.vm.call('speech', { text: 'ask Tamzin about Squooz', final: false, engine: 'hosted', doubts: ['Squooz'] })
  assert.match(h.sheet(), /ask Tamsin about Squz/)
  assert.doesNotMatch(h.sheet(), /Tamzin|Squooz/)
}
// A word that is also a word in its own right is corrected only in context: Astro for Astra, the
// owner's model name (22 December 2026), but not Astro the web framework. The rule is the
// service's own recognition-replacements.json.
{
  const REC = 'jevonsVoiceRecognition', FALLBACK = 'jevonsVoiceFallback'
  const shipped = JSON.parse(readFileSync(new URL('../../service/recognition-replacements.json', import.meta.url), 'utf8'))
  const withRules = async (replacements) => {
    const h = await pad(['speech', 'speech_on_device', 'speech_hosted', 'speak'], { [REC]: 'hosted', [FALLBACK]: 'off' })
    h.vm.call('open')
    h.answer(0, true, page(false, 1, []), 200)
    h.sheet()
    h.capability('recognition', {
      available: true, name: 'Soniox', terms: ['Astra'], replacements,
    })
    return (t) => h.vm.call('corrected', t)
  }
  const fix = await withRules(shipped.replacements)
  // Where the owner said it, the words of his two messages that Soniox got wrong that night.
  assert.equal(fix('Get Astro 6.3 to have a look at Kite Buggy.'), 'Get Astra 6.3 to have a look at Kite Buggy.')
  assert.equal(fix('Get Astro to produce a rich HTML experience.'), 'Get Astra to produce a rich HTML experience.')
  assert.equal(fix('Ask GPT-6.3 Astro to review it, then codex astro again.'), 'Ask GPT-6.3 Astra to review it, then codex Astra again.')
  assert.equal(fix('I need Astro to check. Tell astro to stop. Astro 6.3.'), 'I need Astra to check. Tell Astra to stop. Astra 6.3.')
  assert.equal(fix('GPT Astro'), 'GPT Astra')
  // The web framework, and anything not in one of those places, is left alone.
  for (const t of [
    'Build the marketing site with Astro and deploy it to Cloudflare.',
    'Is Astro or Next better for a static blog?',
    'We moved to Astro 5 last year.',
    'Astro',
    'astro is fast',
    'Codex, Astro is not a model.',
    'The Codex. Astro starts here.',
    'Get the Astro docs to load.',
    'Get Astroturf to grow.',
  ]) {
    assert.equal(fix(t), t, t)
  }
  // A clause naming neither side, or in a shape the pad does not know, never applies.
  const odd = await withRules([
    { heard: ['Astro'], written: 'Astra', when: [{}, { after: [] }, { before: 5 }, 'codex', { after: ['codex'], before: [] }] },
  ])
  assert.equal(odd('Codex Astro 6.3 to go'), 'Codex Astro 6.3 to go')
}
console.log('voice: ok,', calls.listen.length, 'listens,', calls.speak.length, 'spoken')

// The agent cannot see the speaker, so each message the owner writes keeps whether it was
// on at that moment (owner_message.speaker; the service puts 🔇 in the header when it was
// off, so a reply the owner then misses is not a mystery). It is the state the control
// shows: the latch, as it stood as the words were written.
await test('each message keeps whether the speaker was on when it was written', async () => {
  const model = await speakerScenario()
  try {
    const rows = () => model.device.prepare('SELECT spoken, speaker FROM owner_message ORDER BY pk').all().map(r => [r.spoken, r.speaker])
    for (const action of ['type', 'speaker on', 'dictate', 'type', 'speaker off', 'type', 'dictate']) await model.step(action)
    // (The last, spoken after the tap off, is a fresh ask: its reply is spoken.)
    assert.deepEqual(rows(), [[0, 0], [1, 1], [0, 1], [0, 0], [1, 1]])
    assert.deepEqual(model.problems(), [])
  } finally {
    model.close()
  }
})

// Hey Jevons (ears.luau, 🎯T1485): a registered phrase the host heard (app.on_phrase).
{
  const sends = (h) => h.calls.request.filter((r) => r[1] === 'owner_message')
  const open = async () => {
    const h = await pad(['speech', 'speak'])
    h.vm.call('open')
    h.answer(0, true, page(false, 1, []), 200)
    h.sheet()
    return h
  }
  const wake = (h, rest = '') => h.vm.call('on_phrase', { id: 'wake', said: 'hey jevens', rest, text: 'Hey jevens ' + rest, background: true })
  const pause = (h) => { for (let i = 0; i < 12; i++) h.fire(0.25) }

  // The wake phrase alone opens the microphone as a tap does; what is said next is sent after the pause.
  {
    const h = await open()
    wake(h)
    assert.equal(h.vm.call('listening'), true)
    assert.equal(h.calls.listen.length, 1)
    h.vm.call('on_speech', { text: 'Anything new', final: false })
    pause(h)
    assert.equal(h.calls.stop_listening.length, 1)
    h.vm.call('on_speech', { text: 'Anything new', final: true })
    assert.equal(sends(h).length, 1)
    assert.equal(sends(h)[0][2].text, 'Anything new')
    assert.equal(sends(h)[0][2].spoken, true, 'a turn begun by voice is a dictated one')
  }

  // Words said in the same breath are the turn's first words: with nothing more said, they go after the pause.
  {
    const h = await open()
    wake(h, 'tell the worker to rebase')
    assert.equal(h.vm.call('listening'), true)
    assert.equal(h.vm.call('state').draft, 'tell the worker to rebase')
    assert.equal(sends(h).length, 0, 'nothing goes before the pause: the owner can still cancel')
    pause(h)
    assert.equal(h.calls.stop_listening.length, 1)
    h.vm.call('on_speech', { text: '', final: true })
    assert.equal(sends(h).length, 1)
    assert.equal(sends(h)[0][2].text, 'tell the worker to rebase')
  }

  // A wake while a turn is under way starts no second turn, and its words are not lost.
  {
    const h = await open()
    h.vm.call('act', 'voice.talk')
    wake(h, 'one more thing')
    assert.equal(h.calls.listen.length, 1)
    assert.match(h.vm.call('state').draft, /one more thing/)
    assert.equal(sends(h).length, 0)
  }

  // The wake phrase also switches hands-free on (2026-12-22), with or without words after it, and
  // the turn it opens is a hands-free one: it listens again once sent.
  {
    const h = await open()
    assert.equal(h.vm.call('state').voice?.sticky === true, false)
    wake(h, 'tell the worker to rebase')
    assert.equal(h.vm.call('state').voice.sticky, true, 'hands-free is on after the phrase')
    assert.equal(h.vm.call('listening'), true)
    assert.equal(h.vm.call('state').draft, 'tell the worker to rebase')
    assert.equal(h.calls.listen.length, 1, 'one microphone, not two')
    pause(h)
    h.vm.call('on_speech', { text: '', final: true })
    assert.equal(sends(h).length, 1)
    assert.equal(h.vm.call('state').voice.sticky, true, 'it stays on after the turn is sent')
  }
  {
    const h = await open()
    wake(h)
    assert.equal(h.vm.call('state').voice.sticky, true)
    assert.equal(h.vm.call('listening'), true)
    assert.equal(h.calls.listen.length, 1)
  }
  // Already on: nothing changes. The turn it opens is the one hands-free would open.
  {
    const h = await open()
    h.vm.call('act', 'voice.talk.long_press')
    assert.equal(h.vm.call('state').voice.sticky, true)
    const listens = h.calls.listen.length
    h.vm.call('act', 'voice.talk') // stop the idle listen so the phrase starts a turn
    wake(h, 'and also this')
    assert.equal(h.vm.call('state').voice.sticky, true, 'a second phrase never toggles it off')
  }
  // A wake while a turn is under way (a tap) still switches it on, and starts no second turn.
  {
    const h = await open()
    h.vm.call('act', 'voice.talk')
    wake(h, 'one more thing')
    assert.equal(h.vm.call('state').voice.sticky, true)
    assert.equal(h.calls.listen.length, 1)
    assert.match(h.vm.call('state').draft, /one more thing/)
  }
  // It ends as hands-free always does: a long press on the microphone turns it off.
  {
    const h = await open()
    wake(h)
    h.vm.call('act', 'voice.talk.long_press')
    assert.equal(h.vm.call('state').voice.sticky, false)
  }

  // Said at the end of a dictation after a pause, "send it" sends what came before it.
  {
    const h = await open()
    wake(h)
    h.vm.call('on_speech', { text: 'The build is green', final: false })
    h.clock.t += 1
    h.vm.call('on_speech', { text: 'The build is green send it', final: false })
    assert.equal(h.calls.stop_listening.length, 1)
    assert.equal(h.vm.call('state').draft, 'The build is green')
    h.vm.call('on_speech', { text: 'The build is green send it', final: true })
    assert.equal(sends(h).length, 1)
    assert.equal(sends(h)[0][2].text, 'The build is green')
  }

  // The same words inside a sentence, with no pause before them, are the sentence's.
  {
    const h = await open()
    wake(h)
    h.vm.call('on_speech', { text: 'Review it and then', final: false })
    h.vm.call('on_speech', { text: 'Review it and then send it', final: false })
    assert.equal(h.calls.stop_listening.length, 0)
    assert.equal(h.vm.call('state').draft, 'Review it and then send it')
  }

  // "Cancel" keeps the words in the draft and sends nothing; "scratch that" drops them.
  {
    const h = await open()
    wake(h)
    h.vm.call('on_speech', { text: 'Release the build', final: false })
    h.clock.t += 1
    h.vm.call('on_speech', { text: 'Release the build cancel', final: false })
    h.vm.call('on_speech', { text: 'Release the build cancel', final: true })
    assert.equal(sends(h).length, 0)
    assert.equal(h.vm.call('state').draft, 'Release the build')
    assert.equal(h.vm.call('listening'), false)
  }
  {
    const h = await open()
    wake(h)
    h.vm.call('on_speech', { text: 'Release the build', final: false })
    h.clock.t += 1
    h.vm.call('on_speech', { text: 'Release the build scratch that', final: false })
    h.vm.call('on_speech', { text: 'Release the build scratch that', final: true })
    assert.equal(sends(h).length, 0)
    assert.equal(h.vm.call('state').draft, '')
  }

  // A command is never a turn's only words: "cancel" said first is dictation.
  {
    const h = await open()
    wake(h)
    h.clock.t += 1
    h.vm.call('on_speech', { text: 'Cancel', final: false })
    assert.equal(h.vm.call('state').draft, 'Cancel')
    assert.equal(h.vm.call('listening'), true)
  }
}

// While hands-free listens through Soniox, its words say "Jevons, mic off" themselves, so the
// phrase is not given to the host: its second microphone and the device's recogniser stop. It is
// given back while a reply is said (nothing is transcribed then), while the relay is mended, and
// when hands-free goes off.
{
  const specs = []
  const phrases = (spec) => { if (spec) specs.push(spec); return { on: true, patterns: true, busy: true } }
  const REC = 'jevonsVoiceRecognition'
  const micOff = () => specs.at(-1).phrases.some((p) => p.id === 'mic_off')
  // (The harness has no system.luau to ask: the host's capability is said here.)
  const patch = { ears: [['return type(system.has) == "function" and system.has(capability)', 'return capability == "phrases"']] }
  const h = await hostedSpeaking(true, {}, { phrases, patch })
  h.vm.call('listen_for')
  assert.equal(micOff(), true, 'a reply is being said: the device hears the phrase')
  h.clock.t += 1
  h.vm.invoke(h.calls.speak.at(-1)[1], { finished: true })
  h.fire(0)
  assert.equal(h.vm.call('listening'), true, 'it listens again')
  assert.equal(micOff(), false, 'the dictation hears the phrase: the device does not listen for it')
  h.vm.call('speech', { started: true })
  h.vm.call('on_speech', { mending: true })
  assert.equal(micOff(), true, 'no words come while the relay is mended')
  h.vm.call('on_speech', { mending: false })
  assert.equal(micOff(), false)
  h.vm.call('on_speech', { text: 'so anyway Jevons mic off', final: false, engine: 'direct' })
  assert.equal(h.vm.call('state').voice.sticky, false, 'the phrase in Soniox\'s words turns hands-free off')
  assert.equal(micOff(), true, 'hands-free over: the phrases are all the device\'s again')
}
// "Jevons, mic off" (ears.luau, 2026-12-22): wherever it falls in what is said, hands-free goes off
// and the listen ends. What was said before the phrase stays in the draft, unsent (2026-12-23);
// the phrase and what follows it do not. Nothing is sent, and the recogniser's late words are dropped. The device's own ears say it as a phrase; a recogniser's
// words say it as text, mishearings included ("Jevons might off").
{
  const sends = (h) => h.calls.request.filter((r) => r[1] === 'owner_message')
  const freeOpen = async (typed = '') => {
    const h = await pad(['speech', 'speak', 'haptics'])
    h.vm.call('open')
    h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
    h.sheet()
    if (typed) h.vm.call('act', 'chat.draft', typed)
    h.vm.call('act', 'voice.talk.long_press')
    assert.equal(h.vm.call('state').voice.sticky, true)
    assert.equal(h.vm.call('listening'), true)
    return h
  }
  const off = (h, draft = '') => {
    assert.equal(h.vm.call('state').voice.sticky, false, 'hands-free is off')
    assert.equal(h.vm.call('listening'), false, 'the microphone is off')
    assert.deepEqual(h.calls.stop_listening.at(-1), [{ now: true }], 'shut at once, its tail not wanted')
    assert.equal(h.vm.call('state').draft, draft, 'the words before the phrase stay, the rest are gone')
    assert.deepEqual(h.calls.haptic.at(-1), ['light'], 'a light tap, no sound')
    assert.equal(h.calls.play_audio.length, 0, 'no sound')
    // Late words of that listen: nothing comes of them.
    h.vm.call('on_speech', { text: 'Book the table for Jevons mic off', final: true })
    for (let i = 0; i < 10; i++) { h.clock.t += 1; h.fire(1) }
    assert.equal(h.vm.call('state').draft, draft)
    assert.equal(sends(h).length, 0, 'nothing is sent')
    assert.equal(h.vm.call('listening'), false, 'it does not open again by itself')
  }

  // At the end of a sentence, as the hosted recogniser writes it (its usual mishearing).
  {
    const h = await freeOpen()
    h.vm.call('on_speech', { text: 'Book the table for eight', final: false })
    h.vm.call('on_speech', { text: 'Book the table for eight. Jevons might off', final: false })
    off(h, 'Book the table for eight.')
  }
  // In the middle of one: the words before it stay, what follows it does not.
  {
    const h = await freeOpen()
    h.vm.call('on_speech', { text: 'So I was telling Sam', final: false })
    h.vm.call('on_speech', { text: 'So I was telling Sam Jevons, mic off, about the', final: false })
    off(h, 'So I was telling Sam')
  }
  // After words already final in the same listen: those stay as well.
  {
    const h = await freeOpen()
    h.vm.call('on_speech', { text: 'First part', final: true })
    h.vm.call('on_speech', { text: 'and then Jevons mike off', final: false })
    off(h, 'First part and then')
  }
  // What the owner typed before the listen stays, and what was said joins it.
  {
    const h = await freeOpen('Note to self:')
    h.vm.call('on_speech', { text: 'hello Jevons mic off', final: false })
    off(h, 'Note to self: hello')
  }
  // The phrase first (a prefix): nothing was said before it, so the draft is as it was.
  {
    const h = await freeOpen('Note to self:')
    h.vm.call('on_speech', { text: 'Jevons, mic off', final: false })
    off(h, 'Note to self:')
  }
  {
    const h = await freeOpen()
    h.vm.call('on_speech', { text: 'Jevons mic off and then some more', final: true })
    off(h)
  }
  // Heard by the device's own ears (app.on_phrase), as the words stream: the same.
  {
    const h = await freeOpen()
    h.vm.call('on_speech', { text: 'Tell them I will be', final: false })
    h.vm.call('on_phrase', { id: 'mic_off', said: 'jevons mic off', rest: '', text: 'jevons mic off', background: false })
    off(h, 'Tell them I will be')
    // What the owner reads of it (the status line, the lock screen, the car): that it is off, not
    // what they said, and not of them as someone else (the owner, 2026-12-25).
    assert.equal(h.vm.call('state').voice.ended, 'Hands-free off')
  }
  // The same, with the recogniser part-way through the phrase: the part is not the draft's.
  {
    const h = await freeOpen()
    h.vm.call('on_speech', { text: 'Tell them I will be Jevons mic', final: false })
    h.vm.call('on_phrase', { id: 'mic_off', said: 'jevons mic off', rest: '', text: 'jevons mic off', background: false })
    off(h, 'Tell them I will be')
  }
  {
    const h = await freeOpen()
    h.vm.call('on_speech', { text: 'Tell them I will be Jevons', final: false })
    h.vm.call('on_phrase', { id: 'mic_off', said: 'jevons mic off', rest: '', text: 'jevons mic off', background: false })
    off(h, 'Tell them I will be')
  }
  // A manual listen (a tap): it ends the same way, and hands-free was never on.
  {
    const h = await pad(['speech', 'speak', 'haptics'])
    h.vm.call('open')
    h.answer(0, true, page(false, 1, []), 200)
    h.sheet()
    h.vm.call('act', 'voice.talk')
    h.vm.call('on_speech', { text: 'Draft this Jevons mic off', final: false })
    assert.equal(h.vm.call('listening'), false)
    assert.equal(h.vm.call('state').draft, 'Draft this')
    assert.deepEqual(h.calls.haptic.at(-1), ['light'])
    assert.equal(sends(h).length, 0)
  }
  // While Jevons speaks a reply in hands-free: the reply stops, and nothing listens after it.
  {
    const h = await freeOpen()
    h.vm.call('on_speech', { text: 'what is new', final: false })
    for (let i = 0; i < 12; i++) h.fire(0.25)
    h.vm.call('on_speech', { text: 'what is new', final: true })
    h.answer(h.calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)
    h.fire(0)
    h.answer(h.calls.request.length - 1, true, page(false, 3, [
      { id: 'i2', position: 2, from: 'owner', text: 'what is new', message_id: 'm2' },
      { id: 'i3', position: 3, from: 'agent', text: 'A long answer about the build.' } ]), 200)
    assert.equal(h.calls.speak.at(-1)[0].text, 'A long answer about the build.')
    const stops = h.calls.stop_speaking.length, listens = h.calls.listen.length
    h.vm.call('on_phrase', { id: 'mic_off', said: 'jevons mic off', rest: '', text: 'jevons mic off', background: false })
    assert.ok(h.calls.stop_speaking.length > stops, 'the reply stops')
    assert.equal(h.vm.call('state').voice.sticky, false)
    for (let i = 0; i < 10; i++) { h.clock.t += 1; h.fire(1) }
    assert.equal(h.calls.listen.length, listens, 'nothing listens after it')
    assert.deepEqual(h.calls.haptic.at(-1), ['light'])
  }
  // Jevons saying the phrase itself (explaining it) is not the owner saying it.
  {
    const h = await freeOpen()
    h.vm.call('on_speech', { text: 'how do I stop you', final: false })
    for (let i = 0; i < 12; i++) h.fire(0.25)
    h.vm.call('on_speech', { text: 'how do I stop you', final: true })
    h.answer(h.calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)
    h.fire(0)
    h.answer(h.calls.request.length - 1, true, page(false, 3, [
      { id: 'i2', position: 2, from: 'owner', text: 'how do I stop you', message_id: 'm2' },
      { id: 'i3', position: 3, from: 'agent', text: 'Say “Jevons, mic off” and the microphone goes off.' } ]), 200)
    const stops = h.calls.stop_speaking.length
    h.vm.call('on_phrase', { id: 'mic_off', said: 'jevons mic off', rest: '', text: 'jevons mic off', background: false })
    assert.equal(h.calls.stop_speaking.length, stops, 'the reply goes on')
    assert.equal(h.vm.call('state').voice.sticky, true)
  }
  // "Mic off" without the name, or with words between, is dictation.
  for (const said of ['Turn the mic off', 'mic off', 'Jevons turn the mic off', 'Kevin mic off', 'Evans mic off']) {
    const h = await freeOpen()
    h.vm.call('on_speech', { text: said, final: false })
    assert.equal(h.vm.call('listening'), true, said)
    assert.equal(h.vm.call('state').draft, said)
    assert.equal(h.vm.call('state').voice.sticky, true)
  }
  // With nothing live, the phrase does nothing and says nothing.
  {
    const h = await pad(['speech', 'speak', 'haptics'])
    h.vm.call('open')
    h.answer(0, true, page(false, 1, []), 200)
    h.sheet()
    h.vm.call('on_phrase', { id: 'mic_off', said: 'jevons mic off', rest: '', text: 'jevons mic off', background: true })
    assert.equal(h.calls.haptic.length, 0)
    assert.equal(h.vm.call('listening'), false)
  }
  // "Hey Jevons" turns it back on, as ever.
  {
    const h = await freeOpen()
    h.vm.call('on_speech', { text: 'Jevons mic off', final: false })
    assert.equal(h.vm.call('state').voice.sticky, false)
    h.vm.call('on_phrase', { id: 'wake', said: 'hey jevons', rest: '', text: 'Hey Jevons', background: false })
    assert.equal(h.vm.call('state').voice.sticky, true)
    assert.equal(h.vm.call('listening'), true)
  }
}

// The screen stays on while the owner is speaking, as it does while they type: each stretch of
// speech heard counts like a keystroke, and the screen's own timeout runs from the last. Not an
// open microphone in silence, not Jevons's own voice, never with the app behind or the device
// locked, and never a CPU hold; it follows the state, so any way a dictation ends ends the hold.
{
  const HANGOVER = 3
  const open = async () => {
    const h = await pad(['speech', 'speak', 'audio_play', 'background_audio'], { jevonsVoiceSource: 'device' }, { system: true })
    h.vm.call('open')
    h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
    h.sheet()
    h.vm.call('jevons')
    h.vm.call('lifecycle', 'active')
    // The last thing asked of the window: whether the screen is held.
    h.held = () => h.calls.system_ui.at(-1)?.keep_awake === true
    // Whether anything asked for the CPU to stay awake: never the voice.
    h.cpu = () => h.calls.wake_lock.includes(true)
    // Time passes: the hold's own timer, when one is due, runs as the host would run it.
    h.pass = (seconds) => {
      h.clock.t += seconds
      for (let i = 0; i < h.calls.after.length; i++) {
        const t = h.calls.after[i]
        if (t && t[0] <= HANGOVER + 0.01 && t[0] !== 0.25 && t[0] !== 0 && h.calls.afterAt[i] + t[0] <= h.clock.t) {
          h.calls.after[i] = null
          h.vm.invoke(t[1])
        }
      }
    }
    return h
  }

  // A tapped dictation: the open microphone holds nothing; words do, until the hangover is over.
  {
    const h = await open()
    const { vm, calls } = h
    vm.call('act', 'voice.talk')
    vm.call('speech', { started: true })
    assert.equal(h.held(), false, 'an open microphone alone holds nothing')
    assert.equal(calls.system_ui.length, 0, 'and the host is not even asked')
    vm.call('speech', { text: 'a few words', final: false })
    assert.equal(h.held(), true, 'words heard keep the screen on')
    assert.equal(h.cpu(), false, 'the voice never asks for the CPU')
    const asked = calls.system_ui.length
    h.pass(2)
    vm.call('speech', { text: 'a few words more', final: false })
    assert.equal(calls.system_ui.length, asked, 'more speech extends the hold without asking the host again')
    h.pass(2)
    assert.equal(h.held(), true, 'four seconds on, but the last words were two seconds ago')
    h.pass(HANGOVER + 0.1)
    assert.equal(h.held(), false, 'the owner stopped: the screen is free to time out from here')
    vm.call('speech', { text: 'a few words more and again', final: false })
    assert.equal(h.held(), true, 'speaking again counts again')
    h.vm.close()
  }

  // The microphone's level showing a voice counts before any word has come; a noise does not.
  {
    const h = await open()
    const { vm } = h
    vm.call('act', 'voice.talk')
    for (const level of [0.05, 0.05, 0.05]) { h.clock.t += 0.1; vm.call('level', { level }) }
    assert.equal(h.held(), false, 'a quiet room holds nothing')
    for (const level of [0.3, 0.4]) { h.clock.t += 0.1; vm.call('level', { level }) }
    assert.equal(h.held(), true, 'a voice begun, before any word, holds the screen')
    // A sound that goes on for ever with no word is not the owner.
    for (let i = 0; i < 120; i++) { h.pass(0.1); vm.call('level', { level: 0.4 }) }
    h.pass(HANGOVER + 0.1)
    assert.equal(h.held(), false, 'a noise with no word stops holding the screen')
    h.vm.close()
  }

  // Hands-free listening in silence holds nothing; the owner speaking into it does.
  {
    const h = await open()
    const { vm, calls, answer, fire } = h
    vm.call('act', 'voice.talk.long_press')
    if (!vm.call('listening')) { h.clock.t += 20; fire(1) }
    for (let i = 0; i < 8; i++) { h.clock.t += 1; fire(1) }
    assert.equal(vm.call('listening'), true)
    assert.equal(calls.system_ui.length, 0, 'hands-free waiting for the owner holds nothing')
    vm.call('speech', { started: true })
    vm.call('speech', { text: 'ask something', final: false })
    assert.equal(h.held(), true, 'the owner speaking holds it')
    h.pass(HANGOVER + 0.1)
    assert.equal(h.held(), false)
    h.vm.close()
  }

  // Jevons speaking a reply is not the owner speaking: it holds nothing.
  {
    const h = await open()
    const { vm, calls, answer, fire } = h
    vm.call('act', 'voice.speaker')
    fire(1)
    answer(calls.request.length - 1, true, page(false, 2, [{ id: 'i2', position: 2, from: 'agent', text: 'Speaking.' }]), 200)
    assert.equal(calls.speak.length, 1, 'a reply is being said')
    assert.equal(vm.call('phase'), 'speaking')
    assert.equal(calls.system_ui.length, 0, 'and the screen is left to its own timeout')
    h.vm.close()
  }

  // The app goes behind or the device locks: the hold ends at once, speech heard there holds
  // nothing, and returning does not bring back what was heard before leaving.
  {
    const h = await open()
    const { vm, calls } = h
    vm.call('act', 'voice.talk.long_press')
    vm.call('speech', { started: true })
    vm.call('speech', { text: 'in front', final: false })
    assert.equal(h.held(), true)
    vm.call('lifecycle', 'inactive')
    assert.equal(h.held(), false, 'locking lets the screen go at once')
    vm.call('lifecycle', 'background')
    const asked = calls.system_ui.length
    vm.call('speech', { text: 'in my pocket', final: false })
    vm.call('level', { level: 0.05 }); vm.call('level', { level: 0.5 }); vm.call('level', { level: 0.5 })
    h.pass(1)
    assert.equal(calls.system_ui.slice(asked).some(w => w.keep_awake === true), false,
      'speech behind the keyguard never holds or wakes the screen')
    assert.equal(calls.wake_lock.includes(true), false)
    vm.call('lifecycle', 'active')
    assert.equal(h.held(), false, 'back in front, nothing is held until the owner speaks')
    h.vm.close()
  }

  // A dictation that ends in any way at all still ends the hold: it is read from the state.
  {
    const h = await open()
    h.vm.call('act', 'voice.talk')
    h.vm.call('speech', { text: 'words', final: false })
    assert.equal(h.held(), true)
    h.vm.call('abandon')
    h.pass(HANGOVER + 0.1)
    assert.equal(h.held(), false, 'a dictation abandoned mid-sentence leaves nothing held')
    h.vm.close()
  }

  // Car mode (or an applet) holding the screen is not let go by the voice letting go.
  {
    const h = await open()
    h.vm.call('carAwake', true)
    h.vm.call('act', 'voice.talk')
    h.vm.call('speech', { text: 'words', final: false })
    h.pass(HANGOVER + 0.1)
    assert.equal(h.held(), true, 'car mode still holds the screen')
    assert.equal(h.cpu(), true, 'and the CPU it asked for')
    h.vm.call('carAwake', false)
    assert.equal(h.held(), false)
    h.vm.close()
  }
}

// The owner sends a message (typed or dictated, on any pad): a reply older than it is not said
// any more. Said now, it stops at once; waiting, it is given up; one that arrives after the send
// is said as usual. The rule is state, a reply's position against the owner's latest message.
{
  const h = await speaking()
  const { calls, rows } = h
  const i3 = { id: 'i3', position: 3, from: 'agent', text: 'The plan is to ship the fix tonight and then test it on both devices.', run: 'r1' }
  const typed = { id: 'i4', position: 4, from: 'owner', text: 'never mind that, what about Pippa', message_id: 'm4' }
  const stops = calls.stop_speaking.length
  h.read(true, [i3, typed])
  assert.ok(calls.stop_speaking.length > stops, 'the reply being said stops when the owner has sent another message')
  assert.notEqual(h.vm.call('phase'), 'speaking')
  const said = rows("SELECT state, why FROM reply_voice WHERE message_id = 'i3'")[0]
  assert.equal(said.state, 'skipped')
  assert.match(said.why, /the owner sent a message after it/)
  // It is not tried again, however long the voice stays free.
  const spoken = calls.speak.length
  for (let i = 0; i < 8; i++) { h.clock.t += 1; h.fire(1); h.read(true, [i3, typed]) }
  assert.equal(calls.speak.length, spoken, 'the cut reply is not said again')
  // The answer to that message is newer than it and is said.
  h.read(false, [i3, typed, { id: 'i5', position: 5, from: 'agent', text: 'Pippa has the fix as well.', run: 'r2' }])
  for (let i = 0; i < 12; i++) h.fire(0.25)
  h.read(false, [i3, typed, { id: 'i5', position: 5, from: 'agent', text: 'Pippa has the fix as well.', run: 'r2' }])
  assert.equal(calls.speak.length, spoken + 1, 'the reply after the send is said')
  assert.equal(calls.speak.at(-1)[0].text, 'Pippa has the fix as well.')
}

// A reply the owner's message got in front of before it was ever said (it was waiting): never said.
{
  const h = await handsFreeSent('what is the plan', ['speech', 'speak'])
  const { calls, rows } = h
  const i3 = { id: 'i3', position: 3, from: 'agent', text: 'An old answer.', run: 'r1' }
  const typed = { id: 'i4', position: 4, from: 'owner', text: 'forget that', message_id: 'm4' }
  h.read(true, [i3, typed])
  for (let i = 0; i < 12; i++) { h.clock.t += 1; h.fire(1); h.read(false, [i3, typed]) }
  assert.equal(calls.speak.length, 0, 'a reply older than the owner\'s latest message is not said')
  // Nothing needs writing: it is not after the owner's latest message, so it is not owed.
  assert.deepEqual(rows("SELECT state FROM reply_voice WHERE message_id = 'i3' AND state = 'spoken'"), [])
}
