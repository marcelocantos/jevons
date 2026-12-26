# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: the Android app comes back to a working screen after every kind of teardown.

Pairs a lab build with a lab backend, then for each way the app can be taken away (system Back
out of the app, Home, process death, the system ending the activity, a configuration change) brings
it back and requires the chat on screen. A blank "Jevons" screen, which is what the app
showed after Back, fails it.

Needs an emulator or device (never the owner's), the lab APK built with a LAB_ORIGIN of
http://127.0.0.1:PORT, and the lab backend binary (bin/jevons). The script starts and stops its own
backend. Run: uv run --no-project scripts/android_resume_journey.py --serial emulator-5554
    --apk android/app/build-lab/outputs/apk/debug/app-debug.apk --port 17467
"""

import argparse
import os
import secrets
import shutil
import string
import subprocess
import sys
import tempfile
import time
import xml.etree.ElementTree as ET
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
PACKAGE = "com.canticode.jevons.lab"
ACTIVITY = PACKAGE + "/com.canticode.jevons.MainActivity"
PAIRING_EXTRA = "JEVONS_PAIRING_CODE"
# What the chat on screen carries, by content description. After a configuration change the
# accessibility tree can omit the composer for a while although it is drawn, so either proves it.
CHAT_MARKERS = ("chatComposer", "chatTranscript")
LAUNCHER_FLAGS = "0x10200000"  # NEW_TASK | RESET_TASK_IF_NEEDED: what a launcher icon sends
REOPEN_FLAGS = "0x10000000"  # NEW_TASK: what ApkUpdate.replaced sends to reopen after an update
CLEAR_TASK_FLAGS = "0x10008000"  # NEW_TASK | CLEAR_TASK: Android's package-update relaunch, which
# finishes the window above while the next one is already starting
MAX_BACKS = 8
UI_TIMEOUT = 45.0
PAIRING_TIMEOUT = 90.0
PAIRING_ATTEMPTS = 3
SETTLE_SECONDS = 5
KILLED_ACTIVITY_SETTING = "always_finish_activities"
CODE_LENGTH = 8

adb_serial = ""


def adb(*args, check=True, timeout=60):
    result = subprocess.run(["adb", "-s", adb_serial, *args], capture_output=True, text=True, timeout=timeout)
    if check and result.returncode != 0:
        raise SystemExit("adb " + " ".join(args) + " failed: " + result.stderr.strip())
    return result.stdout


def shell(*args, **kw):
    return adb("shell", *args, **kw)


DUMP_FILE = "/sdcard/jevons-journey-ui.xml"


class ScreenUnread(AssertionError):
    """The screen could not be read, so nothing can be said about what is or is not on it."""


READ_TIMEOUT = 10.0
READ_PAUSE = 1.0


def screen_xml():
    """The screen as uiautomator writes it, or "" while the platform has no window to dump: the file
    is then still the dump before it, which after a force-stop is the screen of the dead process."""
    if "dumped to" not in shell("uiautomator", "dump", DUMP_FILE, check=False):
        return ""
    return adb("exec-out", "cat", DUMP_FILE, check=False)


def parsed(text):
    """The nodes of one dump, or None when it is not a screen that was read: a failed dump, a dump
    cut short, or a window with nothing in it. None is never "nothing is on screen"."""
    if "<hierarchy" not in text:
        return None
    try:
        found = list(ET.fromstring(text).iter("node"))
    except ET.ParseError:
        return None
    return found or None


def nodes():
    """The accessibility nodes of a screen that was read; never an empty list. A screen that cannot
    be read is tried again for READ_TIMEOUT and then raises ScreenUnread, so that code which looks
    for something missing never takes an unread screen for an empty one."""
    deadline = time.monotonic() + READ_TIMEOUT
    while True:
        found = parsed(screen_xml())
        if found is not None:
            return found
        if time.monotonic() >= deadline:
            raise ScreenUnread(f"the screen could not be read within {READ_TIMEOUT:.0f}s")
        time.sleep(READ_PAUSE)


def visible_text(found):
    return [n.get("text") or n.get("content-desc") for n in found if n.get("text") or n.get("content-desc")]


def accepted(match):
    """Whether what a predicate gave says "seen". None, False and an empty list, tuple, set, dict or
    string say "not yet": `any(...)` that found nothing and a search that came back empty are not
    sightings. A node counts even though ElementTree calls a node without children false."""
    if match is None or match is False:
        return False
    if isinstance(match, (list, tuple, set, frozenset, dict, str, bytes)) and len(match) == 0:
        return False
    return True


def wait_for(description, predicate, timeout=UI_TIMEOUT):
    """Waits for the predicate to see what it wants on a screen that was read. The predicate is never
    asked about an unread screen, so "X is gone" cannot pass because the dump failed."""
    deadline = time.monotonic() + timeout
    found = None
    while time.monotonic() < deadline:
        try:
            found = nodes()
        except ScreenUnread:
            continue
        match = predicate(found)
        if accepted(match):
            return match
        time.sleep(1)
    if found is None:
        raise AssertionError(f"{description}: the screen could not be read within {timeout:.0f}s")
    raise AssertionError(f"{description}: not seen within {timeout:.0f}s; on screen: {visible_text(found)}")


def wait_until(description, check, timeout=UI_TIMEOUT):
    """Waits for something that is not on the screen (a log line, which app is in front)."""
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        match = check()
        if accepted(match):
            return match
        time.sleep(1)
    raise AssertionError(f"{description}: not so within {timeout:.0f}s")


def with_description(found, wanted):
    return next((n for n in found if n.get("content-desc") == wanted), None)


def with_text(found, wanted):
    return next((n for n in found if n.get("text") == wanted), None)


def center(node):
    left, top, right, bottom = [int(v) for v in node.get("bounds").replace("][", ",").strip("[]").split(",")]
    return (left + right) // 2, (top + bottom) // 2


def focus_owner():
    out = shell("dumpsys", "activity", "activities", check=False)
    for line in out.splitlines():
        if "topResumedActivity" in line:
            return line.strip()
    return ""


def in_app():
    return PACKAGE in focus_owner()


def launch_from_launcher():
    """What tapping the app's icon sends, or what bringing its task forward from recents ends in."""
    shell("am", "start", "-a", "android.intent.action.MAIN", "-c", "android.intent.category.LAUNCHER",
          "-f", LAUNCHER_FLAGS, "-n", ACTIVITY)


def back_out_of_app():
    """Back until the app has left, as the owner does from the chat (the first Backs close its panels)."""
    for presses in range(1, MAX_BACKS + 1):
        shell("input", "keyevent", "KEYCODE_BACK")
        time.sleep(2)
        if not in_app():
            return presses
    raise AssertionError(f"Back {MAX_BACKS} times did not leave the app; focus: {focus_owner()}")


def home():
    shell("input", "keyevent", "KEYCODE_HOME")
    deadline = time.monotonic() + 10
    while in_app() and time.monotonic() < deadline:
        time.sleep(0.5)
    assert not in_app(), "Home did not leave the app"


def chat_marker(found):
    for marker in CHAT_MARKERS:
        node = with_description(found, marker)
        if node is not None:
            return node
    return None


def expect_chat(after, timeout=UI_TIMEOUT):
    wait_for("the chat " + after, chat_marker, timeout)


def clear_for_pairing():
    shell("pm", "clear", PACKAGE)
    # Android 13+ asks after pairing, sometimes after the first chat frame.
    # Give the lab app permission before launch so it cannot cover the composer.
    if int(shell("getprop", "ro.build.version.sdk")) >= 33:
        shell("pm", "grant", PACKAGE, "android.permission.POST_NOTIFICATIONS")
    # Grant microphone access so "Hey Jevons" can listen without a prompt covering the chat.
    shell("pm", "grant", PACKAGE, "android.permission.RECORD_AUDIO")


def pair(port, host_port, code):
    clear_for_pairing()
    # The APK reaches its built-in port on the device; it is forwarded to whichever free port this
    # run's backend took, so concurrent runs never contend for one host port.
    adb("reverse", f"tcp:{port}", f"tcp:{host_port}")
    shell("input", "keyevent", "KEYCODE_WAKEUP")
    shell("wm", "dismiss-keyguard")
    # A delivered code pairs by itself: no sheet, nothing to tap.
    shell("am", "start", "-n", ACTIVITY, "--es", PAIRING_EXTRA, code)
    expect_chat("after pairing", PAIRING_TIMEOUT)


def scenario_back_then_front():
    presses = back_out_of_app()
    launch_from_launcher()
    expect_chat(f"after Back x{presses} and bringing the task forward")


def scenario_home_then_front():
    home()
    launch_from_launcher()
    expect_chat("after Home and bringing the task forward")


def scenario_process_death():
    home()
    shell("am", "kill", PACKAGE)
    time.sleep(2)
    launch_from_launcher()
    expect_chat("after the process was killed in the background")


def scenario_activity_ended_by_system():
    shell("settings", "put", "global", KILLED_ACTIVITY_SETTING, "1")
    try:
        home()
        launch_from_launcher()
        expect_chat("after the system ended the activity")
    finally:
        shell("settings", "put", "global", KILLED_ACTIVITY_SETTING, "0")


def scenario_configuration_change():
    try:
        for mode in ("yes", "no"):
            shell("cmd", "uimode", "night", mode)
            time.sleep(2)
            expect_chat("after switching night mode " + mode)
    finally:
        shell("cmd", "uimode", "night", "auto")


def scenario_back_twice():
    """The cycle repeated: what the first return built must survive the next Back."""
    for turn in (1, 2):
        presses = back_out_of_app()
        launch_from_launcher()
        expect_chat(f"on turn {turn} (Back x{presses})")


def dismiss_topic_card():
    """The lab's topic card can open by itself over the chat, and what it covers takes no taps."""
    card = with_description(nodes(), "Dismiss topic")
    if card is not None:
        shell("input", "tap", *map(str, center(card)))
        time.sleep(1)


def expect_answers_taps(after):
    """Drawn is not working: a tap must reach the module and what it answers must be drawn."""
    dismiss_topic_card()
    gear = wait_for("the Settings button " + after, lambda f: with_description(f, "Settings"))
    shell("input", "tap", *map(str, center(gear)))
    wait_for("Settings opened by a tap " + after, lambda f: with_text(f, "Connections"))
    shell("input", "keyevent", "KEYCODE_BACK")
    time.sleep(1)


def scenario_overlapping_windows():
    """A foreground update reopens the app while Android relaunches it over a cleared task: the
    first window ends after the second has started. On the Fold (2026-12-24) that late end left
    the window in front drawing nothing new and the microphone refused, until a swipe away."""
    time.sleep(SETTLE_SECONDS)
    shell("am", "start", "-f", REOPEN_FLAGS, "-n", ACTIVITY)
    shell("am", "start", "-a", "android.intent.action.MAIN", "-c", "android.intent.category.LAUNCHER",
          "-f", CLEAR_TASK_FLAGS, "-n", ACTIVITY)
    time.sleep(SETTLE_SECONDS)
    expect_chat("after a window ended behind the one in front")
    expect_answers_taps("after a window ended behind the one in front")


SCENARIOS = [
    scenario_overlapping_windows,
    scenario_back_then_front,
    scenario_home_then_front,
    scenario_process_death,
    scenario_activity_ended_by_system,
    scenario_configuration_change,
    scenario_back_twice,
]


def start_lab(binary, scratch, env=None, flags=(), stderr=None):
    """A fresh lab backend on a free port, the port, and the code that pairs with it (a code works once)."""
    shutil.rmtree(scratch, ignore_errors=True)
    os.makedirs(scratch, mode=0o700)
    code = "".join(secrets.choice(string.ascii_uppercase) for _ in range(CODE_LENGTH))
    proc_env = os.environ.copy()
    if env:
        proc_env.update(env)
    lab = subprocess.Popen([binary, "lab", "--home", scratch, "--addr", "127.0.0.1:0", *flags],
                           stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=stderr, text=True, env=proc_env)
    lab.stdin.write(code + "\n")
    lab.stdin.flush()
    ready = lab.stdout.readline()
    if not ready.startswith("READY"):
        lab.kill()
        raise SystemExit("lab backend did not start: " + ready)
    return lab, int(ready.split()[1].rsplit(":", 1)[1]), code


def restore_precondition():
    """Every scenario starts from the chat on screen, whatever the one before left: a cold start."""
    shell("am", "force-stop", PACKAGE)
    shell("am", "start", "-n", ACTIVITY)
    expect_chat("on a cold start between scenarios")


def main():
    global adb_serial
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="an emulator, never the owner's device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--only", action="append", default=[], help="run only this scenario (repeatable)")
    args = parser.parse_args()
    scenarios = [s for s in SCENARIOS if not args.only or s.__name__.removeprefix("scenario_") in args.only]
    if not scenarios:
        raise SystemExit("no scenario is named " + ", ".join(args.only))
    adb_serial = args.serial
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    scratch = tempfile.mkdtemp(prefix="jevons-resume-journey-")
    failures = []
    adb("install", "-r", args.apk, timeout=180)
    lab = None
    try:
        # Paired once: a code works once, and the app keeps its pairing through every teardown here.
        # A loaded emulator sometimes leaves the first pairing request unanswered (seen on the
        # baseline and the fix alike), so pairing is tried again on a fresh backend and code.
        for attempt in range(1, PAIRING_ATTEMPTS + 1):
            lab, host_port, code = start_lab(args.lab, scratch)
            try:
                pair(args.port, host_port, code)
                break
            except AssertionError as failed:
                print(f"pairing attempt {attempt} of {PAIRING_ATTEMPTS} failed: {failed}", flush=True)
                lab.terminate()
                lab.wait()
                if attempt == PAIRING_ATTEMPTS:
                    raise SystemExit("Could not pair the lab build; the journey did not run")
        for scenario in scenarios:
            name = scenario.__name__.removeprefix("scenario_")
            try:
                restore_precondition()
                scenario()
                print("PASS", name, flush=True)
            except AssertionError as failed:
                print("FAIL", name, "-", failed, flush=True)
                failures.append(name)
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        shutil.rmtree(scratch, ignore_errors=True)
    if failures:
        raise SystemExit("Resume journey failed: " + ", ".join(failures))
    print("Resume journey passed:", len(scenarios), "scenarios")


if __name__ == "__main__":
    main()
