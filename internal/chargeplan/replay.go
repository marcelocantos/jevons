// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package chargeplan

import "time"

// History is one car's past.
type History struct {
	Car      string
	Readings []Reading
	// Limit is the charge its charges stop at; 0 is 80.
	Limit float64
}

// Outcome is how a stretch of the past went, for all the cars.
type Outcome struct {
	// LowDays is the days a car went under Floor, and Lowest its charge.
	LowDays int
	Lowest  float64
	// Plugs is how many times a car was put on the charger at home.
	Plugs int
}

// Result compares what happened with what would have.
type Result struct {
	// Days is the car days judged, and Unknown the hours in them the
	// history does not account for (taken as using nothing).
	Days, Unknown int
	// Did is what happened. Told is the same drives with the cars charged
	// only when, and as soon as, Decide said to.
	Did, Told Outcome
}

// Replay runs the cars' past again with the advice followed. Each day is
// advised on from the days before it, so nothing is known early; judging
// starts once every car has MinDays. The drives are taken to be the same
// whatever the charge.
func Replay(cars []History, loc *time.Location) Result {
	res := Result{Did: Outcome{Lowest: 100}, Told: Outcome{Lowest: 100}}
	var end time.Time
	for _, c := range cars {
		if n := len(c.Readings); n == 0 {
			return res
		} else if e := c.Readings[n-1].At; end.IsZero() || e.Before(end) {
			end = e
		}
	}
	if len(cars) == 0 {
		return res
	}
	var begin time.Time
	for _, c := range cars {
		days := split(c.Readings, loc)
		if len(days) <= MinDays {
			return res
		}
		if d := days[MinDays].date.Add(dayStarts * time.Hour); d.After(begin) {
			begin = d
		}
	}

	now := make([]Now, len(cars))
	next := make([]int, len(cars)) // the first reading not yet passed
	for i, c := range cars {
		limit := c.Limit
		if limit == 0 {
			limit = 80
		}
		now[i] = Now{Car: c.Car, State: Unplugged, Limit: limit}
		next[i] = len(until(c.Readings, begin))
		if next[i] > 0 {
			now[i].Level = c.Readings[next[i]-1].Level
		}
	}
	type key struct {
		car int
		day time.Time
	}
	didLow, toldLow := map[key]bool{}, map[key]bool{}
	var today time.Time
	const step = 30 * time.Minute
	for t := begin; t.Before(end); t = t.Add(step) {
		d := dayOf(t, loc)
		if !d.Equal(today) {
			today = d
			for i, c := range cars {
				now[i].Habits = Learn(c.Readings, t, loc)
				res.Days++
			}
		}
		for i, c := range cars {
			k := key{i, d}
			// What was used up to t, and what really happened.
			for ; next[i] < len(c.Readings) && !c.Readings[next[i]].At.After(t); next[i]++ {
				j := next[i]
				b := c.Readings[j]
				if j > 0 {
					a := c.Readings[j-1]
					used, known := between(a, b)
					if !known {
						res.Unknown += int(b.At.Sub(a.At).Hours())
					}
					now[i].Level = max(0, now[i].Level-used)
					if a.State == Unplugged && b.State > Unplugged && b.Where == Home {
						res.Did.Plugs++
					}
				}
				now[i].Where = b.Where
				if b.Level < Floor {
					didLow[k] = true
				}
				res.Did.Lowest = min(res.Did.Lowest, b.Level)
			}
			n := &now[i]
			if n.Where != Home {
				n.State = Unplugged
			}
			if n.State == Charging {
				rate := n.Rate
				if rate == 0 {
					rate = 10
				}
				if n.Level += rate * step.Hours(); n.Level >= n.Limit {
					n.Level, n.State = n.Limit, Plugged
				}
			}
			if n.Level < Floor {
				toldLow[k] = true
			}
			res.Told.Lowest = min(res.Told.Lowest, n.Level)
		}
		if h := t.In(loc).Hour(); h < wakes || h >= bedtime {
			continue // nobody is up to plug one in
		}
		p := Decide(now, t, loc)
		if p.First == "" || p.FirstOn || p.At.After(t) {
			continue
		}
		for i := range now {
			if now[i].Car == p.First {
				now[i].State = Charging
				res.Told.Plugs++
			} else {
				now[i].State = Unplugged
			}
		}
	}
	res.Did.LowDays, res.Told.LowDays = len(didLow), len(toldLow)
	return res
}
