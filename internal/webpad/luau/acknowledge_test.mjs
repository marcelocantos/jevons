// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// What the owner sees of a command the pad takes itself (acknowledge.luau): the words stay
// as theirs, Jevons answers under them, and an outcome that comes later revises the reply.
// The whole path through the composer and the other device is in jevons_test.mjs.

import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'
import { deviceFacts } from './replica.mjs'

const dir = new URL('../../padmod/bundle/', import.meta.url)
const modules = {}
for (const f of readdirSync(dir)) if (f.endsWith('.luau')) modules[f.slice(0, -5)] = readFileSync(new URL(f, dir), 'utf8')
modules.acktest = `
local acknowledge = require("acknowledge")
local practice = require("practice")
local liveloc = require("liveloc")
local nearhome = require("nearhome")
local S = require("state")
S.chat = { thread_id = "scratch", q = { top = 40 }, messages = {} }
local app = {}
function app.say(words)
	local took, id = acknowledge.absorb(words, "Done.", function()
		return practice.take(words) or liveloc.take(words) or nearhome.take(words)
	end)
	return { took = took, id = id }
end
-- A command whose toast says how long it stays (a refusal of a fingerprint approval: stepup.sign).
function app.long(words)
	return acknowledge.absorb(words, "Done.", function()
		S.show_toast("Turn the device upright, then tap again.", true, 10)
		return true
	end)
end
function app.event(e) practice.event(e) end
function app.sync() practice.sync() end
function app.messages() return acknowledge.messages("scratch") end
function app.stamp() return acknowledge.stamp("scratch") end
return app`

const chat = new DatabaseSync(':memory:')
chat.exec(readFileSync(new URL('../../service/practice.sql', import.meta.url), 'utf8'))
const device = deviceFacts()
let t = 1000
// How long each timer was set for: a toast's is how long it stays.
const afters = []
const api = {
  ...device.host,
  chat_query: (sql, args) => chat.prepare(sql).all(...(Array.isArray(args) ? args : [])).map(r => ({ ...r })),
  after: (seconds) => (afters.push(seconds), 1), cancel: () => {}, now: () => t, invalidate: () => {},
  region_watch: () => 'off', fix_burst: () => '',
}
const vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
vm.load(modules, 'acktest')
vm.call('sync')
const notes = () => device.query('SELECT id, said, reply, position FROM command_note ORDER BY position')
const fix = (lon) => { t += 10; vm.call('event', { lat: 0.00012345, lon, age: 0, at: t, acc: 5 }) }

// "This is my home—": recorded as said, answered at once, and answered again once it is saved.
let before = vm.call('stamp')
assert.equal(vm.call('say', 'This is my home—').took, true)
let [home] = notes()
assert.equal(home.said, 'This is my home—')
assert.equal(home.reply, 'Saving home… waiting for a precise fix.')
assert.ok(home.position > 40 && home.position < 41)
assert.notEqual(vm.call('stamp'), before, 'the chat is told something changed')
fix(0.00134567)
assert.equal(notes()[0].reply, 'Saved home.')
assert.equal(notes().length, 1)

// Each is two messages: the owner's words, then the reply, by position, in a run of their own.
const [said, replied] = vm.call('messages')
assert.deepEqual([said.from, said.text, replied.from, replied.text], ['owner', 'This is my home—', 'agent', 'Saved home.'])
assert.ok(said.position < replied.position && replied.position < 41)
assert.equal(said.run, replied.run)
assert.match(said.at, /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z$/)

// A later command sits after it, however the position is cut.
assert.equal(vm.call('say', 'Save this place as the cafe…').took, true)
assert.equal(notes()[1].reply, 'Saving the cafe… waiting for a precise fix.')
assert.ok(notes()[1].position > notes()[0].position + 0.0001)
// No precise fix before the fixes end: the reply says why it was not saved.
vm.call('event', { end: 'ended' })
assert.equal(notes()[1].reply, 'Couldn’t save the cafe: no precise fix. Try again outside.')

// Commands that do something at once say what they did.
assert.equal(vm.call('say', 'Forget trips.').took, true)
assert.equal(notes()[2].reply, 'Forgot your trips.')
assert.equal(vm.call('say', 'Stop practice…').took, true)
assert.equal(notes()[3].reply, 'Stopped practice.')
// A place name the pad refuses is answered, with the reason.
assert.equal(vm.call('say', 'Save this place as 9 lives').took, true)
assert.equal(notes()[4].reply, 'Couldn’t save that place. Use a short place name on your Android phone.')
assert.equal(vm.call('say', 'Stop sharing my location—').took, true)
assert.equal(notes()[5].reply, 'Stopped sharing your location.')
// What a command shows in a toast is its reply when it set none.
assert.equal(vm.call('say', "Don’t tell my wife…").took, true)
assert.match(notes()[6].reply, /No note to your wife is waiting/)

// A toast that says how long it stays keeps that inside a command: a refusal to read is not
// gone in the 2.5 seconds of a plain one.
afters.length = 0
assert.equal(vm.call('long', 'Run it'), true)
assert.deepEqual(afters, [10], 'the toast of a command stays as long as it asked')
assert.equal(notes().at(-1).reply, 'Turn the device upright, then tap again.')

// Words that are no command leave nothing: they go to the agent as a message.
const count = notes().length
assert.equal(vm.call('say', 'This is my home and my office').took, false)
assert.equal(vm.call('say', 'Hello there').took, false)
assert.equal(notes().length, count)

console.log('Acknowledge: words kept, reply under them, outcome revised, nothing for what is no command')
