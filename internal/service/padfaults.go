// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"log"
	"time"
)

// A fault a pad reports, as the service log shows it. The pad writes its
// faults to pad_log, which reaches the service with its other rows, but
// the service kept them only in memory: on 2026-12-14 a pad refused every
// catch-up for over an hour, 280 times a minute, and the service log said
// nothing. Each distinct fault is logged when first seen and then at most
// once a minute with how often it recurred.
type padFault struct {
	logged  time.Time
	repeats int
}

const padFaultEvery = time.Minute

// maxFaultChars bounds a logged summary: a pad's words, not a dump.
const maxFaultChars = 240

// padFaultKinds are the pad_log kinds that are faults: a pad that fails
// in a loop says the same thing hundreds of times a minute, so each
// distinct summary is logged once a minute with its repeat count.
var padFaultKinds = map[string]bool{"client.error": true, "topics.untold": true}

// padFault logs one fault the pad wrote at its own time at. Which rows
// are new is relayPadVoice's persisted cursor, so a fault written while
// the service was down is logged when it comes back, and none twice.
// The caller holds l.mu.
func (l *session) padFault(now time.Time, at int64, summary string) {
	if l.padFaults == nil {
		l.padFaults = map[string]*padFault{}
	}
	summary = padSafeSummary(summary)
	if len(summary) > maxFaultChars {
		summary = summary[:maxFaultChars] + "…"
	}
	f := l.padFaults[summary]
	if f == nil {
		f = &padFault{}
		l.padFaults[summary] = f
	}
	if now.Sub(f.logged) < padFaultEvery {
		f.repeats++
		return
	}
	pad := time.UnixMilli(at).Format("15:04:05.000")
	if f.repeats > 0 {
		log.Printf("device %s reports at pad %s (%d more since %s): %s", l.user.dev.ID, pad, f.repeats, f.logged.Format(time.TimeOnly), summary)
	} else {
		log.Printf("device %s reports at pad %s: %s", l.user.dev.ID, pad, summary)
	}
	f.logged, f.repeats = now, 0
}
