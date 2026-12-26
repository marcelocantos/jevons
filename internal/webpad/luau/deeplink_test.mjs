// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// Links to places in the app (deeplink.luau, targets.luau, padopen.luau; docs/design/deep-links.md).
// The owner, 2026-12-25: "It'd be good if 'battery expert' was a link instead of a quote, with a
// thread emoji prefix that I could just click to open the card." The whole app runs here, with the
// service's rows in SQLite: a reply's link is drawn with the chip's own words and a glyph for its
// kind, a tap opens what it names, a switch says which way it goes before it is tapped, an address
// that names nothing is plain words, and an agent's request opens the same addresses with no tap.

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
for (const name of ['topic_identity', 'topic', 'topic_source', 'topic_selected', 'topic_choice', 'terminal_block', 'specialist_thread', 'remembered', 'open_request', 'command_note_shared',
  'machine_status', 'machine_metric', 'machine_workload', 'machine_incident', 'machine_sample']) {
  chat.exec(ddl.match(new RegExp(`CREATE TABLE ${name} \\([\\s\\S]*?\\);\\n`))[0])
}
// What holds a card asleep (hold.sql): a card for the car sleeps while the owner is not in one.
chat.exec(readFileSync(new URL('../../service/hold.sql', import.meta.url), 'utf8'))
const conversation = conversationReplica(undefined, { db: chat })
const FAR = Date.now() + 86_400_000

let version = 0
function topics(list) {
  version++
  chat.exec('DELETE FROM topic')
  list.forEach((t, i) => {
    chat.prepare('INSERT OR IGNORE INTO topic_identity (id) VALUES (?)').run(t.id)
    chat.prepare(`INSERT INTO topic (id, ord, badge, title, state, summary, ask, ask_hash, options, detail, answered_hash, snoozed_until, icon, links, asks, thread, repo, push_key, needs, fallback, secret, specialist_id, specialist_title, specialist_model)
      VALUES (?, ?, ?, ?, 'in_progress', ?, '', ?, '[]', ?, '', ?, '', '[]', 'null', '', '', '', '', 'null', 'null', ?, ?, ?)`)
      .run(t.id, i, t.badge ?? '', t.title, t.summary ?? '', 'h-' + t.id, t.detail ?? '', t.snoozed ? FAR : 0, t.expert ? 'thread-' + t.id : '', t.expert ? t.title : '', t.expert ? 'Opus' : '')
  })
  chat.prepare(`INSERT INTO topic_source (pk, configured, version, error, snooze_options, focus, icons, links) VALUES (1, 1, ?, '', '[]', '', '{}', '{}')
    ON CONFLICT(pk) DO UPDATE SET version = excluded.version`).run('v' + version)
}
chat.prepare("INSERT INTO topic_selected (pk, topic_id, at, device_id, cleared_by, how) VALUES (1, '', 0, '', '', '')").run()

const facts = deviceFacts(undefined)
const callbacks = []
const state = { prefs: {}, width: 420 }
const host = (name, args) => {
  switch (name) {
    case 'owner_call':
      if (args[0] === 'settings') state.callRepair = { setting: args[1].setting, result: args[2] }
      return state.callStatus ?? {}
    case 'chat_info': return { state: 'live', seq: 1 }
    case 'chat_query': try { return chat.prepare(args[0]).all(...(Array.isArray(args[1]) ? args[1] : [])).map((r) => ({ ...r })) } catch { return facts.host.chat_query(...args) }
    case 'now': return Date.now() / 1000
    case 'viewport': return { scale: 1, rotation: 0, x: 0, y: 0, width: state.width, height: 900 }
    case 'screen': return { width: state.width, height: 900, safe: { top: 24, leading: 0, bottom: 20, trailing: 0 } }
    case 'connection': return { url: 'https://example.invalid', failed: false, has_token: false, has_pad_token: true }
    case 'measure_text': return { width: String(args[0]).length * 8, height: 19 }
    case 'request_id': return 'r' + Math.random().toString(16).slice(2)
    case 'after': if (typeof args[1] !== 'undefined') callbacks.push(args[1]); return callbacks.length
    case 'pref': return state.prefs[args[0]] ?? null
    case 'set_pref': state.prefs[args[0]] = args[1]; return null
    case 'pad_state': return true
    case 'open': state.opened = args[0]; state.openResult = args[1]; state.opens = (state.opens ?? 0) + 1; return null
    case 'packages': return Object.fromEntries(args[0].filter((p) => p in (state.packages ?? {})).map((p) => [p, state.packages[p]]))
    case 'app_icon': return 'iVBORw0KGgo='
    case 'can_open': return (args[0]?.package ?? '') in (state.packages ?? {})
    case 'field': state.field = args; return null
    default: return name in facts.host ? facts.host[name](...args) : null
  }
}
const names = ['request', 'request_id', 'refresh', 'after', 'cancel', 'invalidate', 'event', 'keyboard', 'viewport', 'pan', 'pref', 'set_pref', 'now', 'log', 'connection', 'screen', 'measure_text', 'measure', 'field', 'watch', 'open', 'can_open', 'journal', 'set_journal', 'facts', 'permission', 'haptic', 'pad_state', 'chat_info', 'chat_query', 'device_schema', 'device_exec', 'device_query', 'play_audio', 'packages', 'app_icon', 'owner_call']

const say = (messages) => conversation.set({ configured: true, thread_id: 'scratch', title: 'Jevons', running: false, edits: true, messages })
const reply = (text) => say([{ id: 'm1', position: 1, from: 'agent', text }])

topics([
  { id: 'spec-battery', badge: 'Battery expert', title: 'The house battery, with an expert', expert: true },
  { id: 'drive-backup', badge: 'Drive backup', title: 'Off-site backup to Google Drive' },
  { id: 'old-thing', badge: 'Old thing', title: 'Something put away', snoozed: true },
])
reply('Morning.')

const vm = await createVM({ hostNames: names, host, variant: 'wasm' })
vm.load(bundle, 'jevons')
vm.call('init', { pad_id: 'lab', platform: 'android', device_name: 'Fold', capabilities: { chat_replica: true, speech: true, speech_on_device: true, speak: true } })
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
const texts = () => nodes(view()).filter((n) => n.type === 'text' && typeof n.text === 'string').map((n) => n.text)
const drawn = (needle) => texts().find((t) => t.includes(needle))
const saved = () => vm.call('save').chat
const tap = (address) => vm.call('on_link', { url: 'https://jevons.invalid/' + address, hold: false })
const toast = () => nodes(view()).find((n) => n.id === 'toast')?.text ?? JSON.stringify(nodes(view()).filter((n) => typeof n.id === 'string' && /toast/i.test(n.id)))

let failures = 0
function check(name, fn) {
  try { fn(); console.log(`ok    ${name}`) } catch (e) {
    failures++
    console.log(`FAIL  ${name}\n      ${e && e.stack ? e.stack.split('\n').slice(0, 6).join('\n      ') : e}`)
  }
}

changed()
vm.call('on_action', 'topics.clear', null)

const LINK = 'https://jevons.invalid/'
const link = (words, address) => `[${words}](${LINK}${address})`
// What a reply is drawn as: the one text node that holds `needle`.
const shows = (text, needle) => { reply(text); changed(); return drawn(needle) }
const settle = () => { for (let i = 0; callbacks.length && i < 40; i++) vm.invoke(callbacks.shift()) }

check('a topic named in a reply is a link with its chip\'s words and a glyph for its kind', () => {
  assert.equal(shows('Ask the [[Battery expert]] or see [[drive-backup]].', 'Ask the'),
    `Ask the ${link('🧵\u00a0Battery expert', 'topic/spec-battery')} or see ${link('🗂\u00a0Drive backup', 'topic/drive-backup')}.`)
  // By its id, by its title, in any case and spacing; the words are always the chip's.
  for (const form of ['[[topic/spec-battery]]', '[[battery  EXPERT]]', '[[The house battery, with an expert]]', '[[topic/spec-battery|the expert]]', '[the expert](jevons:topic/spec-battery)', '[](jevons:topic/Battery%20expert)']) {
    assert.equal(shows(`Now ${form}.`, 'Now'), `Now ${link('🧵\u00a0Battery expert', 'topic/spec-battery')}.`, form)
  }
})

check('an installed game\'s name is a link: a tap starts it, a hold opens its sheet; not installed, it is words', () => {
  const words = 'Try [[game/kite-rally|Kite Rally]] now.'
  assert.equal(shows(words, 'Try'), 'Try Kite Rally now.')
  state.packages = { 'com.squz.kiterally.dev': { version: '1.0', code: 1, installer: '', updated: 0 } }
  vm.call('on_lifecycle', 'active')
  assert.equal(shows(words, 'Try'), `Try ${link('🎮\u00a0Kite Rally', 'game/kite-rally')} now.`)
  tap('game/kite-rally'); settle()
  assert.equal(state.opened.package, 'com.squz.kiterally.dev')
  vm.call('on_link', { url: LINK + 'game/kite-rally', hold: true })
  assert.ok(texts().some((t) => t === 'Kite Rally'), 'the sheet is up')
  assert.ok(nodes(view()).some((n) => n.type === 'drawing' && n.label === 'Kite Rally icon'))
  assert.ok(nodes(view()).some((n) => n.id === 'play.insert'), 'Insert link is offered over the chat')
  vm.call('on_action', 'play.done', null)
  state.packages = {}
  vm.call('on_lifecycle', 'active')
  assert.equal(shows(words, 'Try'), 'Try Kite Rally now.')
  delete state.opened
})

check('an address that names nothing here is plain words, and what is not a link is left as typed', () => {
  assert.equal(shows('Was [[Garden shed]] and [[topic/gone|the old card]] and [gone](jevons:topic/gone) and [[topic/gone]].', 'Was'),
    'Was Garden shed and the old card and gone and gone.')
  assert.equal(shows('In shell [[ -f x ]] tests, `[[Battery expert]]` is code, [[1,2],[3,4]] is data, [[|x]] nothing.', 'In shell'),
    'In shell [[ -f x ]] tests, `[[Battery expert]]` is code, [[1,2],[3,4]] is data, [[|x]] nothing.')
  // The owner's own words are shown as typed, but for a place that is one here (below).
  say([{ id: 'o1', position: 1, from: 'owner', text: 'Was [[Garden shed]] or [[ -f x ]] or [gone](jevons:topic/spec-battery) or `[[Battery expert]]` *please*' }])
  changed()
  assert.equal(drawn('please'), 'Was [[Garden shed]] or [[ -f x ]] or [gone](jevons:topic/spec-battery) or `[[Battery expert]]` *please*')
})

check('a reply already drawn follows its places: a topic that comes or goes, a switch thrown', () => {
  // (A reply's bubble is kept from one view to the next: chat.luau, drawn.)
  const here = [
    { id: 'spec-battery', badge: 'Battery expert', title: 'The house battery, with an expert', expert: true },
    { id: 'drive-backup', badge: 'Drive backup', title: 'Off-site backup to Google Drive' },
    { id: 'old-thing', badge: 'Old thing', title: 'Something put away', snoozed: true },
  ]
  const on = link('🔊\u00a0Speaker: turn on', 'speaker/on')
  assert.equal(shows('Soon [[Garden shed]] and [[speaker]].', 'Soon'), `Soon Garden shed and ${on}.`)
  topics([...here, { id: 'shed', badge: 'Garden shed', title: 'The shed' }])
  changed()
  assert.equal(drawn('Soon'), `Soon ${link('🗂\u00a0Garden shed', 'topic/shed')} and ${on}.`)
  tap('speaker/on')
  assert.equal(drawn('Soon'), `Soon ${link('🗂\u00a0Garden shed', 'topic/shed')} and ${link('🔊\u00a0Speaker: turn off', 'speaker/off')}.`)
  tap('speaker/off')
  topics(here)
  changed()
  assert.equal(drawn('Soon'), `Soon Garden shed and ${on}.`)
})

check('a tap opens the topic\'s card, as a tap on its chip would', () => {
  assert.equal(saved().topics.selected, undefined)
  tap('topic/spec-battery')
  assert.equal(saved().topics.selected.id, 'spec-battery')
  assert.notEqual(saved().topics.card, false)
  assert.equal(facts.query('SELECT topic_id, how FROM topic_pick')[0].topic_id, 'spec-battery')
  // Again: it stays open (a second tap on a chip would put it away).
  tap('topic/spec-battery')
  assert.equal(saved().topics.selected.id, 'spec-battery')
  assert.notEqual(saved().topics.card, false)
  // Put away by hand, the link brings the card back.
  vm.call('on_action', 'topics.card.dismiss', null)
  assert.equal(saved().topics.card, false)
  tap('topic/spec-battery')
  assert.notEqual(saved().topics.card, false)
  tap('topic/drive-backup')
  assert.equal(saved().topics.selected.id, 'drive-backup')
})

check('a topic that is put away opens the snoozed list, and says where Wake is', () => {
  assert.equal(shows('See [[Old thing]].', 'See'), `See ${link('🗂\u00a0Old thing', 'topic/old-thing')}.`)
  tap('topic/old-thing')
  assert.equal(saved().topics.snoozed_open, true)
  assert.match(toast(), /Old thing.*put away.*Wake/)
  assert.equal(saved().topics.selected.id, 'drive-backup', 'what the owner had open stays')
})

check('an address that has gone by the time it is tapped says so quietly, and nothing breaks', () => {
  for (const gone of ['topic/gone', 'nonsense/x', '', 'settings/nowhere', 'car/sideways', '%ZZ', 'topic/' + 'x'.repeat(400)]) {
    tap(gone)
    assert.equal(toast(), 'That isn’t on this pad now.', gone)
  }
})

// The owner, 2026-12-25: "Another item for the link context menu is insert into the current message
// box. We should support the same concept for long-pressing on topics. And for now the one option
// can be the same, to insert a deeplink into the message box."
const menu = () => nodes(view()).find((n) => n.id === 'linkMenu')
const items = () => nodes(menu() ?? {}).filter((n) => String(n.id).startsWith('linkmenu.item.'))
const box = () => nodes(view()).find((n) => n.id === 'chat.draft')
const kept = () => facts.query('SELECT text FROM thread_draft')[0]?.text
const type = (text, at = text.length) => {
  vm.call('on_action', 'chat.draft', text)
  vm.call('on_action', 'chat.draft.selection', { start: at, end: at, unit: 'utf8' })
}
const choose = (title) => vm.call('on_action', items().find((n) => n.title === title).id, null)

check('a held link to a place offers Insert into message, which puts the link in the box where the caret is', () => {
  reply('Ask the [[Battery expert]].')
  changed()
  vm.call('on_action', 'topics.clear', null)
  vm.call('on_link', { url: LINK + 'topic/spec-battery', hold: true })
  assert.ok(menu(), 'the menu is up')
  assert.equal(nodes(menu()).find((n) => n.id === 'linkMenu.host.1').text, '🧵\u00a0Battery expert', 'it names the place as the link does')
  assert.deepEqual(items().map((n) => n.title), ['Insert into message'], 'a place has no address to copy or to open on the Mac')
  assert.equal(saved().topics.selected, undefined, 'a hold opens nothing')
  // Into an empty box: the link, and a space for what is typed next.
  state.field = undefined
  choose('Insert into message')
  assert.equal(menu(), undefined, 'choosing puts the menu away')
  assert.equal(box().value, '[[topic/spec-battery]] ')
  assert.equal(kept(), '[[topic/spec-battery]] ', 'the draft is its row, not this view\'s memory')
  assert.deepEqual(state.field, ['chat.draft', { command: 'focus' }], 'and the box has the cursor')
  // Between words: apart from both, nothing else changed, the caret after the link.
  type('See and tell me.', 3)
  vm.call('on_link', { url: LINK + 'settings/voice/pause', hold: true })
  choose('Insert into message')
  assert.equal(box().value, 'See [[settings/voice/pause]] and tell me.')
  assert.deepEqual(box().selection, { start: 28, end: 28, unit: 'utf8' })
  assert.equal(kept(), 'See [[settings/voice/pause]] and tell me.')
  // Against punctuation that follows, and over a selection.
  type('Look at .', 8)
  vm.call('on_link', { url: LINK + 'usage', hold: true })
  choose('Insert into message')
  assert.equal(box().value, 'Look at [[usage]].')
  vm.call('on_action', 'chat.draft', 'Open THIS now')
  vm.call('on_action', 'chat.draft.selection', { start: 5, end: 9, unit: 'utf8' })
  vm.call('on_link', { url: LINK + 'topics', hold: true })
  choose('Insert into message')
  assert.equal(box().value, 'Open [[topics]] now')
  // Put away with nothing chosen: the draft is as it was.
  vm.call('on_link', { url: LINK + 'topics', hold: true })
  vm.call('on_action', 'linkmenu.close', null)
  assert.equal(menu(), undefined)
  assert.equal(box().value, 'Open [[topics]] now')
  // A web address held is offered the same, and goes in as itself.
  vm.call('on_link', { url: 'https://docs.example.com/d', hold: true })
  assert.deepEqual(items().map((n) => n.title), ['Copy', 'Insert into message'])
  choose('Insert into message')
  assert.equal(box().value, 'Open [[topics]] https://docs.example.com/d now')
  type('')
})

check('a topic\'s chip and its card\'s heading, held, offer the same for the topic', () => {
  const chip = nodes(view()).find((n) => n.id === 'topics.pick.drive-backup')
  assert.equal(chip.on_long_press, true)
  assert.equal(chip.on_tap, true, 'a tap still picks it')
  vm.call('on_action', 'topics.pick.drive-backup.long_press', null)
  assert.equal(saved().topics.selected, undefined, 'a hold does not open the card')
  assert.equal(nodes(menu()).find((n) => n.id === 'linkMenu.host.1').text, '🗂\u00a0Drive backup')
  assert.deepEqual(items().map((n) => n.title), ['Insert into message'])
  type('About ')
  choose('Insert into message')
  assert.equal(box().value, 'About [[topic/drive-backup]] ')
  assert.equal(kept(), 'About [[topic/drive-backup]] ')
  // The copy of the chip in the open list is the same chip.
  vm.call('on_action', 'over/topics.pick.spec-battery.long_press', null)
  assert.equal(nodes(menu()).find((n) => n.id === 'linkMenu.host.1').text, '🧵\u00a0Battery expert')
  vm.call('on_action', 'linkmenu.dismiss', null)
  // The card: its heading.
  type('')
  vm.call('on_action', 'topics.pick.drive-backup', null)
  const head = nodes(view()).find((n) => n.id === 'topics.cardhead.drive-backup')
  assert.equal(head.on_long_press, true)
  vm.call('on_action', 'topics.cardhead.drive-backup.long_press', null)
  assert.deepEqual(items().map((n) => n.title), ['Insert into message'])
  choose('Insert into message')
  assert.equal(box().value, '[[topic/drive-backup]] ')
  assert.equal(saved().topics.selected.id, 'drive-backup', 'the card stays open')
  type('')
  vm.call('on_action', 'topics.clear', null)
})

check('the link the owner sent is a link in their message: tapped, it opens the place', () => {
  say([{ id: 'o1', message_id: 'mo1', position: 1, from: 'owner', text: 'Open [[topic/spec-battery]] and [[topic/gone]] please' }])
  changed()
  assert.equal(drawn('please'), `Open ${link('🧵\u00a0Battery expert', 'topic/spec-battery')} and [[topic/gone]] please`)
  const words = nodes(view()).find((n) => n.type === 'text' && String(n.text).includes('please'))
  assert.equal(words.markdown, true)
  // The words are not inside a button, which would take the tap from the link.
  const within = (words) => nodes(view()).find((n) => n.type === 'button' && nodes(n).some((k) => k.text === words.text))
  assert.equal(within(words), undefined)
  // Edit, which a hold on the bubble would have been, is a target of its own in it.
  const edit = nodes(view()).find((n) => n.type === 'button' && n.title === 'Edit')
  assert.match(edit.id, /^chat\.bubble\.\d+\.long_press$/)
  assert.ok(edit.min_height >= 48)
  // (One with no link is still the button it was: held to edit.)
  say([{ id: 'o1', message_id: 'mo1', position: 1, from: 'owner', text: 'Nothing named here' }])
  changed()
  assert.equal(within({ text: 'Nothing named here' })?.on_long_press, true)
  say([{ id: 'o1', message_id: 'mo1', position: 1, from: 'owner', text: 'Open [[topic/spec-battery]] and [[topic/gone]] please' }])
  changed()
  tap('topic/spec-battery')
  assert.equal(saved().topics.selected.id, 'spec-battery')
  vm.call('on_action', 'topics.clear', null)
  // Held, it is offered again.
  vm.call('on_link', { url: LINK + 'topic/spec-battery', hold: true })
  assert.deepEqual(items().map((n) => n.title), ['Insert into message'])
  vm.call('on_action', 'linkmenu.close', null)
  reply('Morning.')
  changed()
})

check('the lists, the charts and the Mac\'s status', () => {
  assert.equal(shows('[[topics]] [[snoozed]] [[usage]] [[usage/limits]] [[usage/sideways]] [[mac]] end', 'end'),
    `${link('🗂\u00a0Topic list', 'topics')} ${link('🗂\u00a0Snoozed topics', 'snoozed')} ${link('📊\u00a0Usage', 'usage')} ${link('📊\u00a0Usage limits', 'usage/limits')} usage/sideways mac end`)
  vm.call('on_action', 'topics.chevron', null)
  tap('snoozed')
  assert.equal(saved().topics.snoozed_open, true)
  tap('usage/limits')
  assert.ok(nodes(view()).some((n) => n.id === 'usage.close'), 'the usage charts are up')
  // The Mac has said nothing of itself yet: no link. Once it has, there is one, and it takes the charts' place.
  chat.prepare("INSERT INTO machine_status (machine, revision, level, cpu_state, memory_state, disk_state, advice, problem, problem_since) VALUES ('mac', 1, 'ok', 'ok', 'ok', 'ok', '', '', 0)").run()
  for (const m of ['cpu', 'gpu', 'mem', 'net', 'disk_io', 'storage']) chat.prepare('INSERT INTO machine_metric (machine, metric, value) VALUES (?, ?, 0.2)').run('mac', m)
  assert.equal(shows('The [[mac]] end', 'end'), `The ${link('📊\u00a0Mac status', 'mac')} end`)
  tap('mac')
  assert.ok(nodes(view()).some((n) => n.id === 'machine.close'), 'the Mac status is up')
  assert.equal(nodes(view()).some((n) => n.id === 'usage.close'), false, 'and the charts are not under it')
  vm.call('on_action', 'machine.close', null)
})

// The owner, 2026-12-25, of [[snoozed]] on the Fold: "Snoozed topics opens them but doesn't scroll
// them into view." Both hosts take the first reveal_token they meet on a scroll as shown already
// (PadViews.revealRow, ViewTree.swift RevealScroll), and a link opens the list and asks in one
// move: so a list that was not on screen is drawn once with the token it had, and asked after.
check('a link brings its place into view: a list it opened is asked to scroll once the hosts have seen it', () => {
  const many = [...Array(12)].map((_, i) => ({ id: 'filler-' + i, badge: 'A long name for filler topic ' + i, title: 'Filler ' + i }))
  const away = [...Array(6)].map((_, i) => ({ id: 'away-' + i, badge: 'Put away ' + i, title: 'Away ' + i, snoozed: true }))
  topics([...many, ...away])
  changed()
  vm.call('on_action', 'topics.list.dismiss', null)
  settle()
  const list = () => nodes(view()).find((n) => n.id === 'over/topics.strip')
  assert.equal(list(), undefined, 'the list is shut')
  const before = saved().topics.reveal_token ?? 0
  tap('snoozed')
  let open = list()
  assert.match(open.reveal, /^over\/topics\.row\.\d+$/, 'the row with the snoozed button is asked for')
  assert.ok(open.children.find((r) => r.id === open.reveal).children.some((c) => c.id === 'over/topics.snoozed'), 'which holds that button')
  assert.equal(open.reveal_token, before, 'first drawn with the token it had: the hosts take a first token as shown')
  settle()
  assert.equal(list().reveal_token, before + 1, 'then asked, which the hosts see as a change')
  // On screen already (an agent's pad_open, with the list up): asked at once.
  tap('topic/away-5')
  open = list()
  assert.equal(open.reveal, 'over/topics.snoozed.row.away-5', 'a put-away topic: its own row, not the list\'s start')
  assert.equal(open.reveal_token, before + 2)
  assert.equal(open.children.find((r) => r.id === open.reveal).background, '#FFFFFF33', 'and the row is marked for a moment')
  assert.equal(open.children.find((r) => r.id === 'over/topics.snoozed.row.away-4').background, undefined)
  assert.equal(open.children.some((r) => String(r.id).endsWith('.section')), false, 'a single row has no section')
  // The snoozed list itself: the button that heads it, and the topics under it at half that.
  tap('snoozed')
  open = list()
  const heading = open.children.find((r) => r.id === open.reveal)
  assert.equal(heading.children.find((c) => c.id === 'over/topics.snoozed').background, '#FFFFFF33')
  assert.equal(heading.background, undefined, 'the chips beside the button are not tinted')
  let body = open.children[open.children.indexOf(heading) + 1]
  assert.equal(body.id, `${open.reveal}.section`)
  assert.equal(body.background, '#FFFFFF1A')
  assert.deepEqual(body.children.map((r) => r.id).filter((id) => id.includes('row.away-4')), ['over/topics.snoozed.row.away-4'])
  settle()
  open = list()
  assert.equal(nodes(open).some((n) => n.background === '#FFFFFF33' || n.background === '#FFFFFF1A'), false, 'both go together')
  assert.ok(open.children.some((r) => r.id === 'over/topics.snoozed.row.away-4'), 'and the rows are the scroll\'s own again')
  // The list itself: from its first row, wherever it stood.
  tap('topics')
  open = list()
  assert.equal(open.reveal, 'over/topics.row.1')
  assert.equal(open.reveal_token, before + 4)
  vm.call('on_action', 'topics.list.dismiss', null)
  assert.equal(list(), undefined)
  // Shut and opened again by a link to a put-away topic: drawn, then asked.
  tap('topic/away-0')
  assert.equal(list().reveal, 'over/topics.snoozed.row.away-0')
  assert.equal(list().reveal_token, before + 4)
  settle()
  assert.equal(list().reveal_token, before + 5)
  vm.call('on_action', 'topics.list.dismiss', null)
  settle()
  topics([
    { id: 'spec-battery', badge: 'Battery expert', title: 'The house battery, with an expert', expert: true },
    { id: 'drive-backup', badge: 'Drive backup', title: 'Off-site backup to Google Drive' },
    { id: 'old-thing', badge: 'Old thing', title: 'Something put away', snoozed: true },
  ])
  changed()
})

check('a heading of the Mac\'s status is a link: the panel scrolls to it and tints it', () => {
  assert.equal(shows('[[mac/now]] [[mac/top-cpu]] [[mac/top-disk-writes]] [[mac/incidents]] [[mac/nothing]] end', 'end'),
    `${link('📊\u00a0Mac status › Now', 'mac/now')} ${link('📊\u00a0Mac status › Top CPU', 'mac/top-cpu')} ${link('📊\u00a0Mac status › Top disk writes', 'mac/top-disk-writes')} ${link('📊\u00a0Mac status › Open incidents', 'mac/incidents')} mac/nothing end`)
  const panel = () => nodes(view()).find((n) => n.id === 'machineScroll')
  tap('mac/top-cpu')
  let p = panel()
  assert.equal(p.reveal, 'machine.cpuTitle')
  const heading = p.children.find((r) => r.id === 'machine.cpuTitle')
  assert.ok(heading, 'the heading is a row of the scroll itself, which is what the hosts can scroll to')
  assert.equal(heading.background, '#2563EB26', 'and it is tinted')
  assert.match(heading.text, /^Top CPU/)
  const section = p.children[p.children.indexOf(heading) + 1]
  assert.equal(section.id, 'machine.cpuTitle.section')
  assert.equal(section.background, '#2563EB13', 'what it heads, at half the heading\'s tint')
  assert.ok(section.children.every((r) => r.id.startsWith('machine.cpu.')), 'and only that, down to the next heading')
  assert.equal(p.children[p.children.indexOf(section) + 1].id, 'machine.writeTitle')
  const token = p.reveal_token
  settle()
  p = panel()
  assert.equal(p.reveal_token, token + 1, 'the panel the link opened is asked once it has been drawn')
  assert.equal(p.reveal, undefined, 'and the mark has gone')
  assert.equal(p.children.find((r) => r.id === 'machine.cpuTitle').background, undefined)
  assert.equal(p.children.some((r) => String(r.id).endsWith('.section')), false, 'the section goes with it')
  // Up already: asked at once. The panel alone: from its top, with nothing marked.
  tap('mac/incidents')
  assert.equal(panel().reveal, 'machine.incidents')
  assert.equal(panel().reveal_token, token + 2)
  tap('mac')
  p = panel()
  assert.equal(p.reveal, p.children[0].id)
  assert.equal(p.reveal_token, token + 3)
  assert.equal(p.children.some((r) => r.background), false)
  vm.call('on_action', 'machine.close', null)
  settle()
  // A provider the limits do not show is plain words.
  assert.equal(shows('[[usage/limits/claude]] end', 'end'), 'usage/limits/claude end')
})

check('Settings, a page of it, and a part of a page marked for a moment', () => {
  assert.equal(shows('[[settings]] [[Settings]] [[settings/voice]] [[settings/voice/pause]] [[settings/layout]] [[settings/layout/controls]] [[settings/about]] [[settings/nowhere]] [[settings/voice/nothing]] end', 'end'),
    [link('⚙️\u00a0Settings', 'settings'), link('⚙️\u00a0Settings', 'settings'), link('⚙️\u00a0Settings › Voice', 'settings/voice'),
      link('⚙️\u00a0Settings › Voice › Send after a pause', 'settings/voice/pause'), link('⚙️\u00a0Settings › Layout', 'settings/layout'),
      link('⚙️\u00a0Settings › Layout › Controls', 'settings/layout/controls'), link('⚙️\u00a0Settings › About', 'settings/about'),
      'settings/nowhere settings/voice/nothing end'].join(' '))
  tap('settings/layout/controls')
  let v = view()
  const form = nodes(v).find((n) => n.id === 'settings.form.layout')
  assert.ok(form, 'the Layout page is open')
  assert.equal(form.children[0].header, '👉 Controls')
  assert.equal(form.children[0].card_tint, '#2563EB13', 'its rows are tinted at half')
  settle()
  assert.equal(nodes(view()).find((n) => n.id === 'settings.form.layout').children[0].card_tint, undefined)
  assert.equal(nodes(view()).find((n) => n.id === 'settings.form.layout').children[0].header, 'Controls')
  // A link is a view-state write: where the owner now is, is the row an update puts back.
  assert.equal(facts.query("SELECT value FROM view_state WHERE name = 'settings'")[0]?.value, 'settings.section.layout')
  tap('settings/about/this-build')
  assert.equal(nodes(view()).find((n) => n.id === 'settings.form.about').children.find((c) => c.header === '👉 This build')?.card_tint, '#2563EB13')
  tap('settings/voice/pause')
  v = view()
  const page = nodes(v).find((n) => n.id === 'voiceSettings')
  assert.ok(page, 'the Voice page is open')
  assert.equal(page.reveal, 'voicePauseTitle')
  const token = page.reveal_token
  assert.equal(nodes(page).find((n) => n.id === 'voicePauseTitle').background, '#2563EB26', 'its heading is tinted')
  const under = page.children[page.children.findIndex((c) => c.id === 'voicePauseTitle') + 1]
  assert.equal(under.id, 'voicePauseTitle.section')
  assert.equal(under.background, '#2563EB13')
  assert.ok(nodes(under).some((n) => n.id === 'voicePauseRow'))
  assert.equal(nodes(under).some((n) => n.id === 'voiceCueTitle'), false, 'and stops at the next heading')
  // A first token is taken as shown by the hosts: the ask to scroll is a later change of it.
  settle()
  assert.equal(nodes(view()).find((n) => n.id === 'voiceSettings').reveal_token, token + 1)
  tap('settings/voice/voices')
  assert.ok(nodes(view()).find((n) => n.id === 'voiceVoices'), 'the voices page is open')
  tap('settings')
  assert.ok(nodes(view()).find((n) => n.id === 'jevonsSettings.contents'), 'the contents are open')
  // A topic's link from under Settings puts Settings away.
  tap('topic/spec-battery')
  assert.equal(nodes(view()).some((n) => n.id === 'jevonsSettings.contents' || n.id === 'settings.form.layout'), false)
  assert.equal(saved().topics.selected.id, 'spec-battery')
  // (An expert's card shows the expert's own thread: back to the conversation for what follows.)
  vm.call('on_action', 'topics.clear', null)
})

// The car screen is hard to reach on purpose (a car, or a switch). `car/preview` shows it with
// nothing behind it, to look at (the owner, 2026-12-25, tidying what it says).
check('the car screen can be looked at without car mode: one tap, each state by a button, and back', () => {
  assert.equal(shows('[[car/preview]] end', 'end'), `${link('🚗\u00a0Car screen preview', 'car/preview')} end`)
  tap('car/preview')
  const text = () => nodes(view()).filter((n) => n.type === 'text' && n.text && n.opacity !== 0 && String(n.id).startsWith('car.')).map((n) => n.text)
  assert.deepEqual(text(), ['Hey Jevons', 'Preview 1 of 9'])
  assert.equal(nodes(view()).some((n) => n.id === 'chat.draft'), false, 'the whole screen, as on the road')
  vm.call('on_action', 'car.preview.next', null)
  assert.deepEqual(text(), ['Listening', 'Preview 2 of 9'])
  vm.call('on_action', 'car.preview.close', null)
  assert.ok(nodes(view()).some((n) => n.id === 'chat.draft'), 'and back to the conversation')
  assert.equal(shows('[[car]] fin', 'fin'), `${link('🚗\u00a0Car mode: turn on', 'car/on')} fin`, 'car mode itself was never on')
})

// "Things to check here" shows only in a car. `car/here` shows the car screen as it stands there,
// with the cards that are for the car now, and wakes none of them (the owner, 2026-12-25: "it
// should be limited to things that are relevant to my presence in the car").
check('the car screen as in the car, with the cards that are for it, without driving', () => {
  assert.equal(shows('[[car/here]] end', 'end'), `${link('🚗\u00a0In-the-car preview', 'car/here')} end`)
  const text = () => nodes(view()).filter((n) => (n.type === 'text' || n.type === 'button') && (n.text || n.title) && n.opacity !== 0 && String(n.id).startsWith('car.')).map((n) => n.text ?? n.title)
  tap('car/here')
  // This host has no ears: the word and the line under it both say so, and neither invites the phrase.
  const deaf = 'Not listening: this device cannot listen for “Hey Jevons”. Not heard on this phone yet.'
  assert.deepEqual(text(), ['Not listening', deaf, 'No card is waiting for the car, so nothing more would show.', 'Preview: as in the car', 'Close preview'])
  vm.call('on_action', 'car.preview.close', null)
  // One card is for the car, and the service holds it asleep while the owner is not in one.
  chat.exec("UPDATE topic SET needs_presence = 'car' WHERE id = 'drive-backup'")
  chat.exec("INSERT INTO hold (topic, kind, arg, reason, back, since) VALUES ('drive-backup', 'needs_presence', 'car', 'until you''re in the car', 'you''re in the car', 1)")
  chat.prepare('UPDATE topic_source SET version = ? WHERE pk = 1').run('v' + ++version)
  changed()
  tap('car/here')
  assert.deepEqual(text(), ['Not listening', deaf, '1 thing to check here', 'Arriving after 10 minutes away would chime once, 10 seconds after car mode starts.', 'Preview: as in the car', 'Close preview'])
  assert.equal(nodes(view()).some((n) => n.id === 'chat.draft'), false, 'the whole screen, as on the road')
  vm.call('on_action', 'car.checks', null)
  assert.deepEqual(text(), ['To check in the car', 'Drive backup', 'Back'], 'that card, and no other')
  vm.call('on_action', 'car.checks.back', null)
  vm.call('on_action', 'car.preview.close', null)
  assert.ok(nodes(view()).some((n) => n.id === 'chat.draft'), 'and back to the conversation')
  assert.equal(chat.prepare("SELECT count(*) AS n FROM hold WHERE topic = 'drive-backup'").get().n, 1, 'the card is still asleep: a preview is not being in the car')
  assert.equal(facts.query('SELECT count(*) AS n FROM presence_report')[0].n, 0, 'and this pad said nothing of where the owner is')
  chat.exec("DELETE FROM hold; UPDATE topic SET needs_presence = ''")
  chat.prepare('UPDATE topic_source SET version = ? WHERE pk = 1').run('v' + ++version)
  changed()
})

check('the dictation test is turned on and off by the owner, and says so', () => {
  const on = link('🧪\u00a0Dictation test: turn on', 'dictation-test/on')
  assert.equal(shows('[[dictation-test]] zz', 'zz'), `${on} zz`)
  tap('dictation-test/on')
  assert.match(toast(), /your next dictation will not be sent/)
  assert.equal(shows('[[dictation-test]] zz', 'zz'), `${link('🧪\u00a0Dictation test: turn off', 'dictation-test/off')} zz`)
  tap('dictation-test/off')
  assert.match(toast(), /works as usual/)
  assert.equal(shows('[[dictation-test]] zz', 'zz'), `${on} zz`)
})

check('a switch says how it stands and which way a tap goes, and does only that', () => {
  assert.equal(shows('[[car]] [[car/on]] [[car/off]] [[speaker]] [[speaker/off]] end', 'end'),
    `${link('🚗\u00a0Car mode: turn on', 'car/on')} ${link('🚗\u00a0Car mode: turn on', 'car/on')} 🚗\u00a0Car mode is off ${link('🔊\u00a0Speaker: turn on', 'speaker/on')} 🔊\u00a0Speaker is off end`)
  // Already there: said, nothing changed.
  tap('car/off')
  assert.equal(toast(), 'Car mode is off.')
  tap('speaker/on')
  assert.match(toast(), /Speaker on/)
  assert.equal(shows('[[speaker]] [[speaker/on]] end', 'end'), `${link('🔊\u00a0Speaker: turn off', 'speaker/off')} 🔊\u00a0Speaker is on end`)
  // The link drawn while it was off says "turn on": tapped now, it does not turn it off.
  tap('speaker/on')
  assert.equal(toast(), 'Speaker is on.')
  tap('speaker/off')
  assert.equal(shows('[[speaker]] end', 'end'), `${link('🔊\u00a0Speaker: turn on', 'speaker/on')} end`)
  tap('car/on')
  assert.ok(nodes(view()).some((n) => typeof n.id === 'string' && n.id.startsWith('car.')), 'the car screen is up')
  assert.equal(nodes(view()).some((n) => n.id === 'chat.draft'), false, 'and nothing to type in')
})

// MARK: An agent's request (padopen.luau)

let asked = 0
const ask = (address, { deadline = Date.now() + 120_000, state = 'show' } = {}) => {
  const id = 'q' + ++asked
  chat.prepare('INSERT INTO open_request (request_id, device_id, url, host, requested_at, deadline, state) VALUES (?, ?, ?, ?, ?, ?, ?)')
    .run(id, 'fold', 'jevons:' + address, address, Date.now(), deadline, state)
  vm.call('on_chat', { state: 'live' })
  return id
}
const outcome = (id) => { const r = facts.query('SELECT outcome, reason FROM open_outcome WHERE request_id = ?', [id])[0]; return r ? { ...r } : undefined }
const notes = () => facts.query('SELECT said, reply FROM command_note ORDER BY at, id').map((r) => ({ ...r }))

check('front sheet routes have a documented address or an explicit exception', () => {
  const routes = bundle.jevons.split('local front: any? = ')[1].split('-- End view routing.')[0]
  const docs = readFileSync(new URL('../../../docs/design/deep-links.md', import.meta.url), 'utf8')
  const rows = new Map([
    ['pairing.sheet', '| Pairing sheet |'],
    ['applets.sheet', '| Applet sheet |'],
    ['play.sheet', '| `play` |'],
    ['devices.sheet', '| `devices` |'],
    ['watch.sheet', '| `watch` |'],
    ['inverterwifi.sheet', '| Inverter setup sheet |'],
    ['teach.sheet', '| Voice check sheet |'],
    ['settings_sheet', '| `settings` |'],
    ['chat.crop_sheet', '| Crop sheet, image menu, and held-link menu |'],
    ['car.screen', '| `car/preview` |'],
  ])
  // These calls observe visibility or cancel work. Only the factories return a sheet.
  const observations = new Set(['voice.cancel_check', 'settings.shown', 'watch.shown', 'watch.is_open'])
  const frontViews = (source) => new Set([...source.replace(/--[^\n]*/g, '').matchAll(/\b([\w.]+)\(/g)]
    .map(([, route]) => route).filter((route) => !observations.has(route)))
  assert.deepEqual([...frontViews(routes)].sort(), [...rows.keys()].sort())
  assert.ok(frontViews(routes.replace('play.sheet()', 'play.panel()')).has('play.panel'))
  for (const [route, row] of rows) assert.ok(docs.includes(row), route)
})

check('an agent throws a switch with no tap, only one way at a time, and it is said in the conversation', () => {
  assert.deepEqual(outcome(ask('car')), { outcome: 'refused', reason: 'Say which way: car/on or car/off.' })
  assert.deepEqual(notes(), [])
  assert.equal(outcome(ask('dictation-test/on')).outcome, 'refused', 'an agent cannot hold back what the owner says')
  const off = ask('car/off')
  assert.equal(outcome(off).outcome, 'opened')
  assert.ok(nodes(view()).some((n) => n.id === 'chat.draft'), 'car mode is off again')
  assert.deepEqual(notes(), [{ said: '', reply: 'Car mode on Fold: turned off by an agent on the Mac.' }])
  // Already so: opened, and nothing more is said.
  assert.deepEqual(outcome(ask('car/off')), { outcome: 'opened', reason: 'Car mode is off.' })
  assert.equal(notes().length, 1)
})

check('an agent opens a place with no tap, once, and the pad says an agent did it', () => {
  vm.call('on_action', 'topics.clear', null)
  const id = ask('topic/Drive backup')
  assert.deepEqual(outcome(id), { outcome: 'opened', reason: '' })
  assert.equal(saved().topics.selected.id, 'drive-backup')
  assert.equal(toast(), 'Opened by an agent on the Mac')
  assert.equal(notes().length, 1, 'a place shown is not a line in the conversation')
  // The same row heard again (a sync, a reload) opens nothing more.
  vm.call('on_action', 'topics.clear', null)
  vm.call('on_chat', { state: 'live' })
  assert.equal(saved().topics.selected, undefined)
  assert.deepEqual(outcome(ask('topic/gone')), { outcome: 'refused', reason: 'That isn’t on this pad now.' })
  assert.deepEqual(outcome(ask('settings/about')), { outcome: 'opened', reason: '' })
  assert.ok(nodes(view()).find((n) => n.id === 'settings.form.about'))
  vm.call('on_action', 'jevons.settings.done', null)
})

check('a request is left alone past its deadline, behind another app, and in any state but its own', () => {
  assert.equal(outcome(ask('topic/spec-battery', { deadline: Date.now() - 60_000 })), undefined)
  assert.equal(outcome(ask('topic/spec-battery', { state: 'lapsed' })), undefined)
  // A page to open is never taken for a place, nor a place for a page.
  const page = ask('topic/spec-battery', { state: 'requested' })
  assert.equal(outcome(page).outcome, 'refused')
  assert.equal(state.opened, undefined, 'no browser was asked for it')
  assert.equal(saved().topics.selected, undefined)
  vm.call('on_lifecycle', 'background')
  const waiting = ask('topic/spec-battery')
  assert.equal(outcome(waiting), undefined, 'behind another app it waits')
  vm.call('on_lifecycle', 'active')
  assert.equal(outcome(waiting).outcome, 'opened')
  assert.equal(saved().topics.selected.id, 'spec-battery')
})

check('Play links reveal and save a game row, and launch exactly the chosen installed build', () => {
  vm.call('on_action', 'topics.clear', null)
  const build = { version: '1', code: 1, installer: '', updated: 0 }
  state.packages = {
    'com.squz.kiterally.dev': build,
    'com.squz.kiterally': { ...build, installer: 'com.android.vending' },
  }
  vm.call('on_lifecycle', 'active')
  tap('play/kite-rally/store')
  assert.equal(state.opened.package, 'com.squz.kiterally')
  assert.equal(outcome(ask('play')).outcome, 'opened')
  const scroll = () => nodes(view()).find((n) => n.id === 'play.scroll')
  const token = scroll().reveal_token
  assert.equal(outcome(ask('play/kite-rally')).outcome, 'opened')
  assert.equal(scroll().reveal, 'play.card.kite-rally')
  assert.ok(scroll().reveal_token > token)
  assert.equal(scroll().type, 'form', 'Play keeps the native grouped layout')
  assert.ok(nodes(view()).find((n) => n.id === 'play.card.kite-rally').background)
  assert.equal(facts.query("SELECT value FROM view_state WHERE name = 'sheet'")[0].value, 'play/kite-rally')
  assert.equal(outcome(ask('play/kite-rally/dev')).outcome, 'claimed')
  vm.invoke(state.openResult, { ok: true })
  assert.equal(state.opened.package, 'com.squz.kiterally.dev')
  assert.equal(outcome(ask('play/kite-rally/open')).outcome, 'refused')
  assert.equal(outcome(ask('play/kite-rally/details')).outcome, 'opened')
  assert.ok(nodes(view()).some((n) => n.id === 'playGameName'))
  vm.call('on_action', 'play.done', null)
  delete state.packages['com.squz.kiterally']
  vm.call('on_lifecycle', 'active')
  assert.equal(shows('Try [[play/kite-rally/store|Open Kite Rally (Store)]] now.', 'Try'),
    'Try Open Kite Rally (Store) now.')
  assert.equal(outcome(ask('play/kite-rally/store')).outcome, 'refused')
  assert.equal(state.opened.package, 'com.squz.kiterally.dev')
  state.packages = {}
  vm.call('on_lifecycle', 'active')
  delete state.opened
})

check('an agent launch in either address family waits for the host and is recorded in the conversation', () => {
  const build = { version: '1', code: 1, installer: 'com.android.vending', updated: 0 }
  state.packages = { 'com.squz.gamec': build }
  vm.call('on_lifecycle', 'active')
  assert.equal(outcome(ask('play')).outcome, 'opened')
  for (const address of ['game/gamec', 'play/gamec/store']) {
    const opens = state.opens
    const count = notes().length
    const id = ask(address)
    assert.equal(state.opened?.package, 'com.squz.gamec')
    assert.equal(outcome(id).outcome, 'claimed')
    assert.match(notes().at(-1).reply, /Starting GameC.*Store.*Fold.*agent/)
    vm.invoke(state.openResult, { ok: true })
    assert.deepEqual(outcome(id), { outcome: 'opened', reason: 'GameC (Store)' })
    assert.equal(notes().length, count + 1)
    assert.match(notes().at(-1).reply, /GameC.*Store.*Fold.*agent/)
    vm.call('on_chat', { state: 'live' })
    assert.equal(notes().length, count + 1)
    assert.equal(state.opens, opens + 1)
  }
  vm.call('on_action', 'play.done', null)
})

check('an asynchronous game launch failure makes the request and conversation say it failed', () => {
  const count = notes().length
  const id = ask('play/gamec/store')
  assert.equal(outcome(id).outcome, 'claimed')
  vm.invoke(state.openResult, { error: 'system refused to open it' })
  assert.equal(outcome(id).outcome, 'refused')
  assert.match(outcome(id).reason, /system refused to open it/)
  assert.equal(notes().length, count + 1)
  assert.match(notes().at(-1).reply, /GameC.*Store.*Fold.*system refused to open it/)
})

check('Play addresses name build kinds, including Old and Release', () => {
  const build = { version: '1', code: 1, installer: '', updated: 0 }
  state.packages = { 'com.quillfern.GameH': build, 'com.squz.kiterally': build }
  vm.call('on_lifecycle', 'active')
  delete state.opened
  for (const address of ['play/game-h/dev', 'play/kite-rally/store']) {
    assert.equal(outcome(ask(address)).outcome, 'refused', address)
  }
  assert.equal(state.opened, undefined)
  for (const [address, words, pkg] of [
    ['play/game-h/old', 'Open Game H (Old)', 'com.quillfern.GameH'],
    ['play/kite-rally/release', 'Open Kite Rally (Release)', 'com.squz.kiterally'],
  ]) {
    assert.equal(shows(`Try [[${address}]] now.`, 'Try'), `Try ${link('🎮\u00a0' + words, address)} now.`)
    tap(address)
    assert.equal(state.opened.package, pkg)
    vm.invoke(state.openResult, { ok: true })
  }
})

check('a wordless Play link to a game unavailable here reads as its name', () => {
  assert.equal(shows('Try [[play/gamec]] now.', 'Try'), 'Try GameC now.')
})

check('Calls only offers repairs for permissions and settings that need them', () => {
  const ready = { account: 'ready', fullscreen: true, dnd: true, channel: true, notifications: true }
  const actionIDs = ['call.account', 'call.fullscreen', 'call.channel', 'call.dnd', 'call.notifications']
  const actions = () => nodes(view()).map((n) => n.id).filter((id) => actionIDs.includes(id))
  try {
    state.callStatus = ready
    tap('settings/calls')
    assert.deepEqual(actions(), [])
    for (const word of ['phone account is ready', 'Full-screen calls are allowed', 'interrupt Do Not Disturb',
      'channel is set to alert', 'notifications are allowed']) assert.ok(drawn(word), word)
    for (const [missing, value, id] of [
      ['account', 'unverified', 'call.account'],
      ['fullscreen', false, 'call.fullscreen'],
      ['channel', false, 'call.channel'],
      ['dnd', false, 'call.dnd'],
      ['notifications', false, 'call.notifications'],
    ]) {
      state.callStatus = { ...ready, [missing]: value }
      assert.deepEqual(actions(), [id], missing)
    }
    state.callStatus = { ...ready, channel: false, dnd: false }
    assert.deepEqual(actions(), ['call.channel'], 'both repairs share one Android channel settings screen')
  } finally {
    vm.call('on_action', 'jevons.settings.done', null)
    delete state.callStatus
  }
})

check('Phone account repair clears the action on success or shows Android’s recovery instructions', () => {
  const problem = 'Android could not confirm the Jevons phone account. Restart Jevons and try the test call again.'
  try {
    state.callStatus = { account: 'unverified' }
    tap('settings/calls')
    vm.call('on_action', 'call.account', null)
    assert.equal(state.callRepair.setting, 'account')
    vm.invoke(state.callRepair.result, { error: problem })
    assert.match(toast(), /Restart Jevons and try the test call again/)
    vm.call('on_action', 'call.account', null)
    state.callStatus = { account: 'ready' }
    vm.invoke(state.callRepair.result, { ok: true })
    assert.ok(drawn('phone account is ready'))
    assert.ok(!nodes(view()).some((n) => n.id === 'call.account'))
  } finally {
    vm.call('on_action', 'jevons.settings.done', null)
    delete state.callRepair
    delete state.callStatus
  }
})

if (failures) process.exit(1)
console.log('deep links passed')
