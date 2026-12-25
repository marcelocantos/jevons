--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Where the owner is in the app, kept as facts of this device, so an
-- update, a restart or a new bundle puts them back exactly there (the
-- owner, 2026-12-24: "if a dialog box is open, such as the settings page,
-- and I'm on a particular tab on that settings page, and maybe even the
-- cursor is on a particular control, I want all of that remembered
-- persistently").
--
-- Each fact is one row of view_state, by name, holding what is true now
-- ("settings" is the Settings page open, or ""), never an event. A fact is
-- written straight through when it changes: every event ends with sync, as
-- does the screen's own check (onscreen.luau), so nothing is waiting to be
-- flushed when an update or a restart arrives. The row is in the device's
-- database the moment it is written; reaching the Mac is sqlpipe's.
--
-- At start, and in every new bundle, the rows are read once and each fact
-- is put back as soon as what it needs is there (a topic's card waits for
-- the topics). Until it is, and for GIVE_UP seconds at most, that fact is
-- not written over. A fact that cannot be put back is dropped, never
-- retried: the owner is left on the screen they can see. (Where they are in
-- the transcript waits for the conversation's rows however long they take:
-- until then there is nothing the owner could have moved on to.)

local facts = require("facts")
local clock = require("clock")

local M = {}

-- How long a fact waits to be put back before it is given up, in seconds.
local GIVE_UP = 10

local UPSERT = [[INSERT INTO view_state(name, value, at) VALUES(?, ?, ?)
	ON CONFLICT(name) DO UPDATE SET value=excluded.value, at=excluded.at]]

-- read gives the fact as it is now, or nil where it cannot be said now (what
-- is kept then stands); apply puts a kept value back and says whether it is
-- done (false: not yet possible, ask again). A patient fact is never given up
-- by the clock: its apply says when the owner has moved on.
type Fact = { name: string, read: () -> string?, apply: (string) -> boolean, patient: boolean }
local list: { Fact } = {}
local written: { [string]: string } = {}
local waiting: { [string]: string } = {}
local loaded = false
local since = 0
local busy = false
local writes = 0

-- Registers a fact. Facts are put back in the order they are registered,
-- so one that needs another (a Settings page needs Settings) comes after it.
function M.fact(name: string, read: () -> string?, apply: (string) -> boolean, patient: boolean?)
	table.insert(list, { name = name, read = read, apply = apply, patient = patient == true })
end

local function load()
	loaded, since = true, clock.uptime()
	for _, r in facts.query("SELECT name, value FROM view_state", {}) or {} do
		if type(r.name) == "string" and type(r.value) == "string" then
			written[r.name] = r.value
			if r.value ~= "" then
				waiting[r.name] = r.value
			end
		end
	end
end

-- Puts back what is waiting, then writes each fact that changed.
function M.sync()
	if busy then
		return
	end
	if not loaded then
		if not facts.ready() then
			return
		end
		load()
	end
	busy = true
	local now = clock.uptime()
	for _, f in list do
		local want = waiting[f.name]
		if want ~= nil and not f.patient and now - since >= GIVE_UP then
			-- Too late: the owner has moved on, and what is true now is kept.
			waiting[f.name], want = nil, nil
		end
		if want ~= nil then
			local ok, done = pcall(f.apply, want)
			if not ok or done == true then
				waiting[f.name] = nil
			end
		else
			local ok, value = pcall(f.read)
			if ok and type(value) == "string" and value ~= written[f.name] then
				if facts.exec(UPSERT, { f.name, value, facts.now_ms() }) then
					written[f.name] = value
					writes += 1
				end
			end
		end
	end
	busy = false
end

-- For tests: rows written, and whether anything still waits to be put back.
function M.writes(): number
	return writes
end

function M.waiting(): boolean
	return next(waiting) ~= nil
end

return M
