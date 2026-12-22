// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"log"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// A start logs each step's duration, a step that hangs, and one ready line
// with the build and pid.
func TestStartStagesSayWhereAStartIs(t *testing.T) {
	var out lockedBuffer
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	stallAfter = 20 * time.Millisecond
	defer func() { stallAfter = 10 * time.Second }()
	st := startStages()
	st.stage("open the service")
	st.stage("slow scan")
	// The stall line comes from the timer; wait for it, not for a fixed time.
	for !strings.Contains(out.String(), "still in") {
		time.Sleep(5 * time.Millisecond)
	}
	st.ready("127.0.0.1:1")
	st.done()
	got := out.String()
	for _, want := range []string{"starting: open the service took ", `starting: still in "slow scan" after`, "starting: slow scan took ", "service ready: build=", " pid=", " addr=127.0.0.1:1 started_in="} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Count(got, "still in") != 1 || strings.Contains(got, `still in "open the service"`) {
		t.Fatalf("a finished step was reported as stalled:\n%s", got)
	}
}
