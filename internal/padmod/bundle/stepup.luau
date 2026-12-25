--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Step-up (docs/design/step-up.md): an especially unsafe action waits for
-- the owner's fingerprint. The service writes each waiting approval as a
-- step_up row (what is asked, the requester's own words, the exact text to
-- sign) and raises a topic for it; this draws the card inside that topic,
-- with Approve with fingerprint and Refuse.
--
-- Approving is the host's: host.step_up_sign shows the system's fingerprint
-- prompt, with the line it reads out of the text it is about to sign, and
-- signs with a key that never leaves the device's secure hardware. This
-- module only starts the prompt and writes what came back as this device's
-- own fact (step_up_answer). It holds no key and can approve nothing: the
-- service takes an approval only when the signature verifies with the key
-- this device enrolled, and says why not otherwise (step_up_result).
--
-- The device's key is a fact too, and it is the host's, not this module's:
-- the service says what the key must be made for (step_up_device's
-- enrol_challenge), the host reads that itself when this module calls
-- host.step_up_key (this module hands it no words to make a key for), and the
-- host makes the key in the device's secure hardware and writes it, with
-- the hardware's own proof of it, where a bundle cannot write (pad_state).
-- Nothing this module writes is taken as a key.

local facts = require("facts")
local json = require("json")
local S = require("state")
local decide = require("decide")

local M = {}

-- How long a refusal's toast stays: long enough to read a sentence or two.
local REFUSAL_SECONDS = 10

local APPROVE = "stepup.approve."
local REFUSE = "stepup.refuse."
-- A warning that the devices that approve changed: its topic, the button
-- that dismisses it, and the id its dismissal is written under. Dismissing
-- one takes a fingerprint, like an approval: this device makes a challenge
-- that names the warning (action dismiss-warning, with the subject and the
-- prompt the service wrote in step_up_warning), the host shows it and signs
-- it, and the service takes the warning down only on that signature.
local WARNING = "^context:stepup/key%-([A-Za-z0-9_-]+)$"
local SEEN = "stepup.seen."
-- The newest answers this device keeps.
local KEPT = 20
-- How long a tap on Run on Mac has to be approved and reach the Mac.
M.RUN_LIFE_MS = 90000

-- What the replicas said at the last read: the waiting approvals by topic
-- id; whether this device may approve (state, approvers); why an approval of
-- this device's was not taken, by challenge id; this device's own answers.
local waiting: { [string]: any } = {}
local device: any = { state = "off", approvers = "" }
local results: { [string]: string } = {}
local answered: { [string]: string } = {}
-- The warnings still up, by id: what this device signs to dismiss each
-- (subject, prompt), and why it cannot (cannot; "" when it can).
local warnings: { [string]: any } = {}
-- By challenge id: the fingerprint prompt is up; the host's words for why
-- it did not sign.
local busy: { [string]: boolean } = {}
local problem: { [string]: string } = {}
-- This device's key: what the host last said of it, and whether it has
-- been asked for since the bundle loaded.
local key_problem: string? = nil
local key_code: string? = nil
-- The challenge the host was last asked to make a key for.
local key_asked: string? = nil
-- Whether the rows have been read since the bundle loaded. Until the first
-- read this module knows nothing, and must not say "this device does not
-- approve" on the strength of that.
local loaded = false

-- Every action a challenge may name, with the card's heading for it. A slug
-- made to look like one of these is not a challenge (the hosts and the
-- service hold the same list).
local KINDS: { [string]: string } = {
	publish = "Something on the Mac wants to publish, and what it would publish matches your sensitive terms.",
	["enrol-key"] = "A device wants its new fingerprint key trusted.",
	["run-on-mac"] = "Run this on the Mac.",
	["dismiss-warning"] = "Dismiss a warning that the devices that approve changed.",
	["pair-device"] = "A device paired on the Mac wants chat with your agents.",
	["forget-key"] = "Something on the Mac wants a device's fingerprint key forgotten.",
	["send-message"] = "Send a message to a person.",
	["verify-contact"] = "Trust a person Jevons may message.",
	["signal-approvers"] = "Change which devices approve Signal messages.",
}

-- A challenge's own fields, read out of the text that is signed, or nil for
-- a text that is not the form: the magic line, then action, subject,
-- summary, detail, nonce and expires. The host's parser is the strict one
-- (it refuses to sign anything else); this one is so the card draws what is
-- asked from the signed text and not from a column beside it.
local FIELDS = { "action", "subject", "summary", "detail", "nonce", "expires" }
function M.parse(challenge: any): any?
	if type(challenge) ~= "string" then
		return nil
	end
	local lines = string.split(challenge, "\n")
	if #lines ~= #FIELDS + 2 or lines[1] ~= "jevons-step-up/1" or lines[#lines] ~= "" then
		return nil
	end
	local c: any = {}
	for i, name in FIELDS do
		local prefix = name .. "="
		local line = lines[i + 1]
		if string.sub(line, 1, #prefix) ~= prefix or #line == #prefix then
			return nil
		end
		c[name] = string.sub(line, #prefix + 1)
	end
	if not string.match(c.detail, "^[0-9a-f]+$") or #c.detail ~= 64 or not string.match(c.expires, "^[1-9][0-9]*$") then
		return nil
	end
	if KINDS[c.action] == nil then
		-- Not an action this card has a heading for: not a challenge.
		return nil
	end
	c.expires = tonumber(c.expires)
	return c
end

-- The detail of a challenge that has none (a tap on Run on Mac), as the
-- service writes it, and its SHA-256 as the challenge holds it.
M.NO_DETAIL = "[]"
M.NO_DETAIL_DIGEST = "4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945"

local function can_sign(): boolean
	local h: any = host
	return type(h.step_up_sign) == "function" and type(h.step_up_key) == "function"
end

-- Asks the host to have a key made for the challenge the service asks of
-- this device, and to tell the service of it. Making the key needs no
-- fingerprint, only that the device has one. The host is asked once for
-- each challenge, and again when it says its key is gone (again).
local function offer_key(again: boolean?)
	local challenge = device.enrol_challenge
	if not can_sign() or type(challenge) ~= "string" or challenge == "" or (key_asked == challenge and not again) then
		return
	end
	key_asked = challenge
	local h: any = host
	-- The host reads what the key is made for from the service's row itself:
	-- this module does not hand it the words, so it cannot have a key remade
	-- for words of its own.
	local started = pcall(h.step_up_key, function(r: any)
		if type(r) == "table" and type(r.public_key) == "string" and r.public_key ~= "" then
			key_problem, key_code = nil, nil
		else
			key_code = if type(r) == "table" and type(r.code) == "string" then r.code else "unavailable"
			key_problem = if type(r) == "table" and type(r.problem) == "string" and r.problem ~= "" then r.problem
				else "This device could not make a fingerprint key."
		end
		host.invalidate()
	end)
	if not started then
		key_code, key_problem = "unavailable", "This device could not make a fingerprint key."
	end
end

-- Reads the rows again. A replica without the tables (an older service)
-- has no approvals and this device approves nothing.
function M.refresh()
	local h: any = host
	loaded = true
	waiting, results, answered, warnings = {}, {}, {}, {}
	device = { state = "off", approvers = "" }
	if type(h.chat_query) ~= "function" then
		return
	end
	local ok, rows = pcall(h.chat_query, "SELECT state, key_name, approvers, enrol_challenge, problem FROM step_up_device WHERE pk = 1", {})
	if ok and type(rows) == "table" and type(rows[1]) == "table" and type(rows[1].state) == "string" then
		device = rows[1]
	end
	ok, rows = pcall(h.chat_query,
		"SELECT id, action, summary, detail, challenge, expires, can_approve, topic_id FROM step_up WHERE status = 'pending' ORDER BY pk", {})
	local live: { [string]: boolean } = {}
	if ok and type(rows) == "table" then
		for _, r in rows do
			-- What the card says is asked is read out of the text that is
			-- signed. A row whose text is not a challenge, or is another
			-- request's, is drawn as one that cannot be approved.
			local signed = M.parse(r.challenge)
			if type(r.id) == "string" and type(r.topic_id) == "string" then
				r.malformed = signed == nil or signed.nonce ~= r.id or type(r.detail) ~= "string"
				if not r.malformed then
					r.action, r.summary, r.expires = signed.action, signed.summary, signed.expires
					-- The text the host checks against the challenge's digest,
					-- and the same text as the lines this card draws.
					r.shown = r.detail
					local got, lines = pcall(json.decode, r.detail)
					r.malformed = not got or type(lines) ~= "table"
					r.detail = if r.malformed then {} else lines
				else
					r.action, r.summary, r.detail, r.shown, r.expires = "", "", {}, "", 0
				end
				waiting[r.topic_id] = r
				live[r.id] = true
			end
		end
	end
	ok, rows = pcall(h.chat_query, "SELECT id, problem FROM step_up_result", {})
	if ok and type(rows) == "table" then
		for _, r in rows do
			if type(r.id) == "string" and type(r.problem) == "string" then
				results[r.id] = r.problem
			end
		end
	end
	ok, rows = pcall(h.chat_query, "SELECT id, subject, prompt, cannot FROM step_up_warning", {})
	if ok and type(rows) == "table" then
		for _, r in rows do
			if type(r.id) == "string" and type(r.subject) == "string" and type(r.prompt) == "string" then
				warnings[r.id] = r
			end
		end
	end
	for _, r in facts.query("SELECT id, decision FROM step_up_answer", {}) or {} do
		if type(r.id) == "string" and type(r.decision) == "string" then
			answered[r.id] = r.decision
		end
	end
	for id in busy do
		if string.sub(id, 1, 4) == "key-" then
			-- A dismissal in flight belongs to its warning. Once the warning
			-- is gone (dismissed on another pad, or aged out) nothing will
			-- clear it, and a warning that came back under the same id would
			-- wait on a fingerprint that is not being asked for.
			if warnings[string.sub(id, 5)] == nil then busy[id] = nil end
		elseif not live[id] then
			busy[id] = nil
		end
	end
	for id in problem do
		-- A warning's dismissal (key-…) is no challenge: its problem stays.
		if not live[id] and string.sub(id, 1, 4) ~= "key-" then problem[id] = nil end
	end
	-- A device the service lists, and holds no key of, has one made for the
	-- challenge the service asks: once for each challenge.
	if device.state == "waiting" then
		offer_key()
	end
end

-- How many approvals wait (for tests).
function M.pending(): number
	local n = 0
	for _ in waiting do
		n += 1
	end
	return n
end

-- Why this device cannot approve with a fingerprint now, in the owner's
-- words, or nil when it can.
function M.cannot(): string?
	if not loaded then
		-- A bundle that has just loaded is asked before any change to the
		-- chat replica has made it read.
		M.refresh()
	end
	if not can_sign() then
		return "Jevons on this device is too old to approve with a fingerprint. Update the app."
	elseif key_code == "no_biometric" then
		return "This device has no fingerprint or face set up, so it cannot approve. Add one in the device's settings."
	elseif key_problem ~= nil then
		return key_problem
	elseif device.state == "off" then
		return "This device is not one that approves with a fingerprint."
	elseif type(device.problem) == "string" and device.problem ~= "" then
		-- The Mac's own words for why this device's key was not taken.
		return device.problem
	elseif device.state == "waiting" then
		return "This device's fingerprint key has not reached the Mac yet. Try again in a moment."
	elseif device.state == "approval" then
		return "This device's fingerprint key has to be approved on a device that already approves, before it can approve here."
	elseif device.state == "changed" then
		return "This device's fingerprints changed, so it made a new key. Approve that key on another device, or run jevons stepup forget on the Mac."
	elseif device.state ~= "enrolled" then
		return "This device cannot approve with a fingerprint."
	end
	return nil
end

-- The line Settings shows under Devices for a device named to approve: that
-- it approves, and with which key, or why it does not (the Mac's words for
-- why its key was not taken among them), so a refused enrolment is seen
-- without an approval to wait for. nil on a device that is not one.
function M.settings_row(): any?
	local why = M.cannot()
	if device.state == "off" or device.state == nil then
		return nil
	end
	local text = "This device approves with your fingerprint"
	if why ~= nil then
		text = "This device is named to approve with your fingerprint, and cannot yet. " .. why
	elseif type(device.key_name) == "string" and device.key_name ~= "" then
		text ..= " (key " .. string.sub(device.key_name, 1, 16) .. ")."
	else
		text ..= "."
	end
	return { type = "text", id = "devicesStepUp", text = text, color = if why ~= nil then "red" else "secondary", font = { size = 13 } }
end

-- The button under Settings > Connections > Devices that has this device
-- show its own key: always there when the host can (not only while the
-- Signal approvers card is up), so the key can be compared at any time. The
-- action is the one outbound.luau's card uses (outbound.approvers.key,
-- stepup.show_key): the host draws the key from its own key. nil on a host
-- that cannot show one.
function M.settings_key(): any?
	if not M.can_show_key() then
		return nil
	end
	return { type = "button", id = "outbound.approvers.key", title = "Show this device's key", style = "bordered" }
end

-- The devices that can approve now, as the service names them.
function M.approvers(): string
	return if type(device.approvers) == "string" then device.approvers else ""
end

-- The text of a challenge this device makes itself, for an action the owner
-- starts here (Run on Mac). The service parses exactly this form.
function M.challenge(action: string, subject: string, summary: string, nonce: string, expires: number): string
	return "jevons-step-up/1\naction=" .. action .. "\nsubject=" .. subject .. "\nsummary=" .. summary
		.. "\ndetail=" .. M.NO_DETAIL_DIGEST .. "\nnonce=" .. nonce .. "\nexpires=" .. string.format("%d", expires) .. "\n"
end

-- The text of a challenge this device makes for an action whose words the
-- service wrote with detail lines (an outbound message, outbound.luau):
-- digest is the SHA-256 the service gave for exactly those lines, which the
-- host checks against the lines it is handed before it signs.
function M.challenge_for(action: string, subject: string, summary: string, digest: string, nonce: string, expires: number): string
	return "jevons-step-up/1\naction=" .. action .. "\nsubject=" .. subject .. "\nsummary=" .. summary
		.. "\ndetail=" .. digest .. "\nnonce=" .. nonce .. "\nexpires=" .. string.format("%d", expires) .. "\n"
end

-- Whether the host can show this device's own key (host.step_up_show_key).
function M.can_show_key(): boolean
	local h: any = host
	return type(h.step_up_show_key) == "function"
end

-- Has the host show the name of this device's fingerprint key, in its own
-- drawing: the SHA-256 of the key, which the owner compares with the one a
-- program on the Mac says it is about to trust. This module is given
-- nothing of it and draws none of it, so a bundle cannot show another.
function M.show_key()
	local h: any = host
	if type(h.step_up_show_key) == "function" then
		pcall(h.step_up_show_key)
	end
end

-- The controls that may end in the fingerprint prompt, by id (M.button).
local controls: { [string]: boolean } = {}

-- A button whose tap may end in the fingerprint prompt says so here, where it
-- is made, from the same test that offers the tap: it is drawn with the
-- fingerprint mark in its corner (icons.luau), and it is the only kind of
-- control sign takes. A new approval path cannot ask for a fingerprint
-- without one, so it cannot be left unmarked.
function M.button(spec: any): any
	spec.fingerprint = true
	controls[spec.id] = true
	return spec
end

-- Shows the fingerprint prompt for the challenge and calls done with the
-- signature, or with nil and why not ("" when the owner cancelled). shown is
-- the text of the detail lines drawn beside the summary (M.NO_DETAIL for
-- none): the host signs only a challenge that holds that text's digest.
-- control is the id of the button the owner tapped, made by M.button.
function M.sign(control: string, challenge: string, shown: string, after: (string?, string?) -> ())
	local h: any = host
	-- A refusal is said aloud as well as kept by the caller under its button:
	-- in a short window the button's card can be scrolled past its own line.
	-- A cancel ("") is the owner's own act and is left to the caller.
	local function done(signature: string?, why: string?)
		if why ~= nil and why ~= "" then
			S.show_toast(why, true, REFUSAL_SECONDS)
		end
		after(signature, why)
	end
	if not controls[control] then
		done(nil, "This button was not set up to ask for a fingerprint.")
		return
	end
	if not can_sign() then
		done(nil, M.cannot())
		return
	end
	local started = pcall(h.step_up_sign, challenge, shown, function(r: any)
		if type(r) == "table" and type(r.signature) == "string" and r.signature ~= "" then
			done(r.signature, nil)
			return
		end
			if type(r) == "table" and r.code == "rekeyed" then
				-- The device's fingerprints changed, so its key is dead: the
				-- host makes a new one and tells the service, which says what
				-- happens next.
				offer_key(true)
			end
		if type(r) == "table" and r.cancelled == true then
			done(nil, "")
		else
			local why = if type(r) == "table" and type(r.problem) == "string" and r.problem ~= "" then r.problem
				else "The fingerprint approval did not finish. Try again."
			if type(r) == "table" and r.code == "invalid" then
				-- This module read the challenge and the app did not: the app
				-- may predate the kind of approval asked for.
				why ..= " If Jevons on this device is older than the Mac's, update it and approve again."
			end
			done(nil, why)
		end
	end)
	if not started then
		done(nil, "This device could not ask for a fingerprint.")
	end
end

local function find(id: string): any?
	for _, c in waiting do
		if c.id == id then
			return c
		end
	end
	return nil
end

-- Writes this device's decision. An approval carries the signature; the
-- Dismiss of a warning carries the challenge this device made for it too.
local function answer(id: string, decision: string, signature: string, challenge: string?): boolean
	local ok = facts.exec([[INSERT INTO step_up_answer (id, decision, signature, challenge, at) VALUES (?, ?, ?, ?, ?)
	ON CONFLICT(id) DO UPDATE SET decision = excluded.decision, signature = excluded.signature, challenge = excluded.challenge, at = excluded.at]],
		{ id, decision, signature, challenge or "", facts.choice_ms() })
	if ok then
		facts.exec("DELETE FROM step_up_answer WHERE pk <= (SELECT max(pk) FROM step_up_answer) - ?", { KEPT })
		answered[id] = decision
	end
	return ok
end

-- A widget fired; true when it was one of this module's.
function M.action(id: string): boolean
	if string.sub(id, 1, #SEEN) == SEEN then
		local w = string.sub(id, #SEEN + 1)
		if string.match("context:stepup/key-" .. w, WARNING) == nil then
			return true
		end
		local k = "key-" .. w
		local row = warnings[w]
		-- What cannot be dismissed here has no button; the card says why.
		if busy[k] or row == nil or row.cannot ~= "" or M.cannot() ~= nil then
			return true
		end
		if not facts.ready() then
			problem[k] = "This device can't answer the Mac yet."
			host.invalidate()
			return true
		end
		problem[k] = nil
		-- The fingerprint is on this warning: the challenge names it, in
		-- the words the service gave, and lives as long as a tap does.
		local h: any = host
		local nonce = "w" .. string.gsub(h.request_id(), "-", "")
		local challenge = M.challenge("dismiss-warning", row.subject, row.prompt, nonce, facts.now_ms() + M.RUN_LIFE_MS)
		busy[k] = true
		M.sign(id, challenge, M.NO_DETAIL, function(signature: string?, why: string?)
			busy[k] = nil
			if signature then
				if not answer(k, "seen", signature, challenge) then
					problem[k] = "Couldn't tell the Mac. Try again."
				end
			elseif why ~= nil and why ~= "" then
				problem[k] = why
			end
			host.invalidate()
		end)
		host.invalidate()
		return true
	end
	for _, prefix in { APPROVE, REFUSE } do
		if string.sub(id, 1, #prefix) == prefix then
			local c = find(string.sub(id, #prefix + 1))
			if c == nil or busy[c.id] then
				return true
			end
			if not facts.ready() then
				problem[c.id] = "This device can't answer the Mac yet."
				return true
			end
			problem[c.id] = nil
			if prefix == REFUSE then
				if not answer(c.id, "refuse", "") then
					problem[c.id] = "Couldn't tell the Mac. Try again."
				end
				host.invalidate()
				return true
			end
			if c.can_approve ~= 1 or c.malformed or M.cannot() ~= nil then
				return true
			end
			busy[c.id] = true
			local cid = c.id
			M.sign(id, c.challenge, c.shown, function(signature: string?, why: string?)
				busy[cid] = nil
				if signature then
					if not answer(cid, "approve", signature) then
						problem[cid] = "Couldn't tell the Mac. Try again."
					end
				elseif why ~= nil and why ~= "" then
					problem[cid] = why
				end
				host.invalidate()
			end)
			return true
		end
	end
	return false
end

local function words(s: string, extra: any?): any
	local node: any = { type = "text", text = s, font = { size = 15 }, max_width = "infinity", frame_align = "leading" }
	for k, v in (extra or {}) do
		node[k] = v
	end
	return node
end

-- What a requester wrote, set apart from the card's own words: no control
-- character, bidi override or zero-width character survives, so it cannot
-- pass as Jevons's or hide what it says.
local function clean(s: any): string
	local text = if type(s) == "string" then s else ""
	text = string.gsub(text, "\226\128[\168\169]", " ") -- U+2028, U+2029
	text = string.gsub(text, "\226\128[\170-\174]", "") -- U+202A–202E
	text = string.gsub(text, "\226\129[\166-\169]", "") -- U+2066–2069
	text = string.gsub(text, "\226\128[\139-\143]", "") -- U+200B–200F
	text = string.gsub(text, "\216\156", "") -- U+061C
	text = string.gsub(text, "\239\187\191", "") -- U+FEFF
	text = string.gsub(text, "%c+", " ")
	return (string.gsub(text, "^%s*(.-)%s*$", "%1"))
end

local function box(id: string, caption: string, said: any): any
	return {
		type = "vstack",
		spacing = 4,
		align = "leading",
		max_width = "infinity",
		children = {
			words(clean(caption), { font = { size = 12, weight = "semibold" }, color = "secondary" }),
			words(clean(said), { id = id, font = { size = 15, design = "mono" }, background = "#EEF2F7", color = "#111827", corner = 8, padding = { 8, 10 } }),
		},
	}
end

-- The card of the approval that waits under this topic, or nil.
function M.topic(id: string): any?
	if not loaded then
		M.refresh()
	end
	local w = string.match(id, WARNING)
	if w ~= nil then
		-- The warning's words are the topic's summary, drawn above this. It
		-- stays until the owner dismisses it here.
		if S.read_only then
			return nil
		end
		local k = "key-" .. w
		local rows: { any } = {}
		local row = warnings[w]
		local cannot = M.cannot()
		if results[k] then
			-- The Mac did not take this device's dismissal, and says why.
			table.insert(rows, words(results[k], { id = "stepup.result." .. k, color = "red" }))
		elseif answered[k] == "seen" and not busy[k] then
			table.insert(rows, { type = "progress", id = "stepup.sent." .. k, title = "Dismissed here. Telling the Mac…" })
		end
		if row == nil then
			table.insert(rows, words("Dismissing this takes a fingerprint, and the Mac has not said what to sign for it yet.", { id = "stepup.cannot." .. k }))
		elseif row.cannot ~= "" then
			-- Not this device's to dismiss (it has no key enrolled, or the
			-- warning is about it). There is no button here that would do
			-- nothing: the Mac's words say which device to dismiss it on, by
			-- name, and they are the card's instruction.
			table.insert(rows, words(row.cannot, { id = "stepup.cannot." .. k, font = { size = 15, weight = "semibold" } }))
		elseif cannot ~= nil then
			table.insert(rows, words("Dismissing this takes a fingerprint. " .. cannot, { id = "stepup.cannot." .. k }))
		elseif results[k] or answered[k] ~= "seen" or busy[k] then
			table.insert(rows, decide.row({ M.button({ type = "button", id = SEEN .. w, title = "Dismiss with fingerprint", style = "bordered", disabled = busy[k] == true }) },
				{ id = "stepup.buttons." .. k }))
		end
		if busy[k] then
			table.insert(rows, { type = "progress", id = "stepup.busy." .. k, title = "Waiting for your fingerprint…" })
		end
		if problem[k] then
			table.insert(rows, words(problem[k], { id = "stepup.problem." .. k, color = "red" }))
		end
		return { type = "vstack", id = "stepup.card." .. k, spacing = 10, children = rows }
	end
	local c = waiting[id]
	if c == nil or S.read_only then
		return nil
	end
	local k = c.id
	local rows: { any } = {}
	if c.malformed then
		-- Nothing of it is shown as what is asked: it cannot be read out of
		-- a text a device would sign.
		table.insert(rows, words("An approval is asked for, and this device cannot read what it is.", { id = "stepup.kind." .. k, font = { size = 17, weight = "semibold" } }))
		table.insert(rows, words("It cannot be approved here. Refuse it, or let it lapse.", { id = "stepup.cannot." .. k }))
		table.insert(rows, decide.row({ { type = "button", id = REFUSE .. k, title = "Refuse", style = "bordered", role = "destructive", disabled = answered[k] == "refuse" } }, { id = "stepup.buttons." .. k }))
		if problem[k] then
			table.insert(rows, words(problem[k], { id = "stepup.problem." .. k, color = "red" }))
		end
		return { type = "vstack", id = "stepup.card." .. k, padding = { 12, 16 }, spacing = 10, background = "background", corner = 12, children = rows }
	end
	table.insert(rows, words(KINDS[c.action], { id = "stepup.kind." .. k, font = { size = 17, weight = "semibold" } }))
	table.insert(rows, box("stepup.summary." .. k, "What your fingerprint approves", c.summary))
	for i, line in c.detail do
		if type(line) == "table" then
			-- A line is a text, words that run over lines, or a picture. The
			-- host draws all three before the fingerprint, from the same text.
			local said = if type(line.text) == "string" then line.text elseif type(line.block) == "string" then line.block
				else "A picture. It is drawn on the next screen, before your fingerprint."
			table.insert(rows, box("stepup.detail." .. k .. "." .. i, line.label, said))
		end
	end
	local left = if type(c.expires) == "number" then math.ceil((c.expires - facts.now_ms()) / 60000) else 0
	table.insert(rows, words(if left > 1 then "It waits " .. left .. " more minutes, then lapses with nothing approved."
		else "It lapses within a minute, with nothing approved.", { id = "stepup.lapse." .. k, color = "secondary", font = { size = 13 } }))
	local sent = answered[k]
	local cannot = M.cannot()
	local can = c.can_approve == 1 and cannot == nil
	if results[k] then
		table.insert(rows, words(results[k], { id = "stepup.result." .. k, color = "red" }))
	elseif sent == "approve" then
		table.insert(rows, { type = "progress", id = "stepup.sent." .. k, title = "Approved here. Telling the Mac…" })
	elseif sent == "refuse" then
		table.insert(rows, { type = "progress", id = "stepup.sent." .. k, title = "Refused here. Telling the Mac…" })
	end
	if not can then
		local why = cannot
		if why == nil then
			why = "This device cannot approve this one."
		end
		local others = M.approvers()
		if c.action == "enrol-key" and cannot == nil then
			why = "A device cannot approve its own new key."
		end
		if others ~= "" and (device.state == "off" or device.state == "waiting" or device.state == "approval") then
			-- A pad with no key enrolled (every kind of card: an approval, a
			-- pairing, a key's enrolment). Where to go comes first, by the
			-- name of each device that approves; this pad is never one of
			-- them. (One whose key changed still holds its old one on the Mac,
			-- and may be named there: it keeps the words below.)
			table.insert(rows, words("Approve this on " .. string.gsub(others, ", ", " or ") .. ". " .. why .. " It can be refused here.",
				{ id = "stepup.cannot." .. k, font = { size = 15, weight = "semibold" } }))
		else
			table.insert(rows, words(why .. (if others ~= "" then " It can be approved on: " .. others .. "." else ""), { id = "stepup.cannot." .. k }))
		end
	end
	local buttons: { any } = {}
	if can then
		table.insert(buttons, M.button({ type = "button", id = APPROVE .. k, title = "Approve with fingerprint", style = "prominent", disabled = busy[k] == true or sent == "refuse" }))
	end
	table.insert(buttons, { type = "button", id = REFUSE .. k, title = "Refuse", style = "bordered", role = "destructive", disabled = busy[k] == true or sent == "refuse" })
	table.insert(rows, decide.row(buttons, { id = "stepup.buttons." .. k }))
	if busy[k] then
		table.insert(rows, { type = "progress", id = "stepup.busy." .. k, title = "Waiting for your fingerprint…" })
	end
	if problem[k] then
		table.insert(rows, words(problem[k], { id = "stepup.problem." .. k, color = "red" }))
	end
	return { type = "vstack", id = "stepup.card." .. k, padding = { 12, 16 }, spacing = 10, background = "background", corner = 12, children = rows }
end

return M
