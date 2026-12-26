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
-- written straight through when it changes: every event ends with sync, and
-- so does whatever else changed the view before it is next drawn (a timer,
-- a host's answer, the database opening: jevons.luau, view).
-- Replacing a bundle also checks that the current view has been written.
-- The row is in the device's
-- database the moment it is written; reaching the Mac is sqlpipe's.
--
-- At start, and in every new bundle, the rows are read once and each fact
-- is put back as soon as what it needs is there (a topic's card waits for
-- the topics). Until then, the visible default cannot replace what was kept.
-- A fact's reader and restorer know when its object is ready or has gone.

local facts = require("facts")

local M = {}

local UPSERT = [[INSERT INTO view_state(name, value, at) VALUES(?, ?, ?)
	ON CONFLICT(name) DO UPDATE SET value=excluded.value, at=excluded.at]]

-- read gives the fact as it is now, or nil where it cannot be said now (what
-- is kept then stands); apply puts a kept value back and says whether it is
-- done (false: not yet possible, ask again).
type Fact = { name: string, read: () -> string?, apply: (string) -> boolean }
local list: { Fact } = {}
local written: { [string]: string } = {}
local waiting: { [string]: string | false } = {}
local loaded = false
local unsupported = false
local busy = false
local writes = 0

-- Registers a fact. Facts are put back in the order they are registered,
-- so one that needs another (a Settings page needs Settings) comes after it.
function M.fact(name: string, read: () -> string?, apply: (string) -> boolean)
	table.insert(list, { name = name, read = read, apply = apply })
end

local function load(): boolean
	local rows = facts.query("SELECT name, value FROM view_state", {})
	if rows == nil then return false end
	for _, r in rows do
		if type(r.name) == "string" and type(r.value) == "string" then
			written[r.name] = r.value
			if r.value ~= "" and waiting[r.name] ~= false then
				waiting[r.name] = r.value
			end
		end
	end
	loaded = true
	return true
end

-- An explicit choice overrides restoration of the same fact.
function M.replaced(name: string)
	if loaded then
		waiting[name] = nil
	else
		waiting[name] = false
	end
end

-- Puts back what is waiting, then writes each fact that changed. The bundle
-- may be replaced once every change it could read is safely written.
function M.sync(): boolean
	if unsupported then return true end
	if busy then
		return false
	end
	if not loaded then
		if not load() then
			unsupported = facts.unsupported()
			return unsupported
		end
	end
	busy = true
	local stored = true
	for _, f in list do
		local want = waiting[f.name]
		if type(want) == "string" then
			local ok, done = pcall(f.apply, want)
			if not ok then
				if host.log then host.log("view state " .. f.name .. ": " .. tostring(done)) end
			elseif done == true then
				waiting[f.name] = nil
			end
		else
			local ok, value = pcall(f.read)
			if not ok then
				stored = false
				if host.log then host.log("view state " .. f.name .. ": " .. tostring(value)) end
			elseif type(value) == "string" and value ~= written[f.name] then
				local kept, problem = facts.exec(UPSERT, { f.name, value, facts.now_ms() })
				if kept then
					written[f.name] = value
					writes += 1
				else
					stored = false
					if host.log then host.log("could not keep view state " .. f.name .. ": " .. tostring(problem)) end
				end
			end
		end
	end
	busy = false
	return stored
end

-- The device's database is opened without being waited for on some hosts
-- (facts.luau, declare), and nothing that happens then is an event: the
-- rows are read, and what was kept put back, the moment they can be.
facts.once_ready(function()
	M.sync()
	if host.invalidate then host.invalidate() end
end)

-- For tests: rows written, and whether anything still waits to be put back.
function M.writes(): number
	return writes
end

function M.names(): { string }
	local out: { string } = {}
	for _, f in list do
		table.insert(out, f.name)
	end
	return out
end

function M.waiting(): boolean
	for _, value in waiting do
		if type(value) == "string" then return true end
	end
	return false
end

return M
