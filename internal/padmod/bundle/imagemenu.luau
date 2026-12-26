--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- The menu a held picture opens: save it to the device's photos, copy it, or
-- attach it to the message being written (the owner, 2026-12-26).
-- docs/design/image-menu.md. Which pictures have it is imagerole.luau's one
-- rule; how a link's menu works is linkmenu.luau's.
--
-- What is saved, copied or attached is the picture itself, not the tile it
-- is drawn as. Where it comes from, in the order asked:
--   `source`(id)  a picture the chat holds or the service keeps
--                  (chat.luau lends both), at its full size;
--   `figure`(id)  a chart whose module says what a picture of it holds
--                  (its title and its legend, which on the screen are rows
--                  of their own);
--   the drawing    anything else: its own ops.
-- A chart is made a PNG by the host from its display list
-- (host.draw_image), so it is sharp at any size and holds nothing of the
-- screen around it.
--
-- The menu that is up is local state, held in memory: it is a finger's hold,
-- and an app restart ends it (docs/sqlpipe-model.md, "Two kinds of state").
-- What Attach does is the draft's row, by the composer's own way in.

local S = require("state")
local theme = require("theme")
local clock = require("clock")
local overlay = require("overlay")

-- Where a picture comes from. load hands it over as media ({data, mime, ...})
-- or says why not; attach, when there is one, puts it on the message without
-- its bytes (the service has it already); attached is true for one that is on
-- the message now.
export type Source = {
	load: (done: (media: any?, why: string?) -> ()) -> (),
	attach: (() -> ())?,
	attached: boolean?,
}

-- What the rest of the app lends the menu (chat.luau, jevons.luau): the picture
-- an id stands for (nil: none of the chat's); what a picture of a chart holds
-- besides the chart (its title, and drawings one under another); whether there
-- is a message to attach to; putting a picture on it; which conversation that
-- message is for; putting away what lies
-- over it; and putting away a sheet that lies over the chat.
local source_of: ((id: string) -> Source?)? = nil
local figure_of: ((id: string) -> (string?, { any }?))? = nil
local can_attach: (() -> boolean)? = nil
local attach_media: ((media: any, to: string?) -> ())? = nil
local where: (() -> string?)? = nil
local show_message: (() -> ())? = nil
local leave_sheet: (() -> ())? = nil

local function lend(what: any)
	source_of = what.source or source_of
	figure_of = what.figure or figure_of
	can_attach = what.ready or can_attach
	attach_media = what.attach or attach_media
	where = what.where or where
	show_message = what.show or show_message
	leave_sheet = what.leave or leave_sheet
end

local SCRIM = "#0B1B3359"
local SCRIM_PADDING = 24
local CARD_WIDTH = 320
local TOUCH_MIN = 48
-- A picture still on its way after this long says so.
local CUE_SECONDS = 1
local GETTING = "Getting the image…"
-- A picture that has not come by then will not (the hosts' own fetch gives
-- up sooner): the owner is told, and may hold it again.
local GIVE_UP_SECONDS = 40
-- A chart's picture: pixels to a point, the room round it, and its words.
local SCALE = 3
local MARGIN = 16
local TITLE_LINE, NOTE_LINE = 26, 18

local HOLD = ".long_press"
local DISMISS = "imagemenu.dismiss"
local CLOSE = "imagemenu.close"
local ITEM = "imagemenu.item."

local shown: Source? = nil
-- The conversation the menu was opened in, whose message Attach means.
local bound: string? = nil
-- The last view, to find a held drawing in.
local tree: any = nil

-- Keeps the view as it went to the host.
local function keep(node: any)
	tree = node
end

local function find(node: any, id: string): any?
	if type(node) ~= "table" then
		return nil
	end
	if node.id == id and node.type == "drawing" then
		return node
	end
	for key, child in node do
		if type(child) == "table" and key ~= "ops" then
			local found = find(child, id)
			if found then
				return found
			end
		end
	end
	return nil
end

local function text_op(text: string, y: number, w: number, h: number, size: number, color: string, weight: string?): any
	return { op = "text", text = text, x = 0, y = y, w = w, h = h, size = size, font = theme.text_font, color = color, weight = weight, align = "left", valign = "center" }
end

-- Drawings one under another as one, under a title.
local function stack(title: string, parts: { any }): any
	local width = 0
	for _, part in parts do
		width = math.max(width, part.width)
	end
	local ops: { any } = { text_op(title, 0, width, TITLE_LINE, 17, theme.chrome.ink, "semibold") }
	local y = TITLE_LINE + 6
	for _, part in parts do
		table.insert(ops, { op = "group", translate = { x = 0, y = y }, ops = part.ops })
		y += part.height + 8
	end
	return { width = width, height = y - 8, ops = ops }
end

-- A picture of a drawing, on the panels' own ground with room round it, and
-- when it was made under it: a chart says "2 h ago" and "last week".
local function draw(node: any, done: (any?, string?) -> ())
	if not S.can("draw_image") then
		done(nil, "update")
		return
	end
	local w, height = node.width, node.height
	host.draw_image({
		width = w + 2 * MARGIN,
		height = height + NOTE_LINE + 2 * MARGIN,
		scale = SCALE,
		background = theme.chrome.surface,
		filename = "jevons-graph.png",
		ops = {
			{ op = "group", translate = { x = MARGIN, y = MARGIN }, ops = node.ops },
			{ op = "group", translate = { x = MARGIN, y = MARGIN + height }, ops = {
				text_op(os.date("%d %b %Y, %H:%M", math.floor(clock.wall())) :: string, 4, w, NOTE_LINE - 4, 10, theme.chrome.muted),
			} },
		},
	}, function(res: any)
		if type(res) == "table" and type(res.image) == "table" then
			done(res.image)
		else
			done(nil, if type(res) == "table" and res.error then tostring(res.error) else "it could not be drawn")
		end
	end)
end

-- A picture held as base64 as media: its type is what its first bytes say.
local function media_of(data: string, name: string?): any
	local first = string.sub(data, 1, 4)
	local mime = if first == "/9j/" then "image/jpeg"
		elseif first == "R0lG" then "image/gif"
		elseif first == "UklG" then "image/webp"
		else "image/png"
	return { data = data, mime = mime, filename = (name or "jevons-image") .. "." .. (if mime == "image/jpeg" then "jpg" else string.sub(mime, 7)) }
end

-- Puts the menu up for a picture. to: the conversation it belongs to, when
-- that is not the one shown (a picture left open across a change of
-- conversation): the menu's Attach is for that conversation alone.
local function open(source: Source, to: string?)
	shown, bound = source, if to ~= nil then to elseif where then where() else nil
	host.invalidate()
end

local function is_open(): boolean
	return shown ~= nil
end

local function close()
	shown = nil
	host.invalidate()
end

-- Why a picture was not saved, copied or attached, in words.
local function reason(what: string, why: string): string
	if why == "denied" then
		return what .. ": " .. S.app_name .. " isn’t allowed to add to your photos. Allow it in Settings."
	elseif why == "update" then
		return what .. ": this needs a newer version of the app."
	elseif why == "too_large" then
		return what .. ": the image is too large."
	elseif why == "unavailable" then
		return what .. ": this device can’t do that."
	end
	return what .. ": " .. why
end

local function failed(what: string, why: string?)
	S.show_toast(reason(what, why or "something went wrong"), true, 6)
end

-- Gets the picture, says so when that takes a while, and gives it to take.
local function get(source: Source, what: string, take: (media: any) -> ())
	local over = false
	-- (The cue goes with what it was about: nothing says "getting" once got.)
	local function settled()
		over = true
		if S.toast and S.toast.text == GETTING then
			S.toast = nil
		end
	end
	host.after(CUE_SECONDS, function()
		if not over then
			S.show_toast(GETTING, false, GIVE_UP_SECONDS)
		end
	end)
	host.after(GIVE_UP_SECONDS, function()
		if not over then
			settled()
			failed(what, "the image didn’t arrive. Try again.")
		end
	end)
	source.load(function(media: any?, why: string?)
		if over then
			return
		end
		settled()
		if media == nil then
			failed(what, why)
		else
			take(media)
		end
	end)
end

local function save(source: Source)
	if not S.can("save_image") then
		failed("Not saved", "update")
		return
	end
	get(source, "Not saved", function(media: any)
		host.save_image(media, function(res: any)
			if type(res) == "table" and res.saved == true then
				S.show_toast("Saved to your photos")
			else
				failed("Not saved", if type(res) == "table" then res.error else nil)
			end
		end)
	end)
end

local function copy(source: Source)
	if not S.can("clipboard_write") then
		failed("Not copied", "unavailable")
		return
	end
	get(source, "Not copied", function(media: any)
		host.set_clipboard({ image = media }, function(res: any)
			if type(res) == "table" and res.ok == true then
				S.show_toast("Image copied")
			else
				failed("Not copied", if type(res) == "table" then res.error else nil)
			end
		end)
	end)
end

-- The message comes into view with the picture on it (or its own words for
-- why not): what the owner does next is write.
-- It is the message of the conversation the menu was opened in: when another is
-- there by now, or by the time the picture is, nothing is put on that one.
local function attach(source: Source)
	local to = bound
	local function moved(): boolean
		if where and where() ~= to then
			failed("Not attached", "the conversation changed. Hold the image again to attach it to this one.")
			return true
		end
		return false
	end
	if moved() then
		return
	end
	if show_message then
		show_message()
	end
	if leave_sheet then
		leave_sheet()
	end
	if source.attach then
		source.attach()
		return
	end
	get(source, "Not attached", function(media: any)
		if attach_media and not moved() then
			attach_media(media, to)
		end
	end)
end

-- What the menu offers for a picture.
local function items(source: Source): { { key: string, title: string, run: (Source) -> () } }
	local list = {
		{ key = "save", title = "Save to photos", run = save },
		{ key = "copy", title = "Copy", run = copy },
	}
	if can_attach and can_attach() and source.attached ~= true then
		table.insert(list, { key = "attach", title = "Attach to message", run = attach })
	end
	return list
end

-- The menu over a sheet, on a scrim a tap on which puts it away; nil while
-- there is none.
local function menu_node(): any?
	local source = shown
	if source == nil then
		return nil
	end
	local buttons: { any } = {}
	for _, item in items(source) do
		table.insert(buttons, {
			type = "button",
			id = ITEM .. item.key,
			label = item.title,
			style = "bordered",
			min_height = TOUCH_MIN,
			-- (A text node, which wraps at a large text size where a title
			-- would be cut.)
			content = { type = "text", text = item.title, align = "center", padding = { 8, 16 } },
		})
	end
	local card = {
		type = "vstack",
		id = "imageMenu",
		spacing = 10,
		align = "leading",
		background = theme.chrome.surface,
		border = theme.panel_edge(S.appearance),
		corner = 16,
		shadow = 14,
		padding = 16,
		max_width = CARD_WIDTH,
		children = {
			{
				type = "hstack",
				spacing = 8,
				max_width = "infinity",
				children = {
					{ type = "text", text = "Image", font = "headline", color = theme.chrome.ink, max_width = "infinity", frame_align = "leading" },
					{ type = "button", id = CLOSE, icon = "close", label = "Close", min_width = TOUCH_MIN, min_height = TOUCH_MIN },
				},
			},
			-- Well apart: they do different things.
			{ type = "vstack", spacing = 20, align = "leading", children = buttons },
		},
	}
	return overlay.scrimmed(DISMISS, "Close image menu", SCRIM, SCRIM_PADDING, card)
end

-- Lays the menu over a sheet's node, whichever sheet is in front. surface is
-- the sheet's id, whose back puts it away first.
local on_surface: string? = nil
local function over(node: any, surface: string?): any
	local menu = menu_node()
	if not menu or type(node) ~= "table" then
		return node
	end
	if on_surface ~= surface then
		on_surface = surface
		overlay.layer({ id = "imagemenu", surface = surface, rank = overlay.MODAL, open = is_open, close = close })
	end
	local function laid(under: any): any
		return { type = "zstack", max_width = "infinity", max_height = "infinity", children = { under, menu } }
	end
	if node.type ~= "navigation" then
		return laid(node)
	end
	local kids = node.children
	local last = kids[#kids]
	if type(last) == "table" and last.type == "zstack" and last.id == nil and last.max_height == "infinity" then
		-- (A panel lies over the chat already: beside it, so it stays as it
		-- was, scrolled where it was.)
		table.insert(last.children, menu)
	else
		kids[#kids] = laid(last)
	end
	return node
end

-- A widget fired; true when it was the menu's, or a held picture's.
local function action(id: string): boolean
	if id == DISMISS or id == CLOSE then
		close()
		return true
	end
	if id == "imageMenu" then -- a tap on the card itself
		return true
	end
	if string.sub(id, 1, #ITEM) == ITEM then
		local source = shown
		if source then
			close()
			local key = string.sub(id, #ITEM + 1)
			for _, item in items(source) do
				if item.key == key then
					item.run(source)
				end
			end
		end
		return true
	end
	if string.sub(id, -#HOLD) ~= HOLD then
		return false
	end
	local held = string.sub(id, 1, #id - #HOLD)
	local source = if source_of then source_of(held) else nil
	if not source then
		local node = find(tree, held)
		if not node or node.role ~= "content" then
			return false
		end
		source = { load = function(done: (any?, string?) -> ())
			local title, parts = nil, nil
			if figure_of then
				title, parts = figure_of(held)
			end
			draw(if title and parts then stack(title, parts) else node, done)
		end }
	end
	open(source :: Source)
	return true
end

return { lend = lend, keep = keep, open = open, is_open = is_open, close = close, media = media_of, over = over, action = action }
