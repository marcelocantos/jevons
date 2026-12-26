--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Host callbacks shared by all Jevons devices.
local S = require("state")
local exchange = require("exchange")
local chat = require("chat")
local linkmenu = require("linkmenu")
local links = require("links")
local overlay = require("overlay")
local pairing = require("pairing")
local has_reactions, reactions = pcall(require, "reactions")
if not has_reactions then
	reactions = { on_system = function(_ev: any): boolean
		return false
	end }
end
local system = require("system")
local topics = require("topics")
local voice = require("voice")
local ears = require("ears")
local car = require("car")
local liveloc = require("liveloc")

local app = {}

-- Why a reload would cut a physical stream, or nil when it would not.
-- A draft is not a hold: the text, the pending send and the selected topic
-- survive a reload. Audio is a listen or a reply being said. Pairing is a
-- request in flight. The host keeps the hold only until that thing's own
-- limit, then loads anyway.
function app.hold_reason(): string?
	if S.pairing ~= nil and S.pairing.busy == true then
		return "pairing"
	end
	if voice.busy() then
		return "audio"
	end
	return nil
end

-- Whether a hot swap would cut into something the owner is doing now.
-- docs/pad-modules.md, "Hot swap". The decision is the bundle's.
function app.busy(): boolean
	return app.hold_reason() ~= nil
end

-- Both hosts report text link taps and holds to the same Luau policy.
function app.on_link(ev: any)
	if type(ev) == "table" and ev.hold == true then
		-- A place in the app: the menu's too (its link, into the message box).
		if require("deeplink").is(ev.url) then
			linkmenu.open({ ev.url })
			return
		end
		-- A thing in another app is offered as the same thing on the web.
		linkmenu.open({ links.held(ev.url) or "" })
		return
	end
	links.on_link(ev, S.show_toast)
end

-- MARK: Device facts (docs/pad-modules.md, "Device capabilities")
-- Hosts report these; what the pad does with them is decided here. For now
-- the built-in bundle only records them.

function app.on_appearance(appearance: string)
	S.appearance = if appearance == "dark" then "dark" else "light"
end

function app.on_power(state: any)
	S.power = state
	car.on_power(state)
end

function app.hands_free_selected(): boolean
	return require("turn").state.hands_free == true
end

-- (The update's installer still says so. Hands-free is a device fact now,
-- taken up again by the module that starts after the update: turn.luau.)
function app.on_hands_free_update()
	chat.changed()
end

function app.on_lifecycle(state: string)
	S.lifecycle = state
	ears.on_lifecycle(state)
	voice.on_lifecycle(state)
	topics.on_lifecycle(state)
	chat.on_lifecycle(state)
	liveloc.on_lifecycle(state)
end

-- The chat replica's topics changed (🎯T179).
function app.on_chat(info: any)
	exchange.flush()
	chat.on_chat()
	if voice.on_chat then voice.on_chat() end
	topics.on_chat(info)
	ears.sync()
	car.start()
end

-- The host pulls the view after this event, reflowing the topic strip.
function app.on_screen(_info: any) end

function app.on_display(info: any)
	S.display = info
end

function app.on_audio_session(event: string)
	voice.on_audio_session(event)
end

function app.on_car_mic(info: any)
	voice.on_car_mic(info)
end

function app.on_speech(ev: any)
	if type(ev) == "table" and ev.check then
		voice.check_event(ev)
		return
	end
	-- A command said at the end of a dictation is taken off its words.
	local command = ears.on_speech(ev)
	-- ("Jevons, mic off" in the words: ears.on_speech left only what came
	-- before it.)
	voice.on_speech(ev)
	ears.after_speech(command)
	-- (A relay lost or back changes whether the dictation hears "mic off".)
	if type(ev) == "table" and ev.mending ~= nil then
		ears.sync()
	end
end

-- A phrase this bundle registered was heard (host.phrases, ears.luau).
function app.on_phrase(ev: any)
	if voice.checking and voice.checking() and type(ev) == "table" and ev.other_recording == nil and ev.trouble == nil then return end
	ears.on_phrase(ev)
	if type(ev) == "table" and ev.other_recording == true then
		require("turn").dispatch({ type = "mic_elsewhere" })
	end
end

function app.on_location(ev: any)
	-- Fixes stay on the host for publishing; only that one came is noted.
	liveloc.on_fix(ev)
end

function app.on_location_share(ev: any)
	liveloc.on_share(ev)
end

function app.on_level(ev: any)
	voice.on_level(ev)
end

-- A sound the voice named is really being heard (host.play_audio, host.speak).
function app.on_playback(ev: any)
	voice.on_playback(ev)
end

function app.on_mic(ev: any)
	voice.on_mic(ev)
end

-- Every platform event a module asked to watch (host.watch):
-- {source, name, t, data}. system.luau hands it to whoever asked by a
-- portable name; voice takes an update about to install
-- (ACTION_UPDATE_IMMINENT) without interrupting a turn. True when one took it.
function app.on_system(ev: any): boolean
	-- Back closes the topmost layer on the window it was pressed in.
	if overlay.on_system(ev) then
		return true
	end
	local took = system.dispatch(ev)
	-- Pointer and clipboard reports are never taken: the gesture that
	-- selected, copied or scrolled still belongs to the system.
	reactions.on_system(ev)
	if voice.on_system(ev) then
		took = true
	end
	return took
end

-- A module failed, or a new bundle was rejected (this one keeps running).
function app.on_module_failure(info: any)
	S.module_failure = info
	pairing.interrupted(info)
	if not info.rejected then
		voice.dictation_cut_off("a module failed")
		chat.interrupted()
		local stopped = voice.interrupt()
		S.show_toast(if stopped then "Voice stopped. Check your draft." else "Action interrupted. Check before retrying.", true)
	end
end

-- A hardware key this bundle captured (host.capture_keys), raw.
function app.on_hardware_key(ev: any)
	voice.on_hardware_key(ev)
end

return app
