// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/liveloc"
)

// TestHubLab is the private backend of android-hub-journey. Only the test
// binary joins a synthetic pairing to the local command. The test sender
// only reads a fake fix from the loopback relay. No messages leave the lab.
func TestHubLab(t *testing.T) {
	code := os.Getenv("JEVONS_HUB_LAB_CODE")
	if code == "" {
		t.Skip("run make android-hub-journey")
	}
	l, err := NewLab(code, false)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^http://127\.0\.0\.1:[0-9]+$`).MatchString(l.locationRelay) {
		t.Fatal("requires a loopback relay")
	}
	s, root := locationServer(t)
	s.config.LocationDevice = "lab"
	if err := s.registry.access(true, func(d *devices) error {
		d.Paired[digest("synthetic-lab")] = Device{ID: "lab", Chat: true}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.sessions["lab"] = l
	s.mu.Unlock()
	l.location = s.location
	relay := liveloc.Relay{Origin: l.locationRelay}
	l.location.stop = func(ctx context.Context, _ string, share liveloc.Share) error {
		return relay.Stop(ctx, share)
	}
	// Only acknowledge the lab submission if a viewer can open a real
	// position, not the initial waiting blob. Never fetch the link's host.
	var viewer atomic.Pointer[liveloc.Share]
	// Who the last submission was for, and what the sender says to the next.
	var sentTo, refusal atomic.Pointer[string]
	// Near-home requests the sender would have acted on: asked whether it
	// would send, and told to.
	var noteChecks, noteSends atomic.Int64
	l.location.sendSignal = func(ctx context.Context, body []byte) ([]byte, error) {
		var req struct {
			Link, Recipient, Template, ID string
			Hash                          string `json:"words_sha256"`
			Check                         bool
		}
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, err
		}
		if req.Template == "near_home" {
			// The near-home note (android-near-home-journey). Counted, never
			// sent: there is no Signal in this binary.
			if req.Recipient != signalWife || !locationID.MatchString(req.ID) || req.Hash != nearHomeHash(nearHomeWordsFor("")) || req.Link != "" {
				return []byte(`{"refused":"malformed"}`), errors.New("exit 1")
			}
			if why := refusal.Load(); why != nil && *why != "" {
				return fmt.Appendf(nil, `{"refused":%q}`, *why), errors.New("exit 1")
			}
			if req.Check {
				noteChecks.Add(1)
				return []byte(`"ready"`), nil
			}
			noteSends.Add(1)
			return []byte(`"sent"`), nil
		}
		sentTo.Store(&req.Recipient)
		if why := refusal.Load(); why != nil && *why != "" {
			return fmt.Appendf(nil, `{"refused":%q}`, *why), errors.New("exit 1")
		}
		_, share, err := liveloc.FromLink(req.Link)
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		for {
			blob, err := relay.Get(ctx, share.ID)
			if err != nil {
				return nil, err
			}
			fix, err := share.Open(blob)
			if err != nil {
				return nil, err
			}
			if fix.Seq > 0 && fix.Lat == -33.8568 && fix.Lon == 151.2153 {
				viewer.Store(&share)
				return []byte(`"sent"`), nil
			}
			select {
			case <-ctx.Done():
				return nil, errors.New("no lab fix")
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	if dir := os.Getenv("JEVONS_HUB_APK_HOME"); dir != "" {
		l.LabAPK(dir)
	}
	var viewerURL string
	if os.Getenv("JEVONS_LAB_SECOND_PAD") == "1" {
		pad, err := NewLab(code, false)
		if err != nil {
			t.Fatal(err)
		}
		pad.labPairing = "lab-ipad"
		pad.location, pad.feed = s.location, l.feed
		s.mu.Lock()
		s.sessions[pad.labPairing] = pad
		s.mu.Unlock()
		l.locationChanged = func() { go s.shareLocation() }
		pad.locationChanged = l.locationChanged
		other := httptest.NewServer(pad)
		defer other.Close()
		defer other.CloseClientConnections()
		viewerURL = other.URL
	}
	// locationServer configures the fake pairing after opening the server.
	// Use the production expiry and relay confirmation watcher in this lab.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.watchers.Go(func() { s.watchLocation(ctx) })
	srv := httptest.NewServer(l)
	defer srv.Close()
	defer srv.CloseClientConnections() // release the pad’s outstanding chat read before shutdown
	fmt.Println("READY", srv.URL)
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		// The original viewer, not merely the phone's "sharing" flag.
		if in.Text() == "viewer" {
			fmt.Printf("%q\n", viewerURL)
			continue
		}
		if in.Text() == "recipient" {
			to := ""
			if last := sentTo.Swap(nil); last != nil {
				to = *last
			}
			fmt.Printf("%q\n", to)
			continue
		}
		if why, ok := strings.CutPrefix(in.Text(), "refuse"); ok {
			why = strings.TrimSpace(why)
			refusal.Store(&why)
			fmt.Println(`"ok"`)
			continue
		}
		if in.Text() == "notes" {
			fmt.Printf("[%d,%d]\n", noteChecks.Load(), noteSends.Load())
			continue
		}
		if in.Text() == "position" {
			var seq uint64
			var at int64
			if share := viewer.Load(); share != nil {
				if blob, err := relay.Get(context.Background(), share.ID); err == nil {
					if fix, err := share.Open(blob); err == nil && fix.Lat == -33.8568 && fix.Lon == 151.2153 {
						seq, at = fix.Seq, fix.At
					}
				}
			}
			fmt.Printf("[%d,%d]\n", seq, at)
			continue
		}
		if spec, ok := strings.CutPrefix(in.Text(), "applet "); ok {
			var c AppletCommand
			if err := json.Unmarshal([]byte(spec), &c); err != nil {
				t.Fatal(err)
			}
			if _, err := s.changeApplet(c); err != nil {
				t.Fatal(err)
			}
			fmt.Println(`"ok"`)
			continue
		}
		op, to, _ := strings.Cut(in.Text(), " ")
		cmd := LocationCommand{Op: op}
		if cmd.Op == "share" {
			cmd.To = cmp.Or(to, "self")
			cmd.Duration = 5 * time.Minute
		}
		status, err := ControlLocation(root, cmd)
		if err != nil && to != "" {
			// A refused recipient is a result the journey checks.
			fmt.Printf("{\"error\":%q}\n", err.Error())
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := json.NewEncoder(os.Stdout).Encode(status); err != nil {
			t.Fatal(err)
		}
	}
	if err := in.Err(); err != nil {
		t.Fatal(err)
	}
}
