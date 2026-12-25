// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"log"
	"maps"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"time"
)

// Set by make build. No source paths or repository access at run time.
var buildHistory string

type buildCommit struct {
	component string
	parents   []string
}
type history map[string]buildCommit

func parseHistory(data string) history {
	h := history{}
	for row := range strings.SplitSeq(data, ";") {
		fields := strings.Split(row, ",")
		if len(fields) >= 2 {
			h[fields[0]] = buildCommit{fields[1], fields[2:]}
		}
	}
	return h
}

var revisions = parseHistory(buildHistory)

// Android and topic authors can report abbreviated IDs.
func (h history) resolve(prefix string) string {
	if !revisionPattern.MatchString(prefix) {
		return ""
	}
	prefix = strings.ToLower(prefix)
	var found string
	for id := range h {
		if strings.HasPrefix(id, prefix) {
			if found != "" {
				return ""
			}
			found = id
		}
	}
	return found
}

func (h history) contains(rev, want string) bool {
	pending := []string{h.resolve(rev)}
	seen := map[string]bool{}
	for len(pending) > 0 {
		id := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if id == "" || seen[id] {
			continue
		}
		if id == want {
			return true
		}
		seen[id] = true
		pending = append(pending, h[id].parents...)
	}
	return false
}

var revisionPattern = regexp.MustCompile("^[a-fA-F0-9]{7,40}$")

type padBuild struct{ Name, App, Bundle, BundleRevision, Service string }
type trial struct {
	Since, Checked         time.Time
	VisibleSince           time.Time
	Inputs                 string
	Visible, Arrived, Told bool
}

func serviceRevision() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" {
				return s.Value
			}
		}
	}
	return ""
}

var runningRevision = serviceRevision()

// These are observations, never an inference from an APK publication.
// Keep the latest report per authenticated pad across service restarts.
func (l *session) observeBuild(bundle string) {
	f := l.feed
	if f == nil || f.server == nil || bundle == "" || !l.user.dev.Chat {
		return
	}
	b := padBuild{Name: l.user.dev.Name, Service: runningRevision, Bundle: bundle}
	for r := range l.device.db.Rows(`SELECT value FROM pad_state
 WHERE key='app' AND pad_id=(SELECT pad_id FROM pad_state WHERE key='running_bundle' ORDER BY at DESC, pad_id LIMIT 1)
 AND length(value)<=32768 LIMIT 1`) {
		if r.Err() != nil {
			log.Printf("pad build: %v", r.Err())
			return
		}
		var a struct {
			Commit string `json:"app_commit"`
		}
		if json.Unmarshal([]byte(r.Text(0)), &a) == nil && revisionPattern.MatchString(a.Commit) {
			b.App = a.Commit
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	id := l.deviceID()
	if bundle == f.server.bundle.Hash {
		b.BundleRevision = runningRevision
	} else if old := f.state.Builds[id]; old.Bundle == bundle {
		b.BundleRevision = old.BundleRevision
	}
	if f.state.Builds[id] == b {
		return
	}
	next := f.state
	next.Builds = maps.Clone(next.Builds)
	if next.Builds == nil {
		next.Builds = map[string]padBuild{}
	}
	next.Builds[id] = b
	if err := f.commit(next); err != nil {
		log.Printf("pad build: %v", err)
	}
}

func trialKey(t record) string {
	if t["purpose"] != "try" || t["commit"] == nil {
		return ""
	}
	return digest(encoded([]any{t["id"], t["commit"], t["device"], t["component"]}))
}

// assumedWorks is the third answer on every try card (the owner,
// 2026-12-25): "I will verify it later, so let's just assume it works". It
// leaves the card as a yes does, and its own words are what reaches the
// Overseer, so the record never reads as the owner having looked.
const assumedWorks = "Assume it works, check later"

func isAssumed(option record) bool {
	return option["send"] == assumedWorks || option["label"] == assumedWorks
}

// offerAssumed adds that answer to a try card that asks one question with
// buttons, also one written before the answer existed, so no card has to be
// recorded again. A card already at the pad's limit keeps its own answers.
func offerAssumed(topic record) {
	if topic["purpose"] != "try" || len(askList(topic["asks"])) > 0 {
		return
	}
	options := askList(topic["options"])
	if len(options) == 0 || len(options) >= cardOptions || slices.ContainsFunc(options, isAssumed) {
		return
	}
	all := make([]any, 0, len(options)+1)
	for _, o := range options {
		all = append(all, o)
	}
	topic["options"] = append(all, record{"label": assumedWorks, "send": assumedWorks})
}

func containsBuild(t record, builds map[string]padBuild, bundle string) bool {
	commit, _ := t["commit"].(string)
	want := revisions.resolve(commit)
	if want == "" {
		return false
	}
	component, _ := t["component"].(string)
	if component == "" {
		component = revisions[want].component
	}
	target, _ := t["device"].(string)
	for id, b := range builds {
		if target != "" && !strings.EqualFold(id, target) && !strings.EqualFold(b.Name, target) {
			continue
		}
		rev := b.Service
		switch component {
		case "app":
			rev = b.App
		case "bundle":
			rev = b.BundleRevision
			if b.Bundle == bundle {
				rev = runningRevision
			}
		case "service":
			if b.Service != runningRevision {
				continue
			}
		default:
			continue
		}
		if revisions.contains(rev, want) {
			return true
		}
	}
	return false
}

// Work off a snapshot. Thread I/O never holds the feed or pad locks.
func (f *topicFeed) checkTrials(ctx context.Context, now time.Time) {
	f.mu.Lock()
	topics, builds, prev := f.source.Topics, f.state.Builds, f.state.Trials
	f.mu.Unlock()
	next := map[string]trial{}
	inputs := digest(encoded([]any{builds, runningRevision, f.server.bundle.Hash}))
	for _, t := range topics {
		key := trialKey(t)
		if key == "" {
			continue
		}
		a := prev[key]
		if a.Since.IsZero() {
			a.Since = now
		}
		if a.Inputs == inputs && (a.Arrived || now.Sub(a.Checked) < time.Minute) {
			next[key] = a
			continue
		}
		// A trial stored before VisibleSince keeps the observation it had:
		// Checked moves with every bundle update, and the day would never end.
		if a.Arrived && a.VisibleSince.IsZero() {
			a.VisibleSince = a.Checked
		}
		a.Inputs, a.Checked = inputs, now
		a.Visible = containsBuild(t, builds, f.server.bundle.Hash)
		if a.Visible && !a.Arrived {
			a.VisibleSince = now
		}
		if !a.Visible && a.Arrived {
			// Rollback starts another wait, even after a previous success.
			a.Since = now
		}
		a.Arrived = a.Visible
		if !a.Arrived && !a.Told && now.Sub(a.Since) >= 24*time.Hour {
			send, stop := context.WithTimeout(ctx, 12*time.Second)
			message := "No owner pad has reported the build for this trial after a day. Check the installation.\n" + machineLine("topic", t["id"].(string))
			_, err := f.server.newT3Client().Send(send, f.server.config.Thread, "jevons-trial-"+key, message)
			stop()
			if err == nil {
				a.Told = true
			} else {
				log.Printf("trial %s: %v", t["id"], err)
			}
		}
		next[key] = a
	}
	if maps.Equal(next, prev) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !maps.Equal(builds, f.state.Builds) {
		return
	}
	state := f.state
	state.Trials = next
	if err := f.commit(state); err != nil {
		log.Printf("trials: %v", err)
	}
}
