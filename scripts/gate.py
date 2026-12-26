# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Run every step of a check chain, then say which failed.

One failing check never hides the others (the gate had been red for days on one UI test, and
because make stops at the first failing step, nothing after it ran: the record was of a commit
that was otherwise green, and so was no evidence). A chain here runs every step whatever fails,
prints the failing step's own output where it happened, closes with a summary, and exits
non-zero if anything failed. The last line of a failing run is `FAILED (n): a; b`.

    gate.py gate | check-source | gate-hosts | bundle-state-gate | load
    gate.py ui [--dir DIR] [--jobs N]     every *_test.mjs in the pad's Luau test folder

A step that cannot even start (the tool is missing) is a failure too, never a skip.

Every step runs in the test sandbox (scripts/sandbox.py): it may write its own temporary folder,
the checkout (not .git) and the build caches, and nothing else, so a test or a mutant that runs a
real destructive command cannot reach the owner's files. A step that breaks only in the sandbox
names what it writes; widen sandbox.py for a cache, never the home folder. The few steps that cannot
run in it say sandboxed=False and why, and gate_test.py holds the list: the two that make sandboxes
of their own, a gate run as a step of a longer chain (its own steps are each confined, and those two
could not run inside another), and Xcode's builds and the lab journeys, which run no tests.
"""

import argparse
import re
from concurrent.futures import ThreadPoolExecutor
import os
from pathlib import Path
import subprocess
import sys
import threading
import time

ROOT = Path(__file__).resolve().parents[1]
UI_DIR = ROOT / "internal" / "webpad" / "luau"
VERIFY_ORIGIN = "https://verify.jevons.invalid"
UV = ["uv", "run", "--no-project"]
SANDBOX = [sys.executable, "-B", str(ROOT / "scripts" / "sandbox.py"), "--root", str(ROOT), "--"]
PY = UV + ["python", "-B"]


# Steps in the gate that may run side by side (see gate()). One more than the lanes it has, so the
# longest never waits for a slot; the machine is shared, and each lane is about one core.
DEFAULT_GATE_JOBS = 8
PRINT_LOCK = threading.Lock()


# What a step's exit status is when it said 0 and its own words say a check failed (Step.fails_on).
EXIT_CONTRADICTED = 66


class Step:
    def __init__(self, name, argv, cwd=ROOT, env=None, lane=None, capture=False, fails_on=None, sandboxed=True):
        self.name, self.argv, self.cwd, self.env = name, list(argv), cwd, env or {}
        # In the test sandbox (scripts/sandbox.py), unless it cannot be (the module's words say which).
        self.sandboxed = sandboxed
        # A pattern that, found in the output of a step that exited 0, makes it a failure. A test script's
        # exit status is its own claim; this holds it to what it printed. (composer_rules_test.mjs printed
        # "FAIL" and exited 0 for a week: its exit check sat above nine checks.) Needs capture.
        self.fails_on = fails_on
        self.capture = capture  # the words are kept and printed when it ends, even when run alone
        # Steps of one lane run one after another, in the order given: they share something
        # (a build directory) that two of them must not make at once.
        self.lane = lane or name
        self.seconds = 0.0
        self.cpu = 0.0
        self.code = None
        self.output = None

    def run(self, capture=False):
        """Run it; `code` is the exit status (127 if it could not start).

        `cpu` is the user and system time of the step and of every process it started and waited for.
        Wall time says how busy the machine was; this says what the step costs. A process that
        outlives its parent (Gradle's daemon) is not counted."""
        began = time.monotonic()
        env = dict(os.environ, **self.env)
        try:
            proc = subprocess.Popen((SANDBOX if self.sandboxed else []) + self.argv, cwd=self.cwd, env=env, stdin=subprocess.DEVNULL,
                                    stdout=subprocess.PIPE if capture else None,
                                    stderr=subprocess.STDOUT if capture else None, text=True)
            self.output = proc.stdout.read() if capture else None
            _, status, usage = os.wait4(proc.pid, 0)
            proc.returncode = os.waitstatus_to_exitcode(status)
            if capture:
                proc.stdout.close()
            self.code = proc.returncode
            self.cpu = usage.ru_utime + usage.ru_stime
            if self.code == 0 and self.fails_on and self.fails_on.search(self.output or ""):
                self.code = EXIT_CONTRADICTED
                self.output += f"\ngate.py: {self.name} exited 0 but printed a line matching {self.fails_on.pattern!r}: its exit status ignores its own failures\n"
        except OSError as e:
            self.code, self.output = 127, f"cannot start {self.argv[0]}: {e}\n"
            if not capture:
                print(self.output, end="", flush=True)
        self.seconds = time.monotonic() - began
        return self

    def verdict(self, title):
        state = "ok" if self.code == 0 else f"FAILED (exit {self.code})"
        return f"== {title}: {self.name}: {state} in {self.seconds:.1f}s ({self.cpu:.1f}s cpu)"


def run_steps(title, steps, jobs=1):
    """Every step runs. Returns the steps that failed, in the order they were given.

    With jobs > 1 the steps run in lanes (Step.lane), the lanes side by side, each step's words
    printed together as it ends. The summary is in the order given either way."""
    began = time.monotonic()
    if jobs <= 1:
        for step in steps:
            print(f"== {title}: {step.name}", flush=True)
            step.run(capture=step.capture)
            print(step.verdict(title), flush=True)
            if step.output:
                print(step.output, end="" if step.output.endswith("\n") else "\n", flush=True)
    else:
        lanes = {}
        for step in steps:
            lanes.setdefault(step.lane, []).append(step)

        def run_lane(lane):
            for step in lane:
                with PRINT_LOCK:
                    print(f"== {title}: {step.name}: started", flush=True)
                step.run(capture=True)
                with PRINT_LOCK:
                    print(step.verdict(title), flush=True)
                    if step.output:
                        print(step.output, end="" if step.output.endswith("\n") else "\n", flush=True)

        with ThreadPoolExecutor(max_workers=jobs) as pool:
            # Raises here if a lane itself broke, rather than leaving its steps unreported.
            for future in [pool.submit(run_lane, lane) for lane in lanes.values()]:
                future.result()
    bad = [s for s in steps if s.code != 0]
    wall = time.monotonic() - began
    cpu = sum(s.cpu for s in steps)
    print(f"== {title} summary: {len(steps) - len(bad)} of {len(steps)} passed in {wall:.1f}s "
          f"(steps' cpu {cpu:.1f}s; jobs {jobs})", flush=True)
    for step in steps:
        print(f"  {'ok    ' if step.code == 0 else 'FAILED'}  {step.name}  ({step.seconds:.1f}s, {step.cpu:.1f}s cpu)", flush=True)
    if bad:
        print(f"FAILED ({len(bad)}): " + "; ".join(s.name for s in bad), flush=True)
    return bad


def make(*args):
    return ["make", *args]


def check_source():
    checks = ("source", "storage", "clocks", "test-clocks", "voice-audio", "credentials", "logs")
    return [
        Step("sqlpipe", ["go", "-C", "scripts/sqlpipecheck", "run", "."], env={"GOWORK": "off"}),
        Step("sqlpipe seeds", ["go", "-C", "scripts/sqlpipecheck", "test", "-count=1", "-v", "."], env={"GOWORK": "off"}),
        *(Step(name, UV + ["scripts/check.py", name]) for name in checks),
    ]


ROLLBACK_EXHAUSTIVE = ["test_a_restore_killed_at_any_step", "test_so_does_one_over_a_live_database", "test_so_does_one_with_the_live_database_gone"]


def gate():
    """The gate's steps, longest first. Steps run side by side (DEFAULT_GATE_JOBS) except that two in
    one lane never do: android and ios both build build/sqlpipe-host/libsqlpipe_faults.a from the same
    sources (scripts/sqlpipe_host.mk), so the second would be reading it as the first writes it.
    Nothing else here shares a port, a database or a file that it writes: the Go tests use temporary
    directories, the Luau tests read the bundle, check-source reads tracked sources, and the relay and
    script tests run on their own (cvfile.baseline.json holds the floor, and says why)."""
    internal = ROOT / "internal"
    scripts = ["install_service_test", "install_pad_test", "publish_test", "build_number_test", "check_logs_test", "check_storage_test", "check_credentials_test", "android_early_tap_test", "android_resume_journey_test", "confidential_check_test", "check_test_clocks_test", "gate_test", "lab_emulator_test", "fold_update_drill_test", "approval_one_step_test"]
    return [
        Step("test-go", make("test-go")),
        Step("test-ui", make("test-ui")),
        Step("android test", make("-C", "android", "test"), env={"JEVONS_ORIGIN": VERIFY_ORIGIN}, lane="hosts"),
        Step("ios test", make("-C", "ios", "test"), lane="hosts"),
        Step("build", make("build")),
        Step("go vet", ["go", "vet", "./..."], cwd=internal, env={"GOWORK": "off"}),
        # It applies a sandbox of its own to a child, which the test sandbox would refuse; it skips
        # itself in test-go, and runs here unconfined, where it may not skip. It writes only its t.TempDir.
        Step("runtime privacy", ["go", "test", "-count=1", "-run", "^TestRuntimePrivacy$", "./service"], cwd=internal,
             env={"GOWORK": "off", "JEVONS_PRIVACY_REQUIRED": "1"}, sandboxed=False),
        Step("test-relay", make("test-relay")),
        Step("check-source", make("check-source")),
        # Three of its 39 tests kill a restore at every step in turn: 290 of its 320 s on a busy machine, 21 s of cpu.
        Step("schema_rollback_test", PY + ["scripts/unittest_shards.py", "schema_rollback_test",
             *[arg for part in ROLLBACK_EXHAUSTIVE for arg in ("--alone", part)]]),
        *[Step(name, PY + [f"scripts/{name}.py"]) for name in scripts],
        Step("sandbox_test", PY + ["scripts/sandbox_test.py"], sandboxed=False),
    ]


def gate_hosts():
    # Signed artifacts here are for inspection. Only the lab products may run.
    env = {"JEVONS_ORIGIN": VERIFY_ORIGIN}
    return [
        Step("gate", make("gate"), env=env, sandboxed=False),  # as in bundle_state_gate
        Step("android build and test", make("-C", "android", "build", "test"), env=env),
        Step("android lab", make("-C", "android", "lab", "LAB_ORIGIN=http://127.0.0.1:17777"), env=env),
        Step("android build (live origin restored)", make("-C", "android", "build"), env=env),
        # Xcode reads each Swift package in a sandbox of its own, and unpacks in the system's temporary
        # folder whatever TMPDIR says: in here it stops at "Could not resolve package dependencies".
        Step("ios build", make("-C", "ios", "build"), env=env, sandboxed=False),
        Step("ios device", make("-C", "ios", "device"), env=env, sandboxed=False),
        Step("ios simulator", make("-C", "ios", "simulator"), env=env, sandboxed=False),
        Step("ios test", make("-C", "ios", "test"), env=env),
        Step("packages", UV + ["scripts/check.py", "packages"], env=env),
    ]


def bundle_state_gate():
    return [
        # Each of its steps is confined on its own. In a sandbox of the chain's, the two that make
        # sandboxes (the sandbox's own test, and TestRuntimePrivacy) could not run at all.
        Step("gate", make("gate"), sandboxed=False),
        Step("bundle-device-ios", make("bundle-device-ios"), sandboxed=False),  # Xcode, as in gate_hosts
        Step("bundle-device-android", make("bundle-device-android")),
        # The labs, as every other lab target runs: an emulator with its folder under scratch-root,
        # and a simulator with an Xcode build of its own.
        Step("android-bundle-state-lab", make("-o", "build", "android-bundle-state-lab"), sandboxed=False),
        Step("ios-bundle-state-lab", make("-o", "build", "ios-bundle-state-lab"), sandboxed=False),
        Step("bundle_products", UV + ["python", "scripts/bundle_products.py"]),
    ]


def dictation():
    steps = [step for step in gate() if step.name in ("test-go", "go vet")]
    return [*steps, Step("pad", ["node", str(UI_DIR / "jevons_test.mjs")], env=UI_ENV)]


def load():
    """The tests that have failed only on a busy machine, run on one made busy for the purpose (burners
    at normal priority on every core and more: scripts/synthetic_load.py). One lane: each of these wants
    the whole machine, and they must not be made busy by each other. Not part of the gate: it is slow
    by design, and it holds the machine for a quarter of an hour."""
    burn = PY + ["scripts/synthetic_load.py", "--burners", "128", "--"]
    return [
        Step("service under load", burn + PY + ["scripts/gotest_shards.py", "--race", "--shards", "16", "./service"], env={"GOWORK": "off"}, lane="load"),
        Step("ui under load", burn + PY + ["scripts/gate.py", "ui"], lane="load"),
        Step("ios vm under load", burn + make("-C", "ios", "vm-test"), lane="load"),
    ]


CHAINS = {"dictation": dictation, "load": load, "gate": gate, "check-source": check_source, "gate-hosts": gate_hosts, "bundle-state-gate": bundle_state_gate}


# composer_rules_test.mjs is 47 checks and two of them (a send, and finding the conversation, cut off
# at every host call in turn) are 90% of its 50 s. The file takes JEVONS_CHECKS_ONLY / JEVONS_CHECKS_SKIP,
# so the two and the rest run as three processes. Each says how many checks it ran of how many there are.
# The pad's Luau VM stops a call at 2.5 s by the clock alone, which on a machine at load 170 or more a
# healthy call can reach with 250 ms of work (applets_hostile_test.mjs failed 38 of 48 at once, cv 8369).
# The UI tests are not about that ceiling, so their VMs take a long one; time_limit_test.mjs, which is,
# asks for 2500 itself. Android and iOS test the ceiling on the pads' own VMs.
UI_ENV = {"JEVONS_VM_CLOCK_CEILING_MS": "60000"}
COMPOSER = "composer_rules_test.mjs"
COMPOSER_EXHAUSTIVE = ["a send cut off at any point", "finding the conversation survives being cut off anywhere"]
UI_LONGEST = ["voice_test.mjs", "jevons_test.mjs", "voice_rules_test.mjs"]  # 36 s, 22 s and 12 s of cpu; the other 41 files are a few seconds between them
# The UI test files print "FAIL  <check>" for a check that failed (and some exit non-zero after the last
# check, which a check written below the exit would escape). A line that starts so, in a file that exited 0, is a failure.
UI_FAILED_CHECK = re.compile(r"^FAIL\b", re.M)
COMPOSER_COUNT = re.compile(r"composer rules passed \((\d+) of (\d+) checks\)")


def composer_steps(path):
    only = [Step(f"{COMPOSER} [{part}]", ["node", str(path)], cwd=ROOT, env={**UI_ENV, "JEVONS_CHECKS_ONLY": part}, capture=True, fails_on=UI_FAILED_CHECK)
            for part in COMPOSER_EXHAUSTIVE]
    rest = Step(f"{COMPOSER} [the rest]", ["node", str(path)], cwd=ROOT, env={**UI_ENV, "JEVONS_CHECKS_SKIP": "|".join(COMPOSER_EXHAUSTIVE)}, capture=True, fails_on=UI_FAILED_CHECK)
    return [*only, rest]


def composer_accounted(steps):
    """Fault text if the three runs did not between them run every check once, else None."""
    counts = []
    for step in steps:
        found = COMPOSER_COUNT.search(step.output or "")
        if step.code == 0 and not found:
            return f"{step.name} passed without saying how many checks it ran"
        counts.append(tuple(map(int, found.groups())) if found else None)
    if any(c is None for c in counts):
        return None  # a failed run says why itself
    ran = [c[0] for c in counts]
    if len({c[1] for c in counts}) != 1:
        return f"{COMPOSER}: the three runs disagree on how many checks there are: {[c[1] for c in counts]}"
    if min(ran[:-1]) < 1 or sum(ran) != counts[0][1]:
        return f"{COMPOSER}: the runs ran {ran} checks of {counts[0][1]}; each exhaustive check must run once, in its own process, and nothing twice or not at all"
    return None


def ui(directory, jobs):
    files = sorted(Path(directory).glob("*_test.mjs"))
    if not files:
        print(f"== ui: no *_test.mjs files in {directory}: that is a failure, not a pass", flush=True)
        print("FAILED (1): no test files", flush=True)
        return [None]
    steps, split = [], []
    for f in files:
        if f.name == COMPOSER:
            split = composer_steps(f)
            steps.extend(split)
        else:
            steps.append(Step(f.name, ["node", str(f)], cwd=ROOT, env=UI_ENV, capture=True, fails_on=UI_FAILED_CHECK))
    # The longest first, so the one that takes longest starts at once and sets the floor, not the last to start.
    first = [*split, *(s for name in UI_LONGEST for s in steps if s.name == name)]
    steps = first + [s for s in steps if s not in first]
    bad = run_steps("ui", steps, jobs)
    fault = composer_accounted(split) if split else None
    if fault:
        print(f"== ui: {fault}", flush=True)
        print(f"FAILED (1): {COMPOSER} accounting", flush=True)
        bad = [*bad, None]
    return bad


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("chain", choices=[*CHAINS, "ui"])
    parser.add_argument("--dir", default=str(UI_DIR), help="ui: the folder of *_test.mjs files")
    # The UI files are independent processes: three for the composer rules, voice and jevons, the longest, run first.
    parser.add_argument("--jobs", type=int, default=int(os.environ.get("GATE_UI_JOBS", "6")), help="ui: files run side by side")
    args = parser.parse_args()
    if args.chain == "ui":
        bad = ui(args.dir, args.jobs)
    else:
        # The gate's steps share nothing that one of them writes (see gate()), so they run side by
        # side: GATE_JOBS=1 puts them back one after another.
        jobs = int(os.environ.get("GATE_JOBS", DEFAULT_GATE_JOBS)) if args.chain in ("gate", "dictation") else 1
        bad = run_steps(args.chain, CHAINS[args.chain](), jobs)
    sys.exit(1 if bad else 0)


if __name__ == "__main__":
    main()
