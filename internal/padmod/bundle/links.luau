--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Links in the chat (agent replies, the owner's own messages, topic text):
-- a bare web address an agent writes is made a Markdown link here, so
-- every host shows and opens it the way it already opens `[text](url)`.
-- A Markdown link is kept as written, and so is anything in a code span:
-- code is shown as typed.
--
-- What a tap may open is decided here too (app.on_link, on a host that
-- reports link taps): only http and https. Anything else (intent:, file:,
-- javascript:, a custom scheme) is refused with a toast, never opened.
-- One more kind opens: an address that names a thing in another app
-- (app:gmail/thread/.., applink.luau), which that module turns into the
-- app's own link or a web address.
-- A host that does not report taps opens web links itself, and only those.

-- Links to places in the app (deeplink.luau); a module set without it has none.
local has_places, deeplink = pcall(require, "deeplink")
if not has_places then
	deeplink = {
		has = function(_text: string): boolean return false end,
		rewrite = function(text: string): string return text end,
		is = function(_url: any): boolean return false end,
		tap = function(_url: string, _toast: any) end,
	}
end

-- Links into another app (applink.luau); a module set without it has none.
local has_apps, applink = pcall(require, "applink")
if not has_apps then
	applink = {
		configure = function(_cfg: any, _launch: any) end,
		unavailable = function(_url: any): string? return nil end,
		rewrite = function(text: string): string return text end,
		is = function(_url: any): boolean return false end,
		parse = function(_url: any): string? return nil end,
		web = function(_url: any): string? return nil end,
		open = function(_url: any, _toast: any) end,
	}
end

local M = {}

-- Characters that end a bare address: space, and what usually brackets or
-- quotes one in prose. `[` and `]` cannot appear in a Markdown link's text.
local URL_PATTERN = "^https?://[^%s<>\"'`%[%]]+"
-- Punctuation that ends a sentence rather than an address.
local TRAILING = "[%.,;:!%?'\"]$"

local function balance(s: string, open: string, close: string): number
	local _, opens = string.gsub(s, "%" .. open, "")
	local _, closes = string.gsub(s, "%" .. close, "")
	return opens - closes
end

-- The address at the start of text, or nil: http or https, with a host,
-- less any sentence punctuation after it and any closing bracket it did
-- not open ("(see https://x.org/a)" ends before the ")").
function M.url_at(text: string, at: number): string?
	local s, e = string.find(text, URL_PATTERN, at)
	if not s or not e then
		return nil
	end
	local url = string.sub(text, s, e)
	while true do
		if string.find(url, TRAILING) then
			url = string.sub(url, 1, -2)
		elseif string.sub(url, -1) == ")" and balance(url, "(", ")") < 0 then
			url = string.sub(url, 1, -2)
		else
			break
		end
	end
	-- A host: something after the scheme that is a word character.
	if not string.find(url, "^https?://%w") then
		return nil
	end
	return url
end

-- The address as a Markdown link's target: brackets escaped, so a link
-- to a page named "Foo_(bar)" does not end at its ")".
local function href(url: string): string
	return (string.gsub(string.gsub(url, "%(", "%%28"), "%)", "%%29"))
end

-- Where a Markdown file named by its path on the Mac opens: Vellum's
-- remote reader ({url, roots}), as the daemon reads it from Vellum's own
-- configuration and puts it in the chat pipe (topic_list.links_json). Nil
-- while there is none: then paths stay as text.
local vellum: { url: string, roots: { string } }? = nil

-- What the daemon said in links_json, decoded (or anything else: then
-- there is no reader).
function M.configure(cfg: any)
	-- Whose account each outside app's links open in (applink.luau).
	-- And the apps a link may start, by name.
	applink.configure(if type(cfg) == "table" then cfg.apps else nil, if type(cfg) == "table" then cfg.launch else nil)
	local v = if type(cfg) == "table" then cfg.vellum else nil
	if type(v) ~= "table" or type(v.url) ~= "string" or not string.find(v.url, "^https?://%w[^/%s?#]*$")
		or type(v.roots) ~= "table" then
		vellum = nil
		return
	end
	local roots: { string } = {}
	for _, r in v.roots do
		if type(r) == "string" and string.sub(r, 1, 1) == "/" and #r > 1 then
			table.insert(roots, (string.gsub(r, "/+$", "")))
		end
	end
	vellum = if #roots > 0 then { url = v.url, roots = roots } else nil
end

-- A path's characters, and the punctuation that ends a sentence after one.
local PATH_PATTERN = "^/[^%s<>\"'`%[%]%(%)]+"

-- The reader's page for a Markdown file at an absolute path, or nil: not
-- Markdown, not under a folder the reader serves, or climbing out of one.
-- A line number after it (":42", ":42:7") is dropped.
function M.document(path: string): string?
	if vellum == nil then
		return nil
	end
	path = string.gsub(path, ":%d+$", "")
	path = string.gsub(path, ":%d+$", "")
	local lower = string.lower(path)
	if not (string.find(lower, "%.md$") or string.find(lower, "%.markdown$")) then
		return nil
	end
	if string.find(path, "/%.%.?/") or string.find(path, "//", 1, true) then
		return nil
	end
	local inside = false
	for _, root in vellum.roots do
		if string.sub(path, 1, #root + 1) == root .. "/" then
			inside = true
			break
		end
	end
	if not inside then
		return nil
	end
	local encoded = string.gsub(path, "[^%w%-%._~]", function(ch: string): string
		return string.format("%%%02X", string.byte(ch))
	end)
	return vellum.url .. "/view?path=" .. encoded
end

-- The path at text[at], less sentence punctuation after it, or nil.
local function path_at(text: string, at: number): string?
	local s, e = string.find(text, PATH_PATTERN, at)
	if not s or not e then
		return nil
	end
	local path = string.sub(text, s, e)
	while string.find(path, TRAILING) do
		path = string.sub(path, 1, -2)
	end
	return path
end

-- Whether text holds a link a tap must reach: a Markdown link, a bare web
-- address, or a Markdown file's path the reader serves.
function M.has(text: string): boolean
	if string.find(text, "](", 1, true) ~= nil or string.find(text, "https?://%w") ~= nil then
		return true
	end
	if deeplink.has(text) and string.find(deeplink.rewrite(text), "](", 1, true) ~= nil then
		return true
	end
	return vellum ~= nil and M.linkify(text) ~= text
end

-- Inline Markdown with each bare web address made a link, and each path
-- of a Markdown file the reader serves made a link to its page (a
-- Markdown link to such a path too). Text with neither "://" nor ".md"
-- costs a search or two and comes back as it was.
function M.linkify(text: string, typed: boolean?): string
	-- A link to a place in the app first (deeplink.luau): what it becomes is
	-- a Markdown link, kept as written below. The owner's own words (typed)
	-- are shown as they typed them, but for a `[[place]]` that is one here:
	-- the link they put in the message (linkmenu.luau) is a link once sent.
	if typed then
		-- (One plain look: this is asked of every message of theirs in every view.)
		if string.find(text, "[[", 1, true) then
			text = deeplink.rewrite(text, true)
		end
	else
		text = applink.rewrite(deeplink.rewrite(text))
	end
	local paths = vellum ~= nil and string.find(text, "%.[mM][aAdD]") ~= nil
	if not paths and not string.find(text, "://", 1, true) then
		return text
	end
	local out: { string } = {}
	local i, n = 1, #text
	local plain = 1 -- start of text not yet copied to out
	-- (Each step is a few calls of the string library, which a call into a
	-- module may make only so many of: so steps go from mark to mark, never
	-- character by character.)
	while i <= n do
		-- The next thing that matters: a code span, a Markdown link, an
		-- address or a path. With no address or path left, nothing more
		-- changes.
		local web = string.find(text, "https?://", i)
		local file = if paths then string.find(text, "/[^%s]-%.[mM][aAdD]", i) else nil
		local next_link = if web and file then math.min(web, file) else web or file
		if not next_link then
			break
		end
		local mark = string.find(text, "[`%[]", i)
		local at = if mark and mark < next_link then mark else next_link
		local c = string.sub(text, at, at)
		local before = if at > 1 then string.sub(text, at - 1, at - 1) else ""
		if c == "`" then
			local ticks = string.match(text, "^`+", at) :: string
			local close = string.find(text, ticks, at + #ticks, true)
			i = if close then close + #ticks else at + #ticks
		elseif c == "[" then
			local _, e, target = string.find(text, "^%[[^%]]*%]%(([^%)%s]*)%)", at)
			if e and target and string.sub(target, 1, 1) == "/" then
				local page = M.document(target)
				if page then
					local tstart = e - #target -- where the target starts
					table.insert(out, string.sub(text, plain, tstart - 1))
					table.insert(out, page .. ")")
					plain = e + 1
				end
			end
			i = if e then e + 1 else at + 1
		elseif c == "/" then
			local path = if string.find(before, "[%w/%.%-_~:]") then nil else path_at(text, at)
			local page = if path then M.document(path) else nil
			if path and page then
				table.insert(out, string.sub(text, plain, at - 1))
				table.insert(out, "[" .. path .. "](" .. page .. ")")
				i = at + #path
				plain = i
			else
				i = at + (if path then #path else 1)
			end
		else
			local url = if string.find(before, "[%w/]") then nil else M.url_at(text, at)
			if url then
				table.insert(out, string.sub(text, plain, at - 1))
				table.insert(out, "[" .. url .. "](" .. href(url) .. ")")
				i = at + #url
				plain = i
			else
				i = at + 1
			end
		end
	end
	if #out == 0 then
		return text
	end
	table.insert(out, string.sub(text, plain))
	return table.concat(out)
end

-- The owner's own words as Markdown that shows them as typed apart from
-- their links, or nil when they hold no address (then they are shown as
-- plain text). Markdown in what they typed is the one cost: "*a* https://x"
-- shows "a" in italics.
function M.plain(text: string): string?
	local linked = M.linkify(text, true)
	if linked == text and not string.find(text, "%[[^%]]+%]%(%a+[a-zA-Z0-9+.-]*://[^%s%)]+%)") then
		return nil
	end
	return linked
end

-- Whether an address names a thing in another app (applink.luau): a topic's
-- link may be one, and a tap on it goes through M.on_link like any other.
function M.app(url: any): boolean
	return applink.is(url) and applink.parse(url) ~= nil
end

-- Why a card's link is words and not a button on this device (an app that
-- is not on it), or nil.
function M.unavailable(url: any): string?
	return if applink.is(url) then applink.unavailable(url) else nil
end

-- The web address a held link offers: itself, or for a thing in another app
-- the same thing on the web. Nil when there is none.
function M.held(url: any): string?
	if applink.is(url) then
		return applink.web(url)
	end
	return if type(url) == "string" then url else nil
end

-- Whether a tapped link may be opened: http or https with a host. (The
-- reader's pages are https.)
function M.allowed(url: string): boolean
	local scheme = string.match(url, "^(%a[%w+.-]*):")
	if not scheme then
		return false
	end
	scheme = string.lower(scheme)
	return (scheme == "http" or scheme == "https") and string.find(url, "^%a+://%w") ~= nil
end

-- The web addresses in text (bare or a Markdown link's target), in order.
function M.found(text: string): { string }
	local out: { string } = {}
	for url in string.gmatch(M.linkify(text), "%]%((https?://[^%)%s]+)%)") do
		-- (A place in the app is not an address to copy or open on the Mac,
		-- nor is a thing in another app under the name a host knows it by.)
		if not deeplink.is(url) and not applink.is(url) then
			table.insert(out, url)
		end
	end
	return out
end

-- A link in a text node was tapped, on a host that reports link taps instead
-- of opening them itself (app.on_link). Only web links open (a hold is the
-- menu's: linkmenu.luau). toast(text, is_error) tells the owner what
-- happened when it is not what they asked for.
function M.on_link(ev: any, toast: (string, boolean?) -> ())
	local url = if type(ev) == "table" and type(ev.url) == "string" then ev.url else ""
	if deeplink.is(url) then
		deeplink.tap(url, toast)
		return
	end
	if applink.is(url) then
		applink.open(url, toast, ev.topic)
		return
	end
	if not M.allowed(url) then
		toast("Only web links open from here", true)
		return
	end
	if host.open == nil then
		toast("Update the app to open links", true)
		return
	end
	host.open(url, function(res: any)
		if type(res) == "table" and res.error ~= nil then
			toast("No app opened the link", true)
			host.invalidate()
		end
	end)
end

return M
