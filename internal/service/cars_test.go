// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const carFlagDDL = `CREATE TABLE car_flag (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL DEFAULT '',
  counts INTEGER NOT NULL,
  at INTEGER NOT NULL
);`

// Which devices are the owner's cars is said once for all their devices:
// the latest choice of each wins, and outlives a restart of the service.
func TestCarChoicesAreSharedByTheOwnersDevices(t *testing.T) {
	file := filepath.Join(t.TempDir(), "cars.json")
	shared, err := openCars(file)
	if err != nil {
		t.Fatal(err)
	}
	type pad struct {
		l    *session
		chat *link
	}
	open := func(name string, shared *sharedCars) pad {
		chat := clientLink(t, chatDDL, true)
		device := clientLink(t, deviceDDL+"\n"+carFlagDDL, false)
		return pad{
			l:    &session{chat: chat, device: device, cars: shared, user: &personal{dev: Device{ID: name}}},
			chat: clientLink(t, chatDDL, false),
		}
	}
	held := func(p pad) string {
		directSync(t, p.l.chat, p.chat)
		return strings.Join(p.chat.column(t, "SELECT name || '=' || counts || ':' || device_id FROM car_shared ORDER BY id"), ",")
	}
	share := func(p pad) {
		t.Helper()
		if _, err := p.l.takeCarMarks(); err != nil {
			t.Fatal(err)
		}
	}
	fold, pippa := open("fold", shared), open("pippa", shared)
	id := strings.Repeat("a1", 32)
	fold.l.device.write(t, "INSERT INTO car_flag (id, name, counts, at) VALUES ('"+id+"', 'Car kit', 1, 100)")
	share(fold)
	share(pippa)
	if got := held(pippa); got != "Car kit=1:fold" {
		t.Fatalf("pippa holds %s", got)
	}
	// An older choice does not replace a later one; a later one does.
	pippa.l.device.write(t, "INSERT INTO car_flag (id, name, counts, at) VALUES ('"+id+"', 'Car kit', 0, 50)")
	share(pippa)
	if got := held(fold); got != "Car kit=1:fold" {
		t.Fatalf("an older choice replaced the fold's: %s", got)
	}
	pippa.l.device.write(t, "UPDATE car_flag SET at = 200")
	share(pippa)
	share(fold)
	if got := held(fold); got != "Car kit=0:pippa" {
		t.Fatalf("fold holds %s", got)
	}
	restarted, err := openCars(file)
	if err != nil {
		t.Fatal(err)
	}
	again := open("new pad", restarted)
	share(again)
	if got := held(again); got != "Car kit=0:pippa" {
		t.Fatalf("after a restart a new pad holds %s", got)
	}
}

// No hardware address is taken, kept or passed on: not as an id, not as a
// name, and what an earlier build kept by address goes. The addresses are
// made up (locally administered).
func TestNoCarAddressIsKept(t *testing.T) {
	const addr = "02:00:00:AA:BB:01"
	file := filepath.Join(t.TempDir(), "cars.json")
	old := `{"` + addr + `":{"counts":true,"at":100,"device":"fold"}}`
	if err := os.WriteFile(file, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	cars, err := openCars(file)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("b2", 32)
	if _, err := cars.note("fold", map[string]carChoice{
		addr: {Counts: true, At: 200},
		id:   {Name: "Kit " + addr, Counts: true, At: 200},
	}); err != nil {
		t.Fatal(err)
	}
	kept, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(kept), addr) || !strings.Contains(string(kept), id) {
		t.Fatalf("the service's file: %s", kept)
	}
	chat := clientLink(t, chatDDL, true)
	if err := chat.db.Exec("INSERT INTO car_choice (address, counts, at) VALUES (?, 1, 100)", addr); err != nil {
		t.Fatal(err)
	}
	l := &session{chat: chat, cars: cars}
	if err := l.writeCarChoices(); err != nil {
		t.Fatal(err)
	}
	pad := clientLink(t, chatDDL, false)
	directSync(t, chat, pad)
	if got := pad.column(t, "SELECT address FROM car_choice"); len(got) != 0 {
		t.Fatalf("the pad still holds %v", got)
	}
	if got := pad.column(t, "SELECT name FROM car_shared"); len(got) != 1 || got[0] != "" {
		t.Fatalf("the pad holds %v", got)
	}
}
