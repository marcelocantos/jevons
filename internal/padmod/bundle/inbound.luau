--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- A link from another app to a place in this one (docs/design/deep-links.md,
-- "From another app"): `jevons://topic/<id>` opens that topic's card, and
-- `jevons://<address>` any other place a link in a reply can name. Otherapp
-- writes the first as a drawing's way back to its topic.
--
-- Any app or web page can open such a link, so it only ever shows a place: a
-- switch (car mode, the speaker) is not thrown from outside, and a place that
-- opens another app (a drawing) is not chained to. Pairing and car mode's own
-- links are taken before this (jevons.luau).
--
-- A link that starts the app arrives before the topics are read. It is
-- kept for HOLD seconds and tried again every TICK; one that never comes
-- to anything says so.

local deeplink = require("deeplink")
local S = require("state")
local clock = require("clock")

local M = {}

local PREFIX = "jevons://"
local HOLD = 45
local TICK = 0.4
-- Kinds that only show a place in this app.
local OUTSIDE: { [string]: boolean } = {
	topic = true, topics = true, snoozed = true, usage = true, mac = true, settings = true, devices = true,
}

local held: { address: string, at: number }? = nil

local function decode(s: string): string
	return (string.gsub(s, "%%(%x%x)", function(hex: string): string
		return string.char(tonumber(hex, 16) :: number)
	end))
end

-- The address a link names, or nil when it is not one this takes.
function M.address(url: string): string?
	if string.sub(url, 1, #PREFIX) ~= PREFIX then
		return nil
	end
	local raw = string.match(string.sub(url, #PREFIX + 1), "^[^?#]*") or ""
	local address = decode((string.gsub(raw, "/+$", "")))
	local kind = string.match(address, "^(%a[%a%-]*)")
	if not kind or not OUTSIDE[kind] or string.find(address, "[%c]") then
		return nil
	end
	return address
end

local function try(address: string): boolean
	local t = deeplink.resolve(address, "link")
	if not t or t.switch or t.refuse then
		return false
	end
	local ok, words = deeplink.open(address, "link")
	if ok and words and words ~= "" then
		S.show_toast(words)
	end
	return ok
end

local function redraw()
	local h: any = host
	if h.invalidate then
		h.invalidate()
	end
end

-- The kept link is tried again until its place is here or HOLD is up. Each
-- try redraws, so that a pad that has only just started reads its topics.
local function wait()
	local h: any = host
	if not h.after then
		return
	end
	h.after(TICK, function()
		local w = held
		if not w then
			return
		end
		deeplink.begin()
		if try(w.address) then
			held = nil
		elseif clock.uptime() - w.at > HOLD then
			held = nil
			S.show_toast("That isn’t on this pad now.")
		else
			wait()
		end
		redraw()
	end)
end

-- A URL that opened the app. True when it was a link to a place, whether
-- or not the place is here yet.
function M.open_url(url: string): boolean
	local address = M.address(url)
	if not address then
		return false
	end
	deeplink.begin()
	if try(address) then
		held = nil
	else
		local waiting = held ~= nil
		held = { address = address, at = clock.uptime() }
		if not waiting then
			wait()
		end
	end
	redraw()
	return true
end

-- Whether a link is waiting for its place.
function M.waiting(): boolean
	return held ~= nil
end

return M
