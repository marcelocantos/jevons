// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
)

// A pad sends a message and then edits it, through the same request rows the
// app writes. The agent receives the short edit note, and what the agent
// receives is read back from the fake T3 thread.
func TestEditArrivesAsAShortNote(t *testing.T) {
	var mu sync.Mutex
	var sent []string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == conversation.DescriptorPath {
			sendJSON(w, record{"environmentId": "lab"})
			return
		}
		var raw struct {
			Method string
			Params struct {
				Name      string
				Arguments record
			}
		}
		if json.NewDecoder(r.Body).Decode(&raw) != nil {
			w.WriteHeader(400)
			return
		}
		switch raw.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "lab")
			sendJSON(w, record{"result": record{}})
		case "notifications/initialized":
			w.WriteHeader(202)
		case "tools/call":
			if refuseT3Arguments(t, w, raw.Params.Name, raw.Params.Arguments, nil) {
				return
			}
			var result record
			mu.Lock()
			switch raw.Params.Name {
			case "t3_thread_read":
				items := []record{
					{"position": 1, "type": "assistant_message", "status": "completed", "messageId": "reply", "itemId": "reply-item", "text": "The square is red."},
					{"position": 2, "type": "assistant_message", "status": "completed", "messageId": "revision-1", "itemId": "revision-item-1", "text": "JEVONS-AMEND reply\nThe square is blue."},
					{"position": 3, "type": "assistant_message", "status": "completed", "messageId": "revision-2", "itemId": "revision-item-2", "text": "JEVONS-AMEND reply\nThe square is green."},
					{"position": 4, "type": "user_message", "createdBy": "user", "messageId": "user", "itemId": "user-item", "text": "JEVONS-AMEND reply\nUser text."},
					{"position": 5, "type": "assistant_message", "status": "completed", "messageId": "missing", "itemId": "missing-item", "text": "JEVONS-AMEND unknown\nMissing target."},
					{"position": 6, "type": "assistant_message", "status": "completed", "textTruncated": true, "messageId": "truncated", "itemId": "truncated-item", "text": "JEVONS-AMEND reply\nTruncated text."},
					{"position": 7, "type": "assistant_message", "status": "completed", "messageId": "empty", "itemId": "empty-item", "text": "JEVONS-AMEND reply\n  "},
				}
				for i := range sent {
					items = append(items, record{"position": i + 8, "type": "user_message", "createdBy": "agent", "messageId": fmt.Sprint("m", i+1), "itemId": fmt.Sprint("i", i+1), "text": sent[i]})
				}
				result = record{"thread": record{"threadId": "scratch", "title": "Scratch"}, "items": items}
			case "t3_thread_send":
				sent = append(sent, raw.Params.Arguments["message"].(string))
				result = record{"delivery": "started", "messageId": fmt.Sprint("m", len(sent))}
			}
			mu.Unlock()
			sendJSON(w, record{"result": record{"content": []record{{"type": "text", "text": encoded(result)}}}})
		default:
			w.WriteHeader(400)
		}
	}))
	defer backend.Close()
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	reg := Registry{Root: home}
	cfg := Config{Thread: "scratch", Connection: conversation.Credential{Origin: backend.URL, EnvironmentID: "lab", AccessToken: "synthetic", ExpiresAt: time.Now().Add(time.Hour)}}
	if err := save(filepath.Join(home, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	s, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(s)
	defer func() { httpServer.Close(); s.Close() }()
	c := client{t: t, url: httpServer.URL}
	code, err := reg.Issue()
	if err != nil {
		t.Fatal(err)
	}
	var answer struct {
		Token  string
		Device Device
	}
	if json.Unmarshal(c.call("POST", "pad/pair", []byte(encoded(record{"code": code, "name": "Fold"})), 200), &answer) != nil {
		t.Fatal("pairing")
	}
	c.token = answer.Token
	if err := reg.Set(answer.Device.ID, "on"); err != nil {
		t.Fatal(err)
	}
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL, true)
	was := "Please move the red square to the left side of the screen now"
	now := "Please move the blue square to the left side of the screen now"
	request := func(id, path string, body record) {
		dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('scratch',?,?,CAST(unixepoch('subsec')*1000 AS INTEGER))", "request/"+id, encoded(record{"method": "POST", "path": path, "body": body}))
		c.sync("device", dev)
		c.sync("chat", chat)
	}
	request("a", "/v1/thread/send", record{"key": "k1", "thread": "scratch", "text": was})
	waitUntil(t, "the original is visible for editing", func() bool {
		c.sync("chat", chat)
		return strings.Contains(strings.Join(chat.column(t, "SELECT value FROM conversation"), ""), was)
	})
	request("b", "/v1/thread/edit", record{"key": "k2", "thread": "scratch", "text": now, "was": was, "of": "m1"})
	var page struct{ Messages []record }
	if err := json.Unmarshal([]byte(chat.scalar(t, "SELECT value FROM conversation")), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Messages) < 7 {
		t.Fatalf("missing transcript: %v", page.Messages)
	}
	reply := page.Messages[0]
	if reply["message_id"] != "reply" || reply["text"] != "The square is green." || reply["original"] != "The square is red." || reply["edited"] != true {
		t.Fatalf("amendment did not revise the original reply: %v", reply)
	}
	if page.Messages[1]["from"] != "revision" || page.Messages[2]["from"] != "revision" || page.Messages[3]["message_id"] != "user" {
		t.Fatalf("revision leaked as a separate reply or captured user text: %v", page.Messages)
	}
	for index, want := range []string{"The square is blue.", "The square is green."} {
		row := page.Messages[index+1]
		if row["edits"] != "reply" || row["text"] != want || row["original"] != "The square is red." {
			t.Fatalf("revision cannot stand alone on a delta read: %v", row)
		}
	}
	for index, want := range []string{"JEVONS-AMEND unknown\nMissing target.", "JEVONS-AMEND reply\nTruncated text.", "JEVONS-AMEND reply\n  "} {
		row := page.Messages[index+4]
		if row["from"] != "agent" || row["text"] != want {
			t.Fatalf("invalid amendment should remain visible and leave its target alone: %v", row)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{
		"📐 Fold: " + was,
		"📐✏️ Fold: «Please move the red square to…» Please move the [red→blue] square to the …\n[message m1]",
	}
	if len(sent) != 2 || sent[0] != want[0] || sent[1] != want[1] {
		t.Fatalf("the agent received %q\nwant %q", sent, want)
	}
}
