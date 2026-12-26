// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/pprof"
	"slices"
	"strings"
	"time"
)

// The service watches its own memory, and that of every program it started
// (docs/design/memory.md). On 2026-12-23 the topic pictures' generator held
// 28.6 GiB, the Mac ran short, and Jevons said nothing: Loadmon did, against
// the service, whose own share was 80 MB. So the two are measured apart, a
// line in the log says both, and one that passes its bound raises a notice
// that names which it was, and clears it once it is back.
//
// `jevons memory` prints a reading now, and `jevons memory --heap` has the
// service write a heap profile. Both go over the notices' private local
// socket, never over HTTP, which pads reach.

const (
	// Readings, and the lines in the log: one is written this often, with
	// the most held since the last.
	memoryEvery    = time.Minute
	memoryLogEvery = 10 * time.Minute
	// The most the service itself should hold. It holds under 100 MB, and
	// has touched 440 MB while it draws reply pictures.
	memoryServiceBound = 1 << 30
	// The most the programs it started should hold together: the topic
	// pictures' generator ends itself at topicArtMaxGB, and the rest are
	// small.
	memoryProgramsBound = (topicArtMaxGB + 2) * 1_000_000_000
	// Go collects sooner and gives memory back once the service holds this,
	// so that a burst (a few large reply pictures) reuses what it freed.
	memoryGoLimit = 512 << 20
	// A heap this large is a burst's leavings. An idle Go program collects
	// only every two minutes and gives back slowly: six large pictures drawn
	// at once left 2.6 GB held for over three minutes. The self-check
	// collects and gives it back at its next reading.
	memorySpareHeap = 256 << 20
	// Readings over a bound, one after another, before the notice.
	memoryStrikes = 2
	// Heap profiles kept, newest first.
	memoryProfilesKept = 3

	memoryNoticeID = "notice:jevons/memory"
)

// MemoryProgram is a program the service started, or one of those started.
type MemoryProgram struct {
	Name  string `json:"name"`
	PID   int    `json:"pid"`
	Bytes uint64 `json:"bytes"`
}

// MemoryReading is what the service and the programs it started hold, in
// bytes, as Activity Monitor counts it.
type MemoryReading struct {
	Service    uint64 `json:"service"`
	HeapUsed   uint64 `json:"heap_used"` // live, and garbage not yet collected
	HeapHeld   uint64 `json:"heap_held"` // from the system for the heap, spare included
	Goroutines int    `json:"goroutines"`
	// Programs is every one, the largest first.
	Programs []MemoryProgram `json:"programs"`
	// Profile is the heap profile just written, when one was asked for.
	Profile string `json:"profile,omitempty"`
}

func (r *MemoryReading) programs() uint64 {
	var sum uint64
	for _, p := range r.Programs {
		sum += p.Bytes
	}
	return sum
}

// line is the reading in words, for the log.
func (r *MemoryReading) line() string {
	s := fmt.Sprintf("service %s (heap %s used, %s held; %d goroutines), programs it started %s",
		sizeWords(r.Service), sizeWords(r.HeapUsed), sizeWords(r.HeapHeld), r.Goroutines, sizeWords(r.programs()))
	if len(r.Programs) > 0 {
		s += fmt.Sprintf(" (%d; largest %s %s)", len(r.Programs), r.Programs[0].Name, sizeWords(r.Programs[0].Bytes))
	}
	return s
}

func sizeWords(b uint64) string {
	if b >= 1_000_000_000 {
		return fmt.Sprintf("%.1f GB", float64(b)/1e9)
	}
	return fmt.Sprintf("%.0f MB", float64(b)/1e6)
}

// readMemory measures now.
func readMemory() (MemoryReading, error) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	r := MemoryReading{HeapUsed: m.HeapAlloc, HeapHeld: m.HeapSys - m.HeapReleased, Goroutines: runtime.NumGoroutine()}
	var err error
	if r.Service, err = processMemory(os.Getpid()); err != nil {
		return r, fmt.Errorf("the service's own memory: %w", err)
	}
	if r.Programs, err = startedPrograms(os.Getpid()); err != nil {
		return r, fmt.Errorf("the programs it started: %w", err)
	}
	slices.SortFunc(r.Programs, func(a, b MemoryProgram) int { return cmp.Compare(b.Bytes, a.Bytes) })
	return r, nil
}

// memoryWatch is the self-check's state between readings. Only its own
// goroutine uses it.
type memoryWatch struct {
	read func() (MemoryReading, error)
	free func() // collects, and gives spare heap back to the Mac
	// raise shows the notice, clear takes it away, and profile keeps a heap
	// profile and says where.
	raise   func(title, body string, level int) error
	clear   func() error
	profile func() (string, error)
	now     func() time.Time

	serviceOver, programsOver int
	raised                    string // the notice's title now, "" for none
	level                     int    // how far over its bound it was when last said (memoryLevel)
	settled                   bool   // a notice an earlier service left has been dealt with
	failing                   bool   // the last reading failed, and the log says so
	logged                    time.Time
	mostService, mostPrograms uint64
}

// check takes one reading and acts on it.
func (w *memoryWatch) check() {
	r, err := w.read()
	if err == nil && r.HeapHeld > memorySpareHeap {
		w.free()
		r, err = w.read()
	}
	if err != nil {
		if !w.failing {
			log.Printf("memory: cannot be read: %v", err)
		}
		w.failing = true
		return
	}
	w.failing = false
	w.mostService, w.mostPrograms = max(w.mostService, r.Service), max(w.mostPrograms, r.programs())
	if now := w.now(); w.logged.IsZero() || now.Sub(w.logged) >= memoryLogEvery {
		log.Printf("memory: %s; most since the last line: service %s, programs %s", r.line(), sizeWords(w.mostService), sizeWords(w.mostPrograms))
		w.logged, w.mostService, w.mostPrograms = now, 0, 0
	}
	count := func(strikes *int, over bool) bool {
		if over {
			*strikes++
		} else {
			*strikes = 0
		}
		return *strikes >= memoryStrikes
	}
	service := count(&w.serviceOver, r.Service > memoryServiceBound)
	programs := count(&w.programsOver, r.programs() > memoryProgramsBound)
	var title, body string
	level := 0
	switch {
	case service:
		title, level = "Jevons is holding too much memory", memoryLevel(r.Service, memoryServiceBound)
		body = fmt.Sprintf("The service holds %s; it should stay under %s.", sizeWords(r.Service), sizeWords(memoryServiceBound))
	case programs:
		title, level = "A program Jevons started is holding too much memory", memoryLevel(r.programs(), memoryProgramsBound)
		body = fmt.Sprintf("%s holds %s; all the programs Jevons started should stay under %s together.", r.Programs[0].Name, sizeWords(r.Programs[0].Bytes), sizeWords(memoryProgramsBound))
	case w.serviceOver > 0 || w.programsOver > 0:
		return // over for the first time: the next reading says whether it lasts
	}
	if title == w.raised && w.settled {
		if level <= w.level {
			return
		}
		// It has doubled since: worth saying again, also to an owner who
		// put the first away.
	}
	if title == "" {
		if err := w.clear(); err != nil {
			log.Printf("memory: the notice could not be cleared: %v", err)
			return
		}
		if w.raised != "" {
			log.Printf("memory: back within its bounds: %s", r.line())
		}
	} else {
		log.Printf("memory: over its bound: %s", r.line())
		if service {
			if path, err := w.profile(); err != nil {
				log.Printf("memory: no heap profile: %v", err)
			} else {
				log.Printf("memory: heap profile: %s", path)
				body += " A heap profile for an agent to read is at " + path + "."
			}
		}
		if err := w.raise(title, body, level); err != nil {
			log.Printf("memory: the notice could not be raised: %v", err)
			return
		}
	}
	w.raised, w.level, w.settled = title, level, true
}

// memoryLevel is 1 over the bound, 2 over twice it, 3 over four times it, and
// so on.
func memoryLevel(held, bound uint64) int {
	level := 0
	for ; held > bound; bound *= 2 {
		level++
	}
	return level
}

// WatchMemory has the service check its own memory until ctx ends.
func (s *Server) WatchMemory(ctx context.Context) {
	debug.SetMemoryLimit(memoryGoLimit)
	w := &memoryWatch{read: readMemory, free: debug.FreeOSMemory, now: time.Now,
		profile: func() (string, error) { return writeHeapProfile(s.registry.Root, time.Now()) },
		raise: func(title, body string, level int) error {
			return s.changeNotice(NoticeChange{Op: "raise", Source: "jevons", Key: "memory", Title: title, Body: body, Severity: "warning", Kind: noticeState, Revision: title, Level: level})
		},
		clear: func() error {
			if err := s.topics.replaceContext(memoryNoticeID, false, nil); err != nil {
				return err
			}
			s.shareTopics()
			return nil
		},
	}
	go func() {
		tick := time.NewTicker(memoryEvery)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				w.check()
			}
		}
	}()
}

// writeHeapProfile keeps what the heap holds now, for `go tool pprof`, and
// lets the oldest profiles go.
func writeHeapProfile(root string, at time.Time) (string, error) {
	dir := filepath.Join(root, "heap")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "heap-"+at.Format("20060102-150405.000")+".pprof")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	runtime.GC() // the profile is of what the last collection found live
	err = errors.Join(pprof.WriteHeapProfile(f), f.Close())
	if err != nil {
		_ = os.Remove(path)
		return "", err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var kept []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "heap-") && strings.HasSuffix(e.Name(), ".pprof") {
			kept = append(kept, e.Name())
		}
	}
	slices.Sort(kept) // by time, from their names
	for len(kept) > memoryProfilesKept {
		if err := os.Remove(filepath.Join(dir, kept[0])); err != nil {
			return "", err
		}
		kept = kept[1:]
	}
	return path, nil
}

// MemoryCommand is what `jevons memory` asks the running service.
type MemoryCommand struct {
	Heap bool // write a heap profile too
}

func (s *Server) memoryNow(c MemoryCommand) (MemoryReading, error) {
	r, err := readMemory()
	if err == nil && c.Heap {
		r.Profile, err = writeHeapProfile(s.registry.Root, time.Now())
	}
	return r, err
}

// Memory asks the service running at root what it holds.
func Memory(root string, c MemoryCommand) (MemoryReading, error) {
	var reply struct {
		Memory *MemoryReading `json:"memory"`
		Error  string         `json:"error"`
	}
	if err := localRequest(root, struct{ Memory MemoryCommand }{c}, &reply); err != nil {
		return MemoryReading{}, err
	}
	if reply.Memory == nil {
		return MemoryReading{}, errors.New(reply.Error)
	}
	return *reply.Memory, nil
}
