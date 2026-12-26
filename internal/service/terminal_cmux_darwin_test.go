// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

//go:build darwin

package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeCmuxScript is a cmux command line that misbehaves as a loaded Mac's does. It
// is run by the real cmuxCall. Each call is logged by its verb; FAULT names
// what the first call (or every call) of a verb does:
//
//	<verb>.timeout1   the first reports the command line's timeout
//	<verb>.timeout    all report the timeout
//	<verb>.stale1     the first says cmux does not know the workspace
//	<verb>.stale      the first workspace is never known
//	create.made1      the first creates and then reports a timeout
//	ping.block       ping blocks until its caller cancels
//	all.slow         every call takes a while
const fakeCmuxScript = `#!/bin/sh
d='@DIR@'
verb=
for a in "$@"; do
  case $a in
    ping|send|tree|close-workspace|list-pane-surfaces|create) verb=$a; break ;;
  esac
done
n=$(( $(cat "$d/$verb.n" 2>/dev/null || echo 0) + 1 ))
echo $n > "$d/$verb.n"
echo "$verb $*" >> "$d/calls"
uuid() { printf '00000000-0000-4000-8000-%012d' "$1"; }
timeout() { echo 'Error: Command timed out' >&2; exit 1; }
[ -e "$d/all.slow" ] && sleep 0.3
[ -e "$d/$verb.block" ] && exec /bin/cat "$d/$verb.block"
[ -e "$d/$verb.timeout" ] && timeout
[ $n = 1 ] && [ -e "$d/$verb.timeout1" ] && timeout
if { [ $n = 1 ] && [ -e "$d/$verb.stale1" ]; } || { [ -e "$d/$verb.stale" ] && echo "$*" | grep -q "$(uuid 1)"; }; then
  echo 'Error: Workspace ref not found: workspace:1000160043' >&2; exit 1
fi
case $verb in
  ping) echo PONG ;;
  create)
    while [ $# -gt 0 ]; do [ "$1" = --description ] && mark=$2; shift; done
    k=$(( $(cat "$d/made" 2>/dev/null || echo 0) + 1 )); echo $k > "$d/made"
    echo "$k $mark" >> "$d/marks"
    [ $n = 1 ] && [ -e "$d/create.made1" ] && timeout
    printf '{"workspace_id":"%s","surface_id":"%s"}\n' "$(uuid $k)" "$(uuid $((k+100)))" ;;
  list-pane-surfaces)
    k=$(echo "$*" | sed 's/.*-8000-0*//')
    printf '{"surfaces":[{"id":"%s","type":"terminal"}]}\n' "$(uuid $((k+100)))" ;;
  tree)
    printf '{"windows":[{"workspaces":[{"id":"%s","description":"someone else"}' "$(uuid 999)"
    [ -e "$d/marks" ] && while read k mark; do printf ',{"id":"%s","description":"%s"}' "$(uuid $k)" "$mark"; done < "$d/marks"
    echo ']}]}' ;;
  *) echo OK ;;
esac
`

// useFakeCmux puts the fake in cmux's place and records what was asked of it.
func useFakeCmux(t *testing.T, faults ...string) (calls func(verb string) int, log func() string) {
	t.Helper()
	d := t.TempDir()
	cli := filepath.Join(d, "cmux")
	if err := os.WriteFile(cli, []byte(strings.ReplaceAll(fakeCmuxScript, "@DIR@", d)), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range faults {
		path := filepath.Join(d, f)
		var err error
		if strings.HasSuffix(f, ".block") {
			err = syscall.Mkfifo(path, 0o600)
		} else {
			err = os.WriteFile(path, nil, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	wasCLI, wasStep, wasNew, wasFront, wasLaunch, wasPing := cmuxCLI, cmuxStep, cmuxNewWait, cmuxFront, cmuxLaunch, cmuxPing
	t.Cleanup(func() {
		cmuxCLI, cmuxStep, cmuxNewWait, cmuxFront, cmuxLaunch, cmuxPing = wasCLI, wasStep, wasNew, wasFront, wasLaunch, wasPing
	})
	cmuxCLI, cmuxStep, cmuxNewWait = cli, patience, patience
	// Never the real app.
	cmuxFront = func(context.Context) {}
	cmuxLaunch = func(context.Context) error { t.Error("cmux was started"); return nil }
	calls = func(verb string) int {
		b, _ := os.ReadFile(filepath.Join(d, verb+".n"))
		n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		return n
	}
	log = func() string { b, _ := os.ReadFile(filepath.Join(d, "calls")); return string(b) }
	return calls, log
}

// Every way a slow or forgetful cmux behaves ends in a cmux workspace that was
// sent the line once.
func TestASlowCmuxStillGetsTheCommand(t *testing.T) {
	for _, c := range []struct {
		name           string
		faults         []string
		creates, sends int
		workspace      int
	}{
		{"slow", []string{"all.slow"}, 1, 1, 1},
		{"ping answered after a timeout", []string{"ping.timeout1"}, 1, 1, 1},
		{"create not answered, nothing made", []string{"create.timeout1"}, 2, 1, 1},
		{"create made it and was not answered", []string{"create.made1"}, 1, 1, 1},
		{"list answered after a timeout", []string{"list-pane-surfaces.timeout1"}, 1, 1, 1},
		{"a new workspace not yet known", []string{"list-pane-surfaces.stale1"}, 1, 1, 1},
		{"a workspace never known is replaced", []string{"list-pane-surfaces.stale"}, 2, 1, 2},
		{"stale at the send", []string{"send.stale1"}, 2, 2, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			calls, log := useFakeCmux(t, c.faults...)
			if c.name == "a workspace never known is replaced" {
				cmuxNewWait = -time.Second // That workspace's grace period is already over.
			}
			var recorded []string
			job := terminalJob{Name: "Jevons · fake", Token: terminalToken("fake", c.name), recordWorkspace: func(id string) error {
				recorded = append(recorded, id)
				return nil
			}}
			window, why, unsure := openInCmux(context.Background(), terminalFiles{line: "true"}, job)
			want := fmt.Sprintf("00000000-0000-4000-8000-%012d", c.workspace)
			if why != "" || unsure || window != want {
				t.Fatalf("window %q, why %q, unsure %v\n%s", window, why, unsure, log())
			}
			if calls("create") != c.creates || calls("send") != c.sends || len(recorded) == 0 || recorded[len(recorded)-1] != want {
				t.Fatalf("%d creates, %d sends, recorded %v\n%s", calls("create"), calls("send"), recorded, log())
			}
		})
	}
}

// A cmux that never answers refuses the tap, saying so on the card, after one
// more try; nothing else is opened.
func TestACmuxThatDoesNotAnswerRefusesTheTap(t *testing.T) {
	for _, c := range []struct {
		fault, verb string
		tries       int
	}{
		{"ping.timeout", "ping", 2},
		{"create.timeout", "create", 2},
		{"list-pane-surfaces.timeout", "list-pane-surfaces", 2},
	} {
		t.Run(c.fault, func(t *testing.T) {
			calls, log := useFakeCmux(t, c.fault)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if c.verb == "ping" {
				ping := cmuxPing
				cmuxPing = func(ctx context.Context) error {
					err := ping(ctx)
					if calls("ping") == c.tries {
						cancel() // The retry budget ends after cmux has had its second chance.
					}
					return err
				}
			}
			dir := t.TempDir()
			opened, err := openOnMac(ctx, dir, terminalJob{Text: "true", Run: true, Name: "n", Token: terminalToken("fake", c.fault)})
			if err == nil || err.Error() != "cmux didn't respond; tap to try again." || opened != (terminalOpened{}) {
				t.Fatalf("opened %+v, err %v\n%s", opened, err, log())
			}
			if calls(c.verb) != c.tries || calls("send") != 0 {
				t.Fatalf("%d calls of %s, %d sends\n%s", calls(c.verb), c.verb, calls("send"), log())
			}
			if left, _ := os.ReadDir(dir); len(left) != 0 {
				t.Fatalf("files left: %v", left)
			}
		})
	}
}

func TestCmuxCallCancelsASilentChild(t *testing.T) {
	calls, _ := useFakeCmux(t, "ping.block")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := cmuxCall(ctx, "ping")
		done <- err
	}()
	waitUntil(t, "cmux received the ping", func() bool { return calls("ping") == 1 })
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, errCmuxSilent) {
			t.Fatalf("cancelled ping returned %v", err)
		}
	case <-time.After(patience):
		t.Fatal("the cancelled ping never returned")
	}
}

// A send cmux does not confirm may be running: it is never sent again, which
// would type into it, and the tap counts as opened in cmux.
func TestAnUnconfirmedSendIsNotSentAgain(t *testing.T) {
	calls, _ := useFakeCmux(t, "send.timeout")
	opened, err := openOnMac(context.Background(), t.TempDir(), terminalJob{Text: "true", Run: true, Name: "n", Token: terminalToken("fake", "send")})
	if err != nil || opened.Via != "cmux" || !strings.HasPrefix(opened.Note, terminalUnconfirmed) || calls("send") != 1 {
		t.Fatalf("opened %+v, err %v, %d sends", opened, err, calls("send"))
	}
}

// The owner's complaint (2026-12-25): a command never goes to another app.
func TestRunOnMacOpensNoOtherApp(t *testing.T) {
	src, err := os.ReadFile("terminal_darwin.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, other := range []string{"osascript", `application "Terminal"`, "Terminal.app", "iTerm"} {
		if strings.Contains(string(src), other) {
			t.Errorf("terminal_darwin.go mentions %q", other)
		}
	}
}
