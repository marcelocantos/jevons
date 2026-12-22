# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""One failing check never hides the others: the gate runs every step and names every failure.

The chain is driven for real (scripts/gate.py) with stub `make`, `go` and `uv` on the PATH that
log what they were asked to run and fail on request, so what is checked is which steps ran and
what was reported, not what the steps do. The pad's UI test files are run for real by `node`.
"""

import os
from pathlib import Path
import subprocess
import sys
import tempfile
import textwrap
import unittest

SCRIPTS = Path(__file__).resolve().parent
GATE = SCRIPTS / "gate.py"

STUB = """#!/bin/sh
line="$(basename "$0") $*"
echo "$line" >> "$GATE_STUB_LOG"
case "$line" in *"$GATE_STUB_FAIL"*) [ -n "$GATE_STUB_FAIL" ] && { echo "stub: failing on request" >&2; exit 1; };; esac
exit 0
"""

# What the gate has to run, whatever else fails. (`make X` is the target; `uv ... Y` the script.)
GATE_STEPS = [
    "make build", "make test-service", "make test-race", "make test-ui", "make test-relay", "make check-source",
    "go vet ./...", "install_service_test.py", "schema_rollback_test.py", "install_pad_test.py", "check_logs_test.py",
    "android_early_tap_test.py", "gate_test.py", "make -C android test", "make -C ios test",
]
CHECK_SOURCE_STEPS = ["check.py source", "check.py storage", "check.py clocks", "check.py voice-audio", "check.py logs"]


class Stubs:
    """A directory of stub tools, a log of what they ran, and a way to run the gate against them."""

    def __init__(self, test):
        self.dir = tempfile.TemporaryDirectory()
        test.addCleanup(self.dir.cleanup)
        self.bin = Path(self.dir.name) / "bin"
        self.bin.mkdir()
        self.log = Path(self.dir.name) / "log"
        self.log.write_text("")
        for tool in ("make", "go", "uv"):
            path = self.bin / tool
            path.write_text(STUB)
            path.chmod(0o755)

    def run(self, *args, fail="", extra=None):
        env = dict(os.environ, PATH=f"{self.bin}:{os.environ['PATH']}", GATE_STUB_LOG=str(self.log), GATE_STUB_FAIL=fail)
        env.update(extra or {})
        done = subprocess.run([sys.executable, str(GATE), *args], env=env, capture_output=True, text=True, timeout=120)
        return done, self.log.read_text().splitlines()


def ran(log, needle):
    return any(needle in line for line in log)


def failed(done):
    """What the run says failed: the closing line `FAILED (n): name; name`, or nothing."""
    last = [line for line in done.stdout.splitlines() if line.startswith("FAILED (")]
    return last[-1].split(": ", 1)[1].split("; ") if last else []


class GateRunsEverythingTest(unittest.TestCase):
    def test_a_clean_gate_runs_every_step_and_exits_zero(self):
        done, log = Stubs(self).run("gate")
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        for step in GATE_STEPS:
            self.assertTrue(ran(log, step), f"{step} did not run: {log}")

    def test_the_first_failing_step_does_not_hide_the_later_ones(self):
        done, log = Stubs(self).run("gate", fail="test-service")
        self.assertNotEqual(done.returncode, 0)
        for step in GATE_STEPS:
            self.assertTrue(ran(log, step), f"{step} did not run after test-service failed: {log}")
        self.assertEqual(failed(done), ["test-service"], "only what failed is named as failed")

    def test_a_failure_in_the_middle_is_named_with_every_other_failure(self):
        done, log = Stubs(self).run("gate", fail="check_logs_test.py")
        self.assertEqual(failed(done), ["check_logs_test"])
        self.assertTrue(ran(log, "make -C ios test"), "iOS ran after a Python test failed")
        done, log = Stubs(self).run("gate", fail=" -C ")
        self.assertEqual(failed(done), ["android test", "ios test"], "every failure is named, in the order they ran")

    def test_check_source_runs_every_check_when_one_fails(self):
        done, log = Stubs(self).run("check-source", fail="check.py storage")
        self.assertNotEqual(done.returncode, 0)
        for step in CHECK_SOURCE_STEPS:
            self.assertTrue(ran(log, step), f"{step} did not run: {log}")
        self.assertEqual(failed(done), ["storage"])

    def test_gate_hosts_and_the_bundle_gate_run_every_step_when_one_fails(self):
        done, log = Stubs(self).run("gate-hosts", fail="make gate")
        self.assertEqual(failed(done), ["gate"])
        self.assertTrue(ran(log, "make -C ios simulator") and ran(log, "check.py packages"), log)
        done, log = Stubs(self).run("bundle-state-gate", fail="bundle-device-ios")
        self.assertEqual(failed(done), ["bundle-device-ios"])
        self.assertTrue(ran(log, "ios-bundle-state-lab") and ran(log, "bundle_products.py"), log)


class MakefileUsesTheRunnerTest(unittest.TestCase):
    """The targets people and cv run are the chains above, not a make chain that stops at its first failure."""

    def recipe(self, target):
        done = subprocess.run(["make", "-n", "-C", str(SCRIPTS.parent), target], capture_output=True, text=True, timeout=60)
        self.assertEqual(done.returncode, 0, done.stderr)
        return done.stdout

    def test_each_chain_target_is_its_runner_and_nothing_else(self):
        for target in ("gate", "check-source", "gate-hosts", "bundle-state-gate"):
            self.assertEqual(self.recipe(target).count("scripts/gate.py"), 1, target)
            self.assertIn(f"scripts/gate.py {target}", self.recipe(target))
        self.assertNotIn("go vet", self.recipe("gate"), "the gate's steps are the runner's, not a make recipe that stops")
        self.assertIn("scripts/gate.py ui", self.recipe("test-ui"))

    def test_the_gate_target_has_no_prerequisites_that_could_stop_the_run_early(self):
        text = (SCRIPTS.parent / "Makefile").read_text()
        rule = [line for line in text.splitlines() if line.startswith(("gate:", "check-source:", "gate-hosts:", "bundle-state-gate:"))]
        self.assertEqual(rule, ["check-source:", "gate:", "gate-hosts:", "bundle-state-gate:"], "no prerequisite: make would stop before the runner")


class UiRunsEveryFileTest(unittest.TestCase):
    def files(self, sources=None):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        for name, body in (sources or {}).items():
            (Path(tmp.name) / name).write_text(textwrap.dedent(body))
        return tmp.name

    def run_ui(self, directory):
        return subprocess.run([sys.executable, str(GATE), "ui", "--dir", directory], capture_output=True, text=True, timeout=120)

    def test_a_failing_file_does_not_stop_the_files_after_it(self):
        directory = self.files({
            "a_test.mjs": "console.log('A ran'); throw new Error('a is broken')",
            "b_test.mjs": "console.log('B ran')",
            "c_test.mjs": "console.log('C ran'); process.exit(3)",
            "d_test.mjs": "console.log('D ran')",
        })
        done = self.run_ui(directory)
        self.assertNotEqual(done.returncode, 0)
        for name in "ABCD":
            self.assertIn(f"{name} ran", done.stdout, "every file runs")
        self.assertIn("a is broken", done.stdout + done.stderr, "the failure's own words are shown")
        self.assertEqual(failed(done), ["a_test.mjs", "c_test.mjs"])

    def test_all_files_passing_is_exit_zero(self):
        done = self.run_ui(self.files({"a_test.mjs": "console.log('A ran')", "b_test.mjs": "console.log('B ran')"}))
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        self.assertEqual(failed(done), [])

    def test_no_files_is_a_failure_not_a_pass(self):
        done = self.run_ui(self.files())
        self.assertNotEqual(done.returncode, 0)


if __name__ == "__main__":
    unittest.main()
