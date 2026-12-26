-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Holds: what keeps a card asleep besides a time of its own, as the service
-- gives it (hold.sql, docs/design/holds.md). The rows are the service's
-- answer and carry their own words; this is the pad's whole rule for them.
-- To tell whether a card is asleep it reads no kind of condition: a card is
-- asleep while it has a hold whose deadline is none (0) or still ahead. The
-- one kind it knows is needs_presence, for how a card comes back (M.arrivals,
-- M.quiet). M.present is what brings the cards for where they are forward.

local M = {}

-- The holds in force at wall (ms), by topic id. Each has reason (what it
-- waits for, in words), ends (its deadline in ms, or 0) and waits_for (the
-- other card it waits for, or ""). A replica from before the table has none.
function M.holds(wall: number): { [string]: { any } }
	local out: { [string]: { any } } = {}
	if not host.chat_query then return out end
	local ok, rows = pcall(host.chat_query,
		"SELECT topic, reason, until AS ends, waits_for FROM hold WHERE until = 0 OR until > ? ORDER BY since, pk", { wall })
	if not ok or type(rows) ~= "table" then return out end
	for _, row in rows do
		if type(row) == "table" and type(row.topic) == "string" then
			row.ends = if type(row.ends) == "number" then row.ends else 0
			out[row.topic] = out[row.topic] or {}
			table.insert(out[row.topic], row)
		end
	end
	return out
end

-- Why each card that was held is back, by topic id: the words of every hold
-- of its that ended because what it waited for happened ("you're at the
-- Mac"), in the order they ended.
function M.back(): { [string]: { string } }
	local out: { [string]: { string } } = {}
	if not host.chat_query then return out end
	local ok, rows = pcall(host.chat_query, "SELECT topic, back FROM hold_lifted WHERE back <> '' ORDER BY at, pk", {})
	if not ok or type(rows) ~= "table" then return out end
	for _, row in rows do
		if type(row) == "table" and type(row.topic) == "string" and type(row.back) == "string" then
			out[row.topic] = out[row.topic] or {}
			table.insert(out[row.topic], row.back)
		end
	end
	return out
end

-- The cards that are back because the owner is now where they need them, by
-- topic id: when each came back (ms).
function M.arrivals(): { [string]: number }
	local out: { [string]: number } = {}
	if not host.chat_query then return out end
	local ok, rows = pcall(host.chat_query, "SELECT topic, at FROM hold_lifted WHERE kind = 'needs_presence'", {})
	if not ok or type(rows) ~= "table" then return out end
	for _, row in rows do
		if type(row) == "table" and type(row.topic) == "string" and type(row.at) == "number" then
			out[row.topic] = row.at
		end
	end
	return out
end

-- The contexts the owner is in now, by name ("mac", "car"), from the
-- resolved presence rows. Unknown is not present.
function M.present(wall: number): ({ [string]: number }, number?)
	local out: { [string]: number } = {}
	if not host.chat_query then return out end
	local ok, rows = pcall(host.chat_query, "SELECT context, expires FROM presence WHERE state = 'present' AND expires > ?", { wall })
	if not ok or type(rows) ~= "table" then return out end
	local earliest: number? = nil
	for _, row in rows do
		if type(row) == "table" and type(row.context) == "string" and type(row.expires) == "number" then
			out[row.context] = row.expires
			earliest = math.min(earliest or row.expires, row.expires)
		end
	end
	return out, earliest
end

-- Whether the owner is away from context only as far as a quiet spell says:
-- nothing was heard from them, and they may never have gone. Nil when no
-- source says they are away.
function M.quiet(context: string): boolean?
	if not host.chat_query then return nil end
	local ok, rows = pcall(host.chat_query, "SELECT signal FROM presence_fact WHERE context = ? AND state = 'away'", { context })
	if not ok or type(rows) ~= "table" or #rows == 0 then return nil end
	for _, row in rows do
		if type(row) ~= "table" or row.signal ~= "idle" then return false end
	end
	return true
end

return M
