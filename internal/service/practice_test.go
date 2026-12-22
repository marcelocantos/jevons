// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestPracticeSocket(t *testing.T) {
	root, err := os.MkdirTemp("", "jp-")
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
	put := func(raw string) string {
		t.Helper()
		msg, err := Practice(root, strings.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		return msg
	}
	put(`{"op":"place","device":"Test","name":"Island","place":{"north":0,"east":0,"radius":200,"route":[[-5000,0],[0,0]],"width":100}}`)
	got := put(`{"op":"rule","device":"Test","name":"arrival","rule":{"when":["all",["motion","car"],["eta","Island",240,300]],"action":"signal"}}`)
	if got != "Would message once per trip when (in a car and 240–300 seconds from Island). Practice only." {
		t.Fatal(got)
	}
	for _, def := range []string{
		`{"when":["inside","Unknown"],"action":"signal"}`,
		`{"when":["inside","Island"],"action":"send"}`,
		`{"when":["inside","Island"],"action":"signal","recipient":"test"}`,
		`{"when":["eta","Island",400,300],"action":"signal"}`,
		`{"when":["motion","car"],"action":"check"}`,
	} {
		if _, err := Practice(root, strings.NewReader(`{"op":"rule","device":"Test","name":"arrival","rule":`+def+"}")); err == nil {
			t.Fatal("accepted", def)
		}
	}
	pad := func(name string) *session {
		l, err := s.sessionFor(Device{ID: name, Name: name, Chat: true}, false)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	a, b := pad("Test"), pad("Other")
	if a.chat.scalar(t, "SELECT COUNT(*) FROM practice_fact") != "2" || b.chat.scalar(t, "SELECT COUNT(*) FROM practice_fact") != "0" {
		t.Fatal("wrong projection")
	}
	now := time.Now()
	old := practiceRow{"decision", "old", `{"reason":"uncertain"}`, 0, now.Add(-practiceLife).UnixMilli()}
	recent := practiceRow{"decision", "recent", `{"reason":"matched"}`, 0, now.UnixMilli()}
	unsafe := practiceRow{"decision", "unsafe", `{"lat":0}`, 0, now.UnixMilli()}
	budget := practiceRow{"gap", "b", `{"reason":"budget"}`, 0, now.UnixMilli()}
	cooled := practiceRow{"decision", "cooled", `{"reason":"cooldown"}`, 0, now.UnixMilli()}
	if _, err := s.practice.take("Test", []practiceRow{old, recent, unsafe, budget, cooled}); err != nil {
		t.Fatal(err)
	}
	kept, err := s.practice.rows("Test")
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, row := range kept {
		names[row.kind+"/"+row.name] = true
	}
	if !names["gap/b"] || !names["decision/cooled"] || names["decision/unsafe"] {
		t.Fatal("categorical reasons", names)
	}
	if changed, err := s.practice.prune(now); err != nil || !changed {
		t.Fatal("expired", err)
	}
	if err := s.sharePractice(); err != nil {
		t.Fatal(err)
	}
	if a.chat.scalar(t, "SELECT COUNT(*) FROM practice_fact WHERE kind='decision' AND name='recent'") != "1" ||
		a.chat.scalar(t, "SELECT COUNT(*) FROM practice_fact WHERE name='old'") != "0" {
		t.Fatal("retention")
	}
	put(`{"op":"forget","device":"Test"}`)
	if changed, err := s.practice.take("Test", []practiceRow{recent}); err != nil || changed {
		t.Fatal("resurrection", err)
	}
	if a.chat.scalar(t, "SELECT COUNT(*) FROM practice_fact WHERE kind='decision'") != "0" {
		t.Fatal("not forgotten")
	}
}

// The owner removes a place from the phone. The service keeps the tombstone
// and not the position, a stale copy cannot bring the place back, and a rule
// cannot be written against a place that is gone.
func TestPracticePlaceRemoval(t *testing.T) {
	root, err := os.MkdirTemp("", "jp-")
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
	put := func(raw string) error {
		_, err := Practice(root, strings.NewReader(raw))
		return err
	}
	if err := put(`{"op":"place","device":"Test","name":"home","place":{"north":-37000,"east":144000,"radius":200}}`); err != nil {
		t.Fatal(err)
	}
	l, err := s.sessionFor(Device{ID: "Test", Name: "Test", Chat: true}, false)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli() + 1000
	if changed, err := s.practice.take("Test", []practiceRow{{"place", "home", `{"gone":true}`, 0, now}}); err != nil || !changed {
		t.Fatal("tombstone refused", changed, err)
	}
	if err := s.sharePractice(); err != nil {
		t.Fatal(err)
	}
	for _, db := range []string{l.chat.scalar(t, "SELECT value FROM practice_fact WHERE kind='place' AND name='home'")} {
		if db != `{"gone":true}` {
			t.Fatal("the position outlived its removal", db)
		}
	}
	stale := practiceRow{"place", "home", `{"north":-37000,"east":144000,"radius":200}`, 0, now - 500}
	if changed, err := s.practice.take("Test", []practiceRow{stale}); err != nil || changed {
		t.Fatal("a stale copy brought the place back", changed, err)
	}
	if changed, _ := s.practice.take("Test", []practiceRow{{"place", "home", `{"gone":true,"north":1,"east":1}`, 0, now + 1}}); changed {
		t.Fatal("a tombstone carrying a position was kept")
	}
	if err := put(`{"op":"rule","device":"Test","name":"arrival","rule":{"when":["inside","home"],"action":"signal"}}`); err == nil {
		t.Fatal("a rule was written against a removed place")
	}
	fresh := practiceRow{"place", "home", `{"north":1,"east":2,"radius":200}`, 0, now + 2}
	if changed, err := s.practice.take("Test", []practiceRow{fresh}); err != nil || !changed {
		t.Fatal("saving the name again was refused", changed, err)
	}
}
