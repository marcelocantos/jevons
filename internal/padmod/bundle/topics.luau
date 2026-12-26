--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

local request = require("exchange").request

-- The strip reads the shared feed and selection from the chat replica.
-- Only owner actions write this pad's choice. Only the service tells the
-- agent. A fold, scroll or menu is presentation and lives in memory.
-- Answers use the chat send path. A snooze is a separate fact per topic.

local clock = require("clock")
local calendar = require("calendar")
local S = require("state")
local markdown = require("markdown")
local replyimages = require("replyimages")
local terminal = require("terminal")
local links = require("links")
local linkmenu = require("linkmenu")
local openlink = require("openlink")
local json = require("json")
local system = require("system")
local chrome = require("theme")
local overlay = require("overlay")
local viewstate = require("viewstate")
local encode = require("onscreen").encode
local decide = require("decide")
local buttons_rules = require("buttons")
local icons = require("icons")
local picture = require("picture")
local facts = require("facts")
local held = require("held")
local topicart = require("topicart")
local voice = require("voice")
local intoview = require("intoview")
local highlight = require("highlight")
-- Topic notifications on this pad (🎯T171); a bundle without the module
-- simply has none.
local has_notice, notice = pcall(require, "topicnotice")
if not has_notice then
	notice = {
		sync = function(_topics: any, _changed: boolean, _front: boolean) end,
		row = function(): any? return nil end,
		action = function(_id: string): boolean return false end,
	}
end

local M = {}

-- What a topic waits for (internal/notify/topics.go).
local WAITING = "waiting_on_owner"
local IN_PROGRESS = "in_progress"
local READY = "result_ready"
-- `done` is the same finished state: the result is the topic's link.
-- (A topic in any state shows its links: link_rows.)

-- What each state is called (for a screen reader: the icon is what is
-- seen), and its colour. The icon's shape tells the states apart without
-- the colour: a question mark, three dots, a tick.
local STATE_LABEL = { [WAITING] = "Waiting for you", [IN_PROGRESS] = "In progress", [READY] = "Result ready" }
local STATE_COLOR = { [WAITING] = "#C2410C", [IN_PROGRESS] = "#52606D", [READY] = "#15803D" }

-- The actions a chip, the panel's close and its option buttons fire.
local PICK_ACTION = "topics.pick"
-- The result button on a finished topic. The index is 1: only the first
-- link is a button. Further links are link nodes the host opens itself.
local RESULT_ACTION = "topics.result"
local CLEAR_ACTION = "topics.clear"
-- A tap on the scrim around the open card. It puts the card away and
-- leaves the shared choice where it is.
local pressed_chip: string? = nil
local strip_order: { any } = {}
local presence_timer: any = nil
local CARD_DISMISS = "topics.card.dismiss"
local CARD_HEAD = "topics.cardhead." -- .<topic id>: the card's heading, held for the link menu
local REPLY_HEAD = "topics.replyhead." -- .<message key>.<topic id>: the same, of a card under a reply
local OPTION_ACTION = "topics.option"
-- The buttons under a reply that names a card (M.reply_cards).
local REPLY_OPTION = "topics.replyopt"
local REPLY_OPEN = "topics.replyopen"
local REPLY_WAKE = "topics.replywake" -- .<message key>.<topic id>: Wake, where Open card would be
local CONFIRM_YES = "topics.confirm.yes"
local CONFIRM_NO = "topics.confirm.no"
-- What this bundle can act on in a topic, told to the daemon with every
-- read of the topics (GET /v1/topics?can=…). A topic that needs something
-- not named here is served in words that say where to answer it instead
-- (notify.ForPad), so a pad is never shown a topic it cannot act on. Name a
-- capability here in the same commit as the module that renders it.
local PAD_CAPABILITIES = "secret_card"
-- A topic's own questions (its asks): an answer's button, the pager's back
-- (up one level of a tree, or the question before) and next.
local ASK_OPTION = "topics.ask"
local ASK_BACK = "topics.ask.back"
local ASK_NEXT = "topics.ask.next"
-- Offers a decided question's answers again, to change the decision.
local ASK_CHANGE = "topics.ask.change"
local ASK_DETAIL_PREFIX = "topics.askdetail"
-- The service reads the three limits below from this embedded module
-- when validating a feed. The pad also caps older, unchecked feeds.
local MAX_ASK_OPTIONS = 6
local PATH_SEP = " › "
-- Touch targets: no control smaller than this, in points, and this far
-- from its neighbour.
local TOUCH_MIN = 48
-- The topic's picture at the head of its open card, in points.
local ART_SIZE = 64
-- A chip's corner radius, and the circle on its top-left corner that shows
-- its state. The circle's centre is on the corner's arc (the owner's
-- placement), CHIP_CORNER - CHIP_CORNER/sqrt(2) in from the top and the
-- left, so it sticks out past both edges by the same STATE_DOT_OVERHANG.
local CHIP_CORNER = 14
local STATE_DOT = 14
local CORNER_ARC = CHIP_CORNER - CHIP_CORNER / math.sqrt(2)
local STATE_DOT_OVERHANG = STATE_DOT / 2 - CORNER_ARC
-- The agent's mark (🎯T156): the topic it marked as under discussion. Its
-- chip carries a light bulb centred on the top-right corner's arc, as the
-- state's circle is on the top-left, and a faint gold tint with a gold edge,
-- in a light and in a dark appearance. The tint brings its own ink: a host's
-- "primary" follows the host's idea of the appearance, which is not always
-- this one (the browser host is always light).
local MARK_SIZE = 18
local MARK_OVERHANG = MARK_SIZE / 2 - CORNER_ARC
local MARK_TINT = { light = "#FFF6D6", dark = "#3B3011" }
local MARK_INK = { light = "#1F2328", dark = "#F6EDD3" }
local MARK_EDGE = { light = "#D9A514", dark = "#B8901F" }
local MARK_BULB = { light = "#E0A100", dark = "#FFD45E" }
local MARK_BASE = { light = "#7A5A00", dark = "#F3E3B0" }
-- A chip is chrome, not conversation (owner, 2026-12-14: the badges "just look
-- like responses"): a darker blue than the sheet it sits on (the chat's pale
-- blue, whose bubbles are white or the accent blue), with its own edge and
-- ink. The sheet is the same pale blue in a light and in a dark appearance,
-- and a host's "background" and "primary" turn dark in the dark one, so the
-- fill and the ink are named here and do not follow the host. The open chip's
-- fill is a little deeper again. Contrast of the ink on each: 10.6 and 9.1.
local CHIP_FILL = "#BFD4F0"
local CHIP_FILL_OPEN = "#A8C3EC"
local CHIP_EDGE = "#8FAED8"
local CHIP_INK = "#142238"
-- Going off now (an applet's alert): orange, the one chip that is. The ink
-- on it contrasts 8.4.
local CHIP_ALERT = "#FFB13D"
local CHIP_ALERT_EDGE = "#C25E00"
-- A theme (kind "theme": a big rock) is this same chip with a warm gold
-- face instead of the blue. Light and dark each have a resting face and a
-- deeper face for the open chip. Ink on them contrasts 10.7 and 9.4 in
-- the light, 8.0 and 9.4 in the dark. The edge, the selection outline and
-- the waiting border stay as they are, so opening a theme or a theme that
-- is waiting is still told by those. The gold is deeper than the
-- under-discussion tint, which remains that mark's own.
local THEME_FILL = { light = "#F3D07A", dark = "#5A4614" }
local THEME_OPEN = { light = "#E4C36E", dark = "#4E3C10" }
local THEME_INK = { light = "#142238", dark = "#F8F1DC" }
-- The repo the topic's work is in (its repo_icon, from the daemon): the
-- repo's own icon in a circle centred on the chip's bottom-left corner arc,
-- as the state's circle is on the top-left, as big as the light bulb so a
-- logo is told at a glance. A wrapped chip's words start clear of it.
local REPO_MARK = MARK_SIZE
-- The logo's width on the mark's 24-point square, just inside the ring.
local REPO_LOGO = 19.4
local REPO_OVERHANG = REPO_MARK / 2 - CORNER_ARC
local REPO_CLEAR = REPO_MARK - REPO_OVERHANG + 2
-- The room every chip keeps above and below its face for the corner marks
-- (the state's circle and the bulb above, the repo icon below), whether or
-- not it carries them: chips with and without marks then sit at one height
-- in a row (owner, 2026-12-13: badges with an icon sat lower than those
-- without; a little more height is worth it).
local CHIP_ROOM_TOP = math.max(STATE_DOT_OVERHANG, MARK_OVERHANG)
local CHIP_ROOM_BOTTOM = REPO_OVERHANG
-- A one-line chip's full height: its face, at least TOUCH_MIN, and the room
-- above and below it. The strip's rows are sized from it, so the band never
-- cuts a chip off.
local CHIP_HEIGHT = TOUCH_MIN + CHIP_ROOM_TOP + CHIP_ROOM_BOTTOM
-- The strip's padding above and below its rows.
local STRIP_PADDING_V = 4
local TOUCH_GAP = 10
-- At most this many options of a topic are shown.
local MAX_OPTIONS = 4
-- How deep follow-up questions go, counting the first.
local MAX_ASK_DEPTH = 4

-- After this many failed reads in a row the strip shows its chips faded:
-- what it shows may be out of date.
local STALE_AFTER = 3
local STALE_OPACITY = 0.55
-- A chip's icon in points, and the most of a title a chip shows, in
-- characters; the panel shows the rest of a title that was cut. A chip is
-- as wide as its text: a frame that caps the text's width makes the iPad
-- host give every chip of the strip the same width and cut the titles
-- short.
local ICON_SIZE = 16
local CHIP_TEXT_SIZE = 15
-- The strip is most recently chosen first (the owner, 2026-12-14:
-- "Selected topics are [no] longer jumping forward in the MRU list"): a
-- topic the owner opens moves to the front, the one the agent marked as
-- under discussion comes next, and the rest keep the agent's order. A
-- topic changing state (asking, answered) moves nothing. The order is a
-- fact of this device (facts.luau, topic_selection), so an upgrade, a
-- restart or leaving the app never resets it.
local SELECTED_FIRST = true

-- Attention. A topic in state waiting_on_owner brings itself up: when
-- nothing is open and the owner is not typing or speaking, the front-most
-- topic that needs attention opens by itself, one at a time. One that stops
-- needing attention folds itself away. The owner can always open and close
-- any topic by hand. When the owner closes the open topic the next one is
-- NOT opened at once (the owner picks it, by tapping); it may open by
-- itself when the sheet is next opened or when a further topic asks. Set
-- CHAIN_OPEN to open the next one straight away instead.
local CHAIN_OPEN = false
-- Only the agent's list can say a topic no longer needs the owner. An answer
-- (an option tapped, or words sent under a topic the owner chose) is history
-- for that question: the same ask does not ask again, not when the topic's
-- timestamp moves and not after a while. A different ask is a new question
-- and does ask. A close by hand, or words sent past a topic that had opened
-- itself, keeps it at the front and marked, and it does not open by itself
-- again for CLOSE_QUIET seconds (or until its ask changes, or the sheet is
-- reopened). Putting a topic away for longer is what Snooze is for.
-- How faint a chip is once its topic is answered and the agent has yet to
-- change it.
local ANSWERED_OPACITY = 0.5
local CLOSE_QUIET = 1800
-- Words sent within this many seconds of a topic opening itself leave it
-- open: the owner had not seen the panel, so they were not talking past it.
local AUTO_UNSEEN = 1
-- How lately a card must have come back to be brought up by itself (ms): a
-- pad that was not running then finds it at the front of the strip.
local ARRIVAL_FRESH = 10 * 60 * 1000
local PANEL_ACTION = "topics.panel"
local CHEVRON_ACTION = "topics.chevron"
local SNOOZED_ACTION = "topics.snoozed" -- the "N snoozed" button: lists them
local WAKE_PREFIX = "topics.wake" -- .<topic id>: ends a snooze early
local WAKE_FAULT_ID = "topics.snoozed.fault" -- the line a failed wake leaves under the list
local SNOOZED_WIDTH_CHROME = 36
-- "Until another topic is resolved…": topics.after.<id> lists the others,
-- topics.afterpick.<other> <id> picks one. A topic id has no space in it.
local AFTER_PREFIX = "topics.after."
local AFTER_PICK = "topics.afterpick."
local AFTER_MENU = "after:" -- snooze_menu while the others are listed
local AFTER_TWO_COLUMNS = 560 -- the list's width from which it takes two
-- The strip is one row of chips, as many as fit the width, with a chevron at
-- its right end when more topics exist than fit; the chevron unfolds it into
-- wrapped rows. When there is more, the next row peeks into view. Chips are at least TOUCH_MIN tall. A chip's width is estimated
-- (measured when the host can) to decide how many fit.
local STRIP_PADDING = 12
local CHIP_GAP = 6
-- The open list's copy of the bar (M.strip): the prefix its ids carry, so no
-- two views on the sheet share one (hosts find a view by its id); the room
-- kept under it, where a tap still puts it away however long it is.
local LIST_PREFIX = "over/"
local LIST_LEAVES = 48
local DEFAULT_STRIP_WIDTH = 360
local ESTIMATED_CHAR_WIDTH = 8.2
-- A chip's words sit CHIP_PAD_H in from its face's sides, the open caret
-- CHIP_SPACING after them; its border is drawn inside the face. The strip
-- lays chips out by the width they are drawn at (chip_width, from these
-- same numbers and the host's text measure), with only a point of slack
-- for a host's rounding, so a chip moves to the next row only when it truly
-- does not fit (owner, 2026-12-13: it wrapped with room for one more).
local CHIP_PAD_H = 8
-- A chip's words are on one line up to CHIP_LINE_MAX points (about the
-- 28 characters a chip used to be cut at); longer, they wrap onto two at
-- most CHIP_WRAP_MAX wide, with CHIP_WRAP_ROOM for where the break falls,
-- and the face's padding above and below is CHIP_PAD_V_WRAPPED so two
-- lines stay inside TOUCH_MIN.
local CHIP_LINE_MAX = 230
local CHIP_WRAP_ROOM = 1.2
local CHIP_PAD_V = 6
local CHIP_PAD_V_WRAPPED = 3
-- A line of a chip's words, in points (15-point text with its leading).
local CHIP_LINE_H = 19
local CHIP_SPACING = 4
local CHIP_SLACK = 1
local OPEN_CARET = "▾"
local DETAIL_PREFIX = "topics.detail"
local DETAIL_TEXT_SIZE = 16

-- What outlives the sheet, and a hot swap: the order topics were last
-- tapped in (ids, front first), what was answered ({key, at}: which
-- question, kept while that question is the one asked), the order topics
-- asked for attention in, and the topics' own questions this pad answered
-- ({[topic id] = {[ask id] = {key, at, path}}}: which question, when, and
-- with what, until the daemon says so for every pad).
local memory: any = { mru = {}, answered = {}, attn = {}, asked = {}, arrived = {}, quiet = {} }

function M.export(): any
	return memory
end

function M.import(saved: any)
	if type(saved) == "table" then
		memory = {
			mru = if type(saved.mru) == "table" then saved.mru else {},
			answered = if type(saved.answered) == "table" then saved.answered else {},
			attn = if type(saved.attn) == "table" then saved.attn else {},
			asked = if type(saved.asked) == "table" then saved.asked else {},
			-- Arrivals already acted on, and the cards asleep for a quiet spell alone.
			arrived = if type(saved.arrived) == "table" then saved.arrived else {},
			quiet = if type(saved.quiet) == "table" then saved.quiet else {},
			-- Questions whose work finished without a tap, by topic id.
			finished = if type(saved.finished) == "table" then saved.finished else {},
		}
	end
end

-- The server stopped asking this question: the work is done. Done was not
-- required. The same question does not ask again; a different one does.
local function finished_prompt(topic: any): boolean
	local done = memory.finished and memory.finished[topic.id]
	return type(done) == "table" and type(topic.ask_key) == "string" and done[topic.ask_key] == true
end

-- The ask and its buttons are a prompt only while this question is still
-- waiting. A finished one stays in the list as history, without the card.
local function show_prompt(topic: any): boolean
	return topic.state == WAITING and not finished_prompt(topic)
end

-- Remember questions that were waiting and are not, so a saved row or a
-- later copy of the same question cannot open the card again.
local function remember_finished(previous: any, list: { any }, snoozed: any)
	memory.finished = memory.finished or {}
	local prev: { [string]: string } = {}
	if type(previous) == "table" then
		for _, topic in previous do
			if type(topic) == "table" and type(topic.id) == "string" and topic.state == WAITING and type(topic.ask_key) == "string" then
				prev[topic.id] = topic.ask_key
			end
		end
	end
	local function keep(id: string, key: string)
		local done = memory.finished[id]
		if type(done) ~= "table" then
			done = {}
			memory.finished[id] = done
		end
		done[key] = true
	end
	local seen: { [string]: boolean } = {}
	for _, topic in list do
		seen[topic.id] = true
		local was = prev[topic.id]
		if was ~= nil and topic.state ~= WAITING then
			keep(topic.id, was)
		end
	end
	-- Snoozing hides an unanswered question. Waking it must restore its options.
	for _, topic in snoozed or {} do
		if type(topic) == "table" and topic.id then seen[topic.id] = true end
	end
	for id, key in prev do
		if not seen[id] then
			keep(id, key)
		end
	end
end

local function now(): number
	return clock.wall()
end

-- Defined below, used above their definitions.
local read_shared: () -> ()
local fold: (t: any) -> ()
local hold: (t: any) -> ()
local note_of: (key: string, quiet: number) -> any

-- What a chip says: the topic's badge (the agent's shortest name for it,
-- "KTR 2.14 release") when it has one, else its title; cut either way.
-- The panel's heading keeps the full title.
-- Never cut: a tappable label is never cut off (owner, 2026-12-13). One
-- too long for a line wraps onto two (chip_lines).
local function chip_text(topic: any): string
	return topic.live_label or topic.badge or topic.title
end

-- Sends a topic's answer (chat.luau gives it in attach): {topic, index,
-- label, words, print}, where topic is the topic as it stood when the
-- option was tapped. It is a send of the turn machine's, by its own
-- identity; the topic is marked answered when it arrives (M.answered).
-- True when it went.
local send_answer: (ans: any) -> boolean = function(_ans: any): boolean
	return false
end

-- The answer to a topic that is on its way or did not get through, as the
-- turn machine holds it: {waiting, failed, answer}, or nil.
local outstanding: (topic_id: string) -> any? = function(_id: string): any?
	return nil
end

-- Whether the owner is in the middle of typing or speaking: nothing opens
-- or closes then.
local is_busy: () -> boolean = function(): boolean
	return false
end

function M.attach(send: (ans: any) -> boolean, busy: () -> boolean, held: ((topic_id: string) -> any?)?)
	send_answer = send
	is_busy = busy
	if held then outstanding = held end
end

function M.shared(c: any): boolean
	return c ~= nil and type(c.topics) == "table" and c.topics.shared == true
end

-- The newest tap on this question and what the service made of it. Both
-- are replica facts, so even a refusal during a restart stays on the card.
local function read_answer_status(id: string, hash: string, include_landed: boolean?): any?
	local taps = facts.query("SELECT id FROM owner_message WHERE topic_id=? AND ask_hash=? ORDER BY pk DESC LIMIT 1", { id, hash })
	if not taps or not taps[1] then return nil end
	local ok, rows = pcall(host.chat_query, "SELECT refused, t3_message_id FROM landing WHERE owner_message=?", { taps[1].id })
	if not ok or not rows or not rows[1] then return { waiting = true } end
	if rows[1].refused ~= "" then return { failed = true, reason = rows[1].refused } end
	if rows[1].t3_message_id == "" then return { waiting = true } end
	return if include_landed then { landed = true } else nil
end

terminal.attach(function(ans: any): boolean
	return send_answer(ans)
end, function(id: string, hash: string): any?
	return read_answer_status(id, hash, true)
end)

-- A button list may ask once per option in one draw. Invalidate the
-- local read when either replica changes, including a new tap here.
local last_status: any = nil
function M.answer_status(id: string, hash: string): any?
	if not hash then return nil end
	if not last_status or last_status.id ~= id or last_status.hash ~= hash then
		last_status = { id = id, hash = hash, value = read_answer_status(id, hash) }
	end
	return last_status.value
end

-- Whether an answer to this topic is on its way: then none of its options
-- can be pressed (one is not sent twice, nor two at once).
local function answering(topic_id: string): boolean
	local o = outstanding(topic_id)
	return o ~= nil and o.waiting == true
end

-- c.topics, on the open chat (so it survives a hot swap with it and goes
-- when the sheet closes):
--   list      {{id, title, state, summary?, ask?, thread?, options?, print}}, as the
--             daemon ordered them; print names the topic as it stands, so
--             a change to it is known
--   version   names the list, so the daemon answers "unchanged"
--   selected  the open topic (it goes the moment the agent's list no
--             longer has it)
--   owned     the open topic is the owner's choice: opened by hand, or one
--             that opened itself and whose panel they then touched. This,
--             and nothing else, is what the agent is told of
--   focus     the id of the topic the agent marked as under discussion
--   hold      {[topic id] = ask_key}: the owner just closed a topic, and
--             nothing opens by itself until a topic asks that is not in
--             this (new to waiting, or its ask changed), or the sheet is
--             opened again
--   chosen    {[topic id] = {label, print}}: the option last accepted,
--             shown until the topic changes
--   (an option sent and not yet settled is the turn machine's: outstanding;
--   answering[topic id] = {waited, ask?, labels?}: tapped, sent, not settled)
--   confirm   {topic, label, send, print}: an option waiting to be
--             confirmed, as it was when tapped: what is sent is these
--             words, not whatever is at that place in the list by then
--             ({topic, ask, hash, labels, send, print} for a question's)
--   flow      {[topic id] = {cursor, paths}}: where the owner is in a
--             topic's questions: the one they moved to (cursor, an ask id;
--             none, the first still open), and in each question's tree the
--             answers picked so far ({[ask id] = {hash, labels}}), which
--             send nothing until the path ends
--   subject   a topic is open (kept for bundles before 🎯T156, which read it)
--   auto      the open topic opened itself (the attention queue), not the owner
--   closed    {[topic id] = {key, at}}: its panel was put away by the owner
--             (closed by hand, or talked past when it had opened itself); it
--             does not open by itself until its ask changes or CLOSE_QUIET
--             seconds pass
--   snoozed   {{id, title, when}}: the topics put away, as the daemon told of them
--   snooze_options  {{id, label, when}}: the snooze menu now; none, no control
--   snoozed_open   the list of snoozed topics is unfolded in the strip
--   fault     words for a snooze or wake the daemon did not take
--   fetching, wait   a request is in flight; reads to sit out before the next
local function topics_of(c: any): any
	if type(c.topics) ~= "table" then
		c.topics = { list = {}, wait = 0, chosen = {}, closed = {} }
	end
	return c.topics
end

-- The options a topic offers, as the pad keeps them.
local function options_of(raw: any): { any }?
	if type(raw) ~= "table" then
		return nil
	end
	local out: { any } = {}
	local seen: { [string]: boolean } = {}
	for i, o in raw do
		if #out >= MAX_OPTIONS then
			break
		end
		if type(o) == "table" and type(o.label) == "string" and o.label ~= "" and type(o.send) == "string" and o.send ~= "" then
			if seen[o.label] then
				-- Two answers with one label cannot be told apart on screen:
				-- the first is shown, the rest are logged and left out. The
				-- log says which answer, never its words: the label is the
				-- owner's to read, and this line reaches the Mac's log.
				if host.event then
					host.event("topics.option_duplicate", "an answer repeats an earlier label and is not shown", { index = i })
				end
			else
				seen[o.label] = true
				table.insert(out, { label = o.label, send = o.send, confirm = o.confirm == true })
			end
		end
	end
	return if #out > 0 then out else nil
end

-- A topic's own questions as the pad keeps them: each {id, label, ask,
-- detail, options, decided, ask_hash, answer}, its answers {label, send,
-- confirm, then}, then the follow-up questions an answer leads to (no id,
-- no ask_hash, no answer: those are the question's at the top). depth
-- counts from 1, the topic's own.
local function asks_of(raw: any, depth: number): { any }?
	if type(raw) ~= "table" or depth > MAX_ASK_DEPTH then
		return nil
	end
	local out: { any } = {}
	local ids: { [string]: boolean } = {}
	for _, a in raw do
		if type(a) == "table" and type(a.ask) == "string" and string.match(a.ask, "%S") then
			local top = depth == 1
			local id = if type(a.id) == "string" and a.id ~= "" then a.id else nil
			if not top or (id and not ids[id]) then
				if id then
					ids[id] = true
				end
				local options: { any } = {}
				local seen: { [string]: boolean } = {}
				if type(a.options) == "table" then
					for _, o in a.options do
						if #options >= MAX_ASK_OPTIONS then
							break
						end
						if type(o) == "table" and type(o.label) == "string" and o.label ~= "" and not seen[o.label] then
							seen[o.label] = true
							table.insert(options, {
								label = o.label,
								send = if type(o.send) == "string" and o.send ~= "" then o.send else o.label,
								confirm = o.confirm == true,
								["then"] = asks_of(o["then"], depth + 1),
							})
						end
					end
				end
				-- A follow-up is reached only by a tap: one with nothing to tap
				-- is not shown (the daemon leaves it out too).
				if top or #options > 0 then
					table.insert(out, {
						id = id,
						label = if type(a.label) == "string" and string.match(a.label, "%S") then a.label else nil,
						ask = a.ask,
						-- One check of a try card: shown with the others, and
						-- its answer can be changed.
						check = top and a.check == true,
						detail = if type(a.detail) == "string" and a.detail ~= "" then a.detail else nil,
						options = options,
						decided = if type(a.decided) == "string" and a.decided ~= "" then a.decided else nil,
						ask_hash = if top and type(a.ask_hash) == "string" then a.ask_hash else nil,
						answer_problem = a.answer_problem,
						answer = if top and type(a.answer) == "string" and a.answer ~= "" then a.answer else nil,
					})
				end
			end
		end
	end
	return if #out > 0 then out else nil
end

-- Where a path of answers has got to in a question's tree: the question
-- asked next (nil when the path has ended it), and how many of the labels
-- were answers to the questions they met. A picked answer's follow-ups are
-- asked in turn, each one's own before the next, before anything that was
-- still to come (the daemon's AskPathEnds walks the same way).
local function walk(ask: any, labels: { string }): (any?, number)
	local pending: { any } = { ask }
	for i, label in labels do
		local q = table.remove(pending, 1)
		if not q then
			return nil, i - 1
		end
		local picked: any = nil
		for _, o in q.options do
			if o.label == label then
				picked = o
				break
			end
		end
		if not picked then
			table.insert(pending, 1, q)
			return q, i - 1
		end
		for j = #(picked["then"] or {}), 1, -1 do
			table.insert(pending, 1, picked["then"][j])
		end
	end
	return pending[1], #labels
end

-- The message an answer to a question sends, as the owner's words: the
-- question's name, then each answer's words along the path (a follow-up
-- with a name of its own says it first). The topic it goes under is named
-- by the send itself.
local function answer_words(ask: any, labels: { string }): string
	local steps: { string } = {}
	local pending: { any } = { ask }
	for _, label in labels do
		local q = table.remove(pending, 1)
		if not q then
			break
		end
		for _, o in q.options do
			if o.label == label then
				table.insert(steps, (if q ~= ask and q.label then q.label .. ": " else "") .. o.send)
				for j = #(o["then"] or {}), 1, -1 do
					table.insert(pending, 1, o["then"][j])
				end
				break
			end
		end
	end
	local name = ask.label or string.match(ask.ask, "^%s*([^\n]*)") or ask.ask
	return name .. ": " .. table.concat(steps, PATH_SEP)
end

-- Where the owner is in a topic's questions (t.flow).
local function flow_of(t: any, topic: any): any
	t.flow = t.flow or {}
	local f = t.flow[topic.id]
	if type(f) ~= "table" then
		f = { paths = {} }
		t.flow[topic.id] = f
	end
	return f
end

local function set_path(t: any, topic: any, ask: any, labels: { string })
	flow_of(t, topic).paths[ask.id] = if #labels > 0 then { hash = ask.ask_hash, labels = labels } else nil
end

-- A repo icon as the daemon gives it ({size, pixels}: size×size "RRGGBBAA"
-- hex, row by row, clear outside the circle) as ops filling a size×size
-- square: one image op where the host can (picture.luau: as a rectangle per
-- run of pixels each chip carried hundreds of ops into every view). nil for
-- one that does not read.
local function repo_drawing(key: string, raw: any): { any }?
	if type(raw) ~= "table" or type(raw.size) ~= "number" or type(raw.pixels) ~= "string" then
		return nil
	end
	local size = math.floor(raw.size)
	return picture.ops("repo:" .. key, size, raw.pixels, 0, 0, size, size)
end


-- Asks the daemon for the list. Called on each read of the thread.
-- Whether this bundle can act on what a topic needs (PAD_CAPABILITIES).
local function can_act(need: string): boolean
	for name in string.gmatch(PAD_CAPABILITIES, "[^,]+") do
		if name == need then
			return true
		end
	end
	return false
end

local apply: (c: any, t: any, res: any, front: boolean) -> ()
local shade_from_replica: (front: boolean) -> ()
local shade_wake: number? = nil

-- Only an explicit action writes this row. The choice is a fact: it
-- survives an upgrade and the service adopts it.
local function pick(t: any, id: string, how: "tap" | "answer"): boolean
	if how ~= "tap" and not (how == "answer" and id == "") then return false end
	if not t.shared and not facts.ready() then return true end
	local at = clock.choice_ms()
	local ok, problem = facts.exec([[INSERT INTO topic_pick(pk, topic_id, at, how) VALUES(1, ?, ?, ?)
		ON CONFLICT(pk) DO UPDATE SET topic_id=excluded.topic_id, at=excluded.at, how=excluded.how]], { id, at, how })
	if not ok then
		t.fault = "Couldn’t save the topic choice. Try again."
		if host.event then host.event("client.error", tostring(problem), {}) end
		return false
	end
	t.replica_key, t.fault = nil, nil
	-- The owner's choice is applied here and now; the shared row catches
	-- up when the service has taken it (see own_choice).
	t.mine, t.shared_at = { topic_id = id, at = at }, at
	t.mine_read, t.pick_unread = true, nil
	return true
end

-- This device's rows of what the owner did about a topic (a pick, a snooze
-- wish, a touch that orders the strip) are acts, not standing choices: each
-- stands for the moment it was made. One that is a stray (clock.luau: dated
-- further ahead than this device can vouch for, because its clock ran fast
-- when it wrote it) was never taken by the service, and taken late, when the
-- service's clock reached its time, it would move the selection, put a topic
-- away or reorder the strip on every device, hours after the owner did it and
-- over whatever they chose since. So a stray act is withdrawn: its row is
-- deleted. Called once the service's rows have been heard (read_feed), and
-- again if the clock is put back while the app runs.
local strays_at: number? = nil
local function withdraw_strays()
	if strays_at == clock.turned_back() or not facts.ready() then return end
	local limit = clock.vouched()
	local gone = 0
	for _, sql in {
		"DELETE FROM topic_pick WHERE at > ?",
		"DELETE FROM snooze_wish WHERE at > ?",
		"DELETE FROM topic_selection WHERE selected_at > ?",
	} do
		local ok, n = facts.exec(sql, { limit })
		if not ok then return end
		gone += tonumber(n) or 0
	end
	strays_at = clock.turned_back()
	if gone > 0 and host.event then
		host.event("client.clock", "withdrew " .. gone .. " topic choices dated ahead of this device's clock", {})
	end
end

-- A time a snoozed card comes back at, as the snoozed list says it.
local function wake_time(at: number): string
	return os.date("%a %H:%M", math.floor(at / 1000))
end

-- The shared topic rows as the service's list: the unsnoozed topics, the
-- snoozed ones and the earliest wake; each snooze's time is heard (clock.heard). A NULL column
-- is omitted by the host, and a nil compared with a number aborts the whole
-- read, so a question sitting in the replica never reaches the strip or the
-- shade; every number here is read as 0 when absent.
--
-- A card is asleep until a time of its own (snoozed_until), or while the
-- service holds it (held.luau): each hold says in its own words what the
-- card waits for, and a card back from one says which (hold_lifted).
local function feed_rows(list: { any }, wall: number): ({ any }, { any }, number?)
	local topics, snoozed = {}, {}
	local holds, back = held.holds(wall), held.back()
	local wake_at: number? = nil
	local heard = 0
	-- How each topic is named where another says it waits for it.
	local names: { [string]: string } = {}
	for _, row in list do
		names[row.id] = if type(row.badge) == "string" and string.match(row.badge, "%S") then row.badge else row.title
		row.resolved = row.state == "done"
	end
	for _, row in list do
		local snoozed_at = if type(row.snoozed_at) == "number" then row.snoozed_at else 0
		local snoozed_until = if type(row.snoozed_until) == "number" then row.snoozed_until else 0
		row.snoozed_until = snoozed_until
		if snoozed_at > heard then heard = snoozed_at end
		local expires_at = if type(row.expires_at) == "number" then row.expires_at else 0
		if expires_at > 0 and expires_at <= wall then
			-- A finished card past its time is gone, not woken: the service
			-- deletes the row, and until that arrives the pad shows nothing of it.
		elseif snoozed_until > wall or holds[row.id] then
			-- Said while it is asleep, for when it comes back (arrive).
			if holds[row.id] and type(row.needs_presence) == "string" and row.needs_presence ~= "" then
				memory.quiet = memory.quiet or {}
				memory.quiet[row.id] = held.quiet(row.needs_presence)
			end
			local timed = snoozed_until > wall
			if timed then wake_at = math.min(wake_at or snoozed_until, snoozed_until) end
			-- What it waits for, each in the hold's own words, and a hold's
			-- deadline beside it: the card is back when all of them are over.
			local why: { string }, on: { string } = {}, {}
			for _, hold in holds[row.id] or {} do
				local said = if type(hold.reason) == "string" then hold.reason else ""
				if hold.ends > 0 then
					wake_at = math.min(wake_at or hold.ends, hold.ends)
					said = if said ~= "" then said .. " or " .. wake_time(hold.ends) else "until " .. wake_time(hold.ends)
				end
				if said ~= "" then table.insert(why, said) end
				if type(hold.waits_for) == "string" and hold.waits_for ~= "" then table.insert(on, hold.waits_for) end
			end
			local when = if timed then wake_time(snoozed_until) else ""
			-- A finished card's snooze ends with the card leaving for good.
			local goes = if type(row.expires_at) == "number" and row.expires_at > 0 then row.expires_at else nil
			table.insert(snoozed, { id = row.id, title = row.title, badge = names[row.id], when = when, goes = goes,
				why = table.concat(why, ", and "), waits = on, resolved = row.resolved,
				expert = type(row.specialist_id) == "string" and row.specialist_id ~= "" })
		else
			-- Why a card that was held is here: what it waited for happened.
			row.here = if back[row.id] then table.concat(back[row.id], " and ") else nil
			row.wake_problem = if type(row.wake_problem) == "string" and row.wake_problem ~= "" then row.wake_problem else nil
			local ask_hash = if type(row.ask_hash) == "string" then row.ask_hash else ""
			row.answered = ask_hash ~= "" and row.answered_hash == ask_hash
			row.repo_icon = row.icon
			row.links = if type(row.links) == "string" then json.decode(row.links) else nil
			row.asks = if type(row.asks) == "string" then json.decode(row.asks) else nil
			row.options = if type(row.options) == "string" then json.decode(row.options) else nil
			row.secret = if type(row.secret) == "string" then json.decode(row.secret) else nil
			if type(row.needs) == "string" and row.needs ~= "" and not can_act(row.needs) then
				local fb = if type(row.fallback) == "string" then json.decode(row.fallback) or {} else {}
				if type(fb.title) == "string" and fb.title ~= "" then row.title = fb.title end
				row.summary, row.ask, row.detail = fb.summary, fb.ask, fb.detail
				row.asks, row.options, row.secret = nil, nil, nil
			end
			table.insert(topics, row)
		end
	end
	clock.replicated("topic_snooze", heard)
	return topics, snoozed, wake_at
end

local function read_feed(c: any, t: any, front: boolean, source: any): boolean
	read_shared()
	local ok, rows = pcall(host.chat_query, "SELECT topic_id, at, how FROM topic_selected WHERE pk = 1", {})
	if not ok or type(rows) ~= "table" then return false end
	-- The service's choice and its time: heard, so that a tap here is dated
	-- later than it whatever this device's clock says.
	local selected = rows[1] or { topic_id = "", at = 0 }
	clock.replicated("topic_selected", selected.at)
	-- A replacement starts with a readable chat replica while the device
	-- tables are still opening. Reconcile the local tap as soon as they
	-- open, even if the shared selection never changes (offline upload).
	if not facts.ready() and not facts.unsupported() and not t.awaiting_pick then
		t.awaiting_pick = true
		facts.when_ready(function()
			t.awaiting_pick, t.replica_key = nil, nil
			if S.chat == c and c.topics == t then M.refresh(c) end
		end)
	end
	-- A clock put back is a change too: rows this device wrote while it ran
	-- fast are strays now, and are withdrawn below.
	local key = tostring(source.version) .. "|" .. tostring(selected.at) .. "|" .. selected.topic_id .. "|" .. clock.turned_back()
	local wall = clock.wall_ms()
	if key == t.replica_key and not t.pick_unread and (not t.wake_at or t.wake_at > wall) then
		-- Even an unchanged read repairs a missed alert cancellation.
		notice.sync(t.list or {}, false, front)
		return true
	end
	-- Read the row by name. Older replicas can lack optional metadata like kind.
	local got, list = pcall(host.chat_query, "SELECT * FROM topic ORDER BY ord", {})
	if not got or type(list) ~= "table" then return false end
	M.pad_cards = if list[1] then list[1].ephemeral ~= nil else pcall(host.chat_query, "SELECT ephemeral FROM topic LIMIT 0", {})
	local topics, snoozed, wake_at = feed_rows(list, wall)
	t.wake_at = wake_at
	-- The service's selection, snoozes and order have been heard: this
	-- device's own rows can be judged against them.
	withdraw_strays()
	links.configure(json.decode(source.links))
	t.shared, t.replica_key, t.failures = true, key, if source.error ~= "" then STALE_AFTER else 0
	local arrivals = held.arrivals()
	-- Heard, so that a choice made after a card came back is dated after it.
	local newest = 0
	for _, at in arrivals do newest = math.max(newest, at) end
	clock.replicated("hold_lifted", newest)
	local present, expires = held.present(wall)
	if presence_timer then
		host.cancel(presence_timer)
		presence_timer = nil
	end
	if expires and host.after then
		presence_timer = host.after((expires - wall) / 1000, function()
			-- This read expires the current lease and arms the next one.
			presence_timer = nil
			t.replica_key = nil
			M.on_chat(nil)
		end)
	end
	apply(c, t, { topics = topics, version = source.version, focus = source.focus, selection = selected, arrivals = arrivals,
		present = present, snoozed = snoozed, snooze_options = json.decode(source.snooze_options), icons = json.decode(source.icons) }, front)
	return true
end

-- The topics from the chat replica (🎯T179): the daemon's chat-pipe tables,
-- synced to this pad. Applied when they differ from what was last applied;
-- true while the replica holds the topics.
local function read_replica(c: any, t: any, front: boolean): boolean
	if not S.can("chat_replica") or not host.chat_query then
		return false
	end
	local info = if host.chat_info then host.chat_info() else nil
	if type(info) == "table" and info.refused then
		links.configure(nil)
		return false
	end
	local current, feed = pcall(host.chat_query, "SELECT configured, version, error, snooze_options, focus, icons, links FROM topic_source WHERE pk = 1", {})
	if current and type(feed) == "table" then
		if feed[1] then
			return read_feed(c, t, front, feed[1])
		end
		-- The query ran, so the table is there: an empty new replica holds
		-- no topics. A missing table is an error from the query.
		t.shared, t.replica_key = true, nil
		apply(c, t, { topics = {} }, front)
		return true
	end
	-- A missing table is an error from the query: the service has not
	-- written its tables yet, and the strip waits for them.
	return false
end

-- Takes what the daemon says the topics are, from the chat replica
-- (🎯T179), into the strip.

-- Links a pad may show: an object with a label and an http(s) URL, or an
-- address of a thing in another app (app:gmail/thread/.., applink.luau). The
-- service drops the rest before it writes the row; a row from an older
-- service is held to the same rule here, without a log (the service is
-- the one that says what it dropped).
local function kept_links(raw: any): { any }?
	if type(raw) ~= "table" then
		return nil
	end
	local out: { any } = {}
	for _, item in raw do
		if type(item) == "table" and type(item.label) == "string" and string.match(item.label, "%S")
			and type(item.url) == "string" and (links.allowed(item.url) or links.app(item.url)) then
			-- open: true is the topic's wish that choosing it opens the page
			-- (openlink.luau). Only an https address can.
			table.insert(out, { label = item.label, url = item.url, open = if item.open == true and openlink.site(item.url) ~= nil then true else nil })
		end
	end
	return if #out > 0 then out else nil
end

-- The popup is local memory. Nil means it follows the selection (the card
-- is up). False means the owner put the card away; the shared choice stays.
local function show_card(t: any)
	t.card, t.snooze_menu = nil, nil
end

-- Puts the open list of topics away. It lies over the chat (M.strip), so
-- nothing under it moves.
local function fold_list(t: any)
	t.expanded, t.snoozed_open = false, false
end

-- One rule for every writer of the shared selection (the owner,
-- 2026-12-18: "Why does tarnby work topic force itself to the front?"): a
-- choice stands until a later choice replaces it. The owner's own tap or
-- close here is later than every shared row this pad has seen, so a row
-- older than it is the service not having taken it yet, never a reason to
-- go back. It stops standing when the service's row is as new or newer
-- (taken, or chosen later elsewhere), or when its topic has left the list
-- (the service refuses a pick of a topic it no longer shows). Held in
-- memory, and read again from the device's own pick on a restart.
local function own_choice(t: any, list: { any }, row: any): any
	if t.mine == nil and t.shared and not t.mine_read then
		local rows = facts.query("SELECT topic_id, at FROM topic_pick WHERE pk = 1 AND how IN ('tap','answer')", {})
		t.mine_read = rows ~= nil
		t.pick_unread = rows == nil and not facts.unsupported()
		local r = rows and rows[1]
		-- Kept: the next pick is later than it. A stray is no choice (withdraw_strays).
		if r and type(r.at) == "number" and r.at > 0 and clock.kept(r.at) then t.mine = { topic_id = r.topic_id or "", at = r.at } end
	end
	-- A pick made while the clock ran fast, when the clock has since been put
	-- back, is a stray like its row: it no longer stands over the service's.
	if type(t.mine) == "table" and clock.stray(t.mine.at) then t.mine = nil end
	local mine = t.mine
	if type(row) ~= "table" or type(mine) ~= "table" then return row end
	if row.at >= mine.at then
		t.mine = nil
		return row
	end
	if mine.topic_id ~= "" then
		local listed = false
		for _, topic in list do
			if topic.id == mine.topic_id then listed = true break end
		end
		if not listed then
			t.mine = nil
			return row
		end
	end
	return mine
end

-- A topic as the pad keeps it, from the service's row. One mapping for the
-- strip and the shade, so the two cannot disagree about a question.
-- shared: the row came from the shared replica; selection: its open pick.
local function make_topic(raw: any, shared: boolean, selection: any, icons: any): any
	if raw.state == "done" then
		raw.state = READY
	end
	local topic: any = {
		id = raw.id,
		purpose = raw.purpose,
		ephemeral = raw.ephemeral == 1 or raw.ephemeral == true,
		action = if raw.ephemeral == 1 and type(raw.action) == "string" then raw.action else "",
		severity = raw.severity,
		-- Only the replica says the owner has opened this topic.
		-- A local automatic preview must leave its alert up.
		shared_open = shared and selection ~= nil and selection.topic_id == raw.id,
		title = raw.title,
		-- The chip's short name, when the agent gave one.
		badge = if type(raw.badge) == "string" and string.match(raw.badge, "%S") then raw.badge else nil,
		-- Its own symbol (an emoji), when the agent gave one: what stands
		-- for it where there is no room for words (nowplaying.luau, a car's
		-- screen).
		symbol = if type(raw.symbol) == "string" and string.match(raw.symbol, "%S") then raw.symbol else nil,
		state = if STATE_LABEL[raw.state] then raw.state else IN_PROGRESS,
		summary = if type(raw.summary) == "string" and raw.summary ~= "" then raw.summary else nil,
		ask = if type(raw.ask) == "string" and raw.ask ~= "" then raw.ask else nil,
		specialist_problem = raw.specialist_problem,
		specialist = if type(raw.specialist_id) == "string" and raw.specialist_id ~= "" then {
			id = raw.specialist_id, title = raw.specialist_title, model = raw.specialist_model,
			provider = raw.specialist_provider, binding = raw.specialist_binding, link = raw.specialist_link,
		} else nil,
		thread = if type(raw.thread) == "string" and raw.thread ~= "" then raw.thread else nil,
		-- Markdown for the owner to decide from; display only, and
		-- not in the print or ask_key below.
		detail = if type(raw.detail) == "string" and raw.detail ~= "" then raw.detail else nil,
		options = options_of(raw.options),
		-- Its own questions, each answered on its own; a topic with
		-- them has no answers of its own.
		asks = asks_of(raw.asks, 1),
		-- Its repo's icon, as the daemon found it: {key, size, ops}.
		repo_icon = nil,
		-- The daemon's word that the owner answered it as it stands.
		answered = raw.answered == true,
		answered_hash = raw.answered_hash,
		answer_problem = raw.answer_problem,
		snoozed_until = raw.snoozed_until,
		-- What this card waited for that has happened ("you're at the Mac").
		here = if type(raw.here) == "string" then raw.here else nil,
		-- The service's word that it cannot tell when this card was to wait.
		wake_problem = if type(raw.wake_problem) == "string" and raw.wake_problem ~= "" then raw.wake_problem else nil,
		resolved = raw.resolved == true,
		-- The daemon's name for the question as shown: sent back with
		-- an answer or a snooze, so neither lands on a later question.
		ask_hash = if type(raw.ask_hash) == "string" then raw.ask_hash else nil,
		push_key = if type(raw.push_key) == "string" and raw.push_key ~= "" then raw.push_key else nil,
		-- The daemon's own: the T3 secret card this topic stands for
		-- (🎯T176), answered in a private card (secrets.luau).
		secret = if type(raw.secret) == "table" and type(raw.secret.item_id) == "string"
			then { thread_id = raw.secret.thread_id, item_id = raw.secret.item_id }
			else nil,
		-- http(s) links only. The service has already dropped the
		-- rest; this is the same rule for a row that skipped it.
		links = kept_links(raw.links),
		-- A big rock. Anything else, including a missing kind, is
		-- an ordinary discussion. The service stores the field as
		-- the file has it; only "theme" changes the chip.
		kind = if raw.kind == "theme" then "theme" else nil,
	}
	if topic.asks then
		topic.options = nil
	end
	-- Where the owner has to be for it (the topic file's word; here_cards).
	topic.needs_presence = if type(raw.needs_presence) == "string" and raw.needs_presence ~= "" then raw.needs_presence else nil
	local labels: { string } = {}
	for _, o in topic.options or {} do
		table.insert(labels, o.label .. "=" .. o.send)
	end
	-- The questions by the daemon's names for them (which cover
	-- their answers and follow-ups), and what the agent says is
	-- decided.
	local questions: { string } = {}
	local decided: { string } = {}
	for _, a in topic.asks or {} do
		table.insert(questions, a.id .. "=" .. tostring(a.ask_hash))
		table.insert(decided, tostring(a.decided))
	end
	topic.print = table.concat({ topic.state, tostring(topic.summary), tostring(topic.ask), table.concat(labels, ";"),
		table.concat(questions, ";"), table.concat(decided, ";") }, "|")
	-- What the owner was asked, and what they could answer: the
	-- content that decides whether an answer, a "Not now" or a
	-- close still stands. Not the summary.
	topic.ask_key = tostring(topic.ask) .. "|" .. table.concat(labels, ";") .. (if #questions > 0 then "|" .. table.concat(questions, ";") else "")
	-- The question an answer was given to.
	topic.answer_key = if shared then topic.ask_hash else topic.ask_key
	-- The service files each repo's logo under the repo as the topic names it
	-- (repoicons.go); a repo_icon on the row names another.
	local name = if type(raw.repo_icon) == "string" and raw.repo_icon ~= "" then raw.repo_icon else raw.repo
	if type(name) == "string" and name ~= "" and type(icons) == "table" then
		local icon = icons[name]
		-- v changes with the picture, so a changed logo is encoded and drawn again.
		local key = if type(icon) == "table" then name .. "@" .. tostring(icon.v) else name
		local ops = repo_drawing(key, icon)
		if ops then
			topic.repo_icon = { key = key, size = icon.size, ops = ops,
				name = if type(raw.repo) == "string" then string.match(raw.repo, "([^/]+)$") else nil }
		end
	end
	return topic
end

function apply(c: any, t: any, res: any, front: boolean)
	if res.unchanged == true then
		notice.sync(t.list or {}, false, front)
		return
	end
	local list: { any } = {}
	if type(res.topics) == "table" then
		for _, raw in res.topics do
			if type(raw) == "table" and type(raw.id) == "string" and type(raw.title) == "string" then
				table.insert(list, make_topic(raw, true, res.selection, res.icons))
			end
		end
	end
	local previous = t.list
	t.list, t.listed = list, true
	remember_finished(previous, list, res.snoozed)
	t.version = if type(res.version) == "string" then res.version else nil
	-- A changed list reconciles here. Cache hits reconcile in the reader.
	notice.sync(list, true, front)
	-- What is put away, and the menu to put more away with.
	local snoozed: { any } = {}
	if type(res.snoozed) == "table" then
		for _, raw in res.snoozed do
			if type(raw) == "table" and type(raw.id) == "string" and type(raw.title) == "string" then
				table.insert(snoozed, { id = raw.id, title = raw.title, badge = raw.badge, waits = raw.waits, resolved = raw.resolved,
					when = if type(raw.when) == "string" then raw.when else "",
					goes = if type(raw.goes) == "number" then raw.goes else nil,
					why = if type(raw.why) == "string" then raw.why else "" })
			end
		end
	end
	t.snoozed = snoozed
	t.arrivals = res.arrivals or {}
	t.present = res.present or {}
	if #snoozed == 0 then
		t.snoozed_open = false
	end
	local choices: { any } = {}
	if type(res.snooze_options) == "table" then
		for _, raw in res.snooze_options do
			if type(raw) == "table" and type(raw.id) == "string" and type(raw.label) == "string" then
				table.insert(choices, { id = raw.id, label = raw.label, when = if type(raw.when) == "string" then raw.when else "" })
			end
		end
	end
	t.snooze_options = choices
	-- The agent's mark (none from a daemon before it).
	t.focus = if type(res.focus) == "string" and res.focus ~= "" then res.focus else nil
	-- The chosen topic follows the list while it is on it, and goes the
	-- moment it is not, whatever state it was in: selected, open or
	-- half-way through a confirmation, it is gone from the pad as it is
	-- from the agent's list.
	if t.selected then
		local still: any = nil
		for _, topic in list do
			if topic.id == t.selected.id then
				still = topic
				break
			end
		end
		if still then
			t.selected = still
		else
			-- Put to sleep and not closed by the owner (the Mac was locked):
			-- nothing else comes up in its place.
			for _, away in snoozed do
				if away.id == t.selected.id then
					hold(t)
					break
				end
			end
			fold(t)
			t.pending = nil
		end
	end
	-- Applying a remote pick never writes another pick. A clear also
	-- suppresses automatic reopening of the same waiting question.
	local row = own_choice(t, list, res.selection)
	if type(row) == "table" then
		local changed = t.shared_at ~= row.at or (not t.auto and (t.selected and t.selected.id or "") ~= row.topic_id)
		t.shared_at = row.at
		if changed then
			fold(t)
			if row.topic_id == "" then
				if row.at > 0 then hold(t) end
			else
				for _, topic in list do
					if topic.id == row.topic_id then
						t.selected, t.subject, t.hold = topic, true, nil
						t.auto, t.owned = false, true
						t.opened_at = now()
						if row.how == "message" then
							-- The agent's correction of the owner's newest
							-- message moved the topic (service followCorrection):
							-- only which topic the next message belongs to. Its
							-- card stays shut, and the strip is as it was.
							t.card = false
						else
							show_card(t)
						end
						break
					end
				end
			end
		end
	end
	M.step(c)
	if host.invalidate then
		host.invalidate()
	end
end

-- Only messages the foreground chat took into the transcript count.
-- The page cursor also covers invisible T3 items and is not a seen position.
local shown, was_front = -1, nil
local function observe_view(c: any, front: boolean)
	if c.specialist then return end
	local position = shown
	if front then
		for _, m in c.messages or {} do
			if type(m.position) == "number" then position = math.max(position, m.position) end
		end
	end
	if (position == shown and was_front == front) or not facts.ready() then return end
	local ok, err = facts.exec([[INSERT INTO device_view(pk, seen_position, updated_at, foreground) VALUES(1, ?, ?, ?)
		ON CONFLICT(pk) DO UPDATE SET seen_position=max(device_view.seen_position, excluded.seen_position),
		updated_at=excluded.updated_at, foreground=excluded.foreground
		WHERE device_view.seen_position < excluded.seen_position OR device_view.foreground != excluded.foreground]],
		{ position, clock.wall_ms(), if front then 1 else 0 })
	if ok then
		shown, was_front = position, front
	elseif host.event then
		host.event("client.error", tostring(err), {})
	end
end

local last_front, last_chat, last_written = nil, nil, nil
local function visibility(front: boolean, chat: boolean)
	if not host.pad_state then return end
	local at = now()
	if last_front == front and last_chat == chat and last_written and at - last_written < 20 then
		return
	end
	host.pad_state("visibility", { front = front, chat = chat, caps = PAD_CAPABILITIES })
	last_front, last_chat, last_written = front, chat, at
end

function M.observe(c: any)
	observe_view(c, S.lifecycle == nil or S.lifecycle == "active")
end

function M.refresh(c: any, before_transcript: boolean?)
	if not c or not c.mirror then
		return
	end
	local t = topics_of(c)
	-- front=1: the chat is open and the app in front, so this pad is
	-- showing the topics and the daemon need not push them to it (🎯T171).
	local front = S.lifecycle == nil or S.lifecycle == "active"
	if not before_transcript then observe_view(c, front) end
	visibility(front, true)
	terminal.read()
	if host.pad_state and S.can("chat_replica") and host.chat_query then
		read_replica(c, t, front)
	end
end
-- The shade from the shared replica alone, for when the chat view has not
-- attached. A question waiting in the replica is an alert whatever the
-- screen is doing: the process may have started with it already stored,
-- or the service may not yet have said which thread the chat shows. Only
-- the shared rows are read; an older replica without them leaves the shade
-- to the view's own read.
local shade_key: string? = nil
local shade_list: { any } = {}
function shade_from_replica(front: boolean)
	if not S.can("chat_replica") or not host.chat_query then
		return
	end
	local info = if host.chat_info then host.chat_info() else nil
	if type(info) == "table" and info.refused then
		return
	end
	local ok, feed = pcall(host.chat_query, "SELECT version FROM topic_source WHERE pk = 1", {})
	if not ok or type(feed) ~= "table" then
		return
	end
	local got, sel = pcall(host.chat_query, "SELECT topic_id, at FROM topic_selected WHERE pk = 1", {})
	local selected = if got and type(sel) == "table" and sel[1] then sel[1] else { topic_id = "", at = 0 }
	local version = if feed[1] then tostring(feed[1].version) else ""
	local key = version .. "|" .. tostring(selected.at) .. "|" .. tostring(selected.topic_id)
	local wall = clock.wall_ms()
	if key == shade_key and not (shade_wake ~= nil and shade_wake <= wall) then
		notice.sync(shade_list, false, front)
		return
	end
	local rows: any = {}
	if feed[1] then
		local okT, list = pcall(host.chat_query, "SELECT * FROM topic ORDER BY ord", {})
		if not okT or type(list) ~= "table" then
			return
		end
		rows = list
	end
	local topics, _, wake_at = feed_rows(rows, wall)
	local out: { any } = {}
	for _, raw in topics do
		if type(raw) == "table" and type(raw.id) == "string" and type(raw.title) == "string" then
			table.insert(out, make_topic(raw, true, selected, nil))
		end
	end
	shade_key, shade_list, shade_wake = key, out, wake_at
	notice.sync(out, true, front)
end

-- The chat replica changed (app.on_chat, 🎯T179): the strip shows it now.
function M.on_chat(info: any)
	last_status = nil
	if type(info) == "table" and info.refused then
		links.configure(nil)
	end
	local c = S.chat
	local front = S.lifecycle == nil or S.lifecycle == "active"
	if not c or not c.mirror then
		-- The chat view has not attached (it is still asking the service
		-- which thread it shows, or the service is out of reach). The shade
		-- still follows the replica.
		shade_from_replica(front)
		return
	end
	if read_replica(c, topics_of(c), front) and host.invalidate then
		host.invalidate()
	end
end

-- The app came forward or went away: the daemon is told at once whether
-- this pad is showing the topics, so it pushes them only where they are
-- not on screen.
function M.on_lifecycle(_state: string)
	if _state ~= "active" then pressed_chip = nil end
	if S.platform == "mac" and S.app_cli == "jevons" and _state == "active" then
		notice.shown()
	end
	local c = S.chat
	if c and c.mirror then
		M.refresh(c)
	else
		visibility(_state == "active", false)
	end
end

-- The topic a message names: none (🎯T156). Typed or dictated words name
-- no topic, whatever is open; the agent knows the chosen topic from the
-- service's notes, as a hint. Only an answer names its topic, and carries it
-- itself (send_answer). Kept for a chat module that still asks.
-- (Words written with a card chosen are still *about* it: that is the
-- snapshot's, below.)
function M.conversation(c: any): any?
	local t = c.topics
	if t and t.selected and t.owned and not t.auto then
		return t.selected.specialist
	end
	return nil
end

function M.selected(_c: any): any?
	return nil
end

-- The open topic as it stands at the moment a send of the draft begins
-- (turn.luau keeps it with the send; the daemon is not told it): its id
-- and title, the question it was asking and the daemon's name for that
-- question, and whether the owner chose the topic or it had opened
-- itself. What the send does to the topic when it arrives (M.sent) is
-- decided by this, not by what the topic has become since. Nil when
-- nothing is open, or what is open opened itself so lately that the owner
-- cannot have seen it.
function M.snapshot(c: any): any?
	local t = c and c.topics
	if type(t) ~= "table" or not t.selected then
		return nil
	end
	local topic = t.selected
	-- A card raised by the service (a notice, a warning, a request) is a topic
	-- like any other for what a message is about, a divider and the agent's
	-- [topic <id>] line: one identity namespace (the owner, 2026-12-23: "the
	-- topic should have changed proactively because I selected it"). It has
	-- no question to answer, so M.sent leaves it alone.
	if t.auto and t.opened_at and now() - t.opened_at >= 0 and now() - t.opened_at < AUTO_UNSEEN then
		return nil
	end
	return {
		id = topic.id,
		title = topic.title,
		-- What the agent is told it was about: the badge the owner sees.
		name = chip_text(topic),
		waiting = topic.state == WAITING,
		ask_hash = topic.ask_hash,
		answer_key = topic.answer_key,
		ask_key = topic.ask_key,
		chosen = t.owned == true,
		ephemeral = topic.ephemeral == true,
	}
end

-- The order topics were chosen in, one order across the owner's devices
-- (the owner, 2026-12-14: "Pippa and fold are just two views onto the same
-- conversational flow"). shared is the service's topic_choice, the latest
-- choice of each topic on any device; own is this device's topic_selection,
-- which the service takes up, so a tap moves its chip at once. Both are
-- facts on sqlpipe; memory.mru is only what they say, most recent first.
local own: { [string]: number } = {}
local shared: { [string]: number } = {}
local own_read = false
local latest_choice = 0

local function rebuild_mru()
	local at: { [string]: number } = {}
	for id, when in shared do
		at[id] = when
	end
	for id, when in own do
		if (at[id] or 0) < when then
			at[id] = when
		end
	end
	local ids: { string } = {}
	latest_choice = 0
	for id, when in at do
		table.insert(ids, id)
		latest_choice = math.max(latest_choice, when)
	end
	table.sort(ids, function(a: string, b: string): boolean
		if at[a] ~= at[b] then
			return at[a] > at[b]
		end
		return a < b
	end)
	memory.mru = ids
end

local function read_own()
	if own_read or not facts.ready() then
		return
	end
	local rows = facts.query("SELECT topic_id, selected_at FROM topic_selection", {})
	if rows == nil then
		return
	end
	own_read = true
	for _, row in rows do
		local when = tonumber(row.selected_at) or 0
		-- A stray orders nothing (withdraw_strays deletes its row).
		if type(row.topic_id) == "string" and clock.kept(when) then
			own[row.topic_id] = when
		end
	end
	rebuild_mru()
end

-- The shared order as the chat replica holds it now.
function read_shared()
	local ok, rows = pcall(host.chat_query, "SELECT topic_id, selected_at FROM topic_choice", {})
	if not ok or type(rows) ~= "table" then
		return
	end
	local next_shared: { [string]: number } = {}
	local heard = 0
	for _, row in rows do
		local when = tonumber(row.selected_at) or 0
		if type(row.topic_id) == "string" then
			next_shared[row.topic_id] = when
		end
		if when > heard then heard = when end
	end
	clock.replicated("topic_choice", heard)
	shared = next_shared
	read_own()
	rebuild_mru()
end

-- Moves a topic to the front: the owner chose it, here, now, later than
-- every choice this device has seen on any device (clock.choice_ms).
local function touch(id: string)
	read_own()
	local at = clock.choice_ms()
	own[id] = at
	rebuild_mru()
	facts.exec("INSERT INTO topic_selection (topic_id, selected_at) VALUES (?, ?) ON CONFLICT(topic_id) DO UPDATE SET selected_at = excluded.selected_at",
		{ id, at })
end

-- Whether a note of what the owner did about a topic ({key, at}) still
-- stands: it was about this key. quiet, when given, is how long a close
-- stays shut. An answer passes no quiet: the same question stays answered.
-- A note from the future (the clock began again) or in an older bundle's
-- form (bare words) does not stand: in doubt, the topic asks.
local function stands(note: any, key: string, quiet: number?): boolean
	if type(note) ~= "table" or note.key ~= key or type(note.at) ~= "number" then
		return false
	end
	local age = now() - note.at
	if age < 0 then
		return false
	end
	if quiet == nil then
		return true
	end
	return age < quiet
end

-- A note of what the owner did, made now. A quiet schedules a redraw when
-- it runs out. An answer has none: it does not expire.
function note_of(key: string, quiet: number?): any
	if quiet ~= nil and host.after and host.invalidate then
		host.after(quiet + 0.5, function()
			host.invalidate()
		end)
	end
	return { key = key, at = now() }
end

-- The answer that stands to one of a topic's questions, as its path in
-- words: this pad's own, just sent and not yet confirmed by the daemon, or
-- the daemon's (every pad's, across restarts). It ends when the question
-- changes, not after a while.
local function ask_answer(topic: any, ask: any): string?
	local mine = memory.asked[topic.id]
	local note = if type(mine) == "table" then mine[ask.id] else nil
	if stands(note, tostring(ask.ask_hash)) and type(note.path) == "string" then
		if not ask.check then
			return note.path
		end
		-- A check's answer can be changed from any pad: this pad's own note
		-- speaks only while its tap is on the way, or before the daemon has
		-- said anything. One that did not get through does not speak at all.
		local status = M.answer_status(topic.id, ask.ask_hash)
		if not (status and status.failed) and (status or ask.answer == nil) then
			return note.path
		end
	end
	return ask.answer
end

-- Whether one of a topic's questions is still asking: the agent has not
-- recorded it decided, and the owner has not just answered it.
local function ask_open(topic: any, ask: any): boolean
	return ask.decided == nil and ask_answer(topic, ask) == nil
end

-- Whether the owner has answered the topic as it stands: the daemon says so
-- (it keeps answers for every pad, across restarts), or this pad has just
-- sent one and the daemon has not said yet. The same question stays
-- answered. A different ask asks. A topic with questions of its own is
-- answered once none of them is still asking.
local function answered(topic: any): boolean
	if topic.answered == true or stands(memory.answered[topic.id], topic.answer_key) then
		return true
	end
	if topic.asks then
		for _, a in topic.asks do
			if ask_open(topic, a) then
				return false
			end
		end
		return true
	end
	return false
end

-- Whether a topic is asking for the owner now: the agent says it waits on
-- them, they have not just answered it, and the work has not finished.
local function needs(topic: any): boolean
	return show_prompt(topic) and not answered(topic)
end

-- Whether an agent is held up until the owner acts: its question, or a
-- private request, which T3 ends if it is left. A private one never opens by
-- itself, so its chip and the folded strip have to say it is there.
local function waits(topic: any): boolean
	return needs(topic) or topic.action == "private"
end

-- How a topic stands, read in one place by its chip and its panel so that
-- they never differ: one the owner has answered and the agent has not yet
-- replied to is in progress, whatever the list still says.
local function shown_state(topic: any): string
	if topic.state == WAITING and not needs(topic) then
		return IN_PROGRESS
	end
	return topic.state
end

-- The state in words: an answered topic says so, where in progress would
-- leave the owner unsure what became of their tap.
local function purpose(topic: any): string
	if topic.ephemeral then return topic.purpose end
	if shown_state(topic) == WAITING then return if topic.purpose == "try" then "try" else "answer" end
	if shown_state(topic) == READY then return "result" end
	return if topic.kind == "theme" then "theme" else "work"
end

local purpose_words = { try = "Try it", warning = "Warning", entry = "Input needed", theme = "Theme", answer = "Waiting for you", result = "Result ready", work = "In progress" }
local function state_words(topic: any): string
	if topic.severity == "critical" then return "Critical warning" end
	if topic.ephemeral then return purpose_words[topic.purpose] or "In progress" end
	if topic.answered or (show_prompt(topic) and answered(topic)) then
		return "Answered"
	end
	if purpose(topic) == "try" then return purpose_words.try end
	return STATE_LABEL[shown_state(topic)] or STATE_LABEL[IN_PROGRESS]
end

-- Whether the owner has lately put this topic's panel away: it asks still
-- (front, marked), but does not open by itself.
local function shut(t: any, topic: any): boolean
	return stands(t.closed[topic.id], topic.ask_key, CLOSE_QUIET)
end

-- A close is about a topic that is waiting. An answer is history for the
-- question, and stays when the topic leaves and the same question comes
-- back. Dropping it is what brought a finished choice back.
local function forget_stale(t: any)
	local state: { [string]: string } = {}
	for _, topic in t.list do
		state[topic.id] = topic.state
	end
	for id in t.closed do
		if state[id] ~= WAITING then
			t.closed[id] = nil
		end
	end

end

-- What every waiting topic is asking now: the owner has closed the open
-- topic, and nothing opens by itself until one of these changes or another
-- topic joins them (unless CHAIN_OPEN).
local function hold_now(t: any): any?
	if CHAIN_OPEN then
		return nil
	end
	local keys: { [string]: string } = {}
	for _, topic in t.list do
		if topic.state == WAITING then
			keys[topic.id] = topic.ask_key
		end
	end
	return keys
end

-- Folding is local presentation, including on refresh and failed sends.
function fold(t: any)
	t.selected, t.confirm, t.auto, t.subject, t.owned = nil, nil, false, false, false
	t.card, t.voice_menu = nil, nil
end

-- Whether the topic card is on screen. The selection can stand without it.
function M.card_open(): boolean
	local t = S.chat and S.chat.topics
	return type(t) == "table" and t.selected ~= nil and t.card ~= false
end

-- Puts the card away without writing a choice. The next message is still
-- about the selected topic; only Close topic, or a second tap on its chip
-- once the card is down, clears that.
function M.hide_card()
	local t = S.chat and S.chat.topics
	if type(t) ~= "table" or t.selected == nil or t.card == false then
		return
	end
	t.card = false
	t.confirm, t.snooze_menu, t.voice_menu = nil, nil, nil
end

-- Typing or dictation began, by any route (a tap, a held key, hands-free).
-- A card that opened itself is in the way of the draft and goes. A card
-- the owner chose stays until the owner puts it away: Close topic, a tap on
-- its scrim, Back, a snooze, an answer or another topic. Typing, dictating
-- and the hands-free loop never close it (owner, 2026-12-22: "I had voice
-- commands topic card dismissed twice automatically on me ... once I've
-- manually chosen it, I want it relatively hard locked on").
function M.input_began()
	local t = S.chat and S.chat.topics
	if type(t) == "table" and t.selected ~= nil and t.owned == true then
		return
	end
	M.hide_card()
end

-- The owner started a message: an automatic card goes, and a tap that was
-- for the composer still focuses it.
function M.note_input(id: string)
	-- A tap on the composer is a tap outside the open list, and goes ahead.
	-- (Not the microphone, or words arriving: "Collapse the topic bar" and
	-- "Show topic ..." are said with the list open.)
	if id == "chat.draft.tap" or id == "chat.send" or id == "chat.attach" then
		local t = S.chat and S.chat.topics
		if type(t) == "table" then fold_list(t) end
	end
	local focus = id == "chat.draft.focus" or id == "chat.draft.tap" or id == "jevons.focus"
	local begin = focus or id == "chat.draft" or id == "chat.draft.submit" or id == "chat.send"
		or id == "chat.attach" or id == "voice.talk" or id == "voice.talk.long_press"
	if not begin then
		return
	end
	local was = M.card_open()
	M.input_began()
	if was and focus and type(host.field) == "function" then
		pcall(host.field, "chat.draft", { command = "focus" })
	end
end

-- The owner put a panel away: nothing opens by itself for a while (hold_now).
function hold(t: any)
	t.hold, t.hold_at = hold_now(t), now()
end

local function find_topic(t: any, id: string): any?
	for _, topic in t.list do
		if topic.id == id then
			return topic
		end
	end
	return nil
end

-- A tap in an automatically opened panel makes it the owner's choice.
local function own(t: any)
	if not t.owned and t.selected and not pick(t, t.selected.id, "tap") then return end
	t.owned, t.auto = true, false
end

local function dismiss(t: any)
	if t.selected and not pick(t, "", "tap") then return end
	fold(t)
	hold(t)
end

-- Leaving the sheet or restarting the app never changes a shared choice.
function M.closing(_c: any)
	visibility(S.lifecycle == nil or S.lifecycle == "active", false)
end

-- The owner's own words (typed or dictated, not an answer) reached the
-- thread. topic is the open topic as it stood when the send began
-- (M.snapshot): the words answer the question that was on the screen then,
-- and no other. If the agent has asked something else since, that question
-- has not been answered: the note is made against the old one (which no
-- longer stands) and the daemon is told the old question's name (which it
-- refuses), so the topic goes on asking.
function M.sent(c: any, topic: any?)
	local t = c and c.topics
	if type(t) ~= "table" or not topic then
		return
	end
	-- A card the service raised asks nothing, so words sent about it answer
	-- nothing and close nothing.
	if topic.ephemeral == true then
		return
	end
	t.closed = t.closed or {}
	local have = find_topic(t, topic.id)
	local open = t.selected ~= nil and t.selected.id == topic.id
	-- (A send that does not say how the topic stood, from a bundle before
	-- the snapshot, answers nothing: the question it was for is not known.)
	local chosen = topic.chosen == true
	if not chosen then
		-- The topic had opened itself and the owner never touched it: their
		-- words went under it by default, and are not its answer. It folds
		-- out of their way and keeps asking, at the front and marked.
		if open and t.auto then
			if have then
				t.closed[have.id] = note_of(have.ask_key, CLOSE_QUIET)
			end
			fold(t)
			hold(t)
		end
		return
	end
end

-- MARK: Arrivals
--
-- A card that waited for the owner to be somewhere (needs_presence) comes to
-- them when they are: to the front of the strip until they next choose a
-- topic, and up on the screen. The owner, 2026-12-25: "Locking the Mac
-- dismisses the card. But apparently it's supposed to bring the card back when
-- I unlock it, and I haven't seen that happen once yet." It does not come up
-- over a card the owner opened themselves, nor after a quiet spell alone
-- (they may never have left, and it would pop up each time they paused).

-- The cards that came back since the owner last chose one, newest first.
local function arrived(t: any): { any }
	local out: { any } = {}
	if not t.arrivals or next(t.arrivals) == nil then
		return out
	end
	for i, topic in t.list do
		local at = t.arrivals[topic.id]
		if at and at > latest_choice then
			table.insert(out, { topic = topic, at = at, i = i })
		end
	end
	table.sort(out, function(a: any, b: any): boolean
		if a.at ~= b.at then return a.at > b.at end
		return a.i < b.i
	end)
	for i, one in out do
		out[i] = one.topic
	end
	return out
end

-- Brings up the newest card that has just come back. Each return is acted on
-- once: what the owner does with the card then stands.
local function arrive(t: any)
	if not t.arrivals or next(t.arrivals) == nil then
		return
	end
	memory.arrived, memory.quiet = memory.arrived or {}, memory.quiet or {}
	local wall = clock.wall_ms()
	local best: any, best_at = nil, 0
	for _, topic in t.list do
		local at = t.arrivals[topic.id]
		if at and memory.arrived[topic.id] ~= at then
			memory.arrived[topic.id] = at
			if wall - at < ARRIVAL_FRESH and not memory.quiet[topic.id] and at > best_at then
				best, best_at = topic, at
			end
		end
	end
	if not best or (t.selected and t.owned) then
		return
	end
	if not t.selected or t.selected.id ~= best.id then
		if t.selected and not t.auto and t.card ~= false then
			return
		end
		t.selected, t.auto, t.subject, t.owned, t.opened_at = best, true, true, false, now()
	end
	-- One that asks nothing stays up all the same (M.step's fold).
	t.arrived_up = if needs(best) then nil else best.id
	t.hold = nil
	show_card(t)
end

-- The cards for where the owner is now, which stand at the front for as long
-- as they are there (the owner: "Can we auto-advance cards that are relevant
-- to when I'm at the Mac?"): those whose needs_presence names a context that
-- is present, and, at the Mac, those with a command still to run there. Those
-- that need the owner first, then the agent's order. Nothing is kept: the
-- order is read from the presence and topic rows each time, so a card drops
-- back to its place when they leave.
local function here_cards(t: any): { any }
	local present = t.present
	if not present or next(present) == nil then
		return {}
	end
	local wall = clock.wall_ms()
	local at_mac = (present.mac or 0) > wall
	local function belongs(topic: any): boolean
		if topic.needs_presence then
			return (present[topic.needs_presence] or 0) > wall
		end
		if not at_mac or topic.resolved or answered(topic) then return false end
		local parts = terminal.outstanding(topic.id)
		if not parts then return false end
		if parts[""] then return true end
		for _, a in topic.asks or {} do
			if parts[a.id] and ask_open(topic, a) then return true end
		end
		return false
	end
	local first, rest = {}, {}
	for _, topic in t.list do
		if belongs(topic) then
			table.insert(if needs(topic) then first else rest, topic)
		end
	end
	for _, topic in rest do
		table.insert(first, topic)
	end
	return first
end

-- The chips in the order they are shown: the open topic, those that have just
-- come back, those for where the owner is, the one the agent marked as under discussion, then the topics that need the owner,
-- in the order they asked, then most recently chosen, then the agent's
-- order. A topic that starts waiting therefore moves ahead of topics that
-- do not need the owner. An answer does not move a chip (owner session,
-- 2026-12-14: the answered chip went to the back and returned).
local function ranked(t: any, here: { any }?): { any }
	read_own()
	local out: { any } = {}
	local placed: { [string]: boolean } = {}
	local function put(topic: any?)
		if topic and not placed[topic.id] then
			placed[topic.id] = true
			table.insert(out, topic)
		end
	end
	if SELECTED_FIRST and t.selected then
		put(find_topic(t, t.selected.id))
	end
	for _, topic in arrived(t) do
		put(topic)
	end
	for _, topic in here or {} do
		put(topic)
	end
	if t.focus then
		put(find_topic(t, t.focus))
	end
	for _, id in memory.surfaced or {} do
		put(find_topic(t, id))
	end
	for _, id in memory.attn or {} do
		local topic = find_topic(t, id)
		if topic and needs(topic) then
			put(topic)
		end
	end
	for _, id in memory.mru do
		put(find_topic(t, id))
	end
	for _, topic in t.list do
		put(topic)
	end
	return out
end

-- Keep the open topic and focus pinned. Interleave the two lists in
-- their existing order so a burst cannot bury the conversation.
local function display_order(t: any, here: { any }?): { any }
	local out, regular, other = {}, {}, {}
	local named: { [string]: boolean } = {}
	for _, id in memory.surfaced or {} do
		named[id] = true
	end
	for _, topic in arrived(t) do
		named[topic.id] = true
	end
	for _, topic in here or {} do
		named[topic.id] = true
	end
	for _, topic in ranked(t, here) do
		if (SELECTED_FIRST and t.selected and topic.id == t.selected.id) or topic.id == t.focus or named[topic.id] then
			table.insert(out, topic)
		else
			table.insert(if topic.ephemeral then other else regular, topic)
		end
	end
	for i = 1, math.max(#regular, #other) do
		if other[i] then table.insert(out, other[i]) end
		if regular[i] then table.insert(out, regular[i]) end
	end
	return out
end

-- What the attention queue does to the sheet: called on each build of the
-- sheet and each new list. Nothing changes while the owner is typing or
-- speaking; the change waits for them to finish.
-- The owner opened a topic's notification, or pressed one of its answers
-- (🎯T171): {topic, option?, ask_hash?}, as topicpush.read gives it. The
-- topic opens as a tap on its chip opens it, once the list has been read;
-- an answer is then sent as its button in the panel sends it. Kept only a
-- short while: a topic that never appears (retired, snoozed) opens nothing.
local NOTIFIED_WAIT = 45
local open_notified: (t: any) -> ()

function M.notified(what: any)
	memory.notified = { topic = what.topic, option = what.option, ask_hash = what.ask_hash, at = now() }
	-- The list is read afresh first: the notification may be about a
	-- question this pad has not seen yet.
	local t = S.chat and S.chat.topics
	if type(t) == "table" then
		t.version, t.wait = nil, 0
	end
	if host.invalidate then
		host.invalidate()
	end
end

-- The ids of the cards one reply names.
local function cards_of(m: any): { string }
	local out: { string } = {}
	if m.from == "agent" and type(m.cards) == "string" then
		for id in string.gmatch(m.cards, "[^\n]+") do
			table.insert(out, id)
		end
	end
	return out
end

-- How far back a reply still holds its card at the front, in messages: one
-- older than this is no longer "the reply about it", and the card stands
-- among the others that wait.
local SURFACE_WINDOW = 100

local function surfaced(t: any): { string }
	local out: { string } = {}
	local messages: { any } = (S.chat and S.chat.messages) or {}
	-- The latest reply's row. (This runs on every step, over every message:
	-- a row with no card costs one look.)
	local newest = #messages
	while newest > 0 and messages[newest].from ~= "agent" do
		newest -= 1
	end
	local seen: { [string]: boolean } = {}
	for i = newest, math.max(1, newest - SURFACE_WINDOW), -1 do
		local m = messages[i]
		if m.cards then
			for _, id in cards_of(m) do
				local topic = if seen[id] then nil else find_topic(t, id)
				seen[id] = true
				if topic and (i == newest or waits(topic)) then
					table.insert(out, id)
				end
			end
		end
	end
	return out
end

function M.step(c: any)
	local t = c and c.topics
	if not c or not c.mirror or type(t) ~= "table" then
		return
	end
	-- State from a bundle before this one may lack newer fields.
	t.list, t.closed, t.chosen = t.list or {}, t.closed or {}, t.chosen or {}
	memory.mru, memory.attn = memory.mru or {}, memory.attn or {}
	forget_stale(t)
	open_notified(t)
	if is_busy() then
		return
	end
	-- A close holds opening by itself until some topic asks afresh: one that
	-- is new to waiting, or whose ask or answers changed since the close.
	if t.hold then
		local held = now() - (t.hold_at or 0)
		if held < 0 or held >= CLOSE_QUIET then
			t.hold = nil
		end
	end
	if t.hold then
		for _, topic in t.list do
			if topic.state == WAITING and t.hold[topic.id] ~= topic.ask_key then
				t.hold = nil
				break
			end
		end
	end
	-- The cards the replies named (replycard.go) come to the front: those of
	-- the latest reply, and older ones for as long as they wait on the owner.
	memory.surfaced = surfaced(t)
	-- The band of topics asking for attention: those still asking keep their
	-- order, those that have stopped drop out, and a topic that has newly
	-- asked (entered waiting, or its answer was given and its ask changed)
	-- joins the front, in the agent's order if several do at once. (Joining
	-- the back left a new ask behind every older one: with dozens waiting it
	-- could not be found. The owner, 2026-12-24.)
	local asking: { string } = {}
	local present: { [string]: boolean } = {}
	for _, id in memory.attn do
		local topic = find_topic(t, id)
		if topic and needs(topic) and not present[id] then
			present[id] = true
			table.insert(asking, id)
		end
	end
	local newly = 0
	for _, topic in t.list do
		if needs(topic) and not present[topic.id] then
			present[topic.id] = true
			newly += 1
			table.insert(asking, newly, topic.id)
		end
	end
	memory.attn = asking
	-- An answer tapped and sent (pick_option) that did not get through: the
	-- note goes, and the card opens again on its topic with the failure.
	if type(t.answering) == "table" then
		for id, a in t.answering do
			local o = outstanding(id)
			if o == nil then
				if a.ask then
					if memory.asked[id] then memory.asked[id][a.ask] = nil end
				else
					memory.answered[id] = nil
				end
				-- Settled (M.answered), or no longer held.
				t.answering[id] = nil
			elseif o.failed and not o.waiting then
				t.answering[id] = nil
				local again = find_topic(t, id)
				if a.ask then
					-- One of its questions: that answer's note goes, and the
					-- card opens on the question, at the level of its last answer.
					local mine = memory.asked[id]
					if type(mine) == "table" then
						mine[a.ask] = nil
					end
					local q: any = nil
					for _, have in (again and again.asks) or {} do
						if have.id == a.ask then
							q = have
						end
					end
					if q then
						local back: { string } = table.clone(a.labels or {})
						table.remove(back)
						flow_of(t, again).cursor = q.id
						set_path(t, again, q, back)
					end
				elseif a.waited then
					memory.answered[id] = nil
				end
				-- The answer's clear may have reached the replica by now.
				-- Restore that choice only while its clear is still current.
				local overtaken = (t.selected and t.selected.id ~= id)
					or (a.folded_at ~= nil and t.shared_at ~= a.folded_at and not t.selected)
				if o.reason and (not again or again.answered or overtaken
					or (not a.ask and again.ask_hash ~= a.hash)) then
					S.show_toast(o.reason)
				elseif again then
					if not overtaken then
						local owned = t.selected ~= nil and t.owned == true
						t.fault = nil
						if a.owned and a.folded_at ~= nil and t.shared_at == a.folded_at then
							owned = pick(t, id, "tap")
						end
						t.selected, t.subject, t.owned, t.auto = again, true, owned, false
						show_card(t)
					end
				end
			end
		end
	end
	arrive(t)
	-- One that opened itself folds when it no longer needs attention. A
	-- finished question folds even if the owner had it open: a missed Done
	-- does not keep it, and a replay of that question does not either.
	if t.selected then
		local topic = find_topic(t, t.selected.id)
		if t.auto and (not topic or not needs(topic) and t.arrived_up ~= topic.id) then
			fold(t)
		end
	end
	-- Nothing open (and not just closed by the owner): the front-most topic
	-- that needs attention comes up.
	if not t.selected and not t.hold then
		for _, topic in display_order(t) do
			if needs(topic) and not shut(t, topic) then
				t.selected, t.auto, t.subject, t.owned, t.opened_at = topic, true, true, false, now()
				show_card(t)
				break
			end
		end
	end
end

-- Where T3 Code shows a thread in a browser. A pad opens https links;
-- nothing on it opens T3's own t3-thread:// scheme.
local T3_WEB_THREADS = "https://app.t3.codes/threads/"

-- A topic's thread as a link the pad can open: T3's
-- t3-thread://v2/<environment>/<thread> as its web address, anything
-- else as it is.
local function thread_url(link: string): string
	local environment, thread = string.match(link, "^t3%-thread://v2/([^/]+)/(.+)$")
	if not environment then
		return link
	end
	local encoded = string.gsub(thread, "[^%w%-%._~]", function(ch: string): string
		return string.format("%%%02X", string.byte(ch))
	end)
	return T3_WEB_THREADS .. environment .. "/" .. encoded
end

local function stroke(op: any, color: string): any
	op.stroke, op.width, op.cap, op.join = color, 2.2, "round", "round"
	return op
end

-- One rule for every round mark on a chip or a card (the owner, 2026-12-24:
-- "the play icon looks incomplete because of the lack of the border"): a ring
-- whose outer edge is the square's edge (radius plus half the stroke is 12),
-- so a disc behind it of the same size shows no second circle, and a glyph on
-- the same 24-point square, centred by eye and clear of the ring (the ring's
-- inner radius is 9.8; a glyph stays within 7.5 of the middle). Nothing is
-- drawn on a chip's corner any other way.
local RING = 10.9
-- Raised when a mark's drawing changes: an Android host compares trees without
-- their drawing ops (icons.luau, ARTWORK_VERSION).
local MARK_ARTWORK = 2

local function corner_mark(name: string, size: number, ring: string, glyph: { any }, label: string?, disc: string?): any
	local ops: { any } = { stroke({ op = "circle", x = 12, y = 12, r = RING, fill = disc }, ring) }
	table.move(glyph, 1, #glyph, 2, ops)
	return {
		type = "drawing",
		width = size,
		height = size,
		label = label,
		artwork = name .. "/" .. ring .. "/" .. tostring(MARK_ARTWORK),
		passthrough = true,
		ops = { { op = "group", scale = size / 24, ops = ops } },
	}
end

local function mark_color(pale_face: boolean?): string
	local dark = if pale_face == nil then S.appearance == "dark" else not pale_face
	return if dark then "#DFE9F6" else "#344B66"
end

local function state_icon(state: string, size: number, pale_face: boolean?): any
	local color = mark_color(pale_face)
	if state == "warning" then color = if color == "#DFE9F6" then "#FFBF88" else "#A2370B" end
	local glyph: { any }
	if state == "warning" then
		glyph = {
			stroke({ op = "path", d = { "M", 12, 6.2, "L", 12, 13.4 } }, color),
			{ op = "circle", x = 12, y = 17, r = 1.5, fill = color },
		}
	elseif state == "try" then
		-- A play triangle's middle is its centroid, a third of the way from
		-- its flat side, not the middle of its box.
		glyph = { { op = "path", d = { "M", 9, 7, "L", 18.2, 12, "L", 9, 17, "Z" }, fill = color } }
	elseif state == "entry" then
		glyph = { stroke({ op = "path", d = { "M", 7, 17, "L", 7.9, 13.6, "L", 14.6, 6.9, "L", 17.1, 9.4, "L", 10.4, 16.1, "L", 7, 17, "M", 13, 8.5, "L", 15.5, 11 } }, color) }
	elseif state == "theme" then
		glyph = { stroke({ op = "path", d = { "M", 12, 5.2, "L", 13.8, 10.2, "L", 18.8, 12, "L", 13.8, 13.8, "L", 12, 18.8, "L", 10.2, 13.8, "L", 5.2, 12, "L", 10.2, 10.2, "Z" } }, color) }
	elseif state == "answer" or state == WAITING then
		glyph = {
			stroke({ op = "path", d = { "M", 8.8, 9.4, "Q", 8.8, 6, 12, 6, "Q", 15.4, 6, 15.4, 9, "Q", 15.4, 11.2, 12, 12.6, "L", 12, 14.2 } }, color),
			{ op = "circle", x = 12, y = 17.6, r = 1.3, fill = color },
		}
	elseif state == READY or state == "result" then
		glyph = { stroke({ op = "path", d = { "M", 7, 12.4, "L", 10.6, 16, "L", 17, 8.6 } }, color) }
	else
		glyph = {
			{ op = "circle", x = 7.5, y = 12, r = 1.8, fill = color },
			{ op = "circle", x = 12, y = 12, r = 1.8, fill = color },
			{ op = "circle", x = 16.5, y = 12, r = 1.8, fill = color },
		}
	end
	return corner_mark("state." .. state, size, color, glyph, purpose_words[state] or STATE_LABEL[state] or STATE_LABEL[IN_PROGRESS])
end


-- open: its panel is open (a ▾). subject: the owner's next message is
-- about it (the heavy border); a topic that opened itself is open without
-- being the subject.
-- asking: it needs the owner now, and says so with a border in the waiting
-- colour, so it is told at a glance from one already answered or only for
-- information (the open chip's own border says more).
-- Defined with the chip widths below (they measure text), used by chip().
local chip_wrap_width: (topic: any, bold: boolean) -> number?
local chip_left: (dotted: boolean, repo: boolean) -> number
local chip_lead: (topic: any, wrapped: boolean) -> number
local chip_full_height: (topic: any, bold: boolean, marked: boolean) -> number
local chip_words_width: (topic: any) -> number
local chip_width: (topic: any, open: boolean) -> number

-- The agent's mark: a light bulb, drawn on a 24-point square like the
-- state icons.
local function mark_icon(look: string): any
	local bulb, base = MARK_BULB[look], MARK_BASE[look]
	local mark = corner_mark("discussing", MARK_SIZE, MARK_EDGE[look], {
		-- The glass, then the neck and the cap under it.
		{ op = "circle", x = 12, y = 10.3, r = 4.6, fill = bulb, stroke = base, width = 1.4 },
		{ op = "path", d = { "M", 10, 14.4, "L", 10.4, 16.2, "L", 13.6, 16.2, "L", 14, 14.4 }, fill = bulb, stroke = base, width = 1.4, join = "round" },
		stroke({ op = "path", d = { "M", 10.8, 18.4, "L", 13.2, 18.4 } }, base),
	}, "Under discussion", MARK_TINT[look])
	mark.frame_align = "topTrailing"
	return mark
end

-- The room a chip leaves on its left for what sticks out there: the state's
-- circle (when it has one) and its repo's icon (when it has one).
function chip_left(dotted: boolean, repo: boolean): number
	return math.max(if dotted then STATE_DOT_OVERHANG else 0, if repo then REPO_OVERHANG else 0)
end

-- Where a chip's words start inside its face: a wrapped chip with a repo
-- icon starts them clear of it (its two lines reach down to the corner).
function chip_lead(topic: any, wrapped: boolean): number
	return if wrapped and topic.repo_icon then math.max(CHIP_PAD_H, REPO_CLEAR) else CHIP_PAD_H
end

-- marked: the agent marked it as the topic under discussion.
local function purpose_icon(topic: any, size: number, pale_face: boolean?): any
	if topic.specialist then
		return corner_mark("Thread", size, "#466BB1", {
			stroke({ op = "path", d = { "M", 6, 7, "L", 18, 7, "L", 18, 15, "L", 11, 15, "L", 7, 18, "L", 7, 15, "L", 6, 15, "Z", "M", 9, 10, "L", 15, 10, "M", 9, 12, "L", 14, 12 } }, "#466BB1"),
		}, "Specialist thread", "#F0F5FF")
	end
	if topic.live_icon then
		return { type = "zstack", width = size, height = size, passthrough = true, children = {
			corner_mark("live", size, mark_color(pale_face), {}),
			{ type = "text", text = topic.live_icon, label = topic.title, font = { size = math.floor(size * 0.55 + 0.5) } },
		} }
	end
	return state_icon(purpose(topic), size, pale_face)
end

local function chip(topic: any, open: boolean, subject: boolean, asking: boolean, marked: boolean?): any
	-- One the owner has just answered is with the agent until the agent's
	-- list says more: it shows as in progress, not as a question still put.
	local shown = shown_state(topic)
	local weight = if shown == WAITING or subject then "bold" else "regular"
	local look = if S.appearance == "dark" then "dark" else "light"
	-- The tint is the marked chip's only when it is not open (the open chip
	-- keeps its own look). A theme keeps its gold, open or not, so the
	-- mark's tint does not paint over it; the bulb still says which one
	-- the agent is on.
	local tinted = marked == true and not subject
	local theme = topic.kind == "theme"
	-- Its applet is going off this moment: the chip lights up, open or not.
	local background = if topic.live_alert then CHIP_ALERT
		elseif theme then (if subject then THEME_OPEN[look] else THEME_FILL[look])
		elseif subject then CHIP_FILL_OPEN
		elseif tinted then MARK_TINT[look]
		else CHIP_FILL
	-- A chip is laid out as its widest self (bold, with the caret's room and
	-- the state circle's room) whatever it shows now, so that opening it,
	-- answering it or a change of state moves no chip sideways.
	local wrap = chip_wrap_width(topic, true)
	local words: { any } = {
		{
			type = "text",
			-- Hosts update text in place by id when only its words change.
			id = if topic.live_label then "topics.live." .. topic.id else nil,
			text = chip_text(topic),
			-- One line, or, for a long one, two at the width that holds it.
			lines = if wrap or topic.reserve then nil else 1,
			width = wrap or (if topic.reserve then chip_words_width(topic) else nil),
			min_width = if wrap then nil else chip_words_width(topic),
			color = if topic.live_alert then CHIP_INK elseif theme then THEME_INK[look] elseif tinted then MARK_INK[look] else CHIP_INK,
			font = { size = CHIP_TEXT_SIZE, weight = weight },
		},
	}
	-- The panel is open under it: a caret says so in shape, whatever the
	-- colour. Its room is kept when it is not drawn.
	table.insert(words, { type = "text", text = OPEN_CARET, color = if open then "accent" else "#00000000", font = { size = CHIP_TEXT_SIZE, weight = "bold" } })
	-- The state costs no width: its glyph (the question mark, the dots) sits
	-- in a little circle on the chip's top-left corner, sticking out past
	-- it, so the words start at the chip's left margin. The chip's rounded
	-- corner clips what it holds, so the circle is not in the chip: both are
	-- in an outer stack that clips nothing, with STATE_DOT_OVERHANG of room
	-- above and to the left for the part that sticks out. The top-right
	-- corner is left for the agent's focus mark. The state's words are in
	-- the open panel's heading.
	local face = {
		type = "zstack",
		align = "leading",
		corner = CHIP_CORNER,
		-- Tall enough for its lines, and never under a touch target.
		min_height = chip_full_height(topic, true, marked == true) - CHIP_ROOM_TOP - CHIP_ROOM_BOTTOM,
		background = background,
		border = if topic.live_alert then { color = CHIP_ALERT_EDGE, width = 3 }
			elseif subject then { color = "accent", width = 3 }
			elseif asking then { color = STATE_COLOR[WAITING], width = 2 }
			elseif tinted then { color = MARK_EDGE[look], width = 1.5 }
			else { color = CHIP_EDGE, width = 1 },
		children = {
			{ type = "hstack", spacing = CHIP_SPACING, align = "center", max_height = "infinity", frame_align = "leading", children = words,
				padding = { if wrap then CHIP_PAD_V_WRAPPED else CHIP_PAD_V, chip_lead(topic, wrap ~= nil), if wrap then CHIP_PAD_V_WRAPPED else CHIP_PAD_V, CHIP_PAD_H } },
		},
	}
	-- The same room above every chip, marks or not; the state's circle is
	-- moved down by the difference, so each centre is on its arc.
	local top = CHIP_ROOM_TOP
	-- Its repo's icon, on the bottom-left corner (room below and to the left).
	local repo = topic.repo_icon
	local left = chip_left(true, repo ~= nil)
	local dot = {
		type = "zstack",
		width = STATE_DOT,
		height = STATE_DOT,
		offset = if top > STATE_DOT_OVERHANG or left > STATE_DOT_OVERHANG then { x = left - STATE_DOT_OVERHANG, y = top - STATE_DOT_OVERHANG } else nil,
		corner = STATE_DOT / 2,
		-- The chip's own colour, exactly the ring's size: it hides the
		-- chip's border under it, and its edge is the ring.
		background = background,
		frame_align = "topLeading",
		passthrough = true,
		children = { purpose_icon(topic, STATE_DOT, look == "light" or (not theme and not tinted)) },
	}
	-- passthrough: the face and the circle paint a background, and a node
	-- with a background takes the touches that land on it (on Android it
	-- swallows them): they hand every touch on to the outer stack, the one
	-- with on_tap, so a tap anywhere on the chip picks it (owner,
	-- 2026-12-13: taps on the chips did nothing).
	local layers: { any } = {
		{ type = "zstack", passthrough = true, padding = { top, left, CHIP_ROOM_BOTTOM, if marked then MARK_OVERHANG else 0 },
			align = "topLeading", children = { face } },
	}
	if repo then
		local scale = REPO_LOGO / repo.size
		local ring = mark_color(look == "light" or (not theme and not tinted))
		table.insert(layers, {
			type = "zstack",
			width = REPO_MARK,
			height = REPO_MARK,
			corner = REPO_MARK / 2,
			-- The chip's own colour parts it from the chip's border.
			background = background,
			frame_align = "bottomLeading",
			offset = if left > REPO_OVERHANG then { x = left - REPO_OVERHANG, y = 0 } else nil,
			passthrough = true,
			children = { corner_mark("repo." .. repo.key, REPO_MARK, ring, {
				{ op = "group", translate = { x = 12 - REPO_LOGO / 2, y = 12 - REPO_LOGO / 2 }, scale = scale, ops = repo.ops },
			}) },
		})
	end
	table.insert(layers, dot)
	if marked then
		table.insert(layers, mark_icon(look))
	end
	-- Held, it opens the link menu for the topic (linkmenu.luau): its link,
	-- into the message box.
	local pick = PICK_ACTION .. "." .. topic.id
	linkmenu.bind_place(pick, "topic/" .. topic.id)
	return {
		type = "zstack",
		id = pick,
		-- The packer and each host use the identical measured hit rectangle.
		width = chip_width(topic, open),
		on_tap = true,
		on_press = true,
		on_long_press = true,
		align = "topLeading",
		-- The whole of it is the touch target: the face and the room above it.
		min_height = chip_full_height(topic, true, marked == true),
		-- The face, with room for the corner marks to stick out past it, the
		-- state's circle (not for a chip in progress) and the agent's bulb.
		children = layers,
		-- Answered and waiting for the agent: greyed, unless it is open.
		opacity = if shown ~= topic.state and not open then ANSWERED_OPACITY else nil,
		label = topic.title .. (if topic.live_label then ", " .. topic.live_label else "") .. ": " .. state_words(topic) .. (if theme then ", theme" else "") .. (if topic.specialist then ", specialist thread" else "")
			.. (if marked then ", under discussion" else "")
			.. (if repo and repo.name then ", " .. repo.name else ""),
	}
end

-- The panel's width inside its padding, while a strip and its panel are
-- laid out (M.strip sets it).
local panel_room = DEFAULT_STRIP_WIDTH - 22

-- words(piece) with any quotes in the text drawn as quotes. prefix names
-- the pictures a quote holds, for their taps.
local function with_quotes(text: string, words: (string) -> any, prefix: string): any
	local nodes = markdown.quoted(text, words, { size = 16, color = "primary", prefix = prefix, room = panel_room - 22 })
	return if #nodes == 1 then nodes[1] else { type = "vstack", align = "leading", frame_align = "leading", spacing = 8, children = nodes }
end

-- A card's words as Markdown, their pictures drawn in place (or saying why
-- not). prefix is this text's own, among the cards on screen.
local function panel_text(text: string, weight: string?, prefix: string, room: number?): any
	local images = 0
	local function words(piece: string): any
		return { type = "text", text = links.linkify(piece), markdown = true, selectable = true, color = "primary", font = { size = 16, weight = weight } }
	end
	return with_quotes(text, function(piece: string)
		if not string.find(piece, "![", 1, true) then
			return words(piece)
		end
		local nodes: { any } = {}
		local at = 1
		while true do
			local from, to, alt, src = replyimages.find(piece, at)
			local before = string.match(string.sub(piece, at, if from then from - 1 else -1), "^%s*(.-)%s*$") :: string
			if before ~= "" then
				table.insert(nodes, words(before))
			end
			if not from then
				break
			end
			images += 1
			table.insert(nodes, replyimages.node(src :: string, alt :: string, "rimg." .. prefix .. "." .. tostring(images),
				{ room = room or panel_room - 22, size = 16 }))
			at = (to :: number) + 1
		end
		return { type = "vstack", align = "leading", frame_align = "leading", spacing = 6, max_width = "infinity", children = nodes }
	end, prefix)
end

-- Words the agent offered as an answer, shown as they are: option text is
-- never read as Markdown.
local function literal_text(text: string): any
	return { type = "text", text = text, selectable = true, color = "primary", font = { size = 16 } }
end

-- Whether the topic is on the agent's list now exactly as it was when a
-- confirmation was asked for: neither it nor its answers have changed or
-- gone.
local function unchanged(t: any, topic_id: string, print: string): boolean
	for _, topic in t.list do
		if topic.id == topic_id then
			return topic.print == print
		end
	end
	return false
end

-- An answer button's padding either side of its words.
local OPTION_PAD = 16
local OPTION_TEXT_SIZE = 15

-- How wide words are at the answer buttons' size: measured when the host
-- can, else estimated, generously.
local function option_width(text: string): number
	if host.measure_text then
		local m = host.measure_text(text, { size = OPTION_TEXT_SIZE, weight = "medium" })
		if type(m) == "table" and type(m.width) == "number" then
			return m.width
		end
	end
	return (utf8.len(text) or #text) * ESTIMATED_CHAR_WIDTH * 1.15
end

-- An answer's button: its words whole (never cut off), ticked when it is
-- the answer given; words is for button_rows, which takes it away.
-- An answer is as dangerous as what it answers (voicecmd.luau presses no
-- dangerous button): the question's words and its own are read for spend,
-- release, delete or approve, and one the agent wants confirmed approves.
local function answer_danger(question: any, o: any): string?
	if o.confirm then
		return "approve"
	end
	return buttons_rules.danger_in(tostring(question or "") .. " " .. tostring(o.label or "") .. " " .. tostring(o.send or ""))
end

local function answer_button(id: string, label: string, send: string, picked: boolean, disabled: boolean, danger: string?): any
	local words = (if picked then "✓ " else "") .. label
	return {
		type = "button",
		id = id,
		danger = danger,
		content = {
			type = "text",
			text = words,
			color = if picked then "#FFFFFF" else "accent",
			font = { size = OPTION_TEXT_SIZE, weight = "medium" },
			align = "leading",
			padding = { 8, OPTION_PAD },
		},
		words = words,
		style = if picked then "prominent" else "bordered",
		disabled = disabled,
		label = send,
		min_height = TOUCH_MIN,
	}
end

-- Answer buttons laid out: side by side when every one fits whole in the
-- panel's width, else one under another at the panel's full width, each
-- wrapping its words as it needs.
local function button_rows(buttons: { any }): any
	local across = 0
	for i, b in buttons do
		across += option_width(b.words) + 2 * OPTION_PAD + (if i > 1 then decide.GAP else 0)
	end
	local side_by_side = across <= panel_room
	for _, b in buttons do
		b.words = nil
		if S.platform == "mac" and S.app_cli == "jevons" then
			-- Catalyst's native bordered buttons paint outside their layout
			-- bounds when the label wraps. Keep the fill inside the hit area.
			b.content.background = if b.style == "prominent" then "accent" else "#007AFF18"
			b.content.corner = 8
			b.content.min_height = TOUCH_MIN
			b.style = "plain"
		end
		if not side_by_side then
			b.max_width = "infinity"
			b.content.max_width = "infinity"
			b.content.frame_align = "leading"
		end
	end
	if side_by_side then
		return { type = "hstack", spacing = decide.GAP, children = buttons }
	end
	return { type = "vstack", spacing = decide.GAP, align = "leading", max_width = "infinity", children = buttons }
end

-- What the owner may answer with a tap, and what they last did.
--
-- An answer button never cuts its words off (owner, 2026-12-13: three
-- answers that began "Kestrel: …" were cut to the same words, and the
-- wrong one was tapped). Its words are a text node with no line limit, so
-- a host wraps them; the buttons stand side by side only when every one
-- fits whole in the panel's width, and otherwise one under another at the
-- panel's full width, wrapping as they need.
local function option_rows(t: any, topic: any): { any }
	local rows: { any } = {}
	if not topic.options then
		return rows
	end
	t.chosen = t.chosen or {}
	local chosen = t.chosen[topic.id]
	-- The accepted answer settles these buttons while this question stays
	-- answered. A different ask offers them again. A new timestamp or
	-- summary does not.
	local settled = answered(topic)
	if chosen and not settled then
		chosen = nil
		t.chosen[topic.id] = nil
	end
	local buttons: { any } = {}
	t.bound = {}
	for i, o in topic.options do
		-- The accepted answer is the one at this place with these words, not
		-- any with the same label.
		local picked = chosen ~= nil and chosen.index == i and chosen.send == o.send
		-- A button is bound, when drawn, to its topic and its own words: a
		-- tap that arrives after the panel has changed is judged against
		-- these, never against whatever is selected by then.
		local id = OPTION_ACTION .. "." .. topic.id .. "#" .. tostring(i)
		t.bound[id] = o.send
		-- From the first tap until it fails, none can be pressed: while one is
		-- on its way, and once one is accepted (the others are not offered
		-- again, and the accepted one is not sent twice).
		table.insert(buttons, answer_button(id, o.label, o.send, picked, answering(topic.id) or settled, answer_danger(topic.ask, o)))
	end
	table.insert(rows, button_rows(buttons))
	local pending = t.confirm
	if pending and pending.topic == topic.id and pending.ask == nil and unchanged(t, pending.topic, pending.print) then
		table.insert(rows, literal_text("Send: " .. pending.send .. "?"))
		table.insert(rows, decide.row({
			{ type = "button", id = CONFIRM_YES, title = "Send", style = "prominent", danger = "approve" },
			{ type = "button", id = CONFIRM_NO, title = "Cancel", style = "bordered" },
		}))
	end
	return rows
end

-- Where the chosen topic stands: its summary and the decision wanted, a
-- link to the thread doing the work if there is one, and the close that
-- unchooses it.
-- A card's detail, or one of its questions': Markdown as in a reply, always
-- whole. The card is the thing the owner opened to read, so nothing in it is
-- folded away (the owner, 2026-12-26: "there's zero value in an expandable
-- 'more' section in a card"), and its Markdown carries no fold of its own
-- (bare, expand_all). The complete panel scrolls when it is tall: a second
-- viewport here could cut a command button in half above visible answers.
-- prefix is the rows'; code_extra: what to draw under each fenced block
-- (terminal.extra), or nil.
local function text_rows(text: string?, prefix: string, room: number, code_extra: ((any) -> any?)?): { any }
	if not text then
		return {}
	end
	local body = markdown.view(text, { level = 1, expand_all = true, bare = true, open = {}, prefix = prefix, size = DETAIL_TEXT_SIZE, color = "primary", room = room, code_extra = code_extra })
	return { { type = "vstack", align = "leading", spacing = 6, max_width = "infinity", frame_align = "leading", children = body } }
end

local function detail_rows(topic: any): { any }
	local options = if needs(topic) and not topic.asks then topic.options else nil
	return text_rows(topic.detail, DETAIL_PREFIX, panel_room - 22, terminal.extra(topic.id, "", options))
end


-- The answers picked so far in a question's tree, while the question is
-- the one they were picked in (a changed question starts again), cut to
-- those that still lead somewhere.
local function path_of(t: any, topic: any, ask: any): { string }
	local f = flow_of(t, topic)
	local p = f.paths[ask.id]
	if type(p) ~= "table" or p.hash ~= ask.ask_hash or type(p.labels) ~= "table" then
		return {}
	end
	local _, good = walk(ask, p.labels)
	local labels: { string } = {}
	for i = 1, good do
		labels[i] = p.labels[i]
	end
	return labels
end


-- The question a topic puts now, and its place: the one the owner moved to,
-- else the first still asking, else (all answered) the first, to look at
-- again.
local function current_ask(t: any, topic: any): (any, number)
	local f = flow_of(t, topic)
	if f.cursor then
		for i, a in topic.asks do
			if a.id == f.cursor then
				return a, i
			end
		end
	end
	for i, a in topic.asks do
		if ask_open(topic, a) then
			return a, i
		end
	end
	return topic.asks[1], 1
end

-- One question of a topic, as the panel puts it: one at a time, and of a
-- tree one level at a time. A pager says which of how many it is when there
-- are several, with back (up one level of the tree, or to the question
-- before) and next. An answered question says what was decided and offers
-- its answers again, to change it. The answers picked on the way down a
-- tree are said in one line, so what will be sent is known.
local function ask_rows(t: any, topic: any): { any }
	local rows: { any } = {}
	local ask, index = current_ask(t, topic)
	local labels = path_of(t, topic, ask)
	local q = walk(ask, labels) or ask
	local n = #topic.asks
	if n > 1 or #labels > 0 then
		local back = #labels > 0 or index > 1
		local pager: { any } = {
			{ type = "button", id = ASK_BACK, title = "‹", label = if #labels > 0 then "Back" else "Previous question",
				style = "borderless", disabled = not back, min_width = TOUCH_MIN, min_height = TOUCH_MIN },
		}
		if n > 1 then
			table.insert(pager, { type = "text", text = tostring(index) .. " of " .. tostring(n), lines = 1, color = "secondary", font = { size = 14 } })
			table.insert(pager, { type = "button", id = ASK_NEXT, title = "›", label = "Next question", style = "borderless",
				disabled = index >= n, min_width = TOUCH_MIN, min_height = TOUCH_MIN })
		end
		table.insert(rows, { type = "hstack", spacing = 4, align = "center", children = pager })
	end
	local given = ask_answer(topic, ask)
	local settled = given or ask.decided
	if settled and #labels == 0 then
		table.insert(rows, literal_text("Decided: " .. settled))
	end
	if ask.answer then
		table.insert(rows, literal_text(ask.ask))
		t.bound = {}
		return rows
	end
	-- A question the agent has recorded decided is not asked again: it says
	-- what was decided, and its answers come back only when the owner asks
	-- to change it. Offered as live, a tap sent the same answer again (the
	-- agent's words for a decision are not an answer's label, so nothing
	-- showed which one stood).
	local changing = type(t.changing) == "table" and t.changing[topic.id .. "\0" .. ask.id] == ask.ask_hash
	if ask.decided and #labels == 0 and not changing then
		table.insert(rows, literal_text(q.ask))
		table.insert(rows, { type = "button", id = ASK_CHANGE, title = "Change", label = "Change this decision", style = "bordered",
			disabled = answering(topic.id), min_height = TOUCH_MIN })
		return rows
	end
	if #labels > 0 then
		table.insert(rows, { type = "text", text = table.concat(labels, PATH_SEP) .. PATH_SEP, color = "secondary", font = { size = 14 } })
	end
	table.insert(rows, panel_text(q.ask, "semibold", "card.question." .. topic.id))
	-- (Open on Mac is offered for the question's own detail, not a follow-up's.)
	local code_extra = if #labels == 0 then terminal.extra(topic.id, ask.id, q.options) else nil
	for _, row in text_rows(q.detail, ASK_DETAIL_PREFIX, panel_room - 22, code_extra) do
		table.insert(rows, row)
	end
	-- The step of the answer given that this level's buttons would repeat.
	local steps: { string } = {}
	if settled == given and given then
		for step in string.gmatch(given .. PATH_SEP, "(.-)" .. PATH_SEP) do
			table.insert(steps, step)
		end
	end
	local buttons: { any } = {}
	t.bound = {}
	local where = table.concat(labels, "\0")
	for i, o in q.options do
		-- Bound, as drawn, to its topic, its question as named then, the
		-- answers picked above it and its own label: a tap that lands after
		-- any of those has changed sends nothing.
		local id = ASK_OPTION .. "." .. topic.id .. "#" .. ask.id .. "#" .. tostring(#labels) .. "#" .. tostring(i)
		t.bound[id] = { topic = topic.id, ask = ask.id, hash = ask.ask_hash, where = where, label = o.label, index = i }
		table.insert(buttons, answer_button(id, o.label, o.send, steps[#labels + 1] == o.label, answering(topic.id), answer_danger(tostring(topic.ask or "") .. " " .. tostring(q.ask or q.title or ""), o)))
	end
	if #buttons > 0 then
		table.insert(rows, button_rows(buttons))
	end
	local pending = t.confirm
	if pending and pending.topic == topic.id and pending.ask == ask.id and pending.hash == ask.ask_hash then
		table.insert(rows, literal_text("Send: " .. pending.send .. "?"))
		table.insert(rows, decide.row({
			{ type = "button", id = CONFIRM_YES, title = "Send", style = "prominent", danger = "approve" },
			{ type = "button", id = CONFIRM_NO, title = "Cancel", style = "bordered" },
		}))
	end
	return rows
end

-- A try card's checks, all at once: one piece of work with several things to
-- try, each with its own ask, trial and three answers, answered on its own
-- and changed by tapping another (the owner, 2026-12-25: "it'd be good to
-- support multiple options on a single card"). The card resolves when every
-- check has an answer.
local function check_rows(t: any, topic: any): { any }
	local rows: { any } = {}
	t.bound = {}
	for n, ask in topic.asks do
		local given = ask_answer(topic, ask)
		local status = M.answer_status(topic.id, ask.ask_hash)
		local block: { any } = {
			panel_text(ask.ask, "semibold", "card.check." .. topic.id .. "." .. ask.id),
		}
		for _, row in text_rows(ask.detail, ASK_DETAIL_PREFIX .. "." .. tostring(n), panel_room - 22, terminal.extra(topic.id, ask.id, ask.options)) do
			table.insert(block, row)
		end
		local buttons: { any } = {}
		for i, o in ask.options do
			local id = ASK_OPTION .. "." .. topic.id .. "#" .. ask.id .. "#0#" .. tostring(i)
			t.bound[id] = { topic = topic.id, ask = ask.id, hash = ask.ask_hash, where = "", label = o.label, index = i }
			table.insert(buttons, answer_button(id, o.label, o.send, given == o.label, status ~= nil and status.waiting == true, answer_danger(ask.ask, o)))
		end
		table.insert(block, button_rows(buttons))
		local fault = if type(ask.answer_problem) == "string" and ask.answer_problem ~= "" then ask.answer_problem
			elseif status then status.reason or "Answer saved on this pad. Check the connection to the service."
			else nil
		if fault then
			table.insert(block, { type = "text", text = fault, color = "#B91C1C", font = { size = 14 } })
		end
		table.insert(rows, { type = "vstack", id = "topics.check." .. topic.id .. "." .. ask.id, align = "leading", spacing = 8, max_width = "infinity",
			frame_align = "leading", padding = { if n > 1 then 14 else 0, 0, 0, 0 }, children = block })
	end
	return rows
end

local function has_checks(topic: any): boolean
	return topic.asks ~= nil and topic.asks[1] ~= nil and topic.asks[1].check == true
end

-- A topic's links, whatever its state: an agent asks the owner to check
-- something by linking it, so a topic still waiting on them needs its link
-- as much as a finished one (the owner, 2026-12-24, of a checklist the card
-- left out: "The card still doesn't give me an example I can click on.").
-- Each is a filled button whose words wrap (no line limit: a cut-off label
-- is the wrong link), apart from the outlined answer buttons. Anything but
-- http(s) never reaches here.
local function link_id(topic_id: string, i: number): string
	return RESULT_ACTION .. "." .. topic_id .. "#" .. tostring(i)
end

local function link_button(id: string, words: string): any
	local button: any = {
		type = "button",
		id = id,
		content = {
			type = "text",
			text = words,
			color = "#FFFFFF",
			font = { size = OPTION_TEXT_SIZE, weight = "medium" },
			align = "leading",
			padding = { 8, OPTION_PAD },
			max_width = "infinity",
		},
		style = "prominent",
		label = words,
		min_height = TOUCH_MIN,
		max_width = "infinity",
	}
	if S.platform == "mac" and S.app_cli == "jevons" then
		-- Catalyst's native bordered buttons paint outside their layout
		-- bounds when the label wraps. Keep the fill inside the hit area.
		button.content.background = "accent"
		button.content.corner = 8
		button.content.min_height = TOUCH_MIN
		button.style = "plain"
	end
	-- Held, it opens the link menu (linkmenu.luau).
	button.on_long_press = true
	return button
end

local function link_rows(topic: any): { any }
	local list = topic.links
	if type(list) ~= "table" or list[1] == nil then
		return {}
	end
	local buttons: { any } = {}
	for i, item in list do
		-- (Held, a thing in another app offers the same thing on the web.)
		-- An app this device does not have is said, not offered: a button
		-- that can only answer "not installed" is a wasted tap.
		local gone = links.unavailable(item.url)
		if gone then
			table.insert(buttons, { type = "text", id = link_id(topic.id, i) .. ".gone", text = gone, color = "secondary", font = { size = 14 } })
			continue
		end
		linkmenu.bind(link_id(topic.id, i), links.held(item.url))
		table.insert(buttons, link_button(link_id(topic.id, i), item.label))
	end
	return { { type = "vstack", spacing = decide.GAP, align = "leading", max_width = "infinity", children = buttons } }
end

-- Each button is bound, as drawn, to the address it showed.
local function remember_links(t: any, topic: any)
	if type(topic.links) ~= "table" or topic.links[1] == nil then
		return
	end
	t.bound = t.bound or {}
	for i, item in topic.links do
		t.bound[link_id(topic.id, i)] = item.url
	end
end

-- A small mark for the corner of an open card: (topic, night) -> a button,
-- or nil for a topic with none. Set by the module that has them
-- (drawings.luau); nil when none does.
M.card_corner = nil :: ((any, boolean) -> any?)?
-- A card this wide has room for the mark in its top row. A narrower one (a
-- phone, a folded Fold) has it under Snooze and Close: in the row it would
-- take a third of the title's width.
local CORNER_ROW_FROM = 520

function M.alerts(): any?
	return notice.row()
end

-- Every card can be put away from itself (the owner, 2026-12-25: "I have no
-- way to dismiss it without talking to you"). This is the one place that
-- decides the control, and both places a card is drawn ask it, so a new kind
-- of card has it without doing anything. A card goes without this button
-- only when its own module draws a Dismiss that does more (own_dismiss).
M.own_dismiss = nil :: ((any) -> boolean)?
local DISMISS_CARD = "topics.dismiss."

local function dismiss_button(topic: any, night: boolean): any?
	if M.own_dismiss and M.own_dismiss(topic) then return nil end
	return { type = "button", id = DISMISS_CARD .. topic.id, title = "Dismiss", label = "Dismiss this card",
		tint = if night then "#C5E2FF" else nil, style = "borderless", min_height = TOUCH_MIN }
end

-- id: the heading's own (CARD_HEAD or REPLY_HEAD: a card is drawn in more
-- than one place at once).
local function card_heading(topic: any, id: string): any
	-- The chip shows a badge, or the start of a long title, and its state
	-- only as a coloured bar: the full title and the state's words are here.
	local shown = shown_state(topic)
	local night = S.platform ~= "android" and S.appearance == "dark"
	-- Held, the card's heading opens the link menu for the topic, as its
	-- chip does (linkmenu.luau).
	linkmenu.bind_place(id, "topic/" .. topic.id)
	return {
		type = "vstack",
		id = id,
		on_long_press = true,
		label = topic.title,
		spacing = 2,
		align = "leading",
		max_width = "infinity",
		children = {
			{ type = "text", text = topic.title, color = "primary", font = { size = 14, weight = "bold" }, max_width = "infinity", frame_align = "leading" },
			{ type = "text", text = state_words(topic), color = if night then "#CADDF9" else STATE_COLOR[shown] or STATE_COLOR[IN_PROGRESS],
				font = { size = 13 }, max_width = "infinity", frame_align = "leading" },
			-- A card that waited for something says why it is back.
			if topic.here then { type = "text", id = "topics.here." .. topic.id, text = "Here because " .. topic.here, color = if night then "#CADDF9" else "secondary",
				font = { size = 13 }, max_width = "infinity", frame_align = "leading" } else nil,
			-- A card that was to wait and cannot: it stays up and says so.
			if topic.wake_problem then { type = "text", id = "topics.wakeproblem." .. topic.id, text = topic.wake_problem, color = if night then "#FCA5A5" else "#B91C1C",
				font = { size = 13 }, max_width = "infinity", frame_align = "leading" } else nil,
		},
	}
end

-- width: the card's.
local function panel(t: any, topic: any, width: number): any
	local night = S.platform ~= "android" and S.appearance == "dark"
	local close = { type = "button", id = CLEAR_ACTION, icon = "close", label = "Close topic", min_width = TOUCH_MIN, min_height = TOUCH_MIN,
		on_dark = night }
	-- The topic's picture, drawn on the Mac from its title (topicart.luau),
	-- with the state's symbol on its corner; without one, the symbol alone.
	topicart.refresh()
	local art = topicart.node(topic.id, ART_SIZE, topic.title, purpose_icon(topic, 18, true), "#FFFFFF")
	local head: { any } = { art or purpose_icon(topic, 20, not night), card_heading(topic, CARD_HEAD .. topic.id) }
	local snooze = { type = "button", id = "topics.when." .. topic.id,
		title = "Snooze",
		label = "Snooze this topic",
		tint = if night then "#C5E2FF" else nil, style = "borderless", min_height = TOUCH_MIN }
	-- The topic's drawings (drawings.luau).
	local corner = if M.card_corner then M.card_corner(topic, night) else nil
	-- Dismiss sits under Snooze and Close, where every card has it in view
	-- without scrolling and it takes nothing from the title's width.
	local top: { any } = { snooze, close }
	local side: { any } = { { type = "hstack", spacing = TOUCH_GAP, align = "top", children = top } }
	local put_away = dismiss_button(topic, night)
	if put_away then table.insert(side, put_away) end
	if corner and width < CORNER_ROW_FROM then
		table.insert(side, corner)
	elseif corner then
		table.insert(top, 1, corner)
	end
	table.insert(head, { type = "vstack", spacing = 8, align = "trailing", children = side })
	local rows: { any } = { { type = "hstack", spacing = TOUCH_GAP, align = "top", children = head } }
	for _, row in link_rows(topic) do
		table.insert(rows, row)
	end
	local fault = t.fault
	if show_prompt(topic) and not topic.answered and not has_checks(topic) then
		local q = if topic.asks then current_ask(t, topic) else topic
		local status = q and M.answer_status(topic.id, q.ask_hash)
		if q and type(q.answer_problem) == "string" and q.answer_problem ~= "" then
			fault = q.answer_problem
		elseif status then
			fault = status.reason or "Answer saved on this pad. Check the connection to the service."
		end
	end
	if fault then
		table.insert(rows, { type = "text", text = fault, color = "#B91C1C", font = { size = 14 } })
	end
	if topic.ephemeral then
		if topic.summary then table.insert(rows, panel_text(topic.summary)) end
		local action = topic.action
		if action == "machine" then
			table.insert(rows, { type = "button", id = "machine.open", title = "Open Mac status", min_height = TOUCH_MIN })
		elseif string.sub(action, 1, 8) == "https://" and links.allowed(action) then
			linkmenu.bind("topics.external." .. topic.id, action)
			table.insert(rows, { type = "link", id = "topics.external." .. topic.id, on_long_press = true, title = "Open " .. (string.match(action, "^https://([^/]+)") or "link"), url = action, https_only = true })
		elseif string.sub(action, 1, 8) == "message:" then
			local name = string.sub(action, 9)
			local msg = M.submission and M.submission(name)
			local buttons: { any } = {}
			if msg then
				table.insert(rows, with_quotes(msg.text, function(piece: string)
					return { type = "text", text = piece, selectable = true }
				end, "card.message." .. topic.id))
				if msg.refused ~= "" then
					table.insert(rows, { type = "text", text = msg.refused, color = "red" })
					table.insert(buttons, { type = "button", id = "chat.retry." .. name, title = "Send again", style = "bordered" })
				end
			else
				table.insert(rows, { type = "text", text = "Waiting for the message to sync." })
			end
			if #buttons > 0 then table.insert(rows, decide.row(buttons)) end
		elseif M.body then
			local node = M.body(topic)
			if node then table.insert(rows, node) end
		end
	elseif topic.summary then
		table.insert(rows, panel_text(topic.summary, nil, "card.summary." .. topic.id))
	end
	if show_prompt(topic) and topic.ask then
		table.insert(rows, panel_text("**Wanted from you:**" .. (if string.find(topic.ask, "^%s*>") then "\n" else " ") .. topic.ask, nil, "card.ask." .. topic.id))
	end
	for _, row in detail_rows(topic) do
		table.insert(rows, row)
	end
	if show_prompt(topic) and type(topic.secret) == "table" then
		table.insert(rows, panel_text("Use the Private input topic to answer this request.", nil, "card.secret." .. topic.id))
	end
	if show_prompt(topic) and not topic.answered then
		for _, row in (if has_checks(topic) then check_rows(t, topic) elseif topic.asks then ask_rows(t, topic) else option_rows(t, topic)) do
			table.insert(rows, row)
		end
	end
	if type(topic.specialist_problem) == "string" and topic.specialist_problem ~= "" then
		table.insert(rows, { type = "text", text = topic.specialist_problem, color = "#B91C1C", font = { size = 14 } })
	end
	if topic.specialist then
		local b = topic.specialist
		local h: any = host
		local ok, values = pcall(h.chat_query, [[SELECT active_run, messages_rev, last_activity, problem
			FROM specialist_thread WHERE id = ?]], { b.id })
		local state = if ok and type(values) == "table" then values[1] else nil
		local active = state and state.active_run
		local status = if active and active ~= "" then "Running"
			elseif state and (tonumber(state.messages_rev) or 0) > 0 then "Idle" else "Waiting for T3"
		local at = state and state.last_activity
		local activity = if type(at) == "string" and string.sub(at, 1, 4) ~= "0001" and #at >= 16
			then " · Last activity " .. string.sub(at, 1, 10) .. " " .. string.sub(at, 12, 16) .. " UTC" else ""
		local run = if type(active) == "string" then active else ""
		local choices = facts.query("SELECT run_id FROM specialist_choice WHERE binding = ?", { b.binding }) or {}
		local stopped, handed = false, false
		for _, choice in choices do
			if choice.run_id == "" then handed = true elseif choice.run_id == run then stopped = true end
		end
		table.insert(rows, panel_text(b.title .. " · " .. b.model))
		table.insert(rows, panel_text(if stopped and run ~= "" then "Stop requested" .. activity else status .. activity))
		if state and type(state.problem) == "string" and state.problem ~= "" then
			table.insert(rows, panel_text(state.problem))
		end
		local voice_name = voice.expert_voice_name(b.id)
		if voice_name then
			table.insert(rows, { type = "button", id = "topics.specialist.voice." .. b.binding,
				title = "Voice: " .. voice_name, min_height = TOUCH_MIN, style = "bordered" })
		end
		table.insert(rows, { type = "link", id = "topics.specialist.link", url = thread_url(b.link), title = "Open in T3 Code", min_height = TOUCH_MIN })
		if run ~= "" and not stopped then
			table.insert(rows, { type = "button", id = "topics.specialist.stop." .. b.binding .. "." .. run, title = "Stop turn", min_height = TOUCH_MIN })
		end
		if not handed then
			table.insert(rows, { type = "button", id = "topics.specialist.back." .. b.binding, title = "Hand back", min_height = TOUCH_MIN })
		else
			table.insert(rows, panel_text("Hand back requested"))
		end
	elseif topic.thread then
		table.insert(rows, { type = "link", id = "topics.thread", url = thread_url(topic.thread), title = "Open in T3 Code", font = { size = 14 } })
	end
	remember_links(t, topic)
	return {
		type = "vstack",
		id = PANEL_ACTION,
		-- A tap on the panel makes the topic the subject (a tap on a button or
		-- link in it does its own thing).
		on_tap = true,
		align = "leading",
		spacing = 6,
		padding = { 4, 14, 10, 8 },
		max_width = "infinity",
		frame_align = "leading",
		background = "background",
		children = rows,
	}
end

-- Every topic this one could wait for: unresolved, lasting, and not itself
-- waiting for this one. In the regular topic order, the snoozed after them.
local function after_choices(t: any, id: string): { any }
	local waits: { [string]: { string } }, all = {}, {}
	for _, topic in display_order(t) do
		if not topic.ephemeral then table.insert(all, topic) end
	end
	for _, item in t.snoozed or {} do
		waits[item.id] = item.waits or {}
		table.insert(all, item)
	end
	local function reaches(from: string, seen: { [string]: boolean }): boolean
		if seen[from] then return false end
		seen[from] = true
		for _, on in waits[from] or {} do
			if on == id or reaches(on, seen) then return true end
		end
		return false
	end
	local out = {}
	for _, topic in all do
		if topic.id ~= id and not topic.resolved and not reaches(topic.id, {}) then
			table.insert(out, topic)
		end
	end
	return out
end

local function after_list(t: any, id: string, width: number, night: boolean): any
	width = math.max(1, width)
	local ink = if night then "#F2F6FC" else "#18344A"
	local control = if night then "#293D56" else "#EAF1FA"
	local function cell(topic: any): any
		local badge = if type(topic.badge) == "string" and topic.badge ~= "" then topic.badge else nil
		local face: { any } = {}
		if badge and badge ~= topic.title then
			table.insert(face, { type = "text", text = badge, color = ink, font = { size = 15, weight = "bold" },
				max_width = "infinity", frame_align = "leading" })
		end
		table.insert(face, { type = "text", text = topic.title, color = ink, font = { size = 14 },
			max_width = "infinity", frame_align = "leading" })
		return { type = "button", id = AFTER_PICK .. topic.id .. " " .. id, style = "plain",
			label = "Until " .. (badge or topic.title) .. " is resolved",
			content = { type = "vstack", spacing = 0, align = "leading", padding = { 6, 10 }, max_width = "infinity", children = face },
			background = control, corner = 12, min_height = TOUCH_MIN, max_width = "infinity" }
	end
	local rows: { any } = { {
		type = "hstack", spacing = TOUCH_GAP, align = "center", max_width = "infinity",
		children = {
			{ type = "text", text = "Snooze until which topic is resolved?", color = ink,
				font = { size = 15, weight = "bold" }, max_width = "infinity", frame_align = "leading" },
			{ type = "button", id = "topics.when." .. id, title = "Back", label = "Back to snooze times",
				tint = if night then "#C5E2FF" else nil, style = "borderless", min_height = TOUCH_MIN },
		},
	} }
	local choices = after_choices(t, id)
	local columns = if width >= AFTER_TWO_COLUMNS then 2 else 1
	for i = 1, #choices, columns do
		if columns == 1 then
			table.insert(rows, cell(choices[i]))
		else
			table.insert(rows, { type = "hstack", spacing = TOUCH_GAP, align = "top", max_width = "infinity",
				children = { cell(choices[i]), if choices[i + 1] then cell(choices[i + 1]) else { type = "spacer", min = 0 } } })
		end
	end
	if #choices == 0 then
		table.insert(rows, { type = "text", text = "There is no other open topic to wait for.", color = ink, font = { size = 14 } })
	end
	return { type = "vstack", spacing = 6, padding = 10, align = "leading", children = rows,
		width = width, background = if night then "#152237" else "#FFFFFF" }
end

-- The scrim behind an open card. Same colour as the usage charts. A tap on
-- it is CARD_DISMISS. The card itself sits at the top; the composer is not
-- under this layer (chat.luau), so a tap there both dismisses and focuses.
local CARD_SCRIM = "#0B1B3359"
local CARD_MARGIN = 12
local LIST_DISMISS = "topics.list.dismiss"

local function strip_background(): string
	return if S.appearance == "dark" then "#1C3047" else "#536E8B"
end
function M.scrim(width: number?): any?
	local c = S.chat
	local t = c and c.topics
	if type(t) ~= "table" or t.selected == nil or t.card == false then
		return nil
	end
	local screen = if host.screen then host.screen() else nil
	local measure_w = if type(width) == "number" and width > 0 then width else panel_room
	local listing = t.snooze_menu == AFTER_MENU .. t.selected.id
	local picking = listing or t.snooze_menu == t.selected.id
	local b = t.selected.specialist
	local voices = b ~= nil and t.voice_menu == b.binding
	local detail
	if voices then
		local prefix = "topics.expertvoice." .. b.binding
		detail = { type = "vstack", id = "topics.expertvoice", align = "leading", spacing = TOUCH_GAP, padding = 10,
			max_width = "infinity", children = {
				{ type = "button", id = "topics.specialist.voice." .. b.binding, title = "Back to topic", min_height = TOUCH_MIN },
				{ type = "text", id = prefix .. ".title", text = "Voice for " .. b.title, font = "headline" },
				{ type = "scroll", id = prefix .. ".list", height = if screen and type(screen.height) == "number" then screen.height * 0.36 else 250,
					max_width = "infinity", children = {
						{ type = "vstack", spacing = TOUCH_GAP, children = voice.expert_voice_rows(b.id, prefix) },
					} },
			} }
	elseif listing then
		detail = after_list(t, t.selected.id, measure_w - 2 * CARD_MARGIN, S.appearance == "dark")
	elseif picking then
		local now = clock.wall()
		local minute = math.floor(now / 60)
		if t.menu_minute ~= minute and host.after and host.invalidate then
			t.menu_minute = minute
			host.after(60 - now % 60, function()
				if t.snooze_menu and t.card ~= false then host.invalidate() end
			end)
		end
		local id = t.selected.id
		detail = calendar.view(now, {
			width = measure_w - 2 * CARD_MARGIN, dark = S.appearance == "dark", left = S.left_handed,
			cancel = "topics.when." .. id, cancel_label = "Cancel snooze",
			after = AFTER_PREFIX .. id,
			action = function(at: number, duration: string?)
				return "topics.until." .. (duration or tostring(at)) .. "." .. id
			end,
		})
	else
		detail = panel(t, t.selected, measure_w - 2 * CARD_MARGIN)
	end
	local limit = if type(screen) == "table" and type(screen.height) == "number" then screen.height * (if picking then 0.68 else 0.55) else 420
	-- Measure the same tree the host draws, including button layout and marks.
	icons.keep(detail)
	icons.resolve(detail)
	local size = system.measure(detail, { width = math.max(1, detail.width or measure_w - 2 * CARD_MARGIN) })
	local private = not picking and t.selected.action == "private"
	if not voices and (private or not size or type(size.height) ~= "number" or size.height > limit) then
		-- A private editor must keep the same parent as the keyboard opens.
		local height = if private and size and type(size.height) == "number" and size.height > 0 then math.min(math.ceil(size.height), limit) else limit
		detail = { type = "scroll", id = "topics.card.scroll", height = height, max_width = "infinity", children = { detail } }
	end
	-- Android uses a fixed dark ink. The native iOS ink follows appearance.
	local night = (picking or S.platform ~= "android") and S.appearance == "dark"
	local edge = chrome.panel_edge(if night then "dark" else "light")
	if detail.type == "scroll" then
		-- The scroll paints over its own outline on Android. Surround it
		-- with the edge itself, with no gap between the clip and the edge.
		detail = { type = "vstack", padding = edge.width, spacing = 0,
			max_width = "infinity", background = edge.color, children = { detail } }
	else
		detail.border = edge
	end
	if not detail.background or detail.background == "background" then detail.background = if night then "#152237" else "#FFFFFF" end
	return {
		type = "zstack",
		id = "topics.layer",
		-- Align the stack AND its full-height frame. The child itself
		-- is only as tall as its content, so aligning it cannot pin it.
		align = "top",
		frame_align = "top",
		max_width = "infinity",
		max_height = "infinity",
		children = {
			-- A label on the common ancestor masks every descendant in VoiceOver.
			{ type = "vstack", id = CARD_DISMISS, on_tap = true, label = "Dismiss topic",
				background = CARD_SCRIM, max_width = "infinity", max_height = "infinity", children = {} },
			{
				type = "vstack",
				frame_align = "top",
				max_width = "infinity",
				padding = { 0, CARD_MARGIN, 0, CARD_MARGIN },
				children = { detail },
			},
		},
	}
end

-- Which message is the latest to name each card: its block there is whole,
-- and earlier mentions are one line (a button is drawn once).
function M.reply_index(messages: { any }): { [string]: any }
	local latest: { [string]: any } = {}
	for _, m in messages do
		if m.cards then
			for _, id in cards_of(m) do
				latest[id] = m.key
			end
		end
	end
	return latest
end

local function known_card(id: string): boolean
	local ok, rows = pcall(host.chat_query, "SELECT 1 AS known FROM topic_identity WHERE id = ?", { id })
	return ok and type(rows) == "table" and rows[1] ~= nil
end

local function reply_button(id: string, label: string, text: string, compact: boolean?): any
	local fill = if compact then nil else "infinity"
	return {
		type = "button",
		id = id,
		label = label,
		style = "bordered",
		min_height = TOUCH_MIN,
		max_width = fill,
		content = { type = "text", text = text, color = "accent", align = "leading", frame_align = "leading", max_width = fill, padding = { 8, OPTION_PAD }, font = { size = OPTION_TEXT_SIZE, weight = "medium" } },
	}
end

local function reply_line(key: any, id: string, words: string, compact: boolean?): any
	return reply_button(REPLY_OPEN .. "." .. tostring(key) .. "." .. id,
		if words == "Open card" then words else "Open card: " .. words, words .. " ›", compact)
end

-- Ask the host for the card's natural width, including its controls and padding.
-- Remove fill requests only from the measurement copy. At the resulting width
-- all rows have room for their natural layout; if it does not fit, keep the
-- full-width layout and let the host wrap where it already would.
local function intrinsic_card(node: any): any
	local copy = table.clone(node)
	copy.id = nil
	if copy.max_width == "infinity" then
		copy.max_width = nil
	end
	if node.children then
		copy.children = {}
		for i, child in node.children do
			copy.children[i] = intrinsic_card(child)
		end
	end
	if type(node.content) == "table" and node.content.type then
		copy.content = intrinsic_card(node.content)
	end
	return copy
end

-- The block under a reply, no wider than what it holds.
local function reply_card(row_id: string, rows: { any }, across: number): any
	local card: any = { type = "vstack", id = row_id, align = "leading", spacing = TOUCH_GAP, padding = { 10, 12, 10, 12 }, max_width = "infinity",
		background = "background", corner = 14, border = chrome.panel_edge(S.appearance), children = rows }
	if across > 0 and system.has("measure") then
		icons.keep(card)
		icons.resolve(card)
		local natural = system.measure(intrinsic_card(card))
		if type(natural) == "table" and type(natural.width) == "number" and natural.width > 0 then
			local width = math.ceil(natural.width)
			if width < across then
				card.width = width
				card.max_width = nil
			end
		end
	end
	return card
end

-- What is drawn under a reply that names cards: each card's ask, its detail
-- whole (with its commands) and its answers, so that it arrives with the
-- reply. room: the width in points a reply's words have. across: the full width of a transcript row.
function M.reply_cards(c: any, m: any, latest: { [string]: any }, room: number?, across: number): { any }
	local out: { any } = {}
	local t = c and c.topics
	if type(t) ~= "table" then
		return out
	end
	for _, id in cards_of(m) do
		local topic = find_topic(t, id)
		local row_id = "topics.reply." .. tostring(m.key) .. "." .. id
		if not topic then
			local asleep: any = nil
			for _, item in t.snoozed or {} do
				if item.id == id then
					asleep = item
				end
			end
			if asleep then
				-- Put away: its heading alone, with Wake where Open card would
				-- be (the owner, 2026-12-25: "reduce the card to just the
				-- heading, replace the open card button with the wake button
				-- and remove any other UI content below").
				if latest[id] == m.key then
					table.insert(out, reply_card(row_id, { {
						type = "hstack", align = "center", spacing = TOUCH_GAP, max_width = "infinity",
						children = {
							{ type = "text", text = asleep.title, color = "primary", font = { size = 14, weight = "bold" }, max_width = "infinity", frame_align = "leading" },
							reply_button(REPLY_WAKE .. "." .. tostring(m.key) .. "." .. id, "Wake " .. asleep.title, "Wake", true),
						},
					} }, across))
				end
			elseif #(t.list or {}) > 0 and not known_card(id) then
				-- A name that was never a card: said, not dropped.
				table.insert(out, { type = "text", id = row_id, text = "The reply names a card that isn't in the list: " .. id, color = "#B91C1C", font = { size = 14 } })
			end
			-- (A card since finished and put away shows nothing.)
		elseif latest[id] ~= m.key then
			table.insert(out, reply_line(m.key, id, topic.title))
		else
			local open = t.selected ~= nil and t.selected.id == id and t.card ~= false
			local heading = card_heading(topic, REPLY_HEAD .. tostring(m.key) .. "." .. id)
			local rows: { any } = { if open then heading else {
				type = "hstack", align = "center", spacing = TOUCH_GAP, max_width = "infinity",
				children = { heading, reply_line(m.key, id, "Open card", true) },
			} }
			local asking = show_prompt(topic) and not answered(topic)
			if asking and type(topic.ask) == "string" and topic.ask ~= "" then
				table.insert(rows, panel_text(topic.ask, "semibold", row_id, room))
			end
			if asking and has_checks(topic) and not open then
				for _, ask in topic.asks do
					local given = ask_answer(topic, ask)
					table.insert(rows, { type = "text", text = (if given then "✓ " .. given .. " · " else "○ ") .. ask.ask, font = { size = 14 }, color = "secondary" })
				end
			end
			-- While its card is up, the buttons are there.
			if not open then
				local options = if asking and not topic.asks then topic.options else nil
				for _, row in text_rows(topic.detail, row_id .. ".detail", room or panel_room - 22, terminal.extra(id, "", options)) do
					table.insert(rows, row)
				end
				if asking and topic.options and not topic.asks and not topic.ephemeral then
					local buttons: { any } = {}
					t.reply_bound = t.reply_bound or {}
					for i, o in topic.options do
						-- One that asks to be confirmed is answered on the card.
						if not o.confirm then
							local bid = REPLY_OPTION .. "." .. id .. "#" .. tostring(i)
							t.reply_bound[bid] = o.send
							table.insert(buttons, answer_button(bid, o.label, o.send, false, answering(id), answer_danger(topic.ask, o)))
						end
					end
					local had = panel_room
					panel_room = 0 -- one under another, each the width of the block
					if #buttons > 0 then
						table.insert(rows, button_rows(buttons))
					end
					panel_room = had
				end
				-- An open card has the button above; this one stands alone.
				local put_away = dismiss_button(topic, S.platform ~= "android" and S.appearance == "dark")
				if put_away then table.insert(rows, put_away) end
			end
			table.insert(out, reply_card(row_id, rows, across))
		end
	end
	return out
end

-- What goes above the transcript: the strip of chips, and under it the
-- panel of the chosen topic. The strip is always there in a thread view,
-- empty when there are no topics, so that topics arriving or going do not
-- change the sheet's structure under a draft being typed (an Android
-- host rebuilds the sheet, and drops the keyboard, when it changes).
-- How wide a chip is, in points: measured when the host can, else
-- estimated from the characters. Cached by what decides it.
local widths: { [string]: number } = {}
-- The topic the agent marked, while a strip is laid out: its chip is wider
-- by the bulb's overhang.
local marked_now: string? = nil
-- The strip's room for chips, while a strip is laid out.
local strip_room = DEFAULT_STRIP_WIDTH - 24

local function text_width(text: string, bold: boolean): number
	local key = text .. (if bold then "|b" else "|r")
	local w = widths[key]
	if not w then
		w = (utf8.len(text) or #text) * ESTIMATED_CHAR_WIDTH
		if host.measure_text then
			local m = host.measure_text(text, { size = CHIP_TEXT_SIZE, weight = if bold then "bold" else "regular" })
			if type(m) == "table" and type(m.width) == "number" then
				w = m.width
			end
		end
		widths[key] = w
	end
	return w
end

-- A chip whose words are wider than CHIP_LINE_MAX wraps them onto two
-- lines: this is the width that holds them in two (half, with room for the
-- break falling between words), never wider than CHIP_WRAP_MAX; nil for a
-- chip that keeps one line.
function chip_wrap_width(topic: any, bold: boolean): number?
	local full = text_width(topic.reserve or chip_text(topic), bold)
	if full <= CHIP_LINE_MAX then
		return nil
	end
	-- Half, with room for the break, but never wider than a chip can be in
	-- the strip (then it takes a third line, and its row grows to hold it).
	local cap = math.max(CHIP_LINE_MAX, strip_room - (TOUCH_MIN + CHIP_GAP) - (2 * CHIP_PAD_H + STATE_DOT_OVERHANG + CHIP_SLACK + MARK_OVERHANG))
	return math.min(cap, math.ceil(full / 2 * CHIP_WRAP_ROOM))
end

-- How many lines a chip's words take at the width it gives them.
local function chip_lines(topic: any, bold: boolean): number
	local w = chip_wrap_width(topic, bold)
	if not w then
		return 1
	end
	return math.max(2, math.ceil(text_width(topic.reserve or chip_text(topic), bold) * CHIP_WRAP_ROOM / w))
end

-- The width of a chip's words at their widest (bold): the width they are
-- given at every state.
function chip_words_width(topic: any): number
	return text_width(topic.reserve or chip_text(topic), true)
end

-- A chip's full height: its face (its lines and padding, never under a
-- touch target) and the room above and below it that every chip keeps for
-- corner marks. The strip's rows are as tall as their tallest chip, so the
-- band never cuts one off.
function chip_full_height(topic: any, bold: boolean, marked: boolean): number
	local lines = chip_lines(topic, bold)
	local face = math.max(TOUCH_MIN, lines * CHIP_LINE_H + 2 * (if lines > 1 then CHIP_PAD_V_WRAPPED else CHIP_PAD_V))
	return face + CHIP_ROOM_TOP + CHIP_ROOM_BOTTOM
end

-- The width a chip is drawn at: its words, its face's padding, the caret
-- when open, the circle sticking out to the left and, when marked, the bulb
-- to the right (chip() lays it out from the same numbers).
function chip_width(topic: any, _open: boolean): number
	-- The same at every state: bold, the caret's room, the circle's room (see chip).
	local wrapped = chip_wrap_width(topic, true)
	local w = (wrapped or chip_words_width(topic)) + 2 * CHIP_PAD_H
		+ chip_left(true, topic.repo_icon ~= nil) + (chip_lead(topic, wrapped ~= nil) - CHIP_PAD_H) + CHIP_SLACK
	w += CHIP_SPACING + text_width(OPEN_CARET, true)
	if topic.id == marked_now then
		w += MARK_OVERHANG
	end
	if topic.repo_icon then
		-- Never narrower than its repo's circle.
		w = math.max(w, REPO_MARK + CHIP_SLACK)
	end
	return w
end

-- The chevron that unfolds the strip: pointing down when folded, up when
-- unfolded. When topics hidden in the folded row are asking for the owner it
-- carries the same question-mark mark the chips use, so nothing that needs
-- them is out of sight. Unfolded, the mark keeps its room and is not
-- drawn, so the arrow is where it was.
local function chevron(expanded: boolean, hidden_asking: boolean): any
	local content: { any } = {}
	if hidden_asking then
		local mark = state_icon(WAITING, ICON_SIZE, false)
		if expanded then
			mark = table.clone(mark)
			mark.opacity = 0
		end
		table.insert(content, mark)
	end
	table.insert(content, { type = "text", text = if expanded then "▴" else "▾", color = "#FFFFFF", font = { size = 20, weight = "bold" } })
	return {
		type = "button",
		id = CHEVRON_ACTION,
		style = "borderless",
		label = if expanded then "Fewer topics" elseif hidden_asking then "More topics, some waiting for you" else "More topics",
		min_width = TOUCH_MIN,
		min_height = TOUCH_MIN,
		content = { type = "hstack", spacing = 4, align = "center", children = content },
	}
end

-- A row of the strip: its chips, then (when it ends the line) the chevron.
local function strip_row(id: string, chips: { any }, chev: any?): any
	local children: { any } = chips
	if chev then
		children = table.clone(chips)
		table.insert(children, { type = "spacer" })
		table.insert(children, chev)
	end
	return {
		type = "hstack",
		id = id,
		-- The host eases chips into place by their ids when the order changes
		-- (a chip changing rows fades). Older apps ignore the key.
		animate_children = true,
		spacing = CHIP_GAP,
		align = "center",
		max_width = "infinity",
		-- A row narrower than the strip (a wrapped last row, or every chip
		-- fitting one line) starts at the leading edge: a stack given spare
		-- room centres what it holds unless told otherwise, on every host.
		frame_align = "leading",
		children = children,
	}
end

-- The open list's scroll, to intoview.luau and highlight.luau.
local STRIP_LIST = "topics.list"

-- The quiet button at the strip's end that lists the snoozed topics.
local function snoozed_button(count: number, open: boolean): any
	-- Tinted when a link named the list it heads (M.show_list).
	return highlight.node({
		type = "button",
		id = SNOOZED_ACTION,
		style = "borderless",
		title = tostring(count) .. " snoozed" .. (if open then " ▴" else ""),
		label = if open then "Hide snoozed topics" else tostring(count) .. " snoozed topics",
		tint = "#FFFFFF",
		min_height = TOUCH_MIN,
	}, STRIP_LIST, { dark = true })
end

-- The button's drawn width: measured where the host can, so the strip wraps
-- where it is drawn; an estimate only on a host that cannot measure.
local snoozed_widths: { [string]: number } = {}
local font_sample = ""
local function snoozed_width(count: number, open: boolean): number
	local key = tostring(count) .. (if open then "o" else "")
	local known = snoozed_widths[key]
	if known then
		return known
	end
	local m = system.measure(snoozed_button(count, open))
	if type(m) == "table" and type(m.width) == "number" then
		snoozed_widths[key] = m.width
		return m.width
	end
	local chars = #(tostring(count)) + 8 + (if open then 2 else 0)
	return chars * ESTIMATED_CHAR_WIDTH + SNOOZED_WIDTH_CHROME
end

-- How long a finished card has before it leaves the pad for good, so its
-- going is never a surprise. Rounded down: it never goes sooner than said.
local function goes_in(at: number, wall: number): string
	local left = at - wall
	if left >= 86400000 then
		return "goes in " .. tostring(math.floor(left / 86400000)) .. "d"
	elseif left >= 3600000 then
		return "goes in " .. tostring(math.floor(left / 3600000)) .. "h"
	end
	return "goes within the hour"
end

-- One snoozed topic: its title, when it wakes (or goes), and Wake.
-- A snoozed topic's row in the list, by its id (a link's one is tinted,
-- highlight.luau). LIST_TOP asks the list for its first row.
local SNOOZED_ROW = "topics.snoozed.row."
local LIST_TOP = "topics.top"

local function snoozed_row(item: any): any
	local until_text = if type(item.goes) == "number" then goes_in(item.goes, clock.wall_ms())
		elseif item.when ~= "" then "until " .. item.when else ""
	-- It comes back when all it waits for has come: what holds it, in the
	-- service's words, and a time of its own.
	local waiting = item.why or ""
	return highlight.node({
		type = "hstack",
		id = SNOOZED_ROW .. item.id,
		spacing = TOUCH_GAP,
		align = "center",
		max_width = "infinity",
		min_height = TOUCH_MIN,
		children = {
			-- Whole, wrapped: Wake beside it wakes this one (never cut off).
			{ type = "text", text = item.title, color = "#FFFFFF", font = { size = CHIP_TEXT_SIZE }, max_width = "infinity", frame_align = "leading" },
			-- What it waits for is named whole, so it may wrap.
			if waiting ~= ""
				then { type = "text", id = "topics.snoozed.after." .. item.id, color = "#FFFFFF", font = { size = 14 },
					text = if item.when ~= "" then "until " .. item.when .. ", and " .. waiting else waiting }
				else { type = "text", id = if item.goes then "topics.snoozed.goes." .. item.id else nil, text = until_text, lines = 1, color = "#FFFFFF", font = { size = 14 } },
			{ type = "button", id = WAKE_PREFIX .. "." .. item.id, title = "Wake", tint = "#FFFFFF", label = "Wake " .. item.title, style = "borderless", min_height = TOUCH_MIN },
		},
	}, STRIP_LIST, { dark = true })
end

-- A node and what it holds, as another copy on the same sheet (LIST_PREFIX).
local function copied(node: any): any
	local out = table.clone(node)
	if type(out.id) == "string" then out.id = LIST_PREFIX .. out.id end
	if type(out.reveal) == "string" then out.reveal = LIST_PREFIX .. out.reveal end
	if type(out.children) == "table" then
		local kids: { any } = {}
		for i, kid in out.children do kids[i] = copied(kid) end
		out.children = kids
	end
	return out
end

-- The action a control means: the bar's own, whichever copy was tapped.
function M.meant(id: string): string
	return if string.sub(id, 1, #LIST_PREFIX) == LIST_PREFIX then string.sub(id, #LIST_PREFIX + 1) else id
end

-- The open list of topics: the whole bar again, every row of it, drawn over
-- the bar and the chat. The bar underneath is the same open or shut, so
-- opening and shutting the list moves nothing in the chat (owner,
-- 2026-12-25: "a modal that hovers over the UI, not something that takes up
-- more space over the top of the chat").
-- chev: the arrow that shuts it, in a column of its own at the right, on the
-- spot the bar's arrow is (bar_height), so it stays put while the topics
-- beside it scroll. tall: how tall the rows are.
local function list_over(scroll: any, chev: any?, bar_height: number, tall: number): any
	local dark = S.appearance == "dark"
	-- The list is as tall as its rows, or as the room it is given: then it
	-- scrolls. (Android sizes a scroll so by itself; an iPad's takes all the
	-- room it is given unless told where to stop.)
	if S.platform ~= "android" then scroll.max_height = tall end
	local inside: any = scroll
	if chev then
		inside = {
			type = "hstack",
			spacing = CHIP_GAP,
			align = "top",
			max_width = "infinity",
			padding = { 0, 0, 0, STRIP_PADDING },
			background = scroll.background,
			children = {
				scroll,
				{ type = "hstack", height = bar_height, align = "center", spacing = 0, children = { chev } },
			},
		}
	end
	return copied({
		type = "zstack",
		id = "topics.list",
		align = "top",
		frame_align = "top",
		max_width = "infinity",
		max_height = "infinity",
		children = {
			-- (A layer beside the panel and not around it: see M.scrim.)
			{ type = "vstack", id = LIST_DISMISS, on_tap = true, label = "Close the topic list",
				background = CARD_SCRIM, max_width = "infinity", max_height = "infinity", children = {} },
			{
				type = "vstack",
				frame_align = "top",
				max_width = "infinity",
				spacing = 0,
				padding = { 0, 0, LIST_LEAVES, 0 },
				children = {
					{
						type = "vstack",
						id = "topics.list.panel",
						max_width = "infinity",
						spacing = 0,
						-- Its lower edge: the panel's own colour under the rows.
						padding = { 0, 0, chrome.panel_edge(S.appearance).width, 0 },
						background = chrome.panel_edge(if dark then "dark" else "light").color,
						shadow = 14,
						children = { inside },
					},
				},
			},
		},
	})
end

-- The bar, and the open list to draw over it (nil while it is shut).
-- width: the sheet's width in points (0 when not known).
function M.strip(c: any, width: number?): ({ any }, any?)
	local t = c and c.topics
	local selected = if type(t) == "table" then t.selected else nil
	local nodes: { any } = {}
	if not pressed_chip then
		strip_order = if type(t) == "table" then display_order(t, here_cards(t)) else {}
	end
	local ordered = strip_order
	if M.applet_badge then
		ordered = table.clone(ordered)
		for i = #ordered, 1, -1 do
			local topic = ordered[i]
			local name = string.match(topic.action or "", "^applet:(.+)$")
			local share = string.match(topic.action or "", "^location:(.+)$")
			if name or (share and M.location_badge) then
				local badge = if name then M.applet_badge(name) else M.location_badge(share, topic.badge)
				if badge then
					topic.live_label, topic.live_icon, topic.reserve, topic.live_alert = badge.label, badge.icon, badge.reserve, badge.alert == true
				else
					table.remove(ordered, i)
				end
			end
		end
	end
	local usable = (if width and width > 0 then width else DEFAULT_STRIP_WIDTH) - 2 * STRIP_PADDING
	-- A text-size change does not necessarily change the window size.
	if host.measure_text then
		local m = host.measure_text("Widgets", { size = CHIP_TEXT_SIZE, weight = "bold" })
		if type(m) == "table" then
			local sample = tostring(m.width) .. "/" .. tostring(m.height)
			if sample ~= font_sample then
				widths, snoozed_widths, font_sample = {}, {}, sample
			end
		end
	end
	local chev_room = TOUCH_MIN + CHIP_GAP
	local expanded = type(t) == "table" and t.expanded == true
	local snoozed: { any } = if type(t) == "table" and type(t.snoozed) == "table" then t.snoozed else {}
	local snoozed_open = #snoozed > 0 and t.snoozed_open == true
	local function is_open(topic: any): boolean
		return selected ~= nil and topic.id == selected.id
	end
	local focus = if type(t) == "table" then t.focus else nil
	marked_now = focus
	strip_room = usable
	-- A chip's height as laid out (its lines, its marks).
	local function height_of(topic: any): number
		return chip_full_height(topic, true, topic.id == focus)
	end
	-- The panel is as wide as the strip, less its own padding (14 and 8).
	panel_room = (if width and width > 0 then width else DEFAULT_STRIP_WIDTH) - 22
	local stale = type(t) == "table" and (t.failures or 0) >= STALE_AFTER
	local showing = type(t) ~= "table" or t.card ~= false
	local function node_of(topic: any): any
		-- The caret is the card. The border is the choice, and it stays when the card is put away.
		local n = chip(topic, is_open(topic) and showing, is_open(topic), waits(topic), topic.id == focus)
		if stale then
			-- Faded: the topics could not be read lately.
			n.opacity = math.min(n.opacity or 1, STALE_OPACITY)
		end
		return n
	end
	local height = 0
	local rows: { any } = {}
	local list: any? = nil
	if #ordered > 0 or #snoozed > 0 then
		-- The "N snoozed" button is the last thing in the strip, laid out as a
		-- chip is (and so out of sight in a folded row, until it is unfolded).
		-- (The bar never says the list is open: the list is drawn over it.)
		local entry: any? = if #snoozed > 0 then snoozed_button(#snoozed, false) else nil
		local entry_w = if #snoozed > 0 then snoozed_width(#snoozed, false) else 0
		-- Do they all fit on one line?
		local total = 0
		for i, topic in ordered do
			total += chip_width(topic, is_open(topic)) + (if i > 1 then CHIP_GAP else 0)
		end
		if entry then
			total += entry_w + (if #ordered > 0 then CHIP_GAP else 0)
		end
		local fits = total <= usable
		local hidden_asking = false
		if fits then
			local chips: { any } = {}
			local tallest = CHIP_HEIGHT
			for _, topic in ordered do
				table.insert(chips, node_of(topic))
				tallest = math.max(tallest, height_of(topic))
			end
			if entry then
				table.insert(chips, entry)
			end
			table.insert(rows, strip_row("topics.row.1", chips, nil))
			height = tallest + 2 * STRIP_PADDING_V
		else
			-- One row: as many chips as fit beside the chevron, the open one
			-- always among them, and at least one.
			local chips: { any } = {}
			local placed: { any } = {}
			local used = 0
			local shown: { [string]: boolean } = {}
			for _, topic in ordered do
				local w = chip_width(topic, is_open(topic)) + (if #chips > 0 then CHIP_GAP else 0)
				if #chips > 0 and used + w > usable - chev_room then
					break
				end
				used += w
				shown[topic.id] = true
				table.insert(chips, node_of(topic))
				table.insert(placed, topic)
			end
			-- One going off this moment is seen, wherever it stands: it takes
			-- the place of the last chips that are not, for as long as it does.
			for _, topic in ordered do
				if topic.live_alert and not shown[topic.id] then
					local w = chip_width(topic, false) + CHIP_GAP
					while #placed > 0 and used + w > usable - chev_room do
						local last = placed[#placed]
						if last.live_alert or (selected and last.id == selected.id) then break end
						used -= chip_width(last, is_open(last)) + (if #placed > 1 then CHIP_GAP else 0)
						shown[last.id] = nil
						table.remove(placed)
						table.remove(chips)
					end
					if used + w <= usable - chev_room or #placed == 0 then
						used += w
						shown[topic.id] = true
						table.insert(placed, topic)
						table.insert(chips, node_of(topic))
					end
				end
			end
			if selected and not shown[selected.id] then
				for _, topic in ordered do
					if topic.id == selected.id then
						shown[placed[#placed].id] = nil
						chips[#chips], placed[#placed] = node_of(topic), topic
						shown[topic.id] = true
					end
				end
			end
			local tallest = CHIP_HEIGHT
			for _, topic in ordered do
				if shown[topic.id] then
					tallest = math.max(tallest, height_of(topic))
				end
			end
			for _, topic in ordered do
				if not shown[topic.id] and waits(topic) then
					hidden_asking = true
				end
			end
			table.insert(rows, strip_row("topics.row.1", chips, chevron(false, hidden_asking)))
			height = tallest + 2 * STRIP_PADDING_V
		end
		if snoozed_open or (expanded and not fits) then
			-- Open: wrapped rows in the same order, then (when listed) the
			-- snoozed topics, one to a row. A column at the right is the
			-- chevron's (pointing up) when the chips do not fit one line.
			local rows: { any } = {}
			local row: { any } = {}
			local used = 0
			local index = 1
			local room = usable - (if fits then 0 else chev_room)
			if entry then
				entry, entry_w = snoozed_button(#snoozed, snoozed_open), snoozed_width(#snoozed, snoozed_open)
			end
			local reveal: string? = nil
			-- The row holding the "N snoozed" button: opening the list reveals
			-- from there (the host scrolls it to the top of the strip, or as
			-- far as the end of the list allows).
			local header_row: string? = nil
			-- Each row's height: its tallest chip's.
			local row_heights: { number } = {}
			local row_h = CHIP_HEIGHT
			local function close_row()
				table.insert(rows, strip_row("topics.row." .. tostring(index), row, nil))
				table.insert(row_heights, row_h)
				index += 1
				row, used, row_h = {}, 0, CHIP_HEIGHT
			end
			local function place(node: any, node_w: number, node_h: number?)
				local w = node_w + (if #row > 0 then CHIP_GAP else 0)
				if #row > 0 and used + w > room then
					close_row()
					w = node_w
				end
				used += w
				table.insert(row, node)
				row_h = math.max(row_h, node_h or CHIP_HEIGHT)
			end
			for _, topic in ordered do
				place(node_of(topic), chip_width(topic, is_open(topic)), height_of(topic))
			end
			if entry then
				place(entry, entry_w)
				header_row = "topics.row." .. tostring(index)
			end
			if #row > 0 then
				close_row()
			end
			if snoozed_open then
				local asked = if type(t.reveal) == "string" and string.sub(t.reveal, 1, #SNOOZED_ROW) == SNOOZED_ROW then t.reveal else nil
				for _, item in snoozed do
					local mine = asked == SNOOZED_ROW .. item.id
					table.insert(rows, snoozed_row(item))
					-- A topic a link named: its own row, not just the list's start.
					if mine then reveal = asked end
				end
				-- A link named the list: the topics under its button.
				if header_row then
					highlight.section(rows, STRIP_LIST, CHIP_GAP, function(row: any): boolean
						return row.id == WAKE_FAULT_ID
					end, { id = SNOOZED_ACTION, row = header_row, dark = true })
				end
				if t.wake_fault then
					table.insert(rows, { type = "text", id = WAKE_FAULT_ID, text = t.wake_fault, color = "#B91C1C", font = { size = 14 } })
				end
				-- What the strip is asked to bring into view: a failed wake
				-- (the line under the list) over the list's header.
				if t.wake_fault and t.reveal == WAKE_FAULT_ID then
					reveal = WAKE_FAULT_ID
				elseif t.reveal == SNOOZED_ACTION then
					reveal = header_row
				end
			end
			-- A link to the list itself: from its first row, wherever it stood.
			if t.reveal == LIST_TOP then
				reveal = "topics.row.1"
			end
			intoview.drawn(STRIP_LIST)
			local tall = 2 * STRIP_PADDING_V + CHIP_GAP * (#rows - 1)
			for i, r in rows do
				local h = row_heights[i]
				if not h then
					icons.keep(r)
					icons.resolve(r)
					local measured = system.measure(r, { width = room })
					h = if measured and type(measured.height) == "number" and measured.height > 0 then measured.height else CHIP_HEIGHT
				end
				tall += h
			end
			-- Room at the two ends scrolls with the rows. Outer padding would cut
			-- a moving badge off before the panel's edge.
			rows[1].padding = { STRIP_PADDING_V, 0, if #rows == 1 then STRIP_PADDING_V else 0, 0 }
			if #rows > 1 then rows[#rows].padding = { 0, 0, STRIP_PADDING_V, 0 } end
			list = list_over({
				type = "scroll",
				id = "topics.strip",
				clip = true,
				background = strip_background(),
				max_width = "infinity",
				-- The width the chips were laid out in (hosts ignore it).
				room = room,
				-- Whatever the owner just opened below the visible rows is
				-- scrolled into view: the host animates to `reveal` (a row's id)
				-- when `reveal_token` changes, as far as the content allows. A
				-- token first seen is taken as already shown.
				reveal = reveal,
				reveal_token = t.reveal_token or 0,
				padding = { 0, STRIP_PADDING, 0, if fits then STRIP_PADDING else 0 },
				spacing = CHIP_GAP,
				children = rows,
			}, if fits then nil else chevron(true, hidden_asking), height, tall)
		end
	end
	if #rows > 0 then
		rows[1].padding = { STRIP_PADDING_V, 0, STRIP_PADDING_V, 0 }
	end
	-- The strip is always in the tree, empty when there are no topics, so
	-- that topics coming and going do not change the sheet's structure (an
	-- Android host rebuilds the sheet, and drops the keyboard, when it
	-- does). It is a scroll with a fixed height: its row is refilled in place.
	-- Open or shut, it is the same bar (the open list lies over it).
	table.insert(nodes, {
		type = "scroll",
		id = "topics.strip",
		hide_indicators = true,
		-- A chip may animate past the row's edge.
		clip = false,
		background = strip_background(),
		max_width = "infinity",
		height = height,
		-- The width the chips were laid out in (hosts ignore it; the tests
		-- and a reader of the tree use it).
		room = usable,
		padding = if #rows > 0 then { 0, STRIP_PADDING } else nil,
		spacing = CHIP_GAP,
		children = if #rows > 0 then rows else nil,
	})
	if not M.pad_cards then
		local off = notice.row()
		if off then table.insert(nodes, off) end
	end
	-- The slot stays, empty. The card is a modal over the chat (M.scrim), not a
	-- row of the strip: a row that came and went rebuilt the sheet and threw
	-- the reader to the newest message (owner session, 2026-12-14). The empty
	-- slot keeps that outline. Older apps ignore animate_children.
	local panel_slot: any = { type = "vstack", id = "topics.panel.slot",
		height = if #rows > 0 then 2 else 0, background = chrome.panel_edge(S.appearance).color, animate_children = true, spacing = 0, max_width = "infinity", children = {} }
	table.insert(nodes, panel_slot)
	return nodes, list
end

-- The line over one of the owner's messages: the device it came from,
-- when that is worth saying, and the topic it went under. topic is the
-- title this pad sent it under, or the id the daemon read back.
function M.caption(c: any, topic: string?, device: string?): any
	local t = c and c.topics
	local title = topic
	if topic and type(t) == "table" then
		for _, have in t.list do
			if have.id == topic then
				title = have.title
				break
			end
		end
	end
	local text = if device and title then device .. " › " .. title elseif title then "› " .. title else tostring(device or "")
	return { type = "text", text = text, lines = 1, truncation = "tail", color = "white", opacity = 0.8, font = { size = 13, weight = "bold" } }
end

-- The shortest name of a topic for a line of the transcript: its badge, by
-- its id, else the title it was sent under, else the id itself.
function M.short_name(c: any, id: string?, title: string?): string?
	local t = c and c.topics
	if id and type(t) == "table" then
		for _, have in t.list do
			if have.id == id then
				return chip_text(have)
			end
		end
	end
	return title or id
end

-- Sends an option's words, as typing them under this topic would. The
-- option is marked chosen only once the daemon has taken them: a send that
-- fails leaves every button as it was, and the failure is shown as a typed
-- send's is.
local function pick_option(t: any, topic: any, index: number, label: string, words: string)
	if topic.purpose == "try" and label == "Still wrong" then
		t.subject, t.auto = true, false
		M.hide_card()
		if host.field then host.field("chat.draft", { command = "focus" }) end
		return
	end
	t.confirm = nil
	t.chosen = t.chosen or {}
	-- Tapping an answer is the owner's act: the words name this topic
	-- themselves, as it stands now, and answer the question it asks now; the
	-- agent needs no note to know what they answer, and the answer ends the
	-- choice of the topic (the daemon drops its record, M.answered).
	t.subject, t.auto = true, false
	-- The card closes the moment an answer is tapped (owner, 2026-12-13),
	-- and the topic shows as answered at once (greyed, at the back): this
	-- pad's own note, until the answer reaches the thread and the daemon is
	-- told (M.answered). If it does not get through, step() opens the card
	-- again with the failure (t.answering).
	t.fault = nil
	local waited = topic.state == WAITING
	if waited then
		memory.answered[topic.id] = note_of(topic.answer_key)
	end
	last_status = nil
	local went = send_answer({
		topic = {
			id = topic.id,
			title = topic.title,
			waiting = waited,
			ask_hash = topic.ask_hash,
			answer_key = topic.answer_key,
			ask_key = topic.ask_key,
			chosen = true,
		},
		index = index,
		label = label,
		words = words,
		print = topic.print,
	})
	if not went then
		if waited then
			memory.answered[topic.id] = nil
		end
		t.fault = "Your answer didn't go. Try again."
		return
	end
	t.answering = t.answering or {}
	t.answering[topic.id] = { waited = waited, hash = topic.ask_hash, owned = t.owned }
	if t.selected and t.selected.id == topic.id then
		if pick(t, "", "answer") then
			t.answering[topic.id].folded_at = t.shared_at
			fold(t)
		end
	end
end

-- A topic's answer reached the thread (chat.luau, on the daemon's word or a
-- read that found it). The option is marked chosen while the topic still
-- asks what it answered; the topic is marked answered against that
-- question, never a later one (the daemon refuses an ask_hash that is not
-- the current one). An answer to one of a topic's questions (ans.ask) marks
-- that question answered, not the topic.
function M.answered(c: any, ans: any)
	if type(ans) ~= "table" or type(ans.topic) ~= "table" then
		return
	end
	local t = c and c.topics
	if type(t) == "table" and type(t.answering) == "table" then
		t.answering[ans.topic.id] = nil
	end
end

-- Sends the answer to one of a topic's questions: the whole path, as one
-- message in the owner's words naming the question and the answers, a send
-- of the turn machine's. Its identity is the question (its ask_hash) and the
-- path, so two questions of one topic are two messages, the same path is
-- sent once, and a changed answer is a new one. The question settles at
-- once (decided, here; on every pad once it reaches the thread and the
-- daemon is told, M.answered) and the next one still asking comes up; the
-- card closes when none is left. One that does not get through opens the
-- card again on this question, at the level of the last answer, with the
-- failure (step, t.answering).
local function pick_ask(t: any, topic: any, ask: any, labels: { string })
	t.confirm = nil
	t.fault = nil
	t.subject, t.auto = true, false
	local path = table.concat(labels, PATH_SEP)
	memory.asked = memory.asked or {}
	memory.asked[topic.id] = memory.asked[topic.id] or {}
	local note = note_of(tostring(ask.ask_hash))
	note.path = path
	memory.asked[topic.id][ask.id] = note
	-- A check's send words name it ("voice: Still wrong"), so they are the
	-- whole message; a question's are said after its name.
	local words = answer_words(ask, labels)
	if ask.check then
		for _, o in ask.options do
			if o.label == labels[1] then words = o.send end
		end
	end
	local f = flow_of(t, topic)
	f.cursor = nil
	set_path(t, topic, ask, {})
	last_status = nil
	local went = send_answer({
		topic = {
			id = topic.id,
			title = topic.title,
			waiting = topic.state == WAITING,
			ask_hash = ask.ask_hash,
			answer_key = tostring(topic.answer_key) .. "|ask:" .. ask.id .. "|" .. path,
			ask_key = topic.ask_key,
			chosen = true,
		},
		ask = { id = ask.id, ask_hash = ask.ask_hash, labels = table.clone(labels) },
		index = #labels,
		label = labels[#labels],
		words = words,
		print = topic.print,
	})
	if not went then
		memory.asked[topic.id][ask.id] = nil
		local back: { string } = table.clone(labels)
		table.remove(back)
		f.cursor = ask.id
		set_path(t, topic, ask, back)
		t.fault = "Your answer didn't go. Try again."
		return
	end
	t.answering = t.answering or {}
	t.answering[topic.id] = { ask = ask.id, hash = ask.ask_hash, labels = table.clone(labels), owned = t.owned }
	if ask.check and labels[1] == "Still wrong" then
		-- As on a try card with one question: the card makes way, still the
		-- chosen topic, and the message box asks what is wrong. The check is
		-- recorded failed as well, and the others wait on the card.
		M.hide_card()
		if host.field then host.field("chat.draft", { command = "focus" }) end
	elseif t.selected and t.selected.id == topic.id and answered(topic) then
		-- Nothing left to ask: the card closes, as for a topic's one answer.
		if pick(t, "", "answer") then
			t.answering[topic.id].folded_at = t.shared_at
			fold(t)
		end
	end
end

function open_notified(t: any)
	local n = memory.notified
	if type(n) ~= "table" then
		return
	end
	local age = now() - n.at
	if age < 0 or age > NOTIFIED_WAIT then
		memory.notified = nil
		-- Never silent: the tap was for a topic this pad never came to list.
		if age > NOTIFIED_WAIT then S.show_toast("That topic is no longer here.") end
		return
	end
	-- Read: the daemon's list (t.version), or any list this pad has applied.
	-- The shared replica is not read again until it changes, so a pad that
	-- is already running holds its list and never clears t.version's
	-- successor (a tap on a notification with the app open did nothing,
	-- 2026-12-22).
	if not t.version and not t.listed then
		return -- the list has not been read yet
	end
	local topic = find_topic(t, n.topic)
	if not topic then
		return -- not on the list (yet): it waits out NOTIFIED_WAIT
	end
	memory.notified = nil
	-- Opened by the owner's hand, as a tap on its chip.
	t.confirm = nil
	if not pick(t, topic.id, "tap") then return end
	t.selected, t.auto, t.subject, t.owned = topic, false, true, true
	show_card(t)
	t.hold = nil
	fold_list(t)
	if SELECTED_FIRST then
		touch(topic.id)
	end
	-- An answer pressed on the notification: only for the question the
	-- notification showed, still asked and not yet answered. Sent by the
	-- same call the panel's button makes, a confirmation first when the
	-- answer wants one.
	local option = if n.option and topic.options then topic.options[n.option] else nil
	local done = t.chosen[topic.id]
	if option and topic.state == WAITING and not finished_prompt(topic) and not topic.answered and not t.pending and n.ask_hash ~= nil and topic.ask_hash == n.ask_hash and not (done and done.print == topic.print) then
		if option.confirm then
			t.confirm = { topic = topic.id, index = n.option, label = option.label, send = option.send, print = topic.print }
		else
			pick_option(t, topic, n.option, option.label, option.send)
		end
	end
end

local function wish(t: any, id: string, choice: string, hash: string): boolean
	local at = clock.choice_ms()
	local ok, err = facts.exec([[INSERT INTO snooze_wish(topic_id, choice, at, ask_hash) VALUES(?, ?, ?, ?)
		ON CONFLICT(topic_id) DO UPDATE SET choice=excluded.choice, at=excluded.at, ask_hash=excluded.ask_hash]],
		{ id, choice, at, hash })
	if ok then t.wish_at = at elseif host.event then host.event("client.error", tostring(err), {}) end
	return ok
end

-- Asks the daemon to put a topic away until the chosen time. The daemon
-- keeps it (every pad shares it); here the topic leaves the strip at once, and
-- the next read confirms. A refusal puts nothing away and says so in the panel.
local function snooze_topic(t: any, id: string, choice: any)
	if type(choice) ~= "string" or choice == "" then
		return
	end
	t.fault = nil
	local topic = find_topic(t, id)
	if not topic then
		return
	end
	if not wish(t, id, choice, topic.ask_hash or "") then
		t.fault = "Couldn’t save the snooze. Try again."
	elseif t.selected and t.selected.id == id then
		dismiss(t)
		local at = tonumber(choice:match("^until:(%d+)$"))
		if choice == "1h" or choice == "4h" then
			at = t.wish_at + (if choice == "1h" then 1 else 4) * 3600000
		end
		if at then S.show_toast("Back " .. clock.wake_time(math.floor(at / 1000))) end
		local on = choice:match("^after:(.+)$")
		if on then
			local other = find_topic(t, on)
			local name = if other then other.badge or other.title else nil
			for _, item in t.snoozed or {} do
				if item.id == on then name = item.badge or item.title end
			end
			S.show_toast("Back when " .. (name or "that topic") .. " is resolved")
		end
	end
end

-- Asks the strip to bring something it just opened into view: what (a row's
-- id or an action) and a new token, which is how the host knows it is new.
-- A list that is not on screen yet (a link opened it) is drawn first with
-- the token it had: the hosts take a scroll's first token as shown already
-- (intoview.luau).
local function reveal_in_strip(t: any, what: string)
	t.reveal = what
	highlight.clear(STRIP_LIST)
	intoview.change(STRIP_LIST, function()
		local c = S.chat
		local now = c and c.topics
		if type(now) == "table" then
			now.reveal_token = (now.reveal_token or 0) + 1
		end
	end)
end

-- Words for a wake that did not take, shown under the snoozed list, where
-- they would otherwise be below the strip's last visible row.
local function wake_failed(t: any, words: string)
	t.wake_fault = words
	reveal_in_strip(t, WAKE_FAULT_ID)
end

-- Ends a snooze early.
local function wake_topic(t: any, id: string): boolean
	t.wake_fault = nil
	local ok = wish(t, id, "", "")
	if not ok then wake_failed(t, "Couldn’t wake it. Try again.") end
	return ok
end

-- A widget fired; true when it was one of this module's.
function M.action(id: string, value: any): boolean
	if type(value) == "boolean" and string.sub(id, 1, #PICK_ACTION + 1) == PICK_ACTION .. "."
		and string.sub(id, -6) == ".press" then
		if value then
			pressed_chip = id
		elseif pressed_chip == id then
			pressed_chip = nil
		end
		return true
	end
	local c = S.chat
	local t = c and c.topics
	if type(t) == "table" then
		-- State from a bundle before this one may lack newer fields.
		t.list, t.closed, t.chosen = t.list or {}, t.closed or {}, t.chosen or {}
	end
	if terminal.action(id) then
		return true
	end
	if string.sub(id, 1, #DISMISS_CARD) == DISMISS_CARD and type(t) == "table" then
		snooze_topic(t, string.sub(id, #DISMISS_CARD + 1), "dismiss")
		return true
	end
	if notice.action(id) then
		return true
	end
	local linked_topic, link_index = string.match(id, "^topics%.result%.(.+)#(%d+)$")
	if linked_topic then
		local topic = if type(t) == "table" then find_topic(t, linked_topic) else nil
		local item = if topic and type(topic.links) == "table" then topic.links[tonumber(link_index)] else nil
		local url = if item then item.url else nil
		local bound = if type(t) == "table" and type(t.bound) == "table" then t.bound[id] else nil
		if type(url) == "string" and url == bound and (links.allowed(url) or links.app(url)) then
			links.on_link({ url = url, topic = topic.id }, S.show_toast)
		end
		return true
	end
	if id == CARD_DISMISS then
		if type(t) == "table" then
			M.hide_card()
		end
		return true
	end
	local menu = string.match(id, "^topics%.specialist%.voice%.(.+)$")
	local binding, voice_action, index = string.match(id, "^topics%.expertvoice%.([^.]+)%.(%a+)%.(%d+)$")
	if menu or binding then
		local b = t and t.selected and t.selected.specialist
		if t and t.card ~= false and b and b.binding == (menu or binding) then
			if menu then
				t.voice_menu = if t.voice_menu == menu then nil else menu
			elseif t.voice_menu == binding then
				voice.expert_voice_action(b.id, voice_action, tonumber(index) or 0)
			end
		end
		return true
	end
	local back = string.match(id, "^topics%.specialist%.back%.(.+)$")
	local stop, run = string.match(id, "^topics%.specialist%.stop%.([^.]+)%.(.+)$")
	if back or stop then
		local b = t and t.selected and t.selected.specialist
		if b and b.binding == (back or stop) then
			local ok = facts.exec([[INSERT INTO specialist_choice(thread_id, binding, run_id) VALUES (?, ?, ?)
				ON CONFLICT(binding, run_id) DO NOTHING]], { b.id, b.binding, run or "" })
			if not ok then
				t.fault = "Couldn’t save this choice. Check device storage."
			elseif back then
				dismiss(t)
			end
		end
		return true
	end
	if id == CLEAR_ACTION then
		if type(t) == "table" then
			-- Closed by hand: it stays shut until it changes, and the next one
			-- does not open by itself (unless CHAIN_OPEN) until the sheet is
			-- opened again or another topic asks.
			if t.selected then
				t.closed[t.selected.id] = note_of(t.selected.ask_key, CLOSE_QUIET)
			end
			dismiss(t)
		end
		return true
	end
	if id == LIST_DISMISS then
		if type(t) == "table" then fold_list(t) end
		return true
	end
	if id == CHEVRON_ACTION then
		if type(t) == "table" then
			-- Unfolded (or the snoozed listed): fold all of it; else unfold.
			if t.expanded or t.snoozed_open then
				fold_list(t)
			else
				t.expanded = true
			end
		end
		return true
	end
	if id == SNOOZED_ACTION then
		if type(t) == "table" then
			t.snoozed_open = not t.snoozed_open
			t.wake_fault = nil
			-- Opened: the list may be below the visible rows, so the strip
			-- scrolls to it. Closing leaves the view where it is.
			if t.snoozed_open then reveal_in_strip(t, SNOOZED_ACTION) end
		end
		return true
	end
	local after_of = string.match(id, "^topics%.after%.(.+)$")
	local on, waiter = string.match(id, "^topics%.afterpick%.(%S+) (%S+)$")
	if after_of or on then
		local subject = after_of or waiter
		if t and t.selected and t.selected.id == subject and t.card ~= false then
			if after_of and t.snooze_menu == after_of then
				t.snooze_menu = AFTER_MENU .. after_of
			elseif on and t.snooze_menu == AFTER_MENU .. waiter then
				t.snooze_menu = nil
				snooze_topic(t, waiter, "after:" .. on)
			end
		end
		return true
	end
	local menu = id:match("^topics%.when%.(.+)$")
	local stamp, target = id:match("^topics%.until%.(%d+h?)%.(.+)$")
	if menu or target then
		if t and t.selected and t.selected.id == (menu or target) and t.card ~= false then
			if menu then
				-- From the list of topics, this goes back to the times.
				t.snooze_menu = if t.snooze_menu == menu then nil else menu
			elseif t.snooze_menu == target then
				t.snooze_menu = nil
				if stamp == "1h" or stamp == "4h" then
					snooze_topic(t, target, stamp)
				elseif not tonumber(stamp) or tonumber(stamp) <= clock.wall() then
					t.fault = "That time has passed. Choose another time."
				else
					snooze_topic(t, target, "until:" .. stamp .. "000")
				end
			end
		end
		return true
	end
	local wake_of = string.match(id, "^" .. WAKE_PREFIX .. "%.(.+)$")
	if wake_of then
		if type(t) == "table" then
			wake_topic(t, wake_of)
		end
		return true
	end
	if id == ASK_CHANGE then
		local topic = if type(t) == "table" and t.selected then find_topic(t, t.selected.id) else nil
		if topic and topic.asks then
			local ask = current_ask(t, topic)
			t.changing = t.changing or {}
			t.changing[topic.id .. "\0" .. ask.id] = ask.ask_hash
			own(t)
		end
		return true
	end
	if id == ASK_BACK or id == ASK_NEXT then
		local topic = if type(t) == "table" and t.selected then find_topic(t, t.selected.id) else nil
		if topic and topic.asks then
			t.confirm = nil
			own(t)
			local ask, index = current_ask(t, topic)
			local labels = path_of(t, topic, ask)
			local f = flow_of(t, topic)
			if id == ASK_BACK and #labels > 0 then
				-- Up one level of the tree.
				table.remove(labels)
				set_path(t, topic, ask, labels)
			elseif id == ASK_BACK and index > 1 then
				f.cursor = topic.asks[index - 1].id
			elseif id == ASK_NEXT and index < #topic.asks then
				f.cursor = topic.asks[index + 1].id
			end
		end
		return true
	end
	if string.sub(id, 1, #ASK_DETAIL_PREFIX + 1) == ASK_DETAIL_PREFIX .. "." then
		return true
	end
	if string.sub(id, 1, #ASK_OPTION + 1) == ASK_OPTION .. "." then
		local b = if type(t) == "table" and t.bound then t.bound[id] else nil
		local topic = if b and t.selected and t.selected.id == b.topic then find_topic(t, b.topic) else nil
		-- A check waits only for its own answer, not for another's.
		local sending = false
		if b and topic then
			if has_checks(topic) then
				local status = M.answer_status(topic.id, b.hash)
				sending = status ~= nil and status.waiting == true
			else
				sending = answering(topic.id)
			end
		end
		if b and topic and topic.asks and not sending then
			local ask: any = nil
			for _, a in topic.asks do
				if a.id == b.ask then
					ask = a
				end
			end
			-- Only for the question as it was drawn, at the level it was drawn.
			local labels = if ask and ask.ask_hash == b.hash then path_of(t, topic, ask) else nil
			if ask and (ask.check or not ask.answer) and labels and table.concat(labels, "\0") == b.where then
				local q = walk(ask, labels)
				local option = q and q.options[b.index]
				if option and option.label == b.label then
					-- (An answer names its topic itself: tapping one is not
					-- choosing the topic, and tells the agent nothing apart.)
					t.auto = false
					local next_labels = table.clone(labels)
					table.insert(next_labels, option.label)
					flow_of(t, topic).cursor = ask.id
					if walk(ask, next_labels) then
						-- More to ask on this path: the next level, nothing sent.
						t.confirm = nil
						set_path(t, topic, ask, next_labels)
					elseif table.concat(next_labels, PATH_SEP) == ask_answer(topic, ask) then
						-- The answer it already has: nothing to send (it went
						-- once); on to the next question.
						t.confirm = nil
						flow_of(t, topic).cursor = nil
						set_path(t, topic, ask, {})
						if answered(topic) then
							dismiss(t)
						end
					elseif option.confirm then
						t.confirm = { topic = topic.id, ask = ask.id, hash = ask.ask_hash, labels = next_labels, send = answer_words(ask, next_labels), print = topic.print }
					else
						pick_ask(t, topic, ask, next_labels)
					end
				end
			end
		end
		return true
	end
	if string.sub(id, 1, #DETAIL_PREFIX + 1) == DETAIL_PREFIX .. "." then
		-- Something inside the detail was touched: nothing to do here.
		return true
	end
	if id == PANEL_ACTION then
		-- Touching an automatic panel explicitly chooses the topic.
		if type(t) == "table" and t.selected then
			own(t)
		end
		return true
	end
	if id == CONFIRM_NO then
		if type(t) == "table" then
			t.confirm = nil
		end
		return true
	end
	if id == CONFIRM_YES and type(t) == "table" and t.confirm and t.confirm.ask then
		-- An answer to one of a topic's questions, as it was when tapped.
		local c = t.confirm
		t.confirm = nil
		local topic = if t.selected and t.selected.id == c.topic and not answering(c.topic) then find_topic(t, c.topic) else nil
		for _, a in (topic and topic.asks) or {} do
			if a.id == c.ask and a.ask_hash == c.hash and not a.answer then
				pick_ask(t, topic, a, c.labels)
			end
		end
		return true
	end
	if id == CONFIRM_YES then
		local ask = if type(t) == "table" then t.confirm else nil
		local taken = ask ~= nil and t.selected ~= nil and (answering(ask.topic) or t.chosen[ask.topic] ~= nil and t.chosen[ask.topic].print == t.selected.print)
		if ask and not taken and t.selected and t.selected.id == ask.topic and unchanged(t, ask.topic, ask.print) then
			pick_option(t, t.selected, ask.index, ask.label, ask.send)
		else
			-- The topic or its answers changed since the tap: nothing is sent.
			t.confirm = nil
		end
		return true
	end
	-- Wake under a reply: the same wish. Its failure is said here, since the
	-- snoozed list that holds the fault's line may be folded.
	local reply_wake = string.match(id, "^" .. REPLY_WAKE .. "%.[^%.]*%.(.+)$")
	if reply_wake then
		if type(t) == "table" and not wake_topic(t, reply_wake) then
			S.show_toast("Couldn’t wake it. Try again.")
		end
		return true
	end
	local open_id = string.match(id, "^" .. REPLY_OPEN .. "%.[^%.]*%.(.+)$")
	if open_id then
		if type(t) == "table" then
			if t.selected and t.selected.id == open_id then
				show_card(t)
			else
				-- As a tap on its chip.
				M.action(PICK_ACTION .. "." .. open_id, value)
			end
		end
		return true
	end
	local reply_of, reply_index = string.match(id, "^" .. REPLY_OPTION .. "%.(.+)#(%d+)$")
	if reply_of then
		if type(t) == "table" and not answering(reply_of) then
			local n = tonumber(reply_index) :: number
			local topic = find_topic(t, reply_of)
			local option = topic and topic.options and topic.options[n]
			local bound = t.reply_bound and t.reply_bound[id]
			local done = t.chosen[reply_of]
			-- Only the words on the button when it was drawn, for a question
			-- still open. An answer from under the reply leaves whatever the
			-- owner has open where it is.
			if topic and option and bound == option.send and show_prompt(topic) and not answered(topic)
				and not (done and done.print == topic.print) then
				pick_option(t, topic, n, option.label, option.send)
			end
		end
		return true
	end
	local owner, index = string.match(id, "^" .. OPTION_ACTION .. "%.(.+)#(%d+)$")
	if owner then
		if type(t) == "table" and t.selected and t.selected.id == owner and not answering(owner) then
			local n = tonumber(index) :: number
			local option = t.selected.options and t.selected.options[n]
			local done = t.chosen[owner]
			-- Only the words that were on the button when it was drawn, for a
			-- topic still open and not already answered.
			if option and t.bound and t.bound[id] == option.send and not (done and done.print == t.selected.print) then
				if option.confirm then
					t.confirm = { topic = owner, index = n, label = option.label, send = option.send, print = t.selected.print }
				else
					pick_option(t, t.selected, n, option.label, option.send)
				end
			end
		end
		return true
	end
	if string.sub(id, 1, #PICK_ACTION + 1) ~= PICK_ACTION .. "." then
		return false
	end
	if type(t) == "table" then
		local picked = string.sub(id, #PICK_ACTION + 2)
		t.confirm = nil
		if t.selected and t.selected.id == picked then
			if t.card == false or t.expanded or t.snoozed_open then
				-- The card was put away, or the open list covers it. The chip
				-- brings it back; the choice stands.
				show_card(t)
				fold_list(t)
			else
				-- A second tap puts it away, where it stands.
				t.closed[picked] = note_of(t.selected.ask_key, CLOSE_QUIET)
				dismiss(t)
			end
		else
			for _, topic in t.list do
				if topic.id == picked then
					if not pick(t, picked, "tap") then break end
					t.selected, t.subject, t.owned, t.auto = topic, true, true, false
					show_card(t)
					openlink.on_topic_pick(topic)
					t.hold = nil
					fold_list(t)
					if SELECTED_FIRST then
						touch(picked)
					end
					break
				end
			end
		end
	end
	return true
end

-- MARK: Links to a topic (deeplink.luau, targets.luau)

-- A name as it is compared: case and spacing aside.
local function folded(s: any): string
	if type(s) ~= "string" then
		return ""
	end
	return string.lower((string.gsub(string.gsub(string.gsub(s, "%s+", " "), "^ ", ""), " $", "")))
end

-- The topic a link names: by its id, else by what its chip says (its badge,
-- else its title), case and spacing aside. {id, text, expert, put_away}:
-- text is the chip's words exactly; put_away, that it is among the snoozed.
-- nil when no topic here is called that.
function M.named(ref: string): any?
	local c = S.chat
	local t = c and c.topics
	if type(t) ~= "table" then
		return nil
	end
	local function live(topic: any): any
		return { id = topic.id, text = chip_text(topic), expert = topic.specialist ~= nil, put_away = false }
	end
	local function asleep(item: any): any
		local words = if type(item.badge) == "string" and string.match(item.badge, "%S") then item.badge else item.title
		return { id = item.id, text = words, expert = item.expert == true, put_away = true }
	end
	for _, topic in t.list or {} do
		if topic.id == ref then return live(topic) end
	end
	for _, item in t.snoozed or {} do
		if item.id == ref then return asleep(item) end
	end
	local want = folded(ref)
	if want == "" then
		return nil
	end
	for _, topic in t.list or {} do
		if folded(chip_text(topic)) == want or folded(topic.badge) == want or folded(topic.title) == want then return live(topic) end
	end
	for _, item in t.snoozed or {} do
		if folded(item.badge) == want or folded(item.title) == want then return asleep(item) end
	end
	return nil
end

-- Opens a topic's card as a tap on its chip would, whatever is open: true,
-- and words when the topic is put away (its place in the snoozed list is
-- shown instead, where Wake is). False when it is not here.
function M.open_card(id: string): (boolean, string?)
	local c = S.chat
	local t = c and c.topics
	if type(t) ~= "table" then
		return false, nil
	end
	if find_topic(t, id) then
		if t.selected and t.selected.id == id then
			show_card(t)
			fold_list(t)
		else
			M.action(PICK_ACTION .. "." .. id, nil)
		end
		return t.selected ~= nil and t.selected.id == id, nil
	end
	for _, item in t.snoozed or {} do
		if item.id == id then
			t.snoozed_open, t.wake_fault = true, nil
			-- Its own row, marked for a moment: the list may be longer than the screen.
			reveal_in_strip(t, SNOOZED_ROW .. id)
			highlight.show(STRIP_LIST, SNOOZED_ROW .. id)
			return true, "“" .. tostring(item.badge or item.title) .. "” is put away. Wake it from this list."
		end
	end
	return false, nil
end

-- Opens the list of topics, or the snoozed ones under it. False when there
-- is nothing to list.
function M.show_list(snoozed: boolean): boolean
	local c = S.chat
	local t = c and c.topics
	if type(t) ~= "table" then
		return false
	end
	if snoozed then
		if #(t.snoozed or {}) == 0 then
			return false
		end
		t.snoozed_open, t.wake_fault = true, nil
		reveal_in_strip(t, SNOOZED_ACTION)
		highlight.show(STRIP_LIST, SNOOZED_ACTION)
		return true
	end
	if #(t.list or {}) == 0 then
		return false
	end
	t.expanded = true
	reveal_in_strip(t, LIST_TOP)
	return true
end

-- How many topics are listed, and how many are put away.
function M.counts(): (number, number)
	local c = S.chat
	local t = c and c.topics
	if type(t) ~= "table" then
		return 0, 0
	end
	return #(t.list or {}), #(t.snoozed or {})
end

-- What back closes in the strip (overlay.luau), the most nested last
-- registered: the strip unfolded, the open topic's panel, a level of its
-- question's tree (back goes up one), and an answer waiting to be
-- confirmed.
local function topics_state(): any?
	local c = S.chat
	local t = c and c.topics
	return if type(t) == "table" then t else nil
end

-- The replica can arrive while Android is declaring its local tables. Its
-- selection is provisional until the local pick has been read and applied.
function M.view_ready(t: any): boolean
	return type(t) == "table" and (t.version ~= nil or t.listed == true) and not t.awaiting_pick and not t.pick_unread
end
local function tree_level(t: any): (any?, any?, { string })
	local topic = if t.selected then find_topic(t, t.selected.id) else nil
	if not topic or type(topic.asks) ~= "table" or #topic.asks == 0 then
		return nil, nil, {}
	end
	local ask = current_ask(t, topic)
	return topic, ask, path_of(t, topic, ask)
end
overlay.layer({
	id = "topics.strip",
	surface = "chat",
	rank = overlay.MODAL,
	open = function(): boolean
		local t = topics_state()
		return t ~= nil and (t.expanded == true or t.snoozed_open == true)
	end,
	close = function()
		local t = topics_state()
		if t then fold_list(t) end
	end,
})
overlay.layer({
	id = "topics.panel",
	surface = "chat",
	rank = overlay.MODAL,
	open = function(): boolean
		-- (The open list lies over the card: back closes that first.)
		local t = topics_state()
		return M.card_open() and not (t and (t.expanded or t.snoozed_open))
	end,
	close = function()
		-- Back closes the picker before putting the topic card away.
		local t = topics_state()
		if t and t.voice_menu and t.selected and t.selected.specialist and t.selected.specialist.binding == t.voice_menu then
			t.voice_menu = nil
		else
			M.hide_card()
		end
	end,
})
overlay.layer({
	id = "topics.tree",
	surface = "chat",
	deep = true,
	open = function(): boolean
		local t = topics_state()
		if not t then
			return false
		end
		local _, _, labels = tree_level(t)
		return #labels > 0
	end,
	close = function()
		local t = topics_state()
		if not t then
			return
		end
		local topic, ask, labels = tree_level(t)
		if topic and ask and #labels > 0 then
			t.confirm, t.auto = nil, false
			table.remove(labels)
			set_path(t, topic, ask, labels)
		end
	end,
})
overlay.layer({
	id = "topics.confirm",
	surface = "chat",
	open = function(): boolean
		local t = topics_state()
		return t ~= nil and t.confirm ~= nil
	end,
	close = function()
		local t = topics_state()
		if t then
			t.confirm = nil
		end
	end,
})

-- The question page and a path through it belong to a specific question
-- revision. Store the choices, and use the current card to rebuild the
-- words. An open confirmation is a question the owner still has to answer.
do
	local last_topic, last_ask, last_path, last_confirm, encoded
	viewstate.fact("topic_question", function(): string?
		local t = topics_state()
		if not M.view_ready(t) then return nil end
		local topic = t.selected
		-- A plain answer that wants a confirmation first (a card's button, or
		-- one pressed on a notification) has no page or path: the question
		-- is the option itself, of the topic as it was printed then.
		local plain = t.confirm
		if topic and plain and not plain.ask and plain.topic == topic.id then
			if last_confirm ~= plain then
				last_topic, last_ask, last_path, last_confirm = topic.id, nil, nil, plain
				encoded = encode({ topic = topic.id, option = plain.index, label = plain.label, print = plain.print })
			end
			return encoded
		end
		local f = topic and t.flow and t.flow[topic.id]
		if not f or not f.cursor or type(topic.asks) ~= "table" then return "" end
		local ask = current_ask(t, topic)
		if not ask or ask.id ~= f.cursor then return "" end
		local saved_path = f.paths[ask.id]
		local confirm = t.confirm
		local pending = if confirm and confirm.topic == topic.id and confirm.ask == ask.id and confirm.hash == ask.ask_hash then confirm.labels else nil
		if last_topic ~= topic.id or last_ask ~= ask or last_path ~= saved_path or last_confirm ~= pending then
			last_topic, last_ask, last_path, last_confirm = topic.id, ask, saved_path, pending
			encoded = encode({ topic = topic.id, ask = ask.id, revision = ask.ask_hash,
				path = path_of(t, topic, ask), pending = pending })
		end
		return encoded
	end, function(value: string): boolean
		local t = topics_state()
		if not M.view_ready(t) then return false end
		local saved = json.decode(value)
		local topic = t.selected
		if type(saved) ~= "table" or not topic or topic.id ~= saved.topic then return true end
		if saved.option ~= nil then
			-- Only for the topic as it was when the answer was tapped, still
			-- asked and not answered: the same test a tap on the button makes.
			local n = tonumber(saved.option)
			local option = if n and type(topic.options) == "table" then topic.options[n] else nil
			local done = t.chosen and t.chosen[topic.id]
			if option and option.confirm and option.label == saved.label and topic.print == saved.print
				and not answering(topic.id) and not answered(topic) and not (done and done.print == topic.print) then
				t.confirm = { topic = topic.id, index = n, label = option.label, send = option.send, print = topic.print }
			end
			return true
		end
		if type(saved.path) ~= "table" then return true end
		for _, ask in topic.asks or {} do
			if ask.id ~= saved.ask or ask.ask_hash ~= saved.revision then continue end
			local question, good = walk(ask, saved.path)
			if not question or good ~= #saved.path then break end
			flow_of(t, topic).cursor = ask.id
			set_path(t, topic, ask, saved.path)
			if ask.answer or answering(topic.id) or type(saved.pending) ~= "table" or #saved.pending ~= good + 1 then break end
			for i = 1, good do
				if saved.pending[i] ~= saved.path[i] then return true end
			end
			local next_question, accepted = walk(ask, saved.pending)
			if not next_question and accepted == #saved.pending then
				for _, option in question.options do
					if option.confirm and option.label == saved.pending[accepted] then
						t.confirm = { topic = topic.id, ask = ask.id, hash = ask.ask_hash, labels = saved.pending,
							send = answer_words(ask, saved.pending), print = topic.print }
						break
					end
				end
			end
			break
		end
		return true
	end)
end

-- What a glance needs (nowplaying.luau): the topic the conversation is on
-- (the one the owner opened, else the one the agent marked), and how many
-- wait on the owner. nil topic when there is none.
function M.glance(c: any): any
	local t = if c then c.topics else nil
	if type(t) ~= "table" or type(t.list) ~= "table" then
		return { waiting = 0 }
	end
	local waiting = 0
	for _, topic in t.list do
		if waits(topic) then
			waiting += 1
		end
	end
	local on = (t.selected and find_topic(t, t.selected.id)) or (t.focus and find_topic(t, t.focus)) or nil
	return { topic = on, waiting = waiting }
end

return M
