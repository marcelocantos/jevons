// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The owner's topics are the Overseer's list plus notices raised by tools.
// A "practice" topic once appeared on both pads as a side effect of a pad
// module keeping its own state, and nobody had asked for it. These tests
// make a standing topic from any other source impossible to add quietly.

func TestEveryContextSourceIsListed(t *testing.T) {
	literal := regexp.MustCompile(`"(?:context|notice):[^"]*"`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, lit := range literal.FindAllString(string(b), -1) {
			id := strings.Trim(lit, `"`)
			if id == "notice:" || id == "context:" {
				continue // contextual() asking which ids are topics
			}
			if !contextAllowed(id) {
				t.Errorf("%s makes topic ids from %s, which is not in contextSources", name, lit)
			}
		}
	}
	for prefix, why := range contextSources {
		if why == "" || !strings.HasSuffix(prefix, ":") && !strings.HasSuffix(prefix, "/") {
			t.Errorf("source %q needs a prefix ending in : or /, and a reason", prefix)
		}
	}
}

func TestAnUnlistedContextSourceIsRefused(t *testing.T) {
	f := &topicFeed{}
	for _, id := range []string{"context:practice", "practice", "context:padx", "context:pad"} {
		err := f.replaceContext(id, false, map[string]contextTopic{id: {Title: "t"}})
		if err == nil || !strings.Contains(err.Error(), "not a topic source") {
			t.Errorf("%q was not refused: %v", id, err)
		}
	}
}

// The pad's conditions are the names its bundle writes to pad_topic. The
// service reads a fixed list, so a module that starts a new one is seen here.
func TestPadConditionsAreTheListedOnes(t *testing.T) {
	b, err := os.ReadFile("../padmod/bundle/jevons.luau")
	if err != nil {
		t.Fatal(err)
	}
	// near-home is raised on the pad and reaches the owner as
	// context:nearhome, from the service's own note.
	padOnly := []string{"near-home"}
	found := map[string]bool{"share": true}
	for _, m := range regexp.MustCompile(`condition\("([a-z-]+)"`).FindAllStringSubmatch(string(b), -1) {
		found[m[1]] = true
	}
	got := slices.Sorted(maps.Keys(found))
	want := slices.Sorted(maps.Keys(padTopicNames))
	want = append(want, padOnly...)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("jevons.luau writes pad conditions %v, the service reads %v: a pad module must not create a topic of its own, so change padTopicNames on purpose", got, want)
	}
	if padTopicNames["practice"] {
		t.Fatal("practice is module state, not a condition")
	}
}
