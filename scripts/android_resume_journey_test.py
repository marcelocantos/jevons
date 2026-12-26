# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0


"""The journeys read the screen that is there, never the one a dump before it left behind."""

import unittest

import android_resume_journey as resume

OLD = '<?xml version="1.0"?><hierarchy><node text="Settings" bounds="[0,0][10,10]"/></hierarchy>'
NEW = OLD.replace("Settings", "Lunch")


class Nodes(unittest.TestCase):
    def setUp(self):
        self.file = OLD
        self.dumps = True
        self.real = resume.adb
        self.addCleanup(setattr, resume, "adb", self.real)
        resume.adb = self.adb
        self.addCleanup(setattr, resume.time, "sleep", resume.time.sleep)
        self.addCleanup(setattr, resume, "READ_TIMEOUT", resume.READ_TIMEOUT)
        resume.time.sleep = lambda _s: None
        resume.READ_TIMEOUT = 0.05

    def adb(self, *args, **kw):
        if "dump" in args:
            if not self.dumps:
                return ""  # (the error is on stderr: no window to dump)
            self.file = NEW
            return "UI hierchary dumped to: " + resume.DUMP_FILE + "\n"
        return self.file

    def test_a_dump_is_the_screen(self):
        self.assertEqual([n.get("text") for n in resume.nodes()], ["Lunch"])

    def test_a_dump_that_failed_is_not_an_empty_screen(self):
        self.dumps = False
        with self.assertRaises(resume.ScreenUnread):
            resume.nodes()

    def test_a_dump_cut_short_is_not_an_empty_screen(self):
        self.adb = lambda *args, **kw: "dumped to" if "dump" in args else "<hierarchy><node"
        resume.adb = self.adb
        with self.assertRaises(resume.ScreenUnread):
            resume.nodes()

    def test_a_window_with_nothing_in_it_is_not_an_empty_screen(self):
        self.assertIsNone(resume.parsed('<?xml version="1.0"?><hierarchy></hierarchy>'))

    def test_a_screen_that_comes_back_is_read(self):
        self.dumps = False
        resume.time.sleep = lambda _s: setattr(self, "dumps", True)
        self.assertEqual([n.get("text") for n in resume.nodes()], ["Lunch"])


def gone(wanted):
    return lambda found: found if resume.with_text(found, wanted) is None else None


class Waiting(unittest.TestCase):
    """Each way a wait could pass without the thing being so, one at a time."""

    def setUp(self):
        self.screens = []
        self.asked = 0
        for name in ("screen_xml", "READ_TIMEOUT"):
            self.addCleanup(setattr, resume, name, getattr(resume, name))
        self.addCleanup(setattr, resume.time, "sleep", resume.time.sleep)
        self.addCleanup(setattr, resume.time, "monotonic", resume.time.monotonic)
        self.now = 0.0
        resume.time.monotonic = lambda: self.now
        resume.time.sleep = self.sleep
        resume.screen_xml = self.screen
        resume.READ_TIMEOUT = 2.0

    def sleep(self, seconds):
        self.now += seconds

    def screen(self):
        self.now += 0.1
        if len(self.screens) > 1:
            return self.screens.pop(0)
        return self.screens[0]

    def test_a_failed_dump_never_shows_that_something_is_gone(self):
        self.screens = [""]
        with self.assertRaisesRegex(AssertionError, "could not be read"):
            resume.wait_for("Settings gone", gone("Settings"), timeout=5)

    def test_a_predicate_is_never_asked_about_an_unread_screen(self):
        self.screens = [""]

        def predicate(found):
            self.asked += 1
            return True

        with self.assertRaises(AssertionError):
            resume.wait_for("anything", predicate, timeout=5)
        self.assertEqual(self.asked, 0)

    def test_a_leaf_on_screen_is_seen(self):
        self.screens = [OLD]
        found = resume.wait_for("Settings", lambda f: resume.with_text(f, "Settings"), timeout=5)
        self.assertEqual(len(found), 0, "a leaf: ElementTree calls it false")
        self.assertEqual(found.get("text"), "Settings")

    def test_a_leaf_not_on_screen_is_not_seen(self):
        self.screens = [OLD]
        with self.assertRaisesRegex(AssertionError, "not seen"):
            resume.wait_for("Lunch", lambda f: resume.with_text(f, "Lunch"), timeout=5)

    def test_a_leaf_still_on_screen_is_not_gone(self):
        self.screens = [OLD]
        with self.assertRaisesRegex(AssertionError, "not seen"):
            resume.wait_for("Settings gone", gone("Settings"), timeout=5)

    def test_a_leaf_gone_from_a_read_screen_is_gone(self):
        self.screens = ["", OLD, NEW]
        found = resume.wait_for("Settings gone", gone("Settings"), timeout=20)
        self.assertEqual([n.get("text") for n in found], ["Lunch"])

    def test_a_false_predicate_is_not_seen(self):
        self.screens = [OLD]
        for nothing in (False, [], (), "", {}):
            with self.assertRaisesRegex(AssertionError, "not seen", msg=repr(nothing)):
                resume.wait_for("something", lambda f, nothing=nothing: nothing, timeout=3)

    def test_a_true_predicate_is_seen(self):
        self.screens = [OLD]
        self.assertIs(resume.wait_for("something", lambda f: any(n.get("text") == "Settings" for n in f), timeout=3), True)

    def test_what_is_not_on_the_screen_is_waited_for_without_reading_it(self):
        self.screens = [""]
        said = iter([False, None, "yes"])
        self.assertEqual(resume.wait_until("the log line", lambda: next(said), timeout=5), "yes")
        with self.assertRaisesRegex(AssertionError, "not so"):
            resume.wait_until("never", lambda: False, timeout=3)


if __name__ == "__main__":
    unittest.main()
