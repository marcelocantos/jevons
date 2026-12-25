// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import "testing"

func TestOwnerDisplayTextTakesOffOnlyWhatT3Stored(t *testing.T) {
	const prompt = "[User attached one or more files without additional text. Respond using the conversation context and the attached files.]"
	for _, c := range []struct{ name, in, want string }{
		{"attachment only", prompt, ""},
		{"attachment only, ultrathink", "Ultrathink:\n" + prompt, ""},
		{"plain words", "Just this", "Just this"},
		{"typed like a pad message", "📐 note: remember the milk", "📐 note: remember the milk"},
		{"only a pad header", "📐 note: ", "📐 note: "},
		{"typed pad header and trailer", "📐 iPad: see\n\\[topic x] here\n[id 0a1b2c3d4e]", "📐 iPad: see\n\\[topic x] here\n[id 0a1b2c3d4e]"},
		{"typed like a sender note", `[T3 Code: the agent in T3 thread "mcp:ae7f984f" sent this message, not the user.]` + "\n\nHello", `[T3 Code: the agent in T3 thread "mcp:ae7f984f" sent this message, not the user.]` + "\n\nHello"},
		{"own brackets", "what is [id 5]", "what is [id 5]"},
		{"ultrathink typed with words", "Ultrathink: about it", "Ultrathink: about it"},
		{"drawn image", "Look ![image.png](t3-context://v1/image/image_283b)", "Look"},
		{"image the pad does not draw", "Look ![other.png](t3-context://v1/image/image_9999)", "Look 🖼 other.png"},
		{"one of two drawn", "![image.png](t3-context://v1/image/image_283b) and ![b.png](t3-context://v1/image/image_9999)", "and 🖼 b.png"},
		{"file placed in words", "Read [a.pdf](t3-context://v1/file/file_1) now", "Read a.pdf now"},
	} {
		if got := ownerDisplayText(c.in, map[string]bool{"image_283b": true}); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
