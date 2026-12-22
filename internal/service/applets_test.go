// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAppletSocket(t *testing.T) {
	// Long macOS temporary paths may not fit sun_path.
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
	send := func(c AppletCommand) json.RawMessage {
		t.Helper()
		reply, err := Applet(root, c)
		if err != nil {
			t.Fatal(c.Op, err)
		}
		return reply
	}
	src := "return { start = function(state) applet.report(state) end }"
	send(AppletCommand{Op: "put", Name: "beeper", Title: "Beeper", About: "beeps", Source: src})
	if _, err := Applet(root, AppletCommand{Op: "start", Name: "missing"}); err == nil || !strings.Contains(err.Error(), "no applet named missing") {
		t.Fatal("start of an unknown applet", err)
	}
	// A pad that connects later catches up; one aimed elsewhere gets the row but not the run.
	stop()
	stop, err = s.StartNotices()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	fold := s.openFor(t, "fold")
	pippa := s.openFor(t, "pippa")
	row := func(l *session, cols string) string {
		t.Helper()
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.chat.scalar(t, "SELECT "+cols+" FROM applet WHERE name = 'beeper'")
	}
	if got := row(fold, "title || '/' || running || '/' || hash"); !strings.HasPrefix(got, "Beeper/0/") {
		t.Fatal("put did not reach a late pad", got)
	}
	pk := row(fold, "pk")
	device := "fold"
	send(AppletCommand{Op: "start", Name: "beeper", Device: &device, Show: true, State: map[string]json.RawMessage{"interval": json.RawMessage("90")}})
	if got := row(fold, "running || '/' || (shown_at > 0) || '/' || state"); got != `1/1/{"interval":90}` {
		t.Fatal("start on the aimed pad", got)
	}
	if got := row(pippa, "running || '/' || shown_at"); got != "0/0" {
		t.Fatal("an applet aimed at the Fold ran on Pippa", got)
	}
	at := row(fold, "state_at")
	send(AppletCommand{Op: "set", Name: "beeper", State: map[string]json.RawMessage{"interval": json.RawMessage("90")}})
	if row(fold, "state_at") != at {
		t.Fatal("an unchanged state moved state_at")
	}
	send(AppletCommand{Op: "poke", Name: "beeper", Keys: []string{"test"}})
	send(AppletCommand{Op: "set", Name: "beeper", State: map[string]json.RawMessage{"interval": json.RawMessage("null")}})
	var state map[string]int64
	if err := json.Unmarshal([]byte(row(fold, "state")), &state); err != nil || state["test"] == 0 || len(state) != 1 {
		t.Fatal("poke and removal by null", row(fold, "state"))
	}
	send(AppletCommand{Op: "set", Name: "beeper", State: map[string]json.RawMessage{"topic": json.RawMessage("true")}})
	const card = "SELECT COUNT(*) FROM topic WHERE action='applet:beeper' AND ephemeral=1"
	if fold.chat.scalar(t, card) != "1" {
		t.Fatal("running applet has no topic")
	}
	send(AppletCommand{Op: "set", Name: "beeper", State: map[string]json.RawMessage{"topic": json.RawMessage("null")}})
	if fold.chat.scalar(t, card) != "0" {
		t.Fatal("withdrawn applet still has a topic")
	}
	// This pad's own report is what list shows.
	fold.deviceMu.Lock()
	fold.mu.Lock()
	for _, q := range []string{
		"CREATE TABLE applet_status (pk INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, hash TEXT NOT NULL, running INTEGER NOT NULL, shown INTEGER NOT NULL, closed INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT '{}', problem TEXT NOT NULL DEFAULT '', at INTEGER NOT NULL, stopped INTEGER NOT NULL DEFAULT -1)",
		`INSERT INTO applet_status (name, hash, running, shown, status, problem, at) VALUES ('beeper', 'h', 1, 1, '{"beeping":true}', '` + strings.Repeat("é", 3000) + `', 5)`,
	} {
		if err := fold.device.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	fold.mu.Unlock()
	fold.deviceMu.Unlock()
	var list []AppletInfo
	if err := json.Unmarshal(send(AppletCommand{Op: "list"}), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Source != "" || !list[0].Running || len(list[0].Pads) != 1 || string(list[0].Pads[0].Status) != `{"beeping":true}` {
		t.Fatalf("list: %+v", list)
	}
	if p := list[0].Pads[0].Problem; len(p) > maxAppletProblem || !utf8.ValidString(p) || !strings.HasPrefix(p, "éé") {
		t.Fatalf("a pad's long problem is not cut to %d bytes of text: %d bytes", maxAppletProblem, len(p))
	}
	if list[0].Pads[0].Stopped {
		t.Fatal("list says the owner stopped a running applet")
	}
	// The owner stops this start on the pad; the agent's next start is a new one.
	started := row(fold, "started_at")
	fold.deviceMu.Lock()
	fold.mu.Lock()
	if err := fold.device.db.Exec("UPDATE applet_status SET running = 0, stopped = " + started); err != nil {
		t.Fatal(err)
	}
	fold.mu.Unlock()
	fold.deviceMu.Unlock()
	stopped := func() bool {
		t.Helper()
		var list []AppletInfo
		if err := json.Unmarshal(send(AppletCommand{Op: "list"}), &list); err != nil || len(list) != 1 || len(list[0].Pads) != 1 {
			t.Fatalf("list: %+v %v", list, err)
		}
		return list[0].Pads[0].Stopped
	}
	if !stopped() {
		t.Fatal("list does not say the owner stopped it")
	}
	send(AppletCommand{Op: "set", Name: "beeper", State: map[string]json.RawMessage{"x": json.RawMessage("1")}})
	send(AppletCommand{Op: "set", Name: "beeper", State: map[string]json.RawMessage{"x": json.RawMessage("null")}})
	if row(fold, "started_at") != started || !stopped() {
		t.Fatal("a change of state counted as a start")
	}
	send(AppletCommand{Op: "start", Name: "beeper", Device: &device})
	if row(fold, "started_at") == started || stopped() {
		t.Fatal("a new start did not replace the one the owner stopped")
	}
	var one AppletInfo
	if err := json.Unmarshal(send(AppletCommand{Op: "get", Name: "beeper"}), &one); err != nil || one.Source != src {
		t.Fatal("get gives the source", err)
	}
	// A new source keeps the row and the agent's wishes.
	send(AppletCommand{Op: "put", Name: "beeper", Title: "Beeper", Source: src + "\n"})
	if row(fold, "pk") != pk || row(fold, "running") != "1" {
		t.Fatal("put moved the row or dropped its run")
	}
	send(AppletCommand{Op: "stop", Name: "beeper"})
	if got := row(fold, "running || '/' || (hidden_at >= shown_at)"); got != "0/1" {
		t.Fatal("stop", got)
	}
	send(AppletCommand{Op: "remove", Name: "beeper"})
	if got := row(fold, "COUNT(*)"); got != "0" {
		t.Fatal("remove left the row", got)
	}
	if got := row(pippa, "COUNT(*)"); got != "0" {
		t.Fatal("remove left Pippa's row", got)
	}
}

func TestAppletInput(t *testing.T) {
	long := strings.Repeat("x", maxAppletSource+1)
	empty := ""
	for _, c := range []AppletCommand{
		{Op: "nope", Name: "a"},
		{Op: "put", Name: "Bad", Title: "t", Source: "return {}"},
		{Op: "put", Name: "a", Title: "", Source: "return {}"},
		{Op: "put", Name: "a", Title: "two\nlines", Source: "return {}"},
		{Op: "put", Name: "a", Title: "t", Source: long},
		{Op: "put", Name: "a", Title: "t", Source: "nul\x00"},
		{Op: "set", Name: "a"},
		{Op: "set", Name: "a", State: map[string]json.RawMessage{"bad key": json.RawMessage("1")}},
		{Op: "set", Name: "a", State: map[string]json.RawMessage{"k": json.RawMessage("{")}},
		{Op: "stop", Name: "a", State: map[string]json.RawMessage{"k": json.RawMessage("1")}},
		{Op: "poke", Name: "a"},
		{Op: "stop", Name: "a", Device: &empty},
		{Op: "show", Name: "a", Show: true},
		{Op: "list", Name: "a"},
	} {
		if c.Op == "set" && c.State == nil {
			// set with nothing to set is refused by the CLI; the service takes it as a no-op.
			continue
		}
		if err := c.validate(); err == nil {
			t.Errorf("accepted %+v", c)
		}
	}
	b, err := openAppletBook("")
	if err != nil {
		t.Fatal(err)
	}
	defer b.close()
	if _, err := b.apply(AppletCommand{Op: "put", Name: "a", Title: "A", Source: "return {}"}, 1); err != nil {
		t.Fatal(err)
	}
	big := json.RawMessage(`"` + strings.Repeat("y", maxAppletState) + `"`)
	if _, err := b.apply(AppletCommand{Op: "set", Name: "a", State: map[string]json.RawMessage{"k": big}}, 2); err == nil {
		t.Error("accepted an oversized state")
	}
}

// list carries every applet's state and each pad's report, which together
// pass the request limit with a handful of applets; the reply has its own.
func TestAppletListLarge(t *testing.T) {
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
	big := json.RawMessage(`"` + strings.Repeat("y", maxAppletState-20) + `"`)
	const n = 16
	for i := range n {
		name := fmt.Sprintf("a%d", i)
		for _, c := range []AppletCommand{
			{Op: "put", Name: name, Title: "A", About: strings.Repeat("z", maxAppletAbout), Source: "return {}"},
			{Op: "set", Name: name, State: map[string]json.RawMessage{"k": big}},
		} {
			if _, err := Applet(root, c); err != nil {
				t.Fatal(c.Op, err)
			}
		}
	}
	reply, err := Applet(root, AppletCommand{Op: "list"})
	if err != nil {
		t.Fatal("list of large applets:", err)
	}
	var list []AppletInfo
	if err := json.Unmarshal(reply, &list); err != nil || len(list) != n || len(reply) <= maxNoticeBytes {
		t.Fatalf("list: %d applets in %d bytes, %v", len(list), len(reply), err)
	}
}

func TestAppletTimes(t *testing.T) {
	b, err := openAppletBook("")
	if err != nil {
		t.Fatal(err)
	}
	defer b.close()
	apply := func(c AppletCommand, now int64) appletRow {
		t.Helper()
		if _, err := b.apply(c, now); err != nil {
			t.Fatal(c.Op, err)
		}
		row, err := b.one("a")
		if err != nil || row == nil {
			t.Fatal(err)
		}
		return *row
	}
	fold := "fold"
	apply(AppletCommand{Op: "put", Name: "a", Title: "A", Source: "return {}"}, 1)
	r := apply(AppletCommand{Op: "start", Name: "a", Device: &fold, Show: true}, 1000)
	if r.Device != "fold" || r.ShownAt != 1000 {
		t.Fatalf("start --device fold --show: %+v", r)
	}
	// The clock set back: a hide must still come after the show, a show after the hide.
	r = apply(AppletCommand{Op: "hide", Name: "a"}, 500)
	if r.HiddenAt <= r.ShownAt {
		t.Fatalf("a hide on a clock set back is older than the show: %+v", r)
	}
	r = apply(AppletCommand{Op: "show", Name: "a"}, 400)
	if r.ShownAt <= r.HiddenAt || r.Device != "fold" {
		t.Fatalf("a show on a clock set back: %+v", r)
	}
	r = apply(AppletCommand{Op: "set", Name: "a", State: map[string]json.RawMessage{"k": json.RawMessage("1")}}, 300)
	if r.StateAt <= r.ShownAt {
		t.Fatalf("a new state on a clock set back is not newer: %+v", r)
	}
	// Stopped and started again without --device, it runs on every pad.
	apply(AppletCommand{Op: "stop", Name: "a"}, 2000)
	r = apply(AppletCommand{Op: "start", Name: "a"}, 3000)
	if r.Device != "" || !r.Running {
		t.Fatalf("start without --device kept the old pad: %+v", r)
	}
}
