--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Open on Mac (docs/design/open-on-mac.md): under a shell block of a topic's
-- detail, a button that has the Mac open a new cmux workspace and run the
-- block there. When cmux doesn't respond the pad says so, and a tap asks again. A block the Overseer marked type-only is not run: it is typed in at
-- the prompt for the owner to read and run, and put on the Mac's clipboard,
-- and its button says so.
--
-- The service says which blocks this device may offer (terminal_block, in
-- the chat database of a device allowed to, for topics of the Overseer's
-- file and the commands of tools' notices), with their words, whether a tap runs them (run), and their
-- digest, which covers both. A block is offered only when the words drawn
-- here are those words exactly. A tap writes one fact, which
-- block, the digest of the words shown, and whether the button said it runs
-- them (terminal_request); it never carries the words, and without run the
-- service only types them. The service answers it once (terminal_open), says where
-- it opened and how the command ended once the owner has run it
-- (terminal_run), and what is drawn under the button is that. Nothing else
-- is kept.
--
-- A command is run only with the owner's fingerprint on that tap
-- (stepup.luau, docs/design/step-up.md): the tap shows the device's
-- fingerprint prompt, with the line the service wrote for the block, and the
-- request carries the host's signature over the block's digest and the
-- request's id. A device that cannot sign draws the button as Open on Mac,
-- says why, and only asks for the words to be typed.

local facts = require("facts")
local S = require("state")
local stepup = require("stepup")

local M = {}

local ACTION = "topics.mac"
local DONE_PREFIX = "command-done:"
local BUTTON_GAP = 16
local send_done: ((any) -> boolean)? = nil
local done_status: ((string, string) -> any?)? = nil

function M.attach(send: (any) -> boolean, status: (string, string) -> any?)
	send_done, done_status = send, status
end
-- The newest requests this device keeps; older ones go, and the service
-- drops its answers to them.
local KEPT = 20
local TOUCH_MIN = 44

-- What the replicas said at the last read: the blocks that may be offered,
-- by key; this device's latest request for each; the service's answers by
-- request id. bound is what each drawn button names.
local blocks: { [string]: any } = {}
local outstanding: { [string]: { [string]: boolean } } = {}
local latest: { [string]: any } = {}
local answers: { [string]: any } = {}
local runs: { [string]: any } = {}
local bound: { [string]: any } = {}
-- The blocks whose fingerprint prompt is up, by key.
local signing: { [string]: boolean } = {}
-- Why the last tap on a block did not run it, by key: it stays under the
-- button until the next tap. A toast alone is gone in seconds, and these are
-- sentences the owner has to act on (a window over the button, split screen).
local refused: { [string]: { hash: string, why: string } } = {}

-- Names one block, and is both the lookup key and the tail of its button's
-- id. Each part is written with its length first, so no topic, question id
-- or number can run into its neighbour: topic "proj", part "q#2" and topic
-- "proj#q", part "2" are two names, which a separator would have made one.
local function key(topic: string, part: string, n: number): string
	return #topic .. ":" .. topic .. ":" .. #part .. ":" .. part .. ":" .. tostring(n)
end

-- Reads the tables again. A table that is not there (an older
-- service, an older host) is read as empty: no button is drawn.
function M.read()
	blocks, answers, latest, runs, outstanding = {}, {}, {}, {}, {}
	local h: any = host
	if not h.chat_query then
		return
	end
	-- A service that predates `run` knew only blocks that are typed, not run.
	-- One that predates `prompt` or `detail` has no words for the fingerprint
	-- prompt to show (the line, and the command whole under it), so nothing
	-- is run from here against it.
	local ok, rows = pcall(h.chat_query, "SELECT topic_id, part, n, text, hash, run, prompt, detail, detail_digest, done, completion_ref FROM terminal_block", {})
	if not ok then
		ok, rows = pcall(h.chat_query, "SELECT topic_id, part, n, text, hash, run, prompt, detail, detail_digest, done FROM terminal_block", {})
	end
	if not ok then
		ok, rows = pcall(h.chat_query, "SELECT topic_id, part, n, text, hash, run, prompt, detail, detail_digest FROM terminal_block", {})
	end
	if not ok then
		ok, rows = pcall(h.chat_query, "SELECT topic_id, part, n, text, hash, run, '' AS prompt, '' AS detail, '' AS detail_digest FROM terminal_block", {})
	end
	if not ok then
		ok, rows = pcall(h.chat_query, "SELECT topic_id, part, n, text, hash, 0 AS run, '' AS prompt, '' AS detail, '' AS detail_digest FROM terminal_block", {})
	end
	if ok and type(rows) == "table" then
		for _, r in rows do
			if type(r.topic_id) == "string" and type(r.part) == "string" and type(r.n) == "number" and type(r.text) == "string" and type(r.hash) == "string" then
				blocks[key(r.topic_id, r.part, r.n)] = { topic = r.topic_id, text = r.text, hash = r.hash, run = r.run == 1, done = r.done == 1, can_mark_done = r.done ~= nil, prompt = if type(r.prompt) == "string" then r.prompt else "",
					completion_ref = if type(r.completion_ref) == "string" and r.completion_ref ~= "" then r.completion_ref else DONE_PREFIX .. r.hash,
					detail = if type(r.detail) == "string" then r.detail else "", detail_digest = if type(r.detail_digest) == "string" then r.detail_digest else "" }
			end
		end
	end
	ok, rows = pcall(h.chat_query, "SELECT topic_id, part FROM terminal_command WHERE done = 0", {})
	if ok and type(rows) == "table" then
		for _, r in rows do
			if type(r.topic_id) == "string" and type(r.part) == "string" then
				local parts = outstanding[r.topic_id]
				if not parts then
					parts = {}
					outstanding[r.topic_id] = parts
				end
				parts[r.part] = true
			end
		end
	end
	ok, rows = pcall(h.chat_query, "SELECT request, state, problem FROM terminal_open", {})
	if ok and type(rows) == "table" then
		for _, r in rows do
			if type(r.request) == "string" then
				answers[r.request] = { state = r.state, problem = r.problem }
			end
		end
	end
	-- Absent from a service that predates it: where the words went is then
	-- Terminal, and nothing is said of how the command ended.
	ok, rows = pcall(h.chat_query, "SELECT request, via, note, ended, code, took, mode, completion_problem FROM terminal_run", {})
	if not ok then
		ok, rows = pcall(h.chat_query, "SELECT request, via, note, ended, code, took, mode FROM terminal_run", {})
	end
	if not ok then
		ok, rows = pcall(h.chat_query, "SELECT request, via, note, ended, code, took, 'type' AS mode FROM terminal_run", {})
	end
	if ok and type(rows) == "table" then
		for _, r in rows do
			if type(r.request) == "string" then
				runs[r.request] = r
			end
		end
	end
	local mine = facts.query("SELECT id, topic_id, part, n, hash, at FROM terminal_request ORDER BY pk", {})
	for _, r in mine or {} do
		if type(r.topic_id) == "string" and type(r.part) == "string" and type(r.n) == "number" then
			latest[key(r.topic_id, r.part, r.n)] = r
		end
	end
end

local function successful_run(k: string, hash: string): boolean
	local request = latest[k]
	local result = if request and request.hash == hash then runs[request.id] else nil
	return result ~= nil and type(result.ended) == "number" and result.ended > 0 and result.code == 0
		and (result.completion_problem == nil or result.completion_problem == "")
end

-- Which parts of this topic still have a shell block to run.
function M.outstanding(topic: string): { [string]: boolean }?
	return outstanding[topic]
end

-- A time the owner can read: "under a second", "12 s", "3 min 5 s".
local function took(ms: any): string
	local seconds = math.floor((if type(ms) == "number" then ms else 0) / 1000 + 0.5)
	if seconds < 1 then
		return "under a second"
	elseif seconds < 60 then
		return seconds .. " s"
	end
	return math.floor(seconds / 60) .. " min " .. seconds % 60 .. " s"
end

-- What the owner reads under the button about their last tap on it, and
-- whether it is a failure (drawn red).
local function describe(request: any): (string?, boolean)
	if not request then
		return nil, false
	end
	local a = answers[request.id]
	if not a then
		return "Asking the Mac…", false
	elseif a.state == "opening" then
		return "Opening on the Mac…", false
	elseif a.state == "opened" then
		local run = runs[request.id]
		-- Where it went and how it goes are only what the Mac's row says: with
		-- no row yet, nothing is guessed.
		if not run or type(run.via) ~= "string" or run.via == "" then
			return "Starting on the Mac…", false
		end
		local via = run.via
		-- Why it is not cmux (or not surely there) stays on the card however
		-- the command goes.
		local note = if run and type(run.note) == "string" and run.note ~= "" then " " .. run.note else ""
		if run and type(run.ended) == "number" and run.ended > 0 then
			if run.code == 0 then
				local said = "Ran in " .. via .. " on the Mac. It succeeded, in " .. took(run.took) .. "." .. note
				if type(run.completion_problem) == "string" and run.completion_problem ~= "" then
					return said .. " " .. run.completion_problem, true
				end
				return said, false
			end
			return "Ran in " .. via .. " on the Mac. It failed with exit status " .. tostring(run.code) .. ", after " .. took(run.took) .. "." .. note, true
		end
		if run and run.mode == "nodir" then
			return "Not run. The window on the Mac couldn't go to the topic's folder." .. note, true
		end
		if run and run.mode == "notrun" then
			return "Not run as shown. The shell on the Mac didn't run these words as they are here. Look there." .. note, true
		end
		local said: string
		if run.mode == "starting" then
			said = "Starting in " .. via .. " on the Mac…"
		elseif run.mode == "unheard" then
			said = "Opened in " .. via .. " on the Mac. Not heard yet whether it started. Look there."
		elseif run.mode == "run" then
			said = "Running in " .. via .. " on the Mac…"
		elseif run.mode == "held" then
			said = "Typed in " .. via .. " on the Mac, but it didn't start. Press Return there to run it."
		else
			said = "Opened in " .. via .. " on the Mac, not run. Press Return there to run it."
		end
		return said .. note, false
	elseif a.state == "refused" then
		local why = if type(a.problem) == "string" and a.problem ~= "" then a.problem else "The Mac didn't say why."
		return "Not opened. " .. why, true
	end
	return nil, false
end

-- Why a block the service would run cannot be run from this device, or nil
-- when a tap can ask for the fingerprint.
local function unsigned(offered: any): string?
	if offered.prompt == "" or offered.detail == "" or offered.detail_digest == "" then
		return "Jevons on the Mac is too old to check a fingerprint."
	end
	return stepup.cannot()
end

local function completion(topic: string, k: string, offered: any): (boolean, any?)
	if offered.done or (offered.run and successful_run(k, offered.hash)) then return true, nil end
	if not offered.run then return false, nil end
	local status = if offered.can_mark_done and done_status then done_status(topic, offered.completion_ref) else nil
	return status ~= nil and (status.waiting == true or status.landed == true), status
end

-- Only explicit completion answers stand in for Done. A bare "Yes" can
-- mean permission to start, and "Not installed" reports a different outcome.
local COMPLETED_ANSWERS = {
	done = true, installed = true, completed = true, ["already done"] = true,
	["already installed"] = true, ["it works"] = true, ["yes it works"] = true,
}

local function has_completion_answer(options: { any }?): boolean
	for _, option in options or {} do
		for _, words in { option.label, option.send } do
			if type(words) == "string" then
				local key = string.lower(words):gsub("%p", " "):gsub("%s+", " "):match("^%s*(.-)%s*$")
				if key and COMPLETED_ANSWERS[key] then return true end
			end
		end
	end
	return false
end

-- The function markdown.view calls under each fenced block of the topic's
-- part ("" for its detail, else a question's id): the button and the answer
-- to the last tap, or nil when the block is not one the service offers with
-- these very words.
function M.extra(topic: string?, part: string?, options: { any }?): ((any) -> any?)?
	if type(topic) ~= "string" or topic == "" or type(part) ~= "string" then
		return nil
	end
	local has_answer = has_completion_answer(options)
	return function(b: any): any?
		if type(b) ~= "table" or not b.closed or type(b.n) ~= "number" then
			return nil
		end
		local k = key(topic, part, b.n)
		local offered = blocks[k]
		if not offered or offered.text ~= b.text then
			return nil
		end
		local id = ACTION .. "." .. k
		local done_id = id .. ".done"
		bound[done_id] = nil
		-- A tap runs the block only when the service says it may and this
		-- device can put the owner's fingerprint on the tap.
		local why = if offered.run then unsigned(offered) else nil
		local run = offered.run and why == nil
		local finished, status = completion(topic, k, offered)
		local binding = { topic = topic, part = part, n = b.n, hash = offered.hash, run = run, key = k }
		bound[id] = binding
		local title = if run then (if finished then "Run again on Mac" else "Run on Mac") else "Open on Mac"
		local label = if run then "Run this command on the Mac, with your fingerprint" else "Open this command on the Mac, not run"
		local button: any = { type = "button", id = id, title = title, label = label, style = "bordered", min_height = TOUCH_MIN, disabled = signing[k] == true }
		local children: { any } = {}
		if finished then
			table.insert(children, { type = "text", text = "✓ Done", color = "secondary" })
			table.insert(children, if run then stepup.button(button) else button)
		elseif run and offered.can_mark_done and send_done and not has_answer then
			bound[done_id] = binding
			table.insert(children, { type = "hstack", spacing = BUTTON_GAP, children = {
				stepup.button(button),
				{ type = "button", id = done_id, title = "Done", label = "I already ran this command", style = "bordered", min_height = TOUCH_MIN, disabled = signing[k] == true },
			} })
		else
			table.insert(children, if run then stepup.button(button) else button)
		end
		if run and not finished then
			table.insert(children, { type = "text", id = id .. ".finger", text = "Runs after your fingerprint.", color = "secondary", font = { size = 13 } })
		elseif why and not finished then
			table.insert(children, { type = "text", id = id .. ".why", text = "It will be typed, not run. " .. why, color = "secondary", font = { size = 13 } })
		end
		local request = latest[k]
		local said, failed = nil, false
		-- While a new tap waits for its fingerprint, the last tap's answer is
		-- not this one's: it is not shown.
		local no = refused[k]
		if signing[k] then
			said = "Waiting for your fingerprint…"
		elseif no and no.hash == offered.hash then
			said, failed = no.why, true
		elseif request and request.hash == offered.hash then
			said, failed = describe(request)
			-- Which tap this is about, so an earlier answer is never read as
			-- the answer to what the owner just did.
			if said and type(request.at) == "number" then
				said = "Tapped " .. os.date("%H:%M", math.floor(request.at / 1000)) .. ". " .. said
			end
		end
		if status and status.failed then
			table.insert(children, { type = "text", text = status.reason, color = "red", font = { size = 13 } })
		end
		if said then
			table.insert(children, { type = "text", text = said, color = if failed then "red" else "secondary", font = { size = 13 } })
		end
		return { type = "vstack", align = "leading", frame_align = "leading", spacing = 4, children = children }
	end
end

-- A widget fired; true when it was an Open on Mac button.
function M.action(id: string): boolean
	if string.sub(id, 1, #ACTION + 1) ~= ACTION .. "." then
		return false
	end
	local b = bound[id]
	if not b then
		return true
	end
	-- What the button was drawn from must still be what the service offers:
	-- a block that has since changed or gone is drawn again, not asked for.
	local offered = blocks[b.key]
	if not offered or offered.hash ~= b.hash or (offered.run and unsigned(offered) == nil) ~= b.run then
		bound[id] = nil
		S.show_toast("That command has changed. Look at it again.")
		host.invalidate()
		return true
	end
	if signing[b.key] then
		return true
	end
	if string.sub(id, -5) == ".done" then
		if completion(b.topic, b.key, offered) then
			return true
		end
		if b.run and offered.can_mark_done and send_done then
			local tick = string.char(96)
			if not send_done({ topic = { id = b.topic, ask_hash = offered.completion_ref }, words = "Done: " .. tick .. offered.text .. tick }) then
				S.show_toast("Couldn't mark this command Done. Try again.")
			end
			host.invalidate()
		end
		return true
	end
	if not facts.ready() then
		S.show_toast("This device can't ask the Mac yet.")
		return true
	end
	local h: any = host
	local rid = "m" .. string.gsub(h.request_id(), "-", "")
	-- run says what the button the owner tapped said: the service runs the
	-- command only when it did, and only with the fingerprint's signature.
	local function ask(challenge: string, signature: string)
		local ok = facts.exec("INSERT INTO terminal_request (id, topic_id, part, n, hash, at, run, challenge, signature) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
			{ rid, b.topic, b.part, b.n, b.hash, facts.now_ms(), if b.run then 1 else 0, challenge, signature })
		if not ok then
			S.show_toast("Couldn't ask the Mac. Try again.")
			return
		end
		facts.exec("DELETE FROM terminal_request WHERE pk <= (SELECT max(pk) FROM terminal_request) - ?", { KEPT })
		M.read()
		h.invalidate()
	end
	if not b.run then
		ask("", "")
		return true
	end
	if signing[b.key] then
		return true
	end
	-- The fingerprint is on this block and this request: the challenge names
	-- the block's digest and the request's id, and lapses in a minute or so.
	-- Its detail is the command whole, as the service wrote it: the host
	-- draws it under the prompt's line and signs nothing if it is not what
	-- the challenge holds the digest of.
	local challenge = stepup.challenge_for("run-on-mac", b.hash, offered.prompt, offered.detail_digest, rid, facts.now_ms() + stepup.RUN_LIFE_MS)
	local k = b.key
	signing[k], refused[k] = true, nil
	stepup.sign(id, challenge, offered.detail, function(signature: string?, why: string?)
		signing[k] = nil
		if signature then
			ask(challenge, signature)
		elseif why == "" then
			S.show_toast("Not run.")
		else
			-- (stepup.sign has put it in a toast; this is what stays.)
			refused[k] = { hash = offered.hash, why = why or "The fingerprint approval did not finish." }
		end
		h.invalidate()
	end)
	h.invalidate()
	return true
end

return M
