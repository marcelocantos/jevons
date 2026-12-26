--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- A picture the owner attached, and what of it they want seen.
--
-- The service keeps the picture whole. One use of it (in a draft, in a sent
-- message) is written as its hash and what it is cropped to, in the kept
-- picture's own pixels:
--
--   <hash>                      all of it
--   <hash>#x,y,w,h              that part of it
--   <hash>~x,y,w,h              the crop is open on this pad and not done
--   <hash>#x,y,w,h~x,y,w,h      the same, over an earlier crop
--
-- So a crop is part of the draft, and one still open is there after an update
-- or a restart. The agent is sent the part alone (picturecrop.go), and what is
-- after the ~ is never sent.
--
-- The rest of this file is the screen that sets it: where the picture lies,
-- what a finger holds, and what is drawn. It is told what to do and asked for
-- its node (chat.luau); it keeps only what lasts as long as the look at it.

local M = {}

export type Rect = { x: number, y: number, w: number, h: number }
export type Ref = { hash: string, crop: Rect?, open: Rect?, borrowed: boolean?, place: string? }

M.SHEET = "crop"
local PATH = "/v1/thread/attachment"
local CANVAS = "crop.canvas"

-- References ----------------------------------------------------------------

local function rect_of(s: string?): Rect?
	local x, y, w, h = string.match(s or "", "^(%d+),(%d+),(%d+),(%d+)$")
	if not x then
		return nil
	end
	local r = { x = tonumber(x) :: number, y = tonumber(y) :: number, w = tonumber(w) :: number, h = tonumber(h) :: number }
	return if r.w > 0 and r.h > 0 then r else nil
end

local function text_of(r: Rect): string
	return string.format("%d,%d,%d,%d", r.x, r.y, r.w, r.h)
end
M.text = text_of

function M.hash(ref: any): string
	return string.match(tostring(ref), "^[^#~]*") or ""
end

function M.parse(ref: any): Ref
	local s = tostring(ref)
	local rect, borrowed, place = string.match(s, "~([%d,]+)(!?)(.*)$")
	return { hash = M.hash(s), crop = rect_of(string.match(s, "#([%d,]+)")), open = rect_of(rect),
		borrowed = borrowed == "!", place = if place and string.sub(place, 1, 1) == "@" then string.sub(place, 2) else nil }
end

function M.format(ref: Ref): string
	return ref.hash .. (if ref.crop then "#" .. text_of(ref.crop) else "")
		.. (if ref.open then "~" .. text_of(ref.open) .. (if ref.borrowed then "!" else "")
			.. (if ref.place and ref.place ~= "" then "@" .. ref.place else "") else "")
end

-- Where in a list the same picture is, whatever it is cropped to.
function M.find(list: any, ref: any): number?
	if type(list) == "table" then
		local hash = M.hash(ref)
		for i, have in list do
			if M.hash(have) == hash then
				return i
			end
		end
	end
	return nil
end

-- Tiles ---------------------------------------------------------------------

local function url(hash: string, query: string): string
	return PATH .. "?" .. query .. "&handle=" .. hash
end

-- A square of size points showing what is wanted of a picture. The whole
-- picture's small copy is already here, so a new crop shows at once from
-- that, and then sharp. width and height are the picture's, 0 if not known.
function M.tile_ops(ref: any, size: number, width: number, height: number): { any }
	local r = M.parse(ref)
	local whole = url(r.hash, "thumb=1")
	if not r.crop then
		return { { op = "image", x = 0, y = 0, w = size, h = size, fit = "fill", r = 8, url = whole } }
	end
	local c = r.crop
	local ops: { any } = {}
	if width > 0 and height > 0 then
		local side = math.min(c.w, c.h)
		table.insert(ops, { op = "image", x = 0, y = 0, w = size, h = size, r = 8, url = whole, crop = {
			x = (c.x + (c.w - side) / 2) / width, y = (c.y + (c.h - side) / 2) / height, w = side / width, h = side / height,
		} })
	end
	table.insert(ops, { op = "image", x = 0, y = 0, w = size, h = size, fit = "fill", r = 8, url = url(r.hash, "thumb=1&crop=" .. text_of(c)) })
	return ops
end

-- The mark that a picture is cropped, on its tile's corner.
function M.badge_ops(size: number): { any }
	local s = 18
	local x, y = size - s - 3, size - s - 3
	return {
		{ op = "rect", x = x, y = y, w = s, h = s, r = 5, fill = "#000000", alpha = 0.65 },
		{ op = "path", d = { "M", x + 6, y + 3, "L", x + 6, y + 12, "L", x + 15, y + 12, "M", x + 3, y + 6, "L", x + 12, y + 6, "L", x + 12, y + 15 }, stroke = "#FFFFFF", width = 1.5 },
	}
end

-- The screen ----------------------------------------------------------------

-- Room around the picture. At the sides it is wider than the strip where
-- Android's back gesture starts, so a handle on the picture's very edge is
-- held without going back.
local SIDE, ABOVE, BELOW = 40, 28, 44
-- How near a finger must come down to a corner or an edge to hold it.
local CORNER_REACH, EDGE_REACH = 30, 26
-- The least a crop may be: in the picture's pixels, and under a finger.
local MIN_PIXELS, MIN_POINTS = 32, 44
-- How close a pinch can bring the picture: points to a pixel.
local CLOSEST = 4
local BAR = 72
-- The most pixels drawn of the whole picture; closer up, the part in view is
-- asked for by itself.
local BASE_AREA, NEAR_AREA = 3000000, 2000000
local CHECK = 24
-- A finger that stays this long (seconds), and within this many points, on a
-- picture being looked at is a hold.
local HOLD_SECONDS, HOLD_STILL = 0.5, 10
-- Told of a hold on the picture looked at (chat.luau: the image menu).
M.held = nil :: (() -> ())?

-- What is being looked at: {hash, width, height, rect, saved (the crop it
-- opened with), look (only to be seen), see_through}.
local at: any = nil
-- Where the picture lies: {w, h, s, x, y}: the canvas, points to a pixel, and
-- the point of the picture's corner.
local view: any = nil
-- What the fingers are doing.
local hold: any = nil
-- The part last asked for sharp, for a close look.
local near: Rect? = nil

local function whole(): Rect
	return { x = 0, y = 0, w = at.width, h = at.height }
end

local function is_whole(r: Rect): boolean
	return r.x <= 0 and r.y <= 0 and r.w >= at.width and r.h >= at.height
end

local function rounded(r: Rect): Rect
	local x, y = math.clamp(math.round(r.x), 0, at.width - 1), math.clamp(math.round(r.y), 0, at.height - 1)
	return { x = x, y = y, w = math.clamp(math.round(r.x + r.w), x + 1, at.width) - x, h = math.clamp(math.round(r.y + r.h), y + 1, at.height) - y }
end

local function fitted(): number
	return math.min((view.w - 2 * SIDE) / at.width, (view.h - ABOVE - BELOW) / at.height, 6)
end

-- Keeps the picture where it can be seen: centred when it fits, and otherwise
-- never pulled in past its place.
local function settle()
	local s0 = fitted()
	view.s = math.clamp(view.s, s0, math.max(s0, CLOSEST))
	local long_w, long_h = at.width * view.s, at.height * view.s
	local room_w, room_h = view.w - 2 * SIDE, view.h - ABOVE - BELOW
	view.x = if long_w <= room_w + 0.5 then SIDE + (room_w - long_w) / 2 else math.clamp(view.x, view.w - SIDE - long_w, SIDE)
	view.y = if long_h <= room_h + 0.5 then ABOVE + (room_h - long_h) / 2 else math.clamp(view.y, view.h - BELOW - long_h, ABOVE)
end

local function fit(w: number, h: number)
	view = { w = w, h = h, s = 0, x = 0, y = 0 }
	near = nil
	settle()
end

local function zoomed(): boolean
	return view.s > fitted() * 1.01
end

-- The picture pixel at the middle of the canvas and the scale relative to
-- fitting the picture. This also makes sense if the app opens at a new size.
function M.place(): string
	if not view then return at.place or "" end
	if not zoomed() then return "" end
	return string.format("%.4f:%.2f:%.2f", view.s / fitted(),
		(view.w / 2 - view.x) / view.s, (view.h / 2 - view.y) / view.s)
end

-- Opens a picture. look: only to be seen, with its crop marked.
function M.open(ref: any, width: number, height: number, look: boolean?, see_through: boolean?, owner: any?): boolean
	if width < 1 or height < 1 then
		return false
	end
	local r = M.parse(ref)
	at = { hash = r.hash, width = width, height = height, look = look == true, see_through = see_through == true,
		owner = owner, control_id = if owner then host.request_id() else nil, place = r.place }
	at.rect = rounded(r.open or r.crop or whole())
	view, hold, near = nil, nil, nil
	return true
end

-- Opens a picture an agent's reply shows (replyimages.luau), only to be
-- seen: pic is {data (base64), width, height, small (a smaller copy already
-- drawn, shown while data is decoded), alt}.
function M.open_data(pic: any): boolean
	local width, height = tonumber(pic.width) or 0, tonumber(pic.height) or 0
	if width < 1 or height < 1 or type(pic.data) ~= "string" then
		return false
	end
	at = { hash = "", width = width, height = height, look = true, data = pic.data, small = pic.small, caption = pic.alt or "" }
	at.rect = whole()
	view, hold, near = nil, nil, nil
	return true
end

function M.close()
	at, view, hold, near = nil, nil, nil, nil
end

function M.showing(): any
	return at
end

function M.control(id: string): string
	return if at and at.control_id then id .. "." .. at.control_id else id
end

-- The crop as it stands: nil for all of the picture.
function M.result(): Rect?
	if not at then
		return nil
	end
	local r = rounded(at.rect)
	return if is_whole(r) then nil else r
end

-- The crop as it stands, in full: what an unfinished one is kept as.
function M.standing(): Rect
	return rounded(at.rect)
end

function M.reset()
	at.rect = whole()
	hold = nil
	if view then
		fit(view.w, view.h)
	end
end

local function least(size: number): number
	return math.min(size, math.max(MIN_PIXELS, MIN_POINTS / view.s))
end

-- What a finger that came down at a point holds: {l, r, t, b} each true for a
-- side that follows it, move for the box, pan for the picture, or nothing.
local function held(px: number, py: number): any
	local r = at.rect
	local l, t = view.x + r.x * view.s, view.y + r.y * view.s
	local rt, b = l + r.w * view.s, t + r.h * view.s
	if at.look then
		return { pan = zoomed() }
	end
	-- (Inside a small box the sides give way, so that it can still be moved.)
	local function near_side(p: number, lo: number, hi: number, reach: number): (boolean, boolean)
		local inner = math.min(reach, (hi - lo) / 4)
		local a, z = p >= lo - reach and p <= lo + inner, p <= hi + reach and p >= hi - inner
		return a, z
	end
	local cl, cr = near_side(px, l, rt, CORNER_REACH)
	local ct, cb = near_side(py, t, b, CORNER_REACH)
	if (cl or cr) and (ct or cb) then
		return { l = cl, r = cr and not cl, t = ct, b = cb and not ct }
	end
	local el, er = near_side(px, l, rt, EDGE_REACH)
	local et, eb = near_side(py, t, b, EDGE_REACH)
	if (el or er) and py > t and py < b then
		return { l = el, r = er and not el }
	elseif (et or eb) and px > l and px < rt then
		return { t = et, b = eb and not et }
	end
	local inside = px > l and px < rt and py > t and py < b
	-- A box that holds all that can be seen has nothing to be moved by.
	local fills = l <= 0 and t <= 0 and rt >= view.w and b >= view.h
	if inside and not fills and not is_whole(r) then
		return { move = true }
	end
	return { pan = zoomed() }
end

local function drag(px: number, py: number)
	local h = hold
	local dx, dy = (px - h.x) / view.s, (py - h.y) / view.s
	local from: Rect, what = h.rect, h.what
	if what.pan then
		view.x, view.y = h.vx + px - h.x, h.vy + py - h.y
		settle()
		return
	elseif what.move then
		at.rect = { x = math.clamp(from.x + dx, 0, at.width - from.w), y = math.clamp(from.y + dy, 0, at.height - from.h), w = from.w, h = from.h }
		return
	end
	local function side(lo: number, size: number, d: number, first: any, last: any, limit: number): (number, number)
		local hi = lo + size
		local min = math.min(least(limit), math.max(size, MIN_PIXELS))
		if first then
			lo = math.clamp(lo + d, 0, math.max(0, hi - min))
		elseif last then
			hi = math.clamp(hi + d, math.min(limit, lo + min), limit)
		end
		return lo, hi - lo
	end
	local x, w = side(from.x, from.w, dx, what.l, what.r, at.width)
	local y, hh = side(from.y, from.h, dy, what.t, what.b, at.height)
	at.rect = { x = x, y = y, w = w, h = hh }
end

-- The part of the picture in view, asked for sharp once the fingers are up.
local function look_near()
	near = nil
	local s0 = fitted()
	-- (Sharp enough already while a pixel drawn of the whole covers less than
	-- half a point.)
	local base = math.min(1, math.sqrt(BASE_AREA / (at.width * at.height)))
	if base >= 1 or view.s <= s0 * 1.2 or view.s / base < 0.5 then
		return
	end
	local grid = 64
	local x0 = math.max(0, math.floor(-view.x / view.s / grid) * grid)
	local y0 = math.max(0, math.floor(-view.y / view.s / grid) * grid)
	local x1 = math.min(at.width, math.ceil((view.w - view.x) / view.s / grid) * grid)
	local y1 = math.min(at.height, math.ceil((view.h - view.y) / view.s / grid) * grid)
	if x1 > x0 and y1 > y0 then
		near = { x = x0, y = y0, w = x1 - x0, h = y1 - y0 }
	end
end

-- A report of the fingers on the canvas: {x, y, phase} of one (0 to 1 across
-- it), with touches, a list of them all, from a host that follows several.
-- True when what is kept of the crop is to be written: the fingers are up.
function M.pointer(value: any): boolean
	if not at or not view or type(value) ~= "table" then
		return false
	end
	local points: { any } = {}
	for _, p in (if type(value.touches) == "table" then value.touches else {}) do
		if type(p) == "table" and tonumber(p.x) and tonumber(p.y) then
			table.insert(points, { x = p.x * view.w, y = p.y * view.h })
		end
	end
	local over = value.phase == "ended"
	if #points == 0 and not over then
		points = { { x = (tonumber(value.x) or 0) * view.w, y = (tonumber(value.y) or 0) * view.h } }
	end
	if value.phase == "began" then
		hold = nil
	end
	if over then
		local changed = hold ~= nil and hold.what ~= nil and not hold.what.pan
		-- (The lift says where it was: the last of the drag, which no move did.)
		if hold and hold.what and tonumber(value.x) and tonumber(value.y) then
			drag(value.x * view.w, value.y * view.h)
		end
		hold = nil
		at.rect = rounded(at.rect)
		look_near()
		return changed
	end
	if #points >= 2 then
		local a, b = points[1], points[2]
		local cx, cy = (a.x + b.x) / 2, (a.y + b.y) / 2
		local apart = math.max(24, math.sqrt((a.x - b.x) ^ 2 + (a.y - b.y) ^ 2))
		if not hold or not hold.pinch then
			-- A second finger makes it a pinch. What the first had begun to move
			-- on its way there goes back, if it had not gone far.
			if hold and hold.what and hold.far < MIN_POINTS then
				at.rect = hold.rect
			end
			hold = { pinch = true, apart = apart, s = view.s, px = (cx - view.x) / view.s, py = (cy - view.y) / view.s }
		end
		local s0 = fitted()
		view.s = math.clamp(hold.s * apart / hold.apart, s0, math.max(s0, CLOSEST))
		view.x, view.y = cx - hold.px * view.s, cy - hold.py * view.s
		settle()
		return false
	end
	local p = points[1]
	if not hold then
		hold = { x = p.x, y = p.y, vx = view.x, vy = view.y, rect = table.clone(at.rect), what = held(p.x, p.y), far = 0 }
		-- (The picture as drawn: the dark round it is not a picture to hold.)
		local on = p.x >= view.x and p.x <= view.x + at.width * view.s and p.y >= view.y and p.y <= view.y + at.height * view.s
		if at.look and M.held and on then
			local mine, seen = hold, at
			host.after(HOLD_SECONDS, function()
				if hold == mine and at == seen and mine.far < HOLD_STILL and M.held then
					mine.what = { pan = false } -- the rest of this touch moves nothing
					M.held()
				end
			end)
		end
	elseif not hold.pinch then
		-- (After a pinch the finger left behind does nothing until it lifts.)
		hold.far = math.max(hold.far, math.abs(p.x - hold.x) + math.abs(p.y - hold.y))
		drag(p.x, p.y)
	end
	return false
end

-- A checkerboard behind a picture that can be seen through.
local checks: any = nil
local function checkerboard(w: number, h: number): any
	if not checks or checks.w ~= w or checks.h ~= h then
		local d: { any } = {}
		for row = 0, math.ceil(h / CHECK) - 1 do
			for col = row % 2, math.ceil(w / CHECK) - 1, 2 do
				local x, y = col * CHECK, row * CHECK
				for _, v in { "M", x, y, "L", x + CHECK, y, "L", x + CHECK, y + CHECK, "L", x, y + CHECK, "Z" } :: { any } do
					table.insert(d, v)
				end
			end
		end
		checks = { w = w, h = h, d = d }
	end
	return checks.d
end

local function canvas(): any
	local s, r = view.s, at.rect
	local x, y, w, h = view.x, view.y, at.width * s, at.height * s
	local function lay(from: Rect, query: string): any
		if at.data then
			-- (A reply's picture: its bytes, not the service's address.)
			return { op = "image", x = x + from.x * s, y = y + from.y * s, w = from.w * s, h = from.h * s, fit = "stretch", data = query }
		end
		return { op = "image", x = x + from.x * s, y = y + from.y * s, w = from.w * s, h = from.h * s, fit = "stretch", url = url(at.hash, query) }
	end
	local inside: { any } = { { op = "rect", x = x, y = y, w = w, h = h, fill = "#2C2C2E" } }
	if at.see_through then
		table.insert(inside, { op = "rect", x = x, y = y, w = w, h = h, fill = "#D8D8D8" })
		table.insert(inside, { op = "path", d = checkerboard(view.w, view.h), fill = "#A8A8A8" })
	else
		table.insert(inside, { op = "text", x = x, y = y, w = w, h = h, text = "Loading the picture…", color = "#AEAEB2", size = 15, align = "center", valign = "center" })
	end
	-- (The small copy is already here from the tile. Under a picture that can
	-- be seen through it would show at the edges of the larger one.)
	if at.data then
		if type(at.small) == "string" then
			table.insert(inside, lay(whole(), at.small))
		end
		table.insert(inside, lay(whole(), at.data))
	else
		if not at.see_through then
			table.insert(inside, lay(whole(), "thumb=1"))
		end
		table.insert(inside, lay(whole(), "area=" .. tostring(BASE_AREA)))
	end
	if near and not at.see_through and not at.data then
		table.insert(inside, lay(near, "area=" .. tostring(NEAR_AREA) .. "&crop=" .. text_of(near)))
	end
	local l, t = x + r.x * s, y + r.y * s
	local cw, ch = r.w * s, r.h * s
	for _, box in {
		{ x, y, w, t - y }, { x, t + ch, w, y + h - t - ch }, { x, t, l - x, ch }, { l + cw, t, x + w - l - cw, ch },
	} do
		if box[3] > 0 and box[4] > 0 then
			table.insert(inside, { op = "rect", x = box[1], y = box[2], w = box[3], h = box[4], fill = "#000000", alpha = 0.6 })
		end
	end
	local ops: { any } = {
		{ op = "rect", x = 0, y = 0, w = view.w, h = view.h, fill = "#111113" },
		{ op = "group", clip = { x = math.max(0, x), y = math.max(0, y), w = math.min(view.w, x + w) - math.max(0, x), h = math.min(view.h, y + h) - math.max(0, y) }, ops = inside },
	}
	local function pen(op: any, width: number)
		-- White on a dark line: seen on any picture.
		for _, line in { { "#000000", width + 2, 0.45 }, { "#FFFFFF", width, 1 } } :: { any } do
			local o = table.clone(op)
			o.stroke, o.width, o.alpha, o.cap, o.join = line[1], line[2], line[3], "butt", "miter"
			table.insert(ops, o)
		end
	end
	if not (at.look and is_whole(r)) then
		pen({ op = "rect", x = l, y = t, w = cw, h = ch }, 1.5)
	end
	if not at.look then
		local holding = hold and hold.what and not hold.what.pan
		if holding then
			for i = 1, 2 do
				table.insert(ops, { op = "line", x1 = l + cw * i / 3, y1 = t, x2 = l + cw * i / 3, y2 = t + ch, stroke = "#FFFFFF", width = 1, alpha = 0.5 })
				table.insert(ops, { op = "line", x1 = l, y1 = t + ch * i / 3, x2 = l + cw, y2 = t + ch * i / 3, stroke = "#FFFFFF", width = 1, alpha = 0.5 })
			end
		end
		local long = math.min(24, cw / 3, ch / 3)
		local rt, b = l + cw, t + ch
		for _, c in { { l, t, 1, 1 }, { rt, t, -1, 1 }, { l, b, 1, -1 }, { rt, b, -1, -1 } } do
			local cx, cy, sx, sy = c[1] - c[3] * 1.5, c[2] - c[4] * 1.5, c[3], c[4]
			pen({ op = "path", d = { "M", cx + sx * long, cy, "L", cx, cy, "L", cx, cy + sy * long } }, 5)
		end
		if cw >= 100 then
			for _, ey in { t - 1.5, b + 1.5 } do
				pen({ op = "line", x1 = l + cw / 2 - 14, y1 = ey, x2 = l + cw / 2 + 14, y2 = ey }, 5)
			end
		end
		if ch >= 100 then
			for _, ex in { l - 1.5, rt + 1.5 } do
				pen({ op = "line", x1 = ex, y1 = t + ch / 2 - 14, x2 = ex, y2 = t + ch / 2 + 14 }, 5)
			end
		end
	end
	-- The handles by the screen's sides are the crop's, not the system's back.
	local guard: { any } = {}
	if not at.look then
		for _, gx in { 0, view.w - 72 } do
			for _, gy in { t, t + ch / 2, t + ch } do
				table.insert(guard, { x = gx, y = math.clamp(gy - 33, 0, view.h - 66), w = 72, h = 66 })
			end
		end
	end
	local size = rounded(r)
	local words = tostring(size.w) .. " × " .. tostring(size.h) .. (if is_whole(size) then "" else " of " .. tostring(at.width) .. " × " .. tostring(at.height))
	if at.caption and at.caption ~= "" then
		words = at.caption
	end
	if y + h > view.h - 28 then
		-- (Come closer, the picture lies under the words.)
		local wide = utf8.len(words) * 8 + 24
		table.insert(ops, { op = "rect", x = (view.w - wide) / 2, y = view.h - 29, w = wide, h = 26, r = 13, fill = "#000000", alpha = 0.7 })
	end
	table.insert(ops, { op = "text", x = 0, y = view.h - 27, w = view.w, h = 22, text = words, color = "#E5E5EA", size = 14, align = "center", valign = "center" })
	return {
		type = "drawing", id = M.control(CANVAS), width = view.w, height = view.h, on_pointer = true, multi_touch = true, back_guard = guard,
		label = if at.data then (if at.caption ~= "" then at.caption .. ". " else "") .. "Pinch to come closer"
			elseif at.look then "The whole picture, with what was sent marked" else "Crop: drag the corners, the edges or the box; pinch to come closer",
		ops = ops,
	}
end

-- The screen, w by h points of clear space. left_handed puts Done under the
-- left thumb.
function M.sheet(w: number, h: number, left_handed: boolean?): any?
	if not at then
		return nil
	end
	w, h = math.max(200, math.floor(w)), math.max(240, math.floor(h))
	local ch = h - BAR
	if not view or view.w ~= w or view.h ~= ch then
		-- (Folded, opened or turned: the crop stands, laid out anew.)
		hold = nil
		fit(w, ch)
		if at.place then
			local scale, x, y = string.match(at.place, "^([%d.]+):([%d.%-]+):([%d.%-]+)$")
			local zoom, px, py = tonumber(scale), tonumber(x), tonumber(y)
			if zoom and px and py then
				local s0 = fitted()
				view.s = math.clamp(s0 * zoom, s0, math.max(s0, CLOSEST))
				view.x, view.y = w / 2 - px * view.s, ch / 2 - py * view.s
				settle()
				look_near()
			end
			at.place = nil
		end
	end
	local function button(id: string, title: string, main: boolean?): any
		return { type = "button", id = M.control(id), label = title, style = "plain", min_width = 88, min_height = 48, corner = 12,
			background = if main then "#0A84FF" else "#2C2C2E",
			content = { type = "text", text = title, color = "#FFFFFF", font = { size = 17, weight = if main then "bold" else "regular" }, align = "center", padding = { 12, 14 } } }
	end
	local row: { any } = if at.data
		then { button("crop.dismiss", "Close") }
		elseif at.look
		then { button("crop.dismiss", "Close"), button("crop.again", "Attach again", true) }
		else { button("crop.cancel", "Cancel"), button("crop.reset", "Reset"), button("crop.done", "Done", true) }
	if left_handed then
		local turned: { any } = {}
		for i = #row, 1, -1 do
			table.insert(turned, row[i])
		end
		row = turned
	end
	local bar: { any } = {}
	for i, b in row do
		if i > 1 then
			table.insert(bar, { type = "spacer" })
		end
		table.insert(bar, b)
	end
	return {
		id = M.SHEET, full_bleed = true, modal = true, width = w, height = h,
		node = {
			type = "vstack", spacing = 0, max_width = "infinity", max_height = "infinity", background = "#111113",
			children = {
				canvas(),
				{ type = "hstack", height = BAR, spacing = 0, align = "center", max_width = "infinity", padding = { 8, 20 }, children = bar },
			},
		},
	}
end

M.CANVAS = CANVAS
return M
