# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: an agent's request opens a web page on the pad, once, and the conversation says so.

On a private emulator, with a lab build and the lab backend (the lab's `open URL` control makes the
same request `jevons open URL` does, on the lab's own pad; docs/design/open-links.md):
- with Jevons in front, an https request takes the emulator's browser to the page: Jevons is no
  longer the focused app, the device's own database holds one open_outcome row saying opened, the
  service's row in the pad's replica says opened, and the conversation shows "Opened <host>";
- bringing Jevons back opens nothing again, and a second sync of the same row adds no line;
- a request that is not https is refused at the service: nothing opens, nothing is written;
- a request made while Jevons is behind another app waits, and opens when Jevons comes in front;
- an agent's ask (the lab's `open-ask URL`, what the open_url tool makes) opens nothing by itself: a
  card shows the whole address, Open opens it once, and Don't open opens nothing.

Needs an emulator (never the owner's device), the lab APK built with LAB_ORIGIN
http://127.0.0.1:PORT, and the lab backend binary (bin/jevons). Run:
    make android-open-lab
"""

import argparse
import importlib.util
import re
import shutil
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def load(name):
    spec = importlib.util.spec_from_file_location(name, ROOT / "scripts" / f"{name}.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


base = load("android_resume_journey")
sending = load("android_send_journey")

PAGE = "https://example.com/jevons-open-journey"
SITE = "example.com"
FRONT = re.compile(r"(?:topResumedActivity|mResumedActivity)[^\n]*? ([\w.]+)/")


def focused_package():
    """The app whose activity is on top, or "" while the platform will not say."""
    out = base.shell("dumpsys", "activity", "activities", check=False)
    found = FRONT.search(out)
    return found.group(1) if found else ""


def outcomes(scratch, name):
    db = sending.pull_bytes(sending.DEVICE_DB, scratch / name)
    return sending.query(db, "SELECT outcome, reason FROM open_outcome ORDER BY pk")


def replica_states(scratch, name):
    db = sending.pull_bytes(sending.CHAT_DB, scratch / name)
    return sending.query(db, "SELECT host, state FROM open_request ORDER BY pk")


def command(lab, line):
    lab.stdin.write(line + "\n")
    lab.stdin.flush()


def button(found, title):
    """The button that says exactly title: the card's "Open" is also a word in the conversation."""
    return next((n for n in found if title in (n.get("text"), n.get("content-desc"))), None)


def jevons_in_front():
    return focused_package() == base.PACKAGE


def bring_jevons_back():
    base.shell("am", "start", "-n", base.ACTIVITY)
    deadline = time.monotonic() + 30
    while time.monotonic() < deadline:
        if jevons_in_front():
            return
        time.sleep(1)
    raise AssertionError(f"Jevons did not come back to the front; {focused_package()} is")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="an emulator, never the owner's device")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--out", help="a directory for the screenshots")
    args = parser.parse_args()
    base.adb_serial = args.serial
    sending.base.adb_serial = args.serial
    if not args.serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    out = Path(args.out) if args.out else None
    if out:
        out.mkdir(parents=True, exist_ok=True)

    def snap(name):
        if out:
            base.shell("screencap", "-p", "/sdcard/jevons-open.png")
            base.adb("pull", "/sdcard/jevons-open.png", str(out / f"{name}.png"))

    scratch = Path(tempfile.mkdtemp(prefix="jevons-open-"))
    base.adb("install", "-r", args.apk, timeout=180)
    lab = None
    try:
        for attempt in range(1, base.PAIRING_ATTEMPTS + 1):
            lab, host_port, code = base.start_lab(args.lab, str(scratch / "lab"))
            try:
                base.pair(args.port, host_port, code)
                break
            except AssertionError as failed:
                print(f"pairing attempt {attempt} failed: {failed}", flush=True)
                lab.terminate()
                lab.wait()
                if attempt == base.PAIRING_ATTEMPTS:
                    raise SystemExit("Could not pair the lab build; the journey did not run")

        # A conversation to see the line in: one message sent and answered.
        sending.send("Here is where the conversation starts")
        base.wait_for("the agent's reply", lambda f: sending.find_text(f, sending.AGENT_REPLY))
        time.sleep(2)
        assert jevons_in_front(), f"Jevons is in front before the request; {focused_package()!r} is"
        assert not outcomes(scratch, "none-yet"), "no outcome before any request"

        # 1. An https request with Jevons in front opens the browser.
        command(lab, "open " + PAGE)
        base.wait_until("Jevons to give way to the browser", lambda: True if not jevons_in_front() and focused_package() else None, timeout=60)
        browser = focused_package()
        assert browser and browser != base.PACKAGE, f"a browser is in front: {browser!r}"
        snap("1-browser")
        deadline = time.monotonic() + 30
        rows = []
        while time.monotonic() < deadline:
            rows = outcomes(scratch, "opened")
            if rows and rows[0][0] == "opened":
                break
            time.sleep(1)
        assert rows == [("opened", "")], f"the pad wrote that it opened: {rows}"
        print(f"PASS the request opened the page in {browser}; the pad's outcome is opened", flush=True)

        # 2. Back in Jevons: the line is in the conversation, the service's row says opened, and
        # nothing opens again.
        bring_jevons_back()
        found = base.wait_for("the line in the conversation", lambda f: sending.find_text(f, "Opened " + SITE), timeout=30)
        snap("2-line")
        deadline = time.monotonic() + 30
        states = []
        while time.monotonic() < deadline:
            states = replica_states(scratch, "states")
            if states and states[0][1] == "opened":
                break
            time.sleep(1)
        assert states == [(SITE, "opened")], f"the service's row says it opened: {states}"
        time.sleep(5)
        assert jevons_in_front(), "nothing opened a second time"
        assert outcomes(scratch, "again") == [("opened", "")], "still one outcome"
        lines = sum(1 for n in base.nodes() if "Opened " + SITE in ((n.get("text") or "") + (n.get("content-desc") or "")))
        assert lines == 1, f"one line, not {lines}"
        print("PASS back in Jevons: one 'Opened example.com' line, the service's row says opened, nothing replayed", flush=True)

        # 3. A request that is not https never becomes a row.
        command(lab, "open http://example.com/plain")
        time.sleep(5)
        assert jevons_in_front() and len(outcomes(scratch, "plain")) == 1, "a plain http request opened nothing"
        assert len(replica_states(scratch, "plain-rows")) == 1, "and made no request"
        print("PASS an http address makes no request and opens nothing", flush=True)

        # 4. Behind another app a request waits; coming in front opens it.
        base.shell("input", "keyevent", "KEYCODE_HOME")
        base.wait_until("Jevons behind the launcher", lambda: True if not jevons_in_front() else None, timeout=30)
        launcher = focused_package()
        command(lab, "open " + PAGE + "-later")
        time.sleep(8)
        assert focused_package() == launcher, f"nothing started from behind another app: {focused_package()!r}"
        assert len(outcomes(scratch, "waiting")) == 1, "and nothing was claimed"
        bring_jevons_back()
        base.wait_until("the browser", lambda: True if not jevons_in_front() and focused_package() not in ("", launcher) else None, timeout=60)
        deadline = time.monotonic() + 30
        while time.monotonic() < deadline and len(outcomes(scratch, "later")) < 2:
            time.sleep(1)
        assert [r[0] for r in outcomes(scratch, "later")] == ["opened", "opened"], outcomes(scratch, "later")
        snap("4-later")
        print("PASS a request made behind another app waited and opened when Jevons came in front", flush=True)

        # 5. An agent's ask waits on a card with its whole address, and only a tap opens it.
        def ask(address):
            command(lab, "open-ask " + address)
            base.wait_for("the card with the whole address", lambda f: sending.find_text(f, address), timeout=30)

        bring_jevons_back()
        asked = PAGE + "-asked?from=an-agent&and=a-long-tail-" + "x" * 60
        ask(asked)
        snap("5-card")
        time.sleep(8)
        assert jevons_in_front() and len(outcomes(scratch, "asked")) == 2, "an ask opened something with no tap"
        sending.tap(base.wait_for("Open", lambda f: button(f, "Open")))
        base.wait_until("the browser", lambda: True if not jevons_in_front() and focused_package() not in ("", launcher) else None, timeout=60)
        deadline = time.monotonic() + 30
        while time.monotonic() < deadline and [r[0] for r in outcomes(scratch, "tapped")] != ["opened"] * 3:
            time.sleep(1)
        assert [r[0] for r in outcomes(scratch, "tapped")] == ["opened"] * 3, outcomes(scratch, "tapped")
        snap("5-opened")
        bring_jevons_back()
        base.wait_for("the card to be gone", lambda f: True if button(f, "Don't open") is None else None, timeout=30)
        ask(PAGE + "-unwanted")
        sending.tap(base.wait_for("Don't open", lambda f: button(f, "Don't open")))
        base.wait_for("the card to go", lambda f: True if button(f, "Don't open") is None else None, timeout=30)
        time.sleep(5)
        last = outcomes(scratch, "unwanted")
        assert jevons_in_front() and len(last) == 4 and last[3][0] == "refused", f"Don't open opened something: {last}"
        print("PASS an agent's ask showed its whole address, opened on the tap alone, and Don't open opened nothing", flush=True)
    except BaseException:
        try:
            print("on screen:", base.visible_text(base.nodes()), flush=True)
            print("focused:", focused_package(), flush=True)
            sending.diagnose(scratch)
            snap("failed")
        except Exception as why:  # the failure itself is what matters
            print("could not gather the failure's evidence:", why, flush=True)
        raise
    finally:
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        shutil.rmtree(scratch, ignore_errors=True)
    print("Open journey passed")


if __name__ == "__main__":
    main()
