# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Locked hands-free on a private, muted emulator with the recording lab (🎯T1522).

Run under lab_emulator.py, with an emulatorLoopback APK. Spyder owns the
reservation and installation. Use the lab's Android test bridge for system
faults, injection, accessibility and pulling the two databases. No live
accounts, providers, threads, audio output or production app.
"""
import argparse
import math
import os
from pathlib import Path
import random
import re
import secrets
import string
import struct
import subprocess
import sys
import time

import android_voice_direct_journey as direct
import android_reply_queue_journey as replies
import bundle_state_journey as bundles

base, mic, send = direct.base, direct.replay, replies.send_journey
shell, package = base.shell, base.PACKAGE
clock = time.monotonic
start = clock()
serial = os.environ.get("ANDROID_SERIAL", "")
owner = "locked-" + serial
folder = Path(os.environ.get("JEVONS_EMULATOR_DIR", "."))
home = folder / "home"
RATE = 16000
MIC = "Talk; hold for hands-free"
CALL = "5550199"


def note(*args):
    print(serial, round(clock() - start, 1), *args, flush=True)


def spyder(cmd, *args):
    subprocess.run(["spyder", cmd, serial, *args, "--as", owner], check=True, timeout=180)


def until(why, check, timeout=25):
    end = clock() + timeout
    while True:
        value = check()
        if value:
            return value
        if clock() >= end:
            raise AssertionError(why)
        time.sleep(0.6)


def log():
    return base.adb("logcat", "-d", "-s", "Jevons:I", "AndroidRuntime:E")


def locked():
    policy = shell("dumpsys", "window", "policy")
    assert "showing=true" in policy or "mShowingLockscreen=true" in policy, "no keyguard"
    assert "mWakefulness=Asleep" in shell("dumpsys", "power"), "screen is on"


def asleep():
    shell("input", "keyevent", "KEYCODE_SLEEP")
    until("sleep", lambda: "mWakefulness=Asleep" in shell("dumpsys", "power"))
    locked()


def enter():
    shell("input", "keyevent", "KEYCODE_WAKEUP")
    shell("wm", "dismiss-keyguard")
    base.expect_chat("return")
    mic.long_press(base.wait_for(MIC, lambda f: base.with_description(f, MIC)))
    until("foreground service", lambda: "isForeground=true" in service())
    asleep()
    note("locked and foreground", "ConversationService", "deviceLocked=1" in shell("dumpsys", "trust"))
    audio = shell("dumpsys", "audio")
    active = next((line for line in audio.splitlines() if "Active communication device:" in line), "")
    note("route", active.strip())
    assert "type:speaker " in active, active


def service():
    out = shell("dumpsys", "activity", "services", package)
    return next((row for row in out.split("* ServiceRecord{") if "ConversationService" in row.partition("\n")[0]), "")


def inject(audio):
    local = folder / "sample.pcm"
    local.write_bytes(audio)
    base.adb("push", str(local), "/data/local/tmp/sample.pcm")
    mic.run_as("cp", "/data/local/tmp/sample.pcm", "files/sample.pcm")
    mic.run_as("mv", "files/sample.pcm", "files/lab-next.pcm")


def counts():
    db = send.pull_bytes(send.DEVICE_DB, folder / "device")
    sent = send.query(db, "SELECT text FROM owner_message WHERE spoken=1")
    spoken = send.query(db, "SELECT message_id FROM reply_voice WHERE state='spoken'")
    pcm = re.findall(r"lab spoken bytes=(\d+) nonzero=(\d+)", log())
    return len(sent), len(spoken), sum(int(n) > 0 for _, n in pcm)


def turns(n):
    for _ in range(n):
        locked()
        assert "deviceLocked=1" in shell("dumpsys", "trust"), "unlocked before speech"
        before = counts()
        assert len(set(before)) == 1, before
        inject(speech)
        until("no complete reply", lambda: counts() == tuple(x+1 for x in before), 35)
        locked()
        note("PASS locked owner, spoken, non-silent PCM", counts())
        time.sleep(1)


def call():
    n = log().count("lab interrupted=true")
    base.adb("emu", "gsm", "call", CALL)
    try:
        time.sleep(2)
        base.adb("emu", "gsm", "accept", CALL)
        until("call did not pause", lambda: log().count("lab interrupted=true") > n)
        time.sleep(2)
        assert "isForeground=true" in service()
        note("call paused", [x for x in log().splitlines() if "lab interrupted" in x][-2:])
    finally:
        base.adb("emu", "gsm", "cancel", CALL)
    until("call did not resume", lambda: log().count("lab interrupted=false") > n)
    asleep()
    turns(1)


def title():
    out = shell("dumpsys", "notification", "--noredact")
    found = re.findall(r"android\.title=String \((Jevons hands-free is \w+)\)", out)
    return found[-1] if found else ""


def interrupted_words():
    """A call after some words: the same turn hears again after it and sends both parts."""
    locked()
    before = counts()
    n = log().count("lab interrupted=true")
    # Long enough that the pause cannot end the turn before the call does.
    inject(speech * 3)
    until("no words before the call", lambda: any(
        p.stat().st_size > RATE for p in home.glob("hearing-*.pcm")), 20)
    time.sleep(2.5)
    base.adb("emu", "gsm", "call", CALL)
    try:
        time.sleep(2)
        base.adb("emu", "gsm", "accept", CALL)
        until("call did not pause", lambda: log().count("lab interrupted=true") > n)
        time.sleep(6)
        assert counts() == before, ("sent during the call", counts(), before)
        assert title() == "Jevons hands-free is paused", title()
        note("PASS call after words: nothing sent, notice", title())
    finally:
        base.adb("emu", "gsm", "cancel", CALL)
    until("call did not resume", lambda: log().count("lab interrupted=false") > n)
    until("notice not live again", lambda: title() == "Jevons hands-free is live", 10)
    asleep()
    time.sleep(1)
    inject(speech)
    until("the resumed turn did not send itself", lambda: counts() == tuple(x+1 for x in before), 45)
    db = send.pull_bytes(send.DEVICE_DB, folder / "device")
    text = send.query(db, "SELECT text FROM owner_message WHERE spoken=1 ORDER BY rowid DESC LIMIT 1")[0][0]
    # The lab recogniser numbers each listen's words from word1: two listens, one message.
    assert len(re.findall(r"\bword1\b", text)) == 2, text
    note("PASS one message from both sides of the call", text)


def network():
    n = counts()
    shell("cmd", "connectivity", "airplane-mode", "enable")
    try:
        shell("svc", "wifi", "disable")
        time.sleep(8)
        assert counts() == n
        note("offline", shell("cmd", "connectivity", "airplane-mode").strip())
    finally:
        shell("cmd", "connectivity", "airplane-mode", "disable")
        shell("svc", "wifi", "enable")
    until("reconnect", lambda: "VALIDATED" in shell("dumpsys", "connectivity"))
    time.sleep(4)
    turns(1)


def offline(on):
    shell("cmd", "connectivity", "airplane-mode", "enable" if on else "disable")
    shell("svc", "wifi", "disable" if on else "enable")


def reconnect_call():
    """A call after words that ends while the link to the Mac is down: the
    lock screen says paused and nothing listens until the link is back; then
    the same turn hears again and sends one message with both parts."""
    locked()
    before = counts()
    n = log().count("lab interrupted=true")
    inject(speech * 3)
    until("no words before the call", lambda: any(
        p.stat().st_size > RATE for p in home.glob("hearing-*.pcm")), 20)
    time.sleep(2.5)
    base.adb("emu", "gsm", "call", CALL)
    try:
        time.sleep(2)
        base.adb("emu", "gsm", "accept", CALL)
        until("call did not pause", lambda: log().count("lab interrupted=true") > n)
        offline(True)
        time.sleep(2)
    finally:
        base.adb("emu", "gsm", "cancel", CALL)
    try:
        until("call did not end offline", lambda: log().count("lab interrupted=false") > n)
        # Long enough for the link to be seen down and several beats to pass.
        time.sleep(10)
        assert counts() == before, ("sent while the Mac was out of reach", counts(), before)
        assert title() == "Jevons hands-free is paused", ("notice while the Mac was out of reach", title())
        note("PASS call ended offline: nothing sent, notice", title())
    finally:
        offline(False)
    until("reconnect", lambda: "VALIDATED" in shell("dumpsys", "connectivity"))
    until("notice not live after the link came back", lambda: title() == "Jevons hands-free is live", 30)
    asleep()
    time.sleep(1)
    inject(speech)
    until("the resumed turn did not send itself", lambda: counts() == tuple(x+1 for x in before), 45)
    db = send.pull_bytes(send.DEVICE_DB, folder / "device")
    text = send.query(db, "SELECT text FROM owner_message WHERE spoken=1 ORDER BY rowid DESC LIMIT 1")[0][0]
    assert len(re.findall(r"\bword1\b", text)) == 2, text
    note("PASS one message from both sides of a call that ended offline", text)


def end():
    shell("input", "keyevent", "KEYCODE_WAKEUP")
    time.sleep(1)
    # Android may collapse actions below a more recent call notification.
    # Expand only our own conversation, never another notification.
    def visible():
        nodes = base.nodes()
        words = base.visible_text(nodes)
        note("locked shade", [w for w in words if "hands-free" in w or w.lower() == "end"])
        assert not any("word1" in w or "I’ll keep" in w or "Both routes finish" in w for w in words)
        return nodes

    def action(nodes):
        return next((n for n in nodes if (n.get("text") or "").lower() == "end"), None)

    nodes = visible()
    for attempt in range(5):
        title = mic.find_text(nodes, "Jevons hands-free")
        if title is None and attempt == 0:
            shell("cmd", "statusbar", "expand-notifications")
            nodes = visible()
            continue
        if title is not None:
            if action(nodes) is not None:
                break
            # SystemUI can group a topic and this service. Expand the group,
            # then the service, before considering a scroll.
            expand = next((e for n in reversed(nodes) if title in n.iter() for e in n.iter()
                           if e.get("content-desc") == "Expand"), None)
            if expand is not None:
                mic.tap(expand)
                nodes = visible()
                continue
        # The notification column is on the left of the unfolded emulator.
        width, height = map(int, re.findall(r"([0-9]+)x([0-9]+)", shell("wm", "size"))[-1])
        x = str(width // 4)
        shell("input", "swipe", x, str(3 * height // 4), x, str(height // 3), "450")
        nodes = visible()
    button = action(nodes)
    if button is None or mic.find_text(nodes, "Jevons hands-free") is None:
        spyder("screenshot", "--output", str(Path("build", serial + "-locked.png").resolve()))
        note("shade labels", base.visible_text(nodes)[:65])
        raise AssertionError("no hands-free End in the locked shade")
    assert "deviceLocked=1" in shell("dumpsys", "trust"), "unlocked before End"
    mic.tap(button)
    until("End left service", lambda: "isForeground=true" not in service())
    assert "deviceLocked=1" in shell("dumpsys", "trust"), "End unlocked the phone"
    note("PASS End under keyguard")


def pocket():
    """Three minutes of low rumble and bursts of fabric-like broadband noise."""
    rnd = random.Random(1522)
    out = bytearray()
    low = 0.0
    for i in range(RATE * 180):
        low = .985 * low + .17 * rnd.gauss(0, 1)
        road = 500 * (1 + .25 * math.sin(i / RATE)) * (.9 * low + .25 * rnd.gauss(0, 1))
        rustle = 1800 * math.exp(-12 * ((i / RATE) % 7)) * rnd.gauss(0, 1)
        out.extend(struct.pack("<h", round(road + rustle)))
    return out


def idle():
    return shell("dumpsys", "deviceidle", "get", "deep").strip()


def doze(exempt):
    shell("dumpsys", "battery", "unplug")
    if exempt:
        shell("dumpsys", "deviceidle", "whitelist", "+" + package)
    assert (package in shell("dumpsys", "deviceidle", "whitelist")) == exempt
    enter()
    note("forcing Doze, exempt", exempt, shell("dumpsys", "deviceidle", "force-idle").strip())
    until("Doze not forced", lambda: idle() == "IDLE")
    began = clock()
    if exempt:
        inject(pocket())
        until("noise not consumed", lambda: "lab-next.pcm" not in mic.run_as("ls", "files"))
    for checkpoint in [190, 600]:
        time.sleep(max(0, began + checkpoint - clock()))
        locked()
        note("idle checkpoint", round(clock() - began, 1), idle(), "exempt", exempt,
             "counts", counts(), "streams", len(list(home.glob("*.pcm"))))
        assert idle() == "IDLE" and counts() == (0, 0, 0)
    try:
        turns(3)
    except AssertionError:
        if exempt:
            raise
        note("no exemption, failed to finish turn", counts(), log().splitlines()[-6:])
        shell("dumpsys", "deviceidle", "whitelist", "+" + package)
        time.sleep(6)
        note("after exemption", idle(), counts())
        turns(3)
    assert idle() == "IDLE"
    note("PASS Doze", exempt, round(clock() - began, 1))
    shell("dumpsys", "deviceidle", "unforce")
    end()


def run(args, lab, code):
    global speech
    lab.stdin.write(code + "\n")
    lab.stdin.flush()
    assert lab.stdout.readline().startswith("READY")
    spyder("install", str(Path(args.apk).resolve()))
    shell("locksettings", "set-disabled", "false")
    shell("settings", "put", "secure", "lock_screen_lock_after_timeout", "0")
    shell("settings", "put", "secure", "lock_screen_show_notifications", "1")
    base.clear_for_pairing()
    shell("input", "keyevent", "KEYCODE_WAKEUP")
    shell("wm", "dismiss-keyguard")
    shell("am", "start", "-n", base.ACTIVITY, "--es", base.PAIRING_EXTRA, code)
    base.expect_chat("lab connection", 35)
    direct.push_mic(bytes(3200), folder)
    speech = direct.spoken(direct.SENTENCES[0][0], folder)
    # Use the quiet-capture journey's reference car calibration, unchanged for
    # the speech, silence and noise inputs. The lab recogniser measures energy.
    from handsfree_quiet_journey import groups
    car = groups(120)["direct noise"][0]
    car.make([])
    (home / "voice-level").write_text(f"{car.level:.0f}")
    note("car reference level", round(car.level))
    note("fixture bytes", len(speech))

    def ready():
        state = bundles.state(args.port)
        return state["paired"] and state["running"] and state["running"] == state["served"]

    until("bundle not applied", ready, 60)
    note("branch bundle active", bundles.state(args.port)["running"])
    direct.settings_choose("With Soniox", "This device")
    direct.settings_done()
    # Discard the preview from choosing the device voice in settings.
    shell("logcat", "-c")
    if args.case == "duty":
        return duty()
    # A disposable device PIN makes dismiss-keyguard insufficient. End
    # must work without authenticating, even on a secure keyguard.
    shell("locksettings", "set-pin", str(secrets.randbelow(900000) + 100000))
    if args.case != "short":
        doze(args.case == "exempt")
        return
    enter()
    failures = []
    for step in (lambda: turns(3), call, interrupted_words, network, reconnect_call, end):
        try:
            step()
        except AssertionError as error:
            failures.append(str(error))
            note("FAIL", step.__name__, str(error)[:250], counts())
    if failures:
        raise AssertionError(failures)
    note("PASS short sequence")


def duty():
    # An emulator AudioRecord on the silent virtual input instead of a file.
    # The mic duty counter is meaningful only on this path.
    mic.run_as("rm", "files/lab-mic.pcm")
    shell("dumpsys", "battery", "unplug")
    enter()
    time.sleep(120)
    locked()
    assert counts() == (0, 0, 0)
    # Unlocking must bring back the same active microphone. End by holding it.
    shell("input", "keyevent", "KEYCODE_WAKEUP")
    shell("wm", "dismiss-keyguard")
    base.expect_chat("active conversation")
    mic.long_press(base.wait_for("active microphone", lambda f: base.with_description(f, "Send what I said")))
    until("long press left the service", lambda: "isForeground=true" not in service())
    until("no AudioRecord counter", lambda: "physical_mic=true" in log())
    samples = re.findall(r"elapsed_ms=(\d+) awake_ms=(\d+) physical_mic=true tx_bytes=(\d+) rx_bytes=(\d+)", log())
    elapsed, awake, sent, received = max(tuple(map(int, s)) for s in samples)
    assert elapsed >= 120000, samples
    note("AudioRecord sample ms, awake ms, tx, rx", elapsed, awake, sent, received)
    note("hourly mic s, awake s, tx bytes, rx bytes", 3600, round(3600 * awake / elapsed),
         round(3600000 * sent / elapsed), round(3600000 * received / elapsed))


def main():
    assert re.fullmatch("emulator-[0-9]+", serial) and folder.name.startswith("jevons-emulator-")
    base.adb_serial = replies.base.adb_serial = send.base.adb_serial = serial
    p = argparse.ArgumentParser()
    p.add_argument("--port", type=int, default=17486)
    p.add_argument("--apk", default="android/app/build-lab/outputs/apk/debug/app-debug.apk")
    p.add_argument("--lab", default="bin/jevons")
    p.add_argument("--case", choices=("short", "exempt", "default", "duty"), default="short")
    args = p.parse_args()
    home.mkdir()
    code = "".join(secrets.choice(string.ascii_uppercase) for _ in range(base.CODE_LENGTH))
    spyder("reserve", "--wait", "90s", "--ttl", "2000", "--note", "disposable locked audio journey")
    try:
        with subprocess.Popen([args.lab, "lab", "--home", str(home), "--addr", f"127.0.0.1:{args.port}",
                               "--record-voice", "--relay-voice"], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                              stderr=(folder / "lab.err").open("w"), text=True) as lab:
            try:
                run(args, lab, code)
            except BaseException:
                note("bundle", bundles.state(args.port))
                note("all services", [s[:200] for s in shell("dumpsys", "activity", "services", package).splitlines() if any(
                    key in s for key in ("ServiceRecord", "isForeground"))][:12])
                note("diagnostic", [s[:200] for s in log().splitlines() if any(
                    key in s for key in ("lab ", "voice", "Exception", "Conversation", "failed", "Power"))][-26:])
                note("service", service()[:820])
                note("keyguard", [x for x in shell("dumpsys", "window", "policy").splitlines() if "showing=" in x])
                note("streams", [(p.name, p.stat().st_size) for p in home.glob("*.pcm")][-6:])
                raise
            finally:
                note("samples", [s for s in log().splitlines() if "lab " in s][-18:])
                lab.terminate()
    finally:
        spyder("release")


if __name__ == "__main__":
    if "--matrix" in sys.argv:
        children = []
        for index, case in enumerate(("short", "exempt", "default", "duty")):
            port = str(17486 + index)
            if len(sys.argv) > 2 and case not in sys.argv[2:]:
                continue
            children.append(subprocess.Popen([
                sys.executable, "scripts/lab_emulator.py", "--", sys.executable, "-Bu", __file__,
                "--port", port, "--apk", "build/locked-" + port + ".apk", "--case", case,
                "--lab", os.environ.get("LOCKED_LAB", "bin/jevons")]))
        assert children, "no matching case"
        results = [child.wait() for child in children]
        raise SystemExit(int(any(results)))
    main()
