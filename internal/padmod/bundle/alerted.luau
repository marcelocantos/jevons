--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Which alerts this device has already raised: one row a notification id
-- (device table alert_raised, facts.luau), with the revision it raised.
-- An alert buzzes once per (id, revision). Posting the same revision again
-- is skipped, whatever restarted in between: a new bundle, a process the
-- system ended, a wake push, a reboot. The fact is the device's own, so a
-- fresh process reads what the last one raised instead of starting from
-- nothing and raising every open question again.
--
-- Until the device's tables are open nothing is known, and a caller does not
-- raise anything new: known() says so, and when_known(fn) runs fn once it is.
-- A host with no device database keeps the facts in memory, as before.

local clock = require("clock")
local facts = require("facts")

local M = {}

-- FNV-1a, 32 bits: a revision is compared, never read, so a short name for
-- the words is enough and keeps them out of one more table.
local FNV_OFFSET = 2166136261
local FNV_PRIME_SHIFT = 24 -- 16777619 = 2^24 + 403
local FNV_PRIME_LOW = 403
local WORD = 4294967296

local raised: { [string]: string } = {}
local loaded = false

local function load(): boolean
	if loaded then
		return true
	end
	if facts.unsupported() then
		loaded = true
		return true
	end
	if not facts.ready() then
		return false
	end
	local rows = facts.query("SELECT alert_id, revision FROM alert_raised", {})
	if rows == nil then
		return false
	end
	local fresh: { [string]: string } = {}
	for _, row in rows do
		if type(row.alert_id) == "string" and type(row.revision) == "string" then
			fresh[row.alert_id] = row.revision
		end
	end
	raised, loaded = fresh, true
	return true
end

facts.on_restored(function()
	loaded = false
end)

-- A short name for what an alert says: its revision.
function M.revision(words: string): string
	local h = FNV_OFFSET
	for i = 1, #words do
		h = bit32.bxor(h, string.byte(words, i))
		h = (bit32.lshift(h, FNV_PRIME_SHIFT) + (h * FNV_PRIME_LOW) % WORD) % WORD
	end
	return string.format("%08x", h)
end

-- Whether what this device has raised can be read now.
function M.known(): boolean
	return load()
end

-- Runs fn once what this device has raised can be read.
function M.when_known(fn: () -> ())
	if load() then
		fn()
	else
		facts.when_ready(function()
			if load() then
				fn()
			end
		end)
	end
end

-- Whether this device already raised id at this revision.
function M.raised(id: string, revision: string): boolean
	return load() and raised[id] == revision
end

-- The ids this device has raised and not yet let go of.
function M.ids(): { string }
	local out: { string } = {}
	if load() then
		for id in raised do
			table.insert(out, id)
		end
	end
	return out
end

-- id was raised (or put in front of the owner some other way) at revision.
function M.mark(id: string, revision: string)
	if not load() or raised[id] == revision then
		return
	end
	raised[id] = revision
	facts.exec([[INSERT INTO alert_raised (alert_id, revision, at) VALUES (?, ?, ?)
		ON CONFLICT(alert_id) DO UPDATE SET revision = excluded.revision, at = excluded.at]],
		{ id, revision, clock.choice_ms() })
end

-- id no longer needs the owner: the next time it does, it alerts again.
function M.forget(id: string)
	if not load() or raised[id] == nil then
		return
	end
	raised[id] = nil
	facts.exec("DELETE FROM alert_raised WHERE alert_id = ?", { id })
end

return M
