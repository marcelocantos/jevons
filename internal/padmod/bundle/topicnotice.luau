--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

local request = require("exchange").request
local json = require("json")

-- The pad's topic alerts (T171). An alert is a projection of this pad's
-- chat replica, not a message that arrives and another that takes it
-- down: the shade shows one notification per topic exactly while that
-- topic has an open ask, and the whole set is reconciled whenever the
-- replica is read and again at app start. A missed callback cannot leave
-- one behind, because the next read compares the shade to the replica
-- rather than to what this process remembers posting.
--
-- An ask needs an alert while waiting_on_owner, unanswered, unsnoozed
-- and outside the shared selection. Opening the card takes that entry
-- down; closing it does not post the same ask again. The shared row wins over the previous
-- bundle's boolean. Answered only when ask_hash is non-empty and
-- equals answered_hash, and snoozed while snoozed_until is still ahead
-- of clock.wall_ms(). An empty ask_hash is not an ask.
--
-- topics.luau calls sync on each read of the list, row when it builds the
-- strip, and action for the row's button.

local clock = require("clock")
local S = require("state")
local system = require("system")
local topicpush = require("topicpush")

local M = {}

M.TURN_ON = "topics.notifications.on"

local PERMISSION_PATH = "/v1/pad/notification-permission"
-- Asking is remembered across launches. The first is T86's (push.luau):
-- an owner who was asked for an agent's push is not asked again for a
-- topic.
local ASKED_PREFS = { "jevonsPushNotificationsAsked", "jevonsTopicNotificationsAsked" }
-- How often the permission is read again: the owner can change it in the
-- system's settings at any time, and is likely to just after being told
-- it is off.
local CHECK_EVERY_OFF = 4
local CHECK_EVERY_ON = 60

-- The permission as last read (a host.permission state), what the daemon
-- was last told, and when it was last read.
local state: string? = nil
local reported: string? = nil
local checked_at = 0
local checking = false
local categories_told: string? = nil
-- The list last reconciled, so a later shown() compares the shade to it.
local last: { any }? = nil
-- A post of this title and body that has not been seen in the shade yet.
-- The same alert is not posted again while it is in flight, so a read
-- every second does not buzz again. Once the shade has shown it, a
-- dismiss sticks until the words change or the process starts again.
local inflight: { [string]: string } = {}
local seen: { [string]: string } = {}
local told_failure = false

local function can_project(): boolean
	return S.can("notifications") and host.notify ~= nil and host.cancel_notification ~= nil
end

-- An OS capability alone does not mean this service can deliver alerts.
local function alerts_available(): boolean
	return can_project() or (S.can("remote_notifications") and S.status ~= nil and S.status.remote_notifications == true)
end

local function fingerprint(spec: any): string
	return tostring(spec.title) .. "\n" .. tostring(spec.body)
end

-- Answered only when the facts say so. Without answered_hash on the row,
-- the previous bundle's list carries a boolean instead.
local function answered(topic: any): boolean
	if type(topic.answered_hash) == "string" then
		return type(topic.ask_hash) == "string" and topic.ask_hash ~= "" and topic.answered_hash == topic.ask_hash
	end
	return topic.answered == true
end

local function has_ask(topic: any): boolean
	if type(topic.ask_hash) == "string" then
		return topic.ask_hash ~= ""
	end
	return true
end

-- snoozed_until is wall-clock milliseconds, the same unit as every sqlpipe stamp.
local function snoozed(topic: any): boolean
	local until_ms = topic.snoozed_until
	return type(until_ms) == "number" and until_ms > clock.wall_ms()
end

-- A waiting question, whether or not its card is open. The card is view
-- state: opening it may take the shade entry down, and closing it must
-- not post another.
local function waiting(topic: any): boolean
	return type(topic) == "table"
		and type(topic.id) == "string"
		and topic.id ~= ""
		and topic.state == "waiting_on_owner"
		and has_ask(topic)
		and not answered(topic)
		and not snoozed(topic)
end

local function open_ask(topic: any): boolean
	return waiting(topic) and not topic.shared_open
end

local function with_facts(topic: any, row: any): any
	if type(row) ~= "table" then
		return topic
	end
	local copy: any = {}
	for k, v in topic do
		copy[k] = v
	end
	if type(row.ask_hash) == "string" then
		copy.ask_hash = row.ask_hash
	end
	if type(row.answered_hash) == "string" then
		copy.answered_hash = row.answered_hash
	end
	if type(row.snoozed_until) == "number" then
		copy.snoozed_until = row.snoozed_until
	end
	return copy
end

-- Facts from the replica when the list's objects do not carry them yet.
-- Slice 3 stores columns on `topic`. Until then each topic is JSON in
-- `topics`, and a snooze or an answer written there still counts.
local function facts_by_id(): { [string]: any }
	local out: { [string]: any } = {}
	if not host.chat_query then
		return out
	end
	local ok, rows = pcall(host.chat_query, "SELECT id, ask_hash, answered_hash, snoozed_until FROM topic", {})
	if ok and type(rows) == "table" then
		for _, row in rows do
			if type(row) == "table" and type(row.id) == "string" then
				out[row.id] = row
			end
		end
		return out
	end
	local ok_json, stored = pcall(host.chat_query, "SELECT id, topic_json FROM topics", {})
	if not ok_json or type(stored) ~= "table" then
		return out
	end
	for _, row in stored do
		if type(row) == "table" and type(row.id) == "string" and type(row.topic_json) == "string" then
			local decoded = json.decode(row.topic_json)
			if type(decoded) == "table" then
				out[row.id] = {
					ask_hash = decoded.ask_hash,
					answered_hash = decoded.answered_hash,
					snoozed_until = decoded.snoozed_until,
				}
			end
		end
	end
	return out
end

-- The Apple host reads and posts asynchronously. Only the latest replica
-- can say whether an alert is still wanted when either operation returns.
local wanted: { [string]: any } = {}
local function on_posted(id: string, spec: any, result: any)
	if not wanted[id] then
		host.cancel_notification(id)
		return
	end
	if type(result) == "table" and result.error then
		-- Remember the attempt so the next read does not ask again every second.
		inflight[id] = fingerprint(spec)
		if not told_failure then
			told_failure = true
			S.show_toast("Could not show a notification. Check Notifications in System Settings.", true)
		end
	end
end

-- The shade becomes the open asks. Same id replaces, so a changed ask
-- updates the one notification; an id the replica no longer wants is cancelled.
local function reconcile(topics: { any })
	-- The shared reader already supplies the question and its current facts
	-- in one snapshot. Only the previous reader needs a separate lookup.
	local facts: { [string]: any }? = nil
	local platform = system.platform()
	local desired: { [string]: any } = {}
	-- The card is open: the shade entry comes down, and the same question
	-- is remembered so closing the card does not post it again.
	local quiet: { [string]: string } = {}
	for _, topic in topics do
		local row = nil
		if type(topic) == "table" and topic.answered_hash == nil then
			facts = facts or facts_by_id()
			row = facts[topic.id]
		end
		local full = with_facts(topic, row)
		if waiting(full) then
			local spec = topicpush.spec(full, platform)
			if platform == "mac" then
				spec.silent = true
			end
			if full.shared_open then
				quiet[spec.id] = fingerprint(spec)
			else
				desired[spec.id] = spec
			end
		end
	end
	wanted = desired
	local ran = false
	local function apply(showing: any)
		if type(showing) ~= "table" or ran or wanted ~= desired then
			return
		end
		ran = true
		local present: { [string]: boolean } = {}
		for _, n in showing do
			if type(n) == "table" and topicpush.is_topic(n.id) then
				local spec = desired[n.id]
				if spec == nil then
					inflight[n.id] = nil
					if quiet[n.id] ~= nil then
						seen[n.id] = quiet[n.id]
					else
						seen[n.id] = nil
					end
					host.cancel_notification(n.id)
				else
					present[n.id] = true
					local fp = fingerprint(spec)
					if n.title ~= spec.title or n.body ~= spec.body then
						inflight[n.id] = fp
						seen[n.id] = nil
						host.notify(spec, function(result: any)
							on_posted(n.id, spec, result)
						end)
					else
						seen[n.id] = fp
						inflight[n.id] = nil
					end
				end
			end
		end
		for id, spec in desired do
			if not present[id] then
				local fp = fingerprint(spec)
				-- In flight, or already shown and dismissed: do not buzz again.
				if inflight[id] ~= fp and seen[id] ~= fp then
					inflight[id] = fp
					host.notify(spec, function(result: any)
						on_posted(id, spec, result)
					end)
				end
			end
		end
		local retire: { string } = {}
		for id in inflight do
			if quiet[id] ~= nil then
				seen[id] = quiet[id]
				inflight[id] = nil
				host.cancel_notification(id)
			elseif desired[id] == nil then
				table.insert(retire, id)
			end
		end
		for id in seen do
			if desired[id] == nil and inflight[id] == nil and quiet[id] == nil then
				table.insert(retire, id)
			end
		end
		for _, id in retire do
			inflight[id] = nil
			seen[id] = nil
			host.cancel_notification(id)
		end
	end
	if host.notifications then
		-- Android returns the list. iOS returns nil and calls back.
		apply(host.notifications(apply))
	else
		apply({})
	end
end

local function asked(): boolean
	if S.push_permission_asked then
		return true
	end
	for _, pref in ASKED_PREFS do
		if host.pref(pref) == true then
			return true
		end
	end
	return false
end

local function learned(now: string)
	local changed = state ~= now
	state = now
	if reported ~= now and host.pad_state then
		host.pad_state("permission", { state = now })
		reported = now
	elseif reported ~= now then
		request("POST", PERMISSION_PATH, { state = now }, function(ok)
			if ok then
				reported = now
			end
		end)
	end
	if changed and host.invalidate then
		host.invalidate()
	end
end

-- Reads the permission; asks for it when a topic is asking, it can be
-- asked for, and the owner has never been asked.
local function check(asking: boolean)
	if checking or not alerts_available() then
		return
	end
	checking = true
	checked_at = clock.uptime()
	system.permission("notifications", false, function(now: string)
		if now == "denied" and asking and not asked() then
			S.push_permission_asked = true
			for _, pref in ASKED_PREFS do
				host.set_pref(pref, true)
			end
			system.permission("notifications", true, function(after: string)
				checking = false
				learned(after)
			end)
			return
		end
		checking = false
		learned(now)
	end)
end

-- The list was read. topics: the pad's list; changed: it is not the one
-- the pad had; front: kept so callers need not change. Being in front
-- does not hide an open ask.
function M.sync(topics: { any }, changed: boolean, _front: boolean)
	local asking = false
	if type(topics) ~= "table" then
		topics = {}
	end
	for _, topic in topics do
		if open_ask(topic) then
			asking = true
			break
		end
	end
	local every = if state == "granted" then CHECK_EVERY_ON else CHECK_EVERY_OFF
	if changed or clock.uptime() - checked_at >= every then
		check(asking)
	end
	last = topics
	if can_project() then
		reconcile(topics)
	end
	if not changed then
		return
	end
	if system.platform() == "ios" and S.can("notification_actions") and host.notification_categories then
		local categories = topicpush.categories(topics)
		local ids: { string } = {}
		for _, c in categories do
			table.insert(ids, c.id)
		end
		local told = table.concat(ids, ",")
		if told ~= categories_told then
			categories_told = told
			host.notification_categories(categories)
		end
	end
end

-- The chat came to the front. The shade still follows the last replica.
function M.shown()
	if last ~= nil and can_project() then
		reconcile(last)
	end
end

-- The line that says notifications are off, with the way to turn them
-- on; nil when they are on, not yet known, or still to be asked for.
function M.row(): any?
	if not alerts_available() or (state ~= "denied" and state ~= "blocked") then
		return nil
	end
	if state == "denied" and not asked() then
		return nil -- the owner has not been asked yet: the first topic asks
	end
	return {
		type = "hstack",
		id = "topics.notifications",
		spacing = 8,
		align = "center",
		max_width = "infinity",
		padding = { 0, 12 },
		children = {
			{ type = "text", text = "Notifications are off: a topic that needs you will not reach you here.", color = "secondary", font = { size = 14 }, max_width = "infinity", frame_align = "leading" },
			{ type = "button", id = M.TURN_ON, title = "Turn on", label = "Turn on notifications", style = "borderless", min_height = 44 },
		},
	}
end

-- The row's button; true when it was this module's.
function M.action(id: string): boolean
	if id ~= M.TURN_ON or not alerts_available() then
		return false
	end
	checked_at = 0
	if state == "denied" then
		-- The system will still ask: the owner's own tap asks it.
		checking = true
		system.permission("notifications", true, function(after: string)
			checking = false
			learned(after)
		end)
	else
		system.open_settings("notifications")
	end
	return true
end

return M
