// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package liveloc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"time"
)

// Point is one position of a recorded track: where, how accurate, and how
// many seconds after the previous point it was taken. Every is what the
// blob says of when the next is due (LocationRate.every on the phone); a
// track without it says 15 seconds.
type Point struct {
	Lat      float64 `json:"lat"`
	Lon      float64 `json:"lon"`
	Accuracy float64 `json:"acc"`
	After    float64 `json:"after"`
	Every    int     `json:"every,omitempty"`
}

// LoadTrack reads a recorded track: a JSON array of points.
func LoadTrack(path string) ([]Point, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var track []Point
	if err := json.Unmarshal(data, &track); err != nil {
		return nil, err
	}
	if len(track) == 0 {
		return nil, errors.New("the track has no points")
	}
	for i, p := range track {
		if math.Abs(p.Lat) > 85 || math.Abs(p.Lon) > 180 || p.Accuracy < 0 || p.After < 0 || p.Every < 0 || p.Every > 3600 {
			return nil, fmt.Errorf("point %d is not a position", i)
		}
	}
	return track, nil
}

func round(v float64, places int) float64 {
	scale := math.Pow10(places)
	return math.Round(v*scale) / scale
}

// Fix is the message for a position taken at a time. Coordinates keep six
// decimal places (a tenth of a metre), which is finer than any phone's fix.
func Fix(seq uint64, lat, lon, accuracy float64, at, until time.Time, every int) Message {
	return Message{Seq: seq, State: "live", Lat: round(lat, 6), Lon: round(lon, 6), Accuracy: math.Max(1, round(accuracy, 0)),
		At: at.UnixMilli(), Until: until.UnixMilli(), Every: every}
}

// Replay stands in for the phone, for a lab or a demonstration: it starts
// a share on the host, publishes a recorded track through it as the phone
// would (again from the start, if loop, until the share's time is up), and
// stops when the time is up, the context ends or the host says the share
// is gone. started is called with the link once the share is up. speed
// divides the waits between points.
func Replay(ctx context.Context, relay Relay, createKey string, track []Point, length time.Duration, speed float64, loop bool, started func(link string)) (result error) {
	share, err := New()
	if err != nil {
		return err
	}
	until := time.Now().Add(length)
	wait, err := share.Seal(Message{State: "wait", Until: until.UnixMilli()})
	if err != nil {
		return err
	}
	if err := relay.Start(ctx, share, createKey, until, wait); err != nil {
		return err
	}
	// Report a failed stop even on Ctrl-C. Otherwise the CLI treats
	// cancellation as success while the link may still open.
	defer func() {
		stop, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := relay.Stop(stop, share); err != nil && time.Now().Before(until) {
			if errors.Is(result, context.Canceled) {
				result = nil
			}
			result = errors.Join(result, fmt.Errorf("stop unconfirmed, the link may work until %s: %w", until.Format(time.RFC3339), err))
		}
	}()
	if started != nil {
		started(share.Link(relay.Origin))
	}
	var seq uint64
	for i := 0; ; i++ {
		if i == len(track) {
			if !loop {
				break
			}
			i = 0
		}
		p := track[i]
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(p.After / speed * float64(time.Second))):
		}
		if !time.Now().Before(until) {
			return nil
		}
		seq++
		every := p.Every
		if every == 0 {
			every = 15
		}
		fix := Fix(seq, p.Lat, p.Lon, p.Accuracy, time.Now(), until, every)
		blob, err := share.Seal(fix)
		if err != nil {
			return err
		}
		if err := relay.Put(ctx, share, blob); err != nil {
			return err
		}
	}
	// The track is done and the share has time left: the last position
	// stays up, growing stale, until the time is up or the context ends.
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Until(until)):
		return nil
	}
}
