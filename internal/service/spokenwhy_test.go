// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"strconv"
	"strings"
	"testing"

	"github.com/marcelocantos/jevons/internal/voice"
)

// A reply with no spoken form says why in the service log (2026-12-18:
// the pad showed only "its spoken form was not had (422)").
func TestSpokenWordsSayWhyThereAreNone(t *testing.T) {
	l := &session{messages: []record{
		{"from": "agent", "id": "live", "live": true, "text": "Working."},
		{"from": "agent", "id": "cut", "truncated": true, "text": "Long."},
		{"from": "agent", "id": "code", "text": "```\nx := 1\n```"},
		{"from": "agent", "id": "ok", "text": "All is well.\n\nDetail."},
	}}
	for _, c := range []struct{ id, thread, words, why string }{
		{"ok", "t", "All is well.", ""},
		{"live", "t", "", "still being written"},
		{"cut", "t", "", "truncated by T3"},
		{"code", "t", voice.CommandsOnScreen, ""},
		{"gone", "t", "", "not among the 4 messages served"},
		{"ok", "other", "", "another conversation"},
	} {
		words, why := l.spokenWordsWhy(c.thread, c.id, "t")
		if words != c.words || why != c.why {
			t.Errorf("%s in %s: %q, %q; want %q, %q", c.id, c.thread, words, why, c.words, c.why)
		}
	}
	if !strings.Contains(l.spokenWords("t", "ok", "t"), "well") {
		t.Fatal("spokenWords lost the words")
	}
}

// Every reply that is shown is said, whatever it holds, again in its new
// words when it is amended (the owner, 2026-12-22: "No filter, please.");
// a hidden reply and one still being written are not.
func TestEveryShownReplyIsSaid(t *testing.T) {
	m := record{"from": "agent", "id": "r"}
	l := &session{messages: []record{m}}
	say := func(text string, edited bool) string {
		m["text"], m["edited"] = text, edited
		return l.spokenWords("t", "r", "t")
	}
	for _, c := range []struct{ text, want string }{
		{"The password is velvet sunset.", "The password is velvet sunset."},
		{"- one", "one"},
		{"# Head", "Head"},
		{"Enter 492817 now.", "Enter 492817 now."},
		{"| a |", "a"},
		{"```\nx\n```", voice.CommandsOnScreen},
		{"<b>x</b>", "x"},
	} {
		for _, edited := range []bool{false, true} {
			if got := say(c.text, edited); got != c.want {
				t.Errorf("%q (edited %v) is said as %q, want %q", c.text, edited, got, c.want)
			}
		}
	}
	for _, text := range []string{"·", " ·\n", "", " \n"} {
		if got := say(text, false); got != "" {
			t.Errorf("a hidden reply %q is said as %q", text, got)
		}
	}
	m["live"] = true
	if got := say("- one", false); got != "" {
		t.Errorf("a reply still being written is said as %q", got)
	}
}

// A long first block is asked for part by part ("<id>#part=N", voice.Parts):
// each part is the daemon's own split of the reply's words, the parts
// together are the whole block, and a part past the end or a malformed one
// is refused with why (2026-12-23: a 974-character story).
func TestSpokenWordsByPart(t *testing.T) {
	long := strings.TrimSpace(strings.Repeat("The keeper climbed the steps again. ", 40))
	l := &session{messages: []record{{"from": "agent", "id": "story", "text": long + "\n\nMore."}}}
	whole, why := l.spokenWordsWhy("t", "story", "t")
	if whole != long || why != "" {
		t.Fatalf("whole: %d bytes, %q", len(whole), why)
	}
	parts := voice.Parts(whole)
	if len(parts) < 3 {
		t.Fatalf("%d parts", len(parts))
	}
	var said []string
	for i := range parts {
		words, why := l.spokenWordsWhy("t", "story"+voice.PartSuffix+strconv.Itoa(i+1), "t")
		if why != "" || len(words) > voice.PartChars {
			t.Fatalf("part %d: %d bytes, %q", i+1, len(words), why)
		}
		said = append(said, words)
	}
	if strings.Join(said, " ") != whole {
		t.Error("the parts are not the whole block")
	}
	for _, name := range []string{"story#part=" + strconv.Itoa(len(parts)+1), "story#part=0", "story#part=x"} {
		if words, why := l.spokenWordsWhy("t", name, "t"); words != "" || why == "" {
			t.Errorf("%s: %q, %q", name, words, why)
		}
	}
}
