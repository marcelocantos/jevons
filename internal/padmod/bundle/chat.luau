--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

local clock = require("clock")
local compose = require("compose")
local exchange = require("exchange")
local facts = require("facts")
local viewstate = require("viewstate")
local encode = require("onscreen").encode
local request = exchange.request

-- The owner's chat (🎯T50, 🎯T147): a button at the bottom right opens a
-- sheet with the transcript above and a text field below. The keyboard's
-- microphone is the dictation.
--
-- When the daemon names a chat thread (jevons notify chat-thread),
-- the sheet is a view of that T3 thread: it shows the thread's own
-- messages, whoever wrote them and wherever they were typed, as the rows of
-- the chat replica have them now, asked again whenever the replica changes
-- (transcript.luau), and what the owner sends becomes a turn in the thread.
-- Nothing is kept here or on the daemon; closing the sheet only stops the
-- asking. Without a named thread there is no chat: the sheet says so.

local S = require("state")
local json = require("json")
local transcript = require("transcript")
local acknowledge = require("acknowledge")
local pairing = require("pairing")
local markdown = require("markdown")
local replyimages = require("replyimages")
local linkmenu = require("linkmenu")
local links = require("links")
local topics = require("topics")
-- Who has the draft, and every send from its bubble to its confirmation,
-- is turn.luau's machine: this module gives it the owner's acts and the
-- daemon's answers as events, and draws what it says.
local turn = require("turn")
local crop = require("crop")
local shown = require("shown")
local overlay = require("overlay")
local decide = require("decide")
local park = require("park")
-- Message reactions (🎯T1458). A bundle without the module is the chat as
-- it was: no rail, and a long press only selects text.
local has_reactions, reactions = pcall(require, "reactions")
if not has_reactions then
	reactions = {
		reconcile = function(_c: any) end,
		frame = function(transcript: any, _L: any): any
			return transcript
		end,
		stamp = function(_nodes: any, _id: string) end,
		mark = function(_id: string): any?
			return nil
		end,
		action = function(_id: string, _value: any): boolean
			return false
		end,
		note_action = function(_id: string) end,
		dismiss = function(_reason: string) end,
		quote = function(): string?
			return nil
		end,
	}
end
local QUOTE_ACTION = "chat.react.quote"

-- Words as a Markdown quote: each line after "> " (a blank line a bare ">"),
-- with the blank lines at either end and the spaces ending each line left out.
local function quote_lines(words: string): string
	local lines: { string } = {}
	for line in string.gmatch(string.gsub(words, "\r\n?", "\n") .. "\n", "([^\n]*)\n") do
		line = string.gsub(line, "%s+$", "")
		table.insert(lines, if line == "" then ">" else "> " .. line)
	end
	while #lines > 0 and lines[1] == ">" do
		table.remove(lines, 1)
	end
	while #lines > 0 and lines[#lines] == ">" do
		table.remove(lines)
	end
	return table.concat(lines, "\n")
end
-- (Where the bundle draws icons: a reply kept from one view to the next is
-- passed over by icons.resolve.)
local has_icons, icons = pcall(require, "icons")
-- What a topic's notification is (🎯T171); a bundle without it opens none.
local has_notices, notices = pcall(require, "notices")
local has_topicpush, topicpush = pcall(require, "topicpush")
if not has_topicpush then
	topicpush = { read = function(_id: any, _ev: any): any? return nil end }
end
-- Talking and listening (🎯T148) is a module of its own, which a bundle
-- may not have yet: without it there is no microphone and nothing else
-- changes.
local has_voice, voice = pcall(require, "voice")
if not has_voice then
	voice = {
		after_read = function(_c: any) end,
		reset = function() end,
		button = function(_ready: boolean): any? return nil end,
		status = function(_c: any): any? return nil end,
		action = function(_id: string): boolean return false end,
		sending = function(): boolean return false end,
		listening = function(): boolean return false end,
		speaker = function(_ready: boolean): any? return nil end,
		abandon = function(_c: any) end,
	}
end

-- The usage meter in the bar (🎯T159) is a module of its own too: without
-- it the bar has no meter.
local has_usage, usage = pcall(require, "usage")
-- So is the Mac's status beside it (machine.luau).
local has_machine, machine = pcall(require, "machine")
local has_system, system = pcall(require, "system")
-- The menu a held picture opens (imagemenu.luau).
local has_imagemenu, imagemenu = pcall(require, "imagemenu")
if not has_machine then
	machine = {
		step = function() end,
		meter = function(): any? return nil end,
		overlay = function(): any? return nil end,
		action = function(_id: string): boolean return false end,
	}
end
if not has_usage then
	usage = {
		step = function() end,
		meter = function(): any? return nil end,
		overlay = function(_width: number): any? return nil end,
		action = function(_id: string): boolean return false end,
	}
end

local M = {}
-- One more choice for the attach row, lent by the app (jevons.luau): its
-- action id and its words, or nil when there is none on this device.
M.attach_choice = nil :: (() -> (string?, string?))?
M.quote_lines = quote_lines

-- How tall the text field grows before it scrolls, in lines.
local DRAFT_LINES = 5
-- The room a bubble leaves on the side it does not sit on, so the owner's
-- messages and the replies read as two sides: a share of the transcript's
-- width, and never less than BUBBLE_INSET points. A reply runs nearly
-- the whole width, so that it wraps into as few lines as it can; the
-- owner's own message keeps to the right.
local BUBBLE_INSET = 24
-- A reaction's mark: how far it hangs below a reply's bubble (half its
-- height, room kept under every reply that can take one), how far in from
-- the bubble's right edge, and the line round it.
local MARK_OVERHANG = 15
local MARK_INSET = 10
local MARK_BORDER = { color = "#D0D7E2", width = 1 }
-- A sideways drag on the transcript slides the bubbles left to show when
-- each was written. Every bubble has its time behind it, just inside its
-- own right edge, still while the bubble slides: the drag shows it from
-- behind the bubble's end. TIME_REVEAL is how far the bubbles can slide,
-- and the least a bubble is wide, so that a short one still hides the
-- time at rest. A drag shorter than it, or longer, slides that much.
local TIME_REVEAL = 64
local TIME_INSET = 8
local TIME_WIDTH = TIME_REVEAL - TIME_INSET
local TIME_SIZE = 12
local TRANSCRIPT = "chatTranscript"
-- The scroll-to-bottom button (the owner, 2026-12-23: "a scroll to bottom
-- button at the bottom of the transcript view if I'm not at the bottom
-- already"). The host says when the transcript leaves or reaches its end
-- (TRANSCRIPT_END: {at_end, following}, sent when it changes, and once when the
-- transcript is first shown), and scrolls to the end, eased, when
-- to_end_token changes (the topic strip's reveal_token, for the end).
-- Local view state, in memory only: reset when the chat opens or closes.
local TRANSCRIPT_END = TRANSCRIPT .. ".end"
local TO_END = "chat.toend"
-- Whether the transcript is scrolled away from its end, the key of the
-- newest message when it left (the replies after it are the count on the
-- button), and the number of times the button has been tapped. away is where
-- the view is; following is whether the next message will be scrolled to. They
-- differ at a message taller than the view: the host stops with its top at the
-- top of the view (end_row), which is still following (the owner,
-- 2026-12-23: "logically considered to be at the bottom") with the bottom out
-- of view, so the button is there and counts nothing.
local away = false
local following = true
local away_key: any = nil
-- The host eases to the end on ANY change of the token it last saw, and it keeps what it saw
-- through a new bundle. So the token changes only at the owner's tap: a new bundle takes the old
-- one's (save), and one taking over from a bundle that did not say sends none, which a host reads
-- as no ask. It was a count from 0 in each bundle, so every update after a tap jumped the reader
-- to the end (the owner, 2026-12-24: "the view scrolled to the bottom spontaneously").
local to_end_token: number? = 0
-- When this bundle first drew the transcript: a bundle that takes over from
-- another starts with none of the above, and a new token has the host say
-- again where the transcript stands (on_end_token).
local end_asked: number? = nil
-- Where the reader is in the transcript, kept so that an update or a restart
-- puts them back at the message they were reading (the owner, 2026-12-24;
-- the "scroll" fact, viewstate.luau). The host says where the reader stands
-- once their scrolling has settled (TRANSCRIPT_PLACE: {row = the first row
-- still in view, offset = points from the top of the view down to that row's
-- top}, or {at_end = true} where what comes next is followed, said at once),
-- and puts a row at an offset when asked (place = {row, offset, token}, once
-- for each token; it then says where the reader stands, wherever that is).
-- The host only scrolls and says: which message, and what to do when it is
-- gone, are decided here.
local TRANSCRIPT_PLACE = TRANSCRIPT .. ".place"
-- How long the owner is told that the message they were reading is gone.
local PLACE_NOTICE_SECONDS = 6
local MESSAGE_ROW = "chat.message."
local TOPIC_ROW = "chat.topicline."
-- What the host last said: {at_end = true} or {row, offset}. nil until it
-- has said anything to this bundle.
local place: any = nil
-- The ask that is out, {row, offset, token}, and whether a view has carried it.
local place_ask: any = nil
local place_sent = false
-- How the transcript stands in the tree (M.transcript_shape): "" in place,
-- else what is over or in place of it.
local shape = ""
local function transcript_context(c: any): string?
	if c == nil or type(c.thread_id) ~= "string" then
		return nil
	end
	return tostring(#c.thread_id) .. ":" .. c.thread_id .. tostring(c.binding or "")
end
-- This bundle took a drawn transcript over from the one before it (restore):
-- the host holds where the reader is, and says so again (on_end_token).
local took_over = false
-- How far the bubbles are slid to the left now, in points, and whether
-- the host is to ease the change (they spring back when the finger lifts).
-- Local view state, in memory only: it is never written anywhere, and a
-- chat that closes mid-drag opens at rest.
local pan_x = 0
local pan_ease = false
-- Setting the draft aside, or clearing it, by a fast swipe across the message
-- box (the owner, 2026-12-23: "it would have to be fast and cover a
-- substantial portion of the horizontal real estate, maybe half the width of
-- the folded screen"). The host reports a swipe only when one finger goes at
-- least SWIPE_MIN_DX points sideways, within SWIPE_MAX_MS of touching down,
-- with at most 1/SWIPE_LEVEL of that up or down (host: on_swipe, SwipeWatch).
-- 200 points is half the width of the Fold's folded screen (about 412), and
-- the share of the box's width below is what that is on a wider one, where a
-- thumb has the room. No caret placed, selection made or scroll of the box's
-- text goes that far in that time, and one that is level at that speed is
-- always on purpose. Right parks, left clears (after a question).
local SWIPE_MIN_DX = 200
local SWIPE_MIN_SHARE = 0.4
local SWIPE_MAX_MS = 300
local SWIPE_LEVEL = 3
local COMPOSER = "chatComposer"
local SWIPED = COMPOSER .. ".swipe"
local PARK_RESTORE = "park.restore."
local PARK_ASK = "park.ask."
local PARK_DROP_YES = "park.drop.yes."
local PARK_DROP_NO = "park.drop.no."
-- The parked draft slides out in this many steps, this many seconds apart,
-- before the box gives its words up: local view state, nothing is kept
-- of it (the words are parked, or not, at the end of the last step).
local SLIDE_STEPS = 4
local SLIDE_STEP_SECONDS = 0.04
local slide: { step: number, thread: string }? = nil
local REPLY_MARGIN_SHARE = 0.10
local OWNER_MARGIN_SHARE = 0.25
-- A screen whose shorter side is under this is a phone. A screen whose
-- longer side is under FOLDABLE_ASPECT times its shorter one is a
-- foldable's inner screen, which is nearly square where a tablet's is
-- not; a device that names itself a fold is one too. On those the chat
-- takes the whole screen. On a tablet the sheet asks for
-- SHEET_HEIGHT_SHARE of the screen's height and leaves
-- SHEET_SIDE_MARGIN_SHARE of the screen's shorter side free on its left
-- and on its right, which is about what the system leaves above and
-- below it.
local PHONE_WIDTH = 600
local FOLDABLE_ASPECT = 1.25
local SHEET_HEIGHT_SHARE = 0.92
local SHEET_SIDE_MARGIN_SHARE = 0.065
-- The transcript's text size in points, on a tablet and on a phone.
local TEXT_SIZE_WIDE = 18
local TEXT_SIZE_PHONE = 17
-- No control is smaller than this to touch, in points (an iPad's 44 and
-- an Android dp's 48 both met), and neighbours sit this far apart.
local TOUCH_MIN = 48
local TOUCH_GAP = 10
-- The number of parked drafts on the attach button (park.luau) is a circle
-- centred on the button's top-right corner arc, placed as topics.luau places
-- the state's circle on a chip's top-left (CHIP_CORNER, STATE_DOT,
-- CORNER_ARC) and its bulb on the top-right (MARK_SIZE), mirrored: the
-- centre is PLUS_ARC in from the top and the right, so the circle sticks out
-- past both edges by PARK_OVERHANG. The owner, 2026-12-23: "partly outside
-- the round corners of the box ... keep it at the top right".
-- The box is the Android host's own (PadViews.java: a control is at least 44
-- dp, BUTTON_CORNER 10); the iPad's button, 48 points, fits the room too.
local PLUS_BOX = 44
local PLUS_CORNER = 10
local PARK_BADGE = 18
local PLUS_ARC = PLUS_CORNER - PLUS_CORNER / math.sqrt(2)
local PARK_OVERHANG = PARK_BADGE / 2 - PLUS_ARC
-- The transcript's padding on a tablet's sheet and where the chat takes
-- the whole screen, and the padding inside a bubble (vertical,
-- horizontal), in points.
local TRANSCRIPT_PADDING = 16
local FULL_SCREEN_PADDING = 8
local BUBBLE_PADDING = { 10, 14 }
-- The action a tap on a reply's fold row fires; a heading or bullet
-- inside it fires FOLD_ACTION.<message key>.<block id> (markdown.luau).
local FOLD_ACTION = "chat.fold"
-- The action a tap on a message's "Send again" fires: RETRY_ACTION.<its name>.
local RETRY_ACTION = "chat.retry"
-- How soon the sheet is built again when replies are waiting to be parsed.
local REDRAW_DELAY = 0.05
-- How often the voice is given the time while it is at work (voice.luau,
-- in_motion), in seconds: its own beat. Nothing of the conversation is read
-- on it; the rows are asked when they change.
local VOICE_BEAT = 1
-- How long the chat replica may go without being live before the heading
-- says "Sync delayed", in seconds. (A late receipt alone is the message's
-- own wait, said on its bubble, never a link fault.)
local LINK_STALL_AFTER = 15
-- The owner's rule (2026-12-24): a settled message shows nothing, ever; a
-- message on its way shows a cue only once it has taken longer than normal
-- traffic does. The thresholds are measured, from the service's owner_words
-- over 2026-12-19 to 24 (592 messages): written on the Fold to received by
-- the Mac, median 1.45 s, p99 4.4 s (max 11.0 s); written to accepted by
-- T3, median 2.0 s, p90 4.2 s, p99 8.6 s (max 12.2 s); the iPad is faster
-- (p99 0.65 s and 1.9 s). Each cue comes above its stage's p99, in
-- milliseconds since the message was written; Check status comes when it
-- is well past the worst seen.
local CUE_HERE_AFTER_MS = 5 * 1000
local CUE_TAKEN_AFTER_MS = 9 * 1000
local CUE_CHECK_AFTER_MS = 30 * 1000
-- What each unsettled state says on the owner's bubble once it is due
-- (compose.delivery). The state is the rows'; only the words are here, so
-- the look can change without touching what is true. Nothing animates.
local DELIVERY_LINE: { [string]: string } = {
	here = "Saved here · not on the Mac yet",
	taken = "On the Mac · T3 hasn't taken it yet",
	unknown = "Delivery unconfirmed · Check status looks again. It never makes a second copy.",
}
-- How the Mac's own reason for a message still on its way begins.
local NOT_SENT_YET = "Not sent yet:"
-- A tap on Check status: CHECK_ACTION.<the message's name>. It writes a row
-- the Mac answers (compose.check): delivered, not sent with Send again, or
-- why it is still unknown. The bubble says which.
local CHECK_ACTION = "chat.check"
-- How long a check may go unanswered before the bubble says the Mac has not
-- answered, and how long "Delivered" stays after a check found it so, in ms.
local CHECK_SILENT_MS = 20 * 1000
local CHECK_DELIVERED_MS = 60 * 1000
-- A tap on the composer while it could not take input: {thread, editor}. It
-- is focus, owed once it can, to the conversation and the editor it was made
-- in (a tap made before the conversation was known is for the first one
-- found). Local state: it is in this bundle's memory and nowhere else.
local focus_pending: any = nil
-- The status slot between the transcript and the composer, in points: two
-- lines of caption text, always there (a failure may need the second).
local STATUS_HEIGHT = 36
-- How long, in seconds, the status line says "Waiting for a reply…" after
-- the owner's message got through while the thread does not say its agent
-- is working: the gap before the first read that does.
local REPLY_WAIT = 20
-- The status slot's height on the Mac: one line, always there.
local DESKTOP_STATUS_HEIGHT = 24
-- The room kept clear at a bubble's outer edge for the scroll bar, so that
-- the bar is never drawn over a bubble.
local SCROLLBAR_GUTTER = 8
-- An owner's message in a thread view is a button (🎯T162): held, it opens
-- in the composer to be edited; tapped, it sends an edit that did not get
-- through again, or shows what can be done with the message. Its action
-- is BUBBLE_ACTION.<message key>, and the hold's ends LONG_PRESS.
local BUBBLE_ACTION = "chat.bubble"
local LONG_PRESS = ".long_press"
-- The Edit button a tap on the owner's message opens under it.
local EDIT_TAP = ".edit"
-- The quiet line under an amended reply. A tap shows the word diff in
-- place; the next tap hides it. The open replies are kept by message id.
-- The owner's own messages have no mark and no diff, only their latest words
-- (the owner, 2026-12-24).
local EDIT_DIFF = "chat.edited"
local diff_shown: { [string]: boolean } = {}
local diff_thread: string? = nil
local diff_value: string? = nil
local EDIT_QUIET_SIZE = 13
-- The line under a message still on its way, and the colours of one being
-- edited and of one whose edit has not reached the thread.
local EDIT_MARK_SIZE = 14
-- The type size of the line that says a tapped answer did not get
-- through (failed_answer).
local NOTE_SIZE = 15
local EDITING_BORDER = { color = "#FFD60A", width = 2 }
local UNSENT_BACKGROUND = "#FF3B30"

-- Images attached to a message (🎯T153). The daemon keeps each one from
-- the moment it is picked until the message is sent (ATTACH_PATH), and a
-- message carries at most MAX_STAGED: T3's own limit. The picture is kept at
-- the size it has (attach_options says how far), so that what the owner
-- crops to (crop.luau) keeps its detail; the service sends the agent a copy
-- of that part at the size T3 takes. The host scales it down when the
-- encoded image is still over 10 MiB; if it cannot, the tile says the image
-- is too large. A staged image's tile is THUMB
-- points square. A picture staged only in an older bundle's memory is
-- dropped on restore, and the line says so.
local ATTACH_PATH = "/v1/thread/attachment"
local MAX_STAGED = 8
-- A host that can hold a picture to an area (image_area) keeps a long
-- screenshot's width: its long edge is no measure of it. On one that cannot,
-- a camera's photo and a screen's height fit these.
local ATTACH_AREA, ATTACH_LONGEST = 12600000, 16384
local ATTACH_PHOTO_PIXELS, ATTACH_SCREEN_PIXELS = 4096, 8192
local THUMB = 64
-- The image types a keyboard, a paste or a drop may put in the draft. A GIF
-- is in on purpose: declaring image/gif is what makes Gboard show its GIF
-- search, which the owner wants. (The host attaches a GIF as a still.)
local KEYBOARD_IMAGES = { "image/png", "image/jpeg", "image/webp", "image/gif", "image/heic", "image/heif" }
-- A sent image on its message, in points.
local SENT_THUMB = 120
-- The daemon's answer when an image named in a send is no longer there.
local STATUS_GONE = 410
-- A screenshot the system saved is offered first on the attach row
-- (🎯T184) when it was taken in the last RECENT_SHOT_SECONDS, or after the
-- attach row last opened and no more than RECENT_SHOT_MAX_SECONDS ago.
-- When the row last opened is local state, held in attach_opened_at
-- (seconds, the wall clock the host's taken_at is on) and lost when the app
-- restarts (docs/sqlpipe-model.md, "Two kinds of state"). Its tile is SHOT_THUMB points
-- tall; the host draws it from a picture SHOT_THUMB_PIXELS on its long edge.
local RECENT_SHOT_SECONDS = 5 * 60
local RECENT_SHOT_MAX_SECONDS = 60 * 60
local attach_opened_at: number? = nil
local SHOT_THUMB = 64
local SHOT_THUMB_PIXELS = 256

local function trim(s: string): string
	return (string.gsub(s, "^%s*(.-)%s*$", "%1"))
end

-- S.chat while the sheet is open:
--   id         the daemon's chat id, once opened
--   opening    the open request is in flight
--   messages   {key, from = "owner"|"maintainer", text, seq?, pending?, failed?,
--              fold? = {level?, open = {["n" .. block id] = true}}: what the owner
--              opened or shut in a reply (🎯T149); absent, the newest reply shows
--              its headings and the older ones their first paragraph}
--   draft      what is typed; whose it is and how it is kept is turn.luau's
--              (draft_of, draft_rev, kept, unsure, unkept)
--   attachments  the images staged with it, by the daemon's handles, in the
--              order they go: turn.luau's, like the draft
--   staged     the images picked that are not on the daemon yet, in order:
--              {key, id, state = "uploading"|"failed", why?}, as their rows
--              say (compose.luau, attaching; take_up). Once there, an image
--              is one of c.attachments and nothing else
--   tile_keys  the key each image on the daemon is shown by, by its handle
--   attach_open  the row of places to attach from is showing
--   recent     what the attach row offers of the system's newest screenshot
--              (🎯T184): {id, thumb, width, height} to add it, or {access =
--              "denied"|"partial"|"blocked"} to say how to let Jevons see
--              it; nil offers nothing
--   recent_taken  the screenshot ids already added, so one is offered once
--   opened_before when the attach row opened before its latest opening
--   unpaired   this device has no valid token
--   warning    the daemon's warning on open (no notifier)
--   error      the last failure, in words
--   next_key   names local messages, so a reply finds its message after a hot swap
--   next_key   names the bubbles, so an action finds its message after a hot swap
-- and, as a view of a T3 thread (mirror):
--   mirror     true
--   title      the thread's title
--   q          what the thread's rows said when last asked (transcript.read)
--   next       the highest thread position the rows hold
--   running    the thread's agent is in a turn
--   read_error why the rows could not be read, in words
--   replica    the replica's state and change number when the rows were last
--              asked: the sheet asks again when it has moved (step)
--   timer      the clock's timer, when something waits on the time alone
--   thread_id  the thread shown, once the rows have said; nothing is sent before
--   messages   the transcript, worked out again at every change (assemble):
--              each carries id (T3's item id), position, message_id, live,
--              edited and original (a reply amended after it was sent: text
--              is what it now reads, original what it read first; never on
--              the owner's), truncated; one of the
--              owner's not in the thread yet carries name (its row's id)
--   objects    each message's bubble, by the message's identity: its key and
--              what the owner opened in it. Local, about the view only
--   locals     the bubbles of requests the machine has on their way
--   can_edit   the daemon takes edits of sent messages
--   editing    the message open in the composer to be edited (turn.luau)
--   topics     the pinned topics and the one chosen (topics.luau)

function M.is_open(): boolean
	return S.chat ~= nil
end

-- The owner opened a topic's notification, or pressed one of its answers
-- (🎯T171): the chat opens on that topic, and an answer is sent as its
-- button in the topic's panel sends it. True when the notification was a
-- topic's.
function M.on_notification(id: any, ev: any?): boolean
	local what = if type(id) == "string" and string.sub(id, 1, 7) == "notice:" then { topic = id } else topicpush.read(id, ev)
	if not what then
		return false
	end
	if host.cancel_notification then
		host.cancel_notification(id)
	end
	if not S.chat then
		M.open()
	end
	topics.notified(what)
	return true
end

local function find(key: number): any?
	local c = S.chat
	if not c then
		return nil
	end
	for _, m in c.messages do
		if m.key == key then
			return m
		end
	end
	return nil
end

local hidden = shown.hidden

-- The message an edit names: by T3's message id, or its item id.
local function by_ref(c: any, ref: any): any?
	if type(ref) ~= "string" or ref == "" then
		return nil
	end
	for _, have in c.messages do
		if have.message_id == ref or have.id == ref or have.edit_ref == ref then
			return have
		end
	end
	return nil
end

-- A failure as the sheet shows it. A proxy in front of a daemon that is
-- down answers with a page of HTML, which is no use to read.
local MAX_ERROR_CHARS = 300
local function failure(status: number, res: any): string
	local text = tostring(res)
	if status == 0 or string.find(text, "^%s*<") then
		return S.offline or "Can't reach the daemon."
	end
	return if #text > MAX_ERROR_CHARS then string.sub(text, 1, MAX_ERROR_CHARS) .. "…" else text
end

-- What the host can do (state.luau), false where a bundle's state module
-- cannot say.
local function can(name: string): boolean
	return S.can ~= nil and S.can(name) == true
end

-- Where something the owner began belongs: the conversation that was shown
-- when it began and, with rev, the revision of its draft. Whatever takes time
-- to land (a picker, a paste, a picture being looked at, a question left on
-- the screen) keeps this from its start and asks `still` where it lands: what
-- was begun for a conversation or a draft that is no longer the one shown
-- does nothing to the one that is. (Plain values, so a question is kept with
-- the chat across a new bundle.)
local function origin(c: any, with_rev: boolean?): any
	return { thread = c.thread_id, rev = if with_rev then c.draft_rev else nil }
end

local function still(c: any, from: any): boolean
	return S.chat == c and type(from) == "table" and type(from.thread) == "string" and from.thread == c.thread_id
		and (from.rev == nil or (c.draft_of == c.thread_id and c.draft_rev == from.rev))
end

-- How large a picture the host is to hand over, with more said in extra.
local function attach_options(longest: number, extra: any?): any
	local o: any = if extra then extra else {}
	if can("image_area") then
		o.max_pixels, o.max_area = ATTACH_LONGEST, ATTACH_AREA
	else
		o.max_pixels = longest
	end
	return o
end

-- What the service says of a picture it keeps: its size, 0 where not known,
-- and whether it can be seen through.
local function picture_facts(hash: string): (number, number, boolean)
	if host.chat_query == nil then
		return 0, 0, false
	end
	local ok, rows = pcall(host.chat_query, "SELECT * FROM picture WHERE hash = ?", { hash })
	local row = if ok and type(rows) == "table" then rows[1] else nil
	if type(row) ~= "table" then
		return 0, 0, false
	end
	return tonumber(row.width) or 0, tonumber(row.height) or 0, row.mime ~= "image/jpeg"
end

-- The images not on the daemon yet (c.staged).
local function pending(c: any): { any }
	if type(c.staged) ~= "table" then
		c.staged = {}
	end
	return c.staged
end

-- Everything on the composer, as it shows: the images that are part of the
-- message (c.attachments, which turn.luau holds and changes: a send spends
-- them, a failed one gives them back), in the order they go, then those
-- still on their way or that did not get there. Each {key, state,
-- handle?, ref?, why?}: ref is the handle with its crop (crop.luau).
local function staged(c: any, shared: { string }?): { any }
	if type(c.tile_keys) ~= "table" then
		c.tile_keys = {}
	end
	local list: { any } = {}
	local seen: { [string]: boolean } = {}
	local function add(ref: string)
		local h = crop.hash(ref)
		if seen[h] then
			return
		end
		seen[h] = true
		if not c.tile_keys[h] then
			c.next_stage = (c.next_stage or 0) + 1
			c.tile_keys[h] = c.next_stage
		end
		table.insert(list, { key = c.tile_keys[h], state = "ready", handle = h, ref = ref })
	end
	for _, h in (if type(c.attachments) == "table" then c.attachments else {}) do
		add(h)
	end
	shared = shared or turn.shared_handles(c)
	if shared then
		c.shared_pictures, c.shared_pictures_of = shared, c.thread_id
	elseif c.shared_pictures_of == c.thread_id then
		shared = c.shared_pictures
	end
	for _, h in shared or {} do
		add(h)
	end
	for _, it in pending(c) do
		table.insert(list, it)
	end
	return list
end

-- The daemon forgets an image that will not be sent.
local function discard(handle: string, done: (boolean, string) -> ())
	local request = host.request_id()
	exchange.keep(request, "POST", ATTACH_PATH .. "/discard", { handle = handle }, function(kept)
		done(kept, request)
	end)
end

-- What is shown of the images goes with what was shown (the conversation
-- changed, the chat closed). The images are rows of their conversation.
local function drop_pending(c: any)
	c.staged, c.tile_keys, c.attach_open, c.recent = {}, nil, nil, nil
end

-- Whether the question about clearing the draft is up, for the very draft it
-- was asked about. One asked of another conversation or an earlier revision
-- (or left by a bundle that did not say which) is no longer a question.
local function clear_asked(c: any): boolean
	if c.clear_asked == nil then
		return false
	end
	if still(c, c.clear_asked) then
		return true
	end
	c.clear_asked = nil
	return false
end

-- Whether the kept draft names a picture.
local function draft_holds(c: any, handle: string): boolean
	local kept = c.kept
	return type(kept) == "table"
		and (crop.find(kept.attachments, handle) or crop.find(kept.editing and kept.editing.attachments, handle)) ~= nil
end

-- Reads what has become of the pictures on their way (compose.luau): one the
-- service has now joins the message of its own conversation, once that is the
-- one shown, by the same tile. Rows that cannot be read are not "no pictures":
-- what was shown stands, and nothing is sent until they are read
-- (turn.env.refuse).
local taking_up, take_up_again = false, false
local letting_go: { [string]: boolean } = {}
local take_up: (any) -> ()
local function read_attaching(c: any)
	local rows = compose.attaching(failure)
	if not rows then
		c.attach_unsure = true
		return
	end
	c.attach_unsure = nil
	local list: { any } = {}
	local told: { [string]: boolean } = {}
	for _, it in pending(c) do
		if it.id and it.state == "failed" then
			told[it.id] = true
		end
	end
	local function again()
		if take_up_again then
			return
		end
		take_up_again = true
		host.after(1, function()
			take_up_again = false
			if S.chat == c then
				take_up(c)
				host.invalidate()
			end
		end)
	end
	local spent = false
	for _, r in rows do
		if r.joined then
			-- Its draft has it: only its row is left to go, asked at every read.
			spent = true
			compose.attached(r.id)
			if r.thread_id == c.thread_id and type(c.tile_keys) == "table" then
				c.tile_keys[r.id] = nil
			end
		elseif r.removed then
			if r.thread_id == c.thread_id and c.draft_of == c.thread_id and not c.unsure
				and not turn.putting_back(c, r.handle, r.at) then
				local _, present = turn.shared_handles(c)
				if draft_holds(c, r.handle) or (present and present[r.handle] and not (c.dropped and c.dropped[r.handle])) then
					turn.dispatch({ type = "unstage", handle = r.handle })
				end
				if present and not present[r.handle] and not draft_holds(c, r.handle) then
					compose.attached(r.id)
				end
			end
		elseif r.gone or r.lost then
			-- The service lets go of it before its row does, so a cut between
			-- the two leaves a row that asks again, never a picture kept for
			-- nobody.
			local let_go = r.handle == "" or (r.thread_id == c.draft_of and draft_holds(c, r.handle))
			if let_go and (r.lost or r.handle ~= "" or r.problem ~= "") then
				compose.attached(r.id)
			elseif not let_go and not letting_go[r.id] then
				letting_go[r.id] = true
				discard(r.handle, function(kept, _request)
					letting_go[r.id] = nil
					if kept then compose.attached(r.id) end
				end)
			end
			if r.lost and not r.gone then
				c.notice = "An image that was still being attached was dropped. Attach it again."
			end
		elseif r.thread_id == c.thread_id then
			if type(c.tile_keys) ~= "table" then
				c.tile_keys = {}
			end
			local key = c.tile_keys[r.id]
			if not key then
				c.next_stage = (c.next_stage or 0) + 1
				key = c.next_stage
				c.tile_keys[r.id] = key
			end
			local joined = false
			if r.handle ~= "" and c.draft_of == c.thread_id and not c.unsure then
				c.tile_keys[r.handle] = key
				-- (One write: the draft holds the picture and names its row.)
				turn.dispatch({ type = "stage", handle = r.handle, joins = r.id })
				joined = c.joins == nil and not c.unkept
			end
			if joined then
				spent = true
				compose.attached(r.id)
				c.tile_keys[r.id] = nil
			else
				if r.problem ~= "" and not told[r.id] then
					c.error = "An image was not attached: " .. r.problem .. (if compose.held(r.id) then " Tap it to try again, or remove it." else " Remove it and attach it again.")
				end
				table.insert(list, { key = key, id = r.id, state = if r.problem ~= "" then "failed" else "uploading",
					why = if r.problem ~= "" then r.problem else nil })
				if r.handle ~= "" then
					-- (The draft could not take it this moment.)
					again()
				end
			end
		end
	end
	if spent then
		compose.tidy_joined()
	end
	c.staged = list
end

take_up = function(c: any)
	-- (A picture that joins the draft has the rows read again under this.)
	if taking_up or type(c.thread_id) ~= "string" then
		return
	end
	taking_up = true
	local ok, why = pcall(read_attaching, c)
	taking_up = false
	if not ok then
		c.attach_unsure = true
		error(why, 0)
	end
end

-- Why a picture was not accepted, in the owner's words.
local function not_kept(why: string?): string
	return if why == "room" then "Not attached: other images are still on their way to the Mac, and there is no room for this one beside them. Attach it again when they are in."
		else "Not attached: this device could not keep the image. Check its storage, then attach it again."
end

-- Stages an image the host handed over (a media table). It is accepted only
-- once it is kept (compose.attach): one that cannot be is refused here, and
-- said, before anything shows it as part of the message.
local function stage(c: any, media: any, from: any, done: (string?) -> ())
	if type(media) ~= "table" or type(media.data) ~= "string" or media.data == "" then
		done("Not attached: the image could not be read.")
		return
	end
	if #staged(c) + compose.writing(from.thread, true) >= MAX_STAGED then
		done("A message carries at most " .. tostring(MAX_STAGED) .. " images.")
		return
	end
	-- The owner's hand on the message: from now nothing sends it but them.
	turn.dispatch({ type = "stage" })
	compose.attach(from.thread, media.data, function(id, why)
		if id and still(c, from) then take_up(c) end
		done(if id then nil else not_kept(why))
	end)
end

local function find_staged(c: any, key: number): any?
	for _, item in staged(c) do
		if item.key == key then
			return item
		end
	end
	return nil
end

local removing: { [string]: any } = {}
local function unstage(c: any, key: number)
	local item = find_staged(c, key)
	if not item then
		return
	end
	if item.id then
		if not compose.unattach(item.id) then
			c.error = "Not removed: this device could not write it. Check its storage, then remove the image again."
			return
		end
		take_up(c)
		c.error = nil
		return
	end
	local from = origin(c)
	local handle = item.handle
	if not handle or removing[handle] then return end
	removing[handle] = from
	discard(handle, function(kept, request)
		removing[handle] = nil
		if not kept or not compose.removed(from.thread, request, handle) then
			local message = "Not removed: this device could not write it. Check its storage, then remove the image again."
			if still(c, from) then c.error = message else S.show_toast(message) end
		elseif still(c, from) then
			c.error = nil
			-- The kept removal will reconcile both the local draft and the
			-- replica's stage, even when the owner leaves between these steps.
			take_up(c)
		end
	end)
end

-- Cropping (crop.luau). A crop being made is part of the draft from the
-- moment it opens, so it is there after an update; Done makes it the
-- picture's, Cancel leaves what was. Borrowed means the picture was on
-- the other Pad and entered this draft only to open this crop.

local function open_crop(c: any): crop.Ref?
	for _, ref in (if type(c.attachments) == "table" then c.attachments else {}) do
		local r = crop.parse(ref)
		if r.open then
			return r
		end
	end
	return nil
end

local function keep_crop(r: crop.Ref)
	turn.dispatch({ type = "crop", handle = r.hash, ref = crop.format(r) })
end

local function edit_picture(c: any, item: any)
	if item.state ~= "ready" or c.editing or open_crop(c) then
		return
	end
	local w, h, through = picture_facts(item.handle)
	if not crop.open(item.ref, w, h, false, through, origin(c)) then
		S.show_toast("This image can’t be cropped here")
		return
	end
	local r = crop.parse(item.ref)
	viewstate.replaced("crop_edit")
	r.borrowed = crop.find(c.attachments, item.ref) == nil
	r.open = crop.standing()
	keep_crop(r)
end

-- The conversation a picture being looked at was opened in (origin). What
-- is done from the picture (Attach again, a hold) lands there or nowhere.
local look_from: any = nil

-- A picture in a sent message, seen whole with what was sent of it marked.
local function look_at_picture(key: number, n: number)
	local m = find(key)
	local ref = if m and type(m.pictures) == "table" then m.pictures[n] else nil
	if ref then
		local w, h, through = picture_facts(crop.hash(ref))
		if crop.open(ref, w, h, true, through) then
			look_from = if S.chat then origin(S.chat) else nil
		else
			S.show_toast("This image can’t be opened here")
		end
	end
end

local MOVED = "Not attached: the conversation changed. Open the image in this conversation to attach it here."

-- The same picture on the message being written, open to be cropped afresh.
local function attach_again(c: any)
	local now = crop.showing()
	local r = { hash = now.hash, crop = crop.result(), open = crop.standing() }
	crop.close()
	if not still(c, look_from) then
		c.error = MOVED
	elseif c.editing then
		c.error = "Not attached: an earlier message is being edited. Save or cancel the edit, then attach."
	elseif #staged(c) >= MAX_STAGED and not crop.find(c.attachments, r.hash) then
		c.error = "A message carries at most " .. tostring(MAX_STAGED) .. " images."
	else
		c.error = nil
		viewstate.replaced("crop_edit")
		-- (One event: the message never holds the whole picture between.)
		turn.dispatch({ type = "stage", handle = r.hash, ref = crop.format(r) })
	end
end

local function crop_action(id: string, value: any): boolean
	local c = S.chat
	if string.sub(id, 1, 5) ~= "crop." then
		return false
	end
	local now = crop.showing()
	if not c or not now then
		return true
	end
	local r = open_crop(c)
	if not now.look then
		if not r or not still(c, now.owner) or r.hash ~= now.hash or not now.control_id then return true end
		local suffix = "." .. now.control_id
		if string.sub(id, -#suffix) ~= suffix then return true end
		id = string.sub(id, 1, -#suffix - 1)
	end
	if id == crop.CANVAS then
		local changed = crop.pointer(value)
		if r and not now.look then
			local place = crop.place()
			if changed or (type(value) == "table" and value.phase == "ended" and place ~= (r.place or "")) then
				r.open, r.place = crop.standing(), place
				keep_crop(r)
			end
		end
	elseif now.look then
		if id == "crop.again" then
			attach_again(c)
		elseif id == "crop.dismiss" then
			crop.close()
		end
	elseif id == "crop.reset" then
		crop.reset()
		if r then
			r.open, r.place = crop.standing(), crop.place()
			keep_crop(r)
		end
	elseif id == "crop.done" or id == "crop.cancel" or id == "crop.dismiss" then
		if r then
			if id == "crop.done" then
				r.crop = crop.result()
				-- The other pads show it cropped too.
				request("POST", ATTACH_PATH .. "/crop", { handle = r.hash, crop = if r.crop then crop.text(r.crop) else "" }, nil)
			end
			r.open = nil
			if id ~= "crop.done" and r.borrowed then
				turn.dispatch({ type = "crop", handle = r.hash })
			else
				keep_crop(r)
			end
		end
		crop.close()
	end
	return true
end

-- The crop screen while one is open in the draft (after an update or a
-- restart too), or a sent picture being looked at.
function M.crop_sheet(): any?
	local c = S.chat
	local now = crop.showing()
	if not c or not c.mirror then
		crop.close()
		return nil
	end
	local r = open_crop(c)
	if r and (not now or now.look or not still(c, now.owner) or now.hash ~= r.hash) then
		local w, h, through = picture_facts(r.hash)
		if not crop.open(crop.format(r), w, h, false, through, origin(c)) then
			return nil -- its facts have not come from the service yet
		end
	elseif not r and now and not now.look then
		crop.close() -- sent, or removed on the way
	end
	if not crop.showing() then
		return nil
	end
	local sc = if host.screen then host.screen() else nil
	local safe: any = if sc and type(sc.safe) == "table" then sc.safe else {}
	local function edge(name: string): number
		return tonumber(safe[name]) or 0
	end
	local w = (sc and tonumber(sc.width) or 400) - edge("leading") - edge("trailing")
	local h = (sc and tonumber(sc.height) or 700) - edge("top") - edge("bottom")
	return crop.sheet(w, h, S.left_handed == true)
end

viewstate.fact("crop_edit", function(): string?
	local c = S.chat
	if not c or not c.thread_id or c.draft_of ~= c.thread_id or c.unsure then return nil end
	local r, now = open_crop(c), crop.showing()
	if not r then return "" end
	if not now or now.look or not still(c, now.owner) or now.hash ~= r.hash then return nil end
	return string.format("%s:%s\n%s\n%s", r.hash, if r.borrowed then "1" else "0", r.place or "", c.thread_id)
end, function(value: string): boolean
	local c = S.chat
	if not c or not c.thread_id or c.draft_of ~= c.thread_id or c.unsure then return false end
	local hash, was_borrowed, place, thread = string.match(value, "^([^:]+):([01])\n([^\n]*)\n(.+)$")
	local r = open_crop(c)
	if thread ~= c.thread_id or not r or hash ~= r.hash then return true end
	-- Older drafts kept these two fields in the current view only.
	if was_borrowed == "1" and not r.borrowed or place ~= "" and not r.place then
		r.borrowed, r.place = was_borrowed == "1" or r.borrowed, r.place or place
		keep_crop(r)
		if c.unkept then return false end
	end
	local w, h, through = picture_facts(r.hash)
	if not crop.open(crop.format(r), w, h, false, through, origin(c)) then return false end
	return true
end)

-- What a host call for images answered: its images are staged, a refusal
-- is said, and backing out says nothing.
-- from: where it was asked for (origin), kept from the moment the owner
-- began. Every way in gives one, and one that does not hold attaches nothing.
local function take_images(c: any, res: any, what: string, from: any)
	if S.chat ~= c or type(res) ~= "table" or res.cancelled then
		return
	end
	if not still(c, from) then
		c.error = "Not attached: the conversation changed before the image was here. Attach it again."
		return
	end
	if c.editing then
		-- An edit changes an earlier message's words only.
		c.error = "Not attached: an earlier message is being edited. Save or cancel the edit, then attach."
		return
	end
	local function media_failure(why: string): string
		-- (A copied image the system no longer lets this app read, say one
		-- copied before the app was installed again, is refused the same way:
		-- there is no permission to give, only the copy to make again.)
		return if why == "denied" and what == "the clipboard" then "Not attached: the copied image could not be read. Copy it again, then paste."
			elseif why == "denied" then "Not attached: this app is not allowed to use " .. what .. "."
			elseif why == "unavailable" then "Not attached: this device has no " .. what .. "."
			elseif why == "too_large" then "Not attached: the image is too large."
			else "Not attached: " .. why
	end
	local left = if type(res.omitted) == "number" then math.max(0, math.floor(res.omitted)) else 0
	local reasons: { string } = {}
	if res.failure then table.insert(reasons, media_failure(tostring(res.failure))) end
	if res.error then
		c.error = media_failure(tostring(res.error))
		if left > 1 then c.error = tostring(left) .. " images were left out. " .. c.error end
		return
	end
	local media = {}
	if type(res.image) == "table" then
		table.insert(media, res.image)
	end
	if type(res.images) == "table" then
		for _, image in res.images do table.insert(media, image) end
	end
	if #media == 0 and left == 0 then return end
	local accepted = 0
	local pending_images = #media
	local function report()
		local problems = table.concat(reasons, " ")
		local message = if left == 0 then nil elseif left == 1 and accepted == 0 then problems
			else tostring(left) .. (if left == 1 then " image was left out. " else " images were left out. ") .. problems
		if still(c, from) then
			c.error = message
		elseif message then
			S.show_toast(message)
		end
	end
	if pending_images == 0 then report() end
	for _, image in media do
		stage(c, image, from, function(why)
			if why then
				left += 1
				if not table.find(reasons, why) then table.insert(reasons, why) end
			else
				accepted += 1
			end
			pending_images -= 1
			if pending_images == 0 then report() end
		end)
	end
end

-- The image menu's way to the pictures the chat holds (imagemenu.luau): what
-- is saved or copied is the picture at its full size, not its tile.
if has_imagemenu then
	-- A picture the service keeps, by its use in a message (crop.luau): the
	-- part that was sent, or all of it.
	local function kept(c: any, ref: any, whole: boolean?, of: any?): any
		local from = of or origin(c)
		local r = crop.parse(ref)
		local path = ATTACH_PATH .. "?" .. (if r.crop and not whole then "crop=" .. crop.text(r.crop) .. "&" else "") .. "handle=" .. r.hash
		return {
			attached = crop.find(c.attachments, r.hash) ~= nil,
			load = function(done: (any?, string?) -> ())
				if not can("fetch_image") then
					return done(nil, "update")
				end
				host.fetch_image(path, function(res: any)
					if type(res) == "table" and type(res.image) == "table" then
						done(res.image)
					else
						done(nil, if type(res) == "table" and res.error then tostring(res.error) else "the image could not be fetched")
					end
				end)
			end,
			-- (The service has it: the message names it again, no bytes sent.)
			attach = function()
				if S.chat ~= c then
					return
				elseif not still(c, from) then
					c.error = MOVED
				elseif c.editing then
					c.error = "Not attached: an earlier message is being edited. Save or cancel the edit, then attach."
				elseif #staged(c) >= MAX_STAGED then
					c.error = "A message carries at most " .. tostring(MAX_STAGED) .. " images."
				else
					c.error = nil
					turn.dispatch({ type = "stage", handle = r.hash, ref = crop.format({ hash = r.hash, crop = r.crop }) })
				end
			end,
		}
	end
	local function held(data: string): any
		return { load = function(done: (any?, string?) -> ())
			done(imagemenu.media(data))
		end }
	end
	local function source(id: string): any?
		local c = S.chat
		if not c then
			return nil
		end
		-- A picture in a reply, a topic's card or a message sent from T3.
		local t = replyimages.tapped(id)
		if t then
			local pic = replyimages.whole(t.src, t.alt)
			return if pic then held(pic.data) else nil
		end
		-- One the owner sent from a pad.
		local key, n = string.match(id, "^chat%.picture%.(%-?%d+)%.(%d+)$")
		if key then
			local m = find(tonumber(key) :: number)
			local ref = if m and type(m.pictures) == "table" then m.pictures[tonumber(n) :: number] else nil
			return if ref then kept(c, ref) else nil
		end
		-- One on the message being written.
		local tile = string.match(id, "^chat%.staged%.(%d+)$")
		local item = if tile then find_staged(c, tonumber(tile) :: number) else nil
		if item and item.ref then
			local s = kept(c, item.ref)
			s.attached = true
			return s
		end
		return nil
	end
	-- The picture being looked at closely: all of it, as it is there.
	crop.held = function()
		local c, now = S.chat, crop.showing()
		if not c or not now or not now.look then
			return
		end
		-- (For the conversation the picture was opened in, whatever is shown now.)
		local from = look_from or {}
		imagemenu.open(if now.data then held(now.data) else kept(c, now.hash, true, from), from.thread or "")
	end
	imagemenu.lend({
		source = source,
		figure = function(id: string): (string?, { any }?)
			if string.sub(id, 1, 8) == "machine." and has_machine then
				return machine.figure(id)
			elseif has_usage then
				return usage.figure(id)
			end
			return nil, nil
		end,
		ready = function(): boolean
			local c = S.chat
			return c ~= nil and c.mirror == true and not c.specialist
		end,
		where = function(): string?
			return if S.chat then S.chat.thread_id else nil
		end,
		attach = function(media: any, to: string?)
			local c = S.chat
			if c then
				take_images(c, { image = media }, "that image", { thread = to })
			end
		end,
		-- What lies over the composer goes, so the picture is seen on it.
		show = function()
			local now = crop.showing()
			if now and now.look then
				crop.close()
			end
			if has_usage then pcall(usage.action, "usage.close") end
			if has_machine then pcall(machine.action, "machine.close") end
		end,
	})
end

-- Pictures another app shared to this one, or opened with it, until the chat
-- can take them. (A share can be what starts the app.)
local shared_in: { any } = {}
local function take_shared()
	local c = S.chat
	if #shared_in == 0 or not c or not c.mirror then
		return
	end
	local items = shared_in
	shared_in = {}
	local from = origin(c)
	for _, selection in items do
		local reads = #selection.images
		local images = {}
		local omitted, failure = selection.unread, if selection.unread > 0 then "the shared file could not be read. Share it again." else nil
		local function finish()
			local ready = {}
			for i = 1, #selection.images do
				if images[i] then table.insert(ready, images[i]) end
			end
			take_images(c, { images = ready, omitted = omitted, failure = failure }, "that image", from)
		end
		if reads == 0 then finish() end
		for i, item in selection.images do
			if can("image_area") then
				host.read_image(item.file, attach_options(ATTACH_PHOTO_PIXELS, { clean = true }), function(res)
					host.file_release(item.file)
					if type(res) == "table" and type(res.image) == "table" then
						images[i] = res.image
					else
						omitted += 1
						failure = failure or (if type(res) == "table" and res.error then tostring(res.error) else "the shared file could not be read. Share it again.")
					end
					reads -= 1
					if reads == 0 then finish() end
				end)
			else
				if host.file_release then host.file_release(item.file) end
				c.error = "Not attached: update the app to share images to it."
			end
		end
	end
end

function M.on_intent(ev: any)
	if type(ev) ~= "table" or (ev.kind ~= "share" and ev.kind ~= "view") then
		return
	end
	local pictures, others, unread = {}, 0, 0
	for _, item in (if type(ev.items) == "table" then ev.items else {}) do
		if type(item) == "table" and type(item.file) == "string" and string.sub(tostring(item.mime), 1, 6) == "image/" then
			table.insert(pictures, item)
		elseif type(item) == "table" and item.error then
			unread += 1
		else
			others += 1
		end
	end
	if #pictures > 0 or unread > 0 then
		table.insert(shared_in, { images = pictures, unread = unread })
	end
	if others > 0 then
		S.show_toast(if #pictures > 0 then "Only images can be attached from this selection" else "Only images can be attached")
	end
	take_shared()
end

-- Whether the clipboard holds an image right now, where the host can say
-- without reading it (which would show the owner a paste notice).
local function clipboard_has_image(): boolean
	if not can("clipboard_peek") or host.clipboard_peek == nil then
		return false
	end
	local ok, has = pcall(host.clipboard_peek)
	return ok and type(has) == "table" and has.image == true
end

-- Whether a staged image is still on its way to the daemon.
local function uploading(c: any): boolean
	for _, item in staged(c) do
		if item.state == "uploading" then
			return true
		end
	end
	return false
end

-- Why the message on the composer cannot go yet, or nil: every image on it
-- goes with the words or none does (turn.luau asks before a send).
turn.env.refuse = function(c: any, shared: { string }): string?
	-- A send goes by the rows as they are now, never by what was last shown:
	-- rows that cannot be read, or that hold a picture this view has not
	-- taken up, stop it. (Read only: this is asked inside the machine.)
	local on_way: { string }?, removed: { string }? = {}, {}
	if type(c.thread_id) == "string" then on_way, removed = compose.on_way(c.thread_id) end
	if not on_way or c.attach_unsure then
		return "Not sent: this device could not read the images on this message. Send again in a moment."
	end
	if compose.writing(c.thread_id) > 0 then
		return "Not sent: an image is still being attached. Send again in a moment."
	end
	for _, from in removing do
		if still(c, from) then return "Not sent: an image is still being removed. Send again in a moment." end
	end
	for _, handle in removed or {} do
		if crop.find(c.attachments, handle) or crop.find(shared, handle) then
			return "Not sent: an image is still being removed. Send again in a moment."
		end
	end
	local shown: { [string]: boolean } = {}
	for _, it in pending(c) do
		if it.id then
			shown[it.id] = true
		end
	end
	for _, id in on_way do
		if not shown[id] then
			return "Not sent: an image is still being attached. Send again in a moment."
		end
	end
	local list = staged(c, shared)
	for _, item in list do
		if item.state == "uploading" then
			return "Not sent: an image is still being attached. Send again in a moment."
		elseif item.state ~= "ready" then
			return "Not sent: an image was not attached. Tap it to try again, or remove it."
		end
	end
	if #list > MAX_STAGED then
		return "Not sent: a message carries at most " .. tostring(MAX_STAGED) .. " images. Remove " .. tostring(#list - MAX_STAGED) .. "."
	end
	return nil
end

-- The sheet is about to show another conversation: another thread, or
-- the maintainer's chat. What was being written stays with the old one, as
-- its draft (turn.luau, put_away), and is there when it is shown again. The
-- old one's transcript and chosen topic go, and the sheet says so until the
-- owner next sends.
local function leave_conversation(c: any, now_shows: string, chosen: boolean?)
	place, place_ask, place_sent = nil, nil, false
	local left_images = #pending(c) > 0
	drop_pending(c)
	-- A question that was up was about the conversation that is leaving: it
	-- is not left to be answered about the one that comes. (A picture being
	-- looked at, and a menu held open on one, stay: what they do is held to
	-- the conversation they were opened in, look_from and imagemenu.luau.)
	c.clear_asked, c.park_asked = nil, nil
	c.dropped = nil
	local canvas = crop.showing()
	if canvas and not canvas.look then crop.close() end
	-- A dictation under way belongs to the conversation that was shown: it
	-- ends, and nothing it delivers afterwards is taken (voice.abandon).
	-- (The box is put away first, and the new conversation's draft shown.)
	if voice.abandon ~= nil then
		voice.abandon(c)
	end
	-- The pending focus named the conversation that is leaving.
	focus_pending = nil
	local away = c.put_away
	c.put_away = nil
	-- (Edits of the old conversation's messages that had not reached it.)
	local edits = c.edits_dropped or 0
	c.edits_dropped = nil
	c.messages, c.next, c.running = {}, nil, false
	c.q, c.objects, c.locals, c.edited, c.thread_facts = nil, nil, {}, nil, nil
	if not chosen then c.topics = nil end
	c.error, c.read_error = nil, nil
	local head = (if chosen then "" else "The conversation changed: this chat now shows " .. now_shows .. ".")
		.. (if not away then "" elseif away.kept then " What you were writing was not sent. It is kept with the other conversation."
			else " What you were writing was not sent, and this device could not keep it")
	local tail = (if left_images and not chosen then " An image that was still being attached is kept with the other conversation." else "")
		.. (if edits > 0 then " An edit that had not been sent was dropped." else "")
	-- Words that could not be kept are quoted to the owner, on this device
	-- alone: whatever leaves it says the same without them (public_notice).
	local lost: string? = if away and not away.kept then away.text else nil
	local notice = string.gsub(head .. (if lost then ": “" .. lost .. "”" else "") .. tail, "^ ", "")
	-- The owner's own choice can leave nothing to say. An empty string is
	-- still a notice (a blank card), and it would wipe one that stands.
	if notice == "" then return end
	c.notice = notice
	c.private_notice = if lost then notice else nil
	c.private_words = lost
	c.public_notice = if lost then (string.gsub(head .. "." .. tail, "^ ", "")) else nil
end

-- MARK: The transcript, as a view of the rows
--
-- What the sheet shows of a thread is worked out from the rows as they are
-- now, every time either database changes (assemble): the thread's newest
-- messages (transcript.luau, the service's `message` rows), then the
-- messages the owner has sent that the thread does not have yet (their own
-- `owner_message` rows with the service's `landing`, compose.luau), then
-- the requests the machine still has on their way (c.locals). Nothing is
-- carried from one answer to the next: no position read to, no list of what
-- has been seen, no clock that decides whether words are shown. A message
-- of the owner's is on the screen from the moment its row is written until
-- the thread's own copy of it is there in its place.
--
-- What is kept is local and about the view, not the conversation: each
-- message's key and what the owner opened in it (c.objects, by the
-- message's own identity), so that a bubble is the same bubble from one
-- answer to the next and nothing on the screen moves when nothing changed.

-- How long the thread's agent has been idle, in seconds, before a landed
-- message it still does not list is marked as not in the conversation yet.
-- (T3 lists a message sent during a turn only when that turn ends, so one
-- absent while a turn runs is only queued. Never hidden, either way.)
local COPY_GIVE_UP = 10

local assemble: (c: any) -> ()
local cue_of: (m: any, now: number) -> (string?, boolean, number?)

-- Sets the chat's one timer. The new one is set before the old is let go,
-- so a handler cut off anywhere in here leaves one that will fire.
local function rearm(c: any, delay: number, fn: () -> ())
	local before = c.timer
	c.timer = host.after(delay, function()
		c.timer = nil
		fn()
	end)
	if before then
		host.cancel(before)
	end
end

-- Whether the app is in front, by the last lifecycle event.
local function in_front(): boolean
	return S.lifecycle == nil or S.lifecycle == "active"
end

-- The clock. Nothing of the conversation waits on it: the rows are asked
-- when they change. It is set only for what changes with time alone while
-- the app is in front: a moment someone registered (clock.due: a bubble
-- that says it has been a while, a reply held to be said later), and the
-- voice's own beat while it is at work. With neither, there is no timer.
local function arm_clock(c: any)
	local wait: number? = nil
	local front = in_front()
	if front then
		local at = clock.next_due()
		if at ~= nil then
			wait = math.max(0, at - clock.uptime())
		end
	end
	if (front or S.background_audio) and voice.in_motion ~= nil and voice.in_motion(c) then
		wait = math.min(wait or VOICE_BEAT, VOICE_BEAT)
	end
	if wait == nil then
		if c.timer then
			host.cancel(c.timer)
			c.timer = nil
		end
		return
	end
	rearm(c, wait, function()
		if S.chat ~= c then
			return
		end
		if c.mirror then
			-- What is said by the clock is said again as it is now.
			assemble(c)
			voice.after_read(c)
		end
		arm_clock(c)
	end)
end

-- Whether the clock is running (a test asks; an idle chat has none).
function M.in_motion(): boolean
	return S.chat ~= nil and S.chat.timer ~= nil
end

-- The bubble of a request the machine has on its way (c.locals), by name.
local function bubble_of(c: any, name: any): any?
	for _, m in c.locals or {} do
		if m.name == name then
			return m
		end
	end
	return nil
end

-- A message's bubble for this answer: the one it had in the last, by its
-- identity, else a new one. `also` is another identity the same message
-- had (the owner's own row, before the thread's copy came).
local function object_for(c: any, kept: { [string]: any }, ident: string, also: string?): any
	local objects = c.objects or {}
	local m = objects[ident] or (if also then objects[also] else nil)
	if not m then
		c.next_key += 1
		m = { key = c.next_key }
	end
	kept[ident] = m
	if also then
		kept[also] = m
	end
	return m
end

-- The cue a message on its way is due to show at now (ms), and whether
-- Check status goes with it: nil and false while it is settled, refused, or
-- younger than its stage's threshold; and the moment (ms) the next one is
-- due, or nil. An unknown outcome is said at once (it comes only after the
-- service gave up, two minutes on).
function cue_of(m: any, now: number): (string?, boolean, number?)
	if not m.pending or type(m.waiting) ~= "table" then
		return nil, false, nil
	end
	if m.delivery == "unknown" then
		return "unknown", true, nil
	end
	local since: number = m.waiting.since
	local first = if m.delivery == "here" then CUE_HERE_AFTER_MS else CUE_TAKEN_AFTER_MS
	local age = now - since
	if age < first then
		return nil, false, since + first
	end
	if age < CUE_CHECK_AFTER_MS then
		return m.delivery, false, since + CUE_CHECK_AFTER_MS
	end
	return m.delivery, true, nil
end

-- Works out c.messages from the rows as last asked (c.q, compose.sent) and
-- the requests on their way (c.locals). It reads no database and changes no
-- fact: given the same answers it gives the same transcript.
function assemble(c: any)
	if not c.mirror then
		return
	end
	local q = c.q
	local rows = compose.sent(c.thread_id)
	local list: { any } = {}
	local kept: { [string]: any } = {}
	c.locals = c.locals or {}
	-- The owner's own rows, by the T3 id each landed as and by name.
	local by_landing: { [string]: any } = {}
	local by_name: { [string]: any } = {}
	for _, row in rows do
		by_name[row.id] = row
		if row.message_id ~= "" then
			by_landing[row.message_id] = row
		end
	end
	-- The names of this pad's messages the thread holds, shown or not.
	local held_names: { [string]: boolean } = {}
	if q then
		for id in q.held do
			local name = turn.name_of({ message_id = id })
			if name then
				held_names[name] = true
			end
		end
	end
	local now_ms = facts.now_ms()
	-- The oldest message shown: an older refusal of the owner's is history.
	local oldest: number? = nil
	local last_sent: number? = nil
	if q then
		for _, src in q.shown do
			local row: any = nil
			if src.from == "owner" and src.message_id then
				row = by_landing[src.message_id]
				if not row then
					local name = turn.name_of(src)
					row = if name then by_name[name] else nil
				end
			end
			local ident = src.ident or ("i:" .. src.id)
			local m: any = nil
			if (c.objects or {})[ident] == nil and src.from == "owner" and src.message_id then
				-- A request's bubble becomes the thread's copy of it.
				for i, b in c.locals do
					if b.message_id == src.message_id or turn.names(src.message_id, b.name) then
						m = table.remove(c.locals, i)
						m.outbox = nil
						kept[ident] = m
						break
					end
				end
			end
			m = m or object_for(c, kept, ident, if row then "n:" .. row.id else nil)
			m.id, m.from, m.position, m.message_id = src.id, src.from, src.position, src.message_id
			m.at, m.run, m.live, m.cards = src.at, src.run, src.live, src.cards
			m.text, m.truncated, m.edited, m.original = src.text, src.truncated, src.edited or nil, src.original
			m.attached = src.attached
			m.pending, m.failed, m.why, m.waiting, m.unconfirmed, m.check = nil, nil, nil, nil, nil, nil
			m.name = if row then row.id else m.name
			-- A check that found it delivered says so on the thread's copy.
			local tap = if row then compose.check_of(row.id) else nil
			m.delivered_note = if tap and now_ms - tap.asked < CHECK_DELIVERED_MS then true else nil
			if m.delivered_note then
				clock.due("chat.cue." .. row.id, clock.uptime() + (tap.asked + CHECK_DELIVERED_MS - now_ms) / 1000)
			end
			-- What it is about (topic_divider): as the rows say, else, from a
			-- service that does not say, as this pad wrote it.
			m.topic_id, m.topic_name, m.topic_system = src.topic_id, src.topic_name, src.topic_system
			if m.topic_id == nil and row and type(row.about) == "string" then
				m.topic_id, m.topic_name = row.about, row.about_name
			end
			if src.pictures and #src.pictures > 0 then
				m.pictures, m.images = src.pictures, #src.pictures
			elseif row and row.pictures and #row.pictures > 0 then
				m.pictures, m.images = row.pictures, #row.pictures
			end
			-- An edit the service has taken and the rows do not show yet.
			local edit = if c.edited then c.edited[src.message_id or ""] or c.edited[src.id] else nil
			if edit then
				-- (One made to the queued message itself has that message's
				-- id, so only its words say the row is up to date.)
				if (edit.id ~= nil and edit.id ~= src.message_id and q.held[edit.id]) or src.text == edit.text then
					c.edited[src.message_id or ""], c.edited[src.id] = nil, nil
				else
					m.text, m.truncated = edit.text, false
				end
			end
			local below, above = nil, nil
			if type(src.at) == "string" then
				below, above = clock.transcript_ms(src.at)
			end
			if above then
				oldest = math.min(oldest or above, above)
			end
			m.sent_ms = if row and row.landed_at > 0 then row.landed_at else below
			table.insert(list, m)
		end
	end
	if not q then
		-- The thread's rows have not been asked yet (a chat restored, before
		-- its replica answers): what was shown of the thread stands.
		for _, m in c.messages or {} do
			if m.id ~= nil then
				table.insert(list, m)
			end
		end
	end
	-- How far back the rows know the thread: a landed message older than
	-- this, with no row, is history the service no longer holds.
	local reach: number? = nil
	if q and type(q.reach) == "string" then
		local _, above = clock.transcript_ms(q.reach)
		reach = above
	end
	for _, row in rows do
		local landed = row.message_id ~= ""
		local copied = q ~= nil and ((landed and q.held[row.message_id] == true) or held_names[row.id] == true)
		local show: boolean
		if copied then
			show = false
		elseif landed then
			-- In the thread's keeping and not in its rows: queued behind a turn,
			-- or about to be listed. Shown until its copy is (never by a clock).
			-- (Before the rows are asked, only one already shown.)
			show = if q then reach == nil or row.landed_at >= reach else (c.objects or {})["n:" .. row.id] ~= nil
		elseif row.refused ~= "" then
			show = not row.replaced and (oldest == nil or row.written_at >= oldest)
		else
			show = not row.replaced
		end
		if not show then
			clock.due("chat.absent." .. row.id, nil)
			clock.due("chat.cue." .. row.id, nil)
			continue
		end
		local m = object_for(c, kept, "n:" .. row.id, nil)
		m.id, m.position, m.message_id, m.at, m.run, m.live, m.cards = nil, nil, nil, nil, nil, nil, nil
		-- The thread has it and no page lists it (queued, say): it can still
		-- be edited, by the id it landed as.
		m.edit_ref = if landed then row.message_id else nil
		m.from, m.text, m.name = "owner", row.text, row.id
		m.topic_id = if type(row.about) == "string" then row.about else nil
		m.topic_name = if type(row.about_name) == "string" then row.about_name else nil
		m.truncated, m.edited, m.original = nil, nil, nil
		m.attached = nil
		m.images = if row.pictures and #row.pictures > 0 then #row.pictures else nil
		m.pictures = if row.pictures and #row.pictures > 0 then row.pictures else nil
		m.delivery = compose.delivery(row)
		-- (An unknown outcome is on its way as far as anyone knows: never
		-- "not sent", and never offered again on the pad's say-so.)
		m.pending = if not landed and (row.refused == "" or m.delivery == "unknown") then true else nil
		m.failed = if not landed and m.delivery == "refused" then true else nil
		m.why = if m.failed then row.refused else nil
		m.waiting = if m.pending then { since = row.written_at, problem = row.problem, delivery = m.delivery } else nil
		-- (The sheet is drawn again when its next cue is due; a taken
		-- message is drawn again on its own row's change.)
		local _, _, next_at = cue_of(m, now_ms)
		local tap = compose.check_of(row.id)
		m.check = tap
		m.delivered_note = if tap and landed and now_ms - tap.asked < CHECK_DELIVERED_MS then true else nil
		if tap and m.pending and tap.answered ~= tap.asked and now_ms < tap.asked + CHECK_SILENT_MS then
			next_at = math.min(next_at or math.huge, tap.asked + CHECK_SILENT_MS)
		elseif m.delivered_note then
			next_at = tap.asked + CHECK_DELIVERED_MS
		end
		clock.due("chat.cue." .. row.id, if next_at then clock.uptime() + (next_at - now_ms) / 1000 else nil)
		m.sent_ms = if landed then row.landed_at else nil
		-- Said of a landed message, by the clock, while no turn is under way:
		-- the thread has had the time to list it and has not.
		local unconfirmed, absent_in = false, nil
		if landed and not c.running then
			local idle_for = (now_ms - math.max(row.landed_at, c.idle_since or 0)) / 1000
			unconfirmed = idle_for >= COPY_GIVE_UP
			absent_in = if unconfirmed then nil else COPY_GIVE_UP - idle_for
		end
		m.unconfirmed = if unconfirmed then true else nil
		clock.due("chat.absent." .. row.id, if absent_in then clock.uptime() + absent_in else nil)
		table.insert(list, m)
	end
	-- The requests on their way (turn.luau's outbox), last. One whose
	-- message the thread holds has arrived: its bubble goes.
	for i = #c.locals, 1, -1 do
		local b = c.locals[i]
		if q and ((type(b.message_id) == "string" and q.held[b.message_id]) or (type(b.name) == "string" and held_names[b.name])) then
			table.remove(c.locals, i)
		end
	end
	for _, b in c.locals do
		table.insert(list, b)
	end
	if not q then
		-- The thread's rows have not been asked yet (the chat has just opened,
		-- or a new bundle took over): the bubbles kept are still theirs.
		for ident, m in c.objects or {} do
			kept[ident] = kept[ident] or m
		end
	end
	c.messages, c.objects = list, kept
	-- How far the thread reaches, once it is known: an empty one reaches nowhere yet.
	c.next = if q then q.top or -1 else c.next
	-- "Waiting for a reply…" is said for REPLY_WAIT seconds after the last
	-- message, when it is the owner's and has reached the thread.
	local last = list[#list]
	local waited = if last and last.from == "owner" and not last.pending and not last.failed and last.sent_ms then (now_ms - last.sent_ms) / 1000 else nil
	c.awaited = waited ~= nil and waited < REPLY_WAIT
	clock.due("chat.awaited", if c.awaited then clock.uptime() + (REPLY_WAIT - (waited :: number)) + 0.5 else nil)
end

-- What the rows say that the machine acts on, each once: a request whose
-- message the thread now holds has arrived (turn.luau, on_seen), and a
-- message this run sent has landed, which spends the topic it was sent
-- under. Each is asked of the rows as they are; none is remembered here.
local function reconcile(c: any)
	local q = c.q
	if q and #turn.state.outbox > 0 then
		local arrived: { any } = {}
		for _, e in turn.state.outbox do
			for id in q.held do
				if turn.names(id, e.name) then
					table.insert(arrived, { name = e.name, message_id = id })
					break
				end
			end
		end
		for _, a in arrived do
			turn.dispatch({ type = "seen", name = a.name, message_id = a.message_id })
		end
	end
	for _, row in compose.sent(c.thread_id) do
		if row.message_id ~= "" then
			-- (Once, by the run that sent it.)
			local topic = turn.landed(row.id)
			if topic ~= nil then
				topics.sent(c, if topic then topic else nil)
			end
		end
	end
end

-- The replica as the host last said it was: its state and change number.
local function replica_key(): string
	local h: any = host
	local info = if h.chat_info then h.chat_info() else nil
	if type(info) ~= "table" then
		return "none"
	end
	return tostring(info.state) .. ":" .. tostring(info.seq) .. (if info.refused then ":refused" else "")
end

-- Asks the rows and shows what they say now. Called whenever either
-- database has changed (M.on_chat, the machine's "rows"), when the app comes
-- forward, and when the sheet is built over a replica that has moved since
-- (step): never by a clock. The thread's messages are read again only when
-- their number has moved (transcript.luau).
local function chosen_conversation(c: any): any?
	return if topics.conversation then topics.conversation(c) else nil
end

local function read_rows(c: any, told: boolean?)
	if c.unpaired then
		return
	end
	local key = replica_key()
	local t = transcript.thread()
	if t.state == "refused" then
		c.opening = false
		c.read_error = "Chat access is off for this device."
		c.replica = key
		return
	elseif t.state == "waiting" then
		-- Nothing has come from the service yet: Connecting…, not a failure.
		-- What was shown of a thread already found stands.
		c.read_error = nil
		c.opening = c.thread_id == nil and not c.mirror
		c.replica = key
		return
	elseif t.state == "unreadable" then
		c.opening = false
		c.read_error = "Couldn’t read this conversation."
		c.replica = key
		return
	end
	c.mirror = true
	topics.refresh(c, true)
	local overseer = t
	local specialist = chosen_conversation(c)
	t = if specialist then transcript.specialist(specialist, overseer) else overseer
	local binding = if specialist then specialist.binding else nil
	local switched = c.binding ~= binding
	c.overseer_id, c.specialist, c.binding = overseer.id, specialist, binding
	c.specialist_loading = t.loading
	-- A pad marks replies seen only while the Overseer transcript is in
	-- front. The other transcript can keep filling independently.
	if specialist then
		local seen = facts.query("SELECT rev FROM conversation_seen WHERE thread_id = ?", { overseer.id })
		c.overseer_unread = transcript.reply_revision(overseer.id) > (if seen and seen[1] then tonumber(seen[1].rev) or 0 else 0)
	end
	if has_notices then notices.refresh() end
	c.opening = false
	c.read_error = t.problem
	if c.thread_id ~= nil and (c.thread_id ~= t.id or switched) then
		-- The chat thread was changed on the Mac: what is shown belongs to
		-- the old one, so it goes.
		c.thread_id = t.id
		c.title = if t.title ~= "" then t.title else nil
		leave_conversation(c, "“" .. (c.title or "another thread") .. "”, another thread", switched)
	elseif type(focus_pending) == "table" and focus_pending.thread == nil then
		-- A tap while the conversation was still unknown belongs to the one
		-- the rows name, and only to that one.
		focus_pending.thread = t.id
	end
	-- The pad's voice settings are a row beside the thread's (🎯T148). The
	-- voice is given them at every change, as they stand: a choice of the
	-- owner's that the service refused gives way to the service's again.
	if voice.take_settings ~= nil then
		if c.voice_raw ~= t.voice_raw then
			c.voice_raw = t.voice_raw
			local settings = if type(t.voice_raw) == "string" then json.decode(t.voice_raw) else nil
			c.voice_settings = if type(settings) == "table" then settings else nil
		end
		voice.take_settings(c.voice_settings)
	end
	local stamp = t.id .. ":" .. tostring(t.rev) .. ":" .. acknowledge.stamp(t.id)
	local facts_now = table.concat({ t.id, t.title, tostring(t.editable), tostring(t.running), tostring(t.active_run), tostring(t.idle_since), tostring(t.voice_raw) }, "\0")
	if told and t.rev ~= nil and c.q ~= nil and c.q.stamp == stamp and c.thread_facts == facts_now and not compose.refresh() then
		-- The replica changed and nothing this view is made of did (the
		-- thread, its messages, where the owner's messages landed): what is
		-- shown is already the answer. (The voice is still given the moment:
		-- what it owes may have become sayable since.)
		c.replica = key
		voice.after_read(c)
		arm_clock(c)
		return
	end
	c.thread_facts = facts_now
	c.thread_id = t.id
	c.title = if t.title ~= "" then t.title else c.title
	c.can_edit = t.editable
	c.running = t.running
	c.active_run = t.active_run
	c.idle_since = t.idle_since
	if t.rev == nil or c.q == nil or c.q.stamp ~= stamp then
		local read = transcript.read(t)
		if read then
			read.stamp = stamp
			c.q = read
		else
			c.read_error = "Couldn’t read this conversation."
		end
	end
	if not specialist and c.q and c.q.stamp == stamp and facts.ready() and (S.lifecycle == nil or S.lifecycle == "active") then
		-- The thread revision is the upper bound on the revisions of
		-- replies the foreground transcript just took.
		local rev = tonumber(overseer.rev) or 0
		if rev > 0 and c.seen_overseer ~= stamp then
			if facts.exec([[INSERT INTO conversation_seen(thread_id,rev) VALUES (?, ?)
				ON CONFLICT(thread_id) DO UPDATE SET rev=excluded.rev WHERE rev < excluded.rev]], { overseer.id, rev }) then
				c.seen_overseer = stamp
			end
		end
	end
	-- The owner's own rows and the service's landings, as they are now.
	compose.load(c.thread_id)
	assemble(c)
	turn.dispatch({ type = "thread_read" })
	reconcile(c)
	assemble(c)
	voice.after_read(c)
	if topics.observe then topics.observe(c) end
	arm_clock(c)
	-- Only now is this state of the replica shown: a refresh cut off before
	-- here (the pad's time limit) is made again when the sheet is next built.
	c.replica = key
end

local function refresh(c: any, told: boolean?)
	read_rows(c, told)
	if not c.unpaired then
		take_up(c)
	end
end

-- A command the pad took has left its words and reply (acknowledge.luau):
-- the next build asks the rows again, which now include them.
acknowledge.on_note(function()
	local c = S.chat
	if c then
		c.replica = nil
	end
end)

-- The sheet is being built: if the replica has moved since the rows were
-- last asked (a change this bundle was not told of, or a refresh that was
-- cut off), they are asked now. So what is on the screen is never older than
-- the replica, with no timer to make it so.
local function step(c: any)
	local chosen = chosen_conversation(c)
	if c.replica ~= replica_key() or c.binding ~= (if chosen then chosen.binding else nil) then
		refresh(c, true)
	end
end

local prune_corrections: () -> boolean

local function prune_or_report()
	if not prune_corrections() then
		host.event("client.error", "could not drop old dictation corrections", {})
	end
end

-- A handler was cut off. If it was the one asking the rows, the sheet asks
-- again when it is next built (step); this makes that soon.
function M.interrupted()
	local c = S.chat
	if c then
		c.replica = nil
		host.after(0, function()
			if S.chat == c then
				step(c)
			end
		end)
	end
end

-- The owner's own rows are asked once the device's database is open, however
-- this chat came to be (opened, or taken over from the bundle before): on a
-- host that opens it without being waited for, the first reads found nothing
-- to read. Old rows are dropped then too, not only after a later correction.
local function follow_facts(c: any)
	facts.when_ready(function()
		prune_or_report()
		if S.chat == c and not c.unpaired then
			refresh(c)
			-- (A host that only draws when asked, as some tests are, has nothing to tell.)
			if host.invalidate then host.invalidate() end
		end
	end)
end

function M.open()
	if S.chat or S.read_only then
		return
	end
	pan_x, pan_ease = 0, false
	away, following, away_key = false, true, nil
	place, place_ask, place_sent = nil, nil, false
	shape = ""
	table.clear(diff_shown)
	diff_thread, diff_value = nil, nil
	-- (A bundle that began with no saved state takes up what the journal
	-- holds: the sends that were on their way keep their names.)
	turn.resume()
	turn.dispatch({ type = "resumed" })
	S.chat = { messages = {}, locals = {}, draft = "", next_key = 0, opening = true }
	-- (What the box held comes back once its conversation is known: turn.luau.)
	turn.dispatch({ type = "opened" })
	-- Opened by the owner: it is the sheet in front until the screen says
	-- another is (M.present).
	turn.dispatch({ type = "present", visible = true, ready = false })
	if not pairing.paired() then
		S.chat.opening = false
		S.chat.unpaired = true
		return
	end
	local c = S.chat
	follow_facts(c)
	-- What the chat is: a view of the chat thread when the service names one
	-- (its `thread` row), asked of the replica now and at every change to it.
	refresh(c)
end

-- Whether the sheet can send: a thread view only once a read has said
-- which thread it shows, since the daemon refuses a send that does not
-- name it, and once the box holds that thread's draft (turn.luau, settle).
-- A send does not wait for the box to be the conversation's draft: the
-- message row is written at the tap (turn.luau, send_box; 🎯T1540). It needs
-- only somewhere to write it.
local function can_send(c: any): boolean
	if not c or not c.mirror or not c.thread_id or c.specialist_loading or not facts.ready() then return false end
	local chosen = chosen_conversation(c)
	return c.binding == (if chosen then chosen.binding else nil)
end

-- Which editor the composer is: the message being written, or an earlier one.
local function focus_editor(c: any): string
	if type(c.editing) == "table" and type(c.editing.ref) == "string" and c.editing.ref ~= "" then
		return "edit:" .. c.editing.ref
	end
	return "composer"
end

-- Whether the tap that is owed focus was made in what the composer now is.
local function focus_wanted(c: any): boolean
	local p = focus_pending
	return p ~= nil and p.editor == focus_editor(c) and (p.thread == nil or p.thread == c.thread_id)
end

local PAIRED_AS = "Paired as"

-- The pairing-success notice, and only that, is hidden while the field
-- cannot take input. Any other notice still shows.
function M.pairing_notice(text: any): boolean
	return type(text) == "string" and string.sub(text, 1, #PAIRED_AS) == PAIRED_AS
end

-- Why the composer cannot take input, or nil when it can. Said beside the
-- field as well as in its placeholder: a host hides the placeholder once
-- the field has text.
local function input_hold(c: any): string?
	if c.unpaired then
		return "Pair to type"
	end
	if not can_send(c) then
		return facts.problem() or "Connecting…"
	end
	return nil
end

function M.holding(): string?
	local c = S.chat
	if not c then
		return nil
	end
	return input_hold(c)
end

-- The requests turn.luau has on their way into the thread (its outbox) are
-- named: the name is the key the daemon and T3 know the message by, and
-- the one bubble a send has carries it (m.name). What follows draws what
-- the machine says of a request and carries it to the daemon. The owner's
-- plain messages are rows, named the same way, and are drawn from those
-- (assemble).

turn.on("rows", function(_e: any)
	-- The owner's own rows changed (a message written, a draft taken up).
	local c = S.chat
	if c and c.mirror and c.thread_id ~= nil then
		compose.load(c.thread_id)
		assemble(c)
		arm_clock(c)
	end
end)

-- Voice.Boring vets a complete field of at most 300 bytes on the service.
-- The device keeps a short recent window of that evidence and nothing that
-- is already the wrong shape: digits, an address, code, or a rewrite.
-- (A message dictated in several turns is long: the service reads up to
-- 4,096 bytes and vets each correction with the words around it.)
local MAX_CORRECTION_FIELD_BYTES = 4000
local MAX_CORRECTION_ROWS = 64
local MAX_CORRECTION_AGE_MS = 72 * 60 * 60 * 1000

local function correction_words(s: string): number
	local n = 0
	for _ in string.gmatch(s, "%S+") do
		n += 1
	end
	return n
end

local function correction_kept(heard: string, written: string): boolean
	if heard == "" or written == "" or #heard > MAX_CORRECTION_FIELD_BYTES or #written > MAX_CORRECTION_FIELD_BYTES then
		return false
	end
	if string.find(heard, "@", 1, true) or string.find(written, "@", 1, true) then
		return false
	end
	-- 96 is a backtick. The character is not written here: owner-facing
	-- modules are not allowed one, and this is a filter, not text.
	local code = string.char(96)
	if string.find(heard, code, 1, true) or string.find(written, code, 1, true) then
		return false
	end
	-- Four digits together, or split by single spaces or hyphens: a code, a
	-- PIN, a card or a phone number. (One digit is not: "T3" and "2 hours"
	-- are in one dictated message in seven.)
	local run = "%d[ %-]?%d[ %-]?%d[ %-]?%d"
	if string.find(heard, run) or string.find(written, run) then
		return false
	end
	-- A message of a word or two has nothing around the word to vet it by.
	-- (The recogniser writes two words for one, "Solo Mun" for Solomon, so
	-- the counts need not match; the service judges the change itself:
	-- recognition_learning.go.)
	if correction_words(heard) < 3 or correction_words(written) < 3 then
		return false
	end
	-- Most of what was heard still stands in what was sent. Words typed
	-- over entirely are another message, not a correction of this one.
	local kept: { [string]: boolean } = {}
	for w in string.gmatch(string.lower(written), "%S+") do
		kept[w] = true
	end
	local all, same = 0, 0
	for w in string.gmatch(string.lower(heard), "%S+") do
		all += 1
		if kept[w] then
			same += 1
		end
	end
	return same * 2 >= all
end

-- The device keeps a short recent window. Age and the row cap run when the
-- chat opens and on any send, not only after a correction is kept.
function prune_corrections(): boolean
	if not facts.ready() then
		return true
	end
	local now = facts.now_ms()
	local ok = facts.exec("DELETE FROM dictation_correction WHERE corrected_at < ?", { now - MAX_CORRECTION_AGE_MS })
	if ok then
		ok = facts.exec([[DELETE FROM dictation_correction WHERE pk NOT IN (
			SELECT pk FROM dictation_correction ORDER BY corrected_at DESC, pk DESC LIMIT ?)]], { MAX_CORRECTION_ROWS })
	end
	return ok == true
end


turn.on("dictation_correction", function(e: any)
	if not facts.ready() or not correction_kept(tostring(e.heard or ""), tostring(e.written or "")) then
		return
	end
	local now = facts.now_ms()
	local said = if type(e.said) == "string" then e.said else ""
	if #said > MAX_CORRECTION_FIELD_BYTES then
		-- (Without it the service would take every word for a dictated one.)
		return
	end
	local ok = facts.exec([[INSERT INTO dictation_correction (id, heard, written, corrected_at, message, said)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(id) DO NOTHING]], { e.id, e.heard, e.written, now, if type(e.message) == "string" then e.message else "", said })
	if ok then
		ok = prune_corrections()
	end
	if not ok then
		host.event("client.error", "could not keep the dictation correction", {})
	end
end)

-- Which dictations a message's words came from (facts.luau,
-- dictation_message): one row a dictation, keyed by the two ids, whether or
-- not the owner changed a word. Ids and places only; the words are on the
-- dictation's own row and the message's.
local MAX_DICTATION_MESSAGE_AGE_MS = 72 * 60 * 60 * 1000
turn.on("dictation_message", function(e: any)
	if not facts.ready() or type(e.message) ~= "string" or e.message == "" or type(e.parts) ~= "table" then
		return
	end
	local now = facts.now_ms()
	local ok = true
	for i, part in e.parts do
		if type(part) == "table" and type(part.id) == "string" and part.id ~= "" then
			ok = facts.exec([[INSERT INTO dictation_message (dictation_id, message_id, ordinal, span_from, span_to, at)
				VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(dictation_id, message_id) DO NOTHING]],
				{ part.id, e.message, i, tonumber(part.from) or -1, tonumber(part.to) or -1, now }) and ok
		end
	end
	ok = facts.exec("DELETE FROM dictation_message WHERE at < ?", { now - MAX_DICTATION_MESSAGE_AGE_MS }) and ok
	if not ok then
		host.event("client.error", "could not keep which dictations a message came from", {})
	end
end)

-- Any send drops old rows too: waiting for the next correction would keep them.
turn.on("sent", function(_e: any)
	prune_or_report()
end)

-- A Send of words already on their way in this conversation (turn.luau,
-- send_box): nothing more was written. The owner is shown the one that is.
turn.on("already_sent", function(e: any)
	following = true
	if not S.show_toast then
		return
	end
	S.show_toast("That message is already on its way. Send again to send another copy.")
	if host.log then
		host.log("send: same words already on their way as " .. tostring(e.name) .. " (" .. tostring(e.delivery) .. ")")
	end
end)

-- The only thing the machine posts is an edit's note: a message, an answer
-- and a message with pictures are rows (compose.luau), and the service reads
-- them from the device's database.
turn.on("post", function(e: any)
	prune_or_report()
	local send, gen = e.send, e.gen
	if not send.edit then
		return
	end
	-- An edit's note, under its own key: the daemon words it from what the
	-- message read and now reads.
	local edit = { of = send.edit.ref, was = send.edit.was, text = send.text, key = send.name, thread = send.thread, speaker = turn.env.speaker(S.chat) }
	exchange.edit(edit, function(ok, res, status)
		turn.dispatch({ type = "ack", name = send.name, gen = gen, ok = ok, res = res, status = status })
	end)
end)

-- An earlier message opened in the composer: the keyboard comes up on it.
-- (A host without text-field commands leaves it to the owner's tap.)
turn.on("focus_draft", function(_e: any)
	if type(host.field) == "function" then
		pcall(host.field, "chat.draft", { command = "focus" })
	end
end)

-- An edit reached the thread: the message reads its new words from now on.
turn.on("edit_delivered", function(e: any)
	local c = S.chat
	if not c then
		return
	end
	if e.send.thread == c.thread_id then
		-- The new words stand until the thread's own row of the edit comes
		-- (assemble).
		c.edited = c.edited or {}
		c.edited[e.send.edit.ref] = { text = e.send.text, id = e.message_id }
		assemble(c)
	end
	if c.failed_name == e.name then
		c.error, c.failed_name = nil, nil
	end
end)

-- An edit did not get through. The message shows it, in its own bubble,
-- for as long as that is so (turn.edit_of); this is the line that says why
-- and what happens next.
turn.on("edit_undelivered", function(e: any)
	local c = S.chat
	if not c then
		return
	end
	c.failed_name = e.name
	c.error = "Edit not sent: " .. failure(e.status, e.res) .. " Hold the message to change it."
	if e.status == 409 then
		-- Another thread now: show it before anything else is sent.
		M.changed()
	end
end)

-- An edit that was not through was replaced or given up by the owner.
turn.on("edit_dropped", function(e: any)
	if not e.abandoned and facts.ready() then
		local ok = facts.exec("UPDATE owner_message SET withdrawn=1 WHERE id=? AND revises!=''", { e.name })
		if not ok then S.show_toast("Could not withdraw this edit. Check storage.") end
	end
	local c = S.chat
	if c and c.failed_name == e.name then
		c.error, c.failed_name = nil, nil
	end
	if c and e.abandoned then
		c.edits_dropped = (c.edits_dropped or 0) + 1
	end
end)

turn.env.can_send = can_send
turn.env.can_edit = function(c: any): boolean
	return c ~= nil and c.can_edit == true
end
-- The topic a send goes under, as it stands now: what was asked, and
-- whether the owner chose it (topics.snapshot).
turn.env.topic = function(c: any): any?
	return if topics.snapshot ~= nil then topics.snapshot(c) else topics.selected(c)
end

-- What an earlier bundle kept on this device outside the database (a
-- journal of sends on their way) is taken up once into the rows and the
-- preference deleted (turn.luau: M.resume, adopt). Nothing writes it now.
local JOURNAL_PREF = "jevonsChatJournal"
turn.env.journal = function(): any?
	return if host.pref then host.pref(JOURNAL_PREF) else nil
end
turn.env.retire_journal = function()
	if host.pref and host.set_pref and host.pref(JOURNAL_PREF) ~= nil then
		host.set_pref(JOURNAL_PREF, nil)
	end
end

-- The owner sends the draft. When nothing goes, the words stay where they
-- wrote them (and why is on the sheet).
function M.send()
	local c = S.chat
	if c then
		c.clear_asked = nil
	end
	-- A Send that cannot go says so: it is never swallowed (the owner pressed a
	-- key and must be able to see why nothing was sent).
	if c and c.mirror and not c.editing then
		-- (The pictures as their rows have them now.)
		take_up(c)
		if trim(c.draft or "") == "" and #staged(c) == 0 then
			S.show_toast("Nothing to send: write a message first")
			return
		elseif uploading(c) then
			S.show_toast("Still attaching images: it will send when they are in")
			return
		end
	end
	local said = if c then c.error else nil
	local had = if c then trim(c.draft or "") else ""
	local sent = turn.dispatch({ type = "send" })
	-- The backstop: a Send that went nowhere and left the words where they
	-- were, with nothing on the sheet to say why, says so (turn.luau gives
	-- the reason where it knows it). Never a press that does nothing.
	if sent == false and c and c.mirror and not c.editing and had ~= "" and c.same_ok ~= had
		and trim(c.draft or "") == had and (c.error == nil or c.error == said) then
		S.show_toast("Not sent: Jevons could not send this just now. Your words are still here; send again.")
		if host.log then
			host.log("send refused with no reason given (draft_of " .. tostring(c.draft_of) .. ", thread " .. tostring(c.thread_id) .. ")")
		end
	end
end

-- An answer is an owner message: a row (compose.luau), which the service
-- reads and lands in the thread.
local function send_answer(ans: any): boolean
	local c = S.chat
	if not can_send(c) or type(ans) ~= "table" or trim(tostring(ans.words or "")) == "" then
		return false
	end
	-- An option reply names its card. There is no reply without one.
	if type(ans.topic) ~= "table" or type(ans.topic.id) ~= "string" or ans.topic.id == "" then
		return false
	end
	local key = "a" .. string.gsub(host.request_id(), "-", "")
	return compose.answer(key, c.overseer_id or c.thread_id, { id = ans.topic.id, ask_hash = ans.topic.ask_hash, option = ans.label }, ans.words, turn.env.speaker(c)) == true
end

-- The answer to a topic that is on its way or did not get through, as its
-- rows say: {waiting} or {failed, reason}, or nil.
local function outstanding(topic_id: string): any?
	local c = S.chat
	local t = if c ~= nil then c.topics else nil
	local a = if type(t) == "table" and t.answering then t.answering[topic_id] else nil
	return if a then topics.answer_status(topic_id, a.hash) else nil
end

-- Back online after a drop: the rows are asked again.
function M.catch_up()
	local c = S.chat
	if c and c.mirror then
		M.changed()
	end
end

function M.on_status(prev: any, st: any)
	if st and st.state == "connected" and not (prev and prev.state == "connected") then
		if has_voice and prev and (prev.state == "failed" or prev.state == "retry") then voice.reconnected() end
		M.catch_up()
	end
end

-- Ends the chat: nothing is kept on the daemon, so this only forgets it.
function M.close()
	-- Pairing closes the sheet. The pending focus is about the conversation,
	-- not about this sheet, so it stays. An open diff goes with the sheet.
	table.clear(diff_shown)
	diff_thread, diff_value = nil, nil
	pan_x, pan_ease = 0, false
	away, following, away_key = false, true, nil
	place, place_ask, place_sent = nil, nil, false
	shape = ""
	reactions.dismiss("close")
	local c = S.chat
	-- A topic the owner had chosen goes with the sheet, and the agent is told.
	if c and topics.closing ~= nil then
		topics.closing(c)
	end
	if c then
		drop_pending(c)
	end
	S.chat = nil
	turn.dispatch({ type = "closed" })
	voice.reset()
	if c and c.timer then
		host.cancel(c.timer)
	end
end

-- Whether the owner has words in the message box not yet sent, which a
-- hot swap would interrupt (app.busy). (They survive one, but the host
-- rebuilds the box under the owner's fingers.)
function M.busy(): boolean
	local c = S.chat
	return c ~= nil and (trim(c.draft or "") ~= "" or #staged(c) > 0)
end

-- What survives a hot swap: the chat itself (with the turn being
-- dictated, c.turn), and what was sent and not settled. The maintainer may
-- well publish a change while the owner is reading. A copy: the bundle asked
-- may go on running (the app went behind, the new bundle was refused), with
-- its timer and its reads as they were. The tap that is owed focus is not
-- in it, and what the rows hold is taken from them again.
function M.save(): any
	local kept = turn.export()
	local c = S.chat
	local saved: any = if c then table.clone(c) else { closed = true }
	saved.outbox = kept.outbox
	saved.turn_state = kept
	saved.topics_memory = topics.export()
	saved.to_end_token = to_end_token
	saved.timer, saved.redraw, saved.kept = nil, nil, nil
	-- (What the rows said is asked of them again.)
	saved.q, saved.objects, saved.replica, saved.thread_facts, saved.voice_raw, saved.voice_settings = nil, nil, nil, nil, nil, nil
	return saved
end

function M.picture_write_pending(): boolean
	return compose.writing() > 0 or next(removing) ~= nil
end

function M.restore(saved: any)
	if type(saved) ~= "table" then
		return
	end
	local state = saved.turn_state
	to_end_token = tonumber(saved.to_end_token)
	saved.to_end_token = nil
	turn.import(saved.outbox, state)
	topics.import(saved.topics_memory)
	if saved.closed ~= true and type(saved.messages) == "table" then
		S.chat = saved
		took_over = true
		-- An earlier bundle left a blank notice here (a card that says nothing).
		if S.chat.notice == "" then S.chat.notice = nil end
		S.chat.outbox = nil
		S.chat.turn_state = nil
		S.chat.topics_memory = nil
		S.chat.next_key = tonumber(saved.next_key) or #saved.messages
		S.chat.timer = nil
		S.chat.redraw = nil
		S.chat.q, S.chat.replica, S.chat.thread_facts, S.chat.voice_raw, S.chat.voice_settings = nil, nil, nil, nil, nil
		S.chat.reading, S.chat.rows_read, S.chat.seen, S.chat.listed, S.chat.rewind = nil, nil, nil, nil, nil
		S.chat.kept = nil
		-- An older host can receive this bundle before its own upgrade.
		-- Its saved UI may be the last copy of another conversation's draft.
		if type(state) == "table" and state.live_rev ~= nil then
			S.chat.old_state = { thread = saved.thread_id, text = saved.draft, rev = state.live_rev,
				drafts = state.drafts, editing = saved.editing, attachments = saved.attachments }
		elseif type(S.chat.old_state) ~= "table" then
			S.chat.old_state = S.chat.draft_rev == nil
		end
		S.chat.unsure = if S.chat.draft_rev ~= nil then "restored" else nil
		-- The transcript is worked out from the rows again. What is kept of
		-- the old one is each bubble's key and what the owner opened in it, by
		-- the message's own identity, and the bubbles of the requests the
		-- machine still has (the machine takes those up below).
		local objects: { [string]: any } = {}
		local locals: { any } = {}
		for _, m in S.chat.messages do
			if type(m.id) == "string" then
				objects["i:" .. m.id] = m
			elseif m.outbox == true or (m.name ~= nil and (m.answer ~= nil or m.handles ~= nil)) then
				m.outbox = true
				table.insert(locals, m)
			elseif type(m.name) == "string" then
				objects["n:" .. m.name] = m
			end
		end
		if S.chat.mirror then
			S.chat.objects, S.chat.locals = objects, locals
			for i = #S.chat.messages, 1, -1 do
				local m = S.chat.messages[i]
				if m.name ~= nil and not m.id and not m.outbox then
					table.remove(S.chat.messages, i)
				end
			end
		else
			S.chat.locals = {}
		end
		if type(S.chat.topics) == "table" then
			S.chat.topics.fetching = nil
			-- (A confirmation that was up comes back from its row, where it
			-- names the question it was about: topics.luau, topic_question.)
			S.chat.topics.confirm = nil
			S.chat.topics.pending = nil
			-- The next read is the server's. A stored version must not
			-- skip a topic row that retired a prompt while the app was down.
			S.chat.topics.replica_key = nil
			S.chat.topics.version = nil
		end
		-- Images on their way are rows, which refresh, below, reads. A bundle
		-- before those rows held the bytes itself, and they went with it.
		for _, it in (if type(S.chat.staged) == "table" then S.chat.staged else {}) do
			if it.id == nil then
				S.chat.notice = "An image that was still being attached was dropped. Attach it again."
			end
		end
		S.chat.staged = {}
		-- What was asked or open in the bundle before is not taken from its
		-- memory: each is a row of view_state that names what it was about,
		-- and is put back from there only where that is still so
		-- (viewstate.luau). A picture whose taking into the draft was not
		-- written is taken again from its row.
		S.chat.clear_asked, S.chat.park_asked, S.chat.attach_open = nil, nil, nil
		S.chat.joins, S.chat.attach_unsure = nil, nil
		voice.reset()
	end
	-- The machine takes the state up: what was in flight, and a turn that
	-- was being dictated (turn.luau, "restored").
	turn.dispatch({ type = "restored" })
	local c = S.chat
	if c then
		-- Its opening may have been under way when the bundle before was
		-- replaced: the rows are asked again, whatever it had found.
		if not c.mirror and not c.unpaired then
			c.opening = true
		end
		follow_facts(c)
		refresh(c)
	end
end

-- The chat replica changed: the rows are asked again, now. (No waiting: a
-- reply written in many small changes is asked for at each, and each asking
-- that finds nothing of this view changed costs one small row.)
function M.on_chat()
	local c = S.chat
	if c then
		refresh(c, true)
		take_shared()
	end
end

-- Something this view is made of may have changed and nobody said what
-- (the app came forward, a send was refused for another thread): the rows
-- are asked in full.
function M.changed()
	local c = S.chat
	if c then
		refresh(c)
	end
end

function M.on_lifecycle(state: string)
	if state == "active" then
		M.changed()
		if has_notices and S.chat and S.chat.mirror then notices.refresh(true) end
	elseif S.chat then
		-- Only an active audio session keeps its beat behind the window.
		arm_clock(S.chat)
	end
end

-- The button at the bottom right.
function M.button(): any?
	if S.read_only then
		return nil
	end
	return {
		type = "button",
		id = "chat.open",
		icon = "chat",
		label = "Chat with the maintainer",
		style = "bordered",
		tint = if S.chat then "accent" else "secondary",
		icon_size = 30,
	}
end

-- How the sheet is laid out on this screen:
--   width, height  what the sheet asks of the host; nil leaves it to the host
--   full           the chat takes the whole screen (a phone or a foldable)
--   across         the transcript's width inside its padding, 0 when unknown
--   padding, text_size
local function desktop(): boolean
	return S.platform == "mac" and S.app_cli == "jevons"
end

-- Bound the line length on a wide desktop, independent of window height.
M.window_width = 980
local function layout(): any
	local sc = if host.screen then host.screen() else nil
	local w, h = sc and tonumber(sc.width), sc and tonumber(sc.height)
	if not w or not h then
		return { full = false, across = 0, padding = TRANSCRIPT_PADDING, text_size = TEXT_SIZE_PHONE }
	end
	if desktop() then
		local width = math.min(M.window_width, w)
		return { full = true, across = width - 2 * TRANSCRIPT_PADDING, padding = TRANSCRIPT_PADDING, text_size = TEXT_SIZE_WIDE }
	end
	-- What kind of screen this is does not change when the keyboard opens:
	-- the viewport loses its height to the keyboard (and the short side of
	-- a tall tablet drops below PHONE_WIDTH with it), so the kind is judged
	-- from the tallest the viewport has been at this width, and from the
	-- window the host reports, which the keyboard does not shrink.
	local seen = S.chat_screen
	if not seen or seen.w ~= w then
		seen = { w = w, h = h }
		S.chat_screen = seen
	end
	seen.h = math.max(seen.h, h)
	local stable_h = math.max(seen.h, tonumber(sc.window and sc.window.height) or 0)
	local short, long = math.min(w, stable_h), math.max(w, stable_h)
	local named_fold = string.find(string.lower(tostring(S.device_name or "")), "fold", 1, true) ~= nil
	if short < PHONE_WIDTH or long < short * FOLDABLE_ASPECT or named_fold then
		-- The Android host gives a sheet what it asks for, up to the
		-- screen less its own margin; the iPhone's own sheet is already
		-- the full height.
		local ask = S.platform == "android"
		return {
			width = if ask then w else nil,
			height = if ask then h else nil,
			full = true,
			across = w - 2 * FULL_SCREEN_PADDING,
			padding = FULL_SCREEN_PADDING,
			text_size = if short < PHONE_WIDTH then TEXT_SIZE_PHONE else TEXT_SIZE_WIDE,
		}
	end
	-- The standalone pad fills its window, including in iPad split view.
	-- Only an inset chat sheet loses those margins. Use the same width
	-- for packing its topics as for the sheet that will actually be drawn.
	local width = if S.app_cli == "jevons" then w else math.floor(w - 2 * math.floor(short * SHEET_SIDE_MARGIN_SHARE))
	return {
		width = width,
		height = math.floor(h * SHEET_HEIGHT_SHARE),
		full = false,
		across = width - 2 * TRANSCRIPT_PADDING,
		padding = TRANSCRIPT_PADDING,
		text_size = TEXT_SIZE_WIDE,
	}
end

-- The newest message that is the agent's own reply: it opens showing its
-- headings.
-- Only a reply the transcript shows counts: one it hides (a · answer, a
-- reply with no words yet) folded the shown reply above it shut while it
-- stood, so the end of the chat jumped at every such event.
local function newest_reply(c: any): any?
	for i = #c.messages, 1, -1 do
		local m = c.messages[i]
		if m.from ~= "owner" and not hidden(m) then
			return m
		end
	end
	return nil
end

-- A reply shows its first paragraph (level 0) or its headings too (1):
-- what the owner last chose, else 1 for the newest reply and 0 for the rest.
local function fold_level(m: any, newest: any?): number
	if m.fold and m.fold.level then
		return m.fold.level
	end
	return if m == newest then 1 else 0
end

-- A reply's bubble as last built, by its message (weak: a message trimmed
-- from the chat takes its bubble with it, and saved state never holds
-- one). The view is built again at every event, a keystroke or a tick of
-- the microphone's level, and rebuilding sixty-odd folded replies each
-- time cost more than anything else in it (🎯T1460): a reply is built
-- again only when what it is drawn from changes (drawn_from).
local drawn: { [any]: any } = setmetatable({}, { __mode = "k" }) :: any
-- The reply pictures' stamp the bubbles in drawn were built with
-- (replyimages.luau).
local pictures_drawn = 0
-- A reply that names places in the app (deeplink.luau) is drawn from what
-- they are now as well: a topic that came, went or was put away since, a
-- switch that was thrown. places(text) is its words with each link as it
-- would be drawn now, or nil for a reply that names none: kept with the
-- bubble, and a bubble whose places have changed is built again. (Only
-- such a reply pays for the check, and an address is read once a view.)
local has_places, deeplink = pcall(require, "deeplink")
local function places(text: string): string?
	if has_places and deeplink.has(text) then
		return deeplink.rewrite(text)
	end
	return nil
end

local function toggle_fold(key: number, block: string)
	local c = S.chat
	local m = find(key)
	if not c or not m then
		return
	end
	drawn[m] = nil
	m.fold = m.fold or { open = {} }
	if block == "" then
		m.fold.level = if fold_level(m, newest_reply(c)) >= 1 then 0 else 1
	else
		local name = "n" .. block
		m.fold.open[name] = if m.fold.open[name] then nil else true
	end
end

-- A message the pad sent for the owner (a tapped answer, from the topic
-- card or a notification: turn.from_pad) is not their speech, and they know
-- what they answered (owner, 2026-12-13: "I don't want to see my
-- answers"): the transcript does not show it. It is still a send of the
-- machine's like any other, held, retried and settled by the same rules;
-- only its drawing differs. One that did not get through is the
-- exception: never a silent loss, it shows as one line on the owner's
-- side that says so, and a tap sends it again as the same answer.
local function shown(m: any): boolean
	if m.from ~= "owner" or not turn.from_pad(m) then
		return true
	end
	return m.failed == true and m.name ~= nil and not m.id
end

local function failed_answer(m: any, L: any): any
	local c = S.chat
	local ans = m.answer
	local topic_id = if type(ans) == "table" and type(ans.topic) == "table" then ans.topic.id else m.topic
	local title = if type(ans) == "table" and type(ans.topic) == "table" then ans.topic.title else m.topic_title
	local name = topics.short_name(c, topic_id, title)
	local inset = math.max(BUBBLE_INSET, math.floor(L.across * OWNER_MARGIN_SHARE))
	return {
		type = "hstack",
		id = "chat.message." .. tostring(m.key),
		max_width = "infinity",
		frame_align = "trailing",
		padding = { 0, inset, 0, 0 },
		children = {
			{
				type = "button",
				id = RETRY_ACTION .. "." .. tostring(m.name),
				style = "plain",
				label = "Your answer didn't go; send it again",
				min_height = TOUCH_MIN,
				content = {
					type = "text",
					text = "Your answer" .. (if name then " to " .. name else "") .. " didn't go · ↻ Send again",
					color = "red",
					font = { size = NOTE_SIZE, weight = "semibold" },
				},
			},
		},
	}
end

-- The owner's own words, as typed. A web address in them is a link to
-- tap, unless the bubble is itself a button (held to edit, tapped to send
-- an edit again), where a tap is the bubble's.
-- Recognition confidence belongs to the draft and edit hints. It never
-- supplies markup to the transcript.
local function owner_text(text: string, pressable: boolean, color: string, size: number): any
	local linked = if pressable then nil else links.plain(text)
	return {
		type = "text",
		text = linked or text,
		markdown = if linked then true else nil,
		selectable = not pressable,
		color = color,
		font = { size = size },
	}
end

-- The addresses in the owner's own message, for the hold on one that is a
-- button (whose words are not tappable). Cheap for the many with none.
local function own_links(text: string): { string }
	if not string.find(text, "://", 1, true) and not string.find(text, ".md", 1, true) then
		return {}
	end
	return links.found(text)
end

-- A quote in a bubble of the owner's: white on the accent.
local OWN_QUOTE = { color = "white", bar = "#C9DBFF", shade = "#1D4FB8", opacity = 0.85 }

local function owner_words(text: string, pressable: boolean, color: string, size: number, room: number?, prefix: string?): { any }
	return markdown.quoted(text, function(piece: string)
		return owner_text(piece, pressable, color, size)
	end, { size = size, color = color, quote = OWN_QUOTE, inert = pressable, room = room, prefix = prefix })
end

-- The lines of a diff's spans that start with ">" drawn as quotes, the markers
-- taken off. Nil when there is no quote. A line's depth is what it now reads;
-- a line taken out whole has the depth it had.
local function quoted_spans(spans: { any }, size: number): any?
	local lines: { { any } } = { {} }
	for _, span in spans do
		for i, part in string.split(span.text, "\n") do
			if i > 1 then
				table.insert(lines, {})
			end
			if part ~= "" then
				local piece = table.clone(span)
				piece.text = part
				table.insert(lines[#lines], piece)
			end
		end
	end
	local groups: { any } = {}
	local fenced, any_quote = false, false
	for _, line in lines do
		local now, whole = "", ""
		for _, piece in line do
			whole ..= piece.text
			if not piece.strike then
				now ..= piece.text
			end
		end
		local words = if string.match(now, "%S") then now else whole
		local marks = if fenced then "" else string.match(words, "^[ \t]*>[> \t]*") or ""
		if marks == "" and string.match(words, "^%s*\96\96\96") then
			fenced = not fenced
		end
		local depth = select(2, string.gsub(marks, ">", ""))
		any_quote = any_quote or depth > 0
		if depth > 0 then
			local rest: { any } = {}
			local leading = true
			for _, piece in line do
				if leading then
					piece.text = (string.gsub(piece.text, "^[> \t]+", ""))
					leading = piece.text == ""
				end
				if piece.text ~= "" then
					table.insert(rest, piece)
				end
			end
			line = rest
		end
		local group = groups[#groups]
		if not group or group.depth ~= depth then
			group = { depth = depth, spans = {} }
			table.insert(groups, group)
		elseif #group.spans > 0 or depth > 0 then
			table.insert(group.spans, { text = "\n" })
		end
		table.move(line, 1, #line, #group.spans + 1, group.spans)
	end
	if not any_quote then
		return nil
	end
	local out: { any } = {}
	for _, group in groups do
		local text = ""
		for _, piece in group.spans do
			text ..= piece.text
		end
		-- (A blank line between two blocks is the space between them.)
		if string.match(text, "%S") then
			local node: any = { type = "text", spans = group.spans, selectable = true, font = { size = size } }
			if group.depth > 0 then
				node = markdown.quote_wrap(node, group.depth, nil)
			end
			table.insert(out, node)
		end
	end
	return { type = "vstack", align = "leading", frame_align = "leading", spacing = 8, children = out }
end

-- The word diff of an amended reply.
-- Use a bounded longest common subsequence of whitespace and word tokens.
-- Strip the common edges first so a small edit to a long reply stays cheap.
local function revision_text(before: string, after: string, color: string, size: number): any
	local function tokens(text: string): {string}
		local result = {}
		local pos = 1
		while pos <= #text do
			local first, last = string.find(text, "^%s+", pos)
			if not first then
				first, last = string.find(text, "^%S+", pos)
			end
			table.insert(result, string.sub(text, pos, last))
			pos = last + 1
		end
		return result
	end

	local old, new = tokens(before), tokens(after)
	local spans = {}
	local colors = { added = "#22804a", removed = "#c84242" }
	local kind: string? = nil
	local pieces: {string} = {}
	local function flush()
		if #pieces > 0 then
			table.insert(spans, { text = table.concat(pieces), color = if kind then colors[kind] else color, strike = kind == "removed" })
			table.clear(pieces)
		end
	end
	local function append(word: string, style: string?)
		if kind ~= style then
			local separate = kind == "removed" and style == "added" and pieces[#pieces]:match("%S$") and word:match("^%S")
			flush()
			if separate then
				table.insert(spans, { text = " ", color = color })
			end
			kind = style
		end
		table.insert(pieces, word)
	end

	local first, oldEnd, newEnd = 1, #old, #new
	while first <= oldEnd and first <= newEnd and old[first] == new[first] do
		append(old[first], nil)
		first += 1
	end
	while oldEnd >= first and newEnd >= first and old[oldEnd] == new[newEnd] do
		oldEnd -= 1
		newEnd -= 1
	end
	local maxDiffCells = 16384
	local cells = (oldEnd - first + 2) * (newEnd - first + 2)
	if oldEnd < first or newEnd < first or cells > maxDiffCells then
		for i = first, oldEnd do append(old[i], "removed") end
		for j = first, newEnd do append(new[j], "added") end
	else
		local lengths = {}
		lengths[oldEnd + 1] = table.create(newEnd - first + 2, 0)
		for i = oldEnd, first, -1 do
			local row = table.create(newEnd - first + 2, 0)
			lengths[i] = row
			for j = newEnd, first, -1 do
				local column = j - first + 1
				row[column] = if old[i] == new[j] then 1 + lengths[i + 1][column + 1] else math.max(lengths[i + 1][column], row[column + 1])
			end
		end
		local i, j = first, first
		while i <= oldEnd or j <= newEnd do
			if i > oldEnd then
				append(new[j], "added")
				j += 1
			elseif j > newEnd or (old[i] ~= new[j] and lengths[i + 1][j - first + 1] >= lengths[i][j - first + 2]) then
				append(old[i], "removed")
				i += 1
			elseif old[i] == new[j] then
				append(old[i], nil)
				i += 1
				j += 1
			else
				append(new[j], "added")
				j += 1
			end
		end
	end
	for j = newEnd + 1, #new do append(new[j], nil) end
	flush()
	return quoted_spans(spans, size) or { type = "text", text = after, spans = spans, selectable = true, font = { size = size } }
end

-- When a message was written, as shown behind it (clock.stamp), by the
-- message, so that a transcript does not read a time again for each one at
-- every frame of a reply being written. It is read again when the message
-- is edited to a new time or the day turns over.
local stamped: { [any]: { at: string, day: string, text: string? } } = setmetatable({}, { __mode = "k" }) :: any

local function when_of(m: any): string?
	local at = m.at
	if type(at) ~= "string" then
		return nil
	end
	local now = clock.wall()
	local day = clock.day(now)
	local kept = stamped[m]
	if kept and kept.at == at and kept.day == day then
		return kept.text
	end
	local text = clock.stamp(at, now)
	stamped[m] = { at = at, day = day, text = text }
	return text
end

-- The width of a reply's words, inside its bubble; nil when not known.
local function reply_room(across: number): number?
	if across <= 0 then
		return nil
	end
	return across - math.max(BUBBLE_INSET, math.floor(across * REPLY_MARGIN_SHARE)) - SCROLLBAR_GUTTER - 2 * BUBBLE_PADDING[2]
end

local function bubble(m: any, newest: any?, L: any): any
	local mine = m.from == "owner"
	if mine and turn.from_pad(m) then
		-- (Drawn only when it did not get through: shown.)
		return failed_answer(m, L)
	end
	-- A reply is drawn from its text, its fold and the layout alone (the
	-- owner's own messages also show the state of their sends and edits,
	-- and are few and short: they are built every time).
	local level = if mine then nil else fold_level(m, newest)
	-- (And its reaction, which changes with no change to its text.)
	local reaction = if not mine and m.from == "agent" then reactions.mark(m.id) else nil
	local reacted = if reaction then reaction.text else nil
	local showing = diff_shown[m.id] == true
	local was = if mine then nil else drawn[m]
	local when = when_of(m)
	if was and was.text == m.text and was.level == level and was.size == L.text_size
		and was.across == L.across and was.pending == m.pending and was.id == m.id and was.reacted == reacted
		and was.diff == showing and was.when == when and (was.places == nil or was.places == places(was.placed)) then
		return was.node
	end
	-- In a thread view, a message from neither the owner nor the
	-- thread's agent: another agent's report, a plugin's post.
	local other = m.from == "other"
	local size = L.text_size
	local color = if mine then "white" elseif other then "secondary" else "primary"
	local c = S.chat
	-- An edit of this message that has not reached the thread: the bubble
	-- shows what the owner made it, and that the thread does not have it.
	local edit = if mine and c.mirror then turn.edit_of(c, m) else nil
	-- (By the message's ref: the edit may have been opened by a bundle
	-- before this one, whose keys were its own.)
	local editing = mine and c.editing ~= nil and c.editing.ref ~= nil and (c.editing.ref == m.message_id or c.editing.ref == m.id or c.editing.ref == m.edit_ref)
	-- Held to edit or tapped to send an edit again:
	-- then it is a button, and its text is not the system's to select.
	local held = mine and turn.editable(c, m)
	local pressable = held or edit ~= nil
	-- The owner's own words are shown whole, as typed; a reply is
	-- Markdown, folded.
	local folding: any = if mine then nil else {
		level = level,
		open = if m.fold then m.fold.open else {},
		prefix = FOLD_ACTION .. "." .. tostring(m.key),
		size = size,
		color = color,
		room = L.reply_room,
	}
	-- The latest wording, drawn like any other message. An amended reply's
	-- word diff is there only while this pad's marker is open. (Never the
	-- owner's: a chat saved by an earlier bundle may still say theirs was
	-- edited.)
	local latest = if edit then edit.text else m.text
	local amended = not mine and m.edited == true
	-- A place the owner named in it (a link put in the message from the link
	-- menu) is a link to tap, so the words cannot be the bubble's button:
	-- they are drawn apart from it, as on a desktop, with Edit a target of
	-- its own. (An edit not yet sent keeps the whole bubble: its tap sends.)
	-- (Most have none, and every one of them is built at every view: one
	-- plain look for the mark.)
	local apart = false
	if pressable then
		apart = desktop() or (string.find(latest, "[[", 1, true) ~= nil and edit == nil and has_places and deeplink.rewrite(latest, true) ~= latest)
	end
	local content: { any } = if showing and amended and type(m.original) == "string"
		then { revision_text(m.original, latest, color, size) }
		elseif mine
		-- (Most have no quote, and every one of them is built at every view.)
		then if string.find(latest, ">", 1, true)
			then owner_words(latest, pressable and not apart, color, size, L.reply_room, "own." .. tostring(m.key))
			else { owner_text(latest, pressable and not apart, color, size) }
		else markdown.view(latest, folding)
	-- The images attached to it in T3 (the owner, 2026-12-24: "I'd like to
	-- be able to see it inside Jevons"), each tapped to see it whole.
	if type(m.attached) == "table" then
		if latest == "" then
			table.remove(content, #content)
		end
		for i, src in m.attached do
			table.insert(content, replyimages.node(src, "", "rimg.attached." .. tostring(m.key) .. "." .. tostring(i),
				{ room = L.reply_room, size = size, quiet = if mine then "white" else nil }))
		end
	end
	-- Assistant text stays selectable. The host reports a long press on it
	-- without consuming the selection; the rail is drawn beside the
	-- transcript, not by changing this bubble.
	if not mine and m.from == "agent" then
		reactions.stamp(content, m.id)
	end
	-- Over the owner's message: the topic it went under, and the device
	-- it came from when that is not this sheet.
	if mine and (m.topic_title or m.topic) then
		table.insert(content, 1, topics.caption(S.chat, m.topic_title or m.topic, if m.name then nil else m.device))
	elseif mine and m.device and not m.name then
		table.insert(content, 1, topics.caption(S.chat, nil, m.device))
	end
	-- Under the owner's words: how many images went with them.
	local images = if mine then tonumber(m.images) or 0 else 0
	if images > 0 then
		-- (Images with no words: no empty line for the words. An edit that
		-- gives them words shows those.)
		if latest == "" then
			table.remove(content, #content)
		end
		local pictures = if type(m.pictures) == "table" then m.pictures else {}
		if #pictures > 0 then
			-- The images themselves (the owner, 2026-12-18: "Did the image
			-- send? I can't see it on the message"), from the service's
			-- copy of each, on every device.
			local tiles: { any } = {}
			for i, ref in pictures do
				local pw, ph = picture_facts(crop.hash(ref))
				table.insert(tiles, {
					type = "drawing",
					on_tap = true,
					id = "chat.picture." .. tostring(m.key) .. "." .. tostring(i),
					label = "Image " .. tostring(i) .. " of " .. tostring(#pictures),
					width = SENT_THUMB,
					height = SENT_THUMB,
					corner = 8,
					clip = true,
					ops = crop.tile_ops(ref, SENT_THUMB, pw, ph),
				})
			end
			table.insert(content, { type = "scroll", id = "chat.images." .. tostring(m.key), axis = "horizontal", hide_indicators = true,
				height = SENT_THUMB, spacing = 6, children = tiles })
		else
			table.insert(content, {
				type = "text",
				id = "chat.images." .. tostring(m.key),
				text = if images == 1 then "1 image attached" else tostring(images) .. " images attached",
				color = "white",
				opacity = 0.8,
				font = { size = 13, weight = "bold" },
			})
		end
	end
	-- Where the owner's message is, from the rows (compose.delivery), said
	-- only while it is unsettled and has taken longer than normal traffic
	-- (cue_of). A settled one says nothing.
	local state: string?, check = nil, false
	if mine and not m.id and m.pending then
		state, check = cue_of(m, facts.now_ms())
	end
	local said_of: string? = if state then DELIVERY_LINE[state] else nil
	-- When the Mac knows why T3 has not taken it, or later messages have
	-- gone ahead, its words say so (waitingProblem, ownerwords.go).
	if state == "taken" and string.sub(m.waiting.problem or "", 1, #NOT_SENT_YET) == NOT_SENT_YET then
		said_of = m.waiting.problem
	end
	-- What became of the owner's last Check status on it.
	local tap: any = if mine and not m.id and m.pending then m.check else nil
	local asked: string? = nil
	if tap then
		check = m.name ~= nil
		if tap.answered == tap.asked then
			if tap.reason ~= "" then
				asked = "Checked " .. os.date("%H:%M", math.floor(tap.asked / 1000)) .. " · " .. tap.reason
			end
		elseif facts.now_ms() < tap.asked + CHECK_SILENT_MS then
			asked = "Checking…"
		else
			asked = "Checked " .. os.date("%H:%M", math.floor(tap.asked / 1000)) .. " · The Mac hasn't answered yet."
		end
	elseif mine and m.delivered_note then
		asked = "✓ Delivered"
	end
	if asked then
		table.insert(content, {
			type = "text",
			id = "chat.checked." .. tostring(m.key),
			text = asked,
			color = color,
			font = { size = EDIT_MARK_SIZE, weight = "semibold" },
		})
	end
	if said_of then
		table.insert(content, {
			type = "text",
			id = "chat.waiting." .. tostring(m.key),
			text = said_of,
			color = color,
			font = { size = EDIT_MARK_SIZE, weight = "semibold" },
		})
	end
	-- Sent, but the thread has gone a while, with no turn under way, without
	-- listing it: it stays, and says so.
	if mine and m.unconfirmed and not m.id then
		table.insert(content, {
			type = "text",
			id = "chat.unconfirmed." .. tostring(m.key),
			text = "Sent, but not in the conversation yet.",
			color = color,
			font = { size = EDIT_MARK_SIZE, weight = "semibold" },
		})
	end
	-- A message of the owner's that did not get through says why, and one tap
	-- sends it again (turn.luau, retry).
	if mine and m.failed and m.why and not m.id then
		table.insert(content, {
			type = "text",
			id = "chat.why." .. tostring(m.key),
			text = "Not sent: " .. m.why,
			color = color,
			font = { size = EDIT_MARK_SIZE, weight = "semibold" },
		})
	end
	-- An edit the thread does not have says so, and what a touch does about
	-- it. (One on its way is only dimmed.)
	if edit and edit.state ~= "sending" then
		table.insert(content, {
			type = "text",
			id = "chat.unsent_edit." .. tostring(m.key),
			text = if edit.state == "refused" then "edit not sent · hold to change it" else "edit not sent · tap to send again",
			color = color,
			font = { size = EDIT_MARK_SIZE, weight = "semibold" },
		})
	end
	if check and m.name ~= nil then
		table.insert(content, {
			type = "button",
			id = CHECK_ACTION .. "." .. tostring(m.name),
			style = "plain",
			label = "Check where this message is",
			min_height = TOUCH_MIN,
			content = { type = "text", text = "Check status", color = "white", font = { size = 15, weight = "semibold" } },
		})
	end
	if mine and m.failed and m.name ~= nil and not m.id then
		table.insert(content, {
			type = "button",
			id = RETRY_ACTION .. "." .. tostring(m.name),
			style = "plain",
			label = "Send this message again",
			min_height = TOUCH_MIN,
			content = { type = "text", text = "↻ Send again", color = "white", font = { size = 15, weight = "semibold" } },
		})
	end
	local unsent = m.failed or (edit ~= nil and edit.state ~= "sending")
	local body: any = {
		type = "vstack",
		align = "leading",
		spacing = 8,
		padding = BUBBLE_PADDING,
		background = if mine then (if unsent then UNSENT_BACKGROUND else "accent") elseif other then "secondary_background" else "background",
		corner = 14,
		border = if editing then EDITING_BORDER else nil,
		opacity = if edit ~= nil and edit.state == "sending" then 0.6 else 1,
		children = content,
	}
	local coloured = body
	if pressable and apart then
		-- Leave the words selectable. The actions that touch would put on
		-- the whole bubble have their own targets beside the text.
		local id = BUBBLE_ACTION .. "." .. tostring(m.key)
		local actions: { any } = {}
		if held then
			table.insert(actions, { type = "button", id = id .. LONG_PRESS, title = "Edit", style = "plain", color = "white",
				min_height = if desktop() then nil else TOUCH_MIN })
		end
		if #actions > 0 then
			table.insert(content, { type = "hstack", spacing = TOUCH_GAP, font = { size = 13, weight = "medium" }, children = actions })
		end
	elseif pressable then
		body = {
			type = "button",
			id = BUBBLE_ACTION .. "." .. tostring(m.key),
			style = "plain",
			label = if edit then "Your message; its edit is not sent" else "Your message; tap for Edit",
			on_long_press = held or #own_links(latest) > 0,
			content = body,
		}
		-- A tap on the owner's own message shows what can be done with it,
		-- under it. A long press opens Edit directly.
		if m.show_actions and held and not edit then
			local id = BUBBLE_ACTION .. "." .. tostring(m.key)
			local actions: { any } = {}
			if held then
				table.insert(actions, { type = "button", id = id .. EDIT_TAP, title = "Edit", style = "bordered", min_height = TOUCH_MIN })
			end
			body = { type = "vstack", align = "trailing", spacing = 6, children = { body, { type = "hstack", spacing = TOUCH_GAP, frame_align = "trailing", children = actions } } }
		end
	end
	-- An amended reply's marker sits under its words, inside the bubble,
	-- and is its own tap.
	if amended then
		table.insert(body.children, {
			type = "text",
			id = EDIT_DIFF .. "." .. tostring(m.key),
			text = "edited",
			on_tap = true,
			label = if showing then "Hide what changed" else "Show what changed",
			color = color,
			font = { size = EDIT_QUIET_SIZE, weight = "medium" },
		})
	end
	-- A reply's reaction sits on the bubble's bottom-right corner, half
	-- outside its edge (the owner, 19 Dec). The room for the overhang is
	-- under every reply that can take one, reacted or not, so a reaction
	-- changes no height and moves nothing on the screen (the owner, the
	-- same morning: a 👍 "jumped up several screens"). Laid out, not offset:
	-- a host clips what is drawn outside a view.
	if not mine and m.from == "agent" and reactions.reactable(m.id) then
		local children: { any } = { { type = "vstack", align = "leading", padding = { 0, 0, MARK_OVERHANG, 0 }, children = { body } } }
		if reaction then
			table.insert(children, {
				type = "vstack",
				padding = { 0, 0, 0, MARK_INSET },
				children = {
					{
						type = "vstack",
						padding = { 1, 6, 1, 6 },
						background = "background",
						corner = MARK_OVERHANG,
						border = MARK_BORDER,
						children = { reaction },
					},
				},
			})
		end
		body = { type = "zstack", align = "bottomTrailing", children = children }
	end
	-- The row runs the transcript's width and holds the bubble against
	-- its own side; padding on the other side is the room the bubble
	-- leaves. Padding, because both hosts honour it: a spacer beside the
	-- bubble gets half the row on the iPad, and Android ignores a
	-- numeric max_width.
	local share = if mine then OWNER_MARGIN_SHARE else REPLY_MARGIN_SHARE
	local inset = math.max(BUBBLE_INSET, math.floor(L.across * share))
	local row = {
		type = "hstack",
		id = "chat.message." .. tostring(m.key),
		max_width = "infinity",
		frame_align = if mine then "trailing" else "leading",
		padding = if mine then { 0, inset, 0, SCROLLBAR_GUTTER } else { 0, 0, 0, inset + SCROLLBAR_GUTTER },
		children = { body },
	}
	-- The time is under the bubble, at its right end, and the bubble slides
	-- off it when the transcript is dragged (pan_move). A bubble that lets
	-- the time show through (one still being sent) has none.
	local translucent = m.pending or m.failed or (edit ~= nil and edit.state == "sending")
	if when and not translucent then
		-- Both hosts must draw this the same way, so it asks for nothing they
		-- might read differently: the stack holds its children at the trailing
		-- edge (a per-child frame_align is read by Android as gravity and by
		-- iOS not at all), the time has a width of its own, and the node that
		-- carries the colour (not a button around it, which the host may leave
		-- wider) is never narrower than the time and its inset.
		body.pan_move = true
		coloured.min_width = TIME_REVEAL
		row.children = {
			{
				type = "zstack",
				align = "trailing",
				children = {
					{
						type = "text",
						id = "chat.time." .. tostring(m.key),
						text = when,
						align = "trailing",
						width = TIME_WIDTH,
						padding = { 0, 0, 0, TIME_INSET },
						color = "secondary",
						font = { size = TIME_SIZE },
					},
					body,
				},
			},
		}
	end
	-- (A reply shown as plain text because this build had no lines left to
	-- parse it with is built again, parsed, by a later one: markdown.luau.)
	if not mine and folding and not folding.unparsed then
		drawn[m] = { text = m.text, pictured = type(m.attached) == "table" or string.find(latest, "![", 1, true) ~= nil, level = level, size = L.text_size, across = L.across, pending = m.pending, id = m.id, reacted = reacted, diff = showing, when = when, node = row,
			places = places(latest), placed = latest }
		if has_icons then
			icons.keep(row)
		end
	end
	return row
end

-- Pale blue, which the maintainer's white bubbles sit on.
local DEFAULT_BACKGROUND = "#E6F0FB"

local function note(id: string, text: string, color: string): any
	return { type = "text", id = id, text = text, font = "caption", color = color, max_width = "infinity", frame_align = "center", align = "center" }
end

-- The node with this id inside a tree, looking in children and in a
-- button's content.
local function find_node(n: any, id: string): any?
	if type(n) ~= "table" then
		return nil
	end
	if n.id == id then
		return n
	end
	if type(n.children) == "table" then
		for _, child in n.children do
			local found = find_node(child, id)
			if found then
				return found
			end
		end
	end
	return find_node(n.content, id)
end

-- The status line has one permanent place: a slot above the
-- composer, always in the tree, so nothing moves when it appears, changes
-- or goes, and it is outside the scrolling transcript, so it is in view
-- wherever the transcript is scrolled. Voice's line (the
-- countdown, sending, speaking, a failure) takes it while the microphone or
-- speaker is active; then a failure of the chat's own (a message not sent,
-- the daemon out of reach); otherwise "Working…" while the agent is in a
-- turn; otherwise it is empty. A toast (S.show_toast: a link copied, a
-- link refused) takes it for its moment after voice's line, since the
-- When the chat replica stopped being live (uptime), or nil while it is.
local link_off_since: number? = nil

-- The quiet line under the Jevons heading while the pad is out of step with
-- the Mac, or nil (the UX audit, 2026-12-24): "Sync paused" when the link
-- is known to be down (with how many of this pad's messages the Mac has not
-- received), "Sync delayed" when the chat replica has not been live for
-- LINK_STALL_AFTER. It clears itself when the link does; it never moves a
-- message's receipt, which only a row does.
function M.sync_line(): string?
	-- (A brief blip says nothing: paused only once the Mac has been away
	-- longer than a restart takes, S.mac_away; delayed only after
	-- LINK_STALL_AFTER of a replica that is not live.)
	clock.due("chat.paused", if S.mac_unreachable and not S.mac_away() and S.mac_down_at
		then S.mac_down_at + S.MAC_AWAY_AFTER + 0.1 else nil)
	if S.mac_unreachable and S.mac_away() then
		local c = S.chat
		local outbox = 0
		if c and c.mirror then
			for _, m in c.messages or {} do
				if m.from == "owner" and not m.id and m.delivery == "here" then
					outbox += 1
				end
			end
		end
		return "Sync paused" .. (if outbox > 0 then " · " .. tostring(outbox) .. " in Outbox" else "")
	end
	local h: any = host
	local info = if h.chat_info then h.chat_info() else nil
	local now = clock.uptime()
	if info == nil or info.state == nil or info.state == "live" then
		link_off_since = nil
		clock.due("chat.link", nil)
		return nil
	end
	link_off_since = link_off_since or now
	local off_for = now - (link_off_since :: number)
	if off_for < LINK_STALL_AFTER then
		clock.due("chat.link", now + (LINK_STALL_AFTER - off_for) + 0.1)
		return nil
	end
	clock.due("chat.link", nil)
	return "Sync delayed"
end

-- chat covers the canvas the toast is drawn on. The line is a button
-- because voice's lines can be tapped (to cancel or stop).
local function status_slot(c: any, from_voice: any?): any
	local line = if from_voice then find_node(from_voice, "voiceStatus") else nil
	local spoken = line ~= nil and type(line.text) == "string" and line.text ~= ""
	-- A notice that reads as ready ("Paired as …") must not show while the
	-- field itself says it cannot take input. A failure still shows.
	local ready_notice = input_hold(c) ~= nil and S.toast ~= nil and not S.toast.error and M.pairing_notice(S.toast.text)
	local toast = if not spoken and S.toast and type(S.toast.text) == "string" and not ready_notice then S.toast else nil
	-- With history, the empty chat's connection help is out of sight.
	-- Keep the fault above the draft, even over a stale "Working…".
	local offline = S.mac_unreachable and #c.messages > 0
	local failure_text = if c.error then tostring(c.error) elseif c.read_error then tostring(c.read_error)
		elseif c.unkept and trim(c.draft or "") ~= "" then "This device could not save what you have written."
		elseif offline then "Mac unreachable."
		else nil
	local last = c.messages[#c.messages]
	local awaited = c.awaited == true and not c.running
		and last ~= nil and last.from == "owner" and not last.pending and not last.failed
	-- A request the service has not answered yet: on its way, not failed
	-- (turn.luau, retry_send). Said quietly, and only while it lasts.
	local slow = if next(c.slow or {}) ~= nil then "Sending… it goes when the service answers." else nil
	local text = if spoken then line.text elseif toast then toast.text elseif failure_text then failure_text elseif slow then slow elseif c.running then "Working…" elseif awaited then "Waiting for a reply…" else ""
	-- The slot keeps its height when it has nothing to say, on every device.
	-- It used to fold to nothing on a touch screen, so "Working…" coming and
	-- going at every turn of the Overseer's (most of them a · to a worker's
	-- report) shrank the transcript and grew it back: the end of the chat
	-- moved up and then down at every event (the owner, 18 Dec, on the Fold:
	-- "any time something happens, it seems to scroll back up a bit"). On
	-- the Mac the owner may be pointing at a bubble, which must not move
	-- either.
	local words: any = {
		type = "text",
		id = "voiceStatus",
		text = text,
		font = if spoken and line.font ~= nil then line.font else "caption",
		lines = if desktop() then 1 else 2,
		color = if spoken then (line.color or "secondary")
			elseif toast then (if toast.error then "red" else "secondary")
			elseif failure_text then "red"
			else "secondary",
		max_width = "infinity",
		align = "leading",
	}
	return {
		type = "vstack",
		id = "statusSlot",
		height = if desktop() then DESKTOP_STATUS_HEIGHT else STATUS_HEIGHT,
		max_width = "infinity",
		padding = { 0, 16 },
		-- A change of line cross-fades where the host allows.
		animate_key = text,
		children = {
			{
				type = "button",
				id = "voice.quiet",
				style = "plain",
				max_width = "infinity",
				frame_align = "leading",
				disabled = not spoken,
				content = words,
			},
		},
	}
end

-- A change of topic in the transcript (the owner, 2026-12-23): a faint line
-- with the new topic's name just under it, before the first message about
-- it. Nothing is stored: each of the owner's messages says what it is about
-- (transcript.luau, topic_id: the agent's correction, else the card it was
-- sent about), and a divider stands wherever that differs from the message
-- before it, so a correction moves or removes it. Messages whose topic is not
-- known (typed in T3, or a pad's own requests) and messages not shown (a
-- tapped answer) take no part. A topic the owner has chosen and not yet
-- written about shows its divider at once, below the last message, as the
-- topic of the next; closing it or choosing another before sending changes
-- it. One that opened by itself is not chosen and shows none. A return to no
-- topic is the line alone. The name sits on the right when the owner caused
-- the change (chose the card, tap or voice: it reads as something sent) and
-- on the left when the system did (the agent's correction to another topic):
-- m.topic_system, set only for a correction to another topic: a pad's own
-- row, and a card as sent (a pad sends one only when the owner chose it),
-- are the owner's.
local function topic_label(c: any, id: string, name: string?): string
	if id == "" then
		return ""
	end
	-- The name its chip has now, else the name it had when it was written.
	local given = if type(name) == "string" and name ~= "" then name else id
	local short = if topics.short_name ~= nil then topics.short_name(c, id, given) else nil
	return if type(short) == "string" and short ~= "" then short else given
end

-- The place at the transcript's end for the divider of the next message, and
-- the words that hold it open when there is none (a no-break space: a line
-- of text as tall as any other, with nothing to see).
local NEXT_SLOT = "chat.topicline.slot"
local NO_LABEL = utf8.char(0xA0)

-- The divider's own margin at each side, and the size of its label's font
-- (caption).
local DIVIDER_INSET = 24
local DIVIDER_TEXT = 12
-- A topic's name cut to the one line a divider has for it. Android wraps a
-- text whatever its `lines` says, so a long name made the divider, and the
-- place kept for it, a line taller. room: the line's width, 0 when unknown.
local fitted: { [string]: string } = {}
local fitted_count = 0
local function one_line(label: string, room: number): string
	if room <= 0 or label == "" or host.measure_text == nil then
		return label
	end
	local key = tostring(math.floor(room)) .. "|" .. label
	local known = fitted[key]
	if known then
		return known
	end
	local function fits(text: string): boolean
		local m = host.measure_text(text, { size = DIVIDER_TEXT })
		return type(m) ~= "table" or type(m.width) ~= "number" or m.width <= room
	end
	local out = label
	if not fits(label) then
		-- The most characters that fit with the mark that says there are more.
		local low, high = 0, utf8.len(label) or 0
		while low < high do
			local middle = math.ceil((low + high) / 2)
			if fits(string.sub(label, 1, (utf8.offset(label, middle + 1) or #label + 1) - 1) .. "…") then
				low = middle
			else
				high = middle - 1
			end
		end
		out = string.gsub(string.sub(label, 1, (utf8.offset(label, low + 1) or #label + 1) - 1), "%s+$", "") .. "…"
	end
	if fitted_count >= 200 then
		fitted, fitted_count = {}, 0
	end
	fitted[key] = out
	fitted_count += 1
	return out
end

local function topic_divider(key: string, label: string, by_owner: boolean): any
	local side = if by_owner then "trailing" else "leading"
	local children: { any } = { { type = "divider", opacity = 0.5 } }
	if label ~= "" then
		table.insert(children, {
			type = "text",
			id = key .. ".label",
			text = label,
			font = "caption",
			color = "secondary",
			opacity = 0.8,
			lines = 1,
			max_width = "infinity",
			frame_align = side,
			align = side,
		})
	end
	return { type = "vstack", id = key, spacing = 2, padding = { 6, DIVIDER_INSET, 0, DIVIDER_INSET }, max_width = "infinity", children = children }
end

-- The button that takes the owner back to the newest message while the
-- transcript is scrolled away from it: on the side of the hand that reaches
-- it, over the transcript's own corner, so nothing moves when it comes and
-- goes. A count on it says how many replies came while they were reading
-- above. Not there at the end, nor with no messages. Its slot is always in
-- the tree and keeps its place and frame, with only its contents coming and
-- going: a host then rebuilds the slot and nothing else, where a child
-- added to the transcript's frame rebuilt the transcript with it, and a
-- transcript that is rebuilt goes back to its end under the reader.
local TO_END_SIZE = 48
local TO_END_MARGIN = 12
-- It floats over the cards: a shadow lifts it, and the count on it, being
-- on top, floats higher (Android draws the higher of two siblings last).
local TO_END_ELEVATION = 6
local TO_END_RING = 2
local TO_END_BADGE_ELEVATION = 8
local function to_end_slot(c: any): any
	-- (The slot is as large as the transcript and holds the button in its own
	-- corner, said both ways: the iPad reads frame_align only on a node with a
	-- frame, and put a slot without one in the top corner; Android places a
	-- stack's child by the stack's align. Where there is no button it takes no
	-- touch.)
	local corner = if S.left_handed then "bottomLeading" else "bottomTrailing"
	local slot: any = {
		type = "zstack",
		id = "chat.toend.slot",
		align = corner,
		frame_align = corner,
		max_width = "infinity",
		max_height = "infinity",
		children = {},
	}
	if not away or #c.messages == 0 then
		return slot
	end
	local unread = 0
	local seen = away_key == nil
	for _, m in (if following then {} else c.messages) do
		if seen then
			if m.from == "agent" and shown(m) then
				unread += 1
			end
		elseif m.key == away_key then
			seen = true
		end
	end
	-- (A marker no longer among the shown messages counts none.)
	if not seen then
		unread = 0
	end
	-- The button is the circle itself: its own fill, corner and shadow, and
	-- its icon white on the accent (icons.resolve keeps a button's stated
	-- surface). A circle holding a button held a second, square surface
	-- over it, and the first showed round its edge as broken arcs.
	local pill: any = {
		type = "button",
		id = TO_END,
		icon = "chevron",
		label = if unread > 0 then "Scroll to the newest message (" .. tostring(unread) .. " new)" else "Scroll to the newest message",
		style = "borderless",
		tint = "#FFFFFF",
		width = TO_END_SIZE,
		height = TO_END_SIZE,
		corner = TO_END_SIZE / 2,
		background = "accent",
		shadow = { radius = TO_END_ELEVATION, y = 2 },
		-- A ring in the page's white, so it stands off a card of any colour: on
		-- the owner's own blue bubbles the circle was blue on blue.
		border = { color = "#FFFFFF", width = TO_END_RING },
	}
	local children: { any } = { pill }
	if unread > 0 then
		table.insert(children, {
			type = "zstack",
			frame_align = "topTrailing",
			min_width = PARK_BADGE,
			height = PARK_BADGE,
			corner = PARK_BADGE / 2,
			background = "red",
			shadow = { radius = TO_END_BADGE_ELEVATION, y = 2 },
			passthrough = true,
			children = {
				{ type = "text", id = "chat.toend.count", text = if unread > 9 then "9+" else tostring(unread), color = "#FFFFFF", font = { size = 11, weight = "bold" }, align = "center", frame_align = "center", padding = { 0, 4 } },
			},
		})
	end
	slot.children = { { type = "zstack", padding = { TO_END_MARGIN, TO_END_MARGIN }, children = children } }
	return slot
end

-- The transcript's rows, and the newest message among them (nil when there
-- is none) with its row's id.
local function transcript(c: any, L: any): ({ any }, any?, string?)
	local rows: { any } = {}
	if S.offline and S.mac_unreachable and #c.messages == 0 then
		table.insert(rows, note("chatOffline", S.offline, "secondary"))
		table.insert(rows, { type = "button", id = "chat.reconnect", title = "Retry", style = "bordered", frame_align = "center", max_width = "infinity" })
		if c.unpaired or c.opening then
			return rows
		end
	end
	if c.unpaired then
		table.insert(rows, note("chatUnpaired", "Pair this device to chat.", "secondary"))
		table.insert(rows, { type = "button", id = "chat.pair", title = "Pair this device…", style = "bordered", frame_align = "center", max_width = "infinity" })
		return rows
	end
	if c.opening then
		table.insert(rows, { type = "progress", id = "chatOpening", max_width = "infinity" })
	end
	if c.notice and not topics.pad_cards then
		local n = note("chatNotice", tostring(c.notice), "orange")
		n.agent_private = c.notice == c.private_notice
		table.insert(rows, n)
	end
	if c.warning and not topics.pad_cards then
		table.insert(rows, note("chatWarning", tostring(c.warning), "orange"))
	end
	local newest = newest_reply(c)
	local topic = ""
	local label_room = if L.across > 0 then L.across - 2 * DIVIDER_INSET else 0
	local final: any? = nil
	local named: any = nil -- made when a reply first names a card
	for _, m in c.messages do
		if shown(m) then
			final = m
			if m.from == "owner" and type(m.topic_id) == "string" and m.topic_id ~= topic then
				topic = m.topic_id
				table.insert(rows, topic_divider("chat.topicline." .. tostring(m.key or m.name or m.id), one_line(topic_label(c, topic, m.topic_name), label_room), not m.topic_system))
			end
			table.insert(rows, bubble(m, newest, L))
			if m.cards and c.mirror and topics.reply_cards ~= nil then
				named = named or topics.reply_index(c.messages)
				for _, node in topics.reply_cards(c, m, named, L.reply_room, L.across) do
					table.insert(rows, node)
				end
			end
		end
	end
	local last = c.messages[#c.messages]
	-- ("Working…" in a thread view lives in the status slot, not here.)
	if not c.mirror and last and last.from == "owner" and not last.pending and not last.failed then
		table.insert(rows, note("chatWaiting", "Waiting for a reply…", "secondary"))
	end
	-- The divider of a topic chosen and not yet written about has a place of
	-- its own, always there and always as tall: opening a card put a row
	-- here and took it away again when the card closed, and a transcript at
	-- its end went up and down by that row each time (the owner, 2026-12-25:
	-- "Why does opening a card change the vertical scroll position of the
	-- chat view slightly?"). Empty, it holds the same divider unseen, so it
	-- is as tall as the real one at any size of text, on every host.
	local next_topic = if topics.snapshot ~= nil then topics.snapshot(c) else nil
	local coming: any
	if type(next_topic) == "table" and next_topic.chosen == true and type(next_topic.id) == "string"
		and next_topic.id ~= "" and next_topic.id ~= topic then
		coming = topic_divider("chat.topicline.next", one_line(topic_label(c, next_topic.id, next_topic.name), label_room), true)
	else
		coming = topic_divider("chat.topicline.none", NO_LABEL, true)
		coming.opacity = 0
	end
	table.insert(rows, { type = "vstack", id = NEXT_SLOT, spacing = 0, max_width = "infinity", children = { coming } })
	return rows, final, if final then "chat.message." .. tostring(final.key) else nil
end

-- The attach button with the number of parked drafts on its top-right
-- corner (PARK_OVERHANG's note, above), or room for it when there is none.
-- A host clips what a view draws outside itself, so the room is laid out, not
-- offset: the stack is the box's size plus the overhang above and to the
-- right, the button on its bottom-left and the circle in its top-right
-- corner, which is exactly where the circle's centre falls on the arc. The
-- room is there with or without a number, so a number arriving moves nothing.
-- (No id on the stack: a container's id replaces its children's on the iPad.)
local function park_badge_over(plus: any, count: string?): any
	local children: { any } = { plus }
	if count then
		table.insert(children, {
			type = "zstack",
			frame_align = "topTrailing",
			min_width = PARK_BADGE,
			height = PARK_BADGE,
			corner = PARK_BADGE / 2,
			background = "accent",
			passthrough = true,
			children = {
				{ type = "text", id = "chat.attach.count", text = count, color = "#FFFFFF", font = { size = 11, weight = "bold" }, align = "center", frame_align = "center", padding = { 0, 4 } },
			},
		})
	end
	return {
		type = "zstack",
		align = "bottomLeading",
		width = PLUS_BOX + PARK_OVERHANG,
		height = PLUS_BOX + PARK_OVERHANG,
		children = children,
	}
end

-- Whether this host can attach an image from anywhere at all.
local function can_attach(): boolean
	return not (S.chat and S.chat.specialist)
		and (can("photo_library") or can("camera") or can("clipboard_peek") or can("view_capture") or can("recent_screenshot"))
end

-- What the attach row offers of the system's newest screenshot, from what
-- host.latest_screenshot answered and when the row last opened before now
-- (opened, or nil). See c.recent.
local function recent_offer(c: any, res: any, opened: number?): any?
	if type(res) ~= "table" then
		return nil
	end
	local access = res.access
	if access == "denied" or access == "blocked" or access == "partial" then
		-- (Partial: the owner let Jevons see only photos they chose, and a
		-- new screenshot is not one of them.)
		return { access = access }
	end
	local shot = res.screenshot
	if access ~= "granted" or type(shot) ~= "table" or type(shot.thumb) ~= "table" or type(shot.thumb.data) ~= "string" then
		return nil
	end
	local id = tostring(shot.id)
	if type(c.recent_taken) == "table" and c.recent_taken[id] then
		return nil
	end
	local age = tonumber(shot.age) or math.huge
	local taken = tonumber(shot.taken_at) or 0
	local fresh = age <= RECENT_SHOT_SECONDS or (opened ~= nil and taken > opened and age <= RECENT_SHOT_MAX_SECONDS)
	if not fresh then
		return nil
	end
	return { id = id, thumb = shot.thumb.data, width = tonumber(shot.thumb.width) or 1, height = tonumber(shot.thumb.height) or 1 }
end

-- Asks the host for the newest screenshot, to offer it first when the
-- owner has just taken one. c.opened_before is when the row opened before
-- this time (attach_opened).
local function look_for_screenshot(c: any)
	c.recent = nil
	local opened = c.opened_before
	if not can("recent_screenshot") or host.latest_screenshot == nil then
		return
	end
	host.latest_screenshot({ thumb_pixels = SHOT_THUMB_PIXELS }, function(res)
		if S.chat == c and c.attach_open then
			c.recent = recent_offer(c, res, opened)
		end
	end)
end

-- The offer of the newest screenshot, above the row of places to attach
-- from: its picture and one tap to add it, or how to let Jevons see it.
local function recent_row(c: any): any?
	local r = c.recent
	if not c.attach_open or type(r) ~= "table" then
		return nil
	end
	local words: string
	local children: { any } = {}
	if r.id then
		words = "Add the screenshot you just took"
		local w = math.max(1, math.floor(SHOT_THUMB * r.width / r.height + 0.5))
		table.insert(children, {
			type = "drawing",
			id = "chat.attach.recent.thumb." .. r.id,
			width = w,
			height = SHOT_THUMB,
			corner = 6,
			clip = true,
			ops = { { op = "image", x = 0, y = 0, w = w, h = SHOT_THUMB, fit = "fill", r = 6, data = r.thumb } },
		})
	elseif r.access == "denied" and not c.shot_asked then
		words = "Allow " .. S.app_name .. " to see your screenshots, to offer the one you just took"
	elseif r.access == "denied" then
		-- Asked, and the system does not ask twice: only Settings can change it.
		words = "Open Settings to allow screenshots, to offer the one you just took"
	else
		words = "Open Settings to allow all photos, to offer the screenshot you just took"
	end
	-- (Blue, as the other things that can be tapped are: this one asks to be
	-- allowed, and without that it looked like a note.)
	table.insert(children, { type = "text", text = words, color = if r.id then nil else "accent", font = { size = 16 }, align = "leading", max_width = "infinity" })
	return {
		type = "hstack",
		padding = { 4, 16 },
		max_width = "infinity",
		children = {
			{
				type = "button",
				id = "chat.attach.recent",
				style = "bordered",
				label = words,
				max_width = "infinity",
				min_height = TOUCH_MIN,
				content = { type = "hstack", spacing = 10, align = "center", padding = { 4, 4 }, children = children },
			},
		},
	}
end

-- The row of places to attach from, shown above the composer while the
-- attach button is on. Paste is there only while the clipboard holds an
-- image.
local function attach_row(c: any): any?
	if not c.attach_open then
		return nil
	end
	local choices: { any } = {}
	local function choice(id: string, title: string)
		-- (Its words are a text node, which wraps where a title would be cut.)
		table.insert(choices, { type = "button", id = id, label = title, style = "bordered", min_height = TOUCH_MIN, content = { type = "text", text = title, align = "center", padding = { 6, 14 } } })
	end
	if can("view_capture") then
		choice("chat.attach.screen", "Screenshot")
	end
	if can("photo_library") then
		choice("chat.attach.photos", "Photos")
	end
	if can("camera") then
		choice("chat.attach.camera", "Camera")
	end
	if clipboard_has_image() then
		choice("chat.attach.paste", "Paste")
	end
	-- Not a picture to attach: the camera left watching a screen (watch.luau,
	-- lent by jevons.luau as M.attach_choice).
	if M.attach_choice then
		local extra_id, extra_title = M.attach_choice()
		if extra_id and extra_title then
			choice(extra_id, extra_title)
		end
	end
	if #choices == 0 then
		-- (The menu opened for the parked drafts alone, on a host that
		-- can hand over no image.)
		return nil
	end
	-- (No id on the row: on the iPad a container's id replaces its
	-- children's, and the choices are what a test looks for.)
	return { type = "hstack", spacing = TOUCH_GAP, padding = { 4, 16 }, max_width = "infinity", frame_align = if S.left_handed then "trailing" else "leading", children = choices }
end

-- The staged images, above the composer: one small tile each, with a
-- cross to remove it. A tile shows the image once the daemon has it, a
-- spinner while it is on its way, and a warning if it did not get there
-- (a tap tries again).
local function staged_strip(c: any): any?
	local list = staged(c)
	if #list == 0 then
		return nil
	end
	local tiles: { any } = {}
	for _, item in list do
		local key = tostring(item.key)
		local face: any
		if item.state == "ready" and not can("drawing_images") then
			-- (A host that does not draw an image op in a drawing would leave
			-- it blank: the tile says what it is instead.)
			face = { type = "vstack", id = "chat.staged." .. key, width = THUMB, height = THUMB, background = "secondary_background", corner = 8, children = { { type = "spacer" }, { type = "text", text = "Image", font = "caption", frame_align = "center" }, { type = "spacer" } } }
		elseif item.state == "ready" then
			local pw, ph = picture_facts(item.handle)
			local ops = crop.tile_ops(item.ref, THUMB, pw, ph)
			local cropped = crop.parse(item.ref).crop ~= nil
			if cropped then
				table.move(crop.badge_ops(THUMB), 1, 2, #ops + 1, ops)
			end
			face = {
				type = "drawing",
				id = "chat.staged." .. key,
				label = if cropped then "Image, cropped. Tap to change the crop" else "Image. Tap to crop",
				on_tap = true,
				width = THUMB,
				height = THUMB,
				corner = 8,
				clip = true,
				ops = ops,
			}
		elseif item.state == "failed" then
			face = { type = "button", id = "chat.restage." .. key, icon = "warning", label = "Try attaching again", tint = "red", width = THUMB, height = THUMB, background = "secondary_background", corner = 8 }
		else
			-- (An id of its own: a host that updates a view in place by its id
			-- must see that this is not the image that replaces it.)
			face = { type = "vstack", id = "chat.staging." .. key, width = THUMB, height = THUMB, background = "secondary_background", corner = 8, children = { { type = "spacer" }, { type = "progress", frame_align = "center" }, { type = "spacer" } } }
		end
		table.insert(tiles, {
			type = "hstack",
			spacing = 0,
			align = "top",
			children = {
				face,
				{ type = "button", id = "chat.unstage." .. key, icon = "close", label = "Remove image", style = "plain", icon_size = 16, min_width = TOUCH_MIN, min_height = TOUCH_MIN },
			},
		})
	end
	return { type = "scroll", axis = "horizontal", hide_indicators = true, height = THUMB + 8, spacing = 2, padding = { 4, 16 }, max_width = "infinity", children = tiles }
end

-- What sits on the composer: the staged images, and the row of places to
-- attach from. One place that is always in the tree, as tall as what it
-- holds and no taller, so that an image arriving or the row opening is a
-- change inside it and never a rebuild of the sheet under the keyboard (a
-- scroll with an id is refilled and resized in place by every host).
local function attach_area(c: any): any
	local strip, recent, row = staged_strip(c), recent_row(c), attach_row(c)
	local children: { any } = {}
	local height = 0
	if strip then
		table.insert(children, strip)
		height += THUMB + 8
	end
	-- The parked drafts head the menu, above the places to attach from.
	if c.attach_open and c.mirror then
		local parked, parked_height = park.menu(c.thread_id, c.park_asked)
		if parked then
			table.insert(children, parked)
			height += parked_height
		end
	end
	if recent then
		table.insert(children, recent)
		height += math.max(SHOT_THUMB, TOUCH_MIN) + 16
	end
	if row then
		table.insert(children, row)
		height += TOUCH_MIN + 8
	end
	return { type = "scroll", id = "chatAttach", height = height, spacing = 0, max_width = "infinity", children = children }
end

-- The chat sheet while open.
function M.sheet(): any?
	local c = S.chat
	if not c then
		return nil
	end
	step(c)
	reactions.reconcile(c)
	if markdown.begin then
		markdown.begin()
	end
	replyimages.refresh()
	if replyimages.stamp() ~= pictures_drawn then
		-- A reply's picture came, changed or went: the replies that show
		-- one, named or attached, are drawn again (only then, not a check per reply per build).
		pictures_drawn = replyimages.stamp()
		for m, was in drawn do
			if was.pictured then
				drawn[m] = nil
			end
		end
	end
	topics.step(c)
	local hold = input_hold(c)
	local ready = hold == nil
	-- This sheet is being built to be shown: it is the one in front.
	turn.dispatch({ type = "present", visible = true, ready = ready })
	local L = layout()
	L.reply_room = reply_room(L.across)
	-- The close button, an X (icons.resolve gives an icon button its
	-- 44-point target), sits on the side of the hand that reaches it.
	local close_button = { type = "button", id = "chat.close", icon = "close", label = "Close", min_width = TOUCH_MIN, min_height = TOUCH_MIN }
	-- The speaker (voice.luau) sits just inside the X, which stays outermost;
	-- the other way round for a left-handed owner. Not in the maintainer chat.
	local speaker = if c.mirror and voice.speaker ~= nil then voice.speaker(ready) else nil
	local right: { any } = { close_button }
	local left: { any } = { close_button }
	if speaker then
		right = { speaker, close_button }
		left = { close_button, speaker }
	end
	-- The usage meter (usage.luau) sits beside the speaker, further in.
	-- The meter is an adornment: a fault in it is logged and the chat goes
	-- on without it.
	local meter: any? = nil
	if c.mirror then
		local ok, made = pcall(function(): any?
			usage.step()
			return usage.meter()
		end)
		if ok then
			meter = made
		elseif host.log then
			host.log("usage meter: " .. tostring(made))
		end
	end
	if meter then
		table.insert(right, 1, meter)
		table.insert(left, meter)
	end
	-- The Mac's status (machine.luau) sits further in still; a fault in it
	-- is logged and the chat goes on without it.
	if c.mirror then
		local ok, made = pcall(function(): any?
			machine.step()
			return machine.meter()
		end)
		if ok and made then
			table.insert(right, 1, made)
			table.insert(left, made)
		elseif not ok and host.log then
			host.log("mac status: " .. tostring(made))
		end
	end
	-- How far the draft has slid, in steps, while it is being parked (M.park).
	local slid: number? = if slide and slide.thread == c.thread_id then slide.step else nil
	local can_send_now = ready and (trim(c.draft or "") ~= "" or (#staged(c) > 0 and not c.editing))
		and (c.editing ~= nil or not uploading(c))
	local composer = {
		-- Keep the field alive as the edit bar and status rows come and go.
		-- A departing field can write its old draft back when it takes focus.
		id = COMPOSER,
		type = "hstack",
		spacing = TOUCH_GAP,
		align = if desktop() then "center" else "bottom",
		padding = { 10, 16 },
		-- A fast swipe across it: right sets the draft aside, left clears it
		-- (M.swiped). While the draft is being parked it slides out and fades.
		on_swipe = if c.mirror and ready and not c.editing then { dir = "both", min_dx = math.max(SWIPE_MIN_DX, SWIPE_MIN_SHARE * L.across), max_ms = SWIPE_MAX_MS, ratio = SWIPE_LEVEL } else nil,
		offset = if slid then { x = (slid / SLIDE_STEPS) * (if L.across > 0 then L.across + 2 * L.padding else 400) } else nil,
		opacity = if slid then 1 - 0.8 * slid / SLIDE_STEPS else nil,
		children = {
			{
				type = "text_field",
				id = "chat.draft",
				font = if desktop() then { size = TEXT_SIZE_PHONE } else nil,
				value = c.draft,
				-- Where the caret goes when the host writes the draft or builds the
				-- field: the end of the words being dictated (turn.selection). The
				-- host keeps no caret of its own across a rebuild.
				selection = turn.selection(c),
				placeholder = hold or "Message",
				multiline = true,
				lines = DRAFT_LINES,
				autocapitalize = true,
				autocorrect = true,
				-- The caret is the field's own (🎯T169): a tap puts it where the finger
				-- fell, and words the owner types go where it is. While words are
				-- dictated into the draft it is the dictation's (selection, below).
				-- The field's own events, on a host that has them: where the
				-- caret and the selection are ("chat.draft.selection"), which
				-- is where dictation goes (turn.luau).
				events = true,
				-- Images the keyboard offers (Gboard's chip for a new screenshot
				-- or a copied image) or the owner pastes arrive as
				-- "chat.draft.content", scaled by the host. The types are listed, with
				-- image/gif among them (a keyboard shows its GIF search for it); a GIF
				-- tapped there is a picture the owner put in the draft, and shows as a tile.
				accepts = if c.mirror and not c.specialist then KEYBOARD_IMAGES else nil,
				-- (Given back with the content: where it was put, chat.draft.content.)
				content_tag = if c.mirror and not c.specialist then c.thread_id else nil,
				content_max_pixels = if c.mirror then attach_options(ATTACH_PHOTO_PIXELS).max_pixels else nil,
				content_max_area = if c.mirror then attach_options(ATTACH_PHOTO_PIXELS).max_area else nil,
				disabled = not ready,
				max_width = "infinity",
			},
			{
				type = "button",
				id = "chat.send",
				icon = if c.editing then "done" else "send",
				label = if c.editing then "Save the edit" else "Send",
				style = "borderless",
				icon_size = 30,
				min_width = TOUCH_MIN,
				min_height = TOUCH_MIN,
				-- Dim while there is nothing to send, and while an image is still
				-- on its way to the daemon.
				-- (An edit of an earlier message is words only: what is staged for
				-- the message set aside neither enables nor holds it.)
				disabled = not can_send_now,
			},
		},
	}
	-- The microphone and whose turn it is (voice.luau), in a thread view
	-- on a host that can listen and speak on the device.
	local talk = if c.mirror then voice.button(ready) else nil
	if talk then
		table.insert(composer.children, 2, talk)
	end
	-- The attach button, at the start of the composer, in a thread view on
	-- a host that can hand over images.
	-- (Not while an earlier message is being edited: an edit is words only,
	-- and what was attached waits, set aside, with the message being written.)
	-- The same button opens the drafts set aside (park.luau): while any are
	-- parked it carries their number on its top-right corner, and is there
	-- on a host that can attach nothing.
	local parked_count = if c.mirror then park.count(c.thread_id) else 0
	if c.mirror and (can_attach() or parked_count > 0) and not c.editing then
		local plus: any = {
			type = "button",
			id = "chat.attach",
			icon = "plus",
			label = if parked_count == 0 then "Attach an image"
				elseif can_attach() then "Attach an image or bring back a parked draft (" .. tostring(parked_count) .. " parked)"
				else "Bring back a parked draft (" .. tostring(parked_count) .. " parked)",
			style = "borderless",
			icon_size = 26,
			min_width = TOUCH_MIN,
			min_height = TOUCH_MIN,
			tint = if c.attach_open then "accent" else "secondary",
			disabled = not ready,
		}
		-- The same room is kept round the button whether or not anything is
		-- parked, so the number's arriving moves nothing.
		plus = park_badge_over(plus, if parked_count > 0 then (if parked_count > 9 then "9+" else tostring(parked_count)) else nil)
		table.insert(composer.children, 1, plus)
	end
	-- Left-handed: the setting moves every button of the chat, not only the
	-- bar's. The composer is the mirror image of the right-handed one: the
	-- send button outermost on the left and the attach button on the far right.
	if S.left_handed then
		local mirrored: { any } = {}
		for i = #composer.children, 1, -1 do
			table.insert(mirrored, composer.children[i])
		end
		composer.children = mirrored
	end
	-- Top to bottom: the pinned topics, the transcript, whose turn it is
	-- to talk, the composer.
	local transcript_rows, final, final_row = transcript(c, L)
	-- (A host that does not know these keys would take a new value for a new
	-- sheet, and rebuild it under the keyboard at every message.)
	local tells_end = can("end_row")
	if tells_end then
		end_asked = end_asked or clock.uptime()
	end
	local places = can("scroll_place")
	if places and place_ask ~= nil then
		place_sent = true
	end
	table.insert(transcript_rows, 1, { type = "vstack", height = 1, children = {} })
	-- (The place kept for the next divider is room enough below the last message.)
	if transcript_rows[#transcript_rows].id ~= NEXT_SLOT then
		table.insert(transcript_rows, { type = "vstack", height = 1, children = {} })
	end
	-- The strip stays above the card. The card's scrim covers the transcript,
	-- not the chips: a chip is how the owner opens and switches a topic. The
	-- list of every topic, when open, is another copy of the strip, over both.
	local strip: { any }, topic_list: any? = {}, nil
	if c.mirror then
		strip, topic_list = topics.strip(c, if L.across > 0 then L.across + 2 * L.padding else 0)
	end
	-- (Drafts set aside are in the attach button's menu, not on this sheet.)
	if c.mirror then
		park.prune()
	end
	local column: { any } = {}
	local framed = reactions.frame({
		type = "scroll",
		id = TRANSCRIPT,
		anchor = "bottom",
		-- The host says when the end is left or reached, and scrolls to it,
		-- eased, when the token changes (TRANSCRIPT_END).
		on_end = true,
		to_end_token = to_end_token,
		-- The newest message: the end the host follows never takes its top off
		-- the top of the view, however tall it is or grows. The owner's own is
		-- followed even from part way down the one before it.
		end_row = if tells_end then final_row else nil,
		end_row_pulls = if tells_end and final then final.from == "owner" else nil,
		on_end_token = if tells_end then end_asked else nil,
		-- Where the reader stands, said once their scrolling settles; and the
		-- ask to put them back where they were (TRANSCRIPT_PLACE).
		on_place = if places then true else nil,
		place = if places then place_ask else nil,
		scroll_context = transcript_context(c),
		-- A clearly sideways drag to the left is reported as TRANSCRIPT's own
		-- action; the bubbles follow it by pan_x (and pan_move, on each bubble).
		on_pan = true,
		pan_x = pan_x,
		pan_ease = pan_ease,
		spacing = 10,
		-- Sideways only: a host that keeps a scroll view's own padding clear
		-- (Android's) stops its end short by that padding, so the newest
		-- message's last lines sat under the status line. The room above the
		-- first message and below the last is the pair of rows below.
		padding = { 0, L.padding },
		max_width = "infinity",
		max_height = "infinity",
		children = transcript_rows,
	}, L)
	-- Over the transcript's corner, so the composer and the status line stay
	-- clear of it and the rows do not move for it.
	table.insert(framed.children, to_end_slot(c))
	table.insert(column, framed)
	table.insert(column, { type = "divider" })
	-- What is said above the composer comes and goes while the owner types.
	-- Each kind has a place that is always in the tree, which a host refills
	-- where it stands: a line that rebuilt the sheet took the field off the
	-- keyboard, and a letter on its way from the keyboard was lost.
	local function place(id: string, children: { any })
		table.insert(column, { type = "vstack", id = id, animate_children = true, spacing = 0, max_width = "infinity", children = children })
	end
	local said: { any } = {}
	if not c.mirror then
		-- A failure or an interruption is on this sheet whatever it shows.
		table.insert(said, status_slot(c, nil))
	else
		local slot = status_slot(c, voice.status(c))
		if slot then
			table.insert(said, slot)
		end
		-- Words left out as another voice's (owner.luau), to put back.
		local others = voice.others(c)
		if others then
			table.insert(said, others)
		end
		-- After a call: hands-free offered back, for the owner to tap.
		local resume = if voice.after_call then voice.after_call() else nil
		if resume then
			table.insert(said, { type = "hstack", id = "callResume", align = "center", padding = { 4, 16 }, max_width = "infinity", children = { resume } })
		end
		-- What tidying changed in the draft (phrase.tidy), to take back.
		local tidied = voice.tidied(c)
		if tidied then
			table.insert(said, tidied)
		end
	end
	place("chatSaid", said)
	if c.mirror then
		-- What is attached to the message being written, and where to attach
		-- from, sit on the composer (empty while an earlier message is being
		-- edited: the area stays in the tree, as tall as nothing).
		table.insert(column, if c.editing then { type = "scroll", id = "chatAttach", height = 0, spacing = 0, max_width = "infinity", children = {} } else attach_area(c))
	end
	local about: { any } = {}
	if c.editing then
		-- The composer holds an earlier message: say so, and offer the way
		-- out. What was being written before comes back either way.
		local open = by_ref(c, c.editing.ref)
		local unsettled = open ~= nil and turn.edit_of(c, open) ~= nil
		local bar: { any } = {
			{ type = "text", id = "chatEditing", text = "Editing an earlier message", font = "caption", color = "secondary", lines = 1, max_width = "infinity", frame_align = "leading", align = "leading" },
		}
		if unsettled then
			-- Its last edit never reached the thread: that can be given up.
			table.insert(bar, { type = "button", id = "chat.edit.discard", title = "Discard edit", style = "bordered", role = "destructive", font = "caption", min_height = TOUCH_MIN })
		end
		table.insert(bar, { type = "button", id = "chat.edit.cancel", title = "Cancel", style = "bordered", font = "caption", min_height = TOUCH_MIN })
		if S.left_handed then
			-- The buttons on the side of the hand that reaches them.
			local turned: { any } = {}
			for i = #bar, 1, -1 do
				table.insert(turned, bar[i])
			end
			bar = turned
			turned[#turned].align, turned[#turned].frame_align = "trailing", "trailing"
		end
		table.insert(about, { type = "hstack", id = "chatEditBar", spacing = decide.GAP, align = "center", padding = { 4, 16, 0, 16 }, children = bar })
		-- Playing what the owner said, when this message was dictated here:
		-- on a row of its own, apart from the buttons that end the edit.
		local replay = if open then voice.doubts_row(c, turn.name_of(open), open.text) else nil
		if replay then
			table.insert(about, replay)
		end
	end
	if clear_asked(c) and not c.editing and trim(c.draft or "") ~= "" then
		-- Clearing the draft is asked first: the words cannot be brought back.
		-- The two answers sit apart, side by side, whole (decide.luau).
		table.insert(about, {
			type = "vstack", id = "chatClear", spacing = 8, padding = { 4, 16, 0, 16 }, max_width = "infinity",
			children = {
				{ type = "text", id = "chatClearAsk", text = "Clear this draft? It can’t be brought back.", font = { size = 15, weight = "medium" }, max_width = "infinity", frame_align = "leading", align = "leading" },
				decide.row({
					{ type = "button", id = "chat.clear.no", title = "Keep it", style = "bordered" },
					{ type = "button", id = "chat.clear.yes", title = "Clear it", style = "bordered", role = "destructive" },
				}),
			},
		})
	end
	if hold and ((c.draft or "") ~= "" or facts.problem()) then
		-- The hosts hide the placeholder, which says it, behind whatever the
		-- owner already typed: then it is said beside the field. So is what
		-- waiting will not mend, whose words a placeholder could cut short.
		table.insert(about, note("chat.hold", hold, "secondary"))
	end
	place("chatAbout", about)
	table.insert(column, composer)
	-- A reply that was left unparsed for this call's budget (markdown.luau)
	-- is parsed by the next: build the sheet again shortly.
	if markdown.deferred and markdown.deferred() and not c.redraw and host.invalidate then
		c.redraw = true
		host.after(REDRAW_DELAY, function()
			c.redraw = nil
			host.invalidate()
		end)
	end
	-- The usage charts, while the owner has them open, lie over the whole
	-- chat under its bar. The chat's tree is as it always was while they are
	-- shut.
	-- The topic card's scrim covers the transcript and nothing else.
	-- Everything below it (the status line, the attach tray, the edit bar
	-- with its Cancel and Discard, the composer) stays outside, live: one
	-- tap there is the owner's and also puts the card away when it starts a
	-- message. Nothing in the app drops an action because a card is up; the
	-- scrim is the only thing that covers, so only what lies under it is
	-- out of reach. The scrim's slot is always in the tree: its children are
	-- refilled in place, and the composer is not rebuilt.
	local body: any
	if c.mirror then
		local below: { any } = {}
		while #column > 1 do
			table.insert(below, 1, table.remove(column))
		end
		local scrim = if type(topics.scrim) == "function" then topics.scrim(if L.across > 0 then L.across + 2 * L.padding else 0) else nil
		local children: { any } = {}
		for _, node in strip do
			table.insert(children, node)
		end
		if c.specialist then
			table.insert(children, { type = "vstack", align = "leading", padding = { 4, L.padding }, children = {
				{ type = "text", text = c.specialist.title, font = { size = 16, weight = "bold" }, frame_align = "leading" },
				{ type = "text", text = c.specialist.model, font = { size = 13 }, frame_align = "leading" },
				{ type = "button", id = "chat.back_to_overseer", title = if c.overseer_unread then "●  Overseer" else "Overseer",
					label = if c.overseer_unread then "Back to Overseer, unread reply" else "Back to Overseer", min_height = 44 },
			} })
		end
		table.insert(children, {
			type = "zstack",
			id = "chat.stage",
			max_width = "infinity",
			max_height = "infinity",
			children = {
				{ type = "vstack", spacing = 0, max_width = "infinity", max_height = "infinity", children = column },
				{
					type = "vstack",
					id = "topics.scrim.slot",
					animate_children = true,
					max_width = "infinity",
					max_height = "infinity",
					disabled = scrim == nil,
					opacity = if scrim then 1 else 0,
					children = if scrim then { scrim } else {},
				},
			},
		})
		-- The open list of topics covers the bar and the chat under it, never
		-- the composer. Its slot is always in the tree, as the scrim's is.
		children = { {
			type = "zstack",
			id = "chat.upper",
			max_width = "infinity",
			max_height = "infinity",
			children = {
				{ type = "vstack", spacing = 0, max_width = "infinity", max_height = "infinity", children = children },
				{
					type = "vstack",
					id = "topics.list.slot",
					animate_children = true,
					max_width = "infinity",
					max_height = "infinity",
					disabled = topic_list == nil,
					opacity = if topic_list then 1 else 0,
					children = if topic_list then { topic_list } else {},
				},
			},
		} }
		for _, node in below do
			table.insert(children, node)
		end
		body = {
			type = "vstack",
			spacing = 0,
			background = DEFAULT_BACKGROUND,
			max_width = "infinity",
			max_height = "infinity",
			children = children,
		}
	else
		body = { type = "vstack", spacing = 0, background = DEFAULT_BACKGROUND, children = column }
	end
	local over: any? = nil
	-- The link menu lies over everything: it is what the owner just asked for.
	local menu = linkmenu.overlay()
	if menu then
		over = menu
	elseif c.mirror then
		local sheet_width = if L.across > 0 then L.across + 2 * L.padding else 0
		local ok, made = pcall(usage.overlay, sheet_width)
		if ok then
			over = made
		elseif host.log then
			host.log("usage charts: " .. tostring(made))
		end
		if not over then
			local made_ok, panel = pcall(machine.overlay, sheet_width)
			if made_ok then
				over = panel
			elseif host.log then
				host.log("mac status panel: " .. tostring(panel))
			end
		end
	end
	if over then
		body.max_width, body.max_height = "infinity", "infinity"
		body = { type = "zstack", max_width = "infinity", max_height = "infinity", children = { body, over } }
	end
	-- A tap while the field could not take input is focus, once it can.
	-- It is not a send: the draft stays until the owner sends it.
	if ready and focus_pending then
		local wanted = focus_wanted(c)
		focus_pending = nil
		if wanted and host.field then
			pcall(host.field, "chat.draft", { command = "focus" })
		end
	end
	return {
		id = "chat",
		can_send = can_send_now,
		-- Whether the menu's Send may be pressed: whenever the chat is ready,
		-- not only once a render has seen the text. A menu item that is made
		-- ready by the render after the keystroke swallowed a Send pressed
		-- soon after typing; the Send itself takes whatever the draft holds
		-- then, and says so when there is nothing to send (M.send).
		send_ready = ready,
		covered = over ~= nil,
		width = L.width,
		height = L.height,
		-- An Android host that knows the flag gives the sheet the whole
		-- screen, with no margin or rounded corners; others ignore it.
		full_bleed = if L.full then true else nil,
		node = {
			type = "navigation",
			title = if desktop() then (c.title or S.app_name) elseif c.mirror then (c.title or "Thread") else "Maintainer",
			leading = if S.left_handed then left else nil,
			trailing = if S.left_handed then nil else right,
			children = {
				body,
			},
		},
	}
end

-- The sheet the screen shows where the chat's would go: `over`, a sheet
-- that takes its place (the colour picker, the documents), or the chat's
-- own. One sheet shows at a time, and a chat that is not it is told so:
-- nothing listens, and the talk key is not held, under another sheet.
function M.present(over: any?): any?
	if over ~= nil then
		if S.chat then
			turn.dispatch({ type = "present", visible = false, ready = false })
		end
		return over
	end
	return M.sheet()
end

-- A sideways drag of the transcript: {dx = points the finger is left of
-- where it went down, phase = "began" | "moved" | "ended"}.
function M.pan(value: any)
	if type(value) ~= "table" then
		return
	end
	if value.phase == "ended" then
		pan_x, pan_ease = 0, true
	else
		pan_x, pan_ease = math.clamp(tonumber(value.dx) or 0, 0, TIME_REVEAL), false
	end
end

-- Where the owner is in the transcript: {at_end = the bottom is in view,
-- following = the next message will be scrolled to}; a host that says only
-- at_end follows exactly there. When following stops the newest message is
-- noted, so the button can say what came after.
function M.transcript_end(value: any)
	if type(value) ~= "table" then
		return
	end
	local at_end = value.at_end == true or value.at_end == 1
	local follows = if value.following == nil then at_end else value.following == true or value.following == 1
	if at_end == not away and follows == following then
		return
	end
	local c = S.chat
	if follows then
		away_key = nil
	elseif following and c then
		local last = c.messages[#c.messages]
		away_key = if last then last.key else nil
	end
	away, following = not at_end, follows
	host.invalidate()
end

-- Whether the transcript's end is in view, as the host last said.
function M.at_end(): boolean
	return not away
end

-- Where the reader stands in the transcript, as the host says once their
-- scrolling has settled: {row, offset} or {at_end = true} (TRANSCRIPT_PLACE).
-- Anything it says after an ask has gone out answers the ask.
function M.transcript_place(value: any)
	if type(value) ~= "table" or (value.conversation ~= nil and value.conversation ~= transcript_context(S.chat)) then
		return
	end
	if value.at_end == true or value.at_end == 1 then
		place = { at_end = true }
	elseif type(value.row) == "string" and value.row ~= "" then
		place = { row = value.row, offset = math.round(tonumber(value.offset) or 0) }
	else
		return
	end
	if place_ask ~= nil and place_sent then
		place_ask, place_sent = nil, false
		host.invalidate()
	end
end

-- A host builds the transcript afresh, at its end, when what surrounds it
-- changes: another sheet in the chat's place (Settings), the driving screen, a
-- card over it. Nothing but the owner's own act takes a reader away from what
-- they were reading to the end, so the one that comes back is asked to put
-- them where they were. now is "" or "over" (drawn) or "gone".
function M.transcript_shape(now: string)
	if now == shape then
		return
	end
	shape = now
	if now == "gone" or place == nil or place.at_end or not can("scroll_place") then
		return
	end
	place_ask = { row = place.row, offset = place.offset, token = facts.now_ms() }
	place_sent = false
end

-- What a message is known by from one start of the app to the next: the
-- thread's own id for it, else the name this pad gave it. (Its key, which
-- its row is named by, is only this bundle's.)
local function lasting_id(m: any): string?
	if type(m.id) == "string" and m.id ~= "" then
		return m.id
	elseif type(m.name) == "string" and m.name ~= "" then
		return m.name
	end
	return nil
end

-- The messages that have a row, and for each whether a topic line is drawn
-- above it (transcript, below).
local function rows_of(c: any): ({ any }, { [any]: boolean })
	local list: { any } = {}
	local lined: { [any]: boolean } = {}
	local topic = ""
	for _, m in c.messages do
		if shown(m) then
			if m.from == "owner" and type(m.topic_id) == "string" and m.topic_id ~= topic then
				topic = m.topic_id
				lined[m] = true
			end
			table.insert(list, m)
		end
	end
	return list, lined
end

local function quoted(s: string): string
	return '"' .. string.gsub(string.gsub(s, "\\", "\\\\"), '"', '\\"') .. '"'
end

-- The place as it is kept: the thread, the message at the top of the view by
-- its lasting id, its position in the thread (to find the nearest when it is
-- gone), how far its top is below the view's top in points (negative part way
-- down it), and line where the row is the topic line above that message.
--
-- A row that is no message's stands for the message beside it, at its top:
-- one after the messages (the next topic's line, "Waiting for a reply…") for
-- the newest, and one before them (a note, the blank row at the top of the
-- transcript, which a host may say when the reader is at its very top) for
-- the oldest.
local AFTER_MESSAGES = { [NEXT_SLOT] = true, [TOPIC_ROW .. "next"] = true, chatWaiting = true }
local function kept_place(c: any, at: any): string?
	if type(c.thread_id) ~= "string" then
		return nil
	end
	local line = string.sub(at.row, 1, #TOPIC_ROW) == TOPIC_ROW and not AFTER_MESSAGES[at.row]
	local key = if line then string.sub(at.row, #TOPIC_ROW + 1)
		elseif string.sub(at.row, 1, #MESSAGE_ROW) == MESSAGE_ROW then string.sub(at.row, #MESSAGE_ROW + 1)
		else nil
	if key == nil then
		local list = rows_of(c)
		local beside = if AFTER_MESSAGES[at.row] then list[#list] else list[1]
		if beside == nil then
			return nil
		end
		key, at = tostring(beside.key), { offset = 0 }
	end
	for i = #c.messages, 1, -1 do
		local m = c.messages[i]
		if tostring(m.key) == key then
			local id = lasting_id(m)
			if id == nil then
				return nil
			end
			local parts = { '"thread":' .. quoted(c.thread_id), '"message":' .. quoted(id) }
			if type(m.position) == "number" then
				table.insert(parts, '"position":' .. tostring(m.position))
			end
			table.insert(parts, '"offset":' .. tostring(at.offset))
			if line then
				table.insert(parts, '"line":true')
			end
			return "{" .. table.concat(parts, ",") .. "}"
		end
	end
	return nil
end

-- The "scroll" fact (viewstate.luau): "" where the transcript follows its
-- end, else kept_place's words. nil where it cannot be said now (no
-- conversation, a host that has not said, a row that is no message's): what
-- is kept then stands.
function M.place_fact(): string?
	local c = S.chat
	if not c or not c.mirror or place == nil then
		return nil
	end
	if place.at_end then
		return ""
	end
	-- (Worked out once for each thing the host says, not at every event.)
	if place.thread ~= c.thread_id then
		place.thread, place.fact = c.thread_id, kept_place(c, place)
	end
	return place.fact
end

-- Puts the reader back at a kept place (place_fact's words) by asking the
-- host for it. Whether it is settled: false while it cannot be told yet (the
-- conversation's rows have not been read, or a host that kept its transcript
-- through a new bundle has not said where the reader is).
--
-- A message that is gone (the transcript shows only its newest
-- transcript.SHOWN) gives way to the nearest one that is shown, by position
-- in the thread, and the owner is told: never a silent jump.
function M.place_restore(kept: string): boolean
	if not can("scroll_place") then
		return true
	end
	local c = S.chat
	if not c or not c.mirror or c.thread_id == nil or c.q == nil then
		return false
	end
	local want = json.decode(kept)
	if type(want) ~= "table" or want.thread ~= c.thread_id or type(want.message) ~= "string" then
		-- Another conversation's, or not a place at all.
		return true
	end
	if took_over and place == nil then
		return false
	end
	if place ~= nil and not place.at_end then
		-- The host kept the transcript through the new bundle, or the reader
		-- has scrolled since: where they are now is the place.
		return true
	end
	local list, lined = rows_of(c)
	if #list == 0 then
		return false
	end
	local found: any = nil
	for _, m in list do
		if m.id == want.message or m.name == want.message then
			found = m
			break
		end
	end
	local exact = found ~= nil
	if not found then
		local position = tonumber(want.position)
		local gap = math.huge
		for _, m in list do
			if position ~= nil and type(m.position) == "number" and math.abs(m.position - position) <= gap then
				found, gap = m, math.abs(m.position - position)
			end
		end
		-- (One with no position was this pad's own, still on its way: the end.)
		found = found or list[#list]
	end
	local on_line = exact and want.line == true and lined[found] == true
	place_ask = {
		row = (if on_line then TOPIC_ROW else MESSAGE_ROW) .. tostring(found.key),
		offset = if exact and (on_line or want.line ~= true) then math.round(tonumber(want.offset) or 0) else 0,
		-- (Never one a host has carried out: a bundle counts from nothing.)
		token = facts.now_ms(),
	}
	place_sent = false
	if host.log then
		host.log("scroll: back to " .. (if exact then "" else "the nearest to ") .. want.message .. " (" .. place_ask.row .. ", " .. tostring(place_ask.offset) .. ")")
	end
	if not exact and S.show_toast then
		-- (Longer than a toast's usual 2.5 s: it comes as the app does, when
		-- the owner may still be looking for where they are.)
		S.show_toast("The message you were reading is no longer shown. This is the nearest one.", false, PLACE_NOTICE_SECONDS)
	end
	host.invalidate()
	return true
end

-- The card that is selected, as a parked draft remembers it.
local function selected_card(c: any): (string, string)
	local snap = if type(topics.snapshot) == "function" then topics.snapshot(c) else nil
	if type(snap) == "table" and type(snap.id) == "string" then
		return snap.id, tostring(snap.name or snap.title or "")
	end
	return "", ""
end

-- Whether the draft can be parked or cleared now: words in a message box
-- of a conversation that is not holding an earlier message to edit.
function M.parkable(): boolean
	local c = S.chat
	return c ~= nil and c.mirror == true and not c.editing and trim(c.draft or "") ~= "" and input_hold(c) == nil
end

-- Sets the draft aside: it slides out, and its words are parked (turn.luau,
-- park.luau). Nothing is done for an empty draft, an earlier message being
-- edited, or a draft already on its way out. Whether it began.
function M.park(): boolean
	local c = S.chat
	if not c or slide ~= nil or not M.parkable() then
		return false
	end
	c.clear_asked = nil
	local thread = c.thread_id
	local step = 0
	local about, about_name = selected_card(c)
	slide = { step = 0, thread = thread }
	local function advance()
		local now = S.chat
		if not now or now.thread_id ~= thread or slide == nil then
			slide = nil
			return
		end
		step += 1
		if step <= SLIDE_STEPS then
			slide = { step = step, thread = thread }
			host.invalidate()
			host.after(SLIDE_STEP_SECONDS, advance)
			return
		end
		slide = nil
		local parked = turn.dispatch({ type = "park", about = about, about_name = about_name })
		if parked == true then
			S.show_toast("Draft parked")
		else
			S.show_toast("Couldn’t park the draft. It’s still here.", true)
		end
		host.invalidate()
	end
	advance()
	return true
end

-- Asks whether to clear the draft: the question comes up above the box. It
-- is about this conversation's draft as it is now (origin), and no other.
function M.ask_clear(): boolean
	local c = S.chat
	if not c or not M.parkable() then
		return false
	end
	c.clear_asked = origin(c, true)
	host.invalidate()
	return true
end

-- A parked draft comes back to the box, and its card is selected again when
-- it is still there. The words in the box, if any, are parked in its place.
function M.unpark(id: string): boolean
	local c = S.chat
	if not c or input_hold(c) ~= nil then
		return false
	end
	local about, about_name = selected_card(c)
	c.clear_asked = nil
	local back = turn.dispatch({ type = "unpark", id = id, about = about, about_name = about_name })
	if type(back) ~= "table" then
		return false
	end
	if back.about ~= "" and back.about ~= about then
		pcall(topics.action, "topics.pick." .. back.about, nil)
	end
	host.invalidate()
	return true
end

-- A fast swipe across the message box: {dir = "left" | "right", dx, dy, ms}.
function M.swiped(value: any)
	if type(value) ~= "table" then
		return
	end
	if value.dir == "right" then
		M.park()
	elseif value.dir == "left" then
		M.ask_clear()
	end
end

-- A widget fired; true when it was one of this module's.
function M.action(id: string, value: any): boolean
	if id == SWIPED then
		M.swiped(value)
		return true
	elseif string.sub(id, 1, #PARK_RESTORE) == PARK_RESTORE then
		if M.unpark(string.sub(id, #PARK_RESTORE + 1)) and S.chat then
			-- It is in the box: the menu has done its work.
			S.chat.attach_open, S.chat.recent, S.chat.park_asked = nil, nil, nil
			host.invalidate()
		end
		return true
	elseif string.sub(id, 1, #PARK_ASK) == PARK_ASK then
		local c, parked = S.chat, string.sub(id, #PARK_ASK + 1)
		if c and c.attach_open and park.find(c.thread_id, parked) then
			c.park_asked = { id = parked, from = origin(c), control_id = host.request_id() }
			host.invalidate()
		end
		return true
	elseif string.sub(id, 1, #PARK_DROP_YES) == PARK_DROP_YES or string.sub(id, 1, #PARK_DROP_NO) == PARK_DROP_NO then
		local c = S.chat
		local asked = c and c.park_asked
		local yes = string.sub(id, 1, #PARK_DROP_YES) == PARK_DROP_YES
		local prefix = if yes then PARK_DROP_YES else PARK_DROP_NO
		if c and c.attach_open and asked and still(c, asked.from) and id == prefix .. asked.control_id then
			c.park_asked = nil
			local gone = if yes then park.find(c.thread_id, asked.id) else nil
			if gone and park.release(gone) then
				S.show_toast("Parked draft thrown away")
			end
			if park.count(c.thread_id) == 0 and not can_attach() then
				-- Nothing left to open the menu for.
				c.attach_open, c.recent = nil, nil
			end
			host.invalidate()
		end
		return true
	elseif id == "chat.park" then
		M.park()
		return true
	elseif id == "chat.clear" then
		M.ask_clear()
		return true
	elseif id == "chat.clear.no" then
		viewstate.replaced("composer_clear_question")
		if S.chat then
			S.chat.clear_asked = nil
			host.invalidate()
		end
		return true
	elseif id == "chat.clear.yes" then
		local c = S.chat
		-- (Yes is taken only for the draft the question was about.)
		if c and clear_asked(c) then
			c.clear_asked = nil
			if turn.dispatch({ type = "clear_draft" }) == true then
				S.show_toast("Draft cleared")
			end
			host.invalidate()
		end
		return true
	end
	-- The host reports the tap even while the field is disabled. Remember
	-- it, then let voice take a dictation turn over. That path does not send.
	if id == "chat.draft.tap" and S.chat and input_hold(S.chat) then
		local c = S.chat
		focus_pending = { thread = c.thread_id, editor = focus_editor(c) }
	end
	if id == QUOTE_ACTION then
		-- The quote button under the emoji rail: the reply, or the words selected
		-- in it, go in the draft as a quote on lines of their own, and the caret
		-- waits on a fresh line after it for the owner's answer.
		local words = reactions.quote()
		if words and S.chat then
			turn.dispatch({ type = "insert", text = quote_lines(words), lines = true, why = "the owner quoted a reply" })
			if type(host.field) == "function" then
				pcall(host.field, "chat.draft", { command = "focus" })
			end
		end
		host.invalidate()
		return true
	end
	if reactions.action(id, value) then
		return true
	end
	reactions.note_action(id)
	if crop_action(id, value) then
		return true
	end
	-- A picture in a reply, opened whole.
	if string.sub(id, 1, 5) == "rimg." then
		local t = replyimages.tapped(id)
		local pic = if t then replyimages.whole(t.src, t.alt) else nil
		if pic and crop.open_data(pic) then
			look_from = if S.chat then origin(S.chat) else nil
		else
			S.show_toast("This image can’t be opened here")
		end
		return true
	end
	if id == "chat.open" then
		if S.chat then
			M.close()
		else
			M.open()
		end
	elseif id == TRANSCRIPT then
		-- The owner is dragging the transcript sideways. The bubbles slide
		-- left with the finger, as far as the time behind them is wide, and
		-- spring back when it lifts. Nothing is kept: this is how the
		-- screen looks while the finger is down.
		M.pan(value)
	elseif id == TRANSCRIPT_END then
		M.transcript_end(value)
	elseif id == TRANSCRIPT_PLACE then
		M.transcript_place(value)
	elseif id == TO_END then
		-- Back to the newest message. The button goes when the host says the
		-- end is reached; the token is the ask.
		-- (The clock, so it is never a number this host has seen from another bundle.)
		to_end_token = math.max(facts.now_ms(), (to_end_token or 0) + 1)
		host.invalidate()
	elseif id == "chat.draft" then
		-- An edit makes the draft the owner's at once, whatever voice is
		-- doing: nothing sends it but the owner (turn.luau).
		if S.chat then
			-- (Words typed over the question about clearing them take it back.)
			S.chat.clear_asked = nil
		end
		turn.dispatch({ type = "edit", text = tostring(value or "") })
	elseif id == "chat.draft.selection" then
		-- Where the owner put the caret, or what they selected.
		if type(value) == "table" then
			viewstate.replaced("composer_range")
			turn.dispatch({ type = "selection", start = value.start, finish = value["end"], unit = value.unit })
		end
	elseif id == "chat.send" or id == "chat.draft.submit" then
		M.send()
	elseif string.sub(id, 1, #CHECK_ACTION + 1) == CHECK_ACTION .. "." then
		local name = string.sub(id, #CHECK_ACTION + 2)
		if host.log then
			host.log("check status: asked")
		end
		if not compose.check(name, facts.now_ms()) and host.log then
			host.log("check status: could not be kept")
		end
		M.changed()
	elseif string.sub(id, 1, #RETRY_ACTION + 1) == RETRY_ACTION .. "." then
		-- A message that was not sent, sent again by its own name.
		turn.dispatch({ type = "retry", name = string.sub(id, #RETRY_ACTION + 2) })
	elseif id == "chat.edit.cancel" or id == "chat.edit.discard" then
		turn.dispatch({ type = "edit_cancel", discard = id == "chat.edit.discard" })
	elseif string.sub(id, 1, #EDIT_DIFF + 1) == EDIT_DIFF .. "." then
		local key = tonumber(string.sub(id, #EDIT_DIFF + 2))
		local m = if key ~= nil then find(key) else nil
		if m ~= nil and type(m.id) == "string" and m.from ~= "owner" and m.edited then
			if diff_thread ~= S.chat.thread_id then
				table.clear(diff_shown)
				diff_thread = S.chat.thread_id
			end
			diff_shown[m.id] = if diff_shown[m.id] then nil else true
			diff_value = nil
			viewstate.replaced("reply_diffs")
		end
	elseif string.sub(id, 1, #BUBBLE_ACTION + 1) == BUBBLE_ACTION .. "." then
		local rest = string.sub(id, #BUBBLE_ACTION + 2)
		local long = string.sub(rest, -#LONG_PRESS) == LONG_PRESS
		local edit_tap = string.sub(rest, -#EDIT_TAP) == EDIT_TAP
		local suffix = if long then #LONG_PRESS elseif edit_tap then #EDIT_TAP else 0
		local m = find(tonumber(string.sub(rest, 1, #rest - suffix)) or -1)
		local c = S.chat
		if not m or not c then
			return true
		end
		-- A hold on a message with an address offers the address; Edit is
		-- still on the tap. A message with none opens Edit as before.
		local urls = if long then own_links(((turn.edit_of(c, m) or m) :: any).text) else {}
		if #urls > 0 then
			m.show_actions = nil
			linkmenu.open(urls)
		elseif long or edit_tap then
			m.show_actions = nil
			turn.dispatch({ type = "edit_begin", key = m.key })
		else
			if not turn.edit_of(c, m) then
				-- A tap on one's own message: what can be done with it.
				m.show_actions = if m.show_actions then nil else true
			end
		end
	elseif id == "chat.attach" then
		viewstate.replaced("composer_tray")
		if S.chat then
			S.chat.attach_open = if S.chat.attach_open then nil else true
			if S.chat.attach_open then
				S.chat.opened_before = attach_opened_at
				attach_opened_at = clock.wall()
				look_for_screenshot(S.chat)
			else
				S.chat.recent, S.chat.park_asked = nil, nil
			end
		end
	elseif id == "chat.attach.screen" then
		-- This screen as it is, without the row that was tapped: the row goes
		-- first, and the picture is taken once a frame without it is showing.
		local c = S.chat
		if c and c.mirror then
			c.attach_open, c.recent = nil, nil
			if MAX_STAGED - #staged(c) <= 0 then
				c.error = "A message carries at most " .. tostring(MAX_STAGED) .. " images."
			else
				local from = origin(c)
				local function capture()
					host.capture_view({ max_pixels = ATTACH_SCREEN_PIXELS }, function(res)
						take_images(c, res, "the screen", from)
					end)
				end
				if host.next_frame then
					-- (Two frames: the first may still be the one drawn before the
					-- row was put away.)
					host.next_frame(function()
						host.next_frame(capture)
					end)
				else
					host.after(REDRAW_DELAY * 4, capture)
				end
			end
		end
	elseif id == "chat.attach.recent" then
		local c = S.chat
		local r = c and c.recent
		if c and c.mirror and type(r) == "table" then
			if r.id then
				c.attach_open, c.recent = nil, nil
				if MAX_STAGED - #staged(c) <= 0 then
					c.error = "A message carries at most " .. tostring(MAX_STAGED) .. " images."
				else
					c.recent_taken = c.recent_taken or {}
					c.recent_taken[r.id] = true
					local from = origin(c)
					host.read_screenshot(r.id, { max_pixels = ATTACH_SCREEN_PIXELS }, function(res)
						take_images(c, res, "your screenshots", from)
					end)
				end
			elseif r.access == "denied" and not c.shot_asked then
				c.shot_asked = true
				host.screenshot_access(function(res)
					if S.chat == c and c.attach_open then
						look_for_screenshot(c)
					end
				end)
			elseif r.access == "denied" then
				if not (has_system and system.open_settings("app")) then
					c.error = "Allow access to screenshots in Settings."
				end
			elseif not (has_system and system.open_settings("app")) then
				c.error = "Allow access to all photos in Settings."
			end
		end
	elseif id == "chat.attach.photos" or id == "chat.attach.camera" or id == "chat.attach.paste" then
		local c = S.chat
		if c and c.mirror then
			c.attach_open = nil
			local from = origin(c)
			local room = MAX_STAGED - #staged(c)
			if room <= 0 then
				c.error = "A message carries at most " .. tostring(MAX_STAGED) .. " images."
			elseif id == "chat.attach.photos" then
				host.pick_photo(attach_options(ATTACH_PHOTO_PIXELS, { limit = room, clean = true }), function(res)
					take_images(c, res, "your photos", from)
				end)
			elseif id == "chat.attach.camera" then
				host.take_photo(attach_options(ATTACH_PHOTO_PIXELS, { clean = true }), function(res)
					take_images(c, res, "the camera", from)
				end)
			else
				host.clipboard(attach_options(ATTACH_PHOTO_PIXELS, { clean = true }), function(res)
					if type(res) == "table" and not res.image and not res.error then
						if S.chat == c then
							-- Either it holds none by now, or the system did not let it
							-- be read (the iPad asks the owner to allow a paste).
							c.error = "Not attached: no image could be read from the clipboard."
						end
						return
					end
					take_images(c, res, "the clipboard", from)
				end)
			end
		end
	elseif id == "chat.draft.content" then
		-- The keyboard's image suggestion, a paste or a drop into the draft.
		-- The host says which conversation the field was for when the content
		-- came to it (content_tag, echoed as tag): encoding an image takes
		-- time, and the conversation may have changed by now. A host that
		-- omits the tag cannot identify the destination.
		local c = S.chat
		if c and c.mirror then
			local from = { thread = if type(value) == "table" then value.tag else nil }
			if type(from.thread) == "string" and from.thread ~= "" then
				take_images(c, value, "that image", from)
			else
				c.error = "Not attached: this app could not identify the conversation for the pasted image. Use Attach to try again."
			end
		end
	elseif string.sub(id, 1, 12) == "chat.staged." then
		local c, key = S.chat, tonumber(string.sub(id, 13))
		local item = if c and key then find_staged(c, key) else nil
		if item then
			edit_picture(c, item)
		end
	elseif string.sub(id, 1, 13) == "chat.picture." then
		local key, n = string.match(id, "^chat%.picture%.(%d+)%.(%d+)$")
		if key and n then
			look_at_picture(tonumber(key) :: number, tonumber(n) :: number)
		end
	elseif string.sub(id, 1, 13) == "chat.unstage." or string.sub(id, 1, 13) == "chat.restage." then
		local c, key = S.chat, tonumber(string.sub(id, 14))
		if c and key then
			if string.sub(id, 6, 7) == "un" then
				unstage(c, key)
			else
				local item = find_staged(c, key)
				if item and item.state == "failed" then
					local from = origin(c)
					compose.reattach(item.id, function(ok, why)
						if not still(c, from) then return end
						if ok then
							c.error = nil
							take_up(c)
						elseif why == "lost" then
							c.error = "This device no longer has that image. Remove it and attach it again."
						else
							c.error = not_kept(why)
						end
					end)
				end
			end
		end
	elseif id == "chat.close" or id == "chat.dismiss" then
		M.close()
	elseif id == "chat.pair" then
		M.close()
		pairing.open()
	elseif id == "chat.back_to_overseer" and S.chat then
		topics.action("topics.clear", nil)
		refresh(S.chat)
		return true
	elseif topics.action(id, value) then
		local c = S.chat
		if c and (c.specialist or chosen_conversation(c)) then refresh(c) end
		return true
	elseif voice.action(id) or select(2, pcall(usage.action, id)) == true
		or select(2, pcall(machine.action, id)) == true then
		return true
	elseif string.sub(id, 1, #FOLD_ACTION + 1) == FOLD_ACTION .. "." then
		local key, block = string.match(id, "^(%d+)%.?(%d*)$", #FOLD_ACTION + 2)
		if key then
			toggle_fold(tonumber(key) :: number, block)
		end
	else
		return false
	end
	return true
end

-- The owner is typing or speaking: the strip holds still for them.
topics.attach(send_answer, function(): boolean
	local c = S.chat
	return c ~= nil and (trim(c.draft or "") ~= "" or #staged(c) > 0 or (voice.listening ~= nil and voice.listening()))
end, outstanding)


-- The row of places to attach from: back puts it away before it closes
-- the chat (overlay.luau, 🎯T178).
overlay.layer({
	id = "chat.attach",
	surface = "chat",
	open = function(): boolean
		return S.chat ~= nil and S.chat.attach_open == true
	end,
	close = function()
		if S.chat then
			viewstate.replaced("composer_tray")
			S.chat.attach_open, S.chat.recent, S.chat.park_asked = nil, nil, nil
		end
	end,
})

-- A picture open to be cropped or looked at: back leaves it as it was.
overlay.layer({
	id = "crop",
	surface = crop.SHEET,
	open = function(): boolean
		return crop.showing() ~= nil
	end,
	close = function()
		M.action(crop.control("crop.dismiss"))
	end,
})

-- A sent message open in the composer to be edited: back cancels the edit
-- (what was being typed comes back) before it closes the chat
-- (overlay.luau, 🎯T162).
overlay.layer({
	id = "chat.edit",
	surface = "chat",
	open = function(): boolean
		return S.chat ~= nil and S.chat.editing ~= nil
	end,
	close = function()
		M.action("chat.edit.cancel")
	end,
})

-- The link menu's way into the message box (Insert into message): the link
-- goes in where the caret is, apart from the words either side, as the
-- owner's own edit of the draft (turn.luau, "insert"), which is kept as the
-- draft's row like any other. The box then has the cursor.
linkmenu.box = {
	ready = function(): boolean
		return S.chat ~= nil
	end,
	insert = function(text: string): boolean
		local c = S.chat
		if not c then
			return false
		end
		c.clear_asked = nil
		turn.dispatch({ type = "insert", text = text, spaced = true, trail = true, why = "the owner put a link in the draft" })
		if type(host.field) == "function" then
			pcall(host.field, "chat.draft", { command = "focus" })
		end
		host.invalidate()
		return true
	end,
}

-- The menu a held link opened: back puts it away first.
overlay.layer({
	id = "linkmenu",
	surface = "chat",
	rank = overlay.MODAL,
	open = linkmenu.is_open,
	close = linkmenu.close,
})

-- Offsets belong to an exact revision of a conversation's draft. If its
-- words were edited or sent before a restart, an old range has no meaning.
do
	local thread, rev, start, finish, encoded
	viewstate.fact("composer_range", function(): string?
		local c = S.chat
		if not c or not c.thread_id or c.draft_of ~= c.thread_id or c.unsure then return nil end
		local range = c.caret
		if not range then return "" end
		if thread ~= c.draft_of or rev ~= c.draft_rev or start ~= range[1] or finish ~= range[2] then
			thread, rev, start, finish = c.draft_of, c.draft_rev, range[1], range[2]
			encoded = string.format("%d:%d:%d:%s", rev, start, finish, thread)
		end
		return encoded
	end, function(value: string): boolean
		local c = S.chat
		if not c or not c.thread_id or c.draft_of ~= c.thread_id or c.unsure then return false end
		local revision, a, b, id = string.match(value, "^(%d+):(%d+):(%d+):(.+)$")
		if id == c.draft_of and tonumber(revision) == c.draft_rev then
			-- The field's normal edit path clamps to UTF-8 character boundaries.
			turn.dispatch({ type = "selection", start = a, finish = b, unit = "utf8" })
			c.caret_put = true
		end
		return true
	end)
end

-- The attachment tray and the parked draft it asks about belong to the
-- conversation. Restore the question only while that parked draft exists.
viewstate.fact("composer_tray", function(): string?
	local c = S.chat
	if not c or not c.thread_id then return nil end
	if not c.attach_open then return "" end
	return (if c.park_asked then c.park_asked.id else "") .. "\n" .. c.thread_id
end, function(value: string): boolean
	local c = S.chat
	if not c or not c.thread_id or c.draft_of ~= c.thread_id or c.unsure then return false end
	local parked, thread = string.match(value, "^([^\n]*)\n(.+)$")
	if c.thread_id == thread then
		c.attach_open = true
		if parked and parked ~= "" and park.find(thread, parked) then
			c.park_asked = { id = parked, from = origin(c), control_id = host.request_id() }
		end
		look_for_screenshot(c)
	end
	return true
end)

-- A question about discarding a draft always takes a fresh answer. A new
-- revision already supersedes the question that was left open.
viewstate.fact("composer_clear_question", function(): string?
	local c = S.chat
	if not c or not c.thread_id or c.draft_of ~= c.thread_id or c.unsure then return nil end
	return if clear_asked(c) then string.format("%d:%s", c.draft_rev, c.thread_id) else ""
end, function(value: string): boolean
	local c = S.chat
	if not c or not c.thread_id or c.draft_of ~= c.thread_id or c.unsure then return false end
	local rev, thread = string.match(value, "^(%d+):(.+)$")
	if thread == c.thread_id and tonumber(rev) == c.draft_rev and M.parkable() then
		c.clear_asked = origin(c, true)
	end
	return true
end)

viewstate.fact("reply_diffs", function(): string?
	local c = S.chat
	if not c or not c.thread_id or not c.q then return nil end
	if diff_thread ~= c.thread_id or next(diff_shown) == nil then return "" end
	if not diff_value then diff_value = encode({ thread = diff_thread, open = diff_shown }) end
	return diff_value
end, function(value: string): boolean
	local c = S.chat
	if not c or not c.thread_id or not c.q then return false end
	local saved = json.decode(value)
	if type(saved) ~= "table" or saved.thread ~= c.thread_id or type(saved.open) ~= "table" then return true end
	for _, m in c.messages do
		if type(m.id) == "string" and m.edited and m.from ~= "owner" and saved.open[m.id] == true then
			diff_shown[m.id] = true
		end
	end
	diff_thread, diff_value = c.thread_id, nil
	return true
end)

return M
