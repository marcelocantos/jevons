// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"
)

// A reading counts the programs the service started, and those they
// started, apart from the service: 28.6 GiB was in one of them.
func TestMemoryReadingCountsStartedPrograms(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("read on a Mac only")
	}
	// The shell and its child stay alive until the test closes the pipe.
	// Save stdin before starting the background job, which defaults to /dev/null.
	cmd := exec.Command("/bin/sh", "-c", `exec 3<&0; /bin/cat <&3 & child=$!; echo "$child"; wait "$child"`)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := in.Close(); err != nil {
			t.Errorf("close fixture input: %v", err)
		}
		if err := cmd.Wait(); err != nil {
			t.Errorf("wait for memory fixture: %v", err)
		}
	}()
	var grandchild int
	if _, err := fmt.Fscan(out, &grandchild); err != nil {
		t.Fatal(err)
	}
	r, err := readMemory()
	if err != nil {
		t.Fatal(err)
	}
	for _, pid := range []int{cmd.Process.Pid, grandchild} {
		if !slices.ContainsFunc(r.Programs, func(p MemoryProgram) bool { return p.PID == pid && p.Bytes > 0 && p.Name != "" }) {
			t.Errorf("%d is not in %+v", pid, r.Programs)
		}
	}
	if r.Service < 1<<20 || r.HeapUsed == 0 || r.Goroutines == 0 {
		t.Fatalf("reading %+v", r)
	}
}

// Over a bound for two readings raises one notice that says which it was;
// back under it clears it. A moment over says nothing.
func TestMemoryWatchNotice(t *testing.T) {
	var reading MemoryReading
	var said []string
	profiles := 0
	now := time.Unix(1000, 0)
	w := &memoryWatch{
		read:    func() (MemoryReading, error) { return reading, nil },
		raise:   func(title, body string, level int) error { said = append(said, title+": "+body); return nil },
		clear:   func() error { said = append(said, "clear"); return nil },
		profile: func() (string, error) { profiles++; return "/heap.pprof", nil },
		now:     func() time.Time { return now },
	}
	step := func(service, program uint64, want string) {
		t.Helper()
		said = nil
		reading = MemoryReading{Service: service, Programs: []MemoryProgram{{"python", 7, program}}}
		now = now.Add(memoryEvery)
		w.check()
		got := strings.Join(said, "|")
		if want == "" && got != "" || !strings.Contains(got, want) {
			t.Fatalf("said %q, want %q", got, want)
		}
	}
	const calm, generator = 80 << 20, 28_600 << 20
	step(calm, calm, "clear") // what an earlier service may have left
	step(calm, calm, "")
	step(calm, 5_000_000_000, "") // the generator's ordinary peak
	step(calm, generator, "")
	step(calm, calm, "") // a moment
	step(calm, generator, "")
	step(calm, generator, "A program Jevons started is holding too much memory: python holds 30.0 GB")
	step(calm, generator, "")                       // said once
	step(calm, 2*generator, "python holds 60.0 GB") // twice as far over
	step(calm, generator, "")
	step(calm, 2*generator, "") // no worse than was said
	step(calm, calm, "clear")
	if profiles != 0 {
		t.Fatal("a program's memory is not in the service's heap profile")
	}
	step(2<<30, calm, "")
	step(2<<30, calm, "Jevons is holding too much memory: The service holds 2.1 GB")
	if profiles != 1 {
		t.Fatalf("%d heap profiles", profiles)
	}
	step(calm, calm, "clear")

	// A notice that could not be saved is tried again.
	w.raise = func(string, string, int) error { said = append(said, "refused"); return errors.New("disk") }
	step(calm, generator, "")
	step(calm, generator, "refused")
	step(calm, generator, "refused")
}

func TestHeapProfilesAreFew(t *testing.T) {
	root := t.TempDir()
	var last string
	for i := range memoryProfilesKept + 2 {
		var err error
		if last, err = writeHeapProfile(root, time.Unix(int64(1000+i), 0)); err != nil {
			t.Fatal(err)
		}
	}
	kept, err := os.ReadDir(filepath.Join(root, "heap"))
	if err != nil || len(kept) != memoryProfilesKept || kept[len(kept)-1].Name() != filepath.Base(last) {
		t.Fatalf("kept %v, %v", kept, err)
	}
}

// The running service answers `jevons memory` on its private local socket.
func TestMemoryCommand(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("read on a Mac only")
	}
	// Long macOS temporary paths may not fit sun_path.
	root, err := os.MkdirTemp("", "jm-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	s := openServerIn(t, root)
	stop, err := s.StartNotices()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	r, err := Memory(root, MemoryCommand{})
	if err != nil || r.Service == 0 || r.Profile != "" {
		t.Fatalf("%+v, %v", r, err)
	}
	if r, err = Memory(root, MemoryCommand{Heap: true}); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(r.Profile); err != nil || st.Size() == 0 || st.Mode().Perm() != 0o600 {
		t.Fatalf("profile %q: %v, %v", r.Profile, st, err)
	}
}

// What a burst leaves behind goes back to the Mac at the next reading, and
// not minutes later.
//
// The reading is of the whole process: its footprint and its heap. Beside the
// other tests of this package, which run at once and allocate and free as they
// please, neither number is the watch's to account for (the service read 1.4 GB
// after the give-back in four gates on 2026-12-24, with another test's heap in
// it). So the check runs in a child process of its own, in which this test is
// the only thing there is, and the parent reads its verdict.
const memoryChildEnv = "JEVONS_MEMORY_WATCH_CHILD"

func TestMemoryWatchGivesBackSpareHeap(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("read on a Mac only")
	}
	switch os.Getenv(memoryChildEnv) {
	case "give-back":
		memoryWatchGivesBack(t, debug.FreeOSMemory)
	case "":
		if out, err := memoryChild(t, "give-back"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
}

// The check has teeth: with the give-back taken out, the child fails.
func TestMemoryWatchGiveBackIsChecked(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("read on a Mac only")
	}
	if os.Getenv(memoryChildEnv) == "no-give-back" {
		memoryWatchGivesBack(t, func() {})
		return
	}
	if os.Getenv(memoryChildEnv) != "" {
		return
	}
	if out, err := memoryChild(t, "no-give-back"); err == nil {
		t.Fatalf("a watch that gives nothing back passed:\n%s", out)
	}
}

// memoryChild runs the named check alone in a fresh process of this binary.
func memoryChild(t *testing.T, mode string) (string, error) {
	t.Helper()
	name := "TestMemoryWatchGivesBackSpareHeap"
	if mode == "no-give-back" {
		name = "TestMemoryWatchGiveBackIsChecked"
	}
	cmd := exec.Command(os.Args[0], "-test.run=^"+name+"$", "-test.count=1")
	cmd.Env = append(os.Environ(), memoryChildEnv+"="+mode)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func memoryWatchGivesBack(t *testing.T, free func()) {
	burst := make([]byte, 2*memorySpareHeap)
	for i := 0; i < len(burst); i += 4096 {
		burst[i] = 1
	}
	before, err := readMemory()
	if err != nil || before.HeapHeld < 2*memorySpareHeap || before.Service < 2*memorySpareHeap {
		t.Fatalf("the burst: %s, %v", before.line(), err)
	}
	runtime.KeepAlive(burst)
	w := &memoryWatch{read: readMemory, free: free, clear: func() error { return nil }, now: time.Now}
	w.check()
	after, err := readMemory()
	t.Logf("footprint %d MB before, %d MB after; heap held %d MB before, %d MB after", before.Service>>20, after.Service>>20, before.HeapHeld>>20, after.HeapHeld>>20)
	// The heap's own figure is exact: all but the spare is released. The footprint is the Mac's
	// figure, and under the race detector (the only way the gate runs this) only half of what the
	// heap releases comes off it: 260 to 263 MB of a 520 MB burst in eight runs alone on
	// 2026-12-25, which a bound of the whole spare (256 MB) passed by 4 to 7 MB and failed in
	// cv 9289. Half the spare is asked for: with no give-back nothing comes off at all
	// (TestMemoryWatchGiveBackIsChecked).
	if err != nil || after.HeapHeld > memorySpareHeap || after.Service > before.Service-memorySpareHeap/2 {
		t.Fatalf("before %s; after %s; %v", before.line(), after.line(), err)
	}
}
