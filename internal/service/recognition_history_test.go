// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
	"unicode"

	"github.com/marcelocantos/jevons/internal/voice"
)

var firstRuleWord = regexp.MustCompile(`^\p{L}[\p{L}\p{M}]*$`)

// firstRule is the rule this one replaces (16 to 19 December 2026), kept
// here to be measured against: one word for one word, the whole of both
// messages vetted, no digit anywhere.
func firstRule(heard, written string) string {
	if !voice.Boring(heard) || !voice.Boring(written) || strings.ContainsFunc(heard, unicode.IsDigit) || strings.ContainsFunc(written, unicode.IsDigit) {
		return ""
	}
	before, after := strings.Fields(heard), strings.Fields(written)
	if len(before) != len(after) {
		return ""
	}
	var to string
	unchanged := 0
	for i, raw := range before {
		a, b := strings.Trim(raw, voice.WordEdges), strings.Trim(after[i], voice.WordEdges)
		if a == b {
			if a != "" {
				unchanged++
			}
			continue
		}
		d := runeDistance([]rune(a), []rune(b))
		if to != "" || !firstRuleWord.MatchString(a) || !firstRuleWord.MatchString(b) || d == 0 || d > 4 || d*3 > max(len([]rune(a)), len([]rune(b))) {
			return ""
		}
		to = b
	}
	if to == "" || unchanged < minUnchangedWords {
		return ""
	}
	return to
}

// TestLearnedTermsOnHistory measures the rule on the owner's own history
// (docs/design/learned-terms.md has the numbers and how the file is made).
// JEVONS_LEARNING_HISTORY names a JSON file: {"edits": [{"was", "text",
// "spoken"}], "spoken": ["a dictated message", ...]}. Without it the test
// is skipped: the history is the owner's and is not in the repository.
func TestLearnedTermsOnHistory(t *testing.T) {
	path := os.Getenv("JEVONS_LEARNING_HISTORY")
	if path == "" {
		t.Skip("JEVONS_LEARNING_HISTORY is not set")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var history struct {
		Edits []struct {
			Was, Text string
			Spoken    bool
		}
		Spoken []string
	}
	if err := json.Unmarshal(raw, &history); err != nil {
		t.Fatal(err)
	}
	uses := map[string]int{}
	first := 0
	for _, e := range history.Edits {
		pairs := correctedTerms(e.Was, e.Text, e.Was)
		for _, p := range pairs {
			uses[strings.ToLower(p.written)]++
		}
		old := firstRule(e.Was, e.Text)
		if old != "" {
			first++
		}
		spans, _ := diffSpans(wordCores(strings.Fields(e.Was)), wordCores(strings.Fields(e.Text)))
		var changes []string
		for _, s := range spans {
			if s.equal == nil {
				changes = append(changes, "["+strings.Join(s.old, " ")+"→"+strings.Join(s.new, " ")+"]")
			}
		}
		t.Logf("edit %s: first rule %q, this rule %v", strings.Join(changes, " "), old, pairs)
	}
	promoted := 0
	for _, n := range uses {
		if n >= minLearnedUses {
			promoted++
		}
	}
	t.Logf("edits of sent messages: %d; first rule kept %d; this rule kept %d words, %d of them in two messages (told)",
		len(history.Edits), first, len(uses), promoted)

	// How much of what the owner dictates could teach anything at all.
	whole, masked, words, vetted := 0, 0, 0, 0
	for _, m := range history.Spoken {
		if voice.Boring(m) && !strings.ContainsFunc(m, unicode.IsDigit) {
			whole++
		}
		if voice.MaskSecrets(m) != m || len(m) > maxEvidenceBytes {
			masked++
			continue
		}
		fields := strings.Fields(m)
		for i := range fields {
			words++
			if boringAround(fields, i, 1) {
				vetted++
			}
		}
	}
	t.Logf("dictated messages: %d; the first rule's vetting passes %d whole; this rule refuses %d whole and passes %d of %d word positions",
		len(history.Spoken), whole, masked, vetted, words)
}

// The corrections kept by hand before any were learned
// (recognition-replacements.json): what the recogniser wrote, and the word.
// Each is a mishearing this rule must see as one. "work trees" is the
// exception the file itself makes (vocabulary false).
func TestTheHandKeptCorrectionsAreMishearings(t *testing.T) {
	var file struct{ Replacements []Replacement }
	if err := json.Unmarshal(defaultReplacements, &file); err != nil {
		t.Fatal(err)
	}
	for _, r := range file.Replacements {
		for _, heard := range r.Heard {
			if strings.Contains(r.Written, " ") {
				// A learned word is one word; "Wispr Flow" is taught as Wispr.
				continue
			}
			said := "Please ask about " + heard + " before lunch today."
			got := correctedTerms(said, "Please ask about "+r.Written+" before lunch today.", said)
			if voice.NamesSecret(heard) {
				// "County Code" has the word code in it: what was heard names
				// a secret, and nothing beside one is learned.
				if len(got) != 0 {
					t.Errorf("%q names a secret and taught %v", heard, got)
				}
				continue
			}
			if len(got) != 1 || got[0].written != r.Written || got[0].heard != heard {
				t.Errorf("%q for %q: got %v", heard, r.Written, got)
			}
		}
	}
}
