// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"strings"
	"testing"
	"time"
)

// allowlistLeaksR6 are the inputs Gemini's review of 2778a2b7d (round 5,
// 2026-12-20) heard spoken, exactly as reported, by finding, where they are
// in scope: what a cooperating agent or a pasted log could write, and the
// leetspeak and look-alikes that were cheap to close (the Overseer,
// 2026-12-21). The rest is declared out of scope in the commit.
var allowlistLeaksR6 = []string{
	// HIGH-1: a link's title, spaces in its destination, a "<...>"
	// destination, an escaped bracket in a reference label.
	"It is velvet sunset.\n\nThat is your [pa](https://a.co \"x\")ssword.",
	"It is velvet sunset.\n\nThat is your [pa](https://a.co 'x')ssword.",
	"It is velvet sunset.\n\nThat is your [pa](https://a.co\n\"x\")ssword.",
	"It is velvet sunset.\n\nThat is your [pa]( https://a.co)ssword.",
	"It is velvet sunset.\n\nThat is your [pa](https://a.co )ssword.",
	"It is velvet sunset.\n\nThat is your [pa](<1)b>)ssword.",
	"It is velvet sunset.\n\nThat is your [pa](<1 b>)ssword.",
	"It is velvet sunset.\n\nThat is your pa![x](https://a.co/i.png \"t\")ssword.",
	"It is velvet sunset.\n\nThat is your [pa][a\\]b]ssword.\n\n[a\\]b]: https://a.co",
	"It is velvet sunset.\n\nThat is your pa![x][a\\]b]ssword.\n\n[a\\]b]: https://a.co/i.png",
	// HIGH-2: an excused word's letters glued by a mark or an operator.
	"It is velvet sunset.\n\nSet code=x to confirm.",
	"It is velvet sunset.\n\nSet x=code to confirm.",
	"It is velvet sunset.\n\nSet pin=g to confirm.",
	"It is velvet sunset.\n\nSet pass=ed to confirm.",
	"It is velvet sunset.\n\nSet key/board to confirm.",
	"It is velvet sunset.\n\nUse wifi-pin-g now.",
	"It is velvet sunset.\n\nUse my_pin_g now.",
	"It is velvet sunset.\n\nYour PIN—g.",
	"It is velvet sunset.\n\nYour code(x).",
	"It is velvet sunset.\n\nThat is your [PIN](g ).",
	"It is velvet sunset.\n\nThat is your [pass](ed ).",
	"It is velvet sunset.\n\nThat is your [code](x ).",
	// HIGH-3: 2FA, two-factor and creds.
	"Enter 482 on the Fold.\n\nThat is your 2FA.",
	"Enter 482 on the Fold.\n\nThat is your two-factor number.",
	"It is velvet sunset.\n\nThose are your creds.",
	"It is velvet sunset.\n\nSaved to `db_creds`.",
	// HIGH-4: a form feed or vertical tab is not a blank line.
	"Enter 482\n\f\n917 on the Fold.",
	"Enter 482\n\v\n917 on the Fold.",
	"It is velvet sunset.\n\f\n492817.",
	"It is velvet sunset.\n\v\n492817.",
	"Enter OK\n\f\nAI on the Fold.",
	"It is velvet sunset.\n\f\nSee **this**.",
	// MEDIUM-1, the cheap part: "!" and "|" beside a digit, another of
	// them, emphasis or a joiner; "2" as z.
	"It is velvet sunset.\n\nThat is your cr3d3n7!4l.",
	"It is velvet sunset.\n\nThat is your cr3d3n7|4l.",
	"It is velvet sunset.\n\nThat is your 5!gn!n.",
	"It is velvet sunset.\n\nThat is your wa||et.",
	"It is velvet sunset.\n\nThat is your p**!**n.",
	"It is velvet sunset.\n\nThat is your p\u200b!n.",
	"It is velvet sunset.\n\nThat is your authori2e.",
	// MEDIUM-2, the cheap part: dingbat digits, ¡ § ¶, ß.
	"It is velvet sunset.\n\nThat is your p❹ssword.",
	"It is velvet sunset.\n\nThat is your p❶n.",
	"It is velvet sunset.\n\nThat is your c⓿de.",
	"It is velvet sunset.\n\nThat is your s❸cr❸t.",
	"It is velvet sunset.\n\nThat is your l⓿gin.",
	"It is velvet sunset.\n\nThat is your p¡n.",
	"It is velvet sunset.\n\nThat is your pa§§word.",
	"It is velvet sunset.\n\nThat is your ¶assword.",
	"It is velvet sunset.\n\nThat is your ¶in.",
	"It is velvet sunset.\n\nThat is your paßword.",
	"It is velvet sunset.\n\nThat is your PAẞWORD.",
	"It is velvet sunset.\n\nThat is your cꝏkie.",
	"It is velvet sunset.\n\nThat is your vꜷlt.",
	// Relaxation (a), refused: "code" alone names a security code.
	"Your security code is 482.",
	"Your pairing code is 482.",
	"The door code is 482.",
	"Your verification code is velvet sunset.",
	"Enter 482.\n\nThat is your card security code.",
	"It is velvet sunset.\n\nThat is your access code.",
}

// sameMovesR6 are the same moves in sibling shapes: another stem, the
// value in the unit and the name later, the other spellings of 2FA, a
// link tail of each kind around a stem with an image beside it.
var sameMovesR6 = []string{
	"It is velvet sunset.\n\nThat is your [se](https://a.co (t))cret.",
	"It is velvet sunset.\n\nThat is your [lo](<a b> \"t\")![x](u 't')gin.",
	"It is velvet sunset.\n\nThat is your [to](u\t\"t\")ken.",
	"It is velvet sunset.\n\nThat is your [wal]( <u> )let.",
	"It is velvet sunset.\n\nThat is your [re][a\\[b]covery.\n\n[a\\[b]: https://a.co",
	"It is velvet sunset.\n\nThat is your pa[^a\\]b]ssword.",
	"Enter 482 on the Fold.\n\nThat is your 2-FA.",
	"Enter 482 on the Fold.\n\nThat is your 2 FA.",
	"Enter 482 on the Fold.\n\nThat is your ２ＦＡ.",
	"Enter 482 on the Fold.\n\nTurn on 2FAs.",
	"Enter 482 on the Fold.\n\nTurn on **2FA**.",
	"Enter 482 on the Fold.\n\nUse 2-factor.",
	"Enter 482 on the Fold.\n\nUse twofactor.",
	"It is velvet sunset.\n\nSaved to DB_CREDS.",
	"It is velvet sunset.\n\nSet token=x to confirm.",
	"It is velvet sunset.\n\nSet codex=1 to confirm.",
	"It is velvet sunset.\n\nUse the 3keyboard.",
	"It is velvet sunset.\n\nUse wifiping now.",
	"It is velvet sunset.\n\nUse key-board now.",
	"It is velvet sunset.\n\nThat is your p**|**n.",
	"It is velvet sunset.\n\nThat is your [pa](u \"a\\)b\")ssword.",
	"It is velvet sunset.\n\nIf x < 3, see [pa](u \"t\")ssword.\nThen y > 2.",
	"It is velvet sunset.\n\nType \\< then [pa](u \"t\")ssword >.",
	"Enter 482\n\f917 on the Fold.",
	// Each view's own witness: a stem in a destination (as written), a
	// link inside a parenthesis with spaces, nested or escaped (rendered),
	// images as their alt text and a destination with parentheses in it
	// (stripped).
	"It is velvet sunset.\n\nSee [the page](https://a.co/reset-password).",
	"It is velvet sunset.\n\n[a](b pa[](u(v))ssword c)",
	"It is velvet sunset.\n\n[a](b pa[](u\\)v)ssword c)",
	"It is velvet sunset.\n\nThat is your ![reco](u \"t\")![very](v \"t\") phrase.",
	"It is velvet sunset.\n\nThat is your [pa](https://a.co/x_(y) \"t\")ssword.",
	"Enter 482\r\n\f\r\n917 on the Fold.",
	// Bold is taken off the unit only around whole words, and the value
	// rules read what is left.
	"**Enter** **482** **917** on the Fold.",
	"Enter **482** **917** on the Fold.",
	"**OK** **AI** is up.",
	"The **build** is green. Your **PIN** changed.",
	"It is **velvet sunset**.\n\nThat is your **password**.",
	"It is **velvet sunset**.\n\nThat is your **pa**ss.",
	"It is velvet **sunset.\n\nDone.**",
	"It is velvet **sunset**s.",
	"It is v**elvet** sunset.",
}

func TestSpeechSaysNothingAfterRound5Review(t *testing.T) {
	for _, s := range append(append([]string{}, allowlistLeaksR6...), sameMovesR6...) {
		if got := Speech(s); got != "" {
			t.Errorf("Speech(%q) = %q, want silence", s, got)
		}
	}
}

// Bold around whole words is said as the words alone, and the excused
// words still excuse their stem when they stand alone in prose or with
// emphasis, code marks or a possessive around them; a link's or image's
// text that is ordinary is not refused by the blunter views.
func TestSpeechSaysBoldAndPlainWords(t *testing.T) {
	for in, want := range map[string]string{
		"**Done.** The build is green.":                                        "Done. The build is green.",
		"The **build** is green.":                                              "The build is green.",
		"The build is **green**.":                                              "The build is green.",
		"The **build is green**.":                                              "The build is green.",
		"(**Done**) The build is green.":                                       "(Done) The build is green.",
		"“**Done**,” it said.":                                                 "“Done,” it said.",
		"**Done**: the build is green.":                                        "Done: the build is green.",
		"The build is green.\n\nI was typing in `codex`.":                      "The build is green.",
		"The build is green.\n\nIt passed. **Keyboard** works.":                "The build is green.",
		"The build is green.\n\nCodex's spinner is spinning.":                  "The build is green.",
		"The build is green.\n\nSee [the notes](https://a.co \"t\") for more.": "The build is green.",
		"The build is green.\n\nIt is 2 fast and version 2 failed.":            "The build is green.",
		"The build is green.\n\nI am keeping the shipping notes.":              "The build is green.",
		"The build is green.\n\nCheck the field (if x < 3) and go.":            "The build is green.",
		"The build is green.\n\nStep 12 failed; 2 fails remain.":               "The build is green.",
	} {
		if got := Speech(in); got != want {
			t.Errorf("Speech(%q) = %q, want %q", in, got, want)
		}
	}
}

// A "<" after "(" is looked past to its ">" once at most: 2 MB of "(<"
// with no ">" is read in milliseconds; a fresh look for each would take
// half a minute.
func TestClosersIsLinear(t *testing.T) {
	long := strings.Repeat("(<", 1_000_000)
	start := time.Now()
	stripped(long, true)
	if d := time.Since(start); d > linearBound {
		t.Fatalf("2 MB of %q took %v", "(<", d)
	}
}
