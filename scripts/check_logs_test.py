# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""The direct-log check catches each way of writing past HostLog, and nothing else."""

import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import check  # noqa: E402


class DirectLogs(unittest.TestCase):
    def test_each_direct_route_is_caught(self):
        for code in ("import android.util.Log;", '  Log.d("x", "y");', 'Log.wtf("x", "y");',
                     'android.util.Log.w("t", "m");', "System.err.println(1);",
                     "System.out.print(1);", "problem.printStackTrace();",
                     "java.util.logging.Logger.getLogger(\"x\").info(\"y\");"):
            with self.subTest(code=code):
                self.assertEqual(check.direct_logs([("A.java", code)]), ["A.java:1"])

    def test_the_logger_comments_and_lookalikes_pass(self):
        files = [("HostLog.java", 'Log.d("a", "b");'),
                 ("B.java", 'HostLog.d("x", "y"); // not Log.d("x")'),
                 ("C.java", 'catalog.e("x");'),
                 ("D.java", "SystemLog.d(1);")]
        self.assertEqual(check.direct_logs(files), [])


class SwiftDirectLogs(unittest.TestCase):
    def test_each_direct_route_is_caught(self):
        for code in ('NSLog("x %@", y)', '  print("x")', 'debugPrint(x)', 'os_log("x")',
                     'let l = Logger(subsystem: "a", category: "b")',
                     'FileHandle.standardError.write(d)'):
            with self.subTest(code=code):
                self.assertEqual(check.swift_direct_logs([("A.swift", code)]), ["A.swift:1"])

    def test_qualified_and_c_routes_are_caught(self):
        for code in ('let l = os.Logger(subsystem: "a", category: "b")', 'Swift.print(x)',
                     'Foundation.NSLog("x")', 'os.os_log("x")', 'Swift.debugPrint(x)',
                     'fputs("x", stderr)', 'Darwin.fputs("x", stdout)', 'fprintf(stderr, "x")',
                     'Foundation.FileHandle.standardError.write(d)', 'NSLogv("x", args)'):
            with self.subTest(code=code):
                self.assertEqual(check.swift_direct_logs([("A.swift", code)]), ["A.swift:1"])

    def test_the_logger_a_named_exemption_and_lookalikes_pass(self):
        files = [("HostLog.swift", 'NSLog("a")'),
                 ("B.swift", 'HostLog.w("x", "y") // not NSLog("x")'),
                 ("C.swift", 'print(result) // host-log(print): the test scene answers its runner on stdout'),
                 ("D.swift", 'blueprint(x); reprint(y); HostLog.i("a", "print(x)"); printer.print(x)'),
                 ("E.swift", "/// NSLog is not used here"),
                 ("G.swift", 'FileHandle.standardOutput.write(d) // host-log(FileHandle.standardOutput): the lab protocol')]
        self.assertEqual(check.swift_direct_logs(files), [])

    def test_an_exemption_covers_only_the_call_it_names(self):
        for code in ('print(x); NSLog("y") // host-log(print): the runner reads it',
                     'print(x); print(y) // host-log(print): the runner reads it',
                     'NSLog("x") // host-log(print): the runner reads it',
                     'print(x) // host-log: the runner reads it',
                     'print(x) // host-log(print):'):
            with self.subTest(code=code):
                self.assertEqual(check.swift_direct_logs([("F.swift", code)]), ["F.swift:1"])


if __name__ == "__main__":
    unittest.main()
