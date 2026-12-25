// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package review

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const sample = `# Small Game: review checklist

Read this first. It is not under a step.

| Platform | Install |
|---|---|
| Android | the test build |

## Pass 1: Fold (Pixel Fold, build 20)

Install the build on the Fold. Everything cross-platform is here.

- [ ] **Fold:** Open the game → the globe shows (T110: a code note) <!-- r:aaa -->
- [ ] **Fold:** Tap the gear → Settings opens <!-- r:bbb tap=gear -->
- [ ] **Fold:** Kill the app and relaunch → three placed <!-- r:ccc restart -->
- [ ] **Fold:** Check Settings, Apps → version ` + "`4.0.0`" + ` <!-- r:ddd away -->
- [ ] **Fold:** Airplane mode on → everything works <!-- r:eee by-hand -->
- [ ] **Fold:** Tap W offline → the browser cannot load <!-- r:fff by-hand -->
- [ ] **Fold:** A step that reads badly → fine <!-- r:ggg say="Say this instead" -->
- [ ] **Fold:** Compare both screens → same <!-- r:hhh on=fold,pippa -->

## Pass 2: Pippa (iPad) <!-- on=pippa -->

- [ ] **Pippa:** Buy with the sandbox account → the padlocks go <!-- r:ppp -->

## Pass 3: Other device <!-- on=iphone -->

Only for iPhone-only traits.

- [ ] **iPhone:** Look at the notch → nothing overlaps <!-- r:iii -->
`

var testDevices = []Device{
	{Name: "fold", Spyder: "Fold", Label: "Fold", Say: "the Fold"},
	{Name: "pippa", Spyder: "Pippa", Label: "Pippa", Say: "Pippa"},
	{Name: "iphone", Spyder: "iPhone", Label: "iPhone", Say: "an iPhone"},
}

type rig struct {
	t     *testing.T
	path  string
	store *Store
	cfg   Config
	c     *Conductor
	now   time.Time
	log   []string
}

func newRig(t *testing.T, text string) *rig {
	t.Helper()
	dir := t.TempDir()
	r := &rig{t: t, path: filepath.Join(dir, "review-checklist.md"), now: time.Unix(1_800_000_000, 0)}
	if err := os.WriteFile(r.path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(filepath.Join(dir, "review.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	r.store = store
	r.cfg = Config{Devices: testDevices, Checklists: map[string]string{"com.example.game": r.path}}
	return r
}

func (r *rig) logf(format string, args ...any) { r.log = append(r.log, format) }

func (r *rig) start(opt StartOptions) int {
	r.t.Helper()
	opt.App = "com.example.game"
	c, added, err := Start(r.store, r.cfg, opt, func() time.Time { return r.now }, r.logf)
	if err != nil {
		r.t.Fatal(err)
	}
	r.c = c
	return added
}

func (r *rig) file() string {
	r.t.Helper()
	raw, err := os.ReadFile(r.path)
	if err != nil {
		r.t.Fatal(err)
	}
	return string(raw)
}

func (r *rig) boxOf(id string) string {
	r.t.Helper()
	for _, line := range strings.Split(r.file(), "\n") {
		if strings.Contains(line, "r:"+id) {
			return line[strings.Index(line, "["):][:3]
		}
	}
	r.t.Fatalf("no line with r:%s", id)
	return ""
}

func wantSay(t *testing.T, show Show, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(show.Say, p) {
			t.Fatalf("spoken %q lacks %q", show.Say, p)
		}
	}
}

func TestParseReadsStepsScopesAndWords(t *testing.T) {
	c, err := ParseChecklist("x.md", []byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Steps) != 10 {
		t.Fatalf("steps = %d, want 10", len(c.Steps))
	}
	byID := map[string]Step{}
	for _, s := range c.Steps {
		byID[s.ID] = s
	}
	if !byID["ccc"].Restart || !byID["ddd"].Away || !byID["eee"].ByHand {
		t.Fatal("restart, away or by-hand was not read")
	}
	if byID["ggg"].Say != "Say this instead" {
		t.Fatalf("say = %q", byID["ggg"].Say)
	}
	if got := byID["hhh"].Devices; len(got) != 2 || got[0] != "fold" || got[1] != "pippa" {
		t.Fatalf("on=fold,pippa read as %v", got)
	}
	if got := byID["ppp"].Devices; len(got) != 1 || got[0] != "pippa" {
		t.Fatalf("a heading's on=pippa did not reach its step: %v", got)
	}
	if got := byID["iii"].Devices; len(got) != 1 || got[0] != "iphone" {
		t.Fatalf("the next heading's scope: %v", got)
	}
	if len(byID["aaa"].Devices) != 0 {
		t.Fatal("a step that names no device must name none: it is the first device's")
	}
	if c.Title != "Small Game: review checklist" {
		t.Fatalf("title = %q", c.Title)
	}
	sec := c.Sections[byID["aaa"].SectionLine]
	if sec.Title != "Pass 1: Fold (Pixel Fold, build 20)" || !strings.HasPrefix(sec.Prose, "Install the build") {
		t.Fatalf("section = %+v", sec)
	}
}

func TestParseRefusesDuplicateIdsAndUnknownWords(t *testing.T) {
	dup := "- [ ] a → b <!-- r:abc -->\n- [ ] c → d <!-- r:abc -->\n"
	_, err := ParseChecklist("x.md", []byte(dup))
	if err == nil || !strings.Contains(err.Error(), "x.md:2") || !strings.Contains(err.Error(), "also on line 1") {
		t.Fatalf("duplicate id: %v", err)
	}
	if _, err := ParseChecklist("x.md", []byte("- [ ] a → b <!-- r:abc wibble -->\n")); err == nil {
		t.Fatal("an unknown word must stop the run, not be skipped")
	}
	if _, err := ParseChecklist("x.md", []byte("- [ ] a → b <!-- r:a1 -->\n")); err == nil {
		t.Fatal("r:a1 is not an id")
	}
}

func TestStampAddsIdsAndChangesNothingElse(t *testing.T) {
	text := "# T\n\n- [ ] one → 1\n- [x] two → 2 <!-- tap=gear -->\n- [ ] three → 3 <!-- r:keep -->\n"
	r := newRig(t, text)
	if added := r.start(StartOptions{}); added != 2 {
		t.Fatalf("added = %d, want 2", added)
	}
	got := strings.Split(r.file(), "\n")
	want := strings.Split(text, "\n")
	if len(got) != len(want) {
		t.Fatalf("line count changed: %d → %d", len(want), len(got))
	}
	if !regexpMatch(`^- \[ \] one → 1 <!-- r:[a-z2-9]{3} -->$`, got[2]) {
		t.Fatalf("line 3 = %q", got[2])
	}
	if !regexpMatch(`^- \[x\] two → 2 <!-- r:[a-z2-9]{3} tap=gear -->$`, got[3]) {
		t.Fatalf("line 4 = %q", got[3])
	}
	if got[4] != want[4] || got[0] != want[0] {
		t.Fatal("a line that needed no id was changed")
	}
	// A second read finds nothing to add: ids are never minted twice.
	c, err := ReadChecklist(r.path)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := c.Stamp(); n != 0 {
		t.Fatalf("second stamp added %d", n)
	}
}

func regexpMatch(pattern, s string) bool {
	return regexpMust(pattern).MatchString(s)
}

func TestSpeakLeavesOutBracketsAndTheDeviceLabel(t *testing.T) {
	c, _ := ParseChecklist("x.md", []byte(sample))
	sp := c.Step("aaa").Speak(6, []string{"fold", "Fold"})
	if sp.Say != "Step 6. Open the game. You should see: the globe shows." {
		t.Fatalf("say = %q", sp.Say)
	}
	if sp.Caption != "Step 6. Open the game. You should see: the globe shows (T110: a code note)." {
		t.Fatalf("caption = %q", sp.Caption)
	}
	if sp.Short != "You should see: the globe shows." {
		t.Fatalf("short = %q", sp.Short)
	}
	if got := c.Step("ddd").Speak(1, nil).Say; !strings.Contains(got, "version 4.0.0.") {
		t.Fatalf("backticks are spoken as written: %q", got)
	}
	if got := c.Step("ggg").Speak(2, []string{"Fold"}).Say; got != "Step 2. Say this instead." {
		t.Fatalf("say= replaces the text: %q", got)
	}
}

func TestStartRefusesAnUnknownDevice(t *testing.T) {
	r := newRig(t, "- [ ] a → b <!-- r:abc on=watch -->\n")
	_, _, err := Start(r.store, r.cfg, StartOptions{App: "com.example.game"}, time.Now, r.logf)
	if err == nil || !strings.Contains(err.Error(), `unknown device "watch"`) || !strings.Contains(err.Error(), ":1:") {
		t.Fatalf("err = %v", err)
	}
	if run, _ := r.store.OpenRun("com.example.game"); run != nil {
		t.Fatal("a refused checklist must not leave a run open")
	}
}

func TestTheFoldWalksOnlyItsOwnSteps(t *testing.T) {
	r := newRig(t, sample)
	r.start(StartOptions{})

	idle := r.c.Attach("fold", true)
	if idle.Active || idle.Pill != "Review · Fold · 6 steps" {
		t.Fatalf("idle = %+v", idle)
	}
	// Tapping the pill starts it: the game, the device, the count, then the
	// section's opening words.
	show := r.c.Tap("fold", "begin")
	wantSay(t, show, "Review of Small Game, on the Fold. 6 steps.", "Pass 1: Fold.", "Install the build on the Fold.")
	if strings.Contains(show.Say, "Pixel Fold") {
		t.Fatalf("round brackets are not spoken: %q", show.Say)
	}
	show = r.c.Tap("fold", "next")
	if show.Step != "aaa" || show.Pill != "1/6" {
		t.Fatalf("first step = %+v", show)
	}
	wantSay(t, show, "Step 1. Open the game. You should see: the globe shows.")

	var said []string
	for i := 0; i < 20 && show.Pill != "Review · Fold · done"; i++ {
		show = r.c.Tap("fold", "next")
		said = append(said, show.Say)
	}
	all := strings.Join(said, "\n")
	for _, never := range []string{"sandbox", "notch", "Airplane mode", "Tap W offline"} {
		if strings.Contains(all, never) {
			t.Fatalf("the Fold was told %q: %s", never, all)
		}
	}
	// The by-hand group is announced once and not walked.
	if strings.Count(all, "Pass 1: Fold: 2 steps to do by hand.") != 1 {
		t.Fatalf("by-hand announcement: %s", all)
	}
	// The pass ends by saying what waits for the other devices.
	wantSay(t, show, "That was the last step for the Fold. 6 passed, 0 skipped.", "2 steps are left to do by hand.",
		"2 steps are for Pippa and 1 for an iPhone.")
}

func TestNextTicksTheLineAndBackThenSkipUnticksIt(t *testing.T) {
	r := newRig(t, sample)
	r.start(StartOptions{})
	r.c.Tap("fold", "begin")
	r.c.Tap("fold", "next") // the intro → step aaa
	if r.boxOf("aaa") != "[ ]" {
		t.Fatal("a step is not ticked on being reached")
	}
	show := r.c.Tap("fold", "next") // leaves aaa
	if r.boxOf("aaa") != "[x]" {
		t.Fatal("next did not tick the step's line")
	}
	if show.Step != "bbb" {
		t.Fatalf("after aaa comes %q", show.Step)
	}
	// Repeat changes nothing.
	if again := r.c.Tap("fold", "repeat"); again.Step != "bbb" || again.Say != show.Say {
		t.Fatalf("repeat = %+v", again)
	}
	// Back returns to the step before; its verdict stands until it is left again.
	if back := r.c.Tap("fold", "back"); back.Step != "aaa" {
		t.Fatalf("back = %+v", back)
	}
	if r.boxOf("aaa") != "[x]" {
		t.Fatal("back alone must not untick")
	}
	if show = r.c.Tap("fold", "skip"); show.Step != "bbb" {
		t.Fatalf("skip moved to %q", show.Step)
	}
	if r.boxOf("aaa") != "[ ]" {
		t.Fatal("a step left with skip stays unticked: the run takes its own tick off")
	}
	// Only the box changed anywhere in the file.
	if a, b := stripBoxes(r.file()), stripBoxes(sample); a != b {
		t.Fatalf("the writer changed more than a box:\n%s", a)
	}
}

func stripBoxes(s string) string {
	return strings.NewReplacer("[x]", "[ ]").Replace(s)
}

func TestSkippedStepsAreOfferedAgainAtTheEnd(t *testing.T) {
	r := newRig(t, sample)
	r.start(StartOptions{})
	r.c.Tap("fold", "begin")
	r.c.Tap("fold", "next")
	show := r.c.Tap("fold", "skip") // aaa skipped
	for show.Pill != "Review · Fold · done" {
		show = r.c.Tap("fold", "next")
	}
	wantSay(t, show, "5 passed, 1 skipped.", "Tap next to go through the skipped steps.")
	show = r.c.Tap("fold", "next")
	if show.Step != "aaa" {
		t.Fatalf("the skipped step was not offered again: %+v", show)
	}
	show = r.c.Tap("fold", "next")
	wantSay(t, show, "6 passed, 0 skipped.")
	if r.boxOf("aaa") != "[x]" {
		t.Fatal("the step passed at the second asking is ticked")
	}
}

func TestAStepForTwoDevicesIsTickedWhenBothPassIt(t *testing.T) {
	r := newRig(t, sample)
	r.start(StartOptions{})
	r.c.Tap("fold", "begin")
	show := r.c.Tap("fold", "next")
	for show.Pill != "Review · Fold · done" {
		show = r.c.Tap("fold", "next")
	}
	if r.boxOf("hhh") != "[ ]" {
		t.Fatal("on=fold,pippa is not ticked by the Fold alone")
	}
	// Pippa may start before or after: its pill names what is left.
	idle := r.c.Attach("pippa", true)
	if idle.Pill != "Review · Pippa · 2 steps" {
		t.Fatalf("pippa idle = %q", idle.Pill)
	}
	show = r.c.Tap("pippa", "begin")
	if show.Step != "hhh" {
		t.Fatalf("pippa starts at %+v", show)
	}
	r.c.Tap("pippa", "next")
	if r.boxOf("hhh") != "[x]" {
		t.Fatal("passed on both devices: ticked")
	}
}

func TestALaterPassNamesWhatTheFoldHasLeft(t *testing.T) {
	r := newRig(t, sample)
	r.start(StartOptions{})
	if got := r.c.Attach("pippa", true).Pill; got != "Review · Pippa · 2 steps · Fold has 6 left" {
		t.Fatalf("pill = %q", got)
	}
}

func TestADeviceNoStepNamesShowsNoPill(t *testing.T) {
	r := newRig(t, "## One\n\n- [ ] a → b <!-- r:abc -->\n")
	r.start(StartOptions{})
	if !r.c.Attach("pippa", true).None || !r.c.Attach("", true).None {
		t.Fatal("a device with no steps, or one the configuration does not list, shows no pill")
	}
	if r.c.Attach("fold", true).None {
		t.Fatal("the Fold has a step")
	}
}

func TestARestartKeepsThePlace(t *testing.T) {
	r := newRig(t, sample)
	r.start(StartOptions{})
	r.c.Tap("fold", "begin")
	r.c.Tap("fold", "next")
	r.c.Tap("fold", "next") // at bbb
	// The app is force-stopped and relaunched: a new process. The run is at
	// the same step, and the pill waits for a tap.
	idle := r.c.Attach("fold", true)
	if idle.Active || idle.Pill != "Review · Fold · step 2 of 6" {
		t.Fatalf("after a restart: %+v", idle)
	}
	show := r.c.Tap("fold", "begin")
	if show.Step != "bbb" {
		t.Fatalf("resumed at %+v", show)
	}
	wantSay(t, show, "Carrying on. Step 2.")
	// A new conductor on the same facts finds the same place.
	c2, err := Resume(r.store, r.cfg, "com.example.game", time.Now, r.logf)
	if err != nil {
		t.Fatal(err)
	}
	if got := c2.Attach("fold", false); got.Step != "bbb" || !got.Active {
		t.Fatalf("a restarted conductor: %+v", got)
	}
	// A step that asks for the restart carries on without a tap, with what
	// the reviewer should now see.
	show = c2.Tap("fold", "next")
	if show.Step != "ccc" {
		t.Fatalf("at %+v", show)
	}
	show = c2.Attach("fold", true)
	if !show.Active || show.Say != "You should see: three placed." {
		t.Fatalf("a restart step after the restart: %+v", show)
	}
}

func TestComingBackToTheAppRepeatsTheExpectation(t *testing.T) {
	r := newRig(t, sample)
	r.start(StartOptions{})
	r.c.Tap("fold", "begin")
	for show := r.c.Tap("fold", "next"); show.Step != "ddd"; show = r.c.Tap("fold", "next") {
	}
	show, ok := r.c.Return("fold")
	if !ok || show.Say != "You should see: version 4.0.0." {
		t.Fatalf("return = %+v %v", show, ok)
	}
	r.c.Tap("fold", "end")
	if _, ok := r.c.Return("fold"); ok {
		t.Fatal("a pass that is not walking says nothing on return")
	}
}

func TestEndLeavesTheWalkUntilThePillIsTappedAgain(t *testing.T) {
	r := newRig(t, sample)
	r.start(StartOptions{})
	r.c.Tap("fold", "begin")
	r.c.Tap("fold", "next")
	idle := r.c.Tap("fold", "end")
	if idle.Active || idle.Pill != "Review · Fold · step 1 of 6" {
		t.Fatalf("end = %+v", idle)
	}
	if got := r.c.Tap("fold", "next"); got.Active {
		t.Fatal("a button from a pill that is not walking must not move the review")
	}
	if r.boxOf("aaa") != "[ ]" {
		t.Fatal("nothing was passed")
	}
}

func TestABoxTickedByHandIsReadAsPassedAndNotWalked(t *testing.T) {
	r := newRig(t, strings.Replace(sample, "- [ ] **Fold:** Tap the gear", "- [x] **Fold:** Tap the gear", 1))
	r.start(StartOptions{})
	if got := r.c.Attach("fold", true).Pill; got != "Review · Fold · 5 steps" {
		t.Fatalf("pill = %q", got)
	}
	// Ticked in an editor during the run: read at the next look.
	r.c.Tap("fold", "begin")
	text := strings.Replace(r.file(), "- [ ] **Fold:** Kill the app", "- [x] **Fold:** Kill the app", 1)
	if err := os.WriteFile(r.path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	r.c.Sync()
	show := r.c.Tap("fold", "next") // intro → aaa
	show = r.c.Tap("fold", "next")  // aaa → ddd: bbb and ccc are ticked by hand
	if show.Step != "ddd" {
		t.Fatalf("after aaa comes %q, want ddd", show.Step)
	}
	if r.boxOf("bbb") != "[x]" || r.boxOf("ccc") != "[x]" {
		t.Fatal("a hand tick is never taken off")
	}
}

func TestFreshClearsTheBoxes(t *testing.T) {
	r := newRig(t, strings.Replace(sample, "- [ ] **Fold:** Tap the gear", "- [x] **Fold:** Tap the gear", 1))
	r.start(StartOptions{Fresh: true})
	if r.boxOf("bbb") != "[ ]" {
		t.Fatal("--fresh clears the boxes")
	}
	if got := r.c.Attach("fold", true).Pill; got != "Review · Fold · 6 steps" {
		t.Fatalf("pill = %q", got)
	}
}

func TestATickThatCannotBeWrittenIsOwedAndWrittenLater(t *testing.T) {
	r := newRig(t, sample)
	r.start(StartOptions{})
	r.c.Tap("fold", "begin")
	r.c.Tap("fold", "next")
	moved := r.path + ".away"
	if err := os.Rename(r.path, moved); err != nil {
		t.Fatal(err)
	}
	show := r.c.Tap("fold", "next") // leaves aaa; the file is gone
	if show.Step != "bbb" {
		t.Fatalf("the walk goes on without the file: %+v", show)
	}
	if p := r.c.Problem(); !strings.Contains(p, "1 ticks not written") || !strings.Contains(p, "not found") {
		t.Fatalf("problem = %q", p)
	}
	if err := os.Rename(moved, r.path); err != nil {
		t.Fatal(err)
	}
	r.c.Sync()
	if r.boxOf("aaa") != "[x]" {
		t.Fatal("the owed tick was not written when the file came back")
	}
	if p := r.c.Problem(); p != "" {
		t.Fatalf("problem still %q", p)
	}
}

func TestAStepDeletedUnderThePassIsSaidSo(t *testing.T) {
	r := newRig(t, sample)
	r.start(StartOptions{})
	r.c.Tap("fold", "begin")
	r.c.Tap("fold", "next") // at aaa
	var kept []string
	for _, line := range strings.Split(r.file(), "\n") {
		if !strings.Contains(line, "r:aaa") {
			kept = append(kept, line)
		}
	}
	if err := os.WriteFile(r.path, []byte(strings.Join(kept, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	r.c.Sync()
	show := r.c.Tap("fold", "repeat")
	wantSay(t, show, "That step was removed.", "Tap the gear")
}

func TestOneOpenRunPerApp(t *testing.T) {
	r := newRig(t, sample)
	r.start(StartOptions{})
	if _, _, err := Start(r.store, r.cfg, StartOptions{App: "com.example.game"}, time.Now, r.logf); err == nil {
		t.Fatal("a second run while one is open")
	}
	if err := r.store.CloseRun(r.c.Run().ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Start(r.store, r.cfg, StartOptions{App: "com.example.game"}, time.Now, r.logf); err != nil {
		t.Fatalf("a new run after the old one closed: %v", err)
	}
}

func regexpMust(p string) interface{ MatchString(string) bool } { return regexp.MustCompile(p) }
