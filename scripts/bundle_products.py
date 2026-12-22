# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0
"""Check linked products, including the Xcode debug dylib that holds the app code."""
import os
import re
import subprocess
import zipfile
from pathlib import Path

tools = max((Path(os.getenv("ANDROID_HOME", Path.home() / "Library/Android/sdk")) / "build-tools").glob("[0-9]*"),
            key=lambda path: path.name)
domains = {"root", "file", "database", "sharedpref", "external",
           "device_root", "device_file", "device_database", "device_sharedpref"}


def android(apk, lab):
    dex = subprocess.check_output([tools / "dexdump", apk], text=True, errors="replace")
    config = dex.split("Class descriptor  : 'Lcom/canticode/jevons/BuildConfig;'")[1].split("Class #")[0]
    assert re.search(r"name\s+: 'LAB'\s+type\s+: 'Z'\s+access[^\n]*\s+value\s+: " + str(lab).lower(), config), "BuildConfig.LAB"
    with zipfile.ZipFile(apk) as z:
        assert any(b"lab_hold" in z.read(f) for f in z.namelist() if f.endswith(".dex")) == lab, "lab intent"
    if lab:
        return

    def xml(name):
        return subprocess.check_output([tools / "aapt", "dump", "xmltree", apk, name], text=True)

    manifest = xml("AndroidManifest.xml")
    assert re.search(r"android:allowBackup.*0x0$", manifest, re.M)
    resource = re.search(r"android:dataExtractionRules.*=@(0x[\da-f]+)", manifest)
    assert resource, "missing data extraction rules"
    resources = subprocess.check_output([tools / "aapt", "dump", "resources", apk], text=True)
    assert re.search(r"resource " + resource[1] + r" .*:xml/extraction:", resources)
    rules = xml("res/xml/extraction.xml")
    for section in ("cloud-backup", "device-transfer"):
        excludes = rules.split("E: " + section + " ")[1].split("E: device-transfer")[0].split("E: exclude ")[1:]
        assert len(excludes) == len(domains)
        assert {re.search('domain="([^"]+)"', item)[1] for item in excludes if 'path="."' in item} == domains


def ios(app, lab):
    images = [app / "Jevons", *app.glob("*.debug.dylib")]
    names = subprocess.check_output(["xcrun", "nm", *images], text=True)
    assert ("SimLab" in names) == lab and "MacLab" not in names, app


if __name__ == "__main__":
    android(Path("android/app/build/outputs/apk/debug/app-debug.apk"), False)
    android(Path("android/app/build-lab/outputs/apk/debug/app-debug.apk"), True)
    ios(Path("build/apple/bundle-device/Build/Products/Debug-iphoneos/Jevons.app"), False)
    ios(Path("build/simlab/Build/Products/Debug-iphonesimulator/Jevons.app"), True)
    print("Verified product and lab executables and Android backup and transfer policy")
