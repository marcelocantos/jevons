# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: the camera left watching a screen, and an agent looking at what it sees.

On a private emulator whose back camera plays a film of two made-up setup screens in turn
(docs/design/camera-watch.md), a lab build and the lab backend:
- "Watch a screen" in the conversation's attach row opens the watch sheet, Android asks for the
  camera, and the camera shows in the sheet with the words that say it is watching;
- the screen is kept on while it watches;
- the camera_look tool (the lab's own `jevons mcp`) says it is watching and gives the words the
  pad read on the picture; asked for the picture, it gives a JPEG of at most a megapixel;
- the screen in front of the camera changes, and a look that waits for the next change answers
  with the new words;
- an agent's `watch/on` is refused (a camera is the owner's to start); `watch/off` stops it;
- started again, leaving Jevons stops it, and the tool says why.

What a look costs is printed: the words' bytes and the picture's. Every step is tried whatever
an earlier one did, and a screenshot of each is kept. Needs an emulator (never the owner's
device; the emulator has no sound) started with that film as its camera, the lab APK built with
LAB_ORIGIN http://127.0.0.1:PORT, and the lab backend (bin/jevons). Run:
    make android-watch-lab
"""

import argparse
import base64
import importlib.util
import json
import os
import re
import shutil
import subprocess
import tempfile
import time
import traceback
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def load(name):
    spec = importlib.util.spec_from_file_location(name, ROOT / "scripts" / f"{name}.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


base = load("android_resume_journey")
sending = load("android_send_journey")

# The emulator's camera plays a film of two made-up screens in turn (`make android-watch-lab`).
# Words on each that a reading must find (whole words, as the recogniser gives them).
SCENES = (("Secure Boot", "SVM Mode"), ("Windows", "Installing"))
WATCHING = "Watching."
START = "Start watching"
STOP = "Stop watching"
CHOICE = "Watch a screen"
MAX_PIXELS = 1_000_000

shots = None
lab = None
lab_home = None
lab_binary = None
failures = []
costs = {}


def shot(name):
    if shots is not None:
        sending.SHOTS = shots
        sending.shot(name)


def control(line):
    lab.stdin.write(line + "\n")
    lab.stdin.flush()


def text_of(node):
    return (node.get("text") or "") + (node.get("content-desc") or "")


def having(words):
    """The node with these words, in a list (a node with no children is false by itself), or None."""
    def find(found):
        hit = [n for n in found if words in text_of(n)]
        return hit[:1] or None
    return find


def see(description, words, timeout=base.UI_TIMEOUT):
    return base.wait_for(description, having(words), timeout=timeout)[0]


def tap(node):
    x, y = base.center(node)
    base.shell("input", "tap", str(x), str(y))


def tool(name, arguments, timeout=120, thread="mac-lab"):
    """One call of a tool of the lab's own MCP server: its content blocks."""
    asks = [
        {"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {"protocolVersion": "2025-03-26", "capabilities": {}, "clientInfo": {"name": "journey", "version": "1"}}},
        {"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": {"name": name, "arguments": arguments}},
    ]
    done = subprocess.run([lab_binary, "mcp", "--home", str(lab_home)], input="".join(json.dumps(a) + "\n" for a in asks),
                          capture_output=True, text=True, timeout=timeout,
                          env={**os.environ, "T3CODE_THREAD_ID": thread})
    for line in done.stdout.splitlines():
        try:
            reply = json.loads(line)
        except ValueError:
            continue
        if reply.get("id") == 2:
            assert "result" in reply, f"{name} failed: {reply}"
            return reply["result"]["content"], reply["result"].get("isError", False)
    raise AssertionError(f"{name} gave no answer: {done.stdout[-400:]} {done.stderr[-400:]}")


def look(**arguments):
    content, failed = tool("camera_look", arguments, timeout=arguments.get("wait_seconds", 0) + 120)
    assert not failed, f"camera_look failed: {content}"
    text = next(c["text"] for c in content if c["type"] == "text")
    image = next((base64.b64decode(c["data"]) for c in content if c["type"] == "image"), None)
    return text, image


def change_of(text):
    marker = "Change "
    at = text.find(marker)
    assert at >= 0, f"no change count in: {text}"
    return int(text[at + len(marker):].split(".")[0])


def looked(description, accept, timeout=90, **arguments):
    """Looks until `accept(text)`; the last text is in the failure."""
    deadline = time.monotonic() + timeout
    text = ""
    while time.monotonic() < deadline:
        text, image = look(**arguments)
        if accept(text):
            return text, image
        time.sleep(2)
    raise AssertionError(f"{description}; the tool said: {text}")


def jpeg_size(data):
    """Width and height from a JPEG's frame header."""
    at = 2
    while at + 9 < len(data):
        assert data[at] == 0xFF, "not a JPEG"
        kind, length = data[at + 1], int.from_bytes(data[at + 2:at + 4], "big")
        if 0xC0 <= kind <= 0xCF and kind not in (0xC4, 0xC8, 0xCC):
            return int.from_bytes(data[at + 7:at + 9], "big"), int.from_bytes(data[at + 5:at + 7], "big")
        at += 2 + length
    raise AssertionError("no size in the JPEG")


def keeps_screen_on():
    out = base.shell("dumpsys", "window", "windows")
    blocks = [b for b in out.split("Window #")[1:] if base.PACKAGE in b.splitlines()[0]]
    return any("KEEP_SCREEN_ON" in b for b in blocks)


def scene_of(text):
    """Which of the two screens a reading is of, or None."""
    for index, words in enumerate(SCENES):
        if all(word in text for word in words):
            return index
    return None


def step(name, run):
    try:
        run()
        print(f"PASS {name}", flush=True)
    except Exception as failed:  # every step is reported, so this one's failure is kept
        failures.append(f"{name}: {failed}")
        print(f"FAIL {name}: {failed}", flush=True)
        traceback.print_exc()
    finally:
        shot(name.split(" ")[0])


def start_from_the_conversation():
    found = base.wait_for("the conversation", lambda f: [f] if base.chat_marker(f) else None, timeout=60)[0]
    attach = [n for n in found if "ttach" in (n.get("content-desc") or "")]
    assert attach, f"no attach button; on screen: {base.visible_text(found)}"
    tap(attach[0])
    tap(see("Watch a screen in the attach row", CHOICE))
    see("the camera disclosure", "agent in this conversation can see the latest picture")
    before, image = look(image=True)
    assert "watching since" not in before and image is None, before
    tap(see("Start watching after the disclosure", START))
    # Android asks for the camera, once.
    asked = base.wait_for("the camera prompt or the watch", lambda f: having("While using the app")(f) or having(WATCHING)(f), timeout=60)[0]
    if WATCHING not in text_of(asked):
        tap(asked)
    see("the sheet saying it is watching", WATCHING, timeout=60)
    see("Stop watching", STOP)


def first_look():
    text, _ = looked("a look finds the words of the screen in front of the camera", lambda t: scene_of(t) is not None)
    assert "watching since" in text, text
    other, failed = tool("camera_look", {"image": True}, thread="another-lab-thread")
    assert not failed and len(other) == 1 and "no camera watch" in other[0]["text"], other
    costs["words"] = len(text.encode())
    print("LOOK words:", len(text.encode()), "bytes\n" + text, flush=True)


def look_with_the_picture():
    text, image = look(image=True)
    assert image is not None, f"no picture came with: {text}"
    width, height = jpeg_size(image)
    assert width * height <= MAX_PIXELS * 1.02, f"the picture is {width}x{height}, over a megapixel"
    assert width * height >= 300_000, f"the picture is only {width}x{height}"
    costs["picture"] = (len(image), width, height)
    if shots is not None:
        (shots / "look-1.jpg").write_bytes(image)
    print(f"LOOK picture: {len(image)} bytes, {width}x{height}", flush=True)


def stays_awake():
    assert keeps_screen_on(), "the screen is not kept on while the camera watches"


def waits_for_a_change():
    text, _ = looked("a reading of the screen now showing", lambda t: scene_of(t) is not None)
    seen, before = change_of(text), scene_of(text)
    started = time.monotonic()
    session = re.search(r"Session ([\w-]+)\.", text).group(1)
    text, image = look(after=seen, session=session, wait_seconds=150, image=True)
    took = time.monotonic() - started
    assert "nothing has changed" not in text, f"no change was seen in {took:.0f} s: {text}"
    assert change_of(text) > seen, text
    # The picture kept may be of the screen mid-change; the words follow within a look or two.
    text, image = looked("the other screen's words", lambda t: scene_of(t) == 1 - before, image=True)
    if shots is not None and image is not None:
        (shots / "look-2.jpg").write_bytes(image)
    print(f"CHANGE seen by the waiting look after {took:.1f} s", flush=True)
    costs["wait"] = took
    quiet, _ = look(after=change_of(text) + 5, session=session, wait_seconds=5)
    assert "nothing has changed" in quiet, quiet
    costs["quiet"] = len(quiet.encode())


def an_agent_cannot_start_it_but_can_stop_it():
    control("show watch/off")
    see("the sheet with Start watching", START, timeout=60)
    text, image = looked("the tool says it is not watching", lambda t: "not watching" in t, image=True)
    assert "an agent" in text and image is None and "Latest picture" not in text, text
    assert not keeps_screen_on(), "the screen is still kept on after the watch ended"
    control("show watch/on")
    time.sleep(6)
    found = base.nodes()
    assert having(START)(found) and not having(WATCHING)(found), f"an agent's request started the camera: {base.visible_text(found)}"
    text, _ = look()
    assert "not watching" in text, text


def leaving_the_app_stops_it():
    tap(see("Start watching", START))
    see("watching again", WATCHING, timeout=60)
    looked("a picture of the new watch", lambda t: "watching since" in t and "Latest picture" in t)
    base.home()
    text, _ = looked("the tool says leaving stopped it", lambda t: "not watching" in t)
    assert "no longer in front" in text, text
    base.shell("am", "start", "-n", base.ACTIVITY, check=False)
    see("the sheet, stopped, saying why", "Jevons was no longer in front", timeout=60)


def short_landscape():
    def bounds(node):
        return tuple(map(int, re.findall(r"\d+", node.get("bounds", ""))))

    split = ("dumpsys", "activity", "service", "SystemUIService", "WMShell", "splitscreen")
    tasks = ("am", "stack", "list")
    jevons_task = re.compile(rf"taskId=(\d+): {re.escape(base.PACKAGE)}/\S+ bounds=\[(\d+),(\d+)\]\[(\d+),(\d+)\]")
    settings_task = re.compile(r"taskId=(\d+): com\.android\.settings/")

    def short_window(_):
        task = jevons_task.search(base.shell(*tasks))
        if task:
            _, x1, y1, x2, y2 = map(int, task.groups())
            if x2 - x1 > y2 - y1 and y2 - y1 < 900:
                return task
        return None

    def controls_in_frame(found):
        state, stop = having(WATCHING)(found), having(STOP)(found)
        if not state or not stop:
            return None
        task = short_window(found)
        if task is None:
            return None
        _, left, top, right, bottom = map(int, task.groups())
        for node in (state[0], stop[0]):
            x1, y1, x2, y2 = bounds(node)
            if not (left <= x1 < x2 <= right and top <= y1 < y2 <= bottom):
                return None
        return stop

    try:
        base.shell("settings", "put", "system", "font_scale", "1.8")
        # Keep the display above Jevons's 600dp portrait cutoff. A top/bottom
        # split gives it a short, wide window without triggering letterboxing.
        base.shell("wm", "user-rotation", "lock", "0")
        base.shell("wm", "size", "1550x1800")
        base.shell("wm", "density", "400")
        base.shell("am", "start", "-W", "-a", "android.settings.SETTINGS")
        other = base.wait_for("the Settings task", lambda _: settings_task.search(base.shell(*tasks)), timeout=30)
        base.shell("am", "start", "-W", "-n", base.ACTIVITY)
        base.shell(*split, "moveToSideStage", other.group(1), "0")
        window = base.wait_for("a short wide Jevons task", short_window, timeout=30)
        _, x1, y1, x2, y2 = map(int, window.groups())
        print(f"LANDSCAPE window: {x2 - x1}x{y2 - y1} px at 400dpi, 180% type", flush=True)
        base.shell("input", "tap", str((x1 + x2) // 2), str(y1 + 60))
        control("show watch")
        found = base.wait_for("the camera disclosure or Start", lambda nodes: having(START)(nodes) or having("watch.disclosure")(nodes))
        if START not in text_of(found[0]):
            left, top, right, bottom = bounds(found[0])
            middle, space = (left + right) // 2, (bottom - top) // 5
            base.shell("input", "swipe", str(middle), str(bottom - space), str(top + space), "300")
        tap(see("Start watching in landscape", START, timeout=30))
        prompt = base.wait_for("the camera prompt or the watch",
                               lambda found: having("While using the app")(found) or having(WATCHING)(found), timeout=60)[0]
        if WATCHING not in text_of(prompt):
            tap(prompt)
        looked("a picture from the short landscape watch", lambda text: "Latest picture" in text)
        stop = base.wait_for("indicator and Stop fit in short landscape at 180% text", controls_in_frame, timeout=60)[0]
        shot("landscape-large-text")
        tap(stop)
        text, image = looked("the landscape Stop withdraws the picture", lambda t: "not watching" in t, image=True)
        assert "the owner stopped it" in text and image is None, text
    except Exception:
        shot("landscape-failure")
        raise
    finally:
        task = jevons_task.search(base.shell(*tasks, check=False))
        if task:
            base.shell(*split, "exitSplitScreen", task.group(1), check=False)
        base.shell("wm", "size", "reset", check=False)
        base.shell("wm", "density", "reset", check=False)
        base.shell("settings", "put", "system", "font_scale", "1.0", check=False)


def main():
    global shots, lab, lab_home, lab_binary
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="an emulator, never the owner's device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--out", help="a new directory for the screenshots and the pictures looked at")
    parser.add_argument("--layout-only", action="store_true", help="run just the short landscape step")
    args = parser.parse_args()
    base.adb_serial = args.serial
    sending.base.adb_serial = args.serial
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    if args.out:
        shots = Path(args.out)
        shots.mkdir(parents=True)
    lab_binary = args.lab

    scratch = Path(tempfile.mkdtemp(prefix="jevons-watch-"))
    lab_home = scratch / "lab"
    base.adb("install", "-r", args.apk, timeout=180)
    for stream in ("1", "2", "3", "4", "5"):
        base.shell("cmd", "media_session", "volume", "--stream", stream, "--set", "0", check=False)
    base.adb("emu", "unfold", check=False)
    try:
        for attempt in range(1, base.PAIRING_ATTEMPTS + 1):
            lab, host_port, code = base.start_lab(args.lab, str(lab_home), stderr=(scratch / "lab.log").open("w"), flags=("--camera-look",))
            try:
                base.pair(args.port, host_port, code)
                break
            except AssertionError as failed:
                print(f"pairing attempt {attempt} failed: {failed}", flush=True)
                lab.terminate()
                lab.wait()
                if attempt == base.PAIRING_ATTEMPTS:
                    raise SystemExit("Could not pair the lab build; the journey did not run")
        time.sleep(3)
        base.dismiss_topic_card()
        if not args.layout_only:
            step("01 the owner starts a watch from the conversation", start_from_the_conversation)
            step("02 a look gives the words on the picture", first_look)
            step("03 a look asked for the picture gives a JPEG of a megapixel", look_with_the_picture)
            step("04 the screen is kept on", stays_awake)
            step("05 a waiting look answers when the picture changes", waits_for_a_change)
            step("06 an agent cannot start the camera but can stop it", an_agent_cannot_start_it_but_can_stop_it)
            step("07 leaving Jevons stops the watch", leaving_the_app_stops_it)
        step("08 indicator and Stop fit in short landscape at 180% text", short_landscape)
    finally:
        if lab is not None:
            lab.terminate()
            lab.wait()
        if shots is not None:
            for name in ("lab.log",):
                if (scratch / name).exists():
                    shutil.copy(scratch / name, shots / name)
        shutil.rmtree(scratch, ignore_errors=True)
    print("COSTS", json.dumps(costs), flush=True)
    if failures:
        raise SystemExit("FAILED (%d): %s" % (len(failures), "; ".join(failures)))
    print("Camera watch journey passed", flush=True)


if __name__ == "__main__":
    main()
