--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Whose turn it is to sound (docs/design/applets.md, "Taking turns"). One
-- rule for everything Jevons plays: alerts, spoken replies, the voice's own
-- cues, and a microphone that is recording.
--
--   1. While the owner dictates, nothing sounds, and a listen they begin
--      stops whatever is sounding. On a host whose one microphone hears
--      through the device's own sound (voice.luau, duplex) that is all of
--      it: hands-free that has heard nothing holds no sound back, and
--      sounds play over its open microphone. On any other host an open
--      microphone holds every sound back (and see 5). (Hands-free's own
--      listening tone is not this module's: voice.luau says when it
--      listens, with a tone too short to be heard as a word.)
--   2. Otherwise one sound at a time, each to its end, with a gap after it.
--      Nothing cuts off a sound but the owner (Stop, mute, the microphone).
--   3. An alert waits for the reply being spoken, and the next reply waits
--      for the alerts already waiting. Alerts play in the order they fell
--      due.
--   4. An alert that has waited LATE seconds is not played: whoever
--      raised it shows it instead. Each raiser has at most one waiting; a
--      newer one takes its place.
--   5. Two things give way to an alert at once, because neither is the
--      owner's business of the moment: a sound the owner asked to hear
--      (try) is stopped, and, on a host without that microphone,
--      hands-free listening that has heard nothing yet closes its
--      microphone and opens it again once the alert is over. Words being dictated, a reply being spoken and another alert
--      are never cut off.
--
-- "Hey Jevons" listening does not count as recording: nothing it hears is
-- kept or written down unless the phrase is in it, and it is open all day.
--
-- All of it is playback order in this app's memory. Nothing is stored or
-- sent, and a restart forgets it.

local M = {}

local clock = require("clock")
local sounds = require("sounds")
local system = require("system")

local GAP = 0.5
-- Seconds of inaudible lead-in (host LeadIn) before a sound that goes to
-- Bluetooth: earbuds that have been quiet, or whose link is changing back
-- from the microphone's profile, fade in, and the fade would take the
-- first word (2026-12-22: "your replies start quiet, and I almost missed
-- the first word"; never without the earbuds). The phone's own speaker
-- needs none, and gets none: no delay where none is needed.
local BLUETOOTH_LEAD = 0.5
-- Outputs that wake slowly (AudioDeviceInfo types, as the host names them).
local SLOW_WAKE: { [string]: boolean } = {
	bluetooth_a2dp = true, bluetooth_sco = true, ble_headset = true, ble_speaker = true,
	ble_broadcast = true, hearing_aid = true,
}
local LATE = 5
-- How often what holds the sound is looked at, only while something waits.
local LOOK = 0.2
-- A sound the host never said had ended is over this long after it should.
local GRACE = 1.5

type Item = { key: string, sound: any, at: number, late: number, buzz: boolean, buzzed: boolean, preview: boolean, tell: ((string, string?) -> ())? }

local waiting: { Item } = {}
-- What is sounding now, other than the voice (which says so itself).
local playing: { key: string, over: number, item: Item? }? = nil
local quiet_until = 0
-- A reply that waits for the alerts before it.
local voice: { begin: () -> (), at: number }? = nil
local timer: any = nil
-- open: whether the microphone records. give_way: closes it if it has heard
-- nothing, answering whether it did.
local recording: { { open: () -> boolean, give_way: (() -> boolean)? } } = {}
local speaking: () -> boolean = function() return false end

local pump: () -> ()

local function vibrate(item: Item)
	if item.buzzed or not item.buzz then return end
	item.buzzed = true
	if type(system.has) == "function" and system.has("haptic_patterns") then
		host.haptic({ pattern = sounds.buzz(item.sound) })
	elseif host.haptic then
		host.haptic("warning")
	end
end

local function tell(item: Item, what: string, why: string?)
	local fn = item.tell
	item.tell = nil
	if fn then fn(what, why) end
end

-- A module that records says when it does.
function M.recorder(fn: () -> boolean, give_way: (() -> boolean)?)
	table.insert(recording, { open = fn, give_way = give_way })
end

function M.voice(fn: () -> boolean)
	speaking = fn
end

local function mic_open(): boolean
	for _, r in recording do
		if r.open() then return true end
	end
	return false
end

-- An alert is due: a microphone that has heard nothing is closed for it.
local function clear_mic(): boolean
	for _, r in recording do
		if r.open() then
			if r.give_way == nil or not r.give_way() then return false end
		end
	end
	return not mic_open()
end

local function sounding(): boolean
	local p = playing
	if p and clock.uptime() > p.over then
		playing = nil
		quiet_until = clock.uptime()
	end
	return playing ~= nil
end

-- What keeps an alert from sounding now, in the owner's words.
local function held(alert: boolean): string?
	if mic_open() and not (alert and clear_mic()) then return "the microphone was on" end
	if voice == nil and speaking() then return "Jevons was talking" end
	if alert and playing and playing.item and playing.item.preview then
		-- The owner is trying a sound: the alert is due, so it ends now.
		playing = nil
		quiet_until = 0
		if host.stop_audio then host.stop_audio() end
	end
	if sounding() or clock.uptime() < quiet_until then return "another sound was playing" end
	return nil
end

local function wake()
	if timer == nil and (#waiting > 0 or voice ~= nil) and host.after then
		local delay = LOOK
		if not sounding() and quiet_until > clock.uptime() then
			delay = math.min(LOOK, quiet_until - clock.uptime())
		end
		timer = host.after(math.max(0.01, delay), function()
			timer = nil
			pump()
		end)
	end
end

local function start(item: Item)
	local mine = { key = item.key, over = clock.uptime() + item.sound.ms / 1000 + GRACE, item = item }
	playing = mine
	vibrate(item)
	local raiser = item.tell
	if not host.play_audio then
		playing = nil
		tell(item, "missed", "this device cannot play sounds")
		return
	end
	tell(item, "sounding")
	local asked = pcall(host.play_audio, M.led({ mime = "audio/wav", filename = "alert.wav", data = sounds.wav(item.sound) }), function(r: any)
		if playing == mine then
			playing = nil
			-- Nobody here stopped it: the host would not play it. A phone
			-- with Jevons behind another app answers "stopped" at once.
			if raiser and type(r) == "table" and (r.stopped or r.error) then
				raiser("missed", if r.stopped then "Jevons was not on screen" else "the sound could not be played")
			end
			quiet_until = clock.uptime() + (if item.preview then 0 else GAP)
			pump()
		end
	end)
	if not asked then
		-- The host refused outright: say so now, not never.
		if playing == mine then
			playing = nil
			quiet_until = clock.uptime()
		end
		if raiser then raiser("missed", "the sound could not be played") end
	end
end

pump = function()
	local now = clock.uptime()
	-- An alert before anything the owner only asked to hear.
	local lead = 1
	for i, item in waiting do
		if not item.preview then
			lead = i
			break
		end
	end
	local why = held(waiting[lead] ~= nil and not waiting[lead].preview)
	for i = #waiting, 1, -1 do
		local item = waiting[i]
		if now - item.at >= item.late then
			table.remove(waiting, i)
			tell(item, "missed", why or "another sound was playing")
		end
	end
	if why == nil then
		-- A reply that has waited LATE for alerts goes before the next one.
		if #waiting > 0 and not (voice and now - voice.at >= LATE) then
			start(table.remove(waiting, lead) :: Item)
		elseif voice then
			local begin = voice.begin
			voice = nil
			begin()
		end
	end
	wake()
end

-- An alert is due. key is whoever raises it: a newer one replaces theirs
-- that still waits. tell("sounding") as it starts, or tell("missed", why).
-- The sound is made in a call of the host's own, never in the caller's.
function M.alert(key: string, sound: any, buzz: boolean, tell_fn: ((string, string?) -> ())?)
	M.withdraw(key)
	local item: Item = { key = key, sound = sound, at = clock.uptime(), late = LATE, buzz = buzz, buzzed = false, preview = false, tell = tell_fn }
	table.insert(waiting, item)
	-- Behind a reply it is felt on time, whatever becomes of its sound. Not
	-- beside an open microphone, which would hear the phone shake.
	if not mic_open() and speaking() then vibrate(item) end
	if timer and host.cancel then
		host.cancel(timer)
	end
	timer = host.after(0, function()
		timer = nil
		pump()
	end)
end

-- The owner asked to hear a sound: it replaces the last one they asked for,
-- even half played, and is dropped rather than kept waiting.
function M.try(key: string, sound: any)
	M.silence(key)
	M.alert(key, sound, false, nil)
	waiting[#waiting].late = 1.5
	waiting[#waiting].preview = true
end

-- Drops what key has waiting.
function M.withdraw(key: string)
	for i = #waiting, 1, -1 do
		if waiting[i].key == key then table.remove(waiting, i) end
	end
	if #waiting == 0 and voice == nil and timer ~= nil then
		if host.cancel then host.cancel(timer) end
		timer = nil
	end
end

-- Drops it, and stops it if it is sounding: the owner paused or stopped it.
function M.silence(key: string)
	M.withdraw(key)
	if playing and playing.key == key then
		playing = nil
		quiet_until = clock.uptime()
		if host.stop_audio then host.stop_audio() end
	end
end

-- The voice is about to say something: now, or once the alerts already due
-- have sounded. begin checks for itself that it is still wanted.
function M.speak(begin: () -> ())
	if sounding() or #waiting > 0 or clock.uptime() < quiet_until then
		voice = { begin = begin, at = clock.uptime() }
		wake()
	else
		begin()
	end
end

-- The voice's own sound stops: a reply, or a cue. An alert plays on.
function M.hush()
	voice = nil
	if sounding() and (playing :: any).item then return end
	playing = nil
	pcall(host.stop_audio)
end

-- The microphone is about to record: everything stops, and what was cut
-- off is shown by whoever raised it.
function M.record()
	voice = nil
	local p = playing
	playing = nil
	if p and p.item then
		pcall(host.stop_audio)
	end
end

-- The lead-in a sound needs now, in seconds, or nil: BLUETOOTH_LEAD while
-- sound goes to Bluetooth (the route a call-like session holds, or a
-- connected Bluetooth output, which Android plays to). Added to the options
-- of host.play_audio and host.speak; a host without it plays at once.
function M.lead(): number?
	if not host.facts then return nil end
	local ok, f = pcall(host.facts, "audio")
	if not ok or type(f) ~= "table" then return nil end
	if type(f.route) == "table" and SLOW_WAKE[f.route.type] then return BLUETOOTH_LEAD end
	if type(f.outputs) == "table" then
		for _, d in f.outputs do
			if type(d) == "table" and d.sink ~= false and SLOW_WAKE[d.type] then return BLUETOOTH_LEAD end
		end
	end
	return nil
end

-- Options for a sound, with the lead-in it needs now.
function M.led(options: { [string]: any }): { [string]: any }
	local lead = M.lead()
	if lead then options.lead = lead end
	return options
end

-- A short cue of the voice's own (sent; the microphone closed). It belongs
-- to the moment: with anything sounding it is dropped, and the tap the
-- owner feels stands alone. (After a send the microphone let go before the
-- last words came back, which is when the cue is asked for.)
function M.cue(clip: any, ms: number)
	if sounding() then return end
	local mine = { key = "cue", over = clock.uptime() + ms / 1000 + GRACE, item = nil }
	playing = mine
	host.play_audio(M.led(table.clone(clip)), function(_r: any)
		if playing == mine then
			playing = nil
			quiet_until = clock.uptime()
			if #waiting > 0 or voice then pump() end
		end
	end)
end

-- Whether an alert sounds or waits: hands-free gives it its turn before
-- the microphone opens again.
function M.busy(): boolean
	return #waiting > 0 or sounding() and (playing :: any).item ~= nil
end

M.LATE = LATE
M.BLUETOOTH_LEAD = BLUETOOTH_LEAD

return M
