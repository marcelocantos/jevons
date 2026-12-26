// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package chargeplan

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// Say is the plan as a card's title and body, each step with its reason;
// both are empty when there is nothing to do. name turns a car's id into
// what the owner calls it.
func Say(p Plan, name func(string) string, loc *time.Location) (title, body string) {
	if p.First == "" {
		return "", ""
	}
	cars := map[string]Outlook{}
	for _, o := range p.Cars {
		cars[o.Car] = o
	}
	first := cars[p.First]
	var says []string
	if p.FirstOn {
		title = "Swap " + name(p.First) + " for " + name(p.Then)
		if !p.SwapAt.IsZero() {
			title += " at " + clock(p.SwapAt, loc)
		}
		says = append(says, name(p.First)+" will have enough for tomorrow by then.", why(cars[p.Then], name))
	} else {
		title = "Put " + name(p.First) + " on the charger"
		if p.Off != "" {
			title = "Swap " + name(p.Off) + " for " + name(p.First) + " on the charger"
		}
		says = append(says, why(first, name))
		if p.Then != "" {
			swap := "Then swap to " + name(p.Then)
			if !p.SwapAt.IsZero() {
				swap += " at about " + clock(p.SwapAt, loc)
			}
			says = append(says, swap+".", why(cars[p.Then], name))
		}
	}
	if p.Short {
		says = append(says, "There may not be time for both tonight.")
	}
	for _, o := range p.Cars {
		if o.Car == p.First || o.Car == p.Then || !o.Known {
			continue
		}
		if o.Wait >= Nights {
			says = append(says, name(o.Car)+" is fine for the week.")
		} else if o.Wait > 0 {
			says = append(says, name(o.Car)+" can wait until "+o.Night.Weekday().String()+".")
		}
	}
	return title, strings.Join(says, " ")
}

// why is the reason a car needs charge, in one sentence.
func why(o Outlook, name func(string) string) string {
	at := fmt.Sprintf("%s is at %.0f%%", name(o.Car), o.Level)
	switch {
	case o.Urgent:
		return at + ", too low for the rest of today."
	case o.Wait > 0:
		return at + fmt.Sprintf(", and both cars are due by %s.", o.Night.Weekday())
	}
	tomorrow := o.Night.AddDate(0, 0, 1)
	kind := "is usually a quiet day"
	switch {
	case o.Out && weekend(tomorrow):
		kind = "is often a day out"
	case o.Out:
		kind = "is usually a work day"
	}
	return at + fmt.Sprintf(", and %s %s, which takes up to %.0f%%.", tomorrow.Weekday(), kind, math.Ceil(o.High))
}

// clock is a time as the owner says it, to the nearest quarter hour.
func clock(t time.Time, loc *time.Location) string {
	t = t.In(loc).Round(15 * time.Minute)
	if t.Minute() == 0 {
		return t.Format("3 pm")
	}
	return t.Format("3:04 pm")
}
