--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Whose words these are. Someone else in the room is heard too ("So I'm
-- in a chair" landed in a dictation, 2026-12-23): only the owner's words
-- go in the draft, start the pause again, count against the quiet limit
-- or say a command. The owner is a man and everyone else in the house is
-- a woman, so the voice's pitch tells them apart.
--
-- The host measures (VoicePitch.java): it groups the recogniser's words
-- into spans of speech (a span ends at a pause or where the recogniser's
-- speaker label changes) and gives each the median pitch of its voiced
-- audio and how long was voiced. Here each span is judged:
--
--   * A speaker label with a second or more of voice is judged as a whole,
--     by its weighted median pitch, and its spans follow it: the owner's
--     own rise at the end of a sentence is still his.
--   * Against that, a long span far off the other side of the line is
--     judged by itself: a label the recogniser gave two voices.
--   * Without a label (one voice in the clip, or none given), a span is
--     judged by its own pitch.
--   * Too little voice to measure: the owner's. A missed word of someone
--     else is a smaller harm than a lost word of the owner's, and a lost one
--     can be put back (the hint, voice.luau).
--
-- The line is the owner's own pitch times RATIO, held to [LOW, HIGH].
-- Until the owner's pitch is known it is an adult man's (DEFAULT_HZ).
-- It is learnt from the owner's dictations (owner_pitch, a fact on the
-- device database that every device shares through the service,
-- remembered.go): one row per dictation, in SLOTS slots, so the profile is
-- the most recent of them, the same on the Fold and on Pippa.
--
-- Measured on LibriVox readers (LibriSpeech dev-clean, 19 men and 20
-- women) through Soniox and the same Java code: docs in the commit and
-- internal/webpad/luau/owner_test.mjs.

local facts = require("facts")
local clock = require("clock")

local M = {}

M.DEFAULT_HZ = 120
local RATIO = 1.35
local LOW, HIGH = 150, 200
-- Less voice than this in a span is not judged by itself.
local MIN_VOICED = 0.2
-- A speaker label with this much voice is judged as a whole.
local SPEAKER_VOICED = 1.0
-- A span against its speaker's verdict: this much voice, and this far
-- across the line.
local APART_VOICED, APART = 0.6, 1.2
-- The profile: how many dictations it keeps, and how much it needs before
-- it is used instead of the default.
local SLOTS = 48
local LEARN_VOICED = 1.0
local PROFILE_SECONDS, PROFILE_ROWS = 20, 3
-- The owner's pitch is held to this: a profile led astray stays a man's.
local OWNER_LOW, OWNER_HIGH = 80, 165

local cached: { hz: number, seconds: number, rows: number }? = nil
facts.on_restored(function()
	cached = nil
end)

local function weighted_median(pairs: { { number } }): number?
	if #pairs == 0 then return nil end
	table.sort(pairs, function(a, b) return a[1] < b[1] end)
	local total = 0
	for _, p in pairs do total += p[2] end
	local acc = 0
	for _, p in pairs do
		acc += p[2]
		if acc >= total / 2 then return p[1] end
	end
	return pairs[#pairs][1]
end

-- The owner's pitch as learnt: {hz, seconds, rows}; hz is the default until
-- there is enough.
function M.profile(): { hz: number, seconds: number, rows: number }
	if cached then return cached end
	local rows = facts.query("SELECT hz, seconds FROM owner_pitch", {})
	local pairs: { { number } } = {}
	local seconds = 0
	for _, r in rows or {} do
		local hz, s = tonumber(r.hz), tonumber(r.seconds)
		if hz and s and hz > 0 and s > 0 then
			table.insert(pairs, { hz, s })
			seconds += s
		end
	end
	local hz = M.DEFAULT_HZ
	if #pairs >= PROFILE_ROWS and seconds >= PROFILE_SECONDS then
		hz = math.clamp(weighted_median(pairs) :: number, OWNER_LOW, OWNER_HIGH)
	end
	local p = { hz = hz, seconds = seconds, rows = #pairs }
	if rows ~= nil then cached = p end
	return p
end

-- The pitch above which a voice is not the owner's.
function M.line(hz: number?): number
	return math.clamp((hz or M.profile().hz) * RATIO, LOW, HIGH)
end

local function measured(s: any): boolean
	return type(s.hz) == "number" and s.hz > 0 and type(s.voiced) == "number" and s.voiced >= MIN_VOICED
end

-- Each span's verdict, in order: true for the owner's. owner_hz: the
-- owner's pitch (the profile's when nil).
function M.judge(spans: { any }, owner_hz: number?): { boolean }
	local line = M.line(owner_hz)
	local by: { [string]: { { number } } } = {}
	for _, s in spans do
		if type(s.speaker) == "string" and s.speaker ~= "" and type(s.hz) == "number" and s.hz > 0
			and type(s.voiced) == "number" and s.voiced > 0 then
			by[s.speaker] = by[s.speaker] or {}
			table.insert(by[s.speaker], { s.hz, s.voiced })
		end
	end
	local speaker: { [string]: boolean } = {}
	for k, pairs in by do
		local voiced = 0
		for _, p in pairs do voiced += p[2] end
		if voiced >= SPEAKER_VOICED then
			speaker[k] = (weighted_median(pairs) :: number) <= line
		end
	end
	local out: { boolean } = {}
	for _, s in spans do
		local mine: boolean
		local whole = if type(s.speaker) == "string" then speaker[s.speaker] else nil
		local long = measured(s) and s.voiced >= APART_VOICED
		if whole == true then
			mine = not (long and s.hz > line * APART)
		elseif whole == false then
			mine = long and s.hz < line / APART
		else
			mine = not measured(s) or s.hz <= line
		end
		table.insert(out, mine)
	end
	return out
end

local function trim(s: string): string
	return (string.match(s, "^%s*(.-)%s*$") :: string)
end

-- The owner's words of a speech event: ev.text keeps only the spans judged
-- the owner's. Returns what was left out, in order, or nil when nothing was
-- (or the event carries no spans, or they do not spell its text, when
-- everything is kept). whole is the text before.
function M.filter(ev: any): ({ string }?, string?)
	if type(ev) ~= "table" or type(ev.text) ~= "string" or type(ev.spans) ~= "table" or #ev.spans == 0 then
		return nil, nil
	end
	local all: { string } = {}
	for _, s in ev.spans do
		if type(s) ~= "table" or type(s.text) ~= "string" then return nil, nil end
		table.insert(all, s.text)
	end
	local whole = trim(table.concat(all))
	if whole ~= trim(ev.text) then
		-- The spans are of other words than these: nothing is judged.
		return nil, nil
	end
	local verdicts = M.judge(ev.spans)
	local kept: { string } = {}
	local left: { string } = {}
	for i, s in ev.spans do
		if verdicts[i] then
			table.insert(kept, s.text)
		elseif trim(s.text) ~= "" then
			table.insert(left, trim(s.text))
		end
	end
	if #left == 0 then return nil, nil end
	local text = trim(table.concat(kept))
	-- What follows a span left out starts with its own space.
	text = (string.gsub(text, "%s+", " "))
	ev.text = text
	return left, whole
end

-- A slot for a dictation: the same id always lands in the same one.
local function slot(id: string): number
	local h = 0
	for i = 1, #id do
		h = (h * 31 + string.byte(id, i)) % 2147483647
	end
	return h % SLOTS
end

-- The owner's voice in these spans: its weighted median pitch and seconds
-- voiced, or nil for too little. Only the spans whose verdict is true.
function M.voice(spans: { any }, verdicts: { boolean }?): (number?, number)
	local pairs: { { number } } = {}
	local seconds = 0
	for i, s in spans do
		if (verdicts == nil or verdicts[i]) and type(s) == "table" and measured(s) then
			table.insert(pairs, { s.hz, s.voiced })
			seconds += s.voiced
		end
	end
	if seconds < LEARN_VOICED then return nil, seconds end
	return weighted_median(pairs), seconds
end

-- Learns the owner's pitch from a dictation's spans: those judged his, or
-- (mine) those the owner said were his by putting them back. id: the
-- dictation's own id. Says whether a row was written.
function M.learn(id: string, spans: { any }, mine: boolean?): boolean
	if id == "" or type(spans) ~= "table" then return false end
	local hz, seconds = M.voice(spans, if mine then nil else M.judge(spans))
	if hz == nil then return false end
	local ok = facts.exec([[INSERT INTO owner_pitch (slot, hz, seconds, at) VALUES (?, ?, ?, ?)
		ON CONFLICT(slot) DO UPDATE SET hz = excluded.hz, seconds = excluded.seconds, at = excluded.at]],
		{ slot(id .. (if mine then "/mine" else "")), math.floor(hz * 10 + 0.5) / 10, math.floor(seconds * 100 + 0.5) / 100, clock.choice_ms() })
	cached = nil
	return ok
end

-- A phrase the device heard (ears.luau) with the pitch of its stretch:
-- whether another voice said it. Too little voice: not judged (false).
function M.other_phrase(ev: any): boolean
	return type(ev) == "table" and type(ev.hz) == "number" and type(ev.voiced) == "number"
		and ev.voiced >= 0.3 and ev.hz > M.line() * APART
end

return M
