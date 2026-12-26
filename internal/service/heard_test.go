// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"testing"
	"time"
)

// A drive's record is read from the pad's replica as it wrote it, and only
// the reading of a drive that is over tells the pad to delete the words.
func TestADrivesRecordIsReadOnceItIsOver(t *testing.T) {
	srv, root := locationServer(t)
	ask := func(c HeardCommand) HeardDrive {
		t.Helper()
		all, err := ControlHeard(root, c)
		if err != nil || len(all) != 1 {
			t.Fatalf("%+v %v", all, err)
		}
		return all[0]
	}
	if _, err := ControlHeard(root, HeardCommand{Device: "nobody"}); err == nil {
		t.Fatal("a pad that is not paired was answered")
	}
	if all, err := ControlHeard(root, HeardCommand{}); err != nil || len(all) != 0 {
		t.Fatalf("no pad has synced: %+v %v", all, err)
	}
	if d := ask(HeardCommand{Device: "fold"}); d.Connected {
		t.Fatalf("%+v", d)
	}
	fold := srv.openFor(t, "fold")
	if d := ask(HeardCommand{}); !d.Connected || d.Knows {
		t.Fatalf("a bundle that keeps none: %+v", d)
	}
	write := func(sql string, args ...any) {
		t.Helper()
		fold.mu.Lock()
		defer fold.mu.Unlock()
		fold.device.write(t, sql, args...)
		fold.deviceColumns = nil
	}
	write("CREATE TABLE wake_drive (pk INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, began_at INTEGER NOT NULL, seen_at INTEGER NOT NULL, ended_at INTEGER NOT NULL DEFAULT 0, why TEXT NOT NULL DEFAULT '', forgotten_at INTEGER NOT NULL DEFAULT 0)")
	write(`CREATE TABLE wake_stretch (pk INTEGER PRIMARY KEY, drive TEXT NOT NULL, at INTEGER NOT NULL, ms INTEGER NOT NULL, answer_ms INTEGER NOT NULL, ended TEXT NOT NULL, busy INTEGER NOT NULL,
		readings TEXT NOT NULL, written TEXT NOT NULL, partials TEXT NOT NULL, match TEXT NOT NULL, matched TEXT NOT NULL, said TEXT NOT NULL, trouble TEXT NOT NULL, near TEXT NOT NULL, checked TEXT NOT NULL,
		mic TEXT NOT NULL, level INTEGER NOT NULL, peak INTEGER NOT NULL, room INTEGER NOT NULL, room_after INTEGER NOT NULL)`)
	if d := ask(HeardCommand{}); !d.Knows || d.Drive != "" {
		t.Fatalf("no drive yet: %+v", d)
	}
	write("INSERT INTO wake_drive (name, began_at, seen_at) VALUES ('d1', 1000, 2000)")
	write(`INSERT INTO wake_stretch (drive, at, ms, answer_ms, ended, busy, readings, written, partials, match, matched, said, trouble, near, checked, mic, level, peak, room, room_after)
		VALUES ('d1', 1500, 1300, 200, 'quiet', 0, 'hey evans', 'hey evans', '300 hey', 'near', 'wake', 'hey evans', '', 'asked', 'ran, not the phrase: Evan', 'lab', 900, 2000, 300, 310)`)
	told := func() []string {
		fold.mu.Lock()
		defer fold.mu.Unlock()
		return fold.chat.column(t, "SELECT drive || ':' || forget_at FROM wake_drive_read")
	}
	want := HeardStretch{At: 1500, Ms: 1300, AnswerMs: 200, Ended: "quiet", Readings: "hey evans", Written: "hey evans", Partials: "300 hey", Match: "near", Matched: "wake",
		Said: "hey evans", Near: "asked", Checked: "ran, not the phrase: Evan", Mic: "lab", Level: 900, Peak: 2000, Room: 300, RoomEnd: 310}
	if d := ask(HeardCommand{}); d.Forget != 0 || len(d.Stretches) != 1 || d.Stretches[0] != want || len(told()) != 0 {
		t.Fatalf("a drive under way: %+v, told %v", d, told())
	}
	write("CREATE TABLE wake_route (pk INTEGER PRIMARY KEY, drive TEXT NOT NULL, at INTEGER NOT NULL, what TEXT NOT NULL, detail TEXT NOT NULL)")
	write("INSERT INTO wake_route (drive, at, what, detail) VALUES ('d1', 1200, 'car mic', 'refused')")
	write("UPDATE wake_drive SET ended_at = 9000, why = 'car mode ended'")
	if d := ask(HeardCommand{Keep: true}); d.Forget != 0 || len(told()) != 0 {
		t.Fatalf("a look that is not the reading: %+v, told %v", d, told())
	}
	before := time.Now()
	d := ask(HeardCommand{})
	after := time.Now()
	if len(d.Routes) != 1 || d.Routes[0] != (HeardRoute{At: 1200, What: "car mic", Detail: "refused"}) {
		t.Fatalf("%+v", d.Routes)
	}
	if first, last := before.Add(heardForget).UnixMilli(), after.Add(heardForget).UnixMilli(); d.Forget < first || d.Forget > last {
		t.Fatalf("%+v: deletion time outside [%d, %d]", d, first, last)
	}
	if again := ask(HeardCommand{}); again.Forget != d.Forget || len(told()) != 1 {
		t.Fatalf("a second reading put the deletion off: %+v, told %v", again, told())
	}
	// A record with no words has nothing to delete, so reading it starts no
	// clock: the clock is by drive name, and would take the words of the
	// drive that name later holds.
	write("INSERT INTO wake_drive (name, began_at, seen_at, ended_at, why) VALUES ('d2', 10000, 11000, 12000, 'no words heard (car mode ended)')")
	write(`INSERT INTO wake_stretch (drive, at, ms, answer_ms, ended, busy, readings, written, partials, match, matched, said, trouble, near, checked, mic, level, peak, room, room_after)
		VALUES ('d2', 10500, 1300, 200, 'quiet', 0, '', '', '', 'none', '', '', '', '', '', 'lab', 900, 2000, 300, 310)`)
	if quiet := ask(HeardCommand{}); quiet.Drive != "d2" || len(quiet.Stretches) != 1 || quiet.Forget != 0 || len(told()) != 1 {
		t.Fatalf("a record with no words: %+v, told %v", quiet, told())
	}
}
