// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 Marcelo Cantos

// A chat replica for the Luau tests: the service's rows in a real SQLite,
// so the bundle's queries run as they do on a device (both hosts ship
// SQLite 3.48, with the JSON functions). A test gives it the conversation as
// one page ({configured, thread_id, title, running, messages: [...]}) and it
// writes what the service would: the `thread` row, a `message` row for each
// message, and the one-row page a bundle before those tables reads.

import { readFileSync } from 'node:fs'
import { DatabaseSync } from 'node:sqlite'
import { declaredNames, under } from './policy.mjs'

// The Mac's clock for a voice setting a test gives no time for: ten days ahead of any pad's.
const MAC_NOW = Date.now() + 10 * 86400_000

const chatSchema = readFileSync(new URL('../../service/chat.sql', import.meta.url), 'utf8')

// The service's side of it (internal/service/messages.go): the thread's row
// and one row per message, by its item id, changed only where it differs,
// with the number that only goes up. A page that says no thread is named
// (configured: false), or one that is not a page at all (a string).
export function conversationReplica(page, { db = new DatabaseSync(':memory:') } = {}) {
  // Where the owner's messages landed (internal/service/forward.go).
  db.exec(`CREATE TABLE IF NOT EXISTS landing (pk INTEGER PRIMARY KEY, owner_message TEXT NOT NULL UNIQUE, t3_message_id TEXT NOT NULL DEFAULT '',
    landed_at INTEGER NOT NULL DEFAULT 0, refused TEXT NOT NULL DEFAULT '', trying_since INTEGER NOT NULL DEFAULT 0, problem TEXT NOT NULL DEFAULT '')`)
  // What the pad answered itself, as the service shares it (internal/service/commandnotes.go).
  db.exec(chatSchema.match(/CREATE TABLE command_note_shared \([^;]+;/)[0].replace('CREATE TABLE', 'CREATE TABLE IF NOT EXISTS'))
  // The drafts the owner parked, as the service shares them (internal/service/parkeddrafts.go).
  db.exec(chatSchema.match(/CREATE TABLE parked_draft_shared \([^;]+;/)[0].replace('CREATE TABLE', 'CREATE TABLE IF NOT EXISTS'))
  // What the Mac can do for voice, and its answers to the pad's wishes for a reply's spoken form
  // (internal/service/voicefacts.go).
  db.exec(chatSchema.match(/CREATE TABLE capability \([^;]+;/)[0].replace('CREATE TABLE', 'CREATE TABLE IF NOT EXISTS'))
  db.exec(chatSchema.match(/CREATE TABLE speech_outcome \([^;]+;/)[0].replace('CREATE TABLE', 'CREATE TABLE IF NOT EXISTS'))
  // The pictures the messages name (internal/service/replyimages.go).
  db.exec(chatSchema.match(/CREATE TABLE reply_image \([^;]+;/)[0].replace('CREATE TABLE', 'CREATE TABLE IF NOT EXISTS'))
  // The Mac's answers to the pad's Open on Mac for a web address (internal/service/browse.go).
  db.exec(chatSchema.match(/CREATE TABLE browse_open \([^;]+;/)[0].replace('CREATE TABLE', 'CREATE TABLE IF NOT EXISTS'))
  db.exec(chatSchema.match(/CREATE TABLE open_on_mac \([^;]+;/)[0].replace('CREATE TABLE', 'CREATE TABLE IF NOT EXISTS'))
  // The service's calls for this pad (internal/service/owner_call.go).
  db.exec(chatSchema.match(/CREATE TABLE owner_call \([\s\S]+?\n\);/)[0].replace('CREATE TABLE', 'CREATE TABLE IF NOT EXISTS'))
  let rows = false
  const declare = () => {
    if (rows) return
    rows = true
    db.exec(`CREATE TABLE IF NOT EXISTS thread (pk INTEGER PRIMARY KEY CHECK (pk = 1), id TEXT NOT NULL, title TEXT NOT NULL DEFAULT '', active_run TEXT NOT NULL DEFAULT '',
      running INTEGER NOT NULL DEFAULT 0, editable INTEGER NOT NULL DEFAULT 0, idle_since INTEGER NOT NULL DEFAULT 0, messages_rev INTEGER NOT NULL DEFAULT 0)`)
    db.exec(`CREATE TABLE IF NOT EXISTS message (pk INTEGER PRIMARY KEY, thread_id TEXT NOT NULL, item_id TEXT NOT NULL, position INTEGER NOT NULL, message_id TEXT NOT NULL DEFAULT '',
      sender TEXT NOT NULL, at TEXT NOT NULL DEFAULT '', run_id TEXT NOT NULL DEFAULT '', text TEXT, truncated INTEGER NOT NULL DEFAULT 0, live INTEGER NOT NULL DEFAULT 0,
      edited INTEGER NOT NULL DEFAULT 0, original TEXT NOT NULL DEFAULT '', revises TEXT NOT NULL DEFAULT '', pictures TEXT NOT NULL DEFAULT '', rev INTEGER NOT NULL DEFAULT 0, cards TEXT NOT NULL DEFAULT '', images TEXT NOT NULL DEFAULT '',
      UNIQUE (thread_id, item_id))`)
    db.exec('CREATE TABLE IF NOT EXISTS voice_settings (pk INTEGER PRIMARY KEY CHECK (pk = 1), value TEXT NOT NULL)')
  }
  let rev = 0
  let wrote = new Map()
  let wroteThread
  const facts = (p) => {
    if (typeof p !== 'object' || p === null || p.configured !== true || typeof p.thread_id !== 'string') {
      // That service has none of these tables.
      if (rows) {
        db.exec('DROP TABLE thread; DROP TABLE message; DROP TABLE voice_settings')
        rows = false
        wrote = new Map()
        wroteThread = undefined
      }
      return
    }
    declare()
    if (wroteThread !== p.thread_id) {
      // What was left of this thread from before: rows not compared yet.
      wrote = new Map(db.prepare('SELECT item_id FROM message WHERE thread_id = ?').all(p.thread_id).map((r) => [r.item_id, '']))
      wroteThread = p.thread_id
    }
    const now = new Set()
    let changed = false
    for (const m of Array.isArray(p.messages) ? p.messages : []) {
      if (typeof m.id !== 'string') continue
      now.add(m.id)
      const enc = JSON.stringify(m)
      if (wrote.get(m.id) === enc) continue
      if (!changed) { changed = true; rev++ }
      wrote.set(m.id, enc)
      db.prepare(`INSERT INTO message (thread_id, item_id, position, message_id, sender, at, run_id, text, truncated, live, edited, original, revises, pictures, rev, cards, images)
        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
        ON CONFLICT(thread_id, item_id) DO UPDATE SET position = excluded.position, message_id = excluded.message_id, sender = excluded.sender, at = excluded.at,
          run_id = excluded.run_id, text = excluded.text, truncated = excluded.truncated, live = excluded.live, edited = excluded.edited, original = excluded.original,
          revises = excluded.revises, pictures = excluded.pictures, rev = excluded.rev, cards = excluded.cards, images = excluded.images`)
        .run(p.thread_id, m.id, Number(m.position ?? 0), m.message_id ?? '', String(m.from ?? 'other'), m.at ?? '', m.run ?? '',
          typeof m.text === 'string' ? m.text : null, m.truncated ? 1 : 0, m.live ? 1 : 0, m.edited ? 1 : 0, m.original ?? '', m.edits ?? m.revises ?? '',
          Array.isArray(m.pictures) ? m.pictures.join('\n') : '', rev, m.cards ?? '', Array.isArray(m.images) ? m.images.join('\n') : '')
    }
    for (const id of [...wrote.keys()]) {
      if (now.has(id)) continue
      if (!changed) { changed = true; rev++ }
      wrote.delete(id)
      db.prepare('DELETE FROM message WHERE thread_id = ? AND item_id = ?').run(p.thread_id, id)
    }
    db.prepare(`INSERT INTO thread (pk, id, title, active_run, running, editable, idle_since, messages_rev) VALUES (1, ?, ?, ?, ?, ?, ?, ?)
      ON CONFLICT(pk) DO UPDATE SET id = excluded.id, title = excluded.title, active_run = excluded.active_run, running = excluded.running,
        editable = excluded.editable, idle_since = excluded.idle_since, messages_rev = excluded.messages_rev`)
      .run(p.thread_id, p.title ?? '', p.active_run ?? '', p.running ? 1 : 0, p.edits ? 1 : 0, Number(p.idle_since ?? 0), rev)
    if (p.voice !== undefined) {
      // The service says when each value was chosen (remembered.go). A page that does not say is a
      // choice made on the Mac just now, later than anything the pad chose in the test.
      let voice = p.voice
      if (voice && typeof voice === 'object' && voice.at === undefined) {
        const at = {}
        for (const k of Object.keys(voice)) if (k !== 'rev') at[k] = MAC_NOW + Number(voice.rev ?? 0)
        voice = { ...voice, at }
      }
      db.prepare('INSERT INTO voice_settings (pk, value) VALUES (1, ?) ON CONFLICT(pk) DO UPDATE SET value = excluded.value').run(JSON.stringify(voice))
    }
  }
  const set = (p) => {
    facts(p)
  }
  if (page !== undefined) set(page)
  // (An empty Luau table arrives as {}.)
  const query = (sql, args) => under(db, 'chat', [], () => db.prepare(sql).all(...(Array.isArray(args) ? args : []))).map((r) => ({ ...r }))
  const land = (pk, id, at = Date.now(), messageID = `x:thread-send:jevons-pad-d-${id}`) => {
    db.prepare(`INSERT INTO landing (pk, owner_message, t3_message_id, landed_at) VALUES (?, ?, ?, ?)
      ON CONFLICT(pk) DO UPDATE SET t3_message_id = excluded.t3_message_id, landed_at = excluded.landed_at, problem = ''`).run(pk, id, messageID, at)
    return messageID
  }
  const refuse = (pk, id, why) => db.prepare('INSERT INTO landing (pk, owner_message, refused) VALUES (?, ?, ?) ON CONFLICT(pk) DO UPDATE SET refused = excluded.refused').run(pk, id, why)
  const trouble = (pk, id, why) => db.prepare('INSERT INTO landing (pk, owner_message, trying_since, problem) VALUES (?, ?, 1, ?) ON CONFLICT(pk) DO UPDATE SET problem = excluded.problem').run(pk, id, why)
  return { db, set, query, land, refuse, trouble, owns: (sql) => /conversation|landing|\bthread\b|\bmessage\b|voice_settings|\bcommand_note_shared\b|\bparked_draft_shared\b|\bcapability\b|\bspeech_outcome\b|\breply_image\b|\bbrowse_open\b|\bopen_on_mac\b|\bowner_call\b/.test(sql) }
}

// The device's own database (facts.luau), with the service's landings beside
// it: the host functions a VM needs, and the owner's messages as they are
// written. onMessage is given each one with the function that plays the
// service: settle(true, {message_id}) lands it, settle(false, why, 422 or
// 409) refuses it, any other status leaves it on its way with that trouble.
// now gives the time a landing is stamped with, in milliseconds: a test that
// sets the pad's clock passes the same one, so the two agree however long
// the test takes to run.
// The replica lives as long as the device: a pad started again on the same
// device (opts.device) sees where its messages landed, as a real one does.
const replicas = new WeakMap()
export function deviceFacts(onMessage, db = new DatabaseSync(':memory:'), { now = () => Date.now() } = {}) {
  const replica = replicas.get(db) ?? conversationReplica()
  replicas.set(db, replica)
  const query = (sql, args) => db.prepare(sql).all(...(Array.isArray(args) ? args : [])).map((r) => ({ ...r }))
  let seen = db.prepare("SELECT 1 FROM sqlite_master WHERE name = 'owner_message'").get()
    ? db.prepare('SELECT COALESCE(MAX(pk), 0) AS pk FROM owner_message').get().pk : 0
  let tables = []
  const host = {
    device_schema: (statements) => {
      tables = declaredNames(statements)
      for (const s of statements) db.exec(s.replace(/^CREATE TABLE /, 'CREATE TABLE IF NOT EXISTS '))
      return true
    },
    device_query: (sql, args) => under(db, 'r', tables, () => query(sql, args)),
    device_exec: (sql, args) => {
      const { changes } = under(db, 'w', tables, () => db.prepare(sql).run(...(Array.isArray(args) ? args : [])))
      if (onMessage && changes && /INTO owner_message/.test(sql)) {
        for (const m of query('SELECT * FROM owner_message WHERE pk > ? ORDER BY pk', [seen])) {
          seen = m.pk
          onMessage({ text: m.text, key: m.id, thread: m.thread_id, spoken: m.spoken === 1 ? true : undefined, resends: m.resends ?? undefined, speaker: m.speaker == null ? undefined : m.speaker === 1 },
            (ok, result, status) => ok ? replica.land(m.pk, m.id, now(), result.message_id)
              : status === 422 || status === 409 ? replica.refuse(m.pk, m.id, result) : replica.trouble(m.pk, m.id, result))
        }
      }
      return changes
    },
    chat_query: (sql, args) => replica.owns(sql) ? replica.query(sql, args) : [],
  }
  return { db, replica, query, host, names: Object.keys(host) }
}

// The thread as a test tells it: each page's messages are added to those the
// thread already has (by id, as T3 does), another thread starts afresh, and
// `told` lets the app know the replica changed.
export function threadRows(replica, told) {
  let thread = null
  return (page) => {
    if (typeof page !== 'object' || page === null || page.configured !== true) {
      thread = null
      replica.set(page)
    } else {
      const had = thread && thread.thread_id === page.thread_id ? thread.messages : []
      const by = new Map(had.map((m) => [m.id, m]))
      for (const m of page.messages ?? []) by.set(m.id, m)
      thread = { ...page, messages: [...by.values()].sort((a, b) => a.position - b.position) }
      replica.set(thread)
    }
    told()
  }
}

// The modules the conversation's rows are read with, for a test that names
// its own.
export const CHAT_INFO = { state: 'live', seq: 1 }
