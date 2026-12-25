// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"strings"
	"testing"
	"time"
)

// tap writes a request to run block 1 of the install topic, with the
// challenge and signature given, and has the service read it.
func (p *terminalPad) tap(t *testing.T, id string, at time.Time, challenge, signature string) {
	t.Helper()
	p.l.device.write(t, "INSERT INTO terminal_request (id, topic_id, part, n, hash, at, run, challenge, signature) VALUES (?, 'install', '', 1, ?, ?, 1, ?, ?)",
		id, terminalDigest("echo check", true, ""), at.UnixMilli(), challenge, signature)
	p.l.mu.Lock()
	err := p.l.takeTerminalRequests(at)
	p.l.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
}

func (p *terminalPad) ran() []terminalJob {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]terminalJob(nil), *p.jobs...)
}

// Run on Mac runs a command only with the owner's fingerprint on that very
// tap (docs/design/step-up.md): a signature by the device's enrolled key
// over the block's digest, its prompt and the request's id.
func TestRunOnMacRunsOnlyWithTheFingerprintOnThatTap(t *testing.T) {
	pad, s := terminalFixture(t, holdTopics(), []string{"fold"}, "fold", nil)
	hash := terminalDigest("echo check", true, "")
	if got := strings.Join(pad.l.chat.column(t, "SELECT prompt FROM terminal_block WHERE n = 1"), ","); got != "" && got != "Run on the Mac: echo check" {
		t.Fatalf("the prompt the pad is given: %q", got)
	}
	now := time.Now()
	step := func(n int) time.Time { return now.Add(time.Duration(n) * terminalGap) }
	// The pad is given the command whole as the lines its host draws before
	// the fingerprint, and the challenge holds their digest.
	detail := strings.Join(pad.l.chat.column(t, "SELECT detail || '|' || detail_digest FROM terminal_block WHERE n = 1"), ",")
	if want := stepUpDetailText(terminalDetail("echo check", "Install")); detail != want+"|"+outboundDigest([]byte(want)) || !strings.Contains(want, `"block":"echo check"`) {
		t.Fatalf("the detail the pad is given: %q", detail)
	}
	shown := stepUpDetailDigest(terminalDetail("echo check", "Install"))
	challenge := func(id, subject, summary string, at time.Time) string {
		return StepUpChallenge{Action: stepUpRunOnMac, Subject: subject, Summary: summary, Detail: shown, Nonce: id, Expires: at.Add(time.Minute).UnixMilli()}.Text()
	}
	const prompt = "Run on the Mac: echo check"

	// Signed for this block and this request: it runs.
	good := challenge("signed", hash, prompt, step(0))
	pad.tap(t, "signed", step(0), good, pad.finger.sign(good))
	if got := pad.answer(t, "signed"); got != "opened:" {
		t.Fatal(got)
	}
	if jobs := pad.ran(); len(jobs) != 1 || !jobs[0].Run {
		t.Fatalf("%+v", jobs)
	}

	// No fingerprint (an older bundle, a pad that cannot sign): the words
	// are typed for the owner's Return, never run, and the pad is told.
	pad.tap(t, "unsigned", step(1), "", "")
	if got := pad.answer(t, "unsigned"); got != "opened:" {
		t.Fatal(got)
	}
	if jobs := pad.ran(); len(jobs) != 2 || jobs[1].Run {
		t.Fatalf("an unsigned tap ran: %+v", jobs)
	}
	if got := strings.Join(pad.l.chat.column(t, "SELECT mode || ':' || note FROM terminal_run WHERE request = 'unsigned'"), ","); !strings.HasPrefix(got, "type:No fingerprint approval") {
		t.Fatalf("what the pad is told: %q", got)
	}

	// Everything else is refused, and nothing more is typed or run.
	other := newStepUpFinger(t)
	replay := challenge("signed", hash, prompt, step(0))
	otherBlock := challenge("other-block", terminalDigest("sudo make install", true, ""), prompt, step(4))
	otherPrompt := challenge("other-prompt", hash, "Run on the Mac: echo harmless", step(5))
	publish := StepUpChallenge{Action: "publish", Subject: hash, Summary: prompt, Detail: shown, Nonce: "other-action", Expires: step(6).Add(time.Minute).UnixMilli()}.Text()
	long := StepUpChallenge{Action: stepUpRunOnMac, Subject: hash, Summary: prompt, Detail: shown, Nonce: "long-lived", Expires: step(7).Add(time.Hour).UnixMilli()}.Text()
	// Signed over the summary alone, with no command drawn (an older bundle).
	blind := StepUpChallenge{Action: stepUpRunOnMac, Subject: hash, Summary: prompt, Detail: stepUpDetailDigest(nil), Nonce: "not-drawn", Expires: step(11).Add(time.Minute).UnixMilli()}.Text()
	wrongKey := challenge("wrong-key", hash, prompt, step(2))
	noSig := challenge("no-signature", hash, prompt, step(8))
	for i, try := range []struct{ id, challenge, signature string }{
		{"wrong-key", wrongKey, other.sign(wrongKey)},
		{"replayed", replay, pad.finger.sign(replay)}, // another request's approval
		{"other-block", otherBlock, pad.finger.sign(otherBlock)},
		{"other-prompt", otherPrompt, pad.finger.sign(otherPrompt)},
		{"other-action", publish, pad.finger.sign(publish)},
		{"long-lived", long, pad.finger.sign(long)},
		{"no-signature", noSig, ""},
		{"no-challenge", "", pad.finger.sign(good)},
		{"not-a-challenge", "run it", pad.finger.sign("run it")},
		{"not-drawn", blind, pad.finger.sign(blind)},
	} {
		pad.tap(t, try.id, step(2+i), try.challenge, try.signature)
		if got := pad.answer(t, try.id); !strings.HasPrefix(got, "refused:") || !strings.Contains(got, "fingerprint") {
			t.Fatalf("%s: %q", try.id, got)
		}
	}
	if jobs := pad.ran(); len(jobs) != 2 {
		t.Fatalf("a refused tap reached the Mac: %+v", jobs)
	}

	// A device whose key is not enrolled cannot run with any signature.
	s.stepup.forget("fold")
	late := challenge("unenrolled", hash, prompt, step(13))
	pad.tap(t, "unenrolled", step(13), late, pad.finger.sign(late))
	if got := pad.answer(t, "unenrolled"); !strings.Contains(got, "not enrolled") {
		t.Fatal(got)
	}
	if jobs := pad.ran(); len(jobs) != 2 {
		t.Fatalf("%+v", jobs)
	}
}

func TestTheRunPromptSaysWhatWillRun(t *testing.T) {
	for text, want := range map[string]string{
		"make gate":                        "Run on the Mac: make gate",
		"  make\tgate  ":                   "Run on the Mac: make gate",
		"cd ~/work\nmake":                  "Run on the Mac: cd ~/work (and 1 more line)",
		"\n\none\n\ntwo\nthree\n":          "Run on the Mac: one (and 2 more lines)",
		strings.Repeat("é", 100):           "Run on the Mac: " + strings.Repeat("é", 60) + "…",
		"echo " + strings.Repeat("x", 200): "Run on the Mac: echo " + strings.Repeat("x", 115) + "…",
	} {
		got := terminalPrompt(text)
		if got != want {
			t.Errorf("%q: %q", text, got)
		}
		// Whatever a block that can be opened holds, its prompt stands on a
		// challenge's line.
		if !stepUpValue(got, 200) {
			t.Errorf("%q cannot be a summary", got)
		}
	}
}
