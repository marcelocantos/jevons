--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- The chime on getting into the car (docs/design/presence.md, "A spoken
-- reminder on getting into the car", step 1): one short soft sound as the
-- car screen's "things to check here" first appears on a real arrival, and
-- that arrival's card alerts folded into it. No words, no microphone.
--
-- An arrival is a row car.luau writes (car_arrival, keyed by the `since` of
-- the presence it was): away ten minutes or more, then in the car. Its
-- outcome is written here once and for all, so a reload, a restart or a
-- Bluetooth blip does not sound it twice and nothing is queued: whenever
-- something changes this asks "is there an arrival I have not spoken for,
-- and may I now?".

local S = require("state")
local car = require("car")
local clock = require("clock")
local decide = require("decide")
local facts = require("facts")
local sounds = require("sounds")
local soundturn = require("soundturn")
local voice = require("voice")

local M = {}

local SETTING = "jevonsCarReminder"
local KEY = "car.chime"
local OFF_ID, CHIME_ID = "car.chime.off", "car.chime.on"
-- Two soft bell notes going up, unlike any alert the owner can choose.
local SOUND = sounds.resolve({ notes = 2, rhythm = "even", direction = "up", character = "bell", pace = 320, pitch = 880, volume = 0.35 })
-- Seconds: after car mode comes up, the car's own noises; how long it waits
-- for a quiet moment before giving up for this drive; how often it looks.
local SETTLE = 10
local WAIT = 120
local LOOK = 2
-- Seconds an arrival's card alerts wait for car mode (the charger) before
-- they are raised as they always were: in a pocket there is no chime.
local POCKET = 20
-- Seconds past the first judgement that the arrival's own cards stay quiet.
local FOLDED = 240
-- What another app's sound must be for the chime to stay out of its way.
local IN_THE_WAY: { [string]: boolean } = {
	assistance_navigation_guidance = true, voice_communication = true, notification_ringtone = true,
}

local timer: any = nil
local waiting: any = nil
local asking = false
local sounding = false

local function log(what: string, detail: any?)
	if host.event then host.event("client.voice", what, detail or {}) end
end

local function alerts_again()
	local again = (S :: any).alerts_again
	if again then again() end
end

-- The arrival that is the owner's present stay in the car, or nil.
local function arrival(): any?
	if not facts.ready() then return nil end
	local rows = facts.query([[SELECT a.since AS since, a.cards AS cards, a.up_at AS up_at, a.outcome AS outcome
		FROM car_arrival a JOIN presence_report p ON p.since = a.since AND p.state = 'present'
		WHERE p.context = 'car' AND p.source = 'car_bluetooth']], {})
	return if rows then rows[1] else nil
end

local function cards_of(a: any): { string }
	local ids: { string } = {}
	for id in string.gmatch(a.cards, "[^\n]+") do
		table.insert(ids, id)
	end
	return ids
end

local function wanted(): boolean
	return facts.setting(SETTING, SETTING) ~= "off"
end

local function muted(): boolean
	local rows = facts.query("SELECT muted FROM output_mute WHERE pk = 1", {})
	return rows ~= nil and rows[1] ~= nil and rows[1].muted ~= 0
end

local function finish(a: any, outcome: string)
	if not facts.exec("UPDATE car_arrival SET outcome = ? WHERE since = ?", { outcome, a.since }) then
		log("car chime outcome not kept", { outcome = outcome })
	end
	log("car chime", { outcome = outcome })
	alerts_again()
end

local look: () -> ()

local function later(seconds: number)
	if timer == nil then
		timer = host.after(seconds, function()
			timer = nil
			look()
		end)
	end
end

-- Gives the audio back, unless something else of Jevons's now holds it.
local function release()
	if voice.phase() == "idle" and not S.background_audio and host.audio_session then
		pcall(host.audio_session, { focus = "none" })
	end
end

-- What keeps it quiet just now, or nil.
local function busy(): string?
	-- (Nothing said yet: the app has only just started, on screen.)
	if S.lifecycle ~= nil and S.lifecycle ~= "active" then return "Jevons is not on screen" end
	-- (Hands-free holds the audio as a call does.)
	if voice.phase() ~= "idle" or S.background_audio then return "Jevons is in a turn" end
	if voice.sending() or (S.chat ~= nil and S.chat.running == true) then return "a reply is owed" end
	if S.mic_elsewhere then return "another app has the microphone" end
	if soundturn.busy() then return "another sound is due" end
	if host.facts then
		local ok, f = pcall(host.facts, "audio")
		if ok and type(f) == "table" then
			if f.mode ~= nil and f.mode ~= "normal" then return "a call" end
			-- (A host from before `playing` cannot say what else is sounding.)
			for _, usage in (if type(f.playing) == "table" then f.playing else {}) :: { any } do
				if IN_THE_WAY[usage] then return "navigation or a call" end
			end
		end
	end
	return nil
end

local function ring(a: any)
	-- It sounds only when the audio is given.
	if host.audio_session then
		local ok, answer = pcall(host.audio_session, { focus = "gain_transient_may_duck", usage = "assistant", content_type = "sonification" })
		if not ok or type(answer) ~= "table" or answer.ok == false or answer.error then
			later(LOOK)
			return
		end
	end
	asking = true
	soundturn.alert(KEY, SOUND, false, function(what: string, why: string?)
		asking = false
		if what == "sounding" then
			sounding = true
			-- Said, whatever becomes of the sound: it is never said again.
			finish(a, "chime")
			host.after(SOUND.ms / 1000 + 0.5, function()
				sounding = false
				release()
			end)
		elseif sounding then
			sounding = false
			finish(a, "dropped")
			release()
		else
			log("car chime waits", { why = why })
			release()
			later(LOOK)
		end
	end)
end

-- Is there an arrival not yet chimed for, and may it sound now?
function look()
	if asking then return end
	local a = arrival()
	if a == nil or a.outcome ~= "" then return end
	-- Car mode calls again as it comes up.
	if not car.on() then return end
	if not wanted() then finish(a, "off") return end
	if muted() then finish(a, "muted") return end
	local now = facts.now_ms()
	if a.up_at == 0 then
		facts.exec("UPDATE car_arrival SET up_at = ? WHERE since = ?", { now, a.since })
		a.up_at = now
		-- Alerts that waited for car mode are raised now, quietly.
		alerts_again()
	end
	local here = car.checks_ids()
	if now - a.up_at > WAIT * 1000 then
		finish(a, if #here == 0 then "none" else "gave_up")
		return
	end
	local settle = SETTLE - (clock.uptime() - car.entered_at())
	if settle > 0 then later(settle) return end
	if #here == 0 or busy() ~= nil then later(LOOK) return end
	-- The cards this one sound stands for.
	local ids = cards_of(a)
	for _, id in here do
		if not table.find(ids, id) then table.insert(ids, id) end
	end
	facts.exec("UPDATE car_arrival SET cards = ? WHERE since = ?", { table.concat(ids, "\n"), a.since })
	ring(a)
end

-- What a card's alert does (topicnotice.luau): "silent" when the chime
-- stands for it, "wait" while car mode may yet come up, nil as ever.
function M.gate(alert_id: string): string?
	local topic = string.match(alert_id, "^topic:(.+)$")
	if topic == nil then return nil end
	local a = arrival()
	if a == nil then return nil end
	local mine = table.find(cards_of(a), topic) ~= nil
		or (a.outcome == "" and table.find(car.checks_ids(), topic) ~= nil)
	if not mine then return nil end
	local now = facts.now_ms()
	if a.outcome == "chime" or a.outcome == "dropped" or a.outcome == "gave_up" then
		return if now - a.up_at < FOLDED * 1000 then "silent" else nil
	end
	if a.outcome ~= "" or not wanted() or muted() then return nil end
	if car.on() then return "silent" end
	local left = POCKET - (now - a.since) / 1000
	if left <= 0 then return nil end
	if waiting == nil then
		waiting = host.after(left + 0.1, function()
			waiting = nil
			alerts_again()
		end)
	end
	return "wait"
end

-- Another app asked for the sound while it played: it stops and is not said
-- again. (A navigation prompt asks only to duck; it has the right of way too.)
function M.interrupted()
	if not sounding then return end
	sounding = false
	soundturn.silence(KEY)
	local a = arrival()
	if a ~= nil then finish(a, "dropped") end
	release()
end

-- What arriving in the car would do as things stand, for the car screen's
-- preview (car/here): the decision in words, with no sound.
function M.note(): string
	if not wanted() then return "Arriving would not chime: it is off in Settings." end
	if muted() then return "Arriving would not chime: the reply voice is muted." end
	local why = busy()
	if why then return "Arriving now, the chime would wait: " .. why .. "." end
	return "Arriving after 10 minutes away would chime once, 10 seconds after car mode starts."
end

-- Settings, under Car mode.
function M.settings_rows(): { any }
	local on = wanted()
	local off_button = decide.option(OFF_ID, "Off", not on, S.platform)
	local on_button = decide.option(CHIME_ID, "Chime", on, S.platform)
	off_button.font, on_button.font = "caption", "caption"
	return {
		{ type = "text", id = "car.chime.label", text = "When I get in and there is something to check here", font = "caption", color = "secondary", max_width = "infinity", align = "leading" },
		decide.row({ off_button, on_button }, { id = "car.chime.row" }),
	}
end

function M.action(id: string): boolean
	if id ~= OFF_ID and id ~= CHIME_ID then return false end
	local ok = facts.set_setting(SETTING, if id == CHIME_ID then "chime" else "off")
	if not ok then
		S.show_toast("Could not save that choice: it lasts until the app restarts.", true)
	end
	host.invalidate()
	return true
end

car.changed = look
car.interrupted = M.interrupted
car.arrival_note = M.note
;(S :: any).alert_gate = M.gate

return M
