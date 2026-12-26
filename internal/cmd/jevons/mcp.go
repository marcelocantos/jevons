// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// `jevons mcp`: everything Jevons offers an agent, as MCP tools over stdio
// (mcp_tools.go). It reaches the running service through the same
// owner-only socket as the command line (notice_socket.go), so the kernel's
// same-user check still stands between any other account and the service;
// an HTTP endpoint would lose it.
//
// Two things are its own and never the caller's to say:
//   - which service answers. The home is the installed service's, read from
//     its LaunchAgent (as scripts/confidential-check reads it), never an
//     inherited JEVONS_HOME: a lab that says yes must not be what answers
//     an approval. --home names another one explicitly, for labs and tests.
//   - who is calling. The agent, its thread and its repo come from the
//     environment and folder the server was started in (mcpCallerOf), and
//     stamp a notice's source and a message's "from". No tool takes them.

package main

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/marcelocantos/jevons/internal/service"
)

// mcpProtocols are the MCP versions this server speaks, newest first. A
// client that asks for another is answered with the newest.
var mcpProtocols = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

const mcpUsage = `usage: jevons mcp [--home DIRECTORY]

Serves Jevons's agent tools over MCP on standard input and output. The
service that answers is the installed one, as its LaunchAgent names it;
--home names another (a lab's) explicitly. JEVONS_HOME is not read.`

// mcpMain is `jevons mcp`.
func mcpMain(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	home := fs.String("home", "", "a Jevons home other than the installed service's (a lab's)")
	if fs.Parse(args) != nil || fs.NArg() != 0 {
		return errors.New(mcpUsage)
	}
	account, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil {
		return fmt.Errorf("who is this account: %w", err)
	}
	agent, err := readLaunchAgent(account.HomeDir)
	root := *home
	if root == "" {
		if err != nil {
			return err
		}
		root = agent.Home
	}
	// Whatever runs from here is told the same home.
	if err := os.Setenv("JEVONS_HOME", root); err != nil {
		return err
	}
	// No controlling terminal: nothing this server sends can pass for the
	// owner typing at one (stepUpNeedsTerminal). A server its client started
	// as a group leader cannot leave the session; it offers no tool that
	// needs one anyway.
	_, _ = syscall.Setsid()
	s := &mcpServer{
		root:      root,
		home:      account.HomeDir,
		logPath:   agent.Log,
		installed: err == nil && root == agent.Home,
		repo:      filepath.Join(account.HomeDir, "work/github.com/marcelocantos/jevons"),
		cv:        filepath.Join(account.HomeDir, ".local/bin/cv"),
		caller:    callerHere(),
		svc:       liveServices(mcpRunEnv(account.HomeDir, account.Username, os.Getenv("T3CODE_THREAD_ID"))),
	}
	return s.serve(os.Stdin, os.Stdout)
}

// launchAgent is what the installed service's LaunchAgent says.
type launchAgent struct {
	Home, Log string
}

// readLaunchAgent reads the installed service's LaunchAgent, trusting it only
// as this account's own regular file that nobody else may write, read once
// through the descriptor that was checked. Its home must be a private
// directory of this account's.
func readLaunchAgent(accountHome string) (launchAgent, error) {
	path := filepath.Join(accountHome, "Library/LaunchAgents/com.canticode.jevons-standalone.plist")
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return launchAgent{}, errors.New("the Jevons service's LaunchAgent is a symlink, which is not trusted")
		}
		return launchAgent{}, errors.New("the Jevons service is not installed (its LaunchAgent cannot be read)")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return launchAgent{}, err
	}
	st, _ := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || st == nil || st.Uid != uint32(os.Getuid()) || info.Mode().Perm()&0o022 != 0 {
		return launchAgent{}, errors.New("the Jevons service's LaunchAgent is not a regular file of this account that only it can write")
	}
	raw, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return launchAgent{}, err
	}
	extract := func(key string) string {
		cmd := exec.Command("/usr/bin/plutil", "-extract", key, "raw", "-o", "-", "-")
		cmd.Stdin = bytes.NewReader(raw)
		out, err := cmd.Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	a := launchAgent{Home: extract("EnvironmentVariables.JEVONS_HOME"), Log: extract("StandardErrorPath")}
	if !filepath.IsAbs(a.Home) {
		return launchAgent{}, errors.New("the Jevons service's LaunchAgent names no home")
	}
	hi, err := os.Lstat(a.Home)
	if err != nil {
		return launchAgent{}, errors.New("the Jevons service's home is not there")
	}
	hs, _ := hi.Sys().(*syscall.Stat_t)
	if !hi.IsDir() || hs == nil || hs.Uid != uint32(os.Getuid()) || hi.Mode().Perm()&0o077 != 0 {
		return launchAgent{}, errors.New("the Jevons service's home is not a private directory of this account")
	}
	if !filepath.IsAbs(a.Log) {
		a.Log = ""
	}
	return a, nil
}

// mcpCaller is who called, as the server's own launch says it: the agent
// (Claude Code, Codex, Grok, Cursor), its thread or session, and the repo or
// folder it works in.
type mcpCaller struct {
	Agent, Thread, Repo string
}

// callerHere is who runs this process.
func callerHere() mcpCaller {
	cwd, _ := os.Getwd()
	return mcpCallerOf(os.Getenv, cwd, mcpRepoDir(cwd), parentName())
}

// mcpCallerOf reads the caller from the server's environment, its working
// folder, that folder's repo and the process that started it.
func mcpCallerOf(getenv func(string) string, cwd, repoDir, parent string) mcpCaller {
	c := mcpCaller{Agent: "An agent"}
	parent = strings.ToLower(parent)
	switch {
	case getenv("CLAUDECODE") != "" || getenv("CLAUDE_CODE_SESSION_ID") != "" || strings.Contains(parent, "claude"):
		c.Agent = "Claude"
	case getenv("CODEX_THREAD_ID") != "" || getenv("CODEX_SANDBOX") != "" || getenv("CODEX_MANAGED_BY_NPM") != "" || strings.Contains(parent, "codex"):
		c.Agent = "Codex"
	case getenv("CURSOR_TRACE_ID") != "" || getenv("CURSOR_AGENT") != "" || strings.Contains(parent, "cursor"):
		c.Agent = "Cursor"
	case getenv("GROK_SESSION_ID") != "" || strings.Contains(parent, "grok"):
		c.Agent = "Grok"
	}
	for _, k := range []string{"T3CODE_THREAD_ID", "CLAUDE_CODE_SESSION_ID", "CODEX_THREAD_ID", "CODEX_SESSION_ID", "CURSOR_SESSION_ID", "GROK_SESSION_ID"} {
		if v := getenv(k); v != "" {
			c.Thread = v
			break
		}
	}
	dir := repoDir
	if dir == "" {
		dir = cwd
	}
	c.Repo = filepath.Base(filepath.Clean(dir))
	if dir == "" || c.Repo == "/" || c.Repo == "." {
		c.Repo = ""
	}
	return c
}

var mcpSlugSpan = regexp.MustCompile(`[^a-z0-9]+`)

// source is the notice source every notice of this caller's is raised
// under: "agent-" and its repo, so an agent can raise and clear its own
// repo's notices and never pose as a tool (spyder, cv, loadmon) or another
// repo's agent.
func (c mcpCaller) source() string {
	slug := strings.Trim(mcpSlugSpan.ReplaceAllString(strings.ToLower(c.Repo), "-"), "-")
	if slug == "" {
		slug = "unknown"
	}
	s := "agent-" + slug
	if len(s) > 48 {
		s = strings.TrimRight(s[:48], "-")
	}
	return s
}

// thread is the caller's thread or session, short: its first eight hex
// digits in a row (a UUID's first part), for the owner to tell two apart.
func (c mcpCaller) thread() string {
	if c.Thread == "" {
		return ""
	}
	parts := regexp.MustCompile(`[0-9a-fA-F]{8}`).FindAllString(c.Thread, -1)
	if len(parts) > 0 {
		return strings.ToLower(parts[0])
	}
	t := mcpSlugSpan.ReplaceAllString(strings.ToLower(c.Thread), "")
	return t[max(0, len(t)-8):]
}

// from is who asks for a message, as its card shows it (the service labels
// it as unchecked): at most 64 bytes of plain text.
func (c mcpCaller) from() string {
	s := c.Agent
	if c.Repo != "" {
		s += " in " + c.Repo
	}
	if t := c.thread(); t != "" {
		s += " (thread " + t + ")"
	}
	return service.OutboundFrom(s)
}

// mcpRepoDir is the folder that names cwd's repo: its main checkout, for a
// linked worktree's own folder is named for its task, and two tasks in one
// repo would be two sources. A submodule, or a worktree of a bare repo, is
// named by its own top folder. "" outside a repo.
func mcpRepoDir(cwd string) string {
	if cwd == "" {
		return ""
	}
	cmd := exec.Command("/usr/bin/git", "-C", cwd, "rev-parse", "--path-format=absolute", "--git-common-dir", "--show-toplevel")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + os.Getenv("HOME")}
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	common, top, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	if filepath.Base(common) == ".git" {
		return filepath.Dir(common)
	}
	return top
}

// serve speaks MCP over stdio: one JSON-RPC message a line. Each tool call
// runs on its own, so a call that waits (an approval, a message's delivery)
// holds up no other; replies are written whole, one at a time.
func (s *mcpServer) serve(in io.Reader, out io.Writer) error {
	lines := bufio.NewScanner(in)
	lines.Buffer(nil, 1<<20)
	var mu sync.Mutex
	enc := json.NewEncoder(out)
	var writeErr error
	write := func(reply map[string]any) {
		mu.Lock()
		defer mu.Unlock()
		if err := enc.Encode(reply); err != nil && writeErr == nil {
			writeErr = err
		}
	}
	var calls sync.WaitGroup
	defer calls.Wait()
	for lines.Scan() {
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				ProtocolVersion string          `json:"protocolVersion"`
				Name            string          `json:"name"`
				Arguments       json.RawMessage `json:"arguments"`
			} `json:"params"`
		}
		reply := map[string]any{"jsonrpc": "2.0"}
		if err := json.Unmarshal(lines.Bytes(), &m); err != nil {
			reply["id"], reply["error"] = nil, map[string]any{"code": -32700, "message": "parse error"}
			write(reply)
			continue
		}
		if m.ID == nil {
			continue // a notification
		}
		reply["id"] = m.ID
		switch m.Method {
		case "initialize":
			version := mcpProtocols[0]
			for _, v := range mcpProtocols {
				if v == m.Params.ProtocolVersion {
					version = v
				}
			}
			reply["result"] = map[string]any{"protocolVersion": version,
				"capabilities": map[string]any{"tools": map[string]any{}},
				"serverInfo":   map[string]any{"name": "jevons", "version": "2"},
				"instructions": mcpInstructions}
		case "ping":
			reply["result"] = map[string]any{}
		case "tools/list":
			list := []any{}
			for _, t := range s.tools() {
				if t.Name == "call_owner" && !service.CanCallOwner(s.caller.Thread) {
					continue
				}
				list = append(list, map[string]any{"name": t.Name, "description": t.Description, "inputSchema": t.schema()})
			}
			reply["result"] = map[string]any{"tools": list}
		case "tools/call":
			calls.Add(1)
			go func(name string, args json.RawMessage) {
				defer calls.Done()
				said, picture, failed := s.answer(name, args)
				content := []any{map[string]any{"type": "text", "text": said}}
				if picture != nil {
					content = append(content, map[string]any{"type": "image", "data": base64.StdEncoding.EncodeToString(picture.Image), "mimeType": picture.Mime})
				}
				reply["result"] = map[string]any{"content": content, "isError": failed}
				write(reply)
			}(m.Params.Name, m.Params.Arguments)
			continue
		default:
			reply["error"] = map[string]any{"code": -32601, "message": "method not found"}
		}
		write(reply)
	}
	calls.Wait()
	if writeErr != nil {
		return writeErr
	}
	return lines.Err()
}

const mcpInstructions = `Jevons is the owner's private pad service: their Fold and iPad show topics, notices, a conversation and approval cards from this Mac. These tools are everything Jevons offers an agent. Nothing here sends a message or approves anything without the owner's fingerprint on a pad. Who you are (agent, thread, repo) is taken from how this server was started, not from your arguments.`

// call runs one tool and says what it answered, as text. Every word an agent
// is handed passes here, and here it is redacted (service.Redact): a tool
// added later is, with nothing for it to remember. An applet's source is
// left as it is, for an agent reads it to write it back.
func (s *mcpServer) call(name string, args json.RawMessage) (string, bool) {
	said, _, failed := s.answer(name, args)
	return said, failed
}

// mcpPicture is a tool's answer with a picture: words, redacted like any
// other answer, and the picture beside them as an image block. A picture is
// not text and no rule here reads it: a tool hands one over only where the
// owner pointed a camera for an agent to see (camera_look).
type mcpPicture struct {
	Text  string
	Image []byte
	Mime  string
}

// answer is call, with the picture of a tool that gives one.
func (s *mcpServer) answer(name string, args json.RawMessage) (string, *mcpPicture, bool) {
	for _, t := range s.tools() {
		if t.Name != name {
			continue
		}
		if len(args) == 0 || string(args) == "null" {
			args = json.RawMessage("{}")
		}
		got, err := t.Call(args)
		if err != nil {
			return service.Redact(err.Error()), nil, true
		}
		if text, ok := got.(string); ok {
			return service.Redact(text), nil, false
		}
		if p, ok := got.(mcpPicture); ok {
			if len(p.Image) == 0 {
				return service.Redact(p.Text), nil, false
			}
			return service.Redact(p.Text), &p, false
		}
		raw, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			return err.Error(), nil, true
		}
		return string(service.RedactJSON(raw, "source")), nil, false
	}
	return "no such tool: " + name, nil, true
}

// mcpArgs decodes a tool's arguments, refusing a name the tool does not take.
func mcpArgs(raw json.RawMessage, into any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return errors.New("bad arguments: " + err.Error())
	}
	return nil
}

// mcpServices is how the tools reach the service and the Mac: the service
// package's own clients, or a test's.
type mcpServices struct {
	notify           func(string, service.NoticeChange) error
	outbound         signalAsk
	stepUp           func(string, service.StepUpCommand) (service.StepUpReply, error)
	commentaryRoutes func(string, service.CommentaryRouteCommand) ([]service.CommentaryRoute, error)
	ownerCall        func(string, service.OwnerCallCommand) (service.OwnerCall, error)
	open             func(string, service.OpenCommand) (service.OpenStatus, error)
	padView          func(string, service.PadViewCommand) (service.PadView, error)
	cameraLook       func(string, service.CameraLookCommand) (service.CameraLook, error)
	location         func(string, service.LocationCommand) (service.LocationStatus, error)
	applet           func(string, service.AppletCommand) (json.RawMessage, error)
	state            func(string, service.StateCommand) (service.StateView, error)
	memory           func(string, service.MemoryCommand) (service.MemoryReading, error)
	presence         func(string, service.PresenceCommand) (service.PresenceReading, error)
	why              func(string, service.WhyCommand) (service.WhyReport, error)
	// run runs a program in a folder and gives its standard output.
	run func(dir string, name string, args ...string) ([]byte, error)
}

// mcpRunEnv is the whole environment of every program this server runs, git
// and a publish's build among them: fixed, but for the T3 thread that is told
// when its job ends. Nothing the client set reaches a build (a GOFLAGS, a
// GIT_CONFIG_*, another program first on PATH), and git reads the repository's
// own configuration only, with no replaced objects.
func mcpRunEnv(home, account, thread string) []string {
	path := []string{filepath.Join(home, ".local/bin"), "/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin"}
	env := []string{"HOME=" + home, "USER=" + account, "LOGNAME=" + account, "PATH=" + strings.Join(path, ":"),
		"LANG=en_US.UTF-8", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_NO_REPLACE_OBJECTS=1", "GIT_TERMINAL_PROMPT=0"}
	if mcpThreadID.MatchString(thread) {
		env = append(env, "T3CODE_THREAD_ID="+thread, "T3CODE_CLI_PATH="+filepath.Join(home, ".t3/bin/t3"))
	}
	return env
}

var mcpThreadID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:%_-]{0,255}$`)

func liveServices(env []string) mcpServices {
	return mcpServices{
		notify: service.Notify, outbound: service.Outbound, stepUp: service.StepUp, open: service.ControlOpen,
		commentaryRoutes: service.ControlCommentaryRoutes, ownerCall: service.ControlOwnerCall, padView: service.ControlPadView, cameraLook: service.ControlCameraLook, location: service.ControlLocation, applet: service.Applet,
		state: service.State, memory: service.Memory, presence: service.Presence, why: service.Why,
		run: func(dir, name string, args ...string) ([]byte, error) {
			cmd := exec.Command(name, args...)
			cmd.Dir, cmd.Env = dir, env
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				if said := strings.TrimSpace(stderr.String()); said != "" {
					return out, fmt.Errorf("%s: %s", filepath.Base(name), said)
				}
				return out, fmt.Errorf("%s: %w", filepath.Base(name), err)
			}
			return out, nil
		},
	}
}

type mcpServer struct {
	// root is the service's home; home this account's; logPath the
	// service's log, from its LaunchAgent.
	root, home, logPath string
	// installed: root is the installed service's home (not a lab's), the
	// only one publish installs for.
	installed bool
	// repo is the jevons repo, whose worktrees say where jevons/live is;
	// cv the cv program, where it is installed and never as a PATH has it.
	repo, cv string
	caller   mcpCaller
	svc      mcpServices
	// secrets are the approvals this server asked for, by id, each with the
	// secret the service gave for it. They stay in this process: the agent
	// has the id alone, which nobody else can use.
	secretsMu sync.Mutex
	secrets   map[string]string
}
