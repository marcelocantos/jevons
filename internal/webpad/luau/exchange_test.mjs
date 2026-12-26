// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createVM } from '../app/vm.js'
const source = name => readFileSync(new URL('../../padmod/bundle/' + name + '.luau', import.meta.url), 'utf8')
const pending = new Map(), timers = new Map()
let acks = [], refused = false, next = 0, tick = 0
const api = {
  request_id: () => 'req-' + ++next,
  after: (delay, fn) => { timers.set(++tick, {delay, fn}); return tick },
  cancel: id => timers.delete(id),
  pad_state: (key, body) => body ? pending.set(key, body) && true : pending.delete(key),
  chat_info: () => ({refused}),
  chat_query: (sql, args) => sql.includes('FROM ack') ? acks : [],
}
const vm = await createVM({hostNames: Object.keys(api), host: (name, args) => api[name](...args)})
vm.load({json:source('json'), exchange:source('exchange'), facts:source('facts'), clock:source('clock'), state:source('state'), probe:`
local ex = require("exchange")
local answers = {}
return {
  submit = function(method, path)
    ex.request(method, path, { text = "sample" }, function(ok, result, status)
      table.insert(answers, { ok = ok, result = result, status = status })
    end)
  end,
  answers = function() return answers end,
  flush = ex.flush,
}`}, 'probe')
vm.call('submit','POST','/v1/thread/attachment')
assert.equal(pending.get('request/req-1').body.text,'sample')
acks = [{id:'req-1',status:200,result:'{"message_id":"sent"}'}]
vm.call('flush')
vm.call('flush')
assert.equal(pending.size,0)
assert.deepEqual(vm.call('answers'),[{ok:true,result:{message_id:'sent'},status:200}])
refused = true
vm.call('submit','POST','/v1/thread/attachment')
vm.call('flush')
assert.equal(vm.call('answers')[1].status,403)
assert.equal(pending.size,0)
vm.call('submit','POST','/v1/secrets/answer')
assert.equal(vm.call('answers')[2].status,403)
assert.equal(pending.size,0,'private answers never enter the device database')
vm.close()
console.log('Synced outbox, duplicate acknowledgements and grant refusal passed')
