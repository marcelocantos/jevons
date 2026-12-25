// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/marcelocantos/jevons/internal/trend"
	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// The year-long usage trend (🎯T1469) reaches the pads as rows of each chat
// database: usage_trend, one row per provider and interval, and
// usage_trend_source. The collector counts; this file shapes its counts
// into intervals and writes only the rows that changed. The pad smooths
// and draws them.

// hourlyDays is how many local days, today included, are kept by the hour;
// before them the trend is kept by the local day. The chart's last hour is
// its finest unit and a log axis gives the last fortnight most of its width.
const hourlyDays = 14

// trendRefresh is how often the collector reads its sources again.
const trendRefresh = 5 * time.Minute

// gitConfigDeadline bounds asking git for the owner's commit email.
const gitConfigDeadline = 10 * time.Second

type trendKey struct {
	provider       string
	start, seconds int64
}

// hourlyFrom is the first second of the oldest local day kept by the hour.
func hourlyFrom(now time.Time) int64 {
	y, m, d := now.Date()
	return time.Date(y, m, d-(hourlyDays-1), 0, 0, 0, 0, now.Location()).Unix()
}

// trendRows shapes hourly counts into the rows the pads hold: hours from
// `from` on, local days before it.
func trendRows(hours map[trend.Key]trend.Usage, from int64, loc *time.Location) map[trendKey]trend.Usage {
	out := map[trendKey]trend.Usage{}
	for k, u := range hours {
		key := trendKey{k.Provider, k.Start, trend.Hour}
		if k.Start < from {
			t := time.Unix(k.Start, 0).In(loc)
			y, m, d := t.Date()
			day := time.Date(y, m, d, 0, 0, 0, 0, loc)
			key = trendKey{k.Provider, day.Unix(), day.AddDate(0, 0, 1).Unix() - day.Unix()}
		}
		sum := out[key]
		sum.Dollars += u.Dollars
		sum.Tokens += u.Tokens
		sum.Code += u.Code
		out[key] = sum
	}
	return out
}

// sameUsage compares two counts as the chart would: dollars to the cent and
// tokens to the token, so a rounding difference rewrites no row.
func sameUsage(a, b trend.Usage) bool {
	return int64(a.Dollars*100+0.5) == int64(b.Dollars*100+0.5) && int64(a.Tokens+0.5) == int64(b.Tokens+0.5) && a.Code == b.Code
}

// shareUsageTrend writes the trend into this pad's chat database when the
// counts or the hourly boundary moved. The caller holds l.mu.
func (l *session) shareUsageTrend() error {
	if l.trend == nil || l.chat == nil || !l.hasTable(l.chat, "usage_trend") || !l.hasTable(l.chat, "usage_trend_source") {
		return nil
	}
	snap := l.trend.Snapshot()
	now := time.Now()
	from := hourlyFrom(now)
	// How far the counts reach moves on each refresh, changed counts or not:
	// a pad must not read an uncounted span as an idle one.
	var through int64
	if !snap.Through.IsZero() {
		through = snap.Through.Unix()
	}
	stamp := fmt.Sprint(snap.Version, "|", from, "|", snap.Ready, "|", snap.Problem, "|", through)
	if stamp == l.trendWritten {
		return nil
	}
	want := trendRows(snap.Hours, from, now.Location())
	missing, err := json.Marshal(trend.Missing)
	if err != nil {
		return err
	}
	err = l.chat.dashboard(func(tx *sqlpipe.Tx) error {
		have := map[trendKey]trend.Usage{}
		for r := range tx.Rows("SELECT provider, start, seconds, dollars, tokens, code FROM usage_trend") {
			if err := r.Err(); err != nil {
				return err
			}
			have[trendKey{r.Text(0), r.Int64(1), r.Int64(2)}] = trend.Usage{Dollars: r.Float64(3), Tokens: r.Float64(4), Code: int(r.Int64(5))}
		}
		for k := range have {
			if _, ok := want[k]; !ok {
				if err := tx.Exec("DELETE FROM usage_trend WHERE provider = ? AND start = ? AND seconds = ?", k.provider, k.start, k.seconds); err != nil {
					return err
				}
			}
		}
		for k, u := range want {
			if old, ok := have[k]; ok && sameUsage(old, u) {
				continue
			}
			// An interval keeps its row: the upsert updates it in place.
			if err := tx.Exec(`INSERT INTO usage_trend (provider, start, seconds, dollars, tokens, code) VALUES (?, ?, ?, ?, ?, ?)
				ON CONFLICT(provider, start, seconds) DO UPDATE SET dollars = excluded.dollars, tokens = excluded.tokens, code = excluded.code`,
				k.provider, k.start, k.seconds, float64(int64(u.Dollars*100+0.5))/100, float64(int64(u.Tokens+0.5)), u.Code); err != nil {
				return err
			}
		}
		ready := 0
		if snap.Ready {
			ready = 1
		}
		return tx.Exec(`INSERT INTO usage_trend_source (pk, ready, version, updated_at, hourly_from, missing, problem) VALUES (1, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(pk) DO UPDATE SET ready = excluded.ready, version = excluded.version, updated_at = excluded.updated_at,
			hourly_from = excluded.hourly_from, missing = excluded.missing, problem = excluded.problem`,
			ready, snap.Version, through, from, string(missing), snap.Problem)
	})
	if err != nil {
		return err
	}
	l.trendWritten = stamp
	return nil
}

// NewUsageTrend makes the collector that counts the owner's own usage:
// mnemo's store under home, read only; the git checkouts under
// ~/work/github.com and ~/work/bitbucket.org; and the owner's commit email
// from git's global configuration. cache is where its counts are kept
// between restarts ("" keeps them in memory).
func NewUsageTrend(cache string) (*trend.Collector, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitConfigDeadline)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "config", "--global", "--no-includes", "user.email").Output()
	if err != nil {
		return nil, fmt.Errorf("the owner's commit email: %w", err)
	}
	work := filepath.Join(home, "work")
	return trend.New(trend.Args{
		Mnemo: filepath.Join(home, ".mnemo", "mnemo.db"),
		Repos: trend.Repos(filepath.Join(work, "github.com"), filepath.Join(work, "bitbucket.org")),
		Email: strings.TrimSpace(string(out)),
		Cache: cache,
	}), nil
}

// findUsageTrend finds the trend's sources; tests stand in for it.
var findUsageTrend = NewUsageTrend

// UseUsageTrend counts the owner's usage in the background, until ctx ends,
// and gives it to every pad. Nothing in it runs on the caller's goroutine,
// so no fault or delay in finding the sources (git, mnemo, the cache) can
// hold up the service it adorns.
func (s *Server) UseUsageTrend(ctx context.Context) {
	go func() {
		c, err := findUsageTrend(filepath.Join(s.registry.Root, "usage-trend.json"))
		if err != nil {
			log.Printf("usage trend: %v", err)
			return
		}
		log.Printf("usage trend: counting %s", c.Describe())
		s.mu.Lock()
		s.trend = c
		s.mu.Unlock()
		// The trend is written to every pad's database when it changes:
		// now, as "still counting" (and what the cache already holds), and
		// after each refresh. A session opened later is brought up to date
		// as it opens (newSession).
		// The first count's end is logged, so a start that never finishes
		// counting is visible (notes/log-gaps-2026-12-18.md item 13).
		counting := time.Now()
		var counted sync.Once
		c.OnRefresh(func() {
			counted.Do(func() {
				log.Printf("usage trend: first count done in %s", time.Since(counting).Round(time.Millisecond))
			})
			s.shareUsageTrend()
		})
		s.shareUsageTrend()
		c.Run(ctx, trendRefresh)
	}()
}

// shareUsageTrend writes the trend as it stands to the database of every
// open session. A fault is logged: the trend is an adornment.
func (s *Server) shareUsageTrend() {
	s.mu.Lock()
	c := s.trend
	s.mu.Unlock()
	for l := range s.eachOpenSession() { // l.mu held, session open
		l.trend = c
		err := l.shareUsageTrend()
		if err != nil {
			log.Printf("usage trend: %v", err)
		}
	}
}

// UseUsageTrend gives the lab the owner's real usage trend, counted from
// mnemo and git read only, cached under the lab's home.
func (l *session) UseUsageTrend(ctx context.Context, home string) error {
	c, err := NewUsageTrend(filepath.Join(home, "usage-trend.json"))
	if err != nil {
		return err
	}
	share := func() {
		l.mu.Lock()
		err := l.shareUsageTrend()
		l.mu.Unlock()
		if err != nil {
			log.Printf("usage trend: %v", err)
		}
	}
	l.mu.Lock()
	l.trend = c
	l.mu.Unlock()
	c.OnRefresh(share)
	share()
	go c.Run(ctx, trendRefresh)
	return nil
}

// openSessions is every session the service has now, in no order. It is a
// snapshot: a session in it may be closed before it is used (its device was
// revoked), so nothing outside eachOpenSession uses it.
func (s *Server) openSessions() []*session {
	s.mu.Lock()
	defer s.mu.Unlock()
	sessions := make([]*session, 0, len(s.sessions))
	for _, l := range s.sessions {
		sessions = append(sessions, l)
	}
	return sessions
}

// sessionOf is the open session of a device, or nil: none made, or one that
// was closed and is still in the map (the window before dropRevoked removes
// it). It takes s.mu itself and none of the session's locks (the voice paths
// must not wait on them), so it reads gone, which Close sets with closed. The
// session may be closed straight after, so a caller that uses more than its
// lock-free fields takes its lock and checks closed (lockOpen) as ever.
func (s *Server) sessionOf(id string) *session {
	s.mu.Lock()
	l := s.sessions[id]
	s.mu.Unlock()
	if l == nil || l.gone.Load() {
		return nil
	}
	return l
}

// hasSession says whether the map holds a session for the device, closed or
// not, with s.mu held by the caller: a route that must not make a second
// writer of the device's files asks it under the lock that makes sessions.
func (s *Server) hasSession(id string) bool { return s.sessions[id] != nil }

// eachOpenSession yields each open session with its lock held (l.mu), and
// skips one that was closed after the snapshot was taken. This is the only
// way to reach every session: the loop body runs under the lock, so Close
// (which takes it) cannot free the databases under it.
func (s *Server) eachOpenSession() iter.Seq[*session] {
	return func(yield func(*session) bool) {
		for _, l := range s.openSessions() {
			if !l.lockOpen(&l.mu) {
				continue
			}
			more := yield(l)
			l.mu.Unlock()
			if !more {
				return
			}
		}
	}
}
