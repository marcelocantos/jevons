--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Opening a place brings it into view (the owner, 2026-12-25, of a link to
-- the snoozed topics: "opens them but doesn't scroll them into view").
--
-- A scroll is asked to bring one of its rows into view by `reveal` (the
-- row's id) and `reveal_token` (a number that changes with each ask). Both
-- hosts take the first token they meet on a scroll as shown already, so a
-- restored screen does not scroll again. A link, though, usually opens the
-- scroll and asks in the same moment: that ask was the first token, and
-- nothing moved. The rule here is the one way to ask: a scroll that is on
-- screen is asked at once; one that is not is drawn first as it stood, and
-- asked AFTER seconds later, which the hosts see as a change.
--
-- A module with a scroll calls M.reveal(key) where it builds the scroll and
-- M.ask(key, row) when a row of it is asked for; M.lit(key, row) says
-- whether to mark the row (for SHOWN seconds from the ask). One that keeps
-- its own token (topics.luau, voice.luau) calls M.drawn and M.change.

local clock = require("clock")

local M = {}

-- How long a row asked for is marked.
M.SHOWN = 4
-- From the first drawing of a scroll to the ask the hosts will see. (Longer
-- than a sheet takes to come up; the ask is animated, so it reads as one move.)
M.AFTER = 0.35

type Place = { drawn: number, row: string?, at: number, token: number, ask: any, plain: boolean }

local frame = 0
local places: { [string]: Place } = {}

local function place(key: string): Place
	local p = places[key]
	if not p then
		p = { drawn = -1, row = nil, at = 0, token = 0, ask = nil, plain = false }
		places[key] = p
	end
	return p
end

local function redraw()
	if host.invalidate then
		host.invalidate()
	end
end

-- A new view (jevons.luau, app.view).
function M.begin()
	frame += 1
end

-- The scroll is in this view.
function M.drawn(key: string)
	place(key).drawn = frame
end

-- Whether the scroll was in the last view drawn.
function M.up(key: string): boolean
	return place(key).drawn == frame
end

-- Changes the scroll's token (bump does) so that the hosts see a change: at
-- once when the scroll is on screen, else once it has been drawn as it was.
function M.change(key: string, bump: () -> ())
	if M.up(key) or not host.after then
		bump()
		return
	end
	host.after(M.AFTER, function()
		bump()
		redraw()
	end)
end

-- Asks the scroll to bring a row into view, and marks the row for a while
-- (plain: brought into view and not marked, as the top of a page is).
function M.ask(key: string, row: string, plain: boolean?)
	local p = place(key)
	local mine = {}
	p.row, p.at, p.ask, p.plain = row, clock.uptime(), mine, plain == true
	M.change(key, function()
		if p.ask == mine then
			p.token += 1
		end
	end)
	if host.after then
		host.after(M.SHOWN + 0.1, function()
			if p.ask == mine then
				p.row, p.ask = nil, nil
				redraw()
			end
		end)
	end
end

-- Nothing is asked of the scroll any more (it was closed, or put elsewhere).
function M.forget(key: string)
	local p = place(key)
	p.row, p.ask = nil, nil
end

-- The scroll's `reveal` and `reveal_token`, where it is built.
function M.reveal(key: string): (string?, number)
	local p = place(key)
	p.drawn = frame
	return p.row, p.token
end

-- Whether this row is the one asked for, and still marked.
function M.lit(key: string, row: string): boolean
	local p = place(key)
	return p.row == row and not p.plain and clock.uptime() - p.at < M.SHOWN
end

return M
