# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: an owner's settings through the upgrade to watched rows (docs/design/local-config.md).

The upgrade reaches a device as it does the owner's: the service first, whose bundle the installed
app then runs, and the app after it. An older checkout's app and lab, and this one's, take those
turns in place over the same app data.

    old app, old service   the owner turns Left-handed on in Settings
    old app, new service   every setting row is as it was (name, value and time); the new bundle
                           lists the settings (setting_known) and keeps its watches itself
    new app, new service   every setting row is as it was; the watches are kept by the host
                           (sqlpipe); Left-handed turned off in Settings is the row at once

    OLD=/path/to/older/checkout make android-settings-upgrade-lab
"""

import argparse
import os
from pathlib import Path
import shutil
import tempfile
import time

import android_resume_journey as base
import upgrade_journey as up

APK = "android/app/build-lab/outputs/apk/debug/app-debug.apk"
ROWS = "SELECT name, value, at FROM setting ORDER BY name"


def named(found, wanted):
    return next((n for n in found if wanted in (n.get("text"), n.get("content-desc"))), None)


class Settings(up.Android):
    gone = "/v1/pipe/"

    def left_handed(self, want):
        """The owner's own way: Settings, Layout, the switch, Done."""
        self.tap(base.wait_for("the Settings button", lambda f: named(f, "Settings")))
        self.tap(base.wait_for("Layout in Settings", lambda f: named(f, "Layout")))
        base.wait_for("the Left-handed switch", lambda f: named(f, "Left-handed"))
        switch = base.wait_for("a switch", lambda f: next((n for n in f if n.get("checkable") == "true"), None))
        assert (switch.get("checked") == "true") != want, f"Left-handed is already {want}"
        asked = time.monotonic()
        self.tap(switch)
        value = "true" if want else "false"
        self.until(f"the left_handed row is {value}", lambda: self.device("SELECT 1 FROM setting WHERE name = 'left_handed' AND value = ?", value))
        took = time.monotonic() - asked
        self.until("the switch shows it", lambda: next((n for n in base.nodes() if n.get("checkable") == "true" and (n.get("checked") == "true") == want), None))
        self.tap(base.wait_for("Done", lambda f: named(f, "Done")))
        self.ready()
        return took

    def said(self, words):
        return self.device("SELECT 1 FROM pad_log WHERE line LIKE ?", f"%{words}%")

    def unchanged(self, before, step):
        now = self.device(ROWS)
        kept = [row for row in now if row[0] in {name for name, _, _ in before}]
        assert kept == before, f"{step}: the settings were {before} and are {kept}"
        faults = self.device("SELECT line FROM pad_log WHERE line LIKE '%client.error%' AND (line LIKE '%setting%' OR line LIKE '%watch%')")
        assert not faults, f"{step}: {faults[:2]}"

    def journey(self, order):
        self.left_handed(True)
        before = self.device(ROWS)
        assert ("left_handed", "true") in [(name, value) for name, value, _ in before], before
        assert not self.device("SELECT 1 FROM sqlite_master WHERE name = 'setting_known'"), "the older build already lists its settings: this is not an upgrade"
        self.say(f"old app and old service: Left-handed turned on in Settings; {len(before)} setting rows")

        self.replace_service("new")
        # The lab in the old one's place still serves the bundle the old one did; the new
        # service's own bundle is then published, as an installed service publishes its own.
        self.swap({p.stem: p.read_text() for p in (base.ROOT / "internal/padmod/bundle").glob("*.luau")})
        self.until("the new bundle lists the settings", lambda: len(self.device("SELECT 1 FROM setting_known")) >= 15, timeout=90)
        self.until("the bundle says it keeps the watches", lambda: self.said("kept by the bundle"), timeout=30)
        self.unchanged(before, "old app, new service")
        scopes = sorted(set(scope for (scope,) in self.device("SELECT scope FROM setting_known")))
        assert scopes == ["device", "global"], scopes
        listed = self.device("SELECT name, scope, fallback, at FROM setting_known ORDER BY name")
        self.say(f"old app, new service: all {len(before)} setting rows as they were; {len(listed)} settings listed; watches kept by the bundle")

        self.replace_app(self.apps["new"])
        self.ready()
        self.until("the host keeps the watches", lambda: self.said("kept by the host"), timeout=60)
        self.unchanged(before, "new app, new service")
        assert self.device("SELECT name, scope, fallback, at FROM setting_known ORDER BY name") == listed, "the list was written again with nothing new in it"
        self.say(f"new app, new service: all {len(before)} setting rows as they were; watches kept by the host (sqlpipe)")

        took = self.left_handed(False)
        after = self.device(ROWS)
        assert [(n, v) for n, v, _ in after if n != "left_handed"] == [(n, v) for n, v, _ in before if n != "left_handed"], (before, after)
        self.restart()
        self.ready()
        assert self.device("SELECT value FROM setting WHERE name = 'left_handed'") == [("false",)], "the change did not outlast a restart"
        self.say(f"new app: Left-handed turned off in Settings was its row within {took:.1f} s (most of it the journey's own read of the database), and outlasts a restart")


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--old", required=True, type=Path, help="the older checkout, its lab and app built")
    parser.add_argument("--port", type=int, default=17497, help="the port both APKs were built to reach")
    parser.add_argument("--shots", default="")
    parser.add_argument("--keep", default="")
    args = parser.parse_args()
    base.adb_serial = os.environ["ANDROID_SERIAL"]
    if not base.adb_serial.startswith("emulator-"):
        raise SystemExit("Refusing to drive a device that is not an emulator")
    folder = Path(tempfile.mkdtemp(prefix="jevons-settings-upgrade-"))
    journey = Settings(args, folder)
    roots = {"old": args.old.resolve(), "new": base.ROOT}
    journey.apps = {name: root / APK for name, root in roots.items()}
    journey.labs = {name: str(root / "bin/jevons") for name, root in roots.items()}
    journey.orders = ["settings"]
    try:
        journey.run()
    except (AssertionError, SystemExit):
        journey.diagnose()
        raise
    finally:
        journey.close()
        shutil.rmtree(folder, ignore_errors=True)
    print(f"Settings upgrade journey passed in {time.monotonic() - journey.started:.0f} s", flush=True)


if __name__ == "__main__":
    main()
