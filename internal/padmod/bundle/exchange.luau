--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Submit device-owned actions. A request stays in the outbox until its
-- matching acknowledgement has been read. What the owner writes and sends
-- (a message, an answer, an edit) is not a request: it is rows (compose.luau,
-- M.edit below). Neither is the conversation: the chat asks the replica's
-- rows itself (transcript.luau). Nor is what voice needs from the Mac: what
-- it can do, the shared settings and a reply's spoken form are rows too
-- (voice.luau). What still goes as a request is a
-- spoken reply relayed through the Mac as a clip (too large for a row until
-- sqlpipe carries large values), the picture upload (which a row of its own
-- stands for, M.keep) and the notification permission. The service answers
-- nothing else.
-- Only pairing, before a device has a replica, uses the bootstrap client.
local json = require("json")
local S = require("state")
local M = {}
local edits: { [string]: any } = {}
local pending: { [string]: any } = {}
local TIMEOUT = 45

-- Whether a row of the device's own still waits for a request's answer
-- (compose.luau sets it).
M.awaits = nil :: ((id: string) -> boolean)?

function M.drop(id: string)
	pcall(host.pad_state, "request/" .. id, nil)
end

local function complete(id: string, status: number, result: any)
	local p = pending[id]
	if not p then return end
	pending[id] = nil
	host.cancel(p.timer)
	M.drop(id)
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
		elseif not (M.awaits and M.awaits(row.id)) then
			-- A completed action may outlive its VM. The chat journal
			-- reconciles its stable message name with the conversation.
			M.drop(row.id)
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

-- A request that a row of the device's own stands for (compose.luau,
-- attaching): nothing here waits for it or gives it up. It is there until
-- that row has its answer from the ack table, and then dropped. False when
-- it could not be written.
function M.keep(id: string, method: string, path: string, body: any, done: (boolean) -> ())
	local key, value = "request/" .. id, { method = method, path = path, body = body }
	if S.can and S.can("pad_state_commit_async") then
		local ok, queued = pcall(host.pad_state, key, value, done)
		if not ok or queued == false then done(false) end
	else
		local ok, stored = pcall(host.pad_state, key, value)
		done(ok and stored ~= false)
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
		timer = host.after(TIMEOUT, function()
			complete(id, 0, "No reply. Check your connection.")
		end),
	}
	M.keep(id, method, path, body, function(kept)
		if not kept then
			host.after(0, function()
				complete(id, 503, "Couldn't save the request. Check this device’s storage and retry.")
			end)
		end
	end)
end

return M
