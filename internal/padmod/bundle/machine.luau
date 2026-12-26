--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- The Mac's live status in the chat's bar (loadmon 🎯T99): the bars of
-- Loadmon's menu-bar item, in its order and colours (CPU, GPU, memory, network,
-- disk I/O and storage, each wider and split: the internal drive on the left
-- and the external one on the right); a tap opens the last week of the machine's load, what is using
-- it, the open incidents and the free space with its horizon.
--
-- The facts are service-owned rows of the chat replica (machine.go). The pad
-- asks Loadmon nothing, and keeps nothing of its own but whether the panel is
-- open. A bar and the chart are display lists: no host draws either itself.
--
-- The chart is Loadmon's history graph with less detail: the x-axis is
-- log(age), from a week ago to a minute ago, the y-axis 0 to 100%. Its legend
-- is the Now list under it, made from the same series as the lines (series()),
-- so a name with a key has a line, or says that it has none.

local S = require("state")
local theme = require("theme")
local overlay = require("overlay")
local intoview = require("intoview")
local highlight = require("highlight")
local clock = require("clock")

local M = {}

-- The bar: sizes in points, matched to the usage meter beside it. The whole
-- of it is one touch target.
local METER_HEIGHT = 48
local BAR_TOP = 6
local BAR_HEIGHT = 28
local MIN_FILL = 3
local EDGE = 6
local CAPTION_TOP = 36
local CAPTION_HEIGHT = 11
local CAPTION_WIDTH = 30
local ROOMY = { bar = 6, gap = 3 }
local NARROW = { bar = 4, gap = 2 }
local NARROW_BELOW = 600

local SCRIM = "#0B1B3359"
local SCRIM_MARGIN = 20
local CARD_PADDING = 14
local TOP_SHOWN = 5

local INK = theme.chrome.ink
local MUTED = theme.chrome.muted
local TRACK = "#26364B1F"
local GREY = "#65758B8C"
local AMBER = "#D97706"
local RED = "#EF4444"
local STALE_ALPHA = "80"

-- The history chart: its size in points, and its axis. Loadmon's graph goes down to 5 s;
-- here a minute is the finest step held.
local CHART_HEIGHT = 190
local PLOT_TOP = 6
-- The panel's content width from which the legend is two columns: an unfolded
-- Fold or a tablet, not a folded one.
local TWO_COLUMNS_FROM = 520
local AXIS_HEIGHT = 14
local GUTTER = 24
local RECENT = 60
local DISTANT = 7 * 24 * 3600
local COLUMN_POINTS = 3
-- A newest interval older than this is shown as a gap before now.
local FRESH = 180
local FALLBACK_WIDTH = 320
local TICKS = {
	{ age = DISTANT, label = "7d" },
	{ age = 24 * 3600, label = "1d" },
	{ age = 6 * 3600, label = "6h" },
	{ age = 3600, label = "1h" },
	{ age = 600, label = "10m" },
	{ age = RECENT, label = "1m" },
}
local GRID = "#26364B1F"
local MEMORY_COLOUR = "#ED5C73"
-- Storage is Loadmon's graph pair: similar weight on the graph plate.
local STORAGE = {
	{ metric = "storage_internal", name = "Storage, internal", said = "internal", colour = "#408600", free = "disk_free_gib" },
	{ metric = "storage_external", name = "Storage, external", said = "external", colour = "#8C7800", free = "storage_external_free_gib" },
}
local STORAGE_WIDER = 1.3
-- A volume not mounted, against the track's 28 as 10, Loadmon's ratio. Its
-- white tracks are for a dark menu bar; on this light one they are dark.
local TRACK_ABSENT = "#26364B0B"

-- Loadmon's menu-bar meters (App.swift, Palette.meterChannels), in the
-- popover legend's order: compute, memory, network, disk I/O.
local BARS = {
	{ metric = "cpu", name = "CPU", colour = "#4D8CFF" },
	{ metric = "gpu", name = "GPU", colour = "#B06BFF" },
	{ metric = "mem", name = "Memory", colour = MEMORY_COLOUR },
	{ metric = "net", name = "Net", colour = "#3DB899" },
	{ metric = "disk_io", name = "Disk I/O", colour = "#E0A33B" },
}
-- The bars drawn plain; disk I/O and storage follow as split bars.
local PLAIN = { BARS[1], BARS[2], BARS[3], BARS[4] }
-- Disk I/O is split as storage is: internal left, external right. The colours
-- are Loadmon's two I/O lines (Palette.internalDiskIO, externalDiskIO). The
-- service publishes disk_io_external as -1 when no external disk is mounted,
-- and -2 when its Loadmon predates the split: then disk I/O is one bar.
local DISK_IO = {
	{ metric = "disk_io", name = "Disk I/O, internal", said = "internal", colour = "#E0A33B" },
	{ metric = "disk_io_external", name = "Disk I/O, external", said = "external", colour = "#994D21" },
}

-- What the chart draws and its legend names, in one list: metric is a column of
-- machine_sample and a metric of machine_metric. An external disk I/O line only
-- where Loadmon splits disk I/O.
local function series(split_io: boolean): { any }
	local out: { any } = {}
	for _, bar in BARS do
		if bar.metric == "disk_io" and split_io then
			for _, disk in DISK_IO do
				table.insert(out, disk)
			end
		else
			table.insert(out, bar)
		end
	end
	for _, drive in STORAGE do
		table.insert(out, drive)
	end
	return out
end

local U: any = { open = false, chat = nil }
local snap: any = nil

local function redraw()
	if host.invalidate then
		host.invalidate()
	end
end

local function query(sql: string, params: { any }): { any }?
	local ok, rows = pcall(host.chat_query, sql, params)
	return if ok and type(rows) == "table" then rows else nil
end

local function read()
	local status = query([[SELECT machine, revision, level, cpu_state, memory_state, disk_state, advice, problem, problem_since
		FROM machine_status ORDER BY revision DESC LIMIT 1]], {})
	local s = if status then status[1] else nil
	if s == nil then
		snap = nil
		return
	end
	if snap and snap.machine == s.machine and snap.revision == s.revision then
		return
	end
	local metrics = query("SELECT metric, value FROM machine_metric WHERE machine = ?", { s.machine })
	local workloads = query("SELECT workload, name, cpu_cores, written_bytes FROM machine_workload WHERE machine = ?", { s.machine })
	local incidents = query([[SELECT incident, severity, opened, name, finding FROM machine_incident
		WHERE machine = ? ORDER BY incident DESC]], { s.machine })
	if not metrics or not workloads or not incidents then
		return
	end
	local values: { [string]: number } = {}
	for _, m in metrics do
		values[m.metric] = m.value
	end
	s.metrics = values
	s.workloads = workloads
	s.incidents = incidents
	snap = s
end

-- The panel closes when the chat it lies over does.
function M.step()
	if U.chat ~= S.chat then
		U.chat = S.chat
		U.open = false
	end
	read()
end

-- Whether the pad is hearing from Jevons at all: without it the rows are
-- only what was last heard.
local function offline(): boolean
	local info = if host.chat_info then host.chat_info() else nil
	return info ~= nil and info.state ~= nil and info.state ~= "live"
end

-- Why the bars are not current, or nil.
local function stale(): string?
	if snap.problem ~= "" then
		return snap.problem
	elseif offline() then
		return "Not connected to Jevons."
	end
	return nil
end

-- The worst of what Loadmon says is wrong: nil, "warn" or "critical".
local function alarm(): string?
	local pressure = snap.metrics.mem_pressure or 1
	if snap.level == "critical" or snap.memory_state == "critical" or snap.disk_state == "critical" or pressure >= 4 then
		return "critical"
	end
	if snap.level == "busy" or snap.memory_state == "warn" or snap.disk_state == "low" or pressure >= 2 then
		return "warn"
	end
	return nil
end

local function percent(v: number?): string
	return if v then tostring(math.floor(v + 0.5)) .. "%" else "—"
end

local function screen_width(): number?
	local sc = if host.screen then host.screen() else nil
	return sc and tonumber(sc.width)
end

local function text_op(text: string, x: number, y: number, w: number, h: number, size: number, color: string): any
	return { op = "text", text = text, x = x, y = y, w = w, h = h, size = size, font = theme.text_font, color = color, align = "center", valign = "center" }
end

-- One half of the storage bar: rounded on its outer side only, as the other
-- bars are, and straight where the two meet.
local function half_op(side: number, x: number, y: number, w: number, h: number, colour: string): any
	local r = math.min(1.5, w, h / 2)
	-- The outer edge, the straight one, and which way the corners turn.
	local outer, inner, turn = x, x + w, r
	if side == 2 then
		outer, inner, turn = x + w, x, -r
	end
	return { op = "path", fill = colour, d = {
		"M", inner, y, "L", outer + turn, y, "Q", outer, y, outer, y + r,
		"L", outer, y + h - r, "Q", outer, y + h, outer + turn, y + h,
		"L", inner, y + h, "Z",
	} }
end

-- The widget in the bar; nil until the service has told of a Mac.
function M.meter(): any?
	if snap == nil then
		return nil
	end
	local m = if (screen_width() or NARROW_BELOW) < NARROW_BELOW then NARROW else ROOMY
	-- Four plain bars, then the two split bars: disk I/O, storage. A Loadmon
	-- that does not split disk I/O leaves it one plain bar.
	local wide = m.bar * STORAGE_WIDER
	local external_io = snap.metrics.disk_io_external
	local split_io = external_io ~= nil and external_io >= -1
	local bars = #PLAIN * (m.bar + m.gap) + (if split_io then wide else m.bar) + m.gap + wide
	local width = math.max(bars, CAPTION_WIDTH) + 2 * EDGE
	local x = (width - bars) / 2
	local from = x
	local old = stale() ~= nil
	local ops: { any } = {}
	local said: { string } = {}
	-- A fill's height, nil where there is nothing to show, and its colour.
	local function height_of(v: number?): number?
		return if v and v > 0 then math.max(MIN_FILL, BAR_HEIGHT * math.min(100, v) / 100) else nil
	end
	local function paint(colour: string): string
		return if old then colour .. STALE_ALPHA else colour
	end
	local function plain(bar: any)
		table.insert(ops, { op = "rect", x = x, y = BAR_TOP, w = m.bar, h = BAR_HEIGHT, r = 1.5, fill = TRACK })
		local v = snap.metrics[bar.metric]
		local h = height_of(v)
		if h then
			table.insert(ops, { op = "rect", x = x, y = BAR_TOP + BAR_HEIGHT - h, w = m.bar, h = h, r = 1.5, fill = paint(bar.colour) })
		end
		table.insert(said, bar.name .. " " .. percent(v))
		x += m.bar + m.gap
	end
	-- One bar in two halves, no line between them. A half with no reading (no
	-- external volume or disk mounted) is only a faint track. Returns what is
	-- said of it: "84% internal, none external".
	local function split(drives: { any }): string
		local half = wide / 2
		local told: { string } = {}
		for side, drive in drives do
			local v = snap.metrics[drive.metric]
			local at = x + (side - 1) * half
			local there = v ~= nil and v >= 0
			table.insert(ops, half_op(side, at, BAR_TOP, half, BAR_HEIGHT, if there then TRACK else TRACK_ABSENT))
			local h = height_of(v)
			if h then
				table.insert(ops, half_op(side, at, BAR_TOP + BAR_HEIGHT - h, half, h, paint(drive.colour)))
			end
			table.insert(told, (if there then percent(v) else "none") .. " " .. drive.said)
		end
		x += wide + m.gap
		return table.concat(told, ", ")
	end
	for _, bar in PLAIN do
		plain(bar)
	end
	if split_io then
		table.insert(said, "Disk I/O " .. split(DISK_IO))
	else
		plain(BARS[5])
	end
	table.insert(said, "Storage " .. split(STORAGE))
	-- As the menu bar does when its daemon is silent: a slash across the bars.
	if snap.problem ~= "" then
		table.insert(ops, { op = "line", x1 = from, y1 = BAR_TOP + BAR_HEIGHT, x2 = from + bars, y2 = BAR_TOP, stroke = INK, width = 1.5 })
	end
	local level = alarm()
	if level and not old then
		table.insert(ops, { op = "rect", x = width - 7, y = 0, w = 7, h = 7, r = 3.5, fill = if level == "critical" then RED else AMBER })
	end
	table.insert(ops, text_op("Mac", 0, CAPTION_TOP, width, CAPTION_HEIGHT, 10, MUTED))
	local label = "Mac: " .. table.concat(said, ", ")
	if old then
		label ..= " (last heard: " .. (stale() :: string) .. ")"
	elseif level then
		label ..= " (" .. (if level == "critical" then "critical" else "warning") .. ")"
	end
	-- (role: it is the way into the panel, whose chart is the one to keep.)
	return { type = "drawing", id = "machine.open", role = "decor", on_tap = true, label = label, width = width, height = METER_HEIGHT, ops = ops }
end

-- MARK: The history chart

-- The intervals held, old to new, each tier drawn only as far back as the
-- finer one before it does not reach. nil when the service holds no history
-- table (a service from before the chart).
local function samples(): { any }?
	-- A service from before storage was kept answers only the second query: the
	-- legend then says which series have no line.
	local rows = query([[SELECT start, seconds, cpu, gpu, net, disk_io, mem, disk_io_external, storage_internal, storage_external
		FROM machine_sample WHERE machine = ? ORDER BY seconds, start]], { snap.machine })
		or query([[SELECT start, seconds, cpu, gpu, net, disk_io, mem FROM machine_sample
			WHERE machine = ? ORDER BY seconds, start]], { snap.machine })
	if not rows then
		return nil
	end
	local out: { any } = {}
	local reach = math.huge
	local tier, tierReach = 0, math.huge
	for _, r in rows do
		if r.seconds ~= tier then
			tier, reach = r.seconds, tierReach
		end
		if r.start < reach then
			table.insert(out, r)
			tierReach = math.min(tierReach, r.start)
		end
	end
	table.sort(out, function(a: any, b: any): boolean
		return a.start + a.seconds / 2 < b.start + b.seconds / 2
	end)
	return out
end

-- The age the axis counts from: the newest interval's end while that is
-- recent, so the newest point sits at the right edge; the clock when it is
-- not, so that a silence shows as one.
local function axis_now(list: { any }): number
	local at = clock.wall()
	local newest = 0
	for _, s in list do
		newest = math.max(newest, s.start + s.seconds)
	end
	return if at - newest < FRESH then newest else at
end

-- 0 at a week ago, 1 at a minute ago.
local function fraction(age: number): number
	local a = math.min(math.max(age, RECENT), DISTANT)
	return 1 - math.log(a / RECENT) / math.log(DISTANT / RECENT)
end

-- The points of one line, one per column of the plot that holds anything, in
-- runs broken where an interval is missing (the Mac asleep, say, or a drive
-- away, -1).
local function runs(list: { any }, now: number, columns: number, metric: string): { { any } }
	local out: { { any } } = {}
	local run: { any } = {}
	local point: any = nil
	local last: any = nil
	for _, s in list do
		local v = s[metric]
		if type(v) ~= "number" or v < 0 then
			continue
		end
		local x = fraction(now - (s.start + s.seconds / 2))
		local column = math.min(columns - 1, math.floor(x * columns))
		if last and s.start - (last.start + last.seconds) > math.max(s.seconds, last.seconds) / 2 then
			table.insert(out, run)
			run, point = {}, nil
		end
		if not point or point.column ~= column then
			point = { column = column, weight = 0, x = 0, value = 0 }
			table.insert(run, point)
		end
		point.weight += s.seconds
		point.x += x * s.seconds
		point.value += v * s.seconds
		last = s
	end
	if #run > 0 then
		table.insert(out, run)
	end
	return out
end

-- A line's height at each point of a run, eased with its neighbours (as
-- Loadmon smooths its graph): at this size every single column's swing would
-- only be noise.
local function eased(run: { any }): { number }
	local out: { number } = {}
	for k, p in run do
		local sum, weight = 2 * p.value / p.weight, 2
		for _, near in { run[k - 1] or false, run[k + 1] or false } do
			if near then
				sum += near.value / near.weight
				weight += 1
			end
		end
		out[k] = math.min(100, math.max(0, sum / weight))
	end
	return out
end

-- The chart, and the metrics it has a line for.
local function draw_chart(list: { any }, lines: { any }, width: number, now: number): (any, { [string]: boolean })
	local ops: { any } = {}
	local said: { string } = {}
	local drawn: { [string]: boolean } = {}
	local left, top = GUTTER, PLOT_TOP
	local w, h = width - GUTTER - 2, CHART_HEIGHT - top - AXIS_HEIGHT
	for _, mark in { 0, 50, 100 } do
		local y = top + h - h * mark / 100
		table.insert(ops, { op = "line", x1 = left, y1 = y, x2 = left + w, y2 = y, stroke = GRID, width = 1 })
		table.insert(ops, { op = "text", text = tostring(mark), x = 0, y = y - 6, w = GUTTER - 4, h = 12, size = 9, font = theme.text_font, color = MUTED, align = "right", valign = "center" })
	end
	for _, tick in TICKS do
		local at = left + w * fraction(tick.age)
		table.insert(ops, { op = "line", x1 = at, y1 = top, x2 = at, y2 = top + h, stroke = GRID, width = 1 })
		local lx = math.min(math.max(at - 14, left - 4), left + w - 26)
		table.insert(ops, { op = "text", text = tick.label, x = lx, y = top + h + 1, w = 28, h = AXIS_HEIGHT - 1, size = 9, font = theme.text_font, color = MUTED, align = if tick.age == RECENT then "right" else "center", valign = "center" })
	end
	if #list == 0 then
		table.insert(ops, { op = "text", text = "No history yet", x = left, y = top, w = w, h = h, size = 12, font = theme.text_font, color = MUTED, align = "center", valign = "center" })
	end
	local columns = math.max(1, math.floor(w / COLUMN_POINTS))
	-- The activity lines back to front, so CPU ends on top of them; then the
	-- slow storage lines, wider, over those, where nothing hides them.
	local order: { any } = {}
	for i = #lines, 1, -1 do
		if not lines[i].free then
			table.insert(order, lines[i])
		end
	end
	for _, line in lines do
		if line.free then
			table.insert(order, line)
		end
	end
	for _, line in order do
		for _, run in runs(list, now, columns, line.metric) do
			local d: { any } = {}
			local values = eased(run)
			for k, p in run do
				local px = left + w * p.x / p.weight
				local py = top + h - h * values[k] / 100
				-- A lone point has no line to be on; it is given a short one.
				if #run == 1 then
					table.move({ "M", px - 1, py, "L", px + 1, py }, 1, 6, 1, d)
				else
					table.insert(d, if k == 1 then "M" else "L")
					table.insert(d, px)
					table.insert(d, py)
				end
			end
			if #d >= 6 then
				table.insert(ops, { op = "path", d = d, stroke = line.colour, width = if line.free then 1.3 * STORAGE_WIDER else 1.3, join = "round", cap = "round" })
				drawn[line.metric] = true
			end
		end
	end
	for _, line in lines do
		if drawn[line.metric] then
			table.insert(said, line.name)
		end
	end
	return { type = "drawing", id = "machine.history", width = width, height = CHART_HEIGHT, ops = ops,
		label = "The Mac's last week: " .. table.concat(said, ", ") }, drawn
end

local chart_cache: any = {}

-- Drawn again when the rows move on or the clock moves a minute, not at
-- every build. The second result is the metrics with a line, nil while there
-- is no history at all (the chart then says so itself).
local function chart(width: number, lines: { any }): (any?, { [string]: boolean }?)
	local key = snap.machine .. "|" .. tostring(snap.revision) .. "|" .. tostring(width) .. "|" .. tostring(#lines) .. "|" .. tostring(math.floor(clock.wall() / 60))
	if chart_cache.key ~= key then
		local list = samples()
		local value: any, drawn: any = nil, nil
		if list then
			local made, has = draw_chart(list, lines, width, axis_now(list))
			value, drawn = made, if #list > 0 then has else nil
		end
		chart_cache = { key = key, value = value, drawn = drawn }
	end
	return chart_cache.value, chart_cache.drawn
end

-- MARK: The panel

local function text(value: string, font: string?, colour: string?, id: string?): any
	return { type = "text", id = id, text = value, font = font or "subheadline", color = colour or INK, align = "leading", max_width = "infinity" }
end

-- The panel's scroll, to intoview.luau, and the headings a link can name
-- (`mac/top-cpu`): each by a short key, its id and its words.
local SCROLL = "machine"
local TOP = "machine.top"
local PARTS = {
	{ key = "now", id = "machine.now", title = "Now" },
	{ key = "top-cpu", id = "machine.cpuTitle", title = "Top CPU" },
	{ key = "top-disk-writes", id = "machine.writeTitle", title = "Top disk writes" },
	{ key = "incidents", id = "machine.incidents", title = "Open incidents" },
}

-- A heading a link named is tinted for a moment, and what it heads with it
-- (highlight.luau; panel_rows).
local function heading(value: string, id: string): any
	return highlight.node({ type = "text", id = id, text = value, font = "headline", color = INK, align = "leading", max_width = "infinity",
		padding = { 8, 0, 0, 0 } }, SCROLL, { padding = { 8, 8, 4, 8 } })
end

-- A name that wraps as far as it needs, and its amount beside it.
local function row(id: string, name: string, amount: string): any
	return {
		type = "hstack",
		id = id,
		spacing = 10,
		align = "top",
		max_width = "infinity",
		children = {
			{ type = "text", text = name, font = "subheadline", color = INK, align = "leading", max_width = "infinity" },
			{ type = "text", text = amount, font = "subheadline", color = MUTED },
		},
	}
end

local function bytes(v: number): string
	if v >= 2 ^ 30 then
		local g = v / 2 ^ 30
		return if g >= 10 then string.format("%d GiB", math.floor(g + 0.5)) else string.format("%.1f GiB", g)
	end
	return string.format("%d MiB", math.floor(v / 2 ^ 20 + 0.5))
end

local function cores(v: number): string
	return (if v == math.floor(v) then tostring(math.floor(v)) else string.format("%.1f", v)) .. (if v == 1 then " core" else " cores")
end

local function hhmm(ms: any): string?
	local n = tonumber(ms)
	if not n or n <= 0 then
		return nil
	end
	local at = math.floor(n / 1000)
	local ok, stamp = pcall(function(): string
		return os.date(if clock.wall() - at >= 86400 then "%a %H:%M" else "%H:%M", at) :: string
	end)
	return if ok and type(stamp) == "string" then stamp else nil
end

local function horizon(hours: number): string
	if hours < 1 then
		return "full within the hour at this rate"
	elseif hours < 48 then
		return "full in about " .. tostring(math.floor(hours + 0.5)) .. " h at this rate"
	end
	return "full in about " .. tostring(math.floor(hours / 24 + 0.5)) .. " days at this rate"
end

-- The heading line: how the machine is, or why it is not fine.
local function standing(): (string, string)
	if snap.problem ~= "" then
		local since = hhmm(snap.problem_since)
		return snap.problem .. (if since then " Showing what it said before " .. since .. "." else ""), RED
	elseif offline() then
		return "Not connected to Jevons. Showing what was last heard.", RED
	end
	local level = alarm()
	if level then
		return if snap.advice ~= "" then snap.advice else "The machine is under strain.", if level == "critical" then RED else AMBER
	end
	return "Fine.", MUTED
end

local function top(key: string, format: (number) -> string, prefix: string): { any }
	local list: { any } = {}
	for _, w in snap.workloads do
		if w[key] > 0 then
			table.insert(list, w)
		end
	end
	table.sort(list, function(a: any, b: any): boolean
		if a[key] == b[key] then
			return a.workload < b.workload
		end
		return a[key] > b[key]
	end)
	local rows: { any } = {}
	for i, w in list do
		if i > TOP_SHOWN then
			break
		end
		table.insert(rows, row(prefix .. "." .. w.workload, w.name, format(w[key])))
	end
	if #rows == 0 then
		table.insert(rows, text("Nothing to speak of.", nil, MUTED, prefix .. ".none"))
	end
	return rows
end

-- A measure now, keyed to its line in the chart by its colour.
local function keyed(id: string, metric: string, colour: string, name: string, amount: string): any
	return {
		type = "hstack",
		id = id,
		spacing = 8,
		align = "center",
		max_width = "infinity",
		children = {
			{ type = "drawing", id = "machine.key." .. metric, width = 10, height = 10, label = name, ops = { { op = "rect", x = 0, y = 0, w = 10, h = 10, r = 2, fill = colour } } },
			{ type = "text", text = name, font = "subheadline", color = INK, align = "leading", max_width = "infinity" },
			{ type = "text", text = amount, font = "subheadline", color = MUTED },
		},
	}
end

local NO_LINE = "No line: no history for it."

-- A series' name in the legend and what it reads now.
local function reading(line: any): (string, string)
	local m = snap.metrics
	local v = m[line.metric]
	if line.free then
		local free = m[line.free]
		if line.metric == "storage_external" and (v == nil or v < 0) then
			return line.name, "not mounted"
		end
		return line.name, (if free and free >= 0 then tostring(math.floor(free)) .. " GiB free · " else "") .. percent(if v and v >= 0 then v else nil)
	end
	if line.metric == "mem" then
		local pressure = m.mem_pressure or 1
		return "Memory, pressure " .. (if pressure >= 4 then "critical" elseif pressure >= 2 then "high" else "normal"), percent(v)
	elseif line.metric == "disk_io_external" and (v == nil or v < 0) then
		return line.name, "not mounted"
	end
	return line.name, percent(v)
end

-- The legend: every series of the chart with its key and reading, two to a
-- row where the panel is wide enough.
local function legend(add: (any) -> (), lines: { any }, drawn: { [string]: boolean }?, width: number)
	local across = if width >= TWO_COLUMNS_FROM then 2 else 1
	local held: { any } = {}
	local about_internal = false
	for i, line in lines do
		local name, amount = reading(line)
		local id = (if line.free then "machine." else "machine.bar.") .. line.metric
		local entry = keyed(id, line.metric, line.colour, name, amount)
		if drawn and not drawn[line.metric] then
			entry = { type = "vstack", id = id .. ".entry", spacing = 0, align = "leading", max_width = "infinity",
				children = { entry, text(NO_LINE, "caption", MUTED, id .. ".noline") } }
		end
		table.insert(held, entry)
		about_internal = about_internal or line.metric == "storage_internal"
		if #held == across or i == #lines then
			if across == 1 then
				add(entry)
			else
				if #held < across then
					table.insert(held, { type = "vstack", max_width = "infinity", children = {} })
				end
				add({ type = "hstack", id = "machine.legend." .. line.metric, spacing = 24, align = "top", max_width = "infinity", children = held })
			end
			held = {}
			-- Filling is said under the drive it is about; not filling is no news.
			local hours = snap.metrics.disk_hours_to_full
			if about_internal and hours and hours >= 0 then
				add(text("Internal " .. horizon(hours) .. ".", "caption", MUTED, "machine.horizon"))
			end
			about_internal = false
		end
	end
end

-- A picture of the chart (imagemenu.luau) holds what its lines are, and what
-- each read when it was made: on the screen those are rows of their own.
function M.figure(id: string): (string?, { any }?)
	local drawn = chart_cache.value
	local has = chart_cache.drawn
	if id ~= "machine.history" or snap == nil or not drawn then
		return nil, nil
	end
	local ROW = 20
	local ext = snap.metrics.disk_io_external
	local ops: { any } = {}
	local y = 0
	for _, line in series(ext ~= nil and ext >= -1) do
		local name, amount = reading(line)
		table.insert(ops, { op = "rect", x = 0, y = y + 5, w = 10, h = 10, r = 2, fill = line.colour })
		table.insert(ops, { op = "text", text = name, x = 18, y = y, w = drawn.width * 0.55, h = ROW, size = 13, font = theme.text_font, color = INK, align = "left", valign = "center" })
		table.insert(ops, { op = "text", text = amount, x = drawn.width * 0.55, y = y, w = drawn.width * 0.45, h = ROW, size = 13, font = theme.text_font, color = MUTED, align = "right", valign = "center" })
		y += ROW
		if has and not has[line.metric] then
			table.insert(ops, { op = "text", text = NO_LINE, x = 18, y = y, w = drawn.width - 18, h = ROW, size = 12, font = theme.text_font, color = MUTED, align = "left", valign = "center" })
			y += ROW
		end
	end
	return "Mac, last week", { drawn, { width = drawn.width, height = y, ops = ops } }
end

local function panel_rows(width: number): { any }
	local rows: { any } = {}
	local function add(node: any)
		table.insert(rows, node)
	end
	local ext = snap.metrics.disk_io_external
	local lines = series(ext ~= nil and ext >= -1)
	local history, drawn = chart(width, lines)
	if history then
		add(history)
	end
	add(heading("Now", "machine.now"))
	legend(add, lines, drawn, width)
	add(heading("Top CPU, last 10 min", "machine.cpuTitle"))
	for _, node in top("cpu_cores", cores, "machine.cpu") do
		add(node)
	end
	add(heading("Top disk writes, last 10 min", "machine.writeTitle"))
	for _, node in top("written_bytes", bytes, "machine.write") do
		add(node)
	end
	add(heading(if #snap.incidents == 0 then "No open incidents" else "Open incidents (" .. tostring(#snap.incidents) .. ")", "machine.incidents"))
	for _, i in snap.incidents do
		local since = hhmm(i.opened)
		add({
			type = "vstack",
			id = "machine.incident." .. tostring(i.incident),
			spacing = 2,
			align = "leading",
			max_width = "infinity",
			children = {
				text(i.name .. (if since then " · since " .. since else ""), nil, if i.severity == "critical" then RED else INK),
				text(i.finding, "caption", MUTED),
			},
		})
	end
	highlight.section(rows, SCROLL, 6, function(node: any): boolean
		for _, p in PARTS do
			if p.id == node.id then return true end
		end
		return false
	end)
	return rows
end

-- The panel over the chat while it is open: a card with a scrim around it
-- that closes it when tapped. sheet_width is the chat sheet's own width in
-- points (0 when the host does not say).
function M.overlay(sheet_width: number?): any?
	if not U.open or snap == nil then
		return nil
	end
	local words, colour = standing()
	local across = if sheet_width and sheet_width > 0 then sheet_width else screen_width()
	local inner = if across then math.max(240, math.floor(across - 2 * SCRIM_MARGIN - 2 * CARD_PADDING)) else FALLBACK_WIDTH
	-- The rows are the scroll's own, so that a heading can be scrolled to.
	local rows = panel_rows(inner)
	local reveal, token = intoview.reveal(SCROLL)
	if reveal == TOP then
		reveal = rows[1].id
	end
	return overlay.scrimmed("machine.dismiss", "Close Mac status", SCRIM, SCRIM_MARGIN, {
		type = "vstack",
		id = "machinePanel",
		spacing = 6,
		align = "leading",
		background = theme.chrome.surface,
		border = theme.panel_edge(S.appearance),
		corner = 16,
		shadow = 14,
		padding = { 8, CARD_PADDING, 0, CARD_PADDING },
		max_width = "infinity",
		max_height = "infinity",
		children = {
			{
				type = "hstack",
				spacing = 10,
				max_width = "infinity",
				children = {
					{ type = "text", text = "Mac", font = "headline", color = INK },
					{ type = "text", id = "machineStanding", text = words, font = "caption", color = colour, max_width = "infinity", align = "leading" },
					{ type = "button", id = "machine.close", icon = "close", label = "Close Mac status", min_width = METER_HEIGHT, min_height = METER_HEIGHT },
				},
			},
			{
				type = "scroll",
				id = "machineScroll",
				spacing = 6,
				max_width = "infinity",
				max_height = "infinity",
				padding = { 0, 0, CARD_PADDING, 0 },
				-- A link to the panel or to one of its headings (M.show).
				reveal = reveal,
				reveal_token = token,
				children = rows,
			},
		},
	})
end

-- A widget fired; true when it was one of this module's.
function M.action(id: string): boolean
	if id == "machine.open" then
		overlay.chose("machine.panel")
		U.open = not U.open
	elseif id == "machine.close" or id == "machine.dismiss" then
		overlay.chose("machine.panel")
		U.open = false
	elseif id == "machinePanel" then -- a tap on the card itself
		return true
	else
		return false
	end
	redraw()
	return true
end

-- A link named the Mac's status (targets.luau): the panel comes up, from its
-- top, or at one of its headings (a key of M.parts), which is scrolled to and
-- tinted for a moment. False while the Mac has said nothing of itself, or
-- for a heading there is none of.
function M.show(part: string?): boolean
	if snap == nil then
		return false
	end
	local row = TOP
	if part ~= nil then
		row = ""
		for _, p in PARTS do
			if p.key == part then row = p.id end
		end
		if row == "" then
			return false
		end
	end
	U.open = true
	overlay.chose("machine.panel")
	intoview.ask(SCROLL, row, part == nil)
	redraw()
	return true
end

-- The headings a link can name: {key, title}.
function M.parts(): { any }
	return PARTS
end

function M.available(): boolean
	return snap ~= nil
end

overlay.layer({
	id = "machine.panel",
	surface = "chat",
	rank = overlay.MODAL,
	open = function(): boolean
		return U.open == true and S.chat ~= nil
	end,
	close = function()
		M.action("machine.close")
	end,
	view = {
		read = function(): string
			return if U.open then "open" else ""
		end,
		restore = function(state: string): boolean
			if not S.chat then return false end
			U.chat, U.open = S.chat, state == "open"
			return true
		end,
	},
})

return M
