// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"encoding/json"
	"strings"
	"testing"
)

// The start message asks Soniox to tell voices apart: the bundle keeps
// only the owner's words (owner.luau), from the labels and the pitch.
func TestSonioxStartAsksForSpeakers(t *testing.T) {
	start, err := SonioxStart(Brief{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(start, `"enable_speaker_diarization":true`) {
		t.Fatalf("start message without diarization: %s", start)
	}
}

// Each token's time and speaker reach the device; a provider without times sends none.
func TestTimedTokens(t *testing.T) {
	if TimedTokens([]Token{{Text: "hi"}}) != nil {
		t.Fatal("untimed tokens were sent as timed")
	}
	got := TimedTokens([]Token{{Text: "Hi", From: 10, To: 300, Timed: true, Speaker: "1"}, {Text: "."}})
	b, _ := json.Marshal(got)
	if string(b) != `[{"e":300,"k":"1","s":10,"t":"Hi"},{"t":"."}]` {
		t.Fatalf("got %s", b)
	}
}
