--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Links to places in the app (the owner, 2026-12-25, from the Fold: "Can we
-- make deep linking expressible as in-chat links? It'd be good if 'battery
-- expert' was a link instead of a quote, with a thread emoji prefix that I
-- could just click to open the card"). docs/design/deep-links.md.
--
-- One address names one place or one switch: `topic/spec-battery`,
-- `settings/voice/pause`, `usage/trend`, `car/on`. An agent writes it in a
-- reply in either of two forms:
--
--   [[Battery expert]]                 the short form: an address, or a
--   [[settings/voice]]                 topic by its id or by what its chip says
--   [[topic/spec-battery|the expert]]  with words to show if it is not found
--   [the expert](jevons:topic/spec-battery)   the same, as a Markdown link
--
-- The pad draws a link it can open as a link with a glyph for its kind and
-- its own words for the place (a topic's are its chip's, exactly), so what
-- is tapped is what is named. A switch says how it stands and what a tap
-- does ("Car mode: turn on"), and one already there is words, not a link.
-- An address this pad cannot open now (unknown, or a topic since gone) is
-- drawn as plain words; one that goes between the drawing and the tap says
-- so quietly. Nothing here can send, approve, run a command or carry a
-- credential: an address names a place or one of the switches below, and
-- there is no kind for anything else.
--
-- The hosts make a link only of a web address, so a link is handed to them
-- as one under a name no site can have (PREFIX), and its tap comes back to
-- M.tap (links.luau, on_link) and never reaches a browser.
--
-- The same addresses are an agent's without a tap (padopen.luau, the
-- pad_open tool): M.open(address, "agent").
--
-- This module knows no place itself. Each kind is registered by the module
-- that draws it (targets.luau), so it stays a leaf that links.luau and the
-- voice can require.

local M = {}

-- No site: ".invalid" is reserved and never resolves (RFC 2606), so a host
-- that opened it itself would open nothing.
local PREFIX = "https://jevons.invalid/"
-- The mark of a code span, by its number: this module also holds words the
-- owner reads, which never have one (padmod's bundle test).
local TICK = "\96"
-- The longest address, and the longest words of a short form.
local MOST = 160

-- What an address comes to now.
--   glyph, label   how it is drawn
--   address        what a tap on it opens (a switch's says which way)
--   settled        nothing to do: it is drawn as words, and opening it says label
--   refuse         why it cannot be opened this way (an agent's switch with no way named)
--   act            does it; false and words when it could not, words alone to say something of it
--   switch, way    it changes how the pad behaves, not what it shows: what it is called, and "on" or "off"
export type Target = {
	glyph: string,
	label: string,
	address: string,
	settled: boolean?,
	refuse: string?,
	switch: string?,
	way: string?,
	launch: string?,
	act: ((by: string, result: ((boolean, string) -> ())?) -> (boolean, string?))?,
}

type Resolver = (rest: string, by: string) -> Target?

local kinds: { [string]: Resolver } = {}
local named: Resolver? = nil
-- What each address came to in this view: a reply may name one many times,
-- and the view is built on every event.
local memo: { [string]: Target | false } = {}

-- A kind of address: resolve(rest, by) gives what `kind/rest` is now, or
-- nil when there is no such place on this pad.
function M.kind(name: string, resolve: Resolver)
	kinds[name] = resolve
end

-- What a bare name is (a topic, by its id or its chip's words).
function M.names(resolve: Resolver)
	named = resolve
end

-- A new view: what the addresses come to is read again. M.view counts
-- them, for a kind that keeps something of its own for as long.
M.view = 0
function M.begin()
	M.view += 1
	if next(memo) ~= nil then
		memo = {}
	end
end

local function trim(s: string): string
	return (string.gsub(string.gsub(s, "^%s+", ""), "%s+$", ""))
end

-- by: "link" (the owner's tap) or "agent" (the pad_open tool).
function M.resolve(address: string, by: string?): Target?
	local who = by or "link"
	local key = who .. "\0" .. address
	local kept = memo[key]
	if kept ~= nil then
		return kept or nil
	end
	local found: Target? = nil
	if #address <= MOST and address ~= "" then
		local kind, rest = string.match(address, "^([%a][%a%-]*)/(.*)$")
		if not kind then
			kind, rest = string.match(address, "^([%a][%a%-]*)$"), ""
		end
		local function try(name: string?): Target?
			local r = if name then kinds[name] else nil
			if not r then
				return nil
			end
			local ok, t = pcall(r, rest or "", who)
			return if ok and type(t) == "table" then t else nil
		end
		-- A kind as written; else a topic of that name; else the kind in
		-- any case ("Settings").
		found = try(kind)
		if not found and named and not (kind and kinds[kind]) then
			local ok, t = pcall(named, address, who)
			found = if ok and type(t) == "table" then t else nil
		end
		if not found and kind and string.lower(kind) ~= kind then
			found = try(string.lower(kind))
		end
	end
	memo[key] = found or false
	return found
end

local function encode(address: string): string
	return (string.gsub(address, "[^%w%-%._~/]", function(ch: string): string
		return string.format("%%%02X", string.byte(ch))
	end))
end

local function decode(s: string): string
	return (string.gsub(s, "%%(%x%x)", function(hex: string): string
		return string.char(tonumber(hex, 16) :: number)
	end))
end

-- The link the hosts are handed for an address (and hand back, tapped or held).
function M.url(address: string): string
	return PREFIX .. encode(address)
end

local titles: { [string]: (rest: string) -> string? } = {}

-- A kind whose ids are not the words a reader knows: title(rest) gives the
-- name to write beside the address, installed here or not.
function M.title(kind: string, title: (rest: string) -> string?)
	titles[kind] = title
end

-- An address as its short form, to put in a message: `[[topic/spec-battery]]`,
-- or `[[game/kite-rally|Kite Rally]]` for a kind with names. Nil for one
-- the short form cannot hold.
function M.written(address: string): string?
	if address == "" or #address > MOST or string.find(address, "[%[%]|%c]") or string.find(address, "^%s") or string.find(address, "%s$") then
		return nil
	end
	local kind, rest = string.match(address, "^([%a][%a%-]*)/(.*)$")
	local title = if kind then titles[kind] else nil
	local words = if title then title(rest :: string) else nil
	if words and words ~= "" and not string.find(words, "[%[%]|%c]") then
		return "[[" .. address .. "|" .. words .. "]]"
	end
	return "[[" .. address .. "]]"
end

-- Whether a tapped link is one of these.
function M.is(url: any): boolean
	return type(url) == "string" and string.sub(url, 1, #PREFIX) == PREFIX
end

-- The address a tapped link names.
function M.address_of(url: string): string
	return decode(string.sub(url, #PREFIX + 1))
end

-- Words inside a link's brackets: the hosts end a link's words at "]".
local function bracketless(s: string): string
	return (string.gsub(string.gsub(s, "%[", "("), "%]", ")"))
end

-- The words that stand for an address that names nothing here.
local function bare_words(address: string): string
	local play = string.match(address, "^play/(.+)$")
	if play then
		local title = titles.play
		return (if title then title(play) else nil) or play
	end
	return (string.gsub(string.gsub(address, "^topic/", ""), "^game/", ""))
end

-- A short form's inside, split: the address, and the words given for it.
local function short_form(inner: string): (string?, string?)
	if #inner > 2 * MOST or string.find(inner, "^%s") or string.find(inner, "%s$") then
		return nil, nil
	end
	if not string.find(inner, "|", 1, true) then
		return inner, nil
	end
	local address, words = string.match(inner, "^([^|]*)|(.*)$")
	address, words = trim(address or ""), trim(words or "")
	if address == "" or words == "" then
		return nil, nil
	end
	return address, words
end

-- typed: the owner's own words, where an address that names nothing is nil
-- (it stays as they typed it).
local function drawn(address: string, words: string?, typed: boolean?): string?
	local t = M.resolve(address, "link")
	if not t or t.refuse then
		return if typed then nil else bracketless(words or bare_words(address))
	end
	-- (A no-break space: the glyph never ends a line by itself.)
	local shown = bracketless(t.glyph .. "\u{00A0}" .. t.label)
	if t.settled or not t.act then
		return shown
	end
	return "[" .. shown .. "](" .. M.url(t.address) .. ")"
end

-- Whether text may hold one of these links (cheap: it is asked of every
-- piece of text in every view).
function M.has(text: string): boolean
	return string.find(text, "[[", 1, true) ~= nil or string.find(text, "(jevons:", 1, true) ~= nil
end

-- Inline Markdown with each link of either form made one the hosts draw,
-- or the words that stand for it. Code spans are kept as typed. Text with
-- neither form comes back as it was.
-- typed: the owner's own words (a link they put in a message, linkmenu.luau).
-- Only a short form that names a place here is drawn; all else is as typed.
function M.rewrite(text: string, typed: boolean?): string
	if not M.has(text) then
		return text
	end
	local out: { string } = {}
	local i, plain = 1, 1
	while true do
		local at = string.find(text, "[" .. TICK .. "%[]", i)
		if not at then
			break
		end
		if string.sub(text, at, at) == TICK then
			local ticks = string.match(text, "^" .. TICK .. "+", at) :: string
			local close = string.find(text, ticks, at + #ticks, true)
			i = if close then close + #ticks else at + #ticks
			continue
		end
		local address: string?, words: string? = nil, nil
		local _, e, inner = string.find(text, "^%[%[([^%[%]\n]+)%]%]", at)
		if e and inner then
			address, words = short_form(inner)
		elseif not typed then
			local label, target
			_, e, label, target = string.find(text, "^%[([^%[%]\n]*)%]%(jevons:([^%)%s]+)%)", at)
			if e and target then
				address, words = decode(target), if label ~= "" then label else nil
			end
		end
		local as = if e and address then drawn(address, words, typed) else nil
		if e and as then
			table.insert(out, string.sub(text, plain, at - 1))
			table.insert(out, as)
			plain, i = e + 1, e + 1
		elseif e and address then
			-- (The owner's own words, naming nothing here: as typed.)
			i = e + 1
		else
			i = at + 1
		end
	end
	if #out == 0 then
		return text
	end
	table.insert(out, string.sub(text, plain))
	return table.concat(out)
end

-- The words a link is said by, where nothing can be tapped (the voice, a
-- notification): what was given for it, else the address less its kind.
-- The daemon says the same (internal/voice, spokenSentence).
function M.spoken(text: string): string
	if not string.find(text, "[[", 1, true) then
		return text
	end
	return (string.gsub(text, "%[%[([^%[%]\n]+)%]%]", function(inner: string): string
		local address, words = short_form(inner)
		if not address then
			return "[[" .. inner .. "]]"
		end
		return words or bare_words(address)
	end))
end

-- Opens an address: true and anything to say of it, or false and why not.
function M.open(address: string, by: string, result: ((boolean, string) -> ())?): (boolean, string?)
	M.begin()
	local t = M.resolve(address, by)
	if not t then
		return false, "That isn’t on this pad now."
	end
	if t.refuse then
		return false, t.refuse
	end
	if t.settled or not t.act then
		return true, t.label .. "."
	end
	local ok, did, words = pcall(t.act, by, result)
	M.begin()
	if not ok then
		if host.log then
			host.log("link " .. string.sub(address, 1, 40) .. ": " .. tostring(did))
		end
		return false, "Couldn’t open that."
	end
	return did ~= false, words
end

-- A link in text was tapped (a hold is the menu's: linkmenu.luau).
-- toast(text, is_error).
function M.tap(url: string, toast: (string, boolean?) -> ())
	local ok, words = M.open(M.address_of(url), "link")
	if words and words ~= "" then
		toast(words, false)
	elseif not ok then
		toast("That isn’t on this pad now.", false)
	end
	if host.invalidate then
		host.invalidate()
	end
end

return M
