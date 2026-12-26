// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/marcelocantos/jevons/internal/spyderauth"
)

// Reviews on the pads (docs/design/review-mode.md). Spyder walks a reviewer
// through an app's checklist and holds everything about it; this reads how
// its open reviews stand (review_watch) and puts one card up for each that
// has something for the owner. It is a reader: nothing here conducts,
// reaches a device or keeps a fact of its own, so a card is always worked out
// again from what spyder says. What the owner says into a game's microphone
// is still commentary's (commentary.go).

// ReviewCardsConfig turns the cards on.
type ReviewCardsConfig struct {
	// Show puts the cards up.
	Show bool `json:"show,omitempty"`
	// Spyder is the origin of the spyder daemon on this Mac. Empty: the
	// standard one. Only a loopback origin is accepted (loopbackOrigin).
	Spyder string `json:"spyder,omitempty"`
}

const (
	reviewScope     = "notice:review/"
	reviewWatchPath = "/api/v1/review_watch"
	// Spyder answers within 28 s, changed or not.
	reviewWatchTimeout = 45 * time.Second
	// reviewStale is how long spyder may be away before its cards go: a card
	// that nobody keeps up to date is not left standing.
	reviewStale = time.Minute
	// reviewRetryMax is the longest wait between tries.
	reviewRetryMax  = 30 * time.Second
	reviewAnswerMax = 4 << 20
)

// reviewFeed is spyder's answer: how every open review stands. The fields not
// read here are left out.
type reviewFeed struct {
	Epoch string       `json:"epoch"`
	N     uint64       `json:"n"`
	Runs  []reviewView `json:"runs"`
}

type reviewView struct {
	Run     int64              `json:"run"`
	App     string             `json:"app"`
	Name    string             `json:"name"`
	Problem string             `json:"problem"`
	Devices []reviewDeviceView `json:"devices"`
}

type reviewDeviceView struct {
	Label     string `json:"label"`
	Connected bool   `json:"connected"`
	State     string `json:"state"`
	Steps     int    `json:"steps"`
	Left      int    `json:"left"`
	Section   string `json:"section"`
	Text      string `json:"text"`
	Machine   *struct {
		State  string `json:"state"`
		Failed int    `json:"failed"`
		Left   int    `json:"left"`
		Why    string `json:"why"`
	} `json:"machine"`
}

type reviewReader struct {
	spyder     string
	client     *http.Client
	credential func() (string, error)
	show       func(map[string]contextTopic) error
	retry      time.Duration // the first wait after a failure; doubles
	stale      time.Duration
	away       fault
}

// StartReviewCards keeps the cards of spyder's open reviews until ctx ends.
// It returns at once. With the cards off it only takes down any left from
// when they were on.
func (s *Server) StartReviewCards(ctx context.Context) error {
	cfg := s.config.ReviewCards
	show := func(cards map[string]contextTopic) error {
		if err := s.topics.replaceContext(reviewScope, true, cards); err != nil {
			return err
		}
		s.shareTopics()
		return nil
	}
	if !cfg.Show {
		return show(nil)
	}
	r, err := newReviewReader(cfg.Spyder, show)
	if err != nil {
		return err
	}
	go r.run(ctx)
	return nil
}

func newReviewReader(spyder string, show func(map[string]contextTopic) error) (*reviewReader, error) {
	if spyder == "" {
		spyder = defaultSpyder
	}
	origin, err := loopbackOrigin(spyder)
	if err != nil {
		return nil, fmt.Errorf("review cards: %w", err)
	}
	return &reviewReader{
		spyder: origin, credential: spyderauth.Credential, show: show, retry: time.Second, stale: reviewStale,
		// The credential goes to spyder and nowhere spyder points.
		client: &http.Client{Timeout: reviewWatchTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

func (r *reviewReader) run(ctx context.Context) {
	var have reviewFeed
	wait, heard, standing := r.retry, time.Now(), true
	for ctx.Err() == nil {
		feed, err := r.watch(ctx, have.Epoch, have.N)
		if err == nil {
			// The cards are put up before the place in the feed moves on, so
			// one that was not saved is tried again.
			err = r.show(reviewCards(feed.Runs))
		}
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			have, wait, heard, standing = *feed, r.retry, time.Now(), true
			faultCleared(&r.away, "review cards: spyder's reviews are read again")
			continue
		}
		faultOnce(&r.away, "review cards: %v", err)
		have = reviewFeed{} // ask for the whole of it again
		if standing && time.Since(heard) >= r.stale && r.show(nil) == nil {
			standing = false
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, reviewRetryMax)
	}
}

// watch asks for the reviews once they are not what epoch and after say this
// reader has.
func (r *reviewReader) watch(ctx context.Context, epoch string, after uint64) (*reviewFeed, error) {
	cred, err := r.credential()
	if err != nil {
		return nil, err
	}
	args := map[string]any{}
	if epoch != "" {
		args["epoch"], args["after"] = epoch, after
	}
	body, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.spyder+reviewWatchPath, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(spyderAuthHeader, cred)
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, errors.New("spyder is not answering")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("spyder refused to say how its reviews stand (%d); it needs a version with review mode", resp.StatusCode)
	}
	var out struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, reviewAnswerMax)).Decode(&out); err != nil {
		return nil, errors.New("spyder's answer about its reviews could not be read")
	}
	if out.IsError {
		return nil, errors.New("spyder could not say how its reviews stand")
	}
	// Spyder may put a warning about an app's words before its answer.
	for i := len(out.Content) - 1; i >= 0; i-- {
		var f reviewFeed
		if json.Unmarshal([]byte(out.Content[i].Text), &f) == nil && f.Epoch != "" {
			return &f, nil
		}
	}
	return nil, errors.New("spyder's answer held no reviews")
}

// reviewCards is a card for each review with something for the owner. One
// with nothing left and nothing wrong has none. Its state is the run: Dismiss
// holds however far the review gets, until it goes wrong or another is opened.
func reviewCards(runs []reviewView) map[string]contextTopic {
	cards := map[string]contextTopic{}
	for _, v := range runs {
		n := NoticeChange{Op: "raise", Source: "review", Key: noticeKey(v.App), Title: "Review: " + reviewLine(v.Name, 60), Severity: "info",
			Kind: noticeState, Revision: strconv.FormatInt(v.Run, 10)}
		var lines []string
		if v.Problem != "" {
			n.Severity = "warning"
			lines = append(lines, reviewLine(v.Problem, 400))
		}
		for _, d := range v.Devices {
			if say := reviewDevice(d); say != "" {
				lines = append(lines, reviewLine(d.Label, 40)+": "+say)
			}
		}
		if len(lines) == 0 {
			continue
		}
		n.Body = strings.Join(lines, "\n\n")
		if len(n.Body) > 4096 {
			n.Body = strings.ToValidUTF8(n.Body[:4090], "") + "…"
		}
		n, _ = screenNotice(n)
		if err := n.validate(); err != nil {
			log.Printf("review cards: a review has no card: %v", err)
			continue
		}
		cards[reviewScope+n.Key] = toolTopic(n, 0)
	}
	return cards
}

// reviewDevice says what a device's part of a review asks of the owner now,
// or "" when it asks nothing.
func reviewDevice(d reviewDeviceView) string {
	var say []string
	add := func(format string, args ...any) { say = append(say, fmt.Sprintf(format, args...)) }
	why, checks := "", 0
	if m := d.Machine; m != nil {
		why, checks = strings.TrimSuffix(reviewLine(m.Why, 200), "."), m.Left
	}
	stopped := func() {
		if why != "" && checks > 0 {
			add("The machine stopped: %s.", why)
		}
	}
	switch {
	case d.State == "machine" && d.Machine != nil && d.Machine.State == "restoring":
		// The pass is over, and the app has yet to be put back as it was.
		stopped()
		if d.Connected {
			return strings.Join(append(say, "It is putting the app back."), " ")
		}
		return strings.Join(append(say, "Open the app there, so that it can be put back."), " ")
	case d.State == "machine":
		return fmt.Sprintf("the machine is checking, %d to go.", checks)
	case d.Left == 0 && checks == 0:
		return ""
	}
	if d.Left > 0 {
		add("%d of %d to go.", d.Left, d.Steps)
		if m := d.Machine; m != nil && m.Failed > 0 {
			add("The machine found %d that failed.", m.Failed)
		}
	} else {
		add("%d for the machine to check.", checks)
	}
	if d.Machine != nil && d.Machine.State == "armed" {
		if why != "" {
			add("The machine waits: %s.", why)
		}
	} else {
		stopped()
	}
	if d.State == "walking" && d.Text != "" {
		add("Now: %s", reviewLine(d.Text, 400))
	}
	switch {
	case !d.Connected:
		add("Open the app there to go on.")
	case d.State != "walking":
		add("Tap the review pill there to go on.")
	}
	return strings.Join(say, " ")
}

// reviewLine is an app's words as one line of at most most characters.
func reviewLine(s string, most int) string {
	r := []rune(strings.Join(strings.Fields(noticeShownOnly(s)), " "))
	if len(r) > most {
		return strings.TrimSpace(string(r[:most-1])) + "…"
	}
	return string(r)
}
