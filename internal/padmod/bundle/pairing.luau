--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Only the paired installation receives this device’s chat.
--
-- The host pairs; this module says when, and shows what came of it. A pairing
-- code and the token it is traded for never enter Luau: the code is typed into
-- a secret_field the host reads, or came to the host by a link or a device
-- tool, and host.pair answers {status = "paired", device = {id, name}} or
-- {status = "failed", http, reason} (Pairing.java, Pairing.swift).
local S = require("state")
local decide = require("decide")

local M = {}

-- The pad keeps nothing about its pairing on the device but the token (the
-- host's keystore). The device's id and the name the owner gave it, for
-- display, are a row the service writes in this device's chat database
-- (pad_device), so a rename on the Mac reaches it and no host stores it.
-- DEVICE_PREF is where an earlier bundle kept a copy: deleted when seen.
local DEVICE_PREF = "jevonsPadDevice"

-- Tailnet pairing is tried once per run before any sheet is shown.
local tailnet_tried = false

-- A delivered code that arrived while a stored token's fate was unknown (a
-- cold start reads the launch before the service has answered): used if the
-- service refuses the token, dropped if it accepts it. The host has the code;
-- this is only that there is one.
local held = false

local FIELD = "pairing.code"
local TOO_OLD = "This version of the app cannot pair. Update the app on this device, then pair it."
local NO_CODE = "Enter the code the Mac shows."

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

-- Pairing always redeems at the built-in public service. An empty sheet is
-- never the first thing shown: the owner's own devices pair over the tailnet
-- by themselves, and only a device the service does not know is asked for a code.
-- link: the host has a code from a link, which waits for the owner's tap.
function M.open(link: boolean?)
	S.connection = nil
	if not host.pair then
		S.pairing = { busy = false, too_old = true, error = TOO_OLD }
		return
	end
	if not link and not tailnet_tried then
		M.auto("tailnet")
		return
	end
	S.pairing = { link = link == true, busy = false, error = nil }
end

-- What went wrong, in words the owner can act on.
local function describe(res: any): string
	local status = tonumber(res.http) or 0
	if status == 410 then
		return "That code has expired or was already used."
	end
	if status == 403 then
		return "That code did not work: it may have expired or been used already. Run “" .. S.app_cli .. " pad pair” on your Mac for a new one."
	end
	if status == 0 or status >= 500 then
		return S.offline or "Can't reach " .. S.app_name .. ". Check your internet connection and try again."
	end
	if type(res.reason) == "string" and res.reason ~= "" then
		return res.reason
	end
	return "Pairing failed (HTTP " .. tostring(status) .. ")."
end

-- Asks the host to pair by via ("field", "link", "delivered" or "tailnet").
-- failed hears an answer that is not a pairing.
local function pair(via: string, failed: (res: any) -> ())
	local name = "this device"
	host.pair({ via = via }, function(res: any)
		if type(res) ~= "table" or res.status ~= "paired" then
			failed(if type(res) == "table" then res else {})
			return
		end
		local device: any = if type(res.device) == "table" then res.device else {}
		if type(device.name) == "string" and device.name ~= "" then name = device.name end
		S.pairing = nil
		tailnet_tried = false
		S.show_toast("Paired as " .. name)
		-- The device's id, not the name the owner gave it: this line reaches the Mac's log.
		host.event("client.paired", "pad paired", { device = device.id })
	end, function(kept: any)
		-- The token is in use at once; the Keychain or Keystore answers later, on the host's
		-- own thread (🎯T1461).
		if type(kept) == "table" and kept.stored == false then
			S.show_toast("Paired as " .. name .. " until the app quits: the Keychain would not keep the token", true)
		end
	end)
end

-- Pairs with nothing for the owner to do: with a code a device tool delivered
-- to the host, or as one of the owner's tailnet devices. No sheet; a failure
-- is said plainly, and a delivered code is replaced the next time the tool can
-- reach the device.
function M.auto(via: string)
	local delivered = via == "delivered"
	if not delivered then tailnet_tried = true end
	S.pairing = { busy = true, auto = true, was_paired = M.paired() }
	S.show_toast("Pairing…")
	pair(via, function(res)
		local status = tonumber(res.http) or 0
		if delivered then
			S.pairing = nil
			S.show_toast("Pairing didn't go through: " .. describe(res) .. " A new code will come automatically.", true)
		elseif status == 403 or status == 404 then
			-- Not one of the owner's listed devices, or no window is open:
			-- pair with a code instead.
			S.pairing = { busy = false, error = nil }
		else
			-- Transient (offline, busy service): try the tailnet again next time.
			tailnet_tried = false
			S.pairing = { busy = false, error = describe(res) }
		end
	end)
end

-- Trades the typed code, or the link's, for this pad's token. The device pairs
-- under its kind ("Mac", "iPad", a phone's model) unless the code was made with
-- a name of its own.
function M.redeem()
	local p = S.pairing
	if not p or p.busy or p.too_old then
		return
	end
	if not p.link and not p.filled then
		p.error = NO_CODE
		return
	end
	p.busy = true
	p.error = nil
	p.was_paired = M.paired()
	pair(if p.link then "link" else "field", function(res)
		local cur = S.pairing
		if not cur then return end
		cur.busy = false
		cur.error = describe(res)
		-- The service has judged the link's code, or the host has none: another is typed.
		if res.http == 400 or res.http == 403 or res.http == 410 then cur.link = false end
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
	if not host.unpair then
		S.show_toast("This version of the app cannot unpair. Update it, or run “" .. S.app_cli .. " pad revoke” on your Mac.", true)
		return
	end
	host.unpair()
	S.show_toast("This device is no longer paired")
end

-- A code came to the host from outside the app (app.on_pairing({via, filled})).
-- A link's waits for the owner's tap on Pair (🎯T174): a link any app or page can
-- open must not pair the device by itself. One a device tool delivered pairs at
-- once, unless this device is paired already: a code any app can put on an
-- intent must not disturb the working session.
function M.offered(ev: any)
	if type(ev) ~= "table" then
		return
	end
	-- A stored token the service has refused (pairing_required) does not count.
	local state = if S.status then S.status.state else nil
	local working = M.paired() and state ~= "pairing_required"
	if ev.via == "link" then
		-- A link with no code asks nothing of a paired device: any page can open one,
		-- and it must not close the chat and pair again.
		if ev.filled == true or not working then
			M.open(ev.filled == true)
		end
	elseif ev.via == "delivered" and ev.filled == true then
		if working then
			-- Not yet known whether the token still works: the code is held.
			held = state ~= "connected"
			return
		end
		M.auto("delivered")
	end
end

-- An app from before the host did the pairing hands the link over whole. Its
-- code is not read here, nor its text repeated: the app is what must change.
function M.old_link(url: string): boolean
	if not string.find(url, "^jevons[%-env]*://pair%f[%W]") then
		return false
	end
	if not M.paired() then M.open(false) end
	return true
end

-- The service has answered about the stored token: a held delivered code is
-- used when it was refused, dropped when it works. True when pairing began.
function M.status_known(state: string?): boolean
	if state == "connected" then
		held = false
	elseif state == "pairing_required" and held then
		held = false
		M.auto("delivered")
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
	local entry: { any } = {}
	if p.link then
		table.insert(entry, { type = "text", id = "pairingLink", text = "The code came with the link. Tap Pair to pair this device." })
	elseif not p.too_old then
		-- The host keeps what is typed and pairs with it: filled is all this module hears.
		table.insert(entry, {
			type = "secret_field",
			id = FIELD,
			-- Shown as it is typed: it works once, for five minutes, and is copied from a screen.
			secret = false,
			submit = true,
			placeholder = "ABCD-EFGH",
			disabled = p.busy,
		})
	end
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
			footer = if p.link or p.too_old then nil else "On your Mac, run “" .. S.app_cli .. " pad pair” and enter the code it shows here. The code works once and expires after five minutes.",
			children = entry,
		},
	}
	return {
		id = "pairing",
		node = {
			type = "navigation",
			title = "Pair this device",
			leading = { { type = "button", id = "pairing.cancel", title = "Cancel" } },
			trailing = { { type = "button", id = "pairing.submit", title = "Pair", disabled = p.busy or p.too_old == true } },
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
	elseif id == FIELD then
		local p = S.pairing
		if p then
			p.filled = value == true
			if p.filled and p.error == NO_CODE then p.error = nil end
		end
	elseif id == "pairing.submit" or id == FIELD .. ".submit" then
		M.redeem()
	elseif id == "pairing.cancel" or id == "pairing.dismiss" then
		S.pairing = nil
	else
		return false
	end
	return true
end

return M
