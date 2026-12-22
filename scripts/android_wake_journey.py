# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: "Hey Jevons" starts a turn, with the app in front, behind and the screen off (🎯T1485).

The wake phrase is heard by the app's own microphone service and the device's own recogniser, so
this needs a device that has one: a lab device, reserved with spyder, never the owner's. No sound
is made anywhere: a lab build reads its microphone from a file (files/lab-wake.pcm), and the
phrases are written there as speech made by `say` into a file on the Mac.

    in front      "Hey Jevons, what is on today": the words after the phrase are the turn's, and
                  it is sent as a dictated turn is
    behind        "Hey Jevons" with another app in front: Jevons comes to the front
    not a phrase  other speech with the app behind: nothing happens
    choice        an off choice survives a cold launch without a service request, and a refused
                  start offers one silent notice whose tap restores listening and removes it
    screen off    "Hey Jevons": the screen wakes with Jevons in front. Only with --screen-off:
                  a device with a PIN stays at its lock screen afterwards, for someone who knows
                  the PIN to open (two lab devices were left so on 2026-12-19)

Needs the lab APK built with LAB_ORIGIN http://127.0.0.1:PORT and the lab backend (bin/jevons):
    make android-wake-journey ANDROID_SERIAL=<the reserved lab device>
"""

import argparse
import os
import importlib.util
import shutil
import subprocess
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
# The owner's own devices are never driven.
# Serials of the owner's own devices, comma-separated in JEVONS_OWNER_DEVICES.
OWNERS = tuple(x for x in os.environ.get("JEVONS_OWNER_DEVICES", "").split(",") if x)
HEARD_TIMEOUT = 40.0
QUIET_SECONDS = 15


def load(name):
    spec = importlib.util.spec_from_file_location(name, ROOT / "scripts" / f"{name}.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


base = load("android_resume_journey")


def speech(words, folder):
    """The words as 16 kHz 16-bit mono samples in a file, with a second of silence either side.
    Nothing is played: `say -o` writes a file."""
    aiff, wav = folder / "say.aiff", folder / "say.wav"
    subprocess.run(["say", "-o", str(aiff), words], check=True)
    subprocess.run(["afconvert", "-f", "WAVE", "-d", "LEI16@16000", "-c", "1", str(aiff), str(wav)], check=True)
    data = wav.read_bytes()
    samples = data[data.index(b"data") + 8:]
    quiet = bytes(32000)
    out = folder / "lab-wake.pcm"
    out.write_bytes(quiet + samples + quiet)
    return out


def say(words, folder):
    """The lab microphone hears the words once."""
    base.adb("push", str(speech(words, folder)), "/data/local/tmp/lab-wake.pcm")
    base.shell("run-as", base.PACKAGE, "sh", "-c",
               "'cp /data/local/tmp/lab-wake.pcm files/lab-wake.pcm.tmp && mv files/lab-wake.pcm.tmp files/lab-wake.pcm'")


def listening():
    out = base.shell("dumpsys", "activity", "services", base.PACKAGE, check=False)
    return "WakeService" in out and "isForeground=true" in out


def wait_until(description, check, timeout=HEARD_TIMEOUT):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if check():
            return
        time.sleep(1)
    raise AssertionError(f"{description}: not within {timeout:.0f}s; in front: {base.focus_owner()}")


def text_on_screen(fragment):
    def found(nodes):
        for n in nodes:
            text = (n.get("text") or "") + " " + (n.get("content-desc") or "")
            if fragment in text.lower():
                return n
        return None
    return found


def awake():
    return "mWakefulness=Awake" in base.shell("dumpsys", "power", check=False)


def pair(port, host_port, code):
    base.shell("cmd", "statusbar", "collapse")
    base.clear_for_pairing()
    # Allow the app to come to the front in this lab.
    base.shell("appops", "set", base.PACKAGE, "SYSTEM_ALERT_WINDOW", "allow")
    # The lab microphone: a file, from the first moment the service listens.
    base.shell("run-as", base.PACKAGE, "sh", "-c", "'mkdir -p files && touch files/lab-wake'")
    base.adb("reverse", f"tcp:{port}", f"tcp:{host_port}")
    base.shell("input", "keyevent", "KEYCODE_WAKEUP")
    base.shell("wm", "dismiss-keyguard")
    base.shell("am", "start", "-n", base.ACTIVITY, "--es", base.PAIRING_EXTRA, code)
    base.expect_chat("after pairing", base.PAIRING_TIMEOUT)


def scenario_in_front(folder):
    say("Hey Jevons. What is on today", folder)
    node = base.wait_for("the words said after the phrase, in the chat", text_on_screen("today"), HEARD_TIMEOUT)
    print("  heard as:", node.get("text") or node.get("content-desc"), flush=True)
    # A dictated turn sends itself after its pause: the words are then the owner's message,
    # and the composer is empty again.
    def sent(nodes):
        draft = base.with_description(nodes, "chatComposer")
        hits = [n for n in nodes if "today" in ((n.get("text") or "").lower())]
        return hits[0] if hits and (draft is None or "today" not in (draft.get("text") or "").lower()) else None
    base.wait_for("the turn sent as the owner's message", sent, HEARD_TIMEOUT)
    assert "Hey" not in (node.get("text") or ""), "the wake phrase itself is not part of the message"


def scenario_behind(folder):
    base.home()
    say("Hey Jevons", folder)
    wait_until("Jevons in front after the phrase", base.in_app)
    base.expect_chat("after the phrase brought the app forward")


def scenario_not_a_phrase(folder):
    base.home()
    say("The weather tomorrow looks fine for a long walk", folder)
    time.sleep(QUIET_SECONDS)
    assert not base.in_app(), "speech that is not the phrase brought the app forward"


def scenario_screen_off(folder):
    base.home()
    base.shell("input", "keyevent", "KEYCODE_SLEEP")
    wait_until("the screen off", lambda: not awake(), 10)
    time.sleep(3)
    assert listening(), "the microphone service stopped when the screen went off"
    say("Hey Jevons", folder)
    wait_until("the screen awake after the phrase", awake)
    base.shell("wm", "dismiss-keyguard")
    wait_until("Jevons in front after the phrase", base.in_app)


def tap(node):
    x, y = base.center(node)
    base.shell("input", "tap", str(x), str(y))


def toggle_listening(expected):
    tap(base.wait_for("Settings", lambda nodes: base.with_description(nodes, "Settings")))
    tap(base.wait_for("Hands-free", lambda nodes: base.with_text(nodes, "Hands-free")))
    switch = base.wait_for("the listening switch", lambda nodes: base.with_text(nodes, "Always listen"))
    assert switch.get("checked") == expected, "unexpected listening choice: " + str(switch.attrib)
    tap(switch)


def scenario_choice(folder):
    def paused():
        active = base.shell("cmd", "notification", "list")
        return sum("|" + base.PACKAGE + "|7403|" in line for line in active.splitlines())

    def requested():
        pid = base.shell("pidof", base.PACKAGE).strip()
        logs = base.shell("logcat", "-d", "--pid=" + pid, "-s", "Jevons")
        return "lab microphone service requested" in logs

    assert requested(), "the lab did not see the initial microphone request"
    toggle_listening("true")
    wait_until("listening stopped", lambda: not listening())
    base.shell("am", "force-stop", base.PACKAGE)
    base.shell("am", "start", "-n", base.ACTIVITY)
    base.expect_chat("after a cold launch with listening off")
    assert not requested(), "even a temporary service violates off"
    assert not listening() and not paused(), "a cold launch ignored off"

    # Refuse every request until the owner acts on the notice.
    flag = "files/lab-refuse-listening"
    base.shell("run-as", base.PACKAGE, "touch", flag)
    try:
        toggle_listening("false")
        wait_until("one resume notice", lambda: paused() == 1)
        assert not listening(), "refused start reported as listening"
        base.home()
        base.shell("cmd", "statusbar", "expand-notifications")
        notice = base.wait_for("the module's resume words", text_on_screen("tap to resume hey jevons"))
    finally:
        base.shell("run-as", base.PACKAGE, "rm", "-f", flag)
    tap(notice)
    # On Samsung the first tap can expand a group containing the lab topic
    # alert. Only tap again if the same notice is still in the shade.
    expanded = text_on_screen("tap to resume hey jevons")(base.nodes())
    if expanded is not None and expanded.get("package") == "com.android.systemui":
        tap(expanded)
    wait_until("listening resumed and notice cleared", lambda: listening() and not paused())
    wait_until("app in front after tapping resume", base.in_app)

    # On the next cold launch the choice is on. Refuse promotion after the
    # start request succeeded, then let a plain foreground return recover.
    flag = "files/lab-refuse-foreground"
    base.shell("am", "force-stop", base.PACKAGE)
    base.shell("run-as", base.PACKAGE, "touch", flag)
    try:
        base.shell("am", "start", "-n", base.ACTIVITY)
        base.expect_chat("after a cold launch with listening on")
        wait_until("one notice for delayed refusal", lambda: paused() == 1)
        assert requested() and not listening(), "the delayed denial did not stop listening"
        base.home()
    finally:
        base.shell("run-as", base.PACKAGE, "rm", "-f", flag)
    base.shell("am", "start", "-n", base.ACTIVITY)
    wait_until("foreground return resumed listening and cleared notice", lambda: listening() and not paused())


SCENARIOS = [scenario_in_front, scenario_behind, scenario_not_a_phrase, scenario_choice]


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="a reserved lab device, never the owner's")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--only", help="one scenario's name")
    parser.add_argument("--screen-off", action="store_true",
                        help="also turn the screen off: leaves a device with a PIN locked")
    args = parser.parse_args()
    if args.serial in OWNERS:
        raise SystemExit("Refusing to drive the owner's device")
    base.adb_serial = args.serial
    scratch = tempfile.mkdtemp(prefix="jevons-wake-journey-")
    folder = Path(tempfile.mkdtemp(prefix="jevons-wake-audio-"))
    failures = []
    base.adb("install", "-r", args.apk, timeout=180)
    lab = None
    try:
        lab, host_port, code = base.start_lab(args.lab, scratch)
        pair(args.port, host_port, code)
        wait_until("the microphone service listening once the chat is up", listening)
        for scenario in SCENARIOS + ([scenario_screen_off] if args.screen_off else []):
            name = scenario.__name__.removeprefix("scenario_")
            if args.only and args.only != name:
                continue
            try:
                base.shell("input", "keyevent", "KEYCODE_WAKEUP")
                base.shell("wm", "dismiss-keyguard")
                base.shell("am", "start", "-n", base.ACTIVITY)
                base.expect_chat("before " + name)
                scenario(folder)
                print("PASS", name, flush=True)
            except AssertionError as failed:
                print("FAIL", name, "-", failed, flush=True)
                failures.append(name)
    finally:
        base.shell("input", "keyevent", "KEYCODE_WAKEUP", check=False)
        base.shell("cmd", "statusbar", "collapse", check=False)
        base.shell("am", "force-stop", base.PACKAGE, check=False)
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        shutil.rmtree(scratch, ignore_errors=True)
        shutil.rmtree(folder, ignore_errors=True)
    if failures:
        raise SystemExit("Wake journey failed: " + ", ".join(failures))
    print("Wake journey passed")


if __name__ == "__main__":
    main()
