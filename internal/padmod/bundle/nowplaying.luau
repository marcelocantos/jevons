--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- What Jevons says where the platform shows what is playing: the media
-- session (host.media_session). A car shows the session's title, artist,
-- album and art on its screen over Bluetooth, and sends its wheel and screen
-- buttons back to it (car.luau takes them). This module alone asks for the
-- session; voice.luau and car.luau call update() when anything it is made
-- of may have changed, and only a change is sent.
--
-- The session is held while hands-free is on (its buttons are the owner's
-- way to stop it), while car mode is on (the wheel's button is the
-- microphone), and while a car is connected and Jevons is listening or
-- speaking (and thinking, once held: a turn keeps the screen from listening
-- to its reply). Otherwise it is let go, so the owner's music app shows on
-- the car as it would without Jevons.
--
-- In a car (one connected, or car mode on) the session says what is happening: the title is
-- "Listening…", "Thinking…", the first line of the reply being said, or why
-- it is stopped; the artist is Jevons and the topic the conversation is on;
-- the album how many topics wait on the owner. The art is a tile to read at
-- a glance while driving, with no words from the conversation in it:
--   its colour is the topic's (a theme's gold, as its chip; otherwise a
--   colour of its own, from its id, the same every time);
--   in the middle the topic's symbol (its own emoji, else its repo's icon,
--   else the initials of its badge); with no topic, the state's glyph, large,
--   on the state's colour;
--   when the Mac has drawn the topic a picture from its title
--   (topicart.luau), the picture is the whole tile instead of colour and
--   symbol, the disc and the number over it;
--   a disc in the corner with the state's glyph: a microphone (blue,
--   listening), a speaker (green, speaking), three dots (amber, thinking),
--   "!" (red, something failed: recognition, the Mac), two bars (grey,
--   paused);
--   a number in the other corner: the topics waiting on the owner.
-- The art is drawn only when the topic, state or count changes; the host
-- keeps the last one by its key.
-- Without a car the session says "Jevons", as it always has: the phone's
-- own shade gains nothing it did not show before.

local S = require("state")
local clock = require("clock")

local M = {}

local LOG = "client.nowplaying"
-- The art's side, in pixels, and the grid it is drawn on.
local ART_SIZE = 256
local GRID = 100

-- The host's names for the buttons a session takes (host.media_session).
local ACTIONS: { [string]: { [string]: string } } = {
	android = { play = "play", pause = "pause", play_pause = "play_pause", stop = "stop", next = "skip_to_next", previous = "skip_to_previous" },
	ios = { play = "play", pause = "pause", play_pause = "toggle_play_pause", stop = "stop", next = "next_track", previous = "previous_track" },
}

-- The state's colour and glyph (a 24-point drawing, white on the colour).
local STATE_COLOR: { [string]: string } = {
	listening = "#2563EB", speaking = "#16A34A", thinking = "#D97706",
	failed = "#DC2626", paused = "#6B7280", idle = "#6B7280",
}
-- The pad's own colours: a theme's chip (topics.luau THEME_FILL, THEME_INK)
-- and a topic waiting on the owner (topics.luau STATE_COLOR).
local THEME_FILL, THEME_INK = "#F3D07A", "#142238"
local WAITING_COLOR = "#C2410C"
local NO_TOPIC = "#1F2937"
local WHITE = "#FFFFFF"

local N: any = { key = nil, art_key = nil, since = nil, held_for = nil }

local function log(what: string, detail: any?)
	if host.event then
		host.event(LOG, what, detail or {})
	end
end

local function stroke(op: any, color: string, width: number?): any
	op.stroke, op.width, op.cap, op.join = color, width or 2.2, "round", "round"
	return op
end

local function glyph(state: string, color: string): { any }
	if state == "listening" or state == "idle" then
		return {
			{ op = "rect", x = 9, y = 3, w = 6, h = 11, r = 3, fill = color },
			stroke({ op = "path", d = { "M", 5, 11, "Q", 5, 18, 12, 18, "Q", 19, 18, 19, 11 } }, color),
			stroke({ op = "line", x1 = 12, y1 = 18, x2 = 12, y2 = 21 }, color),
			stroke({ op = "line", x1 = 8, y1 = 21, x2 = 16, y2 = 21 }, color),
		}
	elseif state == "speaking" then
		return {
			{ op = "path", d = { "M", 3, 9.5, "L", 7, 9.5, "L", 12, 5, "L", 12, 19, "L", 7, 14.5, "L", 3, 14.5, "Z" }, fill = color },
			stroke({ op = "path", d = { "M", 15, 9, "Q", 17, 12, 15, 15 } }, color),
			stroke({ op = "path", d = { "M", 17.5, 6.5, "Q", 21.5, 12, 17.5, 17.5 } }, color),
		}
	elseif state == "thinking" then
		return {
			{ op = "circle", x = 6, y = 12, r = 2.4, fill = color },
			{ op = "circle", x = 12, y = 12, r = 2.4, fill = color },
			{ op = "circle", x = 18, y = 12, r = 2.4, fill = color },
		}
	elseif state == "failed" then
		return {
			stroke({ op = "line", x1 = 12, y1 = 4.5, x2 = 12, y2 = 14 }, color, 3.4),
			{ op = "circle", x = 12, y = 19, r = 2, fill = color },
		}
	end
	return { -- paused
		{ op = "rect", x = 6.5, y = 5, w = 4, h = 14, r = 1, fill = color },
		{ op = "rect", x = 13.5, y = 5, w = 4, h = 14, r = 1, fill = color },
	}
end

-- A colour of the topic's own, the same every time: a hue from its id, dark
-- enough for white on it.
local function topic_color(id: string): string
	local h = 0
	for i = 1, #id do
		h = (h * 31 + string.byte(id, i)) % 3600
	end
	local hue, sat, light = (h / 10) / 360, 0.55, 0.36
	local function channel(t: number): number
		local q = if light < 0.5 then light * (1 + sat) else light + sat - light * sat
		local p = 2 * light - q
		t = t % 1
		local v = if t < 1 / 6 then p + (q - p) * 6 * t
			elseif t < 1 / 2 then q
			elseif t < 2 / 3 then p + (q - p) * (2 / 3 - t) * 6
			else p
		return math.floor(v * 255 + 0.5)
	end
	return string.format("#%02X%02X%02X", channel(hue + 1 / 3), channel(hue), channel(hue - 1 / 3))
end

-- Up to two letters for a topic with no symbol: its badge's (or title's)
-- first words.
local function initials(topic: any): string
	local words = tostring(topic.badge or topic.title or "")
	local out = ""
	for w in string.gmatch(words, "[%w]+") do
		out ..= string.upper(string.sub(w, 1, 1))
		if #out >= 2 then
			break
		end
	end
	return if out == "" then "?" else out
end

-- The tile, on a GRID-point square: {key, ops}. The key names everything
-- it is drawn from, so the host draws it again only when one changes.
-- The topic's picture, if the Mac has drawn it one (topicart.luau).
local function picture_of(topic: any?): any?
	if topic == nil or type(topic.id) ~= "string" then
		return nil
	end
	local ok, art = pcall(require, "topicart")
	if not ok or type(art) ~= "table" then
		return nil
	end
	art.refresh()
	return art.picture(topic.id)
end

local function tile(topic: any?, state: string, waiting: number): (string, () -> { any })
	-- No topic: the state is the whole picture, in its colour.
	local fill = if topic == nil then (if state == "idle" then NO_TOPIC else STATE_COLOR[state] or NO_TOPIC)
		elseif topic.kind == "theme" then THEME_FILL else topic_color(topic.id)
	local ink = if topic and topic.kind == "theme" then THEME_INK else WHITE
	local pic = picture_of(topic)
	local symbol = if topic == nil then "" elseif pic then "a:" .. tostring(pic.hash) elseif topic.symbol then "s:" .. topic.symbol
		elseif topic.repo_icon then "r:" .. tostring(topic.repo_icon.key)
		else "i:" .. initials(topic)
	local count = if waiting > 9 then "9+" elseif waiting > 0 then tostring(waiting) else ""
	local key = table.concat({ fill, symbol, state, count }, "|")
	return key, function(): { any }
		local ops: { any } = { { op = "rect", x = 0, y = 0, w = GRID, h = GRID, fill = fill } }
		if topic == nil then
			table.insert(ops, { op = "group", translate = { x = 20, y = 20 }, scale = 60 / 24, ops = glyph(state, ink) })
		else
			if pic then
				table.insert(ops, { op = "image", x = 0, y = 0, w = GRID, h = GRID, fit = "stretch", data = pic.data })
			elseif topic.symbol then
				table.insert(ops, { op = "text", text = topic.symbol, x = 0, y = 4, w = GRID, h = 76, size = 50, align = "center", valign = "center", color = ink })
			elseif topic.repo_icon and type(topic.repo_icon.ops) == "table" then
				local size = topic.repo_icon.size or 24
				table.insert(ops, { op = "group", translate = { x = 24, y = 16 }, scale = 52 / size, ops = topic.repo_icon.ops })
			else
				table.insert(ops, { op = "text", text = initials(topic), x = 0, y = 4, w = GRID, h = 76, size = 40, weight = "bold", align = "center", valign = "center", color = ink })
			end
			if state ~= "idle" then
				-- The state, on a disc in the bottom-right corner.
				table.insert(ops, { op = "circle", x = 76, y = 76, r = 22, fill = STATE_COLOR[state] or STATE_COLOR.idle, stroke = WHITE, width = 3 })
				table.insert(ops, { op = "group", translate = { x = 76 - 14, y = 76 - 14 }, scale = 28 / 24, ops = glyph(state, WHITE) })
			end
		end
		if count ~= "" then
			table.insert(ops, { op = "circle", x = 82, y = 18, r = 15, fill = WAITING_COLOR, stroke = WHITE, width = 3 })
			table.insert(ops, { op = "text", text = count, x = 62, y = 3, w = 40, h = 30, size = 20, weight = "bold", align = "center", valign = "center", color = WHITE })
		end
		return { { op = "group", scale = ART_SIZE / GRID, ops = ops } }
	end
end

local function names(portable: { string }): { string }
	local map = ACTIONS[S.platform or "android"] or ACTIONS.android
	local out: { string } = {}
	for _, n in portable do
		table.insert(out, map[n])
	end
	return out
end

-- The session as it should be now, and the key that tells it from the last
-- one (art drawn only for a new art key). nil: let it go.
local function want(): (any?, string?)
	local voice = require("voice")
	local c = S.chat
	local g: any = if type(voice.glance) == "function" then voice.glance(c)
		else { state = if type(voice.phase) == "function" then voice.phase() else "idle" }
	local state = g.state or "idle"
	-- In a car: one is connected, or car mode is on (the owner started it
	-- by hand, with the car's Bluetooth not seen as a car).
	local car = S.car_connected == true or S.in_car == true
	local hands_free = S.background_audio == true
	local busy = state == "listening" or state == "speaking"
	-- Thinking keeps a session a turn already took; it does not take one.
	local held = hands_free or S.in_car == true or (car and (busy or (state == "thinking" and N.key ~= nil)))
	if not held then
		return nil, nil
	end
	local portable = { "play", "pause", "play_pause" }
	if hands_free then
		table.insert(portable, "stop")
	end
	if car then
		table.insert(portable, "next")
		table.insert(portable, "previous")
	end
	local playing = if hands_free then (if type(voice.live) == "function" then voice.live() ~= false else true)
		else (busy or state == "thinking")
	local spec: any = {
		title = "Jevons",
		state = if playing then "playing" else "paused",
		actions = names(portable),
	}
	local art_key = ""
	if car then
		local ok, topics = pcall(require, "topics")
		local seen: any = if ok and type(topics) == "table" and type(topics.glance) == "function" then topics.glance(c) else { waiting = 0 }
		local topic = seen.topic
		local waiting = seen.waiting or 0
		spec.title = g.line or "Jevons"
		spec.artist = "Jevons" .. (if topic then " · " .. tostring(topic.badge or topic.title or "") else "")
		spec.album = if waiting == 1 then "1 topic waiting on you" elseif waiting > 1 then tostring(waiting) .. " topics waiting on you" else nil
		local key, draw = tile(topic, state, waiting)
		art_key = key
		if key == N.art_key then
			spec.art = { key = key }
		else
			spec.art = { key = key, size = ART_SIZE, ops = draw() }
		end
		spec._glance = { state = state, waiting = waiting, topic = topic ~= nil }
	end
	local key = table.concat({ spec.title, spec.artist or "", spec.album or "", spec.state, table.concat(spec.actions, ","), art_key }, "\0")
	return spec, key
end

-- Sends the session as it should be now, when it differs from the last.
function M.update()
	if not host.media_session then
		return
	end
	local spec, key = want()
	if key == N.key then
		return
	end
	local glance = if spec then spec._glance else nil
	if spec then
		spec._glance = nil
	end
	local ok = pcall(host.media_session, spec)
	if not ok then
		log("media session refused")
		return
	end
	if spec and N.key == nil then
		N.since = clock.uptime()
		log("media session held", { car = S.car_connected == true, hands_free = S.background_audio == true, car_mode = S.in_car == true })
	elseif spec == nil then
		N.since = nil
		log("media session let go")
	end
	N.key = key
	if spec and spec.art then
		local was = N.art_key
		N.art_key = spec.art.key
		if was ~= N.art_key and glance then
			-- What the car's tile shows, never the reply's words.
			log("car tile", glance)
		end
	end
end

-- The host ended the session on its own (the audio was stopped): the next
-- update asks again, whole. The host keeps the last art.
function M.forget()
	N.key = nil
end

-- Seconds since this session was taken (huge without one): a pause or play
-- a car sends as it switches to us is not the owner's.
function M.age(): number
	if not N.since then
		return math.huge
	end
	return clock.uptime() - N.since
end

return M
