--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- The bundle's two clocks, and the only place either is read
-- (scripts/check.py clocks holds that).
--
-- uptime() counts seconds on this device from a point of its own (the
-- host's monotonic clock: Android elapsedRealtime, iOS CACurrentMediaTime,
-- both from boot). It never jumps, so it is for how long something took
-- or how long ago it happened on this device, in memory. It means nothing
-- on another device or after a reboot: never store it, never write it to
-- sqlpipe, never compare it with a time from elsewhere.
--
-- wall() is the wall clock in Unix seconds, and wall_ms() a stamp for a
-- fact: wall time in milliseconds, each later than the last this device
-- made, so its facts keep the order they were written in. Anything stored,
-- written to sqlpipe or compared across devices uses these. The boot
-- clock went into shared stamps twice on 2026-12-14: topic choices
-- stamped 2.3 days into the Fold's uptime, and a usage chart that drew
-- empty on devices.

local M = {}

function M.uptime(): number
	return if host.now then host.now() else 0
end

-- os.time gives whole seconds; the fraction comes from uptime since load.
local wall_at_load = os.time()
local up_at_load = M.uptime()

function M.wall(): number
	return wall_at_load + math.max(0, M.uptime() - up_at_load)
end

-- Luau's os.time(table) interprets the civil fields as UTC. Use that
-- as a calendar, then undo the pad's local offset at the *target* hour.
-- Re-evaluate after shifting in case the first guess crossed a DST change.
local DAY = 24 * 60 * 60
local function local_instant(civil: number): number
	local candidate = civil
	for _ = 1, 3 do
		local delta = civil - os.time(os.date("*t", candidate) :: any)
		if delta == 0 then break end
		candidate += delta
	end
	return candidate
end

-- Iterate over *civil* days, converting each morning separately. The
-- service accepts through one calendar month (clamp e.g. Jan 31 to Feb 28).
function M.mornings(now: number): ({ any }, number)
	local here = os.date("*t", math.floor(now)) :: any
	local today = os.time({year = here.year, month = here.month, day = here.day, hour = 0})
	local days = {}
	for offset = 0, 31 do
		local civil = today + offset * DAY
		local date = os.date("!*t", civil) :: any
		local weekend = date.wday == 1 or date.wday == 7
		local at = local_instant(civil + (if weekend then 8 else 6) * 3600)
		table.insert(days, { at = at, day = date.day, weekday = date.wday, weekend = weekend })
		if date.month ~= here.month and (date.day == here.day or (os.date("!*t", civil + DAY) :: any).day == 1) then
			break
		end
	end
	return days, local_instant(today + 18 * 3600)
end

function M.wake_time(at: number, full: boolean?): string
	local date = os.date("*t", at) :: any
	local hour = (date.hour + 11) % 12 + 1
	local minute = if date.min == 0 then "" else string.format(":%02d", date.min)
	return string.format("%s %d %s, %d%s %s", os.date(if full then "%A" else "%a", at), date.day,
		os.date(if full then "%B %Y" else "%b", at), hour, minute, if date.hour < 12 then "am" else "pm")
end

-- MARK: Moments due
-- Something the pad shows or does that changes with the clock alone, with
-- nothing new in the replica (a held reply to be tried again, a bubble
-- that says it has been a while, a message given up on), is registered
-- here by name with the uptime it falls due, and cleared (at = nil) when
-- it no longer will. The chat reads its thread, and so redraws and
-- reconsiders, no later than the earliest moment registered (chat.luau,
-- next_read). Nothing time-based waits on a poll: an idle pad runs no
-- clock of its own (2026-12-19), and a moment no one registered would
-- wait for the 30 s backstop.
local due: { [string]: number } = {}

function M.due(name: string, at: number?)
	due[name] = at
end

-- The earliest moment still to come, or nil. Moments already reached are
-- dropped: the read that is asking now is the one that serves them.
function M.next_due(): number?
	local now = M.uptime()
	local soonest: number? = nil
	for name, at in due do
		if at <= now then
			due[name] = nil
		elseif soonest == nil or at < soonest then
			soonest = at
		end
	end
	return soonest
end

local last_ms = 0
function M.wall_ms(): number
	last_ms = math.max(math.floor(M.wall() * 1000), last_ms + 1)
	return last_ms
end

-- The service encodes Go times as RFC 3339 with a variable fraction.
-- Return the whole milliseconds immediately below and above the instant
-- (equal on a millisecond boundary). Round the fraction before adding
-- the epoch so even a single nanosecond past a boundary is distinguishable.
function M.transcript_ms(at: string): (number?, number?)
	local y, mo, d, h, m, s, tail = at:match("^(%d%d%d%d)%-(%d%d)%-(%d%d)T(%d%d):(%d%d):(%d%d)(.*)$")
	if not y then
		return nil, nil
	end
	local seconds = os.time({ year = tonumber(y), month = tonumber(mo), day = tonumber(d),
		hour = tonumber(h), min = tonumber(m), sec = tonumber(s) })
	if not seconds then
		return nil, nil
	end
	local fraction, zone = tail:match("^%.(%d+)(.*)$")
	zone = zone or tail
	if zone ~= "Z" then
		local sign, hours, minutes = zone:match("^([+-])(%d%d):(%d%d)$")
		if not sign then
			return nil, nil
		end
		local offset = (tonumber(hours) * 60 + tonumber(minutes)) * 60
		seconds += if sign == "+" then -offset else offset
	end
	local nanos = tonumber(string.sub((fraction or "") .. "000000000", 1, 9)) :: number
	local ms = nanos / 1000000
	return seconds * 1000 + math.floor(ms), seconds * 1000 + math.ceil(ms)
end

-- Whole days from 1970-01-01 to a civil date (proleptic Gregorian; Howard
-- Hinnant's days_from_civil), so an RFC 3339 time is read as the instant it
-- names whatever this device's time zone is.
local function days_from_civil(year: number, month: number, day: number): number
	if month <= 2 then
		year -= 1
	end
	local era = math.floor(year / 400)
	local yoe = year - era * 400
	local mp = (month + 9) % 12
	local doy = math.floor((153 * mp + 2) / 5) + day - 1
	local doe = yoe * 365 + math.floor(yoe / 4) - math.floor(yoe / 100) + doy
	return era * 146097 + doe - 719468
end

-- The instant an RFC 3339 time names, in Unix seconds, or nil when it is
-- not one. (transcript_ms above is for ordering; this is for showing.)
function M.epoch(at: string): number?
	local y, mo, d, h, mi, s, tail = at:match("^(%d%d%d%d)%-(%d%d)%-(%d%d)T(%d%d):(%d%d):(%d%d)(.*)$")
	if not y then
		return nil
	end
	local zone = tail:gsub("^%.%d+", "")
	local offset = 0
	if zone ~= "Z" then
		local sign, hours, minutes = zone:match("^([+-])(%d%d):(%d%d)$")
		if not sign then
			return nil
		end
		offset = (tonumber(hours) :: number * 60 + tonumber(minutes) :: number) * 60
		if sign == "-" then
			offset = -offset
		end
	end
	local days = days_from_civil(tonumber(y) :: number, tonumber(mo) :: number, tonumber(d) :: number)
	return days * 86400 + (tonumber(h) :: number) * 3600 + (tonumber(mi) :: number) * 60 + (tonumber(s) :: number) - offset
end

-- The local calendar day of a Unix time, as a key. Asked of the same
-- minute again it answers from memory: a transcript asks once per message.
local day_minute, day_key = -1, ""
function M.day(at: number): string
	local minute = math.floor(at / 60)
	if minute ~= day_minute then
		day_minute, day_key = minute, os.date("%Y-%m-%d", math.floor(at)) :: string
	end
	return day_key
end

-- When a message was written, to show beside it, in this device's local
-- time: HH:MM for today, and for an earlier (or later) day its short date
-- on a line above the time. nil when `at` is not a time.
function M.stamp(at: string, now: number): string?
	local t = M.epoch(at)
	if t == nil then
		return nil
	end
	local time = os.date("%H:%M", math.floor(t)) :: string
	if os.date("%Y-%m-%d", math.floor(t)) == M.day(now) then
		return time
	end
	return (os.date("%d %b", math.floor(t)) :: string) .. "\n" .. time
end

return M
