--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- The conversation as queries over the chat replica (docs/sqlpipe-model.md,
-- `thread` and `message`). What the chat shows of the thread is the answer
-- these give now, asked again whenever the replica has changed: there is no
-- cursor, no page kept from one read to the next, nothing that says how far
-- the pad "has read". A question that gives the same answer twice costs one
-- small row to ask (thread.messages_rev), so asking again is cheap.
--
-- The one thing remembered here is rows already read, by the row's own
-- revision number: a row at the revision this pad has read is not fetched
-- again. It is a memo of the query's answer, never a source of one: with
-- it empty the answer is the same.

local json = require("json")
local shown = require("shown")
local acknowledge = require("acknowledge")

local M = {}

-- How many of the thread's newest messages the transcript shows. Nothing
-- older is shown, scrolled back to or loaded; whatever happened earlier,
-- the owner asks the agent.
M.SHOWN = 64

-- The thread's row. (SQLite gives a true as 1.)
local THREAD_SQL = "SELECT id, title, active_run, running, editable, idle_since, messages_rev FROM thread WHERE pk = 1"
local VOICE_SQL = "SELECT value FROM voice_settings WHERE pk = 1"
-- Every row the service holds of the thread, newest first, without its
-- words, except where they are short: `small` is the text of a message of at
-- most SMALL bytes, enough to tell a reply that is only a dot or has no
-- words yet (shown.luau) without reading every reply's text. (Only the SQL
-- functions both hosts allow: ios/Jevons/Pad/PadSQL.h.)
local SMALL = 64
local HEADS = "SELECT pk, item_id, message_id, position, sender, at, run_id, truncated, live, edited, revises, rev, cards, "
	.. "text IS NOT NULL AS worded, CASE WHEN length(text) <= " .. SMALL .. " THEN text END AS small "
	.. "FROM message WHERE thread_id = ?"
local HEADS_SQL = HEADS .. " ORDER BY position DESC"
-- The rows changed since a revision, and how many rows there are: with the
-- rows as they were at that revision these give the rows as they are now
-- (a row's rev is the number of the change that last wrote it, and that
-- number only goes up: internal/service/messages.go).
local HEADS_SINCE_SQL = HEADS .. " AND rev > ?"
local COUNT_SQL = "SELECT count(*) AS n FROM message WHERE thread_id = ?"
local WORDS_SQL = "SELECT pk, rev, text, original, pictures FROM message WHERE pk IN "
-- The images T3 had attached to a message (a service from before the column
-- has none, and the query fails).
local IMAGES_SQL = "SELECT pk, images FROM message WHERE images <> '' AND pk IN "
-- What each of the owner's messages is about (message_topic): the card the
-- pad sent it about and the agent's correction, if any. A service from before
-- the table has none, and the transcript then draws no dividers.
local TOPICS_SQL = "SELECT message_id, sent, sent_name, agent, agent_name FROM message_topic WHERE message_id IN "

local function truth(v: any): boolean
	return v == true or v == 1
end

local function text_of(v: any): string
	return if type(v) == "string" then v else ""
end

local function query(sql: string, args: { any }): (boolean, any)
	local h: any = host
	if not h.chat_query then
		return false, "no chat replica"
	end
	local ok, rows = pcall(h.chat_query, sql, args)
	if ok and type(rows) ~= "table" then
		return false, "no rows"
	end
	return ok, rows
end

-- The thread as the replica has it now:
--   {state = "refused"}            chat access is off for this device
--   {state = "waiting"}            nothing has come from the service yet
--   {state = "unreadable"}         the replica is there and cannot be read
--   {state = "ok", id, title, running, active_run, editable, idle_since,
--    rev, voice_raw (the voice settings, JSON, or nil)}
function M.thread(): any
	local h: any = host
	local info = if h.chat_info then h.chat_info() else nil
	if type(info) == "table" and info.refused then
		return { state = "refused" }
	end
	local settled = type(info) == "table" and (info.state == "live" or info.state == "error")
	local ok, rows = query(THREAD_SQL, {})
	if ok then
		local r = rows[1]
		if not r then
			-- The table is there and the service has not said which thread yet.
			return { state = "waiting" }
		end
		local voice: string? = nil
		local vok, vrows = query(VOICE_SQL, {})
		if vok and vrows[1] and type(vrows[1].value) == "string" then
			voice = vrows[1].value
		end
		return {
			state = "ok",
			id = text_of(r.id),
			title = text_of(r.title),
			running = truth(r.running),
			active_run = if text_of(r.active_run) ~= "" then r.active_run else nil,
			editable = truth(r.editable),
			idle_since = tonumber(r.idle_since) or 0,
			rev = tonumber(r.messages_rev) or 0,
			voice_raw = voice,
		}
	end
	return { state = if settled then "unreadable" else "waiting" }
end

-- A topic can be selected before its first T3 read. Its own identity still
-- drives the header and draft while the transcript loads.
function M.specialist(topic: any, overseer: any): any
	local ok, rows = query([[SELECT active_run, running, idle_since, messages_rev, problem
		FROM specialist_thread WHERE id = ?]], { topic.id })
	local r = if ok then rows[1] else nil
	return {
		id = topic.id, title = topic.title, voice_raw = overseer.voice_raw, specialist = true,
		running = r ~= nil and truth(r.running),
		active_run = if r and text_of(r.active_run) ~= "" then r.active_run else nil,
		idle_since = if r then tonumber(r.idle_since) or 0 else 0,
		rev = if r then tonumber(r.messages_rev) or 0 else 0,
		problem = if r and text_of(r.problem) ~= "" then r.problem else nil,
		loading = r == nil or (tonumber(r.messages_rev) or 0) == 0,
	}
end

function M.reply_revision(thread: string): number
	local ok, rows = query("SELECT max(rev) AS rev FROM message WHERE thread_id = ? AND sender = 'agent' AND live = 0", { thread })
	return if ok and rows[1] then tonumber(rows[1].rev) or 0 else 0
end

-- The words of rows already read, by row: {rev, text, original, pictures,
-- attached}.
local words: { [number]: any } = {}

local function pictures_of(v: any): { string }?
	local out: { string } = {}
	for h in string.gmatch(text_of(v), "[^\n]+") do
		table.insert(out, h)
	end
	return if #out > 0 then out else nil
end

-- The words of the rows named, each {pk, rev}: from the memo where the
-- row has not changed, else from the replica. nil when they cannot be read.
local function read_words(want: { any }): { [number]: any }?
	local out: { [number]: any } = {}
	local ask: { any } = {}
	for _, w in want do
		local have = words[w.pk]
		if have and have.rev == w.rev then
			out[w.pk] = have
		else
			table.insert(ask, w.pk)
		end
	end
	if #ask > 0 then
		local marks = table.create(#ask, "?")
		local ok, rows = query(WORDS_SQL .. "(" .. table.concat(marks, ",") .. ")", ask)
		if not ok then
			return nil
		end
		for _, r in rows do
			out[r.pk] = { rev = tonumber(r.rev) or 0, text = r.text, original = text_of(r.original), pictures = pictures_of(r.pictures) }
		end
		local iok, images = query(IMAGES_SQL .. "(" .. table.concat(marks, ",") .. ")", ask)
		if iok then
			for _, r in images do
				if out[r.pk] then
					out[r.pk].attached = pictures_of(r.images)
				end
			end
		end
	end
	-- Only what this answer uses is remembered.
	words = out
	return out
end

-- The thread's rows as last asked, without their words: {thread, rev,
-- by_pk, n}. Like `words` it is a memo of an answer: the rows changed since
-- are asked for, and whenever those and the count do not account for every
-- row (one was removed), or the number went back, all of them are.
local heads_had: any = nil

local function by_position(a: any, b: any): boolean
	return (tonumber(a.position) or 0) > (tonumber(b.position) or 0)
end

local function read_heads(t: any): { any }?
	local had = heads_had
	if had and had.thread == t.id and type(t.rev) == "number" and t.rev >= had.rev then
		local ok, changed = query(HEADS_SINCE_SQL, { t.id, had.rev })
		local cok, count = query(COUNT_SQL, { t.id })
		if not (ok and cok) then
			return nil
		end
		local n = had.n
		for _, h in changed do
			if had.by_pk[h.pk] == nil then
				n += 1
			end
		end
		if count[1] and tonumber(count[1].n) == n then
			for _, h in changed do
				had.by_pk[h.pk] = h
			end
			had.n, had.rev = n, t.rev
			if #changed > 0 or had.list == nil then
				local list: { any } = {}
				for _, h in had.by_pk do
					table.insert(list, h)
				end
				table.sort(list, by_position)
				had.list = list
			end
			return had.list
		end
	end
	local ok, rows = query(HEADS_SQL, { t.id })
	if not ok then
		return nil
	end
	local by_pk: { [any]: any } = {}
	for _, h in rows do
		by_pk[h.pk] = h
	end
	heads_had = if type(t.rev) == "number" then { thread = t.id, rev = t.rev, by_pk = by_pk, n = #rows, list = rows } else nil
	return rows
end

-- Forgets what was read (a test, or a replica that started again).
function M.forget()
	words = {}
	heads_had = nil
end

-- The thread's messages as the replica has them now, for thread t (M.thread):
--   shown    the newest M.SHOWN the transcript shows, oldest first, each
--            {id, message_id, position, from ("owner" | "agent"), at, run,
--             text, truncated, live, edited, original, pictures, ident (what
--             to know its bubble by when that is not its own id), and for
--             one of the owner's whose topic is known topic_id ("" for none)
--             and topic_name}: an edit or an amendment is already applied to
--             the message it changes
--   held     every message id of the owner's the rows hold, shown or not:
--            a message of the owner's with no id here is not in the thread
--   edits    the owner's edits the rows hold, by the edit's own message id
--   top      the highest position held, or nil when there is none
--   reach    the `at` of the oldest row held that has one: the thread is
--            known from here on
-- nil when the replica cannot be read now (what was shown stands).
function M.read(t: any): any?
	local heads: any
	local rows = read_heads(t)
	if not rows then
		return nil
	end
	heads = rows
	-- The latest change to each message that has one, by the id it names.
	local changes: { [string]: any } = {}
	local held: { [string]: boolean } = {}
	local edits: { [string]: boolean } = {}
	for _, h in heads do
		local sender = text_of(h.sender)
		if sender == "owner" or sender == "edit" then
			if text_of(h.message_id) ~= "" then
				held[h.message_id] = true
				if sender == "edit" then
					edits[h.message_id] = true
				end
			end
		end
		local worded = truth(h.worded)
		if (sender == "edit" or sender == "revision") and text_of(h.revises) ~= "" and worded and changes[h.revises] == nil then
			changes[h.revises] = h
		end
	end
	-- The newest messages that are shown, newest first. A reply that is only
	-- a dot, or has no words yet, is not one (shown.luau); neither is one a
	-- change says so of, which is known once the change's words are read.
	local picked: { any } = {}
	local used: { [any]: boolean } = {}
	for _, h in heads do
		if #picked >= M.SHOWN then
			break
		end
		local sender = text_of(h.sender)
		if sender == "owner" or sender == "agent" then
			local change = changes[text_of(h.message_id)] or changes[text_of(h.item_id)]
			local blank = false
			if sender == "agent" and change == nil then
				local small = if truth(h.worded) then h.small else ""
				blank = type(small) == "string" and (shown.is_dot_reply(small) or shown.is_empty_reply(small))
			end
			if not blank then
				table.insert(picked, { head = h, change = change })
				if change then
					used[change] = true
				end
			end
		end
	end
	-- An amendment to a reply the transcript no longer reaches is shown where
	-- it was written, as the reply it amends.
	local floor = if #picked > 0 then tonumber(picked[#picked].head.position) or 0 else nil
	for ref, h in changes do
		if not used[h] and text_of(h.sender) == "revision" and (floor == nil or (tonumber(h.position) or 0) > floor or #picked < M.SHOWN) then
			table.insert(picked, { head = h, orphan = ref })
		end
	end
	table.sort(picked, function(a, b)
		return (tonumber(a.head.position) or 0) < (tonumber(b.head.position) or 0)
	end)
	while #picked > M.SHOWN do
		table.remove(picked, 1)
	end
	local texts: { [number]: any } = {}
	local want: { any } = {}
	for _, p in picked do
		table.insert(want, { pk = p.head.pk, rev = tonumber(p.head.rev) or 0 })
		if p.change then
			table.insert(want, { pk = p.change.pk, rev = tonumber(p.change.rev) or 0 })
		end
	end
	local got = read_words(want)
	if not got then
		return nil
	end
	texts = got
	local out: { any } = {}
	for _, p in picked do
		local h = p.head
		local w = texts[h.pk] or {}
		local m: any = {
			id = text_of(h.item_id),
			message_id = if text_of(h.message_id) ~= "" then h.message_id else nil,
			position = tonumber(h.position),
			from = if p.orphan then "agent" else text_of(h.sender),
			at = if text_of(h.at) ~= "" then h.at else nil,
			run = if text_of(h.run_id) ~= "" then h.run_id else nil,
			text = text_of(w.text),
			truncated = truth(h.truncated),
			live = truth(h.live),
			cards = if text_of(h.cards) ~= "" then h.cards else nil,
			edited = truth(h.edited) or p.orphan ~= nil,
			original = if truth(h.edited) and w.original ~= "" then w.original else nil,
			pictures = w.pictures,
			attached = w.attached,
		}
		if p.orphan then
			-- It stands for the reply it amends: another amendment finds it,
			-- and is the same bubble.
			m.message_id = p.orphan
			m.ident = "r:" .. p.orphan
		end
		if p.change then
			local cw = texts[p.change.pk] or {}
			if type(cw.text) == "string" then
				-- What the message read first: as the service says, else as the
				-- change says, else what its own row reads.
				m.original = m.original or (if text_of(cw.original) ~= "" then cw.original else m.text)
				m.text, m.edited, m.truncated = cw.text, true, false
			end
		end
		-- The owner's message reads its latest words and nothing says they
		-- changed (the owner, 2026-12-24); only an amended reply does.
		if m.from == "owner" then
			m.edited, m.original = nil, nil
		end
		if m.truncated then
			m.text ..= " …"
		end
		if not shown.hidden(m) then
			table.insert(out, m)
		end
	end
	-- What each of the owner's messages is about: the agent's word when it
	-- has given one, else the card it was sent about. Unknown (no row: a
	-- message typed in T3, or a service from before the table) is nil.
	local ids: { string } = {}
	local by_id: { [string]: any } = {}
	for _, m in out do
		if m.from == "owner" and type(m.message_id) == "string" then
			table.insert(ids, m.message_id)
			by_id[m.message_id] = m
		end
	end
	if #ids > 0 and not t.specialist then
		local ok, rows = query(TOPICS_SQL .. "(" .. table.concat(table.create(#ids, "?"), ",") .. ")", ids)
		if ok then
			for _, r in rows do
				local m = by_id[text_of(r.message_id)]
				if m then
					-- Who made the topic what it is: the pad sends a card
					-- only when the owner chose it (tap or voice), so `sent`
					-- is the owner's; an agent correction to any other
					-- topic is the system's (topic_system). Only that is
					-- marked: a field on every message is memory on every
					-- one of hundreds (budget_test).
					if type(r.agent) == "string" then
						m.topic_id, m.topic_name = r.agent, text_of(r.agent_name)
						m.topic_system = if r.agent ~= text_of(r.sent) then true else nil
					else
						m.topic_id, m.topic_name = text_of(r.sent), text_of(r.sent_name)
					end
				end
			end
		end
	end
	-- What the pad answered itself (acknowledge.luau) is in the conversation
	-- too, among the thread's messages by position.
	if t.id ~= "" then
		local own = acknowledge.messages(t.id)
		if #own > 0 then
			for _, m in own do
				table.insert(out, m)
			end
			table.sort(out, function(a: any, b: any)
				return (tonumber(a.position) or 0) < (tonumber(b.position) or 0)
			end)
			while #out > M.SHOWN do
				table.remove(out, 1)
			end
		end
	end
	local top: number? = nil
	local reach: string? = nil
	if #heads > 0 then
		top = tonumber(heads[1].position)
		-- (The oldest row that says when it was.)
		for i = #heads, 1, -1 do
			if text_of(heads[i].at) ~= "" then
				reach = heads[i].at
				break
			end
		end
	end
	return { shown = out, held = held, edits = edits, top = top, reach = reach }
end

return M
