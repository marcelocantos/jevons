# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""A silent iPad lab: a plain send and reply settle, and cards leave a reader in place."""

import argparse
import json
import os
from pathlib import Path
import selectors
import signal
import subprocess
import tempfile
import time
from contextlib import contextmanager
from dataclasses import dataclass
from uuid import UUID, uuid4

from android_early_tap import Unreadable
from ios_composer_journey import APP, ROOT, Journey, newest

WORDS = "Please keep me posted."
REPLY = "I’ll keep that in the notes."
CARD = "A card tall enough to give the transcript less space while its details are shown"
DETAIL = "The card keeps its full detail."
TALL = "\n\n".join(f"Paragraph {n}. A long reply gives the reader more than a screen of text." for n in range(1, 55))
MORE = "\n\n".join(f"Added paragraph {n}. The text already on screen stays in place." for n in range(1, 13))
FULL_CARD_GROWTH = 250  # Enough to distinguish a full card from a chip on the iPad.
READ_STEP = 240
ROOM_BELOW_READER = 60  # A reader who moves down inside the reply must still be away from its bottom.
ASSISTANT_INSET = 44
CARD_READER_GAP = 1300  # Leave room to keep the offset when three full cards disappear at once.
EPSILON = 2  # UIKit coordinates are in points; allow pixel rounding at both edges.
QUIET_FRAMES = 12
OBSERVATION = 2.0  # The reported bounce lasted seconds. Keep sampling after the first landing.


@dataclass(frozen=True)
class Frame:
    at: float
    offset: float
    content: float
    top: float
    height: float
    seen: float

    @property
    def gap(self):
        return self.content - self.height - self.offset

    @property
    def origin(self):
        return self.top - self.offset

    @property
    def bottom(self):
        return self.top + self.height


class TranscriptJourney(Journey):
    def boot(self):
        kind = newest("devicetypes", lambda d: d["name"] == self.args.device)
        runtime = newest("runtimes", lambda r: r["name"].startswith("iOS"))
        created = self.simctl("create", "jevons-transcript", kind, runtime).stdout.strip()
        UUID(created)  # Only an individual simulator created here can reach close().
        self.udid = created
        self.simctl("boot", self.udid)
        self.simctl("bootstatus", self.udid, "-b", timeout=600)
        self.simctl("install", self.udid, self.args.app)
        self.say("a private simulator is up")

    def launch(self, code=None):
        self.expectation = 0
        self.commands = self.folder / ("commands-" + str(uuid4()))
        self.commands.touch(exist_ok=False)
        env = {**os.environ, "SIMCTL_CHILD_LAB_PORT": str(self.proxy.server_port),
               "SIMCTL_CHILD_LAB_SCROLL_COMMANDS": str(self.commands)}
        if code:
            env["SIMCTL_CHILD_JEVONS_PAIRING_CODE"] = code
        self.simctl("launch", self.udid, APP, env=env)
        home = Path(self.simctl("get_app_container", self.udid, APP, "data").stdout.strip())
        self.frame_log = home / "Library" / "Caches" / "transcript-frames"

    def frames(self):
        try:
            complete, _, _ = self.frame_log.read_text().rpartition("\n")
        except FileNotFoundError:
            return []
        return [Frame(*map(float, line.split())) for line in complete.splitlines()]

    def command(self, name, value="", *, token=None, transcript=False):
        with self.commands.open("ab", buffering=0) as channel:
            channel.write((json.dumps({"name": name, "value": value, "token": token,
                                       "transcript": transcript}) + "\n").encode())

    def shown(self, words, *, gone=False, transcript=False):
        self.expectation += 1
        token = self.expectation
        self.command("gone" if gone else "expect", words, token=token, transcript=transcript)
        return lambda: self.frames()[-1].seen == token

    def resting(self):
        frames = self.frames()[-QUIET_FRAMES:]
        return (frames[-1] if len(frames) == QUIET_FRAMES
                and time.time() - frames[-1].at < 1 and self.still(frames) else None)

    @staticmethod
    def still(frames):
        return all(max(getattr(f, name) for f in frames) - min(getattr(f, name) for f in frames) <= EPSILON
                   for name in ("offset", "content", "top", "height"))

    def until(self, what, holds, timeout=40):
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            try:
                if value := holds():
                    return value
            except Unreadable:
                pass  # The replica may have been writing while its lab copy was read.
            time.sleep(0.1)
        raise AssertionError(f"{what}: not within {timeout}s")

    @contextmanager
    def record(self):
        if self.args.video is None:
            yield
            return
        with subprocess.Popen(["xcrun", "simctl", "io", self.udid, "recordVideo", "--codec=h264",
                               str(self.args.video)], stderr=subprocess.PIPE, bufsize=0) as video:
            try:
                with selectors.DefaultSelector() as selector:
                    selector.register(video.stderr, selectors.EVENT_READ)
                    deadline = time.monotonic() + 30
                    while selector.select(max(0, deadline - time.monotonic())):
                        line = video.stderr.readline()
                        if b"Recording started" in line:
                            break
                        if not line or time.monotonic() >= deadline:
                            raise AssertionError(f"simulator video did not start: {line.decode(errors='replace')}")
                    else:
                        raise AssertionError("simulator video did not start within 30s")
                yield
            finally:
                if video.poll() is None:
                    video.send_signal(signal.SIGINT)
                video.wait(timeout=30)

    def check(self, label, action, seen, *, position=None, content_change=0):
        before = self.until("the transcript is still before " + label, self.resting)
        start = time.time()
        action()
        self.until(label + " is drawn", seen)
        # Keep observing after the UI says it is ready. The original report was a
        # movement that continued even after the new content appeared. A busy
        # simulator can take longer than that window to draw enough frames.
        through = time.time() + OBSERVATION

        def observed():
            frames = [f for f in self.frames() if f.at >= start]
            return frames if len(frames) >= QUIET_FRAMES and frames[-1].at >= through else None

        frames = [before, *self.until(label + " has enough display frames", observed)]
        if position is not None:
            delta = frames[-1].content - before.content
            drift = max(abs(position(f) - position(before)) for f in frames)
            good = drift <= EPSILON and abs(delta) >= content_change
            detail = f"content changed by {delta:.1f}pt, reading position moved {drift:.1f}pt"
        else:
            end = frames[-1]
            low, high = sorted((before.offset, end.offset))
            excursions = max(max(low - f.offset, f.offset - high) for f in frames)
            direction = 1 if end.offset >= before.offset else -1
            progress = before.offset * direction
            reverse = 0.0
            for frame in frames:
                pos = frame.offset * direction
                reverse = max(reverse, progress - pos)
                progress = max(progress, pos)
            good = max(excursions, reverse) <= EPSILON and abs(end.gap) <= EPSILON
            detail = f"offset {before.offset:.1f} → {end.offset:.1f}pt, reversal {reverse:.1f}pt, final gap {end.gap:.1f}pt"
        tail = frames[-QUIET_FRAMES:]
        quiet = self.still(tail)
        detail += f", viewport bottom changed by {frames[-1].bottom - before.bottom:.1f}pt"
        changes = [(round(f.at - start, 3), round(f.offset, 1), round(f.content, 1),
                    round(f.top, 1), round(f.height, 1)) for i, f in enumerate(frames) if i == 0 or
                   (f.offset, f.content, f.top, f.height) !=
                   (frames[i - 1].offset, frames[i - 1].content, frames[i - 1].top, frames[i - 1].height)]
        print(f"{'PASS' if good and quiet else 'FAIL'} {label}: {detail} ({len(frames)} frames)", flush=True)
        if not good or not quiet:
            print(f"  time, offset, content height, view top, view height: {changes[:50]}", flush=True)
            self.failures.append(label)

    def assistant_bar(self, where, *, position=None):
        base = self.until("the transcript is still before showing the assistant bar", self.resting)
        for inset, action in [(ASSISTANT_INSET, "appears"), (0, "disappears")]:
            def placed():
                frame = self.frames()[-1]
                return abs(frame.bottom - base.bottom + inset) <= EPSILON and abs(frame.top - base.top) <= EPSILON

            try:
                self.check(f"assistant bar {action} {where}", lambda: self.command("assistant-inset", str(inset)),
                           placed, position=position)
            except AssertionError as error:
                frame = self.frames()[-1]
                raise AssertionError(f"{error}. Viewport top {base.top:.1f} → {frame.top:.1f}pt, "
                                     f"bottom {base.bottom:.1f} → {frame.bottom:.1f}pt") from error

    def check_restart(self):
        self.until("the reader's place is written", lambda: self.device(
            "SELECT value FROM view_state WHERE name = 'scroll' AND value <> ''"))
        before = self.until("the transcript is still away from the end before restart",
                            lambda: (frame := self.resting()) and frame.gap > EPSILON and frame)
        self.simctl("terminate", self.udid, APP)
        restarted_at = time.time()
        self.launch()

        def same_place():
            frame = self.resting()
            return (frame and frame.at >= restarted_at and abs(frame.content - before.content) <= EPSILON
                    and abs(frame.gap - before.gap) <= EPSILON)

        self.until("the reader returns to the same place after process death", same_place)
        self.say("the transcript returns to its prior reading position after a cold start")

    def run(self):
        self.failures = []
        self.boot()
        code = self.serve(JEVONS_LAB_HISTORY="12")
        self.control("retire walk")
        self.control("retire picnic")
        self.launch(code)
        self.until("history in a scrollable transcript", self.resting)
        if self.args.restart_only:
            with self.record():
                self.until("the transcript extends past one reading step",
                           lambda: (frame := self.resting()) and frame.content - frame.height > READ_STEP)
                self.command("read", str(-READ_STEP))
                self.check_restart()
            return
        self.control("hold-reply")
        detail = self.folder / "detail.txt"
        detail.write_text(DETAIL + "\n\nA second paragraph of card detail.")
        reply = self.folder / "reply.txt"
        reply.write_text("Here is the card.\n\n[card jitter]")
        with self.record():
            before_keyboard = self.frames()[-1]
            self.check("keyboard opens", lambda: self.command("type", WORDS),
                       lambda: self.draft() == WORDS and self.frames()[-1].height < before_keyboard.height - 200)
            # Observe the displayed owner row, not just the equivalent local write.
            self.check("plain send", lambda: self.command("send"), self.shown(WORDS))
            self.until("the send landed on the lab", lambda: self.messages(WORDS) and self.landed(WORDS))
            self.check("plain reply", lambda: self.control("finish-reply"), self.shown(REPLY))
            if self.args.plain_only:
                assert not self.failures, "transcript moved during " + ", ".join(self.failures)
                return

            self.command("blur")
            self.until("keyboard is down for the assistant bar",
                       lambda: (frame := self.resting()) and abs(frame.bottom - before_keyboard.bottom) <= EPSILON)
            self.assistant_bar("at the content bottom")
            self.command("read", str(-READ_STEP))
            self.until("scrolled up for the assistant bar", lambda: self.frames()[-1].gap > 150)
            self.assistant_bar("while scrolled up", position=lambda frame: frame.origin)
            self.command("bottom")
            self.until("back at the content bottom after the assistant bar",
                       lambda: (frame := self.resting()) and abs(frame.gap) <= EPSILON)
            self.command("type")
            self.until("software keyboard is back for the card checks",
                       lambda: (frame := self.resting()) and frame.bottom < before_keyboard.bottom - 200)

            self.control(f"ask jitter {CARD} | An isolated lab question.")
            self.control(f"detail jitter {detail}")
            self.until("the card chip is drawn", self.shown(CARD))
            self.check("full card appears under a reply", lambda: self.control(f"say {reply}"),
                       self.shown(DETAIL))
            self.check("card is snoozed at the end", lambda: self.control("snooze jitter"),
                       self.shown(DETAIL, gone=True))

            def say(words):
                reply.write_text(words)
                self.control(f"say {reply}")

            def reply_origin(frame):
                return frame.origin

            def later_rows(frame):
                # Only rows above the reader changed: every later row moves
                # by the same amount as the content's end.
                return frame.origin + frame.content

            # Keep the same message ID while a reply grows beyond the view.
            seen = self.shown("Paragraph 54.")
            say(TALL + "\n\n[card jitter]")
            tall = self.until("the tall reply is drawn and followed at its top",
                              lambda: seen() and (frame := self.resting())
                              and frame.gap > READ_STEP + ROOM_BELOW_READER and frame)
            self.check("tall reply grows while its top is followed", lambda: say(TALL + "\n\n" + MORE + "\n\n[card jitter]"),
                       self.shown("Added paragraph 12."), position=reply_origin, content_change=100)
            self.command("read", str(READ_STEP))
            self.until("reading partway down the tall reply", lambda: self.frames()[-1].offset > tall.offset + 150)
            growth = "More text below the part being read. " * 20
            self.check("text is added below the reader inside the same tall reply",
                       lambda: say(TALL + "\n\n" + MORE + "\n\n" + growth + "\n\n[card jitter]"),
                       self.shown("More text below the part being read."), position=reply_origin, content_change=60)
            # Restore the short reply before measuring the new history. Once
            # another reply arrives, Luau would fold this tall one by itself.
            short_reply = "Here is the card."
            seen = self.shown(short_reply)
            say(short_reply + "\n\n[card jitter]")
            self.until("the card's reply is short again", seen)
            self.command("bottom")
            self.until("back at the content bottom", lambda: abs(self.frames()[-1].gap) <= EPSILON)

            current = self.until("the short reply has settled", self.resting)
            # Place a screen and a half of short replies after the card. Its
            # growth now moves the coordinates of the row the reader is on.
            short = self.folder / "short.txt"
            short.write_text("A short later reply.")
            for _ in range(44):
                self.control(f"say-new {short}")
            last = self.folder / "last.txt"
            last.write_text("The last reply in the lab.")
            seen = self.shown("The last reply in the lab.")
            self.control(f"say-new {last}")
            self.until("enough new messages to read below the card",
                       lambda: seen() and self.frames()[-1].content > current.content + current.height + CARD_READER_GAP)
            self.command("read", str(-CARD_READER_GAP))
            self.until("the reader is away from the end", lambda: self.frames()[-1].gap > CARD_READER_GAP - EPSILON)

            def wake():
                self.control(f"ask jitter {CARD} | It is ready again.")
                self.control(f"detail jitter {detail}")

            self.check("card returns above the reader", wake, self.shown("It is ready again."),
                       position=later_rows, content_change=EPSILON)
            self.check("card disappears above the reader", lambda: self.control("retire jitter"),
                       self.shown(CARD, gone=True, transcript=True), position=later_rows, content_change=EPSILON)

            for n in range(3):
                full_detail = self.folder / f"full-detail-{n}.txt"
                paragraphs = [f"Card {n}, paragraph {p}. These details explain what has happened and what remains to be decided."
                              for p in range(1, 17)]
                full_detail.write_text("\n\n".join([*paragraphs, f"End of the details for card {n}."]))
                self.control(f"ask batch-{n} Batch card {n} | A separate question.")
                self.control(f"detail batch-{n} {full_detail}")
            self.until("all batch cards are available", self.shown("Batch card 2"))
            # The first question can open its panel automatically. Its
            # inline card only shows the heading while that panel is up.
            panel_closed = self.shown("topics.card.dismiss", gone=True)
            self.command("dismiss-card")
            self.until("the topic panel is dismissed before adding inline cards", panel_closed)
            batch = "\n".join(f"[card batch-{n}]" for n in range(3))
            self.check("a full-size card appears above the reader", lambda: say(short_reply + "\n\n[card batch-0]"),
                       self.shown("End of the details for card 0.", transcript=True),
                       position=later_rows, content_change=FULL_CARD_GROWTH)
            self.check("two more cards appear together above the reader", lambda: say(short_reply + "\n\n" + batch),
                       self.shown("End of the details for card 2.", transcript=True),
                       position=later_rows, content_change=2 * FULL_CARD_GROWTH)
            self.check("three cards disappear together above the reader", lambda: say(short_reply),
                       self.shown("Batch card 0", gone=True, transcript=True),
                       position=later_rows, content_change=3 * FULL_CARD_GROWTH)

            self.command("blur")
            full = self.until("keyboard is down", lambda: (frame := self.resting())
                              and abs(frame.bottom - before_keyboard.bottom) <= EPSILON
                              and frame)
            self.check("keyboard opens while scrolled up", lambda: self.command("type", WORDS),
                       lambda: self.draft() == WORDS and self.frames()[-1].height < full.height - 200,
                       position=reply_origin)
            one_line = self.frames()[-1].height
            draft = "\n".join(f"Draft line {n}" for n in range(1, 5))
            self.check("composer grows while scrolled up", lambda: self.command("type", draft),
                       lambda: self.draft() == draft and self.frames()[-1].height < one_line - 25,
                       position=reply_origin)
            self.check("keyboard hides while scrolled up", lambda: self.command("blur"),
                       lambda: self.frames()[-1].height > one_line + 200, position=reply_origin)
            self.check_restart()
        assert not self.failures, "transcript moved during " + ", ".join(self.failures)

    def chat(self, sql, *args):
        if self.args.legacy:
            return self.rows("jevons-chat.db", sql, args)
        return super().chat(sql, *args)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--app", required=True)
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--device", default="iPad Pro 11-inch (M5)")
    parser.add_argument("--video", type=Path)
    selection = parser.add_mutually_exclusive_group()
    selection.add_argument("--plain-only", action="store_true")
    selection.add_argument("--restart-only", action="store_true")
    parser.add_argument("--legacy", action="store_true", help="read the previous app's separate chat replica")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="jevons-transcript-") as folder:
        journey = TranscriptJourney(args, Path(folder))
        try:
            journey.run()
        finally:
            journey.close()


if __name__ == "__main__":
    main()
