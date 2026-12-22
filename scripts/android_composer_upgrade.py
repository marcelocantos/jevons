# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""In-place upgrade from the last one-draft Android build. Run make android-composer-upgrade-lab.

Use the APK's own modules on both sides. One isolated lab stands in for the
conversation throughout, retaining its actual transcript and landing rows.
Its thread control lets the published app visit two conversations. The old
lab lacked this control and starting an empty lab would lose every landing.
"""

import argparse
import json
import os
from pathlib import Path
import subprocess
import tempfile
import zipfile

import android_composer_journey as composer
import android_resume_journey as base

PUBLISHED = "33321ef7d6116959b8731aa66b4c8ded89b82db7"
BUNDLE = "5deba2fd2efe69714e9e62af3112e348590dffbb89d4b64b9be19ee29b334ff2"
APK = "android/app/build-lab/outputs/apk/debug/app-debug.apk"
EAST, WEST = "mac-lab", "west-lab"
FIRST, SECOND = "East note", "West note"
SENT, OFFLINE, AFTER = "Before", "Offline", "After"
PORT = 17469


def old_apk(folder):
    """Build the actual earlier host, with its pinned native dependencies."""
    archive = subprocess.check_output(["git", "archive", PUBLISHED, "android", "internal/padmod/bundle", "ios/Jevons/Pad/PadSQL.h"])
    subprocess.run(["tar", "-xf", "-", "-C", folder], input=archive, check=True)
    for repo in ("luau-lang/luau", "marcelocantos/sqlpipe"):
        path = "vendor/github.com/" + repo
        pin = subprocess.check_output(["git", "rev-parse", PUBLISHED + ":" + path])
        assert subprocess.check_output(["git", "-C", path, "rev-parse", "HEAD"]) == pin, path
        (folder / path).parent.mkdir(parents=True, exist_ok=True)
        (folder / path).symlink_to(base.ROOT / path)
    subprocess.run(["make", "-C", folder / "android", "lab", f"LAB_ORIGIN=http://127.0.0.1:{PORT}"], check=True)
    return folder / APK


def modules(apk):
    with zipfile.ZipFile(apk) as package:
        return {Path(p).stem: package.read(p).decode() for p in package.namelist()
                if p.startswith("assets/") and p.endswith(".luau")}


def session_present():
    # Report only the presence of the old saved UI, never the values in the file.
    prefs = base.shell("run-as", base.PACKAGE, "cat", "shared_prefs/jevons_secure.xml")
    assert "<map" in prefs and 'name="pad-token"' in prefs
    return 'name="session"' in prefs


class Upgrade(composer.Journey):
    def box_is(self, text):
        held = ("", "Message") if text == "" else (text,)
        return self.until(f"the composer holds {text!r}", lambda: (box := self.box()) is not None and box.get("text") in held)

    def running(self, wanted):
        return self.device("SELECT value ->> '$.hash' FROM pad_state WHERE key = 'running_bundle'") == [(wanted,)]

    def conversation(self, thread):
        self.control("thread " + thread)
        self.until("the conversation changes to " + thread, lambda: self.chat(
            "SELECT value ->> '$.thread_id' FROM conversation") == [(thread,)])

    def old_words(self, thread, words):
        self.tap(self.ready())
        self.until("a focused composer", lambda: (box := self.box()) is not None and box.get("focused") == "true")
        for i, word in enumerate(words.split()):
            base.shell("input", "text", ("%s" if i else "") + word)
        self.box_is(words)
        self.until("the old draft row", lambda: self.device("SELECT thread_id, text FROM draft") == [(thread, words)])

    def receipt(self, text):
        # owner_message belongs to the device, landing to the chat replica.
        ids = self.messages(text)
        assert len(ids) <= 1, (text, ids)
        if not ids:
            return None
        rows = self.chat("SELECT t3_message_id, landed_at, refused FROM landing WHERE owner_message = ?", ids[0][0])
        if not rows:
            return None
        assert len(rows) == 1 and not rows[0][2], rows
        return rows[0] if rows[0][0] else None

    def transcript(self):
        page = json.loads(self.chat("SELECT value FROM conversation")[0][0])
        assert page["thread_id"] == EAST
        return [(m["text"], m["message_id"]) for m in page["messages"] if m["from"] == "owner"]

    def run(self):
        old = self.args.old_apk or old_apk(self.folder)
        code = self.serve()
        assert composer.publish(self, modules(old)) == BUNDLE
        base.adb("install", "-r", str(old), timeout=180)
        base.pair(PORT, self.proxy.server_port, code)
        self.until("the published bundle is running", lambda: self.running(BUNDLE))
        self.until("the initial conversation", lambda: self.chat(
            "SELECT value ->> '$.thread_id' FROM conversation") == [(EAST,)])
        # Begin from a paired cold start, with the first replica already present.
        self.restart()
        self.say("paired on " + BUNDLE)
        self.old_words(EAST, SENT)
        self.send()
        original = self.until("the first message lands", lambda: self.receipt(SENT))
        self.until("one actual send", lambda: self.transcript().count((SENT, original[0])) == 1)
        self.say("first landing matches the original transcript")

        # Hold only outbound device replication. The lab can still change
        # the conversation and publish the upgrade through the chat replica.
        self.proxy.offline = ("/v1/pipe/device",)
        self.old_words(EAST, OFFLINE)
        self.send()
        self.until("the offline message is written", lambda: self.messages(OFFLINE))
        self.old_words(EAST, FIRST)
        base.home()
        self.until("the old host saved the first composer", session_present)
        self.restart()
        self.box_is(FIRST)
        self.say("one landed, one offline, first draft saved on Home and restored")

        # The old bundle can only keep one live draft. Do not background
        # again: the saved UI is now the only copy of the first draft.
        self.conversation(WEST)
        self.box_is("")
        self.tap(base.wait_for("Lunch", lambda nodes: base.with_text(nodes, "Lunch")))
        self.until("Lunch is selected locally", lambda: self.device("SELECT topic_id FROM topic_pick") == [("picnic",)], timeout=10)
        self.old_words(WEST, SECOND)
        base.shell("am", "force-stop", base.PACKAGE)
        assert session_present() and self.running(BUNDLE)
        assert self.device("SELECT thread_id, text FROM draft") == [(WEST, SECOND)]
        assert self.device("SELECT topic_id FROM topic_pick") == [("picnic",)]
        assert self.receipt(SENT) == original and not self.receipt(OFFLINE)
        before = self.device("SELECT id, text FROM owner_message ORDER BY pk")
        assert [text for _, text in before] == [SENT, OFFLINE]
        self.say("saved East, live West, Lunch selected, one original landing and one unlanded row")

        wanted = composer.publish(self, modules(self.args.apk))
        base.adb("install", "-r", self.args.apk, timeout=180)
        base.shell("am", "start", "-n", base.ACTIVITY)
        self.until("the new bundle runs", lambda: self.running(wanted))
        self.until("the old saved UI was retired", lambda: not session_present())
        self.ready()
        drafts = self.device("SELECT thread_id, text FROM thread_draft ORDER BY thread_id")
        assert drafts == [(EAST, FIRST), (WEST, SECOND)], f"after upgrade: {drafts}"
        self.box_is(SECOND)
        assert self.device("SELECT id, text FROM owner_message ORDER BY pk") == before
        assert self.device("SELECT topic_id FROM topic_pick") == [("picnic",)]
        self.say("upgraded in place to " + wanted + ", both drafts in rows and saved UI gone")

        self.conversation(EAST)
        self.box_is(FIRST)
        self.proxy.offline = ()
        offline = self.until("offline message lands", lambda: self.receipt(OFFLINE))
        self.until("the topic is shared", lambda: self.chat("SELECT topic_id FROM topic_selected") == [("picnic",)])
        self.say("the first draft is back in its own composer, the offline send landed and Lunch is selected")
        # Send the new message in a clean composer, keeping both drafts.
        self.conversation("empty-lab")
        self.box_is("")
        self.thread = "empty-lab"
        self.type(AFTER)
        self.send()
        new = self.until("the new send lands", lambda: self.receipt(AFTER))
        self.until("one new message", lambda: self.shown(AFTER) == 1)
        self.conversation(EAST)
        self.box_is(FIRST)
        self.restart()
        self.box_is(FIRST)
        assert self.receipt(SENT) == original and self.receipt(OFFLINE) == offline and self.receipt(AFTER) == new
        assert self.device("SELECT id, text FROM owner_message ORDER BY pk") == before + [(self.messages(AFTER)[0][0], AFTER)]
        assert self.chat("SELECT count(*) FROM landing") == [(3,)]
        assert [(text, mid) for text, mid in self.transcript() if text in (SENT, OFFLINE)] == [(SENT, original[0]), (OFFLINE, offline[0])]
        assert self.draft(WEST) == SECOND and self.paired()
        self.say("three stable landings, no replay, both drafts still present after restart")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--old-apk", type=Path)
    parser.add_argument("--apk", default=APK)
    parser.add_argument("--lab", default=str(base.ROOT / "bin" / "jevons"))
    args = parser.parse_args()
    base.adb_serial = os.environ["ANDROID_SERIAL"]
    if not base.adb_serial.startswith("emulator-") or not os.environ.get("JEVONS_EMULATOR_DIR"):
        raise SystemExit("requires a private lab emulator")
    with tempfile.TemporaryDirectory(dir=os.environ["JEVONS_EMULATOR_DIR"]) as folder:
        run = Upgrade(args, Path(folder))
        try:
            run.run()
        finally:
            if run.proxy:
                run.proxy.shutdown()
                run.proxy.server_close()
            if run.lab:
                run.lab.terminate()
                run.lab.wait()


if __name__ == "__main__":
    main()
