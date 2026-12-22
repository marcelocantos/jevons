--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- An agent's secret prompt on the pad (docs/design/secret-cards.md). When an
-- agent in the conversation asks with T3's request_secret, the service
-- writes a secret_card row: the thread, what it asks for, why, one entry per
-- field and whether each is secret, and its status. Never a value. This
-- draws a pending request inside its topic, with one native input per field,
-- Save and Decline. The card goes when the row stops being pending, which
-- T3 decides (saved, declined or cancelled), however it was answered.
--
-- What the owner types never enters Luau. Each input is a `secret_field`:
-- the native host keeps what is typed in its own view and tells this module
-- only whether the field is filled. Save hands the host the card and the
-- field ids (host.secret_answer); the host reads the fields, posts the
-- values to the service over the authenticated pad session, which passes
-- them to T3, and clears them. Nothing here holds, logs, saves or speaks
-- them, and no row is written: the card's state is the service's row.
--
-- Everything the card shows of the request is the asking agent's own words,
-- shown as such: each on its own in a box that looks like nothing else on
-- the card (agentBox), never inside a sentence of the card's own. The link
-- it gave is offered only when it is https, with its host beside it, never
-- as a sign-in page Jevons vouches for. A request to deliver the value to a
-- file the agent's commands read, which the agent can then see, is
-- confirmed on its own before anything is sent.

local M = {}

local S = require("state")
local decide = require("decide")
local system = require("system")

local SAVE = "secrets.save."
local DECLINE = "secrets.decline."
local SEND_FILE = "secrets.send_file."
local BACK = "secrets.back."
local FIELD = "secrets.field."

-- The pending cards, oldest first, as the rows have them.
local cards: { any } = {}
-- By card key (thread_id .. "/" .. item_id): busy (an answer is with the
-- host), problem (the host's or the service's words), confirming (the file
-- delivery's confirmation). Keys and words only, never a value.
local busy: { [string]: boolean } = {}
local problem: { [string]: string } = {}
local confirming: { [string]: boolean } = {}
-- Which inputs the host says are filled, by field id.
local filled: { [string]: boolean } = {}
local visible: { [string]: boolean } = {}

-- The native hosts sweep absent editors after drawing. Forget even the
-- filled bits and any file confirmation at that same boundary.
function M.begin_frame()
	visible = {}
end

function M.end_frame()
	for k in confirming do
		if not visible[k] then confirming[k] = nil end
	end
	for id in filled do
		local k = string.match(id, "^secrets%.field%.(.+)%.%d+$")
		if not k or not visible[k] then filled[id] = nil end
	end
end

local function key(c: any): string
	return c.thread_id .. "/" .. c.item_id
end

-- Whether this host can take an answer: it has the primitive that reads its
-- own secret fields and sends them. An older host gets the card without the
-- inputs and is told where to answer instead.
local function can_answer(): boolean
	local h: any = host
	return type(h.secret_answer) == "function"
end

-- The agent's words are never set inside a sentence of the card's own:
-- each is shown on its own, in a box that looks like nothing else on the
-- card (agentBox), under a caption in the card's words, so no text an agent
-- supplies can pass as Jevons's. No line or paragraph break, control
-- character, quote mark, bidi override, isolate or mark (U+202A–202E,
-- U+2066–2069, U+200E/200F, U+061C) or zero-width character survives.
function M.clean(s: string): string
	s = string.gsub(s, "\226\128[\168\169]", " ") -- U+2028, U+2029
	s = string.gsub(s, "\226\128[\170-\174]", "") -- U+202A–202E
	s = string.gsub(s, "\226\129[\166-\169]", "") -- U+2066–2069
	s = string.gsub(s, "\226\128[\139-\143]", "") -- U+200B–200F
	s = string.gsub(s, "\216\156", "") -- U+061C
	s = string.gsub(s, "\239\187\191", "") -- U+FEFF
	-- Quote marks: ASCII, ‘’‚‛“”„‟ (U+2018–201F), ‹› (U+2039/203A),
	-- ″‴‵‶‷ (U+2033–2037), «» (U+00AB/00BB), fullwidth ＂＇ and the CJK
	-- corner brackets and double primes (U+300C–300F, U+301D–301F).
	s = string.gsub(s, "[\"'`]", "")
	s = string.gsub(s, "\226\128[\152-\159]", "")
	s = string.gsub(s, "\226\128[\179-\183\185\186]", "")
	s = string.gsub(s, "\194[\171\187]", "")
	s = string.gsub(s, "\239\188[\130\135]", "")
	s = string.gsub(s, "\227\128[\140-\143\157-\159]", "")
	s = string.gsub(s, "%c+", " ")
	s = string.gsub(s, "%s+", " ")
	return (string.gsub(s, "^%s*(.-)%s*$", "%1"))
end

-- Reads the pending cards from the chat replica. A replica without the table
-- (an older service) has none. Called whenever the replica changes.
function M.refresh()
	local h: any = host
	if type(h.chat_query) ~= "function" then
		return
	end
	local ok, rows = pcall(h.chat_query,
		"SELECT topic_id, thread_id, item_id, thread_title, label, reason, url, delivery, fields FROM secret_card WHERE status = 'pending' ORDER BY pk", {})
	if not ok then
		ok, rows = pcall(h.chat_query, "SELECT thread_id, item_id, thread_title, label, reason, url, delivery, fields FROM secret_card WHERE status = 'pending' ORDER BY pk", {})
	end
	if not ok or type(rows) ~= "table" then
		rows = {}
	end
	local json = require("json")
	local next_cards: { any } = {}
	local live: { [string]: boolean } = {}
	for _, r in rows do
		if type(r.thread_id) == "string" and type(r.item_id) == "string" then
			local got, fields = pcall(json.decode, r.fields)
			r.fields = if got and type(fields) == "table" then fields else {}
			table.insert(next_cards, r)
			live[key(r)] = true
		end
	end
	-- What belonged to a card that has gone goes with it.
	for k in busy do
		if not live[k] then busy[k] = nil end
	end
	for k in problem do
		if not live[k] then problem[k] = nil end
	end
	for k in confirming do
		if not live[k] then confirming[k] = nil end
	end
	for id in filled do
		local k = string.match(id, "^secrets%.field%.(.+)%.%d+$")
		if k == nil or not live[k] then filled[id] = nil end
	end
	cards = next_cards
end

-- Whether a card is pending (for tests and the chrome).
function M.pending(): number
	return #cards
end

local function find(k: string): any?
	for _, c in cards do
		if key(c) == k then
			return c
		end
	end
	return nil
end

local function field_id(c: any, i: number): string
	return FIELD .. key(c) .. "." .. tostring(i)
end

local function all_filled(c: any): boolean
	if #c.fields == 0 then
		return false
	end
	for i in c.fields do
		if not filled[field_id(c, i)] then
			return false
		end
	end
	return true
end

-- Hands the answer to the host: the card and which field holds which value,
-- or a decline. The host's answer is {status} or {problem}.
local function send(c: any, decline: boolean)
	local k = key(c)
	if busy[k] then
		return
	end
	local h: any = host
	local ask: any = { thread_id = c.thread_id, item_id = c.item_id }
	if decline then
		ask.decline = true
	else
		local names: { any } = {}
		for i, f in c.fields do
			table.insert(names, { name = f.name, field = field_id(c, i) })
		end
		ask.fields = names
	end
	busy[k], problem[k], confirming[k] = true, nil, nil
	local started = pcall(h.secret_answer, ask, function(r: any)
		busy[k] = nil
		if type(r) == "table" and (r.status == "saved" or r.status == "declined") then
			-- The card goes when the row says so; until then it stays as it is.
			busy[k] = true
		else
			problem[k] = if type(r) == "table" and type(r.problem) == "string" and r.problem ~= "" then r.problem
				else "It may not have been sent. Try again."
		end
		host.invalidate()
	end)
	if not started then
		busy[k], problem[k] = nil, "This device could not send it. Answer in T3 Code."
	end
end

-- A widget fired; true when it was one of this module's.
function M.action(id: string, value: any): boolean
	if string.sub(id, 1, #FIELD) == FIELD then
		-- The host says whether the field is filled. It never sends what is in it.
		local k = string.match(id, "^secrets%.field%.(.+)%.%d+$")
		if k and visible[k] then
			filled[id] = value == true
			-- An emptied field has nothing left to confirm.
			if value ~= true then confirming[k] = nil end
		end
		return true
	end
	for _, prefix in { SAVE, DECLINE, SEND_FILE, BACK } do
		if string.sub(id, 1, #prefix) == prefix then
			local c = find(string.sub(id, #prefix + 1))
			if c == nil then
				return true
			end
			local k = key(c)
			if not visible[k] or busy[k] then return true end
			if prefix == SEND_FILE and (not confirming[k] or c.delivery ~= "file") then return true end
			if prefix == DECLINE then
				send(c, true)
			elseif prefix == BACK then
				confirming[k] = nil
			elseif not all_filled(c) then
				problem[k] = "Fill in every field first."
			elseif prefix == SAVE and c.delivery == "file" then
				confirming[k], problem[k] = true, nil
			else
				send(c, false)
			end
			return true
		end
	end
	return false
end

-- The host of an https link with no credentials in it, else nil.
local function link_host(url: any): string?
	if type(url) ~= "string" then
		return nil
	end
	local rest = string.match(url, "^https://(.+)$")
	if rest == nil then
		return nil
	end
	local authority = string.match(rest, "^([^/?#]+)") or ""
	if authority == "" or string.find(authority, "@", 1, true) then
		return nil
	end
	return authority
end

local function words(s: string, extra: any?): any
	local node: any = { type = "text", text = s, font = { size = 15 }, max_width = "infinity", frame_align = "leading" }
	for k, v in (extra or {}) do
		node[k] = v
	end
	return node
end

-- The agent's words, set apart: a caption in the card's words, and under it
-- the agent's text alone, cleaned, in a tinted box and a monospaced face.
local function agentBox(id: string, caption: string, said: string): any
	return {
		type = "vstack",
		spacing = 4,
		align = "leading",
		max_width = "infinity",
		children = {
			words(caption, { font = { size = 12, weight = "semibold" }, color = "secondary" }),
			words(M.clean(said), { id = id, font = { size = 15, design = "mono" }, background = "#EEF2F7", color = "#111827", corner = 8, padding = { 8, 10 } }),
		},
	}
end

local function card_view(c: any, n: number, of: number): any
	local k = key(c)
	visible[k] = true
	local rows: { any } = {}
	table.insert(rows, words(if of > 1 then "Private request " .. n .. " of " .. of .. ", from an agent in T3 Code" else "Private request from an agent in T3 Code",
		{ id = "secrets.title." .. k, font = { size = 17, weight = "semibold" } }))
	if type(c.thread_title) == "string" and c.thread_title ~= "" then
		table.insert(rows, agentBox("secrets.thread." .. k, "The thread", c.thread_title))
	end
	table.insert(rows, agentBox("secrets.label." .. k, "It asks for", tostring(c.label or "")))
	if type(c.reason) == "string" and c.reason ~= "" then
		table.insert(rows, agentBox("secrets.reason." .. k, "Its reason", c.reason))
	else
		table.insert(rows, words("It gave no reason.", { color = "secondary" }))
	end
	local host_name = link_host(c.url)
	if host_name then
		table.insert(rows, words("It gave a link to " .. host_name .. ". This link has not been checked: look at the address before you sign in.",
			{ color = "secondary", font = { size = 13 } }))
		table.insert(rows, { type = "link", id = "secrets.url." .. k, url = c.url, https_only = true, title = "Open " .. host_name, font = { size = 15 } })
	end
	if not can_answer() then
		table.insert(rows, words("Jevons on this device cannot answer it. Update the app, or answer in T3 Code.", { id = "secrets.update." .. k }))
		return { type = "vstack", id = "secrets.card." .. k, padding = { 12, 16 }, spacing = 10, background = "background", corner = 12, children = rows }
	end
	for i, f in c.fields do
		local label = if type(f.label) == "string" and f.label ~= "" then f.label else tostring(f.name)
		table.insert(rows, agentBox("secrets.fieldname." .. k .. "." .. i, if #c.fields > 1 then "Field " .. i .. ", as it names it" else "The value", label))
		table.insert(rows, {
			type = "secret_field",
			id = field_id(c, i),
			-- Even a field an agent calls public stays masked. Keep it in
			-- the tree while confirming a file, or the host will erase it.
			secret = true,
			disabled = busy[k] == true or confirming[k] == true,
			max_width = "infinity",
			min_height = decide.MIN_HEIGHT,
		})
		if type(f.placeholder) == "string" and f.placeholder ~= "" then
			table.insert(rows, agentBox("secrets.example." .. k .. "." .. i, "Its example", f.placeholder))
		end
	end
	if confirming[k] then
		table.insert(rows, words("This request asks for the value as a file the agent's own commands read. Unlike a usual private request, the agent can then see the value itself. Send it only if you would hand it to the agent directly.",
			{ id = "secrets.file." .. k }))
		table.insert(rows, decide.row({
			{ type = "button", id = SEND_FILE .. k, title = "Send it to the agent", style = "prominent", disabled = busy[k] == true },
			{ type = "button", id = BACK .. k, title = "Back, don't send yet", style = "bordered", disabled = busy[k] == true },
		}))
	else
		table.insert(rows, words(if c.delivery == "file"
			then "This one goes to a file the agent's commands read, so the agent will see it. You will be asked to confirm."
			else "Goes straight to T3 Code. The agent gets a one-use reference, not the value. It is never a chat message.",
			{ color = "secondary", font = { size = 13 } }))
		-- Save and Decline sit apart (decide.luau): a mistap either way is costly.
		table.insert(rows, decide.row({
			{ type = "button", id = SAVE .. k, title = if c.delivery == "file" then "Next" else "Save", style = "prominent", disabled = busy[k] == true or not all_filled(c) },
			{ type = "button", id = DECLINE .. k, title = "Decline", style = "bordered", role = "destructive", disabled = busy[k] == true },
		}, { id = "secrets.buttons." .. k }))
		table.insert(rows, words("The agent usually waits ten minutes and never more than an hour, even while snoozed. If it gives up, a Request ended topic says so.",
			{ id = "secrets.wait." .. k, color = "secondary", font = { size = 13 } }))
	end
	if busy[k] then
		table.insert(rows, { type = "progress", id = "secrets.busy." .. k, title = "Sending…" })
	end
	if problem[k] then
		table.insert(rows, words(problem[k], { id = "secrets.problem." .. k, color = "red" }))
	end
	return { type = "vstack", id = "secrets.card." .. k, padding = { 12, 16 }, spacing = 10, background = "background", corner = 12, children = rows }
end

function M.topic(id: string): any?
	if S.read_only then return nil end
	for _, c in cards do
		if c.topic_id == id then return card_view(c, 1, 1) end
	end
	return nil
end

-- A service from before topic_id can only show the original private card.
local CARD_SHARE = 0.6

function M.card(): any?
	if #cards == 0 or S.read_only or (cards[1].topic_id or "") ~= "" then
		return nil
	end
	local views: { any } = {}
	for i, c in cards do
		table.insert(views, card_view(c, i, #cards))
	end
	local node = if #views == 1 then views[1] else { type = "vstack", id = "secrets.cards", spacing = 8, max_width = "infinity", children = views }
	-- The card is always in a scroll window, no taller than itself nor than CARD_SHARE of
	-- the viewport. The chat is a column of fixed height, which the keyboard shortens: a
	-- card laid straight in it was squeezed until the field being typed into had no height,
	-- and Android then took the focus and the keyboard away. In a window the card keeps its
	-- height, what opening the keyboard changes is the window's height alone, and Save and
	-- Decline can always be scrolled to.
	local sc = if host.screen then host.screen() else nil
	local limit = if type(sc) == "table" and type(sc.height) == "number" and sc.height > 0 then math.floor(sc.height * CARD_SHARE) else 420
	-- The chat's own margins take a little of the width: measured a little narrower, a card is
	-- measured no shorter than it is drawn.
	local width = if type(sc) == "table" and type(sc.width) == "number" and sc.width > 32 then sc.width - 32 else nil
	local size = system.measure(node, if width then { width = width } else {})
	-- A measure of nothing is no measure: a window of no height would hide the card.
	local height = if size and type(size.height) == "number" and size.height > 0 and size.height < limit then math.ceil(size.height) else limit
	return { type = "scroll", id = "secrets.scroll", height = height, max_width = "infinity", children = { node } }
end

return M
