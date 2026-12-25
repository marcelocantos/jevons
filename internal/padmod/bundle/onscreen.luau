--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- What this pad shows, in words an agent on the Mac can read (the owner,
-- 2026-12-24: "You should be able to see everything that I can see on the
-- app at an informational level, not just having to read screen pixels or
-- screenshots"). `jevons pad view DEVICE` prints it.
--
-- It is read from the tree app.view hands the host, the same one that is
-- drawn, so it cannot drift from the screen: the sheet in front, its bar,
-- the sections with their headers, every text, button, toggle and field
-- that is not covered, and the transcript only as a summary (how many
-- messages, the newest few, whether its end is in view). Settings shows
-- here as it is drawn while it is open; what each setting is set to is
-- the settings tables' to say.
--
-- It is one row of this device's facts (screen_shown, name "screen"),
-- replaced in place: lasting state the device writes for itself, never a
-- log. A write sends a sync round, so the row is written only when what it
-- says has changed, at most once in GAP seconds, and a change only of
-- numbers at most once in NUMBERS_GAP: a screen that keeps changing is
-- written when the gap ends, as it is then.

local facts = require("facts")
local clock = require("clock")

local M = {}

-- The row is written at most once in this many seconds.
local GAP = 5
-- A change only of numbers (a meter's percentages, a countdown, an age) is
-- written at most this often: the Mac's meters in the bar change every few
-- seconds, and an idle iPad wrote 8 rows in 2 minutes (2026-12-24).
local NUMBERS_GAP = 300
-- The longest text kept of any one line, in bytes.
local MAX_TEXT = 160
-- The most entries one row keeps; past it the row says it was cut short.
local MAX_ENTRIES = 500
-- The newest messages the transcript's summary names.
local NEWEST = 3
-- The transcript's scroll (chat.luau TRANSCRIPT) and its messages' rows.
local TRANSCRIPT = "chatTranscript"
local MESSAGE = "chat.message."
local TOPIC_LINE = "chat.topicline."
-- The row's name.
local SCREEN = "screen"
-- What the row's body is written in, for a reader to check.
local VERSION = 1

-- Supplied by jevons.luau: the bundle's hash, where the owner is (Settings
-- page, topic), and a transcript message's sender, id and words by its key.
M.bundle = ""
M.where = function(): any return nil end
M.private = function(): boolean return false end
M.message = function(_key: string): any return nil end
M.total = function(): number? return nil end

-- MARK: Reading a tree

local count = 0
local cut = false

local function clip(s: any): string
	if type(s) ~= "string" then
		return ""
	end
	-- One line: what a reader needs to know which text it is.
	local line = string.gsub(s, "%s+", " ")
	line = string.match(line, "^%s*(.-)%s*$") or ""
	if #line > MAX_TEXT then
		-- Never in the middle of a character.
		local n = MAX_TEXT
		while n > 0 and bit32.band(string.byte(line, n + 1) or 0, 0xC0) == 0x80 do
			n -= 1
		end
		line = string.sub(line, 1, n) .. "…"
	end
	return line
end

local function add(out: { any }, entry: any)
	if count >= MAX_ENTRIES then
		cut = true
		return
	end
	count += 1
	table.insert(out, entry)
end

-- A later child of a z-stack that fills it and takes taps covers the
-- earlier ones (voicecmd.luau's rule for what can be tapped).
local function covers(n: any): boolean
	return type(n) == "table" and n.disabled ~= true and n.opacity ~= 0
		and n.max_width == "infinity" and n.max_height == "infinity"
		and type(n.children) == "table" and #n.children > 0 and n.passthrough ~= true
end

local walk: (n: any, out: { any }) -> ()

local function walk_list(list: any, out: { any })
	if type(list) ~= "table" then
		return
	end
	for _, child in list do
		walk(child, out)
	end
end

-- The words of a node with no title of its own (a button drawn from
-- children), up to MAX_TEXT.
local function words_in(n: any, acc: { string })
	if type(n) ~= "table" or #acc > 8 or n.opacity == 0 or n.hidden == true or n.agent_private then
		return
	end
	-- Drawn in a colour with no alpha: a place kept, not words.
	if type(n.color) == "string" and #n.color == 9 and string.sub(n.color, 8) == "00" then
		return
	end
	if n.type == "text" or n.type == "label" or n.type == "link" then
		local s = clip(n.text or n.title)
		if s ~= "" then
			table.insert(acc, s)
		end
	end
	if type(n.children) == "table" then
		for _, c in n.children do
			words_in(c, acc)
		end
	end
end

local function words_of(n: any): string
	local acc: { string } = {}
	words_in(n, acc)
	return clip(table.concat(acc, " "))
end

-- The transcript as a count, the newest few and whether its end is in view.
-- Rows that are not messages (a note that the Mac is out of reach, a
-- button to pair) are read as any others.
local function transcript(n: any, out: { any })
	local messages = 0
	local keys: { string } = {}
	local rest: { any } = {}
	local topic: string? = nil
	for _, row in n.children or {} do
		local id = if type(row) == "table" then row.id else nil
		if type(id) == "string" and string.sub(id, 1, #MESSAGE) == MESSAGE then
			messages += 1
			table.insert(keys, string.sub(id, #MESSAGE + 1))
			if #keys > NEWEST then
				table.remove(keys, 1)
			end
		elseif type(id) == "string" and string.sub(id, 1, #TOPIC_LINE) == TOPIC_LINE then
			-- Only the topic the newest messages are under.
			topic = words_of(row)
		else
			table.insert(rest, row)
		end
	end
	local newest: { any } = {}
	for _, key in keys do
		local m = M.message(key)
		table.insert(newest, {
			id = if type(m) == "table" and type(m.id) == "string" then m.id else key,
			from = if type(m) == "table" then m.from else nil,
			t = clip(if type(m) == "table" then m.text else nil),
		})
	end
	-- drawn: the messages in the tree; the transcript draws the newest
	-- window of what it holds (total) and more as the owner scrolls up.
	local entry: any = { transcript = messages, total = M.total(), newest = newest }
	if topic and topic ~= "" then
		entry.topic = topic
	end
	if type(M.at_end) == "function" then
		entry.at_end = M.at_end()
	end
	add(out, entry)
	walk_list(rest, out)
end

walk = function(n: any, out: { any })
	-- agent_private: words for the owner's eyes (an unsent draft a notice
	-- quotes), drawn on the screen and left out of what agents read.
	if type(n) ~= "table" or n.opacity == 0 or n.hidden == true or n.agent_private then
		return
	end
	if cut then
		return
	end
	local t = n.type
	if n.id == TRANSCRIPT then
		transcript(n, out)
		return
	end
	if t == "text" then
		-- Drawn in a colour with no alpha: a place kept, not words.
		if type(n.color) == "string" and #n.color == 9 and string.sub(n.color, 8) == "00" then
			return
		end
		local s = clip(n.text)
		if s ~= "" then
			-- lines: it is drawn cut to that many lines, so the owner may see less.
			add(out, { t = s, lines = if type(n.lines) == "number" then n.lines else nil })
		end
	elseif t == "label" or t == "progress" then
		local s = clip(n.title or n.text)
		if s ~= "" then
			add(out, if t == "progress" then { busy = s } else { t = s })
		end
	elseif type(n.id) == "string" and n.on_tap == true and t ~= "text" then
		-- A stack that takes taps (a topic's chip): the words it draws (the
		-- badge, not the full title), which are what the owner sees and
		-- names; its spoken label, which says what it is and how it stands,
		-- rides beside as `say`. A picture with no words is its label.
		local drawn = words_of(n)
		local say = clip(n.label)
		if drawn == "" then
			drawn, say = say, ""
		end
		if drawn ~= "" then
			local entry: any = { b = drawn, id = n.id }
			if say ~= "" and say ~= drawn then
				entry.say = say
			end
			add(out, entry)
		end
	elseif t == "button" or t == "link" then
		local title = clip(n.title)
		if title == "" then
			title = words_of(n)
		end
		if title == "" then
			title = clip(n.label or n.icon)
		end
		if title ~= "" then
			local entry: any = { b = title }
			if type(n.id) == "string" then
				entry.id = n.id
			end
			if n.disabled == true then
				entry.off = true
			end
			if n.selected == true or n.on == true then
				entry.on = true
			end
			-- What it says aloud, when that is not what it draws.
			local say = clip(n.label)
			if say ~= "" and say ~= title and clip(n.title) ~= "" then
				entry.say = say
			end
			add(out, entry)
		end
	elseif t == "toggle" then
		local entry: any = { toggle = clip(n.title or n.label), v = n.value == true }
		if n.disabled == true then
			entry.off = true
		end
		add(out, entry)
	elseif t == "text_field" or t == "secret_field" then
		-- What a field is for, and only whether it holds anything: a secret
		-- or a draft stays on the device.
		local entry: any = { field = clip(n.placeholder or n.title or n.label or n.id) }
		if t == "text_field" and type(n.text) == "string" and n.text ~= "" then
			entry.filled = utf8.len(n.text) or #n.text
		end
		add(out, entry)
	elseif t == "menu" then
		-- Its items are not on the screen until it opens.
		local title = clip(n.title or n.label or n.icon)
		if title ~= "" then
			add(out, { menu = title, id = n.id })
		end
	elseif t == "section" then
		local kids: { any } = {}
		walk_list(n.children, kids)
		local footer = clip(n.footer)
		if footer ~= "" then
			table.insert(kids, { t = footer })
		end
		if #kids > 0 then
			add(out, { h = clip(n.header), c = kids })
		end
	elseif t == "navigation" then
		local bar: { any } = {}
		walk_list(n.leading, bar)
		walk_list(n.trailing, bar)
		local kids: { any } = {}
		walk_list(n.children, kids)
		add(out, { nav = clip(n.title), bar = bar, c = kids })
	elseif t == "drawing" or t == "divider" or t == "spacer" then
		return
	else
		local kids = n.children
		if type(kids) ~= "table" then
			return
		end
		local from = 1
		if t == "zstack" then
			for i = #kids, 2, -1 do
				if covers(kids[i]) then
					from = i
					break
				end
			end
		end
		for i = from, #kids do
			walk(kids[i], out)
		end
	end
end

-- What a tree shows: its entries, and whether they were cut short.
function M.read(node: any): ({ any }, boolean)
	count, cut = 0, false
	local out: { any } = {}
	walk(node, out)
	return out, cut
end

-- What the root app.view returns shows: the sheet in front and whatever
-- is drawn under or over it.
function M.screen(view: any): any
	-- The agent-facing screen summary must not carry specialist words,
	-- including quotes, selections and other copies outside the transcript.
	if M.private() then
		return { v = VERSION, c = { { t = "A private specialist conversation is open." } } }
	end
	local root = if type(view) == "table" then view.root else nil
	local out: { any } = {}
	count, cut = 0, false
	if type(root) == "table" then
		local sheet = root.sheet
		-- The canvas under a sheet: on a phone, only what stays visible over
		-- it (a toast); the waiting title is behind every sheet.
		if type(sheet) == "table" and type(sheet.node) == "table" then
			walk(sheet.node, out)
		end
		for i, child in root.children or {} do
			if not (i == 1 and type(sheet) == "table") then
				walk(child, out)
			end
		end
	end
	local body: any = { v = VERSION, c = out }
	if type(root) == "table" and type(root.sheet) == "table" and type(root.sheet.id) == "string" then
		body.sheet = root.sheet.id
	end
	local where = M.where()
	if type(where) == "table" then
		for k, v in where do
			body[k] = v
		end
	end
	if cut then
		body.cut = true
	end
	return body
end

-- MARK: JSON

local function quote(s: string): string
	return '"' .. string.gsub(s, '[%c"\\]', function(c: string): string
		if c == '"' then
			return '\\"'
		elseif c == "\\" then
			return "\\\\"
		end
		return string.format("\\u%04x", string.byte(c))
	end) .. '"'
end

local function encode(v: any, out: { string })
	local kind = type(v)
	if kind == "string" then
		table.insert(out, quote(v))
	elseif kind == "number" then
		table.insert(out, if v == math.floor(v) and math.abs(v) < 2 ^ 53 then string.format("%d", v) else tostring(v))
	elseif kind == "boolean" then
		table.insert(out, tostring(v))
	elseif kind == "table" then
		if #v > 0 or next(v) == nil then
			table.insert(out, "[")
			for i, item in ipairs(v) do
				if i > 1 then
					table.insert(out, ",")
				end
				encode(item, out)
			end
			table.insert(out, "]")
		else
			-- Keys in order, so the same tree is the same text.
			local keys: { string } = {}
			for k in v do
				if type(k) == "string" then
					table.insert(keys, k)
				end
			end
			table.sort(keys)
			table.insert(out, "{")
			for i, k in keys do
				if i > 1 then
					table.insert(out, ",")
				end
				table.insert(out, quote(k))
				table.insert(out, ":")
				encode(v[k], out)
			end
			table.insert(out, "}")
		end
	else
		table.insert(out, "null")
	end
end

function M.encode(v: any): string
	local out: { string } = {}
	encode(v, out)
	return table.concat(out)
end

-- MARK: Writing the row

-- What was last written, its words without their numbers, when, and when
-- the timer asked for falls due.
local written: string? = nil
local written_words: string? = nil
local wrote_at = -math.huge
local due_at = math.huge
local writes = 0

local function write(text: string, words: string, now: number)
	local ok = facts.exec([[INSERT INTO screen_shown(name, body, bundle, at) VALUES(?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET body=excluded.body, bundle=excluded.bundle, at=excluded.at]],
		{ SCREEN, text, M.bundle, facts.now_ms() })
	if ok then
		written, written_words, wrote_at = text, words, now
		writes += 1
	end
end

-- Called with every tree app.view returns, after it is built. The row is
-- read here, from the tree the host is about to draw (a timer's own
-- callback would cost the host a whole view: idle_test.mjs). A change of
-- words is written at once unless the row was written less than GAP
-- seconds ago; a change only of numbers waits NUMBERS_GAP. A change that
-- must wait asks for one timer, whose view writes what is shown by then.
-- Nothing changed asks for nothing.
function M.shown(view: any): any
	if not facts.ready() then
		return view
	end
	local text = M.encode(M.screen(view))
	if text == written then
		return view
	end
	local words = string.gsub(text, "%d+", "#")
	local now = clock.uptime()
	local gap = if words == written_words then NUMBERS_GAP else GAP
	if now - wrote_at >= gap then
		write(text, words, now)
		due_at = math.huge
	elseif host.after and wrote_at + gap < due_at - 0.5 then
		due_at = wrote_at + gap
		host.after(due_at - now, function()
			due_at = math.huge
		end)
	end
	return view
end

-- For tests: how many times the row was written.
function M.writes(): number
	return writes
end

return M
