--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Car mode (🎯T1485). On only while the phone is charging wirelessly AND
-- is connected over Bluetooth to one of the owner's cars, matched by its
-- hardware address. Charging alone does not count, nor does any other
-- Bluetooth device. It ends when either ends, after a grace period, so a
-- bump off the charging pad does not flip modes.
--
-- While it is on the screen shows nothing to read and nothing to tap,
-- only whether Jevons is listening, thinking or speaking. "Hey Jevons"
-- (ears.luau) or the steering wheel's or a headset's media button starts
-- a turn; replies are spoken, first paragraph only, as they are for any
-- dictated turn. The phone is kept awake, every reply that arrives is
-- said (backlog "all"), and after a long absence only the newest few
-- are, so replies do not pile up.
--
-- Which paired devices are the owner's cars:
--   a car stereo (Bluetooth device class car audio) is one by itself;
--   any other device, a hands-free kit included (headsets and
--   speakerphones say they are one), only when the owner says so: switched
--   on in Settings, or named on a list given on the launch environment
--   (jevons-env://cars, as a pairing code arrives; kept in the keystore,
--   it stands instead of the car stereo rule);
--   what the owner switched in Settings, on any of their devices, stands
--   over both.
-- The Settings choice is a fact on sqlpipe (car_flag here, car_shared
-- from the service: the latest of each device's). A hardware address stays
-- on the phone and is never logged: a choice travels as this device's keyed
-- hash of it (host.keyed_hash, the key kept on the device) and the name the
-- device broadcasts. This phone matches its own choices by that id and the
-- other devices' by the name.
--
-- Audio focus: Jevons takes it only while it speaks, so music ducks
-- under a reply. Something that only asks it to duck (a navigation
-- prompt) is heard over it and the reply goes on. Something that asks for
-- the sound itself (a call) stops the reply, which is said again from its
-- start a few seconds later, once.

local S = require("state")
local system = require("system")
local voice = require("voice")
local facts = require("facts")

local M = {}

local LOG = "client.voice"
-- How long car mode outlasts the end of either condition, in seconds.
local GRACE = 30
-- The most replies waiting to be said when they are all said.
local BACKLOG_CAP = 3
-- The keystore entry: the cars' addresses, one a line.
local KEY = "cars"
local ENV = "jevons-env://cars?"
local FRONT = "jevons://car"
local DEVICE_EXTRA = "android.bluetooth.device.extra.DEVICE"
local TOGGLE = "car.device."

local C: any = {
	-- The list given on the launch environment (upper case addresses), or
	-- nil when none was.
	listed = nil,
	-- The paired devices, by address: {name, broadcast, class}: the name the
	-- phone shows, the one the device itself sends, and its class's number.
	paired = {},
	-- This device's id for an address, once asked of the host.
	ids = {},
	-- The devices connected now, by address.
	connected = {},
	-- The owner's choices made here since the app started, by address:
	-- {counts, at}. The facts keep them; this stands when they cannot.
	marks = {},
	-- Settings' rows: the address each one's number stands for, and back.
	numbers = {},
	addresses = {},
	asked = false,
	watching = false,
	wireless = false,
	on = false,
	leaving = nil,
	hooked = false,
}

local function can(capability: string): boolean
	return type(system.has) == "function" and system.has(capability)
end

local function log(what: string, detail: any?)
	if host.event then
		host.event(LOG, what, detail or {})
	end
end

local function address(raw: any): string?
	if type(raw) ~= "string" then
		return nil
	end
	local a = string.upper((string.gsub(raw, "%s", "")))
	if string.match(a, "^%x%x:%x%x:%x%x:%x%x:%x%x:%x%x$") then
		return a
	end
	return nil
end

local function parse(text: any): { [string]: boolean }
	local set: { [string]: boolean } = {}
	if type(text) == "string" then
		for part in string.gmatch(text, "[^,\n]+") do
			local a = address(part)
			if a then
				set[a] = true
			end
		end
	end
	return set
end

-- BluetoothClass.Device AUDIO_VIDEO_CAR_AUDIO, and the audio/video major
-- class (the devices Settings offers).
local CAR_AUDIO = 0x0420
local AUDIO_VIDEO, MAJOR = 0x0400, 0x1f00

-- A name that can be shared and matched: none for a device without one, nor
-- for one that gives its address as its name.
local function shareable(name: any): string
	if type(name) ~= "string" then
		return ""
	end
	local pair = "%x%x[:%-_]"
	if string.find(name, pair .. pair .. pair .. pair .. pair .. "%x%x")
		or string.find(name, string.rep("%x", 12)) then
		return ""
	end
	return name
end

local function note_device(d: any)
	local a = type(d) == "table" and address(d.address)
	if not a then
		return
	end
	-- What this telling leaves out stands as it was (a connect event may
	-- carry no name).
	local was = C.paired[a]
	local class = type(d.class) == "table" and tonumber(d.class.device_value) or (was and was.class) or -1
	local name = d.alias or d.name
	if type(name) ~= "string" or name == "" then
		name = if was then was.name else "A device with no name"
	end
	local broadcast = shareable(d.name or d.alias)
	if broadcast == "" and was then
		broadcast = was.broadcast
	end
	C.paired[a] = { name = name, broadcast = broadcast, class = class }
end

-- The paired list, as the host reads it now.
local function learn(bonded: any)
	if type(bonded) ~= "table" then
		return
	end
	C.paired = {}
	for _, d in bonded do
		note_device(d)
	end
end

-- This device's id for an address: nil on a host that cannot make one, whose
-- choices are then neither kept nor shared.
local function id_of(a: string): string?
	local known = C.ids[a]
	local h: any = host
	if known or not h.keyed_hash then
		return known
	end
	local ok, hash = pcall(h.keyed_hash, a)
	if ok and type(hash) == "string" and #hash == 64 then
		C.ids[a] = hash
		return hash
	end
	return nil
end

-- An earlier bundle kept each choice by address (car_mark): moved to car_flag
-- under this device's id, and the old row deleted, so that no address stays
-- on sqlpipe. A row that cannot be moved yet is tried again next time.
local function migrate()
	local rows = facts.query("SELECT address, counts, at FROM car_mark", {})
	for _, row in rows or {} do
		local a = type(row) == "table" and address(row.address)
		local id = if a then id_of(a) else nil
		if a and id then
			local d = C.paired[a]
			local moved = facts.exec(
				[[INSERT INTO car_flag (id, name, counts, at) VALUES (?, ?, ?, ?)
					ON CONFLICT(id) DO UPDATE SET name = excluded.name, counts = excluded.counts, at = excluded.at
					WHERE excluded.at >= car_flag.at]],
				{ id, if d then d.broadcast else "", row.counts, row.at }
			)
			if moved then
				facts.exec("DELETE FROM car_mark WHERE address = ?", { row.address })
			end
		end
	end
end

-- Every choice told of: what this device wrote and what the service brought
-- from the others.
local function told(): { any }
	local out: { any } = {}
	local function rows(list: any)
		if type(list) ~= "table" then
			return
		end
		for _, row in list do
			if type(row) == "table" and type(row.id) == "string" then
				table.insert(out, { id = row.id, name = row.name, counts = row.counts == 1, at = tonumber(row.at) or 0 })
			end
		end
	end
	rows(facts.query("SELECT id, name, counts, at FROM car_flag", {}))
	local h: any = host
	if h.chat_query then
		-- An older service has no such table: nothing from other devices.
		local ok, from_service = pcall(h.chat_query, "SELECT id, name, counts, at FROM car_shared", {})
		if ok then
			rows(from_service)
		end
	end
	return out
end

-- The owner's choices for this phone's devices, by address: the latest said
-- of each, by this device's id for it or, from another device, by its name.
local function choices(): { [string]: boolean }
	local here: { [string]: boolean } = {}
	for a in C.paired do
		here[a] = true
	end
	for a in C.connected do
		here[a] = true
	end
	for a in C.marks do
		here[a] = true
	end
	-- A choice under the id of one of these is that device's alone, whatever
	-- another of them is called.
	local mine: { [string]: boolean } = {}
	for a in here do
		local id = id_of(a)
		if id then
			mine[id] = true
		end
	end
	local rows = told()
	local chosen: { [string]: boolean } = {}
	for a in here do
		local id = id_of(a)
		local d = C.paired[a]
		local name = if d then d.broadcast else ""
		local latest: number? = nil
		local function take(yes: boolean, at: number)
			if latest == nil or at >= latest then
				latest, chosen[a] = at, yes
			end
		end
		for _, row in rows do
			if (id ~= nil and row.id == id) or (name ~= "" and row.name == name and not mine[row.id]) then
				take(row.counts, row.at)
			end
		end
		local mark = C.marks[a]
		if mark then
			take(mark.counts, mark.at)
		end
	end
	return chosen
end

local function counts(a: string, chosen: { [string]: boolean }): boolean
	if chosen[a] ~= nil then
		return chosen[a]
	end
	if C.listed then
		return C.listed[a] == true
	end
	local d = C.paired[a]
	return d ~= nil and d.class == CAR_AUDIO
end

local function phase(): string
	return if type(voice.phase) == "function" then voice.phase() else "idle"
end

local function focus(on: boolean)
	if S.background_audio or not can("audio_session") or not host.audio_session then
		return
	end
	if on then
		pcall(host.audio_session, { focus = "gain_transient_may_duck", usage = "assistant", content_type = "speech" })
	else
		pcall(host.audio_session, { focus = "none" })
	end
end

local function enter()
	S.in_car = true
	C.on = true
	system.keep_awake(true)
	voice.set_backlog("all")
	S.voice_backlog_cap = BACKLOG_CAP
	if host.media_session and not S.background_audio then
		-- So the steering wheel's and a headset's buttons reach this app.
		pcall(host.media_session, {
			title = S.app_name or "Jevons",
			state = "STATE_PAUSED",
			actions = { "ACTION_PLAY", "ACTION_PAUSE", "ACTION_PLAY_PAUSE" },
		})
	end
	if S.lifecycle ~= "active" and can("open") then
		-- The mode began with the app behind: it comes to the front.
		local target: any = FRONT
		if S.platform == "android" then
			target = { action = "android.intent.action.VIEW", data = FRONT, flags = { "activity_new_task" } }
		end
		pcall(host.open, target)
	end
	log("car mode on", { plugged = S.power and S.power.plugged })
	host.invalidate()
end

local function leave(why: string)
	C.on = false
	S.in_car = false
	system.keep_awake(false)
	voice.set_backlog("recent")
	S.voice_backlog_cap = nil
	if host.media_session and not S.background_audio then
		pcall(host.media_session, nil)
	end
	focus(false)
	log("car mode off", { why = why })
	host.invalidate()
end

local function car_connected(): boolean
	if next(C.connected) == nil then
		return false
	end
	local chosen = choices()
	for a in C.connected do
		if counts(a, chosen) then
			return true
		end
	end
	return false
end

-- The owner's choices are still on their way: nothing enters the mode on a
-- guess that they may forbid. (A device that cannot keep them goes by the
-- rest of the rule.)
local function unread(): boolean
	return not facts.ready() and not facts.unsupported() and facts.problem() == nil
end

local function evaluate()
	if unread() then
		facts.when_ready(evaluate)
		return
	end
	local connected = car_connected()
	if S.car_connected ~= connected or C.last_wireless ~= C.wireless then
		log("car inputs", { wireless = C.wireless == true, car_connected = connected })
		C.last_wireless = C.wireless
	end
	S.car_connected = connected
	if C.wireless and S.car_connected then
		if C.leaving then
			host.cancel(C.leaving)
			C.leaving = nil
		end
		if not C.on then
			enter()
		end
	elseif C.on and not C.leaving then
		local why = if C.wireless then "the car's Bluetooth ended" else "wireless charging ended"
		C.leaving = host.after(GRACE, function()
			C.leaving = nil
			if C.on and not (C.wireless and car_connected()) then
				leave(why)
			end
		end)
	end
end

-- Who is connected now, from the host's own reading (not only the
-- events since this bundle loaded).
local function read_connections()
	system.bluetooth(function(found: any)
		learn(type(found) == "table" and found.bonded)
		local now: { [string]: boolean } = {}
		local connected = type(found) == "table" and found.connected
		if type(connected) == "table" then
			for _, devices in connected do
				if type(devices) == "table" then
					for _, d in devices do
						local a = type(d) == "table" and address(d.address)
						if a then
							now[a] = true
						end
					end
				end
			end
		end
		C.connected = now
		-- The names are read now, so an earlier bundle's choices can be moved.
		facts.when_ready(migrate)
		evaluate()
	end)
end

local function device_of(ev: any): (string?, any)
	local extras = type(ev) == "table" and type(ev.data) == "table" and ev.data.extras
	local d = type(extras) == "table" and extras[DEVICE_EXTRA]
	if type(d) == "table" then
		return address(d.address), d
	end
	return nil, nil
end

local function watch()
	if C.watching or not can("bluetooth") then
		return
	end
	C.watching = true
	system.on("bluetooth_connected", function(ev: any)
		local a, d = device_of(ev)
		if a then
			if type(d) == "table" and d.bond_state == "bonded" then
				-- A device paired since the list was read.
				note_device(d)
			end
			C.connected[a] = true
			evaluate()
		end
		return false
	end)
	system.on("bluetooth_disconnected", function(ev: any)
		local a = device_of(ev)
		if a and C.connected[a] then
			C.connected[a] = nil
			evaluate()
		end
		return false
	end)
	system.on("media_button", function(ev: any)
		if S.background_audio then
			if ev.name == "pause" or ev.name == "stop" then
				voice.on_audio_session("end")
			end
			return true
		end
		if not C.on then
			return false
		end
		-- The button is the microphone: it starts a turn, or sends the one
		-- under way.
		if phase() == "listening" then
			voice.action("voice.talk")
		else
			voice.talk("")
		end
		return true
	end)
	system.on("audio_interrupted", function(ev: any)
		local change = type(ev) == "table" and type(ev.data) == "table" and string.lower(tostring(ev.data.change or "")) or ""
		if C.on and phase() == "speaking" and string.find(change, "loss", 1, true)
			and not string.find(change, "duck", 1, true) then
			-- Something else asked for the audio itself (a duck asks only to
			-- be heard over it): it is heard, not Jevons. The reply stays
			-- owed and is said again after it.
			voice.yield("another app took the sound in the car")
		end
		return false
	end)
	read_connections()
end

local function hook()
	if C.hooked then
		return
	end
	C.hooked = true
	-- The audio is asked for only while a reply is said.
	(voice :: any).on_phase = function(now: string)
		if C.on and not S.background_audio then
			focus(now == "speaking")
			host.invalidate()
		end
	end
end

-- Reads the given list from the keystore, once, and starts watching.
function M.start()
	hook()
	if type(host.power) == "function" then
		-- What the phone sits on now: app.on_power tells only of changes.
		local ok, now = pcall(host.power)
		if ok and type(now) == "table" then
			C.wireless = now.plugged == "wireless"
		end
	end
	if C.asked or not host.keychain_get or not can("bluetooth") then
		return
	end
	C.asked = true
	host.keychain_get(KEY, function(r: any)
		local given = parse(type(r) == "table" and r.value)
		C.listed = if next(given) ~= nil then given else nil
		watch()
	end)
end

-- The launch environment brought the cars (jevons-env://cars?addresses=
-- a,b), or the mode asked for the front (jevons://car). True when the
-- URL was this module's. Only how many arrived is ever logged.
function M.open_url(url: string): boolean
	if url == FRONT then
		return true
	end
	if string.sub(url, 1, #ENV) ~= ENV then
		return false
	end
	local list = string.match(url, "addresses=([^&]*)") or ""
	list = string.gsub(list, "%%(%x%x)", function(h: string): string
		return string.char(tonumber(h, 16) :: number)
	end)
	local given = parse(list)
	local lines = {}
	for a in given do
		table.insert(lines, a)
	end
	table.sort(lines)
	C.listed = if #lines > 0 then given else nil
	C.asked = true
	if host.keychain_set then
		host.keychain_set(KEY, table.concat(lines, "\n"), function(_r: any) end)
	end
	log("cars learned", { count = #lines })
	if C.watching then
		read_connections()
	else
		hook()
		watch()
	end
	evaluate()
	return true
end

-- app.on_power: what the phone is plugged into.
function M.on_power(state: any)
	C.wireless = type(state) == "table" and state.plugged == "wireless"
	evaluate()
end

function M.on(): boolean
	return C.on == true
end

-- Settings: a switch for each paired audio device, by the name the phone
-- shows for it: whether it is one of the owner's cars. nil where there is
-- no car mode (no Bluetooth facts on this host).
function M.section(): any?
	if not can("bluetooth") or not C.watching then
		return nil
	end
	local chosen = choices()
	local shown: { string } = {}
	for a, d in C.paired do
		if bit32.band(math.max(d.class, 0), MAJOR) == AUDIO_VIDEO or counts(a, chosen) or chosen[a] ~= nil then
			table.insert(shown, a)
		end
	end
	table.sort(shown, function(x: string, y: string): boolean
		local m, n = C.paired[x].name, C.paired[y].name
		return if m == n then x < y else m < n
	end)
	local children: { any } = {}
	for _, a in shown do
		-- The row is named by a number: an action's id is logged.
		local number = C.numbers[a]
		if not number then
			table.insert(C.addresses, a)
			number = #C.addresses
			C.numbers[a] = number
		end
		table.insert(children, { type = "toggle", id = TOGGLE .. tostring(number), title = C.paired[a].name, value = counts(a, chosen) })
	end
	if #children == 0 then
		table.insert(children, { type = "text", id = "car.none", text = "No audio device is paired with this phone.", max_width = "infinity", align = "leading" })
	end
	return {
		type = "section",
		header = "Car mode",
		footer = "A device that is switched on counts as your car. Car mode runs while the phone charges wirelessly and is connected to one, and the screen then shows only whether Jevons is listening, thinking or speaking.",
		children = children,
	}
end

-- A widget fired; true when it was one of Settings' car switches.
function M.action(id: string, value: any): boolean
	if string.sub(id, 1, #TOGGLE) ~= TOGGLE then
		return false
	end
	local a = C.addresses[tonumber(string.sub(id, #TOGGLE + 1)) or 0]
	if not a then
		return true
	end
	local yes = value == true
	C.marks[a] = { counts = yes, at = facts.now_ms() }
	local id = id_of(a)
	local d = C.paired[a]
	local ok = id ~= nil and facts.exec(
		[[INSERT INTO car_flag (id, name, counts, at) VALUES (?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET name = excluded.name, counts = excluded.counts, at = excluded.at]],
		{ id, if d then d.broadcast else "", if yes then 1 else 0, C.marks[a].at }
	)
	if not ok then
		S.show_toast("Could not save that choice: it lasts until the app restarts.", true)
	end
	log("car choice changed", { counts = yes })
	evaluate()
	return true
end

-- The whole screen while the mode is on: the one word, large. Nothing to
-- read, nothing to tap.
function M.screen(): any?
	if not C.on then
		return nil
	end
	local now = phase()
	local c = S.chat
	local word = "Hey Jevons"
	if now == "listening" then
		word = "Listening"
	elseif now == "speaking" then
		word = "Speaking"
	elseif c and c.voice and c.voice.sticky and c.voice.paused then
		word = "Hands-free paused: " .. c.voice.paused
	elseif c and c.voice and c.voice.ended then
		word = c.voice.ended
	elseif c ~= nil and (c.running == true or (type(voice.sending) == "function" and voice.sending())) then
		word = "Thinking"
	elseif S.not_listening then
		-- Always listen is off, or the host cannot listen: "Hey Jevons" is not
		-- heard, so it is not invited.
		word = "Not listening"
	elseif S.mic_elsewhere then
		-- A call or a dictation app has the microphone: "Hey Jevons" is not
		-- heard, so it is not invited.
		word = "Mic in use"
	end
	return {
		type = "vstack",
		id = "carMode",
		max_width = "infinity",
		max_height = "infinity",
		frame_align = "center",
		background = "background",
		children = {
			{
				type = "text",
				id = "car.status",
				text = word,
				font = { size = if #word > 16 then 28 else 64, weight = "bold" },
				color = if word == "Hey Jevons" or word == "Mic in use" or word == "Not listening" then "secondary" else "primary",
			},
		},
	}
end

return M
