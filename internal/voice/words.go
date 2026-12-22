// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	_ "embed"
	"strings"
	"sync"
)

// wordList is the English words a spoken sentence may use: SCOWL (Spell
// Checker Oriented Word Lists, 2020.12.07, by Kevin Atkinson; permissive
// licence, see words.LICENSE), the english, american, british and
// australian word, capitalised-word and contraction lists at sizes 10 to
// 40, lowercased, without possessives or single letters other than "a"
// and "i": 45,760 words. Sizes up to 40 are the common words of a reply with
// their inflections; size 35 alone lacked everyday words ("laptop",
// "setup", "outage"), and size 50 (about 80,000) bought back no more
// silence on the owner's replies (see the commit) while letting in more
// rare short words that a code could happen to spell. Words SCOWL lacks
// that replies to the owner use are in extraWords.
//
//go:embed words.txt
var wordList string

var (
	wordsOnce sync.Once
	wordSet   map[string]bool
)

// words is the word list as a set, built on first use.
func words() map[string]bool {
	wordsOnce.Do(func() {
		wordSet = make(map[string]bool, 46000)
		for _, w := range strings.Split(wordList, "\n") {
			if w != "" && !notWords[w] {
				wordSet[w] = true
			}
		}
	})
	return wordSet
}

// moreWords are the words of six letters or more, all in lowercase, that
// Webster's Second (/usr/share/dict/web2, in the public domain) has and
// the rules below do not already know, sorted, one to a line. Six letters,
// because a short rare word is what a code could happen to spell; at six,
// one random run of letters in twenty thousand is a word. It is searched
// as it lies, so it costs no memory beyond itself.
//
//go:embed words_more.txt
var moreWords string

// inMore is whether w is one of moreWords: a binary search by line.
func inMore(w string) bool {
	lo, hi := 0, len(moreWords) // lines start in [lo, hi)
	for lo < hi {
		mid := (lo + hi) / 2
		start := strings.LastIndexByte(moreWords[:mid], '\n') + 1
		end := start + strings.IndexByte(moreWords[start:], '\n')
		switch line := moreWords[start:end]; {
		case line == w:
			return true
		case line < w:
			lo = end + 1
		default:
			hi = start
		}
	}
	return false
}

// listed is whether w, in lowercase, is a word: listed as it stands, or of
// six letters or more and either in moreWords or an ordinary form of a
// word that is listed (inflected).
func listed(w string) bool {
	if words()[w] || extraWords[w] {
		return true
	}
	if len(w) < 6 || notWords[w] {
		return false
	}
	for i := 0; i < len(w); i++ {
		if w[i] < 'a' || w[i] > 'z' {
			return false
		}
	}
	return inflected(w) || inMore(w)
}

// inflected is whether w is a listed word of four letters or more with one
// ordinary ending ("ticker", "geofences", "scrollable") or beginning
// ("reinstalling", "unreachable") put on it, spelled as English spells it.
func inflected(w string) bool {
	base := func(b string) bool { return len(b) >= 4 && (words()[b] || extraWords[b]) }
	for _, end := range []string{"s", "es", "d", "ed", "r", "er", "rs", "ers", "ing", "ings", "able", "ly", "ness"} {
		b, ok := strings.CutSuffix(w, end)
		if !ok || len(b) < 3 {
			continue
		}
		n := len(b)
		if (end == "d" || end == "r" || end == "rs") && b[n-1] != 'e' ||
			end == "es" && !strings.ContainsRune("shxzoi", rune(b[n-1])) {
			continue // "openr" and "unites" are no forms of open and unit
		}
		if base(b) || end[0] != 's' && base(b+"e") ||
			b[n-1] == b[n-2] && base(b[:n-1]) || // "tapped"
			b[n-1] == 'i' && base(b[:n-1]+"y") { // "retries"
			return true
		}
	}
	for _, start := range []string{"un", "re", "non", "pre", "mis", "sub", "over", "under"} {
		if b, ok := strings.CutPrefix(w, start); ok && base(b) {
			return true
		}
	}
	return false
}

// prefixed is whether w, in lowercase, is a prefix that joins to any word
// and a word of three letters or more ("per-channel", "non-blocking"). Two
// words joined by a hyphen are otherwise a passphrase ("hard-staple",
// "velvet-style") unless the pair itself is in compounds, and a number
// after a prefix ("pre-seven") is a digit.
func prefixed(w string) bool {
	a, b, ok := strings.Cut(w, "-")
	return ok && prefixes[a] && len(b) >= 3 && !numberWords[strings.TrimSuffix(b, "s")] && listed(b)
}

var prefixes = setOf("per non pre post re sub multi semi anti co self")

// numberWords are the numbers spelled as one word, without a plural's s.
var numberWords = setOf(`
zero nought naught nil oh one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen
sixteen seventeen eighteen nineteen twenty thirty forty fifty sixty seventy eighty ninety twentie thirtie fortie fiftie
sixtie seventie eightie ninetie sixe hundred thousand million billion dozen single double triple once twice thrice
first second third fourth fifth sixth seventh eighth ninth tenth eleventh twelfth thirteenth fourteenth fifteenth
sixteenth seventeenth eighteenth nineteenth twentieth thirtieth fortieth fiftieth sixtieth seventieth eightieth
ninetieth hundredth thousandth`)

// notWords are SCOWL entries that are not words of a reply but letter
// pairs a code could spell: plurals of letters and abbreviations.
var notWords = setOf("ci cs es gs ks kw ls ms os rs ts")

// extraWords are everyday words of software replies that SCOWL at size 40
// lacks, said as written in lowercase or with a capital first.
var extraWords = setOf(`
app apps worktree worktrees submodule submodules repo repos config configs timeout timeouts runtime
runtimes endpoint endpoints installer installers docs dev devs rebase rebased scratchpad
online offline logout username usernames screenshot screenshots plugin plugins workflow workflows
timestamp timestamps widget widgets codebase backend frontend hostname dropdown changelog async
unpair unpaired unpairing unpairs transcriber decompiler daemons vendored masker unix queueing
runnable swappable reinstall reinstalled unmodeled oi
applet applets callback callbacks viewport standalone allowlist metadata startup startups backtick backticks
uptime newline newlines handoff handoffs geofence geofences geofencing lifecycle glyph glyphs rollout rollouts
keystore whitespace websocket midpoint popup popups roadmap filesystem cooldown tradeoff tradeoffs schema schemas
inline hex mic mics emoji emojis bleep bleeps bleeped emulator emulators timeline timelines autocorrect autofill
checkbox checkboxes toolbar tooltip tooltips webpage webpages podcast podcasts hotspot hotspots touchscreen
geolocation subnet symlink symlinks changelogs rebuild rebuilds rebuilt lookups wifi
loopback diff diffs webhook webhooks microservice microservices keymap keymaps middleware localhost
`)

// names are the words outside the dictionary that replies to the owner use,
// each exactly as it is written: names of devices, people, products and
// projects, acronyms (an acronym is spoken only if it is here) and their
// plurals where they take one. A name may take a possessive ("iPad's"),
// nothing else, and is known only in its own casing ("fOlD", "IPAD" are
// not). A name that is already a word (Fold, Gemini, Swift) is in the word
// list, not here. A name is a word that cannot carry a value: never a
// code, a number or a word of letters that could be one.
var names = setOf(`
Pippa Tarnby Jevons jevons Grok Codex iPad iPads iPhone iPhones Mac Macs MacBook MacBooks Spyder spyder Claude
Haiku Mythos Luau luau Lua iOS macOS iPadOS iCloud GitHub GitLab T3 M4 Mnemo mnemo cv Xcode Gmail Google
Tailscale Soniox Antigravity Bullseye bullseye PetClinic OpenJDK Kotlin Java Golang
TypeScript JavaScript JSON YAML Wi-Fi WiFi Bluetooth USB SSH API APIs URL URLs URI JVM HTTP HTTPS
CPU CPUs GPU GPUs RAM SSD SSDs UI UX OS PR PRs CI OK TTS AI LLM LLMs MCP SDK SDKs IDE CLI PDF PDFs
HTML CSS SQL DNS IP TCP TLS VPN VM VMs LAN ID IDs FAQ ETA FYI TBD AM PM US UK EU NSW SMS QR
sqlpipe sqlift Squz squz SQLite IoT TestFlight OpenAI ChatGPT Cloudflare Samsung YouTube WhatsApp
Melbourne Sydney Debian Ubuntu
a.m p.m vs VS GB MB KB TB GiB MiB REST Bitdefender Loadmon Vineflower
`)

// compounds are hyphenated words of words, said as written in lowercase or
// with a capital first.
var compounds = setOf(`
swipe-to-reveal car-mode top-bar live-location byte-for-byte fast-forward sub-agent sub-agents re-pair
end-to-end self-contained state-of-the-art follow-up follow-ups built-in set-up
text-to-speech speech-to-text step-by-step up-to-date out-of-date one-off re-run re-runs
cut-off cut-offs wake-up wake-ups start-up shut-down clean-up pop-up pop-ups drop-down
add-on add-ons opt-in opt-out hand-off hand-offs trade-off trade-offs check-in check-ins stand-alone
top-left top-right bottom-left bottom-right left-hand right-hand side-by-side back-to-back
half-finished half-done read-only write-only read-write hands-free always-on well-known so-called brand-new
back-end front-end client-side server-side full-screen on-screen off-screen on-device in-app in-memory in-place
real-time run-time day-to-day long-running long-lived short-lived long-term short-term high-level low-level
open-source open-ended user-facing user-friendly thread-safe type-safe fail-safe event-driven command-line
cross-platform case-sensitive case-insensitive fine-grained time-consuming error-prone worst-case best-case
`)

// spokenNames are names said otherwise than written.
var spokenNames = map[string]string{"e.g": "for example", "E.g": "for example", "i.e": "that is", "I.e": "that is"}
