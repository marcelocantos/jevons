--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Jevons keeps the conversation open across settings, pairing and updates.

local S = require("state")
local system = require("system")
local overlay = require("overlay")
local pairing = require("pairing")
local chat = require("chat")
local compose = require("compose")
local voice = require("voice")
local owner_call = require("owner_call")
local contents = require("contents")
local theme = require("theme")
local topics = require("topics")
local has_reactions, reactions = pcall(require, "reactions")
if not has_reactions then
	reactions = {
		action = function(_id: string, _value: any): boolean
			return false
		end,
		note_action = function(_id: string) end,
	}
end
local icons = require("icons")
local secrets = require("secrets")
local terminal = require("terminal")
local stepup = require("stepup")
local settings = require("settings")
local outbound = require("outbound")
local inverterwifi = require("inverterwifi")
local clock = require("clock")
local ears = require("ears")
local facts = require("facts")
local car = require("car")
local carchime = require("carchime")
local teach = require("teach")
local liveloc = require("liveloc")
local linkmenu = require("linkmenu")
local imagemenu = require("imagemenu")
local openlink = require("openlink")
local nearhome = require("nearhome")
local voicebudget = require("voicebudget")
local learned = require("learned")
local applets = require("applets")
voice.on_dictation_end = applets.dictation_ended
local practice = require("practice")
local active = require("active")
local waitnotice = require("waitnotice")
local voicecmd = require("voicecmd")
local play = require("play")
local devices = require("devices")
local watch = require("watch")
chat.attach_choice = watch.choice
local onscreen = require("onscreen")
local viewstate = require("viewstate")
local deeplink = require("deeplink")
local intoview = require("intoview")
local highlight = require("highlight")
local targets = require("targets")
local padopen = require("padopen")
local wakedrive = require("wakedrive")
local drawings = require("drawings")
local inbound = require("inbound")
-- Everything that can be active out of the ordinary, for the one icon beside
-- the heading. A new feature adds its own line.
active.source("applets", applets.active)
active.source("the inverter setup", inverterwifi.active)
-- The service supplies this read-only module alongside the source.
-- Source-only previews have no bundle identity.
local identified, bundle_hash = pcall(require, "bundle_hash")
local loaded_at: number? = nil

local app = table.clone(require("chat_events"))

-- The text field that has the cursor, of those worth giving back after an
-- update (viewstate.luau), and whether Jevons is in front.
local FOCUSABLE: { [string]: boolean } = { ["chat.draft"] = true }
local focused: string? = nil
local in_front = true

-- What this app calls itself and the Mac command that pairs it (pairing.luau
-- words its sheet with them).
local APP_NAME = "Jevons"
local CLI = "jevons"
-- The settings sheet's id, and the button that opens it where the chat's
-- close button sits.
local SETTINGS_SHEET = "jevonsSettings"
local SETTINGS_ACTION = "jevons.settings"
local SETTINGS_DONE = "jevons.settings.done"
local LEFT_HANDED_ACTION = "jevons.left_handed"
local LEFT_HANDED_PREF = "jevonsLeftHanded"
-- The intent that shows the home screen (Android's own names).
local ANDROID_MAIN = "android.intent.action.MAIN"
local ANDROID_HOME = "android.intent.category.HOME"
-- The surface chat.luau registers its layers on (overlay.luau): the chat's sheet.
local CHAT_SURFACE = "chat"
-- How long a toast stays, in seconds, is state.luau's; how it looks is here.
local TOAST_PADDING = { 8, 14 }
local TOAST_ERROR_BACKGROUND = "#FF3B30EB"

local function read_left_handed()
	S.left_handed = facts.setting("left_handed", LEFT_HANDED_PREF) == true
end

-- Keeps the chat open: whenever nothing else holds the screen (the pairing
-- sheet), the chat is opened again, so the app never shows an empty window.
local function keep_chat_open()
	if not S.chat and not S.pairing and not S.read_only then
		chat.open()
	end
end

function app.init(env: any)
	if identified then loaded_at = clock.wall_ms() end
	S.platform = env.platform or "ios"
	S.app_name = APP_NAME
	S.app_cli = CLI
	S.offline = "Can't reach Jevons. Check Tailscale and the Mac service."
	system.init(env, "com.canticode.jevons")
	local back_source = system.source("back")
	overlay.init({ source = back_source, watch = back_source ~= nil and system.has("watch") })
	S.device_name = if type(env.device_name) == "string" and env.device_name ~= "" then env.device_name else nil
	S.capabilities = if type(env.capabilities) == "table" then env.capabilities else nil
	S.appearance = if env.appearance == "dark" then "dark" else "light"
	S.read_only = env.read_only == true
	S.pad_id = if type(env.pad_id) == "string" then env.pad_id else nil
	pairing.retire_device_pref()
	read_left_handed()
	facts.when_ready(read_left_handed)
	facts.on_restored(read_left_handed)
	-- The row is the layout's source: a change to it from anywhere is taken at once.
	facts.on_settings(read_left_handed)
	liveloc.start()
	if host.region_watch then facts.when_ready(practice.sync) end
	facts.when_ready(nearhome.sync)
	facts.when_ready(watch.restore)
	facts.when_ready(owner_call.sync)
	-- The installed games: read at start, whatever the chat does.
	play.watch()
end

function app.save(): any
	if not viewstate.sync() then error("The open view could not be saved yet") end
	return { chat = chat.save() }
end

app.picture_write_pending = chat.picture_write_pending

function app.restore(saved: any)
	if type(saved) == "table" then
		chat.restore(saved.chat)
	end
end

function app.on_status(st: any)
	-- Both hosts replay status only after accepting init, restore and the
	-- first view. A held or rejected VM never displaces the running one.
	if loaded_at and host.pad_state then
		local ok, stored = pcall(host.pad_state, "running_bundle", { hash = bundle_hash, loaded_at = loaded_at })
		if ok and stored then loaded_at = nil end
	end
	voice.report_dictation()
	local prev = S.status
	S.status = st
	local was_unreachable = S.mac_unreachable
	S.mac_unreachable = st and (st.state == "failed" or st.state == "retry")
	if not S.mac_unreachable then
		S.mac_down_at = nil
	elseif not was_unreachable or S.mac_down_at == nil then
		S.mac_down_at = clock.uptime()
	end
	chat.on_status(prev, st)
	-- A code delivered before the service answered goes first.
	if st and st.state == "pairing_required" then
		practice.hold("This phone is not paired. Places are not being watched.")
	end
	if st and pairing.status_known(st.state) then return end
	if st and st.state == "pairing_required" then app.on_action("pairing.open", nil) end
	if st and st.state == "connected" then
		practice.release()
		keep_chat_open()
	end
end

-- The update condition's name in the shade (waitnotice) and its topic's action (contexttopics.go).
local UPDATE_WAIT = "update"
local UPDATE_TOPIC = "pad:update"
-- When the owner opened the update notification before the window was in front, and how long
-- that stays an ask (seconds).
local update_act_at: number? = nil
local UPDATE_ACT_WITHIN = 20
local share_stopped_text = "Location sharing stopped during the update."
local share_interrupted: boolean? = nil

function app.on_apk_share_stopped()
	share_interrupted = true
	-- A replacement window may close before its first view.
	facts.when_ready(function()
		if share_interrupted then
			facts.exec([[INSERT INTO pad_topic(name,title,summary,purpose) VALUES('share','Location sharing stopped',?,'warning')
				ON CONFLICT(name) DO UPDATE SET summary=excluded.summary]], {share_stopped_text})
		end
	end)
	if S.lifecycle == "active" then return end
	host.notify({
		id = "jevons-updated", title = "Location sharing stopped",
		body = "Jevons couldn’t resume the share after updating. Open Jevons to start a new share.",
		silent = true, level = "passive",
		channel = { id = "updates", name = "Updates", importance = "low", sound = false, vibration = false },
	}, function(_result: any) end)
end

-- The voice check (teach.luau) hears what the chat's events hear: the app
-- coming and going, and the device's facts becoming readable.
local chat_lifecycle, chat_changed = app.on_lifecycle, app.on_chat
-- One drive's record of what "Hey Jevons" heard, and how the sound went.
local chat_phrase, chat_car_mic = app.on_phrase, app.on_car_mic
function app.on_phrase(ev: any)
	if type(ev) == "table" and ev.stretch ~= nil then
		wakedrive.stretch(ev.stretch)
		return
	end
	chat_phrase(ev)
end
function app.on_car_mic(info: any)
	chat_car_mic(info)
	wakedrive.car_mic(info)
end
function app.on_region(event: any)
	practice.event(event)
end
function app.on_fix_watch(event: any)
	nearhome.on_fix(event)
end
function app.on_lifecycle(state: string)
	if state == "active" then play.scan() end
	in_front = state == "active"
	if state == "active" then practice.resume() nearhome.sync() end
	chat_lifecycle(state)
	watch.lifecycle(state)
	-- After the chat has heard it: a request that waited for Jevons to come in
	-- front asks whether it is (S.lifecycle, chat_events.luau).
	if state == "active" then openlink.sync() padopen.sync() wakedrive.sync() owner_call.sync() end
	applets.lifecycle(state)
	teach.on_lifecycle(state)
	if state == "active" then
		waitnotice.seen()
		local asked = update_act_at
		update_act_at = nil
		if asked and clock.uptime() - asked < UPDATE_ACT_WITHIN and host.apk_update then host.apk_update("act") end
	end
	if host.apk_update then
		local id = "jevons-updated"
		if host.apk_update().share_stopped and not share_interrupted then app.on_apk_share_stopped() end
		if state == "active" then
			host.cancel_notification(id)
		elseif state == "background" and host.apk_update().reopen and not host.apk_update().share_stopped then
			host.notify({
				id = id, title = "Jevons updated", body = "Tap to return to your conversation.",
				silent = true, level = "passive",
				channel = { id = "updates", name = "Updates", importance = "low", sound = false, vibration = false },
			}, function(result: any)
				if result.error then host.log("Return notification unavailable") end
			end)
		end
	end
end
function app.on_chat(info: any)
	facts.restore()
	chat_changed(info)
	secrets.refresh()
	stepup.refresh()
	outbound.refresh()
	-- A topic's commands can change with no conversation read to bring them
	-- (topics.refresh): without this a new block has no button until one does.
	terminal.read()
	applets.refresh()
	practice.sync()
	liveloc.sync(info)
	openlink.sync()
	padopen.sync()
	owner_call.sync()
	linkmenu.sync()
	nearhome.sync()
	teach.sync()
	play.read()
	devices.read()
	wakedrive.sync()
end
-- The voice check turned a wake away, or kept a stretch (host.takes).
function app.on_call(ev: any)
	keep_chat_open()
	if ev.state == "answered" then watch.shown(false) end
	owner_call.event(ev)
	if ev.state == "ended" or ev.state == "declined" or ev.state == "missed" then owner_call.sync() end
end

function app.on_takes(ev: any)
	teach.on_takes(ev)
end

-- A pairing code came to the host, by a link or from a device tool. The host has it; the
-- module hears only that it came ({via = "link" | "delivered", filled}).
function app.on_pairing(ev: any)
	pairing.offered(ev)
	-- Only a pairing that actually opened takes the screen; an ignored
	-- code leaves the chat, its draft and any dictation alone.
	if S.pairing and S.chat then
		chat.close()
	end
end

function app.on_open_url(url: string)
	if car.open_url(url) then
		return
	end
	if pairing.old_link(url) then
		if S.pairing and S.chat then
			chat.close()
		end
		return
	end
	-- A place in the app, named from another app (inbound.luau): a drawing's
	-- way back to its topic.
	if inbound.address(url) then
		keep_chat_open()
		inbound.open_url(url)
		return
	end
	-- Where it pointed, never what it carried: a query can hold a code or a key.
	host.log("ignored a link the Jevons app does not know: " .. string.sub(string.match(url, "^[^?#]*") or "", 1, 40))
end

function app.on_notification(id: string, ev: any?)
	keep_chat_open()
	if waitnotice.is_wait(id) then
		-- Straight to what the notification asked for, not to a card to find it on.
		local name = waitnotice.name(id)
		waitnotice.opened(name)
		if name == UPDATE_WAIT and host.apk_update then
			-- Android refuses to open another screen from a window that is not yet in front,
			-- and a tap from the shade is heard before it is. Act once the window is active.
			if S.lifecycle == "active" then
				host.apk_update("act")
			else
				update_act_at = clock.uptime()
			end
		end
		return
	end
	chat.on_notification(id, ev)
end

-- A hand-off from another app: images shared to this one join the message.
function app.on_intent(ev: any)
	keep_chat_open()
	chat.on_intent(ev)
end

local function settings_back()
	viewstate.replaced("settings")
	viewstate.replaced("settings_child")
	if S.settings and not contents.back(S.settings) then
		S.settings = nil
	end
end

overlay.layer({
	id = SETTINGS_SHEET, surface = SETTINGS_SHEET, deep = true,
	open = function() return S.settings ~= nil end,
	close = settings_back,
})

-- Escape, or "close" said: the top thing open closes. True when one did.
local function back(): boolean
	if applets.is_open() then
		applets.close()
	elseif play.is_open() then
		play.close()
	elseif devices.is_open() then
		devices.close()
	elseif watch.is_open() then
		watch.close()
	elseif inverterwifi.is_open() then
		inverterwifi.close()
	elseif teach.is_open() then
		teach.close()
	elseif S.settings then
		settings_back()
	elseif S.pairing then
		S.pairing = nil
	else
		return overlay.back("crop") or overlay.back(CHAT_SURFACE)
	end
	return true
end

function app.on_key(ev: any)
	if ev.kind == "escape" then
		back()
	end
end

-- "Press <button>", "Show topic <topic>" and the other templates of voicecmd.luau act as a tap would.
voicecmd.attach(function(id: string, value: any)
	app.on_action(id, value)
end, back)
require("turn").env.command = voicecmd.matches
require("turn").env.take_command = voicecmd.take

function app.on_action(id: string, value: any, origin: string?)
	id = topics.meant(id)
	-- Which field has the cursor (host's "<field>.focus" and ".blur").
	-- Going behind blurs it without the owner moving it: that is not kept.
	local field = string.match(id, "^(.+)%.focus$")
	if field and FOCUSABLE[field] then
		viewstate.replaced("focus")
		focused = field
	elseif focused and id == focused .. ".blur" and in_front then
		focused = nil
	end
	-- A held link, and the menu it opens.
	if linkmenu.action(id) then
		reactions.note_action(id)
		return
	end
	-- A held picture, and the menu it opens.
	if imagemenu.action(id) then
		reactions.note_action(id)
		return
	end
	if id == "share.acknowledge" then
		share_interrupted = false
		return
	end
	if id == "chat.acknowledge" and S.chat then
		S.chat.warning, S.chat.notice = nil, nil
		return
	end
	if id == "apk.act" and host.apk_update then
		host.apk_update("act")
		return
	end
	-- Starting to type or dictate puts the topic card away. Nothing is
	-- dropped here because a card is up: the card's scrim is a real layer
	-- over the transcript, so a tap on what it covers never fires, and every
	-- action that does arrive (a sheet's buttons, a re-pair, Escape) is the
	-- owner's or the app's own. An allowlist of what may pass silently broke
	-- every control it forgot (settings, secrets, pairing, 2026-12-19).
	topics.note_input(id)
	-- Settings and the other controls that never reach chat.action are
	-- still "somewhere else": the reaction rail closes, and the control
	-- does what it did.
	if reactions.action(id, value) then
		return true
	end
	reactions.note_action(id)
	if owner_call.action(id) then
		return
	elseif active.action(id) then
		return
	elseif id == "jevons.focus" then
		host.field("chat.draft", { command = "focus" })
		return
	elseif id == "chat.reconnect" then
		host.retry()
		return
	elseif id == "jevons.back" then
		app.on_key({ kind = "escape" })
		return
	elseif id == SETTINGS_ACTION or id == "voice.settings" then
		viewstate.replaced("settings")
		viewstate.replaced("settings_child")
		S.settings = { section = if id == "voice.settings" then id else nil }
		if voice.available() then
			voice.refresh_settings()
		end
		return
	elseif id == SETTINGS_SHEET .. ".dismiss" or id == "settings.back" or id == "voice.voices.back" then
		settings_back()
		return
	elseif id == "voice.voices" and S.settings then
		S.settings.child = {
			title = "Voices",
			back = { type = "button", id = "voice.voices.back", title = "Back", label = "Back to the voice settings" },
		}
		voice.action(id)
		return
	elseif S.settings and string.sub(id, 1, #"settings.section.") == "settings.section." then
		viewstate.replaced("settings")
		viewstate.replaced("settings_child")
		S.settings.section, S.settings.child = id, nil
		return
	elseif id == SETTINGS_DONE then
		viewstate.replaced("settings")
		viewstate.replaced("settings_child")
		S.settings = nil
		return
	elseif learned.action(id, value) then
		return
	elseif ears.action(id, value) then
		return
	elseif car.action(id, value) or carchime.action(id) then
		return
	elseif teach.action(id, value) then
		return
	elseif practice.action(id) or liveloc.action(id, value) or nearhome.action(id) or voicebudget.action(id) then
		return
	elseif id == LEFT_HANDED_ACTION then
		S.left_handed = value == true
		facts.set_setting("left_handed", S.left_handed)
		return
	elseif id == "chat.dismiss" then
		-- Back with nothing left to close dismissed the chat's sheet: the
		-- chat is the app, so on Android back leaves for the home screen, as
		-- it leaves any app, and the chat is there on return. (iOS swipes the
		-- sheet down: it comes straight back.)
		if S.platform == "android" and host.open then
			host.open({ action = ANDROID_MAIN, categories = { ANDROID_HOME }, flags = { "activity_new_task" } })
		end
		return
	elseif id == "chat.close" or id == "chat.open" then
		-- The chat is the app: it does not close.
		return
	elseif id == "pairing.open" or id == "chat.pair" then
		S.settings = nil
		if S.chat then
			chat.close()
		end
		-- A late 401 must not clear a code already entered or opened by a link.
		if not S.pairing then
			pairing.open()
		end
		return
	end
	if secrets.action(id, value) then
		return
	end
	if openlink.action(id) then
		return
	end
	if drawings.action(id, value) then
		return
	end
	if stepup.action(id) then
		return
	end
	if outbound.action(id, value) then
		return
	end
	if applets.action(id, value) then
		return
	end
	if play.action(id, value) then
		return
	end
	if devices.action(id, value) then
		return
	end
	if id == "watch.start" and owner_call.in_call() then return end
	if watch.action(id, value, origin) then
		return
	end
	if inverterwifi.action(id, value) then
		return
	end
	if pairing.action(id, value) then
		if id == "pairing.unpair" then
			S.settings = nil
			inverterwifi.unpaired()
		end
		return
	end
	chat.action(id, value)
end

-- What waits on the owner in Settings. One thing so far: an update that needs
-- them (an approval, a setting, a retry, or a prompt they dismissed) while the
-- installed build is behind the one served. Android only. It is nil once the new
-- build runs: the updater has nothing to say then (ApkUpdate.info).
local function update_waiting(): any?
	local info = if host.apk_update then host.apk_update() else nil
	if type(info) == "table" and info.behind == true and info.action ~= "" then return info end
	return nil
end

local function settings_waiting(): number
	return if update_waiting() then 1 else 0
end

-- Settings' About: what this build is, always; and, only while an update waits, the
-- notice that brings the installer back. The notice is last, where the page ends.
local function about_rows(): { any }
	local info = if host.apk_update then host.apk_update() else nil
	local facts_rows: { any } = { { type = "text", id = "about.name", text = APP_NAME, font = "headline" } }
	if type(info) == "table" and info.name then
		table.insert(facts_rows, { type = "text", id = "about.version", text = "Version " .. tostring(info.name) .. " (build " .. tostring(info.version) .. ")" })
		table.insert(facts_rows, { type = "text", id = "about.revision", text = "Revision " .. tostring(info.rev) })
	end
	if identified and type(bundle_hash) == "string" then
		table.insert(facts_rows, { type = "text", id = "about.bundle", text = "Pad bundle " .. string.sub(bundle_hash, 1, 8) })
	end
	local rows: { any } = { { type = "section", header = "This build", children = facts_rows } }
	local waiting = update_waiting()
	if waiting then
		local action = waiting.action
		local why = if action == "grant" then "Turn on “Allow from this source” for Jevons and the update installs itself."
			elseif action == "confirm" then "Android needs your approval to install it."
			elseif action == "retry" then "It could not install: " .. tostring(waiting.reason) .. "."
			else "You dismissed Android’s prompt, so it is waiting."
		table.insert(rows, {
			type = "section", header = "Update available",
			footer = "Build " .. tostring(waiting.offered) .. " is ready. This build is " .. tostring(waiting.version) .. ".",
			children = {
				{ type = "text", id = "about.update", text = why },
				{
					type = "button", id = "apk.act", style = "prominent", min_height = 48,
					title = if action == "grant" then "Open settings" elseif action == "retry" then "Try again" else "Install now",
				},
			},
		})
	end
	return rows
end

-- A heading as a link's part names it: "Voice check" is voice-check.
local function part_key(header: any): string?
	if type(header) ~= "string" then return nil end
	local key = string.gsub(string.gsub(string.lower(header), "[^%w]+", "-"), "^%-+", "")
	key = string.gsub(key, "%-+$", "")
	return if key ~= "" then key else nil
end

-- A form page's sections with the one a link asked for marked for a moment
-- (targets.luau; highlight.luau).
local SETTINGS_PLACE = "settings.part"
local function marked_parts(rows: { any }): { any }
	local shown: { any } = {}
	for _, row in rows do
		if type(row) == "table" and row.type == "section" then
			row = highlight.form(row, SETTINGS_PLACE, part_key(row.header))
		end
		table.insert(shown, row)
	end
	return shown
end

-- Settings' pages in order, as they are now: {id, key, title, badge, view,
-- parts}. key is what a link calls the page (settings/<key>), parts what it
-- can name within it ({key, title}).
local function settings_sections(): { any }
	local sections: { any } = {}
	local function group(key: string, title: string, rows: { any }, badge: number?, alias: string?)
		if #rows > 0 then
			local parts: { any } = {}
			for _, row in rows do
				local k = if type(row) == "table" and row.type == "section" then part_key(row.header) else nil
				if k then table.insert(parts, { key = k, title = row.header }) end
			end
			table.insert(sections, {
				id = "settings.section." .. key, key = alias or key, alias = key, title = title, badge = badge, parts = parts,
				view = function()
					return { type = "form", id = "settings.form." .. key, children = marked_parts(rows) }
				end,
			})
		end
	end
	if voice.available() then
		local parts: { any } = {}
		for _, p in voice.settings_parts() do table.insert(parts, { key = p.key, title = p.title }) end
		table.insert(parts, { key = "voices", title = "Voices" })
		table.insert(sections, {
			id = "voice.settings", key = "voice", title = "Voice", parts = parts,
			view = function(child: any) return voice.settings_view(child ~= nil) end,
		})
	end
	local hands = {}
	local listening = ears.section()
	if listening then table.insert(hands, listening) end
	local check = teach.row()
	if check then table.insert(hands, { type = "section", header = "Voice check", children = { check } }) end
	local driving = car.section()
	if driving then
		for _, row in carchime.settings_rows() do
			table.insert(driving.children, row)
		end
		table.insert(hands, driving)
	end
	group("calls", "Calls", owner_call.sections())
	group("hands", "Hands-free", hands, nil, "hands-free")
	group("words", "Learned words", { learned.section() })
	group("layout", "Layout", {
		{
			type = "section", header = "Controls",
			children = { { type = "toggle", id = LEFT_HANDED_ACTION, title = "Left-handed", value = S.left_handed == true } },
		},
	})
	-- A setting that could not be read or kept is said, never shown as if it were the owner's choice.
	local trouble = settings.problem()
	if trouble then
		group("storage", "Settings storage", {
			{ type = "section", header = "Settings storage", children = { { type = "text", text = trouble } } },
		})
	end
	group("connections", "Connections", { pairing.connection_section(), inverterwifi.settings_section(), devices.settings_section(stepup.settings_row(), stepup.settings_key()) })
	-- Its page is made only when it is open: the entry costs nothing to the other pages.
	table.insert(sections, {
		id = "settings.section.about", key = "about", title = "About", badge = settings_waiting(),
		parts = { { key = "this-build", title = "This build" } },
		view = function() return { type = "form", id = "settings.form.about", children = marked_parts(about_rows()) } end,
	})
	return sections
end

local function settings_sheet(): any
	return contents.sheet(S.settings, {
		id = SETTINGS_SHEET, title = "Settings", sections = settings_sections(), left = S.left_handed, platform = S.platform,
		back = { type = "button", id = "settings.back", title = "Back", label = "Back to Settings" },
		done = { type = "button", id = SETTINGS_DONE, title = "Done" },
	})
end

-- What a link can name (targets.luau), and how each is opened here.
targets.attach({
	pages = settings_sections,
	-- Settings, at a page (one of settings_sections) and a part of it.
	open_settings = function(page: any?, part: string?): boolean
		if S.pairing then return false end
		devices.close()
		S.settings = { section = if page then page.id else nil }
		highlight.clear(SETTINGS_PLACE)
		if voice.available() then voice.refresh_settings() end
		if page and part then
			if page.id == "voice.settings" then
				if part == "voices" then
					app.on_action("voice.voices", nil)
				else
					voice.settings_show(part)
				end
			else
				highlight.show(SETTINGS_PLACE, part)
			end
		end
		return true
	end,
	-- Settings, if it lies over the conversation, is put away: a place in the
	-- conversation is asked for. (A sheet the owner is doing something in is
	-- never closed for a link: padopen.luau waits for it.)
	uncover = function()
		S.settings = nil
		devices.close()
	end,
	press = function(id: string) app.on_action(id, nil) end,
})

-- What holds the screen that an agent's request must not take it from, in
-- words, or nil: pairing, or a sheet the owner is doing something in.
function padopen.held(address: string): string?
	if S.pairing then return "the pad is pairing"
	elseif applets.is_open() then return "an applet is open on the pad"
	elseif play.is_open() and address ~= "play" and not string.match(address, "^play/") and not string.match(address, "^game/") then
		return "Play is open on the pad"
	elseif watch.is_open() and address ~= "watch" and not string.match(address, "^watch/") then
		return "the camera watch is open on the pad"
	elseif inverterwifi.is_open() then return "the inverter setup is open on the pad"
	elseif teach.is_open() then return "the voice check is open on the pad"
	elseif S.read_only then return "the pad is read-only" end
	return nil
end

-- What onscreen.luau writes for agents to read (jevons pad view): the
-- bundle that drew it, and where the owner is.
onscreen.bundle = if identified and type(bundle_hash) == "string" then bundle_hash else ""
function onscreen.private(): boolean
	local c = S.chat
	return c ~= nil and c.specialist ~= nil
end
function onscreen.where(): any
	local where: any = { platform = S.platform }
	if S.settings then
		-- (contents.luau keeps the page's title beside its id.)
		local path = { "Settings" }
		if type(S.settings.section_title) == "string" then
			table.insert(path, S.settings.section_title)
		end
		if type(S.settings.child) == "table" and type(S.settings.child.title) == "string" then
			table.insert(path, S.settings.child.title)
		end
		where.settings = path
	end
	local snap = if S.chat and type(topics.snapshot) == "function" then topics.snapshot(S.chat) else nil
	if type(snap) == "table" and type(snap.id) == "string" then
		where.topic = { id = snap.id, name = tostring(snap.name or snap.title or "") }
	end
	if car.on() then
		where.car = true
	end
	return where
end
function onscreen.message(key: string): any
	local c = S.chat
	if not c or type(c.messages) ~= "table" then
		return nil
	end
	for i = #c.messages, 1, -1 do
		local m = c.messages[i]
		if tostring(m.key) == key then
			local id = if type(m.message_id) == "string" and m.message_id ~= "" then m.message_id else m.id
			return { from = m.from, text = m.text, id = id }
		end
	end
	return nil
end
function onscreen.total(): number?
	return if S.chat and type(S.chat.messages) == "table" then #S.chat.messages else nil
end
onscreen.at_end = chat.at_end

-- Where the owner is, kept so an update or a restart puts them back there
-- (viewstate.luau). In the order they are put back.
-- Settings, and its page ("open": the contents list).
viewstate.fact("settings", function(): string
	if not S.settings then return "" end
	return if type(S.settings.section) == "string" then S.settings.section else "open"
end, function(v: string): boolean
	if S.pairing then return false end
	if v ~= "" then
		S.settings = { section = if v ~= "open" then v else nil }
		if voice.available() then voice.refresh_settings() end
	end
	return true
end)
-- A page within a Settings page (the voices list).
viewstate.fact("settings_child", function(): string
	return if S.settings and S.settings.child then "voice.voices" else ""
end, function(v: string): boolean
	if S.pairing then return false end
	if v == "voice.voices" and S.settings and S.settings.section == "voice.settings" then app.on_action(v, nil) end
	return true
end)
-- A sheet over the conversation or Settings.
viewstate.fact("sheet", function(): string
	if play.is_open() then return play.view_place()
	elseif devices.is_open() then return devices.view_fact()
	-- (The sheet comes back; the camera does not start again by itself.)
	elseif watch.is_open() then return "watch"
	elseif inverterwifi.is_open() then return "inverterwifi"
	elseif teach.is_open() then return teach.view_fact() end
	return ""
end, function(v: string): boolean
	if S.pairing then return false end
	if v == "devices" or string.sub(v, 1, #"devices:") == "devices:" then
		return devices.restore_view(v)
	elseif v == "teach" or string.sub(v, 1, #"teach:") == "teach:" then
		return teach.restore_view(v)
	elseif v == "play" or string.match(v, "^play/") then
		return play.restore(v)
	elseif v == "inverterwifi" or v == "watch" then
		app.on_action(v .. ".open", nil)
	end
	return true
end)
-- The selected topic's card put away, and the topic strip opened out. (Which
-- topic is selected is the service's, topic_selected.)
viewstate.fact("topic_card", function(): string?
	local t = S.chat and S.chat.topics
	if not topics.view_ready(t) then return nil end
	if t.selected == nil or t.card ~= false then return "" end
	return "hidden:" .. tostring(t.selected.id)
end, function(v: string): boolean
	local t = S.chat and S.chat.topics
	if not topics.view_ready(t) then return false end
	if t.selected == nil then return true end
	if v == "hidden:" .. tostring(t.selected.id) then topics.hide_card() end
	return true
end)
viewstate.fact("topic_strip", function(): string?
	local t = S.chat and S.chat.topics
	if not topics.view_ready(t) then return nil end
	return if t.expanded then "expanded" else ""
end, function(v: string): boolean
	local t = S.chat and S.chat.topics
	if not topics.view_ready(t) then return false end
	if v == "expanded" and type(t.list) == "table" and #t.list > 0 then t.expanded = true end
	return true
end)
-- The cursor, given back once the field is on the screen.
viewstate.fact("focus", function(): string
	return focused or ""
end, function(v: string): boolean
	if not FOCUSABLE[v] then return true end
	if not in_front or S.settings or S.pairing or devices.is_open() or play.is_open() or teach.is_open()
		or inverterwifi.is_open() or watch.is_open() or not (S.chat and S.chat.mirror) or not host.field then return false end
	focused = v
	pcall(host.field, v, { command = "focus", restore = true })
	return true
end)

-- The message at the top of the transcript, and how far down it, where the
-- owner has scrolled away from the end (chat.luau, TRANSCRIPT_PLACE). Last:
-- it needs the conversation's rows, which nothing above waits for.
viewstate.fact("scroll", chat.place_fact, chat.place_restore)

-- The chat's close button is the Settings button here.
local function settings_in_place_of_close(list: any)
	if type(list) ~= "table" then
		return
	end
	for i, node in list do
		if type(node) == "table" and node.id == "chat.close" then
			local gear: any = { type = "button", id = SETTINGS_ACTION, icon = "gear", label = "Settings", min_width = node.min_width, min_height = node.min_height }
			-- The same room is kept whether or not anything waits, so a number's arriving moves nothing.
			-- No id on the stack: a container's id replaces its children's on the iPad.
			local waiting = settings_waiting()
			list[i] = {
				type = "zstack", align = "center", width = node.min_width or 48, height = node.min_height or 48,
				children = if waiting > 0 then { gear, contents.badge(waiting, "settings.badge") } else { gear },
			}
			-- Play's button sits beside Settings while Play is on here (play.luau).
			local games = play.button(node.min_width, node.min_height)
			if games then
				table.insert(list, i, games)
			end
			return
		end
	end
end

local function toast(): any?
	local t = S.toast
	if not t then
		return nil
	end
	-- While the composer cannot take input, only the pairing-success notice
	-- is hidden. The field says why. Any other notice, and every failure,
	-- still shows.
	if not t.error and chat.holding() ~= nil and chat.pairing_notice(t.text) then
		return nil
	end
	return {
		type = "vstack",
		max_width = "infinity",
		max_height = "infinity",
		frame_align = "bottom",
		passthrough = true,
		padding = { 0, 16, 96, 16 },
		children = {
			{
				type = "text",
				id = "toast",
				text = t.text,
				font = "caption",
				color = if t.error then "white" else "primary",
				padding = TOAST_PADDING,
				background = if t.error then TOAST_ERROR_BACKGROUND else "background",
				corner = 999,
				shadow = { radius = 4, y = 2 },
			},
		},
	}
end

-- A sheet covers the canvas the toast is drawn on. The chat has a place of
-- its own for one (its status line); any other sheet, and whatever lies over
-- the chat, has this one, under its bar. It is always in the tree, as tall
-- as what it holds, so a line arriving never rebuilds the sheet under the
-- keyboard.
local NOTICE_HEIGHT = 44
local function with_notice(node: any): any
	local t = S.toast
	node.children = {
		{
			type = "vstack",
			spacing = 0,
			max_width = "infinity",
			max_height = "infinity",
			children = {
				{
					type = "vstack",
					id = "sheetNotice",
					height = if t then NOTICE_HEIGHT else 0,
					max_width = "infinity",
					padding = { 0, 16 },
					children = {
						{
							type = "text",
							id = "sheetNoticeText",
							text = if t then t.text else "",
							font = "caption",
							color = if t and t.error then "red" else "secondary",
							lines = 2,
							max_width = "infinity",
							align = "leading",
						},
					},
				},
				table.unpack(node.children),
			},
		},
	}
	return node
end

-- Shown only for a moment: before the chat has opened, or while pairing.
local function waiting(): any
	return {
		type = "vstack",
		max_width = "infinity",
		max_height = "infinity",
		frame_align = "center",
		spacing = 12,
		children = {
			{ type = "text", id = "jevonsWaiting", text = APP_NAME, font = "title", color = "secondary" },
		},
	}
end

-- A Mac window has room for the current screen and its controls together.
-- Keep the same controls (and action ids) as the touch presentation.
local function window_content(node: any): any
	if node.type ~= "navigation" then
		return node
	end
	local bar: { any } = {}
	for _, b in node.leading or {} do
		table.insert(bar, b)
	end
	table.insert(bar, {
		type = "text", text = node.title, font = { size = 19, weight = "semibold" },
		max_width = "infinity", frame_align = "leading", align = "leading",
	})
	for _, b in node.trailing or {} do
		table.insert(bar, b)
	end
	local rows: { any } = {
		{ type = "hstack", spacing = 10, padding = { 6, 16 }, children = bar },
		{ type = "divider" },
	}
	for _, child in node.children do
		table.insert(rows, child)
	end
	return { type = "vstack", max_width = chat.window_width, max_height = "infinity", spacing = 0, children = rows }
end

-- One current fact per condition, only written at transitions. The
-- actionable controls never cross devices or come from a producer.
local last_conditions: { [string]: string } = {}
local controls: { [string]: any } = {}
-- Every name this pad may write to pad_topic. The service reads only a
-- fixed list of names too (padTopicNames), and a test holds the two together.
-- "share" is also written by on_apk_share_stopped.
local declared: { [string]: boolean } = { share = true }
local swept = false
local function condition(name: string, title: string, why: string?, purpose: string, control: any?)
	declared[name] = true
	local value = if why then title .. "\n" .. why else ""
	controls["pad:" .. name] = control
	if last_conditions[name] == value then return end
	local ok = if why then facts.exec([[INSERT INTO pad_topic(name,title,summary,purpose) VALUES(?,?,?,?)
		ON CONFLICT(name) DO UPDATE SET title=excluded.title, summary=excluded.summary, purpose=excluded.purpose
		WHERE title!=excluded.title OR summary!=excluded.summary OR purpose!=excluded.purpose]], {name,title,why,purpose})
		else facts.exec("DELETE FROM pad_topic WHERE name = ?", { name })
	if ok then last_conditions[name] = value else S.show_toast("Couldn’t save " .. title, true) end
end

-- An update that waits on the owner (a grant, an approval, a retry) is also said in the
-- shade after a short while (waitnotice.luau), so it is never only a card in an app nobody
-- opens. The card's snooze silences it. Nothing waits on iOS, which has no in-app updater.
local function update_attention()
	-- The updater shows Android's confirmation only to someone looking at Jevons, and not in car mode.
	local info = if host.apk_update then host.apk_update("car", S.in_car == true) else nil
	local action = if info then info.action else nil
	local want: any = nil
	if action == "grant" then
		want = { key = "grant", title = "Jevons can’t update yet",
			body = "Turn on “Allow from this source” for Jevons and the update installs itself. Tap to open the setting." }
	elseif action == "confirm" then
		want = { key = "confirm", title = "Approve the Jevons update",
			body = "Android needs your approval to install the new version. Tap to review it." }
	elseif action == "retry" then
		want = { key = "retry:" .. tostring(info.reason), title = "Jevons couldn’t update",
			body = tostring(info.reason) .. ". Tap to try again." }
	end
	if want then want.snooze = UPDATE_TOPIC end
	waitnotice.sync(UPDATE_WAIT, want)
end

local function pad_topics()
	if not facts.ready() or not S.chat or not S.chat.mirror then return end
	if not topics.pad_cards then return end
	local update = if host.apk_update then host.apk_update() else nil
	local action = update and update.action
	if action == "again" then action = "" end
	local grant, confirm = action == "grant", action == "confirm"
	local reason = if grant then "To update Jevons, turn on “Allow from this source”."
		elseif confirm then "Android needs your approval to update Jevons."
		elseif action and action ~= "" then "Jevons couldn’t update. " .. update.reason else nil
	condition("update", "Update Jevons", reason, "warning", {
		type = "button", id = "apk.act", style = "bordered", min_height = 48,
		title = if grant then "Open settings" elseif confirm then "Review" else "Retry",
	})
	if share_interrupted == nil then
		local existing = facts.query("SELECT name FROM pad_topic WHERE name='share'", {})
		if existing then share_interrupted = #existing > 0 end
	end
	if share_interrupted ~= nil then
		condition("share", "Location sharing stopped", if share_interrupted then share_stopped_text else nil,
			"warning", { type = "button", id = "share.acknowledge", title = "Dismiss", min_height = 48 })
	end
	local alerts = topics.alerts()
	condition("alerts", "Notifications off", if alerts then "" else nil, "warning", alerts)
	local card = liveloc.card()
	condition("location", "Location sharing", if card then "" else nil, "answer", card)
	local why, dismiss = liveloc.problem()
	condition("location-failure", "Location sharing problem", why, "warning", dismiss)
	local unsent, seen = nearhome.problem()
	condition("near-home", "Note to your wife", unsent, "warning", seen)
	condition("active", "Check activity", active.problem(), "warning", { type = "button", id = "active.open", title = "Review activity", min_height = 48 })
	local setup = inverterwifi.state().setup
	local wifi = if setup and setup.outcome ~= "" and setup.outcome ~= "done" and setup.reason ~= "" then setup.reason else nil
	condition("wifi", "Inverter Wi-Fi", wifi, "entry", { type = "button", id = "inverterwifi.open", title = "Set up Wi-Fi", min_height = 48 })
	-- A card's words are a synced row that agents can read: an unsent draft
	-- the notice quotes stays out of it, and is drawn here, on this pad.
	local private = S.chat.notice ~= nil and S.chat.notice == S.chat.private_notice
	local said = S.chat.warning or (if private then S.chat.public_notice else S.chat.notice)
	local control: any = { type = "button", id = "chat.acknowledge", title = "Dismiss", min_height = 48 }
	if private then
		control = { type = "vstack", spacing = 8, children = {
			{ type = "text", id = "chat.lost", text = S.chat.private_words, selectable = true, agent_private = true },
			control,
		} }
	end
	condition("chat", "Conversation", said, "warning", control)
	-- A condition this build no longer has (an earlier build wrote
	-- "practice") would otherwise stay on this phone for good.
	if not swept then
		local names, marks = {}, {}
		for name in declared do
			table.insert(names, name)
			table.insert(marks, "?")
		end
		table.sort(names)
		swept = facts.exec("DELETE FROM pad_topic WHERE name NOT IN (" .. table.concat(marks, ",") .. ")", names)
	end
end

-- The service retains refused words beyond the visible transcript.
-- Read the same message as Send again, including on the other pad.
function topics.submission(name: string): any?
	for _, m in compose.sent(S.chat.thread_id) do
		if m.id == name and not m.replaced and m.message_id == "" then return m end
	end
	return nil
end

topics.location_badge = liveloc.badge
topics.applet_badge = applets.badge
-- An applet's own sheet lies over the message its picture was attached to.
imagemenu.lend({ leave = applets.close })
-- The two cards with a Dismiss of their own, which tells more than the
-- topic's: a warning about who approves takes a fingerprint (stepup.luau),
-- and a message that was sent and not delivered stops being asked about
-- (outbound.luau).
function topics.own_dismiss(topic: any): boolean
	if string.match(topic.id, "^context:stepup/key%-") then return true end
	return topic.action == "outbound" and outbound.has_dismiss(topic.id)
end

function topics.body(topic: any): any?
	if car.on() then return nil end
	if topic.action == "private" then return secrets.topic(topic.id) end
	if topic.action == "stepup" then return stepup.topic(topic.id) end
	if topic.action == "outbound" then return outbound.topic(topic.id) end
	local name = string.match(topic.action, "^applet:(.+)$")
	if name then return applets.card(name) end
	local share = string.match(topic.action, "^location:(.+)$")
	if share then return liveloc.share_card(share, topic.summary) end
	local note = string.match(topic.action, "^nearhome:(.+)$")
	if note then return nearhome.card(note) end
	local budget = string.match(topic.action, "^voicebudget:(.+)$")
	if budget then return voicebudget.card(budget) end
	return controls[topic.action]
end

function app.view(): any
	secrets.begin_frame()
	deeplink.begin()
	intoview.begin()
	keep_chat_open()
	update_attention()
	active.refresh()
	pad_topics()
	local calling, in_call = owner_call.screen()
	if calling then
		watch.shown(false)
		-- Keep the chat's turn active, but render only the call over the lock screen.
		chat.present(nil)
		secrets.end_frame()
		overlay.sync()
		return onscreen.shown(voicecmd.shown({ root = calling }))
	end
	-- A hidden call panel still belongs to an active call.
	local image_menu_open = imagemenu.is_open()
	-- View routing. The address census in deeplink_test.mjs covers the factories here.
	local front: any? = pairing.sheet() or applets.sheet() or play.sheet() or devices.sheet()
	watch.shown(not in_call and front == nil and not image_menu_open and watch.is_open())
	front = front or (if not in_call then watch.sheet() else nil) or inverterwifi.sheet() or teach.sheet()
	-- The sheet watches the rows it shows for as long as it is up, and no longer (settings.luau).
	if front or not S.settings or S.settings.section ~= "voice.settings" or S.settings.child then
		voice.cancel_check()
	end
	settings.shown(S.settings ~= nil)
	if front == nil and S.settings then
		front = settings_sheet()
	end
	local driving = if front == nil then car.screen() else nil
	-- A picture being cropped is over the chat, not over Settings or a road.
	if front == nil and driving == nil then
		front = chat.crop_sheet()
	end
	-- End view routing.
	chat.transcript_shape(if front ~= nil or driving then "gone" elseif active.is_open() then "over" else "")
	liveloc.begin_view(front == nil)
	local sheet = chat.present(front)
	liveloc.end_view()
	if type(sheet) == "table" and sheet.id == "chat" and type(sheet.node) == "table" then
		sheet.node.title = APP_NAME
		settings_in_place_of_close(sheet.node.leading)
		settings_in_place_of_close(sheet.node.trailing)
		if S.platform == "ios" then
			sheet.node.hide_toolbar_group_background = true
		end
		local sc = if host.screen then host.screen() else nil
		if type(sc) == "table" and tonumber(sc.width) and tonumber(sc.height) then
			sheet.width, sheet.height = sc.width, sc.height
		end
		sheet.full_bleed = true
		-- Car mode: the chat stays presented, so a turn can start, and
		-- shows only what Jevons is doing. Nothing to read or tap, but for the
		-- way back to a call whose screen was dismissed.
		if driving then
			sheet.node.children = { driving }
			local call = owner_call.caption() or owner_call.resume_button()
			sheet.node.leading, sheet.node.trailing = if call then { call } else nil, nil
			if call then sheet.node.title = "" end
		else
			-- The heading, with the icon's place beside it, is drawn here: a
			-- host's own title has nothing beside it.
			sheet.node.title = ""
			sheet.node.leading = sheet.node.leading or {}
			if S.platform == "ios" and S.appearance == "dark" then
				-- The system draws this bar dark. The composer's stays pale.
				for _, side in { sheet.node.leading, sheet.node.trailing or {} } do
					for _, button in side do
						button.on_dark = true
						-- The Settings button sits in a stack that carries its badge.
						if button.type == "zstack" then button.children[1].on_dark = true end
					end
				end
			end
			table.insert(sheet.node.leading, owner_call.caption() or active.heading(APP_NAME, if chat.sync_line then chat.sync_line() else nil))
			-- The way into car mode, beside the heading, in a place of its own: lit
			-- while a car is connected, dim while none is (car.luau).
			local driving_button = car.button(S.platform == "ios" and S.appearance == "dark")
			if driving_button then
				icons.keep(driving_button)
				table.insert(sheet.node.leading, driving_button)
			end
			-- Last, so its coming and going moves nothing before it (active.luau).
			local signal = active.signal()
			if signal then table.insert(sheet.node.leading, signal) end
			local over = active.overlay(sheet.width)
			if over then
				sheet.covered = true
				local kids = sheet.node.children
				kids[#kids] = { type = "zstack", max_width = "infinity", max_height = "infinity", children = { kids[#kids], over } }
			end
		end
	end
	-- The menu of a held picture lies over whatever it was held on.
	if sheet and sheet.node and imagemenu.is_open() and (front ~= nil or car.screen() == nil) then
		sheet.node = imagemenu.over(sheet.node, sheet.id)
		sheet.covered = true
	end
	-- The picture's own screen has no line for a notice: it floats there.
	local said = if picture and sheet then toast() else nil
	if said then
		sheet.node = { type = "zstack", max_width = "infinity", max_height = "infinity", children = { sheet.node, said } }
	end
	if sheet and picture == nil and (if front ~= nil then S.platform ~= "mac" else sheet.covered) then
		with_notice(sheet.node)
		if sheet.id == SETTINGS_SHEET and S.platform == "android" and S.appearance == "dark" then
			sheet.node = theme.night_sheet(sheet.node)
		end
	end
	-- The chat is a sheet on the phone, so a card on the root can sit behind
	-- it. A share's question goes on the chat itself, where the owner sees it.
	if sheet and sheet.id == "chat" and type(sheet.node) == "table" and type(sheet.node.children) == "table" then
		if not topics.pad_cards then
			local card = liveloc.card()
			if card then table.insert(sheet.node.children, 1, card) end
		end
		-- A link an agent asks to open waits here for a tap, but not while
		-- driving.
		local link = if front == nil and car.screen() == nil then openlink.card() else nil
		if link then
			table.insert(sheet.node.children, 1, link)
		end
		-- An agent's secret prompt goes on the chat too, above everything,
		-- but not while driving: nothing is typed then (car.screen).
		local secret = if front == nil and car.screen() == nil then secrets.card() else nil
		if secret then
			table.insert(sheet.node.children, 1, secret)
		end
	end
	-- A Catalyst sheet floats over the window and does not track its size.
	-- The current screen belongs in the window itself, including the bar.
	local children: { any } = { waiting() }
	local commands: { any }? = nil
	if S.platform == "mac" and sheet and sheet.node then
		children[1] = window_content(sheet.node)
		commands = {}
		if sheet.id == "chat" and not sheet.covered then
			table.insert(commands, { id = "jevons.focus", title = "Focus Message", key = "l" })
			table.insert(commands, { id = "chat.send", title = "Send", key = "return", disabled = not sheet.send_ready })
			table.insert(commands, { id = SETTINGS_ACTION, title = "Settings…", key = "," })
		end
		table.insert(commands, { id = "jevons.back", title = "Back", key = "escape" })
		sheet = nil
	end
	local t = if S.platform == "mac" and front == nil then nil else toast()
	if t then
		table.insert(children, t)
	end
	local share = if front == nil and not topics.pad_cards then liveloc.overlay() else nil
	if share then
		table.insert(children, share)
	end
	secrets.end_frame()
	overlay.sync()
	local whole = icons.resolve({
		root = {
			type = "zstack",
			max_width = "infinity",
			max_height = "infinity",
			children = children,
			sheet = sheet,
			commands = commands,
		},
	})
	imagemenu.keep(whole)
	return onscreen.shown(voicecmd.shown(whole))
end

-- Every event ends by noting which layers opened or closed (overlay.luau).
local events: { string } = {}
for name, fn in app do
	if type(fn) == "function" and (string.sub(name, 1, 3) == "on_" or name == "restore") then
		table.insert(events, name)
	end
end
for _, name in events do
	local fn = app[name]
	do
		app[name] = function(...)
			local results = table.pack(fn(...))
			overlay.sync()
			viewstate.sync()
			return table.unpack(results, 1, results.n)
		end
	end
end

-- What changed outside an event (a timer, a host's answer, the device's
-- database opening) is drawn next: the view is not built before what was
-- kept is put back, nor without what it now shows being written.
do
	local view = app.view
	app.view = function(...)
		viewstate.sync()
		return view(...)
	end
end

return app
