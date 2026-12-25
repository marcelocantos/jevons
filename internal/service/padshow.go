// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"crypto/rand"
	"strings"
	"time"
	"unicode"
)

// An agent shows a place in the app on a pad, or throws one of its switches,
// with no tap from the owner (the owner, 2026-12-25: "make sure that
// everything is also available to agents directly where applicable. Not just
// being forced to give me a link to click"). docs/design/deep-links.md.
//
// The address is the one a reply's link names (`topic/spec-battery`,
// `settings/voice/pause`, `car/on`). What it means is the pad's to say
// (targets.luau): the service checks only its shape, and the pad answers
// opened, or refused with why. There is no kind of address for a send, an
// approval, a command or a credential, so none can be asked for here.
//
// The request is the open_request row a page to open is (openurl.go), in
// its own state, `show`: claimed by the pad in open_outcome before it does
// anything, reconciled by the same rule, lapsed by the same clock. One
// thing differs. A pad shows one place at a time, so a later request
// replaces one the pad has not taken yet instead of waiting behind it.

// padAddressScheme is what a show request's url starts with on its row.
const padAddressScheme = "jevons:"

// maxPadAddress is the longest address (deeplink.luau, MOST).
const maxPadAddress = 160

// padAddress is the address as the pad takes it, and why it cannot be asked
// for, or "": plain visible characters, with or without the scheme a link
// writes before it.
func padAddress(raw string) (address, problem string) {
	address = strings.TrimPrefix(strings.TrimSpace(raw), padAddressScheme)
	switch {
	case address == "":
		return "", "give the address of a place in the app, such as topic/<id>, settings/voice or car/on (docs/design/deep-links.md)"
	case len(address) > maxPadAddress:
		return "", "the address is too long"
	case strings.Contains(address, "://"):
		return "", "that is a web address: open_url asks the owner to open one"
	}
	for _, r := range address {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '[' || r == ']' || r == '|' {
			return "", "the address has a character no place's name uses"
		}
	}
	return address, ""
}

// newShow writes a show request into this pad's chat database, in place of
// one the pad has not taken yet (waiting). The caller holds the session's lock.
func (l *session) newShow(dev Device, url string, waiting OpenStatus, now time.Time) (OpenStatus, error) {
	if waiting.ID != "" {
		if err := l.chat.db.Exec("UPDATE open_request SET state = ?, reason = ? WHERE request_id = ? AND state = ?",
			openLapsed, "A later request took its place before the pad acted on it.", waiting.ID, openShow); err != nil {
			return OpenStatus{}, err
		}
	}
	r := OpenStatus{
		ID: rand.Text(), Device: dev.ID, Name: dev.Name, Host: strings.TrimPrefix(url, padAddressScheme), State: openShow,
		Requested: now.UnixMilli(), Deadline: now.Add(openWindow).UnixMilli(),
	}
	if err := l.chat.db.Exec(`INSERT INTO open_request
		(request_id, device_id, url, host, requested_at, deadline, state)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, r.ID, r.Device, url, r.Host, r.Requested, r.Deadline, r.State); err != nil {
		return OpenStatus{}, err
	}
	if err := l.chat.db.Exec("DELETE FROM open_request WHERE requested_at < ?", now.Add(-openKept).UnixMilli()); err != nil {
		return OpenStatus{}, err
	}
	return r, nil
}
