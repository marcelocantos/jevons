// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// Three tickers at once: each its own row, topic, name and sound; relabelled,
// changed and stopped one at a time, beside one started the old way.
func TestAppletRuns(t *testing.T) {
	b, err := openAppletBook("")
	if err != nil {
		t.Fatal(err)
	}
	defer b.close()
	now := int64(1000)
	do := func(op, name string, state map[string]string) []string {
		t.Helper()
		now += 10
		c := AppletCommand{Op: op, Name: name, State: map[string]json.RawMessage{}}
		for k, v := range state {
			c.State[k] = json.RawMessage(v)
		}
		if op == "put" {
			c.Title, c.About, c.Source = "Ticker", "about", "return {} -- "+state["v"]
			c.State = nil
		}
		gone, err := b.apply(c, now)
		if err != nil {
			t.Fatal(op, name, err)
		}
		return gone
	}
	type state struct {
		Label, Sound     string
		Topic            bool
		Origin, Interval int64
	}
	get := func(name string) (appletRow, state) {
		t.Helper()
		r, err := b.one(name)
		if err != nil || r == nil {
			t.Fatal(name, err)
		}
		var s state
		if err := json.Unmarshal([]byte(r.State), &s); err != nil {
			t.Fatal(err)
		}
		return *r, s
	}
	do("put", "beeper", nil)
	// One from before sounds had names, still running, has the three beeps.
	if err := b.db.Exec(`UPDATE applet SET running = 1, state = '{"topic":true,"interval":30,"origin":5,"beeping":true}'`); err != nil {
		t.Fatal(err)
	}
	do("start", "beeper/eggs", map[string]string{"interval": "60"})
	do("start", "beeper/long-stretch", map[string]string{"interval": "90", "label": `"Stretch"`})
	eggs, e := get("beeper/eggs")
	stretch, s := get("beeper/long-stretch")
	if eggs.title() != "Eggs" || stretch.title() != "Stretch" || !e.Topic || !s.Topic || e.Interval != 60 || s.Interval != 90 || !eggs.Running {
		t.Fatalf("eggs %+v %+v, stretch %+v %+v", eggs, e, stretch, s)
	}
	if e.Sound == "" || s.Sound == "" || e.Sound == s.Sound || e.Sound == "three" || s.Sound == "three" {
		t.Fatalf("sounds are shared: eggs %q, stretch %q, beside the old one's three beeps", e.Sound, s.Sound)
	}
	if _, old := get("beeper"); old.Interval != 30 || old.Origin != 5 {
		t.Fatalf("the ticker started the old way changed: %+v", old)
	}
	// A new label or sound leaves the clock alone; an interval starts it over.
	do("set", "beeper/eggs", map[string]string{"label": `"Soft eggs"`, "sound": `"Cuckoo"`})
	r, after := get("beeper/eggs")
	if r.title() != "Soft eggs" || after.Sound != "cuckoo" || after.Origin != e.Origin {
		t.Fatalf("relabelled: %+v %+v", r, after)
	}
	do("set", "beeper/eggs", map[string]string{"interval": "45"})
	if _, after = get("beeper/eggs"); after.Interval != 45 || after.Origin == e.Origin {
		t.Fatalf("new interval: %+v", after)
	}
	// The owner's choice on a pad, against the version it saw.
	r, _ = get("beeper/eggs")
	now += 10
	if _, err := b.apply(AppletCommand{Op: "set", Name: "beeper/eggs", clock: &tickerClock{Revision: r.StateAt, Origin: after.Origin, Sound: "gallop"}}, now); err != nil {
		t.Fatal(err)
	}
	if _, chosen := get("beeper/eggs"); chosen.Sound != "gallop" || chosen.Origin != after.Origin {
		t.Fatalf("the owner's choice: %+v", chosen)
	}
	// A new source reaches every run and stops none.
	do("put", "beeper", map[string]string{"v": "2"})
	main, _ := get("beeper")
	if r, _ = get("beeper/eggs"); r.Source != main.Source || r.Hash != main.Hash || !r.Running || r.title() != "Soft eggs" {
		t.Fatalf("a run was left on the old source: %+v", r)
	}
	// Stopped, a run is gone, and only it.
	if gone := do("stop", "beeper/eggs", nil); len(gone) != 1 || gone[0] != "beeper/eggs" {
		t.Fatal(gone)
	}
	if rows, _ := b.rows("WHERE running = 1"); len(rows) != 2 {
		t.Fatalf("%d left running", len(rows))
	}
	// Every sound is given out before one is used twice.
	seen := map[string]bool{"three": true, s.Sound: true}
	for _, n := range []string{"a", "b", "c", "d", "e", "f"} {
		do("start", "beeper/"+n, nil)
		_, one := get("beeper/" + n)
		if seen[one.Sound] {
			t.Fatalf("%s got %s, which another has", n, one.Sound)
		}
		seen[one.Sound] = true
	}
	for _, c := range []AppletCommand{
		{Op: "start", Name: "other/x"},
		{Op: "stop", Name: "beeper/none"},
		{Op: "put", Name: "beeper/x", Title: "T", Source: "return {}"},
		{Op: "start", Name: "beeper/x", State: map[string]json.RawMessage{"sound": json.RawMessage(`"kazoo"`)}},
		{Op: "start", Name: "beeper/x", State: map[string]json.RawMessage{"label": json.RawMessage(`5`)}},
	} {
		if _, err := b.apply(c, now); err == nil {
			t.Errorf("accepted %+v", c)
		}
	}
	if gone := do("remove", "beeper", nil); len(gone) != 8 {
		t.Fatalf("remove took %v", gone)
	}
}

func TestAppletPadNames(t *testing.T) {
	root, err := os.MkdirTemp("", "ja-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	s := openServerIn(t, root)
	stop, err := s.StartNotices()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	for _, d := range []Device{{ID: "1", Name: "Pixel 11 Pro Fold", Chat: true}, {ID: "2", Name: "iPad Pro", Chat: true}, {ID: "3", Name: "Pixel 8", Chat: true}} {
		if _, err := s.sessionFor(d, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.changeApplet(AppletCommand{Op: "put", Name: "beeper", Title: "Ticker", Source: "return {}"}); err != nil {
		t.Fatal(err)
	}
	start := func(device string) error {
		_, err := s.changeApplet(AppletCommand{Op: "start", Name: "beeper/eggs", Device: &device})
		return err
	}
	ran := func(id string) string {
		l := s.sessions[id]
		return l.chat.scalar(t, "SELECT COALESCE(MAX(running), 0) FROM applet WHERE name = 'beeper/eggs'")
	}
	if err := start("fold"); err != nil || ran("1") != "1" || ran("2") != "0" {
		t.Fatal("a part of one pad's name", err, ran("1"), ran("2"))
	}
	for _, bad := range []string{"Kindle", "Pixel"} {
		err := start(bad)
		if err == nil || !strings.Contains(err.Error(), "Pixel 11 Pro Fold, Pixel 8, iPad Pro") {
			t.Errorf("%s: %v", bad, err)
		}
	}
	if err := start("PIXEL 8"); err != nil || ran("3") != "1" || ran("1") != "0" {
		t.Fatal("a whole name wins over a part", err)
	}
	const topics = "SELECT COUNT(*) FROM topic WHERE action = 'applet:beeper/eggs' AND title = 'Eggs'"
	if got := s.sessions["3"].chat.scalar(t, topics); got != "1" {
		t.Fatal("the run's topic", got)
	}
	if _, err := s.changeApplet(AppletCommand{Op: "stop", Name: "beeper/eggs"}); err != nil {
		t.Fatal(err)
	}
	if got := s.sessions["3"].chat.scalar(t, topics); got != "0" || ran("3") != "0" {
		t.Fatal("a stopped run is still there", got)
	}
}
