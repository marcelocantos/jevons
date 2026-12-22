// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"os"
	"strings"
	"testing"
)

// The pad knows the sentence so as not to take its own voice for the owner's.
func TestThePadKnowsTheSentence(t *testing.T) {
	pad, err := os.ReadFile("../padmod/bundle/voice.luau")
	if err != nil {
		t.Fatal(err)
	}
	if want := "local ON_SCREEN = \"" + OnScreen + "\"\n"; !strings.Contains(string(pad), want) {
		t.Errorf("voice.luau has no %q", want)
	}
}
