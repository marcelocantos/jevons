# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""cv -d -wait apk-lab. Install once by adb. The paired pad must install the next
version itself, resume the very same share before a tap, and keep unsent words.
The lab uses publish_both in a disposable home. No live publish or Spyder order.
"""
import http.client
import json
import os
from pathlib import Path
import secrets
import subprocess
import time
from types import SimpleNamespace

import android_composer_journey as composer
import android_live_location_journey as loc
from android_send_journey import find_text
import install_pad

base = composer.base
PORT = 17523
FIRST = Path("bin/previous-lab.apk")
SECOND = Path("android/app/build-lab/outputs/apk/debug/app-debug.apk")
NOTE, NOTE_TITLE = "wait:update", "Jevons can’t update yet"
DRAFT, PENDING = "Still writing", "Waiting for delivery"
CUT = 1024 * 1024


class Cut(composer.Handler):
    def do_GET(self):
        if not self.path.startswith("/v1/pad/apk/"):
            return self.forward()
        ranges = self.server.ranges
        ranges.append(self.headers.get("Range"))
        if not self.server.interrupt:
            return self.forward()
        self.server.interrupt = False
        up = http.client.HTTPConnection("127.0.0.1", self.server.upstream, timeout=30)
        try:
            up.request("GET", self.path, headers=self.headers)
            reply = up.getresponse()
            assert reply.status == 200
            self.send_response(200)
            self.send_header("Content-Length", reply.getheader("Content-Length"))
            self.send_header("Connection", "close")
            self.end_headers()
            self.wfile.write(reply.read(CUT))
            self.close_connection = True
        finally:
            up.close()


class Journey(composer.Journey):
    def hub(self, op):
        self.control(op)
        return json.loads(self.lab.stdout.readline())

    def logged(self, why):
        return self.device("SELECT pk FROM pad_log WHERE source='event' AND line LIKE ?", "%Android update: " + why + "%")

    def switch(self, checked, timeout):
        return base.wait_for("install switch", lambda nodes: next((n for n in nodes
            if (n.get("checkable") == "true" or "Switch" in n.get("class", ""))
            and n.get("checked") == ("true" if checked else "false")), None), timeout)

    def shade(self):
        return base.shell("cmd", "notification", "list")

    def button(self, title):
        return base.wait_for(title, lambda nodes: next((n for n in nodes if title in
            (n.get("text"), n.get("content-desc"))), None), 25)

    def update_action(self, title):
        # The topic may already be open when Android returns to the app.
        def find(nodes):
            action = find_text(nodes, title)
            if action is not None:
                return action, True
            chip = find_text(nodes, "Update Jevons")
            return (chip, False) if chip is not None else None

        node, opened = base.wait_for("Update Jevons", find, 25)
        if not opened:
            self.tap(node)
        return self.button(title)

    def run(self, code, directory):
        old = install_pad.apk_version(FIRST, base.PACKAGE)
        new = install_pad.apk_version(SECOND, base.PACKAGE)
        assert old < new
        assert "Success" in base.adb("install", "--no-incremental", str(FIRST), timeout=180)
        base.pair(PORT, self.proxy.server_port, code)
        self.ready()
        self.until("running APK", lambda: self.running(old))
        rev = subprocess.check_output(["git", "rev-parse", "--short=9", "HEAD"], text=True).strip()
        path = directory / "current.json"
        install_pad.publish_both(directory, self.folder / "spyder", SECOND, rev, new)
        good = json.loads(path.read_text())

        def offer(**parts):
            temp = directory / "next"
            temp.write_text(json.dumps(dict(good, **parts, published=time.time_ns() // 1_000_000)))
            temp.chmod(0o600)
            temp.replace(path)

        self.until("missing grant", lambda: self.logged("allow installs"))
        self.update_action("Open settings")
        self.shot("grant")
        assert not self.proxy.ranges
        # Seen in the app, the card is enough. Left alone, the update says so in the shade
        # (waitnotice.luau), and that notification opens the very setting.
        assert NOTE not in self.shade()
        base.shell("input", "keyevent", "KEYCODE_HOME")
        self.until("a notification for the missing grant", lambda: NOTE in self.shade(), 90)
        switch = None
        for attempt in range(3):
            base.shell("cmd", "statusbar", "expand-notifications")
            # The shade is still sliding down when it first reads; a tap then lands on what is under it.
            time.sleep(2)
            notice = self.button(NOTE_TITLE)
            if attempt == 0:
                self.shot("grant-notification")
            self.tap(notice)
            try:
                switch = self.switch(False, 12)
                break
            except AssertionError:
                # A tap on a shade still sliding down can miss. The notification is still up when it did.
                assert NOTE in self.shade(), "the notification was taken but the setting did not open"
        assert switch is not None, "the notification never opened the setting"
        self.shot("settings")
        offer(version=old-1)
        self.until("older version ignored", lambda: self.logged("older build ignored"))
        for _ in range(3):
            self.tap(switch)
            try:
                self.until("Android allows installs", lambda: "allow" in base.shell(
                    "appops", "get", base.PACKAGE, "REQUEST_INSTALL_PACKAGES"), 6)
                break
            except AssertionError:
                switch = self.switch(False, 6)
        else:
            raise AssertionError("the install switch never turned on")
        base.shell("input", "keyevent", "KEYCODE_BACK")
        self.ready()
        assert not self.proxy.ranges
        self.until("the notification goes with the condition", lambda: NOTE not in self.shade(), 20)
        self.say("missing grant said in the shade, opened the setting, cleared with the grant; older version stopped the download")
        offer(sha256="0"*64)
        self.until("bad checksum refused", lambda: self.logged("APK checksum mismatch"))
        self.update_action("Retry")
        self.shot("checksum")
        assert self.running(old)
        install_pad.withdraw(directory, self.folder / "spyder", rev)
        self.until("withdrawn", lambda: not self.chat("SELECT version FROM served_apk"))
        self.say("wrong hash rejected, repeated failure shown")
        for permission in ("ACCESS_COARSE_LOCATION", "ACCESS_FINE_LOCATION", "ACCESS_BACKGROUND_LOCATION"):
            base.shell("pm", "grant", base.PACKAGE, "android.permission." + permission)
        loc.write_lab_fix(-33.8568, 151.2153)
        assert self.hub("share")["state"] in ("requested", "sharing", "sent")
        self.until("original viewer sees a fix", lambda: self.hub("position")[0] > 0)
        self.proxy.offline = ("/v1/pipe/device",)
        self.type(PENDING)
        self.send()
        self.until("pending message", lambda: self.messages(PENDING))
        before = self.messages(PENDING)
        self.type(DRAFT)
        assert not self.landed(PENDING)
        self.tap(base.wait_for("Lunch", lambda nodes: find_text(nodes, "Lunch")))
        detail = "Looking for a table near the river."
        base.wait_for("selected Lunch", lambda nodes: find_text(nodes, detail))
        assert self.device("SELECT topic_id FROM topic_pick") == [("picnic",)]
        self.shot("before")
        base.shell("input", "keyevent", "KEYCODE_HOME")
        self.proxy.interrupt = True
        start = time.monotonic()
        install_pad.publish_both(directory, self.folder / "spyder", SECOND, rev, new)
        self.until("held behind while listening", lambda: self.logged("waiting for Hey Jevons"))
        assert self.running(old)
        self.say("staged APK stayed behind until the window returned")
        base.shell("am", "start", "-n", base.ACTIVITY, "--es", "lab_hold", "audio")
        self.until("held while dictating", lambda: self.logged("dictating"))
        assert f"bytes={CUT}-" in self.proxy.ranges, self.proxy.ranges
        assert self.running(old)
        self.say(f"{good['size']} bytes, resumed at {CUT}, held for dictation")
        seq, _ = self.hub("position")
        assert seq > 0
        ready = time.monotonic()
        base.shell("am", "start", "-n", base.ACTIVITY, "--es", "lab_hold", "idle")
        self.until("replacement running without a tap", lambda: self.running(new), 45)
        end = time.monotonic()
        self.say(f"version {old} to {new} in {end-start:.2f}s from publish, {end-ready:.2f}s from release")
        assert self.messages(PENDING) == before and not self.landed(PENDING) and self.draft() == DRAFT
        installed = self.device("SELECT value ->> '$.installed_at' FROM pad_state WHERE key='running_apk'")[0][0]
        assert installed > 0

        # A stationary phone can go five minutes between sends. The first
        # new fix may already be on the relay before we read running_apk.
        def resumed():
            latest, at = self.hub("position")
            return (latest, at) if latest > seq and at >= installed else None

        latest, at = self.until("the original viewer receives a fix from the new app", resumed)
        self.say(f"same viewer, seq {seq} to {latest}, fix {at-installed}ms after installation without opening Jevons")
        if not base.in_app():
            self.until("return notification", lambda: "jevons-updated" in base.shell("cmd", "notification", "list"))
            base.shell("cmd", "statusbar", "expand-notifications")
            notice = self.button("Jevons updated")
            self.shot("return")
            self.tap(notice)
        base.wait_for("restored Lunch", lambda nodes: find_text(nodes, detail), 12)
        self.shot("after")
        self.until("selected topic", lambda: self.device("SELECT topic_id FROM topic_pick") == [("picnic",)])
        self.proxy.offline = ()
        self.until("original pending send lands", lambda: self.landed(PENDING))
        assert self.messages(PENDING) == before and self.draft() == DRAFT
        self.box_is(DRAFT)
        self.say("draft and original pending send on the same thread, delivery after reconnect")

    def running(self, version):
        return self.device("SELECT value ->> '$.version' FROM pad_state WHERE key='running_apk'") == [(version,)]


def main():
    serial = os.environ.get("ANDROID_SERIAL", "")
    if not serial.startswith("emulator-") or not os.environ.get("JEVONS_EMULATOR_DIR"):
        raise SystemExit("Run through scripts/lab_emulator.py")
    base.adb_serial = loc.base.adb_serial = serial
    folder = Path(os.environ["JEVONS_EMULATOR_DIR"])
    home = folder / "service"
    directory = home / "builds/android"
    directory.mkdir(parents=True)
    shots = os.environ.get("APK_SHOTS")
    if shots:
        Path(shots).mkdir(parents=True, exist_ok=True)
    j = Journey(SimpleNamespace(shots=shots), folder)
    code = "".join(secrets.choice("ABCDEFGHJKLMNPQRSTUVWXYZ") for _ in range(base.CODE_LENGTH))
    key = secrets.token_hex(32)
    relay = subprocess.Popen(["node", "relay/serve.mjs", "--port", "0"],
                             stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
    try:
        relay.stdin.write(key + "\n")
        relay.stdin.close()
        origin = relay.stdout.readline().split()[1]
        port = origin.rsplit(":", 1)[1]
        base.adb("reverse", "tcp:" + port, "tcp:" + port)
        j.lab = subprocess.Popen(["bin/hub-lab", "-test.run=^TestHubLab$"],
                                 stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True,
                                 env=dict(os.environ, JEVONS_HUB_LAB_CODE=code, JEVONS_HUB_APK_HOME=str(home),
                                          JEVONS_LAB_LOCATION_KEY=key, JEVONS_LAB_LOCATION_RELAY=origin))
        ready = j.lab.stdout.readline()
        assert ready.startswith("READY http://127.0.0.1:")
        j.proxy = composer.Proxy(int(ready.rsplit(":", 1)[1]))
        j.proxy.RequestHandlerClass = Cut
        j.proxy.ranges = []
        j.proxy.interrupt = False
        j.run(code, directory)
    except Exception:
        j.shot("failed")
        print("Picks", j.device("SELECT topic_id,at,how FROM topic_pick"), j.chat("SELECT topic_id,at,how FROM topic_selected"))
        print("Viewer sequence and timestamp", j.hub("position"), flush=True)
        print("Return notice present", "jevons-updated" in base.shell("cmd", "notification", "list"), flush=True)
        print("Recent update events:", j.device("SELECT line ->> '$.summary' FROM pad_log WHERE line LIKE '%Android update:%' ORDER BY pk DESC LIMIT 10"), flush=True)
        raise
    finally:
        if j.proxy:
            j.proxy.shutdown()
        for process in (j.lab, relay):
            if process:
                process.terminate()
                process.wait()


if __name__ == "__main__":
    main()
