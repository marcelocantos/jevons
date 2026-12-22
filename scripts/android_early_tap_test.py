# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""The early tap types on the first enabled frame and never sends."""

import json
import sqlite3
import tempfile
import unittest
import xml.etree.ElementTree as ET
from pathlib import Path

import android_early_tap as tap


def screen(*, enabled=False, text="Connecting…", extra=""):
    extra_node = f'<node text="{extra}"/>' if extra else ""
    row = ET.fromstring(f"""
        <node content-desc="chatComposer" bounds="[0,0][400,80]">
          <node class="android.widget.EditText" content-desc="chat.draft" bounds="[20,10][220,70]"
                enabled="{str(enabled).lower()}" text="{text}"/>
          <node class="android.widget.Button" content-desc="Send" bounds="[300,10][380,70]"/>
          {extra_node}
        </node>""")
    return list(row.iter("node"))


class EarlyTapTest(unittest.TestCase):
    def setUp(self):
        self.folder = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.calls = []
        self.now = 0.0

    def shell(self, *args, **_kw):
        self.calls.append(args)
        return ""

    def clock(self):
        self.now += 0.25
        return self.now

    def events(self):
        return [json.loads(line) for line in (self.folder / "events.jsonl").read_text().splitlines()]

    def test_tap_while_disabled_then_type_without_waiting_for_focus(self):
        seen = {"n": 0}

        def nodes():
            seen["n"] += 1
            if seen["n"] == 1:
                return screen()
            if seen["n"] == 2:
                return screen(enabled=True, text="")
            return screen(enabled=True, text=tap.WORDS)

        tap.early_tap(self.folder, nodes=nodes, shell=self.shell, sleep=lambda _s: None,
                      clock=self.clock, load=lambda: 1.5, timeout=5)
        self.assertEqual(self.calls, [("input", "tap", "120", "40"), ("input", "text", tap.WORDS)])
        enabled = next(row for row in self.events() if row["event"] == "enabled")
        self.assertEqual(enabled["text"], "")
        self.assertGreaterEqual(enabled["gap_ms"], 0)
        self.assertEqual(self.events()[-1]["text"], tap.WORDS)
        self.assertNotIn("Send", [call[1] if len(call) > 1 else "" for call in self.calls])

    def test_a_dim_message_hint_fails(self):
        frames = iter([
            screen(text="Message"),
            screen(enabled=True, text=""),
            screen(enabled=True, text=tap.WORDS),
        ])
        with self.assertRaisesRegex(AssertionError, "still said Message"):
            tap.early_tap(self.folder, nodes=lambda: next(frames), shell=self.shell,
                          sleep=lambda _s: None, clock=self.clock, load=lambda: 0, timeout=5)

    def test_paired_status_while_disabled_fails(self):
        frames = iter([
            screen(extra="Paired as Lab"),
            screen(enabled=True, text=""),
            screen(enabled=True, text=tap.WORDS),
        ])
        with self.assertRaisesRegex(AssertionError, "Paired as"):
            tap.early_tap(self.folder, nodes=lambda: next(frames), shell=self.shell,
                          sleep=lambda _s: None, clock=self.clock, load=lambda: 0, timeout=5)

    def test_already_enabled_does_not_type(self):
        with self.assertRaisesRegex(AssertionError, "already enabled"):
            tap.early_tap(self.folder, nodes=lambda: screen(enabled=True, text="Message"),
                          shell=self.shell, sleep=lambda _s: None, clock=self.clock,
                          load=lambda: 0, timeout=5)
        self.assertEqual(self.calls, [])

    def test_enabled_before_the_hold_fails(self):
        with self.assertRaisesRegex(AssertionError, "before the conversation was held"):
            tap.early_tap(self.folder, nodes=lambda: screen(enabled=True, text=""),
                          shell=self.shell, sleep=lambda _s: None, clock=self.clock,
                          load=lambda: 0, timeout=5, hold_ready=lambda: False)
        self.assertEqual(self.calls, [])

    def test_a_held_disabled_field_is_tapped_once(self):
        seen = {"n": 0}

        def nodes():
            seen["n"] += 1
            if seen["n"] < 3:
                return screen()
            if seen["n"] == 3:
                return screen(enabled=True, text="")
            return screen(enabled=True, text=tap.WORDS)

        tap.early_tap(self.folder, nodes=nodes, shell=self.shell, sleep=lambda _s: None,
                      clock=self.clock, load=lambda: 0, timeout=5, hold_ready=lambda: seen["n"] >= 2)
        self.assertEqual(self.calls, [("input", "tap", "120", "40"), ("input", "text", tap.WORDS)])
        self.assertIn("held", [row["event"] for row in self.events()])

    def test_a_disabled_field_that_says_nothing_fails(self):
        frames = iter([screen(text=""), screen(enabled=True, text=""), screen(enabled=True, text=tap.WORDS)])
        with self.assertRaisesRegex(AssertionError, "did not say why"):
            tap.early_tap(self.folder, nodes=lambda: next(frames), shell=self.shell,
                          sleep=lambda _s: None, clock=self.clock, load=lambda: 0, timeout=5)

    def device(self, *statements, tables=("owner_message (text)", "thread_draft (text)", "pad_state (key, value)")):
        db = self.folder / "device.db"
        con = sqlite3.connect(db)
        for table in tables:
            con.execute("CREATE TABLE " + table)
        if any(table.startswith("thread_draft") for table in tables):
            con.execute("INSERT INTO thread_draft VALUES (?)", (tap.WORDS,))
        for statement in statements:
            con.execute(statement)
        con.commit()
        con.close()
        return db

    def test_evidence_that_nothing_was_sent_passes(self):
        tap.require_nothing_sent(self.device("INSERT INTO pad_state VALUES ('app', '{}')"), "jevons: ready", tap.WORDS)

    def test_a_missing_database_or_table_is_not_evidence(self):
        with self.assertRaises(tap.Unreadable):
            tap.require_nothing_sent(self.folder / "none.db", "", tap.WORDS)
        with self.assertRaisesRegex(tap.Unreadable, "no such table"):
            tap.require_nothing_sent(self.device(tables=("pad_state (key, value)",)), "", tap.WORDS)

    def test_a_message_a_request_a_lost_draft_or_a_cut_off_handler_fails(self):
        for statement, log, why in (
            ("INSERT INTO owner_message VALUES ('x')", "", "must not send"),
            ("INSERT INTO pad_state VALUES ('request/1', '{\"path\":\"/v1/thread/send\"}')", "", "outstanding"),
            ("DELETE FROM thread_draft", "", "draft rows"),
            ("SELECT 1", "E jevons: module exceeded its execution time limit", "time limit"),
        ):
            with self.subTest(why):
                (self.folder / "device.db").unlink(missing_ok=True)
                with self.assertRaisesRegex(AssertionError, why):
                    tap.require_nothing_sent(self.device(statement), log, tap.WORDS)

    def test_never_enabled_types_nothing(self):
        with self.assertRaisesRegex(AssertionError, "never became enabled"):
            tap.early_tap(self.folder, nodes=lambda: screen(), shell=self.shell,
                          sleep=lambda _s: None, clock=self.clock, load=lambda: 0, timeout=1)
        self.assertEqual([call[1] for call in self.calls], ["tap"])


if __name__ == "__main__":
    unittest.main()
