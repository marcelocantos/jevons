--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- The AI providers' marks, exactly as the T3 Code usage plugin draws them
-- (owner, 2026-12-13: "the same SVGs that we use on the T3 Code plugin"),
-- in their own colours (one saturated, below). Luau cannot draw an SVG, so each was drawn once
-- into pixels (providermarks.luau, made by internal/padmod/providermarks)
-- and is drawn here as one image op where the host can (picture.luau): as a
-- rectangle per run of pixels the meter's marks were 2,700 ops in every
-- view, and typing lagged.
-- A provider the plugin has no mark for is a grey disc with the first
-- letter of its name, so its group still says whose it is.

local pictures: { [string]: any } = require("providermarks")
local picture = require("picture")

local M = {}

-- A mark drawn with its colours saturated by this much. Antigravity's
-- gradient is soft enough that at the bar's size it read much like its grey
-- (owner, 2026-12-24: "just enough to make it clearly colorful"). The other
-- marks are solid orange or black and stand well clear of the grey.
local SATURATE: { [string]: number } = { antigravity = 1.3 }

-- The pixels with each colour's HSV saturation multiplied, up to full; its
-- hue, value and coverage are unchanged.
local function saturated(pixels: string, factor: number): string
	return (string.gsub(pixels, "(%x%x)(%x%x)(%x%x)(%x%x)", function(r: string, g: string, b: string, a: string): string
		local c = { tonumber(r, 16) :: number, tonumber(g, 16) :: number, tonumber(b, 16) :: number }
		local hi, lo = math.max(c[1], c[2], c[3]), math.min(c[1], c[2], c[3])
		local k = if hi > lo then math.min(factor, hi / (hi - lo)) else 1
		return string.format("%02x%02x%02x", math.floor(hi - (hi - c[1]) * k + 0.5), math.floor(hi - (hi - c[2]) * k + 0.5), math.floor(hi - (hi - c[3]) * k + 0.5)) .. a
	end))
end

for key, factor in SATURATE do
	local pic = pictures[key]
	if pic then
		pictures[key] = { size = pic.size, pixels = saturated(pic.pixels, factor) }
	end
end

local WHITE = "#FFFFFF"
-- A mark for a reading that is not current: the mark's own shape, all in
-- this grey (each pixel keeps how much of it the mark covers).
local GREY = "9AA4B2"
local FALLBACK = "#6B7280"

-- Provider ids folded onto the marks, for the spend trend's legend only: its
-- rows are jevons's own co-author tallies, not the meter's. The usage bars
-- pass the company the meter served and need none of this.
local COMPANY: { [string]: string } = {
	claude = "anthropic",
	claudeagent = "anthropic",
	anthropic = "anthropic",
	bedrock = "anthropic",
	codex = "openai",
	openai = "openai",
	cursor = "cursor",
	grok = "xai",
	xai = "xai",
	antigravity = "antigravity",
}

-- The mark a provider id (or a driver, such as "claudeAgent") is drawn
-- with: a trailing account number is dropped, so "claudeAgent2" is Claude.
function M.key(provider: any): string
	local id = string.lower(tostring(provider or ""))
	return COMPANY[id] or COMPANY[(string.gsub(id, "%d+$", ""))] or id
end

-- A provider's mark as ops, size points square with its top-left corner
-- at (x, y). grey: drawn for a reading that is not current.
function M.ops(provider: any, size: number, x: number?, y: number?, grey: boolean?): { any }
	local key = M.key(provider)
	local at = { x = x or 0, y = y or 0 }
	local pic = pictures[key]
	local drawn = if type(pic) == "table"
		then picture.ops("mark:" .. key, pic.size, pic.pixels, at.x, at.y, size, size, if grey then GREY else nil)
		else nil
	if drawn then
		return drawn
	end
	local letter = string.upper(string.sub(key, 1, 1))
	return { { op = "group", translate = at, scale = size / 24, ops = {
		{ op = "circle", x = 12, y = 12, r = 12, fill = if grey then "#" .. GREY else FALLBACK },
		{ op = "text", text = if letter ~= "" then letter else "?", x = 0, y = 0, w = 24, h = 24, size = 14, color = WHITE, align = "center", valign = "center", weight = "bold" },
	} } }
end

return M
