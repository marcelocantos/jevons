// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// What the hosts let the bundle's SQL do (ios/Jevons/Pad/PadSQL.h, which is
// the rule; this follows it, and takes its list of functions from it). A
// statement that a device would refuse fails here too, before any device runs
// it. The emulator and simulator journeys run the rule itself.

import { readFileSync } from 'node:fs'
import { constants as C } from 'node:sqlite'

const header = readFileSync(new URL('../../../ios/Jevons/Pad/PadSQL.h', import.meta.url), 'utf8')
const allowed = new Set([.../allowed\[\] = \{([^}]*)\}/s.exec(header)[1].matchAll(/"([^"]+)"/g)].map((m) => m[1]))
const HOST_TABLES = new Set(['pad_state', 'pad_log', 'served_bundle'])

function authorize(scope, op, table, column, database, origin) {
  if (origin) return C.SQLITE_DENY
  if (op === C.SQLITE_SELECT) return C.SQLITE_OK
  if (op === C.SQLITE_FUNCTION) return allowed.has(String(column).toLowerCase()) ? C.SQLITE_OK : C.SQLITE_DENY
  if (op === C.SQLITE_INSERT || op === C.SQLITE_UPDATE || op === C.SQLITE_DELETE) {
    if (scope.kind !== 'w') return C.SQLITE_DENY
  } else if (op !== C.SQLITE_READ) return C.SQLITE_DENY
  const name = String(table ?? '').toLowerCase()
  if (op === C.SQLITE_READ && scope.kind === 'chat' && name === 'json_each') return C.SQLITE_OK
  if (database !== 'main' || name === '' || /^(_|sqlite_|pragma_)/.test(name)) return C.SQLITE_DENY
  if (scope.kind === 'chat') return C.SQLITE_OK
  return !HOST_TABLES.has(name) && scope.tables.includes(name) ? C.SQLITE_OK : C.SQLITE_DENY
}

// Runs fn with the database held to what a device allows: kind is 'chat', or
// 'r' or 'w' for the device's own tables, as the bundle declared them.
export function under(db, kind, tables, fn) {
  const scope = { kind, tables }
  db.setAuthorizer((...args) => authorize(scope, ...args))
  try { return fn() } finally { db.setAuthorizer(null) }
}

export const declaredNames = (statements) => statements.map((s) => /^\s*CREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?(\w+)/i.exec(s)[1].toLowerCase())
