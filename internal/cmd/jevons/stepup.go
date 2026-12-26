// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/marcelocantos/jevons/internal/service"
)

// How `jevons stepup request --wait` ends, for a script to tell apart. Any
// other failure is 1.
const (
	exitRefused     = 3
	exitLapsed      = 4
	exitUnavailable = 5
)

// exitError is an error that names the process's exit status.
type exitError struct {
	code int
	msg  string
}

func (e exitError) Error() string { return e.msg }

// stepUpPoll is how often a waiting request asks how its challenge stands.
const stepUpPoll = time.Second

// maxStepUpInput bounds what a request reads from stdin.
const maxStepUpInput = 32 << 10

const stepUpUsage = `usage: jevons stepup request --action ACTION [--ttl 10m] [--wait] < request.json
       jevons stepup status ID | cancel ID    (the request's secret on stdin)
       jevons stepup keys | forget DEVICE

A request asks the owner to approve one especially unsafe action with a
fingerprint on a pad (docs/design/step-up.md). request.json, on stdin so
that no other process can read it, is
  {"subject": "what exactly is approved, one line",
   "summary": "the line the owner reads at the fingerprint prompt",
   "detail": [{"label": "...", "text": "..."}]}
With --wait it exits 0 only when the owner approved this request and this
call spent the approval; 3 refused, 4 lapsed or withdrawn, 5 when no device
can approve, 1 for anything else. There is no command that approves. The
card says who asked, as this command's surroundings tell it, not checked.

Without --wait it prints the request's id and its secret. status and cancel
take the secret on stdin: the id is on the pads and is no proof of who asked.
A request asked again in the same words takes the first one's place.

forget drops a device's enrolled key. While another device approves, it
waits for a fingerprint on one of them (same exit statuses); with no other
approver the key is dropped at once, and every pad is warned.

JEVONS_HOME chooses which service answers. A caller that acts on the answer
must set it itself to the installed service's home (its LaunchAgent names
it), as scripts/confidential-check does, and never inherit it.`

// stillPending asks how a request that waits stands now. A service that
// answers that it cannot read its record says nothing of the request, which
// then still waits, until it would have lapsed.
func stillPending(was service.StepUpReply, ask func(string, service.StepUpCommand) (service.StepUpReply, error), root string, c service.StepUpCommand) (service.StepUpReply, error) {
	reply, err := ask(root, c)
	if err != nil && reply.StepUp && time.Now().UnixMilli() < was.Expires {
		return was, nil
	}
	return reply, err
}

// waitStepUp waits for the owner's answer to a challenge the service made
// of its own accord (a forget, a pairing's chat), which the approval itself
// carries out: nil once it is approved, an exitError otherwise. A reply
// that is not pending is already settled.
func waitStepUp(root string, reply service.StepUpReply, ask func(string, service.StepUpCommand) (service.StepUpReply, error), sleep func(time.Duration)) error {
	id := reply.ID
	for reply.Status == "pending" {
		sleep(stepUpPoll)
		var err error
		if reply, err = stillPending(reply, ask, root, service.StepUpCommand{Op: "status", ID: id}); err != nil {
			return fmt.Errorf("the Jevons service stopped answering while waiting: %w", err)
		}
	}
	switch reply.Status {
	case "approved", "spent", "forgotten", "trusted":
		return nil
	case "refused":
		return exitError{exitRefused, "The owner refused."}
	case "expired":
		return exitError{exitLapsed, "The owner did not answer before the request lapsed. Nothing changed."}
	case "cancelled":
		return exitError{exitLapsed, "The request was withdrawn: what it asked about changed meanwhile. Nothing was approved."}
	}
	return fmt.Errorf("the request ended as %q", reply.Status)
}

// padTrust is `jevons pad trust ID`: ask that a pairing have chat. While a
// device approves with a fingerprint, this only asks it (again), and waits.
// With none, the service says so (bootstrap) and the owner confirms at the
// terminal by typing the device's id; confirm reads that line. The typing
// is this command's care, not the service's check: the confirmed request is
// one any process of the owner's can send (docs/design/step-up.md).
func padTrust(root, id string, out, errOut io.Writer, ask func(string, service.StepUpCommand) (service.StepUpReply, error), sleep func(time.Duration), confirm func(prompt string) (string, error)) error {
	reply, err := ask(root, service.StepUpCommand{Op: "trust", Device: id})
	if err != nil {
		return err
	}
	if reply.Status == "bootstrap" {
		typed, err := confirm(reply.Note + "\nType the device's id to give it chat, or anything else to leave it without: ")
		if err != nil {
			return fmt.Errorf("this needs the owner at a terminal: %w", err)
		}
		if typed != id {
			return errors.New("not confirmed: nothing changed")
		}
		if reply, err = ask(root, service.StepUpCommand{Op: "trust", Device: id, Confirm: true}); err != nil {
			return err
		}
		if reply.Status != "trusted" {
			return fmt.Errorf("it was not given chat (%s): %s", reply.Status, reply.Note)
		}
	}
	switch reply.Status {
	case "open", "trusted":
		fmt.Fprintln(out, reply.Note)
		return nil
	case "blocked":
		return exitError{exitUnavailable, reply.Note}
	case "refused":
		// Refused on a pad, and that stands its time against the Mac too.
		return exitError{exitRefused, reply.Note}
	case "pending":
		fmt.Fprintf(errOut, "Waiting for the owner's fingerprint on %s, until %s.\n", reply.Approvers, time.UnixMilli(reply.Expires).Format("15:04:05"))
		if err := waitStepUp(root, reply, ask, sleep); err != nil {
			return err
		}
		fmt.Fprintln(out, "approved: it has chat")
		return nil
	}
	return fmt.Errorf("the request ended as %q", reply.Status)
}

// terminalLine asks a question on the controlling terminal and reads the
// answer there, so that neither a pipe nor a redirect answers it.
func terminalLine(prompt string) (string, error) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return "", errors.New("open a local terminal")
	}
	defer tty.Close()
	if _, err := fmt.Fprint(tty, prompt); err != nil {
		return "", err
	}
	line, err := bufio.NewReader(tty).ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// stepUp is `jevons stepup`. ask is service.StepUp, or a test's.
func stepUp(root string, args []string, in io.Reader, out, errOut io.Writer, ask func(string, service.StepUpCommand) (service.StepUpReply, error), sleep func(time.Duration)) error {
	usage := errors.New(stepUpUsage)
	if len(args) == 0 {
		return usage
	}
	one := func(op string) (service.StepUpReply, error) {
		if len(args) != 2 || args[1] == "" {
			return service.StepUpReply{}, usage
		}
		if op == "forget" {
			return ask(root, service.StepUpCommand{Op: op, Device: args[1]})
		}
		c := service.StepUpCommand{Op: op, ID: args[1]}
		// Typed at a terminal there is no secret to read, and nothing to wait for.
		f, isFile := in.(*os.File)
		info, statErr := os.FileInfo(nil), error(nil)
		if isFile {
			info, statErr = f.Stat()
		}
		if in != nil && !(isFile && (statErr != nil || info.Mode()&os.ModeCharDevice != 0)) {
			secret, err := io.ReadAll(io.LimitReader(in, 256))
			if err != nil {
				return service.StepUpReply{}, err
			}
			c.Secret = strings.TrimSpace(string(secret))
		}
		return ask(root, c)
	}
	switch args[0] {
	case "status", "cancel":
		reply, err := one(args[0])
		if err != nil {
			return err
		}
		fmt.Fprintln(out, reply.Status)
		return nil
	case "forget":
		reply, err := one("forget")
		if err != nil {
			return err
		}
		if reply.Status == "pending" {
			fmt.Fprintf(errOut, "Another device approves, so forgetting this key takes a fingerprint. Waiting for it on %s, until %s.\n",
				reply.Approvers, time.UnixMilli(reply.Expires).Format("15:04:05"))
		}
		if err := waitStepUp(root, reply, ask, sleep); err != nil {
			return err
		}
		fmt.Fprintln(out, "forgotten")
		return nil
	case "keys":
		if len(args) != 1 {
			return usage
		}
		reply, err := ask(root, service.StepUpCommand{Op: "keys"})
		if err != nil {
			return err
		}
		if len(reply.Keys) == 0 {
			fmt.Fprintln(out, "No device is enrolled to approve with a fingerprint.")
		}
		for _, k := range reply.Keys {
			state := "can approve"
			switch {
			case !k.Listed:
				state = "not listed in step_up_devices, or not paired with chat"
			case k.Blocked && k.Platform == "":
				state = "cannot approve: it has not said what kind of device it is since this was recorded; open Jevons on it"
			case k.Blocked:
				state = "cannot approve: an iPhone, iPad or Mac app is not an approver yet"
			case k.Changed:
				state = "can approve with its enrolled key; a different key waits for another device's approval"
			}
			proof := map[string]string{"strongbox": "attested by its hardware (StrongBox)", "tee": "attested by its hardware (TEE)",
				"software": "a lab's software key", "approved": "no hardware proof; approved by another device's fingerprint"}[k.Proof]
			if proof == "" {
				proof = "proof unknown"
			}
			fmt.Fprintf(out, "%s  %s  key %.16s  enrolled %s  %s  %s\n", k.Device, k.Name, k.Key, time.UnixMilli(k.EnrolledAt).Format("2006-01-02 15:04"), proof, state)
		}
		if reply.Gated {
			fmt.Fprintln(out, "\nPairings with chat on (each needs a fingerprint's approval to have it):")
			for _, p := range reply.Pairings {
				fmt.Fprintf(out, "  %s  %s  %s\n", p.Device, p.Name, p.Words)
			}
		}
		if len(reply.Unenrolled) > 0 {
			fmt.Fprintln(out, "\nNamed in step_up_devices, with no key enrolled:")
			for _, u := range reply.Unenrolled {
				fmt.Fprintf(out, "  %s  %s  %s\n", u.Device, u.Name, u.Why)
			}
		}
		if reply.Revocation != "" {
			fmt.Fprintln(out, "\n"+reply.Revocation)
		}
		if len(reply.Changes) > 0 {
			fmt.Fprintln(out, "\nChanges to who approves, each warned of on the pads:")
			for _, c := range reply.Changes {
				fmt.Fprintln(out, "  "+c)
			}
		}
		return nil
	case "request":
	default:
		return usage
	}
	fs := flag.NewFlagSet("stepup request", flag.ContinueOnError)
	action := fs.String("action", "", "what kind of action is asked for, a lowercase slug such as publish")
	ttl := fs.Duration("ttl", 0, "how long the request waits for the owner (default 10m, at most 15m)")
	wait := fs.Bool("wait", false, "wait for the owner's answer and spend the approval")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || *action == "" || *ttl < 0 {
		return usage
	}
	data, err := io.ReadAll(io.LimitReader(in, maxStepUpInput+1))
	if err != nil {
		return err
	}
	var body struct {
		Subject string               `json:"subject"`
		Summary string               `json:"summary"`
		Detail  []service.StepUpLine `json:"detail"`
	}
	if len(data) > maxStepUpInput || json.Unmarshal(data, &body) != nil || body.Subject == "" || body.Summary == "" {
		return errors.New("stepup request reads {\"subject\", \"summary\", \"detail\"} as JSON from stdin")
	}
	reply, err := ask(root, service.StepUpCommand{Op: "request", Action: *action, Subject: body.Subject, Summary: body.Summary, Detail: body.Detail, TTL: int(ttl.Seconds()), From: callerHere().from()})
	if err != nil {
		return err
	}
	if !*wait {
		return json.NewEncoder(out).Encode(map[string]any{"id": reply.ID, "secret": reply.Secret, "status": reply.Status, "expires": reply.Expires})
	}
	if reply.Status == "pending" {
		fmt.Fprintf(errOut, "Waiting for the owner's fingerprint on %s, until %s.\n", reply.Approvers, time.UnixMilli(reply.Expires).Format("15:04:05"))
	}
	id, secret := reply.ID, reply.Secret
	for reply.Status == "pending" {
		sleep(stepUpPoll)
		if reply, err = stillPending(reply, ask, root, service.StepUpCommand{Op: "status", ID: id, Secret: secret}); err != nil {
			// The service went away while the owner was deciding. Asking
			// again takes this request's place.
			return fmt.Errorf("the Jevons service stopped answering while waiting: %w", err)
		}
	}
	switch reply.Status {
	case "approved":
		spent, err := ask(root, service.StepUpCommand{Op: "redeem", ID: id, Secret: secret})
		if err != nil {
			return err
		}
		if !spent.Redeemed {
			return fmt.Errorf("the approval could not be used (%s)", spent.Status)
		}
		fmt.Fprintln(out, "approved")
		return nil
	case "refused":
		return exitError{exitRefused, "The owner refused. The same request is refused for the next half hour without asking again."}
	case "unavailable":
		return exitError{exitUnavailable, "No device is enrolled to approve with a fingerprint (step_up_devices in jevons.json, and a pad that has started since)."}
	case "expired":
		return exitError{exitLapsed, "The owner did not answer before the request lapsed."}
	case "cancelled":
		return exitError{exitLapsed, "The request was withdrawn."}
	case "spent":
		return errors.New("that approval was already used by another caller")
	}
	return fmt.Errorf("the request ended as %q", reply.Status)
}
