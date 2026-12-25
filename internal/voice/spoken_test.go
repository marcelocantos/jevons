// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"unicode/utf8"
)

// A reply's first block is said, as a listener wants it: no Markdown read
// out, a reply that opens with code said as CommandsOnScreen, nothing in it
// held back (the owner, 2026-12-22: "No filter, please."), and nothing after
// it. The pad holds its own copy of the words to the same table
// (voice_test.mjs, spoken_form).
func TestSpeechSaysTheFirstBlock(t *testing.T) {
	raw, err := os.ReadFile("testdata/spoken.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases [][2]string
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if got := Speech(c[0]); got != c[1] {
			t.Errorf("Speech(%q) = %q, want %q", c[0], got, c[1])
		}
	}
	if !strings.Contains(string(raw), CommandsOnScreen) {
		t.Error("the table never hears CommandsOnScreen")
	}
}

// A first block is said whole, however long (2026-12-23: a 974-character
// story was cut to its first 500, had it been said at all): Parts splits
// it into requests of at most PartChars at whole sentences, else words,
// else whole characters, and drops nothing.
func TestSpeechIsSaidWholeInParts(t *testing.T) {
	long := strings.TrimSpace(strings.Repeat("This is a sentence. ", 400))
	if got := Speech(long); got != long {
		t.Fatalf("a long first block was not kept whole: %d of %d bytes", len(got), len(long))
	}
	for _, s := range []string{long, strings.Repeat("word ", 300) + "end", strings.Repeat("é", 400), "short"} {
		s = strings.TrimSpace(s)
		parts := Parts(s)
		for i, p := range parts {
			if len(p) > PartChars || p == "" || !utf8.ValidString(p) {
				t.Errorf("part %d of %q...: %d bytes", i, s[:10], len(p))
			}
		}
		joiner := " "
		if !strings.Contains(s, " ") {
			joiner = ""
		}
		if strings.Join(parts, joiner) != s {
			t.Errorf("parts of %q... do not join back to it", s[:10])
		}
	}
	for _, p := range Parts(long) {
		if !strings.HasSuffix(p, "sentence.") {
			t.Errorf("a part ends mid-sentence: %q", p[len(p)-20:])
		}
	}
}

// The pad splits its own copy of the words the same way (voice_test.mjs,
// spoken_parts): the table is shared.
func TestPartsTable(t *testing.T) {
	raw, err := os.ReadFile("testdata/spoken_parts.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Text  string   `json:"text"`
		Parts []string `json:"parts"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		got := Parts(Speech(c.Text))
		if strings.Join(got, "\x00") != strings.Join(c.Parts, "\x00") {
			t.Errorf("Parts(Speech(%.30q)) = %q, want %q", c.Text, got, c.Parts)
		}
	}
}

func TestSplitPart(t *testing.T) {
	for name, want := range map[string]struct {
		id   string
		part int
	}{
		"m1": {"m1", 0}, "m1#part=2": {"m1", 2}, "m1#part=0": {"m1", -1}, "m1#part=x": {"m1", -1},
	} {
		if id, part := SplitPart(name); id != want.id || part != want.part {
			t.Errorf("SplitPart(%q) = %q, %d", name, id, part)
		}
	}
}
