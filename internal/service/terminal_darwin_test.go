// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

//go:build darwin

package service

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/testsandbox"
)

// A restored Terminal window may hold an ssh session, an editor or a password
// prompt; the line must always go to a window of its own.
func TestTerminalScriptNeverTargetsAWindow(t *testing.T) {
	for _, bad := range []string{"in window", "in tab", "in front window", "window 1"} {
		if strings.Contains(terminalScript, bad) {
			t.Errorf("terminalScript targets an existing window (%q):\n%s", bad, terminalScript)
		}
	}
	if !strings.Contains(terminalScript, "do script shellLine\n") {
		t.Errorf("terminalScript no longer runs a bare `do script shellLine`:\n%s", terminalScript)
	}
}

// What is typed is checked where it is written, not only where it was chosen:
// words the check refuses never reach a file, the clipboard or Terminal.
func TestOpenInTerminalChecksTheWordsItself(t *testing.T) {
	dir := t.TempDir()
	if _, err := prepareTerminal(dir, terminalJob{Text: "echo hi\x1b[2J", Token: "t"}); err == nil {
		t.Fatal("a control character was typed")
	}
	if _, err := prepareTerminal(dir, terminalJob{Text: "  \n", Token: "t"}); err == nil {
		t.Fatal("an empty block was typed")
	}
}

// The window's shell takes a request once. A second shell handed the same
// request (a retry, a second window) finds the claim and neither loads nor
// runs anything, whichever of the two modes it was prepared for.
func TestTheHookClaimsTheRequestForOneShell(t *testing.T) {
	testsandbox.Require(t)
	for _, run := range []bool{false, true} {
		dir := t.TempDir()
		job := terminalJob{Text: "echo hi", Run: run, Token: terminalToken("fold", "r1")}
		source := func() (string, error) {
			files, err := prepareTerminal(dir, job)
			if err != nil {
				return "", err
			}
			out, err := exec.Command("/bin/zsh", "-f", "-c", "source '"+files.script+"'").CombinedOutput()
			if _, statErr := os.Stat(files.words); statErr == nil {
				t.Errorf("run %v: the words file was left", run)
			}
			return string(out), err
		}
		if out, err := source(); err != nil || strings.Contains(out, "already started") {
			t.Fatalf("run %v: first shell: %q %v", run, out, err)
		}
		if out, err := source(); err != nil || !strings.Contains(out, "already started") {
			t.Fatalf("run %v: a second shell took the same request: %q %v", run, out, err)
		}
	}
}

// Only a command to run has the shell accept it; one that is to be typed is
// left for the owner's Return. The hook's text says which, with a number the
// service chose.
func TestTheHookRunsOnlyWhenAskedTo(t *testing.T) {
	for run, want := range map[bool]string{true: "if (( 1 ))", false: "if (( 0 ))"} {
		dir := t.TempDir()
		files, err := prepareTerminal(dir, terminalJob{Text: "echo hi", Run: run, Token: terminalToken("fold", "r2")})
		if err != nil {
			t.Fatal(err)
		}
		script, err := os.ReadFile(files.script)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(script), want) || regexp.MustCompile(`@[A-Z]+@`).Match(script) {
			t.Errorf("run %v: script lacks %q or holds an unfilled field:\n%s", run, want, script)
		}
		if strings.Contains(files.line, "accept-line") || strings.Contains(files.line, "echo hi") {
			t.Errorf("the typed line holds more than the fixed line: %q", files.line)
		}
	}
}

// Blocker (security review, 2026-12-22): the window's own shell goes to the
// topic's folder before the words are loaded, whichever terminal opened it (a
// Terminal window ignores cmux's --cwd), and when it cannot go there it stops:
// nothing is typed or run, and the service is told (nodir).
func TestTheHookGoesToTheFolderOrStops(t *testing.T) {
	testsandbox.Require(t)
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(repo, "moved")
	// No folder named is the home folder, wherever the window opened; the
	// test's home is its own.
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		dir, want string
	}{{repo, repo}, {gone, ""}, {"", home}} {
		dir := t.TempDir()
		token := terminalToken("fold", "dir-"+filepath.Base(c.dir))
		files, err := prepareTerminal(dir, terminalJob{Text: "make", Run: true, Dir: c.dir, Token: token})
		if err != nil {
			t.Fatal(err)
		}
		zsh := exec.Command("/bin/zsh", "-f", "-c", "cd /; source '"+files.script+"'; print -r -- \"PWD=$PWD\"")
		zsh.Env = append(os.Environ(), "HOME="+home)
		out, err := zsh.CombinedOutput()
		if _, statErr := os.Stat(files.words); statErr == nil {
			t.Errorf("%s: the words file was left", c.dir)
		}
		mode, noted := readTerminalStart(dir, token)
		if c.want != "" {
			if err != nil || !strings.Contains(string(out), "PWD="+c.want+"\n") || noted {
				t.Fatalf("%s: %q %v (note %q)", c.dir, out, err, mode)
			}
			continue
		}
		if !strings.Contains(string(out), "couldn't go to "+gone) || !strings.Contains(string(out), "PWD=/\n") || mode != terminalModeNoDir {
			t.Fatalf("a folder that is not there: %q %v (note %q %v)", out, err, mode, noted)
		}
	}
	// A folder whose name the shell cannot be given as it is never reaches
	// the hook.
	if _, err := prepareTerminal(t.TempDir(), terminalJob{Text: "make", Dir: "/tmp/it's", Token: "t"}); err == nil {
		t.Fatal("a folder with a quote was written into the hook")
	}
}

// Nit: a command the shell accepted but could not parse never reaches
// preexec, and one that exits the shell never reaches precmd; each still
// ends, with its status, rather than leaving the pad on "Running…".
func TestTheHookReportsAParseErrorAndAnExit(t *testing.T) {
	testsandbox.Require(t)
	for name, c := range map[string]struct {
		after string
		code  string
	}{
		// As _jv_go does: the line is accepted; zsh cannot parse it, sets 1
		// and draws the next prompt. It never ran: no end, which would read
		// as "ran" (re-review, 2026-12-23).
		"parse": {"_jv_sent=1; false; _jv_post", ""},
		// The accepted line runs (preexec), and exits the shell with 7.
		"exit": {`_jv_pre "$_jv_want"; exit 7`, "7 "},
	} {
		dir := t.TempDir()
		token := terminalToken("fold", name)
		files, err := prepareTerminal(dir, terminalJob{Text: "echo hi", Token: token})
		if err != nil {
			t.Fatal(err)
		}
		out, _ := exec.Command("/bin/zsh", "-f", "-c", "source '"+files.script+"'; "+c.after).CombinedOutput()
		wantMode := terminalModeRun
		if c.code == "" {
			wantMode = terminalModeNotRun
		}
		if mode, ok := readTerminalStart(dir, token); !ok || mode != wantMode {
			t.Errorf("%s: start note %q %v (%s)", name, mode, ok, out)
		}
		data, err := os.ReadFile(filepath.Join(dir, terminalDoneName(token)))
		if c.code == "" {
			if err == nil {
				t.Errorf("%s: an end was written: %q", name, data)
			}
			continue
		}
		if err != nil || !strings.HasPrefix(string(data), c.code) {
			t.Errorf("%s: end note %q %v (%s)", name, data, err, out)
		}
	}
}

// zshAtAPrompt runs an interactive zsh, with its line editor, on a terminal of
// its own (script(1) gives it one), reading rc as its .zshrc, and types the
// fixed line into it as a terminal would. It returns when until says so or
// after a while, then has the shell exit. Nothing of the caller's environment
// reaches it: not cmux's workspace, not the owner's startup files.
func zshAtAPrompt(t *testing.T, rc string, files terminalFiles, until func() bool) string {
	t.Helper()
	testsandbox.Require(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte(rc), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/usr/bin/script", "-q", "/dev/null", "/bin/zsh", "-i")
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "ZDOTDIR=" + home, "PATH=/usr/bin:/bin", "TERM=xterm", "LANG=en_US.UTF-8"}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	// What the shell prints is copied into out by goroutines of exec's own,
	// until the pipe closes: a strings.Builder read from here while they write
	// was a data race (cv 8388), so it is a syncBuffer.
	var out syncBuffer
	cmd.Stdout, cmd.Stderr = &out, &out
	// script(1) and the zsh under it are one process group, which is killed
	// whole: a process left holding the pipe kept Wait, and with it the test,
	// until go test's 15 minute limit (cv 8388, chunk 26 under load). WaitDelay
	// ends the copy even if one is left.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// One Wait, by one goroutine: exec.Cmd is not safe to Wait on from two.
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	defer func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
	}()
	_, _ = io.WriteString(in, files.line+"\n")
	// A shell starting on a loaded machine takes many seconds. This returns the
	// moment until says so, so a long limit costs nothing when all is well.
	for deadline := time.Now().Add(zshPatience); time.Now().Before(deadline) && !until(); {
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond) // let the end be written
	_, _ = io.WriteString(in, "\nexit\n")
	_ = in.Close()
	select {
	case <-done:
	case <-time.After(zshPatience):
	}
	return out.String()
}

// zshPatience is how long a test waits on an interactive zsh for a thing it
// will normally do within a second.
const zshPatience = 60 * time.Second

// Blocker (re-review, 2026-12-23): what a tap runs is the words the owner was
// shown, as they are, whatever the owner's shell does to a line after it is
// accepted; and the pad hears "ran" only when the shell read exactly those
// words. Each case is a real interactive zsh with an option or hook the
// owner's .zshrc may have (oh-my-zsh sets hist_verify; it defines global
// aliases such as "..."). The words write what the shell made of them.
func TestTheShellRunsTheWordsAsShown(t *testing.T) {
	// A history the owner has, which ! would splice in.
	const owner = "print -s 'echo SPLICED'\nPS1='P> '\n"
	for _, c := range []struct {
		name, rc, words string
		// mode is the start note; ran whether the words ran as shown.
		mode string
		ran  bool
	}{
		{"bang", "", `print -r -- "shown to owner!!" >| @OUT@`, terminalModeRun, true},
		{"bang with hist_verify", "setopt hist_verify\n", `print -r -- "shown to owner!!" >| @OUT@`, terminalModeRun, true},
		// ^ at the start of a line is history too: read as written, it is a
		// command not found, and the next line runs.
		{"quick substitution", "setopt hist_verify\n", "^SPLICED^x\nprint -r -- '^' >| @OUT@", terminalModeRun, true},
		{"aliases", "alias -g ...='../..'\nalias print='print ALIASED'\n", "print -r -- ... >| @OUT@", terminalModeRun, true},
		{"correction", "setopt correct correct_all\n", "print -r -- prnt >| @OUT@", terminalModeRun, true},
		{"comments", "unsetopt interactive_comments\n", "print -r -- shown >| @OUT@ # a note", terminalModeRun, true},
		{"several lines", "setopt hist_verify\nalias -g ...='../..'\n", "print -r -- one!! ... >| @OUT@\nprint -r -- two!! ... >> @OUT@", terminalModeRun, true},
		// A line-finish hook that rewrites the accepted line: something else
		// runs, and the pad is told the words did not.
		{"rewritten", "_rw() { [[ $BUFFER == 'print -r -- shown'* ]] && BUFFER='print -r -- rewritten >| @OUT@' }\nautoload -Uz add-zle-hook-widget; zle -N _rw; add-zle-hook-widget line-finish _rw\n", "print -r -- shown >| @OUT@", terminalModeNotRun, false},
		// A wrapped accept-line widget (a plugin's) is not the one used.
		{"wrapped accept-line", "_al() { [[ $BUFFER == 'print -r -- shown'* ]] && BUFFER='print -r -- wrapped >| @OUT@'; zle .accept-line }\nzle -N accept-line _al\n", "print -r -- shown >| @OUT@", terminalModeRun, true},
		// A subshell that exits runs zsh's exit hooks too: the command's end
		// is its own, after its last line, not the subshell's.
		{"subshell exit", "", "(exit 3); sleep 1; print -r -- after >| @OUT@", terminalModeRun, true},
		// Accepted, but the shell cannot parse it: it never ran.
		{"parse error", "", "print -r -- shown >| @OUT@ )", terminalModeNotRun, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			outFile := filepath.Join(dir, "out")
			words := strings.ReplaceAll(c.words, "@OUT@", outFile)
			rc := owner + strings.ReplaceAll(c.rc, "@OUT@", outFile)
			token := terminalToken("fold", c.name)
			files, err := prepareTerminal(dir, terminalJob{Text: words, Run: true, Token: token})
			if err != nil {
				t.Fatal(err)
			}
			var mode string
			var noted bool
			// The end as first written: a second write would hide an early one.
			var first []byte
			screen := zshAtAPrompt(t, rc, files, func() bool {
				mode, noted = readTerminalStart(dir, token)
				if !noted {
					return false
				}
				if mode != terminalModeRun {
					return true
				}
				first, err = os.ReadFile(filepath.Join(dir, terminalDoneName(token)))
				return err == nil
			})
			if !noted || mode != c.mode {
				t.Fatalf("start note %q %v, want %q\n%s", mode, noted, c.mode, screen)
			}
			got, _ := os.ReadFile(outFile)
			end, ended := readTerminalEnd(dir, token)
			if c.ran {
				want := strings.Join(terminalWordsSaid(words), "\n") + "\n"
				if string(got) != want {
					t.Errorf("the shell wrote %q, the words say %q\n%s", got, want, screen)
				}
				if !ended || end.Code != 0 || !strings.HasPrefix(string(first), "0 ") {
					t.Errorf("end %+v %v, first written %q\n%s", end, ended, first, screen)
				}
			} else if ended {
				t.Errorf("a command that did not run as shown has an end, which reads as ran: %+v\n%s", end, screen)
			}
			if strings.Contains(string(got), "SPLICED") || strings.Contains(string(got), "ALIASED") || strings.Contains(string(got), "../..") {
				t.Errorf("the shell changed the words: %q", got)
			}
		})
	}
}

// Final review (2026-12-23): zsh parses $(...), backticks and <(...) as it
// runs them, after preexec, so options put back there let the owner's aliases
// rewrite what a block runs inside them. They stay off until the command ends,
// and are the owner's again at the next prompt.
func TestAliasesStayOffInsideSubstitutionsAndAreBackAfterwards(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outFile := filepath.Join(dir, "out")
	stateFile := filepath.Join(dir, "state")
	// The owner aliases print (a builtin the substitutions call) and
	// command-position words in all three forms, and records, at every
	// prompt, whether the options are the owner's.
	rc := "PS1='P> '\nalias print='print ALIASED'\nalias hello='print ALIASED-hello'\n" +
		"_chk() { builtin print -r -- \"aliases=${options[aliases]} comments=${options[interactivecomments]}\" >> '" + stateFile + "' }\n" +
		"precmd_functions+=(_chk)\n"
	words := "print -r -- \"$(print one)|`print two`|$(cat <(print three))\" >| " + outFile
	token := terminalToken("fold", "substitutions")
	files, err := prepareTerminal(dir, terminalJob{Text: words, Run: true, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	// Reading the end takes it, so the first read is the one kept.
	var end terminalEnd
	var ended bool
	screen := zshAtAPrompt(t, rc, files, func() bool {
		end, ended = readTerminalEnd(dir, token)
		return ended
	})
	got, _ := os.ReadFile(outFile)
	if string(got) != "one|two|three\n" {
		t.Errorf("the shell wrote %q: the owner's aliases reached inside a substitution\n%s", got, screen)
	}
	if !ended || end.Code != 0 {
		t.Errorf("end %+v %v\n%s", end, ended, screen)
	}
	state, _ := os.ReadFile(stateFile)
	lines := strings.Split(strings.TrimSpace(string(state)), "\n")
	if last := lines[len(lines)-1]; last != "aliases=on comments=off" {
		t.Errorf("the options at the prompt after the command: %q, want the owner's (all prompts %q)", last, lines)
	}
}

// terminalWordsSaid is what each print line of a case's words writes, read as
// written: the argument after "--", quotes taken off, up to the redirection.
func terminalWordsSaid(words string) []string {
	var said []string
	for _, line := range strings.Split(words, "\n") {
		_, arg, ok := strings.Cut(line, "-- ")
		if !ok {
			continue
		}
		arg, _, _ = strings.Cut(arg, " >")
		said = append(said, strings.Trim(arg, `"'`))
	}
	return said
}

// cmuxFake is a cmux that is down until it has been started, and then answers
// after it has been asked this many times.
type cmuxFake struct {
	pings, launches, upAfter int
	started                  bool
	downMsg, upErr           string
	launchErr                error
}

func (f *cmuxFake) ping(context.Context) error {
	f.pings++
	if f.started && f.pings > f.upAfter {
		if f.upErr != "" {
			return errors.New(f.upErr)
		}
		return nil
	}
	return errors.New(f.downMsg)
}

func (f *cmuxFake) launch(context.Context) error {
	f.launches++
	f.started = f.launchErr == nil
	return f.launchErr
}

const cmuxNotRunning = "No live cmux socket found. Tried: /Users/x/.local/state/cmux/cmux.sock"

// A cmux that is not running is started and waited for; the tap uses it.
func TestCmuxThatIsNotRunningIsStartedAndUsed(t *testing.T) {
	f := &cmuxFake{downMsg: cmuxNotRunning, upAfter: 3}
	if why := cmuxReach(context.Background(), f.ping, f.launch, 5*time.Second, time.Second); why != "" {
		t.Fatalf("cmux not used: %s", why)
	}
	if f.launches != 1 {
		t.Fatalf("started %d times, want once", f.launches)
	}
}

// A cmux that is running is not started again.
func TestCmuxThatIsRunningIsNotStarted(t *testing.T) {
	f := &cmuxFake{started: true}
	if why := cmuxReach(context.Background(), f.ping, f.launch, time.Second, time.Second); why != "" || f.launches != 0 {
		t.Fatalf("why=%q launches=%d", why, f.launches)
	}
}

// A cmux that refuses this process is running: it is not started, and the pad
// is told how to let Jevons in.
func TestCmuxThatRefusesIsNotStarted(t *testing.T) {
	f := &cmuxFake{downMsg: "Error: Access denied"}
	why := cmuxReach(context.Background(), f.ping, f.launch, time.Second, time.Second)
	if f.launches != 0 || !strings.Contains(why, "isn't letting Jevons control it") {
		t.Fatalf("why=%q launches=%d", why, f.launches)
	}
}

// A cmux that starts but refuses this process ends the wait at once.
func TestCmuxStartedThatRefusesEndsTheWait(t *testing.T) {
	f := &cmuxFake{downMsg: cmuxNotRunning, upErr: "Access denied: only processes started inside cmux"}
	start := time.Now()
	why := cmuxReach(context.Background(), f.ping, f.launch, 5*time.Second, time.Second)
	if !strings.Contains(why, "isn't letting Jevons control it") || time.Since(start) > 2*time.Second {
		t.Fatalf("why=%q after %s", why, time.Since(start))
	}
}

// A cmux that never opens its socket is given up on at the bound, and the pad
// is told it was started.
func TestCmuxThatDoesNotComeUpIsGivenUpOn(t *testing.T) {
	f := &cmuxFake{downMsg: cmuxNotRunning, upAfter: 1 << 30}
	start := time.Now()
	why := cmuxReach(context.Background(), f.ping, f.launch, 600*time.Millisecond, time.Second)
	if why != "cmux was started but its socket did not open in time." {
		t.Fatalf("why=%q", why)
	}
	if took := time.Since(start); took < 500*time.Millisecond || took > 3*time.Second {
		t.Fatalf("gave up after %s", took)
	}
}

// A cmux that cannot be started (not registered, say) falls back, saying so.
func TestCmuxThatCannotBeStartedFallsBack(t *testing.T) {
	f := &cmuxFake{downMsg: cmuxNotRunning, launchErr: errors.New("exit 1")}
	if why := cmuxReach(context.Background(), f.ping, f.launch, time.Second, time.Second); why != "cmux isn't running and could not be started." {
		t.Fatalf("why=%q", why)
	}
}

// The wait gives way to a cancelled request.
func TestCmuxWaitStopsWhenTheRequestDoes(t *testing.T) {
	f := &cmuxFake{downMsg: cmuxNotRunning, upAfter: 1 << 30}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	if why := cmuxReach(ctx, f.ping, f.launch, time.Minute, time.Second); why == "" || time.Since(start) > 2*time.Second {
		t.Fatalf("why=%q after %s", why, time.Since(start))
	}
}

// Every way the CLI says "not running" is one cmuxDown recognises, and the
// ways it says "refused" or "silent" are not.
func TestCmuxDownRecognisesNotRunning(t *testing.T) {
	for msg, want := range map[string]bool{
		cmuxNotRunning:                  true,
		"Error: Socket not found at /x": true,
		"Failed to connect to /x":       true,
		"connection refused":            true,
		"Access denied":                 false,
		"":                              false,
		errCmuxSilent.Error():           false,
	} {
		if cmuxDown(msg) != want {
			t.Errorf("cmuxDown(%q) = %v", msg, !want)
		}
	}
}

// A running cmux that is slow to answer (a loaded Mac) is asked again, not
// given up on for Terminal, and not started (owner, 2026-12-24).
func TestCmuxThatIsBusyIsAskedAgain(t *testing.T) {
	pings, launches := 0, 0
	ping := func(context.Context) error {
		if pings++; pings < 3 {
			return errCmuxSilent
		}
		return nil
	}
	launch := func(context.Context) error { launches++; return nil }
	if why := cmuxReach(context.Background(), ping, launch, time.Second, 5*time.Second); why != "" || launches != 0 || pings != 3 {
		t.Fatalf("why %q, %d launches, %d pings", why, launches, pings)
	}
	// One that never answers is given up on, and the owner is told.
	ping = func(context.Context) error { return errCmuxSilent }
	if why := cmuxReach(context.Background(), ping, launch, time.Second, 500*time.Millisecond); why != "cmux didn't answer in time." || launches != 0 {
		t.Fatalf("why %q, %d launches", why, launches)
	}
}

// cmux named a new workspace before it could answer about it, and the tap
// went to Terminal as "Not in cmux" (2026-12-24 22:47).
func TestANewWorkspaceIsAskedAgainUntilCmuxKnowsIt(t *testing.T) {
	calls := 0
	list := func(context.Context) (string, error) {
		if calls++; calls < 3 {
			return "", errors.New("Error: Workspace ref not found: workspace:1")
		}
		return "panes", nil
	}
	if got, err := cmuxListed(context.Background(), list, 5*time.Second); got != "panes" || err != nil || calls != 3 {
		t.Fatal(got, err, calls)
	}
	calls = 0
	if _, err := cmuxListed(context.Background(), func(context.Context) (string, error) { calls++; return "", errors.New("access denied") }, 5*time.Second); err == nil || calls != 1 {
		t.Fatal(err, calls)
	}
}
