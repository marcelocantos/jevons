// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// What wakes Jevons (ears.luau, 🎯T1485): the phrases the module registers, against the table
// PhraseMatchTest.java holds the host's matcher to (internal/padmod/wake_words.json). The
// matching here is the host's contract: forms word for word, or one pattern a whole word.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'

const read = path => readFileSync(new URL('../../padmod/' + path, import.meta.url), 'utf8')
const table = JSON.parse(read('wake_words.json'))

// What the module registers on a host that takes patterns, and on one (an APK from before
// them) that does not and so hears the listed spellings only.
async function registered(patterns) {
  let spec
  const api = {
    phrases: s => { if (s) spec = s; return patterns ? { on: true, patterns: true } : { on: true } },
    event: () => null,
  }
  const vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
  vm.load({
    ears: read('bundle/ears.luau'),
    phrase: read('bundle/phrase.luau'),
    owner: read('bundle/owner.luau'),
    acknowledge: read('bundle/acknowledge.luau'),
    state: 'return { chat = {}, platform = "android", app_name = "Jevons" }',
    system: 'return { has = function() return true end }',
    facts: 'return { ready = function() return true end, query = function() return {} end, on_restored = function() end }',
    clock: 'return {}',
    voice: 'return { transcribing = function() return false end }',
    turn: 'return {}',
    liveloc: 'return { take = function() return false end, stop_phrase = function() return false end }',
    probe: 'local ears = require("ears") return { sync = function() ears.sync() end }',
  }, 'probe')
  vm.call('sync')
  return spec
}

const spec = await registered(true)
const plain = await registered(false)

const words = text => text.toLowerCase().replace(/['’]/g, '').split(/[^\p{L}\p{N}]+/u).filter(Boolean)
const wakes = s => s.phrases.filter(p => p.id === 'wake')
const hears = (s, patterns) => text => {
  const said = words(text)
  return wakes(s).some(p => said.some((_, at) =>
    (p.say ?? []).some(form => words(form).every((w, i) => said[at + i] === w))
    || patterns && p.like.every((pattern, i) => new RegExp(`^(?:${pattern})$`).test(said[at + i] ?? ''))))
}
const heard = hears(spec, true)
const plainly = hears(plain, false)

assert.equal(wakes(spec).length, 1)
assert.deepEqual(wakes(spec)[0].like, table.pattern, 'the Java test reads the module\'s own pattern')
assert.deepEqual(wakes(spec)[0].confirm, table.confirm, 'the Java test reads the module\'s own confirm spelling')
assert.deepEqual(wakes(spec)[0].near, table.near, 'the Java test reads the module\'s own near-miss list')
assert.equal(wakes(spec)[0].sound, 'hey_jevons', 'the wake phrase names the host\'s sound model (PhraseEar.knows)')
assert.equal(wakes(plain)[0].confirm, undefined, 'an older host is not given a confirm spelling')
assert.equal(wakes(plain)[0].near, undefined, 'an older host is not given a near-miss list')
assert.deepEqual(table.wake.filter(t => !heard(t)), [], 'did not wake')
assert.deepEqual(table.not_wake.filter(t => heard(t) || heard(`so then ${t} is coming`)), [], 'woke')

// PhraseMatchTest.java puts this list through the host's own parsing, cap and all.
assert.deepEqual(wakes(plain)[0].say, table.plain_say, 'the forms an older host is given')
assert.deepEqual(table.older_wake.filter(t => !plainly(t)), [], 'the older host did not wake')
assert.deepEqual(table.not_wake.filter(t => plainly(t)), [], 'the older host woke')
for (const s of [spec, plain]) assert.ok(!wakes(s)[0].say.some(f => /\bevans\b/.test(f)), 'no host is led towards another name')

// While another app records nothing is heard: the notice (the host's, in the module's words),
// Settings and the car screen say why, and stop saying it when that app stops.
{
  let other = false
  let drawn = 0
  const api = {
    phrases: s => ({ on: true, patterns: true, ...(other ? { other_recording: true } : {}) }),
    event: () => null,
    invalidate: () => { drawn++ },
  }
  const vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
  vm.load({
    ears: read('bundle/ears.luau'),
    phrase: read('bundle/phrase.luau'),
    owner: read('bundle/owner.luau'),
    acknowledge: read('bundle/acknowledge.luau'),
    state: 'return { chat = {}, platform = "android", app_name = "Jevons" }',
    system: 'return { has = function() return true end }',
    facts: 'return { ready = function() return true end, query = function() return {} end, on_restored = function() end }',
    clock: 'return {}',
    voice: 'return { transcribing = function() return false end }',
    turn: 'return {}',
    liveloc: 'return { take = function() return false end, stop_phrase = function() return false end }',
    probe: `local ears = require("ears") local S = require("state")
return {
  sync = function() ears.sync() end,
  heard = function(on) ears.on_phrase({ other_recording = on }) end,
  front = function() ears.on_lifecycle("active") end,
  footer = function() return ears.section().footer end,
  elsewhere = function() return S.mic_elsewhere == true end,
}`,
  }, 'probe')
  vm.call('sync')
  assert.ok(!/paused/.test(vm.call('footer')))
  // A host that can send a near-miss away says so where listening is chosen.
  assert.match(vm.call('footer'), /sends Soniox the first three seconds/)
  assert.doesNotMatch(vm.call('footer'), /stays on this device/)
  other = true
  vm.call('heard', true)
  assert.match(vm.call('footer'), /paused while another app uses the microphone/)
  assert.equal(vm.call('elsewhere'), true)
  assert.equal(drawn, 1, 'the screen is drawn again')
  other = false
  vm.call('heard', false)
  assert.ok(!/paused/.test(vm.call('footer')))
  assert.equal(vm.call('elsewhere'), false)
  // A change the module was not told of is read when the app comes to the front.
  other = true
  vm.call('front')
  assert.match(vm.call('footer'), /paused while another app/)
}
assert.match(spec.notice.shared, /paused while another app uses the microphone/)

// A near-miss asks the host to hear the stretch again, and wakes only through confirm_phrase.
{
  let heardAgain = null
  let confirmed = null
  const events = []
  const api = {
    phrases: () => ({ on: true, patterns: true }),
    event: (...args) => { events.push(JSON.stringify(args)); return null },
    rehear: (cb) => { heardAgain = cb },
    confirm_phrase: (text) => { confirmed = text; return true },
  }
  const vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
  vm.load({
    ears: read('bundle/ears.luau'),
    phrase: read('bundle/phrase.luau'),
    owner: read('bundle/owner.luau'),
    acknowledge: read('bundle/acknowledge.luau'),
    state: 'return { chat = {}, platform = "android", app_name = "Jevons" }',
    system: 'return { has = function() return true end }',
    facts: 'return { ready = function() return true end, query = function() return {} end, on_restored = function() end }',
    clock: 'return {}',
    voice: 'return { transcribing = function() return false end }',
    turn: 'return {}',
    liveloc: 'return { take = function() return false end, stop_phrase = function() return false end }',
    probe: `local ears = require("ears")
return { near = function() ears.on_phrase({ near = true, id = "wake", text = "Hey Evans" }) end }`,
  }, 'probe')
  vm.call('near')
  assert.equal(typeof heardAgain, 'object', 'a near-miss asks to hear the stretch again')
  vm.invoke(heardAgain, { text: 'Hey Jevons, what is on today' })
  assert.equal(confirmed, 'Hey Jevons, what is on today')
  confirmed = null
  vm.invoke(heardAgain, { text: '' })
  vm.invoke(heardAgain, { error: 'the speech service did not answer' })
  assert.equal(confirmed, null, 'an empty or failed hearing does not wake')
  // Audio that left the device is on record, with how it ended and none of its words.
  assert.equal(events.filter(e => e.includes('near miss heard again')).length, 2)
  assert.match(events.join(), /near miss not heard again: the speech service did not answer/)
  assert.doesNotMatch(events.join(), /Jevons, what|Hey Evans/)
  vm.release(heardAgain)
  vm.close()
}

// A host that cannot send one away still says the listening stays on the device.
{
  const api = { phrases: () => ({ on: true }), event: () => null, invalidate: () => null }
  const vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
  vm.load({
    ears: read('bundle/ears.luau'),
    phrase: read('bundle/phrase.luau'),
    owner: read('bundle/owner.luau'),
    acknowledge: read('bundle/acknowledge.luau'),
    state: 'return { chat = {}, platform = "android", app_name = "Jevons" }',
    system: 'return { has = function(c) return c ~= "rehear" end }',
    facts: 'return { ready = function() return true end, query = function() return {} end, on_restored = function() end }',
    clock: 'return {}',
    voice: 'return { transcribing = function() return false end }',
    turn: 'return {}',
    liveloc: 'return { take = function() return false end, stop_phrase = function() return false end }',
    probe: `local ears = require("ears")
return { footer = function() return ears.section().footer end }`,
  }, 'probe')
  assert.match(vm.call('footer'), /Listening stays on this device\./)
  vm.close()
}

// The host words no notice of its own: each comes from the module.
assert.equal(spec.alone, true, 'nothing is taken from another app\'s recording')
assert.deepEqual(spec.paused, { title: 'Tap to resume Hey Jevons', text: 'Listening is off until Jevons is opened.' })
assert.equal(spec.notice.channel, 'Listening')
assert.equal(spec.prompt.channel, 'Heard you')

// A surface that invites "Hey Jevons" is told when nothing hears it: the host refused, or later
// said it cannot.
async function unheard(answer, then, listening = true) {
  const api = { phrases: () => answer, event: () => null, invalidate: () => null, permission: () => null }
  const vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
  vm.load({
    ears: read('bundle/ears.luau'),
    phrase: read('bundle/phrase.luau'),
    owner: read('bundle/owner.luau'),
    acknowledge: read('bundle/acknowledge.luau'),
    state: 'return { chat = {}, platform = "android", app_name = "Jevons" }',
    system: 'return { has = function() return true end, permission = function() end }',
    facts: `return { on_restored = function() end, ready = function() return true end,
      query = function() return ${listening === null ? "nil" : `{ { listening = ${Number(listening)} } }`} end }`,
    clock: 'return {}',
    voice: 'return { transcribing = function() return false end }',
    turn: 'return {}',
    liveloc: 'return { take = function() return false end, stop_phrase = function() return false end }',
    probe: `local ears = require("ears") local S = require("state")
      return {
        sync = function() ears.sync() end,
        trouble = function(why) ears.on_phrase({ trouble = why }) end,
        section = ears.section,
        unheard = function() return S.not_listening == true end,
      }`,
  }, 'probe')
  vm.call('sync')
  if (then !== undefined) vm.call('trouble', then)
  if (listening === null) assert.match(vm.call('section').footer, /Could not read/)
  if (listening === false) assert.equal(vm.call('section').footer, undefined, 'no footer with listening off')
  const result = vm.call('unheard')
  vm.close()
  return result
}
assert.equal(await unheard({ on: true }), false, 'listening')
assert.equal(await unheard({ error: 'denied' }), true, 'the microphone was refused')
assert.equal(await unheard({ on: true }, 'the microphone could not be opened'), true, 'trouble later')
assert.equal(await unheard({ on: true, trouble: 'no recogniser' }, ''), false, 'trouble that passed')
assert.equal(await unheard({ on: false }, undefined, false), true, 'listening turned off')
assert.equal(await unheard({ on: true }, undefined, null), true, 'unreadable choice cannot enable listening')
assert.equal(await unheard({ on: false, trouble: 'listening is not running' }), true, 'the service never started')

// What the owner checks "Hey Jevons" by: what the host says at that moment, and when it last woke.
{
  let now = { on: true, sound_ms: 20 }
  const api = { phrases: () => now, event: () => null, invalidate: () => null }
  const vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
  vm.load({
    ears: read('bundle/ears.luau'),
    phrase: read('bundle/phrase.luau'),
    owner: 'return { other_phrase = function() return false end }',
    acknowledge: read('bundle/acknowledge.luau'),
    state: 'return { chat = {}, platform = "android", app_name = "Jevons" }',
    system: 'return { has = function() return true end }',
    facts: `local kept = {}
      return { ready = function() return true end, query = function() return {} end, on_restored = function() end,
        now_ms = function() return 1798163433000 end,
        setting = function(name) return kept[name] end, set_setting = function(name, v) kept[name] = v end }`,
    clock: 'return {}',
    voice: 'local p = "idle" return { transcribing = function() return false end, talk = function() p = "listening" return true end, phase = function() return p end, rest = function() p = "idle" end }',
    turn: 'return {}',
    liveloc: 'return {}',
    probe: `local ears = require("ears") local S = require("state")
      return { hearing = function() return S.hearing() end, wake = function() ears.on_phrase({ id = "wake", rest = "", text = "Hey Jevons" }) end, rest = function() require("voice").rest() end }`,
  }, 'probe')
  assert.equal(vm.call('hearing'), 'Listening for “Hey Jevons” now: say it to check. Not heard on this phone yet.')
  vm.call('wake')
  // The ears stand aside for the words that follow: that is no fault.
  now = { on: true, sound_ms: 9000 }
  assert.match(vm.call('hearing'), /^Heard you: Jevons is taking your words now\. Last heard/)
  now = { on: true, sound_ms: 20 }
  vm.call('rest')
  assert.match(vm.call('hearing'), /say it to check\. Last heard \w{3} \d\d:\d\d\.$/)
  for (const [state, words] of [
    [{ on: false }, /^Not listening: listening is not running\./],
    [{ on: true, trouble: 'the microphone could not be opened' }, /^Not listening: the microphone could not be opened\./],
    [{ on: true, other_recording: true }, /^Not listening: another app has the microphone\./],
    [{ on: true, sound_ms: 9000 }, /^Not listening: no sound is coming from the microphone\./],
  ]) {
    now = state
    assert.match(vm.call('hearing'), words)
  }
  vm.close()
}

// A delayed refusal is retried when the app is in front again, and a choice to stop stays stopped.
{
  let starts = 0, on = true
  const api = {
    phrases: spec => {
      if (spec) starts++
      return { on, patterns: true, trouble: on ? undefined : 'listening is not running' }
    },
    event: () => null,
    invalidate: () => null,
  }
  const vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
  vm.load({
    ears: read('bundle/ears.luau'),
    phrase: read('bundle/phrase.luau'),
    owner: read('bundle/owner.luau'),
    acknowledge: read('bundle/acknowledge.luau'),
    state: 'return { chat = {}, platform = "android", app_name = "Jevons" }',
    system: 'return { has = function() return true end, permission = function() end }',
    facts: 'return { ready = function() return true end, query = function() return {} end, on_restored = function() end, exec = function() return true end, now_ms = function() return 1 end, choice_ms = function() return 1 end }',
    clock: 'return {}',
    voice: 'return { transcribing = function() return false end }',
    turn: 'return {}',
    liveloc: 'return { take = function() return false end, stop_phrase = function() return false end }',
    probe: `local ears = require("ears")
      return {
        sync = function() ears.sync() end,
        off = function() ears.action("ears.listen", false) end,
        front = function() ears.on_lifecycle("active") end,
        trouble = function() ears.on_phrase({ trouble = "listening is not running" }) end,
      }`,
  }, 'probe')
  vm.call('sync')
  assert.equal(starts, 1, 'listening starts once')
  on = false
  vm.call('trouble')
  vm.call('front')
  assert.equal(starts, 2, 'coming to the front starts listening again')
  vm.call('off')
  vm.call('trouble')
  vm.call('front')
  assert.equal(starts, 2, 'focus and stale trouble cannot undo an explicit stop')
  vm.close()
}

console.log('wake words: ok')

// "Jevons, mic off" (ears.luau, 2026-12-22): the name straight before "mic off", or one of the
// ways a recogniser writes it, anywhere in what was said. The host is given it only when it can
// hear it while the app listens or speaks and keep the app where it is (busy); the module's own
// check of a recogniser's words (Soniox's included) takes the same list.
{
  const withBusy = async (busy) => {
    let spec
    const api = { phrases: s => { if (s) spec = s; return { on: true, patterns: true, busy } }, event: () => null }
    const vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
    vm.load({
      ears: read('bundle/ears.luau'),
      phrase: read('bundle/phrase.luau'),
      owner: read('bundle/owner.luau'),
      acknowledge: read('bundle/acknowledge.luau'),
      state: 'return { chat = {}, platform = "android", app_name = "Jevons" }',
      system: 'return { has = function() return true end }',
      facts: 'return { ready = function() return true end, query = function() return {} end, on_restored = function() end }',
      clock: 'return {}',
      voice: 'return { transcribing = function() return false end }',
      turn: 'return {}',
      liveloc: 'return { take = function() return false end, stop_phrase = function() return false end }',
      probe: `local ears = require("ears")
return {
  sync = function() ears.sync() end,
  at = function(text) return ears.mic_off_at(text) end,
  heard = function() return ears.MIC_OFF_HEARD end,
}`,
    }, 'probe')
    vm.call('sync')
    return { spec, vm }
  }
  const { spec: busySpec, vm } = await withBusy(true)
  const { spec: olderSpec } = await withBusy(false)
  const micOff = s => s.phrases.filter(p => p.id === 'mic_off')
  assert.equal(micOff(olderSpec).length, 0, 'a host that would open the app for it is not given it')
  assert.deepEqual(micOff(busySpec).map(p => p.like), table.mic_off_like, 'the Java test reads the module\'s own phrases')
  for (const p of micOff(busySpec)) {
    assert.deepEqual([p.busy, p.stay, p.within, p.more, p.anywhere], [true, true, true, true, true])
  }
  assert.deepEqual(micOff(busySpec).flatMap(p => p.say ?? []), ['jevons mic off'], 'the recogniser is led only to the phrase as meant')
  // Each heard form stands for something, and every form the host is given is one of them.
  const heardForms = vm.call('heard')
  assert.ok(heardForms.every(f => typeof f.heard === 'string' && /^(mic|microphone) off$/.test(f.means)))
  assert.deepEqual(heardForms.map(f => ['NAME', ...f.heard.split(' ')]), table.mic_off_like.map(l => ['NAME', ...l.slice(1)]))
  for (const mishearing of ['might off', 'mike off', 'my cough', 'mic of']) {
    assert.ok(heardForms.some(f => f.heard === mishearing), mishearing)
  }

  // The host's matching (any word of `like` a whole word, the phrase anywhere) and the module's
  // own, on the same table.
  const hostHears = text => {
    const said = words(text)
    return micOff(busySpec).some(p => said.some((_, at) =>
      p.like.every((pattern, i) => new RegExp(`^(?:${pattern})$`).test(said[at + i] ?? ''))))
  }
  assert.deepEqual(table.mic_off.filter(t => !hostHears(t)), [], 'the host did not hear it')
  assert.deepEqual(table.not_mic_off.filter(t => hostHears(t)), [], 'the host heard it')
  assert.deepEqual(table.mic_off.filter(t => vm.call('at', t) == null), [], 'the module did not hear it')
  assert.deepEqual(table.not_mic_off.filter(t => vm.call('at', t) != null), [], 'the module heard it')
  // Where it falls: the end, the middle, the start.
  assert.equal(vm.call('at', 'Book the table for eight. Jevons, mic off'), 6)
  assert.equal(vm.call('at', 'So I was telling Sam Jevons, mic off, about the'), 6)
  assert.equal(vm.call('at', 'Jevons might off'), 1)
  // The module's reading of the name is the host's NAME, word for word, on every spelling the
  // wake table has.
  const nameOf = t => words(t)[1]
  for (const t of [...table.wake, ...table.not_wake, ...table.older_wake]) {
    const name = nameOf(t)
    if (!name) continue
    const host = new RegExp(`^(?:${table.pattern[1]})$`).test(name)
    assert.equal(vm.call('at', `${name} mic off`) != null, host, `${name}: the module and the host disagree`)
  }

  // Ordinary talk, said near the phone while hands-free listens, never turns it off: a few
  // minutes of it, as recognisers write it, with the name and the words "mic", "off" and
  // "cough" among it.
  const talk = `So I was saying to Jevons the other day that the build might be off by a day.
    Mike said he'd turn the mic off after the call, and my cough has been bad all week.
    Can you ask Jevons to check whether the release is off? Kevin's mic is off again.
    The microphone is off on the laptop; Jevons, turn it back on later. Evans might come off the bench.
    Hey Jevons, what's on today? Jevons, remind me. It might all go off tomorrow. Mic check, one two.
    I'll take my coffee off the table. Jevons mostly works offline. The mike stand is off to the side.`
  assert.equal(vm.call('at', talk), null)
  const sentences = talk.split(/(?<=[.?!])\s+/)
  for (let i = 0; i < sentences.length; i++) {
    for (let j = i + 1; j <= sentences.length; j++) {
      assert.equal(vm.call('at', sentences.slice(i, j).join(' ')), null, sentences.slice(i, j).join(' '))
    }
  }
}
console.log('mic off: ok')
