// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const playRequestDDL = `CREATE TABLE play_request (
  pk INTEGER PRIMARY KEY,
  id TEXT NOT NULL UNIQUE,
  game TEXT NOT NULL,
  at INTEGER NOT NULL
);`

type playPad struct {
	l        *session
	s        *Server
	mu       *sync.Mutex
	launched *[]string
}

// playFixture is a service whose spyder offers games, with Play on for the
// devices in allowed (pairing → spyder device). launch fails with fail.
func playFixture(t *testing.T, games []playGame, allowed map[string]string, device string, fail error) *playPad {
	t.Helper()
	home := t.TempDir()
	path := filepath.Join(home, "topics.json")
	if err := save(path, record{"topics": []record{}}); err != nil {
		t.Fatal(err)
	}
	s := &Server{config: Config{Topics: path, PlayDevices: allowed}, registry: Registry{Root: home}, sessions: map[string]*session{}}
	var mu sync.Mutex
	var launched []string
	catalog := games
	s.play = newPlayBook(func(id string) string { return allowed[id] }, func(context.Context) ([]playGame, error) {
		mu.Lock()
		defer mu.Unlock()
		if catalog == nil {
			return nil, errors.New("Spyder isn't answering on the Mac, so the games can't be listed. Start it there (svc start spyder).")
		}
		return catalog, nil
	}, func(_ context.Context, target, game string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		launched = append(launched, target+"/"+game)
		return "com.spyder.player any", fail
	})
	s.play.wake = s.wakePlay
	s.play.share = s.sharePlay
	l := &session{
		user:   &personal{service: s, dev: Device{ID: device, Chat: true}},
		chat:   clientLink(t, chatDDL, true),
		device: clientLink(t, deviceDDL+"\n"+playRequestDDL, false),
	}
	l.feed = &topicFeed{server: s}
	s.topics = l.feed
	s.sessions[device] = l
	s.play.refresh(context.Background())
	s.sharePlay()
	// The launches run on the book's own goroutines, which write into the
	// session's databases: stopped and waited for before the links close
	// (background). Registered last, so it runs first.
	first := s.play
	t.Cleanup(func() {
		first.stop()
		s.play.stop()
	})
	return &playPad{l: l, s: s, mu: &mu, launched: &launched}
}

func (p *playPad) ask(t *testing.T, id, game string, at time.Time, now time.Time) {
	t.Helper()
	p.l.device.write(t, "INSERT INTO play_request (id, game, at) VALUES (?, ?, ?)", id, game, at.UnixMilli())
	p.l.mu.Lock()
	err := p.l.takePlayRequests(now)
	p.l.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
}

// answer waits for the Mac's last word on the request, as the pad reads it.
func (p *playPad) answer(t *testing.T, id string) string {
	t.Helper()
	deadline := time.Now().Add(patience)
	for {
		p.l.mu.Lock()
		var got string
		for r := range p.l.chat.db.Rows("SELECT state || ':' || problem FROM play_launch WHERE request = ?", id) {
			got = r.Text(0)
		}
		p.l.mu.Unlock()
		if (got != "" && !strings.HasPrefix(got, "starting")) || time.Now().After(deadline) {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (p *playPad) starts() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), *p.launched...)
}

// An allowed pad is shown spyder's games with their orientation, and a tap
// starts the game on the spyder device its pairing names, once.
func TestPlayStartsTheGameOnTheDeviceThatAsked(t *testing.T) {
	pad := playFixture(t, []playGame{{Name: "kitebuggy", Orientation: "landscape"}, {Name: "gameb"}}, map[string]string{"fold": "Fold"}, "fold", nil)
	if got := strings.Join(pad.l.chat.column(t, "SELECT name || '=' || orientation FROM play_game ORDER BY name"), ","); got != "gameb=,kitebuggy=landscape" {
		t.Fatalf("games shown: %s", got)
	}
	if got := pad.l.chat.scalar(t, "SELECT problem FROM play_status WHERE pk = 1"); got != "" {
		t.Fatalf("status %q", got)
	}
	now := time.Now()
	pad.ask(t, "r1", "kitebuggy", now, now)
	if got := pad.answer(t, "r1"); got != "playing:" {
		t.Fatalf("answer %q", got)
	}
	if got := pad.starts(); len(got) != 1 || got[0] != "Fold/kitebuggy" {
		t.Fatalf("started %q", got)
	}
	// A sync with nothing new starts nothing, and the answer stands.
	pad.l.mu.Lock()
	if err := pad.l.takePlayRequests(time.Now()); err != nil {
		t.Fatal(err)
	}
	pad.l.mu.Unlock()
	if got := pad.starts(); len(got) != 1 {
		t.Fatalf("a request was acted on twice: %q", got)
	}
	// The pad drops its old requests; their answers go with them.
	pad.l.device.write(t, "DELETE FROM play_request")
	pad.l.mu.Lock()
	err := pad.l.takePlayRequests(time.Now())
	pad.l.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if got := pad.l.chat.column(t, "SELECT request FROM play_launch"); len(got) != 0 {
		t.Fatalf("answers kept: %v", got)
	}
}

// Nothing is started for a game spyder does not offer now, for a stale
// tap, or for a device Play is off for; each says why.
func TestPlayRefusesWhatItCannotStart(t *testing.T) {
	pad := playFixture(t, []playGame{{Name: "kitebuggy"}}, map[string]string{"fold": "Fold"}, "fold", nil)
	now := time.Now()
	pad.ask(t, "gone", "gamea", now, now)
	if got := pad.answer(t, "gone"); !strings.HasPrefix(got, "failed:gamea isn't running on the Mac now") {
		t.Errorf("unknown game: %q", got)
	}
	pad.ask(t, "old", "kitebuggy", now.Add(-2*time.Minute), now)
	if got := pad.answer(t, "old"); !strings.Contains(got, "too old") {
		t.Errorf("stale tap: %q", got)
	}
	pad.ask(t, "blank", "", now, now)
	if got := pad.answer(t, "blank"); !strings.Contains(got, "not understood") {
		t.Errorf("no game: %q", got)
	}
	if got := pad.starts(); len(got) != 0 {
		t.Fatalf("started %q", got)
	}

	stranger := playFixture(t, []playGame{{Name: "kitebuggy"}}, map[string]string{"fold": "Fold"}, "stranger", nil)
	if got := stranger.l.chat.column(t, "SELECT name FROM play_game"); len(got) != 0 {
		t.Fatalf("a device not named was shown %v", got)
	}
	stranger.ask(t, "r1", "kitebuggy", now, now)
	if got := stranger.answer(t, "r1"); !strings.Contains(got, "off for this device") {
		t.Fatalf("answer %q", got)
	}
	if got := stranger.starts(); len(got) != 0 {
		t.Fatalf("started %q", got)
	}
}

// Spyder's failure is the owner's to read, with what to do; a request the
// service had begun when it stopped is told as interrupted, never retried.
func TestPlayFailuresAreToldAndNeverRetried(t *testing.T) {
	why := "The Mac can't reach this device right now. Plug it into the Mac, or put it on the same Wi-Fi, then tap again."
	pad := playFixture(t, []playGame{{Name: "kitebuggy"}}, map[string]string{"fold": "Fold"}, "fold", errors.New(why))
	now := time.Now()
	pad.ask(t, "r1", "kitebuggy", now, now)
	if got := pad.answer(t, "r1"); got != "failed:"+why {
		t.Fatalf("answer %q", got)
	}
	pad.l.chat.write(t, "INSERT INTO play_launch (request, game, state, problem, at) VALUES ('r2', 'kitebuggy', 'starting', '', 1)")
	pad.l.device.write(t, "INSERT INTO play_request (id, game, at) VALUES ('r2', 'kitebuggy', ?)", time.Now().UnixMilli())
	old := pad.s.play
	pad.s.play = newPlayBook(old.target, old.catalog, old.launch) // a new process
	pad.s.play.refresh(context.Background())
	before := len(pad.starts())
	pad.l.mu.Lock()
	err := pad.l.takePlayRequests(time.Now())
	pad.l.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if got := pad.answer(t, "r2"); !strings.Contains(got, "restarted while the player was starting") {
		t.Fatalf("interrupted: %q", got)
	}
	if len(pad.starts()) != before {
		t.Fatal("an interrupted request was started again")
	}
}

// When spyder does not answer, the pad is told so and how to fix it; when
// it answers again the games come back.
func TestPlaySaysWhenSpyderIsDown(t *testing.T) {
	pad := playFixture(t, nil, map[string]string{"fold": "Fold"}, "fold", nil)
	if got := pad.l.chat.scalar(t, "SELECT problem FROM play_status WHERE pk = 1"); !strings.Contains(got, "svc start spyder") {
		t.Fatalf("status %q", got)
	}
	pad.mu.Lock()
	pad.s.play.catalog = func(context.Context) ([]playGame, error) { return []playGame{{Name: "kitebuggy"}}, nil }
	pad.mu.Unlock()
	if !pad.s.play.refresh(context.Background()) {
		t.Fatal("no change seen")
	}
	pad.s.sharePlay()
	if got := pad.l.chat.scalar(t, "SELECT problem FROM play_status WHERE pk = 1"); got != "" {
		t.Fatalf("status still %q", got)
	}
	if got := pad.l.chat.column(t, "SELECT name FROM play_game"); len(got) != 1 {
		t.Fatalf("games %v", got)
	}
}

// Spyder's refusals read as what happened and what to do, by its exit code
// (spyder's internal/cliexit) and its words.
func TestPlayProblemsSayWhatToDo(t *testing.T) {
	for _, c := range []struct {
		code int
		said string
		want string
	}{
		{10, `unknown device "Fold": not an inventory alias`, "doesn't know a device called Fold"},
		{1, "launch_player: server \"kitebuggy\" not registered; catalogue: x", "kitebuggy has stopped on the Mac"},
		{13, "device Fold is reserved by lab-run", "A lab run on the Mac is using this device"},
		{12, "device not connected: 00000EXAMPLE00", "Plug it into the Mac"},
		{40, "trust not granted", "tap Trust"},
		{42, "device is locked", "Unlock it"},
		{1, "launch_player: no player artifact found for platform=ios variant=landscape", "isn't built for this device"},
		{10, "dial tcp 127.0.0.1:3030: connection refused", "svc start spyder"},
		{30, "context deadline exceeded", "took too long"},
		{1, "something odd\nmore", "Spyder said: something odd"},
	} {
		if got := playProblem("Fold", "kitebuggy", c.code, c.said); !strings.Contains(got, c.want) {
			t.Errorf("%d %q: %q, want %q", c.code, c.said, got, c.want)
		}
	}
}
