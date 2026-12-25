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
local BADGE = 18
local BADGE_RED = "#DC2626"
local BADGE_INSET = 14
-- The navigation bar over a sheet's contents, in points.
local BAR_HEIGHT = 60

-- A red circle with a count, as the owner is asked to look at something
-- there. Laid out, not offset: a host clips what it draws outside a view.
function M.badge(count: number, id: string): any
	return {
		type = "zstack", frame_align = "topTrailing", min_width = BADGE, height = BADGE, corner = BADGE / 2,
		background = BADGE_RED, passthrough = true,
		children = {
			{ type = "text", id = id, text = if count > 9 then "9+" else tostring(count), color = "#FFFFFF", font = { size = 11, weight = "bold" }, align = "center", frame_align = "center", padding = { 0, 4 } },
		},
	}
end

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

	-- Where the owner is, in words (onscreen.luau).
	nav.section_title = if selected then selected.title else nil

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
				local option = decide.option(section.id, section.title, section == selected, spec.platform)
				if section.badge and section.badge > 0 then
					-- No id on the stack: a container's id replaces its children's on the iPad.
					option = {
						type = "zstack", align = "trailing", max_width = "infinity",
						children = {
							option,
							{
								type = "hstack", max_width = "infinity", passthrough = true, padding = { 0, BADGE_INSET }, align = "center",
								children = { { type = "spacer" }, M.badge(section.badge, section.id .. ".badge") },
							},
						},
					}
				end
				table.insert(rows, option)
			end
		end
		-- The headings sit at the bottom, where a thumb rests. A list that fits has its room above it;
		-- one too long for the screen scrolls from its top as it always did.
		local height = tonumber(screen and screen.height) or 0
		local room = height - (safe.top or 0) - (safe.bottom or 0) - BAR_HEIGHT
		local needed = #rows * (decide.MIN_HEIGHT + decide.GAP) + decide.GAP
		local list: any
		if height > 0 and needed <= room then
			local stacked: { any } = { { type = "spacer" } }
			table.move(rows, 1, #rows, 2, stacked)
			list = {
				type = "vstack", id = spec.id .. ".contents", spacing = decide.GAP, padding = decide.GAP,
				width = if nav.wide then SIDEBAR else nil,
				max_width = if nav.wide then nil else "infinity", max_height = "infinity",
				children = stacked,
			}
		else
			list = {
				type = "scroll", id = spec.id .. ".contents", spacing = decide.GAP,
				width = if nav.wide then SIDEBAR else nil,
				max_width = if nav.wide then nil else "infinity", max_height = "infinity",
				children = { { type = "vstack", max_width = "infinity", spacing = decide.GAP, padding = decide.GAP, children = rows } },
			}
		end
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
