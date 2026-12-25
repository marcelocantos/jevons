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

// queueT3 is a thread that is busy: what is sent to it waits in its queue,
// in no page of the thread, until start. It answers t3_queue as the
// installed T3 did on a scratch thread on 2026-12-24.
type queueT3 struct {
	mu            sync.Mutex
	started, sent []string // messages in the thread; queued texts
	ids           []string // of sent, in order
	queued        []bool
	edits         int
	// startAtEdit begins the queued turn just as its edit arrives.
	startAtEdit bool
	// loseAnswer applies an edit and answers nothing.
	loseAnswer int
}

func (q *queueT3) start() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.startLocked()
}

func (q *queueT3) startLocked() {
	for i := range q.sent {
		if q.queued[i] {
			q.queued[i] = false
			q.started = append(q.started, q.ids[i])
		}
	}
}

func (q *queueT3) serve(t *testing.T, w http.ResponseWriter, r *http.Request) {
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
	if raw.Method == "initialize" {
		w.Header().Set("Mcp-Session-Id", "lab")
		sendJSON(w, record{"result": record{}})
		return
	}
	if raw.Method != "tools/call" {
		w.WriteHeader(202)
		return
	}
	args := raw.Params.Arguments
	if refuseT3Arguments(t, w, raw.Params.Name, args, nil) {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	var result record
	switch raw.Params.Name {
	case "t3_thread_read":
		items := []record{}
		for n, id := range q.started {
			for i := range q.ids {
				if q.ids[i] == id {
					items = append(items, record{"position": n, "type": "user_message", "createdBy": "agent", "messageId": id, "itemId": "item-" + id, "text": q.sent[i]})
				}
			}
		}
		result = record{"thread": record{"threadId": "scratch", "title": "Scratch"}, "items": items}
	case "t3_thread_send":
		id := fmt.Sprint("m", len(q.sent)+1)
		q.sent, q.ids, q.queued = append(q.sent, args["message"].(string)), append(q.ids, id), append(q.queued, true)
		result = record{"delivery": "queued", "messageId": id}
	case "t3_queue":
		if args["action"] == "edit" && q.startAtEdit {
			q.startLocked()
		}
		at := -1
		items := []record{}
		for i := range q.sent {
			if !q.queued[i] {
				continue
			}
			run := "run-" + q.ids[i]
			// The list cuts the text short, the machine line with it.
			items = append(items, record{"queuedRunId": run, "text": q.sent[i][:20], "truncated": true})
			if args["queuedRunId"] == run {
				at = i
			}
		}
		switch {
		case args["action"] == "list":
			result = record{"items": items, "nextCursor": nil}
		case at < 0:
			sendJSON(w, record{"result": record{"isError": true, "content": []record{{"type": "text", "text": `{"code":"invalid_request","message":"Run is not queued."}`}}}})
			return
		case args["action"] == "read":
			result = record{"queuedRunId": args["queuedRunId"], "text": q.sent[at], "truncated": false}
		case args["action"] == "edit":
			q.sent[at] = args["text"].(string)
			q.edits++
			if q.loseAnswer > 0 {
				q.loseAnswer--
				w.WriteHeader(503)
				return
			}
			result = record{"sequence": q.edits}
		}
	}
	sendJSON(w, record{"result": record{"content": []record{{"type": "text", "text": encoded(result)}}}})
}

func TestEditOfAQueuedMessage(t *testing.T) {
	const was, now = "Paint the gate red", "Paint the gate blue"
	for _, c := range []struct {
		name string
		set  func(q *queueT3)
		// The message as the agent will read it, and whether a note followed.
		inPlace bool
	}{
		{name: "still queued", set: func(*queueT3) {}, inPlace: true},
		{name: "answer to the edit lost", set: func(q *queueT3) { q.loseAnswer = 1 }, inPlace: true},
		{name: "starts as the edit arrives", set: func(q *queueT3) { q.startAtEdit = true }},
		{name: "already started", set: func(q *queueT3) { q.startLocked() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			q := &queueT3{}
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { q.serve(t, w, r) }))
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
			pad := client{t: t, url: httpServer.URL}
			code, err := reg.Issue()
			if err != nil {
				t.Fatal(err)
			}
			var answer struct {
				Token  string
				Device Device
			}
			if json.Unmarshal(pad.call("POST", "pad/pair", []byte(encoded(record{"code": code, "name": "Fold"})), 200), &answer) != nil {
				t.Fatal("pairing")
			}
			pad.token = answer.Token
			if err := reg.Set(answer.Device.ID, "on"); err != nil {
				t.Fatal(err)
			}
			chat := clientLink(t, chatDDL, false)
			dev := clientLink(t, topicDeviceDDL(t), true)
			landed := func(id string) (t3 string) {
				for r := range chat.db.Rows("SELECT t3_message_id FROM landing WHERE owner_message = ?", id) {
					t3 = r.Text(0)
				}
				return t3
			}
			write := func(id, text, revises, prior string) {
				dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,revises,was) VALUES(?,'scratch',?,?,?,?)", id, text, time.Now().UnixMilli(), revises, prior)
				waitUntil(t, id+" landed", func() bool {
					c := pad
					c.sync("device", dev)
					c.sync("chat", chat)
					return landed(id) != ""
				})
			}
			write("k1", was, "", "")
			q.mu.Lock()
			c.set(q)
			q.mu.Unlock()
			write("k2", now, "m1", was)
			q.start()

			q.mu.Lock()
			sent, edits := append([]string(nil), q.sent...), q.edits
			q.mu.Unlock()
			if c.inPlace {
				if len(sent) != 1 || edits != 1 || stripRef(sent[0]) != "📐 Fold: "+now || sent[0] == stripRef(sent[0]) || landed("k2") != "m1" {
					t.Fatalf("the agent reads %q after %d edits, landed as %q", sent, edits, landed("k2"))
				}
				// The thread shows the new words, as a message and not as a
				// revision of one.
				waitUntil(t, "the thread shows the new words", func() bool {
					pad.sync("chat", chat)
					m := chatMessages(t, chat)
					return len(m) == 1 && m[0]["text"] == now && m[0]["from"] == "owner" && m[0]["edited"] == false && m[0]["edits"] == ""
				})
				return
			}
			if len(sent) != 2 || edits != 0 || stripRef(sent[0]) != "📐 Fold: "+was ||
				!strings.HasPrefix(sent[1], "📐✏️ Fold: «") || !strings.Contains(sent[1], now) || landed("k2") != "m2" {
				t.Fatalf("the agent reads %q after %d edits, landed as %q", sent, edits, landed("k2"))
			}
		})
	}
}
