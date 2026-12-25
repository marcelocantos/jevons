// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package review

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// A step added while the command was stopped gets its id written to the
// file when the run resumes, like Start and reload do: its verdicts are
// recorded under that id, so it must be on disk for the next resume.
func TestResumeWritesTheIdsItStamps(t *testing.T) {
	r := newRig(t, sample)
	r.start(StartOptions{})
	edited := strings.Replace(r.file(), "- [ ] **Fold:** Tap the gear", "- [ ] **Fold:** A new step → shown\n- [ ] **Fold:** Tap the gear", 1)
	if err := os.WriteFile(r.path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Resume(r.store, r.cfg, "com.example.game", time.Now, r.logf)
	if err != nil {
		t.Fatal(err)
	}
	onDisk, err := ReadChecklist(r.path)
	if err != nil {
		t.Fatal(err)
	}
	var id string
	for _, s := range onDisk.Steps {
		if strings.Contains(s.Text, "A new step") {
			id = s.ID
		}
	}
	if id == "" {
		t.Fatalf("the new step has no id in the file:\n%s", r.file())
	}
	if c.list.Step(id) == nil || c.facts[id]["fold"].Verdict != VerdictNone {
		t.Fatalf("the conductor does not know the step by the id on disk (%q)", id)
	}
	// The verdict given now is found again by the next resume.
	c.Tap("fold", "begin")
	c.Tap("fold", "next")
	c.Release() // one conductor at a time holds the run
	c2, err := Resume(r.store, r.cfg, "com.example.game", time.Now, r.logf)
	if err != nil {
		t.Fatal(err)
	}
	if c2.facts[id]["fold"].Verdict == "" {
		t.Fatal("the next resume lost the step's row")
	}
}

// land makes another writer's save arrive once, in the gap between this
// writer's last look at the file and its rename.
func land(t *testing.T, edit func(string) string) {
	t.Helper()
	var once sync.Once
	beforePublish = func(path string) {
		once.Do(func() {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Error(err)
				return
			}
			if err := os.WriteFile(path, []byte(edit(string(raw))), 0o644); err != nil {
				t.Error(err)
			}
		})
	}
	t.Cleanup(func() { beforePublish = nil })
}

func TestATickDoesNotOverwriteASaveThatLandsBeforeTheRename(t *testing.T) {
	r := newRig(t, sample)
	r.start(StartOptions{})
	r.c.Tap("fold", "begin")
	r.c.Tap("fold", "next") // at aaa
	land(t, func(s string) string {
		return strings.Replace(s, "Install the build on the Fold.", "Install the build on the Fold. EDITED IN VELLUM", 1)
	})
	r.c.Tap("fold", "next") // leaves aaa: the tick is written
	if !strings.Contains(r.file(), "EDITED IN VELLUM") {
		t.Fatal("the other writer's save was replaced by older text")
	}
	if r.boxOf("aaa") != "[x]" {
		t.Fatalf("the tick was not applied to the new text:\n%s", r.file())
	}
	if p := r.c.Problem(); p != "" {
		t.Fatalf("problem %q", p)
	}
}

func TestAHandTickThatLandsBeforeTheRenameIsKeptAndRead(t *testing.T) {
	r := newRig(t, sample)
	r.start(StartOptions{})
	r.c.Tap("fold", "begin")
	r.c.Tap("fold", "next")
	land(t, func(s string) string {
		return strings.Replace(s, "- [ ] **Fold:** Tap the gear", "- [x] **Fold:** Tap the gear", 1)
	})
	r.c.Tap("fold", "next")
	if r.boxOf("aaa") != "[x]" || r.boxOf("bbb") != "[x]" {
		t.Fatalf("both ticks stand:\n%s", r.file())
	}
	if r.c.facts["bbb"]["fold"].Verdict != VerdictPassed {
		t.Fatal("the hand tick was not read as passed")
	}
}

func TestStampingDoesNotOverwriteASaveThatLandsBeforeTheRename(t *testing.T) {
	r := newRig(t, sample)
	r.start(StartOptions{})
	// An editor adds a step with no id; the conductor stamps it on its next
	// look, and Vellum saves another line in the same moment.
	edited := strings.Replace(r.file(), "- [ ] **Fold:** Tap the gear", "- [ ] **Fold:** A new step → shown\n- [ ] **Fold:** Tap the gear", 1)
	if err := os.WriteFile(r.path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	land(t, func(s string) string { return strings.Replace(s, "# Small Game", "# Small Game (retitled)", 1) })
	r.c.Sync()
	got := r.file()
	if !strings.Contains(got, "retitled") {
		t.Fatalf("the other writer's save was replaced:\n%s", got)
	}
	list, err := ReadChecklist(r.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range list.Steps {
		if s.ID == "" {
			t.Fatalf("step %q still has no id", s.Text)
		}
	}
}

func TestCheckDoesNotOverwriteASaveThatLandsBeforeTheRename(t *testing.T) {
	r := newRig(t, strings.Replace(sample, " <!-- r:aaa -->", "", 1))
	land(t, func(s string) string { return strings.Replace(s, "# Small Game", "# Small Game (retitled)", 1) })
	if _, err := Check(r.cfg, "com.example.game"); err != nil {
		t.Fatal(err)
	}
	got := r.file()
	if !strings.Contains(got, "retitled") || !strings.Contains(got, "Open the game → the globe shows (T110: a code note) <!-- r:") {
		t.Fatalf("Check lost the other save or the id:\n%s", got)
	}
}

func TestWriteRefusesAFileThatChanged(t *testing.T) {
	r := newRig(t, sample)
	list, err := ReadChecklist(r.path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.path, []byte(sample+"\nmore\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	list.SetBox("aaa", true)
	if err := list.Write(); !errors.Is(err, ErrChanged) {
		t.Fatalf("Write over a changed file = %v, want ErrChanged", err)
	}
	if !strings.HasSuffix(r.file(), "more\n") {
		t.Fatal("the file was written anyway")
	}
	if _, err := os.Stat(r.path + ".review-tmp"); err == nil {
		t.Fatal("the sibling file was left behind")
	}
}

func TestAnUnclosedFenceIsAParseError(t *testing.T) {
	text := sample + "\n```\n- [ ] **Fold:** Hidden in code → nothing <!-- r:zzz -->\n"
	_, err := ParseChecklist("x.md", []byte(text))
	var pe *ParseError
	if !errors.As(err, &pe) || !strings.Contains(pe.Msg, "never closed") {
		t.Fatalf("err = %v", err)
	}
	if want := strings.Count(sample, "\n") + 2; pe.Line != want {
		t.Fatalf("the error names line %d, want the fence's line %d", pe.Line, want)
	}
	// A closed fence is fine.
	if _, err := ParseChecklist("x.md", []byte(sample+"\n```\ncode\n```\n")); err != nil {
		t.Fatal(err)
	}
	// And a run is not started on one.
	r := newRig(t, text)
	if _, _, err := Start(r.store, r.cfg, StartOptions{App: "com.example.game"}, time.Now, r.logf); err == nil {
		t.Fatal("a run started on an unclosed fence")
	}
}

const twoSame = `# Game: review

## Same title

First section's words.

- [ ] **Fold:** One → shown <!-- r:aaa -->

## Same title

Second section's words.

- [ ] **Fold:** Two → shown <!-- r:bbb -->
`

func TestTwoSectionsWithOneTitleAreEachHeard(t *testing.T) {
	r := newRig(t, twoSame)
	r.start(StartOptions{})
	show := r.c.Tap("fold", "begin")
	wantSay(t, show, "First section's words.")
	show = r.c.Tap("fold", "next") // the first intro is heard; step one
	if show.Step != "aaa" {
		t.Fatalf("after the intro: %+v", show)
	}
	show = r.c.Tap("fold", "next") // leaves one; the second section's words
	wantSay(t, show, "Second section's words.")
	show = r.c.Tap("fold", "next")
	if show.Step != "bbb" {
		t.Fatalf("after the second intro: %+v", show)
	}
}

// The same two sections without opening words: each one's heading is said
// before its first step.
const twoSameBare = `# Game: review

## Same title

- [ ] **Fold:** One → shown <!-- r:aaa -->

## Same title

- [ ] **Fold:** Two → shown <!-- r:bbb -->
`

func TestTwoSectionsWithOneTitleAndNoProseAreEachHeard(t *testing.T) {
	r := newRig(t, twoSameBare)
	r.start(StartOptions{})
	show := r.c.Tap("fold", "begin")
	if show.Step != "aaa" || !strings.Contains(show.Say, "Same title") {
		t.Fatalf("the first section's heading is not said: %+v", show)
	}
	show = r.c.Tap("fold", "next")
	if show.Step != "bbb" || !strings.Contains(show.Say, "Same title") {
		t.Fatalf("the second section's heading is not said: %+v", show)
	}
	// Said once: coming back to it does not say it again.
	show = r.c.Tap("fold", "back")
	if show.Step != "aaa" || strings.Contains(show.Say, "Same title") {
		t.Fatalf("a heading already heard is said again: %+v", show)
	}
}

// Every "said once" key comes from one function, and no two spoken items
// share one: sections that share a title, titles that differ only by the
// characters the list is made of, and one section's intro, heading and
// by-hand group.
func TestHeardKeysAreUnique(t *testing.T) {
	r := newRig(t, `# Game: review

## A, B

- [ ] **Fold:** One → shown <!-- r:aaa -->

## A B

- [ ] **Fold:** Two → shown <!-- r:bbb -->

## A B

- [ ] **Fold:** Three → shown <!-- r:ccc -->

## A B#2

- [ ] **Fold:** Four → shown <!-- r:ddd -->
- [ ] **By hand:** Five → shown <!-- r:eee -->
`)
	r.start(StartOptions{})
	seen := map[string]string{}
	for _, id := range []string{"aaa", "bbb", "ccc", "ddd"} {
		step := r.c.list.Step(id)
		for _, prefix := range []string{heardIntro, heardHeading} {
			key := r.c.heardKeyOf(prefix, step)
			if strings.Contains(key[2:], ",") {
				t.Errorf("key %q holds a separator", key)
			}
			if other, dup := seen[key]; dup {
				t.Errorf("key %q names both %s and %s/%s", key, other, prefix, id)
			}
			seen[key] = prefix + "/" + id
		}
	}
	if len(seen) != 8 {
		t.Fatalf("keys: %v", seen)
	}
}

// What the real SpyderLink does with its device list, with a stand-in for
// spyder's HTTP surface under it: fakeLink has no cache, so it cannot say.
type fakeSpyder struct {
	mu      sync.Mutex
	devices []map[string]string
	fail    bool
	asked   atomic.Int64
	hold    chan struct{} // when set, an ask waits for it
}

func (f *fakeSpyder) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.URL.Path != "/api/v1/devices" {
		http.NotFound(w, req)
		return
	}
	f.asked.Add(1)
	f.mu.Lock()
	hold, fail := f.hold, f.fail
	devs := append([]map[string]string(nil), f.devices...)
	f.mu.Unlock()
	if hold != nil {
		<-hold
	}
	if fail {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	var text strings.Builder
	text.WriteString("[")
	for i, d := range devs {
		if i > 0 {
			text.WriteString(",")
		}
		fmt.Fprintf(&text, `{"uuid":%q,"name":%q,"alias":%q,"model":%q}`, d["uuid"], d["name"], d["alias"], d["model"])
	}
	text.WriteString("]")
	fmt.Fprintf(w, `{"content":[{"type":"text","text":%q}]}`, text.String())
}

func newSpyderLinkUnderTest(t *testing.T, f *fakeSpyder) (*SpyderLink, *time.Time) {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	l, err := NewSpyderLink(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Unix(1_800_000_000, 0)
	l.now = func() time.Time { return clock }
	l.credential = func() (string, error) { return "secret", nil }
	return l, &clock
}

func TestSpyderLinkFindsADeviceListedAfterTheListWasCached(t *testing.T) {
	f := &fakeSpyder{devices: []map[string]string{{"uuid": "uuid-fold", "name": "Fold", "alias": "fold", "model": "Z Fold"}}}
	l, clock := newSpyderLinkUnderTest(t, f)
	ctx := context.Background()

	// The phone is not on spyder's list yet: the list is cached, and the
	// phone is known by its id alone.
	if got := l.DeviceNames(ctx, "uuid-fold"); len(got) != 4 {
		t.Fatalf("the Fold: %v", got)
	}
	if got := l.DeviceNames(ctx, "uuid-pippa"); len(got) != 1 || got[0] != "uuid-pippa" {
		t.Fatalf("the unlisted phone: %v", got)
	}
	// Asked again at once, spyder is not asked again (bounded)...
	asked := f.asked.Load()
	l.DeviceNames(ctx, "uuid-pippa")
	l.DeviceNames(ctx, "uuid-pippa")
	if f.asked.Load() != asked {
		t.Fatalf("spyder asked %d more times inside the retry interval", f.asked.Load()-asked)
	}
	// ...a known device is not a reason to ask at all.
	*clock = clock.Add(namesRetry + time.Second)
	l.DeviceNames(ctx, "uuid-fold")
	if f.asked.Load() != asked {
		t.Fatal("a known device made the cached list be read again")
	}
	// The phone appears on spyder's list. It is found within the retry
	// interval, long before the cached list would have expired.
	f.mu.Lock()
	f.devices = append(f.devices, map[string]string{"uuid": "uuid-pippa", "name": "Pippa", "alias": "", "model": "iPad"})
	f.mu.Unlock()
	got := l.DeviceNames(ctx, "uuid-pippa")
	if f.asked.Load() != asked+1 || !contains(got, "pippa") {
		t.Fatalf("the phone after it was listed: %v (asked %d more times)", got, f.asked.Load()-asked)
	}
	// Found, it is cached like any other.
	*clock = clock.Add(namesRetry + time.Second)
	l.DeviceNames(ctx, "uuid-pippa")
	if f.asked.Load() != asked+1 {
		t.Fatal("a listed device was asked for again")
	}
}

func TestSpyderLinkKeepsItsListWhenSpyderDoesNotAnswer(t *testing.T) {
	f := &fakeSpyder{devices: []map[string]string{{"uuid": "uuid-fold", "name": "Fold"}}}
	l, clock := newSpyderLinkUnderTest(t, f)
	ctx := context.Background()
	l.DeviceNames(ctx, "uuid-fold")
	f.mu.Lock()
	f.fail = true
	f.mu.Unlock()
	*clock = clock.Add(namesTTL + time.Second) // expired
	if got := l.DeviceNames(ctx, "uuid-fold"); !contains(got, "fold") {
		t.Fatalf("a spyder that does not answer lost the Fold: %v", got)
	}
	// Not asked on every poll while it is down.
	asked := f.asked.Load()
	l.DeviceNames(ctx, "uuid-fold")
	l.DeviceNames(ctx, "uuid-other")
	if f.asked.Load() != asked {
		t.Fatal("a spyder that is not answering is asked on every poll")
	}
}

// Spyder's slow device list does not hold the lock: another lookup answers
// at once from what is known.
func TestSpyderLinkDoesNotHoldItsLockAcrossTheSlowCall(t *testing.T) {
	f := &fakeSpyder{devices: []map[string]string{{"uuid": "uuid-fold", "name": "Fold"}}, hold: make(chan struct{})}
	l, _ := newSpyderLinkUnderTest(t, f)
	ctx := context.Background()
	first := make(chan []string, 1)
	go func() { first <- l.DeviceNames(ctx, "uuid-fold") }()
	for f.asked.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	second := make(chan []string, 1)
	go func() { second <- l.DeviceNames(ctx, "uuid-pippa") }()
	select {
	case got := <-second:
		if len(got) != 1 {
			t.Fatalf("the lookup made while spyder was slow: %v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a lookup waits behind spyder's slow device list")
	}
	close(f.hold)
	if got := <-first; !contains(got, "fold") {
		t.Fatalf("the first lookup: %v", got)
	}
}

// The conductor attends a device that spyder lists only after the first
// look: with the real link's cache under it, not a fake without one.
func TestAttendFindsADeviceSpyderListsLate(t *testing.T) {
	r := newRig(t, sample)
	r.start(StartOptions{})
	f := &fakeSpyder{devices: []map[string]string{{"uuid": "uuid-other", "name": "Other"}}}
	l, clock := newSpyderLinkUnderTest(t, f)
	ctx := context.Background()
	if got := r.c.deviceFor(ctx, l, AppSession{Device: "uuid-fold"}); got != "" {
		t.Fatalf("an unlisted device is %q", got)
	}
	f.mu.Lock()
	f.devices = append(f.devices, map[string]string{"uuid": "uuid-fold", "name": "Fold", "alias": "fold"})
	f.mu.Unlock()
	*clock = clock.Add(namesRetry)
	if got := r.c.deviceFor(ctx, l, AppSession{Device: "uuid-fold"}); got != "fold" {
		t.Fatalf("the device once listed is %q", got)
	}
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func TestARunHasOneConductor(t *testing.T) {
	r := newRig(t, sample)
	r.start(StartOptions{})
	link := &fakeLink{session: "s1", names: func(id string) []string { return []string{"fold"} }}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.c.Conduct(ctx, link) }()
	link.waitFor(t, func(calls []fakeCall) bool { return len(calls) > 0 })

	// A second conductor is refused when it resumes, not when it first
	// conducts.
	_, err := Resume(r.store, r.cfg, "com.example.game", time.Now, r.logf)
	if err == nil || !strings.Contains(err.Error(), "already being conducted") {
		t.Fatalf("a second Resume of the open run = %v", err)
	}
	// Status reads without the lock, so it works while the run is conducted.
	st, err := Inspect(r.store, r.cfg, "com.example.game", time.Now, r.logf)
	if err != nil {
		t.Fatalf("Inspect while conducted: %v", err)
	}
	if !strings.Contains(st.Status(), "run ") {
		t.Fatalf("status: %q", st.Status())
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// With the first one gone the run can be resumed and conducted again,
	// and the lock is let go when that Conduct ends.
	for i := 0; i < 2; i++ {
		second, err := Resume(r.store, r.cfg, "com.example.game", time.Now, r.logf)
		if err != nil {
			t.Fatalf("Resume %d after the first stopped: %v", i, err)
		}
		ctx2, cancel2 := context.WithCancel(context.Background())
		cancel2()
		if err := second.Conduct(ctx2, link); err != nil {
			t.Fatalf("Conduct %d after the first stopped: %v", i, err)
		}
	}
}

// A conductor refused the run's lock has written nothing: no id stamped on
// the checklist, no row for a step it added.
func TestRefusedResumeWritesNothing(t *testing.T) {
	r := newRig(t, sample)
	r.start(StartOptions{})
	hold, err := r.store.lockRun(r.c.Run().ID, "com.example.game") // another process conducting
	if err != nil {
		t.Fatal(err)
	}
	defer hold()
	edited := r.file() + "- [ ] **Fold:** Added while it runs → shown\n"
	if err := os.WriteFile(r.path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	rowsBefore, err := r.store.Steps(r.c.Run().ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Resume(r.store, r.cfg, "com.example.game", time.Now, r.logf); err == nil || !strings.Contains(err.Error(), "already being conducted") {
		t.Fatalf("Resume while another process conducts = %v", err)
	}
	if got := r.file(); got != edited {
		t.Fatalf("the refused Resume wrote the checklist:\n%s", got)
	}
	rowsAfter, err := r.store.Steps(r.c.Run().ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rowsAfter) != len(rowsBefore) {
		t.Fatalf("the refused Resume wrote step rows: %d before, %d after", len(rowsBefore), len(rowsAfter))
	}
}

// A lock that fails for a reason other than "someone else holds it" says so,
// and does not call the run conducted by another process.
func TestRunLockReportsItsOwnFailure(t *testing.T) {
	r := newRig(t, sample)
	r.start(StartOptions{})
	was := flock
	flock = func(int, int) error { return syscall.EBADF }
	defer func() { flock = was }()
	_, err := r.store.lockRun(r.c.Run().ID, "com.example.game")
	if err == nil || strings.Contains(err.Error(), "already being conducted") || !errors.Is(err, syscall.EBADF) {
		t.Fatalf("a failing flock = %v", err)
	}
}

type fakeCall struct {
	method string
	params map[string]any
}

// fakeLink is one app session on one device. names says what spyder calls
// the device; it may say nothing useful until the device list has loaded.
type fakeLink struct {
	session string
	names   func(id string) []string
	device  string // spyder's id for the device; "" is dev-1
	dialIn  bool

	mu    sync.Mutex
	calls []fakeCall
}

func (l *fakeLink) Sessions(ctx context.Context, app string) ([]AppSession, error) {
	device := l.device
	if device == "" {
		device = "dev-1"
	}
	return []AppSession{{ID: l.session, Device: device, DialIn: l.dialIn}}, nil
}
func (l *fakeLink) Ready(ctx context.Context) error                     { return nil }
func (l *fakeLink) DeviceNames(ctx context.Context, id string) []string { return l.names(id) }
func (l *fakeLink) State(ctx context.Context, session string) (AppState, error) {
	return AppState{Boot: "boot-1", Run: 0}, nil
}
func (l *fakeLink) Call(ctx context.Context, session, method string, params map[string]any) (AppState, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, fakeCall{method, params})
	return AppState{Boot: "boot-1"}, nil
}

func (l *fakeLink) snapshot() []fakeCall {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]fakeCall(nil), l.calls...)
}

func (l *fakeLink) waitFor(t *testing.T, ok func([]fakeCall) bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if ok(l.snapshot()) {
			return
		}
	}
	t.Fatalf("never happened; calls: %v", l.snapshot())
}

func TestADeviceSpyderHadNotListedYetIsAttendedOnceItIs(t *testing.T) {
	r := newRig(t, sample)
	r.start(StartOptions{})
	var mu sync.Mutex
	loaded := false
	link := &fakeLink{session: "s1", names: func(id string) []string {
		mu.Lock()
		defer mu.Unlock()
		if loaded {
			return []string{"dev-1", "fold"}
		}
		return []string{"dev-1"} // what spyder answers before its devices load
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.c.Conduct(ctx, link) }()
	defer func() { cancel(); <-done }()

	// First seen as an unlisted device: told there is no run for it.
	link.waitFor(t, func(c []fakeCall) bool {
		return len(c) > 0 && c[0].method == "review_state" && c[0].params["run"] == 0
	})
	mu.Lock()
	loaded = true
	mu.Unlock()
	// Once the devices load it is the Fold, and shown the Fold's pill.
	runID := r.c.Run().ID
	link.waitFor(t, func(c []fakeCall) bool {
		for _, call := range c {
			if call.method == "review_state" && call.params["run"] == runID && strings.HasPrefix(call.params["pill"].(string), "Review · Fold") {
				return true
			}
		}
		return false
	})
}
