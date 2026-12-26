// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A car low and parked with nothing plugged in is warned about; the card
// holds its occurrence while it stands, and goes when the car is plugged in
// or clearly back above the level.
func TestLowChargeCard(t *testing.T) {
	at := time.Date(2026, 12, 25, 22, 41, 0, 0, time.UTC).UnixMilli()
	car := func(soc, state, gear string) carFacts {
		return carFacts{revision: "r", Vehicles: []carVehicle{{ID: "c", Name: "Bingo"}}, Facts: []carFact{
			{Car: "c", Field: "DetailedChargeState", Kind: "enum", Value: "DetailedChargeState" + state},
			{Car: "c", Field: "Gear", Kind: "enum", Value: gear},
			{Car: "c", Field: "Soc", Kind: "float", Value: soc, At: at},
		}}
	}
	up := map[string]string{"c/low": "Bingo is at 27% and heading for 20%"}
	for name, c := range map[string]struct {
		facts    carFacts
		standing map[string]string
		op       string
	}{
		"low and unplugged":     {car("27.3", "Disconnected", "ShiftStateP"), nil, "raise"},
		"asleep, gear not said": {car("30", "Disconnected", ""), nil, "raise"},
		"above the level":       {car("31", "Disconnected", "ShiftStateP"), nil, ""},
		"driving":               {car("22", "Disconnected", "ShiftStateD"), nil, ""},
		"charging":              {car("22", "Charging", "ShiftStateP"), nil, ""},
		"plugged, no power":     {car("22", "NoPower", "ShiftStateP"), up, "clear"},
		"state unknown":         {car("22", "Unknown", "ShiftStateP"), nil, ""},
		"plugged in":            {car("27", "Charging", "ShiftStateP"), up, "clear"},
		"hovering above":        {car("32", "Disconnected", "ShiftStateP"), up, ""},
		"clearly above":         {car("33", "Disconnected", "ShiftStateP"), up, "clear"},
		"same reading":          {car("27.2", "Disconnected", "ShiftStateP"), up, ""},
		"one point up":          {car("28", "Disconnected", "ShiftStateP"), up, ""},
		"fallen":                {car("26", "Disconnected", "ShiftStateP"), up, "raise"},
		"car gone":              {carFacts{revision: "r2"}, up, "clear"},
		"nothing read yet":      {carFacts{problem: "Car feed unavailable."}, up, ""},
		"the sample stays":      {car("80", "Disconnected", "ShiftStateP"), map[string]string{carSampleKey: "x"}, ""},
	} {
		n := lowChargeNotices(c.facts, carWarnBelow, c.standing, nil, time.UTC)
		got := ""
		if len(n) == 1 {
			got = n[0].Op
			if err := n[0].validate(); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
		if len(n) > 1 || got != c.op {
			t.Errorf("%s: %+v, want %q", name, n, c.op)
		}
	}
	n := lowChargeNotices(car("27.3", "Disconnected", "ShiftStateP"), carWarnBelow, nil, nil, time.UTC)[0]
	if n.Title != "Bingo is at 27% and heading for 20%" || n.Severity != "warning" ||
		n.Body != "At 20% it starts limiting features. Put it on charge.\n\nRead Fri 10:41 pm." {
		t.Fatalf("words: %q %q", n.Title, n.Body)
	}
	if n := lowChargeNotice("c/low", "Bingo", 18, time.UnixMilli(at)); n.Title != "Bingo is at 18% and limiting features" {
		t.Fatalf("below the limit: %q", n.Title)
	}
	// The setting moves the level.
	if n := lowChargeNotices(car("38", "Disconnected", "ShiftStateP"), 40, nil, nil, time.UTC); len(n) != 1 {
		t.Fatalf("a level of 40 gave %+v", n)
	}
}

// Every source of a card is dismissed by the pad's one row, the same
// occurrence stays gone however it is raised again, and a new one shows.
// The warning about who approves alone needs a fingerprint.
func TestEveryCardSourceCanBeDismissed(t *testing.T) {
	w := newSecretWorld(t, nil)
	feed := w.server.topics
	shown := func(id string) bool {
		t.Helper()
		if err := w.l.projectTopics(); err != nil {
			t.Fatal(err)
		}
		return w.l.chat.scalar(t, "SELECT count(*) FROM topic WHERE id = '"+id+"'") == "1"
	}
	at := time.Now().UnixMilli()
	for _, prefix := range slices.Sorted(maps.Keys(contextSources)) {
		id := prefix + "x1"
		if prefix == "notice:" {
			id = "notice:car/x1/low"
		}
		items := func() map[string]contextTopic {
			return map[string]contextTopic{id: toolTopic(NoticeChange{Source: "car", Key: "x", Title: "A card", Severity: "warning"}, time.Now().UnixMilli())}
		}
		raise := func(m map[string]contextTopic) {
			t.Helper()
			if err := feed.replaceContext(id, false, m); err != nil {
				t.Fatal(err)
			}
		}
		w.l.mu.Lock()
		raise(items())
		if !shown(id) {
			t.Fatalf("%s is not listed", id)
		}
		at++
		if err := w.l.snoozeTopic(id, "dismiss", at, w.l.known[id]); err != nil {
			t.Fatal(err)
		}
		if shown(id) {
			t.Errorf("%s was not dismissed", id)
		}
		raise(items())
		if shown(id) {
			t.Errorf("%s came back without being raised anew", id)
		}
		raise(nil)
		raise(items())
		if !shown(id) {
			t.Errorf("%s raised again is still dismissed", id)
		}
		raise(nil)
		w.l.mu.Unlock()
	}
	warning := stepUpWarningPrefix + "x"
	w.l.mu.Lock()
	defer w.l.mu.Unlock()
	if err := feed.replaceContext(warning, false, map[string]contextTopic{warning: {Title: "Who approves changed", Severity: "warning"}}); err != nil {
		t.Fatal(err)
	}
	shown(warning)
	if err := w.l.snoozeTopic(warning, "dismiss", at+1, w.l.known[warning]); err != nil {
		t.Fatal(err)
	}
	if !shown(warning) {
		t.Fatal("a tap dismissed a warning that takes a fingerprint")
	}
}

// The car/low link's row raises a sample card, once a tap: a dismissed one
// shows again at the next tap, not at the next read of the same row.
func TestSampleLowChargeCard(t *testing.T) {
	w := newSecretWorld(t, nil)
	device := clientLink(t, deviceDDL+"\nCREATE TABLE car_sample (pk INTEGER PRIMARY KEY, at INTEGER NOT NULL);", false)
	l := &session{feed: w.server.topics, device: device}
	take := func() {
		t.Helper()
		if err := l.takeCarSample(); err != nil {
			t.Fatal(err)
		}
	}
	card := func() contextTopic {
		w.server.topics.mu.Lock()
		defer w.server.topics.mu.Unlock()
		return w.server.topics.state.Context["notice:car/"+carSampleKey]
	}
	take()
	if card().Badge != "" {
		t.Fatal("a sample with no tap")
	}
	tap := time.Now().UnixMilli()
	device.write(t, "INSERT INTO car_sample (pk, at) VALUES (1, "+strconv.FormatInt(tap, 10)+")")
	take()
	first := card()
	if first.Badge == "" || !strings.HasPrefix(first.Summary, "A sample, not a real reading.") {
		t.Fatalf("sample: %+v", first)
	}
	take()
	if card().Hash != first.Hash {
		t.Fatal("the same tap raised it again")
	}
	device.write(t, "UPDATE car_sample SET at = "+strconv.FormatInt(tap+1, 10))
	take()
	if card().Hash == first.Hash {
		t.Fatal("a new tap is not a new occurrence")
	}
}
