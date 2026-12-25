--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- What is active out of the ordinary: the one icon beside the heading, and
-- the small sheet it opens (the owner, 2026-12-21: "a little icon, maybe
-- next to the Jevons heading ... a generic icon for any active state that is
-- different to the normal resting state").
--
-- One list. A feature that runs something the owner may want to know of or
-- stop adds a source (jevons.luau does the wiring): a function that answers
-- what it has running now, read from its own rows. Nothing is kept here but
-- whether the sheet is open.
--
-- What does not belong: anything the owner must answer or put right (asks,
-- errors, passwords have their own cards), and anything a control on screen
-- already shows (the microphone, the speaker).
--
-- The icon has two looks, of different shapes: a pulse while all is well,
-- and a warning triangle once anything listed has failed or stalled. Its
-- place is always kept, so it moves nothing as it comes and goes. The whole
-- heading takes the tap, so the icon can be small and the target is not.

local S = require("state")
local clock = require("clock")
local icons = require("icons")
local overlay = require("overlay")
local theme = require("theme")

local M = {}

export type Item = {
	-- Its own name within its source.
	key: string,
	-- What it is, in plain words, and how it stands (time left, what failed).
	text: string,
	detail: string?,
	-- It failed or stalled: the icon changes and it is listed first.
	attention: boolean?,
	stop: (() -> ())?,
	stop_title: string?,
}

local OPEN = "active.open"
local CLOSE = "active.close"
local DISMISS = "active.dismiss"
local PANEL = "activePanel"
local STOP = "active.stop."
local TOUCH = 48
local STOP_WIDTH = 96
local ICON = 22
local CARD_WIDTH = 420
local MARGIN = 12
local PADDING = 16
-- From one thing's Stop to the next thing's words.
local BETWEEN = 24
-- More than this many are listed in a scroll as tall as the room there is.
local FIT = 2
-- How often the time left is said afresh while the sheet is open.
local REDRAW = 30
local SCRIM = "#00000059"
local ATTENTION = "#C2410C"
-- The same, on an iPad's dark bar.
local ATTENTION_ON_DARK = "#FB923C"
local ACCENT_ON_DARK = "#7AA2FF"

type Source = { name: string, list: () -> { Item } }
local sources: { Source } = {}
local items: { Item } = {}
local open = false

-- Adds a source by name (again, by the same name, replaces it). The name is
-- said to the owner if the source cannot be read.
function M.source(name: string, list: () -> { Item })
	for _, s in sources do
		if s.name == name then
			s.list = list
			return
		end
	end
	table.insert(sources, { name = name, list = list })
end

-- Reads every source: once a view, and before a Stop is acted on.
function M.refresh()
	local calm: { Item } = {}
	local found: { Item } = {}
	for _, s in sources do
		local ok, list = pcall(s.list)
		if not ok then
			if host and host.log then
				host.log("active: " .. s.name .. ": " .. tostring(list))
			end
			-- Said, not hidden: something may be running unseen.
			list = { { key = "unread", text = "Could not check " .. s.name, attention = true } }
		end
		for _, item in list :: any do
			local named = table.clone(item)
			named.key = s.name .. "." .. item.key
			table.insert(if item.attention then found else calm, named)
		end
	end
	for _, item in calm do
		table.insert(found, item)
	end
	items = found
	if #items == 0 then
		open = false
	end
	clock.due("active.sheet", if open then clock.uptime() + REDRAW else nil)
end

function M.problem(): string?
	for _, item in items do
		if item.attention then return item.text end
	end
	return nil
end

function M.is_open(): boolean
	return open
end

function M.close()
	open = false
	clock.due("active.sheet", nil)
end

-- The heading and the icon's place beside it, for the bar.
-- sync: the quiet line under the title while the pad is out of step with
-- the Mac ("Sync delayed", "Sync paused · 1 in Outbox"; chat.sync_line), or
-- nil: a healthy heading is plain. It sits in the heading's own height.
function M.heading(title: string, sync: string?): any
	local on = #items > 0
	local attention = on and items[1].attention == true
	local dark = S.platform ~= "android" and S.appearance == "dark"
	local said = title
	if on then
		local words: { string } = {}
		for _, item in items do
			table.insert(words, item.text)
		end
		said = title .. ". " .. (if attention then "Needs a look: " else "Active: ") .. table.concat(words, ", ")
	end
	local name: any = { type = "text", text = title, font = { size = 20, weight = "medium" }, color = if dark then "primary" else theme.chrome.ink, lines = 1 }
	if sync then
		said = said .. ". " .. sync
		name = { type = "vstack", align = "leading", spacing = 0, children = {
			name,
			{ type = "text", id = "active.sync", text = sync, font = { size = 12, weight = "medium" }, color = if dark then ATTENTION_ON_DARK else ATTENTION, lines = 1 },
		} }
	end
	return {
		type = "hstack",
		id = OPEN,
		on_tap = if on then true else nil,
		label = said,
		min_height = TOUCH,
		align = "center",
		children = { name },
	}
end

-- The mark that something is running out of the ordinary, or nil. It is the
-- last thing in the bar's leading group, after the buttons that sit beside
-- the heading, so its coming and going moves none of them.
function M.signal(): any?
	if #items == 0 then
		return nil
	end
	local attention = items[1].attention == true
	local dark = S.platform ~= "android" and S.appearance == "dark"
	local colour = if attention then (if dark then ATTENTION_ON_DARK else ATTENTION) else (if dark then ACCENT_ON_DARK else theme.chrome.accent)
	return {
		type = "hstack",
		id = OPEN .. ".signal",
		on_tap = true,
		label = if attention then "Needs a look" else "Active now",
		min_height = TOUCH,
		min_width = TOUCH,
		align = "center",
		children = { icons.drawing(if attention then "warning" else "active", ICON, colour) },
	}
end

local function row(item: Item): any
	local children: { any } = {
		{ type = "text", text = item.text, font = "headline", color = theme.chrome.ink, max_width = "infinity", frame_align = "leading", align = "leading" },
	}
	if item.detail then
		table.insert(children, { type = "text", text = item.detail, font = "callout", color = if item.attention then ATTENTION else theme.chrome.muted, max_width = "infinity", frame_align = "leading", align = "leading" })
	end
	-- At the start of its row, away from the sheet's X at the end of the top.
	if item.stop then
		local title = item.stop_title or "Stop"
		local button: any = { type = "button", id = STOP .. item.key, title = title, style = "bordered", min_width = STOP_WIDTH, min_height = TOUCH }
		if S.platform ~= "android" then
			-- iOS's own bordered fill follows the device into the dark, and the
			-- sheet does not: the word could hardly be read. Drawn here instead.
			button = {
				type = "button", id = STOP .. item.key, title = title, style = "plain",
				content = { type = "text", text = title, font = "headline", color = theme.chrome.accent, align = "center", min_width = STOP_WIDTH, min_height = TOUCH, background = theme.chrome.selected, corner = 12 },
			}
		end
		table.insert(children, {
			type = "hstack",
			max_width = "infinity",
			frame_align = "leading",
			padding = { 6, 0, 0, 0 },
			children = { button },
		})
	end
	return { type = "vstack", spacing = 4, align = "leading", max_width = "infinity", children = children }
end

-- The sheet, small, under the heading and over the chat. `across` is how
-- wide the screen is, when that is known.
function M.overlay(across: number?): any?
	if not open or #items == 0 then
		return nil
	end
	local rows: { any } = {}
	for _, item in items do
		table.insert(rows, row(item))
	end
	local scrolls = #rows > FIT
	if scrolls then
		table.insert(rows, { type = "vstack", height = math.max(0, PADDING - BETWEEN), children = {} })
	end
	local list: any = { type = if scrolls then "scroll" else "vstack", id = "active.list", spacing = BETWEEN, max_width = "infinity", max_height = if scrolls then "infinity" else nil, children = rows }
	local room = if across and across > 0 then across - 2 * MARGIN else CARD_WIDTH
	-- The scrim is behind the panel and not around it: a container's label is
	-- read out for everything in it on iOS, and every Stop was called Close.
	return {
		type = "zstack",
		align = "topLeading",
		max_width = "infinity",
		max_height = "infinity",
		children = {
			{ type = "vstack", id = DISMISS, on_tap = true, label = "Close", background = SCRIM, max_width = "infinity", max_height = "infinity", children = {} },
			{
				type = "vstack",
				padding = MARGIN,
				max_width = "infinity",
				max_height = "infinity",
				frame_align = "topLeading",
				align = "leading",
				children = {
					{
						type = "vstack",
						id = PANEL,
						-- (A tap between the rows is not one on the scrim.)
						on_tap = true,
						spacing = 4,
						align = "leading",
						width = math.min(CARD_WIDTH, room),
						max_height = if scrolls then "infinity" else nil,
						background = theme.chrome.surface,
						border = theme.panel_edge(S.appearance),
						corner = 16,
						padding = { 8, PADDING, if scrolls then 0 else PADDING, PADDING },
						children = {
							{
								type = "hstack",
								max_width = "infinity",
								children = {
									{ type = "text", text = "Active now", font = "subheadline", color = theme.chrome.muted, max_width = "infinity", frame_align = "leading", align = "leading" },
									{ type = "button", id = CLOSE, icon = "close", label = "Close", min_width = TOUCH, min_height = TOUCH },
								},
							},
							list,
						},
					},
				},
			},
		},
	}
end

-- What else in the bar opens something over the chat: this gives way to it.
local ELSEWHERE = { ["usage.open"] = true, ["machine.open"] = true, ["jevons.settings"] = true }

function M.action(id: string): boolean
	if id == OPEN or id == OPEN .. ".signal" then
		-- (At rest the heading is only the heading.)
		if #items > 0 then
			open = not open
		end
	elseif id == PANEL then
		return true
	elseif id == CLOSE or id == DISMISS then
		M.close()
	elseif string.sub(id, 1, #STOP) == STOP then
		-- Read again: what was shown may have ended, and another thing begun.
		local key = string.sub(id, #STOP + 1)
		M.refresh()
		for _, item in items do
			if item.key == key and item.stop then
				item.stop()
				break
			end
		end
		M.refresh()
	else
		if ELSEWHERE[id] then
			M.close()
		end
		return false
	end
	host.invalidate()
	return true
end

overlay.layer({
	id = "active.sheet",
	surface = "chat",
	rank = overlay.MODAL,
	open = M.is_open,
	close = M.close,
})

return M
