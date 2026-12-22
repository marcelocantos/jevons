--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- The words Jevons has learned from the owner's corrections (🎯T1487), in
-- Settings, each with a button that takes it out. A word is learned by
-- the service, from a dictated word corrected in two messages, and is
-- told to the speech provider while it is on the list
-- (recognition_learning.go). Nothing here learns, and nothing says a
-- word was learned: the list is the only place it shows.
--
-- The list is the chat replica's learned_term rows, so it is the same on
-- every device. Taking a word out writes this device's own fact,
-- learned_term_removal, which names the row and never the word; the
-- service then takes it off every device. Until it has, the word is
-- hidden here by that fact, so the tap is answered at once.

local S = require("state")
local facts = require("facts")
local decide = require("decide")

local M = {}

local REMOVE = "learned.remove."
-- A removal the service has had three months to act on is no longer
-- needed: it keeps its own note of the removal that long.
local REMOVAL_KEPT_MS = 90 * 24 * 60 * 60 * 1000

-- The chat replica's rows. A missing table (an earlier service) or a host
-- without the replica is no rows: there is no list to show.
local function chat_rows(sql: string): { any }
	local h: any = host
	if not h.chat_query then
		return {}
	end
	local ok, rows = pcall(h.chat_query, sql, {})
	if ok and type(rows) == "table" then
		return rows
	end
	return {}
end

-- The learned words this device still shows: the most corrected first.
local function words(): { any }
	local removed: { [string]: boolean } = {}
	if facts.ready() then
		for _, r in facts.query("SELECT pk, learned_at FROM learned_term_removal", {}) or {} do
			removed[tostring(r.pk) .. "." .. tostring(r.learned_at)] = true
		end
	end
	local out: { any } = {}
	for _, r in chat_rows("SELECT pk, term, learned_at FROM learned_term ORDER BY uses DESC, last_at DESC, term") do
		local key = tostring(r.pk) .. "." .. tostring(r.learned_at)
		if type(r.term) == "string" and r.term ~= "" and not removed[key] then
			table.insert(out, { key = key, term = r.term })
		end
	end
	return out
end

-- The Settings section; nil while nothing has been learned.
function M.section(): any?
	local list = words()
	if #list == 0 then
		return nil
	end
	local rows: { any } = {}
	for _, w in list do
		table.insert(rows, {
			type = "hstack",
			id = "learned.word." .. w.key,
			spacing = decide.GAP,
			align = "center",
			max_width = "infinity",
			children = {
				{ type = "text", text = w.term, max_width = "infinity", align = "leading" },
				{ type = "button", id = REMOVE .. w.key, title = "Remove", label = "Remove " .. w.term, role = "destructive", style = "bordered", min_height = decide.MIN_HEIGHT },
			},
		})
	end
	return {
		type = "section",
		header = "Learned words",
		footer = "Words you corrected after dictating them, more than once. They are sent to the speech service so it hears them right. Remove one and it is no longer sent.",
		children = rows,
	}
end

-- A widget fired; true when it was this module's.
function M.action(id: string, _value: any): boolean
	if string.sub(id, 1, #REMOVE) ~= REMOVE then
		return false
	end
	local pk, learned_at = string.match(string.sub(id, #REMOVE + 1), "^(%d+)%.(%d+)$")
	if not pk then
		return true
	end
	local now = facts.now_ms()
	local ok = facts.ready() and facts.exec(
		[[INSERT INTO learned_term_removal (pk, learned_at, at) VALUES (?, ?, ?)
			ON CONFLICT(pk) DO UPDATE SET learned_at = excluded.learned_at, at = excluded.at]],
		{ tonumber(pk), tonumber(learned_at), now }
	)
	if ok then
		facts.exec("DELETE FROM learned_term_removal WHERE at < ?", { now - REMOVAL_KEPT_MS })
	else
		-- Nothing was written, so the word is still on the list and still sent.
		S.show_toast("Could not remove that word. Try again.", true)
	end
	return true
end

return M
