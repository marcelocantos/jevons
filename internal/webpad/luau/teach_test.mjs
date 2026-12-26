// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// "Hey Jevons" in your voice (teach.luau) against a host that records, hears, makes numbers,
// fits and scores as Takes.java does, with the world's own say in what each take is. The module
// decides the plan, which takes a fit sees, the counts, what passes, what is kept (numbers, never
// sound), and when the wake path is touched at all: those are what is held to account here. The
// host's arithmetic has its own JVM tests.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'
import { deviceFacts } from './replica.mjs'

const source = name => readFileSync(new URL('../../padmod/bundle/' + name + '.luau', import.meta.url), 'utf8')

let failures = 0
async function check(name, fn) {
  try { await fn(); console.log('ok    ' + name) } catch (e) {
    failures++
    console.log(`FAIL  ${name}\n      ${e && e.stack ? e.stack.split('\n').slice(0, 8).join('\n      ') : e}`)
  }
}

// What a take is, by its name: what the recogniser's rule makes of it and how like the phrase
// it sounds. `world.rule` and `world.sound` may say otherwise for one take.
const isPhrase = name => name.startsWith('hj-')
const LINE = 0.6

// `facts` and `host` outlive a world: the app closed and opened again has the same database, and
// a host that was not killed has the same memory.
async function world({ caps = { takes: true, voices: true, haptic_patterns: true }, voices = ['en-us-x-a', 'en-gb-x-b', 'fr-fr-x-c', 'en-au-x-d', 'en-in-x-e'], facts = deviceFacts() } = {}) {
  const w = { now: 1000, timers: [], pending: [], takes: new Map(), numbers: new Map(), calls: [], checks: [],
              counted: { rejected: 0, passed: 0 }, listening: true, recording: null,
              fits: [], heard: [], recalls: [], rule: {}, sound: {}, facts, invalidations: 0, haptics: 0 }
  const tell = (cb, result) => w.pending.push(() => w.vm.invoke(cb, result))
  const has = name => w.takes.has(name) || w.numbers.has(name)
  const takes = (op, arg, cb) => {
    w.calls.push(op)
    switch (op) {
      case 'check':
        if (arg === undefined) return { on: !!w.check, ...(w.problem ? { problem: w.problem } : {}) }
        w.checks.push(arg)
        if (w.refuse) return { error: 'this app cannot use that model' }
        w.check = arg.off ? null : arg
        return { on: !!w.check }
      case 'counted': { const c = w.counted; w.counted = { rejected: 0, passed: 0 }; return c }
      case 'record':
        assert.equal(w.recording, null, 'one recording at a time')
        w.recording = { ...arg, cb }
        return null
      case 'stop':
        if (w.recording) {
          const r = w.recording
          w.recording = null
          if (r.mode === 'stream' && w.streamed) {
            for (let i = 0; i < w.streamed / 10; i++) w.takes.set(`${r.name}-${String(i).padStart(3, '0')}`, 10)
            tell(r.cb, { stopped: true, parts: w.streamed / 10, seconds: w.streamed })
          } else tell(r.cb, { stopped: true })
        }
        return null
      case 'list':
        return tell(cb, { takes: [...w.takes].map(([name, seconds]) => ({ name, seconds, at: 1 })), bytes: 0 })
      case 'delete':
        if (arg.all) { w.takes.clear(); if (arg.numbers) w.numbers.clear() }
        for (const name of Object.values(arg.names ?? {})) { w.takes.delete(name); if (arg.numbers) w.numbers.delete(name) }
        return tell(cb, { deleted: 1 })
      case 'synth':
        assert.match(arg.name, /^syn-(nm|un)-[a-z]+-\d$/)
        w.takes.set(arg.name, 2.5)
        return tell(cb, { name: arg.name, seconds: 2.5, voice: arg.voice })
      case 'embed':
        if (!has(arg.name)) return tell(cb, { error: 'no such take' })
        w.numbers.set(arg.name, 'N:' + arg.name)
        return tell(cb, { name: arg.name, rows: 'N:' + arg.name, voice_end: 16000 })
      case 'recall':
        assert.equal(arg.rows, 'N:' + arg.name, 'a take gets its own numbers back')
        assert.equal(arg.voice_end, 16000)
        w.recalls.push(arg.name)
        w.numbers.set(arg.name, arg.rows)
        return tell(cb, { name: arg.name })
      case 'fit': {
        const fit = { yes: Object.values(arg.yes), no: Object.values(arg.no) }
        w.fits.push(fit)
        assert.ok([...fit.yes, ...fit.no].every(n => w.numbers.has(n)), 'the host has the numbers of every take it is asked to fit')
        if (w.unfit) return tell(cb, { error: 'fewer than three takes of the phrase' })
        return tell(cb, { model: { span: 6, dim: 96, offset: -1.5, threshold: LINE, weights: 'AAAA' }, yes: fit.yes.length, no: fit.no.length, missed: 0, passed: 0, ms: 900 })
      }
      case 'score': {
        assert.equal(arg.model.weights, 'AAAA')
        const scores = {}
        for (const name of Object.values(arg.names)) {
          assert.ok(w.numbers.has(name), 'the host has the numbers of ' + name)
          scores[name] = w.sound[name] ?? (isPhrase(name) ? 0.97 : 0.1)
        }
        return tell(cb, { scores, threshold: LINE })
      }
      case 'hear':
        if (w.hearError) return tell(cb, { error: w.hearError })
        if (!w.listening) return tell(cb, { error: 'not listening' })
        assert.ok(w.takes.has(arg.name), 'only a recording still held can be heard')
        w.heard.push(arg.name)
        return tell(cb, { heard: (w.rule[arg.name] ?? isPhrase(arg.name)) ? 'wake' : false })
    }
    throw new Error('unknown takes op ' + op)
  }
  const api = {
    now: () => w.now,
    after: (delay, fn) => { w.timers.push({ at: w.now + delay, fn }); return w.timers.length },
    cancel: () => {},
    invalidate: () => { w.invalidations++ },
    event: () => null,
    haptic: () => { w.haptics++ },
    takes,
    voices: cb => tell(cb, { language: 'en-AU', voices: voices.map(id => ({ id, name: id, language: id.slice(0, 5), quality: 'enhanced' })) }),
    ...facts.host,
  }
  w.vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
  w.settle = (seconds = 0) => {
    const until = w.now + seconds
    for (;;) {
      while (w.pending.length) w.pending.shift()()
      const due = w.timers.filter(t => t.at <= until).sort((a, b) => a.at - b.at)[0]
      if (!due) break
      w.timers.splice(w.timers.indexOf(due), 1)
      w.now = Math.max(w.now, due.at)
      w.vm.invoke(due.fn)
    }
    w.now = until
  }
  w.vm.load({ state: source('state'), decide: source('decide'), clock: source('clock'), facts: source('facts'),
    json: source('json'), teach: source('teach'),
    soundturn: source('soundturn'), sounds: source('sounds'), picture: source('picture'),
    system: `local S = require("state") return { has = function(c) return S.can(c) end, haptic = function() host.haptic("x") end }`,
    probe: `
local S = require("state")
S.capabilities = ${luaTable(caps)}
local t = require("teach")
return { action = function(id, value) return t.action(id, value) end, sheet = t.sheet, row = t.row, summary = t.summary, state = t.state,
  view_fact = t.view_fact, restore_view = t.restore_view,
  sync = t.sync, on_takes = t.on_takes, on_lifecycle = t.on_lifecycle,
  fits = function(key, i) return t.fits({ key = key }, i) end }` }, 'probe')
  w.settle()
  w.act = (id, value) => { w.vm.call('action', id, value ?? null); w.settle() }
  w.sheet = () => w.vm.call('sheet')
  w.row = () => facts.query('SELECT * FROM voice_check')[0]
  w.kept = () => facts.query('SELECT name, numbers, voice_end, seconds, heard FROM voice_take ORDER BY name')
  // The person says something: the take under way is held with that much voice in it.
  w.say = (voiced = 0.8) => {
    const r = w.recording
    assert.ok(r && r.mode === 'take', 'a take is being waited for')
    w.recording = null
    w.takes.set(r.name, voiced + 1.7)
    w.numbers.delete(r.name)
    tell(r.cb, { name: r.name, seconds: voiced + 1.7, voiced })
    w.settle()
  }
  w.sitting = keys => {
    for (const key of keys) {
      w.act('teach.record.' + key)
      while (w.recording) w.say()
    }
  }
  // The first sitting, whole: the phrase near and far, the near-misses, a minute of talk.
  w.first = () => {
    w.sitting(['hj-desk-near', 'hj-desk-far', 'nm-kevins', 'nm-devon', 'nm-bevans', 'nm-they'])
    w.act('teach.record.talk')
    const r = w.recording
    w.recording = null
    for (let i = 0; i < 6; i++) w.takes.set(`${r.name}-${String(i).padStart(3, '0')}`, 10)
    tell(r.cb, { parts: 6, seconds: 60 })
    w.settle()
  }
  return w
}

function luaTable(o) {
  return '{' + Object.entries(o).map(([k, v]) => `${k} = ${v}`).join(', ') + '}'
}

function find(node, id) {
  if (!node || typeof node !== 'object') return null
  if (node.id === id) return node
  for (const v of Object.values(node)) {
    const hit = typeof v === 'object' ? find(v, id) : null
    if (hit) return hit
  }
  return null
}
const text = (w, id) => { const n = find(w.sheet(), id); return n && (n.text ?? n.title) }

await check('a device that cannot record takes offers nothing, and the wake path is never touched', async () => {
  const w = await world({ caps: {} })
  assert.equal(w.vm.call('row'), null)
  w.vm.call('sync')
  assert.deepEqual(w.calls, [])
})

await check('nothing is asked of the wake path until the person switches the check on', async () => {
  const w = await world()
  w.vm.call('sync')
  w.vm.call('on_lifecycle', 'active')
  assert.deepEqual(w.checks.filter(c => !c.off), [], 'only "off" is ever said')
  assert.equal(w.check ?? null, null)
  const row = w.vm.call('row')
  assert.deepEqual([row.id, row.title], ['teach.open', 'Teach it your voice  ›'])
  w.act('teach.open')
  assert.equal(find(w.sheet(), 'teach.check'), null, 'no switch before there are counts')
})

await check('the first sitting is 30 of the phrase, 5 of each near-miss and a minute; a third and three of five are learned from', async () => {
  const w = await world()
  w.act('teach.open')
  const sheet = w.sheet()
  for (const [id, words] of [['hj-desk-near', 'Phone within reach: 0 of 15'], ['hj-desk-far', 'Phone across the room: 0 of 15'],
    ['nm-kevins', '“Hey Kevin\'s”: 0 of 5'], ['nm-devon', '“Hey Devon”: 0 of 5'], ['nm-bevans', '“Hey Bevans”: 0 of 5'],
    ['nm-they', '“they jevons”: 0 of 5'], ['talk', 'Normal talk: 0:00 of 1:00'], ['hj-car', 'In the car: 0 of 15'],
    ['hj-kitchen', 'In the kitchen or near the TV: 0 of 15']])
    assert.equal(find(sheet, 'teach.record.' + id).title, words)
  let fitted = 0
  for (const key of ['hj-desk-near', 'hj-desk-far']) for (let i = 1; i <= 15; i++) fitted += w.vm.call('fits', key, i) ? 1 : 0
  assert.equal(fitted, 10)
  let near = 0
  for (let i = 1; i <= 5; i++) near += w.vm.call('fits', 'nm-bevans', i) ? 1 : 0
  assert.equal(near, 3)
})

await check('a line counts each take, drops one that is not the phrase, and stops when it has its number', async () => {
  const w = await world()
  w.act('teach.open')
  w.act('teach.record.hj-car')
  assert.deepEqual({ name: w.recording.name, mode: w.recording.mode }, { name: 'hj-car-01', mode: 'take' })
  w.say()
  assert.equal(text(w, 'teach.recording'), 'Listening. In the car: 1 of 15')
  w.say(0.1) // a knock
  assert.equal(text(w, 'teach.take.note'), 'That was too short: not counted.')
  assert.ok(!w.takes.has('hj-car-02'), 'and it is dropped')
  w.say(6) // two run together
  assert.match(text(w, 'teach.take.note'), /too long/)
  w.say()
  assert.equal(text(w, 'teach.take.note'), null)
  assert.equal(text(w, 'teach.recording'), 'Listening. In the car: 2 of 15')
  // The person stops, and comes back to it.
  w.act('teach.stop')
  assert.equal(w.recording, null)
  assert.ok(find(w.sheet(), 'teach.record.hj-car').title.endsWith('2 of 15'))
  w.act('teach.record.hj-car')
  w.say()
  // The last take was a cough: it goes, and the line carries on.
  w.act('teach.undo')
  assert.equal(text(w, 'teach.recording'), 'Listening. In the car: 2 of 15')
  assert.ok(w.recording, 'still recording')
  while (w.recording) w.say()
  assert.equal(text(w, 'teach.have.hj-car'), 'In the car: 15 of 15')
  assert.equal([...w.takes.keys()].filter(n => n.startsWith('hj-car-')).length, 15)
  assert.ok(w.haptics >= 15, 'each take that counted is felt')
  // A full line can lose its last take and have it said again.
  w.act('teach.again.hj-car')
  assert.ok(find(w.sheet(), 'teach.record.hj-car').title.endsWith('14 of 15'))
})

await check('a line with nothing said ends by itself, and says so', async () => {
  const w = await world()
  w.act('teach.open')
  w.act('teach.record.nm-devon')
  assert.equal(w.recording.wait, 45)
  const r = w.recording
  w.recording = null
  w.pending.push(() => w.vm.invoke(r.cb, { silent: true }))
  w.settle()
  assert.equal(text(w, 'teach.note'), 'Recording stopped: nothing was heard for 45 seconds. Tap it again to go on.')
  assert.equal(w.vm.call('state').rec ?? null, null)
})

await check('normal talk can be stopped part way and taken up again', async () => {
  const w = await world()
  w.act('teach.open')
  w.act('teach.record.talk')
  assert.deepEqual({ name: w.recording.name, mode: w.recording.mode, seconds: w.recording.seconds, part: w.recording.part },
    { name: 'talk-01', mode: 'stream', seconds: 60, part: 10 })
  w.settle(30)
  assert.equal(text(w, 'teach.recording'), 'Listening: 0:30 of 1:00')
  w.streamed = 30
  w.act('teach.stop')
  assert.ok(find(w.sheet(), 'teach.record.talk').title.endsWith('0:30 of 1:00'))
  w.act('teach.record.talk')
  assert.deepEqual({ name: w.recording.name, seconds: w.recording.seconds }, { name: 'talk-02', seconds: 30 })
})

await check('leaving the app ends a recording', async () => {
  const w = await world()
  w.act('teach.open')
  w.act('teach.record.hj-car')
  w.vm.call('on_lifecycle', 'background')
  w.settle()
  assert.equal(w.recording, null)
  assert.equal(w.vm.call('state').rec ?? null, null)
})

await check('Check learns from its part, hears only the rest, counts both rules, and keeps numbers but no sound', async () => {
  const w = await world()
  w.act('teach.open')
  w.first()
  assert.match(find(w.sheet(), 'teach.test').title, /^Check how well it works$/)
  // The recogniser's rule misses two of the person's own, and wakes on three near-misses.
  w.rule['hj-desk-near-01'] = false
  w.rule['hj-desk-near-03'] = false
  for (const n of ['nm-bevans-02', 'nm-bevans-04', 'nm-kevins-02']) w.rule[n] = true
  // The check also turns away one of the person's own that the rule heard.
  w.sound['hj-desk-far-01'] = 0.3
  // In the phone's voices, "Hey Gevans" wakes today; the check passes one of them.
  for (const v of [1, 2, 3]) w.rule[`syn-un-gevans-${v}`] = true
  w.sound['syn-un-gevans-2'] = 0.9
  w.act('teach.test')
  assert.equal(w.vm.call('state').run ?? null, null, 'finished')
  const fit = w.fits[0]
  assert.equal(fit.yes.length, 10)
  assert.ok(fit.yes.every(n => /^hj-desk-(near|far)-(02|05|08|11|14)$/.test(n)))
  // Three of each near-miss, six parts of talk, and the near-misses in three of the phone's voices.
  assert.equal(fit.no.length, 12 + 6 + 12)
  assert.ok(fit.no.every(n => !n.startsWith('syn-un-')), 'the unseen ones are never learned from')
  assert.equal(w.heard.length, 20 + 8 + 9)
  assert.ok(w.heard.every(n => !fit.yes.includes(n) && !fit.no.includes(n)), 'no take is both learned from and counted on')
  assert.equal(text(w, 'teach.result.caught'), 'Your “Hey Jevons” caught: 18 of 20 now, 17 of 20 with your voice check')
  assert.equal(text(w, 'teach.result.near'), 'Near-misses ignored: 5 of 8 now, 8 of 8 with your voice check')
  assert.equal(text(w, 'teach.result.unseen'), 'Other near-misses ignored, said by the phone\'s own voices: 6 of 9 now, 8 of 9 with your voice check')
  assert.match(text(w, 'teach.verdict'), /^Not ready to switch on: it would miss more of your “Hey Jevons”/)
  // No sound is left; each take's numbers and what today's rule made of it are.
  assert.equal(w.takes.size, 0, 'every recording was dropped once its numbers were made')
  const kept = w.kept()
  assert.equal(kept.length, 30 + 20 + 6 + 12 + 9)
  assert.ok(kept.every(k => k.numbers === 'N:' + k.name && k.voice_end === 16000))
  const heard = Object.fromEntries(kept.map(k => [k.name, k.heard]))
  assert.deepEqual([heard['hj-desk-near-01'], heard['hj-desk-near-04'], heard['hj-desk-near-02'], heard['nm-bevans-02'], heard['nm-bevans-01'], heard['talk-01-000']],
    [0, 1, -1, 1, -1, -1])
  assert.equal(w.recalls.length, 0, 'numbers the host made itself are not sent back to it')
  // The fit is kept as numbers, not in use.
  const row = w.row()
  assert.deepEqual([row.phrase, row.weights, row.bias, row.threshold, row.span, row.dim, row.enabled], ['hey jevons', 'AAAA', -1.5, LINE, 6, 96, 0])
  assert.equal(JSON.parse(row.tested).passes, undefined, 'only the evidence is stored')
  const toggle = find(w.sheet(), 'teach.check')
  assert.deepEqual([toggle.value, toggle.disabled], [false, true])
  // A tap that got through anyway changes nothing.
  w.act('teach.check', true)
  assert.equal(w.row().enabled, 0)
  assert.equal(w.check ?? null, null)
  assert.equal(w.vm.call('summary'), 'Your voice check is off')
})

await check('another place on another day adds to what was learned, with the app restarted between', async () => {
  const facts = deviceFacts()
  const a = await world({ facts })
  a.act('teach.open')
  a.first()
  a.act('teach.test')
  assert.equal(a.fits[0].yes.length, 10)
  // The app is closed: the host's memory is gone, the database is not.
  const b = await world({ facts })
  b.act('teach.open')
  assert.equal(text(b, 'teach.have.hj-desk-near'), 'Phone within reach: 15 of 15')
  assert.equal(text(b, 'teach.have.talk'), 'Normal talk: 1:00')
  assert.equal(text(b, 'teach.result.caught'), 'Your “Hey Jevons” caught: 20 of 20 now, 20 of 20 with your voice check')
  b.sitting(['hj-car'])
  b.act('teach.test')
  assert.equal(b.vm.call('state').run ?? null, null, 'finished')
  assert.equal(b.recalls.length, 30 + 20 + 6 + 12 + 9, 'the host is given back the numbers kept before')
  assert.equal(b.fits[0].yes.length, 15)
  assert.deepEqual(b.heard.sort(), [1, 3, 4, 6, 7, 9, 10, 12, 13, 15].map(i => `hj-car-${String(i).padStart(2, '0')}`), 'only the new recordings are played')
  assert.equal(text(b, 'teach.result.caught'), 'Your “Hey Jevons” caught: 30 of 30 now, 30 of 30 with your voice check')
  // A second check in the same run of the app sends nothing back again.
  b.act('teach.test')
  assert.equal(b.recalls.length, 77)
})

await check('recordings not yet checked are said to be waiting, and are gone if the app closes first', async () => {
  const facts = deviceFacts()
  const a = await world({ facts })
  a.act('teach.open')
  a.sitting(['nm-devon'])
  assert.match(find(a.sheet(), 'teach.test') ? JSON.stringify(a.sheet()) : '', /5 recordings are waiting to be checked\. They are lost if the app closes first\./)
  const b = await world({ facts })
  b.act('teach.open')
  assert.equal(find(b.sheet(), 'teach.record.nm-devon').title, '“Hey Devon”: 0 of 5')
  assert.equal(b.kept().length, 0)
})

await check('the reopened teaching sheet never repeats a recording, a check or a forget action', async () => {
  const first = await world()
  first.act('teach.open')
  first.act('teach.record.hj-desk-near')
  assert.equal(first.vm.call('view_fact'), 'teach:recording')

  const reopened = await world({ facts: first.facts })
  assert.equal(reopened.vm.call('restore_view', first.vm.call('view_fact')), true)
  reopened.settle()
  assert.match(text(reopened, 'teach.note'), /Recording was interrupted/)
  assert.equal(reopened.calls.includes('record'), false)
  reopened.vm.call('restore_view', 'teach:checking')
  reopened.settle()
  assert.match(text(reopened, 'teach.note'), /The check was interrupted/)
  assert.equal(reopened.calls.includes('fit'), false)
  reopened.vm.call('restore_view', 'teach:forget')
  reopened.settle()
  assert.ok(find(reopened.sheet(), 'teach.delete.sure'))
  assert.equal(reopened.calls.includes('delete'), false)
  first.vm.close()
  reopened.vm.close()
})

await check('counts that pass let the person switch the check on, and off; every wake turned away is counted', async () => {
  const w = await world()
  w.act('teach.open')
  w.first()
  for (const n of ['nm-bevans-02', 'nm-kevins-04']) w.rule[n] = true
  for (const v of [1, 2, 3]) w.rule[`syn-un-seven-${v}`] = true
  w.act('teach.test')
  assert.equal(text(w, 'teach.result.caught'), 'Your “Hey Jevons” caught: 20 of 20 now, 20 of 20 with your voice check')
  assert.equal(text(w, 'teach.result.near'), 'Near-misses ignored: 6 of 8 now, 8 of 8 with your voice check')
  assert.equal(text(w, 'teach.verdict'), 'On these recordings, the check prevented false wakes without missing any more “Hey Jevons”.')
  assert.equal(w.check ?? null, null, 'passing does not switch it on')
  assert.equal(w.vm.call('summary'), 'Your voice check is ready, and off')
  assert.deepEqual([find(w.sheet(), 'teach.check').value, find(w.sheet(), 'teach.check').disabled], [false, false])
  w.act('teach.check', true)
  assert.deepEqual({ on: w.check.on, phrase: w.check.phrase, weights: w.check.model.weights, threshold: w.check.model.threshold },
    { on: true, phrase: 'wake', weights: 'AAAA', threshold: LINE })
  assert.equal(w.row().enabled, 1)
  assert.equal(text(w, 'teach.rejected'), 'No wake blocked yet.')
  assert.equal(w.vm.call('summary'), 'Your voice check is on')
  // The host turns two away while the app is behind, then says so.
  w.counted = { rejected: 2, passed: 5, rejected_at: Date.UTC(2026, 11, 20, 3) }
  w.vm.call('on_takes', {})
  assert.equal(w.row().rejected, 2)
  assert.match(text(w, 'teach.rejected'), /^2 wakes blocked, the last on 2026-12-20\.$/)
  assert.equal(w.vm.call('row').title, 'Your voice check is on: 2 wakes blocked  ›')
  // The count outlives the process: a new one starts from the row.
  w.counted = { rejected: 1, passed: 0, rejected_at: Date.UTC(2026, 11, 21, 3) }
  w.vm.call('summary')
  assert.equal(w.row().rejected, 3)
  // A check that could not run is said, with what happened instead.
  w.problem = 'the check took too long'
  assert.match(text(w, 'teach.problem'), /could not run \(the check took too long\), so the phone woke as it does without it/)
  w.act('teach.check', false)
  assert.equal(w.check, null)
  assert.equal(w.row().enabled, 0)
  assert.deepEqual(w.checks.at(-1), { off: true })
  // Switching it on again counts from nothing.
  w.act('teach.check', true)
  assert.equal(w.row().rejected, 0)
  // A new fit is not in use until it is switched on again.
  w.act('teach.test')
  assert.equal(w.row().enabled, 0)
  assert.equal(w.check, null)
})

await check('a host that will not take the model leaves the check off and says so', async () => {
  const w = await world()
  w.act('teach.open')
  w.first()
  w.rule['nm-devon-02'] = true
  w.act('teach.test')
  w.refuse = true
  w.act('teach.check', true)
  assert.equal(w.row().enabled, 0)
  assert.equal(find(w.sheet(), 'teach.check').value, false)
})

await check('Check needs the listening on, and a fit that fails says why', async () => {
  const w = await world()
  w.act('teach.open')
  assert.equal(find(w.sheet(), 'teach.test').disabled, true, 'nothing to check yet')
  w.first()
  w.listening = false
  w.act('teach.test')
  assert.equal(text(w, 'teach.note'), 'Switch on “Always listen” in Settings first: the check uses the same listening.')
  assert.equal(w.row() ?? null, null, 'no fit is kept from a check that did not finish')
  assert.ok(w.takes.has('hj-desk-near-01'), 'and the recording it stopped at is still held')
  w.listening = true
  w.unfit = true
  w.act('teach.test')
  assert.equal(text(w, 'teach.note'), 'Your voice could not be learned: fewer than three takes of the phrase.')
})

await check('starting again asks first, then forgets the numbers, the check and its switch', async () => {
  const w = await world()
  w.act('teach.open')
  w.first()
  w.rule['nm-devon-02'] = true
  w.act('teach.test')
  w.act('teach.check', true)
  assert.ok(w.check)
  w.act('teach.delete')
  assert.match(text(w, 'teach.delete.ask'), /^Forget everything Jevons learned about your voice\?/)
  w.act('teach.delete.not')
  assert.equal(w.kept().length, 77)
  w.act('teach.delete')
  w.act('teach.delete.sure')
  assert.equal(w.kept().length, 0)
  assert.equal(w.numbers.size, 0, 'the host forgets them too')
  assert.equal(w.check, null, 'the wake path is as shipped')
  assert.deepEqual([w.row().weights, w.row().enabled, w.row().tested], ['', 0, ''])
  assert.equal(find(w.sheet(), 'teach.record.hj-desk-near').title, 'Phone within reach: 0 of 15')
  assert.equal(find(w.sheet(), 'teach.check'), null)
  assert.equal(w.vm.call('summary'), 'Teach it your voice')
})

await check('insufficient or unchanged evidence cannot pass, even after a stale enabled row is restored', async () => {
  const facts = deviceFacts()
  const w = await world({ facts })
  w.act('teach.open')
  w.first()
  w.act('teach.test')
  assert.match(text(w, 'teach.verdict'), /no difference/)
  const original = JSON.parse(w.row().tested)
  for (const [caught, near, falseWakes, reason] of [
    [0, 8, 1, /caught only.*microphone/], [9, 8, 1, /caught only.*microphone/],
    [20, 0, 0, /near-misses/], [20, 3, 1, /near-misses/], [20, 8, 0, /no difference/],
    [10, 4, 1, null],
  ]) {
    const t = structuredClone(original)
    t.passes = true // an old app's verdict
    t.today.missed = t.check.missed = t.held - caught
    t.held_near = near
    t.today.near = falseWakes
    facts.db.prepare('UPDATE voice_check SET enabled = 1, tested = ?').run(JSON.stringify(t))
    const b = await world({ facts })
    b.act('teach.open')
    b.vm.call('sync')
    assert.equal(!!b.check, !reason)
    assert.equal(find(b.sheet(), 'teach.check').value, !reason)
    assert.equal(find(b.sheet(), 'teach.check').disabled, !!reason)
    assert.equal(b.row().enabled, Number(!reason))
    if (reason) {
      assert.match(text(b, 'teach.verdict'), reason)
      b.act('teach.check', true)
      assert.equal(!!b.check, false)
    }
  }
  facts.db.exec("UPDATE voice_check SET enabled = 1, tested = '{}'")
  const b = await world({ facts })
  b.act('teach.open')
  assert.equal(find(b.sheet(), 'teach.check'), null)
  assert.equal(b.row().enabled, 0)
})

await check('a recogniser failure keeps the take for retry and produces no verdict', async () => {
  const w = await world()
  w.act('teach.open')
  w.first()
  w.hearError = 'the recogniser did not answer'
  w.act('teach.test')
  assert.match(text(w, 'teach.note'), /recogniser did not answer/)
  assert.equal(w.row() ?? null, null)
  assert.ok(w.takes.has('hj-desk-near-01'))
  w.hearError = null
  w.act('teach.test')
  assert.ok(w.row().tested)
})

if (failures) process.exit(1)
