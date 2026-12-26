--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

local facts = require("facts")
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
-- and outside the shared selection. So does a card of the service's that
-- waits for the owner (card_waits). Opening the card takes that entry
-- down; closing it does not post the same ask again. The shared row wins over the previous
-- bundle's boolean. Answered only when ask_hash is non-empty and
-- equals answered_hash, and snoozed while snoozed_until is still ahead
-- of clock.wall_ms(). An empty ask_hash is not an ask.
--
-- An alert buzzes once per topic and words (alerted.luau): what this
-- device has raised is its own fact, so a fresh process (a new bundle, a
-- process the system ended, a wake push) does not raise every open
-- question again. A dismissed alert stays dismissed until its words change
-- or the topic stops needing the owner.
--
-- topics.luau calls sync on each read of the list, row when it builds the
-- strip, and action for the row's button.

local alerted = require("alerted")
local clock = require("clock")
local held = require("held")
local S = require("state")
local system = require("system")
local topicpush = require("topicpush")

local M = {}

M.TURN_ON = "topics.notifications.on"

local PERMISSION_PATH = "/v1/pad/notification-permission"
-- Asking is remembered across launches, as a fact of the device. The first
-- pref is T86's (push.luau): an owner who was asked for an agent's push is
-- not asked again for a topic. The prefs are where earlier bundles kept it:
-- facts.flag takes them up once and deletes them.
local ASKED_FLAG = "notification_permission_asked"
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
-- every second does not buzz again. Once raised, a dismiss sticks until
-- the words change (alerted.luau), whatever restarts in between.
local inflight: { [string]: string } = {}
local told_failure = false
-- A reconcile is waiting for the device's tables to say what was raised.
local awaiting_known = false

local function can_project(): boolean
	return S.can("notifications") and host.notify ~= nil and host.cancel_notification ~= nil
end

-- An OS capability alone does not mean this service can deliver alerts.
local function alerts_available(): boolean
	return can_project() or (S.can("remote_notifications") and S.status ~= nil and S.status.remote_notifications == true)
end

local function fingerprint(spec: any): string
	return alerted.revision(tostring(spec.title) .. "\n" .. tostring(spec.body))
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
-- A card the service holds (held.luau) is asleep with no time of its own.
local function snoozed(topic: any): boolean
	local until_ms = topic.snoozed_until
	return topic.held == true or (type(until_ms) == "number" and until_ms > clock.wall_ms())
end

-- A card the service raised (context:) that waits for the owner: an
-- approval, a message to send, a private or a T3 request, or a warning. It
-- is never waiting_on_owner, so without this it reaches the replica and
-- says nothing (an approval, 2026-12-25). A device's own conditions
-- (context:pad/) are waitnotice's. The closed-app wake holds the same rule
-- (alertFacts, wake.go), both by testdata/card-alerts.json.
local function card_waits(topic: any): boolean
	if not topic.ephemeral or string.sub(topic.id, 1, 8) ~= "context:" or string.sub(topic.id, 1, 12) == "context:pad/" then
		return false
	end
	local severity = topic.severity
	return severity == "warning" or severity == "critical"
		or ((topic.purpose == "answer" or topic.purpose == "entry") and severity ~= "info")
end

-- A waiting question or card, whether or not it is open. The card is view
-- state: opening it may take the shade entry down, and closing it must
-- not post another.
local function waiting(topic: any): boolean
	if type(topic) ~= "table" or type(topic.id) ~= "string" or topic.id == "" or snoozed(topic) then
		return false
	end
	return card_waits(topic) or topic.state == "waiting_on_owner" and has_ask(topic) and not answered(topic)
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
	copy.held = row.held == true
	return copy
end

-- Facts from the replica when the list's objects do not carry them yet
-- (the columns of `topic`).
local function facts_by_id(): { [string]: any }
	local out: { [string]: any } = {}
	if not host.chat_query then
		return out
	end
	local ok, rows = pcall(host.chat_query, "SELECT id, ask_hash, answered_hash, snoozed_until FROM topic", {})
	if ok and type(rows) == "table" then
		local holds = held.holds(clock.wall_ms())
		for _, row in rows do
			if type(row) == "table" and type(row.id) == "string" then
				row.held = holds[row.id] ~= nil
				out[row.id] = row
			end
		end
		return out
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
		-- Remember the attempt so the next read does not ask again every second,
		-- but not as raised: the next process tries again.
		inflight[id] = fingerprint(spec)
		alerted.forget(id)
		if not told_failure then
			told_failure = true
			S.show_toast("Could not show a notification. Check Notifications in System Settings.", true)
		end
	end
end

-- A card the car's chime stands for (carchime.luau) is posted without
-- sound or buzz, on a channel of its own: Android's silent flag does not
-- quiet a notification's first post.
local FOLDED_CHANNEL = { id = "topics.folded", name = "Cards the car chime stands for", importance = "low", sound = false, vibration = false }
local function post(id: string, spec: any): boolean
	local gate = (S :: any).alert_gate
	local how = if gate then gate(id) else nil
	if how == "wait" then
		return false
	end
	local out = spec
	if how == "silent" then
		out = table.clone(spec)
		out.silent, out.channel = true, FOLDED_CHANNEL
	end
	host.notify(out, function(result: any)
		on_posted(id, spec, result)
	end)
	return true
end

-- The shade becomes the open asks. Same id replaces, so a changed ask
-- updates the one notification; an id the replica no longer wants is cancelled.
local function reconcile(topics: { any })
	if not alerted.known() then
		-- Until this device can say what it already raised, it raises nothing:
		-- a fresh process would otherwise raise every open question again.
		if not awaiting_known then
			awaiting_known = true
			alerted.when_known(function()
				awaiting_known = false
				if last ~= nil and can_project() then
					reconcile(last)
				end
			end)
		end
		return
	end
	-- The shared reader already supplies the question and its current facts
	-- in one snapshot. Only the previous reader needs a separate lookup.
	local current_facts: { [string]: any }? = nil
	local platform = system.platform()
	local desired: { [string]: any } = {}
	-- The card is open: the shade entry comes down, and the same question
	-- is remembered so closing the card does not post it again.
	local quiet: { [string]: string } = {}
	for _, topic in topics do
		local row = nil
		if type(topic) == "table" and topic.answered_hash == nil then
			current_facts = current_facts or facts_by_id()
			row = current_facts[topic.id]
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
						alerted.mark(n.id, quiet[n.id])
					else
						alerted.forget(n.id)
					end
					host.cancel_notification(n.id)
				else
					present[n.id] = true
					local fp = fingerprint(spec)
					if n.title ~= spec.title or n.body ~= spec.body then
						if post(n.id, spec) then
							inflight[n.id] = fp
							alerted.mark(n.id, fp)
						end
					else
						alerted.mark(n.id, fp)
						inflight[n.id] = nil
					end
				end
			end
		end
		for id, spec in desired do
			if not present[id] then
				local fp = fingerprint(spec)
				-- In flight, or already raised and dismissed: do not buzz again.
				if inflight[id] ~= fp and not alerted.raised(id, fp) and post(id, spec) then
					inflight[id] = fp
					alerted.mark(id, fp)
				end
			end
		end
		local retire: { string } = {}
		for id in inflight do
			if quiet[id] ~= nil then
				alerted.mark(id, quiet[id])
				inflight[id] = nil
				host.cancel_notification(id)
			elseif desired[id] == nil then
				table.insert(retire, id)
			end
		end
		for _, id in alerted.ids() do
			if topicpush.is_topic(id) and desired[id] == nil and inflight[id] == nil and quiet[id] == nil then
				table.insert(retire, id)
			end
		end
		for _, id in retire do
			inflight[id] = nil
			alerted.forget(id)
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
	if facts.flag(ASKED_FLAG, ASKED_PREFS) then
		S.push_permission_asked = true
		return true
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
			facts.set_setting(ASKED_FLAG, true)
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

-- An alert that waited is raised now (carchime.luau).
;(S :: any).alerts_again = M.shown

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
