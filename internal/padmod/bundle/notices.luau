--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

local S = require("state")
local alerted = require("alerted")
local topicpush = require("topicpush")
local M = {}
local PREFIX = "notice:"
local rows: { any } = {}
local current: { [string]: any } = {}
local initialized = false
local failed = false
local awaiting_known = false

-- What makes one occurrence of a notice this occurrence (alerted.luau).
local function revision(row: any): string
	return alerted.revision(table.concat({ tostring(row.raised_at), tostring(row.severity), tostring(row.title), tostring(row.body) }, "\n"))
end

-- Reconcile only our tags. Android returns the list, Apple calls back.
-- A dismissed notice stays dismissed, across restarts too (alerted.luau).
-- A new occurrence can post again.
local function project()
	if not S.can("notifications") or not host.notifications or not host.notify or not host.cancel_notification then
		return
	end
	if not alerted.known() then
		-- What this device already raised is not known yet: raise nothing.
		if not awaiting_known then
			awaiting_known = true
			alerted.when_known(function()
				awaiting_known = false
				project()
			end)
		end
		return
	end
	local wanted = current
	local ran = false
	local function apply(showing: any)
		if ran or wanted ~= current or type(showing) ~= "table" then return end
		ran = true
		local present: { [string]: any } = {}
		for _, n in showing do
			if type(n.id) == "string" and string.sub(n.id, 1, #PREFIX) == PREFIX then
				local row = wanted[n.id]
				if not row or row.severity == "info" then
					alerted.forget(n.id)
					host.cancel_notification(n.id)
				else
					present[n.id] = n
				end
			end
		end
		for _, id in alerted.ids() do
			local row = wanted[id]
			if string.sub(id, 1, #PREFIX) == PREFIX and (not row or row.severity == "info") then
				alerted.forget(id)
			end
		end
		for id, row in wanted do
			if row.severity == "info" then continue end
			local n = present[id]
			local rev = revision(row)
			if n and n.title == row.title and n.body == row.body then
				alerted.mark(id, rev)
				continue
			end
			if not n and alerted.raised(id, rev) then continue end
			alerted.mark(id, rev)
			host.notify(topicpush.notice(row), function(result: any)
				local latest = current[id]
				if not latest or latest.severity == "info" then
					host.cancel_notification(id)
				elseif type(result) == "table" and result.error then
					alerted.forget(id)
					if not failed then
						failed = true
						S.show_toast("Couldn’t show a notice. Check notification settings.", true)
					end
				end
			end)
		end
	end
	apply(host.notifications(apply))
end

function M.refresh(force: boolean?)
	if not host.chat_query then return end
	-- One the owner put away is not said again: by a time (snoozed_until),
	-- or held by the service until something happens (hold.sql).
	local notices = [[SELECT id, title, summary AS body, severity, raised_at
		FROM topic
		WHERE id LIKE 'notice:%' AND snoozed_until = 0 AND ephemeral = 1]]
	local ok, found = pcall(host.chat_query, notices .. " AND NOT EXISTS (SELECT 1 FROM hold WHERE hold.topic = topic.id) ORDER BY ord", {})
	if not ok or type(found) ~= "table" then
		-- A replica from before holds has none.
		ok, found = pcall(host.chat_query, notices .. " ORDER BY ord", {})
	end
	if not ok or type(found) ~= "table" then return end -- earlier schema or replica still opening
	local changed = not initialized or #found ~= #rows
	local nextRows: { [string]: any } = {}
	for i, row in found do
		nextRows[row.id] = row
		local old = rows[i]
		if not old or old.id ~= row.id or old.raised_at ~= row.raised_at or old.title ~= row.title
			or old.body ~= row.body or old.action ~= row.action or old.severity ~= row.severity then
			changed = true
		end
	end
	if changed or force then
		rows, current, initialized = found, nextRows, true
		if force then failed = false end
		project()
	end
end

return M
