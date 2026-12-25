// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
	"github.com/marcelocantos/jevons/internal/voice"
)

// Settling an expired grant is a fact written once, by a write, and logged
// once with it: reading the book writes nothing and logs nothing, however
// often it is read (the rule TestASyncWithNothingNewWritesNothing keeps for
// the chat). Grants an earlier service made ahead of a tap, with no hold,
// are waived, and the waiver is kept in the book.
func TestAReadOfVoiceUsageWritesNothingAndLogsNothing(t *testing.T) {
	s, logged, _ := usageServer(t)
	// The book as the round-5 service left it on the Fold: grants made
	// ahead, in that service's own shape (no hold, no session, no day),
	// all expired; and one held by a tap of this service, also expired,
	// and one held and still live.
	now := time.Now()
	day := now.Format(time.DateOnly)
	const charged = 100
	var ahead []string
	grants := map[string]any{}
	for i := range 26 {
		id := fmt.Sprintf("%032x", i+1)
		ahead = append(ahead, id)
		grants[id] = map[string]any{"Device": "fold", "Minted": now.Add(-3 * time.Hour).Add(time.Duration(i) * 25 * time.Second), "Seconds": 300}
	}
	stale, live := strings.Repeat("e", 32), strings.Repeat("f", 32)
	grants[stale] = map[string]any{"Device": "fold", "Session": "dictation-1", "Seconds": 60, "Minted": now.Add(-time.Hour), "Held": now.Add(-time.Hour), "Day": day}
	grants[live] = map[string]any{"Device": "fold", "Session": "dictation-2", "Seconds": 60, "Minted": now, "Held": now, "Day": day}
	book := map[string]any{"Day": day, "Month": now.Format("2006-01"), "Samples": (charged + 60 + 60) * voice.SampleRate, "Grants": grants}
	if err := save(s.usagePath(), book); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(s.usagePath())
	if err != nil {
		t.Fatal(err)
	}
	stamp := func() time.Time {
		fi, err := os.Stat(s.usagePath())
		if err != nil {
			t.Fatal(err)
		}
		return fi.ModTime()
	}
	was := stamp()

	// Every read, many times: nothing is written, nothing logged, and
	// nothing more is charged.
	want := s.secondsLeft()
	if full := int(sonioxBudget.limit / sonioxPerSecond); want < full-(charged+120)-1 || want > full-(charged+120) {
		t.Fatalf("%d s of the month's budget left, want about %d", want, full-(charged+120))
	}
	for range 50 {
		if got := s.secondsLeft(); got != want {
			t.Fatalf("a read charged the book: %d s left, want %d", got, want)
		}
		if st := s.recognitionStatus(); st["available"] != true {
			t.Fatalf("status: %v", st)
		}
		s.liveKeysForTest("fold")
	}
	after, err := os.ReadFile(s.usagePath())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) || !stamp().Equal(was) {
		t.Fatal("a read of the voice book wrote it")
	}
	if logged.Len() != 0 {
		t.Fatalf("a read of the voice book logged:\n%s", logged.String())
	}

	// The next write settles them, once: the grants made ahead are waived
	// and recorded; the expired hold keeps its seconds; the live one stays.
	if !s.reserveOK(0, 10) {
		t.Fatal("the write was refused")
	}
	u, err := s.usageAt(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if u.Samples != (charged+120)*voice.SampleRate {
		t.Fatalf("settling changed the charge: %d s, want %d", u.Samples/voice.SampleRate, charged+120)
	}
	if len(u.Grants) != 1 || u.Grants[live] == nil {
		t.Fatalf("settling left the wrong grants: %+v", u.Grants)
	}
	if len(u.Waived) != len(ahead) {
		t.Fatalf("%d grants made ahead waived, want %d", len(u.Waived), len(ahead))
	}
	for _, id := range ahead {
		if w := u.Waived[id]; w.Why != waivedAhead || w.Seconds != 300 || w.Device != "fold" {
			t.Fatalf("no record of the waiver of %s: %+v", id, w)
		}
	}
	if n := strings.Count(logged.String(), "waived, its 300 s not charged"); n != len(ahead) {
		t.Fatalf("%d waivers logged, want %d:\n%s", n, len(ahead), logged.String())
	}
	if n := strings.Count(logged.String(), "the 60 s held on "+day+" stay charged"); n != 1 {
		t.Fatalf("the kept hold was logged %d times", n)
	}

	// Settled is settled: more writes and reads log nothing more, and the
	// waived grants are never charged.
	lines := logged.Len()
	for range 5 {
		s.reserveOK(0, 1)
		s.secondsLeft()
	}
	if logged.Len() != lines {
		t.Fatalf("a settlement was logged again:\n%s", logged.String()[lines:])
	}
	if got := s.secondsLeft(); got != want {
		t.Fatalf("%d s left after settling, want %d", got, want)
	}
}

// liveKeysForTest reads the keys a device holds, as the cap does.
func (s *Server) liveKeysForTest(device string) int {
	s.meter.Lock()
	defer s.meter.Unlock()
	u, err := s.usageAt(time.Now())
	if err != nil {
		return 0
	}
	n := 0
	for _, k := range u.Keys {
		if k.Device == device {
			n++
		}
	}
	return n
}

// usageServer is a service with voice configured, and its log.
func usageServer(t *testing.T) (*Server, *syncBuffer, Config) {
	t.Helper()
	logged := &syncBuffer{}
	log.SetOutput(logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Thread: "scratch", Soniox: serviceSoniox, Speech: serviceGoogle,
		Connection: conversation.Credential{Origin: "http://127.0.0.1:1", EnvironmentID: "lab", AccessToken: "synthetic", ExpiresAt: time.Now().Add(time.Hour)}}
	if err := save(filepath.Join(root, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, logged, cfg
}

// A settlement is logged only with the write that records it: a write
// that fails logs nothing, and the next one that lands logs it once. A
// grant with no hold is never charged by a report, only waived. Waivers
// are kept a week.
func TestASettlementIsLoggedOnlyWhenItIsWritten(t *testing.T) {
	s, logged, _ := usageServer(t)
	now := time.Now()
	day := now.Format(time.DateOnly)
	ahead, stale, old := strings.Repeat("a", 32), strings.Repeat("e", 32), strings.Repeat("9", 32)
	book := map[string]any{"Day": day, "Month": now.Format("2006-01"), "Samples": 60 * voice.SampleRate,
		"Grants": map[string]any{
			// Made ahead with no hold, still inside its window.
			ahead: map[string]any{"Device": "fold", "Minted": now, "Seconds": 300},
			stale: map[string]any{"Device": "fold", "Session": "dictation-1", "Seconds": 60, "Minted": now.Add(-time.Hour), "Held": now.Add(-time.Hour), "Day": day},
		},
		"Waived": map[string]any{old: map[string]any{"Device": "fold", "Minted": now.Add(-8 * 24 * time.Hour), "Seconds": 300, "Settled": now.Add(-8 * 24 * time.Hour), "Why": waivedAhead}},
	}
	if err := save(s.usagePath(), book); err != nil {
		t.Fatal(err)
	}
	// A report on a grant with no hold charges nothing, binds nothing and
	// ends nothing: such a grant is only ever waived.
	if err := s.reportDictation("fold", &dictationReport{Grant: ahead, Session: "dictation-9", Seconds: 3, Ended: true}); err != nil {
		t.Fatal(err)
	}
	if got, full := s.secondsLeft(), int(sonioxBudget.limit/sonioxPerSecond); got < full-60-1 || got > full-60 {
		t.Fatalf("a report charged a grant with no hold: %d s left", got)
	}
	// The write fails: nothing is logged.
	dir := filepath.Dir(s.usagePath())
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	ok := s.reserveOK(0, 0)
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("a write to a read-only folder landed")
	}
	// The failed write itself is logged; no settlement is.
	if strings.Contains(logged.String(), "stay charged") || strings.Contains(logged.String(), "waived") {
		t.Fatalf("a settlement was logged by a write that failed:\n%s", logged.String())
	}
	// The next write lands and logs it once; the week-old waiver goes.
	if !s.reserveOK(0, 0) {
		t.Fatal("the write was refused")
	}
	if n := strings.Count(logged.String(), "the 60 s held on "+day+" stay charged"); n != 1 {
		t.Fatalf("the kept hold was logged %d times:\n%s", n, logged.String())
	}
	u, err := s.usageAt(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, kept := u.Waived[old]; kept {
		t.Fatal("a waiver older than a week was kept")
	}
	if u.Grants[ahead] == nil || u.Samples != 60*voice.SampleRate {
		t.Fatalf("the grant inside its window was settled, or the charge moved: %+v, %d s", u.Grants, u.Samples/voice.SampleRate)
	}
}

// reserveOK is reserve, or reserveSpeech for characters, answered as
// whether it charged.
func (s *Server) reserveOK(samples, characters int) bool {
	if characters > 0 {
		return s.reserveSpeech(characters, false) == ""
	}
	return s.reserve(samples) == ""
}
