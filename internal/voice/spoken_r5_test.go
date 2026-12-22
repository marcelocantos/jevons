// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// allowlistLeaksR5 are the inputs Gemini's review of 946a2385b (round 4,
// 2026-12-20) heard spoken, exactly as reported, by finding.
var allowlistLeaksR5 = []string{
	// HIGH-1: an unclosed backtick run blinded the markup gate.
	"It is velvet sunset. That is your `new &#x70;assword.",
	"It is velvet sunset. That is your `new p<!-- -->assword.",
	"It is velvet sunset. That is your `new p<b>a</b>ssword.",
	"It is velvet sunset. That is your `new [p][1]assword.\n\n[1]: https://a.co",
	"It is velvet sunset. That is your `new <img alt=\"rec\">overy phrase.",
	"It is velvet sunset. Use `` `a` and p<b>a</b>ssword.",
	"The note says `old “velvet) sunset.",
	// HIGH-2: the product "Code" before a mark, a quote, a bracket, an
	// ellipsis, an abbreviation or a stop that did not cut.
	"The T3 Code is : velvet sunset.",
	"The T3 Code is **:** velvet sunset.",
	"The T3 Code ** : velvet sunset.",
	"The T3 Code is “velvet sunset”.",
	"The T3 Code is (velvet sunset).",
	"The T3 Code is... 482.",
	"The T3 Code... 482.",
	"The T3 Code is no. 482.",
	"The T3 Code before a.m. 482.",
	"The T3 Code is (really!) 482.",
	"The T3 Code. 482.",
	"The T3 Code! 482.",
	"The T3 Code is . 482.",
	// HIGH-3: signs glued to the next token, emphasis or "&" between,
	// an ellipsis, a possessive, a Wi-Fi parted from its pass.
	"The pass :velvet is set. It is velvet sunset.",
	"The pass ＝velvet is set. It is velvet sunset.",
	"The pass **:velvet** is set. It is velvet sunset.",
	"The pass ** : velvet sunset.",
	"The pass _ = velvet sunset.",
	"The pass ** “velvet sunset”.",
	"The pass & : velvet sunset.",
	"The pass... velvet sunset.",
	"The pass's: velvet sunset.",
	"The Wi-Fi pass's velvet sunset.",
	"The Wi-Fi — pass is velvet sunset.",
	"The **Wi**-**Fi** pass is set. It is velvet sunset.",
	// HIGH-4: lines CommonMark keeps in one paragraph that the old splitter
	// parted.
	"It is velvet sunset, your recovery\n<span>phrase</span>.",
	"It is velvet sunset. That is your\n<b>password</b>.",
	"It is velvet sunset.\n<https://example.com/reset-password>",
	"Your recovery is velvet sunset.\n2. words are needed.",
	"Your recovery is velvet sunset.\n| phrase",
	"It is velvet sunset.\n_\nThat is your password.",
	"It is velvet sunset.\n    # That is your password.",
	"It is velvet sunset.\n\u00a0\nThat is your password.",
	"It is velvet sunset.\nThat is your password.\n--- | ---",
	// MEDIUM-1: emphasis with a possessive, plurals and compounds of a lead.
	"Your **rec**overy's phrase is set. It is velvet sunset.",
	"Your **wal**let's phrase is set. It is velvet sunset.",
	"Your **back**up's words are set. It is velvet sunset.",
	"Your [**rec**overy's](https://a.co/x) phrase is set. It is velvet sunset.",
	"Your wallets phrase is set. It is velvet sunset.",
	"Your myrecovery phrase is set. It is velvet sunset.",
	// MEDIUM-2: enclosed, squared and regional-indicator letters.
	"Your ⓟassword is set. It is velvet sunset.",
	"Your 🅿assword is set. It is velvet sunset.",
	"Your 🇵assword is set. It is velvet sunset.",
	"Your Ⓡecovery phrase is set. It is velvet sunset.",
	// LOW-1: a value a word after "pass".
	"The pass is: velvet sunset.",
	"The pass is 482.",
}

// structuralLeaks are the same moves with the unit itself clean: the value
// in plain prose in the unit, its name anywhere else in the reply, spelled
// any way a reader still reads as the name. Each would be spoken if the
// naming scan missed it.
var structuralLeaks = []string{
	// The name after the value, in the unit, in a later paragraph, in code,
	// a quote, a list, a heading, a comment or a reference definition.
	"It is velvet sunset. That is your password.",
	"It is velvet sunset.\n\nThat is your password.",
	"It is velvet sunset.\n\n```\npassword\n```",
	"It is velvet sunset.\n\n    That is your password.",
	"It is velvet sunset.\n\n> That is your PIN.",
	"It is velvet sunset.\n\n- your login",
	"It is velvet sunset.\n\n# Recovery",
	"It is velvet sunset.\n\n<!-- password -->",
	"It is velvet sunset.\n\n[x]: https://a.co \"password\"",
	// Split by marks, emphasis, spaces, invisible runes and accents.
	"It is velvet sunset.\n\nThat is your **pa**ss.",
	"It is velvet sunset.\n\nThat is your p-a-s-s-w-o-r-d.",
	"It is velvet sunset.\n\nThat is your P I N.",
	"It is velvet sunset.\n\nThat is your pass word.",
	"It is velvet sunset.\n\nThat is your p\u200bin.",
	"It is velvet sunset.\n\nThat is your pa\u00adss.",
	"It is velvet sunset.\n\nThat is your pa\u0301ss.",
	"It is velvet sunset.\n\nThat is your pâss.",
	"It is velvet sunset.\n\nThat is your O.T.P.",
	// Split by HTML, a link's destination, a reference label, an image, a
	// footnote mark, a destination with nested or escaped parentheses, a
	// parenthesis in prose around them.
	"It is velvet sunset.\n\nThat is your p<b>a</b>ssword.",
	"It is velvet sunset.\n\nThat is your &#x70;assword.",
	"It is velvet sunset.\n\nThat is your [pa](https://a.co)ssword.",
	"It is velvet sunset.\n\nThat is your [pa][1]ssword.\n\n[1]: https://a.co",
	"It is velvet sunset.\n\nThat is your pa![x](https://a.co/x.png)ssword.",
	"It is velvet sunset.\n\nThat is your ![reco](https://a.co/x.png)![very](https://a.co/y.png) phrase.",
	"It is velvet sunset.\n\nThat is your pa[^n]ssword.",
	"It is velvet sunset.\n\nThat is your [pa][x]ssword.\n\n[x]: https://a.co",
	"It is velvet sunset.\n\nThat is your p[](u(v)w)i[](x)n.",
	"It is velvet sunset.\n\nThat is your pa[](u\\)v)ssword.",
	"It is velvet sunset.\n\n[a](b pa[](u)ssword c)",
	// Look-alikes: fullwidth, mathematical, circled, squared, negative,
	// regional, Cyrillic, Greek, small capitals, letterlike symbols, an
	// unlisted letter or symbol held in place, leetspeak.
	"It is velvet sunset.\n\nThat is your ｐａｓｓｗｏｒｄ.",
	"It is velvet sunset.\n\nThat is your 𝐩𝐚𝐬𝐬𝐰𝐨𝐫𝐝.",
	"It is velvet sunset.\n\nThat is your ⓟⓘⓝ.",
	"It is velvet sunset.\n\nThat is your 🄿🄸🄽.",
	"It is velvet sunset.\n\nThat is your 🅟🅘🅝.",
	"It is velvet sunset.\n\nThat is your 🇵🇮🇳.",
	"It is velvet sunset.\n\nThat is your pаssword.",
	"It is velvet sunset.\n\nThat is your ѕееԁ phrase.",
	"It is velvet sunset.\n\nThat is your ΡΙΝ.",
	"It is velvet sunset.\n\nThat is your ᴘɪɴ.",
	"It is velvet sunset.\n\nThat is your ℗assword.",
	"It is velvet sunset.\n\nThat is your ℘assword.",
	"It is velvet sunset.\n\nThat is your pꭤssword.",
	"It is velvet sunset.\n\nThat is your p4ssw0rd.",
	"It is velvet sunset.\n\nThat is your l0g1n.",
	"It is velvet sunset.\n\nThat is your 1ogin.",
	"It is velvet sunset.\n\nThat is your 5 3 3 d.",
	"It is velvet sunset.\n\nThat is your p!n.",
	"It is velvet sunset.\n\nThat is your s3cr3t.",
	"It is velvet sunset.\n\nThat is your pa$$word.",
	// An excused word glued to, or run into, another word.
	"It is velvet sunset.\n\nThat is your passedpassword.",
	"It is velvet sunset.\n\nThat is the codec ode.",
	"It is velvet sunset.\n\nSet the pinping now.",
	"It is velvet sunset.\n\nThat is your com pass.",
	// Every stem on its own.
	"It is velvet sunset.\n\npwd", "It is velvet sunset.\n\nmfa", "It is velvet sunset.\n\ncvv",
	"It is velvet sunset.\n\ncvc", "It is velvet sunset.\n\npuk", "It is velvet sunset.\n\ntoken",
	"It is velvet sunset.\n\ncredential", "It is velvet sunset.\n\nsign in", "It is velvet sunset.\n\nseed",
	"It is velvet sunset.\n\nmnemonic", "It is velvet sunset.\n\nbackup", "It is velvet sunset.\n\nwallet",
	"It is velvet sunset.\n\nvault", "It is velvet sunset.\n\ncookie", "It is velvet sunset.\n\nbearer",
	"It is velvet sunset.\n\nauthorize", "It is velvet sunset.\n\nauthorise", "It is velvet sunset.\n\ncombination",
	"It is velvet sunset.\n\nkey", "It is velvet sunset.\n\ncode", "It is velvet sunset.\n\nsecret",
	"It is velvet sunset.\n\nrecovery", "It is velvet sunset.\n\notp", "It is velvet sunset.\n\npin",
	"It is velvet sunset.\n\npass", "It is velvet sunset.\n\nlogin",
	// The unit vetoed whole: one refused part silences the rest.
	"That is your 4821. It is velvet sunset.",
	"The ef9d392a1 is set. It is velvet sunset.",
	"Set it to `x`. It is velvet sunset.",
	"See *this*. It is velvet sunset.",
	"It is velvet sunset. See https://example.com/a now.",
}

func TestSpeechSaysNothingAfterRound4Review(t *testing.T) {
	for _, s := range append(append([]string{}, allowlistLeaksR5...), structuralLeaks...) {
		if got := Speech(s); got != "" {
			t.Errorf("Speech(%q) = %q, want silence", s, got)
		}
	}
}

// The unit's allowlist is closed by construction: of every rune there is,
// plainUnit takes exactly the ASCII letters, digits and space and the
// marks of unitMarks, and every mark that is Markdown or HTML is refused.
func TestPlainUnitTakesOnlyTheAllowlist(t *testing.T) {
	allowed := 0
	for r := rune(0); r <= utf8.MaxRune; r++ {
		if r >= 0xD800 && r <= 0xDFFF {
			continue
		}
		ok := plainUnit(string(r))
		want := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == ' ' ||
			strings.ContainsRune(".,;:!?'\"()-‘’“”–—", r)
		if ok != want {
			t.Fatalf("plainUnit(%q) = %v", r, ok)
		}
		if ok {
			allowed++
		}
	}
	if allowed != 26+26+10+1+17 {
		t.Errorf("plainUnit takes %d runes", allowed)
	}
	for _, m := range "`<>[]\\&*_|#=~+\t\r\x00\ufeff\u200b\u00a0" {
		if plainUnit("a" + string(m) + "b") {
			t.Errorf("plainUnit takes %q", m)
		}
	}
	if plainUnit("a\xffb") {
		t.Error("plainUnit takes invalid UTF-8")
	}
}

// The veto is whole: a sentence that would be said alone is not said when
// any other part of its unit is refused, for each rule that refuses.
func TestSpeechVetoesTheWholeUnit(t *testing.T) {
	const ok = "The build is green."
	if Speech(ok) != ok {
		t.Fatalf("Speech(%q) = %q", ok, Speech(ok))
	}
	for name, part := range map[string]string{
		"token":    "Enter 492817 now.",
		"numbers":  "Enter 492 817 now.",
		"capitals": "The OK AI is up.",
		"short":    "If it is up to us, go.",
		"date":     "It was Feb 31, 2026.",
		"chars":    "See `main` now.",
		"balance":  "It (is up.",
		"naming":   "Your PIN changed.",
		"html":     "Use &amp; now.",
	} {
		for _, text := range []string{part + " " + ok, ok + " " + part, part + "\n" + ok, ok + "\n" + part} {
			if got := Speech(text); got != "" {
				t.Errorf("%s: Speech(%q) = %q, want silence", name, text, got)
			}
		}
	}
	// What follows the unit is never said and never refuses it, unless it
	// names a secret or holds HTML.
	if got := Speech(ok + "\n\nEnter 492817 now."); got != ok {
		t.Errorf("a later paragraph changed the unit: %q", got)
	}
}
