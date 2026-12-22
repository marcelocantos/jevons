--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- "tell my wife when I'm 5 minutes from home" (docs/design/near-home.md).
--
-- The owner's words on this phone start a watch: a fact that this phone is
-- watching (near_home_watch), fixes from the host while it does
-- (host.fix_watch), and one fact for how it ended (near_home_end). When
-- nearing.luau judges the owner about five minutes from home the end is
-- "near", and the Mac has her sent its one fixed note. This module sends
-- nothing and holds no words for her: it cannot choose who is told or what.
-- No position is written anywhere; home comes from the owner's "this is
-- home" (practice.luau).
--
-- Only words typed or spoken here start a watch (M.take, from the composer
-- and "hey Jevons"). No topic, button, agent or other pad can.

local S = require("state")
local facts = require("facts")
local clock = require("clock")
local nearing = require("nearing")
local phrase = require("phrase")

local M = {}

local LONGEST_MS = 4 * 60 * 60 * 1000 -- a watch is about this drive (near_home.go: nearHomeLongest)
local METRES = 111195 -- mean spherical metres per degree (practice.luau)
local FIRST_LOOK = 10 -- seconds between fixes until the estimate says otherwise
-- The host is asked for another rate only at these steps, so that an
-- estimate that drifts by a second does not restart the provider.
local RATES = { 120, 90, 60, 45, 30, 20, 15, 10 }
-- Seconds the Mac has to say what became of the note. It refuses a "near"
-- that reaches it after two minutes, and its sender gives up at 90 s.
local HEARD_WITHIN = 150
local CANCEL = "nearhome.cancel."
local DISMISS = "nearhome.dismiss"
local DUE = "nearhome.heard"

local ARMED = "Your wife will be told when you are about 5 minutes from home."
local ALREADY = "Your wife will already be told when you are about 5 minutes from home."
local OFF = "Your wife will not be told."
local NOTHING = "No note to your wife is waiting."
local ONLY_FIVE = "Only “5 minutes from home” is available."
local ON_PHONE = "Say that on your phone."
local NO_HOME = "I don’t know where home is. Say “this is home” when you are there, then ask again."
local NOT_READY = "Not ready yet. Try again in a moment."
local UNSAVED = "Couldn’t save that on this phone. Your wife will not be told."
local UNHEARD = "Your phone has not heard back from the Mac. Your wife may not have been told."

-- The watch this phone is running: its id, when it lapses, where home is,
-- the estimator's state and the rate last asked of the host.
local watch: any = nil
-- The watch this phone ended as "near", until the Mac says what became of
-- the note: { id, since (uptime) }.
local awaiting: any = nil
-- What went wrong that the owner has not dismissed.
local problem: string? = nil

local function words(text: string): { string }
	-- phrase.command reads a curly apostrophe, a dash or an ellipsis as its
	-- ASCII form, so none is a letter below. An apostrophe joins a word ("I'm").
	local flat = phrase.command(text)
	flat = string.gsub(flat, "'", "")
	flat = string.gsub(flat, "[^%w\128-\255]+", " ")
	flat = string.gsub(flat, "(%d)(%a)", "%1 %2")
	local out = {}
	for w in string.gmatch(flat, "%S+") do
		table.insert(out, w)
	end
	return out
end

local NUMBERS: { [string]: number } = {
	one = 1, two = 2, three = 3, four = 4, five = 5, six = 6, seven = 7, eight = 8, nine = 9, ten = 10,
	fifteen = 15, twenty = 20, thirty = 30,
}
local TELL = {
	"tell my wife", "text my wife", "message my wife", "notify my wife", "let my wife know",
	"send my wife a note", "send my wife a message", "send my wife a text",
	"send a note to my wife", "send a message to my wife", "send a text to my wife",
}

-- What the words ask: "arm", "other" (some other number of minutes),
-- "disarm", or nil when they are not about this at all. The whole of the
-- words must be one of the phrases: nothing said beside them is dropped,
-- and nothing the owner says becomes part of what she is sent.
function M.parse(text: string): string?
	local said = words(text)
	local i = 1
	local function take(phrase: string): boolean
		local n = 0
		for w in string.gmatch(phrase, "%S+") do
			if said[i + n] ~= w then return false end
			n += 1
		end
		i += n
		return true
	end
	local function any(phrases: { string }): boolean
		for _, p in phrases do
			if take(p) then return true end
		end
		return false
	end
	-- "when I'm about 5 minutes from home": "five", "other" or nil.
	local function near(): string?
		local from = i
		if any({ "when", "once", "as soon as" }) and any({ "i am", "im", "i m", "were", "we are" }) then
			if any({ "nearly home", "almost home", "close to home", "nearly there", "almost there" }) then
				return "five"
			end
			local _ = any({ "about", "around", "roughly", "like" })
			local n = tonumber(said[i]) or NUMBERS[said[i] or ""]
			if n then
				i += 1
				if any({ "minutes", "minute", "mins", "min" })
					and any({ "from home", "away from home", "from the house", "away", "out" }) then
					return if n == 5 then "five" else "other"
				end
			end
		end
		i = from
		return nil
	end
	local function done(): boolean
		local _ = any({ "please", "thanks", "thank you" })
		return i > #said
	end
	local _ = take("hey jevons") or take("hay jevons") or take("jevons")
	local _ = take("please")
	local _ = any({ "can you", "could you", "will you" })
	local start = i
	if any({ "dont", "do not", "stop telling", "cancel telling", "never mind telling" }) then
		local stopping = said[i - 1] == "telling"
		if (stopping and take("my wife")) or (not stopping and any(TELL)) then
			local _ = any({ "to say", "saying" })
			local _ = near()
			if done() then return "disarm" end
		end
		return nil
	end
	if any({ "cancel", "stop" }) then
		local _ = any({ "the", "that", "my" })
		if any({ "note", "message", "text" }) and take("to my wife") and done() then return "disarm" end
		return nil
	end
	local how: string? = nil
	if any(TELL) then
		local _ = any({ "to say", "saying" })
		how = near()
	else
		i = start
		how = near()
		if how and not any(TELL) then how = nil end
	end
	if how and done() then
		return if how == "five" then "arm" else "other"
	end
	return nil
end

local function note_row(id: string): any?
	local h: any = host
	if type(h.chat_query) ~= "function" then return nil end
	local ok, rows = pcall(h.chat_query,
		"SELECT ended_at, reason, attempted_at, finished_at, problem FROM near_home_note WHERE arm_id = ?", { id })
	return if ok and type(rows) == "table" then rows[1] else nil
end

-- This phone's watch that has not ended, by its own facts.
local function own(): any?
	local rows = facts.query([[SELECT arm_id, expires_at FROM near_home_watch
		WHERE arm_id NOT IN (SELECT arm_id FROM near_home_end) ORDER BY armed_at DESC LIMIT 1]], {})
	return rows and rows[1]
end

local function home(): any?
	local lat, lon, radius = require("practice").place("home")
	if not lat then return nil end
	return { lat = lat, lon = lon, radius = radius, scale = METRES * math.cos(math.rad(lat)) }
end

local function fail(why: string)
	problem = why
	S.show_toast(why, true)
end

-- Ends a watch, once: the fact first, then the fixes. Any device may write
-- "cancelled" for a watch; the other reasons are this phone's own.
local function finish(id: string, reason: string): boolean
	local saved = facts.exec("INSERT OR IGNORE INTO near_home_end (arm_id, at, reason) VALUES (?, ?, ?)",
		{ id, clock.wall_ms(), reason })
	if watch and watch.id == id then
		watch = nil
		local h: any = host
		if type(h.fix_watch) == "function" then h.fix_watch(0, 0) end
	end
	host.invalidate()
	return saved == true
end

local function begin(id: string, expires: number): string?
	local h: any = host
	local at = home()
	if not at then return NO_HOME end
	local left = (expires - clock.wall_ms()) / 1000
	if left <= 0 then return "expired" end
	local why = h.fix_watch(left, FIRST_LOOK)
	if why ~= "" then return why end
	watch = { id = id, expires = expires, home = at, est = nearing.new(at.radius), every = FIRST_LOOK, outside = false }
	return nil
end

local function arm()
	local h: any = host
	if type(h.fix_watch) ~= "function" or type(h.random_bytes) ~= "function" then
		S.show_toast(ON_PHONE, true)
		return
	end
	if not facts.ready() then
		S.show_toast(NOT_READY, true)
		return
	end
	if watch or own() then
		S.show_toast(ALREADY)
		return
	end
	if not home() then
		S.show_toast(NO_HOME, true)
		return
	end
	local id = ""
	local alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	for _, b in h.random_bytes(22) do
		local n = b % 64 + 1
		id ..= string.sub(alphabet, n, n)
	end
	local now = clock.wall_ms()
	local expires = now + LONGEST_MS
	local why = begin(id, expires)
	if why then
		S.show_toast(OFF .. " " .. why .. ".", true)
		return
	end
	if not facts.exec("INSERT INTO near_home_watch (arm_id, armed_at, expires_at) VALUES (?, ?, ?)", { id, now, expires }) then
		watch = nil
		h.fix_watch(0, 0)
		S.show_toast(UNSAVED, true)
		return
	end
	problem = nil
	S.show_toast(ARMED)
end

-- The one waiting note there is to cancel, wherever it is watched from.
local function waiting(): string?
	local mine = watch and watch.id or (facts.ready() and (own() or {}).arm_id)
	if mine then return mine end
	local h: any = host
	if type(h.chat_query) ~= "function" then return nil end
	local ok, rows = pcall(h.chat_query, "SELECT arm_id FROM near_home_note WHERE ended_at = 0 ORDER BY armed_at DESC LIMIT 1", {})
	return if ok and type(rows) == "table" and rows[1] then rows[1].arm_id else nil
end

local function cancel(id: string?)
	if not id or not facts.ready() then
		S.show_toast(NOTHING, true)
	elseif finish(id, "cancelled") then
		S.show_toast(OFF)
	else
		S.show_toast("Couldn’t cancel the note on this device.", true)
	end
end

-- True when the words were about this, and so are not a message.
function M.take(text: string): boolean
	local asked = M.parse(text)
	if asked == "arm" then
		arm()
	elseif asked == "other" then
		S.show_toast(ONLY_FIVE, true)
	elseif asked == "disarm" then
		cancel(waiting())
	else
		return false
	end
	return true
end

-- A fix, or the end of them, from host.fix_watch.
function M.on_fix(ev: any)
	local w = watch
	local h: any = host
	if not w then
		-- Fixes nobody asked for: a watch that ended as this one arrived.
		if type(ev) == "table" and ev["end"] == nil then h.fix_watch(0, 0) end
		return
	end
	local left = (w.expires - clock.wall_ms()) / 1000
	if left <= 0 then
		finish(w.id, "expired")
		return
	end
	if type(ev) ~= "table" then return end
	if ev["end"] ~= nil then
		-- The host stopped by itself. Its own deadline is asked for again;
		-- anything else is location it cannot use.
		watch = nil
		local why = if ev["end"] == "ended" then begin(w.id, w.expires) else tostring(ev["end"])
		if why then
			finish(w.id, "blocked")
			fail("Your phone could not use its location. " .. OFF)
		end
		return
	end
	if type(ev.lat) ~= "number" or type(ev.lon) ~= "number" then return end
	local out = nearing.step(w.est, {
		t = ev.at, age = ev.age, acc = ev.acc,
		x = ((ev.lon - w.home.lon + 180) % 360 - 180) * w.home.scale,
		y = (ev.lat - w.home.lat) * METRES,
	})
	if out.fire then
		if finish(w.id, "near") then
			awaiting = { id = w.id, since = clock.uptime() }
			clock.due(DUE, clock.uptime() + HEARD_WITHIN)
		else
			fail(UNSAVED)
		end
	elseif out.arrived then
		-- Home with nothing said: asked there, or the drive was too short.
		finish(w.id, if w.outside then "arrived" else "home")
	else
		if out.reason ~= "poor" then w.outside = true end
		local every = RATES[#RATES]
		for _, rate in RATES do
			if rate <= out.every then
				every = rate
				break
			end
		end
		if every ~= w.every then
			local why = h.fix_watch(left, every)
			if why == "" then
				w.every = every
			else
				finish(w.id, "blocked")
				fail("Your phone could not use its location. " .. OFF)
			end
		end
	end
end

-- The device's facts or the Mac's have changed, or the app has come back.
function M.sync()
	if not facts.ready() then return end
	local h: any = host
	local mine = own()
	if mine then
		local id = mine.arm_id
		local row = note_row(id)
		if mine.expires_at <= clock.wall_ms() then
			finish(id, "expired")
		elseif row and row.ended_at ~= 0 then
			-- Ended elsewhere: cancelled on another device, or refused by the
			-- Mac because this is not the phone it takes a watch from.
			local refused = row.reason == "refused"
			finish(id, "cancelled")
			if refused then fail("Only your words at your own phone can have her told. " .. OFF) end
		elseif not (watch and watch.id == id) and type(h.fix_watch) == "function" then
			-- The app was stopped while it watched. It watches again.
			watch = nil
			local why = begin(id, mine.expires_at)
			if why then
				finish(id, "interrupted")
				fail("Your phone stopped watching for home. " .. OFF)
			end
		end
	end
	local a = awaiting
	if a then
		local row = note_row(a.id)
		if row and row.finished_at ~= 0 then
			awaiting = nil
			clock.due(DUE, nil)
			if row.problem == "" then
				problem = nil
				S.show_toast("Your wife was told you are about 5 minutes from home.")
			else
				fail("Your wife was not told. " .. row.problem)
			end
		end
	end
end

-- What the owner must know that no topic from the Mac can say: the Mac has
-- not answered. Title-less words and the control that dismisses them.
function M.problem(): (string?, any?)
	local a = awaiting
	local why = problem
	if a and clock.uptime() - a.since >= HEARD_WITHIN then why = UNHEARD end
	if not why then return nil, nil end
	return why, { type = "button", id = DISMISS, title = "Dismiss", min_height = 48 }
end

function M.action(id: string): boolean
	if id == DISMISS then
		problem = nil
		if awaiting and clock.uptime() - awaiting.since >= HEARD_WITHIN then awaiting = nil end
		host.invalidate()
		return true
	end
	if string.sub(id, 1, #CANCEL) == CANCEL then
		cancel(string.sub(id, #CANCEL + 1))
		return true
	end
	return false
end

-- Under the Mac's topic for a waiting note, which already says what she
-- will be sent: the way to call it off, from any device.
function M.card(id: string): any?
	local row = note_row(id)
	if not row or row.ended_at ~= 0 then return nil end
	local mine = facts.ready() and facts.query("SELECT 1 AS n FROM near_home_end WHERE arm_id = ?", { id })
	if mine and mine[1] then
		return { type = "text", text = "Cancelling…", max_width = "infinity", align = "leading" }
	end
	return { type = "button", id = CANCEL .. id, title = "Don’t tell her", style = "bordered", min_height = 48, max_width = "infinity" }
end

return M
