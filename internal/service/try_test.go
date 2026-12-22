// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTrialBuilds(t *testing.T) {
	oldHistory, oldRevision := revisions, runningRevision
	t.Cleanup(func() { revisions, runningRevision = oldHistory, oldRevision })
	buildRepo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = buildRepo
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v", out, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "master")
	commit := func() string {
		git("-c", "user.name=Test", "-c", "user.email=test@example.org", "-c", "commit.gpgsign=false", "commit", "-qm", "build", "--allow-empty")
		return git("rev-parse", "HEAD")
	}
	before, want, after := commit(), commit(), commit()
	script, err := filepath.Abs("../../scripts/build_history.py")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("uv", "run", "--no-project", script)
	cmd.Dir = buildRepo
	data, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	revisions = parseHistory(strings.TrimSpace(string(data)))
	runningRevision = after
	t.Setenv("PATH", t.TempDir()) // No Git or other helper at runtime.
	f := newFakeT3(t)
	a, b := twoPads(t, f)
	feed := f.server.topics
	now := time.Now()
	card := record{"id": "lunch", "title": "Lunch", "purpose": "try", "commit": want[:9], "device": "Fold", "component": "app", "ask": "Does it work?"}
	writeTopics(t, f.server, []record{card})
	projectTopics(t, f.server)
	const count = "SELECT COUNT(*) FROM topic WHERE id='lunch'"
	a.check(count, "0")
	project := func(rev, expected string) {
		feed.mu.Lock()
		feed.state.Builds = map[string]padBuild{"a": {Name: "Fold", App: rev}, "b": {Name: "Other", App: after}}
		feed.mu.Unlock()
		feed.checkTrials(t.Context(), now)
		f.server.shareTopics()
		a.check(count, expected)
		b.check(count, expected)
	}
	project(before, "0")
	project(after[:9], "1")
	project(before, "0")
	project("123456789", "0")
	project(after, "1")
	hash := a.chat.scalar(t, "SELECT ask_hash FROM topic WHERE id='lunch'")
	a.tap("yes", hash, "Yes, it works", "Yes, it works")
	if f.landed.Load() != 1 {
		t.Fatal("missing confirmation")
	}
	b.check(count, "0")
	for _, kind := range []string{"bundle", "service"} {
		card["component"] = kind
		builds := map[string]padBuild{"a": {Name: "Fold", Bundle: "current", Service: after}}
		if !containsBuild(card, builds, "current") {
			t.Fatal(kind)
		}
		if containsBuild(card, map[string]padBuild{"a": {Name: "Fold", Bundle: "old", Service: before}}, "current") {
			t.Fatal("rollback", kind)
		}
	}
	card["commit"] = "abcdef1"
	writeTopics(t, f.server, []record{card})
	projectTopics(t, f.server)
	feed.checkTrials(t.Context(), now)
	feed.checkTrials(t.Context(), now.Add(24*time.Hour))
	feed.checkTrials(t.Context(), now.Add(25*time.Hour))
	if f.landed.Load() != 2 {
		t.Fatalf("expected one overdue report, got %d messages", f.landed.Load())
	}
	a.check(count, "0")
}
