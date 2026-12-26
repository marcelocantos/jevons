--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Voice commands (the owner, 2026-12-22: "start with a fairly restricted set
-- of commands and expand it over time").
--
-- A command is a whole utterance that fits a declared template, and nothing
-- else is one: a bare name ("voice commands", "Settings") is a message, since
-- taking it would open the grammar to any phrase and to an open-ended set
-- of phrases that fit no template. The templates are one table
-- (TEMPLATES, below): each has its patterns, the types of the slots in
-- them (a topic, a button) and what it does. A new command is a new row
-- there, and "What can I say?" reads that table back.
--
--   Show topic <topic>     Show <topic> topic     (also "open")
--   Press <button>         Tap <button>
--   Play <game>            (a game the Mac's spyder streams, play.luau)
--   trip status, car status, how long to go, how far to go, will I make it
--                          (the car's own trip and battery, tesla.luau)
--   close, back, next, previous, undo, stop, repeat, read this,
--   expand topic bar, collapse topic bar, what can I say
--
-- A <topic> is a topic's badge or title, a <button> the spoken name of
-- something on the screen (buttons.names, rule 5 in buttons.luau): so a
-- button added tomorrow can be pressed by voice with nothing wired here.
-- What a scrim covers cannot be tapped, so it cannot be pressed by voice
-- either. A button that spends, releases, deletes or approves
-- (buttons.danger) is never pressed by voice: the reply says to tap it.
--
-- The whole of what was said is the template, after the recogniser's noise
-- (phrase.command), a "please" or a "thanks" are set aside. A sentence with
-- "close" in it is a message. Only words that were spoken are taken
-- (turn.luau, ears.luau): typed words are always a message. Each command
-- stays in the conversation with a short reply under it (acknowledge.luau):
-- the reply is computed here, the press happens a moment later, outside
-- the turn that carried the words.

local S = require("state")
local acknowledge = require("acknowledge")
local buttons = require("buttons")
local phrase = require("phrase")

local M = {}

-- The view last drawn (jevons.luau), read only when words arrive.
local screen: any = nil
-- What the app lends: press an action as a tap would, and back (true
-- when something closed).
local press_action: ((id: string, value: any) -> ())? = nil
local go_back: (() -> boolean)? = nil
-- How to take back the last thing done by voice, while it can be.
local last: { said: string, run: () -> () }? = nil
-- The topics' order while "next" and "previous" step through them.
local stepping: { string }? = nil
local stepped = false

-- The topic chips' and the topic bar's actions (topics.luau).
local PICK = "topics.pick."
local CHEVRON = "topics.chevron"
local SCRIM_SLOT = "topics.scrim.slot"
-- The conversation's message bubbles (chat.luau).
local MESSAGE = "chat.message."
-- How many topics and how many buttons "what can I say?" reads out.
local MOST_TOPICS = 6
local MOST_BUTTONS = 8
-- The longest a button's name may be for "What can I say?" to read it out.
local MOST_NAME_WORDS = 5
-- The most words a name in a template may have when it names nothing and is
-- still answered ("no topic called ..."); longer is a message.
local MOST_SLOT_WORDS = 5

function M.attach(press: (id: string, value: any) -> (), back: () -> boolean)
	press_action, go_back = press, back
end

-- The view as drawn, handed back.
function M.shown(view: any): any
	screen = view
	return view
end

local function later(f: () -> ())
	host.after(0, function()
		f()
		host.invalidate()
	end)
end

local function press(id: string)
	local p = press_action
	if p then
		later(function()
			p(id, nil)
		end)
	end
end

-- MARK: What can be tapped

-- A later child of a z-stack that fills it and takes taps covers the
-- earlier ones (the topic card's scrim over the transcript).
local function covers(n: any): boolean
	return type(n) == "table" and n.disabled ~= true and n.opacity ~= 0
		and n.max_width == "infinity" and n.max_height == "infinity"
		and type(n.children) == "table" and #n.children > 0
end

type Tappable = { node: any, names: { string }, card: boolean }

local function walk(n: any, out: { Tappable }, card: boolean)
	if type(n) ~= "table" then
		return
	end
	if n.opacity == 0 or (n.disabled == true and n.type ~= "button") then
		return
	end
	if type(n.id) == "string" and (n.type == "button" or n.on_tap == true) then
		local names = buttons.names(n)
		if #names > 0 then
			-- A control of the open topic list is the bar's own.
			local meant = require("topics").meant(n.id)
			if meant ~= n.id then
				n = table.clone(n)
				n.id = meant
			end
			table.insert(out, { node = n, names = names, card = card })
		end
	end
	if n.type == "menu" then
		-- Its items are not on the screen until it opens.
		return
	end
	card = card or n.id == SCRIM_SLOT
	local kids = n.children
	if type(kids) == "table" then
		local from = 1
		if n.type == "zstack" then
			for i = #kids, 2, -1 do
				if covers(kids[i]) then
					from = i
					break
				end
			end
		end
		for i = from, #kids do
			walk(kids[i], out, card)
		end
	end
	for k, v in n do
		if type(v) == "table" and k ~= "children" and k ~= "ops" and k ~= "icon" then
			walk(v, out, card)
		end
	end
end

local function tappables(): { Tappable }
	local out: { Tappable } = {}
	walk(screen, out, false)
	return out
end

-- The name a tappable is called by in a reply: its title, else the words
-- drawn in it, else the name its label leads with, else its label.
local function shown_name(n: any): string
	if type(n.title) == "string" and string.match(n.title, "%w") then
		return (string.gsub(n.title, "%s*[›‹▴▾…]+%s*$", ""))
	end
	local drawn = buttons.drawn(n)
	if drawn and string.match(drawn, "%w") then
		return (string.gsub(string.gsub(drawn, "^✓%s*", ""), "%s*[›‹▴▾…]+%s*$", ""))
	end
	if type(n.label) == "string" then
		return string.match(n.label, "^([^:]+):") or n.label
	end
	return "that"
end

local function topics_state(): any?
	local c = S.chat
	local t = c and c.topics
	return if type(t) == "table" then t else nil
end

local function open_topic(): string?
	local t = topics_state()
	if t and t.selected and t.card ~= false then
		return t.selected.id
	end
	return nil
end

-- The topic chips on the screen, in the order they are drawn.
local function chips(): { Tappable }
	local out: { Tappable } = {}
	for _, tp in tappables() do
		if string.sub(tp.node.id, 1, #PICK) == PICK then
			table.insert(out, tp)
		end
	end
	return out
end

-- Opens a topic by its id, with how to take it back. (Its chip need not be
-- on the screen: the bar may be folded over it.)
local function pick_topic(id: string, name: string, said: string): string
	local was = open_topic()
	if was == id then
		return name .. " is open."
	end
	press(PICK .. id)
	last = {
		said = said,
		run = function()
			if was then
				press(PICK .. was)
			elseif go_back then
				go_back()
			end
		end,
	}
	return "Opened " .. name .. "."
end

-- MARK: Slots

-- A <topic> or a <button> in a template is resolved against what is there:
-- the words said and the names a thing is called by are compared as
-- buttons.words writes them, without a leading "the", "a", "an" or "my".
local FILLER = { the = true, a = true, an = true, my = true, our = true }

local function key(text: string): string
	local w = buttons.words(text)
	local first, rest = string.match(w, "^(%S+) (.+)$")
	if first and FILLER[first] then
		return rest
	end
	return w
end

type TopicRef = { id: string, title: string, badge: string? }

-- The topics the agent lists, with the names they answer to: badge and
-- title, never the chip's transient words ("Testing…").
local function topic_refs(): { TopicRef }
	local out: { TopicRef } = {}
	local t = topics_state()
	for _, tp in (if t and type(t.list) == "table" then t.list else {}) do
		if type(tp.id) == "string" and type(tp.title) == "string" then
			table.insert(out, { id = tp.id, title = tp.title, badge = if type(tp.badge) == "string" then tp.badge else nil })
		end
	end
	return out
end

local function topic_called(ref: TopicRef, k: string): boolean
	return key(ref.title) == k or (ref.badge ~= nil and key(ref.badge) == k)
end

local function matching_topics(text: string): { TopicRef }
	local k = key(text)
	local out: { TopicRef } = {}
	if k == "" then
		return out
	end
	for _, ref in topic_refs() do
		if topic_called(ref, k) then
			table.insert(out, ref)
		end
	end
	return out
end

-- The name a topic is said by: its badge when it has one, as its chip says.
local function topic_name(ref: TopicRef): string
	return if ref.badge and string.match(ref.badge, "%w") then ref.badge else ref.title
end

local function matching(tps: { Tappable }, k: string): { Tappable }
	local out: { Tappable } = {}
	local seen: { [string]: boolean } = {}
	for _, tp in tps do
		if table.find(tp.names, k) and not seen[tp.node.id] then
			seen[tp.node.id] = true
			table.insert(out, tp)
		end
	end
	return out
end

-- The buttons on the screen, bar the topic chips (a topic is shown by
-- "Show topic ...").
local function buttons_here(): { Tappable }
	local out: { Tappable } = {}
	for _, tp in tappables() do
		-- (A message bubble can be tapped to edit it, and says what the owner
		-- said: "Settings" sent as a message is not a second Settings button.)
		if string.sub(tp.node.id, 1, #PICK) ~= PICK and string.sub(tp.node.id, 1, #MESSAGE) ~= MESSAGE then
			table.insert(out, tp)
		end
	end
	return out
end

local function matching_buttons(text: string): { Tappable }
	local k = key(text)
	if k == "" then
		return {}
	end
	local found = matching(buttons_here(), k)
	if #found > 1 then
		-- The open card is where the owner is looking.
		local on_card: { Tappable } = {}
		for _, tp in found do
			if tp.card then
				table.insert(on_card, tp)
			end
		end
		if #on_card == 1 then
			return on_card
		end
	end
	return found
end

-- A slot's type: what its words may name (`find`), and what to say when
-- they name nothing (`none`) or more than one thing (`which`).
type SlotType = {
	find: (text: string) -> { any },
	none: (text: string) -> string,
	which: (text: string, found: { any }) -> string,
}

local SLOT_TYPES: { [string]: SlotType } = {
	topic = {
		find = matching_topics,
		none = function(text: string): string
			return "There is no topic called “" .. text .. "”. Say “What can I say?” to hear the ones here."
		end,
		which = function(text: string, found: { any }): string
			local titles: { string } = {}
			for _, ref in found do
				table.insert(titles, "“" .. ref.title .. "”")
			end
			return "Which topic? " .. tostring(#found) .. " are called “" .. text .. "”: " .. table.concat(titles, " or ") .. ". Say the full title."
		end,
	},
	game = {
		-- A game is its catalogue name, often run together ("kitebuggy"),
		-- which the recogniser writes apart ("kite buggy"): spaces don't count.
		find = function(text: string): { any }
			local k = (string.gsub(key(text), "[%s%-_]", ""))
			local out: { any } = {}
			for _, name in require("play").names() do
				if k ~= "" and (string.gsub(key(name), "[%s%-_]", "")) == k then
					table.insert(out, name)
				end
			end
			return out
		end,
		none = function(text: string): string
			if not require("play").available() then
				return "Games can't be started from this device."
			end
			return "There is no game called “" .. text .. "” running on the Mac."
		end,
		which = function(text: string, _found: { any }): string
			return "More than one game is called “" .. text .. "”. Tap the one you mean in Play."
		end,
	},
	button = {
		find = matching_buttons,
		none = function(text: string): string
			local topic = matching_topics(text)[1]
			if topic then
				return "“" .. topic_name(topic) .. "” is a topic. Say “Show topic " .. topic_name(topic) .. "”."
			end
			return "There is no button called “" .. text .. "” on the screen. Say “What can I say?” to hear the ones here."
		end,
		which = function(text: string, found: { any }): string
			return "There are " .. tostring(#found) .. " “" .. text .. "” buttons on the screen. Tap the one you mean, or open its topic first."
		end,
	},
}

-- MARK: What the templates do

-- "Show topic <topic>".
local function show_topic(said: string, slots: { [string]: any }): string
	local ref: TopicRef = slots.topic
	return pick_topic(ref.id, ref.title, said)
end

-- "Press <button>".
local function press_button(said: string, slots: { [string]: any }): string
	local tp: Tappable = slots.button
	local n = tp.node
	local name = shown_name(n)
	if n.owner_gesture == true then
		return "“" .. name .. "” needs a tap."
	end
	local danger = buttons.danger(n)
	if danger then
		return "“" .. name .. "” " .. (if danger == "spend" then "spends" elseif danger == "release" then "releases" elseif danger == "delete" then "deletes" else "approves")
			.. ", so it needs a tap."
	end
	if n.disabled == true then
		return "“" .. name .. "” can’t be used right now."
	end
	press(n.id)
	if n.id == CHEVRON then
		last = { said = said, run = function() press(CHEVRON) end }
	else
		last = nil
	end
	return "Pressed “" .. name .. "”."
end

-- MARK: General commands

local function close(said: string): string
	local t = topics_state()
	local was = open_topic()
	local name = if t and t.selected and was then t.selected.title else nil
	local back = go_back
	if back == nil then
		return "Nothing to close."
	end
	local settings = S.settings ~= nil
	local closed = back()
	if not closed then
		return "Nothing to close."
	end
	if settings then
		last = nil
		return if S.settings == nil then "Closed settings." else "Back in settings."
	end
	host.invalidate()
	if was and open_topic() == nil then
		last = { said = said, run = function() press(PICK .. was) end }
		return if type(name) == "string" and name ~= "" then "Closed " .. name .. "." else "Closed."
	end
	last = nil
	return "Closed."
end

local function step(said: string, ahead: boolean): string
	-- A button that steps (Next question, Previous question) first.
	local lead = if ahead then "next" else "previous"
	local steppers: { Tappable } = {}
	local seen: { [string]: boolean } = {}
	for _, tp in tappables() do
		for _, name in tp.names do
			if (name == lead or string.sub(name, 1, #lead + 1) == lead .. " ") and not seen[tp.node.id] and tp.node.disabled ~= true then
				seen[tp.node.id] = true
				table.insert(steppers, tp)
				break
			end
		end
	end
	if #steppers == 1 then
		press(steppers[1].node.id)
		last = nil
		return "Pressed “" .. shown_name(steppers[1].node) .. "”."
	end
	-- Then the topics, in the order the bar drew them when the stepping
	-- began: the bar puts the topic just opened first, so its order now
	-- would send "next" back where it came from.
	local list = chips()
	if #list == 0 then
		return "There is nothing to go " .. (if ahead then "on" else "back") .. " to."
	end
	local by_id: { [string]: Tappable } = {}
	local ids: { string } = {}
	for _, tp in list do
		local id = string.sub(tp.node.id, #PICK + 1)
		by_id[id] = tp
		table.insert(ids, id)
	end
	local open = open_topic()
	local order = stepping
	if order == nil or (open ~= nil and table.find(order, open) == nil) then
		order = ids
	end
	local at = if open then table.find(order, open) or 0 else 0
	local to = if at == 0 then (if ahead then 1 else #order) else at + (if ahead then 1 else -1)
	-- (A topic gone from the bar since is passed over.)
	while to >= 1 and to <= #order and by_id[order[to]] == nil do
		to += if ahead then 1 else -1
	end
	if to < 1 or to > #order then
		stepping, stepped = order, true
		return if ahead then "That is the last topic." else "That is the first topic."
	end
	local id = order[to]
	local title = shown_name(by_id[id].node)
	for _, ref in topic_refs() do
		if ref.id == id then
			title = ref.title
		end
	end
	local reply = pick_topic(id, title, said)
	stepping, stepped = order, true
	return reply
end

local function bar(said: string, expand: boolean): string
	local t = topics_state()
	local found = false
	for _, tp in tappables() do
		if tp.node.id == CHEVRON then
			found = true
		end
	end
	if not found then
		if #chips() > 0 then
			return "All the topics are showing."
		end
		return "There are no topics."
	end
	local open = t ~= nil and (t.expanded == true or t.snoozed_open == true)
	if open == expand then
		return if expand then "The topic bar is already expanded." else "The topic bar is already collapsed."
	end
	press(CHEVRON)
	last = { said = said, run = function() press(CHEVRON) end }
	return if expand then "Expanded the topic bar." else "Collapsed the topic bar."
end

local function undo(): string
	local l = last
	if l == nil then
		return "There is nothing I can undo."
	end
	last = nil
	l.run()
	return "Undid “" .. l.said .. "”."
end

local function stop(): string
	local voice = require("voice")
	if type(voice.stop) ~= "function" then
		return "Nothing is being said."
	end
	local stopped = voice.stop()
	return if stopped then "Stopped." else "Nothing is being said."
end

local function again(): string
	local voice = require("voice")
	if type(voice.again) ~= "function" then
		return "This device can’t speak replies."
	end
	local why = voice.again()
	return why or "Saying it again."
end

-- A button's name as "what can I say?" reads it: its first clause ("Talk;
-- hold for hands-free" is "Talk", "Speak to me. Hold to mute" is "Speak to
-- me", "Jevons 0.9" stays whole), or nothing for words that only report
-- progress ("Testing…", "Saving…"): those are not something to press.
local function spoken_name(n: any): string?
	local raw = shown_name(n)
	if string.match(raw, "^%a*ing%s*…$") or string.match(raw, "^%a*ing%s*%.%.%.$") then
		return nil
	end
	local name = string.match(raw, "^(.-)[;%.]%s") or raw
	name = (string.gsub(name, "[%s%.]+$", ""))
	-- A long name (an answer the agent offers, a sentence) is not brief.
	if not string.match(name, "%w") or select(2, string.gsub(name, "%S+", "")) > MOST_NAME_WORDS then
		return nil
	end
	return name
end

-- Every command there is, and the only place to add one. `patterns` are
-- written in words: "a|b" is either word, "[x]" a word that may be left
-- out, "<name>" one or more words naming the slot `name` (a key of
-- `slots`, whose value is its type in SLOT_TYPES). `help` is how "What can
-- I say?" shows it, unless `shown` says it does nothing on this device.
-- `run` gets what was said and, for each slot, the one thing its words
-- named, and returns the reply.
type Template = {
	help: string,
	patterns: { string },
	slots: { [string]: string }?,
	shown: (() -> boolean)?,
	run: (said: string, slots: { [string]: any }) -> string,
}

local TEMPLATES: { Template }

-- "What can I say?": the templates, then briefly the topics and the
-- buttons on the screen now.
local function help(): string
	local forms: { string } = {}
	local fixed: { string } = {}
	for _, tpl in TEMPLATES do
		if tpl.shown ~= nil and not tpl.shown() then
			continue
		elseif tpl.slots ~= nil then
			table.insert(forms, "“" .. tpl.help .. "”")
		else
			table.insert(fixed, tpl.help)
		end
	end
	local out = "Say " .. table.concat(forms, ", ") .. " or just " .. table.concat(fixed, ", ") .. "."

	local names: { string } = {}
	local seen: { [string]: boolean } = {}
	local more = 0
	local refs: { [string]: TopicRef } = {}
	for _, ref in topic_refs() do
		refs[ref.id] = ref
	end
	for _, tp in chips() do
		local ref = refs[string.sub(tp.node.id, #PICK + 1)]
		if ref and not seen[string.lower(topic_name(ref))] then
			seen[string.lower(topic_name(ref))] = true
			if #names < MOST_TOPICS then
				table.insert(names, topic_name(ref))
			else
				more += 1
			end
		end
	end
	if #names > 0 then
		out ..= " Topics here: " .. table.concat(names, ", ") .. (if more > 0 then ", and " .. tostring(more) .. " more" else "") .. "."
	end

	names, seen, more = {}, {}, 0
	for _, tp in buttons_here() do
		local n = tp.node
		if n.owner_gesture ~= true and buttons.danger(n) == nil and n.disabled ~= true then
			local name = spoken_name(n)
			if name and not seen[string.lower(name)] then
				seen[string.lower(name)] = true
				if #names < MOST_BUTTONS then
					table.insert(names, name)
				else
					more += 1
				end
			end
		end
	end
	if #names > 0 then
		out ..= " Buttons here: " .. table.concat(names, ", ") .. (if more > 0 then ", and " .. tostring(more) .. " more" else "") .. "."
	end
	return out
end

-- MARK: The templates

TEMPLATES = {
	{ help = "Show topic …", patterns = { "show|open topic <topic>", "show|open <topic> topic" }, slots = { topic = "topic" }, run = show_topic },
	{ help = "Press …", patterns = { "press|tap <button> [button]" }, slots = { button = "button" }, run = press_button },
	{ help = "Play …", patterns = { "play <game>" }, slots = { game = "game" }, shown = function() return require("play").available() end, run = function(_said, slots) local _, reply = require("play").start(slots.game); return reply end },
	{ help = "close", patterns = { "close" }, run = close },
	{ help = "back", patterns = { "back" }, run = close },
	{ help = "next", patterns = { "next" }, run = function(said) return step(said, true) end },
	{ help = "previous", patterns = { "previous" }, run = function(said) return step(said, false) end },
	{ help = "undo", patterns = { "undo" }, run = function() return undo() end },
	{ help = "exit car mode", patterns = { "exit|leave|quit|stop car mode" }, shown = function() return S.car_connected == true or require("car").on() end, run = function() return require("car").set(false) end },
	{ help = "car mode", patterns = { "car mode", "enter|start|resume car mode" }, run = function() return require("car").set(true) end },
	{ help = "what's here", patterns = { "whats|what here", "what is here", "whats|what to check [here]", "what is to check [here]", "car checks|list" }, shown = function() return require("car").on() and require("car").checks_count() > 0 end, run = function() return require("car").checks_said() end },
	{ help = "trip status", patterns = { "trip|car status", "how long|far to go", "will i make it" }, shown = function() return require("tesla").any() end, run = function() return require("tesla").summary() end },
	{ help = "stop", patterns = { "stop" }, run = function() return stop() end },
	{ help = "repeat", patterns = { "repeat" }, run = function() return again() end },
	{ help = "read this", patterns = { "read this" }, run = function() return again() end },
	{ help = "expand topic bar", patterns = { "expand [the] topic bar" }, run = function(said) return bar(said, true) end },
	{ help = "collapse topic bar", patterns = { "collapse [the] topic bar" }, run = function(said) return bar(said, false) end },
	{ help = "what can I say", patterns = { "what can i say" }, run = function() return help() end },
}

-- MARK: Matching words to a template

type Piece = { alts: { string }, optional: boolean, slot: string? }

local compiled: { { tpl: Template, pieces: { Piece } } }? = nil

local function compile(): { { tpl: Template, pieces: { Piece } } }
	local out = {}
	for _, tpl in TEMPLATES do
		for _, pattern in tpl.patterns do
			local pieces: { Piece } = {}
			for word in string.gmatch(pattern, "%S+") do
				local slot = string.match(word, "^<(%w+)>$")
				local maybe = string.match(word, "^%[(.+)%]$")
				if slot then
					table.insert(pieces, { alts = {}, optional = false, slot = slot })
				else
					local alts: { string } = {}
					for alt in string.gmatch(maybe or word, "[^|]+") do
						table.insert(alts, alt)
					end
					table.insert(pieces, { alts = alts, optional = maybe ~= nil, slot = nil })
				end
			end
			table.insert(out, { tpl = tpl, pieces = pieces })
		end
	end
	return out
end

-- Every way the words fit the pieces: the slots' words, by slot name.
local function fit(pieces: { Piece }, i: number, words: { string }, j: number, bound: { [string]: string }, out: { { [string]: string } })
	if i > #pieces then
		if j > #words then
			table.insert(out, table.clone(bound))
		end
		return
	end
	local p = pieces[i]
	if p.slot then
		for k = j, #words do
			bound[p.slot] = table.concat(words, " ", j, k)
			fit(pieces, i + 1, words, k + 1, bound, out)
		end
		bound[p.slot] = nil
	else
		if j <= #words and table.find(p.alts, words[j]) then
			fit(pieces, i + 1, words, j + 1, bound, out)
		end
		if p.optional then
			fit(pieces, i + 1, words, j, bound, out)
		end
	end
end

-- What a template made of the words: "run" with its slots resolved, or the
-- reply of a slot that named nothing ("miss") or more than one thing
-- ("which").
type Reading = { kind: string, tpl: Template, slots: { [string]: any }, reply: string? }

local function read(w: string): Reading?
	local c = compiled
	if c == nil then
		c = compile()
		compiled = c
	end
	local words: { string } = {}
	for word in string.gmatch(w, "%S+") do
		table.insert(words, word)
	end
	local first: Reading? = nil
	for _, entry in c :: any do
		local fits: { { [string]: string } } = {}
		fit(entry.pieces, 1, words, 1, {}, fits)
		for _, bound in fits do
			local slots: { [string]: any } = {}
			local reading: Reading? = nil
			local sentence = false
			for name, text in bound do
				local ty = SLOT_TYPES[(entry.tpl.slots :: any)[name]]
				local found = ty.find(text)
				if #found == 0 then
					-- Too long to be a name: a sentence that begins like a command ("Press
					-- release notes for ...") is a message.
					if select(2, string.gsub(text, "%S+", "")) <= MOST_SLOT_WORDS then
						reading = reading or { kind = "miss", tpl = entry.tpl, slots = {}, reply = ty.none(text) }
					else
						sentence = true
					end
				elseif #found > 1 then
					reading = reading or { kind = "which", tpl = entry.tpl, slots = {}, reply = ty.which(text, found) }
				else
					slots[name] = found[1]
				end
			end
			if sentence then
				-- (Not this template's words at all.)
			elseif reading == nil then
				return { kind = "run", tpl = entry.tpl, slots = slots, reply = nil }
			else
				first = first or reading
			end
		end
	end
	return first
end

-- MARK: Taking words

-- The words as a command is compared with, or nil when they are too long
-- to be one: a command is a template and a name, never a sentence.
local POLITE_BEFORE = { "please", "ok", "okay", "hey", "jevons", "now" }
local POLITE_AFTER = { "please", "thanks", "thank you", "now", "for me" }
local MOST_WORDS = 12

local function command_words(text: string): string?
	local w = buttons.words(phrase.command(text))
	local changed = true
	while changed do
		changed = false
		for _, p in POLITE_BEFORE do
			local rest = string.match(w, "^" .. p .. " (.+)$")
			if rest then
				w, changed = rest, true
			end
		end
		for _, p in POLITE_AFTER do
			local rest = string.match(w, "^(.+) " .. p .. "$")
			if rest then
				w, changed = rest, true
			end
		end
		-- "can you close it", "could you show topic HF ticks"
		local rest = string.match(w, "^can you (.+)$") or string.match(w, "^could you (.+)$")
		if rest then
			w, changed = rest, true
		end
	end
	local count = select(2, string.gsub(w, "%S+", ""))
	if w == "" or count > MOST_WORDS then
		return nil
	end
	return w
end

-- Whether the words would be taken as a command, without doing it: a
-- command is never the agent's reply heard back (voice.luau's echo). Words
-- that fit a template but name nothing here are answered (take) yet are
-- not counted: they may as well be an echo.
function M.matches(text: string): boolean
	local w = command_words(text)
	if w == nil then
		return false
	end
	local reading = read(w)
	return reading ~= nil and reading.kind ~= "miss"
end

-- Takes spoken words that are a command, inside acknowledge.absorb: true
-- when they were (the reply is set), false when they are a message.
function M.take(text: string): boolean
	local w = command_words(text)
	if w == nil then
		return false
	end
	-- As said, for "Undid “...”", without the recogniser's marks at its ends.
	local said = (string.gsub(string.gsub(phrase.fold(text), "^[%s%p]+", ""), "[%s%p]+$", ""))
	local before = last
	stepped = false
	local reading = read(w)
	local reply: string? = nil
	if reading ~= nil then
		reply = if reading.kind == "run" then reading.tpl.run(said, reading.slots) else reading.reply
	end
	if not stepped then
		-- Anything else said ends the stepping.
		stepping = nil
	end
	if reply == nil then
		return false
	end
	if last ~= nil and last ~= before then
		-- What undo will name: what this command did.
		last.said = (string.gsub(reply, "%.$", ""))
	end
	acknowledge.reply(reply)
	return true
end

return M
