// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// A reply that names a card brings the card with it (the owner, 2026-12-24:
// "it did reach it, but it's buried way down in the list. It should have come
// to the surface as part of your response"): the card is drawn under the
// reply with its ask, commands and answers, and its chip is at the front of
// the topic bar. A topic that newly asks joins the front of those waiting,
// and nothing moves what the owner opened by hand.

import assert from 'node:assert/strict'
import { readFileSync, readdirSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'
import { conversationReplica, deviceFacts } from './replica.mjs'

const dir = new URL('../../padmod/bundle/', import.meta.url)
const bundle = Object.fromEntries(readdirSync(dir).filter((f) => f.endsWith('.luau'))
  .map((f) => [f.slice(0, -5), readFileSync(new URL(f, dir), 'utf8')]))
bundle.exchange = 'return { request = host.request, flush = function() end }'

const ddl = readFileSync(new URL('../../service/chat.sql', import.meta.url), 'utf8')
const chat = new DatabaseSync(':memory:')
for (const name of ['topic_identity', 'topic', 'topic_source', 'topic_selected', 'topic_choice', 'terminal_block', 'specialist_thread', 'remembered']) {
  chat.exec(ddl.match(new RegExp(`CREATE TABLE ${name} \\([\\s\\S]*?\\);\\n`))[0])
}
const conversation = conversationReplica(undefined, { db: chat })

const DETAIL = 'Each step is one tap.\n\nSign in to Drive:\n\n```sh run\nrclone config\n```\n\nThen start:\n\n```sh run\nlaunchctl kickstart it\n```\n\nThe first copy takes an hour.\n\n- It runs nightly.\n- The last line of a long detail.\n'
const older = Array.from({ length: 30 }, (_, i) => ({ id: `old-${i}`, title: `An older question number ${i}`, ask: `Older ask ${i}?` }))
const drive = { id: 'drive', title: 'Off-site backup to Google Drive', ask: 'Run the steps at the Mac?', detail: DETAIL, options: [{ label: 'Done', send: 'Drive: done' }, { label: 'Not now', send: 'Drive: not now' }] }
let version = 0
function topics(list) {
  version++
  chat.exec('DELETE FROM topic')
  list.forEach((t, i) => {
    chat.prepare('INSERT OR IGNORE INTO topic_identity (id) VALUES (?)').run(t.id)
    chat.prepare(`INSERT INTO topic (id, ord, badge, title, state, summary, ask, ask_hash, options, detail, answered_hash, snoozed_until, icon, links, asks, thread, repo, push_key, needs, fallback, secret)
      VALUES (?, ?, '', ?, 'waiting_on_owner', '', ?, ?, ?, ?, '', 0, '', '[]', 'null', '', '', '', '', 'null', 'null')`)
      .run(t.id, i, t.title, t.ask, 'h-' + t.id, JSON.stringify(t.options ?? []), t.detail ?? '')
  })
  chat.prepare(`INSERT INTO topic_source (pk, configured, version, error, snooze_options, focus, icons, links) VALUES (1, 1, ?, '', '[]', '', '{}', '{}')
    ON CONFLICT(pk) DO UPDATE SET version = excluded.version`).run('v' + version)
}
chat.prepare("INSERT INTO topic_selected (pk, topic_id, at, device_id, cleared_by, how) VALUES (1, '', 0, '', '', '')").run()
for (const [n, text] of drive.detail.match(/```sh run\n.*\n```/g).entries()) {
  chat.prepare('INSERT INTO terminal_block (topic_id, part, n, text, hash, run) VALUES (?, ?, ?, ?, ?, 0)')
    .run('drive', '', n + 1, text.split('\n')[1], 'hash' + n)
}

const facts = deviceFacts(undefined)
const requests = []
const callbacks = []
const state = { prefs: {}, width: 1200 }

// A deterministic host for this layout contract. The emulator checks the
// same cases with the Android renderer and its actual fonts.
function intrinsicWidth(node) {
  assert.notEqual(node.max_width, 'infinity', 'measure without width-filling frames')
  const padding = Array.isArray(node.padding) ? node.padding[1] ?? 0 : node.padding ?? 0
  const children = (node.children ?? []).map(intrinsicWidth)
  if (node.type === 'hstack') {
    return 2 * padding + children.reduce((sum, width) => sum + width, 0)
      + (node.spacing ?? 0) * Math.max(0, children.length - 1)
  }
  return 2 * padding + Math.max(0, ...children, node.text?.length * 8 || 0,
    node.content ? intrinsicWidth(node.content) : 0)
}
const host = (name, args) => {
  switch (name) {
    case 'chat_info': return { state: 'live', seq: 1 }
    case 'chat_query': try { return chat.prepare(args[0]).all(...(Array.isArray(args[1]) ? args[1] : [])).map((r) => ({ ...r })) } catch { return facts.host.chat_query(...args) }
    case 'now': return Date.now() / 1000
    case 'viewport': return { scale: 1, rotation: 0, x: 0, y: 0, width: state.width, height: 900 }
    case 'screen': return { width: state.width, height: 900, safe: { top: 24, leading: 0, bottom: 20, trailing: 0 } }
    case 'connection': return { url: 'https://example.invalid', failed: false, has_token: false, has_pad_token: true }
    case 'measure_text': return { width: String(args[0]).length * 8, height: 19 }
    case 'measure': return args[0].id || args[0].max_width ? null : { width: intrinsicWidth(args[0]) }
    case 'request': requests.push(args); return null
    case 'request_id': return 'r' + requests.length + Math.random().toString(16).slice(2)
    case 'after': if (typeof args[1] !== 'undefined') callbacks.push(args[1]); return 1
    case 'pref': return state.prefs[args[0]] ?? null
    case 'set_pref': state.prefs[args[0]] = args[1]; return null
    case 'pad_state': return true
    default: return name in facts.host ? facts.host[name](...args) : null
  }
}
const names = ['request', 'request_id', 'refresh', 'after', 'cancel', 'invalidate', 'event', 'keyboard', 'viewport', 'pan', 'pref', 'set_pref', 'now', 'log', 'connection', 'screen', 'measure_text', 'measure', 'field', 'watch', 'open', 'can_open', 'journal', 'set_journal', 'facts', 'permission', 'haptic', 'pad_state', 'chat_info', 'chat_query', 'device_schema', 'device_exec', 'device_query', 'play_audio']

const say = (messages) => conversation.set({ configured: true, thread_id: 'scratch', title: 'Jevons', running: false, messages })
topics(older)
say([{ id: 'm1', position: 1, from: 'agent', text: 'Morning.' }])

const vm = await createVM({ hostNames: names, host, variant: 'wasm' })
vm.load(bundle, 'jevons')
vm.call('init', { pad_id: 'lab', platform: 'android', capabilities: { chat_replica: true } })
vm.call('on_status', { state: 'connected' })
const changed = () => { vm.call('on_chat', { state: 'live' }); vm.call('view'); vm.call('view') }
const view = () => vm.call('view')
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
const find = (id) => nodes(view()).find((n) => n.id === id)
const chips = () => nodes(find('topics.strip')).filter((n) => typeof n.id === 'string' && n.id.startsWith('topics.pick.')).map((n) => n.id.slice('topics.pick.'.length))
const selected = () => vm.call('save').chat.topics.selected?.id
const allIds = () => nodes(view()).map((n) => n.id).filter((id) => typeof id === 'string')

changed()
assert.equal(chips()[0], 'old-0')
// The pad opened the front-most one by itself; put it away.
vm.call('on_action', 'topics.clear', null)

// A topic that newly asks goes to the front of thirty, not the back.
topics([...older, drive])
changed()
assert.equal(chips()[0], 'drive', 'a new ask joins the front: ' + chips().slice(0, 4))

// The owner opens another by hand, then the reply about the Drive card arrives.
vm.call('on_action', 'topics.pick.old-3', null)
changed()
assert.equal(selected(), 'old-3')
topics([...older, drive])
say([{ id: 'm1', position: 1, from: 'agent', text: 'Morning.' }, { id: 'm2', position: 2, from: 'agent', text: 'Sign in to start the backup.', cards: 'drive' }])
changed()
assert.equal(selected(), 'old-3', 'a reply never changes what the owner opened')
assert.deepEqual(chips().slice(0, 2), ['old-3', 'drive'])
const block = find('topics.reply.m2.drive') ?? nodes(view()).find((n) => String(n.id).startsWith('topics.reply.'))
assert.ok(block, 'the card is drawn under the reply: ' + allIds().filter((i) => i.startsWith('topics.')))
const words = nodes(block).map((n) => n.text ?? n.title ?? '').join('\n')
for (const want of ['Off-site backup to Google Drive', 'Run the steps at the Mac?', 'rclone config', 'launchctl kickstart it', 'Sign in to Drive:', 'Each step is one tap.', 'The first copy takes an hour.', 'The last line of a long detail.', 'Open on Mac', 'Done', 'Not now', 'Open card']) {
  assert.ok(words.includes(want), `the block says ${want}: ${words}`)
}
assert.equal(new Set(allIds()).size, allIds().length, 'no id is drawn twice: ' + allIds().filter((id, i, a) => a.indexOf(id) !== i))

// A second mention of the card: the whole block is under the latest only.
say([{ id: 'm1', position: 1, from: 'agent', text: 'Morning.' }, { id: 'm2', position: 2, from: 'agent', text: 'Sign in to start the backup.', cards: 'drive' },
  { id: 'm3', position: 3, from: 'agent', text: 'Again.', cards: 'drive\nno-such-card' }])
changed()
assert.equal(nodes(view()).filter((n) => String(n.id).startsWith('topics.replyopen.')).length, 2)
assert.equal(new Set(allIds()).size, allIds().length)
assert.ok(nodes(view()).some((n) => String(n.text).includes("isn't in the list: no-such-card")), 'a wrong name is said')

// An answer from under the reply goes, and leaves the open card as it was.
const done = nodes(view()).find((n) => String(n.id).startsWith('topics.replyopt.drive#1'))
assert.ok(done)
const before = facts.query('SELECT COUNT(*) AS n FROM owner_message')[0].n
vm.call('on_action', done.id, null)
changed()
assert.equal(facts.query('SELECT COUNT(*) AS n FROM owner_message')[0].n, before + 1)
assert.match(facts.query('SELECT text FROM owner_message ORDER BY pk DESC LIMIT 1')[0].text, /Drive: done/)
assert.equal(selected(), 'old-3')

// Its "Open card" is the owner's own tap: that card opens.
const open = nodes(view()).find((n) => String(n.id).startsWith('topics.replyopen.') && String(n.id).endsWith('.drive'))
vm.call('on_action', open.id, null)
changed()
assert.equal(selected(), 'drive')
assert.equal(new Set(allIds()).size, allIds().length, 'the card and the block share no button: ' + allIds().filter((id, i, a) => a.indexOf(id) !== i))

// Restarted, the reply still brings its card and keeps it in front.
const saved = vm.call('save')
vm.close()
const again = await createVM({ hostNames: names, host, variant: 'wasm' })
again.load(bundle, 'jevons')
again.call('init', { pad_id: 'lab', platform: 'android', capabilities: { chat_replica: true, measure: true, audio_play: true } })
again.call('restore', saved)
again.call('on_status', { state: 'connected' })
again.call('on_chat', { state: 'live' })
again.call('view')
assert.ok(nodes(again.call('view')).some((n) => String(n.id).startsWith('topics.replyopen.')))

for (const [screen, medium] of [[400, 27], [760, 71]]) {
  state.width = screen
  const full = screen - 16 // full-screen transcript padding on both sides
  const cases = [
    { id: 'short', title: 'Fold battery drain', ask: '' },
    { id: 'medium', title: 'M'.repeat(medium), ask: '' },
    { id: 'long', title: 'L'.repeat(120), ask: '' },
    { id: 'body', title: 'Short heading', ask: 'A long question '.repeat(10) },
  ]
  topics([...older, ...cases])
  say([{ id: 'sizing', position: 4, from: 'agent', text: 'Card width cases.', cards: cases.map(t => t.id).join('\n') }])
  again.call('on_chat', { state: 'live' })
  again.call('view')
  again.call('on_action', 'topics.pick.old-3', null)
  const rendered = nodes(again.call('view'))
  for (const topic of cases) {
    const card = rendered.find(n => String(n.id).startsWith('topics.reply.') && n.id.endsWith('.' + topic.id))
    assert.ok(card, topic.id)
    const heading = card.children[0]
    const fixed = 2 * card.padding[1] + heading.spacing + 2 * heading.children[1].content.padding[1]
      + heading.children[1].content.text.length * 8
    const titleLines = width => Math.ceil(topic.title.length * 8 / (width - fixed))
    const width = card.width ?? full
    assert.equal(titleLines(width), titleLines(full), topic.id + ' keeps the same title line count')
    if (topic.id === 'short' || topic.id === 'medium') assert.ok(width < full, topic.id + ' shrinks')
    else assert.equal(card.max_width, 'infinity', topic.id + ' retains the full row')
  }
}
// A card that is put away is its heading and Wake, where Open card would be
// (the owner, 2026-12-25: "The bare wake button in the chat session is
// confusing ... reduce the card to just the heading, replace the open card
// button with the wake button and remove any other UI content below").
{
  const asleep = { id: 'asleep', title: 'Fold battery drain', ask: 'Charge it tonight?', detail: 'Try:\n\n```sh run\nadb shell dumpsys battery\n```\n', options: [{ label: 'Charge', send: 'Battery: charge' }] }
  const sleep = (until) => {
    chat.prepare('UPDATE topic SET snoozed_until = ? WHERE id = ?').run(until, 'asleep')
    chat.prepare('UPDATE topic_source SET version = ? WHERE pk = 1').run('v' + ++version)
    again.call('on_chat', { state: 'live' })
    again.call('view')
  }
  const cardNow = () => nodes(again.call('view')).find(n => /^topics\.reply\.\d+\.asleep$/.test(String(n.id)))
  const said = card => nodes(card).map(n => n.text ?? n.title ?? '').join('\n')
  topics([...older, asleep])
  say([{ id: 'put-away', position: 5, from: 'agent', text: 'About the battery.', cards: 'asleep' }])
  sleep(Date.now() + 3600e3)
  again.call('on_action', 'topics.snoozed', null) // its list is open too: no button is drawn twice
  const ids = nodes(again.call('view')).map(n => n.id).filter(id => typeof id === 'string')
  assert.equal(new Set(ids).size, ids.length, 'no id is drawn twice: ' + ids.filter((id, i, all) => all.indexOf(id) !== i))
  assert.ok(ids.includes('over/topics.wake.asleep'), 'the snoozed list keeps its own Wake: ' + ids.filter(id => id.includes('wake')))
  again.call('on_action', 'topics.snoozed', null)
  const card = cardNow()
  assert.ok(card, 'a put-away card is still drawn under its reply')
  assert.equal(card.children.length, 1, 'one row, nothing below it: ' + said(card))
  const [title, wake] = card.children[0].children
  assert.equal(card.children[0].type, 'hstack')
  assert.equal(title.text, 'Fold battery drain')
  assert.equal(wake.type, 'button')
  assert.equal(wake.content.text, 'Wake')
  assert.equal(wake.max_width, undefined, 'Wake keeps its own width and is never cut')
  assert.equal(wake.content.lines, undefined)
  assert.equal(card.children[0].children.length, 2)
  for (const gone of ['Charge it tonight?', 'Charge\n', 'dumpsys', 'Open card', 'snoozed']) {
    assert.ok(!(said(card) + '\n').includes(gone), `a put-away card does not say ${gone}: ${said(card)}`)
  }
  assert.ok(card.width < state.width - 16, 'it is as wide as its heading and Wake, like any card')
  // An earlier mention of it draws nothing: one Wake, under the latest.
  say([{ id: 'earlier', position: 5, from: 'agent', text: 'First.', cards: 'asleep' }, { id: 'put-away', position: 6, from: 'agent', text: 'About the battery.', cards: 'asleep' }])
  again.call('on_chat', { state: 'live' })
  assert.equal(nodes(again.call('view')).filter(n => String(n.id).startsWith('topics.replywake.')).length, 1)
  // Wake is the list's own wish; once the service has taken it the card is whole again.
  again.call('on_action', wake.id, null)
  assert.deepEqual(facts.query("SELECT choice FROM snooze_wish WHERE topic_id = 'asleep'"), [{ choice: '' }])
  sleep(0)
  again.call('on_action', 'topics.clear', null) // the pad opens what newly asks; put it away
  const awake = cardNow()
  assert.ok(awake.children.length > 1, 'awake, it has its ask and answers again')
  for (const want of ['Fold battery drain', 'Open card', 'Charge it tonight?', 'Charge', 'dumpsys']) {
    assert.ok(said(awake).includes(want), `awake, the card says ${want}: ${said(awake)}`)
  }
  assert.ok(!nodes(awake).some(n => String(n.id).startsWith('topics.replywake.')))
}

// A voice choice belongs to the expert's topic card and never previews on open or save.
const expert = { id: 'review', title: 'Release review', ask: '' }
topics([expert, { id: 'plain', title: 'Ordinary topic', ask: '' }])
chat.exec(`UPDATE topic SET specialist_id = 'scratch-expert', specialist_title = 'Release reviewer',
  specialist_binding = 'scratchbinding', specialist_link = 't3-thread://v2/lab/scratch-expert',
  specialist_model = 'scratch-model' WHERE id = 'review'`)
const leda = 'en-AU-Chirp3-HD-Leda'
const puck = 'en-AU-Chirp3-HD-Puck'
chat.prepare("INSERT INTO capability (name, available, value) VALUES ('speech', 1, ?), ('voices', 1, ?)").run(
  JSON.stringify({ available: true, voice: 'en-AU-Chirp3-HD-Charon', name: 'Charon' }),
  JSON.stringify({ voices: [{ id: leda, name: 'Leda' }, { id: puck, name: 'Puck' }] }),
)
chat.prepare("INSERT INTO remembered (source, key, value, at) VALUES ('expert_voice', 'scratch-expert', ?, 0)")
  .run(JSON.stringify({ thread_id: 'scratch-expert', voice: leda, at: 0 }))
again.call('on_chat', { state: 'live' })
const node = id => nodes(again.call('view')).find(n => n.id === id)
const button = 'topics.specialist.voice.scratchbinding'
const prefix = 'topics.expertvoice.scratchbinding'
const samples = () => requests.filter(args => args[1] === '/v1/speech/sample')
again.call('on_action', 'topics.pick.plain', null)
assert.equal(node(button), undefined)
again.call('on_action', 'topics.pick.review', null)
assert.equal(node(button)?.title, 'Voice: Leda')
again.call('on_action', button, null)
assert.equal(node(prefix + '.title')?.text, 'Voice for Release reviewer')
assert.equal(node(prefix + 'Mark.1')?.text, '✓')
again.call('on_action', prefix + '.pick.2', null)
assert.equal(facts.query("SELECT voice FROM expert_voice WHERE thread_id = 'scratch-expert'")[0].voice, puck)
assert.equal(node(prefix + 'Mark.2')?.text, '✓')
assert.equal(samples().length, 0)
again.call('on_action', prefix + '.preview.1', null)
assert.deepEqual(samples().map(args => args[2].voice), [leda])
again.call('on_action', button, null)
assert.equal(node(button)?.title, 'Voice: Puck')
again.call('on_action', 'topics.pick.plain', null)
again.call('on_action', prefix + '.pick.1', null)
assert.equal(facts.query("SELECT voice FROM expert_voice WHERE thread_id = 'scratch-expert'")[0].voice, puck)
again.close()
console.log('ok    a reply that names a card brings it with it')
