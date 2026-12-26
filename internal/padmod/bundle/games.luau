--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- The owner's games on this device (docs/design/play.md, "Installed games").
--
-- CATALOGUE is the one list of them: a name, the package id of the dev build
-- and the package id of the store build. Every id in it is declared in the
-- Android manifest's <queries> (play_test.mjs holds the two together).
--
-- What is installed is this device's own state: rows of installed_game,
-- written by scan() from what the host says and read back by entries(). On
-- Android the rows are packages (host.packages); on an iPad, which can only
-- be asked whether a game's own scheme is answered (host.can_open), they are
-- those schemes. The host names no game and chooses nothing. A check that
-- fails leaves the rows as they were and says so (failed()).
--
-- A squz game's dev build has its own id (".dev"), so both builds can be
-- installed. A Quillfern game has one id, and who installed it tells the
-- builds apart: Google Play is the store, anything else is a dev build.

local facts = require("facts")

local M = {}

-- id is how a link names the game: `game/<id>` (targets.luau).
-- old: an Android id the game was released under before. aliases: ids it
-- was linked by before.
export type Game = { id: string, name: string, dev: string?, store: string?, ios: string?, old: string?, aliases: { string }? }
-- kind: dev, release (a store id put on by hand), store (from Google Play),
-- old (an earlier id) or open (iOS, which cannot tell which).
export type Build = { kind: string, label: string, package: string, version: string, code: number, installer: string, updated: number }
-- icon: the preferred build's, as base64 PNG, and the build it was asked of.
export type Entry = { id: string, name: string, builds: { Build }, icon: string?, icon_of: string? }

local STORE_INSTALLER = "com.android.vending"
local ANDROID_MAIN = "android.intent.action.MAIN"
local ANDROID_LAUNCHER = "android.intent.category.LAUNCHER"

local function squz(id: string, name: string, package: string, ios: string?): Game
	return { id = id, name = name, dev = "com.squz." .. package .. ".dev", store = "com.squz." .. package, ios = ios }
end

local function quillfern(id: string, name: string, package: string, ios: string?, old: string?): Game
	return { id = id, name = name, store = package, ios = ios, old = old }
end

local function was(game: Game, ...: string): Game
	game.aliases = { ... }
	return game
end

-- ios: the scheme the game registers, where it registers one (each is also in
-- the iOS app's LSApplicationQueriesSchemes; play_test.mjs holds the two
-- together). An iPad cannot tell which build answers it, so it gets one
-- button. Game H is com.quillfern.GameH2 on Android (it was .GameH until
-- 2023-07-27) and com.quillfern.GameH on iOS: one game.
local CATALOGUE: { Game } = {
	squz("kite-rally", "Kite Rally", "kiterally"),
	squz("gamec", "GameC", "gamec", "gamec://"),
	squz("gameb", "GameB", "gameb"),
	squz("kite-buggy", "Kite Buggy", "kitebuggy"),
	squz("game-a", "Game A", "gamea"),
	quillfern("game-e", "Kite Trainer Racing", "com.quillfern.kitetrainers", "quillfernkitetrainerracing://"),
	was(quillfern("game-h", "Game H", "com.quillfern.GameH2", "quillfernmobilegameh://", "com.quillfern.GameH"), "gameh", "gameh2"),
	was(quillfern("game-d", "Game D", "gamed.quillfernmobile.com", "quillferngamed://"), "old-game-d"),
	was(quillfern("game-f", "Game F", "com.example.gamef", "quillferngamef://"), "old-game-f"),
	quillfern("game-g", "Game G", "com.quillfernmobile.gameg"),
}
M.CATALOGUE = CATALOGUE

-- What the rows may hold on this platform.
local function keys(platform: string): { string }
	local out: { string } = {}
	local function add(key: string?)
		if key then
			table.insert(out, key)
		end
	end
	for _, g in CATALOGUE do
		if platform == "android" then
			add(g.dev)
			add(g.store)
			add(g.old)
		else
			add(g.ios)
		end
	end
	return out
end

-- Whether this host can say what is installed (an Android app that has
-- host.packages; an iPad or iPhone, of the games with a scheme).
function M.scans(platform: string): boolean
	local h: any = host
	return type(if platform == "android" then h.packages else h.can_open) == "function"
end

local failed = false

-- Whether the last check could not be made or kept: what is listed is then
-- what was there before, never "nothing".
function M.failed(): boolean
	return failed
end

local function set_failed(now: boolean, why: any)
	if now == failed then
		return
	end
	failed = now
	local h: any = host
	if now and h.event then
		h.event("client.error", "could not check the installed games: " .. tostring(why), {})
	end
	h.invalidate()
end

-- What the system says is here, by row key; nil and why when it did not say.
local function ask(platform: string): ({ [string]: any }?, any)
	local h: any = host
	if platform == "android" then
		local ok, found = pcall(h.packages, keys(platform))
		if ok and type(found) == "table" then
			return found, nil
		end
		return nil, found
	end
	local out: { [string]: any } = {}
	for _, scheme in keys(platform) do
		local ok, there = pcall(h.can_open, scheme)
		if not ok then
			return nil, there
		end
		if there == true then
			out[scheme] = {}
		end
	end
	return out, nil
end

local ROWS = "SELECT package, version, version_code, installer, updated FROM installed_game ORDER BY package"
M.ROWS = ROWS

-- This device's rows, nil when they cannot be read.
function M.rows(): { any }?
	return facts.query(ROWS, {})
end

local function write(platform: string, found: { [string]: any }): (boolean, any)
	local have = M.rows()
	if not have then
		return false, "the rows could not be read"
	end
	local written: { [string]: any } = {}
	for _, r in have do
		written[r.package] = r
	end
	for _, package in keys(platform) do
		local info: any = found[package]
		local old = written[package]
		if type(info) == "table" then
			local version = if type(info.version) == "string" then info.version else ""
			local code = if type(info.code) == "number" then info.code else 0
			local installer = if type(info.installer) == "string" then info.installer else ""
			local updated = if type(info.updated) == "number" then info.updated else 0
			if not old or old.version ~= version or old.version_code ~= code or old.installer ~= installer or old.updated ~= updated then
				local ok, why = facts.exec([[INSERT INTO installed_game (package, version, version_code, installer, updated, at) VALUES (?, ?, ?, ?, ?, ?)
 ON CONFLICT(package) DO UPDATE SET version = excluded.version, version_code = excluded.version_code,
 installer = excluded.installer, updated = excluded.updated, at = excluded.at]],
					{ package, version, code, installer, updated, facts.choice_ms() })
				if not ok then
					return false, why
				end
			end
			written[package] = nil
		end
	end
	-- What is written and no longer installed (or no longer in the list).
	-- Last, so that a failure above takes nothing away.
	for package in written do
		local ok, why = facts.exec("DELETE FROM installed_game WHERE package = ?", { package })
		if not ok then
			return false, why
		end
	end
	return true, nil
end

-- Asks the host what of the catalogue is installed and writes it, only where
-- it differs from what is written. False when it could not be read or kept.
function M.scan(platform: string): boolean
	if not M.scans(platform) then
		return false
	end
	if not facts.ready() then
		-- Still opening is not a failure; storage that would not open is.
		local why = facts.problem()
		if why then
			set_failed(true, why)
		end
		return false
	end
	local found, why = ask(platform)
	local ok = false
	if found then
		ok, why = write(platform, found)
	end
	set_failed(not ok, why)
	return ok
end

local function entries_of(platform: string, list: { any }): { Entry }
	local rows: { [string]: any } = {}
	for _, r in list do
		rows[r.package] = r
	end
	local out: { Entry } = {}
	for _, g in CATALOGUE do
		local builds: { Build } = {}
		local function add(package: string?, slot: string)
			local r = if package then rows[package] else nil
			if not r then
				return
			end
			local kind = "open"
			if slot ~= "ios" then
				local from_store = r.installer == STORE_INSTALLER
				-- A store id put on by hand is the store build's twin, not it.
				kind = if slot == "old" then "old" elseif from_store then "store" elseif slot == "dev" or g.dev == nil then "dev" else "release"
			end
			local label = ({ open = "Open", store = "Store", dev = "Dev", release = "Release", old = "Old" })[kind] :: string
			table.insert(builds, { kind = kind, label = label, package = package :: string, version = r.version,
				code = r.version_code, installer = r.installer, updated = r.updated })
		end
		if platform == "android" then
			add(g.dev, "dev")
			add(g.store, "store")
			add(g.old, "old")
		else
			add(g.ios, "ios")
		end
		if #builds > 0 then
			table.insert(out, { id = g.id, name = g.name, builds = builds })
		end
	end
	return out
end

local function by_name(a: Entry, b: Entry): boolean
	return string.lower(a.name) < string.lower(b.name)
end

-- The games these rows say are on this device, by name, each with a button
-- per installed build.
function M.entries(platform: string, rows: { any }): { Entry }
	local out = entries_of(platform, rows)
	table.sort(out, by_name)
	return out
end

-- The build a tap on the game's name starts: its dev build, else the one
-- put on by hand, else the store's.
function M.preferred(entry: Entry): Build
	for _, kind in { "dev", "release" } do
		for _, b in entry.builds do
			if b.kind == kind then
				return b
			end
		end
	end
	return entry.builds[1]
end

-- The catalogue game of this id (or one it had before), nil when there is none.
function M.game(id: string): Game?
	for _, g in CATALOGUE do
		if g.id == id or (g.aliases and table.find(g.aliases, id)) then
			return g
		end
	end
	return nil
end

-- The app's own icon as base64 PNG, nil when this host or device has none.
function M.icon(build: Build): string?
	local h: any = host
	if type(h.app_icon) ~= "function" then
		return nil
	end
	local ok, data = pcall(h.app_icon, build.package)
	return if ok and type(data) == "string" and data ~= "" then data else nil
end

-- Starts a build. said(message) hears only a failure, in the owner's words.
function M.launch(entry: Entry, build: Build, platform: string, said: (string) -> (),
	result: ((boolean, string) -> ())?): (boolean, string?)
	local h: any = host
	local what = if build.kind == "open" then entry.name else entry.name .. " (" .. build.label .. ")"
	local target: any = build.package
	if platform == "android" then
		target = {
			action = ANDROID_MAIN,
			categories = { ANDROID_LAUNCHER },
			package = build.package,
			flags = { "activity_new_task", "activity_reset_task_if_needed", "activity_single_top" },
		}
	end
	if type(h.can_open) == "function" and h.can_open(target) == false then
		local why = what .. " is no longer installed on this device."
		said(why)
		M.scan(platform)
		return false, why
	end
	if type(h.open) ~= "function" then
		local why = "This app cannot start " .. what .. ". Update it."
		said(why)
		return false, why
	end
	h.open(target, function(r: any)
		if type(r) == "table" and r.ok == true then
			if result then
				result(true, entry.name .. " (" .. build.label .. ")")
			end
		else
			local why = if type(r) == "table" and r.error ~= nil then tostring(r.error) else "the system did not confirm the launch"
			local message = what .. " did not start: " .. why
			if result then
				result(false, message)
			else
				said(message)
			end
			M.scan(platform)
		end
	end)
	return true, nil
end

return M
