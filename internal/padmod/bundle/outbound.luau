--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Outbound messages (docs/design/outbound-messages.md): an agent proposed a
-- message to a person. The service writes each one that waits as an
-- outbound_message row (exactly what would be sent, and to whom) and each
-- person to verify as an outbound_contact row, and raises a topic for each;
-- this draws the card inside that topic.
--
-- Sending and verifying are the owner's fingerprint, and the host's: this
-- module makes the text to sign from the words the service wrote
-- (stepup.challenge_for), the host shows it and signs it after a
-- fingerprint, and this module writes what came back as this device's own
-- fact (outbound_answer). It holds no key, no Signal session and no
-- credential, and can send nothing: the Signal sender on the Mac takes only
-- a signature by a key an admin installed there, over exactly the person,
-- the words and the file. An edit is other words, so another revision, and
-- no earlier approval is of it.
--
-- What the owner approves is what the host draws on its own screen before
-- the fingerprint: the row's detail holds every byte that is sent (the
-- words, a text file, a picture), the challenge holds that detail's digest,
-- and the host signs nothing it did not draw. This card shows the same
-- words as they are, hiding none of their characters: the service takes no
-- message with one that does not show. The rows are on a device only when
-- it is enrolled to approve.

local facts = require("facts")
local json = require("json")
local S = require("state")
local decide = require("decide")
local stepup = require("stepup")

local M = {}

local SEND = "outbound.send."
local DONT = "outbound.dont."
local EDIT = "outbound.edit."
local CHANGES = "outbound.changes."
local FIELD = "outbound.field."
local SAVE = "outbound.save."
local CANCEL = "outbound.cancel."
local VERIFY = "outbound.verify."
-- The owner's own account, as the Signal sender names it. It verifies nobody
-- under this name, so a verified person of it is the owner.
local SELF = "Note to Self"
local REJECT = "outbound.reject."
local DISMISS = "outbound.dismiss."
local APPROVERS = "outbound.approvers"
local SEEN = "outbound.approvers.seen"
local SHOWKEY = "outbound.approvers.key"
local APPROVERS_TOPIC = "context:outbound/approvers"
local APPROVERS_ID = "approvers"
local MESSAGE = "^context:outbound/(m[a-z0-9]+)$"
local CONTACT = "^context:outbound/contact%-(c[a-z0-9]+)$"
local KEPT = 20

-- What the replicas said at the last read.
local messages: { [string]: any } = {}
local contacts: { [string]: any } = {}
-- Who approves at the Signal sender beside who approves in Jevons, when
-- there is something to say of it.
local approvers: any? = nil
local results: { [string]: string } = {}
-- How each send the owner approved is getting on (outbound_delivery), by
-- the message's id: state sending, sent, late, undelivered, delivered,
-- failed or unsure.
local deliveries: { [string]: any } = {}
-- This device's newest answer on each: { decision, rev }.
local answered: { [string]: any } = {}
-- By id: the fingerprint prompt is up; why the host did not sign; what the
-- owner is typing (mode "edit" or "changes", and the words so far).
local busy: { [string]: boolean } = {}
local problem: { [string]: string } = {}
local typing: { [string]: any } = {}
local loaded = false

-- Whether the owner may send to this person on the message's own
-- fingerprint: one of their Signal contacts, or someone they verified.
local function ready_to(c: any?): boolean
	return c ~= nil and (c.status == "known" or c.status == "verified")
end

function M.refresh()
	local h: any = host
	loaded = true
	messages, contacts, results, answered, approvers = {}, {}, {}, {}, nil
	deliveries = {}
	if type(h.chat_query) ~= "function" then
		return
	end
	local ok, rows = pcall(h.chat_query, [[SELECT id, rev, contact, to_name, body, file_name, file_type, file_size, file_text, called, teaches, moves, note, proposer,
		subject, prompt, detail, detail_digest, status, problem, changes, edited, sent_by, can_approve FROM outbound_message ORDER BY pk]], {})
	if ok and type(rows) == "table" then
		for _, r in rows do
			if type(r.id) == "string" and type(r.body) == "string" and type(r.rev) == "number" then
				if r.to_name == SELF then
					-- Its first line, which says an agent wrote it, is not in
					-- the body the owner edits: what is sent is in the lines
					-- the fingerprint approves.
					local got, lines = pcall(json.decode, if type(r.detail) == "string" and r.detail ~= "" then r.detail else "[]")
					for _, line in if got and type(lines) == "table" then lines else {} do
						if type(line) == "table" and line.label == "Message" and type(line.block) == "string" then
							r.whole = line.block
						end
					end
				end
				messages[r.id] = r
			end
		end
	end
	ok, rows = pcall(h.chat_query, [[SELECT id, name, given, in_contacts, known_as, number, number_given, safety_number, status, problem, subject, prompt,
		detail, detail_digest, can_approve, key_changed, alike, avatar, moved_from FROM outbound_contact ORDER BY pk]], {})
	if ok and type(rows) == "table" then
		for _, r in rows do
			if type(r.id) == "string" and type(r.name) == "string" then
				contacts[r.id] = r
			end
		end
	end
	ok, rows = pcall(h.chat_query, [[SELECT installed, wanted, extra, missing, notice, notice_rev, problem, pending, subject, prompt, detail, detail_digest,
		can_approve FROM outbound_approvers WHERE pk = 1]], {})
	if ok and type(rows) == "table" and type(rows[1]) == "table" then
		local r = rows[1]
		local function list(text: any): { any }
			local got, value = pcall(json.decode, if type(text) == "string" then text else "[]")
			local out: { any } = {}
			if got and type(value) == "table" then
				for _, k in value do
					if type(k) == "table" and type(k.name) == "string" and type(k.key) == "string" then
						table.insert(out, k)
					end
				end
			end
			return out
		end
		r.id = APPROVERS_ID
		r.installed, r.wanted, r.extra, r.missing = list(r.installed), list(r.wanted), list(r.extra), list(r.missing)
		approvers = r
	end
	ok, rows = pcall(h.chat_query, "SELECT id, problem FROM outbound_result", {})
	if ok and type(rows) == "table" then
		for _, r in rows do
			if type(r.id) == "string" and type(r.problem) == "string" then
				results[r.id] = r.problem
			end
		end
	end
	-- A Mac from before delivery was watched has no such table: the card of
	-- a sent message then says what it always did.
	ok, rows = pcall(h.chat_query, "SELECT id, state, watched FROM outbound_delivery", {})
	if ok and type(rows) == "table" then
		for _, r in rows do
			if type(r.id) == "string" and type(r.state) == "string" then
				deliveries[r.id] = r
			end
		end
	end
	for _, r in facts.query("SELECT id, rev, decision FROM outbound_answer", {}) or {} do
		if type(r.id) == "string" and type(r.decision) == "string" then
			answered[r.id] = r
		end
	end
	local function here(id: string): boolean
		return messages[id] ~= nil or contacts[id] ~= nil or (id == APPROVERS_ID and approvers ~= nil)
	end
	for id in busy do
		if not here(id) then busy[id] = nil end
	end
	for id in problem do
		if not here(id) then problem[id] = nil end
	end
	for id, t in typing do
		-- Words typed over a draft that has since changed are of the old one.
		local m = messages[id]
		if m == nil or m.rev ~= t.rev then typing[id] = nil end
	end
end

-- How many messages and people wait (for tests).
function M.pending(): number
	local n = 0
	for _ in messages do n += 1 end
	for _ in contacts do n += 1 end
	return n
end

-- Writes this device's decision. Sending and verifying carry the challenge
-- this device made and the host's signature over it.
local function answer(id: string, rev: number, decision: string, text: string, challenge: string, signature: string): boolean
	local at = facts.choice_ms()
	local ok = facts.exec([[INSERT INTO outbound_answer (id, rev, decision, text, challenge, signature, at) VALUES (?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(id) DO UPDATE SET rev = excluded.rev, decision = excluded.decision, text = excluded.text, challenge = excluded.challenge,
	  signature = excluded.signature, at = max(excluded.at, outbound_answer.at + 1)]],
		{ id, rev, decision, text, challenge, signature, at })
	if ok then
		facts.exec("DELETE FROM outbound_answer WHERE pk <= (SELECT max(pk) FROM outbound_answer) - ?", { KEPT })
		answered[id] = { id = id, rev = rev, decision = decision }
	end
	return ok
end

-- Asks for the fingerprint on exactly the row's words and writes the
-- signed answer. row is a message or a person.
local function approve(control: string, id: string, rev: number, action: string, decision: string, row: any)
	if busy[id] or row.can_approve ~= 1 or stepup.cannot() ~= nil
		or type(row.subject) ~= "string" or row.subject == "" or type(row.detail) ~= "string" or row.detail == "" then
		return
	end
	if not facts.ready() then
		problem[id] = "This device can't answer the Mac yet."
		host.invalidate()
		return
	end
	problem[id] = nil
	local h: any = host
	local nonce = "o" .. string.gsub(h.request_id(), "-", "")
	local challenge = stepup.challenge_for(action, row.subject, row.prompt, row.detail_digest, nonce, facts.now_ms() + stepup.RUN_LIFE_MS)
	busy[id] = true
	stepup.sign(control, challenge, row.detail, function(signature: string?, why: string?)
		busy[id] = nil
		if signature then
			if not answer(id, rev, decision, "", challenge, signature) then
				problem[id] = "Couldn't tell the Mac. Try again."
			end
		elseif why ~= nil and why ~= "" then
			problem[id] = why
		end
		host.invalidate()
	end)
	host.invalidate()
end

local function plain(id: string, rev: number, decision: string, text: string)
	if not facts.ready() then
		problem[id] = "This device can't answer the Mac yet."
	elseif not answer(id, rev, decision, text, "", "") then
		problem[id] = "Couldn't tell the Mac. Try again."
	else
		problem[id] = nil
	end
	host.invalidate()
end

local function trim(s: string): string
	return (string.gsub(s, "^%s*(.-)%s*$", "%1"))
end

-- A widget fired; true when it was one of this module's.
function M.action(id: string, value: any): boolean
	if string.sub(id, 1, 9) ~= "outbound." then
		return false
	end
	if id == SHOWKEY then
		stepup.show_key()
		return true
	end
	if id == SEEN or id == APPROVERS then
		local a = approvers
		if a == nil or busy[APPROVERS_ID] then
			return true
		end
		if id == SEEN then
			plain(APPROVERS_ID, if type(a.notice_rev) == "number" then a.notice_rev else 0, "seen", "")
		else
			approve(id, APPROVERS_ID, 0, "signal-approvers", "approvers", a)
		end
		return true
	end
	if string.sub(id, 1, #FIELD) == FIELD then
		local t = typing[string.sub(id, #FIELD + 1)]
		if t then t.text = tostring(value or "") end
		return true
	end
	for _, prefix in { VERIFY, REJECT } do
		if string.sub(id, 1, #prefix) == prefix then
			local c = contacts[string.sub(id, #prefix + 1)]
			if c == nil or busy[c.id] then
				return true
			end
			if prefix == REJECT then
				plain(c.id, 0, "reject", "")
			elseif c.status == "unverified" or c.status == "changed" then
				approve(id, c.id, 0, "verify-contact", "verify", c)
			end
			return true
		end
	end
	if string.sub(id, 1, #DISMISS) == DISMISS then
		-- Puts away the card of a message that was sent. Nothing is signed:
		-- it sends nothing and takes nothing back.
		local m = messages[string.sub(id, #DISMISS + 1)]
		if m ~= nil and m.status == "sent" and not busy[m.id] then
			plain(m.id, m.rev, "dismiss", "")
		end
		return true
	end
	for _, prefix in { SEND, DONT, EDIT, CHANGES, SAVE, CANCEL } do
		if string.sub(id, 1, #prefix) == prefix then
			local m = messages[string.sub(id, #prefix + 1)]
			if m == nil or busy[m.id] then
				return true
			end
			local open = m.status == "draft" or m.status == "failed" or m.status == "unsure" or m.status == "changes"
			if not open then
				return true
			end
			if prefix == SEND then
				local c = contacts[m.contact]
				if typing[m.id] == nil and m.status ~= "changes" and ready_to(c) then
					approve(id, m.id, m.rev, "send-message", "send", m)
				end
			elseif prefix == DONT then
				typing[m.id] = nil
				plain(m.id, m.rev, "dont", "")
			elseif prefix == EDIT then
				typing[m.id] = { mode = "edit", text = m.body, rev = m.rev }
				host.invalidate()
			elseif prefix == CHANGES then
				typing[m.id] = { mode = "changes", text = "", rev = m.rev }
				host.invalidate()
			elseif prefix == CANCEL then
				typing[m.id] = nil
				host.invalidate()
			elseif prefix == SAVE then
				local t = typing[m.id]
				if t == nil then
					return true
				end
				if t.mode == "changes" and trim(t.text) == "" then
					problem[m.id] = "Say what should change first."
					host.invalidate()
					return true
				end
				typing[m.id] = nil
				plain(m.id, m.rev, t.mode, if t.mode == "changes" then trim(t.text) else t.text)
			end
			return true
		end
	end
	return true
end

local function words(s: string, extra: any?): any
	local node: any = { type = "text", text = s, font = { size = 15 }, max_width = "infinity", frame_align = "leading" }
	for k, v in (extra or {}) do
		node[k] = v
	end
	return node
end

-- Words that are not sent (a note, a name, a reason), set apart from the
-- card's own. No bidi override, zero-width or control character survives,
-- so they cannot pass as Jevons's. **Never used on what is sent**: the
-- message and a file's text are drawn as they are (sent_box), and the
-- service takes none with a character that does not show.
local function clean(s: any): string
	local text = if type(s) == "string" then s else ""
	text = string.gsub(text, "\r\n?", "\n")
	text = string.gsub(text, "\226\128[\168\169]", "\n") -- U+2028, U+2029
	text = string.gsub(text, "\226\128[\170-\174]", "") -- U+202A–202E
	text = string.gsub(text, "\226\129[\166-\169]", "") -- U+2066–2069
	text = string.gsub(text, "\226\128[\139-\143]", "") -- U+200B–200F
	text = string.gsub(text, "\216\156", "") -- U+061C
	text = string.gsub(text, "\239\187\191", "") -- U+FEFF
	text = string.gsub(text, "[%z\1-\9\11-\31\127]", " ")
	return text
end

local function box(id: string, caption: string, said: any): any
	return {
		type = "vstack",
		spacing = 4,
		align = "leading",
		max_width = "infinity",
		children = {
			words(caption, { font = { size = 12, weight = "semibold" }, color = "secondary" }),
			words(clean(said), { id = id, font = { size = 15, design = "mono" }, background = "#EEF2F7", color = "#111827", corner = 8, padding = { 8, 10 } }),
		},
	}
end

-- What is sent, as it is: nothing in it is hidden or changed for drawing.
local function sent_box(id: string, caption: string, said: string): any
	return {
		type = "vstack",
		spacing = 4,
		align = "leading",
		max_width = "infinity",
		children = {
			words(caption, { font = { size = 12, weight = "semibold" }, color = "secondary" }),
			words(said, { id = id, font = { size = 15, design = "mono" }, background = "#EEF2F7", color = "#111827", corner = 8, padding = { 8, 10 } }),
		},
	}
end

-- A key's name in groups of four, as the host and the Mac show it.
local function key_words(key: any): string
	local text = if type(key) == "string" then key else ""
	local groups: { string } = {}
	for i = 1, #text, 4 do
		table.insert(groups, string.sub(text, i, i + 3))
	end
	return table.concat(groups, " ")
end

local function size_words(n: any): string
	local bytes = if type(n) == "number" then n else 0
	if bytes < 1024 then
		return string.format("%d bytes", bytes)
	end
	return string.format("%.1f KB", bytes / 1024)
end

local AVATAR = 44

-- The person as Signal shows them: their picture, or their initials when
-- the Mac has none. It is for the eye: the name, the number and the safety
-- number are what the fingerprint approves.
local function face(c: any?, name: string, id: string): any
	local ops: { any }
	if c ~= nil and type(c.avatar) == "string" and c.avatar ~= "" then
		ops = { { op = "image", x = 0, y = 0, w = AVATAR, h = AVATAR, fit = "fill", r = AVATAR / 2, data = c.avatar } }
	else
		local letters = ""
		for w in string.gmatch(name, "%w+") do
			if #letters < 2 then
				letters ..= string.upper(string.sub(w, 1, 1))
			end
		end
		ops = {
			{ op = "circle", x = AVATAR / 2, y = AVATAR / 2, r = AVATAR / 2, fill = "#4B5563" },
			{ op = "text", text = if letters == "" then "?" else letters, x = 0, y = 0, w = AVATAR, h = AVATAR, size = 17, weight = "bold",
				align = "center", valign = "center", color = "#FFFFFF" },
		}
	end
	return { type = "drawing", id = id, width = AVATAR, height = AVATAR, corner = AVATAR / 2, clip = true, label = "Picture of " .. clean(name), ops = ops }
end

-- Who a message is for: face, name, and how their number ends.
local function person_row(k: string, c: any?, name: string): any
	local said: { any } = { words(clean(name), { id = "outbound.to." .. k, font = { size = 18, weight = "semibold" } }) }
	local ending = if c ~= nil and type(c.number) == "string" then string.match(c.number, "(%d%d%d)$") else nil
	if ending ~= nil then
		table.insert(said, words("Number ends in " .. ending, { id = "outbound.toend." .. k, color = "secondary", font = { size = 14 } }))
	end
	return { type = "hstack", id = "outbound.person." .. k, spacing = 12, align = "center", max_width = "infinity", children = {
		face(c, name, "outbound.face." .. k),
		{ type = "vstack", spacing = 2, align = "leading", max_width = "infinity", children = said },
	} }
end

-- Who a message is for, as the message card says it.
local function addressee(c: any?): string
	if c == nil then
		return "The Mac has not said who this is for yet."
	elseif c.status == "known" then
		return "In your Signal contacts."
	elseif c.status == "verified" and c.name == SELF then
		return "Your own Signal account, as it was set up at the Mac."
	elseif c.status == "verified" then
		return "You verified them with your fingerprint."
	elseif c.status == "changed" then
		return "Their Signal safety number changed since you verified them. Check it in the card \"Safety number changed\" before this can be sent."
	elseif c.status == "unverified" then
		return "You have not verified them yet. Do that in the card \"New person to message\" before this can be sent."
	elseif c.status == "resolving" then
		return "The Mac is asking Signal who this is."
	end
	return if type(c.problem) == "string" and c.problem ~= "" then c.problem else "The Mac could not tell who this is."
end

-- Who they were to the owner before, when this is another Signal account under
-- a name or number they approved: it has no earlier safety number to have
-- changed, so nothing else would say it. Nil when it is not.
local function moved_row(k: string, c: any): any?
	if type(c.moved_from) ~= "string" or c.moved_from == "" then
		return nil
	end
	return words("DIFFERENT ACCOUNT. You approved " .. clean(c.moved_from) .. " before, on another Signal account with this name or number ending. They may have set Signal up again, or someone may be posing as them. If you did not expect it, check with them another way first.",
		{ id = "outbound.moved." .. k, color = "red", font = { size = 15, weight = "semibold" } })
end

local function contact_card(c: any): any
	local k = c.id
	local rows: { any } = {}
	local heading = if c.name == SELF and c.status == "unresolved" then "Jevons cannot write to your Note to Self now."
		elseif c.name == SELF and c.status == "resolving" then "Jevons wants to write to your Note to Self."
		elseif c.status == "changed" then "Someone you verified has a new Signal safety number."
		elseif c.status == "unresolved" then "Signal could not tell who Jevons should message."
		else "Jevons wants to message someone it has not messaged before."
	table.insert(rows, words(heading, { id = "outbound.kind." .. k, font = { size = 17, weight = "semibold" } }))
	-- Where each thing said of them comes from: the Signal sender's own
	-- record of the account, or only the request, which nothing checked.
	local listed = c.in_contacts == 1
	local named = listed and c.known_as == c.name
	local resolved = c.status ~= "resolving" and c.status ~= "unresolved"
	table.insert(rows, box("outbound.name." .. k, if named then "Name, from your Signal contacts"
		elseif resolved then "Name, given by the request, not checked" else "Name, as the request gives it", c.name))
	if type(c.given) == "string" and c.given ~= "" then
		table.insert(rows, box("outbound.given." .. k, "The request called them", c.given))
	end
	if resolved and listed and not named then
		table.insert(rows, box("outbound.known." .. k, "In your Signal contacts as", if type(c.known_as) == "string" and c.known_as ~= "" then c.known_as else "(no name)"))
	elseif resolved and not listed then
		table.insert(rows, words("This Signal account is not in your Signal contacts. Nothing on the Mac vouches for the name: only the safety number says who this is.",
			{ id = "outbound.unlisted." .. k, color = "red", font = { size = 13 } }))
	end
	if type(c.number) == "string" and c.number ~= "" then
		table.insert(rows, box("outbound.number." .. k, "Number, from your Signal contacts", c.number))
	end
	if type(c.number_given) == "string" and c.number_given ~= "" then
		table.insert(rows, box("outbound.numbergiven." .. k, "Number, given by the request, not checked", c.number_given))
	end
	local moved = moved_row(k, c)
	if resolved and moved ~= nil then
		table.insert(rows, moved)
	end
	if c.status == "resolving" then
		table.insert(rows, { type = "progress", id = "outbound.resolving." .. k, title = "Asking Signal who this is…" })
	elseif c.status == "unresolved" then
		table.insert(rows, words(if type(c.problem) == "string" and c.problem ~= "" then c.problem else "The Mac could not tell who this is.",
			{ id = "outbound.unresolved." .. k, color = "red" }))
	else
		table.insert(rows, box("outbound.safety." .. k, "Signal safety number", c.safety_number))
		table.insert(rows, words("Compare this with the safety number Signal shows on your phone for them (their name, then View safety number), or read it out with them. If it matches, this is them.",
			{ id = "outbound.compare." .. k, color = "secondary", font = { size = 13 } }))
		if type(c.problem) == "string" and c.problem ~= "" then
			table.insert(rows, words(c.problem, { id = "outbound.contactproblem." .. k, color = "red" }))
		end
	end
	if results[k] then
		table.insert(rows, words(results[k], { id = "outbound.result." .. k, color = "red" }))
	elseif answered[k] ~= nil and answered[k].decision == "verify" and not busy[k] and (c.status == "unverified" or c.status == "changed")
		and (type(c.problem) ~= "string" or c.problem == "") then
		table.insert(rows, { type = "progress", id = "outbound.sent." .. k, title = "Verified here. Telling the Mac…" })
	end
	local buttons: { any } = {}
	local verifiable = c.status == "unverified" or c.status == "changed"
	local cannot = stepup.cannot()
	if verifiable and c.can_approve == 1 and cannot == nil then
		table.insert(buttons, stepup.button({ type = "button", id = VERIFY .. k, title = "It matches: verify with fingerprint", style = "prominent", disabled = busy[k] == true }))
	elseif verifiable then
		local others = stepup.approvers()
		table.insert(rows, words("Verifying takes a fingerprint. " .. (cannot or "This device cannot approve this one.")
			.. (if others ~= "" then " It can be done on: " .. others .. "." else ""), { id = "outbound.cannot." .. k }))
	end
	if c.status ~= "resolving" then
		-- Someone Signal could not name has nobody to be "not": the one thing to
		-- do with this card is to drop it (the message that waits is declined).
		table.insert(buttons, { type = "button", id = REJECT .. k, title = if c.name == SELF then "Don't send it" elseif c.status == "unresolved" then "Don't message them" else "Not them: don't message",
			style = "bordered", role = "destructive", disabled = busy[k] == true })
	end
	if #buttons > 0 then
		table.insert(rows, decide.row(buttons, { id = "outbound.buttons." .. k }))
	end
	if busy[k] then
		table.insert(rows, { type = "progress", id = "outbound.busy." .. k, title = "Waiting for your fingerprint…" })
	end
	if problem[k] then
		table.insert(rows, words(problem[k], { id = "outbound.problem." .. k, color = "red" }))
	end
	return { type = "vstack", id = "outbound.card." .. k, padding = { 12, 16 }, spacing = 10, background = "background", corner = 12, children = rows }
end

-- Sent, and their phone has not said it arrived: late, or never (the Mac
-- has stopped asking). Such a card has a Dismiss of its own.
local function undelivered(m: any): (boolean, boolean)
	local delivery = deliveries[m.id]
	local sent = m.status == "sent"
	local never = sent and delivery ~= nil and delivery.state == "undelivered"
	return never or (sent and delivery ~= nil and delivery.state == "late"), never
end

local function message_card(m: any): any
	local k = m.id
	local c = contacts[m.contact]
	local rows: { any } = {}
	local sent = m.status == "sent"
	-- In flight: Signal has it, and the Mac is asking whether their phone
	-- does. Late: it has not said so for ten minutes. Never: nor for a
	-- day, and the Mac has stopped asking.
	local delivery = deliveries[k]
	local late, never = undelivered(m)
	local flying = sent and delivery ~= nil and delivery.state == "sent" and delivery.watched == 1
	table.insert(rows, words(if never then "Sent, not delivered." elseif late then "Sent, not delivered yet." elseif sent then "Sent by Signal." else "Jevons wants to send this by Signal.",
		{ id = "outbound.kind." .. k, font = { size = 17, weight = "semibold" } }))
	table.insert(rows, person_row(k, c, m.to_name))
	if not sent then
		table.insert(rows, words(addressee(c), { id = "outbound.addressee." .. k, color = if ready_to(c) then "secondary" elseif c ~= nil and c.status == "resolving" then "secondary" else "red", font = { size = 13 } }))
		local moved = if c ~= nil then moved_row(k, c) else nil
		if moved ~= nil then
			table.insert(rows, moved)
		end
		if c ~= nil and c.key_changed == 1 then
			table.insert(rows, words("Their Signal safety number CHANGED. They may have a new phone, or someone may be posing as them. If you did not expect it, check with them another way before you send.",
				{ id = "outbound.changed." .. k, color = "red", font = { size = 15, weight = "semibold" } }))
			table.insert(rows, box("outbound.safety." .. k, "Signal safety number now", c.safety_number))
		end
		if c ~= nil and c.alike == 1 then
			table.insert(rows, words("Someone else you know on Signal has a name that reads like this one. Check the number.",
				{ id = "outbound.alike." .. k, color = "red" }))
		end
	end
	-- What approving it teaches about a name the owner uses, in the words the
	-- fingerprint signs: plainly when the name has meant someone else. Else the
	-- name the message was asked for by, when it is not theirs.
	if type(m.teaches) == "string" and m.teaches ~= "" and not sent then
		table.insert(rows, words(clean(m.teaches) .. ".", if m.moves == 1
			then { id = "outbound.teaches." .. k, color = "red", font = { size = 15, weight = "semibold" } }
			else { id = "outbound.teaches." .. k, font = { size = 13 } }))
	elseif type(m.called) == "string" and m.called ~= "" and not sent then
		table.insert(rows, words("Asked for as \"" .. clean(m.called) .. "\".", { id = "outbound.called." .. k, color = "secondary", font = { size = 13 } }))
	end
	-- Who asks is the request's own word: the Mac does not check it, so it
	-- has a box of its own that says so, never a place in the card's voice.
	if type(m.proposer) == "string" and m.proposer ~= "" then
		table.insert(rows, box("outbound.from." .. k, "Asked for by (the request's word, not checked)", clean(m.proposer)))
	end
	if type(m.note) == "string" and m.note ~= "" then
		table.insert(rows, box("outbound.note." .. k, "Note to you from the agent (not sent)", m.note))
	end
	local t = typing[k]
	local has_file = type(m.file_name) == "string" and m.file_name ~= ""
	if t ~= nil and t.mode == "edit" then
		table.insert(rows, words("Edit the words. Saving makes this a new draft for you to approve."
			.. (if m.to_name == SELF then " The first line, which says an agent wrote it, is added again." else ""), { id = "outbound.editing." .. k, color = "secondary", font = { size = 13 } }))
		table.insert(rows, { type = "text_field", id = FIELD .. k, value = t.text, placeholder = "Message", multiline = true, max_width = "infinity" })
	elseif m.to_name == SELF and m.whole == nil then
		-- Not ready to approve: the line that goes over the words is not here.
		if m.body ~= "" then
			table.insert(rows, sent_box("outbound.body." .. k, "Message, sent under a first line that says an agent wrote it", m.body))
		end
	elseif m.body == "" and m.whole == nil then
		table.insert(rows, words("No words: only the file below is sent.", { id = "outbound.body." .. k }))
	else
		table.insert(rows, sent_box("outbound.body." .. k, if m.edited == 1 then "Message, exactly as it is sent (you edited it)" else "Message, exactly as it is sent", m.whole or m.body))
	end
	if has_file then
		table.insert(rows, box("outbound.file." .. k, "File sent with it", m.file_name .. " (" .. size_words(m.file_size) .. ")"))
		if type(m.file_text) == "string" and m.file_text ~= "" then
			table.insert(rows, words("What the file says, all of it:", { font = { size = 12, weight = "semibold" }, color = "secondary" }))
			table.insert(rows, { type = "scroll", id = "outbound.filescroll." .. k, height = 320, max_width = "infinity", children = {
				words(m.file_text, { id = "outbound.filetext." .. k, font = { size = 13, design = "mono" }, background = "#EEF2F7", color = "#111827", corner = 8, padding = { 8, 10 } }),
			} })
		else
			-- A picture: the host draws it, from the bytes that are signed.
			table.insert(rows, words("A picture. This device draws it on the next screen, before your fingerprint, exactly as it is sent.",
				{ id = "outbound.picture." .. k, color = "secondary" }))
		end
	end
	if not sent and m.status ~= "sending" and ready_to(c) then
		table.insert(rows, words("When you tap Send, this device shows all of it again on its own screen. That screen is what your fingerprint approves.",
			{ id = "outbound.native." .. k, color = "secondary", font = { size = 13 } }))
	end
	if m.status == "sending" then
		table.insert(rows, { type = "progress", id = "outbound.sending." .. k, title = "Sending…" })
	elseif late then
		table.insert(rows, words(if never then "Signal has the message, but their phone did not receive it within a day. Jevons has stopped checking. If it arrives later, this card will not say so."
			else "Signal has the message, but their phone has not received it. It may be off or out of reach. This card goes by itself when it arrives.",
			{ id = "outbound.late." .. k }))
		if answered[k] ~= nil and answered[k].decision == "dismiss" and answered[k].rev == m.rev and problem[k] == nil then
			table.insert(rows, { type = "progress", id = "outbound.dismissing." .. k, title = "Putting this away…" })
		else
			table.insert(rows, decide.row({ { type = "button", id = DISMISS .. k, title = "Dismiss", style = "bordered" } }, { id = "outbound.dismissrow." .. k }))
		end
	elseif flying then
		table.insert(rows, { type = "progress", id = "outbound.flying." .. k, title = "Sent. Waiting for it to reach their phone…" })
	elseif sent then
		table.insert(rows, words("It was sent" .. (if type(m.sent_by) == "string" and m.sent_by ~= "" then ", approved on " .. m.sent_by else "") .. ". This card goes in a few minutes.",
			{ id = "outbound.done." .. k }))
	elseif m.status == "changes" then
		table.insert(rows, box("outbound.asked." .. k, "You asked for changes", m.changes))
		table.insert(rows, words("A new draft will replace this one. Nothing is sent meanwhile.", { id = "outbound.waiting." .. k, color = "secondary", font = { size = 13 } }))
	end
	-- Why the last send failed, and whether an earlier one may have gone: said
	-- of a draft too, whose words may be the second the person gets.
	if not sent and m.status ~= "sending" and type(m.problem) == "string" and m.problem ~= "" then
		table.insert(rows, words(m.problem, { id = "outbound.failed." .. k, color = "red" }))
	end
	if results[k] then
		table.insert(rows, words(results[k], { id = "outbound.result." .. k, color = "red" }))
	elseif answered[k] ~= nil and answered[k].rev == m.rev and not busy[k] and m.status == "draft"
		and (answered[k].decision == "send" or answered[k].decision == "dont") then
		table.insert(rows, { type = "progress", id = "outbound.sent." .. k, title = if answered[k].decision == "send" then "Approved here. Telling the Mac…" else "Telling the Mac not to send…" })
	end
	local open = m.status == "draft" or m.status == "failed" or m.status == "unsure" or m.status == "changes"
	if open then
		if t ~= nil then
			if t.mode == "changes" then
				table.insert(rows, words("Say what should change. The agent that wrote this gets your words and writes a new draft.", { id = "outbound.asking." .. k, color = "secondary", font = { size = 13 } }))
				table.insert(rows, { type = "text_field", id = FIELD .. k, value = t.text, placeholder = "What should change", multiline = true, max_width = "infinity" })
			end
			table.insert(rows, decide.row({
				{ type = "button", id = SAVE .. k, title = if t.mode == "edit" then "Save my edit" else "Ask for these changes", style = "prominent" },
				{ type = "button", id = CANCEL .. k, title = "Cancel", style = "bordered" },
			}, { id = "outbound.typing." .. k }))
		else
			local buttons: { any } = {}
			local cannot = stepup.cannot()
			local ready = ready_to(c) and m.status ~= "changes"
			if ready and m.can_approve == 1 and cannot == nil then
				table.insert(buttons, stepup.button({ type = "button", id = SEND .. k, title = if m.status == "draft" then "Send with fingerprint" else "Send again with fingerprint",
					style = "prominent", disabled = busy[k] == true }))
			elseif ready then
				local others = stepup.approvers()
				table.insert(rows, words("Sending takes a fingerprint. " .. (cannot or "This device cannot approve this one.")
					.. (if others ~= "" then " It can be sent from: " .. others .. "." else ""), { id = "outbound.cannot." .. k }))
			end
			table.insert(buttons, { type = "button", id = DONT .. k, title = "Don't send", style = "bordered", role = "destructive", disabled = busy[k] == true })
			table.insert(rows, decide.row(buttons, { id = "outbound.buttons." .. k }))
			table.insert(rows, decide.row({
				{ type = "button", id = EDIT .. k, title = "Edit the words", style = "bordered", disabled = busy[k] == true },
				{ type = "button", id = CHANGES .. k, title = "Ask for changes", style = "bordered", disabled = busy[k] == true },
			}, { id = "outbound.more." .. k }))
		end
	end
	if busy[k] then
		table.insert(rows, { type = "progress", id = "outbound.busy." .. k, title = "Waiting for your fingerprint…" })
	end
	if problem[k] then
		table.insert(rows, words(problem[k], { id = "outbound.problem." .. k, color = "red" }))
	end
	return { type = "vstack", id = "outbound.card." .. k, padding = { 12, 16 }, spacing = 10, background = "background", corner = 12, children = rows }
end

local function listed_rows(rows: { any }, id: string, caption: string, list: { any }, none: string)
	table.insert(rows, words(caption, { font = { size = 12, weight = "semibold" }, color = "secondary" }))
	if #list == 0 then
		table.insert(rows, words(none, { id = id .. ".none" }))
	end
	for i, k in list do
		table.insert(rows, box(id .. "." .. i, k.name, "key " .. key_words(k.key)))
	end
end

local function names(list: { any }): string
	local out: { string } = {}
	for _, k in list do
		table.insert(out, clean(k.name))
	end
	return table.concat(out, ", ")
end

-- Which devices' fingerprints the Signal sender takes, beside which approve
-- in Jevons: shown when they differ (a device removed in Jevons still
-- approves there, or a new one does not yet) and when the sender's list
-- changed. The first list is installed at the Mac, each key compared with
-- the one its device shows. After it, a device is taken off the list on the
-- fingerprint of one that approves there, and a device is added only with
-- both that fingerprint and the owner at the Mac, where the new key is
-- compared: one tap never lets a key in.
local function approvers_card(a: any): any
	local k = APPROVERS_ID
	local rows: { any } = {}
	table.insert(rows, words("Which devices' fingerprints approve Signal messages.", { id = "outbound.kind." .. k, font = { size = 17, weight = "semibold" } }))
	if type(a.notice) == "string" and a.notice ~= "" then
		table.insert(rows, words(a.notice, { id = "outbound.notice." .. k, color = "red" }))
		table.insert(rows, decide.row({ { type = "button", id = SEEN, title = "I have seen this", style = "bordered", disabled = busy[k] == true } }, { id = "outbound.seenrow." .. k }))
	end
	-- Before the sender is installed (or while it is too old), what is wrong
	-- comes first: the steps below only work once it is put right.
	local problem_first = #a.installed == 0 and type(a.problem) == "string" and a.problem ~= ""
	if problem_first then
		table.insert(rows, words(a.problem, { id = "outbound.failed." .. k, color = "red" }))
	end
	listed_rows(rows, "outbound.installed", "The Signal sender on the Mac takes", a.installed, "No device yet: nothing can be sent or verified.")
	listed_rows(rows, "outbound.wanted", "Jevons has enrolled", a.wanted, "No device.")
	if #a.extra > 0 then
		table.insert(rows, words(names(a.extra) .. (if #a.extra == 1 then " still approves" else " still approve")
			.. " Signal messages at the sender, but no longer in Jevons. Until the sender's list is changed, that fingerprint key can still send.",
			{ id = "outbound.extra." .. k, color = "red" }))
	end
	if #a.missing > 0 and #a.installed > 0 then
		table.insert(rows, words(names(a.missing) .. " can approve in Jevons, but not yet Signal messages.", { id = "outbound.missing." .. k }))
	end
	local differs = type(a.subject) == "string" and a.subject ~= ""
	local buttons: { any } = {}
	if #a.installed == 0 and #a.wanted > 0 then
		table.insert(rows, words("This is a one-time step at the Mac, in a terminal:", { id = "outbound.firststep." .. k }))
		table.insert(rows, sent_box("outbound.command." .. k, "Run on the Mac",
			"~/.local/bin/jevons-standalone outbound approvers | sudo -u signalhelper /usr/local/libexec/signal-helper install-approvers"))
		table.insert(rows, words("It shows each device's key and asks you to confirm. Compare each with the key that device itself shows (Show this device's key, below, on each one), not with anything else the Mac prints.",
			{ id = "outbound.compare." .. k, color = "secondary", font = { size = 13 } }))
	elseif differs then
		local cannot = stepup.cannot()
		local adds = #a.missing > 0
		if adds then
			table.insert(rows, words("Adding a device takes two things: your fingerprint here, and you at the Mac. Start at the Mac, in a terminal:",
				{ id = "outbound.addstep." .. k }))
			table.insert(rows, sent_box("outbound.command." .. k, "Run on the Mac", "~/.local/bin/jevons-standalone outbound install-approvers"))
			-- The comparison that matters is here, before the fingerprint: the
			-- lines the host draws then mark each key the sender does not hold
			-- yet, composed again by the sender from its own list.
			table.insert(rows, words("Before your fingerprint here, open this card on the new device and tap Show this device's key. The screen before your fingerprint shows its key marked NEW: every group must match the new device's own screen, not anything the Mac prints. If any group differs, cancel. Then the Mac asks for Touch ID and shows the key once more.",
				{ id = "outbound.compare." .. k, color = "secondary", font = { size = 13 } }))
		end
		if a.can_approve == 1 and cannot == nil then
			table.insert(buttons, stepup.button({ type = "button", id = APPROVERS, title = if adds then "Approve this list for the Mac with fingerprint" else "Make the sender's list this: approve with fingerprint",
				style = "prominent", disabled = busy[k] == true }))
		else
			table.insert(rows, words("Changing the sender's list takes the fingerprint of a device that already approves there"
				.. (if #a.installed > 0 then ": " .. names(a.installed) .. "." else "."), { id = "outbound.cannot." .. k }))
		end
	end
	if stepup.can_show_key() then
		table.insert(buttons, { type = "button", id = SHOWKEY, title = "Show this device's key", style = "bordered" })
	end
	if #buttons > 0 then
		table.insert(rows, decide.row(buttons, { id = "outbound.buttons." .. k }))
	end
	if type(a.pending) == "string" and a.pending ~= "" then
		table.insert(rows, words(a.pending, { id = "outbound.pending." .. k }))
	end
	if not problem_first and type(a.problem) == "string" and a.problem ~= "" then
		table.insert(rows, words(a.problem, { id = "outbound.failed." .. k, color = "red" }))
	end
	if results[k] then
		table.insert(rows, words(results[k], { id = "outbound.result." .. k, color = "red" }))
	end
	if busy[k] then
		table.insert(rows, { type = "progress", id = "outbound.busy." .. k, title = "Waiting for your fingerprint…" })
	end
	if problem[k] then
		table.insert(rows, words(problem[k], { id = "outbound.problem." .. k, color = "red" }))
	end
	return { type = "vstack", id = "outbound.card." .. k, padding = { 12, 16 }, spacing = 10, background = "background", corner = 12, children = rows }
end

-- Whether the card under this topic draws its own Dismiss.
function M.has_dismiss(id: string): boolean
	local m = string.match(id, MESSAGE)
	local row = if m then messages[m] else nil
	if row == nil then return false end
	return (undelivered(row))
end

-- The card under this topic, or nil. Nothing of a message, a person or who
-- approves is drawn in read-only mode, or on a device the service gave no
-- row to (one that is not enrolled to approve): the topic alone says that
-- something waits.
function M.topic(id: string): any?
	if not loaded then
		M.refresh()
	end
	if S.read_only then
		return nil
	end
	if id == APPROVERS_TOPIC then
		return if approvers ~= nil then approvers_card(approvers) else nil
	end
	local c = string.match(id, CONTACT)
	if c ~= nil then
		local row = contacts[c]
		if row == nil then
			return nil
		end
		return contact_card(row)
	end
	local m = string.match(id, MESSAGE)
	if m == nil or messages[m] == nil then
		return nil
	end
	return message_card(messages[m])
end

return M
