# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""A fingerprint approval is one step: the words and the fingerprint on one screen, never a
Confirm step before it (owner, 2026-12-24). Each host has one way to the biometric, and its
screen has no button that approves. This fails when a path shows a Confirm, or when a biometric
is asked for anywhere but that one way, so a new path cannot bring the step back."""

import re
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
ANDROID = ROOT / "android/app/src/main/java"
IOS = ROOT / "ios/Jevons"
BUNDLE = ROOT / "internal/padmod/bundle"


def code(path):
    """The file without its comments, which may name what it no longer does."""
    text = path.read_text()
    # Only comments that start a line: a string such as "image/*" opens none.
    text = re.sub(r"(?ms)^\s*/\*.*?\*/", "", text)
    return re.sub(r"(?m)^\s*(//|--).*$", "", text)


def holding(folder, suffixes, pattern):
    return sorted(p.name for p in folder.rglob("*") if p.suffix in suffixes and re.search(pattern, code(p)))


class OneStepTest(unittest.TestCase):
    def test_android_asks_for_the_fingerprint_in_one_place(self):
        found = holding(ANDROID, {".java", ".kt"}, r"BiometricPrompt|FingerprintManager|createConfirmDeviceCredentialIntent")
        self.assertEqual(["StepUp.java"], found)
        self.assertEqual(1, code(ANDROID / "com/canticode/jevons/StepUp.java").count(".authenticate("))
        # The one place is reached only from the one screen's gate.
        self.assertEqual(1, len(re.findall(r"\bprompt\(context, challenge", code(ANDROID / "com/canticode/jevons/StepUp.java"))))

    def test_apple_asks_for_the_biometric_in_one_place(self):
        found = holding(IOS, {".swift", ".m", ".mm"}, r"evaluatePolicy\(|evaluateAccessControl\(")
        # HostSurface's is host.authenticate, "is this the owner": it signs nothing and approves
        # nothing, and no module of the pad's calls it (below).
        self.assertEqual(["HostSurface.swift", "StepUp.swift"], found)
        self.assertEqual(1, code(IOS / "Device/HostSurface.swift").count("evaluatePolicy(policy,"))
        self.assertEqual(1, code(IOS / "Pad/StepUp.swift").count("try await context.evaluatePolicy("))
        self.assertEqual([], holding(BUNDLE, {".luau"}, r"\b(?:h|host)\.authenticate\b"))

    def test_the_android_screen_has_cancel_and_nothing_that_approves(self):
        screen = code(ANDROID / "com/canticode/jevons/StepUpConfirm.java")
        show = screen[screen.index("static boolean show("):screen.index("static void showKey(")]
        self.assertEqual(1, len(re.findall(r"new (?:\w+\.)*(?:Button|ImageButton)\(", show)))
        self.assertIn('cancel.setText("Cancel")', show)
        self.assertEqual(1, show.count("setOnClickListener"))
        self.assertNotRegex(show, r'"[^"]*\b(Continue|Confirm)\b[^"]*"')

    def test_the_apple_sheet_has_cancel_and_nothing_that_approves(self):
        source = code(IOS / "Pad/StepUp.swift")
        sheet = source[source.index("final class StepUpSheet"):]
        self.assertEqual(1, len(re.findall(r"UIButton\b(?!\.)", sheet)))
        self.assertEqual(1, sheet.count("addAction"))
        self.assertNotRegex(sheet, r'title = "[^"]*\b(Continue|Confirm)\b')
        self.assertNotIn("Button", code(IOS / "Pad/StepUpChallenge.swift"))

    def test_the_android_prompt_asks_to_confirm_a_face_and_nothing_else(self):
        # A face matches with no act; the system's confirmation applies to it and to no
        # fingerprint, so a fingerprint stays one step.
        self.assertIn(".setConfirmationRequired(true)", code(ANDROID / "com/canticode/jevons/StepUp.java"))

    def test_every_prompt_waits_out_the_pause(self):
        # A screen that is up has not been read. No action and no layout is exempt: the pause
        # takes no argument that could say otherwise, and Gate.ready asks for it.
        android = code(ANDROID / "com/canticode/jevons/StepUpConfirm.java")
        self.assertIn("return visible() && settled;", android)
        self.assertIn("static long settleMs(boolean lab, long knob)", android)

    def test_the_owners_tap_is_an_approval_buttons_own_click(self):
        # A click is what touch, a keyboard and a screen reader all make and a module cannot. A
        # finger lifting off the screen is none of those, so no host counts one; nor is a click
        # on any button that is not marked as one that asks for the fingerprint.
        self.assertEqual(["PadViews.java"], holding(ANDROID, {".java"}, r"\bStepUp\.clicked\("))
        views = code(ANDROID / "com/canticode/jevons/PadViews.java")
        self.assertEqual(1, views.count("StepUp.clicked("))
        self.assertRegex(views, r"if \(approval\)\s+StepUp\.clicked\(\);")
        self.assertIn('boolean approval = yes(n.get("fingerprint"));', views)
        self.assertNotRegex(code(ANDROID / "com/canticode/jevons/StepUp.java"), r"\btouches\.click\([^;]*getEventTime")
        self.assertEqual(["ViewTree.swift"], holding(IOS, {".swift"}, r"\bStepUp\.tapped\("))
        tree = code(IOS / "Pad/ViewTree.swift")
        self.assertEqual(1, tree.count("StepUp.tapped("))
        self.assertRegex(tree, r'n\.bool\("fingerprint"\)')

    def test_the_pad_reaches_the_signer_in_one_place_with_no_confirm_of_its_own(self):
        self.assertEqual(["stepup.luau"], holding(BUNDLE, {".luau"}, r"h\.step_up_sign|host\.step_up_sign"))


if __name__ == "__main__":
    unittest.main()
