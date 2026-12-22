// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"
)

func TestParseApplet(t *testing.T) {
	c, err := parseApplet([]string{"start", "beeper", "--show", "--device", "Fold", "interval=90", "label=tea", "beeping=false"}, nil)
	if err != nil || c.Op != "start" || !c.Show || c.Device == nil || *c.Device != "Fold" ||
		string(c.State["interval"]) != "90" || string(c.State["label"]) != `"tea"` || string(c.State["beeping"]) != "false" {
		t.Fatalf("%+v %v", c, err)
	}
	c, err = parseApplet([]string{"put", "beeper", "--title", "Beeper", "--file", "-"}, strings.NewReader("return {}"))
	if err != nil || c.Source != "return {}" || c.Title != "Beeper" {
		t.Fatalf("%+v %v", c, err)
	}
	c, err = parseApplet([]string{"poke", "beeper", "test"}, nil)
	if err != nil || len(c.Keys) != 1 {
		t.Fatalf("%+v %v", c, err)
	}
	for _, bad := range [][]string{{}, {"list", "x"}, {"start"}, {"set", "beeper"}, {"poke", "beeper"}, {"stop", "beeper", "x=1"}, {"put", "beeper", "--title", "B"}, {"set", "beeper", "novalue"}} {
		if _, err := parseApplet(bad, nil); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
