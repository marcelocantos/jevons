// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/marcelocantos/jevons/internal/voice"
)

// timedStream notes when each write comes, and which frame it was. A first
// write of frame stallAt takes stall.
type timedStream struct {
	voice.Stream
	at      []time.Duration
	frames  []byte
	start   time.Time
	stallAt int
	stall   time.Duration
}

func (s *timedStream) WriteAudio(_ context.Context, p []byte) error {
	s.at = append(s.at, time.Since(s.start))
	s.frames = append(s.frames, p[0])
	if int(p[0]) == s.stallAt {
		// The bubble's clock (testing/synctest): this moves fake time and
		// waits for nothing, so it is banked in scripts/test_clocks.json.
		time.Sleep(s.stall)
	}
	return nil
}
func (s *timedStream) EndAudio(context.Context) error { return nil }

// Audio that arrives all at once still goes near real time, in order: a frame
// every 90 ms; a waited listen's start five times as fast; and after a slow
// write the writer catches up on at most latePace of it, by closestPace a
// frame and never in a burst, which the provider refuses as audio sent too
// quickly.
func TestPacedWriterSpacing(t *testing.T) {
	const ms = time.Millisecond
	every := func(n int, from, step time.Duration) (at []time.Duration) {
		for i := range n {
			at = append(at, from+time.Duration(i)*step)
		}
		return at
	}
	for name, c := range map[string]struct {
		waited bool
		frames int
		stall  time.Duration // of the second frame's write
		want   []time.Duration
	}{
		"delayed batch": {frames: 35, want: every(35, 0, 90*ms)},
		"waited start": {waited: true, frames: quickFrames + 3,
			want: append(every(quickFrames, 0, quickPace), every(3, quickFrames*quickPace, 90*ms)...)},
		// Frame 1 goes at 90 ms and its write ends 2 s later, at 2090 ms.
		// Frame 2 follows by closestPace, not at once, and so do the rest,
		// 15 ms sooner each than their clock (1680 ms and every 90 ms after:
		// latePace behind). The 33rd of them is the last behind it, and from
		// 4650 ms the frames are on the clock again.
		"slow write": {frames: 40, stall: 2 * time.Second,
			want: slices.Concat([]time.Duration{0, 90 * ms}, every(33, 2165*ms, 75*ms), every(5, 4650*ms, 90*ms))},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := &timedStream{start: time.Now(), stallAt: -1}
				if c.stall > 0 {
					s.stallAt, s.stall = 1, c.stall
				}
				audio := make(chan []byte, c.frames+1)
				var frames []byte
				for i := range c.frames {
					p := make([]byte, frameBytes)
					p[0] = byte(i)
					frames = append(frames, byte(i))
					audio <- p
				}
				audio <- nil
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				writePaced(ctx, cancel, s, audio, c.waited)
				if !slices.Equal(s.frames, frames) {
					t.Errorf("frames written: %v", s.frames)
				}
				if !slices.Equal(s.at, c.want) {
					t.Errorf("written at %v\nwant %v", s.at, c.want)
				}
			})
		})
	}
}
