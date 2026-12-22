// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
	"github.com/marcelocantos/jevons/internal/trend"
)

// A collector holding the given transcript hours, by way of its cache.
func trendOf(t *testing.T, hours []map[string]any) *trend.Collector {
	t.Helper()
	path := filepath.Join(t.TempDir(), "usage-trend.json")
	days := map[string]any{}
	for _, h := range hours {
		day := time.Unix(h["h"].(int64), 0).UTC().Format("2006-01-02")
		d, _ := days[day].(map[string]any)
		if d == nil {
			d = map[string]any{"scanned": time.Now().Unix(), "hours": []any{}}
			days[day] = d
		}
		d["hours"] = append(d["hours"].([]any), h)
	}
	b, err := json.Marshal(map[string]any{"version": 2, "days": days, "commits": map[string]any{}, "commits_to": 0})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return trend.New(trend.Args{Cache: path})
}

// The pad gets the trend as rows of its chat database: by the hour for the
// last fortnight and by the local day before, each interval in a row that
// stays its own while the counts in it change, so a catch-up by diff never
// moves an identity between rows (docs/sqlpipe-model.md, rule 2).
func TestUsageTrendReachesThePadAsRows(t *testing.T) {
	now := time.Now()
	recent := now.Add(-3 * time.Hour).Truncate(time.Hour).Unix()
	y, m, d := now.AddDate(0, 0, -40).Date()
	old := time.Date(y, m, d, 12, 0, 0, 0, now.Location()).Unix()
	c := trendOf(t, []map[string]any{
		{"p": "claude", "h": recent, "d": 12.5, "t": 1000.0},
		{"p": "claude", "h": old, "d": 3.0, "t": 10.0},
		{"p": "claude", "h": old + 3600, "d": 4.0, "t": 20.0},
		{"p": "codex", "h": recent, "d": 1.0, "t": 5.0},
	})
	l := &session{chat: clientLink(t, chatDDL, true), trend: c}
	pad := clientLink(t, chatDDL, false)
	if err := l.shareUsageTrend(); err != nil {
		t.Fatal(err)
	}
	directSync(t, l.chat, pad)
	rows := pad.column(t, "SELECT provider || ':' || seconds || ':' || dollars || ':' || CAST(tokens AS INTEGER) FROM usage_trend ORDER BY start, provider")
	// The two old hours are one local day; the recent hours stay hours.
	day := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	length := day.AddDate(0, 0, 1).Unix() - day.Unix() // a daylight-saving day is not 86400
	if got, want := strings.Join(rows, ","), fmt.Sprintf("claude:%d:7.0:30,claude:3600:12.5:1000,codex:3600:1.0:5", length); got != want {
		t.Fatalf("rows %s, want %s", got, want)
	}
	missing := pad.column(t, "SELECT missing FROM usage_trend_source WHERE pk = 1")
	if len(missing) != 1 || !strings.Contains(missing[0], `"grok"`) {
		t.Fatalf("missing: %v", missing)
	}
	before := l.chat.column(t, "SELECT pk FROM usage_trend WHERE provider = 'claude' AND seconds = 3600")
	// Nothing changed: nothing is written again.
	stamp := l.trendWritten
	if err := l.shareUsageTrend(); err != nil || l.trendWritten != stamp {
		t.Fatalf("an unchanged trend was written again: %v", err)
	}
	// A refresh that changes a count rewrites that row in place.
	l.trendWritten = ""
	if err := l.shareUsageTrend(); err != nil {
		t.Fatal(err)
	}
	after := l.chat.column(t, "SELECT pk FROM usage_trend WHERE provider = 'claude' AND seconds = 3600")
	if strings.Join(before, ",") != strings.Join(after, ",") {
		t.Fatalf("the hour moved rows: %v then %v", before, after)
	}
}

// The pad is told how far the counts reach, and told again when that moves
// with no count changed: otherwise a quiet spell and an uncounted one look
// alike, and the pad could only guess.
func TestThePadLearnsHowFarTheCountsReach(t *testing.T) {
	c := trendOf(t, []map[string]any{{"p": "claude", "h": time.Now().Add(-3 * time.Hour).Truncate(time.Hour).Unix(), "d": 1.0, "t": 1.0}})
	l := &session{chat: clientLink(t, chatDDL, true), trend: c}
	reach := func() int64 {
		t.Helper()
		if err := l.shareUsageTrend(); err != nil {
			t.Fatal(err)
		}
		for r := range l.chat.db.Rows("SELECT updated_at FROM usage_trend_source WHERE pk = 1") {
			return r.Int64(0)
		}
		t.Fatal("no source row")
		return 0
	}
	if at := reach(); at != 0 {
		t.Fatalf("updated_at = %d before anything was read", at)
	}
	before := time.Now().Unix()
	c.Refresh(context.Background())
	// trendOf's collector has no sources to read, so give it the reach a
	// refresh would.
	if at := reach(); at != 0 {
		t.Fatalf("updated_at = %d with no source", at)
	}
	path := filepath.Join(t.TempDir(), "usage-trend.json")
	for _, at := range []int64{before - 600, before} {
		b := fmt.Sprintf(`{"version":2,"days":{},"commits":{},"commits_to":%d,"commits_read":%d}`, at, at)
		if err := os.WriteFile(path, []byte(b), 0o600); err != nil {
			t.Fatal(err)
		}
		l.trend = trend.New(trend.Args{Cache: path})
		if got := reach(); got != at {
			t.Fatalf("updated_at = %d, want %d", got, at)
		}
	}
}

// A service without the collector, or a chat database from before the
// table, writes nothing and fails nothing.
func TestUsageTrendIsAnAdornment(t *testing.T) {
	l := &session{chat: clientLink(t, chatDDL, true)}
	if err := l.shareUsageTrend(); err != nil {
		t.Fatal(err)
	}
	old := &session{chat: clientLink(t, "CREATE TABLE landing (pk INTEGER PRIMARY KEY);", true), trend: trendOf(t, nil)}
	if err := old.shareUsageTrend(); err != nil {
		t.Fatal(err)
	}
}

func TestHourlyFromIsALocalMidnightAFortnightBack(t *testing.T) {
	loc := time.FixedZone("AEDT", 11*3600)
	now := time.Date(2026, 12, 15, 0, 30, 0, 0, loc)
	if got, want := time.Unix(hourlyFrom(now), 0).In(loc), time.Date(2026, 12, 2, 0, 0, 0, 0, loc); !got.Equal(want) {
		t.Fatalf("hourly from %v, want %v", got, want)
	}
	rows := trendRows(map[trend.Key]trend.Usage{
		{Provider: "claude", Start: time.Date(2026, 12, 1, 22, 0, 0, 0, loc).Unix()}: {Dollars: 1},
		{Provider: "claude", Start: time.Date(2026, 12, 1, 1, 0, 0, 0, loc).Unix()}:  {Dollars: 2},
		{Provider: "claude", Start: time.Date(2026, 12, 2, 0, 0, 0, 0, loc).Unix()}:  {Dollars: 4},
	}, hourlyFrom(now), loc)
	day := trendKey{"claude", time.Date(2026, 12, 1, 0, 0, 0, 0, loc).Unix(), 86400}
	hour := trendKey{"claude", time.Date(2026, 12, 2, 0, 0, 0, 0, loc).Unix(), 3600}
	if len(rows) != 2 || rows[day].Dollars != 3 || rows[hour].Dollars != 4 {
		t.Fatalf("rows: %+v", rows)
	}
}

// Finding the trend's sources never stands between the service and the
// pads: it happens after the service is serving, and while it is stuck
// (a git call, a directory that waits on a privacy prompt) the service
// answers as it always does. 86bcaf31b hung at start-up on exactly that.
func TestFindingTheUsageTrendNeverHoldsUpTheService(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Thread: "scratch", Connection: conversation.Credential{Origin: "http://127.0.0.1:9", EnvironmentID: "lab", AccessToken: "synthetic", ExpiresAt: time.Now().Add(time.Hour)}}
	if err := save(filepath.Join(home, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	s, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	stuck := make(chan struct{})
	found := make(chan struct{})
	findUsageTrend = func(cache string) (*trend.Collector, error) {
		<-stuck
		defer close(found)
		return trend.New(trend.Args{Cache: cache}), nil
	}
	defer func() { findUsageTrend = NewUsageTrend }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// UseUsageTrend must return while finding the sources is still stuck.
	// The deadline only catches a hang; a loaded machine's scheduling is
	// not what the test decides.
	returned := make(chan struct{})
	go func() {
		s.UseUsageTrend(ctx)
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(30 * time.Second):
		t.Fatal("UseUsageTrend did not return while finding its sources was stuck")
	}
	select {
	case <-found:
		t.Fatal("UseUsageTrend waited for its sources")
	default:
	}
	web := httptest.NewServer(s)
	defer web.Close()
	answered := make(chan int, 1)
	go func() {
		resp, err := http.Get(web.URL + "/v1/status")
		if err != nil {
			answered <- 0
			return
		}
		resp.Body.Close()
		answered <- resp.StatusCode
	}()
	select {
	case code := <-answered:
		if code == 0 {
			t.Fatal("the service did not answer")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the service did not answer while the trend's sources were being found")
	}
	close(stuck)
	select {
	case <-found:
	case <-time.After(5 * time.Second):
		t.Fatal("the trend was never found")
	}
	for deadline := time.Now().Add(5 * time.Second); ; {
		s.mu.Lock()
		have := s.trend != nil
		s.mu.Unlock()
		if have {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the service never took up the trend once found")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The trend is written to each pad's database when it changes, never when
// a pad syncs: every open session's database holds it after the collector
// counts, with no pipe exchange at all, and a session opened afterwards
// holds it from the moment it opens. Until the first count, what each
// holds says so (ready = 0), so the pad can say it is still counting.
func TestTheTrendIsWrittenWhenItChangesNotWhenAPadSyncs(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Thread: "scratch", Connection: conversation.Credential{Origin: "http://127.0.0.1:9", EnvironmentID: "lab", AccessToken: "synthetic", ExpiresAt: time.Now().Add(time.Hour)}}
	if err := save(filepath.Join(home, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	s, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	open := func(id string) *session { return s.openFor(t, id) }
	fold, pippa := open("fold"), open("pippa")
	hour := time.Now().Add(-3 * time.Hour).Truncate(time.Hour).Unix()
	counted := trendOf(t, []map[string]any{{"p": "claude", "h": hour, "d": 12.5, "t": 1000.0}})
	// Still counting: what the cache held, and ready = 0.
	if counted.Snapshot().Ready {
		t.Fatal("a collector that has not counted says it is ready")
	}
	release := make(chan struct{})
	findUsageTrend = func(string) (*trend.Collector, error) { return counted, nil }
	defer func() { findUsageTrend = NewUsageTrend }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-release
		s.UseUsageTrend(ctx)
	}()
	readiness := func(l *session) (int64, int) {
		l.mu.Lock()
		defer l.mu.Unlock()
		ready, rows := int64(-1), 0
		for r := range l.chat.db.Rows("SELECT ready FROM usage_trend_source WHERE pk = 1") {
			ready = r.Int64(0)
		}
		for range l.chat.db.Rows("SELECT 1 FROM usage_trend") {
			rows++
		}
		return ready, rows
	}
	if ready, _ := readiness(fold); ready != -1 {
		t.Fatalf("before the trend was found the Fold's database says ready = %d", ready)
	}
	close(release)
	waitFor := func(what string, l *session) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); ; {
			if ready, rows := readiness(l); ready == 1 && rows == 1 {
				return
			}
			if time.Now().After(deadline) {
				ready, rows := readiness(l)
				t.Fatalf("%s: ready = %d with %d rows, want the counted trend", what, ready, rows)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitFor("the Fold, which never synced", fold)
	waitFor("Pippa, which never synced", pippa)
	// A device whose session opens now holds the trend as it opens.
	late := open("late")
	if ready, rows := readiness(late); ready != 1 || rows != 1 {
		t.Fatalf("a session opened after the count holds ready = %d with %d rows", ready, rows)
	}
}

// Before the first count, a pad's database says the trend is still being
// counted: the source row with ready = 0, whatever rows the cache held.
func TestUntilTheFirstCountThePadIsToldItIsCounting(t *testing.T) {
	l := &session{chat: clientLink(t, chatDDL, true), trend: trendOf(t, nil)}
	if err := l.shareUsageTrend(); err != nil {
		t.Fatal(err)
	}
	n := 0
	for r := range l.chat.db.Rows("SELECT ready FROM usage_trend_source WHERE pk = 1") {
		if r.Int64(0) != 0 {
			t.Fatalf("ready = %d before the first count", r.Int64(0))
		}
		n++
	}
	if n != 1 {
		t.Fatal("no source row: the pad could not say the trend is counting")
	}
}
