// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Package review is the conductor of review mode: a development build of a
// game walks its reviewer through the game's review checklist by voice, and
// the place in the checklist is held here, on the Mac, not in the app. The
// design is ge's docs/design/review-mode.md; docs/design/review-mode.md in
// this repository says what of it Jevons has.
//
// This file reads the checklist: the game's own Markdown, as data.
package review

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
)

// Step is one `- [ ] action → expected` line of a checklist.
type Step struct {
	ID      string // "p9d", without the "r:"; empty until stamped
	Line    int    // 1-based line in the file
	Checked bool   // the box reads [x]
	Text    string // the line's own words: no box, no trailing comment
	Section string // the nearest heading above it
	// SectionLine is that heading's line: two sections may share a title.
	SectionLine int
	// Devices are the devices the step is done on, by their names in the
	// configuration; empty means the first device.
	Devices []string
	ByHand  bool   // cannot be done inside a run; not walked
	Away    bool   // leaves the app and comes back
	Restart bool   // kills, clears or reinstalls the app
	Say     string // spoken in place of the step's text
	// Ord is the step's position among the file's steps, from 0.
	Ord int
}

// Section is a heading that has steps under it.
type Section struct {
	Line  int
	Title string
	// Prose is what stands between the heading and its first step: spoken
	// once, when the section is entered.
	Prose string
	// Devices are the devices the heading says its steps are done on;
	// empty means the first device. A device that comes to a section only
	// for a step that names it is not read the section's opening words.
	Devices []string
}

// Checklist is a parsed checklist file.
type Checklist struct {
	Path     string
	Title    string // the file's first heading
	Steps    []Step
	Sections map[int]Section // by heading line
	lines    []string
	// eol is the file's line ending, kept when it is written back.
	eol string
	// orig is the file's bytes as they were read: Write publishes only over
	// a file that still reads exactly so (see ErrChanged).
	orig []byte
}

// ErrChanged is what Write says when the file is no longer the one this
// checklist was read from: somebody (Vellum, an editor, a git checkout)
// saved it since. Nothing is written. The caller reads the file again,
// applies its edits to what is there now, and writes that.
var ErrChanged = errors.New("review: the checklist changed since it was read")

// beforePublish is called just before Write looks at the file again. A test
// sets it to land another writer's save in the gap.
var beforePublish func(path string)

var (
	stepRE    = regexp.MustCompile(`^(\s*[-*+]\s+)\[( |x|X)\](\s+)(.*)$`)
	headingRE = regexp.MustCompile(`^(#{1,6})\s+(.*)$`)
	commentRE = regexp.MustCompile(`\s*<!--(.*?)-->\s*$`)
	idRE      = regexp.MustCompile(`^r:([a-z2-9]{3,})$`)
	wordRE    = regexp.MustCompile(`[a-z-]+="[^"]*"|\S+`)
)

// idAlphabet leaves out 0, 1, and nothing else: an id is read aloud by
// nobody, but it is typed and compared by eye in a finding.
const idAlphabet = "abcdefghijklmnopqrstuvwxyz23456789"

// A ParseError is a checklist the conductor will not start a run on.
type ParseError struct {
	Path string
	Line int
	Msg  string
}

func (e *ParseError) Error() string { return fmt.Sprintf("%s:%d: %s", e.Path, e.Line, e.Msg) }

// scope is what a heading's trailing comment says of every step under it.
type scope struct {
	level   int
	devices []string
	byHand  bool
}

// ReadChecklist reads and parses the checklist at path.
func ReadChecklist(path string) (*Checklist, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseChecklist(path, raw)
}

// ParseChecklist parses a checklist's bytes. A duplicate id, or a word in a
// trailing comment that it does not know how to honour, is an error naming
// the line: a run must not start on a checklist it would misread.
func ParseChecklist(path string, raw []byte) (*Checklist, error) {
	c := &Checklist{Path: path, Sections: map[int]Section{}, eol: "\n", orig: append([]byte(nil), raw...)}
	if bytes.Contains(raw, []byte("\r\n")) {
		c.eol = "\r\n"
	}
	c.lines = strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	var scopes []scope
	seen := map[string]int{}
	heading, headingLine := "", 0
	var prose []string
	fenced, fenceLine := false, 0
	for i, line := range c.lines {
		n := i + 1
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
			fenceLine = n
			continue
		}
		if fenced {
			continue
		}
		if m := headingRE.FindStringSubmatch(line); m != nil {
			level := len(m[1])
			title, words := splitComment(m[2])
			for len(scopes) > 0 && scopes[len(scopes)-1].level >= level {
				scopes = scopes[:len(scopes)-1]
			}
			sc := scope{level: level}
			if len(scopes) > 0 {
				sc.devices, sc.byHand = scopes[len(scopes)-1].devices, scopes[len(scopes)-1].byHand
			}
			for _, w := range words {
				switch {
				case w == "by-hand":
					sc.byHand = true
				case strings.HasPrefix(w, "on="):
					sc.devices = splitDevices(w[3:])
				default:
					return nil, &ParseError{path, n, fmt.Sprintf("a heading's comment says %q; a heading takes on=… and by-hand", w)}
				}
			}
			scopes = append(scopes, sc)
			heading, headingLine = plain(title), n
			prose = nil
			if c.Title == "" {
				c.Title = heading
			}
			continue
		}
		m := stepRE.FindStringSubmatch(line)
		if m == nil {
			if t := strings.TrimSpace(line); t != "" && !strings.HasPrefix(t, "|") && !strings.HasPrefix(t, "<!--") {
				prose = append(prose, t)
			}
			continue
		}
		text, words := splitComment(m[4])
		st := Step{Line: n, Checked: m[2] != " ", Text: text, Section: heading, SectionLine: headingLine, Ord: len(c.Steps)}
		if len(scopes) > 0 {
			st.Devices, st.ByHand = scopes[len(scopes)-1].devices, scopes[len(scopes)-1].byHand
		}
		for _, w := range words {
			switch {
			case idRE.MatchString(w):
				if st.ID != "" {
					return nil, &ParseError{path, n, "a step has two ids"}
				}
				st.ID = w[2:]
			case strings.HasPrefix(w, "r:"):
				return nil, &ParseError{path, n, fmt.Sprintf("%q is not an id: r: and three or more of a-z and 2-9", w)}
			case w == "by-hand":
				st.ByHand = true
			case w == "away":
				st.Away = true
			case w == "restart":
				st.Restart = true
			case strings.HasPrefix(w, "on="):
				st.Devices = splitDevices(w[3:])
			case strings.HasPrefix(w, `say="`):
				st.Say = strings.TrimSuffix(w[5:], `"`)
			case isCueWord(w):
				// A visual cue (slice 2): kept in the file, not acted on yet.
			default:
				return nil, &ParseError{path, n, fmt.Sprintf("the step's comment says %q, which review mode does not know", w)}
			}
		}
		if st.ID != "" {
			if first, dup := seen[st.ID]; dup {
				return nil, &ParseError{path, n, fmt.Sprintf("duplicate id r:%s, also on line %d", st.ID, first)}
			}
			seen[st.ID] = n
		}
		if _, ok := c.Sections[headingLine]; !ok {
			sec := Section{Line: headingLine, Title: heading, Prose: plain(strings.Join(prose, " "))}
			if len(scopes) > 0 {
				sec.Devices = scopes[len(scopes)-1].devices
			}
			c.Sections[headingLine] = sec
		}
		c.Steps = append(c.Steps, st)
	}
	if fenced {
		// Everything after an unclosed fence is code to the parser: a run
		// started on it would silently drop the rest of the checklist.
		return nil, &ParseError{path, fenceLine, "this code fence is never closed"}
	}
	return c, nil
}

func isCueWord(w string) bool {
	for _, p := range []string{"ring=", "tap=", "double-tap=", "hold=", "swipe=", "drag=", "pinch=", "twist="} {
		if strings.HasPrefix(w, p) && len(w) > len(p) {
			return true
		}
	}
	return false
}

func splitDevices(s string) []string {
	var out []string
	for _, d := range strings.Split(s, ",") {
		if d = strings.ToLower(strings.TrimSpace(d)); d != "" {
			out = append(out, d)
		}
	}
	return out
}

// splitComment cuts a trailing HTML comment off a line and returns its
// words; say="two words" is one word.
func splitComment(s string) (string, []string) {
	m := commentRE.FindStringSubmatchIndex(s)
	if m == nil {
		return strings.TrimSpace(s), nil
	}
	return strings.TrimSpace(s[:m[0]]), wordRE.FindAllString(s[m[2]:m[3]], -1)
}

// plain drops Markdown's emphasis marks and backticks: what is left is
// what a person would read out.
func plain(s string) string {
	s = strings.NewReplacer("**", "", "__", "", "`", "").Replace(s)
	return strings.Join(strings.Fields(s), " ")
}

// DevicesOf is the devices a step is done on: its own, or the first device.
func (s *Step) DevicesOf(first string) []string {
	if len(s.Devices) == 0 {
		return []string{first}
	}
	return s.Devices
}

// On reports whether the step is done on device.
func (s *Step) On(device, first string) bool {
	for _, d := range s.DevicesOf(first) {
		if d == device {
			return true
		}
	}
	return false
}

// Stamp gives every step that lacks one a fresh id, in memory. It returns
// how many it added; Write puts them in the file.
func (c *Checklist) Stamp() (int, error) {
	used := map[string]bool{}
	for _, s := range c.Steps {
		if s.ID != "" {
			used[s.ID] = true
		}
	}
	added := 0
	for i := range c.Steps {
		s := &c.Steps[i]
		if s.ID != "" {
			continue
		}
		id, err := freshID(used)
		if err != nil {
			return added, err
		}
		used[id] = true
		s.ID = id
		line := c.lines[s.Line-1]
		if m := commentRE.FindStringSubmatchIndex(line); m != nil {
			// The step already has a comment (a cue, a scope word): the
			// id goes first inside it.
			c.lines[s.Line-1] = line[:m[2]] + " r:" + id + line[m[2]:]
		} else {
			c.lines[s.Line-1] = strings.TrimRight(line, " \t") + " <!-- r:" + id + " -->"
		}
		added++
	}
	return added, nil
}

// freshID is random, not a count and not a hash of the text, so it survives
// any edit, reorder or move. Three characters until they run short.
func freshID(used map[string]bool) (string, error) {
	n := 3
	if len(used) > 8000 {
		n = 4
	}
	for try := 0; try < 1000; try++ {
		b := make([]byte, n)
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		for i := range b {
			b[i] = idAlphabet[int(b[i])%len(idAlphabet)]
		}
		if id := string(b); !used[id] {
			return id, nil
		}
	}
	return "", errors.New("review: no free step id")
}

// SetBox makes a step's box read checked or not, in memory. It rewrites the
// three characters of the box and nothing else on the line.
func (c *Checklist) SetBox(id string, checked bool) bool {
	for i := range c.Steps {
		s := &c.Steps[i]
		if s.ID != id {
			continue
		}
		line := c.lines[s.Line-1]
		m := stepRE.FindStringSubmatchIndex(line)
		if m == nil {
			return false
		}
		box := " "
		if checked {
			box = "x"
		}
		c.lines[s.Line-1] = line[:m[4]] + box + line[m[5]:]
		s.Checked = checked
		return true
	}
	return false
}

// Bytes is the file as it now stands in memory.
func (c *Checklist) Bytes() []byte {
	return []byte(strings.Join(c.lines, c.eol))
}

// Write puts the checklist back, through a sibling file and a rename so a
// reader never sees half of it. It looks at the file again immediately
// before the rename: if it is no longer what this checklist was read from it
// returns ErrChanged and writes nothing, so a save by another writer is
// never replaced by older text. (The few microseconds between that look and
// the rename are not closed; nothing short of a lock shared with the other
// writer could.)
func (c *Checklist) Write() error {
	info, err := os.Stat(c.Path)
	if err != nil {
		return err
	}
	tmp := c.Path + ".review-tmp"
	out := c.Bytes()
	if err := os.WriteFile(tmp, out, info.Mode().Perm()); err != nil {
		return err
	}
	if beforePublish != nil {
		beforePublish(c.Path)
	}
	cur, err := os.ReadFile(c.Path)
	if err == nil && !bytes.Equal(cur, c.orig) {
		err = ErrChanged
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, c.Path); err != nil {
		os.Remove(tmp)
		return err
	}
	c.orig = out
	return nil
}

// Step returns the step with id, or nil.
func (c *Checklist) Step(id string) *Step {
	for i := range c.Steps {
		if c.Steps[i].ID == id {
			return &c.Steps[i]
		}
	}
	return nil
}

// ── how a step is spoken ───────────────────────────────────────────

// Spoken is a step's two texts: what the device says and what it shows.
type Spoken struct {
	Say, Caption string
	// Short is the expectation alone, said when the reviewer comes back to
	// the app; the whole step when the step has no expectation.
	Short string
}

// Speak words a step as the nth of its pass. The action comes first, then
// "You should see:" and the expectation. Text in round brackets is shown
// but not spoken: most of it is a target number or a reference to the code.
// A leading bold label that only names a device ("**Fold:**") is neither:
// the pass has said it already.
func (s *Step) Speak(n int, deviceNames []string) Spoken {
	text := s.Text
	if m := labelRE.FindStringSubmatch(text); m != nil {
		for _, d := range deviceNames {
			if strings.EqualFold(m[1], d) {
				text = text[len(m[0]):]
				break
			}
		}
	}
	action, expect, _ := strings.Cut(text, "→")
	action, expect = plain(action), plain(expect)
	head := fmt.Sprintf("Step %d. ", n)
	var sp Spoken
	sp.Caption = head + sentence(action)
	if expect != "" {
		sp.Caption += " You should see: " + sentence(expect)
	}
	if s.Say != "" {
		sp.Say = head + sentence(s.Say)
		sp.Short = sentence(s.Say)
		return sp
	}
	sayAction, sayExpect := unbracket(action), unbracket(expect)
	sp.Say = head + sentence(sayAction)
	sp.Short = sentence(sayAction)
	if sayExpect != "" {
		sp.Say += " You should see: " + sentence(sayExpect)
		sp.Short = "You should see: " + sentence(sayExpect)
	}
	return sp
}

var labelRE = regexp.MustCompile(`^\*\*([^*:]+):\*\*\s*`)

// sentence ends a phrase with a full stop unless it already ends one.
func sentence(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	switch s[len(s)-1] {
	case '.', '!', '?', ':':
		return s
	}
	return s + "."
}

// unbracket drops text in round brackets, nested or not, and the space it
// leaves behind.
func unbracket(s string) string {
	var b strings.Builder
	depth := 0
	for _, r := range s {
		switch {
		case r == '(':
			depth++
		case r == ')' && depth > 0:
			depth--
		case depth == 0:
			b.WriteRune(r)
		}
	}
	out := strings.Join(strings.Fields(b.String()), " ")
	for _, p := range []string{" ,", " .", " ;", " :"} {
		out = strings.ReplaceAll(out, p, p[1:])
	}
	return out
}
