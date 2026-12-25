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
-- only what Jevons is doing now, in one large word (the owner, 2026-12-25,
-- of a screen that said "Hands-free off: the owner said mic off" in its
-- place: "I don't need to be told what I said, and the message should be an
-- aside that fades away, while the current status takes centre stage
-- immediately"). What just happened is a small line under the word that
-- fades in a few seconds; it never repeats the owner's words or speaks of
-- them as someone else. "Hey Jevons"
-- (ears.luau) or the steering wheel's or a headset's media button starts
-- a turn; replies are spoken, first paragraph only, as they are for any
-- dictated turn. The phone is kept awake, every reply that arrives is
-- said, and after a long absence only the newest few
-- are, so replies do not pile up.
--
-- Which paired devices are the owner's cars:
--   a car stereo (Bluetooth device class car audio) is one by itself;
--   any other device, a hands-free kit included (headsets and
--   speakerphones say they are one), only when the owner says so: switched
--   on in Settings, or named on a list given on the launch environment
--   (jevons-env://cars, as a pairing code arrives; kept as this device's
--   keyed hashes of the addresses, in car_listed, it stands instead of the
--   car stereo rule);
--   what the owner switched in Settings, on any of their devices, stands
--   over both.
-- The Settings choice is a fact on sqlpipe (car_flag here, car_shared
-- from the service: the latest of each device's). A hardware address stays
-- on the phone and is never logged: a choice travels as this device's keyed
-- hash of it (host.keyed_hash, the key kept on the device) and the name the
-- device broadcasts. This phone matches its own choices by that id and the
-- other devices' by the name.
--
-- The owner can leave the mode while parked (a button on its screen, or
-- "exit car mode"), and go in by hand at any time (the car button beside
-- Settings, "Start car mode" in Settings, or "car mode"), a car connected
-- or not. That choice (C.override) holds until they change it. One made
-- with a car connected also ends when the car's Bluetooth connection ends
-- for good (GRACE); one made with none (the mode entered by hand) holds
-- until they leave it. It is a fact on this device's own database
-- (car_override: the choice, whether a car was there, when it was made and
-- when it lapses), so a bundle reload does not undo it; nothing of it is
-- kept anywhere else. A choice past OVERRIDE_LIFE is stale and ignored: it
-- was made on some earlier drive.
--
-- The button beside Settings is always there, dim while no car is
-- connected, so the owner can tell whether the car was found; M.detail says
-- why in words, in Settings. (Not on the car screen: why the mode is on is
-- not what Jevons is doing.)
--
-- Whether the owner is in a car is also a fact others can use (presence.md):
-- this phone writes its own row of it (presence_report: present while one of
-- the owner's cars is connected over Bluetooth, away once none has been for
-- GRACE), and the service keeps a card that needs the car asleep while every
-- phone says away. Nothing is polled for it: the row follows the connection
-- events this module already hears, and an unchanged state writes nothing.
--
-- "Things to check here": while the car screen is up and one or more cards
-- are for the car (the topic file's needs_presence), the screen says how
-- many, on one calm button under the state; a tap lists them, and "what's
-- here" has them said. Never any other card. `car/here` shows the same
-- with car mode off, to look at without driving.
--
-- Audio focus: Jevons takes it only while it speaks, so music ducks
-- under a reply. Something that only asks it to duck (a navigation
-- prompt) is heard over it and the reply goes on. Something that asks for
-- the sound itself (a call) stops the reply, which is said again from its
-- start a few seconds later, once.

local S = require("state")
local system = require("system")
local voice = require("voice")
local nowplaying = require("nowplaying")
local clock = require("clock")
local facts = require("facts")

local M = {}

local LOG = "client.voice"
-- How long car mode outlasts the end of either condition, in seconds.
local GRACE = 30
-- The most replies waiting to be said when they are all said.
local BACKLOG_CAP = 3
-- The keystore entries an earlier bundle kept (the cars' addresses, one a
-- line; the owner's choice). They are read once, moved to the device's
-- facts and deleted; no bundle writes them any more.
local KEY = "cars"
local ENV = "jevons-env://cars?"
local FRONT = "jevons://car"
local DEVICE_EXTRA = "android.bluetooth.device.extra.DEVICE"
local TOGGLE = "car.device."
local OVERRIDE_KEY = "car.override"
local LEAVE = "car.leave"
local ENTER = "car.enter"
-- How long an override lasts at most, in milliseconds.
local OVERRIDE_LIFE = 8 * 60 * 60 * 1000
-- How far past that a stored choice's end may sit before it is not believed
-- (a stamp is never earlier than the last one made, so it can run a little
-- ahead of the clock), in milliseconds.
local CLOCK_SLACK = 60 * 1000
-- The height of the button on the car mode's screen, and the space between
-- it and the status word, in points.
local BUTTON_HEIGHT = 56
local BUTTON_GAP = 56
-- An aside under the status word (what just happened): how long it is shown
-- in full, how long it then takes to go, and in how many steps, in seconds;
-- and the height kept for it, two lines of it, in points.
local ASIDE_HOLD = 4
local ASIDE_FADE = 1.2
local FADE_STEPS = 6
local ASIDE_HEIGHT = 56
local PREVIEW_NEXT = "car.preview.next"
local PREVIEW_CLOSE = "car.preview.close"
-- "Things to check here": the button that says how many cards are for the
-- car, and the way back from their list.
local CHECKS = "car.checks"
local CHECKS_BACK = "car.checks.back"
-- The most cards the list names (the rest are counted), and how long it
-- stays up untouched before the state has the screen again, in seconds.
local CHECKS_SHOWN = 4
local CHECKS_STAY = 30
-- How sure this phone is: that the owner is in a car while one of theirs
-- is connected, and that they are not while none is. The second is the
-- weaker: the phone may be at home, or its Bluetooth off, with the owner in
-- the car and another phone saying so, which then stands (presence.go,
-- resolvePresence: the surest claim holds).
local SURE_PRESENT = 0.9
local SURE_AWAY = 0.6
-- How long away makes the next time in the car an arrival and not a
-- reconnection (presence.md), in milliseconds.
local ARRIVAL_AWAY_MS = 10 * 60 * 1000
-- How faint the car button is while no car is connected.
local DIM = 0.38
-- The smallest target of a button in the bar (chat.luau's TOUCH_MIN).
local TOUCH_MIN = 48

local C: any = {
	-- The list given on the launch environment this run, or an earlier
	-- bundle's in the keystore (upper case addresses), or nil when none was.
	-- The facts keep it as ids (listed_ids); this stands for a host with no
	-- ids or facts.
	listed = nil,
	-- The ids of the listed cars, read from the facts.
	listed_ids = nil,
	-- A list of cars (a set of addresses, maybe empty) not yet written to the
	-- facts: it stands in memory (listed) until it is.
	new_list = nil,
	-- The keystore has been asked for an earlier bundle's entries, and held
	-- some.
	legacy_read = false,
	legacy_found = false,
	-- The facts have been read for override and listed_ids.
	facts_read = false,
	-- The owner's choice could not be written yet.
	unsaved = false,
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
	-- "off": the owner left the mode; "on": the owner asked for it, charging
	-- or not; nil: the usual rule.
	override = nil,
	override_at = 0,
	-- A car was connected when the choice was made.
	override_car = false,
	-- The host's reading of who is connected has arrived.
	read = false,
	dropping = nil,
	-- The aside on the car screen: {text, at}, the timer that fades it, and
	-- how hands-free had ended when it was last looked at.
	aside = nil,
	aside_timer = nil,
	ended_seen = nil,
	-- The step of the preview being shown (M.preview), or nil.
	preview = nil,
	-- The in-the-car preview is up (M.preview_here).
	here = false,
	-- Whether Bluetooth could be read when it last was (permission, adapter
	-- on); what this phone last wrote of the owner being in a car (the state
	-- and its signal), and the timer that says "away" once a car has been
	-- gone for GRACE.
	readable = false,
	reported = nil,
	report_timer = nil,
	-- The cards for the car as last read (checks): {key, until, list}; the
	-- list of them is open, and the timer that closes it.
	checks = nil,
	checking = false,
	checking_timer = nil,
}

-- The car button, by how it looks (M.button).
local buttons_made: { [string]: any } = {}

local open_checks: (on: boolean) -> ()
local checks: () -> { any }

local function sentence(s: string): string
	return string.upper(string.sub(s, 1, 1)) .. string.sub(s, 2)
end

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
-- from the others. The service's are read first and their times heard, so
-- that this device's own are judged against them: one of its own dated ahead
-- of what it can vouch for is dated again, as a choice made now, and kept
-- (facts.settle).
local STRAYS = { { "car_flag", "at" } }
local function told(): { any }
	local function rows(out: { any }, list: any): number
		local top = 0
		if type(list) ~= "table" then
			return top
		end
		for _, row in list do
			if type(row) == "table" and type(row.id) == "string" then
				local at = tonumber(row.at) or 0
				if at > top then
					top = at
				end
				table.insert(out, { id = row.id, name = row.name, counts = row.counts == 1, at = at })
			end
		end
		return top
	end
	local others: { any } = {}
	local h: any = host
	if h.chat_query then
		-- An older service has no such table: nothing from other devices.
		local ok, from_service = pcall(h.chat_query, "SELECT id, name, counts, at FROM car_shared", {})
		clock.replicated("car", if ok then rows(others, from_service) else 0)
	end
	facts.settle("car", STRAYS)
	-- This device's first, then the others': of two said at one time, the
	-- service's stands (choices, below).
	local out: { any } = {}
	clock.kept(rows(out, facts.query("SELECT id, name, counts, at FROM car_flag", {})))
	table.move(others, 1, #others, #out + 1, out)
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
	if C.listed or C.listed_ids then
		local id = id_of(a)
		return (C.listed ~= nil and C.listed[a] == true) or (id ~= nil and C.listed_ids ~= nil and C.listed_ids[id] == true)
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

-- Writes the owner's choice to this device's facts (a choice cleared is the
-- row deleted). False when it could not be: it stands in memory and is
-- written once it can be. A host with no facts keeps nothing, by design.
local function save_override(): boolean
	local ok: boolean
	if C.override then
		ok = facts.exec(
			[[INSERT INTO car_override (pk, choice, with_car, set_at, expires_at) VALUES (1, ?, ?, ?, ?)
				ON CONFLICT(pk) DO UPDATE SET choice = excluded.choice, with_car = excluded.with_car,
					set_at = excluded.set_at, expires_at = excluded.expires_at]],
			{ C.override, if C.override_car then 1 else 0, C.override_at, C.override_at + OVERRIDE_LIFE }
		)
	else
		ok = facts.exec("DELETE FROM car_override WHERE pk = 1", {})
	end
	C.unsaved = not ok and not facts.unsupported()
	return ok
end

local function set_override(v: string?)
	C.override = v
	C.override_at = if v then facts.now_ms() else 0
	C.override_car = v ~= nil and S.car_connected == true
	if not save_override() and C.unsaved then
		log("car override not kept yet", {})
	end
	log("car override", { override = v or "none" })
end

-- Makes the list of cars this device's own: each car as this device's keyed
-- hash of its address, upserted, and every other row deleted (no address is
-- ever written). False when it cannot be yet; the list stands in memory.
local function adopt_listed(given: { [string]: boolean }): boolean
	local ids: { [string]: boolean } = {}
	for a in given do
		local id = id_of(a)
		if not id then
			return false
		end
		ids[id] = true
	end
	local at = facts.now_ms()
	local marks: { string } = {}
	local args: { any } = {}
	for id in ids do
		if not facts.exec(
			[[INSERT INTO car_listed (id, at) VALUES (?, ?)
				ON CONFLICT(id) DO UPDATE SET at = excluded.at]],
			{ id, at }
		) then
			return false
		end
		table.insert(marks, "?")
		table.insert(args, id)
	end
	local sql = if #marks == 0 then "DELETE FROM car_listed" else "DELETE FROM car_listed WHERE id NOT IN (" .. table.concat(marks, ",") .. ")"
	if not facts.exec(sql, args) then
		return false
	end
	C.listed_ids = if next(ids) ~= nil then ids else nil
	C.listed = nil
	return true
end

local function write_list()
	if C.new_list ~= nil and facts.ready() and adopt_listed(C.new_list) then
		C.new_list = nil
	end
end

-- An earlier bundle kept the cars' addresses and the owner's choice in the
-- keystore. Once they are in the facts they are deleted there.
local function forget_legacy()
	if not host.keychain_delete then
		return
	end
	for _, name in { KEY, OVERRIDE_KEY } do
		host.keychain_delete(name, function(_r: any) end)
	end
	C.legacy_found = false
end

-- Reads this device's facts once they can be read: the owner's choice, if it
-- has not lapsed, and the listed cars. What was asked or told before they
-- could be read stands over what they hold.
local function read_facts()
	if C.facts_read or not facts.ready() then
		return
	end
	local rows = facts.query("SELECT choice, with_car, set_at, expires_at FROM car_override WHERE pk = 1", {})
	local listed = facts.query("SELECT id FROM car_listed", {})
	if rows == nil or listed == nil then
		return
	end
	C.facts_read = true
	local now = facts.now_ms()
	local row = rows[1]
	if C.unsaved then
		save_override()
	elseif type(row) == "table" then
		local choice, expires = row.choice, tonumber(row.expires_at) or 0
		if (choice == "off" or choice == "on") and now < expires and expires - now <= OVERRIDE_LIFE + CLOCK_SLACK then
			C.override, C.override_at, C.override_car = choice, tonumber(row.set_at) or now, row.with_car == 1
		else
			-- A choice from some earlier drive.
			facts.exec("DELETE FROM car_override WHERE pk = 1", {})
		end
	end
	local ids: { [string]: boolean } = {}
	for _, r in listed do
		if type(r) == "table" and type(r.id) == "string" then
			ids[r.id] = true
		end
	end
	C.listed_ids = if next(ids) ~= nil then ids else nil
	write_list()
	if C.legacy_found and C.new_list == nil and not C.unsaved then
		forget_legacy()
	end
end

-- Asks the keystore, once, for what an earlier bundle kept there, then goes
-- on. A list and a choice made since stand over it.
local function read_legacy(next_step: () -> ())
	if C.legacy_read or not host.keychain_get then
		C.legacy_read = true
		next_step()
		return
	end
	host.keychain_get(KEY, function(r: any)
		local given = parse(type(r) == "table" and r.value)
		if next(given) ~= nil then
			C.legacy_found = true
			if C.new_list == nil then
				C.new_list = given
				C.listed = given
			end
		end
		host.keychain_get(OVERRIDE_KEY, function(o: any)
			local value = type(o) == "table" and o.value
			local kind, at = string.match(type(value) == "string" and value or "", "^(%a+) (%d+)$")
			local when = tonumber(at)
			if (kind == "off" or kind == "on") and when and facts.now_ms() - when < OVERRIDE_LIFE then
				C.legacy_found = true
				if C.override == nil then
					-- The earlier bundle made it only with a car there.
					C.override, C.override_at, C.override_car = kind, when, true
					C.unsaved = true
				end
			end
			C.legacy_read = true
			next_step()
		end)
	end)
end

-- How much of the aside is left to see: all of it while it is read, then
-- less at each step.
local function aside_opacity(): number
	local a = C.aside
	if not a then
		return 0
	end
	local age = clock.uptime() - a.at
	if age < ASIDE_HOLD then
		return 1
	end
	local step = math.floor((age - ASIDE_HOLD) / (ASIDE_FADE / FADE_STEPS) + 1e-6) + 1
	return math.max(0, 1 - step / FADE_STEPS)
end

-- An aside: text, and when it was first shown (clock.uptime). Once it has
-- been read it goes, a step at a time: the hosts do not ease a change of
-- opacity themselves (PadViews.java shows it at once).
local function tick()
	C.aside_timer = nil
	local a = C.aside
	if not a then
		return
	end
	local age = clock.uptime() - a.at
	if aside_opacity() <= 0 then
		C.aside = nil
	else
		C.aside_timer = host.after(if age < ASIDE_HOLD then ASIDE_HOLD - age else ASIDE_FADE / FADE_STEPS, tick)
	end
	host.invalidate()
end

local function say(text: string?)
	if C.aside_timer then
		host.cancel(C.aside_timer)
		C.aside_timer = nil
	end
	C.aside = if text then { text = text, at = clock.uptime() } else nil
	if text then
		C.aside_timer = host.after(ASIDE_HOLD, tick)
	end
end

-- How hands-free last ended, as the turn has it now (nil while it is on, or
-- never was).
local function ended(): string?
	local c = S.chat
	return if c and c.voice and type(c.voice.ended) == "string" then c.voice.ended else nil
end

-- The screen starts with nothing to tell: how hands-free ended before now
-- is old news.
local function begin_screen()
	say(nil)
	C.ended_seen = ended()
end

local function enter()
	S.in_car = true
	C.on = true
	C.entered_at = clock.uptime()
	-- The screen is the mode's own now.
	C.preview = nil
	C.here = false
	open_checks(false)
	begin_screen()
	system.keep_awake(true)
	S.voice_backlog_cap = BACKLOG_CAP
	-- So the steering wheel's and a headset's buttons reach this app
	-- (nowplaying.luau holds the session while the mode is on).
	nowplaying.update()
	-- Hands-free opens the car's mic without a call (voice.luau car_mic).
	voice.car_changed()
	if S.lifecycle ~= "active" and can("open") then
		-- The mode began with the app behind: it comes to the front.
		local target: any = FRONT
		if S.platform == "android" then
			target = { action = "android.intent.action.VIEW", data = FRONT, flags = { "activity_new_task" } }
		end
		pcall(host.open, target)
	end
	log("car mode on", { plugged = S.power and S.power.plugged })
	if M.mode_changed then M.mode_changed(true) end
	host.invalidate()
	if M.changed then M.changed() end
end

local function leave(why: string)
	C.on = false
	S.in_car = false
	-- The list of the cards for the car goes with the screen it was on.
	open_checks(false)
	begin_screen()
	system.keep_awake(false)
	S.voice_backlog_cap = nil
	nowplaying.update()
	voice.car_changed()
	focus(false)
	log("car mode off", { why = why })
	if M.mode_changed then M.mode_changed(false) end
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

-- This phone's fact of the owner being in a car (presence.md): its own row,
-- which the service copies into the presence store under this device's
-- name. Written only when the state differs from the row, so a connection
-- that has not changed costs nothing to keep or to sync. False when it
-- could not be written: the next reading tries again.
local function write_report(state: string, signal: string, sure: number): boolean
	if C.reported == state .. "/" .. signal then
		return true
	end
	local now = facts.now_ms()
	local arrived = false
	if state == "present" then
		local before = facts.query("SELECT state, since FROM presence_report WHERE context = 'car' AND source = 'car_bluetooth'", {})
		local row = before and before[1]
		if row and row.state == "away" and now - row.since >= ARRIVAL_AWAY_MS then
			-- A fact keyed by this stay in the car (carchime.luau), written
			-- before the stay itself; only the newest is kept.
			local ids = M.checks_ids()
			arrived = facts.exec("INSERT INTO car_arrival (since, cards) VALUES (?, ?)", { now, table.concat(ids, "\n") })
			if arrived then
				facts.exec("DELETE FROM car_arrival WHERE since <> ?", { now })
			end
		end
	end
	local ok = facts.exec(
		[[INSERT INTO presence_report (context, source, state, since, confidence, signal) VALUES ('car', 'car_bluetooth', ?, ?, ?, ?)
			ON CONFLICT(context, source) DO UPDATE SET state = excluded.state, since = excluded.since,
				confidence = excluded.confidence, signal = excluded.signal
			WHERE presence_report.state <> excluded.state OR presence_report.signal <> excluded.signal]],
		{ state, now, sure, signal }
	)
	if ok then
		C.reported = state .. "/" .. signal
	elseif not facts.unsupported() then
		log("car presence not written yet", {})
	end
	-- (With the mode already up, by hand, nothing else would call.)
	if ok and arrived and C.on and M.changed then M.changed() end
	return ok
end

-- Says what this phone sees: present while one of the owner's cars is
-- connected; away once none has been for GRACE (a connection that drops for
-- a moment does not put the cards away and bring them back, and each return
-- may buzz); unknown where Bluetooth cannot be read at all (no permission,
-- the adapter off), which keeps no card back. A host with no Bluetooth
-- says nothing. Called at each reading of the connections; nothing polls.
local function report(connected: boolean)
	if not C.read or not can("bluetooth") then
		return
	end
	if connected then
		if C.report_timer then
			host.cancel(C.report_timer)
			C.report_timer = nil
		end
		write_report("present", "bluetooth", SURE_PRESENT)
	elseif not C.readable then
		write_report("unknown", "unreadable", 0)
	elseif C.reported == "present/bluetooth" then
		if not C.report_timer then
			C.report_timer = host.after(GRACE, function()
				C.report_timer = nil
				if not car_connected() then
					write_report("away", "disconnected", SURE_AWAY)
				end
			end)
		end
	else
		write_report("away", "disconnected", SURE_AWAY)
	end
end

-- The owner's choices are still on their way: nothing enters the mode on a
-- guess that they may forbid. (A device that cannot keep them goes by the
-- rest of the rule.)
local function unread(): boolean
	return not facts.ready() and not facts.unsupported() and facts.problem() == nil
end

-- Whether the mode should be on, the car being connected or not: by hand
-- with none (it holds until the owner leaves), or while charging wirelessly
-- or entered by hand, with one.
local function wanted(connected: boolean): boolean
	if C.override == "on" and not C.override_car then
		return true
	end
	return (C.wireless or C.override == "on") and connected
end

local function evaluate()
	if unread() then
		facts.when_ready(evaluate)
		return
	end
	if not C.legacy_read then
		return
	end
	read_facts()
	if C.unsaved and facts.ready() then
		save_override()
	end
	local connected = car_connected()
	if S.car_connected ~= connected or C.last_wireless ~= C.wireless then
		log("car inputs", { wireless = C.wireless == true, car_connected = connected })
		C.last_wireless = C.wireless
		host.invalidate()
	end
	if connected and not S.car_connected then
		C.connected_at = clock.uptime()
	end
	S.car_connected = connected
	report(connected)
	-- What the car's screen shows begins or ends with the car.
	nowplaying.update()
	voice.car_changed()
	-- A choice made with a car there ends with the car's connection; one made
	-- by hand with none holds until the owner leaves.
	if C.override and C.override_car and C.read then
		if connected then
			if C.dropping then
				host.cancel(C.dropping)
				C.dropping = nil
			end
		elseif not C.dropping then
			C.dropping = host.after(GRACE, function()
				C.dropping = nil
				if C.override and C.override_car and not car_connected() then
					set_override(nil)
					evaluate()
				end
			end)
		end
	end
	if C.override == "off" then
		return
	end
	if wanted(S.car_connected) then
		if C.leaving then
			host.cancel(C.leaving)
			C.leaving = nil
		end
		if not C.on then
			enter()
		end
	elseif C.on and not C.leaving then
		local why = if S.car_connected then "wireless charging ended" else "the car's Bluetooth ended"
		C.leaving = host.after(GRACE, function()
			C.leaving = nil
			if C.on and not wanted(car_connected()) then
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
		C.read = true
		-- Whether the phone could see a car at all: with no permission, or
		-- the adapter off, "no car connected" is not known.
		C.readable = type(found) == "table" and type(connected) == "table"
			and (found.permission == nil or found.permission == "granted") and found.enabled ~= false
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
		return M.media_key(type(ev) == "table" and ev.name or "")
	end)
	system.on("audio_interrupted", function(ev: any)
		local change = type(ev) == "table" and type(ev.data) == "table" and string.lower(tostring(ev.data.change or "")) or ""
		if string.find(change, "loss", 1, true) and M.interrupted then
			M.interrupted()
		end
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

-- The hosts' names for a media key, as one set: "play", "pause",
-- "play_pause", "stop", "next", "previous".
local KEY_NAMES: { [string]: string } = {
	toggle_play_pause = "play_pause", next_track = "next", previous_track = "previous",
	media_button = "play_pause",
}

-- A car sends "play" as it connects, to start what was playing before, and
-- a pause or play as it switches its screen to us: a key this soon after
-- either is the car's, not the owner's (seconds).
local KEY_SETTLE = 10

-- A media key (a car's wheel or screen, a headset, a watch), while the
-- media session is ours (nowplaying.luau). Every key is logged with what was
-- done. True when it was taken.
--   next      the reply being said stops, and the next owed is said;
--   previous  the reply being said starts again, or the newest is said again;
--   pause, stop  in hands-free: ends it, unless a car or the audio route
--             could have sent it (see below); in car mode: the microphone;
--   play      starts listening when nothing is under way (in car mode,
--             any of these is the microphone, as it always was).
function M.media_key(raw: string): boolean
	local name = KEY_NAMES[raw] or raw
	local now = phase()
	local fresh = math.min(clock.uptime() - (C.connected_at or -math.huge), nowplaying.age())
	if name == "next" then
		local done = voice.skip()
		log("media key", { name = name, did = if done then "skipped the reply being said" else nil, ignored = if done then nil else "nothing was being said" })
		return true
	elseif name == "previous" then
		local why = voice.replay()
		log("media key", { name = name, did = if why then nil else "said the reply again", ignored = why })
		return true
	end
	if S.background_audio then
		if name == "pause" or name == "stop" then
			-- A pause is the owner's "stop" only where nothing of ours
			-- could have sent it. Our own call audio makes a car switch
			-- to its call mode, and the car pauses whatever was playing:
			-- Jevons. Hands-free then ended half a second after every
			-- start (2026-12-23, 08:27 and 19:17 to 19:18, in the car).
			-- A headset can do the same just as the audio is taken. In a
			-- car the owner ends it by voice or on the screen.
			local why = if S.car_connected then "a car's own pause, sent as it takes the call audio"
				elseif voice.session_age() < voice.MEDIA_SETTLE then "sent as the audio was taken"
				else nil
			log("media key", { name = name, did = if why then nil else "ended hands-free", ignored = why })
			if not why then
				voice.on_audio_session("end")
			end
		elseif name == "play" and now == "idle" and fresh >= KEY_SETTLE then
			local ok = voice.talk("")
			log("media key", { name = name, did = if ok then "started listening" else nil, ignored = if ok then nil else "could not listen now" })
		else
			log("media key", { name = name, ignored = if fresh < KEY_SETTLE then "the car's own, sent as it connected" else "hands-free is under way (" .. now .. ")" })
		end
		return true
	end
	if C.on then
		-- The button is the microphone: it starts a turn, or sends the one
		-- under way. Not a play the car sends as it connects.
		if fresh < KEY_SETTLE and now ~= "listening" then
			log("media key", { name = name, ignored = "the car's own, sent as it connected" })
		elseif now == "listening" then
			voice.action("voice.talk")
			log("media key", { name = name, did = "sent the turn" })
		else
			voice.talk("")
			log("media key", { name = name, did = "started listening" })
		end
		return true
	end
	if not S.car_connected or nowplaying.age() == math.huge then
		-- Not ours: the key was not sent to this app's session.
		return false
	end
	-- A car is connected and the session is ours for a turn.
	if (name == "pause" or name == "stop") and now == "speaking" and fresh >= KEY_SETTLE then
		voice.stop()
		log("media key", { name = name, did = "stopped the reply" })
	elseif name == "play" and now == "idle" and fresh >= KEY_SETTLE then
		local ok = voice.talk("")
		log("media key", { name = name, did = if ok then "started listening" else nil, ignored = if ok then nil else "could not listen now" })
	else
		log("media key", { name = name, ignored = if fresh < KEY_SETTLE then "the car's own, sent as it switched to us" else "nothing to do while " .. now })
	end
	return true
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

-- Reads what an earlier bundle kept in the keystore, once, and starts watching.
function M.start()
	hook()
	if type(host.power) == "function" then
		-- What the phone sits on now: app.on_power tells only of changes.
		local ok, now = pcall(host.power)
		if ok and type(now) == "table" then
			C.wireless = now.plugged == "wireless"
		end
	end
	if not can("bluetooth") then
		-- No car to find; the owner's choice, entered by hand, still holds.
		C.legacy_read = true
		evaluate()
		return
	end
	if C.asked then
		return
	end
	C.asked = true
	read_legacy(watch)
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
	local count = 0
	for _ in given do
		count += 1
	end
	C.listed = if count > 0 then given else nil
	-- The list is this device's fact, as ids (adopt_listed); until it can be
	-- written it stands in memory.
	C.new_list = given
	C.asked = true
	write_list()
	log("cars learned", { count = count })
	if C.watching then
		read_connections()
	else
		hook()
		read_legacy(watch)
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
	local children: { any } = {
		{ type = "text", id = "car.detail", text = M.detail(), max_width = "infinity", align = "leading" },
		{ type = "button", id = ENTER, title = "Start car mode" },
	}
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
	if #shown == 0 then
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
-- Why the mode is, or is not, found: for Settings, to tell whether a car
-- and the charger are seen. The rule is both together:
-- a car connected over Bluetooth AND the phone charging wirelessly.
function M.detail(): string
	if not can("bluetooth") then
		return "This device reports no Bluetooth, so no car is found."
	end
	if not S.car_connected then
		return "No car Bluetooth connection is seen."
	end
	if not C.wireless then
		return "A car is connected, but the phone is not charging wirelessly, so car mode does not start by itself."
	end
	return "A car is connected and the phone is charging wirelessly."
end

-- The owner leaves the mode (go = false) or asks for it (go = true), a car
-- connected or not. Returns what to say of it.
function M.set(go: boolean): string
	if go then
		if C.on then
			return "Car mode is already on."
		end
		local car = S.car_connected == true
		set_override("on")
		evaluate()
		return if car then "Car mode on." else "Car mode on. No car is connected, so it stays on until you leave it."
	end
	if not C.on and (C.override == "off" or not S.car_connected) then
		return if C.override == "off" then "Car mode is already off." else "Car mode is not on."
	end
	if S.car_connected then
		-- Held off until the car goes.
		set_override("off")
	else
		-- Entered by hand with no car: leaving puts the usual rule back.
		set_override(nil)
	end
	if C.leaving then
		host.cancel(C.leaving)
		C.leaving = nil
	end
	if C.on then
		leave("the owner left it")
	else
		host.invalidate()
	end
	return "Car mode off."
end

-- The way in, drawn beside the heading, always, the car found or not: lit
-- when a car is connected, dim when none is. It keeps its place either way,
-- so nothing about the bar moves. (Not while the mode is on: its screen has
-- no bar.)
function M.button(dark: boolean?): any?
	if C.on then
		return nil
	end
	local found = S.car_connected == true
	-- Four in all, each made once and handed back as it was: the bar that
	-- draws the same icon every time costs a view only the first (the caller
	-- keeps it, icons.keep).
	local key = (if found then "found" else "dim") .. (if dark then "-dark" else "")
	local made = buttons_made[key]
	if not made then
		made = {
			type = "button", id = ENTER, icon = "car", label = "Car mode", min_width = TOUCH_MIN, min_height = TOUCH_MIN,
			tint = if found then "accent" else nil, opacity = if found then nil else DIM,
			on_dark = if dark then true else nil,
		}
		buttons_made[key] = made
	end
	return made
end

-- The cards that are for the car: those whose topic says it needs the owner
-- in one (needs_presence, the topic file's word), still to do, not put away
-- by the owner until a time, and not waiting for another card. A card the
-- service holds only because the owner is not in a car counts: it is what
-- this is for, and it is read from this phone's own replica, so it shows
-- with no network. Read again when the topics change (their version), when
-- a card's own snooze ends, and at most every few seconds besides.
local CHECKS_AGE = 5
function checks(): { any }
	local c = S.chat
	local t = c and c.topics
	local key = if t then tostring(t.version) else ""
	local wall, up = clock.wall_ms(), clock.uptime()
	local had = C.checks
	if had and had.key == key and up - had.at < CHECKS_AGE and (had.ends == nil or had.ends > wall) then
		return had.list
	end
	local list: { any } = {}
	local ends: number? = nil
	if host.chat_query then
		-- (A replica from before the column has no such cards; one from before
		-- the holds has none that waits for another card.)
		local ok, rows = pcall(host.chat_query, [[SELECT id, badge, title, snoozed_until, expires_at FROM topic
			WHERE needs_presence = 'car' AND state <> 'done' ORDER BY ord]], {})
		local waiting: { [string]: boolean } = {}
		local held, waits = pcall(host.chat_query,
			"SELECT topic FROM hold WHERE waits_for <> '' AND (until = 0 OR until > ?)", { wall })
		for _, row in (if held and type(waits) == "table" then waits else {}) :: { any } do
			if type(row) == "table" and type(row.topic) == "string" then
				waiting[row.topic] = true
			end
		end
		for _, row in (if ok and type(rows) == "table" then rows else {}) :: { any } do
			if type(row) == "table" and type(row.id) == "string" and not waiting[row.id] then
				local asleep = if type(row.snoozed_until) == "number" then row.snoozed_until else 0
				local goes = if type(row.expires_at) == "number" then row.expires_at else 0
				if asleep > wall then
					ends = math.min(ends or asleep, asleep)
				elseif goes == 0 or goes > wall then
					local name = if type(row.badge) == "string" and string.match(row.badge, "%S") then row.badge else row.title
					if type(name) == "string" and string.match(name, "%S") then
						table.insert(list, { id = row.id, name = name })
					end
				end
			end
		end
	end
	C.checks = { key = key, at = up, ends = ends, list = list }
	return list
end

-- Opens the list of the cards for the car, or puts it away. It goes by
-- itself after a while, and as soon as Jevons is doing something: the
-- screen is the state's.
function open_checks(on: boolean)
	if C.checking_timer then
		host.cancel(C.checking_timer)
		C.checking_timer = nil
	end
	C.checking = on and #checks() > 0
	if C.checking then
		C.checking_timer = host.after(CHECKS_STAY, function()
			C.checking_timer = nil
			C.checking = false
			host.invalidate()
		end)
	end
	host.invalidate()
end

local function numbered(n: number): string
	return if n == 1 then "1 thing" else tostring(n) .. " things"
end

-- The cards for the car, to be said ("what's here"): how many and their
-- names, in one sentence.
function M.checks_said(): string
	local list = checks()
	if #list == 0 then
		return "Nothing is waiting for the car."
	end
	local names: { string } = {}
	for i = 1, math.min(#list, CHECKS_SHOWN) do
		table.insert(names, list[i].name)
	end
	local last = if #list > CHECKS_SHOWN then tostring(#list - CHECKS_SHOWN) .. " more" else table.remove(names)
	local said = if #names > 0 then table.concat(names, ", ") .. " and " .. last else last
	return sentence(numbered(#list)) .. " to check in the car: " .. said .. "."
end

-- The ids of the cards for the car now, and when car mode last came up
-- (seconds of uptime): for the chime (carchime.luau), which also sets
-- M.changed (car mode came up, or an arrival) and M.interrupted (another
-- app asked for the sound).
function M.checks_ids(): { string }
	local ids: { string } = {}
	for _, card in checks() do
		table.insert(ids, card.id)
	end
	return ids
end

function M.entered_at(): number
	return C.entered_at or -math.huge
end

M.changed = nil :: (() -> ())?
-- Car mode began or ended (wakedrive.luau).
M.mode_changed = nil :: ((on: boolean) -> ())?
M.interrupted = nil :: (() -> ())?
M.arrival_note = nil :: (() -> string)?

-- How many cards are for the car now.
function M.checks_count(): number
	return #checks()
end

function M.action(id: string, value: any): boolean
	if id == LEAVE then
		M.set(false)
		return true
	elseif id == PREVIEW_NEXT then
		M.preview_next()
		return true
	elseif id == PREVIEW_CLOSE then
		M.preview(false)
		return true
	elseif id == CHECKS then
		open_checks(true)
		return true
	elseif id == CHECKS_BACK then
		open_checks(false)
		return true
	elseif id == ENTER then
		M.set(true)
		-- From Settings the car screen would stay behind the sheet.
		local state: any = S
		state.settings = nil
		return true
	end
	if string.sub(id, 1, #TOGGLE) ~= TOGGLE then
		return false
	end
	local a = C.addresses[tonumber(string.sub(id, #TOGGLE + 1)) or 0]
	if not a then
		return true
	end
	local yes = value == true
	C.marks[a] = { counts = yes, at = facts.choice_ms() }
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

-- What Jevons is doing now: the one word, and with a pause, what holds it
-- (it stands for as long as the pause does). Only ever the state, never
-- what led to it.
local function standing(): (string, string?)
	local now = phase()
	local c = S.chat
	if now == "listening" then
		return "Listening", nil
	elseif now == "speaking" then
		-- (Until it is heard, a reply is still being thought about.)
		return if type(voice.sounding) == "function" and not voice.sounding() then "Thinking" else "Speaking", nil
	elseif c and c.voice and c.voice.sticky and not c.turn and require("turn").waiting(c) then
		return "Paused", sentence(require("turn").waiting(c) :: string)
	elseif c ~= nil and (c.running == true or (type(voice.sending) == "function" and voice.sending())) then
		return "Thinking", nil
	elseif S.not_listening then
		-- Always listen is off, or the host cannot listen: "Hey Jevons" is not
		-- heard, so it is not invited.
		return "Not listening", nil
	elseif S.mic_elsewhere then
		-- A call or a dictation app has the microphone: "Hey Jevons" is not
		-- heard, so it is not invited.
		return "Mic in use", nil
	end
	return "Hey Jevons", nil
end

local QUIET_WORDS = { ["Hey Jevons"] = true, ["Mic in use"] = true, ["Not listening"] = true, Paused = true }

-- The screen: the state, large; under it a place for one small line, which
-- keeps its height whether or not anything is in it, so the word never
-- moves; then the buttons, each well apart from the next.
local function draw(word: string, line: string?, opacity: number, buttons: { any }): any
	local children: { any } = {
		{
			type = "vstack",
			id = "car.head",
			spacing = 12,
			max_width = "infinity",
			children = {
				{
					type = "text",
					id = "car.status",
					text = word,
					font = { size = 64, weight = "bold" },
					color = if QUIET_WORDS[word] then "secondary" else "primary",
				},
				{
					type = "vstack",
					id = "car.aside.slot",
					height = ASIDE_HEIGHT,
					max_width = "infinity",
					padding = { 0, 24 },
					children = {
						{
							type = "text",
							id = "car.aside",
							text = line or "",
							font = { size = 20 },
							color = "secondary",
							opacity = if line then opacity else 0,
							max_width = "infinity",
							align = "center",
						},
					},
				},
			},
		},
	}
	table.move(buttons, 1, #buttons, #children + 1, children)
	return {
		type = "vstack",
		id = "carMode",
		max_width = "infinity",
		max_height = "infinity",
		frame_align = "center",
		spacing = BUTTON_GAP,
		background = "background",
		children = children,
	}
end

-- "Things to check here": how many cards are for the car, on a button of
-- its own under the state. It stands for as long as there are any (it is
-- not what just happened, so it does not fade), says nothing of any other
-- card, and is absent when there is none. One tap lists them.
local function cue(): any?
	local n = #checks()
	if n == 0 then
		return nil
	end
	return { type = "button", id = CHECKS, title = numbered(n) .. " to check here", style = "prominent", min_height = BUTTON_HEIGHT }
end

-- The list the cue opens: the cards for the car by name, large, and the
-- way back. Names are not buttons: a card is read when parked, and until
-- then Jevons is asked about it by voice.
local function draw_checks(list: { any }): any
	local children: { any } = {
		{ type = "text", id = "car.checks.title", text = "To check in the car", font = { size = 22, weight = "semibold" }, color = "secondary" },
	}
	for i = 1, math.min(#list, CHECKS_SHOWN) do
		table.insert(children, {
			type = "text", id = "car.checks.item." .. tostring(i), text = list[i].name,
			font = { size = 34, weight = "bold" }, max_width = "infinity", align = "center",
		})
	end
	if #list > CHECKS_SHOWN then
		table.insert(children, { type = "text", id = "car.checks.more", text = "and " .. tostring(#list - CHECKS_SHOWN) .. " more", font = { size = 22 }, color = "secondary" })
	end
	return {
		type = "vstack",
		id = "carMode",
		max_width = "infinity",
		max_height = "infinity",
		frame_align = "center",
		spacing = BUTTON_GAP,
		background = "background",
		children = {
			{ type = "vstack", id = "car.checks.list", spacing = 20, max_width = "infinity", padding = { 0, 24 }, children = children },
			{ type = "button", id = CHECKS_BACK, title = "Back", style = "bordered", min_height = BUTTON_HEIGHT },
		},
	}
end

-- The states the preview steps through: each as the screen would draw it.
-- (steady: a pause's reason, which stands; aside: what just happened, which
-- fades as it does on the road.)
local PREVIEW: { any } = {
	{ word = "Hey Jevons" },
	{ word = "Listening" },
	{ word = "Thinking" },
	{ word = "Speaking" },
	{ word = "Hey Jevons", aside = "Hands-free off" },
	{ word = "Hey Jevons", aside = "Hands-free off: nothing said for 30 s" },
	{ word = "Paused", steady = "Another app is using the microphone" },
	{ word = "Mic in use" },
	{ word = "Not listening" },
}

local function show_step(n: number)
	C.preview = n
	say(PREVIEW[n].aside)
	host.invalidate()
end

-- The car screen with nothing behind it (the link `car/preview`): car mode
-- stays as it is, the microphone is not touched, the phone is not kept
-- awake, and nothing is written. It is shown for this run only. False
-- while the mode itself is on: its own screen is up.
function M.preview(on: boolean): boolean
	if on then
		if C.on then
			return false
		end
		C.here = false
		open_checks(false)
		show_step(1)
		log("car screen preview", {})
		return true
	end
	if C.preview or C.here then
		C.preview, C.here = nil, false
		open_checks(false)
		say(nil)
		host.invalidate()
	end
	return true
end

-- The car screen as it stands in the car, with car mode off (the link
-- `car/here`): the state at rest and "things to check here" with the cards
-- that are for the car now, so the owner can see it without driving. As
-- M.preview, nothing else is as in the car: car mode stays off, the
-- microphone is not touched, the phone is not kept awake, nothing is
-- written, and no card is woken (they stay asleep until the owner is in a
-- car). False while the mode itself is on: its own screen is up.
function M.preview_here(): boolean
	if C.on then
		return false
	end
	C.preview = nil
	say(nil)
	open_checks(false)
	C.here = true
	log("car checks preview", { count = #checks() })
	host.invalidate()
	return true
end

-- The next state of the preview, and round again after the last.
function M.preview_next()
	if C.preview then
		show_step(C.preview % #PREVIEW + 1)
	end
end

-- The whole screen while the mode is on: what Jevons is doing, in one
-- word, large, and nothing else to read. Something that just happened
-- (hands-free ended, and why if the owner did not end it) is a small line
-- under it that fades. The same screen, stepped by hand, for the preview.
function M.screen(): any?
	if (C.on or C.here) and C.checking then
		-- The list gives way to the state the moment Jevons does anything,
		-- and when the last card for the car has gone.
		local list = checks()
		if #list > 0 and (phase() == "idle" or not C.on) then
			return draw_checks(list)
		end
		C.checking = false
	end
	if not C.on and C.here then
		local shown = cue() or {
			type = "text", id = "car.checks.none", text = "No card is waiting for the car, so nothing more would show.",
			font = { size = 20 }, color = "secondary", max_width = "infinity", align = "center", padding = { 0, 24 },
		}
		-- What arriving would sound like, in words: the preview makes no sound.
		local note = if #checks() > 0 and M.arrival_note then M.arrival_note() else nil
		-- The state is the real one, and so is what stands under the cue: the
		-- owner checks here, away from the car, that "Hey Jevons" is heard.
		local hearing = (S :: any).hearing
		return draw((standing()), nil, 0, {
			{ type = "text", id = "car.preview.ears", text = if hearing then hearing() else "", font = { size = 20 }, max_width = "infinity", align = "center", padding = { 0, 24 } },
			shown,
			{ type = "text", id = "car.preview.chime", text = note or "", font = "caption", color = "secondary", max_width = "infinity", align = "center", padding = { 0, 24 } },
			{ type = "text", id = "car.preview.where", text = "Preview: as in the car", font = "caption", color = "secondary" },
			{ type = "button", id = PREVIEW_CLOSE, title = "Close preview", style = "bordered", min_height = BUTTON_HEIGHT },
		})
	end
	if not C.on then
		local step = if C.preview then PREVIEW[C.preview] else nil
		if not step then
			return nil
		end
		local a = C.aside
		return draw(step.word, step.steady or (if a then a.text else nil), if step.steady then 1 else aside_opacity(), {
			{ type = "button", id = PREVIEW_NEXT, title = "Next state", style = "bordered", min_height = BUTTON_HEIGHT },
			{
				type = "text",
				id = "car.preview.where",
				text = "Preview " .. tostring(C.preview) .. " of " .. tostring(#PREVIEW),
				font = "caption",
				color = "secondary",
			},
			{ type = "button", id = PREVIEW_CLOSE, title = "Close preview", style = "bordered", min_height = BUTTON_HEIGHT },
		})
	end
	-- Hands-free ended since this was last drawn: said once, as an aside.
	-- (How it stood when the mode began is old news, enter.)
	local how = ended()
	if how ~= C.ended_seen then
		C.ended_seen = how
		say(how)
	end
	local word, steady = standing()
	local a = C.aside
	local buttons: { any } = {}
	local more = cue()
	if more then
		table.insert(buttons, more)
	end
	table.insert(buttons, {
		type = "button",
		id = LEAVE,
		title = "Leave car mode",
		style = "bordered",
		min_height = BUTTON_HEIGHT,
	})
	return draw(word, steady or (if a then a.text else nil), if steady then 1 else aside_opacity(), buttons)
end

return M
