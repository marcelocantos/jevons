// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package chargeplan

import (
	"slices"
	"testing"
)

func TestReadingsFromRecordedValues(t *testing.T) {
	a, b, c := at(0, 8, 0), at(0, 9, 0), at(0, 10, 0)
	got := Readings([]Value{
		{"LocatedAtHome", "true", a.Add(-1)}, {"Soc", "50.5", a}, {"DetailedChargeState", "DetailedChargeStateDisconnected", a},
		{"Location", "-1,2", b}, {"LocatedAtHome", "false", b},
		{"Soc", "", c}, {"LocatedAtHome", "", c}, // invalid: not known
	})
	want := []Reading{{a, 50.5, Unplugged, Home}, {b, 50.5, Unplugged, Away}, {c, 50.5, Unplugged, Nowhere}}
	if !slices.Equal(got, want) {
		t.Fatalf("%+v", got)
	}
}
