--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- What the owner's transcript shows: the one decision the chat draws from
-- and the voice speaks from. The voice says exactly the replies the
-- transcript shows and nothing else (the owner, 2026-12-18, after hearing
-- replies between the ones on screen); neither keeps a filter of its own.

local M = {}

-- Whether a reply is nothing but the single character · (U+00B7): the
-- Overseer's way of answering a message that needs nothing from the owner.
-- Whitespace around it, of any kind, does not count. (The daemon refuses
-- to speak the same thing: voice.Unshown.)
-- (A reply with any byte that is not whitespace, part of a no-break space
-- or part of the dot is neither of these: found at its first word, without
-- copying the reply. Every reply shown is asked this at every change.)
local OTHER = "[^%s\194\160\183]"

function M.is_dot_reply(text: string): boolean
	if string.find(text, OTHER) then
		return false
	end
	local bare = string.gsub(string.gsub(text, "%s", ""), "\u{00A0}", "")
	return bare == "\u{00B7}"
end

-- Whether a reply has no words yet: the start of every turn, before its
-- first word arrives. Most of the Overseer's turns end as · (a worker's
-- report answered), so drawing an empty bubble for each one put a bubble
-- at the end of the chat and took it away again at every such event, and
-- folded the reply above it shut while it stood (the owner, 18 Dec: "any
-- time something happens, it seems to scroll back up a bit").
function M.is_empty_reply(text: string): boolean
	if string.find(text, OTHER) then
		return false
	end
	local bare = string.gsub(string.gsub(text, "%s", ""), "\u{00A0}", "")
	return bare == ""
end

-- The chat is the owner's conversation with the Overseer: their own
-- messages (typed on a pad or in T3 Code, by the daemon's reading of the
-- sender) and the Overseer's replies. Everything else the thread receives,
-- a worker's report, a task's completion, a daemon's note, is not shown,
-- and neither is a reply that is only · or has no words yet. Judged by the sender the daemon
-- names, never by words in the message; anything the daemon does not name
-- as the owner or the thread's agent is hidden.
function M.hidden(m: any): boolean
	if m.from == "owner" then
		return false
	end
	if m.from == "agent" then
		local text = tostring(m.text or "")
		return M.is_dot_reply(text) or M.is_empty_reply(text)
	end
	return true
end

return M
