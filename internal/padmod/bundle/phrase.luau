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

-- Sounds a recogniser writes down from a room, a breath or a cough. They are
-- no words: a turn of nothing else is no turn, and one beside real words is
-- no reason to wait longer for more.
local NOISE_WORDS = {
	"um", "umm", "uh", "uhh", "er", "erm", "ah", "ahh", "eh", "oh", "hm", "hmm", "mm", "mmm", "mhm", "huh",
	"ahem", "ha", "hah", "hmph", "tsk", "heh",
}
-- The words inside a tag a recogniser may put where it heard a sound that
-- was not speech: "[cough]", "<coughing>", "(clears throat)", "*sniff*".
-- A bracket holding anything else ("(see below)") is the owner's.
local SOUND_TAG_WORDS = {
	"cough", "coughs", "coughing", "coughed", "ahem", "clears", "clearing", "throat", "sniff", "sniffs", "sniffle",
	"sniffles", "sneeze", "sneezes", "sneezing", "breath", "breathing", "breathes", "sigh", "sighs", "noise", "noises",
	"laugh", "laughs", "laughter", "inaudible", "silence", "music", "static", "background", "sound", "sounds",
}

local function is_member(list: { string }, word: string): boolean
	return table.find(list, word) ~= nil
end

-- The words of a text as a list: folded to lower case, punctuation read as
-- a space.
local function word_list(text: string): { string }
	local words: { string } = {}
	for word in string.gmatch((string.gsub(M.fold(text), "[^%w\128-\255']+", " ")), "%S+") do
		table.insert(words, word)
	end
	return words
end

-- Whether a tag's inside names only sounds.
local function sound_tag(inside: string): boolean
	local words = word_list(inside)
	if #words == 0 then
		return false
	end
	for _, word in words do
		if not is_member(SOUND_TAG_WORDS, word) then
			return false
		end
	end
	return true
end

-- What the owner said, without the sounds a recogniser wrote for what they
-- did not: a tag for a cough ("[cough]", "<cough>", "(coughs)", "*cough*"),
-- "ahem", and text that is nothing but punctuation or noise words ("Um.",
-- "...") is nothing at all. Words beside such a sound are kept as they were.
function M.clip(text: string): string
	local clipped = text
	for _, open_close in { "%b[]", "%b<>", "%b()" } do
		clipped = string.gsub(clipped, open_close, function(tag: string): string
			return if sound_tag(string.sub(tag, 2, -2)) then " " else tag
		end)
	end
	clipped = string.gsub(clipped, "%*([^%*]+)%*", function(inside: string): string
		return if sound_tag(inside) then " " else "*" .. inside .. "*"
	end)
	-- "ahem" and the comma that follows it, whatever the case.
	clipped = string.gsub(clipped, "%f[%w][Aa][Hh][Ee][Mm]%f[%W][,%.]?", " ")
	if clipped ~= text then
		clipped = string.gsub(clipped, "%s+", " ")
		clipped = string.gsub(clipped, " ([,%.;:!%?])", "%1")
		clipped = string.gsub(clipped, "^[%s,;:%.]+", "")
		clipped = string.gsub(clipped, "^%s+", "")
		clipped = string.gsub(clipped, "%s+$", "")
	end
	local words = word_list(clipped)
	for _, word in words do
		if not is_member(NOISE_WORDS, word) then
			return clipped
		end
	end
	return ""
end

-- Tidying: what a recogniser writes when it mishears the owner's
-- speech rhythm, put right when a dictation's words settle in the draft
-- (turn.luau), never while they are still coming. The owner, 2026-12-25:
-- "a" is heard as "uh" and "an" as "um". Three narrow rules, and anything
-- they are not sure of is left exactly as written:
--   1. A determiner written twice ("the the", "a a") is written once.
--   2. "uh" or "um" that can only be a hesitation is taken out: one with
--      its own punctuation ("so, uh, we"), one at the end, one before a
--      word no article goes before ("uh we"), or after a word no article
--      follows ("the uh thing").
--   3. "uh" or "um" before a noun the lists below know, where an article
--      belongs, is that article: "a" or "an" by the sound that follows.
-- Words inside double quotes or backticks, and anything that looks like
-- code, are never touched. TIDY is the rules' version, written on every
-- dictation they ran over (facts.luau, dictation.cleanup), so a change
-- the owner makes later can be put down to the right rules. It goes up
-- whenever a rule or a list here changes what any text becomes.
M.TIDY = 1

local function set(words: string): { [string]: boolean }
	local out: { [string]: boolean } = {}
	for word in string.gmatch(words, "%S+") do
		out[word] = true
	end
	return out
end

local TIDY_FILLERS = set("uh um uhh umm")
local TIDY_DOUBLED = set("the a an")
-- No article goes before these: "uh" before one is a hesitation.
local NO_ARTICLE_BEFORE = set([[
	the a an this that these those my your his her its our their some any no every each another other all both
	i i'm i'll i've i'd you you're you'll you've we we're we'll we've they they're they'll he he's she she's it it's
	me him us them is are was were am be been isn't aren't wasn't do does did don't doesn't didn't have has had
	will would can could should shall may might must can't won't wouldn't couldn't shouldn't let let's
	and or but so because if when while then than whether what which who how why where there there's here here's
	in on at to for of with from by about as into like not never always also just still already again too
	now today yes yeah yep no nope okay ok well please maybe probably actually basically
]])
-- No article comes after these: "uh" after one is a hesitation.
local NO_ARTICLE_AFTER = set([[
	the a an this that these those my your his its our their some any no every each another
	i we they he she i'll we'll they'll you'll he'll she'll it'll
	will would can could should shall may might must can't won't wouldn't couldn't shouldn't don't doesn't didn't
]])
-- A noun often stands bare after these ("for example", "in case", "by
-- default", "at home"): what follows may need no article at all.
local BARE_AFTER = set("in on at by for of to from per under over off out")
-- An article before one of these begins a noun phrase by itself.
local QUANTITY = set("few little lot bit couple bunch while")
-- Singular nouns that take an article, and are not also everyday verbs.
local NOUNS = set([[
	thing problem question bug file branch second minute moment way day week month year chance word page line row
	table column card topic thread worker task job tool server service device phone tablet screen window tab menu
	key script function method class module package version feature summary document diagram picture photo video
	reminder button list number name message person place case kind sort type piece part pair series reason
	mistake difference solution situation system database repo repository folder directory field value variable
	string parameter flag setting item event object hammer car battery charger house room door meeting
	option issue error idea example agent app hour icon email account entry argument image interface instance
	endpoint exception answer
]])
-- Nouns that are verbs as often ("a test", "to test"): only after a word
-- that takes a thing ("have uh look", never "let's uh look").
local NOUN_OR_VERB = set([[
	test look run build check fix change note plan review commit release report update call request merge patch
	push pull start stop break try go guess comment design log record search query view link copy backup restart
	install deploy diff fork sync scan crash delay wait filter
]])
local TAKES_A_THING = set([[
	have has had got get gets need needs want wants is was it's that's there's here's with without as like into
	make makes made take takes took give gives gave write wrote add added create created do did done
]])
-- Words that describe a noun: an article before one, with a known noun or
-- another of these after it, begins a noun phrase.
local DESCRIBES = set([[
	new good different single quick small big long short better similar separate certain particular whole great
	real simple specific proper bad nice huge large tiny minor major first second third final rough clear clean
	fresh full brief detailed dedicated random temporary typical general common possible potential hard
	easy old extra existing actual entire important interesting obvious additional alternative
]])

-- Letters whose names begin with a vowel sound: "an MCP server".
local AN_LETTERS = set("A E F H I L M N O R S X")

-- "a" or "an" before this word, as written (its case tells an acronym), or
-- nil when the sound is not certain.
local function article_before(word: string): string?
	if word == "" or string.find(word, "[\128-\255]") then
		return nil
	end
	if not string.find(word, "^%a") or #word == 1 then
		return nil
	end
	local first = string.upper(string.sub(word, 1, 1))
	if string.find(word, "^[%u%d]+$") then
		-- Capitals: said as letters when no vowel could make them a word.
		if not string.find(word, "[AEIOUY]") then
			return if word == "SQL" then nil elseif AN_LETTERS[first] then "an" else "a"
		elseif string.find(first, "[AIO]") then
			return "an"
		elseif first == "U" then
			return if #word <= 3 then "a" else nil
		elseif AN_LETTERS[first] then
			return nil -- NASA or FAQ: a word or its letters
		end
		return "a"
	end
	local w = string.lower(word)
	for _, silent in { "hour", "honest", "honor", "honour", "heir" } do
		if string.sub(w, 1, #silent) == silent then
			return "an"
		end
	end
	if string.find(w, "^unid") then
		return nil -- unidentified, unidirectional
	end
	if (string.find(w, "^uni") and not string.find(w, "^uni[nm]")) or string.find(w, "^us[eau]") or string.find(w, "^ut[ie]")
		or string.find(w, "^ub[iu]") or string.find(w, "^eu") or string.find(w, "^ew") or w == "one" or string.find(w, "^one%-")
		or string.find(w, "^once") then
		return "a"
	end
	return if string.find(w, "^[aeiou]") then "an" else "a"
end

-- Whether a word as written looks like code or a name of a thing in code,
-- not a word of a sentence.
local function code_like(word: string): boolean
	return string.find(word, "[_/\\=<>{}%[%]()@#$%%^&*+|~]") ~= nil or string.find(word, "%w[%.:]%w") ~= nil
		or string.find(word, "%l%u") ~= nil or (string.find(word, "%a") ~= nil and string.find(word, "%d") ~= nil)
end

local MAX_TIDIED = 8000

-- The text tidied, and what was changed: a list of { was, now } in the
-- order written ("uh" to "a"; "uh" to ""; "the the" to "the"), or nil when
-- nothing was, and then the text is the one given, byte for byte.
function M.tidy(text: string): (string, { { was: string, now: string } }?)
	if #text > MAX_TIDIED or not string.find(text, "%S") then
		return text, nil
	end
	-- Each word as written, with the space before it.
	local words: { any } = {}
	local at = 1
	local quoted, ticked = false, false
	while true do
		local first, last = string.find(text, "%S+", at)
		if not first then
			break
		end
		local raw = string.sub(text, first, last)
		local flat = M.fold(raw)
		local lead, core, trail = string.match(flat, "^(%p*)(.-)(%p*)$")
		-- Inside double quotes or backticks, the marks' own words included.
		local _, quotes = string.gsub(flat, '"', "")
		local _, ticks = string.gsub(raw, string.char(96), "")
		local held = quoted or ticked or quotes > 0 or ticks > 0
		if quotes % 2 == 1 then quoted = not quoted end
		if ticks % 2 == 1 then ticked = not ticked end
		table.insert(words, {
			gap = string.sub(text, at, first - 1), raw = raw, lead = lead, core = core, trail = trail,
			held = held or code_like(raw),
		})
		at = last + 1
	end
	local tail = string.sub(text, at)
	if #words < 2 then
		return text, nil
	end
	local changes: { { was: string, now: string } } = {}
	local kept: { any } = {}
	-- The word as written without the marks around it.
	local function bare(w: any): string
		return (string.match(w.raw, "^%p*(.-)%p*$") :: string)
	end
	local function stops(trail: string): boolean
		return string.find(trail, "[%.!%?]") ~= nil and not string.find(trail, "%.%.")
	end
	-- Whether an article before words[i] begins a noun phrase the lists know.
	local function noun_phrase(i: number, after: string?): boolean
		local w = words[i]
		if not w or w.held or w.lead ~= "" then
			return false
		end
		if QUANTITY[w.core] or NOUNS[w.core] then
			return true
		end
		if NOUN_OR_VERB[w.core] then
			return after ~= nil and TAKES_A_THING[after] == true
		end
		-- (Capitals said as letters describe one too: "an MCP server".)
		if (DESCRIBES[w.core] or string.find(bare(w), "^%u%u+$") ~= nil) and w.trail == "" then
			local n = words[i + 1]
			return n ~= nil and not n.held and n.lead == ""
				and (NOUNS[n.core] or NOUN_OR_VERB[n.core] or DESCRIBES[n.core]) == true
		end
		return false
	end
	for i, w in words do
		local prev = kept[#kept]
		local nxt = words[i + 1]
		local filler = not w.held and w.lead == "" and TIDY_FILLERS[w.core] == true
		-- "drop": a hesitation; "article": the article it was; nil: left.
		local verdict: string? = nil
		local article: string? = nil
		if filler then
			-- What it follows, when nothing but a space parts them.
			local after: string? = if prev and prev.trail == "" then prev.core else nil
			if w.trail ~= "" or nxt == nil then
				verdict = "drop"
			elseif nxt.held or nxt.lead ~= "" then
				verdict = nil
			elseif NO_ARTICLE_BEFORE[nxt.core] or TIDY_FILLERS[nxt.core] then
				verdict = "drop"
			elseif after ~= nil and NO_ARTICLE_AFTER[after] then
				verdict = "drop"
			elseif (after == nil or not BARE_AFTER[after]) and noun_phrase(i + 1, after) then
				article = article_before(bare(nxt))
				verdict = if article then "article" else nil
			end
		end
		if verdict == "article" and article then
			local written = string.match(w.raw, "^%a+") :: string
			local now = if string.find(written, "^%u") then string.upper(string.sub(article, 1, 1)) .. string.sub(article, 2) else article
			table.insert(changes, { was = written, now = now })
			w.raw, w.core = now, article
			table.insert(kept, w)
		elseif verdict == "drop" then
			local written = string.match(w.raw, "^%a+") :: string
			table.insert(changes, { was = written, now = "" })
			if stops(w.trail) and prev and not stops(prev.trail) then
				-- Its full stop ends the sentence it trailed: "so, um." is "so."
				prev.raw = string.gsub(prev.raw, "[,;:]+$", "") .. string.match(w.raw, "^%a+(.*)$")
				prev.trail = w.trail
			end
			-- The space before it goes with it; a line break there is kept.
			if nxt then
				if prev == nil then
					nxt.gap = w.gap
				elseif string.find(w.gap, "\n", 1, true) and not string.find(nxt.gap, "\n", 1, true) then
					nxt.gap = w.gap
				end
				-- A sentence it began begins with the next word.
				if string.find(written, "^%u") and (prev == nil or stops(prev.trail)) and string.find(nxt.raw, "^%l") and not nxt.held then
					nxt.raw = string.upper(string.sub(nxt.raw, 1, 1)) .. string.sub(nxt.raw, 2)
				end
			end
		elseif prev and not w.held and not prev.held and TIDY_DOUBLED[w.core] and prev.core == w.core
			and prev.trail == "" and w.lead == "" and string.find(bare(w), "^%l+$") then
			-- The same determiner again: written once, with the second's marks.
			table.insert(changes, { was = bare(prev) .. " " .. bare(w), now = bare(prev) })
			prev.raw = prev.raw .. (string.match(w.raw, "^%a+(.*)$") :: string)
			prev.trail = w.trail
		else
			table.insert(kept, w)
		end
	end
	if #changes == 0 or #kept == 0 then
		return text, nil
	end
	local out: { string } = {}
	for _, w in kept do
		table.insert(out, w.gap)
		table.insert(out, w.raw)
	end
	table.insert(out, tail)
	local tidied = table.concat(out)
	if tidied == text then
		return text, nil
	end
	return tidied, changes
end

-- The words that count: a text's words in order, folded, without the noise
-- words. Two texts with the same words here have nothing new between them,
-- however their punctuation or capitals changed.
function M.counted(text: string): string
	local kept: { string } = {}
	for _, word in word_list(text) do
		if not is_member(NOISE_WORDS, word) then
			table.insert(kept, word)
		end
	end
	return table.concat(kept, " ")
end

-- Whether nothing in the text is a word: no letters or digits at all, or
-- only noise words.
function M.noise(text: string): boolean
	return M.counted(text) == ""
end

return M
