--!strict
-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

local S: any = { read_only = false, platform = "ios", status = { state = "connecting" } }

function S.show_toast(text: string, is_error: boolean?)
	if S.toast_token then
		host.cancel(S.toast_token)
	end
	S.toast = { text = text, error = is_error == true }
	S.toast_token = host.after(2.5, function()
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

return S
