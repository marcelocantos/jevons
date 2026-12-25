--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- "send <person> my live location for <duration>" (docs/design/live-location.md).
--
-- The host holds the create path, the write token and the link. This module
-- parses the phrase, asks once who the person is, writes the share as a
-- sqlpipe fact (who, until, never the link), and lists it while it runs for
-- its topic. A link goes by Signal to two roles only: the owner's Note to
-- Self, and the wife the owner chose at the Mac. A request for her starts at
-- once, and only from the owner's own words here. Anyone else named is
-- confirmed and gets the share sheet. A Mac request is for Note to Self
-- only, and is still authorised at mint.

local S = require("state")
local facts = require("facts")
local json = require("json")
local clock = require("clock")
local system = require("system")
local decide = require("decide")
local phrase = require("phrase")
local acknowledge = require("acknowledge")

local M = {}

local SHARE = "liveloc.share"
local SIGNAL = "liveloc.signal"
local SELF = "Signal Note to Self"
local WIFE = "your wife"
local UNSENT = "signal" -- the service ended a share whose link did not go
-- Every role a link can be sent to, how it is shown, and the host's word
-- for it: both what it says it can seal for, and what it is asked for.
local ROLES: { [string]: { shown: string, seal: string } } = {
	self = { shown = SELF, seal = "signal_self" },
	wife = { shown = WIFE, seal = "signal_wife" },
}
local CANCEL = "liveloc.cancel"
local YES = "liveloc.yes"
local ACCESS_SETTINGS = "liveloc.access.settings"
local ACCESS_BACKGROUND = "liveloc.access.background"
local ACCESS_DISMISS = "liveloc.access.dismiss"
local PERSON_PREFIX = "liveloc.person."

-- pending confirmation, or a question about who the person is.
local ask: any = nil
local failure: string? = nil
local reader: string? = nil
local stop_share: (string) -> ()
local dismiss_request: () -> ()
local forget: () -> ()
local last_grants: { [string]: string } = {}
local function grant_readers()
	local h: any = host
	if type(h.live_location_readers) ~= "function" or not facts.ready() then return end
	local st = h.live_location()
	if not st or not st.on or not st.id then
		if next(last_grants) then facts.exec("DELETE FROM location_grant", {}) end
		last_grants = {}
		return
	end
	local grants = h.live_location_readers()
	if not grants then return end
	for _, g in grants do
		if last_grants[g.reader] == g.envelope then continue end
		if facts.exec([[INSERT INTO location_grant(share_id,reader,envelope) VALUES(?,?,?)
			ON CONFLICT(share_id,reader) DO UPDATE SET envelope=excluded.envelope WHERE envelope!=excluded.envelope]],
			{g.id, g.reader, g.envelope}) then last_grants[g.reader] = g.envelope end
	end
end
-- last host status, so the card can redraw without asking sqlpipe for a secret.
local host_status: any = nil

local function trim(s: string): string
	return (string.gsub(s, "^%s*(.-)%s*$", "%1"))
end

local function words(text: string): { string }
	-- phrase.command reads a curly apostrophe, a dash or an ellipsis as its
	-- ASCII form, so none is a letter below. An apostrophe joins a word ("don't").
	local flat = phrase.command(text)
	flat = string.gsub(flat, "'", "")
	flat = string.gsub(flat, "[^%w\128-\255]+", " ")
	-- "30min" is "30 min".
	flat = string.gsub(flat, "(%d)(%a)", "%1 %2")
	local out = {}
	for w in string.gmatch(flat, "%S+") do
		table.insert(out, w)
	end
	return out
end

local NUMBERS: { [string]: number } = {
	one = 1, two = 2, three = 3, four = 4, five = 5, six = 6, seven = 7, eight = 8, nine = 9, ten = 10,
	eleven = 11, twelve = 12, fifteen = 15, twenty = 20, thirty = 30, forty = 40, fifty = 50, sixty = 60, ninety = 90,
}

local function duration_ms(said: { string }, from: number): (number?, number)
	-- returns milliseconds, and the index after the duration words
	local i = from
	if said[i] == "for" then
		i += 1
	end
	if said[i] == "the" and said[i + 1] == "next" then
		i += 2
		if said[i] == "hour" then
			return 60 * 60 * 1000, i + 1
		end
	end
	local article = said[i] == "a" or said[i] == "an"
	if article and said[i + 1] == "hour" and said[i + 2] == "and" and said[i + 3] == "a" and said[i + 4] == "half" then
		return 90 * 60 * 1000, i + 5
	end
	if article and said[i + 1] == "hour" then
		return 60 * 60 * 1000, i + 2
	end
	local half = if article then i + 1 else i
	if said[half] == "half" then
		local hour = if said[half + 1] == "an" or said[half + 1] == "a" then half + 2 else half + 1
		if said[hour] == "hour" then
			return 30 * 60 * 1000, hour + 1
		end
	end
	local n = if string.match(said[i] or "", "^%d+$") then tonumber(said[i]) else NUMBERS[said[i] or ""]
	local unit = said[i + 1]
	if n and (unit == "minutes" or unit == "minute" or unit == "mins" or unit == "min") then
		return n * 60 * 1000, i + 2
	end
	if n and (unit == "hours" or unit == "hour" or unit == "hrs" or unit == "hr") then
		return n * 60 * 60 * 1000, i + 2
	end
	-- None given. Words cut off after "for" are not that.
	if said[from] == nil then
		return 60 * 60 * 1000, from
	end
	return nil, from
end

-- The phrase, or nil when the words are something else.
function M.parse(text: string): { person: string, ms: number }?
	local said = words(text)
	if said[1] == "hey" or said[1] == "hay" then
		table.remove(said, 1)
		if said[1] then
			table.remove(said, 1)
		end
	end
	if said[1] ~= "send" then
		return nil
	end
	-- send <person> my live location [for <duration>]
	local my = nil
	for i = 2, #said do
		if said[i] == "my" and said[i + 1] == "live" and said[i + 2] == "location" then
			my = i
			break
		end
	end
	if my == nil or my == 2 then
		return nil
	end
	local person = table.concat(said, " ", 2, my - 1)
	if person == "" then
		return nil
	end
	local ms, after = duration_ms(said, my + 3)
	if ms == nil or after <= #said then
		return nil
	end
	if ms < 5 * 60 * 1000 then
		ms = 5 * 60 * 1000
	end
	if ms > 24 * 60 * 60 * 1000 then
		ms = 24 * 60 * 60 * 1000
	end
	return { person = person, ms = ms }
end

-- The owner's wife, asked for in the whole message and nothing else: a
-- phrase inside a longer one, a question or a quotation is not a request.
-- { ms } to start; { ms, short } when the time asked for is out of range.
--
-- Only plain words may start one: letters, digits, spaces, and a comma,
-- full stop, hyphen or exclamation mark. Anything else (a quote mark of
-- any kind, a bracket, a backtick, a question mark, a new line, any
-- character outside ASCII) means the words are about the request, not
-- the request, and they go to the agent.
local PLAIN = "^[%a%d ,%.%-!]+$"
function M.parse_wife(text: string): { ms: number, refused: boolean }?
	if not string.find(text, PLAIN) then
		return nil
	end
	local said = words(text)
	local i = 1
	-- Takes the words given if they come next.
	local function take(...: string): boolean
		for n, w in { ... } do
			if said[i + n - 1] ~= w then return false end
		end
		i += select("#", ...)
		return true
	end
	if take("hey", "jevons") or take("hay", "jevons") or take("jevons") then end
	take("please")
	if not (take("share") or take("send")) then
		return nil
	end
	local ms: number? = nil
	local live = true
	local function duration()
		if ms == nil and said[i] ~= nil then
			local got, after = duration_ms(said, i)
			if got ~= nil then
				ms, i = got, after
			end
		end
	end
	local function location(): boolean
		if take("my", "live", "location") then return true end
		live = false
		return take("my", "location")
	end
	if take("my", "wife") or take("with", "my", "wife") then
		if not location() then return nil end
	else
		if not location() then return nil end
		duration()
		if not (take("with", "my", "wife") or take("to", "my", "wife")) then
			return nil
		end
	end
	duration()
	if take("please") or take("thanks") or take("thank", "you") then end
	if i <= #said then
		return nil
	end
	-- "my location" alone may mean where I am now. With a time it cannot.
	if ms == nil and not live then
		return nil
	end
	local long = ms or 60 * 60 * 1000
	return { ms = long, refused = long < 5 * 60 * 1000 or long > 24 * 60 * 60 * 1000 }
end

function M.stop_phrase(text: string): boolean
	local said = table.concat(words(text), " ")
	return said == "stop sharing my location" or said == "stop sharing location" or said == "stop the location share"
		or said == "stop sharing my live location"
end

local function stop_wife_phrase(text: string): boolean
	local said = table.concat(words(text), " ")
	return said == "stop sharing my location with my wife" or said == "stop sharing my live location with my wife"
end

-- Who a name means: one the owner settled on a pad, the last one first. Or
-- what they call someone in messages (nicknames.go), when it is plain who that
-- is, with whether they approved a message to that person by the name (a
-- program on the Mac can enter one too, and that is only offered to them) and
-- the nickname as they write it.
local function known_person(spoken: string): (string?, boolean, string?)
	local rows = facts.query("SELECT name FROM location_person WHERE spoken = ? OR name = ? ORDER BY at DESC", { spoken, spoken })
	if rows and rows[1] and type(rows[1].name) == "string" then
		return rows[1].name, true, nil
	end
	local h: any = host
	if type(h.chat_query) == "function" then
		local ok, held = pcall(h.chat_query, "SELECT value FROM remembered WHERE source = 'nickname' AND key = ?", { string.lower(spoken) })
		if ok and type(held) == "table" and held[1] then
			local value: any = json.decode(held[1].value)
			if type(value) == "table" and type(value.name) == "string" then
				return value.name, value.approved == true, if type(value.alias) == "string" then value.alias else spoken
			end
		end
	end
	return nil, false, nil
end

local function remember_person(spoken: string, name: string)
	facts.exec(
		"INSERT INTO location_person (name, spoken, channel, at) VALUES (?, ?, 'signal', ?) ON CONFLICT(name) DO UPDATE SET spoken = excluded.spoken, at = excluded.at",
		{ name, spoken, facts.choice_ms() }
	)
end

local function contacts(spoken: string): { string }
	local h: any = host
	if type(h.contacts_match) ~= "function" then
		return {}
	end
	if type(h.permission) == "function" then
		local state = h.permission("android.permission.READ_CONTACTS", { request = false })
		if state ~= "granted" then
			return {}
		end
	end
	local ok, got = pcall(h.contacts_match, spoken)
	if not ok or type(got) ~= "table" or type(got.matches) ~= "table" then
		return {}
	end
	local out = {}
	for _, name in got.matches do
		if type(name) == "string" then
			table.insert(out, name)
		end
	end
	return out
end

-- Whether this host is publishing: true, false, or nil when this pad cannot
-- publish (no live_location primitive). Every Android pad has the primitive,
-- including one that is not the device currently sharing.
local function host_on(): boolean?
	local h: any = host
	if type(h.live_location) ~= "function" then
		return nil
	end
	local ok, st = pcall(h.live_location)
	if ok and type(st) == "table" then
		return st.on == true
	end
	if host_status ~= nil and host_status.on ~= nil then
		return host_status.on == true
	end
	return false
end

local function own_running(): any?
	local now = clock.wall_ms()
	local rows = facts.query("SELECT share_id, recipient, until FROM location_share WHERE until > ? AND share_id NOT IN (SELECT share_id FROM location_stop)", { now })
	if rows and rows[1] then
		return rows[1]
	end
	return nil
end

-- After a process death the host is idle and the fact still says running.
-- Write location_stop so the Mac takes the share off the relay.
local function recover_dead_share()
	local h: any = host
	if type(h.live_location) ~= "function" then
		return
	end
	if not facts.ready() then
		return
	end
	if host_on() == true then
		return
	end
	local now = clock.wall_ms()
	local rows = facts.query("SELECT share_id FROM location_share WHERE until > ? AND share_id NOT IN (SELECT share_id FROM location_stop)", { now })
	if rows == nil then
		return
	end
	for _, row in rows do
		if type(row.share_id) == "string" and row.share_id ~= "" then
			facts.exec("INSERT OR IGNORE INTO location_interruption(share_id,cause) VALUES (?, ?)", {row.share_id, "interrupted"})
			facts.exec("INSERT OR IGNORE INTO location_stop (share_id, at) VALUES (?, ?)", { row.share_id, clock.wall_ms() })
			facts.exec("UPDATE location_share SET link = '' WHERE share_id = ?", { row.share_id })
			facts.exec("DELETE FROM location_signal WHERE share_id = ?", { row.share_id })
		end
	end
end

-- Own shares are ids in this device's location_share. Other devices' shares
-- arrive as location_sharing. A host that is not publishing hides only its
-- own shares; other devices' rows still show, minus ids already in local
-- location_stop. While this host is publishing, prefer its own share so Stop
-- ends that one. The card, the Stop button and voice stop all use this.
local function own_share_ids(): { [string]: boolean }
	local ids: { [string]: boolean } = {}
	local rows = facts.query("SELECT share_id FROM location_share", {})
	if rows == nil then
		return ids
	end
	for _, row in rows do
		if type(row.share_id) == "string" and row.share_id ~= "" then
			ids[row.share_id] = true
		end
	end
	return ids
end

local function locally_stopped(share_id: string): boolean
	local rows = facts.query("SELECT share_id FROM location_stop WHERE share_id = ?", { share_id })
	return rows ~= nil and rows[1] ~= nil
end

-- Host is publishing but this VM never wrote location_share: the mint
-- callback was dropped when the Luau VM was replaced (PadSession.Answer
-- drops a callback whose owner is no longer the current VM). The host
-- still holds {id, recipient, until}. Without this the card and Stop
-- would be absent while the position is live.
local function host_published(): any?
	local h: any = host
	local st: any = nil
	if type(h.live_location) == "function" then
		local ok, got = pcall(h.live_location)
		if ok and type(got) == "table" then
			st = got
		end
	end
	if (st == nil or st.on ~= true) and host_status ~= nil then
		st = host_status
	end
	if type(st) ~= "table" or st.on ~= true then
		return nil
	end
	local id = st.id
	if type(id) ~= "string" or id == "" then
		return nil
	end
	return { share_id = id, recipient = st.recipient, ["until"] = st["until"] }
end

local function drop_finished_signals() end
local function publishing_share_stopped(): boolean
	return false
end

local function running(): any?
	drop_finished_signals()
	recover_dead_share()
	local now = clock.wall_ms()
	local on = host_on()
	local own = own_running()
	if on == true then
		if own then
			return own
		end
		local published = host_published()
		if published then
			-- The share is a sqlpipe fact. Write it so Stop and every other
			-- device see the same row the callback would have written.
			facts.exec(
				"INSERT OR IGNORE INTO location_share (share_id, recipient, started_at, until, link, at) VALUES (?, ?, ?, ?, '', ?)",
				{ published.share_id, tostring(published.recipient or ""), clock.wall_ms(), tonumber(published["until"]) or 0, clock.wall_ms() }
			)
			return published
		end
		return nil
	end
	local hide_own = on == false
	local mine = if hide_own then own_share_ids() else nil
	local h: any = host
	if h.chat_query then
		local ok, rows = pcall(h.chat_query, "SELECT share_id, recipient, until, stopped_at FROM location_sharing WHERE stopped_at = 0 AND until > ? ORDER BY started_at DESC", { now })
		if ok and type(rows) == "table" then
			for _, row in rows do
				local id = row.share_id
				if type(id) == "string" and id ~= "" and not locally_stopped(id) then
					if mine == nil or not mine[id] then
						return row
					end
				end
			end
		end
	end
	if hide_own then
		return nil
	end
	return own
end

local function duration_words(ms: number): string
	if ms == 30 * 60 * 1000 then
		return "half an hour"
	end
	if ms == 60 * 60 * 1000 then
		return "one hour"
	end
	if ms % (60 * 60 * 1000) == 0 then
		local h = ms / (60 * 60 * 1000)
		return if h == 1 then "one hour" else tostring(h) .. " hours"
	end
	local m = math.floor(ms / 60000)
	return tostring(m) .. " minutes"
end

local begin: (string?, string, number) -> ()
local starting = false -- the host has not yet answered a start for her

-- Her share starts from her name alone. False when this pad cannot publish:
-- the words then go to the agent, which can ask the phone.
local function take_wife(asked: { ms: number, refused: boolean }): boolean
	local h: any = host
	if type(h.live_location_start) ~= "function" then
		return false
	end
	if starting then
		return true -- the same words twice
	end
	ask = nil
	if asked.refused then
		failure = "Nothing was shared. A share lasts from five minutes to a day."
	elseif host_on() then
		local now = running()
		local who = if now then now.recipient else "someone"
		failure = if who == WIFE
			then "Your wife can already see your live location, until " .. clock.wake_time(math.floor(now["until"] / 1000)) .. "."
			else "Nothing was shared with your wife. You are already sharing with " .. who .. ". Stop that first."
	else
		failure = nil
		begin("wife", WIFE, asked.ms)
	end
	acknowledge.reply(if failure then failure else "Sharing your live location with your wife for " .. duration_words(asked.ms) .. ".")
	host.invalidate()
	return true
end

function M.take(text: string): boolean
	if M.stop_phrase(text) then
		M.stop()
		acknowledge.reply("Stopped sharing your location.")
		return true
	end
	if stop_wife_phrase(text) then
		for _, share in M.shares() do
			if share.recipient == WIFE then
				stop_share(share.share_id)
				acknowledge.reply("Stopped sharing your location with your wife.")
				return true
			end
		end
		S.show_toast("Your live location is not being shared with your wife.", true)
		return true
	end
	local wife = M.parse_wife(text)
	if wife then
		return take_wife(wife)
	end
	local parsed = M.parse(text)
	-- "my wife" said any other way is for the agent. The person Signal can
	-- reach and a name remembered for the share sheet are never one.
	if parsed == nil or parsed.person == "my wife" then
		return false
	end
	if parsed.person == "me" or parsed.person == "myself" or parsed.person == "my signal" then
		ask = { kind = "confirm", person = SELF, self_only = true, ms = parsed.ms }
		acknowledge.reply("Share your live location with yourself for " .. duration_words(parsed.ms) .. "? Confirm on the card.")
		host.invalidate()
		return true
	end
	local name, settled, nickname = known_person(parsed.person)
	if name ~= nil and not settled then
		ask = { kind = "which", person = parsed.person, ms = parsed.ms, matches = { name }, nickname = nickname }
		acknowledge.reply("Is " .. (nickname or parsed.person) .. " " .. name .. "? Choose on the card.")
		host.invalidate()
		return true
	end
	local matches = if name then { name } else contacts(parsed.person)
	if name == nil and #matches == 1 then
		name = matches[1]
		remember_person(parsed.person, name)
	end
	if name == nil and #matches > 1 then
		ask = { kind = "which", person = parsed.person, ms = parsed.ms, matches = matches }
		acknowledge.reply("Which " .. parsed.person .. "? Choose on the card.")
		host.invalidate()
		return true
	end
	if name == nil then
		ask = { kind = "who", person = parsed.person, ms = parsed.ms }
		acknowledge.reply("I don’t know who " .. parsed.person .. " is. Say who on the card.")
		host.invalidate()
		return true
	end
	ask = { kind = "confirm", person = name, spoken = parsed.person, ms = parsed.ms, nickname = nickname }
	acknowledge.reply("Share your live location with " .. name .. " for " .. duration_words(parsed.ms) .. "? Confirm on the card.")
	host.invalidate()
	return true
end

local function save_share(r: any, person: string, signal: boolean): boolean
	local saved = facts.exec(
		"INSERT OR IGNORE INTO location_share (share_id, recipient, started_at, until, link, at) VALUES (?, ?, ?, ?, '', ?)",
		{ r.id, person, clock.wall_ms(), r["until"], clock.wall_ms() }
	)
	if signal then
		if not saved or type(r.sealed_secret) ~= "string" or r.sealed_secret == ""
			or not facts.exec("INSERT INTO location_signal (share_id, sealed_secret) VALUES (?, ?)", { r.id, r.sealed_secret }) then
			M.stop()
			S.show_toast("Could not save the Signal share. Sharing stopped.", true)
			return false
		end
	else
		local h: any = host
		if type(h.live_location_offer) == "function" then
			h.live_location_offer(function(_o: any) end)
		end
	end
	host.invalidate()
	return true
end

local function start_share(signal: boolean)
	if ask == nil or ask.kind ~= "confirm" then
		return
	end
	signal = signal or ask.self_only == true
	local person, ms = if signal then SELF else ask.person, ask.ms
	ask = nil
	begin(if signal then "self" else nil, person, ms)
end

-- role: who Signal takes the link to, or nil for the share sheet.
function begin(role: string?, person: string, ms: number)
	local signal = role ~= nil
	local h: any = host
	if type(h.live_location_start) ~= "function" then
		S.show_toast("This device cannot share location.", true)
		return
	end
	if role then
		local ok, st = pcall(h.live_location)
		if not ok or type(st) ~= "table" or st[ROLES[role].seal] ~= true then
			S.show_toast("Update Jevons on this phone to send to Signal.", true)
			return
		end
	end
	local function go()
		local until_ms = clock.wall_ms() + ms
		starting = role == "wife"
		h.live_location_start({ recipient = person, until_ms = until_ms, signal_self = role == "self",
			signal_wife = if role == "wife" then true else nil }, function(r: any)
			starting = false
			if type(r) ~= "table" or r.error then
				failure = if role == "wife" and type(r) == "table"
					then "Nothing was shared with your wife. " .. tostring(r.error)
					else "The phone could not start sharing. Check location access and the connection."
				S.show_toast(if type(r) == "table" and r.error then tostring(r.error) else "The share could not start.", true)
				host.invalidate()
				return
			end
			save_share(r, person, signal)
		end)
	end
	if system.has("permission") then
		system.permission("location", true, function(state: string)
			if state ~= "granted" then
				failure = "Location is off, so the share cannot start."
				S.show_toast(failure, true)
				return
			end
			go()
		end)
	else
		go()
	end
end

local function failed(id: string, code: string, message: string)
	if not facts.exec("UPDATE location_attempt SET failure = ? WHERE request_id = ?", { code, id }) then
		message ..= " Could not save the error."
	end
	S.show_toast(message, true)
	host.invalidate()
end

local sync_when_ready = false

-- The location access a requested share is waiting on. Process-local UI state only: the
-- request itself is the sqlpipe fact, and a restart simply asks again if still needed.
--   step "foreground": Android's prompt is up (or about to be)
--   step "settings":   Android will not ask again; Settings is the only way
--   step "background": the share runs; locked-phone starts need "Allow all the time"
local access: any = nil
local access_tried: { [string]: boolean } = {}

local function location_state(name: string): string
	local h: any = host
	if type(h.permission) ~= "function" or not system.has("permission") then
		return "granted"
	end
	local ok, state = pcall(h.permission, name, { request = false })
	return if ok and type(state) == "string" then state else "denied"
end

local function app_in_front(): boolean
	return S.lifecycle == nil or S.lifecycle == "active"
end

local function clear_open_notice()
	local h: any = host
	if type(h.live_location_notice) == "function" then
		pcall(h.live_location_notice, "clear")
	end
end

-- After the share is up: shares that start with the phone locked need "Allow all the time".
local function offer_background()
	if location_state("android.permission.ACCESS_BACKGROUND_LOCATION") == "granted" then
		return
	end
	access = { step = "background" }
	host.invalidate()
end

-- A delivered or expired signal is no longer a secret the device must hold.
function drop_finished_signals()
	local h: any = host
	if type(h.chat_query) == "function" then
		local ok, rows = pcall(h.chat_query, "SELECT share_id FROM location_signal_delivery WHERE finished_at > 0", {})
		if ok and type(rows) == "table" then
			for _, row in rows do
				local id = row.share_id
				if type(id) == "string" and id ~= "" then
					facts.exec("DELETE FROM location_signal WHERE share_id = ?", { id })
				end
			end
		end
	end
	facts.exec("DELETE FROM location_signal WHERE share_id IN (SELECT share_id FROM location_share WHERE until <= ?)", { clock.wall_ms() })
end

-- The publishing host stops when the Mac has recorded this share as stopped.
-- A failed read is not a stop: the device keeps publishing until it sees one.
function publishing_share_stopped(): boolean
	local h: any = host
	local got, st = pcall(h.live_location)
	local status = if got and type(st) == "table" then st else nil
	if status == nil or status.on ~= true or type(status.id) ~= "string" or status.id == "" then
		return false
	end
	if type(h.chat_query) ~= "function" then
		return false
	end
	local ok, rows = pcall(h.chat_query, "SELECT stopped_at FROM location_sharing WHERE share_id = ?", { status.id })
	if not ok or type(rows) ~= "table" or rows[1] == nil then
		return false
	end
	return (tonumber(rows[1].stopped_at) or 0) > 0
end

-- Each pairing reads only its own chat master. Its registry id is
-- different from the host's pad_id. The Mac checks the pairing again
-- before the host may start collecting fixes.
function M.sync(info: any)
	local h: any = host
	-- An unpaired pad already holds the wrapped key in this process. Drop it
	-- before any platform work, including a read that is in flight.
	if type(info) == "table" and info.refused then
		forget()
		return
	end
	if S.platform ~= "android" or S.read_only or type(info) ~= "table" or info.state ~= "live" then
		return
	end
	if not facts.ready() then
		-- Android reports a replica once per change, even if the device
		-- schema is still opening. Read current state when both are ready.
		if not sync_when_ready then
			sync_when_ready = true
			facts.when_ready(function()
				sync_when_ready = false
				M.sync(h.chat_info())
			end)
		end
		return
	end
	drop_finished_signals()
	grant_readers()
	if publishing_share_stopped() then
		M.stop()
		return
	end
	local ok, rows = pcall(h.chat_query,
		"SELECT request_id, recipient, duration_ms, deadline, state, share_id, problem FROM location_request ORDER BY pk DESC LIMIT 1", {})
	local r = ok and type(rows) == "table" and rows[1]
	if not r then
		return
	end
	local id = r.request_id
	local got, st = pcall(h.live_location)
	local status = if got and type(st) == "table" then st else {}
	if status.request_id and status.request_id ~= "" then
		if status.request_id ~= id or r.state == "ended" or r.state == "failed" then
			if status.request_id == id and r.state == "failed" then
				S.show_toast(r.problem, true)
			end
			if status.on then
				M.stop()
			else
				h.live_location_stop(function() host.invalidate() end)
			end
		end
		return
	end
	-- A request from the Mac is for Note to Self only. Her share starts from
	-- the owner's words on this phone (M.parse_wife) and from nothing the
	-- Mac or another pad writes; the service and the phone refuse it too.
	local role = if r.recipient == "self" then ROLES.self else nil
	if r.state ~= "requested" or role == nil or r.share_id ~= ""
		or type(id) ~= "string" or id == "" or type(r.deadline) ~= "number" or clock.wall_ms() >= r.deadline
		or type(r.duration_ms) ~= "number" or r.duration_ms < 5 * 60000 or r.duration_ms > 24 * 60 * 60000 then
		return
	end
	-- Location access first, and nothing is claimed while the owner is being asked: the
	-- request stays open and starts the moment access is granted. Android prompts only from
	-- a window, so with the app behind a notice opens Jevons, and the prompt comes then
	-- (M.on_lifecycle). A refusal is claimed and reported at once, so the agent hears it
	-- rather than waiting out the deadline.
	if status[role.seal] == true and status.request_id ~= nil and type(h.live_location_start) == "function"
		and not status.on then
		local state = location_state("android.permission.ACCESS_FINE_LOCATION")
		if state ~= "granted" then
			if access ~= nil and access.id == id and access.step == "foreground" then
				return
			end
			if not app_in_front() then
				if not access_tried["notice:" .. id] then
					access_tried["notice:" .. id] = true
					if type(h.live_location_notice) == "function" then
						pcall(h.live_location_notice, "open")
					end
				end
				return
			end
			if state == "denied" and not access_tried[id] then
				access_tried[id] = true
				access = { id = id, step = "foreground" }
				host.invalidate()
				system.permission("location", true, function(after: string)
					if after == "granted" then
						access = nil
						clear_open_notice()
						host.invalidate()
						M.sync(h.chat_info())
						return
					end
					access = { id = id, step = "settings" }
					local saved = facts.exec("INSERT OR IGNORE INTO location_attempt (request_id) VALUES (?)", { id })
					if saved then
						failed(id, "permission", "Allow location access on this phone to share.")
					end
					host.invalidate()
				end)
				return
			end
			-- "blocked", or asked before: Android will not show its prompt again.
			access = { id = id, step = "settings" }
			local saved = facts.exec("INSERT OR IGNORE INTO location_attempt (request_id) VALUES (?)", { id })
			if saved then
				failed(id, "permission", "Allow location access on this phone to share.")
			end
			host.invalidate()
			return
		end
		clear_open_notice()
	end
	-- Claim before touching the host. A repeated sync, reload or process
	-- death can never cause a second start for the same request.
	local saved, changed = facts.exec("INSERT OR IGNORE INTO location_attempt (request_id) VALUES (?)", { id })
	if not saved then
		S.show_toast("Could not save the location request. Sharing is off.", true)
		host.invalidate()
		return
	end
	if changed ~= 1 then return end
	if status[role.seal] ~= true or status.request_id == nil or type(h.live_location_start) ~= "function" then
		failed(id, "unsupported", "Update Jevons to start a share from the Mac.")
	elseif status.on then
		failed(id, "busy", "A location share is already running.")
	else
		local started = pcall(h.live_location_start, {
			request_id = id, recipient = role.shown, duration_ms = r.duration_ms, [role.seal] = true,
		}, function(result: any)
			if type(result) ~= "table" or result.error then
				if type(result) == "table" and result.error == "denied" then
					failed(id, "permission", "Allow location access on this phone to share.")
				elseif type(result) == "table" and result.background_location then
					failed(id, "background", "To start shares while locked, set Jevons location access to Allow all the time.")
				elseif type(result) == "table" and result.refused then
					failed(id, "foreground", "Android stopped the share from starting. Open Jevons and try again.")
				else
					failed(id, "start", "The requested location share could not start.")
				end
			elseif not save_share(result, role.shown, true) then
				failed(id, "storage", "Could not save the Signal share. Sharing stopped.")
			else
				offer_background()
			end
		end)
		if not started then
			failed(id, "start", "The requested location share could not start.")
		end
	end
end

function M.stop()
	local share = running()
	ask = nil
	if share and share.share_id then
		facts.exec("INSERT OR IGNORE INTO location_stop (share_id, at) VALUES (?, ?)", { share.share_id, clock.wall_ms() })
		facts.exec("UPDATE location_share SET link = '' WHERE share_id = ?", { share.share_id })
		facts.exec("DELETE FROM location_signal WHERE share_id = ?", { share.share_id })
	end
	local h: any = host
	if type(h.live_location_stop) == "function" then
		h.live_location_stop(function(_r: any)
			host.invalidate()
		end)
	end
	host.invalidate()
end

function M.action(id: string, _value: any): boolean
	local target = string.match(id, "^liveloc%.stop%.(.+)$")
	if target then
		stop_share(target)
		return true
	end
	if id == "liveloc.dismiss" then
		if failure then failure = nil else dismiss_request() end
		host.invalidate()
		return true
	end
	if id == SHARE or id == YES or id == SIGNAL then
		start_share(id == SIGNAL)
		return true
	end
	if id == CANCEL then
		ask = nil
		host.invalidate()
		return true
	end
	if id == ACCESS_SETTINGS then
		system.open_settings("app")
		return true
	end
	if id == ACCESS_BACKGROUND then
		-- Android opens the app's own location page; "Allow all the time" is the choice.
		system.permission("location_always", true, function(after: string)
			if after == "granted" then
				access = nil
			elseif after == "blocked" then
				system.open_settings("app")
			end
			host.invalidate()
		end)
		return true
	end
	if id == ACCESS_DISMISS then
		access = nil
		host.invalidate()
		return true
	end
	if string.sub(id, 1, #PERSON_PREFIX) == PERSON_PREFIX and ask and ask.kind == "which" then
		local i = tonumber(string.sub(id, #PERSON_PREFIX + 1))
		local name = i and ask.matches[i]
		if type(name) == "string" then
			remember_person(ask.person, name)
			ask = { kind = "confirm", person = name, spoken = ask.person, ms = ask.ms }
			host.invalidate()
		end
		return true
	end
	if id == "liveloc.remember" and ask and ask.kind == "who" then
		remember_person(ask.person, ask.person)
		ask = { kind = "confirm", person = ask.person, spoken = ask.person, ms = ask.ms }
		host.invalidate()
		return true
	end
	return false
end

function M.start()
	facts.when_ready(function()
		running() -- reconcile a stopped process or a mint that outlived its VM
		-- Only discard expired rows. An offline Stop must still reach the
		-- service, even if the app restarted before it could sync.
		facts.exec("DELETE FROM location_share WHERE until <= ?", {clock.wall_ms()})
		facts.exec("DELETE FROM location_grant WHERE share_id NOT IN (SELECT share_id FROM location_share) OR share_id IN (SELECT share_id FROM location_stop)", {})
		local h: any = host
		if type(h.location_reader) == "function" then
			reader = h.location_reader()
			if reader then facts.exec([[INSERT INTO location_reader(pk,public_key) VALUES(1,?)
				ON CONFLICT(pk) DO UPDATE SET public_key=excluded.public_key WHERE public_key!=excluded.public_key]], {reader}) end
		end
		grant_readers()
	end)
end

-- A request that arrived with the app behind is still open; now that Jevons is in front,
-- ask for the access it is waiting on.
function M.on_lifecycle(state: string)
	if state ~= "active" then
		M.begin_view(false)
		M.end_view()
	end
	if state ~= "active" or S.platform ~= "android" then
		return
	end
	local h: any = host
	if type(h.chat_info) == "function" then
		M.sync(h.chat_info())
	end
end

function M.on_share(ev: any)
	host_status = ev
	if ev.ended_id and ev.reason == "gone" then
		facts.exec("INSERT OR IGNORE INTO location_interruption(share_id,cause) VALUES (?, ?)", {ev.ended_id, "gone"})
		facts.exec("INSERT OR IGNORE INTO location_stop (share_id, at) VALUES (?, ?)", { ev.ended_id, clock.wall_ms() })
	end
	if ev.on == false then recover_dead_share() end
	grant_readers()
	-- A stop and the next request may arrive in the same replica change.
	-- Re-read the current request once the host has stopped the old one.
	local h: any = host
	if ev.on == false and h.chat_info then
		M.sync(h.chat_info())
	end
	host.invalidate()
end

-- The share stopped by voice first, then any other device’s.
function M.shares(): { any }
	local first = running()
	if first == nil then
		return {}
	end
	local out: { any } = { first }
	local h: any = host
	if h.chat_query then
		local mine = if host_on() == false then own_share_ids() else {}
		local ok, rows = pcall(h.chat_query, "SELECT share_id, recipient, until FROM location_sharing WHERE stopped_at = 0 AND until > ? ORDER BY started_at DESC", { clock.wall_ms() })
		if ok and type(rows) == "table" then
			for _, row in rows do
				if row.share_id ~= first.share_id and not mine[row.share_id] and not locally_stopped(row.share_id) then
					table.insert(out, row)
				end
			end
		end
	end
	return out
end

local function started_at(share_id: string): number?
	local rows = facts.query("SELECT started_at FROM location_share WHERE share_id = ?", { share_id })
	if rows and rows[1] then
		return tonumber(rows[1].started_at)
	end
	local h: any = host
	local ok, got = pcall(h.chat_query, "SELECT started_at FROM location_sharing WHERE share_id = ?", { share_id })
	return if ok and type(got) == "table" and got[1] then tonumber(got[1].started_at) else nil
end

-- Registers a redraw for the moment `at_ms` (wall clock) is reached.
local function look_again(name: string, at_ms: number)
	clock.due(name, clock.uptime() + math.max(0, at_ms - clock.wall_ms()) / 1000 + 1)
end

-- What is wrong with a running share, in words, or nil. Signal: the Mac says
-- the link was not sent, or has not said it was for SIGNAL_WAIT_MS (its own
-- sender gives up at 90 s). Position: this phone is the one sharing and has
-- had no fix for three of the host's own intervals, FIX_WAIT seconds at the
-- least. Upload: this phone is the one sharing, its last tries to reach the
-- relay have failed, and the relay last answered UPLOAD_WAIT_MS ago or more.
-- The host says only when it last got an answer and whether the tries are
-- failing now (uploaded_at, failing). One retry, or the long quiet of a phone
-- at rest, is neither: at rest the host asks the relay every 45 seconds, and
-- a minute without an answer is the relay about to forget the share.
local SIGNAL_WAIT_MS = 2 * 60 * 1000
local UPLOAD_WAIT_MS = 60 * 1000
local FIX_WAIT = 5 * 60
local fixed: { id: string, at: number } = { id = "", at = 0 }

-- Why the relay cannot be reached, as far as the phone can tell.
local function upload_reason(): string
	local h: any = host
	if type(h.facts) == "function" then
		local ok, net = pcall(h.facts, "network")
		if ok and type(net) == "table" and net.online == false then
			return "the phone is offline"
		end
	end
	return "the location server is not answering"
end

local function trouble(share: any): string?
	local now = clock.wall_ms()
	local h: any = host
	local ok, rows = pcall(h.chat_query, "SELECT finished_at, problem FROM location_signal_delivery WHERE share_id = ?", { share.share_id })
	local delivery = ok and type(rows) == "table" and rows[1]
	local finished = delivery and (tonumber(delivery.finished_at) or 0) > 0
	if finished and delivery.problem ~= "" then
		return "Signal: " .. tostring(delivery.problem)
	end
	if not finished and (delivery or share.recipient == SELF or share.recipient == WIFE) then
		local from = started_at(share.share_id)
		if from then
			if now - from >= SIGNAL_WAIT_MS then
				return "The link has not reached Signal."
			end
			look_again("liveloc.signal", from + SIGNAL_WAIT_MS)
		end
	end
	local got, st = pcall(h.live_location)
	if got and type(st) == "table" and st.on == true and st.id == share.share_id then
		if st.failing == true then
			local answered = tonumber(st.uploaded_at) or 0
			if answered > 0 then
				if now - answered >= UPLOAD_WAIT_MS then
					return "Your location isn't getting out: " .. upload_reason() .. "."
				end
				look_again("liveloc.upload", answered + UPLOAD_WAIT_MS)
			end
		else
			clock.due("liveloc.upload", nil)
		end
		if fixed.id ~= share.share_id then
			-- First seen now (a new share, or a new bundle under one).
			fixed = { id = share.share_id, at = clock.uptime() }
		end
		local quiet = clock.uptime() - fixed.at
		local wait = math.max(FIX_WAIT, 3 * (tonumber(st.every) or 0))
		if quiet >= wait then
			return "This phone has had no position for " .. tostring(math.floor(quiet / 60)) .. " minutes."
		end
		clock.due("liveloc.fix", fixed.at + wait + 1)
	end
	return nil
end

-- A position reached this device's share.
function M.on_fix(ev: any)
	if type(ev) == "table" and ev.error == nil then
		fixed.at = clock.uptime()
	end
end

-- Ends one share: this device's own as the voice does, another's by the
-- fact alone.
function stop_share(share_id: string)
	local first = running()
	if first and first.share_id == share_id then
		M.stop()
		return
	end
	facts.exec("INSERT OR IGNORE INTO location_stop (share_id, at) VALUES (?, ?)", { share_id, clock.wall_ms() })
	host.invalidate()
end

-- The last share asked for from the Mac, if it failed and the owner has not
-- put that away: until it would have ended. Not while the card that says how
-- to allow location is up, which says it better.
local function failed_request(): any?
	local h: any = host
	if access ~= nil or type(h.chat_query) ~= "function" then
		return nil
	end
	local ok, rows = pcall(h.chat_query, "SELECT request_id, state, problem, requested_at, duration_ms FROM location_request ORDER BY pk DESC LIMIT 1", {})
	local r = ok and type(rows) == "table" and rows[1]
	if not r or r.state ~= "failed" then
		return nil
	end
	local ends = (tonumber(r.requested_at) or 0) + (tonumber(r.duration_ms) or 0)
	if clock.wall_ms() >= ends then
		return nil
	end
	local seen = facts.query("SELECT seen FROM location_attempt WHERE request_id = ?", { r.request_id })
	if seen and seen[1] and seen[1].seen == 1 then
		return nil
	end
	look_again("liveloc.failed", ends)
	return r
end

function dismiss_request()
	local r = failed_request()
	if r then
		facts.exec("INSERT INTO location_attempt (request_id, seen) VALUES (?, 1) ON CONFLICT(request_id) DO UPDATE SET seen = 1", { r.request_id })
	end
end

function M.problem(): (string?, any?)
	local r = failed_request()
	local why = failure or (if r then "Your location was not shared. " .. r.problem else nil)
	if not why then return nil, nil end
	return why, {type="button", id="liveloc.dismiss", title="Dismiss", min_height=48}
end

-- The only clock driving the label is on the displaying pad. One timer
-- covers all the visible shares, and disappears with the strip.
local tick: any = nil
local next_tick: number? = nil
local visible = false
local viewing: string? = nil
local wanted: any = nil
local remote: any = nil
local unavailable = false
local generation = 0
local retry: any = nil
function forget()
	generation += 1
	if retry then host.cancel(retry) end
	retry, remote, viewing, unavailable = nil, nil, nil, false
	local h: any = host
	if h.location_read_cancel then h.location_read_cancel() end
end

-- The envelope in this process is not a capability on its own. The chat
-- row is, and only while this pairing is still accepted.
local function capability(id: string, envelope: string): boolean
	local h: any = host
	if type(h.chat_info) == "function" then
		local ok, info = pcall(h.chat_info)
		if not ok or type(info) ~= "table" or info.refused then return false end
	end
	if type(h.chat_query) ~= "function" then return false end
	local ok, rows = pcall(h.chat_query, "SELECT envelope FROM location_access WHERE share_id = ?", {id})
	return ok and type(rows) == "table" and rows[1] ~= nil and rows[1].envelope == envelope
end

function M.begin_view(front: boolean)
	visible = front and (not S.lifecycle or S.lifecycle == "active")
	next_tick, wanted = nil, nil
end

-- Age need not redraw more often than a viewer can refresh the fix.
-- Leave the accessibility tree at rest between changes.
local VIEW_INTERVAL = 5
local function read_remote(id: string, deadline: number, envelope: string, gen: number)
	local h: any = host
	if gen ~= generation or not visible or clock.wall_ms() >= deadline then return end
	if not capability(id, envelope) then
		forget()
		host.invalidate()
		return
	end
	h.location_read(id, deadline, envelope, function(p: any)
		if gen ~= generation or clock.wall_ms() >= deadline then return end
		if not capability(id, envelope) then
			forget()
			host.invalidate()
			return
		end
		unavailable = not p or p.error == true
		if p and p.seq and (not remote or p.seq > remote.seq and p.at >= remote.at) then remote = p end
		if p and p.gone then
			remote = nil
			facts.exec("INSERT OR IGNORE INTO location_interruption(share_id,cause) VALUES (?, ?)", {id, "gone"})
			facts.exec("INSERT OR IGNORE INTO location_stop (share_id, at) VALUES (?, ?)", {id, clock.wall_ms()})
		elseif visible then
			retry = host.after(VIEW_INTERVAL, function() read_remote(id, deadline, envelope, gen) end)
		end
		host.invalidate()
	end)
end

local ticking_at = math.huge
function M.end_view()
	if tick and (not next_tick or (next_tick :: number) < ticking_at - 0.1) then
		host.cancel(tick)
		tick = nil
	end
	if next_tick and not tick then
		ticking_at = next_tick :: number
		tick = host.after(math.max(0.05, ticking_at - clock.uptime()), function()
			tick = nil
			if visible then host.invalidate() end
		end)
	end
	if viewing and (not wanted or wanted.envelope ~= viewing) then forget() end
	if wanted and not viewing then
		viewing = wanted.envelope
		read_remote(wanted.id, wanted.deadline, wanted.envelope, generation)
	end
end

local function share_row(id: string): any?
	local h: any = host
	local ok, rows = pcall(h.chat_query, "SELECT recipient, until, stopped_at, stopped_by FROM location_sharing WHERE share_id = ?", {id})
	local row = ok and rows and rows[1]
	if not row then
		local mine = facts.query("SELECT recipient, until FROM location_share WHERE share_id = ?", {id})
		row = mine and mine[1]
	end
	if row then
		row.share_id = id
		row.ended = row["until"] <= clock.wall_ms()
		row.stopped = (row.stopped_at or 0) > 0 or locally_stopped(id)
	end
	return row
end

local function refresh_in(seconds: number)
	if visible then next_tick = math.min(next_tick or math.huge, clock.uptime() + seconds) end
end

function M.badge(id: string, badge: string?): any?
	local r = share_row(id)
	if not r then return nil end
	if r.ended or r.stopped then
		if r.stopped_by == UNSENT then return {icon="🗺️", label="Not shared"} end
		local waiting = not r.ended and ((r.stopped_at or 0) == 0 or badge == "Stopping")
		return {icon="🗺️", label=if waiting then "Stopping" else "Share ended"}
	end
	local seconds = math.max(1, math.ceil((r["until"] - clock.wall_ms()) / 1000))
	local minutes = math.ceil(seconds / 60)
	local label = if seconds <= 60 then tostring(seconds) .. "s"
		elseif minutes < 60 then tostring(minutes) .. "m"
		else string.format("%dh %02dm", math.floor(minutes / 60), minutes % 60)
	refresh_in(if seconds <= 60 then 1 else (seconds - 1) % 60 + 1)
	local wrong = trouble(r)
	return {icon="🗺️", label=if wrong then "⚠ " .. label else label, reserve="⚠ 88h 88m"}
end

function M.share_card(id: string, summary: string?): any?
	local r = share_row(id)
	if not r then return {type="text", text="This share is no longer available."} end
	local deadline = r["until"]
	local who = r.recipient
	local when = clock.wake_time(math.floor(deadline / 1000))
	if r.ended or r.stopped then
		-- The standard topic header shows the service's explanation.
		if summary and summary ~= "" then
			-- Not sent: the header already says so and why. Say what is left.
			return {type="text", text=if r.stopped_by == UNSENT then "Your phone has stopped sharing." else "Shared with " .. who, max_width="infinity", align="leading"}
		end
		local why = if r.ended then "The sharing period ended at " .. when .. "."
			elseif (r.stopped_at or 0) == 0 then "Stop requested. Waiting for confirmation."
			else "Sharing was stopped early."
		return {type="text", text=who .. " · " .. why, max_width="infinity", align="leading"}
	end
	local children: {any} = {}
	local function line(text: string, warning: boolean?, key: string?)
		table.insert(children, {type="text", id=key, text=text, color=if warning then "red" else nil,
			max_width="infinity", align="leading", frame_align="leading"})
	end
	line("Sharing with " .. who)
	line("Ends " .. when)
	local wrong = trouble(r)
	if wrong then line(wrong, true) end
	local h: any = host
	local st = if h.live_location then h.live_location() else nil
	local p: any = nil
	if st and st.on and st.id == id then
		if visible and h.live_location_position then p = h.live_location_position(id) end
	elseif visible and reader and h.location_read then
		local ok, rows = pcall(h.chat_query, "SELECT envelope FROM location_access WHERE share_id = ?", {id})
		if ok and rows and rows[1] and capability(id, rows[1].envelope) then
			wanted = {id=id, deadline=deadline, envelope=rows[1].envelope}
			if viewing == wanted.envelope then p = remote end
		end
	end
	if visible and p then
		local age = math.max(0, math.floor(clock.wall() - p.at / 1000))
		local late = age > math.max(45, 3 * p.every)
		if unavailable then line("Can’t refresh the position. Retrying…", true) end
		local age_text = if age < 60 then tostring(age) .. "s" else tostring(math.floor(age / 60)) .. " min"
		line((if late then "Late · " else "") .. age_text .. " ago · ±" .. tostring(p.acc) .. " m", late, "liveloc.age." .. id)
		refresh_in(if age < 60 then math.min(VIEW_INTERVAL, 60 - age) else 60 - age % 60)
		table.insert(children, {type="map", id="liveloc.map." .. id, height=180, max_width="infinity",
			lat=p.lat, lon=p.lon, zoom=16, theme=S.appearance, markers={{lat=p.lat, lon=p.lon}},
			fallback="Map unavailable"})
	elseif visible then
		line(if unavailable then "Can’t reach the shared position. Retrying…" else "Waiting for the phone’s shared position.", unavailable)
	end
	table.insert(children, {type="divider", height=1})
	table.insert(children, {type="button", id="liveloc.stop." .. id, title="Stop sharing", style="bordered",
		-- Android's topic card keeps a light surface in both appearances.
		tint=if S.platform ~= "android" and S.appearance == "dark" then "#FFB4AB" else "#A51422",
		min_height=48, max_width="infinity"})
	return {type="vstack", spacing=10, align="leading", max_width="infinity", children=children}
end

-- What the owner must answer: who a share is for, whether to start it, or the
-- location access it needs. A share that is running has its own topic.
function M.card(): any?
	if ask then
		local title = ""
		local row: any = nil
		if ask.kind == "confirm" then
			title = "Share your location with " .. ask.person .. (if ask.nickname then " (“" .. ask.nickname .. "”)" else "") .. " for " .. duration_words(ask.ms) .. "?"
			local choices: { any } = {}
			if not ask.self_only then
				table.insert(choices, { type = "button", id = SHARE, title = "Share", style = "prominent" })
			end
			table.insert(choices, { type = "button", id = SIGNAL, title = "Send to my Signal", style = if ask.self_only then "prominent" else "bordered" })
			table.insert(choices, { type = "button", id = CANCEL, title = "Cancel", style = "bordered" })
			row = decide.row(choices)
		elseif ask.kind == "who" then
			title = "Who is " .. ask.person .. "? Remember this name for next time."
			row = decide.row({
				{ type = "button", id = "liveloc.remember", title = "Remember " .. ask.person, style = "prominent" },
				{ type = "button", id = CANCEL, title = "Cancel", style = "bordered" },
			})
		elseif ask.kind == "which" then
			-- A nickname here was only entered for someone: theirs to say.
			title = if ask.nickname then "Who is " .. ask.nickname .. "?" else "Which " .. ask.person .. "?"
			local buttons = {}
			for i, name in ask.matches do
				table.insert(buttons, { type = "button", id = PERSON_PREFIX .. tostring(i), title = name, style = "bordered" })
			end
			table.insert(buttons, { type = "button", id = CANCEL, title = "Cancel", style = "bordered" })
			row = decide.row(buttons)
		end
		return {
			type = "vstack",
			id = "liveloc.ask",
			padding = { 12, 16 },
			spacing = 8,
			background = "background",
			corner = 12,
			children = {
				{ type = "text", id = "liveloc.ask.text", text = title, font = "body" },
				row,
			},
		}
	end
	if access ~= nil and access.step == "background" and running() == nil then
		access = nil
	end
	if access ~= nil then
		local text = ""
		local choices: { any } = {}
		if access.step == "foreground" then
			text = "Jevons needs your location to share it. On Android's prompt, choose Precise, then While using the app."
		elseif access.step == "settings" then
			text = "Location is off for Jevons. Open Settings, tap Permissions, then Location, and choose Allow only while using the app. Then ask for the share again."
			table.insert(choices, { type = "button", id = ACCESS_SETTINGS, title = "Open settings", style = "prominent" })
			table.insert(choices, { type = "button", id = ACCESS_DISMISS, title = "Dismiss", style = "bordered" })
		else
			text = "To start shares while your phone is locked, set Jevons location to Allow all the time. Tap Open location settings, then choose Allow all the time."
			table.insert(choices, { type = "button", id = ACCESS_BACKGROUND, title = "Open location settings", style = "prominent" })
			table.insert(choices, { type = "button", id = ACCESS_DISMISS, title = "Not now", style = "bordered" })
		end
		local children: { any } = { { type = "text", id = "liveloc.access.text", text = text, font = "body" } }
		if #choices > 0 then
			table.insert(children, decide.row(choices))
		end
		return {
			type = "vstack",
			id = "liveloc.access",
			padding = { 12, 16 },
			spacing = 8,
			background = "background",
			corner = 12,
			children = children,
		}
	end
	return nil
end

function M.overlay(): any?
	local card = M.card()
	if card == nil then
		return nil
	end
	return {
		type = "vstack",
		max_width = "infinity",
		max_height = "infinity",
		frame_align = "top",
		passthrough = true,
		padding = { 56, 16, 0, 16 },
		children = { card },
	}
end

return M
