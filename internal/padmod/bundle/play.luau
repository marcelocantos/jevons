--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Play (docs/design/play.md): the owner's games installed on this device,
-- a row each with a button per build (games.luau), and below them the games the
-- Mac's spyder streams now, where a tap (or "play <game>") has the Mac start
-- the spyder player on this device with that game.
--
-- The service lists the games (play_game) and says why none can be listed
-- (play_status), only in the chat database of a device Play is on for. A
-- tap writes one fact, the game asked for (play_request); it never names a
-- device or holds a credential: the pairing names the device on the Mac.
-- The service answers it once (play_launch), and what is drawn under the
-- game is that answer. Nothing else is kept.

local facts = require("facts")
local viewstate = require("viewstate")
local games_here = require("games")
local system = require("system")
local S = require("state")
local deeplink = require("deeplink")
local linkmenu = require("linkmenu")
local intoview = require("intoview")
local highlight = require("highlight")
local icons = require("icons")
local theme = require("theme")

local M = {}

local SHEET = "play"
local SCROLL = "play.scroll"
local TOP = "play.top"
local OPEN = "play.open"
local DONE = "play.done"
local PICK = "play.pick."
local LAUNCH = "play.launch."
local CARD = "play.card."
-- What on a row opens its game's sheet: all of it but the buttons.
local DETAILS = "play.details."
local INSERT = "play.insert"
local BACK = "play.back"
local HOLD = ".long_press"
local ICON_PT = 64
-- The icon in a row: full size at its left where the screen is wide (the
-- Fold open, a tablet), else a small one before the name (a phone, the Fold
-- shut). The width decides, as for the chat (chat.luau, PHONE_WIDTH).
local ROW_ICON_PT = 56
local PREFIX_ICON_PT = 20
local WIDE_PT = 600
-- The width of each button column in the list.
local SLOT_PT = 92
-- The newest requests this device keeps; older ones go, and the service
-- drops its answers to them.
local KEPT = 20
local TOUCH_MIN = 44

local open = false
local focused: string? = nil
-- What the replicas said at the last read: the games in order, why there
-- are none (nil: Play is off here, or not heard yet), this device's latest
-- request and the service's answers by request id.
local games: { { name: string } } = {}
local problem: string? = nil
local latest: any = nil
local answers: { [string]: any } = {}
-- What installed_game's rows say, as last delivered (M.watch) or read.
local installed: { games_here.Entry } = {}
-- The game whose sheet is up (held in the list, or a link to it), by id.
local detail: string? = nil

local function entry_of(id: string): games_here.Entry?
	for _, e in installed do
		if e.id == id then
			return e
		end
	end
	return nil
end

local function platform(): string
	return S.platform or "ios"
end

-- Each entry's icon, carried over from the last list while its build is the
-- same one, so that the system is asked once a build and not at every read.
local function with_icons(list: { games_here.Entry }): { games_here.Entry }
	for _, e in list do
		local b = games_here.preferred(e)
		local of = b.package .. "\0" .. b.version .. "\0" .. tostring(b.updated)
		local last = entry_of(e.id)
		e.icon_of = of
		e.icon = if last and last.icon_of == of then last.icon else games_here.icon(b)
	end
	return list
end

-- The rows have changed, or been read: the list and an open sheet follow.
local function apply(rows: { any })
	installed = with_icons(games_here.entries(platform(), rows))
	if focused and not entry_of(focused) then
		focused = nil
		intoview.forget(SCROLL)
	end
	if not detail then
		return
	end
	if entry_of(detail) then
		return
	end
	local game = games_here.game(detail)
	detail = nil
	S.show_toast((if game then game.name else "That game") .. " is no longer installed on this device.")
end

-- What is on this device now: asked of the system and written to its rows,
-- then read back at once (a host's watch delivers a little later). Rows that
-- cannot be read leave the last list standing.
function M.scan()
	games_here.scan(platform())
	local rows = games_here.rows()
	if rows then
		apply(rows)
	end
end

local watching = false
-- Watches the rows, whoever writes them; scans once the device's tables are
-- there, and again at each install or removal the system tells of.
function M.watch()
	if watching then
		return
	end
	watching = true
	facts.watch(games_here.ROWS, function(rows: { any })
		apply(rows)
		local h: any = host
		h.invalidate()
	end)
	-- In a callback of its own, with its own time budget: a slow device that
	-- cuts off a longer handler must not take the scan with it.
	facts.when_ready(function()
		local h: any = host
		h.after(0, function()
			M.scan()
			h.invalidate()
		end)
	end)
	local function again(_ev: any)
		M.scan()
		local h: any = host
		h.invalidate()
	end
	system.on("package_added", again)
	system.on("package_removed", again)
end

-- Reads the tables again. A table that is not there (an older service, or
-- Play off for this device) is read as empty: no Play button is drawn. One
-- that was read before and cannot be now keeps what it said then.
function M.read()
	local had_games, had_problem = games, problem
	games, problem, latest, answers = {}, nil, nil, {}
	local h: any = host
	if not h.chat_query then
		return
	end
	local ok, rows = pcall(h.chat_query, "SELECT problem FROM play_status WHERE pk = 1", {})
	if ok and type(rows) == "table" and rows[1] and type(rows[1].problem) == "string" then
		problem = rows[1].problem
	elseif not ok then
		problem = had_problem
	end
	ok, rows = pcall(h.chat_query, "SELECT name FROM play_game ORDER BY name", {})
	if ok and type(rows) == "table" then
		for _, r in rows do
			if type(r.name) == "string" and r.name ~= "" then
				table.insert(games, { name = r.name })
			end
		end
	else
		games = had_games
	end
	ok, rows = pcall(h.chat_query, "SELECT request, game, state, problem FROM play_launch", {})
	if ok and type(rows) == "table" then
		for _, r in rows do
			if type(r.request) == "string" then
				answers[r.request] = r
			end
		end
	end
	local mine = facts.query("SELECT id, game, at FROM play_request ORDER BY pk DESC LIMIT 1", {})
	if mine and mine[1] and type(mine[1].game) == "string" then
		latest = mine[1]
	end
end

-- Play from the Mac is on for this device: the service has said how the
-- games stand.
function M.available(): boolean
	return problem ~= nil
end

function M.is_open(): boolean
	return open or detail ~= nil
end

-- Back steps out of a game's sheet to the list, then closes.
function M.close()
	viewstate.replaced("sheet")
	if detail ~= nil and open then
		detail = nil
	else
		open, detail, focused = false, nil, nil
		intoview.forget(SCROLL)
	end
end

local function show_list(id: string?, restore: boolean?)
	open, detail, focused = true, nil, id
	intoview.ask(SCROLL, if id then CARD .. id else TOP, restore or id == nil)
end

function M.view_place(): string
	if detail then
		return "play/" .. detail .. (if open then "/details" else "/held")
	end
	return if focused then "play/" .. focused else "play"
end

-- Restore the view without invoking a launch button or replaying a highlight.
function M.restore(place: string): boolean
	if M.is_open() then
		return true
	end
	M.read()
	M.scan()
	if place == SHEET then
		show_list(nil, true)
		return true
	end
	local id, sub = string.match(place, "^play/([%w%-]+)/?(%a*)$")
	if not id or not entry_of(id) then
		return false
	end
	if sub == "held" then
		detail = id
	elseif sub == "details" then
		open, focused, detail = true, id, id
	else
		show_list(id, true)
	end
	return true
end

-- The sheet of an installed game; false when it is not on this device.
function M.show(id: string): boolean
	M.scan()
	local e = entry_of(id)
	if not e then
		return false
	end
	viewstate.replaced("sheet")
	detail = id
	local h: any = host
	h.invalidate()
	return true
end

-- What a tap on a link to a game does, and what it is drawn as: nil for a
-- game that is not on this device, so its name is plain words.
function M.link(rest: string, _by: string): any?
	local game = games_here.game(rest)
	local e = if game then entry_of(game.id) else nil
	if not e then
		return nil
	end
	local build = games_here.preferred(e)
	return {
		glyph = "🎮",
		label = e.name,
		address = "game/" .. e.id,
		launch = e.name .. " (" .. build.label .. ")",
		act = function(_who: string, result: ((boolean, string) -> ())?): (boolean, string?)
			return M.launch(e, build, result)
		end,
	}
end

function M.launch(e: games_here.Entry, build: games_here.Build, result: ((boolean, string) -> ())?): (boolean, string?)
	return games_here.launch(e, build, platform(), function(said: string)
		if result then
			return
		end
		S.show_toast(said, true, 6)
		local h: any = host
		h.invalidate()
	end, result)
end

-- A link to a game is written with its name, to read as words on a device
-- that does not have it.
deeplink.title("game", function(rest: string): string?
	local game = games_here.game(rest)
	return if game then game.name else nil
end)

linkmenu.sheets.game = function(address: string): boolean
	local id = string.match(address, "^game/(.+)$")
	return id ~= nil and M.show(id)
end

-- The games as the owner names them, for "play <game>".
function M.names(): { string }
	local out: { string } = {}
	for _, g in games do
		table.insert(out, g.name)
	end
	return out
end

-- What the owner reads under the game they last asked for.
local function status(): (string?, boolean)
	if not latest then
		return nil, false
	end
	local a = answers[latest.id]
	if not a then
		return "Asking the Mac…", false
	elseif a.state == "starting" then
		return "Starting " .. latest.game .. "…", false
	elseif a.state == "playing" then
		return "Playing " .. latest.game .. " on this device.", false
	elseif a.state == "failed" then
		local why = if type(a.problem) == "string" and a.problem ~= "" then a.problem else "The Mac didn't say why."
		return "Didn't start " .. latest.game .. ". " .. why, true
	end
	return nil, false
end

-- Asks the Mac to start the game here. The reply is what to tell the
-- owner; ok is whether the request was written.
function M.start(name: string): (boolean, string)
	if not M.available() then
		return false, "Games can't be started from this device."
	end
	if not facts.ready() then
		return false, "This device can't ask the Mac yet."
	end
	local h: any = host
	local rid = "p" .. string.gsub(h.request_id(), "-", "")
	local ok = facts.exec("INSERT INTO play_request (id, game, at) VALUES (?, ?, ?)", { rid, name, facts.now_ms() })
	if not ok then
		return false, "Couldn't ask the Mac. Try again."
	end
	facts.exec("DELETE FROM play_request WHERE pk <= (SELECT max(pk) FROM play_request) - ?", { KEPT })
	M.read()
	h.invalidate()
	return true, "Starting " .. name .. "."
end

-- The button beside Settings that opens the list: while there is a game on
-- this device, or Play from the Mac is on here.
local function has_button(): boolean
	return M.available() or #installed > 0 or games_here.failed()
end

function M.button(min_width: any, min_height: any): any?
	if not has_button() then
		return nil
	end
	return { type = "button", id = OPEN, icon = "game", label = "Play a game", min_width = min_width, min_height = min_height }
end

function M.action(id: string, _value: any): boolean
	if id == OPEN then
		viewstate.replaced("sheet")
		M.read()
		M.scan()
		show_list(nil)
		return true
	elseif id == BACK or id == DONE or id == SHEET .. ".dismiss" then
		if id ~= BACK then open = false end
		M.close()
		return true
	elseif id == INSERT then
		local box = linkmenu.box
		local e = if detail then entry_of(detail) else nil
		local words = if e then deeplink.written("game/" .. e.id) else nil
		if not (box and words and box.insert(words)) then
			S.show_toast("There’s no message box to put it in here.", true)
		else
			open = false
			M.close()
		end
		return true
	elseif string.sub(id, 1, #DETAILS) == DETAILS
		or (string.sub(id, 1, #CARD) == CARD and string.sub(id, -#HOLD) == HOLD) then
		-- A tap or a hold on the row outside its buttons.
		local game = string.match(id, "^play%.%a+%.([%w%-]+)") or ""
		if not M.show(game) then
			S.show_toast("That game is no longer installed on this device.")
		end
		return true
	elseif string.sub(id, 1, #LAUNCH) == LAUNCH then
		local package = string.sub(id, #LAUNCH + 1)
		local held = string.sub(package, -#HOLD) == HOLD
		if held then
			package = string.sub(package, 1, -#HOLD - 1)
		end
		for _, entry in installed do
			for _, build in entry.builds do
				if build.package == package then
					if held then
						M.show(entry.id)
					else
						M.launch(entry, build)
					end
					return true
				end
			end
		end
		S.show_toast("That game is no longer installed on this device.")
		return true
	elseif string.sub(id, 1, #PICK) == PICK then
		local name = string.sub(id, #PICK + 1)
		local _, said = M.start(name)
		if said ~= "Starting " .. name .. "." then
			S.show_toast(said)
		end
		return true
	end
	return false
end

local function icon_node(name: string, data: string, size: number): any
	return { type = "drawing", width = size, height = size, label = name .. " icon",
		ops = { { op = "image", x = 0, y = 0, w = size, h = size, fit = "contain", data = data } } }
end

-- A build's button: the same in the list and in the game's sheet.
local function launch_button(entry: games_here.Entry, b: games_here.Build, held: boolean): any
	return {
		type = "button", id = LAUNCH .. b.package, title = b.label,
		label = if b.kind == "open" then "Open " .. entry.name else "Open " .. entry.name .. ", " .. b.label .. " build",
		style = "bordered", min_width = 64, min_height = TOUCH_MIN, on_long_press = if held then true else nil,
	}
end

-- The list's button columns: on Android every Dev button in the first and
-- every store id's (Store, or Release put on by hand) in the second, so that
-- they line up down the list; an iPad has the one Open. The earlier id of a
-- game has no column of its own: it takes the first only when nothing else
-- is installed (the game's sheet has it).
local function columns(entry: games_here.Entry): { games_here.Build | false }
	local dev: games_here.Build | false, store: games_here.Build | false, old: games_here.Build? = false, false, nil
	for _, b in entry.builds do
		if b.kind == "open" then
			return { b }
		elseif b.kind == "dev" then
			dev = b
		elseif b.kind == "old" then
			old = b
		else
			store = b
		end
	end
	if old and not dev and not store then
		dev = old
	end
	return { dev, store }
end

-- The suffix names a build kind independently of the button column.
local function named_game(rest: string): (games_here.Game?, string)
	local id, suffix = string.match(rest, "^([%w%-]+)/(%a+)$")
	return games_here.game(id or rest), suffix or ""
end

function M.place_link(rest: string, uncover: () -> ()): any?
	if not has_button() or S.pairing then
		return nil
	end
	if rest == "" then
		return { glyph = "🎮", label = "Play", address = SHEET, act = function()
			uncover()
			M.action(OPEN, nil)
			return true, nil
		end }
	end
	local game, suffix = named_game(rest)
	local entry = if game then entry_of(game.id) else nil
	if not entry then
		return nil
	end
	local address = SHEET .. "/" .. entry.id
	if suffix == "" or suffix == "details" then
		local details = suffix == "details"
		return {
			glyph = "🎮",
			label = if details then entry.name .. " details" else "Play › " .. entry.name,
			address = if details then address .. "/details" else address,
			act = function(): (boolean, string?)
				uncover()
				if details then
					return M.show(entry.id), nil
				end
				show_list(entry.id)
				return true, nil
			end,
		}
	end
	-- When both package ids came from the store, the store id is the one
	-- displayed in the row. The catalogue lists it after the dev id.
	local build: games_here.Build? = nil
	for _, installed_build in entry.builds do
		if installed_build.kind == suffix then
			build = installed_build
		end
	end
	if not build then
		return nil
	end
	local chosen = build
	return {
		glyph = "🎮",
		label = if chosen.kind == "open" then "Open " .. entry.name else "Open " .. entry.name .. " (" .. chosen.label .. ")",
		address = address .. "/" .. suffix,
		launch = entry.name .. " (" .. chosen.label .. ")",
		act = function(_who: string, result: ((boolean, string) -> ())?): (boolean, string?)
			return M.launch(entry, chosen, result)
		end,
	}
end

deeplink.title("play", function(rest: string): string?
	if rest == "" then return "Play" end
	local game, suffix = named_game(rest)
	if not game then return nil end
	if suffix == "" then return game.name end
	if suffix == "details" then return game.name .. " details" end
	local label = ({ dev = "Dev", store = "Store", release = "Release", old = "Old", open = "Open" })[suffix]
	return if not label then nil elseif suffix == "open" then "Open " .. game.name else "Open " .. game.name .. " (" .. label .. ")"
end)

local function wide(): boolean
	local sc = if host.screen then host.screen() else nil
	return ((sc and tonumber(sc.width)) or 0) >= WIDE_PT
end

-- A game on this device in one row: its icon and name, and at the right
-- hand end its button columns, well apart, a column left empty where that
-- build is not installed. A tap or a hold anywhere on it but a button opens
-- its sheet, which has the versions; the chevron says so.
local function card(entry: games_here.Entry): any
	local function opens(node: any, part: string): any
		node.id = DETAILS .. entry.id .. part
		node.on_tap, node.on_long_press = true, true
		node.min_height = TOUCH_MIN
		return node
	end
	local slots: { any } = {}
	for i, b in columns(entry) do
		local slot: any = { type = "vstack", width = SLOT_PT, min_height = TOUCH_MIN, children = {} }
		if b then
			local button = launch_button(entry, b, true)
			button.min_width = SLOT_PT
			table.insert(slot.children, button)
		else
			opens(slot, ".empty" .. tostring(i))
		end
		table.insert(slots, slot)
	end
	local head: { any } = {}
	local data = entry.icon
	local large = wide()
	if data then
		table.insert(head, icon_node(entry.name, data, if large then ROW_ICON_PT else PREFIX_ICON_PT))
	end
	table.insert(head, { type = "text", id = "playName." .. entry.id, text = entry.name, font = { size = 17, weight = "semibold" },
		max_width = "infinity", frame_align = "leading", align = "leading" })
	table.insert(head, icons.drawing("chevron_right", 20, theme.chrome.muted))
	local out: { any } = {
		opens({ type = "hstack", label = entry.name .. " details", spacing = if large then 12 else 6,
			max_width = "infinity", frame_align = "leading", children = head }, ""),
		{ type = "hstack", spacing = 16, children = slots },
	}
	return highlight.node({ type = "hstack", id = CARD .. entry.id, on_long_press = true, spacing = 12, padding = { 6, 0, 6, 0 }, children = out }, SCROLL)
end

local function installed_from(b: games_here.Build): string
	if b.installer == "com.android.vending" then
		return "Installed from Google Play"
	end
	return "Installed by hand, not from Google Play"
end

-- One game on its own: its icon, each installed build with what is known of
-- it and its button, and Insert link.
local function game_sheet(entry: games_here.Entry): any
	local rows: { any } = {}
	local top: { any } = {}
	if entry.icon then
		table.insert(top, icon_node(entry.name, entry.icon :: string, ICON_PT))
	end
	table.insert(top, { type = "text", id = "playGameName", text = entry.name, font = { size = 22, weight = "semibold" } })
	table.insert(rows, { type = "hstack", spacing = 16, padding = { 12, 0, 12, 0 }, children = top })
	for _, b in entry.builds do
		if b.kind ~= "open" then
			local lines: { string } = { b.label .. " build", "Version " .. (if b.version ~= "" then b.version else "unnamed") .. " (" .. tostring(b.code) .. ")" }
			if b.updated > 0 then
				table.insert(lines, "Updated " .. (os.date("%d %b %Y, %H:%M", math.floor(b.updated / 1000)) :: string))
			end
			table.insert(lines, installed_from(b))
			table.insert(lines, b.package)
			table.insert(rows, { type = "text", id = "playBuild." .. b.package, text = table.concat(lines, "\n"), color = "secondary", font = { size = 14 }, padding = { 10, 0, 10, 0 } })
		end
	end
	if platform() ~= "android" then
		table.insert(rows, { type = "text", id = "playCannotTell", color = "secondary", text = "An iPad or iPhone doesn't tell Jevons which build or version this is." })
	end
	local buttons: { any } = {}
	for _, b in entry.builds do
		table.insert(buttons, launch_button(entry, b, false))
	end
	table.insert(rows, { type = "hstack", spacing = 24, padding = { 12, 0, 12, 0 }, children = buttons })
	local box = linkmenu.box
	if box and box.ready() then
		-- A different kind of thing from starting it: well apart.
		table.insert(rows, { type = "vstack", padding = { 16, 0, 12, 0 }, children = { { type = "button", id = INSERT, title = "Insert link", label = "Insert a link to " .. entry.name .. " into the message", style = "bordered", min_height = TOUCH_MIN } } })
	end
	return {
		id = SHEET,
		node = {
			type = "navigation",
			title = "Game",
			leading = if open then { { type = "button", id = BACK, title = "Back" } } else nil,
			trailing = { { type = "button", id = DONE, title = "Done" } },
			children = { { type = "form", children = { { type = "section", children = rows } } } },
		},
	}
end

local function device_rows(): { any }
	local rows: { any } = {}
	for _, entry in installed do
		table.insert(rows, card(entry))
	end

	local failed = games_here.failed()
	if failed then
		local last = if #rows > 0 then " These are what was here last time." else ""
		table.insert(rows, 1, { type = "text", id = "playCheckFailed", color = "red",
			text = "Can’t check which games are installed just now." .. last .. " Close Play and open it to try again." })
	end
	if platform() ~= "android" then
		-- Said plainly, so an empty list is not read as "none installed".
		table.insert(rows, { type = "text", id = "playCannotList", text = "An iPad or iPhone doesn't let Jevons see which games are installed, so they can't all be listed here.", color = "secondary" })
	elseif not games_here.scans("android") then
		table.insert(rows, { type = "text", id = "playCannotList", text = "Update Jevons to see the games on this device.", color = "secondary" })
	elseif #rows == 0 and not failed then
		table.insert(rows, { type = "text", id = "playNoneHere", text = "None of your games are installed on this device.", color = "secondary" })
	end
	return rows
end

function M.sheet(): any?
	if detail then
		local e = entry_of(detail)
		if e then
			return game_sheet(e)
		end
		detail = nil
	end
	if not open then
		return nil
	end
	local reveal, revision = intoview.reveal(SCROLL)
	local sections: { any } = { { type = "section", id = TOP, header = "On this device", children = device_rows() } }
	if problem ~= nil and problem ~= "" then
		table.insert(sections, { type = "section", children = {
			{ type = "text", id = "playProblem", text = problem, color = "red" },
		} })
	end
	local said, failed = status()
	local rows: { any } = {}
	for _, g in games do
		table.insert(rows, { type = "button", id = PICK .. g.name, title = g.name, label = "Play " .. g.name .. " on this device",
			style = "bordered", min_height = TOUCH_MIN })
		if said and latest and latest.game == g.name then
			table.insert(rows, { type = "text", id = "playState", text = said, color = if failed then "red" else "secondary", font = { size = 13 } })
		end
	end
	if #rows == 0 and problem == "" then
		table.insert(rows, { type = "text", id = "playNone", text = "No games are running on the Mac. Start one there and it shows up here." })
	end
	-- A failure for a game that has since gone from the list still shows.
	if said and latest and not table.find(M.names(), latest.game) then
		table.insert(rows, { type = "text", id = "playState", text = said, color = if failed then "red" else "secondary", font = { size = 13 } })
	end
	if #rows > 0 then
		table.insert(sections, { type = "section", header = "Games on the Mac", children = rows })
	end
	return {
		id = SHEET,
		node = {
			type = "navigation",
			title = "Play",
			trailing = { { type = "button", id = DONE, title = "Done" } },
			children = { {
				type = "form", id = SCROLL, reveal = reveal, reveal_token = revision, children = sections,
			} },
		},
	}
end

return M
