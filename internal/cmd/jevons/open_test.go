// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/service"
)

func TestOpenCommand(t *testing.T) {
	const page = "https://vellum.example.ts.net/view?path=a.md"
	// The service's answers, in order, to the open and then to each status.
	run := func(answers []service.OpenStatus, args ...string) (string, []service.OpenCommand, error) {
		var out bytes.Buffer
		var asked []service.OpenCommand
		slept := 0
		err := openCommand("/home", args, &out, func(root string, c service.OpenCommand) (service.OpenStatus, error) {
			asked = append(asked, c)
			if len(answers) == 0 {
				return service.OpenStatus{}, errors.New("asked too often")
			}
			a := answers[0]
			if len(answers) > 1 {
				answers = answers[1:]
			}
			return a, nil
		}, func(time.Duration) {
			if slept++; slept > 5 {
				t.Fatal("waited too long")
			}
		})
		return out.String(), asked, err
	}
	asking := service.OpenStatus{ID: "r1", Name: "Fold", Host: "vellum.example.ts.net", State: "requested"}
	opened := asking
	opened.State = "opened"

	// The default waits for the pad, polling the request by its id.
	out, asked, err := run([]service.OpenStatus{asking, asking, opened}, page)
	if err != nil || !strings.Contains(out, "Opened vellum.example.ts.net on Fold.") {
		t.Fatalf("%q %v", out, err)
	}
	if len(asked) != 3 || asked[0] != (service.OpenCommand{Op: "open", URL: page}) || asked[1] != (service.OpenCommand{Op: "status", ID: "r1"}) {
		t.Fatalf("%+v", asked)
	}

	// Flags go either side of the address; --no-wait does not poll.
	out, asked, err = run([]service.OpenStatus{asking}, "--device", "Fold", page, "--no-wait")
	if err != nil || len(asked) != 1 || asked[0].Device != "Fold" || !strings.Contains(out, "waiting") || !strings.Contains(out, "r1") {
		t.Fatalf("%q %+v %v", out, asked, err)
	}

	// A refusal is exit 3 with the reason, a lapse is exit 4, and neither writes standard output.
	refused := asking
	refused.State, refused.Reason = "refused", "nothing on this device opened it"
	for _, tc := range []struct {
		r    service.OpenStatus
		code int
		say  string
	}{
		{refused, exitRefused, "refused to open vellum.example.ts.net: nothing on this device opened it"},
		{service.OpenStatus{ID: "r1", Host: "vellum.example.ts.net", State: "lapsed", Reason: "No pad took the request in two minutes."}, exitLapsed, "No pad took the request"},
	} {
		out, _, err := run([]service.OpenStatus{asking, tc.r}, page)
		var coded exitError
		if !errors.As(err, &coded) || coded.code != tc.code || !strings.Contains(coded.msg, tc.say) || out != "" {
			t.Fatalf("%q %v", out, err)
		}
	}

	// status asks about a request.
	out, asked, err = run([]service.OpenStatus{opened}, "status", "r1", "--json")
	if err != nil || len(asked) != 1 || asked[0] != (service.OpenCommand{Op: "status", ID: "r1"}) || !strings.Contains(out, `"state":"opened"`) || strings.Contains(out, "http") {
		t.Fatalf("%q %+v %v", out, asked, err)
	}

	// Anything else is the usage.
	for _, args := range [][]string{{}, {"status"}, {page, "another"}, {"--bogus", page}, {"status", "r1", "--no-wait"}} {
		if _, asked, err := run(nil, args...); err == nil || !strings.Contains(err.Error(), "usage: jevons open") || len(asked) != 0 {
			t.Fatalf("%v: %v %v", args, err, asked)
		}
	}
	// A service that refuses the address says why.
	var out2 bytes.Buffer
	err = openCommand("/home", []string{"http://x.example.com/"}, &out2, func(string, service.OpenCommand) (service.OpenStatus, error) {
		return service.OpenStatus{}, errors.New("only https addresses open")
	}, func(time.Duration) {})
	if err == nil || !strings.Contains(err.Error(), "only https") {
		t.Fatal(err)
	}
}
