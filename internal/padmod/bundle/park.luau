--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Parked drafts (the owner, 2026-12-23: "I often want to park a half
-- completed message to focus momentarily on something else"). A fast swipe
-- right across the message box sets what is written aside, to be brought
-- back; a fast swipe left clears it, after a confirmation (chat.luau).
--
-- A parked draft is a fact, not a message in flight: one row keyed by its own
-- id (parked_draft, facts.luau), the same on every device once the service
-- has taken it up (parkeddrafts.go). Bringing it back, or clearing it, is a
-- later `updated` on the same row, so a restore on one device and a restore
-- on the other can never bring it back twice. This device's rows and the
-- service's copy are read together, the later `updated` of each id standing,
-- so what was parked is on the screen at once, before any sync.
--
-- The words only: the images staged in the box belong to the conversation's
-- stage (turn.luau, shared_handles) and stay on the box.

local clock = require("clock")
local decide = require("decide")
local facts = require("facts")

local M = {}

-- A parked draft that was brought back or cleared is kept this long as the
-- fact that it is gone, so that a device that has not heard of it yet does
-- not bring it back; the service forgets it then too (parkeddrafts.go).
local GONE_KEPT_MS = 7 * 24 * 60 * 60 * 1000

-- How many characters of the words a row keeps (its text node trims further).
local PREVIEW = 140

-- How many rows the menu shows at once; the list scrolls for the rest.
local MOST_SHOWN = 3

-- A read of the rows is kept for this long, in seconds: the sheet is built on
-- every keystroke and the rows change rarely.
local FRESH = 0.5

export type Parked = {
	id: string,
	thread: string,
	text: string,
	about: string,
	about_name: string,
	parked_at: number,
	updated: number,
}

local cache: { thread: string, at: number, list: { Parked } }? = nil
local pruned = false

local function text_of(v: any): string
	return if type(v) == "string" then v else ""
end

local function chat_rows(sql: string, args: { any }): any
	local h: any = host
	if not h.chat_query then
		return nil
	end
	local ok, rows = pcall(h.chat_query, sql, args)
	if ok then
		return rows
	end
	return nil
end

local COLUMNS = "id, thread_id, text, about, about_name, parked_at, gone, updated"

-- Every parked draft of a conversation that has not been brought back or
-- cleared, the newest parked first. The latest `updated` of an id stands,
-- whichever side it came from.
function M.list(thread: string): { Parked }
	if thread == "" then
		return {}
	end
	local now = clock.uptime()
	if cache and cache.thread == thread and now - cache.at < FRESH then
		return cache.list
	end
	local latest: { [string]: any } = {}
	local function take(rows: any)
		if type(rows) ~= "table" then
			return
		end
		for _, r in rows do
			if type(r) == "table" and type(r.id) == "string" and r.id ~= "" then
				local have = latest[r.id]
				if have == nil or (tonumber(r.updated) or 0) > (tonumber(have.updated) or 0) then
					latest[r.id] = r
				end
			end
		end
	end
	take(facts.query("SELECT " .. COLUMNS .. " FROM parked_draft WHERE thread_id = ?", { thread }))
	take(chat_rows("SELECT " .. COLUMNS .. " FROM parked_draft_shared WHERE thread_id = ?", { thread }))
	local list: { Parked } = {}
	for id, r in latest do
		if (tonumber(r.gone) or 0) == 0 and text_of(r.text) ~= "" then
			table.insert(list, {
				id = id, thread = thread, text = text_of(r.text), about = text_of(r.about), about_name = text_of(r.about_name),
				parked_at = tonumber(r.parked_at) or 0, updated = tonumber(r.updated) or 0,
			})
		end
	end
	table.sort(list, function(a: Parked, b: Parked): boolean
		if a.parked_at ~= b.parked_at then
			return a.parked_at > b.parked_at
		end
		return a.id > b.id
	end)
	cache = { thread = thread, at = now, list = list }
	return list
end

function M.find(thread: string, id: string): Parked?
	for _, p in M.list(thread) do
		if p.id == id then
			return p
		end
	end
	return nil
end

-- Writes a row as it now stands. The later `updated` of a row stands, so
-- this never undoes a later change from another device. Whether it is kept.
local function write(p: { id: string, thread: string, text: string, about: string, about_name: string, parked_at: number }, gone: boolean): boolean
	local updated = math.max(clock.choice_ms(), 1)
	local ok, problem = facts.exec([[INSERT INTO parked_draft (id, thread_id, text, about, about_name, parked_at, gone, updated)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET gone = excluded.gone, updated = excluded.updated
		WHERE excluded.updated > parked_draft.updated]],
		{ p.id, p.thread, p.text, p.about, p.about_name, p.parked_at, if gone then 1 else 0, updated })
	if not ok then
		if facts.ready() then
			host.event("client.error", "could not keep a parked draft: " .. tostring(problem), {})
		end
		return false
	end
	cache = nil
	return true
end

-- Sets the words aside as a new parked draft. about and about_name are the
-- card selected ('' when none). The row, or nil when it could not be kept
-- (the words stay in the box then).
function M.put(thread: string, text: string, about: string, about_name: string): Parked?
	if thread == "" or text == "" then
		return nil
	end
	local at = clock.wall_ms()
	local p = {
		id = "p" .. tostring(at) .. "r" .. tostring(math.random(1, 2147483646)),
		thread = thread, text = text, about = about, about_name = about_name, parked_at = at,
	}
	if not write(p, false) then
		return nil
	end
	return { id = p.id, thread = thread, text = text, about = about, about_name = about_name, parked_at = at, updated = at }
end

-- A parked draft is gone: brought back to the box, or cleared. Whether the
-- fact is kept.
function M.release(p: Parked): boolean
	return write(p, true)
end

-- The tombstones that are past their time go from this device's table,
-- once a run. (The service forgets its copies the same way.)
function M.prune()
	if pruned or not facts.ready() then
		return
	end
	pruned = true
	facts.exec("DELETE FROM parked_draft WHERE gone = 1 AND updated < ?", { clock.wall_ms() - GONE_KEPT_MS })
end

-- What a row says of the words: their start, flattened to one run; the row's
-- text node trims what does not fit its lines.
function M.preview(text: string): string
	local flat = string.gsub(string.gsub(text, "%s+", " "), "^ ", "")
	if utf8.len(flat) == nil or (utf8.len(flat) :: number) <= PREVIEW then
		return flat
	end
	local cut = utf8.offset(flat, PREVIEW + 1) :: number
	return string.gsub(string.sub(flat, 1, cut - 1), " $", "") .. "…"
end

-- How many are parked in a conversation: the number on the plus button.
function M.count(thread: string): number
	return #M.list(thread)
end

local TOUCH = 48
local GAP = 8
-- Every row is this tall, whatever it holds, so that the menu's height is
-- known before it is drawn (chat.luau holds it in a place of fixed height).
local ROW = 60
-- The row that is asking whether to throw its draft away: the question, and
-- under it the two answers side by side (decide.luau).
local ASK_ROW = 84

-- The parked drafts in the attach button's menu, above the places to attach
-- from (owner, 2026-12-23: "clicking the plus should bring up the list of
-- parked items above the standard entries ... no permanent parked list on
-- the main UI"). Each row: the start of its words (and its card's badge when
-- it had one) as one button that brings it back, and, set well apart from
-- it, a cross that asks whether to throw it away. The open question's own
-- controls become stale when the question closes, even if it is asked again.
-- The node and the height it takes, or nil when nothing is parked.
function M.menu(thread: string, asking: any?): (any?, number)
	local list = M.list(thread)
	if #list == 0 then
		return nil, 0
	end
	local rows: { any } = {}
	local extra = 0
	for _, p in list do
		local row: { any }
		if asking and p.id == asking.id then
			extra = ASK_ROW - ROW
			table.insert(rows, {
				type = "vstack", spacing = 4, align = "leading", max_width = "infinity", min_height = ASK_ROW,
				children = {
					{ type = "text", text = "Throw this draft away?", font = { size = 16 }, align = "leading", max_width = "infinity", lines = 1 },
					decide.row({
						{ type = "button", id = "park.drop.no." .. asking.control_id, title = "Keep it", style = "bordered" },
						{ type = "button", id = "park.drop.yes." .. asking.control_id, title = "Throw away", style = "bordered", role = "destructive" },
					}),
				},
			})
			continue
		else
			local face: { any } = {}
			if p.about_name ~= "" then
				table.insert(face, { type = "text", text = p.about_name, font = "caption", color = "secondary", lines = 1, align = "leading", max_width = "infinity" })
			end
			table.insert(face, { type = "text", text = M.preview(p.text), font = { size = 16 }, lines = if p.about_name ~= "" then 1 else 2, align = "leading", max_width = "infinity" })
			row = {
				{
					type = "button", id = "park.restore." .. p.id, label = "Bring back the parked draft: " .. p.text, style = "bordered",
					max_width = "infinity", min_height = ROW,
					content = { type = "vstack", spacing = 2, align = "leading", max_width = "infinity", padding = { 6, 12 }, children = face },
				},
				{ type = "button", id = "park.ask." .. p.id, icon = "close", label = "Throw away the parked draft", style = "plain", icon_size = 16, min_width = TOUCH, min_height = TOUCH, tint = "secondary" },
			}
		end
		table.insert(rows, { type = "hstack", spacing = 24, align = "center", max_width = "infinity", min_height = ROW, children = row })
	end
	local shown = math.min(#list, MOST_SHOWN)
	local list_height = shown * ROW + (shown - 1) * GAP + extra
	local caption_height = 24
	return {
		type = "vstack", spacing = 0, padding = { 4, 16 }, max_width = "infinity",
		children = {
			{ type = "text", text = if #list == 1 then "Parked draft" else "Parked drafts", font = "caption", color = "secondary", lines = 1, align = "leading", max_width = "infinity", height = caption_height },
			{ type = "scroll", id = "park.list", height = list_height, spacing = GAP, hide_indicators = true, max_width = "infinity", children = rows },
		},
	}, caption_height + list_height + 8
end

return M
