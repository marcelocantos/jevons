// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/service"
)

func TestPadViewCommand(t *testing.T) {
	now := time.UnixMilli(1_800_000_060_000)
	body := `{"v":1,"sheet":"jevonsSettings","platform":"android","settings":["Settings","Connections"],
		"topic":{"id":"lunch","name":"Lunch"},
		"c":[{"nav":"Connections","bar":[{"b":"Back","id":"settings.back"},{"b":"Done","id":"jevons.settings.done"}],
		"c":[{"h":"Devices","c":[{"b":"Paired devices…","id":"devices.open"},{"b":"Send?","id":"topics.pick.t1","say":"Message to send: Waiting for you"},{"t":"This device approves with your fingerprint."}]},
		{"h":"","c":[{"toggle":"Left-handed","v":true},{"field":"Message","filled":12},{"busy":"Pairing…"}]},
		{"transcript":64,"total":80,"at_end":false,"topic":"Lunch","newest":[{"id":"a1","from":"agent","t":"Done."}]}]}]}`
	view := service.PadView{DeviceID: "y4", Name: "Fold", Connected: true, Front: true, FrontAt: 1_800_000_000_000,
		Screen: &service.PadViewRow{Body: json.RawMessage(body), Bundle: "0123456789abcdef", At: 1_800_000_048_000}, Served: "0123456789abcdef",
		Kept: map[string]string{"settings": "settings.section.connections", "focus": "",
			"scroll": `{"thread":"t1","message":"a397","position":397,"offset":-40}`}}
	run := func(v service.PadView, args ...string) (string, service.PadViewCommand, error) {
		var out bytes.Buffer
		var asked service.PadViewCommand
		err := padViewCommand("/home", args, &out, func(_ string, c service.PadViewCommand) (service.PadView, error) {
			asked = c
			return v, nil
		}, now)
		return out.String(), asked, err
	}
	out, asked, err := run(view, "Fold")
	if err != nil || asked.Device != "Fold" {
		t.Fatal(asked, err)
	}
	for _, want := range []string{
		"Fold (y4): Jevons in front since",
		"(1m ago)",
		"View written",
		"(12s ago) by bundle 0123456789ab\n",
		"Showing: sheet jevonsSettings · Settings › Connections · topic \"Lunch\" (lunch)",
		"== Connections ==",
		"bar: [Back] · [Done]",
		"  Devices:\n    [Paired devices…]\n    [Send?] (announced as \"Message to send: Waiting for you\")\n    This device approves with your fingerprint.",
		"Left-handed: on (toggle)",
		`field "Message": 12 characters typed`,
		"… Pairing…",
		"Conversation: 64 messages drawn of 80 held, scrolled up from the end, newest under topic \"Lunch\"",
		"agent a1: Done.",
		"Kept to put back after an update: focus=(none), scroll=message a397, 40 pt down it, settings=settings.section.connections",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	// --json is the service's answer as it is; with no device, the service chooses.
	out, asked, err = run(view, "--json")
	if err != nil || asked.Device != "" || !strings.Contains(out, `"sheet":"jevonsSettings"`) {
		t.Fatal(out, err)
	}
	// Nothing to show is a failure, with the reason.
	for _, v := range []service.PadView{{DeviceID: "y4", Name: "Fold"}, {DeviceID: "y4", Name: "Fold", Connected: true}} {
		out, _, err := run(v)
		if err == nil || !strings.Contains(out, "Fold (y4)") {
			t.Fatalf("%+v: %q %v", v, out, err)
		}
	}
	if _, _, err := run(view, "a", "b"); err == nil {
		t.Fatal("two devices accepted")
	}
}

func TestKeptScrollWords(t *testing.T) {
	for value, want := range map[string]string{
		"": "at the end",
		`{"thread":"t","message":"a1","offset":0}`:              "message a1, at the top",
		`{"thread":"t","message":"a1","offset":24}`:             "message a1, 24 pt below the top",
		`{"thread":"t","message":"q2","offset":-8,"line":true}`: "the topic line above message q2, 8 pt down it",
		"not json": "not json",
	} {
		if got := keptWords("scroll", value); got != want {
			t.Errorf("%q: %q, want %q", value, got, want)
		}
	}
	if got := keptWords("focus", ""); got != "(none)" {
		t.Errorf("focus: %q", got)
	}
}
