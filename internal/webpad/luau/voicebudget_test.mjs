// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// The month's voice budgets on the pad (voicebudget.luau): the spend shown
// on demand in the usage pop-up and under a budget notice, and the one tap
// that doubles a provider's limit for the month once it is reached. The
// tap is this device's fact, voice_budget_raise; the budgets are the
// service's (voice_budget, voicebudget.go; voicebudget_test.go).

import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'
import { deviceFacts } from './replica.mjs'

const dir = new URL('../../padmod/bundle/', import.meta.url)
const modules = {}
for (const f of readdirSync(dir)) if (f.endsWith('.luau')) modules[f.slice(0, -5)] = readFileSync(new URL(f, dir), 'utf8')
modules.budgettest = `
local voicebudget = require("voicebudget")
local usage = require("usage")
local S = require("state")
local app = {}
function app.line() return voicebudget.line() end
function app.card(p) return voicebudget.card(p) end
function app.action(id) S.toast = nil; return { took = voicebudget.action(id), toast = S.toast } end
function app.overlay() usage.action("usage.open"); local o = usage.overlay(900); usage.action("usage.close"); return o end
return app`

const chat = new DatabaseSync(':memory:')
chat.exec(readFileSync(new URL('../../service/chat.sql', import.meta.url), 'utf8'))
const device = deviceFacts()
const api = {
  ...device.host,
  chat_query: (sql, args) => chat.prepare(sql).all(...(Array.isArray(args) ? args : [])).map((r) => ({ ...r })),
  after: () => 1, cancel: () => {}, now: () => 1000, invalidate: () => {}, log: () => {},
  screen: () => ({ width: 900, height: 1000 }),
  measure_text: (text, opts) => ({ width: String(text).length * ((opts && opts.size) || 16) * 0.55, height: 20 }),
}
const vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
vm.load(modules, 'budgettest')

function find(node, pred) {
  if (!node || typeof node !== 'object') return null
  if (pred(node)) return node
  for (const c of Array.isArray(node.children) ? node.children : []) { const f = find(c, pred); if (f) return f }
  return null
}
const put = (provider, name, does, spent, limit, base, raised, stopped) => {
  chat.prepare(`INSERT INTO voice_budget (provider, name, does, month, spent_cents, limit_cents, base_cents, raised, stopped)
    VALUES (?, ?, ?, '2026-12', ?, ?, ?, ?, ?) ON CONFLICT(provider) DO UPDATE SET spent_cents=excluded.spent_cents,
    limit_cents=excluded.limit_cents, raised=excluded.raised, stopped=excluded.stopped`).run(provider, name, does, spent, limit, base, raised, stopped)
}

// ---- Before the service has said anything, nothing is shown ----
assert.equal(vm.call('line'), null)
assert.equal(vm.call('card', 'soniox'), null)
assert.equal(find(vm.call('overlay'), (n) => n.id === 'usageVoice'), null, 'no empty voice line in the pop-up')

// ---- On demand: the month so far, in the usage pop-up, never on the bar ----
put('soniox', 'Soniox', 'dictation', 1234, 3000, 3000, 0, 0)
put('google', 'Google speech', 'spoken replies', 0, 1000, 1000, 0, 0)
assert.equal(vm.call('line'), 'Voice this month: Soniox US$12.34 of US$30 · Google speech US$0 of US$10')
const line = find(vm.call('overlay'), (n) => n.id === 'usageVoice')
assert.ok(line && line.text.startsWith('Voice this month: Soniox US$12.34'), 'the pop-up shows the month')

// ---- Under a notice below the limit: the spend, and no raise ----
let card = vm.call('card', 'soniox')
assert.equal(find(card, (n) => n.type === 'button'), null, 'no raise before the limit is reached')
assert.ok(find(card, (n) => n.type === 'text' && n.text === 'Soniox US$12.34 of US$30 so far this month.'))

// ---- At the limit: one tap writes the raise for the service's month ----
put('soniox', 'Soniox', 'dictation', 3000, 3000, 3000, 0, 1)
card = vm.call('card', 'soniox')
const button = find(card, (n) => n.type === 'button')
assert.equal(button.title, 'Raise to US$60 this month')
assert.equal(vm.call('action', button.id).took, true)
assert.deepEqual(device.query('SELECT provider, month FROM voice_budget_raise'), [{ provider: 'soniox', month: '2026-12' }])
// A second tap, or the card drawn again, writes nothing more and says it is under way.
vm.call('action', button.id)
assert.equal(device.query('SELECT COUNT(*) AS n FROM voice_budget_raise')[0].n, 1)
assert.equal(find(vm.call('card', 'soniox'), (n) => n.type === 'button'), null)
assert.ok(find(vm.call('card', 'soniox'), (n) => n.text === 'Raising the limit…'))

// ---- Google's limit doubles its own base, apart from Soniox's ----
put('google', 'Google speech', 'spoken replies', 1000, 1000, 1000, 0, 1)
assert.equal(find(vm.call('card', 'google'), (n) => n.type === 'button').title, 'Raise to US$20 this month')

// ---- Once the service has raised it: the new limit, and no second raise ----
put('soniox', 'Soniox', 'dictation', 3000, 6000, 3000, 1, 0)
assert.equal(find(vm.call('card', 'soniox'), (n) => n.type === 'button'), null)
assert.match(vm.call('line'), /Soniox US\$30 of US\$60 \(raised\)/)
put('soniox', 'Soniox', 'dictation', 6000, 6000, 3000, 1, 1)
assert.equal(find(vm.call('card', 'soniox'), (n) => n.type === 'button'), null, 'a raised limit is raised once')

// ---- A raise for a limit not reached is never written ----
put('google', 'Google speech', 'spoken replies', 10, 1000, 1000, 0, 0)
vm.call('action', 'voicebudget.raise.google')
assert.equal(device.query("SELECT COUNT(*) AS n FROM voice_budget_raise WHERE provider = 'google'")[0].n, 0)

console.log('voicebudget: ok')
