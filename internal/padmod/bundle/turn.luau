--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- A compose-and-send turn, as one state machine (🎯T155).
--
-- Everything that can write the draft, open or close the microphone, or put
-- a message on its way is an event here: a key typed, a tap, a hardware
-- key, words from a recogniser, a timer, the daemon's answer to a send, a
-- thread read, the sheet being covered, the app going behind, a new bundle
-- taking over. One reducer takes the state and an event and gives the new
-- state and a list of effects; nothing else changes that state, and the
-- reducer calls nothing on the host. The effects (listen, stop, post, a
-- timer, a bubble) are run afterwards by whoever registered for them
-- (voice.luau: the microphone; chat.luau: the transcript and the daemon).
-- The one act done inside an event is writing the owner's words as rows
-- (compose.luau), because whether a send happened is what its row says.
--
-- What the machine holds:
--   the draft and who controls it: the owner, or the voice turn that is
--     writing it (c.turn), which loses it at once to any edit;
--   the listening state of that turn, how it began (a tap, a held key,
--     hands-free) and how it is ending: on a final the recogniser confirmed,
--     or broken off (a failure, a deadline, a final nobody confirmed);
--   which conversation's draft that is (c.draft_of), at which revision of
--     its row (c.draft_rev). The rows are the truth of what is written and
--     what is sent (compose.luau): the machine keeps the draft's row at
--     every change, sends by writing the message's, and after anything that
--     may have cut it off, or at a start, takes both from the rows (settle);
--   every send that is a request (a topic's answer, a message with images,
--     an edit) and is not yet settled, by one identity (its name) that is
--     made with its bubble and kept through the request, a retry, the
--     daemon's answer and the thread read that brings the message back;
--   the topic as it stood when the send began;
--   a topic's answer (a tap on one of its options) as a send like any
--     other, whose identity is the answer itself: the topic, the question
--     it was asked under (ask_hash), the option and its words. It is
--     settled as every send is, by the daemon's answer or by a read that
--     brings the message back, whichever comes first, and only then is the
--     topic marked answered, against that question;
--   an edit of a message already sent (🎯T162): which message is open in
--     the composer and what was in the draft before it (c.editing), and the
--     note that tells the thread, which is one more entry of the outbox,
--     with a name of its own, never a bubble and never taken for a message.
--
-- The rules it keeps. voice_rules_test.mjs checks the first and the fourth
-- (nothing is sent but what the owner sent, and once) after every event of
-- long seeded random runs, with the hands-free rules; composer_rules_test.mjs
-- holds the second against a kill at every host call; the rest are scripted
-- cases (chat_test.mjs, jevons_test.mjs, edit_presentation_test.mjs,
-- voice_test.mjs). There was never a turn_property_test.mjs:
--   nothing is sent that the owner did not intend: an explicit send, or a
--     confirmed final in a turn they began and still control;
--   nothing they wrote is lost;
--   a recovering host keeps the audio and the turn owns its draft through
--     changes of network. It sends only after a confirmed end. A genuine
--     loss of the recording leaves its words to park when listening resumes;
--   a typed send is never refused because of sends before it;
--   a message is posted once and has one bubble;
--   a send posts all the images staged with it or none of them, and an
--     image staged is never dropped unseen: until the owner removes it, it
--     is on the composer, in a send on its way, in a bubble that says it
--     was not sent and sends it again with a tap, or in the thread;
--   an answer is noted against the question shown when it was sent;
--   the talk key is captured only while the chat is the sheet in front;
--   an edit is told to the thread once, is tried again until it is, shows
--     as not sent for as long as it is not, and neither holds up a send nor
--     is taken for one.
--
-- Every timer carries the generation it was set under (the turn's id, the
-- attempt's number, the press's number), and one that fires after its
-- generation has moved on does nothing.

local clock = require("clock")
local compose = require("compose")
local S = require("state")
local crop = require("crop")
local phrase = require("phrase")

local doubts = require("doubts")
local liveloc = require("liveloc")
local acknowledge = require("acknowledge")
local park = require("park")

local M = {}

-- The note the status line shows when the owner has not let the app use the
-- microphone (voice.luau makes a tap on it open the app's settings).
M.MIC_DENIED = "Microphone access is off. Tap here to open Settings and allow it."
-- What a tap is told when the microphone could not be opened for it (another
-- app has it): the next tap tries again, and nothing else is turned off.
M.MIC_BUSY = "The microphone is busy. Tap to try again."
-- What hands-free waits for after the same (M.waiting), and how long before
-- it tries the microphone again.
local MIC_WAIT = "waiting for the microphone"
local MIC_RETRY = 5

-- How long after the last new word a spoken turn is taken as finished and
-- sent, in seconds, unless the owner has chosen otherwise in the voice
-- settings. This is the one number to tune if dictation sends before the
-- owner has finished: they pause in the middle of a thought, and 2.5 was
-- too short for that. (The settings offer it as their first choice, so
-- the daemon's allowed values, voicePauses in internal/padauth/voice.go,
-- must hold it.)
local AUTO_SEND_QUIET = 3
-- How often a turn's clocks are counted, in seconds.
local TICK = 0.25
-- How long the host has to answer a stop with its last words before the
-- turn ends without them; the same for the hosted recogniser, whose last
-- words come from the network.
local STOP_GRACE = 1.5
-- Allow the capture tail and the hosted final. A recovering host also
-- monitors its replay; the pad pauses this deadline while it is mending.
local HOSTED_STOP_GRACE = 1.5 + 8 + 27 + 2 * TICK
-- A continuation is a new connection. Its first partial may arrive
-- later than the whole pause (3.84 s on the Fold, 22 December).
local FIRST_WORD_WAIT = 6
-- A hosted listen whose link drops is dialled again this many times in a
-- turn, after this long.
local HOSTED_REDIALS = 3
local HOSTED_REDIAL_DELAY = 0.5
local HOSTED_UNREACHED = "hosted: the Mac could not be reached for hosted recognition"
-- How soon listening starts again after the recogniser gave up on a
-- silence, and how many times in a row it may before it is a failure. A
-- recogniser that fails within FAILED_START of starting did not listen.
local RETRY_DELAY = 0.3
local MAX_RETRIES = 40
local FAILED_START = 5
-- How long a microphone opened by a tap or a key waits for a first word.
local QUIET_ROOM = 30
-- Cabin noise can keep a local detector open. Cap continuous hands-free
-- capture during an outage at the old recovery limit even in a noisy car.
local OUTAGE_CAPTURE = 120
-- What the owner is told when a dictation ends unconfirmed or cut off and so
-- is not sent: a failure is never silent.
local UNFINISHED = "Transcription did not finish, so this was not sent."
local NOTHING_CAME = "Nothing you said was transcribed, so nothing was sent."
local SEALED = "Recording stopped, so this was not sent."
local PARKED_HERE = " What was heard is saved as a parked draft."
local IN_DRAFT = " Check the draft before sending."
-- The owner's trial of the above (M.rehearse): how long it stays on unused,
-- and what the notice of a dictation it ended adds.
local REHEARSAL = 600
local REHEARSED = " This was the test you turned on."
-- The hardware key that talks, the volume step it makes otherwise, and how
-- long it is held before the hold is talking.
local TALK_KEY = "volume_down"
local TALK_KEY_STEP = -1
local TALK_HOLD = 0.4
-- The largest number a name's chance part takes.
local RANDOM_MAX = 2147483647
-- A revision of the words before it keeps its beginning and does not
-- shrink to less than this share; anything else is a new passage.
local SHRUNK = 0.5
local SAME_START = 3

M.AUTO_SEND_QUIET = AUTO_SEND_QUIET
M.TICK = TICK
M.TALK_KEY = TALK_KEY

local ECHOED = "Not sent: it sounded like the reply being read out. Send it if you said it."
local NOT_KEPT = "Not sent: this device could not save the message. Your words are still here; send again."
-- The box is not yet this conversation's draft (its row could not be read
-- from the device database, or the conversation changed under it). A send
-- does not wait for it (send_box); an edit does, since saving one puts back
-- what the draft set aside.
local NO_DRAFT = "Not saved: this conversation's draft is not ready on this device. Your words are still here; save again in a moment."
-- No conversation to send to, or no device database to write the message in:
-- the only sends of words that are refused.
local NO_CHAT = "Not sent: this chat has no conversation to send to yet. Your words are still here."
local EDITING = "Not saved: you are editing an earlier message. Check it, then save it."
local EDIT_EMPTY = "An edited message cannot be empty. Cancel to leave it as it was."
local EDIT_OPEN = "Save or cancel the edit you have open first."
local EDIT_ON_ITS_WAY = "That message's last edit is still on its way. Try again in a moment."
-- An edit's note is a row of the device's database (exchange.edit): it is
-- posted once and stays until the service lands it in the thread or refuses
-- it. Nothing on the pad times it out or sends it again; the service bounds
-- an unanswered one itself. A refused edit stays, not sent and saying so,
-- until the owner changes or discards it, or the chat shows the other
-- conversation (abandon).
-- How many refused edits are kept waiting for the owner; past this the
-- oldest goes.
local MAX_REFUSED = 16

-- The machine's own state, beside the open chat (S.chat: the draft, the
-- transcript, c.turn, c.voice). It outlives the sheet, and chat.luau
-- carries the first three across a hot swap (M.export, M.import):
--   outbox   the sends not yet settled, oldest first, each
--            {name, thread, text, topic_id, topic, attachments, gen,
--             failed, waiting, keep_topic, spoken}:
--              name     the key the daemon and T3 know the message by
--              topic    the topic as it stood when the send began (topics.snapshot)
--              gen      the attempt: a retry is the next one
--              failed   the attempt is over and may have reached T3 all the
--                       same: the same words again go under the same name
--              waiting  its bubble still shows as on its way
--            An edit's note is one of these too, told apart by `edit`:
--            {name, thread, text, edit = {ref, was}, gen, waiting, refused,
--             status, why}:
--              text     what the message now reads
--              ref      the message edited: T3's message id, or its item id
--              was      what the thread has it as
--              refused  the daemon will not take it as it is: it waits for
--                       the owner to change or discard it
--            An entry that took the composer's words carries the revision of
--            the draft it took (rev). Plain messages are never here.
--   legacy   plain messages an earlier bundle held here and never wrote as
--            rows: their words go back to their conversation's draft (adopt)
--   under    the topic each plain message was sent under, by its name, until
--            it lands: {[name] = topics.snapshot, or false}
--   seq      counts names
--   turns    counts voice turns
--   epoch    moves on whenever something scheduled to listen again must not
--   press    the talk key's press under way: {n, t, timer, talking, stepped, turn}
--   presses  counts presses
--   front    the app is in front (false once a lifecycle event said not)
--   visible  the chat is the sheet in front
--   ready    it can send
--   rehearsal  the next dictation is to give up, as a test the owner turned
--            on, until this time (M.rehearse); nothing keeps it over a restart
--   can_talk the talk key would open the microphone now
--   captured the host was last asked for the talk key
local Z: any = { outbox = {}, legacy = {}, under = {}, seq = 0, turns = 0, epoch = 0, presses = 0, visible = false, ready = false, can_talk = false, captured = false }
M.state = Z

-- What the reducer may ask about the world: answers only, no acts. voice
-- and chat fill these in; without them the machine sends typed words and
-- never listens.
local env: any = {
	now = function(): number
		return clock.uptime()
	end,
	pause = function(): number
		return AUTO_SEND_QUIET
	end,
	quiet_limit = function(): number
		return 0
	end,
	hosted = function(): boolean
		return false
	end,
	relocale = function(): boolean
		return false
	end,
	confirms = function(): boolean
		return false
	end,
	speech_resume = function(): boolean
		return false
	end,
	-- Whether the open microphone has just heard what may be the owner
	-- beginning to speak, before any word of it is back (voice.luau).
	voice_heard = function(): boolean
		return false
	end,
	-- Whether a call holds the microphone closed (voice.call_closed): nothing
	-- may listen until the owner unmutes it.
	call_closed = function(): boolean
		return false
	end,
	can_listen = function(): boolean
		return false
	end,
	-- Whether the recogniser to listen with is not yet known: the owner's
	-- hosted one has not said whether it is there (the app or bundle just
	-- started) and the device's may not stand in. A wait, not a failure.
	recogniser_unknown = function(): boolean
		return false
	end,
	keys = function(): boolean
		return false
	end,
	active = function(): boolean
		return true
	end,
	noise = function(_text: string): boolean
		return false
	end,
	echo = function(_c: any, _text: string): boolean
		return false
	end,
	-- Whether the words are a voice command, and taking one (voicecmd.luau,
	-- set by the app).
	command = function(_text: string): boolean
		return false
	end,
	take_command = function(_text: string): boolean
		return false
	end,
	-- keep: only asks, leaving the hand-over for the send that follows.
	dictated = function(_c: any, _text: string, _keep: boolean?): boolean
		return false
	end,
	-- Where the transcript stands as the owner begins composing: the highest
	-- position on the page and the run then going ("" when none), or nil
	-- when it is not known (voice.luau). Kept with the draft, and with the
	-- message it becomes, so the replies that land while they compose are
	-- told from those they could already have heard.
	began = function(_c: any): (number?, string)
		return nil, ""
	end,
	-- Whether the reply to this send will be spoken here: true, false, or nil
	-- when it is not known (voice.luau). Kept on the message.
	speaker = function(_c: any, _dictated: boolean?): boolean?
		return nil
	end,
	-- Whether the device's own recogniser may listen when the hosted one
	-- is not the one listening (voice.luau: not when the owner chose
	-- hosted recognition and to have voice off while it is unavailable).
	device_ok = function(): boolean
		return true
	end,
	-- Whether the soft keyboard is up: nil when the host does not say.
	keyboard = function(): boolean?
		return nil
	end,
	-- Whether a message can be written for this chat now: it shows a
	-- conversation and the device database is open (the row is the send).
	can_send = function(_c: any): boolean
		return false
	end,
	topic = function(_c: any): any?
		return nil
	end,
	-- Why a send of the draft may not start now (an image still uploading):
	-- words to show, or nil.
	refuse = function(_c: any, _shared: { string }): string?
		return nil
	end,
	-- Whether the daemon takes edits of sent messages.
	can_edit = function(_c: any): boolean
		return false
	end,
	-- What an earlier bundle kept on the device (chat.luau), taken up once
	-- into the rows and then deleted: {seq, outbox}, or nil.
	journal = function(): any?
		return nil
	end,
	retire_journal = function() end,
	random = function(): number
		-- (At most the largest 32-bit integer: a Luau built for 32-bit
		-- integers, as the asm build in T3 Code's plugin frame is, refuses a
		-- larger bound, and the send with it.)
		return math.random(1, RANDOM_MAX)
	end,
}
M.env = env

local function trim(s: string): string
	return (string.gsub(s, "^%s*(.-)%s*$", "%1"))
end

-- Words put after words. What the owner typed is never altered to make
-- room for them: a space goes between only where there is no white space
-- already, so words said after a return start the new line.
local function join(prefix: string, heard: string): string
	if prefix == "" then
		return heard
	elseif heard == "" then
		return prefix
	elseif string.find(prefix, "%s$") or string.find(heard, "^%s") then
		return prefix .. heard
	end
	return prefix .. " " .. heard
end

-- Words put into text, between what stands before the place and what stands
-- after it, both exactly as they are (punctuation after stays against them).
local function splice(before: string, words: string, after: string): string
	local text = join(before, words)
	if after == "" then
		return text
	elseif text == "" or string.find(after, "^[%.,;:!%?%)%]]") then
		return text .. after
	end
	return join(text, after)
end

local function first_word(s: string): string
	return string.lower(string.match(s, "^[%p%s]*([^%s%p]*)") or "")
end

local function same_start(a: string, b: string): boolean
	local n = math.min(#a, #b, SAME_START)
	return n > 0 and string.sub(a, 1, n) == string.sub(b, 1, n)
end

-- Whether a result begins a new passage and does not revise the last.
local function new_passage(earlier: string, text: string): boolean
	return not same_start(first_word(earlier), first_word(text)) or #text < #earlier * SHRUNK
end

-- Whether a failure of a hosted listen is the microphone's: the host could
-- not open it, as when another app has it. That says nothing of the hosted
-- recogniser, so it is never a reason to turn voice off.
function M.mic_failure(err: string): boolean
	local e = string.lower(err)
	return e == "unavailable" or e == "audio_failed" or string.find(e, "microphone", 1, true) ~= nil
end

-- Whether a recogniser failure is one no retry will cure.
local function hopeless(err: string): boolean
	return err == "denied" or err == "unavailable" or string.find(err, "without the network", 1, true) ~= nil
end

local function vstate(c: any): any
	if type(c.voice) ~= "table" then
		c.voice = {}
	end
	return c.voice
end

-- What was dictated (🎯T1487). handed is the last turn's words alone. said
-- is every word dictated into the box since it was last empty, in the
-- order heard, whatever the owner has since made of the draft: a message
-- is often dictated in several turns, and a correction is read against
-- all of them (chat.luau, dictation_correction). A turn's words take the
-- place of its own earlier ones, so a turn handed over twice is there once.
-- Past MAX_SAID nothing is kept: a part would call the rest typed.
-- parts: the dictations those words came from, in the order heard, each
-- {id, from, to}: the dictation's own id (voice.luau, the listen's) and
-- where its words sit in said, in bytes (-1: not found there). They go
-- with the message as rows of their own (dictation_message).
local MAX_SAID = 4000
local MAX_PARTS = 64
local function say(st: any, t: any, heard: string)
	local id = if type(t) == "table" then t.id else nil
	if id == nil or st.said_turn ~= id then
		st.said_base, st.said_turn = st.said or "", id
		st.parts_base = st.parts
	end
	local all = join(st.said_base or "", heard)
	st.said = if #all <= MAX_SAID then all else nil
	local parts: { any } = if type(st.parts_base) == "table" then table.clone(st.parts_base) else {}
	local from = #all - #heard + 1
	for _, p in (if type(t) == "table" and type(t.parts) == "table" then t.parts else {}) :: { any } do
		local a, b = string.find(all, p.words, from, true)
		if a and b then
			from = b + 1
		end
		table.insert(parts, { id = p.id, from = if a then a - 1 else -1, to = if b then b else -1 })
	end
	st.parts = if st.said ~= nil and #parts > 0 and #parts <= MAX_PARTS then parts else nil
end
local function hand(st: any, t: any, heard: string)
	st.handed = heard
	say(st, t, heard)
end
local function forget_said(st: any)
	st.said, st.said_base, st.said_turn = nil, nil, nil
	st.parts, st.parts_base = nil, nil
end

-- The words dictated into each message this pad sent, by its name, in
-- memory only (as doubts.luau keeps the doubted ones): what an edit of
-- that message is read against. Gone when the app restarts.
local SAID_KEPT = 50
local said_of: { [string]: string } = {}
local said_order: { string } = {}
local function keep_said(name: any, said: any)
	if type(name) ~= "string" or name == "" or type(said) ~= "string" or said == "" or #said > MAX_SAID then
		return
	end
	if said_of[name] == nil then
		table.insert(said_order, name)
	end
	said_of[name] = said
	while #said_order > SAID_KEPT do
		said_of[table.remove(said_order, 1) :: string] = nil
	end
end

-- What a listen brings besides words: the words the recogniser was
-- unsure of (no audio: the host keeps none). A listen's doubts are everything it
-- has doubted so far, so each event replaces the last; they join the
-- turn's when that listen ends.
local function collect(t: any, ev: any)
	-- Each transcript replaces the previous one. The hosts omit the
	-- doubts field when every word is now confident.
	if type(ev.text) == "string" or ev.final == true then
		t.live_doubts = if type(ev.doubts) == "table" then ev.doubts else nil
	end
	if ev.final == true or ev.error ~= nil then
		if type(t.live_doubts) == "table" then
			t.doubts = t.doubts or {}
			for _, word in t.live_doubts do
				table.insert(t.doubts, word)
			end
		end
		t.live_doubts = nil
	end
end

-- The turn's dictation, as send keeps it with the message: nil when the
-- host doubted no word.
local function dictation_of(t: any): any?
	if type(t.doubts) == "table" or type(t.live_doubts) == "table" then
		local doubts: { any } = {}
		for _, list in { t.doubts or {}, t.live_doubts or {} } do
			for _, word in list do
				table.insert(doubts, word)
			end
		end
		return { doubts = doubts }
	end
	return nil
end

local function word_count(s: string): number
	local _, n = string.gsub(s, "%S+", "")
	return n
end

-- Where the caret is in the draft, as the machine knows it: c.caret =
-- {a, b}, byte offsets of the selection's ends (a == b: a caret), or nil
-- for the end of the text. It is learnt from the host's field events
-- ("selection"), and from the machine's own writes: after a typed edit, the
-- end of what changed; after words dictated and left unsent, their end.
-- Dictation goes in at the caret and replaces the selection, as a keyboard
-- would; it is added at the end only when that is where the caret is.

-- A byte offset moved back to the start of the character it falls in.
local function boundary(s: string, at: number): number
	at = math.clamp(math.floor(at), 0, #s)
	while at > 0 and at < #s do
		local b = string.byte(s, at + 1)
		if b >= 0x80 and b < 0xC0 then
			at -= 1
		else
			break
		end
	end
	return at
end

-- The byte offset of an offset a host counts in UTF-16 units (Android's).
local function from_units(s: string, units: number): number
	local n, i = 0, 1
	while i <= #s and n < units do
		local b = string.byte(s, i)
		local len = if b < 0x80 then 1 elseif b < 0xE0 then 2 elseif b < 0xF0 then 3 else 4
		n += if len == 4 then 2 else 1
		i += len
	end
	return math.min(i - 1, #s)
end

-- The caret's range in the draft as it stands, in bytes.
local function caret_range(c: any): (number, number)
	local draft: string = c.draft or ""
	if type(c.caret) ~= "table" then
		return #draft, #draft
	end
	local a = boundary(draft, tonumber(c.caret[1]) or #draft)
	local b = boundary(draft, tonumber(c.caret[2]) or a)
	return math.min(a, b), math.max(a, b)
end

-- Whether an offset is between words, not inside one.
local function between_words(s: string, at: number): boolean
	if at <= 0 or at >= #s then
		return true
	end
	return string.find(string.sub(s, at, at), "[%s%p]") ~= nil or string.find(string.sub(s, at + 1, at + 1), "[%s%p]") ~= nil
end

-- Where the caret is after the owner changed the draft by hand: at the end
-- of what changed (the text before and after it is as it was). A host
-- that reports the caret says so itself just after ("selection"); this is
-- for one that does not. What changed is not always certain (a letter
-- typed beside the same letter): of the two readings, the one that leaves
-- the caret between words is taken, and otherwise the later one, since
-- typing is mostly at the end.
local function edit_caret(old: string, new: string): any
	local limit = math.min(#old, #new)
	-- As much unchanged text before the change as there can be.
	local p = 0
	while p < limit and string.byte(old, p + 1) == string.byte(new, p + 1) do
		p += 1
	end
	local q = 0
	while q < limit - p and string.byte(old, #old - q) == string.byte(new, #new - q) do
		q += 1
	end
	local late = boundary(new, #new - q)
	-- As much unchanged text after it as there can be.
	local q2 = 0
	while q2 < limit and string.byte(old, #old - q2) == string.byte(new, #new - q2) do
		q2 += 1
	end
	local early = boundary(new, #new - q2)
	local at = if not between_words(new, late) and between_words(new, early) then early else late
	return if at >= #new then nil else { at, at }
end

-- The words a turn heard, and the draft as it writes it: what stood before
-- the caret when the turn began, the words, what stood after. Until there
-- are words the draft is exactly as it was, a selection included; once
-- there are, they take the selection's place. Each partial and final of
-- the turn changes that span and nothing else.
local function heard_words(t: any): string
	return join(t.done or "", t.heard or "")
end
local function turn_words(t: any): string
	local heard = heard_words(t)
	if heard == "" and t.original ~= nil then
		return t.original
	end
	-- (prefix: a turn carried across from a bundle before the caret.)
	return splice(t.before or t.prefix or "", heard, t.after or "")
end

-- Where the caret goes with the draft as a turn that the owner moved the caret
-- in left it, or as it is written now: before the words it has not moved; at
-- or after them it has moved with the text (as the host moves its own).
local function moved_caret(c: any, t: any): any
	local moved = t.moved
	local draft: string = c.draft or ""
	local shift = if moved.a >= #(t.before or "") then #draft - moved.len else 0
	local a, b = boundary(draft, moved.a + shift), boundary(draft, moved.b + shift)
	return if a >= #draft then nil else { a, b }
end

-- Where the caret is left by a turn that ended with its words in the
-- draft: after them, when text follows; else at the end.
local function leave_caret(c: any, t: any)
	local heard = heard_words(t)
	if c.draft ~= t.expect then
		return
	end
	if type(t.moved) == "table" then
		-- The owner moved the caret while the turn listened: it is where
		-- they put it.
		c.caret = moved_caret(c, t)
		return
	end
	if heard == "" then
		return
	end
	if (t.after or "") == "" then
		c.caret = nil
	else
		local at = #join(t.before or t.prefix or "", heard)
		c.caret = { at, at }
	end
end

local function same_list(a: any, b: any): boolean
	local x: { any } = if type(a) == "table" then a else {}
	local y: { any } = if type(b) == "table" then b else {}
	if #x ~= #y then
		return false
	end
	for i, v in x do
		if y[i] ~= v then
			return false
		end
	end
	return true
end

-- The images staged on the composer (c.attachments: the daemon's handles,
-- each with what it is cropped to (crop.luau), in the order they go).
local function attachments_of(c: any): { any }
	return if type(c.attachments) == "table" then c.attachments else {}
end

local function find_send(name: any): (any?, number?)
	for i, e in Z.outbox do
		if e.name == name then
			return e, i
		end
	end
	return nil, nil
end

-- The first letter of a send's name says what kind of send it is, and T3
-- keeps the name at the end of the message's id, so every pad that reads
-- the message back knows it by T3's own record, never by its text: the
-- owner's own words (typed or dictated), or something the pad sent for
-- them (a tapped answer). Edits' notes ("e") never come back as messages.
local WORDS_LETTER = "p"
local ANSWER_LETTER = "a"
local EDIT_LETTER = "e"
-- What T3's id for every pad's message holds (notify/thread.go: t3SendInfix
-- and padRequestPrefix).
local PAD_SEND = ":thread-send:jevons-pad-"

-- Whether a message of the owner's was sent by the pad on their behalf (a
-- tapped answer, from the topic card or a notification) rather than in
-- their own words: such a message is a note in the transcript, never a
-- bubble of speech. m: a transcript message, by the answer it carries,
-- the name it was sent under, or T3's id for it.
-- The name this pad gave a message it sent: on its bubble (m.name) until
-- the thread has it, and then the end of its id. nil for any other.
function M.name_of(m: any): string?
	if type(m) ~= "table" then
		return nil
	end
	if type(m.name) == "string" and m.name ~= "" then
		return m.name
	end
	if type(m.message_id) == "string" and string.find(m.message_id, PAD_SEND, 1, true) then
		return string.match(m.message_id, "%-([^%-]+)$")
	end
	return nil
end

function M.from_pad(m: any): boolean
	if type(m) ~= "table" then
		return false
	end
	if type(m.answer) == "table" then
		return true
	end
	local name = if type(m.name) == "string" then m.name else nil
	if name == nil and type(m.message_id) == "string" and string.find(m.message_id, PAD_SEND, 1, true) then
		-- (Only a pad's message is named so: one the owner typed in T3
		-- itself has an id of T3's own, which may end any way at all.)
		name = string.match(m.message_id, "%-([^%-]+)$")
	end
	return name ~= nil and string.sub(name, 1, 1) == ANSWER_LETTER
end

-- Whether a message T3 holds is the one a send was named for: the daemon
-- names a pad's message "…-<the pad's key>" (padRequestID, notify/thread.go).
function M.names(message_id: any, name: any): boolean
	if type(message_id) ~= "string" or type(name) ~= "string" or name == "" then
		return false
	end
	local tail = "-" .. name
	return #message_id > #tail and string.sub(message_id, -#tail) == tail
end

-- A name for a send: its kind, the thread position it was written at, a
-- number no other send of this run shares, and chance. No "-", which ends
-- the daemon's own part of the message's id.
local function new_name(c: any, letter: string): string
	Z.seq += 1
	return letter .. tostring(c.next or 0) .. "n" .. tostring(Z.seq) .. "r" .. tostring(env.random())
end

-- Whether the app is in front: by the last lifecycle event, and by what
-- the host has said otherwise.
local function front(): boolean
	return Z.front ~= false and env.active()
end

-- Input still belongs to the front window. Audio belongs to an explicitly
-- held conversation, even without a window. A tap or key never inherits it.
function M.audio_available(): boolean
	return not S.audio_interrupted and (front() or S.background_audio == true)
end

local function may_dictate(how: string): boolean
	return Z.visible and M.audio_available() and (front() or how == "free")
end

local function fx(out: { any }, effect: any)
	table.insert(out, effect)
end

local function log(out: { any }, what: string, detail: any?)
	fx(out, { type = "log", what = what, detail = detail })
end

-- Tidying (phrase.tidy): a dictation's words are tidied once, as they
-- settle in the draft, and never while they are still coming. What it
-- changed is kept on the box (st.tidied) as {was, now}: the least of the
-- words that holds every change, with a few words either side to find it
-- by. That is the whole of the undo, and what a command is read from: the
-- words as they were heard (untidied), so tidying can never make a
-- command of what was not one, nor unmake one.
local TIDY_CONTEXT = 3
local MAX_TIDIED = 8
local function narrowed(was: string, now: string): (string, string)
	local limit = math.min(#was, #now)
	local p = 0
	while p < limit and string.byte(was, p + 1) == string.byte(now, p + 1) do
		p += 1
	end
	local q = 0
	while q < limit - p and string.byte(was, #was - q) == string.byte(now, #now - q) do
		q += 1
	end
	-- Out to whole words, and TIDY_CONTEXT more of them, on both sides.
	for _ = 0, TIDY_CONTEXT do
		while p > 0 and not string.find(string.sub(was, p, p), "%s") do p -= 1 end
		while p > 0 and string.find(string.sub(was, p, p), "%s") do p -= 1 end
	end
	while p > 0 and not string.find(string.sub(was, p, p), "%s") do p -= 1 end
	for _ = 0, TIDY_CONTEXT do
		while q > 0 and not string.find(string.sub(was, #was - q + 1, #was - q + 1), "%s") do q -= 1 end
		while q > 0 and string.find(string.sub(was, #was - q + 1, #was - q + 1), "%s") do q -= 1 end
	end
	while q > 0 and not string.find(string.sub(was, #was - q + 1, #was - q + 1), "%s") do q -= 1 end
	return string.sub(was, p + 1, #was - q), string.sub(now, p + 1, #now - q)
end

-- Where a tidied passage still stands in the text as tidying left it: its
-- last place there, or nil once the owner has changed it.
local function tidied_at(text: string, now: string): (number?, number?)
	local first, last = nil, nil
	local from = 1
	while now ~= "" do
		local a, b = string.find(text, now, from, true)
		if not a then break end
		first, last = a, b
		from = a + 1
	end
	return first, last
end

-- The text with every tidied passage that still stands put back as it was
-- heard, the newest first.
local function untidied(st: any, text: string): string
	local list = st.tidied
	if type(list) ~= "table" then
		return text
	end
	for i = #list, 1, -1 do
		local a, b = tidied_at(text, list[i].now)
		if a and b then
			text = string.sub(text, 1, a - 1) .. list[i].was .. string.sub(text, b + 1)
		end
	end
	return text
end

-- The words a listen leaves in the draft: tidied, unless the owner has
-- typed over them (as_is). listen is the dictation's own id,
-- which the words are kept against as they stood (voice.luau, composed)
-- and which the message they go in will name (say, parts).
local function settled(c: any, out: { any }, t: any, words: string, listen: any): string
	local now = words
	if not t.as_is and words ~= "" then
		local tidy, changes = phrase.tidy(words)
		if changes then
			now = tidy
			local st = vstate(c)
			local was, left = narrowed(words, now)
			local list: { any } = if type(st.tidied) == "table" then st.tidied else {}
			table.insert(list, { was = was, now = left, changes = changes })
			while #list > MAX_TIDIED do
				table.remove(list, 1)
			end
			st.tidied = list
			-- (How many places, never the words.)
			log(out, "dictation tidied", { changes = #changes, rules = phrase.TIDY })
		end
	end
	if type(listen) == "string" and listen ~= "" and trim(now) ~= "" then
		t.parts = t.parts or {}
		local last = t.parts[#t.parts]
		if last and last.id == listen then
			last.words = now
		else
			table.insert(t.parts, { id = listen, words = now })
		end
		fx(out, { type = "composed", listen = listen, text = now, tidy = if t.as_is then 0 else phrase.TIDY })
	end
	return now
end

-- A send the owner asked for that cannot begin: said on the sheet and in the
-- pad log, never swallowed (2026-12-24: a Send on the Fold did nothing, with
-- no row written and no word why).
local function refuse_send(c: any, out: { any }, why: string, detail: string): boolean
	if c ~= nil and c.mirror then
		c.error = why
	end
	log(out, "send refused: " .. detail, { thread = if c then c.thread_id else nil, draft_of = if c then c.draft_of else nil })
	return false
end

-- Hands-free and its held draft are this device's facts: a setting row
-- in the device database (facts.luau, sqlpipe), so a hot swap, an app
-- restart or an update finds them as they were (voice simplification step
-- 6). Written on every change, read once when a module starts without
-- them (present). A host without the device database keeps them for the
-- run only.
local HANDS_FREE_FACT = "jevonsHandsFree"
local function remember(st: any?)
	local ok, facts = pcall(require, "facts")
	if ok and facts.ready() then
		pcall(facts.set_setting, HANDS_FREE_FACT, if not st or not st.sticky then "off" elseif Z.owner_call then "call" elseif st.held then "held" else "on")
	end
end
local function recalled(): any
	local ok, facts = pcall(require, "facts")
	if not ok or not facts.ready() then return nil end
	-- "off", "on", or "held" (on, with the owner's draft held).
	-- (pcall: a host whose database has no setting table, and no prefs, as
	-- the chat's own tests run, has nothing to say.)
	local read, v = pcall(facts.setting, HANDS_FREE_FACT, HANDS_FREE_FACT)
	if not read then return nil end
	return if v == "off" or v == "on" or v == "held" or v == "call" then v else nil
end

-- What the owner has hands-free set to, as a number a row can keep: 0 off,
-- 1 on, 2 on with the draft held. Asked as a call takes the microphone.
function M.hands_free_chosen(c: any): number
	local st = if c then c.voice else nil
	if st and st.sticky then return if st.held then 2 else 1 end
	if Z.hands_free == false then return 0 end
	local fact = recalled()
	return if fact == "held" then 2 elseif fact == "on" then 1 else 0
end

-- The selection belongs to the pad. Only the toggle and the owner's
-- silence limit change it. A covered chat or a failed listen merely waits.
local function hands_free(st: any, out: { any }, on: boolean, why: string?, tone: string?, quiet: boolean?)
	st.sticky, Z.hands_free = on, on
	-- (tone: the last sound of a background session, played as it is let go.)
	fx(out, { type = "session", on = on, tone = tone })
	st.held, st.draft_focused, st.keyboard_at, st.retry_at, st.retry_why, st.failures = nil, nil, nil, nil, nil, nil
	-- st.ended is read by the owner (the status line, the lock screen, the
	-- car): what they did themselves is logged and not told back to them.
	local told = if why and string.sub(why, 1, 10) ~= "the owner " then why else nil
	st.ended = if on then nil else "Hands-free off" .. (if told then ": " .. told else "")
	remember(st)
	log(out, if on then "hands-free on" else "Hands-free off" .. (if why then ": " .. why else ""))
	-- (quiet: a tap alone, where the device has one.)
	if not on then fx(out, { type = "cue", off = true, quiet = quiet }) end
end

-- How long after the draft becomes the owner's the hands-free cue says so.
local HELD_NOTICE = 4
-- What hands-free says while the draft is held (M.waiting).
local HELD = "the draft is yours, tap the microphone to go on"
-- What hands-free says while the Mac takes dictation (S.mac_dictating).
local MAC_DICTATION = "Mac dictation"
local MAX_BACKOFF_STEPS = 4

-- Whether the owner is editing the draft, by what the host says, never by a
-- memory of it: the caret is in the draft (focus, until its blur) and the
-- keyboard has been up for FOCUS_CLAIM seconds. A touch alone is nothing:
-- the host reports a finger going down on the box, which a scroll of the
-- transcript, a cheek or a pocket gives as readily as a reach to edit, and
-- each one ended a hands-free listen (2026-12-22, 20:58, 21:00 and 21:03,
-- after the tap was made to lapse). Words the owner types end it at once
-- (an edit). A host that does not say whether the keyboard is up has focus
-- alone count.
local FOCUS_CLAIM = 3

local function editing_draft(st: any): boolean
	local keyboard = env.keyboard()
	if not st.draft_focused or keyboard == false then
		st.keyboard_at = nil
		return false
	end
	st.keyboard_at = st.keyboard_at or env.now()
	return env.now() - st.keyboard_at >= FOCUS_CLAIM
end

-- Hands-free has one pause that is kept: st.held = "draft", the draft is
-- the owner's (they edited it, or it holds words only they can send). It
-- is set once, on the edge, and only the owner clears it: the toggle, a
-- tap on the microphone, a send, or an empty draft. Everything else that
-- keeps the microphone shut is worked out on each beat (M.waiting) and
-- never stored, so no two reasons can take turns being "the" pause (21:13,
-- 21:49 and 22:24 on 2026-12-22) and none outlives its cause.
local function hold(st: any, out: { any }, why: string)
	st.adopt = nil
	if not st.sticky or st.held then return end
	st.held = "draft"
	remember(st)
	fx(out, { type = "timer", name = "paused", delay = HELD_NOTICE, event = { type = "pause_notice" } })
	log(out, "hands-free paused (" .. why .. ")")
end

-- The owner cleared the held draft.
local function release(st: any)
	if st.held then
		st.held = nil
		remember(st)
	end
end

-- Why hands-free is not listening, worked out now; nil when nothing
-- stands in its way (or it is off). The ring, the status line, the lock
-- screen and the car read this, never a stored reason.
function M.waiting(c: any): string?
	if not c then return nil end
	local st = c.voice
	if not st or not st.sticky then return nil end
	if env.call_closed() then return "the call is muted" end
	if st.held then return HELD end
	if not Z.visible then return "the chat is not in front" end
	if S.mac_dictating() then return MAC_DICTATION end
	if S.mic_elsewhere or S.audio_interrupted then return "another app is using the microphone" end
	if not front() and not S.background_audio then return "the app is in the background" end
	if S.background_audio and S.mac_away() and not (env.buffers_audio and env.buffers_audio()) then return "the Mac is unreachable" end
	if not env.can_listen() or env.recogniser_unknown() then
		return "waiting for recognition"
	end
	if env.now() < (st.retry_at or 0) then
		return st.retry_why or "waiting for recognition"
	end
	return nil
end

-- Words or attachments wait in the draft, and only the owner can send
-- them. With the app in front that is a pause. Behind the keyguard, or
-- with the app behind another, they cannot: a pause would leave the lock
-- screen saying hands-free is live while nothing listens, for good. It
-- ends instead, audibly; what is in the draft stays there. While a call
-- or another app has the audio, the ending tone could not be heard: it
-- pauses (the notice says so) and the open after the audio is back ends
-- it then, audibly.
local function wait_for_owner(st: any, out: { any }, why: string)
	if S.background_audio and not front() and not S.audio_interrupted then
		hands_free(st, out, false, why, "prop_nack")
	else
		hold(st, out, why)
	end
end

-- A listen that failed: the next is tried after a backoff (st.retry_at),
-- which M.waiting reads. Nothing is stored as a pause.
local function failed(st: any, _out: { any })
	if not st.sticky then return end
	st.failures = math.min((st.failures or 0) + 1, MAX_BACKOFF_STEPS)
	st.retry_at = env.now() + RETRY_DELAY * 2 ^ (st.failures - 1)
	st.retry_why = nil
end

-- Whether the talk key would open the microphone, and so whether the host
-- is asked for it: only while the chat is the sheet in front and can send,
-- on a host that hands its keys over, with the app in front.
local function recapture(out: { any })
	local want = Z.visible and Z.ready and S.chat ~= nil and env.keys() and env.can_listen() and front()
	Z.can_talk = want
	if not want and Z.press and Z.press.timer then
		-- A hold that had not yet become talking does not become it later:
		-- from here the key is a volume key.
		Z.press.timer = false
		fx(out, { type = "untimer", name = "hold" })
	end
	if want ~= Z.captured then
		Z.captured = want
		fx(out, { type = "capture", on = want })
	end
end

-- Asks the host to listen for the turn, now or after a delay. It is a new
-- listen: what the one before it had heard and not made final is all that
-- will ever come of those words, so they are kept as heard. (Left as words
-- still being revised, the next listen's first words would be taken for a
-- revision of them whenever they began alike, and written over them.)
-- Words still provisional that no final will be taken for (a redial, an
-- audio cut, a new passage): they are settled here, tidied, and the draft
-- is written with them, so that a Send from any of those states carries
-- the same words a tap on the draft would leave. A draft the owner has
-- changed is not touched.
local function settle_heard(c: any, out: { any }, t: any)
	local words: string = t.heard or ""
	if words == "" then
		return
	end
	local ours = c.draft == t.expect
	t.done = join(t.done or "", if ours then settled(c, out, t, words, t.listen) else words)
	t.heard = ""
	if ours then
		c.draft = turn_words(t)
		t.expect = c.draft
	end
end

-- A session that ended without making its words final, in a host that does
-- not hear the audio again (the device's own recogniser failing, an app from
-- before MendedLink, a bundle swapped under a listen): what is known of them
-- is kept, and the turn is broken: it does not send itself.
local function keep_unconfirmed(c: any, out: { any }, t: any)
	if (t.heard or "") ~= "" then
		settle_heard(c, out, t)
		t.broken = true
	end
end

local put_words_away: (c: any, out: { any }, why: string) -> ()

-- A dictation was broken off: its words are in the box, unsent. If the owner
-- does nothing with them they are not theirs to deal with (clear_broken).
local function leave_broken(c: any, t: any)
	if t.fresh ~= false and not c.editing and trim(c.draft or "") ~= "" then
		vstate(c).broken = c.draft
	end
end

-- The owner speaks again, or hands-free is about to listen: words a broken
-- dictation left, and nobody has touched, are parked, so what is said now is
-- a message of its own and goes by itself. (Hands-free turned on over them
-- by the owner is their word that they are wanted: st.adopt.)
local function clear_broken(c: any, out: { any })
	local st = vstate(c)
	local words = st.broken
	if words == nil then return end
	st.broken = nil
	if c.turn or c.editing or st.adopt or c.draft ~= words or #attachments_of(c) > 0
		or type(c.thread_id) ~= "string" or c.thread_id == "" then
		return
	end
	if park.put(c.thread_id, trim(words), "", "") then
		put_words_away(c, out, "words of a dictation that was broken off were parked")
	end
end

local finish: (c: any, out: { any }, certain: boolean) -> ()

-- What to say of a dictation that is not sent because it did not come whole.
-- After an end nobody confirmed, words that are all this dictation's are put
-- by as a parked draft, so they are never mistaken for a finished message;
-- words typed into, or an edit of a message, stay where they are.
local function tell_lost(c: any, out: { any }, t: any, heard: string, ours: boolean): string
	local what = t.limit or (if t.full then SEALED elseif heard == "" then NOTHING_CAME else UNFINISHED)
	local words = trim(c.draft or "")
	if t.limit or heard == "" or not ours or words == "" then
		return what
	end
	if t.unconfirmed and not t.full and t.fresh ~= false and not c.editing and #attachments_of(c) == 0
		and type(c.thread_id) == "string" and c.thread_id ~= "" and park.put(c.thread_id, words, "", "") then
		put_words_away(c, out, "words of a dictation that ended unconfirmed were parked")
		return what .. PARKED_HERE
	end
	return what .. IN_DRAFT
end

-- Voice is off (env.device_ok): the owner chose hosted recognition, it
-- cannot be used, and they would rather have no voice than the device's
-- recogniser. The turn ends unsent; whatever it heard stays in the draft
-- for the owner to send or fix by hand. Only an empty draft can reopen.
local function voice_off(c: any, out: { any }, why: string)
	local t = c.turn
	local st = vstate(c)
	settle_heard(c, out, t)
	c.draft = turn_words(t)
	t.expect = c.draft
	t.reason = why
	-- (Voice off says its own reason, and leaves the words in the box.)
	t.voice_off = true
	failed(st, out)
	finish(c, out, false)
	fx(out, { type = "stop_listening" })
end

-- Starts the listen now: hosted when it can be, else the device's own,
-- which only listens where the owner allows it (env.device_ok). This is
-- the one place a turn asks the host to listen.
local close_turn: (c: any, out: { any }, reason: string) -> ()

-- The microphone of the listen before is shut, and the next has yet to say
-- it is open ({started}): what shows the microphone goes by this
-- (voice.luau), never by a listen having been asked for.
local function shut(t: any)
	if t.open then t.open, t.shut_at = nil, env.now() end
end

local function listen_now(c: any, out: { any })
	local t = c.turn
	-- The one place a listen begins: whatever led here, a muted call ends it.
	if env.call_closed() then
		close_turn(c, out, "the call is muted")
		return
	end
	t.hosting = env.hosted()
	t.mending = nil
	shut(t)
	if not t.hosting and env.recogniser_unknown() and vstate(c).sticky then
		-- (A hands-free turn carried into a module that has yet to hear from
		-- the Mac: it waits, paused once, and the first beat after the
		-- answer opens again. Not a failure with its backoff.)
		close_turn(c, out, "waiting for recognition")
		return
	end
	if not t.hosting and not env.device_ok() then
		voice_off(c, out, "voice is off: hosted recognition cannot be used")
		return
	end
	t.heard_at = env.now()
	-- wait: a hands-free turn nobody has spoken in yet. The host listens
	-- for a voice itself and sends nothing until there is one (🎯T1519).
	-- After words it streams as ever: the pause is counted from them.
	fx(out, { type = "hear", hosted = t.hosting, wait = t.how == "free" and not t.first, carry = t.continuation == true })
end

local function hear(c: any, out: { any }, delay: number?)
	local t = c.turn
	keep_unconfirmed(c, out, t)
	shut(t)
	t.hears = (t.hears or 0) + 1
	if delay then
		fx(out, { type = "timer", name = "hear", delay = delay, event = { type = "hear", turn = t.id, n = t.hears } })
	else
		listen_now(c, out)
	end
end

local function start_turn(c: any, out: { any }, how: string)
	local st = vstate(c)
	clear_broken(c, out)
	release(st)
	st.ended, st.retry_at, st.retry_why = nil, nil, nil
	-- A turn the owner starts outranks the caret left in the draft: the
	-- claim to be editing comes back only with a new focus or an edit
	-- (2026-12-22 21:44:55: four taps on the microphone after an edit each
	-- ended within a quarter second as "editing the draft").
	st.draft_focused, st.keyboard_at = nil, nil
	-- adopt: the owner turned hands-free on over words in the draft. The
	-- turn writes after them, and sends them with what is said.
	-- ("keep": the words are ones this pad stopped listening over and may
	-- not all be meant for Jevons; the turn writes after them and never
	-- sends itself.)
	local kept = st.adopt == "keep"
	local adopt = st.adopt ~= nil and st.adopt ~= false
	st.adopt = nil
	if adopt then c.caret = nil end
	-- unheard: a reply of which nothing has sounded yet is not stopped by
	-- this, only put off until the turn is over (voice.luau, hush).
	fx(out, { type = "hush", unheard = true })
	Z.turns += 1
	local draft: string = c.draft or ""
	local from, to = caret_range(c)
	c.turn = {
		id = Z.turns,
		how = how,
		phase = "listening",
		-- The conversation the words are for: if the chat shows another by
		-- the time they are ready, they are not sent.
		thread = c.thread_id,
		-- The range the turn writes into, fixed here: the text before the
		-- caret and the text after it (or after the selection, which the
		-- first words replace).
		original = draft,
		-- Whether the turn began on an empty box. Only such a turn sends
		-- itself: words said into a draft that already holds something are
		-- an edit of it, and an edit goes when the owner sends it.
		fresh = not kept and (adopt or trim(draft) == ""),
		before = string.sub(draft, 1, from),
		after = string.sub(draft, to + 1),
		done = "",
		heard = "",
		expect = c.draft,
		held = how == "key",
		-- broken: some of what was said may not be in it (a host that could
		-- not hear it again): it is not sent.
		broken = false,
		cancel = false,
		silent = 0,
		waited = 0,
		retries = 0,
		redials = 0,
		hears = 0,
		tapped = env.now(),
	}
	-- (Hands-free listens again by itself at once: what it has to say of the
	-- dictation it lost stays until the owner takes a turn or sends.)
	if how ~= "free" or st.note ~= st.lost then st.note, st.lost = nil, nil end
	st.fallback = nil
	fx(out, { type = "phase", phase = "listening" })
	log(out, "listening", { pause = env.pause(), sticky = st.sticky == true, how = how })
	fx(out, { type = "cue", sent = false })
	hear(c, out)
	-- Voice may be off as the listen is asked for (hosted recognition the
	-- owner will not fall back from, and the Mac not yet answering, as a
	-- bundle restores into a hands-free turn): hear ends the turn then, and
	-- it has no tick to keep. (2026-12-22: turn:890 refused the served bundle.)
	if c.turn == nil then
		return
	end
	fx(out, { type = "timer", name = "tick", delay = TICK, event = { type = "tick", turn = c.turn.id } })
end

-- Closes the microphone at once, sending nothing: the turn is over and what
-- the host says from now on is nobody's. The words it heard stay in the
-- draft, and are remembered as dictated.
function close_turn(c: any, out: { any }, reason: string)
	local t = c.turn
	if not t then
		return
	end
	if (t.heard or "") ~= "" then
		-- No final will be taken for these words: they settle as they are
		-- now, tidied while the draft is still the turn's to write. Once the
		-- owner has changed it (they typed), the words stand as they were
		-- last written there, and are kept as that (composed) all the same.
		local ours = c.draft == t.expect
		if not ours then t.as_is = true end
		local now = settled(c, out, t, t.heard, t.listen)
		if ours then
			t.done = join(t.done or "", now)
			t.heard = ""
			c.draft = turn_words(t)
			t.expect = c.draft
		end
	end
	if trim(heard_words(t)) ~= "" then
		hand(vstate(c), t, heard_words(t))
		vstate(c).dictation = dictation_of(t)
	end
	leave_caret(c, t)
	c.turn = nil
	fx(out, { type = "untimer", name = "tick" })
	fx(out, { type = "untimer", name = "hear" })
	fx(out, { type = "phase", phase = "idle" })
	-- Nothing is sent, so nothing of the microphone's tail is wanted: it
	-- shuts now (now = true), not after the half second a send keeps for
	-- the last word. Usually a sound is about to start (a reply), and the
	-- microphone must not still be recording under it.
	fx(out, { type = "stop_listening", now = true })
	log(out, "listening ended: " .. reason .. ", not sent", { reason = reason, sent = false })
end

-- The pad stops a listen for a reason of its own (a voice about to speak,
-- the Mac's dictation, the link gone): that is not the owner reaching for
-- the draft, so it never holds hands-free as an edit does. Words this turn
-- was writing after stay in the box, and the next listen writes after them.
-- contaminated: they may not all be meant for Jevons, so that listen never
-- sends itself.
local function interrupt_turn(c: any, out: { any }, reason: string, contaminated: boolean?)
	local t = c.turn
	if not t then return end
	local st = vstate(c)
	local ours = c.draft == t.expect
	close_turn(c, out, reason)
	if ours and st.sticky and not st.held and trim(c.draft or "") ~= "" then
		st.adopt = if t.fresh == true and not contaminated then true else "keep"
	end
end

-- The audio went elsewhere (a call, another app recording, a duck or a
-- passing loss of focus) under a hands-free turn: the microphone closes at
-- once and the turn stays, words, fresh and all, so that what the owner
-- says after it appends and the turn can still send itself. Closing it
-- would leave words the owner cannot send from a locked phone and nothing
-- that ever listens again. Words not yet final are settled (tidied): only the
-- audio at the instant of the cut is lost.
local function suspend(c: any, out: { any }, why: string)
	local t = c.turn
	if t.phase == "suspended" then return end
	settle_heard(c, out, t)
	c.draft = turn_words(t)
	t.expect = c.draft
	t.phase, t.held, t.resuming, t.mending = "suspended", false, nil, nil
	fx(out, { type = "untimer", name = "tick" })
	fx(out, { type = "untimer", name = "hear" })
	fx(out, { type = "phase", phase = "idle" })
	fx(out, { type = "stop_listening" })
	log(out, "listening suspended: " .. why, { words = word_count(heard_words(t)) })
end

-- The owner reached for the draft, or can no longer see it: it is theirs.
-- Listening stops at once, the draft keeps everything heard so far,
-- hands-free waits, and from there
-- it is an ordinary message that goes only when the owner sends it.
local function take_over(c: any, out: { any }, reason: string, owners: boolean?)
	local st = vstate(c)
	Z.epoch += 1
	-- (owners false: the turn ends for a reason that is not an edit, the
	-- chat covered or the draft sent; the draft is not held for it.)
	if owners ~= false then hold(st, out, reason) end
	if not c.turn then
		return
	end
	close_turn(c, out, reason)
	fx(out, { type = "consider" })
end

-- The composer and the rows (compose.luau). c.draft, c.attachments and
-- c.editing are the box as the owner sees it; c.draft_of is the conversation
-- it is for, c.draft_rev the revision of that conversation's draft it was
-- last kept as, and c.kept what that revision holds (nil: not known). The
-- box is never shown for a conversation it was not written in.

-- A shared stage belongs to the current draft. Keep the other pad's
-- pictures in the shared row until Send takes them. Copying them into
-- every local draft on each render would resurrect removed pictures.
function M.shared_handles(c: any): ({ string }?, { [string]: boolean }?)
	if host.chat_query == nil or type(c.thread_id) ~= "string" or c.thread_id == "" then
		return {}
	end
	local ok, rows = pcall(host.chat_query, "SELECT * FROM picture WHERE thread_id = ? AND message_id = ''", { c.thread_id })
	if not ok or type(rows) ~= "table" then
		return nil
	end
	local out: { string } = {}
	local present: { [string]: boolean } = {}
	for _, row in rows do
		local h = if type(row) == "table" then row.hash else nil
		if type(h) == "string" and h ~= "" then
			present[h] = true
			if not (c.dropped and c.dropped[h]) then
				-- (With the crop the other pad gave it. A replica made before
				-- crops has no such column.)
				table.insert(out, if type(row.crop) == "string" and row.crop ~= "" then h .. "#" .. row.crop else h)
			end
		end
	end
	-- Once the replica has cleared the old stage, the same bytes can
	-- appear in a new draft, including one started on the other pad.
	if c.dropped then
		for h in c.dropped do
			if not present[h] then
				c.dropped[h] = nil
			end
		end
	end
	return out, present
end

-- What is kept of the box.
local function record_of(c: any): any
	local t = c.turn
	local st = vstate(c)
	local text: string = c.draft or ""
	local heard = if t then heard_words(t) elseif trim(text) == "" then "" elseif type(st.handed) == "string" then st.handed else ""
	-- An earlier message open to be edited (🎯T162): the box holds its
	-- words, and what was being written before is put aside in it. Kept
	-- with the box, so that a box that comes back after the app was killed
	-- comes back as that edit, never as a new message holding its words.
	local ed = c.editing
	return {
		text = text,
		editing = if ed then { ref = ed.ref, was = ed.was, stash = ed.stash, note = ed.note,
			attachments = if type(ed.attachments) == "table" then table.clone(ed.attachments) else nil } else nil,
		-- Being dictated, or left by a dictation that was broken off.
		voice = t ~= nil or (st.broken ~= nil and st.broken == text),
		heard = heard,
		attachments = if #attachments_of(c) > 0 then table.clone(attachments_of(c)) else nil,
	}
end

-- Whether two records hold the same words, images and edit.
local function same_words(a: any, b: any): boolean
	local x: any, y: any = a.editing or {}, b.editing or {}
	return a.text == b.text and same_list(a.attachments, b.attachments) and x.ref == y.ref
		and (x.stash or "") == (y.stash or "") and same_list(x.attachments, y.attachments)
end

local function is_blank(r: any): boolean
	return trim(r.text) == "" and not r.editing and (r.attachments == nil or #r.attachments == 0)
end

local BLANK = { text = "", voice = false, heard = "" }

local function put_pictures_back(c: any, pictures: any, at: number?)
	for _, ref in pictures or {} do
		c.put_back = c.put_back or {}
		c.put_back[crop.hash(ref)] = at or true
	end
end

function M.putting_back(c: any, handle: string, removed_at: number): boolean
	local at = c.put_back and c.put_back[handle]
	return at == true or (type(at) == "number" and removed_at < at)
end

-- Empties the box: its words are in a message, or put away in their row.
local function empty_box(c: any)
	c.draft, c.caret, c.attachments, c.editing = "", nil, nil, nil
	c.began = nil
	-- (A picture whose taking was not written goes with the box: its row
	-- still says it is on its way, and it is taken again from there.)
	c.joins = nil
	c.put_back = nil
	local st = vstate(c)
	st.note, st.handed, st.dictation = nil, nil, nil
	st.tidied = nil
	forget_said(st)
end

-- Puts a record in the box. Words that were being dictated come back as
-- words, unsent: nothing listens again and nothing is sent until the owner
-- does it, and if they speak instead, those words are parked (clear_broken).
local function fill_box(c: any, out: { any }, r: any)
	empty_box(c)
	local st = vstate(c)
	c.draft = r.text
	c.attachments = if r.attachments then table.clone(r.attachments) else nil
	c.editing = if r.editing then table.clone(r.editing) else nil
	-- A kept picture supersedes an older removal. A newer removal may
	-- still have to take the picture out of the kept revision.
	put_pictures_back(c, c.attachments, r.updated_at)
	if c.editing then put_pictures_back(c, c.editing.attachments, r.updated_at) end
	if trim(r.text) ~= "" then
		st.handed = if r.heard ~= "" then r.heard else nil
		-- (The row keeps the last turn's words; earlier turns went with the app.)
		st.said = st.handed
		if r.voice then
			-- Only a box that is all dictation. Said into words the owner had
			-- typed, it is their draft, and stays where it is.
			st.broken = if not c.editing and trim(r.text) == trim(r.heard) then r.text else nil
			log(out, "a dictation the app was restarted over came back as an unsent draft", { chars = #r.text })
		end
	end
end

-- Keeps the box as the next revision of its conversation's draft, if it is
-- not what is kept already. False when it is not kept.
local function keep(c: any): boolean
	if c.draft_of == nil then
		return false
	end
	local record = record_of(c)
	if is_blank(record) then
		c.began = nil
	else
		-- Composing began when the box went from empty to words, and that
		-- moment stands for as long as there are words (a restart finds it
		-- in the row).
		local b = c.began
		local was = c.kept
		if b == nil and was and not is_blank(was) and was.began_over ~= nil then
			b = { over = was.began_over, run = was.began_run or "" }
		end
		if b == nil then
			local over, run = env.began(c)
			if over ~= nil then
				b = { over = over, run = run }
			end
		end
		c.began = b
		record.began_over, record.began_run = if b then b.over else nil, if b then b.run else ""
	end
	local joins = if type(c.joins) == "table" and #c.joins > 0 then c.joins else nil
	local put_back = c.put_back
	if put_back then
		local spent = compose.removals_put_back(c.draft_of, put_back)
		if not spent then return false end
		if #spent > 0 then
			joins = if joins then table.clone(joins) else {}
			for _, id in spent do table.insert(joins, id) end
		end
	end
	if not joins and c.kept and same_words(c.kept, record) and c.kept.voice == record.voice and c.kept.heard == record.heard
		and c.kept.began_over == record.began_over then
		c.put_back = nil
		return true
	end
	record.joins = joins
	-- Until the write is known to have been made, what the row holds is not.
	c.kept = nil
	for _ = 1, 2 do
		local rev = (c.draft_rev or 0) + 1
		if compose.keep(c.draft_of, rev, record) then
			c.draft_rev, c.kept = rev, record
			if c.dropped and put_back then
				for hash in put_back do c.dropped[hash] = nil end
			end
			c.joins, c.put_back, record.joins = nil, nil, nil
			return true
		end
		-- A write that was made and then cut off moved the row on.
		local row = compose.draft(c.draft_of)
		if not row then
			return false
		end
		c.draft_rev = row.rev
	end
	return false
end

-- The words in the box with nothing left in it but the owner's images: what
-- parking and clearing do, which are not a send. A dictation under way ends
-- first and its words are kept, the owner's now (a draft is never left
-- listening after it was put away). The box holds an earlier message's words
-- while one is being edited: that is not the owner's draft to park or clear
-- (they have Cancel and Discard), so nothing is done then.
function put_words_away(c: any, out: { any }, why: string)
	local st = vstate(c)
	c.draft, c.caret, c.began = "", nil, nil
	st.note, st.handed, st.dictation = nil, nil, nil
	forget_said(st)
	-- An empty box holds nothing: hands-free listens again, as after a send.
	release(st)
	keep(c)
	log(out, why, {})
end

-- Parks the draft: its words are written down as a parked draft first, and only
-- then does the box give them up, so they are never in neither place. about and
-- about_name are the card selected, as the chat knows it. Whether it parked.
local function park_box(c: any, out: { any }, ev: any): boolean
	if c.editing or type(c.thread_id) ~= "string" or c.thread_id == "" then
		return false
	end
	if c.turn then
		take_over(c, out, "the owner parked the draft", false)
	end
	local words = trim(c.draft or "")
	if words == "" then
		return false
	end
	if not park.put(c.thread_id, words, tostring(ev.about or ""), tostring(ev.about_name or "")) then
		return false
	end
	put_words_away(c, out, "the draft was parked")
	return true
end

-- Brings a parked draft back to the box. When the box holds words, they are
-- parked in its place (with the card ev.about, ev.about_name that was
-- selected for them), so that neither is lost: the two trade places. The
-- chat selects the parked draft's card again (chat.luau). The parked draft
-- that came back, or nil.
local function unpark_box(c: any, out: { any }, id: string, ev: any): any?
	if c.editing or type(c.thread_id) ~= "string" or c.thread_id == "" then
		return nil
	end
	local back = park.find(c.thread_id, id)
	if not back then
		return nil
	end
	if c.turn then
		take_over(c, out, "the owner brought back a parked draft", false)
	end
	local now = trim(c.draft or "")
	if now ~= "" and not park.put(c.thread_id, now, tostring(ev.about or ""), tostring(ev.about_name or "")) then
		return nil
	end
	if not park.release(back) then
		return nil
	end
	local st = vstate(c)
	c.draft, c.caret, c.began = back.text, nil, nil
	st.note, st.handed, st.dictation = nil, nil, nil
	forget_said(st)
	keep(c)
	log(out, "a parked draft was brought back", { chars = #back.text, traded = now ~= "" })
	return back
end

-- A conversation's draft as its row and the sends say: the row, whether that
-- revision is spent, and what is still the owner's to send (now). Spent by a message that names its
-- revision, or by a request that does (an edit saved, a message with
-- images), which puts back what the edit had set aside.
local function draft_row(thread: string): any?
	local row = compose.draft(thread)
	if not row then
		return nil
	end
	local words = table.clone(row)
	row.now, row.kept, row.spent = words, words, false
	if row.sent then
		row.now, row.kept, row.spent = BLANK, BLANK, true
	end
	for _, e in Z.outbox do
		if e.thread == thread and e.rev == row.rev and row.rev > 0 then
			local ed = row.editing
			row.spent = true
			row.now = if ed then { text = ed.stash or "", voice = false, heard = "", attachments = ed.attachments } else BLANK
		end
	end
	return row
end

-- What an earlier bundle held outside the rows goes into them: its one
-- draft, and plain messages it never wrote, whose words go back to the owner
-- and are never sent for them. Whether that is done, and whether an earlier
-- bundle kept a draft.
local function adopt(out: { any }, thread: string, old_state: any): (boolean, boolean)
	local legacy = if host.legacy_composer then host.legacy_composer() else nil
	local old = if type(old_state) == "table" then old_state else legacy and legacy.session
	local ok, had = compose.adopt(thread, old, legacy and legacy.pref)
	if not ok then
		return false, had
	end
	while #Z.legacy > 0 do
		local e = Z.legacy[1]
		local written = compose.written(e.name)
		if written == nil then
			return false, had
		end
		if not written and not compose.give_back(tostring(e.thread or thread), { id = e.name, text = tostring(e.text), voice = false, heard = "", attachments = e.attachments }) then
			return false, had
		end
		table.remove(Z.legacy, 1)
	end
	if legacy then
		host.legacy_composer("retire")
	end
	env.retire_journal()
	return true, had
end

-- The box is for a conversation the chat no longer shows: it is kept with
-- that conversation, and emptied. c.put_away says what became of it, for the
-- notice (chat.luau): {text, kept}.
local function put_away(c: any, out: { any })
	if c.turn then
		close_turn(c, out, "the conversation changed")
	end
	local kept = keep(c)
	local record = record_of(c)
	c.put_away = if is_blank(record) then nil else { text = record.text, kept = kept }
	empty_box(c)
	c.draft_of, c.draft_rev, c.kept = nil, nil, nil
end

-- The chat now knows which conversation it shows: the box is that one's
-- draft. Anything put in the box before that was known follows it.
local function take_up(c: any, out: { any })
	local thread = c.thread_id
	local ok, had = adopt(out, thread, c.old_state)
	local row = if ok then draft_row(thread) else nil
	if not row then
		return -- asked again at the next event; the sheet says it is not ready
	end
	if c.old_state and had and c.draft ~= row.now.text then
		-- A state saved by a bundle that kept its draft elsewhere, older than
		-- that draft: the kept one is the owner's.
		c.turn = nil
		empty_box(c)
	end
	c.old_state, c.unsure = nil, nil
	local box = record_of(c)
	c.draft_of, c.draft_rev, c.kept = thread, row.rev, row.kept
	if is_blank(box) then
		fill_box(c, out, row.now)
	elseif not is_blank(row.now) and box.text ~= row.now.text then
		fill_box(c, out, row.now)
		c.draft = row.now.text .. "\n" .. box.text
	end
end

-- Something may have been cut off between a row and the box, or the box is
-- from a saved state: the row says which of the two stands.
local function reconcile(c: any, out: { any })
	local row = draft_row(c.draft_of)
	if not row then
		return
	end
	local older = c.unsure == "restored" and row.rev > (c.draft_rev or 0)
	local spent: boolean = row.spent
	local box = record_of(c)
	c.unsure = nil
	c.draft_rev, c.kept = row.rev, row.kept
	if spent and c.error == NOT_KEPT then
		c.error = nil
	end
	if older or (spent and same_words(box, row)) then
		-- (Words written since the row are a draft of their own, and stand.)
		c.turn = nil
		fill_box(c, out, row.now)
	end
end

-- Run before every event: the box is the draft of the conversation shown,
-- as the rows have it.
local function settle(c: any, out: { any })
	if c.unsure and c.draft_of ~= nil then
		reconcile(c, out)
		fx(out, { type = "rows" })
	end
	if c.draft_of ~= c.thread_id then
		if c.draft_of ~= nil then
			put_away(c, out)
		end
		if c.thread_id ~= nil then
			take_up(c, out)
			fx(out, { type = "rows" })
		end
	end
end

-- Sends the box: one statement writes the message and spends the revision
-- of the draft it is. Nothing is sent, and nothing leaves the box, unless
-- that row is there.
local function send_box(c: any, out: { any }, words: string, by_voice: boolean): boolean
	-- The box is kept as its draft's next revision when it is that draft, so
	-- the message can name (and so spend) it. When it is not yet (the row
	-- could not be read, or the conversation changed under it), the message
	-- is still written: it names no revision, and a draft holding these same
	-- words is spent by it (compose.draft). Nothing about the draft is a
	-- reason to write nothing (🎯T1540).
	local linked = c.draft_of == c.thread_id and keep(c)
	if not linked then
		log(out, "send without the draft's revision", { thread = c.thread_id, draft_of = c.draft_of })
	end
	local pictures = attachments_of(c)
	-- The same words and pictures already on their way in this conversation
	-- (written here or on another pad, the thread does not have them yet, or
	-- whether it does is unknown): nothing is written on this Send.
	local same = compose.on_its_way_same(c.thread_id, words, pictures)
	if same and c.same_ok ~= words then
		-- The words stay where the owner wrote them: a retyped message can be
		-- meant. They are shown the one on its way, and a second Send of the
		-- same words is the owner choosing a new message of its own.
		c.same_ok = words
		log(out, "send held: the same words are already on their way", { id = same.id, delivery = compose.delivery(same) })
		fx(out, { type = "already_sent", name = same.id, delivery = compose.delivery(same) })
		return false
	end
	c.same_ok = nil
	local st = vstate(c)
	local handed, dictation = st.handed, st.dictation
	local said: any = st.said
	local parts: any = st.parts
	local spoken = by_voice or env.dictated(c, words)
	local topic = env.topic(c)
	-- The words are about a card only if the owner chose it (opened it by hand,
	-- or chose it on the other device). One the pad opened by itself is not
	-- what they were saying, however long it has been up.
	local name = new_name(c, WORDS_LETTER)
	-- From here until the box is emptied, an interruption leaves the rows to
	-- say whether this went (reconcile).
	c.unsure = true
	local began: any = if linked and type(c.kept) == "table" and c.kept.began_over ~= nil then { over = c.kept.began_over, run = c.kept.began_run }
		elseif c.began then c.began else nil
	if compose.send(name, c.thread_id, if linked then c.draft_rev else -1, words, spoken,
		if topic and topic.chosen == true then { id = topic.id, name = topic.name or topic.title } else nil, env.speaker(c, spoken), pictures, began, c.binding) ~= true then
		st.handed = handed
		c.unsure = nil
		return refuse_send(c, out, NOT_KEPT, "the message row could not be written")
	end
	st.draft_focused, st.keyboard_at = nil, nil
	if env.sent then
		local began = c.kept
		env.sent(c, spoken, if type(began) == "table" then began.began_over else nil, if type(began) == "table" then began.began_run else nil)
	end
	-- The picture rows can still show this draft until the next sync.
	for _, h in attachments_of(c) do
		c.dropped = c.dropped or {}
		c.dropped[crop.hash(h)] = true
	end
	empty_box(c)
	c.kept, c.unsure = BLANK, nil
	Z.last = name
	Z.under[name] = topic or false
	if not by_voice and type(said) == "string" and said ~= "" and said ~= words then
		-- (Evidence only for words that were dictated, and changed. What was
		-- typed is no part of said, so a typed send has none.)
		fx(out, { type = "dictation_correction", id = name, heard = said, written = words, said = said })
	end
	keep_said(name, said)
	if type(parts) == "table" then
		-- Which dictations these words came from, changed or not: what the
		-- recogniser wrote for each is kept against the message (voice.luau).
		fx(out, { type = "dictation_message", message = name, parts = parts })
	end
	if spoken and type(dictation) == "table" then
		-- The doubted words of what was dictated go with the message, in
		-- memory on this device only (doubts.luau).
		doubts.keep(name, dictation.doubts)
	end
	fx(out, { type = "sent", name = name })
	fx(out, { type = "rows" })
	return true
end

-- A message T3 refused goes again, as a message of its own that takes its
-- place.
local function send_again(c: any, out: { any }, refused: any)
	local name = new_name(c, WORDS_LETTER)
	if compose.resend(name, c.thread_id, refused.text, refused.spoken, refused.id, env.speaker(c, refused.spoken), refused, c.binding) == true then
		local kept = doubts.of(refused.id)
		if kept then
			doubts.keep(name, kept.doubts)
		end
		Z.under[name] = false
		c.error, c.notice = nil, nil
		fx(out, { type = "sent", name = name })
	else
		c.error = "Not sent: this device could not save the message. Try again."
	end
	fx(out, { type = "rows" })
end

-- An edit of a message already sent (🎯T162). The message opens in the
-- composer (c.editing), with what was being written put aside; saving puts
-- that back and sends one note to the thread, an entry of the outbox like
-- any send but under its own name and with its own rules: it is never
-- taken for a message, never dropped to make room, sent again by itself
-- until the daemon has it, and kept, not sent, when the daemon refuses it.

-- The id an edit names a message by: T3's message id, else its item id.
local function ref_of(m: any): string?
	if type(m.message_id) == "string" and m.message_id ~= "" then
		return m.message_id
	elseif type(m.id) == "string" and m.id ~= "" then
		return m.id
	elseif type(m.edit_ref) == "string" and m.edit_ref ~= "" then
		return m.edit_ref
	end
	return nil
end

-- The edit of a message that the thread does not have yet, if there is one.
local function edit_of(thread: any, m: any): (any?, number?)
	for i, e in Z.outbox do
		if e.edit and e.thread == thread and (e.edit.ref == m.message_id or e.edit.ref == m.id or e.edit.ref == m.edit_ref) then
			return e, i
		end
	end
	return nil, nil
end

-- What the sheet shows of a message's edit that is not settled, or nil:
-- {text, state = "sending" | "refused", name}.
function M.edit_of(c: any, m: any): any?
	local e = edit_of(c.thread_id, m)
	if not e then
		return nil
	end
	return { text = e.text, name = e.name, state = if e.refused then "refused" else "sending" }
end

-- Whether a message can be opened for editing: the owner's own, in the
-- thread (not on its way, not failed), whole, on a daemon that takes edits.
-- A tapped answer is not the owner's words and is not shown (M.from_pad):
-- it is never opened for editing.
function M.editable(c: any, m: any): boolean
	return c.mirror == true and m.from == "owner" and not m.pending and not m.failed and not m.truncated
		and not M.from_pad(m)
		and ref_of(m) ~= nil and env.can_send(c) and c.draft_of == c.thread_id and env.can_edit(c)
end

local function drop_edit(out: { any }, at: number)
	table.remove(Z.outbox, at)
end

-- Puts an edit's note on its way: writes its row, or (the row being
-- there already, under one name) asks again for the answer to it.
local function post_edit(out: { any }, e: any)
	e.refused, e.status, e.why = nil, nil, nil
	e.waiting = true
	fx(out, { type = "post", send = e, gen = e.gen })
end

-- The answer to every edit still on its way went with the bundle before
-- (a new bundle, an app started again): each asks for it again.
local function reattach_edits(out: { any })
	for _, e in Z.outbox do
		if e.edit and not e.refused then
			post_edit(out, e)
		end
	end
end

-- Closes the composer's edit: what was being written before comes back,
-- with anything attached meanwhile.
local function end_edit(c: any)
	local ed = c.editing
	if not ed then
		return
	end
	c.editing = nil
	c.draft = ed.stash or ""
	-- (Where the caret was in the edited words means nothing in these: it
	-- is at their end until the host says otherwise.)
	c.caret = nil
	local staged: { any } = if type(ed.attachments) == "table" then ed.attachments else {}
	put_pictures_back(c, staged)
	if type(c.attachments) == "table" then
		for _, handle in c.attachments do
			if not crop.find(staged, handle) then
				table.insert(staged, handle)
			end
		end
	end
	c.attachments = if #staged > 0 then staged else nil
	local st = vstate(c)
	st.note = ed.note
	-- An empty box has nothing that was dictated. A cancelled edit puts
	-- back the draft that was set aside, and what that draft had heard,
	-- not the words dictated into the edit.
	st.handed = if trim(c.draft or "") == "" then nil else ed.handed
	forget_said(st)
	st.said = if trim(c.draft or "") == "" then nil else ed.stash_said
end

-- Opens a sent message in the composer.
local function begin_edit(c: any, out: { any }, key: any)
	local m: any = nil
	for _, have in c.messages do
		if have.key == key then
			m = have
			break
		end
	end
	if not m or not M.editable(c, m) then
		return
	end
	if c.editing then
		-- One at a time: what the owner has changed in the message already
		-- open is not thrown away to open another.
		if c.editing.ref ~= ref_of(m) then
			c.error = EDIT_OPEN
		end
		return
	end
	local unsettled = edit_of(c.thread_id, m)
	if unsettled and unsettled.waiting then
		c.error = EDIT_ON_ITS_WAY
		return
	end
	-- A turn being dictated ends: its words stay in the draft, which is put
	-- aside whole.
	take_over(c, out, "the owner is editing an earlier message")
	local st = vstate(c)
	c.editing = {
		key = m.key,
		ref = ref_of(m),
		-- What the thread has: the note says what changed from this.
		was = m.text,
		stash = c.draft or "",
		attachments = c.attachments,
		note = st.note,
		handed = st.handed,
		stash_said = st.said,
		-- The message as this pad named it, and the words dictated into it,
		-- when it was sent from here since the app started.
		name = m.name,
		dictated = if type(m.name) == "string" then said_of[m.name] else nil,
	}
	c.draft = if unsettled then unsettled.text else m.text
	c.attachments = nil
	st.note = nil
	st.handed = nil
	forget_said(st)
	c.error = nil
	-- The caret at the end of the words (the field moves it there when the
	-- whole text is written anew), and the keyboard up.
	c.caret = nil
	fx(out, { type = "focus_draft" })
end

-- Leaves the composer's edit without saving. An edit of that message that
-- was not through is as it was: sent again, or still refused.
local function cancel_edit(c: any, out: { any }, discard: boolean)
	local ed = c.editing
	if not ed then
		return
	end
	local unsettled, at = edit_of(c.thread_id, { message_id = ed.ref, id = ed.ref })
	-- A turn dictating into the edit ends with it: its words were for the
	-- message being edited, and the box now holds what was set aside.
	if c.turn then
		take_over(c, out, "the owner closed the edit")
	end
	end_edit(c)
	if unsettled and at and not unsettled.waiting and discard then
		-- The owner gives the refused edit up: the message is as the thread has it.
		drop_edit(out, at)
		fx(out, { type = "edit_dropped", name = unsettled.name })
	end
end

-- Saves the composer's edit: the message reads as the composer has it, and
-- one note is put on its way to say so. False when nothing was saved; why
-- is on the sheet.
local function save_edit(c: any, out: { any }): boolean
	local ed = c.editing
	local words = trim(c.draft or "")
	if not env.can_send(c) or c.draft_of ~= c.thread_id then
		-- (Saving puts back what the draft set aside: the draft must be this
		-- conversation's. Said, never swallowed.)
		return refuse_send(c, out, NO_DRAFT, "an edit cannot be saved before the draft is this conversation's")
	end
	if words == "" then
		c.error = EDIT_EMPTY
		return false
	end
	local unsettled, at = edit_of(c.thread_id, { message_id = ed.ref, id = ed.ref })
	if unsettled and unsettled.waiting then
		c.error = EDIT_ON_ITS_WAY
		return false
	end
	c.error, c.notice = nil, nil
	if unsettled and at then
		-- This edit takes the place of one that never got through. (If that
		-- one's note did reach the thread, this one's follows it.)
		drop_edit(out, at)
		fx(out, { type = "edit_dropped", name = unsettled.name })
	end
	-- The words dictated into the message, and into this edit of it.
	local into_edit = vstate(c).said
	local into_parts: any = vstate(c).parts
	local dictated: any = if type(ed.dictated) == "string" then join(ed.dictated, if type(into_edit) == "string" then into_edit else "") else nil
	end_edit(c)
	if words == trim(ed.was or "") then
		-- As the thread has it: there is nothing to tell.
		return true
	end
	local entry = {
		name = new_name(c, EDIT_LETTER),
		thread = c.thread_id,
		text = words,
		edit = { ref = ed.ref, was = ed.was },
		gen = 1,
		-- The composer's words went into this: a draft still at this revision
		-- is not an edit still being made (taken).
		rev = c.draft_rev,
	}
	table.insert(Z.outbox, entry)
	if dictated ~= nil then
		-- An edit of a message that was dictated here: evidence of what was
		-- misheard, under the edit's own name, about that message.
		fx(out, { type = "dictation_correction", id = entry.name, message = ed.name, heard = trim(ed.was or ""), written = words, said = dictated })
		keep_said(ed.name, dictated)
	end
	if type(into_parts) == "table" then
		fx(out, { type = "dictation_message", message = entry.name, parts = into_parts })
	end
	-- Room is made by the oldest edit the daemon refused, never by one that
	-- is still on its way.
	local refused = 0
	for i = #Z.outbox, 1, -1 do
		if Z.outbox[i].edit and Z.outbox[i].refused then
			refused += 1
			if refused > MAX_REFUSED then
				table.remove(Z.outbox, i)
			end
		end
	end
	post_edit(out, entry)
	return true
end

-- The daemon answered an edit's note, or a read brought the note back.
local function settle_edit(out: { any }, entry: any, at: number, message_id: any, read: boolean)
	drop_edit(out, at)
	fx(out, { type = "edit_delivered", name = entry.name, send = entry, message_id = message_id, read = read })
end

-- The service refused an edit's note, or the device could not keep it: the
-- row path has no answer that means "try again".
local function edit_failed(out: { any }, entry: any, ev: any)
	local status = tonumber(ev.status) or 0
	entry.waiting, entry.refused = false, true
	entry.status, entry.why = status, ev.res
	fx(out, { type = "edit_undelivered", name = entry.name, send = entry, status = status, res = ev.res, refused = true })
end

-- Puts the draft on its way to the thread: one statement writes the message
-- as a row of the device's database (send_box), and the service takes it from
-- there. False when nothing was sent; why is on the sheet.
local function send(c: any, out: { any }, by_voice: boolean): boolean
	if not env.can_send(c) then
		return refuse_send(c, out, NO_CHAT, "this chat cannot write a message (no conversation, or no device database)")
	end
	if c.editing then
		-- The composer holds an earlier message: sending it saves the edit.
		return save_edit(c, out)
	end
	local shared = M.shared_handles(c)
	if not shared then
		local why = "Not sent: this device could not read the images on this message. Send again in a moment."
		return refuse_send(c, out, why, "refused: " .. why)
	end
	local words = trim(c.draft or "")
	local handles = table.clone(attachments_of(c))
	for _, h in shared do
		if not crop.find(handles, h) then
			table.insert(handles, h)
		end
	end
	if words == "" and #handles == 0 then
		return false
	end
	-- A live-location or near-home phrase is not a message to the agent, nor
	-- is a voice command (a template of voicecmd.luau: "Show topic ...", "Press ...", close,
	-- back, stop...), which is taken only from words that were
	-- spoken: typed, the same words are a message. Said and answered in the
	-- conversation, like any other: the words stay as the owner's message
	-- and Jevons replies under them (acknowledge.luau).
	-- (Read from the words as they were heard: tidying makes no command.)
	local asked = trim(untidied(vstate(c), words))
	if #handles == 0 and (acknowledge.absorb(words, "Done.", function()
		return (host.region_watch and require("practice").take(asked)) or liveloc.take(asked) or require("nearhome").take(asked)
			or ((by_voice or env.dictated(c, words, true)) and env.take_command(asked))
	end)) then
		empty_box(c)
		return false
	end
	local why = env.refuse(c, shared)
	if why then
		-- Refused before it began: the draft and what is staged stay as
		-- they were.
		return refuse_send(c, out, why, "refused: " .. why)
	end
	c.error, c.notice = nil, nil
	c.attachments = if #handles > 0 then handles else nil
	return send_box(c, out, words, by_voice)
end

-- The owner asked for a message the service refused to go again (a tap on
-- its bubble): a message of its own that takes its place (send_again).
local function retry(c: any, out: { any }, name: any)
	if not env.can_send(c) or not c.mirror then
		return
	end
	for _, m in compose.sent(c.thread_id) do
		if m.id == name then
			-- (Only a refusal: an unknown outcome may be in the thread.)
			if compose.delivery(m) == "refused" and not m.replaced then
				send_again(c, out, m)
			end
			return
		end
	end
end

-- The turn is over. The draft goes, as a typed one would, only if this turn
-- still owns it, heard words of its own, was not cancelled, and every final
-- it took was one the recogniser confirmed.
function finish(c: any, out: { any }, certain: boolean)
	local t = c.turn
	local st = vstate(c)
	-- (A stop whose final never came: what was heard settles here.)
	settle_heard(c, out, t)
	local same = t.thread == c.thread_id
	local owned = c.draft == t.expect
	local heard = heard_words(t)
	-- A turn that is only a filler sound or noise is not sent, and what it
	-- wrote leaves the draft (what the owner typed before stays).
	local nothing = same and owned and not t.cancel and heard ~= "" and env.noise(heard)
	if nothing then
		c.draft = if t.original ~= nil then t.original else (t.prefix or "")
	end
	-- What sounds like the agent's own reply, heard from a device speaking
	-- it in the room, is not sent either; it stays in the draft.
	-- A voice command is the owner's, however much of a reply it shares
	-- ("expand the topic bar" after "what can I say?" listed it).
	local echoed = same and owned and not t.cancel and not nothing and heard ~= "" and not env.command(untidied(st, heard)) and env.echo(c, heard)
	local lost = not certain or t.broken == true
	-- Words dictated into an earlier message being edited are the owner's
	-- to check: the edit is saved by them, never by the turn.
	local editing = c.editing ~= nil
	local seen = may_dictate(t.how)
	-- (fresh: nil on a turn carried across from a bundle before the rule.)
	local fresh = if t.fresh ~= nil then t.fresh == true else trim(t.original or t.prefix or "") == ""
	local go = same and owned and fresh and not lost and not editing and seen and heard ~= "" and not nothing and not echoed and not t.cancel
		and trim(c.draft or "") ~= "" and env.can_send(c)
	local reason = if not same then "the conversation changed"
		elseif not owned then "the owner changed the draft"
		elseif echoed then "it may be the agent's own reply being spoken (kept in the draft)"
		elseif nothing then "only noise was heard"
		elseif heard == "" then (t.reason or "the recogniser stopped") .. " (nothing heard in this turn)"
		elseif lost then (t.reason or "the recogniser stopped") .. " (the last words did not arrive)"
		elseif editing then (t.reason or "the recogniser stopped") .. " (an earlier message is being edited)"
		elseif not fresh then (t.reason or "the recogniser stopped") .. " (said into a draft: the owner's to send)"
		else (t.reason or "the recogniser stopped")
	leave_caret(c, t)
	c.turn = nil
	fx(out, { type = "untimer", name = "tick" })
	fx(out, { type = "untimer", name = "hear" })
	fx(out, { type = "phase", phase = "idle" })
	-- (What was kept of it goes with the message, if it is sent.)
	st.dictation = if go then dictation_of(t) else nil
	if go then
		-- (Sent by the turn itself: its words are dictated too.)
		say(st, t, heard)
	end
	-- (For the log: a send empties the box, and "sent, 0 chars" read as a
	-- message with nothing in it: 2026-12-24.)
	local chars = #(c.draft or "")
	local sent = go and send(c, out, true)
	if same and not sent and not nothing and heard ~= "" and trim(c.draft or "") ~= "" then
		-- It ends unsent and leaves its words for the owner to send by hand:
		-- still theirs as dictated.
		hand(st, t, heard)
		st.dictation = dictation_of(t)
	end
	if same and not sent and not nothing and not t.cancel then
		-- Unsent, and not by the owner's choice: the sheet says why. One that
		-- did not come whole says so (on the screen, and in the car aloud).
		local told = nil
		if lost and not t.voice_off then
			told = tell_lost(c, out, t, heard, owned) .. (if t.rehearsed then REHEARSED else "")
			st.lost = told
			fx(out, { type = "unconfirmed", text = told })
		end
		if owned then
			if lost then leave_broken(c, t) end
			-- (What became of the words comes first: a reply it may have heard
			-- is parked like any words, so there is nothing here to send.)
			st.note = if told then told
				elseif echoed then ECHOED
				elseif lost then nil
				elseif editing and heard ~= "" then EDITING
				else st.note
		elseif told then
			st.note = told
		end
	end
	log(out, "listening ended: " .. reason .. (if sent then ", sent" else ", not sent"),
		{ chars = if sent then chars else #(c.draft or ""), reason = reason, sent = sent, how = t.how, engine = t.engine })
	-- A reply that arrived while the owner was talking was held back: it
	-- is said now, never over an open microphone.
	fx(out, { type = "consider" })
	if sent then
		fx(out, { type = "cue", sent = true })
		-- Hands-free listens again at once, however busy the agent is: the
		-- owner's next words are not held back by a reply still being made
		-- (2026-12-22: "I wasn't able to say anything the whole time the
		-- working indicator was up"). Only a voice speaking, or a dictation
		-- still being sent, shuts the microphone; a reply that arrives while
		-- the owner talks waits for them (voice.luau, QUIET_BEFORE_SPEECH),
		-- and what they send overtakes it: the newest message wins.
		if st.sticky then fx(out, { type = "reopen" }) end
	elseif st.sticky then
		if not owned or (trim(c.draft or "") ~= "" and st.broken ~= c.draft) then
			wait_for_owner(st, out, "words are waiting in the draft")
		else
			fx(out, { type = "reopen" })
		end
	end
end

-- Tells the host to stop; its final words, or its silence, end the turn.
-- by_pause: nobody asked for the stop, the quiet did. Such a stop is taken
-- back if its final shows the owner was speaking again (on_speech).
local function stop_turn(c: any, out: { any }, cancel: boolean, reason: string, by_pause: boolean?)
	local t = c.turn
	if not t then
		return
	end
	if by_pause and t.phase ~= "stopping" then
		t.paused = word_count(heard_words(t))
	elseif not by_pause and t.paused ~= nil then
		-- The owner ended it themselves while the pause's stop was being
		-- answered: what there is goes, and that is why.
		t.paused, t.reason = nil, nil
	end
	t.reason = t.reason or reason
	t.cancel = t.cancel or cancel
	if t.phase == "suspended" then
		-- Nothing is listening, so no final will come: it ends now.
		finish(c, out, true)
		return
	end
	if t.phase ~= "stopping" then
		t.phase = "stopping"
		t.waited = 0
		fx(out, { type = "stop_listening", hold = by_pause == true and t.hosting == true and t.mending == nil })
	end
end

local function seal_turn(c: any, out: { any }, t: any, reason: string)
	-- A forced stop may still bring back more words for the draft.
	t.full, t.broken = true, true
	fx(out, { type = "sealed" })
	stop_turn(c, out, false, reason)
end

-- Whether a final is one the recogniser confirmed: a host that says which
-- is held to it, and one that does not (an app from before this) is taken
-- at its word, as it was.
local function confirmed(ev: any): boolean
	if not env.confirms() then
		return true
	end
	return ev.confirmed == true
end

-- Whether the owner's test is on: the next dictation gives up.
function M.rehearsing(): boolean
	return Z.rehearsal ~= nil and env.now() < Z.rehearsal
end

-- Turns that test on or off. It is spent by one dictation.
function M.rehearse(on: boolean)
	M.dispatch({ type = "rehearse", on = on })
end

-- With the test on, the final that ends a dictation is taken as the host
-- giving up on one: everything after this point is what a real one does. Not
-- spent on a dictation that would not have been sent anyway (cancelled,
-- noise, a command, words in the box or an edit it was said into).
local function rehearsed(c: any, t: any, ev: any): any
	if not M.rehearsing() or ev.final ~= true or ev.error or t.phase ~= "stopping" or t.cancel or t.broken
		or t.fresh ~= true or c.editing or t.thread ~= c.thread_id or c.draft ~= t.expect then
		return ev
	end
	local text = trim(tostring(ev.text or ""))
	if trim(t.heard or "") == "" then t.heard = text end
	local heard = heard_words(t)
	if heard == "" or env.noise(heard) or env.command(heard) then return ev end
	Z.rehearsal, t.rehearsed = nil, true
	c.draft = turn_words(t)
	t.expect = c.draft
	return { error = "hosted: the last words did not arrive (a test)", failure = "unconfirmed" }
end

local function on_speech(c: any, out: { any }, ev: any)
	local t = c.turn
	if not t or type(ev) ~= "table" then
		if not t and type(ev) == "table" and type(ev.error) == "string"
			and string.find(ev.error, "could not be transcribed", 1, true) then
			-- A late end of a listen whose words were heard and lost: the
			-- service says so only then (a silent one ends as a stop), in
			-- words the owner can act on. Shown as said, not a fixed warning
			-- that read as stale under an empty draft (2026-12-22).
			vstate(c).note = (string.gsub(ev.error, "^hosted: ", ""))
			fx(out, { type = "cue", off = true })
		end
		return
	end
	if t.resuming or t.phase == "suspended" then
		-- The session a bundle before this one had going, or the one the
		-- interruption closed, answering late: its words are in the draft
		-- already.
		return
	end
	local st = vstate(c)
	local stopping = t.phase == "stopping"
	if ev.started == true then
		-- The host has the microphone open: only now is it listening.
		if not t.started and t.how == "free" then fx(out, { type = "listening" }) end
		t.started, t.open = true, true
		return
	end
	if ev.capacity == true or ev.input_ended == true then
		seal_turn(c, out, t, if ev.capacity then "recording full" else "microphone disconnected")
		return
	end
	if type(ev.local_quiet) == "number" then
		-- While the link is being made again no words come, so the
		-- microphone's own silence stands in for the pause.
		if t.mending and not stopping and not t.held and (st.sticky or env.pause() > 0) then
			-- (Hands-free streams only once a voice was heard, so its quiet
			-- is a pause even before the first word. A tap before its first
			-- word waits as long as any.)
			local configured = if st.sticky or t.first or t.continuation then env.pause() else 0
			if ev.local_quiet >= (if configured > 0 then configured else QUIET_ROOM) then
				stop_turn(c, out, false, "pause while reconnecting", true)
			end
		end
		return
	end
	if ev.mending ~= nil then
		-- The relay to the Mac went under this listen (the service restarting)
		-- and the host keeps the audio while it dials again (MendedLink), or
		-- it is back. Words cannot come meanwhile, so neither the pause nor a
		-- stop's wait is counted; back, both start afresh.
		local on = ev.mending == true
		if on ~= (t.mending ~= nil) then
			-- (Since when, for the line that says words are waited for.)
			t.mending = if on then env.now() else nil
			if not on then
				-- (A stop's wait is not started again: a link that keeps
				-- coming back and going must not hold the turn for ever.)
				if not stopping then t.waited = 0 end
				if t.left ~= nil then t.left = env.pause() end
			end
			log(out, if on then "the relay went: the host keeps the audio and dials again" else "the relay is back: listening goes on")
		end
		return
	end
	collect(t, ev)
	ev = rehearsed(c, t, ev)
	if ev.error then
		local err = tostring(ev.error)
		local mic_busy = t.hosting and M.mic_failure(err)
		-- (A busy microphone is another app's doing, not a failure to sound.)
		if ev.failure == "unconfirmed" or ev.failure == "limit" then
			if ev.failure == "limit" then
				fx(out, { type = "sealed" })
				t.limit = (string.gsub(err, "^hosted: ", ""))
			end
			t.broken, t.unconfirmed = true, true
			finish(c, out, false)
			return
		end
		if S.background_audio and (t.hosting or hopeless(err)) and not mic_busy then
			fx(out, { type = "cue", off = true, failure = true })
		end
		if t.hosting and t.first and not mic_busy and err ~= "denied" then
			-- Words were heard this turn and the listen failed, with whatever
			-- was said into it since the last of them, though the host kept
			-- the audio and tried for minutes (or cannot do that). This
			-- sticks: a later final, even a confirmed one, is a new segment
			-- and does not prove the earlier audio arrived whole.
			t.broken = true
		end
		if t.hosting and err == HOSTED_UNREACHED and not stopping and t.redials < HOSTED_REDIALS then
			-- The link to the Mac dropped under a hosted listen: dial again,
			-- keeping what was heard, and give the pause a fresh start.
			t.redials += 1
			keep_unconfirmed(c, out, t)
			c.draft = turn_words(t)
			t.expect = c.draft
			if t.left ~= nil then
				t.left = env.pause()
			end
			log(out, "hosted recognition lost its link: dialling again (" .. tostring(t.redials) .. ")", { redials = t.redials })
			hear(c, out, HOSTED_REDIAL_DELAY)
		elseif mic_busy and not stopping then
			-- The host could not open the microphone for the hosted listen:
			-- another app has it. Recognition is not at fault, so voice is not
			-- turned off and the device's recogniser does not stand in. What
			-- was heard stays. Hands-free waits for the microphone and tries
			-- again by itself; a tap is told, and the next tap tries it.
			log(out, "the microphone is busy: " .. err, { sticky = st.sticky == true, words = word_count(heard_words(t)) })
			if st.sticky then
				st.retry_at, st.retry_why = env.now() + MIC_RETRY, MIC_WAIT
				if trim(heard_words(t)) ~= "" then
					suspend(c, out, "the microphone is busy")
				else
					close_turn(c, out, "the microphone is busy")
				end
			else
				settle_heard(c, out, t)
				c.draft = turn_words(t)
				t.expect = c.draft
				t.cancel = true
				t.reason = "the microphone is busy"
				finish(c, out, true)
				fx(out, { type = "stop_listening" })
				st.note = M.MIC_BUSY
			end
		elseif t.hosting and err ~= "denied" then
			-- The hosted recogniser cannot be used just now: the device's own
			-- takes over, and the owner is told why (voice.luau).
			fx(out, { type = "hosted_down", error = err, failure = ev.failure })
			if stopping then
				-- The listen was ending: its last words are lost with it.
				t.unconfirmed = true
				finish(c, out, false)
			elseif not env.device_ok() then
				voice_off(c, out, "voice is off: hosted recognition failed (" .. err .. ")")
			else
				t.hosting = false
				t.heard_at = env.now()
				keep_unconfirmed(c, out, t)
				shut(t)
				fx(out, { type = "hear", hosted = false })
			end
		elseif err == "unavailable" and not stopping and env.relocale() then
			-- No model for the named language on this device: its own choice
			-- of language, still on the device.
			fx(out, { type = "any_locale" })
			hear(c, out)
		elseif stopping then
			-- A failure instead of the final: the last words are not known.
			t.unconfirmed = true
			finish(c, out, false)
		elseif not hopeless(err) and (t.retries < MAX_RETRIES or env.now() - (t.heard_at or 0) >= FAILED_START) then
			if env.now() - (t.heard_at or 0) >= FAILED_START then
				t.retries = 0 -- it listened and heard nothing: not a failure
			end
			t.retries += 1
			hear(c, out, RETRY_DELAY)
		else
			-- What was heard stays in the draft, to send or correct by hand.
			t.cancel = true
			failed(st, out)
			t.reason = "recogniser error: " .. err
			finish(c, out, true)
			st.note = if err == "denied"
				then M.MIC_DENIED
				elseif hopeless(err) then "This device has no speech recognition of its own installed."
				else st.note
		end
		return
	end
	if c.draft ~= t.expect then
		-- The owner changed the draft: it is theirs, ending or not, and
		-- nothing the host says is written over it or sends it.
		take_over(c, out, "the owner typed in the draft")
		return
	end
	if t.cancel then
		-- Cancelled: the host's last answer only ends the listening.
		if ev.final and stopping then
			finish(c, out, true)
		end
		return
	end
	if ev.engine ~= nil then
		t.engine = ev.engine
	end
	if type(ev.listen) == "string" then
		t.listen = ev.listen
	end
	local text = trim(tostring(ev.text or ""))
	if text ~= "" and not t.first then
		t.first = true
		st.failures = nil
		log(out, "first words", { ms = math.floor((env.now() - (t.tapped or env.now())) * 1000), engine = t.engine })
	end
	if text ~= "" and phrase.counted(text) ~= phrase.counted(t.heard or "") then
		-- New words: the pause starts again. Only words do: not a change of
		-- punctuation or capitals, not a sound written as a noise word
		-- (phrase.luau), and never the loudness of the room.
		t.retries = 0
		t.left = if env.pause() > 0 then env.pause() else nil
		t.word_at = env.now()
	end
	-- A device recogniser may, after a pause inside one listen, begin again
	-- with only the new words and no final for the old ones. Words already
	-- heard are then kept, not written over.
	-- A hosted transcript is the whole listen each time, so the newest one
	-- replaces the last, even when it is empty: the owner filter can leave
	-- words out as another voice and take them back a moment later, and
	-- words kept here as well were written twice ("The card The card",
	-- 2026-12-24). Only a final with no words keeps what was heard.
	local earlier = t.heard or ""
	local restarted = not t.hosting and (text == "" or new_passage(earlier, text))
	if earlier ~= "" and (restarted or (text == "" and ev.final == true)) then
		t.done = join(t.done or "", if c.draft == t.expect then settled(c, out, t, earlier, t.listen) else earlier)
		t.heard = ""
		if text ~= "" then
			log(out, "recogniser began a new passage: kept the earlier words", { kept = #earlier, new = #text, final = ev.final == true })
		end
	end
	-- (Counted before tidying, which takes words out: the pause's stop is
	-- taken back for words the owner said, as the recogniser wrote them.)
	local spoke_again = ev.final and stopping and t.paused ~= nil and word_count(join(t.done or "", text)) > t.paused
	if ev.final then
		t.done = join(t.done or "", settled(c, out, t, text, t.listen))
		t.heard = ""
		if not confirmed(ev) then
			-- (The host's word that the recogniser itself finished, having
			-- heard all it was sent. An Android host asks again until it has
			-- that, so this is a host that cannot.)
			t.broken = true
			if stopping then t.unconfirmed = true end
		end
	else
		t.heard = text
	end
	c.draft = turn_words(t)
	t.expect = c.draft
	if ev.final then
		if spoke_again and not t.full then
			-- The quiet ran out and the stop was asked for, and the final
			-- brings words that were not there then: the owner was speaking
			-- again. The turn is not over. Listening goes on, after these
			-- words, and the quiet is counted afresh.
			t.phase, t.paused, t.reason, t.waited = "listening", nil, nil, 0
			t.continuation = t.hosting
			t.left = if env.pause() > 0 then math.max(env.pause(), if t.hosting then FIRST_WORD_WAIT else 0) else nil
			log(out, "the owner spoke again as the pause ran out: still listening")
			hear(c, out)
		elseif stopping then
			finish(c, out, true)
		else
			-- A session ending is not the turn ending: listening goes on.
			hear(c, out)
		end
	end
end

local function on_tick(c: any, out: { any }, ev: any)
	local t = c.turn
	if not t or t.id ~= ev.turn or t.phase == "suspended" then
		return
	end
	local st = vstate(c)
	if c.draft ~= t.expect then
		take_over(c, out, "the owner typed in the draft")
		return
	elseif t.phase ~= "stopping" and editing_draft(st) then
		take_over(c, out, "the owner is editing the draft")
		return
	elseif t.mending then
		-- The audio detector applies the pause while the link is mended.
		if st.sticky and t.phase ~= "stopping" and env.now() - t.mending >= OUTAGE_CAPTURE then
			seal_turn(c, out, t, "recording stopped during a long outage")
		end
		fx(out, { type = "timer", name = "tick", delay = TICK, event = ev })
		return
	elseif t.phase == "stopping" then
		t.waited += TICK
		if t.waited >= (if t.hosting then HOSTED_STOP_GRACE else STOP_GRACE) then
			t.reason = (t.reason or "") .. " (the host did not answer the stop)"
			t.unconfirmed = true
			finish(c, out, false)
			return
		end
	elseif not t.left and t.done == "" and t.heard == "" then
		t.silent += TICK
		local limit = if st.sticky then env.quiet_limit() else QUIET_ROOM
		if limit > 0 and t.silent >= limit then
			-- Nobody spoke. Hands-free has no standby: it ends.
			local why = "nothing said for " .. tostring(limit) .. " s"
			if st.sticky and S.background_audio then
				-- Releasing a background session closes the recorder without
				-- a final. Do not wait for a callback that cannot arrive.
				-- The off cue would come after the grant is gone, and so
				-- unheard: the session's own last tone says it instead.
				close_turn(c, out, why)
				hands_free(st, out, false, why, if front() then nil else "prop_nack")
				return
			end
			if st.sticky then hands_free(st, out, false, why) end
			stop_turn(c, out, true, why)
		end
	elseif t.left and not t.held then
		-- (While the key that opened the microphone is held, a pause does
		-- not end the turn: letting go does.)
		t.left -= TICK
		if t.left <= 0 then
			stop_turn(c, out, false, "pause of " .. tostring(env.pause()) .. " s", true)
		end
	end
	fx(out, { type = "timer", name = "tick", delay = TICK, event = { type = "tick", turn = t.id } })
end

-- A captured key, as the host had it: {key, phase = "down"|"up", repeat,
-- t, canceled?}. Held for TALK_HOLD it opens the microphone, and letting go
-- ends the turn as a tap on the microphone does. Anything else is the key's
-- ordinary job, done here: a short press is one volume step, on release,
-- and a hold that cannot talk steps the volume at each repeat.
local function on_key(c: any?, out: { any }, ev: any)
	if type(ev) ~= "table" or ev.key ~= TALK_KEY then
		return
	end
	local press = Z.press
	if ev.phase == "down" and (ev["repeat"] or 0) == 0 then
		Z.presses += 1
		press = { n = Z.presses, t = tonumber(ev.t) or env.now() }
		Z.press = press
		fx(out, { type = "untimer", name = "hold" })
		if Z.can_talk and c and not c.turn then
			press.timer = true
			fx(out, { type = "timer", name = "hold", delay = math.max(TALK_HOLD - (env.now() - press.t), 0), event = { type = "hold", press = press.n } })
		end
	elseif ev.phase == "down" then
		if press and not press.talking and not press.timer then
			press.stepped = true
			fx(out, { type = "volume", step = TALK_KEY_STEP })
		end
	elseif ev.phase == "up" and press then
		Z.press = nil
		fx(out, { type = "untimer", name = "hold" })
		if press.talking then
			-- Nothing scheduled to listen again outlives the release.
			Z.epoch += 1
			local t = c and c.turn
			if t and t.id == press.turn then
				t.held = false
				-- Letting go ends the turn; whether it sends is decided when
				-- the final arrives. A release the host never saw (the app
				-- lost the keys) sends nothing.
				if ev.canceled then
					stop_turn(c, out, true, "the " .. TALK_KEY .. " key was lost while held")
				else
					stop_turn(c, out, false, "the " .. TALK_KEY .. " key was let go")
				end
			end
		elseif not press.stepped and not ev.canceled then
			fx(out, { type = "volume", step = TALK_KEY_STEP })
		end
	end
end

local function on_hold(c: any?, out: { any }, ev: any)
	local press = Z.press
	if not press or press.n ~= ev.press or not press.timer then
		return
	end
	press.timer = false
	if not c or not Z.can_talk or c.turn or not env.can_listen() then
		return
	end
	if env.call_closed() then
		-- Said where the owner looks; the release is not a volume step.
		press.stepped = true
		vstate(c).note = "The call is muted. Unmute it to talk."
		log(out, "the " .. TALK_KEY .. " key held during a muted call")
		return
	end
	press.talking = true
	fx(out, { type = "haptic", kind = "heavy" })
	log(out, "listening by the " .. TALK_KEY .. " key")
	start_turn(c, out, "key")
	press.turn = c.turn.id
end

-- The daemon answered a send, or did not.
local function on_ack(_c: any?, out: { any }, ev: any)
	local entry, at = find_send(ev.name)
	local delivered = ev.ok == true and type(ev.res) == "table"
	-- Only an edit's note is posted. One settled already (a read brought the
	-- message back) has no entry.
	if not entry or not entry.edit then
		return
	end
	if delivered then
		settle_edit(out, entry, at :: number, ev.res.message_id, false)
	elseif ev.gen == entry.gen and entry.waiting then
		edit_failed(out, entry, ev)
	end
end

-- A thread read brought an edit's message back: it arrived, whatever the
-- answer to the request said or will say.
local function on_seen(_c: any?, out: { any }, ev: any)
	local entry, at = find_send(ev.name)
	if not entry or not entry.edit then
		return
	end
	settle_edit(out, entry, at :: number, ev.message_id, true)
end

local function on_restored(c: any?, out: { any })
	-- (The host forgot which keys it was asked for. A chat carried across
	-- open is taken to be in front until the screen, built next, says.)
	Z.press, Z.captured, Z.can_talk, Z.visible, Z.ready = nil, false, false, c ~= nil, false
	Z.epoch += 1
	-- (An edit whose message the transcript already holds has arrived.)
	for i = #Z.outbox, 1, -1 do
		local name = Z.outbox[i].name
		if c then
			for _, m in c.messages do
				if M.names(m.message_id, name) then
					-- Settled: the same rule as a read that finds it.
					local e = table.remove(Z.outbox, i)
					fx(out, { type = "edit_delivered", name = name, send = e, message_id = m.message_id, read = true })
					break
				end
			end
		end
	end
	-- (An edit's note is nobody's bubble; its answer went with the old
	-- bundle, and it is taken up below.)
	for _, e in Z.outbox do
		e.gen = (e.gen or 0) + 1
	end
	-- An edit's note still on its way asks for its answer again: its row
	-- has one name, so it is written once. One the service refused waits
	-- for the owner, as it did.
	reattach_edits(out)
	if not c then
		return
	end
	-- (Where the caret was is not known to a bundle that has just begun:
	-- the field may be a new one. It is at the end until the host says.)
	c.caret = nil
	if c.turn then
		c.turn.moved = nil
	end
	local st = vstate(c)
	st.note = nil
	local t = c.turn
	-- (A bundle from before this machine kept the turn on c.voice.)
	local legacy = t == nil and st.phase == "listening"
	-- Whatever the old bundle had the microphone doing stops.
	fx(out, { type = "stop_listening" })
	if t == nil and not legacy then
		return
	end
	local heard = if t then heard_words(t) else join(tostring(st.done or ""), tostring(st.heard or ""))
	-- A turn that was listening by a tap or hands-free goes on, after the
	-- words already in the draft. One held by a key cannot: whether the key
	-- is still down is not known here, and its release may never arrive. One
	-- that was stopping cannot either: its last words went to the old
	-- bundle, or nowhere. Those stay in the draft unsent, and it takes a
	-- fresh press to listen again.
	if t ~= nil and t.phase == "suspended" and t.thread == c.thread_id and c.draft == t.expect then
		-- Suspended while the audio was elsewhere: it stays so, and hears
		-- again when the audio is back (resume_turn), as it would have.
		fx(out, { type = "phase", phase = "idle" })
		return
	end
	local resume = t ~= nil and t.phase == "listening" and t.how ~= "key" and c.draft == t.expect
		and t.thread == c.thread_id and env.can_listen() and may_dictate(t.how) and not S.mic_held()
		and not env.call_closed()
	if resume then
		Z.turns += 1
		t.id = Z.turns
		-- (The session the bundle before had going ended with it: what it had
		-- not made final is kept, and unconfirmed.)
		keep_unconfirmed(c, out, t)
		t.held = false
		-- Until this bundle's own listen starts, what the host says is the
		-- old session's last words, which are in the draft already.
		t.resuming = true
		fx(out, { type = "phase", phase = "listening" })
		hear(c, out, RETRY_DELAY)
		fx(out, { type = "timer", name = "tick", delay = TICK, event = { type = "tick", turn = t.id } })
		return
	end
	c.turn = nil
	fx(out, { type = "phase", phase = "idle" })
	failed(st, out)
	if trim(heard) ~= "" then
		hand(st, t, heard)
		st.dictation = if t then dictation_of(t) else nil
		if t then leave_broken(c, t) end
	end
	log(out, "listening ended: a new bundle took over a turn it cannot go on with, not sent", { how = t and t.how, phase = t and t.phase })
end

-- The reducer: the state (Z, and the open chat c) and one event in, the
-- state changed and the effects out. It asks env, and acts on nothing.
local function reduce(c: any?, ev: any, out: { any }): any
	local kind = ev.type
	if kind == "ack" then
		on_ack(c, out, ev)
	elseif kind == "seen" then
		on_seen(c, out, ev)
	elseif kind == "key" then
		on_key(c, out, ev.ev)
	elseif kind == "hold" then
		on_hold(c, out, ev)
	elseif kind == "restored" then
		on_restored(c, out)
	elseif kind == "call_start" then
		Z.owner_call = true
		if c then remember(vstate(c)) end
	elseif kind == "call_end" or kind == "call_mute" or kind == "call_recover" and recalled() == "call" then
		Z.owner_call = nil
		Z.hands_free = false
		Z.epoch += 1
		if c then
			local st = vstate(c)
			close_turn(c, out, "Jevons call ended")
			hands_free(st, out, false, nil, nil, true)
		else
			remember(nil)
			fx(out, { type = "session", on = false })
		end
		fx(out, { type = "stop_listening", now = true })
		if kind ~= "call_mute" then fx(out, { type = "hush" }) end
	elseif kind == "hands_free_restore" then
		-- The owner's tap after a call: hands-free as they had it before.
		Z.hands_free = true
		if c then
			local st = vstate(c)
			if not st.sticky then hands_free(st, out, true) end
			st.held = if ev.held then "draft" else nil
			remember(st)
			-- The microphone goes back to them now, not at the next thing
			-- that happens to ask for it.
			if not st.held and not c.turn then return reduce(c, { type = "open", epoch = Z.epoch }, out) end
		else
			remember({ sticky = true, held = if ev.held then "draft" else nil })
		end
	elseif kind == "closed" then
		-- The sheet closed (S.chat is gone already): nothing listens, and
		-- the key is the system's.
		Z.epoch += 1
		Z.visible, Z.ready = false, false
		fx(out, { type = "session", on = false })
		fx(out, { type = "untimer", name = "tick" })
		fx(out, { type = "untimer", name = "hear" })
		fx(out, { type = "phase", phase = "idle" })
		fx(out, { type = "stop_listening" })
		recapture(out)
	elseif kind == "resumed" then
		-- The app started with no saved state and took its sends up from
		-- an earlier bundle's saved state (M.resume): the edits among them ask
		-- for their answers again.
		reattach_edits(out)
	elseif kind == "rehearse" then
		Z.rehearsal = if ev.on == true then env.now() + REHEARSAL else nil
		log(out, if ev.on == true then "test on: the next dictation gives up" else "test off: dictations end as usual")
	elseif kind == "present" then
		-- Which sheet is in front, said on every build of the screen.
		Z.visible = ev.visible == true and c ~= nil
		Z.ready = ev.ready == true
		-- A module that starts without the selection (the app started, or
		-- was updated) takes it from the device's facts.
		local held = nil
		if c and Z.hands_free == nil then
			local fact = recalled()
			if fact then
				Z.hands_free = fact == "on" or fact == "held"
				held = if fact == "held" then "draft" else nil
			end
		end
		if c and Z.hands_free and not vstate(c).sticky then
			hands_free(vstate(c), out, true)
			if held then
				vstate(c).held = held
				remember(vstate(c))
			end
		end
		if c and not Z.visible then
			-- The chat is under another sheet: nothing listens where the
			-- owner cannot see it.
			if c.turn then
				take_over(c, out, "the chat is not in front", false)
			end
		end
		recapture(out)
	elseif kind == "lifecycle" then
		Z.front = ev.state == "active"
		if Z.front and c and vstate(c).sticky then fx(out, { type = "session", on = true }) end
	elseif kind == "update_imminent" then
		-- Advisory only. The installer rechecks recording after the notice.
		-- Never turn a pending install into a request to stop dictation.
		if c and c.turn then
			return nil
		end
		Z.epoch += 1
		if Z.press and Z.press.timer then
			Z.press.timer = false
			fx(out, { type = "untimer", name = "hold" })
		end
	end
	if not c then
		return nil
	end
	local st = vstate(c)
	if kind == "edit" then
		local text = tostring(ev.text or "")
		local old: string = c.draft or ""
		local changed = text ~= old
		c.draft = text
		-- An edit makes the draft the owner's at once, whatever voice is
		-- doing: nothing sends it but the owner.
		if changed then
			take_over(c, out, "the owner typed in the draft")
			-- The caret is where they left it: after what they changed.
			c.caret, c.caret_put = edit_caret(old, text), nil
			if trim(text) == "" then
				st.note = nil
				st.handed = nil
				forget_said(st)
				-- An empty draft holds nothing: hands-free listens again.
				release(st)
			end
		end
	elseif kind == "insert" then
		-- Words the owner put in the draft by a control of the pad's (a reply
		-- quoted from the emoji rail), at the caret and over the selection, as
		-- a paste would: the owner's edit, so the draft is theirs at once.
		-- lines = true: the words are lines of their own, with the caret on
		-- a fresh line after a blank one (a "> " quote that the next words
		-- did not join), and anything after the caret on a line of its own.
		-- trail = true (with spaced): at the end of the draft a space follows
		-- them, so that what is typed next does not join them (a link).
		local old: string = c.draft or ""
		local a, b = caret_range(c)
		local before, after = string.sub(old, 1, a), string.sub(old, b + 1)
		local words = tostring(ev.text or "")
		local at: number
		if ev.spaced == true then
			-- Said, not pasted: they join the text as dictated words do.
			if ev.trail == true and after == "" then
				words ..= " "
			end
			at = #join(before, words)
			c.draft = splice(before, words, after)
		elseif ev.lines == true then
			if before ~= "" and string.sub(before, -1) ~= "\n" then
				words = "\n" .. words
			end
			words ..= "\n\n"
			at = #before + #words
			if after ~= "" and string.sub(after, 1, 1) ~= "\n" then
				words ..= "\n"
			end
			c.draft = before .. words .. after
		else
			at = #before + #words
			c.draft = before .. words .. after
		end
		take_over(c, out, tostring(ev.why or "the owner put words in the draft"))
		-- The caret is said to the host even at the end: the field's own
		-- caret was not where these words went in (turn.selection).
		c.caret, c.caret_put = { at, at }, true
	elseif kind == "selection" then
		-- The host's field says where the caret or the selection is: the
		-- owner put it there. (Offsets in UTF-16 units, as Android counts,
		-- unless the event says they are bytes.) A turn under way keeps
		-- the range it began with; this is where the next one goes.
		local draft: string = c.draft or ""
		local a, b = tonumber(ev.start), tonumber(ev.finish)
		if a and b then
			if ev.unit ~= "utf8" then
				a, b = from_units(draft, a), from_units(draft, b)
			end
			a, b = boundary(draft, math.min(a, b)), boundary(draft, math.max(a, b))
			c.caret, c.caret_put = if a >= #draft then nil else { a, b }, nil
			if c.turn then
				-- (Remembered against the draft as it reads now: the turn
				-- goes on writing, and leaves the caret where this puts it.)
				c.turn.moved = { a = a, b = b, len = #draft }
			end
		end
	elseif kind == "stage" or kind == "unstage" then
		-- An image staged or taken away is an edit of the message. (Without
		-- a handle: an image picked and still on its way to the daemon, or
		-- one that never got there taken away. Not part of the message yet,
		-- but the owner's hand on it all the same.)
		-- (While an earlier message is being edited, the message being
		-- written is set aside with its images: one that lands now joins
		-- them there, and comes back with them when the edit ends.)
		local holder = if c.editing then c.editing else c
		if kind == "stage" and type(ev.joins) == "string" then
			-- The picture comes from a row on its way (compose.luau,
			-- attaching): the write that keeps it says that row is spent.
			c.joins = if type(c.joins) == "table" then c.joins else {}
			table.insert(c.joins, ev.joins)
		end
		local list: { any } = table.clone(attachments_of(holder))
		local at = if type(ev.handle) == "string" then crop.find(list, ev.handle) else nil
		if kind == "stage" and type(ev.handle) == "string" then
			put_pictures_back(c, { ev.handle })
		end
		if kind == "stage" and at and type(ev.ref) == "string" then
			list[at] = ev.ref
		elseif kind == "stage" and not at and type(ev.handle) == "string" then
			-- (ref: the picture with its crop, crop.luau.)
			table.insert(list, ev.ref or ev.handle)
		elseif kind == "unstage" and type(ev.handle) == "string" then
			if c.put_back then c.put_back[crop.hash(ev.handle)] = nil end
			if at then
				table.remove(list, at)
			end
			-- A shared tile can be visible before it joins the local draft.
			if type(c.dropped) ~= "table" then
				c.dropped = {}
			end
			c.dropped[crop.hash(ev.handle)] = true
		end
		holder.attachments = if #list > 0 then list else nil
		take_over(c, out, "the owner changed what is attached")
	elseif kind == "crop" then
		-- What a picture on the composer is cropped to, or is being cropped to
		-- (crop.luau): ref names it whole, ref nil lets go of a picture that
		-- is the other pad's and was only looked at here.
		local list: { any } = table.clone(attachments_of(c))
		local at = crop.find(list, ev.handle)
		if type(ev.ref) ~= "string" then
			if at then
				table.remove(list, at)
			end
		elseif at then
			list[at] = ev.ref
		else
			table.insert(list, ev.ref)
		end
		c.attachments = if #list > 0 then list else nil
	elseif kind == "thread_read" or kind == "opened" then
		-- Nothing is owed to the thread's rows by this machine: a message is
		-- a row, and its bubble is the transcript's.
	elseif kind == "edit_begin" then
		begin_edit(c, out, ev.key)
	elseif kind == "edit_cancel" then
		cancel_edit(c, out, ev.discard == true)
	elseif kind == "draft_tap" then
		-- A finger on the message box. In hands-free it is not an edit:
		-- listening goes on, and only typing or the keyboard held up
		-- (editing_draft) makes the draft the owner's. (Said in the log, to
		-- tell touches from edits.) A turn the owner opened by hand, phone
		-- in hand and watching, is theirs to take over with a tap.
		if st.sticky then
			if c.turn then log(out, "the draft was touched: listening goes on") end
		else
			take_over(c, out, "the owner tapped the draft")
		end
	elseif kind == "untidy" then
		-- The owner took the tidying back: every tidied passage that still
		-- stands reads as it was heard again, and the draft is theirs.
		local old: string = c.draft or ""
		local text = untidied(st, old)
		st.tidied = nil
		if text ~= old then
			c.draft = text
			take_over(c, out, "the owner undid the tidying")
			c.caret, c.caret_put = edit_caret(old, text), nil
			log(out, "the owner undid the tidying")
		end
	elseif kind == "park" then
		return park_box(c, out, ev)
	elseif kind == "unpark" then
		return unpark_box(c, out, tostring(ev.id or ""), ev)
	elseif kind == "clear_draft" then
		if c.editing then
			return false
		end
		if c.turn then
			take_over(c, out, "the owner cleared the draft", false)
		end
		if trim(c.draft or "") == "" then
			return false
		end
		put_words_away(c, out, "the draft was cleared")
		return true
	elseif kind == "send" then
		-- The owner sends the draft. A turn still writing it ends first, and
		-- words still coming settle as they would on a tap on the draft,
		-- tidied (the owner usually sends while it still listens). There is
		-- no undo once sent; the words as heard are on the dictation's row.
		local was = c.turn ~= nil
		if was and trim(c.draft or "") ~= "" and env.can_send(c) then
			take_over(c, out, "the owner sent the draft", false)
		end
		-- A send is the owner's: what held hands-free is theirs no longer.
		release(st)
		return send(c, out, false)
	elseif kind == "retry" then
		retry(c, out, ev.name)
	elseif kind == "talk" then
		if not c.turn and not env.can_listen() then
			return nil
		end
		if c.turn then
			-- A tap sends this turn. Only a hold changes hands-free.
			stop_turn(c, out, false, "tap on the microphone")
		elseif Z.visible and front() and not env.call_closed() then
			-- said: the turn was asked for by voice (ears.luau), and these
			-- words came in the same breath, written down on the device.
			-- They are the turn's first words: on an empty box they go with
			-- it after the pause, as if the microphone had heard them.
			local said = if type(ev.said) == "string" then trim(ev.said) else ""
			-- A tap with hands-free paused over the owner's draft is the owner
			-- turning it back on: the words go after theirs, as on the toggle.
			if st.sticky and st.held and trim(c.draft or "") ~= "" and not c.editing then st.adopt = true end
			start_turn(c, out, if said ~= "" or ev.voiced then "voice" else "tap")
			local t = c.turn
			if t and said ~= "" then
				t.done = join(t.done or "", said)
				t.first = true
				t.left = if env.pause() > 0 then env.pause() else nil
				c.draft = turn_words(t)
				t.expect = c.draft
			end
		elseif type(ev.said) == "string" and trim(ev.said) ~= "" then
			-- Nothing can listen here (the chat is covered): the words are
			-- kept in the draft, to send by hand. Never dropped.
			local draft: string = c.draft or ""
			local from, to = caret_range(c)
			local before, words = string.sub(draft, 1, from), trim(ev.said)
			c.draft = splice(before, words, string.sub(draft, to + 1))
			local at = #join(before, words)
			c.caret = if at < #c.draft then { at, at } else nil
			hand(st, nil, words)
		end
	elseif kind == "end_session" and st.sticky then
		Z.epoch += 1
		close_turn(c, out, "hands-free ended")
		fx(out, { type = "hush" })
		-- (tone: the session's last sound, when nobody asked for the end.)
		hands_free(st, out, false, ev.reason, ev.tone)
	elseif kind == "mic_off" then
		-- "Jevons, mic off" (ears.luau): wherever the app is, the microphone
		-- goes off at once. The listen ends and its words stay in the draft,
		-- unsent: ev.kept is what the owner said before the phrase (the
		-- phrase itself, and anything after it, are not the draft's). Late
		-- words from the recogniser find no turn and are dropped. Hands-free
		-- goes off, as a long press puts it, and what is being said stops.
		local t = c.turn
		local live = t ~= nil or st.sticky or ev.hushed == true
		Z.epoch += 1
		if t then
			if c.draft == t.expect then
				-- (Nothing kept leaves the draft as it was before the listen
				-- began: what the owner typed stays.)
				t.done, t.heard = if type(ev.kept) == "string" then trim(ev.kept) else "", ""
				c.draft = turn_words(t)
				t.expect = c.draft
			else
				-- The owner has the draft: none of the listen's words are in it.
				t.done, t.heard = "", ""
			end
			close_turn(c, out, "the owner said mic off")
		end
		fx(out, { type = "hush" })
		if st.sticky then
			hands_free(st, out, false, "the owner said “mic off”", nil, true)
		elseif live then
			fx(out, { type = "cue", off = true, quiet = true })
		end
	elseif kind == "hands_free" then
		if not Z.visible or not front() or (not st.sticky and (not env.can_listen() or env.call_closed())) then return nil end
		st.note = nil
		if st.sticky and S.background_audio then
			return reduce(c, { type = "end_session" }, out)
		end
		hands_free(st, out, not st.sticky)
		-- Turned on by the owner over words in the draft (an edit they made
		-- with hands-free paused): those words are the start of the next
		-- turn, not a reason to pause again.
		if st.sticky and trim(c.draft or "") ~= "" and not c.editing then st.adopt = true end
		if not st.sticky and c.turn then
			stop_turn(c, out, false, "hands-free turned off")
		elseif st.sticky and ev.idle then
			return reduce(c, { type = "open", epoch = Z.epoch }, out)
		end
	elseif kind == "unreachable" and st.sticky then
		-- Behind the keyguard with the link to the Mac down (voice.luau
		-- asks on every beat while it is): a listen nobody has spoken in
		-- closes, since a fresh failure on each attempt would only sound
		-- like a ready microphone. One with words goes on and sends as
		-- ever (the send waits for the link). A suspended one stays, to
		-- hear again when the link is back (resume_turn). Whenever nothing
		-- listens, hands-free says it is paused, so the lock screen never
		-- says live, and the first beat with the link back opens again.
		local t = c.turn
		if t and not t.first and t.how == "free" and t.phase ~= "suspended" then
			interrupt_turn(c, out, "the Mac is unreachable")
		end
	elseif kind == "mic_elsewhere" and st.sticky then
		-- (A turn with nothing in it yet closes: the next open is the same.)
		if c.turn and trim(heard_words(c.turn)) ~= "" then
			suspend(c, out, "another app is using the microphone")
		else
			interrupt_turn(c, out, "another app is using the microphone")
		end
	elseif kind == "mac_dictation" then
		-- Any open listen, a tap's as much as hands-free's (the owner, 2026-12-24:
		-- Wispr Flow started while a tap listen was open and Jevons heard it too).
		-- The Mac's microphone is taken by another app (S.mac_dictating). What
		-- this listen heard may be that dictation, or the owner's words to
		-- Jevons, and nothing says which: it is not sent. A listen with
		-- nothing in it closes, and the next open waits (M.waiting), going on
		-- by itself when the Mac stops. One with words keeps them in the
		-- draft, the owner's to send or clear: nothing meant for Jevons is
		-- lost, and nothing meant for the Mac is sent. Stopping is not an
		-- edit: hands-free listens again by itself when the Mac stops
		-- (2026-12-24: "it ... treated it as if I'd edited the text").
		local t = c.turn
		if t then
			-- (What this listen heard may be the Mac's: never sent by itself.)
			interrupt_turn(c, out, "the Mac is taking dictation", trim(heard_words(t)) ~= "")
		end
	elseif kind == "resume_turn" then
		-- The audio is back after an interruption: the same turn hears
		-- again, after its words, and the pause is counted afresh.
		local t = c.turn
		if not st.sticky or not t or t.phase ~= "suspended" or S.mic_held() or env.call_closed()
			or not may_dictate(t.how) or not env.can_listen()
			or (st.retry_why ~= nil and env.now() < (st.retry_at or 0)) then return nil end
		if c.draft ~= t.expect or t.thread ~= c.thread_id then
			close_turn(c, out, "the draft changed while the audio was elsewhere")
			return reduce(c, { type = "open", epoch = Z.epoch }, out)
		end
		if st.held then return nil end
		t.phase, t.waited, t.paused = "listening", 0, nil
		-- A new recording: one sealed before the interruption is not sealed
		-- now (the turn stays broken, and does not send itself).
		if t.full then
			t.full = nil
			fx(out, { type = "unsealed" })
		end
		t.left = if env.pause() > 0 then math.max(FIRST_WORD_WAIT, env.pause()) else nil
		Z.turns += 1
		t.id = Z.turns
		-- What the closed session says late is not this listen's.
		t.resuming = true
		log(out, "listening resumed after the interruption", { words = word_count(heard_words(t)) })
		fx(out, { type = "phase", phase = "listening" })
		hear(c, out, RETRY_DELAY)
		fx(out, { type = "timer", name = "tick", delay = TICK, event = { type = "tick", turn = t.id } })
	elseif kind == "pause_notice" then
		if st.sticky and st.held and M.audio_available() and not c.turn then
			fx(out, { type = "cue", off = true, failure = true })
		end
	elseif kind == "draft_focus" then
		-- The host has put the caret in the draft: editing, once the keyboard
		-- has been up for FOCUS_CLAIM seconds (editing_draft).
		st.draft_focused, st.keyboard_at = true, env.now()
	elseif kind == "draft_blur" then
		st.draft_focused, st.keyboard_at = nil, nil
		if ev.idle then return reduce(c, { type = "open", epoch = Z.epoch }, out) end
	elseif kind == "open" or kind == "interrupt" then
		-- tap: a tapped microphone that was closed for a reply it had heard
		-- nothing before (voice.luau, tap_over) listens again as the tap did.
		local tap = ev.tap == true and not st.sticky
		if not (st.sticky or tap) or c.turn or env.call_closed() or not may_dictate(if tap then "tap" else "free") or (ev.epoch and ev.epoch ~= Z.epoch) then return nil end
		if st.sticky and M.waiting(c) == nil then clear_broken(c, out) end
		-- The owner's draft is held, on its edge. Anything else that keeps
		-- the microphone shut is M.waiting's, worked out now and not kept
		-- (a recogniser not yet known: one wait, not a listen failing every
		-- beat; 22:24:10-14 and 21:41:40-57 on the Fold).
		if editing_draft(st) or c.editing then
			hold(st, out, "editing the draft")
		elseif trim(c.draft or "") ~= "" and not st.adopt then
			wait_for_owner(st, out, "words are waiting in the draft")
		end
		local why = M.waiting(c)
		if why ~= Z.waiting then
			Z.waiting = why
			if why and not st.held then log(out, "hands-free waits (" .. why .. ")") end
		end
		if (st.sticky or tap) and why == nil then
			start_turn(c, out, if tap then "tap" else "free")
		end
	elseif kind == "cancel" then
		local reason = tostring(ev.reason or "cancelled on the status line")
		if c.turn and c.turn.hosting and env.speech_resume() then
			c.turn.cancel = true
			fx(out, { type = "stop_listening", now = true })
			finish(c, out, false)
		else
			stop_turn(c, out, true, reason)
		end
	elseif kind == "close" then
		-- Something else needs the microphone shut (a voice about to speak,
		-- the recognition source changed): nothing is sent.
		local t = c.turn
		if t and (ev.hosted_only ~= true or (t.hosting and t.phase ~= "stopping")) then
			interrupt_turn(c, out, tostring(ev.reason or "closed"))
		end
	elseif kind == "speech" then
		on_speech(c, out, ev.ev)
	elseif kind == "tick" then
		on_tick(c, out, ev)
	elseif kind == "hear" then
		local t = c.turn
		if t and t.id == ev.turn and t.hears == ev.n and t.phase == "listening" then
			-- (Words the last listen gave while this one was waited for are
			-- all that will come of it: kept as heard, as in hear.)
			keep_unconfirmed(c, out, t)
			t.resuming = nil
			listen_now(c, out)
		end
	elseif kind == "abandon" then
		-- The chat left its conversation: a dictation under way ends
		-- without sending and is not taken up again, hands-free pauses,
		-- and nothing heard afterwards is used. The voice module keeps
		-- the old conversation's replies owed.
		Z.epoch += 1
		close_turn(c, out, "the conversation changed")
		-- (A reply it cuts off stays owed in its own conversation: the
		-- owner did not stop it.)
		fx(out, { type = "hush", keep = true })
		st.done, st.heard, st.prefix = "", "", ""
		st.draft_focused, st.keyboard_at, st.thread = nil, nil, nil
		st.queued = nil
		-- (What was being written went with it: settle.) The edits of its
		-- messages not through yet go: the daemon would refuse them for good.
		-- The sheet is told how many (chat.luau says so in its notice).
		for i = #Z.outbox, 1, -1 do
			if Z.outbox[i].edit and Z.outbox[i].thread ~= c.thread_id then
				local gone = Z.outbox[i]
				drop_edit(out, i)
				fx(out, { type = "edit_dropped", name = gone.name, abandoned = true })
			end
		end
	elseif kind == "lifecycle" then
		-- (A suspended hands-free turn under the background grant stays:
		-- the call that took the audio also took the front, and the turn
		-- hears again when the audio is back.)
		local held = st.sticky and S.background_audio and c.turn ~= nil and c.turn.phase == "suspended"
		if ev.state ~= "active" and not held and not (st.sticky and may_dictate(if c.turn then c.turn.how else "free")) then
			Z.epoch += 1
			-- The replies owed are the conversation's facts (voice.luau).
			st.draft_focused, st.keyboard_at = nil, nil
			close_turn(c, out, "the app left the foreground")
			-- (A reply it cuts off stays owed: the owner did not stop it.)
			fx(out, { type = "hush", keep = true })
		end
		recapture(out)
	end
	return nil
end
M.reduce = reduce

-- The shell: runs the reducer on each event in turn, then the effects it
-- gave. An event raised while one is being handled (a host that answers a
-- stop before stop_listening returns) waits its turn, so no handler ever
-- sees a state half changed.
local handlers: { [string]: (effect: any) -> () } = {}
local timers: { [string]: any } = {}
local queue: { any } = {}
local running = false

-- Registers who runs an effect.
function M.on(kind: string, fn: (effect: any) -> ())
	handlers[kind] = fn
end

-- Keeps the box at every change: after each event, what is in it is the
-- next revision of its conversation's draft if it is not what is kept. An
-- app that is killed starts again from that, to the last word the recogniser
-- gave. c.unkept: it could not be kept, which the sheet says.
local function persist()
	local c = S.chat
	if c and c.draft_of ~= nil and c.draft_of == c.thread_id then
		c.unkept = if not c.unsure and keep(c) then nil else true
	end
end

handlers.timer = function(e: any)
	if timers[e.name] then
		host.cancel(timers[e.name])
	end
	local id: any = nil
	id = host.after(e.delay, function()
		if timers[e.name] == id then
			timers[e.name] = nil
		end
		M.dispatch(e.event)
	end)
	timers[e.name] = id
end
handlers.untimer = function(e: any)
	if timers[e.name] then
		host.cancel(timers[e.name])
		timers[e.name] = nil
	end
end

-- Gives the machine an event. What the reducer returned is given back when
-- the event was handled before this returns (it was not raised from inside
-- another's handling).
function M.dispatch(ev: any): any
	table.insert(queue, ev)
	if running then
		return nil
	end
	running = true
	local result: any = nil
	while #queue > 0 do
		local e = table.remove(queue, 1)
		local ok, err = pcall(function()
			local out: { any } = {}
			if S.chat then
				settle(S.chat, out)
			end
			local r = reduce(S.chat, e, out)
			if e == ev then
				result = r
			end
			for _, effect in out do
				local run = handlers[effect.type]
				if run then
					run(effect)
				end
			end
			-- Once per event, after its effects: what the lock screen says
			-- follows at once (voice.luau, show_live), not on the next beat.
			-- (Only a background session has a lock-screen notice.)
			if S.background_audio and handlers.settled then
				handlers.settled({ type = "settled" })
			end
			persist()
		end)
		if not ok then
			-- A callback queued by a half-finished effect must never finish
			-- that turn (in particular, by sending it).
			table.clear(queue)
			running = false
			error(err, 0)
		end
	end
	running = false
	return result
end

-- Whether hands-free has its microphone open and has heard nothing: it only
-- waits for the owner to begin, with no words, no draft and no reply pending.
-- (Nor a voice that has begun and has no word yet: env.voice_heard.)
-- Where the draft's caret is, said to the host with the draft (the field's
-- "selection"). This is the one place the caret is decided while words are
-- being dictated, and it is a function of the dictation's own state, so
-- whatever changed the words (a partial, a final, a rewrite, words dropped or
-- put back, a turn set aside and taken up, a bundle reloaded, the window
-- rebuilt) leaves it where it belongs: at the end of what has been said, with
-- what follows it, if anything, after. The host puts the caret there whenever
-- it writes the draft or builds the field, and keeps none of its own.
-- Unless the owner moved the caret in the box meanwhile, which is then where
-- it goes (moved_caret). With no dictation, the caret is the owner's: where
-- the host last said it was (c.caret), and none when that is the end, which
-- the host leaves to the field (a keyboard's own editing is never overridden).
-- Byte offsets, as a node's own text is counted.
function M.selection(c: any): any?
	local t = c.turn
	if t ~= nil and c.draft == t.expect then
		if type(t.moved) == "table" then
			local at = moved_caret(c, t)
			local len = #(c.draft or "")
			return { start = if at then at[1] else len, ["end"] = if at then at[2] else len, unit = "utf8" }
		end
		if heard_words(t) ~= "" and c.draft == turn_words(t) then
			local at = #join(t.before or t.prefix or "", heard_words(t))
			return { start = at, ["end"] = at, unit = "utf8" }
		end
	end
	if type(c.caret) == "table" then
		local a, b = caret_range(c)
		if a < #(c.draft or "") or c.caret_put == true then
			return { start = a, ["end"] = b, unit = "utf8" }
		end
	end
	return nil
end

-- What tidying changed in the draft and can still be put back: every
-- change, in the order written, of the passages that stand as tidying left
-- them; nil when there is none, or while a dictation is still writing.
function M.tidied(c: any): { any }?
	local list = if c then vstate(c).tidied else nil
	if type(list) ~= "table" or c.turn ~= nil then
		return nil
	end
	local out: { any } = {}
	for _, passage in list do
		if tidied_at(c.draft or "", passage.now) then
			for _, change in passage.changes do
				table.insert(out, change)
			end
		end
	end
	return if #out > 0 then out else nil
end

-- What the dictation under way has heard so far, the words alone (not
-- what the owner typed around them); "" when none is.
function M.heard(): string
	local c = S.chat
	local t = c and c.turn
	return if t then heard_words(t) else ""
end

-- Whether the owner is composing by voice, for the other pad (voice.luau,
-- report_dictation): anything but hands-free waiting in silence. Words left
-- in the box count for over seconds of it, no longer.
function M.composing(over: number): boolean
	local c = S.chat
	local t = if c then c.turn else nil
	if t == nil then return false end
	if t.how ~= "free" or t.phase ~= "listening" or trim(heard_words(t)) ~= "" or env.voice_heard() then return true end
	return trim((c :: any).draft or "") ~= "" and (t.silent or 0) < over
end

function M.waiting_to_hear(): boolean
	local c = S.chat
	local t = if c then c.turn else nil
	return t ~= nil and t.how == "free" and t.phase == "listening" and trim(heard_words(t)) == "" and trim(c.draft or "") == ""
		and not env.voice_heard()
end

-- Called after the host unwinds an aborted handler. A deadline can even
-- interrupt the dispatcher itself, so recovery cannot go through dispatch.
function M.interrupt()
	table.clear(queue)
	running = false
	Z.epoch += 1
	Z.press = nil
	local c = S.chat
	if c then
		local st = vstate(c)
		st.fallback = nil
		failed(st, {})
		if c.turn then
			-- The host already fenced audio. Keep the words and caret without
			-- replaying any effects from the failed handler.
			local t = c.turn
			close_turn(c, {}, "interrupted")
			leave_broken(c, t)
			st.note = if trim(c.draft or "") ~= "" then nil else "Voice stopped. Tap Talk to retry."
		end
	end
	for _, name in { "tick", "hear", "hold" } do
		if timers[name] then
			local id = timers[name]
			timers[name] = nil
			pcall(host.cancel, id)
		end
	end
	if c then
		-- The box and what it sent, as the rows have them.
		c.unsure = c.unsure or true
		settle(c, {})
		persist()
		if handlers.rows then
			handlers.rows({ type = "rows" })
		end
	end
end

-- What a hot swap carries: the sends not settled and the counters.
function M.export(): any
	return { hands_free = Z.hands_free, doubts = doubts.export(), outbox = Z.outbox, legacy = Z.legacy, under = Z.under, seq = Z.seq, turns = Z.turns }
end

-- The topic a plain message was sent under, once: nil when it is not one
-- this run sent, or has been asked for already; false when it had none.
function M.landed(name: string): any
	local topic = Z.under[name]
	Z.under[name] = nil
	return topic
end

-- Takes up a saved state (its outbox and counters). Nothing is kept on the
-- device outside its database: an edit's note is a row once it is posted
-- (exchange.edit), and a plain message never waits here.
function M.import(outbox: any, saved: any)
	-- An earlier bundle's journal on the device is never older than a saved
	-- state: where there is one, its outbox stands. It is deleted once what
	-- it held is in the rows (adopt, M.resume).
	local journal = env.journal()
	local kept: any = if type(journal) == "table" then journal else {}
	if type(kept.outbox) == "table" then
		outbox = kept.outbox
	end
	Z.outbox, Z.legacy = {}, {}
	local s: any = if type(saved) == "table" then saved else {}
	if s.hands_free ~= nil then Z.hands_free = s.hands_free end
	doubts.import(s.doubts)
	for _, list in { outbox or {}, s.legacy or {} } do
		for _, e in list do
			if type(e) == "table" and type(e.name) == "string" then
				-- A plain message is a row. One here is from an earlier bundle.
				local plain = not e.edit and e.answer == nil
				local to = if plain then Z.legacy else Z.outbox
				-- (An answer from an earlier bundle was a request: it is not
				-- taken up, and the card asks again.)
				if e.edit or plain then
					local known = false
					for _, have in to do
						known = known or have.name == e.name
					end
					if not known then
						table.insert(to, e)
					end
				end
			end
		end
	end
	if type(s.under) == "table" then
		Z.under = s.under
	end
	-- Counters never go back: a name or a turn's id is not used twice.
	Z.seq = math.max(Z.seq, tonumber(s.seq) or 0, #Z.outbox)
	Z.turns = math.max(Z.turns, tonumber(s.turns) or 0)
	Z.seq = math.max(Z.seq, tonumber(kept.seq) or 0)
end

-- Takes up what an earlier bundle kept at the start (a bundle that begins
-- with no saved state: the app was killed with the chat shut, or never
-- saved one), so that no count goes back.
function M.resume()
	local journal = env.journal()
	local legacy = if host.legacy_composer then host.legacy_composer() else nil
	local saved = legacy and legacy.session
	if (type(journal) ~= "table" and not saved) or #Z.outbox > 0 or #Z.legacy > 0 then
		return
	end
	M.import(saved and saved.outbox, saved)
	for _, e in Z.outbox do
		e.gen = (e.gen or 0) + 1
		e.failed, e.waiting = not e.refused, false
	end
	-- Nothing plain to give back: what the journal held is all in memory
	-- and its edits are posted as rows as the chat opens.
	if #Z.legacy == 0 then
		env.retire_journal()
	end
end

-- The epoch a scheduled reopening was made under (voice.luau).
function M.epoch(): number
	return Z.epoch
end

return M
