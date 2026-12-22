-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- The shared origin moves forward by the time spent paused. Only the
-- next alert has a background timer. The topic owns its foreground clock.
-- Several run at once as beeper/NAME, each from its own shared state.
local origin, paused, interval, count = 0, nil, 90, 0
local timer, test, revision, change = nil, nil, nil, nil
local ending, choosing = false, false
local label, icon, sound = nil, nil, nil
-- The last time it was due: when, and why it made no sound (nil if it did).
local rang_at, silent_why, dim = nil, nil, nil
local LIT = 6000
local M = {}

local function elapsed()
	return math.max(0, (paused or applet.now()) - origin)
end

local function remaining()
	return interval * 1000 - elapsed() % (interval * 1000)
end

local function display(seconds)
	local minutes = math.floor(seconds / 60)
	if minutes >= 60 then
		return string.format("%d:%02d:%02d", math.floor(minutes / 60), minutes % 60, seconds % 60)
	end
	return string.format("%02d:%02d", minutes, seconds % 60)
end

local function lit()
	return paused == nil and not ending and rang_at ~= nil and math.abs(applet.now() - rang_at) < LIT
end

local function text(v)
	return if type(v) == "string" and v ~= "" then v else nil
end

local report

local function beep()
	applet.alert({ sound = sound }, function(what, why)
		rang_at, silent_why = applet.now(), if what == "missed" then why else nil
		report()
		applet.refresh()
		-- Nothing else redraws a sheet: it stops saying so by itself.
		if dim then applet.cancel(dim) end
		dim = applet.after(LIT / 1000 + 0.1, function()
			dim = nil
			applet.refresh()
		end)
	end)
end

local next_at = nil
function report()
	local s = applet.sound(sound)
	applet.report({ beeping = paused == nil and not ending, interval = interval, beeps = count, next_at = next_at, clock = change,
		sound = s.name, last_silent = silent_why })
end

local function arm(afterTone)
	if timer then applet.cancel(timer) end
	timer = nil
	local running = paused == nil and not ending
	if dim and not running then
		applet.cancel(dim)
		dim = nil
	end
	applet.keep_awake(running)
	next_at = nil
	if running then
		local now = applet.now()
		local period = interval * 1000
		next_at = origin + (math.floor(math.max(0, now - origin) / period) + 1) * period
		if afterTone then next_at = math.max(next_at, afterTone + period) end
		timer = applet.after((next_at - now) / 1000, function()
			timer = nil
			count += 1
			beep()
			arm(next_at)
		end)
	end
	report()
end

local function apply(state, starting)
	local now = applet.now()
	local wanted = math.clamp(math.floor(tonumber(state.interval) or 90), 5, 3600)
	local fresh = starting or wanted ~= interval
	local wasPaused = paused ~= nil
	if fresh then origin, count = now, 0 end
	interval, revision, change, ending = wanted, state.revision, nil, false
	label, icon, sound = text(state.label), text(state.icon), state.sound
	origin = tonumber(state.origin) or origin
	paused = if state.beeping == false then tonumber(state.paused) or now else nil
	if state.test ~= nil and state.test ~= test then
		test = state.test
		if not starting or (type(test) == "number" and math.abs(now - test) < 15000) then beep() end
	end
	if not paused and ((starting and math.abs(now - origin) < 5000) or (wasPaused and not revision)) then beep() end
	arm()
end

function M.start(state) apply(state, true) end
function M.state(state) apply(state, false) end
function M.stop()
	ending = true
	arm()
end

function M.action(id)
	local now = applet.now()
	local verb, chosen = string.match(id, "^(%a+)%.(%a+)$")
	if verb == "play" then
		applet.try(chosen)
		return
	elseif id == "sounds" then
		choosing = not choosing
		return
	end
	if verb == "use" then
		sound = chosen
		applet.try(chosen)
	elseif id == "toggle" then
		if paused then
			origin += now - paused
			paused = nil
		else
			paused = now
			applet.hush()
		end
	elseif id == "reset" then
		origin, count = now, 0
		if paused then paused = now end
		applet.hush()
	elseif id == "stop" then
		ending = true
		applet.hush()
	else
		return
	end
	change = { revision = revision, origin = origin, paused = paused, stop = ending, sound = if verb == "use" then chosen else change and change.sound }
	arm()
end

function M.badge()
	local on = lit()
	local words = if on then (if silent_why then "silent" else "BEEP!") elseif paused then "Paused" else display(math.ceil(remaining() / 1000))
	local front = if label then label .. " " else ""
	return { icon = if on then (if silent_why then "🔕" else "🔔") else icon or "⏲️", label = front .. words,
		reserve = front .. "8:88:88", ticking = on or (not paused and not ending), alert = on }
end

local function sound_rows(rows)
	local now = applet.sound(sound).id
	for _, s in applet.sounds() do
		local mine = s.id == now
		table.insert(rows, { type = "hstack", spacing = 16, align = "center", max_width = "infinity", children = {
			{ type = "button", id = "play." .. s.id, title = "Play", style = "bordered", min_width = 72, min_height = 48 },
			{ type = "vstack", spacing = 2, align = "leading", max_width = "infinity", children = {
				{ type = "text", text = s.name, font = { size = 16, weight = "semibold" }, max_width = "infinity", align = "leading" },
				{ type = "text", text = if s.used_by then s.used_by .. " uses this" else s.words, font = { size = 14 }, color = "secondary", max_width = "infinity", align = "leading" },
			} },
			if mine then { type = "text", text = "✓ In use", min_width = 72, align = "center", font = { size = 15, weight = "semibold" } }
				else { type = "button", id = "use." .. s.id, title = "Use", style = "bordered", min_width = 72, min_height = 48 },
		} })
	end
end

function M.view()
	local line = string.format("Next bleep in %s  ·  Every %d s", display(math.ceil(remaining() / 1000)), interval)
	if lit() then
		line = if silent_why then "Went off silently: " .. silent_why else "This one just beeped"
	end
	local rows = {
		{ type = "text", id = "elapsed", text = display(math.floor(elapsed() / 1000)), font = { size = 44, weight = "semibold", design = "monospaced" }, align = "center", max_width = "infinity" },
		{ type = "text", id = "remaining", align = "center", max_width = "infinity", text = line },
	}
	if choosing then
		-- Done first: below eight sounds it would be off the folded phone's card.
		table.insert(rows, { type = "button", id = "sounds", title = "Done", style = "prominent", max_width = "infinity", min_height = 48 })
		sound_rows(rows)
	else
		table.insert(rows, { type = "button", id = "toggle", title = if paused then "Resume" else "Pause", style = "prominent", max_width = "infinity", min_height = 48 })
		table.insert(rows, { type = "button", id = "reset", title = "Reset to zero", style = "bordered", max_width = "infinity", min_height = 48 })
		table.insert(rows, { type = "button", id = "sounds", title = "Sound: " .. applet.sound(sound).name, style = "bordered", max_width = "infinity", min_height = 48 })
		table.insert(rows, { type = "button", id = "stop", title = "Stop ticker", role = "destructive", max_width = "infinity", min_height = 48 })
	end
	return { type = "vstack", spacing = if choosing then 12 else 18, max_width = "infinity", children = rows }
end

return M
