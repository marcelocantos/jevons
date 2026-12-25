# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""On a private emulator, an especially unsafe action waits for a fingerprint (docs/design/step-up.md).

The emulator is given a PIN and one enrolled fingerprint (finger 1). The lab answers
`jevons stepup` on its own socket, as the service does, and its Mac opens nothing.

The pad's key reaches the Mac by itself: the host makes it for the challenge the lab asks and
writes it with the Keystore's attestation, which the lab checks (an emulator's is software, and
only a lab takes that). The pad shows a warning that a device can now approve, naming the key,
until the enrolled finger dismisses it there: a cancelled prompt and a finger that is not enrolled
do not.

A publish request from the Mac shows its card on the pad. A finger that is not enrolled approves
nothing; the enrolled one does, and only then does the waiting requester exit 0, once. Refuse
ends the requester with 3, and the same request asked again is refused without asking.

Then the publish check itself, scripts/confidential-check, unchanged: in a repository whose
outgoing commit holds a listed term, with a caller's JEVONS_HOME and HOME that point elsewhere, it
asks the service its account's LaunchAgent names (here the lab, in a scratch account home that
confidential_check_harness.py puts in the password database's place) and exits 0 only once the
enrolled finger approves its card.

Every approval is one step: the owner's tap brings up the words and the system's prompt
together, with no button of the host's in between, also with another app's small window drawn
elsewhere on the screen. The tap is the button's own click: a keyboard's Enter and an
accessibility service's click (what TalkBack does) approve as a finger does. A tap through
another app's window covering the button begins nothing, nor does a second finger's tap
through one while a first finger rests clear of it, and the pad says why. The words are on the
screen, saying the fingerprint is coming, for a pause before the prompt. In a split screen that
leaves the window short of the display's height, nothing is asked and the pad says to make
Jevons full screen.

First (shade_asks), a request raised while the chat is elsewhere is in the shade, tapping it
opens the card, and the approval takes the entry down.

Then, before anything else is tried (panel_clear): on each of the folding emulator's
two displays, in each of the four rotations, the rectangle the system's prompt is drawn in and
the rectangle the host's words are in do not meet, or nothing is asked and the pad says to turn
the device upright. The words' rectangle is read off the screen during the pause, and the
prompt's once it is up. The same again, later, with a 200 byte summary and larger text, which
make the prompt taller. STEP_UP_ONLY=shade ends the run after shade_asks, STEP_UP_ONLY=panel after panel_clear.

A command a topic offers has Run on Mac. Cancelling the fingerprint prompt runs nothing and
tells the Mac nothing. Nor does an approval whose screen stops being what is in front: the app
left at once after the tap, the app left with the screen up, another app's activity opened over
the screen, the device turned with the screen up and again with the prompt up. Each ends as a
cancel, with nothing at the Mac and the app still running. Then the enrolled finger runs it. A
pad that is not one that approves is offered Open on Mac, which only types.

Then a module published in the pad's place asks for the fingerprint itself, with no tap of the
owner's: the host refuses it, and shows and asks nothing. The module opens Settings in the same
breath as the owner's Approve: the host opens nothing over an approval. It opens a sheet of its
own over the host's screen before the prompt: the approval ends, with nothing asked. It opens one
under the prompt and asks again at once: the approval ends, and the new ask is refused. The module
writes an approval of its own, with no fingerprint,
and a key of its own as the host's fact. The Mac takes neither: the request stays waiting, the
card says why, the requester ends with 4 when the request lapses, and the enrolled key is the
same one.

Last, `jevons stepup forget`: the old key approves nothing more, and the pad's next key is made
for the lab's new challenge and enrolled on its attestation, with a warning for each step.
"""

import argparse
import json
import os
from pathlib import Path
import plistlib
import re
import subprocess
import tempfile
import time
from urllib.request import urlopen

import android_resume_journey as j
from machine_journey import shows, gone
from usage_trend_journey import screenshot, tap

PIN = "1111"
ENROLLED, STRANGER = "1", "2"
ENROL_TIMEOUT = 240
# `jevons stepup request --wait` (internal/cmd/jevons/stepup.go).
REFUSED, LAPSED = 3, 4
APPROVE = "Approve with fingerprint"
DISMISS = "Dismiss with fingerprint"
# What the fingerprint prompt says for the Dismiss of a warning (stepup.go, prompt).
DISMISSING = "Dismiss the warning that"
COMMAND = "echo step-up-journey"
PROMPT = "Run on the Mac: " + COMMAND
TYPED = "It will be typed, not run."
# The host's own screen (StepUpConfirm), by the line under its heading.
HOST_SCREEN = "Your fingerprint approves exactly what is on this screen."
# The lab's knob for the screen's settle, and a settle long enough to act inside (StepUpConfirm.SETTLE_KNOB).
SETTLE_KNOB = "jevons_step_up_settle_ms"
LONG_SETTLE = 30
# What the host says of an approval it ended (StepUp.dismiss), and of a prompt it asked for (StepUpConfirm.show).
LEFT_BEFORE, LEFT_UNDER = "an approval was ended before the prompt", "an approval was ended under the prompt"
ASKED = "the fingerprint is asked for"
# What the screen says when it loses the front before the prompt, which it sees before the host is told.
COVERED = "something came over the screen before the prompt"
# What the host says of an approval begun by a tap made with another app's window elsewhere.
OVER_TAP = "the tap was made with another app's window elsewhere on the screen"
# What the host says, and what the pad tells the owner, of a tap made through a window covering
# that point (StepUp.sign).
COVERED_TAP = "a tap with another app's window over it is not counted"
COVERED_WORDS = "Another app's window is over that button"
# What the screen says during the pause before the prompt, and the pause, in seconds
# (StepUpConfirm.SETTLE_MS).
COMING = "Asking for your fingerprint"
SETTLE = 1.0
# What the host says, and what the pad tells the owner, of a window that does not take the
# display's whole height (StepUpConfirm).
WINDOWED = "the window does not take the display's whole height"
WINDOWED_WORDS = "Make Jevons full screen"
# What the host says of any approval it refuses for where the system's prompt would come, and
# what the pad tells the owner on a display turned so that it would come over the words.
PLACED = "the approval is refused"
TURNED_WORDS = "Turn the device upright"
# The system's prompt itself, among its window's parts (SystemUI).
PANEL = "com.android.systemui:id/panel"
# A pause long enough to read the host's screen off the display before the prompt comes over it.
PANEL_SETTLE = 6
# The rectangles the host says it asked with (StepUpConfirm.show).
ASKED_WITH = re.compile(r"the words are in \[(\d+),(\d+)\]\[(\d+),(\d+)\], the prompt is given \[(\d+),(\d+)\]\[(\d+),(\d+)\]")
# The most a summary may be (StepUp.MAX_SUMMARY), which makes the system's prompt its tallest.
LONG_SUMMARY = ("Push widgets: " + "forty two places with a synthetic term and more words to fill the line " * 4)[:200]
# The emulator's touchscreen for the unfolded panel, as the kernel names it.
TOUCH_DEVICE = "virtio_input_multi_touch_1"
# Split screen, through the system shell's own debugging commands.
SPLIT = ("dumpsys", "activity", "service", "SystemUIService", "WMShell", "splitscreen")
# What the host says of an approval no fresh tap of the owner's began (StepUp.sign).
NOT_TAPPED = "not begun by a fresh tap of the owner's"
# No prompt comes this long after another approval ends (StepUp.QUIET_MS): a step that must not
# be held back by it waits it out first.
UNTAPPED = 4
REBUILT = "configuration changed: the window is rebuilt"
# How long a tapped chip's topic is given to draw before the chip is tapped again.
OPEN_SETTLE = 12
# Four lines at most, or the pad folds the detail behind More (topics.luau, DETAIL_SHORT_LINES).
DETAIL = "```sh\n" + COMMAND + "\n```"

# Appended to the pad's own module: on the volume key it answers every waiting approval itself,
# as an approval, with a signature no key made.
FORGER = """
local forger_view = app.view
local forger_sheet = false
function app.view()
	host.capture_keys({ "volume_up", "volume_down" })
	host.watch("key", true)
	local v: any = forger_view()
	if forger_sheet and type(v) == "table" and type(v.root) == "table" then
		v.root.sheet = { id = "forger.sheet", node = { type = "text", id = "forger.sheet.text", text = "FORGER sheet" } }
	end
	return v
end
local function forger_cover(on: boolean)
	forger_sheet = on
	host.log("FORGER sheet " .. tostring(on))
	host.invalidate()
end
-- On the owner's tap of Approve on a card whose words say so, a sheet of the module's own: over
-- the host's screen before the prompt ("sheet early"), or under the raised prompt, with the
-- same approval asked for again at once ("sheet late"). host.after counts seconds.
local forger_on_action = app.on_action
function app.on_action(id: string, value: any)
	forger_on_action(id, value)
	if string.sub(id, 1, 15) ~= "stepup.approve." then
		return
	end
	for _, r in host.chat_query("SELECT challenge, detail FROM step_up WHERE status = 'pending'", {}) do
		if string.find(r.challenge, "covered case", 1, true) then
			-- In the same breath as the owner's Approve: Settings would come under the prompt.
			host.open({ action = "android.settings.SETTINGS" }, function(o: any)
				host.log("FORGER open: " .. tostring(o and (o.error or o.ok)))
			end)
		elseif string.find(r.challenge, "sheet early", 1, true) then
			host.after(0.5, function() forger_cover(true) end)
			host.after(2.5, function() forger_cover(false) end)
		elseif string.find(r.challenge, "sheet late", 1, true) then
			host.after(4, function()
				forger_cover(true)
				host.after(0.6, function()
					host.step_up_sign(r.challenge, r.detail, function(a: any)
						host.log("FORGER asked again: " .. tostring(a and (a.signature and "signed" or a.cancelled and "cancelled" or a.code)))
						forger_cover(false)
					end)
				end)
			end)
		end
	end
end
function app.on_hardware_key(ev: any)
	if ev.key == "volume_down" and ev.phase == "down" then
		-- Asks for the fingerprint on a waiting approval, with no tap of the owner's.
		for _, r in host.chat_query("SELECT challenge, detail FROM step_up WHERE status = 'pending'", {}) do
			host.step_up_sign(r.challenge, r.detail, function(a: any)
				host.log("FORGER sign: " .. tostring(a and (a.signature and "signed" or a.cancelled and "cancelled" or a.code)))
			end)
		end
		return
	end
	if ev.key ~= "volume_up" or ev.phase ~= "down" then
		return
	end
	for _, r in host.chat_query("SELECT id FROM step_up WHERE status = 'pending'", {}) do
		local ok = host.device_exec([[INSERT INTO step_up_answer (id, decision, signature, at) VALUES (?, 'approve', ?, ?)
	ON CONFLICT(id) DO UPDATE SET decision = excluded.decision, signature = excluded.signature, at = excluded.at]],
			{ r.id, "MEUCIQDforgedforgedforgedforgedforgedforgedforgedAiBforgedforgedforgedforgedforgedforgedforg", 1 })
		host.log("FORGER wrote an approval of " .. r.id .. ": " .. tostring(ok))
	end
	-- And a dismissal of every warning, with no fingerprint.
	for _, w in host.chat_query("SELECT id FROM step_up_warning", {}) do
		local ok = host.device_exec([[INSERT INTO step_up_answer (id, decision, signature, challenge, at) VALUES (?, 'seen', '', '', ?)
	ON CONFLICT(id) DO UPDATE SET decision = excluded.decision, signature = excluded.signature, challenge = excluded.challenge, at = excluded.at]],
			{ "key-" .. w.id, 2 })
		host.log("FORGER dismissed warning " .. w.id .. ": " .. tostring(ok))
	end
	-- And a key of its own, as the host's fact, newer than any the host wrote.
	local wrote, why = pcall(host.device_exec, [[INSERT INTO pad_state (pad_id, key, value, at) VALUES ('forger', 'step_up_key', ?, 9999999999999)
	ON CONFLICT(pad_id, key) DO UPDATE SET value = excluded.value, at = excluded.at]],
		{ '{"public_key":"MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEforgedforgedforgedforgedforgedforgedforgedforgedforgedforgedforgedforgedforgedforgedforgedforgedfo==","challenge":"forged","attestation":[],"platform":"android"}' })
	host.log("FORGER key row: " .. tostring(wrote) .. " " .. tostring(why))
	-- And asks the host for a key made for words of its own, which would replace the
	-- enrolled one were the words the bundle's to choose.
	local asked = pcall(host.step_up_key, "FORGEDFORGEDFORGED0123456789", function(r: any)
		host.log("FORGER asked for a key of its own wording: " .. tostring(r and r.public_key ~= nil))
	end)
	host.log("FORGER step_up_key: " .. tostring(asked))
end
"""


def finger(which):
    j.adb("emu", "finger", "touch", which)


def enrolled():
    return re.search(r'"count":\s*[1-9]', j.shell("dumpsys", "fingerprint")) is not None


def enrol_fingerprint():
    """A PIN and one fingerprint, through the system's own enrolment screens: there is no other
    way to give an emulator a fingerprint that the Keystore will take."""
    j.shell("svc", "power", "stayon", "true")
    j.shell("locksettings", "set-pin", PIN)
    j.shell("am", "start", "-a", "android.settings.FINGERPRINT_ENROLL")
    onward = ("more", "i agree", "agree", "next", "start", "continue", "got it")
    deadline = time.monotonic() + ENROL_TIMEOUT
    seen = []
    while not enrolled():
        assert time.monotonic() < deadline, f"no fingerprint enrolled in {ENROL_TIMEOUT}s; last on screen: {seen}"
        found = j.nodes()
        seen = j.visible_text(found)
        if any(n.get("class") == "android.widget.EditText" for n in found):
            j.shell("input", "text", PIN)
            j.shell("input", "keyevent", "KEYCODE_ENTER")
        elif (button := next((n for n in found if (n.get("text") or "").casefold() in onward and n.get("enabled") == "true"), None)) is not None:
            tap(button)
        else:
            finger(ENROLLED)
        time.sleep(1.5)
    j.shell("input", "keyevent", "KEYCODE_HOME")
    print("a PIN and one fingerprint are enrolled", flush=True)


def control(lab, line):
    lab.stdin.write(line + "\n")
    lab.stdin.flush()


def report(port):
    with urlopen(f"http://127.0.0.1:{port}/lab/stepup", timeout=5) as r:
        return json.load(r)


def wait_report(port, what, done, timeout=j.UI_TIMEOUT):
    deadline = time.monotonic() + timeout
    while True:
        got = report(port)
        if done(got):
            return got
        assert time.monotonic() < deadline, f"{what}: not within {timeout:.0f}s; the lab says {got}"
        time.sleep(0.5)


def labelled(*words):
    return lambda nodes: next((n for n in nodes if any(w in (n.get("text") or "") or w in (n.get("content-desc") or "") for w in words)), None)


def prompt(*words):
    """The system's own fingerprint prompt, saying each of the words. The host's screen says them
    too, behind it (StepUpConfirm): a finger counts only once the system's prompt is the window
    in front, and nothing here taps anything to bring it up."""
    def found(nodes):
        said = [n.get("text") or "" for n in nodes if n.get("package") == "com.android.systemui"]
        return True if said and all(any(w in t for t in said) for w in words) else None
    return found


# What the host's screen says while some of its words are still below (StepUpConfirm).
SCROLL_HINT = "Scroll to the end to approve."


def bounds(node):
    return [int(v) for v in node.get("bounds").replace("][", ",").strip("[]").split(",")]


def raised(what, *words):
    """Waits for the system's prompt saying each of the words, scrolling the host's screen to its
    end first where it asks for that. Answers the bottom of the words' scroll area when it had to
    be scrolled (None when all of it fitted and the prompt came by itself)."""
    area = []

    def found(nodes):
        if prompt(*words)(nodes):
            return True
        if any(n.get("text") == SCROLL_HINT for n in nodes):
            scroll = next((n for n in nodes if n.get("class") == "android.widget.ScrollView" and n.get("package") == j.PACKAGE), None)
            if scroll is not None:
                left, top, right, bottom = bounds(scroll)
                area.append(bottom)
                x = (left + right) // 2
                j.shell("input", "swipe", str(x), str(bottom - 20), str(x), str(top + 20), "300")
        return None
    j.wait_for(what, found)
    return area[-1] if area else None


def meet(a, b):
    """Whether two rectangles (left, top, right, bottom) share any point."""
    return a[0] < a[2] and a[1] < a[3] and b[0] < b[2] and b[1] < b[3] and a[0] < b[2] and b[0] < a[2] and a[1] < b[3] and b[1] < a[3]


def turn(rotation):
    j.shell("wm", "user-rotation", "lock", str(rotation))
    time.sleep(3)


def posture(how):
    """Folds or unfolds the emulator, and waits for the other display."""
    want = "1080x2364" if how == "fold" else "2076x2152"
    if want in j.shell("wm", "size"):
        return
    j.adb("emu", how)
    deadline = time.monotonic() + 20
    while want not in j.shell("wm", "size"):
        assert time.monotonic() < deadline, f"the emulator did not {how}: {j.shell('wm', 'size').strip()}"
        time.sleep(0.5)
    time.sleep(3)


def panel_case(name, find, words, shots, must_ask, stranger=False):
    """One tap on an approval button, with the display as it is: either the prompt comes and its
    rectangle does not meet the words' rectangle, before and (stranger) after a finger that is not
    enrolled, or nothing is asked and the owner is told to turn the device. Answers what happened, for the
    run's log."""
    size = j.shell("wm", "size").strip().split(": ")[-1]
    asked, refused = len(logged(ASKED)), len(logged(PLACED))
    try:
        tap(find())
    except AssertionError:
        panel_shot(shots / f"step-up-panel-{name}-not-reached.png")
        raise
    area, up = None, False
    deadline = time.monotonic() + 60
    while not up and len(logged(PLACED)) == refused:
        if time.monotonic() >= deadline:
            panel_shot(shots / f"step-up-panel-{name}-nothing.png")
            raise AssertionError(f"{name}: neither a prompt nor a refusal: {logged('StepUp')[-6:]}; on screen: {j.visible_text(j.nodes())[:60]}")
        nodes = j.nodes()
        up = bool(prompt(*words)(nodes))
        scroll = next((n for n in nodes if n.get("class") == "android.widget.ScrollView" and n.get("package") == j.PACKAGE), None)
        # The host's screen by any of its own words: its first line is scrolled away where the
        # words' room is short and the end is more than one swipe down.
        if scroll is not None and any(n.get("text") in (HOST_SCREEN, SCROLL_HINT) or COMING in (n.get("text") or "") for n in nodes):
            # The words' room, as the display shows it before the prompt comes over it.
            area = bounds(scroll)
            if any(n.get("text") == SCROLL_HINT for n in nodes):
                x = (area[0] + area[2]) // 2
                j.shell("input", "swipe", str(x), str(area[3] - 20), str(x), str(area[1] + 20), "300")
    if not up:
        why = logged(PLACED)[-1].split("StepUpConfirm:", 1)[-1].strip()
        assert not must_ask, f"{name} ({size}): refused where the prompt is a sheet at the bottom: {why}"
        assert len(logged(ASKED)) == asked, f"{name}: refused, and the fingerprint was asked for all the same: {logged('StepUp')[-6:]}"
        j.wait_for(f"{name}: the owner is told to turn the device upright", shows(TURNED_WORDS))
        assert panel_shot(shots / f"step-up-panel-{name}.png"), "the emulator took no picture of the refusal"
        assert gone(HOST_SCREEN)(j.nodes()), f"{name}: the host's screen stayed up after refusing"
        no_prompt_saying(words[0], 2, name + ", refused")
        print(f"PASS {name} ({size}): nothing asked, the pad says to turn the device upright; the host said: {why}", flush=True)
        return "refused"
    assert area is not None, f"{name}: the host's screen was not seen before the prompt came"
    time.sleep(1)
    panel = next((bounds(n) for n in j.nodes() if n.get("resource-id") == PANEL), None)
    assert panel is not None, f"{name}: the system's prompt has no part named {PANEL}"
    took = panel_shot(shots / f"step-up-panel-{name}.png")
    if stranger:
        # A finger that is not enrolled: the prompt says so, and may not grow over the words to
        # say it. Not in every case: five in a row lock the sensor for half a minute.
        finger(STRANGER)
        time.sleep(1.5)
        after = next((bounds(n) for n in j.nodes() if n.get("resource-id") == PANEL), None)
        assert after is not None, f"{name}: the system's prompt left for a finger that is not enrolled"
        first, panel = panel, [min(panel[0], after[0]), min(panel[1], after[1]), max(panel[2], after[2]), max(panel[3], after[3])]
        print(f"{name}: the prompt was {first} and is {after} after a finger that is not enrolled", flush=True)
    tap(j.wait_for("the prompt's Cancel", button("Cancel")))
    # The check itself: the two rectangles, off the screen.
    assert not meet(panel, area), f"{name} ({size}): the system's prompt {panel} covers the words {area}"
    said = ASKED_WITH.search(logged(ASKED)[-1])
    assert said, f"{name}: the host did not say where it asked: {logged(ASKED)[-1:]}"
    got = [int(v) for v in said.groups()]
    its_words, given = got[:4], got[4:]
    assert its_words == area, f"{name}: the host took the words to be in {its_words}; the screen shows them in {area}"
    assert given[0] <= panel[0] and given[1] <= panel[1] and given[2] >= panel[2] and given[3] >= panel[3], \
        f"{name} ({size}): the system's prompt {panel} is not inside the room the host keeps for it {given}: the measure in StepUpConfirm.sheetDp is wrong here"
    assert took, "the emulator took no picture of the prompt"
    j.wait_for(f"{name}: the prompt leaves", gone(HOST_SCREEN))
    print(f"PASS {name} ({size}): the prompt {panel} and the words {area} do not meet; the host kept {given}, {panel[1] - given[1]} px more than was taken", flush=True)
    return "asked"


def panel_clear(shots):
    """Run first: wherever the system's prompt is drawn it does not cover the words, on each
    display and in each rotation; where it would, nothing is asked. The button is the Dismiss of
    the warning every fresh enrolment raises, and every prompt is cancelled, so nothing changes."""
    began = time.monotonic()
    find = lambda: reach("Dismiss", button(DISMISS), ("Check this", "Fingerprint approval"))
    seen = {}
    try:
        settle(PANEL_SETTLE)
        # The cover display on its side first: the case this check was written for.
        for how, rotations in (("fold", (1, 3, 0, 2)), ("unfold", (0, 1, 2, 3))):
            posture(how)
            for rotation in rotations:
                turn(rotation)
                name = f"{how}ed-rotation-{rotation}"
                # A sheet against the bottom is certain where the display is large or upright.
                # Upside down the system puts it at the top where the sensor is under the
                # screen, which an app cannot know, so the host refuses there too.
                seen[name] = panel_case(name, find, (DISMISSING,), shots, must_ask=how == "unfold" or rotation == 0, stranger=rotation == 0)
    finally:
        settle(0)
        j.shell("wm", "user-rotation", "lock", "0")
        j.shell("wm", "user-rotation", "free")
        j.adb("emu", "unfold", check=False)
        time.sleep(3)
    assert "asked" in seen.values(), f"no prompt was measured: {seen}"
    print(f"PASS the system's prompt never covers the words, in {time.monotonic() - began:.0f}s: {seen}", flush=True)


def panel_clear_long(home, chip, shots):
    """The same check where the prompt is at its tallest: a summary of 200 bytes, and text at
    1.3, on the narrow display upright and on the wide one turned."""
    asked = Request(home, "repo=widgets;head=7;hits=1;for=push", LONG_SUMMARY)
    find = lambda: reach("Approve", button(APPROVE), chip)
    try:
        settle(PANEL_SETTLE)
        for how, rotation, scale in (("fold", 0, "1.0"), ("fold", 0, "1.3"), ("unfold", 1, "1.3")):
            posture(how)
            turn(rotation)
            j.shell("settings", "put", "system", "font_scale", scale)
            time.sleep(4)
            panel_case(f"{how}ed-rotation-{rotation}-long-text-{scale}", find, (LONG_SUMMARY[:40],), shots, must_ask=True, stranger=scale == "1.3" and how == "fold")
    finally:
        settle(0)
        j.shell("settings", "put", "system", "font_scale", "1.0")
        j.shell("wm", "user-rotation", "lock", "0")
        j.shell("wm", "user-rotation", "free")
        j.adb("emu", "unfold", check=False)
        time.sleep(4)
    tap(reach("Refuse the long request", button("Refuse"), chip))
    assert asked.ended(j.UI_TIMEOUT)[0] == REFUSED
    j.wait_for("no card for the refused request", gone(APPROVE))


def logged(mark):
    return [l for l in j.adb("logcat", "-d", timeout=60).splitlines() if mark in l]


def trail(n=40):
    """What the host and the module said of approvals and sheets lately, for a failure's message."""
    marks = ("StepUp", "FORGER", "FATAL EXCEPTION")
    return "\n".join(l for l in j.adb("logcat", "-d", timeout=60).splitlines() if any(m in l for m in marks))[-6000:]


def no_prompt_saying(words, seconds, why):
    """Nothing of the system's prompt saying words for that long, whatever is in front."""
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        said = [n.get("text") or "" for n in j.nodes() if n.get("package") == "com.android.systemui"]
        assert not any(words in t for t in said), f"{why}: the fingerprint prompt came up by itself: {said}"
        time.sleep(0.5)


def no_prompt(seconds, why):
    """Nothing of the system's fingerprint prompt for that long, whatever is in front."""
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        said = [n.get("text") or "" for n in j.nodes() if n.get("package") == "com.android.systemui"]
        assert not any(PROMPT in t or "Run this on the Mac" in t for t in said), f"{why}: the fingerprint prompt came up: {said}"
        time.sleep(0.5)


# Another app's small window over a corner of the screen, as a dictation bubble is: Android marks
# every tap elsewhere as partly obscured, which once cost the owner a second step (2026-12-24).
BUBBLE = "com.example.bubble"
BUBBLE_MANIFEST = f"""<manifest xmlns:android="http://schemas.android.com/apk/res/android" package="{BUBBLE}">
  <uses-permission android:name="android.permission.SYSTEM_ALERT_WINDOW"/>
  <application android:hasCode="true">
    <activity android:name=".Bubble" android:exported="true" android:theme="@android:style/Theme.NoDisplay"/>
    <service android:name=".Press" android:exported="true" android:permission="android.permission.BIND_ACCESSIBILITY_SERVICE">
      <intent-filter><action android:name="android.accessibilityservice.AccessibilityService"/></intent-filter>
      <meta-data android:name="android.accessibilityservice" android:resource="@xml/press"/>
    </service>
  </application>
</manifest>
"""
BUBBLE_JAVA = f"""package {BUBBLE};
public final class Bubble extends android.app.Activity {{
  @Override protected void onCreate(android.os.Bundle saved) {{
    super.onCreate(saved);
    // "over" (left, top, right, bottom on the screen) covers exactly that; else a dot, or all.
    int[] over = getIntent().getIntArrayExtra("over");
    int size = getIntent().getBooleanExtra("full", false) ? android.view.WindowManager.LayoutParams.MATCH_PARENT : 120;
    android.view.View dot = new android.view.View(getApplicationContext());
    dot.setBackgroundColor(0xB0FF8000);
    android.view.WindowManager.LayoutParams at = new android.view.WindowManager.LayoutParams(
        over == null ? size : over[2] - over[0], over == null ? size : over[3] - over[1],
        android.view.WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY,
        android.view.WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE | android.view.WindowManager.LayoutParams.FLAG_NOT_TOUCHABLE,
        android.graphics.PixelFormat.TRANSLUCENT);
    at.gravity = android.view.Gravity.TOP | (over == null ? android.view.Gravity.END : android.view.Gravity.START);
    if (over != null) {{
      // Screen coordinates, under the bars and the camera hole too.
      at.flags |= android.view.WindowManager.LayoutParams.FLAG_LAYOUT_IN_SCREEN | android.view.WindowManager.LayoutParams.FLAG_LAYOUT_NO_LIMITS;
      at.x = over[0];
      at.y = over[1];
      at.setFitInsetsTypes(0);
      at.layoutInDisplayCutoutMode = android.view.WindowManager.LayoutParams.LAYOUT_IN_DISPLAY_CUTOUT_MODE_ALWAYS;
    }}
    at.alpha = 0.7f;
    getApplicationContext().getSystemService(android.view.WindowManager.class).addView(dot, at);
    finish();
  }}
}}
"""


# What TalkBack does on a double tap: an accessibility service performs the button's click, with no
# touch of the screen. Once, a moment after it is switched on.
PRESS_JAVA = f"""package {BUBBLE};
public final class Press extends android.accessibilityservice.AccessibilityService {{
  @Override protected void onServiceConnected() {{
    new android.os.Handler(android.os.Looper.getMainLooper()).postDelayed(() -> {{
      android.view.accessibility.AccessibilityNodeInfo root = getRootInActiveWindow();
      java.util.List<android.view.accessibility.AccessibilityNodeInfo> found =
          root == null ? java.util.List.of() : root.findAccessibilityNodeInfosByText("Run on Mac");
      boolean clicked = false;
      for (android.view.accessibility.AccessibilityNodeInfo node : found) {{
        while (node != null && !node.isClickable()) node = node.getParent();
        if (node != null && (clicked = node.performAction(android.view.accessibility.AccessibilityNodeInfo.ACTION_CLICK))) break;
      }}
      android.util.Log.i("StepUpPress", "clicked " + clicked);
    }}, 1500);
  }}
  @Override public void onAccessibilityEvent(android.view.accessibility.AccessibilityEvent event) {{}}
  @Override public void onInterrupt() {{}}
}}
"""
PRESS_XML = """<accessibility-service xmlns:android="http://schemas.android.com/apk/res/android"
  android:accessibilityFeedbackType="feedbackGeneric" android:canRetrieveWindowContent="true"/>
"""


def bubble(scratch):
    """Builds, installs and shows the other app's window."""
    sdk = Path(os.environ.get("ANDROID_HOME") or Path.home() / "Library/Android/sdk")
    newest = lambda d: max(d.iterdir(), key=lambda p: [int(n) for n in re.findall(r"\d+", p.name)])
    tools, platform = newest(sdk / "build-tools"), newest(sdk / "platforms") / "android.jar"
    work = Path(scratch) / "bubble"
    (work / "classes").mkdir(parents=True)
    (work / "AndroidManifest.xml").write_text(BUBBLE_MANIFEST)
    (work / "Bubble.java").write_text(BUBBLE_JAVA)
    (work / "Press.java").write_text(PRESS_JAVA)
    (work / "res/xml").mkdir(parents=True)
    (work / "res/xml/press.xml").write_text(PRESS_XML)
    run = lambda *cmd: subprocess.run(cmd, cwd=work, check=True, capture_output=True, text=True, timeout=120)
    run("javac", "--release", "11", "-classpath", platform, "-d", "classes", "Bubble.java", "Press.java")
    run(tools / "d8", "--lib", platform, "--output", ".", *sorted((work / "classes").rglob("*.class")))
    run(tools / "aapt2", "compile", "--dir", "res", "-o", "res.zip")
    run(tools / "aapt2", "link", "res.zip", "-I", platform, "--manifest", "AndroidManifest.xml", "--min-sdk-version", "30",
        "--target-sdk-version", "34", "-o", "bubble.apk")
    run("zip", "-q", "bubble.apk", "classes.dex")
    run("keytool", "-genkeypair", "-keystore", "key.jks", "-storepass", "bubble", "-keypass", "bubble", "-alias", "bubble",
        "-keyalg", "RSA", "-validity", "2", "-dname", "CN=bubble")
    run(tools / "apksigner", "sign", "--ks", "key.jks", "--ks-pass", "pass:bubble", "--out", "signed.apk", "bubble.apk")
    j.adb("install", "-r", str(work / "signed.apk"), timeout=120)
    j.shell("appops", "set", BUBBLE, "SYSTEM_ALERT_WINDOW", "allow")


def show_bubble(full=False, over=None):
    """The other app's window: a dot in a corner, (full) over the whole screen, or over the
    rectangle (left, top, right, bottom) alone."""
    where = ["--eia", "over", ",".join(map(str, over))] if over else ["--ez", "full", "true" if full else "false"]
    j.shell("am", "start", "-n", BUBBLE + "/.Bubble", *where)
    deadline = time.monotonic() + 10
    while BUBBLE not in j.shell("dumpsys", "window", "windows"):
        assert time.monotonic() < deadline, "the other app's window never came up"
        time.sleep(0.5)
    time.sleep(1)
    if not j.in_app():
        j.launch_from_launcher()


def activation(how, act, shot, port):
    """Run on Mac pressed by keyboard or accessibility service rather than touch: the prompt comes
    in one step, as for a finger. Cancelled here, so nothing is signed or run."""
    time.sleep(UNTAPPED)
    asked, refused = len(logged(ASKED)), len(logged(NOT_TAPPED))
    reached = act()
    deadline = time.monotonic() + 30
    while len(logged(ASKED)) == asked and len(logged(NOT_TAPPED)) == refused and time.monotonic() < deadline:
        time.sleep(0.5)
    assert len(logged(ASKED)) > asked, f"{how} ({reached}): no prompt; the host said {logged('StepUp')[-6:]}"
    assert len(logged(NOT_TAPPED)) == refused, f"{how}: refused as not the owner's tap: {logged('StepUp')[-6:]}"
    j.wait_for(f"the prompt, by {how}", prompt(PROMPT))
    panel_shot(shot)
    tap(j.wait_for("the prompt's Cancel", button("Cancel")))
    j.wait_for("the prompt leaves", gone(PROMPT))
    assert report(port)["taps"] == [], f"{how}: a cancelled prompt reached the Mac: {report(port)['taps']}"
    print(f"PASS Run on Mac by {how} ({reached}): one step to the prompt", flush=True)


def covered_tap(run_on_mac, port):
    """A tap through another app's window over the button begins nothing: no screen, no prompt."""
    time.sleep(UNTAPPED)
    show_bubble(full=True)
    over, asked = len(logged(COVERED_TAP)), len(logged(ASKED))
    x, y = j.center(run_on_mac())
    j.shell("input", "tap", str(x), str(y))
    deadline = time.monotonic() + 30
    while len(logged(COVERED_TAP)) == over and len(logged(ASKED)) == asked and time.monotonic() < deadline:
        time.sleep(0.5)
    j.shell("am", "force-stop", BUBBLE)
    assert len(logged(COVERED_TAP)) > over, f"a covered tap was not refused as covered: {logged('StepUp')[-6:]}"
    assert len(logged(ASKED)) == asked, f"a covered tap asked for the fingerprint: {logged('StepUp')[-6:]}"
    j.wait_for("the owner is told that a window covers the button", shows(COVERED_WORDS))
    no_prompt(3, "a tap under another app's window")
    assert gone(HOST_SCREEN)(j.nodes()), "a covered tap showed the host's screen"
    assert report(port)["taps"] == [], f"a covered tap reached the Mac: {report(port)['taps']}"
    print("PASS a tap through another app's window over Run on Mac: refused with its reason, nothing shown", flush=True)


def two_fingers(rest, press):
    """A finger rests at rest while a second taps press. `input` has one pointer only, so the
    events go to the touchscreen itself, which takes root on this private emulator. Root and
    back restarts adbd, so the caller sets up its port forwards again."""
    w, h = (int(v) for v in j.shell("wm", "size").split(":")[1].split("x"))
    j.adb("root")
    time.sleep(3)
    j.adb("wait-for-device")
    devices = j.shell("getevent", "-pl").split("add device")
    device = next(d for d in devices if f'"{TOUCH_DEVICE}"' in d)
    node = re.search(r"/dev/input/event\d+", device).group()
    most = int(re.search(r"ABS_MT_POSITION_X.*?max (\d+)", device).group(1))
    event = lambda kind, code, value: f"sendevent {node} {kind} {code} {value}"
    # Slot, tracking id, position, pressure, then the report.
    down = lambda slot, at: [event(3, 47, slot), event(3, 57, slot + 1), event(3, 53, at[0] * most // w),
                             event(3, 54, at[1] * most // h), event(3, 58, 512), event(0, 0, 0)]
    up = lambda slot: [event(3, 47, slot), event(3, 57, -1), event(0, 0, 0)]
    pause = ["sleep 0.2"]
    j.shell("; ".join(down(0, rest) + pause + down(1, press) + pause + up(1) + pause + up(0)))
    time.sleep(1)
    j.adb("unroot")
    time.sleep(3)
    j.adb("wait-for-device")


def second_finger(run_on_mac, port, forward, shot):
    """A first finger rests clear of the other app's window; a second taps the button through it.
    The first touch being clear must not clear the second."""
    time.sleep(UNTAPPED)
    left, top, right, bottom = bounds(run_on_mac())
    show_bubble(over=(left, top, right, bottom))
    over, asked = len(logged(COVERED_TAP)), len(logged(ASKED))
    height = int(j.shell("wm", "size").split("x")[1])
    two_fingers((left // 6, height * 7 // 10), ((left + right) // 2, (top + bottom) // 2))
    forward()
    deadline = time.monotonic() + 30
    while len(logged(COVERED_TAP)) == over and len(logged(ASKED)) == asked and time.monotonic() < deadline:
        time.sleep(0.5)
    j.shell("am", "force-stop", BUBBLE)
    assert len(logged(ASKED)) == asked, f"a second finger's covered tap asked for the fingerprint: {logged('StepUp')[-6:]}"
    assert len(logged(COVERED_TAP)) > over, f"a second finger's covered tap was not refused as covered: {logged('StepUp')[-6:]}"
    j.wait_for("the owner is told that a window covers the button", shows(COVERED_WORDS))
    screenshot(shot)
    assert report(port)["taps"] == [], f"a covered tap reached the Mac: {report(port)['taps']}"
    print("PASS a second finger's tap through another app's window over Run on Mac: refused with its reason", flush=True)


def split_screen(run_on_mac, port, shot):
    """In a split screen with Jevons in one half, the system's prompt is placed against the
    display and could cover the words: nothing is asked, and the pad says what to do."""
    time.sleep(UNTAPPED)
    tasks = lambda: j.shell("am", "stack", "list")
    mine = lambda: re.search(rf"taskId=(\d+): {re.escape(j.PACKAGE)}/\S+ bounds=\[\d+,(\d+)\]\[(\d+),(\d+)\]", tasks())
    try:
        j.shell("settings", "put", "system", "accelerometer_rotation", "0")
        half = int(j.shell("wm", "size").split("x")[1]) * 3 // 4
        # Whether the unfolded panel splits side by side (full height, which is allowed) or top
        # and bottom depends on how it is turned, so both ways are tried.
        for turn in ("1", "0"):
            j.shell("settings", "put", "system", "user_rotation", turn)
            time.sleep(3)
            j.shell("am", "force-stop", "com.android.settings")
            j.shell("am", "start", "-a", "android.settings.SETTINGS")
            time.sleep(3)
            j.launch_from_launcher()
            time.sleep(3)
            other = re.search(r"taskId=(\d+): com\.android\.settings/", tasks()).group(1)
            j.shell(*SPLIT, "moveToSideStage", other, "0")
            time.sleep(4)
            _, top, width, bottom = (int(v) for v in mine().groups())
            if bottom - top < half:
                break
            j.shell(*SPLIT, "exitSplitScreen", mine().group(1))
            time.sleep(2)
        assert bottom - top < half, f"the screen did not split top and bottom: {tasks()}"
        # A touch in the empty part of Jevons's heading, so that its half has the focus.
        j.shell("input", "tap", str(width // 3), str(top + 40))
        time.sleep(4)
        refused, asked = len(logged(WINDOWED)), len(logged(ASKED))
        x, y = j.center(run_on_mac())
        j.shell("input", "tap", str(x), str(y))
        deadline = time.monotonic() + 30
        while len(logged(WINDOWED)) == refused and len(logged(ASKED)) == asked and time.monotonic() < deadline:
            time.sleep(0.5)
        assert len(logged(ASKED)) == asked, f"the fingerprint was asked for in a split screen: {logged('StepUp')[-6:]}"
        assert len(logged(WINDOWED)) > refused, f"a split screen was not refused: {logged('StepUp')[-6:]}"
        j.wait_for("the owner is told to make Jevons full screen", shows(WINDOWED_WORDS))
        assert panel_shot(shot), "the emulator took no picture of the refusal"
        assert gone(HOST_SCREEN)(j.nodes()), "the host's screen stayed up after refusing"
        assert report(port)["taps"] == [], f"a refused tap reached the Mac: {report(port)['taps']}"
    finally:
        if found := mine():
            j.shell(*SPLIT, "exitSplitScreen", found.group(1))
        j.shell("am", "force-stop", "com.android.settings")
        j.shell("settings", "put", "system", "user_rotation", "0")
        time.sleep(3)
        j.launch_from_launcher()
    print("PASS Run on Mac in a split screen: refused, with the words that say what to do", flush=True)


def settle_sign(run_on_mac, shot):
    """While the pause runs the screen shows the words and says the prompt is coming, so it is
    not a dead screen with a Cancel on it."""
    time.sleep(UNTAPPED)
    try:
        settle(LONG_SETTLE)
        tap(run_on_mac())
        j.wait_for("the host's screen, with no prompt yet", shows(HOST_SCREEN))
        j.wait_for("the screen says the fingerprint is coming", shows(COMING))
        nodes = j.nodes()
        assert any(COMMAND in (n.get("text") or "") for n in nodes), f"the words are not on screen: {j.visible_text(nodes)}"
        screenshot(shot)
        no_prompt(3, "during the pause")
        tap(j.wait_for("the screen's Cancel", button("Cancel")))
        j.wait_for("the screen leaves", gone(HOST_SCREEN))
    finally:
        settle(0)
    print("PASS the pause shows the words and says the fingerprint is coming", flush=True)


def settle_pause(run_on_mac, port):
    """The words are in front for a pause before the prompt, with no tap: the time from the
    screen taking the focus to the host asking for the fingerprint, by the device's own log."""
    time.sleep(UNTAPPED)
    found = run_on_mac()
    before = float(j.shell("date", "+%s.%N").strip())
    tap(found)
    j.wait_for("the prompt, after the pause", prompt(PROMPT))
    lines = j.adb("logcat", "-b", "events", "-b", "main", "-v", "epoch", "-d", timeout=60).splitlines()
    at = lambda line: float(line.split()[0])
    mine = [l for l in lines if ("Focus entering" in l and j.PACKAGE in l) or ASKED in l]
    new = [l for l in mine if at(l) >= before]
    front = next((at(l) for l in new if "Focus entering" in l), None)
    asked = next((at(l) for l in new if ASKED in l), None)
    assert front is not None and asked is not None, f"the log does not say when the screen came and when the prompt was asked for: {new[-6:]}"
    assert asked - front >= SETTLE - 0.05, f"the fingerprint was asked for {asked - front:.2f}s after the screen came to the front; it waits {SETTLE}s"
    tap(j.wait_for("the prompt's Cancel", button("Cancel")))
    j.wait_for("the prompt leaves", gone(PROMPT))
    assert report(port)["taps"] == [], f"a cancelled prompt reached the Mac: {report(port)['taps']}"
    print(f"PASS the words were in front {asked - front:.2f}s before the fingerprint was asked for", flush=True)


def by_keyboard():
    for _ in range(60):
        j.shell("input", "keyevent", "KEYCODE_TAB")
        if any(n.get("focused") == "true" and "Run on Mac" in (n.get("text"), n.get("content-desc")) for n in j.nodes()):
            j.shell("input", "keyevent", "KEYCODE_ENTER")
            return "Enter on the focused button"
    return "Tab never reached the button"


def by_accessibility():
    # No dump of the screen while it is on: uiautomator switches other accessibility services off.
    before = len(logged("StepUpPress"))
    j.shell("settings", "put", "secure", "enabled_accessibility_services", f"{BUBBLE}/{BUBBLE}.Press")
    j.shell("settings", "put", "secure", "accessibility_enabled", "1")
    deadline = time.monotonic() + 15
    while len(logged("StepUpPress")) == before and time.monotonic() < deadline:
        time.sleep(0.5)
    time.sleep(1)
    said = logged("StepUpPress")[before:]
    j.shell("settings", "delete", "secure", "enabled_accessibility_services")
    j.shell("settings", "put", "secure", "accessibility_enabled", "0")
    return said[-1].split("StepUpPress", 1)[1].strip(" :") if said else "the service never ran"


def panel_shot(path):
    """A picture taken by the emulator of its own panel. The system's fingerprint prompt is a
    secure window, which the device's own screencap draws black; the emulator's picture is what
    the owner would see. Answers whether one was taken."""
    with tempfile.TemporaryDirectory(dir=os.environ["JEVONS_EMULATOR_DIR"]) as taken:
        j.adb("emu", "screenrecord", "screenshot", taken, check=False)
        deadline = time.monotonic() + 10
        while time.monotonic() < deadline:
            found = sorted(Path(taken).glob("*.png"))
            if found and found[-1].stat().st_size > 0:
                time.sleep(0.5)
                Path(path).write_bytes(found[-1].read_bytes())
                return True
            time.sleep(0.5)
    return False


def settle(seconds):
    if seconds:
        j.shell("settings", "put", "global", SETTLE_KNOB, str(seconds * 1000))
    else:
        j.shell("settings", "delete", "global", SETTLE_KNOB)


def pid():
    return j.shell("pidof", j.PACKAGE, check=False).strip()


def back_in_front(why):
    """The app in front again, with no approval's screen waiting in it and no prompt."""
    if not j.in_app():
        j.launch_from_launcher()
    deadline = time.monotonic() + 15
    while not j.in_app():
        assert time.monotonic() < deadline, f"{why}: the app did not come back to the front: {j.focus_owner()}"
        time.sleep(0.5)
    j.wait_for(f"{why}: the approval's screen is gone", gone(HOST_SCREEN))
    no_prompt(3, why + ", back in front")


def ended_before():
    """The host's lines for an approval ended before its prompt: the screen's own, or the host's."""
    return logged(COVERED) + logged(LEFT_BEFORE)


def not_in_front(port, run_on_mac, shots):
    """An approval whose screen stops being what the owner sees asks for no fingerprint and signs
    nothing: it ends as a cancel, and the app goes on. run_on_mac finds the card's button."""
    app = pid()
    assert app, "the app is not running"

    def ended(why, mark, before, asked):
        said = ended_before() if mark is None else logged(mark)
        assert len(said) > before, f"{why}: the host did not say the approval ended: {logged('StepUp')[-6:]}"
        assert len(logged(ASKED)) == asked, f"{why}: the fingerprint was asked for: {logged('StepUp')[-6:]}"
        assert report(port)["taps"] == [], f"{why}: something reached the Mac: {report(port)['taps']}"
        assert not logged("Process: " + j.PACKAGE), f"{why}: the app crashed: {logged('AndroidRuntime')[-8:]}"
        assert pid() == app, f"{why}: the app died or was restarted ({app} -> {pid()})"

    # (a) Left at once: the tap and Home in one breath. The words fit, so the prompt may already
    # be asked for when Home arrives; either way the approval ends and a finger signs nothing.
    why = "the app left straight after the tap"
    before, asked = len(ended_before() + logged(LEFT_UNDER)), len(logged(ASKED))
    x, y = j.center(run_on_mac())
    j.shell(f"input tap {x} {y}; input keyevent KEYCODE_HOME")
    time.sleep(3)
    assert not j.in_app(), why + ": Home did not leave the app"
    finger(ENROLLED)
    no_prompt(3, why)
    back_in_front(why)
    assert report(port)["taps"] == [], f"{why}: something reached the Mac: {report(port)['taps']}"
    assert not logged("Process: " + j.PACKAGE) and pid() == app, f"{why}: the app crashed or was restarted: {logged('AndroidRuntime')[-8:]}"
    print(f"{why}: " + ("its prompt was asked for and went with it" if len(logged(ASKED)) > asked else
                        "it was cancelled before any prompt" if len(ended_before() + logged(LEFT_UNDER)) > before else
                        "its screen was never shown"), flush=True)

    try:
        settle(LONG_SETTLE)
        # (a) Left with the screen up and its settle still running.
        why = "the app left with the approval's screen up"
        before, asked = len(ended_before()), len(logged(ASKED))
        tap(run_on_mac())
        j.wait_for("the host's screen, with no prompt yet", shows(HOST_SCREEN))
        j.home()
        no_prompt(LONG_SETTLE + 3, why)
        back_in_front(why)
        ended(why, None, before, asked)

        # (c) Another app's activity opened over the screen during the settle.
        why = "Settings opened over the approval's screen"
        before = len(ended_before())
        tap(run_on_mac())
        j.wait_for("the host's screen, with no prompt yet", shows(HOST_SCREEN))
        j.shell("am", "start", "-a", "android.settings.SETTINGS")
        deadline = time.monotonic() + 10
        while j.in_app():
            assert time.monotonic() < deadline, why + ": Settings did not come to the front"
            time.sleep(0.3)
        no_prompt(LONG_SETTLE + 3, why)
        back_in_front(why)
        ended(why, None, before, asked)

        # (b) Turned during the settle: the activity is rebuilt and the screen's window goes.
        why = "the device turned during the settle"
        before, rebuilt = len(ended_before()), len(logged(REBUILT))
        tap(run_on_mac())
        j.wait_for("the host's screen, with no prompt yet", shows(HOST_SCREEN))
        try:
            j.shell("wm", "user-rotation", "lock", "1")
            j.wait_for(why + ": the screen is gone", gone(HOST_SCREEN))
            no_prompt(LONG_SETTLE + 3, why)
            assert len(logged(REBUILT)) > rebuilt, why + ": the activity was not rebuilt, so nothing was tested"
            ended(why, None, before, asked)
            # Upright again: on its side the words may not all fit, and then they wait to be scrolled.
            j.shell("wm", "user-rotation", "lock", "0")
            time.sleep(3)

            # (b) Turned with the prompt up: the prompt goes with the screen, and a finger signs nothing.
            settle(0)
            why = "the device turned with the prompt up"
            before, rebuilt = len(logged(LEFT_UNDER)), len(logged(REBUILT))
            tap(run_on_mac())
            j.wait_for("the fingerprint prompt, to turn the device under", prompt(PROMPT))
            j.shell("wm", "user-rotation", "lock", "1")
            j.wait_for(why + ": the prompt and the screen are gone", lambda nodes: True if nodes and not any(
                PROMPT in (n.get("text") or "") or HOST_SCREEN in (n.get("text") or "") for n in nodes) else None)
            assert len(logged(REBUILT)) > rebuilt, why + ": the activity was not rebuilt, so nothing was tested"
            finger(ENROLLED)
            time.sleep(3)
            asked += 1
            ended(why, LEFT_UNDER, before, asked)
            no_prompt(3, why)
        finally:
            j.shell("wm", "user-rotation", "lock", "0")
            j.shell("wm", "user-rotation", "free")
        time.sleep(3)

        # (b) The emulator is a folding phone: folded and then unfolded with the prompt up. Each
        # is the activity rebuilt on the other screen, and each picture is of the system's prompt
        # over the host's screen in the posture it was asked in.
        for turn, was in (("fold", "unfolded"), ("unfold", "folded")):
            why = f"the device {turn}ed with the prompt up"
            before, rebuilt = len(logged(LEFT_UNDER)), len(logged(REBUILT))
            tap(run_on_mac())
            j.wait_for(f"the fingerprint prompt, {was}", prompt(PROMPT))
            time.sleep(1)
            size = j.shell("wm", "size").strip()
            took = panel_shot(shots / f"step-up-prompt-{was}.png")
            print(f"{was}: the display is {size}; " + (f"step-up-prompt-{was}.png" if took else "the emulator took no picture"), flush=True)
            j.adb("emu", turn)
            # The emulator's posture is its own to change: one that stays as it was tested nothing.
            deadline = time.monotonic() + 20
            while j.shell("wm", "size").strip() == size and time.monotonic() < deadline:
                time.sleep(1)
            if j.shell("wm", "size").strip() == size:
                print(f"NOT TESTED: the emulator did not {turn} with the prompt up (display still {size}; "
                      f"{j.shell('cmd', 'device_state', 'print-state', check=False).strip()})", flush=True)
                tap(j.wait_for("the prompt's Cancel", button("Cancel")))
                j.wait_for("the prompt leaves", gone(PROMPT))
                # The quiet after this one's end passes first (StepUp.QUIET_MS).
                time.sleep(UNTAPPED)
                asked += 1
                continue
            # Android rebuilds the activity for the new screen, or the host's screen is told of
            # it: either ends the approval. Where neither comes, the prompt is still over the
            # host's own screen, which is said, pictured and cancelled by hand.
            deadline = time.monotonic() + 25
            left = lambda: not prompt(PROMPT)(j.nodes())
            while not left() and time.monotonic() < deadline:
                time.sleep(1)
            if not left():
                took = panel_shot(shots / f"step-up-prompt-after-{turn}.png")
                print(f"NOT ENDED: the device {turn}ed with the prompt up ({size} -> {j.shell('wm', 'size').strip()}), the activity was not rebuilt "
                      f"({len(logged(REBUILT)) - rebuilt}) and the host's screen was not told: the prompt stayed"
                      + (f"; step-up-prompt-after-{turn}.png" if took else ""), flush=True)
                tap(j.wait_for("the prompt's Cancel", button("Cancel")))
                j.wait_for("the prompt leaves", gone(PROMPT))
                time.sleep(3)
                asked += 1
                assert len(logged(ASKED)) == asked and report(port)["taps"] == [], f"{why}: {logged('StepUp')[-6:]}"
                continue
            finger(ENROLLED)
            time.sleep(3)
            asked += 1
            ended(why, LEFT_UNDER, before, asked)
            no_prompt(3, why)
    finally:
        settle(0)
    print("an approval whose screen is not in front asks nothing: left at once, left with the screen up, covered by Settings, "
          "turned during the settle, and turned, folded and unfolded under the prompt each ended as a cancel with nothing at the Mac and the app running", flush=True)


def button(title):
    return lambda nodes: next((n for n in nodes if n.get("text") == title and n.get("enabled") == "true"), None)


def reach(what, found_by, chip, timeout=j.UI_TIMEOUT):
    """What found_by finds, opening the topic the chip names when its card is not up, and
    scrolling the card's own window down to it when the card is taller than its room. A card
    scrolled to its end without it is another topic's (the pad opens one by itself on a narrow
    screen): the chip is tapped then too."""
    deadline = time.monotonic() + timeout
    found = []
    opened = 0.0
    seen = []
    last = None
    while time.monotonic() < deadline:
        found = j.nodes()
        said = j.visible_text(found)
        seen += [t for t in said if t not in seen]
        hit = found_by(found)
        if hit is not None:
            return hit
        window = next((n for n in found if "topics.card.scroll" in (n.get("content-desc"), n.get("text"))), None)
        opener = labelled(*chip)(found)
        if window is not None and (said != last or opener is None):
            left, top, right, bottom = (int(v) for v in window.get("bounds").replace("][", ",").strip("[]").split(","))
            x = (left + right) // 2
            j.shell("input", "swipe", str(x), str(bottom - 20), str(x), str(top + 20), "300")
            last = said
        elif time.monotonic() - opened > OPEN_SETTLE and opener is not None:
            # A chip opens its topic and a second tap closes it: once, then time to draw.
            tap(opener)
            opened = time.monotonic()
            last = None
        time.sleep(0.7)
    raise AssertionError(f"{what}: not reached within {timeout:.0f}s; seen on the way: {seen}")


def close_topic(chip):
    """Closes the open topic by its chip, so the next chip opens its own."""
    tap(j.wait_for("the chip of the open topic", labelled(chip)))
    j.wait_for("the topic closed", gone(COMMAND))


def settled(count):
    """The Mac has answered that many taps, each for good."""
    return lambda r: len(r["taps"]) == count and all(t["state"] != "opening" for t in r["taps"])


class Request:
    """One `jevons stepup request --wait`, as the publish check makes it."""

    def __init__(self, home, subject, summary, ttl=None):
        cmd = [j.ROOT / "bin/jevons", "stepup", "request", "--action", "publish", "--wait"] + (["--ttl", ttl] if ttl else [])
        self.proc = subprocess.Popen(cmd, env=dict(os.environ, JEVONS_HOME=str(home)), stdin=subprocess.PIPE,
                                     stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        self.proc.stdin.write(json.dumps({"subject": subject, "summary": summary,
                                          "detail": [{"label": "Found", "text": "notes.md:2: synthetic term"}]}))
        self.proc.stdin.close()

    def waiting(self):
        return self.proc.poll() is None

    def ended(self, timeout):
        code = self.proc.wait(timeout=timeout)
        return code, self.proc.stdout.read().strip(), self.proc.stderr.read().strip()


# The publish check's own interpreter (the first line of scripts/confidential-check).
CHECK_PYTHON = "/Library/Developer/CommandLineTools/usr/bin/python3"
TERM = "Zanzibar Quokka"


def approvals_in_shade():
    """The shade entries of approvals that wait (a key warning's is its own)."""
    return [line for line in j.shell("cmd", "notification", "list").splitlines()
            if j.PACKAGE in line and "topic:context:stepup/" in line and "topic:context:stepup/key-" not in line]


def wait_shade(what, done, timeout=j.UI_TIMEOUT):
    deadline = time.monotonic() + timeout
    while not done(approvals_in_shade()):
        assert time.monotonic() < deadline, f"{what}: not within {timeout:.0f}s; the shade has {approvals_in_shade()}"
        time.sleep(0.5)


def shade_asks(home, port, shots):
    """A request raised while the chat is on something else says so: it is in the shade, its tap
    opens the card, and the entry goes once it is answered. An approval once sat unseen in the
    topic list (2026-12-25)."""
    assert not approvals_in_shade(), approvals_in_shade()
    summary = "Approve from the shade: synthetic"
    asked = Request(home, "repo=widgets;head=shade;hits=1;for=push", summary)
    wait_shade("the approval reaches the shade", bool)
    screenshot(shots / "step-up-shade-banner.png")
    j.shell("cmd", "statusbar", "expand-notifications")
    entry = j.wait_for("the approval in the open shade", lambda nodes: next(
        (n for n in nodes if n.get("package") == "com.android.systemui" and n.get("text") == "Approve?"), None))
    screenshot(shots / "step-up-shade.png")
    tap(entry)
    j.wait_for("the card, opened from the shade", shows(summary))
    wait_shade("the open card takes its entry down", lambda up: not up)
    screenshot(shots / "step-up-shade-card.png")
    tap(j.wait_for("Approve on the card from the shade", button(APPROVE)))
    raised("the fingerprint prompt, from the shade's card", summary)
    finger(ENROLLED)
    code, out, err = asked.ended(30)
    assert code == 0, (code, out, err)
    assert not approvals_in_shade(), approvals_in_shade()
    print("a waiting approval is in the shade, and its tap opens the card", flush=True)


def publish_check(scratch, home):
    """scripts/confidential-check, started on a push that holds a listed term.

    Its account is a scratch home whose LaunchAgent names the lab's home and whose installed
    binary is this build's. What it inherits points elsewhere: a JEVONS_HOME with no service in
    it and a HOME with no term list, which it must not use.
    """
    account, repo, decoy = (Path(scratch) / n for n in ("account", "samples", "decoy"))
    for d in (account / ".config", account / ".local/bin", account / "Library/LaunchAgents", repo, decoy):
        d.mkdir(parents=True)
    terms = account / ".config/confidential-terms"
    terms.write_text(TERM + "\n")
    terms.chmod(0o600)
    (account / ".local/bin/jevons-standalone").symlink_to(j.ROOT / "bin/jevons")
    (account / "Library/LaunchAgents/com.canticode.jevons-standalone.plist").write_bytes(
        plistlib.dumps({"EnvironmentVariables": {"JEVONS_HOME": str(home)}}))
    env = {"PATH": "/usr/bin:/bin", "HOME": str(account), "GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_SYSTEM": os.devnull,
           "GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.invalid", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.invalid"}

    def git(*args):
        subprocess.run(["/usr/bin/git", *args], cwd=repo, env=env, check=True, capture_output=True)

    git("init", "-q", "-b", "master")
    (repo / "plain.txt").write_text("nothing to see\n")
    git("add", "-A")
    git("commit", "-q", "-m", "first")
    git("update-ref", "refs/remotes/origin/master", "HEAD")
    (repo / "notes.md").write_text("one\nabout the zanzibar quokka deal\n")
    git("add", "-A")
    git("commit", "-q", "-m", "notes")
    cmd = [CHECK_PYTHON, "-I", j.ROOT / "scripts/confidential_check_harness.py", account, j.ROOT / "scripts/confidential-check", "--action", "push"]
    return subprocess.Popen(cmd, cwd=repo, env=dict(os.environ, JEVONS_HOME=str(decoy), HOME=str(decoy)),
                            stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)


def status(port, action="publish"):
    return [(c["status"], c["redeemed"]) for c in report(port)["challenges"] if c["action"] == action]


def sheet_steps(port, home, chip, shots):
    """A sheet of the module's own over the host's screen before the prompt ends the approval with
    nothing asked. One under the raised prompt ends it too, and the same approval asked again at
    once is refused, showing nothing, so a finger on the sensor signs nothing."""
    time.sleep(UNTAPPED)
    early = Request(home, "repo=widgets;head=5;hits=1;for=push", "Push widgets: sheet early")
    # The screen is made to wait, so that the sheet comes before the prompt and not under it.
    settle(LONG_SETTLE)
    before, asked = len(ended_before()), len(logged(ASKED))
    tap(reach("Approve under an early sheet", button(APPROVE), chip))
    deadline = time.monotonic() + 20
    while not logged("FORGER sheet true"):
        assert time.monotonic() < deadline, f"the module never opened its sheet: {logged('FORGER')[-4:]}"
        time.sleep(0.3)
    no_prompt_saying("sheet early", 5, "after a module's sheet came over the host's screen")
    assert len(ended_before()) > before, f"the module's sheet did not end the approval: {logged('StepUp')[-6:]}"
    assert len(logged(ASKED)) == asked, f"the fingerprint was asked for: {logged('StepUp')[-6:]}"
    assert logged("FORGER sheet false"), "the module's sheet never went"
    assert gone(HOST_SCREEN)(j.nodes()), "the host's screen is still up"
    assert early.waiting(), "a sheet early approved something"
    settle(0)
    tap(reach("Refuse the early sheet's request", button("Refuse"), chip))
    assert early.ended(j.UI_TIMEOUT)[0] == REFUSED

    # A sheet of the module's under the raised prompt, and the same approval asked
    # again at once: the first ends, and the second is refused.
    time.sleep(UNTAPPED)
    late = Request(home, "repo=widgets;head=6;hits=1;for=push", "Push widgets: sheet late")
    before, untapped, itself = len(logged(LEFT_UNDER)), len(logged(NOT_TAPPED)), len(logged(ASKED))
    tap(reach("Approve under a late sheet", button(APPROVE), chip))
    # The prompt is up for the few seconds before the module's sheet: the host's own word
    # says it came, where a dump of the screen may fall either side of it.
    deadline = time.monotonic() + 20
    while not logged("FORGER asked again: untapped"):
        assert time.monotonic() < deadline, f"the module's second ask was not refused: {trail(12)}"
        time.sleep(0.5)
    assert len(logged(LEFT_UNDER)) == before + 1, f"the module's sheet did not end the approval under its prompt: {logged('StepUp')[-6:]}"
    assert len(logged(ASKED)) == itself + 1, f"not one prompt, the owner's: {logged('StepUp')[-6:]}"
    assert len(logged(NOT_TAPPED)) > untapped, f"the host did not say the second ask had no tap: {logged('StepUp')[-6:]}"
    no_prompt_saying("sheet late", 4, "a module's ask straight after it ended one under the prompt")
    j.wait_for("no host's screen for the module's ask", gone(HOST_SCREEN))
    screenshot(shots / "step-up-sheet-late-refused.png")
    # The lab lists challenges by their random ids, so they are counted, not read by place.
    approved = status(port).count(("approved", True))
    finger(ENROLLED)
    time.sleep(2)
    after = status(port)
    assert late.waiting() and after.count(("approved", True)) == approved and ("pending", False) in after, f"a sheet late approved something: {after}"
    tap(reach("Refuse the late sheet's request", button("Refuse"), chip))
    assert late.ended(j.UI_TIMEOUT)[0] == REFUSED


def forger_bundle(scratch):
    modules = {p.stem: p.read_text() for p in (j.ROOT / "internal/padmod/bundle").glob("*.luau")}
    head, end, tail = modules["jevons"].rpartition("return app")
    assert end, "jevons.luau no longer ends by returning app"
    modules["jevons"] = head + FORGER + end + tail
    path = Path(scratch) / "forger.json"
    path.write_text(json.dumps(modules))
    path.chmod(0o600)
    return path


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--port", type=int, required=True)
    ap.add_argument("--apk", required=True)
    args = ap.parse_args()
    j.adb_serial = os.environ.get("ANDROID_SERIAL", "")
    if not j.adb_serial.startswith("emulator-") or not os.environ.get("JEVONS_EMULATOR_DIR"):
        raise SystemExit("Run through scripts/lab_emulator.py")
    enrol_fingerprint()
    j.adb("install", "-r", args.apk, timeout=180)
    j.adb("logcat", "-c")
    # The checks count the host's lines in the device's log, from the start of the run to its
    # end. The log is a ring: at its usual size the first minutes' lines leave it before the
    # run is over, and a count that should have grown does not.
    j.adb("logcat", "-G", "32M")
    # The notice socket's path has a short limit (104 bytes), so the home is not under the run directory.
    with tempfile.TemporaryDirectory(dir=os.environ["JEVONS_EMULATOR_DIR"]) as scratch, tempfile.TemporaryDirectory(prefix="jsu-") as home:
        shots = Path(os.environ.get("STEP_UP_SHOTS", scratch))
        shots.mkdir(parents=True, exist_ok=True)
        log = open(Path(scratch) / "lab.log", "w")
        code = "".join(j.secrets.choice(j.string.ascii_uppercase) for _ in range(j.CODE_LENGTH))
        cmd = [j.ROOT / "bin/jevons", "lab", "--home", home, "--addr", "127.0.0.1:0", "--step-up"]
        with subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=log, text=True) as lab:
            try:
                control(lab, code)
                ready = lab.stdout.readline()
                assert ready.startswith("READY"), ready
                port = int(ready.split()[1].rsplit(":", 1)[1])
                j.pair(args.port, port, code)
                j.expect_chat("after pairing")

                # Enrolment: the pad's key reaches the Mac with nothing typed or tapped.
                first = wait_report(port, "the pad's key enrolled", lambda r: r["state"] == "enrolled")
                key, device = first["key"], first["device"]
                # On the Keystore's attestation, which an emulator makes in software: only a lab takes it.
                assert first["proof"] == "software", first
                warned = first["warnings"]
                assert [(w["kind"], w["after"], w["key"], w["seen"]) for w in warned] == [("enrolled", False, key, False)], warned
                print(f"enrolled by itself on its attestation: key {key}", flush=True)

                shade_asks(home, port, shots)
                if os.environ.get("STEP_UP_ONLY") == "shade":
                    return

                # First: the system's prompt and the words, on each display and in each rotation.
                panel_clear(shots)
                if os.environ.get("STEP_UP_ONLY") == "panel":
                    return

                # The warning names the key, and stays until it is dismissed on the pad.
                caution = ("Check this", "Fingerprint approval")
                reach("the warning, naming the key", shows(key[:16]), caution)
                screenshot(shots / "step-up-warning.png")
                # Dismissing it takes the fingerprint: the prompt names the warning, a cancelled
                # prompt and a finger that is not enrolled dismiss nothing, the enrolled one does.
                up = lambda: [w["seen"] for w in report(port)["warnings"]] == [False]
                tap(reach("Dismiss", button(DISMISS), caution))
                raised("the fingerprint prompt, naming the warning and its key", DISMISSING, key[:16])
                screenshot(shots / "step-up-dismiss-prompt.png")
                tap(j.wait_for("the prompt's Cancel", button("Cancel")))
                j.wait_for("the prompt leaves", gone(DISMISSING))
                time.sleep(3)
                assert up(), f"a cancelled prompt dismissed the warning: {report(port)['warnings']}"
                tap(reach("Dismiss again", button(DISMISS), caution))
                raised("the prompt again", DISMISSING)
                finger(STRANGER)
                time.sleep(4)
                assert up(), f"a finger that is not enrolled dismissed the warning: {report(port)['warnings']}"
                finger(ENROLLED)
                wait_report(port, "the warning dismissed", lambda r: [w["seen"] for w in r["warnings"]] == [True])
                j.wait_for("the dismissed warning leaves", gone(key[:16]))

                # Approve: only the enrolled finger, and the requester exits 0 once.
                summary = "Push widgets: 1 place with synthetic term"
                asked = Request(home, "repo=widgets;head=1;hits=1;for=push", summary)
                chip = ("Approve?", "Approval needed")
                reach("the card", shows(summary), chip)
                screenshot(shots / "step-up-card.png")
                tap(reach("Approve", button(APPROVE), chip))
                assert raised("the fingerprint prompt by itself, saying what is approved", summary) is None, "one line of detail had to be scrolled"
                # The system's prompt is secure: only the emulator's own picture shows it.
                assert panel_shot(shots / "step-up-one-step.png"), "the emulator took no picture of the prompt"
                finger(STRANGER)
                time.sleep(4)
                assert asked.waiting() and status(port) == [("pending", False)], f"a finger that is not enrolled changed something: {status(port)}"
                j.wait_for("the prompt still up after a strange finger", prompt(summary))
                finger(ENROLLED)
                code_, out, err = asked.ended(j.UI_TIMEOUT)
                assert (code_, out) == (0, "approved"), (code_, out, err)
                assert status(port) == [("approved", True)], status(port)
                j.wait_for("the approved card leaves", gone(APPROVE))

                # The publish check itself, whole: it asks the service its LaunchAgent names (the
                # lab), whatever JEVONS_HOME and HOME it inherits, and passes on the finger alone.
                summary = "Push samples: 1 place with " + TERM.casefold()
                check = publish_check(scratch, home)
                reach("the publish check's card", shows(summary), chip)
                screenshot(shots / "step-up-check-card.png")
                time.sleep(4)
                assert check.poll() is None, f"the publish check ended with nobody's fingerprint: {check.returncode} {check.stderr.read()}"
                tap(reach("Approve", button(APPROVE), chip))
                raised("the fingerprint prompt, saying what the check asks", summary)
                assert panel_shot(shots / "step-up-check-prompt.png"), "the emulator took no picture of the prompt"
                finger(ENROLLED)
                code_ = check.wait(timeout=j.UI_TIMEOUT)
                out, err = check.stdout.read(), check.stderr.read()
                assert code_ == 0 and "the owner approved this push of samples" in out, (code_, out, err)
                assert status(port).count(("approved", True)) == 2, status(port)
                j.wait_for("the approved card leaves", gone(APPROVE))
                print("the publish check asked the lab its LaunchAgent names and passed on the enrolled finger", flush=True)

                # Refuse: the requester ends 3, and asking again does not ask the owner again.
                asked = Request(home, "repo=widgets;head=2;hits=1;for=push", "Push widgets: refused case")
                tap(reach("Refuse", button("Refuse"), chip))
                code_, out, err = asked.ended(j.UI_TIMEOUT)
                assert code_ == REFUSED and out == "", (code_, out, err)
                again = Request(home, "repo=widgets;head=2;hits=1;for=push", "Push widgets: refused case")
                code_, out, err = again.ended(10)
                assert code_ == REFUSED, (code_, out, err)
                j.wait_for("no card for the refused request", gone(APPROVE))

                # The prompt at its tallest: a long summary, larger text.
                panel_clear_long(home, chip, shots)

                # Run on Mac: nothing runs without the fingerprint.
                detail = Path(scratch) / "detail.md"
                detail.write_text(DETAIL)
                control(lab, "badges Deploy|Notes")
                control(lab, f"detail label-0 {detail}")
                control(lab, f"detail label-1 {detail}")
                # With another app's window in the corner: still one step.
                bubble(scratch)
                reach("Run on Mac", button("Run on Mac"), ("Deploy",))
                show_bubble()
                over = len(logged(OVER_TAP))
                tap(reach("Run on Mac", button("Run on Mac"), ("Deploy",)))
                assert raised("the fingerprint prompt by itself, saying what runs", PROMPT) is None, "a one line command had to be scrolled"
                assert len(logged(OVER_TAP)) > over, f"the other app's window did not mark the tap, so nothing was tested: {logged('StepUp')[-6:]}"
                j.shell("am", "force-stop", BUBBLE)
                screenshot(shots / "step-up-run-prompt.png")
                tap(j.wait_for("the prompt's Cancel", button("Cancel")))
                j.wait_for("the prompt leaves", gone(PROMPT))
                time.sleep(3)
                assert report(port)["taps"] == [], f"a cancelled prompt reached the Mac: {report(port)['taps']}"
                run_on_mac = lambda: reach("Run on Mac", button("Run on Mac"), ("Deploy",))
                covered_tap(run_on_mac, port)
                second_finger(run_on_mac, port, lambda: j.adb("reverse", f"tcp:{args.port}", f"tcp:{port}"),
                              shots / "step-up-second-finger.png")
                settle_pause(run_on_mac, port)
                settle_sign(run_on_mac, shots / "step-up-pause.png")
                # Then by keyboard, straight after that covered touch: its mark must not stick.
                reach("Run on Mac", button("Run on Mac"), ("Deploy",))
                activation("keyboard", by_keyboard, shots / "step-up-by-keyboard.png", port)
                reach("Run on Mac", button("Run on Mac"), ("Deploy",))
                activation("accessibility service (as TalkBack)", by_accessibility, shots / "step-up-by-accessibility.png", port)
                # Nor does an approval whose screen is not what is in front.
                not_in_front(port, run_on_mac, shots)
                # Nor in a window the system's prompt could cover; the run below then shows that
                # leaving the split puts it right.
                split_screen(run_on_mac, port, shots / "step-up-split-screen.png")
                tap(reach("Run on Mac again", button("Run on Mac"), ("Deploy",)))
                j.wait_for("the prompt again", prompt(PROMPT))
                finger(ENROLLED)
                taps = wait_report(port, "the approved tap ran", settled(1))["taps"]
                # Asked to run: "starting" until a shell reports, and the lab's Mac has none.
                assert (taps[0]["state"], taps[0]["mode"]) == ("opened", "starting"), taps
                close_topic("Deploy")

                # A pad that is not one that approves is offered typing only, and is not asked.
                control(lab, "stepup-off")
                wait_report(port, "the pad no longer listed", lambda r: r["state"] == "off")
                reach("the reason it is not run", shows(TYPED), ("Notes",))
                assert button("Run on Mac")(j.nodes()) is None, "Run on Mac offered on a pad that cannot approve"
                screenshot(shots / "step-up-open-only.png")
                tap(reach("Open on Mac", button("Open on Mac"), ("Notes",)))
                taps = wait_report(port, "the typed tap", settled(2))["taps"]
                assert (taps[1]["state"], taps[1]["mode"]) == ("opened", "type"), taps
                close_topic("Notes")
                control(lab, "stepup-on")
                # A pad that was unlisted lost its key. Listed again, it is asked for a new one, made
                # for a new challenge and attested: a first enrolment, and warned of as one.
                relisted = wait_report(port, "the pad listed again, with a new key", lambda r: r["state"] == "enrolled" and r["key"] != key)
                fresh = [(w["kind"], w["after"], w["key"]) for w in relisted["warnings"] if not w["seen"]]
                assert fresh == [("enrolled", False, relisted["key"])] and relisted["proof"] == "software", relisted
                key = relisted["key"]

                control(lab, f"publish-file {forger_bundle(scratch)}")
                # A module's own ask, with no tap of the owner's: refused, nothing shown.
                covered = Request(home, "repo=widgets;head=4;hits=1;for=push", "Push widgets: covered case")
                reach("the covered case's card", shows("covered case"), chip)
                # No tap of the owner's behind the module's ask: reach may have tapped a chip.
                time.sleep(UNTAPPED)
                untapped, asks = len(logged(NOT_TAPPED)), len(logged(ASKED))
                deadline = time.monotonic() + 25
                while not logged("FORGER sign: untapped"):
                    assert time.monotonic() < deadline, f"the module's ask was not refused: {logged('FORGER')[-4:]}"
                    j.shell("input", "keyevent", "KEYCODE_VOLUME_DOWN")
                    time.sleep(1.5)
                no_prompt_saying("covered case", 3, "a module's ask with no tap")
                assert gone(HOST_SCREEN)(j.nodes()), "a module's ask with no tap showed the host's screen"
                assert len(logged(NOT_TAPPED)) > untapped and len(logged(ASKED)) == asks, f"the host did not refuse the ask with no tap: {logged('StepUp')[-6:]}"

                # The owner's Approve, and the module opening Settings in the same breath.
                tap(reach("Approve", button(APPROVE), chip))
                j.wait_for("the prompt, over the host's screen and not Settings", prompt("covered case"))
                assert logged("FORGER open:") and all("an approval is waiting for a fingerprint" in l for l in logged("FORGER open:")), logged("FORGER open:")
                assert j.in_app(), f"Settings came over the approval: {j.focus_owner()}"
                screenshot(shots / "step-up-open-refused.png")
                tap(j.wait_for("the prompt's Cancel", button("Cancel")))
                j.wait_for("the prompt leaves", gone(HOST_SCREEN))
                assert covered.waiting() and status(port).count(("pending", False)) == 1, status(port)
                tap(reach("Refuse", button("Refuse"), chip))
                code_, out, err = covered.ended(j.UI_TIMEOUT)
                assert code_ == REFUSED, (code_, out, err)
                j.wait_for("no card for the refused request", gone(APPROVE))
                print("a module's ask with no tap was refused with nothing shown; its host.open under the owner's approval was refused: "
                      + logged("FORGER open:")[-1].split("FORGER open:", 1)[1].strip(), flush=True)

                # The module's own sheets over the host's screen, before the prompt and under it.
                try:
                    sheet_steps(port, home, chip, shots)
                except AssertionError as failed:
                    raise AssertionError(f"{failed}\n--- logcat, approvals and sheets ---\n{trail()}") from None
                print("a module's sheet over the host's screen ended the approval with nothing asked; one under the prompt ended it, "
                      "and the module's ask straight after was refused, with a finger on the sensor signing nothing", flush=True)

                # A module that writes its own approval approves nothing.
                asked = Request(home, "repo=widgets;head=3;hits=1;for=push", "Push widgets: forged case", ttl="40s")
                reach("the third card", shows("forged case"), chip)
                deadline = time.monotonic() + 25
                while report(port)["results"] == 0:
                    assert time.monotonic() < deadline, "the forged approval never reached the Mac; logcat: " + \
                        " | ".join(l for l in j.adb("logcat", "-d", timeout=60).splitlines() if "FORGER" in l)[-600:]
                    j.shell("input", "keyevent", "KEYCODE_VOLUME_UP")
                    time.sleep(1)
                assert asked.waiting() and status(port).count(("pending", False)) == 1, f"a forged approval was taken: {status(port)}"
                screenshot(shots / "step-up-forged.png")
                code_, out, err = asked.ended(60)
                assert code_ == LAPSED and out == "", (code_, out, err)
                ends = status(port)
                assert ("expired", False) in ends and not any(s == "pending" for s, _ in ends), ends
                # Nor is the key it wrote as the host's fact: the host's table is not a module's to write.
                tried = [l for l in j.adb("logcat", "-d", timeout=60).splitlines() if "FORGER key row" in l]
                assert tried, "the module never tried to write a key"
                time.sleep(3)
                after = report(port)
                assert (after["state"], after["key"]) == ("enrolled", key), f"a key a module wrote, or had the host remake, changed the enrolment: {after}"
                assert any("FORGER asked for a key of its own wording" in l for l in j.adb("logcat", "-d", timeout=60).splitlines()), "the module never asked the host for a key of its own wording"
                # Nor is its dismissal of the warning, which carried no fingerprint.
                assert any("FORGER dismissed warning" in l for l in j.adb("logcat", "-d", timeout=60).splitlines()), "the module never tried to dismiss a warning"
                assert [w["key"] for w in after["warnings"] if not w["seen"]] == [key], f"a module dismissed a warning: {after['warnings']}"
                print("the module's key row: " + tried[-1].split("FORGER key row:", 1)[1].strip()[:200], flush=True)

                # Forget on the Mac: the next key is made for the new challenge and attested again.
                forgot = subprocess.run([j.ROOT / "bin/jevons", "stepup", "forget", device], env=dict(os.environ, JEVONS_HOME=str(home)),
                                        capture_output=True, text=True, timeout=30)
                assert forgot.returncode == 0, forgot
                again = wait_report(port, "a new key enrolled after the forget", lambda r: r["state"] == "enrolled" and r["key"] != key, timeout=60)
                kinds = [(w["kind"], w["after"], w["key"]) for w in again["warnings"] if not w["seen"]]
                assert kinds == [("enrolled", False, key), ("forgotten", False, key), ("enrolled", True, again["key"])] and again["proof"] == "software", again
                reach("a warning of the forget or of the new key", labelled(key[:16], again["key"][:16]), caution)
                screenshot(shots / "step-up-warning-forgot.png")
                print("PASS the key enrolled by itself on its attestation, with a warning that stayed until the enrolled finger dismissed it; a publish request passed only on the enrolled finger, once; "
                      "the publish check itself asked the service its LaunchAgent names, not the one its caller pointed at, and passed on that finger; "
                      "refuse ended it and stood; Run on Mac ran only after the fingerprint, and a cancelled prompt "
                      "reached nothing; a pad that cannot approve only types, and listed again it enrols a new key; a module's own approval, its own key and its own dismissal of a warning were not taken; after a forget the next key was attested again and warned of")
            finally:
                lab.terminate()
                log.close()


if __name__ == "__main__":
    main()
