--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- The one temporary highlight of the pad: what has just been brought to the
-- owner's eye is tinted for a few seconds. The owner, 2026-12-25: "The brief
-- highlight should highlight the entire section. The heading is good as is.
-- The body highlight should get half the tint that the heading gets." and
-- "This should apply wherever the temporary highlight is used, not just the
-- latest example."
--
-- So a heading is tinted as it always was, and what it heads at half that
-- strength, and both go together. A single row (a topic's) has no body. The
-- tints, the time and the form sections' mark are this module's alone, so a
-- new use cannot leave the body out: internal/webpad/luau/highlight_test.mjs
-- fails on a tint or a timed mark made anywhere else.
--
-- A place (a scroll, a page) has at most one thing marked: M.show marks it,
-- and the module that draws the place passes what it built through M.node,
-- M.section, M.drawing or M.form, which do nothing unless it is marked.

local clock = require("clock")

local M = {}

-- How long a mark stays.
M.SHOWN = 4

-- A heading's or a row's tint on the light surfaces, and on a dark one (the
-- topic strip). "#RRGGBBAA".
local TINT = "#2563EB26"
local ON_DARK = "#FFFFFF33"
-- A form's section is headed by a plain string the host draws, which takes no
-- tint: its heading is marked with this, and its rows tinted.
local FORM_MARK = "👉 "

type Mark = { id: string, at: number }
local marks: { [string]: Mark } = {}

local function half(tint: string): string
	local alpha = tonumber(string.sub(tint, 8, 9), 16) or 255
	return string.sub(tint, 1, 7) .. string.format("%02X", math.floor(alpha / 2 + 0.5))
end

function M.show(place: string, id: string)
	local mine = { id = id, at = clock.uptime() }
	marks[place] = mine
	if host.after then
		host.after(M.SHOWN + 0.1, function()
			if marks[place] == mine then
				marks[place] = nil
				if host.invalidate then
					host.invalidate()
				end
			end
		end)
	end
end

function M.clear(place: string)
	marks[place] = nil
end

-- What is marked in a place now, by its id.
function M.current(place: string): string?
	local mark = marks[place]
	return if mark and clock.uptime() - mark.at < M.SHOWN then mark.id else nil
end

-- A heading or a row, tinted if it is what is marked (its id, which is how it
-- was named to M.show). padding: what it takes while it is tinted.
function M.node(node: any, place: string, opts: { dark: boolean?, padding: any }?): any
	if M.current(place) == node.id and node.id ~= nil then
		node.background = if opts and opts.dark then ON_DARK else TINT
		node.corner = 8
		if opts and opts.padding then
			node.padding = opts.padding
		end
	end
	return node
end

-- What a marked heading heads: the rows after it, up to the first that `ends`
-- the section (else the last), become one block at half the tint. The heading
-- stays a row of the scroll, which is what a host can scroll to. spacing: the
-- scroll's own. under: where the heading is not a row by itself (a button in
-- a row), the id marked and the row the body follows.
function M.section(rows: { any }, place: string, spacing: number, ends: (any) -> boolean, under: { id: string, row: string, dark: boolean? }?)
	local marked = M.current(place)
	if not marked or (under and marked ~= under.id) then
		return
	end
	local after = if under then under.row else marked
	local first: number? = nil
	for i, row in rows do
		if row.id == after then
			first = i + 1
			break
		end
	end
	if not first then
		return
	end
	local body: { any } = {}
	while rows[first] and not ends(rows[first]) do
		table.insert(body, table.remove(rows, first))
	end
	if #body == 0 then
		return
	end
	table.insert(rows, first, {
		type = "vstack",
		id = after .. ".section",
		spacing = spacing,
		align = "leading",
		max_width = "infinity",
		background = half(if under and under.dark then ON_DARK else TINT),
		corner = 8,
		padding = { 4, 8, 4, 8 },
		children = body,
	})
end

-- A section drawn as one picture: the tint under its heading (the first head
-- points) and half of it under the rest, to `height`.
function M.drawing(ops: { any }, place: string, id: string, width: number, head: number, height: number)
	if M.current(place) ~= id then
		return
	end
	table.insert(ops, 1, { op = "rect", x = 0, y = 0, w = width, h = head, r = 6, fill = TINT })
	table.insert(ops, 2, { op = "rect", x = 0, y = head, w = width, h = math.max(0, height - head), r = 6, fill = half(TINT) })
end

-- A form's section (the hosts draw these): its heading marked and its card
-- (card_tint) at half the tint. key: how the section was named to M.show.
function M.form(section: any, place: string, key: string?): any
	if not key or M.current(place) ~= key then
		return section
	end
	local out = table.clone(section)
	out.header = FORM_MARK .. out.header
	out.card_tint = half(TINT)
	return out
end

return M
