// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/service"
)

func TestPadHeardCommand(t *testing.T) {
	now := time.UnixMilli(1_800_000_060_000)
	drives := []service.HeardDrive{
		{DeviceID: "y4", Name: "Fold", Connected: true, Knows: true, Drive: "d1", Began: 1_800_000_000_000, Ended: 1_800_000_040_000, Why: "car mode ended", Forget: 1_800_003_660_000,
			Routes: []service.HeardRoute{{At: 1_800_000_003_000, What: "car mic", Detail: "call link instead: refused"}, {At: 1_800_000_031_000, What: "audio", Detail: "back from the call link: speech goes to bluetooth_a2dp"}},
			Stretches: []service.HeardStretch{
				{At: 1_800_000_001_000, Ms: 1300, AnswerMs: 210, Ended: "quiet", Readings: "hey seven\nhay stephen", Written: "hey seven\nhay stephen", Partials: "300 hey|hay", Match: "none", Mic: "VOICE_RECOGNITION (unprocessed), the phone's microphones", Level: 3277, Peak: 6000, Room: 328, RoomEnd: 340},
				{At: 1_800_000_005_000, Ms: 1300, Ended: "quiet", Readings: "Hey Evans", Written: "Hey Evans", Match: "near", Said: "hey evans", Near: "asked", Checked: "failed: the Mac could not be reached"},
				{At: 1_800_000_009_000, Ms: 12000, Ended: "at its longest", Trouble: "the recogniser made out no words"},
				{At: 1_800_000_030_000, Ms: 1300, Ended: "a phrase was taken", Readings: "hey jevons", Match: "matched", Matched: "wake", Said: "hey jevons"},
			}},
		{DeviceID: "ip", Name: "iPad", Connected: true, Knows: true},
	}
	var asked service.HeardCommand
	var out bytes.Buffer
	run := func(args ...string) error {
		out.Reset()
		return padHeardCommand("/home", args, &out, func(_ string, c service.HeardCommand) ([]service.HeardDrive, error) {
			asked = c
			return drives, nil
		}, now)
	}
	if err := run("Fold", "--keep"); err != nil || asked.Device != "Fold" || !asked.Keep {
		t.Fatal(asked, err)
	}
	for _, want := range []string{
		"Fold (y4): drive d1, began", "car mode ended. Recording is off.",
		"4 stretches: 1 matched, 1 near misses, 1 no match, 1 not looked at.",
		`no match: closest to “Hey Jevons” was "hey seven", score 0.67`,
		`reading 2: "hay stephen"`, `+300 ms "hey|hay"`,
		"mic: VOICE_RECOGNITION (unprocessed), the phone's microphones; ended: quiet; words came 210 ms after",
		"level -20 dBFS, peak -15 dBFS; room -40 dBFS before, -40 dBFS after; +20 dB over the room",
		`near miss ("hey evans", score 0.78)`, "second hearing through the Mac: failed: the Mac could not be reached",
		"12.0 s  not looked at: the recogniser made out no words",
		`matched (wake: "hey jevons")`, "These words are deleted at",
		"iPad (ip): no drive recorded yet",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in\n%s", want, out.String())
		}
	}
	if s := out.String(); !(strings.Index(s, "hey seven") < strings.Index(s, "car mic: call link instead: refused") && strings.Index(s, "car mic: ") < strings.Index(s, "hey evans") && strings.Index(s, "matched (wake") < strings.Index(s, "back from the call link")) {
		t.Errorf("not in the order it happened:\n%s", s)
	}
	drives = []service.HeardDrive{{DeviceID: "y4", Name: "Fold", Connected: true, Knows: true, Drive: "d1", Began: 1_800_000_000_000,
		Ended: 1_800_000_060_000, Why: "no words heard (car mode ended)",
		Stretches: []service.HeardStretch{{At: 1_800_000_001_000, Ms: 12000, Ended: "at its longest"}}}}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "The next time in car mode is recorded too.") || strings.Contains(s, "Recording is off") {
		t.Errorf("a record with no words is not the drive:\n%s", s)
	}
	if err := run("--what"); err == nil {
		t.Fatal("an unknown flag was taken")
	}
}
