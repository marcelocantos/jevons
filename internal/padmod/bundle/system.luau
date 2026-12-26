--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- The platform, by portable names (🎯T157).
--
-- The hosts carry the platform's facts and verbs under the platform's own
-- names and give them no meaning: a broadcast is watched by its action
-- string on Android, a notification by its NotificationCenter name on iOS,
-- a key by KEYCODE_* or a HID usage. This module is where those names are
-- mapped onto ones a feature can use on either pad. A mapping that is
-- missing here is a module publish, never an app build: add a row.
--
-- Nothing here is needed to use the host directly. A module that wants a
-- platform fact with no portable name calls host.watch, host.facts,
-- host.open or host.permission itself.

local M = {}

local platform = "ios"
local caps: { [string]: boolean } = {}

-- portable event -> where each platform reports it: {source, name?, needs?}.
-- A source with no name is one of the host's curated sources. needs names
-- the capability the host must declare to turn the event's payload into a
-- table (a BluetoothDevice, say): without it the platform has no such
-- event, so nothing subscribes to a payload the host cannot produce.
local EVENTS: { [string]: { [string]: { [any]: any } } } = {
	-- Sound is about to come out of the speaker because headphones went
	-- away: a voice conversation pauses.
	audio_noisy = {
		android = { "broadcast", "android.media.AUDIO_BECOMING_NOISY" },
		ios = { "audio", "AVAudioSessionRouteChangeNotification" },
	},
	-- A call or another app took the audio session.
	audio_interrupted = {
		android = { "audio", "focus" },
		ios = { "audio", "AVAudioSessionInterruptionNotification" },
	},
	audio_devices = { android = { "audio" }, ios = { "audio", "AVAudioSessionRouteChangeNotification" } },
	volume = { android = { "broadcast", "android.media.VOLUME_CHANGED_ACTION" } },
	headset = { android = { "broadcast", "android.intent.action.HEADSET_PLUG" } },
	screen_off = {
		android = { "broadcast", "android.intent.action.SCREEN_OFF" },
		ios = { "notification", "UIApplicationProtectedDataWillBecomeUnavailable" },
	},
	screen_on = { android = { "broadcast", "android.intent.action.SCREEN_ON" } },
	unlocked = {
		android = { "broadcast", "android.intent.action.USER_PRESENT" },
		ios = { "notification", "UIApplicationProtectedDataDidBecomeAvailable" },
	},
	timezone = {
		android = { "broadcast", "android.intent.action.TIMEZONE_CHANGED" },
		ios = { "notification", "NSSystemTimeZoneDidChangeNotification" },
	},
	locale = {
		android = { "broadcast", "android.intent.action.LOCALE_CHANGED" },
		ios = { "notification", "NSCurrentLocaleDidChangeNotification" },
	},
	-- A charger was connected or taken away. What it is (ac, usb,
	-- wireless, dock) is host.power().plugged on Android; app.on_power
	-- carries every change on both pads.
	power_connected = { android = { "broadcast", "android.intent.action.ACTION_POWER_CONNECTED" } },
	power_disconnected = { android = { "broadcast", "android.intent.action.ACTION_POWER_DISCONNECTED" } },
	-- A Bluetooth link to one device came up or went down. The device
	-- ({address, name, class = {major, device}, ...}) is
	-- ev.data.extras["android.bluetooth.device.extra.DEVICE"]. iOS shows a
	-- Bluetooth device only as an audio route.
	bluetooth_connected = {
		android = { "broadcast", "android.bluetooth.device.action.ACL_CONNECTED", needs = "bluetooth" },
	},
	bluetooth_disconnected = {
		android = { "broadcast", "android.bluetooth.device.action.ACL_DISCONNECTED", needs = "bluetooth" },
	},
	-- A device's audio profile changed state: extras carry the device and
	-- android.bluetooth.profile.extra.STATE (BluetoothProfile.STATE_*).
	bluetooth_audio = {
		android = {
			"broadcast",
			"android.bluetooth.a2dp.profile.action.CONNECTION_STATE_CHANGED",
			needs = "bluetooth",
		},
		ios = { "audio", "AVAudioSessionRouteChangeNotification" },
	},
	bluetooth_headset = {
		android = {
			"broadcast",
			"android.bluetooth.headset.profile.action.CONNECTION_STATE_CHANGED",
			needs = "bluetooth",
		},
		ios = { "audio", "AVAudioSessionRouteChangeNotification" },
	},
	bluetooth_state = { android = { "broadcast", "android.bluetooth.adapter.action.STATE_CHANGED" } },
	low_power = {
		android = { "broadcast", "android.os.action.POWER_SAVE_MODE_CHANGED" },
		ios = { "notification", "NSProcessInfoPowerStateDidChangeNotification" },
	},
	-- An app was installed, updated or removed. Android tells an app only of
	-- the packages its manifest may see.
	package_added = { android = { "broadcast", "android.intent.action.PACKAGE_ADDED" } },
	package_removed = { android = { "broadcast", "android.intent.action.PACKAGE_REMOVED" } },
	keyboard = { android = { "window" }, ios = { "window" } },
	screen = { android = { "window" }, ios = { "window" } },
	network = { android = { "network" }, ios = { "network" } },
	memory = { android = { "memory" }, ios = { "memory" } },
	clipboard = { android = { "clipboard" }, ios = { "clipboard" } },
	screenshot = { android = { "screenshot" }, ios = { "screenshot" } },
	key = { android = { "key" }, ios = { "key" } },
	back = { android = { "back" } },
	media_button = { android = { "media" }, ios = { "media" } },
	lifecycle = { android = { "lifecycle" }, ios = { "lifecycle" } },
}

-- portable permission -> the platform's name for it (host.permission).
local PERMISSIONS: { [string]: { [string]: string } } = {
	microphone = { android = "android.permission.RECORD_AUDIO", ios = "microphone" },
	notifications = { android = "android.permission.POST_NOTIFICATIONS", ios = "notifications", mac = "notifications" },
	location = { android = "android.permission.ACCESS_FINE_LOCATION", ios = "location" },
	-- Android's second location step: shares that start while the phone is locked.
	location_always = { android = "android.permission.ACCESS_BACKGROUND_LOCATION" },
	camera = { android = "android.permission.CAMERA", ios = "camera" },
	speech = { android = "android.permission.RECORD_AUDIO", ios = "speech" },
	biometrics = { android = "android.permission.USE_BIOMETRIC", ios = "faceid" },
	-- Bluetooth devices by address and their connections.
	bluetooth = { android = "android.permission.BLUETOOTH_CONNECT" },
	contacts = { android = "android.permission.READ_CONTACTS", ios = "contacts" },
}

-- portable settings pane -> what host.open is given.
local SETTINGS: { [string]: { [string]: any } } = {
	app = {
		android = { action = "android.settings.APPLICATION_DETAILS_SETTINGS", data = "" },
		ios = "app-settings:",
	},
	notifications = {
		android = {
			action = "android.settings.APP_NOTIFICATION_SETTINGS",
			extras = {},
		},
		ios = "app-settings:",
		mac = "x-apple.systempreferences:com.apple.Notifications-Settings.extension",
	},
	bluetooth = { android = { action = "android.settings.BLUETOOTH_SETTINGS" } },
	wifi = { android = { action = "android.settings.WIFI_SETTINGS" } },
	sound = { android = { action = "android.settings.SOUND_SETTINGS" } },
}

-- portable key -> each platform's name for it, as on_system and
-- host.capture_keys report it.
local KEYS: { [string]: { [string]: string } } = {
	enter = { android = "enter", ios = "keyboard_return_or_enter" },
	escape = { android = "escape", ios = "keyboard_escape" },
	tab = { android = "tab", ios = "keyboard_tab" },
	up = { android = "dpad_up", ios = "keyboard_up_arrow" },
	down = { android = "dpad_down", ios = "keyboard_down_arrow" },
	left = { android = "dpad_left", ios = "keyboard_left_arrow" },
	right = { android = "dpad_right", ios = "keyboard_right_arrow" },
	volume_up = { android = "volume_up" },
	volume_down = { android = "volume_down" },
	headset = { android = "headsethook" },
	play_pause = { android = "media_play_pause" },
	camera = { android = "camera" },
	stylus_button = { android = "stylus_button_primary" },
}

-- Haptics beyond the nine kinds host.haptic(kind) has always taken: each a
-- table host.haptic takes on a host with `haptic_patterns`.
local HAPTICS: { [string]: any } = {
	listening = { primitives = { { name = "tick" } }, pattern = { { at = 0, duration = 0.015, intensity = 0.5 } } },
	sent = { pattern = { { at = 0, duration = 0.02, intensity = 0.7 }, { at = 0.09, duration = 0.02, intensity = 1 } } },
	failed = { pattern = { { at = 0, duration = 0.18, intensity = 1 } } },
}

type Handler = (any) -> any
local handlers: { [string]: { Handler } } = {}
-- "source\0name" -> the portable events it feeds.
local routes: { [string]: { string } } = {}

local function key(source: string, name: string?): string
	return source .. "\0" .. (name or "")
end

function M.init(env: any, package_id: string?)
	platform = if type(env) == "table" and type(env.platform) == "string" then env.platform else "ios"
	caps = if type(env) == "table" and type(env.capabilities) == "table" then env.capabilities else {}
	if platform == "android" then
		-- Older hosts do not pass their installed application id.
		local id = env.application_id or package_id
		SETTINGS.app.android.data = "package:" .. id
		SETTINGS.notifications.android.extras["android.provider.extra.APP_PACKAGE"] = id
	end
	handlers = {}
	routes = {}
end

function M.platform(): string
	return platform
end

-- Whether this host declared a capability (env.capabilities).
function M.has(capability: string): boolean
	return caps[capability] == true
end

-- Where this platform reports a portable event, or nil when it has none:
-- none either when this host lacks the capability the event's payload needs.
function M.source(event: string): (string?, string?)
	local where = EVENTS[event] and EVENTS[event][platform]
	if not where or (where.needs and not M.has(where.needs)) then
		return nil, nil
	end
	return where[1], where[2]
end

-- Hears a portable event: fn(ev) with the host's own event ({source, name,
-- t, data}). Returns false when this platform has no such event or the
-- host cannot watch. A handler that returns true takes the event for
-- itself (a key is consumed, back does not leave the app).
function M.on(event: string, fn: Handler): boolean
	local source, name = M.source(event)
	if not source or not M.has("watch") then
		return false
	end
	local ok
	if source == "broadcast" or source == "notification" then
		ok = host.watch(source, name, true)
	else
		ok = host.watch(source, true)
	end
	if ok == false then
		return false
	end
	handlers[event] = handlers[event] or {}
	table.insert(handlers[event], fn)
	local k = key(source, if source == "broadcast" or source == "notification" then name else nil)
	routes[k] = routes[k] or {}
	if not table.find(routes[k], event) then
		table.insert(routes[k], event)
	end
	return true
end

-- app.on_system calls this with every event: each handler of each portable
-- event the host's event feeds is called. True when any took it.
function M.dispatch(ev: any): boolean
	if type(ev) ~= "table" then
		return false
	end
	local taken = false
	for _, k in { key(ev.source, ev.name), key(ev.source, nil) } do
		for _, event in routes[k] or {} do
			local source, name = M.source(event)
			-- A curated source carries several names: only the one mapped.
			if source == ev.source and (name == nil or name == ev.name or k == key(ev.source, ev.name)) then
				for _, fn in handlers[event] or {} do
					if fn(ev) == true then
						taken = true
					end
				end
			end
		end
	end
	return taken
end

-- A portable key name for a key event's own name, or the name as given.
function M.key(name: string): string
	for portable, by in KEYS do
		if by[platform] == name then
			return portable
		end
	end
	return name
end

-- The platform's name for a portable key (for host.capture_keys), or nil.
function M.key_name(portable: string): string?
	return KEYS[portable] and KEYS[portable][platform]
end

-- host.permission by a portable name: cb(state), state "granted",
-- "denied", "blocked" (open settings) or "undeclared".
function M.permission(name: string, request: boolean, cb: ((string) -> ())?)
	local named = PERMISSIONS[name] and PERMISSIONS[name][platform]
	if not named or not M.has("permission") then
		if cb then
			cb("undeclared")
		end
		return
	end
	host.permission(named, { request = request }, function(r: any)
		if cb then
			cb(if type(r) == "table" and type(r.state) == "string" then r.state else "denied")
		end
	end)
end

-- Opens a settings pane by a portable name; false when there is none here.
function M.open_settings(pane: string): boolean
	local target = SETTINGS[pane] and SETTINGS[pane][platform]
	if not target or not M.has("open") then
		return false
	end
	host.open(target)
	return true
end

-- The fold, in portable words: {state = "flat" | "half_open", vertical,
-- separating, bounds}, or nil on a screen that does not fold or is shut.
function M.fold(): any
	local screen = host.screen()
	local f = type(screen) == "table" and screen.fold
	if type(f) ~= "table" then
		return nil
	end
	return {
		state = if f.state == "half_opened" then "half_open" else "flat",
		vertical = f.orientation == "vertical",
		separating = f.separating == true,
		bounds = f.bounds,
	}
end

-- One of the named patterns above, where the host can play it; else the
-- nearest of the nine kinds.
function M.haptic(name: string, fallback: string?)
	local spec = HAPTICS[name]
	if spec and M.has("haptic_patterns") then
		host.haptic(spec)
	elseif fallback then
		host.haptic(fallback)
	end
end

-- Keeps the pad awake, or lets it sleep: the screen stays on while the app
-- is in front (system_ui keep_awake), and where the host has one, a partial
-- wake lock keeps listening and speaking going if the screen goes off
-- anyway. Both end when the bundle reloads or stops, so only a running
-- bundle that keeps asking holds the pad awake. Answers the host's facts:
-- {screen, cpu}.
--
-- More than one part of the pad may want it awake at once (car mode, an
-- applet, the voice), each by its own holder name: the pad stays awake
-- while any holder wants it, so one letting go never puts another to sleep.
-- A holder that is screen_only keeps the screen on while the app is in
-- front and asks nothing of the CPU: it holds nothing once the app is
-- behind or the device is locked, so it can never keep a pocket awake.
local awake_holders: { [string]: string } = {}
function M.keep_awake(on: boolean, holder: string?, screen_only: boolean?): any
	awake_holders[holder or "car"] = if on then (if screen_only then "screen" else "all") else nil
	local screen, cpu_wanted = next(awake_holders) ~= nil, false
	for _, kind in awake_holders do
		if kind == "all" then cpu_wanted = true end
	end
	-- A host without it (iOS has none) cannot keep the screen on; the wake lock,
	-- where there is one, still keeps listening and speaking going.
	local ui = if host.system_ui then host.system_ui({ keep_awake = screen }) else nil
	local cpu = false
	if M.has("wake_lock") then
		cpu = host.wake_lock(cpu_wanted) == true
	end
	return { screen = type(ui) == "table" and ui.keep_awake == true, cpu = cpu }
end

-- The Bluetooth facts (adapter, bonded devices, who is connected on each
-- audio profile) where the host reports them: cb(facts) once they are read.
-- The host reads them away from its main thread, where they can block, and
-- calls cb on it like any handler. False when this host cannot.
function M.bluetooth(cb: (any) -> ()): boolean
	if not (M.has("bluetooth") and M.has("facts_callback")) then
		return false
	end
	host.facts("bluetooth", cb)
	return true
end

-- A node tree's laid-out size, or nil on a host that cannot say: a caller
-- with a fallback checks for nil, and none should estimate where this
-- answers.
function M.measure(node: any, constraints: any?): any
	if not M.has("measure") then
		return nil
	end
	return host.measure(node, constraints or {})
end

-- The most of the screen's height a card on the chat takes.
local CARD_SHARE = 0.6

-- A card laid on the chat, in a scroll window no taller than itself nor than
-- CARD_SHARE of the viewport. The chat is a column of fixed height, which the
-- keyboard shortens: a card laid straight in it was squeezed until the field
-- being typed into had no height, and Android then took the focus and the
-- keyboard away. In a window the card keeps its height, what opening the
-- keyboard changes is the window's height alone, and its buttons can always
-- be scrolled to.
function M.window(id: string, node: any): any
	local sc = if host.screen then host.screen() else nil
	local limit = if type(sc) == "table" and type(sc.height) == "number" and sc.height > 0 then math.floor(sc.height * CARD_SHARE) else 420
	-- The chat's own margins take a little of the width: measured a little narrower, a card is
	-- measured no shorter than it is drawn.
	local width = if type(sc) == "table" and type(sc.width) == "number" and sc.width > 32 then sc.width - 32 else nil
	local icons = require("icons")
	icons.keep(node)
	icons.resolve(node)
	local size = M.measure(node, if width then { width = width } else {})
	-- A measure of nothing is no measure: a window of no height would hide the card.
	local height = if size and type(size.height) == "number" and size.height > 0 and size.height < limit then math.ceil(size.height) else limit
	return { type = "scroll", id = id, height = height, max_width = "infinity", children = { node } }
end

return M
