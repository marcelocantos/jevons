--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- A command the pad takes itself is still a conversation (the owner,
-- 2026-12-22: "This is home" saved a place and the message simply
-- vanished; "as far as the user's concerned, it's just a conversation ...
-- I want to be able to see that what I said was recorded, and that
-- something somewhere responded to me to acknowledge that it got what I
-- said and it did what I asked"). So the words stay in the transcript as
-- the owner's message, and a short reply from Jevons sits under it, on
-- every device, spoken like any reply when replies are spoken. Neither goes
-- to T3: the agent never hears them.
--
-- The pad writes one row (command_note, facts.luau); the service shares it
-- with every device (commandnotes.go) and transcript.luau shows it among
-- the thread's messages by `position`: the newest message's, and a
-- fraction after it. The reply is whatever the command said it did: the
-- first of what it set with M.reply, else what it put in a toast, else
-- `fallback`. Where the outcome comes later (a place waits for a fix), the
-- reply is revised when it is known.

local clock = require("clock")
local facts = require("facts")
local S = require("state")

local M = {}

-- The room between two notes' positions, and between a note's words and its
-- reply, inside the whole number between two of the thread's messages.
local STEP = 0.0002
local REPLY_AFTER = 0.0001
-- How long a note stays in the table: the service keeps it as long.
local KEPT_MS = 7 * 24 * 60 * 60 * 1000

local explicit: string? = nil
-- A command that will know its outcome later asks for its note's id.
local wanting: ((string?) -> ())? = nil
-- What the toasts of the command in hand said.
local toasts: { string } = {}
-- Told after a note is written, so the chat shows it now.
local after_note: (() -> ())? = nil

function M.on_note(f: () -> ())
	after_note = f
end

-- The reply the command in hand gives, whatever it showed in a toast.
function M.reply(text: string)
	explicit = text
end

-- `f` is given the id of this command's note, to revise its reply with
-- M.revise when the outcome is known (nil when no note could be written).
function M.wants_id(f: (string?) -> ())
	wanting = f
end

local function chat_rows(sql: string, args: { any }): { any }
	local h: any = host
	if type(h.chat_query) ~= "function" then
		return {}
	end
	local ok, rows = pcall(h.chat_query, sql, args)
	return if ok and type(rows) == "table" then rows else {}
end

-- The highest position among the thread's messages the transcript has read.
local function anchor(): number
	local c = S.chat
	if c and c.q and type(c.q.top) == "number" then
		return math.floor(c.q.top)
	end
	local top = 0
	if c and type(c.messages) == "table" then
		for _, m in c.messages do
			if type(m.position) == "number" and m.position > top then
				top = math.floor(m.position)
			end
		end
	end
	return top
end

local function rfc3339(ms: number): string
	return os.date("!%Y-%m-%dT%H:%M:%S", math.floor(ms / 1000)) .. string.format(".%03dZ", ms % 1000)
end

-- Every note of a thread, by id, from this device and from the service's
-- copy (which has the other devices'): the service's wins, as it is the
-- later word. Oldest position first.
function M.notes(thread: string): { any }
	local by_id: { [string]: any } = {}
	local mine = facts.query("SELECT id, said, reply, at, position, updated FROM command_note WHERE thread_id = ?", { thread })
	for _, r in mine or {} do
		by_id[r.id] = r
	end
	for _, r in chat_rows("SELECT id, said, reply, at, position, updated FROM command_note_shared WHERE thread_id = ?", { thread }) do
		local have = by_id[r.id]
		if have == nil or (tonumber(r.updated) or 0) >= (tonumber(have.updated) or 0) then
			by_id[r.id] = r
		end
	end
	local out: { any } = {}
	for _, r in by_id do
		table.insert(out, r)
	end
	table.sort(out, function(a: any, b: any)
		return (tonumber(a.position) or 0) < (tonumber(b.position) or 0)
	end)
	return out
end

-- What the notes of this thread are now, to tell a change from none.
function M.stamp(thread: string): string
	local mine = facts.query("SELECT count(*) AS n, coalesce(max(updated), 0) AS u FROM command_note WHERE thread_id = ?", { thread })
	local theirs = chat_rows("SELECT count(*) AS n, coalesce(max(updated), 0) AS u FROM command_note_shared WHERE thread_id = ?", { thread })
	local a, b = mine and mine[1], theirs[1]
	return tostring(a and a.n or 0) .. "/" .. tostring(a and a.u or 0) .. "/" .. tostring(b and b.n or 0) .. "/" .. tostring(b and b.u or 0)
end

-- The notes as the transcript's two kinds of message: the owner's words and
-- Jevons's reply, each with the run named for the note (so a reply is its
-- own answer and never another run's).
function M.messages(thread: string): { any }
	local out: { any } = {}
	for _, n in M.notes(thread) do
		local at = rfc3339(tonumber(n.at) or 0)
		local pos = tonumber(n.position) or 0
		-- A line Jevons says of its own accord (M.say) has no words of the
		-- owner's before it.
		if n.said ~= "" then
			table.insert(out, {
				id = "cmd:" .. n.id,
				from = "owner",
				position = pos,
				at = at,
				run = "cmd:" .. n.id,
				text = n.said,
				truncated = false, live = false, edited = false,
				command = true,
			})
		end
		table.insert(out, {
			id = "cmd:" .. n.id .. ":reply",
			from = "agent",
			position = pos + REPLY_AFTER,
			at = at,
			run = "cmd:" .. n.id,
			text = n.reply,
			truncated = false, live = false, edited = false,
			command = true,
		})
	end
	return out
end

local counter = 0

-- Writes the words and the reply as a note. Returns its id, or nil when
-- there is no thread to put it in or the facts cannot be written (the
-- command still did what it did, and its toast stands).
local function write(said: string, reply: string): string?
	local c = S.chat
	local thread = c and c.thread_id
	if type(thread) ~= "string" or thread == "" or not facts.ready() then
		return nil
	end
	local at = clock.wall_ms()
	counter += 1
	local id = tostring(at) .. "-" .. tostring(counter) .. "-" .. string.format("%04x", math.random(0, 65535))
	local base = anchor()
	-- After every note already at this place, mine or another device's.
	local after = base
	for _, n in M.notes(thread) do
		local p = tonumber(n.position) or 0
		if p >= base and p < base + 1 and p > after then
			after = p
		end
	end
	local ok = facts.exec(
		"INSERT INTO command_note (id, thread_id, said, reply, at, position, updated) VALUES (?, ?, ?, ?, ?, ?, ?)",
		{ id, thread, said, reply, at, after + STEP, at }
	)
	if not ok then
		return nil
	end
	facts.exec("DELETE FROM command_note WHERE at < ?", { at - KEPT_MS })
	if after_note then
		after_note()
	end
	host.invalidate()
	return id
end

-- A line Jevons says on its own account, with no words of the owner's before
-- it: what the pad did at an agent's request, such as opening a page
-- (openlink.luau). It is a note like any other, so every device shows it in
-- its place, and nothing goes to T3. Returns the note's id, or nil when it
-- could not be written.
function M.say(reply: string): string?
	return write("", reply)
end

-- The reply a note gives once what became of the command is known.
function M.revise(id: string?, reply: string)
	if id == nil then
		return
	end
	local at = clock.wall_ms()
	local ok = facts.exec("UPDATE command_note SET reply = ?, updated = MAX(updated + 1, ?) WHERE id = ?", { reply, at, id })
	if ok and after_note then
		after_note()
	end
	host.invalidate()
end

-- Runs `take` (which says whether the words were a command it handled) with
-- what it shows in toasts noted. A command that took the words leaves them
-- and its reply in the conversation. Returns whether it took them, and the
-- note's id for a reply that comes later.
function M.absorb(said: string, fallback: string, take: () -> boolean): (boolean, string?)
	local shown = S.show_toast
	explicit, toasts, wanting = nil, {}, nil
	-- How long it stays is the toast's own to say: a refusal of a fingerprint
	-- approval is two sentences, held for ten seconds (stepup.sign).
	S.show_toast = function(text: string, is_error: boolean?, seconds: number?)
		table.insert(toasts, text)
		shown(text, is_error, seconds)
	end
	local ok, took = pcall(take)
	S.show_toast = shown
	if not ok then
		error(took, 0)
	end
	if took ~= true then
		return false, nil
	end
	local reply = explicit or (if #toasts > 0 then table.concat(toasts, " ") else fallback)
	local asked = wanting
	explicit, toasts, wanting = nil, {}, nil
	local id = write(said, reply)
	if asked then
		asked(id)
	end
	return true, id
end

return M
