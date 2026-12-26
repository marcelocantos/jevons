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

// SampleText is the sentence a voice is auditioned with on the Mac.
const SampleText = "Hello. This is the voice your replies will be read in."

// CommandsOnScreen is said for a reply that opens with a code block:
// shell syntax read aloud is noise.
const CommandsOnScreen = "The commands are on the screen."

var (
	fenceOpen  = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")
	headingTag = regexp.MustCompile(`^ {0,3}#+(?:[ \t]+|$)`)
	listItem   = regexp.MustCompile(`^[ \t]*(?:[-*+]|\d+[.)])[ \t]+(?:\[[ xX]\][ \t]+)?`)
	quoteTag   = regexp.MustCompile(`^ {0,3}(?:>[ \t]?)+`)
	ruleLine   = regexp.MustCompile(`^ {0,3}(?:(?:-[ \t]*){3,}|(?:\*[ \t]*){3,}|(?:_[ \t]*){3,}|=+)$`)
	tableRule  = regexp.MustCompile(`^[ \t]*\|?[ \t]*:?-+:?[ \t]*(?:\|[ \t]*:?-+:?[ \t]*)*\|?[ \t]*$`)
	placeLink  = regexp.MustCompile(`\[\[([^\[\]\n]+)\]\]`)
	imageLink  = regexp.MustCompile(`!\[([^\]]*)\]\([^)]*\)`)
	textLink   = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	bareURL    = regexp.MustCompile(`https?://\S+`)
	htmlTag    = regexp.MustCompile(`</?[A-Za-z][^>]*>`)
	emphasis   = regexp.MustCompile("\\*\\*|__|\\*|~~|`")
)

// Speech is what is said for an agent reply: its first block, as a listener
// would want it read, and nothing after it. The first block is its opening
// paragraph, up to a blank line or the start of a list, heading, table or
// code; or, when the reply opens with one of those, that list (each item a
// sentence), heading or table, or CommandsOnScreen for code. Markdown's
// marks are not read out and a link is said by its words (a bare address
// as "a link"). Nothing in it is held back (the owner, 2026-12-22: "No
// filter, please."). It is said whole, however long (the owner,
// 2026-12-23: a long story went unsaid), in Parts. A reply the pad does
// not show is "".
func Speech(reply string) string {
	if Unshown(reply) {
		return ""
	}
	var said, para []string
	flush := func() {
		if s := spokenSentence(strings.Join(para, " ")); s != "" {
			said = append(said, s)
		}
		para = nil
	}
	kind := "" // the opening block's: prose, list, table; "" before it
lines:
	for _, line := range strings.Split(strings.ReplaceAll(reply, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		switch {
		case fenceOpen.MatchString(line):
			if kind == "" {
				return CommandsOnScreen
			}
			break lines
		case kind == "table" && tableRule.MatchString(line):
			// The rule under a table's header row.
		case t == "", ruleLine.MatchString(line), tableRule.MatchString(line) && kind != "prose":
			if kind != "" {
				break lines
			}
		case headingTag.MatchString(line):
			if kind == "" {
				para = []string{strings.TrimRight(headingTag.ReplaceAllString(line, ""), " #")}
			}
			break lines
		case listItem.MatchString(line):
			if kind != "" && kind != "list" {
				break lines
			}
			kind = "list"
			flush()
			para = []string{listItem.ReplaceAllString(line, "")}
		case strings.HasPrefix(t, "|"):
			if kind != "" && kind != "table" {
				break lines
			}
			kind = "table"
			var cells []string
			for _, c := range strings.Split(strings.Trim(t, "|"), "|") {
				if c = strings.TrimSpace(c); c != "" {
					cells = append(cells, c)
				}
			}
			para = []string{strings.Join(cells, ", ")}
			flush()
		default:
			if kind == "" || kind == "table" {
				if kind == "table" {
					break lines
				}
				kind = "prose"
			}
			// A line in a list carries on its item.
			para = append(para, quoteTag.ReplaceAllString(line, ""))
		}
	}
	flush()
	// Each block but the last ends with a stop, so the voice pauses there.
	for i, b := range said[:max(len(said)-1, 0)] {
		if r, _ := utf8.DecodeLastRuneInString(b); !strings.ContainsRune(".!?:;", r) {
			said[i] = b + "."
		}
	}
	return strings.Join(said, " ")
}

// spokenSentence is one block of a reply as it is said: its marks off, its
// spaces single.
func spokenSentence(s string) string {
	s = placeLink.ReplaceAllStringFunc(s, spokenPlace)
	s = imageLink.ReplaceAllString(s, "$1")
	s = textLink.ReplaceAllString(s, "$1")
	s = bareURL.ReplaceAllString(s, "a link")
	s = htmlTag.ReplaceAllString(s, "")
	s = emphasis.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "🎯", "target ")
	return strings.Join(strings.Fields(s), " ")
}

// placeSpace is the white space a place's short form may not start or end
// with (Luau's %s: a shell test, "[[ -f x ]]", is not a link).
const placeSpace = " \t\n\v\f\r"

// maxPlace is the longest short form taken for a link, in bytes (twice
// deeplink.luau's MOST).
const maxPlace = 320

// spokenPlace is how a link to a place in the app is said (the pad's
// deeplink.luau, M.spoken, to the same table): `[[Battery expert]]` by its
// words, `[[topic/spec-battery|the expert]]` by the words given for it, and
// an address with neither by itself less a leading "topic/". The pad shows
// the place's own name; a voice cannot be tapped, so it says what was
// written.
func spokenPlace(whole string) string {
	inner := whole[2 : len(whole)-2]
	if len(inner) > maxPlace || strings.ContainsAny(inner[:1], placeSpace) || strings.ContainsAny(inner[len(inner)-1:], placeSpace) {
		return whole
	}
	if address, words, given := strings.Cut(inner, "|"); given {
		address, words = strings.Trim(address, placeSpace), strings.Trim(words, placeSpace)
		if address == "" || words == "" {
			return whole
		}
		return words
	}
	return strings.TrimPrefix(strings.TrimPrefix(inner, "topic/"), "game/")
}

// Parts is the spoken form s split for saying: each part its longest run
// of whole sentences (else words) within PartChars bytes, so each is one
// provider request of the size every reply has been fetched at, and the
// first is heard as soon as it is fetched. Nothing is dropped: the parts,
// joined by spaces, are s. The pad splits its own copy the same way
// (voice.luau, spoken_parts; testdata/spoken_parts.json).
func Parts(s string) []string {
	var out []string
	for len(s) > PartChars {
		head, rest := splitPart(s)
		out = append(out, head)
		s = rest
	}
	if s != "" || len(out) == 0 {
		out = append(out, s)
	}
	return out
}

// splitPart is s's first part and what follows it (its separating space
// dropped), for an s longer than PartChars.
func splitPart(s string) (string, string) {
	cut := s[:PartChars+1]
	for i := len(cut) - 2; i > 0; i-- {
		if strings.IndexByte(".!?", cut[i]) >= 0 && cut[i+1] == ' ' {
			return cut[:i+1], s[i+2:]
		}
	}
	if i := strings.LastIndexByte(cut, ' '); i > 0 {
		return cut[:i], s[i+1:]
	}
	n := PartChars
	for !utf8.ValidString(s[:n]) {
		n--
	}
	return s[:n], s[n:]
}

// PartSuffix names one part of a reply's spoken form after the reply's
// id: the pad asks for "<id>#part=2" when the form has more than one part.
const PartSuffix = "#part="

// SplitPart is a requested message name's reply id and part (1-based), or
// part 0 when it names the whole form. A malformed part is -1.
func SplitPart(name string) (string, int) {
	i := strings.LastIndex(name, PartSuffix)
	if i < 0 {
		return name, 0
	}
	n, err := strconv.Atoi(name[i+len(PartSuffix):])
	if err != nil || n < 1 {
		return name[:i], -1
	}
	return name[:i], n
}

// Unshown is whether the pad hides an agent reply from the transcript: one
// that is only the Overseer's "·" (U+00B7), or empty, whatever whitespace is around
// it. It mirrors is_dot_reply in the pad's shown.luau, which decides what
// the transcript shows and so what the pad asks to have spoken; this is
// the daemon's own refusal of the same thing.
func Unshown(reply string) bool {
	bare := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, reply)
	// A reply with no words yet is not shown either (shown.luau).
	return bare == "·" || bare == ""
}
