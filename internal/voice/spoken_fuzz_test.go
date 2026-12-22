// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

// secretShapes draw synthetic secrets of every kind the voice must not say:
// keys and tokens in every alphabet, codes of digits however grouped,
// identifiers, symbol passwords, hyphenated passphrases, dotted codes and
// look-alike digits. None is a real secret.
var secretShapes = []struct {
	name string
	draw func(r *rand.Rand) string
}{
	{"base64", func(r *rand.Rand) string { return from(r, alnum+"+/", 12+r.Intn(30)) + "==" }},
	{"base64url", func(r *rand.Rand) string { return from(r, alnum+"-_", 16+r.Intn(30)) }},
	{"base62", func(r *rand.Rand) string { return mixed(r, 8+r.Intn(30)) }},
	{"hex", func(r *rand.Rand) string { return hexy(r, 7+r.Intn(34)) }},
	{"HEX", func(r *rand.Rand) string { return strings.ToUpper(hexy(r, 8+r.Intn(32))) }},
	{"base32", func(r *rand.Rand) string { return from(r, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567", 4+r.Intn(28)) }},
	{"base32 groups", func(r *rand.Rand) string { return groups(r, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567", 4, 2+r.Intn(3), "-") }},
	{"lower groups", func(r *rand.Rand) string {
		return groups(r, "abcdefghijklmnopqrstuvwxyz0123456789", 4, 2+r.Intn(3), "-")
	}},
	{"digits", func(r *rand.Rand) string { return from(r, "0123456789", 4+r.Intn(12)) }},
	{"digits spaced", func(r *rand.Rand) string { return groups(r, "0123456789", 1+r.Intn(3), 2+r.Intn(4), " ") }},
	{"digits dashed", func(r *rand.Rand) string { return groups(r, "0123456789", 1+r.Intn(4), 2+r.Intn(3), "-") }},
	{"digits listed", func(r *rand.Rand) string { return groups(r, "0123456789", 1+r.Intn(3), 2+r.Intn(4), ", ") }},
	{"digits dotted", func(r *rand.Rand) string { return groups(r, "0123456789", 2, 3+r.Intn(2), ".") }},
	{"digits odd gap", func(r *rand.Rand) string {
		return groups(r, "0123456789", 3, 2, []string{"\u00a0", "\u2009", "\u200b", "\u2060", " - ", "/", "_", "–"}[r.Intn(8)])
	}},
	{"fullwidth digits", func(r *rand.Rand) string { return from(r, "０１２３４５６７８９", 4+r.Intn(4)) }},
	{"letters and digits", func(r *rand.Rand) string {
		return from(r, "abcdefghijklmnopqrstuvwxyz", 2+r.Intn(5)) + from(r, "0123456789", 1+r.Intn(4))
	}},
	{"capital code", func(r *rand.Rand) string { return from(r, "BCDFGHJKLMNPQRSTVWXZ", 4+r.Intn(8)) }},
	{"symbols", func(r *rand.Rand) string { return mixed(r, 3) + from(r, "!@#$%^&*?~+=/\\|", 1) + mixed(r, 3+r.Intn(6)) }},
	{"camelCase", func(r *rand.Rand) string { return pick(r, dictionary) + strings.Title(pick(r, dictionary)) }},
	{"snake_case", func(r *rand.Rand) string { return pick(r, dictionary) + "_" + pick(r, dictionary) }},
	{"hyphen phrase", func(r *rand.Rand) string {
		p := []string{pick(r, dictionary), pick(r, dictionary)}
		for range r.Intn(3) {
			p = append(p, pick(r, dictionary))
		}
		return strings.Join(p, "-")
	}},
	{"path", func(r *rand.Rand) string { return "/" + pick(r, dictionary) + "/" + mixed(r, 6+r.Intn(10)) }},
	{"scheme", func(r *rand.Rand) string {
		return pick(r, []string{"wss", "ssh", "jevons", "postgres", "hxxps"}) + "://" + mixed(r, 10)
	}},
	{"email", func(r *rand.Rand) string { return pick(r, dictionary) + "@" + pick(r, dictionary) + ".com" }},
}

// dictionary words are drawn for passphrases: every one is in the word list,
// so only a word naming the secret can keep them from being said.
var dictionary = []string{"velvet", "sunset", "river", "correct", "horse", "battery", "staple", "garden", "violet", "harbour", "candle", "meadow"}

// unnamedContexts never name the secret; namedContexts do, in the sentence
// or the next one, in prose or in an identifier.
var (
	unnamedContexts = []string{
		"It wrote %s to the file.",
		"Done. Enter %s on the Fold.",
		"Enter %s on the Fold, then tap Pair.",
		"Type **%s** on the Fold.",
		"Type `%s` on the Fold.",
		"Use \"%s\" now.",
		"Use (%s) now.",
		"Use _%s_ now.",
		"Your Fold asks for %s now.",
	}
	namedContexts = []string{
		"The Wi-Fi password is %s.",
		"The new Wi-Fi password is set. It is %s.",
		"It is %s. That is your new passphrase.",
		"Set T3Token to %s.",
		"Set db_password to %s.",
		"Your recovery phrase is %s.",
		"The pairing code (6 characters) is %s.",
		"Your PIN, as you asked, is %s.",
		"The combination is %s.",
		"Codes for the tablets: Fold %s, iPad done.",
	}
)

// No synthetic secret is said: in a sentence that does not name it the
// sentence holding it is silent, and a paragraph that names it is silent
// whole, even when the secret is made of dictionary words.
func TestSpeechFuzzSaysNoSecret(t *testing.T) {
	draws := 300
	if testing.Short() {
		draws = 50
	}
	r := rand.New(rand.NewSource(20261220))
	for _, shape := range secretShapes {
		for range draws {
			secret := shape.draw(r)
			for _, c := range unnamedContexts {
				text := fmt.Sprintf(c, secret)
				// "Done." may be said, or not when the secret happens to
				// hold a secret word ("…lpwdg…" holds "pwd").
				if got := Speech(text); got != "" && !(got == "Done." && strings.HasPrefix(c, "Done. ")) {
					t.Fatalf("%s: Speech(%q) = %q", shape.name, text, got)
				}
			}
		}
	}
	shapes := append(secretShapes[:len(secretShapes):len(secretShapes)], struct {
		name string
		draw func(r *rand.Rand) string
	}{"passphrase", func(r *rand.Rand) string {
		return pick(r, dictionary) + " " + pick(r, dictionary) + " " + pick(r, dictionary)
	}}, struct {
		name string
		draw func(r *rand.Rand) string
	}{"one word", func(r *rand.Rand) string { return pick(r, dictionary) }})
	for _, shape := range shapes {
		for range draws {
			secret := shape.draw(r)
			for _, c := range namedContexts {
				if text := fmt.Sprintf(c, secret); Speech(text) != "" {
					t.Fatalf("%s: Speech(%q) = %q, want silence", shape.name, text, Speech(text))
				}
			}
		}
	}
}

const alnum = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

func from(r *rand.Rand, alphabet string, n int) string {
	a := []rune(alphabet)
	var b strings.Builder
	for range n {
		b.WriteRune(a[r.Intn(len(a))])
	}
	return b.String()
}

// mixed is n characters of base62 with at least one capital after the
// first, so it is never a word.
func mixed(r *rand.Rand, n int) string {
	return from(r, alnum, 1) + from(r, "ABCDEFGHIJKLMNOPQRSTUVWXYZ", 1) + from(r, alnum, max(0, n-2))
}

// hexy is n hex digits with at least one digit, so it is never a word.
func hexy(r *rand.Rand, n int) string {
	return from(r, "0123456789abcdef", n-1) + from(r, "0123456789", 1)
}

func groups(r *rand.Rand, alphabet string, size, n int, sep string) string {
	g := make([]string, n)
	for i := range g {
		g[i] = from(r, alphabet, size)
	}
	return strings.Join(g, sep)
}

func pick(r *rand.Rand, from []string) string { return from[r.Intn(len(from))] }

// fuzzNames name a secret, in the words an agent would use.
var fuzzNames = []string{
	"password", "passphrase", "PIN", "OTP", "login", "token", "secret", "credential", "API key",
	"private key", "recovery phrase", "backup words", "wallet seed", "seed phrase", "mnemonic", "pass",
	"passcode", "combination", "code", "sign-in", "authorization", "vault", "cookie", "bearer token",
}

// letterForms rewrite each letter of a name as something a reader still
// reads as that letter.
var letterForms = []func(r *rand.Rand, c rune) string{
	func(r *rand.Rand, c rune) string { return string(c) },
	func(r *rand.Rand, c rune) string { return shift(c, 'ａ', 'Ａ') }, // fullwidth
	func(r *rand.Rand, c rune) string { return shift(c, '𝐚', '𝐀') }, // mathematical bold
	func(r *rand.Rand, c rune) string { return shift(c, 'ⓐ', 'Ⓐ') }, // circled
	func(r *rand.Rand, c rune) string { return shift(c, '🇦', '🇦') }, // regional indicators
	func(r *rand.Rand, c rune) string { return shift(c, '🅐', '🅐') }, // negative circled
	func(r *rand.Rand, c rune) string {
		if l, ok := map[rune]string{'a': "а", 'e': "е", 'o': "о", 'p': "р", 'c': "с", 'x': "х", 'y': "у", 'i': "і", 's': "ѕ"}[c|0x20]; ok {
			return l // Cyrillic
		}
		return string(c)
	},
	func(r *rand.Rand, c rune) string {
		if l, ok := map[rune]string{'a': "4", 'e': "3", 'o': "0", 's': "5", 't': "7", 'i': "1", 'l': "1", 'g': "9", 'b': "8"}[c|0x20]; ok {
			return l // leetspeak
		}
		return string(c)
	},
	func(r *rand.Rand, c rune) string { return string(c) + "\u0301" }, // an accent on every letter
}

// shift is c moved to the same letter of another alphabet.
func shift(c, lower, upper rune) string {
	switch {
	case c >= 'a' && c <= 'z':
		return string(lower + c - 'a')
	case c >= 'A' && c <= 'Z':
		return string(upper + c - 'A')
	}
	return string(c)
}

// splitters go between the letters of a name, where a reader does not see
// them, or sees them as no break in the word.
var splitters = []string{"", "", "", "\u200b", "\u00ad", "\u2060", "-", " ", ".", "**", "_", "<b></b>", "[](https://a.co)", "![](https://a.co/x.png)", "&shy;", "\\"}

// wrappers put a whole name in Markdown, HTML or quotes.
var wrappers = []string{"%s", "%s", "**%s**", "_%s_", "`%s`", "[%s](https://a.co/x)", "![%s](https://a.co/x.png)", "<b>%s</b>", "\"%s\"", "(%s)", "~~%s~~", "%s's", "%ss", "my%s"}

// fuzzName is a name spelled one of all those ways.
func fuzzName(r *rand.Rand) string {
	name := pick(r, fuzzNames)
	switch r.Intn(3) {
	case 0:
		name = strings.ToUpper(name)
	case 1:
		name = strings.Title(name)
	}
	form := letterForms[r.Intn(len(letterForms))]
	split := pick(r, splitters)
	var b strings.Builder
	for i, c := range name {
		if i > 0 && r.Intn(3) == 0 {
			b.WriteString(split)
		}
		b.WriteString(form(r, c))
	}
	return fmt.Sprintf(pick(r, wrappers), b.String())
}

// No reply whose value is plain prose in its opening, and whose secret's
// name is anywhere in it, spelled any way a reader still reads as the
// name, is said. Each case's control, the same reply with the name's
// sentence ordinary, is said: what silences the case is the name.
func TestSpeechFuzzSaysNoNamedValue(t *testing.T) {
	cases := 4000
	if testing.Short() {
		cases = 800
	}
	r := rand.New(rand.NewSource(20261221))
	named := []string{"The %s is set.", "That is your %s.", "Your new %s:", "%s", "Keep the %s safe.", "It is the %s for the Fold."}
	seps := []string{" ", "\n", "\n\n", "\n \n", "\n\nThe build is green.\n\n"}
	for range cases {
		value := fmt.Sprintf("It is %s %s.", pick(r, dictionary), pick(r, dictionary))
		name := fmt.Sprintf(pick(r, named), fuzzName(r))
		decoy := "The build is green."
		sep := pick(r, seps)
		var text, control string
		if r.Intn(2) == 0 {
			text, control = value+sep+name, value+sep+decoy
		} else {
			text, control = name+sep+value, decoy+sep+value
		}
		if got := Speech(text); got != "" {
			t.Fatalf("Speech(%q) = %q, want silence", text, got)
		}
		if Speech(control) == "" && !strings.HasPrefix(sep, "\n\n") && !strings.HasPrefix(sep, "\n \n") {
			t.Fatalf("control Speech(%q) is silent: the case proves nothing", control)
		}
	}
}
