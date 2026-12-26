// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// Links that open another app at one thing in it (applink.luau; docs/design/app-links.md). The
// owner, 2026-12-25, of a card's link to Gmail's drafts on the web: "takes me to the web app, and by
// the time it forwards ... it's lost the fact that it was about drafts. Also ... can it be for that
// specific draft to be opened". The whole app runs here, with the service's rows in SQLite: a
// card's app link is a button, a tap on the Fold asks the host for the Gmail app's own link to that
// conversation (the form seen to open a draft on a phone), and every way that can fail ends on the
// web with the reason said, never on nothing.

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
const names = ['request', 'request_id', 'refresh', 'after', 'cancel', 'invalidate', 'event', 'keyboard', 'viewport', 'pan', 'pref', 'set_pref', 'now', 'log', 'connection', 'screen', 'measure_text', 'measure', 'field', 'watch', 'open', 'can_open', 'journal', 'set_journal', 'facts', 'permission', 'haptic', 'pad_state', 'chat_info', 'chat_query', 'device_schema', 'device_exec', 'device_query', 'play_audio']

// The Clientapp draft's thread, as the Gmail API names it, and as Gmail's own address for it does.
const THREAD = '1a2b3c4d5e6f7a8b'
const THREAD_DECIMAL = '1885667171979197067'
const ADDRESS = `app:gmail/thread/${THREAD}`
const ACCOUNT = 'owner.name+tag@example.com'

// One pad: its own replica of the service's rows, and what its host was asked to open. `answers`
// is how the host answers each open, in order (default: it opened).
async function pad(platform, { account = ACCOUNT, cardLinks, launch, installed } = {}) {
  const chat = new DatabaseSync(':memory:')
  for (const name of ['topic_identity', 'topic', 'topic_source', 'topic_selected', 'topic_choice', 'terminal_block', 'specialist_thread', 'remembered', 'open_request', 'command_note_shared',
    'machine_status', 'machine_metric', 'machine_workload', 'machine_incident', 'machine_sample']) {
    chat.exec(ddl.match(new RegExp(`CREATE TABLE ${name} \\([\\s\\S]*?\\);\\n`))[0])
  }
  const conversation = conversationReplica(undefined, { db: chat })
  const links = cardLinks ?? [{ label: 'Open the draft in Gmail', url: ADDRESS }, { label: 'The report', url: 'https://example.com/report' }]
  chat.prepare('INSERT OR IGNORE INTO topic_identity (id) VALUES (?)').run('clientapp')
  chat.prepare(`INSERT INTO topic (id, ord, badge, title, state, summary, ask, ask_hash, options, detail, answered_hash, snoozed_until, icon, links, asks, thread, repo, push_key, needs, fallback, secret, specialist_id, specialist_title, specialist_model)
    VALUES ('clientapp', 0, 'Clientapp sec', 'Clientapp security', 'in_progress', '', '', 'h-clientapp', '[]', '', '', 0, '', ?, 'null', '', '', '', '', 'null', 'null', '', '', '')`).run(JSON.stringify(links))
  chat.prepare(`INSERT INTO topic_source (pk, configured, version, error, snooze_options, focus, icons, links) VALUES (1, 1, 'v1', '', '[]', '', '{}', ?)`)
    .run(JSON.stringify({ ...(account ? { apps: { gmail: { account } } } : {}), ...(launch ? { launch } : {}) }))
  chat.prepare("INSERT INTO topic_selected (pk, topic_id, at, device_id, cleared_by, how) VALUES (1, '', 0, '', '', '')").run()
  const facts = deviceFacts(undefined)
  const callbacks = []
  const opened = []
  const answers = []
  const prefs = {}
  let vm
  const host = (name, args) => {
    switch (name) {
      case 'chat_info': return { state: 'live', seq: 1 }
      case 'chat_query': try { return chat.prepare(args[0]).all(...(Array.isArray(args[1]) ? args[1] : [])).map((r) => ({ ...r })) } catch { return facts.host.chat_query(...args) }
      case 'now': return Date.now() / 1000
      case 'viewport': return { scale: 1, rotation: 0, x: 0, y: 0, width: 420, height: 900 }
      case 'screen': return { width: 420, height: 900, safe: { top: 24, leading: 0, bottom: 20, trailing: 0 } }
      case 'connection': return { url: 'https://example.invalid', failed: false, has_token: false, has_pad_token: true }
      case 'measure_text': return { width: String(args[0]).length * 8, height: 19 }
      case 'request_id': return 'r' + Math.random().toString(16).slice(2)
      case 'after': if (typeof args[1] !== 'undefined') callbacks.push(args[1]); return callbacks.length
      case 'pref': return prefs[args[0]] ?? null
      case 'set_pref': prefs[args[0]] = args[1]; return null
      case 'pad_state': return true
      // Android says whether a package is there (installed: the packages that are); a host that
      // cannot say answers nothing.
      case 'can_open': return installed ? installed.includes(args[0]?.package) : null
      case 'open': {
        opened.push(args[0])
        // The host answers after the call returns, as a real one does (settle).
        pending.push([args[1], answers.shift() ?? { ok: true }])
        return null
      }
      default: return name in facts.host ? facts.host[name](...args) : null
    }
  }
  const pending = []
  vm = await createVM({ hostNames: names, host, variant: 'wasm' })
  vm.load(bundle, 'jevons')
  vm.call('init', { pad_id: 'lab-' + platform, platform, device_name: platform === 'android' ? 'Fold' : 'Pippa', capabilities: { chat_replica: true, open: true } })
  vm.call('on_status', { state: 'connected' })
  const changed = () => { vm.call('on_chat', { state: 'live' }); vm.call('view'); vm.call('view') }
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
  const view = () => nodes(vm.call('view'))
  // Lets the host answer every open asked so far (an answer may ask for another).
  const settle = () => { while (pending.length) { const [fn, res] = pending.shift(); if (fn) vm.invoke(fn, res) } }
  conversation.set({ configured: true, thread_id: 'scratch', title: 'Jevons', running: false, messages: [{ id: 'm1', position: 1, from: 'agent', text: 'Morning.' }] })
  changed()
  return {
    vm, opened, answers, changed, view, settle,
    reply: (text) => { conversation.set({ configured: true, thread_id: 'scratch', title: 'Jevons', running: false, messages: [{ id: 'm1', position: 1, from: 'agent', text }] }); changed() },
    texts: () => view().filter((n) => n.type === 'text' && typeof n.text === 'string').map((n) => n.text),
    // What the pad said of an open that was not what was asked (drawn once, wherever the toast is).
    toast: () => [...new Set(view().filter((n) => n.type === 'text' && typeof n.text === 'string' && /Opened in the browser|No app opened|does not know that app|links can open|Cannot open it|did not start|is not installed/.test(n.text)).map((n) => n.text))],
    card: () => { vm.call('on_action', 'topics.pick.clientapp', null); return view() },
    tapCard: () => { vm.call('on_action', 'topics.result.clientapp#1', null) },
  }
}

let failures = 0
async function check(name, fn) {
  try { await fn(); console.log(`ok    ${name}`) } catch (e) {
    failures++
    console.log(`FAIL  ${name}\n      ${e && e.stack ? e.stack.split('\n').slice(0, 6).join('\n      ') : e}`)
  }
}

const WEB = (account) => `https://mail.google.com/mail/u/${account}/#all/${THREAD}`
const ENCODED_ACCOUNT = 'owner.name%2Btag%40example.com'

await check('a card\'s app link is a button with the words the agent gave, beside a web link', async () => {
  const p = await pad('android')
  const card = p.card()
  const button = card.find((n) => n.id === 'topics.result.clientapp#1')
  assert.equal(button?.label, 'Open the draft in Gmail')
  assert.equal(card.find((n) => n.id === 'topics.result.clientapp#2')?.label, 'The report')
})

await check('on Android a tap asks for Gmail\'s own link to that conversation, aimed at the Gmail app', async () => {
  const p = await pad('android')
  p.card(); p.tapCard(); p.settle()
  assert.equal(p.opened.length, 1)
  const target = p.opened[0]
  assert.equal(target.package, 'com.google.android.gm')
  const url = new URL(target.url)
  assert.equal(url.origin + url.pathname, 'https://gmail.app.goo.gl/')
  // The form seen to open a draft's conversation in Gmail 2026.12 on a phone: the account by its
  // address, tf=cv, and the thread as th=#thread-f:<decimal>, all inside one link parameter.
  assert.equal(url.searchParams.get('link'), `https://mail.google.com/mail/?tf=cv&account=${ENCODED_ACCOUNT}#th=%23thread-f%3A${THREAD_DECIMAL}`)
  assert.equal(new URL(url.searchParams.get('link')).searchParams.get('account'), ACCOUNT)
  assert.equal([...url.searchParams.keys()].join(), 'link')
  assert.deepEqual(p.toast(), [])
})

await check('when the Gmail app does not take the link, the same thread opens on the web and the pad says so', async () => {
  const p = await pad('android')
  p.answers.push({ error: 'No app can open this' })
  p.card(); p.tapCard(); p.settle()
  assert.equal(p.opened.length, 2)
  assert.equal(p.opened[1], WEB(ENCODED_ACCOUNT))
  assert.deepEqual(p.toast(), ['Opened in the browser: the Gmail app did not take the link'])
  // And when nothing opens the web either, that is what is said.
  const q = await pad('android')
  q.answers.push({ error: 'No app can open this' }, { error: 'No app can open this' })
  q.card(); q.tapCard(); q.settle()
  assert.deepEqual(q.toast(), ['No app opened the link'])
})

await check('with no account told, Android opens the web and names what is missing', async () => {
  const p = await pad('android', { account: null })
  p.card(); p.tapCard(); p.settle()
  assert.deepEqual(p.opened, [`https://mail.google.com/mail/u/0/#all/${THREAD}`])
  assert.deepEqual(p.toast(), ['Opened in the browser: the Mac is not told which Gmail account to open (app_accounts in jevons.json)'])
})

await check('on iOS, where Gmail takes no link to a conversation, the thread opens on the web and the pad says why', async () => {
  const p = await pad('ios')
  p.card(); p.tapCard(); p.settle()
  assert.deepEqual(p.opened, [WEB(ENCODED_ACCOUNT)])
  assert.deepEqual(p.toast(), ['Opened in the browser: Gmail on this device takes no link to a conversation'])
})

await check('a reply\'s Markdown link to an app is drawn as a link, and its tap opens the app', async () => {
  const p = await pad('android')
  p.reply(`Ready: [the draft](${ADDRESS}). Not \`[x](${ADDRESS})\`, nor [drafts](app:gmail/drafts).`)
  assert.equal(p.texts().find((t) => t.includes('Ready:')),
    `Ready: [the draft](https://app.jevons.invalid/gmail/thread/${THREAD}). Not \`[x](${ADDRESS})\`, nor [drafts](app:gmail/drafts).`)
  p.vm.call('on_link', { url: `https://app.jevons.invalid/gmail/thread/${THREAD}`, hold: false })
  p.settle()
  assert.equal(p.opened.length, 1)
  assert.equal(p.opened[0].package, 'com.google.android.gm')
  // Held, it offers the same thread on the web (to open on the Mac), never the name a host knows it by.
  p.vm.call('on_link', { url: `https://app.jevons.invalid/gmail/thread/${THREAD}`, hold: true })
  assert.equal(p.view().find((n) => n.id === 'linkMenu.host.1')?.text, 'mail.google.com')
  const whole = JSON.stringify(p.view().filter((n) => typeof n.id === 'string' && n.id.startsWith('linkMenu')))
  assert.ok(whole.includes(THREAD), whole.slice(0, 600))
  assert.ok(!whole.includes('jevons.invalid'))
})

await check('an address of an app or a kind this pad does not know says so, and opens nothing', async () => {
  const p = await pad('android')
  p.vm.call('on_link', { url: 'https://app.jevons.invalid/maps/place/abc', hold: false })
  p.settle()
  assert.deepEqual(p.opened, [])
  assert.deepEqual(p.toast(), ['This version of Jevons does not know that app. Update it'])
  const q = await pad('android')
  q.vm.call('on_link', { url: 'https://app.jevons.invalid/gmail/label/abc', hold: false })
  q.settle()
  assert.deepEqual(q.opened, [])
  assert.deepEqual(q.toast(), ['That is not something Gmail links can open'])
})

await check('a thread id is written in decimal exactly, at any size', async () => {
  const vm = await createVM({ hostNames: names, host: () => null, variant: 'wasm' })
  vm.load({ state: bundle.state, applink: bundle.applink, main: 'local a = require("applink")\nreturn { d = function(h) return a.decimal(h) end }' }, 'main')
  for (const hex of ['0', '9', 'a', 'ff', '1a2b3c4d5e6f7a8c', THREAD, 'ffffffffffffffff', '0000000000000001']) {
    assert.equal(vm.call('d', hex), BigInt('0x' + hex).toString(), hex)
  }
})

await check('another module adds its own app, and one with no web form says it did not open instead of opening a browser', async () => {
  const opened = []
  const pending = []
  let answer = { ok: true }
  const host = (name, args) => {
    if (name === 'open') { opened.push(args[0]); pending.push(args[1]) }
    return null
  }
  const vm = await createVM({ hostNames: names, host, variant: 'wasm' })
  vm.load({ state: bundle.state, applink: bundle.applink, main: `
    local a = require("applink")
    local said = {}
    local function plan(kind, id, _account, platform)
      if kind ~= "doc" then return nil end
      return { native = if platform == "mac" then nil else "sketch://doc/" .. id, missing = if platform == "mac" then "it opens on a pad only" else nil }
    end
    return {
      add = function(key) return a.register(key, { name = "Sketch", plan = plan }) end,
      open = function(url) a.open(url, function(text, bad) table.insert(said, text) end) end,
      said = function() return table.concat(said, "|") end,
      web = function(url) return a.web(url) end,
    }` }, 'main')
  const settle = () => { while (pending.length) { const fn = pending.shift(); if (fn) vm.invoke(fn, answer) } }
  assert.equal(vm.call('add', 'sketch'), true)
  // A known app keeps its links, and a name no address could carry is refused.
  assert.equal(vm.call('add', 'gmail'), false)
  assert.equal(vm.call('add', 'Not A Name'), false)
  vm.call('open', 'app:sketch/doc/d1'); settle()
  assert.deepEqual(opened, ['sketch://doc/d1'])
  assert.equal(vm.call('said'), '')
  // The app is not there: nothing on the web to fall back to, so it says so and opens nothing else.
  answer = { error: 'No app can open this' }
  vm.call('open', 'app:sketch/doc/d2'); settle()
  assert.deepEqual(opened, ['sketch://doc/d1', 'sketch://doc/d2'])
  assert.equal(vm.call('said'), 'Sketch did not open the link')
  assert.equal(vm.call('web', 'app:sketch/doc/d1') ?? null, null)
})

// Starting an app (the owner, 2026-12-25, of a try card for a game: "[Is there a] facility that
// lets me start an app while the card is open, or from the card?"). The address names the app;
// what starts it on a device is data the service sends, not a list in the bundle.
const LAUNCH = {
  'kite-rally-dev': { name: 'Kite Rally Dev', android: 'com.squz.kiterally.dev' },
  'two-doors': { name: 'Two Doors', android: 'com.example.doors/.Front', ios: 'twodoors://' },
  'bad-package': { name: 'Bad', android: 'not a package', ios: 'https://example.com/' },
  'Not A Name': { name: 'Shouting', android: 'com.example.shout' },
}
const GAME = 'app:launch/app/kite-rally-dev'
const START = { label: 'Open Kite Rally Dev', url: GAME }
const launcher = (pkg, component) => ({
  action: 'android.intent.action.MAIN', categories: ['android.intent.category.LAUNCHER'], package: pkg,
  flags: ['activity_new_task', 'activity_reset_task_if_needed', 'activity_single_top'], ...(component ? { component } : {}),
  // The app is told it came from Jevons, and from which card.
  extras: { 'jevons.return_to': 'topic/clientapp' },
})

await check('a card\'s link that starts an app asks Android for that package\'s launcher, and says nothing when it starts', async () => {
  const p = await pad('android', { cardLinks: [START], launch: LAUNCH, installed: ['com.squz.kiterally.dev'] })
  assert.equal(p.card().find((n) => n.id === 'topics.result.clientapp#1')?.label, 'Open Kite Rally Dev')
  p.tapCard(); p.settle()
  assert.deepEqual(p.opened, [launcher('com.squz.kiterally.dev')])
  assert.deepEqual(p.toast(), [])
})

await check('an app started from a reply with no card open is told it came from the chat', async () => {
  const p = await pad('android', { cardLinks: [START], launch: LAUNCH, installed: ['com.squz.kiterally.dev'] })
  p.reply(`[Start it](${GAME})`)
  p.vm.call('on_link', { url: 'https://app.jevons.invalid/launch/app/kite-rally-dev' }); p.settle()
  assert.deepEqual(p.opened.map((o) => o.extras), [{ 'jevons.return_to': 'chat' }])
})

await check('an app that is not on the device is said on the card in place of its button', async () => {
  const p = await pad('android', { cardLinks: [START, { label: 'The report', url: 'https://example.com/report' }], launch: LAUNCH, installed: [] })
  const card = p.card()
  assert.equal(card.find((n) => n.id === 'topics.result.clientapp#1') ?? null, null)
  assert.equal(card.find((n) => n.id === 'topics.result.clientapp#1.gone')?.text, 'Kite Rally Dev is not installed on this device')
  // The other link keeps its place and its address.
  assert.equal(card.find((n) => n.id === 'topics.result.clientapp#2')?.label, 'The report')
  // The same link in a reply is still a link: tapped, nothing else opens and it says why.
  p.answers.push({ error: 'No app can open this' })
  p.reply(`[Start it](${GAME})`)
  p.vm.call('on_link', { url: 'https://app.jevons.invalid/launch/app/kite-rally-dev' }); p.settle()
  assert.equal(p.opened.length, 1)
  assert.deepEqual(p.toast(), ['Kite Rally Dev is not installed on this device'])
})

await check('a host that cannot say whether the app is there offers the button, and a start that fails says so', async () => {
  const p = await pad('android', { cardLinks: [START], launch: LAUNCH })
  assert.equal(p.card().find((n) => n.id === 'topics.result.clientapp#1')?.label, 'Open Kite Rally Dev')
  p.answers.push({ error: 'No app can open this' })
  p.tapCard(); p.settle()
  assert.equal(p.opened.length, 1)
  assert.deepEqual(p.toast(), ['Kite Rally Dev did not start. Is it installed on this device?'])
})

await check('an app with no link of its own on an iPad is said on the card, and one with a link is opened by it', async () => {
  const p = await pad('ios', { cardLinks: [START, { label: 'Open Two Doors', url: 'app:launch/app/two-doors' }], launch: LAUNCH })
  const card = p.card()
  assert.equal(card.find((n) => n.id === 'topics.result.clientapp#1') ?? null, null)
  assert.equal(card.find((n) => n.id === 'topics.result.clientapp#1.gone')?.text, 'Kite Rally Dev has nothing that starts it on this iPad or iPhone')
  p.vm.call('on_action', 'topics.result.clientapp#2', null); p.settle()
  assert.deepEqual(p.opened, ['twodoors://'])
  // Tapped in a reply, the one with no way in opens nothing and says why.
  p.vm.call('on_link', { url: 'https://app.jevons.invalid/launch/app/kite-rally-dev' }); p.settle()
  assert.equal(p.opened.length, 1)
  assert.deepEqual(p.toast(), ['Cannot open it: Kite Rally Dev has nothing that starts it on this iPad or iPhone'])
})

await check('an activity is named when the list gives one; a name not listed, or an entry that is not a package, starts nothing', async () => {
  const links = ['two-doors', 'nobody', 'bad-package'].map((n) => ({ label: 'Open ' + n, url: 'app:launch/app/' + n }))
  const p = await pad('android', { cardLinks: links, launch: LAUNCH })
  p.card()
  p.vm.call('on_action', 'topics.result.clientapp#1', null); p.settle()
  assert.deepEqual(p.opened, [launcher('com.example.doors', 'com.example.doors/.Front')])
  p.vm.call('on_action', 'topics.result.clientapp#2', null); p.settle()
  assert.equal(p.opened.length, 1)
  assert.deepEqual(p.toast(), ['Cannot open it: no app is listed under that name on this pad'])
  // "bad-package" has nothing this device can start: said on the card, no button.
  assert.equal(p.view().find((n) => n.id === 'topics.result.clientapp#3.gone')?.text, 'Bad has nothing that starts it on this device')
  // On an iPad its web address is not a way to start an app either.
  const q = await pad('ios', { cardLinks: links, launch: LAUNCH })
  assert.equal(q.card().find((n) => n.id === 'topics.result.clientapp#3.gone')?.text, 'Bad has nothing that starts it on this iPad or iPhone')
})

if (failures) { console.log(`\n${failures} failed`); process.exit(1) }
console.log('\napp links: all passed')
