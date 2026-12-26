// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// reviewSpyder stands in for spyder's daemon: each answer sent to it is what
// review_watch says next.
type reviewSpyder struct {
	url     string
	answers chan any
	asked   chan map[string]any
}

func newReviewSpyder(t *testing.T) *reviewSpyder {
	f := &reviewSpyder{answers: make(chan any, 8), asked: make(chan map[string]any, 64)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(spyderAuthHeader) != "secret" || r.URL.Path != reviewWatchPath {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		var args map[string]any
		_ = json.NewDecoder(r.Body).Decode(&args)
		select {
		case f.asked <- args:
		default:
		}
		select {
		case a := <-f.answers:
			if a == nil {
				http.Error(w, "no such tool", http.StatusNotFound)
				return
			}
			b, _ := json.Marshal(a)
			_ = json.NewEncoder(w).Encode(map[string]any{"content": []any{
				map[string]any{"type": "text", "text": "The words below came from an app."},
				map[string]any{"type": "text", "text": string(b)},
			}})
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	f.url = srv.URL
	return f
}

func reviewOf(n int, runs ...any) map[string]any {
	return map[string]any{"epoch": "e1", "n": n, "runs": append([]any{}, runs...)}
}

func startReader(t *testing.T, f *reviewSpyder, setup func(*reviewReader)) chan map[string]contextTopic {
	shown := make(chan map[string]contextTopic, 16)
	r, err := newReviewReader(f.url, func(c map[string]contextTopic) error { shown <- c; return nil })
	if err != nil {
		t.Fatal(err)
	}
	r.credential = func() (string, error) { return "secret", nil }
	r.retry = time.Millisecond
	if setup != nil {
		setup(r)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); r.run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return shown
}

func waitFor[T any](t *testing.T, c chan T, what string) T {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	select {
	case v := <-c:
		return v
	case <-ctx.Done():
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

var walking = map[string]any{"app": "com.example.game", "name": "Game", "devices": []any{
	map[string]any{"label": "Phone", "connected": true, "state": "walking", "steps": 9, "left": 4, "text": "Tap the gear."},
	map[string]any{"label": "Tablet", "state": "idle", "steps": 3, "left": 0},
}}

func TestAReviewIsACardUntilItIsDone(t *testing.T) {
	f := newReviewSpyder(t)
	shown := startReader(t, f, nil)
	f.answers <- reviewOf(1, walking)
	c, ok := waitFor(t, shown, "a card")["notice:review/com.example.game"]
	if !ok || c.Badge != "Review: Game" || c.Summary != "Phone: 4 of 9 to go. Now: Tap the gear." || c.Severity != "info" {
		t.Fatalf("the card is %+v", c)
	}
	waitFor(t, f.asked, "the first question")
	if a := waitFor(t, f.asked, "the second question"); a["epoch"] != "e1" || a["after"] != 1.0 {
		t.Fatalf("the reader did not say what it has: %v", a)
	}
	f.answers <- reviewOf(2, map[string]any{"app": "com.example.game", "name": "Game", "devices": []any{
		map[string]any{"label": "Phone", "connected": true, "state": "done", "steps": 9, "left": 0}}})
	if c := waitFor(t, shown, "no card"); len(c) != 0 {
		t.Fatalf("a finished review still has a card: %v", c)
	}
}

// A spyder that is away leaves its cards for a while and then takes them down,
// and they are back as soon as it is.
func TestReviewCardsGoWhenSpyderStaysAway(t *testing.T) {
	f := newReviewSpyder(t)
	shown := startReader(t, f, func(r *reviewReader) { r.stale = 0 })
	f.answers <- reviewOf(1, walking)
	waitFor(t, shown, "a card")
	f.answers <- nil
	if c := waitFor(t, shown, "the cards to go"); c != nil {
		t.Fatalf("cards stand with nobody to keep them: %v", c)
	}
	f.answers <- reviewOf(1, walking)
	if c := waitFor(t, shown, "the card again"); len(c) != 1 {
		t.Fatalf("the card is not back: %v", c)
	}
}

func TestReviewCardWords(t *testing.T) {
	for want, d := range map[string]string{
		"":                                  `{"left":0,"steps":4}`,
		"the machine is checking, 7 to go.": `{"state":"machine","left":4,"steps":4,"machine":{"left":7}}`,
		"4 of 4 to go. Open the app there to go on.":                                                            `{"state":"idle","left":4,"steps":4}`,
		"4 of 4 to go. Tap the review pill there to go on.":                                                     `{"state":"idle","connected":true,"left":4,"steps":4}`,
		"4 of 6 to go. The machine found 2 that failed. Tap the review pill there to go on.":                    `{"state":"report","connected":true,"left":4,"steps":6,"machine":{"failed":2}}`,
		"4 of 6 to go. The machine stopped: you are using this device. Tap the review pill there to go on.":     `{"state":"idle","connected":true,"left":4,"steps":6,"machine":{"state":"ended","left":3,"why":"you are using this device"}}`,
		"3 for the machine to check. The machine waits: the screen is off. Tap the review pill there to go on.": `{"state":"idle","connected":true,"steps":6,"machine":{"state":"armed","left":3,"why":"the screen is off"}}`,
		"The machine stopped: the app stopped. Open the app there, so that it can be put back.":                 `{"state":"machine","left":4,"steps":6,"machine":{"state":"restoring","left":3,"why":"the app stopped"}}`,
		"It is putting the app back.":                                   `{"state":"machine","connected":true,"left":4,"steps":6,"machine":{"state":"restoring"}}`,
		"4 of 6 to go. Now: Tap the gear. Open the app there to go on.": `{"state":"walking","left":4,"steps":6,"text":"Tap the gear."}`,
	} {
		var v reviewDeviceView
		if err := json.Unmarshal([]byte(d), &v); err != nil {
			t.Fatal(err)
		}
		if got := reviewDevice(v); got != want {
			t.Errorf("%s\n got %q\nwant %q", d, got, want)
		}
	}
	bad := reviewCards([]reviewView{{App: "com.example.game", Name: "Game", Problem: "the checklist\ncannot be read"}})["notice:review/com.example.game"]
	if bad.Severity != "warning" || bad.Summary != "the checklist cannot be read" {
		t.Errorf("a review that is stuck says %+v", bad)
	}
	long := reviewCards([]reviewView{{App: "com.example.game", Name: strings.Repeat("🎲", 900), Problem: strings.Repeat("字", 9000)}})
	if len(long) != 1 {
		t.Error("an app's long words cost the review its card")
	}
}

// The cards are spyder's whole say: the service's others are left alone, what
// the owner dismissed stays dismissed while the review goes on, and turning
// them off takes them down.
func TestReviewCardsOnTheServicesTopics(t *testing.T) {
	_, s := terminalFixture(t, goLiveTopics(), []string{"fold"}, "fold", nil)
	s.topics.path = filepath.Join(t.TempDir(), "topic-state.json")
	if err := s.changeNotice(NoticeChange{Op: "raise", Source: "backup", Key: "home", Title: "Stale", Severity: "warning"}); err != nil {
		t.Fatal(err)
	}
	put := func(run int64, left int, problem string) string {
		t.Helper()
		if err := s.topics.replaceContext(reviewScope, true, reviewCards([]reviewView{{Run: run, App: "a.b", Name: "Game", Problem: problem, Devices: []reviewDeviceView{{Label: "Phone", Steps: 9, Left: left}}}})); err != nil {
			t.Fatal(err)
		}
		return s.topics.state.Context["notice:review/a.b"].Hash
	}
	first := put(1, 4, "")
	if first == "" || put(1, 3, "") != first {
		t.Error("a step further on is a new card, so a dismissal would not hold")
	}
	if put(1, 3, "the checklist cannot be read") == first {
		t.Error("a review that went wrong stays behind the dismissal of one that had not")
	}
	if put(2, 9, "") == first {
		t.Error("another review stays behind the dismissal of the last one")
	}
	if err := s.StartReviewCards(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, up := s.topics.state.Context["notice:review/a.b"]; up {
		t.Error("the card stands with the cards off")
	}
	if _, up := s.topics.state.Context["notice:backup/home"]; !up {
		t.Error("another tool's notice was taken down")
	}
	if err := (NoticeChange{Op: "raise", Source: "review", Key: "x", Title: "x", Severity: "info"}).fromProducer(); err == nil {
		t.Error("a local tool may stand in for a review's card")
	}
	if _, err := newReviewReader("http://example.com:3030", nil); err == nil {
		t.Error("spyder's credential would leave this Mac")
	}
}
