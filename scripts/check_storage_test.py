# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""The preference-write check fails on each way of storing app state on a device, and passes the approved stores."""

import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import check  # noqa: E402

APPROVED = next(iter(check.PREF_WRITE_ALLOWED))


class PreferenceWrites(unittest.TestCase):
    def test_a_module_may_only_delete(self):
        deletes = [("a.luau", 'host.set_pref("k", nil)'), ("b.luau", "if host.set_pref then host.set_pref(PREF, nil) end"),
                   ("c.luau", 'host.set_pref(name, nil) -- host.set_pref("x", true)')]
        self.assertEqual(check.pref_write_faults(deletes[:2]), [])
        for code in ('host.set_pref("k", true)', 'host.set_pref("k", { id = 1, name = "x" })',
                     "host.set_pref(PREF, value)", 'host.set_pref("k")', 'host.set_pref("k", f(nil))'):
            with self.subTest(code=code):
                self.assertEqual(len(check.pref_write_faults([("a.luau", code)])), 1)

    def test_a_host_may_not_write_one_outside_the_approved_stores(self):
        java = 'getSharedPreferences("p", 0).edit().putString("k", v).apply();'
        self.assertEqual(len(check.pref_write_faults([("Other.java", java)])), 1)
        self.assertEqual(len(check.pref_write_faults([("Other.java", "prefs.edit().putBoolean(K, true).commit();")])), 1)
        self.assertEqual(check.pref_write_faults([("Other.java", "prefs.edit().remove(K).apply();")]), [])
        self.assertEqual(check.pref_write_faults([(APPROVED, java)]), [])
        for code in ("UserDefaults.standard.set(v, forKey: k)", "let d = UserDefaults.standard; d.set(1, forKey: k)",
                     "UserDefaults(suiteName: s)?.set(1, forKey: k)"):
            with self.subTest(code=code):
                self.assertEqual(len(check.pref_write_faults([("A.swift", code)])), 1, code)
        self.assertEqual(check.pref_write_faults([("A.swift", "UserDefaults.standard.removeObject(forKey: k)")]), [])

    def test_the_checkout_passes(self):
        check.preference_writes()


if __name__ == "__main__":
    unittest.main()
