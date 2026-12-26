--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Puts a GoodWe inverter's Wi-Fi module back on the home network.
--
-- The module (a Hi-Flying one behind GoodWe's "Wi-Fi kit") drops into setup
-- mode when its reset button is held: it offers its own network,
-- "Solar-WiFi" or "Solar-WiFi" and the last eight characters of the
-- inverter's serial number, with a passphrase GoodWe documents and the host
-- supplies (LocalWifi.java), and sits at 10.10.100.253
-- (GoodWe, Wi-Fi Configuration Instruction). On that network it takes the
-- module maker's commands as datagrams on port 48899: the search words
-- (GoodWe's are WIFIKIT-214028-READ) are answered with "address,MAC,name";
-- "+ok" then opens command mode, where each command is a line ending in a
-- carriage return and each answer starts "+ok" or "+ERR" (Hi-Flying
-- HF-LPB100 User Manual, 4.2). AT+WSSSID and AT+WSKEY set the network to
-- join, valid after a restart; AT+Z restarts.
--
-- That GoodWe's firmware takes these commands is inferred from the maker's
-- manual and from other makers' modules that share the search words, and
-- has not been seen on one of these inverters. So nothing is written until
-- the module has answered a question in command mode, what it stored is
-- read back before it is restarted, and each failure says what state the
-- module was left in.
--
-- The steps and the words the owner reads are here. The words on the wire
-- are the host's (LocalWifi.java): this module names a purpose ("set_key",
-- "check_key"), and the host composes the datagram, sends it only to a
-- module on the joined "Solar-WiFi" network, and answers with a typed
-- result. The home network's passphrase is never here: not to be sent, and
-- not in anything that comes back.
--
-- What is true of each inverter, and what this device is doing about one,
-- are rows on sqlpipe keyed by the module's MAC and this device's id. The
-- screen is drawn from them; only a step's place in its own sequence is
-- memory.

local S = require("state")
local decide = require("decide")
local clock = require("clock")
local facts = require("facts")

local M = {}

local SHEET = "inverterWifi"
local OPEN = "inverterwifi.open"
local DONE = "inverterwifi.done"
local START = "inverterwifi.start"
local STOP = "inverterwifi.stop"
local RETRY_HOME = "inverterwifi.home"
local CHECK_PREFIX = "inverterwifi.check."

-- The module in setup mode, as GoodWe documents it.
local AP_PREFIX = "Solar-WiFi"
local AP_ADDRESSES = { "10.10.100.253", "10.10.100.254" }
local AP_NET = "10.10.100."

local JOIN_SECONDS = 90
local REPLY_SECONDS = 3
-- How long, and how often, the home network is asked whether the module
-- has arrived. A module takes under a minute to restart and join.
local CONFIRM_SECONDS = 180
local CONFIRM_EVERY = 5

local STEP_WORDS: { [string]: string } = {
	credential = "Getting the home network from the Mac…",
	joining = "Choose the inverter’s “Solar-WiFi” network when Android offers it…",
	identifying = "Asking the module who it is…",
	sending = "Sending the home network…",
	checking = "Checking what the module stored…",
	restarting = "Restarting the module…",
	confirming = "Waiting for the inverter on the home network…",
}

local open = false
-- The home network's name, or why the Mac did not give it.
local home: { ssid: string?, problem: string?, asking: boolean } = { asking = false }
local STOPPED_BY_CLOSE = "Setup stopped when its screen was closed. Running it again is safe."
-- The run in progress: a token no later callback of an abandoned run matches.
local run: any = nil
local tables = "new"

local function pad_id(): string
	return if type(S.pad_id) == "string" and S.pad_id ~= "" then S.pad_id else "this"
end

-- MARK: Rows

local function exec(sql: string, args: { any })
	if tables ~= "ready" then return end
	local ok, why = facts.exec(sql, args)
	if not ok and host.event then
		host.event("client.error", "inverter wifi: " .. tostring(why), {})
	end
end

local function query(sql: string, args: { any }): { any }
	if tables ~= "ready" then return {} end
	return facts.query(sql, args) or {}
end

-- What this device is doing, as a row; memory holds it too so a host
-- without device tables still shows the run.
local setup: any = nil

local function note(step: string, outcome: string?, reason: string?, mac: string?)
	local at = clock.wall_ms()
	setup = {
		mac = mac or (if setup then setup.mac else "") or "",
		step = step, outcome = outcome or "", reason = reason or "", at = at,
	}
	exec(
		[[INSERT INTO inverter_setup (pad_id, mac, step, outcome, reason, at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(pad_id) DO UPDATE SET mac = excluded.mac, step = excluded.step,
			outcome = excluded.outcome, reason = excluded.reason, at = excluded.at]],
		{ pad_id(), setup.mac, setup.step, setup.outcome, setup.reason, at }
	)
	host.invalidate()
end

local known: { [string]: any } = {}

local function module_row(mac: string, fields: { [string]: any })
	local row = known[mac] or { mac = mac, name = "", home_ssid = "", sent_at = 0, seen_at = 0, address = "" }
	for k, v in fields do
		row[k] = v
	end
	known[mac] = row
	exec(
		[[INSERT INTO inverter_module (mac, name, home_ssid, sent_at, seen_at, address) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(mac) DO UPDATE SET name = excluded.name, home_ssid = excluded.home_ssid,
			sent_at = excluded.sent_at, seen_at = excluded.seen_at, address = excluded.address]],
		{ row.mac, row.name, row.home_ssid, row.sent_at, row.seen_at, row.address }
	)
end

local confirm: (mac: string, token: any) -> ()

local function read_rows()
	for _, row in query("SELECT mac, name, home_ssid, sent_at, seen_at, address FROM inverter_module", {}) do
		known[row.mac] = row
	end
	local mine = query("SELECT mac, step, outcome, reason, at FROM inverter_setup WHERE pad_id = ?", { pad_id() })[1]
	if mine and not run then
		setup = mine
		if mine.outcome == "" then
			-- A run that an update or a restart cut off. Past the restart the
			-- module has what it needs, and only the wait is left to pick up.
			if mine.step == "confirming" and mine.mac ~= "" then
				run = { mac = mine.mac }
				confirm(mine.mac, run)
			else
				note(mine.step, "failed", "The app restarted during setup. Run it again: starting over is safe.")
			end
		end
	end
	host.invalidate()
end

-- The tables are facts.luau's: the host keeps the list of tables a bundle
-- may write from the last declaration it was given, so a bundle declares
-- once. A module declaring its own shut every other table (2026-12-19).
local function declare()
	if tables ~= "new" then return end
	tables = "asking"
	facts.on_restored(read_rows)
	facts.when_ready(function()
		tables = "ready"
		read_rows()
	end)
end

-- MARK: A run

local function live(token: any): boolean
	return run == token
end

local function finish(token: any, outcome: string, reason: string?)
	if not live(token) then return end
	run = nil
	local h: any = host
	h.wifi_leave()
	note(setup.step, outcome, reason)
end

local function fail(token: any, reason: string)
	finish(token, "failed", reason)
end

-- One question or setting and the host's answer to it: {ok = true} with
-- what it says, {refused = words} from the module, or {error = word}. A
-- setting may be sent twice: saying the same thing again changes nothing.
local function command(token: any, to: string, ask: string, done: (ok: boolean, res: any) -> (), tries: number?)
	local h: any = host
	h.wifi_module({ to = to, ask = ask, timeout = REPLY_SECONDS }, function(res: any)
		if not live(token) then return end
		if type(res) ~= "table" then
			done(false, {})
		elseif (tries or 1) < 2 and res.error == "timeout" then
			command(token, to, ask, done, 2)
		else
			done(res.ok == true, res)
		end
	end)
end

local function said(what: string, res: any): string
	if type(res.refused) == "string" then return "It refused " .. what .. " (" .. res.refused .. ")." end
	if res.error == "no credential" then return "This device no longer holds the home network’s passphrase." end
	if res.error == nil or res.error == "timeout" then return "It did not answer " .. what .. "." end
	return "It could not be asked " .. what .. " (" .. tostring(res.error) .. ")."
end

confirm = function(mac: string, token: any)
	local started = clock.wall_ms()
	note("confirming", nil, nil, mac)
	local h: any = host
	local function ask()
		if not live(token) then return end
		h.wifi_find({ timeout = REPLY_SECONDS }, function(res: any)
			if not live(token) then return end
			local row = known[mac]
			for _, who in (if type(res) == "table" and type(res.found) == "table" then res.found else {}) do
				-- On the home network the module answers from an address there,
				-- never from its own network's.
				if type(who.address) == "string" and string.sub(who.address, 1, #AP_NET) ~= AP_NET
					and (who.mac == mac or (row and row.name ~= "" and who.name == row.name)) then
					module_row(mac, { seen_at = clock.choice_ms(), address = who.address })
					finish(token, "done")
					return
				end
			end
			if clock.wall_ms() - started >= CONFIRM_SECONDS * 1000 then
				local why = if type(res) == "table" and res.error == "no wifi"
					then "This device is not on the home Wi-Fi, so it cannot see whether the inverter joined. Join it and check again."
					else "The module took the network and restarted, but has not appeared on the home network. If its Wi-Fi light is steady, check again; if it blinks twice, the network name or passphrase is not what the router expects."
				finish(token, "unconfirmed", why)
				return
			end
			host.after(CONFIRM_EVERY, ask)
		end)
	end
	ask()
end

local function configure(token: any, to: string, who: any)
	local h: any = host
	local ssid: string = home.ssid :: string
	local nothing = " Nothing on the inverter was changed."
	note("sending", nil, nil, who.mac)
	h.wifi_module({ to = to, ask = "open" }, function(_res: any)
		if not live(token) then return end
		-- A question first: nothing is written to a module that does not
		-- answer in command mode.
		command(token, to, "ssid", function(ok, res)
			if not ok then
				fail(token, "The module answered the search but not setup commands. " .. said("the question", res) .. nothing
					.. " Set it up from its own page instead: join its Wi-Fi and open 10.10.100.253.")
				return
			end
			command(token, to, "set_ssid", function(ok2, res2)
				if not ok2 then
					fail(token, said("the network name", res2) .. nothing)
					return
				end
				command(token, to, "set_key", function(ok3, res3)
					if not ok3 then
						fail(token, said("the passphrase", res3) .. " It holds the new network name but not the passphrase, and has not been restarted. Run the setup again.")
						return
					end
					local function check()
						note("checking")
						command(token, to, "ssid", function(ok4, kept_ssid)
							command(token, to, "check_key", function(ok5, kept_key)
								if not (ok4 and kept_ssid.matches == true) then
									fail(token, "The module did not store the network name as sent. It has not been restarted; what it holds would take effect if it were. Run the setup again.")
								elseif not (ok5 and kept_key.matches == true) then
									fail(token, "The module did not store the passphrase as sent: it may not take one of its characters. It has not been restarted; what it holds would take effect if it were.")
								else
									note("restarting")
									module_row(who.mac, { home_ssid = ssid, sent_at = clock.choice_ms(), seen_at = 0, address = "" })
									-- A restarting module may not get its answer out.
									command(token, to, "restart", function(_ok6, _res6)
										h.wifi_leave()
										confirm(who.mac, token)
									end, 2)
								end
							end)
						end)
					end
					-- The module joins a router only with its station side on.
					-- Its own network stays, as GoodWe leaves it.
					command(token, to, "mode", function(ok4, res4)
						if ok4 and res4.mode == "AP" then
							command(token, to, "set_mode", function(_ok5, _res5) check() end)
						else
							check()
						end
					end)
				end)
			end)
		end)
	end)
end

local function identify(token: any, gateway: string)
	note("identifying")
	local targets: { string } = {}
	local seen: { [string]: boolean } = {}
	for _, address in { gateway, AP_ADDRESSES[1], AP_ADDRESSES[2] } do
		if address ~= "" and not seen[address] then
			seen[address] = true
			table.insert(targets, address)
		end
	end
	local h: any = host
	local function try(i: number, round: number)
		if not live(token) then return end
		if i > #targets then
			if round < 2 then
				try(1, round + 1)
			else
				fail(token, "Joined the inverter’s Wi-Fi, but its module did not answer. Nothing on the inverter was changed. Hold its reset button again and retry.")
			end
			return
		end
		h.wifi_module({ to = targets[i], ask = "search", timeout = 2 }, function(res: any)
			if not live(token) then return end
			local who = if type(res) == "table" then res.found else nil
			if who then
				module_row(who.mac, { name = who.name })
				configure(token, targets[i], who)
			elseif type(res) == "table" and res.error == "not joined" then
				fail(token, "The inverter’s Wi-Fi dropped before its module answered. Nothing on the inverter was changed. Stay near it and retry.")
			else
				try(i + 1, round)
			end
		end)
	end
	try(1, 1)
end

-- What the Mac said, when it did not give the network.
local function refused(res: any): string
	return if type(res) == "table" and type(res.problem) == "string" then res.problem else "The Mac did not give the home network."
end

-- The name alone, for the screen: the passphrase is fetched when a setup starts.
local function ask_network()
	local h: any = host
	if home.asking then return end
	home.asking = true
	home.problem = nil
	h.wifi_network(function(res: any)
		home.asking = false
		if type(res) == "table" and type(res.ssid) == "string" and res.ssid ~= "" then
			home.ssid = res.ssid
		else
			home.ssid = nil
			home.problem = refused(res)
		end
		host.invalidate()
	end)
end

local function start()
	if run then return end
	local token = {}
	run = token
	setup = nil
	note("credential", nil, nil, "")
	-- Asked afresh for every inverter: the host forgets the passphrase each
	-- time it leaves a module's network.
	local h: any = host
	h.wifi_credential(function(res: any)
		if not live(token) then return end
		if type(res) ~= "table" or type(res.ssid) ~= "string" or res.ssid == "" then
			home.ssid = nil
			home.problem = refused(res)
			fail(token, home.problem :: string)
			return
		end
		home.ssid = res.ssid
		note("joining")
		h.wifi_join({ prefix = AP_PREFIX, timeout = JOIN_SECONDS }, function(res: any)
			if not live(token) then return end
			if type(res) == "table" and res.joined == true then
				identify(token, if type(res.gateway) == "string" then res.gateway else "")
			else
				-- An inverter whose own network has had its passphrase changed
				-- refuses the join until the reset puts the default back (seen
				-- on both of the owner's, 2026-12-19).
				fail(token, "No inverter Wi-Fi was joined. Hold the inverter’s Wi-Fi reset button for about five seconds, until its light changes: that also puts its own network’s passphrase back to the one this uses. Stay within a few metres. If Android lists two networks, choose the one whose name ends like the serial number on the inverter you reset.")
			end
		end)
	end)
end

-- MARK: The screen

function M.available(): boolean
	local h: any = host
	-- A host without wifi_module is one that sent the passphrase wherever it
	-- was told to, and one without wifi_module_key does not know the module's
	-- own: neither gets a setup screen until it is updated.
	return S.can("local_wifi") and S.can("wifi_module_key") and h.wifi_module ~= nil
end

function M.is_open(): boolean
	return open
end

-- Closing the screen gives back the module's network and the passphrase. A
-- run that still needs them stops and says so; once the module has been
-- restarted there is nothing left to hold, and the wait goes on.
function M.close()
	open = false
	if run and setup and setup.step ~= "confirming" then
		finish(run, "failed", STOPPED_BY_CLOSE)
	elseif not run then
		local h: any = host
		if h.wifi_leave then h.wifi_leave() end
	end
end

-- This device was unpaired: nothing fetched under that pairing is kept.
function M.unpaired()
	run = nil
	open = false
	home.ssid, home.problem = nil, nil
	local h: any = host
	if h.wifi_leave then h.wifi_leave() end
end

-- The row Settings shows to get here.
function M.settings_section(): any?
	if not M.available() then return nil end
	return {
		type = "section",
		header = "Inverters",
		children = { { type = "button", id = OPEN, title = "Put the inverters back on Wi-Fi…" } },
	}
end

function M.action(id: string, _value: any): boolean
	if id == OPEN then
		open = true
		declare()
		if tables == "ready" then read_rows() end
		if not run then ask_network() end
		return true
	elseif id == DONE or id == SHEET .. ".dismiss" then
		M.close()
		return true
	elseif id == START then
		start()
		return true
	elseif id == STOP then
		if run then
			local stopped_at = setup and setup.step
			local token = run
			if stopped_at == "confirming" then
				finish(token, "unconfirmed", "Stopped waiting. The module was restarted with the home network; check again to see whether it joined.")
			else
				finish(token, "failed", "Stopped. If the module had already taken the network name, running the setup again is safe.")
			end
		end
		return true
	elseif id == RETRY_HOME then
		ask_network()
		return true
	elseif string.sub(id, 1, #CHECK_PREFIX) == CHECK_PREFIX then
		local mac = string.sub(id, #CHECK_PREFIX + 1)
		if not run and known[mac] then
			run = {}
			confirm(mac, run)
		end
		return true
	end
	return false
end

-- The inverter as the owner knows it: the serial's last eight characters,
-- which its network's name ends with and its label shows.
local function called(row: any): string
	if #row.name > #AP_PREFIX and string.sub(row.name, 1, #AP_PREFIX) == AP_PREFIX then
		return "Inverter …" .. string.sub(row.name, #AP_PREFIX + 1)
	end
	return if row.name ~= "" then row.name else "Inverter " .. string.sub(row.mac, -6)
end

-- A setup under way with its screen closed (waiting for the inverter to come
-- back), for the list of what is active (active.luau).
function M.active(): { any }
	if not run or not setup then return {} end
	return { {
		key = "setup",
		text = if setup.mac ~= "" and known[setup.mac] then called(known[setup.mac]) .. " Wi-Fi setup" else "Inverter Wi-Fi setup",
		detail = STEP_WORDS[setup.step] or setup.step,
		stop = function()
			M.action(STOP, nil)
		end,
	} }
end

local function inverter_rows(): { any }
	local rows: { any } = {}
	local order: { any } = {}
	for _, row in known do
		table.insert(order, row)
	end
	table.sort(order, function(a, b) return a.mac < b.mac end)
	for _, row in order do
		local waiting = run ~= nil and setup ~= nil and setup.mac == row.mac
		if row.seen_at > 0 and row.seen_at >= row.sent_at then
			table.insert(rows, {
				type = "label", id = "inverterSeen." .. row.mac, icon = "done",
				title = called(row) .. " is on “" .. row.home_ssid .. "” at " .. row.address,
			})
		elseif row.sent_at > 0 and not waiting then
			table.insert(rows, {
				type = "text", id = "inverterUnseen." .. row.mac, color = "secondary",
				text = called(row) .. " was given “" .. row.home_ssid .. "” but has not been seen there.",
			})
			table.insert(rows, { type = "button", id = CHECK_PREFIX .. row.mac, title = "Check " .. called(row) .. " again", style = "bordered" })
		end
	end
	return rows
end

function M.sheet(): any?
	if not open then return nil end
	local sections: { any } = {}
	local found = inverter_rows()
	if #found > 0 then
		table.insert(sections, { type = "section", header = "Inverters", children = found })
	end
	local body: { any } = {}
	if run and setup then
		local who = if setup.mac ~= "" and known[setup.mac] then called(known[setup.mac]) .. ": " else ""
		table.insert(body, { type = "progress", id = "inverterStep", title = who .. (STEP_WORDS[setup.step] or setup.step) })
		table.insert(body, decide.row({ { type = "button", id = STOP, title = "Stop", role = "destructive", style = "bordered" } }))
	else
		if setup and setup.outcome ~= "" and setup.outcome ~= "done" and setup.reason ~= "" then
			table.insert(body, { type = "text", id = "inverterProblem", text = setup.reason, color = "red" })
		end
		if home.problem then
			table.insert(body, { type = "text", id = "inverterHomeProblem", text = home.problem, color = "red" })
			table.insert(body, { type = "button", id = RETRY_HOME, title = "Ask the Mac again", style = "bordered" })
		elseif not home.ssid then
			table.insert(body, { type = "progress", id = "inverterHome", title = "Getting the home network from the Mac…" })
		else
			table.insert(body, {
				type = "text", id = "inverterHow",
				text = "At the inverter, hold its Wi-Fi reset button for about five seconds, until the Wi-Fi light changes. Then tap below and choose the “Solar-WiFi” network Android offers; its name ends like the serial number on the inverter’s label. It will be set to join “" .. (home.ssid :: string) .. "”.",
			})
			table.insert(body, {
				type = "button", id = START, style = "prominent",
				title = if #found > 0 or (setup and setup.outcome ~= "") then "Set up an inverter" else "Set up the first inverter",
			})
		end
	end
	table.insert(sections, { type = "section", header = "Set up", children = body })
	return {
		id = SHEET,
		node = {
			type = "navigation",
			title = "Inverter Wi-Fi",
			trailing = { { type = "button", id = DONE, title = "Done" } },
			children = { { type = "form", children = sections } },
		},
	}
end

-- What the tests read: the run's row as memory has it.
function M.state(): any
	return { setup = setup, running = run ~= nil, home = home, known = known }
end

-- A host that reloaded this module mid-run still holds the module's network.
do
	local h: any = host
	if h.wifi_leave then pcall(h.wifi_leave) end
	if host.after then
		host.after(0, function()
			if M.available() then declare() end
		end)
	end
end

return M
