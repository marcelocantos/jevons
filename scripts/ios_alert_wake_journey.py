# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: an alert wake on iOS carries only the fixed line and a ref, and opening it opens its topic
(docs/design/wake.md).

On a simulator of its own, made and deleted here, with no sound. The app pairs with a lab backend and is
allowed to notify. The owner is on another topic and Jevons is in the background when a topic asks. The
push Apple would deliver is handed to the simulator (simctl push): the fixed line and an opaque ref,
nothing else. The owner opens it from Notification Center: the app reads the ref's words from the lab
with the pad's token (AlertWake, the code the notification extension runs) and opens that topic, written
as the shared selection.

simctl push gives the payload to SpringBoard as a local request, so the service extension itself never
runs in a simulator: its own wrapper (NotificationService.swift: the keychain group, the time limit, the
rewrite) is exercised only by a real push to a device (docs/design/wake.md, "Alert wakes").

The extension's service address is baked at build time, so the lab listens on the port the build names
(--port, the JEVONS_ORIGIN the app was built with). Run:
    make ios-alert-wake-lab
"""

import argparse
import json
import os
import secrets
import shutil
import string
import subprocess
import tempfile
import time
import urllib.request
from pathlib import Path

import android_early_tap as tap

APP = "com.canticode.jevons.simlab"
FIXED = "Jevons needs you"


def run(*args, check=True, env=None, timeout=240):
    out = subprocess.run(args, capture_output=True, text=True, timeout=timeout, env=env)
    if check and out.returncode != 0:
        raise SystemExit(" ".join(map(str, args)) + " failed: " + (out.stderr or out.stdout).strip()[-2000:])
    return out


class Journey:
    def __init__(self, args, folder):
        self.args, self.folder = args, folder
        self.lab = self.udid = None
        self.base = f"http://127.0.0.1:{args.port}"

    def say(self, what):
        print(f"ok  {what}", flush=True)

    def simctl(self, *args, **kw):
        return run("xcrun", "simctl", *args, **kw)

    def cli(self, *args, check=True, timeout=90):
        return run(*self.args.mobilecli.split(), *args, "--device", self.udid, check=check, timeout=timeout).stdout

    def boot(self):
        runtimes = [r for r in json.loads(self.simctl("list", "runtimes", "-j").stdout)["runtimes"]
                    if r.get("isAvailable", True) and r["name"].startswith("iOS")]
        assert runtimes, "no iOS simulator runtime"
        runtime = runtimes[-1]
        kinds = [t for t in runtime.get("supportedDeviceTypes", []) if t["name"].startswith(self.args.device)]
        assert kinds, f"no {self.args.device} simulator for {runtime['name']}"
        kind, runtime = kinds[-1]["identifier"], runtime["identifier"]
        self.udid = self.simctl("create", "jevons-alert-wake", kind, runtime).stdout.strip()
        self.simctl("boot", self.udid)
        self.simctl("bootstatus", self.udid, "-b", timeout=600)
        self.simctl("install", self.udid, self.args.app)
        self.cli("agent", "install", timeout=300)
        self.cli("dump", "ui", timeout=300)  # (the first starts the agent, which is slow on a new simulator)
        self.say("a private simulator is up")

    def launch(self, env):
        """A new simulator on a loaded host can refuse every launch, Settings included ("did not return
        a process handle"), until it is restarted: try for a minute, restart it once, try again."""
        for attempt in range(24):
            if self.simctl("launch", self.udid, APP, env=env, check=False).returncode == 0:
                return
            if attempt == 11:
                self.simctl("shutdown", self.udid)
                self.simctl("boot", self.udid)
                self.simctl("bootstatus", self.udid, "-b", timeout=600)
            time.sleep(5)
        self.simctl("launch", self.udid, APP, env=env)

    def serve(self):
        code = "".join(secrets.choice(string.ascii_uppercase) for _ in range(8))
        (self.folder / "lab").mkdir()
        self.lab = subprocess.Popen([self.args.lab, "lab", "--home", str(self.folder / "lab"), "--addr", f"127.0.0.1:{self.args.port}"],
                                    stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
        self.lab.stdin.write(code + "\n")
        self.lab.stdin.flush()
        ready = self.lab.stdout.readline()
        assert ready.startswith("READY"), f"lab backend did not start: {ready}"
        return code

    def control(self, line):
        self.lab.stdin.write(line + "\n")
        self.lab.stdin.flush()

    def get(self, path):
        with urllib.request.urlopen(self.base + path, timeout=10) as reply:
            return json.loads(reply.read())

    def elements(self):
        answer = json.loads(self.cli("dump", "ui"))
        out = []

        def walk(value):
            if isinstance(value, dict):
                if "type" in value and ("rect" in value or "coordinates" in value):
                    out.append(value)
                for child in value.values():
                    walk(child)
            elif isinstance(value, list):
                for child in value:
                    walk(child)
        walk(answer)
        return out

    @staticmethod
    def words(element):
        return [str(element[k]) for k in ("text", "label", "name", "value") if element.get(k)]

    def find(self, text):
        return next((e for e in self.elements() if any(text in w for w in self.words(e))), None)

    def smallest(self, text):
        """The innermost element showing text: the notification itself, not the list around it."""
        found = [e for e in self.elements() if any(text in w for w in self.words(e))]
        area = lambda e: (lambda r: r["width"] * r["height"])(e.get("rect") or e["coordinates"])
        return min(found, key=area) if found else None

    def running(self):
        """The app's launchd line in the simulator, or None when it is not running."""
        listing = self.simctl("spawn", self.udid, "launchctl", "list", check=False).stdout
        return next((line for line in listing.splitlines() if APP in line), None)

    def screen(self):
        """The screen's size in points: the extent of everything on it."""
        rects = [e.get("rect") or e["coordinates"] for e in self.elements()]
        return (int(max(r["x"] + r["width"] for r in rects)), int(max(r["y"] + r["height"] for r in rects)))

    def tap(self, element):
        rect = element.get("rect") or element["coordinates"]
        self.cli("io", "tap", f"{int(rect['x'] + rect['width'] / 2)},{int(rect['y'] + rect['height'] / 2)}")

    def until(self, what, holds, timeout=180):
        deadline = time.monotonic() + timeout
        while True:
            value = holds()
            if value:
                return value
            assert time.monotonic() < deadline, f"{what}: not within {timeout} s; on screen: {[w for e in self.elements() for w in self.words(e)]}"
            time.sleep(0.5)

    def shot(self, name):
        if self.args.shots:
            self.simctl("io", self.udid, "screenshot", str(Path(self.args.shots, f"ios-alert-wake-{name}.png")))

    def push(self, ref):
        payload = self.folder / "push.json"
        # Exactly what the service sends through Apple (wake_provider.go apnsRequest).
        payload.write_text(json.dumps({"aps": {"alert": {"body": FIXED}, "mutable-content": 1}, "ref": ref}))
        self.simctl("push", self.udid, APP, str(payload))

    def selection(self):
        home = Path(self.simctl("get_app_container", self.udid, APP, "data").stdout.strip())
        into = self.folder / "jevons-device.db"
        for suffix in ("", "-wal"):
            source = home / "Library/Application Support" / ("jevons-device.db" + suffix)
            copy = Path(str(into) + suffix)
            copy.unlink(missing_ok=True)
            if source.exists():
                shutil.copyfile(source, copy)
        rows = tap.read_rows(into, "SELECT topic_id FROM topic_selected WHERE pk = 1", ())
        return rows[0][0] if rows else None

    def journey(self):
        self.boot()
        code = self.serve()
        env = {**os.environ, "SIMCTL_CHILD_LAB_PORT": str(self.args.port), "SIMCTL_CHILD_JEVONS_PAIRING_CODE": code}
        self.launch(env)
        self.until("the app pairs", lambda: self.get("/lab/bundle-state").get("paired"))
        self.say("the app paired with the lab")

        # A question the owner is not looking at makes the bundle ask for notifications (the first
        # one opens on screen); the owner allows them.
        # (Either ask may be the one that raises the prompt, depending on what is on screen first.)
        self.control("ask walk Sunday walk | Where shall we start?")
        self.control("ask tea Tea | Green or black?")
        # (A UI dump takes most of a minute on a loaded host: the prompt is up long before.)
        try:
            allow = self.until("the system asks to allow notifications",
                               lambda: next((e for e in self.elements() if self.words(e)[:1] == ["Allow"]), None), timeout=600)
        except AssertionError:
            print("authorization log:\n" + self.simctl(
                "spawn", self.udid, "log", "show", "--style", "compact", "--last", "15m", "--predicate",
                f'eventMessage CONTAINS "{APP}" AND (eventMessage CONTAINS[c] "authorization" OR eventMessage CONTAINS "alert")',
                check=False).stdout[-6000:], flush=True)
            raise
        self.tap(allow)
        self.say("notifications allowed")

        # The owner is looking at another topic, and Jevons goes to the background.
        self.tap(self.until("the Tea topic", lambda: next((e for e in self.elements() if self.words(e)[:1] == ["Tea: Waiting for you"]), None)))
        self.until("the owner is on Tea", lambda: self.selection() == "tea")
        self.cli("io", "button", "HOME")
        self.control("ask walk Sunday walk | Beach or park?")
        ref = self.get("/lab/alert-ref?topic=walk")["ref"]
        assert len(ref) == 32 and "walk" not in ref, ref

        # simctl push hands the payload to SpringBoard as a local request: the service extension
        # never runs in the simulator (no JevonsNotify process starts), so the banner keeps the
        # fixed line. That is also what the owner sees when the extension cannot read the words.
        self.push(ref)
        time.sleep(10)  # past the banner, which fades long before a dump returns: read the list
        size = self.screen()
        self.cli("io", "swipe", f"{size[0] // 2},2,{size[0] // 2},{size[1] * 2 // 3}")
        banner = self.until("the fixed line shows", lambda: self.smallest(FIXED), timeout=300)
        self.shot("fixed")
        self.say("the alert push shows the fixed line, with no words of the ask in it")

        # Opening it: the app reads the ref's words over the paired path (AlertWake, the same code
        # the extension runs) and opens that topic, as shared state.
        print("app process before the tap:", self.running(), flush=True)
        self.tap(banner)
        try:
            # On the cover sheet a first tap may only open the app's stack: tap the notification again
            # while it is still there.
            def opened():
                if self.selection() == "walk":
                    return True
                again = self.smallest(FIXED)
                if again is not None:
                    self.tap(again)
                return False
            self.until("the app opens on the topic", opened, timeout=300)
        except AssertionError:
            print("app process after the tap:", self.running(), flush=True)
            print("app lifecycle:\n" + self.simctl(
                "spawn", self.udid, "log", "show", "--style", "compact", "--last", "8m", "--predicate",
                f'process == "runningboardd" AND eventMessage CONTAINS "{APP}" AND (eventMessage CONTAINS[c] "exit" '
                f'OR eventMessage CONTAINS[c] "termin" OR eventMessage CONTAINS[c] "launch")', check=False).stdout[-8000:], flush=True)
            raise
        self.say("opening the alert read its ref and selected topic 'walk' in the chat replica")

    def close(self):
        if self.lab is not None:
            self.lab.terminate()
            self.lab.wait()
        if self.udid:
            self.simctl("shutdown", self.udid, check=False)
            self.simctl("delete", self.udid, check=False)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--app", required=True)
    parser.add_argument("--lab", default=str(Path(__file__).resolve().parents[1] / "bin/jevons"))
    parser.add_argument("--port", type=int, default=58731, help="the port the app's JEVONS_ORIGIN names")
    parser.add_argument("--device", default="iPad mini")
    parser.add_argument("--mobilecli", default=os.environ.get("MOBILECLI", "npx --yes mobilecli"))
    parser.add_argument("--shots", default="")
    args = parser.parse_args()
    baked = json.loads(run("plutil", "-convert", "json", "-o", "-",
                           str(Path(args.app, "PlugIns/JevonsNotify.appex/Info.plist"))).stdout)["JevonsOrigin"]
    assert baked == f"http://127.0.0.1:{args.port}", f"the extension is built for {baked}, not the lab's port {args.port}"
    with tempfile.TemporaryDirectory(prefix="alert-wake-") as folder:
        j = Journey(args, Path(folder))
        try:
            j.journey()
        finally:
            j.close()
    print("pass", flush=True)


if __name__ == "__main__":
    main()
