--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- A topic's picture (docs/sqlpipe-model.md, `topic_art`). The owner,
-- 2026-12-23: "Each brand-new topic that's never been seen before, based on
-- the title: if that title has never been seen before, hand it to a model to
-- render a creative visualization of it." The Mac draws it from the title,
-- the first time that title is seen, and writes it into the chat replica by
-- topic id; this reads it there. A topic with no row (being drawn, or the
-- drawing failed) shows its colour and symbol as before: nothing here waits
-- for a picture or says one is missing.

local M = {}

-- Rows by topic id: {pk, at, title_hash, width, height, data}. data is read
-- once per row as it changes.
local rows: { [string]: any } = {}
-- Goes up whenever a picture comes, changes or goes.
local stamp = 0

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

-- Reads what the replica holds now: once a build of an open card.
-- A replica from a service before this one has no table, and no pictures.
function M.refresh()
	local list = query("SELECT pk, topic_id, title_hash, width, height, at FROM topic_art", {})
	if list == nil then
		if next(rows) ~= nil then
			rows = {}
			stamp += 1
		end
		return
	end
	local seen: { [string]: boolean } = {}
	for _, r in list do
		local id = if type(r.topic_id) == "string" then r.topic_id else ""
		seen[id] = true
		local had = rows[id]
		if not had or had.pk ~= r.pk or had.at ~= r.at or had.title_hash ~= r.title_hash then
			local d = query("SELECT data FROM topic_art WHERE pk = ?", { r.pk })
			r.data = if d and d[1] and type(d[1].data) == "string" and d[1].data ~= "" then d[1].data else nil
			rows[id] = r
			stamp += 1
		end
	end
	for id in rows do
		if not seen[id] then
			rows[id] = nil
			stamp += 1
		end
	end
end

function M.stamp(): number
	return stamp
end

-- The topic's picture, {data, width, height, hash}, or nil when it has none.
function M.picture(topic_id: string): any?
	local r = rows[topic_id]
	if not r or type(r.data) ~= "string" then
		return nil
	end
	return { data = r.data, width = tonumber(r.width) or 1, height = tonumber(r.height) or 1, hash = r.title_hash }
end

-- The picture as a node size points square with rounded corners, or nil.
-- mark, when given, is a node drawn in a ring on its bottom-right corner
-- (the topic's state, so the picture never hides it).
function M.node(topic_id: string, size: number, label: string, mark: any?, ring: string?): any?
	local pic = M.picture(topic_id)
	if not pic then
		return nil
	end
	local corner = math.floor(size * 0.18 + 0.5)
	local image = {
		type = "drawing",
		width = size,
		height = size,
		corner = corner,
		clip = true,
		label = label,
		ops = { { op = "image", x = 0, y = 0, w = size, h = size, fit = "stretch", r = corner, data = pic.data } },
	}
	if not mark then
		return image
	end
	local m = math.floor(size * 0.42 + 0.5)
	return {
		type = "zstack",
		width = size,
		height = size,
		align = "bottomTrailing",
		children = {
			image,
			{ type = "zstack", width = m, height = m, corner = m / 2, background = ring or "#FFFFFF", children = { mark } },
		},
	}
end

return M
