// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package chargeplan

import (
	"math"
	"sort"
	"time"
)

const (
	// MinDays is how many whole days must be known before a car is advised
	// on: two of each day of the week.
	MinDays = 14

	// dayStarts is the hour a car's day begins. A late drive home belongs
	// to the day it ended, and 01:00 is still "tonight".
	dayStarts = 4
	// outHours away from home in one stretch makes a day out: work and
	// back, or a day trip.
	outHours = 4.0
	// lookBack is how many of the same day of the week say whether a day
	// is a day out. One in lookBack is enough: planning for a drive that
	// does not happen costs a plug, missing one costs the car.
	lookBack = 4
	// poolDays is the most recent like days whose cost is used, and
	// minPool the fewest that can be.
	poolDays = 20
	minPool  = 4
	// high is the share of like days that cost no more than the figure
	// planned for.
	high = 0.8
	// minPlugs is how many times plugging in at home makes a habit.
	minPlugs = 3

	// A car that slept through a gap wakes with about the charge it had.
	// A longer gap that took more than idle drain hid a drive (the feed was
	// down), and one that gained hid a charge: what happened then is not
	// known.
	sleepGap  = 12 * time.Hour
	idleRate  = 0.5 // percent an hour
	chargeGap = 6 * time.Hour
	// knownHours of a day must be accounted for before it counts.
	knownHours = 20.0
	// Going downhill gives a little back; more than this is a charge.
	regen = 3.0
)

// Habits is how a car is used and charged.
type Habits struct {
	// Leaves is when it sets off on a day out, and PlugsIn when it is
	// usually plugged in at home: minutes after midnight, or -1.
	Leaves, PlugsIn int
	// PlugsAt is the charge it usually has by then; meaningless without
	// PlugsIn.
	PlugsAt float64
	// Rate is the percent an hour a charge at home gains; 0 is not known.
	Rate float64
	days []day
}

// day is one whole car day.
type day struct {
	date time.Time
	// use is the percent that left the battery in each hour of the day,
	// counted from dayStarts, whatever was put back.
	use [24]float64
	// out is whether the car was away for outHours in one stretch, and
	// left when that began, in minutes after midnight.
	out  bool
	left int
}

// Learn works out a car's habits from its readings, in time order, up to
// now. A day still going on is not learned from.
func Learn(rs []Reading, now time.Time, loc *time.Location) Habits {
	rs = until(rs, now)
	h := Habits{Leaves: -1, PlugsIn: -1}
	today := dayOf(now, loc)
	var left []float64
	for _, d := range split(rs, loc) {
		if !d.date.Before(today) {
			continue
		}
		h.days = append(h.days, d)
		if d.out {
			left = append(left, float64(d.left))
		}
	}
	if len(left) >= minPlugs {
		sort.Float64s(left)
		h.Leaves = int(rank(left, 0.5))
	}

	var when, level, rates []float64
	for i := 1; i < len(rs); i++ {
		a, b := rs[i-1], rs[i]
		if a.State == Unplugged && b.State > Unplugged && b.Where == Home {
			// Counted from dayStarts, so evenings and past midnight are
			// neighbours.
			when = append(when, minuteOfDay(b.At, loc))
			level = append(level, b.Level)
		}
	}
	if len(when) >= minPlugs {
		sort.Float64s(when)
		sort.Float64s(level)
		h.PlugsIn = (int(rank(when, 0.5)) + dayStarts*60) % (24 * 60)
		h.PlugsAt = rank(level, 0.5)
	}
	for i := 0; i < len(rs); {
		j := i
		for j < len(rs) && rs[j].State == Charging && rs[j].Where == Home {
			j++
		}
		if j == i {
			i++
			continue
		}
		gain, took := rs[j-1].Level-rs[i].Level, rs[j-1].At.Sub(rs[i].At).Hours()
		if gain >= 5 && took > 0 {
			rates = append(rates, gain/took)
		}
		i = j
	}
	if len(rates) > 0 {
		sort.Float64s(rates)
		h.Rate = rank(rates, 0.5)
	}
	return h
}

// cost is what the day d is expected to take from the battery from hour
// slot from on: half such days take no more than typical, and four in five
// no more than most.
func (h Habits) cost(d time.Time, from int) (out bool, typical, most float64, ok bool) {
	same := 0
	for i := len(h.days) - 1; i >= 0 && same < lookBack; i-- {
		if h.days[i].date.Weekday() == d.Weekday() {
			same++
			out = out || h.days[i].out
		}
	}
	if same == 0 {
		return false, 0, 0, false
	}
	pick := func(like func(day) bool) []float64 {
		var use []float64
		for i := len(h.days) - 1; i >= 0 && len(use) < poolDays; i-- {
			if like(h.days[i]) {
				sum := 0.0
				for _, u := range h.days[i].use[from:] {
					sum += u
				}
				use = append(use, max(0, sum))
			}
		}
		sort.Float64s(use)
		return use
	}
	// Like days: the same kind, on a weekday or at a weekend as d is; the
	// same kind on any day when those are few.
	use := pick(func(x day) bool { return x.out == out && weekend(x.date) == weekend(d) })
	if len(use) < minPool {
		use = pick(func(x day) bool { return x.out == out })
	}
	switch {
	case len(use) == 0:
		return out, 0, 0, false
	case len(use) < minPool:
		// Too few of the kind to rank. The dearest is planned for, so a new
		// commute counts from its first day.
		return out, rank(use, 0.5), use[len(use)-1], true
	}
	return out, rank(use, 0.5), rank(use, high), true
}

// split sums readings into the days that are known well enough to use,
// oldest first.
func split(rs []Reading, loc *time.Location) []day {
	type tally struct {
		day
		known, away float64
	}
	sums := map[time.Time]*tally{}
	at := func(d time.Time) *tally {
		if sums[d] == nil {
			sums[d] = &tally{day: day{date: d}}
		}
		return sums[d]
	}
	for i := 1; i < len(rs); i++ {
		used, known := between(rs[i-1], rs[i])
		if !known {
			continue
		}
		perHour := used / rs[i].At.Sub(rs[i-1].At).Hours()
		for from := rs[i-1].At; from.Before(rs[i].At); {
			// To the end of the clock hour.
			to := from.Truncate(time.Minute).Add(time.Duration(60-from.In(loc).Minute()) * time.Minute)
			if rs[i].At.Before(to) {
				to = rs[i].At
			}
			t, h := at(dayOf(from, loc)), to.Sub(from).Hours()
			t.known += h
			t.use[slot(from, loc)] += perHour * h
			from = to
		}
	}
	// Stretches away from home, a day at a time.
	for i := 0; i < len(rs); {
		j := i + 1
		for j < len(rs) && rs[j].Where == rs[i].Where {
			j++
		}
		if rs[i].Where == Away {
			end := rs[min(j, len(rs)-1)].At
			for from := rs[i].At; from.Before(end); {
				d := dayOf(from, loc)
				to := time.Date(d.Year(), d.Month(), d.Day()+1, dayStarts, 0, 0, 0, loc)
				if end.Before(to) {
					to = end
				}
				if t, h := at(d), to.Sub(from).Hours(); h > t.away {
					t.away, t.left = h, (int(minuteOfDay(from, loc))+dayStarts*60)%(24*60)
				}
				from = to
			}
		}
		i = j
	}
	var days []day
	for _, t := range sums {
		if t.known >= knownHours {
			t.out = t.away >= outHours
			days = append(days, t.day)
		}
	}
	sort.Slice(days, func(i, j int) bool { return days[i].date.Before(days[j].date) })
	return days
}

// between is the percent used from one reading to the next, and whether
// that and where the car was are known.
func between(a, b Reading) (used float64, known bool) {
	gap := b.At.Sub(a.At)
	if gap <= 0 || a.Where == Nowhere {
		return 0, false
	}
	used = a.Level - b.Level
	switch charging := a.State == Charging || b.State == Charging; {
	case used < 0 && !charging && used >= -regen && gap <= time.Hour:
		return used, true // given back on the road: off the day's use
	case used < 0:
		return 0, gap <= chargeGap
	case gap > sleepGap && used/gap.Hours() > idleRate:
		return 0, false
	}
	return used, true
}

// until is the readings up to t.
func until(rs []Reading, t time.Time) []Reading {
	return rs[:sort.Search(len(rs), func(i int) bool { return rs[i].At.After(t) })]
}

// rank is the smallest of the sorted values that share q of them do not
// exceed.
func rank(sorted []float64, q float64) float64 {
	return sorted[max(0, int(math.Ceil(q*float64(len(sorted))))-1)]
}

func weekend(d time.Time) bool {
	return d.Weekday() == time.Saturday || d.Weekday() == time.Sunday
}

// DayOf is the car day t falls in, as its date's midnight: a day starts at
// 04:00, so a late evening is one with the small hours after it.
func DayOf(t time.Time, loc *time.Location) time.Time { return dayOf(t, loc) }

func dayOf(t time.Time, loc *time.Location) time.Time {
	l := t.In(loc)
	y, m, d := l.Date()
	if l.Hour() < dayStarts {
		d--
	}
	return time.Date(y, m, d, 0, 0, 0, 0, loc)
}

// slot is the hour of the car day t falls in, 0 being dayStarts.
func slot(t time.Time, loc *time.Location) int {
	return (t.In(loc).Hour() - dayStarts + 24) % 24
}

// minuteOfDay is t's minute of the car day, by the clock.
func minuteOfDay(t time.Time, loc *time.Location) float64 {
	return float64(slot(t, loc)*60 + t.In(loc).Minute())
}
