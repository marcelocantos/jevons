--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- A place in the app an agent asks this pad to show, or a switch it asks to
-- throw, with no tap (the owner, 2026-12-25: "make sure that everything is
-- also available to agents directly where applicable. Not just being forced
-- to give me a link to click"). docs/design/deep-links.md.
--
-- The request is a fact the service wrote into this device's chat database
-- (open_request, state 'show'): the address, as a link would name it
-- (`jevons:topic/spec-battery`), and a deadline two minutes on. This pad
-- acts on one that is still asked for and before its deadline, once, while
-- Jevons is in front, exactly as it acts on a page to open (openlink.luau):
-- it claims the request in its own database (open_outcome) before it does
-- anything, opens the address the way a tap on its link would
-- (deeplink.open), and writes how that ended: opened, or refused with why.
-- A request past its deadline is left alone, never replayed.
--
-- What the owner sees of it: a place that opens says in a toast that an
-- agent opened it. Switches and game launches are said in the conversation
-- on every device, where the words remain after the screen moves on. Nothing is opened under a
-- dictation (the request waits for it to end), nor over pairing or a sheet
-- the owner is doing something in (refused, with which).

local acknowledge = require("acknowledge")
local clock = require("clock")
local deeplink = require("deeplink")
local facts = require("facts")
local S = require("state")
local voice = require("voice")

local M = {}

local SCHEME = "jevons:"
local LOOK = 4
-- How often a request that waits for a dictation to end is looked at again.
local WAIT = 1.5
local waiting = false

-- What holds the screen that a request must not take it from, in words
-- (jevons.luau sets it).
M.held = function(_address: string): string?
	return nil
end

local function in_front(): boolean
	return S.lifecycle == nil or S.lifecycle == "active"
end

local function where(): string
	local name = S.device_name
	return if type(name) == "string" and name ~= "" then " on " .. name else ""
end

local function finish(id: string, outcome: string, reason: string)
	if not facts.exec("UPDATE open_outcome SET outcome = ?, reason = ?, at = ? WHERE request_id = ?",
		{ outcome, string.sub(reason, 1, 200), clock.wall_ms(), id }) then
		host.log("show request " .. id .. ": could not save how it ended")
	end
	host.invalidate()
end

local function claim(id: string, now: number): boolean?
	local saved, changed = facts.exec(
		"INSERT OR IGNORE INTO open_outcome (request_id, outcome, at) VALUES (?, 'claimed', ?)", { id, now })
	if not saved then
		return nil
	end
	return changed == 1
end

local function later()
	if waiting then
		return
	end
	waiting = true
	host.after(WAIT, function()
		waiting = false
		M.sync()
	end)
end

-- The host reports whether it accepted the launch asynchronously. The
-- conversation has a record before another app can cover Jevons.
local function launch(id: string, address: string, game: string)
	local pad = where()
	if pad == "" then
		pad = if S.pad_id and S.pad_id ~= "" then " on pad " .. S.pad_id else " on this pad"
	end
	local who = game .. pad .. " by an agent on the Mac"
	local note = acknowledge.say("Starting " .. who .. "…")
	if not note then
		finish(id, "refused", "Could not record the game launch in the conversation.")
		return
	end
	local function ended(ok: boolean, words: string)
		acknowledge.revise(note, if ok then "Started " .. who .. "." else "Could not start " .. who .. ". " .. words)
		finish(id, if ok then "opened" else "refused", words)
	end
	local sent, why = deeplink.open(address, "agent", ended)
	if not sent then
		ended(false, why or "The launch was refused.")
	end
end

-- Looks at the service's requests and acts on the one this pad may act on.
-- Called when the chat replica changes and when Jevons comes in front.
function M.sync()
	local h: any = host
	if type(h.chat_query) ~= "function" or not facts.ready() then
		return
	end
	local ok, rows = pcall(h.chat_query,
		"SELECT request_id, url, deadline FROM open_request WHERE state = 'show' ORDER BY pk DESC LIMIT " .. LOOK, {})
	if not ok or type(rows) ~= "table" then
		return
	end
	local now = clock.wall_ms()
	for _, r in rows do
		local id, url, deadline = r.request_id, r.url, r.deadline
		if type(id) ~= "string" or id == "" or type(deadline) ~= "number" or now >= deadline then
			continue
		end
		local done = facts.query("SELECT 1 AS n FROM open_outcome WHERE request_id = ?", { id })
		if done == nil then
			return
		elseif #done > 0 then
			continue
		end
		-- Behind another app nothing the owner could see would change: the
		-- request waits, and coming in front calls this again.
		if not in_front() then
			return
		end
		-- The owner is speaking: the screen stays as it is until they stop.
		if voice.listening() or voice.transcribing() then
			later()
			return
		end
		local mine = claim(id, now)
		if mine == nil then
			return
		end
		if not mine then
			continue
		end
		local address = if type(url) == "string" and string.sub(url, 1, #SCHEME) == SCHEME then string.sub(url, #SCHEME + 1) else nil
		local held = if address then M.held(address) else nil
		if address == nil then
			finish(id, "refused", "not an address of a place in the app")
		elseif held then
			finish(id, "refused", held)
		else
			local target = deeplink.resolve(address, "agent")
			if target and target.launch then
				launch(id, address, target.launch)
				return
			end
			local switched = target ~= nil and target.switch ~= nil and not target.settled
			local opened, words = deeplink.open(address, "agent")
			if not opened then
				finish(id, "refused", words or "that isn’t on this pad now")
			else
				finish(id, "opened", words or "")
				if switched and target then
					-- It changes how the pad behaves: said where it stays said.
					acknowledge.say(target.switch .. where() .. ": turned " .. target.way .. " by an agent on the Mac.")
				elseif not (target and target.settled) then
					S.show_toast("Opened by an agent on the Mac", false)
				end
			end
		end
	end
end

return M
