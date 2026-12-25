--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Only the paired installation receives this device’s chat.
local S = require("state")
local decide = require("decide")

local M = {}

-- The pad keeps nothing about its pairing on the device but the token (the
-- host's keystore). The device's id and the name the owner gave it, for
-- display, are a row the service writes in this device's chat database
-- (pad_device), so a rename on the Mac reaches it and no host stores it.
-- DEVICE_PREF is where an earlier bundle kept a copy: deleted when seen.
local DEVICE_PREF = "jevonsPadDevice"

local prefix = "jevons://pair?"
-- What a host makes of a code a device tool (Spyder) put in its launch
-- environment. No outside link can carry this scheme: the app does not
-- register it, so only the host itself hands it over.
local env_prefix = "jevons-env://pair?"

-- Tailnet pairing is tried once per run before any sheet is shown.
local tailnet_tried = false

-- A delivered code that arrived while a stored token's fate was unknown (a
-- cold start reads the launch before the service has answered): used if the
-- service refuses the token, dropped if it accepts it.
local held_code: string? = nil

function M.paired(): boolean
	return host.connection().has_pad_token == true
end

-- {id, name} of the device this pad paired as, when it remembers one.
function M.device(): any?
	if not host.chat_query then
		return nil
	end
	local ok, rows = pcall(host.chat_query, "SELECT id, name FROM pad_device WHERE pk = 1", {})
	local d: any = if ok and type(rows) == "table" then rows[1] else nil
	return if type(d) == "table" and type(d.name) == "string" and d.name ~= "" then d else nil
end

-- An earlier bundle's copy of the device on this device is not needed: the
-- service's row says it. Called once at the start.
function M.retire_device_pref()
	if host.pref and host.set_pref and host.pref(DEVICE_PREF) ~= nil then
		host.set_pref(DEVICE_PREF, nil)
	end
end

local function trim(s: string): string
	return (string.gsub(s, "^%s*(.-)%s*$", "%1"))
end

-- Pairing always redeems at the built-in public service. An empty sheet is
-- never the first thing shown: the owner's own devices pair over the tailnet
-- by themselves, and only a device the service does not know is asked for a code.
function M.open(code: string?)
	S.connection = nil
	if (code == nil or code == "") and not tailnet_tried then
		tailnet_tried = true
		M.auto(nil)
		return
	end
	S.pairing = { code = code or "", busy = false, error = nil }
end

-- What went wrong, in words the owner can act on.
local function describe(res: any, status: number): string
	if status == 410 then
		return "That code has expired or was already used."
	end
	if status == 403 then
		return "That code did not work: it may have expired or been used already. Run “" .. S.app_cli .. " pad pair” on your Mac for a new one."
	end
	if status == 0 or status >= 500 or string.find(tostring(res), "^%s*<") then
		return S.offline or "Can't reach " .. S.app_name .. ". Check your internet connection and try again."
	end
	if type(res) == "string" and res ~= "" then
		return res
	end
	return "Pairing failed (HTTP " .. tostring(status) .. ")."
end

-- The service answered a pairing with this pad's token and device.
local function accepted(res: any)
	-- The code is spent, so the token is kept first. It is in use at once; the Keychain
	-- or Keystore write, which takes about half a second on a freshly wiped device while
	-- a handler has 250 ms, finishes on the host's own thread and tells the callback how
	-- it went (🎯T1461). Nothing below waits for it.
	local name = tostring(res.device.name or "this device")
	host.set_pad_token(res.token, function(kept: any)
		if type(kept) == "table" and kept.stored == false then
			S.show_toast("Paired as " .. name .. " until the app quits: the Keychain would not keep the token", true)
		end
	end)
	S.pairing = nil
	tailnet_tried = false
	S.show_toast("Paired as " .. name)
	-- The device's id, not the name the owner gave it: this line reaches the Mac's log.
	host.event("client.paired", "pad paired", { device = res.device.id })
end

local function usable(res: any): boolean
	return type(res) == "table" and type(res.token) == "string" and type(res.device) == "table"
end

-- Pairs with nothing for the owner to do: with a code a device tool delivered,
-- or, with no code, as one of the owner's tailnet devices. No sheet; a failure
-- is said plainly, and a delivered code is replaced the next time the tool can
-- reach the device.
function M.auto(code: string?)
	local delivered = code ~= nil and code ~= ""
	S.pairing = { code = code or "", busy = true, auto = true, was_paired = M.paired() }
	S.show_toast("Pairing…")
	local path = if delivered then "/v1/pad/pair" else "/v1/pad/pair/tailnet"
	host.request("POST", path, { code = if delivered then trim(code :: string) else nil, pad = S.pad_id, name = S.device_name }, function(ok, res, status)
		if ok and usable(res) then
			accepted(res)
			return
		end
		if delivered then
			S.pairing = nil
			S.show_toast("Pairing didn't go through: " .. describe(res, status) .. " A new code will come automatically.", true)
		elseif status == 403 or status == 404 then
			-- Not one of the owner's listed devices, or no window is open:
			-- pair with a code instead.
			S.pairing = { code = "", busy = false, error = nil }
		else
			-- Transient (offline, busy service): try the tailnet again next time.
			tailnet_tried = false
			S.pairing = { code = "", busy = false, error = describe(res, status) }
		end
	end)
end

-- Trades the typed code for this pad's token.
function M.redeem()
	local p = S.pairing
	if not p or p.busy then
		return
	end
	local code = trim(p.code or "")
	if code == "" then
		p.error = "Enter the code the Mac shows."
		return
	end
	p.busy = true
	p.error = nil
	p.was_paired = M.paired()
	-- The device pairs under its kind ("Mac", "iPad", a phone's model)
	-- unless the code was made with a name of its own.
	host.request("POST", "/v1/pad/pair", { code = code, pad = S.pad_id, name = S.device_name }, function(ok, res, status)
		local cur = S.pairing
		if not ok or not usable(res) then
			if cur then
				cur.busy = false
				cur.error = describe(res, status)
			end
			return
		end
		accepted(res)
	end)
end

-- A handler was stopped (app.on_module_failure). When it was the one waiting for the
-- service to redeem the code, the sheet must not stay on "Pairing…" for good (🎯T1461): if
-- the token had already been kept the pairing is done, and if not the owner is told and
-- can try again.
function M.interrupted(info: any)
	local p = S.pairing
	if not p or not p.busy or type(info) ~= "table" or info.handler ~= "callback" then
		return
	end
	p.busy = false
	if M.paired() and not p.was_paired then
		S.pairing = nil
		S.show_toast("Paired")
		return
	end
	if p.auto then
		S.pairing = nil
		tailnet_tried = false
		S.show_toast("Pairing was interrupted. It will be tried again automatically.", true)
		return
	end
	p.error = "Pairing was interrupted. Tap Pair to try again; if the code no longer works, run “" .. S.app_cli .. " pad pair” on your Mac for a new one."
end

-- Forgets the token here. The daemon keeps the device until the owner
-- revokes it on the Mac (`jevons pad revoke`).
function M.unpair()
	tailnet_tried = false
	host.set_pad_token(nil)
	S.show_toast("This device is no longer paired")
end

local function unescape(s: string): string
	s = string.gsub(s, "+", " ")
	return (string.gsub(s, "%%(%x%x)", function(hex)
		return string.char(tonumber(hex, 16) :: number)
	end))
end

-- A pairing link supplies only a code. Legacy daemon fields are ignored;
-- a link can never change the service this pad talks to. The code is put
-- in the sheet and the owner taps Pair (🎯T174): a link any app or page can
-- open must not pair the device by itself.
function M.open_url(url: string): boolean
	local from_env = string.sub(url, 1, #env_prefix) == env_prefix
	if not from_env and string.sub(url, 1, #prefix) ~= prefix then
		return false
	end
	local fields: { [string]: string } = {}
	for k, v in string.gmatch(string.sub(url, #(if from_env then env_prefix else prefix) + 1), "([^&=]+)=([^&]*)") do
		fields[unescape(k)] = unescape(v)
	end
	-- A stored token the service has refused (pairing_required) does not count.
	local state = if S.status then S.status.state else nil
	if from_env and M.paired() and state ~= "pairing_required" then
		if state ~= "connected" and fields.code and fields.code ~= "" then
			-- Not yet known whether the token still works: hold the code.
			held_code = fields.code
		end
		-- Already paired: a delivered code (or one any app put on an intent)
		-- must not disturb the working session.
		return true
	end
	if from_env and fields.code and fields.code ~= "" then
		M.auto(fields.code)
	else
		M.open(fields.code)
	end
	return true
end

-- The service has answered about the stored token: a held delivered code is
-- used when it was refused, dropped when it works. True when pairing began.
function M.status_known(state: string?): boolean
	local code = held_code
	if state == "connected" then
		held_code = nil
	elseif state == "pairing_required" and code then
		held_code = nil
		M.auto(code)
		return true
	end
	return false
end

-- The connection sheet's section about this device's pairing.
function M.connection_section(): any
	if M.paired() then
		local d = M.device()
		local title = if d and d.name then "Paired as " .. tostring(d.name) else "Paired"
		return {
			type = "section",
			header = "This device",
			footer = "Unpair to forget the pairing on this device. To cut this device off for good, run “" .. S.app_cli .. " pad revoke” on your Mac.",
			children = {
				{ type = "label", id = "pairedAs", icon = "done", title = title },
				decide.row({
					{ type = "button", id = "pairing.open", title = "Pair again…", style = "bordered" },
					{ type = "button", id = "pairing.unpair", title = "Unpair", role = "destructive", style = "bordered" },
				}),
			},
		}
	end
	return {
		type = "section",
		header = "This device",
		footer = "Pairing lets this device chat with the maintainer, and keeps it working when the daemon requires paired devices.",
		children = {
			{ type = "button", id = "pairing.open", title = "Pair this device…" },
		},
	}
end

-- The pairing sheet while open. An automatic pairing shows none.
function M.sheet(): any?
	local p = S.pairing
	if not p or p.auto then
		return nil
	end
	local entry: { any } = {
		{
			type = "text_field",
			id = "pairing.code",
			value = p.code,
			placeholder = "ABCD-EFGH",
			mono = true,
			autocapitalize = false,
			disabled = p.busy,
		},
	}
	if p.busy then
		table.insert(entry, { type = "progress", id = "pairingBusy", title = "Pairing…" })
	end
	if p.error then
		table.insert(entry, { type = "text", id = "pairingError", text = p.error, font = "caption", color = "red" })
	end
	local sections: { any } = {
		{
			type = "section",
			header = "Pairing code",
			footer = "On your Mac, run “" .. S.app_cli .. " pad pair” and enter the code it shows here. The code works once and expires after five minutes.",
			children = entry,
		},
	}
	return {
		id = "pairing",
		node = {
			type = "navigation",
			title = "Pair this device",
			leading = { { type = "button", id = "pairing.cancel", title = "Cancel" } },
			trailing = { { type = "button", id = "pairing.submit", title = "Pair", disabled = p.busy } },
			children = { { type = "form", children = sections } },
		},
	}
end

-- A widget fired; true when it was one of this module's.
function M.action(id: string, value: any): boolean
	if id == "pairing.open" then
		M.open()
	elseif id == "pairing.unpair" then
		M.unpair()
	elseif id == "pairing.code" then
		if S.pairing then
			S.pairing.code = tostring(value or "")
			S.pairing.error = nil
		end
	elseif id == "pairing.submit" or id == "pairing.code.submit" then
		M.redeem()
	elseif id == "pairing.cancel" or id == "pairing.dismiss" then
		S.pairing = nil
	else
		return false
	end
	return true
end

return M
