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
-- asked AFTER seconds after that drawing, which the hosts see as a change.
--
-- A module with a scroll calls M.reveal(key) where it builds the scroll and
-- M.ask(key, row) when a row of it is asked for, which marks the row for a
-- while (highlight.luau, with the scroll's key as the place). One that keeps
-- its own token (topics.luau, voice.luau) calls M.drawn and M.change.

local clock = require("clock")
local highlight = require("highlight")

local M = {}

-- From the first drawing of a scroll to the ask the hosts will see. (Longer
-- than a sheet takes to come up; the ask is animated, so it reads as one move.)
M.AFTER = 0.35

type Place = { drawn: number, row: string?, token: number, ask: any, wait: { any } }

-- A change that waited longer than this for its scroll to be drawn is
-- dropped: the place was never shown, and must not move when it next is.
local STALE = 10

local frame = 0
local places: { [string]: Place } = {}

local function place(key: string): Place
	local p = places[key]
	if not p then
		p = { drawn = -1, row = nil, token = 0, ask = nil, wait = {} }
		places[key] = p
	end
	return p
end

local function redraw()
	if host.invalidate then
		host.invalidate()
	end
end

-- The scroll is in the view being built. Changes that waited for it are
-- made AFTER seconds from now: counted from this drawing, not from the ask,
-- so that a pad too busy to draw in time still shows the old token first
-- (an agent's `mac/incidents` on a loaded emulator opened the panel at its
-- top: the token had changed before the panel was ever drawn).
local function saw(p: Place)
	p.drawn = frame
	if #p.wait == 0 then
		return
	end
	local waited = {}
	local now = clock.uptime()
	for _, w in p.wait do
		if now - w.at < STALE then
			table.insert(waited, w)
		elseif w.dropped then
			w.dropped()
		end
	end
	p.wait = {}
	if #waited == 0 then
		return
	end
	host.after(M.AFTER, function()
		for _, w in waited do
			w.bump()
		end
		redraw()
	end)
end

-- A new view (jevons.luau, app.view).
function M.begin()
	frame += 1
end

-- The scroll is in this view.
function M.drawn(key: string)
	saw(place(key))
end

-- Whether the scroll was in the last view drawn.
function M.up(key: string): boolean
	return place(key).drawn == frame
end

-- Changes the scroll's token (bump does) so that the hosts see a change: at
-- once when the scroll is on screen, else once it has been drawn as it was
-- (dropped is called instead if that drawing came too late to count).
function M.change(key: string, bump: () -> (), dropped: (() -> ())?)
	if M.up(key) or not host.after then
		bump()
		return
	end
	table.insert(place(key).wait, { bump = bump, at = clock.uptime(), dropped = dropped })
end

-- Asks the scroll to bring a row into view, and marks the row for a while
-- (plain: brought into view and not marked, as the top of a page is).
function M.ask(key: string, row: string, plain: boolean?)
	local p = place(key)
	local mine = {}
	p.row, p.ask = row, mine
	local function mark()
		if plain then
			highlight.clear(key)
		else
			highlight.show(key, row)
		end
	end
	local function over()
		if p.ask == mine then
			p.row, p.ask = nil, nil
			redraw()
		end
	end
	local deferred = not M.up(key) and host.after ~= nil
	mark()
	M.change(key, function()
		if p.ask ~= mine then
			return
		end
		p.token += 1
		if deferred then
			-- The mark counts from here, where the row comes into view.
			mark()
		end
		if host.after then
			host.after(highlight.SHOWN + 0.1, over)
		end
	end, over)
end

-- Nothing is asked of the scroll any more (it was closed, or put elsewhere).
function M.forget(key: string)
	local p = place(key)
	p.row, p.ask = nil, nil
	p.wait = {}
	highlight.clear(key)
end

-- The scroll's `reveal` and `reveal_token`, where it is built.
function M.reveal(key: string): (string?, number)
	local p = place(key)
	saw(p)
	return p.row, p.token
end

return M
