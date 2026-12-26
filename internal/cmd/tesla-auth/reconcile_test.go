// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The config goes again to a car that is online, paired and has not taken it,
// and to no other (🎯T1492: Tesla held it and one car never took it).
func TestReconcileSendsOnlyToACarThatLacksTheConfig(t *testing.T) {
	const fields = `{"Soc":{"interval_seconds":300},"LocatedAtHome":{"interval_seconds":60}}`
	cars := map[string]struct {
		state, config string
		synced        bool
	}{
		"AAAA0000000000001": {"online", fields, true},                           // has it
		"BBBB0000000000002": {"online", fields, false},                          // held, not taken
		"CCCC0000000000003": {"online", `{"Soc":{"interval_seconds":1}}`, true}, // an older config
		"DDDD0000000000004": {"asleep", fields, false},                          // cannot take it now
		"EEEE0000000000005": {"online", fields, false},                          // not paired
	}
	tesla := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/1/vehicles/fleet_status":
			fmt.Fprint(w, `{"response":{"key_paired_vins":["AAAA0000000000001","BBBB0000000000002","CCCC0000000000003","DDDD0000000000004"]}}`)
		case r.URL.Path == "/api/1/vehicles":
			var list []string
			for vin, c := range cars {
				list = append(list, fmt.Sprintf(`{"vin":%q,"state":%q}`, vin, c.state))
			}
			fmt.Fprintf(w, `{"response":[%s]}`, strings.Join(list, ","))
		default:
			c := cars[strings.Split(r.URL.Path, "/")[4]]
			fmt.Fprintf(w, `{"response":{"synced":%t,"config":{"hostname":"issuepipe.fly.dev","fields":%s}}}`, c.synced, c.config)
		}
	}))
	defer tesla.Close()
	h := testHelper(t)
	h.audience, h.access, h.accessAt = tesla.URL, "token", time.Now()
	h.vins = []string{"AAAA0000000000001", "BBBB0000000000002", "CCCC0000000000003", "DDDD0000000000004", "EEEE0000000000005"}
	h.issuepipe = t.TempDir()
	if err := os.MkdirAll(filepath.Join(h.issuepipe, "deploy"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.issuepipe, "deploy/fleet-telemetry-config.json"), []byte(`{"config":{"fields":`+fields+`}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var sent []string
	reports, err := h.reconcile(func(vins []string) error { sent = vins; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"BBBB0000000000002", "CCCC0000000000003"}; !slices.Equal(sent, want) {
		t.Errorf("sent to %v, want %v", sent, want)
	}
	var got []string
	for _, r := range reports {
		got = append(got, fmt.Sprintf("%t/%t", r.Current, r.Sent))
		if strings.Contains(r.Car+r.Why, "000000000000") {
			t.Errorf("a report holds a VIN: %+v", r)
		}
	}
	if want := []string{"true/false", "false/true", "false/true", "false/false", "false/false"}; !slices.Equal(got, want) {
		t.Errorf("current/sent = %v, want %v", got, want)
	}
}
