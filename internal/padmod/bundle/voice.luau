--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

local request = require("exchange").request

-- Talking to the chat's thread (🎯T148), one side at a time. The owner
-- taps the microphone and speaks; the device's own recogniser writes the
-- words into the chat's draft as they come, and at the end of speech (or
-- a second tap) the draft is sent exactly as a typed message is. When
-- the thread's agent has answered that turn, the device says the first
-- paragraph of the reply with the system voice and the whole reply is in
-- the transcript as text. A tap on the microphone stops the voice and
-- starts listening: the owner has the turn.
--
-- With "speak replies" on (off as installed), the reply to a typed turn
-- is spoken too. A line above the draft says whose turn it is, shows a
-- speaker while a reply is or will be spoken, and says why one was not.
--
-- Everything here is on the device: host.listen is asked to refuse any
-- recogniser but the device's own, and host.speak is the system's
-- synthesiser. A host from before host.speak can listen and not speak:
-- there the owner talks and the reply is text. Such a host also takes
-- require_on_device as a preference, not a rule.
--
-- What must outlive a new bundle lives on the chat (S.chat.voice), which
-- chat.luau carries across a hot swap: a module is published every few
-- minutes while the owner is talking, and a reply that arrived just
-- after one used to go unspoken.

local clock = require("clock")
local S = require("state")
local decide = require("decide")
-- The turn itself (who has the draft, the listening, the stop, the send)
-- is turn.luau's machine. This module gives it the owner's taps and the
-- host's words as events, runs the microphone when it says to, and speaks.
local has_system, system = pcall(require, "system")
local turn = require("turn")
local soundturn = require("soundturn")
local doubts = require("doubts")
local shown = require("shown")
local facts = require("facts")
local compose = require("compose")
local phrase = require("phrase")

local M = {}

-- How long after the last new word the turn is taken as finished and
-- sent, in seconds: the choices, the one a device starts with, and the
-- preference that keeps the owner's. 0 sends only at a tap. Android's
-- recogniser ends its own session after about half a second of quiet;
-- that is not the end of the turn here: listening starts again and what
-- follows is added, until this pause or a tap.
local PAUSES = { turn.AUTO_SEND_QUIET, 4, 6, 0 }
local DEFAULT_PAUSE = turn.AUTO_SEND_QUIET
local PAUSE_PREF = "jevonsVoicePause"
-- How long the hosted recogniser is left alone after it failed before it
-- is tried again (the device's own recogniser is used meanwhile).
local HOSTED_RETRY = 60
-- During hands-free, allow a short outage to clear and ask for status
-- again on the next one-second beat.
local FREE_RETRY = 3
-- How long a tap on the microphone made before the daemon has said
-- whether hosted recognition can be used is still taken once it answers.
local TALK_PENDING = 5
local HANDS_FREE_LIMITS = { 0, 120, 600 }
local HANDS_FREE_LIMIT_PREF = "jevonsHandsFreeQuiet"
-- Sounds a recogniser writes down from a room or a breath. A turn that
-- is nothing but one of these is not sent.
local FILLERS = { "um", "umm", "uh", "uhh", "er", "erm", "ah", "ahh", "eh", "oh", "hm", "hmm", "mm", "mmm", "mhm", "huh" }
-- How many thread reads (one a second) hands-free waits, with the agent
-- idle and no answer to the turn in sight, before it takes the turn
-- back: an answer that is not coming must not keep the microphone shut.
local NO_ANSWER_READS = 6
-- The longest hands-free keeps the microphone shut for the answer to a
-- turn, in seconds, whatever the agent is doing: a busy agent, a send
-- that has not landed or a reply that is slow must never lock the owner
-- out (2026-12-22: the owner, driving, found the microphone in its
-- waiting state for over a minute while the Overseer was busy). The turn
-- stays owed: the reply is still said when it comes, once the owner has
-- stopped speaking, and a new utterance meanwhile is simply another turn.
local ANSWER_WAIT = 10
-- The longest a reply may take to be said, in seconds, before the voice
-- is taken as failed: a host that never reports the voice's end must not
-- keep the microphone shut for good. (MAX_SPOKEN characters take well
-- under a minute.)
local SPEAK_LIMIT = 120
-- Hands-free: how long after the device stops speaking the microphone
-- opens again, in seconds. Hosts have no echo cancellation, so not
-- listening while the device speaks, and for a moment after, is what
-- keeps it from writing down its own voice.
local AFTER_SPEECH = 0.7
-- How long an open hands-free microphone must have heard nothing
-- before a reply may close it and be said, in seconds. (How long a
-- reply may wait to be said is the backlog's: STALE_AFTER.)
local QUIET_BEFORE_SPEECH = 2
-- The owner's speech comes first: a reply or an alert never closes a
-- microphone they are speaking into. Words take a second or more to come
-- back from the recogniser after a voice begins (2026-12-22: a reply cut
-- the owner off four seconds into a sentence of which no word had arrived),
-- so the microphone's loudness says a voice has begun before any word
-- does. A hosted listen reports its level ten times a second (on_level):
-- VOICE_FRAMES reports in a row at VOICE_OVER times the quietest level
-- of this listen (never taken as under LEVEL_FLOOR) are a voice, and for
-- QUIET_BEFORE_SPEECH after the last of them nothing closes the microphone.
-- Sound that goes on for NOISE_AFTER with no word is a noise, not the
-- owner: a reply does not wait behind a road or a radio for ever.
local VOICE_OVER = 2
local VOICE_FRAMES = 2
local LEVEL_FLOOR = 0.01
local NOISE_AFTER = 8
-- The other pad in the room may be speaking the agent's reply while
-- this one listens. A dictated turn that is mostly the words of one of
-- the agent's recent first paragraphs is that, not the owner: it is not
-- sent. How many replies back are compared, the least words a turn
-- needs before it can be judged, and how much of it must be the reply's.
local ECHO_REPLIES = 6
local ECHO_MIN_WORDS = 4
local ECHO_SHARE = 0.7
-- The most of a reply's first paragraph that is spoken, in characters.
local MAX_SPOKEN = 500
-- How much of a message the owner took over from dictation and edited
-- must still be words that were dictated for it to count as dictated.
local HANDED_SHARE = 0.5
-- How the ledger's target mark is said ("🎯T148" as "target T148").
local TARGET_MARK = "🎯"
-- The preference that keeps "speak replies" on this device.
-- The daemon's activity log kind for what this module did.
local LOG = "client.voice"

-- The cue (on as installed, kept by its preference): a light tap when
-- listening starts, where the device can make one, and when a turn is
-- sent the tap and this soft two-note sound (a 160 ms WAV). Nothing at
-- the recogniser's own restarts inside a turn. The sound plays only
-- once the microphone is closed: the hosts' audio sessions do not mix.
local CUE_PREF = "jevonsVoiceCue"
local CUE_MS = 160
local SENT_SOUND = { mime = "audio/wav", filename = "sent.wav", data = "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" }

-- Hands-free, with the phone in a pocket: the pause before a turn sends
-- itself is counted aloud (turn.luau, COUNT_BEATS), one soft tick a beat,
-- each higher than the last, and the sent sound above is the last beat. So
-- the owner hears that the end of their speech registered, how long is left
-- to say more, and that it went. Speaking again stops the ticks.
--
-- A tick sounds beside the open microphone, the one sound besides the
-- listening tone that does, so it is made to be nothing a recogniser writes
-- down: a single sine above a voice's pitch, far shorter than a syllable.
-- (internal/service/countdown_live_test.go plays speech with these ticks in
-- it to the hosted recogniser, up to a microphone's loudest: the words come
-- back the same and nothing is heard after them.) It is also shorter than
-- the four 20 ms measures that would open a waiting hands-free link.
-- COUNT_HZ: by beats still to go. COUNT_VOLUME is the one number to tune
-- if the ticks are too faint in a pocket or too loud out of one.
local COUNT_HZ = { 1661, 1480, 1319 }
local COUNT_MS = 35
local COUNT_VOLUME = 0.16
-- The pad's own microphone hears each tick, loudly. For this long after one
-- is asked for (the tone's start, its length, the 100 ms report it falls in
-- and the next it may straddle), the microphone's level says nothing about
-- the owner: it neither extends the pause (on_level) nor counts as a voice.
local COUNT_ECHO = 0.5

-- The microphone has shut without the owner shutting it (an update is
-- about to be installed over the app): a soft falling two-note sound, the
-- other's opposite (a 160 ms WAV).
local OFF_SOUND = { mime = "audio/wav", filename = "off.wav", data = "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" }
-- The broadcast the installer sends a moment before it replaces the app
-- (a host with host.watch hands it over as app.on_system).
local UPDATE_IMMINENT = "com.canticode.jevons.ACTION_UPDATE_IMMINENT"

-- The preference that keeps the voice the owner chose (an id from
-- host.voices) and what a voice says when it is tried.
local VOICE_PREF = "jevonsVoiceId"
local VOICE_SAMPLE = "Two workers are in progress and nothing needs you. This is how I sound."
-- Where the voice comes from, kept by its preference: "device" (as
-- installed), or "hosted": the daemon has a hosted service speak the
-- reply's text and the pad plays the clip. Only that text goes to the
-- service, never the owner's voice. When the service has no key, fails
-- or is slow, the device's own voice speaks instead.
local SOURCE_PREF = "jevonsVoiceSource"
-- How often an open chat asks the daemon whether it has a hosted voice
-- to use, in seconds.
local HOSTED_REFRESH = 30
-- HTTP status ranges: a refusal by the daemon, and a failure of it or
-- of the service behind it.
local CLIENT_ERROR = 400
local SERVER_ERROR = 500

-- The microphone and the speaker: the size their icons are drawn at and
-- the least a finger gets to hit (points on the iPad, dp on Android,
-- whose own minimum is 48).
local CONTROL_ICON = 30
local CONTROL_TARGET = 48

-- The language whose voices come second in the picker, after the
-- device's own: the owner likes a British voice.
local SECOND_LANGUAGE = "en-GB"

-- Android only: whether listening also mutes media sound, to silence a
-- recogniser whose start and stop tones play there. Off as installed:
-- the owner's music is not muted unless they choose it.
local MUTE_MEDIA_PREF = "jevonsVoiceMuteMedia"

-- This bundle's own: gone at a hot swap.
--   phase   "idle" | "listening" | "speaking" (listening: as turn.luau says)
--   said    counts host.speak calls, so an old call's answer is ignored
--   voices  what host.voices answered: {language, voices}; asked once
--   hosted  the daemon's /v1/speech/status: {provider, available, reason}
--   rec     the daemon's /v1/recognition/status: {available, name?, reason?}
--   rec_down  when a hosted listen failed: the device's recogniser is used until a minute after
--   level   the microphone's level in a hosted listen, 0 to 1
--   clip    the voice speaking is a clip being played, not host.speak
--   fell    why the last reply came from the device though hosted was chosen
-- The turn being dictated is S.chat.turn (turn.luau), which outlives a hot
-- swap with the chat.
local V: any = { phase = "idle", said = 0 }

-- S.chat.voice, carried across a hot swap:
--   phase   as V.phase when last set, so a new bundle can let go of the
--           microphone or the voice the old one held
--   prefix  what was in the draft before the owner began to speak
--   done    the words of this turn the recogniser has finished with
--   heard   the words it is still revising
--   sticky  hands-free (a long press on the microphone): once a turn is
--           answered, and the answer said, the microphone opens again
--           by itself. Pauses while the chat is out of view.
--   mic_wait  hands-free is waiting before reopening the microphone.
--             Reply obligations themselves live on owner_message.
--   threads what this chat decided in each conversation, by its thread
--           (memo): never shared between conversations
--   shown   the conversation the voice last decided replies for
--   handed  the words of a dictation the owner took over (by tapping the
--           draft, typing in it, or cancelling): they are the owner's to
--           edit and send, and the turn they make is still a dictated one
--           (dictated)
--   note    a failure the owner must act on, in words

-- (A spoken turn is sent by turn.luau, by the path a typed one takes; a
-- chat module from before that still gives its send here.)
function M.attach(_send: () -> ()) end

-- Whether the microphone is offered: only on a host that keeps the
-- owner's voice on the device as a rule, refusing any recogniser but
-- its own (speech_on_device; the first builds that did declared speak
-- and not yet that). An older host only prefers the device's and may
-- use the network, so there the microphone shows as unavailable.
function M.available(): boolean
	return S.can("speech") and (S.can("speech_on_device") or S.can("speak"))
end

-- Where speech is recognised, kept per pad: on the device (as
-- installed), by the platform's network recogniser, or by the daemon's
-- hosted one (🎯T148), to which what the owner says is then sent. Only a
-- host that offers the choice (speech_network, speech_hosted) is ever
-- asked for either. NETWORK_PREF is the older boolean form of the same
-- choice, still read when RECOGNITION_PREF has not been set.
-- This is the local value used while the shared choice converges. A
-- pre-sqlpipe preference is read only until a value exists in the replica.
local function choice(name: string): any
	return facts.setting(name, name)
end

local function set_choice(name: string, value: any)
	if not facts.set_setting(name, value) then
		host.event("client.error", "Could not keep a voice setting", {})
	end
end

local NETWORK_PREF = "jevonsVoiceNetwork"
local RECOGNITION_PREF = "jevonsVoiceRecognition"
local function recognition_choice(): string
	local p = choice(RECOGNITION_PREF)
	if p == "device" or p == "network" or p == "hosted" then
		return p
	end
	return if host.pref(NETWORK_PREF) == true then "network" else "device"
end
local function network_chosen(): boolean
	return S.can("speech_network") and recognition_choice() == "network"
end
-- The company whose recogniser the network choice is.
local function network_name(): string
	return if S.platform == "android" then "Google" else "Apple"
end

local function speaks(): boolean
	return S.can("speak")
end

local function state(c: any): any
	if type(c.voice) ~= "table" then
		c.voice = {}
	end
	return c.voice
end

local function log(what: string, detail: any?)
	host.event(LOG, "voice: " .. what, detail or {})
end

-- The daemon's hosted recognition (🎯T148): V.rec is what its
-- /v1/recognition/status last said ({available, name?, reason?}), nil
-- until asked. A daemon from before it answers 404, which reads as not
-- available. V.rec_down is when a hosted listen last failed: until a
-- minute after it, the device's own recogniser is used.
local function rec_name(): string
	return if V.rec and type(V.rec.name) == "string" and V.rec.name ~= "" then V.rec.name else "Soniox"
end

local voice_off: () -> string?
local function fetch_recognition()
	if not S.can("speech_hosted") then
		return
	end
	-- A reply from before reconnection can arrive after the fresh one.
	-- Within one connection, the first answer can satisfy a waiting tap.
	local connection = V.rec_connection
	V.asked_rec = clock.uptime()
	request("GET", "/v1/recognition/status", nil, function(ok: boolean, res: any, status: number?)
		if V.rec_connection ~= connection then return end
		local was = V.rec and V.rec.available == true
		V.rec = if ok and type(res) == "table" then res
			elseif status == 0 then { available = false, reason = "no reply from the Mac", timed_out = true }
			elseif status == 404 then { available = false, reason = "the Mac has no hosted recognition" }
			else { available = false, reason = "can't reach recognition", unreachable = true }
		if (V.rec.available == true) ~= was or V.rec_logged == nil then
			V.rec_logged = true
			log(if V.rec.available == true then "hosted recognition available: " .. rec_name() else "hosted recognition not available",
				{ reason = V.rec.reason, status = status, chosen = recognition_choice() })
		end
		-- A tap made before the daemon had answered (voice.talk): it is
		-- taken now, if voice is on.
		local tapped = V.talk_pending
		V.talk_pending = nil
		-- (With voice off the status line says why; see voice_off.)
		if tapped and voice_off() == nil then
			if clock.uptime() - tapped < TALK_PENDING then
				turn.dispatch({ type = "talk" })
			else
				S.show_toast("Recognition was slow to answer. Tap the microphone again.")
			end
		end
	end)
end

function M.reconnected()
	V.warned = nil
	V.rec_connection = {}
	V.talk_pending = nil
	if V.asked_rec then fetch_recognition() end
end

-- Whether the next listen is the hosted one: the owner chose it, the host
-- can, the daemon has said it is available (until it has answered, the
-- device listens: the microphone is not streamed anywhere on a guess) and
-- it has not just failed.
local function hosted_chosen(): boolean
	return S.can("speech_hosted")
		and recognition_choice() == "hosted"
		and not S.mac_unreachable
		and V.rec ~= nil
		and V.rec.available == true
		and clock.uptime() >= (V.rec_down or 0)
end

-- What happens when the owner chose hosted recognition and it cannot be
-- used (today's allowance is spent, the Mac or the service is out of
-- reach, there is no key): "off" (as installed, the owner's choice of
-- 2026-12-13) turns voice off until it can, since the device's recogniser
-- is much worse and its mistakes were taken for the hosted one's;
-- "device" has the device's own recogniser stand in.
local FALLBACK_PREF = "jevonsVoiceFallback"
local function fallback_to_device(): boolean
	return choice(FALLBACK_PREF) == "device"
end

-- Whether the device's own recogniser may listen when the hosted one is
-- not the one listening: always, unless the owner chose hosted
-- recognition and to have voice off without it. (turn.luau asks this
-- before every listen; hear asks it again at the host's door.)
local function device_ok(): boolean
	return recognition_choice() ~= "hosted" or fallback_to_device()
end

-- Why voice is off, as the owner reads it, or nil while it is on. Off
-- only when device_ok says the device may not stand in, and the hosted
-- recogniser has said it cannot be used or a hosted listen just failed.
-- Before the daemon has answered at all it is not off: a tap asks it
-- (see voice.talk), and nothing listens until it has said yes.
function voice_off(): string?
	if not device_ok() and not S.can("speech_hosted") then
		return "Voice off: hosted recognition is unavailable on this device"
	end
	-- A cached yes from the Mac is no longer evidence that a hosted
	-- listen can start. Leave on-device recognition and fallback alone.
	if S.mac_unreachable and not device_ok() then
		return "Mac unreachable. Dictation is off."
	end
	if device_ok() or V.rec == nil then
		return nil
	end
	if V.rec.available == true then
		if clock.uptime() < (V.rec_down or 0) then
			return "Voice off: can't reach recognition"
		end
		return nil
	end
	local back = tonumber(V.rec.back_at)
	if back and back > clock.uptime() then
		return "Voice off: today's allowance is used up (back at " .. (os.date("%H:%M", math.floor(back)) :: string) .. ")"
	end
	if V.rec.timed_out then
		return "No reply from the Mac. Dictation is off."
	end
	if V.rec.unreachable then
		return "Voice off: can't reach recognition"
	end
	local why = if type(V.rec.reason) == "string" and V.rec.reason ~= "" then V.rec.reason else "recognition is not available"
	return "Voice off: " .. why
end

-- Why the owner's chosen hosted recogniser is not the one listening, when
-- the daemon has said it is unavailable (today's allowance used, no key):
-- the device's recogniser is noticeably worse, so the listening line says
-- so rather than only the settings (🎯T148). nil when hosted is not the
-- choice, or is available, or has not answered yet.
local function hosted_unavailable(): string?
	if not (S.can("speech_hosted") and recognition_choice() == "hosted" and V.rec and V.rec.available ~= true) or not device_ok() then
		return nil
	end
	local why = if type(V.rec.reason) == "string" and V.rec.reason ~= "" then V.rec.reason else "not available"
	-- The service's reason is a phrase; one that ends a sentence of its own
	-- does not end this one twice.
	return rec_name() .. ": " .. (string.gsub(why, "%.+$", "")) .. ". Using this device."
end

local function foreground(): boolean
	return S.lifecycle == nil or S.lifecycle == "active"
end

-- A hold silences this installation, including replies to dictation.
-- The conversation's manual latch stays as the owner set it. A fact of
-- this device (facts.luau, table output_mute), so it outlives the app:
-- the pad is updated at any time, and a pad muted for a meeting or a drive
-- must not start talking because it was. S.output_muted is that fact as
-- last read or set; alone on a host with no device store.
-- jevonsOutputMute is where bundles before 2026-12-19 kept it, read once.
local OLD_OUTPUT_MUTE = "jevonsOutputMute"
local KEEP_MUTE = [[INSERT INTO output_mute (pk, muted, at) VALUES (1, ?, ?)
	ON CONFLICT(pk) DO UPDATE SET muted = excluded.muted, at = excluded.at]]

local function keep_mute(muted: boolean): boolean
	if facts.unsupported() then
		return true
	end
	return (facts.exec(KEEP_MUTE, { if muted then 1 else 0, facts.now_ms() }))
end

local function output_muted(): boolean
	if S.app_cli ~= "jevons" then
		return false
	end
	if S.output_muted == nil then
		local rows = facts.query("SELECT muted FROM output_mute WHERE pk = 1", {})
		if rows == nil then
			-- Not readable yet: nothing is owed aloud before the facts are.
			return false
		end
		if rows[1] then
			S.output_muted = rows[1].muted ~= 0
		else
			local old = host.pref(OLD_OUTPUT_MUTE) ~= nil
			S.output_muted = old
			if old and keep_mute(true) then
				host.set_pref(OLD_OUTPUT_MUTE, nil)
			end
		end
	end
	return S.output_muted == true
end

facts.on_restored(function()
	S.output_muted = nil
end)

-- The owner's hand on the mute acts at once, whatever storage says; a
-- choice that could not be kept says so.
local function set_output_mute(muted: boolean)
	S.output_muted = muted
	if not keep_mute(muted) then
		S.show_toast(if muted then "Muted until the app restarts: it could not be saved."
			else "Sound is on until the app restarts: it could not be saved.", true)
	end
end

local function cue_on(): boolean
	return turn.audio_available() and choice(CUE_PREF) ~= false
end

local function cue(sent: boolean)
	if not cue_on() then
		return
	end
	if S.can("haptics") then
		host.haptic(if sent then "success" else "light")
	end
	-- The sound only while nothing else sounds and the microphone is
	-- closed (see hush and close_mic).
	if sent and V.phase == "idle" and not output_muted() and S.can("audio_play") then
		soundturn.cue(SENT_SOUND, CUE_MS)
	end
end

-- The microphone was shut for the owner, not by them: a tap they can feel
-- and the falling sound, at once.
local function cue_off(failure: boolean?)
	if failure and S.background_audio then
		if V.warned or not cue_on() then return end
		V.warned = true
	end
	if not cue_on() then
		return
	end
	if S.can("haptics") then
		host.haptic("warning")
	end
	if not output_muted() and S.can("audio_play") then
		soundturn.cue(OFF_SOUND, CUE_MS)
	end
end

local function pause(): number
	local p = tonumber(choice(PAUSE_PREF))
	return if p and table.find(PAUSES, p) then p else DEFAULT_PAUSE
end

-- The settings the daemon keeps for this pad (🎯T148), so the owner can
-- change them from the Mac as well as here: one truth, the daemon's.
-- Each is a preference on the pad (the gear's own, unchanged) and a
-- named value on the wire; read turns the wire's value into the
-- preference's, nil for one outside the allowed set, and write turns a
-- preference into the wire's. The chat's poll carries them
-- (M.take_settings), and a change made in the gear is written back at
-- once (push_setting). The latest change wins, whichever side made it.
local SETTING_NAMES = { "recognition", "fallback", "quiet_limit", "pause", "cue", "source" }
local SETTINGS: { [string]: { pref: string, read: (any) -> any, write: (any) -> any } } = {
	recognition = {
		pref = RECOGNITION_PREF,
		read = function(v: any): any
			return if v == "device" or v == "network" or v == "hosted" then v else nil
		end,
		write = function(p: any): any
			return if p == "device" or p == "network" or p == "hosted" then p else nil
		end,
	},
	fallback = {
		pref = FALLBACK_PREF,
		read = function(v: any): any
			return if v == "off" or v == "device" then v else nil
		end,
		write = function(p: any): any
			return if p == "off" or p == "device" then p else nil
		end,
	},
	pause = {
		pref = PAUSE_PREF,
		read = function(v: any): any
			return if type(v) == "number" and table.find(PAUSES, v) then v else nil
		end,
		write = function(p: any): any
			local n = tonumber(p)
			return if n and table.find(PAUSES, n) then n else nil
		end,
	},
	quiet_limit = {
		pref = HANDS_FREE_LIMIT_PREF,
		read = function(v: any): any
			return if type(v) == "number" and table.find(HANDS_FREE_LIMITS, v) then v else nil
		end,
		write = function(p: any): any
			local n = tonumber(p)
			return if n and table.find(HANDS_FREE_LIMITS, n) then n else nil
		end,
	},
	cue = {
		pref = CUE_PREF,
		read = function(v: any): any
			return if v == "on" then true elseif v == "off" then false else nil
		end,
		write = function(p: any): any
			return if p == true then "on" elseif p == false then "off" else nil
		end,
	},
	source = {
		pref = SOURCE_PREF,
		read = function(v: any): any
			return if v == "device" or v == "hosted" then v else nil
		end,
		write = function(p: any): any
			return if p == "device" or p == "hosted" then p else nil
		end,
	},
}
-- V.settings_rev   the newest revision applied (nil: none yet)
-- V.settings_known the daemon sends them (one answer carried them)
-- V.dirty[name]    a write not yet taken by the daemon: { value, adopt?,
--                  flying, stale }. The pad's own value stands over the
--                  daemon's until the daemon has it.
V.dirty = {}

-- Takes the daemon's settings, as they stand, when they are newer than
-- the last taken. A name the daemon does not hold, or holds as a value
-- outside the allowed set, leaves the pad's preference alone, and so
-- does one with a write of the pad's own still on its way.
local source_changed: () -> ()
local function apply_settings(v: any)
	local rev = tonumber(v.rev) or 0
	if V.settings_rev ~= nil and rev <= V.settings_rev then
		return
	end
	V.settings_rev = rev
	if type(v.voice) == "string" and V.hosted and V.hosted.voice ~= v.voice then
		V.hosted.voice = v.voice
		V.hosted.name = nil
		V.asked_hosted = 0
	end
	for _, name in SETTING_NAMES do
		local def = SETTINGS[name]
		local want = if V.dirty[name] == nil then def.read(v[name]) else nil
		if want ~= nil and choice(def.pref) ~= want then
			set_choice(def.pref, want)
			log("setting: " .. name .. " " .. tostring(v[name]))
			if name == "recognition" then
				source_changed()
			end
		end
	end
end

local push_setting: (name: string) -> ()

function push_setting(name: string)
	local d = V.dirty[name]
	if d == nil or d.flying then
		return
	end
	d.flying = true
	local body: any = { setting = name, value = d.value, at = d.at }
	if d.adopt then
		body.adopt = true
	end
	request("POST", "/v1/voice/settings", body, function(ok: boolean, res: any, status: number?)
		if V.dirty[name] ~= d then
			return
		end
		d.flying = false
		-- Changed again while this was on its way: that is what stands.
		local again = d.stale == true
		if again then
			d.value, d.stale, d.adopt, d.at = d.latest, nil, nil, d.latest_at
		end
		if ok then
			if again then
				push_setting(name)
				return
			end
			V.dirty[name] = nil
			if type(res) == "table" and type(res.voice) == "table" then
				apply_settings(res.voice)
			end
		elseif type(status) == "number" and status >= 400 and status < 500 then
			-- Refused (a daemon that does not take this value): the
			-- daemon's value is the one in force again.
			V.dirty[name] = nil
			V.settings_rev = nil
			log("setting not kept by the daemon: " .. name, { status = status })
		end
		-- Otherwise it stays, and goes again with the next read.
	end)
end

-- A change made on this pad: the preference is already set. It goes to
-- the daemon when the daemon keeps them, and one write of a setting is
-- never in flight beside another of the same.
local function changed_here(name: string)
	if not V.settings_known then
		return
	end
	local value = SETTINGS[name].write(choice(SETTINGS[name].pref))
	if value == nil then
		return
	end
	local d = V.dirty[name]
	if d and d.flying then
		d.stale, d.latest, d.latest_at = true, value, clock.wall_ms()
		return
	end
	V.dirty[name] = { value = value, at = clock.wall_ms() }
	push_setting(name)
end

-- The daemon's settings, from the chat's poll (chat.luau). The first
-- time, what the pad already has chosen and the daemon holds nothing
-- for is passed on, once (adopt: never over a value the daemon holds),
-- so a choice made before the daemon kept them is not lost.
function M.take_settings(v: any)
	if type(v) ~= "table" then
		return
	end
	V.settings_known = true
	-- A choice made before there were three: the boolean it was kept as.
	if choice(RECOGNITION_PREF) == nil and host.pref(NETWORK_PREF) == true then
		set_choice(RECOGNITION_PREF, "network")
	end
	apply_settings(v)
	if not V.settings_adopted then
		V.settings_adopted = true
		for _, name in SETTING_NAMES do
			local value = SETTINGS[name].write(choice(SETTINGS[name].pref))
			if v[name] == nil and value ~= nil and V.dirty[name] == nil then
				V.dirty[name] = { value = value, adopt = true }
				push_setting(name)
			end
		end
	end
end

local function trim(s: string): string
	return (string.gsub(s, "^%s*(.-)%s*$", "%1"))
end

local function join(prefix: string, heard: string): string
	if prefix == "" then
		return heard
	elseif heard == "" then
		return prefix
	end
	return prefix .. " " .. heard
end

-- Every reopening this module schedules for itself (hands-free, after a
-- reply was said) runs only if nothing that should stop it has happened
-- since: the owner taking the draft, the app going behind, a key let go,
-- the chat leaving its conversation. Each of those moves the machine's
-- epoch on, and a callback scheduled before it does nothing.
local function later(delay: number, fn: () -> ()): any
	local epoch = turn.epoch()
	return host.after(delay, function()
		if turn.epoch() == epoch then
			fn()
		end
	end)
end

-- One turn can cross several recogniser sessions. Its phase, including
-- the final words, is the deployment hold seen locally and on the Mac.
function M.report_dictation()
	if host.pad_state and V.reported_listening ~= M.listening() then
		local active = M.listening()
		local ok, stored = pcall(host.pad_state, "dictating", if active then { active = true } else nil)
		if ok and stored then V.reported_listening = active end
	end
end

local function set_phase(phase: string)
	local was = V.phase
	V.phase = phase
	if was ~= phase then V.ear = nil end
	if was == "listening" or phase == "listening" then M.report_dictation() end
	if S.chat then
		state(S.chat).phase = phase
	end
	-- Whoever follows the voice (car.luau: the audio is asked for only
	-- while a reply is said) hears each change once.
	if was == "listening" and phase ~= was and M.on_dictation_end then
		M.on_dictation_end()
	end
	if was ~= phase and type((M :: any).on_phase) == "function" then
		(M :: any).on_phase(phase)
	end
end

-- One rule, kept here: the microphone and the device's sound never
-- overlap, but for two tones too short to be words (host.tone: hands-free
-- says it is listening, and counts the pause, COUNT_HZ above). Everything
-- else that makes a sound goes through say() (or cue(),
-- which sounds only when idle), which closes the microphone first;
-- everything that opens the microphone goes through listen(), which
-- stops every sound first. A sound that was stopped or superseded never
-- starts later (V.said tells its callbacks apart; the hosts drop a clip
-- stopped while it was fetched). Alerts take turns with all of it:
-- soundturn.luau holds that rule, and every sound starts through it.

local settle: (s: string, why: string) -> ()
local release: (c: any, why: string) -> ()
local ended_reply: (outcome: string, why: string) -> ()

-- Stops every sound this module may have started, at once. A reply it
-- cuts off by the owner's choice is skipped visibly. With keep (the app
-- left the foreground) it stays owed and is said again.
local function hush(keep: boolean?)
	-- Our own state first, then the host: a host call that fails (an audio
	-- failure) must not leave the speaker lit, or the owner's tap on it
	-- unable to turn it off.
	V.said += 1
	if V.current and keep then
		V.current = nil
	elseif V.current then
		settle("skipped", "the owner stopped it") -- STOPPED_REPLY
	end
	if V.phase == "speaking" then
		set_phase("idle")
	end
	V.trying = false
	if speaks() then
		pcall(host.stop_speaking)
	end
	if S.can("audio_play") then
		soundturn.hush()
	end
end

-- "idle" | "listening" | "speaking".
function M.phase(): string
	return V.phase
end

-- Something else on the device asked for the sound (a navigation prompt,
-- a call): the reply being said stops at once and stays owed, to be said
-- again after a wait, as when the system itself stops the voice. True
-- when a reply was stopped.
function M.yield(why: string): boolean
	if V.phase ~= "speaking" then
		return false
	end
	V.said += 1
	ended_reply("interrupted", why)
	V.current = nil
	set_phase("idle")
	V.trying = false
	if speaks() then
		pcall(host.stop_speaking)
	end
	if S.can("audio_play") then
		soundturn.hush()
	end
	return true
end

-- Beside the edit bar of a message the owner dictated: the words the
-- recogniser was unsure of (kept in
-- memory, doubts.luau; no audio is kept). nil when there are none. It sits
-- on a row of its own, apart from Cancel and the discard of an edit.
function M.doubts_row(_c: any, name: string?, text: string?): any?
	if name == nil or text == nil then
		return nil
	end
	local kept = doubts.of(name)
	if kept == nil then
		return nil
	end
	local found = doubts.doubted(text, kept.doubts)
	if #found == 0 then
		return nil
	end
	local children: { any } = {
		{
			type = "text", id = "voiceDoubtedWords", text = "Not sure of: " .. table.concat(found, ", "),
			font = "caption", color = "secondary", max_width = "infinity", align = "leading",
		},
	}
	if not S.left_handed then
		table.insert(children, { type = "spacer" })
	else
		table.insert(children, 1, { type = "spacer" })
	end
	return { type = "hstack", id = "voiceDoubtsRow", spacing = 12, align = "center", padding = { 4, 16, 0, 16 }, children = children }
end

-- Closes the microphone at once, sending nothing: what it hears from
-- now on is dropped.
local function close_mic(reason: string)
	turn.dispatch({ type = "close", reason = reason })
end

local function quiet()
	if V.phase == "speaking" then
		hush()
		-- Stopped by the owner: what was still to be said goes too.
		if S.chat then
			release(S.chat, "stopped by the owner")
		end
		log("stopped by the owner")
	end
end

-- What is spoken is what the transcript shows (shown.luau): the chat
-- drops a hidden message from c.messages, and the voice asks the same
-- question again of every reply it considers, so a reply the owner cannot
-- see is never said, whatever path brought it here.

-- Whether a line begins a block that is not a paragraph of prose: a
-- code fence or indented code, a heading, a list item, a quote, a rule,
-- a table row or HTML. Up to three spaces may come before any of them
-- but indented code, as in Markdown.
local function starts_block(line: string): boolean
	if string.match(line, "^    ") or string.match(line, "^\t") then
		return true -- indented code
	end
	local l = string.gsub(line, "^ ? ? ?", "")
	return string.match(l, "^```") ~= nil
		or string.match(l, "^~~~") ~= nil
		or string.match(l, "^#+%s") ~= nil
		or string.match(l, "^#+$") ~= nil
		or string.match(l, "^[%-%*%+]%s") ~= nil
		or string.match(l, "^%d+[%.%)]%s") ~= nil
		or string.match(l, "^>") ~= nil
		or string.match(l, "^|") ~= nil
		or string.match(l, "^<%a") ~= nil
		or string.match(l, "^[%-%*_][%s%-%*_]*$") ~= nil and #string.gsub(l, "%s", "") >= 3
end

-- Whether a line is the row of dashes under a table's header, or the
-- underline that makes the line above it a heading.
local function underlines(line: string): boolean
	local l = trim(line)
	return l ~= "" and (string.match(l, "^[|:%-%s]+$") ~= nil and string.find(l, "-", 1, true) ~= nil or string.match(l, "^=+$") ~= nil)
end

-- What is said of a reply: its first block, if that is a paragraph of
-- prose, as plain words, and nothing else. A reply that opens with
-- code, a table, a heading, a list, a quote or a rule is not read
-- aloud at all, and the paragraph never takes in the block after it.
-- (The daemon applies the same rule for the hosted voice.)
function M.spoken_form(text: string): string
	local lines: { string } = {}
	for line in string.gmatch(text .. "\n", "(.-)\r?\n") do
		if #lines > 0 or trim(line) ~= "" then
			table.insert(lines, line)
		end
	end
	if #lines == 0 or starts_block(lines[1]) or (lines[2] ~= nil and underlines(lines[2])) then
		return ""
	end
	if shown.is_dot_reply(text) then
		return ""
	end
	local kept: { string } = {}
	for i, line in lines do
		if trim(line) == "" or (i > 1 and starts_block(line)) then
			break
		end
		table.insert(kept, line)
	end
	local para = table.concat(kept, " ")
	para = string.gsub(para, "%[([^%]]*)%]%([^%)]*%)", "%1") -- [words](link)
	para = string.gsub(para, "https?://%S+", "a link")
	para = string.gsub(para, "[`*_#>|]", "")
	para = string.gsub(para, TARGET_MARK, "target ")
	para = trim((string.gsub(para, "%s+", " ")))
	if #para > MAX_SPOKEN then
		-- End at the last full sentence that fits, or at a word.
		local cut = string.sub(para, 1, MAX_SPOKEN)
		local sentence = string.match(cut, "^(.*[%.%?!])%s")
		para = sentence or (string.match(cut, "^(.*)%s") or cut)
	end
	return para
end

-- What the daemon says in place of a reply it will not read out
-- (voice.OnScreen): a reply owed aloud is never met with silence. The words
-- are the daemon's to send; here they are only known, for the echo guard.
local ON_SCREEN = "My reply is on the screen."

local refresh_hosted: () -> ()
local consider: (c: any) -> ()

-- Hands-free: the microphone opens again, once the device has been
-- quiet for a moment (turn.luau: only if it is still the owner's turn, and
-- never over words waiting in the draft). An alert that is due sounds
-- first, or the open microphone would hold it back until it was too late;
-- it is waited for only so long.
local function reopen()
	V.quiet_at = clock.uptime()
	-- A reply just finished: the owner may answer it at once, so the
	-- host's dictation credential is made ready now if it is not
	-- (prepare_direct, below).
	if V.prepared and host.prepare_listen then
		host.prepare_listen(true)
	end
	local epoch = turn.epoch()
	local latest = V.quiet_at + AFTER_SPEECH + soundturn.LATE
	local function open()
		if not (S.chat and V.phase == "idle") then return end
		if soundturn.busy() and clock.uptime() < latest then
			later(0.3, open)
			return
		end
		turn.dispatch({ type = "open", epoch = epoch })
	end
	later(AFTER_SPEECH, open)
end

local function hands_free_limit(): number
	local p = tonumber(choice(HANDS_FREE_LIMIT_PREF))
	return if p and table.find(HANDS_FREE_LIMITS, p) then p else 0
end

-- The words of a text, lower case, without punctuation.
local function tokens(text: string): { string }
	local out: { string } = {}
	for word in string.gmatch(string.lower(text), "[%w\128-\255']+") do
		table.insert(out, word)
	end
	return out
end

-- Whether what was heard is the device in the room speaking one of the
-- agent's recent replies: most of its words are in that reply's spoken
-- form (a recogniser mishears some), or it is a run of words straight
-- out of it.
local function echo(c: any, heard: string): boolean
	local said = tokens(heard)
	if #said < ECHO_MIN_WORDS then
		return false
	end
	if string.find(table.concat(tokens(ON_SCREEN), " "), table.concat(said, " "), 1, true) then
		return true
	end
	local seen = 0
	for i = #c.messages, 1, -1 do
		local m = c.messages[i]
		if m.from == "agent" then
			seen += 1
			if seen > ECHO_REPLIES then
				break
			end
			local theirs = tokens(M.spoken_form(tostring(m.text or "")))
			local has: { [string]: boolean } = {}
			for _, w in theirs do
				has[w] = true
			end
			local shared = 0
			for _, w in said do
				if has[w] then
					shared += 1
				end
			end
			if #theirs > 0 and shared / #said >= ECHO_SHARE then
				return true
			end
		end
	end
	return false
end

-- Whether what was heard is nothing a person meant: no letters or
-- digits at all, or a single filler sound.
local function noise(heard: string): boolean
	local word = string.lower(trim((string.gsub(phrase.fold(heard), "[%p%s]+", " "))))
	if not string.find(word, "[%w\128-\255]") then
		return true
	end
	return table.find(FILLERS, word) ~= nil
end

-- Whether replies on this pad come from the daemon's chosen service.
-- The owner chooses the service and its voice on the Mac; a pad's only
-- choice is its own: this device's voice, or the hosted one as set.
-- Until the owner chooses on this pad, it takes the hosted voice
-- whenever the daemon has one to use, and its own otherwise; a choice
-- made in the settings ("device" or "hosted") always wins.
-- The owner's choice of voice on this pad ("device", "hosted" or none):
-- read in one place.
local function chosen_source(): string?
	return choice(SOURCE_PREF)
end

local function hosted_on(): boolean
	local h = V.hosted
	return h ~= nil and h.available == true and chosen_source() ~= "device"
end

-- Why a reply is not tried in the hosted voice, or nil when it is (the
-- log says which voice spoke each reply, and why: notes/log-gaps,
-- 2026-12-18). The hosted voice is the one the owner hears unless they
-- chose this device's, or the service answered that it has none. Not yet
-- knowing (a cold start, a status ask that went unanswered) is no reason
-- to speak in the device's voice: the reply itself asks, and if the
-- hosted voice then fails, that reply says why (2026-12-18: replies were
-- on the local voice all morning and nothing said why).
local function hosted_refused(): string?
	if chosen_source() == "device" then
		return "pref_device"
	end
	local h = V.hosted
	if h ~= nil and h.available ~= true then
		return "status_unavailable:" .. tostring(h.reason or "")
	end
	if not S.can("audio_play") then
		return "no_audio_play"
	end
	return nil
end

-- The direct voice link (owner, 2026-12-14): on a host that offers it
-- (speech_direct), a hosted dictation streams from this device to the
-- recognition provider, and a hosted reply is fetched from the speech
-- provider, by the host itself, with a credential the Mac issues for that
-- one session. The credential is the host's alone: nothing here asks for
-- it, holds it or can see it. The relay through the Mac stands in when the
-- direct link cannot be made, and the owner is told, once for each reason
-- in a chat, that it did.
local function direct_ok(): boolean
	return S.can("speech_direct")
end

-- Tells the host when a direct dictation is likely: the chat is showing,
-- the owner chose hosted dictation and it can be used, and the app is in
-- the foreground. The host then keeps a credential ready, so the first
-- words are not held up by asking for one; it holds it, never this
-- module. Said only when it changes.
local function prepare_direct()
	if not host.prepare_listen or not direct_ok() then
		return
	end
	local likely = S.chat ~= nil and hosted_chosen() and foreground()
	if (V.prepared == true) ~= likely then
		V.prepared = likely
		host.prepare_listen(likely)
	end
end

local function direct_failed(what: string, why: string)
	-- Logged, never shown: which route a voice took is metadata, and the
	-- Mac standing in works (the owner, 2026-12-18).
	log("direct " .. what .. " link not made: " .. why .. "; relayed through the Mac")
end

-- A reply is being said in the device's voice though the owner did not
-- choose it. The owner is told once, until the hosted voice speaks again
-- (hosted_back): a fallback is visible, and ends by itself.
local function fell_to_device(reason: string)
	if V.fell_device then
		return
	end
	V.fell_device = reason
	-- Logged, never shown: which voice spoke is metadata (the owner,
	-- 2026-12-18: "I just don't need to be told about that sort of stuff").
	log("replies fell back to the device's voice: " .. reason)
end

local function hosted_back()
	if V.fell_device then
		log("the hosted voice is back", { after = V.fell_device })
		V.fell_device = nil
	end
end

-- Says words (already plain) in the owner's chosen voice, or in the one
-- named. why names the occasion in the log.
local function say(words: string, why: string, voice: string?, reply: any?)
	if output_muted() or not turn.audio_available() then
		return
	end
	if words == "" then
		-- Nothing to read aloud (the reply does not open with prose).
		log("reply not spoken: it does not open with a paragraph", { why = why })
		reopen()
		return
	end
	-- The microphone closes before any sound starts, and what was
	-- sounding stops (the rule above).
	close_mic("a voice was about to speak")
	hush()
	local mine = V.said
	-- The reply being said, whose row the voice's end settles.
	if reply ~= nil and type(reply.message) == "string" then
		V.current = { c = reply.c or S.chat, id = reply.message, said = reply.said, thread = reply.thread }
	end
	-- A reply being said shows as "speaking". A voice being tried from
	-- the settings does not: nothing on the sheet changes while it
	-- sounds, so the list the owner is working down stays where it is
	-- (an Android host rebuilds the sheet, and loses the list's place,
	-- when its tree changes shape).
	local trying = reply == nil
	if trying then
		V.trying = true
	else
		set_phase("speaking")
	end
	-- How it ended, for the reply's row (ended_reply): spoken unless
	-- said otherwise. Only the system's doing gets here: the owner's own
	-- stop bumps V.said before the host answers.
	local function ended(outcome: string?, because: string?)
		if V.said == mine then
			V.trying = false
			if trying then
				reopen()
				return
			end
			ended_reply(outcome or "spoken", because or "")
			set_phase("idle")
			-- What is still owed is said next, oldest first; then, in
			-- hands-free, the microphone.
			if S.chat then
				consider(S.chat)
			end
			if V.phase == "idle" then
				reopen()
			end
		end
	end
	-- A voice whose end the host never reports is taken as failed after
	-- SPEAK_LIMIT: it is tried again as any failure is, then given up,
	-- and the microphone is the owner's again.
	if not trying then
		host.after(SPEAK_LIMIT, function()
			if V.said ~= mine or V.phase ~= "speaking" then
				return
			end
			log("the voice did not finish in " .. tostring(SPEAK_LIMIT) .. " s: stopped")
			if speaks() then
				pcall(host.stop_speaking)
			end
			if S.can("audio_play") then
				soundturn.hush()
			end
			ended("failed", "the voice did not finish")
			-- (Unless something newer has begun, a late answer from the
			-- host is of no account.)
			if V.said == mine then
				V.said += 1
			end
		end)
	end
	-- The device's own voice: the one chosen, or the one being tried.
	-- A reply is said only in the daemon's spoken form (🎯T160: symbols,
	-- paths, hashes and versions by name, the one rule the hosted voice
	-- also gets), asked for by name as a clip is. That form is masked
	-- (service spokenWords): a password or a code in a reply is never read
	-- aloud. Without it the reply is not said, and the owner is told; its
	-- own words are never the fallback. A voice being tried says its own
	-- words.
	local function device()
		V.clip = false
		local chosen = voice or facts.setting("device_voice", VOICE_PREF)
		-- outcome: failed (tried again) or skipped (the daemon declined).
		-- A decline (skipped) is the service saying the reply is not to be
		-- read aloud, as on the hosted path, where it was never shown: it
		-- is logged, not toasted (2026-12-18: "its spoken form was not had
		-- (422)" showed only on the device's voice). A failure is shown.
		local function unsaid(reason: string, outcome: string)
			log("reply not spoken: " .. reason, { why = why, channel = "device", outcome = outcome })
			ended(outcome, reason)
		end
		local function speak(text: string)
			host.speak({ text = text, voice = if type(chosen) == "string" and chosen ~= "" then chosen else nil }, function(res: any)
				local r = if type(res) == "table" then res else {}
				log("spoke: " .. (if r.error then "error " .. tostring(r.error) elseif r.stopped then "stopped" else "finished"),
					{ why = why, voice = r.voice, quality = r.quality, language = r.language, volume = r.volume })
				if r.error then
					ended("failed", "the voice failed: " .. tostring(r.error))
				elseif r.stopped then
					ended("interrupted", "interrupted by the system")
				else
					ended()
				end
			end)
		end
		if reply == nil then
			speak(words)
			return
		end
		if not (voice == nil and type(reply.thread) == "string" and type(reply.message) == "string") then
			unsaid("it has no id to ask the daemon for its spoken form", "skipped")
			return
		end
		request("POST", "/v1/speech/words", { thread = reply.thread, message = reply.message }, function(ok, res, status)
			if V.said ~= mine then
				return -- stopped while the daemon was answering
			end
			if ok and type(res) == "table" and type(res.text) == "string" and res.text ~= "" then
				speak(res.text)
			else
				local code = tonumber(status) or 0
				unsaid("its spoken form was not had (" .. tostring(status) .. ")",
					if code >= CLIENT_ERROR and code < SERVER_ERROR then "skipped" else "failed")
			end
		end)
	end
	-- The hosted voice speaks only a reply, which the daemon is told by
	-- name: its thread and the item's id. Anything else (a voice being
	-- tried, a reply with no id) is said by the device.
	local refused: string? = if reply == nil then "not_a_reply"
		elseif voice ~= nil then "voice_named"
		elseif not (type(reply.thread) == "string" and type(reply.message) == "string") then "no_reply_id"
		else hosted_refused()
	local hosted = refused == nil
	log("speaking (" .. why .. ")", {
		chars = #words,
		hosted = hosted,
		channel = if not hosted then "device" elseif direct_ok() then "hosted-direct" else "hosted-relay",
		wanted = chosen_source() or "default",
		fell_because = refused,
		message = reply and reply.message,
	})
	-- Alerts already due sound first (soundturn.luau); a reply the owner
	-- stopped meanwhile is not begun.
	soundturn.speak(function()
		if V.said ~= mine then return end
		if not hosted then
			if reply and chosen_source() == "hosted" and not voice then
				log("reply not spoken: hosted speech is unavailable", { why = why, message = reply.message })
				ended("failed", "hosted speech is unavailable")
				return
			end
			if reply and refused ~= "pref_device" then
				-- The owner did not choose the device's voice: that it speaks
				-- is a failure, shown once until the hosted voice is back.
				fell_to_device(refused or "")
			end
			device()
			return
		end
		V.clip = true
		-- The hosted voice could not say this reply: it is said in the
		-- device's voice now, and the owner is shown that once (the next
		-- reply tries the hosted voice again). Only an owner who chose the
		-- hosted voice alone hears nothing instead.
		local function clip_failed(reason: string)
			if V.said ~= mine then return end
			log("hosted voice not used: " .. reason, { why = why, message = reply.message })
			if chosen_source() == "hosted" then
				ended("failed", reason)
				return
			end
			fell_to_device(reason)
			log("speaking (" .. why .. ")", { chars = #words, hosted = false, channel = "device", fell_because = "hosted_failed:" .. reason, message = reply.message })
			device()
		end
		-- The daemon takes no text from a pad: it reads the reply's first
		-- paragraph from the thread itself and returns an inline clip.
		local body = { thread = reply.thread, message = reply.message }
		local asked = clock.uptime()
		local function elapsed(): number
			return math.floor((clock.uptime() - asked) * 1000)
		end
		local function relayed()
			request("POST", "/v1/speech", body, function(ok, res, status)
				log("hosted voice answered " .. tostring(status), { why = why, ms = elapsed(), stopped = V.said ~= mine })
				if V.said ~= mine then
					return -- stopped while the service was answering
				end
				if not (ok and type(res) == "table" and type(res.data) == "string" and res.data ~= "") then
					-- A refusal (4xx) is
					-- the daemon saying this reply is not to be read aloud at
					-- all: it opens with code or a table, it is not the turn's
					-- final answer, or it was spoken already. Then nothing is.
					local code = tonumber(status) or 0
					if code >= CLIENT_ERROR and code < SERVER_ERROR then
						log("reply not spoken: the daemon declined (" .. tostring(code) .. ")", { why = why, reason = tostring(res) })
						ended("skipped", "the daemon declined it (" .. tostring(code) .. (if type(res) == "string" and res ~= "" then ": " .. res else "") .. ")")
					else
						clip_failed("service unavailable")
					end
					return
				end
				host.play_audio({ data = res.data, mime = "audio/mpeg", filename = "reply.mp3" }, function(played: any)
					local r = if type(played) == "table" then played else {}
					if r.error then
						clip_failed("the clip could not be played: " .. tostring(r.error))
						return
					end
					hosted_back()
					log("spoke: " .. (if r.stopped then "stopped" else "finished"), { why = why, voice = V.hosted and V.hosted.name, hosted = true, ms = elapsed() })
					if r.stopped then ended("interrupted", "interrupted by the system") else ended() end
				end)
			end)
		end
		if not direct_ok() then
			relayed()
			return
		end
		-- The host fetches the reply's first paragraph from the speech
		-- provider itself and plays it; a failure to fetch it says why and
		-- the relay is asked instead. A reply the Mac declines to have read
		-- (declined:) is not read at all, as through the relay.
		host.play_audio({ speech = body }, function(played: any)
			local r = if type(played) == "table" then played else {}
			if V.said ~= mine then
				return
			end
			local err = if type(r.error) == "string" then r.error else nil
			if err and string.sub(err, 1, 9) == "declined:" then
				log("reply not spoken: the daemon declined (" .. trim(string.sub(err, 10)) .. ")", { why = why, direct = true })
				ended("skipped", "the daemon declined it (" .. trim(string.sub(err, 10)) .. ")")
				return
			end
			if err and string.sub(err, 1, 7) == "direct:" then
				direct_failed("speech", trim(string.sub(err, 8)))
				relayed()
				return
			end
			if err then
				clip_failed("the clip could not be played: " .. err)
				return
			end
			hosted_back()
			log("spoke: " .. (if r.stopped then "stopped" else "finished"), { why = why, voice = V.hosted and V.hosted.name, hosted = true, direct = true, ms = elapsed() })
			if r.stopped then ended("interrupted", "interrupted by the system") else ended() end
		end)
	end)
end


-- The owner's choice of where speech is recognised changed (in the gear,
-- or from the Mac while this pad listens). A hosted listen under way
-- streams the microphone to the hosted service, which is only for as long
-- as it is the choice: the capture and its socket are stopped at once, and
-- nothing is sent. (A listen ending already has stopped capturing.)
function source_changed()
	if recognition_choice() ~= "hosted" then
		turn.dispatch({ type = "close", reason = "the recognition source changed", hosted_only = true })
	end
end

-- Words the recogniser is told to expect: the owner's own names and
-- terms, which no general model knows. A host or recogniser that takes no
-- hints ignores them. Only text the system authored, or the daemon vetted
-- as boring, goes to a recogniser: never a topic's own words, which can
-- carry a code or a key (the Overseer, 2026-12-14). The daemon's brief
-- tells the hosted recogniser the selected topic's vetted fields.
local VOCABULARY = {
	"Jevons", "Overseer", "Spyder", "Sentinel", "Pippa", "Fold", "bullseye", "mnemo",
	"cv", "pigeon", "sawmill", "sqlpipe", "Luau", "T3 Code", "Codex", "Claude", "worktree", "daemon",
}
local function hints(): { string }
	local out = table.clone(VOCABULARY)
	-- The owner's glossary, from the daemon (with its recognition status),
	-- so the device's recogniser leans to the same words as the hosted one.
	local terms = V.rec and V.rec.terms
	if type(terms) == "table" then
		for _, term in terms do
			if type(term) == "string" and term ~= "" and not table.find(out, term) then
				table.insert(out, term)
			end
		end
	end
	return out
end

-- The id of the topic the chat has open, which only selects among the
-- owner's own topics when the daemon briefs the recogniser (the words of
-- the brief are the daemon's).
local function open_topic(): string?
	local c = S.chat
	local t = c and c.topics
	local sel = type(t) == "table" and t.selected
	return if type(sel) == "table" and type(sel.id) == "string" then sel.id else nil
end

-- How the dictation under way ended, onto its row: once, the first end
-- wins, so a final that follows a failure leaves it failed. problem is
-- the host's own words for what failed, for the service's log.
local PROBLEM_MAX = 200
local function dictation_ended(outcome: string, problem: string?)
	local d = V.dictation
	if not d then
		return
	end
	V.dictation = nil
	facts.exec("UPDATE dictation SET ended_at = ?, outcome = ?, problem = NULLIF(?, '') WHERE id = ? AND outcome = 'listening'",
		{ facts.now_ms(), outcome, string.sub(problem or "", 1, PROBLEM_MAX), d.id })
end

-- Asks the host to listen (turn.luau's "hear"): by the daemon's hosted
-- recogniser when the turn is a hosted one, else by the device's.
local function hear(hosted: boolean, wait: boolean)
	soundturn.record()
	-- The daemon's hosted recogniser, when the owner chose it and it can:
	-- the microphone is streamed through the daemon (host.listen hosted).
	-- One continuous listen: its words come back as everything heard so
	-- far, and its one final arrives when the turn ends.
	if hosted then
		-- thread: the one the chat is bound to; the daemon puts the
		-- conversation in the brief only for it (and none of what a
		-- forked thread inherited from its parent).
		local c = S.chat
		-- direct: the host streams to the provider itself; session is
		-- this dictation's own id, which its credential and its usage
		-- report carry.
		local direct = direct_ok()
		local id = host.request_id()
		local thread = if c and type(c.thread_id) == "string" then c.thread_id else nil
		-- The dictation is a fact of this device (facts.luau): its timing
		-- is written onto it when the first words come (on_speech).
		-- One listen at a time: one still open was cut off without an end
		-- (the app was killed, or the host dropped it).
		dictation_ended("interrupted", "a new dictation began before this one ended")
		facts.exec("UPDATE dictation SET ended_at = ?, outcome = 'interrupted', problem = 'the app stopped while it listened' WHERE outcome = 'listening'", { facts.now_ms() })
		V.dictation = { id = id, timed = false }
		facts.exec("INSERT INTO dictation (id, thread_id, started_at, outcome) VALUES (?, ?, ?, 'listening') ON CONFLICT(id) DO NOTHING",
			{ id, thread or "", facts.now_ms() })
		host.listen({
			hosted = true,
			direct = if direct then true else nil,
			session = if direct then id else nil,
			wait = if wait then true else nil,
			topic = open_topic(),
			thread = thread,
		})
		return
	end
	-- The device's recogniser never stands in for a hosted one the owner
	-- would rather do without (device_ok): turn.luau asks before every
	-- listen, and this is the door every listen goes through.
	if not device_ok() then
		log("device recogniser refused: voice is off while hosted recognition cannot be used")
		turn.dispatch({ type = "close", reason = "voice is off" })
		return
	end
	-- continuous: an Android host that keeps one listen going across its
	-- recogniser's sessions, silently. Without it, a session's final
	-- arrives here and the next is started from here.
	-- locale: the device's own language, named, so the recogniser uses
	-- that model (the owner's accent) and not whatever it would pick. A
	-- device without that model on board is asked once more without the
	-- name; it stays on the device either way.
	local language = if V.any_locale then nil else V.voices and V.voices.language
	-- network: only when the owner chose it in the settings, on a host
	-- that offers it. Nothing else sends what they say off the device.
	local network = network_chosen()
	host.listen({
		on_device = not network,
		require_on_device = not network,
		network = if network then true else nil,
		locale = if type(language) == "string" and language ~= "" then language else nil,
		continuous = if S.can("speech_continuous") then true else nil,
		mute_media = if facts.setting("mute_media", MUTE_MEDIA_PREF) == true then true else nil,
		hints = hints(),
	})
end

-- The most corrections and text taken: the list is the owner's, but it
-- comes over the network, and this runs on every word heard.
local MAX_CORRECTIONS = 200
local MAX_CORRECTED_TEXT = 65536

-- The words heard, with the owner's corrections (the service's
-- recognition-replacements.json, in /v1/recognition/status): each way a
-- recogniser writes a name wrongly, and how it is written. Whole words
-- and phrases only, case ignored, the longest first, for every
-- recogniser's words, hosted, direct or on the device.
local function corrected(text: string): string
	local list = V.rec and V.rec.replacements
	if type(list) ~= "table" or text == "" or #text > MAX_CORRECTED_TEXT then
		return text
	end
	local fixes = {}
	for _, r in list do
		if type(r) == "table" and type(r.written) == "string" and type(r.heard) == "table" then
			for _, heard in r.heard do
				if type(heard) == "string" and heard ~= "" and #fixes < MAX_CORRECTIONS then
					table.insert(fixes, { string.lower(heard), r.written })
				end
			end
		end
	end
	table.sort(fixes, function(a, b)
		return #a[1] > #b[1]
	end)
	for _, fix in fixes do
		local heard, written = fix[1], fix[2]
		local lower = string.lower(text)
		local out, at = {}, 1
		while true do
			local first, last = string.find(lower, heard, at, true)
			if not first then
				break
			end
			local before = if first > 1 then string.sub(lower, first - 1, first - 1) else ""
			local after = string.sub(lower, last + 1, last + 1)
			if string.find(before, "^%w") or string.find(after, "^%w") then
				-- Part of a longer word: left as it is.
				table.insert(out, string.sub(text, at, first))
				at = first + 1
			else
				table.insert(out, string.sub(text, at, first - 1))
				table.insert(out, written)
				at = last + 1
			end
		end
		table.insert(out, string.sub(text, at))
		text = table.concat(out)
	end
	return text
end
M.corrected = corrected

-- Speech from the host: words so far, a session's final words (with
-- whether the recogniser confirmed them), or a failure.
function M.on_speech(ev: any)
	if type(ev) == "table" and type(ev.text) == "string" then
		if not S.mac_unreachable and trim(ev.text) ~= "" then V.warned = nil end
		ev.text = corrected(ev.text)
		if type(ev.doubts) == "table" then
			for i, w in ev.doubts do
				if type(w) == "string" then
					ev.doubts[i] = corrected(w)
				end
			end
		end
	end
	local c = S.chat
	if c and type(ev) == "table" and ev.error == "denied" and c.turn == nil then
		-- The microphone was refused after the turn that asked had been put away
		-- (the permission prompt takes the foreground, and a turn does not
		-- outlive that): the refusal is still said, in words, with the way to
		-- turn it on.
		dictation_ended("failed", ev.error)
		state(c).note = turn.MIC_DENIED
		return
	end
	if type(ev) == "table" then
		if type(ev.relayed) == "string" and (ev.final == true or ev.error ~= nil) then
			direct_failed("dictation", ev.relayed)
		end
		local d = V.dictation
		if d and not d.timed and type(ev.first_words_ms) == "number" then
			-- How quickly the first words came, onto the dictation's state:
			-- for the service, never the owner's screen.
			d.timed = true
			local route = if ev.engine == "direct" then "direct" else "relay"
			if type(ev.warm) == "boolean" then
				facts.exec("UPDATE dictation SET route = ?, first_words_ms = ?, warm_key = ? WHERE id = ?",
					{ route, math.floor(ev.first_words_ms), if ev.warm then 1 else 0, d.id })
			else
				facts.exec("UPDATE dictation SET route = ?, first_words_ms = ? WHERE id = ?",
					{ route, math.floor(ev.first_words_ms), d.id })
			end
		end
		if ev.error ~= nil then
			dictation_ended("failed", tostring(ev.error))
		elseif ev.final == true then
			dictation_ended("stopped")
		end
	end
	turn.dispatch({ type = "speech", ev = ev })
end

-- The host sends one level per 100 ms, the square root of RMS.
-- Two frames at four times the quiet RMS suggest speech restarting.
-- Allow one extension per partial so road noise cannot hold a turn open.
-- Whether the open microphone has just heard what may be the owner
-- beginning to speak (VOICE_OVER above).
local function voice_heard(): boolean
	local e = V.ear
	if V.phase ~= "listening" or not e or not e.voiced then return false end
	local now = clock.uptime()
	return now - e.voiced < QUIET_BEFORE_SPEECH and now - e.since < NOISE_AFTER
end

function M.on_level(ev: any)
	if type(ev) ~= "table" or type(ev.level) ~= "number" then return end
	local now = clock.uptime()
	-- The pad's own tick, not the room (COUNT_ECHO).
	if V.ticked and now - V.ticked < COUNT_ECHO then return end
	if V.phase == "listening" then
		-- (V.ear is this listen's: set_phase forgets it.)
		local e = V.ear or { floor = math.max(ev.level, LEVEL_FLOOR), loud = 0 }
		V.ear = e
		e.floor = math.max(math.min(e.floor, ev.level), LEVEL_FLOOR)
		e.loud = if ev.level > VOICE_OVER * e.floor then e.loud + 1 else 0
		if e.loud >= VOICE_FRAMES then
			-- since: when this stretch of sound began. It ends, and a new one
			-- may begin, once it has been quiet for QUIET_BEFORE_SPEECH.
			if not e.voiced or now - e.voiced >= QUIET_BEFORE_SPEECH then e.since = now end
			e.voiced = now
		end
	end
	local t = S.chat and S.chat.turn
	if not t or not t.hosting or not t.left or t.held or t.phase ~= "listening" or t.extended
		or type(ev) ~= "table" or type(ev.level) ~= "number" then return end
	t.floor = math.min(t.floor or ev.level, ev.level)
	t.loud = if ev.level > 2 * t.floor then (t.loud or 0) + 1 else 0
	if t.loud >= 2 and t.left <= 1 then
		t.left, t.extended = turn.env.pause(), true
	end
end

-- A NULL in a fact's arguments (NULLIF(?, -1)): positions are never
-- negative.
local NONE = -1

-- What this chat decided in one conversation, in memory (a verdict it
-- could not write, how long each owed reply has waited, the tries of a
-- failing voice, where rows were last pruned, the conversation's attention
-- row). Keyed by thread, so
-- nothing decided for one conversation is ever applied to another
-- (review of round 2, 2026-12-17: one map for the whole sheet judged a
-- conversation's owed replies against the page of the next).
local function memo(c: any, thread: string?): any
	local st = state(c)
	local key = thread or (if type(c.thread_id) == "string" then c.thread_id else "")
	st.threads = st.threads or {}
	local m = st.threads[key]
	if m == nil then
		m = { voiced = {}, waited = {}, tries = {} }
		st.threads[key] = m
	end
	return m
end

-- This device's attention to a conversation (facts.luau, voice_thread),
-- kept so that it outlives a switch of conversation and a restart:
--   upto         replies at or before it are not this device's to decide:
--                what the thread held when this device first read it is
--                not a reply to anything said here
--   speaker      the manual latch, written by the speaker control
--   await_after  compatibility with an outstanding pre-upgrade turn only
--   hands_free_after  unread replies covered by a hands-free session

-- The conversation's attention, from memory or its row; made at its first
-- read when it has none. Nil until the thread has been read, and while the
-- device's facts are still on their way (a row from before a restart must
-- not be taken for a first read).
local function began(c: any): any?
	if c.next == nil then
		return nil
	end
	local m = memo(c)
	if m.attn == nil then
		local row: any = nil
		if type(c.thread_id) == "string" then
			local rows = facts.query([[SELECT upto, speaker, await_after, await_cancelled, hands_free_after
				FROM voice_thread WHERE thread_id = ?]], { c.thread_id })
			if rows == nil and not facts.unsupported() then
				return nil
			end
			row = if rows then rows[1] else nil
		end
		if row then
			m.attn = { upto = tonumber(row.upto) or c.next, speaker = row.speaker == 1,
				await_after = tonumber(row.await_after), await_cancelled = row.await_cancelled == 1,
				hands_free_after = tonumber(row.hands_free_after) }
		else
			local upto = c.next
			if type(c.thread_id) == "string" and not facts.unsupported() then
				local ok, err = facts.exec([[INSERT INTO voice_thread (thread_id, upto, at) VALUES (?, ?, ?)
					ON CONFLICT(thread_id) DO NOTHING]], { c.thread_id, upto, facts.now_ms() })
				if not ok then
					log("attention not kept: " .. tostring(err), { thread = c.thread_id })
					return nil
				end
			end
			m.attn = { upto = upto, speaker = false, await_cancelled = false }
		end
	end
	return m.attn
end

-- This is the only write to the manual latch. The speaker control calls
-- it directly, and its column is absent from all turn and verdict writes.
local function set_latch(c: any, on: boolean): boolean
	local a = began(c)
	if a and a.speaker == on then
		return true
	end
	if a then
		if type(c.thread_id) == "string" and not facts.unsupported() then
			local ok = facts.exec("UPDATE voice_thread SET speaker = ?, at = ? WHERE thread_id = ?",
				{ if on then 1 else 0, facts.now_ms(), c.thread_id })
			if not ok then
				return false
			end
		end
		a.speaker = on
		return true
	end
	return false
end

local function save_turns(c: any, a: any, after: number?, cancelled: boolean, hands_after: number?)
	if a.await_after == after and a.await_cancelled == cancelled and a.hands_free_after == hands_after then
		return
	end
	if type(c.thread_id) == "string" and not facts.unsupported() then
		local ok, err = facts.exec([[UPDATE voice_thread SET await_after = NULLIF(?, -1),
			await_cancelled = ?, hands_free_after = NULLIF(?, -1), at = ? WHERE thread_id = ?]],
			{ after or NONE, if cancelled then 1 else 0, hands_after or NONE, facts.now_ms(), c.thread_id })
		if not ok then
			log("voice turn not kept: " .. tostring(err), { thread = c.thread_id })
			return
		end
	end
	a.await_after, a.await_cancelled, a.hands_free_after = after, cancelled, hands_after
end

local function hands_free_speaks(c: any): boolean
	return state(c).sticky == true and not memo(c).speaker_muted
end

local function reply_waiting(c: any, st: any): boolean
	local m = memo(c)
	local a = m.attn
	return m.waiting == true or (a ~= nil and (a.hands_free_after ~= nil or (a.await_after ~= nil and not a.await_cancelled)))
		or V.phase == "speaking" or (st.queued or 0) > 0
end

-- Whether a reply is said is a fact of this device (facts.luau,
-- reply_voice), keyed by the reply's own id, never by its position:
--   due      owed aloud: decided once, when the reply is finished and the
--            app can speak, from the speaker and the turn it answers
--   spoken   said to its end
--   skipped  owed and not said: the voice failed again, the daemon
--            declined it, the reply left the page, or the system held it
--            off too long under the "recent" backlog. Logged, with its
--            reason in the row; never shown (the owner, 2026-12-18: whether
--            a reply was spoken is not the screen's business).
--   silent   never owed.
-- A reply stops being owed only by the owner's own act or with a logged
-- reason (review of 33828c042, 2026-12-17). Whatever the system does to
-- it leaves it due: a stop the host reports and the owner did not make
-- (iOS's audio interruption, a call among them), the app going behind or
-- being killed, the conversation changing, a module failing, a verdict
-- that could not be written.
-- Whenever the voice is free it says the oldest due reply. A reply that
-- arrives while another is said, or while the owner talks, waits its
-- turn (2026-12-17: the Fold, in hands-free with the speaker on, said
-- only the newest of the replies that came during one). A new bundle or
-- an app restart finds what is owed where it was.
local DUE, SPOKEN, SKIPPED, SILENT = "due", "spoken", "skipped", "silent"
local CANCELLED_REPLY = "the owner turned off reply audio"
local STOPPED_REPLY = "the owner stopped it"

-- The backlog (M.set_backlog): "recent" (as installed) gives up a due
-- reply once it has waited STALE_AFTER seconds while the voice was free
-- (time the owner talks or another reply is said does not count), and
-- says so; "all" (car mode) says every due reply in order however long
-- it waited. A reply is begun TRIES times at most, whether the voice failed
-- or the system stopped it: one stopped again and again is never read from
-- its start for ever. After a stop or a failure the voice waits before it
-- tries again, HOLD_FIRST seconds, doubling up to HOLD_MOST after stops: a
-- call is not talked into.
local STALE_AFTER = 180
local MS = 1000
local TRIES = 2
local HOLD_FIRST = 5
local HOLD_MOST = 60
local FREE_STEP = 5 * MS
-- How long a verdict that is not owed any more is kept for a conversation
-- the pad no longer shows, or with no place in it (an earlier bundle's).
local KEEP_LOOSE_MS = 7 * 24 * 3600 * MS

local function backlog(): string
	return if S.voice_backlog == "all" then "all" else "recent"
end

-- Names the words that were said (a reply's spoken first paragraph), so
-- an amendment to them can be told from one below them.
local function fingerprint(text: string): string
	local h = 5381
	for i = 1, #text do
		h = bit32.band(h * 33 + string.byte(text, i), 0xFFFFFFFF)
	end
	return string.format("%d:%08x", #text, h)
end

-- The verdict on each reply of the conversation, by id ({message_id,
-- state, why, due_at, waited_ms, said}): this device's reply_voice rows,
-- under what this chat decided since (memo). This device's own word
-- in memory stands: a verdict it could not write never leaves the row it
-- could not change in charge. ids are the replies to look up; due rows
-- come whatever their id.
local function verdicts(c: any, ids: { string }): { [string]: any }?
	local out: { [string]: any } = {}
	if type(c.thread_id) == "string" then
		local marks: { string } = {}
		local args: { any } = { c.thread_id }
		for _, id in ids do
			table.insert(marks, "?")
			table.insert(args, id)
		end
		local sql = "SELECT message_id, state, why, due_at, waited_ms, said FROM reply_voice WHERE thread_id = ? AND (state = 'due'"
			.. (if #marks > 0 then " OR message_id IN (" .. table.concat(marks, ", ") .. ")" else "") .. ")"
		local rows = facts.query(sql, args)
		if rows == nil and not facts.unsupported() then
			return nil
		end
		for _, r in rows or {} do
			if type(r.message_id) == "string" then
				out[r.message_id] = r
			end
		end
	end
	for id, row in memo(c).voiced do
		out[id] = row
	end
	return out
end

-- Records this device's verdict on a reply (and the log line saying it).
-- extra: {position, said}, kept when not given, and thread: the reply's
-- conversation when it is not the one shown (a reply being said when the
-- conversation changed).
local function mark(c: any, id: string, s: string, why: string, extra: any?)
	local thread = if extra and type(extra.thread) == "string" then extra.thread else c.thread_id
	local m = memo(c, thread)
	local now = facts.now_ms()
	local was = m.voiced[id]
	local due_at = if was and was.due_at then was.due_at else now
	local position = if extra and extra.position then extra.position elseif was then was.position else nil
	local said = if extra and extra.said then extra.said elseif was and was.said then was.said else ""
	local waited = m.waited[id] or (if was then tonumber(was.waited_ms) else nil) or 0
	m.voiced[id] = { message_id = id, state = s, why = why, due_at = due_at, position = position, said = said, waited_ms = waited }
	if type(thread) == "string" then
		-- (A nil in the arguments would end the list there: NONE stands for
		-- NULL, so a verdict on a reply whose place is not known is kept.)
		local ok, err = facts.exec([[INSERT INTO reply_voice (message_id, thread_id, state, why, due_at, at, position, waited_ms, said) VALUES (?, ?, ?, ?, ?, ?, NULLIF(?, -1), ?, ?)
			ON CONFLICT(message_id) DO UPDATE SET state = excluded.state, why = excluded.why, at = excluded.at,
				position = COALESCE(excluded.position, reply_voice.position), waited_ms = excluded.waited_ms,
				said = CASE WHEN excluded.said = '' THEN reply_voice.said ELSE excluded.said END]],
			{ id, thread, s, why, due_at, now, position or NONE, math.floor(waited), said })
		m.voiced[id].unsaved = not ok and not facts.unsupported()
		if not ok and facts.ready() then
			log("reply verdict not kept: " .. tostring(err), { message = id })
		end
	end
	if s == SKIPPED or s == SILENT then
		log("reply not spoken: " .. why, { message = id })
	end
end

-- The owner stopped output. Existing obligations get a visible verdict.
-- Keep a cancelled dictated turn's boundary until its own reply arrives.
function release(c: any, why: string)
	local st = state(c)
	local m = memo(c)
	local a = began(c)
	local rows = verdicts(c, {})
	if not a or not rows then
		m.release = why
		return
	end
	m.release = nil
	for id, row in rows do
		if row.state == DUE then
			mark(c, id, SKIPPED, why)
		end
	end
	if type(c.thread_id) == "string" and not facts.unsupported() then
		local ok = facts.exec([[UPDATE owner_message SET voice_cancelled = 1
			WHERE thread_id = ? AND voice_reply = '' AND voice_cancelled = 0]], { c.thread_id })
		if not ok then
			m.release = why
			S.show_toast("Could not save the stop. Try again.")
			return
		end
	end
	save_turns(c, a, a.await_after, a.await_after ~= nil, nil)
	m.waiting = false
	st.queued, st.mic_wait = 0, nil
end

-- The reply being said, if any ({c, id, said}): the voice that stops it
-- says what became of it.
function settle(s: string, why: string)
	local cur = V.current
	V.current = nil
	if cur and cur.c then
		mark(cur.c, cur.id, s, why, { said = if s == SPOKEN then cur.said else nil, thread = cur.thread })
	end
end

-- How the voice ended for the reply being said, when it was not the
-- owner's doing (the owner's own stop bumps V.said first, so its
-- callbacks never get here). interrupted: the system stopped it; the voice
-- waits, and the reply stays owed. failed: the voice could not say it.
-- Either way it is tried again, TRIES times in all, then given up (logged).
-- Anything else settles the row.
function ended_reply(outcome: string, why: string)
	local cur = V.current
	if cur == nil or cur.c == nil then
		return
	end
	local interrupted = outcome == "interrupted"
	if outcome == "failed" and S.background_audio then cue_off(true) end
	if interrupted or outcome == "failed" then
		V.current = nil
		local wait = HOLD_FIRST
		if interrupted then
			V.backoff = math.min((V.backoff or HOLD_FIRST / 2) * 2, HOLD_MOST)
			wait = V.backoff
		end
		local tries = memo(cur.c, cur.thread).tries
		tries[cur.id] = (tries[cur.id] or 0) + 1
		local again = tries[cur.id] < TRIES
		-- After a stop the wait holds even for a reply given up: whatever
		-- took the sound still has it.
		if again or interrupted then
			V.hold_until = clock.uptime() + wait
			clock.due("voice.hold", V.hold_until)
		end
		if again then
			mark(cur.c, cur.id, DUE, why, { thread = cur.thread })
			if interrupted then
				log("reply interrupted: tried again in " .. tostring(wait) .. " s", { message = cur.id })
			end
		else
			mark(cur.c, cur.id, SKIPPED, why, { thread = cur.thread })
		end
	else
		if outcome == SPOKEN then
			V.backoff = nil
			memo(cur.c, cur.thread).tries[cur.id] = nil
		end
		settle(outcome, why)
	end
end

-- Muting (a hold on the speaker) lets go of what is owed, and of what
-- the run under way will say.
local function discard_output(c: any)
	local st = state(c)
	release(c, "muted")
	st.silent_run = c.active_run
	st.silent_until_idle = c.running and c.active_run == nil
	st.mic_wait, st.unanswered = nil, nil
end

-- The owner gave the pad its sound back (Jevons mute lifted by a tap or
-- a hold). A verdict taken while it was silenced must not outlive the
-- silence: the newest reply of the conversation, if it went unsaid only
-- because the pad was silenced when it arrived, is owed again (2026-12-18:
-- the owner, driving, restored the sound and asked to hear the last reply;
-- it had been skipped for good while muted). Only the newest: a backlog
-- read out in the car is not what was asked. A reply the owner silenced
-- themselves (the hold itself, a stop while it was said) stays unsaid, and
-- the speaker's own latch keeps its rule: a reply cancelled by turning the
-- speaker off is the owner's act (voice_test's model holds that).
local function owe_missed(c: any)
	if type(c.thread_id) ~= "string" then
		return
	end
	local m = memo(c)
	local best: any = nil
	local rows = if facts.unsupported() then nil else facts.query([[SELECT message_id, state, why, position
		FROM reply_voice WHERE thread_id = ? AND position IS NOT NULL ORDER BY position DESC LIMIT 1]], { c.thread_id })
	if rows and rows[1] then
		best = m.voiced[rows[1].message_id] or rows[1]
	end
	for _, row in m.voiced do
		if row.position and (best == nil or best.position == nil or tonumber(row.position) > tonumber(best.position)) then
			best = row
		end
	end
	if best and best.state == SKIPPED and best.why == CANCELLED_REPLY and type(best.message_id) == "string" then
		m.waited[best.message_id] = 0
		m.tries[best.message_id] = nil
		mark(c, best.message_id, DUE, "the sound came back", { position = tonumber(best.position) })
		log("reply owed again: the sound came back", { message = best.message_id })
	end
end

-- Lifts the Jevons mute, by a tap or a hold on the speaker.
local function restore_sound(c: any, how: string)
	set_output_mute(false)
	log("sound restored (" .. how .. ")")
	owe_missed(c)
end

-- Verdicts below the transcript go with it, unless still owed; so do loose ones of other conversations, or
-- with no place in this one, after KEEP_LOOSE_MS.
local function prune(c: any, lowest: number)
	local m = memo(c)
	if m.pruned_below == lowest or type(c.thread_id) ~= "string" then
		return
	end
	m.pruned_below = lowest
	for id, row in m.voiced do
		if row.position and row.position < lowest and row.state ~= DUE then
			m.voiced[id] = nil
		end
	end
	if facts.ready() then
		facts.exec([[DELETE FROM reply_voice WHERE state != 'due'
			AND ((thread_id = ? AND position < ?) OR ((thread_id != ? OR position IS NULL) AND at < ?))]],
			{ c.thread_id, lowest, c.thread_id, facts.now_ms() - KEEP_LOOSE_MS })
	end
end

-- A send and its claim on an answer are one fact. Read all open claims,
-- independently of the composer's bounded list of recent bubbles. A run
-- can cover several owner messages (steering), but never another run.
local function dictated_turns(c: any, a: any): { any }?
	if type(c.thread_id) ~= "string" or facts.unsupported() then
		return {}
	end
	local rows = facts.query([[SELECT id, voice_run, voice_position, speaker, voice_cancelled
		FROM owner_message
		WHERE thread_id = ? AND voice_reply = '']], { c.thread_id })
	if not rows then
		return nil
	end
	-- A previous bundle recorded only its last dictated send. Recover
	-- that specific pre-upgrade message, never the next owner on the page.
	if a.await_after ~= nil then
		local old = facts.query([[SELECT id, voice_run, voice_position FROM owner_message
			WHERE thread_id = ? AND spoken = 1 AND voice_reply IS NULL
			ORDER BY pk DESC LIMIT 1]], { c.thread_id })
		if not old then
			return nil
		end
		if old[1] then
			old[1].legacy = true
			old[1].voice_cancelled = if a.await_cancelled then 1 else 0
			table.insert(rows, old[1])
		end
	end
	if #rows == 0 then
		return rows
	end
	local landed, refused = {}, {}
	for _, row in compose.sent(c.thread_id) do
		if row.message_id ~= "" then
			landed[row.message_id] = row.id
		elseif row.replaced or row.refused ~= "" then
			refused[row.id] = true
		end
	end
	local owners = {}
	for _, msg in c.messages do
		if msg.from == "owner" and msg.position then
			local id = landed[msg.message_id] or turn.name_of(msg)
			if id then
				owners[id] = msg
			end
		end
	end
	local turns = {}
	for _, row in rows do
		if refused[row.id] then
			continue
		end
		local owner = owners[row.id]
		if owner then
			row.owner = owner
			local run = owner.run or row.voice_run
			if run ~= row.voice_run or owner.position ~= row.voice_position then
				local ok, err = facts.exec([[UPDATE owner_message
					SET voice_run = NULLIF(?, ''), voice_position = ? WHERE id = ?]],
					{ run or "", owner.position, row.id })
				if not ok then
					log("could not keep the dictated turn's run: " .. tostring(err), { message = row.id })
				end
			end
			row.voice_run, row.voice_position = run, owner.position
		end
		table.insert(turns, row)
	end
	return turns
end

-- The thread was read, or the voice became free: each reply finished
-- since the chat opened is decided once, by its id, while the app can
-- speak, and the oldest reply still owed is said when nothing else is.
function consider(c: any)
	local st = state(c)
	local a = began(c)
	if a == nil then
		return
	end
	local m = memo(c)
	-- A call or the loss of a window without a background session
	-- leaves the reply due until the voice can use the audio again.
	if not turn.audio_available() then
		V.free_at = nil
		return
	end
	if m.release then
		release(c, m.release)
		if m.release then
			return
		end
	end
	local hands_free = hands_free_speaks(c)
	local hands_after: number? = a.hands_free_after
	local awaiting, cancelled = a.await_after, a.await_cancelled
	local upto = a.upto
	local silenced = output_muted()
	local muted = silenced or st.silent_until_idle == true
	local active = c.active_run
	-- The replies: the last thing the agent said in each finished run.
	-- What it wrote on the way there is text only, and the private
	-- acknowledgement is never a reply.
	local last: { [any]: any } = {}
	local order: { any } = {}
	-- Older transcripts have no run IDs. Pair their owner turns and
	-- answers in transcript order, including typed turns. More text
	-- without another turn still belongs to the same answer.
	local unnamed: { any } = {}
	local next_owner = 1
	local group: any = ""
	local ids: { string } = {}
	local positions: { [string]: number } = {}
	local by_id: { [string]: any } = {}
	local lowest: number? = nil
	-- (Whether one of the owner's messages came before it, for the log.)
	local typed: { [any]: boolean } = {}
	local owner_seen = false
	for _, m in c.messages do
		if type(m.position) == "number" and (lowest == nil or m.position < lowest) then
			lowest = m.position
		end
		if m.from == "owner" and m.position and m.position > upto then
			owner_seen = true
			if m.run == nil then
				table.insert(unnamed, m)
			end
		end
		if m.from == "agent" and type(m.id) == "string" and m.position then
			positions[m.id] = m.position
			by_id[m.id] = m
			if not shown.hidden(m) and not m.live and m.position > upto then
				local done = if m.run ~= nil and active ~= nil then m.run ~= active else not c.running
				if done then
					if m.run == nil and unnamed[next_owner] then
						group = unnamed[next_owner]
						next_owner += 1
					end
					local run = m.run or group
					if last[run] == nil then
						table.insert(order, run)
					end
					last[run] = m
					typed[run] = owner_seen
				end
			end
		end
	end
	for _, run in order do
		table.insert(ids, last[run].id)
	end
	local known = verdicts(c, ids)
	if known == nil then
		return
	end
	local turns = dictated_turns(c, a)
	if not turns then
		return -- storage is unavailable, not evidence of a typed turn
	end
	-- A finished run gives all the sends that steered it the same
	-- answer. A missing run id is not a wildcard for other runs.
	local answers_by_id = {}
	for _, claim in turns do
		local answer = last[claim.voice_run or claim.owner]
		if answer and claim.voice_position and answer.position > claim.voice_position then
			claim.answer = answer.id
			local requests = answers_by_id[answer.id] or { wanted = false }
			requests.wanted = requests.wanted or (claim.voice_cancelled ~= 1 and (claim.speaker ~= 0 or not speaks()))
			answers_by_id[answer.id] = requests
		end
	end
	local hands_decided: number? = nil
	local hands_unkept = false
	for _, run in order do
		local m = last[run]
		local row = known[m.id]
		local answers = answers_by_id[m.id]
		local hands_owed = if hands_after ~= nil then m.position > hands_after else hands_free
		local owed = answers or a.speaker == true or hands_owed
		if row == nil or (answers and row.state == SILENT) then
			local s, why
			if not owed then
				s, why = SILENT, if typed[run] then "typed turn" else "not an answer to this pad"
			elseif (answers and not answers.wanted) or silenced or memo(c).speaker_muted
				-- A hold silenced the run then under way. A turn dictated
				-- since asks for its own answer, though it steered that run
				-- (what was owed at the hold is no longer wanted: release).
				or (not answers and (st.silent_until_idle == true or (st.silent_run ~= nil and m.run == st.silent_run))) then
				s, why = SKIPPED, CANCELLED_REPLY
			elseif not speaks() then
				s, why = SKIPPED, "this device cannot speak"
			elseif answers then
				s, why = DUE, "reply to a spoken turn"
			else
				s, why = DUE, "the speaker is on"
			end
			mark(c, m.id, s, why, { position = m.position })
			known[m.id] = memo(c).voiced[m.id]
		elseif row.state == SPOKEN and m.edited and (row.said or "") ~= "" and not muted
			and row.said ~= fingerprint(M.spoken_form(tostring(m.text or ""))) then
			-- Amended after it was said (or while it was): the words the
			-- owner heard are not the reply any more: the new ones are
			-- said, as they are, with nothing before them.
			mark(c, m.id, DUE, "amended", { position = m.position })
			known[m.id] = memo(c).voiced[m.id]
		end
		if known[m.id].unsaved then
			hands_unkept = hands_unkept or hands_owed
		elseif hands_owed then
			hands_decided = math.max(hands_decided or upto, m.position)
		end
	end
	-- Link only after the verdict is durable. A kill between those writes
	-- finds that same verdict and completes the link without speaking twice.
	m.waiting = false
	local on_page = false
	for _, claim in turns do
		local answer = claim.answer
		if answer and not known[answer].unsaved then
			if claim.legacy then
				awaiting, cancelled = nil, false
				continue
			end
			local ok, err = facts.exec([[UPDATE owner_message SET voice_reply = ?
				WHERE id = ? AND voice_reply = '']], { answer, claim.id })
			if not ok then
				log("could not keep the dictated turn's answer: " .. tostring(err), { message = claim.id })
			end
		elseif claim.voice_cancelled ~= 1 and claim.speaker ~= 0 then
			m.waiting = true
			on_page = on_page or claim.voice_position ~= nil
		end
	end
	if not m.waiting then
		st.mic_wait = nil
	end
	if st.silent_until_idle and not c.running then
		st.silent_until_idle = nil
	end
	if hands_decided ~= nil and not hands_unkept then
		hands_after = if hands_free then hands_decided else nil
	end
	save_turns(c, a, awaiting, cancelled, hands_after)
	if lowest then
		prune(c, lowest)
	end
	-- The time a due reply waits while the voice is free (not saying
	-- another reply, the owner not talking, the app in front): only that
	-- counts towards the age limit.
	local now = facts.now_ms()
	local free = V.phase == "idle" and not V.trying and not output_muted()
	-- (Reads come every second; a gap longer than FREE_STEP is not
	-- counted, so a stalled read never ages a reply.)
	local dt = if free and V.free_at then math.min(math.max(0, now - V.free_at), FREE_STEP) else 0
	V.free_at = if free then now else nil
	-- What is owed, oldest first. (known holds this conversation's rows
	-- only; one owed in another conversation waits there.)
	local owed: { any } = {}
	local saying = if V.current then V.current.id else nil
	for id, row in known do
		if row.state == DUE and id ~= saying then
			local waited = (m.waited[id] or tonumber(row.waited_ms) or 0) + dt
			m.waited[id] = waited
			if positions[id] == nil then
				-- Not in the page read: given up only once the page has
				-- moved past it (an unread page proves nothing).
				if lowest ~= nil then
					mark(c, id, SKIPPED, "it is no longer in the conversation's page")
				end
			elseif backlog() ~= "all" and waited > STALE_AFTER * MS then
				mark(c, id, SKIPPED, "it waited more than " .. tostring(STALE_AFTER) .. " s")
			else
				table.insert(owed, { id = id, position = positions[id], why = row.why })
			end
		end
	end
	table.sort(owed, function(a: any, b: any): boolean
		return a.position < b.position
	end)
	-- Where every reply is said however long it waited (car mode), only
	-- the newest few are: after a long absence the rest are given up, each
	-- logged, so the owner is not read an hour of replies.
	local cap = tonumber(S.voice_backlog_cap)
	if cap and cap >= 1 then
		while #owed > cap do
			local oldest = table.remove(owed, 1)
			mark(c, oldest.id, SKIPPED, "more than " .. tostring(cap) .. " replies were waiting to be said")
		end
	end
	st.queued = #owed
	if #owed == 0 then
		-- Hands-free: the agent is idle and no answer to the turn is in
		-- sight. After a few reads the turn is the owner's again.
		if st.mic_wait and st.sticky and on_page and not c.running and V.phase == "idle" then
			st.unanswered = (st.unanswered or 0) + 1
			if st.unanswered >= NO_ANSWER_READS then
				st.unanswered, st.mic_wait = nil, nil
				log("no answer to the spoken turn: the microphone reopens")
				reopen()
			end
		else
			st.unanswered = nil
		end
		return
	end
	st.unanswered = nil
	-- One voice at a time: what is owed meanwhile is taken up when this
	-- one ends. Nothing is said while muted, nor straight after the
	-- system stopped the voice (V.hold_until).
	if V.phase == "speaking" or V.trying or output_muted() then
		return
	end
	if V.hold_until and clock.uptime() < V.hold_until then
		return
	end
	if V.phase == "listening" then
		-- The owner is talking, or may be about to: a reply waits for the
		-- end of their turn. A microphone the owner opened by a tap
		-- holds speech from the moment it opens. In hands-free the
		-- microphone is open whenever it is their turn, so there it
		-- closes for the reply and reopens after it, but only once it
		-- has been open and heard nothing for QUIET_BEFORE_SPEECH: a
		-- reply must not start in the instant they begin to speak.
		-- Quiet is no word recognised and, where the host reports the
		-- microphone's level, no voice begun either (voice_heard): the
		-- first word of a sentence is a second or more behind the voice.
		local t: any = c.turn or {}
		local silent = (t.done or "") == "" and (t.heard or "") == "" and not t.left and t.phase ~= "stopping"
			and (t.silent or 0) >= QUIET_BEFORE_SPEECH and not voice_heard()
		if not ((a.speaker or hands_free) and silent and st.sticky) then
			return
		end
	end
	-- The oldest owed reply. One that does not open with a paragraph is
	-- asked for like any other: the daemon answers with ON_SCREEN. One the
	-- pad hides (amended to a dot) is given up (logged). At most #owed
	-- steps: nothing here loops.
	for i, next_one in owed do
		local reply = by_id[next_one.id]
		st.queued = #owed - i
		if shown.hidden(reply) then
			mark(c, next_one.id, SKIPPED, "it is no longer shown")
		else
			local words = M.spoken_form(tostring(reply.text or ""))
			st.note = nil
			say(if words == "" then ON_SCREEN else words, next_one.why or "the speaker is on", nil,
				{ thread = c.thread_id, message = reply.id, c = c, said = fingerprint(words) })
			return
		end
	end
end

-- Whether the reply to what the owner writes now will be spoken on this
-- device: true or false, or nil when it cannot yet be known (the
-- conversation has not been read, so it has no row). Never for a muted pad
-- or a host that cannot speak. A dictated send is answered aloud whatever
-- the manual latch says, unless hands-free's speaker was tapped off; a
-- typed one also during a voice conversation or in the car. It is kept on
-- each message (owner_message.speaker) and told to the agent (🔇), who
-- cannot see the screen.
local VOICE_WINDOW = 10 * 60
local TYPING_STREAK = 3

turn.env.sent = function(c: any, spoken: boolean)
	local m = memo(c)
	if spoken then
		m.last_voice, m.typed = clock.uptime(), 0
	else
		m.typed = (m.typed or 0) + 1
	end
end

local function conversation(c: any): boolean
	local st = memo(c)
	return S.in_car == true or S.car_connected == true or (st.last_voice ~= nil
		and clock.uptime() - st.last_voice < VOICE_WINDOW and (st.typed or 0) + 1 < TYPING_STREAK)
end

local function speaker_state(c: any, dictated: boolean?): boolean?
	if not (M.available() and speaks()) or output_muted() then
		return false
	end
	if type(c) ~= "table" then
		return nil
	end
	if memo(c).speaker_muted then return false end
	if hands_free_speaks(c) or conversation(c) then
		return true
	end
	if dictated then
		return true
	end
	local a = began(c)
	if a == nil then
		return nil
	end
	return a.speaker == true
end

-- The speaker beside the chat's close button: whether this pad will
-- speak, and the one control over it. Off: it speaks nothing. Lit for
-- one reply (the owner spoke the turn; it goes off when the reply has
-- been said). Turned on by a tap: it stays on and everything the agent
-- addresses to the owner is spoken, until a tap turns it off. A tap
-- while it is lit for either reason turns it off and stops the voice.
-- The manual latch belongs to the conversation and outlives the app.
function M.speaker(ready: boolean): any?
	if not (M.available() and speaks()) then
		return nil
	end
	local c = S.chat
	local st = if c then state(c) else {}
	local muted = output_muted()
	local a = if c then memo(c).attn else nil
	local on = (a ~= nil and a.speaker == true) or (c ~= nil and hands_free_speaks(c))
	local lit = c ~= nil and (reply_waiting(c, st) or conversation(c)) and not memo(c).speaker_muted
	local label = if on then "Stop speaking to me" elseif lit then "Do not speak this reply" else "Speak to me"
	if S.app_cli == "jevons" then
		label = if muted then "Jevons muted. Hold to restore sound" else label .. ". Hold to mute Jevons"
	end
	return {
		type = "button",
		id = "voice.speaker",
		on_long_press = S.app_cli == "jevons",
		-- Told apart by shape: off is the bare speaker; lit for a reply
		-- adds sound waves; turned on is the filled speaker with waves
		-- on the selected button.
		icon = if muted then "speaker_muted" elseif on then "speaker_on" elseif lit then "speaker_live" else "speaker",
		label = label,
		style = "borderless",
		tint = if on and not muted then "accent" else nil,
		icon_size = CONTROL_ICON,
		min_width = CONTROL_TARGET,
		min_height = CONTROL_TARGET,
		disabled = not ready and not muted,
	}
end

-- The backlog policy: "recent" (as installed) or "all", which says every
-- reply owed aloud in order however long it waited (car mode sets it).
function M.set_backlog(policy: string)
	S.voice_backlog = if policy == "all" then "all" else nil
	log("backlog: " .. backlog())
end

function M.backlog(): string
	return backlog()
end

-- Kept for a chat module that still asks: turn.luau marks a spoken turn.
function M.sending(): boolean
	return false
end

-- Whether the words about to go as the draft were dictated (turn.luau asks
-- as the send begins): the words of a turn the owner took over, cancelled
-- or was left with unsent are remembered (handed: the words that were
-- heard, never the draft as the owner has since made it), and the message
-- is a dictated one while most of its words are among them. A draft the
-- owner has typed over entirely is a typed message. The hand-over is
-- spent by any send of the draft.
local function dictated(c: any, text: string): boolean
	local st = state(c)
	local handed = st.handed
	st.handed = nil
	if type(handed) ~= "string" then
		return false
	end
	local known: { [string]: boolean } = {}
	for _, w in tokens(handed) do
		known[w] = true
	end
	local all, same = 0, 0
	for _, w in tokens(text) do
		all += 1
		if known[w] then
			same += 1
		end
	end
	return all > 0 and same / all >= HANDED_SHARE
end

-- Whether voice is doing something a hot swap would cut into (app.busy):
-- a turn listening or stopping (S.chat.turn, turn.luau), or a reply being
-- said.
function M.busy(): boolean
	return (S.chat ~= nil and S.chat.turn ~= nil) or V.phase ~= "idle" or V.trying == true
end

-- Whether the voice needs the thread read every second while nothing new
-- arrives: it is at work, hands-free waits to open the microphone again,
-- or a setting has still to reach the daemon (after_read).
function M.in_motion(c: any): boolean
	return M.busy() or state(c).sticky == true or next(V.dirty) ~= nil
end

-- Whether the microphone is open, so the chat holds the rest of its
-- sheet still while the owner is talking.
function M.listening(): boolean
	return V.phase == "listening"
end

-- Kept for a chat module that still asks: no message is marked.
function M.spoken(_m: any): boolean
	return false
end

local show_live: (c: any) -> ()

-- The voice's moment (chat.luau): whenever the replica changes, and on the
-- chat's one-second beat while in_motion says the voice is at work.
function M.after_read(c: any)
	-- What earlier bundles saved of dictation goes, once per run.
	doubts.forget_saved()
	refresh_hosted()
	for name in V.dirty do
		push_setting(name) -- a write that did not get through goes again
	end
	if S.background_audio and S.mac_unreachable and not S.audio_interrupted then
		-- A broken link should not sound like a ready microphone or
		-- generate a fresh failure on each attempt. A turn with words
		-- settles by the ordinary rules; anything else waits, paused, and
		-- a suspended turn hears again on the first beat with the link
		-- back (turn.luau, unreachable). The notice says paused meanwhile.
		turn.dispatch({ type = "unreachable" })
		cue_off(true)
		show_live(c)
		return
	end
	consider(c)
	-- Hands-free: the microphone is open whenever it is the owner's
	-- turn. It is shut only while their turn is awaiting its answer and
	-- while the device speaks; anything else that left it shut (a
	-- failure, a bundle swap) is put right here.
	local st = state(c)
	if st.sticky and S.mic_elsewhere and c.turn then
		turn.dispatch({ type = "mic_elsewhere" })
	end
	if st.sticky and c.turn and c.turn.phase == "suspended" then
		-- A hot swap may run before the host's interruption is read back.
		if S.background_audio and not S.audio_interrupted then
			local ok, audio = pcall(host.background_audio)
			if ok and type(audio) == "table" and audio.interrupted then S.audio_interrupted = true end
		end
		turn.dispatch({ type = "resume_turn" })
	end
	if st.sticky and st.mic_wait and V.phase == "idle" then
		-- However busy the agent is, the turn is the owner's again after
		-- ANSWER_WAIT from the send. (While a voice speaks the microphone
		-- is shut for its own reasons, and this waits for it.)
		st.mic_wait_at = st.mic_wait_at or clock.uptime()
		local waited = clock.uptime() - st.mic_wait_at
		if waited >= ANSWER_WAIT then
			log("no answer to the spoken turn in " .. tostring(ANSWER_WAIT) .. " s: the microphone reopens", { running = c.running == true, waited = math.floor(waited) })
			st.mic_wait, st.mic_wait_at, st.unanswered = nil, nil, nil
		end
	elseif not st.mic_wait then
		st.mic_wait_at = nil
	end
	if st.sticky and V.phase == "idle" and not st.mic_wait and M.available()
		and clock.uptime() - (V.quiet_at or 0) >= AFTER_SPEECH then
		turn.dispatch({ type = "open", epoch = turn.epoch() })
	end
	show_live(c)
end

-- A captured key, as the host had it. The talk key is asked of the host
-- only while the chat is the sheet in front and its microphone can be
-- used; what the key then does is turn.luau's.
function M.on_hardware_key(ev: any)
	turn.dispatch({ type = "key", ev = ev })
end

local NEEDS_UPDATE = "Dictation needs the app update"

-- The microphone beside the draft, or nil where the host cannot listen.
function M.button(ready: boolean): any?
	if not M.available() then
		-- A host that can listen but cannot promise to keep the audio on
		-- the device: the microphone is there, and cannot be used.
		if S.can("speech") then
			return { type = "button", id = "voice.unavailable", icon = "mic", label = NEEDS_UPDATE, style = "borderless", tint = "secondary", icon_size = CONTROL_ICON, min_width = CONTROL_TARGET, min_height = CONTROL_TARGET }
		end
		return nil
	end
	local listening = V.phase == "listening"
	local sticky = S.chat ~= nil and state(S.chat).sticky == true
	-- Hands-free's ring says what is so, not what was asked for. Listening:
	-- the host has the microphone open (the moment the listening tone
	-- sounds, turn.luau's "listening"), where the host says when that is.
	-- Paused: nothing listens and nothing will until the owner acts.
	local t: any = S.chat and S.chat.turn
	local open = listening and not (S.can("speech_started") and t and t.how == "free" and not t.started)
	local paused = sticky and not listening and V.phase ~= "speaking" and state(S.chat).paused ~= nil
	local off = voice_off()
	if off and not listening and not sticky then
		-- Voice is off: the microphone says so, and cannot be used; the
		-- line above the draft says why and when it is back (M.status).
		local mic = {
			type = "button",
			id = "voice.off",
			icon = "mic",
			label = off,
			style = "borderless",
			icon_size = CONTROL_ICON,
			min_width = CONTROL_TARGET,
			min_height = CONTROL_TARGET,
			disabled = true,
		}
		return mic
	end
	local mic = {
		type = "button",
		id = "voice.talk",
		-- Told apart by shape: listening fills the microphone; hands-free
		-- rings it. In hands-free: listening (the filled microphone in the
		-- ring); busy (three dots in the ring: the microphone is opening,
		-- the turn is with the agent, or the reply is being spoken, and
		-- the microphone comes back by itself); and paused (dim, struck
		-- through: it does not come back until the owner taps it or clears
		-- what it waits for. 2026-12-22: paused showed the dots, which
		-- never went away).
		icon = if sticky then (if open then "mic_sticky_on" elseif paused then "mic_sticky_paused" else "mic_sticky_busy") elseif listening then "mic_on" else "mic",
		label = if listening then "Send what I said" elseif V.phase == "speaking" then "Stop speaking and listen" else "Talk; hold for hands-free",
		style = "borderless",
		tint = if listening then "accent" else nil,
		icon_size = CONTROL_ICON,
		min_width = CONTROL_TARGET,
		min_height = CONTROL_TARGET,
		on_long_press = true,
		disabled = not ready,
	}
	return mic
end

local function choice(id: string, title: string, on: boolean): any
	-- Catalyst drops the accent from a window that is not key.
	if on and S.platform == "mac" and S.app_cli == "jevons" then
		title = "✓ " .. title
	end
	local button = decide.option(id, title, on, S.platform)
	button.font = "caption"
	return button
end

-- Asks the daemon whether it has a hosted voice. A daemon from before
-- it answers 404, which reads as none.
local function fetch_hosted()
	V.asked_hosted = clock.uptime()
	request("GET", "/v1/speech/status", nil, function(ok, res, status)
		local was = V.hosted and V.hosted.available == true
		if not (ok and type(res) == "table") then
			-- No answer (a timeout, the service restarting, a refusal of
			-- the ask itself) is not the service saying it has no hosted
			-- voice: what it said last stands, and the next ask
			-- (HOSTED_REFRESH) tries again. Before 2026-12-18 one
			-- unanswered ask put every reply on the device's voice.
			if not V.hosted_unanswered then
				V.hosted_unanswered = true
				log("hosted voice status not answered: the last answer stands",
					{ status = status, reason = tostring(res), last = if V.hosted == nil then "none" elseif was then "available" else "unavailable" })
			end
			return
		end
		if V.hosted_unanswered then
			V.hosted_unanswered = nil
			log("hosted voice status answered again", { status = status })
		end
		V.hosted = res
		local is = V.hosted ~= nil and V.hosted.available == true
		if is ~= was or V.hosted_logged == nil then
			V.hosted_logged = true
			log(if is then "hosted voice available: " .. tostring(V.hosted.name) else "hosted voice not available",
				{ reason = if V.hosted then V.hosted.reason else tostring(res), status = status, source = chosen_source() })
		end
	end)
end

-- The hosted service's voices, for the owner to choose among while it
-- is in use (the daemon lists none while it is off).
local function fetch_hosted_voices()
	request("GET", "/v1/speech/voices", nil, function(ok, res, _status)
		V.hosted_voices = if ok and type(res) == "table" and type(res.voices) == "table" then res.voices else nil
	end)
end

-- Plays the daemon's sample in a hosted voice. It goes through the same
-- rule as any sound: the microphone closes first, what was sounding
-- stops, and a sample superseded while it is fetched never plays. A
-- refusal (asked too fast, allowance used, busy) is silence.
local function sample_hosted(voice: string)
	if output_muted() or not foreground() then
		return
	end
	close_mic("a voice was about to speak")
	hush()
	local mine = V.said
	-- A voice being tried sounds without the sheet changing (see say).
	V.trying = true
	V.clip = true
	local function ended()
		if V.said == mine then
			V.trying = false
			reopen()
		end
	end
	soundturn.speak(function()
		if V.said ~= mine then return end
		local asked = clock.uptime()
		local function relayed()
			request("POST", "/v1/speech/sample", { voice = voice }, function(ok, res, status)
				log("hosted voice sample answered " .. tostring(status), { ms = math.floor((clock.uptime() - asked) * 1000) })
				if V.said ~= mine then
					return
				end
				if not (ok and type(res) == "table" and type(res.data) == "string" and res.data ~= "") then
					log("hosted voice sample not played (" .. tostring(status) .. ")", { reason = tostring(res) })
					ended()
					return
				end
				host.play_audio({ data = res.data, mime = "audio/mpeg", filename = "reply.mp3" }, function(_played: any)
					ended()
				end)
			end)
		end
		if not direct_ok() then
			relayed()
			return
		end
		host.play_audio({ speech = { sample = true, voice = voice } }, function(played: any)
			if V.said ~= mine then
				return
			end
			local err = if type(played) == "table" and type(played.error) == "string" then played.error else nil
			if err and string.sub(err, 1, 7) == "direct:" then
				direct_failed("speech", trim(string.sub(err, 8)))
				relayed()
				return
			end
			ended()
		end)
	end)
end

-- Asks again now and then while the chat is open: the owner may turn
-- the hosted voice on or off on the Mac at any time.
function refresh_hosted()
	if V.asked_hosted and clock.uptime() - V.asked_hosted >= HOSTED_REFRESH then
		fetch_hosted()
	end
	local retry = if S.chat and state(S.chat).sticky and voice_off() and not S.mac_unreachable and not (V.rec and V.rec.back_at) then FREE_RETRY + 1 else HOSTED_REFRESH
	if V.asked_rec and clock.uptime() - V.asked_rec >= retry then
		fetch_recognition()
	end
end

-- Asks the host for its voices and the daemon for its hosted one, once,
-- when the chat first shows.
local function fetch_voices()
	if V.asked then
		return
	end
	V.asked = true
	fetch_hosted()
	fetch_recognition()
	if not S.can("voices") then
		return
	end
	V.voices = { voices = {} }
	host.voices(function(res: any)
		if type(res) == "table" and type(res.voices) == "table" then
			-- The device's own language first (the owner's: English as
			-- spoken in Australia), then the rest, each in the host's
			-- order (best tier first).
			local own, second, others = {}, {}, {}
			for _, v in res.voices do
				table.insert(if v.language == res.language then own elseif v.language == SECOND_LANGUAGE then second else others, v)
			end
			table.move(second, 1, #second, #own + 1, own)
			table.move(others, 1, #others, #own + 1, own)
			res.voices = own
			V.voices = res
			local names = {}
			for _, v in res.voices do
				table.insert(names, tostring(v.name) .. " " .. tostring(v.language) .. " " .. tostring(v.quality) .. (if v.usual then " (usual)" else "") .. " [" .. tostring(v.id) .. "]")
			end
			log("voices installed: " .. tostring(#res.voices), { language = res.language, voices = table.concat(names, "; ") })
		end
	end)
end

-- A voice's name for the picker. The iPad's are names ("Karen");
-- Android's are the engine's codes, which read better taken apart:
-- "en-au-x-aud-local" is voice D of its language, "en-AU-language" the
-- engine's usual one.
local function voice_title(v: any): string
	local name = tostring(v.name)
	-- The iPad's Siri voices, as an app is given them.
	if string.find(tostring(v.id), "siri_", 1, true) then
		return name .. " (Siri)"
	end
	if string.match(name, "^%a%a%-%a%a%-language$") then
		return "Google · usual"
	end
	local region, code = string.match(name, "^%a%a%-(%a%a)%-x%-(%w+)%-local$")
	if not code then
		return name
	end
	-- "aud": the region's two letters and the voice's own.
	local letter = string.match(code, "^" .. region .. "(%a)$")
	return "Google · " .. string.upper(letter or code)
end

-- One voice in a list: a mark (which one is kept), its name (a tap
-- keeps it) and a control to hear it. The mark is a text of its own so
-- that keeping another voice changes two texts and nothing else: the
-- hosts then move the mark in place, and the list stays where the owner
-- had scrolled it. (A row's shape never depends on which is kept.)
local KEPT_MARK = "✓"
local MARK_WIDTH = 18
local function voice_row(prefix: string, pick: string, test: string, i: number, title: string, kept: boolean): any
	return {
		type = "hstack", id = prefix .. "." .. tostring(i), spacing = decide.GAP, max_width = "infinity",
		children = {
			{ type = "text", id = prefix .. "Mark." .. tostring(i), text = if kept then KEPT_MARK else "", color = "accent", width = MARK_WIDTH, align = "center" },
			{ type = "button", id = pick .. tostring(i), title = title, max_width = "infinity", min_height = decide.MIN_HEIGHT, style = "bordered", font = "caption" },
			{ type = "button", id = test .. tostring(i), title = "▶", min_height = decide.MIN_HEIGHT, min_width = decide.MIN_HEIGHT, label = "Hear this voice", style = "bordered", font = "caption" },
		},
	}
end

-- The voice in use, in words, for the top of the settings.
local function current_voice(): string
	if hosted_on() then
		return tostring(V.hosted.name or "Hosted voice")
	end
	if chosen_source() == "hosted" then return "Hosted voice unavailable" end
	local chosen = facts.setting("device_voice", VOICE_PREF)
	if type(chosen) == "string" and chosen ~= "" and V.voices then
		for _, v in V.voices.voices do
			if v.id == chosen then
				return voice_title(v) .. " · " .. tostring(v.language)
			end
		end
	end
	return "System default"
end

local function pause_title(p: number): string
	return if p == 0 then "Only when I tap" else tostring(p) .. " s"
end

local function caption(rows: { any }, id: string, text: string)
	local heading = string.sub(id, -5) == "Title"
	table.insert(rows, {
		type = "text", id = id, text = text, font = if heading then "headline" else "caption",
		color = if heading then nil else "secondary", max_width = "infinity", align = "leading",
	})
end

local function settings(): { any }
	fetch_voices()
	local rows: { any } = {}
	-- Where the owner's voice is turned into words. On this device
	-- unless they choose the platform's network recogniser, or the
	-- daemon's hosted one; the line under the choice says where their
	-- words go. The hosted choice is offered only while the daemon says it
	-- can be used: once it has said it cannot (or before it has answered),
	-- it is not shown, and an owner who chose it is told why it is not in
	-- use.
	local offers_hosted = S.can("speech_hosted") and V.rec ~= nil and V.rec.available == true
	-- An owner who chose it and would rather have voice off without it
	-- still sees it chosen while it is down: it is still what will listen.
	local keeps_hosted = S.can("speech_hosted") and recognition_choice() == "hosted" and not device_ok()
	if keeps_hosted then
		offers_hosted = true
	end
	if S.can("speech_network") or offers_hosted then
		local picked = recognition_choice()
		local options: { any } = { choice("voice.recognise.device", "On this device", picked == "device" or (picked == "network" and not S.can("speech_network")) or (picked == "hosted" and not offers_hosted)) }
		if S.can("speech_network") then
			table.insert(options, choice("voice.recognise.network", "With " .. network_name(), picked == "network"))
		end
		if offers_hosted then
			table.insert(options, choice("voice.recognise.hosted", "With " .. rec_name(), picked == "hosted"))
		end
		caption(rows, "voiceRecogniseTitle", "Recognise speech")
		table.insert(rows, decide.row(options, { id = "voiceRecogniseRow" }))
		caption(rows, "voiceEngine", if picked == "hosted" and offers_hosted
			then "What you say is sent to " .. rec_name() .. " to be transcribed."
			elseif picked == "network" and S.can("speech_network")
			then "What you say is sent to " .. network_name() .. " to be transcribed."
			else "What you say stays on this device.")
	else
		caption(rows, "voiceEngine", "Recognition: on this device only.")
	end
	if recognition_choice() == "hosted" and S.can("speech_hosted") then
		if V.rec and V.rec.available ~= true and device_ok() then
			caption(rows, "voiceEngineDown", rec_name() .. " is not available now (" .. tostring(V.rec.reason) .. "): this device's recogniser is used.")
		elseif voice_off() then
			caption(rows, "voiceEngineDown", voice_off() :: string)
		end
		-- What happens while the hosted recogniser cannot be used.
		caption(rows, "voiceFallbackTitle", "When " .. rec_name() .. " is unavailable")
		table.insert(rows, decide.row({
			choice("voice.fallback.off", "Turn voice off", not fallback_to_device()),
			choice("voice.fallback.device", "Use this device", fallback_to_device())
		}, { id = "voiceFallbackRow" }))
	end
	caption(rows, "voiceQuietTitle", "Hands-free stops listening after silence")
	local limits: { any } = {}
	for _, l in HANDS_FREE_LIMITS do
		table.insert(limits, choice("voice.quiet_limit." .. tostring(l), if l == 0 then "Never" else tostring(l // 60) .. " min", hands_free_limit() == l))
	end
	table.insert(rows, decide.row(limits, { id = "voiceQuietRow" }))
	if V.battery_limited then
		caption(rows, "voiceBattery", "For long conversations with the phone locked, set battery use to Unrestricted.")
		table.insert(rows, { type = "button", id = "voice.battery", label = "Open app settings" })
	end
	caption(rows, "voicePauseTitle", "Send after a pause of")
	local pauses: { any } = {}
	for _, p in PAUSES do
		table.insert(pauses, choice("voice.pause." .. tostring(p), pause_title(p), pause() == p))
	end
	table.insert(rows, decide.row(pauses, { id = "voicePauseRow" }))
	caption(rows, "voiceCueTitle", "Cue when listening starts and when it sends")
	table.insert(rows, decide.row({ choice("voice.cue.on", "On", cue_on()), choice("voice.cue.off", "Off", not cue_on()) }, { id = "voiceCueRow" }))
	if S.can("speech_continuous") then
		local media = facts.setting("mute_media", MUTE_MEDIA_PREF) == true
		caption(rows, "voiceTonesTitle", "While listening, mute")
		table.insert(rows, decide.row({ choice("voice.tones.alerts", "Alert sounds", not media), choice("voice.tones.media", "Alerts and media", media) }, { id = "voiceTonesRow" }))
	end
	if speaks() then
		caption(rows, "voiceCurrentTitle", "Reply voice")
		if S.app_cli == "jevons" then
			-- The same device-wide choice as holding the chat's speaker.
			table.insert(rows, { type = "toggle", id = "voice.speaker.long_press", title = "Mute Jevons", value = output_muted() })
		end
		-- One row, which opens the list on a page of its own: the list
		-- is long, and the settings stay short without it.
		local chooser = decide.option("voice.voices", current_voice() .. "  ›", false, S.platform)
		chooser.label = "Choose the voice"
		table.insert(rows, chooser)
		-- Where the voice comes from. The hosted one is offered only
		-- while the daemon can use it; otherwise the reason is given.
		local hosted = V.hosted
		if hosted then
			local on = hosted_on() or chosen_source() == "hosted"
			caption(rows, "voiceSourceTitle", "Voice from")
			local sources: { any } = { choice("voice.source.device", "This device", not on) }
			if hosted.available == true or on then
				-- A fixed title: the voice's name is in the line at the
				-- top, and changes there in place when another is kept.
				table.insert(sources, choice("voice.source.hosted", "Hosted voice", on))
			end
			table.insert(rows, decide.row(sources, { id = "voiceSourceRow" }))
			if hosted.available ~= true and type(hosted.reason) == "string" then
				caption(rows, "voiceSourceNote", "Hosted voice: " .. hosted.reason .. ".")
			end
		end
	end
	return rows
end

-- The voices, on a page of their own (opened from the settings' voice
-- row): the hosted service's while it is in use, else this device's.
local function voices_page(): { any }
	local rows: { any } = {}
	caption(rows, "voiceCurrent", current_voice())
	if speaks() then
		-- While the hosted voice is in use: its voices, to hear and to
		-- keep. The choice is the owner's one setting for every pad.
		local theirs = if hosted_on() and type(V.hosted_voices) == "table" then V.hosted_voices else {}
		if #theirs > 0 then
			caption(rows, "voiceHostedTitle", if V.hosted.voice_scope == "all pads" then "Voice, for all pads" else "Voice")
			local male, female = false, false
			for _, v in theirs do
				male = male or v.gender == "male"
				female = female or v.gender == "female"
			end
			if male and female then
				table.insert(rows, decide.row({
					choice("voice.gender.all", "All", V.gender == nil),
					choice("voice.gender.male", "Male", V.gender == "male"),
					choice("voice.gender.female", "Female", V.gender == "female")
				}, { id = "voiceGenderRow" }))
			end
			local voices: { any } = {}
			local accent: string? = nil
			for i, v in theirs do
				if V.gender == nil or v.gender == V.gender then
					if v.accent ~= accent then
						accent = v.accent
						table.insert(voices, { type = "text", id = "voiceHostedAccent." .. tostring(i), text = tostring(accent or ""), font = "caption", color = "secondary", max_width = "infinity", align = "leading" })
					end
					table.insert(voices, voice_row("voiceHosted", "voice.hpick.", "voice.htest.", i,
						tostring(v.name or v.id) .. (if V.gender == nil and v.gender then " · " .. tostring(v.gender) else ""), v.id == V.hosted.voice))
				end
			end
			for _, row in voices do table.insert(rows, row) end
		end
		local list = if #theirs > 0 then {} else (V.voices and V.voices.voices or {})
		if #list > 0 then
			caption(rows, "voiceVoiceTitle", "Voice")
			local chosen = facts.setting("device_voice", VOICE_PREF)
			local picked = type(chosen) == "string" and chosen ~= ""
			-- First, the device's own choice for its language: it follows
			-- what is installed and set in the system's settings.
			local voices: { any } = { voice_row("voiceVoice", "voice.pick.", "voice.test.", 0, "System default", not picked) }
			for i, v in list do
				table.insert(voices, voice_row("voiceVoice", "voice.pick.", "voice.test.", i,
					voice_title(v) .. " · " .. tostring(v.language) .. " · " .. tostring(v.quality), picked and v.id == chosen))
			end
			for _, row in voices do table.insert(rows, row) end
		end
	end
	return rows
end

-- How much of the pause is left, as dots that empty.
local DOTS = 5
local function countdown(left: number): string
	local share = math.clamp(left / pause(), 0, 1)
	local full = math.ceil(share * DOTS)
	return string.rep("●", full) .. string.rep("○", DOTS - full)
end

-- The words in the draft the recogniser was unsure of: those of the turn
-- being dictated (what its finished listens doubted and the one going on
-- now), or of dictation left unsent in the draft.
local function draft_doubts(c: any): { string }
	local draft = tostring(c.draft or "")
	if draft == "" then
		return {}
	end
	local all: { any } = {}
	local t: any = c.turn
	local st = state(c)
	local source: any = if type(t) == "table" then t else st.dictation
	if type(source) == "table" then
		for _, w in (source.doubts or {}) do
			table.insert(all, w)
		end
		if type(source.live_doubts) == "table" then
			for _, w in source.live_doubts do
				table.insert(all, w)
			end
		end
	end
	return doubts.doubted(draft, all)
end

-- Opening Voice refreshes the providers even when the chat is already open.
function M.refresh_settings()
	if S.can("background_audio") and host.facts then
		local power = host.facts("power")
		V.battery_limited = power and power.battery_optimisation_exempt == false
	end
	fetch_hosted()
	fetch_recognition()
	fetch_hosted_voices()
end

function M.settings_view(picking: boolean): any
	local rows = if picking then voices_page() else settings()
	if picking and #rows == 1 then
		table.insert(rows, { type = "text", text = "No other voices available." })
	end
	return {
		type = "scroll", id = if picking then "voiceVoices" else "voiceSettings",
		max_width = "infinity", max_height = "infinity", padding = decide.GAP,
		spacing = 12, children = rows,
	}
end

-- The state line above the draft.
function M.status(c: any): any?
	if not M.available() then
		return nil
	end
	began(c)
	fetch_voices() -- once; also puts the installed voices in the log
	if not V.watching and host.watch then
		-- Asked once: to be told when an update is about to be installed.
		V.watching = true
		host.watch("broadcast", UPDATE_IMMINENT, true)
	end
	prepare_direct()
	local st = state(c)
	local text = ""
	local color = "secondary"
	local listening_line = false
	-- The status line shows listening, speaking, and failures that
	-- prevented a turn. Never whether a reply was spoken, nor which voice
	-- or route said it (speech_status_test.mjs holds this).
	if V.phase == "listening" then
		local t: any = c.turn or {}
		-- (Words said into a draft are not sent by the turn: it only ends.)
		text = if t.recovered then "Some words may be missing. Check the draft. Listening again."
			elseif t.phase == "stopping" then (if t.fresh == false then "🎙 Finishing…" else "🎙 Sending…")
			elseif t.left then "🎙 " .. countdown(t.left) .. "  tap to cancel"
			elseif S.can("speech_started") and not t.started then "🎙 Starting…"
			else "🎙 Listening" .. (if st.fallback then " · " .. st.fallback else (if hosted_unavailable() then " · " .. (hosted_unavailable() :: string) else ""))
		-- (Said plainly where it can be seen: listening is what the owner must
		-- be sure of before speaking.)
		if text == "🎙 Starting…" or string.sub(text, 1, #"🎙 Listening") == "🎙 Listening" then
			color = "accent"
			listening_line = true
		end
	elseif V.phase == "speaking" then
		local more = st.queued or 0
		text = "🔊 Speaking" .. (if more > 0 then " · " .. tostring(more) .. " more" else "") .. " · tap to stop"
	elseif st.sticky and st.paused then
		text = "Hands-free paused: " .. (voice_off() or st.paused) .. (if st.note then ". " .. st.note else "")
	elseif st.ended then
		text = st.ended .. (if st.note then ". " .. st.note else "")
	elseif st.note then
		text = st.note
		color = "red"
	elseif voice_off() then
		text = voice_off() :: string
	else
		-- Words left in the draft that the recogniser was unsure of.
		local doubted = draft_doubts(c)
		if #doubted > 0 then
			text = "Not sure of: " .. table.concat(doubted, ", ")
		end
	end
	local rows: { any } = {}
	if text ~= "" then
		table.insert(rows, {
			type = "button",
			id = "voice.quiet",
			style = "plain",
			max_width = "infinity",
			content = {
				type = "text", id = "voiceStatus", text = text, font = if listening_line then { size = 16, weight = "semibold" } else "caption", color = color,
				max_width = "infinity", align = "leading", padding = { 6, 4 },
			},
		})
	end
	if #rows == 0 then
		return nil
	end
	return { type = "vstack", id = "voicePanel", spacing = 6, padding = { 4, 16 }, max_width = "infinity",
		children = rows }
end

local PAUSE_ACTION = "voice.pause."
local LIMIT_ACTION = "voice.quiet_limit."
local HPICK_ACTION = "voice.hpick."
local HTEST_ACTION = "voice.htest."
local PICK_ACTION = "voice.pick."
local TEST_ACTION = "voice.test."

-- The voice a settings row stands for, from the number its id ends in.
local function voice_at(id: string, action: string): any?
	local i = tonumber(string.sub(id, #action + 1))
	local list = V.voices and V.voices.voices
	return if i and list then list[i] else nil
end

-- The owner asked for the turn by voice (ears.luau): as a tap on the idle
-- microphone, with whatever was said in the same breath as the turn's
-- first words. True when a turn took it. Nothing is asked of a
-- microphone that is already open, and a voice that is speaking stops.
function M.talk(said: string?): boolean
	if not M.available() or voice_off() or not foreground() or S.chat == nil then
		return false
	end
	if V.phase == "listening" then
		return false
	end
	if not device_ok() and V.rec == nil then
		fetch_recognition()
		return false
	end
	turn.dispatch({ type = "talk", said = said, voiced = true })
	return S.chat ~= nil and S.chat.turn ~= nil
end

-- A widget fired; true when it was one of this module's.
function M.action(id: string): boolean
	-- A widget event can arrive after its window resigned active.
	if not foreground() and string.sub(id, 1, 6) == "voice." then
		return true
	end
	local c = S.chat
	local function clear_note()
		if c then
			state(c).note = nil
		end
	end
	if (id == "voice.talk" or id == "voice.talk.long_press") and not M.available() then
		-- No host that cannot keep the audio on the device ever listens,
		-- whatever sends the action.
		return true
	elseif id == "voice.battery" and V.battery_limited then
		system.open_settings("app")
	elseif id == "voice.unavailable" then
		S.show_toast(NEEDS_UPDATE)
	elseif id == "voice.off" then
		-- Nothing: voice is off until hosted recognition can be used. It is
		-- asked again now, in case it already can.
		fetch_recognition()
	elseif id == "voice.talk" and c and c.turn then
		-- Finishing an open stream needs no new grant or status check.
		turn.dispatch({ type = "talk" })
	elseif id == "voice.talk.long_press" and c and state(c).sticky then
		turn.dispatch({ type = "hands_free" })
		local a = began(c)
		if a then save_turns(c, a, a.await_after, a.await_cancelled, nil) end
	elseif (id == "voice.talk" or id == "voice.talk.long_press") and voice_off() then
		-- Voice went off after the microphone was drawn: nothing listens.
		fetch_recognition()
	elseif (id == "voice.talk" or id == "voice.talk.long_press") and not device_ok() and V.rec == nil then
		-- The daemon has not yet said whether hosted recognition can be
		-- used, and the device may not stand in: the tap waits for it.
		V.talk_pending = clock.uptime()
		S.show_toast("Checking speech recognition…")
		fetch_recognition()
	elseif id == "voice.talk" then
		-- Listening: the final words follow from the host and are sent.
		-- Otherwise: the owner's turn begins (and any voice stops).
		turn.dispatch({ type = "talk" })
	elseif id == "chat.draft.blur" then
		turn.dispatch({ type = "draft_blur", idle = V.phase == "idle" })
	elseif id == "chat.draft.tap" then
		-- A tap on the message box while it is being dictated into, or its
		-- words wait to be sent: the owner wants to edit them first.
		turn.dispatch({ type = "draft_tap" })
	elseif id == "voice.talk.long_press" then
		turn.dispatch({ type = "hands_free", idle = V.phase == "idle" })
		local a = if c then began(c) else nil
		if c and a then
			local after = if hands_free_speaks(c) then a.hands_free_after or c.next else nil
			save_turns(c, a, a.await_after, a.await_cancelled, after)
		end
	elseif id == "voice.quiet" then
		if c and state(c).note == turn.MIC_DENIED and has_system and type(system.open_settings) == "function" and system.open_settings("app") then
			-- The status line said the microphone is off, and was tapped: the
			-- app's own settings, where it is turned on.
			clear_note()
			return true
		end
		if V.phase == "listening" then
			turn.dispatch({ type = "cancel", reason = "cancelled on the status line" })
		elseif V.phase == "speaking" and c and state(c).sticky then
			-- Interrupting in hands-free: the owner has the turn.
			turn.dispatch({ type = "interrupt" })
		else
			quiet()
		end
		clear_note()
	elseif id == "voice.speaker.long_press" and S.app_cli == "jevons" then
		if c then
			local st = state(c)
			local was = output_muted()
			discard_output(c)
			if was then
				restore_sound(c, "hold")
			else
				set_output_mute(true)
				log("muted (hold)")
				hush()
				if st.sticky then
					reopen()
				end
			end
		end
	elseif id == "voice.speaker" then
		if c and output_muted() then
			-- A tap on the crossed-out speaker gives the sound back, as a
			-- hold does (2026-12-18: the owner tapped it to re-enable the
			-- voice while driving, and the tap did nothing at all).
			restore_sound(c, "tap")
		elseif c then
			local st = state(c)
			local a = began(c)
			local off = a ~= nil and (a.speaker or hands_free_speaks(c) or (not memo(c).speaker_muted and (conversation(c) or reply_waiting(c, st))))
			if not a or not set_latch(c, not off) then
				S.show_toast("Could not save the speaker choice. Try again.")
			elseif off then
				-- Lit for either reason: off, and quiet at once. A reply
				-- still on its way to a spoken turn is not spoken either.
				-- In hands-free the microphone stays as it is, and the
				-- speaker stays off until it is tapped again.
				memo(c).speaker_muted = true
				log("speaker off")
				hush()
				release(c, "the speaker was turned off")
				reopen() -- hands-free: it is the owner's turn again
			else
				-- By hand: it stays on, through hands-free ending too.
				memo(c).speaker_muted = nil
				log("speaker on")
			end
		end
	elseif id == "voice.source.device" then
		set_choice(SOURCE_PREF, "device")
		changed_here("source")
		log("voice from this device")
		say(VOICE_SAMPLE, "trying the device's voice")
	elseif id == "voice.source.hosted" then
		if V.hosted and V.hosted.available == true then
			set_choice(SOURCE_PREF, "hosted")
			changed_here("source")
			log("voice from the hosted service")
		end
	elseif string.sub(id, 1, #HPICK_ACTION) == HPICK_ACTION or string.sub(id, 1, #HTEST_ACTION) == HTEST_ACTION then
		local picking = string.sub(id, 1, #HPICK_ACTION) == HPICK_ACTION
		local list = V.hosted_voices
		local v = type(list) == "table" and list[tonumber(string.sub(id, #(if picking then HPICK_ACTION else HTEST_ACTION) + 1)) or 0]
		if v and type(v.id) == "string" and hosted_on() then
			if picking then
				-- The daemon holds the choice; its answer is the new status.
				log("hosted voice chosen", { voice = v.id })
				request("POST", "/v1/speech/voice", { voice = v.id }, function(ok, res, _status)
					if ok and type(res) == "table" then
						V.hosted = res
					end
				end)
			else
				sample_hosted(v.id)
			end
		end
	elseif id == "voice.recognise.device" or id == "voice.recognise.network" or id == "voice.recognise.hosted" then
		local want = string.sub(id, #"voice.recognise." + 1)
		if want == "device" or (want == "network" and S.can("speech_network")) or (want == "hosted" and S.can("speech_hosted")) then
			set_choice(RECOGNITION_PREF, want)
			V.rec_down = nil
			source_changed()
			changed_here("recognition")
			log("recognise speech: " .. (if want == "hosted" then "with " .. rec_name() elseif want == "network" then "with " .. network_name() else "on this device"))
		end
	elseif id == "voice.voices" then
		fetch_hosted_voices()
	elseif id == "voice.gender.all" or id == "voice.gender.male" or id == "voice.gender.female" then
		V.gender = if id == "voice.gender.all" then nil else string.sub(id, #"voice.gender." + 1)
	elseif string.sub(id, 1, #LIMIT_ACTION) == LIMIT_ACTION then
		local l = tonumber(string.sub(id, #LIMIT_ACTION + 1))
		if l and table.find(HANDS_FREE_LIMITS, l) then
			set_choice(HANDS_FREE_LIMIT_PREF, l)
			changed_here("quiet_limit")
		end
	elseif id == "voice.tones.alerts" or id == "voice.tones.media" then
		facts.set_setting("mute_media", id == "voice.tones.media")
	elseif id == "voice.fallback.off" or id == "voice.fallback.device" then
		set_choice(FALLBACK_PREF, if id == "voice.fallback.device" then "device" else "off")
		changed_here("fallback")
	elseif id == "voice.unavailable" then
		-- Nothing: the host cannot keep the audio on the device.
	elseif id == "voice.cue.on" or id == "voice.cue.off" then
		set_choice(CUE_PREF, id == "voice.cue.on")
		changed_here("cue")
		cue(true)
	elseif string.sub(id, 1, #PICK_ACTION) == PICK_ACTION or string.sub(id, 1, #TEST_ACTION) == TEST_ACTION then
		local picking = string.sub(id, 1, #PICK_ACTION) == PICK_ACTION
		local v = voice_at(id, if picking then PICK_ACTION else TEST_ACTION)
		if id == "voice.pick.0" or id == "voice.test.0" then
			-- The system's default: no voice is named to the host.
			if picking then
				facts.set_setting("device_voice", "")
				log("voice chosen: system default")
			end
			say(VOICE_SAMPLE, "trying the system default voice", "")
		elseif v and type(v.id) == "string" then
			if picking then
				facts.set_setting("device_voice", v.id)
				log("voice chosen: " .. tostring(v.name), { language = v.language, quality = v.quality })
			end
			say(VOICE_SAMPLE, "trying a voice", v.id)
		end
	elseif string.sub(id, 1, #PAUSE_ACTION) == PAUSE_ACTION then
		local p = tonumber(string.sub(id, #PAUSE_ACTION + 1))
		if p and table.find(PAUSES, p) then
			set_choice(PAUSE_PREF, p)
			changed_here("pause")
			log("pause " .. pause_title(p))
		end
	else
		return false
	end
	return true
end

-- The chat closed, or a new bundle took over the chat it carried across
-- (chat.luau tells turn.luau which, and it settles the microphone and the
-- turn): the voice and any clip stop. A reply still awaited stays awaited
-- on the chat, so a new bundle speaks it, and one cut off stays owed: the
-- system did it, not the owner.
function M.reset()
	V.talk_pending = nil
	local c = S.chat
	local spoke = c ~= nil and type(c.voice) == "table" and V.phase == "idle" and c.voice.phase == "speaking"
	hush(true)
	if V.phase ~= "listening" then
		V.phase = "idle"
	end
	if c and spoke then
		-- A new bundle: the old one was speaking, and its voice has stopped.
		c.voice.phase = "idle"
		reopen()
	end
end

-- Stop pending as well as audible work. Native hosts fence their audio
-- before this callback. Supersede asynchronous replies before any host call.
function M.interrupt(): boolean
	local c = S.chat
	-- (The grant is let go or taken up again below, once the turn has
	-- settled: never left held by the host while the voice forgets it.)
	local held = S.background_audio
	S.background_audio, S.audio_interrupted = nil, nil
	local active = M.busy() or V.talk_pending ~= nil or (c ~= nil and state(c).sticky == true)
	V.talk_pending, V.trying, V.clip = nil, false, false
	V.said += 1
	-- A reply cut off by a failing module stays owed: it is said again,
	-- never dropped by the failure.
	V.current = nil
	set_phase("idle")
	turn.interrupt()
	dictation_ended("interrupted", "a module failed")
	if S.can("speech") or S.can("speech_hosted") then
		pcall(host.stop_listening)
	end
	if speaks() then
		pcall(host.stop_speaking)
	end
	if S.can("audio_play") then
		soundturn.hush()
	end
	if held then
		if foreground() and c ~= nil and state(c).sticky then
			-- In front, hands-free waits out its back-off as after any
			-- failure, under the grant the host still holds: the voice
			-- knows it again, so the notice follows and a later lock
			-- still listens.
			local ok, audio = pcall(host.background_audio)
			if ok and type(audio) == "table" and audio.held then
				S.background_audio, S.audio_interrupted = true, audio.interrupted == true
				V.shown_live = nil
				show_live(c)
			end
		else
			-- Behind the keyguard nothing would listen again: hands-free
			-- ends, audibly, and the notice goes with the grant.
			S.background_audio = true
			local tone = if cue_on() and not output_muted() then "prop_nack" else nil
			pcall(turn.dispatch, { type = "end_session", reason = "a module failed", tone = tone })
			if S.background_audio then
				-- (No chat, or the dispatch failed too.)
				pcall(host.background_audio, nil, tone)
				S.background_audio, V.warned, V.shown_live = nil, nil, nil
			end
		end
	end
	return active
end

-- The chat left its conversation (another thread now, or none): a
-- dictation under way ends without sending and is not taken up again,
-- hands-free pauses and nothing it hears afterwards is used. The old
-- conversation's saved choice covers replies that arrive while away.
function M.abandon(_c: any)
	turn.dispatch({ type = "abandon" })
end

-- Only a visible pad can obtain background audio. The notification carries
-- no text from the conversation. Its action never opens the locked phone.
-- live: whether it says hands-free is live or paused. It is live only
-- while hands-free is on and not waiting for something (a call, another
-- app's recording, the Mac, a draft): the lock screen never says live
-- while nothing would listen.
local function notice(live: boolean): any
	return {
		channel = "Hands-free", title = "Jevons hands-free is live", paused = "Jevons hands-free is paused",
		["end"] = "End", live = live, routes = { "wired_headset", "usb_headset", "ble_headset", "bluetooth_sco",
			"wired_headphones", "builtin_speaker" },
	}
end

local function session(on: boolean, final_tone: string?)
	if not S.can("background_audio") then return end
	if not on then
		if S.background_audio then
			if host.media_session then
				host.media_session(if S.in_car then {
					title = "Jevons", state = "paused", actions = { "play", "pause", "play_pause" },
				} else nil)
			end
			host.background_audio(nil, final_tone)
		end
		S.background_audio, S.audio_interrupted, V.warned, V.shown_live = nil, nil, nil, nil
		return
	end
	if S.background_audio or not foreground() or not S.chat then return end
	S.background_audio = host.background_audio(notice(true)) == true
	V.shown_live = if S.background_audio then true else nil
	if S.background_audio and host.media_session then
		host.media_session({ title = "Jevons", state = "playing", actions = { "pause", "play_pause", "stop" } })
	elseif not S.background_audio then
		S.show_toast("Hands-free needs microphone and notification access to continue when locked.", true)
	end
end

-- The notification follows the real state (notice): told only on a change.
-- The media session says the same, so a headset or watch shows paused too.
function show_live(c: any)
	if not S.background_audio or not c then return end
	local st = state(c)
	local live = st.sticky == true and not S.audio_interrupted and not st.paused
		and not (c.turn and c.turn.phase == "suspended")
	if live == V.shown_live then return end
	V.shown_live = live
	pcall(host.background_audio, notice(live))
	if host.media_session then
		pcall(host.media_session, { title = "Jevons", state = if live then "playing" else "paused", actions = { "pause", "play_pause", "stop" } })
	end
end

function M.on_audio_session(event: string)
	local c = S.chat
	if not S.background_audio or not c then return end
	if event == "end" or event == "failed" then
		-- An asynchronous clip cannot start once the grant has gone.
		if event == "failed" and not foreground() and cue_on() and not output_muted() and not V.warned then
			session(false, "prop_nack")
		end
		turn.dispatch({ type = "end_session", reason = if event == "failed" then "audio unavailable" else nil })
		local a = began(c)
		if a then save_turns(c, a, a.await_after, a.await_cancelled, nil) end
	elseif event == "interrupted" then
		S.audio_interrupted = true
		turn.dispatch({ type = "mic_elsewhere" })
		hush(true)
		show_live(c)
	elseif event == "resumed" then
		S.audio_interrupted, V.warned = nil, nil
		M.after_read(c)
	end
end

function M.on_lifecycle(lifecycle: string)
	-- A hot swap behind the keyguard inherits only a grant the host still holds.
	if S.can("background_audio") and not S.background_audio and S.chat and state(S.chat).sticky then
		local audio = host.background_audio()
		if audio and audio.held then
			S.background_audio, S.audio_interrupted = true, audio.interrupted
		end
	end
	if lifecycle ~= "active" then
		-- A late status response must not turn a tap from the previous
		-- foreground interval into a new listen after the owner returns.
		V.talk_pending = nil
		if not S.chat then
			hush(true)
		end
	end
	turn.dispatch({ type = "lifecycle", state = lifecycle })
end

-- A system event the host handed over (host.watch, app.on_system):
-- {source, name, t, data}. True when it was this module's. The one it
-- takes: the installer warns before rechecking whether it may replace us.
function M.on_system(ev: any): boolean
	if type(ev) ~= "table" or ev.name ~= UPDATE_IMMINENT then
		return false
	end
	turn.dispatch({ type = "update_imminent" })
	return true
end

-- What turn.luau may ask of this module.
turn.env.pause = pause
turn.env.quiet_limit = hands_free_limit
turn.env.hosted = hosted_chosen
turn.env.relocale = function(): boolean
	return not V.any_locale and V.voices ~= nil and V.voices.language ~= nil
end
-- A host that says whether a final is one its recogniser confirmed.
turn.env.confirms = function(): boolean
	return S.can("speech_confirmed")
end
-- Voice is off while the owner's hosted recogniser cannot be used and they
-- chose not to have the device's stand in: nothing opens the microphone.
turn.env.can_listen = function(): boolean
	return M.available() and voice_off() == nil
end
turn.env.device_ok = device_ok
turn.env.voice_heard = voice_heard
turn.env.keys = function(): boolean
	return S.can("hardware_keys")
end
turn.env.active = foreground
-- An alert that is due closes a hands-free microphone that has heard
-- nothing and opens it again once the alert is over (soundturn.luau).
soundturn.recorder(function() return V.phase == "listening" end, function()
	if not turn.waiting_to_hear() then return false end
	close_mic("an alert was due")
	reopen()
	return V.phase ~= "listening"
end)
soundturn.voice(function() return V.phase == "speaking" or V.trying == true end)
turn.env.noise = noise
turn.env.echo = echo
turn.env.dictated = dictated
turn.env.speaker = speaker_state

-- What turn.luau has this module do.
turn.on("hush", function(e: any)
	hush(type(e) == "table" and e.keep == true)
end)
turn.on("phase", function(e: any)
	-- (A voice that began to speak meanwhile keeps its phase.)
	if e.phase == "listening" or V.phase ~= "speaking" then
		set_phase(e.phase)
	end
	-- Every way a dictation starts (a tap, a held key, hands-free) reports
	-- this phase. An automatic topic card is in the way of the draft; one
	-- the owner chose stays (topics.input_began).
	if e.phase == "listening" then
		local ok, topics = pcall(require, "topics")
		if ok and type(topics.input_began) == "function" then
			topics.input_began()
		end
	end
end)
turn.on("hear", function(e: any)
	hear(e.hosted == true, e.wait == true)
end)
turn.on("stop_listening", function(_e: any)
	if S.can("speech") or S.can("speech_hosted") then
		host.stop_listening()
	end
end)
turn.on("capture", function(e: any)
	host.capture_keys(if e.on then { turn.TALK_KEY } else {})
end)
turn.on("volume", function(e: any)
	host.adjust_volume(e.step)
end)
turn.on("haptic", function(e: any)
	if S.can("haptics") then
		host.haptic(e.kind)
	end
end)
turn.on("session", function(e: any)
	session(e.on == true, if e.tone and cue_on() and not output_muted() then e.tone else nil)
end)
turn.on("listening", function()
	if not S.background_audio or S.mac_unreachable or V.warned then return end
	if cue_on() and not output_muted() and host.tone then
		-- Shorter than the four 20 ms frames needed to open the speech link,
		-- even if the tone straddles a frame boundary.
		host.tone({ hz = 880, ms = 40, volume = 0.18 })
	end
end)
turn.on("countdown", function(e: any)
	-- A cue like the others: off with them, and silent under "Mute Jevons".
	local hz = COUNT_HZ[e.left]
	if hz and cue_on() and not output_muted() and host.tone then
		V.ticked = clock.uptime()
		host.tone({ hz = hz, ms = COUNT_MS, volume = COUNT_VOLUME })
	end
end)
turn.on("settled", function(_e: any)
	if S.chat then
		show_live(S.chat)
	end
end)
turn.on("cue", function(e: any)
	if e.off then
		cue_off(e.failure)
	else
		-- A turn went through: whatever was warned of is over, and the
		-- next time hands-free listens it says so again.
		if e.sent then V.warned = nil end
		cue(e.sent == true)
	end
end)
turn.on("log", function(e: any)
	log(e.what, e.detail)
end)
turn.on("consider", function(_e: any)
	if S.chat then
		consider(S.chat)
	end
end)
turn.on("reopen", function(_e: any)
	reopen()
end)
turn.on("any_locale", function(_e: any)
	V.any_locale = true
	log("no on-device speech model for " .. tostring(V.voices and V.voices.language) .. ": using the recogniser's own language")
end)
turn.on("hosted_down", function(e: any)
	-- The hosted recogniser cannot be used just now (the owner turned it
	-- off on the Mac, no key, today's allowance is used, the Mac is out of
	-- reach, the microphone could not be opened for it): whatever the host
	-- called it, the device's own recogniser takes over, and the owner is
	-- told why. Never a second hosted attempt, and never the network
	-- recogniser. Hands-free retries sooner than a manual turn.
	local err = tostring(e.error)
	V.rec_down = clock.uptime() + (if S.chat and state(S.chat).sticky then FREE_RETRY else HOSTED_RETRY)
	if S.chat then
		state(S.chat).fallback = if string.sub(err, 1, 7) == "hosted:"
			then rec_name() .. ": " .. trim(string.sub(err, 8)) .. ". Using this device."
			else rec_name() .. " could not be used. Using this device."
	end
	log("hosted recognition failed: " .. err)
	fetch_recognition()
end)

return M
