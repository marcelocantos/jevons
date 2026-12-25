--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Images in an agent's reply, `![alt](src)` (docs/sqlpipe-model.md,
-- `reply_image`). The owner, 2026-12-22, on the Fold: "There are a couple
-- of extremely helpful images appearing in T3 Code. Why don't I see them
-- here?" The service reads each picture the newest replies name and writes
-- it, small enough for this screen, into the chat replica by its src as
-- written; this draws it there, in its place in the reply, and a tap opens
-- it whole (crop.luau, look). A picture that cannot be had is said, with
-- its alt text, never left out. Each is drawn or says why not: "loading" is
-- said only for a while (WAIT_SECONDS), since a row may never come.

local clock = require("clock")

local M = {}

-- The tallest a picture is drawn in a reply, in points: a tall screenshot
-- is narrowed rather than filling the screen.
local MOST_HEIGHT = 420
-- The caption under a picture is this much smaller than the text.
local CAPTION_SMALLER = 3
-- How long a picture may be on its way before the line says it did not
-- arrive. The service gives a web address 20 s, makes two pictures at a time
-- and then sync carries them; one that comes later is still drawn.
local WAIT_SECONDS = 60
-- Tap ids remembered before they are forgotten all at once.
local MOST_IDS = 400

-- The rows by src: {pk, at, hash, problem, width, height, full_width,
-- full_height, data}. data is read once per row as it changes; full only
-- when it is looked at.
local rows: { [string]: any } = {}
-- Goes up whenever a picture comes, changes or goes: what a reply was
-- drawn with is out of date.
local stamp = 0
-- Whether the service writes these rows at all (one from before has no
-- table, and the replica says so).
local present = true
-- What a tap id shows: {src, alt}.
local taps: { [string]: any } = {}
local tap_count = 0
-- When each picture still awaited was first drawn as coming, by src.
local awaited: { [string]: number } = {}
local overdue: { [string]: boolean } = {}

local function query(sql: string, args: { any }): { any }?
	local h: any = host
	if not h or not h.chat_query then
		return nil
	end
	local ok, got = pcall(h.chat_query, sql, args)
	if ok and type(got) == "table" then
		return got
	end
	return nil
end

-- Reads what the replica holds now. The chat does so once a build.
function M.refresh()
	local list = query("SELECT pk, src, hash, problem, width, height, full_width, full_height, at FROM reply_image", {})
	if list == nil then
		if present or next(rows) ~= nil then
			present = false
			rows = {}
			stamp += 1
		end
		return
	end
	if not present then
		present = true
		stamp += 1
	end
	local seen: { [string]: boolean } = {}
	for _, r in list do
		local src = if type(r.src) == "string" then r.src else ""
		seen[src] = true
		local had = rows[src]
		if not had or had.pk ~= r.pk or had.at ~= r.at then
			if type(r.hash) == "string" and r.hash ~= "" then
				local d = query("SELECT data FROM reply_image WHERE pk = ?", { r.pk })
				r.data = if d and d[1] and type(d[1].data) == "string" then d[1].data else nil
			end
			rows[src] = r
			stamp += 1
		end
	end
	for src in rows do
		if not seen[src] then
			rows[src] = nil
			stamp += 1
		end
	end
end

-- Whether src, which has no picture yet, is still to be waited for. The
-- first time it is asked, a redraw is set for when the wait ends.
local function waiting(src: string): boolean
	if overdue[src] then
		return false
	end
	local since = awaited[src]
	if since == nil then
		since = clock.uptime()
		awaited[src] = since
		local h: any = host
		if h and h.after and h.invalidate then
			h.after(WAIT_SECONDS, function()
				-- (Still the same wait: a row that came has ended it.)
				if awaited[src] == since then
					overdue[src] = true
					stamp += 1
					h.invalidate()
				end
			end)
		end
	end
	if clock.uptime() - (since :: number) >= WAIT_SECONDS then
		overdue[src] = true
		return false
	end
	return true
end

function M.stamp(): number
	return stamp
end

-- The src inside `(...)` as the service reads it (replyimages.go): the
-- address, without <> around it or a title after it.
function M.src_of(inside: string): string
	local s = string.match(inside, "^%s*(.-)%s*$") or ""
	local bracketed = string.match(s, "^<([^>]*)>")
	if bracketed then
		return (string.match(bracketed, "^%s*(.-)%s*$") or "")
	end
	return string.match(s, "^(%S+)") or ""
end

-- The next picture named in text at or after init: from, to, its alt text
-- and its address, or nil. The one reading of `![alt](src)`, the service's
-- too (replyimages.go).
function M.find(text: string, init: number?): (number?, number?, string?, string?)
	local from, open, alt = string.find(text, "!%[([^%]\n]*)%]%(", init or 1)
	if not from then
		return nil
	end
	local _, to, bracketed = string.find(text, "^%s*<([^>\n]*)>[^%)]*%)", (open :: number) + 1)
	if to then
		return from, to, alt, (string.match(bracketed, "^%s*(.-)%s*$"))
	end
	local _, close, inside = string.find(text, "^([^%)]*)%)", (open :: number) + 1)
	if not close then
		return nil
	end
	return from, close, alt, M.src_of(inside :: string)
end

-- Words in place of a picture in text that cannot hold one (a list item, a
-- heading, a table's cell, whose pictures are drawn under it): the alt
-- text, marked.
function M.in_words(text: string): string
	if not string.find(text, "![", 1, true) then
		return text
	end
	local out: { string } = {}
	local at = 1
	while true do
		local from, to, alt = M.find(text, at)
		if not from then
			break
		end
		table.insert(out, string.sub(text, at, from - 1) .. "🖼 " .. (if alt ~= "" then alt :: string else "image"))
		at = (to :: number) + 1
	end
	table.insert(out, string.sub(text, at))
	return table.concat(out)
end

-- What a tap id shows, or nil.
function M.tapped(id: string): any?
	return taps[id]
end

-- The picture to look at closely: {data, width, height, small, alt}, the
-- close look's copy where there is one. nil when it is not here.
function M.whole(src: string, alt: string): any?
	local r = rows[src]
	if not r or type(r.data) ~= "string" then
		return nil
	end
	local fw, fh = tonumber(r.full_width) or 0, tonumber(r.full_height) or 0
	if fw > 0 and fh > 0 then
		if r.full == nil then
			local d = query("SELECT full FROM reply_image WHERE pk = ?", { r.pk })
			r.full = if d and d[1] and type(d[1].full) == "string" and d[1].full ~= "" then d[1].full else false
		end
		if r.full then
			return { data = r.full, small = r.data, width = fw, height = fh, alt = alt }
		end
	end
	return { data = r.data, width = tonumber(r.width) or 1, height = tonumber(r.height) or 1, alt = alt }
end

-- The words of a list item or heading whose pictures are drawn under it:
-- without them, so nothing is named twice (the caption names each). One that
-- is only pictures keeps their names, so its row is not empty.
function M.beside(text: string): string
	if not string.find(text, "![", 1, true) then
		return text
	end
	local out: { string } = {}
	local at = 1
	while true do
		local from, to = M.find(text, at)
		if not from then
			break
		end
		table.insert(out, string.sub(text, at, from - 1))
		at = (to :: number) + 1
	end
	table.insert(out, string.sub(text, at))
	local words = string.gsub(string.gsub(table.concat(out), "  +", " "), "^%s*(.-)%s*$", "%1")
	return if words ~= "" then words else M.in_words(text)
end

-- A picture in a reply as a node, room points wide at most: the picture,
-- which a tap opens whole, and its alt text under it as its caption; or,
-- while it is coming or when it cannot be had, a line that says so.
function M.node(src: string, alt: string, id: string, o: any): any
	local room = math.max(80, (tonumber(o.room) or 300) - (tonumber(o.indent) or 0))
	local size = tonumber(o.size) or 16
	local r = rows[src]
	local name = if alt ~= "" then alt else "Image"
	local function line(words: string): any
		local node: any = { type = "text", id = id, text = "🖼 " .. name .. " — " .. words, color = o.quiet or "secondary", font = { size = size - CAPTION_SMALLER }, align = "leading", frame_align = "leading" }
		if (tonumber(o.indent) or 0) > 0 then
			node.padding = { 0, o.indent, 0, 0 }
		end
		return node
	end
	if src == "" then
		return line("image unavailable (no address)")
	end
	if not r and not present then
		return line("image unavailable (the service cannot send it)")
	end
	if r and type(r.problem) == "string" and r.problem ~= "" then
		awaited[src], overdue[src] = nil, nil
		return line("image unavailable (" .. r.problem .. ")")
	end
	if not r or type(r.data) ~= "string" or r.data == "" then
		return line(if waiting(src) then "loading the image…" else "image unavailable (it didn't arrive)")
	end
	awaited[src], overdue[src] = nil, nil
	if tap_count >= MOST_IDS then
		taps, tap_count = {}, 0
	end
	if not taps[id] then
		tap_count += 1
	end
	taps[id] = { src = src, alt = alt }
	local pw, ph = math.max(1, tonumber(r.width) or 1), math.max(1, tonumber(r.height) or 1)
	local w = math.min(room, pw)
	local h = w * ph / pw
	if h > MOST_HEIGHT then
		h = MOST_HEIGHT
		w = h * pw / ph
	end
	w, h = math.floor(w + 0.5), math.floor(h + 0.5)
	local children: { any } = {
		{
			type = "drawing",
			id = id,
			on_tap = true,
			label = name .. ". Tap to see it whole",
			width = w,
			height = h,
			corner = 8,
			clip = true,
			ops = { { op = "image", x = 0, y = 0, w = w, h = h, fit = "stretch", r = 8, data = r.data } },
		},
	}
	if alt ~= "" then
		table.insert(children, { type = "text", text = alt, color = "secondary", font = { size = size - CAPTION_SMALLER }, align = "leading", frame_align = "leading", max_width = w })
	end
	local node: any = { type = "vstack", align = "leading", frame_align = "leading", spacing = 4, children = children }
	if (tonumber(o.indent) or 0) > 0 then
		node.padding = { 0, o.indent, 0, 0 }
	end
	return node
end

return M
