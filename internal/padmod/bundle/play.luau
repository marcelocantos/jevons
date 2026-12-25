--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Play (docs/design/play.md): the games the Mac's spyder streams now, and a
-- tap (or "play <game>") that has the Mac start the spyder player on this
-- device with that game.
--
-- The service lists the games (play_game) and says why none can be listed
-- (play_status), only in the chat database of a device Play is on for. A
-- tap writes one fact, the game asked for (play_request); it never names a
-- device or holds a credential: the pairing names the device on the Mac.
-- The service answers it once (play_launch), and what is drawn under the
-- game is that answer. Nothing else is kept.

local facts = require("facts")
local S = require("state")

local M = {}

local SHEET = "play"
local OPEN = "play.open"
local DONE = "play.done"
local PICK = "play.pick."
-- The newest requests this device keeps; older ones go, and the service
-- drops its answers to them.
local KEPT = 20
local TOUCH_MIN = 44

local open = false
-- What the replicas said at the last read: the games in order, why there
-- are none (nil: Play is off here, or not heard yet), this device's latest
-- request and the service's answers by request id.
local games: { { name: string } } = {}
local problem: string? = nil
local latest: any = nil
local answers: { [string]: any } = {}

-- Reads the tables again. A table that is not there (an older service, or
-- Play off for this device) is read as empty: no Play button is drawn.
function M.read()
	games, problem, latest, answers = {}, nil, nil, {}
	local h: any = host
	if not h.chat_query then
		return
	end
	local ok, rows = pcall(h.chat_query, "SELECT problem FROM play_status WHERE pk = 1", {})
	if ok and type(rows) == "table" and rows[1] and type(rows[1].problem) == "string" then
		problem = rows[1].problem
	end
	ok, rows = pcall(h.chat_query, "SELECT name FROM play_game ORDER BY name", {})
	if ok and type(rows) == "table" then
		for _, r in rows do
			if type(r.name) == "string" and r.name ~= "" then
				table.insert(games, { name = r.name })
			end
		end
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

-- Play is on for this device: the service has said how the games stand.
function M.available(): boolean
	return problem ~= nil
end

function M.is_open(): boolean
	return open
end

function M.close()
	open = false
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

-- The button beside Settings that opens the list, while Play is on here.
function M.button(min_width: any, min_height: any): any?
	if not M.available() then
		return nil
	end
	return { type = "button", id = OPEN, icon = "game", label = "Play a game", min_width = min_width, min_height = min_height }
end

function M.action(id: string, _value: any): boolean
	if id == OPEN then
		open = true
		M.read()
		return true
	elseif id == DONE or id == SHEET .. ".dismiss" then
		M.close()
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

function M.sheet(): any?
	if not open then
		return nil
	end
	local sections: { any } = {}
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
			children = { { type = "form", children = sections } },
		},
	}
end

return M
