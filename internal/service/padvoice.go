// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"
)

// What the pad's voice did, as the service log shows it. Every decision
// about which voice speaks a reply, and every way a dictation ends, is
// made on the pad and logged there (voice.luau and turn.luau write kind
// client.voice); until 2026-12-18 those lines stayed in the pad's own
// pad_log, which the Mac could not read, so "which voice spoke, and why
// not the hosted one" and "where did the last word go" took a device on
// USB to answer (notes/log-gaps-2026-12-18.md, gaps 1 and 2).
//
// The rule: what the pad says about its voice is on the Mac, once, with
// the pad's own time. The pad's rows arrive again with every service
// start, so how far the log has got is a fact of the device's own,
// persisted beside its settings (VoiceLogAt), not a cursor in memory: a
// restart neither repeats lines nor drops the ones it was down for.
//
// The same holds for what the owner's touches on a reaction did
// (reactions.luau, kind client.reaction): a tap that changes nothing on
// screen leaves this line, so "I tapped the emoji and it didn't appear"
// (19 Dec) is answered from the Mac.
// padRelayed says whether the service log carries a pad_log event kind:
// everything the pad's client and topic modules say about themselves.
// Modules write a summary of metadata (states, counts, ids, statuses),
// never the owner's words. The relay holds that rule where it can (logsafe.go:
// links out of every summary, text only under safe detail keys); a summary is
// free text, so a module must still not put the owner's words in one.
func padRelayed(kind string) bool {
	return strings.HasPrefix(kind, "client.") || strings.HasPrefix(kind, "topics.")
}

// maxVoiceLine bounds one relayed line: a pad's words and their detail,
// not a dump.
const maxVoiceLine = 600

// relayPadVoice logs the pad's lines in pad_log the log has not had,
// faults through padFault's repeat counting. The caller holds l.mu.
func (l *session) relayPadVoice(now time.Time) error {
	p := l.user
	if p == nil {
		return nil
	}
	// How far the log has got never passes the service's clock: a line dated
	// far ahead is left until the clock reaches it (aheadOfClock), or it would
	// hide every later line, and a cursor an earlier service left past the
	// clock is brought back to it (settledCursor).
	newest := settledCursor(p.state.VoiceLogAt, now)
	for r := range l.device.db.Rows("SELECT at, line, pk FROM pad_log WHERE source = 'event' AND at > ? ORDER BY at, pk", newest) {
		if err := r.Err(); err != nil {
			return err
		}
		l.padLogSeen = max(l.padLogSeen, r.Int64(2))
		if l.aheadOfClock("pad log line", strconv.FormatInt(r.Int64(2), 10), r.Int64(0), now) {
			continue
		}
		var e struct {
			Kind, Summary string
			Detail        json.RawMessage
		}
		if json.Unmarshal([]byte(r.Text(1)), &e) != nil || !padRelayed(e.Kind) {
			continue
		}
		at := r.Int64(0)
		newest = max(newest, at)
		if padFaultKinds[e.Kind] {
			l.padFault(now, at, e.Summary)
			continue
		}
		log.Print(padVoiceLine(p.dev.ID, at, e.Summary, e.Detail))
	}
	if newest == p.state.VoiceLogAt {
		return nil
	}
	prev := p.state.VoiceLogAt
	p.state.VoiceLogAt = newest
	if err := p.persist(); err != nil {
		// Kept in memory: the lines are not logged twice in this
		// process, and a restart logs them again rather than never.
		log.Printf("could not record how far device %s's voice lines are logged: %v", p.dev.ID, err)
		_ = prev
	}
	return nil
}

// padVoiceLine is one pad voice line for the service log, stamped with the
// pad's own time (the service sees a row seconds or hours after the pad
// wrote it). The summary and detail pass through logsafe.go: a pad module
// that puts a link in its summary, or text under a key the log does not
// know to be safe, does not get it into the log.
func padVoiceLine(device string, at int64, summary string, detail json.RawMessage) string {
	line := fmt.Sprintf("device %s pad %s %s", device, time.UnixMilli(at).Format("15:04:05.000"), padSafeSummary(summary))
	if safe := padSafeDetail(detail); safe != "" {
		line += " " + safe
	}
	if len(line) > maxVoiceLine {
		line = line[:maxVoiceLine] + "…"
	}
	return line
}
