--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Colours and metrics shared by the renderer, tools and chrome.

local M = {}
M.chrome = { ink = "#26364B", muted = "#65758B", accent = "#2563EB", selected = "#E8EFFF", surface = "#FAFCFF", border = "#DFE6EE" }
M.error = "#FF3B30"
M.text_font = "rounded"
-- Give panels a continuous edge even where their scrim covers a pale bubble.
function M.panel_edge(appearance: string?): any
	return { color = if appearance == "dark" then "#9AB6D4" else "#203D5C", width = 2 }
end

-- Android's navigation, form, switch labels and default inks are light
-- even in night mode. Build their dark counterparts from the same rows.
local NIGHT = { surface = "#151B25", control = "#263346", ink = "#F1F5FC", muted = "#B5C3D6", action = "#ADCEFF", danger = "#FFADA6" }
M.night = NIGHT
local function night(node: any): any
	if node.type == "form" then
		node.type, node.padding, node.spacing = "scroll", nil, 0
		node.children = { { type = "vstack", max_width = "infinity", spacing = 24, padding = 16, children = node.children } }
	elseif node.type == "section" then
		node.type, node.spacing = "vstack", 12
		if node.header then
			table.insert(node.children, 1, { type = "text", text = node.header, font = "headline" })
		end
		if node.footer then
			table.insert(node.children, { type = "text", text = node.footer, font = "caption", color = "secondary" })
		end
	elseif node.type == "toggle" then
		local title = node.title
		node.title, node.label = "", title
		return {
			type = "hstack", align = "center", max_width = "infinity",
			children = {
				{ type = "text", text = title, color = NIGHT.ink, max_width = "infinity", align = "leading" },
				node,
			},
		}
	elseif node.type == "text" or node.type == "label" then
		if node.color == "secondary" then node.color = NIGHT.muted end
		if node.color == "red" then node.color = NIGHT.danger end
		node.color = node.color or NIGHT.ink
		node.max_width = node.max_width or (if not node.width then "infinity" else nil)
	elseif node.type == "button" and node.style ~= "prominent" then
		node.color = if node.role == "destructive" then NIGHT.danger else NIGHT.action
		if node.style == "bordered" then
			node.background, node.corner = NIGHT.control, 10
		end
	elseif node.type == "divider" then
		node.background = NIGHT.control
	end
	for i, child in node.children or {} do
		node.children[i] = night(child)
	end
	return node
end

-- Keep navigation as the root. Android wraps other roots in a second
-- scroller and sizes them to their contents, exposing the light surface.
function M.night_sheet(nav: any): any
	nav.background = NIGHT.surface
	for _, button in nav.leading do night(button) end
	for _, button in nav.trailing do night(button) end
	-- The native title has fixed dark ink. A label in the same bar can
	-- follow the appearance and leave the rest of the bar to its controls.
	table.insert(nav.leading, {
		type = "text", text = nav.title, color = NIGHT.ink,
		font = { size = 19, weight = "semibold" }, padding = { 0, 4 },
	})
	nav.title = ""
	return night(nav)
end

return M
