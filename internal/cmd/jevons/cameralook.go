// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/marcelocantos/jevons/internal/service"
)

// cameraEnded is why a watch ended, as an agent reads it.
func cameraEnded(by string) string {
	switch by {
	case "owner":
		return "the owner stopped it"
	case "closed":
		return "the owner closed it"
	case "idle":
		return "the picture did not change for ten minutes"
	case "background":
		return "Jevons was no longer in front on the pad"
	case "camera":
		return "the camera stopped"
	case "restart":
		return "Jevons restarted on the pad"
	case "agent":
		return "an agent's request stopped it"
	case "covered":
		return "the camera watch was covered on the pad"
	}
	return "it ended"
}

// cameraLookText is a camera watch in words: how it stands, the picture kept
// and the text the pad read on it. Short on purpose: an agent may ask often.
func cameraLookText(v service.CameraLook, now time.Time) string {
	var b strings.Builder
	start := `The owner opens the sheet from the conversation ("Watch a screen" in the attach row or [[watch/on]]) and taps Start watching.`
	switch {
	case !v.Connected:
		return v.Name + ": has not synced with the service since it started, so nothing is known of its camera watch."
	case v.Quiet:
		return v.Name + ": the pad has gone quiet. " + start
	case v.Session == "":
		return v.Name + ": no camera watch yet. " + start
	case v.Watching:
		fmt.Fprintf(&b, "%s: watching since %s", v.Name, clockTime(v.StartedAt))
		if v.Zoom > 1.04 {
			fmt.Fprintf(&b, ", zoom %.1fx", v.Zoom)
		}
		fmt.Fprintf(&b, ". Change %d. Session %s.", v.Changes, v.Session)
	default:
		fmt.Fprintf(&b, "%s: not watching (%s, %s). %s", v.Name, cameraEnded(v.EndedBy), clockTime(v.EndedAt), start)
		return b.String()
	}
	f := v.Frame
	if f == nil {
		if v.Watching {
			b.WriteString(" No picture has been kept yet: ask again in a moment.")
		}
		return b.String()
	}
	fmt.Fprintf(&b, "\nLatest picture %s: %s old, %dx%d, %d KB, %d%% of it differed from the one before.", f.ID, age(f.AgeSeconds), f.Width, f.Height, (f.Bytes+512)/1024, int(f.Score*100+0.5))
	switch {
	case !f.TextRead:
		b.WriteString("\nThe pad could not read text on it: ask for image.")
	case strings.TrimSpace(f.Text) == "":
		b.WriteString("\nNo text was read on it.")
	default:
		b.WriteString("\nText read on it:\n")
		b.WriteString(f.Text)
	}
	return b.String()
}

func clockTime(ms int64) string {
	if ms <= 0 {
		return "an unknown time"
	}
	return time.UnixMilli(ms).Format("15:04:05")
}

func age(seconds int64) string {
	if seconds < 120 {
		return fmt.Sprintf("%d s", seconds)
	}
	return fmt.Sprintf("%d min", seconds/60)
}
