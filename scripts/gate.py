# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Run every step of a check chain, then say which failed.

One failing check never hides the others (the gate had been red for days on one UI test, and
because make stops at the first failing step, nothing after it ran: the record was of a commit
that was otherwise green, and so was no evidence). A chain here runs every step whatever fails,
prints the failing step's own output where it happened, closes with a summary, and exits
non-zero if anything failed. The last line of a failing run is `FAILED (n): a; b`.

    gate.py gate | check-source | gate-hosts | bundle-state-gate
    gate.py ui [--dir DIR] [--jobs N]     every *_test.mjs in the pad's Luau test folder

A step that cannot even start (the tool is missing) is a failure too, never a skip.
"""

import argparse
from concurrent.futures import ThreadPoolExecutor
import os
from pathlib import Path
import subprocess
import sys
import time

ROOT = Path(__file__).resolve().parents[1]
UI_DIR = ROOT / "internal" / "webpad" / "luau"
VERIFY_ORIGIN = "https://verify.jevons.invalid"
UV = ["uv", "run", "--no-project"]
PY = UV + ["python", "-B"]


class Step:
    def __init__(self, name, argv, cwd=ROOT, env=None):
        self.name, self.argv, self.cwd, self.env = name, list(argv), cwd, env or {}
        self.seconds = 0.0
        self.code = None
        self.output = None

    def run(self, capture=False):
        """Run it; `code` is the exit status (127 if it could not start)."""
        began = time.monotonic()
        env = dict(os.environ, **self.env)
        try:
            done = subprocess.run(self.argv, cwd=self.cwd, env=env, stdin=subprocess.DEVNULL,
                                  stdout=subprocess.PIPE if capture else None,
                                  stderr=subprocess.STDOUT if capture else None, text=True)
            self.code = done.returncode
            self.output = done.stdout
        except OSError as e:
            self.code, self.output = 127, f"cannot start {self.argv[0]}: {e}\n"
            if not capture:
                print(self.output, end="", flush=True)
        self.seconds = time.monotonic() - began
        return self


def run_steps(title, steps, jobs=1):
    """Every step runs. Returns the steps that failed, in the order they were given."""
    began = time.monotonic()
    if jobs <= 1:
        for step in steps:
            print(f"== {title}: {step.name}", flush=True)
            step.run()
            print(f"== {title}: {step.name}: {'ok' if step.code == 0 else f'FAILED (exit {step.code})'} in {step.seconds:.1f}s", flush=True)
    else:
        # Independent steps side by side, each one's words printed together when it ends.
        with ThreadPoolExecutor(max_workers=jobs) as pool:
            futures = [pool.submit(lambda s=s: s.run(capture=True)) for s in steps]
            for step, future in zip(steps, futures):
                future.result()
                print(f"== {title}: {step.name}: {'ok' if step.code == 0 else f'FAILED (exit {step.code})'} in {step.seconds:.1f}s", flush=True)
                if step.output:
                    print(step.output, end="" if step.output.endswith("\n") else "\n", flush=True)
    bad = [s for s in steps if s.code != 0]
    print(f"== {title} summary: {len(steps) - len(bad)} of {len(steps)} passed in {time.monotonic() - began:.1f}s", flush=True)
    for step in steps:
        print(f"  {'ok    ' if step.code == 0 else 'FAILED'}  {step.name}  ({step.seconds:.1f}s)", flush=True)
    if bad:
        print(f"FAILED ({len(bad)}): " + "; ".join(s.name for s in bad), flush=True)
    return bad


def make(*args):
    return ["make", *args]


def check_source():
    return [Step(name, UV + ["scripts/check.py", name]) for name in ("source", "storage", "clocks", "voice-audio", "logs")]


def gate():
    internal = ROOT / "internal"
    scripts = ["install_service_test", "schema_rollback_test", "install_pad_test", "check_logs_test", "android_early_tap_test", "gate_test"]
    return [
        Step("build", make("build")),
        Step("test-service", make("test-service")),
        Step("test-race", make("test-race")),
        Step("test-ui", make("test-ui")),
        Step("test-relay", make("test-relay")),
        Step("check-source", make("check-source")),
        Step("go vet", ["go", "vet", "./..."], cwd=internal, env={"GOWORK": "off"}),
        *[Step(name, PY + [f"scripts/{name}.py"]) for name in scripts],
        Step("android test", make("-C", "android", "test"), env={"JEVONS_ORIGIN": VERIFY_ORIGIN}),
        Step("ios test", make("-C", "ios", "test")),
    ]


def gate_hosts():
    # Signed artifacts here are for inspection. Only the lab products may run.
    env = {"JEVONS_ORIGIN": VERIFY_ORIGIN}
    return [
        Step("gate", make("gate"), env=env),
        Step("android build and test", make("-C", "android", "build", "test"), env=env),
        Step("android lab", make("-C", "android", "lab", "LAB_ORIGIN=http://127.0.0.1:17777"), env=env),
        Step("android build (live origin restored)", make("-C", "android", "build"), env=env),
        Step("ios build", make("-C", "ios", "build"), env=env),
        Step("ios device", make("-C", "ios", "device"), env=env),
        Step("ios simulator", make("-C", "ios", "simulator"), env=env),
        Step("ios test", make("-C", "ios", "test"), env=env),
        Step("packages", UV + ["scripts/check.py", "packages"], env=env),
    ]


def bundle_state_gate():
    return [
        Step("gate", make("gate")),
        Step("bundle-device-ios", make("bundle-device-ios")),
        Step("bundle-device-android", make("bundle-device-android")),
        Step("android-bundle-state-lab", make("-o", "build", "android-bundle-state-lab")),
        Step("ios-bundle-state-lab", make("-o", "build", "ios-bundle-state-lab")),
        Step("bundle_products", UV + ["python", "scripts/bundle_products.py"]),
    ]


def dictation():
    steps = [step for step in gate() if step.name in ("test-service", "test-race", "go vet")]
    return [*steps, Step("pad", ["node", str(UI_DIR / "jevons_test.mjs")])]


CHAINS = {"dictation": dictation, "gate": gate, "check-source": check_source, "gate-hosts": gate_hosts, "bundle-state-gate": bundle_state_gate}


def ui(directory, jobs):
    files = sorted(Path(directory).glob("*_test.mjs"))
    if not files:
        print(f"== ui: no *_test.mjs files in {directory}: that is a failure, not a pass", flush=True)
        print("FAILED (1): no test files", flush=True)
        return [None]
    return run_steps("ui", [Step(f.name, ["node", str(f)], cwd=ROOT) for f in files], jobs)


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("chain", choices=[*CHAINS, "ui"])
    parser.add_argument("--dir", default=str(UI_DIR), help="ui: the folder of *_test.mjs files")
    # The UI files are independent processes, and their slowest (the composer rules, ~30 s) sets the floor.
    parser.add_argument("--jobs", type=int, default=int(os.environ.get("GATE_UI_JOBS", "4")), help="ui: files run side by side")
    args = parser.parse_args()
    if args.chain == "ui":
        bad = ui(args.dir, args.jobs)
    else:
        bad = run_steps(args.chain, CHAINS[args.chain]())
    sys.exit(1 if bad else 0)


if __name__ == "__main__":
    main()
