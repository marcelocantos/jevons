--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Links that open another app at one thing in it (the owner, 2026-12-25,
-- from the Fold, of a card's link to mail.google.com: "takes me to the web
-- app, and by the time it forwards ... it's lost the fact that it was about
-- drafts. Also ... can it be for that specific draft to be opened").
-- docs/design/app-links.md says what each app takes, and how that was found.
--
-- An agent writes one address for every device:
--
--   app:gmail/thread/1a2b3c4d5e6f7a8b    a conversation, by the Gmail API's
--                                        thread id (a draft is opened by the
--                                        thread it is in)
--
-- as a topic link's url, or as a Markdown link's target in a reply. It holds
-- ids only. Whose mailbox it is comes from the service (app_accounts in
-- jevons.json, sent in topic_source.links), never from the address.
--
-- What it comes to is decided here, for the device it is tapped on (M.plan):
-- the app itself where the app takes such a link from another app, else the
-- same thing on the web. A way into the app that fails falls back to the web
-- too, and either fallback says why in a toast, once: the link never does
-- nothing, and never claims the app when it opened a browser.
--
-- The hosts make a link only of a web address, so a Markdown link is handed
-- to them under a name no site can have (PREFIX, as deeplink.luau does), and
-- its tap comes back here (links.luau, on_link).
--
-- One address starts an app instead of opening a thing in it:
--
--   app:launch/app/kite-rally-dev      the app listed under that name
--
-- Which apps, and what starts each on a device, is data the service sends
-- (links_json's launch: { ["kite-rally-dev"] = { name = "Kite Rally Dev",
-- android = "<package>", ios = "<a link the app takes>" } }), never a list
-- here: an app is added without a new bundle. Android needs no more than the
-- package: the host is asked for that package's launcher activity.
--
-- The app is told it came from Jevons: the extra "jevons.return_to" says
-- where from ("topic/<id>", or "chat" with no card open).
--
-- To add an app with things in it, add it to APPS here, or from the module that owns it with
-- M.register: a name the owner reads, and plan(kind, id, account, platform),
-- which answers nil for a kind or id it does not take. The service must know
-- the app too (appLinkKinds in applinks.go), or it keeps the link off a card.

local S = require("state")

local M = {}

local SCHEME = "app:"
-- No site: ".invalid" never resolves (RFC 2606).
local PREFIX = "https://app.jevons.invalid/"
-- The longest address.
local MOST = 200

-- What an address comes to on one device.
--   native   what host.open takes to open the app there, or nil: no way in
--   web      the same thing in a browser, or nil: it is nowhere on the web
--   missing  why there is no way in, in words that follow "Opened in the
--            browser: " (or, with no web, "Cannot open it: ")
--   name     the app's own name, where the address says which app (launch)
--   absent   whether the app is there, where the host can say before a tap:
--            true when it is known not to be
--   failed   what to say when the way in fails and there is no web
--   starts   an app is being started, so it is told where it was opened from
export type Plan = { native: any?, web: string?, missing: string?, name: string?, absent: boolean?, failed: string?, starts: boolean? }
export type App = { name: string, plan: (kind: string, id: string, account: string?, platform: string) -> Plan? }

local function encode(s: string): string
	return (string.gsub(s, "[^%w%-%._~]", function(ch: string): string
		return string.format("%%%02X", string.byte(ch))
	end))
end

-- A number written in hex, in decimal: Gmail's thread ids are 64 bits, more
-- than a number here holds exactly, so the digits are worked as digits.
local function decimal(hex: string): string
	local digits: { number } = { 0 } -- least significant first
	for i = 1, #hex do
		local carry = tonumber(string.sub(hex, i, i), 16) :: number
		for j = 1, #digits do
			local v = digits[j] * 16 + carry
			digits[j] = v % 10
			carry = v // 10
		end
		while carry > 0 do
			table.insert(digits, carry % 10)
			carry = carry // 10
		end
	end
	local out: { string } = {}
	for j = #digits, 1, -1 do
		table.insert(out, tostring(digits[j]))
	end
	return table.concat(out)
end
M.decimal = decimal

local APPS: { [string]: App } = {}

-- Gmail. Its Android app takes one link from an app Google did not sign: a
-- gmail.app.goo.gl address that carries a mail.google.com one, with the
-- account by its address, tf=cv and the conversation as th=#thread-f:<the
-- thread id in decimal>. It opens that conversation; a draft in it shows
-- with its pencil. Aimed at the Gmail package, or Android asks which app.
-- Its entry points for a folder or a single message refuse other apps, it
-- does not take mail.google.com links at all, and on iOS it takes no link to
-- a conversation (docs/design/app-links.md has the evidence for each).
APPS.gmail = {
	name = "Gmail",
	plan = function(kind: string, id: string, account: string?, platform: string): Plan?
		if kind ~= "thread" or not string.find(id, "^%x+$") or #id > 16 then
			return nil
		end
		id = string.lower(id)
		local web = "https://mail.google.com/mail/u/" .. (if account then encode(account) else "0") .. "/#all/" .. id
		if platform ~= "android" then
			return { web = web, missing = if platform == "ios" then "Gmail on this device takes no link to a conversation" else nil }
		end
		if not account then
			return { web = web, missing = "the Mac is not told which Gmail account to open (app_accounts in jevons.json)" }
		end
		local inner = "https://mail.google.com/mail/?tf=cv&account=" .. encode(account) .. "#th=%23thread-f%3A" .. decimal(id)
		return {
			native = { url = "https://gmail.app.goo.gl/?link=" .. encode(inner), package = "com.google.android.gm" },
			web = web,
		}
	end,
}

-- The apps a link may start, by the name an address uses: what the service
-- said (M.configure), kept only where it is well formed.
type Launch = { name: string, android: string?, ios: string? }
local launchable: { [string]: Launch } = {}

-- An Android package (with, after a slash, an activity of it when the app
-- has more than one a launcher shows), and a link an iOS app takes: its own
-- scheme, never a web address or one of the system's.
local PACKAGE = "^%a[%w_]*%.[%w_%.]*[%w_]$"
local ACTIVITY = "^[%a%.][%w_%.%$]*$"
local IOS_LINK = "^%a[%w+.-]*:[^%s%c]*$"
local NOT_AN_APP = { http = true, https = true, file = true, javascript = true, data = true, tel = true, sms = true, mailto = true, intent = true, app = true }

local function android_target(spec: string): any?
	local pkg: string, activity: string? = spec, nil
	local slash = string.find(spec, "/", 1, true)
	if slash then
		pkg, activity = string.sub(spec, 1, slash - 1), string.sub(spec, slash + 1)
	end
	if #pkg > 200 or not string.find(pkg, PACKAGE) or string.find(pkg, "..", 1, true) then
		return nil
	end
	-- What a launcher sends: the app comes to the front as it was left, in
	-- its own task, not as a screen inside Jevons.
	local target: any = {
		action = "android.intent.action.MAIN",
		categories = { "android.intent.category.LAUNCHER" },
		package = pkg,
		-- single_top: an app already on its root screen is handed this intent,
		-- so the extras M.open adds reach it (onNewIntent).
		flags = { "activity_new_task", "activity_reset_task_if_needed", "activity_single_top" },
	}
	if activity then
		if not string.find(activity, ACTIVITY) then
			return nil
		end
		target.component = pkg .. "/" .. activity
	end
	return target
end

local function ios_target(link: string): string?
	local scheme = string.match(link, "^(%a[%w+.-]*):")
	if #link > 200 or not string.find(link, IOS_LINK) or not scheme or NOT_AN_APP[string.lower(scheme)] then
		return nil
	end
	return link
end

local function this_device(platform: string): string
	return if platform == "android" then "this device" elseif platform == "mac" then "this Mac" else "this iPad or iPhone"
end

APPS.launch = {
	name = "launch",
	plan = function(kind: string, id: string, _account: string?, platform: string): Plan?
		if kind ~= "app" or not string.find(id, "^%l[%l%d%-]*$") then
			return nil
		end
		local app = launchable[id]
		if not app then
			return { missing = "no app is listed under that name on this pad" }
		end
		local native: any? = nil
		if platform == "android" then
			native = if app.android then android_target(app.android) else nil
		elseif app.ios then
			native = ios_target(app.ios)
		end
		if native == nil then
			return { name = app.name, absent = true, missing = app.name .. " has nothing that starts it on " .. this_device(platform) }
		end
		local h: any = host
		-- Android says whether the package is there; iOS does not say it of
		-- an app's link without the app being named in this one's manifest.
		local absent = platform == "android" and type(h.can_open) == "function" and h.can_open(native) == false
		return {
			native = native,
			starts = true,
			name = app.name,
			absent = absent,
			failed = if absent then app.name .. " is not installed on this device" else app.name .. " did not start. Is it installed on this device?",
		}
	end,
}

-- Another module's app, under the name its addresses use (app:<key>/..).
-- An app already known keeps its place: no module takes over another's links.
function M.register(key: any, app: any): boolean
	if type(key) ~= "string" or not string.find(key, "^[%l][%l%d%-]*$") or APPS[key] ~= nil
		or type(app) ~= "table" or type(app.name) ~= "string" or type(app.plan) ~= "function" then
		return false
	end
	APPS[key] = { name = app.name, plan = app.plan }
	return true
end

-- Whose account each app's links open in: { gmail = "name@example.com" }.
local accounts: { [string]: string } = {}

-- What the service said (links_json's apps: { gmail = { account = ".." } },
-- and its launch: the apps a link may start), or anything else: then no app
-- has an account, and none is listed to start.
function M.configure(cfg: any, launch: any)
	launchable = {}
	if type(launch) == "table" then
		for key, entry in launch do
			if type(key) == "string" and string.find(key, "^%l[%l%d%-]*$") and type(entry) == "table"
				and type(entry.name) == "string" and entry.name ~= "" and #entry.name <= 60 and not string.find(entry.name, "%c") then
				launchable[key] = {
					name = entry.name,
					android = if type(entry.android) == "string" then entry.android else nil,
					ios = if type(entry.ios) == "string" then entry.ios else nil,
				}
			end
		end
	end
	accounts = {}
	if type(cfg) ~= "table" then
		return
	end
	for app, entry in cfg do
		local account = if type(entry) == "table" then entry.account else nil
		if type(app) == "string" and type(account) == "string" and string.find(account, "^[^%s@]+@[^%s@]+$") then
			accounts[app] = account
		end
	end
end

local function decode(s: string): string
	return (string.gsub(s, "%%(%x%x)", function(hex: string): string
		return string.char(tonumber(hex, 16) :: number)
	end))
end

-- Whether an address is one of these, as an agent writes it or as a host
-- hands it back from a Markdown link.
function M.is(url: any): boolean
	return type(url) == "string" and (string.sub(url, 1, #SCHEME) == SCHEME or string.sub(url, 1, #PREFIX) == PREFIX)
end

-- An address's parts: the app, the kind of thing and its id; nil when it is
-- not an address of this shape. The app need not be one this pad knows.
function M.parse(url: any): (string?, string?, string?)
	if not M.is(url) or #url > MOST or string.find(url, "[%c%s]") then
		return nil, nil, nil
	end
	local rest = if string.sub(url, 1, #SCHEME) == SCHEME then string.sub(url, #SCHEME + 1) else decode(string.sub(url, #PREFIX + 1))
	local app, kind, id = string.match(rest, "^([%l][%l%d%-]*)/([%l][%l%d%-]*)/([%w%-%._:~]+)$")
	if not app then
		return nil, nil, nil
	end
	return app, kind, id
end

local function platform(): string
	return if type(S.platform) == "string" then S.platform else "ios"
end

-- What an address comes to on this device, and the app's name; nil when this
-- pad knows no such app, or the app takes no such thing.
function M.plan(url: any, on: string?): (Plan?, string?)
	local app, kind, id = M.parse(url)
	local known = if app then APPS[app] else nil
	if not known or not kind or not id then
		return nil, nil
	end
	local ok, plan = pcall(known.plan, kind, id, accounts[app :: string], on or platform())
	if not ok or type(plan) ~= "table" then
		return nil, known.name
	end
	return plan, if type(plan.name) == "string" then plan.name else known.name
end

-- Why a card should not offer an address as a button on this device, in
-- words for the card; nil when a tap can open it, or nobody can say yet. Only
-- for an address that starts an app: a thing in an app still opens on the web.
function M.unavailable(url: any): string?
	local plan = M.plan(url)
	if not plan or not plan.absent then
		return nil
	end
	return if plan.native ~= nil then plan.failed else plan.missing
end

-- The same thing on the web, or nil for an address that comes to nothing
-- here: what a held link offers to open on the Mac.
function M.web(url: any): string?
	local plan = M.plan(url, "mac")
	return if plan then plan.web else nil
end

-- Inline Markdown with each [words](app:...) made a link the hosts draw.
-- Code spans are kept as typed. Text with none comes back as it was.
function M.rewrite(text: string): string
	if not string.find(text, "](" .. SCHEME, 1, true) then
		return text
	end
	local out: { string } = {}
	local i, plain = 1, 1
	while true do
		local at = string.find(text, "[\96%]]", i)
		if not at then
			break
		end
		if string.sub(text, at, at) == "\96" then
			local ticks = string.match(text, "^\96+", at) :: string
			local close = string.find(text, ticks, at + #ticks, true)
			i = if close then close + #ticks else at + #ticks
			continue
		end
		local _, e, target = string.find(text, "^%]%(app:([^%)%s]+)%)", at)
		if e and target and M.parse(SCHEME .. target) then
			table.insert(out, string.sub(text, plain, at))
			table.insert(out, "(" .. PREFIX .. target .. ")")
			plain, i = e + 1, e + 1
		else
			i = at + 1
		end
	end
	if #out == 0 then
		return text
	end
	table.insert(out, string.sub(text, plain))
	return table.concat(out)
end

-- Opens an address: the app where there is a way in, else the web, saying
-- why. toast(text, is_error). topic is the card the link was tapped on, or
-- else the one open now.
function M.open(url: any, toast: (string, boolean?) -> (), topic: string?)
	local h: any = host
	local plan, name = M.plan(url)
	if not plan then
		toast(if name then "That is not something " .. name .. " links can open" else "This version of Jevons does not know that app. Update it", true)
		return
	end
	if type(h.open) ~= "function" then
		toast("Update the app to open links", true)
		return
	end
	local function web(why: string?)
		local address = plan.web
		if type(address) ~= "string" then
			-- Nowhere on the web: say it did not open, and why.
			toast(if why then "Cannot open it: " .. why else plan.failed or ((name or "The app") .. " did not open the link"), true)
			h.invalidate()
			return
		end
		h.open(address, function(res: any)
			if type(res) == "table" and res.error ~= nil then
				toast("No app opened the link", true)
			elseif why then
				toast("Opened in the browser: " .. why, false)
			end
			h.invalidate()
		end)
	end
	if plan.native == nil then
		web(plan.missing)
		return
	end
	if plan.starts and platform() == "android" then
		local open: any = S.chat and S.chat.topics and S.chat.topics.selected
		local from = topic or (open and open.id)
		plan.native.extras = { ["jevons.return_to"] = if type(from) == "string" then "topic/" .. from else "chat" }
	end
	h.open(plan.native, function(res: any)
		if type(res) == "table" and res.error ~= nil then
			web(if plan.web then "the " .. (name or "app") .. " app did not take the link" else nil)
		end
	end)
end

return M
