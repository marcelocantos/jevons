--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- This device's own facts (docs/sqlpipe-model.md): tables of the device
-- database, written only here, which the service's replica adopts. The
-- bundle declares every one of them in one place, in a call of its own at
-- load: reopening the database over a new table is slow on a busy phone,
-- and no tap may carry it into its time limit. A failed declaration is not
-- remembered; the next use declares again. A host without the device
-- database (an older app) has no facts, and each caller says what it does
-- instead.

local clock = require("clock")
local json = require("json")
local S = require("state")
local M = {}

-- Everything here is ephemeral: this device can be wiped. What must outlast
-- it the service keeps in a table of its own (docs/sqlpipe-model.md, "What a
-- device says is ephemeral"), and a new table says which kind it is in
-- internal/service/padtables_test.go, or the gate fails.
local TABLES = {
    [[CREATE TABLE practice_observation (
  pk INTEGER PRIMARY KEY,
  kind TEXT NOT NULL,
  name TEXT NOT NULL,
  epoch INTEGER NOT NULL,
  at INTEGER NOT NULL,
  value TEXT NOT NULL,
  UNIQUE(kind, name)
)]],
	-- What the owner wrote, keyed by its rowid, named by the send's own
	-- stable name (its identity in T3 too). The service forwards it and says
	-- where it landed in its own `landing` table. draft_rev is the revision
	-- of the conversation's draft this message is (thread_draft): writing the
	-- message is what spends that revision, so there is no second write that
	-- an interruption could part from the first. resends is the id of the
	-- refused message this one takes the place of. about and about_name: the
	-- card selected when the words were written, by id and by its badge then
	-- (the service says so to the agent, and a send again keeps them). (draft_no:
	-- an earlier bundle's count of sends. Columns are only ever appended.)
	-- speaker: whether the device's speaker (its reply voice) was on as the
	-- words were written, 1 or 0, NULL when that was not known. The service
	-- tells the agent when it was off; the owner's screen shows nothing for it.
	-- A dictated send opens its own voice_reply in the same statement:
	-- empty until a durable verdict names the reply, NULL for typed and
	-- pre-upgrade rows. Keep its run and position when the transcript
	-- identifies it, even if its bubble later leaves the page.
	[[CREATE TABLE owner_message (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  thread_id TEXT NOT NULL,
  text TEXT NOT NULL,
  spoken INTEGER NOT NULL DEFAULT 0,
  written_at INTEGER NOT NULL,
  draft_no INTEGER,
  topic_id TEXT NOT NULL DEFAULT '',
  ask_hash TEXT NOT NULL DEFAULT '',
  option TEXT NOT NULL DEFAULT '',
  draft_rev INTEGER,
  resends TEXT,
  pictures TEXT NOT NULL DEFAULT '',
  about TEXT NOT NULL DEFAULT '',
  about_name TEXT NOT NULL DEFAULT '',
  voice_reply TEXT,
  voice_cancelled INTEGER NOT NULL DEFAULT 0,
  voice_run TEXT,
  voice_position INTEGER,
  speaker INTEGER,
  revises TEXT NOT NULL DEFAULT '',
  was TEXT NOT NULL DEFAULT '',
  withdrawn INTEGER NOT NULL DEFAULT 0
)]],
	-- What the owner has written in each conversation and not sent: one row
	-- a conversation, keyed by it, written at every change (compose.luau).
	-- rev goes up with every write and never back. The row is the composer's
	-- text unless an owner_message carries its rev, which says those words
	-- were sent. Nothing else clears it but the owner. Attachment handles are
	-- one per line. edit_*: the earlier message open in the composer, and
	-- what was being written before it was opened. adopted names the legacy
	-- sources taken up here, one per line, even after later edits and sends.
	[[CREATE TABLE thread_draft (
  pk INTEGER PRIMARY KEY,
  thread_id TEXT NOT NULL UNIQUE,
  rev INTEGER NOT NULL,
  text TEXT NOT NULL DEFAULT '',
  voice INTEGER NOT NULL DEFAULT 0,
  heard TEXT NOT NULL DEFAULT '',
  attachments TEXT NOT NULL DEFAULT '',
  edit_ref TEXT,
  edit_was TEXT,
  edit_stash TEXT,
  edit_note TEXT,
  edit_attachments TEXT NOT NULL DEFAULT '',
  updated_at INTEGER NOT NULL,
  adopted TEXT NOT NULL DEFAULT ''
)]],
	-- An earlier bundle's one draft (pk 1), whatever conversation it was for.
	-- Read once, by its own conversation, and blanked (compose.luau, adopt).
	[[CREATE TABLE draft (
  pk INTEGER PRIMARY KEY,
  thread_id TEXT,
  text TEXT NOT NULL DEFAULT '',
  voice INTEGER NOT NULL DEFAULT 0,
  heard TEXT NOT NULL DEFAULT '',
  attachments TEXT NOT NULL DEFAULT '',
  edit_key TEXT,
  edit_ref TEXT,
  edit_was TEXT,
  edit_stash TEXT,
  edit_note TEXT,
  edit_attachments TEXT NOT NULL DEFAULT '',
  drafts INTEGER NOT NULL DEFAULT 0,
  rev INTEGER NOT NULL DEFAULT 0,
  updated_at INTEGER NOT NULL
)]],
	-- What the recogniser heard and what the owner submitted from that
	-- composer. The service compares the fields to learn vetted words
	-- (🎯T1487). The submission's own id makes the evidence immutable.
	-- message: the message the row is about when it is not the row's own
	-- (an edit of a sent message has an id of its own). said: every word
	-- dictated into that message, so a change to a typed word is not taken
	-- for a mishearing.
	[[CREATE TABLE dictation_correction (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  heard TEXT NOT NULL,
  written TEXT NOT NULL,
  corrected_at INTEGER NOT NULL,
  message TEXT NOT NULL DEFAULT '',
  said TEXT NOT NULL DEFAULT ''
)]],
	-- The owner took a learned word out (Settings, learned.luau). The row
	-- names the word by the chat replica's learned_term row, its id and the
	-- time on it, never by its letters: the service takes it off every
	-- device, and an id that has since come to mean nothing removes nothing.
	[[CREATE TABLE learned_term_removal (
  pk INTEGER PRIMARY KEY,
  learned_at INTEGER NOT NULL,
  at INTEGER NOT NULL
)]],
	-- When the owner last chose each topic on this device. The strip's order
	-- is a query over it (most recent first), so it survives an upgrade, a
	-- restart and a new bundle. Keyed by the topic's own id.
	[[CREATE TABLE topic_selection (
  pk INTEGER PRIMARY KEY,
  topic_id TEXT NOT NULL UNIQUE,
  selected_at INTEGER NOT NULL
)]],
	-- A hosted dictation the owner started, keyed by its own id (the voice
	-- link's session id). How quickly words came: milliseconds from the tap
	-- to the first word, by which route (direct to the provider, or relayed
	-- through the Mac) and whether the direct key was kept warm. Metadata
	-- for the service, never shown to the owner. NULL means the old
	-- bundle only recorded timing. A new row starts as listening, then:
	-- outcome stopped (the listen ended and its final came), failed
	-- (problem is the host's words for what failed) or interrupted (problem
	-- says by what: a module failure, or the app went away mid-listen,
	-- marked when the next dictation starts).
	[[CREATE TABLE dictation (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  thread_id TEXT NOT NULL DEFAULT '',
  started_at INTEGER NOT NULL,
  route TEXT,
  warm_key INTEGER,
  first_words_ms INTEGER,
  ended_at INTEGER,
  outcome TEXT,
  problem TEXT
)]],
	-- The emoji on a message, keyed by the message's own id. An empty emoji
	-- is the owner taking it off. The service keeps the latest across
	-- devices in message_reaction (docs/sqlpipe-model.md).
	[[CREATE TABLE reaction (
  pk INTEGER PRIMARY KEY,
  message_id TEXT NOT NULL UNIQUE,
  emoji TEXT NOT NULL,
  at INTEGER NOT NULL
)]],
	-- When the owner last used an emoji. The recent rail is a query over
	-- this, most recent first, not a list stored by position.
	[[CREATE TABLE emoji_use (
  pk INTEGER PRIMARY KEY,
  emoji TEXT NOT NULL UNIQUE,
  used_at INTEGER NOT NULL
)]],
	[[CREATE TABLE topic_pick (
  pk INTEGER PRIMARY KEY,
  topic_id TEXT NOT NULL,
  at INTEGER NOT NULL,
  how TEXT NOT NULL
)]],
	-- Conditions this pad can act on. The service owns their shared identity.
	[[CREATE TABLE pad_topic (
  pk INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  title TEXT NOT NULL,
  summary TEXT NOT NULL,
  purpose TEXT NOT NULL
)]],
	-- An empty choice is a wake.
	[[CREATE TABLE snooze_wish (
  pk INTEGER PRIMARY KEY,
  topic_id TEXT NOT NULL UNIQUE,
  choice TEXT NOT NULL,
  at INTEGER NOT NULL,
  ask_hash TEXT NOT NULL DEFAULT ''
)]],
	-- Whether this device said each agent reply aloud (voice.luau), keyed by
	-- the reply's own id: due (owed aloud), spoken, skipped (owed and not
	-- said, which the owner is shown) or silent (never owed), with why
	-- in words. due_at is when it became owed; the
	-- oldest owed reply is said whenever the voice is free. position is the
	-- reply's place in the conversation (rows below the transcript are
	-- pruned); waited_ms is how long it has waited while the voice was free
	-- (the age limit); seen is 1 once the owner put away the line saying it
	-- was skipped; said names the first paragraph that was spoken, so an
	-- amendment to it is owed again. (Columns are only ever appended.)
	[[CREATE TABLE reply_voice (
  pk INTEGER PRIMARY KEY,
  message_id TEXT NOT NULL UNIQUE,
  thread_id TEXT NOT NULL,
  state TEXT NOT NULL,
  why TEXT NOT NULL DEFAULT '',
  due_at INTEGER NOT NULL,
  at INTEGER NOT NULL,
  position INTEGER,
  waited_ms INTEGER NOT NULL DEFAULT 0,
  seen INTEGER NOT NULL DEFAULT 0,
  said TEXT NOT NULL DEFAULT ''
)]],
	-- This device's attention to each conversation (voice.luau), keyed by
	-- its thread: upto, before which no reply is this device's to decide (its
	-- first read of the thread); speaker, the manual latch; await_after and
	-- await_cancelled, the previous bundle's pending turn and whether the owner
	-- asked to skip it; hands_free_after, the unread replies covered by
	-- hands-free. The facts stand while the conversation or app is away.
	-- at is when it was written. (Columns are only ever appended.)
	[[CREATE TABLE voice_thread (
  pk INTEGER PRIMARY KEY,
  thread_id TEXT NOT NULL UNIQUE,
  upto INTEGER NOT NULL,
  speaker INTEGER NOT NULL DEFAULT 0,
  await_after INTEGER,
  at INTEGER NOT NULL,
  await_cancelled INTEGER NOT NULL DEFAULT 0,
  hands_free_after INTEGER
)]],
	-- Whether this device listens all the time for "Hey Jevons" (ears.luau):
	-- one row, the owner's choice and when they made it. No row: it listens.
	[[CREATE TABLE ears (
  pk INTEGER PRIMARY KEY,
  listening INTEGER NOT NULL,
  at INTEGER NOT NULL
)]],
	-- An earlier bundle's car choices, by hardware address: moved to car_flag
	-- and deleted (car.luau), since no address belongs on sqlpipe.
	[[CREATE TABLE car_mark (
  pk INTEGER PRIMARY KEY,
  address TEXT NOT NULL UNIQUE,
  counts INTEGER NOT NULL,
  at INTEGER NOT NULL
)]],
	-- Whether the owner counts a paired Bluetooth device as one of their
	-- cars (car.luau): one row a device they switched in Settings, with when.
	-- id is this device's keyed hash of its address, name what the device
	-- broadcasts. The service keeps the latest across devices.
	[[CREATE TABLE car_flag (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL DEFAULT '',
  counts INTEGER NOT NULL,
  at INTEGER NOT NULL
)]],
	[[CREATE TABLE device_view (
  pk INTEGER PRIMARY KEY,
  seen_position INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  foreground INTEGER NOT NULL DEFAULT 0
)]],
	-- What is true of an inverter's module: who it is, which network it was
	-- last told to join and when, and where and when it was last seen there.
	[[CREATE TABLE inverter_module (
  pk INTEGER PRIMARY KEY,
  mac TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL DEFAULT '',
  home_ssid TEXT NOT NULL DEFAULT '',
  sent_at INTEGER NOT NULL DEFAULT 0,
  seen_at INTEGER NOT NULL DEFAULT 0,
  address TEXT NOT NULL DEFAULT ''
)]],
	-- What a device is doing about one: the step it is on, or how it ended.
	[[CREATE TABLE inverter_setup (
  pk INTEGER PRIMARY KEY,
  pad_id TEXT NOT NULL UNIQUE,
  mac TEXT NOT NULL DEFAULT '',
  step TEXT NOT NULL DEFAULT '',
  outcome TEXT NOT NULL DEFAULT '',
  reason TEXT NOT NULL DEFAULT '',
  at INTEGER NOT NULL DEFAULT 0
)]],
	-- The check on how the wake phrase sounds in this person's voice
	-- (teach.luau), one row a phrase: the fitted weights (base64 of float32s)
	-- with their offset, line and shape, when they were fitted, whether the
	-- person has it in use, the last counts as JSON, and the wakes the check
	-- has turned away since it was switched on (rejected, and when last).
	-- collecting, kept and kept_ms are no longer written. Numbers only: no
	-- sound is here.
	[[CREATE TABLE voice_check (
  pk INTEGER PRIMARY KEY,
  phrase TEXT NOT NULL UNIQUE,
  weights TEXT NOT NULL DEFAULT '',
  bias REAL NOT NULL DEFAULT 0,
  threshold REAL NOT NULL DEFAULT 0,
  span INTEGER NOT NULL DEFAULT 0,
  dim INTEGER NOT NULL DEFAULT 0,
  fitted_at INTEGER NOT NULL DEFAULT 0,
  enabled INTEGER NOT NULL DEFAULT 0,
  collecting INTEGER NOT NULL DEFAULT 0,
  tested TEXT NOT NULL DEFAULT '',
  rejected INTEGER NOT NULL DEFAULT 0,
  rejected_at INTEGER NOT NULL DEFAULT 0,
  kept INTEGER NOT NULL DEFAULT 0,
  kept_ms INTEGER NOT NULL DEFAULT 0,
  at INTEGER NOT NULL DEFAULT 0
)]],
	-- What a recording the person made for that check came to, one row a
	-- take: the speech model's rows for it (base64 of float32s) and where its
	-- voice ends, its length, and whether today's rule woke on it (1, 0, or
	-- -1 where it was not asked). The sound itself is kept nowhere.
	[[CREATE TABLE voice_take (
  pk INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  numbers TEXT NOT NULL,
  voice_end INTEGER NOT NULL DEFAULT 0,
  seconds REAL NOT NULL DEFAULT 0,
  heard INTEGER NOT NULL DEFAULT -1,
  at INTEGER NOT NULL DEFAULT 0
)]],
	-- Whether the owner muted this device's voice by a hold on the speaker
	-- (voice.luau): one row. No row: not muted.
	[[CREATE TABLE output_mute (
  pk INTEGER PRIMARY KEY,
  muted INTEGER NOT NULL,
  at INTEGER NOT NULL
)]],
	-- A live location share the owner started on this device
	-- (docs/design/live-location.md): who it is for, from when and until
	-- when, keyed by the share's public id on the host. The link and its
	-- secret are never a row: the host holds them for as long as the
	-- process lives. A restart ends publishing; the next Luau start writes
	-- location_stop if this host is no longer sharing. The position is never
	-- a row either: it goes sealed from this device to the host.
	[[CREATE TABLE location_share (
  pk INTEGER PRIMARY KEY,
  share_id TEXT NOT NULL UNIQUE,
  recipient TEXT NOT NULL,
  started_at INTEGER NOT NULL,
  until INTEGER NOT NULL,
  link TEXT NOT NULL DEFAULT '',
  at INTEGER NOT NULL
)]],
	-- The request this device has already acted on, even across a VM
	-- reload. Failure is a code, never a host exception or a link.
	-- seen is 1 once the owner put away the line saying it failed.
	[[CREATE TABLE location_attempt (
  pk INTEGER PRIMARY KEY,
  request_id TEXT NOT NULL UNIQUE,
  failure TEXT NOT NULL DEFAULT '',
  seen INTEGER NOT NULL DEFAULT 0
)]],
	-- A viewer process publishes its public key. Only it can open the
	-- phone's wrapped capability for a running share.
	[[CREATE TABLE location_reader (
  pk INTEGER PRIMARY KEY,
  public_key TEXT NOT NULL
)]],
	[[CREATE TABLE location_grant (
  pk INTEGER PRIMARY KEY,
  share_id TEXT NOT NULL,
  reader TEXT NOT NULL,
  envelope TEXT NOT NULL,
  UNIQUE (share_id, reader)
)]],
	[[CREATE TABLE location_interruption (
  pk INTEGER PRIMARY KEY,
  share_id TEXT NOT NULL UNIQUE,
  cause TEXT NOT NULL
)]],
	-- The owner chose Note to Self for this share. Only the Mac that
	-- minted it can open the host's envelope. No address or message body.
	[[CREATE TABLE location_signal (
  pk INTEGER PRIMARY KEY,
  share_id TEXT NOT NULL UNIQUE,
  sealed_secret TEXT NOT NULL
)]],
	-- The owner stopped a share early, on this device, whichever device
	-- started it. The service shows every device (location_sharing).
	[[CREATE TABLE location_stop (
  pk INTEGER PRIMARY KEY,
  share_id TEXT NOT NULL UNIQUE,
  at INTEGER NOT NULL
)]],
	-- "Tell my wife when I'm 5 minutes from home" (nearhome.luau,
	-- docs/design/near-home.md). The owner said it at this phone: one row a
	-- watch, by an id made here, and until when it runs. No position.
	[[CREATE TABLE near_home_watch (
  pk INTEGER PRIMARY KEY,
  arm_id TEXT NOT NULL UNIQUE,
  armed_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
)]],
	-- How a watch ended, written once: near (this phone judged the owner
	-- about 5 minutes from home, which is what has her told), cancelled (on
	-- any device), arrived, home, expired, interrupted or blocked.
	[[CREATE TABLE near_home_end (
  pk INTEGER PRIMARY KEY,
  arm_id TEXT NOT NULL UNIQUE,
  at INTEGER NOT NULL,
  reason TEXT NOT NULL
)]],
	-- Who a spoken name is, asked once and remembered on every device
	-- through the service's replica of these facts. channel is how the
	-- owner reaches them; Signal until they say otherwise.
	[[CREATE TABLE location_person (
  pk INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  spoken TEXT NOT NULL,
  channel TEXT NOT NULL DEFAULT 'signal',
  at INTEGER NOT NULL
)]],
	-- How each of an agent's applets stands on this device (applets.luau,
	-- docs/design/applets.md), one row an applet, by its name: the source
	-- it runs (hash), whether it is running and its sheet up, the applet's
	-- own report for the agent (status, JSON) and why it stopped (problem).
	-- closed is the agent's shown_at the owner closed here, and stopped the
	-- agent's started_at the owner stopped here (-1: neither). The service
	-- reads these for `jevons applet list`.
	[[CREATE TABLE applet_status (
  pk INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  hash TEXT NOT NULL,
  running INTEGER NOT NULL,
  shown INTEGER NOT NULL,
  closed INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT '{}',
  problem TEXT NOT NULL DEFAULT '',
  at INTEGER NOT NULL,
  stopped INTEGER NOT NULL DEFAULT -1
)]],
	-- A setting the owner made on this device, by its name; value is JSON.
	[[CREATE TABLE setting (
  pk INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  value TEXT NOT NULL,
  at INTEGER NOT NULL
)]],
	[[CREATE TABLE setting_removal (
  pk INTEGER PRIMARY KEY,
  source TEXT NOT NULL,
  key TEXT NOT NULL,
  at INTEGER NOT NULL,
  UNIQUE(source, key)
)]],
}

-- "new" until the tables are declared, "asking" while a host that can do it
-- off its main thread is declaring them, "ready", or "none" on a host with no
-- device database.
local standing = "new"
local problem: string? = nil
local waiting: { () -> () } = {}

local function settled()
	standing, problem = "ready", nil
	local fns = waiting
	waiting = {}
	for _, fn in fns do
		fn()
	end
end

local function failed(err: any)
	standing = "new"
	local why = tostring(err)
	if why ~= problem and host.event then
		host.event("client.error", "could not declare the device's tables: " .. why, {})
	end
	problem = why
end

local function declare()
	if standing ~= "new" then return end
	local h: any = host
	if not (h.device_schema and h.device_exec and h.device_query) then
		standing = "none"
		return
	end
	if S.can ~= nil and S.can("device_schema_async") then
		-- Opening the database over new tables is the host's slowest call. It
		-- is never waited for inside a handler.
		standing = "asking"
		local ok, err = pcall(h.device_schema, TABLES, function(done: any, why: any)
			if done == true then
				settled()
			else
				failed(why)
			end
			host.invalidate()
		end)
		if not ok then
			failed(err)
		end
		return
	end
	local ok, err = pcall(h.device_schema, TABLES)
	if ok then
		settled()
	else
		failed(err)
	end
end
if host.after then
	host.after(0, declare)
end

-- Whether this device's facts can be read and written now.
function M.ready(): boolean
	if standing == "new" then
		declare()
	end
	return standing == "ready"
end

-- A host with no device store can only keep facts in memory. A store that
-- failed to open may still hold facts and must be read once it opens.
function M.unsupported(): boolean
	return standing == "none"
end

-- Runs fn now if the facts are ready, else once they are.
function M.when_ready(fn: () -> ())
	if M.ready() then
		fn()
	elseif standing ~= "none" then
		table.insert(waiting, fn)
	end
end

-- Why the facts are not ready: words for the owner, or nil while they are or
-- are on their way.
function M.problem(): string?
	if standing == "none" then
		return "This app cannot keep messages. Update it."
	end
	return if standing ~= "ready" and problem ~= nil then "This device could not open its storage." else nil
end

-- A write to this device's facts: ok, and the changed row count or the error.
function M.exec(sql: string, args: { any }): (boolean, any)
	if not M.ready() then
		return false, "no device database"
	end
	local h: any = host
	return pcall(h.device_exec, sql, args)
end

-- Rows of this device's facts, or nil when there are none to read.
function M.query(sql: string, args: { any }): { any }?
	if not M.ready() then
		return nil
	end
	local h: any = host
	local ok, rows = pcall(h.device_query, sql, args)
	if ok and type(rows) == "table" then
		return rows
	end
	return nil
end

-- MARK: What this device had before it was wiped

local on_restored: { () -> () } = {}

-- Runs fn whenever rows of this device's own tables were put back: what was
-- read of them before is out of date.
function M.on_restored(fn: () -> ())
	table.insert(on_restored, fn)
end

-- Only explicit removals survive a wipe. Absence from a new replica
-- says nothing about another pad's choices.
local keys: { [string]: string } = {
	setting = "name", ears = "pk", output_mute = "pk", voice_check = "phrase",
	location_person = "name", inverter_module = "mac",
}

function M.remove(source: string, key: string): boolean
	local column = keys[source]
	if not column then return false end
	local at = clock.wall_ms()
	local ok = M.exec([[INSERT INTO setting_removal (source, key, at) VALUES (?, ?, ?)
	ON CONFLICT(source, key) DO UPDATE SET at = excluded.at]], { source, key, at })
	if not ok then return false end
	return M.exec("DELETE FROM " .. source .. " WHERE " .. column .. " = ?", { key })
end

-- Every change to a chat replica can include a newer choice. Compare
-- the time of this row only, including local removals still converging.
function M.restore()
	local h: any = host
	if not h.chat_query or not h.chat_info or not M.ready() then return end
	local info = h.chat_info()
	if type(info) ~= "table" or info.state ~= "live" then return end
	local ok, rows = pcall(h.chat_query, "SELECT source, key, value FROM remembered", {})
	if not ok or type(rows) ~= "table" then return end
	local n = 0
	for _, r in rows do
		local key = keys[r.source]
		local row = if key then json.decode(r.value) else nil
		if type(row) ~= "table" then continue end
		local age = if r.source == "inverter_module" then "max(sent_at,seen_at)" else "at"
		local at = tonumber(row.at) or math.max(tonumber(row.sent_at) or 0,tonumber(row.seen_at) or 0)
		local sql, args
		if row.removed then
			sql = "DELETE FROM " .. r.source .. " WHERE " .. key .. " = ? AND " .. age .. " <= ?"
			args = {r.key, at}
		else
			local names, marks, updates = {}, {}, {}
			args = {}
			for name, value in row do
				if string.match(name, "^[%l_]+$") then
					table.insert(names, name)
					table.insert(marks, "?")
					table.insert(args, value)
					table.insert(updates, name .. " = excluded." .. name)
				end
			end
			if #names == 0 or row[key] == nil then continue end
			sql = "INSERT INTO " .. r.source .. " (" .. table.concat(names, ", ") .. ") SELECT "
				.. table.concat(marks, ", ") .. " WHERE NOT EXISTS (SELECT 1 FROM setting_removal WHERE source=? AND key=? AND at>=?)"
				.. " ON CONFLICT DO UPDATE SET " .. table.concat(updates, ", ") .. " WHERE " .. age .. " < ?"
			table.insert(args,r.source)
			table.insert(args,r.key)
			table.insert(args,at)
			table.insert(args,at)
		end
		local wrote, count = M.exec(sql,args)
		if wrote then
			n += tonumber(count) or 0
		else
			host.event("client.error","could not apply a remembered " .. r.source,{})
		end
	end
	if n > 0 then
		host.event("client.settings", "put back " .. n .. " remembered choices", {})
		for _, fn in on_restored do
			fn()
		end
		host.invalidate()
	end
end

-- MARK: Settings

local settings: { [string]: any }? = nil
M.on_restored(function()
	settings = nil
end)

-- A setting is on or off, a number or a name.
local function encoded(value: any): string
	if type(value) == "string" then
		return '"' .. string.gsub(value, '[%c"\\]', function(c: string): string
			return string.format("\\u%04x", string.byte(c))
		end) .. '"'
	end
	return tostring(value)
end

-- Writes the owner's choice. False when it could not be kept: it lasts
-- until the app restarts.
function M.set_setting(name: string, value: any): boolean
	if settings then
		settings[name] = value
	else
		settings = { [name] = value }
	end
	local ok = M.exec([[INSERT INTO setting (name, value, at) VALUES (?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET value = excluded.value, at = excluded.at]], { name, encoded(value), clock.wall_ms() })
	settings = if ok then nil else settings
	return ok
end

-- The owner's choice, or nil for none. pref is where an earlier bundle kept
-- it, taken up once.
function M.setting(name: string, pref: string): any
	if settings == nil then
		local rows = M.query("SELECT name, value FROM setting", {})
		if rows == nil then
			return host.pref(pref)
		end
		local now: { [string]: any } = {}
		for _, r in rows do
			now[r.name] = json.decode(r.value)
		end
		settings = now
	end
	local value = (settings :: any)[name]
	if value == nil then
		value = host.pref(pref)
		if value ~= nil then
			M.set_setting(name, value)
		end
	end
	return value
end

-- The time a fact carries: the wall clock in milliseconds (clock.luau).
function M.now_ms(): number
	return clock.wall_ms()
end

return M
