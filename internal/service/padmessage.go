// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"strings"
	"unicode"
)

// What the agent reads of the owner's pad. No message's meaning may depend
// on context the agent cannot see, so each one that is about a card or about
// an earlier message says which, in the same two parts (docs/sqlpipe-model.md,
// "Pad message forms"):
//
//	📐 <device> › <card badge>: <words>
//	[topic <card id>]
//
// The first line is for reading and is as short as the owner wants it. The
// last line is for matching: `[<kind> <id>]` on a line of its own, where kind
// is `topic` (a card's id) or `message` (an earlier message's T3 id).
const (
	padMarker       = "📐 "
	padSpokenMarker = "📐🎙 "
	// speakerOffGlyph follows the glyphs of the header when the sending
	// device's speaker (its reply voice) was off as the owner wrote the
	// message: `📐🎙🔇 <device> › …`. It is for the agent, who cannot see the
	// screen; the pad shows nothing for it. It lives in the header only, never
	// on a line of its own, because the reader takes the machine line last.
	speakerOffGlyph = "🔇"
)

// headerMarker is the glyphs that open a pad message: 📐, with 🎙 when it was
// dictated, and 🔇 when the device's speaker was off (speaker 0). A speaker
// that is on, or whose state is not known (nil), adds nothing.
func headerMarker(spoken bool, speaker *bool) string {
	marker := padMarker
	if spoken {
		marker = padSpokenMarker
	}
	return withSpeaker(marker, speaker)
}

// withSpeaker puts the speaker glyph straight after the glyphs of a header
// marker (`📐 ` or `📐🎙 `, `📐✏️ `), before the space that ends it.
func withSpeaker(marker string, speaker *bool) string {
	if speaker == nil || *speaker {
		return marker
	}
	return strings.TrimSuffix(marker, " ") + speakerOffGlyph + " "
}

// markEdit is an edit note with the speaker glyph after its pencil.
func markEdit(note string, speaker *bool) string {
	rest, ok := strings.CutPrefix(note, editMarker)
	if !ok {
		return note
	}
	return withSpeaker(editMarker, speaker) + rest
}

// The reader takes the LAST line, and only that line, as the machine line.
// Two rules make that unambiguous: the service always writes it last, and no
// line of anyone's own words can look like one. Such a line is written with
// a backslash before it, wherever it falls, with or without a card (words
// that end in `[topic x]` would otherwise be last).
var machineKinds = []string{"[topic ", "[message "}

// escapeMachine returns text with every line that would match as a machine
// line escaped. Every kind of line break is one line break, so a break the
// reader might split on is not a way round.
func escapeMachine(text string) string {
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u2028", "\n", "\u2029", "\n", "\u0085", "\n").Replace(text)
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		trimmed := strings.TrimLeftFunc(line, unicode.IsSpace)
		for _, kind := range machineKinds {
			if strings.HasPrefix(trimmed, kind) {
				lines[i] = "\\" + line
				break
			}
		}
	}
	return strings.Join(lines, "\n")
}

// validID is whether an id can stand in a machine line: something, and
// nothing in it that is a space, a bracket, a line break or another control.
func validID(id string) bool {
	return id != "" && !strings.ContainsFunc(id, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || r == '[' || r == ']' || r == '\u2028' || r == '\u2029'
	})
}

// machineLine is the matchable part of a pad message. The id must be valid.
func machineLine(kind, id string) string { return "[" + kind + " " + id + "]" }

// cardName makes a card's name fit on the one visible line.
func cardName(s string) string { return strings.Join(strings.Fields(s), " ") }

// padMessage is words from a device. With a valid topic id it is about that
// card, named by name (its id when it has none), and carries the card's id on
// its last line; otherwise it is not about a card. The caller that must not
// send a card's words without the card checks validID first.
func padMessage(marker, device, topic, name, words string) string {
	device = cardName(device)
	words = escapeMachine(words)
	if !validID(topic) {
		return marker + device + ": " + words
	}
	if name = cardName(name); name == "" {
		name = topic
	}
	return marker + device + " › " + name + ": " + words + "\n" + machineLine("topic", topic)
}

// withMachineLine is a note whose own words may come from the owner (an edit
// note quotes and diffs them), with its machine line last.
func withMachineLine(note, kind, id string) string {
	return escapeMachine(note) + "\n" + machineLine(kind, id)
}
