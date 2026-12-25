--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- What a topic's notification says (🎯T171). When a topic newly needs the
-- owner the daemon pushes one notification to each of their pads; this
-- module is what that notification looks like and which buttons it has,
-- as a host.notify spec (docs/pad-modules.md, "Notifications by full
-- spec"). The daemon decides only when to push.
--
-- It is run in two places: by the iOS app's notification extension, to
-- show an alert wake for a pad whose app is not running (alert, below),
-- and by the pad, to post and read its notifications and to tell iOS which
-- buttons exist. So
-- it is pure: no require, no host, no state. Every function is a function
-- of its arguments, and both sides get the same answer from the same
-- source. Publishing a new version changes the next push without a daemon
-- or an app build.

local M = {}

-- A topic's notification is "topic:<topic id>": one per topic, so a
-- changed ask replaces the one showing instead of stacking beside it.
local ID_PREFIX = "topic:"
-- An action is "option.<n>.<ask_hash>": the nth answer of the question
-- the notification showed. The hash is what lets the pad refuse a button
-- pressed on a question the agent has since changed.
local OPTION_PREFIX = "option."
-- iOS shows only the buttons of a category registered beforehand; a
-- topic's is "topic.<ask_hash>".
local CATEGORY_PREFIX = "topic."

local GROUP = "topics"
-- Android's channel: the owner can silence or restyle it in the system's
-- settings without touching anything else the app says.
local CHANNEL = {
	id = "topics",
	name = "Topics that need you",
	description = "A question from the agent that is waiting for your answer.",
	importance = "high",
}

-- The ask "in short": the lock screen is for knowing what is wanted, the
-- chat for deciding.
local BODY_RUNES = 220

-- A button is offered only when its label is shown whole. These are the
-- most characters a label may have for it to fit, by how many buttons
-- share the row; more buttons than the platform shows, or one label over,
-- and the notification has no buttons at all (two cut to the same start
-- cannot be told apart, and a wrong answer is worse than opening the
-- chat). Android lays up to three buttons along one row of a phone-wide
-- notification; iOS lists up to four, each on its own line.
local LABEL_FIT: { [string]: { number } } = {
	android = { 30, 15, 9 },
	ios = { 34, 34, 34, 34 },
}

local function runes(s: string): number
	return utf8.len(s) or #s
end

-- s cut to at most n characters at a word's end, the last an ellipsis.
local function short(s: string, n: number): string
	s = string.gsub(string.gsub(s, "%s+", " "), "^ ", "")
	if runes(s) <= n then
		return s
	end
	local cut = utf8.offset(s, n) or (#s + 1)
	local head = string.sub(s, 1, cut - 1)
	local at_word = string.match(head, "^(.*%S)%s+%S*$")
	if at_word and runes(at_word) >= n / 2 then
		head = at_word
	end
	return head .. "…"
end

function M.id(topic_id: string): string
	return ID_PREFIX .. topic_id
end

-- The buttons for a topic on a platform: {{id, title, foreground}}, or
-- none when any label would be cut.
--
-- A button brings the app forward (foreground): the answer is then sent
-- by the chat itself, through the one path every message takes, where the
-- owner sees it go and sees it fail. Nothing answers for the owner from
-- behind a lock screen.
function M.actions(topic: any, platform: string): { any }
	local fit = LABEL_FIT[platform]
	local options = topic.options
	if not fit or type(options) ~= "table" or #options == 0 or #options > #fit then
		return {}
	end
	if type(topic.ask_hash) ~= "string" or topic.ask_hash == "" or topic.reserved == true then
		-- No name for the question, or one only T3 Code can settle.
		return {}
	end
	local room = fit[#options]
	local out: { any } = {}
	local seen: { [string]: boolean } = {}
	for i, o in options do
		if type(o) ~= "table" or type(o.label) ~= "string" or o.label == "" or runes(o.label) > room or seen[o.label] then
			return {}
		end
		seen[o.label] = true
		table.insert(out, { id = OPTION_PREFIX .. tostring(i) .. "." .. topic.ask_hash, title = o.label, foreground = true })
	end
	return out
end

-- The notification for a topic that needs the owner, as host.notify takes
-- it. topic is the daemon's (/v1/topics): {id, title, badge?, ask?,
-- summary?, options?, ask_hash}. platform is "android" or "ios".
function M.spec(topic: any, platform: string): any
	local title = if type(topic.badge) == "string" and topic.badge ~= "" then topic.badge else topic.title
	local words = if type(topic.ask) == "string" and topic.ask ~= "" then topic.ask else topic.summary
	if type(words) ~= "string" or words == "" then
		words = topic.title -- a card with no words still says what it is
	end
	local spec: any = {
		id = M.id(topic.id),
		title = title,
		body = short(if type(words) == "string" then words else "", BODY_RUNES),
		group = GROUP,
		channel = CHANNEL,
		level = "active",
	}
	local actions = M.actions(topic, platform)
	if #actions > 0 then
		spec.actions = actions
		if platform == "ios" then
			spec.category = CATEGORY_PREFIX .. topic.ask_hash
		end
	end
	return spec
end

local NOTICE_PREFIX = "notice:"
-- A notice's own channel: quiet, so a warning does not buzz like a question.
local NOTICE_CHANNEL = { id = "notices", name = "Notices", importance = "low", sound = false, vibration = false }

-- The notification for a notice (a topic row whose id is "notice:..."):
-- {id, title, summary | body}. Passive and silent.
function M.notice(row: any): any
	local body = if type(row.summary) == "string" then row.summary else row.body
	return {
		id = row.id,
		title = row.title,
		body = if type(body) == "string" then body else "",
		silent = true,
		level = "passive",
		channel = NOTICE_CHANNEL,
	}
end

-- The notification for a row of the chat replica's topic table, as a
-- closed iOS app's notification extension shows it (docs/design/wake.md,
-- "Alert wakes"): the service sends the row, JSON columns decoded, and the
-- extension runs this. The same words the pad's own post would have; the
-- pad's next read replaces it if they differ, and takes it down when the
-- topic no longer needs the owner. nil for a row it cannot read.
function M.alert(row: any, platform: string): any?
	if type(row) ~= "table" or type(row.id) ~= "string" or row.id == "" then
		return nil
	end
	if string.sub(row.id, 1, #NOTICE_PREFIX) == NOTICE_PREFIX then
		return M.notice(row)
	end
	local topic: any = {
		id = row.id,
		title = row.title,
		badge = row.badge,
		summary = row.summary,
		ask = row.ask,
		ask_hash = row.ask_hash,
	}
	if type(row.needs) == "string" and row.needs ~= "" then
		-- Whether this device can do what the topic needs is the pad's to
		-- judge (topics.luau); the fallback's words are for any device,
		-- and no buttons.
		local fb = if type(row.fallback) == "table" then row.fallback else {}
		if type(fb.title) == "string" and fb.title ~= "" then
			topic.title = fb.title
		end
		topic.summary, topic.ask = fb.summary, fb.ask
	elseif type(row.asks) ~= "table" or #row.asks == 0 then
		-- A topic with questions of its own has no answers of its own.
		topic.options = row.options
	end
	return M.spec(topic, platform)
end

-- The categories iOS is to know, one for each topic with buttons.
function M.categories(topics: { any }): { any }
	local out: { any } = {}
	for _, topic in topics do
		local actions = M.actions(topic, "ios")
		if #actions > 0 then
			table.insert(out, { id = CATEGORY_PREFIX .. topic.ask_hash, actions = actions })
		end
	end
	return out
end

-- What the owner did with a notification: {topic, option?, ask_hash?}
-- for one of ours (option the place of the answer pressed, none when the
-- notification itself was opened), nil for anyone else's.
function M.read(id: any, ev: any): any?
	if type(id) ~= "string" or string.sub(id, 1, #ID_PREFIX) ~= ID_PREFIX or #id == #ID_PREFIX then
		return nil
	end
	local out: any = { topic = string.sub(id, #ID_PREFIX + 1) }
	local action = if type(ev) == "table" then ev.action else nil
	if type(action) == "string" then
		local n, hash = string.match(action, "^option%.(%d+)%.(.+)$")
		if n then
			out.option, out.ask_hash = tonumber(n), hash
		end
	end
	return out
end

-- Whether a showing notification is a topic's.
function M.is_topic(id: any): boolean
	return type(id) == "string" and string.sub(id, 1, #ID_PREFIX) == ID_PREFIX
end

return M
