--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Markdown as a view tree that folds (🎯T149). A reply written as ordinary
-- Markdown, its first paragraph the whole answer and `##` sections under
-- it, is shown in levels the reader opens:
--
--   level 0   the first paragraph
--   level 1   that, and each heading with the one-line conclusion under it
--   a heading, tapped, shows the rest of its section; a bullet with
--   bullets under it, tapped, shows them
--
-- The host renders inline Markdown only (bold, italics, code, links), so
-- the blocks are parsed here: headings, bullet and numbered lists, fenced
-- code, tables, quotes and rules. Nothing special is asked of the writer.
-- An image, `![alt](src)`, is drawn in its place from the service's copy
-- (replyimages.luau); where text cannot hold one, its alt text stands in.

local links = require("links")
local replyimages = require("replyimages")
local system = require("system")
local S = require("state")

local M = {}

-- A section's first paragraph counts as its conclusion, shown with the
-- heading, when it opens in bold or is no longer than this many bytes.
local CONCLUSION_MAX = 200
-- Spaces a tab counts for when measuring a list item's indent.
local TAB_WIDTH = 4
-- Parsed replies kept, by their text: the view is rebuilt on every event.
-- (The chat shows at most 64 messages, so this is about all it needs.)
-- Past this many, a build drops those neither it nor the build before
-- used (so the cap is soft: a build holds everything on screen, or the
-- next build parses what this one dropped and the sheet never settles).
local CACHE_MAX = 64

-- Quotes. A quote nested deeper than QUOTE_DEPTH is drawn at that depth: the
-- hosts drop what lies too far down a view tree. The bar is QUOTE_BAR hairlines
-- side by side (a divider is one point thick and runs the height of its row on
-- both hosts, so the bar needs no primitive of its own).
local QUOTE_DEPTH = 3
local QUOTE_BAR = 3
local QUOTE_GAP = 8

local CHEVRON_SHUT, CHEVRON_OPEN = "▸", "▾"
-- The chevron's column, and the gap between it and what it opens, in
-- points; what a row opens is indented by both, under the row's text.
local CHEVRON_WIDTH = 16
local CHEVRON_GAP = 6
-- A list marker character's width as a share of the text size (digits, a dot).
local MARKER_CHAR_WIDTH = 0.5
local INDENT = CHEVRON_WIDTH + CHEVRON_GAP
-- Space between blocks, and between the items of a list, in points.
local BLOCK_GAP = 8
local ITEM_GAP = 4
-- A heading of this level or above is set larger than the text, by this.
local LARGE_HEADING_LEVEL = 2
local LARGE_HEADING_EXTRA = 2
-- Code is set this much smaller than the text.
local CODE_SMALLER = 3
-- A reply with no opening paragraph folds to this many lines of its start.
local LEAD_LINES = 2
-- A reply is an agent's text of any size, and every view node costs time
-- against the pad's limit on a call, so a view builds at most this many
-- (a table's cell, a block and a row each count one) and says how much it
-- left out. A table keeps at most MAX_COLUMNS columns, and only the first
-- PARSE_ROWS rows of it are parsed at all.
local VIEW_BUDGET = 400
-- A call into a module may make only so many calls of the string
-- library (about 8000: the next fails with "stack overflow", and the
-- whole view with it), and parsing a line takes up to a dozen. So a
-- reply is parsed up to MAX_LINES lines, ending in "…" if there are more,
-- and one call parses at most LINE_BUDGET lines in all (begin() starts a
-- call's count): a reply that does not fit is shown as its first lines of
-- plain text, and parsed by a later call (deferred() says one is owed).
local MAX_LINES = 400
local LINE_BUDGET = 400
local COUNT_WITHIN = 24000
local MAX_COLUMNS = 12
-- How much of a reply that is not parsed yet is shown, in bytes.
local PLAIN_START = 240
local PARSE_ROWS = 400
-- A table (table_view). Space inside a cell, in points.
local CELL_ACROSS = 10
local CELL_DOWN = 6
local HEADER_CORNER = 6
-- The width taken when the caller does not say how much room there is.
local DEFAULT_ROOM = 300
-- Added to a measured width: a host rounds each width to its own pixels.
local MEASURE_SLACK = 1
-- Only a column's longest cells and words, by length, are measured, so the
-- cost does not grow with the rows.
local MEASURED_CELLS = 4
local MEASURED_WORDS = 3
-- One word asks for at most this share of the room; a longer one (an
-- address) breaks.
local WORD_SHARE = 0.45
-- Three columns or more, with a cell that would take more lines than this,
-- are shown stacked.
local STACK_LINES = 6
-- The labels' column of a stacked table takes at most this share.
local LABEL_SHARE = 0.4
-- A character's width as a share of the text size, on a host that cannot
-- measure.
local CHAR_WIDTH = 0.55
-- Measured widths kept: a reply being written draws its table again at
-- every change.
local WIDTHS_MAX = 1000

local function trim(s: string): string
	return (string.gsub(s, "^%s*(.-)%s*$", "%1"))
end

local function indent_of(space: string): number
	local n = 0
	for i = 1, #space do
		n += if string.sub(space, i, i) == "\t" then TAB_WIDTH else 1
	end
	return n
end

local function is_rule(line: string): boolean
	return string.match(line, "^%s*%-%-%-+%s*$") ~= nil
		or string.match(line, "^%s*%*%*%*+%s*$") ~= nil
		or string.match(line, "^%s*___+%s*$") ~= nil
end

-- The line under a table's header: only pipes, dashes, colons and spaces.
local function is_table_rule(line: string?): boolean
	return line ~= nil
		and string.find(line, "|", 1, true) ~= nil
		and string.find(line, "-", 1, true) ~= nil
		and string.match(line, "^[%s|:%-]+$") ~= nil
end

local function cells(line: string): { string }
	local body = trim(line)
	-- A pipe written \| is the cell's own, not a border.
	local escaped = string.find(body, "\\|", 1, true) ~= nil
	if escaped then
		body = (string.gsub(body, "\\|", "\1"))
	end
	body = (string.gsub(body, "^|", ""))
	body = (string.gsub(body, "|$", ""))
	local out = {}
	for _, cell in string.split(body, "|") do
		if escaped then
			cell = (string.gsub(cell, "\1", "|"))
		end
		table.insert(out, trim(cell))
		if #out >= MAX_COLUMNS then
			break
		end
	end
	return out
end

-- Each column's alignment, from the line under the header.
local function alignments(rule: string): { string }
	local out = {}
	for _, mark in cells(rule) do
		local left, right = string.sub(mark, 1, 1) == ":", string.sub(mark, -1) == ":"
		table.insert(out, if left and right then "center" elseif right then "trailing" else "leading")
	end
	return out
end

-- Whether line i, the text's last or last but one, is the start of a table
-- still being written: its header, with the line under it not there yet or
-- only begun. Drawn as a table from the start, it does not first show its
-- pipes as words and then change shape.
local function begins_table(lines: { string }, i: number): boolean
	if i < #lines - 1 or string.match(lines[i], "^%s*|") == nil then
		return false
	end
	return i == #lines or string.match(lines[i + 1], "^[%s|:%-]*$") ~= nil
end

-- The text's blocks in order, lists still flat: each item carries its
-- indent. Headings and items are numbered in the order they are written,
-- so a block keeps its number while more is written after it.
-- depth is how many quotes the text is inside. In a quote each line keeps its
-- own line (what was selected and quoted is several), and pictures stay words.
-- A line that is one picture and nothing else.
local function lone_picture(line: string): boolean
	local from, to = replyimages.find(line)
	return from ~= nil and string.match(string.sub(line, 1, from - 1), "^%s*$") ~= nil and string.match(string.sub(line, (to :: number) + 1), "^%s*$") ~= nil
end

local function flat_blocks(text: string, depth: number?): { any }
	local quoted_in = depth or 0
	local flat: { any } = {}
	local lines: { string } = {}
	local pos = 1
	while #lines < MAX_LINES do
		local newline = string.find(text, "\n", pos, true)
		if not newline then
			table.insert(lines, string.sub(text, pos))
			pos = #text + 2
			break
		end
		table.insert(lines, string.sub(text, pos, newline - 1))
		pos = newline + 1
	end
	local cut = pos <= #text + 1
	if cut then
		table.insert(lines, "")
		table.insert(lines, "…")
	end
	local para: any = nil -- the paragraph or item a plain line continues
	local next_id = 0
	local code_n = 0
	local boxes = string.find(text, "] ", 1, true) ~= nil -- there may be tasks
	local pictured = string.find(text, "![", 1, true) ~= nil -- there may be images
	local i = 1
	while i <= #lines do
		local line = (string.gsub(lines[i], "\r$", ""))
		local hashes, title = string.match(line, "^(#+)%s+(.-)%s*#*%s*$")
		local bullet_space, bullet_text = string.match(line, "^(%s*)[-*+]%s+(.+)$")
		local number_space, number, number_text = string.match(line, "^(%s*)(%d+)[.)]%s+(.+)$")
		if string.match(line, "^%s*```") then
			-- Numbered from one in the order written, and whether it was
			-- closed: the service reads the same text the same way
			-- (terminal.go), and decides by the fence's language itself.
			-- It closes on a line of at least as many backticks and nothing
			-- else, so a block of four can show an example of three.
			-- The closing line's pattern is made once, so a line in the block
			-- costs one match, as it always has.
			local ticks = string.match(line, "^%s*(````*)") :: string
			local close = if ticks == "```" then "^%s*```+%s*$" else "^%s*" .. ticks .. "`*%s*$"
			local code = {}
			i += 1
			while i <= #lines and not string.match(lines[i], close) do
				table.insert(code, (string.gsub(lines[i], "\r$", "")))
				i += 1
			end
			code_n += 1
			table.insert(flat, { kind = "code", text = table.concat(code, "\n"), n = code_n, closed = i <= #lines })
			para = nil
		elseif trim(line) == "" then
			para = nil
		elseif hashes and #hashes <= 6 then
			next_id += 1
			table.insert(flat, { kind = "heading", level = #hashes, text = title, id = next_id, children = {} })
			para = nil
		elseif is_rule(line) then
			table.insert(flat, { kind = "rule" })
			para = nil
		elseif bullet_space or number_space then
			next_id += 1
			local words = trim(bullet_text or number_text)
			local marker = if number then number .. "." else "•"
			-- A task: its box stands in the marker's place.
			local tick, task
			if boxes then
				tick, task = string.match(words, "^%[([ xX])%]%s+(.+)$")
			end
			if tick then
				marker, words = if tick == " " then "☐" else "☑", task
			end
			para = {
				kind = "item",
				indent = indent_of(bullet_space or number_space),
				marker = marker,
				text = words,
				id = next_id,
				children = {},
			}
			table.insert(flat, para)
		elseif string.find(line, "|", 1, true) and (is_table_rule(lines[i + 1]) or begins_table(lines, i)) then
			local t: any = { kind = "table", header = cells(line), align = alignments(lines[i + 1] or ""), rows = {}, dropped = 0 }
			i += 2
			while i <= #lines and string.find(lines[i], "|", 1, true) and trim(lines[i]) ~= "" do
				if #t.rows < PARSE_ROWS then
					table.insert(t.rows, cells(lines[i]))
				else
					t.dropped += 1
				end
				i += 1
			end
			-- A table that ran into the end of what was parsed has rows nobody
			-- counted: it says "more rows", not how many.
			t.open_ended = cut and i >= #lines - 1
			i -= 1
			table.insert(flat, t)
			para = nil
		elseif string.match(line, "^%s*>") then
			-- Every line in a row that starts with ">", one marker off each. A
			-- blank line, or one without ">", ends the quote.
			local inner: { string } = {}
			while i <= #lines and string.match(lines[i], "^%s*>") do
				local marker = if quoted_in + 1 < QUOTE_DEPTH then "^%s*>[ \t]?" else "^[%s>]*"
				table.insert(inner, (string.gsub((string.gsub(lines[i], "\r$", "")), marker, "", 1)))
				i += 1
			end
			i -= 1
			table.insert(flat, { kind = "quote", flat = flat_blocks(table.concat(inner, "\n"), quoted_in + 1) })
			para = nil
		elseif pictured and lone_picture(line) then
			local _, _, alt, src = replyimages.find(line)
			table.insert(flat, { kind = "image", alt = trim(alt :: string), src = src })
			para = nil
		elseif para then
			para.text ..= (if quoted_in > 0 then "\n" else " ") .. trim(line)
		else
			para = { kind = "para", text = trim(line) }
			table.insert(flat, para)
		end
		i += 1
	end
	if not pictured then
		return flat
	end
	-- A picture inside a paragraph's words: the words before it, the
	-- picture, and the words after, in their order.
	local out: { any } = {}
	for _, b in flat do
		if b.kind == "para" and string.find(b.text, "![", 1, true) then
			local rest = b.text
			while true do
				local from, to, alt, src = replyimages.find(rest)
				if not from then
					break
				end
				local before = trim(string.sub(rest, 1, from - 1))
				if before ~= "" then
					table.insert(out, { kind = "para", text = before })
				end
				table.insert(out, { kind = "image", alt = trim(alt :: string), src = src })
				rest = string.sub(rest, (to :: number) + 1)
			end
			if trim(rest) ~= "" then
				table.insert(out, { kind = "para", text = trim(rest) })
			end
		else
			table.insert(out, b)
		end
	end
	return out
end

-- Items from index i that are indented at least as far as the first one,
-- as one list; a deeper item goes under the item before it.
local function nest_items(flat: { any }, i: number): (any, number)
	local list = { kind = "list", items = {} }
	local base = flat[i].indent
	while i <= #flat and flat[i].kind == "item" and flat[i].indent >= base do
		if flat[i].indent > base and #list.items > 0 then
			local sub
			sub, i = nest_items(flat, i)
			table.insert(list.items[#list.items].children, sub)
		else
			table.insert(list.items, flat[i])
			i += 1
		end
	end
	return list, i
end

local function plain_start(text: string): string
	local line = string.match(text, "^%s*([^\n]*)") or ""
	line = (string.gsub(line, "^#+%s+", ""))
	line = (string.gsub(line, "^[-*+]%s+", ""))
	line = replyimages.in_words(line)
	if string.sub(line, 1, 1) == "|" then
		line = table.concat(cells(line), " · ")
	end
	return line
end

-- Parses a reply into:
--   summary   its first paragraph, when it opens with one
--   lead      otherwise, the start of its first line
--   blocks    what follows, as a tree: sections hold what is under their
--             heading (conclusion: the one-line paragraph that opens it),
--             list items hold the lists under them
--   sections  how many top-level sections
function M.parse(text: string): any
	local flat = flat_blocks(text)
	local root: { any } = {}
	local open: { any } = {} -- the headings a new block is under, outermost first
	local i = 1
	while i <= #flat do
		local b = flat[i]
		if b.kind == "item" then
			b, i = nest_items(flat, i)
		else
			i += 1
		end
		if b.kind == "heading" then
			while #open > 0 and open[#open].level >= b.level do
				table.remove(open)
			end
		end
		table.insert(if #open > 0 then open[#open].children else root, b)
		if b.kind == "heading" then
			table.insert(open, b)
		end
	end

	local parsed: any = { blocks = root, sections = 0 }
	-- The first paragraph, with any quotes it answers above it.
	local quotes = 0
	while root[quotes + 1] and root[quotes + 1].kind == "quote" do
		quotes += 1
	end
	local first_words = quotes + (if root[quotes + 1] and root[quotes + 1].kind == "para" then 1 else 0)
	if first_words > 0 then
		parsed.summary = {}
		for _ = 1, first_words do
			table.insert(parsed.summary, table.remove(root, 1))
		end
	else
		parsed.lead = plain_start(text)
	end
	local function conclude(blocks: { any })
		for _, b in blocks do
			if b.kind == "heading" then
				local first = b.children[1]
				if first and first.kind == "para" and (string.sub(first.text, 1, 2) == "**" or #first.text <= CONCLUSION_MAX) then
					b.conclusion = table.remove(b.children, 1)
				end
				conclude(b.children)
			end
		end
	end
	conclude(root)
	-- A reply's closing words ("I would pick the riverside loop…") follow its
	-- last section in the text, so they parse as part of it. They are the
	-- reply's, not the section's: said at the reply's own level they are never
	-- behind the section's fold.
	local last = root[#root]
	while last and last.kind == "heading" do
		local inner = last.children[#last.children]
		if inner and inner.kind == "heading" then
			last = inner
		else
			break
		end
	end
	if last and last.kind == "heading" then
		local closing: { any } = {}
		while #last.children > 0 and (last.children[#last.children].kind == "para" or last.children[#last.children].kind == "quote") and (last.conclusion ~= nil or #last.children > 1) do
			table.insert(closing, 1, table.remove(last.children))
		end
		for _, b in closing do
			table.insert(root, b)
		end
	end
	for _, b in root do
		if b.kind == "heading" then
			parsed.sections += 1
		end
	end
	parsed.images = 0
	if string.find(text, "![", 1, true) then
		for _, b in flat do
			if b.kind == "image" then
				parsed.images += 1
			end
		end
	end
	return parsed
end

-- cache[text] = {parsed, stamp}: stamp is the build that last used it.
local cache: { [string]: any } = {}
local cached = 0
local lines_left = LINE_BUDGET
local owed = false
local fresh = 0
local build = 0

-- Starts a call's count of lines parsed. The chat does so on each build
-- of its sheet.
function M.begin()
	build += 1
	lines_left = LINE_BUDGET
	owed = false
	fresh = 0
end

-- Whether a reply was shown unparsed since begin() and this build parsed
-- something new, so another build will get further: build the view again.
-- A build that parsed nothing new would only draw the same again, so none
-- is asked for (the sheet must settle).
function M.deferred(): boolean
	return owed and fresh > 0
end

-- Drops the replies neither this build nor the one before used. The
-- last build's are what is on screen: one not yet reached in this build
-- must survive it, or the build parses what it dropped, and settling
-- never comes.
local function evict()
	for text, entry in cache do
		if entry.stamp < build - 1 then
			cache[text] = nil
			cached -= 1
		end
	end
end

-- The reply parsed, from the cache or now; nil when this call has no
-- lines left to parse it with.
local function parse_cached(text: string): any?
	local entry = cache[text]
	if entry then
		entry.stamp = build
		return entry.parsed
	end
	-- The lines to parse, counted in the start of the text only (a
	-- message from T3 is at most 20,000 characters anyway).
	local lines = math.min(MAX_LINES, 1 + select(2, string.gsub(string.sub(text, 1, COUNT_WITHIN), "\n", "")))
	if lines > lines_left and lines_left < LINE_BUDGET then
		owed = true
		return nil
	end
	lines_left -= lines
	if cached >= CACHE_MAX then
		evict()
	end
	local parsed = M.parse(text)
	cache[text] = { parsed = parsed, stamp = build }
	cached += 1
	fresh += 1
	return parsed
end

-- Whether the text holds a link (Markdown or a bare address), which a tap
-- must reach: then the row it is in does not take taps, only its chevron
-- does.
local has_link = links.has

-- (Bare addresses become links here, per piece of inline text, so code
-- blocks keep theirs as typed: links.luau.)
local function text_node(text: string, o: any): any
	-- inert: the words are part of something that takes the tap itself.
	if o.inert then
		return { type = "text", text = replyimages.in_words(text), markdown = true, color = o.color, font = { size = o.size }, align = "leading", frame_align = "leading" }
	end
	return { type = "text", text = links.linkify(replyimages.in_words(text)), markdown = true, selectable = true, color = o.color, font = { size = o.size }, align = "leading", frame_align = "leading" }
end

-- A picture's node, with an id of its own in this view (o.ids counts them;
-- a quote's and a list's views share it).
local function picture(src: string, alt: string, o: any): any
	o.ids.n += 1
	return replyimages.node(src, alt, "rimg." .. tostring(o.prefix or "md") .. "." .. tostring(o.ids.n), o)
end

-- Under words that cannot hold a picture (a list item, a heading, a table),
-- each picture they name.
local function pictures_under(out: { any }, text: string, o: any)
	if not string.find(text, "![", 1, true) then
		return
	end
	local at = 1
	while true do
		local from, to, alt, src = replyimages.find(text, at)
		if not from then
			return
		end
		table.insert(out, picture(src :: string, trim(alt :: string), o))
		at = (to :: number) + 1
	end
end

local blocks_view: (blocks: { any }, o: any) -> { any }
local quote_node: (quote: any, o: any) -> any

-- Moves a node of words right by o.indent.
local function indented(node: any, o: any): any
	if o.indent > 0 then
		node.padding = { 0, o.indent, 0, 0 }
	end
	return node
end

-- A row that opens what is under it: a chevron (or its marker) and the
-- row's text. Answers the row, and whether what is under it is shown. That
-- goes after the row, further in, and not in a stack inside a stack: both
-- hosts drop whatever lies more than 32 levels down a view tree, and the
-- chat's own frame takes most of them, so each level of nesting in a reply
-- would bring its deepest words nearer to losing their size, their padding
-- and then themselves, with nothing said.
local function fold_row(id: number, label: any, label_text: string, marker: string?, has_more: boolean, o: any, marker_width: number?): (any, boolean)
	-- expand_all shows everything, so nothing is a control: a chevron that
	-- cannot close what it opens is a fold that looks tappable and is not.
	local fixed_open = o.expand_all == true
	local can_open = has_more and not fixed_open
	local is_open = has_more and (fixed_open or o.open["n" .. tostring(id)] == true)
	local chevron: any = {
		type = "text",
		text = if can_open then (if is_open then CHEVRON_OPEN else CHEVRON_SHUT) else (marker or " "),
		min_width = marker_width or CHEVRON_WIDTH,
		color = if can_open then "accent" else "secondary",
		font = { size = o.size },
	}
	-- (The marker is beside the first line of its words, however many there are.)
	local row: any = indented({ type = "hstack", spacing = CHEVRON_GAP, align = "top", frame_align = "topLeading", children = { chevron, label } }, o)
	if can_open then
		local target = if has_link(label_text) then chevron else row
		target.id = o.prefix .. "." .. tostring(id)
		target.on_tap = true
		target.label = if is_open then "Show less" else "Show more"
		label.selectable = nil
		if marker and marker ~= "•" then
			-- The chevron has the marker's place, and a number still counts.
			label.text = marker .. " " .. label.text
		end
	end
	return row, is_open
end

-- A list's items as rows of one stack, those of the lists under them too.
local function add_items(list: any, items: { any }, o: any)
	-- One marker column for the whole list: as wide as its widest marker
	-- ("10." is wider than "1."), so the words start at one place.
	local marker_width = CHEVRON_WIDTH
	for _, it in list.items do
		marker_width = math.max(marker_width, math.ceil((utf8.len(it.marker) or #it.marker) * o.size * MARKER_CHAR_WIDTH))
	end
	for _, it in list.items do
		if o.left <= 0 then
			break
		end
		o.left -= 1
		local row, is_open = fold_row(it.id, text_node(replyimages.beside(it.text), o), it.text, it.marker, #it.children > 0, o, marker_width)
		table.insert(items, row)
		o.indent += marker_width + CHEVRON_GAP
		pictures_under(items, it.text, o)
		o.indent -= marker_width + CHEVRON_GAP
		if is_open then
			o.indent += marker_width + CHEVRON_GAP
			for _, under in it.children do
				add_items(under, items, o)
			end
			o.indent -= marker_width + CHEVRON_GAP
		end
	end
end

-- widths[key]: how wide words are on one line, measured on this device.
local widths: { [string]: number } = {}
local widths_kept = 0

-- How wide each of these is drawn on one line: {text, weight?}, as Markdown.
-- What is not known yet is measured in one call of the host.
local function measured(wanted: { any }, size: number): { number }
	local out: { number } = {}
	local ask: { any }, at: { any } = {}, {}
	for i, w in wanted do
		local key = tostring(size) .. (w.weight or "") .. "\n" .. w.text
		local known = widths[key]
		if known then
			out[i] = known
		else
			table.insert(ask, { type = "text", text = w.text, markdown = true, font = { size = size, weight = w.weight } })
			table.insert(at, { i = i, key = key })
		end
	end
	if #ask == 0 then
		return out
	end
	local sizes = system.measure(ask)
	for n, node in ask do
		local got = if type(sizes) == "table" then sizes[n] else nil
		local width = if type(got) == "table" and type(got.width) == "number" then math.ceil(got.width) + MEASURE_SLACK else nil
		if width then
			if widths_kept >= WIDTHS_MAX then
				widths, widths_kept = {}, 0
			end
			widths[at[n].key] = width
			widths_kept += 1
		end
		out[at[n].i] = width or math.ceil((utf8.len(node.text) or #node.text) * size * CHAR_WIDTH)
	end
	return out
end

-- Keeps the longest few of a list, by length, as they are offered.
local function keep_longest(list: { any }, most: number, one: any)
	if #list < most then
		table.insert(list, one)
		return
	end
	local least = 1
	for i = 2, #list do
		if #list[i].text < #list[least].text then
			least = i
		end
	end
	if #one.text > #list[least].text then
		list[least] = one
	end
end

-- What each column wants: natural, its longest cell on one line; least, its
-- longest word (a longer word than WORD_SHARE of the room breaks). Both
-- with the cell's own padding.
local function wants(t: any, columns: number, rows: number, room: number, size: number): ({ number }, { number })
	local ask: { any }, of: { any } = {}, {}
	for c = 1, columns do
		local whole: { any }, words: { any } = {}, {}
		for r = 0, rows do
			local cell = if r == 0 then t.header[c] else t.rows[r][c]
			if cell and cell ~= "" then
				local weight = if r == 0 then "bold" else nil
				local drawn = links.linkify(cell)
				keep_longest(whole, MEASURED_CELLS, { text = drawn, weight = weight })
				-- A link's words, without its address, are what is drawn.
				if string.find(drawn, "](", 1, true) then
					drawn = (string.gsub(drawn, "%[([^%]]*)%]%([^%)%s]*%)", "%1"))
				end
				for _, word in string.split(drawn, " ") do
					keep_longest(words, MEASURED_WORDS, { text = word, weight = weight or (if string.find(cell, "**", 1, true) then "bold" else nil) })
				end
			end
		end
		for _, one in whole do
			table.insert(ask, one)
			table.insert(of, { c = c, whole = true })
		end
		for _, one in words do
			table.insert(ask, one)
			table.insert(of, { c = c })
		end
	end
	local natural, least = table.create(columns, 2 * CELL_ACROSS), table.create(columns, 2 * CELL_ACROSS)
	for i, width in measured(ask, size) do
		local c = of[i].c
		width += 2 * CELL_ACROSS
		if of[i].whole then
			natural[c] = math.max(natural[c], width)
		else
			least[c] = math.max(least[c], math.min(width, math.floor(room * WORD_SHARE)))
		end
	end
	for c = 1, columns do
		least[c] = math.min(least[c], natural[c])
	end
	return natural, least
end

-- The columns' widths in this room, or nil when the table does not fit it:
-- its words would break, or a cell of a table of many columns would run to
-- a tall thin strip. A column narrower than its share keeps its own width,
-- and the others share out what is left evenly.
local function column_widths(natural: { number }, least: { number }, room: number): { number }?
	local all, tightest = 0, 0
	for c, width in natural do
		all += width
		tightest += least[c]
	end
	if all <= room then
		return natural
	elseif tightest > room then
		return nil
	end
	local low, high = 0, room
	for _ = 1, 12 do
		local level = (low + high) / 2
		local total = 0
		for c, width in natural do
			total += math.max(least[c], math.min(width, level))
		end
		if total <= room then
			low = level
		else
			high = level
		end
	end
	local out: { number } = {}
	for c, width in natural do
		out[c] = math.floor(math.max(least[c], math.min(width, low)))
		if #natural > 2 and (width - 2 * CELL_ACROSS) / (out[c] - 2 * CELL_ACROSS) > STACK_LINES then
			return nil
		end
	end
	return out
end

local FRAME_ALIGN = { leading = "topLeading", center = "top", trailing = "topTrailing" }

-- One cell, of a set width: the row's cells start at its top, whatever
-- their heights. (frame_align is the text's place in its cell on the iPad,
-- and the cell's in its row on Android.)
local function cell_node(text: string, width: number, align: string, o: any): any
	local cell = text_node(text, o)
	if S.platform == "android" then
		cell.width = width
	else
		-- The iPad centres what is in a fixed width, whatever its alignment,
		-- and aligns it in a least and a most one (which Android ignores).
		cell.min_width = width
		cell.max_width = width
	end
	cell.align = align
	cell.frame_align = FRAME_ALIGN[align]
	cell.padding = { CELL_DOWN, CELL_ACROSS }
	return cell
end

local function row_node(children: { any }, header: boolean?, shade: string?): any
	return { type = "hstack", spacing = 0, align = "top", frame_align = "topLeading", background = if header then shade or "secondary_background" else nil, corner = if header then HEADER_CORNER else nil, children = children }
end

-- A table: its columns as wide as their words, wrapped to the room there
-- is. One that does not fit is stacked instead, a block for each row: its
-- first cell as the title, each other value beside its column's name. (Not
-- scrolled sideways: a sideways drag on the transcript already shows the
-- messages' times, and what is off the edge is out of sight.) As many rows
-- as the view's budget has cells for, and a line saying how many it left
-- out.
local function table_view(t: any, o: any): any?
	local columns = math.min(#t.header, MAX_COLUMNS)
	local titled = false
	for c = 1, columns do
		titled = titled or t.header[c] ~= ""
	end
	if not titled and #t.rows == 0 then
		return nil
	end
	local room = math.max(1, math.floor(o.room or DEFAULT_ROOM) - o.indent)
	local rows = math.min(#t.rows, math.max(0, math.floor((o.left - columns) / columns)))
	local natural, least = wants(t, columns, rows, room, o.size)
	local across = column_widths(natural, least, room)
	local lines: { any } = {}
	local shown = 0
	local width = 0
	local function add(line: any, ruled: boolean?)
		if ruled then
			table.insert(lines, { type = "divider", width = width })
		end
		table.insert(lines, line)
	end
	if across then
		for _, w in across do
			width += w
		end
		if titled then
			local header: { any } = {}
			for c = 1, columns do
				local cell = cell_node(t.header[c], across[c], t.align[c] or "leading", o)
				cell.font = { size = o.size, weight = "bold" }
				table.insert(header, cell)
			end
			add(row_node(header, true))
		end
		o.left -= columns
		for r = 1, rows do
			local row: { any } = {}
			for c = 1, columns do
				table.insert(row, cell_node(t.rows[r][c] or "", across[c], t.align[c] or "leading", o))
			end
			add(row_node(row), r > 1)
			o.left -= columns
			shown += 1
		end
	else
		width = room
		local names: { any } = {}
		for c = 2, columns do
			table.insert(names, { text = t.header[c] })
		end
		local label = 0
		for _, w in measured(names, o.size) do
			label = math.max(label, w + 2 * CELL_ACROSS)
		end
		label = math.min(label, math.floor(width * LABEL_SHARE))
		for r = 1, rows do
			local row = t.rows[r]
			if o.left < 2 * columns then
				break
			end
			if row[1] and row[1] ~= "" then
				local title = cell_node(row[1], width, "leading", o)
				title.font = { size = o.size, weight = "bold" }
				add(row_node({ title }, true))
			end
			for c = 2, columns do
				-- (An empty cell says nothing, so its name is not drawn.)
				if row[c] and row[c] ~= "" then
					local name = cell_node(t.header[c], label, "leading", o)
					name.color = "secondary"
					add(row_node({ name, cell_node(row[c], width - label, "leading", o) }))
				end
			end
			o.left -= 2 * columns
			shown += 1
		end
	end
	local grid: any = {
		type = "vstack",
		align = "leading",
		frame_align = "topLeading",
		spacing = 0,
		width = width + o.indent,
		children = lines,
	}
	indented(grid, o)
	local left_out = #t.rows - shown + t.dropped
	if left_out <= 0 and not t.open_ended then
		return grid
	end
	local words = if t.open_ended
		then "… more rows"
		else "… " .. tostring(left_out) .. " more " .. (if left_out == 1 then "row" else "rows")
	table.insert(lines, { type = "text", text = words, color = "secondary", font = { size = o.size - CODE_SMALLER }, padding = { CELL_DOWN, CELL_ACROSS } })
	return grid
end

-- A quote is rows, a bar for each quote a row is inside, then its words: so a
-- quote in a quote adds no depth. The hosts drop what lies more than 32 tables
-- down, two to a node, and a reply's words are already most of the way there:
-- nested stacks lost the inner words (seen on an emulator, 2026-12-24).
local function quote_row(node: any, depth: number, bar: string?): any
	local row: { any } = {}
	for level = 1, depth do
		for _ = 1, QUOTE_BAR do
			table.insert(row, { type = "divider", width = 1, background = bar or "secondary" })
		end
		if level < depth then
			table.insert(row, { type = "vstack", width = QUOTE_GAP, children = {} })
		end
	end
	table.insert(row, { type = "vstack", width = QUOTE_GAP, children = {} })
	table.insert(row, node)
	return { type = "hstack", spacing = 0, align = "top", frame_align = "topLeading", children = row }
end

-- One node for the rows, one under another with their bars unbroken.
local function quote_stack(rows: { any }): any
	return if #rows == 1 then rows[1] else { type = "vstack", align = "leading", frame_align = "leading", spacing = 0, children = rows }
end

local function quote_rows(rows: { any }, quote: any, o: any, depth: number)
	local style = o.quote or {}
	local i = 1
	local first = true
	while i <= #quote.flat do
		local b = quote.flat[i]
		if b.kind == "item" then
			b, i = nest_items(quote.flat, i)
		else
			if b.kind == "heading" then
				b = { kind = "para", text = "**" .. b.text .. "**" }
			end
			i += 1
		end
		if not first then
			-- The space between two blocks, its bars running through it.
			table.insert(rows, quote_row({ type = "vstack", height = ITEM_GAP, children = {} }, depth, style.bar))
		end
		first = false
		if b.kind == "quote" then
			quote_rows(rows, b, o, depth + 1)
			continue
		end
		local inside = table.clone(o)
		inside.color, inside.shade = style.color or "secondary", style.shade
		inside.indent, inside.open, inside.expand_all, inside.code_extra = 0, {}, true, nil
		inside.room = if o.room then o.room - depth * (QUOTE_BAR + QUOTE_GAP) - o.indent else nil
		for _, node in blocks_view({ b }, inside) do
			node.opacity = style.opacity
			table.insert(rows, quote_row(node, depth, style.bar))
		end
		o.left = inside.left
	end
end

function quote_node(quote: any, o: any): any
	local rows: { any } = {}
	quote_rows(rows, quote, o, 1)
	return quote_stack(rows)
end

function blocks_view(blocks: { any }, o: any): { any }
	local out: { any } = {}
	for index, b in blocks do
		if o.left <= 0 then
			-- Out of budget: say how many blocks there are still.
			table.insert(out, { type = "text", text = "… " .. tostring(#blocks - index + 1) .. " more", color = "secondary", font = { size = o.size - CODE_SMALLER } })
			break
		end
		o.left -= 1
		if b.kind == "para" then
			table.insert(out, indented(text_node(b.text, o), o))
			-- (A heading in a quote is drawn as a paragraph.)
			pictures_under(out, b.text, o)
		elseif b.kind == "heading" then
			local title = text_node(replyimages.beside(b.text), o)
			title.font = {
				size = o.size + (if b.level <= LARGE_HEADING_LEVEL then LARGE_HEADING_EXTRA else 0),
				weight = "bold",
			}
			local row, is_open = fold_row(b.id, title, b.text, nil, #b.children > 0, o)
			o.indent += INDENT
			if b.conclusion then
				row = { type = "vstack", align = "leading", frame_align = "leading", spacing = ITEM_GAP, children = { row, indented(text_node(b.conclusion.text, o), o) } }
			end
			table.insert(out, row)
			pictures_under(out, b.text, o)
			if is_open then
				local under = blocks_view(b.children, o)
				table.move(under, 1, #under, #out + 1, out)
			end
			o.indent -= INDENT
		elseif b.kind == "list" then
			local items: { any } = {}
			add_items(b, items, o)
			table.insert(out, { type = "vstack", align = "leading", frame_align = "leading", spacing = ITEM_GAP, children = items })
		elseif b.kind == "code" then
			local code: any = {
				type = "text",
				text = b.text,
				selectable = true,
				color = o.color,
				font = { size = o.size - CODE_SMALLER, design = "mono" },
				padding = 8,
				background = o.shade or "secondary_background",
				corner = 6,
			}
			-- What the caller puts under a block (o.code_extra), such as the
			-- topic panel's Open on Mac; nil for none.
			local extra = if o.code_extra then o.code_extra(b) else nil
			if extra then
				code = { type = "vstack", align = "leading", frame_align = "leading", spacing = 4, children = { code, extra } }
			end
			if o.indent > 0 then
				-- (Its own padding is inside its background.)
				code = indented({ type = "vstack", align = "leading", frame_align = "leading", children = { code } }, o)
			end
			table.insert(out, code)
		elseif b.kind == "table" then
			local grid = table_view(b, o)
			if grid then
				table.insert(out, grid)
			end
			pictures_under(out, table.concat(b.header, "\n"), o)
			for _, row in b.rows do
				pictures_under(out, table.concat(row, "\n"), o)
			end
		elseif b.kind == "quote" then
			table.insert(out, indented(quote_node(b, o), o))
		elseif b.kind == "rule" then
			table.insert(out, { type = "divider" })
		elseif b.kind == "image" then
			table.insert(out, picture(b.src, b.alt, o))
		end
	end
	return out
end

local function summary_view(out: { any }, summary: { any }, o: any)
	-- (Nearly always one paragraph: no walk of blocks for it.)
	if #summary == 1 and summary[1].kind == "para" and o.left > 0 then
		table.insert(out, text_node(summary[1].text, o))
		return
	end
	local nodes = blocks_view(summary, o)
	table.move(nodes, 1, #nodes, #out + 1, out)
end

-- Whether the reply has more than its first paragraph, so it folds.
function M.folds(text: string): boolean
	local p = parse_cached(text)
	return p ~= nil and #p.blocks > 0
end

-- The start of a reply that is not parsed yet: PLAIN_START bytes at most,
-- never part of a character, as literal text.
local function plain_start_node(text: string, o: any): any
	local cut = string.sub(text, 1, PLAIN_START)
	-- (Quote markers are not shown even here.)
	if string.find(cut, ">", 1, true) then
		cut = (string.gsub((string.gsub(cut, "^%s*>[> \t]*", "")), "\n[ \t]*>[> \t]*", "\n"))
	end
	if #text > PLAIN_START then
		-- Back off any partial character at the end.
		local at = PLAIN_START + 1
		while at > 1 and string.byte(text, at) and string.byte(text, at) >= 0x80 and string.byte(text, at) < 0xC0 do
			at -= 1
		end
		cut = string.sub(text, 1, at - 1) .. "…"
	end
	return { type = "text", text = cut, selectable = true, color = o.color, font = { size = o.size }, lines = LEAD_LINES }
end

-- Text in pieces, in order: {quoted = false, text} for what is outside quotes
-- (without the blank lines at its ends), {quoted = true, text} for a run of
-- ">" lines. A ">" inside a fenced block is the block's. Nil with no quote.
local function split_quotes(text: string): { any }?
	if not string.find(text, ">", 1, true) then
		return nil
	end
	local pieces: { any } = {}
	local run: { string } = {}
	local quoted, any_quote = false, false
	local fence: string? = nil
	local function flush()
		while not quoted and #run > 0 and trim(run[1]) == "" do
			table.remove(run, 1)
		end
		while not quoted and #run > 0 and trim(run[#run]) == "" do
			table.remove(run)
		end
		if #run > 0 then
			table.insert(pieces, { quoted = quoted, text = table.concat(run, "\n") })
		end
		run = {}
	end
	for _, line in string.split(text, "\n") do
		line = (string.gsub(line, "\r$", ""))
		local is_quote = fence == nil and string.match(line, "^%s*>") ~= nil
		if is_quote ~= quoted then
			flush()
			quoted = is_quote
		end
		any_quote = any_quote or is_quote
		if not is_quote then
			local ticks = string.match(line, "^%s*(```+)")
			if fence == nil then
				fence = ticks
			elseif ticks and #ticks >= #fence and string.match(line, "^%s*`+%s*$") then
				fence = nil
			end
		end
		table.insert(run, line)
	end
	flush()
	return if any_quote then pieces else nil
end

-- Words that are not folded Markdown (the owner's own, a topic's), with their
-- quotes drawn as quotes. plain(piece) is the node for what is outside them.
-- o: size, color, quote? (as quote_row), inert?, room?
function M.quoted(text: string, plain: (string) -> any, o: any): { any }
	local pieces = split_quotes(text)
	if not pieces then
		return { plain(text) }
	end
	local out: { any } = {}
	o.ids = o.ids or { n = 0 }
	for _, piece in pieces do
		if piece.quoted then
			local view = table.clone(o)
			view.left, view.indent, view.open, view.expand_all = VIEW_BUDGET, 0, {}, true
			for _, b in flat_blocks(piece.text) do
				table.insert(out, quote_node(b, view))
			end
		else
			table.insert(out, plain(piece.text))
		end
	end
	return out
end

-- A node the caller made, drawn as quoted "level" deep (the edit diff's
-- lines). style as o.quote.
function M.quote_wrap(node: any, level: number, style: any): any
	return quote_row(node, math.min(level, QUOTE_DEPTH), style and style.bar)
end

-- The reply as nodes for a vstack. o:
--   level    0: the first paragraph; 1: the headings and conclusions too
--   open     {["n" .. id] = true} for the headings and items opened
--   expand_all  true: every heading and item is open, and none is a control
--   bare     true: no fold row of the reply's own (the caller folds it)
--   prefix   the action id a tap on the fold row fires; a heading or item
--            fires prefix .. "." .. id
--   size     the text's size in points
--   color    the text's colour
--   room     the width there is, in points: a table is laid out to it
--   code_extra  function(block): a node to show under a fenced block, or
--            nil; block has text, n (its number, from one, in the order
--            written), lang and closed
function M.view(text: string, o: any): { any }
	o.left = VIEW_BUDGET
	o.indent = 0
	o.ids = { n = 0 }
	local p = parse_cached(text)
	if not p then
		-- Not parsed yet: its start, as plain text (no Markdown, which would
		-- read half a reply's syntax), cut on a character boundary. (o says
		-- so, for a caller that keeps what it built: chat.luau.)
		o.unparsed = true
		local start = plain_start_node(text, o)
		return { start }
	end
	local out: { any } = {}
	if #p.blocks == 0 then
		if p.summary then
			summary_view(out, p.summary, o)
		end
		return out
	end
	if o.bare then
		-- The caller folds it (a panel's detail): the reply's words, no fold of
		-- its own, with every section open.
		if p.summary then
			summary_view(out, p.summary, o)
		end
		local body = blocks_view(p.blocks, o)
		table.move(body, 1, #body, #out + 1, out)
		return out
	end
	local expanded = o.level >= 1
	local what = if p.sections == 1 then "1 section" elseif p.sections > 1 then tostring(p.sections) .. " sections" else "More"
	-- (Pictures behind the fold are said, so they are not missed.)
	if (p.images or 0) > 0 then
		what ..= " · " .. (if p.images == 1 then "1 image" else tostring(p.images) .. " images")
	end
	local fold: any = {
		type = "text",
		id = o.prefix,
		on_tap = true,
		text = if expanded then CHEVRON_OPEN .. " Less" else CHEVRON_SHUT .. " " .. what,
		label = if expanded then "Show less" else "Show more",
		color = "accent",
		font = { size = o.size - CODE_SMALLER },
		padding = { 4, 0 },
	}
	if p.summary then
		summary_view(out, p.summary, o)
		table.insert(out, fold)
	elseif expanded then
		table.insert(out, fold)
	else
		local lead = text_node(p.lead, o)
		lead.lines = LEAD_LINES
		table.insert(out, lead)
		table.insert(out, fold)
	end
	if expanded then
		local body = blocks_view(p.blocks, o)
		table.move(body, 1, #body, #out + 1, out)
	end
	return out
end

return M
