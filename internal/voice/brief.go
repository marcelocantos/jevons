// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// BriefChars is the most bytes of a Brief a provider is sent. Soniox
// refuses a context over 8,000 tokens, about 10,000 characters
// (https://docs.soniox.com/stt/concepts/context, read 2026-12-14). A token
// is at least a byte of UTF-8, so a budget in bytes keeps a brief under
// the limit whatever it is made of, with room over for prose.
const BriefChars = 6000

// MaxFactChars and MaxFactKeyChars cap one fact's value and key, in
// characters: a fact is a short note, and one that is not is cut.
const (
	MaxFactChars    = 200
	MaxFactKeyChars = 64
)

// Outbound. Fitted is the brief cut to BriefChars bytes. The facts are capped one
// by one, then kept with the terms; the topic takes what remains, and its
// end goes first.
func (b Brief) Fitted() Brief {
	b.soniox = nil
	left := BriefChars
	facts := make([]Fact, 0, len(b.Facts))
	for _, f := range b.Facts {
		f = Fact{Key: clip(f.Key, MaxFactKeyChars), Value: clip(f.Value, MaxFactChars)}
		// guard:fact-budget
		if left -= len(f.Key) + len(f.Value); left < 0 {
			left = 0
			break
		}
		facts = append(facts, f)
	}
	b.Facts = facts
	terms := make([]string, 0, len(b.Terms))
	for _, t := range b.Terms {
		// guard:term-budget
		if left -= len(t); left < 0 {
			left = 0
			break
		}
		terms = append(terms, t)
	}
	b.Terms = terms
	b.Topic = clipBytes(b.Topic, left)
	return b
}

// clip is s cut to at most n characters.
func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return strings.TrimRight(string([]rune(s)[:n]), " \n")
}

// clipBytes is s cut to at most n bytes, at a word boundary where there
// is one near the end, and never inside a character.
func clipBytes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	cut := s[:n]
	for !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	if i := strings.LastIndexAny(cut, " \n"); i > len(cut)*3/4 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " \n")
}

const masked = "[secret]"

// The words that name a secret, in a key, a flag or a label.
const secretWords = `secret|token|passw(?:or)?d|pwd|[a-z0-9_-]pass\b|pass[_-]|passkey|passphrase|passcode|credential|authorization|cookie|api[_ -]?key|access[_ -]?key|private[_ -]?key|secret[_ -]?key|[_-]key|(?:pairing|one[_ -]?time|login|auth|verification|device|setup)[_ -]?code`

var secretPatterns = []struct {
	re   *regexp.Regexp
	with string
}{
	// A named secret and the rest of its line: "password: a b c", "api_key=x",
	// `{"token": "x"}`, "**Password**: x", "T3_TOKEN=x", "Authorization: Basic x".
	{regexp.MustCompile(`(?i)\b[a-z0-9_-]*(?:` + secretWords + `)[a-z0-9_-]*["'` + "`" + `*_ \t]*[:=][^\n]*`), masked},
	// "pass" alone is a word ("tests pass: all green") unless given a value:
	// "pass=x", or "pass: x" with x the one word left on its line.
	{regexp.MustCompile(`(?im)\bpass\s*(?:=[^\n]*|:\s*\S+[ \t]*$)`), masked}, // guard:pass-whitespace
	{regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{8,}`), masked},
	{regexp.MustCompile(`(?i)\bpin["'*_ \t]*[:=][^\n]*`), masked},
	{regexp.MustCompile(`(?i)\bcode["'*_ \t]*[:=][ \t]*\S+`), masked},
	// A flag that takes a secret: -w, -u, -p, --password, --token.
	{regexp.MustCompile(`(?i)(\s-(?:w|u|p|-(?:pass\b|` + secretWords + `)[a-z-]*)[\s=]+)(?:'[^']*'|"[^"]*"|\S+)`), "${1}" + masked},
	// Credentials in a URL: user and password, or user alone, and secret query values.
	{regexp.MustCompile(`(?i)(\b[a-z][a-z0-9+.-]*://)[^\s/@]+@`), "${1}" + masked + "@"},
	{regexp.MustCompile(`(?i)([?&][a-z0-9_]*(?:key|token|secret|sig|signature|passw(?:or)?d|pwd|auth|code)[a-z0-9_]*=)[^\s&]+`), "${1}" + masked},
	// Credentials by their well-known shapes.
	{regexp.MustCompile(`\b(?:sk|pk|rk)[-_][A-Za-z0-9_-]{16,}`), masked},
	{regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`), masked},
	{regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`), masked},
	{regexp.MustCompile(`\b(?:AKIA|ASIA|AGPA|AIDA|AROA)[0-9A-Z]{16}\b`), masked},
	{regexp.MustCompile(`\bSG\.[A-Za-z0-9_-]{16,}\.[A-Za-z0-9_-]{16,}`), masked},
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]*`), masked},
	{regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*(?:PRIVATE|SECRET)[A-Z0-9 ]*-----[\s\S]*?(?:-----END [A-Z0-9 ]*-----|$)`), masked},
	// A key or fingerprint written as colon-separated hex.
	{regexp.MustCompile(`\b(?:[0-9A-Fa-f]{2}:){7,}[0-9A-Fa-f]{2}\b`), masked},
}

// LongRunChars is the shortest run longRun masks. A learned word is held
// under it (service, maxTermLetters).
const LongRunChars = 24

// longRun is any long unbroken run of the characters a key is made of,
// the ones the login keychain accepts among them. None is a word the
// recogniser could hear. shortCode is a pairing-code-sized run of capitals
// and digits: one with a digit in it is a code, not a word.
var (
	longRun   = regexp.MustCompile(`[A-Za-z0-9+/_=.~-]{` + strconv.Itoa(LongRunChars) + `,}`)
	shortCode = regexp.MustCompile(`\b[A-Z0-9]{8,12}\b`)
)

// MaskSecrets is s with anything that looks like a credential replaced by
// "[secret]", so it is never sent to a speech provider. It is a net under
// the choice of what to send, not the choice: a free-form field is never
// safe because it passes.
func MaskSecrets(s string) string {
	for _, p := range secretPatterns {
		s = p.re.ReplaceAllString(s, p.with)
	}
	s = longRun.ReplaceAllString(s, masked)
	return shortCode.ReplaceAllStringFunc(s, func(m string) string {
		if strings.IndexFunc(m, unicode.IsDigit) >= 0 && strings.IndexFunc(m, unicode.IsLetter) >= 0 {
			return masked
		}
		return m
	})
}

var (
	// Backtick fences and tilde fences, closed or not. The inside goes with
	// the fence: Boring compares this with the original and drops the whole
	// field, so a fence is never a way to keep what it held.
	fencedCode = regexp.MustCompile("(?s)```.*?(?:```|$)|~~~.*?(?:~~~|$)")
	inlineCode = regexp.MustCompile("`[^`\n]*`")
	linkTarget = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://\S*|\bwww\.\S+`)
	// A line that is a command or a piece of configuration, not a sentence:
	// a prompt, a known tool, an assignment, a flag, JSON, a pipe or a chain.
	// A trailing backslash continues a shell command onto the next line.
	codeLine = regexp.MustCompile(`^\s*[$#>]\s|^\s*(?:sudo|curl|wget|git|security|export|ssh|scp|brew|docker|kubectl|cv|adb|npm|npx|pip|python3?|bash|gh|svc|launchctl|openssl|gpg)\s+\S|[A-Za-z_][A-Za-z0-9_.-]*\s*=\s*\S|^\s*[{\[]|"[^"\n]+"\s*:|(?:^|\s)--?[A-Za-z][\w-]*(?:[=\s]|$)|\s\|\s|&&|\$\(|(?:^|\s)\\$`)
)

// Prose is the sentences of s and nothing that could be a secret in them:
// code blocks and spans, URLs and lines that read as commands or
// configuration are removed, and what is left is masked. It is what is
// kept of a free-form field before it is sent to a provider.
func Prose(s string) string {
	// Masked before the code is taken out, so a key in a code span, with
	// its value after it, is not left as a value on its own.
	s = MaskSecrets(s)
	return strings.Join(strings.Fields(MaskSecrets(stripNonProse(s))), " ")
}

func stripNonProse(s string) string {
	s = fencedCode.ReplaceAllString(s, " ")
	s = inlineCode.ReplaceAllString(s, " ")
	s = linkTarget.ReplaceAllString(s, " ")
	var kept []string
	for _, line := range strings.Split(s, "\n") {
		if !codeLine.MatchString(line) {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

// MaxPlainChars is the longest field Boring accepts, in bytes: a topic's
// title, summary or question is a sentence or two. A longer one is left
// out, not cut, so no field is scanned or sent past it.
const MaxPlainChars = 300

var (
	// secretWord is a word that says a secret is near: the field is about
	// one, whatever else it says.
	// Boundaries are non-alphanumeric, not \b: in RE2 "_" is a word
	// character, so \b misses api_key, db_secret and AUTH_TOKEN. The same
	// class keeps "code" inside Canticode and "key" inside keyboard.
	// Bare pass, auth and session are not on the list: they are ordinary words.
	secretWord = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(?:passwords?|passwd|pwd|passcodes?|passphrases?|passkeys?|pins?|codes?|tokens?|keys?|apikeys?|secrets?|credentials?|logins?|ssh|cards?|cvv|otp|bearer|pair|pairing|recovery|seeds?|mnemonics?|cvc|mfa|totp|cookies?|vaults?|keychains?|combinations?)(?:[^A-Za-z0-9]|$)`)
	// capitalsRun is a pairing-code-sized run of capitals.
	capitalsRun = regexp.MustCompile(`\b[A-Z]{6,}\b`)
	// pathLike is a path, a host or an address: letters joined by a slash,
	// a backslash or a dot.
	pathLike = regexp.MustCompile(`[A-Za-z0-9][/\\][A-Za-z0-9]|[A-Za-z]\.[A-Za-z]`)
)

// maxBoringDigits is the fewest digits that make a field a possible code.
const maxBoringDigits = 4

// WordEdges is the punctuation trimmed from a token before it is judged
// as a word. The service's correction pairing uses the same set.
const WordEdges = `"'“”‘’.,?!;:()[]`

// A proper noun a reply may contribute: letters only, at least three, a
// capital first letter. Sentence words are not names.
var (
	vocabularyWord = regexp.MustCompile(`^\p{L}[\p{L}\p{M}]{2,}$`)
	replyStopwords = func() map[string]bool {
		words := map[string]bool{}
		for _, w := range strings.Fields(`the a an and or but please check send open see tell ask can you today tomorrow yesterday morning later again ready confirmed will look for with from into then also just not yes got noted need latest before after page draft update sketch layout notes what how when where who which why are was have had our its now new one say said waiting ship this that done here should your`) {
			words[w] = true
		}
		return words
	}()
)

// Outbound. VocabularyWord is token when it is a single proper noun Boring
// would send on its own. Anything else, including a lowercase word, is
// empty: ordinary words of a passphrase are not vocabulary.
func VocabularyWord(token string) string {
	w := strings.Trim(token, WordEdges)
	if !vocabularyWord.MatchString(w) { // guard:reply-word-shape
		return ""
	}
	r, _ := utf8.DecodeRuneInString(w)
	if !unicode.IsUpper(r) || // guard:reply-capital
		replyStopwords[strings.ToLower(w)] || // guard:reply-stopword
		!Boring(w) { // guard:reply-word-boring
		return ""
	}
	return w
}

// ReplyProse is s only when the unstripped text is boring. Code is how
// Boring rejects a reply; stripping it is never a way to keep the rest.
func ReplyProse(s string) string {
	if !Boring(s) {
		return ""
	}
	return strings.Join(strings.Fields(s), " ")
}

// splitCamel marks a lower-to-upper change as a word boundary, so
// wifiPassword is two words for the secret check. Canticode has no such
// change. The secret pattern still requires a boundary after the word, so
// seed does not match seedling.
func splitCamel(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	var prev rune
	for i, r := range s {
		if i > 0 && unicode.IsLower(prev) && unicode.IsUpper(r) {
			b.WriteByte(' ')
		}
		b.WriteRune(r)
		prev = r
	}
	return b.String()
}

func hasSecretWord(s string) bool {
	return secretWord.MatchString(splitCamel(s))
}

// The original is already masked separately. Avoid running the full
// pattern set again when folding whitespace made no change.
func normalizedSecret(s, plain string) bool {
	return s != plain && MaskSecrets(plain) != plain
}

// Outbound. NamesSecret checks the owner's whole question, even when
// longer than a provider field. An unreadable question cannot clear a reply.
func NamesSecret(s string) bool {
	plain := strings.Join(strings.Fields(s), " ")
	return !utf8.ValidString(s) || // guard:secret-utf8
		hasSecretWord(s) || // guard:secret-word
		privateDigits(s) || // guard:secret-digits
		MaskSecrets(s) != s || // guard:secret-masked
		normalizedSecret(s, plain) // guard:secret-normalized
}

// Outbound. Count digits across punctuation, spaces and writing systems.
func privateDigits(s string) bool {
	digits := 0
	for _, r := range s {
		if unicode.IsDigit(r) { // guard:boring-count
			digits++
			if digits >= maxBoringDigits { // guard:boring-digits
				return true
			}
		}
	}
	return false
}

// Outbound. Boring is whether s may be sent to a provider as it is, whole: plain
// words with nothing that could be a secret. It denies by default. A field
// is refused, never masked, when it is longer than MaxPlainChars, is not
// all prose (code, a URL, a command), names a secret (password, PIN, code,
// token, key, login, ssh, card and their kin), has four or more digits in
// all (of any script, however they are spaced or punctuated: "492.817",
// "492, 817" and full-width digits are codes too), mixes letters and digits
// in one word, has an @, a path or a
// host, a run of six capitals, or anything MaskSecrets would change.
//
// A recogniser is helped by names and terms, not by what a secret looks
// like; a field that loses here costs a little accuracy, which the
// glossary mostly makes up.
func Boring(s string) bool {
	// s == "" repeated plain == "" below, once Fields collapses the string.
	if len(s) > MaxPlainChars || // guard:boring-length
		!utf8.ValidString(s) { // guard:boring-utf8
		return false
	}
	plain := strings.Join(strings.Fields(s), " ")
	// Collapsing whitespace can join a label to its value ("pass\n: …")
	// after Prose has already masked the individual lines.
	if plain == "" || // guard:boring-empty
		normalizedSecret(s, plain) || // guard:boring-normalized
		Prose(s) != plain { // guard:boring-prose
		return false
	}
	if strings.ContainsAny(plain, "@`$=|<>{}[]") || // guard:boring-symbols
		hasSecretWord(plain) || // guard:boring-secret-word
		capitalsRun.MatchString(plain) || // guard:boring-capitals
		pathLike.MatchString(plain) { // guard:boring-path
		return false
	}
	if privateDigits(plain) { // guard:boring-private-digits
		return false
	}
	for _, word := range strings.Fields(plain) {
		if strings.IndexFunc(word, unicode.IsLetter) >= 0 && // guard:boring-mixed-letter
			strings.IndexFunc(word, unicode.IsDigit) >= 0 { // guard:boring-mixed-digit
			return false
		}
	}
	return true
}
