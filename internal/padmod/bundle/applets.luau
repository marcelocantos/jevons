--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Applets (docs/design/applets.md): small Luau programs an agent hands the
-- pad with `jevons applet`, without an app or bundle release. The service
-- keeps them by name and writes one `applet` row each into the chat
-- replica: the source, whether the agent wants it running, the agent's
-- desired state (JSON) and when it last asked for its sheet. Latest wins;
-- nothing here is a queue.
--
-- An applet runs while the agent wants it running (headless, no sheet) or
-- while its sheet is up. It runs in an environment of its own, made by the
-- host's `loadapplet`: it sees the standard libraries and the `applet`
-- table below, and never `host`, `require`, another module, the replicas,
-- secret cards, screenshots, credentials or the conversation. What it can
-- do on the pad is exactly what `applet` offers: timers, alert sounds, a
-- vibration, keeping the pad awake, a status report for the agent, and a
-- sheet of plain text, buttons and toggles.
--
-- This device says how each applet stands in its own `applet_status` row
-- (running, shown, the applet's report, a problem), which the service
-- reads for `jevons applet list`. The owner closing the sheet is that
-- row's `closed`: the shown_at it closed. The owner stopping it
-- (active.luau's sheet) is its `stopped`: the started_at it stopped. All else is local state, gone
-- with a restart, when a running applet simply starts again.

local M = {}

local S = require("state")
local clock = require("clock")
local facts = require("facts")
local system = require("system")
local decide = require("decide")
local car = require("car")
local sounds = require("sounds")
local soundturn = require("soundturn")

local SHEET = "applet"
local CLOSE = "applet.close"
local PREFIX = "applet.do."
-- How much of the screen an applet's view may hold, and how deep.
local MAX_NODES = 200
local MAX_DEPTH = 10
local MAX_TEXT = 2000
local MAX_STATUS = 4096
local MAX_PROBLEM = 500
local MAX_TIMERS = 16
-- A timer no sooner than this, so a mistaken loop of timers cannot spin,
-- and no later than this (a day), so no host is handed a delay it cannot
-- hold.
local MIN_DELAY = 0.05
local MAX_DELAY = 86400
-- A number in a view (a padding, a width) is kept to this size either way.
local MAX_NUMBER = 10000

type Row = {
	name: string,
	title: string,
	source: string,
	hash: string,
	running: boolean,
	state: string,
	state_at: number,
	shown_at: number,
	hidden_at: number,
	started_at: number,
}

type Instance = {
	name: string,
	hash: string,
	gen: number,
	app: any,
	timers: { [number]: any },
	ntimers: number,
	awake: boolean,
	-- The call (calls, below) in which it last beeped.
	beeped_in: number,
	state_at: number,
	report: string,
	problem: string?,
}

local rows: { [string]: Row } = {}
local order: { string } = {}
local closed: { [string]: number } = {}
-- The started_at the owner stopped each one at, on this device: it stays
-- stopped here until the agent starts it again.
local stopped: { [string]: number } = {}
local instances: { [string]: Instance } = {}
-- What this device last wrote of each applet_status row, so a write is
-- made only when something changed.
local written: { [string]: string } = {}
local generation = 0

local function log(message: string)
	if host and host.log then
		host.log("applets: " .. message)
	end
end

-- Whether this host can run applets: its VM has loadapplet, and appletcall
-- to run an applet's functions under a limit of their own.
function M.supported(): boolean
	return type((loadapplet :: any)) == "function" and type((appletcall :: any)) == "function"
end

-- NAME/RUN is one of several runs of the applet NAME, each with its own
-- row: state, start, stop, topic and status. The service makes the row from
-- NAME's (applets.go); here it is an applet like any other.
local function base(name: string): string
	return string.match(name, "^[^/]+") or name
end

---------------------------------------------------------------- untrusted values

-- Everything an applet hands the host is read here without running any of
-- its code. Outside appletcall an applet's code has no limit of its own, so
-- a metamethod run there (an __index, __iter, __len, __tostring, __eq,
-- __concat) could hang the pad or answer one thing to a check and another
-- to the use. So: fields are read with rawget, only tables with no
-- metatable are taken apart, and what is thrown is never turned into text
-- by tostring.

-- t if it is a table with no metatable, else nil.
local function plain(t: any): any?
	if type(t) == "table" and getmetatable(t) == nil then
		return t
	end
	return nil
end

-- s cut to at most n bytes, never inside a character.
local function clip(s: string, n: number): string
	if #s <= n then return s end
	local at = utf8.offset(s, 0, n + 1) or (n + 1)
	return string.sub(s, 1, at - 1)
end

-- What an applet threw, as words, without calling into it.
local function why(err: any): string
	local t = type(err)
	if t == "string" then
		return clip(err, MAX_PROBLEM)
	elseif t == "number" or t == "boolean" or t == "nil" then
		return tostring(err)
	end
	return "it threw a " .. t .. ", not an error message"
end

-- One of the applet's own functions, by name, read raw from the table it
-- returned; nil unless it is a function.
local function callback(app: any, name: string): any?
	if type(app) ~= "table" then return nil end
	local fn = rawget(app, name)
	return if type(fn) == "function" then fn else nil
end

---------------------------------------------------------------- JSON out

local function encode(v: any, depth: number, out: { string })
	local t = type(v)
	if t == "nil" then
		table.insert(out, "null")
	elseif t == "boolean" then
		table.insert(out, if v then "true" else "false")
	elseif t == "number" then
		if v ~= v or v == math.huge or v == -math.huge then
			table.insert(out, "null")
		elseif v == math.floor(v) and math.abs(v) < 2 ^ 53 then
			table.insert(out, string.format("%d", v))
		else
			table.insert(out, string.format("%.14g", v))
		end
	elseif t == "string" then
		local s = string.gsub(v, '[%c"\\]', function(c: string): string
			if c == '"' then return '\\"' end
			if c == "\\" then return "\\\\" end
			if c == "\n" then return "\\n" end
			return string.format("\\u%04x", string.byte(c))
		end)
		table.insert(out, '"' .. s .. '"')
	elseif t == "table" and depth < 8 then
		-- Read raw: no metamethod of the value runs. Empty is an object.
		local n = rawlen(v)
		if n > 0 then
			table.insert(out, "[")
			for i = 1, n do
				if i > 1 then table.insert(out, ",") end
				encode(rawget(v, i), depth + 1, out)
			end
			table.insert(out, "]")
		else
			local keys: { string } = {}
			local k = next(v)
			while k ~= nil do
				if type(k) == "string" then table.insert(keys, k) end
				k = next(v, k)
			end
			table.sort(keys)
			table.insert(out, "{")
			for i, key in keys do
				if i > 1 then table.insert(out, ",") end
				encode(key, depth + 1, out)
				table.insert(out, ":")
				encode(rawget(v, key), depth + 1, out)
			end
			table.insert(out, "}")
		end
	else
		table.insert(out, "null")
	end
end

function M.encode(v: any): string
	local out: { string } = {}
	encode(v, 0, out)
	return table.concat(out)
end

---------------------------------------------------------------- the sandbox

local decode_state: (string) -> any

-- Calls one of an applet's functions. A failure stops the applet and is
-- said, on its sheet and in its status row, never thrown at the pad.
local stop_instance: (Instance, string?) -> ()
local write_status: (string) -> ()

-- Each call of an applet's function, counted.
local calls = 0

-- Work an applet's function could not do now, done in a call of the host's
-- own soon after.
local function later(fn: () -> ())
	if host.after then host.after(0, fn) end
end

-- The applet's function runs under appletcall: its own limit inside the
-- host's, so after it runs away the host still has time to stop it, cancel
-- its timers and let the pad sleep. Answers whether it ran and finished,
-- its first result, and whether it did not run at all because the host's
-- call had no time left for it (appletcall's nil): that is no fault of the
-- applet, and the caller does the work later instead of stopping it.
local function call(inst: Instance, fn: any, ...: any): (boolean, any, boolean)
	if type(fn) ~= "function" or instances[inst.name] ~= inst then
		return false, nil, false
	end
	-- appletcall answers whatever happens; the pcall is there in case the
	-- VM itself throws (out of memory making its answer), so the applet is
	-- still stopped and the pad goes on.
	calls += 1
	local caught, ok, result = pcall(appletcall :: any, fn, ...)
	if not caught then
		ok, result = false, ok
	end
	if ok == nil then
		log(inst.name .. ": " .. why(result) .. "; trying again shortly")
		return false, nil, true
	end
	if not ok then
		local reason = why(result)
		log(inst.name .. ": " .. reason)
		stop_instance(inst, reason)
		return false, nil, false
	end
	return true, result, false
end

-- A number an applet gave, or the default when it gave none (or NaN),
-- kept between lo and hi.
local function number(v: any, default: number, lo: number, hi: number): number
	local n = tonumber(v)
	if n == nil or n ~= n then return default end
	return math.clamp(n, lo, hi)
end

local function holder(inst: Instance): string
	return "applet/" .. inst.name
end

-- The host's timer is cancelled before it is forgotten, so a call stopped
-- in between leaves it known, and stopping the applet cancels it.
local function cancel_timer(inst: Instance, id: number)
	local token = inst.timers[id]
	if token ~= nil then
		if host.cancel then pcall(host.cancel, token) end
		inst.timers[id] = nil
		inst.ntimers -= 1
	end
end

local function make_api(inst: Instance, row: Row): any
	local next_id = 0
	local function schedule(seconds: any, fn: any, again: boolean): number?
		if type(fn) ~= "function" then
			error("applet timers take a function", 3)
		end
		local s = tonumber(seconds)
		if s == nil or s ~= s or s == math.huge or s == -math.huge then
			error("applet timers take a finite number of seconds", 3)
		end
		local delay = math.clamp(s, MIN_DELAY, MAX_DELAY)
		if inst.ntimers >= MAX_TIMERS then
			error("an applet may have at most " .. MAX_TIMERS .. " timers waiting", 3)
		end
		next_id += 1
		local id = next_id
		local function fire()
			if instances[inst.name] ~= inst or inst.app == nil or inst.timers[id] == nil then return end
			inst.timers[id] = nil
			inst.ntimers -= 1
			if again then
				inst.timers[id] = host.after(delay, fire)
				inst.ntimers += 1
			end
			local _, _, refused = call(inst, fn)
			if refused and not again and instances[inst.name] == inst and inst.app ~= nil then
				-- A timer that did not get to run fires again shortly.
				inst.timers[id] = host.after(0, fire)
				inst.ntimers += 1
			end
			write_status(inst.name)
		end
		inst.timers[id] = host.after(delay, fire)
		inst.ntimers += 1
		return id
	end
	local api = {
		name = row.name,
		title = row.title,
		-- Wall-clock milliseconds.
		now = function(): number
			return clock.wall_ms()
		end,
		-- fn once, after seconds. Answers an id for cancel.
		after = function(seconds: number, fn: () -> ()): number?
			return schedule(seconds, fn, false)
		end,
		-- fn every seconds until cancelled.
		every = function(seconds: number, fn: () -> ()): number?
			return schedule(seconds, fn, true)
		end,
		cancel = function(id: number)
			if type(id) == "number" then cancel_timer(inst, id) end
		end,
		-- An alert, once it is its turn (soundturn.luau): {sound = a name or
		-- a table of notes, rhythm, direction, character, pace, pitch and
		-- volume (sounds.luau), buzz = false for no vibration}. heard is
		-- called with "sounding" as it starts, or "missed" and why. One
		-- waits per applet: a newer alert takes the place of an older one.
		alert = function(spec: any?, heard: any?)
			if inst.beeped_in == calls then return end
			inst.beeped_in = calls
			local s: any = plain(spec) or {}
			soundturn.alert(holder(inst), sounds.resolve(rawget(s, "sound")), rawget(s, "buzz") ~= false, function(what: string, reason: string?)
				if type(heard) == "function" and instances[inst.name] == inst and inst.app ~= nil then
					call(inst, heard, what, reason)
					write_status(inst.name)
				end
			end)
		end,
		-- The owner asked to hear a sound: at once, in place of the last one
		-- tried.
		try = function(sound: any)
			if inst.beeped_in == calls then return end
			inst.beeped_in = calls
			soundturn.try("try", sounds.resolve(sound))
		end,
		-- Drops this applet's alert, waiting or sounding.
		hush = function()
			soundturn.silence(holder(inst))
		end,
		-- The named sounds: {id, name, words, used_by}. used_by names another
		-- run that has it now.
		sounds = function(): { any }
			local used: { [string]: string } = {}
			for _, name in order do
				local r = rows[name]
				if name ~= inst.name and M.running(name) then
					local id = decode_state(r.state).sound
					if id == nil and base(name) == "beeper" then id = sounds.DEFAULT end
					if type(id) == "string" then used[id] = r.title end
				end
			end
			local out = {}
			for _, s in sounds.list do
				table.insert(out, { id = s.id, name = s.name, words = s.words, used_by = used[s.id] })
			end
			return out
		end,
		-- What a sound (as in alert) is called: name and words.
		sound = function(given: any): any
			local s = sounds.resolve(given)
			return { id = s.id, name = s.name, words = s.words }
		end,
		-- A tone in numbers: {hz = 880, ms = 250, volume = 0.8}, or a run of
		-- them with times (at most 5) and every (ms from one start to the
		-- next, never less than ms), two seconds in all. It takes its turn
		-- as an alert does, without a vibration.
		beep = function(spec: any?)
			if inst.beeped_in == calls then return end
			inst.beeped_in = calls
			local s: any = if type(spec) == "table" then spec else {}
			local hz = math.floor(number(rawget(s, "hz"), 880, 100, 4000))
			local ms = math.floor(number(rawget(s, "ms"), 250, 20, 2000))
			local volume = math.floor(number(rawget(s, "volume"), 0.8, 0, 1) * 20 + 0.5) / 20
			local every = math.floor(number(rawget(s, "every"), math.max(ms, 250), ms, 2000))
			local fits = 1 + math.floor((2000 - ms) / every)
			local times = math.floor(number(rawget(s, "times"), 1, 1, math.min(5, fits)))
			soundturn.alert(holder(inst), sounds.run(hz, ms, volume, times, every), false, nil)
		end,
		-- A vibration: "tick", "buzz" (default) or "long".
		vibrate = function(kind: string?)
			local ms = if kind == "tick" then 0.02 elseif kind == "long" then 0.6 else 0.25
			if system.has("haptic_patterns") then
				host.haptic({ pattern = { { at = 0, duration = ms, intensity = 1 } } })
			elseif host.haptic then
				host.haptic(if kind == "tick" then "light" else "warning")
			end
		end,
		-- Keeps the pad's screen on (and, where it can, the CPU) while on.
		-- Taking the wake, it is marked held first; letting go, only after the
		-- pad has let go: a call stopped in between leaves it marked, and
		-- stopping the applet lets go.
		keep_awake = function(on: boolean)
			on = on == true
			if inst.awake == on then return end
			if on then
				inst.awake = true
				system.keep_awake(true, holder(inst))
			else
				system.keep_awake(false, holder(inst))
				inst.awake = false
			end
		end,
		-- What the agent sees of this applet in `jevons applet list`: a
		-- table of plain values, kept to 4 KB.
		report = function(status: any)
			local text = M.encode(status)
			if #text > MAX_STATUS then
				error("an applet's report must fit in " .. MAX_STATUS .. " bytes", 2)
			end
			inst.report = text
		end,
		-- Draws the sheet again after a change made outside an action.
		refresh = function()
			if host.invalidate then host.invalidate() end
		end,
		log = function(...: any)
			local parts = {}
			for i = 1, select("#", ...) do
				table.insert(parts, tostring((select(i, ...))))
			end
			log(row.name .. ": " .. clip(table.concat(parts, " "), 500))
		end,
		json = table.freeze({
			encode = M.encode,
			decode = function(text: string): any
				return (require("json").decode(text))
			end,
		}),
	}
	return table.freeze(api)
end

-- The globals an applet sees. Library tables are read-only in the
-- sandbox; nothing here leads back to host, require or another module.
local function make_env(api: any): any
	local env = {
		applet = api,
		assert = assert, error = error, ipairs = ipairs, next = next, pairs = pairs,
		pcall = pcall, select = select, tonumber = tonumber, tostring = tostring,
		type = type, typeof = typeof, unpack = table.unpack, xpcall = xpcall,
		rawequal = rawequal, rawget = rawget, rawlen = rawlen, rawset = rawset,
		setmetatable = setmetatable, getmetatable = getmetatable,
		print = api.log,
		math = math, string = string, table = table, utf8 = utf8, bit32 = bit32,
		buffer = buffer, coroutine = coroutine,
		-- The clocks are clock.luau's (wall time for time, uptime for clock).
		os = table.freeze({
			time = function(): number
				return math.floor(clock.wall())
			end,
			clock = clock.uptime,
			date = os.date,
			difftime = os.difftime,
		}),
	}
	return env
end

stop_instance = function(inst: Instance, reason: string?)
	soundturn.silence(holder(inst))
	for id in inst.timers do
		cancel_timer(inst, id)
	end
	if inst.awake then
		system.keep_awake(false, holder(inst))
		inst.awake = false
	end
	if reason then
		-- A failed applet stays, stopped, so its sheet and row say why,
		-- until its source changes or the agent stops it.
		inst.problem = clip(reason, MAX_PROBLEM)
		inst.app = nil
	end
end

function decode_state(text: string): any
	local ok, value = pcall(function()
		return require("json").decode(text)
	end)
	return if ok and type(value) == "table" then value else {}
end

-- An applet that did not get to start for want of time: what its top level
-- set up is let go, and it starts afresh in a refresh of its own.
local function forget_and_retry(inst: Instance)
	stop_instance(inst, nil)
	if instances[inst.name] == inst then
		instances[inst.name] = nil
	end
	later(function()
		M.refresh()
	end)
end

local function start(row: Row): Instance
	generation += 1
	local inst: Instance = {
		name = row.name, hash = row.hash, gen = generation, app = nil, timers = {}, ntimers = 0,
		awake = false, beeped_in = 0, state_at = row.state_at, report = "{}", problem = nil,
	}
	instances[row.name] = inst
	if not M.supported() then
		inst.problem = "This app is too old to run applets. Update it."
		return inst
	end
	local api = make_api(inst, row)
	local load: any = loadapplet
	local chunk, err = load(row.source, row.name, make_env(api))
	if chunk == nil then
		stop_instance(inst, "Did not compile: " .. why(err))
		log(row.name .. ": " .. (inst.problem :: string))
		return inst
	end
	-- Its top level runs under its own limit too, and whatever it set up
	-- before failing (timers, keeping the pad awake) is let go.
	local ok, app, refused = call(inst, chunk)
	if not ok then
		if refused then forget_and_retry(inst) end
		return inst
	end
	if type(app) ~= "table" then
		stop_instance(inst, "An applet must return a table of its functions.")
		return inst
	end
	inst.app = app
	local _, _, start_refused = call(inst, callback(app, "start"), decode_state(row.state))
	if start_refused then forget_and_retry(inst) end
	return inst
end

local function stop(inst: Instance)
	call(inst, callback(inst.app, "stop"))
	stop_instance(inst, nil)
	instances[inst.name] = nil
end

---------------------------------------------------------------- the rows

-- Whether this device's closes have been read. Until its facts are open,
-- a sheet the owner closed before a restart would pop up again, so no
-- sheet shows; a host with no facts, or whose store failed, has only the
-- closes made since it started.
local function closes_known(): boolean
	return facts.ready() or facts.unsupported() or facts.problem() ~= nil
end

local function showing(r: Row): boolean
	return not (base(r.name) == "beeper" and decode_state(r.state).topic) and r.shown_at > 0 and r.shown_at > r.hidden_at and r.shown_at > (closed[r.name] or 0) and closes_known()
end

-- Whether it is to run with no sheet: the agent wants it, and the owner has
-- not stopped that start. Until this device's facts are read a stop may be
-- unread, so nothing starts headless before them.
local function kept_running(r: Row): boolean
	return r.running and closes_known() and r.started_at > (stopped[r.name] or -1)
end

function M.running(name: string): boolean
	local r = rows[name]
	return r ~= nil and kept_running(r)
end

local function wanted(r: Row): boolean
	return kept_running(r) or showing(r)
end

write_status = function(name: string)
	if not facts.ready() then return end
	local r = rows[name]
	local inst = instances[name]
	local running = if inst and inst.app then 1 else 0
	local shown = if r and showing(r) then 1 else 0
	local report = if inst then inst.report else "{}"
	local problem = if inst then inst.problem or "" else ""
	local hash = if r then r.hash else ""
	local key = table.concat({ hash, tostring(running), tostring(shown), tostring(closed[name] or 0), tostring(stopped[name] or -1), report, problem }, "\0")
	if written[name] == key then return end
	-- A close is never taken back by a write that had not read it.
	local ok, err = facts.exec([[INSERT INTO applet_status (name, hash, running, shown, closed, status, problem, at, stopped)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET hash = excluded.hash, running = excluded.running, shown = excluded.shown,
			closed = MAX(applet_status.closed, excluded.closed), status = excluded.status, problem = excluded.problem, at = excluded.at,
			stopped = MAX(applet_status.stopped, excluded.stopped)]],
		{ name, hash, running, shown, closed[name] or 0, report, problem, clock.wall_ms(), stopped[name] or -1 })
	if ok then
		written[name] = key
	else
		log("status " .. name .. ": " .. tostring(err))
	end
end

local function write_all()
	for name in instances do
		write_status(name)
	end
	for name in rows do
		write_status(name)
	end
end

-- Reads the applets from the chat replica and this device's own closes,
-- then starts, restarts, tells or stops each one to match. Called whenever
-- either replica changes, and after anything an applet does.
local waiting_for_facts = false
local held_source = false

function M.dictation_ended()
	if held_source then
		held_source = false
		M.refresh()
	end
end

function M.refresh()
	local h: any = host
	if type(h.chat_query) ~= "function" then return end
	if not waiting_for_facts and not facts.ready() and not facts.unsupported() then
		-- Once the facts open: read the closes, show what is shown, and
		-- write the status rows that could not be written before.
		waiting_for_facts = true
		facts.when_ready(function()
			waiting_for_facts = false
			M.refresh()
			if host.invalidate then host.invalidate() end
		end)
	end
	local columns = "SELECT name, title, source, hash, running, state, state_at, shown_at, hidden_at"
	local ok, got = pcall(h.chat_query, columns .. ", started_at FROM applet ORDER BY pk", {})
	if not ok then
		-- A replica not yet brought up to the service's tables.
		ok, got = pcall(h.chat_query, columns .. " FROM applet ORDER BY pk", {})
	end
	local read = ok and type(got) == "table"
	if not read then
		got = {}
	end
	local next_rows: { [string]: Row } = {}
	local next_order: { string } = {}
	for _, g in got do
		if type(g.name) == "string" and type(g.source) == "string" then
			next_rows[g.name] = {
				name = g.name, title = tostring(g.title or g.name), source = g.source, hash = tostring(g.hash or ""),
				running = tonumber(g.running) == 1, state = tostring(g.state or "{}"),
				state_at = tonumber(g.state_at) or 0, shown_at = tonumber(g.shown_at) or 0, hidden_at = tonumber(g.hidden_at) or 0,
				started_at = tonumber(g.started_at) or 0,
			}
			-- A new source can start audio or open a sheet. Keep running
			-- the old source until the last words, without delaying stops.
			local previous = rows[g.name]
			if S.chat and S.chat.turn and (not previous or previous.hash ~= next_rows[g.name].hash) then
				held_source = true
				if previous and next_rows[g.name].running then
					next_rows[g.name] = previous
				else
					next_rows[g.name] = nil
					continue
				end
			end
			table.insert(next_order, g.name)
		end
	end
	rows, order = next_rows, next_order
	if facts.ready() then
		for _, c in facts.query("SELECT name, closed, stopped FROM applet_status", {}) or {} do
			if type(c.name) == "string" then
				closed[c.name] = math.max(closed[c.name] or 0, tonumber(c.closed) or 0)
				stopped[c.name] = math.max(stopped[c.name] or -1, tonumber(c.stopped) or -1)
			end
		end
	end
	for name, inst in instances do
		local r = rows[name]
		if r == nil or not wanted(r) or r.hash ~= inst.hash then
			stop(inst)
		end
	end
	for _, name in order do
		local r = rows[name]
		local inst = instances[name]
		if wanted(r) and inst == nil then
			start(r)
		elseif inst and inst.app and r.state_at ~= inst.state_at then
			local was = inst.state_at
			inst.state_at = r.state_at
			local _, _, refused = call(inst, callback(inst.app, "state"), decode_state(r.state))
			if refused then
				-- Told again in a refresh of its own.
				inst.state_at = was
				later(function()
					M.refresh()
				end)
			end
		end
	end
	write_all()
	-- Rows of applets that have gone: this device's status goes with them.
	-- (Not when they could not be read: what the owner closed or stopped is
	-- kept there.)
	if read and facts.ready() then
		for name in written do
			if rows[name] == nil and instances[name] == nil then
				facts.exec("DELETE FROM applet_status WHERE name = ?", { name })
				written[name], closed[name], stopped[name] = nil, nil, nil
			end
		end
	end
end

-- The applet whose sheet is up: the one the agent asked for last. None
-- while driving: car mode's screen has nothing to read or tap.
local function front(): Row?
	if car.on() then return nil end
	local best: Row? = nil
	for _, name in order do
		local r = rows[name]
		if showing(r) and (best == nil or r.shown_at > (best :: Row).shown_at) then
			best = r
		end
	end
	return best
end

function M.is_open(): boolean
	return front() ~= nil
end

function M.close()
	local r = front()
	if r == nil then return end
	closed[r.name] = r.shown_at
	M.refresh()
end

-- The applets running with no sheet up, for the list of what is active
-- (active.luau). One that failed is there too, saying why, until the owner
-- puts it away or the agent does something about it.
function M.active(): { any }
	local out: { any } = {}
	for _, name in order do
		local r = rows[name]
		local inst = instances[name]
		if inst and kept_running(r) and (inst.problem or base(name) ~= "beeper" or not decode_state(r.state).topic) then
			table.insert(out, {
				key = name,
				text = if inst.problem then r.title .. " stopped working" else r.title .. " is running",
				detail = inst.problem,
				attention = inst.problem ~= nil,
				stop_title = if inst.problem then "Dismiss" else nil,
				stop = function()
					stopped[name] = r.started_at
					closed[name] = r.shown_at
					M.refresh()
				end,
			})
		end
	end
	return out
end

---------------------------------------------------------------- the view

local TYPES = { vstack = true, hstack = true, zstack = true, text = true, button = true, toggle = true, spacer = true, divider = true, progress = true }
local KEEP = {
	"text", "title", "label", "value", "font", "color", "background", "padding", "spacing", "corner",
	"max_width", "max_height", "min_width", "min_height", "width", "height", "align", "frame_align",
	"role", "style", "disabled", "lines",
}

-- An applet's view, kept to plain layout, text, buttons and toggles: no
-- input fields, images or anything that reaches out. Ids are its own,
-- under this applet's prefix, so its taps reach only it. It runs outside
-- the applet's limit, so it reads the applet's tables only through plain
-- and rawget (above): each field is read once, and a node with a metatable
-- is dropped whole.
local function clean_value(k: string, v: any): any?
	local t = type(v)
	if t == "string" then
		return clip(v, MAX_TEXT)
	elseif t == "number" then
		if v ~= v then return nil end
		return math.clamp(v, -MAX_NUMBER, MAX_NUMBER)
	elseif t == "boolean" then
		return v
	elseif (k == "padding" or k == "font") and plain(v) then
		-- A few plain values by key or index, nothing nested.
		local copy = {}
		local n = 0
		local kk, vv = next(v)
		while kk ~= nil and n < 8 do
			local tk, tv = type(kk), type(vv)
			if (tk == "string" or tk == "number") and kk == kk then
				if tv == "string" then
					copy[kk] = clip(vv, 64)
				elseif tv == "number" and vv == vv then
					copy[kk] = math.clamp(vv, -MAX_NUMBER, MAX_NUMBER)
				end
			end
			n += 1
			kk, vv = next(v, kk)
		end
		return copy
	end
	return nil
end

local function clean(name: string, given: any, depth: number, count: { number }): any?
	local node = plain(given)
	if node == nil or depth > MAX_DEPTH then return nil end
	local kind = rawget(node, "type")
	if type(kind) ~= "string" or not TYPES[kind] then return nil end
	count[1] += 1
	if count[1] > MAX_NODES then return nil end
	local out: { [string]: any } = { type = kind }
	for _, k in KEEP do
		out[k] = clean_value(k, rawget(node, k))
	end
	-- A tappable label wraps, never truncates.
	if kind == "button" then out.lines = nil end
	local id = rawget(node, "id")
	if type(id) == "string" and #id <= 64 and string.match(id, "^[%w_%-%.]+$") then
		out.id = PREFIX .. name .. "." .. id
	end
	local children = plain(rawget(node, "children"))
	if children then
		local kept = {}
		for i = 1, math.min(rawlen(children), MAX_NODES) do
			if count[1] >= MAX_NODES then break end
			local cc = clean(name, rawget(children, i), depth + 1, count)
			if cc then table.insert(kept, cc) end
		end
		out.children = kept
	end
	return out
end

local function problem_text(text: string): any
	return { type = "text", id = "appletProblem", text = text, color = "red", max_width = "infinity", align = "leading" }
end

local function content(r: Row): { any }
	local inst = instances[r.name]
	local body: { any } = {}
	local view = if inst and not inst.problem then callback(inst.app, "view") else nil
	if inst and view then
		local ok, node, refused = call(inst, view)
		if refused then
			-- Drawn again shortly.
			later(function()
				if host.invalidate then host.invalidate() end
			end)
		end
		if ok then
			local cleaned, tree = pcall(clean, r.name, node, 0, { 0 })
			if not cleaned then
				stop_instance(inst, "Its view could not be drawn: " .. why(tree))
			elseif tree then
				table.insert(body, tree)
			end
		end
	end
	if inst and inst.problem then
		-- A failure, before the view or in it: say why where it was.
		body = { problem_text(inst.problem) }
		write_status(inst.name)
	end
	return body
end

-- With state.topic=true, view() supplies the card and badge() returns
-- {icon="…", label="…", reserve="…", alert=true}; reserve is the widest
-- label, and alert lights the topic up for a moment.
local redraw: any = nil
function M.lifecycle(state: string)
	if state ~= "active" and redraw then
		if host.cancel then host.cancel(redraw) end
		redraw = nil
	end
end

function M.badge(name: string): any?
	local r, inst = rows[name], instances[name]
	if not r or not inst or not kept_running(r) or inst.problem then return nil end
	local ok, b = call(inst, callback(inst.app, "badge"))
	if not ok or type(b) ~= "table" then return { label = r.title } end
	if rawget(b, "ticking") == true and not redraw and (not S.lifecycle or S.lifecycle == "active") then
		redraw = host.after(1, function()
			redraw = nil
			if not S.lifecycle or S.lifecycle == "active" then host.invalidate() end
		end)
	end
	local function word(key: string, limit: number): string?
		local s = rawget(b, key)
		return if type(s) == "string" and #s > 0 and #s <= limit and utf8.len(s) and not string.find(s, "%c") then s else nil
	end
	return { label = word("label", 96) or r.title, icon = word("icon", 16), reserve = word("reserve", 96), alert = if rawget(b, "alert") == true then true else nil }
end

function M.card(name: string): any?
	local r = rows[name]
	if not r or not kept_running(r) or car.on() then return nil end
	return { type = "vstack", spacing = decide.GAP, align = "leading", max_width = "infinity", children = content(r) }
end

function M.sheet(): any?
	local r = front()
	if r == nil then return nil end
	local body = content(r)
	return {
		id = SHEET,
		node = {
			type = "navigation",
			title = r.title,
			trailing = { { type = "button", id = CLOSE, title = "Close" } },
			children = {
				{ type = "vstack", spacing = decide.GAP, padding = { 16, 16 }, max_width = "infinity", max_height = "infinity", frame_align = "top", align = "leading", children = body },
			},
		},
	}
end

function M.action(id: string, value: any): boolean
	if id == CLOSE or id == SHEET .. ".dismiss" then
		M.close()
		return true
	end
	if string.sub(id, 1, #PREFIX) ~= PREFIX then return false end
	local rest = string.sub(id, #PREFIX + 1)
	local name, own = string.match(rest, "^([^%.]+)%.(.+)$")
	local inst = if name then instances[name] else nil
	if inst and inst.app then
		local function act()
			if instances[inst.name] ~= inst or inst.app == nil then return end
			local _, _, refused = call(inst, callback(inst.app, "action"), own, value)
			if refused then
				-- The tap is not lost: it reaches the applet shortly.
				later(act)
			end
			write_status(inst.name)
		end
		act()
	end
	return true
end

-- For tests: how many distinct beeps are kept made.
function M.tone_count(): number
	return sounds.kept_count()
end

-- For tests: the instance's report and problem.
function M.status(name: string): any?
	local inst = instances[name]
	if inst == nil then return nil end
	return { report = inst.report, problem = inst.problem, running = inst.app ~= nil, timers = inst.ntimers }
end

return M
