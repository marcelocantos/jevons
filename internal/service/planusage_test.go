// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
)

func TestPlanUsageReplicatesAndKeepsPoolIdentityAcrossRestarts(t *testing.T) {
	// Use the actual collector's decoder and service fan-out. The provider
	// can publish two different pools with the same name.
	now := time.Now().UTC()
	used := 40.0
	in := planReading{
		ComputedAt: now,
		Backends: []planBackend{{Provider: "antigravity", Label: "Antigravity", Company: "antigravity", Status: "available", AsOf: now.Format(time.RFC3339Nano),
			StaleAfter: now.Add(time.Minute).Format(time.RFC3339Nano), Windows: []planWindow{
				{Name: "session", Model: "Gem 5h", Label: "Gem 5h", ShortLabel: "5", Group: "Gem", State: "normal", UsedPercent: &used, Band: "ahead", ResetsAt: now.Add(time.Hour).Format(time.RFC3339Nano)},
				{Name: "session", Model: "3P 5h", Label: "3P 5h", ShortLabel: "5", Group: "3P", State: "missing", Band: "ok"},
			}}},
	}
	var payload atomic.Value
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/plan-usage" {
			t.Errorf("unexpected source request %s %s", r.Method, r.URL.Path)
		}
		if _, err := w.Write(payload.Load().([]byte)); err != nil {
			t.Error(err)
		}
	}))
	defer source.Close()
	read := func(revision string) planUsage {
		t.Helper()
		data, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		payload.Store(data)
		reading, err := readPlanUsage(t.Context(), source.Client(), source.URL+"/api/plan-usage")
		if err != nil {
			t.Fatal(err)
		}
		return planUsage{reading: reading, revision: revision}
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Thread: "scratch", Connection: conversation.Credential{Origin: "http://127.0.0.1:9", EnvironmentID: "lab", AccessToken: "synthetic", ExpiresAt: now.Add(time.Hour)}}
	if err := save(filepath.Join(root, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	openService := func() *Server {
		t.Helper()
		s, err := Open(root)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		return s
	}
	openPad := func(s *Server, id string) *session { return s.openFor(t, id) }
	s := openService()
	first, second := openPad(s, "first"), openPad(s, "second")
	reading := read("first")
	s.sharePlanUsage(reading)
	late := openPad(s, "late")
	// The pad also needs to adopt the new tables from a previous schema.
	pad := clientLink(t, "CREATE TABLE topics (pk INTEGER PRIMARY KEY)", false)
	directSync(t, first.chat, pad)
	// A pad that already holds the usage tables from before the meter served
	// its presentation must adopt the new columns too, not only new tables.
	var old []string
	for _, line := range strings.Split(chatDDL, "\n") {
		switch strings.Fields(line + " x")[0] {
		case "state", "label", "short_label", "family", "company":
			if !strings.Contains(line, "DEFAULT ''") && !strings.Contains(line, "DEFAULT 'missing'") {
				old = append(old, line)
			}
		default:
			old = append(old, line)
		}
	}
	oldPad := clientLink(t, strings.Join(old, "\n"), false)
	if cols := oldPad.column(t, "SELECT name FROM pragma_table_info('usage_limit') WHERE name IN ('state','label','short_label','family')"); len(cols) != 0 {
		t.Fatalf("old pad schema already has %v", cols)
	}
	directSync(t, first.chat, oldPad)
	if got := oldPad.column(t, "SELECT state || '|' || label FROM usage_limit WHERE active = 1 ORDER BY pk"); !reflect.DeepEqual(got, []string{"normal|Gem 5h", "missing|3P 5h"}) {
		t.Fatalf("pad with the old usage tables = %v", got)
	}
	const keysSQL = "SELECT CAST(pk AS TEXT) || ':' || model FROM usage_limit WHERE active = 1 ORDER BY pk"
	wantKeys := []string{"1:Gem 5h", "2:3P 5h"}
	for _, p := range []*link{pad, second.chat, late.chat} {
		if keys := p.column(t, keysSQL); !reflect.DeepEqual(keys, wantKeys) {
			t.Fatalf("pool identities = %v, want %v", keys, wantKeys)
		}
	}
	if got := pad.column(t, "SELECT band FROM usage_limit WHERE used_percent = 40"); !reflect.DeepEqual(got, []string{"ahead"}) {
		t.Fatalf("pad limits = %v", got)
	}
	// The meter's presentation is a fact of the pool, replicated with it: the
	// pad keeps no name tables or state rules of its own.
	const servedSQL = "SELECT state || '|' || label || '|' || short_label || '|' || family FROM usage_limit WHERE active = 1 ORDER BY pk"
	if got := pad.column(t, servedSQL); !reflect.DeepEqual(got, []string{"normal|Gem 5h|5|Gem", "missing|3P 5h|5|3P"}) {
		t.Fatalf("served window presentation = %v", got)
	}
	if got := pad.column(t, "SELECT label || '|' || company FROM usage_limit_backend"); !reflect.DeepEqual(got, []string{"Antigravity|antigravity"}) {
		t.Fatalf("served provider presentation = %v", got)
	}

	before := first.chat.source.CurrentSeq()
	s.sharePlanUsage(reading)
	directSync(t, first.chat, pad)
	if after := first.chat.source.CurrentSeq(); before != after {
		t.Fatalf("unchanged readings advanced chat sequence from %d to %d", before, after)
	}

	windows := in.Backends[0].Windows
	in.Backends[0].Windows = windows[1:]
	s.sharePlanUsage(read("removed"))
	if got := first.chat.column(t, keysSQL); !reflect.DeepEqual(got, wantKeys[1:]) {
		t.Fatalf("without Gem 5h = %v", got)
	}
	s.Close()

	s = openService()
	s.sharePlanUsage(planUsage{problem: "Usage feed unavailable.", since: now.UnixMilli()})
	first = openPad(s, "first")
	directSync(t, first.chat, pad)
	if got := pad.column(t, "SELECT problem FROM usage_limit_source"); !reflect.DeepEqual(got, []string{"Usage feed unavailable."}) {
		t.Fatalf("outage after restart = %v", got)
	}
	if got := pad.column(t, keysSQL); !reflect.DeepEqual(got, wantKeys[1:]) {
		t.Fatalf("known readings during outage = %v", got)
	}

	used = 87
	in.Backends[0].Windows = []planWindow{windows[1], windows[0]}
	s.sharePlanUsage(read("recovered"))
	directSync(t, first.chat, pad)
	if got := pad.column(t, keysSQL); !reflect.DeepEqual(got, wantKeys) {
		t.Fatalf("restored pool identities = %v, want %v", got, wantKeys)
	}
	if got := pad.column(t, "SELECT CAST(used_percent AS INTEGER) FROM usage_limit WHERE model = 'Gem 5h'"); !reflect.DeepEqual(got, []string{"87"}) {
		t.Fatalf("restored reading = %v", got)
	}
	if got := pad.column(t, "SELECT problem FROM usage_limit_source"); !reflect.DeepEqual(got, []string{""}) {
		t.Fatalf("problem after recovery = %v", got)
	}
}

// The plugin recomputes pace and gap (and its computation clock and
// pressure) every minute from the time of day, so they differ between two
// readings of the same facts. Those are not facts the replica may record:
// each rewrite woke every pad to rebuild its view, 4 of the 11 updates a
// Fold saw in an idle minute (2026-12-18). Only the pace line, which changes
// with the window and the burn profile, is replicated; the pad finds its
// point on it from its own clock.
func TestPlanUsageRefreshWithOnlyTimeDriftWritesNothing(t *testing.T) {
	now := time.Now().UTC()
	reset := now.Add(48 * time.Hour)
	start := reset.Add(-7 * 24 * time.Hour)
	reading := func(computed time.Time, used, pace float64) planUsage {
		t.Helper()
		doc := map[string]any{
			"computed_at": computed.Format(time.RFC3339Nano),
			"backends": []any{map[string]any{
				"provider": "claude", "label": "Claude", "company": "anthropic", "status": "available",
				"success_at": now.Format(time.RFC3339Nano), "stale_at": now.Add(time.Hour).Format(time.RFC3339Nano),
				"windows": []any{map[string]any{
					"name": "weekly", "model": "", "label": "Week", "short_label": "W", "state": "normal", "band": "ok",
					"used_percent": used, "remaining_percent": 100 - used,
					"resets_at": reset.Format(time.RFC3339Nano), "limit_window_seconds": 7 * 24 * 3600.0,
					"pressure": pace / 10, "pace_percent": pace, "gap_percent": pace - used,
					"pace_line": []any{
						map[string]any{"at": start.Format(time.RFC3339Nano), "used_percent": 0.0},
						map[string]any{"at": reset.Format(time.RFC3339Nano), "used_percent": 100.0},
					},
				}},
			}},
		}
		body, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(body) }))
		defer source.Close()
		parsed, err := readPlanUsage(t.Context(), source.Client(), source.URL)
		if err != nil {
			t.Fatal(err)
		}
		usage, err := planUsageOf(parsed)
		if err != nil {
			t.Fatal(err)
		}
		return usage
	}

	l := openServer(t).openFor(t, "scratch")
	pad := clientLink(t, "CREATE TABLE topics (pk INTEGER PRIMARY KEY)", false)
	// What a pad hears of the service is what its sync pulls: the sequence
	// advances when a write changed a row, and a pad wakes on that.
	write := func(u planUsage) {
		t.Helper()
		l.mu.Lock()
		err := l.writePlanUsage(u)
		l.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		directSync(t, l.chat, pad)
	}
	write(reading(now, 40, 30))
	seq := l.chat.source.CurrentSeq()

	// Thirty seconds and a minute later: same facts, newer clock and pace.
	write(reading(now.Add(30*time.Second), 40, 30.0017))
	write(reading(now.Add(60*time.Second), 40, 30.0034))
	if after := l.chat.source.CurrentSeq(); after != seq {
		t.Fatalf("a refresh with only time-derived changes advanced the replica from %d to %d", seq, after)
	}

	// The pad's own clock gives pace and gap, so the replica holds neither
	// value, only the line they come from.
	if got := pad.column(t, "SELECT COUNT(*) FROM usage_limit WHERE pace_percent IS NOT NULL OR gap_percent IS NOT NULL"); !reflect.DeepEqual(got, []string{"0"}) {
		t.Fatalf("stored pace or gap rows = %v", got)
	}
	if got := pad.column(t, "SELECT json_array_length(pace_line) FROM usage_limit"); !reflect.DeepEqual(got, []string{"2"}) {
		t.Fatalf("stored pace line points = %v", got)
	}

	// A real change still lands at once.
	write(reading(now.Add(90*time.Second), 41, 30.005))
	if after := l.chat.source.CurrentSeq(); after == seq {
		t.Fatal("a changed used_percent did not reach the replica")
	}
	if got := pad.column(t, "SELECT CAST(used_percent AS INTEGER) FROM usage_limit"); !reflect.DeepEqual(got, []string{"41"}) {
		t.Fatalf("used after a real change = %v", got)
	}
}

// A restarting meter serves its previous run's snapshot, marked starting and
// dated when it was computed. It is not a reading: the pads keep what they
// hold and are told why, in words the usage widget tells apart
// (android UsageView.PROBLEM_STARTING and PROBLEM_CANNOT_START).
func TestPlanUsageStartingMeterIsAProblemNotAReading(t *testing.T) {
	old := time.Now().Add(-6 * time.Hour).UTC().Format(time.RFC3339Nano)
	cases := []struct {
		name, body, want string
	}{
		{"starting", `{"starting":true,"computed_at":"` + old + `","backends":[{"provider":"claude","windows":[{"name":"weekly","used_percent":80}]}]}`,
			"Usage meter starting."},
		{"cannot start", `{"starting":true,"replay_error":"disk I/O error","computed_at":"` + old + `","backends":[]}`,
			"Usage meter cannot start: disk I/O error."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(c.body)) }))
			defer source.Close()
			reading, err := readPlanUsage(t.Context(), source.Client(), source.URL)
			if reading != nil || err == nil {
				t.Fatalf("a starting meter read as %v, %v", reading, err)
			}
			if got := planProblem(err); got != c.want {
				t.Fatalf("problem = %q, want %q", got, c.want)
			}
			// What the widget matches on.
			prefix := "Usage meter starting"
			if c.name == "cannot start" {
				prefix = planProblemCannotStart
			}
			if !strings.HasPrefix(planProblem(err), prefix) {
				t.Fatalf("problem %q lacks the prefix %q", planProblem(err), prefix)
			}
		})
	}
	if got := planProblem(errors.New("usage plugin snapshot is stale")); got != planProblemUnavailable {
		t.Fatalf("an ordinary failure = %q", got)
	}
}

func TestPlanUsageCollectorReportsStartingThenRecovers(t *testing.T) {
	now := time.Now().UTC()
	var starting atomic.Bool
	starting.Store(true)
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if starting.Load() {
			w.Write([]byte(`{"starting":true,"computed_at":"` + now.Add(-time.Hour).Format(time.RFC3339Nano) + `","backends":[]}`))
			return
		}
		w.Write([]byte(`{"computed_at":"` + time.Now().UTC().Format(time.RFC3339Nano) + `","backends":[{"provider":"claude","windows":[{"name":"weekly"}]}]}`))
	}))
	defer source.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	shared := make(chan planUsage, 4)
	go collectPlanUsage(ctx, source.URL, func(u planUsage) { shared <- u })
	first := <-shared
	if first.reading != nil || first.problem != planProblemStarting {
		t.Fatalf("while starting: reading %v, problem %q", first.reading, first.problem)
	}
}
