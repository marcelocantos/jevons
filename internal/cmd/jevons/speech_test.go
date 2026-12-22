// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"strings"
	"testing"
)

// speech check says "Spoken." or the rule that refuses the reply, and never
// a word of the reply, whichever way it goes.
func TestSpeechCheck(t *testing.T) {
	for _, c := range []struct{ in, refused string }{
		{"The build is green.\n\n- one\n", ""},
		{"·", "a reply the pad does not show"},
		{"- one", "opening: it is not a paragraph of prose"},
		{"Your key is `ghp_inventedSecretKey123`.", "opening: a character that is not spoken"},
		{"It is (done.", "opening: a quote or bracket that does not close"},
		{"Done.\n\n<b>velvetine</b>", "later paragraph: HTML"},
		{"Your password is xK9-invented-secret-value.", "opening: a word not on the list"},
		{"sk-ant-api03-inventedSecretToken999", "opening: a word not on the list"},
		{"Your pin is 492 817.", "opening: two numbers side by side"},
		{"Enter OK AI on the device.", "opening: two short names in capitals side by side"},
		{"It is ad be do eh em ex go.", "opening: more than four short words in a row"},
		{"...", "opening: no words, only marks"},
		{"The password is velvet sunset.", "opening: words that can name a secret"},
		{"Done.\n\nAPI_KEY=ghp_inventedSecretValue999", "later paragraph: words that can name a secret"},
		{"Done.\n\nhttps://admin:inventedSecretPass@internal.example.com/login", "later paragraph: words that can name a secret"},
		{"Done.\n\nUse 2FA.", "later paragraph: words that can name a secret"},
		{strings.Repeat("word ", 4000) + "end.", "opening: its first sentence is too long to speak"},
	} {
		var out bytes.Buffer
		err := speech([]string{"check"}, strings.NewReader(c.in), &out)
		got := ""
		if err != nil {
			got = err.Error()
		}
		want, said := "", "Spoken.\n"
		if c.refused != "" {
			want, said = "Not spoken. "+c.refused, ""
		}
		if got != want || out.String() != said {
			t.Errorf("check(%.40q) = %q, %q; want %q, %q", c.in, out.String(), got, said, want)
		}
	}
	if speech(nil, strings.NewReader("Done."), &bytes.Buffer{}) == nil {
		t.Error("speech with no command was accepted")
	}
}
