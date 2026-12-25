// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

const (
	planUsageURL     = "http://127.0.0.1:13707/api/plan-usage"
	planUsageRefresh = 30 * time.Second
	planUsageTimeout = 4 * time.Second
	// The plugin recomputes pace once per minute, even without new readings.
	planUsageMaxAge   = 3 * time.Minute
	planUsageMaxBytes = 4 << 20
)

// The loopback HTTP reader is a temporary source until sqlpipe can relay
// the plugin's facts (sqlpipe 🎯T135). Only these fields go to the pads.
type planReading struct {
	ComputedAt time.Time `json:"computed_at"`
	Pending    bool      `json:"pending"`
	// A restarting meter serves its previous run's last snapshot, dated when it
	// was computed, marked Starting while it replays its history, and with the
	// failure on it if the replay cannot finish. It is not a reading. Omitted
	// when unset, so a revision never changes for fields that are not facts.
	Starting    bool          `json:"starting,omitempty"`
	ReplayError string        `json:"replay_error,omitempty"`
	Backends    []planBackend `json:"backends"`
}

type planBackend struct {
	Provider    string       `json:"provider"`
	DisplayName string       `json:"display_name"`
	Driver      string       `json:"driver"`
	Label       string       `json:"label"`
	Company     string       `json:"company"`
	Status      string       `json:"status"`
	Reason      string       `json:"reason"`
	Stale       bool         `json:"stale"`
	StaleReason string       `json:"stale_reason"`
	AsOf        string       `json:"success_at"`
	StaleAfter  string       `json:"stale_at"`
	Windows     []planWindow `json:"windows"`
}

// A window carries no pace or gap figure. The plugin recomputes both each
// minute from the time of day, so the replica holds the pace line they are
// read from (it changes only with the window and its burn profile) and each
// pad finds its point on it at its own clock. Not decoding them also keeps
// them out of the revision.
type planWindow struct {
	Name             string       `json:"name"`
	Model            string       `json:"model"`
	UsedPercent      *float64     `json:"used_percent"`
	RemainingPercent *float64     `json:"remaining_percent"`
	Band             string       `json:"band"`
	ResetsAt         string       `json:"resets_at"`
	LimitSeconds     float64      `json:"limit_window_seconds"`
	State            string       `json:"state"`
	Label            string       `json:"label"`
	ShortLabel       string       `json:"short_label"`
	Group            string       `json:"group"`
	History          []planSample `json:"history"`
	PaceLine         []planPace   `json:"pace_line"`
}

type planSample struct {
	At        time.Time `json:"at"`
	Remaining *float64  `json:"remaining_percent"`
	Band      string    `json:"band"`
}

type planPace struct {
	At   time.Time `json:"at"`
	Used *float64  `json:"used_percent"`
}

type planUsage struct {
	reading *planReading
	// revision covers all the facts written on a successful read.
	revision string
	// When a read fails, preserve the reading already in the database.
	problem string
	since   int64
}

// The problems recorded beside a kept reading when the meter cannot give a
// fresh one. The pads' usage widget tells the first two apart by these
// prefixes (android UsageView.PROBLEM_STARTING, PROBLEM_CANNOT_START).
const (
	planProblemUnavailable = "Usage feed unavailable."
	planProblemStarting    = "Usage meter starting."
	planProblemCannotStart = "Usage meter cannot start"
)

// meterStarting is the meter saying it is not up yet. Its snapshot is the
// previous run's, so it never replaces the reading the pads already hold.
type meterStarting struct{ replayError string }

func (e *meterStarting) Error() string {
	if e.replayError != "" {
		return "usage meter cannot start: " + e.replayError
	}
	return "usage meter is starting"
}

// planProblem is what the pads are told about a read that failed.
func planProblem(err error) string {
	var starting *meterStarting
	if errors.As(err, &starting) {
		if starting.replayError != "" {
			return planProblemCannotStart + ": " + starting.replayError + "."
		}
		return planProblemStarting
	}
	return planProblemUnavailable
}

func readPlanUsage(ctx context.Context, client *http.Client, url string) (*planReading, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("usage plugin returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, planUsageMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > planUsageMaxBytes {
		return nil, errors.New("usage plugin response is too large")
	}
	var reading planReading
	if err := json.Unmarshal(body, &reading); err != nil {
		return nil, fmt.Errorf("invalid usage plugin response: %w", err)
	}
	if reading.Starting {
		return nil, &meterStarting{replayError: reading.ReplayError}
	}
	if reading.ComputedAt.IsZero() || time.Since(reading.ComputedAt) > planUsageMaxAge {
		return nil, errors.New("usage plugin snapshot is stale")
	}
	providers := make(map[string]bool, len(reading.Backends))
	for _, b := range reading.Backends {
		if b.Provider == "" || providers[b.Provider] {
			return nil, fmt.Errorf("missing or duplicate provider %q", b.Provider)
		}
		providers[b.Provider] = true
		windows := make(map[[2]string]bool, len(b.Windows))
		for _, w := range b.Windows {
			key := [2]string{w.Name, w.Model}
			if w.Name == "" || windows[key] {
				return nil, fmt.Errorf("missing or duplicate pool %q for %s", key, b.Provider)
			}
			windows[key] = true
		}
	}
	return &reading, nil
}

// planUsageOf is a reading as the replica records it: the facts, and a
// revision that changes only when a fact does.
func planUsageOf(reading *planReading) (planUsage, error) {
	// The plugin advances its computation clock even if its displayed
	// values stayed the same. That clock isn't a pad fact.
	reading.ComputedAt = time.Time{}
	data, err := json.Marshal(reading)
	if err != nil {
		return planUsage{}, err
	}
	return planUsage{reading: reading, revision: digest(string(data))}, nil
}

// collectPlanUsage reads at startup and every interval, off the serving
// goroutines. The published state is immutable once passed to share.
func collectPlanUsage(ctx context.Context, url string, share func(planUsage)) {
	client := &http.Client{
		Timeout: planUsageTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	timer := time.NewTicker(planUsageRefresh)
	defer timer.Stop()
	var current planUsage
	for {
		if ctx.Err() != nil {
			return
		}
		reading, err := readPlanUsage(ctx, client, url)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			var next planUsage
			if next, err = planUsageOf(reading); err == nil {
				current = next
			}
		}
		if err != nil {
			// A different problem replaces the one shown, but an outage keeps
			// the time it began.
			if problem := planProblem(err); current.problem != problem {
				log.Printf("plan usage: %v", err)
				since := time.Now().UnixMilli()
				if current.problem != "" {
					since = current.since
				}
				current = planUsage{problem: problem, since: since}
			}
		}
		share(current)
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

func planTime(value string) int64 {
	t, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

// UsePlanUsage starts the limits collector for the private service.
func (s *Server) UsePlanUsage(ctx context.Context) {
	go collectPlanUsage(ctx, planUsageURL, s.sharePlanUsage)
}

// UsePlanUsage starts the same collector for a lab session. A lab may
// use a separate loopback endpoint to exercise source outages.
func (l *session) UsePlanUsage(ctx context.Context, port int) {
	url := planUsageURL
	if port != 0 {
		url = fmt.Sprintf("http://127.0.0.1:%d/api/plan-usage", port)
	}
	go collectPlanUsage(ctx, url, func(usage planUsage) {
		l.mu.Lock()
		defer l.mu.Unlock()
		if err := l.writePlanUsage(usage); err != nil {
			log.Printf("share plan usage: %v", err)
		}
	})
}

func (s *Server) sharePlanUsage(usage planUsage) {
	s.mu.Lock()
	s.planUsage = usage
	s.mu.Unlock()
	for l := range s.eachOpenSession() { // l.mu held, session open
		err := l.writePlanUsage(usage)
		if err != nil {
			log.Printf("share plan usage: %v", err)
		}
	}
}

// writePlanUsage is called under the session lock or before the session
// opens. An outage is a change to the feed, not to its last known pools.
func (l *session) writePlanUsage(usage planUsage) error {
	if l.closed || l.chat == nil || (usage.reading == nil && usage.problem == "") {
		return nil
	}
	stamp := usage.revision + usage.problem
	if l.planUsageWritten == stamp {
		return nil
	}
	err := l.chat.dashboard(func(tx *sqlpipe.Tx) error {
		if usage.problem != "" {
			return tx.Exec(`INSERT INTO usage_limit_source (pk, revision, pending, problem, problem_since) VALUES (1, '', 0, ?, ?)
				ON CONFLICT(pk) DO UPDATE SET problem = excluded.problem, problem_since = excluded.problem_since
				WHERE problem <> excluded.problem`, usage.problem, usage.since)
		}
		source, err := tx.Query("SELECT revision, problem FROM usage_limit_source WHERE pk = 1")
		if err != nil {
			return err
		}
		if len(source.Rows) > 0 && source.Rows[0][0] == usage.revision && source.Rows[0][1] == "" {
			return nil
		}
		if err := writePlanReading(tx, usage.reading); err != nil {
			return err
		}
		return tx.Exec(`INSERT INTO usage_limit_source (pk, revision, pending, problem, problem_since) VALUES (1, ?, ?, '', 0)
			ON CONFLICT(pk) DO UPDATE SET revision = excluded.revision, pending = excluded.pending, problem = '', problem_since = 0`,
			usage.revision, planFlag(usage.reading.Pending))
	})
	if err == nil {
		l.planUsageWritten = stamp
	}
	return err
}

func planFlag(value bool) int {
	if value {
		return 1
	}
	return 0
}

func writePlanReading(tx *sqlpipe.Tx, reading *planReading) error {
	// While the plugin starts up it can report no providers yet. Keep the
	// last pools visible as last known until it has a complete reading.
	if reading.Pending && len(reading.Backends) == 0 {
		return nil
	}
	// Reset membership only for facts absent from the new reading. Retain
	// their identities so a reappearing pool cannot move to a new rowid.
	keys := make([][3]string, 0)
	ids := make([]string, 0, len(reading.Backends))
	for i, b := range reading.Backends {
		ids = append(ids, b.Provider)
		if err := tx.Exec(`INSERT INTO usage_limit_backend
			(provider, active, ord, display_name, driver, label, company, status, reason, stale, stale_reason, as_of, stale_after)
			VALUES (?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(provider) DO UPDATE SET
				(active, ord, display_name, driver, label, company, status, reason, stale, stale_reason, as_of, stale_after) =
				(excluded.active, excluded.ord, excluded.display_name, excluded.driver, excluded.label, excluded.company, excluded.status, excluded.reason, excluded.stale, excluded.stale_reason, excluded.as_of, excluded.stale_after)
			WHERE (active, ord, display_name, driver, label, company, status, reason, stale, stale_reason, as_of, stale_after) IS NOT
				(excluded.active, excluded.ord, excluded.display_name, excluded.driver, excluded.label, excluded.company, excluded.status, excluded.reason, excluded.stale, excluded.stale_reason, excluded.as_of, excluded.stale_after)`,
			b.Provider, i, b.DisplayName, b.Driver, b.Label, b.Company, b.Status, b.Reason, planFlag(b.Stale),
			b.StaleReason, planTime(b.AsOf), planTime(b.StaleAfter)); err != nil {
			return err
		}
		for j, w := range b.Windows {
			keys = append(keys, [3]string{b.Provider, w.Name, w.Model})
			if err := writePlanWindow(tx, b.Provider, j, w); err != nil {
				return err
			}
		}
	}
	// These keys contain only strings, so encoding cannot fail.
	backendKeys, _ := json.Marshal(ids)
	windowKeys, _ := json.Marshal(keys)
	if err := tx.Exec(`UPDATE usage_limit_backend SET active = 0
		WHERE active = 1 AND provider NOT IN (SELECT value FROM json_each(?))`, string(backendKeys)); err != nil {
		return err
	}
	return tx.Exec(`UPDATE usage_limit SET active = 0 WHERE active = 1 AND (provider, name, model) NOT IN
		(SELECT value ->> 0, value ->> 1, value ->> 2 FROM json_each(?))`, string(windowKeys))
}

func writePlanWindow(tx *sqlpipe.Tx, provider string, ord int, w planWindow) error {
	history := make([][3]any, 0, len(w.History))
	for _, point := range w.History {
		if point.Remaining != nil && !point.At.IsZero() {
			history = append(history, [3]any{point.At.UnixMilli(), 100 - *point.Remaining, point.Band})
		}
	}
	pace := make([][2]any, 0, len(w.PaceLine))
	for _, point := range w.PaceLine {
		if point.Used != nil && !point.At.IsZero() {
			pace = append(pace, [2]any{point.At.UnixMilli(), *point.Used})
		}
	}
	historyJSON, err := json.Marshal(history)
	if err != nil {
		return err
	}
	paceJSON, err := json.Marshal(pace)
	if err != nil {
		return err
	}
	return tx.Exec(`INSERT INTO usage_limit
		(provider, name, model, active, ord, used_percent, remaining_percent, band, resets_at, limit_seconds, state, label, short_label, family, history, pace_line)
		VALUES (?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(provider, name, model) DO UPDATE SET
			(active, ord, used_percent, remaining_percent, band, resets_at, limit_seconds, pace_percent, gap_percent, state, label, short_label, family, history, pace_line) =
			(excluded.active, excluded.ord, excluded.used_percent, excluded.remaining_percent, excluded.band, excluded.resets_at, excluded.limit_seconds, NULL, NULL, excluded.state, excluded.label, excluded.short_label, excluded.family, excluded.history, excluded.pace_line)
		WHERE (active, ord, used_percent, remaining_percent, band, resets_at, limit_seconds, pace_percent, gap_percent, state, label, short_label, family, history, pace_line) IS NOT
			(excluded.active, excluded.ord, excluded.used_percent, excluded.remaining_percent, excluded.band, excluded.resets_at, excluded.limit_seconds, NULL, NULL, excluded.state, excluded.label, excluded.short_label, excluded.family, excluded.history, excluded.pace_line)`,
		provider, w.Name, w.Model, ord, planPercent(w.UsedPercent), planPercent(w.RemainingPercent), w.Band, planTime(w.ResetsAt),
		w.LimitSeconds, w.State, w.Label, w.ShortLabel, w.Group,
		string(historyJSON), string(paceJSON))
}

func planPercent(value *float64) any {
	if value == nil {
		return nil
	}
	return *value
}
