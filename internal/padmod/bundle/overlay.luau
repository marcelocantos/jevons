--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- System back closes the topmost transient layer first (owner,
-- 2026-12-13: back on the Fold closed the whole chat under the usage
-- charts). One rule for every layer: each module registers its layers
-- here once, at load, as a pair of functions (is it open, close it); this
-- module notices each one open and keeps them in the order they opened;
-- back closes the top one on the surface it was pressed on. Only when
-- nothing is open there does back go to the host, whose own default
-- closes the sheet or leaves the app.
--
-- Nothing has to remember to push or pop: a layer that closes by any
-- path (its X, a tap on its scrim, the chat closing under it) is simply
-- no longer open, and leaves the stack at the next sync. A layer whose
-- close does not close it is logged and passed over, so back never
-- sticks on it.
--
-- Surfaces. A layer lives on a sheet (by the sheet's id: "chat", "docs")
-- or on the canvas (nil). The host says which window back was pressed
-- in (ev.data.sheet), so a layer on the canvas never closes under the
-- chat.
--
-- Order. Layers sort by rank, then by when they opened: a modal layer
-- (the usage charts' scrim covers the whole chat) ranks above the inline
-- ones, whichever opened last. Layers that open in the same moment (a
-- topic reopened at the level of its tree it was left at) stack in the
-- order they were registered, so a nested layer registers after its
-- parent.
--
-- The host watches back only while something is open (host.watch): with
-- nothing to close, the platform keeps its own back, predictive animation
-- and all.

local M = {}

-- Ranks: a layer that covers the whole surface, and one inside it.
M.INLINE = 10
M.MODAL = 30

export type Layer = {
	id: string,
	surface: string?,
	rank: number?,
	-- Back takes it a step at a time (a tree, up one level): still open
	-- after a close is not a fault.
	deep: boolean?,
	open: () -> boolean,
	close: () -> (),
}

type Entry = { layer: Layer, index: number }

local registered: { Entry } = {}
local by_id: { [string]: Entry } = {}
-- id -> when it was seen to open (a counter), while open.
local opened: { [string]: number } = {}
-- id -> a layer whose close left it open: passed over until it shuts.
local stuck: { [string]: boolean } = {}
local clock = 0
-- Where the host reports back, and whether it can be watched (init);
-- whether it is being watched now (nil: not yet said, after a load).
local back_source: string? = nil
local can_watch = false
local watching: boolean? = nil

local function log(message: string)
	if host and host.log then
		host.log("overlay: " .. message)
	end
end

local function is_open(e: Entry): boolean
	local ok, yes = pcall(e.layer.open)
	if not ok then
		log(e.layer.id .. " open: " .. tostring(yes))
		return false
	end
	return yes == true
end

-- Registers a layer (again, by the same id, replaces it).
function M.layer(layer: Layer)
	local have = by_id[layer.id]
	if have then
		have.layer = layer
		return
	end
	local e = { layer = layer, index = #registered + 1 }
	table.insert(registered, e)
	by_id[layer.id] = e
end

-- How this host reports back: {source, watch}. Without it nothing is
-- watched (a test, or a host with no back of its own).
function M.init(config: any)
	back_source = if type(config) == "table" and type(config.source) == "string" then config.source else nil
	can_watch = type(config) == "table" and config.watch == true and back_source ~= nil
	watching = nil
	M.sync()
end

-- Notes what opened and what closed since the last call, and has the
-- host watch back only while something is open. Called after every event
-- and before every view.
function M.sync()
	local any = false
	for _, e in registered do
		local id = e.layer.id
		if is_open(e) then
			any = true
			if opened[id] == nil then
				clock += 1
				opened[id] = clock
			end
		else
			opened[id] = nil
			stuck[id] = nil
		end
	end
	if can_watch and watching ~= any then
		watching = any
		host.watch(back_source :: string, any)
	end
end

-- The open layers on a surface, the top first.
function M.stack(surface: string?): { string }
	M.sync()
	local list: { Entry } = {}
	for _, e in registered do
		if e.layer.surface == surface and opened[e.layer.id] ~= nil and not stuck[e.layer.id] then
			table.insert(list, e)
		end
	end
	table.sort(list, function(a: Entry, b: Entry): boolean
		local ra, rb = a.layer.rank or M.INLINE, b.layer.rank or M.INLINE
		if ra ~= rb then
			return ra > rb
		end
		local oa, ob = opened[a.layer.id] :: number, opened[b.layer.id] :: number
		if oa ~= ob then
			return oa > ob
		end
		return a.index > b.index
	end)
	local ids: { string } = {}
	for _, e in list do
		table.insert(ids, e.layer.id)
	end
	return ids
end

-- Back, pressed on a surface: closes its top layer. True when one closed
-- (back is taken); false when there is none, and the host's own back
-- goes ahead.
function M.back(surface: string?): boolean
	for _, id in M.stack(surface) do
		local e = by_id[id]
		local ok, err = pcall(e.layer.close)
		if not ok then
			log(id .. " close: " .. tostring(err))
			stuck[id] = true
		elseif not e.layer.deep and is_open(e) then
			log(id .. " stayed open after back closed it")
			stuck[id] = true
		else
			M.sync()
			return true
		end
	end
	M.sync()
	return false
end

-- app.on_system: back from the host, with the window it was pressed in.
function M.on_system(ev: any): boolean
	if back_source == nil or type(ev) ~= "table" or ev.source ~= back_source then
		return false
	end
	local data = if type(ev.data) == "table" then ev.data else {}
	local sheet = if type(data.sheet) == "string" and data.sheet ~= "" then data.sheet else nil
	return M.back(sheet)
end

return M
