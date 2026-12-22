--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- A small picture given as pixels (size×size "RRGGBBAA" hex, row by row:
-- the providers' marks, a repo's icon) is drawn as one image op, never as
-- a rectangle per run of pixels. Every view() goes to the host whole, and
-- every host walks every op of it on every update: a picture drawn as
-- rectangles was hundreds of ops each, the usage meter's six marks alone
-- 2,700, and the pad lagged at each keystroke (owner, 2026-12-13: "even
-- typing is extremely laggy"). As an image it is one op whose data the
-- host decodes once and keeps (docs/pad-modules.md, the image op).
--
-- The picture is encoded once per key, as a PNG with no compression
-- (stored deflate blocks), and kept. A host that would leave an image op in
-- a drawing blank until the drawing is rebuilt (one without the
-- drawing_images capability: an Android or web host from before it) is
-- given nothing: the caller draws its plain stand-in (a provider's lettered
-- disc, no repo icon). Rectangles are never the fallback, because they were
-- the lag itself.

local S = require("state")

local M = {}

-- The most pixels on a side this draws; a larger picture is refused.
M.MAX_SIZE = 64

local crc_table: { number } = {}
for n = 0, 255 do
	local c = n
	for _ = 1, 8 do
		if bit32.band(c, 1) == 1 then
			c = bit32.bxor(0xEDB88320, bit32.rshift(c, 1))
		else
			c = bit32.rshift(c, 1)
		end
	end
	crc_table[n + 1] = c
end

local function crc32(b: buffer, from: number, to: number): number
	local c = 0xFFFFFFFF
	for i = from, to - 1 do
		c = bit32.bxor(crc_table[bit32.band(bit32.bxor(c, buffer.readu8(b, i)), 0xFF) + 1], bit32.rshift(c, 8))
	end
	return bit32.bxor(c, 0xFFFFFFFF)
end

local function write_be32(b: buffer, at: number, v: number)
	buffer.writeu8(b, at, bit32.band(bit32.rshift(v, 24), 0xFF))
	buffer.writeu8(b, at + 1, bit32.band(bit32.rshift(v, 16), 0xFF))
	buffer.writeu8(b, at + 2, bit32.band(bit32.rshift(v, 8), 0xFF))
	buffer.writeu8(b, at + 3, bit32.band(v, 0xFF))
end

local B64 = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
local b64_byte: { number } = {}
for i = 1, 64 do
	b64_byte[i] = string.byte(B64, i)
end

local function base64(b: buffer): string
	local n = buffer.len(b)
	local out = buffer.create(math.floor((n + 2) / 3) * 4)
	local o = 0
	local i = 0
	while i < n do
		local a0 = buffer.readu8(b, i)
		local a1 = if i + 1 < n then buffer.readu8(b, i + 1) else 0
		local a2 = if i + 2 < n then buffer.readu8(b, i + 2) else 0
		local v = a0 * 65536 + a1 * 256 + a2
		buffer.writeu8(out, o, b64_byte[bit32.rshift(v, 18) + 1])
		buffer.writeu8(out, o + 1, b64_byte[bit32.band(bit32.rshift(v, 12), 63) + 1])
		buffer.writeu8(out, o + 2, if i + 1 < n then b64_byte[bit32.band(bit32.rshift(v, 6), 63) + 1] else 61)
		buffer.writeu8(out, o + 3, if i + 2 < n then b64_byte[bit32.band(v, 63) + 1] else 61)
		i += 3
		o += 4
	end
	return buffer.tostring(out)
end

M.base64 = base64

local HEX: { [number]: number } = {}
for i, c in { "0", "1", "2", "3", "4", "5", "6", "7", "8", "9" } do
	HEX[string.byte(c)] = i - 1
end
for i, c in { "a", "b", "c", "d", "e", "f" } do
	HEX[string.byte(c)] = 9 + i
	HEX[string.byte(string.upper(c))] = 9 + i
end

-- The PNG of a size×size picture as base64, or nil when the pixels do not
-- read. grey: an "RRGGBB" every pixel is painted in, keeping its alpha.
function M.png(size: number, pixels: string, grey: string?): string?
	if size < 1 or size > M.MAX_SIZE or size ~= math.floor(size) or #pixels ~= size * size * 8 then
		return nil
	end
	local src = buffer.fromstring(pixels)
	local tint: { number }? = nil
	if grey then
		local g = buffer.fromstring(grey)
		if buffer.len(g) ~= 6 then
			return nil
		end
		tint = {}
		for k = 0, 2 do
			local hi, lo = HEX[buffer.readu8(g, k * 2)], HEX[buffer.readu8(g, k * 2 + 1)]
			if hi == nil or lo == nil then
				return nil
			end
			table.insert(tint :: { number }, hi * 16 + lo)
		end
	end
	-- The image data: each row a filter byte (none) and its RGBA bytes.
	local row = 1 + size * 4
	local raw_len = row * size
	-- zlib: a header, stored blocks of at most 65535 bytes (5 bytes of
	-- header each), and an Adler-32.
	local blocks = math.max(1, math.ceil(raw_len / 65535))
	local zlen = 2 + raw_len + blocks * 5 + 4
	-- signature, IHDR (25), IDAT (12 + zlen), IEND (12).
	local total = 8 + 25 + 12 + zlen + 12
	local png = buffer.create(total)
	local signature = { 137, 80, 78, 71, 13, 10, 26, 10 }
	for k, v in signature do
		buffer.writeu8(png, k - 1, v)
	end
	-- IHDR
	write_be32(png, 8, 13)
	buffer.writestring(png, 12, "IHDR")
	write_be32(png, 16, size)
	write_be32(png, 20, size)
	buffer.writeu8(png, 24, 8) -- 8 bits a channel
	buffer.writeu8(png, 25, 6) -- RGBA
	buffer.writeu8(png, 26, 0)
	buffer.writeu8(png, 27, 0)
	buffer.writeu8(png, 28, 0)
	write_be32(png, 29, crc32(png, 12, 29))
	-- IDAT
	local idat = 33
	write_be32(png, idat, zlen)
	buffer.writestring(png, idat + 4, "IDAT")
	local at = idat + 8
	buffer.writeu8(png, at, 0x78)
	buffer.writeu8(png, at + 1, 0x01)
	at += 2
	local a, b = 1, 0
	local written = 0
	local bad = false
	-- The raw bytes in order, as the stored blocks need them.
	local function put(v: number)
		if written % 65535 == 0 then
			local left = raw_len - written
			local len = math.min(65535, left)
			buffer.writeu8(png, at, if left <= 65535 then 1 else 0)
			buffer.writeu16(png, at + 1, len)
			buffer.writeu16(png, at + 3, bit32.band(bit32.bnot(len), 0xFFFF))
			at += 5
		end
		buffer.writeu8(png, at, v)
		at += 1
		written += 1
		a = (a + v) % 65521
		b = (b + a) % 65521
	end
	for y = 0, size - 1 do
		put(0)
		for x = 0, size - 1 do
			local p = (y * size + x) * 8
			for k = 0, 3 do
				local hi, lo = HEX[buffer.readu8(src, p + k * 2)], HEX[buffer.readu8(src, p + k * 2 + 1)]
				if hi == nil or lo == nil then
					bad = true
					hi, lo = 0, 0
				end
				local v = hi * 16 + lo
				if tint and k < 3 then
					v = tint[k + 1]
				end
				put(v)
			end
		end
	end
	if bad then
		return nil
	end
	write_be32(png, at, b * 65536 + a)
	at += 4
	write_be32(png, at, crc32(png, idat + 4, at))
	at += 4
	-- IEND
	write_be32(png, at, 0)
	buffer.writestring(png, at + 4, "IEND")
	write_be32(png, at + 8, crc32(png, at + 4, at + 8))
	return base64(png)
end

local made: { [string]: string | false } = {}

-- The picture as ops filling x, y, w, h: one image op, where the host draws
-- one in a drawing (drawing_images). nil where it does not, or when the
-- pixels do not read. key names the picture (and grey its look, an "RRGGBB"
-- every pixel is painted in) for the cache.
function M.ops(key: string, size: number, pixels: string, x: number, y: number, w: number, h: number, grey: string?): { any }?
	if not S.can("drawing_images") then
		return nil
	end
	local slot = key .. "|" .. (grey or "")
	local data = made[slot]
	if data == nil then
		data = M.png(size, pixels, grey) or false
		made[slot] = data
	end
	if not data then
		return nil
	end
	return { { op = "image", x = x, y = y, w = w, h = h, fit = "stretch", data = data } }
end

return M
