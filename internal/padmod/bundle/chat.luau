--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

local clock = require("clock")
local compose = require("compose")
local exchange = require("exchange")
local facts = require("facts")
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
-- asking.
--
-- Otherwise it is the chat with the maintainer agent: the daemon posts
-- it into the maintainer's T3 thread, the replies arrive on the live
-- socket (app.on_live), and closing the sheet ends it.

local S = require("state")
local json = require("json")
local transcript = require("transcript")
local pairing = require("pairing")
local markdown = require("markdown")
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
	}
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

-- The live-socket message type a reply arrives as (LiveChatMessage in
-- internal/daemon/chatapi.go).
local LIVE_REPLY = "chat.message"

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
-- How far the bubbles are slid to the left now, in points, and whether
-- the host is to ease the change (they spring back when the finger lifts).
-- Local view state, in memory only: it is never written anywhere, and a
-- chat that closes mid-drag opens at rest.
local pan_x = 0
local pan_ease = false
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
-- How long a message of the owner's may be on its way, in milliseconds,
-- before its bubble says what it is waiting for.
local SLOW_AFTER_MS = 45 * 1000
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
-- The quiet line under an edited message. A tap shows the word diff in
-- place; the next tap hides it. Which messages are open is this table
-- alone: not a row, not in save(), gone when the app restarts. The line
-- is smaller than the message and in the bubble's own colour (a paler
-- one was hard to read on the blue bubble).
local EDIT_DIFF = "chat.edited"
local diff_shown: { [number]: boolean } = {}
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
-- is left out on purpose (see the draft field).
local KEYBOARD_IMAGES = { "image/png", "image/jpeg", "image/webp", "image/heic", "image/heif" }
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
--              {key, state = "uploading"|"failed", why?}. Their bytes are
--              held outside this table (unsent). Once there, an image is one
--              of c.attachments and nothing else
--   tile_keys  the key each image on the daemon is shown by, by its handle
--   attach_open  the row of places to attach from is showing
--   recent     what the attach row offers of the system's newest screenshot
--              (🎯T184): {id, thumb, width, height} to add it, or {access =
--              "denied"|"partial"|"blocked"} to say how to let Jevons see
--              it; nil offers nothing
--   recent_taken  the screenshot ids already added, so one is offered once
--   opened_before when the attach row opened before its latest opening
--   unpaired   this device has no valid token
--   ended      the daemon no longer has the chat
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
--              edited and original (changed after sending: text is what it
--              now reads, original what it read first), truncated; one of the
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

local function has_seq(seq: number): boolean
	for _, m in S.chat.messages do
		if m.seq == seq then
			return true
		end
	end
	return false
end

-- A bubble that is not a row's: a message of the chat with the maintainer
-- (which has no rows), or a request the machine has on its way.
local function add(from: string, text: string, seq: number?): any
	local c = S.chat
	c.next_key += 1
	local m = { key = c.next_key, from = from, text = text, seq = seq }
	table.insert(c.messages, m)
	-- (The chat with the maintainer keeps its newest: nothing reads it back.)
	local i = 1
	while #c.messages > transcript.SHOWN and i <= #c.messages do
		if c.messages[i].pending or c.messages[i].failed then
			i += 1
		else
			table.remove(c.messages, i)
		end
	end
	return m
end

local hidden = shown.hidden

-- The message an edit names: by T3's message id, or its item id.
local function by_ref(c: any, ref: any): any?
	if type(ref) ~= "string" or ref == "" then
		return nil
	end
	for _, have in c.messages do
		if have.message_id == ref or have.id == ref then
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
local function staged(c: any): { any }
	if type(c.tile_keys) ~= "table" then
		c.tile_keys = {}
	end
	local list: { any } = {}
	local seen: { [string]: boolean } = {}
	local function add(ref: string)
		local h = crop.hash(ref)
		if seen[h] or #list >= MAX_STAGED then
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
	for _, h in turn.shared_handles(c) do
		add(h)
	end
	for _, it in pending(c) do
		table.insert(list, it)
	end
	return list
end

-- The bytes of staged images that have not reached the daemon yet, by the
-- image's key. They are large and are kept out of S.chat, which the host
-- saves: an image whose bytes are lost with a bundle is dropped, visibly
-- (M.restore).
local unsent: { [number]: any } = {}

-- The daemon forgets an image that will not be sent.
local function discard(handle: string?)
	if handle then
		request("POST", ATTACH_PATH .. "/discard", { handle = handle }, nil)
	end
end

-- The images not on the daemon yet go (the conversation changed, the chat
-- closed): their bytes are only in memory. Those on the daemon are part of
-- the draft and stay with it.
local function drop_pending(c: any)
	for _, item in pending(c) do
		unsent[item.key] = nil
	end
	c.staged, c.tile_keys, c.attach_open, c.recent = {}, nil, nil, nil
end

-- Uploads a staged image to the daemon. Until it is there the message
-- cannot be sent; if it fails the tile says so and a tap tries again. One
-- goes at a time: several together are more than one sync may carry.
local function upload(c: any, item: any)
	local media = unsent[item.key]
	if not media then
		return
	end
	item.state, item.why = "uploading", nil
	for _, other in pending(c) do
		if other.asked then
			return
		end
	end
	item.asked = true
	request("POST", ATTACH_PATH, { data = media.data, thread = c.thread_id }, function(ok, res, status)
		item.asked = nil
		host.after(0, function()
			for _, other in (if S.chat == c then pending(c) else {}) do
				if other.state == "uploading" and not other.asked then
					return upload(c, other)
				end
			end
		end)
		local got = if ok and type(res) == "table" and type(res.handle) == "string" then res.handle else nil
		local at = if S.chat == c then table.find(pending(c), item) else nil
		if not at then
			-- Removed, or the chat closed, while it was on its way.
			discard(got)
			return
		end
		if got then
			-- Now part of the message (turn.luau), shown by the same tile.
			table.remove(c.staged, at)
			unsent[item.key] = nil
			if type(c.tile_keys) ~= "table" then
				c.tile_keys = {}
			end
			c.tile_keys[got] = item.key
			turn.dispatch({ type = "stage", handle = got })
		else
			item.state, item.why = "failed", failure(status, res)
			c.error = "An image was not attached: " .. item.why .. " Tap it to try again, or remove it."
		end
	end)
end

-- Stages an image the host handed over (a media table).
local function stage(c: any, media: any)
	if type(media) ~= "table" or type(media.data) ~= "string" or media.data == "" then
		return
	end
	local list = staged(c)
	if #list >= MAX_STAGED then
		c.error = "A message carries at most " .. tostring(MAX_STAGED) .. " images."
		return
	end
	c.next_stage = (c.next_stage or 0) + 1
	local item = { key = c.next_stage, state = "uploading" }
	unsent[item.key] = media
	table.insert(pending(c), item)
	c.error = nil
	-- The owner's hand on the message: from now nothing sends it but them.
	turn.dispatch({ type = "stage" })
	upload(c, item)
end

local function find_staged(c: any, key: number): any?
	for _, item in staged(c) do
		if item.key == key then
			return item
		end
	end
	return nil
end

local function unstage(c: any, key: number)
	local item = find_staged(c, key)
	if not item then
		return
	end
	local at = table.find(pending(c), item)
	if at then
		table.remove(c.staged, at)
	end
	unsent[item.key] = nil
	discard(item.handle)
	c.error = nil
	turn.dispatch({ type = "unstage", handle = item.handle })
end

-- Cropping (crop.luau). A crop being made is part of the draft from the
-- moment it opens, so it is there after an update; Done makes it the
-- picture's, Cancel leaves what was. borrowed: pictures that are on the other
-- pad's draft and not in this one's, opened here.
local borrowed: { [string]: boolean } = {}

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
	if not crop.open(item.ref, w, h, false, through) then
		S.show_toast("This image can’t be cropped here")
		return
	end
	local r = crop.parse(item.ref)
	if not crop.find(c.attachments, item.ref) then
		borrowed[r.hash] = true
	end
	r.open = crop.standing()
	keep_crop(r)
end

-- A picture in a sent message, seen whole with what was sent of it marked.
local function look_at_picture(key: number, n: number)
	local m = find(key)
	local ref = if m and type(m.pictures) == "table" then m.pictures[n] else nil
	if ref then
		local w, h, through = picture_facts(crop.hash(ref))
		if not crop.open(ref, w, h, true, through) then
			S.show_toast("This image can’t be opened here")
		end
	end
end

-- The same picture on the message being written, open to be cropped afresh.
local function attach_again(c: any)
	local now = crop.showing()
	local r = { hash = now.hash, crop = crop.result(), open = crop.standing() }
	crop.close()
	if c.editing then
		c.error = "Not attached: an earlier message is being edited. Save or cancel the edit, then attach."
	elseif #staged(c) >= MAX_STAGED and not crop.find(c.attachments, r.hash) then
		c.error = "A message carries at most " .. tostring(MAX_STAGED) .. " images."
	else
		c.error = nil
		turn.dispatch({ type = "stage", handle = r.hash })
		keep_crop(r)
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
	if id == crop.CANVAS then
		if crop.pointer(value) and r then
			r.open = crop.standing()
			keep_crop(r)
		end
	elseif now.look then
		if id == "crop.again" then
			attach_again(c)
		else
			crop.close()
		end
	elseif id == "crop.reset" then
		crop.reset()
		if r then
			r.open = crop.standing()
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
			if id ~= "crop.done" and borrowed[r.hash] then
				turn.dispatch({ type = "crop", handle = r.hash })
			else
				keep_crop(r)
			end
			borrowed[r.hash] = nil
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
	if r and (not now or now.look or now.hash ~= r.hash) then
		local w, h, through = picture_facts(r.hash)
		if not crop.open(crop.format(r), w, h, false, through) then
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

-- What a host call for images answered: its images are staged, a refusal
-- is said, and backing out says nothing.
local function take_images(c: any, res: any, what: string)
	if S.chat ~= c or type(res) ~= "table" or res.cancelled then
		return
	end
	if c.editing then
		-- An edit changes an earlier message's words only.
		c.error = "Not attached: an earlier message is being edited. Save or cancel the edit, then attach."
		return
	end
	if res.error then
		local why = tostring(res.error)
		-- (A copied image the system no longer lets this app read, say one
		-- copied before the app was installed again, is refused the same way:
		-- there is no permission to give, only the copy to make again.)
		c.error = if why == "denied" and what == "the clipboard" then "Not attached: the copied image could not be read. Copy it again, then paste."
			elseif why == "denied" then "Not attached: this app is not allowed to use " .. what .. "."
			elseif why == "unavailable" then "Not attached: this device has no " .. what .. "."
			elseif why == "too_large" then "Not attached: the image is too large."
			else "Not attached: " .. why
		return
	end
	if type(res.image) == "table" then
		stage(c, res.image)
	end
	if type(res.images) == "table" then
		for _, media in res.images do
			stage(c, media)
		end
	end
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
	for _, item in items do
		if can("image_area") then
			host.read_image(item.file, attach_options(ATTACH_PHOTO_PIXELS, { clean = true }), function(res)
				take_images(c, res, "that image")
				host.file_release(item.file)
			end)
		else
			c.error = "Not attached: update the app to share images to it."
		end
	end
end

function M.on_intent(ev: any)
	if type(ev) ~= "table" or (ev.kind ~= "share" and ev.kind ~= "view") then
		return
	end
	local pictures, others, unread = 0, 0, 0
	for _, item in (if type(ev.items) == "table" then ev.items else {}) do
		if type(item) == "table" and type(item.file) == "string" and string.sub(tostring(item.mime), 1, 6) == "image/" then
			table.insert(shared_in, item)
			pictures += 1
		elseif type(item) == "table" and item.error then
			unread += 1
		else
			others += 1
		end
	end
	if unread > 0 then
		local why = "Not attached: the shared file could not be read. Share it again."
		if S.chat then
			S.chat.error = why
		else
			S.show_toast(why, true)
		end
	elseif others > 0 then
		S.show_toast(if pictures > 0 then "Only the images were attached" else "Only images can be attached")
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
turn.env.refuse = function(c: any): string?
	local list = staged(c)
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
local function leave_conversation(c: any, now_shows: string)
	-- An image not on the daemon yet is in no row.
	local lost_images = #pending(c) > 0
	drop_pending(c)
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
	c.topics = nil
	c.error, c.read_error = nil, nil
	c.notice = "The conversation changed: this chat now shows " .. now_shows .. "."
		.. (if not away then "" elseif away.kept then " What you were writing was not sent. It is kept with the other conversation."
			else " What you were writing was not sent, and this device could not keep it: “" .. away.text .. "”")
		.. (if lost_images then " An image that was still being attached was dropped." else "")
		.. (if edits > 0 then " An edit that had not been sent was dropped." else "")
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
			m.at, m.run, m.live = src.at, src.run, src.live
			m.text, m.truncated, m.edited, m.original = src.text, src.truncated, src.edited or nil, src.original
			m.pending, m.failed, m.why, m.waiting, m.unconfirmed = nil, nil, nil, nil, nil
			m.name = if row then row.id else m.name
			if src.pictures and #src.pictures > 0 then
				m.pictures, m.images = src.pictures, #src.pictures
			elseif row and row.pictures and #row.pictures > 0 then
				m.pictures, m.images = row.pictures, #row.pictures
			end
			-- An edit the service has taken and the rows do not show yet.
			local edit = if c.edited then c.edited[src.message_id or ""] or c.edited[src.id] else nil
			if edit then
				if (edit.id ~= nil and q.held[edit.id]) or src.text == edit.text then
					c.edited[src.message_id or ""], c.edited[src.id] = nil, nil
				else
					m.original = m.original or (if type(edit.was) == "string" then edit.was else src.text)
					m.text, m.edited, m.truncated = edit.text, true, false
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
			clock.due("chat.slow." .. row.id, nil)
			clock.due("chat.absent." .. row.id, nil)
			continue
		end
		local m = object_for(c, kept, "n:" .. row.id, nil)
		m.id, m.position, m.message_id, m.at, m.run, m.live = nil, nil, nil, nil, nil, nil
		m.from, m.text, m.name = "owner", row.text, row.id
		m.truncated, m.edited, m.original = nil, nil, nil
		m.images = if row.pictures and #row.pictures > 0 then #row.pictures else nil
		m.pictures = if row.pictures and #row.pictures > 0 then row.pictures else nil
		m.pending = if not landed and row.refused == "" then true else nil
		m.failed = if not landed and row.refused ~= "" then true else nil
		m.why = if m.failed then row.refused else nil
		m.waiting = if m.pending then { since = row.written_at, problem = row.problem } else nil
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
		-- (Its bubble says it has been a while once SLOW_AFTER_MS have passed.)
		local slow_in = if m.waiting and m.waiting.problem == "" then (SLOW_AFTER_MS - (now_ms - m.waiting.since)) / 1000 else nil
		clock.due("chat.slow." .. row.id, if slow_in and slow_in > 0 then clock.uptime() + slow_in else nil)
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

local open_legacy: (c: any) -> ()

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
local function refresh(c: any, told: boolean?)
	if c.unpaired or c.ended or (not c.mirror and c.id ~= nil) then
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
	elseif t.state == "none" then
		-- No thread is named (any more): the chat with the maintainer.
		-- (No thread first: the edits not yet sent were for the one that was.)
		c.replica = key
		if c.mirror then
			c.thread_id = nil
			leave_conversation(c, "the chat with the maintainer, no longer a thread")
			c.mirror, c.title = nil, nil
		end
		if not c.legacy_asked then
			c.legacy_asked = true
			open_legacy(c)
		end
		return
	end
	c.mirror = true
	if has_notices then notices.refresh() end
	c.opening = false
	c.read_error = nil
	if c.thread_id ~= nil and c.thread_id ~= t.id then
		-- The chat thread was changed on the Mac: what is shown belongs to
		-- the old one, so it goes.
		c.thread_id = t.id
		c.title = if t.title ~= "" then t.title else nil
		leave_conversation(c, "“" .. (c.title or "another thread") .. "”, another thread")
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
	local stamp = t.id .. ":" .. tostring(t.rev)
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
	-- The owner's own rows and the service's landings, as they are now.
	compose.load(c.thread_id)
	assemble(c)
	turn.dispatch({ type = "thread_read" })
	reconcile(c)
	assemble(c)
	voice.after_read(c)
	topics.refresh(c)
	arm_clock(c)
	-- Only now is this state of the replica shown: a refresh cut off before
	-- here (the pad's time limit) is made again when the sheet is next built.
	c.replica = key
end

-- The sheet is being built: if the replica has moved since the rows were
-- last asked (a change this bundle was not told of, or a refresh that was
-- cut off), they are asked now. So what is on the screen is never older than
-- the replica, with no timer to make it so.
local function step(c: any)
	if c.replica ~= replica_key() then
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

function M.open()
	if S.chat or S.read_only then
		return
	end
	pan_x, pan_ease = 0, false
	table.clear(diff_shown)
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
	-- Old rows are dropped when the chat opens, not only after a later
	-- correction; and the owner's own rows are asked once the device's
	-- database is open.
	facts.when_ready(function()
		prune_or_report()
		if S.chat == c and c.mirror then
			refresh(c)
		end
	end)
	-- What the chat is: a view of the chat thread when the service names one
	-- (its `thread` row), asked of the replica now and at every change to it.
	refresh(c)
end

function open_legacy(_c: any)
	request("POST", "/v1/chat/open", {}, function(ok, res, status)
		local c = S.chat
		if not c then
			-- Dismissed while opening: end it at once.
			if ok and type(res) == "table" and type(res.id) == "string" then
				request("POST", "/v1/chat/close", { id = res.id }, nil)
			end
			return
		end
		c.opening = false
		if ok and type(res) == "table" and type(res.id) == "string" then
			c.id = res.id
			c.warning = res.warning
		elseif status == 401 then
			c.unpaired = true
		else
			c.error = failure(status, res)
		end
	end)
end

-- Whether the sheet can send: a thread view only once a read has said
-- which thread it shows, since the daemon refuses a send that does not
-- name it, and once the box holds that thread's draft (turn.luau, settle).
local function can_send(c: any): boolean
	return c ~= nil and not c.ended and (c.id ~= nil or (c.mirror == true and c.thread_id ~= nil and c.draft_of == c.thread_id))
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
	if c.ended then
		return "Chat ended"
	end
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

-- A request began, or began again: its one bubble, at the end, on its way.
turn.on("bubble", function(e: any)
	local c = S.chat
	if not c then
		return
	end
	local send = e.send
	-- A try before this one left its bubble: this is the same message. So
	-- is a bubble that says the same words were not sent, whose send was
	-- refused for good and is being made afresh: the owner sees their
	-- words once, as they now stand.
	for i = #c.locals, 1, -1 do
		local m = c.locals[i]
		if m.name ~= nil and m.name == send.name then
			table.remove(c.locals, i)
		end
	end
	if c.failed_name == send.name then
		c.error, c.failed_name = nil, nil
	end
	c.next_key += 1
	local m: any = { key = c.next_key, from = "owner", text = send.text, outbox = true }
	table.insert(c.locals, m)
	m.pending = true
	m.name = send.name
	-- Only an answer names its topic (🎯T156): typed or dictated words name
	-- none, whatever is open; the agent knows the chosen topic from the
	-- pad's notes.
	m.topic_title = if send.answer ~= nil and send.topic then send.topic.title else nil
	-- (The images that went with the words: how many the bubble says, and
	-- which, so that sending it again from the bubble sends them too.)
	local handles: { any } = if type(send.attachments) == "table" then send.attachments else {}
	m.images = if #handles > 0 then #handles else nil
	m.handles = if #handles > 0 then table.clone(handles) else nil
	m.pictures = m.handles
	-- (The topic as it stood, with it: a bubble that says "not sent" is
	-- what its message is known by if the send itself is no longer held.)
	m.sent_under = send.topic
	-- A topic's answer: what it answered, so that sending it again from the
	-- bubble is the same answer.
	m.answer = send.answer
	assemble(c)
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

-- Any send drops old rows too: waiting for the next correction would keep them.
turn.on("sent", function(_e: any)
	prune_or_report()
end)

turn.on("post", function(e: any)
	prune_or_report()
	local send, gen = e.send, e.gen
	if send.edit then
		-- An edit's note, through the same door under its own key: the
		-- daemon words it from what the message read and now reads.
		local edit = { of = send.edit.ref, was = send.edit.was, text = send.text, key = send.name, thread = send.thread, speaker = turn.env.speaker(S.chat) }
		request("POST", "/v1/thread/edit", edit, function(ok, res, status)
			turn.dispatch({ type = "ack", name = send.name, gen = gen, ok = ok, res = res, status = status })
		end)
		return
	end
	-- thread: the thread the send was written for. The daemon refuses it
	-- if the chat thread is another by now.
	-- spoken: the words were dictated, which the daemon tells the agent.
	-- attachments: the images staged with the words, by the daemon's handles.
	-- topic: only an answer's (🎯T156), which also ends the choice of that
	-- topic at the daemon.
	local topic = nil
	if send.answer ~= nil and type(send.topic) == "table" then
		-- ask_hash is the question this answer belongs to. The service
		-- refuses it once that question has left the feed, and a second
		-- device is given the delivery that already happened.
		topic = { id = send.topic.id, title = send.topic.title, option = send.answer.label }
		if type(send.topic.ask_hash) == "string" and send.topic.ask_hash ~= "" then
			topic.ask_hash = send.topic.ask_hash
		end
	end
	local attachments = if type(send.attachments) == "table" and #send.attachments > 0 then send.attachments else nil
	-- Words written with a card selected are about it: the daemon names it
	-- to the agent, who cannot see which card was open.
	local about = nil
	if send.answer == nil and type(send.topic) == "table" and send.topic.chosen == true and type(send.topic.id) == "string" and send.topic.id ~= "" then
		about = { id = send.topic.id, name = send.topic.name or send.topic.title }
	end
	local body = { text = send.text, key = send.name, thread = send.thread, topic = topic, about = about, spoken = if send.spoken then true else nil, attachments = attachments, speaker = turn.env.speaker(S.chat) }
	local function answered(ok, res, status)
		turn.dispatch({ type = "ack", name = send.name, gen = gen, ok = ok, res = res, status = status })
	end
	request("POST", "/v1/thread/send", body, answered)
end)


-- A note to the agent about the chosen topic (🎯T156), as turn.luau puts it
-- on its way: "selected topic" or "cleared topic", by its name, so a note
-- tried again is posted once. It is invisible to the owner: no bubble, and
-- no read gives it to a transcript.
turn.on("note_post", function(e: any)
	local note, gen = e.note, e.gen
	local path, body
	if note.kind == "select" then
		path, body = "/v1/topics/select", { id = note.id, thread = note.thread, key = note.name, guard = note.guard, order = note.order }
	else
		path, body = "/v1/topics/deselect", { id = note.id, thread = note.thread, key = note.name, auto = note.why, order = note.order }
	end
	request("POST", path, body, function(ok, res, status)
		turn.dispatch({ type = "note_ack", name = note.name, gen = gen, ok = ok, res = res, status = status,
			note = { name = note.name, kind = note.kind, id = note.id, thread = note.thread } })
	end)
end)
turn.on("noted", function(e: any)
	local c = S.chat
	if c and topics.noted ~= nil then
		topics.noted(c, e)
	end
end)

-- The journal (turn.luau): the requests not yet settled, kept by the host
-- the moment they change, so that an app that is killed still knows the ones
-- that were on their way. It holds only what goes by request: a topic's
-- answer, a message with images, an edit. A plain message and a draft are
-- rows (compose.luau) and never touch it.
local JOURNAL_PREF = "jevonsChatJournal"
turn.env.journal = function(): any?
	local kept = if host.pref then host.pref(JOURNAL_PREF) else nil
	return if type(kept) == "table" then kept else nil
end
turn.on("journal", function(_e: any)
	if host.set_pref then
		host.set_pref(JOURNAL_PREF, turn.journal())
	end
end)

-- A send reached the thread: the daemon said so, or a read brought the
-- message back.
turn.on("delivered", function(e: any)
	local c = S.chat
	if not c then
		return
	end
	local send = e.send
	if send and send.thread == c.thread_id and type(send.answer) == "table" and topics.answered ~= nil then
		-- A topic's answer reached the thread (the daemon said so, or a read
		-- found it): only now is the topic marked answered, and against the
		-- question it answered.
		topics.answered(c, send.answer)
	elseif send and send.thread == c.thread_id and not send.keep_topic then
		-- The choice of topic is spent, and the topic answered: as it stood
		-- when the send began.
		topics.sent(c, send.topic)
	end
	if c.failed_name == e.name then
		-- (Taken after all, if it had been given up on.)
		c.error, c.failed_name = nil, nil
	end
	if c.slow then
		c.slow[e.name] = nil
	end
	local sent = bubble_of(c, e.name)
	if sent then
		sent.pending, sent.failed = nil, nil
		if type(e.message_id) == "string" then
			sent.message_id = e.message_id
		end
	end
	-- (A bubble whose message the thread already holds goes: assemble.)
	assemble(c)
end)

-- A send has had no answer yet: it is asked again by itself (turn.luau,
-- retry_send). Its bubble stays on its way; nothing says it failed.
turn.on("slow", function(e: any)
	local c = S.chat
	if not c then
		return
	end
	local sent = bubble_of(c, e.name)
	if sent then
		sent.pending, sent.failed = true, nil
	end
	if c.failed_name == e.name then
		c.error, c.failed_name = nil, nil
	end
	c.slow = c.slow or {}
	c.slow[e.name] = true
end)

-- A send did not get through, as far as the owner can tell: the bubble
-- says so and keeps its words. Sending them again uses the same name, so
-- if it did arrive it is not posted twice.
turn.on("undelivered", function(e: any)
	local c = S.chat
	if not c then
		return
	end
	local sent = bubble_of(c, e.name)
	if sent then
		sent.pending, sent.failed = nil, true
	end
	if c.slow then
		c.slow[e.name] = nil
	end
	c.failed_name = e.name
	if e.orphan then
		c.error = "Not sent: a message did not reach the thread before the chat closed. Tap Send again on it to retry."
	elseif e.timed_out then
		c.error = "Not sent: no answer from the daemon. Send it again to retry."
	else
		c.error = "Not sent: " .. (if e.status == 0 then "can't reach the daemon." else failure(e.status, e.res))
		if e.status == STATUS_GONE then
			c.error ..= " Attach the images again to send them."
		end
		if e.status == 409 then
			-- Another thread now: show it before anything is sent.
			M.changed()
		end
	end
end)

-- An earlier message opened in the composer: the keyboard comes up on it.
-- (A host without text-field commands leaves it to the owner's tap.)
turn.on("focus_draft", function(_e: any)
	if type(host.field) == "function" then
		pcall(host.field, "chat.draft", { command = "focus" })
	end
end)

-- An edit reached the thread: the message reads as edited from now on.
turn.on("edit_delivered", function(e: any)
	local c = S.chat
	if not c then
		return
	end
	if e.send.thread == c.thread_id then
		-- The message reads as edited from now; the thread's own row of the
		-- edit takes over when it comes (assemble).
		c.edited = c.edited or {}
		c.edited[e.send.edit.ref] = { text = e.send.text, was = e.send.edit.was, id = e.message_id }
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
	local why = if e.timed_out then "no answer from the daemon." elseif e.status == 0 then "can't reach the daemon." else failure(e.status, e.res)
	c.failed_name = e.name
	c.error = "Edit not sent: " .. why .. (if e.refused then " Hold the message to change it."
		else " It will be sent again; tap the message to send it now.")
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

-- The chat with the maintainer (no thread is named): its own send.
turn.on("legacy_send", function(e: any)
	local c = S.chat
	if not c then
		return
	end
	local m = add("owner", e.text)
	m.pending = true
	local key = m.key
	request("POST", "/v1/chat/send", { id = c.id, text = e.text }, function(ok, res, status)
		local sent = find(key)
		if not sent then
			return
		end
		sent.pending = nil
		if ok and type(res) == "table" then
			sent.seq = res.seq
		elseif status == 404 then
			sent.failed = true
			S.chat.ended = true
		else
			sent.failed = true
			S.chat.error = if status == 0 then "Not sent: can't reach the daemon." else "Not sent: " .. tostring(res)
		end
	end)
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

-- The owner sends the draft. When nothing goes, the words stay where they
-- wrote them (and why is on the sheet).
function M.send()
	local c = S.chat
	-- A Send that cannot go says so: it is never swallowed (the owner pressed a
	-- key and must be able to see why nothing was sent).
	if c and c.mirror and not c.editing then
		if trim(c.draft or "") == "" and #staged(c) == 0 then
			S.show_toast("Nothing to send: write a message first")
			return
		elseif uploading(c) then
			S.show_toast("Still attaching images: it will send when they are in")
			return
		end
	end
	turn.dispatch({ type = "send" })
end

-- Shared answers are owner messages. Only a previous service needs the
-- turn machine. Never save a second copy of the answer or schedule a send.
local function send_answer(ans: any): boolean
	local c = S.chat
	if not can_send(c) or type(ans) ~= "table" or trim(tostring(ans.words or "")) == "" then
		return false
	end
	-- An option reply names its card. There is no reply without one.
	if type(ans.topic) ~= "table" or type(ans.topic.id) ~= "string" or ans.topic.id == "" then
		return false
	end
	if topics.shared(c) then
		local key = "a" .. string.gsub(host.request_id(), "-", "")
		return compose.answer(key, c.thread_id, { id = ans.topic.id, ask_hash = ans.topic.ask_hash, option = ans.label }, ans.words, turn.env.speaker(c)) == true
	end
	return type(turn.dispatch({ type = "answer", answer = ans })) == "string"
end

-- The answer to a topic that is on its way or did not get through, as the
-- machine holds it: {waiting, failed, answer}, or nil.
local function outstanding(topic_id: string): any?
	local c = S.chat
	if topics.shared(c) then
		local t = c.topics
		local a = t.answering and t.answering[topic_id]
		return if a then topics.answer_status(topic_id, a.hash) else nil
	end
	local found: any = nil
	for _, e in turn.state.outbox do
		if type(e.answer) == "table" and type(e.answer.topic) == "table" and e.answer.topic.id == topic_id
			and (c == nil or e.thread == c.thread_id) then
			-- (One on its way outweighs any that failed.)
			if e.waiting then
				return { waiting = true, failed = false, answer = e.answer }
			end
			found = found or { waiting = false, failed = e.failed == true, answer = e.answer }
		end
	end
	return found
end

-- A note to the agent about the chosen topic (🎯T156): {kind, id, why,
-- guard}. A send of the machine's; what became of it, as turn.luau says
-- (on_note).
local function send_note(note: any): string?
	if type(note) == "table" and note.kind == "cancel" then
		turn.dispatch({ type = "note_cancel" })
		return nil
	end
	return turn.dispatch({ type = "note", note = note })
end

-- A reply from the maintainer, from the live socket or a catch-up.
local function receive(m: any)
	if m.from ~= "maintainer" or type(m.seq) ~= "number" or has_seq(m.seq) then
		return
	end
	add("maintainer", tostring(m.text or ""), m.seq)
end

-- Fetches what the live socket may have missed (it was down, or fell
-- behind), and adds the replies not shown yet.
function M.catch_up()
	local c = S.chat
	if c and c.mirror then
		M.changed()
		return
	end
	if not c or not c.id then
		return
	end
	local id = c.id
	request("GET", "/v1/chat/messages?id=" .. id .. "&after=0", nil, function(ok, res, status)
		local cur = S.chat
		if not cur or cur.id ~= id then
			return
		end
		if ok and type(res) == "table" and type(res.messages) == "table" then
			for _, m in res.messages do
				receive(m)
			end
		elseif status == 404 then
			cur.ended = true
		end
	end)
end

-- A typed live-socket message. Returns whether it was a chat's.
function M.on_live(msg: any): boolean
	if type(msg) ~= "table" or msg.type ~= LIVE_REPLY then
		return false
	end
	local c = S.chat
	if c and msg.chat == c.id then
		receive(msg)
	end
	return true
end

-- Back online after a drop: the replies sent meanwhile are fetched.
function M.on_status(prev: any, st: any)
	if st and st.state == "connected" and not (prev and prev.state == "connected") then
		if has_voice and prev and (prev.state == "failed" or prev.state == "retry") then voice.reconnected() end
		M.catch_up()
	end
end

-- Ends the chat: the daemon forgets it and tells the thread; this
-- forgets it too.
function M.close()
	-- Pairing closes the sheet. The pending focus is about the conversation,
	-- not about this sheet, so it stays. An open diff goes with the sheet.
	table.clear(diff_shown)
	pan_x, pan_ease = 0, false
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
	if c and c.id and not c.ended then
		request("POST", "/v1/chat/close", { id = c.id }, nil)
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
	saved.timer, saved.redraw, saved.kept = nil, nil, nil
	-- (What the rows said is asked of them again.)
	saved.q, saved.objects, saved.replica, saved.thread_facts, saved.voice_raw, saved.voice_settings = nil, nil, nil, nil, nil, nil
	return saved
end

function M.restore(saved: any)
	if type(saved) ~= "table" then
		return
	end
	local state = saved.turn_state
	turn.import(saved.outbox, state)
	topics.import(saved.topics_memory)
	if saved.closed ~= true and type(saved.messages) == "table" then
		S.chat = saved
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
			S.chat.topics.pending = nil
			-- The next read is the server's. A stored version must not
			-- skip a topic row that retired a prompt while the app was down.
			S.chat.topics.replica_key = nil
			S.chat.topics.version = nil
		end
		-- An image not yet on the daemon went with the last bundle, which held
		-- its bytes: it is dropped, and the sheet says so.
		if type(S.chat.staged) == "table" and #S.chat.staged > 0 then
			S.chat.notice = "An image that was still being attached was dropped. Attach it again."
		end
		S.chat.staged = {}
		voice.reset()
	end
	-- The machine takes the state up: what was in flight, and a turn that
	-- was being dictated (turn.luau, "restored").
	turn.dispatch({ type = "restored" })
	local c = S.chat
	if c then
		-- Its opening may have been under way when the bundle before was
		-- replaced: the rows are asked again, whatever it had found.
		if not c.mirror and c.id == nil and not c.unpaired and not c.ended then
			c.opening = true
		end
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

-- Use a bounded longest common subsequence of whitespace and word tokens.
-- Strip the common edges first so a small edit to a long reply stays cheap.
local function revision_text(before: string, after: string, color: string, size: number, selectable: boolean, mine: boolean): any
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
	local colors = if mine then { added = "#c2ffcb", removed = "#ffd0d0" } else { added = "#22804a", removed = "#c84242" }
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
	return { type = "text", text = after, spans = spans, selectable = selectable, font = { size = size } }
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
	local showing = diff_shown[m.key] == true
	local was = if mine then nil else drawn[m]
	local when = when_of(m)
	if was and was.text == m.text and was.level == level and was.size == L.text_size
		and was.across == L.across and was.pending == m.pending and was.id == m.id and was.reacted == reacted
		and was.diff == showing and was.when == when then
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
	local editing = mine and c.editing ~= nil and c.editing.ref ~= nil and (c.editing.ref == m.message_id or c.editing.ref == m.id)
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
	-- The latest wording, drawn like any other message. The word diff is
	-- there only while this pad's marker is open.
	local latest = if edit then edit.text else m.text
	local revised = (edit ~= nil or m.edited) and (m.original or (edit and edit.was))
	local content: { any } = if showing and type(revised) == "string"
		then { revision_text(revised, latest, color, size, not pressable or desktop(), mine) }
		elseif mine
		then { owner_text(latest, pressable and not desktop(), color, size) }
		else markdown.view(latest, folding)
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
		if not (showing and type(revised) == "string") and latest == "" then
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
	-- What a message still on its way is waiting for: the service's word on
	-- it, or only that it has been a while.
	local waiting = if mine and not m.id then m.waiting else nil
	if waiting and (waiting.problem ~= "" or facts.now_ms() - waiting.since > SLOW_AFTER_MS) then
		table.insert(content, {
			type = "text",
			id = "chat.waiting." .. tostring(m.key),
			text = "Sending… " .. (if waiting.problem ~= "" then waiting.problem else "it goes when the service answers."),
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
	-- The marker sits under the words, inside the bubble, and is its own
	-- tap. On a message the whole bubble already answers (hold to edit),
	-- it stays outside that button so the tap reaches it.
	local marker: any = nil
	if edit or m.edited then
		local mark = if not edit then "edited"
			elseif edit.state == "sending" then "edited · sending…"
			elseif edit.state == "refused" then "edit not sent · hold to change it"
			else "edit not sent · tap to send again"
		marker = {
			type = "text",
			id = EDIT_DIFF .. "." .. tostring(m.key),
			text = mark,
			on_tap = true,
			label = if showing then "Hide what changed" else "Show what changed",
			color = color,
			font = { size = EDIT_QUIET_SIZE, weight = "medium" },
		}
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
		opacity = if m.pending or (edit ~= nil and edit.state == "sending") then 0.6 else 1,
		children = content,
	}
	local coloured = body
	if pressable and desktop() then
		-- Leave the words selectable. The actions that touch would put on
		-- the whole bubble have their own targets beside the text.
		local id = BUBBLE_ACTION .. "." .. tostring(m.key)
		local actions: { any } = {}
		if held then
			table.insert(actions, { type = "button", id = id .. LONG_PRESS, title = "Edit", style = "plain", color = "white" })
		end
		if edit and edit.state == "unsent" then
			table.insert(actions, { type = "button", id = id, title = "Retry edit", style = "plain", color = "white" })
		end
		if #actions > 0 then
			table.insert(content, { type = "hstack", spacing = TOUCH_GAP, font = { size = 13, weight = "medium" }, children = actions })
		end
	elseif pressable then
		body = {
			type = "button",
			id = BUBBLE_ACTION .. "." .. tostring(m.key),
			style = "plain",
			label = if edit then "Your message; its edit is not sent" elseif held then "Your message; tap for Edit" else "Your message, edited",
			on_long_press = held,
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
	if marker then
		if pressable and not desktop() then
			-- The bubble button would take the tap. Keep the colour and
			-- padding around both, and let the marker answer for itself.
			local actions_row: any = nil
			local button = body
			if body.type == "vstack" and type(body.children) == "table" and type(body.children[1]) == "table" and body.children[1].type == "button" then
				actions_row = body.children[2]
				button = body.children[1]
			end
			local chrome = button.content
			button.content = { type = "vstack", align = "leading", spacing = 8, children = chrome.children }
			chrome.children = { button, marker }
			body = chrome
			if actions_row then
				body = { type = "vstack", align = "trailing", spacing = 6, children = { body, actions_row } }
			end
		else
			table.insert(body.children, marker)
		end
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
		drawn[m] = { text = m.text, level = level, size = L.text_size, across = L.across, pending = m.pending, id = m.id, reacted = reacted, diff = showing, when = when, node = row }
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
-- wherever the transcript is scrolled. Voice's line (listening, the
-- countdown, sending, speaking, a failure) takes it while the microphone or
-- speaker is active; then a failure of the chat's own (a message not sent,
-- the daemon out of reach); otherwise "Working…" while the agent is in a
-- turn; otherwise it is empty. A toast (S.show_toast: a link copied, a
-- link refused) takes it for its moment after voice's line, since the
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
				content = {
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
				},
			},
		},
	}
end

local function transcript(c: any, L: any): { any }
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
		table.insert(rows, note("chatNotice", tostring(c.notice), "orange"))
	end
	if c.warning and not topics.pad_cards then
		table.insert(rows, note("chatWarning", tostring(c.warning), "orange"))
	end
	local newest = newest_reply(c)
	for _, m in c.messages do
		if shown(m) then
			table.insert(rows, bubble(m, newest, L))
		end
	end
	local last = c.messages[#c.messages]
	-- ("Working…" in a thread view lives in the status slot, not here.)
	if not c.mirror and last and last.from == "owner" and not last.pending and not last.failed and not c.ended then
		table.insert(rows, note("chatWaiting", "Waiting for a reply…", "secondary"))
	end
	if c.ended then
		table.insert(rows, note("chatEnded", "This chat has ended. Close it and start another.", "secondary"))
	end
	return rows
end

-- Whether this host can attach an image from anywhere at all.
local function can_attach(): boolean
	return can("photo_library") or can("camera") or can("clipboard_peek") or can("view_capture") or can("recent_screenshot")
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
	local can_send_now = ready and (trim(c.draft or "") ~= "" or (#staged(c) > 0 and not c.editing))
		and (c.editing ~= nil or not uploading(c))
	local composer = {
		-- Keep the field alive as the edit bar and status rows come and go.
		-- A departing field can write its old draft back when it takes focus.
		id = "chatComposer",
		type = "hstack",
		spacing = TOUCH_GAP,
		align = if desktop() then "center" else "bottom",
		padding = { 10, 16 },
		children = {
			{
				type = "text_field",
				id = "chat.draft",
				font = if desktop() then { size = TEXT_SIZE_PHONE } else nil,
				value = c.draft,
				placeholder = hold or "Message",
				multiline = true,
				lines = DRAFT_LINES,
				autocapitalize = true,
				autocorrect = true,
				-- The caret is the field's own (🎯T169): nothing here places it. A tap
				-- puts it where the finger fell, and words written into the draft
				-- move it only as that edit does (docs/pad-modules.md, "Text fields").
				-- The field's own events, on a host that has them: where the
				-- caret and the selection are ("chat.draft.selection"), which
				-- is where dictation goes (turn.luau).
				events = true,
				-- Images the keyboard offers (Gboard's chip for a new screenshot
				-- or a copied image) or the owner pastes arrive as
				-- "chat.draft.content", scaled by the host. Never "image/*":
				-- that is also what makes a keyboard show its GIF search, and a
				-- GIF tapped there becomes a still attached to the draft, which
				-- then waits on every pad until it is sent (2026-12-22: three
				-- meme GIFs went out in a message the owner never attached
				-- them to). A GIF is not a type the keyboard may hand over.
				accepts = if c.mirror then KEYBOARD_IMAGES else nil,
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
	if c.mirror and can_attach() and not c.editing then
		table.insert(composer.children, 1, {
			type = "button",
			id = "chat.attach",
			icon = "plus",
			label = "Attach an image",
			style = "borderless",
			icon_size = 26,
			min_width = TOUCH_MIN,
			min_height = TOUCH_MIN,
			tint = if c.attach_open then "accent" else "secondary",
			disabled = not ready,
		})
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
	local transcript_rows = transcript(c, L)
	table.insert(transcript_rows, 1, { type = "vstack", height = 1, children = {} })
	table.insert(transcript_rows, { type = "vstack", height = 1, children = {} })
	-- The strip stays above the card. The card's scrim covers the transcript,
	-- not the chips: a chip is how the owner opens and switches a topic.
	local strip: { any } = if c.mirror then topics.strip(c, if L.across > 0 then L.across + 2 * L.padding else 0) else {}
	local column: { any } = {}
	table.insert(column, reactions.frame({
		type = "scroll",
		id = TRANSCRIPT,
		anchor = "bottom",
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
	}, L))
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
	if c.mirror then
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

-- A widget fired; true when it was one of this module's.
function M.action(id: string, value: any): boolean
	-- The host reports the tap even while the field is disabled. Remember
	-- it, then let voice take a dictation turn over. That path does not send.
	if id == "chat.draft.tap" and S.chat and input_hold(S.chat) then
		local c = S.chat
		focus_pending = { thread = c.thread_id, editor = focus_editor(c) }
	end
	if reactions.action(id, value) then
		return true
	end
	reactions.note_action(id)
	if crop_action(id, value) then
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
	elseif id == "chat.draft" then
		-- An edit makes the draft the owner's at once, whatever voice is
		-- doing: nothing sends it but the owner (turn.luau).
		turn.dispatch({ type = "edit", text = tostring(value or "") })
	elseif id == "chat.draft.selection" then
		-- Where the owner put the caret, or what they selected.
		if type(value) == "table" then
			turn.dispatch({ type = "selection", start = value.start, finish = value["end"], unit = value.unit })
		end
	elseif id == "chat.send" or id == "chat.draft.submit" then
		M.send()
	elseif string.sub(id, 1, #RETRY_ACTION + 1) == RETRY_ACTION .. "." then
		-- A message that was not sent, sent again by its own name.
		turn.dispatch({ type = "retry", name = string.sub(id, #RETRY_ACTION + 2) })
	elseif id == "chat.edit.cancel" or id == "chat.edit.discard" then
		turn.dispatch({ type = "edit_cancel", discard = id == "chat.edit.discard" })
	elseif string.sub(id, 1, #EDIT_DIFF + 1) == EDIT_DIFF .. "." then
		local key = tonumber(string.sub(id, #EDIT_DIFF + 2))
		local m = if key ~= nil then find(key) else nil
		local pending = m ~= nil and S.chat ~= nil and turn.edit_of(S.chat, m) ~= nil
		if key ~= nil and m ~= nil and (m.edited or pending) then
			diff_shown[key] = if diff_shown[key] then nil else true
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
		if long or edit_tap then
			m.show_actions = nil
			turn.dispatch({ type = "edit_begin", key = m.key })
		else
			local edit = turn.edit_of(c, m)
			if edit and edit.state == "unsent" then
				turn.dispatch({ type = "edit_retry", name = edit.name })
			elseif not edit then
				-- A tap on one's own message: what can be done with it.
				m.show_actions = if m.show_actions then nil else true
			end
		end
	elseif id == "chat.attach" then
		if S.chat then
			S.chat.attach_open = if S.chat.attach_open then nil else true
			if S.chat.attach_open then
				S.chat.opened_before = attach_opened_at
				attach_opened_at = clock.wall()
				look_for_screenshot(S.chat)
			else
				S.chat.recent = nil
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
				local function capture()
					host.capture_view({ max_pixels = ATTACH_SCREEN_PIXELS }, function(res)
						take_images(c, res, "the screen")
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
					host.read_screenshot(r.id, { max_pixels = ATTACH_SCREEN_PIXELS }, function(res)
						take_images(c, res, "your screenshots")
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
			local room = MAX_STAGED - #staged(c)
			if room <= 0 then
				c.error = "A message carries at most " .. tostring(MAX_STAGED) .. " images."
			elseif id == "chat.attach.photos" then
				host.pick_photo(attach_options(ATTACH_PHOTO_PIXELS, { limit = room, clean = true }), function(res)
					take_images(c, res, "your photos")
				end)
			elseif id == "chat.attach.camera" then
				host.take_photo(attach_options(ATTACH_PHOTO_PIXELS, { clean = true }), function(res)
					take_images(c, res, "the camera")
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
					take_images(c, res, "the clipboard")
				end)
			end
		end
	elseif id == "chat.draft.content" then
		-- The keyboard's image suggestion, a paste or a drop into the draft.
		local c = S.chat
		if c and c.mirror then
			take_images(c, value, "that image")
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
					c.error = nil
					upload(c, item)
				end
			end
		end
	elseif id == "chat.close" or id == "chat.dismiss" then
		M.close()
	elseif id == "chat.pair" then
		M.close()
		pairing.open()
	elseif voice.action(id) or topics.action(id, value) or select(2, pcall(usage.action, id)) == true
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
end, outstanding, send_note, turn.note)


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
			S.chat.attach_open, S.chat.recent = nil, nil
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
		M.action("crop.dismiss")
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

return M
