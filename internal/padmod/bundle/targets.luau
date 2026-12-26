--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- The places and switches a link can name (deeplink.luau,
-- docs/design/deep-links.md). One row a kind:
--
--   topic/<id or chip words>      a topic's card (a bare name is one too)
--   topics, snoozed               the topic list opened out; the snoozed list
--   usage[/limits[/<provider>]|/trend[/<measure>]]   the usage charts
--   mac[/<heading>]               the Mac's status panel (Loadmon's graphs)
--   settings[/<page>[/<part>]]    Settings, a page of it, a part of the page
--   devices                       the paired devices
--   car[/on|/off]                 car mode
--   car/low                       a sample of the low-charge card
--   car/plan                      what the charge planner says now, as a card
--   dictation-test[/on|/off]      the next dictation gives up, to see what is shown
--   speaker[/on|/off]             the speaker (whether replies are spoken)
--
-- A new place is a new deeplink.kind here, and a line in the design note.
-- Nothing that sends, approves, runs a command, opens the microphone or
-- shows a credential has a kind: those stay behind their own buttons.
--
-- Opening a place changes what the owner is looking at and nothing else: it
-- writes the same facts a tap would (the topic chosen, view_state). The two
-- switches change how the pad behaves, so each link says which way it goes
-- before it is tapped, and one an agent throws is said in the conversation
-- (padopen.luau).

local deeplink = require("deeplink")
local S = require("state")
local topics = require("topics")
local car = require("car")
local voice = require("voice")
local usage = require("usage")
local machine = require("machine")
local devices = require("devices")
local clock = require("clock")
local facts = require("facts")
local turn = require("turn")
local play = require("play")
local watch = require("watch")

local M = {}

-- The glyph before a link's words says what kind of thing a tap opens.
local GLYPH = {
	expert = "🧵", -- a topic with an expert's thread behind it
	card = "🗂", -- any other topic's card, and the lists of them
	graph = "📊", -- the usage charts and the Mac's status
	settings = "⚙️",
	car = "🚗",
	speaker = "🔊",
	test = "🧪",
	camera = "📷",
}
M.GLYPH = GLYPH

-- What the app lends (jevons.luau): Settings' pages as they are now
-- ({key, id, title, parts = {{key, title}}}), opening one, putting away
-- whatever covers the conversation, and pressing an action as a tap would.
type Env = {
	pages: () -> { any },
	open_settings: (page: any?, part: string?) -> boolean,
	uncover: () -> (),
	press: (id: string) -> (),
}
local env: Env? = nil

local MEASURES: { [string]: string } = { dollars = "dollars", tokens = "tokens", code = "code" }

local function topic(ref: string, _by: string): any?
	local n = topics.named(ref)
	if not n then
		return nil
	end
	return {
		glyph = if n.expert then GLYPH.expert else GLYPH.card,
		label = n.text,
		address = "topic/" .. n.id,
		act = function(): (boolean, string?)
			if env then env.uncover() end
			return topics.open_card(n.id)
		end,
	}
end

local function list(snoozed: boolean): (string, string) -> any?
	return function(rest: string, _by: string): any?
		local listed, away = topics.counts()
		if rest ~= "" or (if snoozed then away else listed) == 0 then
			return nil
		end
		return {
			glyph = GLYPH.card,
			label = if snoozed then "Snoozed topics" else "Topic list",
			address = if snoozed then "snoozed" else "topics",
			act = function(): (boolean, string?)
				if env then env.uncover() end
				return topics.show_list(snoozed), nil
			end,
		}
	end
end

local function charts(rest: string, _by: string): any?
	local c = S.chat
	if not c or not c.mirror then
		return nil
	end
	-- usage, usage/limits, usage/limits/<provider>, usage/trend, usage/trend/<measure>
	local tab, part = string.match(rest, "^(%l*)/?([%w%-]*)$")
	if tab == nil or (tab ~= "" and tab ~= "limits" and tab ~= "trend") or (tab == "" and part ~= "") then
		return nil
	end
	local measure: string? = nil
	local provider: string? = nil
	local label = if tab == "" then "Usage" else "Usage " .. tab
	if tab == "trend" then
		if not usage.has_trend() then
			return nil
		end
		if part ~= "" then
			measure = MEASURES[part :: string]
			if measure == nil then
				return nil
			end
			-- The words on its button.
			label ..= " › " .. usage.measure_title(measure)
		end
	elseif part ~= "" then
		-- A provider the limits show now, by its name on the screen.
		for _, p in usage.providers() do
			if p.key == part then
				provider = p.key
				label ..= " › " .. p.title
			end
		end
		if provider == nil then
			return nil
		end
	end
	return {
		glyph = GLYPH.graph,
		label = label,
		address = "usage" .. (if rest ~= "" then "/" .. rest else ""),
		act = function(): (boolean, string?)
			if env then env.uncover() end
			machine.action("machine.close")
			return usage.show(if tab ~= "" then tab else nil, measure, provider), nil
		end,
	}
end

-- mac, and mac/<heading>: one of the panel's headings (machine.luau, M.parts).
local function mac(rest: string, _by: string): any?
	local c = S.chat
	if not c or not c.mirror or not machine.available() then
		return nil
	end
	local label = "Mac status"
	local part: string? = nil
	if rest ~= "" then
		for _, p in machine.parts() do
			if p.key == rest then
				part = p.key
				label ..= " › " .. p.title
			end
		end
		if part == nil then
			return nil
		end
	end
	return {
		glyph = GLYPH.graph,
		label = label,
		address = "mac" .. (if part then "/" .. part else ""),
		act = function(): (boolean, string?)
			if env then env.uncover() end
			usage.action("usage.close")
			return machine.show(part), nil
		end,
	}
end

-- Settings' pages, built once a view however many links name them.
local pages_made: { any }? = nil
local pages_view = -1
local function pages(e: Env): { any }
	if pages_made == nil or pages_view ~= deeplink.view then
		pages_made, pages_view = e.pages(), deeplink.view
	end
	return pages_made :: { any }
end

local function settings(rest: string, _by: string): any?
	local e = env
	if not e or S.pairing then
		return nil
	end
	local function target(label: string, page: any?, part: string?): any
		return {
			glyph = GLYPH.settings,
			label = label,
			address = "settings" .. (if rest ~= "" then "/" .. rest else ""),
			act = function(): (boolean, string?)
				return e.open_settings(page, part), nil
			end,
		}
	end
	if rest == "" then
		return target("Settings", nil, nil)
	end
	local page_key, part_key = string.match(rest, "^([^/]+)/?(.*)$")
	for _, page in pages(e) do
		if page.key == page_key or page.alias == page_key then
			if part_key == "" then
				return target("Settings › " .. page.title, page, nil)
			end
			for _, part in page.parts do
				if part.key == part_key then
					return target("Settings › " .. page.title .. " › " .. part.title, page, part.key)
				end
			end
			return nil
		end
	end
	return nil
end

local function paired(rest: string, _by: string): any?
	local e = env
	if rest ~= "" or not e or S.pairing or not devices.available() then
		return nil
	end
	return {
		glyph = GLYPH.settings,
		label = "Paired devices",
		address = "devices",
		act = function(): (boolean, string?)
			e.press("devices.open")
			return devices.is_open(), nil
		end,
	}
end

-- A switch: `name` alone goes the other way from how it stands (a link
-- only: an agent says which way), `name/on` and `name/off` one way. The
-- link's words are how it stands and what a tap does; its address is the
-- way it was drawn for, so a tap does what it said even if the switch has
-- moved since. now(): "on", "off" or nil (not on this pad). set(on): true
-- when it then stands so, and anything to say of it.
local function switch(name: string, title: string, glyph: string, now: () -> string?, set: (boolean) -> (boolean, string?)): (string, string) -> any?
	return function(rest: string, by: string): any?
		local standing = now()
		if standing == nil or (rest ~= "" and rest ~= "on" and rest ~= "off") then
			return nil
		end
		if rest == "" and by ~= "link" then
			return { glyph = glyph, label = title, address = name, refuse = "Say which way: " .. name .. "/on or " .. name .. "/off." }
		end
		local want = if rest == "" then (if standing == "on" then "off" else "on") else rest
		if want == standing then
			return { glyph = glyph, label = title .. " is " .. standing, address = name .. "/" .. want, settled = true }
		end
		return {
			glyph = glyph,
			label = title .. ": turn " .. want,
			address = name .. "/" .. want,
			switch = title,
			way = want,
			act = function(): (boolean, string?)
				return set(want == "on")
			end,
		}
	end
end

function M.attach(e: Env)
	env = e
end

deeplink.kind("topic", topic)
deeplink.names(topic)
deeplink.kind("topics", list(false))
deeplink.kind("snoozed", list(true))
deeplink.kind("usage", charts)
deeplink.kind("mac", mac)
deeplink.kind("settings", settings)
deeplink.kind("devices", paired)
local car_switch = switch("car", "Car mode", GLYPH.car, function(): string?
	return if car.on() then "on" else "off"
end, function(on: boolean): (boolean, string?)
	local words = car.set(on)
	if on and car.on() then
		-- From Settings the car screen would stay behind the sheet.
		if env then env.uncover() end
	end
	return car.on() == on, words
end)
-- `car/preview`: the car screen, to look at and step through its states,
-- with car mode and the microphone left as they are (car.luau, M.preview).
-- `car/here`: the car screen as in the car, with "things to check here"
-- and the cards that are for the car now (car.luau, M.preview_here).
deeplink.kind("car", function(rest: string, by: string): any?
	-- `car/low`: a sample of the low-charge card, to try without waiting for
	-- a car to run down. The service raises it from this row (carlow.go).
	if rest == "low" then
		return {
			glyph = GLYPH.car,
			label = "Try the low-charge card",
			address = "car/low",
			act = function(): (boolean, string?)
				if not facts.exec("INSERT INTO car_sample (pk, at) VALUES (1, ?) ON CONFLICT(pk) DO UPDATE SET at = excluded.at", { clock.choice_ms() }) then
					return false, "Couldn’t ask for the sample card. Try again."
				end
				return true, "A sample card is on its way to the topic bar."
			end,
		}
	end
	-- `car/plan`: what the charge planner says about the cars as they are, as
	-- a preview card, or how far it has got learning them (carplan.go).
	if rest == "plan" then
		return {
			glyph = GLYPH.car,
			label = "Try the charge plan",
			address = "car/plan",
			act = function(): (boolean, string?)
				if not facts.exec("INSERT INTO car_plan_try (pk, at) VALUES (1, ?) ON CONFLICT(pk) DO UPDATE SET at = excluded.at", { clock.choice_ms() }) then
					return false, "Couldn’t ask for the plan. Try again."
				end
				return true, "The charge plan is on its way to the topic bar."
			end,
		}
	end
	if rest == "here" then
		if car.on() then
			return { glyph = GLYPH.car, label = "Car mode is on", address = "car/here", settled = true }
		end
		return {
			glyph = GLYPH.car,
			label = "In-the-car preview",
			address = "car/here",
			act = function(): (boolean, string?)
				if not car.preview_here() then
					return false, "Car mode is on."
				end
				if env then env.uncover() end
				return true, nil
			end,
		}
	end
	if rest ~= "preview" then
		return car_switch(rest, by)
	end
	if car.on() then
		return { glyph = GLYPH.car, label = "Car mode is on", address = "car/preview", settled = true }
	end
	return {
		glyph = GLYPH.car,
		label = "Car screen preview",
		address = "car/preview",
		act = function(): (boolean, string?)
			if not car.preview(true) then
				return false, "Car mode is on."
			end
			if env then env.uncover() end
			return true, nil
		end,
	}
end)
-- `dictation-test`: the next dictation ends as one does whose transcription
-- never finishes (turn.luau, M.rehearse), to see that without losing the
-- network. The owner's own tap only: an agent could otherwise have a real
-- message held back.
local dictation_test = switch("dictation-test", "Dictation test", GLYPH.test, function(): string?
	return if turn.rehearsing() then "on" else "off"
end, function(on: boolean): (boolean, string?)
	turn.rehearse(on)
	return turn.rehearsing() == on, if on
		then "Test on: your next dictation will not be sent. It ends as if transcription never finished."
		else "Test off: dictation works as usual."
end)
deeplink.kind("dictation-test", function(rest: string, by: string): any?
	if by ~= "link" then
		return { glyph = GLYPH.test, label = "Dictation test", address = "dictation-test", refuse = "Only the owner’s tap turns this on. Write the link." }
	end
	return dictation_test(rest, by)
end)
deeplink.kind("speaker", switch("speaker", "Speaker", GLYPH.speaker, function(): string?
	local standing = voice.speaker_now()
	return if standing == "muted" then "off" else standing
end, function(on: boolean): (boolean, string?)
	if voice.set_speaker(on) then
		return true, if on then "Speaker on: replies are spoken." else "Speaker off."
	end
	return false, "Couldn’t change the speaker."
end))

-- `watch`: the camera watch's sheet. `watch/on` is the owner's own tap only
-- (a camera is not an agent's to start); `watch/off` is anyone's.
deeplink.kind("watch", function(rest: string, by: string): any?
	local e = env
	return if e then watch.link(rest, by, GLYPH.camera, e.press) else nil
end)
deeplink.kind("play", function(rest: string, _by: string): any?
	local e = env
	return if e then play.place_link(rest, e.uncover) else nil
end)
deeplink.kind("game", play.link)

return M
