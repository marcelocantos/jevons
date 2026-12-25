--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- The month's voice budgets (voicebudget.go), as the owner sees them on
-- demand: a line in the usage pop-up, and under a budget notice the month
-- so far and, once a provider's limit is reached, the one tap that doubles
-- it for the month.
--
-- The budgets are the service's facts (the chat table voice_budget). The
-- tap is this device's fact (voice_budget_raise), which the service takes
-- into its own record; every pad then sees the raised limit. Nothing about
-- the budgets is kept on the device but that tap.

local S = require("state")
local facts = require("facts")
local clock = require("clock")

local M = {}

local RAISE = "voicebudget.raise."

local function rows(): { any }
	local h: any = host
	if type(h.chat_query) ~= "function" then return {} end
	local ok, got = pcall(h.chat_query,
		"SELECT provider, name, does, month, spent_cents, limit_cents, base_cents, raised, stopped FROM voice_budget ORDER BY pk", {})
	return if ok and type(got) == "table" then got else {}
end

local function row(provider: string): any?
	for _, r in rows() do
		if r.provider == provider then return r end
	end
	return nil
end

-- US$30, US$12.34.
local function money(cents: number): string
	if cents % 100 == 0 then
		return string.format("US$%d", cents // 100)
	end
	return string.format("US$%.2f", cents / 100)
end

local function spend(r: any): string
	return r.name .. " " .. money(r.spent_cents) .. " of " .. money(r.limit_cents)
		.. (if r.raised ~= 0 then " (raised)" else "")
end

-- The month so far, one line: nil before the service has said.
function M.line(): string?
	local parts: { string } = {}
	for _, r in rows() do
		table.insert(parts, spend(r))
	end
	if #parts == 0 then return nil end
	return "Voice this month: " .. table.concat(parts, " · ")
end

-- Whether this device already asked to raise provider's limit for month.
local function asked(provider: string, month: string): boolean
	if not facts.ready() then return false end
	local got = facts.query("SELECT 1 AS n FROM voice_budget_raise WHERE provider = ? AND month = ?", { provider, month })
	return got ~= nil and got[1] ~= nil
end

-- Under a budget notice: the month so far and, when the limit is reached
-- and not yet raised, the raise.
function M.card(provider: string): any?
	local r = row(provider)
	if not r then return nil end
	local children: { any } = {
		{ type = "text", text = spend(r) .. " so far this month.", font = "caption", color = "secondary",
			max_width = "infinity", align = "leading" },
	}
	if r.stopped ~= 0 and r.raised == 0 then
		if asked(provider, r.month) then
			table.insert(children, { type = "text", text = "Raising the limit…", max_width = "infinity", align = "leading" })
		else
			table.insert(children, {
				type = "button", id = RAISE .. provider, style = "bordered", min_height = 48, max_width = "infinity",
				title = "Raise to " .. money(2 * r.base_cents) .. " this month",
			})
		end
	end
	return { type = "vstack", spacing = 8, align = "leading", max_width = "infinity", children = children }
end

local function raise(provider: string)
	local r = row(provider)
	if not r or r.stopped == 0 or r.raised ~= 0 then return end
	local ok = facts.exec("INSERT OR IGNORE INTO voice_budget_raise (provider, month, at) VALUES (?, ?, ?)",
		{ provider, r.month, clock.wall_ms() })
	if not ok then
		S.show_toast("Couldn’t raise the " .. r.name .. " limit. Try again.", true)
	end
	host.invalidate()
end

function M.action(id: string): boolean
	if string.sub(id, 1, #RAISE) == RAISE then
		raise(string.sub(id, #RAISE + 1))
		return true
	end
	return false
end

return M
