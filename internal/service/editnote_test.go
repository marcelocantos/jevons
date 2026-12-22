// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"strings"
	"testing"
)

func TestEditNote(t *testing.T) {
	long := "one two three four five six seven eight nine ten eleven twelve thirteen fourteen"
	for _, c := range []struct {
		name, was, now, want string
	}{
		// The owner's example. The message is short, so the diff with its
		// context is longer than the new text and the note sends the text.
		{"short example sends the new text",
			"it doesn't back out. The selected object", "it doesn't back out the selected object",
			"📐✏️ Fold: «it doesn't back out. The selected…» → it doesn't back out the selected object"},
		// The same fix in a longer message: the two adjacent changed words
		// merge into one bracket and the far context is elided.
		{"punctuation and case merge into one change",
			"when the pad is rotated it doesn't back out. The selected object stays where it was before the turn",
			"when the pad is rotated it doesn't back out the selected object stays where it was before the turn",
			"📐✏️ Fold: «when the pad is rotated it…» … it doesn't back [out. The→out the] selected object stays …"},
		{"single word fix",
			"please move the red square to the left side now", "please move the blue square to the left side now",
			"📐✏️ Fold: «please move the red square to…» please move the [red→blue] square to the …"},
		{"insertion",
			"please send the report to Anna before the meeting starts tomorrow morning",
			"please send the final report to Anna before the meeting starts tomorrow morning",
			"📐✏️ Fold: «please send the report to Anna…» please send the [→final] report to Anna …"},
		{"deletion",
			"please send the very old report to Anna before the meeting starts tomorrow",
			"please send the old report to Anna before the meeting starts tomorrow",
			"📐✏️ Fold: «please send the very old report…» please send the [very→] old report to …"},
		{"two distant hunks",
			long, "ONE two three four five six seven eight nine ten eleven twelve thirteen fourteen!",
			"📐✏️ Fold: «one two three four five six…» [one→ONE] two three four … eleven twelve thirteen [fourteen→fourteen!]"},
		{"emoji and non-ASCII",
			"café 🎉 tonight at the usual place please and bring the 🍰 with you",
			"café 🎉 tomorrow at the usual place please and bring the 🍰 with you",
			"📐✏️ Fold: «café 🎉 tonight at the usual…» café 🎉 [tonight→tomorrow] at the usual …"},
		{"full rewrite falls back",
			"meet at noon by the river", "actually let us skip lunch",
			"📐✏️ Fold: «meet at noon by the river…» → actually let us skip lunch"},
		{"a one-word message falls back",
			"helo", "hello", "📐✏️ Fold: «helo…» → hello"},
		{"whitespace-only change falls back",
			"a  b", "a b", "📐✏️ Fold: «a b…» → a b"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := editNote("Fold", c.was, c.now, "7", nil)
			if got != c.want {
				t.Errorf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}

func TestEditNoteQuoteIsUniqueAmongRecentMessages(t *testing.T) {
	messages := []record{
		{"from": "owner", "id": "a", "position": 2, "text": "Yes do it now but only for the pad build"},
		{"from": "agent", "id": "x", "position": 3, "text": "Yes do it now but only for the other"},
		{"from": "owner", "id": "b", "position": 4, "text": "Yes do it now but only for the watch"},
		{"from": "owner", "id": "c", "position": 5, "text": "Something else"},
	}
	others, position := recentOwnerWords(messages, "b")
	if position != "4" {
		t.Fatalf("position %q", position)
	}
	// Six words match message a; the quote grows until it tells them apart.
	got := editNote("Fold", "Yes do it now but only for the watch", "Yes do it now but only for the watches", position, others)
	want := "📐✏️ Fold: «Yes do it now but only for the watch…» … only for the [watch→watches]"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	// A message nobody else opens like keeps the short quote.
	others, position = recentOwnerWords(messages, "c")
	if got := editNote("Fold", "Something else", "Something more", position, others); !strings.HasPrefix(got, "📐✏️ Fold: «Something else…» ") {
		t.Errorf("got %q", got)
	}
}

func TestEditNoteIdenticalMessagesCarryTheirPosition(t *testing.T) {
	messages := []record{
		{"from": "owner", "id": "a", "position": 2, "text": "Yes, do it"},
		{"from": "owner", "id": "b", "position": 6, "text": "Yes, do it"},
	}
	others, position := recentOwnerWords(messages, "b")
	got := editNote("Fold", "Yes, do it", "Yes, do it now", position, others)
	want := "📐✏️ Fold: «Yes, do it…» (#6) → Yes, do it now"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestEditNoteOnlyLooksAtTheLastFiftyOwnerMessages(t *testing.T) {
	messages := []record{{"from": "owner", "id": "old", "position": 0, "text": "Same opening words here"}}
	for i := 1; i <= editRecentMessages; i++ {
		messages = append(messages, record{"from": "owner", "id": fmt.Sprint("m", i), "position": i, "text": fmt.Sprint("Different ", i)})
	}
	messages = append(messages, record{"from": "owner", "id": "mine", "position": 99, "text": "Same opening words here"})
	others, position := recentOwnerWords(messages, "mine")
	if position != "99" {
		t.Fatalf("position %q", position)
	}
	if got := editNote("Fold", "Same opening words here", "Same opening words there", position, others); !strings.HasPrefix(got, "📐✏️ Fold: «Same opening words here…» → Same") {
		t.Errorf("got %q", got)
	}
}
