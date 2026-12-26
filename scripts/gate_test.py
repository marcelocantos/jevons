# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""One failing check never hides the others: the gate runs every step and names every failure.

The chain is driven for real (scripts/gate.py) with stub `make`, `go` and `uv` on the PATH that
log what they were asked to run and fail on request, so what is checked is which steps ran and
what was reported, not what the steps do. The pad's UI test files are run for real by `node`.
"""

import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import textwrap
import unittest

SCRIPTS = Path(__file__).resolve().parent
sys.path.insert(0, str(SCRIPTS))
import gate  # noqa: E402
import sandbox  # noqa: E402
GATE = SCRIPTS / "gate.py"

STUB = """#!/bin/sh
line="$(basename "$0") $*"
echo "$line" >> "$GATE_STUB_LOG"
case "$line" in *"$GATE_STUB_FAIL"*) [ -n "$GATE_STUB_FAIL" ] && { echo "stub: failing on request" >&2; exit 1; };; esac
exit 0
"""

# What the gate has to run, whatever else fails. (`make X` is the target; `uv ... Y` the script.)
GATE_STEPS = [
    "make build", "make test-go", "make test-ui", "make test-relay", "make check-source",
    "go vet ./...", "go test -count=1 -run ^TestRuntimePrivacy$ ./service", "install_service_test.py", "unittest_shards.py schema_rollback_test", "install_pad_test.py", "publish_test.py", "check_logs_test.py",
    "android_early_tap_test.py", "confidential_check_test.py", "check_test_clocks_test.py", "gate_test.py", "fold_update_drill_test.py", "sandbox_test.py", "make -C android test", "make -C ios test",
]
CHECK_SOURCE_STEPS = ["go -C scripts/sqlpipecheck run .", "go -C scripts/sqlpipecheck test -count=1 -v .", "check.py source", "check.py storage", "check.py clocks", "check.py test-clocks", "check.py voice-audio", "check.py credentials", "check.py logs"]


class Stubs:
    """A directory of stub tools, a log of what they ran, and a way to run the gate against them."""

    def __init__(self, test):
        self.dir = tempfile.TemporaryDirectory()
        test.addCleanup(self.dir.cleanup)
        self.bin = Path(self.dir.name) / "bin"
        self.bin.mkdir()
        # In a folder of its own: that folder is all of the test's that a sandboxed step may write.
        (Path(self.dir.name) / "logs").mkdir()
        self.log = Path(self.dir.name) / "logs" / "log"
        self.log.write_text("")
        for tool in ("make", "go", "uv"):
            path = self.bin / tool
            path.write_text(STUB)
            path.chmod(0o755)

    def run(self, *args, fail="", extra=None):
        # Each step runs in the test sandbox (scripts/sandbox.py): the stubs' log is let in, nothing else of the test's.
        allow = os.pathsep.join(p for p in (os.environ.get("JEVONS_SANDBOX_ALLOW"), str(self.log.parent)) if p)
        env = dict(os.environ, PATH=f"{self.bin}:{os.environ['PATH']}", GATE_STUB_LOG=str(self.log), GATE_STUB_FAIL=fail,
                   JEVONS_SANDBOX_ALLOW=allow)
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
        done, log = Stubs(self).run("gate", fail="test-go")
        self.assertNotEqual(done.returncode, 0)
        for step in GATE_STEPS:
            self.assertTrue(ran(log, step), f"{step} did not run after test-go failed: {log}")
        self.assertEqual(failed(done), ["test-go"], "only what failed is named as failed")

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


class EveryStepIsSandboxedTest(unittest.TestCase):
    """No step can write outside what the sandbox gives it, whatever the step does (scripts/sandbox.py)."""

    ESCAPE = """#!/bin/sh
echo "$(basename "$0") $*" >> "$GATE_STUB_LOG"
if : > "$GATE_STUB_CANARY/$(basename "$0")-$$" 2>/dev/null; then echo "escaped $(basename "$0") $*" >> "$GATE_STUB_LOG"; fi
exit 0
"""

    # Every step that runs outside the sandbox, of every chain; any other is a hole. Two make sandboxes
    # of their own, a chain's `make gate` confines its own steps, and the rest are Xcode's builds and
    # the lab journeys (scripts/gate.py says why of each).
    UNCONFINED = {
        "gate": ["runtime privacy", "sandbox_test"],
        "check-source": [],
        "gate-hosts": ["gate", "ios build", "ios device", "ios simulator"],
        "bundle-state-gate": ["gate", "bundle-device-ios", "android-bundle-state-lab", "ios-bundle-state-lab"],
        "dictation": [],
        "load": [],
    }

    def test_only_the_steps_named_here_run_outside_the_sandbox(self):
        found = {name: [step.name for step in chain() if not step.sandboxed] for name, chain in gate.CHAINS.items()}
        self.assertEqual(found, self.UNCONFINED)

    def test_the_gate_inside_a_longer_chain_is_not_in_the_chains_sandbox(self):
        # There the sandbox's own test and TestRuntimePrivacy could not run, and the privacy check was
        # skipped with the chain green (review, 2026-12-24).
        if sandbox.active():
            self.skipTest("in the gate's sandbox nothing gets out; test_only_the_steps_named_here holds the list")
        for chain in ("gate-hosts", "bundle-state-gate"):
            stubs = Stubs(self)
            canary = Path(stubs.dir.name) / "canary"
            canary.mkdir()
            (stubs.bin / "make").write_text(self.ESCAPE)
            done, log = stubs.run(chain, extra={"GATE_STUB_CANARY": str(canary)})
            self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
            self.assertIn("escaped make gate", log)

    # A command that runs a test, or a program built from one (what `-o` names is only being built).
    RUNS_A_TEST = re.compile(r"gotest_shards\.py|\bgo test\b(?! -c)|node --test|testDebugUnitTest|_test\.(?:py|mjs)\b|-m unittest"
                             r"|\$\((?:BUILD|abspath \.\./build)\S*-test\b(?!\.)")
    # What need not be confined: one live measurement, whose report is written where its caller says.
    NOT_CONFINED = "TestLiveRecognitionContext"

    def test_every_recipe_that_runs_a_test_runs_it_in_the_sandbox(self):
        """`make test-go` by hand can do the harm the gate's could (review, 2026-12-24)."""
        seen = []
        for path in ("Makefile", "android/Makefile", "ios/Makefile", "cvfile"):
            for line in (SCRIPTS.parent / path).read_text().replace("\\\n", " ").splitlines():
                if not line.startswith(("\t", "    ")):
                    continue
                for command in re.split(r"&&|\|\||;|\bthen\b|\belse\b", line):
                    if self.RUNS_A_TEST.search(re.sub(r"-o\s+\S+", "", command)) and self.NOT_CONFINED not in command:
                        seen.append(command)
                        self.assertIn("$(SANDBOX) ", command, f"{path}: this runs a test outside the sandbox (scripts/sandbox.mk)")
        for part in ("--others ./service", "--race ./service", "--race --others", "node --test relay/", "testDebugUnitTest",
                     "unpack-callback-test", "vm-test", "replica-test", "location-reader-test", "$$name-test"):
            self.assertTrue(any(part in command for command in seen), f"no recipe was seen to run {part}: this test looks for the wrong thing")

    def test_a_step_that_writes_outside_its_sandbox_is_refused(self):
        stubs = Stubs(self)
        # Run inside the gate, this test is in the sandbox already, and its own folders are inside
        # it: the canary outside is the sandbox's own.
        if sandbox.active():
            canary = Path(os.environ[sandbox.CANARY_ENV])
        else:
            canary = Path(stubs.dir.name) / "canary"
            canary.mkdir()
        before = sorted(canary.iterdir())
        for tool in ("make", "go", "uv"):
            (stubs.bin / tool).write_text(self.ESCAPE)
        done, log = stubs.run("gate", extra={"GATE_STUB_CANARY": str(canary)})
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        self.assertTrue(ran(log, "make test-go"), log)
        # Exactly the two steps that make sandboxes of their own run outside it; any other is a hole.
        # Inside the gate's own sandbox nothing gets out, those two included.
        unconfined = ["escaped go test -count=1 -run ^TestRuntimePrivacy$ ./service",
                      "escaped uv run --no-project python -B scripts/sandbox_test.py"]
        escaped = sorted(line for line in log if line.startswith("escaped"))
        self.assertEqual(escaped, [] if sandbox.active() else unconfined, "a step wrote outside the sandbox")
        if sandbox.active():
            self.assertEqual(sorted(canary.iterdir()), before)


class StepsRunSideBySideTest(unittest.TestCase):
    """The gate's steps run at once, except two that share a build directory, and one at a time on request."""

    LOG_STEPS = r"""
import os
from pathlib import Path
import sys
import time

log = Path(os.environ["GATE_STUB_LOG"])
step = "make " + " ".join(sys.argv[1:])
with log.open("a") as stream:
    stream.write(f"start {step}\n")

# Both steps stay live until their peer starts. The timeout diagnoses a
# stalled scheduler; it does not decide how much overlap counts.
peers = {"make -C android test": "make test-go", "make test-go": "make -C android test"}
if os.environ.get("GATE_STUB_RENDEZVOUS") == "1" and step in peers:
    peer = f"start {peers[step]}"
    deadline = time.monotonic() + 90
    while peer not in log.read_text().splitlines():
        if time.monotonic() >= deadline:
            sys.exit(f"{step} is still waiting for {peer}")
        time.sleep(0.05)

with log.open("a") as stream:
    stream.write(f"end {step}\n")
"""

    def run_logged(self, *, jobs, rendezvous=False):
        stubs = Stubs(self)
        (stubs.bin / "make").write_text(f"#!{sys.executable}\n" + self.LOG_STEPS)
        return stubs.run("gate", extra={"GATE_JOBS": str(jobs), "GATE_STUB_RENDEZVOUS": str(int(rendezvous))})

    def index(self, log, line):
        return next(i for i, entry in enumerate(log) if entry == line)

    def test_android_and_ios_never_overlap_and_the_rest_do(self):
        lanes = {step.name: step.lane for step in gate.gate()}
        self.assertEqual(lanes["android test"], lanes["ios test"])
        done, log = self.run_logged(jobs=8, rendezvous=True)
        self.assertEqual(done.returncode, 0, done.stdout)
        end_android, start_ios = self.index(log, "end make -C android test"), self.index(log, "start make -C ios test")
        self.assertLess(end_android, start_ios, "android and ios both build build/sqlpipe-host: one lane")
        # test-go and the android step were each running when the other started.
        self.assertLess(self.index(log, "start make -C android test"), self.index(log, "end make test-go"))
        self.assertLess(self.index(log, "start make test-go"), self.index(log, "end make -C android test"))

    def test_one_job_runs_them_one_after_another(self):
        done, log = self.run_logged(jobs=1)
        self.assertEqual(done.returncode, 0, done.stdout)
        starts = [i for i, entry in enumerate(log) if entry.startswith("start ")]
        for i in starts:
            self.assertTrue(log[i + 1].startswith("end "), "one at a time: " + log[i])

    def test_the_summary_says_what_each_step_cost(self):
        done, _ = self.run_logged(jobs=8)
        self.assertRegex(done.stdout, r"gate summary: 26 of 26 passed in [\d.]+s \(steps' cpu [\d.]+s; jobs 8\)")
        self.assertRegex(done.stdout, r"ok\s+test-go  \([\d.]+s, [\d.]+s cpu\)")


class UnittestShardsTest(unittest.TestCase):
    """scripts/unittest_shards.py runs a module's tests as several processes and counts them."""

    MODULE = """
import unittest
class T(unittest.TestCase):
    def test_slow_one(self): pass
    def test_slow_two(self): pass
    def test_a(self): pass
    def test_b(self): self.assertEqual(1, FAILS)
FAILS = 1
"""

    def run_shards(self, *args, fails=1):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        (Path(tmp.name) / "shardsample_test.py").write_text(self.MODULE.replace("FAILS = 1", f"FAILS = {fails}"))
        env = dict(os.environ, PYTHONPATH=tmp.name)
        # The runner loads the module from its own folder first and from PYTHONPATH after; the sample is on the latter.
        return subprocess.run([sys.executable, "-B", str(SCRIPTS / "unittest_shards.py"), "shardsample_test", *args],
                              env=env, capture_output=True, text=True, timeout=120)

    def test_every_test_runs_once_in_its_process_and_a_pass_is_exit_zero(self):
        done = self.run_shards("--alone", "slow_one", "--alone", "slow_two")
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        self.assertIn("4 of 4 tests in 3 processes", done.stdout)

    def test_a_failing_test_fails_the_run_and_shows_its_words(self):
        done = self.run_shards("--alone", "slow_one", fails=2)
        self.assertNotEqual(done.returncode, 0)
        self.assertIn("AssertionError", done.stdout)

    def test_a_part_that_matches_no_test_is_a_failure_not_a_silent_skip(self):
        done = self.run_shards("--alone", "slow_renamed")
        self.assertNotEqual(done.returncode, 0)
        self.assertIn("matches no test", done.stdout)


class GoTestShardsTest(unittest.TestCase):
    """scripts/gotest_shards.py runs a package's tests as several processes and counts them."""

    def module(self, tests):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        (root / "go.mod").write_text("module example.test\n\ngo 1.21\n")
        (root / "svc").mkdir()
        (root / "svc" / "svc_test.go").write_text('package svc\n\nimport (\n\t"os"\n\t"testing"\n)\n\nvar _ = os.Exit\nvar _ = testing.Short\n' + tests)
        (root / "other").mkdir()
        (root / "other" / "other_test.go").write_text("package other\n\nimport \"testing\"\n\nfunc TestOther(t *testing.T) {}\n")
        return root

    def run_shards(self, root, *args):
        return subprocess.run([sys.executable, "-B", str(SCRIPTS / "gotest_shards.py"), "--root", str(root), "--chunk", "2", *args, "./svc"],
                              capture_output=True, text=True, timeout=240)

    FIVE = "".join(f"func Test{n}(t *testing.T) {{}}\n" for n in "ABCDE")

    def test_every_test_runs_once_and_a_pass_is_exit_zero(self):
        done = self.run_shards(self.module(self.FIVE), "--others")
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        self.assertIn("5 of 5 tests in 3 processes", done.stdout)

    def test_a_failing_test_fails_the_run_and_shows_its_words(self):
        done = self.run_shards(self.module(self.FIVE + 'func TestBad(t *testing.T) { t.Fatal("this is the words") }\n'))
        self.assertNotEqual(done.returncode, 0)
        self.assertIn("this is the words", done.stdout)
        self.assertIn("FAILED (1)", done.stdout)

    def test_a_test_that_quits_with_success_does_not_pass_for_the_ones_it_cut_off(self):
        done = self.run_shards(self.module(self.FIVE + 'func TestQuit(t *testing.T) { os.Exit(0) }\n'))
        self.assertNotEqual(done.returncode, 0, done.stdout)

    def test_a_package_with_no_tests_is_a_failure_not_a_pass(self):
        done = self.run_shards(self.module(""))
        self.assertNotEqual(done.returncode, 0)
        self.assertIn("no tests listed", done.stdout)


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

    def test_a_file_that_prints_a_failed_check_and_exits_zero_is_a_failure(self):
        # The class: a test whose exit status ignores its own failure count (the guard written above the last checks).
        directory = self.files({
            "a_test.mjs": "console.log('ok    fine')",
            "b_test.mjs": "console.log('FAIL  a check\\n      AssertionError'); console.log('b passed')",
            "c_test.mjs": "console.error('FAIL car mode check'); ",
        })
        done = self.run_ui(directory)
        self.assertNotEqual(done.returncode, 0, done.stdout)
        self.assertEqual(failed(done), ["b_test.mjs", "c_test.mjs"])
        self.assertIn("exited 0 but printed", done.stdout)

    def test_the_composer_rules_that_print_a_failed_check_and_exit_zero_fail_too(self):
        source = self.COMPOSER + "\nconsole.log('FAIL  something')"
        done = self.run_ui(self.files({"composer_rules_test.mjs": source}))
        self.assertNotEqual(done.returncode, 0)
        self.assertEqual(len(failed(done)), 3)

    COMPOSER = """
        const names = ['a send cut off at any point', 'finding the conversation survives being cut off anywhere', 'z', 'y']
        const only = (process.env.JEVONS_CHECKS_ONLY ?? '').split('|').filter(Boolean)
        const skip = (process.env.JEVONS_CHECKS_SKIP ?? '').split('|').filter(Boolean)
        const ran = names.filter((n) => (!only.length || only.some((p) => n.includes(p))) && !skip.some((p) => n.includes(p))).length
        console.log(`composer rules passed (${ran} of ${names.length} checks)`)
    """

    def test_the_composer_rules_run_as_three_processes_that_between_them_run_every_check_once(self):
        done = self.run_ui(self.files({"composer_rules_test.mjs": self.COMPOSER}))
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        self.assertEqual(done.stdout.count("composer rules passed"), 3)

    def test_a_renamed_exhaustive_check_is_noticed_not_silently_dropped(self):
        # With the name changed, its own process runs nothing and the rest run it: three runs, none failing by itself.
        source = self.COMPOSER.replace("'a send cut off at any point'", "'a send is cut off anywhere'")
        done = self.run_ui(self.files({"composer_rules_test.mjs": source}))
        self.assertNotEqual(done.returncode, 0)
        self.assertIn("composer_rules_test.mjs accounting", done.stdout)


if __name__ == "__main__":
    unittest.main()
