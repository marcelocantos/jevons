// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// What the pad says of its microphone and its voice is what the host says of them: a microphone
// asked for is not one that hears, a sound asked for is not one that is heard, sound is not words,
// and a turn that may have lost its ending is the owner's to send.

import assert from 'node:assert/strict'
import { pad, page } from './voice_pad.mjs'

const MIC = ['speech', 'speech_on_device', 'speech_confirmed', 'speech_started', 'speech_hosted', 'level_meter', 'level_ring', 'speak', 'audio_play', 'playback_started']
const nodes = (n, out = []) => {
  if (Array.isArray(n)) n.forEach((x) => nodes(x, out))
  else if (n && typeof n === 'object') { if (n.type) out.push(n); Object.values(n).forEach((x) => nodes(x, out)) }
  return out
}
const seen = (h) => {
  const all = nodes(h.vm.call('sheet').sheet)
  const mic = all.find((n) => n.id === 'voice.talk')
  // dots: how many of the countdown's dots are still lit (undefined when nothing is counted).
  // ring: what is drawn round the microphone button (undefined when nothing is).
  const slot = all.find((n) => n.id === 'voice.ring')
  const count = all.find((n) => n.id === 'voiceCountdown')
  return { line: all.find((n) => n.id === 'voiceStatus')?.text, meter: all.find((n) => n.type === 'level_meter'), ring: slot && nodes(slot.children).length ? nodes(slot.children) : undefined, icon: mic?.icon, label: mic?.label,
    dots: count?.ops.filter((o) => o.fill === '#2563EB').length, slots: count?.ops.length }
}
const posts = (h) => h.calls.request.filter((r) => r[1] === 'owner_message').length
// The turn's beat, with the clock.
const beat = (h, n = 1) => { for (let i = 0; i < n; i++) { h.clock.t += 0.25; h.fire(0.25) } }
const levels = (h, level, n) => { for (let i = 0; i < n; i++) { h.clock.t += 0.1; h.vm.call('level', { level }) } }
async function open(caps = MIC, hosted = true) {
  const h = await pad(caps, hosted ? { jevonsVoiceRecognition: 'hosted' } : { jevonsVoiceSource: 'device' })
  h.vm.call('open')
  if (hosted) h.capability('recognition', { available: true, name: 'Test' })
  h.answer(h.calls.request.length - 1, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Hello.' }]), 200)
  return h
}

// The microphone never looks ready before the host has it open; then the ring has the meter.
{
  const h = await open()
  h.vm.call('act', 'voice.talk')
  let s = seen(h)
  assert.equal(s.icon, 'mic', 'asked for, not open')
  assert.match(s.label, /opening/)
  assert.doesNotMatch(s.line, /Starting|Listening/, 'a moment is not worth a word')
  assert.equal(s.meter, undefined, 'no meter before capture')
  beat(h, 2)
  assert.equal(seen(h).line, 'Starting…')
  h.vm.call('speech', { started: true })
  s = seen(h)
  assert.equal(s.icon, 'mic_on')
  assert.equal(s.line ?? '', '', 'the ring says it listens, not the line')
  assert.equal(s.meter.bars, 14)
  // Its first words made final: the next listen opens in a moment, which is not shown; a long
  // wait for the microphone is.
  h.hear('some words')
  s = seen(h)
  assert.equal(s.icon, 'mic_on')
  beat(h, 4)
  s = seen(h)
  assert.equal(s.icon, 'mic', 'the microphone has not come back')
  assert.equal(s.line, 'Starting…')
  assert.equal(s.meter, undefined)
}

// A cough moves the bars (the host's) and nothing else; a voice whose words do not come is
// not remarked on beside the countdown, which it neither hides nor lengthens.
{
  const h = await open()
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { started: true })
  levels(h, 0.02, 10)
  levels(h, 0.5, 4)
  levels(h, 0.02, 4)
  assert.equal(seen(h).line ?? '', '', 'a cough is not words on their way')
  assert.equal(h.vm.call('state').draft ?? '', '')
  h.vm.call('speech', { text: 'send the', final: false })
  beat(h)
  levels(h, 0.5, 14)
  assert.equal(seen(h).line, 'Sends on pause · tap to cancel', 'not late yet')
  assert.doesNotMatch(seen(h).line, /[●○]/, 'the countdown is the meter, not dots in the line')
  assert.equal(seen(h).slots, 14, 'one dot for each sample')
  const left = h.vm.call('state').turn.left
  levels(h, 0.5, 14)
  assert.equal(h.vm.call('state').turn.left, left, 'sound does not lengthen the pause')
  assert.equal(seen(h).line, 'Sends on pause · tap to cancel', 'late words are not the owner’s to know of')
  assert.ok(seen(h).dots > 0, 'the countdown is still shown')
  h.vm.call('speech', { text: 'send the report', final: false })
  assert.equal(seen(h).line, 'Sends on pause · tap to cancel', 'the words came')
  assert.equal(seen(h).dots, 14, 'and the pause is whole again')
  assert.equal(seen(h).meter.bars, 14, 'with the spikes on its dots')
  // The quiet runs out a dot at a time, and a tap on the line still cancels it.
  let last = 14
  for (let i = 0; i < 8; i++) { beat(h); const d = seen(h).dots; assert.ok(d <= last && d >= 1); last = d }
  assert.ok(last < 14, 'dots went out')
  assert.ok(seen(h).meter, 'a sound still spikes while the pause is counted')
  const before = posts(h)
  h.vm.call('act', 'voice.quiet')
  for (let i = 0; i < 40 && h.vm.call('listening'); i++) beat(h)
  assert.equal(posts(h), before, 'cancelled: nothing is sent')
  assert.equal(seen(h).dots, undefined)
}

// The relay gone: nothing is counted and no dots show; a final that never comes is not sent.
{
  const h = await open()
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { started: true })
  h.vm.call('speech', { text: 'half a thought', final: false })
  h.vm.call('speech', { mending: true })
  beat(h, 4)
  assert.ok(seen(h).dots > 0, 'a link soon mended is not mentioned')
  beat(h, 16)
  assert.doesNotMatch(seen(h).line ?? '', /Waiting|missing/)
  assert.equal(seen(h).dots, undefined, 'nothing is counted, so no countdown shows')
  assert.ok(seen(h).meter, 'the microphone is still kept')
  h.vm.call('speech', { mending: false })
  assert.ok(seen(h).dots > 0)
  beat(h, 12)
  assert.equal(seen(h).line, 'Sending…')
  beat(h, 9)
  assert.equal(seen(h).line, 'Sending…')
  for (let i = 0; i < 160 && h.vm.call('listening'); i++) beat(h)
  assert.equal(posts(h), 0, 'an ending that never came is not sent')
  // Once recovery has given up, the owner is told and what was heard is kept: a failure is never
  // silent. Not in the words they were shown for a mere drop, which recovery still mends unsaid.
  assert.match(seen(h).line ?? '', /^Transcription did not finish, so this was not sent\./)
  assert.doesNotMatch(seen(h).line ?? '', /may be missing/)
  assert.deepEqual(h.rows('SELECT text FROM parked_draft WHERE gone = 0').map((r) => r.text), ['half a thought'])
  // The next thing said is a message of its own, with nothing to tap or clear first.
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { started: true })
  assert.equal(h.vm.call('state').draft ?? '', '', 'the broken words are out of the way')
  h.vm.call('speech', { text: 'a whole thought', final: false })
  beat(h, 13)
  h.vm.call('speech', { text: 'a whole thought', final: true, confirmed: true })
  assert.equal(posts(h), 1)
  assert.equal(h.calls.request.filter((r) => r[1] === 'owner_message').at(-1)[2].text, 'a whole thought')
}

// The owner is still speaking as the pause runs out, and that was the end of it: the listen taken
// up after it hears only silence. What they said goes, with nothing asked of them (2026-12-25, in
// the car: "some words may be missing", and the microphone off).
{
  const h = await open()
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { started: true })
  h.vm.call('speech', { text: 'why is the microphone', final: false })
  beat(h, 13)
  assert.deepEqual(h.calls.stop_listening.at(-1)?.[0], { hold: true }, 'the microphone is kept: the pause may be taken back')
  h.vm.call('speech', { text: 'why is the microphone waiting', final: true, confirmed: true })
  assert.equal(h.calls.listen.at(-1)[0].carry, true, 'what it heard meanwhile goes first')
  h.vm.call('speech', { started: true })
  for (let i = 0; i < 25; i++) { beat(h); assert.doesNotMatch(seen(h).line ?? '', /missing/) }
  h.vm.call('speech', { text: '', final: true, confirmed: true })
  assert.equal(posts(h), 1, 'sent')
  assert.doesNotMatch(seen(h).line ?? '', /missing|Not sent/)
}

// Words made final, then the link lost with whatever was said after them: the turn is
// not sent, though every word it has was confirmed, and nothing is said of it.
{
  const h = await open()
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { started: true })
  h.vm.call('speech', { text: 'do not', final: true, confirmed: true })
  h.vm.call('speech', { started: true })
  h.vm.call('speech', { error: 'hosted: the Mac could not be reached for hosted recognition' })
  h.fire(0.5)
  h.vm.call('speech', { started: true })
  beat(h)
  assert.doesNotMatch(seen(h).line ?? '', /missing/)
  beat(h, 14)
  h.vm.call('speech', { text: '', final: true, confirmed: true })
  assert.equal(posts(h), 0)
  assert.equal(h.vm.call('state').draft, 'do not')
}

// The voice: preparing until its own sound is heard, stopped by the same tap from the first
// moment, and a late word of a stopped sound changes nothing.
const reply = async (caps = MIC) => {
  const h = await open(caps, false)
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { started: true })
  h.vm.call('speech', { text: 'a question', final: true, confirmed: true })
  h.vm.call('speech', { started: true })
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { text: '', final: true, confirmed: true })
  h.answer(h.calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)
  h.fire(0)
  h.answer(h.calls.request.length - 1, true, page(false, 4, [
    { id: 'i2', position: 2, from: 'owner', text: 'a question', message_id: 'm2' },
    { id: 'i3', position: 3, from: 'agent', text: 'An answer.' },
    { id: 'i4', position: 4, from: 'agent', text: 'And another.' }]), 200)
  // (The sent cue is over; what waited for it is asked of the host.)
  if (h.calls.play_audio.length) { h.vm.invoke(h.calls.play_audio.at(-1)[1], { finished: true }); h.clock.t += 0.6; h.vm.call('landed') }
  assert.equal(h.vm.call('phase'), 'speaking')
  return h
}
{
  const h = await reply()
  assert.doesNotMatch(seen(h).line, /Speaking|Preparing/, 'not heard yet, and not for long')
  h.clock.t += 1.05
  h.fire(1.05) // (the line is drawn again by then, whatever else happens)
  assert.equal(seen(h).line, '🔊 Preparing · 1 more · tap to stop')
  assert.equal(seen(h).meter, undefined, 'no meter while the device speaks')
  h.vm.call('playback', { id: 'another', state: 'started' })
  assert.match(seen(h).line, /Preparing/, "another sound's start is not this one's")
  const id = h.calls.speak.at(-1)[0].playback
  h.vm.call('playback', { id, state: 'started' })
  assert.equal(seen(h).line, '🔊 Speaking · 1 more · tap to stop')
}
{
  const h = await reply()
  const id = h.calls.speak.at(-1)[0].playback, stops = h.calls.stop_speaking.length, said = h.calls.speak.length
  h.vm.call('act', 'voice.quiet')
  assert.ok(h.calls.stop_speaking.length > stops, 'stopped before a word was heard')
  assert.equal(h.vm.call('phase'), 'idle')
  h.vm.call('playback', { id, state: 'started' })
  assert.doesNotMatch(seen(h).line, /Speaking|Preparing/)
  h.clock.t += 10
  h.vm.call('landed')
  assert.equal(h.calls.speak.length, said, 'no stopped reply returns')
}
// Stopped by the system: paused, not finished; taken up again by itself, or let go by a tap.
for (const tap of [false, true]) {
  const h = await reply()
  h.vm.call('playback', { id: h.calls.speak.at(-1)[0].playback, state: 'started' })
  const said = h.calls.speak.length
  h.vm.invoke(h.calls.speak.at(-1)[1], { stopped: true })
  assert.equal(seen(h).line, '🔊 Paused · tap to stop')
  if (tap) h.vm.call('act', 'voice.quiet')
  if (tap) assert.doesNotMatch(seen(h).line, /Paused/)
  h.clock.t += 6
  h.vm.call('landed')
  assert.equal(h.calls.speak.length, tap ? said : said + 1)
}
// A host that does not say when a sound is heard, or has no meter, shows what it did.
{
  const h = await reply(['speech', 'speech_on_device', 'speech_confirmed', 'speak'])
  assert.equal(seen(h).line, '🔊 Speaking · 1 more · tap to stop')
  assert.equal(h.calls.speak.at(-1)[0].playback, undefined)
}
console.log('mic and speaker: ok')

// The ring round the microphone: none while idle; while it listens, seven dots clockwise from 12
// o'clock with the host's spikes over them, the same whatever the level (the host draws the
// levels); spikes grow outwards only and stay inside the button; the countdown is the same dots,
// going out anticlockwise. The button is the size it was and the ring takes no touch.
{
  const h = await open()
  const slot = () => nodes(h.vm.call('sheet').sheet).find((n) => n.id === 'voice.ring')
  const button = () => nodes(h.vm.call('sheet').sheet).find((n) => n.id === 'voice.talk')
  assert.equal(seen(h).ring, undefined, 'idle: no ring of dots')
  assert.equal(slot().passthrough, true)
  assert.equal(button().min_width, 48)
  assert.equal(button().min_height, 48)
  h.vm.call('act', 'voice.talk')
  assert.equal(seen(h).ring, undefined, 'asked for, not open')
  h.vm.call('speech', { started: true })
  const at = (level) => { levels(h, level, 4); return JSON.stringify(slot()) }
  const silent = at(0)
  assert.equal(at(0.15), silent, 'a middling level changes nothing in the tree')
  assert.equal(at(1), silent, 'nor does a full one')
  const [live, dots] = slot().children
  assert.equal(dots.id, 'voiceDots')
  assert.equal(dots.ops.length, 14)
  assert.ok(dots.ops.every((o) => o.fill === '#2563EB'))
  const centre = (o) => [o.x + o.w / 2 - 24, o.y + o.h / 2 - 24]
  dots.ops.forEach((o, i) => {
    const [x, y] = centre(o)
    const turned = (Math.atan2(x, -y) + 2 * Math.PI) % (2 * Math.PI)
    assert.ok(Math.abs(turned - (i * 2 * Math.PI) / 14) < 1e-6, `dot ${i} clockwise from 12 o'clock`)
    assert.ok(Math.abs(Math.hypot(x, y) - 13.75) < 1e-6)
  })
  assert.equal(live.type, 'level_meter')
  assert.equal(live.bars, 14)
  assert.equal(live.inner + live.dot / 2, 13.75, 'a spike at rest is its dot')
  assert.ok(live.inner + live.reach <= 24, 'a full spike ends inside the button')
  assert.ok(live.inner > 11, 'and none comes nearer the icon than the dots')
  assert.equal(seen(h).icon, 'mic_on')
  h.vm.call('speech', { text: 'send the report', final: false })
  assert.equal(seen(h).dots, 14, 'the pause is whole')
  assert.ok(seen(h).meter, 'with the spikes over it')
  for (let i = 0; i < 6; i++) beat(h)
  const lit = seen(h).dots
  assert.ok(lit >= 1 && lit < 14, 'dots went out')
  const counted = slot().children
  assert.equal(counted[0].type, 'level_meter', 'spikes go on through the count, under the dots')
  assert.ok(counted[1].ops.every((o, i) => (o.fill === '#2563EB') === i >= 14 - lit), 'clockwise from 12 o\'clock, the way the spikes travel')
}

// A host that cannot draw the spikes still has the ring and its countdown.
{
  const h = await open(MIC.filter((c) => c !== 'level_ring'))
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { started: true })
  assert.equal(seen(h).meter, undefined)
  h.vm.call('speech', { text: 'send it', final: false })
  assert.equal(seen(h).dots, 14)
}
// A host that turns the ring: one node, turning once in the owner's pause, counting only while the
// pause runs down, and gone once the turn is stopping.
for (const pause of [3, 6]) {
  const h = await open([...MIC, 'level_orbit'])
  if (pause !== 3) h.vm.call('act', `voice.pause.${pause}`)
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { started: true })
  const only = () => { const r = seen(h).ring; assert.equal(r.length, 1); assert.equal(r[0].type, 'level_meter'); return r[0] }
  assert.equal(only().period, pause)
  assert.equal(only().counting, false, 'dots enter until words stop')
  h.vm.call('speech', { text: 'send it', final: false })
  assert.equal(only().counting, false, 'the pause is whole')
  beat(h, 2)
  assert.equal(only().counting, true)
  h.vm.call('speech', { text: 'send it now', final: false })
  assert.equal(only().counting, false, 'the words came: dots enter again')
  beat(h, pause * 4 + 1)
  assert.equal(seen(h).ring, undefined, 'the turn is stopping: nothing left in the ring')
}
console.log('mic ring ok')
