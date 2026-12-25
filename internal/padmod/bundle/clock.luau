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

-- os.time is the wall clock in whole seconds; the fraction comes from uptime
-- since the two were last read together (the anchor). The anchor is not kept
-- for the life of the app: iOS's uptime stops while the device sleeps, so a
-- wall clock counted from one anchor ran slow by every sleep since the app
-- started, and nothing reloaded it (the review of 2026-12-23); and an owner or
-- the network putting the device's clock right was not seen until the app
-- started again. So every read checks the count against os.time, and anchors
-- again when the count has fallen behind it (a sleep, or the first tick of a
-- second, which also takes the anchor's own error out) or run more than
-- AHEAD_S past it (the clock was put back).
local AHEAD_S = 2
local wall_anchor = os.time()
local up_anchor = M.uptime()

-- How far ahead of the clock that vouches for it a time may be: the same as
-- the service allows a device (deviceClockSlack in service/deviceclock.go;
-- TestPadAndServiceShareOneClockSlack holds the two equal). See "Whose time
-- it is" below.
M.SLACK_MS = 60000

-- The latest the wall clock has read, and how many times it has since been
-- seen put back by more than the slack.
local wall_high = 0
local turned_back = 0
-- How many times the latest time the service holds has gone down (M.heard).
-- A row this device wrote that the older time vouched for may be a stray under
-- the new one.
local lowered = 0

function M.wall(): number
	local up, now = M.uptime(), os.time()
	local at = wall_anchor + math.max(0, up - up_anchor)
	if at < now or at > now + AHEAD_S then
		wall_anchor, up_anchor, at = now, up, now
	end
	if at > wall_high then
		wall_high = at
	elseif at < wall_high - M.SLACK_MS / 1000 then
		wall_high = at
		turned_back += 1
	end
	return at
end

-- How many times the times a row is judged by have been seen to go back since
-- the app started: this clock put back by more than the slack, or the latest
-- time the service holds gone down (M.heard). Rows this device wrote before
-- then can be strays now (see "Whose time it is"): a module that deals with
-- its strays once looks again when this has changed.
function M.turned_back(): number
	M.wall()
	return turned_back + lowered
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

-- Each later than the last, also when the clock steps back a little. A last
-- stamp further ahead of the clock than the slack was made while the clock
-- ran fast, before it was put back: it is no floor for this one, or every
-- stamp would stay as far ahead as the clock had been.
local last_ms = 0
function M.wall_ms(): number
	local now = math.floor(M.wall() * 1000)
	if last_ms > now + M.SLACK_MS then
		last_ms = 0
	end
	last_ms = math.max(now, last_ms + 1)
	return last_ms
end

-- MARK: Whose time it is
-- A fact's time orders it against the same fact written elsewhere: the later
-- choice stands. A time has one of two origins, and every reader of one says
-- which by the function it passes it through. There is no function here that
-- takes a time without saying whose it is.
--
-- The service's (M.heard, or M.replicated for its replica): read from what
-- it holds now, source by source, so a time it lowers comes down here too, and
-- from a replica only once that is live. The service takes no time
-- from a device that is more than its slack ahead of its own clock, and holds
-- its own stored times to that clock when it starts (service/deviceclock.go),
-- so a time it holds is one it vouches for whatever this device's clock says.
-- This device's clock may be slow (a clock set wrong; an iOS uptime that
-- stopped in a sleep, before M.wall watched for it): the service's time is
-- then ahead of this clock, and is still the one a new choice must be later
-- than. It is never tested against this device's clock.
--
-- This device's own (M.kept, M.stray): read back from a row it wrote. It is
-- vouched for when it is no further than SLACK_MS ahead of this device's
-- clock, or of the latest time the service has told it: a row written to beat
-- a service time on a slow clock is ahead of the clock and not of that. One
-- further ahead than either is a stray: this device wrote it while its clock
-- ran fast, the service did not take it, and carried on to later facts it
-- would date each of them as far ahead and leave this device unheard long
-- after its clock was put right. A stray is never carried. What becomes of
-- its row is the fact's own (docs/sqlpipe-model.md, "Device clocks").
--
-- A new choice is stamped M.choice_ms(): the wall clock, or one past the latest
-- time heard, kept or stamped if that is later. So a choice made here is
-- later than everything this device had seen when it was made, on a slow
-- clock as on a right one, and two in one millisecond keep their order.
--
-- A module that reads its own rows hears the service's rows of the same fact
-- first: the own rows are judged against what was heard.

local heard_ms = 0 -- the latest time the service holds now, over every source (heard_by)
local order_ms = 0 -- the latest time heard, kept or stamped (M.choice_ms)
-- The latest time each source of the service's holds, as of the last time it was
-- read. A source is one table or one message the service tells this device
-- (a module names its own). It is replaced when read again, not raised: the
-- service lowers a time it holds (it holds its own to its clock when it
-- starts, service/deviceclock.go), and one this device went on to stamp past
-- would be refused until the app restarted.
local heard_by: { [string]: number } = {}
-- Notes the latest time a source of the service's holds now, and returns it
-- (0 when it is not a time). It replaces what the source held before.
function M.heard(source: string, at: any): number
	local t = tonumber(at) or 0
	if heard_by[source] == t then
		return t
	end
	heard_by[source] = t
	local top = 0
	for _, v in heard_by do
		if v > top then
			top = v
		end
	end
	if top < heard_ms then
		lowered += 1
	end
	heard_ms = top
	order_ms = math.max(order_ms, t)
	return t
end

-- Whether the chat replica is live: its rows are the service's as of its last
-- sync. Before then it holds the copy the device kept, whatever the service
-- has done since. A host with no such answer is taken to be live (a host
-- built without a replica holds no rows to read).
function M.replica_live(): boolean
	local h: any = host
	if not h.chat_info then
		return true
	end
	local ok, info = pcall(h.chat_info)
	return ok and type(info) == "table" and info.state == "live"
end

-- As M.heard, for the latest time of a source read from the chat replica. A
-- replica that is not live holds a copy that may be old, which the service
-- has since lowered or dropped, and tells nothing yet: the source keeps what
-- it last held. A read that found no rows says so with 0, which is a time.
function M.replicated(source: string, at: any): number
	if not M.replica_live() then
		return tonumber(at) or 0
	end
	return M.heard(source, at)
end

-- The latest time a row of this device's own may carry and be vouched for.
-- For a statement that finds the strays of a table (`WHERE at > ?`).
function M.vouched(): number
	return math.max(math.floor(M.wall() * 1000), heard_ms) + M.SLACK_MS
end

-- Whether a time this device wrote is a stray.
function M.stray(at: any): boolean
	return (tonumber(at) or 0) > M.vouched()
end

-- A time read back from a row this device wrote: the time, noted so that the
-- next stamp is later than it, or nil when it is a stray.
function M.kept(at: any): number?
	local t = tonumber(at) or 0
	if t > M.vouched() then
		return nil
	end
	order_ms = math.max(order_ms, t)
	return t
end

-- The time of a choice made here, now. The latest time kept or stamped is
-- held to the same test as a row's (M.stray): one stamped while the clock ran
-- fast is not carried once the clock is put back.
function M.choice_ms(): number
	local now = math.floor(M.wall() * 1000)
	if order_ms > math.max(now, heard_ms) + M.SLACK_MS then
		order_ms = heard_ms
	end
	order_ms = math.max(now, order_ms + 1)
	return order_ms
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
