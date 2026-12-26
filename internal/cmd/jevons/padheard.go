// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"time"
	"unicode"

	"github.com/marcelocantos/jevons/internal/service"
)

const padHeardUsage = `usage: jevons pad heard [DEVICE] [--keep] [--json]

Prints one drive's record of what "Hey Jevons" heard in car mode: every
stretch of speech, what the recogniser wrote, whether it was taken for the
phrase and how close it came, the microphone and how loud it was; and each
change of the sound's route: how the car's microphone was opened or refused,
and where Jevons's voice went (the call link, or back from it). A pad
records in car mode until one time has recognised words in it, which is the
drive; a time with none leaves its levels and microphone beside the next
(wakedrive.luau).

Reading a drive that is over starts its deletion: the words go an hour after
the first reading. --keep looks without that. They go after a week anyway.

DEVICE is a pairing id, a name or a tailnet node; without one, every pad the
service has heard from. JEVONS_HOME chooses which service answers; the
installed one's is ~/.local/share/jevons-standalone.`

// padHeardCommand is `jevons pad heard`. ask is service.ControlHeard, or a test's.
func padHeardCommand(root string, args []string, out io.Writer, ask func(string, service.HeardCommand) ([]service.HeardDrive, error), now time.Time) error {
	var cmd service.HeardCommand
	asJSON := false
	for _, a := range args {
		switch {
		case a == "--keep":
			cmd.Keep = true
		case a == "--json":
			asJSON = true
		case strings.HasPrefix(a, "-") || cmd.Device != "":
			return errors.New(padHeardUsage)
		default:
			cmd.Device = a
		}
	}
	drives, err := ask(root, cmd)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(out).Encode(drives)
	}
	_, err = io.WriteString(out, heardText(drives, now))
	return err
}

func heardText(drives []service.HeardDrive, now time.Time) string {
	if len(drives) == 0 {
		return "No pad has synced with this service since it started.\n"
	}
	var b strings.Builder
	for _, d := range drives {
		name := d.Name
		if name == "" {
			name = "The pad"
		}
		fmt.Fprintf(&b, "%s (%s): ", name, d.DeviceID)
		switch {
		case !d.Connected:
			b.WriteString("has not synced with this service since it started. Open Jevons on it.\n")
			continue
		case !d.Knows:
			b.WriteString("its version of Jevons keeps no such record.\n")
			continue
		case d.Drive == "":
			b.WriteString("no drive recorded yet; the next time in car mode is.\n")
			continue
		}
		fmt.Fprintf(&b, "drive %s, began %s, ", d.Drive, ago(d.Began, now))
		switch {
		case d.Ended == 0:
			fmt.Fprintf(&b, "not ended; last seen under way %s.\n", ago(d.Seen, now))
		case strings.HasPrefix(d.Why, service.HeardNoWords):
			fmt.Fprintf(&b, "ended %s: %s. The next time in car mode is recorded too.\n", ago(d.Ended, now), d.Why)
		default:
			fmt.Fprintf(&b, "ended %s: %s. Recording is off.\n", ago(d.Ended, now), d.Why)
		}
		if len(d.Stretches)+len(d.Routes) == 0 {
			if d.Forgotten > 0 {
				fmt.Fprintf(&b, "  Its words were deleted %s.\n", ago(d.Forgotten, now))
			} else {
				b.WriteString("  Nothing heard yet.\n")
			}
			continue
		}
		tally := map[string]int{}
		for _, s := range d.Stretches {
			tally[heardResult(s)]++
		}
		fmt.Fprintf(&b, "  %d stretches: %d matched, %d near misses, %d no match, %d not looked at.\n", len(d.Stretches),
			tally["matched"], tally["near miss"], tally["no match"], tally["not looked at"])
		// In the order they happened.
		routes := d.Routes
		until := func(at int64) {
			for len(routes) > 0 && routes[0].At <= at {
				fmt.Fprintf(&b, "\n  %s  %s: %s\n", time.UnixMilli(routes[0].At).Format("15:04:05.000"), routes[0].What, routes[0].Detail)
				routes = routes[1:]
			}
		}
		for _, s := range d.Stretches {
			until(s.At)
			writeStretch(&b, s)
		}
		until(math.MaxInt64)
		if d.Forget > 0 {
			fmt.Fprintf(&b, "  These words are deleted at %s, because they have been read.\n", time.UnixMilli(d.Forget).Format(time.TimeOnly))
		}
	}
	return b.String()
}

func heardResult(s service.HeardStretch) string {
	switch s.Match {
	case "matched":
		return "matched"
	case "near":
		return "near miss"
	case "none":
		return "no match"
	}
	return "not looked at"
}

func writeStretch(b *strings.Builder, s service.HeardStretch) {
	fmt.Fprintf(b, "\n  %s  %.1f s  %s", time.UnixMilli(s.At).Format("15:04:05.000"), float64(s.Ms)/1000, heardResult(s))
	// What was looked at, or else the last thing the recogniser wrote.
	words := s.Readings
	if words == "" {
		words = s.Written
	}
	if words == "" && s.Partials != "" {
		lines := strings.Split(s.Partials, "\n")
		_, last, _ := strings.Cut(lines[len(lines)-1], " ")
		words = strings.ReplaceAll(last, "|", "\n")
	}
	close, score := closest(words)
	switch s.Match {
	case "matched":
		fmt.Fprintf(b, " (%s: %q)", s.Matched, s.Said)
	case "near":
		fmt.Fprintf(b, " (%q, score %.2f)", s.Said, score)
	case "none":
		if s.Busy {
			b.WriteString(": Jevons was listening or speaking, so only “Jevons, mic off” counted")
		} else {
			fmt.Fprintf(b, ": closest to “Hey Jevons” was %q, score %.2f", close, score)
		}
	default:
		why := s.Trouble
		if why == "" {
			why = s.Ended
		}
		fmt.Fprintf(b, ": %s", why)
	}
	b.WriteString("\n")
	for i, reading := range strings.Split(words, "\n") {
		if strings.TrimSpace(reading) != "" {
			fmt.Fprintf(b, "    reading %d: %q\n", i+1, reading)
		}
	}
	if s.Written != "" && s.Written != words {
		fmt.Fprintf(b, "    recogniser's last words: %q\n", strings.ReplaceAll(s.Written, "\n", " | "))
	}
	if s.Partials != "" {
		b.WriteString("    on the way:\n")
		for line := range strings.SplitSeq(s.Partials, "\n") {
			ms, said, _ := strings.Cut(line, " ")
			fmt.Fprintf(b, "      +%s ms %q\n", ms, said)
		}
	}
	switch {
	case s.Near == "asked":
		fmt.Fprintf(b, "    second hearing through the Mac: %s\n", s.Checked)
	case s.Near != "":
		fmt.Fprintf(b, "    second hearing through the Mac: skipped, %s\n", s.Near)
	case s.Match == "matched" && s.Checked != "":
		fmt.Fprintf(b, "    %s\n", s.Checked)
	case s.Match == "none":
		b.WriteString("    second hearing through the Mac: skipped, not close enough to be a near miss\n")
	}
	fmt.Fprintf(b, "    mic: %s; ended: %s; words came %d ms after\n", s.Mic, s.Ended, s.AnswerMs)
	fmt.Fprintf(b, "    level %s, peak %s; room %s before, %s after; %+.0f dB over the room\n",
		decibels(s.Level), decibels(s.Peak), decibels(s.Room), decibels(s.RoomEnd), over(s.Level, s.Room))
}

// decibels is a level (root mean square of 16-bit samples) against full scale.
func decibels(level int64) string {
	return fmt.Sprintf("%.0f dBFS", over(max(level, 1), 32768))
}

func over(level, room int64) float64 {
	return 20 * math.Log10(float64(max(level, 1))/float64(max(room, 1)))
}

// closest is the part of what was written, of one to three words, that is
// most like "Hey Jevons", and how like it is: 1 the same letters, 0 none. It
// is for a person to judge a miss by; the pad decides by its own patterns.
func closest(readings string) (string, float64) {
	const phrase = "heyjevons"
	best, score := "", 0.0
	for reading := range strings.SplitSeq(readings, "\n") {
		words := strings.FieldsFunc(strings.ToLower(reading), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '\'' })
		for i := range words {
			for n := 1; n <= 3 && i+n <= len(words); n++ {
				said := strings.ReplaceAll(strings.Join(words[i:i+n], ""), "'", "")
				if v := 1 - float64(edits(said, phrase))/float64(max(len([]rune(said)), len(phrase))); v > score {
					best, score = strings.Join(words[i:i+n], " "), v
				}
			}
		}
	}
	return best, score
}

// edits is how many letters are added, dropped or changed between a and b.
func edits(a, b string) int {
	x, y := []rune(a), []rune(b)
	row := make([]int, len(y)+1)
	for j := range row {
		row[j] = j
	}
	for i := range x {
		corner := row[0]
		row[0] = i + 1
		for j := range y {
			change := corner
			if x[i] != y[j] {
				change++
			}
			corner = row[j+1]
			row[j+1] = min(change, row[j]+1, row[j+1]+1)
		}
	}
	return row[len(y)]
}
