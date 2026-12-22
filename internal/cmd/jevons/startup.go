// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"log"
	"os"
	"runtime/debug"
	"sync"
	"time"
)

// stallAfter is how long a start step may run before the log says it is
// still in it.
var stallAfter = 10 * time.Second

// stages logs a service start: each step with its duration, a step still
// running after stallAfter, and one ready line naming the build and pid.
type stages struct {
	mu      sync.Mutex
	began   time.Time
	name    string
	at      time.Time
	stalled *time.Timer
}

func startStages() *stages {
	now := time.Now()
	return &stages{began: now, at: now}
}

func (s *stages) stage(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finishLocked()
	s.name, s.at = name, time.Now()
	s.stalled = time.AfterFunc(stallAfter, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.name == name {
			log.Printf("starting: still in %q after %s", name, time.Since(s.at).Round(time.Second))
		}
	})
}

func (s *stages) finishLocked() {
	if s.stalled != nil {
		s.stalled.Stop()
	}
	if s.name != "" {
		log.Printf("starting: %s took %d ms", s.name, time.Since(s.at).Milliseconds())
	}
	s.name = ""
}

func (s *stages) ready(addr string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finishLocked()
	log.Printf("service ready: build=%s pid=%d addr=%s started_in=%dms", buildRevision(), os.Getpid(), addr, time.Since(s.began).Milliseconds())
}

func (s *stages) done() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stalled != nil {
		s.stalled.Stop()
	}
	s.name = ""
}

// buildRevision is the commit the binary was built from (nine characters,
// "+dirty" for an uncommitted tree), or "unknown".
func buildRevision() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	rev, dirty := "unknown", false
	for _, kv := range info.Settings {
		switch kv.Key {
		case "vcs.revision":
			rev = kv.Value
		case "vcs.modified":
			dirty = kv.Value == "true"
		}
	}
	if len(rev) > 9 {
		rev = rev[:9]
	}
	if dirty {
		rev += "+dirty"
	}
	return rev
}
