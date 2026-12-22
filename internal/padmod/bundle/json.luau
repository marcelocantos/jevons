--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- JSON text to Luau values (🎯T179): the chat replica's rows carry each
-- topic as the JSON /v1/topics serves, and a module reads them here, as
-- host.request hands it a decoded body. Objects become tables keyed by
-- string, arrays become lists, null becomes nil (so an array's null
-- leaves a hole, as a decoded request body does). Pure: no host, no
-- state.

local M = {}

local ESCAPES: { [string]: string } = {
	['"'] = '"',
	["\\"] = "\\",
	["/"] = "/",
	b = "\b",
	f = "\f",
	n = "\n",
	r = "\r",
	t = "\t",
}

-- decode returns the value and nil, or nil and what is wrong.
function M.decode(text: string): (any, string?)
	local pos = 1
	local len = #text

	local function fail(what: string): never
		error({ json = what .. " at byte " .. tostring(pos) }, 0)
	end

	local function space()
		pos = string.find(text, "[^ \t\r\n]", pos) or (len + 1)
	end

	local value: () -> any

	local function str(): string
		-- pos is at the opening quote.
		local parts: { string } = {}
		pos += 1
		while true do
			local stop = string.find(text, '["\\]', pos)
			if not stop then
				fail("unterminated string")
			end
			table.insert(parts, string.sub(text, pos, stop - 1))
			local c = string.sub(text, stop, stop)
			if c == '"' then
				pos = stop + 1
				return table.concat(parts)
			end
			local e = string.sub(text, stop + 1, stop + 1)
			if e == "u" then
				local hex = string.sub(text, stop + 2, stop + 5)
				local code = tonumber(hex, 16)
				if not code or #hex ~= 4 then
					fail("bad \\u escape")
				end
				pos = stop + 6
				-- A surrogate pair is one character.
				if code >= 0xD800 and code <= 0xDBFF and string.sub(text, pos, pos + 1) == "\\u" then
					local low = tonumber(string.sub(text, pos + 2, pos + 5), 16)
					if low and low >= 0xDC00 and low <= 0xDFFF then
						code = 0x10000 + (code - 0xD800) * 0x400 + (low - 0xDC00)
						pos += 6
					end
				end
				table.insert(parts, utf8.char(code))
			else
				local ch = ESCAPES[e]
				if not ch then
					fail("bad escape")
				end
				table.insert(parts, ch)
				pos = stop + 2
			end
		end
	end

	local function num(): number
		local s, e = string.find(text, "^-?%d+%.?%d*[eE]?[-+]?%d*", pos)
		if not s then
			fail("bad number")
		end
		local n = tonumber(string.sub(text, s, e))
		if n == nil then
			fail("bad number")
		end
		pos = e + 1
		return n
	end

	local function word(w: string, v: any): any
		if string.sub(text, pos, pos + #w - 1) ~= w then
			fail("unexpected character")
		end
		pos += #w
		return v
	end

	value = function(): any
		space()
		local c = string.sub(text, pos, pos)
		if c == "{" then
			local out: { [string]: any } = {}
			pos += 1
			space()
			if string.sub(text, pos, pos) == "}" then
				pos += 1
				return out
			end
			while true do
				space()
				if string.sub(text, pos, pos) ~= '"' then
					fail("expected a key")
				end
				local k = str()
				space()
				if string.sub(text, pos, pos) ~= ":" then
					fail("expected ':'")
				end
				pos += 1
				out[k] = value()
				space()
				local d = string.sub(text, pos, pos)
				pos += 1
				if d == "}" then
					return out
				elseif d ~= "," then
					fail("expected ',' or '}'")
				end
			end
		elseif c == "[" then
			local out: { any } = {}
			pos += 1
			space()
			if string.sub(text, pos, pos) == "]" then
				pos += 1
				return out
			end
			local i = 0
			while true do
				i += 1
				out[i] = value()
				space()
				local d = string.sub(text, pos, pos)
				pos += 1
				if d == "]" then
					return out
				elseif d ~= "," then
					fail("expected ',' or ']'")
				end
			end
		elseif c == '"' then
			return str()
		elseif c == "t" then
			return word("true", true)
		elseif c == "f" then
			return word("false", false)
		elseif c == "n" then
			return word("null", nil)
		elseif c == "-" or string.match(c, "%d") then
			return num()
		end
		fail(if c == "" then "unexpected end" else "unexpected character")
		return nil
	end

	local ok, result = pcall(function(): any
		local v = value()
		space()
		if pos <= len then
			fail("trailing text")
		end
		return v
	end)
	if ok then
		return result, nil
	end
	if type(result) == "table" and type(result.json) == "string" then
		return nil, result.json
	end
	return nil, tostring(result)
end

return M
