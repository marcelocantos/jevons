--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- The one place every button in every view goes through (icons.resolve
-- calls settle on each node a view builds), so no module can bypass these
-- rules by writing a button its own way:
--
--   1. A button always has words. A blank row is one the owner has to guess
--      at ("I couldn't tell what it did"). A button with neither words nor
--      artwork shows its id and the log names it; one with artwork alone
--      carries a label, which a screen reader and the tooltip say. When
--      the words are the text drawn inside the button, that text is the
--      label. The id is not ("voice quiet" over a sentence the owner can
--      read).
--   2. A prominent button in a section's row keeps readable words: the host
--      keeps no fill for a row, so the prominent style's white words were
--      left on the card's white. In a row it is a plain button, in accent.
--   3. A button's words are never cut off: no line limit, and a height the
--      words may outgrow.
--   4. Buttons whose outcomes differ sit side by side, decide.GAP apart
--      (decide.luau), never stacked tight.
--   5. A button's words are also its spoken name: "Press <name>" presses it
--      (a template of voicecmd.luau; the bare name does nothing), so a new
--      button works by voice with no wiring of its own. M.names reads them; a button may add other ways to say it
--      with `say` (a string or a list). One that spends, releases, deletes
--      or approves says so where it is declared (`danger = "spend"`, ...,
--      or role "destructive"), and M.danger also reads that class from its
--      words: those are never pressed by voice, only by a tap.

local decide = require("decide")

local M = {}

-- What a dismissal says, in a title or a label.
local DISMISSALS = { "cancel", "back", "decline", "discard", "dismiss", "not now", "no thanks", "don't", "do not", "stop", "close" }
local VERTICAL = { section = true, vstack = true, form = true, list = true }
local DEFAULT_SPACING = 8
local UNLABELLED = "Unlabelled button"

local function blank(v: any): boolean
	return type(v) ~= "string" or string.match(v, "^%s*$") ~= nil
end

-- A button's id as words: "chat.edit.cancel" is "chat edit cancel".
local function from_id(id: any): string
	if type(id) ~= "string" or id == "" then
		return UNLABELLED
	end
	return (string.gsub(id, "[%._%-]+", " "))
end

local function is_button(n: any): boolean
	return type(n) == "table" and n.type == "button"
end

-- The sentence a button draws, when it lives in the content rather than
-- in title or label. One level of children covers a row of icon and text.
-- The spoken label has to be this text: hosts otherwise say the id.
local function content_words(n: any): string?
	local c = n.content
	if type(c) ~= "table" then
		return nil
	end
	if c.type == "text" and not blank(c.text) then
		return c.text
	end
	if type(c.children) == "table" then
		for _, child in c.children do
			if type(child) == "table" and child.type == "text" and not blank(child.text) then
				return child.text
			end
		end
	end
	return nil
end

local function weighty(n: any): boolean
	return n.style == "prominent" or n.role == "destructive"
end

local function dismissal(n: any): boolean
	if n.role == "cancel" then
		return true
	end
	if weighty(n) then
		return false
	end
	local words = string.lower(if blank(n.title) then (if blank(n.label) then "" else n.label) else n.title)
	words = string.gsub(words, "^%s+", "")
	for _, d in DISMISSALS do
		if string.sub(words, 1, #d) == d then
			local after = string.sub(words, #d + 1, #d + 1)
			if after == "" or string.match(after, "%w") == nil then
				return true
			end
		end
	end
	return false
end

-- A button or menu, made to carry words and never cut them off.
local function settle_button(n: any)
	local words = not blank(n.title) or not blank(n.label)
	local artwork = n.content ~= nil or (n.icon ~= nil and n.icon ~= "")
	if not words then
		local shown = content_words(n)
		if shown ~= nil then
			n.label = shown
		elseif not artwork then
			if host and host.log then
				host.log("button " .. tostring(n.id) .. " has no title, label or icon")
			end
			n.title = from_id(n.id)
		else
			n.label = from_id(n.id)
		end
	end
	if n.type == "button" then
		n.lines, n.line_limit = nil, nil
		if not blank(n.title) and type(n.height) == "number" then
			n.min_height = math.max(n.height, if type(n.min_height) == "number" then n.min_height else 0)
			n.height = nil
		end
	end
end

-- The rows of a card keep no fill, so a prominent button there reads as a
-- plain one in the accent (destructive ink is red, already readable).
local function settle_row(n: any)
	if n.style == "prominent" and n.role ~= "destructive" and n.color == nil and n.foreground == nil then
		n.style = "plain"
	end
end

-- Runs of adjacent buttons in a node's children. A run decides when it
-- holds a destructive button, or a prominent one beside a dismissal; a
-- run of choices (one chosen, shown prominent) is not a decision.
local function decides(run: { any }): boolean
	local destructive, prominent, away = false, false, false
	for _, b in run do
		destructive = destructive or b.role == "destructive"
		prominent = prominent or b.style == "prominent"
		away = away or dismissal(b)
	end
	return destructive or (prominent and away)
end

-- Whether a vertical container leaves its children closer than a gap
-- apart: the rows of a section, form or list touch at a hairline.
local function stacked_tight(n: any): boolean
	if n.type == "vstack" then
		return (if type(n.spacing) == "number" then n.spacing else DEFAULT_SPACING) < decide.GAP
	end
	return true
end

local function settle_children(n: any)
	local kids = n.children
	if type(kids) ~= "table" then
		return
	end
	local out: { any } = {}
	local changed = false
	local i = 1
	while i <= #kids do
		local run: { any } = {}
		while is_button(kids[i]) do
			table.insert(run, kids[i])
			i += 1
		end
		if #run == 0 then
			table.insert(out, kids[i])
			i += 1
		elseif #run >= 2 and decides(run) and VERTICAL[n.type] and stacked_tight(n) then
			-- Stacked: one row, side by side.
			table.insert(out, decide.row(run))
			changed = true
		else
			if #run >= 2 and decides(run) and n.type == "hstack" and (type(n.spacing) ~= "number" or n.spacing < decide.GAP) then
				n.spacing = decide.GAP
			end
			for _, b in run do
				table.insert(out, b)
			end
		end
	end
	if changed then
		n.children = out
	end
end

-- MARK: Spoken names (rule 5)

-- Words a button's danger is read from, whatever it declared: the first
-- word of its title or label, or any word of a destructive one.
local DANGER_WORDS: { [string]: string } = {
	pay = "spend", buy = "spend", purchase = "spend", spend = "spend", subscribe = "spend", order = "spend", upgrade = "spend",
	release = "release", ship = "release", publish = "release", deploy = "release", merge = "release", push = "release",
	delete = "delete", remove = "delete", erase = "delete", forget = "delete", discard = "delete", unpair = "delete",
	wipe = "delete", destroy = "delete", reset = "delete", trash = "delete",
	approve = "approve", allow = "approve", grant = "approve", authorise = "approve", authorize = "approve",
	accept = "approve", confirm = "approve", sign = "approve",
}

-- Text as words to compare: lower case, punctuation of any script
-- folded (phrase.luau), apostrophes dropped, "&" said as "and", every
-- other mark a space. "Voices  ›" is "voices"; "‹" is "".
local phrase = require("phrase")
function M.words(text: string): string
	local flat = phrase.fold(text)
	flat = string.gsub(flat, "'", "")
	flat = string.gsub(flat, "&", " and ")
	flat = string.gsub(flat, "[^%w\128-\255]+", " ")
	flat = string.gsub(flat, "^ +", "")
	flat = string.gsub(flat, " +$", "")
	return flat
end

-- The class of harm a button does, "spend" | "release" | "delete" |
-- "approve", or nil. Declared (`danger`, role "destructive") or read from
-- the first word it says.
function M.danger(n: any): string?
	if type(n.danger) == "string" and n.danger ~= "" then
		return n.danger
	end
	for _, text in { n.title, n.label } do
		if type(text) == "string" then
			local first = string.match(M.words(text), "^(%S+)")
			if first and DANGER_WORDS[first] then
				return DANGER_WORDS[first]
			end
		end
	end
	if n.role == "destructive" then
		return "delete"
	end
	return nil
end

-- The class of harm any word of `text` names, or nil: an answer to a
-- question is as dangerous as the question ("Yes" to "Release v1?").
function M.danger_in(text: string): string?
	for w in string.gmatch(M.words(text), "%S+") do
		if DANGER_WORDS[w] then
			return DANGER_WORDS[w]
		end
	end
	return nil
end

-- The words drawn inside a button, when they are in its content.
function M.drawn(n: any): string?
	return content_words(n)
end

-- Every way a tappable is said, as M.words: its title, its label and the
-- name its label leads with ("HF ticks: waiting for you" is "hf ticks"),
-- the words drawn inside it, and its own `say`. Blank forms are dropped.
function M.names(n: any): { string }
	local out: { string } = {}
	local function add(text: any)
		if type(text) ~= "string" then
			return
		end
		local w = M.words(text)
		if w ~= "" and table.find(out, w) == nil then
			table.insert(out, w)
		end
	end
	add(n.title)
	add(n.label)
	if type(n.label) == "string" then
		add(string.match(n.label, "^([^:]+):"))
	end
	add(content_words(n))
	if type(n.say) == "string" then
		add(n.say)
	elseif type(n.say) == "table" then
		for _, s in n.say do
			add(s)
		end
	end
	return out
end

-- Called on every node of a view, children first (icons.resolve).
function M.settle(n: any)
	if n.type == "button" or n.type == "menu" then
		settle_button(n)
	end
	if type(n.children) == "table" then
		settle_children(n)
		if n.type == "section" then
			for _, child in n.children do
				if is_button(child) then
					settle_row(child)
				end
			end
		end
	end
end

return M
