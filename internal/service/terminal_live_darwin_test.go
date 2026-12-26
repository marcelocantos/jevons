// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

//go:build darwin

package service

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// The real thing in cmux, on this Mac, for a block that is only typed
// (type-only): a new workspace opens with the words at
// the prompt and nothing run; when the owner's Return runs them, the exit
// status and the time they took are written for the service, and the
// workspace's status pill says how it went. It needs cmux running with its
// socket open to this process (the automation mode), opens a workspace on
// the owner's screen, and closes it; so it runs only when asked
// (JEVONS_CMUX_LIVE=1).
func TestOpenInCmuxOnThisMac(t *testing.T) {
	if os.Getenv("JEVONS_CMUX_LIVE") != "1" {
		t.Skip("opens a cmux workspace: set JEVONS_CMUX_LIVE=1")
	}
	call := func(args ...string) string {
		t.Helper()
		out, err := cmuxCall(context.Background(), args...)
		if err != nil {
			t.Fatalf("cmux %v: %v", args, err)
		}
		return out
	}
	const marker = "jevons-open-in-cmux-check"
	text := "echo " + marker + " one\nsleep 1; (exit 3)"
	dir := t.TempDir()
	token := terminalToken("live", "cmux")
	job := terminalJob{Text: text, Dir: dir, Name: terminalWorkName("Live check"), Token: token}
	files, err := prepareTerminal(dir, job)
	if err != nil {
		t.Fatal(err)
	}
	workspace, why, unsure := openInCmux(context.Background(), files, job)
	if why != "" || unsure {
		t.Fatalf("cmux was not used: %s (unsure %v)", why, unsure)
	}
	t.Cleanup(func() { _, _ = cmuxCall(context.Background(), "close-workspace", "--workspace", workspace) })
	var screen string
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(250 * time.Millisecond) {
		screen = call("read-screen", "--workspace", workspace)
		if strings.Contains(screen, "sleep 1; (exit 3)") {
			break
		}
	}
	t.Logf("workspace %s shows:\n%s", workspace, screen)
	if !strings.Contains(screen, "echo "+marker+" one") || !strings.Contains(screen, "sleep 1; (exit 3)") {
		t.Fatal("the words are not at the prompt")
	}
	if strings.Contains(screen, dir) {
		t.Fatal("the line that loaded the words is still on the screen")
	}
	if strings.Count(screen, marker+" one") != 1 {
		t.Fatal("the words were run before the owner pressed Return")
	}
	if _, ok := readTerminalEnd(dir, token); ok {
		t.Fatal("an end was reported before the command ran")
	}
	call("send-key", "--workspace", workspace, "enter")
	var end terminalEnd
	var ended bool
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline) && !ended; time.Sleep(250 * time.Millisecond) {
		end, ended = readTerminalEnd(dir, token)
	}
	if !ended || end.Code != 3 || end.Took < 900 || end.Took > 5000 {
		t.Fatalf("end %+v, ended %v", end, ended)
	}
	left, _ := os.ReadDir(dir)
	for _, e := range left {
		if !strings.HasPrefix(e.Name(), "claim-") && !strings.HasPrefix(e.Name(), "started-") {
			t.Fatalf("files left behind: %v (only the request's claim and note of its start stay)", left)
		}
	}
}

// The real thing in cmux, on this Mac, for a block a tap runs: the workspace
// opens and the command runs on its own, with no Return from anyone; the
// shell says it started and how it ended; and a second window handed the same
// request does not run it again.
func TestRunInCmuxOnThisMac(t *testing.T) {
	if os.Getenv("JEVONS_CMUX_LIVE") != "1" {
		t.Skip("opens a cmux workspace: set JEVONS_CMUX_LIVE=1")
	}
	call := func(args ...string) string {
		t.Helper()
		out, err := cmuxCall(context.Background(), args...)
		if err != nil {
			t.Fatalf("cmux %v: %v", args, err)
		}
		return out
	}
	const marker = "jevons-run-in-cmux-check"
	// !! and ... as written: the owner's own shell (oh-my-zsh sets hist_verify
	// and has global aliases) must run them as shown (re-review, 2026-12-23).
	text := "echo " + marker + "!! ... $((20+22))\nsleep 1; (exit 3)"
	dir := t.TempDir()
	token := terminalToken("live", "cmux-run")
	job := terminalJob{Text: text, Run: true, Dir: dir, Name: terminalWorkName("Live run check"), Token: token}
	files, err := prepareTerminal(dir, job)
	if err != nil {
		t.Fatal(err)
	}
	workspace, why, unsure := openInCmux(context.Background(), files, job)
	if why != "" || unsure {
		t.Fatalf("cmux was not used: %s (unsure %v)", why, unsure)
	}
	t.Cleanup(func() { _, _ = cmuxCall(context.Background(), "close-workspace", "--workspace", workspace) })
	if listed := call("--json", "workspace", "list"); !strings.Contains(listed, cmuxMark(token)) {
		t.Errorf("the workspace does not carry its request's mark %q", cmuxMark(token))
	}
	var end terminalEnd
	var ended bool
	mode := ""
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline) && !ended; time.Sleep(250 * time.Millisecond) {
		// The start note stays until the end is read, which takes both.
		if got, ok := readTerminalStart(dir, token); ok {
			mode = got
		}
		end, ended = readTerminalEnd(dir, token)
	}
	if !ended || end.Code != 3 || end.Took < 900 || end.Took > 5000 {
		t.Fatalf("end %+v, ended %v: the command did not run on its own", end, ended)
	}
	if mode != terminalModeRun {
		t.Fatalf("start note %q", mode)
	}
	screen := call("read-screen", "--workspace", workspace)
	t.Logf("workspace %s shows:\n%s", workspace, screen)
	if strings.Count(screen, marker+"!! ... 42") != 1 {
		t.Fatal("the command's output is not there exactly once")
	}
	if strings.Contains(screen, dir) {
		t.Fatal("the line that loaded the words is still on the screen")
	}

	// The same request again, in a second window: the claim is taken.
	again, err := prepareTerminal(dir, job)
	if err != nil {
		t.Fatal(err)
	}
	second, why, unsure := openInCmux(context.Background(), again, job)
	if why != "" || unsure {
		t.Fatalf("cmux was not used for the second window: %s (unsure %v)", why, unsure)
	}
	t.Cleanup(func() { _, _ = cmuxCall(context.Background(), "close-workspace", "--workspace", second) })
	var screen2 string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(250 * time.Millisecond) {
		screen2 = call("read-screen", "--workspace", second)
		if strings.Contains(screen2, "already started") {
			break
		}
	}
	if !strings.Contains(screen2, "already started") || strings.Contains(screen2, marker) {
		t.Fatalf("a second window ran or did not refuse the same request:\n%s", screen2)
	}
	if e, ok := readTerminalEnd(dir, token); ok {
		t.Fatalf("a second end was reported: %+v", e)
	}

	// Exercise the successful and still-running states in another workspace
	// owned by this test. The installed cmux cannot prove that a workspace
	// received no operator input, so both workspaces remain until test cleanup.
	success := terminalJob{Text: "echo jevons-cmux-success; sleep 2", Run: true, Dir: dir, Name: terminalWorkName("Live success check"), Token: terminalToken("live", "cmux-success")}
	files, err = prepareTerminal(dir, success)
	if err != nil {
		t.Fatal(err)
	}
	succeeded, why, unsure := openInCmux(context.Background(), files, success)
	if why != "" || unsure {
		t.Fatalf("cmux was not used: %s (unsure %v)", why, unsure)
	}
	t.Cleanup(func() { _, _ = cmuxCall(context.Background(), "close-workspace", "--workspace", succeeded) })
	observedRunning := false
	deadline := time.Now().Add(patience)
	for {
		if end, ended = readTerminalEnd(dir, success.Token); ended {
			break
		}
		if !observedRunning {
			if mode, _ := readTerminalStart(dir, success.Token); mode == terminalModeRun {
				out := call("read-screen", "--workspace", succeeded)
				if !strings.Contains(out, "jevons-cmux-success") {
					t.Fatal("the workspace did not show the success command")
				}
				observedRunning = true
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the success command did not finish")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !observedRunning {
		t.Fatal("the test did not observe the command while it was running")
	}
	if end.Code != 0 || end.Took < 1900 {
		t.Fatalf("success end: %+v", end)
	}
	call("list-panels", "--workspace", succeeded)
	call("list-panels", "--workspace", workspace)

}

// The real thing in cmux, on this Mac: a workspace Jevons opened, whose
// command has ended, is left alone while it is the selected one, is not taken
// for another request's, and is closed by its UUID once the owner has looked
// away; every other workspace is still there afterwards. It touches only the
// workspace it made, and puts the owner's selection back.
func TestACmuxWorkspaceClosesItselfOnThisMac(t *testing.T) {
	if os.Getenv("JEVONS_CMUX_LIVE") != "1" {
		t.Skip("opens a cmux workspace: set JEVONS_CMUX_LIVE=1")
	}
	ctx := context.Background()
	tabs := cmuxTabs()
	before, err := tabs.look(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var was string
	for id, tab := range before {
		if tab.Selected {
			was = id
		}
	}
	if was == "" {
		t.Fatal("cmux has no selected workspace to go back to")
	}
	dir := t.TempDir()
	token := terminalToken("live", "close")
	job := terminalJob{Text: "true", Run: true, Dir: dir, Name: terminalWorkName("Live close check"), Token: token}
	files, err := prepareTerminal(dir, job)
	if err != nil {
		t.Fatal(err)
	}
	// Whatever happens, the owner's selection goes back and every workspace
	// that carries this test's own mark goes: a create that cmux was slow to
	// answer returns no UUID and may still have made one (2026-12-25, at
	// load 200).
	t.Cleanup(func() {
		_, _ = cmuxCall(ctx, "select-workspace", "--workspace", was)
		left, err := tabs.look(ctx)
		if err != nil {
			t.Logf("cmux could not be asked what the test left: %v", err)
			return
		}
		for id, tab := range left {
			if _, old := before[id]; !old && tab.Mark == cmuxMark(token) {
				_ = tabs.close(ctx, id)
			}
		}
	})
	workspace, why, unsure := openInCmux(ctx, files, job)
	if why != "" || unsure {
		t.Fatalf("cmux was not used: %s (unsure %v)", why, unsure)
	}
	// The shell of a new workspace takes its time on a busy Mac.
	ended := false
	for deadline := time.Now().Add(patience); time.Now().Before(deadline) && !ended; time.Sleep(250 * time.Millisecond) {
		_, ended = peekTerminalEnd(dir, token)
	}
	if !ended {
		t.Fatal("the command never reported its end")
	}
	fact := terminalTabFact{device: "live", request: "close", workspace: workspace}
	look := func() map[string]cmuxTab {
		t.Helper()
		seen, err := tabs.look(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return seen
	}
	if how, why := tabs.settle(ctx, look(), fact); how != "" || !strings.Contains(why, "selected") {
		t.Fatalf("while selected: %q, %q", how, why)
	}
	if _, err := cmuxCall(ctx, "select-workspace", "--workspace", was); err != nil {
		t.Fatal(err)
	}
	// cmux answers the select before its windows show it.
	for deadline := time.Now().Add(patience); look()[strings.ToUpper(workspace)].Selected; time.Sleep(250 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the workspace stayed selected after another was chosen")
		}
	}
	other := fact
	other.request = "another"
	if how, why := tabs.settle(ctx, look(), other); how != "" || !strings.Contains(why, "description") {
		t.Fatalf("as another request's: %q, %q", how, why)
	}
	if how, why := tabs.settle(ctx, look(), fact); how != terminalClosedByJevons {
		t.Fatalf("not closed: %q, %q", how, why)
	}
	// cmux answers the close before its list shows it, too.
	after := look()
	for deadline := time.Now().Add(patience); ; time.Sleep(250 * time.Millisecond) {
		if _, still := after[strings.ToUpper(workspace)]; !still {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("cmux still lists the workspace")
		}
		after = look()
	}
	for id := range before {
		if _, ok := after[id]; !ok {
			t.Fatalf("workspace %s, which the test did not make, is gone", id)
		}
	}
	if how, _ := tabs.settle(ctx, after, fact); how != terminalClosedGone {
		t.Fatalf("a closed workspace read as %q", how)
	}
}
