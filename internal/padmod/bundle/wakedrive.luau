--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- One drive's record of what "Hey Jevons" heard, to find out why it misses in
-- a car. The owner agreed to it on 2026-12-25: the words, for one drive.
--
-- The next time car mode comes on, the host is asked to tell of every stretch
-- of speech (host.phrases {account}, ears.luau) and each becomes a row
-- (facts.luau, wake_stretch), which sqlpipe carries to the owner's Mac and
-- nowhere else. When car mode ends the host is asked to stop, and the drive's
-- own row (wake_drive) keeps any later one from being recorded once the drive
-- has words in it. A time in car mode with no recognised words, and no wake or
-- near miss, is not the drive: its levels and microphone stay beside the
-- record, and the next time is recorded too.
-- The words are deleted a week after they were said, or an hour after they
-- were read on the Mac (`jevons pad heard`), whichever comes first.
--
-- Beside the words, a row for each change of the sound's route: how the car's
-- microphone was opened or refused, and where what Jevons says goes
-- (wake_route). In a car that refuses, replies go over the call link and sound
-- different, and this says when that began and when it ended.
--
-- Nothing here writes a word to a log.

local S = require("state")
local car = require("car")
local clock = require("clock")
local ears = require("ears")
local facts = require("facts")
local system = require("system")
local voice = require("voice")

local M = {}

-- Which drive this is about. A new agreement for another drive is a new name.
M.NAME = "2026-12-25"
-- No drive begins after this (2027-01-08 UTC), so a pad set up again later
-- does not start recording by itself.
M.UNTIL_MS = 1799366400000
local KEEP_MS = 7 * 86400 * 1000
-- How often a drive under way says so, and how long it may have been silent
-- (the app restarted) and still be the same drive.
local BEAT = 60
local SAME_MS = 5 * 60 * 1000
-- The most stretches kept: a radio for some hours.
local MOST = 3000
-- How often the rows are looked at for deletion while there are any.
local LOOK = 3600
-- How often the route is looked at, beside the host's word that it changed.
local PEEK = 1
-- How `why` begins for a time in car mode that is not the drive (heard.go).
local NO_WORDS = "no words heard"
-- The stretches the recogniser made nothing of.
local WORDLESS = "readings = '' AND written = '' AND partials = '' AND match NOT IN ('matched', 'near')"

local on = false
local beating: any = nil
local looking: any = nil
-- The near miss whose second hearing has not answered: its row's `at`.
local waiting: number? = nil
-- What was said of the phrase the host has just told of, before its row.
local note: string? = nil
local peeking: any = nil
local watched = false
-- The route as last written, and whether what Jevons says went over a call link.
local route_was: string? = nil
local call_link = false

local function log(what: string, detail: any?)
	if host.event then
		host.event("client.voice", what, detail or {})
	end
end

local function count(): number
	local rows = facts.query("SELECT count(pk) AS n FROM wake_stretch WHERE drive = ?", { M.NAME })
	return if rows and rows[1] then rows[1].n else 0
end

-- Whether any stretch kept has words in it, or nil when that cannot be told.
local function has_words(): boolean?
	local rows = facts.query("SELECT pk FROM wake_stretch WHERE drive = ? AND NOT (" .. WORDLESS .. ") LIMIT 1", { M.NAME })
	return if rows then rows[1] ~= nil else nil
end

local function not_the_drive(why: string): boolean
	return string.sub(why, 1, #NO_WORDS) == NO_WORDS
end

local function marked(why: string): string
	return NO_WORDS .. " (" .. why .. ")"
end

-- A record an earlier bundle ended as the drive, with no words in it, is not
-- the drive either. (Not once words have been deleted: it may have had some.)
local function settle()
	local rows = facts.query("SELECT ended_at, why, forgotten_at FROM wake_drive WHERE name = ?", { M.NAME })
	local row = rows and rows[1]
	if row and row.ended_at ~= 0 and row.forgotten_at == 0 and not not_the_drive(row.why) and has_words() == false then
		facts.exec("UPDATE wake_drive SET why = ? WHERE name = ?", { marked(row.why), M.NAME })
	end
end

local function tell_host(yes: boolean)
	on = yes;
	(S :: any).wake_account = yes
	ears.sync()
end

local function rest()
	if beating then
		host.cancel(beating)
		beating = nil
	end
	if peeking then
		host.cancel(peeking)
		peeking = nil
	end
	waiting, note, route_was, call_link = nil, nil, nil, false
end

local function add_route(what: string, detail: string)
	facts.exec("INSERT INTO wake_route (drive, at, what, detail) VALUES (?, ?, ?, ?)", { M.NAME, facts.now_ms(), what, detail })
end

-- Writes where the sound goes now, when that is not what was last written.
local function look()
	local h: any = host
	if not on or type(h.facts) ~= "function" then
		return
	end
	local ok, f = pcall(h.facts, "audio")
	if not ok or type(f) ~= "table" then
		return
	end
	local speech = if type(f.speech) == "table" then f.speech else {}
	local outputs = if type(speech.outputs) == "table" then speech.outputs else {}
	local to = table.concat(outputs, "+")
	local device = if type(f.route) == "table" then tostring(f.route.type) else "none"
	local link = string.find(to, "bluetooth_sco", 1, true) ~= nil
	local now = "speech goes to " .. (if to == "" then "(unknown)" else to) .. " as " .. tostring(speech.usage or "?")
		.. ", communication device " .. device .. ", audio mode " .. tostring(f.mode)
		.. ", Jevons " .. voice.phase() .. ", hands-free " .. (if S.background_audio then "on" else "off")
	if now == route_was then
		return
	end
	route_was = now
	add_route("audio", (if link and not call_link then "onto the call link: " elseif call_link and not link then "back from the call link: " else "") .. now)
	call_link = link
end

-- The host tells of a change of route; what it does not tell of (Jevons
-- begins to speak) is looked for.
local function peek()
	peeking = nil
	if on then
		look()
		peeking = host.after(PEEK, peek)
	end
end

local function finish(why: string, at: number?)
	tell_host(false)
	rest()
	local heard = count()
	local mic = facts.query("SELECT count(pk) AS n FROM wake_route WHERE drive = ? AND what = 'car mic'", { M.NAME })
	if heard == 0 and mic ~= nil and mic[1].n == 0 then
		facts.exec("DELETE FROM wake_route WHERE drive = ?", { M.NAME })
		facts.exec("DELETE FROM wake_drive WHERE name = ?", { M.NAME })
	else
		local kept = if has_words() == false then marked(why) else why
		facts.exec("UPDATE wake_drive SET ended_at = ?, why = ? WHERE name = ? AND ended_at = 0", { at or facts.now_ms(), kept, M.NAME })
	end
	log("the drive's record ended", { why = why, stretches = heard })
end

local function beat()
	beating = nil
	if on then
		facts.exec("UPDATE wake_drive SET seen_at = ? WHERE name = ?", { facts.now_ms(), M.NAME })
		beating = host.after(BEAT, beat)
	end
end

-- Car mode is on: this is recorded when there has been no drive with words in
-- it, or when it is the one that was under way before the app restarted.
local function begin()
	if on or not car.on() or S.platform ~= "android" then
		return
	end
	settle()
	local rows = facts.query("SELECT seen_at, ended_at, why FROM wake_drive WHERE name = ?", { M.NAME })
	if rows == nil then
		return -- Not known whether it has been: nothing is recorded.
	end
	local now = facts.now_ms()
	local row = rows[1]
	if row ~= nil and row.ended_at == 0 and now - row.seen_at > SAME_MS then
		-- The app went away mid-drive, and this is another time in the car.
		finish("the app stopped during the drive", row.seen_at)
		rows = facts.query("SELECT seen_at, ended_at, why FROM wake_drive WHERE name = ?", { M.NAME })
		if rows == nil then
			return
		end
		row = rows[1]
	end
	if row == nil then
		if now >= M.UNTIL_MS or not facts.exec("INSERT INTO wake_drive (name, began_at, seen_at) VALUES (?, ?, ?)", { M.NAME, now, now }) then
			return
		end
	elseif row.ended_at ~= 0 then
		if not not_the_drive(row.why) or now >= M.UNTIL_MS
			or not facts.exec("UPDATE wake_drive SET began_at = ?, seen_at = ?, ended_at = 0, why = '' WHERE name = ?", { now, now, M.NAME }) then
			return
		end
	end
	log("the drive's record began", { again = row ~= nil })
	tell_host(true)
	beating = host.after(BEAT, beat)
	if not watched then
		watched = system.on("audio_devices", look)
	end
	peek()
end

car.mode_changed = function(yes: boolean)
	if yes then
		facts.when_ready(begin)
	elseif on then
		finish("car mode ended")
	end
end

ears.on_check = function(words: string)
	if not on then
		return
	end
	if waiting ~= nil then
		facts.exec("UPDATE wake_stretch SET checked = ? WHERE drive = ? AND at = ?", { words, M.NAME, waiting })
		waiting = nil
	else
		note = words
	end
end

local function text(v: any): string
	return if type(v) == "string" then v else ""
end

local function whole(v: any): number
	return if type(v) == "number" then math.floor(v) else 0
end

-- How the host opened the car's microphone (app.on_car_mic; voice.luau).
function M.car_mic(info: any)
	if not on or type(info) ~= "table" then
		return
	end
	local asked = text(info.asked)
	add_route("car mic", (if info.route == "voice_recognition" then "opened by voice recognition, no call: " else "call link instead: ")
		.. text(info.reason) .. (if text(info.how) ~= "" then ", route " .. text(info.how) else "") .. (if asked ~= "" then ". " .. asked else ""))
	look()
end

-- A stretch of speech is over (app.on_phrase {stretch}: StretchNote's account).
function M.stretch(s: any)
	if not on or type(s) ~= "table" then
		return
	end
	local checked = note or ""
	note = nil
	local at = whole(s.at)
	if s.near == "asked" and checked == "" then
		checked = "asked, no answer yet"
		waiting = at
	end
	local ok, why = facts.exec(
		[[INSERT INTO wake_stretch (drive, at, ms, answer_ms, ended, busy, readings, written, partials, match, matched, said, trouble, near, checked, mic, level, peak, room, room_after)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)]],
		{
			M.NAME, at, whole(s.ms), whole(s.answer_ms), text(s.ended), if s.busy == true then 1 else 0,
			text(s.readings), text(s.written), text(s.partials), text(s.match), text(s.matched), text(s.said),
			text(s.trouble), text(s.near), checked, text(s.mic), whole(s.level), whole(s.peak), whole(s.room), whole(s.room_after),
		}
	)
	if not ok then
		log("a stretch of the drive's record could not be written", { why = tostring(why) })
	elseif count() >= MOST then
		-- Wordless stretches make way first, the oldest of them: those of
		-- earlier times, and of this one while it has no words at all.
		local drive = facts.query("SELECT began_at FROM wake_drive WHERE name = ?", { M.NAME })
		local before = if has_words() == false then 2 ^ 53 elseif drive and drive[1] then drive[1].began_at else 0
		facts.exec("DELETE FROM wake_stretch WHERE pk IN (SELECT pk FROM wake_stretch WHERE drive = ? AND at < ? AND "
			.. WORDLESS .. " ORDER BY at, pk LIMIT 500)", { M.NAME, before })
		if count() >= MOST then
			finish("the record is full")
		end
	end
end

-- Deletes the words whose time has come, and looks again while any are left.
function M.sync()
	if not facts.ready() then
		return
	end
	settle()
	local left = facts.query("SELECT at FROM wake_stretch UNION ALL SELECT at FROM wake_route LIMIT 1", {})
	if left == nil then
		-- Never silent: words that cannot be looked at cannot be deleted.
		log("the drive's record could not be read to delete it")
	elseif #left == 0 then
		return
	end
	local now = clock.wall_ms()
	local gone = 0
	local function delete(where: string, args: { any })
		for _, rows in { "wake_stretch", "wake_route" } do
			local ok, n = facts.exec("DELETE FROM " .. rows .. " WHERE " .. where, args)
			gone += if ok then n else 0
		end
	end
	delete("at <= ?", { now - KEEP_MS })
	local h: any = host
	-- (An older service has no such table: the week still ends them.)
	local read, rows = false, nil :: any
	if type(h.chat_query) == "function" then
		read, rows = pcall(h.chat_query, "SELECT drive, forget_at FROM wake_drive_read", {})
	end
	local soonest = LOOK
	if read and type(rows) == "table" then
		for _, r in rows do
			if type(r.forget_at) ~= "number" then
				continue
			elseif now >= r.forget_at then
				delete("drive = ? AND EXISTS (SELECT 1 FROM wake_drive WHERE name = ? AND ended_at > 0)", { r.drive, r.drive })
			else
				soonest = math.min(soonest, (r.forget_at - now) / 1000 + 1)
			end
		end
	end
	if gone > 0 then
		facts.exec("UPDATE wake_drive SET forgotten_at = ? WHERE ended_at > 0", { now })
		log("words of the drive's record deleted", { rows = gone })
	end
	if looking then
		host.cancel(looking)
	end
	looking = host.after(soonest, function()
		looking = nil
		M.sync()
	end)
end

facts.once_ready(M.sync)

return M
