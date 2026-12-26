// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package chargeplan

import (
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

var sydney = func() *time.Location {
	l, err := time.LoadLocation("Australia/Sydney")
	if err != nil {
		panic(err)
	}
	return l
}()

// at is a time in a made-up history, whose day 0 is a Monday.
func at(day, hour, minute int) time.Time {
	return time.Date(2026, 2, 2+day, hour, minute, 0, 0, sydney)
}

// diary writes a car's readings by hand.
type diary struct {
	rs    []Reading
	level float64
}

func (d *diary) add(t time.Time, s State, w Where) {
	d.rs = append(d.rs, Reading{At: t, Level: d.level, State: s, Where: w})
}

// drive is out at one hour and home at another, half the cost each way.
func (d *diary) drive(day, out, back int, cost float64) {
	d.add(at(day, out, 0), Unplugged, Home)
	d.add(at(day, out, 1), Unplugged, Away)
	d.level = max(1, d.level-cost/2)
	d.add(at(day, out, 40), Unplugged, Away)
	d.add(at(day, back, 0), Unplugged, Away)
	d.level = max(1, d.level-cost/2)
	d.add(at(day, back, 40), Unplugged, Home)
}

// charge gains 10% an hour from 21:00.
func (d *diary) charge(day int, to float64) {
	for m := 0; ; m += 30 {
		s := Charging
		if d.level >= to {
			d.level, s = to, Plugged
		}
		d.add(at(day, 21, m), s, Home)
		if s == Plugged {
			return
		}
		d.level += 5
	}
}

// commuter is weeks of weekday commutes, 8:00 to 17:00, at work% each and
// 4% errands at weekends, charged at 21:00.
func commuter(weeks int, work float64) []Reading {
	d := &diary{level: 90}
	d.add(at(0, 4, 0), Unplugged, Home)
	for n := range weeks * 7 {
		if n%7 < 5 {
			d.drive(n, 8, 17, work)
		} else {
			d.drive(n, 10, 11, 4)
		}
		d.charge(n, 90)
	}
	d.add(at(weeks*7, 4, 30), Unplugged, Home)
	return d.rs
}

// car is a commuter as it stands on the Monday after three weeks.
func car(id string, work, level float64, t time.Time) Now {
	return Now{Car: id, Habits: Learn(commuter(3, work), t, sydney), Level: level, State: Unplugged, Where: Home}
}

func said(p Plan) string {
	title, body := Say(p, func(id string) string { return id }, sydney)
	return title + " | " + body
}

func TestHabitsAreLearned(t *testing.T) {
	h := Learn(commuter(3, 30), at(21, 19, 0), sydney)
	if len(h.days) != 21 || h.Leaves != 8*60+1 || h.PlugsIn != 21*60 || math.Abs(h.Rate-10) > 0.01 || h.PlugsAt != 60 {
		t.Fatalf("%d days, %+v", len(h.days), Habits{Leaves: h.Leaves, PlugsIn: h.PlugsIn, PlugsAt: h.PlugsAt, Rate: h.Rate})
	}
}

// Home at 48% on a Monday evening, with a 30% work day tomorrow: it waits
// for the hour the household plugs in, and says why.
func TestTheUsualHourUnlessThatIsTooLate(t *testing.T) {
	now := at(21, 18, 0)
	p := Decide([]Now{car("Bingo", 30, 48, now)}, now, sydney)
	if p.First != "Bingo" || !p.At.Equal(at(21, 21, 0)) || p.Then != "" {
		t.Fatalf("%+v", p)
	}
	if got := said(p); got != "Put Bingo on the charger | Bingo is at 48%, and Tuesday is usually a work day, which takes up to 30%." {
		t.Fatal(got)
	}
	// It would be 60% short of safe at 21:00 with 6 hours a night at this
	// rate, so it starts now.
	slow := car("Bingo", 60, 21, now)
	slow.Rate = 5
	if p = Decide([]Now{slow}, now, sydney); p.First != "Bingo" || !p.At.Equal(now) {
		t.Fatalf("%+v", p)
	}
	// Before work, with too little for today.
	now = at(21, 7, 0)
	p = Decide([]Now{car("Bingo", 30, 40, now)}, now, sydney)
	if !p.Cars[0].Urgent || !p.At.Equal(now) || !strings.Contains(said(p), "too low for the rest of today") {
		t.Fatalf("%+v %s", p, said(p))
	}
	// At 60% tomorrow is covered; the day after is not.
	now = at(21, 18, 0)
	p = Decide([]Now{car("Bingo", 30, 60, now)}, now, sydney)
	if p.First != "" || p.Cars[0].Wait != 1 || said(p) != " | " {
		t.Fatalf("%+v", p)
	}
}

func TestAFridayLooksPastTheWeekend(t *testing.T) {
	now := at(18, 19, 0) // the third Friday
	c := car("Bingo", 30, 40, now)
	p := Decide([]Now{c}, now, sydney)
	if o := p.Cars[0]; p.First != "" || o.Out || o.Wait != 2 || o.Night.Weekday() != time.Sunday {
		t.Fatalf("40%% on a Friday lasts until Sunday night: %+v", p)
	}
}

func TestOneChargerTwoCars(t *testing.T) {
	now := at(21, 21, 0)
	low, fine := car("Bingo", 30, 40, now), car("Bluey", 10, 60, now)
	p := Decide([]Now{fine, low}, now, sydney)
	if p.First != "Bingo" || p.Then != "" || p.Off != "" || !strings.HasSuffix(said(p), "Bluey can wait until Thursday.") {
		t.Fatalf("%+v %s", p, said(p))
	}

	// Bluey sits finished on the charger Bingo needs.
	done := fine
	done.State = Plugged
	if p = Decide([]Now{done, low}, now, sydney); p.Off != "Bluey" || !strings.HasPrefix(said(p), "Swap Bluey for Bingo on the charger") {
		t.Fatalf("%+v %s", p, said(p))
	}

	// Both need it. Bluey has 5% to gain, so it goes first and Bingo has
	// the night.
	quick := car("Bluey", 10, 30, now)
	p = Decide([]Now{low, quick}, now, sydney)
	if p.First != "Bluey" || p.Then != "Bingo" || p.Short || p.SwapAt.Sub(now) != 30*time.Minute || !strings.Contains(said(p), "Then swap to Bingo at about 9:30 pm.") {
		t.Fatalf("%+v %s", p, said(p))
	}
	// At 22:50 it would not be done before bed, so the worse one goes on.
	late := at(21, 22, 50)
	if p = Decide([]Now{quick, low}, late, sydney); p.First != "Bingo" || p.Then != "Bluey" {
		t.Fatalf("%+v", p)
	}

	// Bingo is charging already: only the swap is said, or nothing.
	on := low
	on.State = Charging
	if p = Decide([]Now{quick, on}, now, sydney); p.First != "Bingo" || !p.FirstOn || p.Then != "Bluey" || p.Off != "" || !strings.HasPrefix(said(p), "Swap Bingo for Bluey at ") {
		t.Fatalf("%+v %s", p, said(p))
	}
	if p = Decide([]Now{fine, on}, now, sydney); p.First != "" {
		t.Fatalf("%+v", p)
	}

	// Both due tomorrow night: one goes tonight.
	p = Decide([]Now{car("Bingo", 30, 62, now), car("Bluey", 30, 60, now)}, now, sydney)
	if p.First != "Bluey" || p.Then != "" || !strings.Contains(said(p), "both cars are due by Tuesday") {
		t.Fatalf("%+v %s", p, said(p))
	}
}

func TestOnlyACarAtHomeWithHistoryIsAdvisedOn(t *testing.T) {
	now := at(21, 21, 0)
	for _, w := range []Where{Away, Nowhere} {
		c := car("Bingo", 30, 30, now)
		c.Where = w
		if p := Decide([]Now{c}, now, sydney); p.First != "" || !p.Cars[0].Known {
			t.Fatalf("where %v: %+v", w, p)
		}
	}
	early := at(7, 21, 0)
	p := Decide([]Now{{Car: "Bingo", Habits: Learn(commuter(1, 30), early, sydney), Level: 22, State: Unplugged, Where: Home}}, early, sydney)
	if p.First != "" || p.Cars[0].Known || p.Cars[0].Days != 7 {
		t.Fatalf("a week is not enough: %+v", p)
	}
}

func TestWhatCannotBeKnownIsLeftOut(t *testing.T) {
	r := func(day, hour int, level float64, w Where) Reading {
		return Reading{at(day, hour, 0), level, Unplugged, w}
	}
	total := func(d day) (sum float64) {
		for _, u := range d.use {
			sum += u
		}
		return sum
	}
	days := split([]Reading{
		r(0, 4, 80, Home), r(1, 4, 79, Home), // asleep: known
		r(2, 4, 40, Home), // the feed was down for a drive
		r(3, 4, 70, Home), // or for a charge
		r(4, 4, 69, Nowhere),
		r(5, 4, 68, Home), // home was not known
	}, sydney)
	if len(days) != 2 || math.Abs(total(days[0])-1) > 1e-9 || !days[1].date.Equal(at(3, 0, 0)) {
		t.Fatalf("%+v", days)
	}
	// 02:00 belongs to the evening before, and downhill comes off the use.
	days = split([]Reading{
		r(0, 4, 80, Home), r(0, 20, 80, Away), r(0, 21, 70, Away), {at(0, 21, 30), 72, Unplugged, Away},
		r(1, 2, 60, Home), r(1, 4, 60, Home),
	}, sydney)
	if len(days) != 1 || math.Abs(total(days[0])-20) > 1e-9 || !days[0].out || days[0].left != 20*60 {
		t.Fatalf("%+v", days)
	}
}

func TestStateOf(t *testing.T) {
	for v, want := range map[string]State{
		"DetailedChargeStateDisconnected": Unplugged, "DetailedChargeStateNoPower": Unplugged,
		"DetailedChargeStateCharging": Charging, "DetailedChargeStateStarting": Charging,
		"DetailedChargeStateComplete": Plugged, "DetailedChargeStateStopped": Plugged, "": Unknown,
	} {
		if got := StateOf(v); got != want {
			t.Errorf("%q is %v, want %v", v, got, want)
		}
	}
}

// household is a made-up family: one car commutes most weekdays, the other
// does errands, both have the odd weekend trip, and somebody usually
// charges the lower one when it looks low.
func household(seed uint64, days int) []History {
	rng := rand.New(rand.NewPCG(seed, 1))
	vary := func(mean, sd float64) float64 { return max(0.5, mean+sd*rng.NormFloat64()) }
	cars := []*diary{{level: 80}, {level: 70}}
	for _, c := range cars {
		c.add(at(0, 4, 0), Unplugged, Home)
	}
	for n := range days {
		weekday := n%7 < 5
		for i, c := range cars {
			c.add(at(n, 7, 0), Unplugged, Home)
			switch {
			case i == 0 && weekday && rng.Float64() < 0.8:
				c.drive(n, 8, 17, vary(26, 4))
			case !weekday && rng.Float64() < 0.3:
				c.drive(n, 9, 16, vary(30, 10))
			default:
				c.drive(n, 10, 11, vary(7, 4))
			}
		}
		low := cars[0]
		if cars[1].level < low.level {
			low = cars[1]
		}
		if low.level < 45 && rng.Float64() < 0.8 {
			low.charge(n, 80)
		}
	}
	return []History{{Car: "a", Readings: cars[0].rs}, {Car: "b", Readings: cars[1].rs}}
}

// On made-up households the advice, followed, leaves far fewer days below
// the floor. This shows the machinery works; it says nothing about the
// owner's cars, which only their own history can.
func TestReplayOfMadeUpHouseholds(t *testing.T) {
	var all Result
	for seed := range uint64(20) {
		r := Replay(household(seed, 84), sydney)
		all.Days += r.Days
		all.Unknown += r.Unknown
		all.Did.LowDays += r.Did.LowDays
		all.Told.LowDays += r.Told.LowDays
		all.Did.Plugs += r.Did.Plugs
		all.Told.Plugs += r.Told.Plugs
	}
	t.Logf("%+v", all)
	if all.Days == 0 || all.Unknown != 0 || all.Did.LowDays < 50 {
		t.Fatalf("not a test of anything: %+v", all)
	}
	if all.Told.LowDays*5 > all.Did.LowDays {
		t.Errorf("following the advice leaves too many low days: %+v", all)
	}
	if r := Replay(household(1, 10), sydney); r.Days != 0 {
		t.Errorf("ten days cannot be judged: %+v", r)
	}
}
