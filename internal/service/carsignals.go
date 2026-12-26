// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"log"
	"strconv"
	"time"
)

// Tesla charges by the signal (docs/design/tesla.md "What it costs"): the
// month's first 1.5 million are free, and an account that goes past them
// with no billing limit has every car's telemetry setup removed, which does
// not come back by itself. So the service projects the month from what it
// has recorded and says so while there is time. It never sets a billing
// limit: money is the owner's.
const (
	carSignalsFree = 1_500_000
	// The card is raised past this share of the free signals, and goes
	// below the other, so a projection that hovers does not flap.
	carSignalsWarn  = carSignalsFree * 80 / 100
	carSignalsCalm  = carSignalsFree * 75 / 100
	carSignalsKey   = "signals"
	settingSignals  = "car_signals_shown" // the projection the card says
	carSignalsSince = 7 * 24 * time.Hour
)

// projectSignals is the month's signals at this rate: n of them over the
// last seven days, or over however long there is a record, at least a day.
// month is what the month has had already, which the figure is never under.
func projectSignals(n, month int, recorded time.Duration, now time.Time) int {
	span := min(max(recorded, 24*time.Hour), carSignalsSince)
	y, m, _ := now.Date()
	days := time.Date(y, m+1, 0, 0, 0, 0, 0, now.Location()).Day()
	return max(month, int(float64(n)*float64(days)*24/span.Hours()))
}

// signalNotice is what to change about the card: nil is nothing. shown is
// the projection a standing card says.
func signalNotice(projected, shown int, up bool) *NoticeChange {
	switch {
	case projected < carSignalsCalm:
		if up {
			return &NoticeChange{Op: "clear", Source: "car", Key: carSignalsKey}
		}
	case up && projected < shown+shown/10: // each change can notify again
	case up || projected >= carSignalsWarn:
		about := strconv.FormatFloat(float64(projected/10000)/100, 'f', -1, 64)
		// Put away as close to the limit, it says so when the month is over it.
		level := 1 + projected/carSignalsFree
		return &NoticeChange{Op: "raise", Source: "car", Key: carSignalsKey, Kind: noticeState, Level: level,
			Title: "The cars are close to Tesla’s free limit", Severity: "warning",
			Body: "At this rate they send about " + about + " million signals this month. 1.5 million are free. " +
				"Over that with no billing limit set, Tesla removes their telemetry setup and recording stops. " +
				"Jevons does not change the billing limit."}
	}
	return nil
}

// guardCarSignals raises or clears the free-limit card.
func (s *Server) guardCarSignals(h *carHistory, now time.Time) {
	y, m, _ := now.UTC().Date()
	month, first, err := h.sentSince(time.Date(y, m, 1, 0, 0, 0, 0, time.UTC).UnixMilli())
	if err != nil || first == 0 {
		if err != nil {
			log.Printf("car signals: %v", err)
		}
		return
	}
	from := now.Add(-carSignalsSince)
	if t := time.UnixMilli(first); t.After(from) {
		from = t
	}
	recent, _, err := h.sentSince(from.UnixMilli())
	if err != nil {
		log.Printf("car signals: %v", err)
		return
	}
	projected := projectSignals(recent, month, now.Sub(from), now.UTC())
	up, _, _ := s.carNotice(carSignalsKey)
	shown, _ := strconv.Atoi(s.planSetting(settingSignals))
	n := signalNotice(projected, shown, up)
	if n == nil {
		return
	}
	if err := s.changeNotice(*n); err != nil {
		log.Printf("car signals: %v", err)
		return
	}
	s.keepPlanSetting(settingSignals, strconv.Itoa(projected))
}
