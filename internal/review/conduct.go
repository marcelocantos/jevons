// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package review

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

// Device is one device of a review, as the configuration names it. The
// order of the devices is the order of the passes, and the first is the
// device a step is done on when it names none.
type Device struct {
	// Name is the word a checklist uses: on=pippa.
	Name string `json:"name"`
	// Spyder is the device as spyder knows it: its alias, name, model or id.
	Spyder string `json:"spyder"`
	// Tailnet is the device's name on the tailnet, its first label
	// ("pixel-fold"). A build the reviewer opens by hand connects to
	// spyder over the tailnet by itself, and spyder then knows the device by
	// this name alone.
	Tailnet string `json:"tailnet,omitempty"`
	// Label is the name on the pill ("Fold"); Say is the name in a spoken
	// sentence ("the Fold", "an iPhone"). Both default from Name.
	Label string `json:"label,omitempty"`
	Say   string `json:"say,omitempty"`
}

// Config is the "review" object of Jevons' configuration.
type Config struct {
	Devices    []Device          `json:"devices"`
	Checklists map[string]string `json:"checklists,omitempty"`
	// Names are the games' names as spoken, by app id. Without one the
	// checklist's title up to its first colon is used.
	Names map[string]string `json:"names,omitempty"`
}

func (d Device) label() string {
	if d.Label != "" {
		return d.Label
	}
	if d.Name == "" {
		return ""
	}
	return strings.ToUpper(d.Name[:1]) + d.Name[1:]
}

func (d Device) say() string {
	if d.Say != "" {
		return d.Say
	}
	return d.label()
}

// Show is what a device should show and say now.
type Show struct {
	// None: this device has no part in the run; it shows no pill.
	None bool
	// Active: the reviewer is walking the checklist on this device.
	Active  bool
	Pill    string
	Say     string
	Caption string
	// Step is the step being spoken, for the log; empty for other stops.
	Step string
}

// stop is one place a pass can stand at.
type stop struct {
	kind  string
	step  *Step // the step; for an intro or a by-hand group, its first step
	n     int   // a step's number in the pass
	count int   // a by-hand group's size
}

// Conductor holds one run's place for every device. It is told what
// happened (a device attached, a button was tapped, the file changed) and
// answers with what the device should show. It does no input or output of
// its own beyond the facts and the checklist file.
type Conductor struct {
	mu    sync.Mutex
	cfg   Config
	run   *Run
	store *Store
	list  *Checklist
	facts map[string]map[string]StepFact
	now   func() time.Time
	// fileStamp is the checklist's size and time when it was last read.
	fileStamp string
	// Problem is why the file and the facts disagree, when they do: "3
	// ticks not written: docs/review-checklist.md not found". Empty when
	// they agree.
	problem string
	logf    func(format string, args ...any)
	// rereads is how deep reconcile is in reading the file again after a
	// save landed under its write.
	rereads int
	// release gives up the run's lock, which Resume took before it wrote
	// anything; Conduct takes it over and Release returns it. Nil when the
	// conductor holds no lock.
	release func()
}

// StartOptions are how a run is opened.
type StartOptions struct {
	App string
	// Fresh clears every box before the run; without it the run carries on
	// from the file as it stands.
	Fresh bool
}

// Start opens a run of app's checklist: it stamps ids on the steps that
// lack one, refuses a checklist that names a device the configuration does
// not, and records every step. It returns the conductor and how many ids it
// added.
func Start(store *Store, cfg Config, opt StartOptions, now func() time.Time, logf func(string, ...any)) (*Conductor, int, error) {
	path := cfg.Checklists[opt.App]
	if path == "" {
		return nil, 0, fmt.Errorf("review: no checklist is configured for %s", opt.App)
	}
	if len(cfg.Devices) == 0 {
		return nil, 0, errors.New("review: no devices are configured")
	}
	if open, err := store.OpenRun(opt.App); err != nil {
		return nil, 0, err
	} else if open != nil {
		return nil, 0, fmt.Errorf("review: run %d of %s is still open; carry on with `jevons review conduct %s` or close it", open.ID, opt.App, opt.App)
	}
	list, added, err := prepare(path, cfg, opt.Fresh)
	if err != nil {
		return nil, 0, err
	}
	run, err := store.NewRun(opt.App, path, now())
	if err != nil {
		return nil, 0, err
	}
	c := &Conductor{cfg: cfg, run: run, store: store, now: now, logf: logf}
	if err := c.adopt(list); err != nil {
		return nil, 0, err
	}
	return c, added, nil
}

// Resume returns the conductor of app's open run. It takes the run's lock
// before it writes anything (ids stamped on the checklist, rows for the
// steps), so a second `jevons review conduct` of a run being conducted is
// refused before it has changed a thing. The conductor holds the lock until
// Conduct has run (Conduct takes it over) or Release is called.
func Resume(store *Store, cfg Config, app string, now func() time.Time, logf func(string, ...any)) (*Conductor, error) {
	run, err := store.OpenRun(app)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, fmt.Errorf("review: %s has no open run; start one with `jevons review start %s`", app, app)
	}
	if len(cfg.Devices) == 0 {
		return nil, errors.New("review: no devices are configured")
	}
	release, err := store.lockRun(run.ID, app)
	if err != nil {
		return nil, err
	}
	c := &Conductor{cfg: cfg, run: run, store: store, now: now, logf: logf, release: release}
	// Steps added while the command was stopped get their ids written to the
	// file now, as Start and reload do: the verdicts about to be recorded
	// under them must be findable by the next run of the command.
	list, _, err := prepare(run.Checklist, cfg, false)
	if err != nil {
		release()
		return nil, err
	}
	if err := c.adopt(list); err != nil {
		release()
		return nil, err
	}
	return c, nil
}

// Release gives up the run's lock if the conductor still holds it. It is
// safe to call more than once, and after Conduct.
func (c *Conductor) Release() {
	if c.release != nil {
		c.release()
		c.release = nil
	}
}

// Inspect returns a conductor of app's open run that only reads: the
// checklist as it stands and the facts as recorded, for Status. It writes
// nothing and takes no lock, so it works while another process conducts
// the run.
func Inspect(store *Store, cfg Config, app string, now func() time.Time, logf func(string, ...any)) (*Conductor, error) {
	run, err := store.OpenRun(app)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, fmt.Errorf("review: %s has no open run; start one with `jevons review start %s`", app, app)
	}
	if len(cfg.Devices) == 0 {
		return nil, errors.New("review: no devices are configured")
	}
	list, err := ReadChecklist(run.Checklist)
	if err != nil {
		return nil, err
	}
	facts, err := store.Steps(run.ID)
	if err != nil {
		return nil, err
	}
	return &Conductor{cfg: cfg, run: run, store: store, now: now, logf: logf, list: list, facts: facts, fileStamp: stampOf(list.Path)}, nil
}

// publishTries is how many times a whole-file publish reads the checklist
// again after finding it changed under it.
const publishTries = 5

// prepare reads path as a run would, refuses what a run would refuse, adds
// the ids that are missing (and, with fresh, clears every box) and writes
// the file if that changed it. If the file changes between the read and the
// rename it reads the new text and does it all again on that, so another
// writer's edit is never overwritten. It returns the checklist as written
// and how many ids it added.
func prepare(path string, cfg Config, fresh bool) (*Checklist, int, error) {
	for try := 0; try < publishTries; try++ {
		list, err := ReadChecklist(path)
		if err != nil {
			return nil, 0, err
		}
		if err := checkDevices(list, cfg); err != nil {
			return nil, 0, err
		}
		added, err := list.Stamp()
		if err != nil {
			return nil, 0, err
		}
		if fresh {
			for _, s := range list.Steps {
				list.SetBox(s.ID, false)
			}
		}
		if added == 0 && !fresh {
			return list, 0, nil
		}
		if err := list.Write(); err != nil {
			if errors.Is(err, ErrChanged) {
				continue
			}
			return nil, 0, fmt.Errorf("review: the checklist cannot be written: %w", err)
		}
		return list, added, nil
	}
	return nil, 0, fmt.Errorf("review: %s keeps changing while ids are written to it; try again", path)
}

func checkDevices(list *Checklist, cfg Config) error {
	known := map[string]bool{}
	for _, d := range cfg.Devices {
		known[d.Name] = true
	}
	for _, s := range list.Steps {
		for _, d := range s.Devices {
			if !known[d] {
				return &ParseError{list.Path, s.Line, fmt.Sprintf("the checklist names an unknown device %q", d)}
			}
		}
	}
	return nil
}

// Run is the run being conducted.
func (c *Conductor) Run() Run { return *c.run }

// Problem is why ticks are not in the file, or "".
func (c *Conductor) Problem() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.problem
}

func (c *Conductor) first() string { return c.cfg.Devices[0].Name }

func (c *Conductor) device(name string) (Device, bool) {
	for _, d := range c.cfg.Devices {
		if d.Name == name {
			return d, true
		}
	}
	return Device{}, false
}

func (c *Conductor) deviceNames() []string {
	var out []string
	for _, d := range c.cfg.Devices {
		out = append(out, d.Name, d.label())
	}
	return out
}

// adopt takes a freshly read checklist as the current one: every step gets
// its rows, and the facts and the file are brought to agree.
func (c *Conductor) adopt(list *Checklist) error {
	for _, s := range list.Steps {
		if s.ID == "" {
			continue
		}
		verdict := VerdictNone
		if s.ByHand {
			verdict = VerdictByHand
		}
		for _, d := range s.DevicesOf(c.first()) {
			if err := c.store.Ensure(c.run.ID, s.ID, d, s.Section, s.Ord, verdict); err != nil {
				return err
			}
		}
	}
	c.list = list
	c.fileStamp = stampOf(list.Path)
	return c.reconcile()
}

func stampOf(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return "missing"
	}
	return fmt.Sprintf("%d/%d", info.Size(), info.ModTime().UnixNano())
}

// Sync reads the checklist again if it changed, and brings the file and the
// facts to agree. The conductor's loop calls it; it is cheap when nothing
// changed and nothing is owed.
func (c *Conductor) Sync() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if stampOf(c.list.Path) == c.fileStamp && c.problem == "" {
		return
	}
	c.reload()
}

// settle brings the file and the facts to agree after a verdict changed.
// The file is read again first if anyone else wrote it, so this writer's
// edit never undoes theirs.
func (c *Conductor) settle() {
	if stampOf(c.list.Path) != c.fileStamp {
		c.reload()
		return
	}
	if err := c.reconcile(); err != nil {
		c.logf("review: %v", err)
	}
}

// reload reads the file, and keeps the last good checklist when the file
// cannot be read or has become one a run would not start on.
func (c *Conductor) reload() {
	list, _, err := prepare(c.list.Path, c.cfg, false)
	if err != nil {
		// The verdicts are facts whether or not the file can be read:
		// count what is owed against them as they now stand.
		if facts, ferr := c.store.Steps(c.run.ID); ferr == nil {
			c.facts = facts
		}
		c.setProblem(c.owed(), err)
		c.fileStamp = stampOf(c.list.Path)
		return
	}
	if err := c.adopt(list); err != nil {
		c.setProblem(c.owed(), err)
	}
}

func (c *Conductor) setProblem(owed int, err error) {
	why := err.Error()
	if errors.Is(err, os.ErrNotExist) {
		why = c.list.Path + " not found"
	}
	msg := fmt.Sprintf("%d ticks not written: %s", owed, why)
	if msg != c.problem {
		c.problem = msg
		c.logf("review: %s", msg)
	}
}

// want is whether a step's box should read [x]: it has passed on every
// device it names.
func (c *Conductor) want(s *Step) bool {
	for _, d := range s.DevicesOf(c.first()) {
		if c.facts[s.ID][d].Verdict != VerdictPassed {
			return false
		}
	}
	return true
}

// owed counts the boxes that differ from the facts, by the last good read.
func (c *Conductor) owed() int {
	n := 0
	for i := range c.list.Steps {
		s := &c.list.Steps[i]
		if s.ID != "" && c.want(s) != s.Checked {
			n++
		}
	}
	return n
}

// reconcile is the tick writer. A tick is a fact about the file: a step's
// line shows [x] exactly when its verdict is "passed" on every device it
// names. A box that differs is edited; a box somebody ticked by hand is
// read as passed. A write that fails leaves the file different, so the
// next call tries again: there is no retry counter.
func (c *Conductor) reconcile() error {
	facts, err := c.store.Steps(c.run.ID)
	if err != nil {
		return err
	}
	c.facts = facts
	type edit struct {
		id string
		to bool
	}
	var edits []edit
	for i := range c.list.Steps {
		s := &c.list.Steps[i]
		if s.ID == "" {
			continue
		}
		want := c.want(s)
		if want == s.Checked {
			continue
		}
		byRun := false
		for _, f := range facts[s.ID] {
			byRun = byRun || f.TickedByRun
		}
		switch {
		case want:
			edits = append(edits, edit{s.ID, true})
		case byRun:
			// The reviewer went back and left the step another way: the
			// tick this run wrote comes off.
			edits = append(edits, edit{s.ID, false})
		default:
			// Ticked by hand, in Vellum or an editor: it passed.
			for _, d := range s.DevicesOf(c.first()) {
				if err := c.store.SetVerdict(c.run.ID, s.ID, d, VerdictPassed, false, c.now()); err != nil {
					return err
				}
			}
		}
	}
	if len(edits) > 0 {
		for _, e := range edits {
			c.list.SetBox(e.id, e.to)
		}
		if err := c.list.Write(); err != nil {
			// The file still differs, so the next call sees it and tries
			// again.
			for _, e := range edits {
				c.list.SetBox(e.id, !e.to)
			}
			if errors.Is(err, ErrChanged) && c.rereads < publishTries {
				// Somebody saved the file since it was read. Read what is
				// there now; adopting it works the edits out again from
				// the facts and applies them to that text.
				c.rereads++
				defer func() { c.rereads-- }()
				c.reload()
				return nil
			}
			c.setProblem(len(edits), err)
			return nil
		}
		for _, e := range edits {
			if err := c.store.SetTicked(c.run.ID, e.id, e.to); err != nil {
				return err
			}
		}
		c.fileStamp = stampOf(c.list.Path)
	}
	if c.problem != "" {
		c.logf("review: the checklist's ticks are written again")
		c.problem = ""
	}
	if c.facts, err = c.store.Steps(c.run.ID); err != nil {
		return err
	}
	return nil
}

// ── a device's pass ────────────────────────────────────────────────

// stops is the pass of one device: its steps in the file's order, a
// section's opening words before its first step when it has any, and one
// stop for each group of steps to do by hand. A step whose box was already
// ticked when the run read it is not walked again.
func (c *Conductor) stops(device string, p Place) []stop {
	var out []stop
	n := 0
	lastSection := -1
	var group *stop
	for i := range c.list.Steps {
		s := &c.list.Steps[i]
		if s.ID == "" || !s.On(device, c.first()) {
			continue
		}
		f := c.facts[s.ID][device]
		if s.ByHand {
			if s.Checked {
				continue
			}
			if group != nil && group.step.SectionLine == s.SectionLine {
				group.count++
				continue
			}
			out = append(out, stop{kind: KindByHand, step: s, count: 1})
			group = &out[len(out)-1]
			continue
		}
		group = nil
		if f.Verdict == VerdictPassed && !f.Decided {
			continue
		}
		if s.SectionLine != lastSection {
			lastSection = s.SectionLine
			if sec := c.list.Sections[s.SectionLine]; sec.Prose != "" && c.sectionIsFor(sec, device) {
				out = append(out, stop{kind: KindIntro, step: s})
			}
		}
		n++
		out = append(out, stop{kind: KindStep, step: s, n: n})
	}
	// An intro or a by-hand group is heard once: after that it is not a
	// place to stand, unless the pass is standing there now.
	kept := out[:0]
	for _, st := range out {
		if st.kind != KindStep && c.heard(p, st) && !(p.Kind == st.kind && p.Step == st.step.ID) {
			continue
		}
		kept = append(kept, st)
	}
	return append(kept, stop{kind: KindDone})
}

// Heard-key prefixes: what kind of spoken item a key names.
const (
	heardIntro   = "i" // a section's opening words
	heardHeading = "s" // a section's heading, said before its first step when it has no opening words
	heardByHand  = "b" // a group of steps to do by hand
)

// keyEscape keeps the separators of the heard list (",") and of a repeated
// title ("#") out of the text a key is made from, so that two different
// titles cannot make one key.
var keyEscape = strings.NewReplacer("%", "%25", ",", "%2C", "#", "%23")

// heardKeyOf is the one place a "said once" key is made. Whatever the
// conductor says once (a section's opening words, a section's bare heading,
// a by-hand group) is known by the key this returns, and no two spoken
// items have the same one: a section is known by its title and, when
// another section above it has the same title, by which of them it is
// ("Title#2"), whether or not it has opening words; a by-hand group is
// known by its first step's id. The title outlives the section's first step
// and does not move when lines are added above it.
func (c *Conductor) heardKeyOf(prefix string, s *Step) string {
	if prefix == heardByHand {
		return prefix + ":" + keyEscape.Replace(s.ID)
	}
	line := s.SectionLine
	title := c.list.Sections[line].Title
	key := prefix + ":" + keyEscape.Replace(title)
	nth := 1
	for l, sec := range c.list.Sections {
		if l < line && sec.Title == title {
			nth++
		}
	}
	if nth > 1 {
		key += fmt.Sprintf("#%d", nth)
	}
	return key
}

// heardKey names a stop that is heard once.
func (c *Conductor) heardKey(st stop) string {
	if st.kind == KindIntro {
		return c.heardKeyOf(heardIntro, st.step)
	}
	return c.heardKeyOf(heardByHand, st.step)
}

// hasHeard reports whether a place's heard list holds key; hear adds it.
func hasHeard(heard, key string) bool {
	return strings.Contains(","+heard+",", ","+key+",")
}

func (p *Place) hear(key string) {
	if !hasHeard(p.Heard, key) {
		p.Heard = strings.TrimPrefix(p.Heard+","+key, ",")
	}
}

// sectionIsFor reports whether a section's heading puts it on device.
func (c *Conductor) sectionIsFor(sec Section, device string) bool {
	if len(sec.Devices) == 0 {
		return device == c.first()
	}
	for _, d := range sec.Devices {
		if d == device {
			return true
		}
	}
	return false
}

func (c *Conductor) heard(p Place, st stop) bool {
	return hasHeard(p.Heard, c.heardKey(st))
}

func total(stops []stop) int {
	n := 0
	for _, st := range stops {
		if st.kind == KindStep {
			n++
		}
	}
	return n
}

// left counts the steps of a pass that have not passed.
func (c *Conductor) left(device string) int {
	n := 0
	for _, st := range c.stops(device, Place{}) {
		if st.kind == KindStep && c.facts[st.step.ID][device].Verdict != VerdictPassed {
			n++
		}
	}
	return n
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// index finds where the pass stands among its stops; -1 when the step it
// stood at is gone from the pass (deleted, or ticked by hand).
func index(stops []stop, p Place) int {
	for i, st := range stops {
		if st.kind != p.Kind {
			continue
		}
		if st.kind == KindDone || st.step.ID == p.Step {
			return i
		}
	}
	return -1
}

// settled reports whether a stop is one the forward walk steps over: a
// step already left with "next".
func (c *Conductor) settled(device string, st stop) bool {
	if st.kind != KindStep {
		return false
	}
	v := c.facts[st.step.ID][device].Verdict
	return v == VerdictPassed || v == VerdictFinding
}

// forward is the first stop after i that the walk stops at.
func (c *Conductor) forward(device string, stops []stop, i int, only string) int {
	for j := i + 1; j < len(stops); j++ {
		st := stops[j]
		if st.kind == KindDone {
			return j
		}
		if only != "" {
			if st.kind == KindStep && c.facts[st.step.ID][device].Verdict == only {
				return j
			}
			continue
		}
		if !c.settled(device, st) {
			return j
		}
	}
	return len(stops) - 1
}

// idlePill is what the pill says while nobody is walking the pass.
func (c *Conductor) idlePill(dev Device, stops []stop, p Place, began bool) string {
	n := total(stops)
	base := "Review \u00b7 " + dev.label()
	switch {
	case !began:
		base += " \u00b7 " + plural(n, "step", "steps")
		// The order of the passes is advice, not a lock: an earlier
		// device with steps left is named, and a tap starts this pass
		// anyway.
		for _, d := range c.cfg.Devices {
			if d.Name == dev.Name {
				break
			}
			if l := c.left(d.Name); l > 0 {
				base += fmt.Sprintf(" \u00b7 %s has %d left", d.label(), l)
				break
			}
		}
	case p.Kind == KindDone:
		base += " \u00b7 done"
	default:
		if i := index(stops, p); i >= 0 {
			for j := i; j < len(stops); j++ {
				if stops[j].kind == KindStep {
					return fmt.Sprintf("%s \u00b7 step %d of %d", base, stops[j].n, n)
				}
			}
		}
		base += " \u00b7 " + plural(n, "step", "steps")
	}
	return base
}

// speak words the stop a pass stands at.
func (c *Conductor) speak(dev Device, stops []stop, i int, p *Place, short bool) Show {
	st := stops[i]
	n := total(stops)
	show := Show{Active: true}
	pillAt := func(k int) string { return fmt.Sprintf("%d/%d", k, n) }
	switch st.kind {
	case KindIntro:
		sec := c.list.Sections[st.step.SectionLine]
		show.Caption = sentence(sec.Title) + " " + sec.Prose
		show.Say = sentence(unbracket(sec.Title)) + " " + unbracket(sec.Prose)
		show.Pill = pillAt(stops[i+1].n - 1)
	case KindByHand:
		sec := c.list.Sections[st.step.SectionLine]
		line := fmt.Sprintf("%s to do by hand.", plural(st.count, "step", "steps"))
		show.Caption = strings.TrimRight(sentence(sec.Title), ".") + ": " + line
		show.Say = strings.TrimRight(sentence(unbracket(sec.Title)), ".") + ": " + line
		k := 0
		for j := i; j < len(stops); j++ {
			if stops[j].kind == KindStep {
				k = stops[j].n - 1
				break
			}
			k = n
		}
		show.Pill = pillAt(k)
	case KindStep:
		sp := st.step.Speak(st.n, c.deviceNames())
		show.Step = st.step.ID
		show.Pill = pillAt(st.n)
		show.Caption = sp.Caption
		show.Say = sp.Say
		if short {
			show.Say = sp.Short
		}
		// A section with no opening words still has its heading said,
		// once, before its first step.
		sec := c.list.Sections[st.step.SectionLine]
		if key := c.heardKeyOf(heardHeading, st.step); !short && sec.Prose == "" && sec.Title != "" && c.sectionIsFor(sec, dev.Name) &&
			!hasHeard(p.Heard, key) && firstOfSection(stops, i) {
			show.Say = sentence(unbracket(sec.Title)) + " " + show.Say
			show.Caption = sentence(sec.Title) + " " + show.Caption
			p.hear(key)
		}
	case KindDone:
		show.Pill = "Review \u00b7 " + dev.label() + " \u00b7 done"
		show.Say = c.summary(dev, stops)
		show.Caption = show.Say
	}
	return show
}

func firstOfSection(stops []stop, i int) bool {
	for j := i - 1; j >= 0; j-- {
		if stops[j].kind == KindStep {
			return stops[j].step.SectionLine != stops[i].step.SectionLine
		}
	}
	return true
}

// summary is what a device says after the last step of its pass.
func (c *Conductor) summary(dev Device, stops []stop) string {
	passed, findings, skipped, byHand := 0, 0, 0, 0
	for _, st := range stops {
		switch st.kind {
		case KindStep:
			switch c.facts[st.step.ID][dev.Name].Verdict {
			case VerdictPassed:
				passed++
			case VerdictFinding:
				findings++
			case VerdictSkipped:
				skipped++
			}
		}
	}
	for i := range c.list.Steps {
		s := &c.list.Steps[i]
		if s.ByHand && !s.Checked && s.On(dev.Name, c.first()) {
			byHand++
		}
	}
	parts := []string{fmt.Sprintf("%d passed", passed)}
	if findings > 0 {
		parts = append(parts, fmt.Sprintf("%d with findings", findings))
	}
	parts = append(parts, fmt.Sprintf("%d skipped", skipped))
	out := fmt.Sprintf("That was the last step for %s. %s.", dev.say(), strings.Join(parts, ", "))
	if skipped > 0 {
		out += " Tap next to go through the skipped steps."
	}
	if byHand > 0 {
		out += fmt.Sprintf(" %s left to do by hand.", plural(byHand, "step is", "steps are"))
	}
	var others []string
	for _, d := range c.cfg.Devices {
		if d.Name == dev.Name {
			continue
		}
		if l := c.left(d.Name); l > 0 {
			if len(others) == 0 {
				others = append(others, fmt.Sprintf("%s for %s", plural(l, "step is", "steps are"), d.say()))
			} else {
				others = append(others, fmt.Sprintf("%d for %s", l, d.say()))
			}
		}
	}
	if len(others) > 0 {
		out += " " + strings.Join(others, " and ") + "."
	}
	return out
}

// Attach answers a device that has just been seen: what it should show.
// restarted says the app is a new process that knows nothing of the run.
func (c *Conductor) Attach(device string, restarted bool) Show {
	c.mu.Lock()
	defer c.mu.Unlock()
	dev, ok := c.device(device)
	if !ok {
		return Show{None: true}
	}
	p, began, err := c.store.PlaceOf(c.run.ID, device)
	if err != nil {
		c.logf("review: %v", err)
	}
	stops := c.stops(device, p)
	if total(stops) == 0 && len(stops) == 1 {
		return Show{None: true} // no step names this device: no pill
	}
	if !began || !p.Walking {
		return Show{Pill: c.idlePill(dev, stops, p, began)}
	}
	i := index(stops, p)
	if i < 0 {
		return c.moved(dev, stops, &p)
	}
	if restarted {
		st := stops[i]
		if st.kind == KindStep {
			if err := c.store.NoteRestart(c.run.ID, st.step.ID, device); err != nil {
				c.logf("review: %v", err)
			}
		}
		if st.kind != KindStep || !st.step.Restart {
			// The app died in a step that did not ask for it. The place
			// is kept; the pill waits for a tap.
			p.Walking = false
			c.setPlace(device, p)
			return Show{Pill: c.idlePill(dev, stops, p, true)}
		}
		// The step asked for the restart: carry on without a tap, with
		// what the reviewer should now see.
		show := c.speak(dev, stops, i, &p, true)
		c.setPlace(device, p)
		return show
	}
	show := c.speak(dev, stops, i, &p, false)
	c.setPlace(device, p)
	return show
}

// Return answers a device whose app was away (a step that sends the
// reviewer to system Settings or the browser) and has come back: the step
// again, in short form.
func (c *Conductor) Return(device string) (Show, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	dev, ok := c.device(device)
	if !ok {
		return Show{}, false
	}
	p, began, _ := c.store.PlaceOf(c.run.ID, device)
	if !began || !p.Walking {
		return Show{}, false
	}
	stops := c.stops(device, p)
	i := index(stops, p)
	if i < 0 || stops[i].kind != KindStep {
		return Show{}, false
	}
	return c.speak(dev, stops, i, &p, true), true
}

func (c *Conductor) setPlace(device string, p Place) {
	if err := c.store.SetPlace(c.run.ID, device, p); err != nil {
		c.logf("review: the place cannot be recorded: %v", err)
	}
}

// moved handles a pass whose step is gone from under it: it says so and
// stands at the next step that is still to do.
func (c *Conductor) moved(dev Device, stops []stop, p *Place) Show {
	i := c.forward(dev.Name, stops, -1, "")
	p.Kind, p.Step = stops[i].kind, ""
	if stops[i].step != nil {
		p.Step = stops[i].step.ID
	}
	show := c.speak(dev, stops, i, p, false)
	show.Say = "That step was removed. " + show.Say
	c.setPlace(dev.Name, *p)
	return show
}

// Tap answers a button on a device's pill: begin (the idle pill itself),
// next, back, repeat, skip or end.
func (c *Conductor) Tap(device, button string) Show {
	c.mu.Lock()
	defer c.mu.Unlock()
	dev, ok := c.device(device)
	if !ok {
		return Show{None: true}
	}
	p, began, err := c.store.PlaceOf(c.run.ID, device)
	if err != nil {
		c.logf("review: %v", err)
	}
	stops := c.stops(device, p)
	if total(stops) == 0 && len(stops) == 1 {
		return Show{None: true}
	}
	at := func(i int) {
		p.Kind, p.Step = stops[i].kind, ""
		if stops[i].step != nil {
			p.Step = stops[i].step.ID
		}
	}
	if button == "begin" {
		if p.Walking {
			button = "repeat" // a stale tap on a pill that has since opened
		} else {
			p.Walking = true
			lead := ""
			if !began {
				at(c.forward(device, stops, -1, ""))
				lead = fmt.Sprintf("Review of %s, on %s. %s. ", c.appName(), dev.say(), plural(total(stops), "step", "steps"))
			} else if p.Kind != KindDone {
				lead = "Carrying on. "
			}
			i := index(stops, p)
			if i < 0 {
				return c.moved(dev, stops, &p)
			}
			show := c.speak(dev, stops, i, &p, false)
			show.Say = lead + show.Say
			c.setPlace(device, p)
			return show
		}
	}
	if !began || !p.Walking {
		// A button from a pill that is not walking: say where it stands.
		return Show{Pill: c.idlePill(dev, stops, p, began)}
	}
	if button == "end" {
		p.Walking = false
		c.setPlace(device, p)
		return Show{Pill: c.idlePill(dev, stops, p, true)}
	}
	i := index(stops, p)
	if i < 0 {
		return c.moved(dev, stops, &p)
	}
	cur := stops[i]
	leave := func(verdict string) {
		switch cur.kind {
		case KindStep:
			if err := c.store.SetVerdict(c.run.ID, cur.step.ID, device, verdict, true, c.now()); err != nil {
				c.logf("review: the verdict cannot be recorded: %v", err)
			}
		case KindIntro, KindByHand:
			p.hear(c.heardKey(cur))
		}
	}
	switch button {
	case "next", "skip":
		only := ""
		if cur.kind == KindDone {
			// Past the last step, "next" goes through the skipped steps.
			only = VerdictSkipped
			i = -1
		} else if button == "next" {
			leave(VerdictPassed)
		} else {
			leave(VerdictSkipped)
		}
		// The verdict is a fact first; the tick follows from it.
		c.settle()
		stops = c.stops(device, p)
		if only == "" {
			i = index(stops, Place{Kind: cur.kind, Step: p.Step})
			if i < 0 {
				// An intro or a by-hand group, now heard, is no longer a
				// stop: carry on from the step it stood before.
				i = indexOfStep(stops, cur.step.ID) - 1
			}
		}
		j := c.forward(device, stops, i, only)
		at(j)
		show := c.speak(dev, stops, j, &p, false)
		c.setPlace(device, p)
		return show
	case "back":
		for j := i - 1; j >= 0; j-- {
			if stops[j].kind == KindStep {
				at(j)
				i = j
				break
			}
		}
		show := c.speak(dev, stops, i, &p, false)
		c.setPlace(device, p)
		return show
	default: // repeat, and any word this conductor does not know
		show := c.speak(dev, stops, i, &p, false)
		c.setPlace(device, p)
		return show
	}
}

func indexOfStep(stops []stop, id string) int {
	for i, st := range stops {
		if st.kind == KindStep && st.step.ID == id {
			return i
		}
	}
	return len(stops) - 1
}

func (c *Conductor) appName() string {
	if n := c.cfg.Names[c.run.App]; n != "" {
		return n
	}
	if t, _, ok := strings.Cut(c.list.Title, ":"); ok && t != "" {
		return t
	}
	if c.list.Title != "" {
		return c.list.Title
	}
	return c.run.App
}

// Status is a run in a few lines, for `jevons review status`.
func (c *Conductor) Status() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var b strings.Builder
	fmt.Fprintf(&b, "run %d of %s, opened %s\nchecklist %s\n", c.run.ID, c.run.App, c.run.OpenedAt.Format("2006-01-02 15:04"), c.list.Path)
	for _, d := range c.cfg.Devices {
		p, began, _ := c.store.PlaceOf(c.run.ID, d.Name)
		stops := c.stops(d.Name, p)
		n := total(stops)
		if n == 0 {
			continue
		}
		passed, skipped := 0, 0
		for _, st := range stops {
			if st.kind == KindStep {
				switch c.facts[st.step.ID][d.Name].Verdict {
				case VerdictPassed:
					passed++
				case VerdictSkipped:
					skipped++
				}
			}
		}
		where := "not begun"
		if began {
			where = strings.TrimPrefix(c.idlePill(d, stops, p, true), "Review \u00b7 "+d.label()+" \u00b7 ")
			if p.Walking {
				where += ", walking"
			}
		}
		fmt.Fprintf(&b, "%s: %s; %d passed, %d skipped (%s)\n", d.label(), plural(n, "step", "steps"), passed, skipped, where)
	}
	if c.problem != "" {
		fmt.Fprintln(&b, c.problem)
	}
	return b.String()
}

// Check reads app's checklist as a run would, without opening one: it
// refuses what a run would refuse, adds the ids that are missing, and
// reports how many steps each device would be asked.
func Check(cfg Config, app string) (string, error) {
	path := cfg.Checklists[app]
	if path == "" {
		return "", fmt.Errorf("review: no checklist is configured for %s", app)
	}
	if len(cfg.Devices) == 0 {
		return "", errors.New("review: no devices are configured")
	}
	list, added, err := prepare(path, cfg, false)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s, %d ids added\n", path, plural(len(list.Steps), "step", "steps"), added)
	first := cfg.Devices[0].Name
	for _, d := range cfg.Devices {
		walked, byHand, ticked := 0, 0, 0
		for i := range list.Steps {
			s := &list.Steps[i]
			switch {
			case !s.On(d.Name, first):
			case s.Checked:
				ticked++
			case s.ByHand:
				byHand++
			default:
				walked++
			}
		}
		fmt.Fprintf(&b, "%s: %d to walk, %d by hand, %d already ticked\n", d.label(), walked, byHand, ticked)
	}
	return b.String(), nil
}
