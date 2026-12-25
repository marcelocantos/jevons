// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// The browser host's Luau VM (internal/webpad/luau/bridge.cpp), with the
// same sandbox and limits as the iPad and Android hosts: luaL_sandbox,
// require over the bundle, 250 ms per call, 128 MiB of heap.
//
// Values cross as JSON. A Luau function arrives as a LuauFn; pass it back
// to invoke, and release it when done, or the VM keeps it alive.

export class LuauFn { constructor(ref) { this.ref = ref } }

// One module instance per build, shared by every VM made from it. A failed
// load is forgotten so a later createVM can try again.
const builds = {}
// VM handle -> host(name, args) for the build's host-call import.
const hosts = new Map()

function revive(key, value) {
  if (value !== null && typeof value === 'object' && !Array.isArray(value) &&
      typeof value.__luau_fn === 'number' && Object.keys(value).length === 1) {
    return new LuauFn(value.__luau_fn)
  }
  return value
}

function replace(key, value) {
  return value instanceof LuauFn ? { __luau_fn: value.ref } : value
}

function encode(value) {
  const text = JSON.stringify(value, replace)
  return text === undefined ? 'null' : text
}

function hostCall(handle, name, argsJSON) {
  const host = hosts.get(handle)
  if (!host) throw new Error('no host for this VM')
  return encode(host(name, JSON.parse(argsJSON, revive)))
}

import createLuau from './luau.js'
// clockCeilingMs is how long a call may run by the clock alone (2500 on the
// pads and here by default). A test on a machine so busy that a healthy call
// is stretched past it sets a longer one, or JEVONS_VM_CLOCK_CEILING_MS does
// for every VM it makes (the gate's UI steps); the pad itself sets neither.
export async function createVM({ hostNames, host, clockCeilingMs = Number(globalThis.process?.env?.JEVONS_VM_CLOCK_CEILING_MS) || 0 }) {
  const chosen = 'wasm'
  const M = await (builds.wasm ??= createLuau({ hostCall }))
  function withStrings(strings, fn) {
    const ptrs = strings.map((s) => M.stringToNewUTF8(s))
    try {
      return fn(...ptrs)
    } finally {
      for (const p of ptrs) M._free(p)
    }
  }

  // 'v' + JSON, 'a' (absent handler), or 'e' + message.
  function result(ptr) {
    const text = M.UTF8ToString(ptr)
    switch (text[0]) {
      case 'v': return JSON.parse(text.slice(1), revive)
      case 'a': return undefined
      case 'e': throw new Error(text.slice(1))
      default: throw new Error('Luau bridge returned an unknown result')
    }
  }

  function args(list) {
    return encode(list.map((a) => (a === undefined ? null : a)))
  }

  const handle = withStrings([encode(hostNames)], (names) => M._jv_create(names))
  if (!handle) throw new Error('could not create a Luau state')
  hosts.set(handle, host)
  if (clockCeilingMs > 0) M._jv_set_clock_ceiling(handle, clockCeilingMs)
  let closed = false
  function live() {
    if (closed) throw new Error('Luau VM is closed')
  }

  return {
    variant: chosen,
    load(modules, entry) {
      live()
      withStrings([encode(modules), entry], (m, e) => result(M._jv_load(handle, m, e)))
    },
    call(name, ...rest) {
      live()
      return withStrings([name, args(rest)], (n, a) => result(M._jv_call(handle, n, a)))
    },
    invoke(fn, ...rest) {
      live()
      if (!(fn instanceof LuauFn)) throw new TypeError('invoke needs a LuauFn')
      return withStrings([args(rest)], (a) => result(M._jv_invoke(handle, fn.ref, a)))
    },
    // Work done since the VM was made. steps counts calls and loop back
    // edges. While measure() is on, wrappers also add the element count of
    // table.find, concat, move, insert, remove, unpack and create when the
    // call reaches them. A sandboxed fastcall does not reach them:
    // statement table.insert (and a local still known to be that builtin),
    // and table.unpack when every result is kept and it fits in the stack
    // the call already has. Global unpack and table.clear are not wrapped.
    // allocated counts bytes requested: a realloc counts only its growth,
    // and a free is not subtracted. While measure() is on, math.random is
    // seeded, the collector is not paced by the clock, and a full
    // collection runs before each top-level call, so the same input on
    // this build gives the same numbers at any load. It is not a
    // wall-clock measurement, and it is not comparable across Luau builds,
    // word sizes, locales or timezones.
    work() {
      live()
      return { steps: M._jv_steps(handle), allocated: M._jv_allocated(handle) }
    },
    // Counting stays off until this is on. The pad's own VM never calls it.
    measure(on = true) {
      live()
      M._jv_measure(handle, on ? 1 : 0)
    },
    release(fn) {
      if (closed || !(fn instanceof LuauFn)) return
      M._jv_release(handle, fn.ref)
    },
    close() {
      if (closed) return
      if (!M._jv_destroy(handle)) throw new Error('cannot close a Luau VM while it is running')
      closed = true
      hosts.delete(handle)
    },
  }
}
