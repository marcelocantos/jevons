# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""cv -d -wait apk-confirm-lab. Android asks the owner to confirm the pad's self-update
(the first build is installed with update ownership, which makes it ask). Swiping to
another app dismisses that confirmation. Android reports it as an abort, and the pad
must not treat it as a refusal: it offers the update again, in front of the owner, the
next time Jevons is opened, with nothing about a cancelled update shown meanwhile.
Private emulator, disposable home. No live publish or Spyder order.
"""
import time

import android_update_journey as update
import install_pad
from android_send_journey import find_text

base = update.base
ASKED, AGAIN, DISMISSED = "asking Android to confirm", "asking Android to confirm again", "confirmation dismissed"


class Proxy(update.Cut):
    # A second offer checks the cached download with a HEAD before it stages it again.
    do_HEAD = update.composer.Handler.forward


class Journey(update.Journey):
    def installer(self, nodes):
        # The installer's own window: its Cancel button is on screen with the action.
        if find_text(nodes, "Cancel") is None:
            return None
        # This installer words it "Update anyway" over an app another source installed.
        for label in ("Update anyway", "Update", "Install"):
            found = find_text(nodes, label)
            if found is not None:
                return found
        return None

    def dialog(self, timeout=40):
        return base.wait_for("Android's confirmation", self.installer, timeout)

    def count(self, why):
        return self.device("SELECT count(*) FROM pad_log WHERE source='event' AND line LIKE ?",
                           "%Android update: " + why + "%")[0][0]

    def run(self, code, directory):
        old = install_pad.apk_version(update.FIRST, base.PACKAGE)
        new = install_pad.apk_version(update.SECOND, base.PACKAGE)
        assert old < new
        out = base.adb("install", "--no-incremental", "--update-ownership", str(update.FIRST), timeout=180)
        assert "Success" in out, out
        base.pair(update.PORT, self.proxy.server_port, code)
        self.ready()
        self.until("running APK", lambda: self.running(old))
        base.shell("appops", "set", base.PACKAGE, "REQUEST_INSTALL_PACKAGES", "allow")
        rev = install_pad.subprocess.check_output(["git", "rev-parse", "--short=9", "HEAD"], text=True).strip()
        install_pad.publish_both(directory, self.folder / "spyder", update.SECOND, rev, new)

        # In front of the owner: the confirmation opens by itself.
        self.until("asked in front", lambda: self.logged(ASKED), 90)
        self.dialog()
        self.shot("asked")
        assert self.running(old)

        # The owner switches apps. The confirmation is left behind, still pending, and nothing is
        # opened over whatever the owner went to.
        base.shell("input", "keyevent", "KEYCODE_HOME")
        asked = self.count(ASKED)
        time.sleep(15)
        assert self.count(ASKED) == asked, "the confirmation was opened while Jevons was behind"
        assert not base.in_app()
        assert "Jevons couldn" not in self.shade()
        assert self.running(old)

        # Back in Jevons, the confirmation is in front again without a tap on anything.
        base.shell("am", "start", "-n", base.ACTIVITY)
        self.until("asked again on return", lambda: self.count(AGAIN) > 0, 30)
        self.dialog()
        self.shot("asked-again")
        self.say("confirmation left behind by an app switch came back when Jevons did")

        # Back from inside the confirmation is an abort to Android. It is not a refusal either:
        # nothing says the update was cancelled, and it is offered again after a wait.
        base.shell("input", "keyevent", "KEYCODE_BACK")
        self.until("dismissal noticed", lambda: self.logged(DISMISSED), 30)
        assert "Jevons couldn" not in self.shade()
        assert self.running(old)
        waiting = self.count(ASKED)
        time.sleep(20)
        assert self.count(ASKED) == waiting, "a dismissal in front was offered again at once"
        assert self.logged("confirmation dismissed; offering again in 120 s")
        self.say("a dismissal in front waits before it is offered again")

        # Still in front, it does come again once the wait is over, and the owner approves it.
        self.until("offered again after the wait", lambda: self.count(ASKED) > waiting, 180)
        self.tap(self.dialog())
        self.until("replacement running", lambda: self.running(new), 90)
        self.say(f"version {old} to {new} after the owner approved it")


if __name__ == "__main__":
    update.Journey, update.Cut = Journey, Proxy
    update.main()
