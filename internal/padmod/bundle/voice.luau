--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

local request = require("exchange").request
local json = require("json")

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
local theme = require("theme")
local owner = require("owner")

local M = {}

-- The answered call's hold on the microphone (owner_call.luau sets these:
-- it requires this module, so it cannot be required from here). call_gate:
-- whether a call holds it closed, as its row says. on_owner_hands_free: the
-- owner switched hands-free on or off, or told it to stop listening.
-- on_call_unmute: the owner touched the microphone while it was closed, true
-- when that is dealt with. after_call: what is offered once a call is over.
M.call_gate = nil :: (() -> boolean)?
M.on_owner_hands_free = nil :: ((on: boolean) -> ())?
M.on_call_unmute = nil :: ((held: boolean) -> boolean)?
M.after_call = nil :: (() -> any?)?

-- Whether a call holds the microphone closed. Every way it opens asks.
local call_capture: (any) -> ()

function M.call_closed(): boolean
	return M.call_gate ~= nil and M.call_gate()
end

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
-- The longest a reply may take to be said, in seconds, before the voice
-- is taken as failed: a host that never reports the voice's end must not
-- keep the microphone shut for good. It runs for each part of a reply
-- (PART_CHARS characters take well under a minute).
local SPEAK_LIMIT = 120
-- How long a reply's spoken form is waited for (wish_words) with the Mac
-- reachable, in seconds. The Mac answers a wish when the device's rows next
-- reach it, well within a second; a wish still unanswered after this is a
-- failure the owner hears of, as any other.
local WORDS_WAIT = 15
-- Hands-free on a host without the echo-cancelled microphone (duplex,
-- below): how long after the device stops speaking the microphone opens
-- again, in seconds. Not listening while the device speaks, and for a
-- moment after, is what keeps such a host from writing down its own
-- voice. A host with it listens again at once.
local AFTER_SPEECH = 0.7
-- How long an open hands-free microphone must have heard nothing
-- before a reply may close it and be said, in seconds.
local QUIET_BEFORE_SPEECH = 2
-- The same with words already in the box: the owner is composing, and
-- pauses longer between what is there and what they say next. Bounded, or
-- words left lying there would hold every reply.
local QUIET_OVER_WORDS = 20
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
-- What the line says of a state that ought to pass (M.status), and how long
-- it must have lasted first. A settled state and a quick change show
-- nothing of their own (the owner, 2026-12-24: the cues were too noisy).
--   OPENING    the microphone has been asked for and is not open yet
--   REOPENING  the same, between one listen of a turn and the next
--   STALLED    the link is being made again: the countdown is not drawn
--   PREPARING  a reply is on its way and is not heard yet
local OPENING, REOPENING, STALLED, PREPARING = 0.3, 0.75, 2, 1
-- The meter: a ring of dots round the microphone, one per sample of what it
-- has just heard, the newest at 12 o'clock and the older ones clockwise from
-- it. A sound makes its dot spike outwards only (the owner, 2026-12-24), so
-- the icon and the ring's inner edge stay clean. METER_OVER times the room's
-- own noise is silence, METER_FULL a voice at full height. The ring is drawn
-- within the button: RING_INNER from its centre to the dots' inner edge,
-- which is clear of the icon, RING_DOT across a dot at rest, and RING_REACH
-- the length of a full spike, which ends inside the button's own edge.
-- Fourteen samples at the host's ten a second: the ring holds the last 1.4 s.
-- (The Fold's levels, 2026-12-24: quiet 0.001 to 0.01, speech at arm's length
-- 0.2 to 0.4, soft speech about 0.1. At full = 0.35 with over = 1.5, no spike
-- showed under 0.13, and soft speech drew nothing.)
local METER_BARS = 14
local METER_OVER, METER_FULL = 1.2, 0.2
local RING_INNER, RING_DOT, RING_REACH = 12, 3.5, 11.5
-- The owner can break in while Jevons speaks (hands-free, a host with the
-- one microphone: mic_stream, host.mic). The microphone stays open through
-- the reply, behind the platform's echo canceller, so the device's own
-- voice is mostly taken out, and reports its level ten times a second
-- (on_mic). The level is as on_level's: the square root of the RMS, so 0.08
-- (BARGE_MIN) is a quiet voice at arm's length.
--
-- What is left of the device's voice is the echo floor (Watch, below). It
-- is the middle level of the first BARGE_SETTLE seconds of a reply (the
-- canceller converges meanwhile; nothing triggers then, and an owner who is
-- already speaking does not raise it). After that it learns only from
-- reports that cannot be a voice: under BARGE_MIN, with nothing at or over
-- BARGE_MIN in the BARGE_CALM reports before or the BARGE_LEAD after. A
-- report as loud as a voice never raises it, and nor do the dips between
-- the syllables of one, nor the quiet start of a word. It learnt from all
-- three until 2026-12-24: the canceller chops the owner's voice
-- while the reply plays (the Pixel Tablet: 237 66 287 44 152 44 65 16 248
-- 251, in thousandths), each quieter report raised the floor, and after two
-- or three the threshold stood at two and a half times the owner's own
-- level: 11 of 24 interruptions were never heard.
--
-- A report is loud when it is over BARGE_OVER times the floor and over
-- BARGE_MIN. The owner is BARGE_LOUD loud reports among the last
-- BARGE_WINDOW (not in a row: the canceller takes some out): the voice
-- stops at once and a listen starts with the audio the microphone kept just
-- before (preroll_ms, the same recorder: nothing is handed over), so their
-- first words are not lost. At the first loud report the reply is turned
-- down to BARGE_DUCK of its volume (host.audio_gain), which leaves the
-- canceller less to take out of the owner's voice, and is turned up again
-- when BARGE_DUCK_HOLD seconds pass with no other.
--
-- A second check follows, because no echo canceller is perfect: if the
-- words that come back are the reply's own (echoes), or none come in
-- BARGE_CONFIRM seconds, it was not the owner and the reply is said again,
-- and that time nothing breaks in on it (one mistake does not become a
-- round of them). With no echo canceller at all (the host says: on_mic
-- {echo_cancelled = false}) the reply's own sound is as loud as a voice and
-- nothing here can tell them apart, so nothing breaks in.
local BARGE_SETTLE = 1
local BARGE_OVER = 2.5
local BARGE_MIN = 0.08
local BARGE_LOUD = 3
local BARGE_WINDOW = 8
local BARGE_CALM = 10
local BARGE_LEAD = 5
local BARGE_DECAY = 0.98
local BARGE_DUCK = 0.3
local BARGE_DUCK_HOLD = 0.4
local BARGE_CONFIRM = 4
local BARGE_ECHO_WORDS = 3
-- How many of a reply's reports its log line carries (the last of them).
local BARGE_LOG_REPORTS = 300
-- How much of what the microphone heard before a barge-in the listen begins
-- with, in milliseconds: all the host keeps (Mic.RING_FRAMES). It is used
-- by the listen asked for within PREROLL_FRESH seconds, or not at all.
local BARGE_PREROLL_MS = 1500
local PREROLL_FRESH = 1
-- How many of the microphone's last reports the barge-in log line carries:
-- the span of that pre-roll. Diagnostic only.
local BARGE_PREROLL_REPORTS = 15
-- The other pad in the room may be speaking the agent's reply while
-- this one listens. A dictated turn that is mostly the words of one of
-- the agent's recent first paragraphs is that, not the owner: it is not
-- sent. How many replies back are compared, the least words a turn
-- needs before it can be judged, and how much of it must be the reply's.
local ECHO_REPLIES = 6
local ECHO_MIN_WORDS = 4
local ECHO_SHARE = 0.7
-- The most of a reply's spoken form one part carries, in bytes: a reply's
-- first block is said whole, in parts of at most this (spoken_parts), each
-- fetched as one provider request (voice.PartChars, the daemon's).
local PART_CHARS = 500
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
-- once the listen has ended.
local CUE_PREF = "jevonsVoiceCue"
local CUE_MS = 160
local SENT_SOUND = { mime = "audio/wav", filename = "sent.wav", data = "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" }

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
--   hosted  the Mac's speech capability row: {provider, available, reason, voice, name}
--   rec     the Mac's recognition capability row: {available, name?, reason?}
--   rec_down  when a hosted listen failed: the device's recogniser is used until a minute after
--   level   the microphone's level in a hosted listen, 0 to 1
--   clip    the voice speaking is a clip being played, not host.speak
--   play    the sound last asked of the host ({id, started}): only its own
--           playback_started makes the voice "speaking" rather than preparing
--   sounded whether any of the reply being said has been heard
--   prep_at when what is to be heard next began to be prepared
--   cut     the reply the system stopped, until it is taken up again: {id, thread}
--   fell    why the last reply came from the device though hosted was chosen
--   tap_over the chat whose tapped microphone had heard nothing of the owner when a
--           reply landed, so the reply was said (consider) and the owner may break in
--           on it as in hands-free (breaks_in): until their listen begins, they stop
--           it, or the reply is over and the listen is opened again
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
--           sent the microphone opens again by itself, while the agent works
--           and after each reply is said. Pauses while the chat is out of
--           view.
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
	local ok, err = facts.set_setting(name, value)
	if not ok then
		host.event("client.error", "Could not keep a voice setting", { setting = name, why = tostring(err) })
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

-- What the platform shows as playing (nowplaying.luau, a car's screen)
-- follows the voice. A bundle without that module (a test's) shows nothing;
-- the module's own errors are not hidden. forget: the host may have ended
-- the session itself, so it is asked again whole.
local function now_playing(forget: boolean?)
	local ok, np = pcall(require, "nowplaying")
	if not ok or type(np) ~= "table" then
		return
	end
	if forget then
		np.forget()
	end
	np.update()
end

local function log(what: string, detail: any?)
	host.event(LOG, "voice: " .. what, detail or {})
end

-- The daemon's hosted recognition (🎯T148): V.rec is the Mac's
-- recognition capability ({available, name?, reason?, back_at?, terms?}),
-- nil until the chat replica has carried one. V.rec_down is when a hosted
-- listen last failed: until a minute after it, the device's own recogniser
-- is used.
local function rec_name(): string
	return if V.rec and type(V.rec.name) == "string" and V.rec.name ~= "" then V.rec.name else "Soniox"
end

local voice_off: () -> string?
local chosen_source: () -> string?
local check_wishes: () -> ()

-- Defined with the microphone's one decision, below (mic_wanted).
local sync_mic: () -> ()

-- What the Mac can do for voice is a fact it keeps current in the chat
-- replica (the capability table; the service's voicefacts.go): recognition,
-- hosted speech in the voice chosen, and the hosted voices. It is read when
-- the replica changes (M.on_chat) and at the voice's first moment
-- (after_read). Nothing is asked, so there is no answer to wait for, time
-- out or miss: what the rows say is what the Mac says. A voice just chosen
-- here shows at once (V.voice_pick) until the row names it.
local function read_capability()
	local h: any = host
	if not h.chat_query then
		return
	end
	local ok, rows = pcall(h.chat_query, "SELECT name, value FROM capability", {})
	if not ok or type(rows) ~= "table" then
		return
	end
	V.caps_read = true
	local got: any = {}
	for _, r in rows do
		local v = if type(r.value) == "string" then json.decode(r.value) else nil
		if type(v) == "table" then
			got[r.name] = v
		end
	end
	if S.can("speech_hosted") and type(got.recognition) == "table" then
		local was = V.rec and V.rec.available == true
		V.rec = got.recognition
		-- Logged when it changes, in what it is or why it is not, with what
		-- the owner is then told.
		local said = if V.rec.available == true then "available" else tostring(V.rec.reason)
		if (V.rec.available == true) ~= was or V.rec_said ~= said then
			V.rec_said = said
			log(if V.rec.available == true then "hosted recognition available: " .. rec_name() else "hosted recognition not available",
				{ reason = V.rec.reason, chosen = recognition_choice(), shown = voice_off() })
		end
		-- A tap made before the Mac's recognition was known (voice.talk): it
		-- is taken now, if voice is on.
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
	end
	if type(got.speech) == "table" then
		local was = V.hosted and V.hosted.available == true
		local now = got.speech
		local pick = V.voice_pick
		if pick and now.voice == pick.id then
			V.voice_pick = nil
		elseif pick and now.available == true then
			now.voice, now.name = pick.id, pick.name
		end
		local said = if now.available == true then "available: " .. tostring(now.name) else tostring(now.reason)
		V.hosted = now
		if (now.available == true) ~= was or V.hosted_said ~= said then
			V.hosted_said = said
			log(if now.available == true then "hosted voice available: " .. tostring(now.name) else "hosted voice not available",
				{ reason = now.reason, source = chosen_source() })
		end
	end
	-- Whether the Mac is taking dictation (macmic.go): its row says this pad
	-- may not listen, and why. Held when it is raised, and gone the moment it
	-- clears, with a tap's override. A replica from before the row has none:
	-- nothing is taken.
	local taken = type(got.listening) == "table" and got.listening.available == false
	if taken ~= (S.mac_mic_taken == true) then
		S.mac_mic_taken, S.mac_override = taken, nil
		log(if taken then "the Mac is taking dictation: hands-free waits" else "the Mac stopped taking dictation",
			{ app = if type(got.listening) == "table" then got.listening.app else nil })
		host.invalidate()
		if taken and S.chat then
			turn.dispatch({ type = "mac_dictation" })
		end
		-- The open microphone goes with it, and comes back, in the same moment.
		sync_mic()
	end
	-- Whether the owner is dictating anywhere else (the Mac, the other pad):
	-- replies wait, and one being said stops and stays owed.
	local held = type(got.replies) == "table" and got.replies.available == false
	if held ~= (S.replies_held == true) then
		S.replies_held = held
		log(if held then "the owner is dictating elsewhere: replies wait" else "the dictation elsewhere ended")
		if held then
			M.yield("the owner was dictating elsewhere", true)
		end
		-- (Cleared: the next look at the conversation says what waited, after_read.)
		host.invalidate()
	end
	if type(got.voices) == "table" then
		V.hosted_voices = if type(got.voices.voices) == "table" then got.voices.voices else nil
	end
end

function M.reconnected()
	V.warned = nil
	V.talk_pending = nil
end

-- The chat replica changed (app.on_chat): what the Mac can do, and any
-- spoken form this device wished for, may have come.
function M.on_chat()
	read_capability()
	check_wishes()
end

-- Whether the next listen is the hosted one: the owner chose it, the host
-- can, the daemon has said it is available (until it has answered, the
-- device listens: the microphone is not streamed anywhere on a guess) and
-- it has not just failed.
-- A host that can retain speech while offline needs only the last known
-- provider capability. Losing the Mac does not stop an open direct stream.
function M.buffers_audio(): boolean
	return S.can("speech_resume") and recognition_choice() == "hosted" and V.rec ~= nil and V.rec.available == true
end

local function hosted_chosen(): boolean
	return S.can("speech_hosted")
		and recognition_choice() == "hosted"
		-- (A Mac that went a moment ago is restarting: the host mends the
		-- relay when it is back, MendedLink. Only one away longer is not.)
		and (M.buffers_audio() or not S.mac_away())
		and V.rec ~= nil
		and V.rec.available == true
		and clock.uptime() >= (V.rec_down or 0)
end

-- What happens when the owner chose hosted recognition and it cannot be
-- used (the month's budget is spent, the Mac or the service is out of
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

local DAY = 24 * 3600
local MONTHS = { "January", "February", "March", "April", "May", "June", "July",
	"August", "September", "October", "November", "December" }

-- A moment as the owner reads a date: 1 January.
local function day_month(at: number): string
	local d: any = os.date("*t", math.floor(at))
	return tostring(d.day) .. " " .. MONTHS[d.month]
end

-- Why a hosted listen failed, as a code: the owner is told by it (voice_off)
-- and the service log is too. "link" the pad's link to the Mac dropped (or
-- the last words did not come back over it), "no_words" the recogniser
-- answered with nothing for audio it was sent, "pacing" the audio fell behind the link, "provider" the
-- recogniser's own refusal or loss, "other" anything else. Never the words
-- of the failure, which are the host's.
local function failure_kind(err: string): string
	local e = string.lower(err)
	-- (A microphone that could not be opened is never here: it is not the
	-- recogniser's failure, and turn.luau waits for the microphone instead.)
	if string.find(e, "the mac could not be reached", 1, true) or string.find(e, "last words did not arrive", 1, true) then
		return "link"
	elseif string.find(e, "could not be transcribed", 1, true) then
		return "no_words"
	elseif string.find(e, "fell behind", 1, true) or string.find(e, "too quickly", 1, true) then
		return "pacing"
	elseif string.find(e, string.lower(rec_name()), 1, true) then
		return "provider"
	end
	return "other"
end

-- What the owner reads for a hosted listen that failed: what failed, then
-- when voice is tried again. Not "can't reach recognition", which says the
-- Mac or the provider is out of reach and was shown for any failure at all
-- (the owner, 2026-12-23: "What does that mean? It seems to happen a lot").
local DOWN_WORDS = {
	link = "lost the link to the Mac",
	no_words = "nothing came back for the last dictation",
	pacing = "the voice link fell behind",
}
local function failure_words(kind: string, err: string): string
	local words = DOWN_WORDS[kind]
	if words then
		return words
	end
	-- The host's own words, as it said them: "hosted: Soniox stopped the
	-- dictation (400)". Whatever they are, the first sentence only.
	local why = string.gsub(err, "^hosted:%s*", "")
	why = string.match(why, "^%s*([^.]+)") or ""
	why = string.gsub(why, "%s+$", "")
	return if why ~= "" then why else "recognition failed"
end

-- Why voice is off, as the owner reads it, or nil while it is on. Off
-- only when device_ok says the device may not stand in, and the hosted
-- recogniser has said it cannot be used or a hosted listen just failed.
-- Before the Mac's recognition row has been read it is not off: a tap
-- waits for it (see voice.talk), and nothing listens until it says yes.
function voice_off(): string?
	if not device_ok() and not S.can("speech_hosted") then
		return "Voice off: hosted recognition is unavailable on this device"
	end
	-- A cached yes from the Mac is no longer evidence that a hosted
	-- listen can start. Leave on-device recognition and fallback alone.
	if S.mac_away() and not M.buffers_audio() and not device_ok() then
		return "Mac unreachable. Dictation is off."
	end
	if device_ok() or V.rec == nil then
		return nil
	end
	if V.rec.available == true then
		if clock.uptime() < (V.rec_down or 0) then
			return "Voice off: " .. (V.rec_down_words or "the last dictation failed") .. ". "
				.. (if V.rec_down_retry == FREE_RETRY then "Trying again." else "Back in a minute.")
		end
		return nil
	end
	-- back_at is the Mac's Unix time: it is read against the wall clock, never
	-- against uptime (clock.luau).
	local back = tonumber(V.rec.back_at)
	if back and back > clock.wall() then
		-- The daemon's own reason (the month's Soniox budget, say), never
		-- re-worded here, and when it is back: a time today, or a date.
		local why = if type(V.rec.reason) == "string" and V.rec.reason ~= "" then V.rec.reason else "recognition is not available"
		local when = if back - clock.wall() < DAY then "at " .. (os.date("%H:%M", math.floor(back)) :: string)
			else "on " .. day_month(back)
		return "Voice off: " .. why .. " (back " .. when .. ")"
	end
	local why = if type(V.rec.reason) == "string" and V.rec.reason ~= "" then V.rec.reason else "recognition is not available"
	return "Voice off: " .. why
end

-- Why the owner's chosen hosted recogniser is not the one listening, when
-- the daemon has said it is unavailable (the month's budget spent, no key):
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
	return (facts.exec(KEEP_MUTE, { if muted then 1 else 0, facts.choice_ms() }))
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
local function cue_off(failure: boolean?, quiet: boolean?)
	if failure and S.background_audio then
		if V.warned or not cue_on() then return end
		V.warned = true
	end
	if not cue_on() then
		return
	end
	if quiet and S.can("haptics") then
		-- Asked for by the owner ("Jevons, mic off"), maybe among other
		-- people: a tap they feel, and no sound.
		host.haptic("light")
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

-- The settings the daemon keeps for the owner's pads (🎯T148), so a choice
-- made on one is made on all, and on the Mac. Each is a setting row on the
-- pad (set_choice; the gear's own, unchanged), which the service adopts into
-- voice_settings when it is later than the choice it holds (the service's
-- voicefacts.go), and a named value there; read turns voice_settings' value
-- into the row's, nil for one outside the allowed set. voice_settings says
-- when each was chosen (at): this pad takes a value that is no older than
-- its own row, and writes it with that time, so its own later choice stands
-- until the service has it. Nothing is sent and nothing waits on an answer
-- (M.take_settings).
local HOSTED_VOICE_PREF = "jevonsVoiceHosted"
local SETTING_NAMES = { "recognition", "fallback", "quiet_limit", "pause", "cue", "source", "voice", "car_reminder" }
local SETTINGS: { [string]: { pref: string, read: (any) -> any } } = {
	recognition = {
		pref = RECOGNITION_PREF,
		read = function(v: any): any
			return if v == "device" or v == "network" or v == "hosted" then v else nil
		end,
	},
	fallback = {
		pref = FALLBACK_PREF,
		read = function(v: any): any
			return if v == "off" or v == "device" then v else nil
		end,
	},
	pause = {
		pref = PAUSE_PREF,
		read = function(v: any): any
			return if type(v) == "number" and table.find(PAUSES, v) then v else nil
		end,
	},
	quiet_limit = {
		pref = HANDS_FREE_LIMIT_PREF,
		read = function(v: any): any
			return if type(v) == "number" and table.find(HANDS_FREE_LIMITS, v) then v else nil
		end,
	},
	-- The chime on getting into the car (carchime.luau).
	car_reminder = {
		pref = "jevonsCarReminder",
		read = function(v: any): any
			return if v == "off" or v == "chime" then v else nil
		end,
	},
	cue = {
		pref = CUE_PREF,
		read = function(v: any): any
			return if v == "on" then true elseif v == "off" then false else nil
		end,
	},
	source = {
		pref = SOURCE_PREF,
		read = function(v: any): any
			return if v == "device" or v == "hosted" then v else nil
		end,
	},
	-- The hosted voice (the speech capability row names it as it stands).
	voice = {
		pref = HOSTED_VOICE_PREF,
		read = function(v: any): any
			return if type(v) == "string" and v ~= "" then v else nil
		end,
	},
}
-- V.settings_rev   the newest revision applied (nil: none yet)

-- Takes the daemon's settings, as they stand, when they are newer than
-- the last taken. A name the daemon does not hold, or holds as a value
-- outside the allowed set, leaves the pad's row alone, and so does one
-- the pad chose later than the daemon's (it is the daemon's to adopt).
local source_changed: () -> ()
local function apply_settings(v: any)
	local rev = tonumber(v.rev) or 0
	if V.settings_rev ~= nil and rev <= V.settings_rev then
		return
	end
	V.settings_rev = rev
	local at = if type(v.at) == "table" then v.at else {}
	-- The daemon's times are heard, and a row of this pad's dated ahead of
	-- what it can vouch for (written while its clock ran fast) is dated again
	-- as a choice made now (facts.settle), before the two are compared.
	local heard = 0
	for _, name in SETTING_NAMES do
		heard = math.max(heard, tonumber(at[name]) or 0)
	end
	clock.heard("settings", heard)
	facts.settle_remembered()
	for _, name in SETTING_NAMES do
		local def = SETTINGS[name]
		local want = def.read(v[name])
		local theirs = tonumber(at[name])
		local mine = facts.setting_at(def.pref)
		local newer = if theirs then mine == nil or theirs >= mine else mine == nil
		if want ~= nil and newer and choice(def.pref) ~= want then
			local ok, err = facts.set_setting(def.pref, want, theirs)
			if not ok then
				host.event("client.error", "Could not keep a voice setting", { setting = def.pref, why = tostring(err) })
			end
			log("setting: " .. name .. " " .. tostring(v[name]))
			if name == "recognition" then
				source_changed()
			end
		end
	end
end

-- The daemon's settings, from the chat's read (chat.luau), at every change.
-- The settings that came while this device's facts were not ready (a new
-- bundle declaring its tables): taken, the newest of them, once they are.
local settings_waiting: any = nil

function M.take_settings(v: any)
	if type(v) ~= "table" then
		return
	end
	if not facts.ready() then
		local first = settings_waiting == nil
		settings_waiting = v
		if first then
			facts.when_ready(function()
				local waiting = settings_waiting
				settings_waiting = nil
				if waiting ~= nil then
					M.take_settings(waiting)
				end
			end)
		end
		return
	end
	-- A choice made before there were three: the boolean it was kept as.
	if choice(RECOGNITION_PREF) == nil and host.pref(NETWORK_PREF) == true then
		set_choice(RECOGNITION_PREF, "network")
	end
	apply_settings(v)
end

local function trim(s: string): string
	return (string.gsub(s, "^%s*(.-)%s*$", "%1"))
end

local function join(prefix: string, heard: string): string
	if prefix == "" then
		return heard
	elseif heard == "" then
		return prefix
	elseif string.find(prefix, "%s$") then
		return prefix .. heard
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
-- words: the owner is composing, not only hands-free waiting in silence.
-- The service holds the other pad's replies on it (dictationtime.go).
function M.report_dictation()
	if not host.pad_state then return end
	local active = M.listening()
	local words = active and turn.composing(QUIET_OVER_WORDS)
	local now = if not active then "" elseif words then "words" else "open"
	if V.reported_listening ~= now then
		local ok, stored = pcall(host.pad_state, "dictating", if active then { active = true, words = words } else nil)
		if ok and stored then V.reported_listening = now end
	end
end

-- The screen stays on while the owner is speaking, as it does while they
-- type: each stretch of speech the voice hears counts like a keystroke, and
-- the screen's own timeout counts from the last of them. Not the open
-- microphone alone (hands-free listens in silence for hours), and not
-- Jevons's own voice: only the owner's, as the voice already tells it
-- (a word from the recogniser, or the microphone's level showing a voice,
-- on_level). The hold is read from that state, never set by a start and
-- cleared by a stop (sync_awake runs on every speech, beat and lifecycle
-- change, and on a timer set for its end): a dictation that ends any way
-- at all leaves nothing held past AWAKE_HANGOVER, and a bundle that goes
-- takes its hold with it (the host starts a new one from nothing). Only an app in front holds it: with the app behind or the
-- device locked, nothing is held, so the hold never turns a screen on and
-- never shows the app over the lock (it asks for neither). When the hold
-- ends the host's own release restarts the screen's timeout from that
-- moment, so the screen sleeps the usual time after the last speech (the
-- hold's end is AWAKE_HANGOVER after the last speech: long enough to
-- bridge the breaths between words, short enough to leave the usual
-- timeout, not twice it, after the owner stops).
local AWAKE_HOLDER = "voice"
local AWAKE_HANGOVER = 3
local awake_on = false
local awake_failed = false
local awake_timer: any = nil

local function voice_awake(): boolean
	if not foreground() then
		return false
	end
	local at = V.speech_at
	return at ~= nil and clock.uptime() - at < AWAKE_HANGOVER
end

local sync_awake: () -> ()
function sync_awake()
	if not has_system or type((system :: any).keep_awake) ~= "function" then
		return
	end
	local want = voice_awake()
	if want and awake_timer == nil and V.speech_at ~= nil then
		-- The hold's end: read again when it is due, with no beat to do it.
		local left = math.max(V.speech_at + AWAKE_HANGOVER - clock.uptime(), 0.05)
		awake_timer = host.after(left, function()
			awake_timer = nil
			sync_awake()
		end)
	end
	if want == awake_on then
		return
	end
	local ok, res = pcall((system :: any).keep_awake, want, AWAKE_HOLDER, true)
	-- A failure is told once and tried again at the next look, so a hold the
	-- host would not take or release is not forgotten, and cannot stick.
	local fault: string? = nil
	if not ok then
		fault = tostring(res)
	elseif want and type(res) == "table" and res.screen ~= true then
		fault = "the host did not keep the screen on"
	end
	if ok then
		awake_on = want
	end
	if fault == nil then
		awake_failed = false
	elseif not awake_failed then
		awake_failed = true
		host.event("client.error", "voice could not hold the screen on", { why = fault })
	end
end

-- The owner is heard speaking: the screen's timeout starts again.
local function heard_speaking()
	-- Speech heard with the app behind, or the device locked, is not the owner
	-- at the screen: it is not remembered, so coming back cannot bring it up.
	if not foreground() then
		return
	end
	V.speech_at = clock.uptime()
	sync_awake()
end

-- One microphone, open through hands-free (docs/design/voice-simplification.md,
-- step 3). On a host with it (mic_stream: one echo-cancelled recorder,
-- host.mic) the microphone is on for as long as hands-free could hear the
-- owner, and nothing Jevons plays closes it: a reply, an alert and a tone
-- sound over it. A listen (turn.luau) only reads it: while a reply is said
-- nothing is sent to a recogniser, the levels say when the owner speaks
-- (on_mic), and the listen that follows begins with what the microphone had
-- already heard. A host without it (iOS until its own step, the web) has one
-- side at a time, as before: the microphone closes for each reply.
--
-- Two choices are settings of this device, both as installed until someone
-- changes them: jevonsVoiceMicOverBluetooth (on: with sound going to
-- Bluetooth the microphone stays open through replies too, which holds the
-- earbuds in their call profile, the owner's choice of 2026-12-23; off: it
-- closes for each reply there, and the owner cannot break in), and
-- jevonsVoiceMicRaw (off: the microphone is the echo-cancelled one; on: the
-- plain recognition source with no echo canceller, opened by each listen
-- and closed for each reply, as a host without the one microphone).
local MIC_BLUETOOTH_PREF = "jevonsVoiceMicOverBluetooth"
local MIC_RAW_PREF = "jevonsVoiceMicRaw"
local function one_mic(): boolean
	return S.can("mic_stream") and host.mic ~= nil
end
local function mic_raw(): boolean
	return facts.setting(MIC_RAW_PREF, MIC_RAW_PREF) == true
end
-- Whether the microphone hears through the device's own sound.
local function duplex(): boolean
	return one_mic() and not mic_raw()
end
-- Whether the microphone stays open while Jevons speaks.
local function mic_through_replies(): boolean
	return duplex() and (soundturn.lead() == nil or facts.setting(MIC_BLUETOOTH_PREF, MIC_BLUETOOTH_PREF) ~= false)
end

-- Whether the owner may break in on what is said to them in this chat:
-- hands-free is on, or a tapped microphone had heard nothing of them when a
-- reply landed (V.tap_over, set in consider). The one rule that mic_wanted
-- and barge_wanted ask, so a tapped microphone and hands-free are armed alike.
local function breaks_in(c: any?): boolean
	return c ~= nil and (state(c).sticky == true or V.tap_over == c)
end

-- Whether the host's microphone should be on now: hands-free is on and
-- nothing stands in its way (turn.waiting: the owner's draft held, a call,
-- no recogniser, no window). The device's own recogniser records for itself
-- in another process, so with it the microphone here is on only while a
-- reply is said, to hear the owner over it.
local function mic_wanted(): boolean
	local c = S.chat
	if not c or not duplex() or not breaks_in(c) or turn.waiting(c) ~= nil or M.call_closed() then return false end
	local speaking = V.phase == "speaking"
	if speaking and not mic_through_replies() then return false end
	-- (A tapped microphone is on only for a reply: its own listen is the
	-- owner's tap, not a standing one.)
	return speaking or (hosted_chosen() and state(c).sticky == true)
end

-- The host is told on every beat and at every change: it acts only on a
-- change, a microphone it had to let go (the app went behind, a call) is
-- asked for again by the next beat, and one nobody asks for any more (a
-- module that stopped) is closed by the host itself.
function sync_mic()
	if not one_mic() then return end
	local want = mic_wanted()
	if want ~= (V.mic_on == true) then
		log(if want then "microphone on" else "microphone off")
	end
	V.mic_on = want
	if not want then V.mic_failed = nil end
	pcall(host.mic, want, { raw = if mic_raw() then true else nil })
end

local barge_arm: () -> ()
local barge_disarm: () -> ()
local echoes: (text: string) -> ()
-- What is to be heard next begins to be prepared. The line is drawn again
-- once that has lasted long enough to be said (M.preparing): nothing else
-- need happen in between, and a line nobody draws says nothing.
local function prepare()
	V.play, V.prep_at = nil, clock.uptime()
	if S.can("playback_started") then
		host.after(PREPARING + 0.05, function() end)
	end
end

local function set_phase(phase: string)
	local was = V.phase
	V.phase = phase
	if phase == "listening" then V.tap_over = nil end
	if phase == "speaking" and was ~= "speaking" then barge_arm()
	elseif was == "speaking" and phase ~= "speaking" then barge_disarm() end
	if was ~= phase then sync_mic() end
	if was ~= phase then V.ear, V.play, V.sounded, V.sounded_at = nil, nil, nil, nil end
	if phase == "speaking" then
		V.cut = nil
		if was ~= phase then prepare() end
	end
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
	if was ~= phase then
		now_playing()
		if M.on_hearing then M.on_hearing() end
	end
end

-- One rule, kept here: no listen reads the microphone while the device
-- says a reply, so nothing of its own voice is sent to a recogniser. (The
-- microphone itself stays open through it on a host that cancels its own
-- echo, mic_wanted above; on any other it is closed.) Every sound,
-- tones too, leads with soundturn.led's inaudible lead-in when it goes to
-- earbuds, which would otherwise fade in over it. Everything
-- else that makes a sound goes through say() (or cue(),
-- which sounds only when idle), which ends the listen first;
-- a listen the owner begins goes through hear(), which
-- stops every sound first. A sound that was stopped or superseded never
-- starts later (V.said tells its callbacks apart; the hosts drop a clip
-- stopped while it was fetched). Alerts take turns with all of it:
-- soundturn.luau holds that rule, and every sound starts through it.

local settle: (s: string, why: string) -> ()
-- Whether any of this reply ({c, id, thread}) has ever sounded here, and
-- the mark that it has (kept in memory with what else was decided for its
-- conversation: after a restart nothing has sounded).
local sounded: (cur: any, mark: boolean?) -> boolean
local release: (c: any, why: string) -> ()
local ended_reply: (outcome: string, why: string) -> ()

-- Stops every sound this module may have started, at once. A reply it
-- cuts off by the owner's choice is skipped visibly. With keep (the app
-- left the foreground) it stays owed and is said again. With unheard
-- (the owner began a turn of their own: turn.luau's start_turn), a reply
-- of which nothing has sounded yet stays owed too: nobody stops what they
-- have not heard, so it is said when their turn is over (2026-12-24).
local function hush(keep: boolean?, unheard: boolean?)
	-- Our own state first, then the host: a host call that fails (an audio
	-- failure) must not leave the speaker lit, or the owner's tap on it
	-- unable to turn it off.
	V.said += 1
	if V.current and keep then
		V.current = nil
	elseif V.current and unheard and not sounded(V.current) then
		log("reply not yet heard: still owed", { message = V.current.id })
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

-- Options for a sound of the reply being said, with a name of its own where
-- the host says when a sound is really heard (playback_started): asking for
-- one is not hearing it. The name is never used twice, by this bundle or the
-- one before it, so a late word of a sound that was stopped is nobody's.
local function named(options: { [string]: any }): { [string]: any }
	if V.phase == "speaking" and S.can("playback_started") then
		V.plays = (V.plays or 0) + 1
		V.play = { id = string.format("%d.%d", math.floor(clock.uptime() * 1000), V.plays) }
		options.playback = V.play.id
	end
	return soundturn.led(options)
end

-- The host: a sound is being heard now ({id, state = "started"}).
function M.on_playback(ev: any)
	local play = V.play
	if type(ev) ~= "table" or ev.state ~= "started" or play == nil or ev.id ~= play.id or V.phase ~= "speaking" then
		return
	end
	play.started, V.sounded = true, true
	V.sounded_at = V.sounded_at or clock.uptime()
	if V.current then sounded(V.current, true) end
	now_playing()
end

-- Whether any of the reply being said has been heard; a host that does not
-- say when is taken to sound as soon as it is asked.
function M.sounding(): boolean
	return V.phase == "speaking" and (V.sounded == true or not S.can("playback_started"))
end

-- Whether what is to be heard next has been on its way for longer than a
-- moment (PREPARING): the reply's first words, or a later part of it.
function M.preparing(): boolean
	return V.phase == "speaking" and S.can("playback_started") and not (V.play and V.play.started)
		and clock.uptime() - (V.prep_at or 0) >= PREPARING
end

-- "idle" | "listening" | "speaking".
function M.phase(): string
	return V.phase
end

-- Something else on the device asked for the sound (a navigation prompt,
-- a call): the reply being said stops at once and stays owed, to be said
-- again after a wait, as when the system itself stops the voice. True
-- when a reply was stopped. later: the owner began to dictate elsewhere;
-- nothing took the sound, so no try is counted and no wait is set: it is
-- said from the same part as soon as they stop.
function M.yield(why: string, later: boolean?): boolean
	if V.phase ~= "speaking" then
		return false
	end
	V.said += 1
	ended_reply(if later then "later" else "interrupted", why)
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
	if V.phase == "idle" and V.cut and S.chat then
		-- The reply the system stopped, waiting to be taken up: let go.
		release(S.chat, "stopped by the owner")
		log("stopped by the owner while it waited")
	elseif V.phase == "speaking" then
		V.tap_over = nil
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

-- What is said for a reply that opens with a code block
-- (voice.CommandsOnScreen).
local COMMANDS_ON_SCREEN = "The commands are on the screen."

-- One block of a reply as it is said: its marks off, its spaces single.
local function spoken_sentence(s: string): string
	-- [[a place in the app]], by its words (a module set without deeplink has none).
	local has_places, places = pcall(require, "deeplink")
	if has_places then
		s = places.spoken(s)
	end
	s = string.gsub(s, "!%[([^%]]*)%]%([^%)]*%)", "%1") -- ![words](image)
	s = string.gsub(s, "%[([^%]]*)%]%([^%)]*%)", "%1") -- [words](link)
	s = string.gsub(s, "https?://%S+", "a link")
	s = string.gsub(s, "</?%a[^>]*>", "")
	s = string.gsub(s, "%*%*", "")
	s = string.gsub(s, "__", "")
	s = string.gsub(s, "[%*`]", "")
	s = string.gsub(s, "~~", "")
	s = string.gsub(s, TARGET_MARK, "target ")
	return trim((string.gsub(s, "%s+", " ")))
end

-- What is said of a reply: its first block, as the daemon says it
-- (voice.Speech, which sends the words; this is the pad's own copy of
-- them, for the echo guard and to tell an amendment the owner has not
-- heard). The first block is the opening paragraph, up to a blank line
-- or the start of a list, heading, table or code; or, when the reply
-- opens with one of those, that list (each item a sentence), heading or
-- table, or COMMANDS_ON_SCREEN for code. Markdown's marks are not read
-- out and a link is said by its words. Nothing in it is held back (the
-- owner, 2026-12-22: "No filter, please."). It is said whole, however
-- long (2026-12-23: a 974-character story would have been cut to 500), in
-- parts (spoken_parts).
function M.spoken_form(text: string): string
	if shown.is_dot_reply(text) then
		return ""
	end
	local said: { string } = {}
	local para: { string } = {}
	local function flush()
		local s = spoken_sentence(table.concat(para, " "))
		if s ~= "" then
			table.insert(said, s)
		end
		para = {}
	end
	local kind = "" -- the opening block's: prose, list, table; "" before it
	for line in string.gmatch(text .. "\n", "(.-)\r?\n") do
		local t = trim(line)
		local l = string.gsub(line, "^ ? ? ?", "")
		local bare = string.gsub(l, "[ \t]", "")
		local table_rule = string.match(t, "^[|:%-%s]+$") ~= nil and string.find(t, "-", 1, true) ~= nil
		if string.match(l, "^```") or string.match(l, "^~~~") then
			if kind == "" then
				return COMMANDS_ON_SCREEN
			end
			break
		elseif kind == "table" and table_rule then
			-- The rule under a table's header row.
		elseif t == "" or string.match(bare, "^%-%-%-+$") or string.match(bare, "^%*%*%*+$")
			or string.match(bare, "^___+$") or string.match(l, "^=+$") or (table_rule and kind ~= "prose") then
			if kind ~= "" then
				break
			end
		elseif string.match(l, "^#+[ \t]") or string.match(l, "^#+$") then
			if kind == "" then
				para = { (string.gsub(string.gsub(l, "^#+[ \t]*", ""), "[ #]+$", "")) }
			end
			break
		elseif string.match(line, "^[ \t]*[%-%*%+][ \t]+") or string.match(line, "^[ \t]*%d+[%.%)][ \t]+") then
			if kind ~= "" and kind ~= "list" then
				break
			end
			kind = "list"
			flush()
			local item = string.gsub(string.gsub(line, "^[ \t]*[%-%*%+%d]*[%.%)]?[ \t]+", "", 1), "^%[[ xX]%][ \t]+", "")
			para = { item }
		elseif string.sub(t, 1, 1) == "|" then
			if kind ~= "" and kind ~= "table" then
				break
			end
			kind = "table"
			local cells: { string } = {}
			for cell in string.gmatch((string.gsub(t, "^|+", "")) .. "|", "([^|]*)|") do
				if trim(cell) ~= "" then
					table.insert(cells, trim(cell))
				end
			end
			para = { table.concat(cells, ", ") }
			flush()
		else
			if kind == "table" then
				break
			end
			if kind == "" then
				kind = "prose"
			end
			-- A line in a list carries on its item.
			table.insert(para, (string.gsub(l, "^[> \t]*>[ \t]?", "")))
		end
	end
	flush()
	-- Each block but the last ends with a stop, so the voice pauses there.
	for i = 1, #said - 1 do
		if not string.match(said[i], "[%.!%?:;]$") then
			said[i] ..= "."
		end
	end
	return table.concat(said, " ")
end

-- A spoken form split for saying, as the daemon splits it (voice.Parts;
-- the table internal/voice/testdata/spoken_parts.json holds both to it):
-- each part its longest run of whole sentences, else words, else whole
-- characters, within PART_CHARS bytes. Nothing is dropped. A form of more
-- than one part is asked for part by part, as "<id>#part=N".
function M.spoken_parts(s: string): { string }
	local out: { string } = {}
	while #s > PART_CHARS do
		local cut = string.sub(s, 1, PART_CHARS + 1)
		local head = string.match(cut, "^(.*[%.%?!]) ")
		if head == nil or #head < 2 then
			head = string.match(cut, "^(.*) ")
		end
		if head ~= nil and head ~= "" then
			s = string.sub(s, #head + 2)
		else
			local n = PART_CHARS
			while utf8.len(string.sub(s, 1, n)) == nil do
				n -= 1
			end
			head = string.sub(s, 1, n)
			s = string.sub(s, n + 1)
		end
		table.insert(out, head)
	end
	if s ~= "" or #out == 0 then
		table.insert(out, s)
	end
	return out
end
local PART_SUFFIX = "#part="

local consider: (c: any) -> ()

-- How long after the device stops speaking hands-free listens again: at
-- once where the microphone hears through the device's own voice.
local function after_speech(): number
	return if duplex() then 0 else AFTER_SPEECH
end

-- How long hands-free waits before it listens again, since V.quiet_at: after
-- the device spoke (after_speech), or after a turn of the owner's was sent
-- (V.quiet_wait, reopen).
local function quiet_wait(): number
	return V.quiet_wait or after_speech()
end

-- Hands-free: the listen opens again, once the device has been
-- quiet for a moment (turn.luau: only if it is still the owner's turn, and
-- never over words waiting in the draft). An alert that is due sounds
-- first, or the open microphone would hold it back until it was too late;
-- it is waited for only so long.
--
-- sent: the owner's turn has just been sent, and nothing was said by the
-- device. Then the wait is the same on every host, the sent tone included:
-- an answer that is ready at once (a command the pad took itself, a quick
-- reply) is said first and listening follows it, where a listen opened in
-- that instant would hold the answer back until it had heard two seconds of
-- nothing, and in a noisy room would connect to the recogniser only to be
-- closed for the reply (handsfree_quiet_journey.py, the car).
local function reopen(sent: boolean?, tap: any?)
	V.quiet_at = clock.uptime()
	V.quiet_wait = if sent then AFTER_SPEECH else nil
	-- A reply just finished: the owner may answer it at once, so the
	-- host's dictation credential is made ready now if it is not
	-- (prepare_direct, below).
	if V.prepared and host.prepare_listen then
		host.prepare_listen(true)
	end
	local epoch = turn.epoch()
	local wait = quiet_wait()
	local latest = V.quiet_at + wait + soundturn.LATE
	local function open()
		if not (S.chat and V.phase == "idle") then return end
		-- (After the device's own voice, with the one microphone, an alert
		-- sounds over it: nothing to wait for.)
		if wait > 0 and soundturn.busy() and clock.uptime() < latest then
			later(0.3, open)
			return
		end
		-- tap: the chat whose tapped microphone was closed for the reply: its
		-- listen begins again as a tap would begin it.
		turn.dispatch({ type = "open", epoch = epoch, tap = tap ~= nil and tap == S.chat or nil })
	end
	later(wait, open)
end

local function hands_free_limit(): number
	if V.owner_call then return 0 end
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
-- The one test of "that was Jevons, not the owner": how much of what was
-- heard is words of a reply's spoken form.
local function share_of(said: { string }, text: string): number
	local theirs = tokens(M.spoken_form(text))
	if #theirs == 0 or #said == 0 then
		return 0
	end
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
	return shared / #said
end

local function echo(c: any, heard: string): boolean
	local said = tokens(heard)
	if #said < ECHO_MIN_WORDS then
		return false
	end
	local seen = 0
	for i = #c.messages, 1, -1 do
		local m = c.messages[i]
		if m.from == "agent" then
			seen += 1
			if seen > ECHO_REPLIES then
				break
			end
			if share_of(said, tostring(m.text or "")) >= ECHO_SHARE then
				return true
			end
		end
	end
	return false
end

-- Whether what was heard is nothing a person meant: no letters or
-- digits at all, or only the sounds a recogniser writes for a breath or a
-- cough (phrase.luau).
local function noise(heard: string): boolean
	return phrase.noise(heard)
end

-- Whether replies on this pad come from the daemon's chosen service.
-- The owner chooses the service and its voice on the Mac; a pad's only
-- choice is its own: this device's voice, or the hosted one as set.
-- Until the owner chooses on this pad, it takes the hosted voice
-- whenever the daemon has one to use, and its own otherwise; a choice
-- made in the settings ("device" or "hosted") always wins.
-- The owner's choice of voice on this pad ("device", "hosted" or none):
-- read in one place.
function chosen_source(): string?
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
local function hosted_refused(expert: boolean): string?
	if not expert and chosen_source() == "device" then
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
-- recognition provider, by the host itself, with a credential the Mac issues
-- for that one session. The credential is the host's alone: nothing here asks
-- for it, holds it or can see it. The relay through the Mac stands in when the
-- direct link cannot be made. A spoken reply always comes through the Mac:
-- its provider has no short-lived credential to lend a device.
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

-- A state of the hosted voice the owner needs to know, in the Mac's own
-- sentence (Google's per-minute limit, the month's speech budget spent):
-- shown once until the hosted voice speaks again, so a reply said in the
-- device's voice, or not said, is never left unexplained (the review,
-- 2026-12-22). Which route or voice spoke is still not shown: only the
-- state, as the Mac words it.
local function speech_state(words: string)
	if words == "" or V.speech_told == words then
		return
	end
	V.speech_told = words
	log("hosted voice state shown", { words = words })
	S.show_toast(words, true)
end

-- The Mac's sentence for a stop of the hosted voice the owner should know
-- of, from its status (a stop has back_at, as recognition's does), or nil.
local function hosted_stop(): string?
	local h = V.hosted
	if h ~= nil and h.available ~= true and h.back_at ~= nil and type(h.reason) == "string" then
		return h.reason
	end
	return nil
end

local function hosted_back()
	V.speech_told = nil
	if V.fell_device then
		log("the hosted voice is back", { after = V.fell_device })
		V.fell_device = nil
	end
end

-- A reply this device says in its own voice is said in the Mac's spoken
-- form of it (🎯T160), which this device wishes for in a speech_wish row,
-- keyed by the reply (or its part), and the Mac answers in the chat
-- replica's speech_outcome, keyed the same: the words, or why the reply is
-- not to be read aloud. The answer is looked for when the replica changes
-- (M.on_chat) and on the voice's beats; while the Mac is away there is none
-- to wait for, and one not answered in WORDS_WAIT is a failure. A wish
-- answered goes, and rows older than a day go.
V.wishes = V.wishes or {}
function check_wishes()
	if next(V.wishes) == nil then
		return
	end
	local h: any = host
	for message, w in table.clone(V.wishes) do
		local ok, rows = pcall(h.chat_query, "SELECT text, refused, asked_at FROM speech_outcome WHERE message = ? AND thread_id = ?", { message, w.thread })
		local c = S.chat
		if not ok and c and c.thread_id == w.thread and not c.specialist then
			-- Older services only served the Overseer conversation.
			ok, rows = pcall(h.chat_query, "SELECT text, refused, asked_at FROM speech_outcome WHERE message = ?", { message })
		end
		local row = if ok and type(rows) == "table" then rows[1] else nil
		if row and (tonumber(row.asked_at) or 0) >= w.at then
			V.wishes[message] = nil
			facts.exec("DELETE FROM speech_wish WHERE message = ? AND thread_id = ? AND at = ?", { message, w.thread, w.at })
			if type(row.text) == "string" and row.text ~= "" then
				w.done(row.text, "", "")
			else
				w.done(nil, "the Mac had no spoken form of it: " .. tostring(row.refused), "skipped")
			end
		elseif S.mac_away() then
			V.wishes[message] = nil
			w.done(nil, "its spoken form was not had: the Mac is away", "failed")
		elseif clock.uptime() - w.asked >= WORDS_WAIT then
			V.wishes[message] = nil
			w.done(nil, "its spoken form was not had: the Mac did not answer in " .. tostring(WORDS_WAIT) .. " s", "failed")
		end
	end
end

local function wish_words(thread: string, message: string, done: (text: string?, why: string, outcome: string) -> ())
	local at = clock.wall_ms()
	facts.exec("DELETE FROM speech_wish WHERE at < ?", { at - DAY * 1000 })
	local ok = facts.exec([[INSERT INTO speech_wish (message, thread_id, at) VALUES (?, ?, ?)
		ON CONFLICT(message) DO UPDATE SET thread_id = excluded.thread_id, at = excluded.at]], { message, thread, at })
	if not ok then
		done(nil, "its spoken form could not be asked for", "failed")
		return
	end
	V.wishes[message] = { thread = thread, at = at, asked = clock.uptime(), done = done }
	check_wishes()
end

-- Says words (already plain) in the owner's chosen voice, or in the one
-- named. why names the occasion in the log.
local function say(words: string, why: string, voice: string?, reply: any?, complete: ((said: boolean?) -> ())?)
	if output_muted() or not turn.audio_available() then
		if complete then complete(false) end
		return
	end
	if words == "" then
		-- Nothing to read aloud (the reply has no words to say).
		log("reply not spoken: it has no words to say", { why = why })
		reopen()
		return
	end
	-- The microphone closes before any sound starts, and what was
	-- sounding stops (the rule above).
	close_mic("a voice was about to speak")
	hush()
	local mine = V.said
	-- A reply is said whole, part by part (spoken_parts): each part is one
	-- request, and the next begins when one finishes. A reply the system
	-- stopped is taken up again at the part it stopped in (reply.from).
	local parts = if reply ~= nil then M.spoken_parts(words) else { words }
	local part = if reply ~= nil and type(reply.from) == "number" and reply.from >= 1 and reply.from <= #parts then reply.from else 1
	-- The reply's name as the daemon is asked for it: the part, when there
	-- is more than one.
	local function name(): string
		return if #parts > 1 then reply.message .. PART_SUFFIX .. tostring(part) else reply.message
	end
	-- The reply being said, whose row the voice's end settles.
	if reply ~= nil and type(reply.message) == "string" then
		V.current = { c = reply.c or S.chat, id = reply.message, said = reply.said, thread = reply.thread, position = reply.position, run = reply.run, part = part }
		-- (A host that does not say when a sound is heard is taken to sound
		-- as soon as it is asked: M.sounding.)
		if not S.can("playback_started") then sounded(V.current, true) end
	end
	-- A reply being said shows as "speaking". A voice being tried from
	-- the settings does not: nothing on the sheet changes while it
	-- sounds, so the list the owner is working down stays where it is
	-- (an Android host rebuilds the sheet, and loses the list's place,
	-- when its tree changes shape).
	local trying = reply == nil
	local expert = reply ~= nil and reply.c ~= nil and reply.c.specialist ~= nil
	local hosted_only = expert or chosen_source() == "hosted"
	if trying then
		V.trying = true
	else
		set_phase("speaking")
	end
	-- How it ended, for the reply's row (ended_reply): spoken unless
	-- said otherwise. Only the system's doing gets here: the owner's own
	-- stop bumps V.said before the host answers.
	local run_part: () -> ()
	local function ended(outcome: string?, because: string?)
		if V.said == mine then
			if not trying and (outcome == nil or outcome == "spoken") and part < #parts then
				part += 1
				if V.current then V.current.part = part end
				prepare()
				run_part()
				return
			end
			V.trying = false
			if trying then
				if complete then complete(outcome == nil or outcome == "spoken") else reopen() end
				return
			end
			local tap = V.tap_over
			ended_reply(outcome or "spoken", because or "")
			set_phase("idle")
			-- What is still owed is said next, oldest first; then, in
			-- hands-free, the microphone (and the owner's tapped one, closed
			-- for these replies, which they had yet to speak into).
			if S.chat then
				consider(S.chat)
			end
			if V.phase == "idle" then
				V.tap_over = nil
				reopen(nil, tap)
			end
		end
	end
	-- A voice whose end the host never reports is taken as failed after
	-- SPEAK_LIMIT: it is tried again as any failure is, then given up,
	-- and the microphone is the owner's again.
	local tick = 0
	local function watch()
		if trying and not complete then return end
		tick += 1
		local this = tick
		host.after(SPEAK_LIMIT, function()
			if V.said ~= mine or (V.phase ~= "speaking" and not V.trying) or tick ~= this then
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
	function run_part()
		watch()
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
				host.speak(named({ text = text, voice = if type(chosen) == "string" and chosen ~= "" then chosen else nil }), function(res: any)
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
			wish_words(reply.thread, name(), function(text: string?, why: string, outcome: string)
				if V.said ~= mine then
					return -- stopped while the Mac was answering
				end
				if text then
					speak(text)
				else
					unsaid(why, outcome)
				end
			end)
		end
		-- The hosted voice speaks only a reply, which the daemon is told by
		-- name: its thread and the item's id. Anything else (a voice being
		-- tried, a reply with no id) is said by the device.
		local refused: string? = if reply == nil then "not_a_reply"
			elseif voice ~= nil then "voice_named"
			elseif not (type(reply.thread) == "string" and type(reply.message) == "string") then "no_reply_id"
			else hosted_refused(expert)
		local hosted = refused == nil
		log("speaking (" .. why .. ")", {
			chars = #parts[part],
			part = if #parts > 1 then tostring(part) .. "/" .. tostring(#parts) else nil,
			hosted = hosted,
			channel = if hosted then "hosted-relay" else "device",
			wanted = chosen_source() or "default",
			fell_because = refused,
			message = reply and reply.message,
		})
		-- Alerts already due sound first (soundturn.luau); a reply the owner
		-- stopped meanwhile is not begun.
		soundturn.speak(function()
			if V.said ~= mine then return end
			if not hosted then
				if reply and hosted_only and not voice then
					log("reply not spoken: hosted speech is unavailable", { why = why, message = reply.message })
					local stop = hosted_stop()
					if stop or expert then speech_state(stop or "The expert’s voice is unavailable.") end
					ended("failed", "hosted speech is unavailable")
					return
				end
				if reply and refused ~= "pref_device" then
					-- The owner did not choose the device's voice: that it speaks
					-- is a failure, logged; a stop the Mac names (the month's
					-- budget) is shown once until the hosted voice is back.
					fell_to_device(refused or "")
					local stop = hosted_stop()
					if stop then speech_state(stop) end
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
				if hosted_only then
					if expert and not V.speech_told then speech_state("The expert’s voice is unavailable. " .. reason) end
					ended("failed", reason)
					return
				end
				fell_to_device(reason)
				log("speaking (" .. why .. ")", { chars = #parts[part], hosted = false, channel = "device", fell_because = "hosted_failed:" .. reason, message = reply.message })
				device()
			end
			-- The daemon takes no text from a pad: it reads the reply's first
			-- paragraph from the thread itself and returns an inline clip.
			local body = { thread = reply.thread, message = name() }
			local voice_name = if expert then M.expert_voice_name(reply.thread) else V.hosted and V.hosted.name
			local asked = clock.uptime()
			local function elapsed(): number
				return math.floor((clock.uptime() - asked) * 1000)
			end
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
					elseif type(res) == "table" and type(res.reason) == "string" and res.reason ~= "" then
						-- A state the owner needs (Google's per-minute limit,
						-- the month's budget): shown in the Mac's words, and
						-- carried as the reason.
						speech_state(res.reason)
						clip_failed(res.reason)
					else
						clip_failed("service unavailable")
					end
					return
				end
				host.play_audio(named({ data = res.data, mime = "audio/mpeg", filename = "reply.mp3" }), function(played: any)
					local r = if type(played) == "table" then played else {}
					if r.error then
						clip_failed("the clip could not be played: " .. tostring(r.error))
						return
					end
					hosted_back()
					log("spoke: " .. (if r.stopped then "stopped" else "finished"), { why = why, voice = voice_name, hosted = true, ms = elapsed() })
					if r.stopped then ended("interrupted", "interrupted by the system") else ended() end
				end)
			end)
		end)
	end
	run_part()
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
-- the host's own words for what failed, for the service's log. route: the
-- way the words went when it failed, "direct" or "relay", for a dictation
-- that never had first words to be timed by (its row's route is the
-- first words' otherwise).
local PROBLEM_MAX = 200

-- What the recogniser wrote for the dictation under way, onto its row
-- (facts.luau, dictation.raw): the evidence every later change to these
-- words is read against, so nothing that rewrites them (the noise clip,
-- the owner's corrections, tidying) is the last to have seen them. V.raw
-- is the newest words of the listen, {id, text, final, spans, doubts}, as
-- they came once other voices were left out and before anything else. It
-- is written when the listen ends, however it ends, and again if its final
-- words come after that. Never logged, and never sent anywhere: the row is
-- read by the service on the owner's Mac alone (dictationevidence.go).
local RAW_MAX = 8000
local TOKENS_MAX = 16000
local RAW_KEPT_MS = 72 * 60 * 60 * 1000
local function rec_model(): string
	local r = V.rec
	local provider = if r and type(r.provider) == "string" then r.provider else ""
	local model = if r and type(r.model) == "string" then r.model else ""
	return trim(provider .. " " .. model)
end
-- A string as JSON writes it.
local function json_text(text: string): string
	local escaped = string.gsub(text, '[%c"\\]', function(ch: string): string
		if ch == '"' or ch == "\\" then
			return "\\" .. ch
		end
		return string.format("\\u%04x", string.byte(ch))
	end)
	return '"' .. escaped .. '"'
end
local function keep_raw()
	local r = V.raw
	if not r or r.kept == r.final or (r.kept ~= nil and not r.final) then
		return
	end
	r.kept = r.final
	if r.text == "" or #r.text > RAW_MAX then
		return
	end
	-- The owner's spans of speech, with their times, and the doubted words.
	local tokens: string? = nil
	local spans: { string } = {}
	if type(r.spans) == "table" then
		local mine = if r.all then nil else owner.judge(r.spans)
		for i, s in r.spans do
			if (mine == nil or mine[i]) and type(s) == "table" and type(s.text) == "string" then
				table.insert(spans, string.format("[%s,%d,%d]", json_text(s.text),
					if type(s.from) == "number" then math.floor(s.from) else -1, if type(s.to) == "number" then math.floor(s.to) else -1))
			end
		end
	end
	local doubts: { string } = {}
	for _, word in (if type(r.doubts) == "table" then r.doubts else {}) :: { any } do
		if type(word) == "string" then table.insert(doubts, json_text(word)) end
	end
	if #spans > 0 or #doubts > 0 then
		local text = '{"spans":[' .. table.concat(spans, ",") .. '],"doubts":[' .. table.concat(doubts, ",") .. "]}"
		tokens = if #text <= TOKENS_MAX then text else nil
	end
	-- (No nil among the values: a list stops at one.)
	facts.exec("UPDATE dictation SET raw = ?, raw_final = ?, tokens = NULLIF(?, ''), model = NULLIF(?, '') WHERE id = ?",
		{ r.text, if r.final then 1 else 0, tokens or "", rec_model(), r.id })
end

local function dictation_ended(outcome: string, problem: string?, route: string?)
	local d = V.dictation
	if not d then
		return
	end
	V.dictation = nil
	if V.raw and V.raw.id == d.id then keep_raw() end
	facts.exec("UPDATE dictation SET ended_at = ?, outcome = ?, problem = NULLIF(?, ''), route = COALESCE(route, NULLIF(?, '')) WHERE id = ? AND outcome = 'listening'",
		{ facts.now_ms(), outcome, string.sub(problem or "", 1, PROBLEM_MAX), route or "", d.id })
end

-- Asks the host to listen (turn.luau's "hear"): by the daemon's hosted
-- recogniser when the turn is a hosted one, else by the device's.
local function hear(hosted: boolean, wait: boolean, carry: boolean)
	-- A listen the owner begins stops whatever is sounding. One hands-free
	-- opens for itself over the one microphone does not: an alert plays on.
	if not (wait and duplex()) then soundturn.record() end
	-- preroll_ms: the owner was already speaking when this listen was asked
	-- for (over a reply, or as one ended): what the microphone heard just
	-- before is sent first.
	local pre = V.preroll
	V.preroll = nil
	local preroll: number? = if pre and clock.uptime() - pre.at < PREROLL_FRESH then pre.ms else nil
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
		-- Its id outlives the row's end: a final after a stop is still its own (owner.luau).
		V.listen_id = id
		V.raw = nil
		-- The words of dictations past leave the device; their rows stay.
		facts.exec("UPDATE dictation SET raw = NULL, composed = NULL, tokens = NULL WHERE started_at < ? AND (raw IS NOT NULL OR composed IS NOT NULL)",
			{ facts.now_ms() - RAW_KEPT_MS })
		facts.exec("INSERT INTO dictation (id, thread_id, started_at, outcome) VALUES (?, ?, ?, 'listening') ON CONFLICT(id) DO NOTHING",
			{ id, thread or "", facts.now_ms() })
		host.listen({
			hosted = true,
			direct = if direct then true else nil,
			session = if direct then id else nil,
			preroll_ms = preroll,
			wait = if wait then true else nil,
			-- carry: the owner was still speaking as the pause ended the last
			-- listen. What the microphone heard since then is sent first.
			carry = if carry then true else nil,
			-- mend: a relay that goes mid-listen (the service restarting) is
			-- dialled again with the audio kept, and its words go on; turn.luau
			-- holds the pause meanwhile (on_speech mending).
			mend = true,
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
	-- (The device's own listen is no hosted dictation: it has no row.)
	V.listen_id, V.raw = nil, nil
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

-- A correction with a `when` list applies only in its context, for a word
-- that is a mishearing of a name in one place and a word in its own right
-- in another (Astro for Astra, and the web framework Astro). Each clause
-- names the word before the heard words (`after`), the word after them
-- (`before`), or both, which must then both match; one clause that holds is
-- enough. An item matches a whole word, case ignored; "#" in an item is a
-- number, so "#.#" is a version like 6.3 and "gpt-#.#" is GPT-6.3. The word
-- must follow its neighbour after spaces and nothing else: punctuation
-- between them ends the context. A clause that names neither side never
-- applies.
local MAX_CONTEXT_CLAUSES = 16
local MAX_CONTEXT_ITEMS = 32
local MAX_CONTEXT_ITEM = 40

local function context_pattern(item: string): string
	local out = {}
	for i = 1, #item do
		local c = string.sub(item, i, i)
		if c == "#" then
			table.insert(out, "%d+")
		elseif string.find(c, "^%w$") then
			table.insert(out, c)
		else
			table.insert(out, "%" .. c)
		end
	end
	return "^" .. table.concat(out) .. "$"
end

local function context_side(items: any, token: string?): boolean
	if items == nil then
		return true
	end
	if type(items) ~= "table" or token == nil then
		return false
	end
	for i, item in items do
		if i > MAX_CONTEXT_ITEMS then
			break
		end
		if type(item) == "string" and item ~= "" and #item <= MAX_CONTEXT_ITEM
			and string.find(token, context_pattern(string.lower(item))) then
			return true
		end
	end
	return false
end

-- The word before text[first..], when only spaces lie between them.
local function word_before(lower: string, first: number): string?
	local gap = string.match(string.sub(lower, 1, first - 1), "(%s+)$")
	if gap == nil then
		return nil
	end
	return string.match(string.sub(lower, 1, first - 1 - #gap), "(%S+)$")
end

-- The word after text[..last], when only spaces lie between them. Its own
-- closing punctuation is not part of it ("6.3." is the number 6.3).
local function word_after(lower: string, last: number): string?
	local word = string.match(string.sub(lower, last + 1), "^%s+(%S+)")
	if word == nil then
		return nil
	end
	local bare = string.gsub(word, "[%.,;:!?]+$", "")
	return bare
end

local function in_context(when: any, lower: string, first: number, last: number): boolean
	if when == nil then
		return true
	end
	if type(when) ~= "table" then
		return false
	end
	for i, clause in when do
		if i > MAX_CONTEXT_CLAUSES then
			break
		end
		if type(clause) == "table" and (clause.after ~= nil or clause.before ~= nil)
			and context_side(clause.after, if clause.after ~= nil then word_before(lower, first) else nil)
			and context_side(clause.before, if clause.before ~= nil then word_after(lower, last) else nil) then
			return true
		end
	end
	return false
end

-- The words heard, with the owner's corrections (the service's
-- recognition-replacements.json, in its recognition capability row): each way a
-- recogniser writes a name wrongly, and how it is written. Whole words
-- and phrases only, case ignored, the longest first, for every
-- recogniser's words, hosted, direct or on the device. A correction with
-- a `when` list applies only in that context (in_context).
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
					table.insert(fixes, { string.lower(heard), r.written, r.when })
				end
			end
		end
	end
	table.sort(fixes, function(a, b)
		return #a[1] > #b[1]
	end)
	for _, fix in fixes do
		local heard, written, when = fix[1], fix[2], fix[3]
		local lower = string.lower(text)
		local out, at = {}, 1
		while true do
			local first, last = string.find(lower, heard, at, true)
			if not first then
				break
			end
			local before = if first > 1 then string.sub(lower, first - 1, first - 1) else ""
			local after = string.sub(lower, last + 1, last + 1)
			if string.find(before, "^%w") or string.find(after, "^%w") or not in_context(when, lower, first, last) then
				-- Part of a longer word, or out of its context: left as it is.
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

-- Words left out of this dictation as another voice's (owner.luau):
-- {id, left, whole, kept, spans}. The hint under the draft says so, and a
-- tap puts them back (put_back).
local function others_seen(ev: any, left: { string }?, whole: string?)
	local id = V.listen_id or ""
	if left == nil then
		-- The latest words of this dictation have none left out.
		if V.others and V.others.id == id and type(ev.spans) == "table" and V.others.live then
			V.others = nil
		end
		return
	end
	local o = V.others
	if not o or o.id ~= id or #o.left ~= #left then
		local hz: { number } = {}
		for _, s in ev.spans do
			if type(s) == "table" and type(s.hz) == "number" then table.insert(hz, math.floor(s.hz)) end
		end
		-- Never the words: how many spans, the pitch heard and the line.
		log("owner: words in another voice left out", {
			spans = #left, of = #ev.spans, hz = table.concat(hz, " "), line = math.floor(owner.line()),
			owner_hz = math.floor(owner.profile().hz),
		})
	end
	local spans: { any } = {}
	local verdicts = owner.judge(ev.spans)
	for i, s in ev.spans do
		if not verdicts[i] then table.insert(spans, s) end
	end
	V.others = { id = id, left = left, whole = whole or "", kept = "", spans = spans, live = ev.final ~= true }
end

-- The owner tapped the hint: the words left out were theirs. They go back
-- where they were said when the draft still holds this dictation's words
-- as they came, else at its end; while the dictation is still listening,
-- nothing more of it is left out. Either way the voice they were said in is
-- learnt as the owner's (owner.learn).
local function put_back(c: any)
	local o = V.others
	V.others = nil
	if not o then return end
	owner.learn(o.id, o.spans, true)
	log("owner: the owner put back words left out as another voice", { spans = #o.left })
	if V.listen_id == o.id and V.phase == "listening" then
		V.keep_all = o.id
		return
	end
	local draft: string = c.draft or ""
	local at = if o.kept ~= "" then string.find(draft, o.kept, 1, true) else nil
	local text
	if at then
		-- (The last time it appears: the dictation's words come after what was before them.)
		local last = at
		while true do
			local more = string.find(draft, o.kept, last + 1, true)
			if not more then break end
			last = more
		end
		text = string.sub(draft, 1, last - 1) .. o.whole .. string.sub(draft, last + #o.kept)
	else
		text = join(draft, table.concat(o.left, " "))
	end
	turn.dispatch({ type = "edit", text = text })
end

-- The hint under the draft when words were left out as another voice's.
local OTHERS_SHOWN = 60
local function others_hint(c: any): string?
	local o = V.others
	if not o or #o.left == 0 or (trim(c.draft or "") == "" and V.phase ~= "listening") then return nil end
	local said = table.concat(o.left, " … ")
	if #said > OTHERS_SHOWN then said = string.sub(said, 1, OTHERS_SHOWN) .. "…" end
	return "Left out another voice: “" .. said .. "” · tap to keep"
end

-- The line under the status when words were left out as another voice's
-- (chat.luau puts it there): muted, only then, and a tap puts them back.
-- It is not the status line, whose tap stops a listen.
function M.others(c: any): any?
	local hint = if c then others_hint(c) else nil
	if not hint then return nil end
	return {
		type = "button",
		id = "voice.others",
		style = "plain",
		max_width = "infinity",
		frame_align = "leading",
		padding = { 0, 16 },
		content = {
			type = "text", id = "voiceOthers", text = hint, font = "caption", color = "secondary",
			lines = 2, max_width = "infinity", align = "leading",
		},
	}
end

-- The line under the status when tidying changed the draft (phrase.tidy,
-- turn.tidied): what it did, in the owner's words, and a tap puts every
-- change back. Only then, and only while what it changed still stands: a
-- dictation nothing was done to shows nothing.
local function tidied_hint(changes: { any }): string
	if #changes == 1 then
		local was, now = tostring(changes[1].was), tostring(changes[1].now)
		if now == "" then
			return "Took out “" .. was .. "” · tap to undo"
		end
		return "Wrote “" .. now .. "” for “" .. was .. "” · tap to undo"
	end
	return "Tidied " .. tostring(#changes) .. " places · tap to undo"
end
function M.tidied(c: any): any?
	-- In the car there is no useful tap. The undo is still there when
	-- looking at the draft later, as long as the edited words stand.
	if S.in_car then return nil end
	local changes = if c then turn.tidied(c) else nil
	if not changes then return nil end
	return {
		type = "button",
		id = "voice.tidied",
		style = "plain",
		max_width = "infinity",
		frame_align = "leading",
		padding = { 0, 16 },
		content = {
			type = "text", id = "voiceTidied", text = tidied_hint(changes), font = "caption", color = "secondary",
			lines = 2, max_width = "infinity", align = "leading",
		},
	}
end

-- Speech from the host: words so far, a session's final words (with
-- whether the recogniser confirmed them), or a failure.
function M.on_speech(ev: any)
	if type(ev) == "table" and ev.started == true then
		-- A new listen: what an earlier one left out is no longer under the draft.
		if V.others and V.others.live == false then V.others = nil end
		V.keep_all = nil
	end
	local listen_id = V.listen_id
	if type(ev) == "table" and type(ev.text) == "string" and not (listen_id and V.keep_all == listen_id) then
		-- Only the owner's words go on (owner.luau): another voice in the
		-- room never reaches the draft, the pause, the quiet limit or a
		-- command. What was left out is shown under the draft, to put back.
		-- First: the spans spell the recogniser's text as written.
		local left, whole = owner.filter(ev)
		others_seen(ev, left, if whole then corrected(phrase.clip(whole)) else nil)
		if ev.final == true and listen_id and type(ev.spans) == "table" then
			-- The dictation's final words: the owner's voice in them is learnt.
			owner.learn(listen_id, ev.spans)
		end
	end
	if type(ev) == "table" and type(ev.text) == "string" and listen_id then
		-- The words as the recogniser wrote them, before anything below
		-- rewrites them (keep_raw). The newest of the listen stand; once its
		-- final words are in, nothing later takes their place.
		if not (V.raw and V.raw.id == listen_id and V.raw.final) then
			V.raw = {
				id = listen_id, text = trim(ev.text), final = ev.final == true, kept = if V.raw and V.raw.id == listen_id then V.raw.kept else nil,
				spans = if type(ev.spans) == "table" then ev.spans else nil, doubts = if type(ev.doubts) == "table" then ev.doubts else nil,
				all = V.keep_all == listen_id,
			}
		end
		-- (turn.luau names the dictation by it: composed, dictation_message.)
		ev.listen = listen_id
	end
	if type(ev) == "table" and type(ev.text) == "string" then
		-- A cough is no word: what a recogniser wrote for one, and for any
		-- other sound that is not speech, never reaches the turn, the draft
		-- or the countdown (phrase.clip). Everything below sees the words only.
		ev.text = phrase.clip(ev.text)
		if type(ev.doubts) == "table" then
			local kept: { any } = {}
			for _, w in ev.doubts do
				if type(w) ~= "string" or phrase.clip(w) ~= "" then table.insert(kept, w) end
			end
			ev.doubts = if #kept > 0 then kept else nil
		end
	end
	if type(ev) == "table" and ev.started == true and type(ev.preroll_ms) == "number" then
		-- How much of what the microphone heard before it this listen sent
		-- first: the owner's first words are in it, or nothing was.
		log("barge-in: the listen began with what the microphone had heard", { ms = ev.preroll_ms })
	end
	if V.barged and type(ev) == "table" and type(ev.text) == "string" then echoes(ev.text) end
	if type(ev) == "table" and type(ev.text) == "string" then
		if not S.mac_unreachable and trim(ev.text) ~= "" then V.warned = nil end
		-- A word from the recogniser is the owner speaking.
		if trim(ev.text) ~= "" then heard_speaking() end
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
	if c and type(ev) == "table" and ev.error == "denied" and c.turn == nil and V.capture == nil then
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
			dictation_ended("failed", tostring(ev.error), if ev.engine == "direct" then "direct" else "relay")
		elseif ev.final == true then
			dictation_ended("stopped")
			-- (Final words that came after the row was closed are still its own.)
			if V.raw and V.raw.id == listen_id then keep_raw() end
		end
	end
	if V.others and type(ev) == "table" and type(ev.text) == "string" then
		V.others.kept = ev.text
	end
	if V.capture and type(ev) == "table" then
		call_capture(ev)
		return
	end
	turn.dispatch({ type = "speech", ev = ev })
	-- (The first words make this a dictation the other pad holds replies on.)
	M.report_dictation()
end

-- The host sends one level per 100 ms, the square root of RMS.
-- Whether the open microphone has just heard what may be the owner
-- beginning to speak (VOICE_OVER above).
local function voice_heard(): boolean
	local e = V.ear
	if V.phase ~= "listening" or not e or not e.voiced then return false end
	local now = clock.uptime()
	return now - e.voiced < QUIET_BEFORE_SPEECH and now - e.since < NOISE_AFTER
end

-- Whether the microphone of the turn is open, as the host says it: a
-- listen asked for is not one that hears. A host that does not say is taken
-- to listen as soon as it was asked.
local function capturing(t: any): boolean
	if not S.can("speech_started") or t == nil or t.open then return true end
	if not t.started then return false end
	return t.shut_at ~= nil and clock.uptime() - t.shut_at < REOPENING
end

function M.on_level(ev: any)
	if type(ev) ~= "table" or type(ev.level) ~= "number" then return end
	local now = clock.uptime()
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
			-- A sound that goes on with no word is a noise, not the owner
			-- (NOISE_AFTER): it does not keep the screen on.
			if now - e.since < NOISE_AFTER then heard_speaking() end
		end
	end
	-- Sound never extends the pause before a turn is sent: a cough, a
	-- door, a breath is loud and is no word (the owner, 2026-12-23). Only
	-- words the recogniser writes start the pause again (turn.luau). If the
	-- owner does speak again as the pause runs out, the stop's final brings
	-- the words and the turn goes on (turn.luau, "the owner spoke again").
end

-- A NULL in a fact's arguments (NULLIF(?, -1)): positions are never
-- negative.
-- Which reply is spoken: the newest message wins.
--
-- The replies owed aloud are the finished replies of the agent after the
-- owner's latest message (sent from any pad, as the replica has it; a
-- command the pad took itself is no message, acknowledge.luau), and after
-- this device's first read of the conversation (upto), when that message
-- asked for voice (owner_message.speaker, as the agent was told) or this
-- device speaks everything (the speaker latch, hands-free). They are said
-- oldest first, up to the car's cap. A new message makes every reply
-- before it not owed, so one being said stops because it is no longer owed
-- (2026-12-22, 0b8bcdcec patched one case of this over the obligations
-- ledger it replaces), except a reply that finished after the owner began
-- composing that message: they were mid-sentence, dictating or typing, and
-- could not have heard it, so it is still owed and is said after the send,
-- in order, before any reply to the new message (the owner, 2026-12-17:
-- queue replies up rather than drop them). Where composing began is the
-- draft's (thread_draft.began_over, began_run: the highest position on the
-- page and the run then going), kept on the message it becomes
-- (owner_message), so a reply is overtaken by a message when it is before
-- it and at or below that place in a run that had finished by then. That
-- place is below every reply still owed of which nothing had ever sounded
-- (turn.env.began): being on the page is not being heard, and what the
-- owner could not have heard is said after their send, not dropped by it.
--
-- Nothing is queued and nothing is owed in storage. reply_voice keeps one
-- end per reply, by its id: spoken (with what was said, so an amended reply
-- is said again) or skipped, with why (logged, never shown: the owner,
-- 2026-12-18). A reply with no row is not yet decided, so a restart or a
-- hot swap says what was due and never says a reply twice. The owner's own
-- asks ("repeat", the sound given back, a barge-in that was the reply's
-- own echo) are held in memory, V.again, until the next message.
local SPOKEN, SKIPPED = "spoken", "skipped"
local STOPPED_REPLY = "the owner stopped it"
local OVERTAKEN_REPLY = "the owner sent a message after it"
local NOT_ASKED = "not asked for aloud"
local MUTED_REPLY = "the pad was muted"
local MS = 1000
-- A reply the voice failed on, or the system stopped, is tried once more,
-- HOLD seconds on: a call is not talked into, and one stopped again and
-- again is not read from its start for ever.
local TRIES = 2
local HOLD = 5
-- How long a reply's row is kept.
local KEEP_MS = 7 * 24 * 3600 * MS

-- What this chat decided in one conversation, in memory: the attention row
-- (attn), the tries of a failing voice, each reply's end as written here
-- (ended: it stands over a row that could not be written), whether a reply
-- is awaited (waiting), the turn a mute silenced (silent), and the position
-- of the newest message sent from here that the replica may not have yet
-- (sent_over). Keyed by thread: nothing decided for one conversation is
-- applied to another.
local function memo(c: any, thread: string?): any
	local st = state(c)
	local key = thread or (if type(c.thread_id) == "string" then c.thread_id else "")
	st.threads = st.threads or {}
	local m = st.threads[key]
	if m == nil then
		m = { tries = {}, ended = {} }
		st.threads[key] = m
	end
	return m
end

-- This device's attention to a conversation (facts.luau, voice_thread),
-- kept so that it outlives a switch of conversation and a restart:
--   upto     replies at or before it are not this device's to decide:
--            what the thread held when this device first read it is
--            not a reply to anything said here
--   speaker  the manual latch, written by the speaker control
-- (Its await_* and hands_free_after columns are an earlier bundle's.)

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
			local rows = facts.query("SELECT upto, speaker FROM voice_thread WHERE thread_id = ?", { c.thread_id })
			if rows == nil and not facts.unsupported() then
				return nil
			end
			row = if rows then rows[1] else nil
		end
		if row then
			m.attn = { upto = tonumber(row.upto) or c.next, speaker = row.speaker == 1 }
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
			m.attn = { upto = upto, speaker = false }
		end
	end
	return m.attn
end

-- This is the only write to the manual latch. The speaker control calls
-- it directly.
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

function sounded(cur: any, mark: boolean?): boolean
	if cur == nil or cur.c == nil or type(cur.id) ~= "string" then return false end
	local mo = memo(cur.c, cur.thread)
	mo.sounded = mo.sounded or {}
	if mark then mo.sounded[cur.id] = true end
	return mo.sounded[cur.id] == true
end

local function hands_free_speaks(c: any): boolean
	return state(c).sticky == true and not memo(c).speaker_muted
end

-- Whether a reply is on its way to being said: one is being said or owed,
-- or the owner's latest message asked for one that has not come yet.
local function reply_waiting(c: any, st: any): boolean
	return memo(c).waiting == true or V.phase == "speaking" or (st.queued or 0) > 0
end

-- Names the words that were said (a reply's spoken form), so an amendment
-- to them can be told from one below them.
local function fingerprint(text: string): string
	local h = 5381
	for i = 1, #text do
		h = bit32.band(h * 33 + string.byte(text, i), 0xFFFFFFFF)
	end
	return string.format("%d:%08x", #text, h)
end

-- Keep the Overseer's existing keys and the device table's additive schema.
local function verdict_key(c: any, thread: string, id: string): string
	if c.overseer_id and thread ~= c.overseer_id then
		return "specialist " .. tostring(#thread) .. ":" .. thread .. id
	end
	return id
end

-- The end of each of these replies, by id ({message_id, state, why, said}),
-- or nil while the device's facts cannot be read.
local function ends(c: any, ids: { string }): { [string]: any }?
	local out: { [string]: any } = {}
	-- This device's own word in memory stands over a row it could not
	-- write (or a host with no store), so nothing is said in a loop.
	local mine = memo(c).ended
	for _, id in ids do
		out[id] = mine[id]
	end
	if type(c.thread_id) ~= "string" or #ids == 0 or facts.unsupported() then
		return out
	end
	local marks: { string } = {}
	local args = { c.thread_id }
	local id_by_key: { [string]: string } = {}
	for _, id in ids do
		local key = verdict_key(c, c.thread_id, id)
		table.insert(marks, "?")
		table.insert(args, key)
		id_by_key[key] = id
	end
	local rows = facts.query("SELECT message_id, state, why, said FROM reply_voice WHERE thread_id = ? AND message_id IN ("
		.. table.concat(marks, ", ") .. ")", args)
	if rows == nil then
		return nil
	end
	for _, r in rows do
		local id = id_by_key[r.message_id]
		if id then
			local m = mine[id]
			out[id] = if m then { state = m.state, why = m.why, said = if m.said ~= "" then m.said else r.said } else r
		end
	end
	return out
end

-- Writes a reply's end (and the log line saying it). extra: {position,
-- said, thread}: thread is the reply's conversation when it is not the one
-- shown (a reply being said when the conversation changed).
local function finish(c: any, id: string, s: string, why: string, extra: any?)
	local thread = if extra and type(extra.thread) == "string" then extra.thread else c.thread_id
	local mo = memo(c, thread)
	if mo.from then mo.from[id] = nil end
	local ended = mo.ended
	ended[id] = { state = s, why = why, said = if extra and extra.said then extra.said elseif ended[id] then ended[id].said else "" }
	if type(thread) == "string" and not facts.unsupported() then
		local now = facts.now_ms()
		local ok, err = facts.exec([[INSERT INTO reply_voice (message_id, thread_id, state, why, due_at, at, position, said)
			VALUES (?, ?, ?, ?, ?, ?, NULLIF(?, -1), ?)
			ON CONFLICT(message_id) DO UPDATE SET thread_id = excluded.thread_id, state = excluded.state, why = excluded.why, at = excluded.at,
				said = CASE WHEN excluded.said = '' AND reply_voice.thread_id = excluded.thread_id THEN reply_voice.said ELSE excluded.said END]],
			{ verdict_key(c, thread, id), thread, s, why, now, now, if extra and extra.position then extra.position else -1, if extra and extra.said then extra.said else "" })
		if not ok and facts.ready() then
			log("reply end not kept: " .. tostring(err), { message = id })
		end
	end
	if s == SKIPPED then
		log("reply not spoken: " .. why, { message = id })
	end
end

-- The row this device keeps of a message of the owner's on the page
-- (owner_message: whether it asked for voice, where composing it began):
-- nil when none is known (another pad's message), false while this
-- device's facts cannot be read.
local function message_row(c: any, latest: any): any
	if type(c.thread_id) ~= "string" or facts.unsupported() then
		return nil
	end
	local id: string? = nil
	if type(latest.message_id) == "string" and latest.message_id ~= "" then
		for _, row in compose.sent(c.thread_id) do
			if row.message_id == latest.message_id then
				id = row.id
				break
			end
		end
	end
	id = id or turn.name_of(latest)
	if id == nil then
		return nil
	end
	local rows = facts.query("SELECT spoken, speaker, voice_cancelled, began_over, began_run FROM owner_message WHERE id = ?", { id })
	if rows == nil then
		return false
	end
	return rows[1]
end

-- Whether a reply before the owner's latest message is still owed: it
-- landed after they began composing that message (began: {over, run}; nil
-- when the message was not composed here, and every earlier reply is
-- overtaken). Each reply is finished, and said, as it lands, so one that
-- landed before they began was there to be heard, and their send hushes it.
-- (Until 2026-12-23 a run's reply was its last message, said when the run
-- ended, so a run still going when they began was still owed.)
local function still_owed(position: number, _run: any, began: any): boolean
	return began ~= nil and began ~= false and position > began.over
end

-- The replies after the owner's latest message, oldest first: every
-- message the agent finished, after this device's first read, each said
-- as soon as it is finished, in order. (Until 2026-12-23 only the last of
-- each finished run was: a run that answered the owner and then, in the
-- same run, a worker's report said only the report, and the answer, a
-- story, was dropped with no word of it. A message that is only the agent
-- saying what it does next is said too: something said that need not have
-- been is heard, and hushed; something dropped is never known.) Also: the position
-- the owner's latest message has (or the place one sent from here will
-- have, before the replica has it: sent_over), that message, every
-- reply of the agent's on the page, by id, and where the owner began
-- composing that message (still_owed).
local function replies(c: any, a: any): ({ any }, number, any?, { [string]: any }, any, { any })
	local latest: any = nil
	local by_id: { [string]: any } = {}
	local owners: { any } = {}
	for _, m in c.messages do
		if m.from == "owner" and type(m.position) == "number" and string.sub(tostring(m.id), 1, 4) ~= "cmd:" then
			table.insert(owners, m)
			if latest == nil or m.position > latest.position then
				latest = m
			end
		elseif m.from == "agent" and type(m.id) == "string" and type(m.position) == "number" then
			by_id[m.id] = m
		end
	end
	local mo = memo(c)
	if mo.sent_over and latest and latest.position > mo.sent_over then
		mo.sent_over = nil -- the replica has it
	end
	local after = math.max(if latest then latest.position else -math.huge, mo.sent_over or -math.huge)
	-- Whether a reply at this place (and run) is still owed against every
	-- message of the owner's after it: each overtakes it unless it landed
	-- after they began composing that message (still_owed). Where they
	-- began is kept on this device's own messages; another pad's, a tapped
	-- answer, overtake every reply before them. A message's is read once.
	local bounds: { any } = {}
	local unreadable = false
	mo.began_of = mo.began_of or {}
	for _, o in owners do
		if o.position > a.upto then
			local b = mo.began_of[o.id]
			if b == nil then
				local row = message_row(c, o)
				if row == false then
					unreadable = true
				elseif row ~= nil then
					b = if row.began_over ~= nil then { over = row.began_over, run = row.began_run or "" } else false
					mo.began_of[o.id] = b
				elseif type(o.message_id) == "string" and o.message_id ~= "" then
					mo.began_of[o.id] = false -- landed, and not this device's
				end
			end
			table.insert(bounds, { position = o.position, began = b or nil })
		end
	end
	if mo.sent_over then
		table.insert(bounds, { position = math.huge, began = if mo.sent_began ~= nil then { over = mo.sent_began, run = mo.sent_run or "" } else nil })
	end
	local function owes(position: number, run: any): boolean
		for _, o in bounds do
			if o.position > position and not still_owed(position, run, o.began) then
				return false
			end
		end
		return true
	end
	local out: { any } = {}
	for _, m in c.messages do
		if by_id[m.id] == m and m.position > a.upto and not m.live and not shown.hidden(m) and owes(m.position, m.run) then
			table.insert(out, m)
		end
	end
	table.sort(out, function(x: any, y: any): boolean
		return x.position < y.position
	end)
	return out, after, latest, by_id, if unreadable then false else owes, owners
end

-- The owner asked to hear this reply (again): it is owed until it is said,
-- or a message of theirs overtakes it.
local function ask_again(c: any, id: string, why: string)
	local a = began(c)
	if a == nil then
		return
	end
	local _, after = replies(c, a)
	V.again = { thread = c.thread_id, id = id, why = why, after = after }
	memo(c).tries[id] = nil
	log("reply owed again: " .. why, { message = id })
end

-- The reply being said, if any ({c, id, said}): the voice that stops it
-- says what became of it.
function settle(s: string, why: string)
	local cur = V.current
	V.current = nil
	if cur and cur.c then
		if V.again and V.again.id == cur.id then
			V.again = nil
		end
		finish(cur.c, cur.id, s, why, { said = if s == SPOKEN then cur.said else nil, thread = cur.thread, position = cur.position })
	end
end

-- How the voice ended for the reply being said, when it was not the
-- owner's doing (the owner's own stop bumps V.said first, so its
-- callbacks never get here). interrupted: the system stopped it. failed:
-- the voice could not say it. Either way it is left unsaid, so still owed,
-- and tried again after HOLD, TRIES times in all; then given up (logged).
-- Anything else is its end.
function ended_reply(outcome: string, why: string)
	local cur = V.current
	if cur == nil or cur.c == nil then
		return
	end
	if outcome == "later" then
		-- Still owed, from the part it had reached.
		V.current = nil
		local mo = memo(cur.c, cur.thread)
		mo.from = mo.from or {}
		mo.from[cur.id] = cur.part
		log("reply stopped: " .. why, { message = cur.id })
		return
	end
	if outcome == "failed" and S.background_audio then cue_off(true) end
	if outcome == "interrupted" or outcome == "failed" then
		V.current = nil
		local mo = memo(cur.c, cur.thread)
		local tries = mo.tries
		tries[cur.id] = (tries[cur.id] or 0) + 1
		-- Taken up again where it stopped: the parts already heard are not
		-- said twice.
		mo.from = mo.from or {}
		mo.from[cur.id] = cur.part
		-- After a stop the wait holds even for a reply given up: whatever
		-- took the sound still has it.
		if tries[cur.id] < TRIES or outcome == "interrupted" then
			V.hold_until = clock.uptime() + HOLD
			clock.due("voice.hold", V.hold_until)
			-- Shown while it waits (M.status), and only when it will be said.
			V.cut = if outcome == "interrupted" and tries[cur.id] < TRIES then { id = cur.id, thread = cur.thread } else nil
		end
		if tries[cur.id] >= TRIES then
			finish(cur.c, cur.id, SKIPPED, why, { thread = cur.thread, position = cur.position })
		elseif outcome == "interrupted" then
			log("reply interrupted: tried again in " .. tostring(HOLD) .. " s", { message = cur.id })
		end
	else
		if outcome == SPOKEN then
			memo(cur.c, cur.thread).tries[cur.id] = nil
		end
		settle(outcome, why)
	end
end

-- Whether the owner may break in on a reply being said: hands-free, on a
-- host whose microphone stays open through the reply behind an echo
-- canceller (mic_through_replies), and the owner has not turned it off
-- (jevonsVoiceBargeIn).
local BARGE_PREF = "jevonsVoiceBargeIn"
local function barge_wanted(): boolean
	local c = S.chat
	return breaks_in(c) and mic_through_replies()
		and facts.setting("barge_in", BARGE_PREF) ~= false
end

-- The watch for the owner's voice through one reply: a rule of levels and
-- nothing else, so it can be run over levels a device recorded
-- (M.barge_watch, voice_barge_test.mjs).
--
-- watch_step(w, level, elapsed) takes one report, `elapsed` seconds into the
-- reply, and says "loud" (over the echo floor: it may be the owner),
-- "barge" (it is the owner) or nil. Only watch_learn changes the floor after
-- the first BARGE_SETTLE seconds, and watch_step calls it only for a report
-- under BARGE_MIN with BARGE_CALM reports under it before and BARGE_LEAD
-- after (it waits in w.quiet meanwhile, and a voice-level report empties
-- that): nothing as loud as a voice, no dip inside one and no quiet start
-- of one reaches the floor.
local function watch_new(): any
	return { floor = 0, warm = {}, calm = 0, quiet = {}, window = {}, n = 0, peak = 0, levels = {} }
end
local function watch_learn(w: any, level: number)
	assert(level < BARGE_MIN, "the echo floor never learns from a level as loud as a voice")
	w.floor = math.max(w.floor * BARGE_DECAY, level)
end
local function watch_limit(w: any): number
	return math.max(BARGE_MIN, BARGE_OVER * w.floor)
end
local function watch_step(w: any, level: number, elapsed: number): string?
	w.n += 1
	w.peak = math.max(w.peak, level)
	table.insert(w.levels, math.floor(level * 1000 + 0.5))
	if #w.levels > BARGE_LOG_REPORTS then table.remove(w.levels, 1) end
	if elapsed < BARGE_SETTLE then
		table.insert(w.warm, level)
		return nil
	end
	if w.warm then
		table.sort(w.warm)
		w.floor = w.warm[math.ceil(#w.warm / 2)] or 0
		w.warm = nil
	end
	local loud = level > watch_limit(w)
	if level >= BARGE_MIN then
		w.calm = 0
		w.quiet = {}
	else
		if w.calm >= BARGE_CALM then table.insert(w.quiet, level) end
		w.calm += 1
		if #w.quiet > BARGE_LEAD then watch_learn(w, table.remove(w.quiet, 1)) end
	end
	table.insert(w.window, loud)
	if #w.window > BARGE_WINDOW then table.remove(w.window, 1) end
	if not loud then return nil end
	local count = 0
	for _, was in w.window do
		if was then count += 1 end
	end
	return if count >= BARGE_LOUD then "barge" else "loud"
end
-- For tests: the rule alone.
M.barge_watch = { new = watch_new, step = watch_step, limit = watch_limit }

-- The reply's volume while the owner may be starting to speak over it
-- (BARGE_DUCK), on a host that can turn a playing clip down
-- (host.audio_gain; the system's own synthesiser cannot be, mid-sentence).
-- A new clip always starts at full volume on the host, so a reply turned
-- down and never turned up again costs the rest of that reply at most.
local function duck(b: any, now: number, level: number)
	if not S.can("audio_gain") or host.audio_gain == nil then return end
	b.duck = now
	if not b.ducked then
		b.ducked = true
		pcall(host.audio_gain, BARGE_DUCK)
		log("barge-in: the reply is turned down; someone may be speaking", { level = level })
	end
	host.after(BARGE_DUCK_HOLD, function()
		-- Another loud report since, or the watch is over (barge_disarm
		-- turned it up): not this timer's.
		if V.barge ~= b or b.duck ~= now or not b.ducked then return end
		b.ducked = false
		pcall(host.audio_gain, 1)
		log("barge-in: the reply is turned up again; nobody spoke")
	end)
end

-- A reply begins to be said: the owner is listened for through it, on the
-- microphone that is already open (sync_mic).
function barge_arm()
	if not barge_wanted() then return end
	-- (w.since, the start of the watch, is when the reply began to sound:
	-- on_mic. A host that does not say when is taken to sound from now.)
	local w = watch_new()
	w.armed = clock.uptime()
	V.barge = w
end

-- The reply is over, or stopped.
function barge_disarm()
	local b = V.barge
	V.barge = nil
	-- What the microphone heard through this reply, for tuning from the
	-- service's log: no reports at all means the host never had it open.
	if b then
		if b.ducked then
			b.ducked = false
			pcall(host.audio_gain, 1)
		end
		log("barge-in watched a reply", { reports = b.n, floor = b.floor, peak = b.peak, unheard = b.unheard, levels = table.concat(b.levels, " ") })
		-- A voice was rising as the reply ended, not yet for long enough to
		-- be taken for the owner: the listen that follows begins with it.
		if b.window[#b.window] == true then V.preroll = { ms = BARGE_PREROLL_MS, at = clock.uptime() } end
	end
end

-- The reply that was cut off, said again: what broke in was not the owner.
local function barge_resume(why: string)
	local b = V.barged
	V.barged = nil
	if not b then return end
	log("barge-in was not the owner (" .. why .. "): the reply is said again", { message = b.id })
	-- Said again with nothing breaking in on it (on_mic).
	V.barge_mistook = b.id
	close_mic("barge-in was not the owner")
	ask_again(b.c, b.id, "said again: " .. why)
	consider(b.c)
end

-- The words that came back after a barge-in. Three or more that are the
-- reply's own are its echo (share_of); anything else is the owner.
function echoes(text: string)
	local b = V.barged
	if not b then return end
	local said = tokens(text)
	if #said < BARGE_ECHO_WORDS then return end
	local reply
	for i = #b.c.messages, 1, -1 do
		if b.c.messages[i].id == b.id then reply = b.c.messages[i]; break end
	end
	if share_of(said, tostring(reply and reply.text or "")) >= ECHO_SHARE then
		barge_resume("it heard the reply's own words")
	else
		V.barged = nil
	end
end

-- The microphone, while hands-free has it open and no listen reads it
-- (on_mic): how it was opened ({info, echo_cancelled}), that it could not
-- be ({error}), or its level ({level}), ten times a second. The levels
-- matter while a reply is said: they say when the owner speaks over it.
function M.on_mic(ev: any)
	if type(ev) == "table" and type(ev.info) == "string" then
		V.mic_failed = nil
		V.mic_echo = ev.echo_cancelled == true
		log("microphone open: " .. ev.info, { echo_cancelled = ev.echo_cancelled == true })
		return
	end
	if type(ev) == "table" and type(ev.error) == "string" then
		-- The host could not open it: nothing listens for the owner through
		-- a reply, and the ring does not say it does.
		log("microphone could not open: " .. ev.error)
		V.mic_failed = true
		V.barge = nil
		return
	end
	local b = V.barge
	if not b or V.phase ~= "speaking" or type(ev) ~= "table" or type(ev.level) ~= "number" then return end
	-- The Mac takes dictation: what the microphone hears is not for this reply.
	if S.mac_dictating() then
		b.window = {}
		return
	end
	local cur = V.current
	-- With no echo canceller the reply's own sound is as loud as a voice
	-- (the host said so when it opened the microphone); and a reply cut off
	-- once by what was not the owner is said whole.
	local deaf = if V.mic_echo == false then "the microphone has no echo canceller"
		elseif cur and cur.id ~= nil and cur.id == V.barge_mistook then "it was cut off once by what was not the owner"
		else nil
	if deaf then
		if b.deaf ~= deaf then log("barge-in: nothing breaks in on this reply: " .. deaf, { message = cur and cur.id }) end
		b.deaf = deaf
		return
	end
	local now = clock.uptime()
	-- Nothing of the reply has sounded yet (it is still being prepared):
	-- there is nothing to break in on, and no echo to learn the floor
	-- from. A stop means something only once the owner could have heard
	-- it, so the watch, and its settling time, begin with the sound.
	if not M.sounding() then
		b.unheard = (b.unheard or 0) + 1
		return
	end
	b.since = b.since or (if S.can("playback_started") then V.sounded_at else nil) or b.armed
	local heard = watch_step(b, ev.level, now - b.since)
	if heard == nil then return end
	if heard == "loud" then
		-- It may be the owner beginning: the reply is turned down meanwhile.
		duck(b, now, ev.level)
		return
	end
	-- The owner: the reply stops at once, and listening begins with the
	-- audio the microphone kept before this moment.
	local before = table.move(b.levels, math.max(1, #b.levels - BARGE_PREROLL_REPORTS + 1), #b.levels, 1, {})
	for i, thousandths in before do before[i] = thousandths / 1000 end
	log("barge-in: the owner spoke over the reply", { level = ev.level, floor = b.floor, message = cur and cur.id, before = before, levels = table.concat(b.levels, " ") })
	V.barge = nil
	V.barge_n = (V.barge_n or 0) + 1
	local mine = V.barge_n
	V.barged = if cur and cur.c then { c = cur.c, id = cur.id, thread = cur.thread, n = mine } else nil
	local tap = V.tap_over
	hush()
	V.preroll = { ms = BARGE_PREROLL_MS, at = now }
	-- (Over a tapped microphone the listen that begins is a tap's.)
	turn.dispatch({ type = "open", epoch = turn.epoch(), tap = tap ~= nil and tap == S.chat or nil })
	V.tap_over = nil
	host.after(BARGE_CONFIRM, function()
		local t = S.chat and S.chat.turn
		if V.barged and V.barged.n == mine and t and trim((t.done or "") .. (t.heard or "")) == "" then
			barge_resume("nothing was said")
		elseif V.barged and V.barged.n == mine then
			V.barged = nil
		end
	end)
end

-- Whether the owner's latest message asked for its answer aloud: its row
-- on this device says so (speaker, as the agent was told; a dictated row
-- from before speaker was kept counts) and the owner has not turned it off
-- since (voice_cancelled). A message from another pad asks nothing of this
-- one. nil while this device's facts cannot be read.
local function message_asks(c: any, latest: any?): boolean?
	if latest == nil then
		return false
	end
	local r = message_row(c, latest)
	if r == false then
		return nil
	end
	return r ~= nil and r.voice_cancelled ~= 1 and (r.speaker == 1 or (r.speaker == nil and r.spoken == 1))
end

-- The rule: the replies owed aloud now, oldest first ({id, position, why,
-- reply}), and the position of the owner's latest message; nil while the
-- device's facts cannot be read. A reply newly finished that is not owed
-- has its end written, once.
local function owed(c: any, a: any): ({ any }?, number, any)
	local list, after, latest, by_id, owes, owners = replies(c, a)
	local m = memo(c)
	local ids: { string } = {}
	for _, r in list do
		table.insert(ids, r.id)
	end
	local again = V.again
	if again and again.thread == c.thread_id and again.after ~= after then
		V.again, again = nil, nil -- a message of the owner's came since they asked
	end
	if again and again.thread == c.thread_id and by_id[again.id] then
		table.insert(ids, again.id)
	end
	local rows = ends(c, ids)
	local by_message: boolean? = if m.sent_over and m.sent_over == after then m.sent_asks == true else message_asks(c, latest)
	if rows == nil or by_message == nil or owes == false then
		return nil, after, nil
	end
	-- Whether the owner's message that a reply answers asked for voice: the
	-- latest, for a reply after it; for one that landed while they composed
	-- the next, the message it came after.
	local failed = false
	local asked_cache: { [any]: boolean } = {}
	local function by_message_for(r: any): boolean
		if r.position > after then
			return by_message == true
		end
		local prior: any = nil
		for _, o in owners do
			if o.position < r.position and (prior == nil or o.position > prior.position) then
				prior = o
			end
		end
		if prior == nil then
			return false
		end
		local known = asked_cache[prior.id]
		if known == nil then
			local asked = message_asks(c, prior)
			if asked == nil then
				failed = true
				return false
			end
			asked_cache[prior.id], known = asked, asked
		end
		return known
	end
	local mines: { [string]: boolean } = {}
	for _, r in list do
		mines[r.id] = by_message_for(r)
	end
	if failed then
		return nil, after, nil
	end
	-- The speaker is lit while the answer to a message that asked for it
	-- has still to come.
	m.waiting = by_message and #list == 0
	local muted = output_muted()
	-- A turn under way while the pad is muted is silenced to its end: the
	-- rest of what the mute cut off stays unsaid after the sound is back.
	-- (A message of the owner's after that is answered as any other.)
	if muted and c.running and c.active_run ~= nil then
		m.silent = { run = c.active_run, why = "muted", after = after }
	end
	if m.silent and (m.silent.after or after) ~= after then
		m.silent = nil
	elseif m.silent then
		m.silent.after = after
	end
	-- Replies are said in order: one older than a reply already said
	-- (there are only such when an earlier bundle passed it over, or it
	-- came late into the page) is not said after it, and that is logged.
	local newest_said = -math.huge
	for _, r in list do
		local row = rows[r.id]
		if row and row.state == SPOKEN and r.position > newest_said then
			newest_said = r.position
		end
	end
	local out: { any } = {}
	for _, r in list do
		local row = rows[r.id]
		local why: string? = nil
		if row == nil and r.position < newest_said then
			finish(c, r.id, SKIPPED, "a newer reply was said before it", { position = r.position })
			row = { state = SKIPPED, why = "a newer reply was said before it" }
		end
		if row == nil and m.silent and r.run ~= nil and r.run == m.silent.run then
			finish(c, r.id, SKIPPED, m.silent.why, { position = r.position })
			row = { state = SKIPPED, why = m.silent.why }
		end
		-- (A reply first found not asked for is decided again once the
		-- message's own row says it asked: the row may come after the reply.)
		local mine = mines[r.id]
		local asks = mine or a.speaker == true or hands_free_speaks(c)
		if row == nil or (row.why == NOT_ASKED and mine) then
			if not speaks() then
				if row == nil then finish(c, r.id, SKIPPED, "this device cannot speak", { position = r.position }) end
			elseif not asks then
				if row == nil then finish(c, r.id, SKIPPED, NOT_ASKED, { position = r.position }) end
			elseif muted then
				finish(c, r.id, SKIPPED, MUTED_REPLY, { position = r.position })
			else
				why = if mine then "reply to a spoken turn" else "the speaker is on"
			end
		elseif row.state == SPOKEN and r.edited and (row.said or "") ~= "" and not muted
			and row.said ~= fingerprint(M.spoken_form(tostring(r.text or ""))) then
			-- Amended after it was said (or while it was): the words the
			-- owner heard are not the reply any more: the new ones are
			-- said, as they are, with nothing before them.
			why = "amended"
		end
		if why then
			table.insert(out, { id = r.id, position = r.position, why = why, reply = r })
		end
	end
	if again and again.thread == c.thread_id and by_id[again.id] then
		local listed = false
		for _, o in out do
			listed = listed or o.id == again.id
		end
		if not listed then
			local r = by_id[again.id]
			table.insert(out, { id = r.id, position = r.position, why = again.why, reply = r })
			table.sort(out, function(x: any, y: any): boolean
				return x.position < y.position
			end)
		end
	end
	-- In the car only the newest few are said: after a long absence the
	-- rest are given up, each logged, so the owner is not read an hour of
	-- replies.
	local cap = tonumber(S.voice_backlog_cap)
	if cap and cap >= 1 then
		while #out > cap do
			local oldest = table.remove(out, 1)
			finish(c, oldest.id, SKIPPED, "more than " .. tostring(cap) .. " replies were waiting to be said", { position = oldest.position })
		end
	end
	return out, after, owes
end

-- The owner stopped output (the speaker off, "stop", the mute): what is
-- owed is let go, and so is the latest message's ask, so the rest of its
-- answer is not said either.
function release(c: any, why: string)
	local st = state(c)
	local a = began(c)
	local list = if a then owed(c, a) else nil
	for _, o in list or {} do
		finish(c, o.id, SKIPPED, why, { position = o.position })
	end
	V.again, V.cut = nil, nil
	if type(c.thread_id) == "string" and not facts.unsupported() then
		local ok = facts.exec("UPDATE owner_message SET voice_cancelled = 1 WHERE thread_id = ? AND voice_cancelled = 0", { c.thread_id })
		if not ok then
			S.show_toast("Could not save the stop. Try again.")
		end
	end
	memo(c).sent_asks = false
	memo(c).waiting = false
	st.queued = 0
end

-- Muting (a hold on the speaker) lets go of what is owed.
local function discard_output(c: any)
	if c.running and c.active_run ~= nil then
		memo(c).silent = { run = c.active_run, why = "muted" }
	end
	release(c, "muted")
end

-- The owner gave the pad its sound back (Jevons mute lifted by a tap or
-- a hold). The newest reply after their latest message, if it went unsaid
-- only because the pad was muted when it came, is said (2026-12-18: the
-- owner, driving, restored the sound and asked to hear the last reply).
-- Only the newest: a backlog read out in the car is not what was asked.
local function restore_sound(c: any, how: string)
	set_output_mute(false)
	log("sound restored (" .. how .. ")")
	local a = began(c)
	if a == nil then
		return
	end
	local list = replies(c, a)
	local newest = list[#list]
	local rows = if newest then ends(c, { newest.id }) else nil
	if newest and rows and rows[newest.id] and rows[newest.id].why == MUTED_REPLY then
		ask_again(c, newest.id, "the sound came back")
	end
end

-- The thread was read, or the voice became free: the oldest reply owed is
-- said when nothing else is, and one being said that a message of the
-- owner's has overtaken stops.
function consider(c: any)
	local st = state(c)
	local a = began(c)
	if a == nil then
		return
	end
	-- A call or the loss of a window without a background session
	-- leaves the reply unsaid until the voice can use the audio again.
	if not turn.audio_available() then
		return
	end
	-- Ends go with the transcript: one below the page is never asked
	-- about again (and any older than KEEP_MS, once a start).
	local m = memo(c)
	local lowest: number? = nil
	for _, msg in c.messages or {} do
		if type(msg.position) == "number" and (lowest == nil or msg.position < lowest) then
			lowest = msg.position
		end
	end
	if facts.ready() and type(c.thread_id) == "string" and (not m.pruned or (lowest and lowest ~= m.pruned_below)) then
		if not m.pruned then
			facts.exec("DELETE FROM reply_voice WHERE at < ?", { facts.now_ms() - KEEP_MS })
		end
		m.pruned, m.pruned_below = true, lowest
		if lowest then
			facts.exec("DELETE FROM reply_voice WHERE thread_id = ? AND position < ?", { c.thread_id, lowest })
		end
	end
	local list, after, owes = owed(c, a)
	if list == nil then
		return -- storage is unavailable, not evidence of anything
	end
	local cur = V.current
	if cur and (cur.c == c or cur.thread == c.thread_id) and V.phase == "speaking" and owes ~= nil and not owes(cur.position or math.huge, cur.run) then
		settle(SKIPPED, OVERTAKEN_REPLY)
		hush()
		cur = nil
	end
	local waiting: { any } = {}
	for _, o in list do
		if not (cur and o.id == cur.id) then
			table.insert(waiting, o)
		end
	end
	-- A reply that waited here to be said and is owed no longer, with no
	-- end written: a message of the owner's overtook it. Its end is
	-- written and logged, so no reply goes unsaid without a word of why.
	-- (One that left the page, or was hidden, is simply forgotten.)
	local held: { [string]: number } = m.held or {}
	m.held = {}
	local gone: { string } = {}
	for id in held do
		table.insert(gone, id)
	end
	for _, o in list do
		held[o.id] = nil
	end
	if next(held) ~= nil and owes ~= nil then
		local rows = ends(c, gone)
		for _, msg in c.messages or {} do
			local at = held[msg.id]
			if at ~= nil and rows and rows[msg.id] == nil and msg.from == "agent" and not msg.live and not shown.hidden(msg)
				and not owes(at, msg.run) then
				finish(c, msg.id, SKIPPED, OVERTAKEN_REPLY, { position = at })
			end
		end
	end
	for _, o in waiting do
		m.held[o.id] = o.position
	end
	st.queued = #waiting
	if #waiting == 0 then
		V.cut = nil
		return
	end
	-- One voice at a time: what is owed meanwhile is taken up when this
	-- one ends. Nothing is said while muted, nor straight after the
	-- system stopped the voice (V.hold_until).
	if V.phase == "speaking" or V.trying or output_muted() then
		return
	end
	-- Nothing is said over the owner speaking somewhere else.
	if S.speaking_elsewhere() then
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
		-- A tapped microphone is the same while the owner has yet to speak
		-- in the turn (2026-12-24: "Say something so I can test barge-in",
		-- the microphone tapped, and silence): the reply is said, the
		-- listen closes for it, and the owner may talk over it. Once they
		-- have spoken it waits, as in hands-free. (A held key's listen is
		-- the owner's hand on the key: it waits.)
		local t: any = c.turn or {}
		local silent = (t.done or "") == "" and (t.heard or "") == "" and not t.left and t.phase ~= "stopping"
			and (t.silent or 0) >= (if trim(c.draft or "") == "" then QUIET_BEFORE_SPEECH else QUIET_OVER_WORDS)
			and not voice_heard()
		local tapped = not st.sticky and t.how == "tap"
		if not (silent and (tapped or ((a.speaker or hands_free_speaks(c)) and st.sticky))) then
			return
		end
		if tapped then V.tap_over = c end
	end
	-- The oldest owed reply, said whole (spoken_form).
	local next_one = waiting[1]
	local reply = next_one.reply
	local words = M.spoken_form(tostring(reply.text or ""))
	st.queued = #waiting - 1
	st.note = nil
	say(words, next_one.why, nil,
		{ thread = c.thread_id, message = reply.id, c = c, said = fingerprint(words), position = reply.position, run = reply.run,
			from = if m.from then m.from[reply.id] else nil })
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
	-- The speaker tapped off stands for the rest of a hands-free session (and
	-- for typed messages): it is a hold on what was owed then, not on every
	-- turn the owner speaks afterwards. A turn they speak outside hands-free
	-- is a fresh ask, and is answered aloud though they tapped it off
	-- before (the reply-queue journey's dictated switch: the tap was an
	-- earlier turn's, and kept silence for the next two).
	if memo(c).speaker_muted and (state(c).sticky == true or not dictated) then return false end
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

-- The owner begins composing (the box goes from empty to words): where the
-- transcript stands, as the draft keeps it (thread_draft.began_over,
-- began_run) and the message it becomes. Everything on the page then is
-- what they could already have heard, except what the run still going has
-- yet to finish, and except every reply still owed aloud of which nothing
-- has ever sounded (sounded): one held back by an open microphone, waiting
-- its turn behind another, or still being prepared. They could not have heard it,
-- so composing began below it and their send does not overtake it
-- (2026-12-24: a reply that landed while a tapped microphone waited for
-- the owner's first word was dropped at the send, with no word of it).
-- nil while there is no conversation. (A
-- transcript with no run ids, and a run going: what follows their latest
-- message is that run's.)
local function below_unheard(c: any, over: number): number
	local a = began(c)
	local list = if a then owed(c, a) else nil
	local lowest: number? = nil
	for _, o in list or {} do
		if not sounded({ c = c, id = o.id }) and o.position <= over and (lowest == nil or o.position < lowest) then
			lowest = o.position
		end
	end
	if lowest == nil then
		return over
	end
	-- Just below it: the place of whatever is on the page before it
	-- (positions are not whole numbers: a command's answer sits a fraction
	-- above the message before it).
	local below: number? = nil
	for _, msg in c.messages or {} do
		if type(msg.position) == "number" and msg.position < lowest and (below == nil or msg.position > below) then
			below = msg.position
		end
	end
	return below or lowest - 1
end
turn.env.began = function(c: any): (number?, string)
	local top: number? = nil
	local own: number? = nil
	for _, msg in c.messages or {} do
		if type(msg.position) == "number" then
			if top == nil or msg.position > top then
				top = msg.position
			end
			if msg.from == "owner" and string.sub(tostring(msg.id), 1, 4) ~= "cmd:" and (own == nil or msg.position > own) then
				own = msg.position
			end
		end
	end
	if top == nil then
		return if type(c.thread_id) == "string" then 0 else nil, ""
	end
	if c.running and c.active_run == nil then
		return below_unheard(c, own or 0), ""
	end
	return below_unheard(c, top), if c.running then tostring(c.active_run) else ""
end

-- The owner sent a message from here: the newest message wins at once,
-- before the replica has it. What is being said stops, and nothing on the
-- page now is owed (sent_over); whether its own answer is asked for aloud
-- is what the agent was told (sent_asks).
turn.env.sent = function(c: any, spoken: boolean, began_over: number?, began_run: string?)
	local m = memo(c)
	-- (Asked before the streak counts this message, as the agent was told.)
	local asks = speaker_state(c, spoken) == true
	if spoken and asks and state(c).sticky ~= true then
		-- Spoken outside hands-free, it lit the speaker for its own reply
		-- again: the tap off was of what came before it.
		m.speaker_muted = nil
	end
	if spoken then
		m.last_voice, m.typed = clock.uptime(), 0
	else
		m.typed = (m.typed or 0) + 1
	end
	local top: number? = nil
	for _, msg in c.messages or {} do
		if type(msg.position) == "number" and (top == nil or msg.position > top) then
			top = msg.position
		end
	end
	m.sent_over, m.sent_asks, m.sent_began, m.sent_run = top, asks, began_over, began_run
	local cur = V.current
	if cur and (cur.c == c or cur.thread == c.thread_id) and V.phase == "speaking"
		and not still_owed(cur.position or 0, cur.run, if began_over ~= nil then { over = began_over, run = began_run or "" } else nil) then
		settle(SKIPPED, OVERTAKEN_REPLY)
		hush()
	end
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

-- How the speaker stands, for a link or an agent that names it
-- (targets.luau): "on" (it will speak: turned on, or lit for a reply),
-- "off" or "muted"; nil where this pad has no speaker to show.
function M.speaker_now(): string?
	local c = S.chat
	if not (M.available() and speaks()) or not c then
		return nil
	end
	if output_muted() then
		return "muted"
	end
	local a = memo(c).attn
	local on = (a ~= nil and a.speaker == true) or hands_free_speaks(c)
		or (not memo(c).speaker_muted and (conversation(c) or reply_waiting(c, state(c))))
	return if on then "on" else "off"
end

-- Puts the speaker on or off as taps on it would (one gives a muted pad its
-- sound back, the next turns it on). True when it then stands as asked.
function M.set_speaker(on: boolean): boolean
	local want = if on then "on" else "off"
	for _ = 1, 2 do
		local now = M.speaker_now()
		if now == nil then
			return false
		end
		if now == want or (now == "muted" and not on) then
			return true
		end
		M.action("voice.speaker")
	end
	return M.speaker_now() == want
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
local function dictated(c: any, text: string, keep: boolean?): boolean
	local st = state(c)
	local handed = st.handed
	if not keep then
		st.handed = nil
	end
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

-- "Stop" said as a command (voicecmd.luau): what is being said stops, and
-- what was still owed aloud goes with it, as a tap on the status line does.
-- True when anything was being said or was owed.
function M.stop(): boolean
	local c = S.chat
	local speaking = V.phase == "speaking" or V.trying == true
	local owes = false
	local a = if c then began(c) else nil
	if c and a then
		local list = owed(c, a)
		owes = list ~= nil and #list > 0
	end
	if speaking then
		hush()
	end
	if c and (speaking or owes) then
		release(c, "stopped by the owner")
		log("stopped by the owner (said)")
	end
	return speaking or owes
end

-- "Repeat" or "read this" said as a command (voicecmd.luau): the newest
-- reply on the screen is owed aloud again, and said as any owed reply is
-- (its spoken form from the daemon, masked). Returns why it cannot be,
-- or nil.
function M.again(): string?
	local c = S.chat
	if c == nil or not M.available() or not speaks() then
		return "This device can’t speak replies."
	end
	if output_muted() then
		return "Jevons is muted. Hold the speaker to restore sound."
	end
	local newest: any = nil
	for _, m in c.messages or {} do
		-- (Never the pad's own answer to a command: acknowledge.luau's ids.)
		if m.from == "agent" and type(m.id) == "string" and type(m.position) == "number" and string.sub(m.id, 1, 4) ~= "cmd:"
			and not m.live and not shown.hidden(m) and (newest == nil or m.position > newest.position) then
			newest = m
		end
	end
	if newest == nil then
		return "There is no reply to read."
	end
	if began(c) == nil then
		return "Can’t read it yet: the conversation is still loading."
	end
	ask_again(c, newest.id, "the owner asked to hear it again")
	return nil
end

-- The first line of a reply, as it is said (spoken_form), for a glance: no
-- markup, at most GLANCE_LINE characters. Kept by message id.
local GLANCE_LINE = 80
local function first_line(c: any, id: string): string?
	if V.line and V.line.id == id then
		return V.line.text
	end
	local text: string? = nil
	for _, m in (c and c.messages) or {} do
		if m.id == id then
			for line in string.gmatch(M.spoken_form(tostring(m.text or "")), "[^\n]+") do
				local t = trim(line)
				if t ~= "" then
					text = t
					break
				end
			end
			break
		end
	end
	if text and utf8.len(text) and (utf8.len(text) :: number) > GLANCE_LINE then
		text = string.sub(text, 1, (utf8.offset(text, GLANCE_LINE) :: number) - 1) .. "…"
	end
	V.line = { id = id, text = text }
	return text
end

-- What the voice is doing, for a glance (nowplaying.luau, a car's
-- screen): {state, line, queued}. state is "listening", "thinking",
-- "speaking", "failed" (it cannot go on until something is put right:
-- recognition, the Mac), "paused" (hands-free waits for something that is
-- not a fault) or "idle". line is a few words to say it; while speaking,
-- the first line of the reply being said.
local FAULTS = { "recognition", "unreachable", "Voice off", "failed" }
local function faulty(words: string?): boolean
	if not words then return false end
	for _, w in FAULTS do
		if string.find(words, w, 1, true) then return true end
	end
	return false
end
-- A short handover is silent. During a sustained outage say whether it is
-- still safe to speak, including when the microphone has already stopped.
local function recovering(t: any): string?
	if not t or not S.can("speech_resume") then return nil end
	if t.full then return "Recording stopped. Keeping the draft…" end
	if type(t.mending) == "number" and clock.uptime() - t.mending >= STALLED then
		return if t.phase == "stopping" then "Reconnecting. Recording saved in memory." else "Reconnecting. Still listening."
	end
	return nil
end

function M.glance(c: any): any
	local st = if c then state(c) else {}
	if V.phase == "listening" then
		return { state = "listening", line = recovering(c and c.turn) or "Listening…" }
	elseif V.phase == "speaking" then
		local cur = V.current
		return { state = "speaking", line = (cur and first_line(cur.c or c, cur.id)) or "Speaking…", queued = st.queued or 0 }
	end
	local off = voice_off()
	local waiting = if c and st.sticky and not c.turn then turn.waiting(c) else nil
	if off or (S.background_audio and S.mac_away() and not M.buffers_audio()) or faulty(waiting) then
		local why = off or (if waiting then "Paused: " .. waiting else "Paused: the Mac is unreachable")
		return { state = "failed", line = why }
	end
	if c and (c.running == true or M.sending()) then
		return { state = "thinking", line = "Thinking…" }
	end
	if waiting then
		return { state = "paused", line = "Paused: " .. waiting }
	end
	if st.note then
		return { state = "failed", line = st.note }
	end
	return { state = "idle", line = if st.ended then st.ended else "Say “Hey Jevons”" }
end

-- The reply being said stops and the next one owed is said (the car's
-- "next" button). False when nothing was being said.
function M.skip(): boolean
	if V.phase ~= "speaking" then
		return false
	end
	hush()
	log("reply skipped by the owner (a media button)")
	if S.chat then
		M.after_read(S.chat)
	end
	return true
end

-- The car's "previous" button: the reply being said starts again, or, with
-- none, the newest reply is said again (M.again). Returns why it cannot be,
-- or nil.
function M.replay(): string?
	if V.phase == "speaking" and V.current then
		-- Left owed, from its start: said again next.
		local cur = V.current
		local mo = memo(cur.c, cur.thread)
		if mo.from then mo.from[cur.id] = nil end
		hush(true)
		log("reply said again from its start (a media button)", { message = cur.id })
		if S.chat then
			M.after_read(S.chat)
		end
		return nil
	end
	return M.again()
end

-- Whether voice is doing something a hot swap would cut into (app.busy):
-- a turn listening or stopping (S.chat.turn, turn.luau), or a reply being
-- said.
function M.busy(): boolean
	return M.checking() or (S.chat ~= nil and S.chat.turn ~= nil) or V.phase ~= "idle" or V.trying == true
end

-- Whether the voice needs the thread read every second while nothing new
-- arrives: it is at work, or hands-free waits to open the microphone again
-- (after_read).
function M.in_motion(c: any): boolean
	return M.busy() or state(c).sticky == true
end

-- Whether the microphone is open, so the chat holds the rest of its
-- sheet still while the owner is talking.
-- Whether the dictation itself hears "Jevons, mic off" now: hands-free is
-- listening and its words are being transcribed as they are said (Soniox),
-- so the device's own recogniser has nothing to do (ears.luau). Not while
-- the relay is being mended: no words come then.
function M.transcribing(): boolean
	local c: any = S.chat
	local t: any = c and c.turn
	return t ~= nil and V.phase == "listening" and state(c).sticky == true and t.hosting == true and t.mending == nil
end

-- Told when M.transcribing may have changed (ears.luau).
M.on_hearing = nil :: (() -> ())?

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
	if M.checking() then return end
	-- The screen hold is read from the state again on every beat (sync_awake).
	sync_awake()
	-- What earlier bundles saved of dictation goes, once per run.
	doubts.forget_saved()
	if not V.caps_read then
		read_capability()
	end
	check_wishes()
	if S.background_audio and S.mac_away() and not M.buffers_audio() and not S.audio_interrupted then
		-- (Only an outage longer than a restart: S.MAC_AWAY_AFTER.)
		-- A broken link should not sound like a ready microphone or
		-- generate a fresh failure on each attempt. A turn with words
		-- settles by the ordinary rules; anything else waits, paused, and
		-- a suspended turn hears again on the first beat with the link
		-- back (turn.luau, unreachable). The notice says paused meanwhile.
		turn.dispatch({ type = "unreachable" })
		cue_off(true)
		sync_mic()
		show_live(c)
		now_playing()
		return
	end
	consider(c)
	-- Hands-free: the microphone is open whenever the device is not
	-- speaking and no dictation is being sent, however busy the agent is;
	-- anything else that left it shut (a failure, a bundle swap) is put
	-- right here.
	local st = state(c)
	if st.sticky and S.mic_elsewhere and c.turn then
		turn.dispatch({ type = "mic_elsewhere" })
	end
	if c.turn and S.mac_dictating() then
		turn.dispatch({ type = "mac_dictation" })
	end
	if st.sticky and c.turn and c.turn.phase == "suspended" then
		-- A hot swap may run before the host's interruption is read back.
		if S.background_audio and not S.audio_interrupted then
			local ok, audio = pcall(host.background_audio)
			if ok and type(audio) == "table" and audio.interrupted then S.audio_interrupted = true end
		end
		turn.dispatch({ type = "resume_turn" })
	end
	if st.sticky and V.phase == "idle" and M.available()
		and clock.uptime() - (V.quiet_at or 0) >= quiet_wait() then
		turn.dispatch({ type = "open", epoch = turn.epoch() })
	end
	-- The microphone follows what hands-free may hear, on every beat.
	sync_mic()
	if M.on_hearing then M.on_hearing() end
	M.report_dictation()
	show_live(c)
	-- What the car's screen shows follows the state on every beat
	-- (nowplaying.luau sends only what changed).
	now_playing()
end

-- A captured key, as the host had it. The talk key is asked of the host
-- only while the chat is the sheet in front and its microphone can be
-- used; what the key then does is turn.luau's.
function M.on_hardware_key(ev: any)
	turn.dispatch({ type = "key", ev = ev })
end

local NEEDS_UPDATE = "Dictation needs the app update"

-- How many of the ring's dots the pause still has: all of them while
-- words come, fewer as the quiet runs out, none when the turn ends.
local function bars_left(left: number): number
	return math.ceil(math.clamp(left / pause(), 0, 1) * METER_BARS)
end

-- The seconds of the pause there are while a turn counts it, and nil while
-- nothing is counted: not while the link is being mended, nor for a turn
-- that will not end itself (an ending nobody confirmed is the owner's to
-- check).
local function pause_left(t: any): number?
	if not capturing(t) or t.phase == "stopping"
		or (type(t.mending) == "number" and clock.uptime() - t.mending >= STALLED) then
		return nil
	end
	return t.left
end

-- The ring round the microphone while it listens. Its dots stand still and
-- are all lit; a sound rises out of them (the host draws the spikes from the
-- levels it already takes, with no call into this bundle, and turns them
-- round the ring without stopping). While a pause is counted the
-- same dots are the countdown (left: the seconds of it there are): they go
-- out one by one clockwise from 12 o'clock, the way the spikes travel. The
-- spikes go on through the count (they were hidden whenever a dot was out,
-- so while words lagged behind the voice the ring showed no sound at all);
-- they lie under the dots, so a spike's root does not light a dot that has
-- gone out.
local function ring(left: number?, live: boolean): any
	-- A host that can turns the dots themselves (the owner, 2026-12-25): each
	-- bar enters at 12 o'clock and goes round once in the pause that ends a
	-- turn, and while that pause is counted no silent one enters, so the ring
	-- is empty when the turn ends. The host needs only that length (the
	-- owner's setting; where only a tap ends a turn, the usual one) and
	-- whether the count is running.
	if S.can("level_orbit") then
		local p = pause()
		return { { type = "level_meter", id = "voiceLevels", bars = METER_BARS, width = CONTROL_TARGET, height = CONTROL_TARGET,
			inner = RING_INNER, dot = RING_DOT, reach = RING_REACH, tint = "accent", over = METER_OVER, full = METER_FULL,
			period = if p > 0 then p else DEFAULT_PAUSE, counting = left ~= nil and left < p } }
	end
	local full = if left then bars_left(left) else METER_BARS
	local centre = CONTROL_TARGET / 2
	local ops: { any } = {}
	for i = 1, METER_BARS do
		local turned = (i - 1) / METER_BARS * 2 * math.pi
		local out = RING_INNER + RING_DOT / 2
		table.insert(ops, { op = "rect", x = centre + math.sin(turned) * out - RING_DOT / 2, y = centre - math.cos(turned) * out - RING_DOT / 2,
			w = RING_DOT, h = RING_DOT, r = RING_DOT / 2, fill = if i > METER_BARS - full then theme.chrome.accent else theme.chrome.border })
	end
	local dots: any = { type = "drawing", id = if left then "voiceCountdown" else "voiceDots", width = CONTROL_TARGET, height = CONTROL_TARGET,
		label = if left then tostring(full) .. " of " .. tostring(METER_BARS) .. " left" else "Listening", ops = ops }
	local layers: { any } = {}
	if live and S.can("level_ring") then
		table.insert(layers, { type = "level_meter", id = "voiceLevels", bars = METER_BARS, width = CONTROL_TARGET, height = CONTROL_TARGET,
			inner = RING_INNER, dot = RING_DOT, reach = RING_REACH, tint = "accent", over = METER_OVER, full = METER_FULL })
	end
	table.insert(layers, dots)
	return layers
end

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
	local open = listening and capturing(t)
	-- Hands-free while a reply is said: the microphone is open through it
	-- (V.mic_on, unless the host said it could not open it), and the
	-- owner can speak over the reply, so it shows listening; and so does
	-- the listen that begins with the microphone's audio after a barge-in,
	-- which loses nothing while it opens.
	-- The owner, 2026-12-22: "Why does it even go into ellipsis mode if
	-- we're now going to have the microphone active at all times?"
	if sticky and ((V.phase == "speaking" and V.mic_on == true and not V.mic_failed) or (listening and V.barged ~= nil)) then
		open = true
	end
	local paused = sticky and not listening and V.phase ~= "speaking" and turn.waiting(S.chat) ~= nil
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
		-- Told apart by shape: listening fills the microphone, once it is
		-- open and never before (until then it is an outline in the
		-- accent colour), and puts the ring of dots round it (ring, below).
		-- In hands-free: listening (that same look); busy (three dots in the ring: the microphone is opening,
		-- the turn is with the agent, or the reply is being spoken, and
		-- the microphone comes back by itself); and paused (dim, struck
		-- through: it does not come back until the owner taps it or clears
		-- what it waits for. 2026-12-22: paused showed the dots, which
		-- never went away).
		icon = if sticky then (if open then "mic_sticky_on" elseif paused then "mic_sticky_paused" else "mic_sticky_busy") elseif open then "mic_on" else "mic",
		label = if listening and not open then "The microphone is opening. Tap to stop" elseif listening then "Send what I said" elseif V.phase == "speaking" then "Stop speaking and listen" else "Talk; hold for hands-free",
		style = "borderless",
		tint = if listening then "accent" else nil,
		icon_size = CONTROL_ICON,
		min_width = CONTROL_TARGET,
		min_height = CONTROL_TARGET,
		on_long_press = true,
		disabled = not ready,
	}
	-- The ring lies over the button and hands it every touch, so the button
	-- is as large as it was; its slot is always there and only its contents
	-- come and go, so a host builds nothing else again.
	local dots: { any } = {}
	if open and t and listening then
		-- (A turn that is stopping has had its pause: a turned ring is empty.)
		dots = if S.can("level_orbit") and t.phase == "stopping" then {} else ring(pause_left(t), t.phase ~= "stopping")
	elseif open then
		dots = ring(nil, false)
	end
	return {
		type = "zstack",
		id = "voice.mic",
		align = "center",
		children = {
			mic,
			{ type = "zstack", id = "voice.ring", width = CONTROL_TARGET, height = CONTROL_TARGET, align = "center", passthrough = true, children = dots },
		},
	}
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

-- Plays the daemon's sample in a hosted voice. It goes through the same
-- rule as any sound: the microphone closes first, what was sounding
-- stops, and a sample superseded while it is fetched never plays. It is
-- always asked of the Mac, never fetched from Google by the pad: the Mac
-- keeps each voice's sample once it is made, so a voice tried again plays
-- at once, and trying voices back and forth asks Google once for each
-- (the owner, 2026-12-23: voices tried in Settings "work for a bit, and
-- then they just stop playing at all" - Google's quota had run out, and
-- every tap after the first said nothing). A tap that plays nothing says
-- why every time, in the Mac's own words (Google's limit and when it is
-- asked again, the month's budget): the owner tapped to hear a voice, so
-- silence is never the answer, whatever was said before.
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
		request("POST", "/v1/speech/sample", { voice = voice }, function(ok, res, status)
			log("hosted voice sample answered " .. tostring(status), { ms = math.floor((clock.uptime() - asked) * 1000) })
			if V.said ~= mine then
				return
			end
			if not (ok and type(res) == "table" and type(res.data) == "string" and res.data ~= "") then
				local reason = if type(res) == "table" and type(res.reason) == "string" then res.reason elseif type(res) == "string" then res else nil
				log("hosted voice sample not played (" .. tostring(status) .. ")", { reason = reason or tostring(res) })
				-- The owner tapped to hear this voice and hears nothing: said
				-- every time, not once like a state met while a reply is said.
				V.speech_told = nil
				speech_state(if reason and reason ~= "" then reason else "That voice could not be played. Try it again in a moment.")
				ended()
				return
			end
			host.play_audio(soundturn.led({ data = res.data, mime = "audio/mpeg", filename = "reply.mp3" }), function(_played: any)
				ended()
			end)
		end)
	end)
end

-- Asks the host for its voices and the daemon for its hosted one, once,
-- when the chat first shows.
local function fetch_voices()
	if V.asked then
		return
	end
	V.asked = true
	read_capability()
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

-- The part of the Voice page a link asked for (M.settings_show): the page
-- scrolls to its heading, and the heading and what it heads are tinted for a
-- moment (highlight.luau). The asking is intoview.luau's, the rule for every
-- place.
-- (One table: this file is near the limit on locals.)
local P: any = { key = "voice.settings" }

local function caption(rows: { any }, id: string, text: string)
	local heading = string.sub(id, -5) == "Title"
	table.insert(rows, require("highlight").node({
		type = "text", id = id, text = text, font = if heading then "headline" else "caption",
		color = if heading then nil else "secondary", max_width = "infinity", align = "leading",
	}, P.key, { padding = { 6, 8 } }))
end

-- A private listen on the Voice page. It owns no turn, draft, command
-- or message. Its events remain identifiable even after it is cancelled.
function M.checking(): boolean
	return P.check ~= nil
end

function M.cancel_check()
	if P.check then host.stop_listening({ now = true }) end
	P.check, P.result = nil, nil
end

function M.check_event(ev: any)
	local check = P.check
	if not check or check.id ~= ev.check then return end
	if ev.started and not check.started then
		check.started = true
		host.after(8, function()
			if P.check ~= check then return end
			check.stopping = true
			host.stop_listening()
			host.invalidate()
		end)
	elseif ev.mending == true and ev.test_cut == true then
		check.cut = true
	elseif ev.mending == false and check.cut then
		check.back = true
	elseif ev.error or ev.final then
		P.check = nil
		P.result = if ev.error or not ev.confirmed then "The check could not finish. Try again."
			elseif not check.back then "No interruption was tested. Try again."
			elseif trim(tostring(ev.text or "")) == "" then "No words heard. Try again."
			else "Reconnected. Heard “" .. ev.text .. "”"
	end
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
		if S.can("speech_outage_check") and M.buffers_audio() then
			local check = P.check
			table.insert(rows, { type = "button", id = "voice.outage",
				title = if check then "Cancel check" else "Test reconnection", min_height = decide.MIN_HEIGHT })
			caption(rows, "voiceOutageResult", if check then
				(if check.stopping then "Finishing…" elseif check.started then "Speak now. Keep talking through the break." else "Starting…")
				else P.result or "While parked, speak for eight seconds. The voice link will drop once. Nothing goes to chat.")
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

-- The shared voice fact is restored into this pad's own row. A local
-- choice shows immediately and the service adopts it for every other pad.
local function expert_voice(thread: string): string?
	local rows = facts.query("SELECT voice FROM expert_voice WHERE thread_id = ?", { thread })
	return if rows and rows[1] then rows[1].voice else nil
end

function M.expert_voice_name(thread: string): string?
	local chosen = expert_voice(thread)
	return if chosen then string.match(chosen, "%-Chirp3%-HD%-(.+)$") else nil
end

local function expert_voices(thread: string): { any }
	local chosen = expert_voice(thread)
	local locale = if chosen then string.match(chosen, "^%a+%-%a+%-") else nil
	local voices = {}
	if locale and type(V.hosted_voices) == "table" then
		for _, v in V.hosted_voices do
			if type(v.id) == "string" and string.sub(v.id, 1, #locale) == locale then
				table.insert(voices, v)
			end
		end
	end
	return voices
end

function M.expert_voice_rows(thread: string, prefix: string): { any }
	local chosen = expert_voice(thread)
	local rows: { any } = {}
	for i, v in expert_voices(thread) do
		table.insert(rows, voice_row(prefix, prefix .. ".pick.", prefix .. ".preview.", i, tostring(v.name or v.id), v.id == chosen))
	end
	if #rows == 0 then
		caption(rows, prefix .. ".unavailable", "Voice choices are unavailable. Check the connection and try again.")
	end
	return rows
end

function M.expert_voice_action(thread: string, action: string, i: number)
	local v = expert_voices(thread)[i]
	if not v then return end
	if action == "pick" then
		local ok = facts.exec([[INSERT INTO expert_voice (thread_id, voice, at) VALUES (?, ?, ?)
			ON CONFLICT(thread_id) DO UPDATE SET voice = excluded.voice, at = excluded.at]],
			{ thread, v.id, clock.choice_ms() })
		if not ok then S.show_toast("Couldn’t save this voice. Try again.") end
	elseif action == "preview" then
		if output_muted() then
			S.show_toast("This pad is muted.")
		elseif not S.can("audio_play") then
			S.show_toast("This pad can’t play a voice sample.")
		else
			sample_hosted(v.id)
		end
	end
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
	read_capability()
end

function M.settings_view(picking: boolean): any
	local rows = if picking then voices_page() else settings()
	if picking and #rows == 1 then
		table.insert(rows, { type = "text", text = "No other voices available." })
	end
	local reveal, token = nil, nil
	if not picking then
		reveal, token = require("intoview").reveal(P.key)
		-- Down to the next heading (a caption whose id says so).
		require("highlight").section(rows, P.key, 12, function(row: any): boolean
			return row.type == "text" and string.sub(row.id or "", -5) == "Title"
		end)
	end
	return {
		type = "scroll", id = if picking then "voiceVoices" else "voiceSettings",
		max_width = "infinity", max_height = "infinity", padding = decide.GAP,
		spacing = 12, children = rows,
		-- A link to one part of the page scrolls to its heading (M.settings_show).
		reveal = reveal,
		reveal_token = token,
	}
end

-- The parts of the Voice page a link can name, by a short key: the
-- heading's id and its words. (A part this pad does not offer now is not
-- on the page: the link then opens the page at its top.)
P.parts = {
	{ key = "recognition", id = "voiceRecogniseTitle", title = "Recognise speech" },
	{ key = "silence", id = "voiceQuietTitle", title = "Hands-free silence limit" },
	{ key = "pause", id = "voicePauseTitle", title = "Send after a pause" },
	{ key = "cue", id = "voiceCueTitle", title = "Listening cue" },
	{ key = "mute", id = "voiceTonesTitle", title = "Mute while listening" },
	{ key = "reply-voice", id = "voiceCurrentTitle", title = "Reply voice" },
	{ key = "source", id = "voiceSourceTitle", title = "Voice from" },
}

function M.settings_parts(): { any }
	return P.parts
end

-- A link opened the Voice page at one of its parts: it is scrolled to and
-- its heading tinted for a moment. False when there is no such part.
function M.settings_show(key: string): boolean
	for _, p in P.parts do
		if p.key == key then
			require("intoview").ask(P.key, p.id)
			return true
		end
	end
	return false
end

-- Whether a reply the system stopped waits to be taken up again: it says so,
-- and is not mistaken for one that was finished.
local function cut_off(c: any): boolean
	return V.cut ~= nil and V.cut.thread == c.thread_id
		and (S.audio_interrupted == true or (V.hold_until ~= nil and clock.uptime() < V.hold_until))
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
	-- The status line shows what a listen is waiting on, speaking, and
	-- failures that prevented a turn. That the microphone listens is said by
	-- the ring round its button, not by the line, which is then free for the
	-- chat's own news. Never whether a reply was spoken, nor which voice
	-- or route said it (speech_status_test.mjs holds this).
	if V.phase == "listening" then
		local t: any = c.turn or {}
		-- (Words said into a draft are not sent by the turn: it only ends.)
		local stopping = t.phase == "stopping"
		local mark = if S.can("level_meter") then "" else "🎙 "
		-- The countdown (the ring) says when the turn ends itself, and the
		-- words what it does then: send, or only stop where the words are the
		-- owner's to send (said into a draft, or into a message being edited).
		local ends = if t.fresh == false or c.editing ~= nil then "Stops on pause" else "Sends on pause"
		local counting = mark .. ends .. " · tap to cancel"
		local recovery = recovering(t)
		text = if recovery then recovery .. " · tap to cancel"
			elseif stopping then mark .. (if t.fresh == false then "Finishing…" else "Sending…")
			elseif not capturing(t) then (if clock.uptime() - (t.shut_at or t.tapped or 0) >= OPENING then mark .. "Starting…" else "")
			elseif t.left then counting
			else st.fallback or (if st.lost ~= nil and st.note == st.lost then st.note else nil) or hosted_unavailable() or ""
		-- (Said plainly where it can be seen: a microphone that is not yet
		-- open is what the owner must not speak into.)
		if text == mark .. "Starting…" then
			color = "accent"
			listening_line = true
		end
	elseif V.phase == "speaking" then
		local more = st.queued or 0
		-- Speaking once the host says it is heard. Until then nothing, or, when
		-- that is long, that it is on its way; the same tap stops it.
		local says = if M.preparing() then "🔊 Preparing" elseif M.sounding() then "🔊 Speaking" else nil
		text = if says then says .. (if more > 0 then " · " .. tostring(more) .. " more" else "") .. " · tap to stop" else ""
	elseif cut_off(c) then
		text = "🔊 Paused · tap to stop"
	elseif st.sticky and not c.turn and turn.waiting(c) then
		text = "Hands-free paused: " .. (voice_off() or turn.waiting(c) :: string) .. (if st.note then ". " .. st.note else "")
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

local ASKING = "Jevons is asking a question. Answer it, or hang up."

-- Whether a call's question is being put: the only listening is then its own
-- (call_listen), never a turn of the conversation.
function M.asking(): boolean
	return V.owner_call ~= nil and V.owner_call.take ~= nil
end

-- The owner asked for the turn by voice (ears.luau): as a tap on the idle
-- microphone, with whatever was said in the same breath as the turn's
-- first words. True when a turn took it. Nothing is asked of a
-- microphone that is already open, and a voice that is speaking stops.
-- hands_free: the owner's phrase also switches hands-free on, as a long
-- press on the microphone does (nothing changes when it is already on).
function M.talk(said: string?, hands_free: boolean?): boolean
	if not M.available() or voice_off() or not foreground() or S.chat == nil then
		return false
	end
	if M.call_closed() then
		S.show_toast("The call is muted. Unmute it to talk.", true)
		return false
	end
	if M.asking() then
		S.show_toast(ASKING, true)
		return false
	end
	local c = S.chat
	local function sticky_on()
		if not hands_free or state(c).sticky then return end
		turn.dispatch({ type = "hands_free" })
		if not V.owner_call and M.on_owner_hands_free then M.on_owner_hands_free(true) end
	end
	if V.phase == "listening" then
		sticky_on()
		return false
	end
	if not device_ok() and V.rec == nil then
		read_capability()
		return false
	end
	sticky_on()
	turn.dispatch({ type = "talk", said = said, voiced = true })
	return S.chat ~= nil and S.chat.turn ~= nil
end

-- What hands-free is as a call's voice begins, for the call's row: 0 off,
-- 1 on, 2 on with the draft held.
function M.hands_free_before(): number
	return turn.hands_free_chosen(S.chat)
end

local function call_quiet()
	if V.capture == nil then return end
	V.capture = nil
	host.stop_listening({ now = true })
	set_phase("idle")
end

-- The answered call uses the same output, microphone and ongoing voice
-- turns as hands-free. The greeting finishes before the first open mic.
-- muted and greeted are the call's row (owner_call.luau): a muted call opens
-- no microphone, and greeted is told once the greeting is over.
-- take, when given, is what the call does once the greeting is over, in
-- place of an open conversation (an alert or an ask, owner_call.luau).
-- greeted says whether the words were said through.
function M.call_start(reason: string, muted: boolean, greeted: (boolean) -> (), take: (() -> ())?): boolean
	-- (Closed first, whether or not the voice can take the call up.)
	if muted then turn.dispatch({ type = "call_mute" }) end
	if not M.available() or not foreground() or not S.chat then return false end
	local call: any = { greeting = reason ~= "", take = take }
	V.owner_call = call
	-- (An ask listens for itself: no turn of the conversation opens.)
	if not muted then turn.dispatch({ type = if take then "call_mute" else "call_start" }) end
	local function listen(said: boolean?)
		if V.owner_call ~= call then return end
		if call.greeting then
			call.greeting = false
			greeted(said == true)
		end
		if take then take() return end
		if M.call_closed() then return end
		if not M.talk(nil, true) and not M.listening() then
			call.failed = true
		end
	end
	if reason == "" or not speaks() then
		listen(false)
	else
		say(M.spoken_form(reason), "Jevons call", nil, nil, listen)
	end
	return true
end

-- An ask's own listen: what the owner says next goes to done and nowhere
-- else (on_speech), never to the conversation. It ends after a pause, with ""
-- when nothing is said, and after `limit` seconds however much is heard: a
-- radio or passengers never pause (3 more for the recogniser's last words).
local CALL = { pause = 1.8, wait = 9, limit = 20 }

function CALL.heard(cap: any)
	if V.capture ~= cap then return end
	V.capture = nil
	set_phase("idle")
	cap.done(cap.text)
end

function CALL.stop(cap: any)
	if V.capture ~= cap or cap.stopping then return end
	cap.stopping = true
	host.stop_listening()
	-- (A final that never comes: what was heard so far stands.)
	host.after(3, function() CALL.heard(cap) end)
end

function call_capture(ev: any)
	local cap = V.capture
	if ev.error ~= nil then
		V.capture = nil
		set_phase("idle")
		cap.done(nil)
		return
	end
	-- (The same words said again are no new speech: the pause runs on.)
	if type(ev.text) == "string" and trim(ev.text) ~= "" and trim(ev.text) ~= cap.text then
		cap.text = trim(ev.text)
		cap.n += 1
		local n = cap.n
		host.after(CALL.pause, function()
			if cap.n == n then CALL.stop(cap) end
		end)
	end
	if ev.final == true then CALL.heard(cap) end
end

function M.call_listen(done: (string?) -> ()): boolean
	if V.owner_call == nil or M.call_closed() or not M.available() or voice_off() or not foreground() then return false end
	if not hosted_on() and not device_ok() then return false end
	call_quiet()
	local cap = { done = done, text = "", n = 0 }
	V.capture = cap
	set_phase("listening")
	hear(hosted_on(), false, false)
	host.after(CALL.wait, function()
		if cap.n == 0 then CALL.stop(cap) end
	end)
	host.after(CALL.limit, function() CALL.stop(cap) end)
	return true
end

-- An ask's words, said whole before done. done is false when they could not
-- be said (muted, no voice, stopped).
function M.call_say(words: string, done: (boolean) -> ())
	local call = V.owner_call
	-- (The voice never took the call: nothing is said, and done still hears.)
	if call == nil then done(false) return end
	call_quiet()
	local function after(said: boolean?)
		if V.owner_call == call then done(said == true) end
	end
	if not speaks() then after(false) return end
	say(M.spoken_form(words), "Jevons call", nil, nil, after)
end

-- Whether the voice has taken up a call.
function M.call_taken(): boolean
	return V.owner_call ~= nil
end

function M.call_state(started: boolean): (string, string?, boolean)
	local call = V.owner_call
	local c = S.chat
	if not started then return "Connecting voice…", nil, false end
	if not call then return "Voice unavailable", "Could not start the call microphone.", false end
	if V.phase == "speaking" or call.greeting then return "Speaking", nil, true end
	if V.capture then return "Listening", nil, true end
	if M.call_closed() then return "Microphone muted", nil, true end
	if c and c.turn and V.phase == "listening" and capturing(c.turn) then return "Listening", nil, true end
	if c and (c.running == true or M.sending()) then return "Thinking", nil, true end
	local problem = voice_off() or (c and turn.waiting(c))
	if problem or call.failed then
		return "Voice unavailable", problem or "Could not start the call microphone.", true
	end
	return "Connecting voice…", nil, true
end

-- The call's row has just been written muted or not: the microphone follows.
function M.call_mute(muted: boolean)
	if muted then
		call_quiet()
		turn.dispatch({ type = "call_mute" })
		return
	end
	local call = V.owner_call
	if not call then return end
	if call.take then
		if not call.greeting then call.take() end
		return
	end
	turn.dispatch({ type = "call_start" })
	if not call.greeting then call.failed = not M.talk(nil, true) and not M.listening() end
end

-- A call is over. Nothing here opens the microphone, whatever the owner had
-- before it: hands-free comes back only by their tap (resume_hands_free).
function M.call_end()
	call_quiet()
	V.owner_call, V.talk_pending, V.tap_over = nil, nil, nil
	turn.dispatch({ type = "call_end" })
	M.stop()
end

-- Whether hands-free is on in the chat.
function M.hands_free_on(): boolean
	return S.chat ~= nil and state(S.chat).sticky == true
end

-- The owner's tap on "Resume hands-free" after a call: hands-free as they
-- had it, held over their draft when it was. False when it cannot be.
function M.resume_hands_free(held: boolean): boolean
	if not M.available() or voice_off() or not foreground() or not S.chat or M.call_closed() then return false end
	turn.dispatch({ type = "hands_free_restore", held = held })
	return M.hands_free_on()
end

function M.call_recover()
	turn.dispatch({ type = "call_recover" })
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
	elseif (id == "voice.talk" or id == "voice.talk.long_press") and S.mac_mic_taken == true and not S.mac_override then
		-- The owner touched the microphone while the Mac takes dictation: that
		-- is theirs to ask for, and stands until the Mac has stopped.
		S.mac_override = true
		log("the owner took the microphone back from the Mac's dictation")
		return M.action(id)
	elseif id == "voice.outage" then
		if P.check then
			M.cancel_check()
		elseif S.can("speech_outage_check") and M.buffers_audio() and S.settings and S.settings.section == P.key and not S.settings.child then
			if M.busy() or (c and state(c).sticky) or S.mic_held() or M.call_closed() or M.asking() then
				P.result = "Finish the current voice session before testing."
				return true
			end
			local check = { id = host.request_id() }
			P.check, P.result = check, nil
			host.listen({ hosted = true, direct = true, session = check.id, mend = true, check = check.id })
			-- Include permission, connection and finalization time. A hung host
			-- must not keep this check or its microphone alive indefinitely.
			host.after(30, function()
				if P.check ~= check then return end
				M.cancel_check()
				P.result = "The check timed out. Try again."
				host.invalidate()
			end)
		end
	elseif id == "voice.others" then
		if c then put_back(c) end
	elseif id == "voice.tidied" then
		if c then turn.dispatch({ type = "untidy" }) end
	elseif id == "voice.battery" and V.battery_limited then
		system.open_settings("app")
	elseif id == "voice.unavailable" then
		S.show_toast(NEEDS_UPDATE)
	elseif id == "voice.off" then
		-- Nothing: voice is off until hosted recognition can be used. Its
		-- row is read again now, in case it already can.
		read_capability()
	elseif id == "voice.talk" and c and c.turn then
		-- Finishing an open stream needs no new grant or status check.
		turn.dispatch({ type = "talk" })
	elseif id == "voice.talk.long_press" and c and state(c).sticky then
		-- Hands-free off is "stop speaking to me" too: the rest of the
		-- answer to the message it took is not said.
		turn.dispatch({ type = "hands_free" })
		release(c, "hands-free was turned off")
		if M.on_owner_hands_free then M.on_owner_hands_free(false) end
	elseif (id == "voice.talk" or id == "voice.talk.long_press") and M.call_closed() then
		-- A touch on the microphone in a muted call unmutes it, on its row,
		-- so that the call's screen says what the microphone does.
		if M.on_call_unmute and not M.on_call_unmute(id == "voice.talk.long_press") then
			return M.action(id)
		end
	elseif (id == "voice.talk" or id == "voice.talk.long_press") and M.asking() then
		S.show_toast(ASKING, true)
	elseif (id == "voice.talk" or id == "voice.talk.long_press") and voice_off() then
		-- Voice went off after the microphone was drawn: nothing listens.
		read_capability()
	elseif (id == "voice.talk" or id == "voice.talk.long_press") and not device_ok() and V.rec == nil then
		-- The Mac's recognition row has not been read, and the device may
		-- not stand in: the tap waits for it (read_capability).
		V.talk_pending = clock.uptime()
		S.show_toast("Checking speech recognition…")
		read_capability()
	elseif id == "voice.talk" then
		-- Listening: the final words follow from the host and are sent.
		-- Otherwise: the owner's turn begins (and any voice stops).
		turn.dispatch({ type = "talk" })
	elseif id == "chat.draft.focus" then
		turn.dispatch({ type = "draft_focus" })
		-- (Not consumed: the topics' strip reads the same focus.)
		return false
	elseif id == "chat.draft.blur" then
		turn.dispatch({ type = "draft_blur", idle = V.phase == "idle" })
	elseif id == "chat.draft.tap" then
		-- A tap on the message box while it is being dictated into, or its
		-- words wait to be sent: the owner wants to edit them first.
		turn.dispatch({ type = "draft_tap" })
	elseif id == "voice.talk.long_press" then
		turn.dispatch({ type = "hands_free", idle = V.phase == "idle" })
		if M.on_owner_hands_free and M.hands_free_on() then M.on_owner_hands_free(true) end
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
		log("voice from this device")
		say(VOICE_SAMPLE, "trying the device's voice")
	elseif id == "voice.source.hosted" then
		if V.hosted and V.hosted.available == true then
			set_choice(SOURCE_PREF, "hosted")
			log("voice from the hosted service")
		end
	elseif string.sub(id, 1, #HPICK_ACTION) == HPICK_ACTION or string.sub(id, 1, #HTEST_ACTION) == HTEST_ACTION then
		local picking = string.sub(id, 1, #HPICK_ACTION) == HPICK_ACTION
		local list = V.hosted_voices
		local v = type(list) == "table" and list[tonumber(string.sub(id, #(if picking then HPICK_ACTION else HTEST_ACTION) + 1)) or 0]
		if v and type(v.id) == "string" and hosted_on() then
			if picking then
				-- The choice is this pad's setting row, which the Mac adopts for
				-- all pads; it shows here at once (read_capability).
				log("hosted voice chosen", { voice = v.id })
				set_choice(HOSTED_VOICE_PREF, v.id)
				V.voice_pick = { id = v.id, name = v.name }
				if V.hosted then
					V.hosted.voice, V.hosted.name = v.id, v.name
				end
			else
				sample_hosted(v.id)
			end
		end
	elseif id == "voice.recognise.device" or id == "voice.recognise.network" or id == "voice.recognise.hosted" then
		local want = string.sub(id, #"voice.recognise." + 1)
		if want == "device" or (want == "network" and S.can("speech_network")) or (want == "hosted" and S.can("speech_hosted")) then
			set_choice(RECOGNITION_PREF, want)
			V.rec_down, V.rec_down_words, V.rec_down_retry = nil, nil, nil
			source_changed()
			log("recognise speech: " .. (if want == "hosted" then "with " .. rec_name() elseif want == "network" then "with " .. network_name() else "on this device"))
		end
	elseif id == "voice.voices" then
		read_capability()
	elseif id == "voice.gender.all" or id == "voice.gender.male" or id == "voice.gender.female" then
		V.gender = if id == "voice.gender.all" then nil else string.sub(id, #"voice.gender." + 1)
	elseif string.sub(id, 1, #LIMIT_ACTION) == LIMIT_ACTION then
		local l = tonumber(string.sub(id, #LIMIT_ACTION + 1))
		if l and table.find(HANDS_FREE_LIMITS, l) then
			set_choice(HANDS_FREE_LIMIT_PREF, l)
		end
	elseif id == "voice.tones.alerts" or id == "voice.tones.media" then
		facts.set_setting("mute_media", id == "voice.tones.media")
	elseif id == "voice.fallback.off" or id == "voice.fallback.device" then
		set_choice(FALLBACK_PREF, if id == "voice.fallback.device" then "device" else "off")
	elseif id == "voice.unavailable" then
		-- Nothing: the host cannot keep the audio on the device.
	elseif id == "voice.cue.on" or id == "voice.cue.off" then
		set_choice(CUE_PREF, id == "voice.cue.on")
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
	sync_mic()
end

-- A failing module cut the listen off: its row says so, before the chat
-- settles the turn (whose phase going idle would end it as stopped).
function M.dictation_cut_off(why: string)
	dictation_ended("interrupted", why)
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
	-- (Before the turn is interrupted: its phase going idle would end the
	-- row as stopped.)
	dictation_ended("interrupted", "a module failed")
	turn.interrupt()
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
--
-- car_mic: with one of the owner's cars connected (car.luau), or car mode
-- on, the host opens a Bluetooth route's microphone in voice-recognition
-- mode rather than as a call, so the car shows no call from the owner's own
-- number with a timer, and its media screen keeps Jevons's tile. The host
-- falls back to the call route by itself when the car refuses or opens no
-- audio, and says which it used (M.on_car_mic).
local function car_mic(): string?
	return if S.car_connected == true or S.in_car == true then "voice_recognition" else nil
end

local function notice(live: boolean): any
	return {
		channel = "Hands-free", title = "Jevons hands-free is live", paused = "Jevons hands-free is paused",
		["end"] = "End", live = live, routes = { "wired_headset", "usb_headset", "ble_headset", "bluetooth_sco",
			"wired_headphones", "builtin_speaker" }, car_mic = car_mic(),
	}
end

-- The car came or went (car.luau): the host is told how to open its mic.
function M.car_changed()
	if S.background_audio and V.car_mic ~= car_mic() then
		V.car_mic = car_mic()
		pcall(host.background_audio, notice(V.shown_live ~= false))
	end
end

-- How the host opened the car's microphone (app.on_car_mic): {route =
-- "voice_recognition" | "call", reason, how?, reopens, mode}. The service
-- log carries it, so a drive says which the car got and why.
function M.on_car_mic(info: any)
	if type(info) ~= "table" then return end
	local detail = { reason = tostring(info.reason or ""), reopens = info.reopens, mode = info.mode }
	if info.route == "voice_recognition" then
		detail.how = tostring(info.how or "")
		host.event(LOG, "car mic: voice-recognition", detail)
	else
		host.event(LOG, "car mic: call fallback", detail)
	end
end

local function session(on: boolean, final_tone: string?)
	if not S.can("background_audio") then return end
	if not on then
		local had = S.background_audio
		S.background_audio, S.audio_interrupted, V.warned, V.shown_live, V.session_at = nil, nil, nil, nil, nil
		if had then
			-- The media session is nowplaying.luau's: car mode keeps it for
			-- the steering wheel's button, anything else lets it go.
			now_playing()
			host.background_audio(nil, final_tone)
		end
		return
	end
	if S.background_audio or not foreground() or not S.chat then return end
	V.car_mic = car_mic()
	S.background_audio = host.background_audio(notice(true)) == true
	V.session_at = if S.background_audio then clock.uptime() else nil
	V.shown_live = if S.background_audio then true else nil
	if S.background_audio then
		now_playing()
	else
		S.show_toast("Hands-free needs microphone and notification access to continue when locked.", true)
	end
end

-- The notification follows the real state (notice): told only on a change.
-- The media session says the same, so a headset or watch shows paused too.
function show_live(c: any)
	if not S.background_audio or not c then return end
	local st = state(c)
	local live = st.sticky == true and not S.audio_interrupted and (c.turn ~= nil or turn.waiting(c) == nil)
		and not (c.turn and c.turn.phase == "suspended")
	if live == V.shown_live then return end
	V.shown_live = live
	pcall(host.background_audio, notice(live))
	now_playing()
end

-- Whether hands-free says it is live (show_live): nil without a session.
function M.live(): boolean?
	return V.shown_live
end

-- How long a media pause or stop is taken as the audio route settling
-- rather than the owner (car.luau): a headset or car pauses the player as
-- our call audio takes the route, within a second or so of the session.
M.MEDIA_SETTLE = 3

-- Seconds since this background session began (huge when there is none).
function M.session_age(): number
	if not V.session_at then return math.huge end
	return clock.uptime() - V.session_at
end

function M.on_audio_session(event: string)
	-- End on the microphone notification (or the car's own stop) is the owner
	-- saying stop, whether or not a chat is open to hear it.
	if event == "end" and M.on_owner_hands_free then M.on_owner_hands_free(false) end
	local c = S.chat
	if not S.background_audio or not c then return end
	if event == "end" or event == "failed" then
		-- An asynchronous clip cannot start once the grant has gone.
		if event == "failed" and not foreground() and cue_on() and not output_muted() and not V.warned then
			session(false, "prop_nack")
		end
		turn.dispatch({ type = "end_session", reason = if event == "failed" then "audio unavailable" else nil })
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
	if lifecycle ~= "active" then M.cancel_check() end
	-- A hot swap behind the keyguard inherits only a grant the host still holds.
	if S.can("background_audio") and not S.background_audio and S.chat and state(S.chat).sticky then
		local audio = host.background_audio()
		if audio and audio.held then
			S.background_audio, S.audio_interrupted = true, audio.interrupted
		end
	end
	if lifecycle ~= "active" then
		-- Speech heard before the app left is not the owner at the screen.
		V.speech_at = nil
		-- A late status response must not turn a tap from the previous
		-- foreground interval into a new listen after the owner returns.
		V.talk_pending = nil
		if not S.chat then
			hush(true)
		end
	end
	turn.dispatch({ type = "lifecycle", state = lifecycle })
	sync_awake()
	-- The host ends the media session with the audio when the app leaves
	-- the foreground without it: asked again, whole.
	now_playing(true)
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
turn.env.call_closed = function(): boolean
	return M.call_closed() or M.asking()
end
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
turn.env.buffers_audio = M.buffers_audio
turn.env.speech_resume = function(): boolean
	return S.can("speech_resume")
end
turn.env.can_listen = function(): boolean
	return not M.checking() and M.available() and voice_off() == nil
end
turn.env.device_ok = device_ok
turn.env.recogniser_unknown = function(): boolean
	return not device_ok() and V.rec == nil and S.can("speech_hosted") and not S.mac_away()
end
-- Whether the soft keyboard is up: true or false as the host says, nil when
-- it does not say (then focus alone is taken as the keyboard being up).
turn.env.keyboard = function(): boolean?
	if not host.screen then
		return nil
	end
	local ok, sc = pcall(host.screen)
	if not ok or type(sc) ~= "table" or type(sc.keyboard) ~= "table" or type(sc.keyboard.visible) ~= "boolean" then
		return nil
	end
	return sc.keyboard.visible
end
turn.env.voice_heard = voice_heard
turn.env.keys = function(): boolean
	return S.can("hardware_keys")
end
turn.env.active = foreground
-- An alert that is due closes a hands-free microphone that has heard
-- nothing and opens it again once the alert is over (soundturn.luau). With
-- the one microphone it need not: hands-free that has heard nothing holds
-- no sound back, and the alert plays over it.
soundturn.recorder(function()
	return V.phase == "listening" and not (duplex() and turn.waiting_to_hear())
end, function()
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
	hush(type(e) == "table" and e.keep == true, type(e) == "table" and e.unheard == true)
end)
turn.on("phase", function(e: any)
	-- A dictation lives as long as the listening does: whatever ended the
	-- listen (a send, a quiet limit, a tap, rotation, the app leaving the
	-- foreground, a voice about to speak) closes its row. Ends that send
	-- nothing get no final from the host, so this is where they are seen;
	-- a row left open reads to the service as a microphone still streaming
	-- (2026-12-23: a 2 min listen was reported as 10 min of silence).
	if e.phase == "idle" then
		dictation_ended("stopped")
	end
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
turn.on("composed", function(e: any)
	-- What a dictation left in the draft, tidied or not, onto its row beside
	-- what the recogniser wrote: the two ends of everything done to it here.
	if type(e.listen) == "string" and type(e.text) == "string" and #e.text <= RAW_MAX then
		facts.exec("UPDATE dictation SET composed = ?, cleanup = ? WHERE id = ?", { e.text, tonumber(e.tidy) or 0, e.listen })
	end
end)
turn.on("hear", function(e: any)
	hear(e.hosted == true, e.wait == true, e.carry == true)
end)
turn.on("stop_listening", function(e: any)
	if S.can("speech") or S.can("speech_hosted") then
		-- now: shut the microphone at once, its tail dropped (a host that
		-- predates it drains the tail as before).
		-- hold: the pause ended it, and its last words may show the owner was
		-- speaking again: the microphone is kept until that is known.
		if e.now then host.stop_listening({ now = true })
		elseif e.hold then host.stop_listening({ hold = true })
		else host.stop_listening() end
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
	sync_mic()
end)
turn.on("listening", function()
	if not S.background_audio or S.mac_unreachable or V.warned then return end
	if cue_on() and not output_muted() and host.tone then
		-- Shorter than the four 20 ms frames needed to open the speech link,
		-- even if the tone straddles a frame boundary.
		host.tone(soundturn.led({ hz = 880, ms = 40, volume = 0.18 }))
	end
end)
turn.on("settled", function(_e: any)
	sync_mic()
	if S.chat then
		show_live(S.chat)
	end
end)
turn.on("cue", function(e: any)
	if e.off then
		cue_off(e.failure, e.quiet)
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
	reopen(true)
end)
turn.on("any_locale", function(_e: any)
	V.any_locale = true
	log("no on-device speech model for " .. tostring(V.voices and V.voices.language) .. ": using the recogniser's own language")
end)
-- The car's "Recording stopped" is not left standing over a microphone open again.
turn.on("unsealed", function(_e: any)
	local car = require("car")
	if car.voice_notice then car.voice_notice(nil) end
end)
turn.on("unconfirmed", function(e: any)
	cue_off(true)
	local car = require("car")
	if S.in_car and car.voice_notice then car.voice_notice(e.text) end
end)
turn.on("sealed", function(_e: any)
	local car = require("car")
	if S.in_car and car.voice_notice then car.voice_notice("Recording stopped.") end
end)
turn.on("hosted_down", function(e: any)
	-- The hosted recogniser cannot be used just now (the owner turned it
	-- off on the Mac, no key, today's allowance is used, the Mac is out of
	-- reach, the microphone could not be opened for it): whatever the host
	-- called it, the device's own recogniser takes over, and the owner is
	-- told why. Never a second hosted attempt, and never the network
	-- recogniser. Hands-free retries sooner than a manual turn.
	local err = tostring(e.error)
	local kind = if e.failure == "unavailable" then "unavailable" else failure_kind(err)
	-- A transient link fault belongs to that listen. A tap (also the
	-- wake phrase in the car) must not disable the next one for a minute.
	if kind == "pacing" or (M.buffers_audio() and (kind == "link" or kind == "provider" or kind == "no_words")) then
		log("hosted recognition failed: " .. err, { kind = kind, off_s = 0 })
		return
	end
	V.rec_down_retry = if S.chat and state(S.chat).sticky then FREE_RETRY else HOSTED_RETRY
	V.rec_down = clock.uptime() + V.rec_down_retry
	V.rec_down_words = failure_words(kind, err)
	if kind == "unavailable" and S.in_car then
		local car = require("car")
		if car.voice_notice then car.voice_notice(V.rec_down_words) end
	end
	if S.chat then
		state(S.chat).fallback = if string.sub(err, 1, 7) == "hosted:"
			then rec_name() .. ": " .. trim(string.sub(err, 8)) .. ". Using this device."
			else rec_name() .. " could not be used. Using this device."
	end
	log("hosted recognition failed: " .. err, { kind = kind, off_s = V.rec_down_retry, shown = voice_off() })
end)

return M
