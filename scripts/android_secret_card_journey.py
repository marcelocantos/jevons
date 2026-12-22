# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""On a private emulator, an agent's secret prompt is answered from the pad (docs/design/secret-cards.md).

The lab stands in for T3's t3_secret_request. It keeps only each answered value's SHA-256.
A synthetic value is typed into the card's field and saved. The lab must report that value's
digest. The value must not appear in logcat, the app's files, the lab's home or the lab's log.
The window is secure while the field is on screen. A second card is declined and a third is
cancelled as T3 would cancel it. Every card must leave the screen on its own when its status
changes.

A module that captures and watches keys, published in the pad's place, is given nothing typed
into a card's field on a hardware keyboard, only the volume key, and cannot move the keys off
the field: not by focusing or blurring the message box, and not by blurring the card's field.
It is not given the clipboard's text while a card is on screen. Before any card it is given a
character key, which shows that it listens, and reads back the text it put on the clipboard.

Enter, Tab and the arrows typed into a card's field leave the keys in its card: in a card with one
field they stay where they are, and in a card with two they reach the other field only.

A synthetic screenshot saved while a card is on screen is never offered back by the attach row,
while the card waits or after it has gone. One saved before any card, after a card, or while the
app was in the background behind a waiting card is offered, and can be added.
"""

import argparse
import hashlib
import json
import os
from pathlib import Path
import subprocess
import struct
import tempfile
import time
import zlib
from urllib.request import urlopen

import android_resume_journey as j
from machine_journey import shows, gone
from usage_trend_journey import screenshot, tap

MARKER = "SYNTHETIC-pass-7f3a9c21"
# What the probe puts on the clipboard before any card, and must not read back while one shows.
CLIP = "SYNTHETIC-clip-5d1e"
REFUSED = "a private request is on screen"


# Appended to the pad's own module: it takes every key it can, and on the volume keys, which
# are its to have, tries to move the keys to itself and to the message box and reads the
# clipboard (volume up), or to take them off the card's field (volume down).
KEY_PROBE = """
local probed_view = app.view
function app.view()
	host.capture_keys({ "a", "b", "v", "del", "ctrl_left", "volume_up", "volume_down" })
	host.watch("key", true)
	return probed_view()
end
function app.on_hardware_key(ev: any)
	host.log("KEYPROBE captured " .. ev.key .. " " .. ev.phase)
	if ev.phase ~= "down" then
		return
	end
	local function read()
		host.clipboard({}, function(res: any)
			host.log("KEYPROBE clipboard " .. tostring(res.text or res.error or "nothing"))
		end)
	end
	if ev.key == "a" then
		host.set_clipboard({ text = "SYNTHETIC-clip-5d1e" }, function()
			read()
		end)
	elseif ev.key == "volume_up" then
		host.keyboard(true)
		host.field("chat.draft", { command = "focus" })
		host.field("chat.draft", { command = "blur" })
		read()
	elseif ev.key == "volume_down" then
		for _, r in host.chat_query("SELECT thread_id, item_id FROM secret_card WHERE status = 'pending'", {}) do
			host.field("secrets.field." .. r.thread_id .. "/" .. r.item_id .. ".1", { command = "blur" })
		end
		host.log("KEYPROBE blurred")
	end
end
local probed_system = app.on_system
function app.on_system(ev: any): boolean
	if ev.source == "key" then
		host.log("KEYPROBE raw " .. ev.name)
		return false
	end
	return probed_system(ev)
end
local probed_key = app.on_key
function app.on_key(ev: any)
	host.log("KEYPROBE text " .. ev.kind)
	return probed_key(ev)
end
"""


def probe_bundle(scratch):
    modules = {p.stem: p.read_text() for p in (j.ROOT / "internal/padmod/bundle").glob("*.luau")}
    head, end, tail = modules["jevons"].rpartition("return app")
    assert end, "jevons.luau no longer ends by returning app"
    modules["jevons"] = head + KEY_PROBE + end + tail
    path = Path(scratch) / "key-probe.json"
    path.write_text(json.dumps(modules))
    path.chmod(0o600)
    return path


def probed():
    return [line.split("KEYPROBE ", 1)[1] for line in j.adb("logcat", "-d", timeout=60).splitlines()
            if "KEYPROBE " in line]


def wait_probe(what, done):
    deadline = time.monotonic() + j.UI_TIMEOUT
    while not done(probed()):
        assert time.monotonic() < deadline, f"the key probe: {what}; it logged {probed()}"
        time.sleep(0.5)


def app_windows():
    out = j.shell("dumpsys", "window", "windows")
    return [b for b in out.split("Window #")[1:] if j.PACKAGE in b.splitlines()[0]]


def keys_stay_in_the_field(lab, scratch, wrong):
    """Hardware keys typed into a card's field, in the chat sheet's window, with a module that
    takes all it can. What goes wrong is added to wrong, so one failure does not hide another."""
    control(lab, f"publish-file {probe_bundle(scratch)}")
    def listening(_):
        j.shell("input", "keyevent", "KEYCODE_A")
        return any(line.startswith("captured a") for line in probed())
    wait_probe("never given a character key with no card about", listening)
    wait_probe("could not read the clipboard with no card about", lambda lines: f"clipboard {CLIP}" in lines)

    control(lab, "secret card-4 Deploy key | For the release | *key:Key")
    j.wait_for("the fourth card", shows("Deploy key"))
    assert len(app_windows()) > 1, "the card is not in a sheet's window, where keys went astray"
    # A key pressed before the module listened may have brought the keyboard up, which leaves
    # the card less room than it is tall.
    tap(reach("the fourth field", secret_input))
    j.wait_for("the field focused", focused_secret_input)
    # What was pressed before is delivered before what is pressed now.
    before = len(probed())
    for key in ("KEYCODE_A", "KEYCODE_B", "KEYCODE_DEL"):
        j.shell("input", "keyevent", key)
    j.shell("input", "keycombination", "KEYCODE_CTRL_LEFT", "KEYCODE_V")

    def volume_presses(count):
        return lambda lines: lines[before:].count("captured volume_up down") >= count
    j.shell("input", "keyevent", "KEYCODE_VOLUME_UP")
    wait_probe("not given the volume key while the field had the keys", volume_presses(1))
    j.shell("input", "text", "after-probe")
    j.shell("input", "keyevent", "KEYCODE_VOLUME_UP")
    wait_probe("not given the second volume key", volume_presses(2))
    wait_probe("the clipboard never answered", lambda lines: any(l.startswith("clipboard ") for l in lines[before:]))
    read = sorted({l for l in probed()[before:] if l.startswith("clipboard ")})
    if read != [f"clipboard {REFUSED}"]:
        wrong.append(f"the clipboard gave a module, while a card was on screen: {read}")
    heard = [line for line in probed()[before:]
             if not line.startswith(("captured volume_up", "clipboard "))]
    if heard:
        wrong.append(f"a module was given keys typed into a secret field: {heard}")
    # "a", "b", Delete, the clipboard's text pasted by Ctrl+V (the owner's paste still works),
    # then what was typed after the module tried to take the keys.
    held = len("a" + CLIP + "after-probe")
    held = keys_in(wrong, "a module moved the keys off the field from the message box", held)

    j.shell("input", "keyevent", "KEYCODE_VOLUME_DOWN")
    wait_probe("never tried to blur the field", lambda lines: "blurred" in lines[before:])
    held = keys_in(wrong, "a module blurred the secret field", held)

    for key in ("KEYCODE_ENTER", "KEYCODE_NUMPAD_ENTER", "KEYCODE_TAB", "KEYCODE_DPAD_DOWN",
                "KEYCODE_DPAD_UP"):
        j.shell("input", "keyevent", key)
        held = keys_in(wrong, f"{key} took the keys out of a one-field card", held)
    j.shell("input", "keycombination", "KEYCODE_SHIFT_LEFT", "KEYCODE_TAB")
    held = keys_in(wrong, "Shift+Tab took the keys out of a one-field card", held)
    control(lab, "secret-cancel card-4")
    j.wait_for("the fourth card leaves", gone("Deploy key"))

    # A card with two fields: Enter and Tab reach the other, and go no further.
    control(lab, "secret card-5 Two keys | For the release | *one:One,*two:Two")
    j.wait_for("the fifth card", shows("Two keys"))
    tap(reach("its first field", secret_input))
    j.wait_for("its first field focused", focused_secret_input)
    j.shell("input", "text", "11")
    j.shell("input", "keyevent", "KEYCODE_ENTER")
    j.shell("input", "text", "222")
    j.shell("input", "keyevent", "KEYCODE_ENTER")
    j.shell("input", "keyevent", "KEYCODE_TAB")
    j.shell("input", "text", "3")
    second = focused_length()
    j.shell("input", "keycombination", "KEYCODE_SHIFT_LEFT", "KEYCODE_TAB")
    j.shell("input", "text", "4")
    first = focused_length()
    if (first, second) != (3, 4):
        wrong.append(f"a two-field card: after Enter, Enter, Tab the focused field held {second} "
                     f"characters (want 4), after Shift+Tab {first} (want 3)")
    control(lab, "secret-cancel card-5")
    j.wait_for("the fifth card leaves", gone("Two keys"))


def card_closes_while_typing(lab, wrong):
    """What a person sees when the card goes, reloads or is redrawn half way through typing."""
    def typed(item):
        control(lab, f"secret {item} Half typed | For the release | *key:Key")
        tap(reach("its field", secret_input))
        j.wait_for("its field focused", focused_secret_input)
        j.shell("input", "text", "half")

    def settled(when):
        """The card is still there: Save is offered exactly while the field holds something."""
        time.sleep(3)
        if shows("Half typed")(j.nodes()) is None:
            print(f"{when}: the card was put away", flush=True)
            open_topic()
        j.wait_for("the card " + when, shows("Half typed"))
        found = j.nodes()
        field = secret_input(found)
        if field is None:
            field = reach("the field " + when, secret_input)
        held = len(field.get("text") or "")
        try:
            reach("Save", timeout=8)
            offered_save = True
        except AssertionError:
            offered_save = False
        print(f"{when}: the field holds {held} characters, Save offered: {offered_save}", flush=True)
        if (held > 0) != offered_save:
            wrong.append(f"{when}: the field holds {held} characters and Save offered is {offered_save}")

    typed("card-6")
    control(lab, "secret-cancel card-6")
    j.shell("input", "text", "tail")
    j.wait_for("the closed card leaves", gone("Half typed"))
    j.shell("input", "text", "tail")
    draft = next((n for n in j.nodes() if n.get("content-desc") == "chat.draft"), None)
    if draft is None or "tail" in (draft.get("text") or ""):
        wrong.append("what was typed after the card closed went into the message box")
    j.wait_for("the notice that it ended", shows("Request ended"))

    typed("card-7")
    control(lab, "publish")
    settled("after a bundle reload")
    control(lab, "secret-answered card-7")
    j.wait_for("the reloaded card leaves", gone("Half typed"))

    typed("card-8")
    j.shell("cmd", "uimode", "night", "yes")
    settled("after the screen was rebuilt")
    control(lab, "secret-answered card-8")
    j.wait_for("the rebuilt card leaves", gone("Half typed"))


def focused_length():
    """How many characters the focused secret field holds; None when no secret field has focus."""
    field = next((n for n in j.nodes() if n.get("class") == "android.widget.EditText"
                  and n.get("password") == "true" and n.get("focused") == "true"), None)
    return None if field is None else len(field.get("text"))


def keys_in(wrong, fault, held):
    """A character typed now must land in the card's field, which held this many. When it does
    not, the fault is recorded and the field is taken up again. Returns what the field holds."""
    j.shell("input", "text", "z")
    now = focused_length()
    if now == held + 1:
        return now
    wrong.append(f"{fault} (the field holds {now}, want {held + 1})")
    tap(reach("the field again", secret_input))
    j.wait_for("the field focused again", focused_secret_input)
    return focused_length()


def control(lab, line):
    lab.stdin.write(line + "\n")
    lab.stdin.flush()
    if line.startswith("secret "):
        open_topic()


def open_topic():
    """Taps the private request's chip: it opens the topic, or brings a hidden card back."""
    tap(j.wait_for("the private input topic", lambda nodes: next((n for n in nodes
        if "Private request:" in (n.get("content-desc") or "") or n.get("text") == "Private input"), None)))


def secret_input(nodes):
    return next((n for n in nodes if n.get("class") == "android.widget.EditText" and n.get("password") == "true"), None)


def focused_secret_input(nodes):
    field = secret_input(nodes)
    return field if field is not None and field.get("focused") == "true" else None


def button(title):
    return lambda nodes: next((n for n in nodes if n.get("text") == title and n.get("enabled") == "true"), None)


def reach(what, found_by=None, timeout=j.UI_TIMEOUT):
    """The enabled button of that title (or what found_by finds), scrolling the card's own
    window (topics.card.scroll) up to it when the card is taller than the room it has."""
    found_by = found_by or button(what)
    deadline = time.monotonic() + timeout
    found = []
    while time.monotonic() < deadline:
        found = j.nodes()
        hit = found_by(found)
        if hit is not None:
            return hit
        window = next((n for n in found if n.get("content-desc") == "topics.card.scroll" or n.get("text") == "topics.card.scroll"), None)
        if window is not None:
            left, top, right, bottom = (int(v) for v in window.get("bounds").replace("][", ",").strip("[]").split(","))
            x = (left + right) // 2
            j.shell("input", "swipe", str(x), str(bottom - 20), str(x), str(top + 20), "300")
        time.sleep(0.5)
    raise AssertionError(f"{what}: not reached within {timeout:.0f}s; on screen: {j.visible_text(found)}")


OFFER = "Add the screenshot you just took"
ATTACH = "Attach an image"
SCREENSHOTS = "/sdcard/Pictures/Screenshots"
# SecretShots.BEFORE and AFTER, and a second over: a screenshot this far from an interval is
# outside it.
BEFORE, AFTER = 3, 6
# The row asks the host as it opens, and the answer is drawn within a frame or two; an offer
# not there by now is not coming (the positive checks see theirs far sooner).
NO_OFFER = 3


def push_screenshot(scratch, name):
    """A synthetic 64x64 picture saved where the system saves screenshots, and published in the
    media library before this returns: a pushed file stays pending, which hides it from the app,
    until it is scanned."""
    def chunk(kind, data):
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))
    rows = (b"\x00" + bytes((40, 90, 160)) * 64) * 64
    path = Path(scratch) / name
    path.write_bytes(b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", 64, 64, 8, 2, 0, 0, 0))
                     + chunk(b"IDAT", zlib.compress(rows)) + chunk(b"IEND", b""))
    j.shell("mkdir", "-p", SCREENSHOTS)
    j.adb("push", str(path), f"{SCREENSHOTS}/{name}")
    j.shell("content", "call", "--uri", "content://media", "--method", "scan_file",
            "--arg", f"/storage/emulated/0/Pictures/Screenshots/{name}")
    published = f"_display_name={name}, is_pending=0"
    deadline = time.monotonic() + j.UI_TIMEOUT
    while published not in j.shell("content", "query", "--uri", "content://media/external/images/media",
                                   "--projection", "_display_name:is_pending"):
        assert time.monotonic() < deadline, f"the media library never published {name}"
        time.sleep(0.5)


def stops():
    """How often the app's activity has been stopped since boot."""
    name = j.ACTIVITY.split("/")[1]  # the events log names the class, not the package
    return sum("wm_on_stop_called" in line and name in line
               for line in j.adb("logcat", "-d", "-b", "events", timeout=60).splitlines())


def go_home():
    """Leaves the app and waits until it has stopped: the card is on screen until then, well
    after the key is pressed."""
    before = stops()
    j.shell("input", "keyevent", "KEYCODE_HOME")
    deadline = time.monotonic() + j.UI_TIMEOUT
    while stops() == before:
        assert time.monotonic() < deadline, "the app did not stop after Home"
        time.sleep(0.2)


def open_row():
    tap(j.wait_for("the attach button", labelled(ATTACH)))
    j.wait_for("the attach row", shows("Camera"))


def close_row():
    tap(j.wait_for("the attach button", labelled(ATTACH)))
    j.wait_for("the attach row closed", gone("Camera"))


def labelled(words):
    return lambda nodes: next((n for n in nodes if words in (n.get("text"), n.get("content-desc"))), None)


def offered():
    """Whether the attach row, opened afresh, offers a screenshot."""
    open_row()
    time.sleep(NO_OFFER)
    found = labelled(OFFER)(j.nodes()) is not None
    close_row()
    return found


def add_offered(when):
    """The offered screenshot is added to the message (read_screenshot), then taken off."""
    open_row()
    tap(j.wait_for(f"the offer {when}", shows(OFFER)))
    remove = j.wait_for(f"the screenshot added {when}", labelled("Remove image"))
    tap(remove)
    j.wait_for("the added screenshot removed", lambda nodes: True if nodes and labelled("Remove image")(nodes) is None else None)


def report(port):
    with urlopen(f"http://127.0.0.1:{port}/lab/secrets", timeout=5) as r:
        return {c["item"]: c for c in json.load(r)}


def window_secure():
    """Whether any of the app's own windows has FLAG_SECURE (each window's block in dumpsys
    starts "Window #" and names its package; its flags are on its "fl=" line)."""
    out = j.shell("dumpsys", "window", "windows")
    blocks = out.split("Window #")[1:]
    ours = [b for b in blocks if j.PACKAGE in b.splitlines()[0]]
    assert ours, "no window of the app in dumpsys"
    return any("SECURE" in line for b in ours for line in b.splitlines() if "fl=" in line)


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--port", type=int, required=True)
    ap.add_argument("--apk", required=True)
    args = ap.parse_args()
    j.adb_serial = os.environ.get("ANDROID_SERIAL", "")
    if not j.adb_serial.startswith("emulator-") or not os.environ.get("JEVONS_EMULATOR_DIR"):
        raise SystemExit("Run through scripts/lab_emulator.py")
    j.adb("install", "-r", args.apk, timeout=180)
    j.adb("logcat", "-c")
    with tempfile.TemporaryDirectory(dir=os.environ["JEVONS_EMULATOR_DIR"]) as scratch:
        home = Path(scratch) / "home"
        home.mkdir(mode=0o700)
        shots = Path(os.environ.get("SECRET_SHOTS", scratch))
        log = open(Path(scratch) / "lab.log", "w")
        code = "".join(j.secrets.choice(j.string.ascii_uppercase) for _ in range(j.CODE_LENGTH))
        cmd = [j.ROOT / "bin/jevons", "lab", "--home", home, "--addr", "127.0.0.1:0"]
        with subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=log, text=True) as lab:
            try:
                control(lab, code)
                ready = lab.stdout.readline()
                assert ready.startswith("READY"), ready
                port = int(ready.split()[1].rsplit(":", 1)[1])
                j.pair(args.port, port, code)
                j.expect_chat("after pairing")
                j.shell("pm", "grant", j.PACKAGE, "android.permission.READ_MEDIA_IMAGES")
                wrong = []

                # The control: with no card about, a new screenshot is offered and can be added.
                push_screenshot(scratch, "before-card.png")
                add_offered("before any card")
                time.sleep(BEFORE)

                # Saved from the pad.
                control(lab, "secret card-1 Home Wi-Fi | The agent needs it to join the lab network | *passphrase:Passphrase")
                j.wait_for("the card", shows("Home Wi-Fi"))
                field = j.wait_for("the masked field", secret_input)
                assert button("Save")(j.nodes()) is None, "Save is enabled before the field is filled"
                assert window_secure(), "the window is not secure while a secret field is on screen"
                push_screenshot(scratch, "during-card.png")
                if offered():
                    wrong.append("offered a screenshot taken while a secret field was on screen")
                # Attach is the composer's: it put the card away.
                open_topic()
                field = j.wait_for("the masked field", secret_input)
                tap(field)
                j.shell("input", "text", MARKER)
                save = reach("Save")
                assert window_secure(), "the filled editor lost its secure window"
                tap(save)
                j.wait_for("the card leaves once saved", gone("Home Wi-Fi"))
                got = report(port)["card-1"]
                assert got["status"] == "saved", got
                assert got["sha256"] == {"passphrase": hashlib.sha256(MARKER.encode()).hexdigest()}, got
                assert not window_secure(), "the window stays secure after the card left"
                if offered():
                    wrong.append("offered, after the card left, the screenshot taken while it showed")
                time.sleep(AFTER)
                push_screenshot(scratch, "after-card.png")
                add_offered("after the card left")

                # Declined from the pad.
                control(lab, "secret card-2 Registry token | For the private package registry | *token:Token")
                j.wait_for("the second card", shows("Registry token"))
                # Behind another app the card is not on screen: what is saved then is offered.
                go_home()
                time.sleep(AFTER)
                push_screenshot(scratch, "behind-card.png")
                time.sleep(BEFORE)
                j.shell("am", "start", "-n", j.ACTIVITY)
                j.wait_for("the second card again", shows("Registry token"))
                tap(reach("Decline"))
                j.wait_for("the declined card leaves", gone("Registry token"))
                got = report(port)["card-2"]
                assert got["status"] == "declined" and not got["sha256"], got
                add_offered("that was saved while the app was behind a waiting card")

                # Cancelled in T3: the pad drops it with nothing pressed.
                control(lab, "secret card-3 Signing key | For the release build | *key:Key")
                j.wait_for("the third card", shows("Signing key"))
                tap(j.wait_for("the third field", secret_input))
                j.shell("input", "text", MARKER)
                control(lab, "secret-cancel card-3")
                j.wait_for("the cancelled card leaves", gone("Signing key"))
                assert report(port)["card-3"]["status"] == "cancelled"
                screenshot(shots / "secret-card-gone.png")

                keys_stay_in_the_field(lab, scratch, wrong)

                card_closes_while_typing(lab, wrong)

                # The value went nowhere else.
                leaks = []
                # Where it is in the device log is said (never the value): who wrote it decides
                # what is wrong.
                # adbd logs every command this journey gives it, "input text <value>" among them.
                logged = [line for line in j.adb("logcat", "-d", timeout=60).splitlines()
                          if MARKER in line and "adbd service requested" not in line]
                if logged:
                    leaks.append("logcat: " + " | ".join(line.replace(MARKER, "<value>")[:200] for line in logged[:4]))
                files = subprocess.run(
                    ["adb", "-s", j.adb_serial, "shell", "run-as", j.PACKAGE, "sh", "-c",
                     f"grep -rl {MARKER} . 2>/dev/null; true"],
                    capture_output=True, text=True, timeout=60).stdout.strip()
                if files:
                    leaks.append("app files: " + files)
                for p in home.rglob("*"):
                    if p.is_file() and MARKER.encode() in p.read_bytes():
                        leaks.append("lab home: " + p.name)
                log.flush()
                if MARKER in (Path(scratch) / "lab.log").read_text():
                    leaks.append("lab log")
                assert not leaks, f"the value reached {leaks}"
                assert not wrong, "; ".join(wrong)
                print("PASS saved (digest matched), declined, cancelled by T3; secure while shown; "
                      "the value is in no log, file or row; the screenshot taken while a card showed "
                      "was never offered, the others were offered and added; a module taking every key "
                      "was given only the volume keys while the field had them, could not move them or read "
                      "the clipboard; Enter, Tab and the arrows stayed in their card")
            finally:
                lab.terminate()
                log.close()


if __name__ == "__main__":
    main()
