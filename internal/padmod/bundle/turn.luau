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
--     or uncertainly (a failure, a deadline, a final nobody confirmed);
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
-- The rules it keeps, which internal/webpad/luau/turn_property_test.mjs
-- checks after every step of long random runs of events:
--   nothing is sent that the owner did not intend: an explicit send, or a
--     confirmed final in a turn they began and still control;
--   nothing they wrote is lost;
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
-- A note to the agent about the chosen topic (🎯T156: "selected topic" and
-- "cleared topic", topics.luau decides which is owed) is a send of the
-- machine's too, but not the owner's words: it has no bubble, and it is
-- never in the journal (the daemon's record of the chosen topic is what a
-- pad starting again compares itself with). One note is held at a time
-- (note). It is never posted while a draft turn is in flight (a voice turn
-- writing the draft, or any send not yet settled): it waits, and its owner
-- asks again. The same note again (its kind, topic and thread) goes under
-- the same name, so T3 posts it once however often it is tried.
--
-- Every timer carries the generation it was set under (the turn's id, the
-- attempt's number, the press's number), and one that fires after its
-- generation has moved on does nothing.

local clock = require("clock")
local compose = require("compose")
local S = require("state")
local crop = require("crop")

local doubts = require("doubts")
local liveloc = require("liveloc")

local M = {}

-- The note the status line shows when the owner has not let the app use the
-- microphone (voice.luau makes a tap on it open the app's settings).
M.MIC_DENIED = "Microphone access is off. Tap here to open Settings and allow it."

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
-- Hands-free, where the screen may be in a pocket: the pause is counted
-- aloud in this many even beats. Each beat but the last asks for a soft
-- tick (the "countdown" effect; voice.luau makes the sound) and the last is
-- the stop. New words start the count again, so the ticks stop while the
-- owner speaks.
local COUNT_BEATS = 4
-- The ticks sound beside an open microphone. Should a recogniser ever write
-- one down as a word, the pause would start again at every tick and the turn
-- never end. So a count that starts again having gained at most FAINT_WORDS
-- words since the last one began is faint, and after FAINT_RUNS faint counts
-- in a row the rest of the turn is counted in silence: it then ends one
-- pause later, whatever was heard.
local FAINT_WORDS = 2
local FAINT_RUNS = 3
-- Beats are counted in whole TICKs: this keeps a sum of them from landing
-- a hair past a beat.
local COUNT_SLACK = 1e-6
-- How long the host has to answer a stop with its last words before the
-- turn ends without them; the same for the hosted recogniser, whose last
-- words come from the network.
local STOP_GRACE = 1.5
-- Android drains the recorder for up to 1.5 s, then allows the link
-- another 8 s. Leave two ticks for delivery of its terminal event.
local HOSTED_STOP_GRACE = 1.5 + 8 + 2 * TICK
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
-- The hardware key that talks, the volume step it makes otherwise, and how
-- long it is held before the hold is talking.
local TALK_KEY = "volume_down"
local TALK_KEY_STEP = -1
local TALK_HOLD = 0.4
-- How long a send may go unanswered before its bubble says so.
local SEND_PATIENCE = 45
-- How long a note to the agent may go unanswered before it is taken as
-- not delivered (it is then tried again, under its name).
local NOTE_PATIENCE = 30
-- The largest number a name's chance part takes.
local RANDOM_MAX = 2147483647
-- How many sends that failed keep their names, so that sending the same
-- words again is the same message to T3. Past this the oldest gives its
-- name up: a new send is never refused to keep an old name.
local MAX_KEPT = 32
-- A revision of the words before it keeps its beginning and does not
-- shrink to less than this share; anything else is a new passage.
local SHRUNK = 0.5
local SAME_START = 3

M.AUTO_SEND_QUIET = AUTO_SEND_QUIET
M.COUNT_BEATS = COUNT_BEATS
M.TICK = TICK
M.TALK_KEY = TALK_KEY
M.SEND_PATIENCE = SEND_PATIENCE

local NOT_CONFIRMED = "Not sent: the last words did not arrive. Check the message, then send it."
local NOTHING_ARRIVED = "Not sent: no words arrived from the recogniser. Say it again."
local INTERRUPTED = "Not sent: listening was interrupted. Check the message, then send it."
-- The recognition link dropped while words were still unconfirmed. Shown
-- only for that cause. A later final does not clear it or the send lock:
-- that final is another segment, not the audio the drop took.
local LINK_LOST = "Dictation lost its connection. Some words may be missing. Check the draft, then tap Send."
local ECHOED = "Not sent: it sounded like the reply being read out. Send it if you said it."
local STAGED = "Not sent: an image is attached. Check the message, then send it."
local RECOVERED = "Recovered after the app restarted. Not sent."
local NOT_KEPT = "Not sent: this device could not save the message. Your words are still here; send again."
local EDITING = "Not saved: you are editing an earlier message. Check it, then save it."
local EDIT_EMPTY = "An edited message cannot be empty. Cancel to leave it as it was."
local EDIT_OPEN = "Save or cancel the edit you have open first."
local EDIT_ON_ITS_WAY = "That message's last edit is still on its way. Try again in a moment."
-- An edit whose note did not get through is sent again by itself, after
-- these waits in turn, in seconds; the last repeats. (The note has one
-- name, so T3 posts it once however often it is sent.)
local EDIT_RETRY = { 5, 15, 60 }
-- How long a send that got no answer waits before it is asked again.
local SEND_RETRY = { 2, 5, 15, 30 }
-- How soon an edit that was on its way under the bundle before is sent again.
local EDIT_RESUME = 1
-- The daemon's answers that mean an edit will never be taken as it is: bad
-- words (400), a pad without the chat (403), a daemon from before edits
-- (404, 405), another thread now (409), words too long (413). It stays,
-- not sent and saying so, until the owner changes or discards it, or the
-- chat shows the other conversation (abandon).
local EDIT_REFUSED = { [422] = true, [400] = true, [403] = true, [404] = true, [405] = true, [409] = true, [413] = true }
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
--            {name, thread, text, edit = {ref, was}, gen, tries, failed,
--             waiting, refused, status, why}:
--              text     what the message now reads
--              ref      the message edited: T3's message id, or its item id
--              was      what the thread has it as
--              failed   not through yet: it is sent again by itself (tries
--                       counts them) or at a tap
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
--   can_talk the talk key would open the microphone now
--   captured the host was last asked for the talk key
--   note     the note to the agent not yet settled (🎯T156), or nil:
--            {name, thread, kind ("select" or "clear"), id, why, guard,
--             order, gen, waiting, failed}
local Z: any = { outbox = {}, legacy = {}, under = {}, answered = {}, seq = 0, turns = 0, epoch = 0, presses = 0, visible = false, ready = false, can_talk = false, captured = false }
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
	-- Whether the open microphone has just heard what may be the owner
	-- beginning to speak, before any word of it is back (voice.luau).
	voice_heard = function(): boolean
		return false
	end,
	can_listen = function(): boolean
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
	dictated = function(_c: any, _text: string): boolean
		return false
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
	can_send = function(_c: any): boolean
		return false
	end,
	topic = function(_c: any): any?
		return nil
	end,
	-- Why a send of the draft may not start now (an image still uploading):
	-- words to show, or nil.
	refuse = function(_c: any): string?
		return nil
	end,
	-- Whether the daemon takes edits of sent messages.
	can_edit = function(_c: any): boolean
		return false
	end,
	random = function(): number
		-- (At most the largest 32-bit integer: a Luau built for 32-bit
		-- integers, as the asm build in T3 Code's plugin frame is, refuses a
		-- larger bound, and the send with it.)
		return math.random(1, RANDOM_MAX)
	end,
	-- The journal as the host has kept it (chat.luau): {seq, outbox,
	-- answered}, or nil when there is none.
	journal = function(): any?
		return nil
	end,
}
M.env = env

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
local MAX_SAID = 4000
local function say(st: any, t: any, heard: string)
	local id = if type(t) == "table" then t.id else nil
	if id == nil or st.said_turn ~= id then
		st.said_base, st.said_turn = st.said or "", id
	end
	local all = join(st.said_base or "", heard)
	st.said = if #all <= MAX_SAID then all else nil
end
local function hand(st: any, t: any, heard: string)
	st.handed = heard
	say(st, t, heard)
end
local function forget_said(st: any)
	st.said, st.said_base, st.said_turn = nil, nil, nil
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
	local text = join(t.before or t.prefix or "", heard)
	local after: string = t.after or ""
	if after == "" then
		return text
	elseif text == "" or string.find(after, "^[%.,;:!%?%)%]]") then
		return text .. after
	end
	return text .. " " .. after
end

-- Where the caret is left by a turn that ended with its words in the
-- draft: after them, when text follows; else at the end.
local function leave_caret(c: any, t: any)
	local heard = heard_words(t)
	if c.draft ~= t.expect then
		return
	end
	local moved = t.moved
	if type(moved) == "table" then
		-- The owner moved the caret while the turn listened: it is where
		-- they put it. Before the words, it has not moved; at or after
		-- them, it has moved with the text (as the host moves its own).
		local draft: string = c.draft or ""
		local shift = if moved.a >= #(t.before or "") then #draft - moved.len else 0
		local a, b = boundary(draft, moved.a + shift), boundary(draft, moved.b + shift)
		c.caret = if a >= #draft then nil else { a, b }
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

-- A send's images reached the thread: the daemon has posted them and
-- forgotten them, so a copy put back on the composer meanwhile (the send
-- was given up on, and arrived after all) goes.
local function delivered_images(c: any?, entry: any)
	if not c or type(entry.attachments) ~= "table" or #entry.attachments == 0 or type(c.attachments) ~= "table" then
		return
	end
	local list: { any } = {}
	for _, h in c.attachments do
		if not table.find(entry.attachments, h) then
			table.insert(list, h)
		end
	end
	c.attachments = if #list > 0 then list else nil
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

-- The selection belongs to the pad. Only the toggle and the owner's
-- silence limit change it. A covered chat or a failed listen merely waits.
local function hands_free(st: any, out: { any }, on: boolean, why: string?, tone: string?)
	st.sticky, Z.hands_free = on, on
	-- (tone: the last sound of a background session, played as it is let go.)
	fx(out, { type = "session", on = on, tone = tone })
	st.paused, st.editing_draft, st.retry_at, st.failures = nil, nil, nil, nil
	st.ended = if on then nil else "Hands-free off" .. (if why then ": " .. why else "")
	log(out, if on then "hands-free on" else st.ended)
	if not on then fx(out, { type = "cue", off = true }) end
end

local PAUSE_NOTICE = 4
local MAX_BACKOFF_STEPS = 4

local function pause(st: any, out: { any }, why: string)
	if not st.sticky or st.paused == why then return end
	if not st.paused then
		fx(out, { type = "timer", name = "paused", delay = PAUSE_NOTICE, event = { type = "pause_notice" } })
	end
	st.paused = why
	log(out, "hands-free paused (" .. why .. ")")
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
		pause(st, out, why)
	end
end

local function failed(st: any, out: { any })
	if not st.sticky then return end
	st.failures = math.min((st.failures or 0) + 1, MAX_BACKOFF_STEPS)
	st.retry_at = env.now() + RETRY_DELAY * 2 ^ (st.failures - 1)
	pause(st, out, "waiting for the microphone")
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
-- A session that ended without making its words final (it failed, its
-- link dropped, it gave up on a silence) leaves those words unconfirmed:
-- they are kept, and the turn can no longer send itself (interrupted).
local function keep_unconfirmed(t: any)
	if (t.heard or "") ~= "" then
		t.done = join(t.done or "", t.heard)
		t.heard = ""
		t.uncertain, t.interrupted = true, true
	end
end

local finish: (c: any, out: { any }, certain: boolean) -> ()

-- Voice is off (env.device_ok): the owner chose hosted recognition, it
-- cannot be used, and they would rather have no voice than the device's
-- recogniser. The turn ends unsent; whatever it heard stays in the draft
-- for the owner to send or fix by hand. Only an empty draft can reopen.
local function voice_off(c: any, out: { any }, why: string)
	local t = c.turn
	local st = vstate(c)
	keep_unconfirmed(t)
	c.draft = turn_words(t)
	t.expect = c.draft
	t.cancel = true
	if t.link_lost then st.note = LINK_LOST end
	t.reason = why
	failed(st, out)
	finish(c, out, true)
	fx(out, { type = "stop_listening" })
end

-- Starts the listen now: hosted when it can be, else the device's own,
-- which only listens where the owner allows it (env.device_ok). This is
-- the one place a turn asks the host to listen.
local function listen_now(c: any, out: { any })
	local t = c.turn
	t.hosting = env.hosted()
	if not t.hosting and not env.device_ok() then
		voice_off(c, out, "voice is off: hosted recognition cannot be used")
		return
	end
	t.heard_at = env.now()
	-- wait: a hands-free turn nobody has spoken in yet. The host listens
	-- for a voice itself and sends nothing until there is one (🎯T1519).
	-- After words it streams as ever: the pause is counted from them.
	fx(out, { type = "hear", hosted = t.hosting, wait = t.how == "free" and not t.first })
end

local function hear(c: any, out: { any }, delay: number?)
	local t = c.turn
	keep_unconfirmed(t)
	t.hears = (t.hears or 0) + 1
	if delay then
		fx(out, { type = "timer", name = "hear", delay = delay, event = { type = "hear", turn = t.id, n = t.hears } })
	else
		listen_now(c, out)
	end
end

local function start_turn(c: any, out: { any }, how: string)
	local st = vstate(c)
	st.paused, st.ended, st.retry_at = nil, nil, nil
	fx(out, { type = "hush" })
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
		fresh = trim(draft) == "",
		before = trim(string.sub(draft, 1, from)),
		after = trim(string.sub(draft, to + 1)),
		done = "",
		heard = "",
		expect = c.draft,
		held = how == "key",
		uncertain = false,
		link_lost = false,
		cancel = false,
		silent = 0,
		waited = 0,
		retries = 0,
		redials = 0,
		hears = 0,
		tapped = env.now(),
	}
	st.note, st.fallback = nil, nil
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
local function close_turn(c: any, out: { any }, reason: string)
	local t = c.turn
	if not t then
		return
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
	fx(out, { type = "stop_listening" })
	log(out, "listening ended: " .. reason .. ", not sent", { reason = reason, sent = false })
end

-- The audio went elsewhere (a call, another app recording, a duck or a
-- passing loss of focus) under a hands-free turn: the microphone closes at
-- once and the turn stays, words, fresh and all, so that what the owner
-- says after it appends and the turn can still send itself. Closing it
-- would leave words the owner cannot send from a locked phone and nothing
-- that ever listens again. Words not yet final are kept as heard: only the
-- audio at the instant of the cut is lost.
local function suspend(c: any, out: { any }, why: string)
	local t = c.turn
	if t.phase == "suspended" then return end
	if t.phase == "stopping" then
		-- The stop was already asked for: its final cannot come now.
		-- What there is ends the turn as the stop would have.
		t.reason = t.reason or why
		finish(c, out, true)
		fx(out, { type = "stop_listening" })
		return
	end
	if (t.heard or "") ~= "" then
		t.done = join(t.done or "", t.heard)
		t.heard = ""
	end
	c.draft = turn_words(t)
	t.expect = c.draft
	t.phase, t.held, t.resuming = "suspended", false, nil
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
local function take_over(c: any, out: { any }, reason: string, tapped: boolean?)
	local st = vstate(c)
	Z.epoch += 1
	if tapped and st.sticky then st.editing_draft = true end
	pause(st, out, if st.editing_draft then "editing the draft" else reason)
	if not c.turn then
		return
	end
	-- (A tap needs nothing more: the caret is where the finger put it, and
	-- the field is the host's.)
	local _ = tapped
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
function M.shared_handles(c: any): { string }
	if host.chat_query == nil or type(c.thread_id) ~= "string" or c.thread_id == "" then
		return {}
	end
	local ok, rows = pcall(host.chat_query, "SELECT * FROM picture WHERE thread_id = ? AND message_id = ''", { c.thread_id })
	if not ok or type(rows) ~= "table" then
		return {}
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
	return out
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
		-- Being dictated, or dictated and left unsent with a line saying so.
		-- The connection-loss line is not kept: a reload must not repeat it
		-- or call the draft a restart. The words themselves stay.
		voice = t ~= nil or (st.note ~= nil and st.note ~= LINK_LOST and heard ~= ""),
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

-- Empties the box: its words are in a message, or put away in their row.
local function empty_box(c: any)
	c.draft, c.caret, c.attachments, c.editing = "", nil, nil, nil
	local st = vstate(c)
	st.note, st.handed, st.dictation = nil, nil, nil
	forget_said(st)
end

-- Puts a record in the box. Words that were being dictated come back as
-- words, unsent, with a line that says so: nothing listens again and nothing
-- is sent until the owner does it.
local function fill_box(c: any, out: { any }, r: any)
	empty_box(c)
	local st = vstate(c)
	c.draft = r.text
	c.attachments = if r.attachments then table.clone(r.attachments) else nil
	c.editing = if r.editing then table.clone(r.editing) else nil
	if trim(r.text) ~= "" then
		st.handed = if r.heard ~= "" then r.heard else nil
		-- (The row keeps the last turn's words; earlier turns went with the app.)
		st.said = st.handed
		if r.voice then
			st.note = RECOVERED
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
	if c.kept and same_words(c.kept, record) and c.kept.voice == record.voice and c.kept.heard == record.heard then
		return true
	end
	-- Until the write is known to have been made, what the row holds is not.
	c.kept = nil
	for _ = 1, 2 do
		local rev = (c.draft_rev or 0) + 1
		if compose.keep(c.draft_of, rev, record) then
			c.draft_rev, c.kept = rev, record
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
		fx(out, { type = "journal" })
	end
	if legacy then
		host.legacy_composer("retire")
	end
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
	if not keep(c) then
		c.error = NOT_KEPT
		return false
	end
	local st = vstate(c)
	local handed, dictation = st.handed, st.dictation
	local said: any = st.said
	local spoken = by_voice or env.dictated(c, words)
	local topic = env.topic(c)
	-- The words are about a card only if the owner chose it (opened it by hand,
	-- or chose it on the other device). One the pad opened by itself is not
	-- what they were saying, however long it has been up.
	local name = new_name(c, WORDS_LETTER)
	-- From here until the box is emptied, an interruption leaves the rows to
	-- say whether this went (reconcile).
	c.unsure = true
	if compose.send(name, c.thread_id, c.draft_rev, words, spoken, if topic and topic.chosen == true then { id = topic.id, name = topic.name or topic.title } else nil, env.speaker(c, spoken)) ~= true then
		st.handed = handed
		c.error = NOT_KEPT
		return false
	end
	st.editing_draft = nil
	if env.sent then env.sent(c, spoken) end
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
	if compose.resend(name, c.thread_id, refused.text, refused.spoken, refused.id, env.speaker(c, refused.spoken), refused) == true then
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

-- What makes two requests one message, so that sending it again (after a
-- failure, or after the app started again) is the same message to T3,
-- which posts it once. A message with images: its words and images, in its
-- thread. A topic's answer: the topic, the question it answered
-- (ask_hash), the option and its words. Two answers to two questions are
-- two messages whatever their words, and so are the same words typed under
-- two topics.
-- The questions an answer of this pad's has reached the thread for, by
-- topic and ask_hash (newest last; journalled). A question is answered once:
-- another tap on it, whatever the panel shows by then, sends nothing.
-- The list is this pad's history of those questions. It is kept in full,
-- so an older choice is not sent again merely because later ones arrived.
local function question_of(ans: any): string?
	if type(ans) ~= "table" or type(ans.topic) ~= "table" or type(ans.topic.id) ~= "string" then
		return nil
	end
	-- The question is the topic and the ask. A later timestamp of the same
	-- ask is the same question, so it is not sent again.
	return ans.topic.id .. "|" .. tostring(ans.topic.ask_hash or "") .. "|" .. tostring(ans.topic.answer_key or "")
end
local function was_answered(ans: any): boolean
	local q = question_of(ans)
	return q ~= nil and table.find(Z.answered, q) ~= nil
end
local function note_answered(ans: any)
	local q = question_of(ans)
	if q == nil or table.find(Z.answered, q) then
		return
	end
	table.insert(Z.answered, q)
end

local function same_message(e: any, thread: any, words: string, handles: { any }, _topic_id: string, ans: any?): boolean
	if e.thread ~= thread or e.text ~= words then
		return false
	end
	if ans ~= nil then
		local a = e.answer
		return type(a) == "table" and type(a.topic) == "table" and a.topic.id == ans.topic.id
			and a.topic.ask_hash == ans.topic.ask_hash and a.topic.answer_key == ans.topic.answer_key and a.index == ans.index
	end
	-- Typed or dictated words name no topic to the daemon (🎯T156), so the
	-- topic open when they were sent is not part of what they are: the same
	-- words again, after a failure, are the same message whatever is open.
	return e.answer == nil and same_list(e.attachments, handles)
end

-- No answer says nothing about the message: the service restarting, the
-- network, a reply that took too long. Every other status is the
-- service's word on it.
local function unanswered(status: number): boolean
	return status == 0 or status == 502 or status == 503 or status == 504
end

-- A request that got no answer is still the owner's and still on its way: it
-- is asked again, under the same name, until the service has it or
-- refuses it. The service lands one name once, so asking again never
-- makes a second message. Silence never makes a message "not sent"
-- (🎯T1465: two messages that had landed showed red for minutes).
local function retry_send(out: { any }, entry: any, delay: number?)
	entry.waiting, entry.failed, entry.slow = false, nil, true
	entry.tries = (entry.tries or 0) + 1
	local wait = delay or SEND_RETRY[math.min(entry.tries, #SEND_RETRY)]
	fx(out, { type = "untimer", name = "patience:" .. entry.name })
	fx(out, { type = "timer", name = "retry:" .. entry.name, delay = wait, event = { type = "send_retry", name = entry.name, gen = entry.gen } })
	fx(out, { type = "journal" })
	fx(out, { type = "slow", name = entry.name, send = entry })
end

-- Puts a send on its way: its one bubble, the request, the patience.
local function launch(out: { any }, entry: any)
	entry.waiting = true
	Z.last = entry.name
	-- Kept safe before the request goes: if the app dies now, the send is
	-- still known, by its name, when it starts again.
	fx(out, { type = "journal" })
	fx(out, { type = "bubble", send = entry })
	fx(out, { type = "post", send = entry, gen = entry.gen })
	fx(out, { type = "timer", name = "patience:" .. entry.name, delay = SEND_PATIENCE, event = { type = "patience", name = entry.name, gen = entry.gen } })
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
	end
	return nil
end

-- The edit of a message that the thread does not have yet, if there is one.
local function edit_of(thread: any, m: any): (any?, number?)
	for i, e in Z.outbox do
		if e.edit and e.thread == thread and (e.edit.ref == m.message_id or e.edit.ref == m.id) then
			return e, i
		end
	end
	return nil, nil
end

-- What the sheet shows of a message's edit that is not settled, or nil:
-- {text, state = "sending" | "unsent" | "refused", name}.
function M.edit_of(c: any, m: any): any?
	local e = edit_of(c.thread_id, m)
	if not e then
		return nil
	end
	return { text = e.text, name = e.name, state = if e.refused then "refused" elseif e.waiting then "sending" else "unsent" }
end

-- Whether a message can be opened for editing: the owner's own, in the
-- thread (not on its way, not failed), whole, on a daemon that takes edits.
-- A tapped answer is not the owner's words and is not shown (M.from_pad):
-- it is never opened for editing.
function M.editable(c: any, m: any): boolean
	return c.mirror == true and m.from == "owner" and not m.pending and not m.failed and not m.truncated
		and not M.from_pad(m)
		and ref_of(m) ~= nil and env.can_send(c) and env.can_edit(c)
end

local function drop_edit(out: { any }, at: number)
	local e = table.remove(Z.outbox, at)
	fx(out, { type = "untimer", name = "patience:" .. e.name })
	fx(out, { type = "untimer", name = "retry:" .. e.name })
	fx(out, { type = "journal" })
end

-- Sends an edit's note: its first time, or again.
local function post_edit(out: { any }, e: any)
	e.failed, e.refused, e.status, e.why = nil, nil, nil, nil
	e.waiting = true
	fx(out, { type = "untimer", name = "retry:" .. e.name })
	-- Kept safe before the request goes, as a send is: an app that dies
	-- now still has the edit to send when it starts again.
	fx(out, { type = "journal" })
	fx(out, { type = "post", send = e, gen = e.gen })
	fx(out, { type = "timer", name = "patience:" .. e.name, delay = SEND_PATIENCE, event = { type = "patience", name = e.name, gen = e.gen } })
end

-- An edit's note did not get through: it is sent again by itself.
local function retry_edit(out: { any }, e: any, delay: number?)
	e.waiting, e.failed = false, true
	e.tries = (e.tries or 0) + 1
	local wait = delay or EDIT_RETRY[math.min(e.tries, #EDIT_RETRY)]
	fx(out, { type = "timer", name = "retry:" .. e.name, delay = wait, event = { type = "edit_retry", name = e.name, gen = e.gen } })
	fx(out, { type = "journal" })
end

-- Every edit that is not through, is not refused and is not open in the
-- composer is on a timer to be sent again. Called wherever the timers
-- were lost or held back (a new bundle, an app started again, the sheet
-- closed), so that no edit is ever left unsent with nothing to send it.
-- idle_only: one on its way now is left to its own answer.
local function rearm_edits(c: any?, out: { any }, delay: number?, idle_only: boolean?)
	for _, e in Z.outbox do
		if e.edit and not e.refused and not (idle_only and e.waiting) then
			local open = c ~= nil and c.editing ~= nil and c.editing.ref == e.edit.ref and e.thread == c.thread_id
			if not open then
				e.tries = 0
				retry_edit(out, e, delay)
			else
				e.waiting, e.failed = false, true
			end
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
	if unsettled then
		-- It is not sent again by itself while the owner has it open.
		fx(out, { type = "untimer", name = "retry:" .. unsettled.name })
	end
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
	if unsettled and at and not unsettled.waiting then
		if discard then
			-- The owner gives the unsent edit up: the message is as the thread has it.
			drop_edit(out, at)
			fx(out, { type = "edit_dropped", name = unsettled.name })
		elseif unsettled.failed then
			unsettled.tries = 0
			retry_edit(out, unsettled)
		end
	end
end

-- Saves the composer's edit: the message reads as the composer has it, and
-- one note is put on its way to say so. False when nothing was saved; why
-- is on the sheet.
local function save_edit(c: any, out: { any }): boolean
	local ed = c.editing
	local words = trim(c.draft or "")
	if not env.can_send(c) then
		return false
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
		tries = 0,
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
	-- Room is made by the oldest edit the daemon refused, never by one that
	-- is still being tried.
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

local function edit_failed(out: { any }, entry: any, ev: any)
	fx(out, { type = "untimer", name = "patience:" .. entry.name })
	local status = tonumber(ev.status) or 0
	if EDIT_REFUSED[status] then
		entry.waiting, entry.failed, entry.refused = false, nil, true
		entry.status, entry.why = status, ev.res
		fx(out, { type = "journal" })
	else
		retry_edit(out, entry)
	end
	fx(out, { type = "edit_undelivered", name = entry.name, send = entry, status = status, res = ev.res, timed_out = ev.timed_out, refused = entry.refused == true })
end

-- Puts words on their way to the thread: the draft (text nil), or a topic's
-- answer (ans: {topic = snapshot, index, label, words, print}; the draft is
-- left alone). One path for every send there is. False when nothing was
-- sent; why is on the sheet.
local function send(c: any, out: { any }, text: string?, by_voice: boolean, ans: any?): boolean
	if not env.can_send(c) then
		return false
	end
	if ans ~= nil and was_answered(ans) then
		-- This question has had its answer from this pad already.
		return false
	end
	local of_draft = text == nil
	if of_draft and c.editing then
		-- The composer holds an earlier message: sending it saves the edit.
		return save_edit(c, out)
	end
	if of_draft then
		for _, h in M.shared_handles(c) do
			if not crop.find(attachments_of(c), h) and #attachments_of(c) < 8 then
				c.attachments = c.attachments or {}
				table.insert(c.attachments, h)
			end
		end
	end
	local words = trim(if text ~= nil then text else (c.draft or ""))
	local handles: { any } = if of_draft and type(c.attachments) == "table" then c.attachments else {}
	if words == "" and #handles == 0 then
		return false
	end
	-- A live-location or near-home phrase is not a message to the agent.
	if of_draft and #handles == 0 and ((host.region_watch and require("practice").take(words)) or liveloc.take(words) or require("nearhome").take(words)) then
		empty_box(c)
		return false
	end
	if of_draft and c.mirror and c.draft_of ~= c.thread_id then
		return false
	end
	if of_draft then
		local why = env.refuse(c)
		if why then
			-- Refused before it began: the draft and what is staged stay as
			-- they were.
			c.error = why
			return false
		end
	end
	c.error, c.notice = nil, nil
	if not c.mirror then
		if of_draft then
			c.draft = ""
		end
		fx(out, { type = "legacy_send", text = words })
		return true
	end
	if of_draft then
		return send_box(c, out, words, by_voice)
	end
	-- An answer goes under its own topic, as it stood when it was tapped;
	-- typed words under the topic chosen now.
	local topic = if ans ~= nil then ans.topic else env.topic(c)
	local topic_id = if topic then topic.id else ""
	-- A send that failed may have reached T3 all the same (the answer was
	-- lost), so the same message goes again under the same name, and T3
	-- posts it once. Only a send that failed is taken up again: a message
	-- sent twice on purpose, the second before the first is answered, is
	-- two messages. One still going again by itself (no answer yet,
	-- retry_send) is taken up too: typing it again is asking again.
	local entry: any = nil
	for _, e in Z.outbox do
		-- A refusal that stays in the outbox kept its name (422): the same
		-- words again are that message. One the daemon will never take is
		-- already gone from here.
		if not e.edit and (e.failed or e.slow) and not e.waiting and same_message(e, c.thread_id, words, handles, topic_id, ans) then
			entry = e
			break
		end
	end
	if entry then
		entry.failed = nil
		entry.gen = (entry.gen or 0) + 1
		if entry.topic == nil and entry.topic_id ~= nil and entry.topic_id ~= "" then
			-- (From a bundle that kept only the topic's id: what the topic
			-- asked then is not known, so its arrival answers nothing.)
			entry.topic = { id = entry.topic_id, chosen = false }
		end
	else
		-- A bubble on the screen that says this very message was not sent
		-- is that message too, though its send is no longer held (it was
		-- refused, or settled after the state the app started from was
		-- saved): it goes again under its name, so that if it did arrive,
		-- T3 still has it once.
		local before: any = nil
		for _, m in c.messages do
			local under = if type(m.sent_under) == "table" and type(m.sent_under.id) == "string" then m.sent_under.id else ""
			-- (Never a name the outbox still holds: that send is another
			-- message, for another thread or topic, and a name is never used
			-- for two.)
			-- (Its images are part of it: the same words with other images are
			-- another message.)
			local had: { any } = if type(m.handles) == "table" then m.handles else {}
			if m.failed and not m.id and type(m.name) == "string" and find_send(m.name) == nil and m.text == words and (ans == nil or under == topic_id)
				and same_message({ thread = c.thread_id, text = m.text, answer = m.answer, topic_id = under, attachments = had }, c.thread_id, words, handles, topic_id, ans) then
				before = m
				break
			end
		end
		if before and ans == nil then
			topic = if type(before.sent_under) == "table" then before.sent_under else nil
		end
		entry = {
			-- (Its first letter is its kind: M.from_pad.)
			name = if before then before.name else new_name(c, if ans ~= nil then ANSWER_LETTER else WORDS_LETTER),
			thread = c.thread_id,
			text = words,
			topic_id = topic_id,
			attachments = table.clone(handles),
			topic = topic,
			answer = ans,
			-- (Not a first attempt, when it takes a bubble's name up.)
			gen = if before then 2 else 1,
		}
		table.insert(Z.outbox, entry)
		-- Room is made by the oldest that failed, never by refusing this one.
		local i = 1
		while #Z.outbox > MAX_KEPT and i <= #Z.outbox do
			-- (Never an edit: one that is not through is tried again, not dropped.)
			if Z.outbox[i].failed and not Z.outbox[i].waiting and not Z.outbox[i].edit then
				table.remove(Z.outbox, i)
			else
				i += 1
			end
		end
	end
	-- A topic's answer leaves the topic chosen; the draft's send spends it.
	entry.keep_topic = not of_draft
	-- Dictated: sent by the voice turn, or dictated and then taken over.
	entry.spoken = by_voice or (of_draft and env.dictated(c, words))
	if of_draft then
		local kept = vstate(c).dictation
		if entry.spoken and type(kept) == "table" then
			doubts.keep(entry.name, kept.doubts)
		end
		-- The box's words and images are this request's now: a draft still at
		-- this revision is spent (draft_row).
		entry.rev = c.draft_rev
		empty_box(c)
	end
	launch(out, entry)
	return true
end

-- The owner asked for a message that was not sent to go again (a tap on
-- its bubble): the same message, by its name, under its own topic. A
-- bubble whose send is no longer held (it was refused, or the app started
-- again since) is sent again from the bubble.
local function retry(c: any, out: { any }, name: any)
	if not env.can_send(c) or not c.mirror then
		return
	end
	for _, m in compose.sent(c.thread_id) do
		if m.id == name then
			if m.refused ~= "" and not m.replaced then
				send_again(c, out, m)
			end
			return
		end
	end
	local entry = find_send(name)
	if entry then
		if entry.waiting or entry.thread ~= c.thread_id then
			return
		end
		entry.failed, entry.refused, entry.tries = nil, nil, 0
		fx(out, { type = "untimer", name = "retry:" .. entry.name })
		entry.gen = (entry.gen or 0) + 1
		c.error, c.notice = nil, nil
		launch(out, entry)
		return
	end
	for _, m in c.messages do
		if m.name == name and m.failed and not m.id then
			local topic = if type(m.sent_under) == "table" then m.sent_under else nil
			entry = {
				name = m.name,
				thread = c.thread_id,
				text = m.text,
				topic_id = if topic then topic.id else "",
				-- (The images it carried go again with it; one the daemon no
				-- longer has is refused, and the sheet says so.)
				attachments = if type(m.handles) == "table" then table.clone(m.handles) else {},
				topic = topic,
				answer = m.answer,
				keep_topic = m.answer ~= nil,
				gen = 2,
			}
			table.insert(Z.outbox, entry)
			c.error, c.notice = nil, nil
			launch(out, entry)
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
	local echoed = same and owned and not t.cancel and not nothing and heard ~= "" and env.echo(c, heard)
	local lost = not certain or t.uncertain == true
	-- (An image still on its way to the daemon is attached too: env.refuse.)
	local staged = #attachments_of(c) > 0 or env.refuse(c) ~= nil
	-- Words dictated into an earlier message being edited are the owner's
	-- to check: the edit is saved by them, never by the turn.
	local editing = c.editing ~= nil
	local seen = may_dictate(t.how)
	-- (fresh: nil on a turn carried across from a bundle before the rule.)
	local fresh = if t.fresh ~= nil then t.fresh == true else trim(t.original or t.prefix or "") == ""
	local go = same and owned and fresh and not lost and not staged and not editing and seen and heard ~= "" and not nothing and not echoed and not t.cancel
		and trim(c.draft or "") ~= "" and env.can_send(c)
	local reason = if not same then "the conversation changed"
		elseif not owned then "the owner changed the draft"
		elseif echoed then "it may be the agent's own reply being spoken (kept in the draft)"
		elseif nothing then "only noise was heard"
		elseif heard == "" then (t.reason or "the recogniser stopped") .. " (nothing heard in this turn)"
		elseif lost then (t.reason or "the recogniser stopped") .. " (the last words did not arrive)"
		elseif staged then (t.reason or "the recogniser stopped") .. " (an image is attached)"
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
	local sent = go and send(c, out, nil, true)
	if same and not sent and not nothing and heard ~= "" and trim(c.draft or "") ~= "" then
		-- It ends unsent and leaves its words for the owner to send by hand:
		-- still theirs as dictated.
		hand(st, t, heard)
		st.dictation = dictation_of(t)
	end
	if same and owned and not sent and not nothing and not t.cancel then
		-- Unsent, and not by the owner's choice: the sheet says so, for as
		-- long as the words wait.
		st.note = if echoed then ECHOED
			elseif lost and heard == "" then NOTHING_ARRIVED
			elseif lost and t.link_lost then LINK_LOST
			elseif lost and t.interrupted then INTERRUPTED
			elseif lost then NOT_CONFIRMED
			elseif staged and heard ~= "" then STAGED
			elseif editing and heard ~= "" then EDITING
			else st.note
	end
	log(out, "listening ended: " .. reason .. (if sent then ", sent" else ", not sent"),
		{ chars = #(c.draft or ""), reason = reason, sent = sent, how = t.how, engine = t.engine,
			-- (How often the pause was counted aloud and how many ticks that
			-- took: one count of COUNT_BEATS - 1 ticks is a pause no tick disturbed.)
			counts = t.counts, ticks = t.ticks })
	-- A reply that arrived while the owner was talking was held back: it
	-- is said now, never over an open microphone.
	fx(out, { type = "consider" })
	if sent then
		fx(out, { type = "cue", sent = true })
		-- Only a gate on reopening the hands-free microphone. Each
		-- reply is owed independently on its owner_message row.
		st.mic_wait = true
		-- (When, so voice.luau can bound it: the agent's own pace is not the
		-- owner's to wait for.)
		st.mic_wait_at = env.now()
	elseif st.sticky then
		if not owned or trim(c.draft or "") ~= "" then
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
		fx(out, { type = "stop_listening" })
	end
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

-- After the final rescued a pause, never send the earlier segment on
-- its own if the next connection failed. Keep the draft for review.
local function recover_tail(c: any, out: { any }): boolean
	local t = c.turn
	if not t.continuation or t.recovered or not t.paused or t.cancel
		or c.draft ~= t.expect or not may_dictate(t.how) or S.mic_elsewhere or not env.can_listen() then return false end
	keep_unconfirmed(t)
	t.recovered, t.uncertain, t.interrupted = true, true, true
	t.phase, t.paused, t.waited, t.reason = "listening", nil, 0, nil
	t.left = math.max(FIRST_WORD_WAIT, env.pause())
	fx(out, { type = "cue", off = true, failure = true })
	hear(c, out, RETRY_DELAY)
	return true
end

local function on_speech(c: any, out: { any }, ev: any)
	local t = c.turn
	if not t or type(ev) ~= "table" then
		if not t and type(ev) == "table" and type(ev.error) == "string"
			and string.find(ev.error, "could not be transcribed", 1, true) then
			vstate(c).note = "Some words may be missing. Check the draft and repeat them."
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
		t.started = true
		return
	end
	collect(t, ev)
	if ev.error then
		local err = tostring(ev.error)
		if S.background_audio and (t.hosting or hopeless(err)) then
			fx(out, { type = "cue", off = true, failure = true })
		end
		if stopping and err ~= "denied" and recover_tail(c, out) then return end
		if t.hosting and err == HOSTED_UNREACHED and ((t.heard or "") ~= "" or t.uncertain == true) then
			-- Words are on the draft and the link is gone. This sticks for
			-- the turn. A later final, even a confirmed one, is a new
			-- segment and does not prove the earlier audio arrived whole.
			t.link_lost = true
		end
		if t.hosting and err == HOSTED_UNREACHED and not stopping and t.redials < HOSTED_REDIALS then
			-- The link to the Mac dropped under a hosted listen: dial again,
			-- keeping what was heard, and give the pause a fresh start.
			t.redials += 1
			keep_unconfirmed(t)
			c.draft = turn_words(t)
			t.expect = c.draft
			if t.left ~= nil then
				t.left = env.pause()
			end
			log(out, "hosted recognition lost its link: dialling again (" .. tostring(t.redials) .. ")", { redials = t.redials })
			hear(c, out, HOSTED_REDIAL_DELAY)
		elseif t.hosting and err ~= "denied" then
			-- The hosted recogniser cannot be used just now: the device's own
			-- takes over, and the owner is told why (voice.luau).
			fx(out, { type = "hosted_down", error = err })
			if stopping then
				-- The listen was ending: its last words are lost with it.
				finish(c, out, false)
			elseif not env.device_ok() then
				voice_off(c, out, "voice is off: hosted recognition failed (" .. err .. ")")
			else
				t.hosting = false
				t.heard_at = env.now()
				keep_unconfirmed(t)
				fx(out, { type = "hear", hosted = false })
			end
		elseif err == "unavailable" and not stopping and env.relocale() then
			-- No model for the named language on this device: its own choice
			-- of language, still on the device.
			fx(out, { type = "any_locale" })
			hear(c, out)
		elseif stopping then
			-- A failure instead of the final: the last words are not known.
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
	local text = trim(tostring(ev.text or ""))
	if stopping and ev.final and t.continuation and text == "" and recover_tail(c, out) then return end
	if text ~= "" and not t.first then
		t.first = true
		st.failures = nil
		log(out, "first words", { ms = math.floor((env.now() - (t.tapped or env.now())) * 1000), engine = t.engine })
	end
	if text ~= "" and text ~= t.heard then
		-- New words: the pause starts again.
		t.extended, t.floor, t.loud = nil, nil, nil
		t.retries = 0
		t.left = if env.pause() > 0 then env.pause() else nil
	end
	-- A recogniser may, after a pause inside one listen, begin again with
	-- only the new words and no final for the old ones. Words already heard
	-- are then kept, not written over. (The hosted recogniser's words only
	-- ever grow or are revised at their tail.)
	local earlier = t.heard or ""
	if earlier ~= "" and (text == "" or (not t.hosting and new_passage(earlier, text))) then
		t.done = join(t.done or "", earlier)
		t.heard = ""
		if text ~= "" then
			log(out, "recogniser began a new passage: kept the earlier words", { kept = #earlier, new = #text, final = ev.final == true })
		end
	end
	if ev.final then
		t.done = join(t.done or "", text)
		t.heard = ""
		if not confirmed(ev) then
			-- Words nobody confirmed are in the turn now: it does not send
			-- itself, however it ends.
			t.uncertain = true
		end
	else
		t.heard = text
	end
	c.draft = turn_words(t)
	t.expect = c.draft
	if ev.final then
		if stopping and t.paused ~= nil and word_count(heard_words(t)) > t.paused then
			-- The quiet ran out and the stop was asked for, and the final
			-- brings words that were not there then: the owner was speaking
			-- again. The turn is not over. Listening goes on, after these
			-- words, and the quiet is counted afresh.
			t.phase, t.paused, t.reason, t.waited = "listening", nil, nil, 0
			t.continuation = t.hosting
			t.floor, t.loud, t.extended = nil, nil, nil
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

-- A beat of the pause has passed with `beats` still to go: the tick for it,
-- unless this turn's counts have been faint (FAINT_RUNS).
local function count_aloud(t: any, out: { any }, beats: number)
	if beats == COUNT_BEATS - 1 then
		-- A count begins: how many words the turn has gained since the last.
		local words = word_count(heard_words(t))
		if t.count_words ~= nil then
			t.faint = if words - t.count_words <= FAINT_WORDS then (t.faint or 0) + 1 else 0
			if t.faint == FAINT_RUNS then
				log(out, "the pause started again " .. tostring(FAINT_RUNS) .. " times with hardly a word: counted in silence from here", { ticks = t.ticks })
			end
		end
		t.count_words = words
		t.counts = (t.counts or 0) + 1
	end
	if (t.faint or 0) >= FAINT_RUNS then return end
	t.ticks = (t.ticks or 0) + 1
	fx(out, { type = "countdown", left = beats, of = COUNT_BEATS })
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
	elseif t.phase == "stopping" then
		t.waited += TICK
		if t.waited >= (if t.hosting then HOSTED_STOP_GRACE else STOP_GRACE) then
			if recover_tail(c, out) then
				fx(out, { type = "timer", name = "tick", delay = TICK, event = ev })
				return
			end
			t.reason = (t.reason or "") .. " (the host did not answer the stop)"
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
		local beat = env.pause() / COUNT_BEATS
		local was = math.ceil(t.left / beat - COUNT_SLACK)
		t.left -= TICK
		local beats = math.ceil(t.left / beat - COUNT_SLACK)
		if t.left <= 0 then
			stop_turn(c, out, false, "pause of " .. tostring(env.pause()) .. " s", true)
		elseif st.sticky and beats < was and beats < COUNT_BEATS then
			count_aloud(t, out, beats)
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
	press.talking = true
	fx(out, { type = "haptic", kind = "heavy" })
	log(out, "listening by the " .. TALK_KEY .. " key")
	start_turn(c, out, "key")
	press.turn = c.turn.id
end

-- The daemon answered a send, or did not.
local function on_ack(c: any?, out: { any }, ev: any)
	local entry, at = find_send(ev.name)
	local delivered = ev.ok == true and type(ev.res) == "table"
	if not entry then
		-- Settled already (a read brought the message back). An answer that
		-- says it arrived still mends a bubble that said it had not.
		if delivered then
			fx(out, { type = "delivered", name = ev.name, message_id = ev.res.message_id })
		end
		return
	end
	if entry.edit then
		if delivered then
			settle_edit(out, entry, at :: number, ev.res.message_id, false)
		elseif ev.gen == entry.gen and entry.waiting then
			edit_failed(out, entry, ev)
		end
		return
	end
	if delivered then
		table.remove(Z.outbox, at)
		delivered_images(c, entry)
		fx(out, { type = "journal" })
		fx(out, { type = "untimer", name = "patience:" .. entry.name })
		note_answered(entry.answer)
		fx(out, { type = "delivered", name = entry.name, message_id = ev.res.message_id, send = entry })
		fx(out, { type = "done", name = entry.name, accepted = true })
		return
	end
	if ev.gen ~= entry.gen then
		return -- an earlier attempt's failure: this one is still on its way
	end
	local status = tonumber(ev.status) or 0
	if unanswered(status) then
		retry_send(out, entry)
		return
	end
	entry.waiting = false
	entry.refused = true
	fx(out, { type = "untimer", name = "patience:" .. entry.name })
	-- Refused for good (another thread now, words the daemon will never
	-- take, an image it no longer has): it is not to be sent again. But
	-- only a first attempt's refusal says the message never arrived: when
	-- an earlier attempt went unanswered it may be in the thread already,
	-- so the name is kept, and the same words sent again (once the chat
	-- shows that thread again) are still that message, not a second one.
	local first = (entry.gen or 1) <= 1
	local never = status == 410 or ((status == 409 or status == 400) and first)
	if never then
		table.remove(Z.outbox, at)
	else
		entry.failed = true
	end
	fx(out, { type = "journal" })
	fx(out, { type = "undelivered", name = entry.name, status = status, res = ev.res, send = entry, never = never })
	fx(out, { type = "done", name = entry.name, accepted = false })
	-- Nothing goes back to the composer: the message, its words and its
	-- images, stays on its bubble, which says it was not sent and sends it
	-- again with a tap (retry) as the same message. The draft is the
	-- owner's alone, and a second way to send the same images would be a
	-- second message.
end

-- No answer in all this time: not delivered as far as the owner can tell.
local function on_patience(_c: any?, out: { any }, ev: any)
	local entry = find_send(ev.name)
	if not entry or entry.gen ~= ev.gen or not entry.waiting then
		return
	end
	if entry.edit then
		edit_failed(out, entry, { timed_out = true })
		return
	end
	-- Slow, not lost: asked again (retry_send). Any answer to the earlier
	-- ask that says it landed still settles it.
	retry_send(out, entry)
end

-- A thread read brought a send's message back: it arrived, whatever the
-- answer to the request said or will say.
local function on_seen(c: any?, out: { any }, ev: any)
	local entry, at = find_send(ev.name)
	if not entry then
		return
	end
	if entry.edit then
		settle_edit(out, entry, at :: number, ev.message_id, true)
		return
	end
	table.remove(Z.outbox, at)
	delivered_images(c, entry)
	fx(out, { type = "journal" })
	fx(out, { type = "untimer", name = "patience:" .. entry.name })
	note_answered(entry.answer)
	fx(out, { type = "delivered", name = entry.name, message_id = ev.message_id, send = entry, read = true })
	fx(out, { type = "done", name = entry.name, accepted = true })
end

-- Whether a draft turn is in flight: a voice turn is writing the draft, or
-- a send has not yet landed or been answered. A note to the agent waits for it.
local function draft_in_flight(c: any?): boolean
	if (c and c.turn ~= nil) or compose.on_its_way() ~= nil then
		return true
	end
	for _, e in Z.outbox do
		if e.waiting then
			return true
		end
	end
	return false
end

-- Notes to the agent (🎯T156). Z.note is the one note this pad owes and
-- has not settled; Z.next_note the one wanted after it, when it is on its
-- way already. A note is posted only when no draft turn is in flight; until
-- then it is held, and it goes by itself the moment that ends
-- (release_note, after every event), even if the sheet has been put away by
-- then.

-- Takes up the note wanted: the one that failed or is held, if it is the
-- same (its kind, topic and thread: then by the same name), or a new one
-- in place of it.
-- The names of notes that may have reached the thread though nobody knows
-- (one went unanswered, or failed in a way that does not say), by what they
-- say: {[thread|kind|id] = name}. The same note asked for again goes under
-- that name, so T3 posts it once even if the first did land. A name is let
-- go once its note is known to have arrived, or once a note saying the
-- opposite of it is put on its way (after that, the same words are news
-- again).
local MAX_UNSURE = 16
local function note_identity(thread: any, kind: any, id: any): string
	return tostring(thread) .. "|" .. tostring(kind) .. "|" .. tostring(id)
end
local function unsure_forget(note: any)
	local u = Z.unsure
	if type(u) ~= "table" then
		return
	end
	u[note_identity(note.thread, note.kind, note.id)] = nil
	local other = if note.kind == "select" then "clear" else "select"
	u[note_identity(note.thread, other, note.id)] = nil
end
local function unsure_keep(note: any)
	Z.unsure = if type(Z.unsure) == "table" then Z.unsure else {}
	local count = 0
	for _ in Z.unsure do
		count += 1
	end
	if count >= MAX_UNSURE then
		Z.unsure = {}
	end
	Z.unsure[note_identity(note.thread, note.kind, note.id)] = note.name
	-- This note may land, so the opposite one kept before it is news again
	-- once asked for: reusing its name would let T3 swallow it (posted once
	-- already, before this) while the daemon records it afresh, and the
	-- agent's picture and the daemon's would part.
	local other = if note.kind == "select" then "clear" else "select"
	Z.unsure[note_identity(note.thread, other, note.id)] = nil
end

local function take_note(thread: any, n: any): any
	local cur = Z.note
	if cur ~= nil and cur.thread == thread and cur.kind == n.kind and cur.id == n.id then
		cur.why, cur.guard = n.why, n.guard
		return cur
	end
	local unsure = if type(Z.unsure) == "table" then Z.unsure[note_identity(thread, n.kind, n.id)] else nil
	Z.seq += 1
	cur = {
		-- No "-", which ends the daemon's own part of the note's id.
		name = if type(unsure) == "string" then unsure else "s" .. tostring(Z.seq) .. "r" .. tostring(env.random()),
		thread = thread,
		kind = n.kind,
		id = n.id,
		why = n.why,
		guard = n.guard,
		-- When it was first made, kept by every retry: the daemon applies
		-- nothing made before a note it has applied already, so a retry that
		-- lands after a later note changes nothing.
		order = env.now(),
		gen = 0,
	}
	Z.note = cur
	return cur
end

local function launch_note(out: { any }, cur: any)
	-- From now until it is known to have arrived, it may have.
	unsure_keep(cur)
	cur.gen = (cur.gen or 0) + 1
	cur.held, cur.failed, cur.waiting = nil, nil, true
	fx(out, { type = "note_post", note = cur, gen = cur.gen })
	fx(out, { type = "timer", name = "note_patience", delay = NOTE_PATIENCE, event = { type = "note_patience", name = cur.name, gen = cur.gen } })
end

-- Puts a note to the agent on its way: {kind = "select" or "clear", id,
-- why?, guard?}. What became of it, as a word: "sent" (on its way now),
-- "same" (that very note is on its way already), "queued" (another note
-- is on its way: this one goes when it settles), "held" (a draft turn is in
-- flight: it goes when that ends), "unready" (the chat cannot send),
-- "invalid".
local function on_note(c: any?, out: { any }, ev: any): string
	local n = ev.note
	if type(n) ~= "table" or (n.kind ~= "select" and n.kind ~= "clear") or type(n.id) ~= "string" or n.id == "" then
		return "invalid"
	end
	if not c or not c.mirror or not env.can_send(c) then
		return "unready"
	end
	local cur = Z.note
	if cur and cur.waiting then
		if cur.thread == c.thread_id and cur.kind == n.kind and cur.id == n.id then
			Z.next_note = nil
			return "same"
		end
		Z.next_note = { thread = c.thread_id, kind = n.kind, id = n.id, why = n.why, guard = n.guard }
		return "queued"
	end
	Z.next_note = nil
	cur = take_note(c.thread_id, n)
	if draft_in_flight(c) then
		cur.held = true
		return "held"
	end
	launch_note(out, cur)
	return "sent"
end

-- No note is owed after all (what is chosen is what the agent knows): one
-- held or failed, or wanted next, is dropped. One on its way is not called
-- back.
local function on_note_cancel(_c: any?, _out: { any }, _ev: any)
	Z.next_note = nil
	if Z.note and not Z.note.waiting then
		Z.note = nil
	end
end

-- After every event: a held note goes once no draft turn is in flight, and
-- the note wanted next once the one before it has settled.
local function release_note(c: any?, out: { any })
	if Z.note and Z.note.waiting then
		return
	end
	if Z.next_note then
		local n = Z.next_note
		Z.next_note = nil
		take_note(n.thread, n).held = true
	end
	if Z.note and Z.note.held and not draft_in_flight(c) then
		launch_note(out, Z.note)
	end
end

-- The daemon answered a note, or did not. A refusal that says the note
-- can never go (another thread now, a topic no longer on the list, a body
-- it will not take) lets the name go; any other failure keeps it, so the
-- note tried again is the same note.
local function on_note_ack(_c: any?, out: { any }, ev: any)
	local cur = Z.note
	if not cur or cur.name ~= ev.name then
		-- A note given up on (it went unanswered, and was dropped or replaced
		-- since) that arrived after all: what the agent knows has changed,
		-- and whoever asked must hear it, or it tells the agent again.
		if ev.ok == true and type(ev.note) == "table" then
			unsure_forget(ev.note)
			fx(out, { type = "noted", note = ev.note, ok = true, res = ev.res, late = true })
		end
		return
	end
	if ev.ok == true then
		unsure_forget(cur)
		Z.note = nil
		fx(out, { type = "untimer", name = "note_patience" })
		fx(out, { type = "noted", note = cur, ok = true, res = ev.res })
		return
	end
	if ev.gen ~= cur.gen then
		return -- an earlier attempt's failure: this one is still on its way
	end
	fx(out, { type = "untimer", name = "note_patience" })
	local status = tonumber(ev.status) or 0
	cur.waiting = false
	local never = status == 400 or status == 404 or status == 409 or status == 410
	if never then
		-- (Refused before anything was posted: the name need not be kept.)
		local u = Z.unsure
		if type(u) == "table" and u[note_identity(cur.thread, cur.kind, cur.id)] == cur.name then
			u[note_identity(cur.thread, cur.kind, cur.id)] = nil
		end
		Z.note = nil
	else
		cur.failed = true
	end
	fx(out, { type = "noted", note = cur, ok = false, status = status, never = never })
end

local function on_note_patience(_c: any?, out: { any }, ev: any)
	local cur = Z.note
	if not cur or cur.name ~= ev.name or cur.gen ~= ev.gen or not cur.waiting then
		return
	end
	cur.waiting, cur.failed = false, true
	fx(out, { type = "noted", note = cur, ok = false, timed_out = true })
end

-- A new bundle has the chat an older one carried across, or (an older app)
-- the app has started again and has the state it last saved. No callback or
-- timer from before will ever run here. The box has been settled with the
-- rows already (settle), so what is here of it stands.
local function on_restored(c: any?, out: { any })
	-- (The host forgot which keys it was asked for. A chat carried across
	-- open is taken to be in front until the screen, built next, says.)
	Z.press, Z.captured, Z.can_talk, Z.visible, Z.ready = nil, false, false, c ~= nil, false
	Z.epoch += 1
	-- A send the last bundle had in flight will never be answered here. It
	-- may have reached T3 all the same, so sending the same words again
	-- reuses its name; and its bubble is given the patience it would have
	-- had, which a read that brings the message back cuts short.
	local pending: { [any]: boolean } = {}
	local shown: { [any]: boolean } = {}
	-- (Shown once the state this bundle starts from is settled, below: a
	-- state from another conversation shows none of them.)
	local to_show: { any } = {}
	if c then
		for _, m in c.messages do
			if m.name ~= nil then
				shown[m.name] = true
				if m.pending then
					pending[m.name] = true
				end
			end
		end
	end
	-- (A send whose message the transcript already holds has arrived.)
	for i = #Z.outbox, 1, -1 do
		local name = Z.outbox[i].name
		if c and not shown[name] then
			for _, m in c.messages do
				if M.names(m.message_id, name) then
					-- Settled: the same rule as a read that finds it.
					local e = table.remove(Z.outbox, i)
					if e.edit then
						fx(out, { type = "edit_delivered", name = name, send = e, message_id = m.message_id, read = true })
					else
						delivered_images(c, e)
						note_answered(e.answer)
						fx(out, { type = "delivered", name = name, message_id = m.message_id, send = e, read = true })
					end
					break
				end
			end
		end
	end
	for _, e in Z.outbox do
		e.gen = (e.gen or 0) + 1
		if e.edit then
			-- (An edit's note is nobody's bubble; it is taken up below.)
			continue
		end
		if c and not shown[e.name] and e.thread == c.thread_id then
			-- A send the saved state knows nothing of (it began after the
			-- state was saved): its words are the owner's and are shown, as
			-- on their way, until the service has it.
			pending[e.name] = true
			table.insert(to_show, e)
		end
		if e.refused then
			e.waiting, e.failed = false, true
		else
			-- Its answer went with the old bundle: it is asked again, under
			-- its own name, which lands it once (retry_send). A send an
			-- older bundle had given up on is the same: no answer is not a
			-- refusal.
			e.tries = 0
			retry_send(out, e, 1)
		end
	end
	-- An edit's note that was on its way, or waiting to be sent again, is
	-- sent again shortly: it has one name, so it is posted once. One the
	-- daemon refused waits for the owner, as it did; so does one the owner
	-- has open in the composer.
	rearm_edits(c, out, EDIT_RESUME)
	fx(out, { type = "journal" })
	if not c then
		return
	end
	-- A bubble that says its words are on their way, or were not sent, and
	-- whose send is no longer held: it was settled after this state was
	-- saved, and the state does not say how. The thread does: its latest
	-- page is read again (a message that arrived is matched to its bubble by
	-- name), and what is still shown as on its way after that was not sent
	-- (thread_read).
	local held: { [any]: boolean } = {}
	for _, e in Z.outbox do
		held[e.name] = true
	end
	-- Whatever this state shows, the first read puts back the bubble of any
	-- send of the thread it turns out to show (thread_read).
	Z.reconstruct = true
	-- (Where the caret was is not known to a bundle that has just begun:
	-- the field may be a new one. It is at the end until the host says.)
	c.caret = nil
	if c.turn then
		c.turn.moved = nil
	end
	c.orphans = nil
	for _, m in c.messages do
		if m.name ~= nil and not m.id and not held[m.name] and (m.pending or m.failed) then
			c.orphans = true
			c.next = nil
		end
	end
	local st = vstate(c)
	if st.note ~= RECOVERED and st.note ~= LINK_LOST and st.note ~= NOT_CONFIRMED then
		st.note = nil
	end
	for _, e in to_show do
		if e.thread == c.thread_id then
			fx(out, { type = "bubble", send = e })
		end
	end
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
		and t.thread == c.thread_id and env.can_listen() and may_dictate(t.how) and not S.mic_elsewhere
	if resume then
		Z.turns += 1
		t.id = Z.turns
		-- (The session the bundle before had going ended with it: what it had
		-- not made final is kept, and unconfirmed.)
		keep_unconfirmed(t)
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
		st.note = if t and t.link_lost then LINK_LOST
			elseif t and t.phase == "stopping" then NOT_CONFIRMED
			else INTERRUPTED
	end
	log(out, "listening ended: a new bundle took over a turn it cannot go on with, not sent", { how = t and t.how, phase = t and t.phase })
end

-- The reducer: the state (Z, and the open chat c) and one event in, the
-- state changed and the effects out. It asks env, and acts on nothing.
local function reduce(c: any?, ev: any, out: { any }): any
	local kind = ev.type
	if kind == "ack" then
		on_ack(c, out, ev)
	elseif kind == "note" then
		return on_note(c, out, ev)
	elseif kind == "note_cancel" then
		on_note_cancel(c, out, ev)
	elseif kind == "note_ack" then
		on_note_ack(c, out, ev)
	elseif kind == "note_patience" then
		on_note_patience(c, out, ev)
	elseif kind == "patience" then
		on_patience(c, out, ev)
	elseif kind == "seen" then
		on_seen(c, out, ev)
	elseif kind == "send_retry" then
		-- A send that got no answer is asked again (retry_send).
		local entry = find_send(ev.name)
		if entry and not entry.edit and not entry.waiting and not entry.refused and ev.gen == entry.gen then
			entry.gen = (entry.gen or 0) + 1
			entry.waiting = true
			fx(out, { type = "journal" })
			fx(out, { type = "post", send = entry, gen = entry.gen })
			fx(out, { type = "timer", name = "patience:" .. entry.name, delay = SEND_PATIENCE, event = { type = "patience", name = entry.name, gen = entry.gen } })
		end
	elseif kind == "edit_retry" then
		-- An edit's note goes again: its timer (which names the attempt it
		-- was set under), or the owner's tap on the message. Not while the
		-- owner has that message open in the composer.
		local entry = find_send(ev.name)
		local open = c ~= nil and c.editing ~= nil and entry ~= nil and entry.edit ~= nil
			and c.editing.ref == entry.edit.ref and entry.thread == c.thread_id
		if entry and entry.edit and entry.failed and not entry.refused and not entry.waiting and not open and (ev.gen == nil or ev.gen == entry.gen) then
			if ev.gen == nil then
				entry.tries = 0
			end
			entry.gen = (entry.gen or 0) + 1
			post_edit(out, entry)
		end
	elseif kind == "key" then
		on_key(c, out, ev.ev)
	elseif kind == "hold" then
		on_hold(c, out, ev)
	elseif kind == "restored" then
		on_restored(c, out)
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
		-- An edit not through that the owner had open in the composer was
		-- held back for them. The composer is gone: it is sent again by
		-- itself, like any other.
		rearm_edits(nil, out, nil, true)
	elseif kind == "resumed" then
		-- The app started with no saved state and took its sends up from
		-- the journal (M.resume): the edits among them are sent again.
		rearm_edits(c, out, EDIT_RESUME, true)
	elseif kind == "present" then
		-- Which sheet is in front, said on every build of the screen.
		Z.visible = ev.visible == true and c ~= nil
		Z.ready = ev.ready == true
		if c and Z.hands_free and not vstate(c).sticky then hands_free(vstate(c), out, true) end
		if c and not Z.visible then
			-- The chat is under another sheet: nothing listens where the
			-- owner cannot see it.
			if c.turn or (vstate(c).sticky and not vstate(c).paused) then
				take_over(c, out, "the chat is not in front")
			end
		end
		recapture(out)
	elseif kind == "lifecycle" then
		Z.front = ev.state == "active"
		if Z.front and c and vstate(c).sticky then fx(out, { type = "session", on = true }) end
	elseif kind == "updated" then
		-- Only the successful, unexpired installer callback can restore
		-- the selection. Wait for the chat and the usual foreground checks.
		if Z.hands_free == nil then hands_free(if c then vstate(c) else {}, out, true) end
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
		if c then
			Z.updating = env.now() + 2
			pause(vstate(c), out, "the app is updating")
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
			c.caret = edit_caret(old, text)
			if trim(text) == "" then
				st.note = nil
				st.handed = nil
				forget_said(st)
			end
		end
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
			c.caret = if a >= #draft then nil else { a, b }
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
		local list: { any } = table.clone(attachments_of(holder))
		local at = if type(ev.handle) == "string" then crop.find(list, ev.handle) else nil
		if kind == "stage" and not at and type(ev.handle) == "string" then
			table.insert(list, ev.handle)
			if type(c.dropped) == "table" then
				c.dropped[crop.hash(ev.handle)] = nil
			end
		elseif kind == "unstage" and type(ev.handle) == "string" then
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
	elseif kind == "thread_read" then
		if Z.reconstruct and c.thread_id ~= nil then
			-- The first read since the chat opened (or the app started
			-- again) has settled every send it brought back. A send of this
			-- thread still held, with no bubble here, is shown: as on its
			-- way if it is, and otherwise as not sent, which a tap sends
			-- again under its own name.
			Z.reconstruct = false
			local shown: { [any]: boolean } = {}
			for _, m in c.messages do
				if m.name ~= nil then
					shown[m.name] = true
				end
			end
			for _, e in Z.outbox do
				-- (An edit's note is nobody's bubble: its message shows it.)
				if not e.edit and e.thread == c.thread_id and not shown[e.name] then
					fx(out, { type = "bubble", send = e })
					if not e.waiting then
						e.failed = true
						fx(out, { type = "undelivered", name = e.name, orphan = true, send = e })
					end
				end
			end
		end
		-- The thread was read: a send it does not hold, and nobody does any
		-- more, was not sent.
		if c.orphans then
			c.orphans = nil
			for _, m in c.messages do
				if m.name ~= nil and not m.id and m.pending and not find_send(m.name) then
					m.pending, m.failed = nil, true
				end
			end
		end
	elseif kind == "opened" then
		-- The chat was opened afresh. The requests not yet settled are still
		-- the owner's: their bubbles are put back once the first read has
		-- said which thread this is (thread_read), and so is the draft of
		-- that conversation (settle).
		Z.reconstruct = true
	elseif kind == "edit_begin" then
		begin_edit(c, out, ev.key)
	elseif kind == "edit_cancel" then
		cancel_edit(c, out, ev.discard == true)
	elseif kind == "draft_tap" then
		take_over(c, out, "the owner tapped the draft", true)
	elseif kind == "send" then
		-- The owner sends the draft. A turn still writing it ends first:
		-- the words on the screen are the ones that go.
		local was = c.turn ~= nil
		if was and trim(c.draft or "") ~= "" and env.can_send(c) then
			take_over(c, out, "the owner sent the draft")
		end
		return send(c, out, nil, false)
	elseif kind == "answer" then
		-- A topic's answer, by a tap: the name it goes under, or nil.
		local ans = ev.answer
		if type(ans) ~= "table" or type(ans.topic) ~= "table" or type(ans.topic.id) ~= "string" then
			return nil
		end
		return if send(c, out, tostring(ans.words or ""), false, ans) then Z.last else nil
	elseif kind == "retry" then
		retry(c, out, ev.name)
	elseif kind == "talk" then
		if not c.turn and not env.can_listen() then
			return nil
		end
		if c.turn then
			-- A tap sends this turn. Only a hold changes hands-free.
			stop_turn(c, out, false, "tap on the microphone")
		elseif Z.visible and front() then
			-- said: the turn was asked for by voice (ears.luau), and these
			-- words came in the same breath, written down on the device.
			-- They are the turn's first words: on an empty box they go with
			-- it after the pause, as if the microphone had heard them.
			local said = if type(ev.said) == "string" then trim(ev.said) else ""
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
			c.draft = join(trim(c.draft or ""), trim(ev.said))
			hand(st, nil, trim(ev.said))
		end
	elseif kind == "end_session" and st.sticky then
		Z.epoch += 1
		close_turn(c, out, "hands-free ended")
		fx(out, { type = "hush" })
		-- (tone: the session's last sound, when nobody asked for the end.)
		hands_free(st, out, false, ev.reason, ev.tone)
	elseif kind == "hands_free" then
		if not Z.visible or not front() or (not st.sticky and not env.can_listen()) then return nil end
		st.note = nil
		if st.sticky and S.background_audio then
			return reduce(c, { type = "end_session" }, out)
		end
		hands_free(st, out, not st.sticky)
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
			close_turn(c, out, "the Mac is unreachable")
		end
		if not c.turn or c.turn.phase == "suspended" then
			pause(st, out, "the Mac is unreachable")
		end
	elseif kind == "mic_elsewhere" and st.sticky then
		-- (A turn with nothing in it yet closes: the next open is the same.)
		if c.turn and trim(heard_words(c.turn)) ~= "" then
			suspend(c, out, "another app is using the microphone")
		else
			close_turn(c, out, "another app is using the microphone")
		end
		pause(st, out, "another app is using the microphone")
	elseif kind == "resume_turn" then
		-- The audio is back after an interruption: the same turn hears
		-- again, after its words, and the pause is counted afresh.
		local t = c.turn
		if not st.sticky or not t or t.phase ~= "suspended" or S.mic_elsewhere
			or not may_dictate(t.how) or not env.can_listen() then return nil end
		if c.draft ~= t.expect or t.thread ~= c.thread_id then
			close_turn(c, out, "the draft changed while the audio was elsewhere")
			return reduce(c, { type = "open", epoch = Z.epoch }, out)
		end
		st.paused = nil
		t.phase, t.waited, t.paused = "listening", 0, nil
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
		if st.sticky and st.paused and M.audio_available() and not c.turn then
			fx(out, { type = "cue", off = true, failure = true })
		end
	elseif kind == "draft_blur" then
		st.editing_draft = nil
		if ev.idle then return reduce(c, { type = "open", epoch = Z.epoch }, out) end
	elseif kind == "open" or kind == "interrupt" then
		if not st.sticky or c.turn or not may_dictate("free") or (ev.epoch and ev.epoch ~= Z.epoch) then return nil end
		if S.background_audio and S.mac_unreachable then
			pause(st, out, "the Mac is unreachable")
		elseif st.editing_draft or c.editing then
			pause(st, out, "editing the draft")
		elseif trim(c.draft or "") ~= "" or #attachments_of(c) > 0 then
			wait_for_owner(st, out, "words or attachments are waiting in the draft")
		elseif S.mic_elsewhere then
			pause(st, out, "another app is using the microphone")
		elseif env.now() < (Z.updating or 0) then
			pause(st, out, "the app is updating")
		elseif not env.can_listen() or env.now() < (st.retry_at or 0) then
			pause(st, out, "waiting for recognition")
		elseif not st.mic_wait or kind == "interrupt" then
			start_turn(c, out, "free")
		end
	elseif kind == "cancel" then
		stop_turn(c, out, true, tostring(ev.reason or "cancelled on the status line"))
	elseif kind == "close" then
		-- Something else needs the microphone shut (a voice about to speak,
		-- the recognition source changed): nothing is sent.
		if c.turn and (ev.hosted_only ~= true or (c.turn.hosting and c.turn.phase ~= "stopping")) then
			close_turn(c, out, tostring(ev.reason or "closed"))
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
			keep_unconfirmed(t)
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
		st.editing_draft, st.mic_wait, st.thread = nil, nil, nil
		st.queued, st.unanswered = nil, nil
		-- The conversation now shown may have sends of its own still held:
		-- the next read puts their bubbles back.
		Z.reconstruct = true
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
			-- The voice module keeps the conversation's reply obligations.
			pause(st, out, "the app is in the background")
			st.editing_draft = nil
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
			release_note(S.chat, out)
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
			close_turn(c, {}, "interrupted")
			st.note = if trim(c.draft or "") ~= "" then INTERRUPTED else "Voice stopped. Tap Talk to retry."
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
	return { hands_free = Z.hands_free, doubts = doubts.export(), outbox = Z.outbox, legacy = Z.legacy, under = Z.under, seq = Z.seq, turns = Z.turns, note = Z.note, next_note = Z.next_note, unsure = Z.unsure }
end

-- What the journal holds: the requests not settled (plain data; the host
-- keeps it as it is given), and the questions answered.
function M.journal(): any
	local outbox = table.clone(Z.outbox)
	for _, e in Z.legacy do
		table.insert(outbox, e)
	end
	return { seq = Z.seq, outbox = outbox, answered = Z.answered }
end

-- The topic a plain message was sent under, once: nil when it is not one
-- this run sent, or has been asked for already; false when it had none.
function M.landed(name: string): any
	local topic = Z.under[name]
	Z.under[name] = nil
	return topic
end

-- Takes up a saved state (its outbox and counters), beside the journal the
-- host kept. The journal is never older than a saved state, so where there
-- is one, its outbox is the one that stands.
function M.import(outbox: any, saved: any)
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
	if type(s.under) == "table" then
		Z.under = s.under
	end
	-- Counters never go back: a name or a turn's id is not used twice.
	Z.seq = math.max(Z.seq, tonumber(s.seq) or 0, #Z.outbox)
	Z.turns = math.max(Z.turns, tonumber(s.turns) or 0)
	Z.seq = math.max(Z.seq, tonumber(kept.seq) or 0)
	if type(kept.answered) == "table" then
		for _, q in kept.answered do
			if type(q) == "string" and not table.find(Z.answered, q) then
				table.insert(Z.answered, q)
			end
		end
	end
	-- A note that was on its way when the bundle changed: its answer goes to
	-- the bundle that asked, so here it is one that failed, and is tried
	-- again under its name.
	if Z.note == nil and type(s.note) == "table" and type(s.note.name) == "string" then
		Z.note = s.note
		Z.note.waiting = false
		Z.note.failed = Z.note.held ~= true
	end
	if Z.next_note == nil and type(s.next_note) == "table" and type(s.next_note.id) == "string" then
		Z.next_note = s.next_note
	end
	if Z.unsure == nil and type(s.unsure) == "table" then
		Z.unsure = s.unsure
	end
end

-- Takes the journal up at the start (a bundle that begins with no saved
-- state: the app was killed with the chat shut, or never saved one), so
-- that what was on its way is still known and no count goes back.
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
end

-- The note to the agent not yet settled, as {kind, id, thread, waiting,
-- failed}, or nil.
function M.note(): any?
	local n = Z.note
	if not n then
		return nil
	end
	return { kind = n.kind, id = n.id, thread = n.thread, waiting = n.waiting == true, held = n.held == true, failed = n.failed == true }
end

-- The epoch a scheduled reopening was made under (voice.luau).
function M.epoch(): number
	return Z.epoch
end

return M
