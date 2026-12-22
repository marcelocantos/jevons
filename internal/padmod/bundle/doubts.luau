--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- The words the recogniser was unsure of, kept beside the message the
-- owner dictated, in memory only: local view state, gone when the app
-- restarts (nothing is persisted on a device outside sqlpipe). No audio
-- is kept anywhere: the hosts hold it in memory until its words land,
-- then drop it (the owner, 2026-12-15).
--
-- A message is known by its name: the one this pad gave it when it sent
-- it (turn.luau), which a message that came back through the thread
-- still carries (m.name).

local M = {}

-- Preferences earlier bundles kept on the device. Removed once per run,
-- through the same two calls: clip ids, and reactions before they were
-- rows. A reaction is a fact on sqlpipe now (reactions.luau).
local OLD_PREFS = { "jevonsVoiceClips", "jevons.reactions" }
-- The most messages remembered, and the most doubted words for one.
local KEEP = 50
local MAX_DOUBTS = 64

-- name -> doubted words, and the names in the order kept.
local by_name: { [string]: { string } } = {}
local order: { string } = {}
local old_pref_gone = false

local function strings_of(list: any, limit: number): { string }
	local out: { string } = {}
	if type(list) == "table" then
		for _, v in list do
			if type(v) == "string" and v ~= "" and #out < limit then
				table.insert(out, v)
			end
		end
	end
	return out
end

-- Removes what earlier bundles saved, once per run.
function M.forget_saved()
	if old_pref_gone then
		return
	end
	old_pref_gone = true
	if not (host.pref and host.set_pref) then
		return
	end
	for _, key in OLD_PREFS do
		if host.pref(key) ~= nil then
			host.set_pref(key, nil)
		end
	end
end

-- A message was sent from dictation with the words that were doubted.
-- Nothing is kept for a message with none.
function M.keep(name: string, doubts: any)
	M.forget_saved()
	local words = strings_of(doubts, MAX_DOUBTS)
	if name == "" or #words == 0 then
		return
	end
	if by_name[name] == nil then
		table.insert(order, name)
	end
	by_name[name] = words
	while #order > KEEP do
		by_name[table.remove(order, 1) :: string] = nil
	end
end

-- The doubted words kept for a message: {doubts}, or nil.
function M.of(name: any): any?
	if type(name) ~= "string" then
		return nil
	end
	local words = by_name[name]
	return if words then { doubts = words } else nil
end

-- The hosts pass this between VMs in memory, never to the journal.
function M.export(): any
	local hints = {}
	for _, name in order do
		table.insert(hints, { name = name, words = by_name[name] })
	end
	return hints
end

function M.import(hints: any)
	if type(hints) ~= "table" then return end
	for _, hint in hints do
		if type(hint) == "table" and type(hint.name) == "string" then
			M.keep(hint.name, hint.words)
		end
	end
end

-- Forgets everything (tests).
function M.reset()
	by_name, order, old_pref_gone = {}, {}, false
end

-- A word as the daemon matches doubts to it: lower case, only letters
-- and digits and the apostrophes inside it (bytes of 128 and over are
-- other scripts' letters, kept whole).
function M.normal(word: string): string
	local w = string.gsub(string.lower(word), "\u{2019}", "'")
	w = string.gsub(w, "[^%w'\128-\255]", "")
	w = string.gsub(w, "^'+", "")
	w = string.gsub(w, "'+$", "")
	return w
end

-- The doubted words that are in a text: for the line that names them.
function M.doubted(text: string, doubts: any): { string }
	local words = strings_of(doubts, MAX_DOUBTS)
	local found: { string } = {}
	local at = 1
	for token in string.gmatch(text, "%S+") do
		if at > #words then
			break
		end
		local core = string.match(token, "^[^%w\128-\255]*(.-)[^%w\128-\255]*$")
		if core ~= nil and core ~= "" and M.normal(core) == words[at] then
			table.insert(found, core)
			at += 1
		end
	end
	return found
end

return M
