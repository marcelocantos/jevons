# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: the app and the service are upgraded in either order, and rolled back, and the owner loses nothing.

For a change to what the two say to each other (a new sqlpipe). An older checkout's app and lab
backend, and this one's, take turns, always in place over the same app data:

    service-first   old app, new service; new app, new service; new app, old service; old app, old service
    app-first       new app, old service; new app, new service
    together        both new; both old; both new again

The last is for a change after which an old one and a new one cannot talk at all, as when the pad's
two databases became one (docs/sqlpipe-model.md, "Moving from two databases"): name it with --order.

Before every change the owner has a message landed, one written while the device cannot reach the
service, and a draft in the box. After it, all three are where they were, the waiting message has
landed once, the topic picked is still picked, and the draft is sent and lands.

    OLD=/path/to/older/checkout make android-upgrade-lab     (or ios-upgrade-lab)
"""

import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import time
import urllib.error
import urllib.request

import android_composer_journey as android
import android_early_tap as tap
import android_resume_journey as base
import ios_composer_journey as ios

ORDERS = {"service-first": ("service new", "app new", "service old", "app old"), "app-first": ("app new", "service new"),
          "together": ("both new", "both old", "both new")}


TAGS = {1: "hello", 3: "changeset", 8: "ack", 9: "error", 10: "bucket hashes", 11: "need buckets", 12: "row hashes", 13: "diff"}


def messages_of(path, batch):
    """The sqlpipe messages in a request or a reply. At the one sync address each names its sender first."""
    at, sender = 4, 1 if path.startswith("/v1/pipe/sync") else 0
    while at + 5 + sender <= len(batch):
        size = 4 + int.from_bytes(batch[at:at + 4], "little")
        yield batch[at + 4 + sender:at + size]
        at += size


def spoken(path, batch):
    return ", ".join(f"{TAGS.get(m[0], m[0])} {len(m)}" for m in messages_of(path, batch))


class Handler(android.Handler):
    """Notes the app's token and each sync, and turns the app away while the service is replaced."""

    def read_body(self):
        self.sent = super().read_body()
        return self.sent

    def answer(self, status, body, headers=()):
        path = self.about()
        if path.startswith("/v1/pipe/"):
            self.server.said.append((round(time.monotonic(), 1), path, status, self.sent, body))
        self.server.seen.append((round(time.monotonic(), 1), path, len(body), status))
        super().answer(status, body, headers)

    def forward(self):
        self.server.token = self.headers.get("X-Jevons-Pad-Token") or self.server.token
        super().forward()

    do_GET = do_POST = do_PUT = do_DELETE = forward


class Upgrade:
    """What both platforms do, over the composer journey's way of driving each."""

    topic = "Lunch"

    def replace_service(self, version):
        """The other version's lab in this one's place, with the pairing it had.

        The lab keeps its rows in memory, where a real service's are in a file. So its history is
        moved past what the app has seen (move_on), and the app must have been turned away before
        it meets the new one: a history that goes back is a restored backup's case
        (schema_rollback.py moves that one on), and a replica refuses it.
        """
        with urllib.request.urlopen(f"http://127.0.0.1:{self.proxy.upstream}/v1/pad/bundle", timeout=10) as reply:
            made = json.load(reply)
        held, self.proxy.offline, before = self.proxy.offline, ("/v1/",), len(self.proxy.seen)
        self.lab.terminate()  # (which ends the read the old one held for the app, up to 110 seconds)
        self.lab.wait()
        self.until("the app finds the service gone", lambda: any(
            # (Android asks for the service's rows again, iOS whether the service is there. The pad's
            # own rows were turned away before this, so a refusal of those says nothing.)
            not path.startswith(android.OWN_ROWS) and status == 503 for _, path, _, status in self.proxy.seen[before:]))
        home = self.folder / "lab"
        shutil.rmtree(home, ignore_errors=True)
        home.mkdir(mode=0o700)
        kept = home / "bundle-lab.json"
        kept.touch(mode=0o600)
        kept.write_text(json.dumps({"Token": self.proxy.token, "At": int(time.time() * 1000), "Bundle": made}))
        self.lab = subprocess.Popen([self.labs[version], "lab", "--home", str(home), "--addr", "127.0.0.1:0", "--bundle-journey"],
                                    stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
        self.lab.stdin.write("SYNTHLAB\n")
        self.lab.stdin.flush()
        ready = self.lab.stdout.readline()
        assert ready.startswith("READY"), f"the {version} lab did not start: {ready!r}"
        self.proxy.upstream = int(ready.split()[1].rsplit(":", 1)[1])
        self.move_on()
        self.proxy.offline = held

    def move_on(self):
        """Past the changes a master keeps to replay (64) as well: they carry on from other rows."""
        seen = self.last_taken()
        for n in range(seen + 100):
            self.control(f"ask walk Sunday walk | Where shall we start, {n}?")
            deadline = time.monotonic() + 5
            while not (said := self.pull()):
                assert time.monotonic() < deadline, "the lab wrote nothing"
                time.sleep(0.02)
            if said > seen + 65:
                return
        raise AssertionError(f"the lab's history is at {said}, the app's at {seen}")

    def last_taken(self):
        """The last change of the service's that any of the app's databases took in."""
        rows = self.chat("SELECT value FROM _sqlpipe_meta WHERE key = 'seq'") if self.old_replica() else []
        rows += self.device("SELECT value FROM _sqlpipe_meta WHERE key = 'down_seq'")
        return max(int(value) for (value,) in rows)

    def chat(self, sql, *args):
        """The service's rows as the app has them: the database they had to themselves, while there is one."""
        old = self.old_replica()
        return tap.read_rows(old, sql, args) if old else super().chat(sql, *args)

    def pull(self):
        """What a sync takes from the lab: the sequence of the last change in it, or 0."""
        def ask(path):
            request = urllib.request.Request(f"http://127.0.0.1:{self.proxy.upstream}{path}", b"",
                                             {"X-Jevons-Pad-Token": self.proxy.token, "X-Jevons-Replica": "journey"}, method="POST")
            with urllib.request.urlopen(request, timeout=10) as reply:
                return [int.from_bytes(m[1:9], "little") for m in messages_of(path, reply.read()) if m[0] == 3]
        try:
            said = ask("/v1/pipe/sync")
        except urllib.error.HTTPError as none:
            if none.code != 404:
                raise
            said = ask("/v1/pipe/chat")  # (a lab from before the one address)
        return max(said, default=0)

    def change(self, step, n):
        what, version = step.split()
        marks = [("start", time.monotonic())]
        mark = lambda name: marks.append((name, time.monotonic()))
        waiting, draft = f"Waiting {n}", f"Half a thought {n}"
        self.proxy.offline = android.OWN_ROWS
        self.type(waiting)
        self.send()
        self.until("the message is written", lambda: self.messages(waiting))
        self.type(draft)
        mark("write")
        held = self.device("SELECT id, text FROM owner_message ORDER BY pk")
        if what != "app":
            self.replace_service(version)
        if what != "service":
            self.replace_app(self.apps[version])
        mark("replace")
        self.ready()
        self.box_is(draft)
        mark("back")
        assert self.draft() == draft, f"the draft row holds {self.draft()!r}"
        assert self.device("SELECT id, text FROM owner_message ORDER BY pk") == held, "the messages written before the change are not as they were"
        assert self.device("SELECT topic_id FROM topic_pick") == [("picnic",)], "the topic picked is not the one picked before"
        self.proxy.offline = ()
        self.until("the waiting message lands", lambda: self.landed(waiting))
        mark("land")
        self.send()
        self.until("the draft, sent after the change, lands", lambda: self.messages(draft) and self.landed(draft))
        self.box_is("")
        said = lambda: [text for (text,) in self.chat("SELECT text FROM message WHERE sender = 'owner'")]
        for text in (waiting, draft):
            self.until(f"{text!r} is in the conversation", lambda: text in said())
            assert said().count(text) == 1, f"{text!r} is in the conversation {said().count(text)} times"
        faults = [line for (line,) in self.device("SELECT line FROM pad_log WHERE line LIKE '%chat replica%'")]
        assert not faults, f"the app could not take what the service sent: {faults[:2]}"
        mark("send again")
        took = ", ".join(f"{name} {at - was:.0f}" for (_, was), (name, at) in zip(marks, marks[1:]))
        self.say(f"{step}: draft, waiting message, topic and history kept; both messages landed once; seconds: {took}")

    def diagnose(self):
        for what, ask in (("chat sequence", lambda: self.chat("SELECT key, value FROM _sqlpipe_meta")),
                          ("landings", lambda: self.chat("SELECT owner_message, t3_message_id, problem FROM landing")),
                          ("messages", lambda: self.device("SELECT id, text FROM owner_message")),
                          ("conversation", lambda: self.chat("SELECT sender, text FROM message ORDER BY position")[-6:])):
            try:
                print(what, ask(), flush=True)
            except Exception as unread:
                print(what, "unread:", unread, flush=True)
        for at, path, status, sent, got in self.proxy.said[-24:] if self.proxy else ():
            print(f"{at} {path} {status}: [{spoken(path, sent)}] -> [{spoken(path, got)}]", flush=True)
        if self.args.keep:  # (what both sides held and said, to be replayed)
            shutil.copytree(self.folder, self.args.keep, dirs_exist_ok=True)
            Path(self.args.keep, "said.json").write_text(json.dumps(
                [(at, path, status, sent.hex(), got.hex()) for at, path, status, sent, got in self.proxy.said]))

    def journey(self, order):
        self.type("Before")
        self.send()
        self.until("it lands", lambda: self.messages("Before") and self.landed("Before"))
        self.pick()
        self.until("the topic is picked", lambda: self.device("SELECT topic_id FROM topic_pick") == [("picnic",)])
        self.say(f"{order}: old app and old service, one message landed, a topic picked")
        for n, step in enumerate(ORDERS[order], 1):
            self.change(step, n)

    def begin(self):
        code = self.serve()
        self.proxy.RequestHandlerClass, self.proxy.token = Handler, ""
        self.proxy.seen, self.proxy.said = [], []
        return code


class Android(Upgrade, android.Journey):
    def old_replica(self):
        path = tap.pull_db(base, "files/jevons-replica/chat.db", self.folder / "old")
        return path if path.exists() else None

    def replace_app(self, apk):
        base.adb("install", "-r", "-d", str(apk), timeout=180)
        base.shell("am", "start", "-n", base.ACTIVITY)

    def pick(self):
        self.tap(base.wait_for(self.topic, lambda nodes: base.with_text(nodes, self.topic)))

    def run(self):
        for order in self.orders:
            self.args.lab, self.thread = self.labs["old"], "mac-lab"
            base.shell("am", "force-stop", base.PACKAGE, check=False)
            base.adb("uninstall", base.PACKAGE, check=False)
            base.adb("install", str(self.apps["old"]), timeout=180)
            base.shell("input", "keyevent", "KEYCODE_WAKEUP")
            base.shell("wm", "dismiss-keyguard")
            code = self.begin()
            base.clear_for_pairing()
            base.adb("reverse", f"tcp:{self.args.port}", f"tcp:{self.proxy.server_port}")
            base.shell("am", "start", "-n", base.ACTIVITY, "--es", base.PAIRING_EXTRA, code)
            self.ready()
            self.until("the token is kept", self.paired, timeout=15)
            self.journey(order)

    def close(self):
        if self.lab is not None and self.lab.poll() is None:
            self.lab.terminate()
            self.lab.wait()


class Ios(Upgrade, ios.Journey):
    def old_replica(self):
        path = self.copy("jevons-chat.db")
        return path if path.exists() else None

    def replace_app(self, app):
        self.simctl("terminate", self.udid, ios.APP, check=False)
        self.simctl("install", self.udid, str(app))
        self.launch()

    def pick(self):
        self.tap(self.until(self.topic, lambda: next((e for e in self.elements() if any(w.startswith(self.topic) for w in self.words(e))), None)))

    def run(self):
        self.args.app = str(self.apps["old"])
        self.boot()
        for order in self.orders:
            self.args.lab = self.labs["old"]
            self.simctl("uninstall", self.udid, ios.APP)
            self.simctl("install", self.udid, str(self.apps["old"]))
            self.launch(self.begin())
            self.ready()
            self.journey(order)


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("platform", choices=("android", "ios"))
    parser.add_argument("--old", required=True, type=Path, help="the older checkout, its lab and app built")
    parser.add_argument("--port", type=int, default=17473, help="android: the port both APKs were built to reach")
    parser.add_argument("--order", choices=ORDERS, action="append")
    parser.add_argument("--device", default="iPhone 17")
    parser.add_argument("--mobilecli", default=os.environ.get("MOBILECLI", "npx --yes mobilecli"))
    parser.add_argument("--shots", default="")
    parser.add_argument("--keep", default="", help="a folder for the databases and the exchanges of a run that fails")
    args = parser.parse_args()
    if args.platform == "android":
        base.adb_serial = os.environ["ANDROID_SERIAL"]
        if not base.adb_serial.startswith("emulator-"):
            raise SystemExit("Refusing to drive a device that is not an emulator")
    built = "android/app/build-lab/outputs/apk/debug/app-debug.apk" if args.platform == "android" \
        else "build/apple/simlab/Build/Products/Debug-iphonesimulator/Jevons.app"
    folder = Path(tempfile.mkdtemp(prefix="jevons-upgrade-journey-"))
    journey = (Android if args.platform == "android" else Ios)(args, folder)
    roots = {"old": args.old.resolve(), "new": base.ROOT}
    journey.apps = {name: root / built for name, root in roots.items()}
    journey.labs = {name: str(root / "bin/jevons") for name, root in roots.items()}
    journey.orders = args.order or list(ORDERS)
    try:
        journey.run()
    except (Exception, SystemExit):
        journey.diagnose()
        raise
    finally:
        journey.close()
        shutil.rmtree(folder, ignore_errors=True)
    print(f"Upgrade journey passed in {time.monotonic() - journey.started:.0f} s", flush=True)


if __name__ == "__main__":
    main()
