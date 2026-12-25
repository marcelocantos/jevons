--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- A topic's drawings (docs/design/topic-drawings.md). The owner, 2026-12-25:
-- "Create pages in Otherapp, probably topics are the right thing to
-- associate them with ... and then be able to point me across so that I can
-- fiddle with the drawings ... and then come back and talk to you about it."
--
-- Which Otherapp documents a topic has is a fact the service writes into
-- the chat replica (`topic_drawing`: topic, doc, title, ord). This reads it,
-- puts Otherapp's mark in the corner of the topic's card, and makes `drawing/<topic>` a
-- place a reply can link to (deeplink.luau). A tap opens the Otherapp app
-- on this device at that document, by `otherapp://doc/<id>`; the address
-- is built here from the document's id, and nothing else of a row is opened.
-- Otherapp shows its own way back (`jevons://topic/<id>`, inbound.luau).
--
-- A document that belongs to no topic has the app-link form instead,
-- app:otherapp/doc/<id> (applink.luau), registered at the end of this file.
--
-- Opening another app is the owner's tap: an agent's pad_open is refused.

local deeplink = require("deeplink")
local S = require("state")
local topics = require("topics")

local M = {}

local OPEN_ACTION = "drawings.open"
local GLYPH = "✏️"

-- Drawings by topic id, in the order the service gave: {doc, title}.
local rows: { [string]: { any } } = {}
-- What the mark on a topic's card opens, as last drawn: a topic's only document.
local bound: { [string]: string? } = {}

-- Otherapp's own mark, from its app icon (assets/icon/otherapp.svg and
-- otherapp-dark.svg in its repository): a hand-drawn ink ring round a ruled
-- square, on the icon's 1024-point square, without the paper behind it. The
-- ring is the icon's outline with the points that move it by under two of
-- those 1024 left out. Shapes, so it is sharp at any density.
local RING = {
	"M",219,408, "L",250,365, "L",286,328, "L",325,299, "L",373,272, "L",412,256, "L",455,245, "L",499,239,
	"L",543,239, "L",593,246, "L",637,260, "L",679,279, "L",717,304, "L",753,337, "L",781,371, "L",801,407,
	"L",816,449, "L",824,490, "L",824,528, "L",816,574, "L",803,611, "L",782,650, "L",759,681, "L",727,714,
	"L",690,742, "L",649,766, "L",606,785, "L",560,799, "L",505,808, "L",460,810, "L",412,806, "L",365,795,
	"L",322,781, "L",286,763, "L",254,742, "L",224,714, "L",198,682, "L",178,650, "L",163,615, "L",151,575,
	"L",145,533, "L",145,498, "L",151,451, "L",160,412, "L",175,374, "L",194,338, "L",218,303, "L",255,262,
	"L",295,229, "L",293,227, "L",282,235, "L",249,263, "L",212,304, "L",185,342, "L",161,386, "L",145,429,
	"L",134,473, "L",129,517, "L",130,558, "L",137,602, "L",150,645, "L",167,682, "L",191,720, "L",221,755,
	"L",252,783, "L",290,809, "L",331,831, "L",392,850, "L",463,859, "L",534,857, "L",604,844, "L",674,818,
	"L",732,785, "L",788,740, "L",832,689, "L",865,630, "L",885,562, "L",889,530, "L",890,488, "L",878,424,
	"L",852,361, "L",833,331, "L",808,300, "L",755,253, "L",691,216, "L",654,201, "L",616,191, "L",542,182,
	"L",502,183, "L",459,189, "L",386,211, "L",330,241, "L",297,269, "L",267,299, "L",242,333, "L",218,375,
	"L",207,406, "L",212,411, "L",218,409, "Z"
}
local INK = { light = { ring = "#1A1A1A", square = "#2560D0" }, dark = { ring = "#ECEFF4", square = "#7FB0FF" } }
-- The mark's box on that square, and how wide it is drawn.
local MARK_X, MARK_Y, MARK_W, MARK_H = 129, 182, 761, 678
local MARK_WIDTH = 26
-- What a finger can hit, the mark in the middle of it.
local TOUCH = 48
-- Raised when the mark's drawing changes: an Android host compares trees
-- without their drawing ops (icons.luau, ARTWORK_VERSION).
local ARTWORK = 1

-- The mark, as large as its touch target: a host takes a touch where the
-- button's content is, not where its frame is.
local function mark(night: boolean): any
	local ink = if night then INK.dark else INK.light
	local scale = MARK_WIDTH / MARK_W
	return {
		type = "drawing",
		width = TOUCH,
		height = TOUCH,
		artwork = "otherapp/" .. (if night then "dark" else "light") .. "/" .. tostring(ARTWORK),
		ops = { {
			op = "group",
			translate = { x = TOUCH / 2 - (MARK_X + MARK_W / 2) * scale, y = TOUCH / 2 - (MARK_Y + MARK_H / 2) * scale },
			scale = scale,
			ops = {
				{ op = "rect", x = 332, y = 332, w = 360, h = 360, r = 60, stroke = ink.square, width = 60, join = "round" },
				{ op = "path", d = RING, fill = ink.ring },
			},
		} },
	}
end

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

-- An Otherapp document id, as the service writes it: nothing that could
-- make the address name anything but a document.
local function is_doc(id: any): boolean
	return type(id) == "string" and #id <= 128 and string.find(id, "^%w[%w_%.%-]*$") ~= nil
end

-- Reads what the replica holds now. A replica from a service before this
-- one has no table, and no drawings.
function M.refresh()
	local list = query("SELECT topic, doc, title FROM topic_drawing ORDER BY topic, ord, pk", {})
	local next_rows: { [string]: { any } } = {}
	for _, r in list or {} do
		if type(r.topic) == "string" and is_doc(r.doc) then
			local of = next_rows[r.topic]
			if not of then
				of = {}
				next_rows[r.topic] = of
			end
			table.insert(of, { doc = r.doc, title = if type(r.title) == "string" then r.title else "" })
		end
	end
	rows = next_rows
end

-- A topic's drawings: {doc, title}, none as an empty list.
function M.of(topic_id: string): { any }
	return rows[topic_id] or {}
end

function M.address(doc: string): string
	return "otherapp://doc/" .. doc
end

-- Opens a document in Otherapp on this device. toast(text, is_error) says
-- why when it did not.
function M.open(doc: string, toast: (string, boolean?) -> ()): boolean
	if not is_doc(doc) then
		return false
	end
	local h: any = host
	if h.open == nil then
		toast("Update the app to open drawings", true)
		return false
	end
	h.open(M.address(doc), function(res: any)
		if type(res) == "table" and res.error ~= nil then
			toast("Otherapp did not open. Is it installed on this device?", true)
			if h.invalidate then
				h.invalidate()
			end
		end
	end)
	return true
end

-- What tells one of several drawings from the others: its title, else its
-- place in the list.
local function words(list: { any }, i: number): string
	local title = list[i].title
	return if title ~= "" then title else "Drawing " .. tostring(i)
end

-- What the corner of a topic's card shows for its drawings: Otherapp's
-- bare mark, or nil for a topic with none. The owner, 2026-12-25, of the
-- button this was: "A big button taking up the full screen eats up valuable
-- real estate ... maybe just the Otherapp icon bare. Somewhere in a corner.
-- Out of the way." It is one mark however many there are: a mark each would
-- be the same picture side by side, with nothing to say which is which. With
-- several a tap lists them by title. night: the card is dark.
function M.card_corner(topic: any, night: boolean): any?
	M.refresh()
	local list = M.of(topic.id)
	if #list == 0 then
		return nil
	end
	local options: { any } = {}
	for i, d in list do
		-- The document itself, so that a list left up while the record changes
		-- opens what it says. (Android sends back an option's id, iOS its value.)
		options[i] = { id = d.doc, value = d.doc, title = words(list, i) }
	end
	bound[topic.id] = if #list == 1 then list[1].doc else nil
	return {
		type = if #list == 1 then "button" else "menu",
		id = OPEN_ACTION .. "." .. topic.id,
		label = if #list == 1 then "Open drawing" else "Open a drawing",
		content = mark(night),
		options = if #list > 1 then options else nil,
		style = "plain",
		width = TOUCH,
		height = TOUCH,
		padding = 0,
	}
end

-- A widget fired. True when it was a card's mark; value is the document
-- chosen of several. It opens what was shown, and only while the topic still
-- has it.
function M.action(id: string, value: any): boolean
	local prefix = OPEN_ACTION .. "."
	if string.sub(id, 1, #prefix) ~= prefix then
		return false
	end
	local topic_id = string.sub(id, #prefix + 1)
	local doc = if type(value) == "string" and value ~= "" then value else bound[topic_id]
	-- Read again: the topic's drawings may have changed since the card was drawn.
	M.refresh()
	for _, d in M.of(topic_id) do
		if d.doc == doc then
			M.open(d.doc, S.show_toast)
			return true
		end
	end
	S.show_toast("That drawing is no longer on this topic.")
	return true
end

-- `drawing/<topic>`: the topic by its id or its chip's words, as a topic
-- link names it; `drawing/<topic>/<n>` the nth of several.
local function place(rest: string, by: string): any?
	local ref, nth = rest, 1
	local head, n = string.match(rest, "^(.+)/(%d+)$")
	if head and not topics.named(rest) then
		ref, nth = head, tonumber(n) :: number
	end
	local topic = topics.named(ref)
	if not topic then
		return nil
	end
	M.refresh()
	local list = M.of(topic.id)
	local d = list[nth]
	if not d then
		return nil
	end
	local label = "Drawing: " .. topic.text
	if #list > 1 then
		label ..= if d.title ~= "" then " (" .. d.title .. ")" else " (" .. tostring(nth) .. ")"
	end
	return {
		glyph = GLYPH,
		label = label,
		address = "drawing/" .. topic.id .. (if nth > 1 then "/" .. tostring(nth) else ""),
		refuse = if by == "agent" then "A drawing opens in another app, on the owner’s tap. Write the link in a reply." else nil,
		act = function(): (boolean, string?)
			return M.open(d.doc, S.show_toast), nil
		end,
	}
end

deeplink.kind("drawing", place)
topics.card_corner = M.card_corner

-- Any Otherapp document, as a link of the form every other app's has
-- (applink.luau): app:otherapp/doc/<id>, on a card or in a reply. It has
-- no place on the web, so where the app does not take it the pad says so.
local has_apps, applink = pcall(require, "applink")
if has_apps and type(applink) == "table" and applink.register then
	applink.register("otherapp", {
		name = "Otherapp",
		plan = function(kind: string, id: string, _account: string?, _platform: string): any?
			if kind ~= "doc" or not is_doc(id) then
				return nil
			end
			return { native = M.address(id) }
		end,
	})
end

return M
