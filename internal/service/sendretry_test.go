// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
)

// A send T3 does not answer stays the owner's, on its way: no
// acknowledgement says it failed, and the service lands it, once, when T3
// answers again. A send T3 answers and refuses is acknowledged as refused,
// with T3's reason. A fault the pad reports reaches the service log, once
// a minute however often it recurs.
// fakeT3 is a paired client of a service whose T3 is a fake: mode "down"
// answers sends with 502, "refuse" refuses them, "up" lands them (counted
// in landed). The service's log goes to logged.
type fakeT3 struct {
	thread           *fakeThread
	server           *Server
	reads, attempts  *atomic.Int32
	messages         chan string
	blocked, release chan struct{}
	pair             func() client
	c                client
	mode             *atomic.Value
	poison           *atomic.Value
	landed           *atomic.Int32
	images           *atomic.Int32
	logged           *syncBuffer
}

// T3 keeps receipts in the paired client's namespace. The conversation
// remains readable across pairings even after a command key becomes new.
type fakeThread struct {
	sync.Mutex
	client     string
	receipts   map[[2]string]string
	items      []record
	olderReads int
	pending    int
	activeRun  string
	sendMode   string
	// attachKeys: attachment sends honour clientRequestId as text sends
	// do (T3 Code+ with keyed attachment sends). Without it, as T3 is
	// today, the key is ignored and the id is the command's own.
	attachKeys bool
	uploaded   [][]byte // each picture the agent was sent
	names      []string // and what it was called
}

func (f *fakeThread) pairAgain(newer int) {
	f.Lock()
	defer f.Unlock()
	f.client = "new-client"
	for range newer {
		f.items = append(f.items, record{"position": len(f.items) + 1, "type": "assistant_message", "updatedAt": time.Now().UTC()})
	}
}

func newFakeT3(t *testing.T) fakeT3 {
	t.Helper()
	firstSendRetry, lastSendRetry = 0, 0
	t.Cleanup(func() { firstSendRetry, lastSendRetry = 2*time.Second, 30*time.Second })
	logged := &syncBuffer{}
	log.SetOutput(logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	f := isolatedT3(t)
	f.logged = logged
	return f
}

func isolatedT3(t *testing.T) fakeT3 {
	t.Helper()
	mode := &atomic.Value{} // "down", "up" or "refuse"
	mode.Store("down")
	landed := &atomic.Int32{}
	// poison is words T3 fails on every time, and on nothing else.
	poison := &atomic.Value{}
	poison.Store("")
	images := &atomic.Int32{}
	reads, attempts := &atomic.Int32{}, &atomic.Int32{}
	messages := make(chan string, 256)
	thread := &fakeThread{client: "lab", items: []record{}, receipts: make(map[[2]string]string)}
	started, release := make(chan struct{}, 1), make(chan struct{})
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mode.Load() == "park all" {
			<-release
		}
		if strings.HasPrefix(r.URL.Path, conversation.UploadPrefix) {
			sent, _ := io.ReadAll(r.Body)
			thread.Lock()
			thread.uploaded = append(thread.uploaded, sent)
			thread.Unlock()
			w.WriteHeader(http.StatusOK)
			return
		}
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
			return
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		}
		var accepted []string
		thread.Lock()
		if raw.Params.Name == "t3_thread_send_attachments" && thread.attachKeys {
			accepted = keyedAttachmentArguments
		}
		thread.Unlock()
		if refuseT3Arguments(t, w, raw.Params.Name, raw.Params.Arguments, accepted) {
			return
		}
		var result record
		switch raw.Params.Name {
		case "t3_attachment_prepare_upload":
			if mode.Load() == "cannot prepare image" {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			thread.Lock()
			thread.names = append(thread.names, encoded(raw.Params.Arguments))
			thread.Unlock()
			result = record{"attachmentId": "att-1", "relativeUrl": conversation.UploadPrefix + "att-1", "expiresAt": float64(time.Now().Add(10 * time.Minute).UnixMilli())}
		case "t3_thread_send_attachments":
			if mode.CompareAndSwap("park image", "up") {
				started <- struct{}{}
				<-release
			}
			images.Add(1)
			thread.Lock()
			defer thread.Unlock()
			msg, _ := raw.Params.Arguments["message"].(string)
			id := "message:image:" + strings.TrimPrefix(msg, "📐 Lab: ")
			if key, _ := raw.Params.Arguments["clientRequestId"].(string); thread.attachKeys && key != "" {
				id = "message:mcp:client%3A" + thread.client + ":thread-send:" + key
			}
			thread.items = append(thread.items, record{"position": len(thread.items) + 1, "type": "user_message", "messageId": id, "itemId": "item:" + id, "text": msg, "attachments": raw.Params.Arguments["attachments"], "updatedAt": time.Now().UTC()})
			if mode.Load() == "lost image reply" {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			result = record{"messageId": id, "threadId": "scratch", "status": "steered"}
		case "t3_thread_read":
			reads.Add(1)
			history := raw.Params.Arguments["view"] == "messages" && raw.Params.Arguments["maxCharsPerItem"] == float64(1)
			// Only the parked proof sees the receipt on release. The watcher
			// stays behind until the test has observed the proof's outcome.
			reveal := history && mode.CompareAndSwap("park lost history", "lost")
			if mode.CompareAndSwap("slow read", "up") ||
				reveal || history && mode.CompareAndSwap("park history", "up") {
				started <- struct{}{}
				<-release
			}
			thread.Lock()
			defer thread.Unlock()
			modeNow := mode.Load()
			before, older := raw.Params.Arguments["beforePosition"].(float64)
			if older {
				thread.olderReads++
			}
			if modeNow == "activity down" && raw.Params.Arguments["view"] == "activity" || modeNow == "unreadable" || older && modeNow == "broken history" {
				w.WriteHeader(502)
				return
			}
			items := []record{}
			if reveal || modeNow != "lost" && modeNow != "park lost history" {
				items = thread.items
				if older {
					items = items[:int(before)-1]
				}
			}
			result = record{"thread": record{"threadId": "scratch", "title": "Scratch", "pendingRequestCount": thread.pending, "activeRunId": thread.activeRun}, "earlierPosition": nil}
			if limit := int(raw.Params.Arguments["limit"].(float64)); len(items) > limit {
				items = items[len(items)-limit:]
				result["earlierPosition"] = items[0]["position"]
			}
			if modeNow == "missing cursor" {
				delete(result, "earlierPosition")
			}
			result["items"] = items
		case "t3_thread_send":
			m := mode.Load()
			attempts.Add(1)
			switch m {
			case "park send", "park all on send":
				next := "up"
				if m == "park all on send" {
					next = "park all"
				}
				if mode.CompareAndSwap(m, next) {
					started <- struct{}{}
					<-release
				}
			case "slow note":
				if strings.Contains(raw.Params.Arguments["message"].(string), "selected topic") && mode.CompareAndSwap("slow note", "up") {
					started <- struct{}{}
					<-release
				}
			case "down":
				w.WriteHeader(502)
				return
			}
			if bad := poison.Load().(string); bad != "" && strings.Contains(raw.Params.Arguments["message"].(string), bad) {
				w.WriteHeader(500)
				return
			}
			thread.Lock()
			defer thread.Unlock()
			thread.sendMode, _ = raw.Params.Arguments["mode"].(string)
			key := raw.Params.Arguments["clientRequestId"].(string)
			msg := raw.Params.Arguments["message"].(string)
			command := [2]string{thread.client, key}
			previous, seen := thread.receipts[command]
			if !seen && (m == "refuse" || m == "stored refusal") || seen && previous == "" {
				if m == "stored refusal" {
					thread.receipts[command] = ""
				}
				failure := record{"code": "capability_denied", "message": "the thread runs above this caller's access"}
				sendJSON(w, record{"result": record{"isError": true, "content": []record{{"type": "text", "text": encoded(failure)}}}})
				return
			}
			id := "message:mcp:client%3A" + thread.client + ":thread-send:" + key
			if !seen {
				thread.receipts[command] = msg
				thread.items = append(thread.items, record{"position": len(thread.items) + 1, "type": "user_message", "createdBy": "agent", "messageId": id, "itemId": "item:" + id, "text": msg, "updatedAt": time.Now().UTC()})
				landed.Add(1)
				messages <- msg
			} else if previous != msg {
				t.Error("a replay changed the original message")
			}
			if m == "lost" {
				w.WriteHeader(502)
				return
			}
			result = record{"delivery": "steered", "messageId": id}
		}
		sendJSON(w, record{"result": record{"content": []record{{"type": "text", "text": encoded(result)}}}})
	}))
	t.Cleanup(backend.Close)
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	reg := Registry{Root: home}
	cfg := Config{Thread: "scratch", Connection: conversation.Credential{Origin: backend.URL, EnvironmentID: "lab", AccessToken: "synthetic", ExpiresAt: time.Now().Add(time.Hour)}}
	if err := save(filepath.Join(home, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	server, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	server.padAbsence = time.Hour // no pad is taken for absent by the machine's pace
	httpServer := httptest.NewServer(server)
	t.Cleanup(func() { httpServer.Close(); server.Close() })
	// pair is one pairing of the owner's device: a token and a device id of its own.
	pair := func() client {
		c := client{t: t, url: httpServer.URL}
		code, err := reg.Issue()
		if err != nil {
			t.Fatal(err)
		}
		var paired struct {
			Token  string
			Device Device
		}
		if json.Unmarshal(c.call("POST", "pad/pair", []byte(encoded(record{"code": code, "name": "Lab"})), 200), &paired) != nil {
			t.Fatal("pairing")
		}
		c.token = paired.Token
		if err := reg.Set(paired.Device.ID, "on"); err != nil {
			t.Fatal(err)
		}
		return c
	}
	return fakeT3{thread: thread, blocked: started, release: release, server: server, reads: reads, attempts: attempts, messages: messages, pair: pair, c: pair(), mode: mode, poison: poison, landed: landed, images: images}
}

func TestSendsLandOrAreRefusedNeverLostToSilence(t *testing.T) {
	f := newFakeT3(t)
	c, mode, landed, logged := f.c, f.mode, f.landed, f.logged
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL+"\n"+ownerMessageDDL, true)
	// What became of each of the owner's messages, as the pad reads it.
	landings := func() string {
		return strings.Join(chat.column(t, "SELECT owner_message || '=' || CASE WHEN t3_message_id != '' THEN 'landed' WHEN refused != '' THEN 'refused' WHEN trying_since != 0 THEN 'waiting' ELSE '?' END FROM landing ORDER BY pk"), ",")
	}
	say := func(id, text string) {
		dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at) VALUES(?,'scratch',?,?)", id, text, time.Now().UnixMilli())
	}
	// T3 does not answer: the message waits, never refused, and a later one
	// behind it.
	say("k1", "Is Spyder work still pending?")
	for range 3 {
		c.sync("device", dev)
		c.sync("chat", chat)
		if got := landings(); got != "k1=waiting" {
			t.Fatalf("T3 never answered, yet the message is %s", got)
		}
	}
	if n := strings.Count(logged.String(), "t3: unreachable since "); n != 1 {
		t.Fatalf("T3 going away was logged %d times:\n%s", n, logged.String())
	}
	if strings.Contains(logged.String(), "Is Spyder") {
		t.Fatalf("the owner's words reached the log:\n%s", logged.String())
	}
	mode.Store("up")
	say("k1b", "Is Spyder work still pending, then?")
	waitUntil(t, "both land", func() bool {
		c.sync("device", dev)
		c.sync("chat", chat)
		return landings() == "k1=landed,k1b=landed"
	})
	if !strings.Contains(logged.String(), "t3: reachable again after ") || !strings.Contains(logged.String(), " landed after ") {
		t.Fatalf("T3's return or the send landing is not in the log:\n%s", logged.String())
	}
	if !strings.Contains(chat.scalar(t, "SELECT t3_message_id FROM landing WHERE owner_message='k1b'"), "thread-send:jevons-pad-") {
		t.Fatal("the landing does not name where the message landed")
	}
	// Another exchange with the same rows: the same messages, not second ones.
	c.sync("device", dev)
	c.sync("chat", chat)
	if landed.Load() != 2 || landings() != "k1=landed,k1b=landed" {
		t.Fatalf("landed %d times, landings %s", landed.Load(), landings())
	}
	mode.Store("refuse")
	say("k2", "Another.")
	c.sync("device", dev)
	c.sync("chat", chat)
	if got := chat.scalar(t, "SELECT refused FROM landing WHERE owner_message='k2'"); !strings.Contains(got, "Check access to this conversation") {
		t.Fatalf("a refusal was written as %q", got)
	}
	// The pad's own faults.
	now := time.Now().UnixMilli()
	// A fault the pad wrote while the service was down is logged when it
	// comes back (how far is kept with the device, not in memory).
	dev.write(t, "INSERT INTO pad_log(at,source,line) VALUES(?,?,?)", began.UnixMilli()-1, "event", `{"kind":"client.error","source":"pad","summary":"chat replica refused a message; converging again: changeset seq gap: expected 95, got 96"}`)
	// Every client and topics kind reaches the Mac, with the pad's time.
	dev.write(t, "INSERT INTO pad_log(at,source,line) VALUES(?,'event',?)", now, `{"kind":"topics.unreachable","summary":"the topics have not been read 3 times running (status 0)","detail":{"status":0}}`)
	for i := range 50 {
		dev.write(t, "INSERT INTO pad_log(at,source,line) VALUES(?,?,?)", now+int64(i), "event", `{"kind":"client.error","source":"pad","summary":"chat replica refused a message; converging again: diff patchset apply: not an error"}`)
	}
	dev.write(t, "INSERT INTO pad_log(at,source,line) VALUES(?,'event',?)", now, `{"kind":"client.voice","summary":"voice: listening"}`)
	dev.write(t, "INSERT INTO pad_log(at,source,line) VALUES(?,'event',?)", now, `{"kind":"client.apk","summary":"Android update: dictating","detail":{"offered":42}}`)
	dev.write(t, "INSERT INTO pad_log(at,source,line) VALUES(?,'event',?)", now, `{"kind":"client.apk","summary":"Android update: landed","detail":{"published":150,"installed_at":210,"running":42}}`)
	c.sync("device", dev)
	if n := strings.Count(logged.String(), "diff patchset apply"); n != 1 {
		t.Fatalf("the pad's fault was logged %d times:\n%s", n, logged.String())
	}
	if n := strings.Count(logged.String(), "expected 95"); n != 1 {
		t.Fatalf("a fault written while the service was down was logged %d times:\n%s", n, logged.String())
	}
	if !strings.Contains(logged.String(), time.UnixMilli(now).Format("15:04:05.000")+" the topics have not been read 3 times running") {
		t.Fatalf("a topics line did not reach the log with the pad's time:\n%s", logged.String())
	}
	// What the pad's voice did is on the Mac, once, at the pad's time,
	// and how far it has been logged outlives the process
	// (padvoice.go): a restart neither repeats it nor loses it.
	if n := strings.Count(logged.String(), "voice: listening"); n != 1 {
		t.Fatalf("the pad's voice line was logged %d times:\n%s", n, logged.String())
	}
	if !strings.Contains(logged.String(), time.UnixMilli(now).Format("15:04:05.000")+" voice: listening") {
		t.Fatalf("the pad's voice line does not carry the pad's time:\n%s", logged.String())
	}
	c.sync("device", dev)
	if n := strings.Count(logged.String(), "voice: listening"); n != 1 {
		t.Fatalf("a second sync logged the pad's voice line again (%d):\n%s", n, logged.String())
	}
	if n := strings.Count(logged.String(), "expected 95"); n != 1 {
		t.Fatalf("a second sync logged the pad's fault again (%d):\n%s", n, logged.String())
	}
	for _, line := range []string{`Android update: dictating {"offered":42}`, `Android update: landed {"published":150,"installed_at":210,"running":42}`} {
		if strings.Count(logged.String(), line) != 1 {
			t.Errorf("want one service log entry for %q", line)
		}
	}
	kept, _ := filepath.Glob(filepath.Join(f.server.registry.Root, "device-*.json"))
	found := false
	for _, k := range kept {
		b, _ := os.ReadFile(k)
		found = found || strings.Contains(string(b), fmt.Sprintf(`"VoiceLogAt":%d`, now+49))
	}
	if !found {
		t.Fatalf("how far the voice lines are logged is not kept with the device: %v", kept)
	}
}

func TestPadPreservesOwnerCards(t *testing.T) {
	f := newFakeT3(t)
	f.mode.Store("up")
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL+"\n"+picturedMessageDDL, true)
	f.c.sync("chat", chat)
	send := func(id, want string) {
		t.Helper()
		dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,pictures) VALUES(?,'scratch',?,CAST(unixepoch('subsec')*1000 AS INTEGER),'')", id, id)
		f.c.sync("device", dev)
		f.c.sync("chat", chat)
		f.thread.Lock()
		defer f.thread.Unlock()
		if f.thread.sendMode != want || !strings.Contains(strings.Join(chat.column(t, "SELECT t3_message_id FROM landing"), ","), "-"+id) {
			t.Errorf("%s: delivery mode %q, want %q and a receipt", id, f.thread.sendMode, want)
		}
		f.thread.sendMode = ""
	}
	f.thread.Lock()
	f.thread.pending = 1
	f.thread.activeRun = "run"
	f.thread.Unlock()
	send("question", "queue")
	f.thread.Lock()
	f.thread.pending = 0
	card := record{"type": "secret_request", "status": "waiting", "position": 2, "runId": "run"}
	f.thread.items = append(f.thread.items, card)
	for range 100 {
		f.thread.items = append(f.thread.items, record{"type": "command_execution", "position": len(f.thread.items) + 1, "runId": "run"})
	}
	f.thread.Unlock()
	send("password", "queue")
	hash := stagePicture(t, f, dev, chat, "photo")
	dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at,pictures) VALUES('pic','scratch','photo',CAST(unixepoch('subsec')*1000 AS INTEGER),?)", hash)
	f.c.sync("device", dev)
	if f.images.Load() != 0 {
		t.Error("picture steered through a card")
	}
	f.thread.Lock()
	card["status"] = "completed"
	f.thread.Unlock()
	f.c.sync("device", dev)
	f.c.sync("chat", chat)
	if f.images.Load() != 1 {
		t.Error("picture did not resume")
	}
	send("clear", "auto")
	f.mode.Store("activity down")
	send("unknown", "queue")
}
