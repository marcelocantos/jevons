// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/marcelocantos/jevons/internal/service"
)

const padViewUsage = `usage: jevons pad view [DEVICE] [--json]

Prints what a pad shows now, in words: the sheet in front, its bar, the
sections with their headers, every text, button, toggle and field that is
not covered, the topic chosen, and the conversation as a summary (how many
messages are drawn, the newest few, whether its end is in view). The pad
writes this itself from the tree it draws (onscreen.luau) when it changes,
at most once in 5 seconds, so it can lag a screen that keeps changing by
that much. The age printed says how old it is. "Kept" is where the owner
is as the pad keeps it, to put back after an update or a restart
(viewstate.luau): the Settings page, a sheet, the cursor, and scroll, the
message at the top of the transcript (or "at the end").

DEVICE is a pairing id, a name or a tailnet node; without one, the pad the
owner used most recently. --json prints the service's answer as it is.
Exits 1 when the pad has nothing to show yet.

JEVONS_HOME chooses which service answers; the installed one's is
~/.local/share/jevons-standalone.`

// padViewCommand is `jevons pad view`. ask is service.ControlPadView, or a test's.
func padViewCommand(root string, args []string, out io.Writer, ask func(string, service.PadViewCommand) (service.PadView, error), now time.Time) error {
	usage := errors.New(padViewUsage)
	fs := flag.NewFlagSet("pad view", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "print the service's answer as JSON")
	var positional []string
	rest := args
	for {
		if err := fs.Parse(rest); err != nil {
			return usage
		}
		if fs.NArg() == 0 {
			break
		}
		positional = append(positional, fs.Arg(0))
		rest = fs.Args()[1:]
	}
	if len(positional) > 1 {
		return usage
	}
	var device string
	if len(positional) == 1 {
		device = positional[0]
	}
	v, err := ask(root, service.PadViewCommand{Device: device})
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(out).Encode(v)
	}
	text, err := padViewText(v, now)
	if _, werr := io.WriteString(out, text); werr != nil {
		return werr
	}
	return err
}

// The pad's tree (onscreen.luau): each entry is one of these shapes.
type viewEntry struct {
	T      string      `json:"t"`
	B      string      `json:"b"`
	Say    string      `json:"say"`
	Lines  int         `json:"lines"`
	ID     string      `json:"id"`
	Off    bool        `json:"off"`
	On     bool        `json:"on"`
	Toggle *string     `json:"toggle"`
	V      bool        `json:"v"`
	Field  *string     `json:"field"`
	Filled int         `json:"filled"`
	Busy   string      `json:"busy"`
	Menu   string      `json:"menu"`
	H      *string     `json:"h"`
	Nav    *string     `json:"nav"`
	Bar    []viewEntry `json:"bar"`
	C      []viewEntry `json:"c"`
	// The transcript's summary.
	Transcript *int `json:"transcript"`
	Total      int  `json:"total"`
	AtEnd      *bool
	Topic      string `json:"topic"`
	Newest     []struct {
		ID, From, T string
	} `json:"newest"`
}

func (e *viewEntry) UnmarshalJSON(b []byte) error {
	type plain viewEntry
	var p struct {
		plain
		AtEnd *bool `json:"at_end"`
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*e = viewEntry(p.plain)
	e.AtEnd = p.AtEnd
	return nil
}

type viewBody struct {
	V        int      `json:"v"`
	Sheet    string   `json:"sheet"`
	Platform string   `json:"platform"`
	Settings []string `json:"settings"`
	Car      bool     `json:"car"`
	Cut      bool     `json:"cut"`
	Problem  string   `json:"problem"`
	Topic    *struct{ ID, Name string }
	C        []viewEntry `json:"c"`
}

// padViewText is what a person or an agent reads.
func padViewText(v service.PadView, now time.Time) (string, error) {
	var b strings.Builder
	name := v.Name
	if name == "" {
		name = "The pad"
	}
	fmt.Fprintf(&b, "%s (%s)", name, v.DeviceID)
	if !v.Connected {
		b.WriteString(": has not synced with this service since it started, so there is nothing to show yet. Open Jevons on it.\n")
		return b.String(), exitError{code: 1, msg: "no view from " + name}
	}
	if v.FrontAt > 0 {
		state := "in the background"
		if v.Front {
			state = "in front"
		}
		fmt.Fprintf(&b, ": Jevons %s since %s", state, ago(v.FrontAt, now))
	}
	b.WriteString("\n")
	if v.Screen == nil {
		b.WriteString("No view written yet: its bundle may predate the view, or it has not drawn since it loaded.\n")
		return b.String(), exitError{code: 1, msg: "no view from " + name}
	}
	fmt.Fprintf(&b, "View written %s by bundle %s", ago(v.Screen.At, now), short(v.Screen.Bundle))
	if v.Served != "" && v.Served != v.Screen.Bundle {
		fmt.Fprintf(&b, " (served now: %s)", short(v.Served))
	}
	b.WriteString("\n")
	var body viewBody
	if err := json.Unmarshal(v.Screen.Body, &body); err != nil || body.Problem != "" || body.V != 1 {
		if body.Problem == "" {
			body.Problem = fmt.Sprintf("a view this command cannot read (version %d); use --json", body.V)
		}
		fmt.Fprintf(&b, "%s\n", body.Problem)
		return b.String(), exitError{code: 1, msg: body.Problem}
	}
	where := []string{"sheet " + orNone(body.Sheet)}
	if len(body.Settings) > 0 {
		where = append(where, strings.Join(body.Settings, " › "))
	}
	if body.Topic != nil && body.Topic.ID != "" {
		where = append(where, fmt.Sprintf("topic %q (%s)", body.Topic.Name, body.Topic.ID))
	}
	if body.Car {
		where = append(where, "car mode")
	}
	fmt.Fprintf(&b, "Showing: %s\n", strings.Join(where, " · "))
	writeEntries(&b, body.C, 0)
	if body.Cut {
		b.WriteString("(cut short: the pad kept only the first 500 entries)\n")
	}
	if len(v.Kept) > 0 {
		names := make([]string, 0, len(v.Kept))
		for name := range v.Kept {
			names = append(names, name)
		}
		sort.Strings(names)
		parts := make([]string, 0, len(names))
		for _, name := range names {
			parts = append(parts, name+"="+keptWords(name, v.Kept[name]))
		}
		fmt.Fprintf(&b, "Kept to put back after an update: %s\n", strings.Join(parts, ", "))
	}
	return b.String(), nil
}

// keptWords is a kept fact as the owner would say it. The transcript's place
// ("scroll", chat.luau's kept_place) is the message at the top of the view
// and how far down it the view starts, or "" at the end.
func keptWords(name, value string) string {
	if name == "scroll" {
		var at struct {
			Message string  `json:"message"`
			Offset  float64 `json:"offset"`
			Line    bool    `json:"line"`
		}
		switch {
		case value == "":
			return "at the end"
		case json.Unmarshal([]byte(value), &at) != nil || at.Message == "":
			return value
		}
		where := "message " + at.Message
		if at.Line {
			where = "the topic line above " + where
		}
		switch {
		case at.Offset < 0:
			return fmt.Sprintf("%s, %g pt down it", where, -at.Offset)
		case at.Offset > 0:
			return fmt.Sprintf("%s, %g pt below the top", where, at.Offset)
		}
		return where + ", at the top"
	}
	if value == "" {
		return "(none)"
	}
	return value
}

func writeEntries(b *strings.Builder, list []viewEntry, depth int) {
	pad := strings.Repeat("  ", depth)
	for _, e := range list {
		switch {
		case e.Nav != nil:
			title := *e.Nav
			if title == "" {
				title = "(untitled)"
			}
			fmt.Fprintf(b, "%s== %s ==\n", pad, title)
			if len(e.Bar) > 0 {
				fmt.Fprintf(b, "%s  bar: %s\n", pad, inline(e.Bar))
			}
			writeEntries(b, e.C, depth+1)
		case e.H != nil:
			if *e.H != "" {
				fmt.Fprintf(b, "%s%s:\n", pad, *e.H)
				writeEntries(b, e.C, depth+1)
			} else {
				writeEntries(b, e.C, depth)
			}
		case e.Transcript != nil:
			fmt.Fprintf(b, "%sConversation: %d messages drawn", pad, *e.Transcript)
			if e.Total > 0 && e.Total != *e.Transcript {
				fmt.Fprintf(b, " of %d held", e.Total)
			}
			if e.AtEnd != nil {
				if *e.AtEnd {
					b.WriteString(", scrolled to the end")
				} else {
					b.WriteString(", scrolled up from the end")
				}
			}
			if e.Topic != "" {
				fmt.Fprintf(b, ", newest under topic %q", e.Topic)
			}
			b.WriteString("\n")
			for _, m := range e.Newest {
				fmt.Fprintf(b, "%s  %s %s: %s\n", pad, orNone(m.From), m.ID, m.T)
			}
		default:
			fmt.Fprintf(b, "%s%s\n", pad, one(e))
		}
	}
}

// one is a leaf entry in words.
func one(e viewEntry) string {
	switch {
	case e.B != "":
		s := "[" + e.B + "]"
		if e.Off {
			s += " (disabled)"
		}
		if e.On {
			s += " (selected)"
		}
		if e.Say != "" {
			s += fmt.Sprintf(" (announced as %q)", e.Say)
		}
		return s
	case e.Toggle != nil:
		state := "off"
		if e.V {
			state = "on"
		}
		s := fmt.Sprintf("%s: %s (toggle)", *e.Toggle, state)
		if e.Off {
			s += " (disabled)"
		}
		return s
	case e.Field != nil:
		if e.Filled > 0 {
			return fmt.Sprintf("field %q: %d characters typed", *e.Field, e.Filled)
		}
		return fmt.Sprintf("field %q: empty", *e.Field)
	case e.Busy != "":
		return "… " + e.Busy
	case e.Menu != "":
		return "[" + e.Menu + " ▾] (menu)"
	}
	if e.Lines > 0 {
		unit := "lines"
		if e.Lines == 1 {
			unit = "line"
		}
		return e.T + fmt.Sprintf(" (drawn in at most %d %s)", e.Lines, unit)
	}
	return e.T
}

func inline(list []viewEntry) string {
	parts := make([]string, 0, len(list))
	for _, e := range list {
		parts = append(parts, one(e))
	}
	return strings.Join(parts, " · ")
}

func ago(ms int64, now time.Time) string {
	at := time.UnixMilli(ms)
	d := now.Sub(at).Round(time.Second)
	switch {
	case d < 0:
		return at.Format(time.TimeOnly) + " (the pad's clock is ahead)"
	case d < time.Minute:
		return fmt.Sprintf("%s (%ds ago)", at.Format(time.TimeOnly), int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%s (%dm ago)", at.Format(time.TimeOnly), int(d.Minutes()))
	default:
		return fmt.Sprintf("%s (%s ago)", at.Format(time.DateTime), d.Truncate(time.Minute))
	}
}

func short(hash string) string {
	if hash == "" {
		return "(unnamed)"
	}
	if len(hash) > 12 {
		return hash[:12]
	}
	return hash
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}
