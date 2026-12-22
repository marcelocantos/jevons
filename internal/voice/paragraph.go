// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package voice

import (
	"regexp"
	"strings"
)

// SampleText is the sentence a voice is auditioned with on the Mac.
const SampleText = "Hello. This is the voice your replies will be read in."

// OnScreen is what is said in place of a reply that Speech refuses, so an
// owner who cannot look (driving) is not left in silence (the Overseer,
// 2026-12-22). It is fixed: nothing in it, not even that it is said by one
// rule and not another, comes from the reply. The pad's echo guard knows
// the same words (voice.luau, ON_SCREEN).
const OnScreen = "My reply is on the screen."

// listLine is a line that opens a list item ("- a", "2. a", "3) a") or is a
// rule or setext underline of dashes ("---"). Every other block opener
// ("#", ">", "|", "<", "`", "~", "*", "+", "_", "=", a tab) holds a
// character the unit may not hold (plainUnit), so it needs no rule here.
var listLine = regexp.MustCompile(`^(?:-|\d{1,9}[.)])(?: |$)|^[- ]+$`)

// blankLine is whether a line is empty or spaces and tabs alone (and the
// CR of a CRLF), as CommonMark has it. Any other line, one with a no-break
// space, a form feed or a vertical tab say, is part of the unit and so
// silences it (plainUnit).
func blankLine(line string) bool {
	return strings.Trim(line, " \t\r") == ""
}

// openingUnit is the reply's spoken unit: its lines from the first line
// that is not blank up to the next blank line, joined by spaces, each
// trimmed of the spaces around it. It is "" and false if the unit is not a
// paragraph a reader sees as prose: its first line indented four spaces
// or more (code), or any line a list item, rule or dash underline
// (listLine). Nothing in a unit is ever skipped: every byte of it is in
// the result or refuses it, so whatever Speech checks, it checks on all of
// the unit.
func openingUnit(reply string) (string, bool) {
	var lines []string
	for _, line := range strings.Split(strings.ReplaceAll(reply, "\r\n", "\n"), "\n") {
		if blankLine(line) {
			if len(lines) > 0 {
				break
			}
			continue
		}
		if len(lines) == 0 && strings.HasPrefix(line, "    ") {
			return "", false
		}
		trim := strings.Trim(line, " ")
		if listLine.MatchString(trim) {
			return "", false
		}
		lines = append(lines, trim)
	}
	return strings.Join(lines, " "), len(lines) > 0
}
