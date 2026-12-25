# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""The test-clock ratchet counts waits by the clock and moves only by a deliberate commit, both ways."""

import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import check  # noqa: E402


class TestClocks(unittest.TestCase):
    def test_each_wait_by_the_clock_is_counted_and_comments_are_not(self):
        text = "\n".join([
            "time.Sleep(time.Second)",
            "case <-time.After(2 * time.Second):",
            "for range time.Tick(time.Millisecond) {}",
            "// time.Sleep(1) said in a comment",
            "x := time.Now().Add(time.Second)  // time.After( too",
            "ctx, cancel := context.WithTimeout(ctx, time.Second)",
        ])
        self.assertEqual(check.clock_waits([("a_test.go", text), ("b_test.go", "time.Now()")]), {"a_test.go": 3})

    def test_a_new_wait_and_a_removed_one_are_both_faults(self):
        banked = {"a_test.go": 2, "b_test.go": 1}
        self.assertEqual(check.test_clock_faults(banked, banked), [])
        grew = check.test_clock_faults({"a_test.go": 3, "b_test.go": 1}, banked)
        self.assertEqual(len(grew), 1)
        self.assertIn("a_test.go: 3 waits by the clock, 2 banked: wait for the event", grew[0])
        self.assertIn("new_test.go: 1 waits", check.test_clock_faults({**banked, "new_test.go": 1}, banked)[0])
        gone = check.test_clock_faults({"a_test.go": 2}, banked)
        self.assertEqual(len(gone), 1)
        self.assertIn("b_test.go: 0 waits by the clock, 1 banked: bank the gain", gone[0])

    def test_the_banked_file_is_what_the_tests_have_now(self):
        import json
        now = check.clock_waits((str(p.relative_to(check.ROOT)), p.read_text(encoding="utf-8"))
                                for p in sorted((check.ROOT / "internal").rglob("*_test.go")))
        self.assertEqual(check.test_clock_faults(now, json.loads(check.TEST_CLOCKS.read_text(encoding="utf-8"))), [])


if __name__ == "__main__":
    unittest.main()
