// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// The owner's voice behaviours as properties, checked after every event of
// long seeded random runs (docs/design/voice-simplification.md, step 0): sends
// from this pad and from another, replies arriving and finishing, edits of the
// draft, hands-free toggled, restarts and hot swaps, the wake phrase and the
// owner's voice over a reply. One pad (voice_pad.mjs) against a scripted
// thread: the service's rows, written as each read is answered.
//
// The properties (the names the failures use):
//   newest      a reply is never begun once a message of the owner's is newer
//               than it (from any pad, as soon as this pad knows of it), and
//               one being said stops in the event that brings the newer message;
//               except a reply that finished after the owner began composing
//               that message (mid-compose, below), or that was owed and had
//               never begun to be said when they began (unheard, below)
//   once        no reply is said to its end twice, restarts included
//   queued      a reply being said is never cut off by the agent's: a newer reply, another of the
//               same run, a run ending. It waits its turn; only the owner hushes (2026-12-23)
//   owed        once things are quiet, every finished reply after the owner's
//               latest message that was asked for aloud has been said, in order
//   mid-compose a reply that lands while the owner is composing a message (typing
//               or dictating it) is still owed when they send it: said after the
//               send, in order, before any reply to the new message (the owner,
//               2026-12-17: queue replies up rather than drop them)
//   unheard     a reply owed aloud that had never begun to be said when the owner
//               began composing (held back by the open microphone, waiting behind
//               another) is not overtaken by that message either: nobody was there
//               to hear it, so it is said after the send (2026-12-24: a reply that
//               landed while a tapped microphone waited for the first word was
//               dropped at the send, with no word of it). Checked as mid-compose.
//   mic         in hands-free, with nothing held and no typed words in the draft,
//               once things are quiet, the microphone is open
//   held        an edit of the draft while hands-free listens shuts the microphone
//               at once and keeps it shut, saying one reason, until the owner acts
//               (a send, an empty draft, the toggle, the wake phrase)
//   hot-swap    a hot swap keeps hands-free and the draft
//   wake        the wake phrase turns hands-free on
//   sent        nothing is sent but what the owner sent, and once
//   screen      the screen is held while the owner's voice is up
//   status      no "paused" line while the microphone is open
//   mic-always  the microphone is open while a reply is said: the host holds it open through the
//               reply (host.mic; step 3). (Between a reply and the next listen, and after the
//               owner lets go of an edit, this pad's recogniser is the device's own and opens on
//               the next beat: mic checks that once things are quiet.)
//   barge       the owner's voice over a reply stops it within three reports of the
//               microphone's level, a third of a second (step 3)
// Expected failures, each turned green by a later step of the design (node:test
// todo, so they run and report without failing the gate):
//   mic-draft   as mic, with words the owner typed in the draft before hands-free took them (step 2)
//   held-speaking  an edit made while a reply is said holds as one made while listening (step 2)
//   restart     an app restart keeps hands-free and the draft (step 6)
//
// Then this week's bugs, seeded as mutations of the shipped source: each must
// be caught by a property within the same seeds. A mutation whose source text
// is not found fails, so a rewrite has to move its mutation with it.
//
// VOICE_RULES_SEEDS=n runs more seeds; VOICE_RULES_SEED=s runs that one alone,
// with its events printed.

import assert from 'node:assert/strict'
import test from 'node:test'
import { pad, page } from './voice_pad.mjs'

const CAPS = ['speech', 'speak', 'audio_play', 'background_audio', 'mic_stream']
const PREFS = { jevonsVoiceSource: 'device' }
const SEEDS = Number(process.env.VOICE_RULES_SEEDS ?? 24)
const EVENTS = 90
const QUIET_EVERY = 6

function random(seed) {
  let a = seed >>> 0
  return () => {
    a = (a + 0x6D2B79F5) >>> 0
    let t = a
    t = Math.imul(t ^ (t >>> 15), t | 1)
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61)
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296
  }
}

const WORDS = ['what about the build', 'and the other thing', 'read me the plan', 'is the release out', 'how is the Fold']
const REPLIES = ['Green across the board.', 'The second thing is done.', 'The plan has three parts.', 'It went out an hour ago.', 'The Fold is charging.', 'Nothing new since then.', 'I moved the meeting.', 'Two workers are running.']

// One run: a pad, the thread it reads, and what the owner did. check(name, ok, why) records a
// property's violation (the first per property is kept, with the events before it).
class Run {
  constructor(seed, patch, trace) {
    this.seed = seed
    this.rand = random(seed)
    this.patch = patch
    this.trace = trace
    this.events = []
    this.violations = new Map()
    this.thread = [{ id: 'a0', position: 1, from: 'agent', text: 'Earlier.', run: 'r0' }]
    this.running = false
    this.run = 'r0'
    this.runs = 0
    this.n = 0
    this.prefs = { ...PREFS }
    this.replies = new Map() // id -> {position, text, decided: {asked}, done: count}
    this.byWords = new Map() // spoken form -> reply id
    this.delivered = 0 // highest position the pad has read
    this.held = false // an edit made while hands-free listened: the microphone stays shut until the owner acts
    this.heldQuiet = false // an edit made in hands-free while the microphone was shut (a reply being said)
    this.typed = false // the draft holds words the owner typed
    this.expectRows = 0 // ROWs the event in progress may make
    this.rowTexts = []
    this.pendingRows = [] // sends the pad made that the thread does not have yet
    this.localSendAt = 0 // event number of this pad's newest send
    this.ambiguous = new Set() // replies whose being owed the model does not decide
    this.cancelledAt = 0 // hands-free turned off lets go of the ask of the owner's message then latest
    this.compose = null // {began}: the owner has words in the draft, since the event that put the first there
    this.composeOf = new Map() // the key of each message this pad sent -> the event its composition began at
  }

  // The owner has words in the draft or has not: composition begins when it goes from empty to words.
  trackDraft() {
    const words = String(this.vm.call('state').draft ?? '').trim() !== ''
    if (!words) this.compose = null
    else if (!this.compose) this.compose = { began: this.events.length, unheard: this.unheardFrom() }
  }

  // The lowest reply owed aloud that has never begun to be said on this pad (since it started),
  // or Infinity: from there up, nothing was there for the owner to hear. sent: asked as a send is
  // seen, with what the pad did since the last look (sync): a reply begun in that same step was
  // begun by the send, after the words were composed.
  unheardFrom(sent) {
    let from = Infinity
    // (Begun, though this model has not looked yet: the pad asked the host to say it.)
    const asked = new Set(this.seq.filter(([name]) => name === 'speak').map(([, args]) => this.byWords.get(args?.[0]?.text)))
    for (const r of this.replies.values()) {
      const begun = (r.begun && !(sent && r.begunSync === this.syncs)) || asked.has(r.id)
      if (r.finishedAt != null && !begun && r.done === 0 && r.decided?.asked && !this.overtaken(r)) from = Math.min(from, r.position)
    }
    return from
  }

  // The newest message of the owner's that this pad knows of (delivered, or sent from here).
  latestKnown() {
    let latest = null
    for (const m of this.thread) {
      if (m.from === 'owner' && (m.position <= this.delivered || m.local) && (!latest || m.position > latest.position)) latest = m
    }
    return latest
  }

  // Whether a message of the owner's is still owed to the owner when this one is the newest: the
  // reply is before it, but finished (was first read finished) after they began composing it.
  carried(r, message) {
    return !!message && message.began != null && r.finishedAt != null && (r.finishedAt > message.began || r.position >= (message.unheard ?? Infinity))
  }

  // Whether a message of the owner's overtakes this reply: it is after it, unless the reply
  // finished after the owner began composing that message. (Every message after it does, not only
  // the newest: one sent from another pad meanwhile overtakes it, whatever came after.)
  overtaken(r) {
    return this.thread.some((m) => m.from === 'owner' && (m.position <= this.delivered || m.local) && m.position > r.position && !this.carried(r, m))
  }

  check(name, ok, why) {
    if (ok || this.violations.has(name)) return
    this.violations.set(name, `${why}\n  seed ${this.seed}, event ${this.events.length}, after: ${this.events.slice(-12).join(' ')}`)
  }

  async start(device) {
    // The pad before (a restart) is gone: its VM is closed, as the app's would be.
    this.h?.vm.close()
    const h = await pad(CAPS, this.prefs, { patch: this.patch, system: true, device })
    this.h = h
    this.seq = []
    for (const name of ['speak', 'stop_speaking']) {
      const list = h.calls[name]
      const push = list.push.bind(list)
      list.push = (...a) => { this.seq.push([name, ...a]); return push(...a) }
    }
    // The service has the spoken form of the replies it served, and refuses any other (422), as
    // service/credential.go spokenWordsWhy does.
    h.daemonWords.status = 422
    h.daemonWords.text = (body) => {
      const m = this.thread.find((x) => x.from === 'agent' && x.id === body.message)
      return m ? h.vm.call('spoken', m.text) : null
    }
    this.rowsSeen = h.calls.request.length
    this.cues = 0
    this.speech = null // {id, at: index in calls.speak}
    h.vm.call('jevons')
    h.vm.call('open')
    h.answer(0, true, this.page(), 200)
    this.delivered = Math.max(...this.thread.filter((m) => !m.local).map((m) => m.position))
    this.sync()
  }

  page() {
    const rows = this.thread.filter((m) => !m.local)
    const next = Math.max(...rows.map((m) => m.position))
    return { ...page(this.running, next, rows.map((m) => ({ ...m }))), active_run: this.running ? this.run : undefined }
  }

  get vm() { return this.h.vm }
  handsFree() { return this.vm.call('hands_free_selected') === true }
  listening() { return this.vm.call('listening') === true }
  // Whether the host was last told to hold the microphone open (host.mic).
  hostMic() { return this.h.calls.mic.at(-1)?.[0] === true }
  latestOwner() {
    let at = 0
    for (const m of this.thread) if (m.from === 'owner' && m.position <= this.delivered) at = Math.max(at, m.position)
    return at
  }
  status() {
    const s = JSON.stringify(this.vm.call('sheet'))
    const m = s.match(/"id":"voiceStatus"[^}]*?"text":"([^"]*)"/) || s.match(/"text":"([^"]*)"[^}]*?"id":"voiceStatus"/)
    return m ? m[1] : ''
  }

  // Time passes: every timer due by then fires, in the order they fall due.
  advance(seconds) {
    const { calls, clock, vm } = this.h
    const until = clock.t + seconds
    for (let guard = 0; guard < 200; guard++) {
      let best = -1
      for (let i = 0; i < calls.after.length; i++) {
        const t = calls.after[i]
        if (!t) continue
        const due = calls.afterAt[i] + t[0]
        if (due <= until && (best === -1 || due < calls.afterAt[best] + calls.after[best][0])) best = i
      }
      if (best === -1) break
      const t = calls.after[best]
      clock.t = Math.max(clock.t, calls.afterAt[best] + t[0])
      calls.after[best] = null
      vm.invoke(t[1])
      this.sync()
    }
    clock.t = until
  }

  // The thread as it is now reaches the pad.
  deliver() {
    this.trackDraft()
    this.land()
    this.h.fire(0)
    this.h.answer(this.h.calls.request.findLastIndex((r) => r[0] === 'GET' && r[1] === '/v1/thread'), true, this.page(), 200)
    const before = this.delivered
    this.delivered = Math.max(...this.thread.filter((m) => !m.local).map((m) => m.position))
    // A reply is decided when the pad first reads it finished.
    for (const m of this.thread) {
      const r = this.replies.get(m.id)
      if (r && !r.decided && m.position <= this.delivered && this.finished(m)) {
        r.decided = { asked: this.asked(m.position) }
        r.finishedAt = this.events.length
      }
    }
    this.sync()
  }

  // Each message of the agent's is finished as it is written (the page has no live text here):
  // it is a reply in its own right, said as soon as it is read, whether or not its run goes on
  // (2026-12-23: an answer followed in the same run by a worker's report was dropped).
  finished(m) {
    return m.live !== true
  }

  // Whether a reply (at this position: the end of the thread) finished now is asked for aloud: the
  // owner's message it came after was sent from this pad with its speaker on (told to the agent,
  // ROW.speaker), or hands-free is on.
  asked(before = Infinity) {
    let latest = null
    for (const m of this.thread) if (m.from === 'owner' && m.position < before && (!latest || m.position > latest.position)) latest = m
    if (latest && latest.position <= this.cancelledAt) return this.handsFree()
    return (latest?.speaker === true) || this.handsFree()
  }

  // What the pad did with the host, in order.
  sync() {
    const { calls, vm } = this.h
    this.syncs = (this.syncs ?? 0) + 1
    for (; this.cues < calls.play_audio.length; this.cues++) {
      const cb = calls.play_audio[this.cues][1]
      if (cb) vm.invoke(cb, { finished: true })
    }
    while (this.seq.length) {
      const [name, args] = this.seq.shift()
      const spec = args?.[0]
      if (this.trace) console.log('   host.' + name, spec?.text ?? '', this.byWords.get(spec?.text) ?? '')
      if (name === 'stop_speaking') { this.speech = null; continue }
      const id = this.byWords.get(spec?.text)
      if (!id) { this.speech = null; continue } // a voice being tried, a cue: not a reply
      const r = this.replies.get(id)
      const newer = this.overtaken(r)
      this.check('newest', !newer, `${id} (at ${r.position}) was begun after the owner's message at ${this.latestOwner()} (or one sent here)`)
      this.check('once', r.done === 0, `${id} was begun again after it had been said to its end`)
      r.begun = true
      r.begunSync = this.syncs
      this.speech = { id, at: calls.speak.length - 1 }
    }
    for (; this.rowsSeen < calls.request.length; this.rowsSeen++) {
      const row = calls.request[this.rowsSeen]
      if (row[0] !== 'ROW' || row[1] !== 'owner_message') continue
      const message = row[2]
      this.check('sent', this.expectRows > 0, `"${message.text}" was sent with nothing the owner did to send it`)
      this.check('sent', this.rowTexts.includes(message.text), `"${message.text}" is not what the owner sent (${JSON.stringify(this.rowTexts)})`)
      this.expectRows--
      // (Words that come with the send itself begin composing at it.)
      this.composeOf.set(message.key, this.compose ?? { began: this.events.length, unheard: this.unheardFrom(true) })
      this.pendingRows.push(row)
      this.localSendAt = this.events.length
      // Known to this pad the moment it is sent: an older reply must not begin after it.
      this.thread.push({ id: 'pending-' + message.key, position: Infinity, from: 'owner', local: true, text: message.text, ...this.composeOf.get(message.key) })
    }
  }

  // The service takes what this pad sent: it is in the thread, at its place, and the agent runs.
  land() {
    const { vm } = this.h
    while (this.pendingRows.length) {
      const row = this.pendingRows.shift()
      const message = row[2]
      // T3 names a pad's message after the pad's key for it, as the service has it
      // (notify/thread.go, padRequestID): that is how the pad knows its own messages in the replica.
      const mid = 'thread-jevons:thread-send:jevons-pad-' + message.key
      row[3](true, { message_id: mid, delivery: 'started' }, 200)
      vm.call('landed')
      this.thread = this.thread.filter((m) => m.id !== 'pending-' + message.key)
      this.ownerMessage({ text: message.text, message_id: mid, speaker: message.speaker === true, ...this.composeOf.get(message.key) })
      this.sync()
    }
  }

  ownerMessage(fields) {
    if (!this.running) { this.running = true; this.run = 'r' + (++this.runs) }
    const position = Math.max(...this.thread.filter((m) => m.position !== Infinity).map((m) => m.position)) + 1
    this.thread.push({ id: 'o' + (++this.n), position, from: 'owner', run: this.run, ...fields })
  }

  agentSays(final) {
    if (!this.running) { this.running = true; this.run = 'r' + (++this.runs) }
    const text = REPLIES[Math.floor(this.rand() * REPLIES.length)] + ' (' + (++this.n) + ')'
    const position = Math.max(...this.thread.filter((m) => m.position !== Infinity).map((m) => m.position)) + 1
    const id = 'a' + this.n
    this.thread.push({ id, position, from: 'agent', text, run: this.run })
    if (final) this.running = false
    const r = { id, position, text, done: 0, run: this.run }
    this.replies.set(id, r)
    this.byWords.set(this.vm.call('spoken', text), id)
  }

  quiet() {
    // With words in the box a reply waits 20 s of silence (voice.luau,
    // QUIET_OVER_WORDS): the quiet judged is long enough for that.
    for (let i = 0; i < 60; i++) {
      if (this.speech) this.finishSpeech()
      this.advance(1)
      this.deliver()
      if (!this.speech && i > (this.typed ? 26 : 6)) break
    }
  }

  finishSpeech() {
    const s = this.speech
    if (!s) return
    const cb = this.h.calls.speak[s.at][1]
    this.speech = null
    this.replies.get(s.id).done++
    this.vm.invoke(cb, { finished: true })
    this.sync()
  }

  // The owner acts on the draft or on hands-free: whatever an edit held is let go.
  release() {
    this.held = this.heldQuiet = false
    this.heldStatus = undefined
  }

  // The checks made after every event.
  after(name) {
    this.trackDraft()
    this.land()
    this.sync()
    const hf = this.handsFree()
    if (this.speech) {
      const r = this.replies.get(this.speech.id)
      const newer = this.overtaken(r)
      this.check('newest', !newer, `${this.speech.id} (at ${r.position}) was still being said after the owner's message at ${this.latestOwner()} reached the pad`)
    }
    if (hf && this.speech && !this.held && !this.heldQuiet && !this.typed) this.check('mic-always', this.hostMic(), `hands-free with nothing held, ${this.speech.id} being said, after ${name}: the microphone is shut (${this.status()})`)
    if (this.held && hf) {
      this.check('held', !this.listening(), `an edit is held, after ${name}: the microphone is open`)
      const s = this.status()
      if (/paused/i.test(s) && this.heldStatus === undefined) this.heldStatus = s
      if (/paused/i.test(s)) this.check('held', s === this.heldStatus, `an edit is held: the line said "${this.heldStatus}", then "${s}" after ${name}`)
    }
    if (this.listening()) this.check('status', !/paused/i.test(this.status()), `the microphone is open and the line says "${this.status()}"`)
  }

  afterQuiet() {
    const hf = this.handsFree()
    if (hf && !this.held && !this.heldQuiet) {
      this.check(this.typed ? 'mic-draft' : 'mic', this.listening(), `quiet, hands-free with nothing held${this.typed ? ' and typed words in the draft' : ''}: the microphone is shut (${this.status()})`)
    }
    if (hf && this.heldQuiet) this.check('held-speaking', !this.listening(), 'an edit made while a reply was said: quiet, and the microphone is open')
    const latest = this.latestOwner()
    // Owed: nothing the owner sent overtakes it: it is after their latest message, or finished
    // after they began composing each message that is after it.
    const mid = (r) => r.position < latest && !this.overtaken(r)
    const owed = [...this.replies.values()].filter((r) => !this.overtaken(r) && r.decided?.asked && !this.ambiguous.has(r.id))
      .sort((a, b) => a.position - b.position)
    for (const r of owed) {
      if (mid(r)) this.check('mid-compose', r.done >= 1, `${r.id} (at ${r.position}) finished while the owner composed the message at ${latest}, was asked for aloud and was never said after it`)
      else this.check('owed', r.done >= 1, `${r.id} (at ${r.position}, after the owner's message at ${latest}) was asked for aloud and never said`)
    }
    // In order: a reply owed is said before any owed after it.
    const said = this.h.calls.speak.map((s) => this.byWords.get(s[0]?.text)).filter(Boolean)
    const owedIds = new Set(owed.map((r) => r.id))
    const firstSaid = new Map()
    said.forEach((id, i) => { if (owedIds.has(id) && !firstSaid.has(id)) firstSaid.set(id, i) })
    for (let i = 1; i < owed.length; i++) {
      const a = firstSaid.get(owed[i - 1].id), b = firstSaid.get(owed[i].id)
      if (a !== undefined && b !== undefined) this.check(mid(owed[i]) || mid(owed[i - 1]) ? 'mid-compose' : 'owed', a < b, `${owed[i].id} was said before ${owed[i - 1].id}, which came first`)
    }
  }

  // The owner's voice, as the host reports it now (ten reports a second): the open microphone's
  // level while a reply is said (on_mic), and the listen's level while it listens. room: reports
  // of a quiet room first.
  ownerVoice(room, reports) {
    const { vm } = this.h
    const report = (level) => {
      this.h.clock.t += 0.1
      if (vm.call('phase') === 'speaking') vm.call('mic', { level })
      else vm.call('level', { level })
      this.sync()
    }
    for (let i = 0; i < room; i++) report(0.02)
    for (let i = 0; i < reports; i++) report(0.6)
  }

  async step() {
    const r = this.rand()
    const hf = this.handsFree()
    const pick = (table) => { let x = r * table.reduce((s, [w]) => s + w, 0); for (const [w, name] of table) { if ((x -= w) < 0) return name } return table.at(-1)[1] }
    const name = pick([
      [3, 'tick'], [2, 'agent-works'], [3, 'agent-replies'], [1, 'run-ends'], [2, 'other-pad-sends'], [2, 'typed-send'], [3, 'dictate'],
      [2, 'edit'], [1, 'clear-draft'], [2, 'toggle'], [2, 'speech-ends'], [1, 'restart'], [1, 'hot-swap'], [1, 'wake'], [1, 'barge'],
      [1, 'owner-speaks'], [1, 'pad-command'],
    ])
    this.events.push(name)
    const speaking = this.speech?.id
    if (this.trace) console.log(this.seed, this.events.length, name, JSON.stringify({ hf, listening: this.listening(), speech: this.speech?.id, held: this.held, status: this.status(), latest: this.latestOwner() }))
    const { vm } = this
    switch (name) {
      case 'tick':
        this.advance(1)
        this.deliver()
        break
      case 'agent-works':
        this.agentSays(false)
        this.deliver()
        break
      case 'agent-replies':
        this.agentSays(true)
        this.deliver()
        break
      case 'run-ends':
        // The run finishes with nothing more to say.
        this.running = false
        this.deliver()
        break
      case 'other-pad-sends':
        this.ownerMessage({ text: WORDS[Math.floor(this.rand() * WORDS.length)], message_id: 'other-' + this.n })
        this.deliver()
        break
      case 'typed-send': {
        const text = 'Typed ' + (++this.n)
        this.expectRows = 1
        this.rowTexts = [text]
        vm.call('act', 'chat.draft', text)
        this.trackDraft()
        this.sync()
        vm.call('act', 'chat.send')
        this.sync()
        this.expectRows = 0
        this.release()
        this.typed = false
        this.compose = null
        this.deliver()
        break
      }
      case 'dictate': {
        if (this.speech) break // the owner talking over a reply is barge's
        const text = WORDS[Math.floor(this.rand() * WORDS.length)] + ' ' + (++this.n)
        const draft = String(vm.call('state').draft ?? '').trim()
        const sent = this.h.calls.request.filter((r) => r[0] === 'ROW').length
        this.expectRows = 1
        this.rowTexts = [text, draft ? draft + ' ' + text : text]
        if (hf) {
          if (!this.listening()) { this.expectRows = 0; break }
          vm.call('speech', { started: true })
          this.h.hear(text)
          this.sync()
          for (let i = 0; i < 16; i++) this.advance(0.25)
          vm.call('speech', { text: '', final: true })
        } else {
          vm.call('act', 'voice.talk')
          this.sync()
          if (!this.listening()) { this.expectRows = 0; break }
          vm.call('speech', { started: true })
          this.h.hear(text)
          this.h.tapSend()
        }
        this.sync()
        if (sent < this.h.calls.request.filter((r) => r[0] === 'ROW').length) { this.release(); this.typed = false; this.compose = null }
        this.expectRows = 0
        this.land()
        this.deliver()
        break
      }
      case 'edit': {
        const open = this.listening()
        vm.call('act', 'chat.draft', String(vm.call('state').draft ?? '') + ' a note ' + (++this.n))
        this.trackDraft()
        this.sync()
        this.typed = true
        if (hf && open && !this.held) { this.held = true; this.heldStatus = undefined }
        else if (hf && !open && !this.held) this.heldQuiet = true
        break
      }
      case 'clear-draft':
        vm.call('act', 'chat.draft', '')
        this.trackDraft()
        this.sync()
        this.release()
        this.typed = false
        break
      case 'toggle':
        vm.call('act', 'voice.talk.long_press')
        this.sync()
        this.release()
        // Turning it off may let go of a reply owed under it: the model does not decide those.
        for (const r of this.replies.values()) if (r.done === 0) this.ambiguous.add(r.id)
        if (!hf) this.check('wake', this.handsFree(), 'a long press with hands-free off did not turn it on')
        if (hf) this.cancelledAt = Math.max(...this.thread.filter((m) => m.from === 'owner' && !m.local).map((m) => m.position), 0)
        break
      case 'speech-ends':
        this.finishSpeech()
        break
      case 'restart': {
        const draft = String(vm.call('state').draft ?? '')
        const before = this.handsFree()
        for (const row of this.pendingRows) this.thread = this.thread.filter((m) => m.id !== 'pending-' + row[2].key)
        this.pendingRows = []
        this.speech = null
        // (What sounded is kept in memory: after a restart nothing has.)
        for (const r of this.replies.values()) r.begun = false
        await this.start(this.h.device)
        // (An app restart turns hands-free off until step 6: what was owed only because it was on
        // is then not owed. The model does not decide those.)
        if (before && !this.handsFree()) for (const r of this.replies.values()) if (r.done === 0) this.ambiguous.add(r.id)
        this.check('restart', this.handsFree() === before, `hands-free was ${before} before the app restarted and ${this.handsFree()} after`)
        this.check('restart', String(this.vm.call('state').draft ?? '') === draft, `the draft was "${draft}" before the app restarted and "${this.vm.call('state').draft}" after`)
        break
      }
      case 'hot-swap': {
        const before = this.handsFree()
        const draft = String(vm.call('state').draft ?? '')
        vm.call('restore', vm.call('save'))
        this.sync()
        this.deliver()
        this.check('hot-swap', this.handsFree() === before, `hands-free was ${before} before a hot swap and ${this.handsFree()} after`)
        this.check('hot-swap', String(this.vm.call('state').draft ?? '') === draft, `the draft was "${draft}" before a hot swap and "${this.vm.call('state').draft}" after`)
        break
      }
      case 'wake':
        if (hf) break
        // The owner's voice: a reply being said stops, for good.
        if (this.speech) this.ambiguous.add(this.speech.id)
        vm.call('on_phrase', { id: 'wake', rest: '' })
        this.sync()
        this.release()
        this.check('wake', this.handsFree(), 'the wake phrase did not turn hands-free on')
        break
      case 'barge': {
        const s = this.speech
        if (!s || !hf) break
        this.ambiguous.add(s.id)
        // The room through the reply, then the owner's voice for a third of a second.
        this.ownerVoice(12, 3)
        this.check('barge', this.speech === null, `the owner spoke over ${s.id} and it went on`)
        break
      }
      case 'pad-command': {
        // A command the pad took itself (acknowledge.luau): the owner's words and Jevons's answer
        // sit in the transcript, shared with every device, and never reach the agent. It is not a
        // message the owner sent: no reply is overtaken by it (fd9259ca4).
        const id = 'note' + (++this.n)
        const top = Math.max(...this.thread.filter((m) => !m.local).map((m) => m.position), ...[...this.replies.values()].map((r) => r.position))
        const position = top + 0.0002
        const text = 'Saved place ' + this.n + '.'
        this.h.device.prepare('INSERT INTO command_note (id, thread_id, said, reply, at, position, updated) VALUES (?, ?, ?, ?, ?, ?, ?)')
          .run(id, 'thread-jevons', 'This is home', text, Math.round(this.h.clock.t * 1000), position, 1)
        // Its answer is never said: the service has no spoken form for it (it serves only the
        // agent's messages), so the pad is refused one. Only the replies around it are checked.
        vm.call('landed')
        this.sync()
        break
      }
      case 'owner-speaks': {
        if (!this.listening() || this.speech) break
        this.ownerVoice(3, 4)
        const awake = this.h.calls.system_ui.at(-1)?.keep_awake === true
        this.check('screen', awake, 'the owner was speaking into an open microphone and the screen was not held')
        break
      }
    }
    if (speaking && ['tick', 'agent-works', 'agent-replies', 'run-ends'].includes(name)) {
      this.check('queued', this.speech?.id === speaking, `${speaking} was being said and ${name} cut it off (now ${this.speech?.id ?? 'nothing'})`)
    }
    this.after(name)
    if (this.events.length % QUIET_EVERY === 0) {
      this.quiet()
      this.after('quiet')
      this.afterQuiet()
    }
  }
}

async function runSeed(seed, patch, trace) {
  const run = new Run(seed, patch, trace)
  await run.start()
  for (let i = 0; i < EVENTS; i++) await run.step()
  run.quiet()
  run.afterQuiet()
  run.h.vm.close()
  return run.violations
}

// The violations over every seed, the first of each property. until: stop at the first seed that
// breaks this property.
async function sweep(patch, until) {
  const found = new Map()
  const only = process.env.VOICE_RULES_SEED
  const seeds = only ? [Number(only)] : Array.from({ length: SEEDS }, (_, i) => 1 + i)
  for (const seed of seeds) {
    for (const [name, why] of await runSeed(seed, patch, !!only)) {
      if (!found.has(name)) found.set(name, why)
    }
    if (until && found.has(until)) break
  }
  return found
}

const TODO = {
  'mic-draft': 'step 2: hands-free turned on over typed words adopts them, and is not paused later for them',
  'held-speaking': 'step 2: an edit made while a reply is said holds hands-free as one made while it listens does' }
const shipped = await sweep()
for (const name of new Set(['newest', 'once', 'queued', 'owed', 'mid-compose', 'mic', 'mic-always', 'barge', 'held', 'hot-swap', 'restart', 'wake', 'sent', 'screen', 'status', ...Object.keys(TODO)])) {
  test(name, { todo: TODO[name] }, () => {
    assert.equal(shipped.get(name), undefined, shipped.get(name))
  })
}

// This week's bugs, put back. Each must be caught, by the property named.
const MUTATIONS = [
  {
    // Before 0b8bcdcec: a reply went on being read, and older ones were begun, after the owner had
    // spoken again.
    name: 'an older reply is spoken after a send',
    caught: 'newest',
    patch: { voice: [['and not shown.hidden(m) and owes(m.position, m.run) then', 'and not shown.hidden(m) then']] },
  },
  {
    // Rule 3 as step 1 first had it (2026-12-22): a message of the owner's overtakes every reply
    // before it, so one that landed while they were mid-sentence was dropped, against the owner's
    // ruling of 2026-12-17 (queue replies up rather than drop them).
    name: 'a reply that lands mid-compose is dropped by the send',
    caught: 'mid-compose',
    patch: { voice: [['return began ~= nil and began ~= false and position > began.over', 'return false']] },
  },
  {
    // The Fold, 2026-12-24: a reply that landed while the microphone waited for the owner's first
    // word was on the page when they began composing, so their send overtook it, though none of
    // it had sounded. It was never said (voice_unheard_test.mjs has the steps).
    name: 'a reply nobody heard is dropped by the send',
    caught: 'mid-compose',
    patch: { voice: [['\treturn below or lowest - 1', '\treturn over']] },
  },
  {
    // Until 2026-12-23 only the last message of a run was said: the Overseer answered (a story) and,
    // in the same run, reported a worker's result, and only the report was said. The story was
    // dropped with no word of it.
    name: 'only the last message of a run is said',
    caught: 'owed',
    patch: { voice: [['\t\t\ttable.insert(out, m)\n\t\tend\n\tend\n\ttable.sort(out',
      '\t\t\tfor i = #out, 1, -1 do if out[i].run == m.run then table.remove(out, i) end end\n\t\t\ttable.insert(out, m)\n\t\tend\n\tend\n\ttable.sort(out']] },
  },
  {
    // The owner, 2026-12-23: a reply arriving while one is said must not cut it off; it waits.
    name: 'a newer reply cuts off the one being said',
    caught: 'queued',
    patch: { voice: [['if V.phase == "speaking" or V.trying or output_muted() then', 'if V.trying or output_muted() then']] },
  },
  {
    // fd9259ca4: the note of a command the pad took itself ("repeat", "this is home") counted as
    // the owner's message, and overtook the reply it came after.
    name: 'a reply is overtaken by a pad command',
    caught: 'owed',
    patch: { voice: [['type(m.position) == "number" and string.sub(tostring(m.id), 1, 4) ~= "cmd:"', 'type(m.position) == "number"']] },
  },
  {
    // 2026-12-17: the Fold, in hands-free with the speaker on, said only the newest of the replies
    // that came while it spoke.
    name: 'only the newest of several replies is said',
    caught: 'owed',
    patch: { voice: [['local next_one = waiting[1]', 'local next_one = waiting[#waiting]']] },
  },
  {
    // ff7e60159 and the 21:44 taps on the Fold: once hands-free paused for the draft, it stayed
    // paused, whatever the owner did with it (here: emptying the draft no longer lets it go).
    name: 'the edit pause is stuck',
    caught: 'mic',
    patch: { turn: [['\t\t\t\t-- An empty draft holds nothing: hands-free listens again.\n\t\t\t\trelease(st)\n', '']] },
  },
  {
    // e764c4ab6 and b147e8412: hands-free did not come back on while the agent worked.
    name: 'hands-free does not come back on',
    caught: 'mic',
    patch: { voice: [['if st.sticky and V.phase == "idle" and M.available()', 'if st.sticky and V.phase == "idle" and M.available() and not c.running']] },
  },
  {
    // The rule step 3 dropped, put back: the microphone shuts for every reply.
    name: 'the microphone closes while a reply is said',
    caught: 'mic-always',
    patch: { voice: [['if speaking and not mic_through_replies() then return false end', 'if speaking then return false end']] },
  },
  {
    // c8635b85c, the Fold: the owner spoke over a reply and it went on.
    name: 'the owner speaks over a reply and it goes on',
    caught: 'barge',
    patch: { voice: [['return if count >= BARGE_LOUD then "barge" else "loud"', 'return if count >= BARGE_LOUD * 4 then "barge" else "loud"']] },
  },
]

for (const m of MUTATIONS) {
  test(`mutation caught: ${m.name}`, async () => {
    assert.equal(shipped.get(m.caught), undefined, `${m.caught} fails on the shipped source: a catch would prove nothing`)
    const found = await sweep(m.patch, m.caught)
    assert.ok(found.has(m.caught), `${m.name}: not caught by ${m.caught} (caught: ${[...found.keys()].join(', ') || 'nothing'})`)
  })
}
