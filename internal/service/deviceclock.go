// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"log"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// What a device writes is untrusted, its clock and its strings included. A
// time it writes decides which of two choices is later (a setting, a reaction,
// a topic pick), so a time far ahead of the service's would pin its choice
// over every later one; a string it writes can be as long as its row allows,
// and reaches a log line if the line is not bounded.

// deviceClockSlack is how far ahead of the service's clock a time a device
// wrote may be and still be taken as written: a clock a little fast, or a
// choice made as the service's minute turns. Past it the row is not taken
// (aheadOfClock), as practice.go has long held. The pad holds its own rows to
// the same figure (SLACK_MS in padmod/bundle/clock.luau), and
// TestPadAndServiceShareOneClockSlack holds the two equal.
//
// The other half of the rule is the pad's: a time the service holds, and
// shows a pad in its replica, is one the pad carries on without testing it
// against its own clock, which may be slow (clock.luau, "Whose time it is").
// That is sound only while every time the service holds has passed this
// check, so the times it stored before the check existed are held to the
// clock when they are loaded (heldTime).
const deviceClockSlack = time.Minute

// maxAheadLogged is how many rows of one kind a session logs as dated ahead
// (aheadOfClock). A pad whose clock runs steadily fast dates every row it
// writes ahead: unbounded per kind, its log lines alone would use up what the
// session may remember (maxLoggedOnce), and nothing else about the device's
// rows would be logged after.
const maxAheadLogged = 4

// maxLoggedOnce bounds what a session remembers having logged about a device's
// rows (logOnce).
const maxLoggedOnce = 256

// logTextRunes is the most of a device's string a log line carries.
const logTextRunes = 80

// aheadOfClock says whether at, a time in milliseconds that a device wrote
// for the row key of what, lies beyond the service's clock by more than
// deviceClockSlack, so the row is left alone: it is logged once, however many
// times the row is read, and read again when the clock reaches it. The
// caller holds l.mu.
func (l *session) aheadOfClock(what, key string, at int64, now time.Time) bool {
	if at <= now.Add(deviceClockSlack).UnixMilli() {
		return false
	}
	// The key is remembered as the log line shows it, cut: a device that
	// writes keys of a hundred thousand bytes cannot make the set hold them.
	k := what + "\x00" + logCut(key)
	if _, logged := l.loggedOnce[k]; logged {
		return true
	}
	switch n := l.aheadLogged[what]; {
	case n < maxAheadLogged:
		if l.aheadLogged == nil {
			l.aheadLogged = map[string]int{}
		}
		l.aheadLogged[what] = n + 1
		l.logOnce(k, "device %s %s %s: dated %s ahead of this clock, not taken until it is", l.deviceID(), what, logText(key), time.UnixMilli(at).Sub(now).Round(time.Second))
	case n == maxAheadLogged:
		l.aheadLogged[what] = n + 1
		l.logOnce(what+"\x00\x00more", "device %s %s: more of them are dated ahead of this clock (its clock runs fast); no more are logged", l.deviceID(), what)
	}
	return true
}

// heldTime holds a time the service stored to its clock: one further ahead
// than a device's may be (deviceClockSlack) was taken from a device before
// such times were refused, and is brought back to now, which is the latest it
// can truly have been written. It says whether it changed the time. Every
// store of times that a pad reads runs its times through this when it is
// loaded, so a pad may carry on any time the service shows it.
func heldTime(at *int64, now time.Time) bool {
	if *at <= now.Add(deviceClockSlack).UnixMilli() {
		return false
	}
	*at = now.UnixMilli()
	return true
}

// logOnce logs a line about a row a device wrote, once however many times the
// row is read: the first time the session sees k (a key of the caller's, cut
// by it to what the log shows: logCut). It remembers at most maxLoggedOnce of
// them, so a device that writes rows without end cannot grow the service's
// memory with its own mistakes; the rest go unlogged, and a line says so, once,
// so that a quiet log is not taken for a device with nothing more to say. The
// caller holds l.mu.
func (l *session) logOnce(k, format string, args ...any) {
	if _, logged := l.loggedOnce[k]; logged {
		return
	}
	if len(l.loggedOnce) >= maxLoggedOnce {
		if !l.loggedOnceFull {
			l.loggedOnceFull = true
			log.Printf("device %s: %d of its rows have been logged about; no more are, though it may write more", l.deviceID(), maxLoggedOnce)
		}
		return
	}
	if l.loggedOnce == nil {
		l.loggedOnce = map[string]struct{}{}
	}
	l.loggedOnce[k] = struct{}{}
	log.Printf(format, args...)
}

// settledCursor is a cursor over a device's own times (a pad's log lines, its
// dictations, its removals), which counts as read up to what it has read. One
// time a device wrote far ahead of the service's clock would, kept as the
// cursor, hide every later line until the service's clock reached it, so a
// cursor is never kept past the clock (plus the slack a clock may run fast
// by). One that was, by an earlier service, is brought back to the slack
// behind the clock, not ahead of it: a cursor left at the latest time a line
// may carry would skip every true line written from now until the clock
// passed it, and the lines of a pad whose clock runs a little slow. The
// callers store the cursor they settle, so it is brought back once, and the
// minute of lines before it that may be read a second time are read once.
func settledCursor(cursor int64, now time.Time) int64 {
	if cursor <= now.Add(deviceClockSlack).UnixMilli() {
		return cursor
	}
	return now.Add(-deviceClockSlack).UnixMilli()
}

// logText is a string a device supplied, as one log line may carry it: cut
// to logTextRunes and quoted, so a long or odd one cannot swamp or forge the
// log.
func logText(s string) string { return strconv.Quote(logCut(s)) }

// logCut is s cut to logTextRunes.
func logCut(s string) string {
	if utf8.RuneCountInString(s) > logTextRunes {
		return string([]rune(s)[:logTextRunes]) + "…"
	}
	return s
}

// logField is a string a device supplied, for a log line that other tools read
// by its shape (a field after its name, as `outcome=stopped`): cut to
// logTextRunes, with anything that is not a printable character without a space
// replaced, so it stays one field and is never a second line.
func logField(s string) string {
	return strings.Map(func(r rune) rune {
		if r == utf8.RuneError || r == ' ' || !unicode.IsPrint(r) {
			return '?'
		}
		return r
	}, logCut(s))
}
