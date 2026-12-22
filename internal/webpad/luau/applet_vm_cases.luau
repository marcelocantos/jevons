--!nocheck
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Hostile applets against the VM's own applet primitives, loadapplet and
-- appletcall (docs/design/applets.md), the same file on every VM: the test
-- VM (applets_hostile_test.mjs), Android's vm.cpp built for this Mac
-- (AppletVmTest.java) and iOS's LuauVM.mm (ios/tests/VM.mm). Each case is a
-- function of this module, called on its own under the host's 250 ms
-- limit, and answers "ok" or what went wrong. host_loop is the exception:
-- it is a module's own runaway, and must fail with the time limit.

local M = {}

local function env(): any
	return {
		pcall = pcall, xpcall = xpcall, error = error, type = type, tostring = tostring,
		setmetatable = setmetatable, coroutine = coroutine, string = string, table = table,
	}
end

local function load(source: string): any
	local chunk, err = loadapplet(source, "case", env())
	if chunk == nil then
		error("did not load: " .. tostring(err))
	end
	return chunk
end

-- The host's own work after an applet's: 30 ms of it, which a limit left
-- armed by the applet (or a caller's limit the applet used up) would stop.
local function host_work(): string?
	local t = os.clock()
	local n = 0
	while os.clock() - t < 0.03 do
		n += 1
	end
	local big = string.rep("h", 4194304)
	if #big ~= 4194304 or n == 0 then
		return "the host could not work after the applet"
	end
	return nil
end

-- An applet that must be stopped by its own limit, and the host goes on.
local function stopped(source: string, pattern: string): string
	local ok, err = appletcall(load(source))
	if ok then
		return "a runaway applet came back as if it had finished"
	end
	if type(err) ~= "string" or not string.find(err, pattern) then
		return "stopped for the wrong reason: " .. (if type(err) == "string" then err else type(err))
	end
	return host_work() or "ok"
end

-- What an applet sees: none of the host's globals, even through imports
-- the loader resolves ahead.
function M.sandbox(): string
	local ok, t = appletcall(load("return { host = host, require = require, loadapplet = loadapplet, appletcall = appletcall, debug = debug, getfenv = getfenv }"))
	if not ok or type(t) ~= "table" then
		return "the probe failed: " .. tostring(t)
	end
	for _, k in { "host", "require", "loadapplet", "appletcall", "debug", "getfenv" } do
		if t[k] ~= nil then
			return "an applet reached " .. k
		end
	end
	return "ok"
end

-- Results and arguments pass through; a quick applet costs nothing after.
function M.results(): string
	local loaded, fn = appletcall(load("return function(x, y) return x + y, x * y, 'z' end"))
	local ok, a, b, c = appletcall(fn, 3, 4)
	if not loaded or not ok or a ~= 7 or b ~= 12 or c ~= "z" then
		return "results did not pass through"
	end
	-- The applet's limit ends with its call: 150 ms of host work, longer
	-- than an applet may run, is not stopped.
	local t = os.clock()
	while os.clock() - t < 0.15 do
	end
	return "ok"
end

function M.runaway(): string
	return stopped("while true do end", "applet exceeded its time limit")
end

-- A pcall in a loop catches the limit's error; the limit stays armed.
function M.pcall_loop(): string
	return stopped("while true do pcall(function() while true do end end) end", "time limit")
end

function M.xpcall_loop(): string
	return stopped("while true do xpcall(function() while true do end end, function() while true do end end) end", "time limit")
end

function M.coroutine_loop(): string
	return stopped([[while true do
		coroutine.resume(coroutine.create(function() while true do end end))
		pcall(coroutine.wrap(function() while true do end end))
	end]], "time limit")
end

-- Memory: an applet's heap may grow only so far in one call.
function M.memory(): string
	local before = gcinfo()
	local result = stopped([[local t = {}
		for i = 1, 1000000 do t[i] = string.rep("x", 1048576) .. i end]], "memory")
	-- Stopped at its own ceiling (32 MB more), not at the VM's 128 MB.
	local grew = (gcinfo() - before) / 1024
	if grew > 80 then
		return string.format("the applet's heap grew by %.0f MB in one call", grew)
	end
	return result
end

-- What an applet throws comes back as it is: a table whose __tostring runs
-- away is never turned into text here.
function M.thrown(): string
	local ok, err = appletcall(load("error(setmetatable({}, { __tostring = function() while true do end end }))"))
	if ok or type(err) ~= "table" then
		return "a thrown table did not come back as a table"
	end
	return host_work() or "ok"
end

-- Three runaways in one host call: each is stopped, the last refused if no
-- time is left, and the host still has its reserve.
function M.three(): string
	for i = 1, 3 do
		local ok, err = appletcall(load("while true do pcall(function() while true do end end) end"))
		if ok or type(err) ~= "string" or not (string.find(err, "time limit") or string.find(err, "no time left")) then
			return "runaway " .. i .. ": " .. tostring(err)
		end
	end
	return host_work() or "ok"
end

-- An applet that answers more values than an applet may (the VM keeps room
-- for only a few) is a failure, never a throw out of appletcall; a few pass.
function M.many_results(): string
	local ok, err = appletcall(load("local t = {} for i = 1, 7999 do t[i] = i end return table.unpack(t)"))
	if ok ~= false or type(err) ~= "string" or not string.find(err, "too many values") then
		return "7999 values: " .. tostring(ok) .. " " .. tostring(err)
	end
	local fine, a, b, c, d, e, f, g, h = appletcall(load("return 1, 2, 3, 4, 5, 6, 7, 8"))
	if fine ~= true or h ~= 8 then
		return "eight values did not pass through"
	end
	return host_work() or "ok"
end

-- A host call with no time left for an applet does not run it, and says so
-- apart from a failure (nil, not false), so the host can do it later.
-- (Quick applets run until the host's call has no time left to give: the
-- test VM counts its CPU as well as the clock.)
function M.refused(): string
	local quick = load("return 1")
	while true do
		local ok, err = appletcall(quick)
		if ok == nil then
			if type(err) ~= "string" or not string.find(err, "no time left") then
				return "refused for the wrong reason: " .. tostring(err)
			end
			return "ok"
		elseif ok ~= true then
			return "a quick applet failed: " .. tostring(err)
		end
	end
end

-- An applet call whose limit runs out inside a nested appletcall (a host
-- function it was handed that runs another) is still stopped after it.
function M.nested(): string
	local inner = load("while true do pcall(function() while true do end end) end")
	local outer = function()
		appletcall(inner)
		while true do
			pcall(function()
				while true do
				end
			end)
		end
	end
	local ok, err = appletcall(outer)
	if ok or type(err) ~= "string" or not string.find(err, "time limit") then
		return "the outer call was not stopped: " .. tostring(err)
	end
	return host_work() or "ok"
end

-- Garbage the host left is collected before an applet is refused room:
-- 80 MB of it, then an applet that needs 16 MB.
function M.garbage(): string
	local junk = {}
	for i = 1, 8 do
		junk[i] = string.rep("j", 10485760 - i)
	end
	junk = nil
	local ok, err = appletcall(load("local s = string.rep('a', 16777216) return #s"))
	if not ok then
		return "an applet was refused room the host's garbage held: " .. tostring(err)
	end
	return "ok"
end

-- What applets keep between calls counts against one ceiling for them all,
-- under the VM's own: one that keeps 20 MB a call is stopped before the
-- host's reserve is reached, and the host can still allocate 24 MB.
function M.retained(): string
	local keep = load([[local kept = {}
		return function(i) kept[i] = string.rep("k", 20971520 - i) return #kept end]])
	local loaded, fn = appletcall(keep)
	if not loaded then
		return "the keeper did not load"
	end
	local stoppedAt = nil
	for i = 1, 6 do
		local ok, err = appletcall(fn, i)
		if not ok then
			if type(err) ~= "string" or not string.find(err, "memory") then
				return "stopped for the wrong reason: " .. tostring(err)
			end
			stoppedAt = i
			break
		end
	end
	if stoppedAt == nil then
		return "an applet kept 120 MB"
	end
	local reserve = string.rep("r", 25165824)
	if #reserve ~= 25165824 then
		return "the host could not allocate its reserve"
	end
	return "ok"
end

-- A module's own runaway (no applet): its limit too stays armed through a
-- pcall, so this call fails instead of holding the thread.
function M.host_loop(): string
	while true do
		pcall(function()
			while true do
			end
		end)
	end
end

-- The cases a harness runs, each expected to answer "ok".
function M.list(): { string }
	return {
		"sandbox", "results", "runaway", "pcall_loop", "xpcall_loop", "coroutine_loop", "memory", "thrown", "three",
		"many_results", "refused", "nested", "garbage", "retained",
	}
end

return M
