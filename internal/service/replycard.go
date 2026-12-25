// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"regexp"
	"slices"
	"strings"
)

// A reply about a card the owner should act on names it, so that the card
// comes up with the reply instead of waiting far down the topic bar (the
// owner, 2026-12-24: "it did reach it, but it's buried way down in the list.
// It should have come to the surface as part of your response"). The marker
// is a line of its own, the reply's last (or its first, which survives a
// reply T3 cuts short):
//
//	[card drive-backup]
//	[card drive-backup] [card pad-freeze]
//
// The service takes it out of the words (so it is never drawn or spoken)
// and writes the ids to the reply's message row (`cards`), which every pad
// reads; a restart finds them again from the thread.
var (
	cardLine = regexp.MustCompile(`^(?:\[card +[^\[\]\s]+\]\s*)+$`)
	cardID   = regexp.MustCompile(`\[card +([^\[\]\s]+)\]`)
)

// splitCards is a reply's words without its marker lines, and the ids they
// name in order. While the reply is still arriving (live), a last line that
// may yet become a marker is held back too.
func splitCards(text string, live bool) (string, []string) {
	lines := strings.Split(strings.TrimRight(text, " \t\r\n"), "\n")
	var ids []string
	take := func(line string) bool {
		line = strings.TrimSpace(line)
		if !cardLine.MatchString(line) {
			return false
		}
		for _, m := range cardID.FindAllStringSubmatch(line, -1) {
			if validID(m[1]) && !slices.Contains(ids, m[1]) {
				ids = append(ids, m[1])
			}
		}
		return true
	}
	found := false
	if live {
		if last := strings.TrimSpace(lines[len(lines)-1]); strings.HasPrefix(last, "[card") || (len(last) > 1 && strings.HasPrefix("[card ", last)) {
			if !cardLine.MatchString(last) {
				lines, found = lines[:len(lines)-1], true
			}
		}
	}
	for len(lines) > 0 && take(lines[len(lines)-1]) {
		lines, found = lines[:len(lines)-1], true
		for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
			lines = lines[:len(lines)-1]
		}
	}
	// The first line, after an amendment's header if there is one.
	first := 0
	if len(lines) > 1 && strings.HasPrefix(lines[0], "JEVONS-AMEND ") {
		first = 1
	}
	for first < len(lines) && take(lines[first]) {
		lines, found = slices.Delete(lines, first, first+1), true
		for first < len(lines) && strings.TrimSpace(lines[first]) == "" {
			lines = slices.Delete(lines, first, first+1)
		}
	}
	if !found {
		return text, nil
	}
	return strings.Join(lines, "\n"), ids
}
