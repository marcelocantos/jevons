// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// A live call's state is its row (owner_call_state), so a new bundle takes the call up as it was:
// a muted call stays muted, a greeting cut off is said whole and a dismissed panel stays dismissed.
// The microphone opens only for the owner's own act, or as an answered call whose row says unmuted
// takes it up: ending a call never opens it (hands-free on before is offered back, one tap), every
// stop instruction is written to the row, and a row that is missing, unreadable or from an earlier
// bundle means closed.

import assert from 'node:assert/strict'
import { pad, page } from './voice_pad.mjs'

const CAPS = ['speech', 'speak', 'audio_play', 'background_audio']
const EARLIER = { id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }
const ID = 'call-1'
const REASON = 'Your scheduled reminder about the battery.'

// Android Telecom as the pad sees it: no call until one rings (ring), then one answered call until it is ended.
function telecom() {
  const t = { state: '', ops: [] }
  t.call = (op, spec) => {
    t.ops.push(op)
    if (op === 'status' || op === 'current') {
      return { state: spec.id === ID ? t.state : '', busy: t.state === 'answered', answered: t.state === 'answered',
        id: t.state === 'answered' ? ID : '', reason: REASON, locked: false }
    }
    if (op === 'end') t.state = 'ended'
    return null
  }
  return t
}

const started = async (device, saved) => {
  const phone = device?.phone ?? telecom()
  const h = await pad(device?.caps ?? CAPS, { jevonsVoiceSource: 'device' }, { call: phone.call, device: device?.device })
  // (A pad knows what it is before it takes up a chat.)
  h.vm.call('on_android')
  h.vm.call('load_calls')
  if (saved) h.vm.call('restore', saved)
  else h.vm.call('open')
  h.answer(0, true, page(false, 1, [EARLIER]), 200)
  h.sheet()
  h.vm.call('jevons')
  h.phone = phone
  return h
}
// A new bundle over the same device database, chat and Android call.
const reload = async (h) => {
  const saved = h.vm.call('save')
  const next = await started({ phone: h.phone, device: h.device }, saved)
  next.vm.call('call_sync')
  return next
}
// The row is written before Telecom can offer an Answer; the owner then answers.
const ring = (h) => {
  h.device.prepare(`INSERT INTO owner_call_state (call_id, state, at, ring_until, reason, address)
    VALUES (?, 'ringing', ?, ?, ?, '')`).run(ID, Date.now(), Date.now() + 30_000, REASON)
  h.phone.state = 'answered'
}
const answered = async () => {
  const h = await started()
  h.vm.call('call_sync')
  ring(h)
  h.vm.call('call_event', { id: ID, state: 'answered' })
  return h
}
const row = (h) => ({ ...h.device.prepare('SELECT * FROM owner_call_state WHERE call_id = ?').get(ID) })
const said = (h) => h.calls.speak.map((c) => c[0].text)
const finishSpeaking = (h) => h.vm.invoke(h.calls.speak.at(-1)[1], { finished: true })
const listens = (h) => h.calls.listen.length
// A few seconds of the pad's time: every timer fires when it is due, as on a device.
const beats = (h, seconds = 8) => {
  for (let n = 0; n < seconds * 4; n++) {
    h.clock.t += 0.25
    for (let i = 0; i < h.calls.after.length; i++) {
      const t = h.calls.after[i]
      if (!t || h.clock.t < h.calls.afterAt[i] + t[0]) continue
      h.calls.after[i] = null
      h.vm.invoke(t[1])
    }
  }
}
const sticky = (h) => h.vm.call('state').voice?.sticky === true
const handsFree = (h) => {
  h.vm.call('act', 'voice.talk.long_press')
  if (!h.vm.call('listening')) { h.clock.t += 20; h.fire(1) }
  assert.equal(sticky(h), true)
}
const shows = (h) => JSON.stringify(h.vm.call('call_screen'))

let failures = 0
async function check(name, fn) {
  try { await fn(); console.log(`ok    ${name}`) } catch (e) {
    failures++
    console.log(`FAIL  ${name}\n      ${String(e && e.stack ? e.stack : e).split('\n').slice(0, 8).join('\n      ')}`)
  }
}

await check('a muted call stays muted over a new bundle: the microphone stays closed', async () => {
  const h = await answered()
  finishSpeaking(h)
  assert.equal(h.vm.call('listening'), true)
  h.vm.call('call_action', 'call.mute')
  assert.equal(h.vm.call('listening'), false)
  const next = await reload(h)
  beats(next)
  assert.equal(listens(next), 0, 'the new bundle opened the microphone on a muted call')
  assert.equal(next.vm.call('listening'), false)
  assert.match(shows(next), /Microphone muted/)
  assert.match(shows(next), /Unmute microphone/)
  assert.deepEqual(said(next), [], 'the greeting was heard already')
  next.vm.call('call_action', 'call.mute')
  assert.equal(next.vm.call('listening'), true, 'unmuting opens it')
})

await check('mute before the new bundle has started the voice still shows muted', async () => {
  const h = await answered()
  finishSpeaking(h)
  h.vm.call('call_action', 'call.mute')
  const saved = h.vm.call('save')
  const next = await started({ phone: h.phone, device: h.device }, saved)
  assert.match(shows(next), /Unmute microphone/)
})

await check('a greeting cut off by a new bundle is said again whole, then the microphone opens', async () => {
  const h = await answered()
  assert.deepEqual(said(h), [REASON])
  const next = await reload(h)
  assert.deepEqual(said(next), [REASON], 'the greeting was neither finished nor said again')
  assert.equal(listens(next), 0, 'the microphone waits for the greeting')
  finishSpeaking(next)
  assert.equal(next.vm.call('listening'), true)
  const third = await reload(next)
  assert.deepEqual(said(third), [], 'a greeting heard is not repeated')
  assert.equal(third.vm.call('listening'), true, 'the call goes on listening')
})

await check('a muted greeting cut off is said again and the microphone stays closed', async () => {
  const h = await answered()
  h.vm.call('call_action', 'call.mute')
  const next = await reload(h)
  assert.deepEqual(said(next), [REASON])
  finishSpeaking(next)
  beats(next)
  assert.equal(listens(next), 0)
})

await check('a dismissed call screen stays dismissed, and call settings stay in front', async () => {
  const h = await answered()
  finishSpeaking(h)
  h.vm.call('call_action', 'call.dismiss')
  assert.equal(h.vm.call('call_screen'), null)
  const next = await reload(h)
  assert.equal(next.vm.call('call_screen'), null)
})

const offered = (h) => h.sheet().includes('call.resume')
const closed = (h, what) => {
  beats(h)
  assert.equal(h.vm.call('listening'), false, `${what}: the microphone is open`)
  assert.equal(h.calls.mic.at(-1)?.[0] ?? false, false, `${what}: the host's microphone is on`)
}
const hangUp = (h) => {
  h.vm.call('call_action', 'call.end')
  h.vm.call('call_event', { id: ID, state: 'ended' })
  assert.equal(row(h).state, 'ended')
}
// A new process over the same device database: no saved chat, Android has no call.
const restart = async (h) => {
  const next = await started({ phone: h.phone, device: h.device })
  next.vm.call('call_sync')
  return next
}
// The chat says what the sheet shows only once a beat has drawn it.
const call = async ({ handsfree = true } = {}) => {
  const h = await started()
  if (handsfree) handsFree(h)
  h.vm.call('call_sync')
  ring(h)
  h.vm.call('call_event', { id: ID, state: 'answered' })
  finishSpeaking(h)
  assert.equal(h.vm.call('listening'), true)
  return h
}
const mutedEverywhere = (h, what) => {
  assert.equal(row(h).muted, 1, `${what}: the call row does not say muted`)
  assert.match(shows(h), /Unmute microphone/, `${what}: the screen does not say muted`)
  closed(h, what)
}
const opensMicrophone = (h) => {
  const before = listens(h)
  return () => assert.equal(listens(h), before, 'the microphone was opened again')
}

for (const [name, before] of [['on', true], ['off', false]]) {
  for (const end of ['hang-up', 'mute then hang-up', 'a new bundle then hang-up']) {
    await check(`hands-free ${name} before the call: ${end} never opens the microphone`, async () => {
      let h = await call({ handsfree: before })
      if (end === 'mute then hang-up') h.vm.call('call_action', 'call.mute')
      if (end === 'a new bundle then hang-up') h = await reload(h)
      let same = opensMicrophone(h)
      hangUp(h)
      closed(h, 'after hang-up')
      same()
      assert.equal(sticky(h), false)
      assert.equal(offered(h), before, 'Resume hands-free is offered just when it was on before')
      h = await reload(h)
      closed(h, 'after a new bundle')
      assert.equal(listens(h), 0)
      assert.equal(offered(h), before)
      h = await restart(h)
      closed(h, 'after a restart')
      assert.equal(listens(h), 0)
      assert.equal(sticky(h), false)
      assert.equal(offered(h), before)
    })
  }
}

await check('Resume hands-free is the tap that opens the microphone again, once', async () => {
  const h = await call()
  hangUp(h)
  closed(h, 'after hang-up')
  h.vm.call('call_action', 'call.resume')
  assert.equal(sticky(h), true)
  h.clock.t += 20
  beats(h)
  assert.equal(h.vm.call('listening'), true)
  assert.equal(offered(h), false)
  h.vm.call('act', 'voice.talk.long_press')
  assert.equal(sticky(h), false)
  assert.equal(offered(h), false, 'switched off again, it is not offered again')
})

await check('call/resume brings the control into view and opens no microphone', async () => {
  const h = await call()
  assert.notEqual(h.vm.call('open_link', 'call/resume'), true, 'there is nothing to resume during a call')
  hangUp(h)
  h.vm.call('call_settings', true)
  h.vm.call('open_link', 'call/resume')
  assert.equal(h.vm.call('call_settings'), false, 'Settings still covers the control')
  assert.equal(offered(h), true)
  assert.equal(sticky(h), false)
  closed(h, 'after the link')
})

// The owner's words for "stop listening", each written to the call's row.
const STOPS = {
  '“Jevons, mic off” in the words': (h) => h.vm.call('on_speech', { text: 'Jevons mic off', final: false }),
  '“Jevons, mic off” heard by the device': (h) => h.vm.call('on_phrase', { id: 'mic_off' }),
  'End on the microphone notification': (h) => h.vm.call('on_audio_session', 'end'),
  'a long press on the microphone': (h) => h.vm.call('act', 'voice.talk.long_press'),
}
for (const [name, stop] of Object.entries(STOPS)) {
  await check(`${name} in a call keeps the microphone closed over a new bundle, hang-up and restart`, async () => {
    let h = await call()
    stop(h)
    mutedEverywhere(h, 'at once')
    h = await reload(h)
    mutedEverywhere(h, 'after a new bundle')
    assert.equal(listens(h), 0)
    hangUp(h)
    closed(h, 'after hang-up')
    assert.equal(listens(h), 0)
    assert.equal(sticky(h), false)
    assert.equal(offered(h), false, 'hands-free was switched off by the owner: it is not offered back')
    h = await reload(h)
    closed(h, 'after a new bundle')
    assert.equal(listens(h), 0)
    h = await restart(h)
    closed(h, 'after a restart')
    assert.equal(listens(h), 0)
  })
}

await check('“Jevons, mic off” over the greeting keeps the microphone closed', async () => {
  const h = await started()
  handsFree(h)
  h.vm.call('call_sync')
  ring(h)
  const before = listens(h)
  h.vm.call('call_event', { id: ID, state: 'answered' })
  h.vm.call('on_phrase', { id: 'mic_off' })
  if (h.calls.speak.length) finishSpeaking(h)
  beats(h)
  assert.equal(row(h).muted, 1)
  assert.equal(h.vm.call('listening'), false)
  assert.equal(listens(h), before)
})

// The chat's own microphone, with the call screen dismissed.
for (const [name, id] of [['tap', 'voice.talk'], ['hold', 'voice.talk.long_press']]) {
  await check(`a ${name} on the chat microphone in a muted call unmutes it: screen and microphone agree`, async () => {
    const h = await call({ handsfree: false })
    h.vm.call('call_action', 'call.mute')
    h.vm.call('call_action', 'call.dismiss')
    h.vm.call('act', id)
    h.clock.t += 20
    beats(h)
    h.vm.call('call_action', 'call.reopen')
    assert.equal(h.vm.call('listening'), true, 'the owner asked for the microphone')
    assert.equal(row(h).muted, 0)
    assert.match(shows(h), /"Mute microphone"/)
    assert.doesNotMatch(shows(h), /Unmute microphone|Microphone muted/)
  })
}

await check('the wake phrase does not open a muted call', async () => {
  const h = await call({ handsfree: false })
  h.vm.call('call_action', 'call.mute')
  const same = opensMicrophone(h)
  h.vm.call('on_phrase', { id: 'wake', said: 'hey jevons', rest: '', text: 'Hey Jevons' })
  same()
  mutedEverywhere(h, 'after the wake phrase')
})

await check('the talk key does not open a muted call', async () => {
  const h = await started({ caps: [...CAPS, 'hardware_keys', 'haptics'] })
  h.vm.call('call_sync')
  ring(h)
  h.vm.call('call_event', { id: ID, state: 'answered' })
  finishSpeaking(h)
  h.vm.call('call_action', 'call.mute')
  h.sheet()
  const same = opensMicrophone(h)
  const key = (phase) => h.vm.call('key', { key: 'volume_down', phase, repeat: 0, t: h.clock.t })
  key('down')
  h.clock.t += 0.4
  if (h.calls.after.some((t) => t && t[0] === 0.4)) h.fire(0.4)
  key('up')
  same()
  assert.equal(h.vm.call('listening'), false)
  assert.equal(row(h).muted, 1)
  assert.match(h.sheet(), /The call is muted/, 'the refused key says why')
})

// A read of the call's row that fails.
const BY_ID = (sql) => { if (/FROM owner_call_state WHERE call_id = \?/.test(sql)) throw new Error('injected read failure') }
const EVERY = (sql) => { if (/owner_call_state/.test(sql)) throw new Error('injected read failure') }
for (const [name, broken] of [['the call’s own row', BY_ID], ['every read of the call rows', EVERY]]) {
  for (const muted of [true, false]) {
    await check(`${name} unreadable during a reload of a ${muted ? 'muted' : 'live'} call: closed`, async () => {
      const h = await call()
      if (muted) h.vm.call('call_action', 'call.mute')
      const saved = h.vm.call('save')
      const next = await started({ phone: h.phone, device: h.device }, saved)
      next.hooks.query = broken
      const same = opensMicrophone(next)
      next.vm.call('call_sync')
      closed(next, 'while the row cannot be read')
      same()
      assert.match(shows(next), /Unmute microphone/, 'the screen offers to mute a closed microphone')
      assert.match(shows(next), /Microphone muted/)
      next.hooks.query = null
      next.vm.call('call_sync')
      beats(next)
      assert.equal(next.vm.call('listening'), !muted, 'once read, the row decides')
      assert.match(shows(next), muted ? /Unmute microphone/ : /"Mute microphone"/)
    })
  }
}

await check('a call that ends while its row cannot be read closes the microphone', async () => {
  const h = await call()
  h.hooks.query = BY_ID
  h.phone.state = 'ended'
  h.vm.call('call_event', { id: ID, state: 'ended' })
  closed(h, 'after the call ended')
  assert.equal(sticky(h), false)
})

// The bundle before this one kept no mute, greeting or earlier hands-free on the row (they read as
// the columns' defaults), and its saved chat carries the hands-free the call itself switched on.
const earlier = async ({ muted, gone }) => {
  const h = await call({ handsfree: false })
  if (muted) h.vm.call('call_action', 'call.mute')
  const saved = h.vm.call('save')
  h.device.prepare('UPDATE owner_call_state SET muted = 0, greeted = 0, hands_free_before = -1').run()
  if (gone) h.phone.state = ''
  return { h, next: await started({ phone: h.phone, device: h.device }, saved) }
}
for (const muted of [false, true]) {
  await check(`an upgrade during a ${muted ? 'muted' : 'live'} call of the earlier bundle: closed, and no consent invented`, async () => {
    const { next } = await earlier({ muted })
    const same = opensMicrophone(next)
    closed(next, 'before the call is taken up')
    next.vm.call('call_sync')
    if (next.calls.speak.length) finishSpeaking(next)
    closed(next, 'after the call is taken up')
    same()
    assert.equal(row(next).muted, 1)
    assert.equal(row(next).hands_free_before, 0)
    assert.match(shows(next), /Unmute microphone/)
    hangUp(next)
    closed(next, 'after hang-up')
    same()
    assert.equal(sticky(next), false)
    assert.equal(offered(next), false)
  })
}
await check('an upgrade after the earlier bundle’s call has ended: closed, and nothing to resume', async () => {
  const { next } = await earlier({ muted: false, gone: true })
  const same = opensMicrophone(next)
  closed(next, 'before the call is seen to have ended')
  next.vm.call('call_sync')
  closed(next, 'after')
  same()
  assert.equal(row(next).state, 'ended')
  assert.equal(sticky(next), false)
  assert.equal(offered(next), false)
})

// Telecom has the answer before the pad has taken the call up (a locked Fold, the app not yet in
// front): that is not yet the call's take-up, so nothing may listen, and nothing the owner had on is
// lost to it.
const answeredNotYetTakenUp = async () => {
  const h = await started()
  handsFree(h)
  h.vm.call('speech', { text: 'words not yet sent', final: false })
  h.vm.call('call_sync')
  h.vm.call('lifecycle', 'stop')
  h.sheet()
  ring(h)
  const before = listens(h)
  beats(h)
  assert.equal(listens(h), before, 'the microphone opened between the answer and the take-up')
  assert.equal(h.vm.call('listening'), false)
  return h
}
await check('between the answer and the take-up nothing listens, and hands-free is still offered back', async () => {
  const h = await answeredNotYetTakenUp()
  h.vm.call('lifecycle', 'active')
  h.sheet()
  h.vm.call('call_event', { id: ID, state: 'answered' })
  if (h.calls.speak.length) finishSpeaking(h)
  h.sheet()
  assert.ok(row(h).hands_free_before > 0, 'the take-up lost the hands-free the owner had on')
  hangUp(h)
  closed(h, 'after hang-up')
  assert.equal(offered(h), true)
})
await check('a call ended before it was taken up never opens the microphone', async () => {
  const h = await answeredNotYetTakenUp()
  h.phone.state = 'ended'
  h.vm.call('call_event', { id: ID, state: 'ended' })
  const before = listens(h)
  h.vm.call('lifecycle', 'active')
  h.sheet()
  closed(h, 'after the call ended')
  assert.equal(listens(h), before)
  assert.equal(sticky(h), false)
  assert.equal(offered(h), true)
})

await check('call settings stay in front when the voice takes the call up again', async () => {
  const h = await call()
  h.device.prepare('UPDATE owner_call_state SET panel_hidden = 2').run()
  const saved = h.vm.call('save')
  const next = await started({ phone: h.phone, device: h.device }, saved)
  next.vm.call('call_settings', true)
  next.vm.call('call_sync')
  assert.equal(next.vm.call('call_settings'), true, 'the take-up closed Settings')
  assert.equal(next.vm.call('call_screen'), null)
})

await check('a process that died in a muted call opens nothing, and offers hands-free back', async () => {
  const h = await call()
  h.vm.call('call_action', 'call.mute')
  h.phone.state = ''
  const next = await restart(h)
  closed(next, 'after the process died')
  assert.equal(listens(next), 0)
  assert.equal(row(next).state, 'ended')
  assert.equal(sticky(next), false)
  assert.equal(offered(next), true)
})

await check('Calls settings say when a missed call could not be shown', async () => {
  for (const [on, want] of [[false, true], [true, false], [undefined, false]]) {
    const phone = telecom()
    const answer = phone.call
    phone.call = (op, spec) => (op === 'status' ? { ...answer(op, spec), status_channel: on } : answer(op, spec))
    const h = await started({ phone })
    assert.equal(JSON.stringify(h.vm.call('call_sections')).includes('call.missed'), want)
  }
})

// ---- The three kinds of call ----

// An answered call of this mode, the pad's row as the service's row gives it.
const moded = async (mode, { expected = '', handsfree = false, muted = false, caps } = {}) => {
  const h = await started(caps ? { caps } : undefined)
  if (handsfree) handsFree(h)
  h.vm.call('call_sync')
  h.device.prepare(`INSERT INTO owner_call_state (call_id, state, at, ring_until, reason, address, mode, expected, muted)
    VALUES (?, 'ringing', ?, ?, ?, '', ?, ?, ?)`).run(ID, Date.now(), Date.now() + 30_000, REASON, mode, expected, muted ? 1 : 0)
  h.phone.state = 'answered'
  h.vm.call('call_event', { id: ID, state: 'answered' })
  return h
}
const hears = (h, text) => h.vm.call('on_speech', { text, final: true })
const ANSWERS = '["tea","coffee"]'
const sent = (h) => h.device.prepare("SELECT count(*) n FROM owner_message").get().n

await check('an alert says its words twice, never opens the microphone and hangs itself up', async () => {
  const h = await moded('alert')
  assert.deepEqual(said(h), [`${REASON} Again: ${REASON}`])
  assert.equal(listens(h), 0)
  assert.doesNotMatch(shows(h), /call\.mute/)
  h.vm.call('act', 'voice.talk')
  assert.equal(listens(h), 0, 'a tap on the chat microphone opened it in an alert')
  finishSpeaking(h)
  beats(h)
  assert.equal(listens(h), 0)
  assert.ok(h.phone.ops.includes('end'), 'the alert did not hang up')
  assert.equal(sticky(h), false)
})

await check('an alert leaves hands-free offered back, not reopened', async () => {
  const h = await moded('alert', { handsfree: true })
  finishSpeaking(h)
  beats(h)
  h.vm.call('call_event', { id: ID, state: 'ended' })
  closed(h, 'after an alert')
  assert.equal(offered(h), true)
})

await check('an ask reads back what it heard and keeps the confirmed answer, sending nothing to the chat', async () => {
  const h = await moded('ask', { expected: ANSWERS })
  assert.deepEqual(said(h), [`${REASON} Say tea, or coffee.`])
  assert.equal(listens(h), 0, 'the microphone waits for the question')
  finishSpeaking(h)
  assert.equal(listens(h), 1)
  assert.match(shows(h), /Listening/)
  assert.match(shows(h), /call\.answer\.1/)
  hears(h, 'Tea please')
  assert.equal(said(h).at(-1), 'I heard: tea. Right?')
  assert.equal(row(h).outcome, '', 'confirmed before it was read back')
  finishSpeaking(h)
  assert.equal(listens(h), 2)
  hears(h, 'Yes')
  assert.equal(row(h).outcome, 'confirmed')
  assert.equal(row(h).answer, 'tea')
  assert.equal(said(h).at(-1), 'Thank you.')
  finishSpeaking(h)
  assert.ok(h.phone.ops.includes('end'))
  assert.equal(sent(h), 0, 'the answer went to the conversation too')
})

await check('an ask that hears nothing twice is unclear; "no" asks again', async () => {
  const h = await moded('ask', { expected: ANSWERS })
  finishSpeaking(h)
  hears(h, 'coffee')
  finishSpeaking(h)
  hears(h, 'no')
  assert.match(said(h).at(-1), /Then what is your answer/)
  finishSpeaking(h)
  beats(h, 12)
  hears(h, '')
  assert.equal(row(h).outcome, 'unclear')
  assert.equal(row(h).answer, '')
})

await check('a tap on an expected answer is its own confirmation', async () => {
  const h = await moded('ask', { expected: ANSWERS })
  finishSpeaking(h)
  h.vm.call('call_action', 'call.answer.2')
  assert.equal(row(h).outcome, 'confirmed')
  assert.equal(row(h).answer, 'coffee')
  assert.equal(h.vm.call('listening'), false)
})

await check('a muted ask does not listen until the owner unmutes it', async () => {
  const h = await moded('ask', { expected: ANSWERS })
  h.vm.call('call_action', 'call.mute')
  finishSpeaking(h)
  beats(h)
  assert.equal(listens(h), 0)
  h.vm.call('call_action', 'call.mute')
  assert.equal(listens(h), 1)
})

await check('mute during an ask closes its microphone, and hang-up leaves it closed', async () => {
  const h = await moded('ask', { expected: ANSWERS })
  finishSpeaking(h)
  h.vm.call('call_action', 'call.mute')
  closed(h, 'muted')
  h.vm.call('on_speech', { text: 'tea', final: true })
  assert.equal(said(h).filter((s) => s.startsWith('I heard')).length, 0, 'a muted microphone answered')
  h.vm.call('call_action', 'call.mute')
  hangUp(h)
  closed(h, 'after hang-up')
})

// A Fold in Do Not Disturb, and the service's row for one call.
const quietCall = async (urgency, mode = 'ask') => {
  const phone = telecom()
  const inner = phone.call
  const rings = []
  phone.call = (op, spec) => {
    if (op === 'ring') rings.push(spec.id)
    const r = inner(op, spec)
    return r && op === 'status' ? { ...r, quiet: true } : r
  }
  const h = await started({ phone })
  const now = Date.now()
  h.replica.db.prepare(`INSERT INTO owner_call (call_id, reason, address, scheduled_at, expires_at, state, mode, urgency, expected)
    VALUES (?, ?, '', ?, ?, 'ringing', ?, ?, ?)`).run(ID, REASON, now - 5000, now + 60_000, mode, urgency, ANSWERS)
  h.vm.call('call_sync')
  h.rings = rings
  return h
}

await check('Do Not Disturb keeps a normal call from ringing and marks an ask for its card', async () => {
  const h = await quietCall('normal')
  assert.deepEqual(h.rings, [])
  assert.equal(row(h).state, 'missed')
  assert.equal(row(h).outcome, 'dnd')
})

await check('a critical call rings through Do Not Disturb', async () => {
  const h = await quietCall('critical')
  assert.deepEqual(h.rings, [ID])
  assert.equal(row(h).state, 'ringing')
  assert.equal(row(h).mode, 'ask')
  assert.equal(row(h).expected, ANSWERS)
})

for (const [name, mode] of [['call.test-alert', 'alert'], ['call.test-ask', 'ask']]) {
  await check(`${name} rings this Fold in ${mode} mode, by the link too`, async () => {
    const h = await started()
    assert.equal(h.vm.call('open_link', name.replace('.', '/')), true)
    beats(h, 4)
    const test = { ...h.device.prepare("SELECT * FROM owner_call_state WHERE call_id LIKE 'test:%'").get() }
    assert.equal(test.mode, mode)
    assert.equal(test.state, 'ringing')
    assert.ok(h.phone.ops.includes('ring'))
    assert.match(test.call_id, new RegExp(`^test:${mode}:`))
  })
}

await check('an agent cannot ring the Fold by opening a test call link', async () => {
  for (const name of ['test', 'test-alert', 'test-ask']) {
    const h = await started()
    h.vm.call('open_link', `call/${name}`, 'agent')
    beats(h, 4)
    assert.equal(h.phone.ops.includes('ring'), false, `${name}: an agent rang the Fold`)
    assert.equal(h.device.prepare("SELECT count(*) n FROM owner_call_state WHERE call_id LIKE 'test:%'").get().n, 0)
  }
})

// An ask's listen that is being talked over: words every second, for `seconds`.
const chatter = (h, seconds, words = (n) => `the news at ${n}`) => {
  for (let n = 0; n < seconds && h.vm.call('listening'); n++) {
    h.vm.call('on_speech', { text: words(n), final: false })
    beats(h, 1)
  }
}
const asked = async (opts) => {
  const h = await moded('ask', { expected: ANSWERS, ...opts })
  finishSpeaking(h)
  assert.equal(h.vm.call('listening'), true)
  return h
}

await check('an ask’s listen ends after 20 seconds, however long the radio talks', async () => {
  const h = await asked()
  const from = h.clock.t
  chatter(h, 60)
  assert.equal(h.vm.call('listening'), false, 'the microphone is still open')
  assert.ok(h.clock.t - from <= 25, `it stayed open ${h.clock.t - from} seconds`)
  assert.match(said(h).at(-1), /^I heard|^I didn/)
})

await check('the same words said again do not hold an ask’s listen open', async () => {
  const h = await asked()
  const from = h.clock.t
  chatter(h, 60, () => 'tea')
  assert.ok(h.clock.t - from <= 8, `repeats held it open ${h.clock.t - from} seconds`)
  assert.equal(said(h).at(-1), 'I heard: tea. Right?')
})

await check('a long ramble is not an answer, even one that names an expected answer', async () => {
  const h = await asked()
  hears(h, 'tea ' + 'and so on and so on '.repeat(40))
  assert.match(said(h).at(-1), /^I didn/)
  assert.equal(row(h).outcome, '')
})

await check('a long ramble with yes in it confirms nothing', async () => {
  const h = await asked()
  hears(h, 'tea')
  finishSpeaking(h)
  hears(h, 'yes ' + 'and so on and so on '.repeat(40))
  assert.equal(row(h).outcome, '')
})

await check('an ask that cannot listen says so and ends the call', async () => {
  const h = await moded('ask', { expected: ANSWERS })
  h.vm.call('call_action', 'call.mute')
  finishSpeaking(h)
  // (The app is behind as the owner unmutes: nothing can listen.)
  h.vm.call('lifecycle', 'stop')
  h.vm.call('call_action', 'call.mute')
  beats(h, 20)
  assert.equal(listens(h), 0)
  assert.equal(row(h).outcome, 'unclear')
  assert.ok(h.phone.ops.includes('end'), 'the call stayed up')
  assert.match(String(h.vm.call('toast')), /could not listen/)
})

await check('a tapped answer hangs up even when the voice never took the call', async () => {
  const h = await moded('ask', { expected: ANSWERS, caps: ['speak', 'audio_play'] })
  assert.equal(said(h).length, 0)
  h.vm.call('call_action', 'call.answer.1')
  assert.equal(row(h).outcome, 'confirmed')
  beats(h, 20)
  assert.ok(h.phone.ops.includes('end'), 'the call stayed up')
  assert.match(String(h.vm.call('toast')), /tea/)
})

// While Jevons asks, the only listening is the ask's own.
const conversation = {
  'a tap on the chat microphone': (h) => h.vm.call('act', 'voice.talk'),
  'a hold on the chat microphone': (h) => h.vm.call('act', 'voice.talk.long_press'),
  'the wake phrase': (h) => h.vm.call('on_phrase', { id: 'wake', said: 'hey jevons', rest: 'what time is it', text: 'Hey Jevons what time is it' }),
}
for (const [name, open] of Object.entries(conversation)) {
  await check(`${name} during an ask opens no conversation`, async () => {
    const h = await moded('ask', { expected: ANSWERS })
    open(h)
    h.clock.t += 20
    beats(h, 2)
    assert.equal(listens(h), 0, 'it listened over the question')
    finishSpeaking(h)
    assert.equal(listens(h), 1)
    open(h)
    beats(h, 2)
    assert.equal(listens(h), 1, 'a second listen opened')
    hears(h, 'tea')
    open(h)
    beats(h, 2)
    assert.equal(listens(h), 1, 'it listened over the read-back')
    assert.equal(sticky(h), false)
    assert.equal(sent(h), 0)
    finishSpeaking(h)
    hears(h, 'yes')
    assert.equal(row(h).outcome, 'confirmed')
  })
}

process.exit(failures ? 1 : 0)
