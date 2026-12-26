// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

// A look reads the pad's own rows (camera_watch, camera_frame) from its
// replica: how the watch stands, the picture's id and words, and the JPEG
// only when it is asked for. A pad that has not synced, a bundle without the
// tables, another session's picture and a row that is not a JPEG all read
// as nothing to show, never as an error passed on.
func TestCameraLookIsThePadsOwnRows(t *testing.T) {
	srv, root := locationServer(t)
	ask := func(image bool) CameraLook {
		t.Helper()
		v, err := ControlCameraLook(root, CameraLookCommand{Device: "fold", Caller: "mcp:thread-1", Image: image})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if _, err := ControlCameraLook(root, CameraLookCommand{Device: "nobody", Caller: "thread-1"}); err == nil {
		t.Fatal("a pad that is not paired was answered")
	}
	if v := ask(false); v.Connected || v.Watching || v.Frame != nil || v.DeviceID != "fold" {
		t.Fatalf("never synced: %+v", v)
	}
	fold := srv.openFor(t, "fold")
	if v := ask(true); !v.Connected || v.Watching || v.Session != "" || v.Frame != nil {
		t.Fatalf("a bundle with no camera watch: %+v", v)
	}
	jpeg := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, []byte(strings.Repeat("picture", 40))...)
	startedAt := time.Now().Add(-2 * time.Second).UnixMilli()
	capturedAt := startedAt + 500
	write := func(state, session, frame, image string) {
		t.Helper()
		fold.mu.Lock()
		defer fold.mu.Unlock()
		fold.device.write(t, `CREATE TABLE IF NOT EXISTS camera_watch (pk INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, session TEXT NOT NULL,
			state TEXT NOT NULL, thread TEXT NOT NULL, started_at INTEGER NOT NULL, ended_at INTEGER NOT NULL,
			ended_by TEXT NOT NULL, zoom REAL NOT NULL, changes INTEGER NOT NULL, frame TEXT NOT NULL,
			seq INTEGER NOT NULL, score REAL NOT NULL, captured_at INTEGER NOT NULL, width INTEGER NOT NULL,
			height INTEGER NOT NULL, bytes INTEGER NOT NULL, mime TEXT NOT NULL, text TEXT NOT NULL,
			text_read INTEGER NOT NULL, image TEXT NOT NULL)`)
		fold.device.write(t, `INSERT INTO camera_watch(name, session, state, thread, started_at, ended_at, ended_by, zoom, changes,
			frame, seq, score, captured_at, width, height, bytes, mime, text, text_read, image)
			VALUES ('watch', ?, ?, 'thread-1', ?, 0, '', 2.5, 4, ?, 7, 0.25, ?,
				1152, 864, ?, 'image/jpeg', 'Secure Boot   Enabled', 1, ?)
			ON CONFLICT(name) DO UPDATE SET session = excluded.session, state = excluded.state,
				frame = excluded.frame, image = excluded.image`, session, state, startedAt, frame, capturedAt, len(jpeg), image)
		fold.deviceColumns = nil
		fold.lastPadExchange = time.Now()
	}
	write("on", "w1", "w1/7", base64.StdEncoding.EncodeToString(jpeg))
	for _, image := range []bool{false, true} {
		if _, err := ControlCameraLook(root, CameraLookCommand{Device: "fold", Image: image}); err == nil {
			t.Fatal("anonymous read was not refused")
		}
		other := CameraLookCommand{Device: "fold", Caller: "thread-2", Image: image}
		if v, err := ControlCameraLook(root, other); err != nil || v.Watching || v.Session != "" || v.Frame != nil {
			t.Fatalf("another thread could see the watch: %+v, %v", v, err)
		}
		other.Session = "w1"
		if v, err := ControlCameraLook(root, other); err == nil || v.Frame != nil {
			t.Fatalf("another thread could follow the session: %+v, %v", v, err)
		}
	}
	v := ask(false)
	if !v.Watching || v.Session != "w1" || v.Thread != "thread-1" || v.Changes != 4 || v.Zoom != 2.5 || v.StartedAt != startedAt {
		t.Fatalf("%+v", v)
	}
	f := v.Frame
	if f == nil || f.ID != "w1/7" || f.Seq != 7 || f.Change != 4 || f.Score != 0.25 || f.Width != 1152 || f.Height != 864 || !f.TextRead || f.Text != "Secure Boot   Enabled" || f.AgeSeconds <= 0 {
		t.Fatalf("%+v", f)
	}
	if f.Image != nil {
		t.Fatal("the picture came without being asked for")
	}
	if v := ask(true); v.Frame == nil || string(v.Frame.Image) != string(jpeg) {
		t.Fatalf("the picture asked for: %+v", v.Frame)
	}
	// A follow-up read stays in the session it started from.
	write("on", "w2", "", "")
	if v, err := ControlCameraLook(root, CameraLookCommand{Device: "fold", Caller: "thread-1", Session: "w1", Image: true}); err == nil || v.Frame != nil {
		t.Fatalf("a replacement answered a pinned look: %+v, %v", v, err)
	}
	if v := ask(true); !v.Watching || v.Session != "w2" || v.Frame != nil {
		t.Fatalf("another session's picture was shown: %+v", v.Frame)
	}
	// A stopped row never shares its text or picture, even if both remain.
	write("off", "w2", "w2/7", base64.StdEncoding.EncodeToString(jpeg))
	if v := ask(true); v.Watching || v.Frame != nil {
		t.Fatalf("a stopped watch shared a picture: %+v", v.Frame)
	}
	// Not a JPEG, and not base64: the words still come, the picture does not.
	for _, bad := range []string{base64.StdEncoding.EncodeToString([]byte("<html>not a picture</html>")), "***"} {
		write("on", "w2", "w2/7", bad)
		if v := ask(true); !v.Watching || v.Frame == nil || v.Frame.Image != nil || v.Frame.Text == "" {
			t.Fatalf("%q: %+v", bad[:3], v.Frame)
		}
	}
	// A row larger than a picture could be is left unread.
	write("on", "w2", "w2/7", strings.Repeat("A", maxCameraFrameBytes+4))
	if v := ask(true); v.Frame == nil || v.Frame.Image != nil {
		t.Fatalf("an oversized picture was passed on")
	}
	// A pad with a stored "on" row can go quiet. A fresh exchange must
	// not revive a frame that has already exceeded the watch's idle limit.
	fold.mu.Lock()
	old := time.Now().Add(-48 * time.Hour).UnixMilli()
	fold.device.write(t, "UPDATE camera_watch SET image = ?, started_at = ?, captured_at = ?", base64.StdEncoding.EncodeToString(jpeg), old, old)
	fold.mu.Unlock()
	if v := ask(true); !v.Quiet || v.Watching || v.Frame != nil {
		t.Errorf("expired picture was served (watching=%v, frame=%v)", v.Watching, v.Frame != nil)
	}
	fold.mu.Lock()
	fold.device.write(t, "UPDATE camera_watch SET started_at = ?, captured_at = ?", startedAt, capturedAt)
	fold.lastPadExchange = time.Now().Add(-3 * time.Minute)
	fold.mu.Unlock()
	if v := ask(true); !v.Quiet || v.Watching || v.Frame != nil {
		t.Errorf("silent pad's fresh picture was served (watching=%v, frame=%v)", v.Watching, v.Frame != nil)
	}

}
