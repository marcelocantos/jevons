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
//	[topic <card id>] [id <ref>]
//
// The first line is for reading and is as short as the owner wants it. The
// last line is for matching: one or more `[<kind> <id>]` on a line of its
// own, where kind is `topic` (a card's id), `message` (an earlier message's
// T3 id) or `id` (this message's own short name, messageRef, which the agent
// gives back to correct the message's topic).
const (
	padMarker       = "📐 "
	padSpokenMarker = "📐🎙 "
	// speakerOffGlyph follows the glyphs of the header when the sending
	// device's speaker (its reply voice) was off as the owner wrote the
	// message: `📐🎙🔇 <device> › …`. It is for the agent, who cannot see the
	// screen; the pad shows nothing for it. It lives in the header only, never
	// on a line of its own, because the reader takes the machine line last.
	speakerOffGlyph = "🔇"
	// callAdviceMark follows a call card's name in the header. It holds no
	// ": ", which is where the header ends.
	callAdviceMark = " (advisory, not an approval)"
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

// editedBy is who an edit note says it is from: the device, and, when the
// message edited (of) was about a call's card, tapped or typed, that card
// with the advice mark every message about it carries.
func (s *Server) editedBy(deviceID, device, of string) (string, error) {
	device = cardName(device)
	s.words.mu.Lock()
	defer s.words.mu.Unlock()
	for r := range s.ownerDB.Rows(`SELECT topic_id, about, about_name FROM owner_words WHERE thread_id=? AND revises=''
		AND (t3_message_id=? OR late_t3_message_id=? OR id=? AND device_id=?)`, s.config.Thread, of, of, of, deviceID) {
		if err := r.Err(); err != nil {
			return "", err
		}
		if strings.HasPrefix(r.Text(0), callTopicPrefix) || strings.HasPrefix(r.Text(1), callTopicPrefix) {
			name := cardName(r.Text(2))
			if name == "" {
				name = "Jevons call"
			}
			return device + " › " + strings.TrimSuffix(name, callAdviceMark) + callAdviceMark, nil
		}
	}
	return device, nil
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
var machineKinds = []string{"[topic ", "[message ", "[id ", "[drawing "}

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

// messageRef is a pad message's own short name, which its machine line
// carries as `[id <ref>]`: the first ten hex digits of the receipt key of
// the device and the pad's name for the message (the owner_message id, or an
// answer's). The same message always has the same ref, a retry included, and
// it is short enough for the agent to give back (record.cjs message_topic).
func messageRef(device, key string) string {
	if device == "" || key == "" {
		return ""
	}
	return digest(device + "\x00" + key)[:10]
}

// padMessage is words from a device. With a valid topic id it is about that
// card, named by name (its id when it has none), and carries the card's id on
// its last line; otherwise it is not about a card. A valid ref (messageRef)
// is the message's own name, on the same last line. The caller that must not
// send a card's words without the card checks validID first.
func padMessage(marker, device, topic, name, words, ref string) string {
	return padMessageWith(marker, device, topic, name, words, ref, "")
}

// padMessageWith is padMessage for words that may also say the owner drew
// on the card's drawings: drawings is drawingTags' answer, "<doc>@<seq>"
// separated by spaces, each a `[drawing …]` after the others on the last
// line. Only a message about a card carries any.
func padMessageWith(marker, device, topic, name, words, ref, drawings string) string {
	device = cardName(device)
	words = escapeMachine(words)
	var tags []string
	head := marker + device + ": "
	if validID(topic) {
		if name = cardName(name); name == "" {
			name = topic
		}
		// Every message about a call's card, tapped or typed: the card says
		// that answering there approves nothing, and so does the message.
		if strings.HasPrefix(topic, callTopicPrefix) && !strings.HasSuffix(name, callAdviceMark) {
			name += callAdviceMark
		}
		head = marker + device + " › " + name + ": "
		tags = append(tags, machineLine("topic", topic))
	}
	if validID(ref) {
		tags = append(tags, machineLine("id", ref))
	}
	if validID(topic) {
		for _, d := range strings.Fields(drawings) {
			if validID(d) {
				tags = append(tags, machineLine("drawing", d))
			}
		}
	}
	if len(tags) == 0 {
		return head + words
	}
	return head + words + "\n" + strings.Join(tags, " ")
}

// padTopic is what a pad message the service sent says of its own topic,
// read back from its text as T3 holds it (text) and the owner's words in it
// (body): the card's id and name ("" when it was about no card) and its ref
// (messageRef, "" for a message from before refs). ok is false when the text
// cannot say (an edit note, or words T3 cut short).
func padTopic(text, body string) (topic, name, ref string, ok bool) {
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text)
	lines := strings.Split(text, "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	if len(lines) > 1 && strings.HasPrefix(last, "[") && strings.HasSuffix(last, "]") {
		for _, tag := range strings.Split(strings.TrimSuffix(strings.TrimPrefix(last, "["), "]"), "] [") {
			kind, id, found := strings.Cut(tag, " ")
			switch {
			case !found || !validID(id):
				return "", "", "", false
			case kind == "topic":
				topic = id
			case kind == "id":
				ref = id
			case kind == "drawing":
				// The owner drew on the card's drawing: nothing of the topic.
			default:
				// `[message …]`: an edit note, which has no topic of its own.
				return "", "", "", false
			}
		}
	}
	if !strings.HasPrefix(text, padMarker[:len(padMarker)-1]) {
		return "", "", "", false
	}
	if topic == "" {
		return "", "", ref, true
	}
	header := lines[0]
	_, label, found := strings.Cut(header, " › ")
	first, _, _ := strings.Cut(escapeMachine(body), "\n")
	if found && strings.HasPrefix(topic, callTopicPrefix) {
		// The words after a call card's name are not the owner's alone
		// (answer.line), so the name ends where the header does.
		name, _, found = strings.Cut(label, ": ")
		if !found {
			name = ""
		}
	} else if found {
		name = strings.TrimSuffix(label, ": "+first)
		if name == label {
			name = ""
		}
	}
	if name == "" {
		name = topic
	}
	return topic, name, ref, true
}

// withMachineLine is a note whose own words may come from the owner (an edit
// note quotes and diffs them), with its machine line last.
func withMachineLine(note, kind, id string) string {
	return escapeMachine(note) + "\n" + machineLine(kind, id)
}
