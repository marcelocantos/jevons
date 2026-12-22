--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Buttons whose outcomes differ (send and back, save and cancel, open and
-- not now) sit side by side with a clear gap between them, never one
-- under another with a hairline: a thumb that means one lands on the
-- other (owner, 2026-12-14: "those buttons are very close together and
-- they're very easy to mistap"). Each takes an equal share of the row and
-- wraps its words as it needs, never cutting them off or dropping under
-- its neighbour. buttons.luau holds every view the app builds to this.

local M = {}

-- The gap between such buttons, in points.
M.GAP = 16

-- The least height of one: a thumb's, as everywhere in the app.
M.MIN_HEIGHT = 48

-- A choice fills its share of the row. SwiftUI applies the frame around a
-- native button after sizing its label, so put the frame on the label too.
function M.option(id: string, title: string, selected: boolean, platform: string?): any
	local button: any = {
		type = "button", id = id, title = title, min_height = M.MIN_HEIGHT,
		max_width = "infinity", style = if selected then "prominent" else "bordered",
	}
	if platform == "android" then
		-- Top alignment aligns text baselines on Android, shifting a wrapped
		-- button below the row. Centre each button in the tallest one's box.
		button.frame_align = "center"
	elseif platform == "ios" or platform == "mac" then
		button.title = nil
		button.label = title
		button.content = {
			type = "text", text = title, align = "center", font = "body",
			max_width = "infinity", min_height = 36, color = if selected then "white" else "primary",
		}
	end
	return button
end

-- A row of buttons with differing outcomes. Each button is given an equal
-- share of the row's width and a thumb's height unless it says otherwise.
-- `row` adds to or overrides the row's own fields (id, padding).
function M.row(buttons: { any }, row: { [string]: any }?): any
	for _, b in buttons do
		if b.max_width == nil then
			b.max_width = "infinity"
		end
		if b.min_height == nil then
			b.min_height = M.MIN_HEIGHT
		end
	end
	local out: { [string]: any } = { type = "hstack", spacing = M.GAP, align = "top", max_width = "infinity", children = buttons }
	if row then
		for k, v in row do
			out[k] = v
		end
	end
	return out
end

return M
