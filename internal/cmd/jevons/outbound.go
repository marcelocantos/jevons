// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/marcelocantos/jevons/internal/service"
)

// maxOutboundInput bounds the words a proposal reads from stdin: a message
// is at most 2,000 bytes, and longer words go as a file.
const maxOutboundInput = 8 << 10

const outboundUsage = `usage: jevons outbound propose --to NAME [--spoken NICKNAME] [--number +614...] [--address ACI] [--file PATH] [--note WORDS] [--from WHO] < message.txt
       jevons outbound revise ID [--file PATH] [--note WORDS] [--from WHO] < message.txt
       jevons outbound status ID | withdraw ID | list | approvers | install-approvers
       jevons outbound nicknames | nickname NICKNAME NAME | nickname NICKNAME --remove

Proposes a message to a person (docs/design/outbound-messages.md). The owner
reads exactly what would be sent, and to whom, on a pad, and it is sent only
on their fingerprint over exactly that. There is no command that sends.

The message is on stdin, at most 2,000 bytes; longer words go as --file,
which the service reads now and holds as it is. A file is text (.txt, .md,
at most 64 KiB) or a picture (.png, .jpg, at most 256 KiB): only what the
owner's device shows whole before the fingerprint. Words and files hold no
control, zero-width or direction-changing characters, and no carriage
returns: what is shown is what is sent. --to is the person's name, plain
letters and digits; when they are in the owner's Signal contacts the owner
is shown their name there instead. A person not yet verified is found by
--address (their Signal account id), else by --number, else by that name,
and gets a card of their own first. --to "Note to Self" is the owner's own
account, whatever --number and --address say: it goes under a first line
that says an agent wrote it, naming --from. --note is for the owner and is not sent.
--from is shown as unchecked, and a revision's replaces the first proposer's.

--to may be what the owner calls someone. nicknames lists those names, each
with who it means and how often it was used. They are learned: a message the
owner approves, and that is sent, teaches who they meant by the name it was
proposed with. A name that could be several people proposes nothing and lists
them, most messaged first; propose again with --to the full name the owner
picked and --spoken the name they used. nickname says outright who a name
means, by their full name in the owner's Signal contacts, on the owner's word
only. It moves a name that meant someone else, and the owner is sent a notice
of it. A message says on its card and prompt when approving it would change
who a name means.

status prints the draft as JSON: Status is draft, sending, sent, failed,
unsure, changes (Changes holds what the owner asked for: revise it),
declined or withdrawn. For a sent draft, Delivery is waiting, late (their
phone has not received it within ten minutes), undelivered (nor within a
day: Jevons has stopped checking) or delivered, and absent
when the Signal sender cannot say or it went to Note to Self (Own), where no
receipt is expected. approvers prints the enrolled fingerprint keys as the
Signal sender's install-approvers reads them, for the first install only:
each key is then compared with the one that device itself shows ("Signal
approvers" on the device, Show this device's key), never with what this
Mac prints. After it, a device is taken off the list with a fingerprint
alone, from the "Signal approvers" card.

install-approvers adds a device once any approves. It is run by the owner
in a terminal on the Mac and takes both halves: it waits for an approving
device's fingerprint over the new list (the "Signal approvers" card), then
runs the sender's install-approvers under sudo with that signed list, where
the owner authenticates and compares each new key with the one its device
shows. Neither half alone changes the list.`

// How long install-approvers waits for the owner's fingerprint, and how
// often it asks the service whether it has come. The sender is run by
// outboundInstall: sudo, at this terminal, with the signed list on stdin.
var (
	outboundInstallWait = 5 * time.Minute
	outboundInstallPoll = time.Second
	outboundInstall     = func(signed []byte, out io.Writer) error {
		cmd := exec.Command("/usr/bin/sudo", "-u", "signalhelper", "/usr/local/libexec/signal-helper", "install-approvers")
		cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(signed), out, os.Stderr
		return cmd.Run()
	}
)

// outbound is `jevons outbound`. ask is service.Outbound, or a test's.
func outbound(root string, args []string, in io.Reader, out io.Writer, ask func(string, service.OutboundCommand) (service.OutboundReply, error)) error {
	usage := errors.New(outboundUsage)
	if len(args) == 0 {
		return usage
	}
	print := func(v any) error {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}
	body := func() (string, error) {
		raw, err := io.ReadAll(io.LimitReader(in, maxOutboundInput+1))
		if err != nil {
			return "", err
		}
		if len(raw) > maxOutboundInput {
			return "", errors.New("a message is at most 2,000 bytes; send longer words with --file")
		}
		// The one newline a shell adds at the end is not part of the words.
		return strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r"), nil
	}
	abs := func(path string) (string, error) {
		if path == "" {
			return "", nil
		}
		// The service reads the file, and its directory is not this one.
		return filepath.Abs(path)
	}
	switch args[0] {
	case "propose", "revise":
		fs := flag.NewFlagSet("outbound "+args[0], flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		c := service.OutboundCommand{Op: args[0]}
		rest := args[1:]
		if args[0] == "revise" {
			if len(rest) == 0 || rest[0] == "" || rest[0][0] == '-' {
				return usage
			}
			c.ID, rest = rest[0], rest[1:]
		} else {
			fs.StringVar(&c.ToName, "to", "", "the person's name, as the owner is shown it")
			fs.StringVar(&c.Spoken, "spoken", "", "the shorter name the owner used, once they said who they meant")
			fs.StringVar(&c.ToNumber, "number", "", "their number, +61...")
			fs.StringVar(&c.ToAddress, "address", "", "their Signal account id")
		}
		fs.StringVar(&c.From, "from", "", "who proposes or revises this, for the owner")
		file := fs.String("file", "", "a file to send with it")
		fs.StringVar(&c.Note, "note", "", "words for the owner, not sent")
		if err := fs.Parse(rest); err != nil || fs.NArg() != 0 {
			return usage
		}
		var err error
		if c.File, err = abs(*file); err != nil {
			return err
		}
		if c.Body, err = body(); err != nil {
			return err
		}
		reply, err := ask(root, c)
		if err != nil {
			return err
		}
		return print(reply.Draft)
	case "status", "withdraw":
		if len(args) != 2 || args[1] == "" {
			return usage
		}
		reply, err := ask(root, service.OutboundCommand{Op: args[0], ID: args[1]})
		if err != nil {
			return err
		}
		return print(reply.Draft)
	case "list":
		reply, err := ask(root, service.OutboundCommand{Op: "list"})
		if err != nil {
			return err
		}
		if reply.Drafts == nil {
			reply.Drafts = []service.OutboundDraftInfo{}
		}
		return print(reply.Drafts)
	case "nicknames", "nickname":
		c := service.OutboundCommand{Op: args[0]}
		switch {
		case args[0] == "nicknames" && len(args) == 1:
		case args[0] == "nickname" && len(args) == 3 && args[2] == "--remove":
			c.Op, c.Spoken = "nickname-remove", args[1]
		case args[0] == "nickname" && len(args) == 3 && !strings.HasPrefix(args[1], "-") && !strings.HasPrefix(args[2], "-"):
			c.Spoken, c.ToName = args[1], args[2]
		default:
			return usage
		}
		reply, err := ask(root, c)
		if err != nil {
			return err
		}
		if reply.Nicknames == nil {
			reply.Nicknames = []service.OutboundNickname{}
		}
		return print(reply.Nicknames)
	case "approvers":
		reply, err := ask(root, service.OutboundCommand{Op: "approvers"})
		if err != nil {
			return err
		}
		if reply.Approvers == nil {
			return errors.New("the service did not say which keys approve")
		}
		if len(reply.Approvers.Keys) == 0 {
			return errors.New("no device is enrolled to approve with a fingerprint")
		}
		return print(reply.Approvers)
	case "install-approvers":
		if len(args) != 1 {
			return usage
		}
		reply, err := ask(root, service.OutboundCommand{Op: "approvers-signed"})
		switch {
		case err != nil:
			return err
		case reply.First:
			return errors.New("no device approves at the Signal sender yet. The first list is typed in, with no fingerprint:\n" +
				"  jevons outbound approvers | sudo -u signalhelper /usr/local/libexec/signal-helper install-approvers")
		case !reply.Adds && len(reply.Signed) == 0:
			return errors.New("every device enrolled in Jevons already approves at the Signal sender: there is none to add. " +
				"A device is taken off the list from the \"Signal approvers\" card, with a fingerprint alone")
		}
		if len(reply.Signed) == 0 {
			fmt.Fprintln(out, "Waiting for your fingerprint. On a device that already approves Signal messages, open the\n"+
				"\"Signal approvers\" card in Jevons and tap \"Approve this list for the Mac with fingerprint\".\n"+
				"Before the fingerprint, that device's screen marks each new key NEW: compare it there with the\n"+
				"new device's own screen (\"Show this device's key\" on it). If any group differs, cancel.")
		}
		for waited := time.Duration(0); len(reply.Signed) == 0; waited += outboundInstallPoll {
			if waited >= outboundInstallWait {
				return errors.New("no fingerprint approval came. Nothing was changed")
			}
			time.Sleep(outboundInstallPoll)
			if reply, err = ask(root, service.OutboundCommand{Op: "approvers-signed"}); err != nil {
				return err
			}
		}
		fmt.Fprintln(out, "Signed. The Signal sender now asks for your Mac password or Touch ID, then shows the new key.")
		failed := outboundInstall(reply.Signed, out)
		// Whatever happened, the service reads the list from the sender.
		if _, err := ask(root, service.OutboundCommand{Op: "approvers-asked"}); err != nil && failed == nil {
			return err
		}
		if failed != nil {
			// It may have refused, been cancelled, or stopped part way: only
			// it knows, and it has said so above. The card reads its list.
			return fmt.Errorf("the Signal sender ended with an error (%v). What it printed above says whether it changed anything; "+
				"the \"Signal approvers\" card in Jevons shows the list it holds now", failed)
		}
		return nil
	}
	return usage
}
