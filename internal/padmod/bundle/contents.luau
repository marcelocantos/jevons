--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- A sheet with one level of contents. The caller owns its selection in
-- memory, supplies sections in display order and may push a child page.
-- A section's key survives changes in the list and in the window's width.
local decide = require("decide")
local M = {}
local ACCENT = "#2563EB"
local SIDEBAR = 192
local MIN_DETAIL = 408

function M.back(nav: any): boolean
	if nav.child then
		nav.child = nil
	elseif nav.section and not nav.wide then
		nav.section = nil
	else
		return false
	end
	return true
end

function M.sheet(nav: any, spec: any): any
	local screen = if host.screen then host.screen() else nil
	local width = tonumber(screen and screen.width) or 0
	local safe = (screen and screen.safe) or {}
	nav.wide = width - (safe.leading or 0) - (safe.trailing or 0) >= SIDEBAR + MIN_DETAIL

	local selected
	for _, section in spec.sections do
		if section.id == nav.section then
			selected = section
		end
	end
	if not selected then
		nav.child = nil
		selected = if nav.wide then spec.sections[1] else nil
		nav.section = if selected then selected.id else nil
	end

	local body
	if selected then
		body = selected.view(nav.child)
		body.max_width, body.max_height = "infinity", "infinity"
	end
	if nav.wide or not selected then
		local rows = {}
		for _, section in spec.sections do
			if section == selected and not nav.child then
				-- A location, not a disabled control.
				table.insert(rows, {
					type = "text", text = section.title, font = "headline", align = "center", frame_align = "center",
					max_width = "infinity", min_height = decide.MIN_HEIGHT, padding = { 8, 4 },
					background = ACCENT, color = "#FFFFFF", corner = 10,
				})
			else
				table.insert(rows, decide.option(section.id, section.title, section == selected, spec.platform))
			end
		end
		local list = {
			type = "scroll", id = spec.id .. ".contents", spacing = decide.GAP,
			width = if nav.wide then SIDEBAR else nil,
			max_width = if nav.wide then nil else "infinity", max_height = "infinity",
			children = { { type = "vstack", max_width = "infinity", spacing = decide.GAP, padding = decide.GAP, children = rows } },
		}
		body = if nav.wide then {
			type = "hstack", align = "top", spacing = 0, max_width = "infinity", max_height = "infinity",
			children = if spec.left then { list, { type = "divider" }, body } else { body, { type = "divider" }, list },
		} else list
	end

	local back = if nav.child then nav.child.back elseif not nav.wide and selected then spec.back else nil
	local done = { spec.done }
	local leading = if back then { back } else {}
	return {
		id = spec.id, width = if nav.wide then width else nil, full_bleed = true,
		node = {
			type = "navigation", title = if nav.child then nav.child.title elseif selected and not nav.wide then selected.title else spec.title,
			leading = if spec.left then done else leading, trailing = if spec.left then leading else done,
			children = { body },
		},
	}
end

return M
