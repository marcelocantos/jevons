--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- A condition on this pad that waits for the owner, said out loud.
--
-- A card in the topic strip is passive: it is seen only by someone who opens
-- the app. The Fold sat on build 521 for hours, 22 Dec 2026, because "Install
-- unknown apps" was never granted and the only sign was such a card. A
-- condition that cannot go on without the owner (a grant, an approval, a
-- retry) therefore also posts a notification, once it has waited a short
-- while and the owner is not in the app. A tap opens straight to the action
-- (jevons.luau runs it). The notification goes when the condition does, when
-- the owner opens the app, or while the owner has snoozed the topic.
--
-- Nothing is stored: the condition is recomputed from the host on every
-- view, and a restart starts the short wait again, which re-posts a
-- condition still unmet. The one notification per condition has a fixed id,
-- so a changed ask replaces it. The topic card, its snooze and the other
-- pad's copy are the service's (contexttopics.go); this is only the shade.
--
-- sync(name, want) is called on every view. want is nil when nothing
-- waits, else {key, title, body, snooze}: key changes when the ask does,
-- snooze is the topic's action ("pad:update"), whose snooze is the
-- owner's to set.

local clock = require("clock")
local held = require("held")
local S = require("state")

local M = {}

-- How long a condition waits before it speaks, and how often an owner who
-- is in the app, and so can see the card, is checked on again.
M.GRACE = 30
M.RECHECK = 30

local ID_PREFIX = "wait:"
local GROUP = "owner_wait"
local CHANNEL = {
	id = "owner_wait",
	name = "Needs you",
	description = "Something on this device cannot go on until you act, such as allowing an update.",
	importance = "high",
}

type Want = { key: string, title: string, body: string, snooze: string? }
type Entry = { key: string, since: number, timer: number?, want: Want, posted: boolean }
local entries: { [string]: Entry } = {}

function M.id(name: string): string
	return ID_PREFIX .. name
end

-- Whether a notification id is one of this module's.
function M.is_wait(id: any): boolean
	return type(id) == "string" and string.sub(id, 1, #ID_PREFIX) == ID_PREFIX and #id > #ID_PREFIX
end

function M.name(id: string): string
	return string.sub(id, #ID_PREFIX + 1)
end

-- Until when the owner has snoozed this pad's own topic with this action,
-- in wall milliseconds, or 0. The other pad's copy of the topic has no
-- action, so only this pad's own is read.
local function snoozed_until(action: string?): number
	if not action or not host.chat_query then return 0 end
	local ok, rows = pcall(host.chat_query, "SELECT id, snoozed_until FROM topic WHERE action = ?", { action })
	if not ok or type(rows) ~= "table" then return 0 end
	local latest = 0
	local holds = held.holds(clock.wall_ms())
	for _, row in rows do
		if type(row.snoozed_until) == "number" and row.snoozed_until > latest then
			latest = row.snoozed_until
		end
		-- Held by the service: asleep until the hold's deadline, or with
		-- none, until a change of the replica says otherwise.
		for _, hold in holds[row.id] or {} do
			latest = math.max(latest, if hold.ends > 0 then hold.ends else math.huge)
		end
	end
	return latest
end

local function can_post(): boolean
	return S.can("notifications") and host.notify ~= nil and host.cancel_notification ~= nil
end

local arm: (name: string, delay: number) -> ()

local function take_down(name: string, e: Entry?)
	if e and e.timer then host.cancel(e.timer) end
	if e and e.posted and host.cancel_notification then host.cancel_notification(M.id(name)) end
end

-- The wait is over, or the owner has been told and has not answered: say it.
local function due(name: string)
	local e = entries[name]
	if not e then return end
	e.timer = nil
	if not can_post() or e.posted then return end
	local left = clock.uptime() - e.since
	if left < M.GRACE then
		return arm(name, M.GRACE - left)
	end
	local snooze = snoozed_until(e.want.snooze)
	local now = clock.wall_ms()
	if snooze > now then
		-- Look again when the snooze ends; a snooze cut short arrives as a replica change and a view.
		return arm(name, math.max(1, math.min(M.RECHECK * 10, (snooze - now) / 1000)))
	end
	if S.lifecycle == "active" then
		-- The card is in front of the owner. Say it only once they have left.
		return arm(name, M.RECHECK)
	end
	e.posted = true
	host.notify({
		id = M.id(name), title = e.want.title, body = e.want.body, level = "active", channel = CHANNEL,
		-- Alone, not bundled with the topics' alerts: a tap on a bundle opens the app, not this ask.
		group = GROUP,
	}, function(result: any)
		local now_e = entries[name]
		if type(result) == "table" and result.error and now_e then
			-- A refusal (notifications off) is the "Notifications off" card's to say. Try again later.
			now_e.posted = false
			arm(name, M.RECHECK * 10)
		end
	end)
end

function arm(name: string, delay: number)
	local e = entries[name]
	if not e then return end
	if e.timer then host.cancel(e.timer) end
	e.timer = host.after(delay, function() due(name) end)
end

function M.sync(name: string, want: Want?)
	local e = entries[name]
	if not want then
		if e then
			take_down(name, e)
			entries[name] = nil
		end
		return
	end
	if e and e.key == want.key then
		e.want = want
		return
	end
	-- A new condition, or the same one asking something else: the wait starts over.
	take_down(name, e)
	e = { key = want.key, since = clock.uptime(), timer = nil, want = want, posted = false }
	entries[name] = e
	arm(name, M.GRACE)
end

-- The owner is in the app: the card is in front of them, so the shade's copy goes.
function M.seen()
	for name, e in entries do
		if e.posted then
			host.cancel_notification(M.id(name))
			-- Not posted again until they leave and the wait has run out again.
			e.posted = false
			e.since = clock.uptime()
			arm(name, M.GRACE)
		end
	end
end

-- The owner opened the notification.
function M.opened(name: string)
	local e = entries[name]
	if e then
		e.posted = false
		e.since = clock.uptime()
		arm(name, M.GRACE)
	end
	host.cancel_notification(M.id(name))
end

return M
