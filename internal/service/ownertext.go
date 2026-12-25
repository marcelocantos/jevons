// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"regexp"
	"strings"

	"github.com/marcelocantos/jevons/internal/conversation"
)

// What T3 itself writes into a message's stored text, which the owner never
// typed and must not see as theirs. This is the one place it is taken off, and
// only from what the pads show: T3 keeps the text whole.
//
// Nothing else is taken off. T3 adds its sender note only as it sends to the
// provider, and a pad's header and machine line are on messages the service
// sends through MCP (createdBy agent), which have their own owner's words
// (server.go). So a message of the owner's that looks like either is theirs.

// attachmentOnlyPrompt is T3's text for a message of attachments and no
// words (t3code ATTACHMENT_ONLY_BOOTSTRAP_PROMPT).
const attachmentOnlyPrompt = "[User attached one or more files without additional text. Respond using the conversation context and the attached files.]"

var (
	// ultrathinkPrefix is what T3 may store ahead of that placeholder (its
	// own message search skips the pair).
	ultrathinkPrefix = regexp.MustCompile(`(?i)^Ultrathink:\s*`)
	// t3ContextLink is where a T3 message's text places something attached
	// (t3code composerContextReferences): the context's id is the last part.
	t3ContextLink = regexp.MustCompile(`(!?)\[([^\[\]\n]{0,512})\]\(t3-context://v1/(?:[^\s)/]{1,40}/)?([^\s)/]{1,160})\)`)
)

// ownerDisplayText is a message of the owner's as they wrote it. drawn holds
// the context ids of the images the pad draws under the message: the place the
// text gave each of those holds nothing. Any other image's place is marked
// with its name.
func ownerDisplayText(text string, drawn map[string]bool) string {
	if ultrathinkPrefix.ReplaceAllString(text, "") == attachmentOnlyPrompt {
		return ""
	}
	if !t3ContextLink.MatchString(text) {
		return text
	}
	return strings.TrimSpace(t3ContextLink.ReplaceAllStringFunc(text, func(link string) string {
		m := t3ContextLink.FindStringSubmatch(link)
		switch {
		case m[1] == "!" && drawn[m[3]]:
			return ""
		case m[1] == "!":
			return "🖼 " + m[2]
		}
		return m[2]
	}))
}

// drawnContexts is the context ids of the images of a message that have a file
// for the pad to draw (attachedTo).
func drawnContexts(i conversation.Item) map[string]bool {
	drawn := map[string]bool{}
	for _, a := range i.Attachments {
		if a.ContextID != "" && isImage(a) && attachmentPath(a) != "" {
			drawn[a.ContextID] = true
		}
	}
	return drawn
}

// showAttachments puts what was attached to a T3 message on its row: the
// images for the pad to draw, and the name of anything else. A message that
// is left with nothing to read still says something was attached.
func showAttachments(m record, i conversation.Item) {
	images, others := attachedTo(i)
	text := textOf(m["text"])
	for _, name := range others {
		if !strings.Contains(text, name) {
			text = strings.TrimPrefix(text+"\n📎 "+name, "\n")
		}
	}
	if len(images) > 0 {
		m["images"] = images
		// (A reply of no words is not shown at all: shown.luau.)
		if text == "" && m["from"] == "agent" {
			text = "🖼"
		}
	} else if text == "" && m["from"] == "owner" {
		text = "📎 Attachment"
	}
	m["text"] = text
}
