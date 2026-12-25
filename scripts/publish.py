# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Publish the clean jevons/live head: the service (with its bundle), or a pad build.

The one path `jevons mcp`'s publish tool runs, and a person can too. Each
component is built here, from this checkout, and only when it is a clean
checkout of jevons/live's head (install_pad.live_head): with several workers
publishing, a side-branch install undoes the others' work (AGENTS.md, "Pad
and owner-facing work").

    uv run --no-project scripts/publish.py service
    uv run --no-project scripts/publish.py android --hardware-id <ro.serialno>
    uv run --no-project scripts/publish.py ios --hardware-id <udid>

service builds and installs the service, whose executable carries the pad
bundle (make install-service). android and ios build for the live service's
own origin and publish through the pad's Spyder standing order
(install_pad.py --publish).

`jevons mcp` checks the commit out afresh and runs this there, with
--expect-head (refuse any other commit, and refuse again after the build if
jevons/live has moved on) and --remove-checkout (that checkout goes when this
ends, however it ends).
"""

import argparse
import os
import re
import signal
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "scripts"))

import install_pad  # noqa: E402

APK = ROOT / "android/app/build/outputs/apk/debug/app-debug.apk"
IOS_APP = ROOT / "build/apple/device/Build/Products/Debug-iphoneos/Jevons.app"
HARDWARE_ID = re.compile(r"^[A-Za-z0-9-]{4,64}$")
COMMIT = re.compile(r"^[0-9a-f]{40}$")
# The checkouts jevons mcp makes for one publish (mcpExportName in mcp_publish.go).
EXPORT = re.compile(r"^jevons-publish-[0-9a-f]{9}-[a-z0-9]{8,32}$")


def run(*args: str, env: dict | None = None) -> None:
    install_pad.say("run " + " ".join(args))
    subprocess.run(args, cwd=ROOT, env=env, check=True)


def remove_checkout(root: Path) -> None:
    """Remove the checkout made for this publish: only a linked worktree with such a name."""
    if not EXPORT.match(root.name) or not (root / ".git").is_file():
        raise SystemExit(f"not removed, for it is no publish's own checkout: {root}")
    common = subprocess.check_output(["git", "rev-parse", "--path-format=absolute", "--git-common-dir"], cwd=root, text=True).strip()
    os.chdir("/")
    subprocess.run(["git", "-C", common, "worktree", "remove", "--force", "--force", str(root)], check=True)
    install_pad.say(f"removed the checkout this was built in, {root}")


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("component", choices=("service", "android", "ios"))
    parser.add_argument("--hardware-id", help="the pad's Android ro.serialno or iOS UDID (android and ios)")
    parser.add_argument("--expect-head", metavar="COMMIT", help="publish this commit, in full, or nothing")
    parser.add_argument("--remove-checkout", action="store_true", help="remove this checkout at the end; jevons mcp's own only")
    args = parser.parse_args()
    if args.component == "service":
        if args.hardware_id:
            parser.error("the service takes no --hardware-id")
    elif not args.hardware_id or not HARDWARE_ID.match(args.hardware_id):
        parser.error(f"{args.component} needs --hardware-id, the pad's hardware id")

    if args.expect_head and not COMMIT.match(args.expect_head):
        parser.error("--expect-head is a full commit")
    if not args.remove_checkout:
        publish(args)
        return
    # A cancelled job ends here too, so that its checkout goes.
    signal.signal(signal.SIGTERM, lambda *_: sys.exit("cancelled"))
    try:
        publish(args)
    finally:
        remove_checkout(ROOT)


def publish(args: argparse.Namespace) -> None:
    head, count = install_pad.live_head(args.expect_head)
    install_pad.say(f"publishing {args.component} from jevons/live {head[:9]} (build {count})")
    if args.component == "service":
        run("make", "install-service")
        return
    env = dict(os.environ, JEVONS_ORIGIN=install_pad.live_origin())
    if args.component == "android":
        run("make", "-C", "android", "build", env=env)
        install_pad.live_head(head)
        install_pad.publish_android(args.hardware_id, APK)
    else:
        run("make", "-C", "ios", "device", env=env)
        install_pad.live_head(head)
        install_pad.publish_ios(args.hardware_id, IOS_APP)


if __name__ == "__main__":
    main()
