--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

local S = require("state")
local M = {}
local PREFIX = "notice:"
local rows: { any } = {}
local current: { [string]: any } = {}
local initialized = false
local failed = false

-- Reconcile only our tags. Android returns the list, Apple calls back.
-- A dismissed notice stays in the pad. A new occurrence can post again.
local function project(previous: { [string]: any })
	if not S.can("notifications") or not host.notifications or not host.notify or not host.cancel_notification then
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
					host.cancel_notification(n.id)
				else
					present[n.id] = n
				end
			end
		end
		for id, row in wanted do
			if row.severity == "info" then continue end
			local n = present[id]
			local was = previous[id]
			local heading = row.title
			if n and n.title == heading and n.body == row.body then continue end
			if not n and was and was.posted and was.raised_at == row.raised_at and was.title == row.title
				and was.body == row.body and was.severity == row.severity then
				row.posted = true
				continue
			end
			row.posted = true
			host.notify({
				id = id, title = heading, body = row.body, silent = true, level = "passive",
				channel = { id = "notices", name = "Notices", importance = "low", sound = false, vibration = false },
			}, function(result: any)
				local latest = current[id]
				if not latest or latest.severity == "info" then
					host.cancel_notification(id)
				elseif type(result) == "table" and result.error then
					latest.posted = nil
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
	local ok, found = pcall(host.chat_query, [[SELECT id, title, summary AS body, severity, raised_at
		FROM topic
		WHERE id LIKE 'notice:%' AND snoozed_until = 0 AND ephemeral = 1
		ORDER BY ord]], {})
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
		local previous = current
		rows, current, initialized = found, nextRows, true
		if force then failed = false end
		project(previous)
	end
end

return M
