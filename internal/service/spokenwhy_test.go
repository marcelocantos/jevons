// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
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
		{"code", "t", voice.OnScreen, "nothing in its first paragraph may be said"},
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

// A refused reply is announced by the fixed sentence, whatever it holds:
// the same words for every refusal, never "Amended:", nothing of the reply.
// It is announced once: asked again with the same text (a retry, the relay)
// it is, amended into another refused text it is not, and amended into one
// that may be said, that is said.
func TestRefusedReplyIsAnnouncedOnce(t *testing.T) {
	m := record{"from": "agent", "id": "r"}
	l := &session{messages: []record{m}}
	say := func(text string, edited bool) string {
		m["text"], m["edited"] = text, edited
		return l.spokenWords("t", "r", "t")
	}
	for _, text := range []string{"The password is velvet sunset.", "- one", "# Head", "Enter 492817 now.", "| a |", "```\nx\n```", "<b>x</b>"} {
		for _, edited := range []bool{false, true} {
			l.onScreen = nil
			if got := say(text, edited); got != "My reply is on the screen." {
				t.Errorf("%q (edited %v) is said as %q", text, edited, got)
			}
		}
	}
	l.onScreen = nil
	for i, c := range []struct{ text, want string }{
		{"- one", voice.OnScreen}, {"- one", voice.OnScreen}, {"- two", ""}, {"- one", voice.OnScreen}, {"All is well.", "All is well."},
	} {
		if got := say(c.text, i > 0); got != c.want {
			t.Errorf("step %d: %q is said as %q, want %q", i, c.text, got, c.want)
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
