// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"reflect"
	"testing"
)

func TestSplitCards(t *testing.T) {
	for _, c := range []struct {
		name, text, want string
		live             bool
		ids              []string
	}{
		{"no marker", "Hello [card x] there\n", "Hello [card x] there\n", false, nil},
		{"last line", "Sign in.\n\n[card drive-backup]\n", "Sign in.", false, []string{"drive-backup"}},
		{"several", "Two things.\n[card a] [card b]\n[card a]", "Two things.", false, []string{"a", "b"}},
		{"first line", "[card a]\nSign in.", "Sign in.", false, []string{"a"}},
		{"amendment", "JEVONS-AMEND m1\n[card a]\nSign in.", "JEVONS-AMEND m1\nSign in.", false, []string{"a"}},
		{"arriving", "Sign in.\n[card dri", "Sign in.", true, nil},
		{"arriving whole", "Sign in.\n[card a]", "Sign in.", true, []string{"a"}},
		{"settled half", "Sign in.\n[card dri", "Sign in.\n[card dri", false, nil},
		{"marker alone", "[card a]", "", false, []string{"a"}},
		{"a link", "See:\n[", "See:\n[", true, nil},
	} {
		got, ids := splitCards(c.text, c.live)
		if got != c.want || !reflect.DeepEqual(ids, c.ids) {
			t.Errorf("%s: %q %v, want %q %v", c.name, got, ids, c.want, c.ids)
		}
	}
}
