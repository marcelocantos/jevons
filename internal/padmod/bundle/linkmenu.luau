--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- The menu a held link opens, and what it does (the owner, 2026-12-24, from
-- the Fold: "anywhere a URL appears a long press could offer a context menu,
-- and for now the only item there would be 'open on server'").
-- docs/design/open-on-mac.md, "A web address".
--
-- It is the one menu for anything held that has an address: a web address,
-- and a place in the app (the owner, 2026-12-25: "Another item for the link
-- context menu is insert into the current message box. We should support the
-- same concept for long-pressing on topics"; docs/design/deep-links.md, "A
-- link held"). What it is up for is a list of addresses; a place's is the
-- link the hosts are handed for it (deeplink.url).
--
-- What holds an address says so: a link in text (app.on_link with hold), a
-- link button, a link node, a topic's chip or its card's heading (M.bind or
-- M.bind_place, then "<id>.long_press"), and the owner's own message with an
-- address in it (chat.luau).
--
-- The menu is a row (link_menu) and so is a choice (browse_request): the
-- service opens the address in the Mac's default browser and answers in
-- browse_open. Nothing is sent, asked again or acknowledged; this device
-- reads the answer when it arrives and says how it went, once.
--
-- Insert into message writes the link into the draft, which is a row
-- (thread_draft): chat.luau lends the way in (M.box), so this module knows
-- nothing of the composer.
--
-- To add an item, add it to ITEMS: {key, title, run(url), offered?(url)}. An
-- item with offered(url) is drawn under an address only while it says so
-- (web(url) tells a web address from a place).

local clock = require("clock")
-- Links to places in the app (deeplink.luau); a module set without it has none.
local has_places, deeplink = pcall(require, "deeplink")
if not has_places then
	deeplink = {
		is = function(_url: any): boolean return false end,
		url = function(address: string): string return address end,
		address_of = function(url: string): string return url end,
		written = function(_address: string): string? return nil end,
		resolve = function(_address: string, _by: string?): any? return nil end,
	}
end
local facts = require("facts")
local links = require("links")
local overlay = require("overlay")
local theme = require("theme")
local S = require("state")

local M = {}

-- The message box, lent by the module that draws it (chat.luau): whether
-- there is one to write in now, and words put in it where the caret is.
M.box = nil :: { ready: () -> boolean, insert: (text: string) -> boolean }?

-- The most addresses one menu offers (a message with more shows the first).
local MOST = 4
-- How many of this device's requests are kept.
local KEPT = 20
-- A request unanswered this long says it is on its way (the Mac answers in
-- well under a second on a good link); this long, that the Mac hasn't. The
-- service refuses a tap older than a minute (terminalFresh), so by then it
-- can't open late and a second tap can't make a second tab.
local CUE_SECONDS = 2
local GIVE_UP_SECONDS = 65
-- The spoken result of an old request is no longer useful. The menu itself
-- stays up until the owner dismisses it or chooses an item.
local ANSWER_STALE_MS = 10 * 60 * 1000
local SCRIM = "#0B1B3359"
local SCRIM_PADDING = 24
local CARD_WIDTH = 420
local TOUCH_MIN = 48
local ADDRESS_LINES = 4
-- A real host name is at most this long (DNS). A longer one is no site's;
-- its end, where the domain is, stays in view.
local HOST_MAX = 253

local DISMISS = "linkmenu.dismiss"
local CLOSE = "linkmenu.close"
local ITEM = "linkmenu.item."
local HOLD = ".long_press"

-- The addresses the menu is up for.
local shown: { string }? = nil
-- Which address each id that can be held stands for.
local bound: { [string]: string } = {}
-- Which place in the app, by its address (kept as given: this is written at
-- every view, and read only at a hold).
local places: { [string]: string } = {}

local function now(): number
	return clock.wall_ms()
end

-- A menu left up when the pad last ran, read once the device's tables are
-- there (without asking for them: a view must not declare them).
local function restore()
	local rows = facts.query("SELECT urls FROM link_menu WHERE pk = 1", {})
	local row = rows and rows[1]
	if not row or shown ~= nil then
		return
	end
	local urls: { string } = {}
	for url in string.gmatch(tostring(row.urls), "[^\n]+") do
		table.insert(urls, url)
	end
	shown = if #urls > 0 then urls else nil
	host.invalidate()
end
facts.once_ready(restore)

function M.is_open(): boolean
	return shown ~= nil
end

function M.close()
	shown = nil
	facts.exec("DELETE FROM link_menu", {})
	host.invalidate()
end

local offered: (url: string) -> { any }

-- A place with a sheet of its own for a hold, by its kind (`game/...`):
-- true when it took the hold (play.luau lends one).
M.sheets = {} :: { [string]: (address: string) -> boolean }

-- Puts the menu up for these addresses: the web ones and the places, each
-- once. A place with nothing to offer now (no message box) puts up nothing.
function M.open(urls: { string })
	if #urls == 1 and deeplink.is(urls[1]) then
		local address = deeplink.address_of(urls[1])
		local kind = string.match(address, "^([%a%-]+)/")
		local sheet = if kind then M.sheets[kind] else nil
		if sheet and sheet(address) then
			return
		end
	end
	local list: { string } = {}
	local seen: { [string]: boolean } = {}
	local place = false
	for _, url in urls do
		if deeplink.is(url) then
			place = true
		end
		-- (A line break would read back as two addresses.)
		if #list < MOST and not seen[url] and not string.find(url, "[%c%s]")
			and (if deeplink.is(url) then #offered(url) > 0 else links.allowed(url)) then
			seen[url] = true
			table.insert(list, url)
		end
	end
	if #list == 0 then
		if not place then
			S.show_toast("Only web links open from here", true)
		end
		return
	end
	shown = list
	facts.exec("INSERT OR REPLACE INTO link_menu (pk, urls, at) VALUES (1, ?, ?)", { table.concat(list, "\n"), now() })
	host.invalidate()
end

-- The id `id` (a link button or a link node) stands for this address: held,
-- it opens the menu.
function M.bind(id: string, url: any)
	bound[id] = if type(url) == "string" then url else nil
end

-- The id `id` (a topic's chip, its card's heading) stands for this place in
-- the app, by its address (`topic/spec-battery`): held, it opens the menu.
function M.bind_place(id: string, address: string)
	places[id] = address
end

local function unanswered(id: string): boolean
	local h: any = host
	if type(h.chat_query) ~= "function" then
		return true
	end
	local ok, rows = pcall(h.chat_query, "SELECT state FROM browse_open WHERE request = ?", { id })
	local row = if ok and type(rows) == "table" then rows[1] else nil
	return row == nil or row.state == "opening"
end

-- Says how this device's requests went, each once. Called when the chat
-- replica changes and when the pad starts.
function M.sync()
	local h: any = host
	if type(h.chat_query) ~= "function" or not facts.ready() then
		return
	end
	local asked = facts.query("SELECT id, at FROM browse_request WHERE seen = 0 ORDER BY pk", {})
	for _, r in asked or {} do
		local ok, rows = pcall(h.chat_query, "SELECT state, problem FROM browse_open WHERE request = ?", { r.id })
		local row = if ok and type(rows) == "table" then rows[1] else nil
		if row and row.state ~= "opening" then
			facts.exec("UPDATE browse_request SET seen = 1 WHERE id = ?", { r.id })
			if now() - (tonumber(r.at) or 0) <= ANSWER_STALE_MS then
				if row.state == "opened" then
					S.show_toast("Opened on Mac")
				else
					local why = if type(row.problem) == "string" and row.problem ~= "" then row.problem else "The Mac didn't open it."
					S.show_toast(why, true, 6)
				end
			end
		end
	end
end

-- Whether the service says this device may open on the Mac (open_on_mac).
local function mac_allowed(): boolean
	local h: any = host
	if type(h.chat_query) ~= "function" then
		return false
	end
	local ok, rows = pcall(h.chat_query, "SELECT allowed FROM open_on_mac WHERE pk = 1", {})
	local row = if ok and type(rows) == "table" then rows[1] else nil
	return row ~= nil and row.allowed == 1
end

local function open_on_mac(url: string)
	if type(host.request_id) ~= "function" then
		S.show_toast("Update the app to open links on the Mac", true)
		return
	end
	-- One tab a tap: a second while the first is still on its way asks nothing.
	local waiting = facts.query("SELECT id FROM browse_request WHERE url = ? AND seen = 0 AND at > ?", { url, now() - GIVE_UP_SECONDS * 1000 })
	for _, r in waiting or {} do
		if unanswered(r.id) then
			S.show_toast("Already opening on Mac…")
			return
		end
	end
	local id = "b" .. string.gsub(host.request_id(), "-", "")
	local saved = facts.exec("INSERT INTO browse_request (id, url, at) VALUES (?, ?, ?)", { id, url, now() })
	if not saved then
		S.show_toast("This device couldn't save that. Try again.", true)
		return
	end
	facts.exec("DELETE FROM browse_request WHERE pk <= (SELECT max(pk) FROM browse_request) - ?", { KEPT })
	host.after(CUE_SECONDS, function()
		if unanswered(id) then
			S.show_toast("Opening on Mac…", false, GIVE_UP_SECONDS - CUE_SECONDS)
		end
	end)
	host.after(GIVE_UP_SECONDS, function()
		if unanswered(id) then
			-- This is the tap's answer: a later one is not announced too.
			facts.exec("UPDATE browse_request SET seen = 1 WHERE id = ?", { id })
			S.show_toast("The Mac hasn't answered. Look on the Mac before trying again.", true, 6)
		end
	end)
end

local function copy(url: string)
	if host.set_clipboard == nil then
		S.show_toast("Update the app to copy links", true)
		return
	end
	host.set_clipboard({ text = url }, function(res: any)
		local ok = type(res) == "table" and res.ok == true
		S.show_toast(if ok then "Link copied" else "Could not copy the link", not ok)
		host.invalidate()
	end)
end

-- Whether an address is the web's (else it is a place in the app).
local function web(url: string): boolean
	return not deeplink.is(url)
end

-- What Insert into message writes for an address: a place as the link an
-- agent would write (`[[topic/spec-battery]]`), a web address as itself.
local function written(url: string): string?
	if web(url) then
		return url
	end
	return deeplink.written(deeplink.address_of(url))
end

local function insert(url: string)
	local box = M.box
	local words = written(url)
	if not (box and words and box.insert(words)) then
		S.show_toast("There’s no message box to put it in here.", true)
	end
end

local ITEMS: { { key: string, title: string, run: (string) -> (), offered: ((string) -> boolean)? } } = {
	{ key = "mac", title = "Open on Mac", run = open_on_mac, offered = function(url: string): boolean
		return web(url) and mac_allowed()
	end },
	{ key = "copy", title = "Copy", run = copy, offered = web },
	{ key = "insert", title = "Insert into message", run = insert, offered = function(url: string): boolean
		local box = M.box
		return box ~= nil and box.ready() and written(url) ~= nil
	end },
}

-- The items drawn under an address now.
function offered(url: string): { any }
	local out: { any } = {}
	for _, item in ITEMS do
		if item.offered == nil or item.offered(url) then
			table.insert(out, item)
		end
	end
	return out
end

-- The host an address goes to, and the rest of it (with "…" where the host
-- was, "" when there is nothing more to say). The host is read as a browser
-- reads it, after any user name.
local function parts(url: string): (string, string)
	local scheme, authority, tail = string.match(url, "^(%a+)://([^/\\?#]*)(.*)$")
	if scheme == nil then
		return url, ""
	end
	local user, host_part = string.match(authority, "^(.*@)([^@]*)$")
	local rest = ""
	if user or (tail ~= "" and tail ~= "/") then
		rest = scheme .. "://" .. (user or "") .. "…" .. tail
	elseif string.lower(scheme) == "http" then
		rest = "http://…"
	end
	return host_part or authority, rest
end

local function card(urls: { string }): any
	local rows: { any } = {
		{
			type = "hstack",
			spacing = 8,
			max_width = "infinity",
			children = {
				{ type = "text", text = "Link", font = "headline", color = "primary", max_width = "infinity", frame_align = "leading" },
				{ type = "button", id = CLOSE, icon = "close", label = "Close", min_width = TOUCH_MIN, min_height = TOUCH_MIN },
			},
		},
	}
	for i, url in urls do
		local site, rest = parts(url)
		if not web(url) then
			-- A place is named as its link is drawn: its glyph and the pad's
			-- own words for it.
			local address = deeplink.address_of(url)
			local t = deeplink.resolve(address, "link")
			site, rest = if t then t.glyph .. "\u{00A0}" .. t.label else address, ""
		end
		-- The host, whole, on its own lines: it says whose page this is.
		local long = #site > HOST_MAX
		table.insert(rows, {
			type = "text",
			id = "linkMenu.host." .. i,
			text = site,
			lines = if long then ADDRESS_LINES * 2 else nil,
			truncation = if long then "head" else nil,
			color = "primary",
			font = { size = 17 },
			max_width = "infinity",
			frame_align = "leading",
			align = "leading",
		})
		if rest ~= "" then
			table.insert(rows, {
				type = "text",
				text = rest,
				lines = ADDRESS_LINES,
				truncation = "middle",
				color = "secondary",
				font = { size = 14 },
				max_width = "infinity",
				frame_align = "leading",
				align = "leading",
			})
		end
		local buttons: { any } = {}
		for _, item in offered(url) do
			table.insert(buttons, {
				type = "button",
				id = ITEM .. item.key .. "." .. i,
				title = item.title,
				style = "bordered",
				min_height = TOUCH_MIN,
			})
		end
		-- Well apart: they do different things.
		table.insert(rows, { type = "vstack", spacing = 20, align = "leading", children = buttons })
	end
	return {
		type = "vstack",
		id = "linkMenu",
		spacing = 10,
		align = "leading",
		background = theme.chrome.surface,
		border = theme.panel_edge(S.appearance),
		corner = 16,
		shadow = 14,
		padding = 16,
		max_width = CARD_WIDTH,
		children = rows,
	}
end

-- The menu over the chat, on a scrim a tap on which puts it away; nil while
-- there is none.
function M.overlay(): any?
	if shown == nil then
		return nil
	end
	return overlay.scrimmed(DISMISS, "Close link menu", SCRIM, SCRIM_PADDING, card(shown))
end

-- A widget fired; true when it was the menu's, or a held link's.
function M.action(id: string): boolean
	if id == DISMISS or id == CLOSE then
		M.close()
		return true
	end
	if id == "linkMenu" then -- a tap on the card itself
		return true
	end
	if string.sub(id, -#HOLD) == HOLD then
		local held = string.sub(id, 1, #id - #HOLD)
		local url = bound[held] or (if has_places and places[held] then deeplink.url(places[held]) else nil)
		if url == nil then
			return false
		end
		M.open({ url })
		return true
	end
	local key, index = string.match(id, "^linkmenu%.item%.(%a+)%.(%d+)$")
	if key == nil then
		return false
	end
	-- The address is the one drawn under this button, not whatever a later
	-- hold put in the menu.
	local url = if shown then shown[tonumber(index) or 0] else nil
	if url == nil then
		return true
	end
	M.close()
	for _, item in ITEMS do
		if item.key == key then
			item.run(url)
		end
	end
	return true
end

return M
