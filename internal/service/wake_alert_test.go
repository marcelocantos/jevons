// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// An alert wake says one fixed line and an opaque ref through Apple: no
// title, words, topic id or name. It is an alert with mutable-content (so
// iOS runs the extension even for an app swiped away), it has no sound,
// and its ref is the collapse id.
func TestWakeAlertPushCarriesNoContent(t *testing.T) {
	token := strings.Repeat("ab", 32)
	ref := strings.Repeat("0f", 16)
	req, err := apnsRequest(context.Background(), "api.sandbox.push.apple.com", token, wakeMessage{High: true, Ref: ref})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(req.Body)
	want := `{"aps":{"alert":{"body":"Jevons needs you"},"mutable-content":1},"ref":"` + ref + `"}`
	if string(body) != want {
		t.Fatalf("APNs alert body %s, want %s", body, want)
	}
	for k, v := range map[string]string{"apns-topic": "com.canticode.jevons", "apns-push-type": "alert",
		"apns-priority": "10", "apns-collapse-id": ref} {
		if got := req.Header.Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if _, err := apnsRequest(context.Background(), "api.sandbox.push.apple.com", token, wakeMessage{High: true, Ref: "topic:walk"}); err == nil {
		t.Fatal("a ref that is not an opaque digest was sent")
	}
	// A high wake with no ref (Android's, or nothing new to name) stays the
	// background push.
	req, _ = apnsRequest(context.Background(), "api.sandbox.push.apple.com", token, wakeMessage{High: true})
	if b, _ := io.ReadAll(req.Body); string(b) != `{"aps":{"content-available":1}}` || req.Header.Get("apns-push-type") != "background" {
		t.Fatalf("no-ref wake %s %s", b, req.Header.Get("apns-push-type"))
	}
}

// The gateway follows the environment the build says it is signed for, and
// the configured default only for a row that does not say.
func TestAPNsHostFollowsTheBuild(t *testing.T) {
	const sandbox, production = "api.sandbox.push.apple.com", "api.push.apple.com"
	for _, c := range []struct {
		env        string
		configured bool
		want       string
	}{
		{"development", false, sandbox},
		{"development", true, sandbox},
		{"production", false, production},
		{"production", true, production},
		{"", false, sandbox},
		{"", true, production},
	} {
		if got := apnsHost(c.env, c.configured); got != c.want {
			t.Errorf("env %q configured production=%t: %s, want %s", c.env, c.configured, got, c.want)
		}
	}
}

func TestWakeAddressEnv(t *testing.T) {
	token := strings.Repeat("ab", 32)
	for _, c := range []struct {
		a    wakeAddress
		want bool
	}{
		{wakeAddress{"ios", token, "development"}, true},
		{wakeAddress{"ios", token, "production"}, true},
		{wakeAddress{"ios", token, "staging"}, false},
		{wakeAddress{"android", testFCM, "production"}, false},
	} {
		if got := c.a.valid(); got != c.want {
			t.Errorf("%+v valid=%t, want %t", c.a.Env, got, c.want)
		}
	}
	// An address from before Env keeps its name, so a restart does not take
	// it for a new one; one that says its environment is a new address.
	old := wakeAddress{"ios", token, ""}
	if old.digest() != digest("ios\n"+token) {
		t.Fatal("an address without Env changed its name")
	}
	if (wakeAddress{"ios", token, "development"}).digest() == old.digest() {
		t.Fatal("an address with Env has the old name")
	}
}

// A high wake is about the newest alert that is new or changed.
func TestWakeLeadIsTheNewestChange(t *testing.T) {
	b := &wakeBook{}
	a := wakeAddress{"ios", strings.Repeat("ab", 32), "development"}
	now := time.Unix(1_800_000_000, 0)
	b.decide("d", a, map[string]string{"topic:old": "h1@5"}, false, now)
	if got := b.lead("d", map[string]string{"topic:old": "h1@5"}); got != "" {
		t.Fatalf("lead with nothing new = %q", got)
	}
	got := b.lead("d", map[string]string{"topic:old": "h1@5", "topic:a": "h@9", "topic:b": "h@12", "notice:x": "@3"})
	if got != "topic:b" {
		t.Fatalf("lead = %q, want the most recently raised", got)
	}
	if got := b.lead("d", map[string]string{"topic:old": "h2@5"}); got != "topic:old" {
		t.Fatalf("a changed ask is not the lead: %q", got)
	}
	if got := b.lead("d", map[string]string{"topic:z": "h@7", "topic:y": "h@7"}); got != "topic:y" {
		t.Fatalf("ties = %q, want the smallest id", got)
	}
	r1, r2 := b.ref("d", "topic:b"), b.ref("d", "topic:b")
	if r1 == "" || r1 != r2 || !wakeRefPattern.MatchString(r1) || r1 == b.ref("e", "topic:b") || r1 == b.ref("d", "topic:a") {
		t.Fatalf("refs %q %q are not stable per device and topic", r1, r2)
	}
}

// The whole path on the service: a new ask on a paired iPad's chat makes an
// alert wake whose ref the pad's token can read back as the topic's row and
// the bundle's topicpush source; nobody else can, and the ref says nothing.
func TestWakeAlertRoundTrip(t *testing.T) {
	s := recognitionServer(t)
	// The topic watcher projects the topic feed into every chat device's
	// master when devices.json changes, which would replace the rows written
	// here. Stop it (and the other start-up watchers on its context) first.
	s.stopTopics()
	s.watchers.Wait()
	s.wake.path = filepath.Join(t.TempDir(), "wake-state.json")
	dev := Device{ID: "ipad", Name: "iPad", Chat: true}
	if err := s.registry.access(true, func(d *devices) error {
		d.Paired[digest("pad-token")] = dev
		d.Paired[digest("other-token")] = Device{ID: "other", Chat: true}
		d.Paired[digest("plain-token")] = Device{ID: "plain"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	address := wakeAddress{"ios", strings.Repeat("ab", 32), "development"}
	if err := save((&personal{service: s, dev: dev}).path(), settings{Push: address, PushAt: 1}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var sent []wakeMessage
	s.wake.senders = map[string]wakeSender{"ios": func(_ context.Context, a wakeAddress, m wakeMessage) error {
		mu.Lock()
		defer mu.Unlock()
		if a != address {
			t.Errorf("sent to %+v", a)
		}
		sent = append(sent, m)
		return nil
	}}
	chat, err := s.openChatMaster(dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := chat.db.Exec("DELETE FROM topic"); err != nil {
		t.Fatal(err)
	}
	chat.close()
	now := time.Now()
	s.checkWakes(context.Background(), now) // first sighting: nothing sent
	chat, err = s.openChatMaster(dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	err = chat.db.Exec(`INSERT INTO topic (id, ord, badge, title, state, summary, ask, ask_hash, options, detail,
		answered_hash, snoozed_until, icon, links, asks, thread, repo, push_key, needs, fallback, secret,
		ephemeral, severity, raised_at)
		VALUES ('walk-the-dog', 0, 'Dog', 'Walk the dog', 'waiting_on_owner', 'A summary', 'Now or later?', 'h1',
		'[{"label":"Now","send":"now"},{"label":"Later","send":"later"}]', '', '', 0, '', '', '', '', '', '', '', '', '', 0, '', 3)`)
	chat.close()
	if err != nil {
		t.Fatal(err)
	}
	s.checkWakes(context.Background(), now.Add(wakeSpacing))
	mu.Lock()
	got := append([]wakeMessage(nil), sent...)
	mu.Unlock()
	if len(got) != 1 || !got[0].High || !wakeRefPattern.MatchString(got[0].Ref) {
		t.Fatalf("sent %+v, want one high alert wake with a ref", got)
	}
	ref := got[0].Ref
	if strings.Contains(ref, "walk") || strings.Contains(ref, "dog") {
		t.Fatalf("the ref %q names the topic", ref)
	}
	otherChat, err := s.openChatMaster("other")
	if err != nil {
		t.Fatal(err)
	}
	otherChat.close()
	fetch := func(token, ref string) (int, []byte) {
		r := httptest.NewRequest(http.MethodGet, "/v1/pad/alert?ref="+ref, nil)
		r.Header.Set(tokenHeader, token)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w.Code, w.Body.Bytes()
	}
	code, body := fetch("pad-token", ref)
	if code != http.StatusOK {
		t.Fatalf("alert fetch %d %s", code, body)
	}
	var reply struct {
		Row    map[string]any
		Module string
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		t.Fatal(err)
	}
	options, _ := reply.Row["options"].([]any)
	if reply.Row["id"] != "walk-the-dog" || reply.Row["title"] != "Walk the dog" || reply.Row["ask"] != "Now or later?" ||
		reply.Row["badge"] != "Dog" || len(options) != 2 {
		t.Fatalf("row %+v", reply.Row)
	}
	if !strings.Contains(reply.Module, "function M.alert(") {
		t.Fatal("the reply does not carry the bundle's topicpush with its alert function")
	}
	for _, c := range []struct {
		token, ref string
		want       int
	}{
		{"", ref, http.StatusUnauthorized},
		{"wrong", ref, http.StatusUnauthorized},
		{"other-token", ref, http.StatusNotFound}, // another device's ref names nothing of its own
		{"plain-token", ref, http.StatusForbidden},
		{"pad-token", strings.Repeat("0", 32), http.StatusNotFound},
		{"pad-token", "walk-the-dog", http.StatusBadRequest},
	} {
		if code, _ := fetch(c.token, c.ref); code != c.want {
			t.Errorf("token %q ref %q: %d, want %d", c.token, c.ref, code, c.want)
		}
	}
	// The key survives a restart, so a wake sent before it still reads.
	s.wake.save()
	again := &wakeBook{path: s.wake.path}
	again.load()
	if again.ref(dev.ID, "walk-the-dog") != ref {
		t.Fatal("the ref key did not survive a restart")
	}
}
