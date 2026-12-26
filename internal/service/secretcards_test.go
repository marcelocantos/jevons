// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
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

// secretMarker is the synthetic value typed into the card. It must reach the
// fake T3's respond and nowhere else.
const secretMarker = "SYNTHETIC-pass-7f3a9c21"

// fakeSecretT3 answers t3_secret_request as t3code c79874702d does
// (toolkits/secretRequest/handlers.ts), through the argument contract.
type fakeSecretT3 struct {
	t        *testing.T
	mu       sync.Mutex
	status   map[string]string
	answered map[string]map[string]string // item -> values T3 received
	// echo makes respond refuse with a message that repeats what it was
	// sent: a T3 regression the service must not pass on.
	echo bool
	// With hold set, respond says it has arrived and then waits for hold.
	arrived, hold chan struct{}
}

func (f *fakeSecretT3) serve(w http.ResponseWriter, r *http.Request) {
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
	if r.Header.Get("Authorization") != "Bearer synthetic" || json.NewDecoder(r.Body).Decode(&raw) != nil {
		w.WriteHeader(401)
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
	args := raw.Params.Arguments
	if refuseT3Arguments(f.t, w, raw.Params.Name, args, nil) {
		return
	}
	if raw.Params.Name != conversation.SecretTool || args["threadId"] != "scratch" {
		w.WriteHeader(404)
		return
	}
	if args["action"] == "respond" && f.hold != nil {
		f.arrived <- struct{}{}
		<-f.hold
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	refuse := func(msg string) {
		sendJSON(w, record{"result": record{"isError": true, "content": []record{{"type": "text", "text": encoded(record{"code": "invalid_request", "message": msg})}}}})
	}
	var result record
	item, _ := args["turnItemId"].(string)
	switch args["action"] {
	case "list":
		reqs := []record{}
		for _, id := range []string{"card-1", "card-2"} {
			if f.status[id] == "pending" {
				reqs = append(reqs, record{"turnItemId": id, "label": "Wi-Fi"})
			}
		}
		result = record{"requests": reqs}
	case "read":
		if f.status[item] == "" {
			refuse("No secret request has that turnItemId in this thread.")
			return
		}
		result = record{"turnItemId": item, "label": "Home Wi-Fi", "reason": "To put the inverters on the network.", "delivery": "secretRef",
			"status": f.status[item], "fields": []record{
				{"name": "ssid", "label": "Network name", "secret": false},
				{"name": "passphrase", "label": "Passphrase", "secret": true},
			}}
	case "respond":
		answer, _ := args["answer"].(map[string]any)
		if f.status[item] != "pending" {
			refuse("This secret request is no longer pending: " + f.status[item] + ".")
			return
		}
		if f.echo {
			refuse(fmt.Sprintf("Refused %v", answer))
			return
		}
		if answer["type"] == "decline" {
			f.status[item] = "declined"
			result = record{"status": "declined"}
			break
		}
		values := map[string]string{}
		for k, v := range answer["values"].(map[string]any) {
			values[k] = v.(string)
		}
		f.answered[item] = values
		f.status[item] = "saved"
		result = record{"status": "saved"}
	default:
		w.WriteHeader(400)
		return
	}
	sendJSON(w, record{"result": record{"content": []record{{"type": "text", "text": encoded(result)}}}})
}

type secretWorld struct {
	t      *testing.T
	t3     *fakeSecretT3
	server *Server
	http   *httptest.Server
	home   string
	token  string
	l      *session
	logged *syncBuffer
}

func newSecretWorld(t *testing.T, scopes []string) *secretWorld {
	w := &secretWorld{t: t, t3: &fakeSecretT3{t: t, status: map[string]string{"card-1": "pending"}, answered: map[string]map[string]string{}}, logged: &syncBuffer{}}
	log.SetOutput(w.logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	backend := httptest.NewServer(http.HandlerFunc(w.t3.serve))
	t.Cleanup(backend.Close)
	w.home = t.TempDir()
	if err := os.Chmod(w.home, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Thread: "scratch", Connection: conversation.Credential{Origin: backend.URL, EnvironmentID: "lab", AccessToken: "synthetic", Scopes: scopes, ExpiresAt: time.Now().Add(time.Hour)}}
	if err := save(filepath.Join(w.home, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	var err error
	if w.server, err = Open(w.home); err != nil {
		t.Fatal(err)
	}
	w.http = httptest.NewServer(w.server)
	t.Cleanup(func() { w.http.Close(); w.server.Close() })
	reg := Registry{Root: w.home}
	code, err := reg.Issue()
	if err != nil {
		t.Fatal(err)
	}
	c := client{t: t, url: w.http.URL}
	var paired struct {
		Token  string
		Device Device
	}
	if json.Unmarshal(c.call("POST", "pad/pair", []byte(encoded(record{"code": code, "name": "Fold"})), 200), &paired) != nil {
		t.Fatal("pairing")
	}
	if err := reg.Set(paired.Device.ID, "on"); err != nil {
		t.Fatal(err)
	}
	paired.Device.Chat = true
	w.token = paired.Token
	if w.l, err = w.server.sessionFor(paired.Device, false); err != nil {
		t.Fatal(err)
	}
	return w
}

// poll is one turn of watchSecrets.
func (w *secretWorld) poll() {
	if w.server.secrets.poll(context.Background(), w.server.newT3Client(), "scratch", "Scratch thread") {
		w.server.shareSecretCards()
	}
}

// answer posts as a native host does, and returns the status and body.
func (w *secretWorld) answer(body string, native bool) (int, string) {
	req, _ := http.NewRequest("POST", w.http.URL+"/v1/secrets/answer", strings.NewReader(body))
	req.Header.Set(tokenHeader, w.token)
	req.Header.Set("Content-Type", "application/json")
	if native {
		req.Header.Set(clientHeader, "android")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	// The rows follow on their own goroutine after an answer.
	w.server.shareSecretCards()
	return res.StatusCode, string(b)
}

func (w *secretWorld) row(item string) record {
	w.l.mu.Lock()
	defer w.l.mu.Unlock()
	for r := range w.l.chat.db.Rows("SELECT thread_id, thread_title, label, reason, delivery, fields, status FROM secret_card WHERE item_id = ?", item) {
		if r.Err() != nil {
			w.t.Fatal(r.Err())
		}
		return record{"thread": r.Text(0), "title": r.Text(1), "label": r.Text(2), "reason": r.Text(3), "delivery": r.Text(4), "fields": r.Text(5), "status": r.Text(6)}
	}
	return nil
}

// everything is every place the value must never be: every row of the
// device's chat and device databases, the service log, every file under
// the service's home, and the transcript and spoken brief the session
// projects (what speech is made from).
func (w *secretWorld) everything() map[string]string {
	out := map[string]string{"log": w.logged.String()}
	w.l.mu.Lock()
	for name, p := range map[string]*link{"chat": w.l.chat, "device": w.l.device} {
		var tables []string
		for r := range p.db.Rows("SELECT name FROM sqlite_master WHERE type = 'table'") {
			tables = append(tables, r.Text(0))
		}
		var dump strings.Builder
		for _, table := range tables {
			for r := range p.db.Rows("SELECT * FROM " + table) {
				for i := range r.ColumnCount() {
					fmt.Fprintf(&dump, "%v|", r.Value(i))
				}
			}
		}
		out["rows:"+name] = dump.String()
	}
	out["transcript"] = encoded(w.l.messages) + encoded(w.l.briefRows)
	if b := w.l.brief.Load(); b != nil {
		out["spoken brief"] = fmt.Sprintf("%+v", *b)
	}
	w.l.mu.Unlock()
	_ = filepath.WalkDir(w.home, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := os.ReadFile(path)
			out["file:"+filepath.Base(path)] = string(b)
		}
		return nil
	})
	return out
}

// leaks names every place the marker reached.
func (w *secretWorld) leaks() []string {
	var found []string
	for place, text := range w.everything() {
		if strings.Contains(text, secretMarker) {
			found = append(found, place)
		}
	}
	return found
}

// A card raised in the conversation becomes a metadata-only row; the
// owner's values go from the host's POST to T3's respond and nowhere else;
// the row then says saved, and the card is gone from the pad.
func TestSecretCardValueReachesOnlyT3(t *testing.T) {
	w := newSecretWorld(t, []string{"orchestration:read", "orchestration:operate", conversation.SecretsAnswerScope})
	w.poll()
	row := w.row("card-1")
	if row == nil || row["status"] != "pending" || row["label"] != "Home Wi-Fi" || row["thread"] != "scratch" || row["title"] != "Scratch thread" ||
		!strings.Contains(row["fields"].(string), `"secret":true`) || !strings.Contains(row["fields"].(string), `"name":"ssid"`) {
		t.Fatalf("card row %v", row)
	}
	// What a web page could send is refused before it is read.
	body := encoded(record{"thread_id": "scratch", "item_id": "card-1", "values": record{"ssid": "Lab Home", "passphrase": secretMarker}})
	if code, _ := w.answer(body, false); code != 403 {
		t.Fatalf("a non-native answer: %d", code)
	}
	// Every field, and only the card's fields.
	if code, got := w.answer(encoded(record{"thread_id": "scratch", "item_id": "card-1", "values": record{"passphrase": secretMarker}}), true); code != 400 || strings.Contains(got, secretMarker) {
		t.Fatalf("a missing field: %d %s", code, got)
	}
	if code, _ := w.answer(encoded(record{"thread_id": "scratch", "item_id": "card-1", "values": record{"ssid": "x", "passphrase": secretMarker}, "extra": secretMarker}), true); code != 400 {
		t.Fatalf("an unknown key: %d", code)
	}
	if code, _ := w.answer(encoded(record{"thread_id": "scratch", "item_id": "card-1", "decline": true, "values": record{"ssid": "x", "passphrase": secretMarker}}), true); code != 400 {
		t.Fatalf("a decline with values: %d", code)
	}
	code, got := w.answer(body, true)
	if code != 200 || got != "{\"status\":\"saved\"}\n" {
		t.Fatalf("answer: %d %q", code, got)
	}
	if w.t3.answered["card-1"]["passphrase"] != secretMarker || w.t3.answered["card-1"]["ssid"] != "Lab Home" {
		t.Fatalf("T3 got %v", w.t3.answered["card-1"])
	}
	if row := w.row("card-1"); row["status"] != "saved" {
		t.Fatalf("after the answer the row says %v", row["status"])
	}
	// A second answer is told the card has gone, and sends nothing.
	if code, _ := w.answer(body, true); code != 410 {
		t.Fatalf("answered twice: %d", code)
	}
	if leaks := w.leaks(); len(leaks) > 0 {
		t.Fatalf("the value reached %v", leaks)
	}
	if !strings.Contains(w.logged.String(), "card-1 in scratch: saved from the pad") {
		t.Fatalf("the answer was not logged by id: %s", w.logged.String())
	}
}

// A card answered or ended in T3 itself clears on the pad: the poll reads
// its status. One T3 no longer has at all is cancelled.
func TestSecretCardClearsWhenT3Settles(t *testing.T) {
	w := newSecretWorld(t, []string{conversation.SecretsAnswerScope})
	w.t3.status["card-2"] = "pending"
	w.poll()
	if w.row("card-1")["status"] != "pending" || w.row("card-2")["status"] != "pending" {
		t.Fatal("both cards pending")
	}
	w.t3.mu.Lock()
	w.t3.status["card-1"] = "declined"
	delete(w.t3.status, "card-2")
	w.t3.mu.Unlock()
	w.poll()
	if s := w.row("card-1")["status"]; s != "declined" {
		t.Fatalf("declined in T3, row says %v", s)
	}
	if s := w.row("card-2")["status"]; s != "cancelled" {
		t.Fatalf("gone from T3, row says %v", s)
	}
	// A decline from the pad, for a card T3 has since closed, says so.
	if code, _ := w.answer(encoded(record{"thread_id": "scratch", "item_id": "card-1", "decline": true}), true); code != 410 {
		t.Fatalf("a decline of a closed card: %d", code)
	}
}

// A decline goes to T3 as a decline and clears the card.
func TestSecretCardDecline(t *testing.T) {
	w := newSecretWorld(t, []string{conversation.SecretsAnswerScope})
	w.poll()
	if code, got := w.answer(encoded(record{"thread_id": "scratch", "item_id": "card-1", "decline": true}), true); code != 200 || !strings.Contains(got, "declined") {
		t.Fatalf("decline: %d %s", code, got)
	}
	if w.t3.status["card-1"] != "declined" || w.row("card-1")["status"] != "declined" {
		t.Fatal("not declined")
	}
}

// Two answers to one card at once, as from two pads: only the first reaches
// T3.
func TestSecretCardTakesOneAnswerAtATime(t *testing.T) {
	w := newSecretWorld(t, []string{conversation.SecretsAnswerScope})
	w.poll()
	w.t3.arrived, w.t3.hold = make(chan struct{}, 2), make(chan struct{})
	body := encoded(record{"thread_id": "scratch", "item_id": "card-1", "decline": true})
	type reply struct {
		code int
		body string
	}
	send := func() chan reply {
		done := make(chan reply, 1)
		go func() {
			code, got := w.answer(body, true)
			done <- reply{code, got}
		}()
		return done
	}
	first := send()
	<-w.t3.arrived
	second := send()
	select {
	case r := <-second:
		if r.code != 409 {
			t.Errorf("the second answer: %d %s", r.code, r.body)
		}
	case <-w.t3.arrived:
		t.Error("the second answer reached T3")
	case <-time.After(patience):
		// Without the book's lock it queues behind the first, in the client.
		t.Error("the second answer was not turned away")
	}
	close(w.t3.hold)
	if r := <-first; r.code != 200 {
		t.Fatalf("the first answer: %d %s", r.code, r.body)
	}
}

// countingAsker counts the answers that reach T3.
type countingAsker struct {
	secretAsker
	answers atomic.Int32
}

func (a *countingAsker) AnswerSecret(context.Context, string, string, map[string]string) (string, error) {
	a.answers.Add(1)
	return "declined", nil
}

// An answer still being checked when another settles the card does not then
// reach T3. Block inside validation so the decline wins that exact race.
func TestSecretCardSettledWhileAnotherAnswerIsChecked(t *testing.T) {
	b := newSecretBook()
	b.adopt(secretCard{Thread: "scratch", Card: conversation.SecretCard{
		TurnItemID: "card-1", Status: "pending", Fields: []conversation.SecretField{{Name: "value"}}}})
	checking, release := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	b.validate = func(fields []conversation.SecretField, values map[string]string) bool {
		close(checking)
		select {
		case <-release:
			return validSecretValues(fields, values)
		case <-ctx.Done():
			return false
		}
	}
	t3 := &countingAsker{}
	checked := make(chan int, 1)
	go func() {
		_, code, _ := b.answer(ctx, t3, "scratch", "card-1", map[string]string{"value": "x"})
		checked <- code
	}()
	select {
	case <-checking:
	case <-ctx.Done():
		t.Fatal("the first answer did not reach validation")
	}
	declined := make(chan int, 1)
	go func() {
		_, code, _ := b.answer(ctx, t3, "scratch", "card-1", nil)
		declined <- code
	}()
	select {
	case code := <-declined:
		if code != 200 {
			t.Fatalf("decline during validation returned %d", code)
		}
	case <-ctx.Done():
		t.Fatal("the decline could not settle the card during validation")
	}
	close(release)
	select {
	case code := <-checked:
		if code != 410 {
			t.Errorf("answer after settlement returned %d, want 410", code)
		}
	case <-ctx.Done():
		t.Fatal("the checked answer never returned")
	}
	if n := t3.answers.Load(); n != 1 {
		t.Errorf("%d answers reached T3, want only the decline", n)
	}
}

// A refusal from T3 that repeats what it was sent reaches neither the log
// nor the owner.
func TestSecretCardRefusalNeverRepeatsTheValue(t *testing.T) {
	w := newSecretWorld(t, []string{conversation.SecretsAnswerScope})
	w.poll()
	w.t3.echo = true
	code, got := w.answer(encoded(record{"thread_id": "scratch", "item_id": "card-1", "values": record{"ssid": "Lab Home", "passphrase": secretMarker}}), true)
	if code != 502 || strings.Contains(got, secretMarker) {
		t.Fatalf("refused: %d %s", code, got)
	}
	if leaks := w.leaks(); len(leaks) > 0 {
		t.Fatalf("the value reached %v", leaks)
	}
	if w.row("card-1")["status"] != "pending" {
		t.Fatal("a refused answer closed the card")
	}
}

// Without secrets:answer the service never asks T3 and has no answer route.
func TestSecretCardsOffWithoutTheGrant(t *testing.T) {
	w := newSecretWorld(t, []string{"orchestration:read", "orchestration:operate"})
	if w.server.secrets != nil {
		t.Fatal("secret prompts on without the grant")
	}
	if code, _ := w.answer(encoded(record{"thread_id": "scratch", "item_id": "card-1", "decline": true}), true); code != 404 {
		t.Fatalf("answer without the grant: %d", code)
	}
	if !strings.Contains(w.logged.String(), "secret prompts: off") {
		t.Fatal("the service did not say why the feature is off")
	}
}

// A pending row written before a restart is settled by the next poll, not
// left on the pad.
func TestSecretCardRowFromBeforeARestartSettles(t *testing.T) {
	w := newSecretWorld(t, []string{conversation.SecretsAnswerScope})
	w.l.mu.Lock()
	if err := w.l.chat.db.Exec(`INSERT INTO secret_card (thread_id, item_id, thread_title, label, reason, url, delivery, fields, status, at)
		VALUES ('scratch', 'card-old', 'Scratch', 'Old', 'Old', '', 'secretRef', '[]', 'pending', 1)`); err != nil {
		t.Fatal(err)
	}
	// A restart has no in-memory version bump from the previous process.
	w.server.secrets = newSecretBook()
	w.l.secrets, w.l.secretsWritten = w.server.secrets, 0
	if err := w.l.writeSecretCards(); err != nil {
		t.Fatal(err)
	}
	w.l.mu.Unlock()
	w.poll()
	if s := w.row("card-old")["status"]; s != "cancelled" {
		t.Fatalf("a stale pending row says %v", s)
	}
}

func TestSecretTopicSnoozeAndResolutionElsewhere(t *testing.T) {
	w := newSecretWorld(t, []string{conversation.SecretsAnswerScope})
	w.poll()
	const q = "SELECT count(*) FROM topic t JOIN secret_card c ON c.topic_id=t.id WHERE t.ephemeral=1 AND t.action='private' AND t.purpose='entry'"
	var id string
	func() {
		w.l.mu.Lock()
		defer w.l.mu.Unlock()
		if got := w.l.chat.scalar(t, q); got != "1" {
			t.Fatalf("pending topics: %s", got)
		}
		id = w.l.chat.scalar(t, "SELECT topic_id FROM secret_card WHERE status='pending'")
		if err := w.l.snoozeTopic(id, "1h", time.Now().UnixMilli(), w.l.known[id]); err != nil {
			t.Fatal(err)
		}
		if err := w.l.projectTopics(); err != nil {
			t.Fatal(err)
		}
		if got := w.l.chat.scalar(t, q+" AND t.snoozed_until>0 AND c.status='pending'"); got != "1" {
			t.Fatal("snooze closed the request or lost its topic")
		}
	}()
	w.t3.mu.Lock()
	w.t3.status["card-1"] = "saved"
	w.t3.mu.Unlock()
	w.poll()
	w.l.mu.Lock()
	defer w.l.mu.Unlock()
	if got := w.l.chat.scalar(t, "SELECT count(*) FROM topic WHERE action='private'"); got != "0" {
		t.Fatal("a private topic outlived the request")
	}
	w.l.feed.mu.Lock()
	defer w.l.feed.mu.Unlock()
	if w.l.feed.state.Snoozes[id].Until != 0 {
		t.Fatal("a later request can inherit a snooze")
	}
}

// T3 stops waiting (ten minutes by default, an hour at most) before the
// shortest snooze ends. The owner is told, once, until they dismiss it.
func TestSecretRequestThatEndsUnansweredSaysSo(t *testing.T) {
	const ended = "SELECT count(*) FROM topic WHERE id LIKE 'context:private/ended/%' AND snoozed_until=0"
	w := newSecretWorld(t, []string{conversation.SecretsAnswerScope})
	w.poll()
	locked := func(f func()) {
		w.l.mu.Lock()
		defer w.l.mu.Unlock()
		f()
	}
	count := func(want, when string) {
		t.Helper()
		locked(func() {
			if got := w.l.chat.scalar(t, ended); got != want {
				t.Fatalf("%s: %s ended topics, want %s", when, got, want)
			}
		})
	}
	locked(func() {
		id := w.l.chat.scalar(t, "SELECT topic_id FROM secret_card WHERE status='pending'")
		if err := w.l.snoozeTopic(id, "1h", time.Now().UnixMilli(), w.l.known[id]); err != nil {
			t.Fatal(err)
		}
	})
	w.t3.mu.Lock()
	w.t3.status["card-1"] = "cancelled"
	w.t3.mu.Unlock()
	w.poll()
	count("1", "a snoozed request timed out")
	locked(func() {
		for r := range w.l.chat.db.Rows("SELECT title||badge||summary FROM topic WHERE id LIKE 'context:private/ended/%'") {
			if strings.Contains(r.Text(0), "inverters") || strings.Contains(r.Text(0), "Home Wi-Fi") {
				t.Fatal("the topic repeats the agent's words as Jevons's own")
			}
		}
	})

	// A restart loses neither the notice nor the owner's dismissal.
	restart := func() {
		w.server.secrets = newSecretBook()
		w.l.secrets, w.l.secretsWritten = w.server.secrets, 0
		w.poll()
		w.server.shareSecretCards()
	}
	restart()
	count("1", "after a restart")
	locked(func() {
		id := w.l.chat.scalar(t, "SELECT id FROM topic WHERE id LIKE 'context:private/ended/%'")
		if err := w.l.snoozeTopic(id, "dismiss", time.Now().UnixMilli(), w.l.known[id]); err != nil {
			t.Fatal(err)
		}
		if err := w.l.projectTopics(); err != nil {
			t.Fatal(err)
		}
	})
	count("0", "dismissed")
	restart()
	count("0", "dismissed, then a restart")
}

func TestSecretRequestAnsweredElsewhereIsNotCalledEnded(t *testing.T) {
	for _, status := range []string{"saved", "declined"} {
		w := newSecretWorld(t, []string{conversation.SecretsAnswerScope})
		w.poll()
		w.t3.mu.Lock()
		w.t3.status["card-1"] = status
		w.t3.mu.Unlock()
		// The pad answers before the next poll has seen it.
		if code, _ := w.answer(encoded(record{"thread_id": "scratch", "item_id": "card-1", "decline": true}), true); code != 410 {
			t.Fatalf("answered after T3 Code: %d", code)
		}
		w.poll()
		if got := w.row("card-1")["status"]; got != status {
			t.Fatalf("answered in T3 Code: the row says %v, want %s", got, status)
		}
		w.l.mu.Lock()
		if got := w.l.chat.scalar(t, "SELECT count(*) FROM topic WHERE id LIKE 'context:private/%'"); got != "0" {
			t.Errorf("%s in T3 Code left %s topics", status, got)
		}
		w.l.mu.Unlock()
	}
}

// A pad away for days still has the row pending. What it was is long over.
func TestSecretRequestFromDaysAgoRaisesNothing(t *testing.T) {
	w := newSecretWorld(t, []string{conversation.SecretsAnswerScope})
	w.t3.mu.Lock()
	w.t3.status["card-1"] = "cancelled"
	w.t3.mu.Unlock()
	w.l.mu.Lock()
	if err := w.l.chat.db.Exec(`INSERT INTO secret_card (thread_id, item_id, thread_title, label, reason, url, delivery, fields, status, at)
		VALUES ('scratch', 'card-1', 'Scratch', 'Old', 'Old', '', 'secretRef', '[]', 'pending', 1)`); err != nil {
		t.Fatal(err)
	}
	w.l.mu.Unlock()
	w.server.shareSecretCards()
	w.poll()
	w.server.shareSecretCards()
	w.l.mu.Lock()
	defer w.l.mu.Unlock()
	if got := w.l.chat.scalar(t, "SELECT count(*) FROM topic WHERE id LIKE 'context:private/%'"); got != "0" {
		t.Fatalf("%s topics for a request from days ago", got)
	}
}
