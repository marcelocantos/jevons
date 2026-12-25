// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"time"
)

// How the pad's earlier processes ended, as the service log shows it. The
// Android host writes the platform's record of each process's death into
// pad_log as a row of source "exit" (ExitReporter.java), so a crash or a kill
// the owner never saw reaches the Mac with the pad's other rows. Until
// 2026-12-23 the rows reached the service's replica and nothing read them.
//
// The same rule as the voice lines (padvoice.go): each exit is on the Mac
// once, at the pad's own time (its time of death), and how far the log has got
// is kept with the device (ExitLogAt), so a restart neither repeats an exit
// nor drops the ones it was down for. The row's trace stays in the pad's
// database; the log gets the reason, the process, the build and what the
// crash said of itself.

// exitLogWindow is how far back a device whose exits were never logged is
// read: the platform keeps sixteen, and a first start after this relay existed
// should not replay weeks of them.
const exitLogWindow = 7 * 24 * time.Hour

// maxExitLine bounds one logged exit: a pad's words about a death, not a dump.
const maxExitLine = 400

// padExit is the part of an exit row the log carries. Its fields are written by
// the host from the platform's record (never the owner's words).
type padExit struct {
	ID          string `json:"id"`
	Reason      string `json:"reason"`
	Process     string `json:"process"`
	Importance  string `json:"importance"`
	Description string `json:"description"`
	Version     string `json:"app_version"`
	Commit      string `json:"app_commit"`
	Crash       string `json:"crash"`
}

// relayPadExits logs the exits in pad_log the log has not had. The caller holds l.mu.
// The lab has no persisted device: there its cursor is the session's own.
func (l *session) relayPadExits() error {
	p := l.user
	cursor, device := &l.exitLogAt, "lab"
	if p != nil {
		cursor, device = &p.state.ExitLogAt, p.dev.ID
	}
	// The cursor never passes the service's clock: an exit dated far ahead is
	// left until the clock reaches it (aheadOfClock), or it would hide every
	// later one, and a cursor an earlier service left past the clock is brought
	// back to it (settledCursor).
	now := time.Now()
	newest := settledCursor(*cursor, now)
	from := max(newest, now.Add(-exitLogWindow).UnixMilli())
	for r := range l.device.db.Rows("SELECT at, line FROM pad_log WHERE source = 'exit' AND at > ? ORDER BY at, pk", from) {
		if err := r.Err(); err != nil {
			return err
		}
		at := r.Int64(0)
		if l.aheadOfClock("pad exit", strconv.FormatInt(at, 10), at, now) {
			continue
		}
		newest = max(newest, at)
		var e padExit
		if json.Unmarshal([]byte(r.Text(1)), &e) != nil {
			continue
		}
		log.Print(padExitLine(device, at, e))
	}
	if newest == *cursor {
		return nil
	}
	*cursor = newest
	if p != nil {
		if err := p.persist(); err != nil {
			// Kept in memory: not logged twice in this process, and a restart logs them again rather than never.
			log.Printf("could not record how far device %s's exits are logged: %v", device, err)
		}
	}
	return nil
}

// padExitLine is one exit for the service log, stamped with the date and time
// the process died (an exit can be days old when the pad next starts). Free text passes through logsafe.go like any pad summary.
func padExitLine(device string, at int64, e padExit) string {
	line := fmt.Sprintf("device %s pad exit %s %s", device, time.UnixMilli(at).Format("2006-01-02 15:04:05.000"), e.Reason)
	if e.Process != "" {
		line += " process " + e.Process
	}
	if e.Importance != "" {
		line += " (" + e.Importance + ")"
	}
	if e.Version != "" {
		line += " build " + e.Version
		if e.Commit != "" {
			line += " " + e.Commit
		}
	}
	if e.ID != "" {
		line += " id " + e.ID
	}
	if e.Crash != "" {
		line += " crash: " + padSafeSummary(e.Crash)
	} else if e.Description != "" {
		line += " " + padSafeSummary(e.Description)
	}
	if len(line) > maxExitLine {
		line = line[:maxExitLine] + "…"
	}
	return line
}
