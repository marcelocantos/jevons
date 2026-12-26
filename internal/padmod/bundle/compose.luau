--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- The owner's words as rows (docs/sqlpipe-model.md, "Sending"): what they
-- have written in each conversation (thread_draft) and what they have sent
-- (owner_message), with where each message landed
-- (landing) read from the service's side.
--
-- One statement sends: it inserts the message and names the draft revision
-- the message is. A draft whose revision a message names has been sent; any
-- other is still the owner's. So there is no moment when the words are in
-- neither place or in both, and what is shown is asked of the rows again
-- after a start, a reload, a new pairing or an interruption.

local clock = require("clock")
local exchange = require("exchange")
local facts = require("facts")

local M = {}

-- How many of a conversation's newest messages are looked at: what the
-- transcript holds (chat.luau's MAX_MESSAGES).
local NEWEST = 64

local function trim(s: string): string
	return (string.gsub(s, "^%s*(.-)%s*$", "%1"))
end

local function text_of(v: any): string
	return if type(v) == "string" then v else ""
end

local function lines_of(list: any): string
	local out: { string } = {}
	if type(list) == "table" then
		for _, h in list do
			if type(h) == "string" and h ~= "" then
				table.insert(out, h)
			end
		end
	end
	return table.concat(out, "\n")
end

local function list_of(text: any): { string }?
	local out: { string } = {}
	for h in string.gmatch(text_of(text), "[^\n]+") do
		table.insert(out, h)
	end
	return if #out > 0 then out else nil
end

-- A conversation's draft: {rev, sent, text, voice, heard, attachments,
-- editing}. One never written has rev 0. nil when it could not be read.
function M.draft(thread: string): any?
	local rows = facts.query([[SELECT d.rev, d.text, d.voice, d.heard, d.attachments, d.edit_ref, d.edit_was, d.edit_stash, d.edit_note, d.edit_attachments, d.began_over, d.began_run,
		EXISTS (SELECT 1 FROM owner_message AS m WHERE m.thread_id = d.thread_id AND m.draft_rev = d.rev) AS sent, d.updated_at
		FROM thread_draft AS d WHERE d.thread_id = ?]], { thread })
	if not rows then
		return nil
	end
	local r = rows[1]
	if not r then
		return { rev = 0, sent = false, text = "", voice = false, heard = "" }
	end
	local ref = text_of(r.edit_ref)
	local sent = r.sent == 1 or r.sent == true
	local words = trim(text_of(r.text))
	if not sent and words ~= "" then
		-- A message sent while the box was not yet known to be this draft
		-- names no revision (M.send): it spends a draft that holds its very
		-- words and pictures and was last written before it.
		local by = facts.query([[SELECT text, pictures FROM owner_message
			WHERE thread_id = ? AND draft_rev IS NULL AND topic_id = '' AND revises = '' AND written_at >= ?]], { thread, tonumber(r.updated_at) or 0 })
		if not by then
			return nil
		end
		for _, m in by do
			if m.text == words and text_of(m.pictures) == text_of(r.attachments) then
				sent = true
				break
			end
		end
	end
	return {
		rev = tonumber(r.rev) or 0,
		updated_at = tonumber(r.updated_at),
		sent = sent,
		text = text_of(r.text),
		voice = tonumber(r.voice) == 1,
		heard = text_of(r.heard),
		attachments = list_of(r.attachments),
		began_over = tonumber(r.began_over),
		began_run = text_of(r.began_run),
		editing = if ref ~= "" then { ref = ref, was = text_of(r.edit_was), stash = text_of(r.edit_stash),
			note = if text_of(r.edit_note) ~= "" then r.edit_note else nil, attachments = list_of(r.edit_attachments) } else nil,
	}
end

-- Writes a conversation's draft as revision rev, which must be later than
-- the one there. Whether that revision is now the row's.
function M.keep(thread: string, rev: number, record: any, source: string?): boolean
	local ed: any = if type(record.editing) == "table" then record.editing else {}
	-- (joins: the pictures on their way that this revision takes, by their
	-- rows' ids. The one statement puts the picture in the draft and says its
	-- row is spent, so a cut between the two is not possible.)
	local joined = ""
	for _, id in (if type(record.joins) == "table" then record.joins else {}) do
		joined ..= tostring(id) .. "\n"
	end
	local ok, n = facts.exec([[INSERT INTO thread_draft (thread_id, rev, text, voice, heard, attachments, edit_ref, edit_was, edit_stash, edit_note, edit_attachments, updated_at, adopted, began_over, began_run, joined)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, -1), ?, ?)
		ON CONFLICT(thread_id) DO UPDATE SET rev = excluded.rev, text = excluded.text, voice = excluded.voice, heard = excluded.heard,
			attachments = excluded.attachments, edit_ref = excluded.edit_ref, edit_was = excluded.edit_was, edit_stash = excluded.edit_stash,
			edit_note = excluded.edit_note, edit_attachments = excluded.edit_attachments, updated_at = excluded.updated_at,
			adopted = thread_draft.adopted || excluded.adopted, began_over = excluded.began_over, began_run = excluded.began_run,
			joined = thread_draft.joined || excluded.joined
		WHERE excluded.rev > thread_draft.rev]],
		{ thread, rev, text_of(record.text), if record.voice then 1 else 0, text_of(record.heard), lines_of(record.attachments),
			text_of(ed.ref), text_of(ed.was), text_of(ed.stash), text_of(ed.note), lines_of(ed.attachments), clock.wall_ms(),
			if source then source .. "\n" else "", tonumber(record.began_over) or -1, text_of(record.began_run), joined })
	if ok and (tonumber(n) or 0) > 0 then
		return true
	end
	if not ok and facts.ready() then
		host.event("client.error", "could not keep the draft: " .. tostring(n), {})
	end
	return false
end

-- Whether a message is written; nil when that could not be read.
local function written(id: string): boolean?
	local rows = facts.query("SELECT 1 AS there FROM owner_message WHERE id = ?", { id })
	if not rows then
		return nil
	end
	return rows[1] ~= nil
end
M.written = written

-- What became of an insert: true (written), false (not written), or nil when
-- it cannot be known now. The statement may have committed and the host then
-- failed, so the row is asked for, not the host's answer.
local function outcome(id: string, ok: boolean, n: any): boolean?
	if ok then
		return (tonumber(n) or 0) > 0
	end
	host.event("client.error", "could not keep the owner's message: " .. tostring(n), { key = id })
	return written(id)
end

-- Whether the device's speaker was on as the words were written, as the
-- row keeps it: 1 on, 0 off, -1 for NULLIF to make NULL when it is not
-- known (a bound nil would end the parameter list). The service tells the
-- agent when it was off, which the agent cannot see on the screen.
local function speaker_fact(speaker: boolean?): number
	if speaker == nil then
		return -1
	end
	return if speaker then 1 else 0
end

-- Sends the owner's words as the message id: the row is written whatever
-- state the draft is in, because the owner pressed Send and the row is the
-- message (🎯T1540: a check that refused before the row left nothing to
-- show and nothing to deliver once). rev is the revision of the
-- conversation's draft the words are, or -1 when the box was not yet known
-- to be that draft: the message names the revision only when the draft row
-- is still at it and no other message names it, and that is what spends it.
-- A message that names none spends a draft that holds its very words and
-- was last written before it (M.draft). pictures are the box's images (the
-- draft's, when it is the draft). about is the card selected as it is
-- written ({id, name}), or nil: the message is about it, and the row says so
-- for as long as the message is sent (the agent cannot see the screen).
-- began: where the transcript stood when the owner began it ({over, run}),
-- or nil. Writing the same id twice writes one row.
function M.send(id: string, thread: string, rev: number, words: string, spoken: boolean, about: any?, speaker: boolean?, pictures: any?, began: any?, binding: string?): boolean?
	local about_id = if type(about) == "table" then text_of(about.id) else ""
	local about_name = if type(about) == "table" then text_of(about.name) else ""
	local over = if type(began) == "table" then tonumber(began.over) else nil
	local run = if type(began) == "table" then text_of(began.run) else ""
	-- (With no revision the statement does not so much as read the draft's
	-- table: nothing about the draft can stop the message being written.)
	local revision = if (tonumber(rev) or -1) >= 0 then [[(SELECT d.rev FROM thread_draft AS d WHERE d.thread_id = ?2 AND d.rev = ?6
				AND NOT EXISTS (SELECT 1 FROM owner_message AS m WHERE m.thread_id = d.thread_id AND m.draft_rev = d.rev))]]
		else "NULLIF(?6, ?6)"
	local ok, n = facts.exec([[INSERT INTO owner_message (id, thread_id, text, spoken, written_at, draft_rev, pictures, about, about_name, voice_reply, speaker, began_over, began_run, binding)
		VALUES (?1, ?2, ?3, ?4, ?5, ]] .. revision .. [[,
			?7, ?8, ?9, CASE WHEN ?4 = 1 OR ?10 = 1 THEN '' END, NULLIF(?10, -1), NULLIF(?11, -1), ?12, ?13)
		ON CONFLICT(id) DO NOTHING]],
		{ id, thread, words, if spoken then 1 else 0, facts.now_ms(), tonumber(rev) or -1, lines_of(pictures), about_id, about_name,
			speaker_fact(speaker), over or -1, run, binding or "" })
	return outcome(id, ok, n)
end

-- Sends a refused message again, as a message of its own that names the one
-- it takes the place of. One takes its place, however often it is asked for.
-- from is the refused one as M.sent gave it: this device may no longer have
-- its row, or never had.
function M.resend(id: string, thread: string, words: string, spoken: boolean, refused: string, speaker: boolean?, from: any?, binding: string?): boolean?
	local old = if type(from) == "table" then from else {}
	-- It is about what the refused one was about, however the screen is now.
	-- The speaker is as it is now: the owner is sending it again now.
	local ok, n = facts.exec([[INSERT INTO owner_message (id, thread_id, text, spoken, written_at, resends, pictures, about, about_name, voice_reply, speaker, binding)
		SELECT ?, ?, ?, ?, ?, ?, ifnull((SELECT pictures FROM owner_message WHERE id = ?), ?),
			ifnull((SELECT about FROM owner_message WHERE id = ?), ?), ifnull((SELECT about_name FROM owner_message WHERE id = ?), ?), CASE WHEN ?4 = 1 OR ?13 = 1 THEN '' END, NULLIF(?13, -1), ?15
		WHERE NOT EXISTS (SELECT 1 FROM owner_message WHERE resends = ?14)]],
		{ id, thread, words, if spoken then 1 else 0, facts.now_ms(), refused, refused, lines_of(old.pictures), refused, text_of(old.about),
			refused, text_of(old.about_name), speaker_fact(speaker), refused, binding or "" })
	return outcome(id, ok, n)
end

-- Sends the owner's answer to a topic's question, as the message id. The
-- draft is not touched. The service takes one answer to a question, however
-- many times or on however many pads it is given. An answer is always to a
-- card: with no topic id nothing is written (the agent reads the card's name
-- and id in what the service sends, and a reply with neither is the one
-- thing it cannot place).
function M.answer(id: string, thread: string, topic: any, words: string, speaker: boolean?): boolean?
	if type(topic) ~= "table" or type(topic.id) ~= "string" or topic.id == "" then
		host.event("client.error", "an option reply without its topic was not sent", { key = id })
		return false
	end
	local ok, n = facts.exec([[INSERT INTO owner_message (id, thread_id, text, written_at, topic_id, ask_hash, option, speaker)
		VALUES (?, ?, ?, ?, ?, ?, ?, NULLIF(?, -1))]],
		{ id, thread, words, facts.now_ms(), text_of(topic.id), text_of(topic.ask_hash), text_of(topic.option), speaker_fact(speaker) })
	return outcome(id, ok, n)
end

-- A conversation's newest messages from this device, oldest first, as last
-- read: {pk, id, text, spoken, written_at, pictures, replaced, landed_at,
-- message_id, refused, problem}. With them, the owner's words the service
-- holds and this device does not (its `owner_words`: written here before it
-- was wiped, or on another device), {elsewhere = true}. An answer to a topic is not among them: its
-- card says what became of it (topics.luau, answer_status), and sending it
-- again is the card's to offer. Both times are Unix milliseconds.
local sent: { any } = {}
local sent_for: string? = nil

local function unsettled(m: any): boolean
	return m.message_id == "" and m.refused == ""
end

-- The service's owner_words as last read, and what to know a change by.
local held_rows: { any } = {}
local held_key = ""

-- Reads them again. Whether they changed. (A service from before them has
-- none.)
local function read_held(): boolean
	local ok, rows = pcall(host.chat_query, "SELECT pk, id, thread_id, text, spoken, written_at, pictures, about, about_name, replaced, t3_message_id, landed_at, refused, problem FROM owner_words ORDER BY pk", {})
	if not ok or type(rows) ~= "table" then
		rows = {}
	end
	local parts: { string } = {}
	for _, r in rows do
		table.insert(parts, table.concat({ tostring(r.id), tostring(r.replaced), text_of(r.t3_message_id), text_of(r.refused), text_of(r.problem) }, "\1"))
	end
	local key = table.concat(parts, "\2")
	local changed = key ~= held_key
	held_rows, held_key = rows, key
	return changed
end

-- Each message's latest Check status tap (this device's message_check row)
-- and the service's answer to it (message_checked), by the message's name.
local checks: { [string]: any } = {}
local checks_key = ""

-- Reads them again. Whether they changed. (A service from before them
-- answers none.)
local function read_checks(): boolean
	local by: { [string]: any } = {}
	local parts: { string } = {}
	for _, r in facts.query("SELECT owner_message, asked_at FROM message_check ORDER BY pk", {}) or {} do
		by[tostring(r.owner_message)] = { asked = tonumber(r.asked_at) or 0, answered = 0, reason = "" }
		table.insert(parts, tostring(r.owner_message) .. " " .. tostring(r.asked_at))
	end
	local ok, rows = pcall(host.chat_query, "SELECT owner_message, asked_at, reason FROM message_checked ORDER BY pk", {})
	if ok and type(rows) == "table" then
		for _, r in rows do
			local c = by[tostring(r.owner_message)]
			if c then
				c.answered, c.reason = tonumber(r.asked_at) or 0, text_of(r.reason)
				table.insert(parts, tostring(r.owner_message) .. " " .. tostring(r.asked_at) .. " " .. c.reason)
			end
		end
	end
	local key = table.concat(parts, "\2")
	local changed = key ~= checks_key
	checks, checks_key = by, key
	return changed
end

-- The latest Check status of a message, or nil: { asked, answered, reason }.
function M.check_of(id: any): any?
	return checks[id]
end

-- The owner tapped Check status on a message: a row the service answers.
function M.check(id: string, at: number): boolean
	local ok = facts.exec([[INSERT INTO message_check (owner_message, asked_at) VALUES (?, ?)
		ON CONFLICT(owner_message) DO UPDATE SET asked_at = excluded.asked_at]], { id, at })
	read_checks()
	return ok
end

-- Puts them among this device's own, by when they were written.
local function add_held(list: { any }, thread: string)
	local own: { [string]: any } = {}
	for _, m in list do
		own[m.id] = m
	end
	for _, r in held_rows do
		local mine = own[r.id]
		if mine then
			-- The service holds these words: the Mac has them, whatever T3 does.
			mine.taken = true
			mine.replaced = mine.replaced or tonumber(r.replaced) == 1
			if text_of(r.t3_message_id) ~= "" or (mine.message_id == "" and text_of(r.refused) ~= "") then
				mine.message_id, mine.refused, mine.problem = text_of(r.t3_message_id), text_of(r.refused), text_of(r.problem)
				mine.landed_at = tonumber(r.landed_at) or 0
			end
		elseif r.thread_id == thread then
			local m = {
				pk = 0, elsewhere = true, taken = true,
				id = tostring(r.id),
				text = text_of(r.text),
				spoken = tonumber(r.spoken) == 1,
				written_at = tonumber(r.written_at) or 0,
				pictures = list_of(r.pictures),
				about = r.about, about_name = r.about_name,
				replaced = tonumber(r.replaced) == 1,
				message_id = text_of(r.t3_message_id),
				landed_at = tonumber(r.landed_at) or 0,
				refused = text_of(r.refused),
				problem = text_of(r.problem),
			}
			local at = #list + 1
			while at > 1 and list[at - 1].written_at > m.written_at do
				at -= 1
			end
			table.insert(list, at, m)
		end
	end
end

-- Reads what the service says of the messages it has not settled. Whether
-- anything changed.
local function read_landings(): boolean
	local from: number? = nil
	for _, m in sent do
		if unsettled(m) and not m.elsewhere then
			from = math.min(from or m.pk, m.pk)
		end
	end
	if not from then
		return false
	end
	local ok, rows = pcall(host.chat_query, "SELECT owner_message, t3_message_id, landed_at, refused, problem FROM landing WHERE pk >= ?", { from })
	if not ok or type(rows) ~= "table" then
		return false
	end
	local by: { [string]: any } = {}
	for _, r in rows do
		by[tostring(r.owner_message)] = r
	end
	local changed = false
	for _, m in sent do
		local r = by[m.id]
		if r and unsettled(m) and not m.elsewhere then
			local message_id, refused, why = text_of(r.t3_message_id), text_of(r.refused), text_of(r.problem)
			changed = changed or message_id ~= m.message_id or refused ~= m.refused or why ~= m.problem or not m.taken
			-- A landing of any kind is the service's own row about it.
			m.message_id, m.refused, m.problem, m.taken = message_id, refused, why, true
			m.landed_at = tonumber(r.landed_at) or 0
		end
	end
	return changed
end

-- An edit of a message still queued changes that message itself, and lands as
-- it (its landing names the id it revised): the message's words are then the
-- edit's, before any row of the thread shows them. Whether anything changed.
local function read_edits(): boolean
	local by: { [string]: any } = {}
	for _, m in sent do
		if m.message_id ~= "" then
			by[m.message_id] = m
		end
	end
	local rows = facts.query("SELECT id, revises, text FROM owner_message WHERE thread_id = ? AND revises != '' AND withdrawn = 0 ORDER BY pk", { sent_for })
	local changed = false
	for _, r in rows or {} do
		local m = by[tostring(r.revises)]
		if not m or m.text == text_of(r.text) then
			continue
		end
		local ok, landed = pcall(host.chat_query, "SELECT t3_message_id FROM landing WHERE owner_message = ?", { tostring(r.id) })
		if ok and type(landed) == "table" and landed[1] and landed[1].t3_message_id == r.revises then
			m.text, changed = text_of(r.text), true
		end
	end
	return changed
end

-- Reads a conversation's messages from the rows again. False when they could
-- not be read: what was read before stands.
function M.load(thread: string): boolean
	local rows = facts.query("SELECT pk, id, text, spoken, written_at, resends, pictures, about, about_name FROM owner_message WHERE thread_id = ? AND topic_id = '' AND revises = '' AND withdrawn = 0 ORDER BY pk DESC LIMIT " .. NEWEST, { thread })
	if not rows then
		return false
	end
	local list: { any } = {}
	local replaced: { [string]: boolean } = {}
	for _, r in rows do
		if text_of(r.resends) ~= "" then
			replaced[r.resends] = true
		end
		table.insert(list, 1, {
			pk = tonumber(r.pk) or 0,
			id = tostring(r.id),
			text = text_of(r.text),
			spoken = tonumber(r.spoken) == 1,
			written_at = tonumber(r.written_at) or 0,
			pictures = list_of(r.pictures),
			about = text_of(r.about), about_name = text_of(r.about_name),
			message_id = "",
			refused = "",
			problem = "",
			landed_at = 0,
			taken = false,
		})
	end
	for _, m in list do
		m.replaced = replaced[m.id] == true
	end
	read_held()
	read_checks()
	add_held(list, thread)
	for _, m in list do
		m.replaced = m.replaced or replaced[m.id] == true
	end
	sent, sent_for = list, thread
	read_landings()
	read_edits()
	return true
end

-- What the service has said since. Whether anything changed.
function M.refresh(): boolean
	if read_checks() and sent_for then
		M.load(sent_for)
		return true
	end
	if read_held() and sent_for then
		-- (Which words there are may have changed, so all are asked.)
		M.load(sent_for)
		return true
	end
	local landed = read_landings()
	return read_edits() or landed
end

-- The messages as last read, when they are this conversation's.
function M.sent(thread: any): { any }
	return if sent_for == thread then sent else {}
end

-- What the service writes as a landing's refusal when it cannot tell
-- whether T3 took the message (internal/service: unconfirmedMessage,
-- unconfirmedPicture). That is not a refusal: the thread may have it, so it
-- is never offered to be sent again on the pad's say-so.
local UNKNOWN: { [string]: boolean } = {
	["Couldn't confirm this message arrived. Check the conversation before sending again."] = true,
	["Couldn't confirm this picture arrived. Check the conversation before sending again."] = true,
}

-- Where a message is, as the rows say (docs/sqlpipe-model.md, "Sending"):
-- "here", written on this device and no row of the service's names it yet
-- (the Mac has not received it); "taken", the service holds it and T3 has
-- not yet put it in the thread; "landed", T3 accepted it; "unknown", the
-- service could not tell whether T3 took it; "refused", not sent, with why.
-- Only rows decide it, never a clock or a connection.
function M.delivery(m: any): string
	if m.message_id ~= "" then
		return "landed"
	elseif UNKNOWN[m.refused] then
		return "unknown"
	elseif m.refused ~= "" then
		return "refused"
	elseif m.taken then
		return "taken"
	end
	return "here"
end

-- A message of this conversation with these very words and pictures that
-- has not reached the thread and was not refused or replaced (or whose
-- outcome is unknown), or nil: a second Send of the same words while one is
-- still on its way is first shown that one (🎯T1540). Read from the rows,
-- not from what was last loaded.
function M.on_its_way_same(thread: string, words: string, pictures: any?): any?
	if not M.load(thread) then
		return nil
	end
	local want = lines_of(pictures)
	for i = #sent, 1, -1 do
		local m = sent[i]
		if m.text == words and lines_of(m.pictures) == want and not m.replaced
			and (M.delivery(m) == "here" or M.delivery(m) == "taken" or M.delivery(m) == "unknown") then
			return m
		end
	end
	return nil
end

-- The oldest message still on its way, or nil.
function M.on_its_way(): any?
	for _, m in sent do
		if unsettled(m) and not m.replaced and not m.elsewhere then
			return m
		end
	end
	return nil
end

-- Forgets what was read: the next load asks the rows.
function M.forget()
	sent, sent_for = {}, nil
end

-- One statement keeps both the words and their source. If the app stops
-- before the old draft or journal is cleared, even a later edit or send
-- cannot make that source new again. An unnamed draft may have been taken
-- up by a different conversation before the interruption.
function M.give_back(thread: string, record: any): boolean
	if record.text == "" and not record.attachments and not record.editing then
		return true
	end
	local source: string? = nil
	if record.rev ~= nil then
		source = "draft:" .. tostring(record.rev)
	elseif text_of(record.id) ~= "" then
		-- Escape the line separator, even for a journal from an old host.
		source = "message:" .. record.id:gsub("%%", "%%%%"):gsub("\n", "%%0A")
	end
	if source then
		local rows = facts.query("SELECT adopted FROM thread_draft WHERE adopted != ''", {})
		if not rows then
			return false
		end
		for _, row in rows do
			if table.find(string.split(row.adopted, "\n"), source) then
				return true
			end
		end
	end
	local have = M.draft(thread)
	if not have then
		return false
	end
	if have.sent or (have.text == "" and not have.attachments and not have.editing) then
		return M.keep(thread, have.rev + 1, record, source)
	end
	if record.text ~= "" then
		have.text ..= (if have.text == "" then "" else "\n") .. record.text
	end
	return M.keep(thread, have.rev + 1, have, source)
end

-- A send spends the old draft only in the conversation where it was made.
local function recover(thread: string, record: any): boolean
	if not record then
		return true
	end
	local of = text_of(record.thread)
	local target = if of == "" then thread else of
	record.text = text_of(record.text)
	if record.text == "" and not record.attachments and not record.editing then
		return true
	end
	local sent = facts.query("SELECT 1 FROM owner_message WHERE thread_id = ? AND draft_no > ? LIMIT 1", { target, tonumber(record.drafts) or 0 })
	if not sent then
		return false
	end
	record.rev = tonumber(record.rev) or 0
	record.voice = of == "" or record.voice
	return sent[1] ~= nil or M.give_back(target, record)
end

-- Home saved a snapshot. Subsequent typing replaced the one live draft,
-- even in a different conversation. Only a newer draft in the SAME box
-- supersedes the saved one. An unnamed draft follows the current chat.
function M.adopt(thread: string, saved: any, pref: any): (boolean, boolean)
	local rows = facts.query([[SELECT thread_id, rev, drafts, text, voice, heard, attachments, edit_ref, edit_was, edit_stash, edit_note, edit_attachments
		FROM draft WHERE pk = 1]], {})
	if not rows then
		return false, false
	end
	local r = rows[1]
	local live = pref -- before the draft table, used only in the absence of a row
	if r then
		local ref = text_of(r.edit_ref)
		live = {
			thread = r.thread_id, rev = r.rev, drafts = r.drafts,
			text = text_of(r.text), voice = tonumber(r.voice) == 1,
			heard = text_of(r.heard), attachments = list_of(r.attachments),
			editing = if ref ~= "" then { ref = ref, was = r.edit_was, stash = r.edit_stash, note = r.edit_note, attachments = list_of(r.edit_attachments) } else nil,
		}
	end
	if saved and live and (saved.thread == live.thread or text_of(saved.thread) == "" or text_of(live.thread) == "") then
		if (tonumber(saved.rev) or 0) > (tonumber(live.rev) or 0) then
			live = nil
		else
			saved = nil
		end
	end
	if not recover(thread, saved) or not recover(thread, live) then
		return false, true
	end
	if not r then
		return true, saved ~= nil or live ~= nil
	end
	if text_of(r.text) == "" and text_of(r.attachments) == "" and text_of(r.edit_ref) == "" then
		return true, true
	end
	local ok, n = facts.exec([[UPDATE draft SET text = '', voice = 0, heard = '', attachments = '', edit_key = '', edit_ref = '', edit_was = '', edit_stash = '',
		edit_note = '', edit_attachments = '', rev = rev + 1 WHERE pk = 1 AND rev = ?]], { r.rev })
	return ok and n == 1, true
end

-- Pictures on their way to the service (the attaching table). A picture is
-- part of what the owner is writing from the moment it is accepted: its row
-- says so, for its own conversation, and names the device's request row that
-- holds its bytes. Both are written before the pick is answered, so nothing
-- accepted exists only in this app's memory: an update, a restart, a dead link
-- or another conversation on the screen loses none of it. A picture that
-- cannot be kept that way now is refused, and the owner is told, before it is
-- accepted (M.attach). What became of it is read from the service's answer
-- (ack), and what is shown is read from these rows (chat.luau, take_up).
--
-- The bytes are not yet a fact keyed by what they are (sqlpipe's large
-- values, its 🎯T164): they go as a request, and no more of them at once than
-- one sync carries.
local UPLOAD = "/v1/thread/attachment"
-- The most base64 on its way at once: one sync carries it all (the service
-- takes 20 MiB, and one picture is at most 13.4).
local ROOM = 14 * 1024 * 1024
-- A copy of a picture's bytes for as long as this app runs, only to ask
-- again with when the service refused it. Never the only copy of a picture
-- that is on its way: that is its request row.
local bytes: { [string]: string } = {}

local function ids_of(text: any): { [string]: boolean }
	local out: { [string]: boolean } = {}
	for id in string.gmatch(text_of(text), "[^\n]+") do
		out[id] = true
	end
	return out
end

-- The picture rows, each with whether its conversation's draft has taken it
-- (joined, M.keep). nil when they cannot be read now, which is never "none".
local function rows_attaching(): { any }?
	if facts.unsupported() then
		return {}
	end
	local rows = facts.query("SELECT id, thread_id, request, size, handle, problem, gone, at FROM attaching ORDER BY pk", {})
	if not rows then
		return nil
	end
	if #rows == 0 then
		return rows
	end
	local drafts = facts.query("SELECT thread_id, joined FROM thread_draft WHERE joined <> ''", {})
	if not drafts then
		return nil
	end
	local taken: { [string]: { [string]: boolean } } = {}
	for _, d in drafts do
		taken[d.thread_id] = ids_of(d.joined)
	end
	for _, r in rows do
		local of = taken[r.thread_id]
		r.joined = of ~= nil and of[r.id] == true
	end
	return rows
end

local writing: { [string]: { thread: string, size: number, fresh: boolean } } = {}
local retrying: { [string]: boolean } = {}

-- Whether a request is one whose answer a picture still waits for.
function M.awaits(request: string): boolean
	if writing[request] then return true end
	local rows = facts.query("SELECT 1 AS there FROM attaching WHERE request = ? AND handle = '' AND problem = ''", { request })
	-- (Unreadable is not "no": its answer would be thrown away.)
	return rows == nil and not facts.unsupported() or rows ~= nil and rows[1] ~= nil
end

exchange.awaits = M.awaits

-- Requests still on the local writer have no attaching row, but already
-- take room and must hold a send in their conversation.
function M.writing(thread: string?, fresh: boolean?): number
	local count = 0
	for _, item in writing do
		if (thread == nil or item.thread == thread) and (not fresh or item.fresh) then count += 1 end
	end
	return count
end

-- Writes the request that carries a picture's bytes: its name, or nil and
-- why not ("room": more is on its way than one sync carries; "storage").
local function carry(thread: string, data: string, rows: { any }, fresh: boolean, done: (string?, string?) -> ())
	local used = 0
	for _, r in rows do
		if r.request ~= "" and r.handle == "" and r.problem == "" then
			used += tonumber(r.size) or 0
		end
	end
	for _, item in writing do used += item.size end
	if used > 0 and used + #data > ROOM then
		done(nil, "room")
		return
	end
	local request = host.request_id()
	writing[request] = { thread = thread, size = #data, fresh = fresh }
	exchange.keep(request, "POST", UPLOAD, { data = data, thread = thread }, function(kept)
		writing[request] = nil
		if kept then done(request, nil) else done(nil, "storage") end
	end)
end

-- An error can come back after the statement committed. Keep its request
-- unless the row can be read and does not name it.
local function attachment_outcome(id: string, request: string, ok: boolean, n: any): boolean
	if ok then
		if (tonumber(n) or 0) > 0 then return true end
		exchange.drop(request)
		return false
	end
	local rows = facts.query("SELECT request FROM attaching WHERE id = ?", { id })
	if rows and rows[1] and rows[1].request == request then
		return true
	end
	if rows then
		exchange.drop(request)
	end
	return false
end

-- Puts a picture on a conversation's message: its name, or nil and why it was
-- not accepted ("room", "storage"). Accepted means kept: its bytes are in
-- their request row and its row names that request. A request written whose
-- row then could not be is taken back; one left behind by a cut is answered
-- to nobody, and the service lets a picture no message names expire.
function M.attach(thread: string, data: string, done: (string?, string?) -> ())
	local rows = rows_attaching()
	if not rows then
		done(nil, "storage")
		return
	end
	local id = host.request_id()
	carry(thread, data, rows, true, function(request, why)
		if not request then done(nil, why) return end
		local ok, n = facts.exec("INSERT INTO attaching (id, thread_id, request, size, at) VALUES (?, ?, ?, ?, ?)", { id, thread, request, #data, clock.wall_ms() })
		if not attachment_outcome(id, request, ok, n) then done(nil, "storage") return end
		bytes[id] = data
		done(id, nil)
	end)
end

-- The picture's row goes: its draft has taken it (joined), or it is let go.
-- False while the row is still there; whoever reads the rows asks again.
function M.attached(id: string): boolean
	local ok = facts.exec("DELETE FROM attaching WHERE id = ?", { id })
	if ok then
		bytes[id] = nil
	end
	return ok
end

-- The owner removed a ready picture. Keep that fact until the draft and
-- the replica both stop showing it, which can happen after a restart.
function M.removed(thread: string, request: string, handle: string): boolean
	local ok, n = facts.exec([[INSERT INTO attaching (id, thread_id, request, size, handle, gone, at)
		VALUES (?, ?, ?, 0, ?, 1, ?)]], { request, thread, request, handle, clock.wall_ms() })
	if ok then return (tonumber(n) or 0) > 0 end
	local rows = facts.query("SELECT id FROM attaching WHERE id = ?", { request })
	return rows ~= nil and rows[1] ~= nil
end

-- A reattachment can spend a removal just as a draft spends an upload.
-- Join those IDs in the draft write before deleting their rows, so an app
-- killed after keeping the draft cannot apply the old removal on restart.
function M.removals_put_back(thread: string, pictures: { [string]: any }): { string }?
	local rows = facts.query("SELECT id, handle, at FROM attaching WHERE thread_id = ? AND size = 0 AND gone = 1", { thread })
	if not rows then return nil end
	local ids: { string } = {}
	for _, row in rows do
		local at = pictures[row.handle]
		if at == true or (type(at) == "number" and row.at < at) then
			table.insert(ids, row.id)
		end
	end
	return ids
end

-- The owner takes a picture off the message before its draft has it. One the
-- service refused goes at once. One that has gone out is marked, and let go
-- when its answer is here, so that the service lets go of it too. False when
-- that could not be written: it is still on the message.
function M.unattach(id: string): boolean
	if not facts.exec("UPDATE attaching SET gone = 1 WHERE id = ?", { id }) then
		return false
	end
	bytes[id] = nil
	-- (Not removed now: its row says gone, and goes at the next read.)
	facts.exec("DELETE FROM attaching WHERE id = ? AND problem <> ''", { id })
	return true
end

-- Whether this run of the app still has a picture's bytes to ask again with.
function M.held(id: string): boolean
	return bytes[id] ~= nil
end

-- Asks again for a picture the service did not take. False and why: "lost"
-- (its bytes went with an earlier run of the app), "room", "storage".
function M.reattach(id: string, done: (boolean, string?) -> ())
	if retrying[id] then return end
	local data = bytes[id]
	if not data then
		done(false, "lost")
		return
	end
	local rows = rows_attaching()
	if not rows then
		done(false, "storage")
		return
	end
	local row: any = nil
	for _, r in rows do
		if r.id == id and r.problem ~= "" and tonumber(r.gone) ~= 1 then
			row = r
		end
	end
	if not row then
		done(true, nil)
		return
	end
	retrying[id] = true
	carry(row.thread_id, data, rows, false, function(request, why)
		retrying[id] = nil
		if not request then done(false, why) return end
		local ok, n = facts.exec("UPDATE attaching SET request = ?, problem = '' WHERE id = ? AND problem <> '' AND gone = 0", { request, id })
		if not attachment_outcome(id, request, ok, n) then done(false, "storage") return end
		done(true, nil)
	end)
end

-- The pictures on their way, oldest first, each as the service's answers leave
-- it: {id, thread_id, handle, problem, gone, joined, lost}, or nil when the
-- rows cannot be read now (what was known of them stands). why puts a refusal
-- in the owner's words. An answer is a row's only once the row has it written.
-- lost: no request carries it and nothing answered it (a row an interrupted
-- bundle left).
function M.attaching(why: (status: number, result: any) -> string): { any }?
	local rows = rows_attaching()
	if not rows or #rows == 0 then
		return rows
	end
	local ok, acks = pcall(host.chat_query, "SELECT id, status, result FROM ack ORDER BY pk", {})
	local answers: { [string]: any } = {}
	for _, a in (if ok and type(acks) == "table" then acks else {}) do
		answers[a.id] = a
	end
	local live: { [string]: boolean } = {}
	for _, r in rows do
		live[r.thread_id] = live[r.thread_id] or r.joined
		local a = answers[r.request]
		r.removed = tonumber(r.size) == 0 and tonumber(r.gone) == 1
		if a and r.handle == "" and r.problem == "" then
			local result = require("json").decode(a.result)
			local status = tonumber(a.status) or 500
			local handle, problem = "", ""
			if status < 300 and type(result) == "table" and type(result.handle) == "string" then
				handle = result.handle
			else
				problem = why(status, result)
			end
			-- (The answer is this row's before the request that brought it goes.
			-- Not written: the answer stays where it is, and is read again.)
			if facts.exec("UPDATE attaching SET handle = ?, problem = ? WHERE id = ?", { handle, problem, r.id }) then
				r.handle, r.problem = handle, problem
				exchange.drop(r.request)
			end
		end
		r.gone = tonumber(r.gone) == 1
		r.lost = r.request == "" and r.handle == "" and r.problem == ""
	end
	return rows
end

-- A conversation's pending picture IDs and its removed handles. Nil when
-- the rows cannot be read now. Reads only.
function M.on_way(thread: string): ({ string }?, { string }?)
	local rows = rows_attaching()
	if not rows then
		return nil
	end
	local out: { string } = {}
	local removed: { string } = {}
	for _, r in rows do
		if r.thread_id == thread and not r.joined then
			if tonumber(r.gone) ~= 1 then
				table.insert(out, r.id)
			elseif tonumber(r.size) == 0 then
				table.insert(removed, r.handle)
			end
		end
	end
	return out, removed
end

-- A draft's list of the pictures it took holds only ones whose rows are
-- still there: once they have all gone, so does the list.
function M.tidy_joined()
	local drafts = facts.query("SELECT thread_id, joined FROM thread_draft WHERE joined <> ''", {})
	local rows = if drafts and #drafts > 0 then facts.query("SELECT id FROM attaching", {}) else nil
	if not drafts or not rows then
		return
	end
	local there: { [string]: boolean } = {}
	for _, r in rows do
		there[r.id] = true
	end
	for _, d in drafts do
		local any = false
		for id in ids_of(d.joined) do
			any = any or there[id] == true
		end
		if not any then
			facts.exec("UPDATE thread_draft SET joined = '' WHERE thread_id = ? AND joined = ?", { d.thread_id, d.joined })
		end
	end
end

return M
