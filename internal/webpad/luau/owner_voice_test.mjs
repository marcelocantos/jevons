// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Another voice in the room never lands in the owner's draft (owner.luau,
// 2026-12-23: "So I'm in a chair" did). The pad with its voice modules, as
// voice_test.mjs runs it: the host's speech events carry spans with the pitch
// heard in each (VoicePitch.java). The draft has only the owner's words, a
// muted line under it says what was left out, and a tap puts it back.

import assert from 'node:assert/strict'
import { pad, page } from './voice_pad.mjs'

const caps = ['speech', 'speech_on_device', 'speech_hosted', 'speech_confirmed', 'speak']
const prefs = { jevonsVoiceRecognition: 'hosted' }

async function opened() {
  const h = await pad(caps, prefs)
  h.vm.call('open')
  h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  h.sheet()
  h.capability('recognition', { available: true, name: 'Soniox' })
  for (const at of h.calls.after.keys()) if (h.calls.after[at] && h.calls.after[at][0] === 0) { const t = h.calls.after[at]; h.calls.after[at] = null; h.vm.invoke(t[1]) }
  const walk = (node, visit) => {
    if (!node || typeof node !== 'object') return
    visit(node)
    for (const value of Object.values(node)) {
      if (Array.isArray(value)) value.forEach((item) => walk(item, visit))
      else walk(value, visit)
    }
  }
  h.node = (id) => {
    let found = null
    walk(JSON.parse(h.sheet()), (item) => { if (item.id === id) found = item })
    return found
  }
  return h
}

const his = { text: 'I want to check the battery tonight.', speaker: '1', hz: 114, voiced: 1.6, final: true }
const hers = { text: " So I'm in a chair.", speaker: '2', hz: 204, voiced: 1.1, final: true }
const more = { text: ' And then charge the car.', speaker: '1', hz: 110, voiced: 1.2, final: false }
const text = (spans) => spans.map((s) => s.text).join('').trim()

{
  const h = await opened()
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { text: text([his, hers]), final: false, engine: 'direct', spans: [his, hers] })
  assert.equal(h.vm.call('state').draft, 'I want to check the battery tonight.', 'her words are not in the draft')
  assert.equal(h.node('voiceOthers').text, "Left out another voice: “So I'm in a chair.” · tap to keep")
  assert.equal(h.node('voiceOthers').color, 'secondary', 'muted')
  // The log says how many and the pitch, never the words.
  const logged = h.calls.event.filter((e) => /another voice left out/.test(JSON.stringify(e)))
  assert.equal(logged.length, 1)
  assert.doesNotMatch(JSON.stringify(logged), /chair/)

  // More of his words: still only his.
  h.vm.call('speech', { text: text([his, hers, more]), final: false, engine: 'direct', spans: [his, hers, more] })
  assert.equal(h.vm.call('state').draft, 'I want to check the battery tonight. And then charge the car.')

  // The owner says it was his: while listening, nothing more of this dictation is left out.
  h.vm.call('act', 'voice.others')
  assert.equal(h.node('voiceOthers'), null, 'the hint goes once tapped')
  h.vm.call('speech', { text: text([his, hers, more]), final: false, engine: 'direct', spans: [his, hers, more] })
  assert.equal(h.vm.call('state').draft, "I want to check the battery tonight. So I'm in a chair. And then charge the car.")
  // And it was learnt as his voice.
  assert.equal(h.rows('SELECT COUNT(*) AS n FROM owner_pitch')[0].n, 1)
  h.vm.close()
}

{
  // After the dictation ended: the hint stays under the unsent draft, and a tap puts the words back
  // where they were said.
  const h = await opened()
  h.vm.call('act', 'voice.talk')
  const done = { ...more, final: true }
  h.vm.call('speech', { text: text([his, hers, done]), final: false, engine: 'direct', spans: [his, hers, done] })
  h.vm.call('act', 'chat.draft.tap')
  h.vm.call('speech', { text: text([his, hers, done]), final: true, confirmed: true, engine: 'direct', spans: [his, hers, done] })
  const draft = h.vm.call('state').draft
  assert.equal(draft, 'I want to check the battery tonight. And then charge the car.')
  // The owner's voice in the final words is learnt; hers is not.
  assert.equal(h.rows('SELECT COUNT(*) AS n FROM owner_pitch')[0].n, 1)
  assert.equal(h.rows('SELECT hz FROM owner_pitch')[0].hz, 114)
  assert.match(h.node('voiceOthers').text, /So I'm in a chair/)
  h.vm.call('act', 'voice.others')
  assert.equal(h.vm.call('state').draft, "I want to check the battery tonight. So I'm in a chair. And then charge the car.")
  assert.equal(h.node('voiceOthers'), null)
  h.vm.close()
}

{
  // Only another voice, and nothing of his: no words reach the draft, nothing is sent.
  const h = await opened()
  const sends = () => h.calls.request.filter((r) => r[1] === 'owner_message')
  h.vm.call('act', 'voice.talk')
  const alone = { ...hers, text: "So I'm in a chair.", speaker: '1' }
  h.vm.call('speech', { text: alone.text, final: false, engine: 'direct', spans: [alone] })
  assert.equal(h.vm.call('state').draft, '')
  for (let i = 0; i < 12; i++) h.fire(0.25)
  h.vm.call('speech', { text: alone.text, final: true, confirmed: true, engine: 'direct', spans: [alone] })
  for (let i = 0; i < 40; i++) h.fire(0.25)
  assert.equal(sends().length, 0, 'nothing of hers is sent')
  assert.equal(h.vm.call('state').draft, '')
  h.vm.close()
}

{
  // Words without spans (a recogniser that gives no times) are all kept, as before.
  const h = await opened()
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { text: "I want to check the battery tonight. So I'm in a chair.", final: false, engine: 'hosted' })
  assert.equal(h.vm.call('state').draft, "I want to check the battery tonight. So I'm in a chair.")
  assert.equal(h.node('voiceOthers'), null)
  h.vm.close()
}

{
  // The pitch is judged again as audio comes in, so the first words can be left out of one event
  // and be back in the next. The draft has them once ("The card The card", 2026-12-24).
  const h = await opened()
  h.vm.call('act', 'voice.talk')
  const first = { text: 'The card', speaker: '1', final: false }
  const heard = (spans) => h.vm.call('speech', { text: text(spans), final: false, engine: 'direct', spans })
  heard([first])
  assert.equal(h.vm.call('state').draft, 'The card')
  heard([{ ...first, hz: 190, voiced: 0.3 }])
  assert.equal(h.vm.call('state').draft, '', 'words now judged another voice leave the draft')
  const whole = { ...first, text: 'The card still does not work.', hz: 112, voiced: 1.4 }
  heard([whole])
  assert.equal(h.vm.call('state').draft, 'The card still does not work.', 'the first words are there once')
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { text: whole.text, final: true, confirmed: true, engine: 'direct', spans: [whole] })
  assert.equal(h.vm.call('state').draft.match(/The card/g)?.length ?? 1, 1)
  h.vm.close()
}

{
  // The same for any hosted transcript that takes its provisional words back (a noise it wrote
  // and then dropped, a relay that hears the audio again): the newest one is the dictation.
  const h = await opened()
  h.vm.call('act', 'voice.talk')
  for (const words of ['The play', '', 'The play icon looks incomplete.']) h.vm.call('speech', { text: words, final: false, engine: 'direct' })
  assert.equal(h.vm.call('state').draft, 'The play icon looks incomplete.')
  h.vm.close()
}

console.log('Owner voice: another voice is left out of the draft, said so under it, and put back by a tap')
