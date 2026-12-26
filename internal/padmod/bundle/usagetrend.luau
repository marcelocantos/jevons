--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- The year-long usage trend (🎯T1469): one line per AI provider over the
-- last year, in API-equivalent dollars, tokens or code volume (the owner's
-- commits, GitHub's contribution measure), drawn the way Loadmon draws its
-- history (Loadmon's TimeScale and HistoryGraph):
--
--   * The x-axis is log(time since now). The right edge is now, one day
--     is the finest unit, and the left edge is a year ago. A per-day
--     figure is never drawn on a finer grain than a day.
--   * Each column is the age-weighted mean over the span of time it covers:
--     the work done in that span over the span's length, as a rate per day.
--     No column is narrower than a day.
--   * Each point is then the time-weighted mean over a window that grows
--     with age, a fixed width in log(age): standard deviation 0.175, half
--     the previous 0.35, about ±19% of the age. A few days' change shows;
--     a single day does not set the line. A provider at work in a span
--     reads above zero there; zero only where it had nothing in the whole
--     window, drawn as one drop to the floor and a gap.
--   * The data reaches only as far as the service says it has counted
--     (usage_trend_source.updated_at). The time since then is unknown, not
--     idle: it is in no rate and no mean, and a line ends where the counts
--     do. Work that did stop, inside counted time, still falls.
--
-- The service counts (usagetrend.go): it masters usage_trend, one row per
-- provider and interval, hourly for the last fortnight and daily before,
-- and usage_trend_source. This module only reads its replica and draws.
-- Which measure is shown is local view state, held in memory: an app
-- restart shows dollars again (docs/sqlpipe-model.md, "Two kinds of state").

local clock = require("clock")
local providers = require("providers")
local theme = require("theme")
local decide = require("decide")
local json = require("json")

local M = {}

-- The axis (Loadmon's TimeScale, with this chart's ends). One day is the
-- finest unit: the right edge, the narrowest column and the finest tick.
local DAY = 86400
local RECENT = DAY
local DISTANT = 365 * DAY
local LOG_SPAN = math.log(DISTANT / RECENT)
-- One column per this many points.
local COLUMN_POINTS = 3
-- The smoothing window's standard deviation, in ln(age): ±1 of it spans
-- 0.84 to 1.19 times a point's age. It was 0.35 (0.70 to 1.42). Half of
-- that lets a few days' change show. On a log axis that is the same number
-- of columns everywhere, while in time it widens with age.
local SMOOTHING = 0.175
-- The y-axis is logarithmic, this many decades deep below the top, so each
-- provider's trend reads at its own scale.
local DECADES = 4

-- The chart fills the height it is given, and is never shorter than this.
local CHART_MIN_HEIGHT = 220
-- The trend's own rows above the chart (title, measures) and the gaps
-- between its rows, for fitting the chart to the height it is given.
local TITLE_HEIGHT = 24
local BUTTON_HEIGHT = 44
local STANDING_HEIGHT = 18
local ROW_SPACING = 8
local LEFT_GUTTER = 38
local BOTTOM_GUTTER = 18
local TOP_PAD = 6
local LEGEND_ROW = 20
local LEGEND_MARK = 12
local LEGEND_GAP = 14
-- The replica is read again no more often than this.
local READ_EVERY = 5

local INK = theme.chrome.ink
local MUTED = theme.chrome.muted
local GRID = "#26364B1F"
local PLOT = "#FFFFFF"
local PLOT_EDGE = "#26364B33"

-- One colour per provider, in the order they are drawn and listed.
local ORDER = { "claude", "codex", "grok", "cursor", "antigravity", "other" }
local COLOUR: { [string]: string } = {
	claude = "#D97757",
	codex = "#10A37F",
	grok = "#111827",
	cursor = "#7C3AED",
	antigravity = "#2563EB",
	other = "#9AA4B2",
}
local NAME: { [string]: string } = {
	claude = "Claude",
	codex = "Codex",
	grok = "Grok",
	cursor = "Cursor",
	antigravity = "Antigravity",
	other = "No co-author",
}

local MEASURES = { "dollars", "tokens", "code" }
local MEASURE_TITLE: { [string]: string } = { dollars = "Dollars", tokens = "Tokens", code = "Code" }
local MEASURE_UNIT: { [string]: string } = {
	dollars = "API-equivalent dollars a day",
	tokens = "tokens a day",
	code = "commits a day",
}

-- Local view state, and what was last read from the replica.
local T: any = {
	measure = "dollars",
	stamp = nil,
	read_at = nil,
	source = nil,
	series = nil,
	rev = 0,
}
local cache: any = {}

local function num(v: any): number?
	if type(v) == "number" and v == v and v ~= math.huge and v ~= -math.huge then
		return v
	end
	return nil
end

-- Wall-clock time, in Unix seconds: the buckets are stamped by it.
-- clock.uptime() is this device's monotonic clock, used only to pace
-- reading the replica.
local clock_override: number? = nil
local function now(): number
	return clock_override or clock.wall()
end

-- 0 at the year-old edge, 1 at the last day. An age under a day sits on
-- that edge: nothing finer than a day is a place on the axis.
local function fraction(age: number): number
	local a = math.min(math.max(age, RECENT), DISTANT)
	return 1 - math.log(a / RECENT) / LOG_SPAN
end

local function age_of(f: number): number
	return RECENT * math.exp((1 - math.min(math.max(f, 0), 1)) * LOG_SPAN)
end

-- Reads the replica when its source row has moved on. Safe to call on
-- every build: it asks the replica at most every READ_EVERY seconds.
local function read()
	local t = clock.uptime()
	if T.read_at ~= nil and t - T.read_at < READ_EVERY then
		return
	end
	T.read_at = t
	local ok, rows = pcall(host.chat_query, "SELECT ready, version, updated_at, hourly_from, missing, problem FROM usage_trend_source WHERE pk = 1", {})
	if not ok or type(rows) ~= "table" or rows[1] == nil then
		-- A service from before the trend, or one still counting.
		if T.source ~= nil then
			T.source, T.series, T.stamp = nil, nil, nil
			T.rev += 1
		end
		return
	end
	local s = rows[1]
	local stamp = tostring(s.version) .. "|" .. tostring(s.hourly_from) .. "|" .. tostring(s.updated_at) .. "|" .. tostring(s.ready) .. "|" .. tostring(s.problem)
	if stamp == T.stamp then
		return
	end
	local missing: { [string]: { [string]: boolean } } = {}
	local okj, decoded = pcall(json.decode, tostring(s.missing or "{}"))
	if okj and type(decoded) == "table" then
		for measure, list in decoded do
			if type(list) == "table" then
				missing[measure] = {}
				for _, p in list do
					missing[measure][tostring(p)] = true
				end
			end
		end
	end
	local okr, buckets = pcall(host.chat_query, "SELECT provider, start, seconds, dollars, tokens, code FROM usage_trend ORDER BY start", {})
	if not okr or type(buckets) ~= "table" then
		return
	end
	local series: { [string]: { any } } = {}
	local first: number? = nil
	for _, b in buckets do
		local start, seconds = num(b.start), num(b.seconds)
		if start and seconds and seconds > 0 and type(b.provider) == "string" then
			local list = series[b.provider]
			if list == nil then
				list = {}
				series[b.provider] = list
			end
			table.insert(list, { start = start, seconds = seconds, dollars = num(b.dollars) or 0, tokens = num(b.tokens) or 0, code = num(b.code) or 0 })
			first = if first == nil then start else math.min(first, start)
		end
	end
	T.stamp = stamp
	T.source = {
		ready = num(s.ready) == 1,
		-- How far the counts reach; unknown (a service that has not said)
		-- reads as up to date.
		through = if (num(s.updated_at) or 0) > 0 then num(s.updated_at) else nil,
		missing = missing,
		problem = if type(s.problem) == "string" then s.problem else "",
		first = first,
	}
	T.series = series
	T.rev += 1
end

-- Whether this service gives a trend: once it has said anything, even
-- that it is still counting, the trend has its place, saying so.
function M.available(): boolean
	read()
	return T.source ~= nil
end

-- Columns of one provider's measure, old to new: each the mean rate per
-- day over the counted time the column covers, or nil where it covers none:
-- before the data begins, or after `through`, the time the counts reach.
-- Also each column's counted seconds, its weight in the smoothing.
local function columns(list: { any }, measure: string, n: number, t: number, first: number?, through: number?): ({ number? }, { number })
	local reached = math.min(t, through or t)
	local sums: { number } = table.create(n, 0)
	for _, b in list do
		local v = b[measure]
		if v > 0 then
			local b_end = math.min(b.start + b.seconds, reached)
			local length = b_end - b.start
			if length > 0 then
				-- The columns this bucket overlaps: from where its start falls
				-- to where its end does.
				local i0 = math.min(n - 1, math.max(0, math.floor(fraction(t - b.start) * n)))
				local i1 = if b_end >= t then n - 1 else math.min(n - 1, math.floor(fraction(t - b_end) * n))
				for i = i0, i1 do
					local c_start = t - age_of(i / n)
					local c_end = if i == n - 1 then t else t - age_of((i + 1) / n)
					local overlap = math.min(c_end, b_end) - math.max(c_start, b.start)
					if overlap > 0 then
						sums[i + 1] += v * overlap / length
					end
				end
			end
		end
	end
	local out: { number? } = table.create(n)
	local spans: { number } = table.create(n, 0)
	for i = 0, n - 1 do
		local c_start = t - age_of(i / n)
		local c_end = if i == n - 1 then t else t - age_of((i + 1) / n)
		local from = if first ~= nil then math.max(c_start, first) else c_start
		local to = math.min(c_end, reached)
		if to > from then
			spans[i + 1] = math.max(1, to - from)
			out[i + 1] = sums[i + 1] / spans[i + 1] * DAY
		else
			out[i + 1] = nil
		end
	end
	return out, spans
end

-- The trend at each column: the time-weighted mean of the columns around
-- it, Gaussian in log(age) with standard deviation width_ln. Each column
-- counts for its value times its span of counted time, so the mean is the
-- work in the window over the window's time, and a long quiet night lowers
-- a day but never empties it. A column outside the data stays nil and
-- counts for nothing: the edges are unknown, not zero.
local function smoothed(samples: { number? }, n: number, width_ln: number, spans: { number }?): { number? }
	local sigma = width_ln / (LOG_SPAN / n)
	if sigma < 0.5 then
		return samples
	end
	local reach = math.ceil(3 * sigma)
	local weights: { number } = table.create(reach + 1)
	for offset = 0, reach do
		local d = offset / sigma
		weights[offset + 1] = math.exp(-0.5 * d * d)
	end
	local durations: { number } = table.create(n)
	for i = 0, n - 1 do
		local c_end = if i == n - 1 then 0 else age_of((i + 1) / n)
		durations[i + 1] = if spans then spans[i + 1] else math.max(1, age_of(i / n) - c_end)
	end
	local out: { number? } = table.create(n)
	for i = 1, n do
		if samples[i] ~= nil then
			local area, time = 0, 0
			for j = math.max(1, i - reach), math.min(n, i + reach) do
				local v = samples[j]
				if v ~= nil then
					local w = weights[math.abs(j - i) + 1] * durations[j]
					area += v * w
					time += w
				end
			end
			out[i] = if time > 0 then area / time else 0
		end
	end
	return out
end

-- A figure on the y-axis: "$1k", "10M", "100".
local function figure(v: number, measure: string): string
	local prefix = if measure == "dollars" then "$" else ""
	local units = { { 1e12, "T" }, { 1e9, "B" }, { 1e6, "M" }, { 1e3, "k" } }
	for _, u in units do
		if v >= u[1] then
			local x = v / u[1]
			return prefix .. (if x >= 10 or x == math.floor(x) then string.format("%d", math.floor(x + 0.5)) else string.format("%.1f", x)) .. u[2]
		end
	end
	if v >= 1 then
		return prefix .. string.format("%d", math.floor(v + 0.5))
	end
	return prefix .. string.format("%g", v)
end

local function text_op(text: string, x: number, y: number, w: number, h: number, size: number, color: string, align: string?): any
	return { op = "text", text = text, x = x, y = y, w = w, h = h, size = size, font = theme.text_font, color = color, align = align or "left", valign = "center" }
end

local TICKS = {
	{ age = DISTANT, label = "1y" },
	{ age = 90 * DAY, label = "90d" },
	{ age = 30 * DAY, label = "30d" },
	{ age = 7 * DAY, label = "7d" },
	{ age = DAY, label = "1d" },
}

-- The providers drawn for a measure: those with any of it, in ORDER, then
-- any the service names that ORDER does not.
local function shown(measure: string): { string }
	local out: { string } = {}
	local seen: { [string]: boolean } = {}
	local function has(p: string): boolean
		local list = T.series and T.series[p]
		if not list then
			return false
		end
		for _, b in list do
			if b[measure] > 0 then
				return true
			end
		end
		return false
	end
	for _, p in ORDER do
		seen[p] = true
		if has(p) then
			table.insert(out, p)
		end
	end
	if T.series then
		local rest: { string } = {}
		for p in T.series do
			if not seen[p] and has(p) then
				table.insert(rest, p)
			end
		end
		table.sort(rest)
		for _, p in rest do
			table.insert(out, p)
		end
	end
	return out
end

local function draw_chart(width: number, height: number, measure: string): any
	local t = now()
	local ops: { any } = {}
	local plot_x, plot_y = LEFT_GUTTER, TOP_PAD
	local plot_w, plot_h = math.max(40, width - LEFT_GUTTER - 4), height - TOP_PAD - BOTTOM_GUTTER
	table.insert(ops, { op = "rect", x = plot_x, y = plot_y, w = plot_w, h = plot_h, r = 3, fill = PLOT, stroke = PLOT_EDGE, width = 1 })
	local n = math.max(20, math.floor(plot_w / COLUMN_POINTS))
	local first = T.source and T.source.first
	local through = T.source and T.source.through
	local curves: { [string]: { number? } } = {}
	local top = 0
	local list = shown(measure)
	for _, p in list do
		local samples, spans = columns(T.series[p], measure, n, t, first, through)
		local curve = smoothed(samples, n, SMOOTHING, spans)
		curves[p] = curve
		for i = 1, n do
			local v = curve[i]
			if v and v > top then
				top = v
			end
		end
	end
	-- The y-axis: decades from the top one down.
	local hi = if top > 0 then 10 ^ math.ceil(math.log10(top)) else 1
	local lo = hi / 10 ^ DECADES
	local function py(v: number): number
		local f = if v <= lo then 0 else (math.log10(v) - math.log10(lo)) / DECADES
		return plot_y + plot_h - plot_h * math.min(1, math.max(0, f))
	end
	for k = 0, DECADES do
		local v = lo * 10 ^ k
		local y = py(v)
		table.insert(ops, { op = "line", x1 = plot_x, y1 = y, x2 = plot_x + plot_w, y2 = y, stroke = GRID, width = 1 })
		-- With nothing drawn, figures on the axis would only be noise.
		if #list > 0 then
			table.insert(ops, text_op(figure(v, measure), 0, y - 7, LEFT_GUTTER - 4, 14, 9, MUTED, "right"))
		end
	end
	-- The x-axis: Loadmon's log age, labelled at the round ages.
	for _, tick in TICKS do
		local x = plot_x + plot_w * fraction(tick.age)
		table.insert(ops, { op = "line", x1 = x, y1 = plot_y, x2 = x, y2 = plot_y + plot_h, stroke = GRID, width = 1 })
		local w = 30
		local lx = math.min(math.max(x - w / 2, plot_x - 4), plot_x + plot_w - w + 4)
		table.insert(ops, text_op(tick.label, lx, plot_y + plot_h + 2, w, BOTTOM_GUTTER - 2, 9, MUTED, "center"))
	end
	-- One line per provider, the first listed drawn last, on top. Where a
	-- provider falls below the floor (none at all in the window, or too
	-- little to show), its line drops to the floor once and stops, and
	-- rises from the floor where the work starts again: a gap, not a line
	-- along the bottom.
	local floor_y = plot_y + plot_h
	for k = #list, 1, -1 do
		local p = list[k]
		local curve = curves[p]
		local d: { any } = {}
		local function flush()
			if #d >= 6 then
				table.insert(ops, { op = "path", d = d, stroke = COLOUR[p] or MUTED, width = 1.6, join = "round", cap = "round" })
			end
			d = {}
		end
		local last_floor: number? = nil
		for i = 1, n do
			local v = curve[i]
			local x = plot_x + plot_w * (i - 0.5) / n
			if v == nil then
				flush()
				last_floor = nil
			elseif v <= lo then
				if #d > 0 then
					table.insert(d, "L")
					table.insert(d, x)
					table.insert(d, floor_y)
					flush()
				end
				last_floor = x
			else
				if #d == 0 and last_floor ~= nil then
					table.insert(d, "M")
					table.insert(d, last_floor)
					table.insert(d, floor_y)
				end
				table.insert(d, if #d == 0 then "M" else "L")
				table.insert(d, x)
				table.insert(d, py(v))
				last_floor = nil
			end
		end
		flush()
	end
	if #list == 0 then
		table.insert(ops, text_op("No data yet", plot_x, plot_y, plot_w, plot_h, 12, MUTED, "center"))
	end
	return { type = "drawing", id = "usagetrend.chart", width = width, height = height, ops = ops, label = "Usage trend: " .. MEASURE_UNIT[measure] .. ", last year" }
end

-- The legend: each provider's mark, colour and name; a provider that has
-- no data for this measure keeps its place, dashed, saying so. Entries wrap
-- onto further rows: none is cut off.
local function draw_legend(width: number, measure: string): any
	local ops: { any } = {}
	local entries: { any } = {}
	for _, p in shown(measure) do
		table.insert(entries, { p = p, missing = false })
	end
	local gone = T.source and T.source.missing[measure]
	if gone then
		for _, p in ORDER do
			if gone[p] then
				table.insert(entries, { p = p, missing = true })
			end
		end
	end
	local x, y = 0, 0
	for _, e in entries do
		local words = (NAME[e.p] or e.p) .. (if e.missing then " · no data" else "")
		local text_w = (utf8.len(words) or #words) * 12 * 0.56
		if host.measure_text then
			local m = host.measure_text(words, { size = 12, font = theme.text_font })
			if type(m) == "table" and type(m.width) == "number" then
				text_w = m.width
			end
		end
		local w = 18 + LEGEND_MARK + 6 + text_w
		if x > 0 and x + w > width then
			x, y = 0, y + LEGEND_ROW
		end
		local mid = y + LEGEND_ROW / 2
		local colour = COLOUR[e.p] or MUTED
		if e.missing then
			table.insert(ops, { op = "line", x1 = x, y1 = mid, x2 = x + 14, y2 = mid, stroke = MUTED, width = 1.6, dash = { 2, 2 } })
		else
			table.insert(ops, { op = "line", x1 = x, y1 = mid, x2 = x + 14, y2 = mid, stroke = colour, width = 2.4, cap = "round" })
		end
		if e.p ~= "other" then
			for _, op in providers.ops(e.p, LEGEND_MARK, x + 18, mid - LEGEND_MARK / 2, e.missing) do
				table.insert(ops, op)
			end
		end
		local tx = x + 18 + (if e.p ~= "other" then LEGEND_MARK + 6 else 0)
		table.insert(ops, text_op(words, tx, y, text_w + 4, LEGEND_ROW, 12, if e.missing then MUTED else INK, "left"))
		x = tx + text_w + LEGEND_GAP
	end
	return { type = "drawing", id = "usagetrend.legend", role = "decor", width = width, height = math.max(LEGEND_ROW, y + LEGEND_ROW), ops = ops }
end

-- What the owner needs to know about the data itself: still counting, or a
-- source that could not be read. Nothing when all is well.
local function standing(): (string?, string)
	local s = T.source
	if s == nil then
		return "Counting the last year…", "secondary"
	elseif s.problem ~= "" then
		return s.problem, "red"
	elseif not s.ready then
		return "Counting the last year…", "secondary"
	end
	return nil, "secondary"
end

local function cached(slot: string, key: string, build: () -> any): any
	-- The chart moves with the clock: drawn again each minute.
	local stamp = key .. "|" .. tostring(T.rev) .. "|" .. T.measure .. "|" .. tostring(math.floor(now() / 60))
	local have = cache[slot]
	if have and have.stamp == stamp then
		return have.value
	end
	local value = build()
	cache[slot] = { stamp = stamp, value = value }
	return value
end

-- The trend's section of the usage pop-up, width points wide; height, when
-- given, is the height it has to fill, and the chart grows to fill it.
function M.view(width: number, height: number?): any
	read()
	local children: { any } = {}
	local buttons: { any } = {}
	for _, m in MEASURES do
		table.insert(buttons, {
			type = "button",
			id = "usagetrend.measure." .. m,
			title = MEASURE_TITLE[m],
			style = if m == T.measure then "prominent" else "bordered",
			min_height = BUTTON_HEIGHT,
			min_width = 72,
		})
	end
	table.insert(children, {
		type = "hstack",
		spacing = 10,
		max_width = "infinity",
		children = {
			{ type = "text", text = "Last year", font = "headline", color = INK },
			{ type = "text", text = MEASURE_UNIT[T.measure], font = "caption", color = "secondary", max_width = "infinity", align = "leading" },
		},
	})
	-- The measures sit apart: each tap shows a different chart.
	table.insert(children, { type = "hstack", spacing = decide.GAP, children = buttons })
	local words, colour = standing()
	if words then
		table.insert(children, { type = "text", id = "usagetrendStanding", text = words, font = "caption", color = colour, align = "leading", max_width = "infinity" })
	end
	if T.series ~= nil then
		local measure = T.measure
		local legend = cached("legend", tostring(width), function(): any
			return draw_legend(width, measure)
		end)
		local chart_h = CHART_MIN_HEIGHT
		if height ~= nil and height > 0 then
			local above = TITLE_HEIGHT + BUTTON_HEIGHT + (if words then STANDING_HEIGHT + ROW_SPACING else 0)
			local gaps = 3 * ROW_SPACING
			chart_h = math.max(CHART_MIN_HEIGHT, math.floor(height - above - gaps - legend.height))
		end
		table.insert(children, cached("chart", tostring(width) .. "x" .. tostring(chart_h), function(): any
			return draw_chart(width, chart_h, measure)
		end))
		table.insert(children, legend)
	end
	return { type = "vstack", id = "usagetrend", spacing = ROW_SPACING, align = "leading", max_width = "infinity", children = children }
end

-- A picture of the trend (imagemenu.luau) holds what its lines are too.
function M.figure(id: string): (string?, { any }?)
	local drawn, legend = cache.chart, cache.legend
	if id ~= "usagetrend.chart" or not drawn or not legend then
		return nil, nil
	end
	return "Usage, last year: " .. MEASURE_UNIT[T.measure], { drawn.value, legend.value }
end

-- A measure was chosen; true when the id was one of this module's.
function M.action(id: string): boolean
	local m = string.match(id, "^usagetrend%.measure%.(%a+)$")
	if m and MEASURE_TITLE[m] then
		T.measure = m
		if host.invalidate then
			host.invalidate()
		end
		return true
	end
	return false
end

-- A measure as its button says it.
function M.measure_title(measure: string): string?
	return MEASURE_TITLE[measure]
end

function M.measure(): string
	return T.measure
end

-- For tests: a fixed wall clock, and the columns and smoothing as the
-- chart computes them.
function M._set_clock(t: number?)
	clock_override = t
end
M._columns = columns
M._smoothed = smoothed
M._fraction = fraction
M._recent = RECENT
M._smoothing = SMOOTHING

return M
