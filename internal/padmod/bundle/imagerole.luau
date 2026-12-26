--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Which pictures are content (the owner, 2026-12-26, from the Fold: "Long
-- pressing most images/svgs should offer a context menu with save, copy, and
-- attach... It should not include small stuff like emoji, button icons,
-- inline icons, or badge tags."). docs/design/image-menu.md.
--
-- One rule, asked of every drawing in every view as it goes to the host
-- (icons.resolve), so a new chart or figure has the menu without asking:
--
--   A drawing is content when it stands on its own (it has an id, and is not
--   part of a button) and is big enough to look at. Anything else is
--   decoration. A big one that is still only decoration says so, with
--   role = "decor".
--
-- Emoji are text, and an icon is the inside of a button or has no id, so
-- neither is asked twice. Content is held to open the menu: the node gets
-- on_long_press, and imagemenu.luau answers "<id>.long_press".

-- Big enough to look at: more than a finger's target (48 by 48 points) with
-- room to spare, and no thinner than a line of text. A README badge (90 by
-- 20) and a toolbar glyph fall short; a wide, low strip of a screenshot
-- (350 by 35) does not.
local LEAST_AREA = 56 * 56
local LEAST_SIDE = 24

local function is_content(node: any): boolean
	if type(node) ~= "table" or node.type ~= "drawing" or node.role == "decor" then
		return false
	end
	if type(node.id) ~= "string" or node.id == "" then
		return false
	end
	-- (One that follows the finger answers a hold itself; one touches pass
	-- through is laid over something else.)
	if node.on_pointer or node.passthrough then
		return false
	end
	local w, h = tonumber(node.width) or 0, tonumber(node.height) or 0
	return w * h >= LEAST_AREA and math.min(w, h) >= LEAST_SIDE
end

-- Called on each drawing of a view with an id.
local function settle(node: any)
	if node.on_long_press == nil and is_content(node) then
		node.on_long_press = true
		node.role = "content"
	end
end

-- Called on each button, after what is in it: a picture it is drawn with is the
-- button's, and a hold on it is a hold on the button. One with a tap of its own
-- is not: the owner's newest message is a button round its words and pictures.
local function in_button(content: any)
	if type(content) ~= "table" then
		return
	end
	if content.type == "drawing" and content.role == "content" and not content.on_tap then
		content.role, content.on_long_press = "decor", nil
	end
	for _, child in content.children or {} do
		in_button(child)
	end
end

-- (Nothing is held here: what a drawing is, it says itself.)
return { is_content = is_content, settle = settle, in_button = in_button }
