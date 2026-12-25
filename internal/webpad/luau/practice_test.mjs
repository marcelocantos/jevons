// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'
import { deviceFacts } from './replica.mjs'
import { follower } from './wallclock.mjs'
const follow = follower()

// The pad's clock (clock.luau) is the real os.time() when the VM loads plus this test's own elapsed t, and
// the day's fine-fix budget is keyed by that calendar day. The test moves t by hours, so run in the last
// ten minutes before local midnight the VM's day rolled over mid-test, the budget reset, and a burst the
// test counted on never came (600 !== 45; once "undefined !== 1"). Read the real clock as a fixed mid-morning
// that goes on ticking, so the test sees the same day whenever it is run.
{
  const R = Date, real = R.now(), start = new R(2026, 5, 15, 9, 0, 0).getTime()
  const now = () => start + (R.now() - real)
  globalThis.Date = class extends R {
    constructor(...a) { if (a.length) super(...a); else super(now()) }
    static now() { return now() }
  }
}
const dir = new URL('../../padmod/bundle/', import.meta.url)
const modules = {}
for (const f of readdirSync(dir)) if (f.endsWith('.luau')) modules[f.slice(0, -5)] = readFileSync(new URL(f, dir), 'utf8')
const chat = new DatabaseSync(':memory:')
chat.exec(readFileSync(new URL('../../service/practice.sql', import.meta.url), 'utf8'))
const device = deviceFacts()
const define = (kind, name, at, value) => chat.prepare("INSERT INTO practice_fact(device,kind,name,epoch,at,value) VALUES('lab',?,?,0,?,?)")
  .run(kind, name, at, JSON.stringify(value))
const rows = kind => device.query('SELECT name,at,value FROM practice_observation WHERE kind=?', [kind])
let t = 1000, watch, burst
const api = {
  ...device.host,
  chat_query: (sql, args) => chat.prepare(sql).all(...(Array.isArray(args) ? args : [])).map(r => ({ ...r })),
  after: () => 1, cancel: () => {}, now: () => follow(t), invalidate: () => {},
  region_watch: circles => { watch = circles; return circles.length ? 'watching' : 'off' },
  fix_burst: seconds => { burst = seconds; return '' },
}
async function load() {
  const vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
  vm.load(modules, 'practice')
  vm.call('sync')
  return vm
}
define('place','Island',1,{north:0,east:0,radius:300})
define('rule','Arrival',2,{when:['inside','Island'],action:'signal'})
let vm = await load()
const fix = lon => { t+=10; vm.call('event',{lat:0.00012345,lon,age:0,at:t,acc:5}) }
assert.equal(watch.length,2)
assert.equal(burst,600)
vm.call('event',{edge:'enter'})
fix(-0.004)
fix(-0.0035)
fix(-0.002)
fix(-0.001)
assert.equal(burst,0)
assert.match(JSON.stringify(vm.call('card')),/Would have messaged/)
const first = rows('decision')
assert.equal(first.length,1)
assert.doesNotMatch(JSON.stringify(device.query('SELECT value FROM practice_observation')), /0\.00012345|"lat"|"lon"|"acc"|"history"/)
vm = await load()
fix(0)
fix(0)
assert.deepEqual(rows('decision'),first)
vm.call('action','practice.right.'+first[0].name)
assert.equal(JSON.parse(rows('outcome')[0].value).reason,'right')
vm.call('action','practice.wrong.'+first[0].name)
assert.match(JSON.stringify(vm.call('card')),/Paused/)
vm.call('action','practice.forget')
assert.equal(rows('decision').length,0)
assert.equal(rows('outcome').length,0)
assert.match(JSON.stringify(vm.call('card')),/Waiting for the service/)
assert.equal(vm.call('take','This is my work parking.'),true)
fix(0.00134567)
assert.deepEqual(JSON.parse(rows('place')[0].value),{north:0,east:1,radius:200})
assert.equal(vm.call('take','this is unrelated'),false)
// A recogniser's punctuation is no part of the command (2026-12-22: "This is my home—" went to the agent).
for (const said of ['This is my home—','this is my home…','This is my home.','  this is my home  ','This is my home!','This is home – ','“This is home”','Um, this is my home.','this   is my home...','This is my home?!']) {
  device.db.exec("DELETE FROM practice_observation WHERE kind='place'")
  assert.equal(vm.call('take',said),true,said)
  fix(0.00134567)
  assert.equal(rows('place').length,1,said)
  assert.equal(rows('place')[0].name,'home',said)
}
for (const said of ['this is my home and my office','this is my homework','this is not my home—','is this my home','tell me this is my home']) assert.equal(vm.call('take',said),false,said)
assert.equal(vm.call('take','Stop practice—'),true)
assert.equal(vm.call('take','Forget trips…'),true)
assert.equal(vm.call('take','Save this place as the cafe—'),true)
console.log('Practice: decision, restart suppression, feedback, erase, coarse pin')

// Accelerate quiet intervals only. These are conditional sampling counts,
// never a measurement of Android delivery or real battery consumption.
const daySeconds = 24 * 60 * 60
async function syntheticDay(start, drive) {
  device.db.exec('DELETE FROM practice_observation')
  const begin = t
  vm = await load()
  let delivered = 0, wakes = 0
  function observe(east) {
    if (!burst) return
    delivered++
    fix(east / 111195)
  }
  const wake = event => { wakes++; vm.call('event',event) }
  for (let i = 0; i < 3; i++) observe(start)
  assert.equal(burst, 0)
  if (drive) {
    t = begin + 9 * 3600
    wake({motion:'car',age:0})
    for (let east=start; east<=0; east+=200) {
      if (east===-2200 || east===-200) wake({edge:'enter'})
      observe(east)
    }
    observe(0)
    assert.equal(burst,0)
    wake({motion:'still',age:0})
    observe(0)
    t = begin + 17 * 3600
    wake({motion:'car',age:0})
    for (let east=0; east>=start; east-=200) {
      if (east===-400 || east===-2400) wake({edge:'exit'})
      observe(east)
    }
    wake({motion:'still',age:0})
    for (let i=0;i<3;i++) observe(start)
    assert.equal(burst,0)
  }
  t = begin + daySeconds
  vm.call('sync')
  const daily = rows('day').map(r => JSON.parse(r.value))
  assert.equal(daily.reduce((n,d) => n + (d.fixes ?? 0),0),delivered)
  assert.equal(daily.reduce((n,d) => n + (d.wakes ?? 0),0),wakes)
  return {delivered,wakes}
}
const home = await syntheticDay(0,false)
const office = await syntheticDay(-4000,false)
const driving = await syntheticDay(-4000,true)
assert.deepEqual([home,office,driving], [
  {delivered:3,wakes:0}, {delivered:3,wakes:0}, {delivered:41,wakes:8},
])
console.log('Accelerated VM only, prescribed wakes', {home,office,driving})

// A transition wakes the phone before the OS delivers an edge. Do
// not abandon a moving approach after the three registration samples.
device.db.exec('DELETE FROM practice_observation')
vm = await load()
for (let i=0;i<3;i++) fix(-5000/111195)
assert.equal(burst,0)
vm.call('event',{motion:'still',age:5})
for (let east=-5000;east<=0;east+=250) {
  assert.equal(burst,600)
  fix(east/111195)
}
assert.equal(burst,0)
assert.match(JSON.stringify(vm.call('card')),/Would have messaged/)
assert.equal(JSON.parse(rows('day').at(-1).value).transitions,1)

// An initial fix inside a dwell circle needs the full dwell, even at rest.
device.db.exec('DELETE FROM practice_observation')
chat.exec("DELETE FROM practice_fact WHERE kind='rule'")
define('rule','Visit',3,{when:['dwell','Island',40],action:'check'})
vm = await load()
for (let i=0;i<4;i++) fix(0)
assert.equal(burst,600)
assert.doesNotMatch(JSON.stringify(vm.call('card')), /Would have checked/)
fix(0)
assert.equal(burst,0)
assert.match(JSON.stringify(vm.call('card')), /Would have checked/)
vm.call('action','practice.missed.Visit')
assert.equal(JSON.parse(rows('outcome')[0].value).reason,'missed')
assert.match(JSON.stringify(vm.call('card')), /You reported a missed trip/)
vm.call('action','practice.older.Visit')
assert.match(JSON.stringify(vm.call('card')), /Would have checked/)
vm.call('action','practice.forget')
assert.equal(rows('trip').length,0)
assert.doesNotMatch(JSON.stringify(vm.call('card')), /Would have checked/)

// Activity recognition can be slow or unavailable after restoring access.
// System circles already work. Never evaluate the motion rule without it.
device.db.exec('DELETE FROM practice_observation')
define('rule','Driving',4,{when:['all',['inside','Island'],['motion','car']],action:'signal'})
let health='Allow location all the time'
api.region_watch = circles => circles.length ? health : 'off'
vm=await load()
assert.match(JSON.stringify(vm.call('card')),/Visit · Not watching/)
health='motion pending'
vm.call('action','practice.retry')
// Play has not answered yet. The card must not say Watching.
assert.match(JSON.stringify(vm.call('card')),/Visit · Starting/)
assert.doesNotMatch(JSON.stringify(vm.call('card')),/Visit · Watching/)
assert.match(JSON.stringify(vm.call('card')),/Driving · Starting/)
assert.equal(burst,600)
vm.call('event',{status:'regions only'})
assert.match(JSON.stringify(vm.call('card')),/Driving · Not watching/)
for (let i=0;i<5;i++) fix(0)
assert.match(JSON.stringify(vm.call('card')), /Would have checked/)
assert.equal(rows('decision').length,1)
assert.equal(burst,0)

// A quiet watch is unknown coverage. It must not read as "nothing happened".
const idle = JSON.stringify(vm.call('card'))
assert.match(idle, /unknown coverage/)
assert.doesNotMatch(idle, /No observations yet/)

// A day of boundary wakes cannot keep fine GPS running. 120 fixes is the
// published budget; the next wake stays quiet and the card says why.
device.db.exec('DELETE FROM practice_observation')
vm = await load()
// Land the virtual clock at noon so the budget is one local day,
// including when this process runs near midnight.
const civil = new Date()
const secondsToNoon = ((12 - civil.getHours() + 24) % 24) * 3600 - civil.getMinutes() * 60 - civil.getSeconds()
t += secondsToNoon <= 3 * 3600 ? secondsToNoon + 24 * 3600 : secondsToNoon
let seen = 0
while (seen < 130) {
  if (!burst) vm.call('event', { edge: 'enter' })
  if (!burst) break
  fix(0)
  seen++
}
const dayRows = rows('day').map(r => JSON.parse(r.value).fixes ?? 0)
const used = Math.max(0, ...dayRows)
assert.ok(used <= 120 && used >= 120, `fine fixes ${used}`)
assert.equal(burst, 0)
assert.match(JSON.stringify(vm.call('card')), /Fine sampling is paused/)
assert.match(JSON.stringify(vm.call('card')), /Coverage unknown/)

// A morning of motion wakes cannot spend the evening's arrival. Wakes with
// no circle edge behind them stop at 80 fixes a day; the last 40 are kept
// for a circle crossing, and the card says what is paused.
device.db.exec('DELETE FROM practice_observation')
chat.exec('DELETE FROM practice_fact')
define('place','Island',1,{north:0,east:0,radius:300})
define('rule','Arrival',2,{when:['inside','Island'],action:'signal'})
vm = await load()
t += ((12 - new Date().getHours() + 24) % 24 * 3600 > 3 * 3600 ? 0 : 24 * 3600)
for (let i = 0; i < 400 && burst; i++) fix(-5000 / 111195)
let morning = 0
while (morning++ < 200) {
  vm.call('event', { motion: 'car', age: 0 })
  if (!burst) break
  for (let i = 0; i < 3 && burst; i++) fix(-5000 / 111195)
}
const spentByMotion = Math.max(0, ...rows('day').map(r => JSON.parse(r.value).fixes ?? 0))
assert.ok(spentByMotion <= 80, `motion wakes spent ${spentByMotion} of the day's fixes`)
assert.match(JSON.stringify(vm.call('card')), /Coverage unknown/)
assert.match(JSON.stringify(vm.call('card')), /crossings are still watched/)
// The evening arrival still gets its fixes.
vm.call('event', { edge: 'enter' })
assert.equal(burst, 600)
fix(-0.002)
fix(0)
fix(0)
assert.match(JSON.stringify(vm.call('card')), /Would have messaged/)
// Naming a place is the owner's own request and is never refused by the budget.
device.db.exec('DELETE FROM practice_observation')
vm = await load()
for (let i = 0; i < 80; i++) { vm.call('event', { motion: 'car', age: 0 }); if (!burst) break; fix(-5000 / 111195) }
vm.call('event', { motion: 'car', age: 0 })
assert.equal(vm.call('take', 'this is home'), true)
assert.equal(burst, 45)

// The owner can remove a place from the phone. Its coordinates leave the
// phone's rows and the circles leave the watch; a copy still on the service
// does not bring it back, and saving the name again does.
api.region_watch = circles => { watch = circles; return circles.length ? 'watching' : 'off' }
device.db.exec('DELETE FROM practice_observation')
chat.exec('DELETE FROM practice_fact')
define('place','home',1,{north:0,east:0,radius:300})
define('place','work',1,{north:1,east:1,radius:300})
define('rule','Arrival',2,{when:['inside','home'],action:'signal'})
vm = await load()
assert.equal(watch.length, 2)
assert.match(JSON.stringify(vm.call('card')), /practice\.drop\.home/)
assert.match(JSON.stringify(vm.call('card')), /practice\.drop\.work/)
vm.call('action', 'practice.drop.home')
assert.ok(!watch.length)
const afterDrop = JSON.stringify(vm.call('card'))
assert.doesNotMatch(afterDrop, /practice\.drop\.home/)
assert.match(afterDrop, /practice\.drop\.work/)
assert.match(afterDrop, /Check definition/)
assert.doesNotMatch(JSON.stringify(device.query("SELECT value FROM practice_observation WHERE kind='place'")), /north|east/)
watch = null
vm = await load()
assert.ok(!watch || !watch.length, 'a copy on the service brought the place back')
assert.doesNotMatch(JSON.stringify(vm.call('card')), /practice\.drop\.home/)
// A removal made on another phone arrives the same way.
chat.exec(`UPDATE practice_fact SET at=9000000000000, value='{"gone":true}' WHERE kind='place' AND name='work'`)
vm.call('sync')
assert.doesNotMatch(JSON.stringify(vm.call('card')), /practice\.drop\.work/)
assert.equal(vm.call('take', 'this is home'), true)
fix(0.002)
assert.equal(JSON.parse(rows('place').find(r => r.name === 'home').value).radius, 200)
assert.match(JSON.stringify(vm.call('card')), /practice\.drop\.home/)

// Play's GEOFENCE_NOT_AVAILABLE is a plain instruction, defined here, not a generic failure.
vm.call('event', { status: 'location_accuracy' })
const accuracy = JSON.stringify(vm.call('card'))
assert.match(accuracy, /Turn on location accuracy/)
assert.match(accuracy, /Google Location Accuracy/)
assert.doesNotMatch(accuracy, /Region registration failed/)
assert.doesNotMatch(accuracy, /location_accuracy/)

// Chat turned off, or the phone unpaired, takes the circles down and does not put them back.
api.region_watch = circles => { watch = circles; return circles.length ? 'watching' : 'off' }
api.chat_info = () => ({ state: 'live', refused: true })
api.connection = () => ({ has_pad_token: true })
vm = await load()
assert.ok(!watch || !watch.length, 'chat off left circles up')
assert.match(JSON.stringify(vm.call('card')), /Chat is off/)
api.chat_info = () => ({ state: 'live' })
vm.call('sync')
assert.ok(watch && watch.length > 0, 'chat returning did not watch again')
vm.call('hold', 'This phone is not paired. Places are not being watched.')
assert.ok(!watch || !watch.length, 'hold left circles up')
vm.call('sync')
assert.ok(!watch || !watch.length, 'a sync put the circles back while unpaired')
api.connection = () => ({ has_pad_token: false })
vm.call('release')
assert.ok(!watch || !watch.length, 'an unpaired phone started watching')
api.connection = () => ({ has_pad_token: true })
vm.call('release')
assert.ok(watch && watch.length > 0)
console.log('Practice: motion budget keeps the evening, a place can be removed')
