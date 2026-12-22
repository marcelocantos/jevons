// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// table.unpack must return its values, including through a table constructor
// and through a long loop. An interrupt that pushes onto the Lua stack
// overwrites a value sitting above top, and a push on every loop back edge
// grows the frame until the loop dies with "stack overflow". Counting the
// element scans is separate: it happens only while measure() is on, and only
// for calls that reach the wrapper. A sandboxed fastcall never does.

import assert from 'node:assert/strict'
import { createVM } from '../app/vm.js'

const ids = Array.from({ length: 40 }, (_, i) => `v${i}`)
const source = `
return {
  fixed = function()
    local a, b, c = table.unpack({10, 20, 30})
    if a ~= 10 or b ~= 20 or c ~= 30 then
      error("fixed " .. tostring(a) .. "," .. tostring(b) .. "," .. tostring(c))
    end
    return {a, b, c}
  end,
  big = function()
    local t = {}
    for i = 1, 2000 do t[i] = i end
    local u = {table.unpack(t)}
    if u[1] ~= 1 or u[2] ~= 2 or u[1000] ~= 1000 or u[2000] ~= 2000 or #u ~= 2000 then
      error("big " .. tostring(u[1]) .. "," .. tostring(u[2]) .. "," .. tostring(u[1000]) .. "," .. tostring(u[2000]) .. " n=" .. tostring(#u))
    end
    return {u[1], u[2], u[1000], u[2000], #u}
  end,
  ctor = function()
    local children = {}
    for i = 1, 120 do children[i] = i * 10 end
    local row = {{type = "text"}, table.unpack(children)}
    if type(row[1]) ~= "table" or row[1].type ~= "text" or row[2] ~= 10 or row[3] ~= 20 or row[121] ~= 1200 then
      error("ctor " .. tostring(row[2]) .. "," .. tostring(row[3]) .. "," .. tostring(row[121]))
    end
    return {row[2], row[3], row[121]}
  end,
  loop = function()
    local p = {1, 2, 3, 4, 5, 6, 7, 8}
    for _ = 1, 30000 do
      local a, b, c, d, e, f, g, h = table.unpack(p)
      if a ~= 1 or b ~= 2 or h ~= 8 then error("loop " .. tostring(a) .. "," .. tostring(h)) end
    end
    return 30000
  end,
  plain = function() return 0 end,
  create_fill = function() table.create(1000, 1) return 0 end,
  create_empty = function() table.create(1000) return 0 end,
  create40 = function() table.create(40, 1) return 0 end,
  create500 = function() table.create(500, 1) return 0 end,
  create2000 = function() table.create(2000, 3) return 0 end,
  find_miss = function()
    local t = table.create(1000, 1)
    table.find(t, -1)
    return 0
  end,
  find_hit = function()
    local t = table.create(1000, 0)
    t[3] = -1
    return table.find(t, -1)
  end,
  unpack40 = function()
    local t = table.create(40, 1)
    local ${ids.join(', ')} = table.unpack(t)
    if v0 ~= 1 or v39 ~= 1 then error("unpack40") end
    return 40
  end,
  unpack_kept = function()
    local t = table.create(500, 1)
    local n = 0
    for _ = 1, 20 do
      local a, b = table.unpack(t)
      n += a + b
    end
    return n
  end,
  kept_base = function()
    local t = table.create(500, 1)
    local n = 0
    for _ = 1, 20 do n += 1 end
    return n + t[1]
  end,
  concat = function()
    local t = table.create(1000, "a")
    return #table.concat(t)
  end,
  move = function()
    local t = table.create(1000, 1)
    local d = table.create(1000)
    table.move(t, 1, 1000, 1, d)
    return d[1000]
  end,
  remove = function()
    local t = table.create(1000, 1)
    table.remove(t, 1)
    return #t
  end,
  insert3 = function()
    local t = table.create(1000, 1)
    table.insert(t, 1, 7)
    return #t
  end,
  insert_stmt = function()
    local t = {}
    for i = 1, 1000 do table.insert(t, i) end
    return #t
  end,
  assign_stmt = function()
    local t = {}
    for i = 1, 1000 do t[i] = i end
    return #t
  end,
  insert_expr = function()
    local t = {}
    local n = 0
    for i = 1, 1000 do n += table.insert(t, i) or 0 end
    return #t + n
  end,
  insert_local = function()
    local t = {}
    local insert = table.insert
    for i = 1, 1000 do insert(t, i) end
    return #t
  end,
  insert_index = function()
    local t = {}
    local insert = table["insert"]
    for i = 1, 1000 do insert(t, i) end
    return #t
  end,
  multret = function()
    local t = table.create(2000, 3)
    local u = {table.unpack(t)}
    if u[1] ~= 3 or u[2000] ~= 3 or #u ~= 2000 then
      error("multret " .. tostring(u[1]) .. " n=" .. tostring(#u))
    end
    return #u
  end,
  global_unpack = function()
    local t = table.create(500, 1)
    local n = 0
    for _ = 1, 200 do
      local a, b = unpack(t)
      n += a
    end
    return n
  end,
  global_base = function()
    local t = table.create(500, 1)
    local n = 0
    for _ = 1, 200 do n += 1 end
    return n + t[1]
  end,
  clear = function()
    local t = table.create(1000, 1)
    table.clear(t)
    return #t
  end,
  create_n = function(n)
    table.create(n, 3)
    return 0
  end,
  multret_n = function(n)
    local t = table.create(n, 3)
    local u = {table.unpack(t)}
    return #u
  end,
}
`

async function open(measure) {
  const vm = await createVM({ hostNames: [], host: () => null })
  if (measure) vm.measure(true)
  vm.load({ app: source }, 'app')
  return vm
}

function values(vm) {
  assert.deepEqual(vm.call('fixed'), [10, 20, 30])
  assert.deepEqual(vm.call('big'), [1, 2, 1000, 2000, 2000])
  assert.deepEqual(vm.call('ctor'), [10, 20, 1200])
}

const bare = await open(false)
values(bare)
const loopStarted = performance.now()
assert.equal(bare.call('loop'), 30000)
const loopMs = performance.now() - loopStarted
const bareBefore = bare.work().steps
bare.call('find_miss')
const bareFind = bare.work().steps - bareBefore
assert.ok(bareFind < 100, `find over 1000 elements cost ${bareFind} steps with measure off`)
bare.close()

const measured = await open(true)
values(measured)
const steps = {}
const results = {}
function take(name) {
  const before = measured.work().steps
  results[name] = measured.call(name)
  steps[name] = measured.work().steps - before
}
take('find_hit')
assert.equal(results.find_hit, 3)
for (const name of ['plain', 'create_fill', 'create_empty', 'create40', 'create500', 'create2000',
  'find_miss', 'unpack40', 'unpack_kept', 'kept_base', 'concat', 'move', 'remove', 'insert3',
  'insert_stmt', 'assign_stmt', 'insert_expr', 'insert_local', 'insert_index', 'multret',
  'global_unpack', 'global_base', 'clear']) take(name)

const gap = (a, b) => steps[a] - steps[b]
const coverage = {
  find_miss: gap('find_miss', 'create_fill'),
  find_hit: gap('find_hit', 'create_fill'),
  create_fill: gap('create_fill', 'plain'),
  create_empty: gap('create_empty', 'plain'),
  unpack40: gap('unpack40', 'create40'),
  unpack_kept: gap('unpack_kept', 'kept_base'),
  concat: gap('concat', 'create_fill'),
  move: gap('move', 'create_fill'),
  remove: gap('remove', 'create_fill'),
  insert3: gap('insert3', 'create_fill'),
  insert_stmt: gap('insert_stmt', 'assign_stmt'),
  insert_expr: gap('insert_expr', 'assign_stmt'),
  insert_local: gap('insert_local', 'assign_stmt'),
  insert_index: gap('insert_index', 'assign_stmt'),
  multret: gap('multret', 'create2000'),
  global_unpack: gap('global_unpack', 'global_base'),
  clear: gap('clear', 'create_fill'),
}
console.log('coverage ' + Object.entries(coverage).map(([k, v]) => `${k}=${v}`).join(' '))
console.log(`loop ${loopMs.toFixed(1)} ms, bare find ${bareFind} steps`)

assert.ok(coverage.find_miss >= 1000, `find miss ${coverage.find_miss}`)
assert.ok(coverage.find_hit >= 3 && coverage.find_hit < 80, `find hit ${coverage.find_hit}`)
assert.ok(coverage.create_fill >= 1000, `create fill ${coverage.create_fill}`)
assert.ok(coverage.create_empty < 80, `create empty ${coverage.create_empty}`)
assert.ok(coverage.unpack40 >= 40, `unpack40 ${coverage.unpack40}`)
assert.ok(coverage.unpack_kept >= 20 * 500, `unpack kept ${coverage.unpack_kept}`)
assert.ok(coverage.concat >= 1000, `concat ${coverage.concat}`)
assert.ok(coverage.move >= 1000, `move ${coverage.move}`)
assert.ok(coverage.remove >= 1000, `remove ${coverage.remove}`)
assert.ok(coverage.insert3 >= 1000, `insert3 ${coverage.insert3}`)
assert.equal(results.remove, 999)
assert.equal(results.clear, 0)
assert.equal(results.insert_stmt, 1000)
assert.equal(results.multret, 2000)
// Statement insert, and a local the compiler still knows is that builtin,
// are fastcalls: the wrapper is not entered. An expression and an index
// are ordinary calls, so the wrapper counts them.
assert.equal(coverage.insert_stmt, 0)
assert.equal(coverage.insert_local, 0)
assert.ok(coverage.insert_expr >= 1000, `insert expr ${coverage.insert_expr}`)
assert.ok(coverage.insert_index >= 1000, `insert index ${coverage.insert_index}`)
// Global unpack is a different closure. Fixed results miss the fastcall and
// run the original C function, which this VM does not wrap.
assert.ok(coverage.global_unpack < 500, `global unpack ${coverage.global_unpack}`)
assert.equal(coverage.clear, 1)
assert.equal(coverage.create_empty, 1)

// {table.unpack(t)} keeps every result. The fastcall accepts that while the
// sequence fits in the stack reserved before the call, and then the wrapper
// never runs. A full collection before each measured call leaves this
// function room for 63 results and not 64; past that the fastcall declines
// and the range is counted. Fixed results never take the fastcall.
function multretExtra(n) {
  const before = measured.work().steps
  measured.call('create_n', n)
  const created = measured.work().steps
  const got = measured.call('multret_n', n)
  const after = measured.work().steps
  assert.equal(got, n, `constructor unpack of ${n}`)
  return after - created - (created - before)
}
assert.equal(multretExtra(8), 0)
assert.equal(multretExtra(63), 0)
assert.equal(multretExtra(64), 65)
assert.equal(coverage.multret, 2001)

measured.close()
console.log('unpack: ok')
