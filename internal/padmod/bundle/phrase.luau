--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- The one way the bundle reads a spoken phrase before comparing it with a
-- command. A recogniser adds what the owner never said: a full stop, an
-- em dash ("This is my home—", 2026-12-22, which went to the agent as a
-- message and saved nothing), an ellipsis, curly quotes. Every place that
-- matches a phrase exactly goes through here, so the next punctuation mark
-- a recogniser invents is fixed once.
--
-- The match stays exact: only what carries no words is removed. "this is
-- my home" with something said beside it is still not the command.

local M = {}

-- Spaces that are not " ".
local SPACES: { [number]: boolean } = {
	[0xA0] = true, [0x1680] = true, [0x2028] = true, [0x2029] = true, [0x202F] = true, [0x205F] = true, [0x3000] = true,
}
-- Zero-width marks and the soft hyphen: nothing is said by them.
local INVISIBLE: { [number]: boolean } = {
	[0xAD] = true, [0x200B] = true, [0x200C] = true, [0x200D] = true, [0x2060] = true, [0xFEFF] = true,
}
-- Punctuation with an ASCII sibling, by code point.
local FOLDS: { [number]: string } = {
	-- apostrophes and single quotes
	[0x2018] = "'", [0x2019] = "'", [0x201A] = "'", [0x201B] = "'", [0x2032] = "'", [0x2B9] = "'", [0x2BC] = "'", [0xB4] = "'",
	-- double quotes, guillemets
	[0x201C] = '"', [0x201D] = '"', [0x201E] = '"', [0x201F] = '"', [0x2033] = '"',
	[0xAB] = '"', [0xBB] = '"', [0x2039] = "'", [0x203A] = "'",
	-- dashes and minus
	[0x2212] = "-", [0x2E3A] = "-", [0x2E3B] = "-", [0xFE58] = "-", [0xFE63] = "-", [0xFF0D] = "-",
	-- ellipses
	[0x2025] = "...", [0x2026] = "...",
	-- inverted and full-width marks
	[0xA1] = "!", [0xBF] = "?", [0xFF01] = "!", [0xFF1F] = "?", [0xFF0C] = ",", [0x3001] = ",", [0x3002] = ".",
	[0xFF0E] = ".", [0xFF1A] = ":", [0xFF1B] = ";",
	[0x203C] = "!", [0x2047] = "?", [0x2048] = "?", [0x2049] = "!", [0x203D] = "?",
}

-- The ASCII a code point reads as, or nil when it is itself.
local function fold_one(code: number): string?
	if code >= 0x2000 and code <= 0x200A then
		return " "
	end
	if SPACES[code] then
		return " "
	end
	if INVISIBLE[code] then
		return ""
	end
	local folded = FOLDS[code]
	if folded then
		return folded
	end
	-- Hyphens, dashes, bars (U+2010..2015).
	if code >= 0x2010 and code <= 0x2015 then
		return "-"
	end
	-- The rest of General Punctuation (bullets, daggers, per mille,
	-- prime marks) and the CJK and half-width marks: a stop that is no
	-- word.
	if (code >= 0x2016 and code <= 0x205E) or (code >= 0x3003 and code <= 0x3011) or (code >= 0xFF02 and code <= 0xFF0F)
		or (code >= 0xFF1C and code <= 0xFF20) or code == 0xA7 or code == 0xB6 or code == 0xB7 or code == 0x2022 then
		return "."
	end
	return nil
end

-- Lower case, with each non-ASCII mark of punctuation or space read as
-- its ASCII form: curly quotes straight, dashes "-", an ellipsis "...",
-- other marks ".", unusual spaces " ", zero-width marks gone. Letters,
-- digits and text that is not valid UTF-8 are left as they are.
function M.fold(text: string): string
	local flat = string.lower(text)
	if not string.find(flat, "[\128-\255]") then
		return flat
	end
	if not utf8.len(flat) then
		return flat
	end
	local out: { string } = {}
	for _, code in utf8.codes(flat) do
		if code < 128 then
			table.insert(out, string.char(code))
		else
			table.insert(out, fold_one(code) or utf8.char(code))
		end
	end
	return table.concat(out)
end

-- Sounds a recogniser writes for a pause, said before a command.
local FILLERS = { "um", "umm", "uh", "uhh", "er", "erm", "ah", "ahh", "eh", "hm", "hmm", "mm", "mmm" }

-- The phrase as a command is compared with: folded, trimmed of every space
-- and mark of punctuation at either end, inner runs of space made one. It
-- keeps what is said ("don't tell my wife" keeps its apostrophe). Compare
-- the result with == against the phrase spelt as in the table.
function M.normal(text: string): string
	local flat = M.fold(text)
	flat = string.gsub(flat, "^[%s%p]+", "")
	flat = string.gsub(flat, "[%s%p]+$", "")
	flat = string.gsub(flat, "%s+", " ")
	return flat
end

-- normal(), without the fillers ("um, this is home") said ahead of it.
function M.command(text: string): string
	local said = M.normal(text)
	while true do
		local word, rest = string.match(said, "^(%a+)[%s%p]+(.*)$")
		if word == nil or table.find(FILLERS, word) == nil then
			break
		end
		said = M.normal(rest)
	end
	return said
end

return M
