// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"maps"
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
	// The third answer is on the card without being in the file, and the
	// question keeps the name it had with two: a card the owner snoozed,
	// dismissed or answered before the answer existed is not brought back.
	a.check("SELECT group_concat(json_extract(value,'$.send'),'|') FROM topic, json_each(topic.options) WHERE topic.id='lunch'",
		"Yes, it works|Still wrong|"+assumedWorks)
	two := maps.Clone(card)
	two["options"] = []any{record{"label": "Yes, it works", "send": "Yes, it works"}, record{"label": "Still wrong", "send": "Still wrong"}}
	if hash != questionHash(two) {
		t.Fatal("the third answer renamed the question")
	}
	// Assumed leaves the card as a yes does, and its own words reach the
	// Overseer: nothing in the message says the owner looked.
	a.tap("assume", hash, assumedWorks, assumedWorks)
	if f.landed.Load() != 1 {
		t.Fatal("missing answer")
	}
	f.thread.Lock()
	sent, _ := f.thread.items[len(f.thread.items)-1]["text"].(string)
	f.thread.Unlock()
	if !strings.Contains(sent, assumedWorks) || strings.Contains(sent, "Yes, it works") {
		t.Fatalf("the Overseer was told %q", sent)
	}
	b.check(count, "0")
	// A try card with answers of its own gains it too; one at the pad's
	// limit, one with several questions and an ordinary question do not.
	for name, c := range map[string]struct {
		card record
		want int
	}{
		"own":      {record{"purpose": "try", "options": []any{record{"label": "It works", "send": "It works"}, record{"label": "Still wrong", "send": "Still wrong"}}}, 3},
		"had":      {record{"purpose": "try", "options": []any{record{"label": "Yes", "send": "Yes"}, record{"label": assumedWorks, "send": assumedWorks}}}, 2},
		"full":     {record{"purpose": "try", "options": []any{record{"label": "A"}, record{"label": "B"}, record{"label": "C"}, record{"label": "D"}}}, 4},
		"bare":     {record{"purpose": "try"}, 0},
		"ordinary": {record{"options": []any{record{"label": "Yes", "send": "Yes"}}}, 1},
	} {
		offerAssumed(c.card)
		if got := len(askList(c.card["options"])); got != c.want {
			t.Fatalf("%s: %d answers, want %d", name, got, c.want)
		}
	}
	// A trial stored without VisibleSince, seen again after an update, still
	// counts its day from the earlier observation.
	card["component"] = "app"
	key := trialKey(card)
	seen := now.Add(-48 * time.Hour)
	feed.mu.Lock()
	feed.state.Trials = map[string]trial{key: {Since: seen, Checked: seen, Inputs: "older build", Visible: true, Arrived: true}}
	feed.state.Builds = map[string]padBuild{"a": {Name: "Fold", App: after}}
	feed.mu.Unlock()
	feed.checkTrials(t.Context(), now)
	feed.mu.Lock()
	got := feed.state.Trials[key]
	feed.mu.Unlock()
	if !got.VisibleSince.Equal(seen) || !got.Checked.Equal(now) {
		t.Fatalf("stored trial: visible since %v, checked %v", got.VisibleSince, got.Checked)
	}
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
