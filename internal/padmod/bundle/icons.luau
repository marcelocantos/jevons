--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Jevons's icon artwork. Both hosts draw these ordinary display lists;
-- neither chooses a platform symbol or substitutes different button content.
local theme = require("theme")
local buttons = require("buttons")
local imagerole = require("imagerole")
local M = {}
local function path(d: { any }): any
	return { op = "path", d = d }
end
local function line(x1: number, y1: number, x2: number, y2: number): any
	return { op = "line", x1 = x1, y1 = y1, x2 = x2, y2 = y2 }
end
local function rect(x: number, y: number, w: number, h: number, r: number?): any
	return { op = "rect", x = x, y = y, w = w, h = h, r = r or 0 }
end
local function circle(x: number, y: number, r: number): any
	return { op = "circle", x = x, y = y, r = r }
end
-- A shape filled with the colour it is drawn in.
local function solid(op: any): any
	op.solid = true
	return op
end
-- A shape drawn in a colour of its own whatever the icon's is: "accent",
-- or "dim" for a part that is there and not active.
local function toned(op: any, tone: string): any
	op.tone = tone
	return op
end
-- Raised when an icon's drawing changes under the same name, so hosts
-- that keep a button's picture until its node changes take the new one.
local ARTWORK_VERSION = 6
-- A part that is plainly not active: the muted ink at half strength.
local DIM = theme.chrome.muted .. "80"

-- All geometry uses a 24-point square and a common rounded 1.7-point pen.
local artwork: { [string]: { any } } = {
	ink = { path({"M",4,20,"L",5,15,"L",16,4,"Q",18,2,20,4,"Q",22,6,20,8,"L",9,19,"Z"}), line(14,6,18,10), line(5,15,9,19) },
	brush = { path({"M",9,14,"L",16,4,"Q",18,2,20,4,"Q",22,6,20,8,"L",11,16}), path({"M",10,14,"Q",5,12,5,17,"Q",5,20,2,20,"Q",12,23,12,17,"Z"}) },
	shape = { rect(3,3,11,11,1), circle(16,16,5) },
	connector = { path({"M",3,18,"L",9,6,"L",15,18,"L",21,6}), circle(3,18,1.5), circle(9,6,1.5), circle(15,18,1.5), circle(21,6,1.5) },
	text = { line(4,5,20,5), line(12,5,12,20), line(8,20,16,20), line(4,5,4,8), line(20,5,20,8) },
	select = { path({"M",6,3,"L",6,19,"L",10,15,"L",13,21,"L",15.5,20,"L",12.5,14,"L",18,14,"Z"}) },
	pan = { path({"M",7,12,"L",7,5,"Q",7,2,10,4,"L",10,10,"L",10,3,"Q",12,1,13,3,"L",13,10,"L",13,4,"Q",16,2,16,5,"L",16,11,"L",16,7,"Q",19,5,19,8,"L",19,15,"Q",19,21,13,21,"Q",9,21,7,18,"L",3,13,"Q",3,10,6,12,"L",9,15}) },
	laser = { circle(12,12,2), path({"M",7,7,"Q",2,12,7,17,"M",17,7,"Q",22,12,17,17,"M",4,4,"Q",-3,12,4,20,"M",20,4,"Q",27,12,20,20}) },
	eraser = { path({"M",3,14,"L",13,4,"Q",14,3,15,4,"L",21,10,"Q",22,11,21,12,"L",12,21,"L",8,21,"Z"}), line(8,9,16,17), line(12,21,22,21) },
	paste = { rect(5,5,14,16,2), rect(9,3,6,4,1) },
	camera = { path({"M",3,8,"Q",3,6,5,6,"L",8,6,"L",10,3,"L",14,3,"L",16,6,"L",19,6,"Q",21,6,21,8,"L",21,18,"Q",21,20,19,20,"L",5,20,"Q",3,20,3,18,"Z"}), circle(12,13,4) },
	undo = { path({"M",8,5,"L",3,10,"L",8,15,"M",3,10,"L",14,10,"Q",21,10,21,17,"L",21,19}) },
	redo = { path({"M",16,5,"L",21,10,"L",16,15,"M",21,10,"L",10,10,"Q",3,10,3,17,"L",3,19}) },
	connection = { circle(12,12,2), circle(12,12,6), circle(12,12,10) },
	phone = { path({"M",5,3,"L",9,3,"L",10,8,"L",8,10,"Q",10,15,15,17,"L",17,15,"L",21,16,"L",21,20,"Q",21,22,18,22,"Q",4,20,2,6,"Q",2,3,5,3,"Z"}) },
	chat = { path({"M",5,4,"L",19,4,"Q",21,4,21,6,"L",21,16,"Q",21,18,19,18,"L",9,18,"L",3,22,"L",3,6,"Q",3,4,5,4,"Z"}) },
	paper = { rect(3,3,18,18,1), line(9,3,9,21), line(15,3,15,21), line(3,9,21,9), line(3,15,21,15) },
	snap = { path({"M",8,3,"L",3,3,"L",3,8,"M",16,3,"L",21,3,"L",21,8,"M",3,16,"L",3,21,"L",8,21,"M",16,21,"L",21,21,"L",21,16}), circle(12,12,4) },
	origin = { circle(12,12,6), line(12,2,12,8), line(12,16,12,22), line(2,12,8,12), line(16,12,22,12) },
	rectangle = { rect(3,5,18,14,1) },
	circle = { circle(12,12,9) },
	line = { line(4,20,20,4) },
	arrow = { path({"M",4,20,"L",20,4,"L",10,4,"M",20,4,"L",20,14}) },
	arc = { path({"M",18.9,8,"C",21.1,11.8,19.8,16.7,16,18.9,"C",12.2,21.1,7.3,19.8,5.1,16,"C",2.9,12.2,4.2,7.3,8,5.1}), circle(18.9,8,1.6), circle(8,5.1,1.6) },
	crop = { path({"M",6,2,"L",6,18,"L",22,18,"M",2,6,"L",18,6,"L",18,22}) },
	done = { path({"M",4,12,"L",9,17,"L",20,6}) },
	close = { line(5,5,19,19), line(5,19,19,5) },
	trash = { path({"M",5,6,"L",6,21,"L",18,21,"L",19,6,"M",3,6,"L",21,6,"M",9,6,"L",9,3,"L",15,3,"L",15,6}), line(10,10,10,17), line(14,10,14,17) },
	-- The microphone's states (voice.luau) differ in shape, not only in
	-- colour. Idle: an outline. Listening, tapped or hands-free: a smaller
	-- filled microphone, inside the ring of level dots that voice.luau lays
	-- over the button. Hands-free that is not listening has a plain ring:
	-- three dots while it is busy (the turn is with the agent, or
	-- the reply is being spoken) and the microphone comes back by itself;
	-- and, dim with a stroke through it, paused: nothing listens and
	-- nothing will until the owner acts (the line above the draft says why).
	mic = { rect(9,3,6,11,3), path({"M",5,11,"Q",5,18,12,18,"Q",19,18,19,11}), line(12,18,12,21), line(8,21,16,21) },
	mic_on = { solid(rect(10,5.5,4,7.5,2)), path({"M",7.5,11,"Q",7.5,15.5,12,15.5,"Q",16.5,15.5,16.5,11}), line(12,15.5,12,18), line(9.5,18,14.5,18) },
	mic_sticky_busy = { toned(circle(12,12,11), "accent"), toned(solid(circle(7.5,12,1.4)), "accent"), toned(solid(circle(12,12,1.4)), "accent"), toned(solid(circle(16.5,12,1.4)), "accent") },
	mic_sticky_paused = { toned(circle(12,12,11), "dim"), toned(rect(10,5.5,4,7.5,2), "dim"), toned(path({"M",7.5,11,"Q",7.5,15.5,12,15.5,"Q",16.5,15.5,16.5,11}), "dim"), toned(line(12,15.5,12,18), "dim"), toned(line(9.5,18,14.5,18), "dim"), line(6.5,5.5,17.5,18.5) },
	mic_sticky_on = { solid(rect(10,5.5,4,7.5,2)), path({"M",7.5,11,"Q",7.5,15.5,12,15.5,"Q",16.5,15.5,16.5,11}), line(12,15.5,12,18), line(9.5,18,14.5,18) },
	-- The speaker (voice.luau): bare when the pad will not speak; with
	-- sound waves in the accent colour while it is lit for one reply;
	-- filled, with waves, when the owner has turned it on.
	speaker = { path({"M",4,9.5,"L",8,9.5,"L",13,5,"L",13,19,"L",8,14.5,"L",4,14.5,"Z"}) },
	speaker_muted = { path({"M",4,9.5,"L",8,9.5,"L",13,5,"L",13,19,"L",8,14.5,"L",4,14.5,"Z"}), path({"M",16,9,"L",22,15,"M",22,9,"L",16,15}) },
	speaker_live = { path({"M",4,9.5,"L",8,9.5,"L",13,5,"L",13,19,"L",8,14.5,"L",4,14.5,"Z"}), toned(path({"M",16,9,"Q",18,12,16,15}), "accent"), toned(path({"M",18.5,6.5,"Q",22.5,12,18.5,17.5}), "accent") },
	speaker_on = { solid(path({"M",4,9.5,"L",8,9.5,"L",13,5,"L",13,19,"L",8,14.5,"L",4,14.5,"Z"})), path({"M",16,9,"Q",18,12,16,15}), path({"M",18.5,6.5,"Q",22.5,12,18.5,17.5}) },
	game = { path({"M",7,7,"L",17,7,"Q",22,7,22,13,"L",22,15,"Q",22,19,19,19,"Q",17,19,15,16,"L",9,16,"Q",7,19,5,19,"Q",2,19,2,15,"L",2,13,"Q",2,7,7,7,"Z"}), line(5.5,11.5,10.5,11.5), line(8,9,8,14), solid(circle(15.5,10.5,1)), solid(circle(18,13,1)) },
	-- A car from the side: body, roof line, two wheels (car.luau).
	car = { path({"M",3,16,"L",3,12,"Q",3,10.5,4.5,10,"L",6.5,6,"Q",7,5,8.5,5,"L",15.5,5,"Q",17,5,17.5,6,"L",19.5,10,"Q",21,10.5,21,12,"L",21,16,"Z"}), line(5,10,19,10), solid(circle(7.5,17,2)), solid(circle(16.5,17,2)) },
	gear = { circle(12,12,3), circle(12,12,6.5), line(18.5,12,21.5,12), line(16.6,16.6,18.7,18.7), line(12,18.5,12,21.5), line(7.4,16.6,5.3,18.7), line(5.5,12,2.5,12), line(7.4,7.4,5.3,5.3), line(12,5.5,12,2.5), line(16.6,7.4,18.7,5.3) },
	send = { circle(12,12,10), path({"M",7,11,"L",12,6,"L",17,11,"M",12,6,"L",12,18}) },
	plus = { line(4,12,20,12), line(12,4,12,20) },
	-- Something is running out of the ordinary (active.luau).
	active = { path({"M",2,12,"L",7,12,"L",10,4,"L",14,20,"L",17,12,"L",22,12}) },
	warning = { path({"M",12,3,"L",22,21,"L",2,21,"Z"}), line(12,8,12,14), circle(12,18,0.5) },
	-- The stylus struck through: the pen is not here.
	stylus_off = { path({"M",3,17,"L",4,13,"L",13,4,"Q",15,2,17,4,"Q",19,6,17,8,"L",8,17,"Z"}), path({"M",3,3,"L",21,21}) },
	stylus = { path({"M",3,17,"L",4,13,"L",13,4,"Q",15,2,17,4,"Q",19,6,17,8,"L",8,17,"Z"}), path({"M",3,21,"Q",7,18,11,21,"Q",15,24,21,20}) },
	pencil = { path({"M",4,20,"L",5,15,"L",16,4,"Q",18,2,20,4,"Q",22,6,20,8,"L",9,19,"Z"}) },
	chevron = { path({"M",6,9,"L",12,15,"L",18,9}) },
	chevron_right = { path({"M",9,6,"L",15,12,"L",9,18}) },
	maximize = { path({"M",14,4,"L",20,4,"L",20,10,"M",20,4,"L",13,11,"M",10,20,"L",4,20,"L",4,14,"M",4,20,"L",11,13}) },
	restore = { path({"M",20,4,"L",14,10,"M",14,5,"L",14,10,"L",19,10,"M",4,20,"L",10,14,"M",5,14,"L",10,14,"L",10,19}) },
	-- A magnifier with plus or minus, and four corners round a dot: frame the model.
	zoom_in = { circle(10,10,6.5), line(15,15,21,21), line(7,10,13,10), line(10,7,10,13) },
	zoom_out = { circle(10,10,6.5), line(15,15,21,21), line(7,10,13,10) },
	fit = { path({"M",3,8,"L",3,3,"L",8,3,"M",16,3,"L",21,3,"L",21,8,"M",21,16,"L",21,21,"L",16,21,"M",8,21,"L",3,21,"L",3,16}), circle(12,12,3.5) },
	-- Ridges of a fingerprint: the mark on a control that may ask for one.
	-- Concentric arches, far enough apart to stay separate ridges at the
	-- 17 points the mark is drawn at.
	fingerprint = { path({"M",4,6.5,"C",8,1.5,16,1.5,20,6.5}), path({"M",3,17,"C",3.6,14,3,12,3.6,10.5,"C",6,4.8,18,4.8,20.4,10.5,"C",21,12,21,14,21,15}), path({"M",7,20.5,"C",8,17,7.5,15,7.5,13,"C",7.5,7.5,16.5,7.5,16.5,13,"C",16.5,17,17.5,18,19,18.5}), path({"M",12,12.5,"C",12,17,11.5,19,10.8,21.5}) },
	docs = { rect(3,5,14,16,2), path({"M",7,5,"L",7,3,"Q",7,2,9,2,"L",19,2,"Q",21,2,21,4,"L",21,16,"Q",21,18,19,18,"L",17,18}), line(6,10,14,10), line(6,14,12,14) },
}

function M.drawing(name: string, size: number?, color: string?): any
	local source = artwork[name]
	assert(source, "Unknown shared icon: " .. name)
	local ops = {}
	for _, op in source do
		local styled = table.clone(op)
		styled.stroke = if op.tone == "accent" then theme.chrome.accent elseif op.tone == "dim" then DIM else (color or theme.chrome.ink)
		if op.solid then
			styled.fill = styled.stroke
		end
		styled.tone, styled.solid = nil, nil
		styled.width = 1.7
		styled.cap = "round"
		styled.join = "round"
		table.insert(ops, styled)
	end
	local edge = size or 24
	-- artwork: which icon this is, and a count of its shapes' looks. An
	-- Android host compares trees without their drawing ops, so without
	-- it a button whose icon alone changed kept showing the old one.
	return { type = "drawing", width = edge, height = edge, artwork = name .. "/" .. tostring(ARTWORK_VERSION), ops = { { op = "group", scale = edge / 24, ops = ops } } }
end

-- Resolve names to artwork and visual button state before crossing the
-- native boundary. Accessible labels never become visible button titles.
-- Subtrees a module keeps and hands back unchanged from one view to the
-- next (chat.luau's replies): resolved once, then passed over, so the walk
-- below costs what is new in a view, not the whole transcript (🎯T1460).
-- Weak: a subtree no longer kept goes. A kept subtree must not change.
local kept: { [any]: boolean } = setmetatable({}, { __mode = "k" }) :: any

-- Marks a subtree its module will hand back unchanged.
function M.keep(node: any)
	if type(node) == "table" and kept[node] == nil then
		kept[node] = false
	end
end

-- A button whose tap may end in the fingerprint prompt (stepup.button)
-- carries a small mark inside its top-right corner, clear of its words (which
-- keep their side padding). It takes no room, so it lines up with its
-- unmarked neighbour, and it hands every touch to the button. Its own white
-- disc reads on a filled and an outlined button, light or dark.
-- Sized to read as a fingerprint on a phone held at arm's length: at 15
-- points with an 11-point glyph it was seen as a blank white disc.
local MARK = 20
local MARK_GLYPH = 17
-- The glyph's pen, in the artwork's 24-point square.
local MARK_PEN = 1.9
local MARK_DISC, MARK_RING, MARK_INK = "#FFFFFF", "#8FAED8", "#142238"

local function marked(button: any): any
	local art = M.drawing("fingerprint", MARK_GLYPH, MARK_INK)
	local ridges = art.ops[1]
	ridges.ops = table.clone(ridges.ops)
	for _, op in ridges.ops do op.width = MARK_PEN end
	local sizing = { max_width = button.max_width, frame_align = button.frame_align }
	button.frame_align = nil
	button.fingerprint_marked = true
	return {
		type = "zstack",
		id = button.id .. ".marked",
		align = "topTrailing",
		max_width = sizing.max_width,
		frame_align = sizing.frame_align,
		children = {
			button,
			{
				type = "zstack", id = button.id .. ".fingerprint", width = MARK, height = MARK, corner = MARK / 2,
				background = MARK_DISC, border = { color = MARK_RING, width = 1 }, align = "center", frame_align = "topTrailing",
				passthrough = true,
				opacity = if button.disabled then 0.38 else nil,
				children = { art },
			},
		},
	}
end

-- How many such buttons are resolved and not yet wrapped. Nothing is
-- searched while it is zero, so a view with none pays nothing (budget_test).
local unmarked = 0

-- Wraps every such button among a node's fields and lists, and in the rows
-- buttons.settle made of them.
local function mark_children(node: any, depth: number)
	for key, child in node do
		if type(child) == "table" then
			if child.fingerprint == true and child.type == "button" then
				if not child.fingerprint_marked then
					node[key] = marked(child)
					unmarked -= 1
				end
			elseif depth > 0 then
				mark_children(child, depth - 1)
			end
		end
	end
end

function M.resolve(node: any): any
	if type(node) ~= "table" then return node end
	local k = kept[node]
	if k then return node end
	for _, child in node do
		if type(child) == "table" then M.resolve(child) end
	end
	if k == false then
		kept[node] = true
	end
	if type(node.symbol) == "string" and node.type == "image" then
		local drawing = M.drawing(node.symbol, node.width or 24, node.color)
		node.type, node.ops, node.symbol = drawing.type, drawing.ops, nil
	end
	if type(node.icon) == "string" then
		local selected = node.tint == "accent"
		-- on_dark: the button sits on a surface that is dark now.
		local night = node.on_dark == true and not selected
		node.on_dark = nil
		-- A button that states its own `background` is drawn on that surface
		-- (its own size, corner, shadow): the tile below is for buttons that
		-- state none. Giving one the tile as well laid a second surface over
		-- the first, and the first showed round the edge of the second (the
		-- scroll-to-bottom circle read as four blue arcs). Its ink is its
		-- `tint` when that is a colour, so a button on an accent fill can be
		-- white.
		local own = (node.type == "button" or node.type == "menu") and node.background ~= nil
		local color = if node.role == "destructive" then theme.error
			elseif own and type(node.tint) == "string" and string.sub(node.tint, 1, 1) == "#" then node.tint
			elseif selected then theme.chrome.accent elseif night then theme.night.ink else theme.chrome.ink
		node.icon = M.drawing(node.icon, 24, color)
		if node.type == "button" or node.type == "menu" then
			if not node.content then node.content = node.icon end
			node.selected = selected
			node.style = "plain"
			node.color = color
			node.font = { size = 14, weight = "medium" }
			if own then
				if node.padding == nil then node.padding = 10 end
			else
				node.corner = 13
				node.background = if selected then theme.chrome.selected elseif night then theme.night.control else theme.chrome.surface
				node.padding = 10
				if not node.title then node.width, node.height = 44, 44 end
			end
			if node.disabled then node.opacity = 0.38 end
		end
	end
	if node.type == "picker" then node.accessory = M.drawing("chevron", 24, theme.chrome.muted) end
	-- Every drawing too, so which of them are content is said once.
	if node.type == "drawing" then
		if node.id then imagerole.settle(node) end
	elseif node.type == "button" and node.content then
		imagerole.in_button(node.content)
	end
	-- Every button and every row of buttons in every view passes here, so the
	-- rules for them (buttons.luau) have no way round.
	buttons.settle(node)
	if node.fingerprint == true and node.type == "button" then
		unmarked += 1
	elseif unmarked > 0 and type(node.type) == "string" then
		-- Only a real node, after its own rules: a bare children list is
		-- resolved first, and wrapping there would hide buttons from them.
		mark_children(node, 3)
	end
	return node
end

return M
