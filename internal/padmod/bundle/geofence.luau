-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- One immutable rule revision, one trip. No clock, host, storage or effects.
-- Coordinates are metres in the same local plane. Times are seconds.
-- See docs/design/geofences.md for the wire grammar and trip boundary.
local M = {}

-- A candidate approach samples every ten seconds. Allow two lost samples.
local GAP, WINDOW, MIN_SPAN = 30, 60, 20
local MIN_FIXES = 3 -- a segment plus a second independent advance
local MAX_ERROR, MAX_SPEED = 50, 70 -- metres, m/s (LocationRate.FASTEST_MPS)
local MAX_NODES, MAX_DEPTH, MAX_POINTS = 64, 12, 128
local DAY = 24 * 60
local modes = { car = true, foot = true, bike = true, still = true }

local function finite(x)
	return type(x) == "number" and math.abs(x) < math.huge
end

local function positive(x)
	return finite(x) and x > 0
end

local function array(t, min, max)
	assert(type(t) == "table" and #t >= min and #t <= max, "wrong arity")
	local n = 0
	for k in t do
		assert(finite(k) and k % 1 == 0 and k >= 1 and k <= #t, "expected an array")
		n += 1
	end
	assert(n == #t, "sparse array")
end

local function distance(x, y)
	return math.sqrt(x*x + y*y)
end

local function line(points, closed)
	array(points, if closed then 3 else 2, MAX_POINTS)
	local edges = {}
	local length = 0
	for i, b in ipairs(points) do
		array(b, 2, 2)
		assert(finite(b[1]) and finite(b[2]), "invalid point")
		if closed or i > 1 then
			local a = points[if i == 1 then #points else i-1]
			local dx, dy = b[1]-a[1], b[2]-a[2]
			local len = distance(dx, dy)
			assert(positive(len), "invalid edge")
			table.insert(edges, { x=a[1], y=a[2], dx=dx, dy=dy, len=len, start=length })
			length += len
		end
	end
	return edges, length
end

-- Distance to the nearest segment and progress along the line. Even-odd
-- parity is used only for closed boundaries.
local function project(edges, f)
	local best, along, inside = math.huge, 0, false
	for _, e in edges do
		local x, y = f.x-e.x, f.y-e.y
		local u = math.clamp((x*e.dx + y*e.dy)/(e.len*e.len), 0, 1)
		local d = distance(x-u*e.dx, y-u*e.dy)
		if d < best then
			best, along = d, e.start + u*e.len
		end
		if (y < 0) ~= (y < e.dy) and x < y*e.dx/e.dy then
			inside = not inside
		end
	end
	return best, along, inside
end

local function boundary(shape)
	if shape[1] == "circle" then
		array(shape, 4, 4)
		local x, y, radius = shape[2], shape[3], shape[4]
		assert(finite(x) and finite(y) and positive(radius), "invalid circle")
		return function(f) return radius - distance(f.x-x, f.y-y) end
	end
	assert(shape[1] == "polygon", "unknown shape")
	array(shape, 2, 2)
	local edges = line(shape[2], true)
	return function(f)
		local d, _, inside = project(edges, f)
		return if inside then d else -d
	end
end

local function place(p)
	for k in p do
		assert(k == "shape" or k == "route" or k == "width", "unknown place field")
	end
	assert((p.route == nil) == (p.width == nil), "expected both route and width")
	local signed = boundary(p.shape)
	if p.route == nil then return { signed=signed } end
	local edges, length = line(p.route, false)
	local last = p.route[#p.route]
	assert(positive(p.width) and signed({x=last[1], y=last[2]}) >= 0, "route must end at destination")
	return { signed=signed, edges=edges, length=length, width=p.width }
end

-- Only the distinctive part of an approach belongs in the route. A single
-- crossing, reverse travel, a pause or a fix straddling its edge is insufficient.
local function approach(p, s, old, f)
	local d, along = project(p.edges, f)
	s.offRoute = d - f.acc > p.width
	if d + f.acc > p.width or along <= f.acc or along >= p.length-f.acc then return end
	local history = {}
	local prev = old.history and old.history[#old.history]
	if prev and along > prev.along + prev.acc + f.acc
		and along-prev.along <= MAX_SPEED*(f.at-prev.at) + prev.acc + f.acc then
		for _, a in old.history do
			if f.at-a.at <= WINDOW then table.insert(history, a) end
		end
	end
	table.insert(history, { at=f.at, along=along, acc=f.acc })
	s.history = history
	local first = history[1]
	if #history >= MIN_FIXES and f.at-first.at >= MIN_SPAN then
		local speed = (along-first.along)/(f.at-first.at)
		s.eta = (p.length-along)/speed
	end
end

local function observe(p, old, f)
	local margin = p.signed(f)
	local s = { stable=old.stable, origin=old.origin, from=old.from }
	if math.abs(margin) > f.acc then
		local inside = margin > 0
		s.sample = inside
		if old.sample == inside then
			s.inside = inside
			s.enter = old.stable == false and inside
			s.exit = old.stable == true and not inside
			s.stable = inside
			if inside then s.since = old.since or old.sampleAt end
			if s.origin == nil then s.origin = inside end
			if not s.origin then s.from = false elseif s.exit then s.from = true end
		end
		s.sampleAt = f.at
	end
	if p.edges then approach(p, s, old, f) end
	return s
end

local function clock(m)
	return string.format("%02d:%02d", math.floor(m/60), m%60)
end

local function compile(rule, catalog)
	assert(type(rule) == "table" and type(catalog) == "table", "expected rule and places")
	for k in rule do
		assert(k == "when" or k == "repeatAfter" or k == "action", "unknown rule field")
	end
	local cooldown, action = rule.repeatAfter, rule.action
	assert(cooldown == nil or positive(cooldown), "invalid repeat interval")
	assert(type(action) == "string" and action:match("^[%w_-]+$"), "expected action id")
	local places, nodes = {}, 0
	local known = {}
	for id in catalog do known[id] = true end
	local leaves = {}
	local parse
	local function predicate(expr, depth)
		nodes += 1
		assert(nodes <= MAX_NODES and depth <= MAX_DEPTH, "expression too large")
		array(expr, 2, MAX_NODES)
		local op, a, b, c = expr[1], expr[2], expr[3], expr[4]
		if op == "all" or op == "any" then
			local tests, words = {}, {}
			for i=2,#expr do
				tests[i-1], words[i-1] = parse(expr[i], depth+1)
			end
			local decisive = op == "any"
			return function(state, f)
				local unknown = false
				for _, test in tests do
					local v = test(state, f)
					if v == decisive then return v end
					if v == nil then unknown = true end
				end
				if not unknown then return not decisive end
				return nil
			end, "(" .. table.concat(words, if decisive then " or " else " and ") .. ")"
		elseif op == "not" then
			array(expr, 2, 2)
			local test, words = parse(a, depth+1)
			return function(state, f)
				local v = test(state, f)
				if v ~= nil then return not v end
				return nil
			end, "not " .. words
		elseif op == "motion" then
			array(expr, 2, 2)
			assert(modes[a], "invalid motion")
			return function(_, f)
				if modes[f.motion] then return f.motion == a end
				return nil
			end, ({car="in a car", foot="on foot", bike="on a bike", still="stationary"})[a]
		elseif op == "time" then
			array(expr, 4, 4)
			assert(type(a) == "string" and a:match("^[1-7]+$"), "expected ISO weekdays")
			assert(finite(b) and finite(c) and b%1 == 0 and c%1 == 0 and b >= 0 and b < c and c <= DAY, "bad time range")
			local names = {"Mon","Tue","Wed","Thu","Fri","Sat","Sun"}
			local days = {}
			for i, name in names do
				if a:find(tostring(i)) then table.insert(days, name) end
			end
			return function(_, f)
				if not finite(f.day) or f.day%1 ~= 0 or f.day < 1 or f.day > 7
					or not finite(f.minute) or f.minute < 0 or f.minute >= DAY then return nil end
				return a:find(tostring(f.day)) ~= nil and f.minute >= b and f.minute < c
			end, table.concat(days, "/") .. " " .. clock(b) .. "–" .. clock(c)
		end
		assert(type(a) == "string" and a:match("^[%w_-]+$") and catalog[a], "unknown place")
		places[a] = places[a] or place(catalog[a])
		if op == "destination" then
			array(expr, 2, 2)
			return function(_, f)
				if known[f.destination] then return f.destination == a end
				return nil
			end, "you chose " .. a .. " as this trip's destination"
		elseif op == "dwell" then
			array(expr, 3, 3)
			assert(positive(b), "invalid dwell")
			return function(state, f)
				local s = state[a]
				if s.inside == nil then return nil end
				return s.inside and f.at-s.since >= b
			end, "at " .. a .. " for at least " .. b .. " seconds"
		elseif op == "eta" or op == "likely" then
			assert(places[a].edges, "missing approach")
			if op == "likely" then
				array(expr, 2, 2)
				return function(state) return if state[a].eta then true elseif state[a].offRoute then false else nil end, "heading for " .. a
			end
			array(expr, 4, 4)
			assert(finite(b) and b >= 0 and positive(c) and b < c, "invalid arrival range")
			return function(state)
				local eta = state[a].eta
				if eta then return eta >= b and eta <= c end
				return nil
			end, b .. "–" .. c .. " seconds from " .. a
		end
		array(expr, 2, 2)
		local label = ({inside="inside ", enter="entering ", exit="leaving ", from="coming from "})[op]
		assert(label, "unknown predicate")
		return function(state) return state[a][op] end, label .. a
	end

	-- Keep the same leaf tests for inspection. Explain on demand, outside
	-- the hot path, without recording the fix or the full state.
	parse = function(expr, depth)
		local test, words = predicate(expr, depth)
		local op = expr[1]
		if op ~= "any" and op ~= "all" and op ~= "not" then
			table.insert(leaves, { test=test, words=words })
		end
		return test, words
	end
	local test, words = parse(rule.when, 1)
	local function explain(state, f)
		if not state.fix or type(f) ~= "table" or state.at ~= f.at then return {} end
		local facts = {}
		for i, leaf in leaves do
			local value = leaf.test(state.places, f)
			facts[i] = { condition=leaf.words, value=if value == nil then "unknown" else tostring(value) }
		end
		return facts
	end
	local function step(previous, f)
		local old = previous or {}
		if type(f) ~= "table" or not finite(f.at) or f.at % 1 ~= 0 or (old.at and f.at <= old.at) then
			return old, { reason="out of order" }
		end
		local nextState = { at=f.at, fired=old.fired, places={} }
		-- Trip identity survives a tunnel. Edge, dwell and speed evidence do not.
		for id, prior in old.places or {} do
			nextState.places[id] = { origin=prior.origin, from=prior.from }
		end
		if not finite(f.x) or not finite(f.y) or not positive(f.acc) or f.acc > MAX_ERROR
			or not finite(f.age) or f.age < 0 or f.age > GAP then
			return nextState, { reason="stale or inaccurate" }
		end
		local gap = old.at and f.at-old.at > GAP
		if old.fix and not gap and distance(f.x-old.fix.x, f.y-old.fix.y) > MAX_SPEED*(f.at-old.at)+old.fix.acc+f.acc then
			return nextState, { reason="jump" }
		end
		nextState.fix = { x=f.x, y=f.y, acc=f.acc }
		for id, p in places do
			local prior = (if gap then nextState.places[id] else old.places and old.places[id]) or {}
			nextState.places[id] = observe(p, prior, f)
		end
		local match = test(nextState.places, f)
		local result = { reason=if match == nil then "uncertain" else "no match", gap=gap }
		if match then
			if old.fired and (not cooldown or f.at-old.fired < cooldown) then
				result.reason = "cooldown"
			else
				nextState.fired = f.at
				result.action, result.reason = action, "matched"
			end
		end
		return nextState, result
	end
	local conditions = {}
	for i, leaf in leaves do conditions[i] = leaf.words end
	return { step=step, explain=explain, conditions=conditions, action=action, words=words .. (if cooldown then " every " .. cooldown .. " seconds at most" else " once per trip") }
end

-- A bad proposal produces a diagnostic, never a partially enabled rule.
function M.compile(rule, catalog)
	local ok, program = pcall(compile, rule, catalog)
	if ok then return program end
	return nil, program
end

return M
