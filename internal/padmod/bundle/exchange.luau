--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Submit device-owned actions. A request stays in the outbox until its
-- matching acknowledgement has been read. What the owner writes and sends
-- (a message, an answer, an edit) is not a request: it is rows (compose.luau,
-- M.edit below). Neither is the conversation: the chat asks the replica's
-- rows itself (transcript.luau). Nor is what voice needs from the Mac: what
-- it can do, the shared settings, a reply's spoken form and the account of a
-- speech fetch are rows too (voice.luau). What still goes as a request is a
-- spoken reply relayed through the Mac as a clip (too large for a row until
-- sqlpipe carries large values), the picture upload and the notification
-- permission. The service answers nothing else.
-- Only pairing, before a device has a replica, uses the bootstrap client.
local json = require("json")
local M = {}
local edits: { [string]: any } = {}
local pending: { [string]: any } = {}
local TIMEOUT = 45
-- A picture is megabytes, on whatever link the device has.
local PICTURE_PATH, PICTURE_TIMEOUT = "/v1/thread/attachment", 180

local function complete(id: string, status: number, result: any)
	local p = pending[id]
	if not p then return end
	pending[id] = nil
	host.cancel(p.timer)
	pcall(host.pad_state, "request/" .. id, nil)
	if p.reply then p.reply(status >= 200 and status < 300, result, status) end
end

function M.flush()
	local info = host.chat_info()
	if not info then return end
	if info.refused then
		for id in table.clone(pending) do
			complete(id, 403, "Chat access is off for this device.")
		end
		return
	end
	for id, reply in table.clone(edits) do
		local ok, rows = pcall(host.chat_query, "SELECT t3_message_id, refused FROM landing WHERE owner_message = ?", { id })
		local row = if ok and type(rows) == "table" then rows[1] else nil
		if row and (row.t3_message_id ~= "" or row.refused ~= "") then
			edits[id] = nil
			if row.t3_message_id ~= "" then
				reply(true, { message_id = row.t3_message_id }, 200)
			else
				reply(false, row.refused, 422)
			end
		end
	end
	local ok, rows = pcall(host.chat_query, "SELECT id, status, result FROM ack ORDER BY pk", {})
	if not ok or type(rows) ~= "table" then return end
	for _, row in rows do
		if pending[row.id] then
			local result, err = json.decode(row.result)
			if err then
				complete(row.id, 502, "Couldn’t read the reply. Try again.")
			else
				complete(row.id, tonumber(row.status) or 500, result)
			end
		else
			-- A completed action may outlive its VM. The chat journal
			-- reconciles its stable message name with the conversation.
			host.pad_state("request/" .. row.id, nil)
		end
	end
end

-- An edit of a sent message is a row of its own: it takes its own place in
-- the conversation, and the service reads it from the device's database.
-- Reopening the sheet can observe the same row, never create another
-- submission. reply(ok, result, status) is told when the landing says what
-- became of it.
function M.edit(body: any, reply: any)
	local facts = require("facts")
	local ok = facts.exec([[INSERT INTO owner_message (id, thread_id, text, written_at, revises, was, speaker)
		VALUES (?, ?, ?, ?, ?, ?, NULLIF(?, -1)) ON CONFLICT(id) DO NOTHING]],
		{body.key, body.thread, body.text, facts.now_ms(), body.of, body.was, if body.speaker == nil then -1 elseif body.speaker then 1 else 0})
	if ok then
		edits[body.key] = reply
		M.flush()
	elseif reply then
		reply(false, "Could not keep this edit. Check device storage.", 422)
	end
end

function M.request(method: string, path: string, body: any, reply: any)
	-- A synced outbox persists until it is acknowledged. A private
	-- response must never be staged in that database.
	if path == "/v1/secrets/answer" then
		if reply then reply(false, "Answer this request in T3 Code.", 403) end
		return
	end
	local id = host.request_id()
	pending[id] = {
		reply = reply,
		timer = host.after(if path == PICTURE_PATH then PICTURE_TIMEOUT else TIMEOUT, function()
			complete(id, 0, "No reply. Check your connection.")
		end),
	}
	local ok, stored = pcall(host.pad_state, "request/" .. id, { method = method, path = path, body = body })
	if not ok or stored == false then
		host.after(0, function()
			complete(id, 503, "Couldn't save the request. Check this device’s storage and retry.")
		end)
	end
end

return M
