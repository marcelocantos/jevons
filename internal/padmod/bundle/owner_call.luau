--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

local clock = require("clock")
local deeplink = require("deeplink")
local facts = require("facts")
local json = require("json")
local S = require("state")
local voice = require("voice")
local M = {}
local h: any = host
local RING_MS = 30000
local TEST_DELAY = 3
local VOICE_START_MS = 15000
local KEEP_MS = 7 * 24 * 60 * 60 * 1000
-- How long after a call hands-free is offered back.
local OFFER_MS = 60 * 60 * 1000
local UNSAVED = "Could not save the call state."
local UNREAD = "Could not read the call state."
-- Spoken between an alert's two tellings.
local AGAIN = " Again: "
-- A longer hearing than this is a radio or a room talking, not an answer.
local HEARD_MAX = 200
-- Past this an ask that has its outcome hangs up, whatever became of its words.
local SETTLED_END_S = 15
local TONE = "owner_call_tone"
local due: number? = nil
local opening: string? = nil
local talking: string? = nil
local pending: any = nil
local testing = false
local retrying = false
local posting: { [string]: boolean } = {}
-- The ask under way: how often it has been put, what was heard and waits
-- for a yes, and the words on screen. What it came to is in its row.
local asking: any = nil

local function available(): boolean
	return S.platform == "android" and type(h.owner_call) == "function" and not S.read_only
end

local function tone(): string
	return facts.setting(TONE, TONE) or ""
end

local function status(id: string, current: boolean?): any
	local result = h.owner_call(if current then "current" else "status", { id = id })
	if current and type(result) ~= "table" then return status(id) end
	return if type(result) == "table" then result else {}
end

local function read(id: string): any
	local rows = facts.query([[SELECT call_id, state, ring_until, reason, address, missed_shown, panel_hidden,
		muted, greeted, hands_free_before, mode, urgency, expected, outcome FROM owner_call_state WHERE call_id = ?]], { id })
	return if rows then rows[1] else nil
end

local function change(id: string, state: string): boolean
	local ok = facts.exec("UPDATE owner_call_state SET state = ?, at = ? WHERE call_id = ?", { state, clock.wall_ms(), id })
	if not ok then S.show_toast(UNSAVED, true) end
	return ok
end

local function save(sql: string, args: { any }): boolean
	local ok = facts.exec(sql, args)
	if not ok then S.show_toast(UNSAVED, true) end
	return ok
end

-- Whether a call's row says muted. A row that is missing or cannot be read
-- does, and so does a call an earlier bundle took up, which kept nothing of
-- what the owner had muted (in_call, nothing kept before it).
local function row_muted(row: any): boolean
	return row == nil or row.muted ~= 0 or (row.state == "in_call" and row.hands_free_before == -1)
end

-- Whether it holds the microphone closed: muted, or answered and not yet
-- taken up, when nothing may listen for anyone.
-- An alert only speaks: its microphone never opens.
local function row_closed(row: any): boolean
	return row_muted(row) or row.state ~= "in_call" or row.mode == "alert"
end

-- voice.call_gate: during an answered call, what its row says. Outside one,
-- closed while a row still says in_call: a call that has ended and is not yet
-- seen to have hands the microphone to nobody.
local function mic_closed(): boolean
	if not available() then return false end
	local info = status("", true)
	if info.answered then return not facts.ready() or row_closed(read(info.id)) end
	if not facts.ready() then return false end
	local rows = facts.query("SELECT call_id FROM owner_call_state WHERE state = 'in_call' LIMIT 1", {})
	return rows == nil or rows[1] ~= nil
end

-- The last call that took hands-free from the owner and has not given it back.
local function left_off(): any
	local rows = facts.query([[SELECT call_id, hands_free_before FROM owner_call_state
		WHERE state IN ('ended', 'declined', 'missed') AND hands_free_before > 0 AND at > ?
		ORDER BY at DESC LIMIT 1]], { clock.wall_ms() - OFFER_MS })
	return if rows then rows[1] else nil
end

local function clear_offers()
	save("UPDATE owner_call_state SET hands_free_before = 0 WHERE state IN ('ended', 'declined', 'missed') AND hands_free_before > 0", {})
end

-- What is offered back now, if anything.
local function offered(): any
	if not available() or not facts.ready() or status("", true).answered or voice.hands_free_on() then return nil end
	return left_off()
end

local function retry()
	if retrying then return end
	retrying = true
	host.after(1, function()
		retrying = false
		M.sync()
	end)
end

-- Use the same Android notification identity if the process stopped
-- after posting but before the device recorded that it was shown.
-- column is one of the row's own names, never a caller's words.
local function keep(id: string, column: string, value: number, failure: string): boolean
	local ok = facts.exec("UPDATE owner_call_state SET " .. column .. " = ? WHERE call_id = ?", { value, id })
	if not ok then S.show_toast(failure, true) end
	return ok
end

local function show_panel(id: string, panel: number)
	keep(id, "panel_hidden", panel, "Could not change the call screen.")
end

local function show_missed(row: any)
	local id = row.call_id
	if row.missed_shown == 1 or posting[id] then return end
	posting[id] = true
	h.owner_call("missed", { id = id, reason = row.reason }, function(result: any)
		posting[id] = nil
		if result.shown then
			facts.exec("UPDATE owner_call_state SET missed_shown = 1 WHERE call_id = ?", { id })
		end
	end)
end

local function begin(row: any, until_ms: number, restore: boolean)
	h.owner_call("ring", { id = row.call_id, reason = row.reason, ["until"] = until_ms, tone = tone(), restore = restore })
end

local function register(row: any, now: number, until_ms: number, state: string): boolean
	local ok, changed = facts.exec([[INSERT OR IGNORE INTO owner_call_state
		(call_id, state, at, ring_until, reason, address, mode, urgency, expected) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)]],
		{ row.call_id, state, now, until_ms, row.reason, row.address, row.mode or "talk", row.urgency or "normal", row.expected or "" })
	if not ok then S.show_toast("Could not save the call.", true) end
	return ok and changed == 1
end

local function finish(id: string)
	h.owner_call("end", { id = id })
end

-- Only a critical call rings through Do Not Disturb. Any other is put down
-- as missed at once: a notice now, and an ask's question becomes its card.
local function ring(row: any, now: number, until_ms: number): boolean
	if status("").quiet == true and row.urgency ~= "critical" then
		if register(row, now, now, "missed") then
			save("UPDATE owner_call_state SET outcome = ? WHERE call_id = ?",
				{ if row.mode == "ask" then "dnd" else "", row.call_id })
			show_missed({ call_id = row.call_id, reason = row.reason })
		end
		return false
	end
	if not register(row, now, until_ms, "ringing") then return false end
	begin(row, until_ms, false)
	return true
end

local function answers_of(row: any): { string }
	local list = if row.expected ~= "" then json.decode(row.expected or "") else nil
	local out: { string } = {}
	if type(list) == "table" then
		for _, a in list do
			if type(a) == "string" then table.insert(out, a) end
		end
	end
	return out
end

local function words(text: string): { string }
	local out: { string } = {}
	for w in string.gmatch(string.lower(text), "[%w']+") do
		table.insert(out, w)
	end
	return out
end

local function has(heard: { string }, phrase: { string }): boolean
	for i = 1, #heard - #phrase + 1 do
		local all = true
		for j, w in phrase do
			if heard[i + j - 1] ~= w then all = false break end
		end
		if all then return true end
	end
	return false
end

-- The one expected answer the words name, or nil.
local function match(heard: string, answers: { string }): string?
	local said, found = words(heard), {}
	for _, a in answers do
		if has(said, words(a)) then table.insert(found, a) end
	end
	return if #found == 1 then found[1] else nil
end

-- "yes", "no", or nil when it is neither or both.
local function yes_or_no(heard: string): string?
	local yes, no = false, false
	for _, w in words(heard) do
		if w == "yes" or w == "yeah" or w == "yep" or w == "right" or w == "correct" then yes = true end
		if w == "no" or w == "nope" or w == "wrong" or w == "not" then no = true end
	end
	return if yes and not no then "yes" elseif no and not yes then "no" else nil
end

local ask_listen: (string) -> ()

local function ask_settle(id: string, outcome: string, answer: string)
	if not save("UPDATE owner_call_state SET outcome = ?, answer = ? WHERE call_id = ?", { outcome, answer, id }) then return end
	asking = nil
	if string.sub(id, 1, 5) == "test:" then
		S.show_toast(if outcome == "confirmed" then "Jevons heard: " .. answer else "Jevons got no clear answer.")
	end
	local line = if outcome == "confirmed" then "Thank you." else "I didn't get a clear answer. I'll leave it as a card."
	voice.call_say(line, function(said: boolean)
		-- What could not be said is shown.
		if not said and string.sub(id, 1, 5) ~= "test:" and outcome == "confirmed" then
			S.show_toast("Jevons took your answer: " .. answer)
		end
		finish(id)
	end)
	host.after(SETTLED_END_S, function()
		if status("", true).id == id then finish(id) end
	end)
	host.invalidate()
end

local function ask_put(id: string, line: string)
	asking.prompt = line
	voice.call_say(line, function() ask_listen(id) end)
	host.invalidate()
end

local function ask_heard(id: string, heard: string)
	local row = read(id)
	if not asking or asking.id ~= id or not row or row_closed(row) then return end
	if (utf8.len(heard) or #heard) > HEARD_MAX then heard = "" end
	if asking.picked == nil then
		if heard == "" then
			asking.tries += 1
			if asking.tries >= 2 then ask_settle(id, "unclear", "") return end
			ask_put(id, "I didn't catch that. " .. row.reason)
			return
		end
		local picked = match(heard, answers_of(row)) or heard
		asking.picked = picked
		ask_put(id, "I heard: " .. picked .. ". Right?")
		return
	end
	local said = yes_or_no(heard)
	if said == "yes" then
		ask_settle(id, "confirmed", asking.picked)
	elseif said == "no" then
		asking.picked = nil
		asking.tries += 1
		if asking.tries >= 2 then ask_settle(id, "unclear", "") return end
		ask_put(id, "Then what is your answer? " .. row.reason)
	else
		asking.unsure += 1
		if asking.unsure >= 2 then ask_settle(id, "unclear", "") return end
		ask_put(id, "Please say yes or no. I heard: " .. asking.picked .. ". Right?")
	end
end

-- Listens for the answer, or the yes to it. A closed microphone waits: the
-- unmute takes it up again (voice.call_mute).
function ask_listen(id: string)
	local row = read(id)
	if not row or row.outcome ~= "" or row.state ~= "in_call" then return end
	if not asking or asking.id ~= id then asking = { id = id, tries = 0, unsure = 0, picked = nil, prompt = "" } end
	local listening = voice.call_listen(function(heard: string?)
		ask_heard(id, heard or "")
	end)
	-- A muted call waits for the unmute. Anything else that keeps the
	-- microphone shut ends the ask, which becomes its card.
	if not listening and not voice.call_closed() then
		S.show_toast("Jevons could not listen for your answer.", true)
		ask_settle(id, "unclear", "")
		return
	end
	host.invalidate()
end

local function start_voice(id: string)
	if S.lifecycle ~= "active" or not S.chat or not S.chat.mirror or opening == id then return end
	if talking == id then return end
	-- What the owner heard, muted and had on before is the row's to say: this
	-- may be a new bundle or process taking up a call already under way. A row
	-- that cannot be read is not taken up: the microphone stays closed, and
	-- the row is read again.
	local kept = read(id)
	if not kept then retry() return end
	-- Only the owner can answer. An unanswered row never opens a topic
	-- or asks for the microphone.
	opening = id
	local mode = kept.mode
	-- (Said once, or answered, before a new bundle took the call up.)
	if (mode == "alert" and kept.greeted == 1) or (mode == "ask" and kept.outcome ~= "") then
		opening = nil
		finish(id)
		return
	end
	local taken_before = kept.state == "in_call"
	-- Settings the owner has put in front of the call stay there.
	if not taken_before and kept.panel_hidden ~= 2 then S.settings = nil end
	if not taken_before and kept.address ~= "" and not deeplink.open(kept.address, "link") then
		S.show_toast("The call’s topic is unavailable.", true)
	end
	local unknown = taken_before and kept.hands_free_before == -1
	local muted = if unknown then 1 else kept.muted
	local before = kept.hands_free_before
	if before == -1 then
		-- (An offer not yet taken up passes to this call.)
		local offer = left_off()
		before = if unknown then 0 else voice.hands_free_before()
		if before == 0 and offer and not unknown then before = offer.hands_free_before end
		clear_offers()
	end
	if not save("UPDATE owner_call_state SET state = 'in_call', at = ?, muted = ?, hands_free_before = ? WHERE call_id = ?",
		{ clock.wall_ms(), muted, before, id }) then
		finish(id)
		opening = nil
		return
	end
	talking = id
	local greeting = if kept.greeted == 1 then ""
		elseif mode == "alert" then kept.reason .. AGAIN .. kept.reason
		elseif mode == "ask" then kept.reason .. " Say " .. table.concat(answers_of(kept), ", or ") .. "."
		elseif string.sub(id, 1, 5) == "test:" then "This is a test call from Jevons. Say something and I'll answer."
		else kept.reason
	local function greeted(said: boolean)
		keep(id, "greeted", 1, UNSAVED)
		-- An alert that was said ends itself. One that was not stays up to
		-- be read.
		if mode == "alert" and said then
			host.after(1, function()
				if status("", true).id == id then finish(id) end
			end)
		end
	end
	local take = if mode == "ask" then function() ask_listen(id) end else nil
	if not voice.call_start(greeting, mode == "alert" or muted ~= 0, greeted, take) then
		S.show_toast("Hands-free voice is unavailable. Open Voice settings to check access.", true)
	end
	opening = nil
end

local function mute(id: string, row: any)
	local before = row.hands_free_before
	if before == -1 then before = if row.state == "in_call" then 0 else voice.hands_free_before() end
	if save("UPDATE owner_call_state SET muted = 1, hands_free_before = ? WHERE call_id = ?", { before, id }) then
		voice.call_mute(true)
	end
end

local function unmute(id: string)
	if not save("UPDATE owner_call_state SET muted = 0, hands_free_before = MAX(hands_free_before, 0) WHERE call_id = ?", { id }) then return end
	if voice.call_taken() then
		voice.call_mute(false)
	else
		talking = nil
		start_voice(id)
	end
end

function M.event(ev: any)
	if not available() or not facts.ready() then return end
	local new = ev.state
	local over = new == "ended" or new == "declined" or new == "missed"
	local row = read(ev.id)
	if not row then
		-- Ending closes the microphone whether or not the row can be read.
		if over and talking == ev.id then
			voice.call_end()
			talking = nil
			change(ev.id, new)
		end
		retry()
		host.invalidate()
		return
	end
	if ev.error and ev.error ~= "" then S.show_toast(ev.error, true) end
	if new == "route" then host.invalidate() return end
	if row.state == new or row.state == "ended" or row.state == "missed" or row.state == "declined" then return end
	if new == "answered" then
		-- The ringing row is persisted before Telecom can offer an Answer.
		if row.state == "ringing" and change(ev.id, new) then
			host.after(VOICE_START_MS / 1000, function()
				if status("", true).id == ev.id then host.invalidate() end
			end)
		end
		start_voice(ev.id)
	elseif over then
		-- An answered call closes what was listening, taken up or not: "ended"
		-- is said only of one the owner answered.
		if new == "ended" or talking == ev.id or row.state ~= "ringing" or row.muted ~= 0 then
			-- (Never taken up: what the owner had on is kept to offer back.)
			if row.hands_free_before == -1 and row.state ~= "in_call" then
				keep(ev.id, "hands_free_before", voice.hands_free_before(), UNSAVED)
			end
			voice.call_end()
		end
		if talking == ev.id then talking = nil end
		if change(ev.id, new) and new == "missed" then show_missed(row) end
	end
	host.invalidate()
end

function M.sync()
	if not available() or not facts.ready() or not h.chat_query then return end
	local now = clock.wall_ms()
	local ok, rows = pcall(h.chat_query, [[SELECT *
		FROM owner_call WHERE scheduled_at > ? ORDER BY scheduled_at]], { now - KEEP_MS })
	local ended: { [string]: boolean } = {}
	if ok and type(rows) == "table" then
		for _, row in rows do
			if row.state == "ended" then ended[row.call_id] = true end
		end
	end
	local active = facts.query([[SELECT call_id, state, ring_until, reason, address, missed_shown FROM owner_call_state
		WHERE state IN ('ringing', 'answered', 'in_call')]], {})
	if not active then return end
	for _, row in active do
		local seen = status(row.call_id)
		if ended[row.call_id] and (seen.state == "answered" or seen.state == "ringing") then
			finish(row.call_id)
		elseif seen.state == "answered" then
			if row.state == "ringing" then M.event({ id = row.call_id, state = "answered" })
			else start_voice(row.call_id) end
		elseif seen.state == "ended" or seen.state == "declined" or seen.state == "missed" then
			M.event({ id = row.call_id, state = seen.state })
		elseif seen.state == "" then
			if row.state ~= "ringing" then
				M.event({ id = row.call_id, state = "ended" })
			elseif row.ring_until <= now or seen.busy then
				M.event({ id = row.call_id, state = "missed" })
			elseif not pending or pending.id ~= row.call_id then
				begin(row, row.ring_until, true)
			end
		end
	end
	if not status("").answered then voice.call_recover() end
	for _, row in facts.query([[SELECT call_id, reason, missed_shown FROM owner_call_state
		WHERE state = 'missed' AND missed_shown = 0 AND at > ?]], { now - KEEP_MS }) or {} do
		show_missed(row)
	end
	if not ok or type(rows) ~= "table" then return end
	local next_at: number? = nil
	for _, row in rows do
		if row.scheduled_at > now then
			next_at = row.scheduled_at
			break
		end
		if row.state == "scheduled" or row.state == "ringing" or row.state == "missed" then
			if row.expires_at <= now or row.state == "missed" then
				if row.missed_shown ~= 1 and register(row, now, now, "missed") then
					show_missed(row)
				end
			elseif not read(row.call_id) and not pending and not status("").busy then
				local until_ms = math.min(now + RING_MS, row.expires_at)
				if ring(row, now, until_ms) then
					pending = { id = row.call_id }
					host.after(1, function() pending = nil M.sync() end)
				end
			elseif not read(row.call_id) then
				next_at = row.expires_at
				break
			end
		end
	end
	if next_at ~= due then
		due = next_at
		if next_at then
			local at = next_at
			host.after(math.max(0.05, (at - now) / 1000), function()
				if due ~= at then return end
				due = nil
				M.sync()
			end)
		end
	end
end

local TESTS: { [string]: any } = {
	test = { mode = "talk", tag = "", reason = "This is a Jevons test call.", expected = "" },
	["test-alert"] = { mode = "alert", tag = "alert:", reason = "Test alert: your tea is ready.", expected = "" },
	["test-ask"] = { mode = "ask", tag = "ask:", reason = "Test: tea or coffee?", expected = '["tea","coffee"]' },
}

local actions: { [string]: string } = {
	test = "Ring this Fold",
	["test-alert"] = "Try an alert call",
	["test-ask"] = "Try a question call",
	fullscreen = "Allow full-screen calls",
	channel = "Set incoming calls to alert",
	dnd = "Allow calls through Do Not Disturb",
	notifications = "Allow Jevons notifications",
	missed = "Turn on missed-call alerts",
	account = "Fix Jevons phone account",
	tone = "Choose ringtone",
}

function M.action(id: string): boolean
	local name = string.match(id, "^call%.(.+)$")
	if not available() or not name then return false end
	if name == "end" or name == "reopen.long_press" then
		local info = status("", true)
		if info.answered then finish(info.id) end
	elseif name == "reopen" or name == "dismiss" then
		local info = status("", true)
		if info.answered and (name == "reopen" or not info.locked) then
			S.settings = nil
			show_panel(info.id, if name == "reopen" then 0 else 1)
		end
	elseif name == "mute" then
		local info = status("", true)
		if info.answered then
			local row = read(info.id)
			if not row then S.show_toast(UNREAD, true)
			elseif row_muted(row) then unmute(info.id)
			else mute(info.id, row) end
		end
	elseif name == "resume" then
		local offer = offered()
		if offer then
			if voice.resume_hands_free(offer.hands_free_before == 2) then clear_offers()
			else S.show_toast("Hands-free could not start.", true) end
		end
	elseif name == "settings" then
		local info = status("", true)
		if info.answered and not info.locked then
			deeplink.open("settings/calls/current-call", "link")
			show_panel(info.id, 2)
		end
	elseif name:sub(1, 7) == "answer." then
		local info = status("", true)
		local row = if info.answered and facts.ready() then read(info.id) else nil
		local pick = if row then answers_of(row)[tonumber(name:sub(8)) or 0] else nil
		-- The owner's own tap needs no read-back.
		if row and pick and row.outcome == "" then ask_settle(info.id, "confirmed", pick) end
	elseif TESTS[name] then
		if testing or status("").busy then
			S.show_toast("A Jevons call is already active.", true)
		else
			testing = true
			S.show_toast("The test call will ring in three seconds.")
			host.after(TEST_DELAY, function()
				testing = false
				if status("").busy then return end
				local now = clock.wall_ms()
				local t = TESTS[name]
				local row = { call_id = "test:" .. t.tag .. h.request_id(), reason = t.reason, address = "",
					mode = t.mode, urgency = "normal", expected = t.expected }
				facts.exec("DELETE FROM owner_call_state WHERE at < ?", { now - KEEP_MS })
				if not ring(row, now, now + RING_MS) then
					S.show_toast("Do Not Disturb is on, so the test did not ring.")
				end
			end)
		end
	elseif name:sub(1, 6) == "route." and talking then
		h.owner_call("route", { id = talking, endpoint = name:sub(7) })
	elseif actions[name] then
		h.owner_call("settings", { setting = name, tone = tone() }, function(result: any)
			if result.error then
				S.show_toast(if name == "account" then tostring(result.error) else "Could not open Android call settings.", true)
			elseif type(result.tone) == "string" then
				facts.set_setting(TONE, result.tone)
			end
			host.invalidate()
		end)
	else
		return false
	end
	return true
end

function M.sections(): { any }
	if not available() then return {} end
	local info = status("")
	local setup = {
		{ type = "text", text = if info.account == "ready" then "Jevons phone account is ready."
			elseif info.account == "busy" then "Android is temporarily blocking incoming calls."
			elseif info.account == "refused" then "Android refused the last incoming Jevons call."
			else "Android could not confirm the Jevons phone account." },
	}
	if info.account ~= "ready" and info.account ~= "busy" then
		table.insert(setup, { type = "button", id = "call.account", title = actions.account })
	end
	table.insert(setup, { type = "text", text = if info.fullscreen then "Full-screen calls are allowed."
		else "Allow full-screen access to see calls over the lock screen." })
	if not info.fullscreen then table.insert(setup, { type = "button", id = "call.fullscreen", title = actions.fullscreen }) end
	table.insert(setup, { type = "text", text = if info.dnd then "Critical calls can interrupt Do Not Disturb. Others wait as a notice."
		else "Only critical calls ring during Do Not Disturb. For those, allow this channel to interrupt it in Android settings." })
	table.insert(setup, { type = "text", text = if info.channel then "The incoming call channel is set to alert."
		else "Set the call channel to alert so Android can show incoming calls." })
	if not info.channel then
		table.insert(setup, { type = "button", id = "call.channel",
			title = if info.dnd then actions.channel else "Fix call alerts and Do Not Disturb" })
	elseif not info.dnd then
		table.insert(setup, { type = "button", id = "call.dnd", title = actions.dnd })
	end
	table.insert(setup, { type = "text", text = if info.notifications then "Jevons notifications are allowed."
		else "Allow Jevons notifications to show call alerts." })
	if not info.notifications then
		table.insert(setup, { type = "button", id = "call.notifications", title = actions.notifications })
	end
	if info.status_channel == false then
		table.insert(setup, { type = "text",
			text = "The Jevons call status channel is off, so a missed call cannot be shown." })
		table.insert(setup, { type = "button", id = "call.missed", title = actions.missed })
	end
	local rows = {
		{ type = "section", header = "Permissions", children = setup },
		{ type = "section", header = "Ringtone", children = {
			{ type = "button", id = "call.tone", title = actions.tone },
		} },
		{ type = "section", header = "Test call", children = {
			{ type = "button", id = "call.test", title = actions.test },
			{ type = "button", id = "call.test-alert", title = actions["test-alert"] },
			{ type = "button", id = "call.test-ask", title = actions["test-ask"] },
		} },
	}
	if info.answered then
		local current: { any } = { { type = "button", id = "call.end", title = "Hang up" } }
		for _, route in info.endpoints or {} do
			table.insert(current, {
				type = "button", id = "call.route." .. route.id, title = route.name,
				selected = route.selected,
			})
		end
		table.insert(rows, 1, { type = "section", header = "Current call", children = current })
	end
	return rows
end

function M.in_call(): boolean
	return available() and status("", true).answered == true
end

function M.screen(): (any?, boolean)
	if not available() then return nil, false end
	local info = status("", true)
	if not info.answered then return nil, false end
	local row = if facts.ready() then read(info.id) else nil
	if not info.locked and row and (row.panel_hidden == 1 or (row.panel_hidden == 2 and S.settings)) then return nil, true end
	local title, detail, can_mute = voice.call_state(talking == info.id)
	-- The button says what the row the microphone obeys says.
	local muted = row_muted(row)
	-- (A database still opening is no failed read: that is only a wait.)
	if not row and facts.ready() then title, detail = "Microphone muted", UNREAD end
	local alert = row ~= nil and row.mode == "alert"
	if alert and title ~= "Speaking" and talking == info.id then title, detail = "Jevons alert", nil end
	if title == "Connecting voice…" and type(info.answered_at) == "number"
		and clock.wall_ms() >= info.answered_at + VOICE_START_MS then
		title, detail = "Voice unavailable", "Jevons could not start the call microphone."
	end
	local screen: any = {
		type = "vstack", id = "ownerCallScreen", spacing = 20, padding = 24,
		max_width = "infinity", max_height = "infinity", align = "center",
		children = {
			{ type = "text", text = "Jevons call", font = { size = 32, weight = "semibold" }, align = "center" },
			{ type = "text", text = info.reason or (row and row.reason) or "", font = { size = 19 }, align = "center" },
			{ type = "text", id = "call.state", text = title, font = { size = 24, weight = "semibold" }, align = "center" },
			{ type = "text", text = detail or "", color = "secondary", align = "center" },
			{ type = "button", id = "call.mute", title = if muted then "Unmute microphone" else "Mute microphone",
				style = "bordered", min_height = 48, disabled = not can_mute },
			{ type = "spacer", min_length = 24 },
			{ type = "button", id = "call.end", title = "Hang up", style = "prominent",
				role = "destructive", min_height = 64, min_width = 150 },
		},
	}
	if not info.locked then
		table.insert(screen.children, 5, { type = "button", id = "call.dismiss", title = "Dismiss", min_height = 48 })
		table.insert(screen.children, 6, { type = "button", id = "call.settings", title = "Call settings", min_height = 48 })
	end
	if alert then
		for i, c in screen.children do
			if c.id == "call.mute" then table.remove(screen.children, i) break end
		end
	elseif row and row.mode == "ask" and row.outcome == "" then
		-- The answers sit under the question, above the call's own controls.
		local at = 5
		if asking and asking.id == info.id and asking.prompt ~= "" then
			table.insert(screen.children, at, { type = "text", id = "call.prompt", text = asking.prompt, align = "center" })
			at += 1
		end
		for i, a in answers_of(row) do
			table.insert(screen.children, at, { type = "button", id = "call.answer." .. tostring(i), title = a,
				style = "bordered", min_height = 48, min_width = 150 })
			at += 1
		end
	end
	return screen, true
end

function M.caption(): any?
	if not available() or not status("", true).answered then return nil end
	return {
		type = "hstack", spacing = 4, align = "center", children = {
			{ type = "button", id = "call.reopen", icon = "phone", style = "bordered",
				label = "Current Jevons call. Hold to hang up", on_long_press = true, min_width = 44, min_height = 44 },
			{ type = "text", text = "Hold to hang up", font = { size = 12 }, color = "secondary" },
		},
	}
end

-- The button that offers hands-free back after a call, or nil.
function M.resume_button(): any?
	if not offered() then return nil end
	return { type = "button", id = "call.resume", title = "Resume hands-free", style = "bordered", min_height = 48 }
end

voice.call_gate = mic_closed
voice.after_call = M.resume_button

-- The owner switched hands-free on, or told it to stop listening ("Jevons,
-- mic off", End on the notification, a long press). During a call the stop
-- is written on its row as muted, and is their later word on what hands-free
-- is to be afterwards; outside one it withdraws what was offered back.
voice.on_owner_hands_free = function(on: boolean)
	if not available() or not facts.ready() then return end
	clear_offers()
	local info = status("", true)
	if not info.answered then return end
	if on then
		save("UPDATE owner_call_state SET hands_free_before = 1 WHERE call_id = ?", { info.id })
	else
		save("UPDATE owner_call_state SET muted = 1, hands_free_before = 0 WHERE call_id = ?", { info.id })
	end
end

-- The owner touched the microphone while a call held it closed: true when
-- that is dealt with, false when nothing holds it any more.
voice.on_call_unmute = function(held: boolean): boolean
	local info = status("", true)
	if not info.answered then
		M.sync()
		return mic_closed()
	end
	local row = if facts.ready() then read(info.id) else nil
	if not row then
		S.show_toast(UNREAD, true)
		return true
	end
	if row.mode == "alert" then
		S.show_toast("This call only speaks. Hang up to talk.", true)
		return true
	end
	if not row_muted(row) and row.state ~= "in_call" then
		-- Not muted, only not yet taken up: take it up.
		start_voice(info.id)
		return true
	end
	unmute(info.id)
	if held then save("UPDATE owner_call_state SET hands_free_before = 1 WHERE call_id = ?", { info.id }) end
	return true
end

deeplink.kind("call", function(name: string, by: string): any
	if not available() then return nil end
	if name == "current" or name == "reopen" or name == "hang-up" then
		if not status("", true).answered then return nil end
		return { address = "call/" .. name, label = if name == "hang-up" then "Hang up controls" else "Current Jevons call",
			glyph = "📞", act = function() return M.action("call.reopen") end }
	end
	if name == "resume" then
		if not offered() then return nil end
		-- The link brings the button into view; only the owner's tap on it
		-- opens the microphone.
		return { address = "call/resume", label = "Resume hands-free", glyph = "📞", act = function()
			S.settings = nil
			return true
		end }
	end
	if not actions[name] then return nil end
	return { address = "call/" .. name, label = actions[name], glyph = "📞",
		refuse = if by == "agent" then "Open Settings → Calls to offer the owner a test or change a permission." else nil,
		act = function(): boolean return M.action("call." .. name) end }
end)

return M
