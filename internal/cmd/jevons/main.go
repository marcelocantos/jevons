// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
	"github.com/marcelocantos/jevons/internal/service"
)

func main() {
	if done, err := packaged(os.Args[1:], os.Stdout, os.Stderr); done || err != nil {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(service.ErrWriter(), err)
		if coded := (exitError{}); errors.As(err, &coded) {
			os.Exit(coded.code)
		}
		os.Exit(1)
	}
}
func run() error {
	if len(os.Args) > 1 && os.Args[1] == "migrate-answers" {
		flags := flag.NewFlagSet("migrate-answers", flag.ContinueOnError)
		journal := flags.String("journal", "", "absolute path of the earlier choices journal")
		history := flags.String("history", "", "stream of historical topics.json snapshots")
		if err := flags.Parse(os.Args[2:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || *journal == "" || *history == "" {
			return errors.New("usage: jevons migrate-answers --journal FILE --history FILE")
		}
		f, err := os.Open(*history)
		if err != nil {
			return err
		}
		defer f.Close()
		report, err := service.MigrateAnswers(*journal, f)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(report)
	}
	if len(os.Args) > 1 && os.Args[1] == "location" {
		return location(os.Args[2:])
	}
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		// The agent tools (mcp.go). It finds the installed service's home
		// itself and does not read JEVONS_HOME.
		return mcpMain(os.Args[2:])
	}
	if len(os.Args) > 1 && os.Args[1] == "review" {
		// The conductor of review mode, beside the service: it holds no key
		// and needs no JEVONS_HOME (review.go, internal/review).
		return reviewCommand(os.Args[2:])
	}
	if len(os.Args) > 1 && os.Args[1] != "lab" {
		return local(os.Args[1:])
	}
	if len(os.Args) < 2 {
		return errors.New("usage: jevons notify raise|clear | open | applet | memory | stepup | signal | mcp | outbound | serve | connect | pad | presence | why TOPIC | lab --home EMPTY_DIRECTORY [--addr 127.0.0.1:0] [--offline-first]")
	}
	fs := flag.NewFlagSet("lab", flag.ContinueOnError)
	home := fs.String("home", "", "empty scratch directory")
	addr := fs.String("addr", "127.0.0.1:0", "loopback address")
	stepUpSocket := fs.Bool("step-up", false, "answer `jevons stepup` requests on the notice socket in --home, as the service does, for the lab's own step-up")
	bundleJourney := fs.Bool("bundle-journey", false, "keep the synthetic pairing and publication across a lab restart")
	offline := fs.Bool("offline-first", false, "fail the first bundle request")
	interrupt := fs.Bool("interrupt-first-sync", false, "interrupt the first device and chat exchanges")
	transcript := fs.String("transcript", "", "a JSON array of messages to show instead of the seeded two")
	stream := fs.Bool("stream", false, "with --transcript, add to a reply still being written every second")
	liveVoice := fs.Bool("live-voice", false, "use the real Soniox and Google keys from the login keychain for voice")
	relayVoice := fs.Bool("relay-voice", false, "refuse direct voice credentials, so devices use the relayed path")
	usageTrend := fs.Bool("usage-trend", false, "count the owner's real usage trend from mnemo and git, read only")
	usageLimits := fs.Bool("usage-limits", false, "read plan usage from the Mac's usage plugin")
	machine := fs.Bool("machine", false, "show this Mac's Loadmon status (read only)")
	machinePort := fs.Int("machine-port", 0, "with --machine: read a Loadmon stand-in on this local port")
	usageLimitsPort := fs.Int("usage-limits-port", 0, "with --usage-limits: use this local source port for the lab")
	devicePort := fs.Int("device-port", 0, "with --refuse-voice or --record-voice: the loopback port a device reaches the lab on, when it is not the one the lab listens on (adb reverse)")
	recordVoice := fs.Bool("record-voice", false, "a recogniser of the lab's own that keeps in --home exactly what each stream was sent and when; no keys and no provider")
	slowVoice := fs.Duration("slow-voice", 0, "with --live-voice: answer each dictation's own credential, and with --refuse-voice start refuse the start, this late")
	wakeFCM := fs.String("wake-fcm", "", "wake the lab device through FCM with the service account in this login keychain item (service/account)")
	wakeAPNs := fs.String("wake-apns", "", "wake the lab device through APNs with the signing key in this login keychain item (service/key id)")
	wakeTeam := fs.String("wake-apns-team", "", "with --wake-apns: the Apple team that owns the key")
	refuseVoice := fs.String("refuse-voice", "", "with --live-voice: grant dictation credentials only at the tap, for a provider of the lab's own that refuses the socket (socket) or the stream's start (start)")
	if err := fs.Parse(os.Args[2:]); err != nil {
		return err
	}
	host, _, err := net.SplitHostPort(*addr)
	if err != nil || !net.ParseIP(host).IsLoopback() || fs.NArg() != 0 {
		return errors.New("lab requires a numeric loopback address")
	}
	entries, err := os.ReadDir(*home)
	resume := *bundleJourney && len(entries) == 1 && entries[0].Name() == "bundle-lab.json"
	if err != nil || (len(entries) != 0 && !resume) {
		return errors.New("lab requires an empty scratch directory")
	}
	in := bufio.NewScanner(os.Stdin)
	if !in.Scan() {
		return errors.New("expected a synthetic code on stdin")
	}
	lab, err := service.NewLab(in.Text(), *offline)
	if err != nil {
		return err
	}
	defer lab.Close()
	lab.LabAPK(*home)
	if *stepUpSocket {
		stop, err := lab.LabStepUp(*home)
		if err != nil {
			return err
		}
		defer stop()
	}
	if *bundleJourney {
		if err := lab.BundleJourney(*home, resume); err != nil {
			return err
		}
	}
	if *transcript != "" {
		if err := lab.UseTranscript(*transcript, *stream); err != nil {
			return err
		}
	}
	if *liveVoice {
		if err := lab.UseLiveVoice(*home); err != nil {
			return err
		}
	}
	if *relayVoice {
		lab.RelayVoiceOnly()
	}
	if *usageTrend {
		if err := lab.UseUsageTrend(context.Background(), *home); err != nil {
			return err
		}
	}
	if *machine {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		lab.UseMachine(ctx, *machinePort)
	}
	if *wakeFCM != "" || *wakeAPNs != "" {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		lab.UseWakes(ctx, *wakeFCM, *wakeAPNs, *wakeTeam)
	}
	if *usageLimits {
		if *usageLimitsPort < 0 || *usageLimitsPort > 65535 {
			return errors.New("usage-limits-port must be a valid port number")
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		lab.UsePlanUsage(ctx, *usageLimitsPort)
	}
	// Listen first: the lab's own provider is named by the address it serves on.
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	if *refuseVoice != "" || *recordVoice {
		origin := "ws://" + ln.Addr().String()
		if *devicePort != 0 {
			if *devicePort < 1 || *devicePort > 65535 {
				return errors.New("device-port is a port number")
			}
			origin = fmt.Sprintf("ws://127.0.0.1:%d", *devicePort)
		}
		if *recordVoice {
			lab.RecordVoice(*home, origin)
		} else if err := lab.RefuseVoice(*refuseVoice, origin); err != nil {
			return err
		}
	}
	if *slowVoice > 0 {
		lab.SlowVoice(*slowVoice)
	}
	var handler http.Handler = lab
	if *interrupt {
		handler = service.InterruptFirstSync(lab)
	}
	handler = service.LabOutages(lab, handler)
	// Further stdin lines change the synthetic topics (answer, snooze, ask).
	go func() {
		in := bufio.NewScanner(os.Stdin)
		for in.Scan() {
			line := strings.TrimSpace(in.Text())
			if line == "" {
				continue
			}
			if err := lab.Control(line); err != nil {
				fmt.Fprintln(service.ErrWriter(), "lab control:", err)
			}
		}
	}()
	return serve(ln, handler)
}

func serve(ln net.Listener, handler http.Handler) error {
	fmt.Println("READY", ln.Addr())
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: time.Minute}
	return srv.Serve(ln)
}

func local(args []string) error {
	root := os.Getenv("JEVONS_HOME")
	if root == "" {
		return errors.New("set JEVONS_HOME to a private Jevons data directory")
	}
	if args[0] == "status" {
		return status(root, args[1:], os.Stdout)
	}
	if args[0] == "notify" {
		return notify(root, args[1:])
	}
	if args[0] == "memory" {
		return memory(root, args[1:], os.Stdout)
	}
	if args[0] == "presence" {
		return presence(root, args[1:], os.Stdout, service.Presence, time.Sleep)
	}
	if args[0] == "why" {
		return why(root, args[1:], os.Stdout, service.Why)
	}
	if args[0] == "practice" {
		if len(args) != 1 {
			return errors.New("usage: jevons practice < private.json")
		}
		msg, err := service.Practice(root, os.Stdin)
		if err == nil {
			fmt.Println(msg)
		}
		return err
	}
	if args[0] == "applet" {
		return applet(root, args[1:], os.Stdout)
	}
	if args[0] == "open" {
		return openCommand(root, args[1:], os.Stdout, service.ControlOpen, time.Sleep)
	}
	if args[0] == "stepup" {
		return stepUp(root, args[1:], os.Stdin, os.Stdout, os.Stderr, service.StepUp, time.Sleep)
	}
	if args[0] == "signal" {
		return signalCommand(root, args[1:], os.Stdin, os.Stdout, service.Outbound)
	}
	if args[0] == "outbound" {
		return outbound(root, args[1:], os.Stdin, os.Stdout, service.Outbound)
	}
	if args[0] == "serve" {
		fs := flag.NewFlagSet("serve", flag.ContinueOnError)
		addr := fs.String("addr", "127.0.0.1:0", "local listening address")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		h, _, err := net.SplitHostPort(*addr)
		if err != nil || !net.ParseIP(h).IsLoopback() || fs.NArg() != 0 {
			return errors.New("choose a numeric loopback address")
		}
		// The log is the owner's alone and never names the tailnet.
		service.SecureLog()
		// Each start says which build it is and how long each step took, and
		// a step that hangs says so (notes/log-gaps-2026-12-18.md item 7: a
		// start blocked on a dead volume was found only by a SIGQUIT).
		st := startStages()
		defer st.done()
		st.stage("open the service")
		srv, err := service.Open(root)
		if err != nil {
			return err
		}
		defer srv.Close()
		st.stage("keep the Mac awake")
		release, err := preventIdleSleep()
		if err != nil {
			return err
		}
		defer release()
		st.stage("start local notices")
		stopNotices, err := srv.StartNotices()
		if err != nil {
			return fmt.Errorf("start local notices: %w", err)
		}
		defer stopNotices()
		// Usage is collected in the background, independently of serving pads.
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		st.stage("start commentary")
		if err := srv.StartCommentary(ctx); err != nil {
			return fmt.Errorf("start commentary: %w", err)
		}
		st.stage("start usage, machine and car feeds")
		srv.UseUsageTrend(ctx)
		srv.UsePlanUsage(ctx)
		srv.UseMachine(ctx)
		// Whether an app other than Jevons has the Mac's microphone: the pads
		// hold their own open microphone meanwhile (service/macmic.go).
		srv.UseMacMic(ctx, probeMacMic)
		// Whether the owner is at this Mac, from its own input alone: a card
		// that needs them here waits until they are (service/presence.go).
		srv.UseMacPresence(ctx, probeMacActivity)
		srv.UseTeslaCar(ctx)
		// Topics' pictures, drawn by local models in the background
		// (topicart.go); only this command draws them.
		srv.DrawTopicArt()
		// Its own memory, and what it started holds (service/memory.go).
		srv.WatchMemory(ctx)
		// Closed-app wakes read their keys off the start-up path (wake.go).
		srv.UseWakes(ctx)
		service.StartHomeWifiSweep(ctx)
		st.stage("listen")
		ln, err := net.Listen("tcp", *addr)
		if err != nil {
			return err
		}
		st.ready(ln.Addr().String())
		return serve(ln, srv)
	}
	if args[0] == "commentary-lab" {
		// A check of the device half of play-test commentary beside the
		// service: one app's commentary from spyder, a stand-in recogniser,
		// notes written to the lab's directory. It holds no key and no
		// sign-in (internal/service/commentarylab.go).
		fs := flag.NewFlagSet("commentary-lab", flag.ContinueOnError)
		home := fs.String("home", "", "empty scratch directory; the notes are written here")
		app := fs.String("app", "", "the game's app id")
		spyder := fs.String("spyder", "", "spyder's origin (default the standard daemon)")
		spyderAuth := fs.String("spyder-auth", "", "file with that spyder's local credential (default the standard daemon's)")
		devices := fs.String("devices", "", "comma-separated devices to listen to (default any)")
		pause := fs.Int("pause", 0, "seconds of quiet before notes are written")
		hold := fs.Int("hold", 0, "longest a finished note waits, in seconds")
		refuse := fs.String("refuse", "", "tell the device nobody is listening, for this reason")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		var only []string
		if *devices != "" {
			only = strings.Split(*devices, ",")
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return service.RunCommentaryLab(ctx, &service.CommentaryLabArgs{Home: *home, App: *app, Spyder: *spyder,
			SpyderAuth: *spyderAuth, Devices: only, PauseSeconds: *pause, HoldSeconds: *hold, Refuse: *refuse})
	}
	if args[0] == "connect" {
		// The one-time pairing code arrives on standard input, never as an
		// argument, so no process listing or shell history holds it.
		fs := flag.NewFlagSet("connect", flag.ContinueOnError)
		url := fs.String("url", "", "the T3 Code environment's address")
		access := fs.String("access", "", "T3 access level: "+strings.Join(conversation.Accesses, ", "))
		thread := fs.String("thread", "", "the conversation this service serves")
		topics := fs.String("topics", "", "absolute path of a topics file kept elsewhere")
		browser := fs.Bool("browser", false, "approve in a signed-in browser instead of with a pairing code, which can also let Jevons answer agents' secret prompts")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *url == "" || *access == "" || fs.NArg() != 0 {
			return errors.New("usage: jevons connect --url URL --access LEVEL [--thread ID] [--topics PATH] (--browser | < pairing-code)")
		}
		host, _ := os.Hostname()
		if *browser {
			return connectInBrowser(root, *url, *access, "Jevons on "+host, *thread, *topics)
		}
		in := bufio.NewScanner(os.Stdin)
		if !in.Scan() {
			return errors.New("expected the pairing code on standard input")
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		cred, err := service.Connect(ctx, root, &conversation.PairArgs{URL: *url, PairingCode: in.Text(), Access: *access, ClientName: "Jevons on " + host}, *thread, *topics)
		if err != nil {
			return err
		}
		fmt.Printf("Connected to %s with %s access until %s.\n", cred.Label, cred.Access, cred.ExpiresAt.Local().Format(time.DateTime))
		return nil
	}
	if args[0] == "wifi" && len(args) >= 2 {
		return wifi(args[1:])
	}
	if args[0] == "topics" && len(args) == 3 && args[1] == "check" {
		return service.CheckTopicFile(args[2])
	}
	if args[0] == "revoke" && len(args) <= 2 {
		// A lost device: cut it off now. No argument lists the paired devices.
		if len(args) == 1 {
			lines, err := service.RevokeList(root)
			if err != nil {
				return err
			}
			if len(lines) == 0 {
				fmt.Println("no devices are paired")
				return nil
			}
			for _, l := range lines {
				fmt.Println(l)
			}
			fmt.Println("revoke one with: jevons revoke ID|NODE|NAME")
			return nil
		}
		said, err := service.RevokeDevice(root, args[1])
		if err != nil {
			return err
		}
		fmt.Println("revoked", said, "- its token stops working on its next request; its conversation is deleted")
		return nil
	}
	if args[0] == "pad" && len(args) >= 2 {
		r := service.Registry{Root: root}
		switch {
		case args[1] == "pair" && len(args) == 2:
			out, err := os.OpenFile("/dev/tty", os.O_WRONLY, 0)
			if err != nil {
				return errors.New("open a private local terminal for pairing")
			}
			defer out.Close()
			code, err := r.Issue()
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(out, "One use within five minutes:", code)
			return err
		case args[1] == "deliver" && len(args) >= 4 && len(args) <= 6:
			// Issue one code and hand it to the device through Spyder: the app
			// is relaunched with the code in its environment and pairs. The
			// code travels on standard input only. With the device's
			// allow-listed tailnet node, the code is bound to it and pairs
			// with chat (replacing the session REPLACES, if given).
			return deliver(r, args[2], args[3], args[4:]...)
		case args[1] == "expect" && len(args) >= 3 && len(args) <= 5:
			// Open a tailnet pairing window for one allow-listed node; with a
			// device id, the service closes it when that device comes back.
			d := 10 * time.Minute
			if len(args) >= 4 {
				var err error
				if d, err = time.ParseDuration(args[3]); err != nil {
					return err
				}
			}
			var device []string
			if len(args) == 5 {
				device = append(device, args[4])
			}
			if err := service.Expect(root, args[2], d, device...); err != nil {
				return err
			}
			fmt.Printf("Node %s may pair over the tailnet until %s.\n", args[2], time.Now().Add(d).Format(time.TimeOnly))
			return nil
		case args[1] == "settings":
			// What a device's Settings holds, and the settings every device
			// shares, as the service last received them: answered from its
			// files, so the device need not be awake nor the screen open.
			rest, asJSON := args[2:], false
			if n := len(rest); n > 0 && rest[n-1] == "--json" {
				rest, asJSON = rest[:n-1], true
			}
			if len(rest) > 1 {
				return errors.New("usage: jevons pad settings [DEVICE|--global] [--json]")
			}
			if len(rest) == 0 || rest[0] == "--global" {
				global, err := service.GlobalSettingsOf(root)
				if err != nil {
					return err
				}
				if asJSON {
					return json.NewEncoder(os.Stdout).Encode(global)
				}
				global.Print(os.Stdout)
				if len(rest) == 0 {
					list, err := r.Devices()
					if err != nil {
						return err
					}
					fmt.Println("\nFor one device's settings: jevons pad settings DEVICE")
					for _, d := range list {
						fmt.Printf("  %q  %s\n", d.Name, d.ID)
					}
				}
				return nil
			}
			pad, err := service.PadSettingsOf(root, rest[0])
			if err != nil {
				return err
			}
			if asJSON {
				return json.NewEncoder(os.Stdout).Encode(pad)
			}
			pad.Print(os.Stdout)
			return nil
		case args[1] == "withdraw" && (len(args) == 2 || len(args) == 3):
			// Cancel the live pairing code; with a node, only one bound to it.
			return r.Withdraw(args[2:]...)
		case args[1] == "close" && len(args) == 3:
			// Shut a node's tailnet pairing window.
			return service.Close(root, args[2])
		case args[1] == "view":
			// What a pad shows now, in words (onscreen.luau).
			return padViewCommand(root, args[2:], os.Stdout, service.ControlPadView, time.Now())
		case args[1] == "heard":
			// One drive's record of what "Hey Jevons" heard (wakedrive.luau).
			return padHeardCommand(root, args[2:], os.Stdout, service.ControlHeard, time.Now())
		case args[1] == "list" && (len(args) == 2 || (len(args) == 3 && args[2] == "--json")):
			list, err := r.Devices()
			if err != nil {
				return err
			}
			ids := make([]string, len(list))
			for i, d := range list {
				ids[i] = d.ID
			}
			seen := service.Received(root, ids)
			windows, err := service.Windows(root)
			if err != nil {
				return err
			}
			// Chat in the registry is chat asked for. Whether the pairing
			// has it is the running service's to say (a fingerprint's
			// approval, docs/design/step-up.md); a service that is not
			// running, or needs none, says nothing here.
			approval := map[string]service.StepUpPairingInfo{}
			if reply, err := service.StepUp(root, service.StepUpCommand{Op: "pairings"}); err == nil && reply.Gated {
				for _, p := range reply.Pairings {
					approval[p.Device] = p
				}
			}
			if len(args) == 3 {
				out, err := padDevices(root, list, seen, windows, approval)
				if err != nil {
					return err
				}
				return json.NewEncoder(os.Stdout).Encode(out)
			}
			for _, w := range windows {
				line := fmt.Sprintf("window  node=%s  until %s", w.Node, w.Until.Local().Format(time.DateTime))
				if w.Device != "" {
					line += "  closes when " + w.Device + " is back"
				}
				fmt.Println(line)
			}
			for _, d := range list {
				line := fmt.Sprintf("%s  %q  chat=%t", d.ID, d.Name, d.Chat)
				if d.Node != "" {
					line += "  node=" + d.Node
				}
				if p, ok := approval[d.ID]; ok && d.Chat {
					line += "  (chat: " + p.Words + ")"
				}
				if s, ok := seen[d.ID]; ok {
					if s.Position >= 0 {
						line += fmt.Sprintf("  received=#%d at %s", s.Position, s.At.Local().Format(time.DateTime))
					}
					if !s.Synced.IsZero() {
						line += fmt.Sprintf("  synced=%d", s.Synced.Unix())
					}
					if s.Running.Hash != "" {
						line += fmt.Sprintf("  bundle=%s loaded=%s", s.Running.Hash, time.UnixMilli(s.Running.LoadedAt).Format(time.RFC3339))
					}
				}
				fmt.Println(line)
			}
			return nil
		case args[1] == "chat" && len(args) == 4 && (args[3] == "on" || args[3] == "off"):
			if err := r.Set(args[2], args[3]); err != nil || args[3] == "off" {
				return err
			}
			// On is chat asked for. Where a fingerprint must approve it, say
			// so now, and where the card is: the owner is not left to wonder
			// why the device still has none.
			switch reply, err := service.StepUp(root, service.StepUpCommand{Op: "trust", Device: args[2]}); {
			case err != nil:
				fmt.Println("Chat is on in the registry. The Jevons service did not say whether it needs a fingerprint's approval:", err)
			case reply.Status == "pending":
				fmt.Printf("Chat for it waits for your fingerprint on %s (until %s). jevons pad trust %s asks again and waits.\n",
					reply.Approvers, time.UnixMilli(reply.Expires).Format("15:04"), args[2])
			case reply.Status == "bootstrap":
				fmt.Printf("%s\nIt has no chat yet. To give it: jevons pad trust %s\n", reply.Note, args[2])
			default:
				fmt.Println(reply.Note)
			}
			return nil
		case args[1] == "trust" && len(args) == 3:
			// Ask that a pairing with chat on have it: a fingerprint on a
			// device that approves, or, when there is none, the owner's word
			// typed at this terminal (docs/design/step-up.md).
			return padTrust(root, args[2], os.Stdout, os.Stderr, service.StepUp, time.Sleep, terminalLine)
		case args[1] == "revoke" && len(args) == 3:
			return service.Revoke(root, args[2])
		}
	}
	return errors.New("usage: jevons serve [--addr HOST:PORT] | revoke [DEVICE|NODE|NAME] | connect --url URL --access LEVEL [--thread ID] [--topics PATH] < code | topics check PATH | pad pair | pad deliver DEVICE BUNDLE [NODE [REPLACES]] | pad expect NODE [DURATION [DEVICE]] | pad close NODE | pad withdraw [NODE] | pad list [--json] | pad view [DEVICE] [--json] | pad heard [DEVICE] [--keep] [--json] | pad settings [DEVICE|--global] [--json] | pad chat ID on|off | pad trust ID | pad revoke ID|NODE")
}

// deliver needs Spyder on PATH; DEVICE is a Spyder hardware id, never an alias.
const spyderCLI = "/opt/homebrew/bin/spyder"

func deliver(r service.Registry, device, bundle string, bind ...string) error {
	// The device must be a hardware id in Spyder's inventory, never an alias:
	// an alias can be re-resolved to another device.
	inventory, err := exec.Command(spyderCLI, "devices", "--json").Output()
	if err != nil {
		return fmt.Errorf("spyder devices: %w", err)
	}
	var known []struct{ UUID string }
	if device == "" || json.Unmarshal(inventory, &known) != nil || !slices.ContainsFunc(known, func(d struct{ UUID string }) bool { return d.UUID == device }) {
		return errors.New("name the device by a hardware id from Spyder's inventory, not an alias")
	}
	// Bound to the device's node, it pairs with chat, and only from there.
	code, err := r.Issue(bind...)
	if err != nil {
		return err
	}
	spyder := func(tool string, args any) error {
		b, _ := json.Marshal(args)
		cmd := exec.Command(spyderCLI, tool, "--args", "-")
		cmd.Stdin = bytes.NewReader(b)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("spyder %s: %v: %s", tool, err, strings.ReplaceAll(string(out), code, "<code>"))
		}
		return nil
	}
	_ = spyder("terminate_app", map[string]any{"device": device, "bundle_id": bundle})
	if err := spyder("launch_app", map[string]any{"device": device, "bundle_id": bundle, "env": map[string]string{"JEVONS_PAIRING_CODE": code}}); err != nil {
		// Never leave a code live that did not reach the device. It may
		// have reached it all the same, and been used: say so.
		node := ""
		if len(bind) > 0 {
			node = bind[0]
		}
		werr := r.WithdrawCode(code)
		if st, serr := service.CodeState(r.Root); serr == nil && werr == nil && st.Used && st.UsedFor == node && node != "" {
			fmt.Printf("%s paired, although Spyder reported: %v\n", device, err)
			return nil
		}
		return errors.Join(err, werr)
	}
	st, err := service.CodeState(r.Root)
	if err != nil {
		return err
	}
	fmt.Printf("A pairing code is on %s; it works once and expires at %s.\n", device, st.Expires.Format(time.TimeOnly))
	return nil
}

// readPassphrase is one line of in. At a terminal echo is turned off first,
// and nothing is read when it cannot be: the passphrase is never shown.
func readPassphrase(in io.Reader, terminal bool, echo func(on bool) error, say io.Writer) (string, error) {
	if terminal {
		if err := echo(false); err != nil {
			return "", errors.New("standard input is a terminal that would show the passphrase; pipe it in instead")
		}
		defer func() {
			_ = echo(true)
			fmt.Fprintln(say)
		}()
		fmt.Fprint(say, "Passphrase (not shown): ")
	}
	lines := bufio.NewScanner(in)
	if !lines.Scan() {
		return "", errors.New("expected the passphrase on standard input")
	}
	return strings.TrimRight(lines.Text(), "\r"), nil
}

// stdinEcho sets whether the terminal on standard input shows what is typed.
func stdinEcho(on bool) error {
	mode := "-echo"
	if on {
		mode = "echo"
	}
	cmd := exec.Command("/bin/stty", mode)
	cmd.Stdin = os.Stdin
	return cmd.Run()
}

// stdinPassphrase reads it from this process's standard input.
func stdinPassphrase() (string, error) {
	info, err := os.Stdin.Stat()
	terminal := err != nil || info.Mode()&os.ModeCharDevice != 0
	if terminal {
		// Interrupted at the prompt, the terminal gets its echo back.
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
		done := make(chan struct{})
		defer func() {
			signal.Stop(stop)
			close(done)
		}()
		go func() {
			select {
			case <-stop:
				_ = stdinEcho(true)
				os.Exit(130)
			case <-done:
			}
		}()
	}
	return readPassphrase(os.Stdin, terminal, stdinEcho, os.Stderr)
}

// wifi keeps, shows or forgets the home network a device sets other things
// up to join (service/wifi.go). The passphrase arrives on standard input,
// never as an argument, and is never printed or echoed.
func wifi(args []string) error {
	switch args[0] {
	case "set":
		fs := flag.NewFlagSet("wifi set", flag.ContinueOnError)
		ssid := fs.String("ssid", "", "the network's name")
		days := fs.Int("days", service.HomeWifiDays, "how many days to keep it")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *ssid == "" || fs.NArg() != 0 {
			return errors.New("usage: jevons wifi set --ssid NAME [--days N] < passphrase")
		}
		key, err := stdinPassphrase()
		if err != nil {
			return err
		}
		h, err := service.SetHomeWifi(*ssid, key, *days)
		if err != nil {
			return err
		}
		fmt.Println("Home Wi-Fi", service.HomeWifiSummary(h)+".")
		if awkward := service.AwkwardHomeWifi(h.SSID, h.Key); awkward != "" {
			fmt.Println("Note:", awkward+". A module may not store that; the setup screen says so if it does not.")
		}
		return nil
	case "show":
		h, err := service.ShowHomeWifi()
		if err != nil {
			return err
		}
		fmt.Println("Home Wi-Fi", service.HomeWifiSummary(h)+".")
		return nil
	case "clear":
		return service.ClearHomeWifi()
	}
	return errors.New("usage: jevons wifi set --ssid NAME [--days N] < passphrase | jevons wifi show | jevons wifi clear")
}
