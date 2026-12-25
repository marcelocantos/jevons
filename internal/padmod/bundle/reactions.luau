--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- A long press on an assistant message keeps the system's own text
-- selection and, at the same time, shows a transient rail of recent
-- emoji. The rail is never on screen at rest, after a tap, during an
-- ordinary selection or while the transcript is merely scrolling.
--
-- The finger that opened it is one gesture. Its lift is not a new
-- interaction: the rail stays. Any later interaction that is not a tap
-- on the rail or the picker dismisses the rail and still does that
-- interaction (a selection handle, Copy, typing, scrolling, a tap
-- elsewhere, navigation).
--
-- Both hosts keep the rail and the picker as identified vertical scrolls
-- that are always in the tree. Opening one only changes their children,
-- height and opacity, which the hosts apply on the views already there.
-- Inserting them when the finger goes down would rebuild the message and
-- drop the selection. Luau decides when they show. The hosts only report
-- the long press without taking the selection, and later pointer, scroll
-- and clipboard events without taking those either.
--
-- A reaction is one emoji on the message's own id, and the recent emoji
-- are the owner's preference. Both are facts on sqlpipe, the same on every
-- device (docs/sqlpipe-model.md). Nothing is sent to the thread.

local clock = require("clock")
local facts = require("facts")
local overlay = require("overlay")

local M = {}
local chrome = require("theme")

local PRESS = "chat.react.press/"
local LONG = ".long_press"
local MORE = "chat.react.more"
-- Under the emoji, apart from them: the reply, or what is selected in it,
-- quoted into the draft (the owner, 2026-12-24: "a little quotation mark
-- button underneath the list of emojis").
local QUOTE = "chat.react.quote"
local QUOTE_GAP = 12
local SEARCH = "chat.react.search"
local STRIP = "chat.react.strip"
local PICKER = "chat.react.picker"
local TOUCH = 48
local STRIP_WIDTH = 56
local ROW = 52
local MRU_CAP = 6
local PICKER_SHARE = 0.72
local PICKER_FALLBACK = 480

-- Shown until the owner picks one. Not written to the device until then,
-- so a glance at the rail does not invent a history.
local SEED = { "👍", "❤️", "😂", "🎉", "🤔", "👀" }

local CATALOG: { { name: string, items: { { string } } } } = {
	{
		name = "Smileys",
		items = {
			{ "😀", "grinning" }, { "😃", "smiling" }, { "😄", "happy" }, { "😁", "beaming" },
			{ "😆", "laughing" }, { "😅", "sweat smile" }, { "🤣", "rolling laugh" }, { "😂", "joy" },
			{ "🙂", "slight smile" }, { "😉", "wink" }, { "😊", "blush" }, { "😇", "halo" },
			{ "🥰", "love face" }, { "😍", "heart eyes" }, { "🤩", "star eyes" }, { "😘", "kiss" },
		},
	},
	{
		name = "Gestures",
		items = {
			{ "👍", "thumbs up" }, { "👎", "thumbs down" }, { "👏", "clapping" }, { "🙌", "raising hands" },
			{ "👌", "ok hand" }, { "✌️", "victory" }, { "🤞", "crossed fingers" }, { "🤝", "handshake" },
			{ "🙏", "thanks" }, { "💪", "strong" }, { "👋", "wave" }, { "✋", "raised hand" },
			{ "🫶", "heart hands" }, { "👊", "fist" }, { "🫡", "salute" }, { "🤷", "shrug" },
		},
	},
	{
		name = "Hearts",
		items = {
			{ "❤️", "red heart" }, { "🧡", "orange heart" }, { "💛", "yellow heart" }, { "💚", "green heart" },
			{ "💙", "blue heart" }, { "💜", "purple heart" }, { "🖤", "black heart" }, { "🤍", "white heart" },
			{ "💔", "broken heart" }, { "❣️", "heart exclamation" }, { "💕", "two hearts" }, { "💞", "revolving hearts" },
			{ "💓", "beating heart" }, { "💗", "growing heart" }, { "💖", "sparkling heart" }, { "💘", "heart arrow" },
		},
	},
	{
		name = "Celebrate",
		items = {
			{ "🎉", "party" }, { "🎊", "confetti" }, { "🥳", "party face" }, { "🎂", "cake" },
			{ "🎁", "gift" }, { "🏆", "trophy" }, { "🥇", "first place" }, { "⭐", "star" },
			{ "🌟", "glowing star" }, { "✨", "sparkles" }, { "🔥", "fire" }, { "💯", "hundred" },
			{ "🚀", "rocket" }, { "🎯", "bullseye" }, { "🎈", "balloon" }, { "🍾", "bottle" },
		},
	},
	{
		name = "Faces",
		items = {
			{ "🤔", "thinking" }, { "😐", "neutral" }, { "😑", "expressionless" }, { "😶", "no mouth" },
			{ "🙄", "eye roll" }, { "😏", "smirk" }, { "😣", "persevere" }, { "😥", "sad but relieved" },
			{ "😮", "open mouth" }, { "😯", "hushed" }, { "😲", "astonished" }, { "😳", "flushed" },
			{ "🥺", "pleading" }, { "😢", "crying" }, { "😭", "sobbing" }, { "😤", "triumph" },
		},
	},
	{
		name = "Things",
		items = {
			{ "👀", "eyes" }, { "💬", "speech" }, { "💭", "thought" }, { "📌", "pin" },
			{ "📎", "paperclip" }, { "📝", "note" }, { "✅", "check" }, { "❌", "cross" },
			{ "⚠️", "warning" }, { "💡", "idea" }, { "🔑", "key" }, { "🔒", "locked" },
			{ "🔓", "unlocked" }, { "📱", "phone" }, { "💻", "laptop" }, { "🧠", "brain" },
		},
	},
	{
		name = "Nature",
		items = {
			{ "☀️", "sun" }, { "🌙", "moon" }, { "🌈", "rainbow" }, { "☁️", "cloud" },
			{ "❄️", "snow" }, { "⚡", "lightning" }, { "🌊", "wave" }, { "🌸", "blossom" },
			{ "🍀", "clover" }, { "🌻", "sunflower" }, { "🍎", "apple" }, { "🍕", "pizza" },
			{ "☕", "coffee" }, { "🐶", "dog" }, { "🐱", "cat" }, { "🐝", "bee" },
		},
	},
	{
		name = "Marks",
		items = {
			{ "❓", "question" }, { "❗", "exclamation" }, { "💤", "sleep" }, { "🎵", "music" },
			{ "🔔", "bell" }, { "🏁", "chequered flag" }, { "🟢", "green circle" }, { "🔴", "red circle" },
			{ "🟡", "yellow circle" }, { "🆗", "ok button" }, { "🆒", "cool" }, { "🆕", "new" },
			{ "⬆️", "up arrow" }, { "⬇️", "down arrow" }, { "🔁", "repeat" }, { "💬", "speech balloon" },
		},
	},
}

type Item = { emoji: string, name: string, token: string, category: string }

local items: { Item } = {}
local by_token: { [string]: Item } = {}
local by_emoji: { [string]: Item } = {}

local function token_of(emoji: string): string
	local parts: { string } = {}
	for _, cp in utf8.codes(emoji) do
		table.insert(parts, string.format("%x", cp))
	end
	return table.concat(parts, "-")
end

for _, category in CATALOG do
	for _, pair in category.items do
		local emoji, name = pair[1], pair[2]
		local token = token_of(emoji)
		-- The same glyph can sit in two groups. The first one names it.
		if by_token[token] == nil then
			local item = { emoji = emoji, name = name, token = token, category = category.name }
			table.insert(items, item)
			by_token[token] = item
			by_emoji[emoji] = item
		end
	end
end

-- "strip" or "picker" while the owner has the controls, else nil.
local mode: string? = nil
local target: string? = nil
local thread: any = nil
-- The gesture that opened the rail. Its own later events are the press
-- letting go, not a new interaction.
local hold = false
local hold_gesture = 0
local query = ""
local watching = false
-- One read of the reaction rows per sheet. The mark and the rail share it.
local fresh = false
local by_id: { [string]: string } = {}
local used: { [string]: number } = {}
-- How many selectable texts each reply was drawn in (stamp), by its id: where
-- a selection in it can be.
local stamped: { [string]: number } = {}
-- Why the rail last closed, so a tap that arrives after it says so.
local closed_by = "never opened"

-- What the owner's touch on a reaction did, or why it did nothing, as a
-- line in the pad's log that the service relays to its own (padvoice.go).
-- A tap that changes nothing on screen must still leave this trace: the
-- owner's "I tapped the emoji and it didn't appear" (19 Dec) had none.
-- Metadata for the Mac, never shown to the owner.
local LOG = "client.reaction"
local function trace(what: string, detail: { [string]: any }?)
	local h: any = host
	if h.event then
		pcall(h.event, LOG, "reaction: " .. what, detail or {})
	end
end

-- Takes rows into the maps, the later of two for one message standing, and
-- returns the latest time among them. own: the rows are this device's, taken
-- after the service's, and one as late as the service's stands (the service's
-- row of this device's own reaction carries the same time).
local function apply_reaction(into: { [string]: string }, times: { [string]: number }, rows: any, own: boolean): number
	local top = 0
	if type(rows) ~= "table" then
		return top
	end
	for _, row in rows do
		if type(row) == "table" and type(row.message_id) == "string" and type(row.emoji) == "string" then
			local at = tonumber(row.at) or 0
			if at > top then
				top = at
			end
			local have = times[row.message_id]
			if have == nil or at > have or (own and at == have) then
				into[row.message_id] = row.emoji
				times[row.message_id] = at
			end
		end
	end
	return top
end

local function apply_use(into: { [string]: number }, rows: any): number
	local top = 0
	if type(rows) ~= "table" then
		return top
	end
	for _, row in rows do
		if type(row) == "table" and type(row.emoji) == "string" and row.emoji ~= "" then
			local at = tonumber(row.used_at) or 0
			if at > top then
				top = at
			end
			local have = into[row.emoji]
			if have == nil or at > have then
				into[row.emoji] = at
			end
		end
	end
	return top
end

-- The chat replica's copy of the same facts. A missing table or a host
-- without the replica is no rows, the same as a device that has not heard
-- the other pad yet.
local function chat_rows(sql: string): any
	local h: any = host
	if not h.chat_query then
		return nil
	end
	local ok, rows = pcall(h.chat_query, sql, {})
	if ok then
		return rows
	end
	return nil
end

-- The service's rows are read first and their times heard (clock.heard), so
-- that this device's own are judged against them: one of its own dated ahead
-- of what it can vouch for is dated again, as a reaction made now, and kept
-- (facts.settle), and the latest of the rest is kept as a time the next
-- reaction here is later than (clock.kept).
local STRAYS = { { "reaction", "at" }, { "emoji_use", "used_at" } }
local function refresh()
	local next_by: { [string]: string } = {}
	local next_at: { [string]: number } = {}
	local next_used: { [string]: number } = {}
	clock.replicated("reaction", apply_reaction(next_by, next_at, chat_rows("SELECT message_id, emoji, at FROM message_reaction"), false))
	clock.replicated("emoji", apply_use(next_used, chat_rows("SELECT emoji, used_at FROM emoji_choice")))
	facts.settle("reaction", STRAYS)
	clock.kept(apply_reaction(next_by, next_at, facts.query("SELECT message_id, emoji, at FROM reaction", {}), true))
	clock.kept(apply_use(next_used, facts.query("SELECT emoji, used_at FROM emoji_use", {})))
	by_id = next_by
	used = next_used
	fresh = true
end

local function ensure()
	if not fresh then
		refresh()
	end
end

-- The rail: uses, most recent first, and the seed fills a short list.
-- The seed is not written. A device with no uses shows the seed alone.
local function displayed(): { string }
	ensure()
	local ranked: { { emoji: string, at: number } } = {}
	for emoji, at in used do
		if by_emoji[emoji] ~= nil then
			table.insert(ranked, { emoji = emoji, at = at })
		end
	end
	table.sort(ranked, function(a, b): boolean
		if a.at ~= b.at then
			return a.at > b.at
		end
		return a.emoji < b.emoji
	end)
	local out: { string } = {}
	local seen: { [string]: boolean } = {}
	for _, row in ranked do
		if #out >= MRU_CAP then
			break
		end
		table.insert(out, row.emoji)
		seen[row.emoji] = true
	end
	if #out == 0 then
		return SEED
	end
	for _, emoji in SEED do
		if not seen[emoji] and #out < MRU_CAP then
			table.insert(out, emoji)
			seen[emoji] = true
		end
	end
	return out
end

-- True when the row is written. A write that fails says why, to the owner
-- and in the log; one that changes no row (a newer reaction is already
-- there) is not an applied one.
local function write_reaction(id: string, emoji: string): boolean
	-- A row dated ahead when the clock was fast, if the clock has been put
	-- back since this device's rows were last looked at, is dated again
	-- first: left, it would be the newer one, and this reaction not applied.
	facts.settle("reaction", STRAYS)
	local at = facts.choice_ms()
	local ok, n = facts.exec(
		"INSERT INTO reaction (message_id, emoji, at) VALUES (?, ?, ?) ON CONFLICT(message_id) DO UPDATE SET emoji = excluded.emoji, at = excluded.at WHERE excluded.at >= reaction.at",
		{ id, emoji, at }
	)
	if not ok then
		trace("could not keep the reaction: " .. tostring(n), { message = id, emoji = emoji })
		require("state").show_toast("Could not save your reaction. Try again.", true)
		return false
	end
	if tonumber(n) == 0 then
		trace("reaction not applied: a newer one is already there", { message = id, emoji = emoji })
		return false
	end
	return true
end

local function write_use(emoji: string)
	facts.settle("reaction", STRAYS)
	local at = facts.choice_ms()
	local ok, why = facts.exec(
		"INSERT INTO emoji_use (emoji, used_at) VALUES (?, ?) ON CONFLICT(emoji) DO UPDATE SET used_at = excluded.used_at WHERE excluded.used_at >= emoji_use.used_at",
		{ emoji, at }
	)
	if not ok then
		trace("could not keep the recent emoji: " .. tostring(why), { emoji = emoji })
	end
end

local function watch(on: boolean)
	if watching == on then
		return
	end
	watching = on
	if host.watch then
		host.watch("pointer", on)
		host.watch("clipboard", on)
	end
end

local function dismiss(reason: string)
	if mode == nil then
		return
	end
	closed_by = reason
	if reason ~= "reaction" then
		trace("rail closed: " .. reason, { message = target })
	end
	mode = nil
	target = nil
	thread = nil
	hold = false
	hold_gesture = 0
	query = ""
	watch(false)
end

function M.dismiss(reason: string)
	dismiss(reason)
end

local function showing(c: any, id: string?): boolean
	if type(c) ~= "table" or type(c.messages) ~= "table" or type(id) ~= "string" then
		return false
	end
	for _, m in c.messages do
		if m.id == id and m.from == "agent" then
			return true
		end
	end
	return false
end

function M.reconcile(c: any)
	-- The sheet is built after this, marks included, so the next read is new.
	fresh = false
	if mode == nil then
		return
	end
	local now = if type(c) == "table" then c.thread_id else nil
	if now ~= thread or not showing(c, target) then
		dismiss("context")
	end
end

-- An id the message can be remembered by. A slash would be read as the
-- boundary between the message and the text node.
function M.reactable(id: any): boolean
	return type(id) == "string" and id ~= "" and string.find(id, "/", 1, true) == nil
end

local function walk(node: any, prefix: string, n: number): number
	if type(node) ~= "table" then
		return n
	end
	if node.selectable == true and node.on_tap ~= true and node.on_long_press ~= true and type(node.id) ~= "string" then
		n += 1
		node.id = prefix .. "/" .. tostring(n)
		node.selection_press = true
	end
	if type(node.children) == "table" then
		for _, child in node.children do
			n = walk(child, prefix, n)
		end
	end
	if type(node.content) == "table" then
		n = walk(node.content, prefix, n)
	end
	return n
end

function M.stamp(nodes: any, message_id: string)
	if type(nodes) ~= "table" or not M.reactable(message_id) then
		return
	end
	local n = 0
	for _, node in nodes do
		n = walk(node, PRESS .. message_id, n)
	end
	stamped[message_id] = n
end

function M.mark(id: string): any?
	if not M.reactable(id) then
		return nil
	end
	ensure()
	local emoji = by_id[id]
	if type(emoji) ~= "string" or emoji == "" then
		return nil
	end
	local name = if by_emoji[emoji] then by_emoji[emoji].name else "Reaction"
	return {
		type = "text",
		id = "chat.react.mark/" .. id,
		text = emoji,
		label = name,
		selectable = false,
		font = { size = 22 },
	}
end

local function current_emoji(): string?
	if target == nil then
		return nil
	end
	ensure()
	local emoji = by_id[target]
	if type(emoji) ~= "string" or emoji == "" then
		return nil
	end
	return emoji
end

local function emoji_button(id: string, item: Item): any
	local current = current_emoji()
	return {
		type = "button",
		id = id,
		style = "plain",
		label = item.name,
		min_width = TOUCH,
		min_height = TOUCH,
		content = { type = "text", text = item.emoji, font = { size = 26 } },
		border = if item.emoji == current then { color = "accent", width = 2 } else nil,
	}
end

local function columns_for(across: number): number
	if across <= 0 then
		return 6
	end
	return math.max(4, math.min(8, math.floor(across / STRIP_WIDTH)))
end

local function rows_of(list: { Item }, prefix: string, columns: number): { any }
	local out: { any } = {}
	local row: any = nil
	for index, item in list do
		if (index - 1) % columns == 0 then
			row = { type = "hstack", spacing = 4, children = {} }
			table.insert(out, row)
		end
		table.insert(row.children, emoji_button(prefix .. item.token, item))
	end
	return out
end

local function matches(needle: string): { Item }
	local found: { Item } = {}
	for _, item in items do
		if string.find(item.name, needle, 1, true) or item.emoji == query then
			table.insert(found, item)
		end
	end
	return found
end

local function strip_node(): any
	local open = mode == "strip"
	local children: { any } = {}
	if open then
		for _, emoji in displayed() do
			local item = by_emoji[emoji]
			if item then
				table.insert(children, emoji_button("chat.react.use/" .. item.token, item))
			end
		end
		table.insert(children, {
			type = "button",
			id = MORE,
			style = "plain",
			label = "All emoji",
			min_width = TOUCH,
			min_height = TOUCH,
			content = { type = "text", text = "😀", font = { size = 26 } },
		})
	end
	local rows = #children
	if open then
		-- (A gap, so a reach for the last emoji does not quote.)
		table.insert(children, { type = "vstack", height = QUOTE_GAP, children = {} })
		table.insert(children, {
			type = "button",
			id = QUOTE,
			style = "plain",
			label = "Quote in your message",
			min_width = TOUCH,
			min_height = TOUCH,
			content = { type = "text", text = "\u{201C}", font = { size = 34, weight = "bold" } },
		})
		rows += 1
	end
	return {
		type = "scroll",
		id = STRIP,
		axis = "vertical",
		width = STRIP_WIDTH,
		height = if open then rows * ROW + QUOTE_GAP else 0,
		opacity = if open then 1 else 0,
		frame_align = "topTrailing",
		hide_indicators = true,
		spacing = 4,
		padding = 4,
		background = "secondary_background",
		border = chrome.panel_edge(require("state").appearance),
		corner = 16,
		children = children,
	}
end

local function picker_node(across: number, screen_height: number): any
	local open = mode == "picker"
	local children: { any } = {}
	if open then
		table.insert(children, {
			type = "text_field",
			id = SEARCH,
			value = query,
			placeholder = "Search emoji",
			label = "Search emoji",
			events = true,
			max_width = "infinity",
		})
		local columns = columns_for(across)
		local needle = string.lower(query)
		if needle ~= "" then
			local found = matches(needle)
			if #found == 0 then
				table.insert(children, {
					type = "text",
					text = "No emoji matches that.",
					color = "secondary",
					font = { size = 15 },
				})
			else
				for _, row in rows_of(found, "chat.react.choice/", columns) do
					table.insert(children, row)
				end
			end
		else
			for _, category in CATALOG do
				table.insert(children, {
					type = "text",
					text = category.name,
					color = "secondary",
					font = { size = 13, weight = "bold" },
				})
				local group: { Item } = {}
				for _, pair in category.items do
					local item = by_emoji[pair[1]]
					if item and item.category == category.name then
						table.insert(group, item)
					end
				end
				for _, row in rows_of(group, "chat.react.choice/", columns) do
					table.insert(children, row)
				end
			end
		end
	end
	local height = math.floor(screen_height * PICKER_SHARE)
	if height <= 0 then
		height = PICKER_FALLBACK
	end
	return {
		type = "scroll",
		id = PICKER,
		axis = "vertical",
		max_width = "infinity",
		height = if open then height else 0,
		opacity = if open then 1 else 0,
		frame_align = "top",
		spacing = 8,
		padding = 12,
		background = "background",
		border = chrome.panel_edge(require("state").appearance),
		corner = 16,
		children = children,
	}
end

function M.frame(transcript: any, L: any): any
	local across = if type(L) == "table" then tonumber(L.across) or 0 else 0
	local height = if type(L) == "table" then tonumber(L.height) or 0 else 0
	return {
		type = "zstack",
		align = "topTrailing",
		max_width = "infinity",
		max_height = "infinity",
		children = { transcript, strip_node(), picker_node(across, height) },
	}
end

local function press_message(id: string): string?
	if string.sub(id, 1, #PRESS) ~= PRESS or string.sub(id, -#LONG) ~= LONG then
		return nil
	end
	return string.match(string.sub(id, #PRESS + 1, #id - #LONG), "^([^/]+)/%d+$")
end

local function affordance(id: string): boolean
	return string.sub(id, 1, #"chat.react.") == "chat.react." and string.sub(id, 1, #PRESS) ~= PRESS
end

local function reaction_scroll(id: string): boolean
	return id == STRIP or id == PICKER
end

local function gesture_of(value: any): number
	if type(value) ~= "table" then
		return 0
	end
	return tonumber(value.gesture) or 0
end

local function open_strip(message_id: string, gesture: number)
	local S = require("state")
	local c = S.chat
	if not showing(c, message_id) then
		trace("long press did nothing: the message is not an agent reply on screen", { message = message_id })
		return
	end
	trace("rail opened", { message = message_id, gesture = gesture })
	mode = "strip"
	target = message_id
	thread = c.thread_id
	hold = true
	hold_gesture = gesture
	query = ""
	watch(true)
end

local function apply_token(token: string)
	local item = by_token[token]
	if not item then
		trace("tap did nothing: no emoji " .. token, {})
		return
	end
	if mode == nil or target == nil then
		trace("tap on " .. item.emoji .. " did nothing: the rail had closed (" .. closed_by .. ")", {})
		return
	end
	ensure()
	-- The same emoji again is the owner taking it off. An empty emoji is
	-- that fact: a missing row could not beat an older emoji from the
	-- other device. Using it still leads the recent list.
	local id = target
	local off = by_id[id] == item.emoji
	if write_reaction(id, if off then "" else item.emoji) then
		trace(if off then item.emoji .. " taken off" else item.emoji, { message = id })
	end
	write_use(item.emoji)
	fresh = false
	dismiss("reaction")
end

-- What the quote button quotes: the words selected in the reply the rail is
-- for, else the whole reply as written. nil when the rail is not open on a
-- reply that is still there. The rail closes either way.
--
-- A selection is read from the host (host.field on each text the reply was
-- drawn in): a host that cannot say, or a selection in another message, is
-- the whole reply.
function M.quote(): string?
	local id = target
	if mode == nil or id == nil then
		trace("quote did nothing: the rail had closed (" .. closed_by .. ")", {})
		return nil
	end
	local S = require("state")
	local whole: string? = nil
	if type(S.chat) == "table" and type(S.chat.messages) == "table" then
		for _, m in S.chat.messages do
			if m.id == id and m.from == "agent" and type(m.text) == "string" then
				whole = m.text
			end
		end
	end
	local picked: string? = nil
	local h: any = host
	if h.field then
		for i = 1, stamped[id] or 0 do
			local ok, r = pcall(h.field, PRESS .. id .. "/" .. tostring(i), {})
			if ok and type(r) == "table" and type(r.text) == "string" then
				local a, b = tonumber(r.start), tonumber(r["end"])
				if a and b and b > a then
					picked = string.sub(r.text, a + 1, b)
					break
				end
			end
		end
	end
	dismiss("quote")
	local words = picked or whole
	if words == nil or string.match(words, "%S") == nil then
		trace("quote did nothing: the reply has no words", { message = id })
		return nil
	end
	trace(if picked then "quoted the selection" else "quoted the reply", { message = id, bytes = #words })
	return words
end

-- True when this id is a reaction control the chat should not also handle.
-- A search key returns false so the character is typed.
function M.action(id: string, value: any): boolean
	local message_id = press_message(id)
	if message_id then
		open_strip(message_id, gesture_of(value))
		return true
	end
	if id == MORE then
		if mode ~= nil then
			mode = "picker"
			query = ""
		end
		return true
	end
	local token = string.match(id, "^chat%.react%.use/([0-9a-f-]+)$") or string.match(id, "^chat%.react%.choice/([0-9a-f-]+)$")
	if token then
		apply_token(token)
		return true
	end
	if id == SEARCH or string.sub(id, 1, #SEARCH + 1) == SEARCH .. "." then
		if id == SEARCH then
			query = tostring(value or "")
		end
		return false
	end
	return false
end

-- A focus, blur or selection report from a text field. The host posts these
-- when the caret moves, including when a rebuild drops the focused view and
-- the composer is focused for a moment. That is not the owner leaving.
local function field_report(id: string): boolean
	local base = string.match(id, "^(.+)%.focus$") or string.match(id, "^(.+)%.blur$") or string.match(id, "^(.+)%.selection$")
	return base ~= nil and string.find(base, ".", 1, true) ~= nil
end

-- Where a scroll view stands, said by the host on its own: the end reached or
-- left (on_end), the reader's place once it settles (on_place). A long press
-- that starts a selection can move the transcript under it, and the host then
-- says so; that is not the owner doing anything else (11:47 on 24 Dec: the rail
-- opened and closed 85 ms later on "action chatTranscript.end"). A scroll the
-- owner makes still closes the rail, as a pointer scroll (consider).
local function scroll_report(id: string): boolean
	return string.match(id, "%.end$") ~= nil or string.match(id, "%.place$") ~= nil
end

-- A widget that is not the rail. The action still runs; the rail goes.
function M.note_action(id: string)
	if mode ~= nil and not affordance(id) and not field_report(id) and not scroll_report(id) then
		dismiss("action " .. id)
	end
end

local function consider(phase: string, gesture: number, id: string)
	if phase == "move" then
		return
	end
	if hold then
		local same = gesture ~= 0 and gesture == hold_gesture
		local unknown = gesture == 0 and hold_gesture == 0
		if same or unknown then
			if phase == "up" or phase == "cancel" then
				hold = false
			end
			return
		end
		if gesture == 0 then
			return
		end
		hold = false
	end
	if phase == "scroll" then
		if not reaction_scroll(id) then
			dismiss("scroll " .. id)
		end
	elseif phase == "down" and not affordance(id) then
		dismiss("pointer " .. id)
	end
end

function M.on_system(ev: any): boolean
	if mode == nil or type(ev) ~= "table" then
		return false
	end
	if ev.source == "clipboard" then
		dismiss("copy")
		return false
	end
	if ev.source ~= "pointer" or type(ev.data) ~= "table" then
		return false
	end
	local data = ev.data
	local phase = if type(data.phase) == "string" then data.phase elseif type(ev.name) == "string" then ev.name else ""
	local id = if type(data.id) == "string" then data.id else ""
	consider(phase, tonumber(data.gesture) or 0, id)
	return false
end

-- Back closes the rail before it closes the chat. dismiss does not call
-- back, so the two cannot recurse.
overlay.layer({
	id = "chat.react",
	surface = "chat",
	open = function(): boolean
		return mode ~= nil
	end,
	close = function()
		dismiss("back")
	end,
})

return M
