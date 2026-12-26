// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package chargeplan

import (
	"strconv"
	"time"
)

// Value is one recorded telemetry value of a car (car_reading).
type Value struct {
	Field, Value string
	At           time.Time
}

// Fields are the ones Readings uses: all the planner needs to be given.
// The car itself says whether it is at home, so no place is read.
var Fields = []string{"Soc", "DetailedChargeState", "LocatedAtHome"}

// Readings turns one car's values, in time order, into its readings, the
// first being when its charge is first known.
func Readings(values []Value) []Reading {
	var out []Reading
	var now Reading
	charge := false
	for _, v := range values {
		switch v.Field {
		case "Soc":
			level, err := strconv.ParseFloat(v.Value, 64)
			if err != nil || level < 0 || level > 100 {
				continue // the car has none to give
			}
			now.Level, charge = level, true
		case "DetailedChargeState":
			now.State = StateOf(v.Value)
		case "LocatedAtHome":
			now.Where = Nowhere
			if home, err := strconv.ParseBool(v.Value); err == nil {
				now.Where = Away
				if home {
					now.Where = Home
				}
			}
		default:
			continue
		}
		now.At = v.At
		if !charge {
			continue
		}
		if n := len(out); n > 0 && out[n-1].At.Equal(now.At) {
			out[n-1] = now // one record, several fields
		} else {
			out = append(out, now)
		}
	}
	return out
}
