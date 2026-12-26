--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- "Hey Jevons" in your voice: a check on how the phrase sounds when this
-- person says it, beside the rule on how the recogniser spelt it (ears.luau).
-- A feature of the app for anyone who uses it, opened from the voice
-- settings.
--
-- The person says the phrase, the phrases it is mistaken for, and talks for
-- a minute. "Check" turns each recording into numbers (the speech model's),
-- fits a small check to a part of them on the device, and counts what
-- today's rule and the rule with the check each do with the rest. How the
-- phone wakes does not change until the person switches the check on, which
-- the screen allows once the counts pass. From then every wake the check
-- turned away is counted here, with the switch beside it.
--
-- The plan, the split, the counts, what passes and every word are here. The
-- host records a take under the name it is given, speaks a phrase into one
-- in the device's own voice, runs one through its recogniser, makes its
-- numbers, fits and scores (host.takes, Takes.java): it knows none of the
-- phrases.
--
-- No sound is kept. A recording is in the host's memory until Check has made
-- its numbers, and is then dropped; one not yet checked is lost when the app
-- ends. The numbers (voice_take) and the fitted check (voice_check) are
-- facts of the device (facts.luau).

local S = require("state")
local system = require("system")
local soundturn = require("soundturn")
local facts = require("facts")
local clock = require("clock")
local decide = require("decide")
local json = require("json")

local M = {}

local SHEET = "teachHeyJevons"
local OPEN = "teach.open"
local DONE = "teach.done"
local RECORD = "teach.record."
local STOP = "teach.stop"
local UNDO = "teach.undo"
local AGAIN = "teach.again."
local TEST = "teach.test"
local CHECK = "teach.check"
local DELETE = "teach.delete"
local DELETE_SURE = "teach.delete.sure"
local DELETE_NOT = "teach.delete.not"
local LOG = "client.voice"

-- The phrase as ears.luau registers it with the host.
local WAKE = "wake"
local KEY = "hey jevons"

-- What is recorded: each group's takes are <key>-01, <key>-02…
-- The first sitting: the phrase, where the phone is usually used.
local FIRST: { any } = {
	{ key = "hj-desk-near", title = "Phone within reach", count = 15 },
	{ key = "hj-desk-far", title = "Phone across the room", count = 15 },
}
-- Other places, whenever the person is in them.
local LATER: { any } = {
	{ key = "hj-car", title = "In the car", count = 15 },
	{ key = "hj-kitchen", title = "In the kitchen or near the TV", count = 15 },
}
-- What the recogniser has written the phrase down for.
local NEAR: { any } = {
	{ key = "nm-kevins", say = "Hey Kevin's", count = 5 },
	{ key = "nm-devon", say = "Hey Devon", count = 5 },
	{ key = "nm-bevans", say = "Hey Bevans", count = 5 },
	{ key = "nm-they", say = "they jevons", count = 5 },
}
-- Never recorded and never fitted to: only the device's own voices say
-- these, for the test.
local UNSEEN: { any } = {
	{ key = "evans", say = "Hey Evans" },
	{ key = "gevans", say = "Hey Gevans" },
	{ key = "seven", say = "Hey seven" },
}
local TALK = { key = "talk", seconds = 60, part = 10 }
-- The device's own voices used, at most.
local VOICES = 3
-- A take of two words: how long its voice may be, in seconds. Shorter is a
-- knock or a cough, longer is something else said or two takes run together.
local SHORTEST, LONGEST = 0.25, 3.5
-- A sitting ends by itself after this long with nothing said, in seconds.
local WAIT = 45

-- Which takes the check is fitted to; the rest are held out for the test.
-- One in three of the phrase (10 of the first 30), every other near-miss
-- (3 of 5).
local function fits(group: any, index: number): boolean
	if string.sub(group.key, 1, 3) == "hj-" then
		return index % 3 == 2
	end
	return index % 2 == 1
end

local function can(): boolean
	return type(system.has) == "function" and system.has("takes")
end

local function takes(op: string, arg: any?, cb: ((any) -> ())?): any
	local h: any = host
	if cb then
		return h.takes(op, arg or {}, cb)
	elseif arg ~= nil then
		return h.takes(op, arg)
	end
	return h.takes(op)
end

local function log(what: string, detail: any?)
	if host.event then
		host.event(LOG, what, detail or {})
	end
end

-- MARK: What this device has

local open = false
-- The recordings the host holds, by name: seconds each. nil until listed.
local have: { [string]: number }? = nil
local listing = false
-- The takes whose numbers are kept (voice_take), by name: {seconds, heard}.
-- heard is 1 where today's rule woke on the take, 0 where it did not, and -1
-- where it was not asked (a take the check is fitted to). nil until read.
local kept: { [string]: any }? = nil
-- The kept takes whose numbers the host has been given back since it started.
local recalled: { [string]: boolean } = {}
-- The recording under way: {group, stream, token, began, note}.
local rec: any = nil
-- Why the last recording or check ended, when the person should know.
local note: string? = nil
local check_note = false
-- The check under way: {token, step}.
local run: any = nil
local asking_delete = false
local RECORD_INTERRUPTED = "Recording was interrupted. Tap a recording to begin again."
local CHECK_INTERRUPTED = "The check was interrupted. Tap Check again when your recordings are ready."

-- The person's row (voice_check): the fitted check, whether it is used, and
-- the last counts.
local row: any = nil

local function blank(): any
	return { enabled = 0, tested = "", weights = "", fitted_at = 0, rejected = 0, rejected_at = 0 }
end

local function read_row(): any
	if row == nil then
		local rows = facts.query(
			"SELECT weights, bias, threshold, span, dim, fitted_at, enabled, tested, rejected, rejected_at FROM voice_check WHERE phrase = ?",
			{ KEY }
		)
		if rows == nil then
			return blank()
		end
		row = rows[1] or blank()
	end
	return row
end

local function write_row(changes: { [string]: any })
	local r = read_row()
	for k, v in changes do
		r[k] = v
	end
	row = r
	local ok = facts.exec(
		[[INSERT INTO voice_check (phrase, weights, bias, threshold, span, dim, fitted_at, enabled, tested,
				rejected, rejected_at, at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(phrase) DO UPDATE SET weights = excluded.weights, bias = excluded.bias,
				threshold = excluded.threshold, span = excluded.span, dim = excluded.dim, fitted_at = excluded.fitted_at,
				enabled = excluded.enabled, tested = excluded.tested,
				rejected = excluded.rejected, rejected_at = excluded.rejected_at, at = excluded.at]],
		{ KEY, r.weights or "", r.bias or 0, r.threshold or 0, r.span or 0, r.dim or 0, r.fitted_at or 0,
			r.enabled or 0, r.tested or "", r.rejected or 0, r.rejected_at or 0, facts.choice_ms() }
	)
	if not ok then
		S.show_toast("Could not save that: it lasts until the app restarts.", true)
	end
end

local function model(): any?
	local r = read_row()
	if type(r.weights) ~= "string" or r.weights == "" then
		return nil
	end
	return { weights = r.weights, offset = r.bias, threshold = r.threshold, span = r.span, dim = r.dim }
end

-- Store observations only. Never trust a saved verdict, including one from
-- an earlier bundle. A check can only remove wakes, never add them.
local function count_in(n: any, limit: number): boolean
	return type(n) == "number" and n >= 0 and n <= limit and n % 1 == 0
end

local function tested(): any?
	local r = read_row()
	if type(r.tested) ~= "string" or r.tested == "" then
		return nil
	end
	local t = json.decode(r.tested)
	if type(t) ~= "table" or type(t.today) ~= "table" or type(t.check) ~= "table" then
		return nil
	end
	local c, d = t.check, t.today
	if not (count_in(t.held, math.huge) and count_in(t.held_near, math.huge) and count_in(t.unseen, math.huge)
		and count_in(c.missed, t.held) and count_in(d.missed, c.missed)
		and count_in(d.near, t.held_near) and count_in(c.near, d.near)
		and count_in(d.unseen, t.unseen) and count_in(c.unseen, d.unseen)) then
		return nil
	end
	return t
end

-- At least half the planned first sitting's 20 and 8 held-out examples
-- must be caught and ignored respectively. Synthetic voices cannot fill
-- either quota. Require a gain without sacrificing a real catch.
local MIN_CAUGHT, MIN_IGNORED = 10, 4
local function verdict(t: any): (boolean, string?)
	local c, d = t.check, t.today
	local caught = t.held - c.missed
	if caught < MIN_CAUGHT then
		return false, string.format("it caught only %d of your “Hey Jevons”. It needs at least %d. Check that the microphone is clear and try again somewhere quieter", caught, MIN_CAUGHT)
	elseif c.near > 0 then
		return false, "it would still wake on a recorded near-miss. Record that near-miss again in your usual voice"
	elseif t.held_near - c.near < MIN_IGNORED then
		return false, string.format("it needs to ignore at least %d recorded near-misses. Record more near-misses and check again", MIN_IGNORED)
	elseif c.missed > d.missed then
		return false, "it would miss more of your “Hey Jevons” than the phone does now. Try recording “Hey Jevons” in another place you use the phone"
	elseif c.near == d.near and c.unseen == d.unseen then
		return false, "the check made no difference on these recordings. Leave the check off"
	elseif d.unseen > 0 and c.unseen >= d.unseen then
		return false, "it ignores no more of the other near-misses than the phone does now. Leave the check off"
	end
	return true, nil
end

local function eligibility(): any
	local t, m = tested(), model()
	local passes, why = false, nil :: string?
	if t and m then
		passes, why = verdict(t)
	end
	return { counts = t, model = m, passes = passes, why = why, on = passes and read_row().enabled == 1 }
end

local function read_kept(): { [string]: any }
	if kept == nil then
		local rows = facts.query("SELECT name, seconds, heard FROM voice_take", {})
		if rows == nil then
			return {}
		end
		local now: { [string]: any } = {}
		for _, r in rows do
			now[r.name] = { seconds = tonumber(r.seconds) or 0, heard = tonumber(r.heard) or -1 }
		end
		kept = now
	end
	return kept :: { [string]: any }
end

-- Every take there is, recorded or kept as numbers: seconds by name.
local function all_takes(): { [string]: number }
	local out: { [string]: number } = {}
	for name, k in read_kept() do
		out[name] = k.seconds
	end
	for name, seconds in have or {} do
		out[name] = seconds
	end
	return out
end

local function name_of(group: any, index: number): string
	return string.format("%s-%02d", group.key, index)
end

-- How many of a group's takes there are, and the highest numbered.
local function counted(group: any): (number, number)
	local n, last = 0, 0
	for name in all_takes() do
		if string.sub(name, 1, #group.key + 1) == group.key .. "-" then
			local index = tonumber(string.sub(name, #group.key + 2))
			if index then
				n += 1
				last = math.max(last, index)
			end
		end
	end
	return n, last
end

local function talk_seconds(): number
	local total = 0
	for name, seconds in all_takes() do
		if string.sub(name, 1, #TALK.key + 1) == TALK.key .. "-" then
			total += seconds
		end
	end
	return total
end

-- How many recordings wait for Check to make their numbers.
local function waiting(): number
	local n = 0
	for _ in have or {} do
		n += 1
	end
	return n
end

local function refresh(then_do: (() -> ())?)
	if not can() or listing then
		return
	end
	listing = true
	takes("list", {}, function(res: any)
		listing = false
		if type(res) == "table" and type(res.takes) == "table" then
			local now: { [string]: number } = {}
			for _, t in res.takes do
				now[t.name] = tonumber(t.seconds) or 0
			end
			have = now
		end
		if then_do then
			then_do()
		end
		host.invalidate()
	end)
end

-- MARK: The check the host is asked to keep

local applied: string? = nil

-- Tells the host what the always-open microphone should do with the wake
-- phrase: nothing more (as shipped), or check it against the model. Called
-- whenever that may have changed.
function M.sync()
	if not can() or not facts.ready() then
		return
	end
	local r = read_row()
	local status = eligibility()
	local on, m = status.on, status.model
	if r.enabled == 1 and not on then
		write_row({ enabled = 0 })
	end
	local key = if on then "on:" .. tostring(r.fitted_at) else "off"
	if key == applied then
		return
	end
	local ok, res = pcall(takes, "check", if on then { on = true, phrase = WAKE, model = m } else { off = true })
	if not ok or (type(res) == "table" and res.error ~= nil) then
		-- A check the host will not take is not left looking on.
		log("voice check not applied", { why = if ok then tostring(res.error) else tostring(res) })
		if on then
			write_row({ enabled = 0 })
			S.show_toast("Your voice check could not be switched on.", true)
		end
		return
	end
	applied = key
	log("voice check " .. key)
end

local function standing(): any
	local ok, res = pcall(takes, "check")
	return if ok and type(res) == "table" then res else {}
end

-- The host counts in memory what the check turned away; the total is this
-- device's fact. Taken whenever the host says the count changed, and
-- whenever it is about to be shown.
local function drain()
	if not can() or not facts.ready() then
		return
	end
	local ok, c = pcall(takes, "counted")
	if not ok or type(c) ~= "table" then
		return
	end
	local rejected = tonumber(c.rejected) or 0
	if rejected == 0 then
		return
	end
	local r = read_row()
	write_row({
		rejected = (tonumber(r.rejected) or 0) + rejected,
		rejected_at = tonumber(c.rejected_at) or facts.now_ms(),
	})
end

-- app.on_takes: the host's count changed.
function M.on_takes(_ev: any)
	drain()
end

-- MARK: Recording

local function stop_recording()
	if rec then
		rec = nil
		takes("stop")
	end
end

local function group_by_key(key: string): any?
	for _, list in { FIRST, LATER, NEAR } do
		for _, g in list do
			if g.key == key then
				return g
			end
		end
	end
	return nil
end

local function ended(why: string?)
	rec = nil
	check_note = false
	note = why
	host.invalidate()
end

local function failed(res: any): string
	local why = if type(res) == "table" then tostring(res.error) else "no answer"
	if why == "denied" then
		return "Jevons is not allowed to use the microphone. Allow it in the phone's settings, then try again."
	end
	return "The recording stopped: " .. why .. "."
end

-- No alert sounds into a recording (soundturn.luau).
soundturn.recorder(function() return rec ~= nil end)

local next_take: (token: any) -> ()
next_take = function(token: any)
	if rec == nil or rec.token ~= token then
		return
	end
	local group = rec.group
	local n, last = counted(group)
	if n >= group.count then
		ended(nil)
		return
	end
	local name = name_of(group, last + 1)
	soundturn.record()
	takes("record", { name = name, mode = "take", wait = WAIT }, function(res: any)
		if rec == nil or rec.token ~= token then
			return
		end
		if type(res) == "table" and res.name == name then
			local voiced = tonumber(res.voiced) or 0
			if voiced < SHORTEST or voiced > LONGEST then
				rec.note = if voiced < SHORTEST then "That was too short: not counted." else "That ran too long: not counted. Leave a second between each."
				takes("delete", { names = { name }, numbers = true }, function(_r: any) end)
			else
				rec.note = nil
				local now = have or {}
				now[name] = tonumber(res.seconds) or 0
				have = now
				system.haptic("listening")
			end
			host.invalidate()
			next_take(token)
		elseif type(res) == "table" and res.silent then
			ended("Recording stopped: nothing was heard for " .. tostring(WAIT) .. " seconds. Tap it again to go on.")
		elseif type(res) == "table" and res.stopped then
			ended(nil)
		else
			ended(failed(res))
		end
	end)
end

local function tick(token: any)
	if rec == nil or rec.token ~= token then
		return
	end
	host.invalidate()
	host.after(1, function()
		tick(token)
	end)
end

local function record_talk()
	local token = {}
	-- Each run's parts have their own names: a run stopped early keeps what it heard.
	local runs = 0
	for name in all_takes() do
		local r = tonumber(string.match(name, "^" .. TALK.key .. "%-(%d+)%-"))
		if r then
			runs = math.max(runs, r)
		end
	end
	local left = math.max(TALK.part, math.ceil(TALK.seconds - talk_seconds()))
	rec = { stream = true, token = token, began = clock.uptime(), had = talk_seconds() }
	note = nil
	soundturn.record()
	takes("record", { name = string.format("%s-%02d", TALK.key, runs + 1), mode = "stream", seconds = left, part = TALK.part }, function(res: any)
		local mine = rec ~= nil and rec.token == token
		if mine then
			rec = nil
			if type(res) == "table" and res.error ~= nil then
				note = failed(res)
			end
		end
		log("talk recorded", { seconds = if type(res) == "table" then res.seconds else nil, error = if type(res) == "table" then res.error else nil })
		refresh(nil)
	end)
	tick(token)
end

local function record(key: string)
	if rec or run then
		return
	end
	asking_delete = false
	if key == TALK.key then
		record_talk()
		return
	end
	local group = group_by_key(key)
	if not group then
		return
	end
	local token = {}
	rec = { group = group, token = token }
	note = nil
	next_take(token)
end

local function forget(names: { string })
	local now = read_kept()
	for _, name in names do
		if now[name] ~= nil then
			now[name] = nil
			recalled[name] = nil
			facts.exec("DELETE FROM voice_take WHERE name = ?", { name })
		end
		if have then
			have[name] = nil
		end
	end
	takes("delete", { names = names, numbers = true }, function(_r: any)
		host.invalidate()
	end)
end

-- The last take of the group goes: the next take has its number.
local function undo(group: any)
	local _, last = counted(group)
	if last > 0 then
		forget({ name_of(group, last) })
	end
end

-- MARK: Check

-- What a take is for, by its name: "fit_yes", "fit_no", "held_yes",
-- "held_no", "unseen", or nil for a name that is none of these.
local function purpose(name: string): string?
	local key, index = string.match(name, "^(.+)%-(%d+)$")
	local group = if key then group_by_key(key) else nil
	if group and index then
		local yes = string.sub(key, 1, 3) == "hj-"
		if fits(group, tonumber(index) :: number) then
			return if yes then "fit_yes" else "fit_no"
		end
		return if yes then "held_yes" else "held_no"
	elseif string.sub(name, 1, 5) == "talk-" or string.sub(name, 1, 7) == "syn-nm-" then
		return "fit_no"
	elseif string.sub(name, 1, 7) == "syn-un-" then
		return "unseen"
	end
	return nil
end

-- The takes by what they are for: {fit_yes, fit_no, held_yes, held_no, unseen}.
local function sets(): any
	local out: any = { fit_yes = {}, fit_no = {}, held_yes = {}, held_no = {}, unseen = {} }
	for name in all_takes() do
		local what = purpose(name)
		if what then
			table.insert(out[what], name)
		end
	end
	for _, list in out do
		table.sort(list)
	end
	return out
end

-- Whether there is enough to check: some of the phrase on each side of the
-- split, and something that is not it.
local function ready_to_test(): boolean
	if have == nil then
		return false
	end
	local s = sets()
	return #s.fit_yes >= 3 and #s.held_yes >= 1 and #s.fit_no >= 1
end

local function finish(why: string?)
	run = nil
	check_note = true
	note = why
	refresh(nil)
	host.invalidate()
end

-- The device's own voices say the near-misses, and others nobody recorded,
-- into takes, once. Without such voices the check goes on without them.
local function speak(token: any, then_do: () -> ())
	local h: any = host
	if not (system.has("voices") and h.voices) then
		then_do()
		return
	end
	run.step = "Getting ready…"
	h.voices(function(res: any)
		if run == nil or run.token ~= token then
			return
		end
		local voices: { string } = {}
		for _, v in (if type(res) == "table" and type(res.voices) == "table" then res.voices else {}) do
			if #voices < VOICES and type(v.id) == "string" and string.sub(tostring(v.language), 1, 2) == "en" then
				table.insert(voices, v.id)
			end
		end
		local jobs: { any } = {}
		for vi, voice in voices do
			for _, g in NEAR do
				table.insert(jobs, { name = string.format("syn-%s-%d", g.key, vi), text = g.say, voice = voice })
			end
			for _, g in UNSEEN do
				table.insert(jobs, { name = string.format("syn-un-%s-%d", g.key, vi), text = g.say, voice = voice })
			end
		end
		local there = all_takes()
		local function step(i: number)
			if run == nil or run.token ~= token then
				return
			end
			local job = jobs[i]
			if job == nil then
				then_do()
				return
			end
			if there[job.name] ~= nil then
				step(i + 1)
				return
			end
			takes("synth", job, function(r: any)
				if type(r) == "table" and r.name == job.name then
					local now = have or {}
					now[job.name] = tonumber(r.seconds) or 0
					have = now
				end
				step(i + 1)
			end)
		end
		step(1)
	end)
end

local function test()
	if rec or run or not ready_to_test() then
		return
	end
	asking_delete = false
	local token = {}
	run = { token = token, step = "Getting ready…" }
	note = nil
	local function live(): boolean
		return run ~= nil and run.token == token
	end
	local function stopped(what: string, res: any)
		local why = if type(res) == "table" then tostring(res.error) else "no answer"
		finish(if why == "not listening"
			then "Switch on “Always listen” in Settings first: the check uses the same listening."
			else what .. ": " .. why .. ".")
	end

	-- Fits to the takes it is shown, scores the rest, and keeps the counts.
	local function count()
		local s = sets()
		run.step = "Learning your voice…"
		host.invalidate()
		takes("fit", { yes = s.fit_yes, no = s.fit_no }, function(fit: any)
			if not live() then
				return
			end
			if type(fit) ~= "table" or type(fit.model) ~= "table" then
				stopped("Your voice could not be learned", fit)
				return
			end
			log("voice check fitted", { yes = fit.yes, no = fit.no, ms = fit.ms })
			local names: { string } = {}
			for _, list in { s.held_yes, s.held_no, s.unseen } do
				for _, name in list do
					table.insert(names, name)
				end
			end
			run.step = "Counting…"
			host.invalidate()
			takes("score", { model = fit.model, names = names }, function(res: any)
				if not live() then
					return
				end
				if type(res) ~= "table" or type(res.scores) ~= "table" then
					stopped("The check could not be finished", res)
					return
				end
				local line = fit.model.threshold
				local now = read_kept()
				for _, name in names do
					local k = now[name]
					if not k or (k.heard ~= 0 and k.heard ~= 1) or type(res.scores[name]) ~= "number" or type(line) ~= "number" then
						finish("A recording could not be scored. Try Check again.")
						return
					end
				end
				local function tally(list: { string }, miss: boolean): (number, number)
					local today, checked = 0, 0
					for _, name in list do
						local woke = now[name].heard == 1
						local passed = woke and res.scores[name] >= line
						if miss then
							today += if woke then 0 else 1
							checked += if passed then 0 else 1
						else
							today += if woke then 1 else 0
							checked += if passed then 1 else 0
						end
					end
					return today, checked
				end
				local t: any = { today = {}, check = {}, held = #s.held_yes, held_near = #s.held_no, unseen = #s.unseen }
				t.today.missed, t.check.missed = tally(s.held_yes, true)
				t.today.near, t.check.near = tally(s.held_no, false)
				t.today.unseen, t.check.unseen = tally(s.unseen, false)
				local passes = verdict(t)
				local text = string.format(
					'{"held":%d,"held_near":%d,"unseen":%d,"at":%d,'
						.. '"today":{"missed":%d,"near":%d,"unseen":%d},"check":{"missed":%d,"near":%d,"unseen":%d}}',
					t.held, t.held_near, t.unseen, facts.now_ms(),
					t.today.missed, t.today.near, t.today.unseen, t.check.missed, t.check.near, t.check.unseen
				)
				local m = fit.model
				-- A new fit is not in use until the person switches it on again.
				write_row({ weights = m.weights, bias = m.offset, threshold = m.threshold, span = m.span, dim = m.dim,
					fitted_at = facts.now_ms(), tested = text, enabled = 0 })
				log("voice check tested", { passes = passes, held = t.held, missed = t.check.missed, near = t.check.near })
				M.sync()
				finish(nil)
			end)
		end)
	end

	-- Numbers kept from an earlier day are given back to the host, which
	-- holds them only while the app runs.
	local function recall()
		local owed: { string } = {}
		for name in read_kept() do
			if not recalled[name] then
				table.insert(owed, name)
			end
		end
		table.sort(owed)
		local function step(i: number)
			if not live() then
				return
			end
			local name = owed[i]
			if name == nil then
				count()
				return
			end
			local rows = facts.query("SELECT numbers, voice_end FROM voice_take WHERE name = ?", { name })
			local r = if rows then rows[1] else nil
			if r == nil then
				step(i + 1)
				return
			end
			takes("recall", { name = name, rows = r.numbers, voice_end = r.voice_end }, function(res: any)
				if type(res) == "table" and res.name == name then
					recalled[name] = true
				end
				step(i + 1)
			end)
		end
		step(1)
	end

	-- Each recording: played to the recogniser where today's rule is being
	-- counted on it, made into numbers, the numbers kept, the sound dropped.
	local function digest()
		local names: { string } = {}
		for name in have or {} do
			if purpose(name) then
				table.insert(names, name)
			end
		end
		table.sort(names)
		local function step(i: number)
			if not live() then
				return
			end
			local name = names[i]
			if name == nil then
				recall()
				return
			end
			run.step = string.format("Listening to recording %d of %d…", i, #names)
			host.invalidate()
			local what = purpose(name) :: string
			local function keep(heard: number)
				takes("embed", { name = name }, function(res: any)
					if not live() then
						return
					end
					if type(res) ~= "table" or type(res.rows) ~= "string" then
						stopped("A recording could not be used", res)
						return
					end
					local seconds = (have or {})[name] or 0
					local ok = facts.exec(
						[[INSERT INTO voice_take (name, numbers, voice_end, seconds, heard, at) VALUES (?, ?, ?, ?, ?, ?)
							ON CONFLICT(name) DO UPDATE SET numbers = excluded.numbers, voice_end = excluded.voice_end,
								seconds = excluded.seconds, heard = excluded.heard, at = excluded.at]],
						{ name, res.rows, tonumber(res.voice_end) or 0, seconds, heard, facts.now_ms() }
					)
					if not ok then
						finish("What Jevons learned could not be saved. Try again.")
						return
					end
					read_kept()[name] = { seconds = seconds, heard = heard }
					recalled[name] = true
					if have then
						have[name] = nil
					end
					-- The sound has done its work: only the numbers stay.
					takes("delete", { names = { name } }, function(_r: any)
						step(i + 1)
					end)
				end)
			end
			if what == "fit_yes" or what == "fit_no" then
				keep(-1)
				return
			end
			takes("hear", { name = name }, function(res: any)
				if not live() then
					return
				end
				if type(res) ~= "table" or res.error ~= nil or (res.heard ~= false and type(res.heard) ~= "string") then
					stopped("The check stopped", res)
					return
				end
				keep(if res.heard == WAKE then 1 else 0)
			end)
		end
		step(1)
	end

	speak(token, function()
		if live() then
			digest()
		end
	end)
end

-- MARK: The screen

function M.available(): boolean
	return can()
end

function M.is_open(): boolean
	return open
end

function M.view_fact(): string
	if asking_delete then return "teach:forget" end
	if rec or note == RECORD_INTERRUPTED then return "teach:recording" end
	if run or note == CHECK_INTERRUPTED then return "teach:checking" end
	return "teach"
end

-- A new process can show the step it interrupted. Reading the recordings
-- that still exist is safe. Recording, testing and forgetting need a tap.
function M.restore_view(value: string): boolean
	if not can() then return true end
	open = true
	asking_delete = value == "teach:forget"
	check_note = value == "teach:checking"
	note = if check_note then CHECK_INTERRUPTED elseif value == "teach:recording" then RECORD_INTERRUPTED else nil
	refresh(nil)
	return true
end

function M.close()
	stop_recording()
	run = nil
	asking_delete = false
	open = false
end

local function minutes(seconds: number): string
	local s = math.floor(seconds + 0.5)
	return string.format("%d:%02d", s // 60, s % 60)
end

-- Where things stand, in a few words, for the row that opens this screen.
function M.summary(): string
	if not can() or not facts.ready() then
		return "Teach it your voice"
	end
	local status = eligibility()
	if status.on then
		drain()
		local n = math.floor(tonumber(read_row().rejected) or 0)
		return if n == 0 then "Your voice check is on" else string.format("Your voice check is on: %d %s blocked", n, if n == 1 then "wake" else "wakes")
	elseif status.counts ~= nil then
		return if status.passes then "Your voice check is ready, and off" else "Your voice check is off"
	end
	return "Teach it your voice"
end

-- The row in Hands-free that opens this screen; nil on a host that
-- cannot record takes.
function M.row(): any?
	if not can() then
		return nil
	end
	return { type = "button", id = OPEN, title = M.summary() .. "  ›", label = "Hey Jevons in your voice", style = "bordered", font = "caption" }
end

-- The switch that puts the check to use, where there are counts; and what
-- it has turned away.
local function check_rows(status: any): { any }
	local rows: { any } = {}
	local on = status.on
	table.insert(rows, { type = "toggle", id = CHECK, title = "Use my voice check", value = on, disabled = not status.passes })
	drain()
	local now = standing()
	local n = tonumber(read_row().rejected) or 0
	if on or n > 0 then
		local text = if n == 0 then "No wake blocked yet." else (if n == 1 then "1 wake blocked" else tostring(n) .. " wakes blocked")
		local at = tonumber(read_row().rejected_at) or 0
		if n > 0 and at > 0 then
			text ..= ", the last on " .. clock.day(at / 1000) .. "."
		end
		table.insert(rows, { type = "text", id = "teach.rejected", text = text, color = "secondary", max_width = "infinity", align = "leading" })
	end
	if type(now.problem) == "string" and on then
		table.insert(rows, { type = "text", id = "teach.problem", text = "Your voice check could not run (" .. now.problem .. "), so the phone woke as it does without it.", color = "red", max_width = "infinity", align = "leading" })
	end
	return rows
end

local function group_rows(group: any, title: string): { any }
	local n = counted(group)
	local rows: { any } = {}
	local mine = rec ~= nil and rec.group == group
	local words = title .. ": " .. tostring(n) .. " of " .. tostring(group.count)
	if mine then
		table.insert(rows, { type = "progress", id = "teach.recording", title = "Listening. " .. words })
		if rec.note then
			table.insert(rows, { type = "text", id = "teach.take.note", text = rec.note, color = "secondary", max_width = "infinity", align = "leading" })
		end
		table.insert(rows, decide.row({
			{ type = "button", id = STOP, title = "Stop", style = "prominent" },
			{ type = "button", id = UNDO, title = "Remove the last one", style = "bordered", role = "destructive", disabled = n == 0 },
		}))
	elseif n >= group.count then
		table.insert(rows, { type = "label", id = "teach.have." .. group.key, icon = "done", title = words })
		table.insert(rows, { type = "button", id = AGAIN .. group.key, title = "Remove the last one", style = "bordered", role = "destructive", disabled = rec ~= nil or run ~= nil })
	else
		table.insert(rows, decide.row({
			{ type = "button", id = RECORD .. group.key, title = words, style = "bordered", disabled = rec ~= nil or run ~= nil or have == nil },
		}))
	end
	return rows
end

local function results(): any?
	local status = eligibility()
	local t = status.counts
	if t == nil or status.model == nil then
		return nil
	end
	local function line(id: string, what: string, of: number, today: number, checked: number): any
		return { type = "text", id = id, max_width = "infinity", align = "leading",
			text = string.format("%s: %d of %d now, %d of %d with your voice check", what, today, of, checked, of) }
	end
	local rows: { any } = {
		line("teach.result.caught", "Your “Hey Jevons” caught", t.held, t.held - t.today.missed, t.held - t.check.missed),
		line("teach.result.near", "Near-misses ignored", t.held_near, t.held_near - t.today.near, t.held_near - t.check.near),
	}
	if t.unseen > 0 then
		table.insert(rows, line("teach.result.unseen", "Other near-misses ignored, said by the phone's own voices", t.unseen, t.unseen - t.today.unseen, t.unseen - t.check.unseen))
	end
	local passes, why = status.passes, status.why
	table.insert(rows, { type = "text", id = "teach.verdict", max_width = "infinity", align = "leading",
		color = if passes then "green" else "secondary",
		text = if passes then "On these recordings, the check prevented false wakes without missing any more “Hey Jevons”." else "Not ready to switch on: " .. (why :: string) .. "." })
	for _, r in check_rows(status) do
		table.insert(rows, r)
	end
	local fitted = tonumber(read_row().fitted_at) or 0
	return { type = "section", header = "How well it works", footer = "Counted on " .. clock.day(fitted / 1000) .. ", on recordings it was not taught with.", children = rows }
end

function M.sheet(): any?
	if not open then
		return nil
	end
	local sections: { any } = {}
	if note and not check_note then
		table.insert(sections, { type = "section", children = { { type = "text", id = "teach.note", text = note, color = "red", max_width = "infinity", align = "leading" } } })
	end
	local phrase: { any } = {}
	for _, g in FIRST do
		for _, r in group_rows(g, g.title) do
			table.insert(phrase, r)
		end
	end
	table.insert(sections, {
		type = "section",
		header = "1. Say “Hey Jevons”",
		footer = "Jevons sometimes wakes when you said something else. Teach it how “Hey Jevons” sounds when you say it.\n\nSit where you usually use the phone. Tap a line, say “Hey Jevons” as you would to wake the phone, wait a second, and say it again until the count is full. Each takes about a minute.",
		children = phrase,
	})
	local near: { any } = {}
	for _, g in NEAR do
		for _, r in group_rows(g, "“" .. g.say .. "”") do
			table.insert(near, r)
		end
	end
	table.insert(sections, {
		type = "section",
		header = "2. Say what it gets mistaken for",
		footer = "Tap a line and say those words five times, a second apart. About 15 seconds each.",
		children = near,
	})
	local talk: { any } = {}
	local said = talk_seconds()
	if rec ~= nil and rec.stream then
		local now = math.min(TALK.seconds, rec.had + (clock.uptime() - rec.began))
		table.insert(talk, { type = "progress", id = "teach.recording", title = "Listening: " .. minutes(now) .. " of " .. minutes(TALK.seconds) })
		table.insert(talk, decide.row({ { type = "button", id = STOP, title = "Stop", style = "prominent" } }))
	elseif said >= TALK.seconds - 1 then
		table.insert(talk, { type = "label", id = "teach.have.talk", icon = "done", title = "Normal talk: " .. minutes(said) })
	else
		table.insert(talk, decide.row({
			{ type = "button", id = RECORD .. TALK.key, title = "Normal talk: " .. minutes(said) .. " of " .. minutes(TALK.seconds), style = "bordered", disabled = rec ~= nil or run ~= nil or have == nil },
		}))
	end
	table.insert(sections, {
		type = "section",
		header = "3. Talk normally for a minute",
		footer = "Tap, then talk or read something aloud, without saying “Hey Jevons”. It stops by itself after a minute.",
		children = talk,
	})
	local test_rows: { any } = {}
	if note and check_note then
		table.insert(test_rows, { type = "text", id = "teach.note", text = note, color = "red", max_width = "infinity", align = "leading" })
	end
	if run then
		table.insert(test_rows, { type = "progress", id = "teach.testing", title = run.step })
		table.insert(test_rows, decide.row({ { type = "button", id = STOP, title = "Stop", style = "bordered" } }))
	else
		table.insert(test_rows, decide.row({
			{ type = "button", id = TEST, title = "Check how well it works", style = "prominent", disabled = rec ~= nil or not ready_to_test() },
		}))
	end
	local owed = waiting()
	table.insert(sections, {
		type = "section",
		header = "4. Check",
		footer = "Jevons plays your recordings to its own listening, without a sound, and counts what it gets right. Allow a few seconds a recording; “Hey Jevons” does not wake the phone meanwhile.\n\nYour recordings are then deleted: Jevons keeps only numbers that describe them."
			.. (if owed > 0 and not run then string.format("\n\n%d %s waiting to be checked. They are lost if the app closes first.", owed, if owed == 1 then "recording is" else "recordings are") else ""),
		children = test_rows,
	})
	local res = results()
	if res then
		table.insert(sections, res)
	end
	local later: { any } = {}
	for _, g in LATER do
		for _, r in group_rows(g, g.title) do
			table.insert(later, r)
		end
	end
	table.insert(sections, {
		type = "section",
		header = "Other places, if you like",
		footer = "When you are there, tap a line and say “Hey Jevons” fifteen times as before, then tap Check again. Not needed to switch it on.",
		children = later,
	})
	local count = 0
	for _ in all_takes() do
		count += 1
	end
	local store: { any } = {}
	if asking_delete then
		table.insert(store, { type = "text", id = "teach.delete.ask", text = "Forget everything Jevons learned about your voice? Your voice check is switched off and you start from the beginning.", max_width = "infinity", align = "leading" })
		table.insert(store, decide.row({
			{ type = "button", id = DELETE_SURE, title = "Forget it", role = "destructive", style = "bordered" },
			{ type = "button", id = DELETE_NOT, title = "Keep it", style = "bordered" },
		}))
	else
		table.insert(store, { type = "button", id = DELETE, title = "Start again…", role = "destructive", disabled = (count == 0 and model() == nil) or rec ~= nil or run ~= nil })
	end
	table.insert(sections, {
		type = "section",
		footer = "No recording of your voice is saved or sent anywhere.",
		children = store,
	})
	return {
		id = SHEET,
		node = {
			type = "navigation",
			title = "“Hey Jevons” in your voice",
			trailing = { { type = "button", id = DONE, title = "Done" } },
			children = { { type = "form", children = sections } },
		},
	}
end

function M.action(id: string, value: any): boolean
	if id == OPEN then
		open = true
		note = nil
		refresh(nil)
		return true
	elseif id == DONE or id == SHEET .. ".dismiss" then
		M.close()
		return true
	elseif id == STOP then
		if run then
			run = nil
		end
		stop_recording()
		refresh(nil)
		return true
	elseif id == UNDO then
		if rec and rec.group then
			-- The take being waited for goes on; the one before it goes.
			undo(rec.group)
		end
		return true
	elseif string.sub(id, 1, #AGAIN) == AGAIN then
		local group = group_by_key(string.sub(id, #AGAIN + 1))
		if group and not rec and not run then
			undo(group)
		end
		return true
	elseif string.sub(id, 1, #RECORD) == RECORD then
		record(string.sub(id, #RECORD + 1))
		return true
	elseif id == TEST then
		test()
		return true
	elseif id == CHECK then
		local on = value == true and eligibility().passes
		if on and read_row().enabled ~= 1 then
			-- The count is of this switching-on.
			drain()
			write_row({ rejected = 0, rejected_at = 0 })
		end
		write_row({ enabled = if on then 1 else 0 })
		M.sync()
		return true
	elseif id == DELETE then
		asking_delete = true
		return true
	elseif id == DELETE_NOT then
		asking_delete = false
		return true
	elseif id == DELETE_SURE then
		asking_delete = false
		have = {}
		kept = {}
		recalled = {}
		facts.exec("DELETE FROM voice_take", {})
		drain()
		write_row({ weights = "", bias = 0, threshold = 0, span = 0, dim = 0, fitted_at = 0, enabled = 0, tested = "", rejected = 0, rejected_at = 0 })
		M.sync()
		takes("delete", { all = true, numbers = true }, function(_r: any)
			refresh(nil)
		end)
		return true
	end
	return false
end

-- The app left the front: a recording does not go on unseen.
function M.on_lifecycle(state: string)
	if state ~= "active" then
		if rec then
			stop_recording()
		end
		run = nil
	else
		applied = nil
		M.sync()
	end
end

facts.on_restored(function()
	row, applied = nil, nil
	M.sync()
end)

-- What the tests read.
function M.state(): any
	return { open = open, rec = rec, run = run, note = note, have = have, kept = kept, row = row, sets = if have then sets() else nil }
end
M.fits = fits
M.verdict = verdict

if host.after then
	host.after(0, function()
		if can() then
			facts.when_ready(M.sync)
		end
	end)
end

return M
