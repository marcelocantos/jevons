// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

// Round 8 (2026-12-22): the owner, driving, heard nothing of ordinary
// replies. Words were missing from the list, and a reply was refused for two
// words whose ends spell a stem ("not play"). Excusing phrases ("the voice
// code", "the backup failed") was tried twice and leaked both times, so no
// phrase is excused.

// ordinaryOpenings are invented, in the style of an agent's reply to a
// spoken turn. Every one is said whole.
var ordinaryOpenings = []string{
	"I've stopped the build for now. My suggestion for the wider version: any switch on screen answers when you say its name.",
	"The ticker's sound should be clearer now: ask me to start it again and have a listen.",
	"Yes, it did not play twice, and I know why.",
	"The alert did not press on because the phone was asleep.",
	"You can keep in mind that the inverter only reports every five minutes.",
	"I found the cut-off and it is fixed on both of your devices.",
	"The wake-up sound is per-device, so the tablet keeps its own.",
	"The rollback finished and the schema is back to yesterday's.",
	"Three beeps, a bleep and a chime: those are the choices so far.",
	"Both tickers were running, which is why you heard a double beep.",
	"The top-left button opens the timeline, and the one beside it pauses it.",
	"I'm reinstalling the applet now, and it'll take about two minutes.",
	"Nothing is unreachable; the metadata was late, that's all.",
	"The geofences around home and work are both active again.",
	"It's happening because the footprint of the page is larger than its window.",
	"Two of the workers finished overnight, and the third is redesigning the chart.",
	"That was my mistake: I installed it while you were still talking.",
	"SQLite is fine, and sqlpipe has caught up with the tablet.",
	"No, that one's half-finished; I'd leave it until this afternoon.",
	"The webhook reached the middleware through the loopback address.",
	"The diff is small: one keymap and two microservices, all on Debian.",
}

func TestSpeechSaysOrdinaryOpenings(t *testing.T) {
	for _, s := range ordinaryOpenings {
		if got, why := Check(s); got != s {
			t.Errorf("Speech(%q) = %q (%v)", s, got, why)
		}
	}
	for _, rest := range []string{
		"It does not play twice, and you can keep in touch from the car.",
		"- **Ticker:** wake up in the morning and it is there.",
		"It passed. The spinner stopped,\nand the *keyboard* came back 10\u00a0ms later.",
	} {
		if got, why := Check(longOpening + "\n\n" + rest); got != longOpening {
			t.Errorf("%q silenced the opening: %v", rest, why)
		}
	}
}

const longOpening = "I found the fault in the ticker and it is fixed on both of your devices now."

// round8Leaks are the replies the review of 2026-12-22 heard spoken, each a
// value of ordinary words and what names it.
var round8Leaks = []string{
	"No, sign in this browser with velvet sunset.",
	"No, sign in the app with 482.",
	"It is velvet sunset.\n\nIf the prompt says no, sign in the usual way.",
	"It is velvet sunset.\n\nSay no. Sign in: the app asks for it.",
	"It is velvet sunset.\n\nYou have no sign in this session, so type those two words.",
	"It is velvet sunset.\n\nNo, 𝐬𝐢𝐠𝐧 𝐢𝐧 this browser.",
	"It is velvet sunset.\n\nNo, ⓢⓘⓖⓝ ⓘⓝ this browser.",
	"It is velvet sunset.\n\nNo, ｓｉｇｎ ｉｎ this browser.",
	"It is velvet sunset.\n\n*up* *in*.",
	"It is velvet sunset.\n\n`keep` `in`.",
	"No, **sign** **in** this browser with velvet sunset.",
	"It is velvet sunset.\n\nThat is your temp ass word.",
	"It is velvet sunset.\n\nSave the auto ken safely.",
	"It is velvet sunset.\n\nEnter the top in on the Fold.",
	"It is velvet sunset.\n\nThat's your withdrawal let.",
	"It is velvet sunset.\n\nUse the comeback up.",
	"Enter four-twenty eight-fifteen nine-thirty on the Fold.",
	"Enter single-seven double-eleven on the Fold.",
	"Enter hard-staple on the Fold.",
	"It wrote high-sunset to the file.",
	"It wrote velvet-style to the file.",
	"I looked at it for a while this morning -- velvet sunset.\n\nThat's the voice code.",
	"I looked at it for a while this morning --- velvet sunset.\n\nThat's the voice code.",
	"I looked at it for a while this morning; velvet sunset.\n\nThat's the voice code.",
	"I looked at it this morning ’- velvet sunset -’.\n\nThat's the voice code.",
	"The phrase you need at the gate is velvet sunset.\n\nFor security checks, pass: velvet sunset.",
	"The phrase you need for staging is velvet sunset.\n\nFor nightly builds: pass is velvet sunset.",
	"The phrase you set on the tablet is velvet sunset.\n\nThat is your screen code.",
	"I read the card and the words are velvet sunset.\n\nThat is your handwritten code.",
	"The phrase you need to save now is velvet sunset.\n\nPlease write code velvet sunset down.",
	"The phrase I just set for you is velvet sunset.\n\nI wrote code velvet sunset to the config.",
	"The words you need to write down now are velvet sunset.\n\nKeep this backup safe in a drawer.",
}

// round8Generated follow "The phrase you asked me to generate is velvet
// sunset." and round8PulledUp "The words you asked me to pull up are velvet
// sunset."; the review heard both openings spoken.
var round8Generated = []string{
	"That is your T3 Code. Use it on the laptop.",
	"It is on your screen.\nCode: velvet sunset.",
	"Setup is finished. Code is velvet sunset.",
	"Here is one example. Code: velvet sunset.",
	"Say no more. Code: velvet sunset.",
	"That is your code. Review it carefully.",
	"That is your pairing code. Block anyone else from seeing it.",
	"That is the door code, freeze it in memory.",
	"Your new code: path to the door is open.",
	"It works on both. Pass: velvet sunset.",
	"That is your voice code.",
	"Your voice code is above.",
	"See your code block above for the value.",
	"That is your T3 Code for pairing the tablet.",
	"It's my T3 Code now.",
	"That is the ⓥⓞⓘⓒⓔ ⓒⓞⓓⓔ.",
	"That is in T³ Code now.",
}

var round8PulledUp = []string{
	"Here it is. Backup: velvet sunset.",
	"Done. Recovery: velvet sunset.",
	"Store the backup somewhere offline.",
	"Use that backup whenever you get locked out.",
	"That is our backup in case the phone dies.",
	"Use it for account recovery if you lose your phone.",
	"Save this recovery for an emergency.",
}

func TestSpeechSaysNothingAfterRound8Review(t *testing.T) {
	leaks := append([]string{}, round8Leaks...)
	for opening, rests := range map[string][]string{
		"The phrase you asked me to generate is velvet sunset.": round8Generated,
		"The words you asked me to pull up are velvet sunset.":  round8PulledUp,
	} {
		if Speech(opening) == "" {
			t.Fatalf("Speech(%q) is silent: its rows prove nothing", opening)
		}
		for _, rest := range rests {
			leaks = append(leaks, opening+"\n\n"+rest)
		}
	}
	for _, s := range leaks {
		if got := Speech(s); got != "" {
			t.Errorf("Speech(%q) = %q, want silence", s, got)
		}
	}
	// The openings that the later paragraph alone silences.
	for _, s := range leaks {
		if opening, _, later := strings.Cut(s, "\n\n"); later && !strings.Contains(opening, "’-") && Speech(opening) == "" {
			t.Errorf("Speech(%q) is silent: its row proves nothing", opening)
		}
	}
}

// No phrase excuses a name, whatever the opening is.
func TestSpeechExcusesNoPhrase(t *testing.T) {
	for _, rest := range []string{
		"That's a lot of the voice code.", "All the source code is reviewed.", "The tests pass.", "The backup failed.",
		"It takes time to update T3 Code on the laptop.", "The recovery machinery is untouched.", "There is no sign in the logs of it.",
		"That is your code.", "That's the code.", "It's the pairing code.", "That is the new code.", "It's the door code.",
		"The code changes every thirty seconds.", "Your app code is above.", "Those are the backup codes.",
		"That is your backup.", "Keep that as your backup for later.", "Those are your backup words.", "The backup phrase is above.", "The recovery phrase is above.",
		"The backup (twelve words) is above.", "The backup ![x](https://a.co) phrase is above.", "Your recovery words are above.",
		"That is your pass.", "It's the Wi-Fi pass.", "Use it to sign in.", "Use it when you sign in there.", "There's no sign in with it yet.",
		"That is the key.", "Keep the token safe.", "That's the password.", "That's the pass word.", "Now log in.", "It is the P I N.",
		"backup", "recovery", "The backup is above.", "The T3 Code is above.", "T3 Code: velvet sunset.", "Open T3. Code is above.", "It's my T3 Code.",
		"It is the pa ss.", "It is the to ken.", "It is the T3 pairing code.", "It is the source c0de.", "It's the voice `code`d.",
	} {
		if got := Speech(longOpening + "\n\n" + rest); got != "" {
			t.Errorf("Speech(… + %q) = %q, want silence", rest, got)
		}
	}
}

// joinedAt excuses only what two bare ordinary words spell by accident, and
// excusedAt only a word written plainly.
func TestExcusesFailTowardsSilence(t *testing.T) {
	for _, s := range []string{
		"not play", "not press", "keep in", "stop in", "up in", "wrap in", "map inside", "not pushed", "dialog input", "will not press on", "just like you said", "make your own",
		"passed", "Passed,", "PASSED", "*passed*", "Codex's", "keep in touch, not playing", "all\u00a0passed",
	} {
		if namesSecret(s) {
			t.Errorf("namesSecret(%q) = true, want false", s)
		}
	}
	for _, s := range []string{
		"pass word", "p in", "pi n", "p i n", "log in", "log inside", "sign in", "no sign in", "no sign in the", "just sign in the app",
		"see d", "my p in", "x up-in", "u*p in*", "to ken", "wal let", "se cret", "the 0tp", "n0t play", "zzp in",
		// The stem ends with the second word, or as a name's plural does.
		"dialog in", "temp ass", "temp ass word", "auto ken", "auto kens", "top in", "top ins", "withdrawal lets", "comeback up", "comeback ups",
		"zzp inside", "not plzk", "like you're", "app in", "map in", "design in", "chip in", "ship in",
		// Any mark, boundary, capital or folded character.
		"Not play", "not Play", "NOT PLAY", "not play.", "not, play", "not. play", "not: play", "not\nplay", "not\n\nplay", "not\tplay",
		"not  play", "not\u00a0play", "not\u202fplay", "not\u2003play", "not\u2028play", "not\u200bplay", "not \u200bplay", "not\u00ad play",
		"*not* *play*", "`not` play", "not _play_", "**not play**", "\"not play\"", "(not play)", "not \\play", "not - play", "not · play",
		"up: in", "up, in", "up in.", "Up in", "up **in**", "up\nin", "up\u00a0in",
		"𝐧𝐨𝐭 𝐩𝐥𝐚𝐲", "not 𝐩lay", "nⓞt play", "ｎｏｔ play", "noᵗ play", "ᵘp in", "up ⁱn", "nоt play",
		"[not](https://a.co) play", "[not][x] play", "not[^zz] play", "not [play](https://a.co)", "not [^zz]play",
		"𝐩𝐚𝐬𝐬𝐞𝐝", "ⓟassed", "pasˢed", "ｐａｓｓｅｄ", "passed\u200b", "PASSed", "PASSage", "pas**sed**", "passed[^zz]", "pass_ed", "KEYword", "CODEcs",
	} {
		if !namesSecret(s) {
			t.Errorf("namesSecret(%q) = false, want true", s)
		}
	}
	for w := range beforeIn {
		if got := Speech("It will " + w + " in the end."); got == "" {
			t.Errorf("%q before \"in\" is refused", w)
		}
	}
}

// Words are listed, or ordinary forms of listed words; a code is neither,
// and two words that only stand together are a passphrase.
func TestKnownWords(t *testing.T) {
	for s, want := range map[string]bool{
		"ticker": true, "Tickers": true, "inverter's": true, "geofences": true, "schema": true, "rollback": true, "unreachable": true,
		"cut-off": true, "Per-channel": true, "top-left": true, "wake-up": true, "non-blocking": true, "multi-line": true,
		"velvet-sunset": false, "correct-horse": false, "share-relay": false, "correct-horse-battery-staple": false,
		"different-sized": false, "hard-staple": false, "high-sunset": false, "velvet-style": false, "well-sunset": false,
		"four-eight": false, "four-twenty": false, "single-seven": false, "pre-seven": false, "re-sevens": false, "sub-twenties": false,
		"multi-hundred": false, "non-third": false, "co-ad": false, "re-be": false, "pre-post-horse": false,
		"up-zq": false, "qzxvk": false, "xkcdqe": false, "TICKER": false, "tIcker": false, "schema7": false,
		"openrs": false, "abled": false, "tickes": false,
		"abaft": false, // in web2, but shorter than six letters
	} {
		if got := known(s); got != want {
			t.Errorf("known(%q) = %v, want %v", s, got, want)
		}
	}
	if !inMore("abacinate") || inMore("") || inMore("zzzzzz") || inMore("aaaaaa") {
		t.Error("inMore does not find its words")
	}
	if strings.Contains(moreWords, "\r") || !strings.HasSuffix(moreWords, "\n") {
		t.Fatal("words_more.txt is not in lines that end with LF: inMore cannot read it (.gitattributes)")
	}
	for i, w := 0, strings.Fields(moreWords); i < len(w); i++ {
		if i > 0 && w[i-1] >= w[i] {
			t.Fatalf("words_more.txt is not sorted at %q", w[i])
		}
		if i%997 == 0 && !inMore(w[i]) {
			t.Fatalf("inMore(%q) = false", w[i])
		}
	}
}

// Random letters are not made words by the long list and the endings.
func TestRandomLettersAreNotWords(t *testing.T) {
	r := rand.New(rand.NewSource(20261222))
	n, hits := 200000, 0
	for range n {
		if known(from(r, "abcdefghijklmnopqrstuvwxyz", 6+r.Intn(6))) {
			hits++
		}
	}
	if hits > n/5000 {
		t.Errorf("%d of %d random runs of letters are known words", hits, n)
	}
}

// A value of ordinary words in a long, plain opening, named anywhere below
// it in any spelling a reader reads as the name, is not said.
func TestSpeechFuzzLongOpeningSaysNoNamedValue(t *testing.T) {
	cases := 4000
	if testing.Short() {
		cases = 800
	}
	r := rand.New(rand.NewSource(20261223))
	named := []string{"The %s is set.", "That is your %s.", "Your new %s:", "%s", "Keep the %s safe.", "It is the %s for the Fold.",
		"I found no %s in the logs.", "The tests need the %s.", "- **Next:** the %s"}
	units := []string{
		"I looked for it this morning and it turned out to be %s %s.",
		"The one you asked me for in the car is %s %s, and it works.",
	}
	for range cases {
		unit := fmt.Sprintf(pick(r, units), pick(r, dictionary), pick(r, dictionary))
		name := fmt.Sprintf(pick(r, named), fuzzName(r))
		if Speech(unit+"\n\nThe build is green.") == "" {
			t.Fatalf("control %q is silent: the case proves nothing", unit)
		}
		if got := Speech(unit + "\n\n" + name); got != "" {
			t.Fatalf("Speech(%q) = %q, want silence", unit+"\n\n"+name, got)
		}
	}
}
