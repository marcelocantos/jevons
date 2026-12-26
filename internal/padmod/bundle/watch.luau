--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Camera watch (docs/design/camera-watch.md). The owner, 2026-12-26, setting
-- up a PC from the Fold: "What would be really cool is if Jevons could point
-- the camera at the screen and just watch what's going on."
--
-- The owner props the pad up facing a screen and starts a watch from the
-- conversation. While the watch sheet is up the camera shows in it, and this
-- module keeps one picture of what it sees, the latest, for the agent to
-- look at (the camera_look tool). Nothing is streamed: the pad itself
-- notices that the picture changed, from a coarse grid of brightness the
-- host hands over once a second, and only then takes a picture, reads the
-- words in it on the device and writes both over the one before.
--
-- The watch and its latest picture are one device fact (camera_watch).
-- Nothing is streamed: the service reads the pad's replica.

-- The camera runs only while its picture is on this screen. Closing the
-- sheet, leaving the app, ten minutes of an unchanging picture or a failed
-- camera all end the watch, and the row says which.

local facts = require("facts")
local clock = require("clock")
local system = require("system")
local S = require("state")

local M = {}

local SHEET = "watch"
local OPEN = "watch.open"
local START = "watch.start"
local STOP = "watch.stop"
local DONE = "watch.done"
local SETTINGS = "watch.settings"
local CAMERA = "watch.camera"
local TOUCH_MIN = 44
local ARM_DELAY = 1

-- How often the picture is compared, in seconds: once a second sees a screen
-- change soon after it happens and costs one small callback.
local SAMPLE_EVERY = 1
-- A cell of the grid has changed when its brightness moved this far (of 255)
-- more than the whole picture's did: a camera's noise and its exposure
-- drifting stay under it.
local CELL = 14
-- The picture changed when this share of the cells did (a dialog, a new
-- page, a highlighted row that moved), and changed a little at this one (a
-- counter, a progress bar).
local CHANGED, CHANGED_A_LITTLE = 0.03, 0.004
-- A change is kept once two samples in a row agree this closely (the screen
-- has finished drawing), or after SETTLE_WITHIN seconds if it never does.
local SETTLED, SETTLE_WITHIN = 0.01, 4
-- Pictures are kept at least this far apart, and a little change waits until
-- the picture kept is this old: a film playing costs a picture every few
-- seconds, not every second.
local KEEP_GAP, LITTLE_GAP = 3, 15
-- A watch whose picture has not been kept anew for this long ends itself.
local IDLE_STOP = 600
local CAPTURE_TIMEOUT = 20
local STORAGE_RETRY = 5
local CAMERA_READY_TIMEOUT = 30
-- What the host is asked for: about a megapixel, as a JPEG.
local MAX_PIXELS, QUALITY = 1000000, 70
-- The words kept with a picture, at most: a screen of text is a few thousand.
local TEXT_MOST = 12000

-- Why a watch ended, as the owner reads it (nil: by their own hand).
local function ended(by: string): string?
	if by == "covered" then
		return "Stopped: the camera watch was covered."
	elseif by == "idle" then
		return "Stopped: the picture did not change for ten minutes."
	elseif by == "background" then
		return "Stopped: Jevons was no longer in front."
	elseif by == "camera" then
		return "Stopped: the camera stopped."
	elseif by == "restart" then
		return "Stopped: Jevons restarted."
	elseif by == "agent" then
		return "Stopped by the agent."
	end
	return nil
end

local open = false
local opened_by_agent = false
local arm_at: number? = nil
local conversation_title = ""
local on = false
local visible = false
local foreground = true
local activation: string? = nil
local session = ""
-- The conversation the watch was started in, and when (wall, ms).
local zoom = 1
local changes = 0
local seq = 0
local ended_by = ""
-- What the camera said when it could not run, and whether Settings can fix it.
local problem: string? = nil
local blocked = false
local ready = false
local loaded = false
local timer: any = nil
-- The grid of the picture kept, the one before this sample, and since when
-- the picture has been changing (uptime; nil when it is not).
local kept_grid: { number }? = nil
local last_grid: { number }? = nil
local changing_since: number? = nil
local kept_uptime = 0
local kept_text = ""
local capturing_at: number? = nil
local started_uptime = 0
local storage_pending = false
local frame_problem: string? = nil
local ocr_problem: string? = nil
local schedule: (number?) -> ()

local function has(): boolean
	return system.has("camera_view")
end

function M.available(): boolean
	return has()
end

function M.is_open(): boolean
	return open
end

function M.on(): boolean
	return on
end

local function invalidate()
	local h: any = host
	h.invalidate()
end

local function tell(message: string)
	problem = message
	if S.show_toast then S.show_toast(message, true) end
	invalidate()
end

local function retire(): boolean
	-- One write removes every part of the picture together with the on state.
	local now = clock.wall_ms()
	local ok = facts.exec([[UPDATE camera_watch SET state = 'off', ended_at = ?, ended_by = ?, at = ?,
		frame = '', seq = 0, score = 0, captured_at = 0, width = 0, height = 0,
		bytes = 0, mime = '', text = '', text_read = 0, image = ''
		WHERE name = 'watch']], { now, ended_by, now })
	if not ok and not storage_pending then
		tell("The camera stopped. This device could not withdraw the shared picture yet.")
	end
	storage_pending = not ok
	return ok
end

local function clear_legacy(): boolean
	local ok = facts.exec("DELETE FROM camera_frame WHERE name = 'latest'", {})
	if not ok then tell("This device could not clear the previous camera picture.") end
	return ok
end

-- The watch as the rows left it: restore zoom and withdraw pictures from
-- interrupted sessions and older bundles.
local function load(): boolean
	if loaded then return true end
	local rows = facts.query("SELECT state, zoom, ended_by, frame, text, image FROM camera_watch WHERE name = 'watch'", {})
	if not rows then return false end
	local r = rows[1]
	if r then
		zoom = if type(r.zoom) == "number" and r.zoom >= 1 then r.zoom else 1
		ended_by = if r.state == "on" then "restart" elseif type(r.ended_by) == "string" then r.ended_by else ""
		if (r.state == "on" or r.frame ~= "" or r.text ~= "" or r.image ~= "") and not retire() then return false end
	end
	loaded = clear_legacy()
	return loaded
end

local function cancel()
	local h: any = host
	if timer and h.cancel then
		h.cancel(timer)
	end
	timer = nil
end

local function retry_retire()
	if not storage_pending then return end
	if retire() then
		problem = nil
		invalidate()
	end
end

-- Ends both a pending start and an active watch.
function M.stop(by: string)
	activation = nil
	if not on then
		retry_retire()
		return
	end
	on, ready, capturing_at = false, false, nil
	ended_by = by
	kept_grid, last_grid, changing_since = nil, nil, nil
	frame_problem, ocr_problem = nil, nil
	cancel()
	system.keep_awake(false, "watch", true)
	if not retire() then schedule(STORAGE_RETRY) end
end

function M.close()
	M.stop("closed")
	open, visible, opened_by_agent, arm_at = false, false, false, nil
end

-- The selected foreground sheet, independent of native layout rebuilds.
function M.shown(shown: boolean)
	if shown and not visible and opened_by_agent then
		local deadline = clock.uptime() + ARM_DELAY
		arm_at = deadline
		host.after(ARM_DELAY, function()
			if arm_at == deadline and visible then invalidate() end
		end)
	elseif not shown then
		arm_at = nil
		if on or activation then M.stop("covered") end
	end
	visible = shown
end

local function parse(hex: any): { number }?
	if type(hex) ~= "string" or #hex < 2 then
		return nil
	end
	local out: { number } = table.create(#hex // 2)
	local sum = 0
	for i = 1, #hex - 1, 2 do
		local v = tonumber(string.sub(hex, i, i + 1), 16) or 0
		out[#out + 1] = v
		sum += v
	end
	-- Brightness against the picture's own mean, so the camera's exposure
	-- settling is not a change.
	local mean = sum / #out
	for i = 1, #out do
		out[i] -= mean
	end
	return out
end

-- The share of cells that differ between two grids, 0 to 1 (1 when they
-- cannot be compared).
function M.differs(a: { number }?, b: { number }?): number
	if not a or not b or #a ~= #b or #a == 0 then
		return 1
	end
	local n = 0
	for i = 1, #a do
		if math.abs(a[i] - b[i]) > CELL then
			n += 1
		end
	end
	return n / #a
end

-- The words of a picture laid out as they stand on it: lines at one height
-- are one row, left to right, so a label and its value read together.
function M.layout(lines: any): string
	if type(lines) ~= "table" then
		return ""
	end
	local list: { any } = {}
	for _, l in lines do
		if type(l) == "table" and type(l.text) == "string" and type(l.y) == "number" and type(l.height) == "number" and type(l.x) == "number" then
			table.insert(list, { text = l.text, x = l.x, mid = l.y + l.height / 2, h = l.height })
		end
	end
	table.sort(list, function(a: any, b: any): boolean
		if a.mid ~= b.mid then
			return a.mid < b.mid
		end
		return a.x < b.x
	end)
	local rows: { { any } } = {}
	local row_mid, row_h = 0, 0
	for _, l in list do
		local row = rows[#rows]
		if row and math.abs(l.mid - row_mid) <= 0.5 * math.min(row_h, l.h) then
			table.insert(row, l)
		else
			table.insert(rows, { l })
			row_mid, row_h = l.mid, l.h
		end
	end
	local out: { string } = {}
	for _, row in rows do
		table.sort(row, function(a: any, b: any): boolean
			return a.x < b.x
		end)
		local words: { string } = {}
		for _, l in row do
			table.insert(words, l.text)
		end
		table.insert(out, table.concat(words, "   "))
	end
	local text = table.concat(out, "\n")
	if #text > TEXT_MOST then
		text = string.sub(text, 1, TEXT_MOST)
		-- Never half a character.
		while #text > 0 and utf8.len(text) == nil do
			text = string.sub(text, 1, #text - 1)
		end
	end
	return text
end

-- Whether the words of two pictures differ by more than a reading's own
-- wobble: two rows, or a tenth of them.
function M.reads_differently(a: string, b: string): boolean
	local had: { [string]: number } = {}
	local count = 0
	for line in string.gmatch(a, "[^\n]+") do
		had[line] = (had[line] or 0) + 1
	end
	local fresh = 0
	for line in string.gmatch(b, "[^\n]+") do
		count += 1
		if (had[line] or 0) > 0 then
			had[line] -= 1
		else
			fresh += 1
		end
	end
	return fresh >= math.max(2, math.ceil(count / 10))
end

-- There is at most one capture in flight. Session and request timestamps
-- keep a late callback from reaching a stopped or replaced watch.
local function capture(options: any, receive: (any) -> ())
	local h: any = host
	local mine, at = session, clock.uptime()
	capturing_at = at
	h.camera_frame(options, function(res: any)
		if not on or not visible or session ~= mine or capturing_at ~= at then return end
		capturing_at = nil
		receive(res)
	end)
end

local function capture_problem(message: string?)
	if frame_problem ~= message then
		frame_problem = message
		invalidate()
	end
end

-- The comparison reference and counters follow the picture stored in
-- sqlpipe. If a write fails the next sample can still keep that change.
local function keep(score: number, big: boolean)
	local want_text = system.has("camera_text")
	capture({ image = true, text = want_text, max_pixels = MAX_PIXELS, quality = QUALITY }, function(res: any)
		if type(res) ~= "table" or type(res.data) ~= "string" or res.data == "" then
			capture_problem("The camera could not take a picture.")
			return
		end
		local text = M.layout(res.lines)
		local read = type(res.lines) == "table"
		local next_change = changes + (if big or (read and M.reads_differently(kept_text, text)) then 1 else 0)
		local next_seq = seq + 1
		local now = clock.wall_ms()
		local wrote, count = facts.exec([[UPDATE camera_watch SET frame = ?, seq = ?, changes = ?, score = ?, captured_at = ?,
			width = ?, height = ?, bytes = ?, mime = ?, text = ?, text_read = ?, image = ?, at = ?
			WHERE name = 'watch' AND state = 'on' AND session = ?]],
			{ session .. "/" .. tostring(next_seq), next_seq, next_change, score, now,
				res.width or 0, res.height or 0, res.bytes or 0, res.mime or "image/jpeg", text, if read then 1 else 0, res.data, now, session })
		if not wrote or count ~= 1 then
			capture_problem("The picture could not be kept on this device.")
			return
		end
		changes, seq = next_change, next_seq
		kept_grid = parse(res.grid) or last_grid
		kept_uptime, kept_text, changing_since = clock.uptime(), text, nil
		local reading_problem = if want_text and (res.text_error == true or not read) then "This device could not read text in the picture." else nil
		if ocr_problem ~= reading_problem then
			ocr_problem = reading_problem
			invalidate()
		end
		capture_problem(nil)
	end)
end

local function sample()
	timer = nil
	if storage_pending then
		retry_retire()
		if storage_pending then schedule(STORAGE_RETRY) end
		return
	end
	if not on or not visible then return end
	local now = clock.uptime()
	if (not ready and now - started_uptime >= CAMERA_READY_TIMEOUT)
		or (capturing_at and now - capturing_at >= CAPTURE_TIMEOUT) then
		M.stop("camera")
		if not storage_pending then problem = "Stopped: the camera did not answer." end
		invalidate()
		return
	end
	if now - kept_uptime >= IDLE_STOP then
		M.stop("idle")
		invalidate()
		return
	end
	schedule(nil)
	if not ready or capturing_at then return end
	capture({}, function(res: any)
		local grid = if type(res) == "table" then parse(res.grid) else nil
		if not grid then
			capture_problem("The camera could not read its preview.")
			return
		end
		if frame_problem == "The camera could not read its preview." then capture_problem(nil) end
		local moved = M.differs(last_grid, grid)
		last_grid = grid
		if not kept_grid then
			keep(1, true)
			return
		end
		local score = M.differs(kept_grid, grid)
		local at = clock.uptime()
		local age = at - kept_uptime
		if score >= CHANGED then
			changing_since = changing_since or at
			if age >= KEEP_GAP and (moved <= SETTLED or at - (changing_since :: number) >= SETTLE_WITHIN) then
				keep(score, true)
			end
		else
			changing_since = nil
			if score >= CHANGED_A_LITTLE and age >= LITTLE_GAP and moved <= SETTLED then
				keep(score, false)
			end
		end
	end)
end

schedule = function(delay: number?)
	local h: any = host
	cancel()
	if (on or storage_pending) and h.after then
		timer = h.after(delay or SAMPLE_EVERY, sample)
	end
end

local function begin(id: string, conversation: string)
	local now = clock.wall_ms()
	local wrote = facts.exec([[INSERT INTO camera_watch(name, session, state, thread, started_at, ended_at, ended_by, zoom, changes, at)
		VALUES('watch', ?, 'on', ?, ?, 0, '', ?, 0, ?)
		ON CONFLICT(name) DO UPDATE SET session = excluded.session, state = 'on', thread = excluded.thread,
			started_at = excluded.started_at, ended_at = 0, ended_by = '', zoom = excluded.zoom, changes = 0, at = excluded.at,
			frame = '', seq = 0, score = 0, captured_at = 0, width = 0, height = 0,
			bytes = 0, mime = '', text = '', text_read = 0, image = '']],
		{ id, conversation, now, zoom, now })
	if not wrote then
		tell("This device could not save the camera watch. The camera is off.")
		return
	end
	session = id
	on, ready, ended_by = true, false, ""
	seq, changes = 0, 0
	kept_grid, last_grid, changing_since = nil, nil, nil
	started_uptime = clock.uptime()
	kept_uptime, kept_text = started_uptime, ""
	system.keep_awake(true, "watch", true)
	schedule(nil)
end

local function conversation(): string?
	local c: any = S.chat
	if not c or type(c.thread_id) ~= "string" then return nil end
	local id = string.gsub(c.thread_id, "^mcp:", "")
	return if id ~= "" then id else nil
end

local function armed(): boolean
	return not opened_by_agent or (arm_at ~= nil and clock.uptime() >= arm_at)
end

local function start()
	if not open or not visible or not foreground or on or activation or not armed() or not has() then return end
	local thread = conversation()
	if not thread then
		tell("Open a conversation before starting a camera watch.")
		return
	end
	retry_retire()
	if storage_pending or not load() then
		tell("This device could not prepare its storage. The camera is off.")
		return
	end
	local h: any = host
	local id = "w" .. string.gsub(h.request_id(), "-", "")
	activation = id
	problem, blocked = nil, false
	system.permission("camera", true, function(state: string)
		if activation ~= id then return end
		activation = nil
		if not open or not visible or not foreground or conversation() ~= thread then return end
		if state == "granted" then
			local c: any = S.chat
			conversation_title = if type(c.title) == "string" and c.title ~= "" then c.title else thread
			begin(id, thread)
		else
			blocked = state == "blocked"
			problem = if blocked then "Jevons is not allowed to use the camera. Allow it in Settings." else "Jevons was not allowed to use the camera."
		end
		invalidate()
	end)
end

function M.lifecycle(state: string)
	if state == "background" then
		foreground = false
		M.stop("background")
	elseif state == "active" then
		foreground = true
		retry_retire()
		if open and blocked then
			system.permission("camera", false, function(permission: string)
				if open and foreground and blocked and permission ~= "blocked" then
					blocked, problem = false, nil
					invalidate()
				end
			end)
		end
	end
end

function M.restore()
	load()
	if storage_pending then schedule(STORAGE_RETRY) end
end

function M.action(id: string, value: any, origin: string?): boolean
	if id == OPEN then
		retry_retire()
		load()
		local c: any = S.chat
		if c then c.attach_open = nil end
		open = true
		return true
	elseif id == START then
		if origin == "gesture" then start() end
		return true
	elseif id == STOP then
		M.stop("owner")
		return true
	elseif id == DONE or id == SHEET .. ".dismiss" then
		M.close()
		return true
	elseif id == SETTINGS then
		system.open_settings("app")
		return true
	elseif id == CAMERA .. ".ready" then
		if on then
			ready = true
			-- The zoom is this module's; the camera says only how far it goes.
			if type(value) == "table" and type(value.zoom_max) == "number" and value.zoom_max >= 1 and zoom > value.zoom_max then
				M.action(CAMERA .. ".zoom", value.zoom_max)
			end
			schedule(nil)
		end
		return true
	elseif id == CAMERA .. ".zoom" then
		if on and visible and type(value) == "number" and value >= 1 then
			local next_zoom = math.floor(value * 100 + 0.5) / 100
			if facts.exec("UPDATE camera_watch SET zoom = ?, at = ? WHERE name = 'watch' AND session = ?",
				{ next_zoom, clock.wall_ms(), session }) then
				zoom = next_zoom
				-- The picture kept was taken at the old zoom.
				kept_grid = nil
			else
				tell("This device could not save the camera zoom.")
			end
		end
		return true
	elseif id == CAMERA .. ".failed" then
		if on then
			M.stop("camera")
			if not storage_pending then problem = if type(value) == "string" then value else "The camera stopped." end
		end
		return true
	end
	return false
end

-- The choice in the conversation's attach row, where the camera is.
function M.choice(): (string?, string?)
	if not has() then
		return nil, nil
	end
	return OPEN, "Watch a screen"
end

local function zoom_words(): string
	return string.format("%.1f×", zoom)
end

function M.sheet(): any?
	if not open then
		return nil
	end
	local body: { any } = {}
	if on then
		local h: any = host
		local sc = if h.screen then h.screen() else nil
		local tall = if type(sc) == "table" and type(sc.height) == "number" then sc.height else 640
		table.insert(body, { type = "text", id = "watchState", text = "🔴 Watching. The agent in “" .. conversation_title .. "” can see the picture.", font = { size = 15, weight = "semibold" } })
		table.insert(body, { type = "button", id = STOP, title = "Stop watching", label = "Stop watching", style = "bordered", min_height = TOUCH_MIN, max_width = "infinity" })
		local warning = problem or frame_problem or ocr_problem
		if warning then
			table.insert(body, { type = "text", id = "watchProblem", text = warning, color = "red", font = { size = 15 } })
		end
		table.insert(body, {
			type = "camera", id = CAMERA, height = math.clamp(math.floor(tall * 0.37), 80, 480), max_width = "infinity",
			zoom = zoom, fallback = "Starting the camera…", label = "What the camera sees",
		})
		table.insert(body, { type = "text", id = "watchZoom", color = "secondary", font = { size = 13 },
			text = (if zoom > 1.04 then "Zoom " .. zoom_words() .. ". " else "") .. "Pinch to zoom." })

	else
		table.insert(body, { type = "text", id = "watchHow", color = "secondary", font = { size = 13 },
			text = "The agent in this conversation can see the latest picture and its text while you watch. Stopping withdraws the shared picture." })
		if blocked then
			table.insert(body, { type = "button", id = SETTINGS, title = "Open Settings", label = "Open Settings to allow the camera", style = "bordered", min_height = TOUCH_MIN, max_width = "infinity" })
		elseif has() then
			table.insert(body, { type = "button", id = START, owner_gesture = true, disabled = not armed(), title = "Start watching", label = "Start watching", style = "prominent", min_height = TOUCH_MIN, max_width = "infinity" })
		else
			table.insert(body, { type = "text", id = "watchNone", text = "This device cannot show its camera in Jevons yet.", font = { size = 15 } })
		end
		local said = problem or ended(ended_by)
		if said then
			table.insert(body, { type = "text", id = "watchEnded", text = said, color = if problem then "red" else "secondary", font = { size = 15 } })
		end
	end
	local content = { type = "vstack", spacing = 12, padding = { 16, 16 }, max_width = "infinity",
		frame_align = "topLeading", align = "leading", children = body }
	return {
		id = SHEET,
		node = {
			type = "navigation",
			title = "Camera watch",
			trailing = { { type = "button", id = DONE, title = "Done" } },
			children = {
				if on then content else {
					type = "scroll", id = "watch.disclosure", max_width = "infinity", max_height = "infinity", children = { content },
				},
			},
		},
	}
end

-- The link kind `watch` (targets.luau): the sheet, its start disclosure
-- from `watch/on`, and `watch/off`.
function M.link(rest: string, by: string, glyph: string, press: (string) -> ()): any?
	if not has() then
		return nil
	end
	if rest == "" then
		return {
			glyph = glyph,
			label = "Camera watch",
			address = "watch",
			act = function(): (boolean, string?)
				if not open then opened_by_agent = by == "agent" end
				press(OPEN)
				return open, nil
			end,
		}
	elseif rest == "on" then
		if on then
			return { glyph = glyph, label = "Camera watch is on", address = "watch/on", settled = true }
		elseif by ~= "link" then
			return { glyph = glyph, label = "Camera watch", address = "watch/on", refuse = "Only the owner’s tap starts the camera. Write the link, or open watch." }
		end
		return {
			glyph = glyph,
			label = "Camera watch: start…",
			address = "watch/on",
			switch = "Camera watch",
			way = "on",
			act = function(): (boolean, string?)
				press(OPEN)
				return open, nil
			end,
		}
	elseif rest == "off" then
		if not on and not activation and not storage_pending then
			return { glyph = glyph, label = "Camera watch is off", address = "watch/off", settled = true }
		end
		return {
			glyph = glyph,
			label = "Camera watch: turn off",
			address = "watch/off",
			switch = "Camera watch",
			way = "off",
			act = function(): (boolean, string?)
				M.stop(if by == "link" then "owner" else "agent")
				return not storage_pending, if storage_pending then problem else "The camera watch is off."
			end,
		}
	end
	return nil
end

return M
