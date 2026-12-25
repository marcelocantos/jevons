// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The service names a block's destructive command
// (testdata/terminal-destructive.json), and a tap never runs an unmarked
// block that holds one: it is typed for the owner. Nothing here runs a
// command; the blocks are only read.
func TestAnUnmarkedDestructiveBlockIsTypedNeverRun(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "terminal-destructive.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []struct{ Block, Holds string }
	}
	if err := json.Unmarshal(raw, &fixture); err != nil || len(fixture.Cases) == 0 {
		t.Fatalf("fixture: %v", err)
	}
	for _, c := range fixture.Cases {
		if got := terminalDestroys(c.Block); got != c.Holds {
			t.Errorf("%q holds %q, want %q", c.Block, got, c.Holds)
		}
		for marker, run := range map[string]bool{"": c.Holds == "", " run": true, " type-only": false} {
			blocks := topicTerminalBlocks(record{"id": "t", "detail": "```sh" + marker + "\n" + c.Block + "\n```"})
			if len(blocks) != 1 || blocks[0].Run != run {
				t.Errorf("```sh%s with %q: %+v, want run %t", marker, c.Block, blocks, run)
			}
		}
	}
	// A block typed in its place is told apart in the digest the pad sends
	// back, so a pad that drew it as one that runs is refused.
	a := topicTerminalBlocks(record{"id": "t", "detail": "```sh\nsudo true\n```"})[0]
	b := topicTerminalBlocks(record{"id": "t", "detail": "```sh run\nsudo true\n```"})[0]
	if a.Hash == b.Hash || !strings.HasPrefix(a.Prompt, "Run on the Mac") {
		t.Fatalf("%+v %+v", a, b)
	}
}
