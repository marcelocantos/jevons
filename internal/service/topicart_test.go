// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// fakeArt draws by writing a small file for each title, unless the title
// says to fail; it counts the titles it was asked for.
type fakeArt struct {
	mu    sync.Mutex
	asked []string
	err   error
	// gate, when set, holds each draw until the test sends one token: a test
	// that asserts what is shown while a picture is not yet drawn cannot leave
	// that to how fast the drawing goroutine is scheduled.
	gate chan struct{}
}

func (f *fakeArt) draw(b *topicArtBook) func(context.Context, []topicArtJob, func(topicArtResult)) error {
	return func(_ context.Context, jobs []topicArtJob, each func(topicArtResult)) error {
		f.mu.Lock()
		err := f.err
		for _, j := range jobs {
			f.asked = append(f.asked, j.Title)
		}
		f.mu.Unlock()
		if err != nil {
			return err
		}
		if f.gate != nil {
			<-f.gate
		}
		for _, j := range jobs {
			if strings.Contains(j.Title, "fails") {
				each(topicArtResult{Hash: j.Hash, Error: "RuntimeError: out of memory"})
				continue
			}
			_ = os.MkdirAll(b.dir, 0o700)
			_ = os.WriteFile(filepath.Join(b.dir, j.Hash+".jpg"), []byte("jpeg:"+j.Title), 0o600)
			each(topicArtResult{Hash: j.Hash, OK: true, Seconds: 1})
		}
		return nil
	}
}

func (f *fakeArt) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.asked)
}

func waitIdle(t *testing.T, b *topicArtBook) {
	t.Helper()
	deadline := time.Now().Add(patience)
	for {
		b.mu.Lock()
		idle := !b.running
		b.mu.Unlock()
		if idle {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the drawing never finished")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func artBook(t *testing.T, root string, f *fakeArt) *topicArtBook {
	b := newTopicArtBook(root)
	b.draw = f.draw(b)
	b.on = true
	return b
}

func TestTopicTitleHashIgnoresSpacing(t *testing.T) {
	if topicTitleHash("Car  screen \n tile") != topicTitleHash(" Car screen tile ") {
		t.Fatal("the same words are the same title")
	}
	if topicTitleHash("Car screen") == topicTitleHash("car screen") {
		t.Fatal("a different title is a different picture")
	}
}

// A title is drawn once. A topic that comes back with it, after a restart
// too, has the kept picture and draws nothing.
func TestTopicArtDrawsATitleOnce(t *testing.T) {
	root := t.TempDir()
	f := &fakeArt{}
	b := artBook(t, root, f)
	changed := make(chan struct{}, 4)
	b.changed = func() { changed <- struct{}{} }
	h := topicTitleHash("Solar check")
	b.want(map[string]string{h: "Solar check"})
	waitIdle(t, b)
	<-changed
	pic, ok := b.picture(h)
	if !ok || pic.width != topicArtSize || pic.data == "" {
		t.Fatalf("picture %v %+v", ok, pic)
	}
	b.want(map[string]string{h: "Solar check"})
	waitIdle(t, b)
	if f.count() != 1 {
		t.Fatalf("drawn %d times", f.count())
	}

	again := artBook(t, root, f)
	again.want(map[string]string{h: "Solar check"})
	waitIdle(t, again)
	if _, ok := again.picture(h); !ok || f.count() != 1 {
		t.Fatalf("a kept picture is drawn again: %v, %d", ok, f.count())
	}
}

// A server that was not told to draw (a test's, a tool's) starts nothing.
func TestTopicArtOffDrawsNothing(t *testing.T) {
	f := &fakeArt{}
	b := artBook(t, t.TempDir(), f)
	b.on = false
	b.want(map[string]string{topicTitleHash("Anything"): "Anything"})
	waitIdle(t, b)
	if f.count() != 0 {
		t.Fatal("a server not told to draw drew")
	}
}

// While a generator an earlier service started still runs (it holds the
// lock), a run waits for it and takes what it drew rather than load the
// models a second time.
func TestTopicArtWaitsForAGeneratorStillRunning(t *testing.T) {
	root := t.TempDir()
	b := newTopicArtBook(root)
	// Long enough that the test's two writes below, which follow the run's
	// refusal at once, come before the run looks again even on a busy machine.
	b.on, b.wait = true, 300*time.Millisecond
	h := topicTitleHash("Shared")
	var started, refused atomic.Int32
	b.args = func() ([]string, error) {
		started.Add(1)
		return []string{"/bin/sh", "-c", "cat >/dev/null"}, nil
	}
	inner := b.draw
	b.draw = func(ctx context.Context, jobs []topicArtJob, each func(topicArtResult)) error {
		err := inner(ctx, jobs, each)
		if errors.Is(err, errTopicArtBusy) {
			refused.Add(1)
		}
		return err
	}
	_ = os.MkdirAll(b.dir, 0o700)
	other, err := os.OpenFile(filepath.Join(root, "topic-art", "generator.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(other.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	b.want(map[string]string{h: "Shared"})
	// The run met the lock held and went to wait. A fixed pause let a run
	// stalled by load come to the lock after it was let go, and start a
	// generator that drew nothing (cv 8351); a try merely begun is not yet
	// refused, so the refusal itself is waited for.
	for deadline := time.Now().Add(patience); refused.Load() < 1; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the run never met the held lock")
		}
	}
	// The other generator draws it and exits.
	_ = os.WriteFile(filepath.Join(b.dir, h+".jpg"), []byte("jpeg"), 0o600)
	other.Close()
	waitIdle(t, b)
	if _, ok := b.picture(h); !ok {
		t.Fatal("what the other generator drew was not taken")
	}
	if started.Load() == 0 {
		t.Fatal("the run never tried")
	}
	if len(b.failed) != 0 {
		t.Fatalf("waiting is not failing: %v", b.failed)
	}
}

// A failure is logged and leaves the topic without a picture; it is tried
// again only after the retry.
func TestTopicArtFailureIsRetriedLater(t *testing.T) {
	f := &fakeArt{err: errors.New("no image model here")}
	b := artBook(t, t.TempDir(), f)
	now := time.Unix(1000, 0)
	b.now = func() time.Time { return now }
	h := topicTitleHash("Battery")
	b.want(map[string]string{h: "Battery"})
	waitIdle(t, b)
	if _, ok := b.picture(h); ok {
		t.Fatal("a failed drawing has no picture")
	}
	if b.failed[h].why != "no image model here" {
		t.Fatalf("why: %q", b.failed[h].why)
	}
	b.want(map[string]string{h: "Battery"})
	waitIdle(t, b)
	if f.count() != 1 {
		t.Fatalf("tried again before the retry: %d", f.count())
	}
	f.err = nil
	now = now.Add(topicArtRetry)
	b.want(map[string]string{h: "Battery"})
	waitIdle(t, b)
	if _, ok := b.picture(h); !ok || f.count() != 2 {
		t.Fatalf("after the retry: %v, %d", ok, f.count())
	}

	// One title's failure is its own; the others in the run are drawn.
	bad, good := topicTitleHash("This one fails"), topicTitleHash("This one works")
	b.want(map[string]string{bad: "This one fails", good: "This one works"})
	waitIdle(t, b)
	if _, ok := b.picture(good); !ok {
		t.Fatal("the good title was not drawn")
	}
	if _, ok := b.picture(bad); ok || !strings.Contains(b.failed[bad].why, "out of memory") {
		t.Fatalf("bad: %q", b.failed[bad].why)
	}
}

// A run that stops early fails only the title it was on: those after it are
// drawn by the next run. One that drew nothing fails them all.
func TestTopicArtStoppedRunBlamesOneTitle(t *testing.T) {
	b := newTopicArtBook(t.TempDir())
	b.on = true
	var runs [][]string
	b.draw = func(_ context.Context, jobs []topicArtJob, each func(topicArtResult)) error {
		var titles []string
		for _, j := range jobs {
			titles = append(titles, j.Title)
		}
		runs = append(runs, titles)
		if len(runs) == 1 {
			_ = os.MkdirAll(b.dir, 0o700)
			_ = os.WriteFile(filepath.Join(b.dir, jobs[0].Hash+".jpg"), []byte("jpeg"), 0o600)
			each(topicArtResult{Hash: jobs[0].Hash, OK: true})
			return errors.New("timed out after 5m0s")
		}
		for _, j := range jobs {
			_ = os.WriteFile(filepath.Join(b.dir, j.Hash+".jpg"), []byte("jpeg"), 0o600)
			each(topicArtResult{Hash: j.Hash, OK: true})
		}
		return nil
	}
	b.want(map[string]string{topicTitleHash("A"): "A", topicTitleHash("B"): "B", topicTitleHash("C"): "C"})
	waitIdle(t, b)
	if len(runs) != 2 || len(runs[1]) != 1 {
		t.Fatalf("runs %v", runs)
	}
	if len(b.failed) != 1 || len(b.pics) != 2 {
		t.Fatalf("failed %v, drawn %d", b.failed, len(b.pics))
	}
	for h, f := range b.failed {
		if f.why != "timed out after 5m0s" || !strings.HasPrefix(h, topicTitleHash(runs[0][1])[:8]) {
			t.Fatalf("blamed %s for %q; the run was on %q", h[:8], f.why, runs[0][1])
		}
	}
}

// The generator is a process: what it prints is taken as it comes, and one
// that hangs is killed at its time limit, its titles failing with that
// reason, the ones it finished kept.
func TestTopicArtGeneratorTimeLimit(t *testing.T) {
	b := newTopicArtBook(t.TempDir())
	b.on = true
	blocked := filepath.Join(b.dir, "blocked")
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Only cancellation can end the hung generator.
	if err := syscall.Mkfifo(blocked, 0o600); err != nil {
		t.Fatal(err)
	}
	done, hung := topicTitleHash("Quick"), topicTitleHash("Slow")
	b.args = func() ([]string, error) {
		if err := os.WriteFile(filepath.Join(b.dir, done+".jpg"), []byte("jpeg"), 0o600); err != nil {
			return nil, err
		}
		return []string{"/bin/sh", "-c", `cat >/dev/null; echo '{"hash":"` + done + `","ok":true,"seconds":1}'; exec /bin/cat "$1"`, "fixture", blocked}, nil
	}
	b.first, b.each = patience, 200*time.Millisecond
	b.want(map[string]string{done: "Quick", hung: "Slow"})
	waitIdle(t, b)
	if _, ok := b.picture(done); !ok {
		t.Fatal("the finished picture was lost")
	}
	if why := b.failed[hung].why; why != "timed out after 200ms" {
		t.Fatalf("why: %q", why)
	}

	// No models here: said, not silent.
	b.args = (&topicArtBook{dir: b.dir}).generatorArgs
	t.Setenv("HOME", t.TempDir())
	other := topicTitleHash("Elsewhere")
	b.want(map[string]string{other: "Elsewhere"})
	waitIdle(t, b)
	if why := b.failed[other].why; !strings.Contains(why, "no image model here") {
		t.Fatalf("why: %q", why)
	}
}

// Each topic of the Overseer's whose title has a picture has its row in the
// pad's chat database; a changed title takes its row away until its own
// picture is drawn; a notice never has one.
func TestTopicArtRows(t *testing.T) {
	f := &fakeArt{gate: make(chan struct{})}
	b := artBook(t, t.TempDir(), f)
	chat := clientLink(t, chatDDL, true)
	pad := clientLink(t, chatDDL, false)
	l := &session{chat: chat, topicArt: b}
	l.topics = []record{
		{"id": "solar", "title": "Solar check"},
		{"id": "notice:jevons/storage", "title": "Storage is low"},
	}
	rows := func() string {
		directSync(t, chat, pad)
		return strings.Join(pad.column(t, "SELECT topic_id || '=' || substr(title_hash, 1, 8) || ':' || width FROM topic_art ORDER BY topic_id"), ",")
	}
	if err := l.writeTopicArt(); err != nil {
		t.Fatal(err)
	}
	if got := rows(); got != "" {
		t.Fatalf("a row before the picture: %q", got)
	}
	f.gate <- struct{}{} // the picture is drawn
	waitIdle(t, b)
	if err := l.writeTopicArt(); err != nil {
		t.Fatal(err)
	}
	solar := topicTitleHash("Solar check")[:8]
	if got := rows(); got != "solar="+solar+":256" {
		t.Fatalf("rows %q", got)
	}
	if f.count() != 1 {
		t.Fatalf("a notice was drawn: %v", f.asked)
	}

	l.topics = []record{{"id": "solar", "title": "Solar tonight"}}
	if err := l.writeTopicArt(); err != nil {
		t.Fatal(err)
	}
	if got := rows(); got != "" {
		t.Fatalf("the old title's picture stayed: %q", got)
	}
	f.gate <- struct{}{} // the new title's picture is drawn
	waitIdle(t, b)
	if err := l.writeTopicArt(); err != nil {
		t.Fatal(err)
	}
	if got := rows(); got != "solar="+topicTitleHash("Solar tonight")[:8]+":256" {
		t.Fatalf("rows %q", got)
	}

	// The title comes back: its kept picture, at once.
	l.topics = []record{{"id": "solar", "title": "Solar check"}}
	if err := l.writeTopicArt(); err != nil {
		t.Fatal(err)
	}
	if got := rows(); got != "solar="+solar+":256" || f.count() != 2 {
		t.Fatalf("rows %q, drawn %d", got, f.count())
	}

	l.topics = nil
	if err := l.writeTopicArt(); err != nil {
		t.Fatal(err)
	}
	if got := rows(); got != "" {
		t.Fatalf("a retired topic's row stayed: %q", got)
	}
}

// The Mac short of memory is nobody's failure: the generator stops, what it
// drew is kept, and the rest are drawn once the Mac has room.
func TestTopicArtWaitsForMemory(t *testing.T) {
	b := newTopicArtBook(t.TempDir())
	b.on, b.shortWait = true, 20*time.Millisecond
	first, second := topicTitleHash("First"), topicTitleHash("Second")
	runs := 0
	b.args = func() ([]string, error) {
		runs++
		_ = os.MkdirAll(b.dir, 0o700)
		switch runs {
		case 1: // no room to load anything
			return []string{"/bin/sh", "-c", `echo '{"stopped":"stopped for the Mac"}'; exit 75`}, nil
		case 2: // one drawn, then no room
			_ = os.WriteFile(filepath.Join(b.dir, first+".jpg"), []byte("jpeg"), 0o600)
			return []string{"/bin/sh", "-c", `echo '{"hash":"` + first + `","ok":true}'; echo '{"stopped":"stopped for the Mac"}'; exit 75`}, nil
		}
		_ = os.WriteFile(filepath.Join(b.dir, second+".jpg"), []byte("jpeg"), 0o600)
		return []string{"/bin/sh", "-c", `echo '{"hash":"` + second + `","ok":true}'`}, nil
	}
	b.want(map[string]string{first: "First", second: "Second"})
	waitIdle(t, b)
	if len(b.failed) != 0 {
		t.Fatalf("waiting for memory is not failing: %v", b.failed)
	}
	if len(b.pics) != 2 || runs != 3 {
		t.Fatalf("%d drawn in %d runs", len(b.pics), runs)
	}
}

// The generator itself holds to its bounds, with no service to stop it: one
// outlives a restart, and one did so with 28.6 GiB. This is the real script,
// ended by its watchdog before it can load a model.
func TestTopicArtGeneratorEndsItself(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil || runtime.GOOS != "darwin" {
		t.Skip("the generator runs on a Mac with Python")
	}
	script, err := filepath.Abs("topicart.py")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ maxGB, first, why string }{
		{"0.001", "600", "more than its 0.0 GB"},
		{"8", "0", "timed out after 0s"},
	} {
		b := newTopicArtBook(t.TempDir())
		b.on = true
		b.args = func() ([]string, error) {
			return []string{python, "-I", script, "--model", "none", "--text-model", "none", "--out", b.dir, "--max-gb", c.maxGB, "--first", c.first, "--each", "300"}, nil
		}
		h := topicTitleHash("Anything")
		b.want(map[string]string{h: "Anything"})
		waitIdle(t, b)
		if why := b.failed[h].why; !strings.Contains(why, c.why) {
			t.Errorf("--max-gb %s --first %s: failed with %q, not %q", c.maxGB, c.first, why, c.why)
		}
	}
}

// The real models, drawing one picture, hold no more than their bound: the
// check that would have found the 28.6 GiB. It loads 5 GB and takes a
// minute, so it runs only when asked for.
func TestTopicArtRealGeneratorMemory(t *testing.T) {
	if os.Getenv("JEVONS_TOPIC_ART_TESTS") != "1" {
		t.Skip("set JEVONS_TOPIC_ART_TESTS=1 to run the real image models")
	}
	b := newTopicArtBook(t.TempDir())
	jobs := []topicArtJob{{topicTitleHash("Solar check"), "Solar check"}, {topicTitleHash("Car screen"), "Car screen"}}
	drawn := 0
	if err := b.runGenerator(t.Context(), jobs, func(r topicArtResult) {
		t.Logf("%.1fs, held %.1f GB at most", r.Seconds, r.HeldGB)
		if !r.OK || r.HeldGB <= 0 || r.HeldGB > topicArtMaxGB {
			t.Errorf("result %+v", r)
		}
		drawn++
	}); err != nil {
		t.Fatal(err)
	}
	if drawn != len(jobs) {
		t.Fatalf("%d drawn", drawn)
	}
}

// Pictures no topic asks for are let go, and read from disk when wanted.
func TestTopicArtForgetsUnusedPictures(t *testing.T) {
	f := &fakeArt{}
	b := artBook(t, t.TempDir(), f)
	now := time.Unix(1000, 0)
	b.now = func() time.Time { return now }
	old, kept := topicTitleHash("Old"), topicTitleHash("Kept")
	b.want(map[string]string{old: "Old", kept: "Kept"})
	waitIdle(t, b)
	now = now.Add(topicArtForget)
	b.want(map[string]string{kept: "Kept"})
	now = now.Add(time.Minute)
	b.want(map[string]string{kept: "Kept"})
	if _, ok := b.picture(old); ok {
		t.Fatal("a picture nothing shows is still held")
	}
	if _, ok := b.picture(kept); !ok {
		t.Fatal("a picture in use was let go")
	}
	b.want(map[string]string{old: "Old"})
	waitIdle(t, b)
	if _, ok := b.picture(old); !ok || f.count() != 2 {
		t.Fatalf("back from disk: %v, drawn %d", ok, f.count())
	}
}
