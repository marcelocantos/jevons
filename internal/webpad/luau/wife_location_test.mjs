// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// A request to share with the owner's wife starts on the words alone. This
// holds which words those are, and what must not start one.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'

const source = (name) => readFileSync(new URL('../../padmod/bundle/' + name + '.luau', import.meta.url), 'utf8')
const modules = Object.fromEntries(['liveloc', 'json', 'facts', 'clock', 'phrase', 'acknowledge', 'state', 'system', 'decide'].map((n) => [n, source(n)]))
modules.wifetest = `
local liveloc = require("liveloc")
local S = require("state")
local app = {}
function app.start() S.platform = "android"; liveloc.start() end
function app.take(text) return liveloc.take(text) end
function app.sync() liveloc.sync({ state = "live" }) end
function app.action(id) return liveloc.action(id, nil) end
function app.problem() local why = liveloc.problem() return why end
function app.card() return liveloc.card() end
function app.badge(id) return liveloc.badge(id) end
function app.share_card(id, summary) return liveloc.share_card(id, summary) end
return app`

const chatDDL = readFileSync(new URL('../../service/chat.sql', import.meta.url), 'utf8')
async function pad({ publishes = true, seals = true } = {}) {
  const db = new DatabaseSync(':memory:'), chat = new DatabaseSync(':memory:')
  for (const [sql] of chatDDL.matchAll(/CREATE TABLE location_\w+ \([^;]+;/g)) chat.exec(sql)
  const idle = { on: false, request_id: '', signal_self: true, signal_wife: seals || undefined }
  const seen = { db, chat, starts: [], sheets: 0, stops: 0, status: idle }
  const args1 = (a) => (Array.isArray(a) ? a : [])
  const host = (name, args) => {
    switch (name) {
      case 'now': return 1
      case 'after': return 1
      case 'device_schema': for (const sql of args[0]) db.exec(sql); return true
      case 'device_exec': return Number(db.prepare(args[0]).run(...args1(args[1])).changes)
      case 'device_query': return db.prepare(args[0]).all(...args1(args[1])).map((r) => ({ ...r }))
      case 'chat_query': return chat.prepare(args[0]).all(...args1(args[1])).map((r) => ({ ...r }))
      case 'chat_info': return { state: 'live' }
      case 'live_location': return seen.status
      case 'live_location_start': seen.starts.push(args); return null
      case 'live_location_offer': seen.sheets++; return null
      case 'live_location_stop': seen.stops++; seen.status = idle; return null
      default: return null
    }
  }
  const publisher = publishes ? ['live_location', 'live_location_start', 'live_location_offer', 'live_location_stop'] : []
  const vm = await createVM({ hostNames: ['now', 'after', 'cancel', 'invalidate', 'pref', 'device_schema', 'device_exec', 'device_query', 'chat_query', 'chat_info', 'event', ...publisher], host })
  vm.load(modules, 'wifetest')
  vm.call('start')
  // The host's answer to the last start: publishing, link sealed.
  seen.answer = (id = 'aaaaaaaaaaaaaaaaaaaaaa') => {
    const [options, done] = seen.starts.at(-1)
    const until = options.until_ms ?? Date.now() + options.duration_ms
    seen.status = { ...idle, on: true, id, recipient: options.recipient, until, request_id: options.request_id ?? '' }
    vm.invoke(done, { id, until, sealed_secret: 'opaque' })
    return id
  }
  return Object.assign(seen, { vm })
}
const MIN = 60000, HOUR = 60 * MIN

// What each phrasing does, on a phone that can share. A number is the length
// of a share that starts at once; 'agent' leaves the words as a message.
const phrases = [
  ['Share my live location with my wife for the next half an hour', 30 * MIN],
  ['Share my live location with my wife for the next half an hour.', 30 * MIN],
  ['Hey Jevons, share my live location with my wife for the next half hour', 30 * MIN],
  ['send my wife my live location for an hour', HOUR],
  ['Send my live location to my wife for the next hour', HOUR],
  ['please share my live location with my wife for 30 minutes', 30 * MIN],
  ['share my live location with my wife for thirty minutes please', 30 * MIN],
  ['share my live location with my wife', HOUR],
  ['Send my wife my live location, thanks', HOUR],
  ['share my live location for two hours with my wife', 2 * HOUR],
  ['share with my wife my live location for 45 mins', 45 * MIN],
  ['share my location with my wife for an hour and a half', 90 * MIN],
  ['send my wife my location for 3 hours', 3 * HOUR],
  // What the owner said at the Fold: no space before the unit.
  ['Share my live location with my wife for 30min', 30 * MIN],
  ['share my live location with my wife for 2hrs', 2 * HOUR],
  ['share my live location with my wife for 1 hr', HOUR],
  ['Share my live location with my wife!', HOUR],
  ['Jevons, share my live location with my wife for 30 minutes!', 30 * MIN],

  // No time and not "live": where I am now, perhaps.
  ['send my wife my location', 'agent'],
  ['share my location with my wife', 'agent'],
  // A question, a quotation, a refusal, a condition, or part of more.
  ['Can you share my live location with my wife for an hour?', 'agent'],
  ['share my live location with my wife?', 'agent'],
  ['send my wife my live location?', 'agent'],
  ['"Share my live location with my wife for an hour"', 'agent'],
  ['“Share my live location with my wife for an hour”', 'agent'],
  // Any quoting or bracketing is about the words, not the words.
  ["'share my live location with my wife'", 'agent'],
  ["share my live location with my 'wife'", 'agent'],
  ['‘share my live location with my wife’', 'agent'],
  ['share my live location with my ‘wife’', 'agent'],
  ['share my live location with my wife’', 'agent'],
  ['`share my live location with my wife`', 'agent'],
  ['```share my live location with my wife```', 'agent'],
  ['(share my live location with my wife)', 'agent'],
  ['[share my live location with my wife]', 'agent'],
  ['{share my live location with my wife}', 'agent'],
  ['<share my live location with my wife>', 'agent'],
  ['share my live location with my wife (for an hour)', 'agent'],
  ['«share my live location with my wife»', 'agent'],
  ['„share my live location with my wife“', 'agent'],
  ['share my live location with my wife: for an hour', 'agent'],
  ['share my live location with my wife; for an hour', 'agent'],
  ['> share my live location with my wife', 'agent'],
  ['*share my live location with my wife*', 'agent'],
  ['share my live location with my wife\tfor an hour', 'agent'],
  ['share my live location with my wife\u00a0for an hour', 'agent'],
  ['share my live location with my wife\u200bfor an hour', 'agent'],
  ["don't share my live location with my wife", 'agent'],
  ['never send my wife my live location', 'agent'],
  ['share my live location with my wife when I leave', 'agent'],
  ['share my live location with my wife tomorrow for an hour', 'agent'],
  ['share my live location with my wife for an hour and tell her I am late', 'agent'],
  ['Test this phrase: share my live location with my wife for an hour', 'agent'],
  ['I said\nshare my live location with my wife', 'agent'],
  // A time it cannot be sure of, or one cut off.
  ['share my live location with my wife until five', 'agent'],
  ['share my live location with my wife for 1.5 hours', 'agent'],
  ['send my wife my live location for a while', 'agent'],
  ['share my live location with my wife for', 'agent'],
  ['share my live location with my wife for the next', 'agent'],
  // Someone else.
  ['share my live location with my wife and Sam for an hour', 'agent'],
  ["share my live location with my wife's sister for an hour", 'agent'],
  ['share my live location with my wifi for an hour', 'agent'],
  ['share my live location with her for an hour', 'agent'],
  ['share my live location with Sam for an hour', 'agent'],
  ["send my wife's sister my live location for an hour", 'who'],
  ['send my wife and Sam my live location for an hour', 'who'],
  ['send Sam my live location for an hour', 'who'],
  ['send me my live location for an hour', 'confirm'],
  // Longer or shorter than a share can be: said, never rounded.
  ['share my live location with my wife for 2 minutes', 'refused'],
  ['share my live location with my wife for 25 hours', 'refused'],
  ['share my live location with my wife for 0 minutes', 'refused'],
]
for (const [text, wanted] of phrases) {
  const p = await pad()
  const before = Date.now()
  const taken = p.vm.call('take', text)
  const after = Date.now()
  if (typeof wanted === 'number') {
    assert.equal(taken, true, text)
    assert.equal(p.starts.length, 1, text)
    const [options] = p.starts[0]
    assert.equal(options.recipient, 'your wife', text)
    assert.equal(options.signal_wife, true, text)
    assert.equal(options.signal_self, false, text)
    assert.ok(options.until_ms >= before + wanted - 1000 && options.until_ms <= after + wanted + 1000, text)
    assert.equal(p.vm.call('card'), null, 'nothing to tap: ' + text)
  } else {
    assert.equal(p.starts.length, 0, 'must not start: ' + text)
    assert.equal(taken, wanted !== 'agent', text)
    const asked = p.vm.call('card')?.children[0].text ?? ''
    if (wanted === 'who') assert.match(asked, /^Who is /, text)
    if (wanted === 'confirm') assert.match(asked, /Signal Note to Self for one hour\?/, text)
    if (wanted === 'refused') assert.match(p.vm.call('problem'), /^Nothing was shared\. .*five minutes to a day/, text)
  }
  p.vm.close()
}

// The words are read as UTF-8: a name keeps every byte (Й is D0 99, ę is
// C4 99, Ā is C4 80), and a curly apostrophe joins a word as a straight one does.
for (const name of ['Йоко', 'Ęva', 'Āna', 'O’Brien']) {
  const p = await pad()
  assert.equal(p.vm.call('take', `send ${name} my live location for an hour`), true, name)
  const asked = p.vm.call('card')?.children[0].text ?? ''
  assert.ok(asked.startsWith(`Who is ${name.replace("’", "").replace(/[A-Z]/g, (c) => c.toLowerCase())}?`), `${name}: ${asked}`)
  p.vm.close()
}

// Started: the link is a sealed fact, the topic says who and offers Stop,
// and the same words again start nothing more.
{
  const p = await pad()
  p.vm.call('take', 'share my live location with my wife for the next half an hour')
  p.vm.call('take', 'share my live location with my wife for the next half an hour')
  assert.equal(p.starts.length, 1, 'said twice before the phone answered')
  assert.equal(p.vm.call('problem'), null)
  const id = p.answer()
  assert.equal(p.sheets, 0, 'no share sheet')
  assert.deepEqual({ ...p.db.prepare('SELECT recipient, link, sealed_secret FROM location_share JOIN location_signal USING (share_id)').get() },
    { recipient: 'your wife', link: '', sealed_secret: 'opaque' })
  assert.equal(p.vm.call('badge', id).label, '30m')
  const card = p.vm.call('share_card', id).children
  assert.equal(card[0].text, 'Sharing with your wife')
  assert.match(card[1].text, /^Ends /)
  assert.equal(card.at(-1).title, 'Stop sharing')
  p.vm.call('take', 'send my wife my live location for an hour')
  assert.equal(p.starts.length, 1)
  assert.match(p.vm.call('problem'), /^Your wife can already see your live location, until /)
  p.vm.call('action', 'liveloc.dismiss')

  assert.equal(p.vm.call('take', 'Stop sharing my live location with my wife'), true)
  assert.equal(p.status.on, false, 'the phone stops publishing at once')
  assert.equal(p.db.prepare('SELECT count(*) n FROM location_stop WHERE share_id = ?').get(id).n, 1)
  assert.equal(p.db.prepare('SELECT count(*) n FROM location_signal').get().n, 0)
  p.vm.close()
}

// Sharing with someone else already: nothing is replaced, and it is said.
// Asking to stop hers does not stop theirs.
{
  const p = await pad()
  p.vm.call('take', 'send me my live location for an hour')
  p.vm.call('action', 'liveloc.signal')
  assert.deepEqual([p.starts[0][0].signal_self, p.starts[0][0].signal_wife], [true, undefined])
  p.answer()
  p.vm.call('take', 'share my live location with my wife')
  assert.equal(p.starts.length, 1)
  assert.match(p.vm.call('problem'), /Nothing was shared with your wife\. You are already sharing with Signal Note to Self/)
  p.vm.call('take', 'stop sharing my location with my wife')
  assert.equal(p.status.on, true)
  p.vm.close()
}

// The link never went: the Mac ends the share, and no pad says it was shared.
{
  const p = await pad()
  p.vm.call('take', 'share my live location with my wife')
  const id = p.answer()
  p.chat.prepare(`INSERT INTO location_sharing (share_id, device_id, recipient, started_at, until, stopped_at, stopped_by)
    VALUES (?, 'fold', 'your wife', ?, ?, ?, 'signal')`).run(id, Date.now(), Date.now() + HOUR, Date.now())
  p.chat.prepare('INSERT INTO location_signal_delivery (share_id, attempted_at, finished_at, problem) VALUES (?, 1, 2, ?)')
    .run(id, 'Choose your wife at the Mac first. It is a one-time step.')
  p.vm.call('sync')
  assert.equal(p.status.on, false, 'the phone stops publishing')
  // The service raises the topic, on every pad, with the reason in its header.
  assert.equal(p.vm.call('badge', id).label, 'Not shared')
  // The header says "not shared with your wife" and why; the card says it no
  // second time.
  const body = p.vm.call('share_card', id, 'reason').text
  assert.equal(body, 'Your phone has stopped sharing.')
  assert.doesNotMatch(body, /not shared/i)
  p.vm.close()
}

// The phone could not start: its own words.
{
  const p = await pad()
  p.vm.call('take', 'share my live location with my wife')
  p.vm.invoke(p.starts[0][1], { error: 'This device is not paired.' })
  assert.equal(p.vm.call('problem'), 'Nothing was shared with your wife. This device is not paired.')
  p.vm.close()
}

// From the Mac: nothing it writes starts a share with her. Only Note to Self
// starts unattended.
{
  const p = await pad()
  const ask = (id, who) => {
    p.chat.prepare(`INSERT INTO location_request (request_id, device_id, recipient, duration_ms, requested_at, deadline, state)
      VALUES (?, 'fold', ?, 1800000, ?, ?, 'requested')`).run(id, who, Date.now(), Date.now() + 120000)
    p.vm.call('sync')
  }
  for (const who of ['wife', '', 'Wife', 'your wife', 'friend', '__index', 'self,wife', 'signal_wife']) ask('bad' + who, who)
  p.vm.call('sync')
  assert.equal(p.starts.length, 0, 'a request row for her started a share')
  ask('mine', 'self')
  assert.equal(p.starts.length, 1)
  assert.deepEqual(p.starts[0][0], { request_id: 'mine', duration_ms: 1800000, recipient: 'Signal Note to Self', signal_self: true })
  p.vm.close()
}

// A pad that cannot publish leaves the words for the agent, which can ask
// the phone. A phone whose app is too old to seal for her says so.
{
  const ipad = await pad({ publishes: false })
  assert.equal(ipad.vm.call('take', 'share my live location with my wife'), false)
  ipad.vm.close()
  const old = await pad({ seals: false })
  assert.equal(old.vm.call('take', 'share my live location with my wife'), true)
  assert.equal(old.starts.length, 0)
  old.vm.close()
}
console.log(`${phrases.length} phrasings; only a whole request for her starts a share`)
