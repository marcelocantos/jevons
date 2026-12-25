# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""The update drill starts by itself only when the owner can watch it."""

import unittest
from unittest.mock import patch

import fold_update_drill as drill

PRESENT, AWAY = {"state": "present"}, {"state": "away"}
READY = {"connected": True, "front": True, "kept": {"topic_card": "", "scroll": '{"id":"m1"}'}}


class Service:
    """The service's answers, by command; each list is used up one answer a call, the last one standing."""

    def __init__(self, presence, view):
        self.answers = {"presence": list(presence), "pad": list(view)}
        self.notices = []

    def __call__(self, *args):
        if args[0] == "notify":
            self.notices.append(args[1])
            return {}
        answers = self.answers[args[0]]
        return answers.pop(0) if len(answers) > 1 else answers[0]


class WhenPresent(unittest.TestCase):
    def watch(self, service, wait=60):
        clock = [0.0]

        def sleep(seconds):
            clock[0] += seconds

        with patch.object(drill, "service", service), patch.object(drill.time, "sleep", sleep), \
                patch.object(drill.time, "monotonic", lambda: clock[0]), patch.object(drill, "say", lambda *_: None):
            drill.wait_until_watching(wait, 20)
        return clock[0]

    def test_each_reason_the_owner_could_not_watch(self):
        for presence, view, why in [
            (AWAY, READY, "the owner is not at the Mac"),
            ({"state": "unknown"}, READY, "the owner is not at the Mac"),
            (PRESENT, {**READY, "front": False}, "Jevons is not in front on the Fold"),
            (PRESENT, {**READY, "connected": False}, "Jevons is not in front on the Fold"),
            (PRESENT, {**READY, "kept": {"topic_card": "lunch", "scroll": "x"}}, "a card is open on the Fold"),
            (PRESENT, {**READY, "kept": {"topic_card": "", "scroll": ""}}, "the Fold's chat is at its end, not scrolled up"),
            (PRESENT, {"connected": True, "front": True}, "the Fold's chat is at its end, not scrolled up"),
            (PRESENT, READY, ""),
        ]:
            with patch.object(drill, "service", Service([presence], [view])):
                self.assertEqual(drill.not_watching(), why)

    def test_it_goes_ahead_once_they_are_there_and_tells_the_fold_first(self):
        service = Service([AWAY, AWAY, PRESENT], [READY])
        waited = self.watch(service)
        self.assertEqual(service.notices, ["raise"])
        self.assertEqual(waited, 2 + 2 + 20)

    def test_an_owner_who_never_comes_gets_no_notice_and_no_install(self):
        service = Service([AWAY], [READY])
        with self.assertRaisesRegex(drill.Failed, "nothing was installed.*the owner is not at the Mac"):
            self.watch(service, wait=10)
        self.assertEqual(service.notices, [])

    def test_an_owner_who_moved_on_during_the_countdown_is_waited_for_again(self):
        # Ready, then a card opened during the countdown, then ready through the next one.
        card = {**READY, "kept": {"topic_card": "lunch", "scroll": "x"}}
        service = Service([PRESENT], [READY, card, card, READY])
        self.watch(service)
        self.assertEqual(service.notices, ["raise", "clear", "raise"])


if __name__ == "__main__":
    unittest.main()
