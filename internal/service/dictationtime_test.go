// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"log"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// dictationDDL is the pad's own declaration (facts.luau), read from the
// bundle so the two cannot drift.
func dictationDDL(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile("../padmod/bundle/facts.luau")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	start := strings.Index(s, "CREATE TABLE dictation (")
	if start < 0 {
		t.Fatal("facts.luau declares no dictation table")
	}
	end := strings.Index(s[start:], ")]]")
	return s[start:start+end+1] + ";"
}

// A dictation's first-word time is state the pad writes; the service logs
// each timed dictation once, with its route and whether the key was warm.
// One not yet timed is not logged; one timed while the service was down
// is logged once when it comes back.
func TestDictationTimesReachTheServiceLogOnce(t *testing.T) {
	f := newFakeT3(t)
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL+"\n"+dictationDDL(t), true)
	sync := func() {
		f.c.sync("device", dev)
		f.c.sync("chat", chat)
	}
	now := time.Now().UnixMilli()
	dev.write(t, "INSERT INTO dictation(id,thread_id,started_at,route,warm_key,first_words_ms) VALUES('old','scratch',?,'direct',1,700)", began.UnixMilli()-1)
	dev.write(t, "INSERT INTO dictation(id,thread_id,started_at) VALUES('d1','scratch',?)", now)
	sync()
	if strings.Contains(f.logged.String(), "dictation d1") {
		t.Fatalf("logged a dictation not timed:\n%s", f.logged)
	}
	dev.write(t, "UPDATE dictation SET route='direct', warm_key=1, first_words_ms=812 WHERE id='d1'")
	dev.write(t, "INSERT INTO dictation(id,thread_id,started_at,route,first_words_ms) VALUES('d2','scratch',?,'relay',1650)", now+1)
	for range 3 {
		sync()
	}
	logged := f.logged.String()
	for _, want := range []string{
		"dictation d1 route=direct warm_key=yes first_words_ms=812",
		"dictation d2 route=relay warm_key=unknown first_words_ms=1650",
	} {
		if strings.Count(logged, want) != 1 {
			t.Fatalf("want %q once in the log:\n%s", want, logged)
		}
	}
	// One timed while the service was down is logged when it comes back,
	// once: how far the log got is kept with the device.
	if n := strings.Count(logged, "dictation old route=direct"); n != 1 {
		t.Fatalf("a dictation timed while the service was down was logged %d times:\n%s", n, logged)
	}
}

// The service may restart before a pad has loaded the new bundle. The
// timing-only schema must still sync, including the last listen before upgrade.
func TestDictationUpgradeKeepsTimingOnlyPadsSyncing(t *testing.T) {
	f := newFakeT3(t)
	now := time.Now().UnixMilli()
	old := clientLink(t, deviceDDL+`
CREATE TABLE dictation (
  pk INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE,
  thread_id TEXT NOT NULL DEFAULT '', started_at INTEGER NOT NULL,
  route TEXT, warm_key INTEGER, first_words_ms INTEGER
);`, true)
	old.write(t, "INSERT INTO dictation(id,started_at,route,first_words_ms) VALUES('prior',?,'relay',123)", now)
	f.c.sync("device", old)
	current := clientLink(t, deviceDDL+"\n"+dictationDDL(t), true)
	current.write(t, "INSERT INTO dictation(id,started_at,route,first_words_ms) VALUES('prior',?,'relay',123)", now)
	current.write(t, "INSERT INTO dictation(id,started_at,ended_at,outcome) VALUES('next',?,?,'stopped')", now+1, now+2)
	f.c.sync("device", current)
	got := f.logged.String()
	if strings.Count(got, "dictation prior route=relay") != 1 || strings.Contains(got, "dictation prior outcome=") ||
		strings.Count(got, "dictation next outcome=stopped route=unknown listened_ms=1") != 1 {
		t.Fatalf("unexpected dictation events across upgrade: %s", got)
	}
}

func TestLabLogsDictationEndWithoutProviders(t *testing.T) {
	l, err := NewLab("ABCDEFGH", false)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	out := &syncBuffer{}
	defer log.SetOutput(log.Writer())
	log.SetOutput(out)
	dev := clientLink(t, deviceDDL+"\n"+dictationDDL(t), true)
	now := time.Now().UnixMilli()
	dev.write(t, "INSERT INTO dictation(id,started_at,ended_at,outcome) VALUES('test',?,?,'stopped')", now, now+1)
	directSync(t, dev, l.device)
	for range 2 {
		if err := l.consume(); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Count(out.String(), "voice outcome: device lab dictation test outcome=stopped route=unknown listened_ms=1") != 1 {
		t.Fatalf("expected a single lab outcome, got %q", out.String())
	}
}

// How a dictation ended is state the pad writes once; the service logs each
// end once, a failure with what failed. One still open is not logged; one
// that ended while the service was down is logged once when it comes back.
func TestDictationOutcomesReachTheServiceLogOnce(t *testing.T) {
	f := newFakeT3(t)
	chat := clientLink(t, chatDDL, false)
	dev := clientLink(t, deviceDDL+"\n"+dictationDDL(t), true)
	sync := func() {
		f.c.sync("device", dev)
		f.c.sync("chat", chat)
	}
	now := time.Now().UnixMilli()
	dev.write(t, "INSERT INTO dictation(id,thread_id,started_at,ended_at,outcome) VALUES('old','scratch',?,?,'stopped')", began.UnixMilli()-2, began.UnixMilli()-1)
	dev.write(t, "INSERT INTO dictation(id,thread_id,started_at,outcome) VALUES('d1','scratch',?,'listening')", now)
	sync()
	if strings.Contains(f.logged.String(), "dictation d1") {
		t.Fatalf("logged a dictation still open:\n%s", f.logged)
	}
	dev.write(t, "UPDATE dictation SET ended_at=?, outcome='failed', route='direct', problem='Soniox did not answer within 4 s' WHERE id='d1'", now+1)
	dev.write(t, "INSERT INTO dictation(id,thread_id,started_at,ended_at,outcome) VALUES('d2','scratch',?,?,'stopped')", now+2, now+3)
	for range 3 {
		sync()
	}
	logged := f.logged.String()
	for _, want := range []string{
		`dictation d1 outcome=failed route=direct listened_ms=1 problem="Soniox did not answer within 4 s"`,
		"dictation d2 outcome=stopped route=unknown listened_ms=1",
	} {
		if strings.Count(logged, want) != 1 {
			t.Fatalf("want %q once in the log:\n%s", want, logged)
		}
	}
	if n := strings.Count(logged, "dictation old outcome=stopped route=unknown listened_ms=1"); n != 1 {
		t.Fatalf("a dictation that ended while the service was down was logged %d times:\n%s", n, logged)
	}
}

func TestDeploymentWaitsForDictation(t *testing.T) {
	f := newFakeT3(t)
	dev := clientLink(t, deviceDDL+"\n"+dictationDDL(t), true)
	check := func(want int) {
		t.Helper()
		f.c.sync("device", dev)
		req := httptest.NewRequest("GET", "/v1/deployment/dictation", nil)
		req.RemoteAddr = "127.0.0.1:1234"
		w := httptest.NewRecorder()
		f.server.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("deployment check = %d, want %d", w.Code, want)
		}
	}
	dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('pad','wake','{}',1)")
	check(204)
	dev.write(t, "INSERT INTO dictation(id,started_at,outcome) VALUES('d',1,'listening')")
	check(409)
	dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('pad','dictating','{}',2)")
	dev.write(t, "UPDATE dictation SET outcome='failed',ended_at=3 WHERE id='d'")
	check(409)
	dev.write(t, "DELETE FROM pad_state WHERE key='dictating'")
	check(204)
	// A message on its way to T3 holds it too: a restart would settle it
	// as "Couldn't confirm this message arrived".
	if err := f.server.words.keep(Device{ID: "fold"}, []ownerWord{{id: "in-flight", thread: "scratch", text: "Spoken.", writtenAt: time.Now().UnixMilli()}}); err != nil {
		t.Fatal(err)
	}
	check(409)
	if err := f.server.words.settle("in-flight", landing{T3: "m1", At: time.Now().UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	check(204)
}
