--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Alert sounds (docs/design/applets.md, "Sounds"): one small synthesiser
-- and the named sounds made with it. A sound is a few notes, described by
-- what an ear picks out from across a room: how many, in what rhythm,
-- going up or down, and what it seems to be made of. Most people cannot
-- name a pitch, so pitch is never all that tells two sounds apart. Each
-- opens with a note that wakes the ear and follows it with notes that
-- confirm it.
--
-- When a sound plays is soundturn.luau's business, not this module's.

local M = {}

local picture = require("picture")

type Note = { at: number, ms: number, hz: number }
export type Sound = {
	key: string, id: string?, name: string, words: string,
	notes: { Note }, ms: number, character: string, volume: number,
}

local RATE = 48000
-- Nothing is longer than this, so an alert is never in the way for long.
local MAX_MS = 2000
local MAX_NOTES = 8
-- A note starts and ends at this level, too quiet to hear, so no edge
-- clicks and no tail is cut off.
local QUIET = 1e-4
-- What a held note has faded to when it lets go.
local SUSTAIN = 0.2
-- Made sounds kept, each up to 256 KB of text.
local MAX_KEPT = 10

-- The words an agent may use. Anything else falls back to the first.
local PITCHES: { [string]: number } = { middle = 1000, low = 700, high = 1400 }
local PACES: { [string]: number } = { medium = 250, quick = 160, slow = 600 }
-- What each note is made of: {times the note's pitch, how loud, how fast it
-- dies}. attack is how long the note takes to swell, in ms. held: a note
-- longer than this sustains.
local CHARACTERS: { [string]: any } = {
	pure = { attack = 10, held = 220, partials = { { 1, 1, 1 } } },
	bell = { attack = 4, partials = { { 1, 1, 1 }, { 2, 0.45, 1.4 }, { 2.76, 0.3, 2 }, { 5.4, 0.1, 4 } } },
	-- A tap is over almost as it starts, whatever length its note is given.
	wood = { attack = 2, longest = 90, partials = { { 1, 1, 1 }, { 2.7, 0.4, 2 }, { 4.9, 0.15, 3 } } },
}
-- How long note i lasts and how long until the next starts, in beats.
local RHYTHMS: { [string]: (number) -> (number, number) } = {
	even = function(_i) return 0.8, 1 end,
	-- One, a wait, then the rest together.
	lead = function(i) return 0.8, if i == 1 then 2.8 else 1 end,
	pairs = function(i) return 0.8, if i % 2 == 0 then 2.4 else 1 end,
	-- Short short long, short short long.
	gallop = function(i) return if i % 3 == 0 then 1.9 else 0.7, if i % 3 == 0 then 3 else 1 end,
	-- One long note, then short ones.
	long = function(i) return if i == 1 then 3.6 else 0.8, if i == 1 then 4.6 else 1.2 end,
}
local DIRECTIONS: { [string]: (number, number) -> number } = {
	level = function(_i, _n) return 1 end,
	up = function(i, _n) return 2 ^ ((i - 1) / 3) end,
	down = function(i, _n) return 2 ^ (-(i - 1) / 3) end,
	-- High, low, high, low.
	seesaw = function(i, _n) return if i % 2 == 0 then 2 / 3 else 1 end,
}

-- "Three beeps" is the sound the owner called perfect (2026-12-22), sample
-- for sample: never change it. The volumes make the others as loud as it to
-- the ear, which is not the same as as tall.
--
-- The named sounds, in the order they are given out: early ones are the
-- most unlike each other. The service reads the ids and names from these
-- lines (soundnames.go), so each entry opens with them on one line.
M.list = {
	{ id = "three", name = "Three beeps", words = "The same beep three times",
		notes = 3, rhythm = "even", direction = "level", character = "pure", pace = 250, pitch = 1000, volume = 0.6 },
	{ id = "rising", name = "Rising", words = "Four quick notes going up",
		notes = 4, rhythm = "even", direction = "up", character = "pure", pace = 160, pitch = 800, volume = 0.6 },
	{ id = "bell", name = "Bell", words = "A slow bell, struck twice",
		notes = 2, rhythm = "even", direction = "level", character = "bell", pace = 640, pitch = 1050, volume = 0.7 },
	{ id = "knocking", name = "Knocking", words = "One knock, then four quick ones",
		notes = 5, rhythm = "lead", direction = "level", character = "wood", pace = 150, pitch = 850, volume = 0.95 },
	{ id = "cuckoo", name = "Cuckoo", words = "High and low, then again",
		notes = 4, rhythm = "pairs", direction = "seesaw", character = "pure", pace = 260, pitch = 1250, volume = 0.6 },
	{ id = "long", name = "Long, short, short", words = "One long note, then two short ones",
		notes = 3, rhythm = "long", direction = "level", character = "pure", pace = 170, pitch = 900, volume = 0.35 },
	{ id = "gallop", name = "Gallop", words = "Short, short, long, and again",
		notes = 6, rhythm = "gallop", direction = "level", character = "pure", pace = 130, pitch = 1100, volume = 0.45 },
	{ id = "falling", name = "Falling", words = "Four slow notes going down",
		notes = 4, rhythm = "even", direction = "down", character = "bell", pace = 320, pitch = 1600, volume = 0.85 },
}
M.DEFAULT = "three"

local by_id: { [string]: any } = {}
for _, s in M.list do
	by_id[s.id] = s
end

local function number(v: any, default: number, lo: number, hi: number): number
	local n = tonumber(v)
	if n == nil or n ~= n then return default end
	return math.clamp(n, lo, hi)
end

-- A field that is one of the table's words, or a number where it may be.
local function value(v: any, words: { [string]: number }, default: number, lo: number, hi: number): number
	if type(v) == "string" and words[v] then return words[v] end
	return number(v, default, lo, hi)
end

local function word(v: any, words: { [string]: any }, default: string): string
	return if type(v) == "string" and words[v] then v else default
end

-- Lays the notes out. Notes past MAX_MS are left off, never cut short.
local function lay(spec: any, id: string?, name: string, words: string): Sound
	local character = word(rawget(spec, "character"), CHARACTERS, "pure")
	local rhythm = word(rawget(spec, "rhythm"), RHYTHMS, "even")
	local direction = word(rawget(spec, "direction"), DIRECTIONS, "level")
	local beat = math.floor(value(rawget(spec, "pace"), PACES, PACES.medium, 60, 1000))
	local hz = math.floor(value(rawget(spec, "pitch"), PITCHES, PITCHES.middle, 200, 4000))
	local count = math.floor(number(rawget(spec, "notes"), 3, 1, MAX_NOTES))
	local volume = math.floor(number(rawget(spec, "volume"), 0.6, 0, 1) * 20 + 0.5) / 20
	local notes: { Note } = {}
	local at, total = 0, 0
	for i = 1, count do
		local length, gap = RHYTHMS[rhythm](i)
		-- A bell rings until the next stroke.
		if character == "bell" then length = gap * 0.96 end
		local ms = math.floor(math.min(beat * length, CHARACTERS[character].longest or MAX_MS))
		if at + ms > MAX_MS then break end
		table.insert(notes, { at = at, ms = ms, hz = math.clamp(math.floor(hz * DIRECTIONS[direction](i, count) + 0.5), 200, 4000) })
		total = at + ms
		at = math.floor(at + beat * gap)
	end
	return {
		id = id, name = name, words = words, notes = notes, ms = total, character = character, volume = volume,
		key = id or table.concat({ count, rhythm, direction, character, beat, hz, volume }, "/"),
	}
end

-- A run of one tone, given in numbers (applet.beep).
function M.run(hz: number, ms: number, volume: number, times: number, every: number): Sound
	local notes: { Note } = {}
	for i = 0, times - 1 do
		table.insert(notes, { at = i * every, ms = ms, hz = hz })
	end
	return { id = nil, name = "Beep", words = "", notes = notes, ms = (times - 1) * every + ms, character = "pure", volume = volume,
		key = string.format("run/%d/%d/%.2f/%d/%d", hz, ms, volume, times, every) }
end

-- A sound by its id or name, or made to order from a table of notes,
-- rhythm, direction, character, pace, pitch and volume. Anything it does
-- not know is the default sound: an alert is never silent for a typing slip.
function M.resolve(given: any): Sound
	if type(given) == "table" and getmetatable(given) == nil then
		local count = math.floor(number(rawget(given, "notes"), 3, 1, MAX_NOTES))
		local how = {}
		for _, k in { "rhythm", "direction", "character" } do
			local v = rawget(given, k)
			if type(v) == "string" and #v < 20 then table.insert(how, v) end
		end
		return lay(given, nil, "Made to order", table.concat({ count .. " notes", table.unpack(how) }, ", "))
	end
	local s = by_id[M.DEFAULT]
	if type(given) == "string" then
		local wanted = string.lower(given)
		for _, one in M.list do
			if one.id == wanted or string.lower(one.name) == wanted then s = one end
		end
	end
	return lay(s, s.id, s.name, s.words)
end

---------------------------------------------------------------- the samples

-- Adds a sine that starts at sample `from` of b with amplitude `level` and
-- phase `phase`, each sample `keep` times as loud as the last. Two
-- multiplications a sample, so a phone makes a whole sound in a few
-- hundredths of a second.
local function ring(b: buffer, from: number, count: number, turn: number, phase: number, level: number, keep: number)
	local two = 2 * keep * math.cos(turn)
	local square = keep * keep
	-- The two samples before the first.
	local y1 = level / keep * math.sin(phase - turn)
	local y2 = level / square * math.sin(phase - 2 * turn)
	local add, read = buffer.writef32, buffer.readf32
	for i = from * 4, (from + count - 1) * 4, 4 do
		local y = two * y1 - square * y2
		add(b, i, read(b, i) + y)
		y2, y1 = y1, y
	end
end

-- One note as samples between -1 and 1.
local function note(ms: number, hz: number, character: string, volume: number): (buffer, number)
	local quiet = QUIET / math.max(volume, 2 * QUIET)
	local n = math.floor(RATE * ms / 1000)
	local b = buffer.create(n * 4)
	local how = CHARACTERS[character]
	local rise = math.max(1, math.floor(RATE * math.min(how.attack, ms / 4) / 1000))
	local fall = n - rise
	local sum = 0
	for _, p in how.partials do
		if hz * p[1] < RATE / 2.5 then sum += p[2] end
	end
	for _, p in how.partials do
		if hz * p[1] < RATE / 2.5 then
			local turn, level = 2 * math.pi * hz * p[1] / RATE, p[2] / sum
			ring(b, 0, rise, turn, 0, level * quiet, quiet ^ (-1 / rise))
			local held = 0
			if how.held and ms > how.held then
				-- A long note is heard as long: it fades gently, then goes.
				held = fall - math.floor(RATE * 0.08)
				ring(b, rise, held, turn, turn * rise, level, SUSTAIN ^ (1 / held))
				level *= SUSTAIN
			end
			-- A partial that dies faster ends lower still.
			ring(b, rise + held, fall - held, turn, turn * (rise + held), level, (quiet / (if held > 0 then SUSTAIN else 1)) ^ (p[3] / (fall - held)))
		end
	end
	return b, n
end

local kept: { [string]: string } = {}
local nkept = 0

-- The sound as one mono 48 kHz WAV in base64, so its spacing is exact and
-- no note cuts another off. Notes alike are made once and copied.
function M.wav(s: Sound): string
	local have = kept[s.key]
	if have then return have end
	if nkept >= MAX_KEPT then
		kept, nkept = {}, 0
	end
	local n = math.floor(RATE * s.ms / 1000)
	local b = buffer.create(44 + n * 2)
	buffer.writestring(b, 0, "RIFF")
	buffer.writeu32(b, 4, 36 + n * 2)
	buffer.writestring(b, 8, "WAVEfmt ")
	buffer.writeu32(b, 16, 16)
	buffer.writeu16(b, 20, 1)
	buffer.writeu16(b, 22, 1)
	buffer.writeu32(b, 24, RATE)
	buffer.writeu32(b, 28, RATE * 2)
	buffer.writeu16(b, 32, 2)
	buffer.writeu16(b, 34, 16)
	buffer.writestring(b, 36, "data")
	buffer.writeu32(b, 40, n * 2)
	local peak = s.volume * 32767
	local made: { [string]: { number } } = {}
	for _, one in s.notes do
		local at = 44 + math.floor(RATE * one.at / 1000) * 2
		local like = one.ms .. "/" .. one.hz
		local was = made[like]
		if was then
			buffer.copy(b, at, b, was[1], was[2])
		else
			local samples, count = note(one.ms, one.hz, s.character, s.volume)
			local write, read = buffer.writei16, buffer.readf32
			for i = 0, count - 1 do
				write(b, at + i * 2, math.round(read(samples, i * 4) * peak))
			end
			made[like] = { at, count * 2 }
		end
	end
	local data = picture.base64(b)
	kept[s.key] = data
	nkept += 1
	return data
end

-- The same rhythm as a vibration: a pulse for each note.
function M.buzz(s: Sound): { any }
	local out = {}
	for _, one in s.notes do
		table.insert(out, { at = one.at / 1000, duration = math.clamp(one.ms, 50, 450) / 1000, intensity = 1 })
	end
	return out
end

-- For tests: how many made sounds are kept.
function M.kept_count(): number
	return nkept
end

return M
