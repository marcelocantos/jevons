-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- How long until home, judged from fixes alone, for "tell my wife when I'm
-- 5 minutes from home" (docs/design/near-home.md). No clock, host, storage
-- or effects: nearhome.luau feeds it and acts on what it says, and
-- internal/webpad/luau/nearing_test.mjs replays invented drives through it.
--
-- A fix is {t, x, y, acc, age}: seconds on one steady clock, metres east
-- and north of home, the fix's own error radius, and its age in seconds.
--
-- There is no route here, so the time left is an estimate: the straight
-- distance to home over the speed at which that distance has been closing.
-- Closing speed is taken over the last WINDOW seconds, stops included, so
-- waiting at a red light makes home further away in time, not nearer. The
-- last LOCAL_M metres are assumed to close no faster than LOCAL_MPS, and
-- the TOWN_M before them no faster than TOWN_MPS, whatever the road before
-- them: nobody arrives home at motorway speed, and a motorway's exit is
-- followed by lights.
local M = {}

local TARGET = 300 -- seconds: "5 minutes from home"
local WINDOW, MIN_SPAN = 100, 40 -- seconds of fixes a speed is taken over
local LOCAL_M, LOCAL_MPS = 1500, 9
local TOWN_M, TOWN_MPS = 4500, 12 -- metres from home, lights included
local SLOWEST = 1 -- m/s of closing below which nobody is on their way
local FASTEST = 33 -- m/s, for how soon to look when there is no speed yet
local MAX_SPEED = 70 -- m/s between fixes, plus their errors (LocationRate.FASTEST_MPS)
local MAX_ERROR, SURE_ERROR, MAX_AGE = 150, 75, 30
local GAP = 150 -- seconds without a usable fix that break a run of them
local AGAIN = 2 -- fixes in a row that must agree before saying so
local CLOSEST, FURTHEST, WAITING = 10, 120, 60 -- seconds between looks
local PARKED_M = 4000 -- metres within which a parked owner is looked at twice as often

M.TARGET = TARGET

local function finite(x: any): boolean
	return type(x) == "number" and x == x and math.abs(x) < math.huge
end

local function length(x: number, y: number): number
	return math.sqrt(x * x + y * y)
end

-- Seconds to home from d metres out at speed m/s, slowed as above.
local function time(d: number, speed: number): number
	return math.min(d, LOCAL_M) / math.min(speed, LOCAL_MPS)
		+ math.clamp(d - LOCAL_M, 0, TOWN_M - LOCAL_M) / math.min(speed, TOWN_MPS)
		+ math.max(0, d - TOWN_M) / speed
end

-- How long a look can wait when the owner may be d metres out: a quarter
-- of the time before five minutes could come, driving fast from now.
local function wait(d: number): number
	return math.clamp((time(math.max(0, d), FASTEST) - TARGET) / 4, CLOSEST, FURTHEST)
end

-- radius: of the place called home, in metres. Inside it is arrival.
function M.new(radius: number): any
	return { radius = radius, history = {}, near = 0, inside = 0 }
end

-- Takes one fix. Answers:
--   fire     the owner is about 5 minutes from home, and on their way
--   arrived  the owner is home
--   eta      seconds left by the estimate, when there is one
--   every    how many seconds from now the next fix is worth having
--   reason   why, for tests: "poor", "jump", "gap", "waiting", "still",
--            "away", "closing", "near", "arrived"
function M.step(s: any, f: any): any
	local last = s.history[#s.history]
	if type(f) ~= "table" or not finite(f.t) or not finite(f.x) or not finite(f.y) or not finite(f.acc)
		or f.acc <= 0 or (last and f.t <= last.t) or (s.odd and f.t <= s.odd.t) then
		return { every = CLOSEST, reason = "poor" }
	end
	local d = length(f.x, f.y)
	if f.acc > MAX_ERROR or not finite(f.age) or f.age < 0 or f.age > MAX_AGE then
		-- Too rough to judge by. It still says how soon a good one could
		-- matter: if home may be close, look closely, which asks for GPS.
		return { every = wait(d - f.acc), reason = "poor" }
	end
	local reason: string? = nil
	if last then
		local dt = f.t - last.t
		local function far(a: any): boolean
			return length(f.x - a.x, f.y - a.y) > MAX_SPEED * (f.t - a.t) + a.acc + f.acc
		end
		if dt > GAP then
			reason = "gap"
			s.history = {}
		elseif far(last) then
			-- Not where the run of fixes was heading. One wild fix is set
			-- aside and the run goes on; a second that agrees with the first
			-- means the run was the wrong one, and it starts again from them.
			reason = "jump"
			local odd = s.odd
			s.odd = { t = f.t, x = f.x, y = f.y, d = d, acc = f.acc }
			if not odd or far(odd) then
				return { every = CLOSEST, reason = reason }
			end
			s.history = { odd }
		end
		if reason then
			s.near, s.inside = 0, 0
		end
	end
	s.odd = nil
	if d + f.acc <= s.radius then
		return { arrived = true, every = CLOSEST, reason = "arrived" }
	elseif d <= s.radius and f.acc <= SURE_ERROR then
		s.inside += 1
		if s.inside >= AGAIN then
			return { arrived = true, every = CLOSEST, reason = "arrived" }
		end
	else
		s.inside = 0
	end
	local history = {}
	for _, p in s.history do
		if f.t - p.t <= WINDOW then table.insert(history, p) end
	end
	table.insert(history, { t = f.t, x = f.x, y = f.y, d = d, acc = f.acc })
	s.history = history
	local base = history[1]
	local span = f.t - base.t
	local eta: number? = nil
	local agreed = false
	if span >= MIN_SPAN then
		-- Closing speed from each of the three oldest fixes far enough back,
		-- and the middle one taken: a wild fix that passed as possible is
		-- then outvoted wherever it sits. With two, the slower. One alone
		-- is enough to pace the looks by, and not enough to tell her on.
		local speeds = {}
		for i = 1, math.min(3, #history - 1) do
			local p = history[i]
			local over = f.t - p.t
			if over < MIN_SPAN then break end
			local progress = p.d - d
			table.insert(speeds, if progress > p.acc + f.acc then progress / over else 0)
		end
		table.sort(speeds)
		local speed = speeds[(#speeds + 1) // 2]
		agreed = #speeds >= 2
		if speed >= SLOWEST then
			eta = time(d, speed)
			reason = reason or "closing"
		elseif length(f.x - base.x, f.y - base.y) <= base.acc + f.acc + 15 then
			reason = reason or "still"
		else
			reason = reason or "away"
		end
	end
	if eta and agreed and eta <= TARGET and f.acc <= SURE_ERROR and d > s.radius then
		s.near += 1
	else
		s.near = 0
	end
	-- The next look. A slow stretch or a red light says nothing of how
	-- fast the owner sets off again, so the estimate may only bring the
	-- look forward of what distance alone allows, never put it off.
	local every = wait(d - f.acc)
	if eta then
		every = math.min(every, math.clamp((eta - TARGET) / 6, CLOSEST, WAITING))
	elseif reason == "still" then
		-- Parked. Setting off shows within one look; near home that look
		-- must come soon enough to still say five minutes.
		every = math.max(every, if d < PARKED_M then WAITING / 2 else WAITING)
	end
	if s.near >= AGAIN then
		return { fire = true, eta = eta, every = CLOSEST, reason = "near" }
	end
	return { eta = eta, every = every, reason = reason or "waiting" }
end

return M
