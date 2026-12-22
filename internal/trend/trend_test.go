// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package trend

import (
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// mnemo's tables, as far as the count reads them.
const mnemoDDL = `
CREATE TABLE entries (id INTEGER PRIMARY KEY, session_id TEXT, type TEXT, timestamp TEXT, model_m TEXT,
  input_tokens_m INTEGER, output_tokens_m INTEGER, cache_read_tokens_m INTEGER, cache_creation_tokens_m INTEGER, message_id_m TEXT);
CREATE TABLE session_meta (session_id TEXT PRIMARY KEY, source TEXT);`

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6*math.Max(1, math.Abs(b)) }

// A Claude message written as several entries counts once; Codex turns
// count each; Grok's context snapshots are not usage; everything lands in
// its UTC hour, priced by the fixed table.
func TestTranscriptsCountEachMessageOnceAtFixedPrices(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mnemo.db")
	db, err := sqlpipe.OpenDatabase(path, mnemoDDL)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO session_meta VALUES ('c', 'claude'), ('x', 'codex'), ('g', 'grok')`)
	// One Opus 5.5 message in three entries: 1M in, 1M out, 1M read, 1M written.
	for range 3 {
		exec(`INSERT INTO entries (session_id, type, timestamp, model_m, input_tokens_m, output_tokens_m, cache_read_tokens_m, cache_creation_tokens_m, message_id_m)
			VALUES ('c', 'assistant', '2026-12-13T10:15:00.000Z', 'claude-opus-5-5', 1000000, 1000000, 1000000, 1000000, 'msg_1')`)
	}
	// Two Codex turns of 1M input and 1M output each, an hour later.
	for range 2 {
		exec(`INSERT INTO entries (session_id, type, timestamp, model_m, input_tokens_m, output_tokens_m) VALUES ('x', 'assistant', '2026-12-13T11:59:59Z', '', 1000000, 1000000)`)
	}
	// Grok: an occupancy snapshot, not usage.
	exec(`INSERT INTO entries (session_id, type, timestamp, model_m, input_tokens_m) VALUES ('g', 'assistant', '2026-12-13T11:00:00Z', 'grok-4.7', 5000000)`)
	// The next day is not this day's.
	exec(`INSERT INTO entries (session_id, type, timestamp, model_m, input_tokens_m, output_tokens_m) VALUES ('x', 'assistant', '2026-12-14T00:00:00Z', '', 7, 7)`)
	hours, err := countDay(db, time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if len(hours) != 2 {
		t.Fatalf("%d hours counted, want 2: %+v", len(hours), hours)
	}
	claude, codex := hours[0], hours[1]
	if claude.Provider != Claude || claude.Start != time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC).Unix() {
		t.Fatalf("claude's hour: %+v", claude)
	}
	if !near(claude.Tokens, 4e6) || !near(claude.Dollars, 4+20+0.2+5) {
		t.Fatalf("claude counted %v tokens and $%v, want 4M and $29.2", claude.Tokens, claude.Dollars)
	}
	if codex.Provider != Codex || codex.Start != time.Date(2026, 12, 13, 11, 0, 0, 0, time.UTC).Unix() {
		t.Fatalf("codex's hour: %+v", codex)
	}
	if !near(codex.Tokens, 4e6) || !near(codex.Dollars, 2*(codexPrice.in+codexPrice.out)) {
		t.Fatalf("codex counted %v tokens and $%v", codex.Tokens, codex.Dollars)
	}
}

// The store is only read: a collector pointed at a store that is not
// there makes no file, and says why it has no transcripts.
func TestAMissingStoreIsNotCreated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mnemo.db")
	c := New(Args{Mnemo: path})
	c.Refresh(context.Background())
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("the collector created mnemo's store")
	}
	if s := c.Snapshot(); s.Problem == "" || !s.Ready {
		t.Fatalf("snapshot: %+v", s)
	}
}

func TestCommitsAreCreditedByTheirTrailers(t *testing.T) {
	cases := map[string]string{
		"Claude Opus 5.5 <noreply@anthropic.com>": Claude,
		"Codex <codex@openai.com>":                Codex,
		"Grok <grok@x.ai>":                        Grok,
		"Cursor <cursoragent@cursor.com>":         Cursor,
		"Gemini <gemini@google.com>":              Antigravity,
		"":                                        Other,
		"Julius Marminge <j@example.com>":         Other,
	}
	for trailer, want := range cases {
		if got := providerOfTrailers(trailer); got != want {
			t.Errorf("%q credits %s, want %s", trailer, got, want)
		}
	}
}

// The owner's commits on any branch count once each, at their author hour,
// by the provider their trailer names; another author's do not count.
func TestCommitsCountOncePerHash(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	// The temporary directory's own path runs through /var, a symlink,
	// which Repos will not follow.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(base, "org", "repo")
	run := func(env []string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), env...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	owner := []string{"GIT_AUTHOR_NAME=Owner", "GIT_AUTHOR_EMAIL=owner@example.invalid", "GIT_COMMITTER_NAME=Owner", "GIT_COMMITTER_EMAIL=owner@example.invalid",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	other := []string{"GIT_AUTHOR_NAME=Other", "GIT_AUTHOR_EMAIL=other@example.invalid", "GIT_COMMITTER_NAME=Other", "GIT_COMMITTER_EMAIL=other@example.invalid",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	at := time.Now().Add(-2 * time.Hour).Truncate(time.Hour).Add(5 * time.Minute)
	stamp := func(env []string) []string {
		return append(env, "GIT_AUTHOR_DATE="+at.Format(time.RFC3339), "GIT_COMMITTER_DATE="+at.Format(time.RFC3339))
	}
	run(owner, "init", "-q", "-b", "master")
	run(stamp(owner), "commit", "-q", "--allow-empty", "-m", "one\n\nCo-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>")
	run(stamp(owner), "commit", "-q", "--allow-empty", "-m", "two\n\nCo-authored-by: Codex <codex@openai.com>")
	run(stamp(owner), "commit", "-q", "--allow-empty", "-m", "three")
	run(stamp(other), "commit", "-q", "--allow-empty", "-m", "not the owner's")
	// The same commits on a second branch are the same commits.
	run(owner, "branch", "side")
	repos := Repos(filepath.Dir(filepath.Dir(repo)))
	if len(repos) != 1 {
		t.Fatalf("found %v", repos)
	}
	c := New(Args{Repos: repos, Email: "owner@example.invalid"})
	c.Refresh(context.Background())
	s := c.Snapshot()
	if s.Problem != "" {
		t.Fatal(s.Problem)
	}
	hour := at.Unix() - at.Unix()%Hour
	for p, want := range map[string]int{Claude: 1, Codex: 1, Other: 1} {
		if got := s.Hours[Key{p, hour}].Code; got != want {
			t.Errorf("%s: %d commits, want %d", p, got, want)
		}
	}
	if len(s.Hours) != 3 {
		t.Errorf("%d provider-hours, want 3: %+v", len(s.Hours), s.Hours)
	}
	// A second refresh changes nothing, and the version stays.
	v := s.Version
	c.Refresh(context.Background())
	if c.Snapshot().Version != v {
		t.Error("an unchanged refresh moved the version")
	}
}

// A commit amended or rebased is the same commit under a new hash: git keeps
// its author time and subject. It is counted once, whether the old hash is
// still on a branch (origin's copy, before a force push) or only in the
// cache from an earlier refresh. Two commits of the same second with
// different subjects are still two.
func TestAmendedAndRebasedCommitsCountOnce(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(base, "org", "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-2 * time.Hour).Truncate(time.Hour).Add(5 * time.Minute)
	later := at.Add(10 * time.Minute)
	run := func(committed time.Time, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Owner", "GIT_AUTHOR_EMAIL=owner@example.invalid",
			"GIT_COMMITTER_NAME=Owner", "GIT_COMMITTER_EMAIL=owner@example.invalid",
			"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_DATE="+at.Format(time.RFC3339), "GIT_COMMITTER_DATE="+committed.Format(time.RFC3339))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run(at, "init", "-q", "-b", "master")
	run(at, "commit", "-q", "--allow-empty", "-m", "base")
	run(at, "checkout", "-q", "-b", "work")
	run(at, "commit", "-q", "--allow-empty", "-m", "fix\n\nCo-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>")
	c := New(Args{Repos: []string{repo}, Email: "owner@example.invalid"})
	hour := at.Unix() - at.Unix()%Hour
	count := func(when string) {
		t.Helper()
		c.Refresh(context.Background())
		s := c.Snapshot()
		if s.Problem != "" {
			t.Fatal(s.Problem)
		}
		if got := s.Hours[Key{Claude, hour}].Code; got != 1 {
			t.Errorf("%s: %d Claude commits, want 1", when, got)
		}
		if got := s.Hours[Key{Other, hour}].Code; got != 1 {
			t.Errorf("%s: %d other commits, want 1", when, got)
		}
	}
	count("before")
	// Amended: the old hash stays on a branch, as origin's copy does until a force push.
	run(at, "branch", "pushed")
	run(later, "commit", "-q", "--amend", "--allow-empty", "-m", "fix\n\nA better body.\n\nCo-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>")
	count("amended, old copy on a branch")
	// The old copy is gone from every branch; the cache still has its hash.
	run(at, "branch", "-q", "-D", "pushed")
	count("amended, old copy only in the cache")
	// Rebased onto a master that moved.
	run(at, "checkout", "-q", "master")
	run(later, "commit", "-q", "--allow-empty", "-m", "moved on")
	run(at, "checkout", "-q", "work")
	run(later.Add(time.Minute), "rebase", "-q", "--keep-empty", "master")
	c.Refresh(context.Background())
	s := c.Snapshot()
	if got := s.Hours[Key{Claude, hour}].Code; got != 1 {
		t.Errorf("rebased: %d Claude commits, want 1", got)
	}
	// "base" and "moved on" share an author second and are two commits.
	if got := s.Hours[Key{Other, hour}].Code; got != 2 {
		t.Errorf("rebased: %d other commits, want 2", got)
	}
}

// Repos never follows a symlink, at any level, nor opens a path in a
// protected place: under ~/work symlinks lead into Google Drive and other
// volumes, where a LaunchAgent's open() waits on a macOS privacy prompt.
// The stand-in for such a place here is a directory the test can see but
// Repos must never reach: every checkout behind a symlink is left out.
func TestReposStayOnLocalStorage(t *testing.T) {
	// The temporary directory's own path runs through /var, a symlink.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "work", "github.com")
	elsewhere := filepath.Join(base, "drive")
	mk := func(path string) {
		t.Helper()
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target, path string) {
		t.Helper()
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	mk(filepath.Join(root, "owner", "local", ".git"))
	mk(filepath.Join(root, "owner", "notarepo"))
	mk(filepath.Join(elsewhere, "shared", ".git"))
	mk(filepath.Join(elsewhere, "org", "inside", ".git"))
	link(filepath.Join(elsewhere, "shared"), filepath.Join(root, "owner", "linked"))
	link(filepath.Join(elsewhere, "org"), filepath.Join(root, "linkedorg"))
	mk(filepath.Join(root, "owner", "gitlink"))
	link(filepath.Join(elsewhere, "shared", ".git"), filepath.Join(root, "owner", "gitlink", ".git"))
	mk(filepath.Join(root, "owner", "borrows", ".git", "objects", "info"))
	if err := os.WriteFile(filepath.Join(root, "owner", "borrows", ".git", "objects", "info", "alternates"), []byte("/Volumes/Storage/objects\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := Repos(root, filepath.Join(base, "work", "missing"))
	want := []string{filepath.Join(root, "owner", "local")}
	if len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("Repos = %q, want %q", got, want)
	}
	// A root reached through a symlink is not looked in at all.
	link(filepath.Join(base, "work"), filepath.Join(base, "worklink"))
	if got := Repos(filepath.Join(base, "worklink", "github.com")); len(got) != 0 {
		t.Fatalf("Repos through a symlinked root = %q, want none", got)
	}
}

func TestProtectedPlacesAreKnownByName(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		"/Volumes/Storage/worktrees/x",
		filepath.Join(home, "Library", "CloudStorage", "GoogleDrive-x", "My Drive"),
		filepath.Join(home, "Library", "Mobile Documents", "com~apple~CloudDocs"),
		filepath.Join(home, "Documents", "x"),
		filepath.Join(home, "Desktop"),
		filepath.Join(home, "Downloads", "x"),
	} {
		if !Protected(p) {
			t.Errorf("Protected(%q) = false", p)
		}
	}
	for _, p := range []string{filepath.Join(home, "work", "github.com"), filepath.Join(home, ".mnemo", "mnemo.db"), "/Volumesque"} {
		if Protected(p) {
			t.Errorf("Protected(%q) = true", p)
		}
	}
}

// How far the counts reach is the last successful read of the source that is
// furthest behind: it moves on each refresh, changed counts or not, and stays
// put while a source cannot be read, so uncounted time is not read as idle.
func TestThroughIsTheOldestSourceLastRead(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(base, "repo")
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	store := filepath.Join(base, "mnemo.db")
	db, err := sqlpipe.OpenDatabase(store, mnemoDDL)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	now := time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)
	cachePath := filepath.Join(base, "cache.json")
	args := Args{Mnemo: store, Repos: []string{repo}, Email: "owner@example.invalid", Cache: cachePath, Now: func() time.Time { return now }}
	c := New(args)
	if at := c.Snapshot().Through; !at.IsZero() {
		t.Fatalf("through %v before any read", at)
	}
	through := func(want time.Time, what string) {
		t.Helper()
		if got := c.Snapshot().Through; !got.Equal(want) {
			t.Fatalf("%s: through %v, want %v", what, got, want)
		}
	}
	c.Refresh(context.Background())
	first := now
	through(first, "first refresh")
	now = now.Add(time.Hour)
	c.Refresh(context.Background())
	through(now, "a quiet hour is counted time")
	read := now
	if err := os.Rename(store, store+".away"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	c.Refresh(context.Background())
	through(read, "transcripts unreadable")
	// Both sources back, then every checkout unreadable.
	if err := os.Rename(store+".away", store); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	c.Refresh(context.Background())
	through(now, "transcripts back")
	read = now
	if err := os.RemoveAll(repo); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	c.Refresh(context.Background())
	through(read, "commits unreadable")
}
