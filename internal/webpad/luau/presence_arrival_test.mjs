// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// A card that waits for the owner to be somewhere comes back to them when they
// are (topics.luau, "Arrivals"). The owner, 2026-12-25: "Locking the Mac
// dismisses the card. But apparently it's supposed to bring the card back when
// I unlock it, and I haven't seen that happen once yet." The rows are the ones
// the service gives a pad from the presence facts themselves
// (testdata/presence-arrival.json, held to the service by
// TestPresenceArrivalRowsGivenToAPad); the whole app runs over them here.

import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'
import { conversationReplica, deviceFacts } from './replica.mjs'

const dir = new URL('../../padmod/bundle/', import.meta.url)
const bundle = Object.fromEntries(readdirSync(dir).filter((f) => f.endsWith('.luau'))
  .map((f) => [f.slice(0, -5), readFileSync(new URL(f, dir), 'utf8')]))
bundle.exchange = 'return { request = host.request, flush = function() end }'

const sql = (name) => readFileSync(new URL('../../service/' + name, import.meta.url), 'utf8')
const golden = JSON.parse(sql('testdata/presence-arrival.json'))
const names = ['request', 'request_id', 'refresh', 'after', 'cancel', 'invalidate', 'event', 'keyboard', 'viewport', 'pan', 'pref', 'set_pref', 'now', 'log', 'connection', 'screen', 'measure_text', 'measure', 'field', 'watch', 'open', 'can_open', 'journal', 'set_journal', 'facts', 'permission', 'haptic', 'pad_state', 'chat_info', 'chat_query', 'device_schema', 'device_exec', 'device_query', 'play_audio']

// One Fold, from its app starting.
// width is the screen's: the strip draws only the chips that fit.
async function fold(width = 420) {
  let clock = Math.floor(Date.now() / 1000) * 1000
  Date.now = () => clock
  const chat = new DatabaseSync(':memory:')
  for (const name of ['topic_identity', 'topic', 'topic_source', 'topic_selected', 'topic_choice', 'terminal_block', 'terminal_command', 'specialist_thread', 'remembered', 'open_request', 'command_note_shared',
    'machine_status', 'machine_metric', 'machine_workload', 'machine_incident', 'machine_sample']) {
    chat.exec(sql('chat.sql').match(new RegExp(`CREATE TABLE ${name} \\([\\s\\S]*?\\);\\n`))[0])
  }
  chat.exec(sql('hold.sql'))
  chat.exec(sql('presence.sql'))
  chat.exec("INSERT INTO terminal_command (topic_id, part, n, hash, done) VALUES ('try-cmd', '', 1, 'h', 0)")
  const conversation = conversationReplica(undefined, { db: chat })
  const facts = deviceFacts(undefined)
  const prefs = {}
  const host = (name, args) => {
    switch (name) {
      case 'chat_info': return { state: 'live', seq: 1 }
      case 'chat_query': try { return chat.prepare(args[0]).all(...(Array.isArray(args[1]) ? args[1] : [])).map((r) => ({ ...r })) } catch { return facts.host.chat_query(...args) }
      case 'now': return Date.now() / 1000
      case 'viewport': return { scale: 1, rotation: 0, x: 0, y: 0, width, height: 900 }
      case 'screen': return { width, height: 900, safe: { top: 24, leading: 0, bottom: 20, trailing: 0 } }
      case 'connection': return { url: 'https://example.invalid', failed: false, has_token: false, has_pad_token: true }
      case 'measure_text': return { width: String(args[0]).length * 8, height: 19 }
      case 'request_id': return 'r' + Math.random().toString(16).slice(2)
      case 'after': return 1
      case 'pref': return prefs[args[0]] ?? null
      case 'set_pref': prefs[args[0]] = args[1]; return null
      case 'pad_state': return true
      default: return name in facts.host ? facts.host[name](...args) : null
    }
  }
  conversation.set({ configured: true, thread_id: 'scratch', title: 'Jevons', running: false, edits: true, messages: [{ id: 'm1', position: 1, from: 'agent', text: 'Morning.' }] })

  // A time in the golden rows ("time:3") is when this pad first heard of it.
  const times = new Map()
  let load = 0
  let picked = "", pickedAt = 0
  // The rows of one stage reach the pad. selected, when given, is the choice
  // the service holds in place of the golden's; old dates its new times in
  // the past, as a pad that was not running finds them.
  const rows = (name, { selected, old = 0, again = false, prepare } = {}) => {
    const stage = golden.find((s) => s.name === name)
    assert.ok(stage, `no stage ${name}`)
    // Later than any choice made so far.
    clock += 1000
    load++
    if (selected !== undefined && selected !== picked) { picked = selected; pickedAt = clock - 1000 }
    const at = (v) => {
      if (typeof v !== 'string' || !v.startsWith('time:')) return v
      if (again && v === `time:${golden.indexOf(stage) + 1}`) { times.delete(v); again = false }
      // Later stages' times are later, however they are dated.
      if (!times.has(v)) times.set(v, clock - old + Number(v.slice(5)))
      return times.get(v)
    }
    for (const [table, list] of Object.entries(stage.tables)) {
      chat.exec(`DELETE FROM ${table}`)
      for (let row of list ?? []) {
        if (table === 'presence') row = { ...row, expires: clock + 180_000 }
        if (table === 'topic_source') row = { ...row, version: `${row.version}#${load}` }
        if (table === 'topic_selected' && selected !== undefined) row = { pk: 1, topic_id: selected, at: selected ? pickedAt : 0, device_id: selected ? 'fold' : '', cleared_by: '', how: selected ? 'tap' : '' }
        if (table === 'topic') chat.prepare('INSERT OR IGNORE INTO topic_identity (id) VALUES (?)').run(row.id)
        const columns = Object.keys(row)
        chat.prepare(`INSERT INTO ${table} (${columns.join(',')}) VALUES (${columns.map(() => '?').join(',')})`).run(...columns.map((c) => at(row[c])))
      }
    }
    prepare?.(chat)
    vm.call('on_chat', { state: 'live' })
    vm.call('view')
    vm.call('view')
  }
  const vm = await createVM({ hostNames: names, host, variant: 'wasm' })
  vm.load(bundle, 'jevons')
  vm.call('init', { pad_id: 'fold', platform: 'android', device_name: 'Fold', capabilities: { chat_replica: true, speech: true, speech_on_device: true, speak: true } })
  vm.call('on_status', { state: 'connected' })

  const nodes = (root) => {
    const out = []
    const walk = (n) => {
      if (!n || typeof n !== 'object') return
      if (!Array.isArray(n)) out.push(n)
      Object.values(n).forEach((v) => typeof v === 'object' && walk(v))
    }
    walk(root)
    return out
  }
  return {
    rows,
    refuseAnswer: () => {
      const message = facts.db.prepare('SELECT pk, id FROM owner_message').get()
      assert.ok(message, 'the answer was sent')
      conversation.refuse(message.pk, message.id, 'The answer could not be sent.')
      vm.call('on_chat', { state: 'live' })
      vm.call('view')
    },
    // The service's word that a topic's command has been run.
    run: (topic) => {
      chat.prepare(`INSERT INTO terminal_block (topic_id, part, n, text, hash, run, done) VALUES (?, '', 1, 'echo hi', 'h', 1, 1)`).run(topic)
      chat.prepare("UPDATE terminal_command SET done=1 WHERE topic_id=?").run(topic)
      vm.call('on_chat', { state: 'live' })
      vm.call('view')
    },
    edit: (sql, ...args) => {
      chat.prepare(sql).run(...args)
      vm.call('on_chat', { state: 'live' })
      vm.call('view')
    },
    act: (id, value = null) => { vm.call('on_action', id, value); vm.call('view') },
    selected: () => vm.call('save').chat.topics.selected?.id ?? null,
    advance: (ms) => { clock += ms },
    // The card on the screen, by its topic's id: null when none is up.
    up: () => {
      const t = vm.call('save').chat.topics
      return t.selected && t.card !== false ? t.selected.id : null
    },
    // The strip's chips, front first.
    strip: () => [...new Set(nodes(vm.call('view')).map((n) => n.on_tap === true && n.on_long_press === true && typeof n.id === 'string' && n.id.match(/^topics\.pick\.(.+)$/)?.[1]).filter(Boolean))],
    after: () => nodes(vm.call('view')).map((n) => n.id?.match(/^topics\.afterpick\.([^ ]+) /)?.[1]).filter(Boolean),
    texts: () => nodes(vm.call('view')).filter((n) => typeof n.text === 'string').map((n) => n.text),
  }
}

let failures = 0
async function check(name, fn) {
  try { await fn(); console.log(`ok    ${name}`) } catch (e) {
    failures++
    console.log(`FAIL  ${name}\n      ${e && e.stack ? e.stack.split('\n').slice(0, 8).join('\n      ') : e}`)
  }
}

await check('the card the owner had open goes on lock, nothing comes up in its place, and unlock brings it back', async () => {
  const p = await fold()
  p.rows('at the desk')
  assert.equal(p.up(), 'at-mac')
  p.rows('locked')
  assert.equal(p.up(), null, 'locking brought up another card')
  p.rows('unlocked')
  assert.equal(p.up(), 'at-mac')
  assert.ok(p.texts().some((t) => t === 'Here because you\'re at the Mac'), 'it does not say why it is here')
  assert.deepEqual(p.strip().slice(0, 2), ['at-mac', 'mac-notes'], 'the cards that came back are not at the front')
})

await check('a card the owner had put away is up again when they are back', async () => {
  const p = await fold()
  p.rows('at the desk')
  p.act('topics.pick.at-mac')
  assert.equal(p.up(), null, 'a second tap puts it away')
  p.rows('locked')
  p.rows('unlocked')
  assert.equal(p.up(), 'at-mac')
})

await check('a card that waited for the owner comes up over one that opened itself', async () => {
  const p = await fold()
  p.rows('at the desk', { selected: '' })
  assert.equal(p.up(), 'tarnby', 'the question that waits opens by itself')
  p.rows('locked', { selected: '' })
  assert.equal(p.up(), 'tarnby')
  p.rows('unlocked', { selected: '' })
  assert.equal(p.up(), 'at-mac')
  // And it stays up through later syncs, though it asks nothing.
  p.rows('unlocked', { selected: '' })
  assert.equal(p.up(), 'at-mac')
})

await check('getting in the car brings up the card for the car, every time', async () => {
  const p = await fold()
  p.rows('at the desk', { selected: '' })
  p.rows('in the car', { selected: '' })
  assert.equal(p.up(), 'car-screen')
  assert.equal(p.strip()[0], 'car-screen')
  p.rows('out of the car', { selected: '' })
  assert.equal(p.up(), null, 'leaving the car brought up another card')
  p.rows('in the car', { selected: '', again: true })
  assert.equal(p.up(), 'car-screen')
})

await check('a card the owner opened themselves is not taken from them: the one that came back is beside it', async () => {
  const p = await fold()
  p.rows('at the desk', { selected: 'tarnby' })
  p.rows('locked', { selected: 'tarnby' })
  p.rows('unlocked', { selected: 'tarnby' })
  assert.equal(p.up(), 'tarnby')
  assert.deepEqual(p.strip().slice(0, 2), ['tarnby', 'at-mac'])
})

await check('after a quiet spell at the Mac the card is at the front, and nothing pops up', async () => {
  const p = await fold()
  p.rows('at the desk', { selected: '' })
  p.rows('quiet', { selected: '' })
  assert.equal(p.up(), 'tarnby')
  p.rows('back from quiet', { selected: '' })
  assert.equal(p.up(), 'tarnby')
  assert.equal(p.strip()[1], 'mac-notes')
})

// The cards for where the owner is stand at the front while they are there
// ("Can we auto-advance cards that are relevant to when I'm at the Mac?").
const before = (strip, a, b) => strip.indexOf(a) >= 0 && strip.indexOf(a) < strip.indexOf(b)

await check('at the Mac the tagged cards and the one with a command are ahead of the rest, and drop back on leaving', async () => {
  const p = await fold(2400)
  p.rows('at the desk', { selected: '' })
  let strip = p.strip()
  for (const id of ['at-mac', 'mac-notes', 'try-cmd']) assert.ok(before(strip, id, 'lunch'), `${id} is behind: ${strip}`)
  assert.ok(!strip.includes('car-screen'), 'a card for the car is up outside it')
  p.rows('locked', { selected: '' })
  strip = p.strip()
  assert.ok(before(strip, 'lunch', 'try-cmd'), `the command card did not drop back: ${strip}`)
  assert.ok(!strip.includes('mac-notes'), 'a card waiting for the Mac is still up')
  p.rows('unlocked', { selected: '' })
  assert.ok(before(p.strip(), 'try-cmd', 'lunch'), 'it did not come forward again')
})

await check('they stay forward after the owner picks another card, which keeps the first place', async () => {
  const p = await fold(2400)
  p.rows('at the desk', { selected: '' })
  p.act('topics.pick.lunch')
  let strip = p.strip()
  assert.equal(strip[0], 'lunch', `the card picked by hand was overridden: ${strip}`)
  assert.equal(p.up(), 'lunch')
  p.act('topics.pick.lunch')
  strip = p.strip()
  for (const id of ['at-mac', 'mac-notes', 'try-cmd']) assert.ok(before(strip, id, 'lunch'), `${id} fell back after a pick: ${strip}`)
})

await check('a command that has been run no longer brings its card forward', async () => {
  const p = await fold(2400)
  p.rows('at the desk', { selected: '' })
  p.run('try-cmd')
  const strip = p.strip()
  assert.ok(before(strip, 'lunch', 'try-cmd'), `a finished command is still forward: ${strip}`)
})

await check('a waiting command can move its chip without jumping the queue of waiting questions', async () => {
  const p = await fold(2400)
  p.rows('at the desk', { selected: '', prepare: (chat) => {
    chat.exec("UPDATE topic SET state='waiting_on_owner', ask='Run it?', ask_hash='cmd' WHERE id='try-cmd'")
  } })
  assert.equal(p.up(), 'tarnby')
  assert.ok(before(p.strip(), 'try-cmd', 'lunch'))
})

await check('an arrival leaves a hidden hand-selected card selected', async () => {
  const p = await fold(2400)
  p.rows('locked', { selected: 'tarnby' })
  p.act('topics.card.dismiss')
  assert.equal(p.up(), null)
  p.rows('unlocked', { selected: 'tarnby' })
  assert.equal(p.up(), null)
  assert.equal(p.selected(), 'tarnby')
})

await check('a failed answer leaves its hand-selected card selected while typing and across an arrival', async () => {
  const p = await fold(2400)
  p.rows('locked', { selected: 'tarnby', prepare: (chat) => {
    chat.prepare("UPDATE topic SET state='waiting_on_owner', asks=? WHERE id='tarnby'").run(JSON.stringify([
      { id: 'q1', ask: 'How did it go?', ask_hash: 'q1h', options: [{ label: 'Ready', send: 'Ready.' }] },
      { id: 'q2', ask: 'Anything else?', ask_hash: 'q2h' },
    ]))
  } })
  p.act('topics.ask.tarnby#q1#0#1')
  p.refuseAnswer()
  assert.equal(p.up(), 'tarnby')
  p.act('chat.draft.focus')
  assert.equal(p.up(), 'tarnby', 'typing does not hide the hand-selected card')
  p.act('topics.card.dismiss')
  p.rows('unlocked', { selected: 'tarnby' })
  assert.equal(p.up(), null)
  assert.equal(p.selected(), 'tarnby')
})

for (const [question, action, asks] of [
  ['only question', 'topics.option.tarnby#1', null],
  ['last question', 'topics.ask.tarnby#q2#0#1', [
    { id: 'q1', ask: 'How did it go?', ask_hash: 'q1h', answer: 'Done' },
    { id: 'q2', ask: 'Anything else?', ask_hash: 'q2h', options: [{ label: 'Ready', send: 'Ready.' }] },
  ]],
]) {
  for (const first of ['message box', 'list refresh', 'Mac unlock']) {
    await check(`refusing the ${question} keeps its card through the ${first} and subsequent updates`, async () => {
      const p = await fold(2400)
      const prepare = (chat) => {
        if (asks) chat.prepare("UPDATE topic SET asks=? WHERE id='tarnby'").run(JSON.stringify(asks))
      }
      p.rows('locked', { selected: 'tarnby', prepare })
      assert.equal(p.up(), 'tarnby')
      p.act(action)
      assert.equal(p.up(), null, 'the last answer closes the card')
      p.refuseAnswer()
      assert.equal(p.up(), 'tarnby', 'the refusal reopens the card')
      const checks = {
        'message box': () => p.act('chat.draft.focus'),
        'list refresh': () => p.edit("UPDATE topic_source SET version='unrelated list refresh'"),
        'Mac unlock': () => p.rows('unlocked', { selected: '', prepare }),
      }
      for (const step of [first, ...Object.keys(checks).filter((step) => step !== first)]) {
        checks[step]()
        assert.equal(p.up(), 'tarnby', step)
      }
    })
  }
}

await check('refusing the last answer leaves a newer shared choice in place', async () => {
  const p = await fold(2400)
  p.rows('locked', { selected: 'tarnby' })
  p.act('topics.option.tarnby#1')
  assert.equal(p.up(), null)
  p.rows('locked', { selected: 'lunch' })
  p.refuseAnswer()
  assert.equal(p.up(), 'lunch')
  p.rows('unlocked', { selected: 'lunch' })
  assert.equal(p.up(), 'lunch')
})

await check('snooze choices keep their ordinary order when a command chip moves forward', async () => {
  const p = await fold(2400)
  p.rows('at the desk', { selected: '' })
  p.act('topics.pick.at-mac')
  p.act('topics.when.at-mac')
  p.act('topics.after.at-mac')
  assert.ok(before(p.strip(), 'try-cmd', 'lunch'))
  assert.ok(before(p.after(), 'lunch', 'try-cmd'))
})

await check('presence can change during a chip press without moving the hit target', async () => {
  const p = await fold(2400)
  p.rows('at the desk', { selected: '' })
  const down = p.strip()
  p.act('topics.pick.lunch.press', true)
  p.rows('locked', { selected: '' })
  assert.deepEqual(p.strip().filter((id) => ['lunch', 'try-cmd'].includes(id)), down.filter((id) => ['lunch', 'try-cmd'].includes(id)))
  p.act('topics.pick.lunch.press', false)
  assert.ok(before(p.strip(), 'lunch', 'try-cmd'))
  p.act('topics.pick.lunch')
  assert.equal(p.up(), 'lunch')
})

await check('a transcript next to a finished shell block does not count as another command', async () => {
  const p = await fold(2400)
  p.rows('at the desk', { selected: '' })
  p.run('try-cmd')
  p.edit("INSERT INTO terminal_block (topic_id, part, n, text, hash, run, done) VALUES ('try-cmd', '', 2, 'a log line', 'log', 0, 0)")
  assert.ok(before(p.strip(), 'lunch', 'try-cmd'))
})

await check('an answered question does not promote its command while its sibling still asks', async () => {
  const p = await fold(2400)
  p.rows('at the desk', { selected: 'tarnby' })
  p.edit("DELETE FROM terminal_command WHERE topic_id='try-cmd'")
  p.edit("INSERT INTO terminal_command (topic_id, part, n, hash, done) VALUES ('try-cmd', 'q1', 1, 'h', 0)")
  p.edit("UPDATE topic SET detail='', state='waiting_on_owner', asks=? WHERE id='try-cmd'", JSON.stringify([
    { id: 'q1', ask: 'About the command?', ask_hash: 'q1h', answer: 'Done', detail: '~~~sh\necho hi\n~~~'.replaceAll('~', String.fromCharCode(96)) },
    { id: 'q2', ask: 'About the window?', ask_hash: 'q2h' },
  ]))
  p.edit("UPDATE topic_source SET version='sibling is still asking'")
  assert.ok(before(p.strip(), 'mac-notes', 'try-cmd'))
})

await check('a disconnected replica stops promoting commands when its last Mac lease expires', async () => {
  const p = await fold(2400)
  p.rows('at the desk', { selected: '' })
  assert.ok(before(p.strip(), 'try-cmd', 'lunch'))
  p.advance(181_000)
  assert.ok(before(p.strip(), 'lunch', 'try-cmd'))
})

await check('quiet and then locked is a departure: the card comes up on the way back', async () => {
  const p = await fold()
  p.rows('at the desk', { selected: '' })
  p.rows('quiet again', { selected: '' })
  p.rows('quiet, then locked', { selected: '' })
  p.rows('back after the lock', { selected: '' })
  assert.equal(p.up(), 'at-mac')
})

await check('once the owner has closed or left the card that came back, later syncs leave it', async () => {
  const p = await fold()
  p.rows('at the desk', { selected: '' })
  p.rows('locked', { selected: '' })
  p.rows('unlocked', { selected: '' })
  p.act('topics.clear')
  p.rows('unlocked', { selected: '' })
  assert.equal(p.up(), null)
  p.act('topics.pick.lunch')
  p.rows('unlocked', { selected: '' })
  assert.equal(p.up(), 'lunch')
  assert.equal(p.strip()[0], 'lunch')
})

await check('an arrival long past is at the front of the strip and pops nothing up', async () => {
  const p = await fold()
  p.rows('unlocked', { selected: '', old: 3600_000 })
  assert.equal(p.up(), 'tarnby')
  assert.equal(p.strip()[1], 'at-mac')
})

process.exit(failures ? 1 : 0)
