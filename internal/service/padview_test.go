// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"strings"
	"testing"
)

// What a pad shows is its own row (screen_shown), read from its replica as
// it wrote it, with how it stands: a pad that has not synced says so, and a
// row that is too large or not JSON is never passed on.
func TestPadViewIsThePadsOwnRow(t *testing.T) {
	srv, root := locationServer(t)
	ask := func(device string) PadView {
		t.Helper()
		v, err := ControlPadView(root, PadViewCommand{Device: device})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if _, err := ControlPadView(root, PadViewCommand{Device: "nobody"}); err == nil {
		t.Fatal("a pad that is not paired was answered")
	}
	// Paired, never synced since the service started: nothing to read.
	if v := ask("fold"); v.Connected || v.Screen != nil || v.DeviceID != "fold" {
		t.Fatalf("%+v", v)
	}
	fold := srv.openFor(t, "fold")
	if v := ask("fold"); !v.Connected || v.Screen != nil {
		t.Fatalf("a bundle that writes no view: %+v", v)
	}
	write := func(body string) {
		t.Helper()
		fold.mu.Lock()
		defer fold.mu.Unlock()
		fold.device.write(t, "CREATE TABLE IF NOT EXISTS screen_shown (pk INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, body TEXT NOT NULL, bundle TEXT NOT NULL DEFAULT '', at INTEGER NOT NULL)")
		fold.device.write(t, "CREATE TABLE IF NOT EXISTS device_view (pk INTEGER PRIMARY KEY, seen_position INTEGER NOT NULL, updated_at INTEGER NOT NULL, foreground INTEGER NOT NULL DEFAULT 0)")
		fold.device.write(t, "INSERT INTO device_view(pk, seen_position, updated_at, foreground) VALUES (1, 0, 5, 1) ON CONFLICT(pk) DO NOTHING")
		fold.device.write(t, "CREATE TABLE IF NOT EXISTS view_state (pk INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, value TEXT NOT NULL, at INTEGER NOT NULL)")
		fold.device.write(t, "INSERT INTO view_state(name, value, at) VALUES ('settings', 'settings.section.connections', 1) ON CONFLICT(name) DO NOTHING")
		fold.device.write(t, `INSERT INTO screen_shown(name, body, bundle, at) VALUES ('screen', ?, 'abc', 7)
			ON CONFLICT(name) DO UPDATE SET body = excluded.body`, body)
		fold.deviceColumns = nil
	}
	const shown = `{"v":1,"sheet":"chat","c":[{"t":"hello"}]}`
	write(shown)
	v := ask("fold")
	if v.Screen == nil || string(v.Screen.Body) != shown || v.Screen.Bundle != "abc" || v.Screen.At != 7 || !v.Front || v.FrontAt != 5 || v.Kept["settings"] != "settings.section.connections" {
		t.Fatalf("%+v", v)
	}
	write("not json")
	if v := ask("fold"); v.Screen == nil || !strings.Contains(string(v.Screen.Body), "could not be read") {
		t.Fatalf("%+v", v.Screen)
	}
	write(`{"t":"` + strings.Repeat("x", maxPadViewBytes) + `"}`)
	if v := ask("fold"); v.Screen == nil || !strings.Contains(string(v.Screen.Body), "could not be read") {
		t.Fatalf("an oversized row was passed on (%d bytes)", len(v.Screen.Body))
	}
}
