// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// What is listed as active follows the host for this device's own share: a leftover
// sqlpipe fact after a process death must not say Sharing, and Luau start
// writes location_stop. Another device's row in location_sharing still
// shows, with Stop, even when this Android host is not publishing.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'
import { follower, trueNow } from './wallclock.mjs'
const follow = follower()

const dir = new URL('../../padmod/bundle/', import.meta.url)
const source = (name) => readFileSync(new URL(name + '.luau', dir), 'utf8')
const modules = {
  liveloc: source('liveloc'),
  json: source('json'), facts: source('facts'),
  clock: source('clock'),
  phrase: source('phrase'),
  owner: source('owner'),
  acknowledge: source('acknowledge'),
  state: source('state'),
  system: source('system'),
  decide: source('decide'),
  liveloctest: `
local liveloc = require("liveloc")
local app = {}
function app.start() liveloc.start() end
function app.card() return liveloc.card() end
function app.active()
  local out = {}
  for _, share in liveloc.shares() do
    local id = share.share_id
    local badge = liveloc.badge(id)
    local card = liveloc.share_card(id)
    local warning = nil
    for _, node in card.children do
      if node.color == "red" then warning = node.text end
    end
    table.insert(out, { key = id, title = card.children[#card.children].title, text = card.children[1].text, detail = warning or badge.label, attention = string.find(badge.label, "⚠") ~= nil })
  end
  return out
end
function app.frame(id, front, open)
  liveloc.begin_view(front)
  local badge = liveloc.badge(id)
  local card = if open then liveloc.share_card(id) else nil
  liveloc.end_view()
  return {badge=badge, card=card}
end
function app.stop_one(key)
  liveloc.action("liveloc.stop." .. key, nil)
end
function app.fix(ev) liveloc.on_fix(ev) end
function app.on_share(ev) liveloc.on_share(ev) end
function app.stop() liveloc.stop() end
function app.action(id) return liveloc.action(id, nil) end
function app.take(text) return liveloc.take(text) end
function app.sync(info)
  require("state").platform = "android"
  liveloc.sync(info)
end
return app`,
}

const db = new DatabaseSync(':memory:')
const chat = new DatabaseSync(':memory:')
chat.exec(`CREATE TABLE location_sharing (
  pk INTEGER PRIMARY KEY,
  share_id TEXT NOT NULL UNIQUE,
  device_id TEXT NOT NULL,
  recipient TEXT NOT NULL,
  started_at INTEGER NOT NULL,
  until INTEGER NOT NULL,
  stopped_at INTEGER NOT NULL DEFAULT 0,
  stopped_by TEXT NOT NULL DEFAULT ''
)`)
chat.exec('CREATE TABLE location_signal_delivery (share_id TEXT UNIQUE, finished_at INTEGER, problem TEXT)')
let start, sheets = 0, up = 1
let hostOn = false
let every = 60
let hostShare = { id: '', recipient: '', until: 0 }
// What the host says of its uploads (uploaded_at: wall ms of the relay's last answer) and of the network.
let uploads = { uploaded_at: 0, failing: false }
let online = true
let nextTimer = 0, cancelled = 0
let chatState = { state: 'live' }
const timers = new Map(), reads = []
const host = (name, args) => {
  switch (name) {
    case 'now': return follow(up)
    case 'after':
      timers.set(++nextTimer, args)
      return nextTimer
    case 'cancel': timers.delete(args[0]); return null
    case 'location_reader': return 'synthetic-public-key'
    case 'location_read': reads.push(args); return null
    case 'location_read_cancel': cancelled++; return null
    case 'invalidate': return null
    case 'pref': return null
    case 'device_schema':
      for (const sql of args[0]) db.exec(sql)
      return true
    case 'device_exec':
      db.prepare(args[0]).run(...(Array.isArray(args[1]) ? args[1] : []))
      return 1
    case 'device_query':
      return db.prepare(args[0]).all(...(Array.isArray(args[1]) ? args[1] : [])).map((r) => ({ ...r }))
    case 'chat_query':
      return chat.prepare(args[0]).all(...(Array.isArray(args[1]) ? args[1] : [])).map((r) => ({ ...r }))
    case 'live_location_start':
      start = args
      return null
    case 'live_location_offer':
      sheets++
      return null
    case 'live_location':
      return { signal_self: true, every, on: hostOn, id: hostShare.id, recipient: hostShare.recipient, until: hostShare.until, ...uploads }
    case 'facts':
      return args[0] === 'network' ? { online } : null
    case 'live_location_stop':
      hostOn = false
      hostShare = { id: '', recipient: '', until: 0 }
      return null
    case 'chat_info':
      return chatState
    default:
      return null
  }
}

const vm = await createVM({
  hostNames: ['now', 'after', 'cancel', 'location_reader', 'location_read', 'location_read_cancel', 'invalidate', 'pref', 'device_schema', 'device_exec', 'device_query', 'chat_query', 'live_location_start', 'live_location_offer', 'live_location', 'live_location_stop', 'chat_info', 'facts', 'event'],
  host,
})
vm.load(modules, 'liveloctest')
const listed = () => Object.values(vm.call('active') ?? {})

hostOn = true
vm.call('start')
const until = Date.now() + 60 * 60 * 1000
db.prepare('INSERT INTO location_share (share_id, recipient, started_at, until, link, at) VALUES (?, ?, ?, ?, ?, ?)')
  .run('abcdefghijklmnopqrstuv', 'Solomon', Date.now(), until, '', Date.now())

db.prepare("INSERT INTO location_share(share_id,recipient,started_at,until,at) VALUES('stale','Sam',1,2,1)").run()
hostOn = false
vm.call('start')
assert.equal(db.prepare("SELECT count(*) AS n FROM location_share WHERE share_id='stale'").get().n, 0)
assert.equal(db.prepare("SELECT cause FROM location_interruption").get().cause, 'interrupted')
const stops = db.prepare('SELECT share_id FROM location_stop').all()
assert.equal(stops.length, 1, 'Luau start writes location_stop when the host is idle')
assert.equal(stops[0].share_id, 'abcdefghijklmnopqrstuv')
assert.equal(listed().length, 0, 'the card does not say Sharing when nothing is publishing')

db.prepare('DELETE FROM location_stop').run()
hostOn = true
vm.call('on_share', { on: true, recipient: 'Solomon', until })
const [card] = listed()
assert.ok(card, 'a publishing host still shows the card')
assert.match(card.text, /Sharing with Solomon/)

hostOn = false
vm.call('on_share', { on: false })
assert.equal(listed().length, 0, 'the card drops Sharing as soon as the host stops')

// Non-publishing Android host: another device's share is a shared fact.
const otherId = 'otherdeviceShareIdxxxx'
const otherUntil = Date.now() + 45 * 60 * 1000
chat.prepare('INSERT INTO location_sharing (share_id, device_id, recipient, started_at, until, stopped_at, stopped_by) VALUES (?, ?, ?, ?, ?, 0, ?)')
  .run(otherId, 'pippa', 'Solomon', Date.now(), otherUntil, '')
hostOn = false
vm.call('on_share', { on: false })
const [otherCard] = listed()
assert.ok(otherCard, 'a non-publishing Android host still shows another device\'s share')
assert.match(otherCard.text, /Sharing with Solomon/)
assert.equal(otherCard.title, 'Stop sharing')

vm.call('stop')
const afterStop = db.prepare('SELECT share_id FROM location_stop WHERE share_id = ?').all(otherId)
assert.equal(afterStop.length, 1, 'Stop on a non-publishing host writes location_stop for the other device\'s share')
assert.equal(listed().length, 0, 'the card drops once this device writes location_stop')

chat.prepare('DELETE FROM location_sharing').run()
db.prepare('DELETE FROM location_stop').run()
chat.prepare('INSERT INTO location_sharing (share_id, device_id, recipient, started_at, until, stopped_at, stopped_by) VALUES (?, ?, ?, ?, ?, 0, ?)')
  .run(otherId, 'pippa', 'Solomon', Date.now(), otherUntil, '')
assert.equal(vm.call('take', 'stop sharing my location'), true)
const afterVoice = db.prepare('SELECT share_id FROM location_stop WHERE share_id = ?').all(otherId)
assert.equal(afterVoice.length, 1, 'voice stop on a non-publishing host writes location_stop')
// What a recogniser adds is no part of the command (2026-12-22, "This is my home—").
for (const said of ['Stop sharing my location—', 'stop sharing my location…', 'Stop sharing my location.', '  stop sharing my location  ',
  '“Stop sharing my location”', 'Stop sharing my live location!', 'stop sharing location -']) {
  db.prepare('DELETE FROM location_stop').run()
  assert.equal(vm.call('take', said), true, said)
  assert.equal(db.prepare('SELECT share_id FROM location_stop WHERE share_id = ?').all(otherId).length, 1, said)
}
for (const said of ['stop sharing my location—with anyone', 'please stop sharing my location… now']) {
  db.prepare('DELETE FROM location_stop').run()
  assert.equal(vm.call('take', said), false, said)
  assert.equal(db.prepare('SELECT share_id FROM location_stop WHERE share_id = ?').all(otherId).length, 0, said)
}

// Own leftover stays hidden; another device's row still shows.
// Isolate mine[id]: recover_dead_share only stops a live location_share
// row, and start would write location_stop. An own id still in
// location_share, with no location_stop, and a newer started_at than
// the other device's row, must still be hidden by the own-share filter.
chat.prepare('DELETE FROM location_sharing').run()
db.prepare('DELETE FROM location_stop').run()
db.prepare('DELETE FROM location_share').run()
const ownId = 'owndeadshareidxxxxxxxx'
db.prepare('INSERT INTO location_share (share_id, recipient, started_at, until, link, at) VALUES (?, ?, ?, ?, ?, ?)')
  .run(ownId, 'Mallory', Date.now() - 120000, Date.now() - 60000, '', Date.now())
chat.prepare('INSERT INTO location_sharing (share_id, device_id, recipient, started_at, until, stopped_at, stopped_by) VALUES (?, ?, ?, ?, ?, 0, ?)')
  .run(otherId, 'pippa', 'Solomon', Date.now() - 5000, otherUntil, '')
chat.prepare('INSERT INTO location_sharing (share_id, device_id, recipient, started_at, until, stopped_at, stopped_by) VALUES (?, ?, ?, ?, ?, 0, ?)')
  .run(ownId, 'fold', 'Mallory', Date.now(), until, '')
hostOn = false
const [mixed] = listed()
assert.equal(db.prepare('SELECT share_id FROM location_stop').all().length, 0, 'this case does not hide the own row by writing location_stop')
assert.ok(mixed, 'another device\'s share still shows beside a dead own share')
assert.match(mixed.text, /Sharing with Solomon/)
assert.doesNotMatch(mixed.text, /Mallory/)

// Publishing prefers this device's own share, so Stop ends it.
db.prepare('DELETE FROM location_stop').run()
db.prepare('DELETE FROM location_share').run()
chat.prepare('DELETE FROM location_sharing').run()
const mine = 'publishingshareidxxxxx'
db.prepare('INSERT INTO location_share (share_id, recipient, started_at, until, link, at) VALUES (?, ?, ?, ?, ?, ?)')
  .run(mine, 'Ada', Date.now() - 5000, until, '', Date.now())
chat.prepare('INSERT INTO location_sharing (share_id, device_id, recipient, started_at, until, stopped_at, stopped_by) VALUES (?, ?, ?, ?, ?, 0, ?)')
  .run(mine, 'fold', 'Ada', Date.now() - 5000, until, '')
chat.prepare('INSERT INTO location_sharing (share_id, device_id, recipient, started_at, until, stopped_at, stopped_by) VALUES (?, ?, ?, ?, ?, 0, ?)')
  .run(otherId, 'pippa', 'Solomon', Date.now(), otherUntil, '')
hostOn = true
vm.call('on_share', { on: true, recipient: 'Ada', until })
const [ownCard] = listed()
assert.ok(ownCard, 'a publishing host shows a card')
assert.match(ownCard.text, /Sharing with Ada/)
vm.call('stop')
const stoppedOwn = db.prepare('SELECT share_id FROM location_stop').all().map((r) => r.share_id)
assert.deepEqual(stoppedOwn, [mine], 'Stop while publishing ends this device\'s share, not another device\'s')

// Host published, but Luau never wrote location_share (mint callback
// dropped when the VM was replaced). The card and Stop still show.
db.prepare('DELETE FROM location_stop').run()
db.prepare('DELETE FROM location_share').run()
chat.prepare('DELETE FROM location_sharing').run()
const orphan = 'orphanedpublishsharexxx'
const orphanUntil = Date.now() + 50 * 60 * 1000
hostOn = true
hostShare = { id: orphan, recipient: 'Solomon', until: orphanUntil }
const [orphanCard] = listed()
assert.ok(orphanCard, 'a publishing host with no own row still shows the card')
assert.match(orphanCard.text, /Sharing with Solomon/)
assert.equal(orphanCard.title, 'Stop sharing')
const written = db.prepare('SELECT share_id, recipient FROM location_share WHERE share_id = ?').all(orphan)
assert.equal(written.length, 1, 'the missing location_share fact is written from the host status')
assert.equal(written[0].recipient, 'Solomon')
vm.call('stop')
const stoppedOrphan = db.prepare('SELECT share_id FROM location_stop WHERE share_id = ?').all(orphan)
assert.equal(stoppedOrphan.length, 1, 'Stop ends the host-published share that had no own row')
assert.equal(listed().length, 0, 'the card drops after stopping a host-published share with no prior own row')

assert.equal(vm.call('take', 'send me my live location for an hour'), true)
const buttons = vm.call('card').children[1].children
assert.deepEqual(buttons.map(b => b.title), ['Send to my Signal', 'Cancel'])
assert.equal(start, undefined)
vm.call('action', buttons[0].id)
assert.equal(start[0].signal_self, true)
assert.equal(start[0].recipient, 'Signal Note to Self')
hostOn = true
hostShare = { id: 'self', recipient: start[0].recipient, until: start[0].until_ms }
vm.invoke(start[1], { ...hostShare, sealed_secret: 'opaque' })
assert.equal(sheets, 0)
assert.equal(db.prepare("SELECT link FROM location_share WHERE share_id = 'self'").get().link, '')
assert.equal(db.prepare("SELECT sealed_secret FROM location_signal WHERE share_id = 'self'").get().sealed_secret, 'opaque')
assert.equal(vm.call('card'), null, 'a running share puts no card over the chat')
let [own] = listed()
assert.deepEqual([own.text, own.detail, own.attention], ['Sharing with Signal Note to Self', '1h 00m', false])
// Signal has not answered in two minutes: it stands out.
up += 125
;[own] = listed()
assert.equal(own.attention, true)
assert.match(own.detail, /The link has not reached Signal\./)
chat.exec("INSERT INTO location_signal_delivery VALUES ('self', 123, 'Check the Mac policy.')")
assert.match(listed()[0].detail, /Check the Mac policy/)
assert.equal(listed()[0].attention, true)
chat.exec("UPDATE location_signal_delivery SET problem = ''")
assert.deepEqual([listed()[0].detail, listed()[0].attention], ['58m', false], 'sent: nothing to say but the time')
// No position for five minutes: it stands out, until one comes.
up += 301
assert.match(listed()[0].detail, /no position for \d minutes\./)
assert.equal(listed()[0].attention, true)
every = 300
assert.equal(listed()[0].attention, false, 'a slower rate is not a stall')
every = 60
vm.call('fix', { error: 'x' })
assert.equal(listed()[0].attention, true, 'an error is not a position')
vm.call('fix', { lat: 0, lon: 0 })
assert.equal(listed()[0].attention, false)
// Uploads. Pin the wall clock for this block: the module reads Date.now, and a
// stall between a row and the read must not turn "20 seconds ago" into "a minute".
const pinned = Date.now()
const savedNow = Date.now
Date.now = () => pinned
try {
  const ago = (seconds) => pinned - seconds * 1000
  const said = () => listed()[0]
  uploads = { uploaded_at: ago(6 * 60), failing: false }
  assert.equal(said().attention, false, 'a long quiet at rest, with nothing failing, is not a fault')
  uploads = { uploaded_at: ago(20), failing: true }
  assert.equal(said().attention, false, 'one failed try, with an answer 20 seconds ago, is not a fault')
  uploads = { uploaded_at: ago(61), failing: true }
  assert.equal(said().attention, true, 'a minute of failing since the last answer is')
  assert.match(said().detail, /^Your location isn't getting out: the location server is not answering\./)
  online = false
  assert.match(said().detail, /^Your location isn't getting out: the phone is offline\./)
  for (const i of listed()) assert.ok(!/coordinates|token|https?:/i.test(i.detail), 'no secret in the words')
  uploads = { uploaded_at: ago(0), failing: false }
  online = true
  assert.equal(said().attention, false, 'it clears by itself when uploads resume')
  assert.match(said().detail, /^\d+m$/)
  uploads = { uploaded_at: 0, failing: true }
  assert.equal(said().attention, false, 'a share that has not been answered yet is judged by its own start, not a missing time')
  uploads = { uploaded_at: 0, failing: false }
} finally {
  Date.now = savedNow
}
// Another device's share beside it: both listed, each with its own Stop.
chat.prepare('DELETE FROM location_sharing').run()
chat.prepare('INSERT INTO location_sharing (share_id, device_id, recipient, started_at, until, stopped_at, stopped_by) VALUES (?, ?, ?, ?, ?, 0, ?)')
  .run('elsewhere', 'pippa', 'Solomon', Date.now(), otherUntil, '')
assert.deepEqual(listed().map(i => i.key), ['self', 'elsewhere'])
vm.call('stop_one', 'elsewhere')
assert.equal(hostOn, true, 'stopping the other leaves this one running')
assert.deepEqual(listed().map(i => i.key), ['self'])
vm.call('stop')
db.exec("INSERT OR IGNORE INTO location_person (spoken, name, at) VALUES ('sam', 'Sam', 1)")
vm.call('take', 'send Sam my live location')
vm.call('action', 'liveloc.share')
assert.equal(start[0].signal_self, false)
vm.invoke(start[1], { id: 'sam', until: start[0].until_ms })
assert.equal(sheets, 1)
assert.equal(db.prepare("SELECT count(*) AS n FROM location_signal WHERE share_id = 'sam'").get().n, 0)

// What the owner calls someone in messages names them here too, by the name
// it means; a name that could be several does not. One that a program entered,
// and the owner never approved a message by, is offered and not taken.
chat.exec('CREATE TABLE remembered (source TEXT, key TEXT, value TEXT, at INTEGER)')
chat.prepare("INSERT INTO remembered VALUES ('nickname', 'kit', ?, 1), ('nickname', 'lee', ?, 1), ('nickname', 'bo', ?, 1)")
  .run(JSON.stringify({ alias: 'Kit', names: ['Lee Example'], name: 'Lee Example', approved: true }), JSON.stringify({ alias: 'Lee', names: ['Lee Example', 'Lee Another'] }),
    JSON.stringify({ alias: 'Bo', names: ['Lee Another'], name: 'Lee Another' }))
start = undefined
vm.call('take', 'send Lee my live location')
vm.call('action', 'liveloc.share')
assert.equal(start, undefined, 'which Lee is not known')
vm.call('take', 'send Kit my live location')
assert.match(JSON.stringify(vm.call('card')), /with Lee Example \(“Kit”\) for/, 'the card says who the name stands for')
vm.call('action', 'liveloc.share')
assert.equal(start[0].recipient, 'Lee Example')
start = undefined
vm.call('take', 'send Bo my live location')
vm.call('action', 'liveloc.share')
assert.equal(start, undefined, 'a name nobody approved shares nothing')
assert.match(JSON.stringify(vm.call('card')), /Who is Bo\?.*Lee Another/)
assert.equal(db.prepare("SELECT count(*) AS n FROM location_person WHERE spoken = 'bo'").get().n, 0, 'and is not kept as the owner\'s choice')
vm.call('action', 'liveloc.person.1')
vm.call('action', 'liveloc.share')
assert.equal(start[0].recipient, 'Lee Another')
start = undefined

// A pad-started share stops when the Mac has recorded it stopped, even
// with no location_request row. stopped_at = 0 is not a stop. A failed
// read is not either: this case is the positive sighting.
const remoteId = 'remotestoppedsharexxxx'
hostOn = true
hostShare = { id: remoteId, recipient: 'Ada', until: Date.now() + 60 * 60 * 1000 }
chat.prepare('INSERT INTO location_sharing (share_id, device_id, recipient, started_at, until, stopped_at, stopped_by) VALUES (?, ?, ?, ?, ?, 0, ?)')
  .run(remoteId, 'fold', 'Ada', Date.now(), hostShare.until, '')
vm.call('sync', { state: 'live' })
assert.equal(hostOn, true, 'a live share with stopped_at = 0 keeps publishing')
chat.prepare('UPDATE location_sharing SET stopped_at = ? WHERE share_id = ?').run(Date.now(), remoteId)
vm.call('sync', { state: 'live' })
assert.equal(hostOn, false, 'stopped_at > 0 stops the publishing host')

const deliveredId = 'deliveredsignalsecretxx'
db.prepare('INSERT INTO location_signal (share_id, sealed_secret) VALUES (?, ?)').run(deliveredId, 'opaque-delivered')
chat.prepare('INSERT INTO location_signal_delivery (share_id, finished_at, problem) VALUES (?, ?, ?)').run(deliveredId, Date.now(), '')
vm.call('sync', { state: 'live' })
assert.equal(db.prepare('SELECT count(*) AS n FROM location_signal WHERE share_id = ?').get(deliveredId).n, 0, 'a finished delivery drops the sealed secret')

const expiredId = 'expiredsignalsecretxxxx'
db.prepare('INSERT INTO location_share (share_id, recipient, started_at, until, link, at) VALUES (?, ?, ?, ?, ?, ?)')
  .run(expiredId, 'Ada', Date.now() - 120000, Date.now() - 1000, '', Date.now())
db.prepare('INSERT INTO location_signal (share_id, sealed_secret) VALUES (?, ?)').run(expiredId, 'opaque-expired')
vm.call('sync', { state: 'live' })
assert.equal(db.prepare('SELECT count(*) AS n FROM location_signal WHERE share_id = ?').get(expiredId).n, 0, 'an expired share drops its sealed secret')

// The pad reads only while the card is showing. A response arriving after
// close cannot resurrect the map, issue another read or leave a SQL row.
chat.exec("CREATE TABLE location_access(share_id TEXT UNIQUE, envelope TEXT)")
chat.exec("INSERT INTO location_access VALUES('viewer','wrapped')")
chat.prepare("INSERT INTO location_sharing(share_id,device_id,recipient,started_at,until) VALUES('viewer','phone','Sam',?,?)")
  .run(Date.now(), Date.now() + 86400000)
const writes = () => db.prepare('SELECT total_changes() AS n').get().n
const beforeFrame = writes(), initialTimers = [...timers.keys()]
const frame = (front, open) => vm.call('frame','viewer',front,open)
const mapIn = view => view.card?.children.find(n => n.type === 'map')
const fix = {at:Date.now(),seq:1,lat:10,lon:20,acc:7,every:5}
frame(true,false)
assert.equal(reads.length,0)
assert.equal(mapIn(frame(true,true)),undefined)
assert.equal(reads.length,1)
vm.invoke(reads[0][3],fix)
const node = mapIn(frame(true,true))
assert.deepEqual(node.markers,[{lat:10,lon:20}])
assert.equal(node.zoom,16)
const age = () => frame(true,true).card.children.find(n => n.id === 'liveloc.age.viewer').text
const firstAge = age()
up += 60
assert.notEqual(age(), firstAge, 'the same native label reflects the older fix')
assert.equal(mapIn(frame(false,true)),undefined)
assert.equal(cancelled,1)
assert.deepEqual([...timers.keys()],initialTimers,'no background countdown or read timer')
assert.equal(mapIn(frame(true,true)),undefined)
assert.equal(reads.length,2)
frame(true,false)
assert.equal(cancelled,2)
vm.invoke(reads[1][3],fix)
assert.equal(mapIn(frame(true,true)),undefined)
assert.equal(reads.length,3)
assert.equal(writes(),beforeFrame,'neither fix nor countdown writes to sqlpipe')
frame(false,false)
assert.deepEqual([...timers.keys()],initialTimers)

// The open card must not keep a copy of the capability. A withdrawn row
// or a refused pairing drops the fix already in hand and does not read again.
const fireNew = (baseline) => {
  for (const [id, args] of timers) {
    if (!baseline.includes(id)) vm.invoke(args[1])
  }
}
const openReads = reads.length
const baseline = [...timers.keys()]
frame(true, true)
assert.equal(reads.length, openReads + 1)
chat.exec("DELETE FROM location_access")
vm.invoke(reads[reads.length - 1][3], { at: Date.now(), seq: 9, lat: 11, lon: 21, acc: 4, every: 5 })
fireNew(baseline)
assert.equal(reads.length, openReads + 1, 'a withdrawn capability does not read again')
assert.equal(mapIn(frame(true, true)), undefined)
assert.equal(reads.length, openReads + 1, 'an open card does not start a read without a capability')

chat.exec("INSERT INTO location_access VALUES('viewer','wrapped')")
const paired = reads.length
const pairedTimers = [...timers.keys()]
frame(true, true)
assert.equal(reads.length, paired + 1)
chatState = { state: 'live', refused: true }
vm.call('sync', { state: 'live', refused: true })
vm.invoke(reads[reads.length - 1][3], { at: Date.now(), seq: 10, lat: 12, lon: 22, acc: 4, every: 5 })
fireNew(pairedTimers)
assert.equal(reads.length, paired + 1, 'an unpaired pad does not read again')
assert.equal(mapIn(frame(true, true)), undefined)
assert.equal(reads.length, paired + 1, 'an open card does not start a read after the pairing is refused')

vm.close()
console.log('liveloc list follows host status; idle start writes location_stop; other devices still show')
