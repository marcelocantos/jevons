// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"maps"
	"path/filepath"
	"testing"
)

// A topic card's pictures are read and judged as a reply's are: a card's
// text naming one got no row, so the pad said "loading" for ever. Every
// picture a card's words name has a row: drawn, or why not.
func TestACardsPicturesGetRows(t *testing.T) {
	allowed, outside := t.TempDir(), t.TempDir()
	allowReplyImageRoots(t, allowed)
	paths := map[string]string{}
	for _, name := range []string{"detail", "ask", "summary", "question", "follow", "fallback"} {
		paths[name] = filepath.Join(allowed, name+".png")
		writePNG(t, paths[name], 4, 3, 255)
	}
	paths["outside"] = filepath.Join(outside, "outside.png")
	writePNG(t, paths["outside"], 4, 3, 255)
	img := func(name string) string { return "![" + name + "](" + paths[name] + ")" }

	f := newFakeT3(t)
	s := f.server
	writeTopics(t, s, []record{
		{"id": "try", "title": "Try card", "state": "waiting_on_owner", "summary": img("summary"),
			"ask": "Which? " + img("ask"), "detail": "Before and after:\n\n- before " + img("detail") + "\n\n" + img("outside")},
		{"id": "several", "title": "Several", "state": "waiting_on_owner", "asks": []record{{
			"id": "q", "ask": "Keep it?", "detail": img("question"),
			"options": []record{{"label": "Yes", "send": "yes", "then": []record{{"ask": "Sure? " + img("follow"), "options": []record{{"label": "Sure", "send": "sure"}}}}}},
		}}},
	})
	pad := pairPad(t, &f, "Fold")
	projectTopics(t, s)

	want := map[string]string{}
	for name, path := range paths {
		if name != "fallback" {
			want[path] = "drawn"
		}
	}
	want[paths["outside"]] = "outside the folders a reply's pictures are shown from"
	got := map[string]string{}
	waitUntil(t, "every card picture to have its row", func() bool {
		pad.sync("chat", pad.chat)
		clear(got)
		for r := range pad.chat.db.Rows("SELECT src, problem, data <> '' FROM reply_image") {
			if err := r.Err(); err != nil {
				t.Fatal(err)
			}
			state := r.Text(1)
			if state == "" && r.Int64(2) == 1 {
				state = "drawn"
			}
			got[r.Text(0)] = state
		}
		return maps.Equal(got, want)
	})
}
