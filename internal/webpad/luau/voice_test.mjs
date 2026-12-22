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
import { createVM } from '../app/vm.js'
import { deviceFacts, threadRows } from './replica.mjs'
import { SPEECH_NOTICE, shownWords } from './speech_notice.mjs'

const source = (name) => readFileSync(new URL(`../../padmod/bundle/${name}.luau`, import.meta.url), 'utf8')
const modules = (caps) => ({
  exchange: "return { request = host.request }",
  compose: source('compose'),
  facts: source('facts'),
  chat: source('chat'),
  reactions: source('reactions'),
  theme: source('theme'),
  chat_events: source('chat_events'),
  ears: source('ears'),
  liveloc: source('liveloc'),
  phrase: source('phrase'),
  nearhome: source('nearhome'),
  nearing: source('nearing'),
  crop: source('crop'),
  car: source('car'),
  system: 'return {}',
  clock: source('clock'),
  turn: source('turn'),
  doubts: source('doubts'),
  shown: source('shown'),
  json: source('json'),
  transcript: source('transcript'),
  voice: source('voice'),
  soundturn: source('soundturn'),
  sounds: source('sounds'),
  picture: source('picture'),
  overlay: source('overlay'),
  decide: source('decide'),
  markdown: source('markdown'),
  links: source('links'),
  // The pinned topics have their own test (topics_test.mjs).
  // Its refresh gives the chat one topic whose title is not boring, so the hints can be seen to leave it out.
  topics: 'local T = {} function T.refresh(c) c.topics = c.topics or { list = { { id = "k", title = "Rotate key a8Kd92LmQx71ZpT4" } } } end function T.strip() return {} end function T.attach() end function T.step() end function T.export() return {} end function T.import() end function T.selected() return nil end function T.sent() end function T.caption() return { type = "text", text = "" } end function T.action() return false end return T',
  state: `local S = { chat = nil, read_only = false }
function S.show_toast(message) S.toast = message end
local caps = { ${caps.map((c) => `${c} = true`).join(', ')} }
function S.can(name) return caps[name] == true end
return S`,
  pairing: 'local P = {} function P.paired() return true end function P.open() end function P.interrupted() end return P',
  main: `
local S = require("state")
local chat = require("chat")
local voice = require("voice")
local app = require("chat_events")
function app.inject()
    local turn = require("turn")
    turn.on("hear", function()
        host.listen({})
        voice.on_speech({text = "never sent", final = true})
        error("injected handler failure")
    end)
end
function app.jevons() S.app_cli = "jevons" end
function app.open() chat.open() end
-- Exercise the section alongside the chat in this module harness. The app
-- suite drives the real sheet, its navigation and its two entry points.
local settings, picking = false, false
function app.act(id, v)
    if id == "voice.settings" then
        settings, picking = not settings, false
        if settings then voice.refresh_settings() end
        return true
    elseif id == "voice.voices" or id == "voice.voices.back" then
        picking = id == "voice.voices"
    end
    return chat.action(id, v)
end
function app.state() return S.chat end
function app.sheet() return { sheet = chat.sheet(), speaker = voice.speaker(true), section = if settings then voice.settings_view(picking) else nil } end
function app.car(on, connected) S.in_car, S.car_connected = on, connected end
function app.disconnected() S.mac_unreachable = true end
function app.reconnected() S.mac_unreachable = false voice.reconnected() end
function app.imminent() voice.on_system({name="com.canticode.jevons.ACTION_UPDATE_IMMINENT"}) end
function app.speech(ev) voice.on_speech(ev) end
function app.corrected(text) return voice.corrected(text) end
function app.key(ev) voice.on_hardware_key(ev) end
function app.spoken(text) return voice.spoken_form(text) end
function app.marked() local n = 0 for _, m in S.chat.messages do if voice.spoken(m) then n += 1 end end return n end
function app.lifecycle(l) S.lifecycle = l voice.on_lifecycle(l) chat.on_lifecycle(l) end
function app.abandon() voice.abandon(S.chat) end
function app.rebind(id) S.chat.thread_id = id end
function app.listening() return voice.listening() end
function app.busy() return voice.busy() or chat.busy() end
function app.toast() return S.toast end
function app.fresh_module() require("doubts").reset() end
function app.doubted(text, doubts) return require("doubts").doubted(text, doubts) end
function app.level(ev) voice.on_level(ev) end
function app.runs(active, by_id) S.chat.active_run = active for _, m in S.chat.messages do if by_id and by_id[m.id] then m.run = by_id[m.id] end end end
function app.landed() chat.on_chat() end
-- Whether something is under way, judged from the chat's and the voice's own state, not by
-- chat.in_motion (which is what this checks): a reply being written or a send on its way, a
-- turn, a reply being said, hands-free waiting to listen again, or (setting, from the
-- harness's own record of the requests) a setting the daemon has still to take.
function app.motion(setting)
	local c = S.chat
	if c == nil or (S.lifecycle ~= nil and S.lifecycle ~= "active") then return false end
	if c.running or setting then return true end
	for _, m in c.messages do if m.live or m.pending then return true end end
	return voice.busy() or (type(c.voice) == "table" and c.voice.sticky == true)
end
function app.readTimer() return S.chat and S.chat.timer end
function app.due() local at = require("clock").next_due() return if at then at - require("clock").uptime() else nil end
function app.alert() require('soundturn').alert('t', require('sounds').resolve('three'), true) end
function app.backlog(p) voice.set_backlog(p) end
function app.cap(n) S.voice_backlog_cap = n end
function app.yield() return voice.yield("another app took the sound") end
function app.phase() return voice.phase() end
function app.restore(s) S.chat = nil chat.restore(s) end
function app.save() return chat.save() end
return app`,
})
function timedChoice(body) {
  const { at, ...choice } = body
  assert.ok(Number.isSafeInteger(at) && at > 0)
  return choice
}

const HOSTS = ['background_audio', 'tone', 'pad_state', 'request', 'after', 'cancel', 'listen', 'stop_listening', 'speak', 'stop_speaking', 'event', 'pref', 'set_pref', 'haptic', 'play_audio', 'stop_audio', 'voices', 'now', 'capture_keys', 'adjust_volume', 'field', 'request_id', 'invalidate', 'prepare_listen']

// The device database (facts.luau) is in memory, as h.device; opts.device shares another pad's. A message the
// owner sends is a row of it, seen among the requests as ['ROW', 'owner_message', {text, key, thread, spoken}]:
// answering it is the service writing where it landed.
// What the service says in place of a reply it will not read out (voice.OnScreen).
const ON_SCREEN = 'My reply is on the screen.'
const daemonSays = (vm, text) => vm.call('spoken', text) || (/[^\s·]/.test(text) ? ON_SCREEN : '')

async function pad(caps, prefs = {}, opts = {}) {
  const facts = deviceFacts((message, settle) => calls.request.push(['ROW', 'owner_message', message, settle]), opts.device?.prepare ? opts.device : undefined)
  const device = facts.db, rows = facts.query
  const calls = { background_audio: [], tone: [], pad_state: [], request: [], words: [], after: [], listen: [], stop_listening: [], speak: [], stop_speaking: [], event: [], haptic: [], play_audio: [], stop_audio: [], voices: [], capture_keys: [], adjust_volume: [], field: [], invalidate: [], prepare_listen: [] }
  const clock = { t: 100, ids: 0 }
  // hooks.stop runs inside host.stop_listening: a host that answers the stop before it returns.
  const hooks = {}
  const pendingWords = []
  const daemonWords = { text: undefined }
  // The agent replies the pad has been served, by id, so the daemon can answer for them.
  const served = new Map()
  const remember = (v) => {
    if (v && typeof v === 'object' && Array.isArray(v.messages)) {
      for (const m of v.messages) if (m && m.from === 'agent' && typeof m.id === 'string') served.set(m.id, String(m.text ?? ''))
    }
  }
  const host = (name, args) => {
    if (name === 'pad_state') { calls.pad_state.push(args); return true }
    if (name === 'now') return clock.t
    if (name === 'request_id') return 'dictation-' + (++clock.ids)
    // The spoken form of a reply (🎯T160) is asked of the daemon before the device speaks it.
    // It is answered after each call into the VM (never inside one): by default the daemon
    // answers with the reply's spoken form, or ON_SCREEN when it has none, as the service does; daemonWords.text(body) ->
    // string answers with other words, and daemonWords.text = null makes it not answer.
    if (name === 'request' && args[1] === '/v1/speech/words') { calls.words.push(args); pendingWords.push(args); return null }
    if (name === 'pref') return prefs[args[0]] ?? null
    if (name === 'set_pref') { prefs[args[0]] = args[1]; return null }
    if (name === 'device_schema' && hooks.schema) return hooks.schema(...args)
    if (name === 'chat_info') return { state: 'live', seq: 1 }
    if (facts.host[name]) return facts.host[name](...args)
    // host.background_audio() asks what the host holds: the grant stays from a notice
    // given until a nil lets it go.
    if (name === 'background_audio' && args.length === 0) {
      const last = calls.background_audio.at(-1)
      return { held: !!(last && last[0]) && !opts.refuseBackground, interrupted: false }
    }
    calls[name]?.push(args)
    if (name === 'background_audio') return !!args[0] && !opts.refuseBackground
    if (name === 'stop_listening' && hooks.stop) hooks.stop()
    if (name === 'after') return calls.after.length
    if (name === 'cancel') { calls.after[args[0] - 1] = null; return null }
    if (name in calls) return null
    throw new Error('unexpected host.' + name)
  }
  const vm = await createVM({ hostNames: [...HOSTS, 'chat_info', ...facts.names], host, variant: 'wasm' })
  vm.load(modules(caps), 'main')
  const call = vm.call.bind(vm)
  for (const how of ['call', 'invoke']) {
    const raw = vm[how].bind(vm)
    vm[how] = (...a) => {
      a.forEach(remember)
      const landing = typeof a[0] === 'function'
      if (landing) a[0](...a.slice(1))
      const result = landing ? call('landed') : raw(...a)
      while (pendingWords.length) {
        const ask = pendingWords.shift()
        const words = daemonWords.text === undefined
          ? daemonSays(vm, served.get(ask[2].message) ?? '')
          : daemonWords.text && daemonWords.text(ask[2])
        if (words) vm.invoke(ask[3], true, { text: words }, 200)
        else vm.invoke(ask[3], false, daemonWords.status ? 'No spoken paragraph.' : 'the daemon did not answer', daemonWords.status ?? 0)
      }
      return result
    }
  }
  // A setting written to the daemon stays to be taken until its newest write is answered with
  // success or refused (4xx); one that failed goes again with the next read. Judged from the
  // requests and their answers here, not from the voice's own record (V.dirty).
  const taken = new Set()
  {
    const raw = vm.invoke.bind(vm)
    vm.invoke = (ref, ok, res, status, ...rest) => {
      if (typeof ref !== 'function' && (ok === true || (typeof status === 'number' && status >= 400 && status < 500))) taken.add(ref)
      return raw(ref, ok, res, status, ...rest)
    }
  }
  const settingUntaken = () => {
    const newest = new Map()
    for (const r of calls.request) if (r[0] === 'POST' && r[1] === '/v1/voice/settings') newest.set(r[2]?.setting, r[3])
    for (const ref of newest.values()) if (!taken.has(ref)) return true
    return false
  }
  // The thread is the service's rows (replica.mjs). These journeys were written as reads of it, each
  // answered with a page: a read is kept among the requests as a marker (READ), so that a journey
  // still says where in the order of things the thread changed, and answering one writes the page's
  // rows and tells the app the replica changed. A read answered with a failure is a replica that
  // cannot be read.
  const READ = Symbol('the thread, as of now')
  const reached = new Set()
  const tell = threadRows(facts.replica, () => vm.call('landed'))
  const reading = () => { calls.request.push(['GET', '/v1/thread', undefined, READ]) }
  {
    const raw = vm.call.bind(vm)
    vm.call = (name, ...a) => {
      const result = raw(name, ...a)
      if (name === 'open' || name === 'restore') reading()
      return result
    }
  }
  const answer = (i, ...r) => {
    if (calls.request[i][3] !== READ) return vm.invoke(calls.request[i][3], ...r)
    const [ok, body] = r
    remember(body)
    if (!ok || typeof body !== 'object' || body.configured !== true) return tell(ok ? body : 'not a page')
    // (A page said how far the thread reached, `next`, whether or not it brought the message there:
    // the thread's rows reach as far by holding one, here something the chat does not show.)
    for (const m of body.messages ?? []) reached.add(body.thread_id + ':' + m.position)
    const messages = [...(body.messages ?? [])]
    if (typeof body.next === 'number' && body.next >= 0 && !reached.has(body.thread_id + ':' + body.next)) {
      reached.add(body.thread_id + ':' + body.next)
      messages.push({ id: 'reach-' + body.next, position: body.next, from: 'other', text: 'Something the chat does not show.' })
    }
    return tell({ ...body, messages })
  }
  // Fires the newest timer whose delay is `seconds`: 1 is the thread read, 2 the silence.
  // A chat with nothing under way reads on a change, or at its next moment due or its 30 s
  // backstop, not every second (chat.luau, next_read). So for 1, with no 1 s timer, the chat's
  // own read timer is fired, and only when nothing is under way: a turn, a reply being said or
  // dirty settings must have the 1 s read (in_motion).
  const fire = (seconds) => {
    let i = calls.after.findLastIndex((t) => t && t[0] === seconds)
    if (seconds === 1) {
      // A second passes: the voice's beat if it has one, else whatever the chat's clock holds, and
      // the thread is there to be changed.
      if (i === -1) {
        const id = vm.call('readTimer')
        i = id && calls.after[id - 1] ? id - 1 : -1
      }
      reading()
      if (i !== -1) { const t = calls.after[i]; calls.after[i] = null; vm.invoke(t[1]) }
      return
    }
    if (i === -1 && seconds === 0) { reading(); return }
    assert.notEqual(i, -1, `no ${seconds} s timer is waiting`)
    const t = calls.after[i]; calls.after[i] = null; vm.invoke(t[1])
    if (seconds === 0) reading()
  }
  const sheet = () => JSON.stringify(vm.call('sheet'))
  // The recogniser's session ends with these words; the turn does not.
  const hear = (text) => vm.call('speech', { text, final: true })
  // A second tap: the host is told to stop and answers with nothing more.
  const tapSend = () => { vm.call('act', 'voice.talk'); vm.call('speech', { text: '', final: true }) }
  // Assertions read the actual SQL choices. Seed values remain legacy host inputs.
  const choices = new Proxy(prefs, {
    get(target, name) {
      if (typeof name === 'string' && device.prepare("SELECT 1 FROM sqlite_schema WHERE name='setting'").get()) {
        const row = device.prepare("SELECT value FROM setting WHERE name=?").get(name)
        if (row) return JSON.parse(row.value)
      }
      return target[name]
    }
  })
  return { vm, calls, answer, fire, sheet, hear, tapSend, clock, prefs: choices, hooks, daemonWords, device, rows, declare: facts.host.device_schema }
}
const page = (running, next, messages) => ({ configured: true, thread_id: 'thread-jevons', title: 'Jevons', running, next, messages })

// Hands-free's two tones beside an open microphone: it is listening (880 Hz), and the ticks
// that count the pause before a turn sends itself.
const listenTones = (calls) => calls.tone.filter(([t]) => t.hz === 880).length
const countTicks = (calls) => calls.tone.map(([t]) => t).filter((t) => t.hz !== 880)

// The pause is counted aloud only in hands-free, and the count is the owner's to stop: new
// words start it again from its first tick, "Mute Jevons" and the cue setting silence it, and
// a turn begun by a tap has none.
{
  const { vm, calls, answer, fire, sheet, clock } = await pad(['speech', 'speak', 'audio_play', 'background_audio'], { jevonsVoiceSource: 'device' })
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('jevons')
  const beats = (n) => { for (let i = 0; i < n; i++) fire(0.25) }
  const said = (text) => vm.call('speech', { text, final: false })
  // A tap: the same pause, in silence.
  vm.call('act', 'voice.talk')
  vm.call('speech', { started: true })
  said('typed by voice with the screen in hand')
  beats(11)
  assert.equal(calls.tone.length, 0, 'a tapped turn is not counted aloud')
  beats(1)
  vm.call('speech', { text: 'typed by voice with the screen in hand', final: true })
  assert.equal(calls.play_audio.at(-1)[0].filename, 'sent.wav')
  vm.invoke(calls.play_audio.at(-1)[1], { finished: true })
  answer(calls.request.length - 1, true, { message_id: 'm0', delivery: 'started' }, 200)
  // Hands-free.
  vm.call('act', 'voice.talk.long_press')
  assert.equal(vm.call('hands_free_selected'), true)
  if (!vm.call('listening')) { clock.t += 20; fire(1) }
  assert.equal(vm.call('listening'), true)
  vm.call('speech', { started: true })
  said('one two three')
  beats(7)
  assert.deepEqual(countTicks(calls).map((t) => t.hz), [1319, 1480])
  // The owner speaks again: the pause starts again, and so does the count.
  said('one two three four five six seven')
  beats(2)
  assert.equal(countTicks(calls).length, 2, 'no tick while the owner is speaking')
  beats(1)
  assert.deepEqual(countTicks(calls).map((t) => t.hz), [1319, 1480, 1319])
  // "Mute Jevons": the count goes on in silence, and is heard again after.
  said('one two three four five six seven eight nine ten eleven')
  vm.call('act', 'voice.speaker.long_press')
  assert.equal(vm.call('listening'), true)
  beats(4)
  assert.equal(countTicks(calls).length, 3, 'a muted pad does not tick')
  vm.call('act', 'voice.speaker.long_press')
  beats(2)
  assert.deepEqual(countTicks(calls).map((t) => t.hz), [1319, 1480, 1319, 1480])
  // The cue setting turns the ticks off with the other cues.
  vm.call('act', 'voice.cue.off')
  beats(3)
  assert.equal(countTicks(calls).length, 4, 'no tick with cues off')
  vm.call('act', 'voice.cue.on')
  beats(3)
  assert.equal(calls.stop_listening.length, 2, 'the pause still ends the turn')
}

// A tick that a recogniser wrote down as a word would start the pause again at every tick, for
// good. Three counts in a row that each began with hardly a word more than the last, and the
// rest of the turn is counted in silence: it ends one pause later, and its log says what happened.
{
  const { vm, calls, answer, fire, sheet } = await pad(['speech', 'speak', 'audio_play', 'background_audio'], { jevonsVoiceSource: 'device' })
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('act', 'voice.talk.long_press')
  vm.call('speech', { started: true })
  let text = 'what I said'
  vm.call('speech', { text, final: false })
  let fired = 0
  // The recogniser "hears" each first tick as a word.
  while (calls.stop_listening.length === 0 && fired < 200) {
    const had = countTicks(calls).length
    fire(0.25)
    fired++
    if (countTicks(calls).length > had && countTicks(calls).at(-1).hz === 1319) {
      text += ' bip'
      vm.call('speech', { text, final: false })
    }
  }
  // Four counts began with a tick; the fourth was the third faint one and made no sound.
  assert.equal(countTicks(calls).length, 3, 'the ticks stop')
  assert.equal(fired, 3 * 3 + 12, 'the turn ends one pause after the ticks stop')
  assert.ok(calls.event.some(([, what]) => /counted in silence/.test(what)), 'the log says so')
  // A count that brought real words is not faint: three more words each time never goes quiet.
  vm.call('speech', { text, final: true })
}
{
  const { vm, calls, answer, fire, sheet } = await pad(['speech', 'speak', 'audio_play', 'background_audio'], { jevonsVoiceSource: 'device' })
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  vm.call('act', 'voice.talk.long_press')
  vm.call('speech', { started: true })
  let text = 'a thought'
  vm.call('speech', { text, final: false })
  for (let pause = 0; pause < 6; pause++) {
    for (let i = 0; i < 4; i++) fire(0.25)
    text += ' and then some more'
    vm.call('speech', { text, final: false })
  }
  assert.equal(countTicks(calls).length, 6, 'an owner who pauses to think hears every count begin')
}

// The pad's own microphone hears each tick, loudly. That is not the owner speaking: the level
// straight after a tick does not extend the pause (2026-12-22: the level rule above, which gives
// the pause a fresh start when it hears a voice in its last second, took the last tick for one).
// A voice in the same last second, clear of the tick, still does.
for (const voice of [false, true]) {
  const h = await pad(['speech', 'speech_on_device', 'speech_hosted', 'speech_confirmed', 'speak', 'audio_play', 'background_audio'],
    { jevonsVoiceRecognition: 'hosted' })
  h.vm.call('open')
  h.answer(0, true, page(false, 1, []), 200)
  h.sheet()
  h.answer(h.calls.request.findIndex(r => r[1] === '/v1/recognition/status'), true, { available: true, name: 'Soniox' }, 200)
  h.vm.call('act', 'voice.talk.long_press')
  assert.equal(h.vm.call('listening'), true)
  h.vm.call('speech', { started: true })
  h.vm.call('speech', { text: 'Please keep', final: false, confirmed: true, engine: 'direct' })
  const beat = () => { h.clock.t += 0.25; h.fire(0.25) }
  const level = (...levels) => { for (const l of levels) h.vm.call('level', { level: l }) }
  level(0.05, 0.05)
  for (let i = 0; i < 9; i++) beat()
  assert.deepEqual(countTicks(h.calls).map((t) => t.hz), [1319, 1480, 1661])
  // The last tick has just sounded, three quarters of a second before the stop.
  level(0.6, 0.7)
  if (voice) {
    h.clock.t += 0.6
    level(0.05, 0.4, 0.5)
  }
  for (let i = 0; i < 3; i++) beat()
  assert.equal(h.vm.call('state').turn.phase, voice ? 'listening' : 'stopping',
    voice ? 'a voice clear of the tick gives the pause a fresh start' : 'the tick did not extend the pause')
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
    // The 3 s pause is counted aloud behind the keyguard: a tick at each
    // quarter of it, each higher than the last, and the fourth beat is the stop.
    const before = countTicks(calls).length
    const heard = []
    for (let tick = 1; tick <= 12; tick++) {
      fire(0.25)
      if (countTicks(calls).length > before + heard.length) heard.push([tick, countTicks(calls).at(-1).hz])
    }
    assert.deepEqual(heard, [[3, 1319], [6, 1480], [9, 1661]])
    assert.ok(countTicks(calls).every((t) => t.ms <= 40 && t.volume <= 0.2), 'a tick is short and soft')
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
  const { vm, calls, answer, fire, sheet, hear } = await pad(['speech', 'speak', 'audio_play', 'background_audio'], { jevonsVoiceSource: 'device' })
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('act', 'voice.talk.long_press')
  vm.call('lifecycle', 'inactive')
  vm.call('lifecycle', 'background')
  vm.call('speech', { started: true })
  vm.call('speech', { text: 'words that never become final', final: false })
  // The recogniser fails under them: they are kept, unconfirmed, and the
  // turn cannot send itself. Locked, nobody can send them either.
  vm.call('speech', { error: 'network' })
  fire(0.3)
  vm.call('speech', { started: true })
  for (let tick = 0; tick < 12; tick++) fire(0.25)
  vm.call('speech', { text: '', final: true })
  assert.equal(vm.call('hands_free_selected'), false)
  assert.deepEqual(calls.background_audio.at(-1).slice(0, 2).map(v => v ?? null), [null, 'prop_nack'])
  vm.call('lifecycle', 'active')
  assert.equal(vm.call('state').draft, 'words that never become final')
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
  const status = () => h.calls.request.findLastIndex(r => r[1] === '/v1/recognition/status')
  h.answer(status(), true, { available: true, name: 'Soniox' }, 200)
  h.prefs.jevonsVoiceRecognition = 'hosted'
  const words = 'a thought '.repeat(22) + 'OK'
  vm.call('act', 'voice.talk')
  vm.call('speech', { text: words, final: false, engine: 'hosted' })
  vm.call('speech', { error: 'hosted: the Mac could not be reached for hosted recognition' })
  vm.call('act', 'voice.settings')
  h.answer(status(), false, 'unreachable', 0)
  vm.call('act', 'voice.settings')
  h.fire(0.5)
  const check = () => {
    assert.equal(vm.call('listening'), false)
    assert.equal(h.calls.pad_state.at(-1)[1] ?? null, null)
    assert.equal(h.rows("SELECT text FROM thread_draft WHERE thread_id = 'thread-jevons'")[0].text, words)
    assert.equal(h.sheet().split(words).length, 2, 'one visible copy')
    assert.ok(h.sheet().includes('Dictation lost its connection'), 'visible interruption')
  }
  check()
  vm.call('restore', vm.call('save'))
  check()
  vm.call('act', 'voice.settings')
  h.answer(status(), true, { available: true, name: 'Soniox' }, 200)
  vm.call('act', 'voice.settings')
  vm.call('act', 'voice.talk')
  vm.call('imminent')
  assert.deepEqual(h.calls.pad_state.at(-1), ['dictating', { active: true }])
  assert.equal(vm.call('listening'), true)
  vm.call('speech', { text: 'continued', final: false, engine: 'direct' })
  vm.call('disconnected')
  const stops = h.calls.stop_listening.length
  vm.call('act', 'voice.talk')
  assert.equal(h.calls.stop_listening.length, stops + 1, 'an open direct stream can finish without the Mac')
  vm.call('imminent')
  assert.deepEqual(h.calls.pad_state.at(-1), ['dictating', { active: true }])
  assert.equal(vm.call('listening'), true)
  vm.call('speech', { text: 'continued here', final: true, confirmed: true, engine: 'direct' })
  assert.equal(vm.call('state').draft, words + ' continued here')
  assert.equal(h.calls.request.filter(r => r[1] === 'owner_message').length, 0)
  vm.close()
}

// The spoken form: the first paragraph, without Markdown, links or marks.
{
  const { vm, clock } = await pad(['speech', 'speak'])
  assert.equal(vm.call('spoken', '**Landed**: `chat.luau` talks, see [the diff](https://x.test/d).\n\n## Evidence\n- one'),
    'Landed: chat.luau talks, see the diff.')
  assert.equal(vm.call('spoken', '🎯T148 is in progress.\nOne build remains.\n\nMore.'), 'target T148 is in progress. One build remains.')
  // Only a first block that is a paragraph of prose is read; anything else is silence.
  for (const reply of [
    '```sh\nmake gate\n```\n\nThat is the command.',
    '~~~\ncode\n~~~',
    '    indented code\n\nProse after.',
    '\tindented code',
    '## Verdict\n\nIt works.',
    'Verdict\n=======\n\nIt works.',
    'Verdict\n---\n\nIt works.',
    '- first item\n- second',
    '* first item',
    '1. first step\n2. second',
    '> quoted words',
    '| a | b |\n|---|---|\n| 1 | 2 |',
    'a | b\n---|---\n1 | 2',
    '---\n\nAfter a rule.',
    '<details>hidden</details>',
    '',
    '  \n\n',
  ]) assert.equal(vm.call('spoken', reply), '', JSON.stringify(reply) + ' is not read aloud')
  assert.equal(vm.call('spoken', '·'), '', 'the private acknowledgement is never spoken')
  assert.equal(vm.call('spoken', ' ·\n'), '')
  assert.equal(vm.call('spoken', 'A · B is fine.'), 'A · B is fine.')
  // The paragraph never takes in the block after it, blank line or not.
  assert.equal(vm.call('spoken', 'Run this.\n```sh\nrm -rf build\n```'), 'Run this.')
  assert.equal(vm.call('spoken', 'Three things changed:\n- one\n- two'), 'Three things changed:')
  assert.equal(vm.call('spoken', 'The answer.\n## Detail\nMore.'), 'The answer.')
  assert.equal(vm.call('spoken', '\n\n  The answer, after blank lines.\n\nMore.'), 'The answer, after blank lines.')
  assert.equal(vm.call('spoken', 'It is 3 - 2 = 1, not a list.'), 'It is 3 - 2 = 1, not a list.')
  assert.equal(vm.call('spoken', '2026 was the year.'), '2026 was the year.')
  const long = vm.call('spoken', 'First sentence here. ' + 'word '.repeat(200))
  assert.ok(long.length <= 500 && !long.endsWith(' '))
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
    vm.call('act', 'chat.draft', 'In the car')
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
  assert.ok(slow > 40 && slow <= 45, `a send on its way has its 45 s moment (${slow})`)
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
assert.match(sheet(), /Listening/)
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
assert.match(sheet(), /🎙 ●●●●●/)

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
assert.match(sheet(), /🎙 ●○○○○/)
fire(0.25)
assert.equal(calls.stop_listening.length, 1)
vm.call('speech', { text: 'in progress?', final: true })
const sent = calls.request.at(-1)
assert.deepEqual(sent.slice(0, 2), ['ROW', 'owner_message'])
assert.equal(sent[2].text, 'What is in progress?')
assert.equal(vm.call('state').draft, '')
assert.equal(vm.call('marked'), 0, 'the owner is not shown how a message was entered')
answer(calls.request.length - 1, true, { message_id: 'm2', delivery: 'started' }, 200)

// The agent is working: a visible state, and nothing spoken yet, not even what it writes on the way.
fire(0)
answer(calls.request.length - 1, true, page(true, 3, [
  { id: 'i2', position: 2, from: 'owner', text: 'What is in progress?', message_id: 'm2' },
  { id: 'i3', position: 3, from: 'agent', text: 'Checking the ledger.' } ]), 200)
assert.equal(calls.speak.length, 0)

// A new bundle arrives while the agent works: the reply is still spoken.
vm.call('restore', vm.call('save'))
fire(0)
answer(calls.request.length - 1, true, page(true, 3, []), 200)

// The turn is over: the first paragraph of the last reply is spoken, the whole reply is text.
fire(1)
answer(calls.request.length - 1, true, page(false, 4, [
  { id: 'i4', position: 4, from: 'agent', text: 'Two workers are **in progress**.\n\n## Voice\nDetail the owner reads.' } ]), 200)
assert.equal(calls.speak[0][0].text, 'Two workers are in progress.')
assert.match(sheet(), /Detail the owner reads/)
assert.match(sheet(), /Speaking/)
fire(1)
answer(calls.request.length - 1, true, page(false, 4, []), 200)
assert.equal(calls.speak.length, 1, 'a reply is spoken once')

// A tap on the microphone stops the voice at once and the owner has the turn.
const listens = calls.listen.length, hushes = calls.stop_speaking.length
vm.call('act', 'voice.talk')
assert.equal(calls.stop_speaking.length, hushes + 1)
assert.equal(calls.listen.length, listens + 1)
vm.invoke(calls.speak[0][1], { stopped: true })
assert.match(sheet(), /Listening/, 'the stopped speech answering late does not end the listening')

// A second tap sends; nothing heard sends nothing.
const before = calls.request.length
tapSend()
assert.equal(calls.request.length, before)
assert.doesNotMatch(sheet(), /Listening/)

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

// A tap on the status line while listening cancels: the words stay in the draft, unsent.
vm.call('act', 'voice.talk')
hear('never mind')
const unsent = calls.request.length
vm.call('act', 'voice.quiet')
vm.call('speech', { text: '', final: true })
assert.equal(calls.request.length, unsent)
assert.equal(vm.call('state').draft, 'never mind')
assert.doesNotMatch(sheet(), /Listening/)
vm.call('act', 'chat.draft', '')

// A host that never answers the stop still ends the turn, but its last words are not known:
// nothing is sent, the words stay in the draft and the owner is told (review finding 5).
{
  vm.call('act', 'voice.talk')
  hear('are you there')
  const before = calls.request.length
  vm.call('act', 'voice.talk')
  for (let i = 0; i < 6; i++) fire(0.25)
  assert.equal(calls.request.length, before, 'an unanswered stop sends nothing')
  assert.equal(vm.call('listening'), false)
  assert.equal(vm.call('state').draft, 'are you there')
  assert.match(sheet(), /last words did not arrive/)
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
  assert.doesNotMatch(sheet(), /Listening/)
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
  h.answer(h.calls.request.findIndex(r => r[1] === '/v1/recognition/status'), true, { available: true, name: 'Soniox' }, 200)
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
  assert.match(h.sheet(), /Listening/, 'and says it is listening')
  const listens = h.calls.listen.length
  h.vm.call('speech', { text: 'Please keep', final: false, confirmed: true, engine: 'direct' })
  h.vm.call('speech', { text: 'Please keep', final: true, confirmed: true, engine: 'direct' })
  for (let i = 0; i < 4 && h.calls.listen.length === listens; i++) h.fire(0.25)
  assert.ok(h.calls.listen.length > listens, 'the turn goes on in a second listen')
  assert.equal(last().wait, undefined, 'which streams at once')
}

// A fresh connection can take longer than the configured pause to return words.
for (const edge of ['level', 'final', 'relay', 'failed', 'empty']) {
  const h = await pad(['speech', 'speech_on_device', 'speech_hosted', 'speech_confirmed', 'speak'],
    { jevonsVoiceRecognition: 'hosted' })
  h.vm.call('open')
  h.answer(0, true, page(false, 1, []), 200)
  h.sheet()
  h.answer(h.calls.request.findIndex(r => r[1] === '/v1/recognition/status'), true, { available: true, name: 'Soniox' }, 200)
  h.vm.call('act', 'voice.talk')
  const words = (text, final = false) => h.vm.call('speech', { text, final, confirmed: true, engine: 'direct' })
  const ticks = n => { for (let i = 0; i < n; i++) h.fire(0.25) }
  words('Please keep')
  ticks(11)
  if (edge === 'level') {
    for (const level of [0.05, 0.05, 0.3, 0.4]) h.vm.call('level', { level })
    ticks(1)
    assert.equal(h.vm.call('state').turn.phase, 'listening', 'speech resumed before the words arrived')
    words('Please keep talking')
  } else {
    ticks(1)
    words('Please keep talking', true)
    ticks(16)
    assert.equal(h.vm.call('state').turn.phase, 'listening', 'second stream needs time for its first words')
    if (edge === 'empty') {
      ticks(8)
      words('', true)
      assert.match(h.sheet(), /missing/)
      assert.equal(h.vm.call('listening'), true)
      assert.equal(h.vm.call('state').draft, 'Please keep talking')
      continue
    }
    words('to me')
    ticks(12)
    if (edge === 'failed') {
      h.vm.call('speech', { error: 'hosted: The recording could not be transcribed.' })
      assert.match(h.sheet(), /missing/)
      assert.equal(h.vm.call('listening'), true)
      assert.equal(h.vm.call('state').draft, 'Please keep talking to me')
      continue
    }
    if (edge === 'relay') ticks(25)
    words('to me', true)
    assert.equal(h.calls.request.filter(r => r[1] === 'owner_message').at(-1)[2].text, 'Please keep talking to me')
  }
}

// Only the installer restores a cold process. A reload keeps the
// selection. Background and another recorder both fence an automatic open.
{
  const h = await pad(['speech', 'speak', 'audio_play'])
  const { vm, calls } = h
  vm.call('open')
  const read = () => h.answer(calls.request.findLastIndex(r => r[1].startsWith('/v1/thread')), true, page(false, 1, []), 200)
  read()
  h.sheet()
  assert.equal(vm.call('hands_free_selected'), false)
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
  const cues = calls.play_audio.length
  h.fire(4)
  assert.equal(calls.play_audio.length, cues + 1)
  vm.call('on_phrase', { other_recording: false })
  h.fire(1)
  read()
  assert.equal(vm.call('listening'), true)
}

// An empty draft held for editing blocks automatic reopening until blur.
{
  const h = await pad(['speech', 'speak'])
  h.vm.call('open')
  h.answer(0, true, page(false, 1, []), 200)
  h.vm.call('act', 'voice.talk.long_press')
  h.vm.call('act', 'chat.draft.tap')
  assert.match(h.sheet(), /Hands-free paused.*editing/)
  h.vm.call('act', 'chat.draft.blur')
  assert.equal(h.vm.call('listening'), true)
  h.vm.call('act', 'voice.talk.long_press')
  assert.equal(h.vm.call('state').voice.sticky, false)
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
  h.vm.call('act', 'chat.draft.tap')
  assert.match(h.sheet(), /Hands-free paused.*editing/)
  assert.match(h.sheet(), /mic_sticky_paused/, 'paused has a look of its own')
  assert.doesNotMatch(h.sheet(), /mic_sticky_busy|mic_sticky_on/)
  h.vm.call('act', 'chat.draft.blur')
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
// Tapping the draft keeps the words and pauses hands-free.
{
  const h = await pad(['speech', 'speech_on_device', 'speak'])
  h.vm.call('open')
  h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Hello.' }]), 200)
  h.vm.call('act', 'voice.talk.long_press')
  assert.equal(h.vm.call('listening'), true)
  h.hear('hands free words')
  h.vm.call('act', 'chat.draft.tap')
  assert.equal(h.vm.call('listening'), false)
  assert.equal(h.vm.call('state').voice.sticky, true)
  assert.equal(h.vm.call('state').draft, 'hands free words')
  // Long past the pause: nothing is sent and the microphone stays shut until the owner starts it.
  const listens = h.calls.listen.length
  const posts = () => h.calls.request.filter((r) => r[1] === 'owner_message').length
  const before = posts()
  const drain = (sec, n) => { for (let i = 0; i < n; i++) { if (h.calls.after.findLastIndex((x) => x && x[0] === sec) === -1) break; h.fire(sec) } }
  drain(0.25, 80)
  drain(0.7, 5)
  h.vm.call('speech', { text: 'hands free words and more', final: true })
  assert.equal(posts(), before, 'nothing is sent after the tap')
  assert.equal(h.calls.listen.length, listens, 'listening does not start again by itself')
  assert.equal(h.vm.call('listening'), false)
  h.vm.call('speech', { error: 'hosted: The recording could not be transcribed.' })
  assert.match(h.sheet(), /words may be missing/)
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

// Hands-free between turns: a tap on the box while the reply is being said, or while the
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
assert.match(sheet(), /🎙 Listening/)
tapSend()
assert.equal(calls.request.at(-1)[2].text, 'take your time')
vm.call('act', 'voice.pause.3')

// Closing the chat while listening lets the microphone go.
vm.call('act', 'voice.talk')
const stops = calls.stop_listening.length
vm.call('act', 'chat.close')
assert.equal(calls.stop_listening.length, stops + 1)

// A reply that opens with code is not read aloud by the device's own voice either.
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
  assert.deepEqual(calls.speak.map((c) => c[0].text), [ON_SCREEN], 'nothing of the reply itself is said')
  vm.invoke(calls.speak[0][1], { finished: true })
  assert.doesNotMatch(sheet(), /Speaking/)
  assert.doesNotMatch(sheet(), /not spoken/, 'whether a reply was spoken is never shown')
}

// A reply owed aloud that is not to be read out is answered with one fixed sentence, in the
// reply's own turn: once, for a spoken turn or with the speaker on, and for nothing else.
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
  // A spoken turn: a list, and a paragraph only the service refuses.
  {
    const h = await scene()
    let id = h.turn('what is left', '- one\n- two')
    assert.deepEqual(h.said(), [ON_SCREEN])
    assert.match(h.sheet(), /Speaking/)
    h.end()
    assert.equal(h.verdict(id), 'spoken')
    for (let i = 0; i < 5; i++) h.poll()
    assert.deepEqual(h.said(), [ON_SCREEN], 'said once')
    h.amend(id, '- one\n- three')
    assert.deepEqual(h.said(), [ON_SCREEN], 'and not again for an amendment that opens with a list too')
    h.daemonWords.text = () => ON_SCREEN
    id = h.turn('and the gate', 'A paragraph the service refuses.')
    assert.deepEqual(h.said(), [ON_SCREEN, ON_SCREEN])
    h.end()
    h.poll()
    assert.equal(h.said().length, 2)
    // A dot is never spoken.
    h.daemonWords.text = undefined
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
    assert.deepEqual([h.said().length, h.calls.words.length, h.verdict(id)], [0, 0, 'silent'])
    h.vm.close()
  }
  // Typed, with the speaker on.
  {
    const h = await scene()
    h.vm.call('act', 'voice.speaker')
    h.turn('a typed one', '# Three', false)
    assert.deepEqual(h.said(), [ON_SCREEN])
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
      if (h.said().length === 2 && h.verdict(id) === 'due') h.end({ error: 'no voice' })
    }
    assert.deepEqual(h.said(), [ON_SCREEN, ON_SCREEN])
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
    // The hosted voice, which is told the reply by name: the service answers with the sentence.
    const asked = () => h.calls.request.filter((r) => r[1] === '/v1/speech')
    const id = h.turn('a typed one', '- three', false)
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
    h.hear('reply is on the screen')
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
  assert.match(JSON.stringify(calls.event.at(-1)), /reply not spoken: typed turn/)
  // The speaker, turned on by a tap, stays on: replies to typed turns are spoken, and so is
  // what the agent says unprompted; a tap turns it off and stops the voice at once.
  assert.match(sheet(), /"speaker"/)
  vm.call('act', 'voice.speaker')
  assert.equal(calls.speak.length, 0, 'turning it on says nothing by itself')
  assert.match(sheet(), /speaker_on/)
  typed('two', 4)
  assert.equal(calls.speak.at(-1)[0].text, 'Answer to two')
  assert.equal(vm.call('marked'), 0)
  // A second reply arrives while the first is being said: the first finishes, then the newest
  // is said, and the one in between is dropped.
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

// The reply to a spoken turn is the answer to that turn, told by the run it belongs to where the
// thread read says so, not the next thing the agent happens to say.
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
  assert.equal(calls.speak.length, 0, 'the reply to something else is not taken for the answer')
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

  // A cough written down as a word is not a turn: nothing is sent, and it goes on listening.
  hear('Um.')
  for (let i = 0; i < 12; i++) fire(0.25)
  vm.call('speech', { text: '', final: true })
  assert.equal(calls.request.filter((r) => r[0] === 'POST').length, quietAt)
  assert.equal(vm.call('state').draft, '')
  assert.match(JSON.stringify(calls.event.at(-1)), /only noise was heard, not sent/)
  fire(0.7)
  assert.equal(vm.call('listening'), true)

  // While the turn is with the agent the ring shows it is busy, never a dark microphone.
  hear('second question')
  for (let i = 0; i < 12; i++) fire(0.25)
  vm.call('speech', { text: '', final: true })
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
// rather than drop them). Until 2026-12-17 one that waited more than 30 s was dropped.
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
  // A run's own way to its reply is text only: its last message is the reply.
  read([{ id: 'd1', position: 6, from: 'agent', text: 'Now the clerk note.', run: 'r4' }, { id: 'd2', position: 7, from: 'agent', text: 'Fourth answer.', run: 'r4' }], true, 'r4')
  assert.equal(calls.speak.length, 3, 'nothing of a run is said while it runs')
  read([{ id: 'd2', position: 7, from: 'agent', text: 'Fourth answer.', run: 'r4' }])
  assert.equal(calls.speak.length, 4)
  assert.equal(calls.speak[3][0].text, 'Fourth answer.')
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
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'away'")[0].state, 'due')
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
  assert.equal(row.state, 'due', 'a stop the owner did not make leaves the reply owed')
  assert.match(row.why, /interrupted/)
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
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'swap'")[0].state, 'due', 'a swap is not the owner stopping it')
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
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'moved'")[0].state, 'due')
}

// What is owed is per conversation and outlives the app (review of round 2, cv 5236, 5239): the
// boundary and the owner's choice are this device's facts for each thread, and a reply is never
// judged against the page of a conversation it is not in.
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
        (speech.text === ON_SCREEN && r.code && r.owed && r.read && !r.reason && !r.finished))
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
    const audible = !t.muted && (spoken || t.speaker || t.typed < 3)
    assert.equal(h.calls.request[sent][2].speaker, audible, JSON.stringify([id, spoken, t.muted, t.typed, t.speaker, h.calls.request[sent][2].speaker]))
    if (spoken || audible) {
      for (const turn of t.awaiting.values()) {
        if (turn.switched) turn.variants.add('switch between dictates')
        if (turn.typed) turn.variants.add('interleaved typing')
        turn.overlap = true
      }
      t.awaiting.set(id, { key, spoken, cancelled: !audible, variants: new Set() })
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
    const owed = t.speaker || !!turn
    const reason = turn?.cancelled ? 'the owner turned off reply audio' : undefined
    const variants = turn && !t.speaker && !reason ? [...turn.variants] : []
    for (const variant of variants) overlaps.add(variant)
    replies.set(id, { id, thread: t.id, text, code, owed, reason: owed && reason, chosen: owed && !!turn?.cancelled, variants })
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
        if (reply.read && verdict?.state !== 'silent') result.push(`${reply.id}: unowed reply ${JSON.stringify(verdict)}`)
        continue
      }
      if (verdict?.state === 'silent' || (reply.read && !verdict)) {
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
      t.speaker || (!t.muted && (t.typed < 2 || [...t.awaiting.values()].some((turn) => !turn.cancelled))) ? 'speaker off' : 'speaker on',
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

await test('each dictate keeps its own reply when a typed run finishes between them', async () => {
  const model = await speakerScenario()
  try {
    const answers = () => model.device.prepare('SELECT voice_reply FROM owner_message ORDER BY pk').all().map(r => r.voice_reply)
    for (const action of ['dictate', 'type', 'dictate', 'kill']) await model.step(action)
    assert.deepEqual(answers(), ['', '', ''])
    await model.step('reply arrives while dead', false, true)
    await model.step('restart')
    assert.deepEqual(answers(), ['', '', 'thread-jevons-5'])
    await model.step('reply arrives', false, true)
    assert.deepEqual(answers(), ['', 'thread-jevons-6', 'thread-jevons-5'])
    await model.step('reply arrives')
    assert.deepEqual(answers(), ['thread-jevons-7', 'thread-jevons-6', 'thread-jevons-5'])
    assert.deepEqual(model.problems(), [])
  } finally {
    model.close()
  }
})

await test('a transcript without run IDs does not collapse three answers into one', async () => {
  const model = await speakerScenario({ runs: false })
  try {
    for (const action of ['dictate', 'type', 'dictate', 'kill', 'reply arrives while dead',
      'reply arrives while dead', 'reply arrives while dead', 'restart']) await model.step(action)
    assert.deepEqual(model.problems(), [])
  } finally {
    model.close()
  }
})

for (const [name, setup] of [
  ['a reply between dictates', ['dictate', 'dictate', 'reply arrives', 'dictate', 'reply arrives', 'reply arrives']],
  ['a typed turn first', ['type', 'dictate', 'reply arrives', 'dictate', 'reply arrives', 'reply arrives']],
  ['a typed turn between', ['dictate', 'type', 'reply arrives', 'dictate', 'reply arrives', 'reply arrives']],
  ['a switch between dictates', ['dictate', 'switch away', 'switch back', 'dictate', 'reply arrives', 'reply arrives']],
  ['a switch before the replies', ['dictate', 'dictate', 'switch away', 'switch back', 'reply arrives', 'reply arrives']],
  ['replies while dead', ['dictate', 'type', 'kill', 'reply arrives while dead', 'restart', 'dictate', 'reply arrives', 'reply arrives']],
]) {
  await test(`without run IDs each dictate keeps its own reply (${name})`, async () => {
    const model = await speakerScenario({ runs: false })
    try {
      for (const action of [...setup, 'poll']) await model.step(action)
      assert.deepEqual(model.problems(), [])
    } finally {
      model.close()
    }
  })
}

await test('an outstanding pre-upgrade dictate survives a new dictate', async () => {
  const model = await speakerScenario()
  try {
    await model.step('dictate')
    await model.step('kill')
    // Appending the new columns leaves the old send with NULLs and
    // its claim still in voice_thread. The second send has its own row.
    model.device.exec(`UPDATE owner_message SET voice_reply = NULL, voice_run = NULL, voice_position = NULL;
      UPDATE voice_thread SET await_after = 1`)
    for (const action of ['restart', 'dictate', 'reply arrives', 'reply arrives']) await model.step(action)
    assert.deepEqual(model.problems(), [])
    assert.equal(model.device.prepare('SELECT await_after FROM voice_thread').get().await_after, null)
  } finally {
    model.close()
  }
})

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
        const returned = await model.step(action, code, newest)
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
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'x2'")[0].state, 'due')
  fire(1)
  answer(lastRead(calls), true, pageOf('thread-y', false, 7, []), 200)
  fire(0)
  answer(lastRead(calls), true, pageOf('thread-y', false, 7, []), 200)
  for (const r of rows("SELECT message_id, state, why, thread_id FROM reply_voice WHERE message_id IN ('x1', 'x2') ORDER BY message_id")) {
    assert.equal(r.state, 'due', `${r.message_id} stays owed in its own conversation (${r.why})`)
    assert.equal(r.thread_id, 'thread-jevons')
  }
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
  const [row] = rows("SELECT state, thread_id FROM reply_voice WHERE message_id = 's3'")
  assert.ok(row, 'the reply at position 3 is decided')
  assert.equal(row.thread_id, 'thread-short')
  assert.equal(calls.speak.length, 1)
  assert.equal(calls.speak[0][0].text, 'Short and new.')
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
  assert.ok(row, 'the reply that finished while the app was dead is decided')
  assert.equal(again.calls.speak.length, 1, `said on the next start (${row.state}: ${row.why})`)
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
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'flaky'")[0].state, 'due', 'one failure is tried again')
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

// The age limit counts only time the voice was free: a long dictation never costs the reply it
// was waiting for. A reply held off by the system past the limit is skipped visibly ("recent"),
// or still said ("all", car mode). The line saying so is read from the rows, so it outlives a
// restart, and a tap on it is kept too.
{
  const { vm, calls, answer, fire, sheet, clock, rows } = await pad(['speech', 'speak'])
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
for (const policy of ['recent', 'all']) {
  const first = await pad(['speech', 'speak'])
  const { vm, calls, answer, fire, sheet, clock, rows } = first
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('backlog', policy)
  vm.call('act', 'voice.speaker')
  fire(1)
  const msgs = [{ id: 'held', position: 2, from: 'agent', text: 'Held off.', run: 'r1' }]
  answer(lastRead(calls), true, page(false, 2, msgs), 200)
  // A long call: every try is cut off by the system. The second is the last, in car mode too.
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
// A reply still owed after the age limit is given up, except where every reply is said (car mode).
for (const policy of ['recent', 'all']) {
  const first = await pad(['speech', 'speak'])
  first.vm.call('open')
  first.answer(0, true, page(false, 1, []), 200)
  first.sheet()
  first.vm.call('act', 'voice.speaker')
  first.fire(1)
  const msgs = [{ id: 'old', position: 2, from: 'agent', text: 'Long owed.', run: 'r1' }]
  first.answer(lastRead(first.calls), true, page(false, 2, msgs), 200)
  first.vm.invoke(first.calls.speak[0][1], { stopped: true })
  first.device.exec("UPDATE reply_voice SET waited_ms = 200000 WHERE message_id = 'old'")
  const again = await pad(['speech', 'speak'], {}, { device: first.device })
  again.vm.call('backlog', policy)
  again.vm.call('open')
  again.answer(0, true, page(false, 2, msgs), 200)
  again.fire(1)
  again.answer(lastRead(again.calls), true, page(false, 2, []), 200)
  const [row] = again.rows("SELECT state, why FROM reply_voice WHERE message_id = 'old'")
  if (policy === 'all') {
    assert.equal(again.calls.speak.length, 1, 'car mode says it however long it waited')
    continue
  }
  assert.equal(row.state, 'skipped')
  assert.match(row.why, /waited more than 180 s/)
  assert.equal(again.calls.speak.length, 0)
}

// Car mode's cap (🎯T1485): with every reply owed however long it waited, only the newest few
// are said after a long absence; the older ones are given up, each with its reason. And a reply
// that yields to another app's sound (a call) stops at once, stays owed, and is
// said again from its start, once.
{
  const { vm, calls, answer, fire, sheet, clock, rows } = await pad(['speech', 'speak'])
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  vm.call('backlog', 'all')
  vm.call('cap', 3)
  vm.call('act', 'voice.speaker')
  fire(1)
  answer(lastRead(calls), true, page(false, 2, [{ id: 'first', position: 2, from: 'agent', text: 'Being said.', run: 'r1' }]), 200)
  assert.equal(calls.speak.length, 1)
  fire(1)
  answer(lastRead(calls), true, page(false, 7, [3, 4, 5, 6, 7].map(n => ({ id: 'late' + n, position: n, from: 'agent', text: `Reply ${n}.`, run: 'r' + n }))), 200)
  const states = () => Object.fromEntries(rows("SELECT message_id, state FROM reply_voice WHERE message_id LIKE 'late%'").map(r => [r.message_id, r.state]))
  assert.deepEqual(states(), { late3: 'skipped', late4: 'skipped', late5: 'due', late6: 'due', late7: 'due' }, 'only the newest three wait')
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
  assert.equal(states().late5, 'due', 'and stays owed')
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
  vm.invoke(calls.speak.at(-1)[1], { finished: true })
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
  const { vm, calls, answer, fire, sheet, hear, clock } = await pad(['speech', 'speak'])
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
// Hands-free never waits on the agent without a bound (2026-12-22: the owner, driving, found the
// microphone in its waiting state for over a minute while the Overseer was busy). Whatever the agent
// is doing, the microphone is the owner's again ANSWER_WAIT (10 s) after a turn is sent; the turn
// stays owed, so a reply that comes later is still said, once the owner has stopped speaking.
// Every case here is a different thing the wait could have been stuck on.
async function handsFreeSent(question) {
  const h = await pad(['speech', 'speak'])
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

// A busy agent: nothing has come back for a minute. The microphone is shut for ten seconds, not
// sixty; it is open again, showing listening, not the waiting dots. The reply, when it comes, closes
// it once the owner has been quiet, and is said.
{
  const { vm, calls, sheet, second, fire, clock, rows } = await handsFreeSent('what is the plan')
  const opened = calls.listen.length
  for (let i = 0; i < 8; i++) second(true)
  assert.equal(vm.call('listening'), false, 'shut while the answer is awaited')
  assert.match(sheet(), /mic_sticky_busy/)
  second(true)
  second(true)
  assert.equal(vm.call('listening'), true, 'ten seconds on, the microphone is the owner\'s again')
  assert.equal(calls.listen.length, opened + 1)
  assert.match(sheet(), /mic_sticky_on/)
  assert.ok(calls.event.some((e) => /no answer to the spoken turn in 10 s: the microphone reopens/.test(JSON.stringify(e))))
  // It stays open, however long the agent takes, without another turn being made of it.
  for (let i = 0; i < 40; i++) second(true)
  for (let i = 0; i < 12; i++) fire(0.25) // three quiet seconds on the open microphone
  assert.equal(vm.call('listening'), true)
  assert.equal(calls.speak.length, 0)
  // The reply comes at last. The owner is quiet, so it is said, never over an open microphone.
  second(false, [{ id: 'i3', position: 3, from: 'agent', text: 'The plan, after a minute.', run: 'r1' }])
  assert.equal(calls.speak.length, 1, 'the late reply is still said')
  assert.equal(calls.speak[0][0].text, 'The plan, after a minute.')
  assert.equal(vm.call('listening'), false, 'the microphone closes for it')
  vm.invoke(calls.speak[0][1], { finished: true })
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'i3'")[0].state, 'spoken')
  fire(0.7)
  assert.equal(vm.call('listening'), true, 'and opens again after it')
}

// A reply that never comes: the owner can speak again, and that is simply another turn. The bound
// applies to it as well, so nothing waits for ever.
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
  assert.match(sheet(), /mic_sticky_busy/, 'and it too awaits its answer')
  for (let i = 0; i < 12; i++) {
    clock.t += 1
    fire(1)
    answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(true, 2, [
      { id: 'i2', position: 2, from: 'owner', text: 'hello?', message_id: 'm2' },
      { id: 'i4', position: 3, from: 'owner', text: 'are you still there', message_id: 'm3' } ]), 200)
  }
  assert.equal(vm.call('listening'), true, 'no answer to the second turn either: it listens again')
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
// the end of their turn and is not lost; the new turn is sent first, and the reply is said after it.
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
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'i3'")[0].state, 'due', 'and the reply is tried again')
  // A late callback from the host is of no account.
  vm.invoke(calls.speak[0][1], { finished: true })
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'i3'")[0].state, 'due')
}
// The hosted voice: the owner sets it on the Mac; a pad's only choice is whether to use it. It
// is offered only while the daemon can use it, a reply is named and never sent as text, and a
// failed clip never switches the owner’s chosen output to local speech.
{
  const { vm, calls, answer, fire, sheet, hear, tapSend, clock, rows } = await pad(['speech', 'speak', 'audio_play'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  const status = calls.request.findIndex((r) => r[1] === '/v1/speech/status')
  answer(status, true, { available: false, reason: 'the hosted voice is off' }, 200)
  vm.call('act', 'voice.settings')
  assert.match(sheet(), /Hosted voice: the hosted voice is off/)
  assert.doesNotMatch(sheet(), /voice\.source\.hosted/)
  vm.call('act', 'voice.source.hosted')
  answer(calls.request.findLastIndex((r) => r[1] === '/v1/speech/status'), true, { available: true, name: 'Google Charon' }, 200)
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
  assert.equal(rows("SELECT state FROM reply_voice WHERE message_id = 'i3'")[0].state, 'due')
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
  const { vm, calls, answer, fire, sheet, hear, tapSend, clock } = await pad(['speech', 'speak', 'audio_play'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  answer(calls.request.findIndex((r) => r[1] === '/v1/speech/status'), true, { available: false, reason: 'the hosted voice is off' }, 200)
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
  answer(calls.request.findLastIndex((r) => r[1] === '/v1/speech/status'), true, { available: true, name: 'Google Charon' }, 200)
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

// The hosted voice stays the voice the owner hears through a status ask that goes unanswered, and
// through a cold start before any answer: neither is the service saying it has none (2026-12-18,
// replies were on the device's voice all morning). A hosted reply that fails is said in the
// device's voice that once, the owner is told once, and the next reply tries the hosted voice
// again. A reply the service declines to have read is not shown as a failure on either voice.
{
  const { vm, calls, answer, fire, sheet, hear, tapSend, clock, daemonWords } = await pad(['speech', 'speak', 'audio_play'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  // The first status ask goes unanswered (the exchange's timeout).
  answer(calls.request.findIndex((r) => r[1] === '/v1/speech/status'), false, 'No reply. Check your connection.', 0)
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
  assert.equal(calls.request.at(-1)[1], '/v1/speech', 'an unanswered status ask does not put replies on the device voice')
  assert.equal(calls.speak.length, spoke)
  vm.invoke(calls.request.at(-1)[3], true, { data: 'YWJj', mime: 'audio/mpeg', filename: 'reply.mp3' }, 200)
  vm.invoke(calls.play_audio.at(-1)[1], { finished: true })

  // Answered, then a later ask fails: the answer stands.
  clock.t += 31
  fire(1)
  answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, at - 1, []), 200)
  answer(calls.request.findLastIndex((r) => r[1] === '/v1/speech/status'), true, { available: true, name: 'Google Charon' }, 200)
  clock.t += 31
  fire(1)
  answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, at - 1, []), 200)
  answer(calls.request.findLastIndex((r) => r[1] === '/v1/speech/status'), false, 'The service restarted.', 503)
  turn('second', 'Still the hosted voice.')
  assert.equal(calls.request.at(-1)[1], '/v1/speech', 'one failed status ask does not switch voices')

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

  // The service answers that it has no hosted voice: the device's voice speaks, and the owner
  // is told once. A reply the service then declines (422) is not shown as a failure.
  clock.t += 31
  fire(1)
  answer(calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread')), true, page(false, at - 1, []), 200)
  answer(calls.request.findLastIndex((r) => r[1] === '/v1/speech/status'), true, { available: false, reason: 'Hosted speech is not configured' }, 200)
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
// keep; the pad sends only the voice's id, and never turns the hosted voice on or off.
{
  const { vm, calls, answer, fire, sheet, hear, tapSend, clock } = await pad(['speech', 'speak', 'audio_play'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  const last = (path) => calls.request.findLastIndex((r) => r[1] === path)
  answer(last('/v1/speech/status'), true, { available: true, name: 'Google Charon', voice: 'au-charon', voice_scope: 'all pads' }, 200)
  vm.call('act', 'voice.settings')
  answer(last('/v1/speech/status'), true, { available: true, name: 'Google Charon', voice: 'au-charon', voice_scope: 'all pads' }, 200)
  answer(last('/v1/speech/voices'), true, { voices: [
    { id: 'au-charon', name: 'Charon', accent: 'Australian', gender: 'male' },
    { id: 'au-kore', name: 'Kore', accent: 'Australian', gender: 'female' },
    { id: 'gb-puck', name: 'Puck', accent: 'British', gender: 'male' } ] }, 200)
  // The settings name the voice in one row; the list is a page of its own behind it.
  assert.match(sheet(), /Google Charon  ›/)
  assert.doesNotMatch(sheet(), /Kore/)
  vm.call('act', 'voice.voices')
  answer(last('/v1/speech/voices'), true, { voices: [
    { id: 'au-charon', name: 'Charon', accent: 'Australian', gender: 'male' },
    { id: 'au-kore', name: 'Kore', accent: 'Australian', gender: 'female' },
    { id: 'gb-puck', name: 'Puck', accent: 'British', gender: 'male' } ] }, 200)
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
  // Asked too fast: nothing plays, nothing is shown, the next tap goes through.
  const plays = calls.play_audio.length
  vm.call('act', 'voice.htest.2')
  vm.invoke(calls.request.at(-1)[3], false, 'a sample was asked for a moment ago', 429)
  assert.equal(calls.play_audio.length, plays)
  assert.doesNotMatch(sheet(), /moment ago|Speaking/)
  // Keep one: only the id goes; the daemon's answer is the new status and marks it.
  vm.call('act', 'voice.hpick.3')
  assert.deepEqual(calls.request.at(-1).slice(0, 3), ['POST', '/v1/speech/voice', { voice: 'gb-puck' }])
  vm.invoke(calls.request.at(-1)[3], true, { available: true, name: 'Google Puck', voice: 'gb-puck', voice_scope: 'all pads' }, 200)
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
  const { vm, calls, answer, fire, sheet } = await pad(['speech', 'speech_on_device', 'speak', 'audio_play'])
  vm.call('jevons')
  vm.call('open')
  answer(0, true, page(false, 1, []), 200)
  sheet()
  answer(calls.request.findIndex(r => r[1] === '/v1/speech/status'), true, { available: true, name: 'Hosted' }, 200)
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
  const { vm, calls, answer, fire, sheet, hear, tapSend, clock } = await pad(['speech', 'speech_on_device', 'speak', 'audio_play'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  answer(calls.request.findIndex((r) => r[1] === '/v1/speech/status'), true, { available: true, name: 'Google Charon' }, 200)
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
// 🎯T148: a pad's voice settings are the daemon's, per device. A value that arrives with the chat
// poll applies at once, without the gear open; a change in the gear is written back; whoever
// wrote last wins. The network recogniser is used only when the setting says so.
{
  const NETWORK = 'jevonsVoiceNetwork', RECOG = 'jevonsVoiceRecognition', PAUSE = 'jevonsVoicePause', LIMIT = 'jevonsHandsFreeQuiet', CUE = 'jevonsVoiceCue', SOURCE = 'jevonsVoiceSource'
  const voicePage = (voice, next = 1) => ({ ...page(false, next, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), voice })
  const writes = (calls) => calls.request.filter((r) => r[0] === 'POST' && r[1] === '/v1/voice/settings')
  const lastRead = (calls) => calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread'))
  const poll = (h, voice, next = 1) => { h.fire(1); h.answer(lastRead(h.calls), true, voicePage(voice, next), 200) }

  // A value in the poll applies with the sheet never opened.
  {
    const h = await pad(['speech', 'speech_on_device', 'speech_network', 'speak'])
    const { vm, calls, answer, hear, tapSend, prefs } = h
    vm.call('open')
    answer(0, true, voicePage({ rev: 1, recognition: 'network', pause: 4, quiet_limit: 120, cue: 'off', source: 'device' }), 200)
    assert.equal(prefs[RECOG], 'network')
    assert.equal(prefs[PAUSE], 4)
    assert.equal(prefs[LIMIT], 120)
    assert.equal(prefs[CUE], false)
    assert.equal(prefs[SOURCE], 'device')
    assert.equal(writes(calls).length, 0, 'what the daemon holds is not written back')
    vm.call('act', 'voice.talk')
    assert.equal(calls.listen.at(-1)[0].network, true, 'the network recogniser is used because the setting says so')
    assert.equal(calls.listen.at(-1)[0].require_on_device, false)
    tapSend()
    // The next poll changes it back and the very next listen is on the device.
    poll(h, { rev: 2, recognition: 'device', pause: 6, quiet_limit: 0, cue: 'on', source: 'hosted' })
    assert.equal(prefs[RECOG], 'device')
    assert.equal(prefs[PAUSE], 6)
    assert.equal(prefs[LIMIT], 0)
    assert.equal(prefs[CUE], true)
    assert.equal(prefs[SOURCE], 'hosted')
    vm.call('act', 'voice.talk')
    assert.equal(calls.listen.at(-1)[0].network, undefined)
    assert.equal(calls.listen.at(-1)[0].require_on_device, true)
    tapSend()
    // A setting the daemon does not hold is left as the pad has it; an older answer changes nothing.
    poll(h, { rev: 3, cue: 'off' })
    assert.equal(prefs[CUE], false)
    assert.equal(prefs[PAUSE], 6)
    poll(h, { rev: 2, cue: 'on', pause: 4 })
    assert.equal(prefs[CUE], false, 'a revision older than the one applied is ignored')
    assert.equal(prefs[PAUSE], 6)
    // Values outside the allowed set are not taken from a daemon either.
    poll(h, { rev: 4, recognition: 'cloud', pause: 2.5, quiet_limit: 61, cue: 'loud', source: 'mars' })
    assert.equal(prefs[RECOG], 'device')
    assert.equal(prefs[PAUSE], 6)
    assert.equal(prefs[LIMIT], 0)
    assert.equal(prefs[CUE], false)
    assert.equal(prefs[SOURCE], 'hosted')
    assert.equal(writes(calls).length, 0)
    // The gear shows what is in force.
    vm.call('act', 'voice.settings')
    const lit = (id) => new RegExp('"id":"' + id.replace(/\./g, '\\.') + '"[^}]*"style":"prominent"|"style":"prominent"[^}]*"id":"' + id.replace(/\./g, '\\.') + '"').test(JSON.stringify(vm.call('sheet')))
    assert.equal(lit('voice.recognise.device'), true, 'the gear shows the setting in force')
    assert.equal(lit('voice.recognise.network'), false)
    assert.equal(lit('voice.cue.off'), true)
    assert.equal(lit('voice.pause.6'), true)
    // With the gear open, a value that arrives shows at once, and says nothing of who set it.
    poll(h, { rev: 5, recognition: 'network', cue: 'on' })
    assert.equal(lit('voice.recognise.network'), true)
    assert.equal(lit('voice.cue.on'), true)
    assert.doesNotMatch(JSON.stringify(vm.call('sheet')), /\bMac\b|changed by|set by|remote/i)
  }

  // A change in the gear is written back, one setting at a time, each answered with the settings as the daemon holds them.
  {
    const h = await pad(['speech', 'speech_on_device', 'speech_network', 'speak'])
    const { vm, calls, answer, sheet, prefs } = h
    vm.call('open')
    const held = { rev: 1, recognition: 'device', pause: 3, quiet_limit: 0, cue: 'on' }
    answer(0, true, voicePage({ ...held }), 200)
    sheet()
    vm.call('act', 'voice.settings')
    // The daemon takes a write and answers with what it holds.
    const take = (w) => { held[w[2].setting] = w[2].value; held.rev++; vm.invoke(w[3], true, { voice: { ...held } }, 200) }
    for (const [id, setting, value] of [
      ['voice.recognise.network', 'recognition', 'network'], ['voice.recognise.device', 'recognition', 'device'],
      ['voice.pause.4', 'pause', 4], ['voice.pause.0', 'pause', 0], ['voice.quiet_limit.600', 'quiet_limit', 600],
      ['voice.cue.off', 'cue', 'off'], ['voice.source.device', 'source', 'device'],
    ]) {
      const n = writes(calls).length
      vm.call('act', id)
      const w = writes(calls)
      assert.equal(w.length, n + 1, id + ' is written back')
      assert.deepEqual(timedChoice(w.at(-1)[2]), { setting, value }, id)
      take(w.at(-1))
    }
    assert.equal(prefs[RECOG], 'device')
    assert.equal(prefs[PAUSE], 0)
    assert.equal(prefs[LIMIT], 600)
    assert.equal(prefs[CUE], false)
    const sent = writes(calls).length

    // A poll that was already on its way, from before a change, does not undo it while its write is in flight.
    vm.call('act', 'voice.cue.on')
    h.fire(1)
    answer(lastRead(calls), true, voicePage({ ...held }), 200) // still cue: off, an older revision of the same
    assert.equal(prefs[CUE], true)
    take(writes(calls).at(-1))
    assert.equal(prefs[CUE], true)
    // Two taps on one setting before the daemon answers: one write at a time, the last tap stands.
    vm.call('act', 'voice.pause.6')
    vm.call('act', 'voice.pause.4')
    assert.equal(writes(calls).length, sent + 2, 'one write of a setting in flight at a time')
    take(writes(calls).at(-1))
    assert.equal(writes(calls).length, sent + 3)
    assert.deepEqual(timedChoice(writes(calls).at(-1)[2]), { setting: 'pause', value: 4 })
    take(writes(calls).at(-1))
    assert.equal(prefs[PAUSE], 4)

    // The latest change wins, made on either side.
    poll(h, { rev: 50, recognition: 'network', pause: 6, quiet_limit: 120, cue: 'off', source: 'hosted' })
    assert.equal(prefs[RECOG], 'network')
    assert.equal(prefs[PAUSE], 6)
    assert.equal(prefs[LIMIT], 120)
    assert.equal(prefs[CUE], false)
    assert.equal(writes(calls).length, sent + 3, 'what the daemon sent is not sent back')
  }

  // A write that fails is kept and sent again; meanwhile the daemon's older value does not undo the owner's change.
  {
    const h = await pad(['speech', 'speech_on_device', 'speak'])
    const { vm, calls, answer, sheet, prefs } = h
    vm.call('open')
    answer(0, true, voicePage({ rev: 1, cue: 'on' }), 200)
    sheet()
    vm.call('act', 'voice.settings')
    vm.call('act', 'voice.cue.off')
    vm.invoke(writes(calls).at(-1)[3], false, 'no route', 0)
    poll(h, { rev: 1, cue: 'on' })
    assert.equal(prefs[CUE], false, 'the owner\'s change stands while it is not yet written')
    assert.equal(writes(calls).length, 2, 'and is sent again with the next read')
    assert.deepEqual(timedChoice(writes(calls).at(-1)[2]), { setting: 'cue', value: 'off' })
    // Failing again, it is still to be written: the thread is read within the second (fire checks
    // that from the requests), and it goes again with that read, not at the 30 s backstop.
    vm.invoke(writes(calls).at(-1)[3], false, 'no route', 0)
    poll(h, { rev: 1, cue: 'on' })
    assert.equal(writes(calls).length, 3, 'sent again with the read a second later')
    vm.invoke(writes(calls).at(-1)[3], true, { voice: { rev: 2, cue: 'off' } }, 200)
    poll(h, { rev: 2, cue: 'off' })
    assert.equal(prefs[CUE], false)
    assert.equal(writes(calls).length, 3, 'once written it is not sent again')
    // A daemon that refuses the value (older than this module) drops it rather than asking for ever.
    vm.call('act', 'voice.cue.on')
    vm.invoke(writes(calls).at(-1)[3], false, 'bad', 400)
    poll(h, { rev: 2, cue: 'off' })
    assert.equal(writes(calls).length, 4)
    assert.equal(prefs[CUE], false, 'the daemon\'s value is the one in force again')
  }

  // What a pad chose before the daemon kept it is passed on once, and never over a value already held.
  {
    const h = await pad(['speech', 'speech_on_device', 'speech_network', 'speak'])
    const { vm, calls, answer, prefs } = h
    prefs[NETWORK] = true // the Fold, set from the Mac before the daemon held it
    prefs[PAUSE] = 4
    prefs[CUE] = false
    vm.call('open')
    answer(0, true, voicePage({ rev: 1, pause: 6 }), 200)
    const w = writes(calls).map((r) => r[2])
    assert.deepEqual(w.find((b) => b.setting === 'recognition'), { setting: 'recognition', value: 'network', adopt: true })
    assert.deepEqual(w.find((b) => b.setting === 'cue'), { setting: 'cue', value: 'off', adopt: true })
    assert.equal(w.some((b) => b.setting === 'pause'), false, 'a value the daemon holds is not overridden')
    assert.equal(prefs[PAUSE], 6, 'it is applied instead')
    assert.equal(w.some((b) => b.setting === 'quiet_limit' || b.setting === 'source'), false, 'nothing chosen, nothing passed on')
    assert.equal(prefs[NETWORK], true, 'the pad keeps recognising with Google meanwhile')
    assert.equal(prefs[RECOG], 'network', 'the older boolean is carried into the three-way choice')
    // Not again with the next read.
    const n = writes(calls).length
    poll(h, { rev: 1, pause: 6 })
    assert.equal(writes(calls).length, n)
  }

  // A daemon from before it kept them sends nothing: the pad goes on as it was and writes nothing back.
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
    assert.equal(writes(calls).length, 0)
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
  const status = (h) => h.calls.request.findIndex((r) => r[0] === 'GET' && r[1] === '/v1/recognition/status')
  const open = async (state) => {
    const h = await pad(caps)
    h.vm.call('open')
    h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
    h.sheet()
    assert.notEqual(status(h), -1, 'the daemon is asked whether it has hosted recognition')
    h.answer(status(h), ...state)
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
    assert.match(h.sheet(), /listening was interrupted/)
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
    assert.notEqual(status(h), -1)
    h.vm.call('on_module_failure', { handler: 'on_action', rejected: false })
    h.answer(status(h), true, { available: true }, 200)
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
    assert.match(h.sheet(), /Listening · Soniox: today's allowance of hosted recognition is used up\. Using this device\./)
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
    const w = calls.request.filter((r) => r[0] === 'POST' && r[1] === '/v1/voice/settings')
    assert.deepEqual(timedChoice(w.at(-1)[2]), { setting: 'recognition', value: 'hosted' })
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
    assert.match(h.sheet(), /Listening · Soniox: today's allowance of hosted recognition is used up\. Using this device\./)
    assert.equal(h.vm.call('listening'), true)
    // A minute later it is tried again.
    h.vm.call('act', 'voice.talk')
    h.vm.call('speech', { text: '', final: true })
    h.clock.t += 61
    h.vm.call('act', 'voice.talk')
    assert.equal(h.calls.listen.at(-1)[0].hosted, true)
  }

  // Until the daemon has answered whether it has hosted recognition, nothing is streamed to it on a
  // guess: the listen is the device's own, and only a later one (after "available") is hosted.
  {
    const h = await pad(caps)
    h.prefs[REC] = 'hosted'
    h.prefs[FALLBACK] = 'device'
    h.vm.call('open')
    h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
    h.sheet()
    assert.notEqual(status(h), -1, 'the daemon was asked')
    h.vm.call('act', 'voice.talk')
    const early = h.calls.listen.at(-1)[0]
    assert.equal(early.hosted, undefined, 'hosted was started before the daemon said it is available')
    assert.equal(early.require_on_device, true)
    assert.equal(early.network, undefined)
    h.vm.call('act', 'voice.talk') // ends that listen
    h.vm.call('speech', { text: '', final: true })
    h.answer(status(h), true, { available: true, name: 'Soniox' }, 200)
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

  // Any failure of a hosted listen (whatever code the host gave it: a microphone that could not be opened,
  // a host's own word) falls back to the device's recogniser: never a second hosted attempt, never the
  // network's.
  for (const error of ['hosted: the microphone could not be opened', 'hosted: the microphone stopped working', 'unavailable', 'audio_failed']) {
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
    const lastStatus = (h) => h.calls.request.findLastIndex((r) => r[0] === 'GET' && r[1] === '/v1/recognition/status')
    const lastRead = (h) => h.calls.request.findLastIndex((r) => r[0] === 'GET' && r[1].startsWith('/v1/thread'))
    const devices = (h) => h.calls.listen.filter((l) => l[0].hosted !== true).length

    // The allowance is spent before the tap: no listen at all, by tap or by hands-free; the microphone
    // is the voice-off one and the line says when it is back (the daemon's back_at, in local time).
    {
      const back = 100 + 3 * 3600
      const h = await open([true, { available: false, reason: ALLOWANCE, back_at: back }, 200])
      h.prefs[REC] = 'hosted'
      const sheet = h.sheet()
      assert.match(sheet, /"id":"voice\.off"/)
      assert.doesNotMatch(sheet, /"id":"voice\.talk"/)
      assert.match(sheet, /Voice off: today's allowance is used up \(back at \d\d:\d\d\)/)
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

    // Other reasons say themselves: no key; the Mac's status cannot be reached at all.
    {
      const h = await open([true, { available: false, reason: 'hosted recognition has no key on the Mac' }, 200])
      h.prefs[REC] = 'hosted'
      assert.match(h.sheet(), /Voice off: hosted recognition has no key on the Mac/)
      h.vm.call('act', 'voice.talk')
      assert.equal(h.calls.listen.length, 0)
    }
    {
      const h = await open([false, 'unreachable', 0])
      h.prefs[REC] = 'hosted'
      assert.match(h.sheet(), /No reply from the Mac. Dictation is off\./)
      h.vm.call('act', 'voice.talk')
      assert.equal(h.calls.listen.length, 0)
      // It comes back by itself: the next refresh (with the thread's read) finds it available.
      h.clock.t += 31
      h.fire(1)
      h.answer(lastRead(h), true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
      h.answer(lastStatus(h), true, { available: true, name: 'Soniox' }, 200)
      const sheet = h.sheet()
      assert.match(sheet, /"id":"voice\.talk"/)
      assert.doesNotMatch(sheet, /Voice off/)
      h.vm.call('act', 'voice.talk')
      assert.equal(h.calls.listen.at(-1)[0].hosted, true)
    }

    // A hosted listen fails partway: the device's recogniser does not take over. The turn ends unsent,
    // with what was heard left in the draft; voice is off for the minute, and on again after it.
    for (const error of [UNREACHED.replace('could not be reached', 'is busy'), `hosted: ${ALLOWANCE}`, 'hosted: the microphone could not be opened', 'audio_failed']) {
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
      assert.match(sheet, /Voice off: can't reach recognition/, error)
      h.vm.call('act', 'voice.talk')
      assert.equal(h.calls.listen.length, n, `${error}: a tap listened while voice is off`)
      h.clock.t += 61
      assert.match(h.sheet(), /"id":"voice\.talk"/, `${error}: voice did not come back`)
      h.vm.call('act', 'voice.talk')
      assert.equal(h.calls.listen.at(-1)[0].hosted, true, error)
      assert.equal(devices(h), 0, `${error}: the device's recogniser listened`)
    }

    // The link drops and the redial waits; meanwhile the daemon says the allowance is spent. The redial
    // does not become the device's listen.
    {
      const h = await open([true, { available: true, name: 'Soniox' }, 200])
      h.prefs[REC] = 'hosted'
      h.vm.call('act', 'voice.talk')
      h.vm.call('speech', { text: 'so far', final: false, engine: 'hosted' })
      h.vm.call('speech', { error: UNREACHED })
      h.vm.call('act', 'voice.settings') // asks the daemon again
      h.answer(lastStatus(h), true, { available: false, reason: ALLOWANCE, back_at: 100 + 3600 }, 200)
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
      h.answer(lastStatus(h), true, { available: false, reason: ALLOWANCE, back_at: 100 + 3600 }, 200)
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
      const pending = lastStatus(h)
      h.vm.call('lifecycle', phase)
      h.vm.call('lifecycle', 'active')
      h.answer(pending, true, { available: true, name: 'Soniox' }, 200)
      assert.equal(h.calls.listen.length, 0, 'late recognition status opened the microphone after ' + phase)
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

    // Before the daemon has answered: a tap waits for it, and then listens hosted, or not at all.
    for (const [res, hosted] of [[{ available: true, name: 'Soniox' }, true], [{ available: false, reason: ALLOWANCE, back_at: 3700 }, false]]) {
      const h = await pad(caps)
      h.prefs[REC] = 'hosted'
      h.vm.call('open')
      h.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
      h.sheet()
      h.vm.call('act', 'voice.talk')
      assert.equal(h.calls.listen.length, 0, 'listened on a guess')
      h.answer(status(h), true, res, 200)
      if (hosted) {
        assert.equal(h.calls.listen.length, 1)
        assert.equal(h.calls.listen[0][0].hosted, true)
      } else {
        assert.equal(h.calls.listen.length, 0)
        assert.match(h.sheet(), /Voice off/)
      }
    }

    // The setting is the daemon's, like the others: written when chosen here, taken from the Mac.
    {
      const h = await open([true, { available: false, reason: ALLOWANCE, back_at: 3700 }, 200])
      h.prefs[REC] = 'hosted'
      h.fire(1)
      h.answer(lastRead(h), true, { ...page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), voice: { rev: 1, recognition: 'hosted' } }, 200)
      h.vm.call('act', 'voice.settings')
      h.vm.call('act', 'voice.fallback.device')
      const w = h.calls.request.filter((r) => r[0] === 'POST' && r[1] === '/v1/voice/settings')
      assert.deepEqual(timedChoice(w.at(-1)[2]), { setting: 'fallback', value: 'device' })
      h.answer(h.calls.request.indexOf(w.at(-1)), true, { voice: { rev: 2, recognition: 'hosted', fallback: 'device' } }, 200)
      h.fire(1)
      h.answer(lastRead(h), true, { ...page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), voice: { rev: 3, recognition: 'hosted', fallback: 'off' } }, 200)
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
      h.answer(status(h), true, { available: false, reason: ALLOWANCE, back_at: 3700 }, 200)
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
    assert.equal(status(h), -1)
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
  // words heard so far are kept, unsent, and the owner is told.
  vm.call('act', 'voice.talk')
  vm.call('speech', { text: 'deploy to the Fold', final: false })
  vm.call('act', 'voice.talk')
  vm.call('speech', { error: 'hosted: the last words did not arrive' })
  assert.equal(sends().length, nsent, '5: a lost final sent partial words')
  assert.equal(vm.call('state').draft, 'deploy to the Fold')
  assert.match(h.sheet(), /last words did not arrive/)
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
  assert.deepEqual(calls.words.at(-1).slice(0, 3), ['POST', '/v1/speech/words', { thread: 'thread-jevons', message: 'i3' }], 'the reply is named, never sent as text')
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
  const statusAt = h.calls.request.findIndex((r) => r[1] === '/v1/recognition/status')
  h.answer(statusAt, true, { available: true }, 200)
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
  h.answer(h.calls.request.findIndex((r) => r[1] === '/v1/recognition/status'), true, { available: true }, 200)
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

// 🎯T1473: a dropped recognition link leaves the draft editable and unsent, and
// says the connection dropped. A later confirmed final is another segment:
// it does not send the earlier audio. A hot reload keeps the warning without pretending to restart
// the app. A turn that never dropped still sends.
{
  const LINK = 'Dictation lost its connection. Some words may be missing. Check the draft, then tap Send.'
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
  h.answer(h.calls.request.findIndex((r) => r[1] === '/v1/recognition/status'), true, { available: true, name: 'Soniox' }, 200)
  for (const at of h.calls.after.keys()) if (h.calls.after[at] && h.calls.after[at][0] === 0) { const t = h.calls.after[at]; h.calls.after[at] = null; h.vm.invoke(t[1]) }

  const quiet = () => { for (let i = 0; i < 12; i++) h.fire(0.25) }
  const finish = (text, confirmed) => {
    quiet()
    h.vm.call('speech', { text, final: true, confirmed, engine: 'hosted' })
  }

  // The link drops after a partial. The turn ends with those words still
  // unconfirmed: the draft stays, nothing is sent, and the status line names
  // the connection. It does not say the owner was interrupted.
  h.vm.call('act', 'voice.talk')
  h.vm.call('speech', { text: 'On the focus topic', final: false, engine: 'hosted' })
  const before = sends().length
  h.vm.call('speech', { error: UNREACHED })
  h.fire(0.5)
  finish('', true)
  assert.equal(sends().length, before, 'a dropped link sent the partial')
  assert.equal(h.vm.call('state').draft, 'On the focus topic')
  assert.equal(h.vm.call('listening'), false)
  const status = node('voiceStatus')
  assert.equal(status.text, LINK)
  assert.equal(status.max_width, 'infinity', 'the explanation wraps instead of being cut')
  assert.equal(status.line_limit, undefined)
  assert.equal(node('voice.quiet').content.text, LINK)
  assert.equal(node('chat.send').label, 'Send')
  assert.notEqual(node('chat.send').id, node('voice.quiet').id)
  assert.doesNotMatch(h.sheet(), /listening was interrupted|Recovered after the app restarted|last words did not arrive/)

  // Keep the warning through a bundle swap, without replaying it on a cold start.
  const row = h.rows("SELECT text, voice FROM thread_draft WHERE thread_id = 'thread-jevons'")[0]
  assert.equal(row.text, 'On the focus topic')
  assert.equal(row.voice, 0, 'the warning was stored as a dictation to recover')
  h.vm.call('restore', h.vm.call('save'))
  assert.equal(h.vm.call('state').draft, 'On the focus topic')
  assert.ok(h.sheet().includes(LINK))
  const again = await pad(caps, prefs, { device: h.device })
  again.vm.call('open')
  again.answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  again.sheet()
  assert.equal(again.vm.call('state').draft, 'On the focus topic', 'the draft comes back after a restart')
  assert.doesNotMatch(again.sheet(), /lost its connection|listening was interrupted|Recovered after the app restarted/)
  again.vm.close()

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
  assert.equal(node('voiceStatus').text, LINK)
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
  const { vm, calls, answer, fire, sheet, hear, tapSend, clock } = await pad(['speech', 'speak', 'audio_play', 'speech_direct'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  answer(calls.request.findIndex((r) => r[1] === '/v1/speech/status'), true, { available: true, name: 'Google Charon' }, 200)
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
  const { vm, calls, answer, fire, sheet, hear, tapSend } = await pad(['speech', 'speak', 'audio_play', 'speech_direct'])
  vm.call('open')
  answer(0, true, page(false, 1, [{ id: 'i1', position: 1, from: 'agent', text: 'Earlier.' }]), 200)
  sheet()
  answer(calls.request.findIndex((r) => r[1] === '/v1/speech/status'), true, { available: true, name: 'Google Charon' }, 200)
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

  let id = reply('All is well.')
  assert.deepEqual(calls.play_audio.at(-1)[0], { speech: { thread: 'thread-jevons', message: id } }, 'the host is asked for the reply by name')
  assert.equal(relayed(), 0, 'the relay is not asked')
  assert.match(sheet(), /Speaking/)
  vm.invoke(calls.play_audio.at(-1)[1], { finished: true })
  assert.doesNotMatch(sheet(), /Speaking/)

  // The host could not make the link: the relay speaks the reply, and the owner is told why.
  id = reply('Still well.')
  vm.invoke(calls.play_audio.at(-1)[1], { error: 'direct: the Mac could not be reached for the voice link' })
  assert.equal(relayed(), 1)
  assert.deepEqual(calls.request.at(-1).slice(0, 3), ['POST', '/v1/speech', { thread: 'thread-jevons', message: id }])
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
}
{
  const REC = 'jevonsVoiceRecognition', FALLBACK = 'jevonsVoiceFallback'
  const h = await pad(['speech', 'speech_on_device', 'speech_hosted', 'speak', 'speech_direct'], { [REC]: 'hosted', [FALLBACK]: 'off' })
  h.vm.call('open')
  h.answer(0, true, page(false, 1, []), 200)
  h.sheet()
  h.answer(h.calls.request.findIndex((r) => r[1] === '/v1/recognition/status'), true, { available: true, name: 'Soniox' }, 200)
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
  h.answer(h.calls.request.findIndex((r) => r[1] === '/v1/recognition/status'), true, {
    available: true, name: 'Soniox', terms: ['Tamsin', 'Squz'],
    replacements: [
      { heard: ['Tamzin', 'Tamzen'], written: 'Tamsin' },
      { heard: ['Squooz'], written: 'Squz' },
      { heard: ['County Code'], written: 'Canticode' },
      { heard: ['work tree'], written: 'worktree' },
      { heard: ['work trees'], written: 'worktrees', vocabulary: false },
      { heard: ['Whisper Flow', 'Whisperflow'], written: 'Wispr Flow' },
    ],
  }, 200)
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
    assert.deepEqual(rows(), [[0, 0], [1, 1], [0, 1], [0, 0], [1, 0]])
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
