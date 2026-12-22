// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import "testing"

// speakable is an opening that is said unless something later in the reply
// names a secret, so a row after it is silent only by the naming scan.
const speakable = "Enter 482 on the Fold."

// allowlistLeaksR7 are the inputs Gemini's review of 3389d18f8 (round 6,
// 2026-12-21) heard spoken, exactly as reported: 2FA joined to the next
// word by a mark, which the naming scan took for one word with it.
var allowlistLeaksR7 = []string{
	"Enter 482 on the Fold.\n\nThat is for your 2FA-enabled account.",
	"Enter 482 on the Fold.\n\nThat is for your 2FA-protected account.",
	"Enter 482 on the Fold.\n\nThat is for your 2FA-based verification.",
	"Sent via 2FA/SMS.",
	"Approved via 2FA/push.",
	"Open the 2fa-app now.",
	"2FA:482",
	"Set 2FA=482.",
	"Check your 2FA(SMS) prompt.",
	"Read from `APP_2FA_VALUE`.",
	"It is velvet sunset.\n\nSaved to `2fa_phrase`.",
	"That is your **2FA**-enabled account.",
}

// Each reported input is silent, and silent too after a speakable opening.
func TestSpeechSaysNothingAfterRound6Review(t *testing.T) {
	for _, s := range allowlistLeaksR7 {
		for _, in := range []string{s, speakable + "\n\n" + s} {
			if got := Speech(in); got != "" {
				t.Errorf("Speech(%q) = %q, want silence", in, got)
			}
		}
	}
}

// Any rune that is neither a letter nor an ASCII digit ends the word "2FA"
// stands in; a letter or digit after it does not.
func TestNames2FAWordEnd(t *testing.T) {
	for _, s := range []string{
		"2-FA", "2 FA", "2FAs", "2FA's", "2FA-enabled", "2FA/SMS", "2fa_phrase",
		"APP_2FA_VALUE", "2FA:482", "2FA=482", "2FA(SMS)", "**2FA**-enabled",
		"2FAs-only",
	} {
		if !names2FA(s) {
			t.Errorf("names2FA(%q) = false, want true", s)
		}
		if got := Speech(speakable + "\n\nCheck " + s + " now."); got != "" {
			t.Errorf("Speech naming %q = %q, want silence", s, got)
		}
	}
	for _, s := range []string{"2 fails", "2 fast", "2 failed"} {
		if names2FA(s) {
			t.Errorf("names2FA(%q) = true, want false", s)
		}
		in := speakable + "\n\nThen " + s + "."
		if got := Speech(in); got != speakable {
			t.Errorf("Speech(%q) = %q, want %q", in, got, speakable)
		}
	}
}
