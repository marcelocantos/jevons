--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- The owner's car as its own telemetry reports it (docs/design/tesla.md):
-- where it is navigating to, when it gets there, the battery it will have,
-- its range and whether it is charging. The Mac follows the car's feed and
-- writes the facts into the chat database (car_vehicle, car_fact,
-- car_source; teslacar.go); this module only reads them. Nothing about
-- the car is kept on the device.
--
-- M.summary is the spoken answer to "trip status", "car status", "how long
-- to go", "how far to go" and "will I make it" (voicecmd.luau): one or two
-- sentences, the first one the answer.
--
-- Tesla's units: minutes, miles, percent, hours (TimeToFullCharge).
-- Distances are said in kilometres.

local clock = require("clock")

local M = {}

local KM_PER_MILE = 1.609344
-- A car not heard from for this long is "last heard" rather than now.
local STALE_SECONDS = 10 * 60

type Fact = { kind: string, value: string, at: number }
type Car = { id: string, name: string, streaming: boolean, seen_at: number, facts: { [string]: Fact } }

local function query(sql: string): { any }
	local ok, rows = pcall(host.chat_query, sql, {})
	if ok and type(rows) == "table" then
		return rows
	end
	return {}
end

local function cars(): { Car }
	local out: { Car } = {}
	local by: { [string]: Car } = {}
	for _, r in query("SELECT id, name, streaming, seen_at FROM car_vehicle ORDER BY seen_at DESC") do
		local c: Car = { id = r.id, name = r.name or "", streaming = r.streaming == 1, seen_at = r.seen_at or 0, facts = {} }
		table.insert(out, c)
		by[r.id] = c
	end
	for _, r in query("SELECT car, field, kind, value, at FROM car_fact") do
		local c = by[r.car]
		if c then
			c.facts[r.field] = { kind = r.kind, value = r.value, at = r.at or 0 }
		end
	end
	return out
end

-- What each number may be to be believed (Tesla's units). A row is input
-- from outside the Mac: a value that is not finite or is out of these
-- bounds is read as absent, so it can never reach the speech formatting.
local MAX_ANY = 1e6
local BOUNDS: { [string]: { number } } = {
	MinutesToArrival = { 0, 100000 },
	MilesToArrival = { 0, 100000 },
	RouteTrafficMinutesDelay = { 0, 100000 },
	ExpectedEnergyPercentAtTripArrival = { -100, 100 },
	Soc = { 0, 100 },
	BatteryLevel = { 0, 100 },
	ChargeLimitSoc = { 0, 100 },
	EstBatteryRange = { 0, 10000 },
	TimeToFullCharge = { 0, 1000 },
}

local function num(c: Car, field: string): number?
	-- A car told to prefer typed values sends numbers; one that is not
	-- sends some as text. Either reads as a number here.
	local f = c.facts[field]
	if f and f.kind ~= "invalid" then
		local n = tonumber(f.value)
		if n == nil or n ~= n then
			return nil
		end
		local bounds = BOUNDS[field]
		local lo = if bounds then bounds[1] else -MAX_ANY
		local hi = if bounds then bounds[2] else MAX_ANY
		if n < lo or n > hi then
			return nil
		end
		return n
	end
	return nil
end

local function str(c: Car, field: string): string?
	local f = c.facts[field]
	if f and f.kind ~= "invalid" and f.value ~= "" then
		return f.value
	end
	return nil
end

local function trip(c: Car): boolean
	return str(c, "DestinationName") ~= nil and num(c, "MinutesToArrival") ~= nil
end

-- The car the owner means: one on a trip, else the one heard from last.
local function pick(list: { Car }): Car?
	for _, c in list do
		if trip(c) then
			return c
		end
	end
	return list[1]
end

function M.any(): boolean
	return #query("SELECT id FROM car_vehicle LIMIT 1") > 0
end

local function minutes(m: number): string
	local n = math.max(1, math.floor(m + 0.5))
	if n < 60 then
		return if n == 1 then "1 minute" else n .. " minutes"
	end
	local h, rest = n // 60, n % 60
	local hours = if h == 1 then "1 hour" else h .. " hours"
	if rest == 0 then
		return hours
	end
	return hours .. " " .. (if rest == 1 then "1 minute" else rest .. " minutes")
end

local function km(miles: number): string
	local k = miles * KM_PER_MILE
	if k < 10 then
		return string.format("%.1f km", k)
	end
	return string.format("%d km", math.floor(k + 0.5))
end

local function pct(p: number): string
	return string.format("%d%%", math.floor(p + 0.5))
end

local CHARGE_WORDS: { [string]: string } = {
	DetailedChargeStateCharging = "charging",
	DetailedChargeStateComplete = "finished charging",
	DetailedChargeStateStopped = "plugged in, not charging",
	DetailedChargeStateStarting = "starting to charge",
	DetailedChargeStateNoPower = "plugged in with no power",
}

-- The answer, as said aloud.
function M.summary(): string
	local list = cars()
	local c = pick(list)
	if c == nil then
		return "No car is reporting yet."
	end
	local name = if c.name ~= "" then c.name else "The car"
	local parts: { string } = {}
	local battery = num(c, "Soc") or num(c, "BatteryLevel")
	if trip(c) then
		local dest = str(c, "DestinationName") :: string
		local line = dest .. " in " .. minutes(num(c, "MinutesToArrival") :: number)
		local miles = num(c, "MilesToArrival")
		if miles then
			line ..= ", " .. km(miles)
		end
		local delay = num(c, "RouteTrafficMinutesDelay")
		if delay and delay >= 1 then
			line ..= ", " .. minutes(delay) .. " of it traffic"
		end
		table.insert(parts, line .. ".")
		local arrive = num(c, "ExpectedEnergyPercentAtTripArrival")
		if arrive then
			table.insert(parts, "You'll arrive with " .. pct(arrive) .. " battery.")
		end
	else
		local state = c.facts.DetailedChargeState
		local words = state and CHARGE_WORDS[state.value]
		local line = name
		if words then
			line ..= " is " .. words
		end
		if battery then
			line ..= (if words then " at " else " is at ") .. pct(battery)
		end
		local range = num(c, "EstBatteryRange")
		if range then
			line ..= ", " .. km(range) .. " of range"
		end
		if state and state.value == "DetailedChargeStateCharging" then
			local hours = num(c, "TimeToFullCharge")
			local limit = num(c, "ChargeLimitSoc")
			if hours and hours > 0 then
				line ..= ", full" .. (if limit then " to " .. pct(limit) else "") .. " in " .. minutes(hours * 60)
			end
		end
		table.insert(parts, line .. ".")
		if c.streaming and str(c, "DestinationName") == nil and c.facts.DestinationName then
			table.insert(parts, "No destination set.")
		end
	end
	local problem = query("SELECT problem FROM car_source WHERE pk = 1")[1]
	local ago = clock.wall() - (c.seen_at / 1000)
	if c.seen_at > 0 and ((problem and problem.problem ~= "") or (not c.streaming and ago > STALE_SECONDS)) then
		table.insert(parts, "Last heard " .. minutes(ago / 60) .. " ago.")
	end
	return table.concat(parts, " ")
end

return M
