// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
	"github.com/marcelocantos/jevons/internal/voice"
)

func TestServiceGrantRecoveryAndReplay(t *testing.T) {
	var sends atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == conversation.DescriptorPath {
			if r.Header.Get("Authorization") != "" {
				t.Error("credential on discovery")
			}
			sendJSON(w, record{"environmentId": "lab"})
			return
		}
		if r.URL.Path != "/mcp" || r.Header.Get("Authorization") != "Bearer synthetic" {
			w.WriteHeader(401)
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
			if raw.Params.Arguments["threadId"] != "scratch" || r.Header.Get("Mcp-Session-Id") != "lab" {
				t.Error("unexpected destination")
				w.WriteHeader(409)
				return
			}
			if refuseT3Arguments(t, w, raw.Params.Name, raw.Params.Arguments, nil) {
				return
			}
			var result record
			switch raw.Params.Name {
			case "t3_thread_read":
				result = record{"thread": record{"threadId": "scratch", "title": "Scratch"}, "items": []record{
					{"position": 1, "type": "assistant_message", "status": "completed", "text": "A short answer.", "itemId": "a"},
					{"position": 2, "type": "user_message", "createdBy": "agent", "messageId": "synthetic-receipt", "itemId": "owner", "text": "Internal envelope"},
					{"position": 0, "type": "user_message", "createdBy": "agent", "text": "Hidden background notification", "itemId": "b"},
				}}
			case "t3_thread_send":
				if !strings.HasPrefix(raw.Params.Arguments["clientRequestId"].(string), "jevons-pad-") {
					t.Error("missing stable request name")
				}
				sends.Add(1)
				result = record{"delivery": "started", "messageId": "synthetic-receipt"}
			default:
				w.WriteHeader(404)
				return
			}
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
	if err := save(filepath.Join(home, "topics.json"), record{"topics": []record{{"id": "lunch", "title": "Lunch", "ask": "When?"}}}); err != nil {
		t.Fatal(err)
	}
	start := func() (*Server, *httptest.Server) {
		s, err := Open(home)
		if err != nil {
			t.Fatal(err)
		}
		return s, httptest.NewServer(s)
	}
	server, httpServer := start()
	defer func() { httpServer.Close(); server.Close() }()
	c := client{t: t, url: httpServer.URL}
	original := server.bundle.Modules["jevons"]
	server.bundle.Modules["jevons"] = "changed after open"
	var served struct{ Modules map[string]string }
	if json.Unmarshal(c.call("GET", "pad/bundle", nil, 200), &served) != nil || served.Modules["jevons"] != original {
		t.Error("bundle re-encoded on GET")
	}
	server.bundle.Modules["jevons"] = original
	code, err := reg.Issue()
	if err != nil {
		t.Fatal(err)
	}
	pair := []byte(encoded(record{"code": code, "name": "Lab"}))
	var answer struct {
		Token  string
		Device Device
	}
	if json.Unmarshal(c.call("POST", "pad/pair", pair, 200), &answer) != nil || answer.Device.Chat || answer.Token == "" {
		t.Fatal("invalid pairing result")
	}
	c.call("POST", "pad/pair", pair, 410) // spent: no code is active
	c.token = answer.Token
	c.call("GET", "status", nil, 200)
	c.call("POST", "pipe/chat", nil, 403)
	if err := reg.Set(answer.Device.ID, "on"); err != nil {
		t.Fatal(err)
	}
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL, true)
	dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('scratch','running_bundle',?,CAST(unixepoch('subsec')*1000 AS INTEGER))", `{"hash":"feedfeedfeedfeed","loaded_at":1800000000000}`)
	dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('scratch','request/a',?,CAST(unixepoch('subsec')*1000 AS INTEGER))", `{"method":"POST","path":"/v1/thread/send","body":{"key":"id","thread":"scratch","text":"Keep the routes."}}`)
	dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('scratch','request/b',?,CAST(unixepoch('subsec')*1000 AS INTEGER))", `{"method":"POST","path":"/v1/voice/settings","body":{"setting":"recognition","value":"hosted"}}`)
	for i := range 2 {
		if i > 0 {
			httpServer.Close()
			server.Close()
			server, httpServer = start()
			c.url = httpServer.URL
		}
		c.sync("device", dev)
		running := Received(home, []string{answer.Device.ID})[answer.Device.ID].Running
		if running != (RunningBundle{Hash: "feedfeedfeedfeed", LoadedAt: 1800000000000}) {
			t.Fatalf("reported bundle after device sync %d: %+v", i, running)
		}
		waitUntil(t, "watcher published conversation and settings", func() bool {
			c.sync("chat", chat)
			return strings.Contains(strings.Join(chat.column(t, "SELECT value FROM conversation"), ""), "hosted")
		})
		body := chat.scalar(t, "SELECT value FROM conversation")
		if !strings.Contains(body, "A short answer.") || strings.Contains(body, "Hidden background") || !strings.Contains(body, "hosted") {
			t.Fatal("bad conversation or lost setting")
		}
		if !strings.Contains(chat.scalar(t, "SELECT result FROM ack WHERE id='a'"), "synthetic-receipt") {
			t.Fatal("missing receipt")
		}
		if !strings.Contains(chat.scalar(t, "SELECT topic_json FROM topics"), "Lunch") {
			t.Fatal("missing topic")
		}
	}
	if sends.Load() != 1 {
		t.Fatalf("delivered %d times", sends.Load())
	}
	// A second granted client sees the confirmed submission even after the
	// daemon restarted. It shares the voice choice. Its grants are its own.
	second := client{t: t, url: c.url}
	code, err = reg.Issue()
	if err != nil {
		t.Fatal(err)
	}
	var other struct {
		Token  string
		Device Device
	}
	if json.Unmarshal(second.call("POST", "pad/pair", []byte(encoded(record{"code": code, "name": "Second"})), 200), &other) != nil {
		t.Fatal("second pairing")
	}
	second.token = other.Token
	second.call("POST", "pipe/chat", nil, 403)
	if err := reg.Set(other.Device.ID, "on"); err != nil {
		t.Fatal(err)
	}
	peer := clientLink(t, chatDDL, false)
	second.sync("chat", peer)
	page := peer.scalar(t, "SELECT value FROM conversation")
	if strings.Count(page, "Keep the routes.") != 1 || strings.Contains(page, "Internal envelope") || strings.Contains(page, "Hidden background") || !strings.Contains(page, "hosted") {
		t.Fatal("wrong shared conversation or missing shared voice choice")
	}
	if err := reg.Set(answer.Device.ID, "off"); err != nil {
		t.Fatal(err)
	}
	c.call("POST", "pipe/device", nil, 403)
	if err := reg.Set(answer.Device.ID, "revoke"); err != nil {
		t.Fatal(err)
	}
	c.call("GET", "status", nil, 401)
}

// Drive the regular mic and words pipes through the provider interface.
// No hardware or hosted account is involved.
type speechFixture struct {
	results chan voice.Result
	opened  atomic.Int32
	closed  atomic.Bool
	brief   atomic.Pointer[voice.Brief]
}

func (f *speechFixture) Open(_ context.Context, _ string, b voice.Brief) (voice.Stream, error) {
	f.opened.Add(1)
	f.brief.Store(&b)
	return f, nil
}
func (f *speechFixture) WriteAudio(_ context.Context, pcm []byte) error {
	if len(pcm) != 3200 {
		return context.Canceled
	}
	f.results <- voice.Result{Changed: true, Final: "A", Partial: " test",
		FinalTokens:   []voice.Token{{Text: "A", Confidence: 0.95, Known: true}},
		PartialTokens: []voice.Token{{Text: " test", Confidence: 0.4, Known: true}}}
	return nil
}
func (f *speechFixture) Finalize(context.Context) error { return nil }
func (f *speechFixture) EndAudio(context.Context) error {
	f.results <- voice.Result{Changed: true, Final: " message.", Finished: true,
		FinalTokens: []voice.Token{{Text: " message", Confidence: 0.5, Known: true}, {Text: ".", Confidence: 0.99, Known: true}}}
	return nil
}
func (f *speechFixture) Close() { f.closed.Store(true) }
func (f *speechFixture) Next(ctx context.Context) (voice.Result, error) {
	select {
	case <-ctx.Done():
		return voice.Result{}, ctx.Err()
	case result := <-f.results:
		return result, nil
	}
}

func TestHostedStreamAndLimit(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Thread: "scratch", Soniox: "synthetic", DailySeconds: 1, Connection: conversation.Credential{Origin: "http://127.0.0.1:1", EnvironmentID: "lab", AccessToken: "synthetic", ExpiresAt: time.Now().Add(time.Hour)}}
	if err := save(filepath.Join(root, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	provider := &speechFixture{results: make(chan voice.Result, 2)}
	s.recognizer = provider
	httpServer := httptest.NewServer(s)
	defer httpServer.Close()
	code, err := s.registry.Issue()
	if err != nil {
		t.Fatal(err)
	}
	d, token, err := s.registry.redeem(code, "Lab")
	if err != nil {
		t.Fatal(err)
	}
	c := client{t: t, url: httpServer.URL, token: token}
	c.call("POST", "pipe/mic", nil, 403)
	if err := s.registry.Set(d.ID, "on"); err != nil {
		t.Fatal(err)
	}
	mic := clientLink(t, micDDL, true)
	words := clientLink(t, wordsDDL, false)
	mic.write(t, "INSERT INTO mic(pk,value) VALUES(1,?),(2,?)", `{"type":"start"}`, encoded(record{"type": "audio", "data": base64.StdEncoding.EncodeToString(make([]byte, 3200))}))
	c.sync("mic", mic)
	waitWords := func(want string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for {
			c.sync("words", words)
			text := words.scalar(t, "SELECT COALESCE(group_concat(value),'') FROM words")
			if strings.Contains(text, want) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("missing recognition result")
			}
		}
	}
	waitWords(`"partial":" test"`)
	// The provisional tail's doubt rides with the words, so the pad can mark
	// it before the turn is over.
	if !strings.Contains(words.scalar(t, "SELECT group_concat(value) FROM words"), `"doubts":["test"]`) {
		t.Fatal("the unsure provisional word was not reported")
	}
	mic.write(t, "INSERT INTO mic(pk,value) VALUES(3,?)", `{"type":"stop"}`)
	c.sync("mic", mic)
	waitWords(`"reason":"stopped"`)
	if !strings.Contains(words.scalar(t, "SELECT group_concat(value) FROM words"), `"final":"A message."`) || !provider.closed.Load() {
		t.Fatal("missing final result or stream still open")
	}
	// Only the final words are doubted once the turn has ended: "test" was
	// provisional and was never confirmed; "message" was final at 0.5.
	if ended := words.scalar(t, "SELECT value FROM words WHERE value LIKE '%\"type\":\"end\"%'"); !strings.Contains(ended, `"doubts":["message"]`) {
		t.Fatalf("the end did not carry the final doubts: %s", ended)
	}
	status := s.recognitionStatus()
	if status["available"] != false || status["back_at"] == nil {
		t.Fatal("quota not reflected in status")
	}
	retry := &listen{backend: s}
	var refused unavailable
	if err := retry.begin(); !errors.As(err, &refused) || provider.opened.Load() != 1 {
		t.Fatal("opened provider after daily cap")
	}
	// The relay's dictation ends with the service's reason, as a direct grant's refusal says it.
	if string(refused) != status["reason"] {
		t.Fatalf("the relay's refusal is not the service's reason: %q", refused)
	}
}

// scriptedThread is a conversation with no account and no live send. It
// counts deliveries and echoes each request's own name as its message id.
func scriptedThread(t *testing.T, sends *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == conversation.DescriptorPath {
			if r.Header.Get("Authorization") != "" {
				t.Error("credential on discovery")
			}
			sendJSON(w, record{"environmentId": "lab"})
			return
		}
		if r.URL.Path != "/mcp" || r.Header.Get("Authorization") != "Bearer synthetic" {
			w.WriteHeader(401)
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
			if raw.Params.Arguments["threadId"] != "scratch" || r.Header.Get("Mcp-Session-Id") != "lab" {
				t.Error("unexpected destination")
				w.WriteHeader(409)
				return
			}
			if refuseT3Arguments(t, w, raw.Params.Name, raw.Params.Arguments, nil) {
				return
			}
			var result record
			switch raw.Params.Name {
			case "t3_thread_read":
				result = record{"thread": record{"threadId": "scratch", "title": "Scratch"}, "items": []record{
					{"position": 1, "type": "assistant_message", "status": "completed", "text": "A short answer.", "itemId": "a"},
				}}
			case "t3_thread_send":
				name, _ := raw.Params.Arguments["clientRequestId"].(string)
				if !strings.HasPrefix(name, "jevons-pad-") {
					t.Error("missing stable request name")
				}
				sends.Add(1)
				result = record{"delivery": "started", "messageId": name}
			default:
				w.WriteHeader(404)
				return
			}
			sendJSON(w, record{"result": record{"content": []record{{"type": "text", "text": encoded(result)}}}})
		default:
			w.WriteHeader(400)
		}
	}))
}

func ackOf(t *testing.T, chat *link, id string) (string, string) {
	t.Helper()
	for row := range chat.db.Rows("SELECT CAST(status AS TEXT), result FROM ack WHERE id=?", id) {
		if err := row.Err(); err != nil {
			t.Fatal(err)
		}
		return row.Text(0), row.Text(1)
	}
	t.Fatal("missing ack", id)
	return "", ""
}

func column(t *testing.T, chat *link, q string) string {
	t.Helper()
	var out string
	for row := range chat.db.Rows(q) {
		if err := row.Err(); err != nil {
			t.Fatal(err)
		}
		out += row.Text(0)
	}
	return out
}

func journalOf[T any](t *testing.T, home, pattern string, read func(string) (T, error)) T {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(home, pattern))
	if err != nil || len(matches) != 1 {
		t.Fatalf("%s files: %v %v", pattern, matches, err)
	}
	got, err := read(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestSharedTopicAcknowledgements(t *testing.T) {
	var sends atomic.Int32
	backend := scriptedThread(t, &sends)
	defer backend.Close()
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	connect := record{"id": "connect-pippa", "title": "Jevons", "state": "waiting_on_owner", "ask": "Which iPad?", "options": []record{{"label": "Connect Pippa", "send": "Connect Pippa"}}}
	routes := record{"id": "routes", "title": "Routes", "state": "waiting_on_owner", "ask": "Keep both?", "options": []record{{"label": "Keep the routes", "send": "Keep the routes."}}}
	connectHash := questionHash(connect)
	routesHash := questionHash(routes)
	cfg := Config{Thread: "scratch", Connection: conversation.Credential{Origin: backend.URL, EnvironmentID: "lab", AccessToken: "synthetic", ExpiresAt: time.Now().Add(time.Hour)}}
	if err := save(filepath.Join(home, "jevons.json"), cfg); err != nil || save(filepath.Join(home, "topics.json"), record{"topics": []record{connect, routes}}) != nil {
		t.Fatal("seed")
	}
	open := func() (*Server, *httptest.Server) {
		t.Helper()
		s, err := Open(home)
		if err != nil {
			t.Fatal(err)
		}
		return s, httptest.NewServer(s)
	}
	server, httpServer := open()
	defer func() { httpServer.Close(); server.Close() }()
	reg := server.registry
	pair := func(name, replica string) (client, string) {
		t.Helper()
		c := client{t: t, url: httpServer.URL, replica: replica}
		code, err := reg.Issue()
		if err != nil {
			t.Fatal(err)
		}
		var answer struct {
			Token  string
			Device Device
		}
		if json.Unmarshal(c.call("POST", "pad/pair", []byte(encoded(record{"code": code, "name": name})), 200), &answer) != nil || answer.Token == "" {
			t.Fatal("pairing", name)
		}
		if err := reg.Set(answer.Device.ID, "on"); err != nil {
			t.Fatal(err)
		}
		c.token = answer.Token
		return c, answer.Device.ID
	}
	pippa, pippaID := pair("Pippa", "pippa")
	fold, foldID := pair("Fold", "fold")
	pippaChat, foldChat := clientLink(t, chatDDL, false), clientLink(t, chatDDL, false)
	pippaDev, foldDev := clientLink(t, deviceDDL, true), clientLink(t, deviceDDL, true)
	pippa.sync("chat", pippaChat)
	fold.sync("chat", foldChat)
	if !strings.Contains(column(t, pippaChat, "SELECT topic_json FROM topics"), "Which iPad?") || !strings.Contains(column(t, foldChat, "SELECT topic_json FROM topics"), "Keep both?") {
		t.Fatal("both clients should see both questions")
	}
	submit := func(c client, dev, chat *link, id, body string) (string, string) {
		t.Helper()
		dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('pad',?,?,CAST(unixepoch('subsec')*1000 AS INTEGER))", "request/"+id, body)
		c.sync("device", dev)
		c.sync("chat", chat)
		return ackOf(t, chat, id)
	}
	choice := func(id, hash, text, key string) string {
		return encoded(record{"method": "POST", "path": "/v1/thread/send", "body": record{"key": key, "thread": "scratch", "text": text, "topic": record{"id": id, "title": "Jevons", "ask_hash": hash}}})
	}
	status, result := submit(pippa, pippaDev, pippaChat, "answer", encoded(record{"method": "POST", "path": "/v1/topics/answer", "body": record{"id": "connect-pippa", "ask_hash": connectHash}}))
	if status != "200" || result == "" {
		t.Fatal("answer was not acknowledged", status, result)
	}
	fold.sync("chat", foldChat)
	pippa.sync("chat", pippaChat)
	for _, page := range []string{column(t, foldChat, "SELECT topic_json FROM topics"), column(t, pippaChat, "SELECT topic_json FROM topics")} {
		if strings.Contains(page, "Which iPad?") || !strings.Contains(page, "Keep both?") || !strings.Contains(page, `"answered":true`) {
			t.Fatal("acknowledgement did not reach both feeds", page)
		}
	}
	if sends.Load() != 0 {
		t.Fatal("an acknowledgement delivered a message")
	}
	// The choice belongs to the conversation. Neither pad needs a private copy.
	if err := save(filepath.Join(home, "topics.json"), record{"topics": []record{routes}}); err != nil {
		t.Fatal(err)
	}
	status, result = submit(fold, foldDev, foldChat, "late", choice("connect-pippa", connectHash, "Connect Pippa", "late"))
	if status != "409" || !strings.Contains(result, "no longer available") || sends.Load() != 0 {
		t.Fatal("retired choice was delivered", status, result, sends.Load())
	}
	kept := server.answered(questionID{Topic: "connect-pippa", Hash: connectHash})
	if !kept.Settled || kept.ID != "" {
		t.Fatal("missing acknowledgement", kept)
	}
	status, result = submit(pippa, pippaDev, pippaChat, "routes", choice("routes", routesHash, "Keep the routes.", "routes"))
	if status != "200" || sends.Load() != 1 {
		t.Fatal("first delivery did not send", status, sends.Load())
	}
	var first struct {
		MessageID string `json:"message_id"`
	}
	if json.Unmarshal([]byte(result), &first) != nil || !strings.Contains(first.MessageID, pippaID) {
		t.Fatal("first delivery not bound to the sending device", result)
	}
	status, again := submit(fold, foldDev, foldChat, "same", choice("routes", routesHash, "Keep the routes.", "same"))
	var shared struct {
		MessageID string `json:"message_id"`
		Delivery  string `json:"delivery"`
	}
	if status != "200" || json.Unmarshal([]byte(again), &shared) != nil || shared.MessageID != first.MessageID || shared.Delivery != "shared" || sends.Load() != 1 {
		t.Fatal("second device delivered the choice again", status, again, sends.Load())
	}
	if c := server.answered(questionID{Topic: "routes", Hash: routesHash}); c.ID != first.MessageID || c.Device != pippaID {
		t.Fatal("not the original answer", c)
	}
	httpServer.Close()
	server.Close()
	server, httpServer = open()
	pippa.url, fold.url = httpServer.URL, httpServer.URL
	fold.sync("device", foldDev)
	fold.sync("chat", foldChat)
	pippa.sync("device", pippaDev)
	pippa.sync("chat", pippaChat)
	if strings.Contains(column(t, foldChat, "SELECT coalesce(group_concat(topic_json),'') FROM topics"), "Which iPad?") {
		t.Fatal("restart left the retired choice on the pad")
	}
	replayStatus, replayResult := ackOf(t, foldChat, "same")
	if replayStatus != "200" || !strings.Contains(replayResult, first.MessageID) || sends.Load() != 1 {
		t.Fatal("reconnect delivered again", replayStatus, replayResult, sends.Load())
	}
	if err := save(filepath.Join(home, "topics.json"), record{"topics": []record{}}); err != nil {
		t.Fatal(err)
	}
	status, result = submit(fold, foldDev, foldChat, "resurfaced", choice("routes", routesHash, "Keep the routes.", "resurfaced"))
	if status != "200" || !strings.Contains(result, first.MessageID) || strings.Contains(result, "started") || sends.Load() != 1 {
		t.Fatal("retired choice resurfaced as a new message", status, result, sends.Load())
	}
	if strings.Contains(column(t, foldChat, "SELECT coalesce(group_concat(topic_json),'') FROM topics"), "routes") {
		t.Fatal("retired topic still in the feed")
	}
	status, _ = submit(fold, foldDev, foldChat, "note", `{"method":"POST","path":"/v1/thread/send","body":{"key":"note","thread":"scratch","text":"A separate note."}}`)
	if status != "200" || sends.Load() != 2 {
		t.Fatal("ordinary message was blocked", status, sends.Load())
	}
	note, err := server.words.read("note")
	if err != nil || note.what.T3 == "" || note.text != "A separate note." || server.byID[first.MessageID].Body != "Keep the routes." || len(server.answers.facts) != 2 {
		t.Fatal("message or answer history changed", err)
	}
	foldDev.write(t, "DELETE FROM pad_state WHERE key='request/note'")
	fold.sync("device", foldDev)
	foldDev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('pad',?,?,CAST(unixepoch('subsec')*1000 AS INTEGER))", "request/note", `{"method":"POST","path":"/v1/thread/send","body":{"key":"note","thread":"scratch","text":"A separate note."}}`)
	fold.sync("device", foldDev)
	fold.sync("chat", foldChat)
	noteStatus, noteResult := ackOf(t, foldChat, "note")
	if sends.Load() != 2 || noteStatus != "200" || !strings.Contains(noteResult, "note") {
		t.Fatal("replay after the acknowledgement was dropped delivered again", sends.Load(), noteStatus, noteResult)
	}
	if pippaID == foldID {
		t.Fatal("clients share an id")
	}
}

func TestAFinishedPromptRetiresWithoutDone(t *testing.T) {
	var sends atomic.Int32
	backend := scriptedThread(t, &sends)
	defer backend.Close()
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	connect := record{"id": "connect-pippa", "title": "Jevons", "state": "waiting_on_owner", "ask": "Which iPad?", "options": []record{{"label": "Connect Pippa", "send": "Connect Pippa"}, {"label": "Done", "send": "Connect Pippa"}}}
	other := record{"id": "routes", "title": "Routes", "state": "waiting_on_owner", "ask": "Keep both?", "options": []record{{"label": "Keep the routes", "send": "Keep the routes."}}}
	connectHash := questionHash(connect)
	cfg := Config{Thread: "scratch", Connection: conversation.Credential{Origin: backend.URL, EnvironmentID: "lab", AccessToken: "synthetic", ExpiresAt: time.Now().Add(time.Hour)}}
	if err := save(filepath.Join(home, "jevons.json"), cfg); err != nil || save(filepath.Join(home, "topics.json"), record{"topics": []record{connect, other}}) != nil {
		t.Fatal("seed")
	}
	open := func() (*Server, *httptest.Server) {
		t.Helper()
		s, err := Open(home)
		if err != nil {
			t.Fatal(err)
		}
		return s, httptest.NewServer(s)
	}
	server, httpServer := open()
	defer func() { httpServer.Close(); server.Close() }()
	reg := server.registry
	pair := func(name, replica string) client {
		t.Helper()
		c := client{t: t, url: httpServer.URL, replica: replica}
		code, err := reg.Issue()
		if err != nil {
			t.Fatal(err)
		}
		var answer struct {
			Token  string
			Device Device
		}
		if json.Unmarshal(c.call("POST", "pad/pair", []byte(encoded(record{"code": code, "name": name})), 200), &answer) != nil || answer.Token == "" {
			t.Fatal("pairing", name)
		}
		if err := reg.Set(answer.Device.ID, "on"); err != nil {
			t.Fatal(err)
		}
		c.token = answer.Token
		return c
	}
	fold, pippa := pair("Fold", "fold"), pair("Pippa", "pippa")
	foldChat, pippaChat := clientLink(t, chatDDL, false), clientLink(t, chatDDL, false)
	foldDev := clientLink(t, deviceDDL, true)
	fold.sync("chat", foldChat)
	pippa.sync("chat", pippaChat)
	if !strings.Contains(column(t, foldChat, "SELECT topic_json FROM topics"), "Which iPad?") || !strings.Contains(column(t, pippaChat, "SELECT topic_json FROM topics"), "Done") {
		t.Fatal("the prompt was not served")
	}
	// The work is done. The ask text is still in the file. Nobody presses Done.
	finished := record{"id": "connect-pippa", "title": "Jevons", "state": "in_progress", "ask": "Which iPad?", "summary": "Pippa is paired.", "options": []record{{"label": "Connect Pippa", "send": "Connect Pippa"}, {"label": "Done", "send": "Connect Pippa"}}}
	if err := save(filepath.Join(home, "topics.json"), record{"topics": []record{finished, other}}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "finished topic reached both pads", func() bool {
		fold.sync("chat", foldChat)
		pippa.sync("chat", pippaChat)
		return !strings.Contains(column(t, foldChat, "SELECT ask FROM topic")+column(t, pippaChat, "SELECT ask FROM topic"), "Which iPad?")
	})
	for _, who := range []*link{foldChat, pippaChat} {
		page := column(t, who, "SELECT topic_json FROM topics")
		if strings.Contains(page, "Which iPad?") || strings.Contains(page, "Done") || !strings.Contains(page, "Keep both?") {
			t.Fatal("finished prompt still served", page)
		}
	}
	choice := encoded(record{"method": "POST", "path": "/v1/thread/send", "body": record{"key": "late", "thread": "scratch", "text": "Connect Pippa", "topic": record{"id": "connect-pippa", "title": "Jevons", "ask_hash": connectHash}}})
	foldDev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('pad',?,?,CAST(unixepoch('subsec')*1000 AS INTEGER))", "request/late", choice)
	fold.sync("device", foldDev)
	fold.sync("chat", foldChat)
	status, result := ackOf(t, foldChat, "late")
	if status != "409" || !strings.Contains(result, "no longer available") || sends.Load() != 0 {
		t.Fatal("a missed Done delivered the finished prompt", status, result, sends.Load())
	}
	httpServer.Close()
	server.Close()
	server, httpServer = open()
	fold.url, pippa.url = httpServer.URL, httpServer.URL
	fold.sync("chat", foldChat)
	pippa.sync("chat", pippaChat)
	if strings.Contains(column(t, foldChat, "SELECT coalesce(group_concat(topic_json),'') FROM topics"), "Which iPad?") {
		t.Fatal("restart served the finished prompt")
	}
	replayStatus, replayResult := ackOf(t, foldChat, "late")
	if replayStatus != "409" || sends.Load() != 0 || !strings.Contains(replayResult, "no longer available") {
		t.Fatal("reconnect delivered the finished prompt", replayStatus, replayResult, sends.Load())
	}
	fresh := record{"id": "routes", "title": "Routes", "state": "waiting_on_owner", "ask": "Keep both routes?", "options": []record{{"label": "Keep the routes", "send": "Keep the routes."}}}
	if err := save(filepath.Join(home, "topics.json"), record{"topics": []record{finished, fresh}}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "new question reached Fold", func() bool {
		fold.sync("chat", foldChat)
		return strings.Contains(column(t, foldChat, "SELECT ask FROM topic"), "Keep both routes?")
	})
	page := column(t, foldChat, "SELECT topic_json FROM topics")
	if strings.Contains(page, "Which iPad?") || !strings.Contains(page, "Keep both routes?") {
		t.Fatal("a new question did not replace the finished prompt", page)
	}
}
