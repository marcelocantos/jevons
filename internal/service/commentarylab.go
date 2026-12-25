// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/marcelocantos/jevons/internal/spyderauth"
	"github.com/marcelocantos/jevons/internal/voice"
)

// The commentary lab checks the device half of play-test commentary (the
// voice detector, the bursts, the lease, the mark on screen, the screenshot)
// against a real spyder and a real device, with no credential of the
// service's at all. Only the service holds the Soniox key and the T3 sign-in
// (commentary_keys_test.go keeps it so). Here the recogniser is a stand-in
// that answers each burst with its length, and the notes are written to the
// lab's own directory instead of a thread: what reaches a thread, and how,
// is the service's code and its unit tests.

// CommentaryLabArgs is a commentary check run beside the service, not in it.
type CommentaryLabArgs struct {
	// Home is an empty scratch directory: the notes (notes-N.txt and the
	// screenshot notes-N.jpg) and the lab's place in spyder's stream.
	Home string
	// App is the game's app id; commentary from any other app is not
	// listened to.
	App string
	// Spyder is the spyder daemon's origin; empty is the standard one.
	Spyder string
	// SpyderAuth is the file holding that daemon's local credential; empty
	// is the standard daemon's. A proof daemon with its own data directory
	// keeps its own.
	SpyderAuth string
	// Devices, PauseSeconds and HoldSeconds are CommentaryConfig's.
	Devices                   []string
	PauseSeconds, HoldSeconds int
	// Refuse, when set, is what the lab says to every lease: nobody is
	// listening, for this reason. A check of the device's "not heard".
	Refuse string
}

// RunCommentaryLab listens for one app's commentary until ctx ends.
func RunCommentaryLab(ctx context.Context, args *CommentaryLabArgs) error {
	if args.App == "" || args.Home == "" {
		return errors.New("commentary lab: home and app are required")
	}
	if err := os.MkdirAll(args.Home, 0o700); err != nil {
		return err
	}
	c, err := newCommentatorFor(CommentaryConfig{Spyder: args.Spyder, Threads: map[string]string{args.App: "lab"},
		Devices: args.Devices, PauseSeconds: args.PauseSeconds, HoldSeconds: args.HoldSeconds})
	if err != nil {
		return err
	}
	// The lab's notes go to files, so with no device named it hears any.
	c.anyDevice = true
	c.cursorPath = filepath.Join(args.Home, "commentary.json")
	if args.SpyderAuth != "" {
		c.credential = func() (string, error) { return spyderauth.CredentialAt(args.SpyderAuth) }
	}
	if args.Refuse != "" {
		c.available = func() string { return args.Refuse }
	}
	c.open = func(context.Context, voice.Brief) (voice.Stream, error) {
		return &labRecognizer{done: make(chan struct{})}, nil
	}
	c.reserve = func(int) string { return "" }
	var mu sync.Mutex
	n := 0
	c.post = func(_ context.Context, thread, id, body string, shot []byte) error {
		mu.Lock()
		n++
		k := n
		mu.Unlock()
		base := filepath.Join(args.Home, fmt.Sprintf("notes-%d", k))
		if err := os.WriteFile(base+".txt", []byte("request "+id+"\n\n"+body+"\n"), 0o600); err != nil {
			return err
		}
		if len(shot) > 0 {
			if err := os.WriteFile(base+".jpg", shot, 0o600); err != nil {
				return err
			}
		}
		log.Printf("commentary lab: notes %d (%d bytes of screenshot):\n%s", k, len(shot), body)
		return nil
	}
	c.notify = func(n NoticeChange) {
		log.Printf("commentary lab: notice %s %s/%s [%s] %s: %s", n.Op, n.Source, n.Key, n.Severity, n.Title, n.Body)
	}
	log.Printf("commentary lab: %s, reading %s, notes to %s", args.App, c.spyder, args.Home)
	c.run(ctx)
	return nil
}

// labRecognizer stands in for Soniox: as audio arrives it says how far it
// has listened, as Soniox does, and when the stream ends it answers with
// one note saying how long the stream was.
type labRecognizer struct {
	mu      sync.Mutex
	samples int
	ended   bool
	done    chan struct{}
	once    sync.Once
}

func (l *labRecognizer) WriteAudio(_ context.Context, pcm []byte) error {
	l.mu.Lock()
	l.samples += len(pcm) / 2
	l.mu.Unlock()
	return nil
}

func (l *labRecognizer) Finalize(context.Context) error { return nil }

func (l *labRecognizer) EndAudio(context.Context) error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *labRecognizer) Next(ctx context.Context) (voice.Result, error) {
	l.mu.Lock()
	ended := l.ended
	l.mu.Unlock()
	if ended {
		<-ctx.Done()
		return voice.Result{}, ctx.Err()
	}
	select {
	case <-ctx.Done():
		return voice.Result{}, ctx.Err()
	case <-time.After(500 * time.Millisecond):
		l.mu.Lock()
		heard := float64(l.samples) / voice.SampleRate
		l.mu.Unlock()
		return voice.Result{Heard: heard}, nil
	case <-l.done:
	}
	l.mu.Lock()
	l.ended = true
	ms := float64(l.samples) * 1000 / voice.SampleRate
	l.mu.Unlock()
	text := fmt.Sprintf("(a stream of %.1f s: speech and the short pauses kept in it; the lab does not transcribe)", ms/1000)
	return voice.Result{FinalTokens: []voice.Token{{Text: text, From: 0, To: ms, Timed: true}}, Heard: ms / 1000, Finished: true}, nil
}

func (l *labRecognizer) Close() {}
