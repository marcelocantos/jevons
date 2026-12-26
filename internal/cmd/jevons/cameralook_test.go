// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/base64"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/marcelocantos/jevons/internal/service"
)

func cameraFrame(change int64, text string) *service.CameraFrame {
	return &service.CameraFrame{ID: "w1/3", Seq: 3, Change: change, Score: 0.12, CapturedAt: 1, AgeSeconds: 4, Width: 1152, Height: 864, Bytes: 180 << 10, TextRead: true, Text: text}
}

// A look is words by default: the picture is fetched, and handed over as an
// image block beside the words, only when it is asked for.
func TestCameraLookGivesWordsAndThePictureOnlyWhenAsked(t *testing.T) {
	jpeg := []byte{0xFF, 0xD8, 0xFF, 0xE0, 1, 2, 3}
	var withImage atomic.Int32
	f := &fakeServices{camera: func(c service.CameraLookCommand) service.CameraLook {
		v := service.CameraLook{DeviceID: "d1", Name: "Fold", Connected: true, Watching: true, Session: "w1", StartedAt: 1, Zoom: 2, Changes: 5,
			Frame: cameraFrame(5, "Secure Boot   Enabled\nSVM Mode   Disabled")}
		if c.Image {
			withImage.Add(1)
			v.Frame.Image = jpeg
		}
		return v
	}}
	s := testServer(t, f)
	got := exchange(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"camera_look","arguments":{}}}`)
	text, failed := callText(got["1"])
	if failed || !strings.Contains(text, "Fold: watching since") || !strings.Contains(text, "zoom 2.0x") || !strings.Contains(text, "Change 5.") ||
		!strings.Contains(text, "w1/3") || !strings.Contains(text, "SVM Mode   Disabled") {
		t.Fatalf("%v %q", failed, text)
	}
	if withImage.Load() != 0 {
		t.Fatal("the picture crossed the socket for a look that asked for words")
	}
	got = exchange(t, s, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"camera_look","arguments":{"image":true}}}`)
	content := got["2"]["result"].(map[string]any)["content"].([]any)
	if len(content) != 2 {
		t.Fatalf("words and a picture, not %d blocks", len(content))
	}
	picture := content[1].(map[string]any)
	if picture["type"] != "image" || picture["mimeType"] != "image/jpeg" || picture["data"] != base64.StdEncoding.EncodeToString(jpeg) {
		t.Fatalf("%v", picture)
	}
	if words := content[0].(map[string]any)["text"].(string); !strings.Contains(words, "Secure Boot") {
		t.Fatalf("%q", words)
	}
	if withImage.Load() != 1 {
		t.Fatalf("the picture was read %d times for one look", withImage.Load())
	}
}

// A look that waits answers when the pad's count of changes passes the one
// given, with the new words; and says so, in one line, when nothing changed.
func TestCameraLookWaitsForTheNextChange(t *testing.T) {
	var asked atomic.Int32
	f := &fakeServices{camera: func(service.CameraLookCommand) service.CameraLook {
		n := int64(5)
		text := "Getting files ready   47 percent"
		if asked.Add(1) > 3 {
			n, text = 6, "Restarting"
		}
		return service.CameraLook{DeviceID: "d1", Name: "Fold", Connected: true, Watching: true, Session: "w1", StartedAt: 1, Changes: n, Frame: cameraFrame(n, text)}
	}}
	s := testServer(t, f)
	got := exchange(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"camera_look","arguments":{"after":5,"wait_seconds":30}}}`)
	text, failed := callText(got["1"])
	if failed || !strings.Contains(text, "Change 6.") || !strings.Contains(text, "Restarting") {
		t.Fatalf("%v %q", failed, text)
	}
	got = exchange(t, s, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"camera_look","arguments":{"after":6,"wait_seconds":1}}}`)
	text, failed = callText(got["2"])
	if failed || text != "Fold: still watching, and nothing has changed since change 6." {
		t.Fatalf("%v %q", failed, text)
	}
}

// A watch that is off says why and how the owner starts one, and a wait on
// it returns at once.
func TestCameraLookSaysWhyAWatchEnded(t *testing.T) {
	f := &fakeServices{camera: func(service.CameraLookCommand) service.CameraLook {
		return service.CameraLook{DeviceID: "d1", Name: "Fold", Connected: true, Session: "w1", EndedAt: 1, EndedBy: "idle", Changes: 2}
	}}
	s := testServer(t, f)
	got := exchange(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"camera_look","arguments":{"after":2,"wait_seconds":300}}}`)
	text, failed := callText(got["1"])
	if failed || !strings.Contains(text, "not watching (the picture did not change for ten minutes") || !strings.Contains(text, "[[watch/on]]") {
		t.Fatalf("%v %q", failed, text)
	}
	none := testServer(t, &fakeServices{})
	got = exchange(t, none, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"camera_look","arguments":{}}}`)
	if text, _ := callText(got["1"]); !strings.Contains(text, "no camera watch yet") {
		t.Fatalf("%q", text)
	}
}

func TestCameraLookKeepsItsDeviceAndSessionOnEveryRead(t *testing.T) {
	s := testServer(t, &fakeServices{})
	var requests []service.CameraLookCommand
	s.svc.cameraLook = func(_ string, c service.CameraLookCommand) (service.CameraLook, error) {
		requests = append(requests, c)
		change := int64(5)
		if c.ExactDevice {
			change++
		}
		return service.CameraLook{DeviceID: "d1", Name: "Fold", Connected: true, Watching: true,
			Session: "w1", Changes: change, Frame: cameraFrame(change, "ready")}, nil
	}
	got := exchange(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"camera_look","arguments":{"after":5,"wait_seconds":10,"image":true}}}`)
	if text, failed := callText(got["1"]); failed || !strings.Contains(text, "Change 6.") {
		t.Fatalf("%v %q", failed, text)
	}
	want := []service.CameraLookCommand{
		{Caller: s.caller.Thread},
		{Caller: s.caller.Thread, Device: "d1", Session: "w1", ExactDevice: true},
		{Caller: s.caller.Thread, Device: "d1", Session: "w1", ExactDevice: true, Image: true},
	}
	if len(requests) != len(want) {
		t.Fatalf("read %v, want %v", requests, want)
	}
	for i, c := range requests {
		if c != want[i] {
			t.Fatalf("read %d sent %+v, want %+v", i+1, c, want[i])
		}
	}
}

func TestCameraLookReportsPollAndImageInterruptions(t *testing.T) {
	for _, tc := range []struct {
		name, args, want string
		result           service.CameraLook
		err              error
	}{
		{"service error", `{"after":5}`, "service unavailable", service.CameraLook{}, errors.New("service unavailable")},
		{"replacement", `{"after":5}`, "watch changed", service.CameraLook{DeviceID: "d1", Session: "w2", Connected: true, Watching: true, Changes: 6}, nil},
		{"image replacement", `{"image":true}`, "picture read interrupted", service.CameraLook{DeviceID: "d1", Session: "w2", Connected: true, Watching: true}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testServer(t, &fakeServices{})
			n := 0
			s.svc.cameraLook = func(_ string, _ service.CameraLookCommand) (service.CameraLook, error) {
				n++
				if n > 1 {
					return tc.result, tc.err
				}
				return service.CameraLook{DeviceID: "d1", Name: "Fold", Connected: true, Watching: true,
					Session: "w1", Changes: 5, Frame: cameraFrame(5, "ready")}, nil
			}
			got := exchange(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"camera_look","arguments":`+tc.args+`}}`)
			if text, failed := callText(got["1"]); !failed || !strings.Contains(text, tc.want) {
				t.Fatalf("%v %q", failed, text)
			}
		})
	}
}

func TestPadWaitsReportInterruptions(t *testing.T) {
	for _, tc := range []struct {
		tool, args string
	}{
		{"open_url", `{"url":"https://example.com"}`},
		{"pad_open", `{"address":"watch"}`},
		{"presence", `{"wait_seconds":10}`},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			s := testServer(t, &fakeServices{})
			s.svc.open = func(_ string, c service.OpenCommand) (service.OpenStatus, error) {
				if c.Op == "status" {
					return service.OpenStatus{}, errors.New("service unavailable")
				}
				return service.OpenStatus{ID: "request-1", State: "asked"}, nil
			}
			calls := 0
			s.svc.presence = func(_ string, _ service.PresenceCommand) (service.PresenceReading, error) {
				calls++
				if calls > 1 {
					return service.PresenceReading{}, errors.New("service unavailable")
				}
				return service.PresenceReading{State: "away"}, nil
			}
			got := exchange(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+tc.tool+`","arguments":`+tc.args+`}}`)
			if text, failed := callText(got["1"]); !failed || !strings.Contains(text, "service unavailable") {
				t.Fatalf("%v %q", failed, text)
			}
		})
	}
}
