--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- The settings this app has, as rows (docs/design/local-config.md).
--
-- A setting's value is its `setting` row in this device's own database
-- (facts.luau), and nothing else holds it: a change is a write to that row,
-- made here at once and never waiting on the Mac, and every part that
-- shows or acts on a setting reads the row (facts.setting) and hears of a
-- change through a watch on the rows (facts.watch). sqlpipe carries the
-- device's database to the service one way, so the Mac can read what any
-- device's Settings holds at any time (`jevons pad settings`).
--
-- CATALOGUE is the one list of them. scope says whose a setting is:
--   device  this device's alone. It leaves the device only for the service
--           to read (and to give back to a wiped pad paired again under the
--           same name).
--   global  the owner's: the service takes the latest choice from whichever
--           device made it and writes it to every device's chat database,
--           and each device takes it into its own row when it is the later.
-- A credential is never a setting and never a row: the host's keystore
-- holds it, and no module reads it.
--
-- The list is written to `setting_known`, so the service knows every
-- setting a device has, whose it is, and the value that stands while it has
-- no row, without the screen being open.

local clock = require("clock")
local facts = require("facts")
local json = require("json")
local M = {}

type Entry = { name: string, scope: string, section: string, title: string, fallback: any, pref: string?, values: string? }

-- pref: where a bundle before the rows kept it (a host preference), taken
-- up once into the row and then deleted.
local CATALOGUE: { Entry } = {
	{ name = "jevonsVoiceRecognition", scope = "global", section = "Voice", title = "Where speech is recognised", fallback = "device", pref = "jevonsVoiceRecognition" },
	{ name = "jevonsVoiceFallback", scope = "global", section = "Voice", title = "When the hosted recogniser fails", fallback = "off", pref = "jevonsVoiceFallback" },
	{ name = "jevonsVoicePause", scope = "global", section = "Voice", title = "Pause that sends a dictated message (seconds; 0: only at a tap)", fallback = 3, pref = "jevonsVoicePause" },
	{ name = "jevonsHandsFreeQuiet", scope = "global", section = "Voice", title = "Hands-free ends after this much quiet (seconds; 0: never)", fallback = 0, pref = "jevonsHandsFreeQuiet" },
	{ name = "jevonsVoiceCue", scope = "global", section = "Voice", title = "Sound when listening starts and a message is sent", fallback = true, pref = "jevonsVoiceCue" },
	{ name = "jevonsVoiceSource", scope = "global", section = "Voice", title = "Where the reply voice comes from", fallback = "device", pref = "jevonsVoiceSource" },
	{ name = "jevonsVoiceHosted", scope = "global", section = "Voice", title = "The hosted reply voice", fallback = "", pref = "jevonsVoiceHosted" },
	-- "off" or "chime" ("sentence" is the next step, presence.md).
	{ name = "jevonsCarReminder", scope = "global", section = "Car mode", title = "When I get in and there is something to check", fallback = "chime" },
	{ name = "owner_call_tone", scope = "device", section = "Calls", title = "Jevons ringtone URI", fallback = "" },
	{ name = "device_voice", scope = "device", section = "Voice", title = "This device's own reply voice", fallback = "", pref = "jevonsVoiceId" },
	{ name = "mute_media", scope = "device", section = "Voice", title = "Listening also mutes media sound (Android)", fallback = false, pref = "jevonsVoiceMuteMedia" },
	{ name = "left_handed", scope = "device", section = "Layout", title = "Left-handed", fallback = false, pref = "jevonsLeftHanded" },
	{ name = "jevonsHandsFree", scope = "device", section = "", title = "Hands-free mode as it was left (off, on, held)", fallback = "off" },
	{ name = "barge_in", scope = "device", section = "", title = "The owner may break in on a spoken reply", fallback = true, pref = "jevonsVoiceBargeIn" },
	{ name = "jevonsVoiceMicOverBluetooth", scope = "device", section = "", title = "The microphone stays open through replies over Bluetooth", fallback = true, pref = "jevonsVoiceMicOverBluetooth" },
	{ name = "jevonsVoiceMicRaw", scope = "device", section = "", title = "The microphone without echo cancelling", fallback = false, pref = "jevonsVoiceMicRaw" },
	{ name = "notification_permission_asked", scope = "device", section = "", title = "The owner was asked to allow notifications", fallback = false },
}

M.CATALOGUE = CATALOGUE

-- The catalogue's entry for a setting, or nil for a name it does not have.
function M.entry(name: string): Entry?
	for _, e in CATALOGUE do
		if e.name == name then return e end
	end
	return nil
end

local function encode(value: any): string
	if type(value) == "string" then
		return '"' .. string.gsub(value, '[%c"\\]', function(c: string): string
			return string.format("\\u%04x", string.byte(c))
		end) .. '"'
	end
	return tostring(value)
end

-- What could not be done at the last start, in words, or nil. Settings says
-- it (M.problem), and the next start tries again.
local problem: string? = nil

-- Writes the catalogue to setting_known: only the rows that differ, so a
-- start with nothing new writes nothing and sends nothing.
local function publish(): boolean
	local rows = facts.query("SELECT name, scope, section, title, fallback FROM setting_known", {})
	if rows == nil then return false end
	local have: { [string]: any } = {}
	for _, r in rows do
		have[r.name] = r
	end
	local ok = true
	for _, e in CATALOGUE do
		local h = have[e.name]
		have[e.name] = nil
		local fallback = encode(e.fallback)
		if h and h.scope == e.scope and h.section == e.section and h.title == e.title and h.fallback == fallback then
			continue
		end
		ok = facts.exec([[INSERT INTO setting_known (name, scope, section, title, fallback, at) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(name) DO UPDATE SET scope = excluded.scope, section = excluded.section, title = excluded.title,
			fallback = excluded.fallback, at = excluded.at]], { e.name, e.scope, e.section, e.title, fallback, facts.choice_ms() }) and ok
	end
	for name in have do
		ok = facts.exec("DELETE FROM setting_known WHERE name = ?", { name }) and ok
	end
	return ok
end

-- Moves every setting an earlier bundle kept in a host preference into its
-- row, and deletes the preference once the row is read back holding it.
-- A setting that already has a row keeps the row: the preference is the
-- older of the two, and only goes. Run at every start, it finds nothing
-- the second time. Returns how many it moved, and whether all went well.
local function adopt(): (number, boolean)
	if not (host.pref and host.set_pref) then return 0, true end
	local moved, ok = 0, true
	for _, e in CATALOGUE do
		local pref = e.pref
		if pref == nil then continue end
		local old = host.pref(pref)
		if old == nil then continue end
		local rows = facts.query("SELECT value FROM setting WHERE name = ?", { e.name })
		if rows == nil then
			ok = false
			continue
		end
		if rows[1] == nil then
			if not facts.set_setting(e.name, old) then
				ok = false
				continue
			end
			rows = facts.query("SELECT value FROM setting WHERE name = ?", { e.name })
			local row: any = if rows then rows[1] else nil
			if row == nil or json.decode(row.value) ~= old then
				ok = false
				continue
			end
			moved += 1
		end
		host.set_pref(pref, nil)
	end
	return moved, ok
end

-- How long a start that failed is left before it is tried again, in seconds:
-- the sheet asks at every frame it draws, and a store that refuses refuses
-- the same way each time.
local RETRY_S = 30
local retry_at = 0
local started = false
local function start()
	if started then return end
	started = true
	retry_at = clock.uptime() + RETRY_S
	local moved, adopted = adopt()
	local published = publish()
	if moved > 0 then
		host.event("client.settings", "moved " .. moved .. " settings from this device's old preferences into rows", {})
	end
	if not (adopted and published) then
		started = false
		local why = if not adopted then "could not move an old setting into this device's storage" else "could not list this device's settings"
		if problem ~= why then
			host.event("client.error", why, {})
		end
		problem = why
	else
		problem = nil
	end
	host.invalidate()
end
facts.once_ready(start)

-- Why a setting may not be what the owner left, in words, or nil: for the
-- Settings sheet to say. Asking tries again.
function M.problem(): string?
	if problem ~= nil and facts.ready() and clock.uptime() >= retry_at then
		start()
	end
	local stored = facts.problem()
	if stored ~= nil then
		return stored
	end
	if facts.unkept() then
		return "A change to a setting could not be kept on this device. It lasts until Jevons restarts."
	end
	return if problem ~= nil then "Some settings could not be read from this device's storage. Close and open Jevons to try again." else nil
end

-- MARK: The Settings sheet's watch

-- What Settings shows of this device's own tables. The sheet watches them
-- for as long as it is up, so a change made anywhere (here, by the host, or
-- on another device and put back here) is on the sheet at once; the watches
-- end when it goes. M.shown is called from wherever the sheet's being up is
-- decided, with whether it is.
local SHOWN = {
	"SELECT name, value FROM setting",
	"SELECT listening FROM ears",
	"SELECT muted FROM output_mute",
	"SELECT phrase, enabled, fitted_at FROM voice_check",
	"SELECT id, name, counts FROM car_flag",
	"SELECT choice, expires_at FROM car_override",
}
local shown: { number }? = nil

function M.shown(up: boolean)
	if up and shown == nil then
		local held = {}
		for _, sql in SHOWN do
			table.insert(held, facts.watch(sql, function(_rows: { any })
				host.invalidate()
			end))
		end
		shown = held
	elseif not up and shown ~= nil then
		for _, n in shown do
			facts.unwatch(n)
		end
		shown = nil
	end
end

-- Whether the sheet's watches stand (for tests and the pad's own account).
function M.watching(): boolean
	return shown ~= nil
end

return M
