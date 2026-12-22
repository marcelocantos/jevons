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
local links = require("links")
local json = require("json")
local system = require("system")
local chrome = require("theme")
local overlay = require("overlay")
local decide = require("decide")
local picture = require("picture")
local facts = require("facts")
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
local CARD_DISMISS = "topics.card.dismiss"
local OPTION_ACTION = "topics.option"
local CONFIRM_YES = "topics.confirm.yes"
local CONFIRM_NO = "topics.confirm.no"
-- What this bundle can act on in a topic, told to the daemon with every
-- read of the topics (GET /v1/topics?can=…). A topic that needs something
-- not named here is served in words that say where to answer it instead
-- (notify.ForPad), so a pad is never shown a topic it cannot act on. Name a
-- capability here in the same commit as the module that renders it.
local PAD_CAPABILITIES = "secret_card"
-- A private request that ended unanswered (internal/service/secretcards.go).
local ENDED = "context:private/ended/"
-- A topic's own questions (its asks): an answer's button, the pager's back
-- (up one level of a tree, or the question before) and next, and the More
-- of a question's detail.
local ASK_OPTION = "topics.ask"
local ASK_BACK = "topics.ask.back"
local ASK_NEXT = "topics.ask.next"
-- Offers a decided question's answers again, to change the decision.
local ASK_CHANGE = "topics.ask.change"
local ASK_DETAIL_MORE = "topics.askdetail.more"
local ASK_DETAIL_PREFIX = "topics.askdetail"
-- The service reads the three limits below from this embedded module
-- when validating a feed. The pad also caps older, unchecked feeds.
local MAX_ASK_OPTIONS = 6
local PATH_SEP = " › "
-- Touch targets: no control smaller than this, in points, and this far
-- from its neighbour.
local TOUCH_MIN = 48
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
-- The list is asked for on every TOPICS_EVERY-th read of the thread (the
-- chat reads about once a second), and only every QUIET_EVERY-th when
-- the daemon has no topics to give: it may be given some later.
local TOPICS_EVERY = 2
local QUIET_EVERY = 30
-- With the chat replica (🎯T179) the strip renders from synced rows, and
-- /v1/topics is read only every REPLICA_EVERY-th read: a fallback, the way
-- this pad learns its own id, and the daemon's word that the chat is in
-- front (the pusher's window is longer than this). A change of front reads
-- at once.
local REPLICA_EVERY = 30


-- After this many failed reads in a row the strip shows its chips faded:
-- what it shows may be out of date.
local STALE_AFTER = 3
local STALE_OPACITY = 0.55
-- The daemon's answer when it has no topics route (an older daemon).
local STATUS_NO_ROUTE = 404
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
local PANEL_ACTION = "topics.panel"
local CHEVRON_ACTION = "topics.chevron"
local SNOOZE_PREFIX = "topics.snooze" -- .<topic id>: the menu; its value is the choice
local SNOOZED_ACTION = "topics.snoozed" -- the "N snoozed" button: lists them
local WAKE_PREFIX = "topics.wake" -- .<topic id>: ends a snooze early
local SNOOZED_WIDTH_CHROME = 36
-- The strip is one row of chips, as many as fit the width, with a chevron at
-- its right end when more topics exist than fit; the chevron unfolds it into
-- wrapped rows. When there is more, the next row peeks into view. Chips are at least TOUCH_MIN tall. A chip's width is estimated
-- (measured when the host can) to decide how many fit.
local STRIP_PADDING = 12
local CHIP_GAP = 6
local WHOLE_ROWS, NEXT_ROW_SHARE = 2, 0.6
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
local DETAIL_MORE = "topics.detail.more"
local DETAIL_PREFIX = "topics.detail"
-- A detail this short is shown in place; a longer one is folded behind
-- More. One longer than DETAIL_SCROLL_CHARS scrolls inside the panel, in a
-- window DETAIL_HEIGHT points tall, so the answers below stay reachable.
local DETAIL_SHORT_LINES = 4
local DETAIL_SHORT_CHARS = 400
local DETAIL_SCROLL_CHARS = 700
local DETAIL_HEIGHT = 300
local DETAIL_TEXT_SIZE = 16

-- What outlives the sheet, and a hot swap: the order topics were last
-- tapped in (ids, front first), what was answered ({key, at}: which
-- question, kept while that question is the one asked), the order topics
-- asked for attention in, and the topics' own questions this pad answered
-- ({[topic id] = {[ask id] = {key, at, path}}}: which question, when, and
-- with what, until the daemon says so for every pad).
local memory: any = { mru = {}, answered = {}, attn = {}, asked = {} }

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

function M.attach(send: (ans: any) -> boolean, busy: () -> boolean, held: ((topic_id: string) -> any?)?, ...: any)
	send_answer = send
	is_busy = busy
	if held then outstanding = held end
end

function M.shared(c: any): boolean
	return c ~= nil and type(c.topics) == "table" and c.topics.shared == true
end

-- The newest tap on this question and what the service made of it. Both
-- are replica facts, so even a refusal during a restart stays on the card.
local function read_answer_status(id: string, hash: string): any?
	local taps = facts.query("SELECT id FROM owner_message WHERE topic_id=? AND ask_hash=? ORDER BY pk DESC LIMIT 1", { id, hash })
	if not taps or not taps[1] then return nil end
	local ok, rows = pcall(host.chat_query, "SELECT refused, t3_message_id FROM landing WHERE owner_message=?", { taps[1].id })
	if not ok or not rows or not rows[1] then return { waiting = true } end
	if rows[1].refused ~= "" then return { failed = true, reason = rows[1].refused } end
	if rows[1].t3_message_id == "" then return { waiting = true } end
	return nil
end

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

-- Only an explicit action writes this row. The previous service cannot
-- project it yet, but the same durable choice survives an upgrade.
local function pick(t: any, id: string, how: "tap" | "answer"): boolean
	if how ~= "tap" and not (how == "answer" and id == "") then return false end
	if not t.shared and not facts.ready() then return true end
	local at = math.max(clock.wall_ms(), (t.pick_at or 0) + 1)
	local ok, problem = facts.exec([[INSERT INTO topic_pick(pk, topic_id, at, how) VALUES(1, ?, ?, ?)
		ON CONFLICT(pk) DO UPDATE SET topic_id=excluded.topic_id, at=excluded.at, how=excluded.how]], { id, at, how })
	if not ok then
		t.fault = "Couldn’t save the topic choice. Try again."
		if host.event then host.event("client.error", tostring(problem), {}) end
		return false
	end
	t.pick_at, t.replica_key, t.fault = at, nil, nil
	-- The owner's choice is applied here and now; the shared row catches
	-- up when the service has taken it (see own_choice).
	t.mine, t.shared_at = { topic_id = id, at = at }, at
	if t.legacy then
		-- Only the previous service uses this per-device mirror. Restoring
		-- the row at startup never sends a second request.
		local path = if id == "" then "/v1/topics/deselect" else "/v1/topics/select"
		request("POST", path, { id = id, order = at }, function(saved)
			if not saved then
				t.fault = "Couldn’t update the previous service. Your choice is saved here."
				if host.invalidate then host.invalidate() end
			end
		end)
	end
	return true
end

local function last_pick(t: any): any
	local rows = facts.query("SELECT topic_id, at, how FROM topic_pick WHERE pk = 1 AND how IN ('tap','answer')", {})
	local row = rows and rows[1]
	if row then t.pick_at = math.max(t.pick_at or 0, row.at) end
	return row
end

-- The shared topic rows as the service's list: the unsnoozed topics, the
-- snoozed ones, the earliest wake and the latest snooze wish. A NULL column
-- is omitted by the host, and a nil compared with a number aborts the whole
-- read, so a question sitting in the replica never reaches the strip or the
-- shade; every number here is read as 0 when absent.
local function feed_rows(list: { any }, wall: number): ({ any }, { any }, number?, number)
	local topics, snoozed = {}, {}
	local wake_at: number?, wish_at = nil, 0
	for _, row in list do
		local snoozed_at = if type(row.snoozed_at) == "number" then row.snoozed_at else 0
		local snoozed_until = if type(row.snoozed_until) == "number" then row.snoozed_until else 0
		row.snoozed_until = snoozed_until
		wish_at = math.max(wish_at, snoozed_at)
		if snoozed_until > wall then
			wake_at = math.min(wake_at or snoozed_until, snoozed_until)
			table.insert(snoozed, { id = row.id, title = row.title, when = os.date("%a %H:%M", math.floor(snoozed_until / 1000)) })
		else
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
	return topics, snoozed, wake_at, wish_at
end

local function read_feed(c: any, t: any, front: boolean, source: any): boolean
	read_shared()
	local ok, rows = pcall(host.chat_query, "SELECT topic_id, at, how FROM topic_selected WHERE pk = 1", {})
	if not ok or type(rows) ~= "table" then return false end
	-- A rejected pick remains the last local action. It can advance the
	-- clock for a later tap, but never hide the service's actual choice.
	local selected = rows[1] or { topic_id = "", at = 0 }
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
	if not t.shared then last_pick(t) end
	local key = tostring(source.version) .. "|" .. tostring(selected.at) .. "|" .. selected.topic_id
	local wall = clock.wall_ms()
	if key == t.replica_key and (not t.wake_at or t.wake_at > wall) then
		-- Even an unchanged read repairs a missed alert cancellation.
		notice.sync(t.list or {}, false, front)
		return true
	end
	-- Read the row by name. Older replicas can lack optional metadata like kind.
	local got, list = pcall(host.chat_query, "SELECT * FROM topic ORDER BY ord", {})
	if not got or type(list) ~= "table" then return false end
	M.pad_cards = if list[1] then list[1].ephemeral ~= nil else pcall(host.chat_query, "SELECT ephemeral FROM topic LIMIT 0", {})
	local topics, snoozed, wake_at, wish_at = feed_rows(list, wall)
	t.wake_at = wake_at
	t.wish_at = math.max(t.wish_at or 0, wish_at)
	links.configure(json.decode(source.links))
	t.shared, t.replica_key, t.failures = true, key, if source.error ~= "" then STALE_AFTER else 0
	t.legacy = false
	apply(c, t, { topics = topics, version = source.version, focus = source.focus, selection = selected,
		snoozed = snoozed, snooze_options = json.decode(source.snooze_options), icons = json.decode(source.icons) }, front)
	return true
end

-- The topics from the chat replica (🎯T179): the daemon's chat-pipe tables,
-- synced to this pad. Applied when they differ from what was last applied;
-- true while the replica holds the topics, so /v1/topics need not be read.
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
		-- The query ran, so the table is there. An empty new replica must
		-- not resurrect a retained compatibility row. A missing table is an
		-- error from the query, and falls through to the legacy read.
		t.shared, t.legacy, t.replica_key = true, false, nil
		apply(c, t, { topics = {} }, front)
		return true
	end
	-- Read the previous bundle's tables for one upgrade cycle.
	local ok, rows = pcall(host.chat_query,
		"SELECT configured, version, error, snoozed_json, snooze_options_json, focus, icons_json FROM topic_list WHERE pk = 1", {})
	if not ok or type(rows) ~= "table" or rows[1] == nil then
		return false
	end
	t.legacy, t.shared = true, false
	-- (Another device's choice moves the order without a new list.)
	read_shared()
	local l = rows[1]
	-- Where a file path an agent names opens (links.luau). Asked apart,
	-- so a daemon from before the column still gives the topics.
	local okL, lrows = pcall(host.chat_query, "SELECT links_json FROM topic_list WHERE pk = 1", {})
	if okL and type(lrows) == "table" and lrows[1] and type(lrows[1].links_json) == "string" then
		links.configure(json.decode(lrows[1].links_json))
	else
		links.configure(nil)
	end
	local configured = l.configured == 1 or l.configured == true
	local key = tostring(l.version) .. "|" .. tostring(configured)
	-- A topic row can change while the version this pad stored does not.
	-- The shortcut would then keep a retired ask on screen.
	local okN, nrows = pcall(host.chat_query, "SELECT COUNT(*) AS c, COALESCE(SUM(LENGTH(topic_json)), 0) AS n FROM topics", {})
	if okN and type(nrows) == "table" and type(nrows[1]) == "table" then
		key ..= "|" .. tostring(nrows[1].c) .. ":" .. tostring(nrows[1].n)
	end
	if key == t.replica_key then
		notice.sync(t.list or {}, false, front)
		return true
	end
	t.failures = 0
	if not configured then
		t.replica_key = key
		t.list, t.version, t.snoozed, t.snooze_options, t.snoozed_open = {}, nil, {}, {}, false
		notice.sync(t.list, true, front)
		return true
	end
	-- The links column is newer than some services. A pad that cannot see
	-- it reads the same list from the topic's JSON, which every service
	-- still writes. Naming a missing column must not hide the topics.
	local okT, trows = pcall(host.chat_query, "SELECT topic_json, links FROM topics ORDER BY ord", {})
	if not okT or type(trows) ~= "table" then
		okT, trows = pcall(host.chat_query, "SELECT topic_json FROM topics ORDER BY ord", {})
	end
	if not okT or type(trows) ~= "table" then
		return false
	end
	local topics: { any } = {}
	for _, row in trows do
		local topic, err = json.decode(tostring(row.topic_json))
		if type(topic) == "table" then
			-- A non-empty column is the service's list. An empty one is the
			-- default on a row an older writer did not fill, so the JSON stands.
			if type(row.links) == "string" and row.links ~= "" and row.links ~= "[]" then
				local column = json.decode(row.links)
				if type(column) == "table" and column[1] ~= nil then
					topic.links = column
				end
			end
			-- What this bundle cannot act on is shown in the words the daemon
			-- gave for it, as /v1/topics?can= serves it (notify.ForPad).
			if type(topic.needs) == "string" and topic.needs ~= "" and not can_act(topic.needs) then
				local fb = if type(topic.fallback) == "table" then topic.fallback else {}
				if type(fb.title) == "string" and fb.title ~= "" then
					topic.title = fb.title
				end
				topic.summary, topic.ask, topic.detail = fb.summary, fb.ask, fb.detail
				topic.options, topic.asks, topic.secret, topic.reserved = nil, nil, nil, nil
			end
			topic.needs, topic.fallback = nil, nil
			table.insert(topics, topic)
		elseif host.event then
			host.event("topics.replica_row", "a topic row in the chat replica is not JSON: " .. tostring(err), {})
		end
	end
	local function decoded(text: any, default: any): any
		local v = if type(text) == "string" then json.decode(text) else nil
		return if v ~= nil then v else default
	end
	local res: any = {
		configured = true,
		version = l.version,
		selection = last_pick(t),
		error = if type(l.error) == "string" and l.error ~= "" then l.error else nil,
		topics = topics,
		snoozed = decoded(l.snoozed_json, {}),
		snooze_options = decoded(l.snooze_options_json, {}),
		focus = l.focus,
		icons = decoded(l.icons_json, {}),
	}
	t.replica_key = key
	apply(c, t, res, front)
	return true
end

-- Takes what the daemon says the topics are, from /v1/topics or from the
-- chat replica (🎯T179), into the strip: one way in, whichever way it came.

-- Links a pad may show: an object with a label and an http(s) URL. The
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
			and type(item.url) == "string" and links.allowed(item.url) then
			table.insert(out, { label = item.label, url = item.url })
		end
	end
	return if #out > 0 then out else nil
end

-- The popup is local memory. Nil means it follows the selection (the card
-- is up). False means the owner put the card away; the shared choice stays.
local function show_card(t: any)
	t.card, t.snooze_menu = nil, nil
end

-- Opening a topic by hand folds an unfolded bar back to one row, but not in
-- the render that opens the card. The card arrives in the slot under the
-- bar while the bar's height is still changing, and the two layout changes
-- in one frame (the bar shrinking, the card arriving in the space it gives
-- up) sometimes left the card unshown (owner, 2026-12-22: "selecting a
-- topic expecting the card to pop down doesn't always work ... I think the
-- collapse of the topic bar interferes with the card expanding"). The card
-- comes up first, in the bar's own frame; the bar folds a beat later, once
-- the card has had its frame, and only if that topic is still the open one.
local BAR_FOLD_DELAY = 0.4
local function fold_bar_after_card(t: any, opened: string)
	if not (t.expanded or t.snoozed_open) then
		return
	end
	if not host.after then
		t.expanded, t.snoozed_open = false, false
		return
	end
	host.after(BAR_FOLD_DELAY, function()
		if S.chat == nil or S.chat.topics ~= t or t.selected == nil or t.selected.id ~= opened then
			return
		end
		if t.expanded or t.snoozed_open then
			t.expanded, t.snoozed_open = false, false
			if host.invalidate then host.invalidate() end
		end
	end)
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
		local r = rows and rows[1]
		if r and type(r.at) == "number" and r.at > 0 then t.mine = { topic_id = r.topic_id or "", at = r.at } end
	end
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
		state = if STATE_LABEL[raw.state] then raw.state else IN_PROGRESS,
		summary = if type(raw.summary) == "string" and raw.summary ~= "" then raw.summary else nil,
		ask = if type(raw.ask) == "string" and raw.ask ~= "" then raw.ask else nil,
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
	topic.print = table.concat({ topic.state, tostring(raw.updated), tostring(topic.summary), tostring(topic.ask), table.concat(labels, ";"),
		table.concat(questions, ";"), table.concat(decided, ";") }, "|")
	-- What the owner was asked, and what they could answer: the
	-- content that decides whether an answer, a "Not now" or a
	-- close still stands. Not the timestamp, not the summary.
	topic.ask_key = tostring(topic.ask) .. "|" .. table.concat(labels, ";") .. (if #questions > 0 then "|" .. table.concat(questions, ";") else "")
	-- The question an answer was given to. The timestamp is not part
	-- of it: a later one is the same question.
	topic.answer_key = if shared then topic.ask_hash else topic.ask_key
	if type(raw.repo_icon) == "string" and type(icons) == "table" then
		local icon = icons[raw.repo_icon]
		local ops = repo_drawing(raw.repo_icon, icon)
		if ops then
			topic.repo_icon = { key = raw.repo_icon, size = icon.size, ops = ops,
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
				table.insert(list, make_topic(raw, t.shared == true, res.selection, res.icons))
			end
		end
	end
	local previous = t.list
	local was_prompt = false
	if t.selected and type(previous) == "table" then
		for _, topic in previous do
			if type(topic) == "table" and topic.id == t.selected.id and topic.state == WAITING then
				was_prompt = true
				break
			end
		end
	end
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
				table.insert(snoozed, { id = raw.id, title = raw.title, when = if type(raw.when) == "string" then raw.when else "" })
			end
		end
	end
	t.snoozed = snoozed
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
			-- The work finished while the card was up. It closes whether
			-- or not Done was pressed, and whether the owner had opened it.
			if not t.shared and was_prompt and not show_prompt(still) then
				fold(t)
			end
		else
			fold(t)
			t.pending = nil
		end
	end
	-- Applying a remote pick never writes another pick. A clear also
	-- suppresses automatic reopening of the same waiting question.
	local row = own_choice(t, list, res.selection)
	if type(row) == "table" then
		local changed = t.shared_at ~= row.at or (not t.auto and (t.selected and t.selected.id or "") ~= row.topic_id)
		t.shared_at, t.pick_at = row.at, math.max(t.pick_at or 0, row.at)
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
						show_card(t)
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

function M.refresh(c: any)
	if not c or not c.mirror then
		return
	end
	local t = topics_of(c)
	-- front=1: the chat is open and the app in front, so this pad is
	-- showing the topics and the daemon need not push them to it (🎯T171).
	local front = S.lifecycle == nil or S.lifecycle == "active"
	observe_view(c, front)
	visibility(front, true)
	if host.pad_state and S.can("chat_replica") and host.chat_query then
		read_replica(c, t, front)
		return
	end
	-- Compatibility with hosts installed before the device pipe.
	if read_replica(c, t, front) and (t.shared or (t.device ~= nil and front == t.front_told)) then
		if t.shared then return end
		-- The replica holds them: /v1/topics only now and then.
		if (t.replica_wait or 0) > 0 then
			t.replica_wait -= 1
			return
		end
		t.replica_wait = REPLICA_EVERY - 1
		t.wait = 0
	end
	if t.fetching then
		return
	end
	if (t.wait or 0) > 0 and front == t.front_told then
		t.wait -= 1
		return
	end
	t.fetching = true
	t.front_told = front
	local path = "/v1/topics?front=" .. (if front then "1" else "0") .. "&can=" .. PAD_CAPABILITIES
	if t.version then
		path ..= "&have=" .. tostring(t.version)
	end
	request("GET", path, nil, function(ok, res, status)
		if S.chat ~= c then
			return
		end
		t.fetching = false
		if (ok and type(res) == "table" and res.configured == false) or (not ok and status == STATUS_NO_ROUTE) then
			-- The daemon says there are no topics here (no topics file, or
			-- no route on an older daemon): no strip, and ask again much
			-- later.
			t.list, t.version, t.snoozed, t.snooze_options, t.snoozed_open = {}, nil, {}, {}, false
			t.failures = 0
			t.wait = QUIET_EVERY - 1
			return
		end
		if not ok or type(res) ~= "table" or res.configured ~= true then
			-- The read failed: the daemon restarting or out of reach, a
			-- refusal, an answer that makes no sense. That is not "no
			-- topics": the strip keeps what it last had (it went blank
			-- after a daemon restart until the owner next sent something),
			-- asks again at the next read, and fades its chips once the
			-- failures run on, so an old list does not pass for a current
			-- one. The version is forgotten, so the next answer is whole.
			t.failures = (t.failures or 0) + 1
			t.version = nil
			t.wait = 0
			if t.failures == STALE_AFTER and host.event then
				host.event("topics.unreachable", "the topics have not been read " .. tostring(t.failures) .. " times running (status " .. tostring(status) .. ")", { status = status })
			end
			return
		end
		t.failures = 0
		t.wait = TOPICS_EVERY - 1
		-- The older daemon returns this pad's id.
		if type(res.device) == "string" and res.device ~= "" then
			t.device = res.device
		end
		if not t.shared then apply(c, t, res, front) end
	end)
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
	if topic.ephemeral then return nil end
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
-- The latest time written or seen: each choice here is later than every
-- choice before it on any device, even two in one millisecond or after a
-- clock stepped back.
local last_selected = 0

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
	for id in at do
		table.insert(ids, id)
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
		if type(row.topic_id) == "string" then
			own[row.topic_id] = when
		end
		last_selected = math.max(last_selected, when)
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
	for _, row in rows do
		local when = tonumber(row.selected_at) or 0
		if type(row.topic_id) == "string" then
			next_shared[row.topic_id] = when
		end
		last_selected = math.max(last_selected, when)
	end
	shared = next_shared
	read_own()
	rebuild_mru()
end

-- Moves a topic to the front: the owner chose it, here, now.
local function touch(id: string)
	read_own()
	last_selected = math.max(facts.now_ms(), last_selected + 1)
	own[id] = last_selected
	rebuild_mru()
	facts.exec("INSERT INTO topic_selection (topic_id, selected_at) VALUES (?, ?) ON CONFLICT(topic_id) DO UPDATE SET selected_at = excluded.selected_at",
		{ id, last_selected })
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
		return note.path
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

-- The owner answered a topic: this pad notes it at once, and tells the
-- daemon, which tells every pad and remembers across a restart. A daemon
-- that does not take it (an older one) leaves this pad's own note, which
-- lasts as long but not across a restart; that is logged, not shown.
local function answer(topic: any)
	-- (topic: a topic of the list, or a send's snapshot of one.)
	if topic.state ~= WAITING and topic.waiting ~= true then
		return -- nothing was asked: words under it are not an answer
	end
	memory.answered[topic.id] = note_of(topic.answer_key)
	if M.shared(S.chat) then return end
	request("POST", "/v1/topics/answer", { id = topic.id, ask_hash = topic.ask_hash }, function(ok, _res, status)
		if not ok and status == 409 then
			-- The agent asked something else before the answer was noted: it
			-- answers the earlier question, so this topic is not quiet. The
			-- list is read afresh and the new question asks.
			memory.answered[topic.id] = nil
			local t = S.chat and S.chat.topics
			if type(t) == "table" then
				t.version, t.wait = nil, 0
			end
		end
		if not ok and host.event then
			host.event("topics.answer_unsaved", "the daemon did not keep the answer to " .. topic.id, { topic = topic.id, status = status })
		end
	end)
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
	t.card = nil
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
	t.confirm, t.snooze_menu = nil, nil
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
	-- Words sent while a topic the owner chose is open answer it, for now
	-- (the agent's next version of the topic decides). It stays open and
	-- chosen: the conversation may go on about it (🎯T156).
	if have and not t.shared then
		answer(topic)
	end
end

-- The chips in the order they are shown: the open topic, the one the
-- agent marked as under discussion, then the topics that need the owner,
-- in the order they asked, then most recently chosen, then the agent's
-- order. A topic that starts waiting therefore moves ahead of topics that
-- do not need the owner. An answer does not move a chip (owner session,
-- 2026-12-14: the answered chip went to the back and returned).
local function ranked(t: any): { any }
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
	if t.focus then
		put(find_topic(t, t.focus))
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
local function display_order(t: any): { any }
	local out, regular, other = {}, {}, {}
	for _, topic in ranked(t) do
		if (SELECTED_FIRST and t.selected and topic.id == t.selected.id) or topic.id == t.focus then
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
	-- The band of topics asking for attention: those still asking keep their
	-- places, those that have stopped drop out, and a topic that has newly
	-- asked (entered waiting, or its answer was given and its ask changed)
	-- joins the back, in the agent's order if several do at once.
	local asking: { string } = {}
	local present: { [string]: boolean } = {}
	for _, id in memory.attn do
		local topic = find_topic(t, id)
		if topic and needs(topic) and not present[id] then
			present[id] = true
			table.insert(asking, id)
		end
	end
	for _, topic in t.list do
		if needs(topic) and not present[topic.id] then
			present[topic.id] = true
			table.insert(asking, topic.id)
		end
	end
	memory.attn = asking
	-- An answer tapped and sent (pick_option) that did not get through: the
	-- note goes, and the card opens again on its topic with the failure.
	if type(t.answering) == "table" then
		for id, a in t.answering do
			local o = outstanding(id)
			if o == nil then
				if t.shared then
					if a.ask then
						if memory.asked[id] then memory.asked[id][a.ask] = nil end
					else
						memory.answered[id] = nil
					end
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
				if o.reason and (not again or again.answered or (t.selected and t.selected.id ~= id)
					or (not a.ask and again.ask_hash ~= a.hash)) then
					S.show_toast(o.reason)
				elseif again then
					if not t.selected or t.selected.id == id then
						t.selected, t.subject, t.owned, t.auto = again, true, false, false
						show_card(t)
					end
					t.fault = if t.shared then nil else "Your answer didn't go. Try again."
				end
			end
		end
	end
	-- One that opened itself folds when it no longer needs attention. A
	-- finished question folds even if the owner had it open: a missed Done
	-- does not keep it, and a replay of that question does not either.
	if t.selected then
		local topic = find_topic(t, t.selected.id)
		if not t.shared and topic and finished_prompt(topic) then
			fold(t)
		elseif t.auto and (not topic or not needs(topic)) then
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

-- A state's icon, drawn on a 24-point square like icons.luau's. Each state's
-- glyph is in one ring whose outer edge is the square's edge (radius plus
-- half the stroke is 12), so a disc behind it of the same size shows no
-- second circle.
local RING = 10.9
local function state_icon(state: string, size: number, pale_face: boolean?): any
	local dark = if pale_face == nil then S.appearance == "dark" else not pale_face
	local color = if dark then "#DFE9F6" else "#344B66"
	if state == "warning" then color = if dark then "#FFBF88" else "#A2370B" end
	local ops: { any }
	if state == "warning" then
		ops = {
			stroke({ op = "path", d = { "M", 12, 2, "L", 23, 21, "L", 1, 21, "L", 12, 2 } }, color),
			stroke({ op = "path", d = { "M", 12, 9, "L", 12, 14 } }, color),
			{ op = "circle", x = 12, y = 17.5, r = 1.3, fill = color },
		}
	elseif state == "try" then
		ops = { { op = "path", d = { "M", 5, 2, "L", 22, 12, "L", 5, 22, "L", 5, 2 }, fill = color } }
	elseif state == "entry" then
		ops = { stroke({ op = "path", d = { "M", 3, 21, "L", 4, 15, "L", 17, 2, "L", 22, 7, "L", 9, 20, "L", 3, 21, "M", 14, 5, "L", 19, 10 } }, color) }
	elseif state == "theme" then
		ops = { stroke({ op = "path", d = { "M", 12, 1, "L", 15, 9, "L", 23, 12, "L", 15, 15, "L", 12, 23, "L", 9, 15, "L", 1, 12, "L", 9, 9, "L", 12, 1 } }, color) }
	elseif state == "answer" or state == WAITING then
		ops = {
			stroke({ op = "circle", x = 12, y = 12, r = RING }, color),
			stroke({ op = "path", d = { "M", 8.8, 9.4, "Q", 8.8, 6, 12, 6, "Q", 15.4, 6, 15.4, 9, "Q", 15.4, 11.2, 12, 12.6, "L", 12, 14.2 } }, color),
			{ op = "circle", x = 12, y = 17.6, r = 1.3, fill = color },
		}
	elseif state == READY or state == "result" then
		ops = {
			stroke({ op = "circle", x = 12, y = 12, r = RING }, color),
			stroke({ op = "path", d = { "M", 7, 12.4, "L", 10.6, 16, "L", 17, 8.6 } }, color),
		}
	else
		-- In its ring, like the other states, so it reads as one mark when small.
		ops = {
			stroke({ op = "circle", x = 12, y = 12, r = RING }, color),
			{ op = "circle", x = 7.5, y = 12, r = 1.8, fill = color },
			{ op = "circle", x = 12, y = 12, r = 1.8, fill = color },
			{ op = "circle", x = 16.5, y = 12, r = 1.8, fill = color },
		}
	end
	return {
		type = "drawing",
		width = size,
		height = size,
		label = purpose_words[state] or STATE_LABEL[state] or STATE_LABEL[IN_PROGRESS],
		ops = { { op = "group", scale = size / 24, ops = ops } },
	}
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
	return {
		type = "drawing",
		width = MARK_SIZE,
		height = MARK_SIZE,
		label = "Under discussion",
		frame_align = "topTrailing",
		passthrough = true,
		ops = { { op = "group", scale = MARK_SIZE / 24, ops = {
			-- The glass, then the neck and the cap under it.
			{ op = "circle", x = 12, y = 9.5, r = 7, fill = bulb, stroke = base, width = 1.4 },
			{ op = "path", d = { "M", 9, 15.5, "L", 9.6, 18.4, "L", 14.4, 18.4, "L", 15, 15.5 }, fill = bulb, stroke = base, width = 1.4, join = "round" },
			stroke({ op = "path", d = { "M", 9.8, 21.4, "L", 14.2, 21.4 } }, base),
		} } },
	}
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
	if topic.live_icon then
		return { type = "text", text = topic.live_icon, label = topic.title, width = size, height = size, font = { size = size - 2 } }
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
		table.insert(layers, {
			type = "zstack",
			width = REPO_MARK,
			height = REPO_MARK,
			corner = REPO_MARK / 2,
			-- A ring of the chip's own colour parts it from the chip's border.
			background = background,
			frame_align = "bottomLeading",
			offset = if left > REPO_OVERHANG then { x = left - REPO_OVERHANG, y = 0 } else nil,
			passthrough = true,
			children = { { type = "drawing", width = REPO_MARK - 2, height = REPO_MARK - 2, passthrough = true,
				ops = { { op = "group", scale = (REPO_MARK - 2) / repo.size, ops = repo.ops } } } },
		})
	end
	table.insert(layers, dot)
	if marked then
		table.insert(layers, mark_icon(look))
	end
	return {
		type = "zstack",
		id = PICK_ACTION .. "." .. topic.id,
		-- The packer and each host use the identical measured hit rectangle.
		width = chip_width(topic, open),
		on_tap = true,
		align = "topLeading",
		-- The whole of it is the touch target: the face and the room above it.
		min_height = chip_full_height(topic, true, marked == true),
		-- The face, with room for the corner marks to stick out past it, the
		-- state's circle (not for a chip in progress) and the agent's bulb.
		children = layers,
		-- Answered and waiting for the agent: greyed, unless it is open.
		opacity = if shown ~= topic.state and not open then ANSWERED_OPACITY else nil,
		label = topic.title .. (if topic.live_label then ", " .. topic.live_label else "") .. ": " .. state_words(topic) .. (if theme then ", theme" else "")
			.. (if marked then ", under discussion" else "")
			.. (if repo and repo.name then ", " .. repo.name else ""),
	}
end

local function panel_text(text: string): any
	return { type = "text", text = links.linkify(text), markdown = true, selectable = true, color = "primary", font = { size = 16 } }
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

-- The panel's width inside its padding, while a strip and its panel are
-- laid out (M.strip sets it).
local panel_room = DEFAULT_STRIP_WIDTH - 22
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
local function answer_button(id: string, label: string, send: string, picked: boolean, disabled: boolean): any
	local words = (if picked then "✓ " else "") .. label
	return {
		type = "button",
		id = id,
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
		table.insert(buttons, answer_button(id, o.label, o.send, picked, answering(topic.id) or settled))
	end
	table.insert(rows, button_rows(buttons))
	local pending = t.confirm
	if pending and pending.topic == topic.id and pending.ask == nil and unchanged(t, pending.topic, pending.print) then
		table.insert(rows, literal_text("Send: " .. pending.send .. "?"))
		table.insert(rows, decide.row({
			{ type = "button", id = CONFIRM_YES, title = "Send", style = "prominent" },
			{ type = "button", id = CONFIRM_NO, title = "Cancel", style = "bordered" },
		}))
	end
	return rows
end

-- Where the chosen topic stands: its summary and the decision wanted, a
-- link to the thread doing the work if there is one, and the close that
-- unchooses it.
-- The topic's detail: Markdown as in a reply, shown in place when short,
-- else folded behind More, and when opened scrolling inside the panel if it
-- is tall, so that the answers stay on screen.
-- text folded as a topic's detail is: key names it in t.detail_open, more
-- is its More button's id, prefix its rows'. pinned: the detail is the facts
-- for a question the owner is being asked: it is never folded away from the
-- question (a tall one scrolls in its window instead), and so has no More.
-- The detail is one fold, this one: its Markdown carries none of its own
-- (bare), so there is never a second Less beside it.
-- A fixed height is only ever given to content that fills it (the owner,
-- 2026-12-18, of a card with a third of the screen empty above its
-- choices: "Why the big gap? It causes needless scrolling."). Whether the
-- node is taller than height at the card's width; a host that cannot
-- measure says no, so the text is shown whole and the card's own window
-- (M.scrim) bounds it.
local function taller_than(node: any, height: number): boolean
	local size = system.measure(node, { width = panel_room - 22 })
	return type(size) == "table" and type(size.height) == "number" and size.height > height
end

local function folded_rows(t: any, text: string?, key: string, more: string, prefix: string, pinned: boolean): { any }
	local rows: { any } = {}
	if not text then
		return rows
	end
	local _, newlines = string.gsub(text, "\n", "")
	local short = newlines + 1 <= DETAIL_SHORT_LINES and #text <= DETAIL_SHORT_CHARS
	t.detail_open = t.detail_open or {}
	short = short or pinned
	local open = short or t.detail_open[key] == true
	if open then
		local body = markdown.view(text, { level = 1, expand_all = true, bare = true, open = {}, prefix = prefix, size = DETAIL_TEXT_SIZE, color = "primary", room = panel_room - 22 })
		local stack = { type = "vstack", align = "leading", spacing = 6, max_width = "infinity", frame_align = "leading", children = body }
		if #text > DETAIL_SCROLL_CHARS and taller_than(stack, DETAIL_HEIGHT) then
			table.insert(rows, {
				type = "scroll",
				id = prefix,
				height = DETAIL_HEIGHT,
				max_width = "infinity",
				spacing = 6,
				children = { stack },
			})
		else
			table.insert(rows, stack)
		end
	end
	if not short then
		table.insert(rows, {
			type = "button",
			id = more,
			title = if open then "Less" else "More",
			style = "borderless",
			min_height = TOUCH_MIN,
		})
	end
	return rows
end

local function detail_rows(t: any, topic: any): { any }
	return folded_rows(t, topic.detail, topic.id, DETAIL_MORE, DETAIL_PREFIX, needs(topic))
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
	if t.shared and ask.answer then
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
	table.insert(rows, { type = "text", text = links.linkify(q.ask), markdown = true, selectable = true, color = "primary", font = { size = 16, weight = "semibold" } })
	for _, row in folded_rows(t, q.detail, topic.id .. "\0" .. ask.id .. "\0" .. tostring(#labels), ASK_DETAIL_MORE, ASK_DETAIL_PREFIX, ask_open(topic, ask)) do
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
		table.insert(buttons, answer_button(id, o.label, o.send, steps[#labels + 1] == o.label, answering(topic.id)))
	end
	if #buttons > 0 then
		table.insert(rows, button_rows(buttons))
	end
	local pending = t.confirm
	if pending and pending.topic == topic.id and pending.ask == ask.id and pending.hash == ask.ask_hash then
		table.insert(rows, literal_text("Send: " .. pending.send .. "?"))
		table.insert(rows, decide.row({
			{ type = "button", id = CONFIRM_YES, title = "Send", style = "prominent" },
			{ type = "button", id = CONFIRM_NO, title = "Cancel", style = "bordered" },
		}))
	end
	return rows
end

-- A finished topic's result. The first link is a button whose words wrap
-- (no line limit: a cut-off label is the wrong result). The rest are the
-- same link nodes the chat already opens. Anything but http(s) never
-- reaches here.
local function result_link_rows(topic: any): { any }
	local rows: { any } = {}
	local list = topic.links
	if topic.state ~= READY or type(list) ~= "table" or list[1] == nil then
		return rows
	end
	local first = list[1]
	local words = first.label
	local button: any = {
		type = "button",
		id = RESULT_ACTION .. "." .. topic.id .. "#1",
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
	table.insert(rows, button)
	for i = 2, #list do
		local item = list[i]
		table.insert(rows, {
			type = "link",
			id = RESULT_ACTION .. "." .. topic.id .. "#" .. tostring(i),
			url = item.url,
			title = item.label,
			font = { size = 16 },
			max_width = "infinity",
		})
	end
	return rows
end

local function remember_result(t: any, topic: any)
	if topic.state ~= READY or type(topic.links) ~= "table" or topic.links[1] == nil then
		return
	end
	t.bound = t.bound or {}
	t.bound[RESULT_ACTION .. "." .. topic.id .. "#1"] = topic.links[1].url
end

function M.alerts(): any?
	return notice.row()
end

local function panel(t: any, topic: any): any
	local close = { type = "button", id = CLEAR_ACTION, icon = "close", label = "Close topic", min_width = TOUCH_MIN, min_height = TOUCH_MIN,
		on_dark = S.platform ~= "android" and S.appearance == "dark" }
	local head: { any } = { purpose_icon(topic, 20, S.platform == "android" or S.appearance ~= "dark") }
	-- The chip shows a badge, or the start of a long title, and its state
	-- only as a coloured bar: the full title and the state's words are here.
	local shown = shown_state(topic)
	local night = S.platform ~= "android" and S.appearance == "dark"
	table.insert(head, {
		type = "vstack",
		spacing = 2,
		align = "leading",
		max_width = "infinity",
		children = {
			{ type = "text", text = topic.title, color = "primary", font = { size = 14, weight = "bold" }, max_width = "infinity", frame_align = "leading" },
			{ type = "text", text = state_words(topic), color = if night then "#CADDF9" else STATE_COLOR[shown] or STATE_COLOR[IN_PROGRESS],
				font = { size = 13 }, max_width = "infinity", frame_align = "leading" },
		},
	})
	if t.shared then
		table.insert(head, { type = "button", id = "topics.when." .. topic.id,
			title = "Snooze",
			label = "Snooze this topic",
			tint = if night then "#C5E2FF" else nil, style = "borderless", min_height = TOUCH_MIN })
	elseif t.snooze_options and #t.snooze_options > 0 then
		local choices: { any } = {}
		for _, o in t.snooze_options do
			table.insert(choices, { value = o.id, title = if o.when ~= "" then o.label .. " · " .. o.when else o.label })
		end
		-- Quiet: words, no border. The topic is in the id, so a pick that
		-- lands after the panel has moved on is judged against this one.
		table.insert(head, {
			type = "menu",
			id = SNOOZE_PREFIX .. "." .. topic.id,
			title = "Snooze",
			label = "Snooze this topic",
			options = choices,
			style = "borderless",
			tint = "secondary",
			min_height = TOUCH_MIN,
		})
	end
	table.insert(head, close)
	local rows: { any } = { { type = "hstack", spacing = TOUCH_GAP, align = "top", children = head } }
	for _, row in result_link_rows(topic) do
		table.insert(rows, row)
	end
	local fault = t.fault
	if t.shared and show_prompt(topic) and not topic.answered then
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
		if topic.summary then table.insert(rows, { type = "text", text = topic.summary, max_width = "infinity", frame_align = "leading" }) end
		local action = topic.action
		if action == "machine" then
			table.insert(rows, { type = "button", id = "machine.open", title = "Open Mac status", min_height = TOUCH_MIN })
		elseif string.sub(action, 1, 8) == "https://" and links.allowed(action) then
			table.insert(rows, { type = "link", id = "topics.external." .. topic.id, title = "Open " .. (string.match(action, "^https://([^/]+)") or "link"), url = action, https_only = true })
		elseif string.sub(action, 1, 8) == "message:" then
			local name = string.sub(action, 9)
			local msg = M.submission and M.submission(name)
			local buttons: { any } = {}
			if msg then
				table.insert(rows, { type = "text", text = msg.text, selectable = true })
				if msg.refused ~= "" then
					table.insert(rows, { type = "text", text = msg.refused, color = "red" })
					table.insert(buttons, { type = "button", id = "chat.retry." .. name, title = "Send again", style = "bordered" })
				end
			else
				table.insert(rows, { type = "text", text = "Waiting for the message to sync." })
			end
			table.insert(buttons, { type = "button", id = "topics.dismiss." .. topic.id, title = "Dismiss" })
			table.insert(rows, decide.row(buttons))
		elseif string.sub(topic.id, 1, #ENDED) == ENDED then
			table.insert(rows, decide.row({ { type = "button", id = "topics.dismiss." .. topic.id, title = "Dismiss" } }))
		elseif M.body then
			local node = M.body(topic)
			if node then table.insert(rows, node) end
		end
	elseif topic.summary then
		table.insert(rows, panel_text(topic.summary))
	end
	if show_prompt(topic) and topic.ask then
		table.insert(rows, panel_text("**Wanted from you:** " .. topic.ask))
	end
	for _, row in detail_rows(t, topic) do
		table.insert(rows, row)
	end
	if show_prompt(topic) and type(topic.secret) == "table" then
		table.insert(rows, panel_text("Use the Private input topic to answer this request."))
	end
	if show_prompt(topic) and not topic.answered then
		for _, row in (if topic.asks then ask_rows(t, topic) else option_rows(t, topic)) do
			table.insert(rows, row)
		end
	end
	if topic.thread then
		table.insert(rows, { type = "link", id = "topics.thread", url = thread_url(topic.thread), title = "Open in T3 Code", font = { size = 14 } })
	end
	remember_result(t, topic)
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

-- The scrim behind an open card. Same colour as the usage charts. A tap on
-- it is CARD_DISMISS. The card itself sits at the top; the composer is not
-- under this layer (chat.luau), so a tap there both dismisses and focuses.
local CARD_SCRIM = "#0B1B3359"
local CARD_MARGIN = 12
function M.scrim(width: number?): any?
	local c = S.chat
	local t = c and c.topics
	if type(t) ~= "table" or t.selected == nil or t.card == false then
		return nil
	end
	local screen = if host.screen then host.screen() else nil
	local measure_w = if type(width) == "number" and width > 0 then width else panel_room
	local picking = t.snooze_menu == t.selected.id
	local detail
	if picking then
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
			action = function(at: number, duration: string?)
				return "topics.until." .. (duration or tostring(at)) .. "." .. id
			end,
		})
	else
		detail = panel(t, t.selected)
	end
	local limit = if type(screen) == "table" and type(screen.height) == "number" then screen.height * (if picking then 0.68 else 0.55) else 420
	local size = system.measure(detail, { width = math.max(1, detail.width or measure_w - 2 * CARD_MARGIN) })
	local private = not picking and t.selected.action == "private"
	if private or not size or type(size.height) ~= "number" or size.height > limit then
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
-- them is out of sight.
local function chevron(expanded: boolean, hidden_asking: boolean): any
	local content: { any } = {}
	if hidden_asking then
		table.insert(content, state_icon(WAITING, ICON_SIZE, false))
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

-- The quiet button at the strip's end that lists the snoozed topics.
local function snoozed_button(count: number, open: boolean): any
	return {
		type = "button",
		id = SNOOZED_ACTION,
		style = "borderless",
		title = tostring(count) .. " snoozed" .. (if open then " ▴" else ""),
		label = if open then "Hide snoozed topics" else tostring(count) .. " snoozed topics",
		tint = "#FFFFFF",
		min_height = TOUCH_MIN,
	}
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

-- One snoozed topic: its title, when it wakes, and Wake.
local function snoozed_row(item: any): any
	return {
		type = "hstack",
		id = "topics.snoozed.row." .. item.id,
		spacing = TOUCH_GAP,
		align = "center",
		max_width = "infinity",
		min_height = TOUCH_MIN,
		children = {
			-- Whole, wrapped: Wake beside it wakes this one (never cut off).
			{ type = "text", text = item.title, color = "#FFFFFF", font = { size = CHIP_TEXT_SIZE }, max_width = "infinity", frame_align = "leading" },
			{ type = "text", text = if item.when ~= "" then "until " .. item.when else "", lines = 1, color = "#FFFFFF", font = { size = 14 } },
			{ type = "button", id = WAKE_PREFIX .. "." .. item.id, title = "Wake", tint = "#FFFFFF", label = "Wake " .. item.title, style = "borderless", min_height = TOUCH_MIN },
		},
	}
end

-- width: the sheet's width in points (0 when not known).
function M.strip(c: any, width: number?): { any }
	local t = c and c.topics
	local selected = if type(t) == "table" then t.selected else nil
	local nodes: { any } = {}
	local ordered: { any } = if type(t) == "table" then display_order(t) else {}
	if M.applet_badge then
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
	local overflow = false
	local rows: { any } = {}
	if #ordered > 0 or #snoozed > 0 then
		-- The "N snoozed" button is the last thing in the strip, laid out as a
		-- chip is (and so out of sight in a folded row, until it is unfolded).
		local entry: any? = if #snoozed > 0 then snoozed_button(#snoozed, snoozed_open) else nil
		local entry_w = if #snoozed > 0 then snoozed_width(#snoozed, snoozed_open) else 0
		-- Do they all fit on one line?
		local total = 0
		for i, topic in ordered do
			total += chip_width(topic, is_open(topic)) + (if i > 1 then CHIP_GAP else 0)
		end
		if entry then
			total += entry_w + (if #ordered > 0 then CHIP_GAP else 0)
		end
		local fits = total <= usable
		local wrapped = snoozed_open or (expanded and not fits)
		if not wrapped and fits then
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
			expanded = false
		elseif not wrapped then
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
						chips[#chips] = node_of(topic)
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
			local hidden_asking = false
			for _, topic in ordered do
				if not shown[topic.id] and waits(topic) then
					hidden_asking = true
				end
			end
			table.insert(rows, strip_row("topics.row.1", chips, chevron(false, hidden_asking)))
			height = tallest + 2 * STRIP_PADDING_V
		else
			-- Unfolded: wrapped rows in the same order, the chevron (pointing
			-- up) at the end of the first when the chips do not fit one line,
			-- then (when listed) the snoozed topics, one to a row.
			local row: { any } = {}
			local used = 0
			local index = 1
			local with_chevron = not fits
			-- Each row's height: its tallest chip's.
			local row_heights: { number } = {}
			local row_h = CHIP_HEIGHT
			local function close_row()
				table.insert(rows, strip_row("topics.row." .. tostring(index), row, if index == 1 and with_chevron then chevron(true, false) else nil))
				table.insert(row_heights, row_h)
				index += 1
				row, used, row_h = {}, 0, CHIP_HEIGHT
			end
			local function place(node: any, node_w: number, node_h: number?)
				local room = usable - (if index == 1 and with_chevron then chev_room else 0)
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
			end
			if #row > 0 then
				close_row()
			end
			if snoozed_open then
				for _, item in snoozed do
					table.insert(rows, snoozed_row(item))
				end
				if t.wake_fault then
					table.insert(rows, { type = "text", text = t.wake_fault, color = "#B91C1C", font = { size = 14 } })
				end
			end
			-- Reveal part of the actual third row, including when a larger
			-- font wraps a badge or a snoozed title. Keep every row intact
			-- in the scroll content so the last one can come fully into view.
			overflow = #rows > WHOLE_ROWS
			height = 2 * STRIP_PADDING_V
			for i = 1, math.min(#rows, WHOLE_ROWS + 1) do
				local h = row_heights[i]
				if not h then
					local measured = system.measure(rows[i], { width = usable })
					h = if measured and type(measured.height) == "number" and measured.height > 0 then measured.height else CHIP_HEIGHT
				end
				if i > 1 then height += CHIP_GAP end
				height += if i > WHOLE_ROWS then math.round(h * NEXT_ROW_SHARE) else h
			end
		end
	end
	-- Scroll the end insets with the rows. Outer padding would cut a moving
	-- badge off before the panel edge, leaving a sliver of empty colour.
	if #rows > 0 then
		rows[1].padding = { STRIP_PADDING_V, 0, if #rows == 1 then STRIP_PADDING_V else 0, 0 }
		if #rows > 1 then rows[#rows].padding = { 0, 0, STRIP_PADDING_V, 0 } end
		if overflow then height -= STRIP_PADDING_V end
	end
	-- The strip is always in the tree, empty when there are no topics, so
	-- that topics coming and going do not change the sheet's structure (an
	-- Android host rebuilds the sheet, and drops the keyboard, when it
	-- does). It is a scroll with a fixed height: its rows are refilled in
	-- place, and the unfolded list scrolls inside its bound.
	table.insert(nodes, {
		type = "scroll",
		id = "topics.strip",
		hide_indicators = true,
		-- Clip the peek, but let a chip animate across a row that fits.
		clip = overflow,
		background = if S.appearance == "dark" then "#1C3047" else "#536E8B",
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
	return nodes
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
	t.answering[topic.id] = { waited = waited, hash = topic.ask_hash }
	if t.selected and t.selected.id == topic.id then
		if pick(t, "", "answer") then fold(t) end
	end
end

-- Tells the daemon the owner answered one of a topic's questions, with the
-- path, so every pad shows it decided. A question that changed before the
-- answer was noted (409) asks again as it is now, here at once.
local function answer_ask(topic_id: string, a: any)
	request("POST", "/v1/topics/answer", { id = topic_id, ask = a.id, ask_hash = a.ask_hash, path = a.labels }, function(ok, _res, status)
		if not ok and status == 409 then
			local mine = memory.asked[topic_id]
			if type(mine) == "table" and type(mine[a.id]) == "table" and mine[a.id].key == tostring(a.ask_hash) then
				mine[a.id] = nil
			end
			local cur = S.chat and S.chat.topics
			if type(cur) == "table" then
				cur.version, cur.wait = nil, 0
			end
		end
		if not ok and host.event then
			host.event("topics.answer_unsaved", "the daemon did not keep the answer to " .. topic_id .. " / " .. tostring(a.id), { topic = topic_id, ask = a.id, status = status })
		end
	end)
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
	if M.shared(c) then return end
	if type(ans.ask) == "table" then
		answer_ask(ans.topic.id, ans.ask)
		return
	end
	if type(t) == "table" then
		t.chosen = t.chosen or {}
		local have = find_topic(t, ans.topic.id)
		if have and (have.ask_key == ans.topic.ask_key or have.print == ans.print) then
			t.chosen[have.id] = { index = ans.index, label = ans.label, send = ans.words, print = have.print }
		end
	end
	answer(ans.topic)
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
		words = answer_words(ask, labels),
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
	t.answering[topic.id] = { ask = ask.id, hash = ask.ask_hash, labels = table.clone(labels) }
	if t.selected and t.selected.id == topic.id and answered(topic) then
		-- Nothing left to ask: the card closes, as for a topic's one answer.
		if pick(t, "", "answer") then fold(t) end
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
	fold_bar_after_card(t, topic.id)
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
	local at = math.max(clock.wall_ms(), (t.wish_at or 0) + 1)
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
	if t.shared then
		if not wish(t, id, choice, topic.ask_hash or "") then
			t.fault = "Couldn’t save the snooze. Try again."
		elseif t.selected and t.selected.id == id then
			dismiss(t)
			local at = tonumber(choice:match("^until:(%d+)$"))
			if choice == "1h" or choice == "4h" then
				at = t.wish_at + (if choice == "1h" then 1 else 4) * 3600000
			end
			if at then S.show_toast("Back " .. clock.wake_time(math.floor(at / 1000))) end
		end
		return
	end
	request("POST", "/v1/topics/snooze", { id = id, option = choice, ask_hash = topic.ask_hash }, function(ok, res, status)
		if S.chat == nil or S.chat.topics ~= t then
			return
		end
		if not ok and status == 409 then
			-- The topic asks something else now: nothing was put away.
			t.fault = "This topic has changed. Look at it again."
			t.version, t.wait = nil, 0
		elseif not ok or type(res) ~= "table" or res.id ~= id then
			t.fault = "Couldn't snooze it. Try again."
		else
			local item = { id = id, title = topic.title, when = if type(res.when) == "string" then res.when else "" }
			local kept: { any } = {}
			for _, have in t.list do
				if have.id ~= id then
					table.insert(kept, have)
				end
			end
			t.list = kept
			t.snoozed = t.snoozed or {}
			table.insert(t.snoozed, item)
			if t.selected and t.selected.id == id then
				dismiss(t)
			end
			-- Read the list afresh.
			t.version, t.wait = nil, 0
		end
		if host.invalidate then
			host.invalidate()
		end
	end)
end

-- Ends a snooze early.
local function wake_topic(t: any, id: string)
	t.wake_fault = nil
	if t.shared then
		if not wish(t, id, "", "") then t.wake_fault = "Couldn’t wake it. Try again." end
		return
	end
	request("POST", "/v1/topics/wake", { id = id }, function(ok, _res, _status)
		if S.chat == nil or S.chat.topics ~= t then
			return
		end
		if not ok then
			t.wake_fault = "Couldn't wake it. Try again."
		else
			local kept: { any } = {}
			for _, have in t.snoozed or {} do
				if have.id ~= id then
					table.insert(kept, have)
				end
			end
			t.snoozed = kept
			t.version, t.wait = nil, 0
		end
		if host.invalidate then
			host.invalidate()
		end
	end)
end

-- A widget fired; true when it was one of this module's.
function M.action(id: string, value: any): boolean
	local c = S.chat
	local t = c and c.topics
	if type(t) == "table" then
		-- State from a bundle before this one may lack newer fields.
		t.list, t.closed, t.chosen = t.list or {}, t.closed or {}, t.chosen or {}
	end
	local dismiss_id = string.match(id, "^topics%.dismiss%.(context:send/.+)$")
		or string.match(id, "^topics%.dismiss%.(" .. ENDED .. ".+)$")
	if dismiss_id and t and t.selected and t.selected.id == dismiss_id then
		snooze_topic(t, dismiss_id, "dismiss")
		return true
	end
	if notice.action(id) then
		return true
	end
	local result_of = string.match(id, "^topics%.result%.(.+)#1$")
	if result_of then
		local topic = if type(t) == "table" then find_topic(t, result_of) else nil
		local url = if topic and topic.state == READY and type(topic.links) == "table" and topic.links[1] then topic.links[1].url else nil
		local bound = if type(t) == "table" and type(t.bound) == "table" then t.bound[id] else nil
		if type(url) == "string" and url == bound and links.allowed(url) then
			links.on_link({ url = url }, S.show_toast)
		end
		return true
	end
	if id == CARD_DISMISS then
		if type(t) == "table" then
			M.hide_card()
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
	if id == CHEVRON_ACTION then
		if type(t) == "table" then
			-- Unfolded (or the snoozed listed): fold all of it; else unfold.
			if t.expanded or t.snoozed_open then
				t.expanded, t.snoozed_open = false, false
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
		end
		return true
	end
	local menu = id:match("^topics%.when%.(.+)$")
	local stamp, target = id:match("^topics%.until%.(%d+h?)%.(.+)$")
	if menu or target then
		if t and t.selected and t.selected.id == (menu or target) and t.card ~= false then
			if menu then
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
	local snooze_of = string.match(id, "^" .. SNOOZE_PREFIX .. "%.(.+)$")
	if snooze_of then
		if type(t) == "table" then
			snooze_topic(t, snooze_of, value)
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
	if id == ASK_DETAIL_MORE then
		local topic = if type(t) == "table" and t.selected then find_topic(t, t.selected.id) else nil
		if topic and topic.asks then
			local ask = current_ask(t, topic)
			local key = topic.id .. "\0" .. ask.id .. "\0" .. tostring(#path_of(t, topic, ask))
			t.detail_open = t.detail_open or {}
			t.detail_open[key] = not t.detail_open[key]
		end
		return true
	end
	if string.sub(id, 1, #ASK_DETAIL_PREFIX + 1) == ASK_DETAIL_PREFIX .. "." then
		return true
	end
	if string.sub(id, 1, #ASK_OPTION + 1) == ASK_OPTION .. "." then
		local b = if type(t) == "table" and t.bound then t.bound[id] else nil
		local topic = if b and t.selected and t.selected.id == b.topic then find_topic(t, b.topic) else nil
		if b and topic and topic.asks and not answering(topic.id) then
			local ask: any = nil
			for _, a in topic.asks do
				if a.id == b.ask then
					ask = a
				end
			end
			-- Only for the question as it was drawn, at the level it was drawn.
			local labels = if ask and ask.ask_hash == b.hash then path_of(t, topic, ask) else nil
			if ask and not (t.shared and ask.answer) and labels and table.concat(labels, "\0") == b.where then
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
	if id == DETAIL_MORE then
		if type(t) == "table" and t.selected then
			t.detail_open = t.detail_open or {}
			t.detail_open[t.selected.id] = not t.detail_open[t.selected.id]
		end
		return true
	end
	if string.sub(id, 1, #DETAIL_PREFIX + 1) == DETAIL_PREFIX .. "." then
		-- A fold row inside the detail was touched: it is shown open.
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
			if a.id == c.ask and a.ask_hash == c.hash and not (t.shared and a.answer) then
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
			if t.card == false then
				-- The card was put away. The chip brings it back; the choice stands.
				show_card(t)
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
					t.hold = nil
					-- Opening a topic folds the list back to one row, after the card is up.
					fold_bar_after_card(t, picked)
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

-- What back closes in the strip (overlay.luau), the most nested last
-- registered: the strip unfolded, the open topic's panel, a level of its
-- question's tree (back goes up one), and an answer waiting to be
-- confirmed.
local function topics_state(): any?
	local c = S.chat
	local t = c and c.topics
	return if type(t) == "table" then t else nil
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
	open = function(): boolean
		local t = topics_state()
		return t ~= nil and (t.expanded == true or t.snoozed_open == true)
	end,
	close = function()
		local t = topics_state()
		if t then
			t.expanded, t.snoozed_open = false, false
		end
	end,
})
overlay.layer({
	id = "topics.panel",
	surface = "chat",
	rank = overlay.MODAL,
	open = function(): boolean
		return M.card_open()
	end,
	close = function()
		-- Back puts the card away. It does not clear the topic.
		M.hide_card()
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

return M
