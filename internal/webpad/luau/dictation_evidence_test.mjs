// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// What the recogniser wrote is kept before anything rewrites it, and a
// dictation's words are tidied once as they settle in the draft, with a tap
// to take that back (the owner, 2026-12-25: "can we make sure that the logs
// capture enough information for us to data-mine my historical
// corrections?"). The pad with its voice modules, as voice_test.mjs runs it.
// The dictation's row has the words as heard (raw), as left in the draft
// (composed), the recogniser and the tidying rules' version; the message
// names its dictations; and a command is still read from the words as heard.

import assert from 'node:assert/strict'
import { pad, page } from './voice_pad.mjs'

const caps = ['speech', 'speech_on_device', 'speech_hosted', 'speech_confirmed', 'speak']
const prefs = { jevonsVoiceRecognition: 'hosted' }

async function opened() {
  const h = await pad(caps, prefs)
  h.vm.call('open')
  h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  h.sheet()
  h.capability('recognition', { available: true, provider: 'soniox', name: 'Soniox', model: 'stt-rt-v6' })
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
  h.dictations = () => h.rows('SELECT id, raw, raw_final, composed, model, cleanup, tokens, outcome FROM dictation ORDER BY pk')
  h.messages = () => h.rows('SELECT id, text FROM owner_message ORDER BY pk')
  h.links = () => h.rows('SELECT dictation_id, message_id, ordinal, span_from, span_to FROM dictation_message ORDER BY pk')
  return h
}
const speech = (h, text, final, more) => h.vm.call('speech', { text, final, confirmed: final ? true : undefined, engine: 'direct', ...more })

{
  // The owner taps the draft to take it over: the words settle as they are, tidied, and what the
  // recogniser wrote is on the dictation's row. While they were still coming, nothing touched them.
  const h = await opened()
  const heard = 'I need uh hammer for the the shelf'
  h.vm.call('act', 'voice.talk')
  speech(h, heard, false, { spans: [{ text: heard, from: 120, to: 2400, hz: 112, voiced: 1.8, final: false }], doubts: ['hammer'] })
  assert.equal(h.vm.call('state').draft, heard, 'words still coming are left exactly as heard')
  assert.equal(h.node('voiceTidied'), null, 'nothing is said while nothing was changed')
  h.vm.call('act', 'chat.draft.tap')
  assert.equal(h.vm.call('state').draft, 'I need a hammer for the shelf')
  assert.equal(h.node('voiceTidied').text, 'Tidied 2 places · tap to undo')
  assert.equal(h.node('voiceTidied').color, 'secondary', 'muted')
  let [d] = h.dictations()
  assert.equal(d.raw, heard, 'the words as the recogniser wrote them')
  assert.equal(d.raw_final, 0, 'the listen ended on provisional words')
  assert.equal(d.composed, 'I need a hammer for the shelf', 'the words as the dictation left them in the draft')
  assert.equal(d.cleanup, 1, 'the version of the rules that ran')
  assert.equal(d.model, 'soniox stt-rt-v6')
  assert.deepEqual(JSON.parse(d.tokens), { spans: [[heard, 120, 2400]], doubts: ['hammer'] })
  assert.equal(d.outcome, 'stopped')
  // The final words come after the row was closed: they are still its own, and the draft is the owner's.
  speech(h, heard + '.', true)
  ;[d] = h.dictations()
  assert.equal(d.raw, heard + '.')
  assert.equal(d.raw_final, 1)
  assert.equal(h.vm.call('state').draft, 'I need a hammer for the shelf', 'a late final never rewrites the draft')
  // The log says that it tidied and how much, never the words.
  const logged = h.calls.event.filter((e) => /dictation tidied/.test(JSON.stringify(e)))
  assert.equal(logged.length, 1)
  assert.doesNotMatch(JSON.stringify(h.calls.event), /hammer/)

  // One tap puts it back as it was heard, and the line goes.
  h.vm.call('act', 'voice.tidied')
  assert.equal(h.vm.call('state').draft, heard)
  assert.equal(h.node('voiceTidied'), null)

  // Sent by hand: the message names the dictation its words came from.
  h.vm.call('act', 'chat.send')
  const [m] = h.messages()
  assert.equal(m.text, heard)
  assert.deepEqual(h.links(), [{ dictation_id: d.id, message_id: m.id, ordinal: 1, span_from: 0, span_to: 'I need a hammer for the shelf'.length }])
  h.vm.close()
}

{
  // A change the owner makes elsewhere in the draft leaves the undo; one inside what was tidied ends it.
  const h = await opened()
  h.vm.call('act', 'voice.talk')
  speech(h, 'So, uh, we should merge it and then check the the build output tomorrow morning', false)
  h.vm.call('act', 'chat.draft.tap')
  assert.equal(h.vm.call('state').draft, 'So, we should merge it and then check the build output tomorrow morning')
  assert.ok(h.node('voiceTidied'))
  h.vm.call('act', 'chat.draft', 'So, we should merge it and then check the build output tomorrow morning, early')
  assert.ok(h.node('voiceTidied'), 'typing after it leaves the undo')
  h.vm.call('act', 'voice.tidied')
  assert.equal(h.vm.call('state').draft, 'So, uh, we should merge it and then check the the build output tomorrow morning, early', 'the undo keeps what the owner typed')
  h.vm.close()
}

{
  // A dictation that sends itself: the message goes tidied, its row has both ends, and the message
  // names it though no word was changed by hand (a control). Nothing is left under the empty box.
  const h = await opened()
  const heard = 'So, uh, there is uh problem with the relay.'
  h.vm.call('act', 'voice.talk')
  speech(h, 'So, uh, there is uh problem', false)
  h.vm.call('act', 'voice.talk')
  speech(h, heard, true)
  const [m] = h.messages()
  assert.equal(m.text, 'So, there is a problem with the relay.')
  const [d] = h.dictations()
  assert.equal(d.raw, heard)
  assert.equal(d.raw_final, 1)
  assert.equal(d.composed, m.text)
  assert.equal(d.cleanup, 1)
  assert.deepEqual(h.links(), [{ dictation_id: d.id, message_id: m.id, ordinal: 1, span_from: 0, span_to: m.text.length }])
  assert.equal(h.rows('SELECT COUNT(*) AS n FROM dictation_correction')[0].n, 0, 'sent as dictated: no correction')
  assert.equal(h.node('voiceTidied'), null)
  h.vm.close()
}

{
  // Words nothing was done to: the row still has them, with the rules' version, and nothing is shown.
  const h = await opened()
  h.vm.call('act', 'voice.talk')
  speech(h, 'Please check the battery tonight.', false)
  h.vm.call('act', 'voice.talk')
  speech(h, 'Please check the battery tonight.', true)
  const [d] = h.dictations()
  assert.equal(d.raw, 'Please check the battery tonight.')
  assert.equal(d.composed, 'Please check the battery tonight.')
  assert.equal(d.cleanup, 1)
  assert.equal(h.messages()[0].text, 'Please check the battery tonight.')
  assert.equal(h.links().length, 1)
  h.vm.close()
}

{
  // Every transform between the recogniser and the draft (the noise clip, the owner's corrections,
  // tidying) has what it was given on the row: raw is the recogniser's text, to the byte.
  const h = await opened()
  h.capability('recognition', { available: true, provider: 'soniox', name: 'Soniox', model: 'stt-rt-v6',
    replacements: [{ written: 'Solomon', heard: ['solo mun'] }] })
  const heard = 'Ask solo mun [cough] about the the plan'
  h.vm.call('act', 'voice.talk')
  speech(h, heard, false)
  assert.equal(h.vm.call('state').draft, 'Ask Solomon about the the plan')
  h.vm.call('act', 'chat.draft.tap')
  const [d] = h.dictations()
  assert.equal(d.raw, heard)
  assert.equal(d.composed, 'Ask Solomon about the plan')
  h.vm.close()
}

{
  // The owner sends while it still listens, as they usually do: the words go tidied, under the
  // same rules, and the row keeps them as heard. Nothing is left to undo.
  const h = await opened()
  const heard = 'I need uh hammer for the the shelf'
  h.vm.call('act', 'voice.talk')
  speech(h, heard, false)
  h.vm.call('act', 'chat.send')
  assert.equal(h.messages()[0].text, 'I need a hammer for the shelf')
  const [d] = h.dictations()
  assert.equal(d.raw, heard)
  assert.equal(d.composed, 'I need a hammer for the shelf')
  assert.equal(d.cleanup, 1)
  assert.deepEqual(h.links().map((l) => [l.dictation_id, l.span_from, l.span_to]), [[d.id, 0, h.messages()[0].text.length]])
  assert.equal(h.node('voiceTidied'), null, 'no undo after send')
  h.vm.close()
}

{
  // Words kept from a listen that was redialled, then sent while the next one listens: tidied too.
  const h = await opened()
  h.vm.call('act', 'voice.talk')
  speech(h, 'I need uh hammer for the the shelf', false)
  h.vm.call('speech', { error: 'hosted_unreached', engine: 'direct' })
  assert.equal(h.vm.call('state').draft, 'I need a hammer for the shelf', 'they will never be revised: settled')
  h.vm.call('act', 'chat.send')
  assert.equal(h.messages()[0].text, 'I need a hammer for the shelf')
  assert.equal(h.dictations()[0].composed, 'I need a hammer for the shelf')
  h.vm.close()
}

{
  // Typed, then sent, while it still listens: theirs, byte for byte.
  const h = await opened()
  h.vm.call('act', 'voice.talk')
  speech(h, 'Turn the the dimmer of', false)
  h.vm.call('act', 'chat.draft', 'Turn the the dimmer of uh lamp')
  h.vm.call('act', 'chat.send')
  assert.equal(h.messages()[0].text, 'Turn the the dimmer of uh lamp')
  h.vm.close()
}

{
  // A command sent while it listens is still read from the words as heard: one is taken as
  // before, and tidying makes none.
  const h = await opened()
  h.vm.call('act', 'voice.talk')
  speech(h, 'Stop the location share', false)
  h.vm.call('act', 'chat.send')
  assert.equal(h.rows('SELECT COUNT(*) AS n FROM command_note')[0].n, 1, 'the command was taken')
  h.vm.call('act', 'voice.talk')
  speech(h, 'Stop the the location share', false)
  h.vm.call('act', 'chat.send')
  assert.equal(h.rows('SELECT COUNT(*) AS n FROM command_note')[0].n, 1, 'no new command')
  assert.equal(h.messages().at(-1).text, 'Stop the location share')
  h.vm.close()
}

{
  // The owner types in the draft while it still listens: it is theirs, untouched, and what the
  // dictation had written there is kept as it stood, to read their change against.
  const h = await opened()
  h.vm.call('act', 'voice.talk')
  speech(h, 'Turn the the dimmer of', false)
  h.vm.call('act', 'chat.draft', 'Turn the the dimmer off')
  assert.equal(h.vm.call('state').draft, 'Turn the the dimmer off', 'nothing is tidied under the owner\'s typing')
  assert.equal(h.node('voiceTidied'), null)
  const [d] = h.dictations()
  assert.equal(d.raw, 'Turn the the dimmer of')
  assert.equal(d.composed, 'Turn the the dimmer of')
  assert.equal(d.cleanup, 0)
  h.vm.call('act', 'chat.send')
  const [m] = h.messages()
  assert.deepEqual(h.links().map((l) => [l.dictation_id, l.message_id, l.ordinal]), [[d.id, m.id, 1]])
  assert.equal(h.rows('SELECT COUNT(*) AS n FROM dictation_correction')[0].n, 1, 'and the correction is evidence as before')
  h.vm.close()
}

{
  // Tidying never makes a command. "Stop the location share" is one (liveloc.luau); with the word
  // doubled it is not, and it goes to the agent as the owner's message, tidied.
  const h = await opened()
  h.vm.call('act', 'voice.talk')
  speech(h, 'Stop the the location share', false)
  h.vm.call('act', 'voice.talk')
  speech(h, 'Stop the the location share.', true)
  assert.deepEqual(h.messages().map((m) => m.text), ['Stop the location share.'])
  assert.equal(h.rows('SELECT COUNT(*) AS n FROM command_note')[0].n, 0, 'no command was taken')
  h.vm.close()
}

{
  // Another voice's words are no part of what is kept: only the owner's.
  const h = await opened()
  const his = { text: 'I want to check the battery tonight.', speaker: '1', from: 0, to: 1900, hz: 114, voiced: 1.6, final: true }
  const hers = { text: " So I'm in a chair.", speaker: '2', from: 2500, to: 3600, hz: 204, voiced: 1.1, final: true }
  h.vm.call('act', 'voice.talk')
  speech(h, (his.text + hers.text).trim(), false, { spans: [his, hers] })
  h.vm.call('act', 'chat.draft.tap')
  const [d] = h.dictations()
  assert.equal(d.raw, 'I want to check the battery tonight.')
  assert.doesNotMatch(d.tokens, /chair/)
  h.vm.close()
}

{
  // The words leave the device after 72 hours; the row and its timing stay.
  const h = await opened()
  h.vm.call('act', 'voice.talk')
  speech(h, 'Please check the battery tonight.', false)
  h.vm.call('act', 'chat.draft.tap')
  assert.equal(h.dictations()[0].raw, 'Please check the battery tonight.')
  h.device.exec('UPDATE dictation SET started_at = started_at - 73 * 3600 * 1000')
  h.vm.call('act', 'chat.send')
  h.vm.call('act', 'voice.talk')
  const rows = h.dictations()
  assert.equal(rows.length, 2)
  assert.equal(rows[0].raw, null)
  assert.equal(rows[0].composed, null)
  assert.equal(rows[0].tokens, null)
  assert.equal(rows[0].outcome, 'stopped', 'the row stays')
  h.vm.close()
}

console.log('Dictation evidence: what was heard and what was left are on the dictation, a message names its dictations, tidying undoes in a tap and makes no command')
