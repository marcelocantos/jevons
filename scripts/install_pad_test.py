# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""An owner's install refuses a build aimed anywhere but the live service."""

from pathlib import Path
import contextlib
import hashlib
import io
import json
import os
import plistlib
import shutil
import subprocess
import tempfile
import unittest
from unittest.mock import patch
import zipfile

import install_pad
import sandbox


LIVE = "https://mac.example.ts.net:13741"
VERIFY = "https://verify.jevons.invalid"
FAMILY = "https://share-relay.open-share-host.workers.dev"


def apk_with(*urls: str) -> Path:
    directory = Path(tempfile.mkdtemp())
    path = directory / "build.apk"
    blob = b"prefix " + b" ".join(url.encode() for url in urls) + b" suffix"
    with zipfile.ZipFile(path, "w") as package:
        package.writestr("classes.dex", blob)
    return path


def app_with(url: str) -> Path:
    directory = Path(tempfile.mkdtemp())
    app = directory / "Jevons.app"
    app.mkdir()
    with open(app / "Info.plist", "wb") as f:
        plistlib.dump({"JevonsOrigin": url, "CFBundleIdentifier": "com.canticode.jevons"}, f)
    return app


HEAD = ("a" * 9 + "b" * 31, 508)  # the live head and its build number; version 1.5.8
OLD = "c" * 40


def ios_app(commit=HEAD[0], version="1.5.8", key=b"AIza-not-a-real-key\n", bundle="com.canticode.jevons",
            url=LIVE) -> Path:
    directory = Path(tempfile.mkdtemp())
    app = directory / "Jevons.app"
    app.mkdir()
    with open(app / "Info.plist", "wb") as f:
        plistlib.dump({"JevonsOrigin": url, "CFBundleIdentifier": bundle,
                       "JevonsAppCommit": commit, "CFBundleVersion": version}, f)
    if key is not None:
        (app / "MapsKey").write_bytes(key)
    return app


def live_apk() -> Path:
    path = apk_with(LIVE)
    with zipfile.ZipFile(path, "a") as package:
        package.writestr("classes2.dex", HEAD[0][:9].encode() + b"\0")
    return path


def setUpModule():
    # The installer removes the builds it no longer keeps.
    sandbox.require()


class InstallOriginTest(unittest.TestCase):
    def test_a_verification_apk_is_refused(self):
        with self.assertRaises(SystemExit) as refused:
            install_pad.require_live_origin(apk_with(VERIFY), LIVE)
        self.assertIn(VERIFY, str(refused.exception))
        self.assertIn("not the live service", str(refused.exception))

    def test_a_verification_ios_app_is_refused(self):
        with self.assertRaises(SystemExit) as refused:
            install_pad.require_live_origin(app_with(VERIFY), LIVE)
        self.assertIn(VERIFY, str(refused.exception))

    def test_the_live_origin_is_accepted(self):
        self.assertEqual(install_pad.require_live_origin(apk_with(LIVE), LIVE), LIVE)
        self.assertEqual(install_pad.require_live_origin(app_with(LIVE), LIVE), LIVE)

    def test_an_extension_that_bakes_another_origin_is_refused(self):
        app = app_with(LIVE)
        appex = app / "PlugIns" / "JevonsNotify.appex"
        appex.mkdir(parents=True)
        with open(appex / "Info.plist", "wb") as f:
            plistlib.dump({"JevonsOrigin": VERIFY}, f)
        with self.assertRaises(SystemExit) as refused:
            install_pad.require_live_origin(app, LIVE)
        self.assertIn("JevonsNotify.appex", str(refused.exception))
        with open(appex / "Info.plist", "wb") as f:
            plistlib.dump({"JevonsOrigin": LIVE}, f)
        self.assertEqual(install_pad.require_live_origin(app, LIVE), LIVE)

    def test_the_location_family_host_is_not_a_second_service_origin(self):
        self.assertEqual(install_pad.require_live_origin(apk_with(LIVE, FAMILY), LIVE), LIVE)

    def test_play_services_attribution_is_not_a_second_service_origin(self):
        self.assertEqual(
            install_pad.require_live_origin(apk_with(LIVE, "https://plus.google.com"), LIVE), LIVE)

    def test_a_lab_origin_is_refused(self):
        with self.assertRaises(SystemExit):
            install_pad.require_live_origin(apk_with("http://127.0.0.1:17469"), LIVE)


class PublicationTest(unittest.TestCase):
    def test_retention_skips_open_files_and_withdrawal_checks_revision(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            service, spyder = root / "service", root / "order"
            build = root / "build.apk"
            build.write_bytes(b"clean")
            def publish(n):
                return install_pad.publish_both(service, spyder, build, f"{n:09x}", n)
            first = publish(1)
            with first.open("rb"):
                for n in range(2, 6):
                    publish(n)
                self.assertTrue(first.exists())
            last = publish(6)
            for directory in (service, spyder):
                self.assertEqual(sorted(p.name for p in directory.glob("*.apk")),
                                 [f"jevons-debug-{n:09x}.apk" for n in range(3, 7)])
            with self.assertRaises(SystemExit):
                install_pad.withdraw(service, spyder, "000000005")
            self.assertTrue(last.exists())
            install_pad.withdraw(service, spyder, "000000006")
            self.assertFalse(last.exists())
            self.assertFalse((service / "current.json").exists())
            self.assertTrue((service / last.name).exists())

    def test_both_paths_use_the_original_bytes_and_time(self):
        with tempfile.TemporaryDirectory() as tmp:
            directory = Path(tmp)
            build = directory / "build.apk"
            build.write_bytes(b"clean")
            rev = "abcdef123"
            spyder = directory / "standing-order"
            target = install_pad.publish_both(directory, spyder, build, rev, 7)
            self.assertTrue(target.samefile(directory / target.name))
            selector = directory / "current.json"
            first = json.loads(selector.read_text())
            self.assertEqual(first["sha256"], hashlib.sha256(target.read_bytes()).hexdigest())
            self.assertEqual(first["version"], 7)
            self.assertEqual(first["size"], 5)
            self.assertEqual(target.name, "jevons-debug-abcdef123.apk")
            build.write_bytes(b"rebuilt")
            install_pad.publish_both(directory, spyder, build, rev, 7)
            self.assertEqual(first, json.loads(selector.read_text()))
            self.assertEqual(target.read_bytes(), b"clean")
            for version in [6, 7]:
                with self.assertRaises(SystemExit):
                    install_pad.publish_files(directory, build, "abcdef124", version)
            self.assertEqual(first, json.loads(selector.read_text()))


class LiveBuildTest(unittest.TestCase):
    """An artifact is installed only if it is the live head, whatever starts on a pad."""

    def refused(self, build, *needles):
        with self.assertRaises(SystemExit) as refused:
            install_pad.require_live_build(build, HEAD)
        for needle in needles:
            self.assertIn(needle, str(refused.exception))
        self.assertNotIn("AIza", str(refused.exception))

    def test_the_live_head_with_its_key_is_proved(self):
        self.assertEqual(install_pad.require_live_build(ios_app(), HEAD), ("a" * 9, "1.5.8"))

    def test_the_previous_bundle_is_refused(self):
        # The iPad once got the bundle before the map, and the deploy still said it had worked.
        self.refused(ios_app(commit=OLD, version="1.4.91"), "ccccccccc", "aaaaaaaaa")

    def test_a_bundle_whose_number_is_not_the_heads_is_refused(self):
        self.refused(ios_app(version="1.4.91"), "1.4.91", "1.5.8")

    def test_a_bundle_with_no_or_empty_maps_key_is_refused(self):
        self.refused(ios_app(key=None), "MapsKey")
        self.refused(ios_app(key=b" \n"), "MapsKey")

    def test_another_app_is_refused(self):
        self.refused(ios_app(bundle="com.example.other"), "com.example.other")

    def test_an_apk_is_held_to_the_same_head(self):
        with patch.object(install_pad, "apk_version", return_value=508):
            self.assertEqual(install_pad.require_live_build(live_apk(), HEAD), ("a" * 9, "508"))
            self.refused(apk_with(LIVE), "aaaaaaaaa")
        with patch.object(install_pad, "apk_version", return_value=507):
            self.refused(live_apk(), "version")

    def test_a_dirty_or_other_checkout_has_no_head(self):
        with patch.object(install_pad, "live_checkout", side_effect=install_pad.InstallRefused("why")):
            with self.assertRaises(SystemExit):
                install_pad.live_head()

    def test_only_the_expected_head_is_published(self):
        with (patch.object(install_pad, "live_checkout", return_value=HEAD[0]),
              patch.object(install_pad, "build_number", return_value=HEAD[1])):
            self.assertEqual(install_pad.live_head(HEAD[0]), HEAD)
            with self.assertRaisesRegex(SystemExit, "not bbbbbbbbb"):
                install_pad.live_head("b" * 40)


class SpyderDeployTest(unittest.TestCase):
    REPORT = json.dumps({"bundle_id": "com.canticode.jevons", "pid": 33099, "replaced": True})

    def deploy(self, build, run_result=None):
        run_result = run_result or subprocess.CompletedProcess([], 0, stdout=self.REPORT)
        with (patch.object(install_pad, "live_origin", return_value=LIVE),
              patch.object(install_pad, "live_head", return_value=HEAD),
              patch.object(install_pad, "wait_for_dictation") as wait,
              patch.object(install_pad, "apk_version", return_value=508),
              patch.object(subprocess, "run", return_value=run_result) as run):
            install_pad.deploy("hardware-id", build)
        wait.assert_called_once()
        return run

    def test_deploys_both_artifact_types_through_spyder(self):
        for build in (live_apk(), ios_app()):
            with self.subTest(build=build):
                run = self.deploy(build)
                self.assertEqual(run.call_args.args[0], [
                    "spyder", "deploy_app", "--device", "hardware-id", "--path", str(build.resolve())])

    def test_a_stale_bundle_never_reaches_spyder(self):
        with (patch.object(subprocess, "run") as run, self.assertRaises(SystemExit)):
            with (patch.object(install_pad, "live_origin", return_value=LIVE),
                  patch.object(install_pad, "live_head", return_value=HEAD)):
                install_pad.deploy("hardware-id", ios_app(commit=OLD, version="1.4.91"))
        run.assert_not_called()

    def test_the_report_names_the_pad_revision_and_process(self):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.deploy(ios_app())
        for text in ("aaaaaaaaa", "1.5.8", "hardware-id", "pid 33099"):
            self.assertIn(text, out.getvalue())

    def test_success_with_no_running_process_is_not_success(self):
        with self.assertRaises(SystemExit):
            self.deploy(ios_app(), subprocess.CompletedProcess([], 0, stdout="{}"))
        with self.assertRaises(SystemExit):
            self.deploy(ios_app(), subprocess.CompletedProcess([], 0, stdout=""))

    def test_resume_is_a_single_guarded_launch_after_the_matching_install(self):
        build = Path("/builds/jevons-debug-123.apk")
        status = {"state": "installed", "build": str(build)}
        with (patch.object(subprocess, "check_output", return_value="[]") as listing,
              patch.object(subprocess, "run") as run):
            for other in (dict(status, state="installing"), dict(status, state="failed"),
                          dict(status, build="other.apk"), dict(status, state="up to date", detail="newer")):
                self.assertFalse(install_pad.resume_after_install("device", build, other))
            run.assert_not_called()
            self.assertTrue(install_pad.resume_after_install("device", build, status))
            listing.return_value = ('[{"device_id":"device","state":"waiting","when":"usable",'
                                    '"params":{"launch":"com.canticode.jevons"}}]')
            self.assertTrue(install_pad.resume_after_install("device", build, status))
            run.assert_called_once_with([
                "spyder", "pending", "add", "device", "--when", "usable",
                "--launch", "com.canticode.jevons", "--check", "is_running",
                "--note", "Resume Jevons after " + build.name], check=True)

    def test_refuses_wrong_origin_before_contacting_spyder(self):
        with (patch.object(install_pad, "live_origin", return_value=LIVE),
              patch.object(subprocess, "run") as run,
              self.assertRaises(SystemExit)):
            install_pad.deploy("hardware-id", apk_with(VERIFY))
        run.assert_not_called()

    def test_propagates_spyder_failure(self):
        with self.assertRaises(SystemExit) as failed:
            self.deploy(ios_app(), subprocess.CompletedProcess([], 7, stdout=""))
        self.assertEqual(failed.exception.code, 7)


class PublishIosTest(unittest.TestCase):
    ORDER = lambda target, status=None: json.dumps([{
        "bundle_id": "com.canticode.jevons", "source": {"glob": str(target)},
        "devices": [{"id": "pad", "alias": "Pippa", "platform": "ios"}],
        "status": {"Pippa": status or {"state": "blocked", "detail": "locked behind a passcode",
                                       "build": str(target)}}}])

    def publish(self, build, stage, head=HEAD, order=ORDER):
        def run(cmd, **kw):
            if cmd[0] == "ditto":
                shutil.copytree(cmd[1], cmd[2], symlinks=True)
            return subprocess.CompletedProcess(cmd, 0, stdout="", stderr="")
        with (patch.object(install_pad, "live_origin", return_value=LIVE),
              patch.object(install_pad, "wait_for_dictation") as wait,
              patch.object(install_pad, "team_of", return_value="TEAM123456"),
              patch.object(subprocess, "check_output", return_value=order(stage / "Jevons.app")),
              patch.object(subprocess, "run", side_effect=run)):
            install_pad.publish_ios("pad", build, head, stage)
            wait.assert_called_once()

    def test_the_new_bundle_replaces_the_staged_one_whole(self):
        stage = Path(tempfile.mkdtemp())
        old = ios_app(commit=OLD, version="1.4.91", key=b"AIza-old\n")
        shutil.copytree(old, stage / "Jevons.app")
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            self.publish(ios_app(), stage)
        staged = plistlib.loads((stage / "Jevons.app/Info.plist").read_bytes())
        self.assertEqual(staged["JevonsAppCommit"], HEAD[0])
        self.assertEqual((stage / "Jevons.app/MapsKey").read_bytes(), b"AIza-not-a-real-key\n")
        self.assertTrue((stage / ("Jevons-" + "a" * 9 + ".app")).is_dir())
        self.assertEqual([p.name for p in stage.iterdir() if p.name.startswith(".stage-")], [])
        for text in ("aaaaaaaaa", "1.5.8", "com.canticode.jevons", "TEAM123456", "MapsKey present", "next unlock"):
            self.assertIn(text, out.getvalue())
        self.assertNotIn("AIza", out.getvalue())

    def test_a_stale_bundle_leaves_the_staged_one_alone(self):
        stage = Path(tempfile.mkdtemp())
        shutil.copytree(ios_app(commit=OLD, version="1.4.91"), stage / "Jevons.app")
        with self.assertRaises(SystemExit):
            self.publish(ios_app(commit=OLD, version="1.4.91"), stage)
        staged = plistlib.loads((stage / "Jevons.app/Info.plist").read_bytes())
        self.assertEqual(staged["JevonsAppCommit"], OLD)

    def test_a_pad_without_an_ios_order_for_this_directory_is_refused(self):
        stage = Path(tempfile.mkdtemp())
        with self.assertRaises(SystemExit) as refused:
            self.publish(ios_app(), stage, order=lambda target, status=None: "[]")
        self.assertIn("standing order", str(refused.exception))
        self.assertFalse((stage / "Jevons.app").exists())

    def test_only_three_predecessors_are_kept(self):
        stage = Path(tempfile.mkdtemp())
        for n in range(6):
            path = stage / f"Jevons-{n:09x}.app"
            path.mkdir()
            os.utime(path, (1000 + n, 1000 + n))
        self.publish(ios_app(), stage)
        self.assertEqual(sorted(p.name for p in stage.glob("Jevons-*.app")),
                         sorted(["Jevons-" + "a" * 9 + ".app"] + [f"Jevons-{n:09x}.app" for n in (3, 4, 5)]))


if __name__ == "__main__":
    unittest.main()
