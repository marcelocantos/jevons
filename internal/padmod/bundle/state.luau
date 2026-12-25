--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

local S: any = { read_only = false, platform = "ios", status = { state = "connecting" } }

-- seconds: how long it shows, 2.5 unless a notice needs longer to be seen.
function S.show_toast(text: string, is_error: boolean?, seconds: number?)
	if S.toast_token then
		host.cancel(S.toast_token)
	end
	S.toast = { text = text, error = is_error == true }
	S.toast_token = host.after(seconds or 2.5, function()
		S.toast = nil
		S.toast_token = nil
		host.invalidate()
	end)
	host.invalidate()
end

function S.can(name: string): boolean
	local caps = S.capabilities or {}
	return caps[name] == true
end

-- How long the link to the Mac may be down before voice treats the Mac as
-- away (seconds). The service restarts whenever a build is installed, at any
-- time, and is back within seconds; a hands-free listen rides that out (the
-- host keeps the audio and dials the relay again: MendedLink), so nothing
-- the owner hears or sees changes for it. Only an outage longer than this
-- pauses hands-free, and it opens again by itself when the Mac is back.
S.MAC_AWAY_AFTER = 20

-- Whether the Mac has been unreachable for longer than a restart takes.
-- (S.mac_unreachable is the link's state this moment; S.mac_down_at when
-- it last went down, jevons.luau.)
function S.mac_away(): boolean
	if not S.mac_unreachable then
		return false
	end
	local since = S.mac_down_at
	-- (Required here, not at load: a module set without the clock still loads state.)
	return since == nil or require("clock").uptime() - since >= S.MAC_AWAY_AFTER
end

-- Whether the Mac is taking dictation: another app there has the Mac's
-- microphone, and the service says so in the `listening` capability row it
-- keeps for this pad (S.mac_mic_taken, voice.luau read_capability). While it
-- is, this pad does not send what it hears: hands-free waits and goes on by
-- itself when the row clears (2026-12-23, the owner: Wispr Flow into T3 Code
-- on the laptop while Jevons's microphone was on). A tap on the microphone
-- overrides it until the Mac has stopped (S.mac_override). A Mac that is
-- away is not heard from: a stale row holds nothing.
function S.mac_dictating(): boolean
	return S.mac_mic_taken == true and S.mac_override ~= true and not S.mac_away()
end

-- Whether the owner is speaking somewhere this pad cannot hear them as its
-- own turn: Wispr Flow on the Mac or dictation on the other pad (the
-- service's `replies` capability row, macmic.go and dictationtime.go), or
-- another app on this device recording. No reply starts while it stands;
-- what arrives is said when it clears (2026-12-24: "It's the one human brain
-- doing all the speaking"). This pad's own turn is judged where the reply is
-- chosen (voice.luau, consider). A Mac that is away is not heard from.
function S.speaking_elsewhere(): boolean
	if S.mic_elsewhere == true then return true end
	return (S.replies_held == true or S.mac_mic_taken == true) and not S.mac_away()
end

-- Whether the microphone is held by something else, in this device's own
-- view (another app on it) or the Mac's (S.mac_dictating).
function S.mic_held(): boolean
	return S.mic_elsewhere == true or S.mac_dictating()
end

return S
