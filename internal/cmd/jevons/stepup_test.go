// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/service"
)

const stepUpBody = `{"subject":"repo=app;head=abc","summary":"Publish app at abc","detail":[{"label":"README.md:3","text":"a term"}]}`

// scriptedStepUp answers a waiting request as the service would: the
// challenge stands as each status in turn, one per poll.
type scriptedStepUp struct {
	statuses []string
	ops      []string
	redeemed int
}

func (s *scriptedStepUp) ask(_ string, c service.StepUpCommand) (service.StepUpReply, error) {
	s.ops = append(s.ops, c.Op)
	reply := service.StepUpReply{ID: "c1", StepUp: true, Approvers: "Fold", Expires: time.Now().Add(10 * time.Minute).UnixMilli()}
	switch c.Op {
	case "request", "status":
		reply.Status = s.statuses[0]
		if len(s.statuses) > 1 {
			s.statuses = s.statuses[1:]
		}
		if reply.Status == "unread" {
			return service.StepUpReply{StepUp: true, Problem: "could not read"}, errors.New("could not read")
		}
	case "redeem":
		s.redeemed++
		reply.Redeemed, reply.Status = s.redeemed == 1, "approved"
	}
	return reply, nil
}

func runStepUp(t *testing.T, s *scriptedStepUp, args ...string) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := stepUp("", append([]string{"request", "--action", "publish"}, args...), strings.NewReader(stepUpBody), &out, &errOut, s.ask, func(time.Duration) {})
	return out.String(), err
}

// The waiting request passes only on an approval it spent itself, and says
// how it ended otherwise in its exit status.
func TestAWaitingStepUpPassesOnlyOnASpentApproval(t *testing.T) {
	s := &scriptedStepUp{statuses: []string{"pending", "pending", "approved"}}
	out, err := runStepUp(t, s, "--wait")
	if err != nil || out != "approved\n" || strings.Join(s.ops, ",") != "request,status,status,redeem" {
		t.Fatalf("%q %v %v", out, err, s.ops)
	}
	// A service that could not read its record for a moment has not answered.
	s = &scriptedStepUp{statuses: []string{"pending", "unread", "approved"}}
	if out, err := runStepUp(t, s, "--wait"); err != nil || out != "approved\n" {
		t.Fatalf("%q %v %v", out, err, s.ops)
	}
	for status, code := range map[string]int{"refused": exitRefused, "expired": exitLapsed, "cancelled": exitLapsed, "unavailable": exitUnavailable} {
		for _, statuses := range [][]string{{status}, {"pending", status}} {
			s := &scriptedStepUp{statuses: statuses}
			out, err := runStepUp(t, s, "--wait")
			var coded exitError
			if !errors.As(err, &coded) || coded.code != code || out != "" || s.redeemed != 0 {
				t.Fatalf("%v: %q %v", statuses, out, err)
			}
		}
	}
	// Approved, and another caller spent it first: not a pass.
	s = &scriptedStepUp{statuses: []string{"approved"}, redeemed: 1}
	if out, err := runStepUp(t, s, "--wait"); err == nil || out != "" {
		t.Fatalf("%q %v", out, err)
	}
	// A status this command does not know is not a pass either.
	for _, status := range []string{"spent", "unknown", "", "ok"} {
		s := &scriptedStepUp{statuses: []string{status}}
		if out, err := runStepUp(t, s, "--wait"); err == nil || out != "" {
			t.Fatalf("%s: %q %v", status, out, err)
		}
	}
	// Without --wait it only asks.
	s = &scriptedStepUp{statuses: []string{"pending"}}
	if out, err := runStepUp(t, s); err != nil || !strings.Contains(out, `"status":"pending"`) || len(s.ops) != 1 {
		t.Fatalf("%q %v", out, err)
	}
}

// The Mac's list of pairings says when it is not known which are approved,
// and the list of keys is then an error, not a Mac with none.
func TestApprovalsThatCannotBeReadAreNotSaidToBeNone(t *testing.T) {
	unread := func(string, service.StepUpCommand) (service.StepUpReply, error) {
		return service.StepUpReply{StepUp: true, Problem: "could not read"}, errors.New("could not read")
	}
	got := chatApprovals("", []service.Device{{ID: "d", Name: "Fold", Chat: true}}, unread)
	if p := got["d"]; p.Chat || !strings.Contains(p.Words, "not known whether it is approved") {
		t.Fatalf("%+v", got)
	}
	var out bytes.Buffer
	if err := stepUp("", []string{"keys"}, strings.NewReader(""), &out, &bytes.Buffer{}, unread, func(time.Duration) {}); err == nil || out.Len() != 0 {
		t.Fatalf("%q %v", out.String(), err)
	}
}

func TestStepUpReadsItsWordsFromStdinOnly(t *testing.T) {
	s := &scriptedStepUp{statuses: []string{"approved"}}
	for _, args := range [][]string{
		{"request", "--wait"},
		{"request", "--action", "publish", "the subject"},
		{"approve", "c1"},
		{"redeem", "c1"},
		{"status"},
		{},
	} {
		if err := stepUp("", args, strings.NewReader(stepUpBody), &bytes.Buffer{}, &bytes.Buffer{}, s.ask, func(time.Duration) {}); err == nil {
			t.Errorf("%v: accepted", args)
		}
	}
	for _, body := range []string{"", "{}", `{"subject":"s"}`, `not json`} {
		if err := stepUp("", []string{"request", "--action", "publish"}, strings.NewReader(body), &bytes.Buffer{}, &bytes.Buffer{}, s.ask, func(time.Duration) {}); err == nil {
			t.Errorf("%q: accepted", body)
		}
	}
	if len(s.ops) != 0 {
		t.Fatalf("asked the service: %v", s.ops)
	}
}

// The real command against the real service socket: with no device enrolled
// a request is unavailable, which is not a pass, and no op approves.
func TestStepUpCommandAgainstTheService(t *testing.T) {
	root, err := os.MkdirTemp("", "js-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	cfg := `{"thread":"scratch","connection":{"origin":"http://127.0.0.1:9","environment_id":"test","t3_access_token":"synthetic","expires_at":"2099-01-01T00:00:00Z"}}`
	if err = os.WriteFile(filepath.Join(root, "jevons.json"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := service.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	stop, err := s.StartNotices()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	var out bytes.Buffer
	err = stepUp(root, []string{"request", "--action", "publish", "--wait"}, strings.NewReader(stepUpBody), &out, &bytes.Buffer{}, service.StepUp, time.Sleep)
	var coded exitError
	if !errors.As(err, &coded) || coded.code != exitUnavailable || out.Len() != 0 {
		t.Fatalf("%q %v", out.String(), err)
	}
	if err = stepUp(root, []string{"keys"}, nil, &out, &bytes.Buffer{}, service.StepUp, time.Sleep); err != nil || !strings.Contains(out.String(), "No device is enrolled") {
		t.Fatalf("%q %v", out.String(), err)
	}
	// A device named to approve with no key is listed with why, and so is how the revocation list stands.
	out.Reset()
	listed := func(string, service.StepUpCommand) (service.StepUpReply, error) {
		return service.StepUpReply{StepUp: true, Unenrolled: []service.StepUpUnenrolled{{Device: "y4", Name: "Fold", Why: "Refused. As the device is told: the key is not kept in the device's secure hardware."}},
			Revocation: "Google's list of revoked attestation certificates: none (it has not been fetched yet)."}, nil
	}
	if err = stepUp(root, []string{"keys"}, nil, &out, &bytes.Buffer{}, listed, time.Sleep); err != nil ||
		!strings.Contains(out.String(), "No device is enrolled") || !strings.Contains(out.String(), "y4  Fold  Refused. As the device is told: the key is not kept") ||
		!strings.Contains(out.String(), "none (it has not been fetched yet)") {
		t.Fatalf("%q %v", out.String(), err)
	}
	for _, op := range []string{"approve", "answer", "offer"} {
		if _, err := service.StepUp(root, service.StepUpCommand{Op: op, ID: "c1", Device: "fold"}); err == nil {
			t.Fatalf("the service understood %q", op)
		}
	}
	if reply, err := service.StepUp(root, service.StepUpCommand{Op: "redeem", ID: "nothing"}); err != nil || reply.Redeemed {
		t.Fatalf("%+v %v", reply, err)
	}
}

// trustScript answers `jevons pad trust` as the service would: each trust
// with the next reply, each status with the next status.
type trustScript struct {
	trusts   []service.StepUpReply
	statuses []string
	asked    []service.StepUpCommand
}

func (s *trustScript) ask(_ string, c service.StepUpCommand) (service.StepUpReply, error) {
	s.asked = append(s.asked, c)
	reply := service.StepUpReply{StepUp: true, ID: "c1"}
	switch c.Op {
	case "trust", "forget":
		reply = s.trusts[0]
		s.trusts = s.trusts[1:]
	case "status":
		reply.Status = s.statuses[0]
		s.statuses = s.statuses[1:]
	}
	return reply, nil
}

// `jevons pad trust` gives nothing by itself. While a device approves it
// waits for the fingerprint; with none, the owner types the device's id at
// the terminal, and anything else leaves the device without chat.
func TestPadTrustWaitsForAFingerprintOrTheOwnersTypedWord(t *testing.T) {
	typed := func(line string, err error) func(string) (string, error) {
		return func(string) (string, error) { return line, err }
	}
	never := func(string) (string, error) { t.Fatal("asked at the terminal"); return "", nil }
	run := func(s *trustScript, confirm func(string) (string, error)) (string, error) {
		var out, errOut bytes.Buffer
		err := padTrust("", "dev1", &out, &errOut, s.ask, func(time.Duration) {}, confirm)
		return out.String(), err
	}
	pending := service.StepUpReply{StepUp: true, ID: "c1", Status: "pending", Approvers: "Fold", Expires: 1_800_000_600_000}
	// A device approves: it waits, and passes only on the approval.
	s := &trustScript{trusts: []service.StepUpReply{pending}, statuses: []string{"pending", "spent"}}
	if out, err := run(s, never); err != nil || out != "approved: it has chat\n" {
		t.Fatalf("%q %v", out, err)
	}
	for status, code := range map[string]int{"refused": exitRefused, "expired": exitLapsed, "cancelled": exitLapsed} {
		s := &trustScript{trusts: []service.StepUpReply{pending}, statuses: []string{status}}
		var exit exitError
		if out, err := run(s, never); !errors.As(err, &exit) || exit.code != code || out != "" {
			t.Fatalf("%s: %q %v", status, out, err)
		}
	}
	// Nobody can approve, and a device that could is paired: not the Mac's word.
	s = &trustScript{trusts: []service.StepUpReply{{StepUp: true, Status: "blocked", Note: "Fold is named to approve"}}}
	var exit exitError
	if _, err := run(s, never); !errors.As(err, &exit) || exit.code != exitUnavailable || len(s.asked) != 1 {
		t.Fatalf("%v %+v", err, s.asked)
	}
	// Nobody can: the owner's typed id, and only that, is the word.
	boot := service.StepUpReply{StepUp: true, Status: "bootstrap", Note: "No device can approve."}
	for _, line := range []string{"", "y", "yes", "dev2"} {
		s := &trustScript{trusts: []service.StepUpReply{boot}}
		if _, err := run(s, typed(line, nil)); err == nil || len(s.asked) != 1 || s.asked[0].Confirm {
			t.Fatalf("typing %q gave chat: %+v", line, s.asked)
		}
	}
	s = &trustScript{trusts: []service.StepUpReply{boot}}
	if _, err := run(s, typed("", errors.New("no terminal"))); err == nil || len(s.asked) != 1 {
		t.Fatalf("with no terminal: %v %+v", err, s.asked)
	}
	s = &trustScript{trusts: []service.StepUpReply{boot, {StepUp: true, Status: "trusted", Note: "Phone has chat, on the Mac's word."}}}
	if out, err := run(s, typed("dev1", nil)); err != nil || !strings.Contains(out, "on the Mac's word") || len(s.asked) != 2 || !s.asked[1].Confirm || s.asked[1].Device != "dev1" {
		t.Fatalf("%q %v %+v", out, err, s.asked)
	}
}

// `jevons stepup forget` waits for the fingerprint when the service says
// one is needed, and says forgotten only once it is.
func TestForgetWaitsForAFingerprintWhenOneIsNeeded(t *testing.T) {
	run := func(s *trustScript) (string, string, error) {
		var out, errOut bytes.Buffer
		err := stepUp("", []string{"forget", "dev1"}, strings.NewReader(""), &out, &errOut, s.ask, func(time.Duration) {})
		return out.String(), errOut.String(), err
	}
	s := &trustScript{trusts: []service.StepUpReply{{StepUp: true, Status: "forgotten"}}}
	if out, said, err := run(s); err != nil || out != "forgotten\n" || said != "" {
		t.Fatalf("%q %q %v", out, said, err)
	}
	pending := service.StepUpReply{StepUp: true, ID: "c1", Status: "pending", Approvers: "Fold, Pippa", Expires: 1_800_000_600_000}
	s = &trustScript{trusts: []service.StepUpReply{pending}, statuses: []string{"pending", "spent"}}
	if out, said, err := run(s); err != nil || out != "forgotten\n" || !strings.Contains(said, "takes a fingerprint") || !strings.Contains(said, "Fold, Pippa") {
		t.Fatalf("%q %q %v", out, said, err)
	}
	s = &trustScript{trusts: []service.StepUpReply{pending}, statuses: []string{"refused"}}
	var exit exitError
	if out, _, err := run(s); !errors.As(err, &exit) || exit.code != exitRefused || out != "" {
		t.Fatalf("%q %v", out, err)
	}
}
