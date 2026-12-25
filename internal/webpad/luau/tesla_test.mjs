// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// The car's own trip and battery, said aloud (tesla.luau): from the rows the
// Mac writes (car_vehicle, car_fact, car_source; teslacar.go), the answer to
// "trip status" and its siblings comes first, in kilometres, and says when
// the car has not been heard from. Nothing is asked of the car.

import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'

const NOW = 1_800_000_000 // seconds
const dir = new URL('../../padmod/bundle/', import.meta.url)
const modules = {}
for (const f of readdirSync(dir)) if (f.endsWith('.luau')) modules[f.slice(0, -5)] = readFileSync(new URL(f, dir), 'utf8')
modules.teslatest = `
local tesla = require("tesla")
local clock = require("clock")
clock.wall = function() return ${NOW} end
return { summary = tesla.summary, any = function() return tesla.any() end }`

async function said(setup) {
  const db = new DatabaseSync(':memory:')
  db.exec(readFileSync(new URL('../../service/chat.sql', import.meta.url), 'utf8'))
  setup(db)
  const host = (name, args) => {
    switch (name) {
      case 'now': return 1000
      case 'chat_query': return db.prepare(args[0]).all(...(Array.isArray(args[1]) ? args[1] : [])).map((r) => ({ ...r }))
      default: return null
    }
  }
  const vm = await createVM({ hostNames: ['now', 'log', 'chat_query', 'invalidate', 'after', 'cancel'], host })
  vm.load(modules, 'teslatest')
  return { summary: vm.call('summary'), any: vm.call('any') }
}

const car = (db, { streaming = 1, seen = NOW * 1000 } = {}, facts = {}) => {
  db.prepare('INSERT INTO car_vehicle (id, name, streaming, seen_at) VALUES (?, ?, ?, ?)').run('c1', 'Rosie', streaming, seen)
  for (const [field, [kind, value]] of Object.entries(facts)) {
    db.prepare('INSERT INTO car_fact (car, field, kind, value, at) VALUES (?, ?, ?, ?, ?)').run('c1', field, kind, String(value), seen)
  }
}

// No car yet: the command is not offered, and asking says so.
{
  const r = await said(() => {})
  assert.equal(r.any, false)
  assert.equal(r.summary, 'No car is reporting yet.')
}

// On a trip: destination, time, distance in km, traffic, battery on arrival.
{
  const r = await said((db) => car(db, {}, {
    DestinationName: ['string', 'Home'], MinutesToArrival: ['float', 12.4], MilesToArrival: ['float', 5],
    RouteTrafficMinutesDelay: ['float', 3], ExpectedEnergyPercentAtTripArrival: ['int', 41], Soc: ['float', 55],
  }))
  assert.equal(r.any, true)
  assert.equal(r.summary, "Home in 12 minutes, 8.0 km, 3 minutes of it traffic. You'll arrive with 41% battery.")
}

// Driving with no destination: the car says its destination fields are invalid.
{
  const r = await said((db) => car(db, {}, {
    DestinationName: ['invalid', ''], MinutesToArrival: ['invalid', ''], Soc: ['float', 80.4], EstBatteryRange: ['float', 200],
  }))
  assert.equal(r.summary, 'Rosie is at 80%, 322 km of range. No destination set.')
}

// Charging: how full, and when.
{
  const r = await said((db) => car(db, {}, {
    DetailedChargeState: ['enum', 'DetailedChargeStateCharging'], Soc: ['float', 65], TimeToFullCharge: ['float', 1.25], ChargeLimitSoc: ['int', 80],
  }))
  assert.equal(r.summary, 'Rosie is charging at 65%, full to 80% in 1 hour 15 minutes.')
}

// Parked and not heard from for a while: the answer says how old it is.
{
  const r = await said((db) => car(db, { streaming: 0, seen: (NOW - 3 * 3600) * 1000 }, {
    DetailedChargeState: ['enum', 'DetailedChargeStateComplete'], Soc: ['float', 80],
  }))
  assert.equal(r.summary, 'Rosie is finished charging at 80%. Last heard 3 hours ago.')
}

// The feed itself is down: last known facts, and their age.
{
  const r = await said((db) => {
    car(db, { seen: (NOW - 120) * 1000 }, { Soc: ['float', 70] })
    db.exec("INSERT INTO car_source VALUES (1, 'Car feed unavailable.', 1)")
  })
  assert.equal(r.summary, 'Rosie is at 70%. Last heard 2 minutes ago.')
}

// Rows are input from outside the Mac: a number that is not finite, or is
// absurd, reads as absent and never reaches the speech.
{
  const r = await said((db) => car(db, {}, {
    DestinationName: ['string', 'Home'], MinutesToArrival: ['float', '1e999'], MilesToArrival: ['float', 'nan'],
    Soc: ['float', '1e30'], EstBatteryRange: ['float', '-5'],
  }))
  assert.equal(r.summary, 'Rosie.')
}
{
  const r = await said((db) => car(db, {}, {
    DestinationName: ['string', 'Home'], MinutesToArrival: ['float', 10], MilesToArrival: ['float', '1e300'],
    RouteTrafficMinutesDelay: ['float', '-1e300'], ExpectedEnergyPercentAtTripArrival: ['float', '1e999'],
  }))
  assert.equal(r.summary, 'Home in 10 minutes.')
}

console.log('tesla: ok')
