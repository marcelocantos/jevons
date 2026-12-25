// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import "regexp"

// A shell block in a topic runs on a tap unless its fence says type-only
// (terminal.go). An unmarked shell block that holds one of these commands is
// typed for the owner to read, never run; its author says `run` on the fence
// when a tap should run it.
//
// This is a lint, not a security boundary. It catches the destructive
// commands an author writes plainly and forgets to mark. A block can hide one
// from it (a variable, a script file, another interpreter), and nothing may
// rely on it to stop an author who means to. A command it takes for
// destructive and is not costs the owner a press of Return.
//
// It began as the Overseer's table (jevons-overseer
// scripts/runnable-blocks.cjs) and holds more than that one does now.
// testdata/terminal-destructive.json is what both should answer.
const (
	// terminalToShell is a pipe into a shell, by any path and through env.
	terminalToShell = `\|\s*((\S*/)?env\s+)?(\S*/)?(ba|z|da|k)?sh\b`
	// terminalSame is the rest of one command: up to a ;, & or |.
	terminalSame = `[^\n;&|]*`
)

var terminalDestructive = []struct {
	pattern *regexp.Regexp
	label   string
}{
	{regexp.MustCompile(`(^|\s)--force(-with-lease)?(\s|=|$)`), "--force"},
	{regexp.MustCompile(`\bpush\b[^\n]*\s--mirror\b`), "push --mirror"},
	{regexp.MustCompile(`\bpush\b[^\n]*\s--prune\b`), "push --prune"},
	{regexp.MustCompile(`\bpush\b[^\n]*\s(--delete|-d)\b`), "push --delete"},
	{regexp.MustCompile(`\bpush\b[^\n]*\s-[a-zA-Z]*f[a-zA-Z]*(\s|$)`), "push -f"},
	{regexp.MustCompile(`\bpush\b[^\n]*\s["']?\+\S`), "push +ref (a forced update)"},
	{regexp.MustCompile(`\bpush\b[^\n]*\s["']?:\S`), "push :ref (a deletion)"},
	{regexp.MustCompile(`\brm\s+(\S+\s+)*(-[a-zA-Z]*[rR][a-zA-Z]*|--recursive)(\s|$)`), "rm -r"},
	{regexp.MustCompile(`\brm\b` + terminalSame + `\s-[a-zA-Z]*f[a-zA-Z]*(\s|$)`), "rm -f"},
	{regexp.MustCompile(`\bfind\b[^\n]*\s-delete\b`), "find -delete"},
	{regexp.MustCompile(`\bfind\b[^\n]*\s-(exec|ok)(dir)?\s+(\S*/)?rm\b`), "find -exec rm"},
	{regexp.MustCompile(`\bxargs\b` + terminalSame + `\brm\b`), "xargs rm"},
	{regexp.MustCompile(`\bgh\s+repo\s+delete\b`), "gh repo delete"},
	{regexp.MustCompile("(^|[\\s;&|(`\\\\/\"'={])sudo\\b"), "sudo"},
	{regexp.MustCompile(`\breset\b` + terminalSame + `\s--hard\b`), "reset --hard"},
	{regexp.MustCompile(`\bcheckout\b` + terminalSame + `\s(--|\.|-[a-zA-Z]*f[a-zA-Z]*)(\s|$)`), "checkout -- (discards changes)"},
	{regexp.MustCompile(`\bgit\b` + terminalSame + `\srestore\b`), "git restore"},
	{regexp.MustCompile(`\bstash\s+(clear|drop)\b`), "stash clear"},
	{regexp.MustCompile(`\bfilter-(repo|branch)\b`), "filter-repo"},
	{regexp.MustCompile(`\bclean\b[^\n]*\s-[a-zA-Z]*f`), "git clean -f"},
	{regexp.MustCompile(`\bbranch\b` + terminalSame + `\s-[a-zA-Z]*[Df][a-zA-Z]*(\s|$)`), "branch -D"},
	{regexp.MustCompile(`(?i)\bdrop\s+(database|table|schema)\b`), "drop database"},
	{regexp.MustCompile(`(?i)\btruncate\s+table\b`), "truncate table"},
	{regexp.MustCompile(`\bmkfs\b|\bdd\s+[^\n]*\bof=`), "disk write"},
	{regexp.MustCompile(`(?i)\bdiskutil\b` + terminalSame + `\s(erase|secureErase|zeroDisk|randomDisk|partitionDisk|reformat|delete)`), "diskutil erase"},
	{regexp.MustCompile(`\brsync\b[^\n]*\s--(del|remove-source-files)`), "rsync --delete"},
	{regexp.MustCompile(`\b(curl|wget)\b[^\n]*` + terminalToShell), "a download run as a script"},
	{regexp.MustCompile("\\b((ba|z|da|k)?sh|eval|source)\\b[^\\n]*(\\$\\(|<\\(|`)\\s*(curl|wget)\\b"), "a download run as a script"},
	{regexp.MustCompile(`\bbase64\b[^\n]*\s(-[a-zA-Z]*[dD]|--decode)\b[^\n]*` + terminalToShell), "encoded text run as a script"},
}

// terminalContinued is a line that goes on to the next: the shell reads the
// two as one, and so does the table.
var terminalContinued = regexp.MustCompile(`\\\n`)

// terminalDestroys names the first destructive command a block holds, or "".
func terminalDestroys(text string) string {
	text = terminalContinued.ReplaceAllString(text, " ")
	for _, d := range terminalDestructive {
		if d.pattern.MatchString(text) {
			return d.label
		}
	}
	return ""
}

// terminalRunsUnmarked says a tap may run the block as its fence stands: it
// runs (fencedBlock.run), and it holds nothing destructive unless the fence
// says run.
func terminalRunsUnmarked(b fencedBlock) bool {
	return b.run() && (b.Extra == terminalRunMarker || terminalDestroys(b.Text) == "")
}
