// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// The scripted host and daemon around the pad's voice modules (voice_test.mjs,
// voice_rules_test.mjs): one pad's Luau VM, its device database in memory, the
// thread as the service's rows, and every host call it makes, recorded.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'
import { deviceFacts, threadRows } from './replica.mjs'
import { follower } from './wallclock.mjs'
const follow = follower()

export const source = (name) => readFileSync(new URL(`../../padmod/bundle/${name}.luau`, import.meta.url), 'utf8')
// The production declarations are the source for a capable device. The
// other test callers can still supply a deliberately limited host.
export function deviceVoiceCaps(platform) {
  const declarations = platform === 'android'
    ? readFileSync(new URL('../../../android/app/src/main/java/com/canticode/jevons/PadSession.java', import.meta.url), 'utf8')
      .split('static Map<String, Object> capabilities(Context context)')[1].split('return c;')[0]
    : readFileSync(new URL('../../../ios/Jevons/Device/Capabilities.swift', import.meta.url), 'utf8')
      .split('var can: [String: Bool] = [')[1].split('for name in HostSurface.capabilities')[0]
  const fields = platform === 'android' ? /c\.put\("([a-z_]+)", true\)/g : /^\s*"([a-z_]+)":/gm
  return Array.from(declarations.matchAll(fields), ([, name]) => name)
    .filter(name => /^(speech(_.*)?|speak|audio_play|background_audio|playback_started|mic_stream)$/.test(name))
}
export const modules = (caps, withSystem) => ({
  exchange: "return { request = host.request }",
  compose: source('compose'),
  facts: source('facts'),
  viewstate: source('viewstate'),
  onscreen: source('onscreen'),
  park: source('park'),
  chat: source('chat'),
  reactions: source('reactions'),
  theme: source('theme'),
  chat_events: source('chat_events'),
  ears: source('ears'),
  liveloc: source('liveloc'),
  phrase: source('phrase'),
  owner: source('owner'),
  acknowledge: source('acknowledge'),
  nearhome: source('nearhome'),
  nearing: source('nearing'),
  crop: source('crop'),
  car: source('car'),
  nowplaying: source('nowplaying'),
  system: withSystem ? source('system') : 'return {}',
  clock: source('clock'),
  turn: source('turn'),
  doubts: source('doubts'),
  shown: source('shown'),
  json: source('json'),
  transcript: source('transcript'),
  voice: source('voice'),
  owner_call: source('owner_call'),
  soundturn: source('soundturn'),
  sounds: source('sounds'),
  picture: source('picture'),
  overlay: source('overlay'),
  decide: source('decide'),
  markdown: source('markdown'),
  replyimages: source('replyimages'), topicart: source('topicart'),
  links: source('links'), linkmenu: source('linkmenu'), deeplink: source('deeplink'), intoview: source('intoview'), highlight: source('highlight'),
  // The pinned topics have their own test (topics_test.mjs).
  // Its refresh gives the chat one topic whose title is not boring, so the hints can be seen to leave it out.
  topics: 'local T = {} function T.refresh(c) c.topics = c.topics or { list = { { id = "k", title = "Rotate key a8Kd92LmQx71ZpT4" } } } end function T.strip() return {} end function T.attach() end function T.step() end function T.export() return {} end function T.import() end function T.selected() return nil end function T.sent() end function T.caption() return { type = "text", text = "" } end function T.action() return false end return T',
  state: `local S = { chat = nil, read_only = false }
function S.show_toast(message) S.toast = message; S.toasts = (S.toasts or 0) + 1 end
local caps = { ${caps.map((c) => `${c} = true`).join(', ')} }
function S.can(name) return caps[name] == true end
-- As state.luau: away once the link has been down MAC_AWAY_AFTER seconds (no
-- time known: away at once, as app.disconnected leaves it).
S.MAC_AWAY_AFTER = 20
function S.mac_away()
  if not S.mac_unreachable then return false end
  return S.mac_down_at == nil or host.now() - S.mac_down_at >= S.MAC_AWAY_AFTER
end
-- As state.luau: the Mac takes dictation while its row says so, until a tap.
function S.mac_dictating() return S.mac_mic_taken == true and S.mac_override ~= true and not S.mac_away() end
function S.mic_held() return S.mic_elsewhere == true or S.mac_dictating() end
function S.speaking_elsewhere()
  if S.mic_elsewhere == true then return true end
  return (S.replies_held == true or S.mac_mic_taken == true) and not S.mac_away()
end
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
-- Car mode's own hold on the screen, beside the voice's (system.luau holders).
function app.carScreen() return require("car").screen() end
function app.enterCar()
    local car = require("car")
    car.start()
    return car.set(true)
end
function app.carAwake(on) return require("system").keep_awake(on) end
do
    local ok, system = pcall(require, "system")
    if ok and type(system.init) == "function" then
        system.init({ platform = "android", application_id = "com.canticode.jevons", capabilities = { wake_lock = true } })
    end
end
function app.open() chat.open() end
-- Exercise the section alongside the chat in this module harness. The app
-- suite drives the real sheet, its navigation and its two entry points.
local settings, picking = false, false
function app.act(id, v)
    if id == "voice.settings" then
        settings, picking = not settings, false
        S.settings = if settings then { section = "voice.settings" } else nil
        if settings then voice.refresh_settings() end
        return true
    elseif id == "voice.voices" or id == "voice.voices.back" then
        picking = id == "voice.voices"
    end
    return chat.action(id, v)
end
function app.state() return S.chat end
-- A picture the owner attached by hand, as it stands once the daemon has it.
function app.stage(handle) require("turn").dispatch({ type = "stage", handle = handle }) end
function app.sheet() return { sheet = chat.sheet(), speaker = voice.speaker(true), section = if settings then voice.settings_view(picking) else nil } end
function app.on_audio_session(event) voice.on_audio_session(event) end
function app.car(on, connected) S.in_car, S.car_connected = on, connected voice.car_changed() end
function app.disconnected() S.mac_unreachable, S.mac_down_at = true, nil end
-- The service restarting: the link went just now (jevons.luau stamps it).
function app.restarting() S.mac_unreachable, S.mac_down_at = true, host.now() end
function app.reconnected() S.mac_unreachable, S.mac_down_at = false, nil voice.reconnected() end
function app.imminent() voice.on_system({name="com.canticode.jevons.ACTION_UPDATE_IMMINENT"}) end
function app.speech(ev) voice.on_speech(ev) end
-- What the device listens for is told to the host again (ears.luau).
function app.listen_for() require("ears").sync() end
function app.corrected(text) return voice.corrected(text) end
function app.key(ev) voice.on_hardware_key(ev) end
function app.spoken(text) return voice.spoken_form(text) end
function app.spoken_parts(text) return voice.spoken_parts(text) end
function app.marked() local n = 0 for _, m in S.chat.messages do if voice.spoken(m) then n += 1 end end return n end
function app.lifecycle(l) S.lifecycle = l voice.on_lifecycle(l) chat.on_lifecycle(l) end
function app.abandon() voice.abandon(S.chat) end
function app.rebind(id) S.chat.thread_id = id end
function app.listening() return voice.listening() end
function app.busy() return voice.busy() or chat.busy() end
function app.toast() return S.toast end
function app.rehearse(on) require('turn').rehearse(on) end
function app.rehearsing() return require('turn').rehearsing() end
function app.toasts() return S.toasts or 0 end
function app.fresh_module() require("doubts").reset() end
function app.doubted(text, doubts) return require("doubts").doubted(text, doubts) end
function app.level(ev) voice.on_level(ev) end
function app.mic(ev) voice.on_mic(ev) end
function app.playback(ev) voice.on_playback(ev) end
function app.runs(active, by_id) S.chat.active_run = active for _, m in S.chat.messages do if by_id and by_id[m.id] then m.run = by_id[m.id] end end end
function app.landed() chat.on_chat() voice.on_chat() end
-- Whether something is under way, judged from the chat's and the voice's own state, not by
-- chat.in_motion (which is what this checks): a reply being written or a send on its way, a
-- turn, a reply being said, or hands-free waiting to listen again.
function app.motion()
	local c = S.chat
	if c == nil or (S.lifecycle ~= nil and S.lifecycle ~= "active") then return false end
	if c.running then return true end
	for _, m in c.messages do if m.live or m.pending then return true end end
	return voice.busy() or (type(c.voice) == "table" and c.voice.sticky == true)
end
function app.readTimer() return S.chat and S.chat.timer end
function app.due() local at = require("clock").next_due() return if at then at - require("clock").uptime() else nil end
function app.alert() require('soundturn').alert('t', require('sounds').resolve('three'), true) end
function app.cap(n) S.voice_backlog_cap = n end
function app.yield() return voice.yield("another app took the sound") end
function app.phase() return voice.phase() end
function app.skip() return voice.skip() end
function app.replay() return voice.replay() end
function app.glance() return voice.glance(S.chat) end
function app.nowplaying() require("nowplaying").update() end
-- The barge-in rule alone, run over one reply's levels (in thousandths, ten a second): what it said
-- of each report ("loud", "barge" or false), up to the report that is the owner.
function app.barge_replay(levels)
	local w = voice.barge_watch.new()
	local said = {}
	for i, thousandths in levels do
		local heard = voice.barge_watch.step(w, thousandths / 1000, (i - 1) * 0.1)
		table.insert(said, heard or false)
		if heard == "barge" then break end
	end
	return { said = said, floor = w.floor, limit = voice.barge_watch.limit(w) }
end
function app.restore(s) S.chat = nil chat.restore(s) end
function app.save() return chat.save() end
-- The answered call (owner_call.luau), as jevons.luau drives it: on an Android pad in front.
function app.on_android() S.platform, S.lifecycle = "android", "active" end
-- The app requires this as it starts (jevons.luau), before it restores a chat.
function app.load_calls() require("owner_call") end
function app.call_sync() require("owner_call").sync() end
function app.call_event(ev) require("owner_call").event(ev) end
function app.call_action(id) return require("owner_call").action(id) end
function app.call_screen() return require("owner_call").screen() end
function app.call_sections() return require("owner_call").sections() end
function app.call_settings(open) if open ~= nil then S.settings = if open then { section = "settings.calls" } else nil end return S.settings ~= nil end
function app.open_link(address, by) return require("deeplink").open(address, by or "link") end
return app`,
})

export const HOSTS = ['background_audio', 'tone', 'pad_state', 'request', 'after', 'cancel', 'listen', 'stop_listening', 'speak', 'stop_speaking', 'event', 'pref', 'set_pref', 'haptic', 'play_audio', 'stop_audio', 'voices', 'now', 'capture_keys', 'adjust_volume', 'field', 'request_id', 'invalidate', 'prepare_listen', 'mic', 'media_session', 'audio_gain']
export const SYSTEM_HOSTS = ['system_ui', 'wake_lock']

// The device database (facts.luau) is in memory, as h.device; opts.device shares another pad's. A message the
// owner sends is a row of it, seen among the requests as ['ROW', 'owner_message', {text, key, thread, spoken}]:
// answering it is the service writing where it landed.
// What the service says for a reply: the same words as the pad's spoken form (voice.Speech).
export const COMMANDS_ON_SCREEN = 'The commands are on the screen.'
export const daemonSays = (vm, text) => vm.call('spoken', text)

const servedTo = new WeakMap()
export async function pad(caps, prefs = {}, opts = {}) {
  const facts = deviceFacts((message, settle) => calls.request.push(['ROW', 'owner_message', message, settle]), opts.device?.prepare ? opts.device : undefined)
  const device = facts.db, rows = facts.query
  const calls = { background_audio: [], tone: [], pad_state: [], request: [], words: [], after: [], listen: [], stop_listening: [], speak: [], stop_speaking: [], event: [], haptic: [], play_audio: [], stop_audio: [], voices: [], capture_keys: [], adjust_volume: [], field: [], invalidate: [], prepare_listen: [], mic: [], system_ui: [], wake_lock: [], media_session: [], audio_gain: [] }
  const clock = { t: 100, ids: 0 }
  // hooks.stop runs inside host.stop_listening: a host that answers the stop before it returns.
  const hooks = {}
  const pendingWords = []
  const daemonWords = { text: undefined }
  // The agent replies the pad has been served, by thread and id, so the daemon can answer for them. The
  // daemon outlives the pad: one started again on the same device is answered for them too.
  const served = servedTo.get(device) ?? new Map()
  servedTo.set(device, served)
  const replyKey = (thread, id) => JSON.stringify([thread, id])
  const remember = (v) => {
    if (v && typeof v === 'object' && Array.isArray(v.messages)) {
      for (const m of v.messages) if (m && m.from === 'agent' && typeof m.id === 'string') served.set(replyKey(v.thread_id, m.id), String(m.text ?? ''))
    }
  }
  const host = (name, args) => {
    if (name === 'owner_call') return opts.call(...args)
    if (name === 'pad_state') { calls.pad_state.push(args); return true }
    if (name === 'now') return follow(clock.t)
    // opts.screen: host.screen(), for a host that says whether its keyboard is up.
    if (name === 'screen') return opts.screen()
    if (name === 'request_id') return 'dictation-' + (++clock.ids)
    // The spoken form of a reply (🎯T160) is wished for in a speech_wish row before the device
    // speaks it, kept among calls.words as {thread, message}. The service answers in the chat
    // replica's speech_outcome after each call into the VM (never inside one): by default with
    // the reply's spoken form, as the service does; daemonWords.text(body) -> string answers with
    // other words, daemonWords.status refuses it, and daemonWords.text = null makes it not answer.
    if (name === 'device_exec' && /INTO speech_wish/.test(args[0])) {
      const [message, thread, at] = args[1]
      const wish = { thread, message, at }
      calls.words.push(['WISH', 'speech_wish', { thread, message }, at])
      pendingWords.push(wish)
      return facts.host.device_exec(...args)
    }
    if (name === 'system_ui') { calls.system_ui.push(args[0]); return { keep_awake: args[0].keep_awake } }
    if (name === 'wake_lock') { calls.wake_lock.push(args[0]); return args[0] === true }
    if (name === 'pref') return prefs[args[0]] ?? null
    if (name === 'set_pref') { prefs[args[0]] = args[1]; return null }
    // opts.phrases(spec): a host that listens for registered phrases (ears.luau).
    if (name === 'phrases' && opts.phrases) return opts.phrases(...args)
    if (name === 'device_schema' && hooks.schema) return hooks.schema(...args)
    // hooks.query(sql): a read of this device's facts that fails, when it throws.
    if (name === 'device_query' && hooks.query) hooks.query(args[0])
    if (name === 'chat_info') return { state: 'live', seq: 1 }
    // host.facts("audio"), when the test gives one: what is connected (opts.audio.outputs).
    if (name === 'facts') return args[0] === 'audio' ? opts.audio.now : null
    if (facts.host[name]) return facts.host[name](...args)
    // host.background_audio() asks what the host holds: the grant stays from a notice
    // given until a nil lets it go.
    if (name === 'background_audio' && args.length === 0) {
      const last = calls.background_audio.at(-1)
      return { held: !!(last && last[0]) && !opts.refuseBackground, interrupted: false }
    }
    if (name === 'after') (calls.afterAt ??= []).push(clock.t)
    calls[name]?.push(args)
    if (name === 'background_audio') return !!args[0] && !opts.refuseBackground
    if (name === 'stop_listening' && hooks.stop) hooks.stop()
    if (name === 'after') return calls.after.length
    if (name === 'cancel') { calls.after[args[0] - 1] = null; return null }
    if (name in calls) return null
    throw new Error('unexpected host.' + name)
  }
  const vm = await createVM({ hostNames: [...HOSTS, ...(opts.system ? SYSTEM_HOSTS : []), 'chat_info', ...facts.names, ...(opts.audio ? ['facts'] : []), ...(opts.screen ? ['screen'] : []), ...(opts.phrases ? ['phrases'] : []), ...(opts.call ? ['owner_call'] : [])], host, variant: 'wasm' })
  // opts.patch: {module: [[from, to], ...]}, a mutation of the shipped source (voice_rules_test.mjs
  // seeds this week's bugs so: each must be caught). Every from must be found exactly once.
  const mods = modules(caps, opts.system)
  for (const [name, edits] of Object.entries(opts.patch ?? {})) {
    for (const [from, to] of edits) {
      const n = mods[name].split(from).length - 1
      if (n !== 1) throw new Error(`mutation of ${name}: ${JSON.stringify(from.slice(0, 60))} is found ${n} times, not once`)
      mods[name] = mods[name].replace(from, () => to)
    }
  }
  vm.load(mods, 'main')
  const call = vm.call.bind(vm)
  for (const how of ['call', 'invoke']) {
    const raw = vm[how].bind(vm)
    vm[how] = (...a) => {
      a.forEach(remember)
      const landing = typeof a[0] === 'function'
      if (landing) a[0](...a.slice(1))
      const result = landing ? call('landed') : raw(...a)
      while (pendingWords.length) {
        const wish = pendingWords.shift()
        const words = daemonWords.text === undefined
          ? daemonSays(vm, served.get(replyKey(wish.thread, wish.message)) ?? '')
          : daemonWords.text && daemonWords.text({ thread: wish.thread, message: wish.message })
        const refused = words ? '' : daemonWords.status ? 'No spoken paragraph.' : null
        if (refused === null) continue
        facts.replica.db.prepare(`INSERT INTO speech_outcome (message, thread_id, asked_at, text, refused, at) VALUES (?, ?, ?, ?, ?, ?)
          ON CONFLICT(message) DO UPDATE SET thread_id = excluded.thread_id, asked_at = excluded.asked_at,
            text = excluded.text, refused = excluded.refused, at = excluded.at`)
          .run(wish.message, wish.thread, wish.at, words || '', refused, wish.at)
        call('landed')
      }
      return result
    }
  }
  // What the Mac can do for voice, as the service keeps it in the chat replica's capability rows
  // (internal/service/voicefacts.go): recognition, speech and voices, each written as the service
  // writes it, and the app told the replica changed.
  const capability = (name, value) => {
    facts.replica.db.prepare(`INSERT INTO capability (name, available, reason, back_at, value) VALUES (?, ?, ?, ?, ?)
      ON CONFLICT(name) DO UPDATE SET available = excluded.available, reason = excluded.reason, back_at = excluded.back_at, value = excluded.value`)
      .run(name, name === 'voices' || value.available === true ? 1 : 0, String(value.reason ?? ''), Number(value.back_at ?? 0), JSON.stringify(value))
    vm.call('landed')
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
  // hands-free must have the 1 s read (in_motion).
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
  return { vm, calls, answer, fire, sheet, hear, tapSend, clock, prefs: choices, hooks, daemonWords, device, rows, declare: facts.host.device_schema, capability, replica: facts.replica }
}
export const page = (running, next, messages) => ({ configured: true, thread_id: 'thread-jevons', title: 'Jevons', running, next, messages })
