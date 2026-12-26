// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// Open on Mac (docs/design/open-on-mac.md): a shell block in a topic's
// detail has a button on the owner's pads that opens a new cmux workspace
// (never another app: a cmux that does not answer refuses the tap, saying so)
// on this Mac and runs the block there, as if typed at the prompt and Return
// pressed. A block the Overseer marked "type-only" is only typed in, for the
// owner to read and run, and is put on the Mac's clipboard. The command's
// exit status comes back as a fact (terminal_run). The pad never supplies the
// words. It names a block (topic, part, number) and the digest of the words
// and mode it was shown; the words come from the topic file, the Overseer's
// record, or from a tool's notice, whose producer named them as commands
// (notices.go), and nowhere else. A notice's destructive command is only ever
// typed (noticeHeld).
//
// Facts: the service writes terminal_block (each block a pad may offer)
// into the chat database of an allowed device only; the pad writes
// terminal_request; the service answers each request once in
// terminal_open, before and after it acts, and, once it is open, writes
// terminal_run for it (where it opened and, when the command has ended,
// how). A request is single-use, by its id: the service records each request
// it first sees in its own ledger before it acts on it or refuses it, so a row
// the pad drops and a sync brings back is refused, and an answer still
// "opening" when the service starts again was interrupted and is refused,
// never retried.

const (
	// terminalMaxBytes and terminalMaxLines bound a block that can be
	// opened: a command, not a script to read through in a prompt.
	terminalMaxBytes = 4096
	terminalMaxLines = 40
	// terminalFresh is how far a request's time may be from the Mac's: an
	// older one (a pad that was offline, a service that was down) would open
	// a window the owner is no longer waiting for.
	terminalFresh = time.Minute
	// terminalAhead is how far ahead of the Mac's clock a request may be dated
	// and still be remembered in the ledger (so it cannot be taken up when its
	// time comes, a few minutes on). One dated further ahead is refused without
	// a ledger line: a clock that far out, or a request made up, would
	// otherwise leave a line the ledger keeps until long after that date.
	terminalAhead = 5 * time.Minute
	// At most terminalBurst windows in terminalWindow, and none sooner than
	// terminalGap after the last.
	terminalGap    = 2 * time.Second
	terminalBurst  = 6
	terminalWindow = 5 * time.Minute
	// terminalTimeout bounds the Mac's part: a cmux that does not answer
	// leaves the request refused, not hanging. It holds a ping, a create and a
	// send that each had to be waited for (cmuxStep).
	terminalTimeout = 150 * time.Second
	// terminalWatch is how long a window that was opened is watched for the
	// command's end: the owner may read it for a while before pressing
	// Return, and a command may run for a long time.
	terminalWatch = 24 * time.Hour
	// terminalNameRunes is the most of a topic's title that names a workspace.
	terminalNameRunes = 40
	// terminalAgain is how long a tap on a command that was run and has
	// not ended is refused (a second tap of the same button, while the first
	// is still going, would run it twice). After that the owner decides.
	terminalAgain = 2 * time.Minute
	// terminalKeep is how long the ledger remembers a request. A request is
	// only ever acted on within terminalFresh of its time; this is a wide
	// margin over that.
	terminalKeep = 30 * 24 * time.Hour
	// The type-only marker: the word after a fence's language.
	terminalTypeOnly   = "type-only"
	terminalDonePrefix = "command-done:"
)

// What the Mac did with an opened request (terminal_run.mode). A command asked
// to run is "starting" until the window's shell says what became of it, so
// nothing is called running on a guess: it ran the command itself, only typed it (the block is type-only, or the owner is to
// press Return), or was asked to run it and did not (held: typed and waiting
// for the owner's Return), or could not go to the topic's folder (nodir), or
// was asked to run it and the shell ran something else or nothing (notrun).
const (
	// starting: the line is in the window (or may be) and the shell has not
	// yet said what it did with it.
	terminalModeStarting = "starting"
	// unheard: it has said nothing for terminalStart. Whether it ran is not
	// known, and the pad says just that.
	terminalModeUnheard = "unheard"
	terminalModeRun     = "run"
	terminalModeType    = "type"
	terminalModeHeld    = "held"
	// nodir: the window could not go to the topic's folder, so the words
	// were neither typed nor run. It ends the watch.
	terminalModeNoDir = "nodir"
	// notrun: the shell accepted the words but what it read was not them (a
	// hook of the owner's rewrote the line) or it could not parse them, so the
	// command shown did not run. It ends the watch, with no end: an end would
	// read as the command having run.
	terminalModeNotRun = "notrun"
)

// terminalUnconfirmed starts the note of a window cmux did not say it had
// sent the line to. Once that window's shell reports, the doubt is over and
// the note goes.
const terminalUnconfirmed = "cmux didn't confirm it got the command"

// terminalModeFinal says the mode ends the watch on its own.
func terminalModeFinal(mode string) bool {
	return mode == terminalModeNoDir || mode == terminalModeNotRun
}

// terminalPoll is how often the Mac is asked whether a command has ended.
var terminalPoll = 2 * time.Second

// terminalStart is how long a command asked to run is given to report before
// the pad is told nothing has been heard: a new shell loads its startup files
// first. If it reports later, the pad is told that too.
var terminalStart = 30 * time.Second

// The fence's language says the block is something to type at a shell, and
// it has a button. A block with any other language (json, go, yaml...) has
// none.
var terminalLanguages = map[string]bool{"": true, "sh": true, "bash": true, "zsh": true, "shell": true, "console": true, "terminal": true, "command": true}

// terminalRunLanguages are the languages whose blocks a tap may run: a fence
// that names a shell. A bare fence (a log, a file tree, a quoted message) or
// a console transcript is only ever typed in, whatever follows it.
var terminalRunLanguages = map[string]bool{"sh": true, "bash": true, "zsh": true, "shell": true}

// The run marker: the author's explicit word that a tap runs the block. A
// shell block with no marker also runs; the marker is how the Overseer says
// it chose to, where its record tool asks (scripts/record.cjs).
const terminalRunMarker = "run"

const terminalCompletionQuery = `SELECT topic_id, part, n AS position, hash, 0 AS stable FROM terminal_completion
UNION ALL
SELECT topic_id, part, occurrence, hash, 1 FROM terminal_block_completion
ORDER BY topic_id, part, position, hash, stable`

const terminalOccurrencePrefix = "occurrence:"

// fencedBlock is a fenced code block of a Markdown text, numbered from one
// in the order written, as markdown.luau numbers them.
type fencedBlock struct {
	N    int
	Lang string
	// Extra is what follows the language on the fence line, lowercased:
	// "" for a plain block, "run" for one the author marked to run,
	// "type-only" for one that must never run on a tap. Anything else is
	// not understood, and is also not run.
	Extra  string
	Text   string
	Closed bool
}

// run says a tap runs the block: its fence names a shell and holds nothing
// after it but, at most, the run marker. Anything else there (type-only, a
// word this code does not know, a misspelt marker) keeps it from running,
// and so does any other language, a bare fence included.
func (b fencedBlock) run() bool {
	return terminalRunLanguages[b.Lang] && (b.Extra == "" || b.Extra == terminalRunMarker)
}

// fencedBlocks reads the text as markdown.luau does: a line that starts,
// after any spaces, with three or more backticks opens a block, and the next
// line that is, after any spaces, at least as many backticks and nothing
// else closes it (so a block of four backticks can hold an example of three).
// The language is the first word after the backticks; what follows it on
// that line is the block's Extra.
func fencedBlocks(text string) []fencedBlock {
	lines := strings.Split(text, "\n")
	var out []fencedBlock
	ticks := func(line string) (int, string) {
		rest := strings.TrimLeft(line, " \t\v\f\r")
		n := len(rest) - len(strings.TrimLeft(rest, "`"))
		return n, rest[n:]
	}
	open := func(line string) (n int, lang, extra string, ok bool) {
		n, rest := ticks(line)
		if n < 3 {
			return 0, "", "", false
		}
		rest = strings.TrimLeft(rest, " \t\v\f\r")
		end := strings.IndexFunc(rest, func(r rune) bool { return r == '`' || strings.ContainsRune(" \t\v\f\r", r) })
		if end >= 0 {
			lang, extra = rest[:end], strings.TrimSpace(rest[end:])
		} else {
			lang = rest
		}
		return n, strings.ToLower(lang), strings.ToLower(extra), true
	}
	closes := func(line string, want int) bool {
		n, rest := ticks(line)
		return n >= want && strings.TrimLeft(rest, " \t\v\f\r") == ""
	}
	for i := 0; i < len(lines); i++ {
		want, lang, extra, ok := open(lines[i])
		if !ok {
			continue
		}
		var body []string
		closed := false
		for i++; i < len(lines); i++ {
			if closes(lines[i], want) {
				closed = true
				break
			}
			body = append(body, strings.TrimSuffix(lines[i], "\r"))
		}
		out = append(out, fencedBlock{N: len(out) + 1, Lang: lang, Extra: extra, Text: strings.Join(body, "\n"), Closed: closed})
	}
	return out
}

// terminalDigest is what the pad is shown and sends back: the SHA-256 of the
// words, of what a tap will do with them and of the folder they run in (the
// topic's repo, as written), so that a block whose marker or repo the Overseer
// changes after the pad drew it is refused as changed. A tap can then never
// run what the owner was shown as "not run", or run it somewhere else.
func terminalDigest(text string, run bool, repo string) string {
	mode := terminalModeType
	if run {
		mode = terminalModeRun
	}
	h := sha256.Sum256([]byte(mode + "\x00" + repo + "\x00" + text))
	return hex.EncodeToString(h[:])
}

// terminalProblem says why these words cannot be typed into a Terminal
// window, or "" when they can. Nothing in them may act on its own when
// typed or pasted: no control character but a line break or a tab (no
// carriage return, no escape, so no bracketed-paste end and no terminal
// sequence; no C1 control), and nothing that draws differently from what
// it is (format characters such as bidirectional overrides and zero-width
// marks, line and paragraph separators, spaces that are not a space).
func terminalProblem(text string) string {
	switch {
	case strings.TrimSpace(text) == "":
		return "The block is empty."
	case len(text) > terminalMaxBytes:
		return fmt.Sprintf("The block is longer than %d bytes.", terminalMaxBytes)
	case strings.Count(text, "\n")+1 > terminalMaxLines:
		return fmt.Sprintf("The block is longer than %d lines.", terminalMaxLines)
	case !utf8.ValidString(text):
		return "The block is not valid text."
	}
	for _, r := range text {
		switch {
		case r == '\n' || r == '\t':
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			return fmt.Sprintf("The block holds a control character (U+%04X).", r)
		case unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) || (unicode.Is(unicode.Zs, r) && r != ' '):
			return fmt.Sprintf("The block holds a character that does not show as itself (U+%04X).", r)
		}
	}
	return ""
}

// terminalLogName is a topic or question id as a log line may carry it: the
// device writes them, so a long one is cut.
func terminalLogName(s string) string {
	const most = 64
	if r := []rune(s); len(r) > most {
		return string(r[:most]) + "…"
	}
	return s
}

// terminalBlock is one block a pad may offer to open: part is "" for the
// topic's own detail, else the id of the question whose detail holds it.
type terminalBlock struct {
	Topic, Part string
	N           int
	// Occurrence counts matching digests within Part. N is the current
	// fence number used to locate the block for display and validate a tap.
	Occurrence int
	Text, Hash string
	// Run is whether a tap runs the block (it is not marked type-only).
	Run   bool
	Shell bool
	// Repo and Title are the topic's own, from the topic file: where the
	// window opens and what the workspace is called. Neither is typed.
	Repo, Title string
	// Prompt is the line the fingerprint prompt shows before a tap runs the
	// block (terminalPrompt), and Detail the command whole, which the
	// device draws under it and the challenge holds the digest of: what is
	// signed is what is shown. Unsigned says a tap that asked to run it came
	// with no fingerprint approval, so it is only typed.
	Prompt   string
	Detail   []StepUpLine
	Unsigned bool
	// RepoProblem is why the topic's repo cannot be used (it is not text, or
	// not a form terminalRepoPath reads): a tap is refused, never run in the
	// default folder in its place.
	RepoProblem string
}

// topicTerminalBlocks are the blocks of one topic of the file that can be
// opened: shell blocks, closed, whose words pass terminalProblem.
func topicTerminalBlocks(topic record) []terminalBlock {
	id, _ := topic["id"].(string)
	if id == "" || !runnable(id) {
		return nil
	}
	var repo, repoProblem string
	switch v := topic["repo"].(type) {
	case nil:
		// No repo: the home folder.
	case string:
		repo = v
		_, _, repoProblem = terminalRepoPath(v)
	default:
		repoProblem = "The topic's repo isn't text. " + terminalRepoForms
	}
	title, _ := topic["title"].(string)
	var out []terminalBlock
	add := func(part string, detail any) {
		text, _ := detail.(string)
		occurrences := map[string]int{}
		for _, b := range fencedBlocks(text) {
			if b.Closed && terminalLanguages[b.Lang] && terminalProblem(b.Text) == "" {
				b := noticeHeld(id, b)
				// A command that cannot be shown whole at the fingerprint
				// prompt (a character in it does not show) is never run by a
				// tap: it is typed for the owner to read and run.
				// Nor is one that holds a destructive command and does not say
				// run (terminal_destructive.go).
				run := terminalRunsUnmarked(b) && stepUpBlock(b.Text)
				block := terminalBlock{Topic: id, Part: part, N: b.N, Text: b.Text, Run: run, Shell: terminalRunLanguages[b.Lang], Hash: terminalDigest(b.Text, run, repo), Prompt: terminalPrompt(b.Text), Repo: repo, Title: title, RepoProblem: repoProblem}
				occurrences[block.Hash]++
				block.Occurrence = occurrences[block.Hash]
				if run {
					block.Detail = terminalDetail(b.Text, title)
				}
				out = append(out, block)
			}
		}
	}
	add("", topic["detail"])
	for _, ask := range askList(topic["asks"]) {
		if part, _ := ask["id"].(string); part != "" {
			add(part, ask["detail"])
		}
	}
	return out
}

// terminalDetail is what the device draws under the prompt's line before a
// tap's fingerprint: the command, every word of it, and the card that asks
// for it, so an approval is not given for one card's command in the belief
// it was another's. The challenge the pad signs holds its digest, so a prompt
// that drew another command or card signed nothing the service takes.
func terminalDetail(text, title string) []StepUpLine {
	lines := []StepUpLine{{Label: "Command", Block: text}}
	if card := terminalCard(title); card != "" {
		lines = append(lines, StepUpLine{Label: "Card", Text: card})
	}
	return lines
}

// terminalCardBytes is the most of a card's title one line of the detail may
// hold (stepUpDrawn).
const terminalCardBytes = 512

// terminalCard is a card's title as a line of the detail may hold it: shown
// whole characters only, one line, cut to fit.
func terminalCard(title string) string {
	line := strings.Join(strings.Fields(noticeShownOnly(title)), " ")
	if len(line) > terminalCardBytes {
		cut := terminalCardBytes - len("…")
		for cut > 0 && !utf8.RuneStart(line[cut]) {
			cut--
		}
		line = strings.TrimSpace(line[:cut]) + "…"
	}
	return line
}

// terminalPromptBytes is the most of a command's first line that the
// fingerprint prompt shows.
const terminalPromptBytes = 120

// terminalPrompt is the line the device's fingerprint prompt shows for a
// block that a tap runs: the start of its first line and how much more
// there is. It is the prompt's summary; the command whole is drawn under it
// (terminalDetail), and the fingerprint approves the block's digest, which
// covers every word. Only this function makes it, and the pad copies it
// into the challenge it signs, so a prompt that says anything else does not
// verify.
func terminalPrompt(text string) string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if line = strings.Join(strings.Fields(line), " "); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return "Run a command on the Mac"
	}
	first := lines[0]
	if len(first) > terminalPromptBytes {
		cut := terminalPromptBytes
		for cut > 0 && !utf8.RuneStart(first[cut]) {
			cut--
		}
		first = first[:cut] + "…"
	}
	switch more := len(lines) - 1; more {
	case 0:
		return "Run on the Mac: " + first
	case 1:
		return "Run on the Mac: " + first + " (and 1 more line)"
	default:
		return fmt.Sprintf("Run on the Mac: %s (and %d more lines)", first, more)
	}
}

// terminalOutcome is a request's answer: state is opening, opened or
// refused, problem the owner's words for a refusal. An opened one says
// where (Via) and, when it is not where the owner prefers, why (Note).
type terminalOutcome struct {
	State, Problem string
	Via, Note      string
	At             int64
	// Run is whether the command was asked to run, Block which block it is
	// (see terminalBlockKey).
	Run   bool
	Block string
}

// terminalJob is what the Mac is asked to open: the words, from the topic
// file; whether to run them (Run) or only type them in; the directory (empty
// for the home folder) and a name for the workspace, both from the same
// topic; and the token that names the files the window's shell writes when
// the command has started and ended, and the claim that lets one window
// only take the request.
type terminalJob struct {
	Text, Dir, Name, Token string
	Run                    bool
	recordWorkspace        func(string) error
}

// terminalOpened says where the words went (Via: cmux), what the owner should
// know about it (Note, in the owner's words) and which window.
type terminalOpened struct {
	Via, Note, Window string
}

// terminalEnd is how a command ended: its exit status, how long it ran and
// when it ended (milliseconds).
type terminalEnd struct {
	Code              int
	Took, At          int64
	CompletionProblem string
}

// terminalToken names a request's end file. It is derived, never stored, so
// a restarted service finds the end of a command it opened before.
func terminalToken(device, request string) string {
	h := sha256.Sum256([]byte("jevons-terminal\x00" + device + "\x00" + request))
	return hex.EncodeToString(h[:16])
}

func terminalDoneName(token string) string { return "done-" + token }

// readTerminalEnd reads the file the window's shell wrote when the command
// ended: "status start end", the times in seconds. It removes the file.
func readTerminalEnd(dir, token string) (terminalEnd, bool) {
	end, ok := peekTerminalEnd(dir, token)
	if ok {
		consumeTerminalEnd(dir, token)
	}
	return end, ok
}

func consumeTerminalEnd(dir, token string) {
	_ = os.Remove(filepath.Join(dir, terminalDoneName(token)))
	_ = os.Remove(filepath.Join(dir, terminalStartName(token)))
}

func peekTerminalEnd(dir, token string) (terminalEnd, bool) {
	data, err := os.ReadFile(filepath.Join(dir, terminalDoneName(token)))
	if err != nil {
		return terminalEnd{}, false
	}
	f := strings.Fields(string(data))
	if len(f) != 3 {
		return terminalEnd{}, false
	}
	code, err1 := strconv.Atoi(f[0])
	start, err2 := strconv.ParseFloat(f[1], 64)
	end, err3 := strconv.ParseFloat(f[2], 64)
	if err1 != nil || err2 != nil || err3 != nil || !(start > 0 && end >= start && end <= float64(time.Now().Add(time.Minute).Unix())) {
		return terminalEnd{}, false
	}
	return terminalEnd{Code: code, Took: int64((end - start) * 1000), At: int64(end * 1000)}, true
}

// terminalStartName names the file the window's shell writes when a command
// asked to run has started ("ran") or when the shell would not run it ("held").
func terminalStartName(token string) string { return "started-" + token }

// readTerminalStart reads the window's note of whether the command started:
// terminalModeRun when it did, terminalModeHeld when the shell left the words
// at the prompt for the owner's Return, terminalModeNoDir when the window
// could not go to the topic's folder and did neither, terminalModeNotRun when
// the shell accepted the line and did not run it as shown. The note stays until the
// command's end is committed (consumeTerminalEnd), so a service that restarts while
// the command runs still knows it started.
func readTerminalStart(dir, token string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(dir, terminalStartName(token)))
	if err != nil {
		return "", false
	}
	switch strings.TrimSpace(string(data)) {
	case "ran":
		return terminalModeRun, true
	case "held":
		return terminalModeHeld, true
	case "nodir":
		return terminalModeNoDir, true
	case "notrun":
		return terminalModeNotRun, true
	}
	return "", false
}

// terminalRepoForms is how a topic's repo is to be written, in the owner's and
// the Overseer's words.
const terminalRepoForms = "Write it as github.com/org/name (or org/name), the repo's checkout under ~/work, or as a full path inside the home folder."

// terminalRepoPath reads a topic's repo as written, without looking at the
// disk: "" (none: the home folder), a full path (absolute), or
// [host/]org/name, which names ~/work/host/org/name (underWork, host
// github.com when only org/name is given; a host has a dot in it). Anything
// else is a problem, in the owner's words. The Overseer's record tool reads
// the same forms (testdata/terminal-repo-forms.json, which it keeps a copy
// of): what one accepts, the other does.
func terminalRepoPath(repo string) (underWork string, absolute bool, problem string) {
	if repo == "" {
		return "", false, ""
	}
	if strings.HasPrefix(repo, "/") {
		return "", true, ""
	}
	bad := fmt.Sprintf("The topic's repo (%s) isn't a form Jevons knows. %s", terminalLogName(repo), terminalRepoForms)
	parts := strings.Split(repo, "/")
	switch {
	case len(parts) == 2 && !strings.Contains(parts[0], "."):
		parts = append([]string{"github.com"}, parts...)
	case len(parts) == 3 && strings.Contains(parts[0], "."):
	default:
		return "", false, bad
	}
	for _, p := range parts {
		if p == "" || p == "." || p == ".." || !terminalSafeDir(p) {
			return "", false, bad
		}
	}
	return strings.Join(parts, "/"), false, ""
}

// terminalWorkDir is the directory a topic's repo names (terminalRepoPath)
// that exists under the owner's home once every symlink in it is followed, and
// whose name the window's shell can be given as it is (terminalSafeDir). No
// repo is "" (the home folder, which the window's shell goes to); a repo that names no such directory is an
// error, in the owner's words: a command written for a repo must not run
// anywhere else.
func terminalWorkDir(repo string) (string, error) {
	underWork, absolute, problem := terminalRepoPath(repo)
	if problem != "" {
		return "", fmt.Errorf("%s", problem)
	}
	if repo == "" {
		return "", nil
	}
	missing := fmt.Errorf("The topic's folder (%s) isn't on the Mac.", terminalLogName(repo))
	// A worktree outside the home folder (on another volume) is refused by
	// design: the repo's own checkout is what a topic names.
	outside := fmt.Errorf("The topic's folder (%s) isn't inside your home folder. %s", terminalLogName(repo), terminalRepoForms)
	within := func(home, dir string) bool {
		rel, err := filepath.Rel(home, dir)
		return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	given, err := os.UserHomeDir()
	if err != nil || len(repo) > 512 {
		return "", missing
	}
	home, err := filepath.EvalSymlinks(given)
	if err != nil {
		return "", missing
	}
	if absolute && !within(given, filepath.Clean(repo)) && !within(home, filepath.Clean(repo)) {
		return "", outside
	}
	dir := repo
	if !absolute {
		dir = filepath.Join(home, "work", filepath.FromSlash(underWork))
	}
	dir, err = filepath.EvalSymlinks(filepath.Clean(dir))
	if err != nil {
		return "", missing
	}
	if !within(home, dir) {
		return "", outside
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return "", missing
	}
	if !terminalSafeDir(dir) {
		return "", fmt.Errorf("The topic's folder (%s) has a name Jevons can't pass to the shell safely.", terminalLogName(repo))
	}
	return dir, nil
}

// terminalSafeDir says the window's shell can be given this directory inside
// single quotes as it is: letters, digits and / . _ - only.
func terminalSafeDir(dir string) bool {
	for _, r := range dir {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-", r)) {
			return false
		}
	}
	return dir != ""
}

// terminalWorkName is what a topic's title makes of a workspace's name: its
// printable characters, cut short.
func terminalWorkName(title string) string {
	var b strings.Builder
	for _, r := range title {
		if unicode.IsPrint(r) && !unicode.Is(unicode.Cf, r) && b.Len() < 4*terminalNameRunes {
			b.WriteRune(r)
		}
	}
	name := strings.TrimSpace(b.String())
	if r := []rune(name); len(r) > terminalNameRunes {
		name = string(r[:terminalNameRunes]) + "…"
	}
	if name == "" {
		return "Jevons"
	}
	return "Jevons · " + name
}

// terminalWatching is a window whose command's end is waited for. run says
// the command was asked to run (not only typed); block names it (after a
// restart too: from the pad's request); since is when the request was made;
// held is whether the shell did not run it, and started whether the window
// said it did.
type terminalWatching struct {
	device, request, token, block string
	since                         time.Time
	run, held, started            bool
	// quiet is that the pad has been told nothing has been heard.
	quiet bool
	// completionPending means the end was reported while saving Done failed.
	completionPending bool
}

// terminalLedger is the service's own record of the requests it has seen,
// by their token (terminalToken: device and request id), kept in a file of
// its own so that neither a pad dropping its rows nor a reset of the chat
// database can make a request new again. A request is entered before the
// service acts on it or refuses it, so it is looked at exactly once.
type terminalLedger struct {
	path   string
	seen   map[string]int64
	pruned time.Time
}

// openTerminalLedger reads the ledger at path ("" for one kept in memory
// only), forgetting what is older than terminalKeep. A line that is not
// "milliseconds token" is an error, except an unfinished last line: an entry
// is written before its request is acted on, so a torn one was never acted on.
func openTerminalLedger(path string, now time.Time) (*terminalLedger, error) {
	g := &terminalLedger{path: path, seen: map[string]int64{}}
	if path == "" {
		return g, nil
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return g, nil
	}
	if err != nil {
		return nil, err
	}
	dropped := false
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		if line == "" {
			continue
		}
		at, token, ok := strings.Cut(line, " ")
		ms, err := strconv.ParseInt(at, 10, 64)
		if !ok || err != nil || len(token) != 32 {
			if i == len(lines)-1 {
				dropped = true
				continue
			}
			return nil, fmt.Errorf("%s line %d is not a record of a request", path, i+1)
		}
		if now.Sub(time.UnixMilli(ms)) > terminalKeep {
			dropped = true
			continue
		}
		g.seen[token] = ms
	}
	if dropped {
		var b strings.Builder
		for token, ms := range g.seen {
			fmt.Fprintf(&b, "%d %s\n", ms, token)
		}
		if err := writeSynced(path, []byte(b.String())); err != nil {
			return nil, err
		}
	}
	return g, nil
}

// writeSynced replaces the file at path with data, whole or not at all: the
// new copy is on disk before it takes the old one's name.
func writeSynced(path string, data []byte) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// enter records the token and says whether it was new. It is on disk (and
// synced) before it returns, or it says why not. The entry is dated at, or
// now if that is later: a request dated ahead of the Mac's clock is kept until
// terminalKeep after its own time, long after it could be fresh, so it can
// never be taken up again when that time comes.
func (g *terminalLedger) enter(token string, now, at time.Time) (bool, error) {
	if _, ok := g.seen[token]; ok {
		return false, nil
	}
	stamp := max(now.UnixMilli(), at.UnixMilli())
	if g.path != "" {
		f, err := os.OpenFile(g.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return false, err
		}
		_, err = fmt.Fprintf(f, "%d %s\n", stamp, token)
		if err == nil {
			err = f.Sync()
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return false, err
		}
	}
	g.seen[token] = stamp
	// What the file forgets when it is next read, the memory forgets now
	// and then: a long-running service does not keep every request.
	if now.Sub(g.pruned) > time.Hour {
		g.pruned = now
		maps.DeleteFunc(g.seen, func(_ string, ms int64) bool { return now.Sub(time.UnixMilli(ms)) > terminalKeep })
	}
	return true, nil
}

// terminalBook is the Mac's side of Open on Mac, one per service (one per
// lab session): which requests are being opened now, the answers not yet
// written to their pad, and the rate the windows have opened at.
type terminalBook struct {
	mu sync.Mutex
	// open types the words into a new cmux workspace
	// (terminal_darwin.go); tests and the lab replace it.
	open func(ctx context.Context, job terminalJob) (terminalOpened, error)
	// ended says how the command of that token ended, once it has; started
	// whether a command asked to run did.
	ended            func(token string) (terminalEnd, bool)
	consumeEnd       func(token string)
	started          func(token string) (string, bool)
	store            *factStore
	completionFailed fault
	// wake writes the answers waiting for this device into its chat
	// database; called with no lock held.
	wake func(device string)
	// ledger is every request seen, by token; ledgerErr why it cannot be
	// kept (Open on Mac then refuses every tap: it cannot promise
	// that a tap is single-use).
	ledger    *terminalLedger
	ledgerErr error
	inflight  map[string]string // request key -> block key
	answers   map[string]map[string]terminalOutcome
	opened    []time.Time
	// ranBlocks is when each block was last opened to run, and ended
	// whether that one has since ended (see terminalAgain).
	ranBlocks map[string]time.Time
	// watching are the opened windows whose command has not ended; finished
	// are the ends not yet written to their pad; moded the changes of how
	// a command asked to run is going (terminalModeRun or terminalModeHeld).
	watching map[string]terminalWatching
	finished map[string]map[string]terminalEnd
	moded    map[string]map[string]string
	polling  bool
	// browse opens a checked web address on the Mac (browse.go). Nil until
	// set: a book made for a test or the lab opens nothing real.
	browse      func(ctx context.Context, url string) error
	browsing    map[string]bool
	browsed     map[string]map[string]terminalOutcome
	browseTimes []time.Time
	// tabs asks cmux about the workspaces to close (terminal_close.go). Nil
	// for a book that closes nothing: a test's, the lab's. tabWhy is what
	// was last logged for each workspace that stayed open.
	tabs   *terminalTabs
	tabWhy map[string]string
	// life holds the book's goroutines (the opens and the watch for ends),
	// which write into a session's databases: see background.
	life *background
}

func newTerminalBook(open func(context.Context, terminalJob) (terminalOpened, error)) *terminalBook {
	ledger, _ := openTerminalLedger("", time.Now())
	return &terminalBook{open: open, ledger: ledger, life: newBackground(), inflight: map[string]string{}, answers: map[string]map[string]terminalOutcome{},
		ranBlocks: map[string]time.Time{}, browsing: map[string]bool{}, browsed: map[string]map[string]terminalOutcome{},
		watching: map[string]terminalWatching{}, finished: map[string]map[string]terminalEnd{}, moded: map[string]map[string]string{}}
}

// stop ends the book's goroutines and waits for them (background.stop). Safe
// on a nil book.
func (b *terminalBook) stop() {
	if b != nil {
		b.life.stop()
	}
}

// terminalBlockKey names a block in an older open or completion record.
func terminalBlockKey(topic, part string, n int, hash string) string {
	return topic + "\x00" + part + "\x00" + strconv.Itoa(n) + "\x00" + hash
}

func terminalOccurrenceKey(topic, part string, occurrence int, hash string) string {
	return topic + "\x00" + part + "\x00" + terminalOccurrencePrefix + strconv.Itoa(occurrence) + "\x00" + hash
}

// seen enters the request, dated at, in the ledger and says whether it was
// new.
func (b *terminalBook) seen(device, request string, now, at time.Time) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ledgerErr != nil {
		return false, b.ledgerErr
	}
	return b.ledger.enter(terminalToken(device, request), now, at)
}

// busyLocked says why the block may not run now: the same block is being
// opened, or was opened to run a moment ago and its command has not ended.
// The caller holds b.mu.
func (b *terminalBook) busyLocked(block string, now time.Time) string {
	for _, other := range b.inflight {
		if other == block {
			return "That command is being opened now. Wait for it."
		}
	}
	if at, ok := b.ranBlocks[block]; ok && now.Sub(at) < terminalAgain {
		for _, w := range b.watching {
			if w.block == block && w.run && !w.held && !w.quiet {
				return "That command is still running on the Mac. Tap again when it has finished."
			}
		}
	}
	return ""
}

// reserve says why this request may not open a window now, or takes its
// place: it counts the window against the rate and marks the request (and,
// for a command to run, its block) as being opened. All of it is one step
// under b.mu, so two pads tapping the same block at once cannot both pass.
func (b *terminalBook) reserve(key, block string, run bool, now time.Time) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if run {
		if why := b.busyLocked(block, now); why != "" {
			return why
		}
	}
	if why := b.admitLocked(now); why != "" {
		return why
	}
	b.inflight[key] = block
	if run {
		b.ranBlocks[block] = now
	}
	return ""
}

// release undoes reserve for a request that did not go on to open.
func (b *terminalBook) release(key, block string, run bool, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.inflight, key)
	if run && b.ranBlocks[block].Equal(now) {
		delete(b.ranBlocks, block)
	}
	if i := slices.IndexFunc(b.opened, func(t time.Time) bool { return t.Equal(now) }); i >= 0 {
		b.opened = slices.Delete(b.opened, i, i+1)
	}
}

// watch waits for the end of the command opened for this request, if it has
// an end to look for, until terminalWatch after since. It polls from one
// goroutine, which stops when nothing is waited for. run is whether the
// command was asked to run, held whether it is known not to have.
func (b *terminalBook) watch(device, request string, run, held bool, block string, since time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.watchLocked(device, request, run, held, block, since)
}

// watchLocked is watch for a caller that holds b.mu.
func (b *terminalBook) watchLocked(device, request string, run, held bool, block string, since time.Time) {
	key := device + "\x00" + request
	if b.ended == nil || b.watching == nil {
		return
	}
	if _, ok := b.watching[key]; !ok {
		b.watching[key] = terminalWatching{device: device, request: request, token: terminalToken(device, request), block: block, since: since, run: run, held: held}
	}
	if !b.polling {
		b.polling = b.life.start(b.poll)
	}
}

func (b *terminalBook) poll(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			b.mu.Lock()
			b.polling = false
			b.mu.Unlock()
			return
		case <-time.After(terminalPoll):
		}
		if b.pollOnce(time.Now) {
			return
		}
	}
}

// pollOnce is one pass of poll. It returns when nothing is left to watch.
func (b *terminalBook) pollOnce(now func() time.Time) (stop bool) {
	b.mu.Lock()
	waiting := make([]terminalWatching, 0, len(b.watching))
	for _, w := range b.watching {
		waiting = append(waiting, w)
	}
	ended, started := b.ended, b.started
	b.mu.Unlock()
	woken := map[string]bool{}
	for _, w := range waiting {
		// How a command asked to run is going: the shell says it started
		// or would not; silence for terminalStart says the same as "would not".
		// The note stays on disk while the command runs, so only a change
		// from what is known is news.
		mode := ""
		if started != nil {
			got, ok := started(w.token)
			switch {
			case ok && got == terminalModeNoDir:
				mode = got
			case !w.run:
			case ok && got == terminalModeNotRun:
				mode = got
			case ok && (got == terminalModeRun && !w.started || got == terminalModeHeld && !w.held && !w.started):
				mode = got
			case !ok && !w.started && !w.held && !w.quiet && now().Sub(w.since) > terminalStart:
				mode = terminalModeUnheard
			}
		}
		end, done := ended(w.token)
		retryCompletion := false
		if done && end.Code == 0 && w.block != "" && b.store != nil {
			if err := b.store.completeTerminal(w.block); err != nil {
				faultOnce(&b.completionFailed, "terminal: could not save the shell completion: %v", err)
				retryCompletion = now().Sub(w.since) <= terminalWatch
				if w.completionPending && retryCompletion {
					continue
				}
				end.CompletionProblem = "Jevons couldn't save Done across your pads. You can mark it Done here."
			} else {
				faultCleared(&b.completionFailed, "terminal: shell completions are saved again")
			}
		}
		if done && w.run && mode == "" && !w.started {
			mode = terminalModeRun // it ended, so it started
		}
		gone := !retryCompletion && (done || terminalModeFinal(mode) || now().Sub(w.since) > terminalWatch)
		if !gone && mode == "" && !done {
			continue
		}
		b.mu.Lock()
		key := w.device + "\x00" + w.request
		if mode != "" {
			if cur, ok := b.watching[key]; ok {
				cur.started, cur.held, cur.quiet = mode == terminalModeRun, mode == terminalModeHeld, mode == terminalModeUnheard
				b.watching[key] = cur
			}
			if b.moded[w.device] == nil {
				b.moded[w.device] = map[string]string{}
			}
			b.moded[w.device][w.request] = mode
			woken[w.device] = true
		}
		if gone {
			delete(b.watching, key)
		} else if retryCompletion {
			cur := b.watching[key]
			cur.completionPending = true
			b.watching[key] = cur
		}
		if done {
			if b.finished[w.device] == nil {
				b.finished[w.device] = map[string]terminalEnd{}
			}
			b.finished[w.device][w.request] = end
			woken[w.device] = true
		}
		b.mu.Unlock()
	}
	b.mu.Lock()
	stop = len(b.watching) == 0
	if stop {
		b.polling = false
	}
	wake := b.wake
	b.mu.Unlock()
	if wake != nil {
		for device := range woken {
			wake(device)
		}
	}
	return stop
}

// admitLocked counts a window about to open, or says why none may now. The
// caller holds b.mu.
func (b *terminalBook) admitLocked(now time.Time) string {
	b.opened = slices.DeleteFunc(b.opened, func(t time.Time) bool { return now.Sub(t) >= terminalWindow })
	if n := len(b.opened); n > 0 && now.Sub(b.opened[n-1]) < terminalGap {
		return "Another window opened a moment ago. Wait a second and tap again."
	}
	if len(b.opened) >= terminalBurst {
		return fmt.Sprintf("%d windows opened in the last few minutes. Wait a little and tap again.", terminalBurst)
	}
	b.opened = append(b.opened, now)
	return ""
}

// terminalBook is this session's book, or nil when Open on Mac is off for
// its device: a paired device must be named in terminal_devices.
func (l *session) terminalBook() *terminalBook {
	if l.user == nil {
		if l.labMacOff {
			return nil
		}
		if l.labTerminal == nil {
			// It runs on the book's goroutine, so it touches nothing of the
			// session's.
			l.labTerminal = newTerminalBook(func(context.Context, terminalJob) (terminalOpened, error) {
				return terminalOpened{Via: "cmux", Window: "lab"}, nil
			})
			book := l.labTerminal
			book.browse = func(_ context.Context, url string) error {
				host, _ := browseProblem(url)
				log.Printf("lab: Open on Mac would open a page on %s", host)
				return nil
			}
			book.wake = func(string) {
				l.mu.Lock()
				defer l.mu.Unlock()
				if !l.closed {
					if err := l.writeTerminalAnswers(book); err != nil {
						log.Printf("terminal: %v", err)
					}
				}
			}
		}
		return l.labTerminal
	}
	s := l.user.service
	if s == nil || s.terminal == nil || !l.user.dev.Chat || !slices.Contains(s.config.TerminalDevices, l.user.dev.ID) {
		return nil
	}
	return s.terminal
}

// writeOpenOnMac says to this pad whether it may open things on the Mac
// (terminal_devices), so it offers only what can work. Read at the start of a
// session: the list is part of the configuration.
func (l *session) writeOpenOnMac() error {
	if l.chat == nil || !l.hasTable(l.chat, "open_on_mac") {
		return nil
	}
	allowed := 0
	if l.terminalBook() != nil {
		allowed = 1
	}
	return l.chat.db.Exec(`INSERT INTO open_on_mac (pk, allowed) VALUES (1, ?)
 ON CONFLICT(pk) DO UPDATE SET allowed = excluded.allowed WHERE open_on_mac.allowed != excluded.allowed`, allowed)
}

// writeTerminalBlocks writes the blocks of the topics this pad is shown
// into its chat database, or none when Open on Mac is off for it. The
// caller holds the topic transaction.
func (l *session) writeTerminalBlocks(tx *sqlpipe.Tx) error {
	if !l.hasTable(l.chat, "terminal_block") {
		return nil
	}
	allowed, projectCommands := l.terminalBook() != nil, l.hasTable(l.chat, "terminal_command")
	var blocks []terminalBlock
	if allowed || projectCommands {
		for _, t := range l.topics {
			blocks = append(blocks, topicTerminalBlocks(t)...)
		}
	}
	occurrences := map[string]int{}
	for _, b := range blocks {
		if b.Run {
			occurrences[b.Topic+"\x00"+b.Hash]++
		}
	}
	keep := make([]string, 0, len(blocks))
	commands := make([]string, 0, len(blocks))
	for _, b := range blocks {
		position := b.Topic + "\x00" + b.Part + "\x00" + strconv.Itoa(b.N)
		done := l.stored.Completed[terminalOccurrenceKey(b.Topic, b.Part, b.Occurrence, b.Hash)] ||
			l.stored.Completed[terminalBlockKey(b.Topic, b.Part, b.N, b.Hash)]
		token := ""
		if b.Run {
			token = b.doneToken()
			if s := l.feed.server; s != nil && !done {
				done = s.answered(questionID{Topic: b.Topic, Hash: token}).Settled ||
					s.answered(questionID{Topic: b.Topic, Hash: b.legacyDoneToken()}).Settled
				if !done && occurrences[b.Topic+"\x00"+b.Hash] == 1 {
					done = s.answered(questionID{Topic: b.Topic, Hash: terminalDonePrefix + b.Hash}).Settled
				}
			}
		}
		if projectCommands && b.Shell {
			commands = append(commands, position)
			if err := tx.Exec(`INSERT INTO terminal_command (topic_id, part, n, hash, done) VALUES (?, ?, ?, ?, ?)
 ON CONFLICT(topic_id, part, n) DO UPDATE SET hash=excluded.hash, done=excluded.done
 WHERE terminal_command.hash != excluded.hash OR terminal_command.done != excluded.done`,
				b.Topic, b.Part, b.N, b.Hash, done); err != nil {
				return err
			}
		}
		if !allowed {
			continue
		}
		keep = append(keep, position)
		detail, digest := "", ""
		if b.Run {
			detail, digest = stepUpDetailText(b.Detail), stepUpDetailDigest(b.Detail)
		}
		if err := tx.Exec(`INSERT INTO terminal_block (topic_id, part, n, text, hash, run, prompt, detail, detail_digest, done, completion_ref) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
 ON CONFLICT(topic_id, part, n) DO UPDATE SET text = excluded.text, hash = excluded.hash, run = excluded.run, prompt = excluded.prompt, detail = excluded.detail, detail_digest = excluded.detail_digest, done = excluded.done, completion_ref = excluded.completion_ref
 WHERE terminal_block.hash != excluded.hash OR terminal_block.text != excluded.text OR terminal_block.run != excluded.run OR terminal_block.prompt != excluded.prompt
   OR terminal_block.detail_digest != excluded.detail_digest OR terminal_block.done != excluded.done OR terminal_block.completion_ref != excluded.completion_ref`, b.Topic, b.Part, b.N, b.Text, b.Hash, b.Run, b.Prompt, detail, digest, done, token); err != nil {
			return err
		}
	}
	if projectCommands {
		if err := tx.Exec(`DELETE FROM terminal_command WHERE topic_id || char(0) || part || char(0) || n NOT IN (SELECT value FROM json_each(?))`, encoded(commands)); err != nil {
			return err
		}
	}
	return tx.Exec(`DELETE FROM terminal_block WHERE topic_id || char(0) || part || char(0) || n NOT IN (SELECT value FROM json_each(?))`, encoded(keep))
}

func (b terminalBlock) doneToken() string {
	return terminalDonePrefix + terminalOccurrencePrefix + strconv.Itoa(b.Occurrence) + ":" + b.Part + ":" + b.Hash
}

func (b terminalBlock) legacyDoneToken() string {
	return terminalDonePrefix + strconv.Itoa(b.N) + ":" + b.Part + ":" + b.Hash
}

func (p *factStore) completeTerminal(block string) error {
	fields := strings.Split(block, "\x00")
	if len(fields) != 4 {
		return fmt.Errorf("invalid shell block identity")
	}
	position, stable := strings.CutPrefix(fields[2], terminalOccurrencePrefix)
	n, err := strconv.Atoi(position)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.db == nil {
		return errStoreClosed
	}
	insert := `INSERT INTO terminal_completion (topic_id, part, n, hash) VALUES (?, ?, ?, ?)
 ON CONFLICT(topic_id, part, n, hash) DO NOTHING`
	if stable {
		insert = `INSERT INTO terminal_block_completion (topic_id, part, occurrence, hash) VALUES (?, ?, ?, ?)
 ON CONFLICT(topic_id, part, occurrence, hash) DO NOTHING`
	}
	if err := p.db.Exec(insert, fields[0], fields[1], n, fields[3]); err != nil {
		return err
	}
	return p.tell()
}

// terminalText is block n of the topic's part, with the words as the topic
// file has them now, if their digest is hash; else why not. "Now" means the
// file is looked at again for this request (topicFeed.poll, which reads it
// again when it has changed since the last look): a topic the Overseer has
// just retired or rewritten is not found as it was, and a file that cannot
// be read at all (half written, malformed) vouches for nothing and refuses
// the tap, where the pads go on showing their last good copy. The
// topic is looked for among those this pad is shown, as it is shown them
// (projectTopics): a block the pad would not be offered (a dismissed topic,
// a trial not yet shown, a question already answered) cannot be run either.
func (l *session) terminalText(topicID, part string, n int, hash string) (terminalBlock, string) {
	if l.feed == nil || !runnable(topicID) {
		return terminalBlock{}, "That card's commands can't be run on the Mac."
	}
	if err := l.loadTopics(); err != nil {
		log.Printf("terminal: the topics: %v", err)
		// A notice's words are the service's own record, not the topic
		// file's: a file that cannot be read says nothing about them.
		if !strings.HasPrefix(topicID, "notice:") {
			return terminalBlock{}, "The Overseer's topics can't be read just now, so the command can't be checked. Tap again in a moment."
		}
		if err := l.projectTopics(); err != nil {
			log.Printf("terminal: the notices: %v", err)
			return terminalBlock{}, "The notices can't be read just now, so the command can't be checked. Tap again in a moment."
		}
	}
	for _, t := range l.topics {
		if id, _ := t["id"].(string); id != topicID {
			continue
		}
		for _, b := range topicTerminalBlocks(t) {
			if b.Part == part && b.N == n {
				if b.Hash != hash {
					return terminalBlock{}, "The command has changed since it was shown. Look at it again and tap again."
				}
				if b.RepoProblem != "" {
					return terminalBlock{}, b.RepoProblem
				}
				return b, ""
			}
		}
		return terminalBlock{}, "That block can't be opened on the Mac."
	}
	return terminalBlock{}, "That topic has gone."
}

// terminalPerSync is the most new requests one sync of a device's facts has
// looked at; the rest wait for the next. A pad keeps its newest twenty
// (terminal.luau's KEPT), and the owner taps one at a time: a flood of
// requests is not the owner, and must not stall the session in the ledger.
const terminalPerSync = 20

// resumeTerminal takes up again what a process that has since stopped left:
// a window whose command may still end is watched again, and an answer still
// "opening" that this process is not opening is refused, never retried. It
// runs when a session opens and on every sync, so a pad waiting for a
// command's end hears of it without having to write anything first. For
// older runs without a service-owned block key, the device's request must
// still be available to identify the block.
//
// A window is watched again only within terminalWatch of its request's time
// (the pad's request, or else the answer's), not afresh from each sync, and
// not at all when its mode has already ended the watch (nodir, notrun). It
// carries its block, from the pad's request, so a second tap on that block
// while it may still be running is refused as it would have been before the
// restart (busyLocked).
func (l *session) resumeTerminal(book *terminalBook, present map[string]bool, now time.Time) error {
	if book == nil || l.chat == nil || !l.hasTable(l.chat, "terminal_open") {
		return nil
	}
	device := l.deviceID()
	if l.hasTable(l.chat, "terminal_run") {
		type unfinished struct {
			id, mode, block string
			at              time.Time
			run             bool
		}
		var open []unfinished
		for r := range l.chat.db.Rows("SELECT r.request, r.mode, o.at, o.block_key FROM terminal_run r JOIN terminal_open o ON o.request = r.request WHERE r.ended = 0 OR (r.completion_problem != '' AND o.block_key != '')") {
			if err := r.Err(); err != nil {
				return err
			}
			var block string
			if encoded := r.Text(3); encoded != "" {
				if err := json.Unmarshal([]byte(encoded), &block); err != nil {
					return fmt.Errorf("terminal: reading the opened block: %w", err)
				}
			}
			if terminalModeFinal(r.Text(1)) || (block == "" && present != nil && !present[r.Text(0)]) {
				continue
			}
			open = append(open, unfinished{id: r.Text(0), mode: r.Text(1), block: block, at: time.UnixMilli(r.Int64(2)), run: r.Text(1) != terminalModeType})
		}
		if len(open) > 0 && l.device != nil && l.hasDeviceColumns("terminal_request", "id", "topic_id", "part", "n", "hash", "at") {
			asked := map[string]unfinished{}
			for r := range l.device.db.Rows("SELECT id, topic_id, part, n, hash, at FROM terminal_request") {
				if err := r.Err(); err != nil {
					return err
				}
				asked[r.Text(0)] = unfinished{block: terminalBlockKey(r.Text(1), r.Text(2), int(r.Int64(3)), r.Text(4)), at: time.UnixMilli(r.Int64(5))}
			}
			for i, o := range open {
				if q, ok := asked[o.id]; ok && o.block == "" {
					open[i].block, open[i].at = q.block, q.at
				}
			}
		}
		// A watch from an older service can switch to the stable key while
		// the card still shows the exact block its request named.
		var occurrenceKeys map[string]string
		for _, o := range open {
			if now.Sub(o.at) > terminalWatch {
				continue
			}
			fields := strings.Split(o.block, "\x00")
			if len(fields) == 4 && !strings.HasPrefix(fields[2], terminalOccurrencePrefix) {
				if occurrenceKeys == nil {
					occurrenceKeys = map[string]string{}
					for _, topic := range l.topics {
						for _, block := range topicTerminalBlocks(topic) {
							occurrenceKeys[terminalBlockKey(block.Topic, block.Part, block.N, block.Hash)] =
								terminalOccurrenceKey(block.Topic, block.Part, block.Occurrence, block.Hash)
						}
					}
				}
				if stable := occurrenceKeys[o.block]; stable != "" {
					o.block = stable
				}
			}
			book.mu.Lock()
			if o.run && o.block != "" && o.at.After(book.ranBlocks[o.block]) {
				book.ranBlocks[o.block] = o.at
			}
			book.watchLocked(device, o.id, o.run, o.mode == terminalModeHeld, o.block, o.at)
			if w, ok := book.watching[device+"\x00"+o.id]; ok {
				w.started, w.quiet = o.mode == terminalModeRun, o.mode == terminalModeUnheard
				book.watching[device+"\x00"+o.id] = w
			}
			book.mu.Unlock()
		}
	}
	var opening []string
	for r := range l.chat.db.Rows("SELECT request FROM terminal_open WHERE state = 'opening'") {
		if err := r.Err(); err != nil {
			return err
		}
		opening = append(opening, r.Text(0))
	}
	for _, id := range opening {
		book.mu.Lock()
		_, inflight := book.inflight[device+"\x00"+id]
		inflight = inflight || book.answers[device][id].State != ""
		book.mu.Unlock()
		if inflight {
			continue
		}
		// Opening when this process did not start it: the service
		// stopped before the Mac answered. Never tried again.
		log.Printf("terminal: device %s request %q: interrupted", device, terminalLogName(id))
		if err := l.chat.db.Exec(`UPDATE terminal_open SET state = 'refused', problem = ?, at = ? WHERE request = ? AND state = 'opening'`,
			"Jevons restarted before the Mac answered. Look on the Mac before tapping again: the command may have started.", now.UnixMilli(), id); err != nil {
			return err
		}
	}
	return nil
}

// takeTerminalRequests answers the pad's requests that have no answer
// yet, each once. The caller holds l.mu.
func (l *session) takeTerminalRequests(now time.Time) error {
	if !l.hasDeviceColumns("terminal_request", "pk", "id", "topic_id", "part", "n", "hash", "at") || !l.hasTable(l.chat, "terminal_open") {
		return nil
	}
	book := l.terminalBook()
	device := l.deviceID()
	answered := map[string]bool{}
	keepWatching := map[string]bool{}
	answersQuery := "SELECT request, state, at, block_key, 0, '', 0 FROM terminal_open"
	if l.hasTable(l.chat, "terminal_run") {
		answersQuery = `SELECT o.request, o.state, o.at, o.block_key, coalesce(r.ended, 0), coalesce(r.mode, ''), coalesce(r.completion_problem, '') != ''
 FROM terminal_open o LEFT JOIN terminal_run r ON r.request = o.request`
	}
	for r := range l.chat.db.Rows(answersQuery) {
		if err := r.Err(); err != nil {
			return err
		}
		answered[r.Text(0)] = true
		if book != nil && book.ended != nil && r.Text(3) != "" && now.Sub(time.UnixMilli(r.Int64(2))) <= terminalWatch &&
			(r.Text(1) == "opening" || r.Text(1) == "opened" && (r.Int64(4) == 0 || r.Int64(6) != 0) && !terminalModeFinal(r.Text(5))) {
			keepWatching[r.Text(0)] = true
		}
	}
	type request struct {
		id, topic, part, hash string
		n                     int
		at                    int64
		run                   bool
		// challenge and signature are the pad's fingerprint approval of
		// this tap (stepup.go), "" from a bundle that predates it.
		challenge, signature string
	}
	// run is the pad's own word that the owner was shown a button that runs
	// the command. A pad whose bundle predates it has no such column: it
	// drew every button as "not run", and echoes the digest it was given
	// whatever that digest says, so its tap only ever types.
	query := "SELECT id, topic_id, part, n, hash, at, 0, '', '' FROM terminal_request ORDER BY pk DESC"
	if l.hasDeviceColumns("terminal_request", "run", "challenge", "signature") {
		query = "SELECT id, topic_id, part, n, hash, at, run, challenge, signature FROM terminal_request ORDER BY pk DESC"
	} else if l.hasDeviceColumns("terminal_request", "run") {
		query = "SELECT id, topic_id, part, n, hash, at, run, '', '' FROM terminal_request ORDER BY pk DESC"
	}
	var asked []request
	present := map[string]bool{}
	for r := range l.device.db.Rows(query) {
		if err := r.Err(); err != nil {
			return err
		}
		q := request{id: r.Text(0), topic: r.Text(1), part: r.Text(2), n: int(r.Int64(3)), hash: r.Text(4), at: r.Int64(5), run: r.Int64(6) == 1, challenge: r.Text(7), signature: r.Text(8)}
		present[q.id] = true
		asked = append(asked, q)
	}
	for id := range answered {
		if !present[id] && !keepWatching[id] {
			if err := l.chat.db.Exec("DELETE FROM terminal_open WHERE request = ?", id); err != nil {
				return err
			}
			if l.hasTable(l.chat, "terminal_run") {
				if err := l.chat.db.Exec("DELETE FROM terminal_run WHERE request = ?", id); err != nil {
					return err
				}
			}
		}
	}
	if err := l.resumeTerminal(book, present, now); err != nil {
		return err
	}
	answer := func(id string, o terminalOutcome) error {
		block := ""
		if o.Block != "" {
			block = encoded(o.Block)
		}
		return l.chat.db.Exec(`INSERT INTO terminal_open (request, state, problem, at, block_key) VALUES (?, ?, ?, ?, ?)
 ON CONFLICT(request) DO UPDATE SET state = excluded.state, problem = excluded.problem, at = excluded.at, block_key = excluded.block_key`, id, o.State, o.Problem, o.At, block)
	}
	// Newest first: when more arrive at once than are looked at, the owner's
	// latest tap is among those that are.
	looked := 0
	for _, q := range asked {
		if answered[q.id] {
			continue
		}
		if looked++; looked > terminalPerSync {
			log.Printf("terminal: device %s: more than %d new requests at once; the rest wait", device, terminalPerSync)
			break
		}
		key := device + "\x00" + q.id
		problem := ""
		var block terminalBlock
		var blockKey string
		switch {
		case book == nil:
			problem = "Open on Mac is off for this device."
		case q.id == "" || len(q.id) > 128 || q.n < 1 || len(q.hash) != 64:
			problem = "The request was not understood."
		case now.Sub(time.UnixMilli(q.at)) > terminalFresh:
			// Before the ledger: a request this old can never be acted on,
			// so it need not be remembered, and a flood of them costs the
			// ledger nothing. One dated a little ahead could be, when its time
			// comes (terminalAhead), so it is entered and refused below.
			problem = "That tap is too old to act on now. Tap again."
		case time.UnixMilli(q.at).Sub(now) > terminalAhead:
			// Also before the ledger, for the opposite reason: it would be
			// kept until its own date, however far off that is. Its answer
			// stands while the pad keeps the row, and the pad's rows are its own.
			problem = "That tap is dated ahead of the Mac's clock. Check the device's time and tap again."
		default:
			// Every request is looked at once. It is entered in the ledger
			// before anything else is decided, so a request that was refused
			// for a reason that has since passed (a rate limit) is never taken
			// up again when its row comes back.
			if fresh, err := book.seen(device, q.id, now, time.UnixMilli(q.at)); err != nil {
				log.Printf("terminal: device %s request %q: the ledger: %v", device, terminalLogName(q.id), err)
				problem = "Open on Mac can't keep its record of taps, so it is off until that is fixed."
			} else if !fresh {
				problem = "That tap was already handled."
			} else if time.UnixMilli(q.at).Sub(now) > terminalFresh {
				problem = "That tap is dated ahead of the Mac's clock. Check the device's time and tap again."
			} else if block, problem = l.terminalText(q.topic, q.part, q.n, q.hash); problem == "" {
				blockKey = terminalOccurrenceKey(block.Topic, block.Part, block.Occurrence, block.Hash)
				// The block runs only when the topic file says it may and the
				// pad says the owner was shown that it would.
				block.Run = block.Run && q.run
				// And only with the owner's fingerprint on this very tap
				// (docs/design/step-up.md): a signature by this device's
				// enrolled key over this block's digest and this request's
				// id. A tap with none (an older bundle, a pad that cannot
				// sign) is only typed. One that carries a wrong one is refused.
				if block.Run {
					switch approvals := l.stepUp(); {
					case q.challenge == "" && q.signature == "":
						block.Run, block.Unsigned = false, true
					case approvals == nil || len(q.challenge) > stepUpMaxText || len(q.signature) > 256:
						problem = "The fingerprint approval was not understood, so the command was not run."
					default:
						problem = approvals.verifyRun(device, q.challenge, q.signature, block.Hash, block.Prompt, block.Detail, q.id, time.UnixMilli(q.at), now)
					}
				}
				if problem == "" {
					problem = book.reserve(key, blockKey, block.Run, now)
				}
			}
		}
		if problem != "" {
			log.Printf("terminal: device %s request %q topic %q part %q block %d: refused: %s", device, terminalLogName(q.id), terminalLogName(q.topic), terminalLogName(q.part), q.n, problem)
			if err := answer(q.id, terminalOutcome{State: "refused", Problem: problem, At: now.UnixMilli()}); err != nil {
				return err
			}
			continue
		}
		// The answer is the service's before the Mac acts: a restart now
		// leaves it opening, which the next process refuses.
		if err := answer(q.id, terminalOutcome{State: "opening", At: now.UnixMilli(), Block: blockKey}); err != nil {
			book.release(key, blockKey, block.Run, now)
			return err
		}
		verb := "opening"
		if block.Run {
			verb = "running"
		}
		log.Printf("terminal: device %s request %q topic %q part %q block %d (%s): %s", device, terminalLogName(q.id), terminalLogName(q.topic), terminalLogName(q.part), q.n, q.hash[:12], verb)
		started := book.life.start(func(life context.Context) {
			book.finishOpen(life, device, q.id, q.topic, q.part, q.n, key, blockKey, block, func(workspace string) error {
				l.mu.Lock()
				defer l.mu.Unlock()
				if l.closed || l.chat == nil {
					return fmt.Errorf("the requesting pad session closed")
				}
				return l.chat.db.Exec(`INSERT INTO terminal_workspace
  (workspace_id, request, topic_id, part, n, hash, created)
VALUES (?, ?, ?, ?, ?, ?, ?)`, workspace, q.id, q.topic, q.part, q.n, block.Hash, time.Now().UnixMilli())
			})
		})
		if !started {
			// The book is stopping: the service is closing. The answer stays
			// "opening", which the next process refuses as interrupted.
			book.mu.Lock()
			delete(book.inflight, key)
			book.mu.Unlock()
		}
	}
	return l.writeTerminalAnswers(book)
}

// finishOpen is the Mac's part of one request, on the book's own goroutine
// (terminalBook.life): it opens the window, records the answer for the pad, and
// wakes the session to write it unless the book is stopping.
func (b *terminalBook) finishOpen(life context.Context, device, id, topic, part string, n int, key, blockKey string, block terminalBlock, recordWorkspace func(string) error) {
	// The folder is the topic's, and the command is written for it: one that
	// cannot be found refuses the tap, never runs the command elsewhere.
	var opened terminalOpened
	dir, err := terminalWorkDir(block.Repo)
	if err == nil {
		ctx, cancel := context.WithTimeout(life, terminalTimeout)
		opened, err = b.open(ctx, terminalJob{Text: block.Text, Run: block.Run, Dir: dir, Name: terminalWorkName(block.Title), Token: terminalToken(device, id), recordWorkspace: recordWorkspace})
		cancel()
	}
	o := terminalOutcome{State: "opened", Via: opened.Via, Note: opened.Note, At: time.Now().UnixMilli(), Run: block.Run, Block: blockKey}
	if block.Unsigned {
		o.Note = strings.TrimSpace("No fingerprint approval came with the tap, so the Mac did not run it. " + o.Note)
	}
	if err != nil {
		o = terminalOutcome{State: "refused", Problem: err.Error(), At: time.Now().UnixMilli()}
		log.Printf("terminal: device %s topic %q part %q block %d: refused: %v", device, terminalLogName(topic), terminalLogName(part), n, err)
	} else {
		log.Printf("terminal: device %s topic %q part %q block %d: opened in %s (window %s)%s", device, terminalLogName(topic), terminalLogName(part), n, opened.Via, opened.Window, terminalNoted(opened.Note))
	}
	b.mu.Lock()
	// The window is watched from the moment it is no longer being opened, in
	// the same step: there is no moment in which the block is neither in
	// flight nor running, for a second tap to slip through (busyLocked).
	delete(b.inflight, key)
	if err == nil {
		b.watchLocked(device, id, block.Run, false, blockKey, time.Now())
	}
	if b.answers[device] == nil {
		b.answers[device] = map[string]terminalOutcome{}
	}
	b.answers[device][id] = o
	wake := b.wake
	b.mu.Unlock()
	if wake != nil && life.Err() == nil {
		wake(device)
	}
}

// writeTerminalAnswers writes the Mac's answers waiting for this device
// into its chat database. The caller holds l.mu.
func (l *session) writeTerminalAnswers(book *terminalBook) error {
	if err := l.writeBrowseAnswers(book); err != nil {
		return err
	}
	if book == nil || l.chat == nil || !l.hasTable(l.chat, "terminal_open") {
		return nil
	}
	device := l.deviceID()
	book.mu.Lock()
	waiting := book.answers[device]
	delete(book.answers, device)
	book.mu.Unlock()
	for id, o := range waiting {
		err := l.chat.db.Exec(`UPDATE terminal_open SET state = ?, problem = ?, at = ? WHERE request = ? AND state = 'opening'`, o.State, o.Problem, o.At, id)
		if err == nil && o.State == "opened" && l.hasTable(l.chat, "terminal_run") {
			mode := terminalModeType
			if o.Run {
				mode = terminalModeStarting
			}
			err = l.chat.db.Exec(`INSERT INTO terminal_run (request, via, note, ended, code, took, mode) VALUES (?, ?, ?, 0, 0, 0, ?) ON CONFLICT(request) DO NOTHING`, id, o.Via, o.Note, mode)
			if err == nil {
				book.watch(device, id, o.Run, false, o.Block, time.UnixMilli(o.At))
			}
		}
		if err != nil {
			book.mu.Lock()
			if book.answers[device] == nil {
				book.answers[device] = map[string]terminalOutcome{}
			}
			book.answers[device][id] = o
			book.mu.Unlock()
			return err
		}
	}
	return l.writeTerminalEnds(book, device)
}

// writeTerminalEnds writes how the commands of this device's windows ended
// into terminal_run, each once.
func (l *session) writeTerminalEnds(book *terminalBook, device string) error {
	if !l.hasTable(l.chat, "terminal_run") {
		return nil
	}
	book.mu.Lock()
	ends, moded := maps.Clone(book.finished[device]), maps.Clone(book.moded[device])
	book.mu.Unlock()
	for id, e := range ends {
		if err := inTx(l.chat.db, func(tx *sqlpipe.Tx) error {
			if err := tx.Exec(`UPDATE terminal_run SET ended = ?, code = ?, took = ?, completion_problem = ? WHERE request = ? AND (ended = 0 OR (ended = ? AND completion_problem != ''))`, e.At, e.Code, e.Took, e.CompletionProblem, id, e.At); err != nil {
				return err
			}
			return tx.Exec(`UPDATE terminal_workspace
	SET started = COALESCE(started, ?), ended = ?, code = ?
	WHERE request = ? AND ended IS NULL
	  AND EXISTS (SELECT 1 FROM terminal_run WHERE request = ? AND via = 'cmux')`, e.At-e.Took, e.At, e.Code, id, id)
		}); err != nil {
			return err
		}
		if err := l.clearUnconfirmed(id); err != nil {
			return err
		}
		book.mu.Lock()
		if book.finished[device][id] == e {
			delete(book.finished[device], id)
		}
		book.mu.Unlock()
		// A failed shared save still reports the end to this pad. Keep the
		// shell note for the next poll, including after a service restart.
		if e.CompletionProblem == "" && book.consumeEnd != nil {
			book.consumeEnd(terminalToken(device, id))
		}
	}
	// Only a command asked to run changes how it is going; one that was
	// only typed (mode type) stays so, unless its window could not go to the
	// topic's folder and did not type it either.
	for id, mode := range moded {
		if err := l.chat.db.Exec(`UPDATE terminal_run SET mode = ? WHERE request = ? AND (mode != ? OR ? = ?)`, mode, id, terminalModeType, mode, terminalModeNoDir); err != nil {
			return err
		}
		if mode != terminalModeUnheard {
			if err := l.clearUnconfirmed(id); err != nil {
				return err
			}
		}
	}
	book.mu.Lock()
	for id, mode := range moded {
		if book.moded[device][id] == mode {
			delete(book.moded[device], id)
		}
	}
	book.mu.Unlock()
	return nil
}

// clearUnconfirmed takes back "cmux didn't confirm it got the command" once
// the window's shell has reported: it did get it.
func (l *session) clearUnconfirmed(request string) error {
	return l.chat.db.Exec(`UPDATE terminal_run SET note = '' WHERE request = ? AND instr(note, ?) = 1`, request, terminalUnconfirmed)
}

// terminalNoted is a log suffix for the reason cmux was not used, if any.
func terminalNoted(note string) string {
	if note == "" {
		return ""
	}
	return ": " + note
}

// wakeTerminal writes the answers waiting for a device into its open
// session's chat database. With no session open they wait for the next.
func (s *Server) wakeTerminal(device string) {
	for l := range s.eachOpenSession() { // l.mu held, session open
		if l.user == nil || l.user.dev.ID != device {
			continue
		}
		if !l.closed {
			if err := l.writeTerminalAnswers(s.terminal); err != nil {
				log.Printf("terminal: %v", err)
			}
		}
	}
}
