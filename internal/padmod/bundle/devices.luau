--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Paired devices and Revoke (docs/security/tailnet-pairing.md, "A lost or
-- stolen device"). A device's messages reach a full-access agent, so a lost
-- one is cut off at once, from another device if the Mac is not to hand.
--
-- The service lists the paired devices (paired_device) only in the chat
-- database of a device the owner named in revoke_devices. Settings shows
-- "Paired devices"; the sheet lists them and, on every one but this device,
-- a Revoke button that asks once more ("Revoke Fold?" with Revoke and Keep).
-- The second tap writes one fact, the device asked about (revoke_request:
-- a pairing id, never a token). The service answers it once (revoke_answer),
-- ending the pairing as `jevons revoke` does, and what is drawn under the
-- device is that answer. Nothing else is kept.

local facts = require("facts")
local viewstate = require("viewstate")
local S = require("state")

local M = {}

local SHEET = "devices"
local OPEN = "devices.open"
local DONE = "devices.done"
local ASK = "devices.revoke."
local SURE = "devices.sure."
local KEEP = "devices.keep"
-- The newest requests this device keeps; older ones go, and the service
-- drops its answers to them.
local KEPT = 20
local TOUCH_MIN = 44

local open = false
-- The device the owner tapped Revoke on and has not yet confirmed.
local confirming: string? = nil
-- What the replicas said at the last read: the paired devices, this
-- device's latest request and the service's answers by request id.
local list: { { id: string, name: string, self: boolean } } = {}
local latest: any = nil
local answers: { [string]: any } = {}

-- Reads the tables again. A table that is not there (an older service, or
-- a device that may not revoke) reads as empty: no entry is drawn.
function M.read()
	list, latest, answers = {}, nil, {}
	local h: any = host
	if not h.chat_query then
		return
	end
	local ok, rows = pcall(h.chat_query, "SELECT id, name, self FROM paired_device ORDER BY self DESC, name COLLATE NOCASE, id", {})
	if ok and type(rows) == "table" then
		for _, r in rows do
			if type(r.id) == "string" and r.id ~= "" and type(r.name) == "string" then
				table.insert(list, { id = r.id, name = r.name, self = r.self == 1 })
			end
		end
	end
	ok, rows = pcall(h.chat_query, "SELECT request, device, state, problem FROM revoke_answer", {})
	if ok and type(rows) == "table" then
		for _, r in rows do
			if type(r.request) == "string" then
				answers[r.request] = r
			end
		end
	end
	local mine = facts.query("SELECT id, device, at FROM revoke_request ORDER BY pk DESC LIMIT 1", {})
	if mine and mine[1] and type(mine[1].device) == "string" then
		latest = mine[1]
	end
	if confirming ~= nil then
		local still = false
		for _, d in list do
			if d.id == confirming and not d.self then
				still = true
			end
		end
		if not still then
			confirming = nil
		end
	end
end

-- The device may end another's pairing: the service listed the devices for it.
function M.available(): boolean
	return #list > 0
end

function M.is_open(): boolean
	return open
end

function M.view_fact(): string
	return if confirming then "devices:" .. confirming else "devices"
end

-- Put back the question, which still needs the owner's tap. No request is
-- written here. While the device list is unavailable, keep waiting for it.
function M.restore_view(value: string): boolean
	if not open then
		open = true
		M.read()
	end
	local target = string.match(value, "^devices:(.+)$")
	if target == nil then return true end
	if #list == 0 then return false end
	for _, d in list do
		if d.id == target and not d.self then
			confirming = target
			break
		end
	end
	return true
end

function M.close()
	open = false
	confirming = nil
	viewstate.replaced("sheet")
end

local function nameOf(id: string): string
	for _, d in list do
		if d.id == id then
			return d.name
		end
	end
	return "that device"
end

-- What the owner reads under the device they last asked about.
local function status(): (string?, boolean)
	if not latest then
		return nil, false
	end
	local a = answers[latest.id]
	if not a then
		return "Asking the Mac…", false
	elseif a.state == "revoked" then
		return "Revoked. It can no longer reach the Mac or this conversation.", false
	end
	local why = if type(a.problem) == "string" and a.problem ~= "" then a.problem else "The Mac didn't say why."
	return "Not revoked. " .. why, true
end

-- Writes the request for the device. The reply is what to tell the owner
-- when it could not be written; ok is whether it was.
function M.revoke(id: string): (boolean, string)
	if not M.available() then
		return false, "This device can't end another's pairing."
	end
	if not facts.ready() then
		return false, "This device can't ask the Mac yet."
	end
	local h: any = host
	local rid = "v" .. string.gsub(h.request_id(), "-", "")
	local ok = facts.exec("INSERT INTO revoke_request (id, device, at) VALUES (?, ?, ?)", { rid, id, facts.now_ms() })
	if not ok then
		return false, "Couldn't ask the Mac. Try again."
	end
	facts.exec("DELETE FROM revoke_request WHERE pk <= (SELECT max(pk) FROM revoke_request) - ?", { KEPT })
	M.read()
	h.invalidate()
	return true, ""
end

-- What Settings shows under Devices: the row to get here, while the service
-- lists the devices, and below it whatever else is to be said of this device
-- (extra: how its fingerprint approval stands, stepup.settings_row), and the
-- button that has this device show its own key (key: stepup.settings_key,
-- the host's drawing of it, not anything the service says). nil when there
-- is none of these.
function M.settings_section(extra: any?, key: any?): any?
	local children: { any } = {}
	if M.available() then
		table.insert(children, { type = "button", id = OPEN, title = "Paired devices…" })
	end
	if extra ~= nil then
		table.insert(children, extra)
	end
	if key ~= nil then
		table.insert(children, key)
	end
	if #children == 0 then
		return nil
	end
	return { type = "section", header = "Devices", children = children }
end

function M.action(id: string, _value: any): boolean
	if id == OPEN then
		viewstate.replaced("sheet")
		open = true
		confirming = nil
		M.read()
		return true
	elseif id == DONE or id == SHEET .. ".dismiss" then
		M.close()
		return true
	elseif id == KEEP then
		confirming = nil
		return true
	elseif string.sub(id, 1, #ASK) == ASK then
		local target = string.sub(id, #ASK + 1)
		for _, d in list do
			if d.id == target and not d.self then
				confirming = target
			end
		end
		return true
	elseif string.sub(id, 1, #SURE) == SURE then
		local target = string.sub(id, #SURE + 1)
		-- Only a device that was asked about, and is still listed.
		if confirming == target then
			confirming = nil
			local ok, said = M.revoke(target)
			if not ok then
				S.show_toast(said)
			end
		end
		return true
	end
	return false
end

function M.sheet(): any?
	if not open then
		return nil
	end
	local said, failed = status()
	local rows: { any } = {}
	for _, d in list do
		if d.self then
			table.insert(rows, { type = "text", id = "devicesSelf", text = d.name .. " (this device)" })
		elseif confirming == d.id then
			table.insert(rows, { type = "text", id = "devicesAsk." .. d.id, text = "Revoke " .. d.name .. "? It stops working at once, and its conversation is deleted.", color = "red" })
			table.insert(rows, { type = "button", id = SURE .. d.id, title = "Revoke " .. d.name, label = "Revoke " .. d.name .. " now",
				role = "destructive", style = "bordered", min_height = TOUCH_MIN })
			table.insert(rows, { type = "button", id = KEEP, title = "Keep", label = "Keep " .. d.name, style = "bordered", min_height = TOUCH_MIN })
		else
			table.insert(rows, { type = "button", id = ASK .. d.id, title = "Revoke " .. d.name, label = "Revoke " .. d.name,
				role = "destructive", style = "bordered", min_height = TOUCH_MIN })
		end
		if said and latest and latest.device == d.id then
			table.insert(rows, { type = "text", id = "devicesState." .. d.id, text = said, color = if failed then "red" else "secondary", font = { size = 13 } })
		end
	end
	-- The answer to a device that has since gone from the list still shows.
	if said and latest and nameOf(latest.device) == "that device" then
		table.insert(rows, { type = "text", id = "devicesState", text = said, color = if failed then "red" else "secondary", font = { size = 13 } })
	end
	local sections: { any } = {
		{
			type = "section",
			header = "Paired devices",
			children = rows,
		},
		{
			type = "section",
			children = { { type = "text", id = "devicesHow", text = "A paired device can talk to the agent that runs on the Mac. If one is lost, revoke it here or on the Mac with jevons revoke.", color = "secondary", font = { size = 13 } } },
		},
	}
	return {
		id = SHEET,
		node = {
			type = "navigation",
			title = "Paired devices",
			trailing = { { type = "button", id = DONE, title = "Done" } },
			children = { { type = "form", children = sections } },
		},
	}
end

return M
