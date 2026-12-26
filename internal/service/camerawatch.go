// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
)

// Camera watch (docs/design/camera-watch.md): a pad propped up facing a
// screen keeps the latest picture its camera took, and the words it read in
// it, in its own row (camera_watch: watch.luau). The service
// asks the pad for nothing: an agent's look reads the rows the pad's replica
// has, and a wait is the same read again until the pad's count of changes
// has moved (the camera_look tool polls; nothing waits in here).

// maxCameraFrameBytes bounds the picture read from a pad's row, as base64: a
// megapixel JPEG is a few hundred kilobytes, and a pad's rows are untrusted.
const maxCameraFrameBytes = 4 << 20

// maxCameraTextBytes bounds the words read from the row.
const maxCameraTextBytes = 64 << 10

// Match IDLE_STOP in watch.luau, allowing for device clock skew.
const cameraWatchIdle = 10 * time.Minute

// A healthy pad can hold its chat sync open for chatHold before renewing it.
const cameraPadQuietAfter = chatHold + 30*time.Second

// CameraLookCommand is one look: the pad by id, name or node ("" for the one
// used most recently), and whether the picture itself is wanted. Without
// Image the answer is the words alone, which is what a screen mostly is.
type CameraLookCommand struct {
	Device string
	Image  bool `json:",omitempty"`
	// Caller is the MCP server's launch identity, a same-user convention.
	Caller string
	// Session pins a follow-up read. ExactDevice treats Device as an ID.
	Session     string `json:",omitempty"`
	ExactDevice bool   `json:",omitempty"`
}

// CameraLook is what a pad's camera watch holds now.
type CameraLook struct {
	DeviceID string `json:"device_id"`
	Name     string `json:"device"`
	// Connected: the pad has synced with this service since it started.
	Connected bool `json:"connected"`
	// Watching: the pad says its camera is watching now.
	Watching bool `json:"watching"`
	// Quiet: an on row could no longer be vouched for by the pad.
	Quiet bool `json:"quiet,omitempty"`
	// Session names one watch, from its start to its end; Thread is the
	// conversation it was started in.
	Session   string `json:"session,omitempty"`
	Thread    string `json:"thread,omitempty"`
	StartedAt int64  `json:"started_at,omitempty"`
	// EndedAt and EndedBy: when and why the watch last ended (owner, closed,
	// idle, background, camera, restart, agent, covered).
	EndedAt int64   `json:"ended_at,omitempty"`
	EndedBy string  `json:"ended_by,omitempty"`
	Zoom    float64 `json:"zoom,omitempty"`
	// Changes counts the times the picture has changed in this session.
	Changes int64 `json:"changes"`
	// Frame is the latest picture kept, or nil when the session has none.
	Frame *CameraFrame `json:"frame,omitempty"`
}

// CameraFrame is one picture as the pad kept it. ID is stable: the session
// and the picture's number in it. Score is the share of the picture that
// differed from the one kept before (0 to 1).
type CameraFrame struct {
	ID         string  `json:"id"`
	Seq        int64   `json:"seq"`
	Change     int64   `json:"change"`
	Score      float64 `json:"score"`
	CapturedAt int64   `json:"captured_at"`
	AgeSeconds int64   `json:"age_seconds"`
	Width      int64   `json:"width"`
	Height     int64   `json:"height"`
	Bytes      int64   `json:"bytes"`
	Mime       string  `json:"mime,omitempty"`
	// TextRead: the pad read the picture for words (false where it cannot).
	TextRead bool   `json:"text_read"`
	Text     string `json:"text"`
	// Image is the JPEG, only when asked for. It is not text and is never
	// put through the redactor: the camera_look tool hands it over as a
	// picture, apart from the words.
	Image []byte `json:"image,omitempty"`
}

// ControlCameraLook asks the running service what a pad's camera watch holds.
func ControlCameraLook(root string, cmd CameraLookCommand) (CameraLook, error) {
	var result CameraLook
	var reply json.RawMessage
	if err := localRequest(root, LocalRequest{CameraLook: &cmd}, &reply); err != nil {
		return result, err
	}
	var problem string
	if json.Unmarshal(reply, &problem) == nil {
		return result, errors.New(problem)
	}
	err := json.Unmarshal(reply, &result)
	return result, err
}

func (s *Server) controlCameraLook(c CameraLookCommand, now time.Time) (CameraLook, error) {
	if cameraThread(c.Caller) == "" {
		return CameraLook{}, errCameraCaller
	}
	dev, err := s.openDevice(c.Device, now)
	if err != nil {
		return CameraLook{}, err
	}
	if c.ExactDevice && c.Device != dev.ID {
		return CameraLook{}, errors.New("the original camera pad is no longer paired")
	}
	v := CameraLook{DeviceID: dev.ID, Name: dev.Name}
	l := s.sessionOf(dev.ID)
	if l == nil || !l.lockOpen(&l.mu) {
		return v, nil
	}
	defer l.mu.Unlock()
	v.Connected = true
	if err := l.readCameraLook(&v, c, now); err != nil {
		return v, fmt.Errorf("could not read %s's camera watch: %w", dev.Name, err)
	}
	return v, nil
}

var errCameraCaller = errors.New("camera_look requires an identified conversation thread")

func cameraThread(id string) string {
	return strings.TrimPrefix(strings.TrimSpace(id), "mcp:")
}

// Read the authorization and frame from one snapshot of the replicated row.
// A bundle with the older two-table schema shares no camera pictures.
func (l *session) readCameraLook(v *CameraLook, c CameraLookCommand, now time.Time) error {
	caller := cameraThread(c.Caller)
	if caller == "" {
		return errCameraCaller
	}
	if l.device == nil || !l.hasDeviceColumns("camera_watch", "name", "session", "state", "thread", "started_at", "ended_at", "ended_by", "zoom", "changes",
		"frame", "seq", "score", "captured_at", "width", "height", "bytes", "mime", "text", "text_read", "image") {
		return nil
	}
	for r := range l.device.db.Rows(`SELECT session, state, thread, started_at, ended_at, substr(ended_by, 1, 40), zoom, changes,
		substr(frame, 1, 120), seq, score, captured_at, width, height, bytes, substr(mime, 1, 40), text_read,
		CASE WHEN length(CAST(text AS BLOB)) <= ? AND state = 'on' THEN text ELSE '' END,
		CASE WHEN ? AND length(CAST(image AS BLOB)) <= ? AND state = 'on' THEN image ELSE '' END
		FROM camera_watch
		WHERE name = 'watch' AND thread = ?`, maxCameraTextBytes, c.Image, maxCameraFrameBytes, caller) {
		if err := r.Err(); err != nil {
			return err
		}
		v.Session, v.Watching, v.Thread = r.Text(0), r.Text(1) == "on", r.Text(2)
		v.StartedAt, v.EndedAt, v.EndedBy, v.Zoom, v.Changes = r.Int64(3), r.Int64(4), r.Text(5), r.Float64(6), r.Int64(7)
		if c.Session != "" && c.Session != v.Session {
			return errors.New("a different camera watch replaced the requested session")
		}
		if v.Watching {
			freshAt := max(v.StartedAt, r.Int64(11))
			v.Quiet = freshAt <= 0 ||
				freshAt < now.Add(-cameraWatchIdle-deviceClockSlack).UnixMilli() ||
				freshAt > now.Add(deviceClockSlack).UnixMilli() ||
				l.lastPadExchange.IsZero() || now.Sub(l.lastPadExchange) > cameraPadQuietAfter
			v.Watching = !v.Quiet
		}
		if !v.Watching || v.Session == "" || r.Text(8) == "" {
			return nil
		}
		f := &CameraFrame{ID: r.Text(8), Seq: r.Int64(9), Change: v.Changes, Score: r.Float64(10), CapturedAt: r.Int64(11),
			Width: r.Int64(12), Height: r.Int64(13), Bytes: r.Int64(14), Mime: r.Text(15), TextRead: r.Int64(16) == 1, Text: r.Text(17)}
		if f.CapturedAt > 0 {
			f.AgeSeconds = max(0, (now.UnixMilli()-f.CapturedAt)/1000)
		}
		if c.Image {
			if raw, err := base64.StdEncoding.DecodeString(r.Text(18)); err == nil && len(raw) > 3 && raw[0] == 0xFF && raw[1] == 0xD8 {
				f.Image = raw
			}
		}
		v.Frame = f
		return nil
	}
	// Other conversations get no indication of which watch or picture exists.
	// An interrupted follow-up must still fail explicitly.
	if c.Session != "" {
		return errors.New("the requested camera watch is no longer available to this conversation")
	}
	return nil
}

// LabCameraLook answers camera_look on the notice socket in home for the
// lab's own pad, so a journey looks through the same tool an agent does
// (`jevons mcp --home`). It answers nothing else. The returned func stops it.
func (l *session) LabCameraLook(home string) (func(), error) {
	path, err := noticePath(home)
	if err != nil {
		return nil, err
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0600); err != nil {
		ln.Close()
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := ln.AcceptUnix()
			if err != nil {
				return
			}
			l.serveLabCameraLook(conn)
		}
	}()
	return func() {
		ln.Close()
		<-done
	}, nil
}

func (l *session) serveLabCameraLook(c *net.UnixConn) {
	defer c.Close()
	data, ok := readLocal(c)
	var n struct{ CameraLook *CameraLookCommand }
	if !ok || json.Unmarshal(data, &n) != nil || n.CameraLook == nil {
		_ = json.NewEncoder(c).Encode("the lab answers only camera looks")
		return
	}
	v := CameraLook{DeviceID: "lab", Name: "Lab"}
	if l.lockOpen(&l.mu) {
		v.Connected = l.device != nil
		err := l.readCameraLook(&v, *n.CameraLook, time.Now())
		l.mu.Unlock()
		if err != nil {
			_ = json.NewEncoder(c).Encode(err.Error())
			return
		}
	}
	_ = json.NewEncoder(c).Encode(v)
}
