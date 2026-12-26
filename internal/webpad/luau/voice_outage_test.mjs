// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
import assert from 'node:assert/strict'
import { deviceVoiceCaps, pad, page } from './voice_pad.mjs'

async function opened(prefs = {}) {
  const h = await pad(deviceVoiceCaps('android'),
    { jevonsVoiceRecognition: 'hosted', ...prefs }, { system: true })
  h.vm.call('open')
  h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  h.sheet()
  h.capability('recognition', { available: true, provider: 'soniox', name: 'Soniox', model: 'stt-rt-v6' })
  h.vm.call('car', true, true)
  return h
}

{
  const h = await opened()
  h.vm.call('act', 'voice.settings')
  assert.match(h.sheet(), /Test reconnection/)
  h.vm.call('act', 'voice.outage')
  const { check, session, mend, direct } = h.calls.listen.at(-1)[0]
  assert.ok(check && check === session && mend && direct)
  const tell = (ev) => h.vm.call('on_speech', { check, ...ev })
  tell({ started: true })
  assert.match(h.sheet(), /Speak now/)
  tell({ text: 'Send this now' })
  tell({ mending: true, test_cut: true })
  tell({ mending: false })
  h.fire(8)
  assert.equal(h.calls.stop_listening.length, 1)
  tell({ text: 'Send this now Jevons mic off', final: true, confirmed: true })
  assert.match(h.sheet(), /Reconnected. Heard “Send this now Jevons mic off”/)
  h.vm.call('act', 'voice.outage')
  const again = h.calls.listen.at(-1)[0].check
  for (const event of [{ mending: true }, { mending: false }, { text: 'Real outage', final: true, confirmed: true }])
    h.vm.call('on_speech', { check: again, ...event })
  assert.match(h.sheet(), /No interruption was tested/)
  h.vm.call('act', 'voice.outage')
  h.vm.call('act', 'voice.outage')
  tell({ text: 'Stale final', final: true, confirmed: true })
  assert.doesNotMatch(h.sheet(), /Stale final/)
  assert.equal(h.rows('SELECT id FROM owner_message').length, 0)
  assert.equal(h.rows('SELECT id FROM dictation').length, 0)
  assert.equal(h.vm.call('state').draft ?? '', '')
  h.vm.close()
}

for (const error of ['hosted: the voice connection fell behind, so the dictation stopped',
  'hosted: Audio arrived too quickly.', 'hosted: the last words did not arrive']) {
  const h = await opened()
  h.vm.call('disconnected')
  h.vm.call('act', 'voice.talk')
  assert.equal(h.calls.listen.at(-1)[0].hosted, true)
  h.vm.call('on_speech', { text: 'Under the bridge', engine: 'direct', final: false })
  h.vm.call('on_speech', { error })
  assert.doesNotMatch(h.sheet(), /Voice off|Back in a minute|Dictation is off/)
  assert.equal(h.rows('SELECT id FROM owner_message').length, 0)
  assert.match(h.vm.call('state').draft, /Under the bridge/)
  h.vm.call('act', 'voice.talk')
  assert.equal(h.calls.listen.length, 2)
  assert.equal(h.vm.call('state').draft, '', 'the next listen starts with an empty draft')
  assert.equal(h.rows('SELECT text FROM parked_draft WHERE gone = 0')[0]?.text, 'Under the bridge')
  h.vm.close()
}

{
  const h = await opened()
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { text: 'Um, we should go', engine: 'direct', final: false })
  h.vm.call('act', 'chat.draft.tap')
  assert.doesNotMatch(h.sheet(), /tap to undo|voiceTidied/)
  h.vm.call('car', false, false)
  assert.match(h.sheet(), /voiceTidied/)
  h.vm.call('act', 'voice.tidied')
  assert.equal(h.vm.call('state').draft, 'Um, we should go')
  h.vm.close()
}

for (const end of ['resume', 'cancel', 'capacity', 'input_ended']) {
  const h = await opened()
  if (end === 'capacity') h.vm.call('enterCar')
  h.vm.call('act', 'voice.talk')
  h.vm.call('on_speech', { started: true })
  h.vm.call('on_speech', { text: 'Check the', engine: 'direct', final: false })
  h.vm.call('on_speech', { mending: true })
  h.clock.t += 45
  for (let i = 0; i < 180; i++) h.fire(0.25)
  assert.match(h.sheet(), /Reconnecting. Still listening/)
  assert.equal(h.calls.stop_listening.length, 0)
  if (end === 'cancel') {
    h.vm.call('act', 'voice.quiet')
    assert.equal(h.calls.stop_listening.at(-1)[0].now, true)
    assert.equal(h.vm.call('listening'), false)
  } else {
    if (end === 'capacity' || end === 'input_ended') {
      h.vm.call('on_speech', { [end]: true })
      assert.match(h.sheet(), /Recording stopped/)
      if (end === 'capacity') assert.match(JSON.stringify(h.vm.call('carScreen')), /Recording stopped/)
    } else {
      h.vm.call('act', 'voice.talk')
      assert.match(h.sheet(), /Reconnecting. Recording saved/)
    }
    h.vm.call('on_speech', { mending: false })
    h.vm.call('on_speech', { text: 'Check the weather', engine: 'direct', final: true, confirmed: true })
    assert.equal(h.vm.call('listening'), false)
    assert.equal(h.vm.call('state').draft ?? '', end === 'resume' ? '' : 'Check the weather')
    if (end === 'capacity') assert.match(JSON.stringify(h.vm.call('carScreen')), /Recording stopped/)
  }
  assert.equal(h.calls.request.filter(r => r[1] === 'owner_message').length, end === 'resume' ? 1 : 0)
  h.vm.close()
}
// At a pause during a sustained outage, stop recording locally. The
// owner's next words after a call still belong to the interrupted turn.
for (const call of [false, true]) {
  const h = await opened()
  h.vm.call('act', 'voice.talk.long_press')
  h.vm.call('lifecycle', 'inactive')
  h.vm.call('lifecycle', 'background')
  h.vm.call('speech', { started: true })
  h.vm.call('speech', { text: 'Check the', final: false })
  h.vm.call('disconnected')
  h.vm.call('speech', { mending: true })
  const sent = () => h.calls.request.filter(r => r[1] === 'owner_message')
  if (call) {
    h.vm.call('on_audio_session', 'interrupted')
    h.vm.call('speech', { text: 'Stale words', final: true, confirmed: true })
    assert.equal(sent().length, 0)
    assert.equal(h.vm.call('state').draft, 'Check the')
    h.vm.call('reconnected')
    h.vm.call('on_audio_session', 'resumed')
    h.fire(0.3)
    assert.equal(h.calls.listen.length, 2)
    assert.equal(sent().length, 0, 'returning from the call did not send the cut-off sentence')
    h.vm.call('speech', { started: true })
    h.vm.call('speech', { text: 'weather tomorrow', final: false })
    for (let i = 0; i < 28; i++) h.fire(0.25)
    h.vm.call('speech', { text: 'weather tomorrow', final: true, confirmed: true })
  } else {
    h.vm.call('speech', { local_quiet: 2 })
    assert.equal(h.calls.stop_listening.length, 0)
    h.vm.call('speech', { local_quiet: 3 })
    assert.equal(h.calls.stop_listening.length, 1)
    assert.equal(h.calls.stop_listening.at(-1)[0]?.hold ?? false, false, 'the microphone is released during replay')
    assert.equal(sent().length, 0)
    h.vm.call('speech', { mending: false })
    h.vm.call('speech', { text: 'Check the weather tomorrow', final: false })
    h.vm.call('speech', { text: 'Check the weather tomorrow', final: true, confirmed: true })
    // The final had further words, so the pause was taken back. Confirm
    // the silence on its continuation before the turn sends.
    h.vm.call('speech', { started: true })
    for (let i = 0; i < 28; i++) h.fire(0.25)
    h.vm.call('speech', { text: '', final: true, confirmed: true })
  }
  assert.deepEqual(sent().map(r => r[2].text), ['Check the weather tomorrow'])
  assert.equal(h.vm.call('state').voice.sticky, true)
  h.vm.close()
}

// Continuous cabin noise can prevent the local detector from finding a
// pause. The original hands-free outage ceiling still seals it unsent.
{
  const h = await opened()
  h.vm.call('act', 'voice.talk.long_press')
  h.vm.call('speech', { started: true })
  h.vm.call('speech', { text: 'Keep these words', final: false })
  h.vm.call('speech', { mending: true })
  h.clock.t += 119
  h.fire(0.25)
  assert.equal(h.calls.stop_listening.length, 0)
  h.clock.t += 1
  h.fire(0.25)
  assert.equal(h.calls.stop_listening.length, 1)
  h.vm.call('speech', { text: 'Keep these words', final: true, confirmed: true })
  assert.equal(h.rows('SELECT id FROM owner_message').length, 0)
  h.vm.close()
}

for (const fallback of ['off', 'device']) {
  const h = await opened({ jevonsVoiceFallback: fallback })
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { error: 'hosted: Soniox refused the dictation credential (401)', failure: 'unavailable' })
  assert.equal(h.calls.request.filter(r => r[1] === 'owner_message').length, 0)
  if (fallback === 'off') assert.match(h.sheet(), /refused the dictation credential/)
  else {
    assert.equal(h.calls.listen.length, 2)
    assert.notEqual(h.calls.listen.at(-1)[0].hosted, true)
  }
  h.vm.close()
}

// An outage before the first word, hands-free: the host heard a voice, so its quiet is a pause.
// The recording stops and is kept, hands-free stays on, and the recovered words are sent.
for (const end of ['recovered', 'unconfirmed']) {
  const h = await opened()
  h.vm.call('enterCar')
  h.vm.call('act', 'voice.talk.long_press')
  h.vm.call('speech', { started: true })
  h.vm.call('speech', { mending: true })
  h.vm.call('speech', { local_quiet: 2 })
  assert.equal(h.calls.stop_listening.length, 0)
  h.vm.call('speech', { local_quiet: 3 })
  assert.equal(h.calls.stop_listening.length, 1)
  assert.equal(h.vm.call('state').voice.sticky, true, 'hands-free stays on')
  if (end === 'recovered') {
    h.vm.call('speech', { mending: false })
    h.vm.call('speech', { text: 'Ring Anna', final: true, confirmed: true })
    h.vm.call('speech', { started: true })
    for (let i = 0; i < 40; i++) h.fire(0.25)
    h.vm.call('speech', { text: '', final: true, confirmed: true })
    assert.deepEqual(h.calls.request.filter(r => r[1] === 'owner_message').map(r => r[2].text), ['Ring Anna'])
  } else {
    h.vm.call('speech', { error: 'hosted: the last words did not arrive', failure: 'unconfirmed' })
    assert.equal(h.calls.request.filter(r => r[1] === 'owner_message').length, 0)
    assert.match(h.sheet(), /Nothing you said was transcribed, so nothing was sent/)
    assert.equal(h.vm.call('state').voice.sticky, true)
  }
  h.vm.close()
}

// A tap turn with a pause set stops on local silence in an outage, once it has words; before
// its first word it waits as long as any tap.
for (const words of [true, false]) {
  const h = await opened()
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { started: true })
  if (words) h.vm.call('speech', { text: 'Ship it', final: false })
  h.vm.call('speech', { mending: true })
  h.vm.call('speech', { local_quiet: 3 })
  assert.equal(h.calls.stop_listening.length, words ? 1 : 0)
  h.vm.call('speech', { local_quiet: 30 })
  assert.equal(h.calls.stop_listening.length, 1)
  h.vm.close()
}

// An unconfirmed end is told plainly and the words are parked; hands-free listens again and the
// notice stays on the screen while it does. In the car it is said too.
for (const how of ['tap', 'hands-free']) {
  const h = await opened()
  if (how === 'hands-free') h.vm.call('enterCar')
  h.vm.call('act', how === 'tap' ? 'voice.talk' : 'voice.talk.long_press')
  h.vm.call('speech', { started: true })
  h.vm.call('speech', { text: 'Tell Anna I am late', final: false })
  if (how === 'tap') h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { error: 'hosted: the last words did not arrive', failure: 'unconfirmed' })
  const parked = () => h.rows('SELECT text FROM parked_draft WHERE gone = 0').map(r => r.text)
  assert.deepEqual(parked(), ['Tell Anna I am late'])
  assert.equal(h.vm.call('state').draft, '')
  const told = /Transcription did not finish, so this was not sent\. What was heard is saved as a parked draft/
  assert.match(h.sheet(), told)
  if (how === 'hands-free') {
    assert.match(JSON.stringify(h.vm.call('carScreen')), told)
    for (const wait of [0.3, 0.7, 1]) { try { h.fire(wait) } catch {} }
    assert.equal(h.calls.listen.length, 2, 'hands-free listens again')
    h.vm.call('speech', { started: true })
    assert.match(h.sheet(), told, 'the notice survives hands-free listening again')
    h.vm.call('speech', { text: 'Never mind', final: false })
    for (let i = 0; i < 16; i++) h.fire(0.25)
    h.vm.call('speech', { text: 'Never mind', final: true, confirmed: true })
    assert.doesNotMatch(h.sheet(), told, 'a message that goes takes the notice with it')
  }
  assert.deepEqual(parked(), ['Tell Anna I am late'])
  h.vm.close()
}

// The same when the words may be the reply read out: they are parked, so the notice says that,
// never "Send it if you said it" over an empty box. Hands-free is not left waiting for them.
for (const how of ['tap', 'hands-free']) {
  const h = await opened()
  h.vm.call('close')
  h.vm.call('open')
  const reply = 'Two workers are still running on the lab machine.'
  h.answer(h.calls.request.length - 1, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: reply }]), 200)
  h.sheet()
  h.vm.call('act', how === 'tap' ? 'voice.talk' : 'voice.talk.long_press')
  h.vm.call('speech', { started: true })
  h.vm.call('speech', { text: 'two workers are still running on the lab machine', final: false })
  if (how === 'tap') h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { error: 'hosted: the last words did not arrive', failure: 'unconfirmed' })
  assert.match(JSON.stringify(h.calls.event), /own reply being spoken/, 'taken for the reply')
  assert.equal(h.vm.call('state').draft, '')
  assert.equal(h.rows('SELECT text FROM parked_draft WHERE gone = 0').length, 1)
  assert.match(h.sheet(), /What was heard is saved as a parked draft/)
  assert.doesNotMatch(h.sheet(), /Send it if you said it/)
  if (how === 'hands-free') {
    for (const wait of [0.3, 0.7, 1]) { try { h.fire(wait) } catch {} }
    assert.equal(h.calls.listen.length, 2, 'hands-free listens again')
  }
  h.vm.close()
}

// The owner's test (targets.luau, dictation-test): the next dictation that would have gone gives
// up as a real one does, once. Cancelled, silent or lapsed, it holds nothing back.
for (const how of ['tap', 'hands-free']) {
  const h = await opened()
  h.vm.call('rehearse', true)
  const dictate = (text) => {
    if (!h.vm.call('listening')) h.vm.call('act', how === 'tap' ? 'voice.talk' : 'voice.talk.long_press')
    h.vm.call('speech', { started: true })
    if (text) h.vm.call('speech', { text, final: false })
    if (how === 'tap') h.vm.call('act', 'voice.talk')
    else for (let i = 0; i < 40 && h.calls.stop_listening.length === stops; i++) h.fire(0.25)
    h.vm.call('speech', { text, final: true, confirmed: true })
    stops = h.calls.stop_listening.length
  }
  let stops = 0
  const sent = () => h.calls.request.filter(r => r[1] === 'owner_message').map(r => r[2].text)
  if (how === 'tap') {
    dictate('')
    assert.equal(h.vm.call('rehearsing'), true, 'a silent dictation does not spend it')
    assert.doesNotMatch(h.sheet(), /This was the test/)
  }
  dictate('Tell Anna I am late')
  assert.deepEqual(sent(), [])
  assert.equal(h.vm.call('state').draft, '')
  assert.deepEqual(h.rows('SELECT text FROM parked_draft WHERE gone = 0').map(r => r.text), ['Tell Anna I am late'])
  assert.match(h.sheet(), /did not finish, so this was not sent\. What was heard is saved as a parked draft\. This was the test you turned on\./)
  assert.equal(h.vm.call('rehearsing'), false)
  if (how === 'hands-free') {
    for (const wait of [0.3, 0.7, 1]) { try { h.fire(wait) } catch {} }
    assert.equal(h.vm.call('listening'), true, 'the microphone opens again')
  }
  dictate('This one goes')
  assert.deepEqual(sent(), ['This one goes'], 'only one dictation is held back')
  h.vm.close()
}
{
  const h = await opened()
  h.vm.call('rehearse', true)
  h.vm.call('rehearse', false)
  assert.equal(h.vm.call('rehearsing'), false)
  h.vm.call('rehearse', true)
  h.clock.t += 601
  assert.equal(h.vm.call('rehearsing'), false, 'it lapses')
  h.vm.close()
}

// A link that keeps coming back and going does not hold a stopped turn for ever.
{
  const h = await opened()
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { started: true })
  h.vm.call('speech', { text: 'Tell Anna', final: false })
  h.vm.call('act', 'voice.talk')
  let answered = 0
  while (h.vm.call('listening') && answered < 100) {
    for (let i = 0; i < 40 && h.vm.call('listening'); i++) h.fire(0.25)
    if (!h.vm.call('listening')) break
    h.vm.call('speech', { mending: true })
    h.vm.call('speech', { mending: false })
    answered++
  }
  assert.ok(answered <= 4, `the stop wait was started again ${answered} times`)
  assert.equal(h.rows('SELECT id FROM owner_message').length, 0)
  h.vm.close()
}

// A recording sealed before a call is not "stopped" once the turn listens again.
{
  const h = await opened()
  h.vm.call('enterCar')
  h.vm.call('act', 'voice.talk.long_press')
  h.vm.call('speech', { started: true })
  h.vm.call('speech', { text: 'Check the', final: false })
  h.vm.call('speech', { capacity: true })
  assert.match(h.sheet(), /Recording stopped/)
  h.vm.call('on_audio_session', 'interrupted')
  h.vm.call('on_audio_session', 'resumed')
  h.fire(0.3)
  h.vm.call('speech', { started: true })
  assert.equal(h.vm.call('listening'), true)
  assert.doesNotMatch(h.sheet(), /Recording stopped/)
  assert.doesNotMatch(JSON.stringify(h.vm.call('carScreen')), /Recording stopped/)
  h.vm.close()
}

console.log('Voice outage check is isolated. Car turns stop on silence, keep unsent drafts and resume across calls.')
