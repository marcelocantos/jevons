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
-- first words. It also switches hands-free on, as a long press does
-- (2026-12-22: "sticky microphone should be turned on when I invoke hey
-- Jevons"), and leaves it on until the owner or an existing rule ends it. Anything that is not a command is therefore dictation: a
-- command the recogniser misheard becomes an ordinary message in the
-- draft, never a lost one.
--
-- Commands that spend, release, delete or approve are deliberately not
-- here: those go as dictated messages, which the agent weighs.
--
-- "Jevons, mic off" (2026-12-22) is the one phrase heard while the app's
-- own microphone is open or Jevons is speaking: the device hears it on its
-- own, with no network, wherever it falls in what is said. It turns
-- hands-free off and ends the listen and the reply being spoken. What was
-- said before the phrase stays in the draft, unsent ("if it's not a
-- prefix, I want to retain, unsubmitted, what I said before the phrase",
-- 2026-12-23); the phrase and anything after it are dropped. The same
-- words in what a recogniser writes (Soniox included) do the same, as soon
-- as they arrive. So while hands-free listens and Soniox writes the words,
-- the phrase is not given to the host at all: the second microphone and the
-- device's recogniser then stop, and come back when Jevons speaks (nothing
-- is transcribed then), when the relay is lost and when hands-free ends.

local S = require("state")
local system = require("system")
local facts = require("facts")
local clock = require("clock")
local phrase = require("phrase")
local owner = require("owner")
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
-- "Jevons, mic off": the words after the name, as the recognisers write
-- them, each beside what it stands for. Soniox wrote "Jevons might off"
-- (2026-12-22). The name comes straight before them: "mic off" alone, or
-- with words between, is nothing.
M.MIC_OFF_HEARD = {
	{ heard = "mic off", means = "mic off" },
	{ heard = "mike off", means = "mic off" },
	{ heard = "mick off", means = "mic off" },
	{ heard = "might off", means = "mic off" },
	{ heard = "my cough", means = "mic off" },
	{ heard = "mic of", means = "mic off" },
	{ heard = "mike of", means = "mic off" },
	{ heard = "my coff", means = "mic off" },
	{ heard = "mics off", means = "mic off" },
	{ heard = "mikes off", means = "mic off" },
	{ heard = "micoff", means = "mic off" },
	{ heard = "mikeoff", means = "mic off" },
	-- (The lab Pixel's own recogniser, 2026-12-23: "jevans Markov" at the
	-- end, "jeven's markhoff" in its words on the way.)
	{ heard = "markov", means = "mic off" },
	{ heard = "markoff", means = "mic off" },
	{ heard = "markhoff", means = "mic off" },
	{ heard = "microphone off", means = "microphone off" },
}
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

-- Whether one word is the name as NAME takes it: the same rule, in Luau's
-- patterns, for what a recogniser writes (the host matches NAME itself).
local NAME_TAILS = {
	"^ev[aeiou]?ns$",
	"^[aiou]vo?ns$",
	"^e[aeiou]v[aeiou]ns$",
	"^[aiou]ev[aeiou]ns$",
	"^[aiou][aiou]vons$",
	"^v[aeiou]ns$",
}
local function is_name(word: string): boolean
	local tail: string? = nil
	if string.sub(word, 1, 2) == "ch" then
		tail = string.sub(word, 3)
	elseif string.match(word, "^[jg]") then
		tail = string.sub(word, 2)
	end
	if tail == nil then
		return false
	end
	for _, p in NAME_TAILS do
		if string.match(tail, p) then
			return true
		end
	end
	return false
end

local MIC_OFF_WORDS: { { string } } = {}
for _, f in M.MIC_OFF_HEARD do
	local w = {}
	for word in string.gmatch(f.heard, "%S+") do
		table.insert(w, word)
	end
	table.insert(MIC_OFF_WORDS, w)
end

-- Where "Jevons, mic off" begins in what was said (the name's place among
-- its words, counted from 1), or nil. Anywhere: the start, the middle, the
-- end.
function M.mic_off_at(text: string): number?
	local said = words(string.lower(text))
	for i = 1, #said - 1 do
		if is_name(said[i]) then
			for _, form in MIC_OFF_WORDS do
				local all = i + #form <= #said
				for k, w in form do
					if said[i + k] ~= w then
						all = false
						break
					end
				end
				if all then
					return i
				end
			end
		end
	end
	return nil
end

-- Where "Jevons, mic off" begins in text that may end part-way through it
-- ("... eight Jevons mic": the device hears the phrase before a hosted
-- recogniser has written its last word), counted as mic_off_at counts.
local function phrase_start(text: string): number?
	local whole = M.mic_off_at(text)
	if whole ~= nil then
		return whole
	end
	local said = words(string.lower(text))
	for i = #said, math.max(1, #said - 3), -1 do
		if is_name(said[i]) then
			local rest = #said - i
			for _, form in MIC_OFF_WORDS do
				local all = rest < #form
				for k = 1, rest do
					if form[k] ~= said[i + k] then
						all = false
						break
					end
				end
				if all then
					return i
				end
			end
		end
	end
	return nil
end

-- What was said before "Jevons, mic off", as it was written; all of text
-- when it holds no phrase (or one begun and not finished). What follows
-- the phrase is not kept: the phrase ends the listen. One rule for a
-- spoken command inside a dictation: it is taken off the words, and what
-- came before it stays.
function M.before_mic_off(text: string): string
	local at = phrase_start(text)
	if at == nil then
		return text
	end
	local n = 0
	local kept = {}
	for token in string.gmatch(text, "%S+") do
		local k = #words(token)
		if n + k >= at then
			break
		end
		n += k
		table.insert(kept, token)
	end
	-- (A comma or dash that led into the phrase goes with it.)
	return (string.gsub(table.concat(kept, " "), "[%s,;:%-]+$", ""))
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
-- What the host was last given: "on", "on, dictation hears" (without the
-- "mic off" phrases), "off", or nil when it must be told.
local applied: string? = nil
-- Whether the host was last asked to tell of every stretch (wakedrive.luau).
local accounted = false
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

-- "Jevons, mic off" for the host: one phrase for each way it is written,
-- the name by NAME and the rest word for word. Heard while the app listens
-- or speaks (busy), as soon as it is said (on the recogniser's partial
-- words), with words before and after it, and done where the app is
-- (stay): it never brings the app forward.
local function mic_off_phrases(): { any }
	local out = {}
	for i, form in MIC_OFF_WORDS do
		local like = { NAME }
		for _, w in form do
			table.insert(like, w)
		end
		table.insert(out, {
			id = "mic_off",
			-- Only the phrase as it is meant leads the recogniser.
			say = if i == 1 then { "jevons " .. M.MIC_OFF_HEARD[1].heard } else nil,
			like = like,
			more = true,
			within = true,
			anywhere = true,
			busy = true,
			stay = true,
		})
	end
	return out
end

local function spec(patterns: boolean, busy: boolean): any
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
			-- The host's own sound model for it: behind the app the recogniser is
			-- asked only when the phrase may have been said. A host without one
			-- asks it of every voice.
			sound = "hey_jevons",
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
	-- (A host that cannot hear a phrase while the app listens, nor keep the
	-- app where it is, would open the app for it: it is not given one.)
	if patterns and busy then
		for _, p in mic_off_phrases() do
			table.insert(phrases, p)
		end
	end
	local app = S.app_name or "Jevons"
	return {
		phrases = phrases,
		-- Another app recording (a dictation tool) has the owner's words:
		-- no phrase is taken from them.
		alone = true,
		-- One drive's record of what was heard (wakedrive.luau): every stretch
		-- comes back as app.on_phrase({stretch}), its words with it.
		account = if (S :: any).wake_account == true then true else nil,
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
	local unheard = not can("phrases") or not chosen_on() or problem ~= nil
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
		publish()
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
	local heard = on and voice.transcribing()
	local key = if not on then "off" elseif heard then "on, dictation hears" else "on"
	local h: any = host
	local now = standing()
	-- A start the system refused leaves the host not listening. Ask again
	-- rather than treating the last successful request as still running.
	local account = on and (S :: any).wake_account == true
	if key == applied and account == accounted and not (key ~= "off" and now ~= nil and now.on ~= true) then
		return
	end
	local patterns = now ~= nil and now.patterns == true
	local busy = now ~= nil and now.busy == true and not heard
	local ok, r = pcall(h.phrases, if on then spec(patterns, busy) else nil)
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
	accounted = account
	problem = if type(r) == "table" and type(r.trouble) == "string" then r.trouble else nil
	elsewhere(type(r) == "table" and r.other_recording == true)
	publish()
	if host.event then
		host.event(LOG, "always listening " .. key, {})
	end
end

-- When the wake phrase was last heard on this device (a fact of it, in
-- milliseconds): the proof, beside the claim that it is listened for.
local WOKE = "jevonsWakeHeardAt"
-- The longest the ears may go without sound and still be said to hear. They
-- are given fifty frames a second.
local SOUND_MOST_MS = 5000

-- What the listening is doing as the host has it at this moment, in words
-- for the owner to check it by (car.luau, the in-the-car preview): never
-- what was last asked for, or was so when the screen was last drawn.
function M.hearing(): string
	local now = standing()
	local phase = if type(voice.phase) == "function" then voice.phase() else "idle"
	local said = "Listening for “Hey Jevons” now: say it to check."
	if not can("phrases") then
		said = "Not listening: this device cannot listen for “Hey Jevons”."
	elseif not chosen_on() then
		said = "Not listening: “Always listen” is off in Settings."
	elseif now == nil or now.on ~= true or (type(now.trouble) == "string" and now.trouble ~= "") then
		said = "Not listening: " .. (if now ~= nil and type(now.trouble) == "string" then now.trouble else "listening is not running") .. "."
	elseif now.other_recording == true then
		said = "Not listening: another app has the microphone."
	elseif phase == "listening" then
		-- The ears stand aside while the owner's words are taken.
		said = "Heard you: Jevons is taking your words now."
	elseif phase == "speaking" then
		said = "Jevons is speaking: it listens for “Hey Jevons” again after."
	elseif type(now.sound_ms) == "number" and now.sound_ms > SOUND_MOST_MS then
		said = "Not listening: no sound is coming from the microphone."
	end
	local at = if type(facts.setting) == "function" then facts.setting(WOKE, WOKE) else nil
	if type(at) ~= "number" then
		return said .. " Not heard on this phone yet."
	end
	return said .. " Last heard " .. os.date("%a %H:%M", at // 1000) .. "."
end
;(S :: any).hearing = M.hearing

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
	if M.mic_off_at(tostring(ev.text or "")) ~= nil then
		-- "Hey Jevons, mic off": the name with "mic off" after it is that.
		M.mic_off("device")
		return
	end
	local rest = trim(tostring(ev.rest or ""))
	if host.event then
		host.event(LOG, "hey jevons heard", { background = ev.background == true, words = #words(rest) })
	end
	if type(facts.set_setting) == "function" then
		facts.set_setting(WOKE, facts.now_ms())
		host.invalidate()
	end
	if rest ~= "" then
		local c = command_for(rest, COMMANDS)
		if c then
			c.run(ev)
			return
		end
		-- Answered in the conversation (acknowledge.luau), as when the same
		-- words end a dictation.
		if require("acknowledge").absorb(rest, "Done.", function()
			return liveloc.take(rest) or require("nearhome").take(rest) or turn.env.take_command(rest)
		end) then
			host.invalidate()
			return
		end
	end
	if not voice.talk(rest, true) and rest ~= "" then
		-- No turn could take the words (voice is off, or a turn is under
		-- way): they are kept in the draft, to send by hand.
		local c = S.chat
		if c and not voice.asking() then
			turn.dispatch({ type = "insert", text = rest, spaced = true, why = "words said with the wake phrase" })
		end
	end
end

-- Told what became of a phrase or a near miss after the host heard it: the
-- second hearing's answer, words and all, or that it was another voice
-- (wakedrive.luau, while it records). Nothing else is given the words.
M.on_check = nil :: ((words: string) -> ())?
local function checked(words: string)
	if M.on_check then
		M.on_check(words)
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
			checked("not run: this app cannot hear it again")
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
			checked(
				if type(r.error) == "string"
					then "failed: " .. r.error
					else "ran, " .. (if woke then "the phrase: " else "not the phrase: ") .. tostring(r.text or "")
			)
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
	if owner.other_phrase(ev) then
		checked("turned away: another voice")
		-- Another voice said it (owner.luau): no wake and no command. Never
		-- the words: which phrase, and the pitch heard against the line.
		if host.event then
			host.event(LOG, "a phrase in another voice: not taken", { id = tostring(ev.id), hz = math.floor(ev.hz), line = math.floor(owner.line()) })
		end
		return
	end
	if ev.id == "wake" then
		wake(ev)
		return
	end
	if ev.id == "mic_off" then
		M.mic_off("device")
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
	if M.mic_off_at(text) ~= nil then
		-- Wherever it falls: the listen ends (after_speech), and the words
		-- before the phrase are the draft's, unsent. The rest are not.
		ev.text = M.before_mic_off(text)
		D = { turn = nil, text = "", at = 0, cut = nil }
		return "mic_off"
	end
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
	if what == "mic_off" then
		M.mic_off("recogniser")
	elseif what == "send" then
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

-- MARK: "Jevons, mic off"

-- Whether a reply that may be sounding now carries the phrase itself: the
-- device's microphone hears Jevons too, and Jevons saying "Jevons, mic
-- off" (explaining it) is not the owner saying it.
local function said_by_jevons(c: any): boolean
	if voice.phase == nil or voice.phase() ~= "speaking" then
		return false
	end
	local seen = 0
	for i = #(c.messages or {}), 1, -1 do
		local m = c.messages[i]
		if m.from == "agent" then
			seen += 1
			if M.mic_off_at(tostring(m.text or "")) ~= nil then
				return true
			end
			if seen >= 3 then
				break
			end
		end
	end
	return false
end

-- The microphone goes off now: hands-free off, the listen ended with what
-- was said before the phrase left in the draft, unsent, the reply being
-- spoken stopped. The phrase is said with
-- the microphone open, so the turn's own ending is the feedback: a light
-- tap (a soft sound where there are no haptics), and the microphone's
-- ring going out. Turning it back on is as ever: "Hey Jevons", a tap or a
-- long press.
function M.mic_off(how: string)
	local c = S.chat
	if c ~= nil and how == "device" and said_by_jevons(c) then
		if host.event then
			host.event(LOG, "mic off heard in Jevons's own reply: ignored", {})
		end
		return
	end
	-- First: a call's row says muted before anything here can reopen.
	if voice.on_owner_hands_free then voice.on_owner_hands_free(false) end
	if c == nil then
		return
	end
	local speaking = voice.phase ~= nil and voice.phase() == "speaking"
	-- The words of the listen so far stay in the draft, less the phrase when
	-- the recogniser has begun to write it.
	turn.dispatch({ type = "mic_off", hushed = speaking, kept = M.before_mic_off(turn.heard()) })
	-- Replies still owed aloud go too: the owner asked for quiet.
	if voice.stop then
		voice.stop()
	end
	if host.event then
		host.event(LOG, "mic off", { how = how, speaking = speaking })
	end
	host.invalidate()
end

voice.on_hearing = function()
	if (applied == "on" and voice.transcribing()) or (applied == "on, dictation hears" and not voice.transcribing()) then
		M.sync()
	end
end

function M.on_lifecycle(state: string)
	if state == "active" then
		-- A service the system stopped is started again from the front.
		if can("phrases") then
			local now = standing()
			if applied ~= nil and applied ~= "off" and now ~= nil and now.on ~= true then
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
		{ if chosen then 1 else 0, facts.choice_ms() }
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
