--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- The caller supplies action IDs for a local morning or a shortcut.
-- Every date button names an instant, even if the picker stays up overnight.
local clock = require("clock")
local icons = require("icons")
local M = {}
local TOUCH = 48
local INSET = 8
local GAP = 4
local MAX_CELL = 64
local WEEK = { "Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat" }

-- Both hosts expose the locale region. Unicode CLDR 49, supplemental/weekData
-- firstDay, indexed like os.date("*t"). The world default is Monday.
local starts: { [string]: number } = { MV = 6 }
for region in string.gmatch([[AG AS BD BR BS BT BW BZ CA CO DM DO ET GT GU HK HN ID IL IN IS JM JP KE KH KR LA
	MH MM MO MT MX MZ NI NP PA PE PH PK PR PT PY SA SG SV TH TT TW UM US VE VI WS YE ZA ZW]], "%u%u") do
	starts[region] = 1
end
for region in string.gmatch("AF BH DJ DZ EG IQ IR JO KW LY OM QA SD SY", "%u%u") do
	starts[region] = 7
end

local function words(text: string, size: number, color: string, bold: boolean?): any
	return { type = "text", text = text, color = color, align = "center",
		font = { size = size, weight = if bold then "bold" else "medium" } }
end

local function row(children: { any }, gap: number): any
	return { type = "hstack", spacing = gap, max_width = "infinity", children = children }
end

function M.view(now: number, options: any): any
	local width = math.min(options.width, 7 * MAX_CELL + 2 * INSET)
	local gap = math.clamp(math.floor((width - 2 * INSET - 7 * TOUCH) / 6), 0, GAP)
	local days, evening = clock.mornings(now)
	local locale = if host.facts then host.facts("locale") else nil
	local first = starts[if locale then locale.region or "" else ""] or 2
	local night = options.dark
	local ink = if night then "#F2F6FC" else "#18344A"
	local muted = if night then "#BBCCDF" else "#506277"
	local control = if night then "#293D56" else "#EAF1FA"
	local sea = if night then "#154441" else "#DCF4EF"
	local green = if night then "#9AEADB" else "#075D54"
	local blue = if night then "#B9D9FF" else "#154D95"

	local quick = {}
	local function shortcut(title: string, label: string, at: number, duration: string?)
		local face = words(title, 16, blue, true)
		face.min_height, face.max_width = TOUCH, "infinity"
		table.insert(quick, { type = "button", style = "plain", content = face,
			label = label .. ", " .. clock.wake_time(at, true), id = options.action(at, duration),
			background = control, corner = 12, min_height = TOUCH, max_width = "infinity" })
	end
	local minute = math.floor(now / 60) * 60
	shortcut("1 h", "One hour", minute + 3600, "1h")
	shortcut("4 h", "Four hours", minute + 4 * 3600, "4h")
	if evening - now >= 3600 then
		shortcut("This evening", "This evening", evening)
	end
	-- Measure the same artwork that will be drawn. An unresolved icon
	-- measures as its spoken label wrapped inside a single narrow button.
	table.insert(quick, { type = "button", content = icons.drawing("close", 24, blue),
		label = options.cancel_label, id = options.cancel, style = "plain", width = TOUCH,
		min_height = TOUCH, background = control, corner = 12 })
	if options.left then
		for i = 1, math.floor(#quick / 2) do
			local j = #quick + 1 - i
			quick[i], quick[j] = quick[j], quick[i]
		end
	end
	local shortcuts = row(quick, 6)
	local months = os.date("%b", days[1].at) .. " – " .. os.date("%b", days[#days].at)
	local legend = words(months .. "   ·   6 am   ·   Weekends 8 am", 14, muted)
	legend.padding = { 8, 0 }
	local headings = {}
	for column = 0, 6 do
		local weekday = (first + column - 1) % 7 + 1
		local weekend = weekday == 1 or weekday == 7
		local heading = words(WEEK[weekday], 13, if weekend then green else muted, weekend)
		heading.max_width = "infinity"
		table.insert(headings, heading)
	end
	local rows = { shortcuts }
	-- Not a time at all: wait for another topic.
	if options.after then
		local face = words("Until another topic is resolved…", 16, blue, true)
		face.min_height, face.max_width = TOUCH, "infinity"
		face.padding = { 4, 8 }
		table.insert(rows, { type = "button", style = "plain", content = face,
			label = "Snooze until another topic is resolved", id = options.after,
			background = control, corner = 12, min_height = TOUCH, max_width = "infinity" })
	end
	table.insert(rows, legend)
	table.insert(rows, row(headings, gap))
	local lead = (days[1].weekday - first) % 7
	for start = 1 - lead, #days, 7 do
		local cells = {}
		for i = start, start + 6 do
			local date = days[i]
			if not date then
				table.insert(cells, { type = "spacer", min = 0 })
				continue
			end
			local today, tomorrow = i == 1, i == 2
			local tag = if today then "Today" elseif tomorrow then "Tmr"
				elseif date.day == 1 then os.date("%b", date.at)
				elseif i == 8 then "1 wk" elseif i == #days then "1 mo" else nil
			local active = date.at > now
			local color = if tomorrow then "#FFFFFF" elseif not active then muted elseif date.weekend then green else ink
			local face = { type = "vstack", spacing = 0, align = "center", min_height = TOUCH,
				max_width = "infinity", children = { words(tostring(date.day), 18, color, date.weekend or tomorrow) } }
			if tag then table.insert(face.children, words(tag, 11, color)) end
			local label = (if today then "Today, " elseif tomorrow then "Tomorrow, " else "") .. clock.wake_time(date.at, true)
			local cell: any = if active then { type = "button", id = options.action(date.at), style = "plain",
				label = label, content = face, max_width = "infinity", min_height = TOUCH } else face
			cell.background = if tomorrow then "#1956A6" elseif today then control elseif date.weekend then sea else nil
			cell.corner = if today or tomorrow then 10 else TOUCH / 2
			table.insert(cells, cell)
		end
		table.insert(rows, row(cells, gap))
	end
	return { type = "vstack", spacing = GAP, padding = INSET, children = rows,
		width = width, background = if night then "#152237" else "#FFFFFF" }
end

return M
