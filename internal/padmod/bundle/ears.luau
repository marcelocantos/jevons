--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- "Hey Jevons" (🎯T1485). The device listens all the time for the phrases
-- registered here: with the app behind or the screen off only for the
-- wake phrase, and with the app in front for the commands too. The host
-- only keeps the microphone open and says which registered phrase was
-- heard (host.phrases, app.on_phrase); every phrase, what it does and
-- whether the device listens at all is decided here.
--
-- Listening is on the device: the host hands each stretch of speech to
-- the device's own recogniser. A stretch that carries no phrase is
-- dropped. A near-miss of the wake word, from the list registered here,
-- is the exception: the host is asked to send the start of that stretch
-- to Soniox, once, and it wakes only when what Soniox writes is the wake
-- phrase itself. The footer says so, and each one sent is recorded.
--
-- The wake phrase starts a dictation turn exactly as a tap on the
-- microphone does, and what was said in the same breath is the turn's
-- first words. Anything that is not a command is therefore dictation: a
-- command the recogniser misheard becomes an ordinary message in the
-- draft, never a lost one.
--
-- Commands that spend, release, delete or approve are deliberately not
-- here: those go as dictated messages, which the agent weighs.

local S = require("state")
local system = require("system")
local facts = require("facts")
local clock = require("clock")
local phrase = require("phrase")
local voice = require("voice")
local turn = require("turn")
local liveloc = require("liveloc")

local M = {}

-- (A test's stand-in for system.luau may have none of it.)
local function can(capability: string): boolean
	return type(system.has) == "function" and system.has(capability)
end

local LOG = "client.voice"
local TOGGLE = "ears.listen"
-- How the recogniser writes the name down: it is no word it knows. The
-- wake phrase is each greeting with each of these, and the greeting with
-- any word NAME matches.
local GREETINGS = { "hey", "hay" }
local NAMES = { "jevons", "jevens", "jevins", "jevans", "jevon", "jeven", "jevin", "jeavons", "javons", "chevons", "jevonce" }
-- A host that cannot take a pattern (host.phrases() says no `patterns`: an
-- APK from before it) hears these spellings only, so the lab devices' own
-- are listed for it. A host that can is not asked to lean towards them.
local PLAIN_HOST_NAMES = { "gevans", "jeevans" }
-- Such a host takes 24 forms and drops the rest: this many names a greeting.
local PLAIN_HOST_MOST = 12
-- The greeting is a word of its own and is never guessed at. The name may
-- differ from "jevons" only as the lab devices' recognisers made it differ
-- ("Gevans", "Chevons", "jevins", "jeevans", 2026-12-19):
--   its onset is j, g or ch (never none: Evans, Evons and Avons are other
--   people's names). The recogniser often writes "Evans" first for Jevons;
--   that first reading wakes only when another reading of the same stretch
--   matches NAME. A bare "Hey Evans", with no such other reading, does not
--   wake. It is a near-miss, as are Givens and Devon: the host may hear
--   that stretch again, and the result is matched as the phrase itself.
--   at most one vowel is changed;
--   at most one vowel is left out, or one put in before the v (never two
--   vowels after it that are not there: "jevoins" is not it).
-- Every other letter is as it is spelt: a name with another consonant
-- (Kevin's, Devon, Bevans, seven) is someone else's. One word, anchored,
-- in the syntax Java and JavaScript share.
local GREETING = "(?:" .. table.concat(GREETINGS, "|") .. ")"
local ONSET = "(?:j|g|ch)"
local NAME = ONSET
	.. "(?:"
	.. "ev[aeiou]?" -- jevons, jevens, jevns
	.. "|[aiou]vo?" -- javons, javns
	.. "|(?:e[aeiou]|[aiou]e)v[aeiou]" -- jeevans, jeavons, jievins
	.. "|[aiou]{2}vo" -- jaivons
	.. "|v[aeiou]" -- jvons
	.. ")ns"
-- The same name with no onset: what the recogniser often writes first.
local BARE = "(?:"
	.. "ev[aeiou]?" -- evans, evens
	.. "|[aiou]vo?" -- avons, avns
	.. "|(?:e[aeiou]|[aiou]e)v[aeiou]" -- eevans, eavons
	.. "|[aiou]{2}vo" -- aivons
	.. "|v[aeiou]" -- vons
	.. ")ns"
-- A near-miss: the bare name, or Givens or Devon as the recogniser writes
-- them. Not Kevin's, not seven, not everyone, not Siri, not Bevans.
local NEAR_NAME = "(?:"
	.. BARE
	.. "|givens|givins|givans|given|devon|devons|devin|devan)"
local ANDROID_MAIN = "android.intent.action.MAIN"
local ANDROID_LAUNCHER = "android.intent.category.LAUNCHER"
-- How long the dictation must have been quiet before words at its end
-- are taken as a command about it, in seconds: "cancel" inside a
-- sentence is the sentence's.
local COMMAND_GAP = 0.6

local function trim(s: string): string
	return (string.gsub(s, "^%s*(.-)%s*$", "%1"))
end

-- Lower-case words, as the host compares them: letters and digits only,
-- an apostrophe dropped, no mark of punctuation of any script kept.
local function words(text: string): { string }
	local flat = phrase.command(text)
	flat = string.gsub(flat, "'", "")
	flat = string.gsub(flat, "[^%w\128-\255]+", " ")
	local out = {}
	for w in string.gmatch(flat, "%S+") do
		table.insert(out, w)
	end
	return out
end

local function wake_forms(patterns: boolean): { string }
	local names = table.clone(NAMES)
	if not patterns then
		-- The lab spellings come first, so the cut falls on the least likely.
		names = table.clone(PLAIN_HOST_NAMES)
		for _, name in NAMES do
			if #names < PLAIN_HOST_MOST then
				table.insert(names, name)
			end
		end
	end
	local out = {}
	for _, greeting in GREETINGS do
		for _, name in names do
			table.insert(out, greeting .. " " .. name)
		end
	end
	return out
end

local function open_app(package: string, name: string)
	if not can("open") then
		return
	end
	local target = { action = ANDROID_MAIN, categories = { ANDROID_LAUNCHER }, package = package }
	if host.can_open and not host.can_open(target) then
		S.show_toast(name .. " is not installed on this device.", true)
		return
	end
	host.open(target, function(r: any)
		if type(r) == "table" and r.error then
			S.show_toast("Could not open " .. name .. ".", true)
		end
	end)
end

-- The commands heard while the app is in front, and after the wake
-- phrase anywhere: {id, say, run}. A command is the whole of what was
-- said. (The first set; the rest of the approved list follows.)
local COMMANDS: { any } = {}

-- What ends or drops a dictation, said at its end after a pause.
local DICTATION: { any } = {
	{ id = "send", say = { "send it", "send that", "send message" } },
	{ id = "cancel", say = { "cancel", "cancel that", "never mind" } },
	{ id = "scratch", say = { "scratch that" } },
}

-- MARK: Whether this device listens

-- The owner's choice, a fact of this device (facts.luau, table ears): nil
-- until read. A device listens unless its owner turned that off.
local chosen: boolean? = nil
-- What the host was last given: "on", "off", or nil when it must be told.
local applied: string? = nil
-- Why the host cannot listen, in its words, or nil.
local problem: string? = nil
-- Said in the listening notice, in the settings and (car.luau) on the car
-- screen while another app records, when no phrase is heard.
local ELSEWHERE = "“Hey Jevons” is paused while another app uses the microphone"
local asked_microphone = false
local waiting_for_facts = false

local function chosen_on(): boolean
	if chosen == nil then
		local rows = facts.query("SELECT listening FROM ears WHERE pk = 1", {})
		-- An unreadable choice may be off. Leave it uncached for the next sync.
		if rows == nil then
			return false
		end
		chosen = rows[1] == nil or rows[1].listening == 1
	end
	return chosen == true
end

facts.on_restored(function()
	chosen = nil
	M.sync()
end)

local function spec(patterns: boolean): any
	local phrases: { any } = {
		-- The forms are what the recogniser leans towards, and are heard as
		-- spelt; `like` hears the name's other spellings.
		{
			id = "wake",
			say = wake_forms(patterns),
			like = { GREETING, NAME },
			-- A host that takes patterns: "Hey Evans" first, with a NAME reading beside it.
			confirm = if patterns then { GREETING, BARE } else nil,
			-- The same host: a bare Evans, Givens or Devon is heard again, not woken.
			near = if patterns then { GREETING, NEAR_NAME } else nil,
			more = true,
			within = true,
			anywhere = true,
		},
	}
	for _, c in COMMANDS do
		if not c.android_only or S.platform == "android" then
			table.insert(phrases, { id = c.id, say = c.say })
		end
	end
	local app = S.app_name or "Jevons"
	return {
		phrases = phrases,
		-- Another app recording (a dictation tool) has the owner's words:
		-- no phrase is taken from them.
		alone = true,
		notice = { channel = "Listening", title = app, text = "Listening for “Hey Jevons”", shared = ELSEWHERE },
		prompt = { channel = "Heard you", title = "Hey Jevons", text = "Tap to talk" },
		-- Shown by the host when the system stopped the listening, which may
		-- be before this module has run again.
		paused = { title = "Tap to resume Hey Jevons", text = "Listening is off until " .. app .. " is opened." },
	}
end

-- What the host says of another app's recording (host.phrases, app.on_phrase):
-- while one records, nothing said is taken for a phrase. S.mic_elsewhere is
-- read by every surface that invites "Hey Jevons".
local function elsewhere(yes: boolean)
	if (S.mic_elsewhere == true) == yes then
		return
	end
	S.mic_elsewhere = yes
	host.invalidate()
end

-- The host's standing: {on, patterns, other_recording?}, or nil.
local function standing(): any?
	local h: any = host
	local ok, now = pcall(h.phrases)
	if not (ok and type(now) == "table") then
		return nil
	end
	elsewhere(now.other_recording == true)
	return now
end

-- Whether "Hey Jevons" goes unheard here (turned off, or the host cannot
-- listen), for the surfaces that would invite it (car.luau).
local function publish()
	local unheard = not chosen_on() or problem ~= nil
	if (S.not_listening == true) ~= unheard then
		S.not_listening = unheard
		host.invalidate()
	end
end

-- Tells the host what to listen for, whenever that may have changed: the
-- chat came or went, the owner's choice changed, the app came to the
-- front. (Android starts a microphone service only from the front.)
function M.sync()
	if not can("phrases") then
		return
	end
	if not facts.ready() then
		if not waiting_for_facts and not facts.unsupported() then
			waiting_for_facts = true
			facts.when_ready(function()
				waiting_for_facts = false
				M.sync()
			end)
		end
		return
	end
	publish()
	local on = S.chat ~= nil and chosen_on()
	local key = if on then "on" else "off"
	local h: any = host
	local now = standing()
	-- A start the system refused leaves the host not listening. Ask again
	-- rather than treating the last successful request as still running.
	if key == applied and not (key == "on" and now ~= nil and now.on ~= true) then
		return
	end
	local patterns = now ~= nil and now.patterns == true
	local ok, r = pcall(h.phrases, if on then spec(patterns) else nil)
	if not ok then
		problem = tostring(r)
		publish()
		return
	end
	if type(r) == "table" and r.error ~= nil then
		problem = tostring(r.error)
		applied = nil
		publish()
		if r.error == "denied" and not asked_microphone then
			-- Asked once, by hand of whoever turned listening on.
			asked_microphone = true
			system.permission("microphone", true, function(state: string)
				if state == "granted" then
					M.sync()
				end
			end)
		end
		return
	end
	if on and type(r) == "table" and r.on ~= true then
		applied = nil
		problem = if type(r.trouble) == "string" then r.trouble else "listening is not running"
		publish()
		return
	end
	applied = key
	problem = if type(r) == "table" and type(r.trouble) == "string" then r.trouble else nil
	elsewhere(type(r) == "table" and r.other_recording == true)
	publish()
	if host.event then
		host.event(LOG, "always listening " .. key, {})
	end
end

-- MARK: What was heard

local function command_for(text: string, list: { any }): any?
	local said = table.concat(words(text), " ")
	for _, c in list do
		for _, form in c.say do
			if said == form then
				return c
			end
		end
	end
	return nil
end

local function wake(ev: any)
	local rest = trim(tostring(ev.rest or ""))
	if host.event then
		host.event(LOG, "hey jevons heard", { background = ev.background == true, words = #words(rest) })
	end
	if rest ~= "" then
		local c = command_for(rest, COMMANDS)
		if c then
			c.run(ev)
			return
		end
		if liveloc.take(rest) or require("nearhome").take(rest) then
			return
		end
	end
	if not voice.talk(rest) and rest ~= "" then
		-- No turn could take the words (voice is off, or a turn is under
		-- way): they are kept in the draft, to send by hand.
		local c = S.chat
		if c then
			local draft = trim(tostring(c.draft or ""))
			turn.dispatch({ type = "edit", text = if draft == "" then rest else draft .. " " .. rest })
		end
	end
end

-- app.on_phrase: a registered phrase was heard ({id, said, rest, text,
-- background}), or the host's ability to listen changed ({trouble}, or
-- {other_recording} as another app starts and stops recording).
function M.on_phrase(ev: any)
	if type(ev) ~= "table" then
		return
	end
	if ev.other_recording ~= nil then
		elsewhere(ev.other_recording == true)
		return
	end
	if ev.trouble ~= nil then
		problem = if ev.trouble ~= "" then tostring(ev.trouble) else nil
		if problem then
			applied = nil
			if host.event then
				host.event(LOG, "always listening cannot hear: " .. problem, {})
			end
		end
		publish()
		return
	end
	-- Not a wake. The host kept the stretch; a second hearing wakes only
	-- when it is the phrase. A host that cannot hear it again drops it.
	if ev.near == true then
		if not can("rehear") or type(host.rehear) ~= "function" then
			return
		end
		host.rehear(function(r: any)
			if type(r) ~= "table" then
				return
			end
			local woke = type(r.text) == "string"
				and r.text ~= ""
				and type(host.confirm_phrase) == "function"
				and host.confirm_phrase(r.text) == true
			-- Never the words: that audio left the device, and how it ended.
			if host.event then
				if type(r.error) == "string" then
					host.event(LOG, "near miss not heard again: " .. r.error, {})
				else
					host.event(LOG, "near miss heard again", { woke = woke })
				end
			end
		end)
		return
	end
	if ev.id == "wake" then
		wake(ev)
		return
	end
	for _, c in COMMANDS do
		if c.id == ev.id then
			c.run(ev)
			return
		end
	end
end

-- MARK: Commands inside a dictation

-- The dictation under way, by its turn: what its listen's words were at
-- the last change, and when; and, once a command was taken from the end,
-- the words that came before it, which every later telling of the same
-- listen (its final) is cut back to.
local D: any = { turn = nil, text = "", at = 0, cut = nil }

-- app.on_speech, before the voice module has it: a command said at the
-- end of a dictation, after a pause, is taken off the words and done.
-- Returns what to do once voice has the event: "send", "cancel",
-- "scratch" or nil.
function M.on_speech(ev: any): string?
	local c = S.chat
	local t = c and c.turn
	if type(ev) ~= "table" or t == nil then
		D = { turn = nil, text = "", at = 0, cut = nil }
		return nil
	end
	if D.turn ~= t.id then
		D = { turn = t.id, text = "", at = 0, cut = nil }
	end
	if type(ev.text) ~= "string" then
		return nil
	end
	local text: string = ev.text
	if D.cut ~= nil then
		ev.text = D.cut
		return nil
	end
	local now = clock.uptime()
	local before: string = D.text
	if text == before then
		if ev.final == true then
			D.text = "" -- the next listen of this turn begins again
		end
		return nil
	end
	local had = words(before)
	local has = words(text)
	-- A recogniser that began again (a new listen, a revised passage)
	-- has no earlier words here.
	local leads = #has >= #had
	if leads then
		for i, w in had do
			if has[i] ~= w then
				leads = false
				break
			end
		end
	end
	if not leads then
		had, before = {}, ""
	end
	local quiet = D.at > 0 and now - D.at >= COMMAND_GAP
	D.text, D.at = if ev.final == true then "" else text, now
	if not quiet or #has <= #had then
		return nil
	end
	-- A command is never the turn's only words: those are dictation.
	if #had == 0 and trim(tostring(c.draft or "")) == "" then
		return nil
	end
	local found = command_for(table.concat(has, " ", #had + 1), DICTATION)
	if not found then
		return nil
	end
	D.cut = before
	ev.text = before
	return found.id
end

-- Does what M.on_speech found, once voice has had the event.
function M.after_speech(what: string?)
	if what == nil then
		return
	end
	if host.event then
		host.event(LOG, "dictation command: " .. what, {})
	end
	if what == "send" then
		-- As a tap on the open microphone: the final words follow and go.
		voice.action("voice.talk")
	elseif what == "cancel" then
		-- The words stay in the draft, unsent.
		turn.dispatch({ type = "cancel", reason = "the owner said cancel" })
	elseif what == "scratch" then
		turn.dispatch({ type = "cancel", reason = "the owner said scratch that" })
		turn.dispatch({ type = "edit", text = "" })
	end
end

function M.on_lifecycle(state: string)
	if state == "active" then
		-- A service the system stopped is started again from the front.
		if can("phrases") then
			local now = standing()
			if applied == "on" and now ~= nil and now.on ~= true then
				applied = nil
			end
		end
		M.sync()
	end
end

-- MARK: The owner's choice

-- The settings' section: the choice, and why listening is not working
-- when it is not. Nil on a host that cannot listen this way.
function M.section(): any?
	if not can("phrases") then
		return nil
	end
	local footer: string? = "Say “Hey Jevons” to start talking, with the app closed or the screen off. "
		.. (
			if can("rehear")
				then "Listening is on this device. When it only half-hears the name (“Hey Evans”), it sends Soniox the first three seconds to check."
				else "Listening stays on this device."
		)
	if not chosen_on() then
		footer = if chosen == nil then "Could not read the listening setting." else nil
	elseif problem ~= nil then
		footer = "Not listening: " .. problem .. "."
	elseif S.mic_elsewhere then
		footer = ELSEWHERE .. ". It listens again when that app stops."
	end
	return {
		type = "section",
		header = "Hey Jevons",
		footer = footer,
		children = { { type = "toggle", id = TOGGLE, title = "Always listen", value = chosen_on() } },
	}
end

-- A widget fired; true when it was this module's.
function M.action(id: string, value: any): boolean
	if id ~= TOGGLE then
		return false
	end
	chosen = value == true
	local ok = facts.exec(
		[[INSERT INTO ears (pk, listening, at) VALUES (1, ?, ?)
			ON CONFLICT(pk) DO UPDATE SET listening = excluded.listening, at = excluded.at]],
		{ if chosen then 1 else 0, facts.now_ms() }
	)
	if not ok then
		S.show_toast("Could not save that choice: it lasts until the app restarts.", true)
	end
	asked_microphone = false
	M.sync()
	publish()
	host.invalidate()
	return true
end

return M
