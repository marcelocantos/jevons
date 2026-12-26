// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"log"
	"maps"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// The one car card (the owner, 2026-12-25: "A more useful card would be when
// the car is running low on charge"): a parked car that is not plugged in and
// is nearly down to where it starts limiting its features. A car's other
// states ask nothing of the owner and raise nothing; its battery is data
// (car_fact), asked about in conversation.
//
// There is no fact yet of the car being at home, so "parked (not in a driving
// gear) and not plugged in" stands for it.

const (
	// carLimitsBelow is where the car starts shutting features off.
	carLimitsBelow = 20
	// carWarnBelow is the default warning level, above it, so there is time
	// to act. The setting car_warn_below changes it.
	carWarnBelow = 30
	// carWarnMargin is how far above the level a car must be before its
	// card goes, so a reading that hovers there does not flap.
	carWarnMargin = 3

	settingCarWarnBelow = "car_warn_below"
	settingCarSampleAt  = "car_sample_at"

	carSampleKey = "sample/low"
)

// setting is a service setting's value, or "" when it has no row.
func (p *factStore) setting(name string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.db == nil {
		return "", errStoreClosed
	}
	r, err := p.db.Query("SELECT value FROM service_setting WHERE name = ?", name)
	if err != nil || len(r.Rows) == 0 {
		return "", err
	}
	return text(r.Rows[0][0]), nil
}

func (p *factStore) setSetting(name, value string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.db == nil {
		return errStoreClosed
	}
	return inTx(p.db, func(tx *sqlpipe.Tx) error {
		return tx.Exec(`INSERT INTO service_setting (name, value) VALUES (?, ?)
			ON CONFLICT(name) DO UPDATE SET value = excluded.value`, name, value)
	})
}

// carWarnLevel is the percentage at or below which a car is warned about.
func (s *Server) carWarnLevel() int {
	if s.store == nil {
		return carWarnBelow
	}
	v, err := s.store.setting(settingCarWarnBelow)
	if err != nil {
		log.Printf("car notice: %v", err)
	}
	if n, err := strconv.Atoi(v); err == nil && n > 0 && n < 100 {
		return n
	}
	return carWarnBelow
}

// carCards is each standing car notice's title, by key, the dismissed ones
// too: a dismissed card stands until its source clears it.
func (s *Server) carCards() map[string]string {
	const prefix = "notice:car/"
	f := s.topics
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for id, c := range f.state.Context {
		if key, ok := strings.CutPrefix(id, prefix); ok {
			out[key] = c.Badge
		}
	}
	return out
}

func (s *Server) lowChargeCards(f carFacts) {
	// A car the plan card speaks for is not warned about beside it. A
	// dismissed low-charge card stays, so it does not come back as new.
	s.plan.mu.Lock()
	quiet := maps.Clone(s.plan.quiet)
	s.plan.mu.Unlock()
	for car := range quiet {
		if _, dismissed, _ := s.carNotice(car + "/low"); dismissed {
			delete(quiet, car)
		}
	}
	for _, n := range lowChargeNotices(f, s.carWarnLevel(), s.carCards(), quiet, time.Local) {
		if err := s.changeNotice(n); err != nil {
			log.Printf("car notice: %v", err)
		}
	}
}

// pluggedStates are the DetailedChargeState values of a car on a charger,
// charging or not.
var pluggedStates = map[string]bool{
	"DetailedChargeStateCharging": true, "DetailedChargeStateComplete": true, "DetailedChargeStateStopped": true,
	"DetailedChargeStateNoPower": true, "DetailedChargeStateStarting": true,
}

var drivingGears = map[string]bool{"ShiftStateD": true, "ShiftStateR": true, "ShiftStateN": true}

var carShownPercent = regexp.MustCompile(` is at (\d+)%`)

// lowChargeNotices is what to raise and clear, given the facts, the warning
// level, the car cards standing (title by key) and the cars the plan card
// speaks for (quiet). It works from the facts as
// they are, not from a change seen: a car already low when the service starts
// is warned about, and a card standing keeps its occurrence, so a dismissal
// of it holds.
func lowChargeNotices(f carFacts, below int, standing map[string]string, quiet map[string]bool, zone *time.Location) []NoticeChange {
	facts := map[string]map[string]carFact{}
	for _, c := range f.Facts {
		if facts[c.Car] == nil {
			facts[c.Car] = map[string]carFact{}
		}
		facts[c.Car][c.Field] = c
	}
	names := map[string]string{}
	for _, v := range f.Vehicles {
		names[v.ID] = v.Name
	}
	var out []NoticeChange
	clear := func(key string) {
		if _, up := standing[key]; up {
			out = append(out, NoticeChange{Op: "clear", Source: "car", Key: key})
		}
	}
	// A car the feed no longer holds cannot clear its own card later. Only
	// facts actually read (a revision) say a car is gone.
	if f.revision != "" {
		var gone []string
		for key := range standing {
			if car, ok := strings.CutSuffix(key, "/low"); ok && key != carSampleKey && facts[car] == nil {
				gone = append(gone, key)
			}
		}
		sort.Strings(gone)
		for _, key := range gone {
			clear(key)
		}
	}
	cars := make([]string, 0, len(facts))
	for car := range facts {
		cars = append(cars, car)
	}
	sort.Strings(cars)
	for _, car := range cars {
		key := car + "/low"
		state := facts[car]["DetailedChargeState"].Value
		if pluggedStates[state] || quiet[car] {
			clear(key)
			continue
		}
		// Soc first, as the car screen reads it (tesla.luau).
		reading := facts[car]["Soc"]
		if reading.Kind != "float" && reading.Kind != "int" {
			reading = facts[car]["BatteryLevel"]
		}
		pct, err := strconv.Atoi(roundPercent(reading.Value))
		if err != nil {
			continue
		}
		if pct >= below+carWarnMargin {
			clear(key)
			continue
		}
		if pct > below || state != "DetailedChargeStateDisconnected" || drivingGears[facts[car]["Gear"].Value] {
			continue
		}
		// The words of a card standing change only when the battery has
		// fallen, or clearly risen: each change can notify again.
		if m := carShownPercent.FindStringSubmatch(standing[key]); m != nil {
			if shown, _ := strconv.Atoi(m[1]); pct >= shown && pct < shown+2 {
				continue
			}
		}
		out = append(out, lowChargeNotice(key, names[car], pct, time.UnixMilli(reading.At).In(zone)))
	}
	return out
}

// lowChargeNotice is the card's words: which car, how full, when that was read.
func lowChargeNotice(key, name string, pct int, read time.Time) NoticeChange {
	// A notice's title holds 256 bytes; a name that would crowd the rest of
	// it out is not said.
	if name == "" || len(name) > 100 {
		name = "The car"
	}
	p := strconv.Itoa(pct)
	limit := strconv.Itoa(carLimitsBelow)
	title := name + " is at " + p + "% and heading for " + limit + "%"
	body := "At " + limit + "% it starts limiting features. Put it on charge."
	if pct <= carLimitsBelow {
		title = name + " is at " + p + "% and limiting features"
		body = "It limits features at " + limit + "% and below. Put it on charge."
	}
	// Put away at one level, the card comes back at the next one down.
	level := 1
	for _, at := range []int{carLimitsBelow, carLimitsBelow / 2, carLimitsBelow / 4} {
		if pct <= at {
			level++
		}
	}
	return NoticeChange{Op: "raise", Source: "car", Key: key, Title: title, Kind: noticeState, Revision: "low", Level: level,
		Body: body + "\n\nRead " + read.Format("Mon 3:04 pm") + ".", Severity: "warning"}
}

// takeCarSample answers this pad's "try the low-charge card" tap (the
// car/low link, targets.luau) with a sample card, so the card and its
// Dismiss can be tried without waiting for a car to run down. Each tap is a
// new occurrence, shown again after an earlier one was dismissed.
func (l *session) takeCarSample() error {
	s := l.feed.server
	if s == nil || s.store == nil || l.device == nil || !l.hasDeviceColumns("car_sample", "at") {
		return nil
	}
	var at int64
	for r := range l.device.db.Rows("SELECT at FROM car_sample") {
		if err := r.Err(); err != nil {
			return err
		}
		at = max(at, r.Int64(0))
	}
	done, err := s.store.setting(settingCarSampleAt)
	if err != nil {
		return err
	}
	before, _ := strconv.ParseInt(done, 10, 64)
	// A tap far in the past (a pad back after a long time) raises nothing.
	now := time.Now()
	if at <= before || at < now.Add(-time.Hour).UnixMilli() || l.aheadOfClock("car sample", carSampleKey, at, now) {
		return nil
	}
	if err := s.store.setSetting(settingCarSampleAt, strconv.FormatInt(at, 10)); err != nil {
		return err
	}
	n := lowChargeNotice(carSampleKey, "Bingo", 27, time.UnixMilli(at).In(time.Local))
	n.Body = "A sample, not a real reading. " + n.Body
	n.Anew = true
	// Not changeNotice: that shares the topics with every pad, and this one's
	// lock is held. The topic watch shares them.
	id := "notice:" + n.Source + "/" + n.Key
	return l.feed.replaceContext(id, false, map[string]contextTopic{id: toolTopic(n, now.UnixMilli())})
}
