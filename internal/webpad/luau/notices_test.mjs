// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0
import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { createVM } from '../app/vm.js'

const dir = new URL('../../padmod/bundle/', import.meta.url)
const modules = {}
for (const f of readdirSync(dir)) if (f.endsWith('.luau')) modules[f.slice(0, -5)] = readFileSync(new URL(f, dir), 'utf8')
modules.probe = `
local n = require("notices")
local S = require("state")
S.capabilities = { notifications = true }
return n`
const db = new DatabaseSync(':memory:')
db.exec(readFileSync(new URL('../../service/chat.sql', import.meta.url), 'utf8'))
const shade = new Map([['topic:other', {id:'topic:other'}], ['notice:stale/x', {id:'notice:stale/x'}]])
let posted = 0
let onPosted
let deferred
const api = {
  chat_query: sql => db.prepare(sql).all().map(r => ({...r})),
  notifications: cb => deferred ? deferred.push(cb) && null : [...shade.values()],
  notify(spec, cb) {
    assert.equal(spec.channel.sound, false)
    shade.set(spec.id, spec)
    posted++
    onPosted = cb
  },
  cancel_notification: id => shade.delete(id),
}
const vm = await createVM({ hostNames: Object.keys(api), host: (name, args) => api[name](...args) })
vm.load(modules, 'probe')
const refresh = () => vm.call('refresh')
refresh()
assert.deepEqual([...shade.keys()], ['topic:other'])
const add = {run(source,key,title,body,action,severity,at) {
  db.prepare(`INSERT INTO topic(id,ord,badge,title,state,summary,ask,ask_hash,options,detail,answered_hash,snoozed_until,icon,links,asks,thread,repo,push_key,needs,fallback,secret,ephemeral,action,severity,raised_at)
    VALUES(?,?,'',?,'in_progress',?,'','','','','',0,'','','','','','','','','',1,?,?,?)`)
    .run('notice:'+source+'/'+key,at,title,body,action,severity,at)
}}
add.run('spyder','device:x/approval','Approve X','Unlock the phone.','','warning',1)
add.run('pad','wake','Listening is off','','','info',2)
add.run('loadmon','incident:5','Disk full','Free space now','machine','critical',3)
refresh()
assert.equal(posted, 2)
const id = 'notice:spyder/device:x/approval'
db.exec("UPDATE topic SET summary = 'Use Settings' WHERE id LIKE 'notice:spyder/%'")
refresh()
assert.equal(shade.get(id).body, 'Use Settings')
assert.equal(posted, 3)
db.exec("UPDATE topic SET snoozed_until = 4 WHERE id LIKE 'notice:spyder/%'")
refresh()
assert.ok(!shade.has(id))
shade.set(id, {id})
vm.invoke(onPosted, {})
assert.ok(!shade.has(id))
deferred = []
db.exec("UPDATE topic SET snoozed_until = 0 WHERE id LIKE 'notice:spyder/%'")
refresh()
db.exec('DELETE FROM topic')
refresh()
vm.invoke(deferred[1], [...shade.values()])
vm.invoke(deferred[0], [])
assert.deepEqual([...shade.keys()], ['topic:other'])
