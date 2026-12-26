// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Package chargeplan learns how the household uses and charges its cars,
// and says when to put which one on the one charger.
//
// Below 20% a car starts shutting things off. So the question, at any
// moment, is whether a car's charge, less what the rest of today and
// tomorrow usually cost it, stays above that. Learn works out each car's
// Habits from its past readings; Decide compares them with now; Say puts
// the answer in words; Replay tests the advice against the past.
//
// It is arithmetic on past days, not a fitted model, so each answer has a
// reason a person can check. A reading says whether the car was at home and
// nothing else about where it was. The package does no I/O.
package chargeplan

import (
	"math"
	"sort"
	"time"
)

const (
	// Floor is the charge, in percent, a car should stay above.
	Floor = 20.0
	// Margin is kept above Floor when planning.
	Margin = 5.0
	// Nights is how far ahead a car is said to be able to wait.
	Nights = 7

	// bedtime and wakes bound the hours anyone moves a cable.
	bedtime = 23
	wakes   = 7
)

// State is what a car's charge port is doing.
type State int

const (
	// Unknown is a car that has not said.
	Unknown State = iota
	// Unplugged takes no charge. A cable with no power counts.
	Unplugged
	// Charging is taking charge or about to.
	Charging
	// Plugged is on the cable and taking no charge: finished, or stopped.
	// A stopped car may be waiting for its own schedule; Tesla's field does
	// not say.
	Plugged
)

// StateOf reads Tesla's DetailedChargeState.
func StateOf(v string) State {
	switch v {
	case "DetailedChargeStateDisconnected", "DetailedChargeStateNoPower":
		return Unplugged
	case "DetailedChargeStateStarting", "DetailedChargeStateCharging":
		return Charging
	case "DetailedChargeStateComplete", "DetailedChargeStateStopped":
		return Plugged
	}
	return Unknown
}

// Where is whether a car is at home. The zero value is not knowing.
type Where int

const (
	Nowhere Where = iota
	Home
	Away
)

// Reading is a car at one moment. One is kept whenever any part changes.
type Reading struct {
	At    time.Time
	Level float64 // percent
	State State
	Where Where
}

// Now is a car as it stands, with what is known of its habits.
type Now struct {
	Car string
	Habits
	Level float64
	State State
	Where Where
	// FullIn is how long the car says it needs to reach Limit; zero is not
	// said. Used only until a charge at home has been seen.
	FullIn time.Duration
	Limit  float64
}

// Outlook is what is expected of one car.
type Outlook struct {
	Car   string
	Level float64
	// Known is false until there is history enough; then only Days means
	// anything, and nothing may be said about whether the car can wait.
	Known bool
	Days  int // whole days seen, of the MinDays needed
	// Urgent is when the rest of today alone is too much.
	Urgent bool
	// Out is whether tomorrow is expected to be a day out.
	Out bool
	// Rest is what the rest of today usually takes, in percent. High is
	// what tomorrow takes at most four times in five, and After what would
	// then be left.
	Rest, High, After float64
	// Wait is how many nights the car can go before it must charge: 0 is
	// tonight, Nights is no need in sight. Night is that night's date.
	Wait  int
	Night time.Time
	// Target is the charge that makes tomorrow safe, and Hours how long
	// that takes at home; infinite is not known.
	Target, Hours float64
}

// Plan is what to do next. With First empty there is nothing to do.
type Plan struct {
	// First goes on the charger at At: now, or later today at the hour the
	// household usually plugs in when that leaves time enough. A card is
	// raised once At has come, and Decide asked again until then.
	First string
	At    time.Time
	// FirstOn is when First is charging already, and only the swap to Then
	// needs saying.
	FirstOn bool
	// Off is a car on the charger that can come off for First.
	Off string
	// Then is a second car that also needs tonight, and SwapAt when First
	// has enough; zero is not known. Short is when the night is not known
	// to be long enough for both.
	Then   string
	SwapAt time.Time
	Short  bool
	// Cars holds every car, in the order given.
	Cars []Outlook
}

// Decide says what to do about the cars at any moment.
func Decide(cars []Now, now time.Time, loc *time.Location) Plan {
	var p Plan
	byID := map[string]Now{}
	var on string                // the car taking up the charger
	var needs, waiting []Outlook // must charge before tomorrow; can wait
	for _, c := range cars {
		o := c.outlook(now, loc)
		p.Cars = append(p.Cars, o)
		byID[c.Car] = c
		if c.Where != Home || c.State == Unknown {
			continue // only a car at home is advised on
		}
		if c.State != Unplugged {
			on = c.Car
		}
		switch {
		case !o.Known || c.State == Plugged:
			// Plugged has all it will take: more is not a plan.
		case o.Wait == 0:
			needs = append(needs, o)
		case c.State == Unplugged:
			waiting = append(waiting, o)
		}
	}
	ahead := func(s []Outlook) func(i, j int) bool {
		return func(i, j int) bool {
			a, b := s[i], s[j]
			if a.Urgent != b.Urgent {
				return a.Urgent
			}
			if a.Wait != b.Wait {
				return a.Wait < b.Wait
			}
			return a.After < b.After
		}
	}
	if len(needs) == 0 {
		// One car a night: when more cars share a deadline than there are
		// nights after this one, one of them goes tonight.
		sort.SliceStable(waiting, ahead(waiting))
		for i, o := range waiting {
			if o.Wait < Nights && i+1 > o.Wait && on == "" {
				p.First = waiting[0].Car
				p.At = byID[p.First].plugAt(waiting[0], now, loc)
				break
			}
		}
		return p
	}

	sort.SliceStable(needs, ahead(needs))
	if len(needs) > 1 {
		quick := 0
		for i := range needs {
			if needs[i].Hours < needs[quick].Hours {
				quick = i
			}
		}
		charging := -1
		for i := range needs {
			if byID[needs[i].Car].State == Charging {
				charging = i
			}
		}
		switch {
		case charging >= 0:
			needs[0], needs[charging] = needs[charging], needs[0]
		case needs[0].Urgent:
		case !now.Add(span(needs[quick].Hours)).After(next(now, bedtime*60, loc)):
			// The quicker one is done before bed; the other has the night.
			needs[0], needs[quick] = needs[quick], needs[0]
		}
		p.Then = needs[1].Car
		if !math.IsInf(needs[0].Hours, 1) {
			p.SwapAt = now.Add(span(needs[0].Hours))
		}
		both := needs[0].Hours + needs[1].Hours
		p.Short = len(needs) > 2 || math.IsInf(both, 1) || now.Add(span(both)).After(next(now, wakes*60, loc))
	}
	p.First, p.At = needs[0].Car, now
	p.FirstOn = byID[p.First].State == Charging
	switch {
	case p.FirstOn && p.Then == "":
		p.First, p.FirstOn, p.At = "", false, time.Time{} // already doing what it should
	case p.Then == "":
		p.At = byID[p.First].plugAt(needs[0], now, loc)
	}
	if p.First != "" && on != p.First {
		p.Off = on
	}
	return p
}

// plugAt is when to plug the car in: the household's usual time if that is
// still to come today and leaves time enough before the car is needed.
func (c Now) plugAt(o Outlook, now time.Time, loc *time.Location) time.Time {
	if o.Urgent || c.PlugsIn < 0 {
		return now
	}
	at := next(now, c.PlugsIn, loc)
	leaves := wakes * 60
	if c.Leaves >= 0 {
		leaves = c.Leaves
	}
	if !dayOf(at, loc).Equal(dayOf(now, loc)) || at.Add(span(o.Hours)).After(next(at, leaves, loc)) {
		return now
	}
	return at
}

func span(h float64) time.Duration {
	return time.Duration(min(h, 1000) * float64(time.Hour))
}

// next is the first time from t on that the local clock shows minute.
func next(t time.Time, minute int, loc *time.Location) time.Time {
	y, m, d := t.In(loc).Date()
	at := time.Date(y, m, d, 0, minute, 0, 0, loc)
	if at.Before(t) {
		at = time.Date(y, m, d+1, 0, minute, 0, 0, loc)
	}
	return at
}

// outlook is what is expected of the car from now.
func (c Now) outlook(now time.Time, loc *time.Location) Outlook {
	o := Outlook{Car: c.Car, Level: c.Level, Days: len(c.days), Wait: Nights}
	if o.Days < MinDays {
		return o
	}
	today := dayOf(now, loc)
	_, rest, restMost, ok := c.cost(today, slot(now, loc))
	if !ok {
		return o
	}
	o.Rest = rest
	o.Urgent = c.Level-restMost < Floor+Margin
	level := c.Level - rest
	for n := range Nights {
		out, typical, most, ok := c.cost(today.AddDate(0, 0, n+1), 0)
		if !ok {
			return o
		}
		if n == 0 {
			o.Out, o.High, o.After = out, most, level-most
			o.Target = min(100, Floor+Margin+most+rest)
		}
		if n == 0 && o.Urgent || level-most < Floor+Margin {
			o.Wait = n
			break
		}
		level -= typical
	}
	rate := c.Rate
	if rate == 0 && c.State == Charging && c.FullIn > 0 && c.Limit > c.Level {
		rate = (c.Limit - c.Level) / c.FullIn.Hours()
	}
	o.Hours = math.Inf(1)
	if rate > 0 {
		o.Hours = max(0, o.Target-c.Level) / rate
	}
	o.Known = true
	o.Night = today.AddDate(0, 0, o.Wait)
	return o
}
