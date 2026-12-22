// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Replay invented roads in the pad VM. The itinerary, arrival clock and
// expected actions are ground truth, independent of the noisy observations.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'

const vm = await createVM({hostNames: [], host: () => assert.fail('unexpected host call')})
vm.load({
  geofence: readFileSync(new URL('../../padmod/bundle/geofence.luau', import.meta.url), 'utf8'),
  replay: `
local geo = require("geofence")
return { run=function(rule, places, track, trace)
  local program, err = geo.compile(rule, places)
  if not program then return {error=err} end
  local state, events, reasons, facts = nil, {}, {}, nil
  for _, fix in track do
    local result
    state, result = program.step(state, fix)
    if result.action then table.insert(events, {at=fix.at, action=result.action}) end
    if trace then
      table.insert(reasons, result.reason)
      if result.action then facts = program.explain(state, fix) end
    end
  end
  return {words=program.words, events=events, reasons=reasons, facts=facts}
end }`,
}, 'replay')

// At the junction, through traffic continues east. Only the north turn
// leads to Home. A south spur before Work leads to the garage.
const places = {
  Work: {shape:['circle', -2000, 0, 120]},
  Home: {shape:['circle', 0, 3600, 80], route:[[0,0],[0,3600]], width:65},
  District: {shape:['circle', -2000, 0, 1800]},
  Parking: {shape:['circle', -1800, -1200, 80], route:[[-1800,0],[-1800,-1200]], width:50},
  Park: {shape:['polygon', [[0,0],[200,0],[200,200],[0,200]]]},
}
const home = {when:['all',['from','Work'],['motion','car'],['likely','Home'],['eta','Home',240,300]], action:'signal'}
const parking = {when:['all',['inside','District'],['motion','car'],['likely','Parking']], action:'check'}
const run = (rule, track, trace=false, catalog=places) => vm.call('run',rule,catalog,track,trace)
function fires(rule, track) {
  const r = run(rule,track)
  assert.ifError(r.error)
  return Array.from(r.events, e => {
    assert.equal(e.action,rule.action)
    return e.at
  })
}
const fix = (at,x,y,motion='car') => ({at,x,y,motion,acc:5,age:0,day:1,minute:510})
const track = (end, path) => Array.from({length:end/10+1}, (_,i) => path(i*10))
const outbound = t => t <= 220 ? fix(t,-2000+10*Math.max(0,t-20),0) : fix(t,0,(t-220)*10)
const inbound = t => t <= 360 ? fix(t,0,3600-10*t) : t <= 540 ? fix(t,-10*(t-360),0) : fix(t,-1800,-10*(t-540))
const straight = track(580,outbound)
const garage = track(660,inbound)
const pass = track(620,t => t <= 220 ? outbound(t) : fix(t,10*(t-220),0))
const detour = track(660,t => t <= 240 ? outbound(t) : fix(t,10*(t-240),200))
const walk = track(600,t => fix(t,-2000+1.5*t,0,'foot'))
const stop = track(700,t => ({...outbound(t <= 240 ? t : Math.max(240,t-120)),at:t}))
const tunnel = straight.filter(f => f.at < 250 || f.at >= 290)
const blackout = straight.filter(f => f.at < 250 || f.at >= 370)
const other = track(660,t => t <= 540 ? inbound(t) : fix(t,-1800-10*(t-540),0))
const idle = track(600,t => fix(t,0,3600,'still'))
const jump = pass.map(f => f.at === 280 ? fix(280,0,600) : f)
const cases = [
  ['drive home',straight,home,580], ['garage',garage,parking,660],
  ['through traffic',pass], ['detour',detour], ['on foot',walk],
  ['stop then resume',stop,home,700], ['short tunnel',tunnel,home,580],
  ['other parking',other], ['at home',idle], ['GPS jump',jump],
]
for (const [name, route, expected] of cases) {
  assert.deepEqual(fires(home,route),expected===home ? [name==='drive home'?280:name==='short tunnel'?310:400] : [],name)
  assert.deepEqual(fires(parking,route),expected===parking ? [570] : [],name)
}
assert.deepEqual(fires(home,blackout),[]) // the window was entirely unseen
assert.equal(run(home,jump,true).reasons[28],'jump')
assert.equal(run(home,straight,true).reasons[29],'cooldown')
assert.deepEqual(run(home,straight,true).facts.map(x=>x.value),Array(4).fill('true'))
assert.match(run(home,straight).words,/coming from Work.*heading for Home.*once per trip/)
assert.deepEqual(fires(home,straight.slice(10)),[]) // started outside
assert.deepEqual(fires(home,[...straight,...straight]),[280]) // replayed old fixes
assert.deepEqual(fires(parking,garage.map(f => ({...f,age:45}))),[])
assert.deepEqual(fires(parking,garage.map(f => ({...f,acc:80}))),[])

const across = [-20,-20,1,-20,20,35,60,70,195,220,230].map((x,i)=>fix(i*10,x,100))
const check = (when,expected,route=across,extra={}) =>
  assert.deepEqual(fires({action:'note',when,...extra},route),expected,JSON.stringify(when))
check(['enter','Park'],[50])
check(['exit','Park'],[100])
check(['dwell','Park',30],[70])
check(['dwell','Park',40],[])
check(['not',['inside','Park']],[10])
check(['not',['inside','Park']],[],across.slice(2,3))
check(['not',['all',['inside','Park'],['motion','car']]],[],across.slice(2,3))
check(['not',['any',['inside','Park'],['motion','bike']]],[],across.slice(2,3))
check(['not',['inside','Park']],[],[...across.slice(2,3),{...across[3],age:31}])
check(['not',['motion','car']],[],[{...fix(0,0,0),motion:'unknown'}])
check(['all',['time','12345',510,511],['any',['motion','bike'],['enter','Park']]],[50])
check(['time','67',0,1440],[])
check(['time','1',500,510],[])
check(['inside','Park'],[50,70],across,{repeatAfter:20})
check(['enter','Park'],[],across.filter(f=>f.at<=10 || f.at>=60))
check(['dwell','Park',20],[],across.filter(f=>f.at!==60).map(f=>f.at===50?{...f,age:80}:f))
check(['from','Park'],[]) // passing through is not starting there
check(['likely','Parking'],[],garage.toReversed().map((f,i)=>({...f,at:i*10})))
for (const when of [['all'],['inside','Unknown'],['eta','Work',0,10],['eta','Home',310,260],
  ['time','8',10,20],['motion','jet'],['not',['inside','Park'],true],['command','Home'],
  Array.from({length:20}).reduce(e=>['not',e],['motion','car'])]) {
  assert.ok(run({when,action:'note'},across).error)
}
for (const bad of [{...home,recipient:'another'}, {...home,repeatAfter:0}, {...home,action:''}]) assert.ok(run(bad,straight).error)
for (const bad of [{route:[[0,0],[0,1]]},{route:[[0,0],[0,0]]},{width:-1},{shape:['circle',0,0,-1]},
  {shape:['polygon',[[0,0],[1,2]]]},{width:undefined},{recipient:'other'}]) {
  assert.ok(run(home,straight,false,{...places,Home:{...places.Home,...bad}}).error)
}

// A parallel road passes within the Home circle. A late diversion shares
// the entire prefix up to the expected send, a deliberate counterexample.
const parallel = track(660,t => t<=220 ? outbound(t) : t<=230 ? fix(t,-70,0) : fix(t,-70,10*(t-230)))
const late = track(580,t => t<=330 ? outbound(t) : fix(t,10*(t-330),1100))
assert.deepEqual(fires(home,parallel),[])
assert.deepEqual(fires(home,late),[280])
// Intent comes from an explicit choice, never inferred from the itinerary.
// Even affirmative intent cannot predict a later change of mind.
const guarded = {...home, when:['all', home.when, ['destination','Home']]}
const chosen = (route,destination) => route.map(f => ({...f,destination}))
assert.deepEqual(fires(guarded,straight),[])
assert.deepEqual(fires(guarded,chosen(straight,'Home')),[280])
assert.deepEqual(fires(guarded,chosen(late,'Parking')),[])
assert.deepEqual(fires(guarded,chosen(late,'Home')),[280])
assert.deepEqual(fires(home,straight.map(f=>({...f,motion:'foot'}))),[])
const bend = {...places,Home:{...places.Home,route:[[0,0],[0,600],[600,600],[600,3600],[0,3600]]}}
const around = track(700,t=>t<=280 ? outbound(t) : t<=340 ? fix(t,10*(t-280),600)
  : t<=640 ? fix(t,600,600+10*(t-340)) : fix(t,600-10*(t-640),3600))
assert.deepEqual(run(home,around,false,bend).events,[{at:400,action:'signal'}])
const corpus = [...cases,['parallel',parallel],['long tunnel',blackout,home,580],['late turn',late]]
// Frozen seeds. Each observation has independent uniform +/- 18 m per axis,
// 20 m reported accuracy, 5% dropouts and 1% 900 m outliers. No labels
// are passed to the evaluator. Score the action AND time against arrival.
function noisy(route,seed) {
  const random = () => ((seed=(Math.imul(1664525,seed)+1013904223)>>>0)/2**32)
  return route.filter(()=>random()>=0.05).map(f=>({...f,acc:20,
    x:f.x+36*random()-18+(random()<0.01?900:0),y:f.y+36*random()-18}))
}
for (const rule of [home,parking]) {
  const counts = {positive:0,negative:0,onTime:0,missed:0,mistimed:0,falseFire:0,duplicates:0}
  const errors = {}
  for (const [i,[name,route,expected,arrival]] of corpus.entries()) {
    for (let seed=1;seed<=100;seed++) {
      const events = fires(rule,noisy(route,1000*i+seed))
      counts.duplicates += Math.max(0,events.length-1)
      const lead = arrival-events[0]
      const ok = rule===home ? lead>=240 && lead<=360 : lead>=60 && lead<=120
      if (expected===rule) {
        counts.positive++
        if (!events.length) counts.missed++
        else if (!ok) counts.mistimed++
        else counts.onTime++
      } else {
        counts.negative++
        if (events.length) counts.falseFire++
      }
      if (expected===rule ? !ok : events.length) errors[name]=(errors[name]??0)+1
    }
  }
  console.log(rule.action,counts,errors)
  // Pin both tails, including the failures. An improved estimator changes
  // the evidence and requires a deliberate update to the design.
  if (rule===home) {
    assert.deepEqual(counts,{positive:400,negative:900,onTime:280,missed:120,mistimed:0,falseFire:95,duplicates:0})
    assert.deepEqual(errors,{'drive home':5,'stop then resume':5,'short tunnel':10,'long tunnel':100,'late turn':95})
  } else {
    assert.deepEqual(counts,{positive:100,negative:1200,onTime:99,missed:0,mistimed:1,falseFire:0,duplicates:0})
    assert.deepEqual(errors,{garage:1})
  }
}
vm.close()
