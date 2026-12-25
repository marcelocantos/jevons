# Copyright 2026 Marcelo Cantos
# SPDX-License-Identifier: Apache-2.0

"""Journey: "Hey Jevons" starts a turn, with the app in front, behind and the screen off (🎯T1485).

The wake phrase is heard by the app's own microphone service and the device's own recogniser, so
this needs a device that has one: a lab device, reserved with spyder, never the owner's. No sound
is made anywhere: a lab build reads its microphone from a file (files/lab-wake.pcm), and the
phrases are written there as speech made by `say` into a file on the Mac.

    in front      "Hey Jevons, what is on today": the words after the phrase are the turn's, and
                  it is sent as a dictated turn is
    behind        "Hey Jevons" with another app in front: Jevons comes to the front, the phrase
                  noticed by its sound before the recogniser ran
    in talk       "Hey Jevons" with other talk straight after it, as in a car: it wakes at once
    not a phrase  other speech with the app behind: nothing happens, and the recogniser never runs
    mic off       "Jevons, mic off" mid-sentence while hands-free listens: hands-free goes off at
                  once, the words before it stay unsent; ordinary talk with "mic" and "off" in it
                  does not turn it off. And over a reply, heard by the ears through the app's own
                  microphone
    one mic       hands-free never holds two recorders (these three need --live-voice)
    choice        an off choice survives a cold launch without a service request, and a refused
                  start offers one silent notice whose tap restores listening and removes it
    commands      "Hey Jevons. What can I say?" is answered in the chat with the templates;
                  a bare "Settings" is a message and opens nothing; "Show topic Sunday" opens
                  that topic; "Press Settings" opens it and "Close" closes it, and each reply
                  stands under the owner's words (voicecmd.luau's TEMPLATES)
    drive         one time in car mode is recorded, words and all, and read as `jevons pad heard` does;
                  nothing said before it, after it or the next time in car mode is (wakedrive.luau)
    screen off    "Hey Jevons": the screen wakes with Jevons in front. Only with --screen-off:
                  a device with a PIN stays at its lock screen afterwards, for someone who knows
                  the PIN to open (two lab devices were left so on 2026-12-19)

Needs the lab APK built with LAB_ORIGIN http://127.0.0.1:PORT and the lab backend (bin/jevons):
    make android-wake-journey ANDROID_SERIAL=<the reserved lab device>
"""

import argparse
import os
import importlib.util
import json
import re
import shutil
import subprocess
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
# The owner's own devices are never driven.
# Serials of the owner's own devices, comma-separated in JEVONS_OWNER_DEVICES.
OWNERS = tuple(x for x in os.environ.get("JEVONS_OWNER_DEVICES", "").split(",") if x)
HEARD_TIMEOUT = 40.0
QUIET_SECONDS = 15


def load(name):
    spec = importlib.util.spec_from_file_location(name, ROOT / "scripts" / f"{name}.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


base = load("android_resume_journey")


def speech(words, folder, voice=None):
    """The words as 16 kHz 16-bit mono samples in a file, with a second of silence either side.
    Nothing is played: `say -o` writes a file."""
    aiff, wav = folder / "say.aiff", folder / "say.wav"
    subprocess.run(["say", *(["-v", voice] if voice else []), "-o", str(aiff), words], check=True)
    subprocess.run(["afconvert", "-f", "WAVE", "-d", "LEI16@16000", "-c", "1", str(aiff), str(wav)], check=True)
    data = wav.read_bytes()
    samples = data[data.index(b"data") + 8:]
    quiet = bytes(32000)
    out = folder / "lab-wake.pcm"
    out.write_bytes(quiet + samples + quiet)
    return out


def say(words, folder):
    """The lab microphone hears the words once."""
    base.adb("push", str(speech(words, folder)), "/data/local/tmp/lab-wake.pcm")
    base.shell("run-as", base.PACKAGE, "sh", "-c",
               "'cp /data/local/tmp/lab-wake.pcm files/lab-wake.pcm.tmp && mv files/lab-wake.pcm.tmp files/lab-wake.pcm'")


# A man's voice for dictation: a higher one is left out of the draft as not the owner's.
# (Soniox writes this voice's "mic off" as "my golf", so it says "microphone off" mid-dictation.)
OWNER_VOICE = "Daniel"


def dictate(words, folder, name="lab-mic.pcm", voice=OWNER_VOICE, lead=1.0):
    """The words as what a file microphone of the lab build hears: lab-mic.pcm by the next listen
    of hosted dictation, lab-barge.pcm by the app's open microphone once a reply sounds."""
    pcm = speech(words, folder, voice).read_bytes() if words else bytes(32000)
    # (speech() puts a second of silence first.)
    pcm = pcm[int((1.0 - lead) * 32000):]
    local = folder / name
    local.write_bytes(pcm)
    base.adb("push", str(local), "/data/local/tmp/" + name)
    base.shell("run-as", base.PACKAGE, "cp", "/data/local/tmp/" + name, "files/" + name)


def hands_free_on():
    """A long press on the microphone."""
    mic = base.wait_for("the microphone", lambda nodes: base.with_description(nodes, MIC))
    x, y = base.center(mic)
    base.shell("input", "swipe", str(x), str(y), str(x), str(y), "900")
    wait_until("hands-free on after a long press", lambda: hands_free_title() != "", 15)


def listening():
    out = base.shell("dumpsys", "activity", "services", base.PACKAGE, check=False)
    return "WakeService" in out and "isForeground=true" in out


def wait_until(description, check, timeout=HEARD_TIMEOUT):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if check():
            return
        time.sleep(1)
    raise AssertionError(f"{description}: not within {timeout:.0f}s; in front: {base.focus_owner()}")


def text_on_screen(fragment):
    def found(nodes):
        for n in nodes:
            text = (n.get("text") or "") + " " + (n.get("content-desc") or "")
            if fragment in text.lower():
                return n
        return None
    return found


def awake():
    return "mWakefulness=Awake" in base.shell("dumpsys", "power", check=False)


# Every stream the device could sound on: voice call, system, ring, media, alarm, notification,
# accessibility. The journey is silent (the replies the device speaks included): each is set to
# zero for the run and put back after.
STREAMS = (0, 1, 2, 3, 4, 5, 10)


def silence():
    """Mutes the device; returns what to put back."""
    kept = {}
    for stream in STREAMS:
        out = base.shell("cmd", "media_session", "volume", "--stream", str(stream), "--get", check=False)
        found = re.search(r"volume is (\d+)", out)
        if found:
            kept[stream] = found.group(1)
        base.shell("cmd", "media_session", "volume", "--stream", str(stream), "--set", "0", check=False)
    return kept


def unsilence(kept):
    for stream, level in kept.items():
        base.shell("cmd", "media_session", "volume", "--stream", str(stream), "--set", level, check=False)


def pair(port, host_port, code):
    base.shell("cmd", "statusbar", "collapse")
    base.clear_for_pairing()
    # Allow the app to come to the front in this lab.
    base.shell("appops", "set", base.PACKAGE, "SYSTEM_ALERT_WINDOW", "allow")
    # The lab microphone: a file, from the first moment the service listens.
    base.shell("run-as", base.PACKAGE, "sh", "-c", "'mkdir -p files && touch files/lab-wake'")
    base.adb("reverse", f"tcp:{port}", f"tcp:{host_port}")
    base.shell("input", "keyevent", "KEYCODE_WAKEUP")
    base.shell("wm", "dismiss-keyguard")
    base.shell("am", "start", "-n", base.ACTIVITY, "--es", base.PAIRING_EXTRA, code)
    base.expect_chat("after pairing", base.PAIRING_TIMEOUT)


def hands_free_title():
    out = base.shell("dumpsys", "notification", "--noredact", check=False)
    found = re.findall(r"android\.title=String \((Jevons hands-free is \w+)\)", out)
    return found[-1] if found else ""


MIC = "Talk; hold for hands-free"


def hands_free_off():
    """Each scenario starts with hands-free off, whatever the one before left (a scenario that says
    the phrase turns it on, and since hands-free is a device fact it outlives a restart too): with
    it on, the microphone is dictation's and the next phrase never reaches the wake path (cv 7645,
    7652). Turned off as the owner does, by holding the microphone, and seen to be off by its
    notice leaving the shade."""
    if not hands_free_title():
        return
    labels = (MIC, "Send what I said", "Stop speaking and listen")
    node = base.wait_for("the microphone", lambda found: next((n for n in (base.with_description(found, l) for l in labels) if n is not None), None))
    x, y = base.center(node)
    base.shell("input", "swipe", str(x), str(y), str(x), str(y), "900")
    wait_until("hands-free off before the scenario", lambda: hands_free_title() == "", 15)


def scenario_in_front(folder):
    say("Hey Jevons. What is on today", folder)
    node = base.wait_for("the words said after the phrase, in the chat", text_on_screen("today"), HEARD_TIMEOUT)
    print("  heard as:", node.get("text") or node.get("content-desc"), flush=True)
    # A dictated turn sends itself after its pause: the words are then the owner's message,
    # and the composer is empty again.
    def sent(nodes):
        draft = base.with_description(nodes, "chatComposer")
        hits = [n for n in nodes if "today" in ((n.get("text") or "").lower())]
        return hits[0] if hits and (draft is None or "today" not in (draft.get("text") or "").lower()) else None
    base.wait_for("the turn sent as the owner's message", sent, HEARD_TIMEOUT)
    assert "Hey" not in (node.get("text") or ""), "the wake phrase itself is not part of the message"
    # The phrase also switched hands-free on (the sticky microphone): its session shows in the
    # shade as "Jevons hands-free is live" (or paused), and stays after the turn is sent.
    wait_until("hands-free on after the phrase", lambda: hands_free_title() != "")
    assert hands_free_title().startswith("Jevons hands-free is"), hands_free_title()


def ears_log(pattern):
    """Jevons's own log lines that match. (The whole phone's log is megabytes, and not all text.)"""
    out = base.shell("logcat", "-d", "-s", "Jevons", check=False)
    return [line for line in out.splitlines() if re.search(pattern, line)]


def recogniser_starts():
    return len(ears_log(r"stretch \d+ began"))


def scenario_behind(folder):
    base.home()
    say("Hey Jevons", folder)
    wait_until("Jevons in front after the phrase", base.in_app)
    # The phrase's sound model stood before the recogniser (PhraseEar), not the fallback without it.
    assert ears_log(r"a phrase is listened for by its sound first"), "the sound model was not used"
    base.expect_chat("after the phrase brought the app forward")


def scenario_not_a_phrase(folder):
    base.home()
    time.sleep(2)
    before = recogniser_starts()
    say("The weather tomorrow looks fine for a long walk", folder)
    time.sleep(QUIET_SECONDS)
    assert not base.in_app(), "speech that is not the phrase brought the app forward"
    assert recogniser_starts() == before, "the recogniser ran on speech without the phrase, with the app behind"


# In a car the talk and the noise do not stop after the phrase, so a stretch runs to its limit.
# How soon after the phrase is said it must be taken (a stretch may last 12 s).
IN_TALK_SECONDS = 4.0


def scenario_in_talk(folder):
    """The app in front: "Hey Jevons", and other talk goes on after it, as in a car. It wakes
    at once, not when the talk ends, and the talk's later words do not lose it."""
    def pcm(words, voice):
        return speech(words, folder, voice).read_bytes()[32000:-32000]

    phrase = pcm("Hey Jevons", OWNER_VOICE)
    talk = pcm("The road works start again after the bridge, and then it is two lanes for a while. "
               "We could stop for lunch by the river if the others are not in a hurry, and look at "
               "the market. The radio said it would rain in the afternoon, but it looks fine to me.",
               "Samantha")
    gap = bytes(int(0.6 * 32000) // 2 * 2)
    local = folder / "lab-wake.pcm"
    local.write_bytes(bytes(32000) + phrase + gap + talk + bytes(32000))
    base.shell("logcat", "-c")
    base.adb("push", str(local), "/data/local/tmp/lab-wake.pcm")
    base.shell("run-as", base.PACKAGE, "sh", "-c",
               "'cp /data/local/tmp/lab-wake.pcm files/lab-wake.pcm.tmp && mv files/lab-wake.pcm.tmp files/lab-wake.pcm'")
    deadline = time.monotonic() + 1 + (len(phrase) + len(gap) + len(talk)) / 32000 + 8
    while time.monotonic() < deadline and not logcat_times("heard a registered phrase: wake"):
        time.sleep(0.5)
    began, heard = logcat_times("lab audio began"), logcat_times("heard a registered phrase: wake")
    assert heard, "Hey Jevons was not heard with talk after it"
    late = heard[0] - began[0] - 1 - len(phrase) / 32000
    print(f"  heard {late:.1f} s after it was said, with {len(talk) / 32000:.0f} s of talk following", flush=True)
    assert late <= IN_TALK_SECONDS, f"heard only {late:.1f} s after it was said"


def scenario_after_dictation(folder):
    """A dictation is given up in a noisy place, and "Hey Jevons" is said a few seconds later,
    before the noise has stopped once: the ears are not left hearing only "mic off". Needs
    --live-voice (dictation in the app's own process, as on the owner's Fold)."""
    if not LIVE:
        print("  skipped: needs --live-voice", flush=True)
        return
    def pcm(words, voice):
        return speech(words, folder, voice).read_bytes()[32000:-32000]

    before = pcm("The road works start again after the bridge, and then it is two lanes for a while. "
                 "We could stop for lunch by the river.", "Samantha")
    phrase = pcm("Hey Jevons", OWNER_VOICE)
    after = pcm("The radio said it would rain in the afternoon, but it looks fine to me, and the "
                "market is open until four, so there is no hurry at all today.", "Samantha")
    gap = bytes(19200)
    close_card()
    dictate("", folder)
    mic = base.wait_for("the microphone", lambda nodes: base.with_description(nodes, MIC))
    x, y = base.center(mic)
    base.shell("input", "tap", str(x), str(y))
    time.sleep(2)
    base.shell("logcat", "-c")
    local = folder / "lab-wake.pcm"
    local.write_bytes(before + gap + phrase + gap + after)
    base.adb("push", str(local), "/data/local/tmp/lab-wake.pcm")
    # The ears hear this file from its start once the dictation lets the microphone go.
    base.shell("run-as", base.PACKAGE, "cp", "/data/local/tmp/lab-wake.pcm", "files/lab-wake.pcm")
    base.shell("input", "tap", str(x), str(y))
    said = (len(before) + len(gap) + len(phrase)) / 32000
    deadline = time.monotonic() + said + 15
    while time.monotonic() < deadline and not logcat_times("heard a registered phrase: wake"):
        time.sleep(0.5)
    began, heard = logcat_times("lab audio began"), logcat_times("heard a registered phrase: wake")
    assert began, "the ears did not have their microphone back"
    assert heard, "Hey Jevons was not heard after a dictation was given up"
    late = heard[0] - began[0] - said
    print(f"  heard {late:.1f} s after it was said", flush=True)
    assert late <= IN_TALK_SECONDS, f"heard only {late:.1f} s after it was said"


def scenario_screen_off(folder):
    base.home()
    base.shell("input", "keyevent", "KEYCODE_SLEEP")
    wait_until("the screen off", lambda: not awake(), 10)
    time.sleep(3)
    assert listening(), "the microphone service stopped when the screen went off"
    say("Hey Jevons", folder)
    wait_until("the screen awake after the phrase", awake)
    base.shell("wm", "dismiss-keyguard")
    wait_until("Jevons in front after the phrase", base.in_app)


def tap(node):
    x, y = base.center(node)
    base.shell("input", "tap", str(x), str(y))


def toggle_listening(expected):
    tap(base.wait_for("Settings", lambda nodes: base.with_description(nodes, "Settings")))
    tap(base.wait_for("Hands-free", lambda nodes: base.with_text(nodes, "Hands-free")))
    switch = base.wait_for("the listening switch", lambda nodes: base.with_text(nodes, "Always listen"))
    assert switch.get("checked") == expected, "unexpected listening choice: " + str(switch.attrib)
    tap(switch)


def scenario_choice(folder):
    def paused():
        active = base.shell("cmd", "notification", "list")
        return sum("|" + base.PACKAGE + "|7403|" in line for line in active.splitlines())

    def requested():
        pid = base.shell("pidof", base.PACKAGE).strip()
        logs = base.shell("logcat", "-d", "--pid=" + pid, "-s", "Jevons")
        return "lab microphone service requested" in logs

    assert requested(), "the lab did not see the initial microphone request"
    toggle_listening("true")
    wait_until("listening stopped", lambda: not listening())
    base.shell("am", "force-stop", base.PACKAGE)
    base.shell("am", "start", "-n", base.ACTIVITY)
    base.expect_chat("after a cold launch with listening off")
    assert not requested(), "even a temporary service violates off"
    assert not listening() and not paused(), "a cold launch ignored off"

    # Refuse every request until the owner acts on the notice.
    flag = "files/lab-refuse-listening"
    base.shell("run-as", base.PACKAGE, "touch", flag)
    try:
        toggle_listening("false")
        wait_until("one resume notice", lambda: paused() == 1)
        assert not listening(), "refused start reported as listening"
        base.home()
        base.shell("cmd", "statusbar", "expand-notifications")
        notice = base.wait_for("the module's resume words", text_on_screen("tap to resume hey jevons"))
    finally:
        base.shell("run-as", base.PACKAGE, "rm", "-f", flag)
    tap(notice)
    # On Samsung the first tap can expand a group containing the lab topic
    # alert. Only tap again if the same notice is still in the shade.
    expanded = text_on_screen("tap to resume hey jevons")(base.nodes())
    if expanded is not None and expanded.get("package") == "com.android.systemui":
        tap(expanded)
    wait_until("listening resumed and notice cleared", lambda: listening() and not paused())
    wait_until("app in front after tapping resume", base.in_app)

    # On the next cold launch the choice is on. Refuse promotion after the
    # start request succeeded, then let a plain foreground return recover.
    flag = "files/lab-refuse-foreground"
    base.shell("am", "force-stop", base.PACKAGE)
    base.shell("run-as", base.PACKAGE, "touch", flag)
    try:
        base.shell("am", "start", "-n", base.ACTIVITY)
        base.expect_chat("after a cold launch with listening on")
        wait_until("one notice for delayed refusal", lambda: paused() == 1)
        assert requested() and not listening(), "the delayed denial did not stop listening"
        base.home()
    finally:
        base.shell("run-as", base.PACKAGE, "rm", "-f", flag)
    base.shell("am", "start", "-n", base.ACTIVITY)
    wait_until("foreground return resumed listening and cleared notice", lambda: listening() and not paused())


def scenario_commands(folder):
    # With hands-free on, the device's voice speaks each reply with the microphone shut: the next
    # phrase waits until it is open again (listening, quiet, or hands-free off), or it is never heard.
    def mic_open():
        base.wait_for("the microphone open again", lambda nodes: next((n for n in (text_on_screen(w)(nodes) for w in ("listening", "voice quiet", "hands-free off")) if n is not None), None), HEARD_TIMEOUT)
        time.sleep(3)

    # (An earlier scenario's reply may still be being spoken.)
    time.sleep(10)
    # "What can I say?" lists the templates, not the buttons' bare names.
    say("Hey Jevons. What can I say?", folder)
    base.wait_for("the answer to what can I say, in the chat", text_on_screen("show topic …"), HEARD_TIMEOUT)
    mic_open()
    # Show topic <topic>: a topic by its badge (the chip says "Sunday").
    say("Hey Jevons. Show topic Sunday.", folder)
    base.wait_for("the topic shown by its name", lambda nodes: next((n for n in (text_on_screen(w)(nodes) for w in ("opened sunday walk", "sunday walk is open")) if n is not None), None), HEARD_TIMEOUT)
    mic_open()
    # Press <button>: the settings button, by its name.
    say("Hey Jevons. Press Settings.", folder)
    base.wait_for("the settings sheet, opened by its name", text_on_screen("connections"), HEARD_TIMEOUT)
    time.sleep(3)  # (the sheet covers the status line)
    say("Hey Jevons. Close.", folder)
    base.wait_for("settings closed by voice, and said so", text_on_screen("closed settings"), HEARD_TIMEOUT)
    nodes = base.nodes()
    said = base.visible_text(nodes)
    assert any(t and t.lower().startswith("pressed") and "settings" in t.lower() for t in said), \
        f"the press is answered in the chat; on screen: {said}"
    assert text_on_screen("connections")(nodes) is None, "the settings sheet is closed"
    mic_open()
    # A bare name is a message, not a command (only a template is): nothing opens. It is sent
    # to the agent, which answers: its words appear as the owner's message, and no sheet opens.
    say("Hey Jevons. Settings.", folder)
    time.sleep(QUIET_SECONDS / 3)
    assert text_on_screen("connections")(base.nodes()) is None, "a bare name opened settings"


def speech_seconds(words, folder):
    """How long `say` takes over the words, in seconds (16 kHz 16-bit mono)."""
    aiff, wav = folder / "len.aiff", folder / "len.wav"
    subprocess.run(["say", "-o", str(aiff), words], check=True)
    subprocess.run(["afconvert", "-f", "WAVE", "-d", "LEI16@16000", "-c", "1", str(aiff), str(wav)], check=True)
    data = wav.read_bytes()
    return len(data[data.index(b"data") + 8:]) / 32000


def logcat_times(pattern):
    """Device times (seconds within the day) of the log lines that match, oldest first."""
    out = base.shell("logcat", "-d", "-v", "time", check=False)
    times = []
    for line in out.splitlines():
        if re.search(pattern, line):
            h, m, sec = line.split()[1].split(":")
            times.append(int(h) * 3600 + int(m) * 60 + float(sec))
    return times


def scenario_mic_off(folder):
    """"Jevons, mic off" while hands-free listens through Soniox, said mid-sentence: hands-free
    goes off, what was said before the phrase stays in the draft, unsent; the phrase and what
    follows it do not; nothing is sent. The device's own ears are not listening then: the
    dictation hears the phrase. Ordinary talk with the same words in it turns nothing off.
    Needs --live-voice (the words are Soniox's)."""
    if not LIVE:
        print("  skipped: needs --live-voice", flush=True)
        return
    time.sleep(10)  # (an earlier scenario's reply may still be being spoken)
    hands_free_off()
    talk = "Turn the mic off when the call ends, and my cough is better."
    dictate(talk, folder)
    hands_free_on()
    time.sleep(speech_seconds(talk, folder) + 1)
    assert hands_free_title() != "", f"ordinary talk turned hands-free off: {talk}"
    hands_free_off()
    base.wait_for("the microphone", lambda nodes: base.with_description(nodes, MIC))
    before = "So I was telling Sam about the trip. "
    phrase = "Jevons, microphone off."
    base.shell("logcat", "-c")
    dictate(before + phrase + " And then we", folder)
    hands_free_on()
    wait_until("hands-free off after mic off", lambda: hands_free_title() == "", 90)
    assert not logcat_times(r"lab partial hit: mic_off|heard a registered phrase: mic_off"), \
        "the device's ears heard it: they were listening beside the dictation"
    time.sleep(5)
    nodes = base.nodes()
    draft = base.with_description(nodes, "chatComposer")
    kept = ((draft or {}).get("text") or "").lower()
    # (The synthetic voice is sometimes judged not the owner's, and its words left out of the
    # draft: that is owner.luau's doing, said in the log, and voice_test.mjs holds the words that
    # stay.)
    if "words in another voice left out" in pad_log(folder):
        print("  the test voice's words were left out as another voice's: draft not checked", flush=True)
    else:
        assert "telling sam about the trip" in kept, f"the words before it did not stay in the draft: {kept!r}"
    assert "microphone off" not in kept and "and then we" not in kept, f"the phrase or what followed it stayed: {kept!r}"
    # (Sent words would be in the transcript, and the draft would be empty.)
    assert hands_free_title() == "", "hands-free came back by itself"
    base.shell("run-as", base.PACKAGE, "rm", "-f", "files/lab-mic.pcm")


REPLY = ("The plan for tonight is to ship the fix first, then to test it on both of the devices "
         "in the lab, and then to write up everything that we learned along the way. ") * 4


def ask_for_a_reply(folder):
    """Hands-free on, a question dictated, and the listens after it hearing silence."""
    said = folder / "reply.txt"
    said.write_text(REPLY)
    LAB.stdin.write(f"reply-text {said}\n")
    LAB.stdin.flush()
    dictate("What is the plan for tonight?", folder)
    hands_free_on()
    time.sleep(3)
    dictate("", folder)


def scenario_mic_off_speaking(folder):
    """"Jevons, mic off" over a reply, before barge-in is listening for the owner (its first
    second): the device's ears hear it through the app's own open microphone. Needs --live-voice."""
    if not LIVE:
        print("  skipped: needs --live-voice", flush=True)
        return
    hands_free_off()
    dictate("Jevons, mic off.", folder, "lab-barge.pcm", voice=None, lead=0.1)
    base.shell("logcat", "-c")
    try:
        ask_for_a_reply(folder)
        wait_until("hands-free off after mic off over the reply", lambda: hands_free_title() == "", 150)
        assert logcat_times(r"the ears hear through the app's microphone"), "the ears did not use the app's microphone"
        print("  heard by the ears:", bool(logcat_times(r"lab partial hit: mic_off|heard a registered phrase: mic_off")), flush=True)
        for line in pad_log(folder).splitlines():
            if "mic off" in line:
                print("  " + line[:200], flush=True)
    finally:
        base.shell("run-as", base.PACKAGE, "rm", "-f", "files/lab-barge.pcm", "files/lab-mic.pcm", check=False)


def close_card():
    """A card that opened by itself (one waiting for a fingerprint) covers what is to be tapped."""
    for _ in range(3):
        scrim = base.with_description(base.nodes(), "Dismiss topic")
        if scrim is None:
            return
        # Its lowest part: the card itself hangs from the top.
        x, _ = base.center(scrim)
        bottom = int(re.findall(r"\d+", scrim.get("bounds"))[3])
        base.shell("input", "tap", str(x), str(bottom - 40))
        time.sleep(1.5)


def choose_hosted():
    """Dictation by Soniox, through the app's own microphone (HostedSpeech), as on the owner's Fold."""
    close_card()
    replay = load("android_voice_memory_journey")
    replay.base.adb_serial = base.adb_serial
    replay.open_voice_settings()
    replay.tap(replay.scroll_to("With Soniox", "With Soniox", 12))
    time.sleep(1)
    for _ in range(4):
        found = base.nodes()
        done = replay.find_text(found, "Done")
        if done is None:
            return
        replay.tap(done)
        time.sleep(1)


def recordings():
    """The device's recording history (dumpsys audio): (riid, event, silenced, package), oldest first."""
    out = base.shell("dumpsys", "audio", check=False)
    found = []
    for m in re.finditer(r"rec (start|update|stop|release) riid:(\d+) .*? (not silenced|silenced) pack:(\S+)", out):
        found.append((m.group(2), m.group(1), m.group(3) == "silenced", m.group(4)))
    return found


def pad_log(folder):
    """The voice module's lines in the device's log (android_barge_journey)."""
    barge = load("android_barge_journey")
    barge.base.adb_serial = barge.send_journey.base.adb_serial = base.adb_serial
    return barge.voice_log(folder)


def recording_now():
    last = {}
    for riid, event, silenced, package in recordings():
        last[riid] = (event, silenced, package)
    return {riid: v for riid, v in last.items() if v[0] in ("start", "update")}


def scenario_one_mic(folder):
    """With the real microphone: hands-free holds one recorder of the app's, never two, while it
    listens through Soniox, while a reply is said, and the ears have their own back once it ends.
    Nothing is silenced on the way. Needs --live-voice."""
    if not LIVE:
        print("  skipped: needs --live-voice", flush=True)
        return
    base.shell("run-as", base.PACKAGE, "rm", "-f", "files/lab-wake", "files/lab-wake.pcm", "files/lab-barge.pcm")

    def ours():
        return [v for v in recording_now().values() if v[2] == base.PACKAGE]

    def check(state):
        time.sleep(2)
        now = ours()
        print(f"  {state}: {len(now)} recording(s) of the app's", flush=True)
        assert len(now) == 1, f"{state}: {len(now)} recordings of the app's, not one"
        assert not any(v[1] for v in now), "the system silenced a recording"

    try:
        base.shell("am", "force-stop", base.PACKAGE)
        base.shell("am", "start", "-n", base.ACTIVITY)
        base.expect_chat("after a restart with the real microphone")
        wait_until("the microphone service listening", listening)
        check("before hands-free (the wake word)")
        base.shell("logcat", "-c")
        dictate("", folder)
        hands_free_on()
        time.sleep(4)
        check("hands-free listening")
        hands_free_off()
        check("after hands-free (the wake word)")
        ask_for_a_reply(folder)
        wait_until("the reply is being said", lambda: "voice: speaking" in pad_log(folder), 90)
        check("hands-free speaking")
        hands_free_off()
        check("after hands-free again")
    finally:
        base.shell("run-as", base.PACKAGE, "rm", "-f", "files/lab-mic.pcm", check=False)
        base.shell("run-as", base.PACKAGE, "sh", "-c", "'mkdir -p files && touch files/lab-wake'", check=False)
        base.shell("am", "force-stop", base.PACKAGE, check=False)


def scenario_drive(folder):
    """One drive's record: what is said before car mode, after it and in the next time in car mode
    is in no row; what is said in it is, with how the sound was routed."""
    def heard(flag=""):
        since = len(LAB_LOG.read_text())
        LAB.stdin.write(f"heard {flag}\n")
        LAB.stdin.flush()
        for _ in range(40):
            time.sleep(0.25)
            found = re.findall(r"lab: heard (\[.*\])", LAB_LOG.read_text()[since:])
            if found:
                return json.loads(found[-1])[0]
        raise AssertionError("the lab did not say what was heard")

    def words(drive):
        return json.dumps(drive.get("stretches", [])).lower()

    def car(on):
        # By the app's own buttons: a link waits for a dictation to end (padopen.luau).
        button = "Car mode" if on else "Leave car mode"
        def labelled(nodes):
            node = base.with_description(nodes, button)
            return node if node is not None else base.with_text(nodes, button)
        base.shell("input", "tap", *map(str, base.center(base.wait_for(button, labelled))))
        base.wait_for("car mode " + ("on" if on else "off"), lambda nodes: nodes if
                      (base.with_text(nodes, "Leave car mode") is not None) == on else None, 40)

    close_card()
    # The lab stands a car in that refuses voice recognition, as the owner's does.
    base.shell("run-as", base.PACKAGE, "sh", "-c", "'echo refuse > files/lab-car-mic'")
    assert not heard("keep").get("drive"), "a drive was recorded already"
    say("The garden gate is painted green", folder)
    time.sleep(8)
    assert not heard("keep").get("drive"), "speech outside car mode was kept"
    car(True)
    time.sleep(3)
    say("Hey Stephen, the bridge is closed", folder)
    wait_until("the stretch in car mode recorded", lambda: "bridge" in words(heard("keep")), 30)
    one = heard()
    print("  " + json.dumps(one), flush=True)
    s = next(s for s in one["stretches"] if "bridge" in json.dumps(s).lower())
    assert s["match"] == "none" and s["ms"] > 500 and s["level"] > s["room"] and s["partials"] and s["mic"], s
    assert not one.get("ended_at") and not one.get("forget_at"), "a drive under way was ended by reading it"
    assert any(r["what"] == "audio" and "speech goes to" in r["detail"] and "unknown" not in r["detail"] for r in one["routes"]), one["routes"]
    # "Hey Jevons" is taken, and hands-free then asks the car for its microphone.
    say("Hey Jevons", folder)
    wait_until("the phrase recorded as matched", lambda: any(s["match"] == "matched" for s in heard("keep")["stretches"]), 30)
    wait_until("the car's refusal recorded", lambda: any(r["what"] == "car mic" and "call link instead" in r["detail"] for r in heard("keep")["routes"]), 30)
    car(False)
    wait_until("the record ended with car mode", lambda: heard("keep").get("why") == "car mode ended", 20)
    hands_free_off()
    # The dictation "Hey Jevons" began waits for words this lab has no service to give, and holds the
    # microphone. A new process ends it, and shows the record stays ended across one.
    base.shell("am", "force-stop", base.PACKAGE)
    # (Or the new one hears the last phrase again: the file is its microphone.)
    base.shell("run-as", base.PACKAGE, "rm", "-f", "files/lab-wake.pcm")
    base.shell("am", "start", "-n", base.ACTIVITY)
    base.expect_chat("after a restart when the drive has ended")
    wait_until("the ears back", listening)
    close_card()
    say("The kettle is on the kitchen table", folder)
    time.sleep(8)
    car(True)
    time.sleep(3)
    say("The library opens again on Monday", folder)
    wait_until("the ears hearing the next time in car mode", lambda: ears_log("(?i)lab readings.*library"), 30)
    car(False)
    last = heard()
    print("  " + json.dumps(last), flush=True)
    for word in ("garden", "kettle", "kitchen", "library", "monday"):
        assert word not in words(last), f"{word!r} was said outside the one drive and is in its record"
    assert last.get("forget_at"), "reading it did not start the deletion"
    # (The lab build's own lines about its test speech aside, no word reaches the phone's log.)
    leaked = [l for l in ears_log("(?i)bridge") if "lab readings" not in l and " partial: " not in l]
    assert not leaked, f"a word of the record is in the phone's log: {leaked}"
    base.shell("run-as", base.PACKAGE, "rm", "-f", "files/lab-car-mic")


SCENARIOS = [scenario_in_front, scenario_in_talk, scenario_after_dictation, scenario_behind, scenario_not_a_phrase, scenario_mic_off, scenario_mic_off_speaking,
             scenario_one_mic,
             scenario_commands, scenario_drive, scenario_choice]


# Set by main: the lab backend, and whether its dictation is Soniox's.
LAB = None
LIVE = False
# What the lab says, for a scenario to read.
LAB_LOG = Path()


def main():
    global LAB, LIVE, LAB_LOG
    parser = argparse.ArgumentParser()
    parser.add_argument("--serial", required=True, help="a reserved lab device, never the owner's")
    parser.add_argument("--apk", required=True)
    parser.add_argument("--port", type=int, required=True, help="the port the APK was built to reach")
    parser.add_argument("--lab", default=str(ROOT / "bin" / "jevons"))
    parser.add_argument("--only", help="scenario names, comma-separated")
    parser.add_argument("--live-voice", action="store_true",
                        help="the lab's real Soniox key (login keychain): dictation is hosted, in the app's own process")
    parser.add_argument("--screen-off", action="store_true",
                        help="also turn the screen off: leaves a device with a PIN locked")
    args = parser.parse_args()
    if args.serial in OWNERS:
        raise SystemExit("Refusing to drive the owner's device")
    base.adb_serial = args.serial
    scratch = tempfile.mkdtemp(prefix="jevons-wake-journey-")
    folder = Path(tempfile.mkdtemp(prefix="jevons-wake-audio-"))
    failures = []
    LAB_LOG = folder / "lab.log"
    base.adb("install", "-r", args.apk, timeout=180)
    lab = None
    kept = silence()
    try:
        lab, host_port, code = base.start_lab(args.lab, scratch, flags=["--live-voice"] if args.live_voice else [],
                                               stderr=LAB_LOG.open("w"))
        LAB, LIVE = lab, args.live_voice
        pair(args.port, host_port, code)
        wait_until("the microphone service listening once the chat is up", listening)
        if args.live_voice:
            choose_hosted()
        for scenario in SCENARIOS + ([scenario_screen_off] if args.screen_off else []):
            name = scenario.__name__.removeprefix("scenario_")
            if args.only and name not in args.only.split(","):
                continue
            try:
                # The ears' microphone plays the last words again whenever it reopens, as when
                # hands-free goes off here: the scenario before must not be heard in this one.
                base.shell("run-as", base.PACKAGE, "rm", "-f", "files/lab-wake.pcm")
                base.shell("input", "keyevent", "KEYCODE_WAKEUP")
                base.shell("wm", "dismiss-keyguard")
                base.shell("am", "start", "-n", base.ACTIVITY)
                base.expect_chat("before " + name)
                hands_free_off()
                scenario(folder)
                print("PASS", name, flush=True)
            except AssertionError as failed:
                print("FAIL", name, "-", failed, flush=True)
                failures.append(name)
    finally:
        unsilence(kept)
        base.shell("input", "keyevent", "KEYCODE_WAKEUP", check=False)
        base.shell("cmd", "statusbar", "collapse", check=False)
        base.shell("am", "force-stop", base.PACKAGE, check=False)
        if lab is not None and lab.poll() is None:
            lab.terminate()
            lab.wait()
        shutil.rmtree(scratch, ignore_errors=True)
        shutil.rmtree(folder, ignore_errors=True)
    if failures:
        raise SystemExit("Wake journey failed: " + ", ".join(failures))
    print("Wake journey passed")


if __name__ == "__main__":
    main()
