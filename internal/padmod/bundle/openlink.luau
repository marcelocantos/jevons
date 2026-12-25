--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Opening a web page for the owner (the owner, 2026-12-24, from the Fold:
-- "Can Jevons open web links, not just show me a link that I click?").
-- docs/design/open-links.md.
--
-- An agent's request is a fact the service wrote into this device's chat
-- database (open_request): the address, the host to show, and a deadline two
-- minutes after the request. This pad acts on a request that is still
-- requested and before its deadline, once, while Jevons is in front:
--
--   1. it claims the request in its own database (open_outcome, outcome
--      'claimed') before it touches the host, so a repeated sync, a bundle
--      reload or a restart can never open the page twice;
--   2. it asks the host to open the address (host.open: the default browser
--      on Android, the system's on iOS);
--   3. it writes how that ended (open_outcome: opened, or refused with the
--      reason), and puts a line in the conversation, "Opened <host>", on
--      every device (acknowledge.say).
--
-- A request past its deadline is left alone, never replayed: a pad that
-- reconnects hours later finds nothing to do. A request that cannot start
-- because Jevons is behind another app waits for it to come in front, up to
-- the deadline (Android and iOS will not start a page from the background).
-- Only https opens. No credential is ever in an address or in this module.
--
-- That is for a page the owner asked for. One an agent wants opened comes in
-- another state, `asked`, and this pad never opens it by itself: it puts a
-- card on the chat with the whole address (M.card), and the owner's tap on
-- Open claims the request and opens it, once, as above. Don't open refuses
-- it. Untapped, the card goes at the deadline, ten minutes on.
--
-- A topic's link can say `open: true`: choosing that topic by hand then
-- opens the page the same way (M.on_topic_pick), with the same line.

local acknowledge = require("acknowledge")
local clock = require("clock")
local decide = require("decide")
local facts = require("facts")
local S = require("state")
local system = require("system")

local M = {}

-- The most requests looked at in one pass: only one is ever outstanding.
local LOOK = 4

local OPEN, DONT = "openlink.open.", "openlink.dont."

-- The link an agent asks to open, while the owner has not answered it:
-- {request_id, url, deadline, site}. Read by M.sync from the service's row
-- and this pad's own answers.
local asked: any = nil

-- The host name of an https address, lower case and without a port, or nil
-- when it is not one this pad opens: https, a host, no user name or
-- password, no space or control character.
function M.site(url: any): string?
	if type(url) ~= "string" or #url > 2048 or string.find(url, "[%c%s]") then
		return nil
	end
	local rest = string.match(url, "^[Hh][Tt][Tt][Pp][Ss]://(.*)$")
	if rest == nil then
		return nil
	end
	local authority = string.match(rest, "^([^/?#]*)")
	if authority == nil or authority == "" or string.find(authority, "@", 1, true) then
		return nil
	end
	local name = string.match(authority, "^%[([^%]]+)%]") or string.match(authority, "^([^:]+)")
	if name == nil or not string.find(name, "%w") then
		return nil
	end
	return string.lower(name)
end

local function in_front(): boolean
	return S.lifecycle == nil or S.lifecycle == "active"
end

-- Where the line says this happened: the pad's own name, as the owner knows it.
local function where(): string
	local name = S.device_name
	return if type(name) == "string" and name ~= "" then " on " .. name else ""
end

-- Says it in the conversation, where the owner can see what the pad did.
local function tell(text: string)
	acknowledge.say(text)
end

local function problem_of(res: any): string
	local why = if type(res) == "table" and type(res.error) == "string" then res.error else ""
	if why == "" then
		return "nothing on this device opened it"
	end
	return string.lower(string.sub(why, 1, 1)) .. string.sub(why, 2, 120)
end

-- Asks the host to open `url` and says how it went, once: done(true) or
-- done(false, why). `site` is its host name, already checked.
local function open_in_host(url: string, done: (boolean, string?) -> ())
	local h: any = host
	if type(h.open) ~= "function" then
		done(false, "this version of Jevons cannot open pages. Update it")
		return
	end
	local answered = false
	local ok, err = pcall(h.open, url, function(res: any)
		if answered then
			return
		end
		answered = true
		if type(res) == "table" and res.error ~= nil then
			done(false, problem_of(res))
		else
			done(true, nil)
		end
	end)
	if not ok and not answered then
		answered = true
		done(false, problem_of({ error = tostring(err) }))
	end
end

local function finish(id: string, outcome: string, reason: string)
	if not facts.exec("UPDATE open_outcome SET outcome = ?, reason = ?, at = ? WHERE request_id = ?",
		{ outcome, reason, clock.wall_ms(), id }) then
		host.log("open request " .. id .. ": could not save how it ended")
	end
	host.invalidate()
end

-- Claims a request in this pad's own database before anything is done about
-- it: true for the one caller that may act on it. nil when nothing could be
-- written, so nobody may.
local function claim(id: string, now: number): boolean?
	local saved, changed = facts.exec(
		"INSERT OR IGNORE INTO open_outcome (request_id, outcome, at) VALUES (?, 'claimed', ?)", { id, now })
	if not saved then
		return nil
	end
	return changed == 1
end

-- Opens a claimed request's page, writes how it ended and says so.
local function open_claimed(id: string, url: string, site: string)
	open_in_host(url, function(opened: boolean, why: string?)
		if opened then
			finish(id, "opened", "")
			tell("Opened " .. site .. where() .. ".")
		else
			local reason = why or "nothing on this device opened it"
			finish(id, "refused", reason)
			tell("Could not open " .. site .. where() .. ": " .. reason .. ".")
		end
	end)
end

-- Reads the link an agent asks to open, if one still waits for the owner.
local function look_for_asked()
	local before = if asked then asked.request_id else nil
	asked = nil
	local ok, rows = pcall((host :: any).chat_query,
		"SELECT request_id, url, deadline FROM open_request WHERE state = 'asked' ORDER BY pk DESC LIMIT " .. LOOK, {})
	if not ok or type(rows) ~= "table" then
		return
	end
	local now = clock.wall_ms()
	for _, r in rows do
		local id, deadline, site = r.request_id, r.deadline, M.site(r.url)
		if type(id) ~= "string" or id == "" or type(deadline) ~= "number" or now >= deadline or site == nil then
			continue
		end
		local done = facts.query("SELECT 1 AS n FROM open_outcome WHERE request_id = ?", { id })
		if done == nil or #done > 0 then
			continue
		end
		asked = { request_id = id, url = r.url, deadline = deadline, site = site }
		if id ~= before then
			-- The card goes when its time is up, with nobody touching the pad.
			host.after((deadline - now) / 1000 + 0.1, function()
				host.invalidate()
			end)
			host.invalidate()
		end
		return
	end
end

-- The card for the link an agent asks to open: the site, the whole address
-- as it would be opened, and the two answers well apart.
function M.card(): any?
	if asked == nil or S.read_only then
		return nil
	end
	if clock.wall_ms() >= asked.deadline then
		asked = nil
		return nil
	end
	local function words(text: string, extra: any): any
		local node: any = { type = "text", text = text, font = { size = 15 }, max_width = "infinity", frame_align = "leading" }
		for k, v in extra do
			node[k] = v
		end
		return node
	end
	return system.window("openlink.scroll", {
		type = "vstack", id = "openlink.card", padding = { 12, 16 }, spacing = 10, background = "background", corner = 12,
		children = {
			words("An agent on the Mac asks to open a page", { font = { size = 17, weight = "semibold" } }),
			words(asked.site, { id = "openlink.site", font = { size = 20, weight = "bold" } }),
			words("The whole address:", { font = { size = 13 }, color = "secondary" }),
			words(asked.url, { id = "openlink.address", font = { size = 15, design = "mono" }, background = "#EEF2F7", color = "#111827", corner = 8, padding = { 8, 10 } }),
			words("It opens only if you tap Open.", { font = { size = 13 }, color = "secondary" }),
			decide.row({
				{ type = "button", id = OPEN .. asked.request_id, title = "Open", style = "prominent" },
				{ type = "button", id = DONT .. asked.request_id, title = "Don't open", style = "bordered" },
			}, { id = "openlink.buttons" }),
		},
	})
end

-- The owner's answer on the card; true when the tap was one of its buttons.
-- The button names the request it was drawn for, so a tap that lands as one
-- card gives way to another answers neither.
function M.action(id: string): boolean
	local open = string.sub(id, 1, #OPEN) == OPEN
	if not open and string.sub(id, 1, #DONT) ~= DONT then
		return false
	end
	local a = asked
	if a == nil or S.read_only or string.sub(id, (if open then #OPEN else #DONT) + 1) ~= a.request_id then
		return true
	end
	local now = clock.wall_ms()
	asked = nil
	host.invalidate()
	if now < a.deadline and claim(a.request_id, now) then
		if open then
			open_claimed(a.request_id, a.url, a.site)
		else
			finish(a.request_id, "refused", "the owner chose not to open it")
		end
	end
	return true
end

-- Looks at the service's requests and acts on the one a pad may act on. Called
-- when the chat replica changes and when Jevons comes in front.
function M.sync()
	local h: any = host
	if type(h.chat_query) ~= "function" or not facts.ready() then
		return
	end
	look_for_asked()
	local ok, rows = pcall(h.chat_query,
		"SELECT request_id, url, deadline FROM open_request WHERE state = 'requested' ORDER BY pk DESC LIMIT " .. LOOK, {})
	if not ok or type(rows) ~= "table" then
		return
	end
	local now = clock.wall_ms()
	for _, r in rows do
		local id, url, deadline = r.request_id, r.url, r.deadline
		if type(id) ~= "string" or id == "" or type(deadline) ~= "number" or now >= deadline then
			continue
		end
		-- Behind another app the system would refuse to start a page, quietly.
		-- The request waits; coming in front calls this again.
		if not in_front() then
			return
		end
		local mine = claim(id, now)
		if mine == nil then
			-- Nothing to say it was claimed: do not act, or a sync could act twice.
			return
		end
		if not mine then
			continue
		end
		local site = M.site(url)
		if site == nil then
			finish(id, "refused", "only https addresses open")
			tell("Refused to open a link: only https addresses open.")
			continue
		end
		open_claimed(id, url, site)
	end
end

-- The owner chose a topic by hand. If one of its links says to open, open it,
-- and say so. No request is in this: it is the owner's own choice, on this
-- device, and happens once per choice.
function M.on_topic_pick(topic: any)
	local list = if type(topic) == "table" then topic.links else nil
	if type(list) ~= "table" then
		return
	end
	for _, link in list do
		if type(link) == "table" and link.open == true then
			local site = M.site(link.url)
			if site == nil then
				return
			end
			open_in_host(link.url, function(opened: boolean, why: string?)
				if opened then
					tell("Opened " .. site .. where() .. ".")
				else
					tell("Could not open " .. site .. where() .. ": " .. (why or "nothing on this device opened it") .. ".")
				end
				host.invalidate()
			end)
			return
		end
	end
end

return M
