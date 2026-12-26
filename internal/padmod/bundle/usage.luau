--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

local clock = require("clock")
local json = require("json")

-- The usage meter in the chat's bar (🎯T159): what the owner's plans have
-- left, as the T3 Code usage plugin shows it
-- (https://github.com/marcelocantos/t3-plugins, usage/). One upright bar
-- per allowance window, grouped by provider; a tap opens the burn charts.
--
-- The readings, pace and bands are service-owned facts read from the chat
-- replica. Last-known readings are drawn grey; Limits says since when there
-- has been no reading, and why.
-- Both pictures are display lists: no host draws any of this itself.

local S = require("state")
local providers = require("providers")
local theme = require("theme")
local overlay = require("overlay")
local decide = require("decide")
local intoview = require("intoview")
local highlight = require("highlight")
-- The month's voice spend is a line on the Limits tab, on demand only.
local has_budget, voicebudget = pcall(require, "voicebudget")
if not has_budget then
	voicebudget = nil
end
-- The year-long trend (🎯T1469) is the pop-up's second tab, beside the
-- limits' charts. The bar shows only the meter's bars (owner, 2026-12-15).
-- A fault in the trend never takes the meter.
local has_trend, trend = pcall(require, "usagetrend")
if not has_trend then
	trend = nil
end

local M = {}

-- Refresh ages and reset times even while the replica is idle.
local REDRAW_EVERY = 30

-- The bar: sizes in points. The whole of it is one touch target.
local METER_HEIGHT = 48
local BAR_TOP = 6
local BAR_HEIGHT = 28
-- A reading always draws at least this much fill, in points: the stub that
-- shows a 0% window's band colour (halved from 3, owner, 2026-12-22).
local MIN_FILL = 1.5
-- A bar's outline is 1 point wide. The pace tick across a bar starts and
-- ends this far inside the bar's edges (the outline and a half-point gap),
-- so it never runs over or past the outline (owner, 2026-12-13).
local OUTLINE = 1
local TICK_INSET = OUTLINE + 0.5
-- Under each provider's bars, its mark and nothing else (owner,
-- 2026-12-13): LOGO points square, centred under the group, in the room
-- between the bars and the bar's foot. A mark wider than its bars reaches
-- into the gap between providers, so the meter keeps its width; providers
-- move apart only as far as keeps LOGO_GAP between two marks. A grey mark
-- is a reading that is not current, the only sign the bar gives (owner,
-- 2026-12-24: no label, "I don't want to noise up the UI").
local LOGO_TOP = 36
local LOGO = 11
local LOGO_GAP = 2
-- The provider's mark before its name in Limits.
local NAME_LOGO = 14
local NAME_SIZE = 15
local NAME_GAP = 6
local NOTE_SIZE = 11
-- A stale backend's reason, in the pop-up: its size and line height.
local REASON_SIZE = 12
local REASON_LINE = 16
local EDGE = 6
-- {bar width, gap between bars, gap between providers}, on a screen with
-- room and on a narrow one.
local ROOMY = { bar = 6, gap = 3, group = 8 }
local NARROW = { bar = 4, gap = 2, group = 5 }
local NARROW_BELOW = 600
local WORDS_WIDTH = 52

-- The pop-up.
local SCRIM = "#0B1B3359"
local SCRIM_MARGIN = 20
local CARD_PADDING = 14
local TWO_COLUMNS_FROM = 620
local COLUMN_GAP = 22
local PROVIDER_ROW = 30
local CELL_LINE = 20
local CELL_NOTE = 16
local CHART_HEIGHT = 64
local CELL_GAP = 14
local SHORT_NOTE_BELOW = 360
local FALLBACK_WIDTH = 320
-- What stands between the screen's safe area and the pop-up's rows: the
-- chat's navigation bar above the scrim, and the card's own header row.
local NAV_BAR_HEIGHT = 60
local CARD_TOP_PADDING = 8
local PANEL_SPACING = 6
-- The pop-up's tabs: the limits' charts, and the year's trend. Each tab's
-- words are short and wrap rather than being cut off.
local TAB_LIMITS = "limits"
local TAB_TREND = "trend"
local TAB_TITLES: { [string]: string } = { [TAB_LIMITS] = "Limits", [TAB_TREND] = "Trend" }
local TABS = { TAB_LIMITS, TAB_TREND }

-- The meter's colours on a light surface (usage.css, light theme).
local BAND_COLOUR: { [string]: string } = {
	ok = "#10B981",
	ahead = "#D97706",
	hot = "#EF4444",
	under = "#2563EB",
	locked = "#7C3AED",
}
local EXHAUSTED = "#E10600"
local GREY = "#65758B8C"
-- A stale bar is its band colour at half strength (usage-states.md): the same
-- #RRGGBB with an alpha of 0x80 appended.
local STALE_ALPHA = "80"
local function dim(colour: string): string
	return colour .. STALE_ALPHA
end
local TRACK = "#26364B1F"
local INK = theme.chrome.ink
local MUTED = theme.chrome.muted
local PLOT = "#FFFFFF"
local PLOT_EDGE = "#26364B33"
local PACE_LINE = "#0000004D"

-- A served band as the owner reads it on a chart's heading.
local BAND_WORDS: { [string]: string } = {
	ok = "on pace",
	ahead = "ahead of pace",
	hot = "hot",
	under = "behind pace",
	locked = "far behind pace",
	exhausted = "exhausted",
}

local U: any = {
	open = false,
	-- The view keeps the chosen tab and the trend measure across restarts.
	tab = nil,
	rev = 0,
}
local cache: any = {}

local function redraw()
	if host.invalidate then
		host.invalidate()
	end
end

local function num(v: any): number?
	if type(v) == "number" and v == v and v ~= math.huge and v ~= -math.huge then
		return v
	end
	return nil
end

local function clamp(v: number, lo: number, hi: number): number
	return math.max(lo, math.min(hi, v))
end

local function timestamp(ms: any): number?
	local n = num(ms)
	return if n and n > 0 then n / 1000 else nil
end

local function read()
	local ok, rows = pcall(host.chat_query, "SELECT revision, pending, problem FROM usage_limit_source WHERE pk = 1", {})
	local source = if ok and type(rows) == "table" then rows[1] else nil
	if source == nil then
		if U.snap ~= nil then
			U.snap = nil
			U.rev += 1
		end
		return
	end
	local stamp = source.revision .. "|" .. tostring(source.pending) .. "|" .. source.problem
	if U.snap and U.snap.stamp == stamp then
		return
	end
	local bo, providers_rows = pcall(host.chat_query, [[
		SELECT provider, display_name, driver, label, company, status, reason, stale, stale_reason, as_of, stale_after
		FROM usage_limit_backend WHERE active = 1 ORDER BY ord]], {})
	local wo, windows = pcall(host.chat_query, [[
		SELECT provider, name, model, used_percent, remaining_percent, band, resets_at,
			limit_seconds, state, label, short_label, family, history, pace_line
		FROM usage_limit WHERE active = 1 ORDER BY ord]], {})
	if not bo or not wo or type(providers_rows) ~= "table" or type(windows) ~= "table" then
		return
	end
	local by_provider: { [string]: any } = {}
	for _, b in providers_rows do
		b.windows = {}
		by_provider[b.provider] = b
	end
	for _, w in windows do
		local b = by_provider[w.provider]
		if b then
			w.history = json.decode(w.history)
			w.pace_line = json.decode(w.pace_line)
			table.insert(b.windows, w)
		end
	end
	U.snap = { stamp = stamp, backends = providers_rows, pending = source.pending == 1, problem = source.problem }
	U.rev += 1
end

-- The host rebuilds the sheet after replica updates. The timer only
-- redraws ages, the pace marker and expiry while a chat is open and the
-- pad is in front: behind the lock screen nobody sees them, and the redraw
-- ran every 30 s all night. Coming forward draws the view, which arms it
-- again.
local function in_front(): boolean
	return S.lifecycle == nil or S.lifecycle == "active"
end

function M.step()
	if U.chat ~= S.chat then
		U.chat = S.chat
		U.open = false
	end
	read()
	if U.timer == nil and S.chat and host.after and in_front() then
		U.timer = host.after(REDRAW_EVERY, function()
			U.timer = nil
			if S.chat and in_front() then
				redraw()
			end
		end)
	end
end

local function lost(): boolean
	return U.snap == nil or U.snap.problem ~= "" or U.snap.pending
end

-- The one stale rule (usage-states.md): the meter's served stale flag, its
-- served stale_after deadline reached by this device's clock, or a lost meter.
local function stale(b: any, now: number): boolean
	local deadline = timestamp(b.stale_after)
	return lost() or b.stale == 1 or (deadline ~= nil and now >= deadline)
end

-- How a window is painted: its band's colour, whether the meter says it is
-- spent (state "exhausted"), and the used figure it served. Any reading, 0%
-- included, is drawn at least MIN_FILL tall, so a bar that has just opened is
-- never mistaken for no data (usage-states.md).
local function paint(w: any): any
	local band = if type(w.band) == "string" then w.band else ""
	local colour = if band == "exhausted" then BAND_COLOUR.hot else BAND_COLOUR[band]
	local missing = w.state == "missing"
	local used = if missing then nil else num(w.used_percent)
	return { band = band, colour = colour, spent = w.state == "exhausted", used = if used then clamp(used, 0, 100) else nil }
end

-- An age in a word: "now", "45m", "7h", "3d".
local function age_word(seconds: number): string
	local s = math.max(0, math.floor(seconds))
	if s < 60 then
		return "now"
	elseif s < 3600 then
		return tostring(math.floor(s / 60)) .. "m"
	elseif s < 86400 then
		return tostring(math.floor(s / 3600)) .. "h"
	end
	return tostring(math.floor(s / 86400)) .. "d"
end

-- A moment in this device's time: "18:40", with its day when that was not
-- today.
local function since(at: number, now: number): string
	local ok, stamp = pcall(function(): string
		local today = os.date("%x", math.floor(now)) == os.date("%x", math.floor(at))
		local form = if today then "%H:%M" elseif now - at < 518400 then "%a %H:%M" else "%d %b %H:%M"
		return os.date(form, math.floor(at)) :: string
	end)
	return if ok and type(stamp) == "string" then stamp else age_word(now - at) .. " ago"
end

local function ago(seconds: number): string
	local word = age_word(seconds)
	return if word == "now" then "just now" else word .. " ago"
end

-- Where the pace line stands at the pad's own clock, as a percentage of the
-- limit. Pace moves with time, so the service serves the line (a fact that
-- changes only with the window or its burn profile) and never the point on
-- it: rewriting that point every minute woke every pad for nothing. The pad
-- reads the line before its first point and after its last as their values.
local function pace_at(w: any, now: number): number?
	local line = w.pace_line
	if type(line) ~= "table" then
		return nil
	end
	local from_at: number?, from_used: number? = nil, nil
	for _, point in line do
		local at, used = timestamp(point[1]), num(point[2])
		if at and used then
			if now <= at then
				if from_at == nil or from_used == nil then
					return used
				end
				return from_used + (used - from_used) * clamp((now - from_at) / math.max(at - from_at, 1e-9), 0, 1)
			end
			from_at, from_used = at, used
		end
	end
	return from_used
end

-- Pace less used, as the meter defines the gap; no reading, no gap.
local function gap_of(w: any, pace: number?): number?
	local used = if w.state == "missing" then nil else num(w.used_percent)
	return if pace and used then pace - used else nil
end

local function percent(v: number?): string
	return if v then string.format("%d%%", math.floor(v + 0.5)) else "—"
end

-- The names are the meter's, served (usage-states.md); the provider id is
-- only the last word when a row predates them.
local function provider_label(b: any): string
	return if type(b.label) == "string" and b.label ~= "" then b.label else tostring(b.provider or "Provider")
end

local function window_label(w: any): string
	return if type(w.label) == "string" and w.label ~= "" then w.label else "Usage"
end

-- When a window rolls over, in this device's time, and how long that is:
-- "Fri 09:59 · 5d".
local function rollover(at: number?, now: number): string
	if not at then
		return "—"
	end
	local left = at - now
	local span = if left <= 0 then "0m" elseif left < 5400 then tostring(math.max(1, math.floor(left / 60 + 0.5))) .. "m" elseif left < 259200 then tostring(math.floor(left / 3600 + 0.5)) .. "h" else tostring(math.floor(left / 86400 + 0.5)) .. "d"
	local ok, stamp = pcall(function(): string
		return os.date(if left >= 604800 then "%d %b %H:%M" else "%a %H:%M", math.floor(at)) :: string
	end)
	return if ok and type(stamp) == "string" then stamp .. " · " .. span else span
end

-- The providers the meter serves (it leaves out any provider the owner does not use).
local function backends(): { any }
	return if U.snap then U.snap.backends else {}
end

local function text_op(text: string, x: number, y: number, w: number, h: number, size: number, color: string, align: string?, weight: string?): any
	return { op = "text", text = text, x = x, y = y, w = w, h = h, size = size, font = theme.text_font, color = color, align = align or "left", valign = "center", weight = weight }
end

-- Words broken into lines no wider than width at size, at spaces (a word
-- longer than a line has a line of its own): a text op is one line, so
-- words that must never be cut off are wrapped here. Measured when the host
-- can, else estimated generously.
local function text_width(t: string, size: number): number
	if host.measure_text then
		local m = host.measure_text(t, { size = size, font = theme.text_font })
		if type(m) == "table" and type(m.width) == "number" then
			return m.width
		end
	end
	return (utf8.len(t) or #t) * size * 0.6
end

local function wrap_lines(text: string, width: number, size: number): { string }
	local lines: { string } = {}
	local line = ""
	for word in string.gmatch(text, "%S+") do
		local trial = if line == "" then word else line .. " " .. word
		if line ~= "" and text_width(trial, size) > width then
			table.insert(lines, line)
			line = word
		else
			line = trial
		end
	end
	if line ~= "" then
		table.insert(lines, line)
	end
	return lines
end

-- Why a backend's reading is not fresh, as the meter served it; nil when
-- it is fresh or says nothing.
local function stale_reason(b: any): string?
	local r = b.stale_reason
	return if type(r) == "string" and string.match(r, "%S") then r else nil
end

local function screen_width(): number?
	local sc = if host.screen then host.screen() else nil
	return sc and tonumber(sc.width)
end

-- The mark a backend is drawn with: the vendor the meter served.
local function mark_of(b: any): any
	return b.company
end

-- A picture is drawn again when the readings change, or the clock has
-- moved on enough to change an age.
local function cached(slot: string, key: string, build: () -> any): any
	local stamp = key .. "|" .. tostring(U.rev) .. "|" .. tostring(math.floor(clock.wall() / REDRAW_EVERY)) .. "|" .. tostring(lost())
	local have = cache[slot]
	if have and have.stamp == stamp then
		return have.value
	end
	local value = build()
	cache[slot] = { stamp = stamp, value = value }
	return value
end

local function meter_node(width: number, ops: { any }, label: string): any
	-- (role: it is the way into the charts, which are the ones to keep.)
	return { type = "drawing", id = "usage.open", role = "decor", on_tap = true, label = label, width = width, height = METER_HEIGHT, ops = ops }
end

-- A few words where there are no bars to draw.
local function meter_words(words: string, label: string): any
	return meter_node(WORDS_WIDTH, { text_op(words, 0, 0, WORDS_WIDTH, METER_HEIGHT, 11, MUTED, "center") }, label)
end

local function draw_meter(): any?
	local list = backends()
	if #list == 0 then
		return meter_words("Usage ?", "Usage unavailable")
	end
	local now = clock.wall()
	local m = if (screen_width() or NARROW_BELOW) < NARROW_BELOW then NARROW else ROOMY
	local ops: { any } = {}
	local x = EDGE
	local said: { string } = {}
	-- The right edge of the last mark drawn.
	local last_mark = -math.huge
	for i, b in list do
		if i > 1 then
			x += m.group
		end
		local old = stale(b, now)
		local windows = b.windows
		local slots = math.max(1, #windows)
		local bars = slots * m.bar + (slots - 1) * m.gap
		local overhang = math.max(0, (LOGO - bars) / 2)
		x = math.max(x, last_mark + LOGO_GAP + overhang, overhang)
		local from = x
		for j, w in windows do
			if j > 1 then
				x += m.gap
			end
			local p = paint(w)
			table.insert(ops, { op = "rect", x = x, y = BAR_TOP, w = m.bar, h = BAR_HEIGHT, r = 1.5, fill = TRACK })
			if p.used ~= nil then
				local fill_colour = if old and p.colour then dim(p.colour) elseif old then GREY else p.colour
				local h = if p.spent then 0 else math.max(MIN_FILL, BAR_HEIGHT * p.used / 100)
				if fill_colour and h > 0 then
					table.insert(ops, { op = "rect", x = x, y = BAR_TOP + BAR_HEIGHT - h, w = m.bar, h = h, r = math.min(1.5, h / 2), fill = fill_colour })
				end
				if not old and p.spent then
					table.insert(ops, { op = "rect", x = x + 0.5, y = BAR_TOP + 0.5, w = m.bar - 1, h = BAR_HEIGHT - 1, r = 1.5, stroke = EXHAUSTED, width = 1 })
				end
				local pace = pace_at(w, now)
				-- The marker is the meter's pace, which follows the clock, not the
				-- reading: it stays on a stale bar, where only the fill is dimmed.
				if pace then
					local y = BAR_TOP + BAR_HEIGHT * (1 - clamp(pace, 0, 100) / 100)
					table.insert(ops, { op = "line", x1 = x + TICK_INSET, y1 = y, x2 = x + m.bar - TICK_INSET, y2 = y, stroke = INK, width = 1.2 })
				end
				table.insert(said, provider_label(b) .. " " .. window_label(w) .. " " .. percent(p.used)
					.. (if old then " (last known" .. (if timestamp(b.as_of) then ", " .. age_word(now - (timestamp(b.as_of) :: number)) .. " old" else "") .. (if stale_reason(b) then ": " .. stale_reason(b) else "") .. ")" else ""))
			else
				-- No reading: an empty outline, never a level.
				table.insert(ops, { op = "rect", x = x + 0.5, y = BAR_TOP + 0.5, w = m.bar - 1, h = BAR_HEIGHT - 1, r = 1.5, stroke = GREY, width = 1, dash = { 2, 2 } })
			end
			x += m.bar
		end
		if #windows == 0 then
			table.insert(ops, { op = "rect", x = x + 0.5, y = BAR_TOP + 0.5, w = m.bar - 1, h = BAR_HEIGHT - 1, r = 1.5, stroke = GREY, width = 1, dash = { 2, 2 } })
			x += m.bar
		end
		-- Its mark, grey when its reading is not current (since when, and
		-- why, are in the pop-up and the label).
		local mark_x = (from + x - LOGO) / 2
		last_mark = mark_x + LOGO
		for _, op in providers.ops(mark_of(b), LOGO, mark_x, LOGO_TOP, old) do
			table.insert(ops, op)
		end
	end
	local width = math.max(x + EDGE, last_mark)
	if #said == 0 then
		return meter_words("Usage ?", "Usage unavailable")
	end
	return meter_node(width, ops, "Usage: " .. table.concat(said, ", "))
end

-- Whether the trend has anything to show.
local function trend_available(): boolean
	if not trend then
		return false
	end
	local ok, yes = pcall(trend.available)
	return ok and yes == true
end

function M.meter(): any
	return cached("meter", tostring(screen_width()), draw_meter)
end

-- One window's burn chart into ops: the plot, the meter's pace line
-- (dashed) and the sampled usage, each stretch in the colour of the band
-- it was read in. The period runs from the last reset to the next.
local function chart_ops(ops: { any }, w: any, p: any, old: boolean, x: number, y: number, width: number)
	table.insert(ops, { op = "rect", x = x, y = y, w = width, h = CHART_HEIGHT, r = 3, fill = PLOT, stroke = PLOT_EDGE, width = 1 })
	if p.used == nil then
		table.insert(ops, text_op("No reading", x, y, width, CHART_HEIGHT, 11, MUTED, "center"))
		return
	end
	table.insert(ops, { op = "line", x1 = x, y1 = y + CHART_HEIGHT / 2, x2 = x + width, y2 = y + CHART_HEIGHT / 2, stroke = PLOT_EDGE, width = 0.5 })
	local finish, limit = timestamp(w.resets_at), num(w.limit_seconds)
	if not finish or not limit or limit <= 0 then
		return
	end
	local start = finish - limit
	-- The line stays inside the plot's edge.
	local inset = 1.5
	local function px(at: number): number
		return x + inset + (width - 2 * inset) * clamp((at - start) / limit, 0, 1)
	end
	local function py(used: number): number
		return y + CHART_HEIGHT - inset - (CHART_HEIGHT - 2 * inset) * clamp(used, 0, 100) / 100
	end
	if type(w.pace_line) == "table" and #w.pace_line >= 2 then
		local d: { any } = {}
		for _, point in w.pace_line do
			local at, used = timestamp(point[1]), num(point[2])
			if at and used then
				table.insert(d, if #d == 0 then "M" else "L")
				table.insert(d, px(at))
				table.insert(d, py(used))
			end
		end
		if #d >= 6 then
			table.insert(ops, { op = "path", d = d, stroke = PACE_LINE, width = 1, dash = { 3, 2 } })
		end
	end
	if type(w.history) ~= "table" then
		return
	end
	local colour = if old then dim(p.colour or BAND_COLOUR.ok) else (p.colour or BAND_COLOUR.ok)
	local d: { any }? = nil
	local last_x: number?, last_y: number?, last_colour: string? = nil, nil, nil
	for _, sample in w.history do
		local at, used = timestamp(sample[1]), num(sample[2])
		if at and used then
			local sx, sy = px(at), py(used)
			-- A sample without a band keeps the one before it.
			local band_colour = if type(sample[3]) == "string" then (if sample[3] == "exhausted" then BAND_COLOUR.hot else BAND_COLOUR[sample[3]]) else nil
			local c: string = if old then colour else (band_colour or last_colour or colour)
			if d == nil or c ~= last_colour then
				d = if last_x and last_y then { "M", last_x, last_y, "L", sx, sy } else { "M", sx, sy }
				table.insert(ops, { op = "path", d = d, stroke = c, width = 1.8, join = "round", cap = "butt" })
			else
				table.insert(d :: { any }, "L")
				table.insert(d :: { any }, sx)
				table.insert(d :: { any }, sy)
			end
			last_x, last_y, last_colour = sx, sy, c
		end
	end
	-- Where the usage stands now.
	if last_x and last_y and last_colour then
		table.insert(ops, { op = "circle", x = last_x, y = last_y, r = 2.7, fill = last_colour })
	end
end

-- The pop-up's scroll, to intoview.luau; its top.
local SCROLL = "usage"
local TOP = "usage.top"
local CHARTS = "usage.charts."

-- A provider as a link names it (`usage/limits/claude`): its name on the
-- screen, in lower case with hyphens.
local function provider_key(b: any): string
	local key = string.gsub(string.gsub(string.lower(provider_label(b)), "[^%w]+", "-"), "^%-+", "")
	return (string.gsub(key, "%-+$", ""))
end

-- The limits' charts: a drawing for each provider, so that one a link named
-- can be scrolled to (and tinted for a moment: highlight.luau).
local function draw_charts(width: number): { any }
	local drawings: { any } = {}
	local list = backends()
	local now = clock.wall()
	local columns = if width >= TWO_COLUMNS_FROM then 2 else 1
	local cell_w = (width - COLUMN_GAP * (columns - 1)) / columns
	local cell_h = CELL_LINE + CELL_NOTE + CHART_HEIGHT + CELL_GAP
	for _, b in list do
		local summary: { string } = {}
		local ops: { any } = {}
		local y = 0
		local id = CHARTS .. provider_key(b)
		local old = stale(b, now)
		local seen = timestamp(b.as_of)
		local label = provider_label(b)
		-- The mark the bar draws for it, then its name, whole.
		for _, op in providers.ops(mark_of(b), NAME_LOGO, 0, y + (PROVIDER_ROW - NAME_LOGO) / 2, old) do
			table.insert(ops, op)
		end
		local name_x = NAME_LOGO + NAME_GAP
		-- Semibold runs wider than the measured regular.
		local name_w = math.min(width - name_x, math.ceil(text_width(label, NAME_SIZE) * 1.1))
		table.insert(ops, text_op(label, name_x, y, name_w, PROVIDER_ROW, NAME_SIZE, INK, "left", "semibold"))
		local notes: { string } = {}
		if old then
			table.insert(notes, if seen then "no reading since " .. since(seen, now) else "no reading")
		elseif seen then
			table.insert(notes, "observed " .. ago(now - seen))
		end
		if type(b.reason) == "string" and b.reason ~= "" then
			table.insert(notes, b.reason)
		end
		-- Beside the name where they fit, else on lines of their own.
		local note = table.concat(notes, " · ")
		local note_x = name_x + name_w + NAME_GAP
		if text_width(note, NOTE_SIZE) <= width - note_x then
			table.insert(ops, text_op(note, note_x, y, width - note_x, PROVIDER_ROW, NOTE_SIZE, MUTED, "right"))
			y += PROVIDER_ROW
		else
			y += PROVIDER_ROW
			for _, line in wrap_lines(note, width, NOTE_SIZE) do
				table.insert(ops, text_op(line, 0, y, width, CELL_NOTE, NOTE_SIZE, MUTED, "left"))
				y += CELL_NOTE
			end
		end
		-- Why it is not fresh, in full under its name, wrapped: never cut off.
		local why = if old then stale_reason(b) else nil
		if why then
			for _, line in wrap_lines(why, width, REASON_SIZE) do
				table.insert(ops, text_op(line, 0, y, width, REASON_LINE, REASON_SIZE, MUTED, "left"))
				y += REASON_LINE
			end
		end
		for i, w in b.windows do
			local column = (i - 1) % columns
			local x = column * (cell_w + COLUMN_GAP)
			local p = paint(w)
			local cell: { any } = {}
			local figure_colour = if old then MUTED elseif p.spent then EXHAUSTED else (p.colour or INK)
			table.insert(cell, text_op(window_label(w), x, y, cell_w * 0.6, CELL_LINE, 13, INK, "left", "medium"))
			table.insert(cell, text_op(percent(p.used), x + cell_w * 0.6, y, cell_w * 0.4, CELL_LINE, 15, figure_colour, "right", "bold"))
			local words: { string } = {}
			if BAND_WORDS[p.band] then
				table.insert(words, BAND_WORDS[p.band])
			end
			local pace = pace_at(w, now)
			local gap = gap_of(w, pace)
			if pace and cell_w >= SHORT_NOTE_BELOW then
				table.insert(words, "pace " .. percent(clamp(pace, 0, 100)))
				if gap then
					local points = math.floor(gap + 0.5)
					table.insert(words, "gap " .. (if points > 0 then "+" else "") .. tostring(points) .. " pts")
				end
			end
			table.insert(cell, text_op(table.concat(words, " · "), x, y + CELL_LINE, cell_w * 0.62, CELL_NOTE, 11, MUTED, "left"))
			table.insert(cell, text_op("resets " .. rollover(timestamp(w.resets_at), now), x + cell_w * 0.5, y + CELL_LINE, cell_w * 0.5, CELL_NOTE, 11, MUTED, "right"))
			table.insert(summary, label .. " " .. window_label(w) .. " " .. percent(p.used)
				.. (if old then " last known" else "") .. ", " .. table.concat(words, ", ")
				.. ", resets " .. rollover(timestamp(w.resets_at), now))
			chart_ops(cell, w, p, old, x, y + CELL_LINE + CELL_NOTE, cell_w)
			for _, op in cell do
				table.insert(ops, op)
			end
			if column == columns - 1 or i == #b.windows then
				y += cell_h
			end
		end
		if #b.windows == 0 then
			y += CELL_GAP
		end
		-- A provider a link named: its name's row, and the rest down to the
		-- gap before the next.
		highlight.drawing(ops, SCROLL, id, width, PROVIDER_ROW, y - CELL_GAP)
		table.insert(drawings, { type = "drawing", id = id,
			label = "Usage limits: " .. (if #summary > 0 then table.concat(summary, "; ") else label),
			width = width, height = math.max(1, y), ops = ops })
	end
	return drawings
end

-- The line under the pop-up's title: nothing while the readings are
-- current, and otherwise why they are not.
local function standing(): (string, string)
	local list = backends()
	local known = if #list > 0 then "Last known · " else ""
	if U.snap == nil then
		return "Usage readings unavailable.", "secondary"
	elseif U.snap.problem ~= "" then
		return known .. U.snap.problem, "red"
	elseif U.snap.pending then
		return known .. "Waiting for the usage feed…", "secondary"
	elseif #list == 0 then
		return "No providers reported usage.", "secondary"
	end
	return "", "secondary"
end

-- The tab selected: the one chosen, else the limits' charts, or the trend
-- where there are no limits to chart. A trend that is gone leaves the
-- limits, whatever was chosen.
local function selected_tab(): string
	if not trend_available() then
		return TAB_LIMITS
	end
	if U.tab == TAB_LIMITS or U.tab == TAB_TREND then
		return U.tab
	end
	return if U.snap ~= nil and #backends() > 0 then TAB_LIMITS else TAB_TREND
end

-- The tab buttons, side by side with a clear gap (decide.luau), the
-- selected one standing out. They are the pop-up's own row, so the rows
-- below have this much less height.
local function tab_row(selected: string): any
	local buttons: { any } = {}
	for _, t in TABS do
		table.insert(buttons, {
			type = "button",
			id = "usage.tab." .. t,
			title = TAB_TITLES[t],
			style = if t == selected then "prominent" else "bordered",
		})
	end
	return decide.row(buttons, { id = "usageTabs" })
end

-- The height the pop-up's scrolling rows have on screen, in points: the
-- screen's safe height, less the keyboard, the navigation bar, the scrim's
-- margins and the card's padding and header. nil when the host does not
-- say how big the screen is.
local function rows_height(): number?
	local sc = if host.screen then host.screen() else nil
	local h = sc and tonumber(sc.height)
	if not h then
		return nil
	end
	local safe = if type(sc.safe) == "table" then sc.safe else (if type(sc.insets) == "table" then sc.insets else {})
	local keyboard = if type(sc.keyboard) == "table" and sc.keyboard.visible then tonumber(sc.keyboard.height) or 0 else 0
	local bottom = math.max(tonumber(safe.bottom) or 0, keyboard)
	return h - (tonumber(safe.top) or 0) - bottom - NAV_BAR_HEIGHT - 2 * SCRIM_MARGIN
		- CARD_TOP_PADDING - CARD_PADDING - METER_HEIGHT - PANEL_SPACING
		- decide.MIN_HEIGHT - PANEL_SPACING
end

-- The pop-up over the chat while it is open: the charts on a card, and
-- around it a scrim a tap on which closes it. sheet_width is the chat
-- sheet's own width in points (0 when the host does not say).
function M.overlay(sheet_width: number): any?
	if not U.open then
		return nil
	end
	local inner = if sheet_width > 0 then sheet_width - 2 * SCRIM_MARGIN - 2 * CARD_PADDING else FALLBACK_WIDTH
	inner = math.max(240, math.floor(inner))
	local tab = selected_tab()
	-- The standing line is about the limits' readings: it is on their tab.
	local words, colour = "", "secondary"
	if tab == TAB_LIMITS then
		words, colour = standing()
	end
	local rows: { any } = {}
	if tab == TAB_TREND then
		-- The trend fills the card's height under the tabs.
		local ok, made = pcall(trend.view, inner, rows_height())
		if ok then
			table.insert(rows, made)
		elseif host.log then
			host.log("usage trend: " .. tostring(made))
		end
	elseif U.snap ~= nil and #backends() > 0 then
		-- (The tint of a provider a link named is drawn in: it is part of the key.)
		for _, drawing in cached("charts", tostring(inner) .. "|" .. (highlight.current(SCROLL) or ""), function(): any
			return draw_charts(inner)
		end) do
			table.insert(rows, drawing)
		end
	end
	local spend = if tab == TAB_LIMITS and voicebudget then voicebudget.line() else nil
	if spend then
		table.insert(rows, { type = "text", id = "usageVoice", text = spend, font = "caption", color = "secondary",
			lines = 3, max_width = "infinity", align = "leading" })
	end
	-- The rows are the scroll's own, so that one can be scrolled to (M.show).
	local reveal, token = intoview.reveal(SCROLL)
	if reveal == TOP then
		reveal = if rows[1] then rows[1].id else nil
	end
	return overlay.scrimmed("usage.dismiss", "Close usage", SCRIM, SCRIM_MARGIN, {
		type = "vstack",
		id = "usagePanel",
		spacing = PANEL_SPACING,
		align = "leading",
		background = theme.chrome.surface,
		border = theme.panel_edge(S.appearance),
		corner = 16,
		shadow = 14,
		padding = { CARD_TOP_PADDING, CARD_PADDING, 0, CARD_PADDING },
		max_width = "infinity",
		max_height = "infinity",
		children = {
			{
				type = "hstack",
				spacing = 10,
				max_width = "infinity",
				children = {
					{ type = "text", text = "Usage", font = "headline", color = INK },
					{ type = "text", id = "usageStanding", text = words, font = "caption", color = colour, lines = 2, max_width = "infinity", align = "leading" },
					{ type = "button", id = "usage.close", icon = "close", label = "Close usage", min_width = METER_HEIGHT, min_height = METER_HEIGHT },
				},
			},
			tab_row(tab),
			{
				type = "scroll",
				id = "usageCharts",
				max_width = "infinity",
				max_height = "infinity",
				spacing = 0,
				padding = { 0, 0, CARD_PADDING, 0 },
				reveal = reveal,
				reveal_token = token,
				children = rows,
			},
		},
	})
end

-- A widget fired; true when it was one of this module's.
function M.action(id: string): boolean
	if id == "usagePanel" then -- a tap on the card itself
		return true
	end
	if id == "usage.open" then
		overlay.chose("usage.charts")
		U.open = not U.open
	elseif id == "usage.close" or id == "usage.dismiss" then
		overlay.chose("usage.charts")
		U.open = false
	elseif id == "usage.tab." .. TAB_LIMITS or id == "usage.tab." .. TAB_TREND then
		U.tab = string.sub(id, #"usage.tab." + 1)
	elseif trend and string.sub(id, 1, 11) == "usagetrend." then
		local ok, mine = pcall(trend.action, id)
		return ok and mine == true
	else
		return false
	end
	redraw()
	return true
end

-- The providers the limits show, as a link names them: {key, title}.
function M.providers(): { any }
	local out: { any } = {}
	for _, b in backends() do
		table.insert(out, { key = provider_key(b), title = provider_label(b) })
	end
	return out
end

-- A link named the charts (targets.luau): they come up on that tab, and the
-- trend on that measure, whatever was up, from the top; or the limits at
-- one provider (a key of M.providers), which is scrolled to and its name
-- tinted for a moment. False when there is no such tab, measure or
-- provider here now.
function M.show(tab: string?, measure: string?, provider: string?): boolean
	if tab ~= nil and tab ~= TAB_LIMITS and tab ~= TAB_TREND then
		return false
	end
	local row = TOP
	if provider ~= nil then
		row = ""
		for _, p in M.providers() do
			if p.key == provider then row = CHARTS .. p.key end
		end
		if tab ~= TAB_LIMITS or measure ~= nil or row == "" then
			return false
		end
	end
	if (tab == TAB_TREND or measure ~= nil) and not trend_available() then
		return false
	end
	if measure ~= nil then
		local ok, mine = pcall(trend.action, "usagetrend.measure." .. measure)
		if not (ok and mine == true) then
			return false
		end
	end
	if tab then
		U.tab = tab
	end
	U.open = true
	overlay.chose("usage.charts")
	intoview.ask(SCROLL, row, provider == nil)
	redraw()
	return true
end

-- A measure of the trend as its button says it ("Tokens"), for a link's words.
function M.measure_title(measure: string): string
	local ok, title = pcall(function(): any return trend.measure_title(measure) end)
	return if ok and type(title) == "string" then title else measure
end

-- What a picture of one of the pop-up's charts holds besides it (imagemenu.luau).
function M.figure(id: string): (string?, { any }?)
	if trend then
		return trend.figure(id)
	end
	return nil, nil
end

-- Whether the trend can be shown (for a link's words).
function M.has_trend(): boolean
	return trend_available()
end

-- The charts lie over the whole chat: back closes them before anything
-- under them (overlay.luau).
overlay.layer({
	id = "usage.charts",
	surface = "chat",
	rank = overlay.MODAL,
	open = function(): boolean
		return U.open == true and S.chat ~= nil
	end,
	close = function()
		M.action("usage.close")
	end,
	view = {
		read = function(): string
			if not U.open then return "" end
			local tab = U.tab or selected_tab()
			return if tab == TAB_TREND and trend then tab .. ":" .. trend.measure() else tab
		end,
		restore = function(state: string): boolean
			if not S.chat then return false end
			local tab, measure = string.match(state, "^([^:]+):(%a+)$")
			tab = tab or state
			if tab ~= TAB_LIMITS and tab ~= TAB_TREND then return true end
			U.chat, U.open, U.tab = S.chat, true, tab
			if measure and trend then trend.action("usagetrend.measure." .. measure) end
			return true
		end,
	},
})

return M
