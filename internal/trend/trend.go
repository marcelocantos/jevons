// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Package trend gathers how much work each AI provider did, hour by hour,
// over the last year (🎯T1469): API-equivalent dollars and tokens from the
// transcripts mnemo indexes, and code volume from the owner's commits.
//
// Trends matter more than exact figures (the owner, 2026-12-15), so every
// figure is computed the same way for the whole year: one fixed price table,
// one deduplication rule, one commit rule. The pad draws the chart; this
// package only counts.
package trend

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// Span is how far back the trend reaches.
const Span = 366 * 24 * time.Hour

// Hour is one bucket's length.
const Hour int64 = 3600

// A day of transcripts is counted again until this long after it ended, so
// late ingestion by mnemo is still caught; after that it is settled.
const settleAfter = 6 * time.Hour

// Commits are read again this far back on each refresh.
const commitOverlap = 3 * 24 * time.Hour

// Pause between days of the year-long first scan, so mnemo's store is
// read gently.
const scanPause = 50 * time.Millisecond

// gitDeadline bounds each git call: a checkout that cannot answer in time
// is counted as unreadable, and the rest are counted without it.
const gitDeadline = 2 * time.Minute

// cacheVersion changes whenever the counting rules change, so a cache
// counted by older rules is thrown away and the year counted again.
// 2: commits are known by author time and subject, not by hash.
const cacheVersion = 2

// Providers, as the pad names and colours them.
const (
	Claude      = "claude"
	Codex       = "codex"
	Grok        = "grok"
	Cursor      = "cursor"
	Antigravity = "antigravity"
	// Other is code with no co-author trailer naming a provider.
	Other = "other"
)

// Measures, as the pad toggles them.
const (
	Dollars = "dollars"
	Tokens  = "tokens"
	Code    = "code"
)

// Usage is what one provider did in one hour.
type Usage struct {
	Dollars float64 `json:"d,omitempty"`
	Tokens  float64 `json:"t,omitempty"`
	Code    int     `json:"c,omitempty"`
}

func (u *Usage) add(o Usage) {
	u.Dollars += o.Dollars
	u.Tokens += o.Tokens
	u.Code += o.Code
}

// Key names one provider's hour: Start is the hour's first second, UTC.
type Key struct {
	Provider string
	Start    int64
}

// Missing lists, per measure, the providers whose transcripts do not carry
// what that measure needs, so the pad marks them missing instead of zero.
// mnemo keeps no per-turn token counts for Grok or Cursor sessions: Grok's
// are context-occupancy snapshots and Cursor's have none.
var Missing = map[string][]string{
	Dollars: {Grok, Cursor},
	Tokens:  {Grok, Cursor},
}

// Snapshot is the collector's whole state at one moment.
type Snapshot struct {
	Version   int
	Hours     map[Key]Usage
	UpdatedAt time.Time
	// Through is how far the counts reach: the start of the last read that
	// succeeded, of whichever source is furthest behind. Time after it is
	// not counted yet, which is not the same as idle. Zero is unknown.
	Through time.Time
	// Ready is false until the first year-long scan has finished.
	Ready bool
	// Problem says why the last refresh could not read a source, or "".
	Problem string
}

// Args configures a Collector.
type Args struct {
	// Mnemo is mnemo's store, read only, never written.
	Mnemo string
	// Repos are the git checkouts whose commits are counted.
	Repos []string
	// Email is the owner's commit email.
	Email string
	// Cache is where the counted year is kept between restarts; "" keeps
	// it in memory.
	Cache string
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// Collector counts, and keeps the counts current.
type Collector struct {
	args Args
	mu   sync.Mutex
	c    cache
	// version moves whenever Hours changes.
	version int
	ready   bool
	problem string
	updated time.Time
	// onRefresh is called after each refresh (OnRefresh).
	onRefresh func()
}

// The cache: transcript days by UTC date, and commits by commitKey.
type cache struct {
	Version int                   `json:"version"`
	Days    map[string]*dayCount  `json:"days"`
	Commits map[string]commitInfo `json:"commits"`
	// CommitsTo is when commits were last read up to.
	CommitsTo int64 `json:"commits_to"`
	// TranscriptsTo and CommitsRead are when each source was last read
	// with success (Snapshot.Through).
	TranscriptsTo int64 `json:"transcripts_to,omitempty"`
	CommitsRead   int64 `json:"commits_read,omitempty"`
}

type dayCount struct {
	Scanned int64        `json:"scanned"`
	Hours   []hourAmount `json:"hours"`
}

type hourAmount struct {
	Provider string  `json:"p"`
	Start    int64   `json:"h"`
	Dollars  float64 `json:"d"`
	Tokens   float64 `json:"t"`
}

type commitInfo struct {
	At       int64  `json:"at"`
	Provider string `json:"p"`
}

// New makes a collector and reads its cache. It reads no source yet.
func New(args Args) *Collector {
	if args.Now == nil {
		args.Now = time.Now
	}
	c := &Collector{args: args}
	c.c = cache{Version: cacheVersion, Days: map[string]*dayCount{}, Commits: map[string]commitInfo{}}
	if args.Cache != "" {
		if b, err := os.ReadFile(args.Cache); err == nil {
			var had cache
			if json.Unmarshal(b, &had) == nil && had.Version == cacheVersion && had.Days != nil && had.Commits != nil {
				c.c = had
			}
		}
	}
	return c
}

// OnRefresh has f called after every refresh, outside the collector's
// lock: the moment its counts may have changed. The service writes them
// to the pads' databases then (sqlpipe is shared state: the trend is
// written when it changes, never when a pad happens to sync).
func (c *Collector) OnRefresh(f func()) {
	c.mu.Lock()
	c.onRefresh = f
	c.mu.Unlock()
}

// Describe says what the collector reads, for the service's log.
func (c *Collector) Describe() string {
	return fmt.Sprintf("transcripts in %s and the commits of %d local checkouts", c.args.Mnemo, len(c.args.Repos))
}

// Snapshot returns the counts as they stand, every provider's hours.
func (c *Collector) Snapshot() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	hours := map[Key]Usage{}
	since := c.args.Now().Add(-Span).Unix()
	for _, d := range c.c.Days {
		for _, h := range d.Hours {
			if h.Start < since {
				continue
			}
			k := Key{h.Provider, h.Start}
			u := hours[k]
			u.add(Usage{Dollars: h.Dollars, Tokens: h.Tokens})
			hours[k] = u
		}
	}
	for _, ci := range c.c.Commits {
		if ci.At < since {
			continue
		}
		k := Key{ci.Provider, ci.At - ci.At%Hour}
		u := hours[k]
		u.Code++
		hours[k] = u
	}
	return Snapshot{Version: c.version, Hours: hours, UpdatedAt: c.updated, Through: c.through(), Ready: c.ready, Problem: c.problem}
}

// through is Snapshot.Through; the caller holds c.mu. A source this
// collector was not given, or has never read, sets no limit: the latter
// is named in Problem.
func (c *Collector) through() time.Time {
	var oldest int64
	for _, at := range []int64{c.c.TranscriptsTo, c.c.CommitsRead} {
		if at > 0 && (oldest == 0 || at < oldest) {
			oldest = at
		}
	}
	if oldest == 0 {
		return time.Time{}
	}
	return time.Unix(oldest, 0)
}

// Run refreshes the counts every interval until ctx ends. The first
// refresh counts the whole year not already in the cache.
func (c *Collector) Run(ctx context.Context, interval time.Duration) {
	for {
		c.Refresh(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// Refresh reads what changed in each source since the last refresh. A
// source that cannot be read leaves its counts as they were and says why.
func (c *Collector) Refresh(ctx context.Context) {
	var problems []string
	changed := false
	started := c.args.Now().Unix()
	if moved, err := c.refreshTranscripts(ctx); err != nil {
		problems = append(problems, "transcripts: "+err.Error())
	} else {
		changed = changed || moved
		if c.args.Mnemo != "" {
			c.mu.Lock()
			c.c.TranscriptsTo = started
			c.mu.Unlock()
		}
	}
	if moved, err := c.refreshCommits(ctx); err != nil {
		problems = append(problems, "commits: "+err.Error())
	} else if moved {
		changed = true
	}
	c.mu.Lock()
	if changed || !c.ready {
		c.version++
	}
	c.ready = true
	c.problem = strings.Join(problems, "; ")
	c.updated = c.args.Now()
	snapshot := c.c
	b, err := json.Marshal(snapshot)
	then := c.onRefresh
	c.mu.Unlock()
	if c.args.Cache != "" && changed && err == nil {
		_ = writeFile(c.args.Cache, b)
	}
	if then != nil {
		then()
	}
}

func writeFile(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".trend-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Close()
	} else {
		_ = f.Close()
	}
	if err != nil {
		return err
	}
	if err := os.Chmod(f.Name(), 0o600); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Transcripts: each UTC day not yet settled is counted afresh from mnemo.
func (c *Collector) refreshTranscripts(ctx context.Context) (bool, error) {
	if c.args.Mnemo == "" {
		return false, nil
	}
	// Only a store on local storage, reached without a symlink: anywhere
	// else could raise a privacy prompt (see Repos). And opening a missing
	// path would create it.
	if !LocalDir(filepath.Dir(c.args.Mnemo)) {
		return false, errors.New("mnemo's store is not on local storage")
	}
	if fi, err := os.Lstat(c.args.Mnemo); err != nil || !fi.Mode().IsRegular() {
		return false, errors.New("mnemo's store is not there")
	}
	db, err := sqlpipe.OpenDatabase(c.args.Mnemo)
	if err != nil {
		return false, err
	}
	defer db.Close()
	// This connection only reads: mnemo's store is mnemo's.
	if err := db.Exec("PRAGMA query_only = 1"); err != nil {
		return false, err
	}
	if err := db.Exec("PRAGMA busy_timeout = 5000"); err != nil {
		return false, err
	}
	now := c.args.Now().UTC()
	first := now.Add(-Span).Truncate(24 * time.Hour)
	changed := false
	for day := first; !day.After(now); day = day.Add(24 * time.Hour) {
		if ctx.Err() != nil {
			return changed, ctx.Err()
		}
		name := day.Format("2006-01-02")
		c.mu.Lock()
		have := c.c.Days[name]
		c.mu.Unlock()
		end := day.Add(24 * time.Hour)
		if have != nil && time.Unix(have.Scanned, 0).After(end.Add(settleAfter)) {
			continue
		}
		hours, err := countDay(db, day)
		if err != nil {
			return changed, err
		}
		c.mu.Lock()
		if have == nil || !sameHours(have.Hours, hours) {
			changed = true
		}
		c.c.Days[name] = &dayCount{Scanned: c.args.Now().Unix(), Hours: hours}
		c.mu.Unlock()
		if have == nil {
			time.Sleep(scanPause)
		}
	}
	// Days older than the span are dropped.
	c.mu.Lock()
	for name := range c.c.Days {
		if name < first.Format("2006-01-02") {
			delete(c.c.Days, name)
			changed = true
		}
	}
	c.mu.Unlock()
	return changed, nil
}

func sameHours(a, b []hourAmount) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// One day's transcripts, per provider and UTC hour. A Claude message is
// written as several entries that repeat its usage, so each message counts
// once (mnemo's token-cost specification, §5). Entries without a message id
// count once each. Only Claude and Codex sessions carry per-turn token
// counts (see Missing).
const dayQuery = `
SELECT source, h, model, SUM(i), SUM(o), SUM(cr), SUM(cc) FROM (
  SELECT COALESCE(sm.source, 'claude') AS source,
         substr(e.timestamp, 1, 13) AS h,
         COALESCE(e.model_m, '') AS model,
         MAX(COALESCE(e.input_tokens_m, 0)) AS i,
         MAX(COALESCE(e.output_tokens_m, 0)) AS o,
         MAX(COALESCE(e.cache_read_tokens_m, 0)) AS cr,
         MAX(COALESCE(e.cache_creation_tokens_m, 0)) AS cc
  FROM entries e LEFT JOIN session_meta sm ON sm.session_id = e.session_id
  WHERE e.type = 'assistant' AND e.timestamp >= ? AND e.timestamp < ?
    AND (e.input_tokens_m IS NOT NULL OR e.output_tokens_m IS NOT NULL)
  GROUP BY COALESCE(NULLIF(e.message_id_m, ''), 'row' || e.id)
) GROUP BY source, h, model`

func countDay(db *sqlpipe.Database, day time.Time) ([]hourAmount, error) {
	from, to := day.Format("2006-01-02"), day.Add(24*time.Hour).Format("2006-01-02")
	sums := map[Key]*hourAmount{}
	for r := range db.Rows(dayQuery, from, to) {
		if err := r.Err(); err != nil {
			return nil, err
		}
		source, hour, model := r.Text(0), r.Text(1), r.Text(2)
		provider := ""
		switch source {
		case "claude":
			provider = Claude
		case "codex":
			provider = Codex
		default:
			continue
		}
		at, err := time.ParseInLocation("2006-01-02T15", hour, time.UTC)
		if err != nil {
			continue
		}
		in, out, read, write := r.Float64(3), r.Float64(4), r.Float64(5), r.Float64(6)
		price := priceOf(provider, model)
		k := Key{provider, at.Unix()}
		a := sums[k]
		if a == nil {
			a = &hourAmount{Provider: provider, Start: at.Unix()}
			sums[k] = a
		}
		a.Tokens += in + out + read + write
		a.Dollars += (in*price.in + out*price.out + read*price.read + write*price.write) / 1e6
	}
	out := make([]hourAmount, 0, len(sums))
	for _, a := range sums {
		out = append(out, *a)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Start != out[j].Start {
			return out[i].Start < out[j].Start
		}
		return out[i].Provider < out[j].Provider
	})
	return out, nil
}

// Commits: the owner's commits on any local branch or origin's, each counted
// once however many checkouts hold it and however often it was amended or
// rebased, at its author time, by the provider its co-author trailer names. This is GitHub's contribution measure
// without its default-branch limit: much of the work lives on
// integration branches before it reaches master.
func (c *Collector) refreshCommits(ctx context.Context) (bool, error) {
	if c.args.Email == "" || len(c.args.Repos) == 0 {
		return false, nil
	}
	now := c.args.Now()
	c.mu.Lock()
	since := time.Unix(c.c.CommitsTo, 0).Add(-commitOverlap)
	c.mu.Unlock()
	if oldest := now.Add(-Span); since.Before(oldest) {
		since = oldest
	}
	found := map[string]commitInfo{}
	var failed []string
	for _, repo := range c.args.Repos {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if err := readCommits(ctx, repo, c.args.Email, since, found); err != nil {
			failed = append(failed, filepath.Base(repo))
		}
	}
	changed := false
	c.mu.Lock()
	for key, ci := range found {
		if have, ok := c.c.Commits[key]; !ok || have != ci {
			c.c.Commits[key] = ci
			changed = true
		}
	}
	oldest := now.Add(-Span).Unix()
	for key, ci := range c.c.Commits {
		if ci.At < oldest {
			delete(c.c.Commits, key)
			changed = true
		}
	}
	c.c.CommitsTo = now.Unix()
	// One unreadable checkout is named in Problem and does not hold the
	// whole trend back; none readable does.
	if len(failed) < len(c.args.Repos) {
		c.c.CommitsRead = now.Unix()
	}
	c.mu.Unlock()
	if len(failed) > 0 {
		return changed, fmt.Errorf("could not read %d checkouts (%s)", len(failed), strings.Join(failed, ", "))
	}
	return changed, nil
}

func readCommits(ctx context.Context, repo, email string, since time.Time, into map[string]commitInfo) error {
	// Discovery runs once, but a checkout may move between refreshes.
	if !LocalDir(filepath.Join(repo, ".git")) || borrowsProtected(repo) {
		return errors.New("checkout is no longer local")
	}
	ctx, cancel := context.WithTimeout(ctx, gitDeadline)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", repo, "log", "--branches", "--remotes=origin",
		"--since="+strconv.FormatInt(since.Unix(), 10), "--author="+email,
		"--format=%at%x1e%s%x1e%(trailers:key=Co-authored-by,valueonly,separator=%x1f)")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.Output()
	if err != nil {
		return err
	}
	for line := range strings.SplitSeq(string(out), "\n") {
		parts := strings.SplitN(line, "\x1e", 3)
		if len(parts) < 2 {
			continue
		}
		at, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil {
			continue
		}
		trailers := ""
		if len(parts) == 3 {
			trailers = parts[2]
		}
		into[commitKey(at, parts[1])] = commitInfo{At: at, Provider: providerOfTrailers(trailers)}
	}
	return nil
}

// commitKey is what makes two commits the same work: amend, rebase and
// cherry-pick keep the author time and the subject and change the hash, so
// a hash counted every version of a commit that was amended or rebased (its
// old hash stays on origin's branch until a force push, and in the cache
// after that). Two commits of the same second with different subjects stay
// two. The subject is kept only as a digest.
func commitKey(at int64, subject string) string {
	sum := sha256.Sum256([]byte(subject))
	return strconv.FormatInt(at, 10) + ":" + hex.EncodeToString(sum[:8])
}

// providerOfTrailers names the provider a commit's co-author trailers credit.
func providerOfTrailers(trailers string) string {
	t := strings.ToLower(trailers)
	switch {
	case strings.Contains(t, "claude"):
		return Claude
	case strings.Contains(t, "codex"), strings.Contains(t, "openai"), strings.Contains(t, "gpt"):
		return Codex
	case strings.Contains(t, "grok"):
		return Grok
	case strings.Contains(t, "cursor"):
		return Cursor
	case strings.Contains(t, "gemini"), strings.Contains(t, "antigravity"):
		return Antigravity
	}
	return Other
}

// Repos finds the git checkouts under the given roots, two levels down
// (<root>/<org>/<repo>), main checkouts only: a linked worktree shares its
// repository's commits.
//
// It looks only at local storage the service may read without asking
// anyone. A symlink is never followed, at any level: under ~/work they lead
// into Google Drive and other volumes, and opening a path there from a
// LaunchAgent raises a macOS privacy prompt and blocks until someone answers
// it (🎯T1469: the service hung at start-up this way). Paths in protected
// places (see Protected) are skipped by name, without being opened.
func Repos(roots ...string) []string {
	var out []string
	for _, root := range roots {
		if !LocalDir(root) {
			continue
		}
		orgs, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, org := range orgs {
			// ReadDir's entry types come from the directory itself: a symlink
			// is a symlink here, not the directory it leads to.
			if !org.IsDir() {
				continue
			}
			orgDir := filepath.Join(root, org.Name())
			repos, err := os.ReadDir(orgDir)
			if err != nil {
				continue
			}
			for _, repo := range repos {
				if !repo.IsDir() {
					continue
				}
				dir := filepath.Join(orgDir, repo.Name())
				if fi, err := os.Lstat(filepath.Join(dir, ".git")); err != nil || !fi.IsDir() {
					continue
				}
				if borrowsProtected(dir) {
					continue
				}
				out = append(out, dir)
			}
		}
	}
	sort.Strings(out)
	return out
}

// Protected reports whether path is somewhere macOS guards behind a privacy
// prompt for a background process, or on another volume: cloud storage
// (Google Drive, iCloud), Documents, Desktop, Downloads, /Volumes. Judged
// by name alone, without touching the path.
func Protected(path string) bool {
	path = strings.ToLower(filepath.Clean(path))
	path = strings.TrimPrefix(path, "/system/volumes/data")
	under := func(dir string) bool {
		dir = strings.ToLower(dir)
		return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
	}
	if under("/Volumes") {
		return true
	}
	if home, err := os.UserHomeDir(); err == nil {
		for _, d := range []string{"Library/CloudStorage", "Library/Mobile Documents", "Documents", "Desktop", "Downloads"} {
			if under(filepath.Join(home, d)) {
				return true
			}
		}
	}
	return false
}

// LocalDir reports whether path is a real directory reached through real
// directories alone, in no protected place: each step from the root is
// examined with Lstat, so no symlink along the way is followed.
func LocalDir(path string) bool {
	if !filepath.IsAbs(path) || Protected(path) {
		return false
	}
	path = filepath.Clean(path)
	// macOS gives programs /var/folders/... temporary directories. Accept
	// only the system aliases with their exact local destinations.
	for _, alias := range []string{"/var", "/tmp"} {
		if path == alias || strings.HasPrefix(path, alias+"/") {
			if target, err := os.Readlink(alias); err == nil && target == "private"+alias {
				path = "/private" + path
			}
		}
	}
	at := string(filepath.Separator)
	for _, part := range strings.Split(strings.TrimPrefix(path, at), string(filepath.Separator)) {
		if part == "" {
			continue
		}
		at = filepath.Join(at, part)
		fi, err := os.Lstat(at)
		if err != nil || !fi.IsDir() {
			return false
		}
	}
	return true
}

// Do not let Git follow a second object store or a symlink on its way
// to the alternates file. Alternates can themselves have alternates.
func borrowsProtected(repo string) bool {
	path := filepath.Join(repo, ".git")
	for _, name := range []string{"objects", "info", "alternates"} {
		path = filepath.Join(path, name)
		fi, err := os.Lstat(path)
		if os.IsNotExist(err) {
			return false
		}
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			return true
		}
		if name == "alternates" {
			return !fi.Mode().IsRegular() || fi.Size() != 0
		}
	}
	return false
}
