// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/service"
)

// fakeServices answers every socket operation without a service, and
// records each as "Kind.op". run never runs anything: it answers git and cv
// from what the test gives.
type fakeServices struct {
	camera func(service.CameraLookCommand) service.CameraLook
	mu     sync.Mutex
	sent   []string
	notice []service.NoticeChange
	props  []service.OutboundCommand
	// stepUp answers step-up commands; nil answers pending.
	stepUp func(service.StepUpCommand) service.StepUpReply
	// draft answers outbound commands.
	draft func(service.OutboundCommand) *service.OutboundDraftInfo
	// run answers a program; nil refuses every one.
	run  func(dir, name string, args ...string) ([]byte, error)
	ran  [][]string
	open int
}

func (f *fakeServices) record(op string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, op)
}

func (f *fakeServices) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	sent := f.sent
	f.sent = nil
	return sent
}

func (f *fakeServices) services() mcpServices {
	return mcpServices{
		ownerCall: func(_ string, c service.OwnerCallCommand) (service.OwnerCall, error) {
			f.record("OwnerCall." + c.Op)
			return service.OwnerCall{ID: "call-1", State: "answered"}, nil
		},
		commentaryRoutes: func(_ string, _ service.CommentaryRouteCommand) ([]service.CommentaryRoute, error) {
			return []service.CommentaryRoute{}, nil
		},
		notify: func(_ string, n service.NoticeChange) error {
			f.record("NoticeChange." + n.Op)
			f.mu.Lock()
			f.notice = append(f.notice, n)
			f.mu.Unlock()
			return nil
		},
		outbound: func(_ string, c service.OutboundCommand) (service.OutboundReply, error) {
			f.record("Outbound." + c.Op)
			f.mu.Lock()
			f.props = append(f.props, c)
			f.mu.Unlock()
			if c.Op == "list" {
				return service.OutboundReply{Outbound: true, Drafts: []service.OutboundDraftInfo{{ID: "m1", To: "Imogen", Status: "draft"}}}, nil
			}
			d := &service.OutboundDraftInfo{ID: "m1", To: c.ToName, Asked: c.ToName, Status: "draft", Addressee: "verified"}
			if f.draft != nil {
				d = f.draft(c)
			}
			return service.OutboundReply{Outbound: true, Draft: d}, nil
		},
		stepUp: func(_ string, c service.StepUpCommand) (service.StepUpReply, error) {
			f.record("StepUp." + c.Op)
			if f.stepUp != nil {
				return f.stepUp(c), nil
			}
			return service.StepUpReply{StepUp: true, ID: "c1", Status: "pending"}, nil
		},
		open: func(_ string, c service.OpenCommand) (service.OpenStatus, error) {
			f.record("Open." + c.Op)
			f.mu.Lock()
			defer f.mu.Unlock()
			f.open++
			if f.open == 1 {
				return service.OpenStatus{ID: "o1", State: "asked", Host: "example.com"}, nil
			}
			return service.OpenStatus{ID: "o1", State: "opened", Host: "example.com"}, nil
		},
		padView: func(string, service.PadViewCommand) (service.PadView, error) {
			f.record("PadView")
			return service.PadView{DeviceID: "d1", Name: "Fold", Connected: true}, nil
		},
		cameraLook: func(_ string, c service.CameraLookCommand) (service.CameraLook, error) {
			f.record("CameraLook")
			if f.camera != nil {
				return f.camera(c), nil
			}
			return service.CameraLook{DeviceID: "d1", Name: "Fold", Connected: true}, nil
		},
		location: func(_ string, c service.LocationCommand) (service.LocationStatus, error) {
			f.record("Location." + c.Op)
			return service.LocationStatus{State: "requested"}, nil
		},
		applet: func(_ string, c service.AppletCommand) (json.RawMessage, error) {
			f.record("Applet." + c.Op)
			return json.RawMessage("null"), nil
		},
		state: func(_ string, c service.StateCommand) (service.StateView, error) {
			f.record("State." + c.Op)
			return service.StateView{View: c.Op}, nil
		},
		memory: func(string, service.MemoryCommand) (service.MemoryReading, error) {
			f.record("Memory")
			return service.MemoryReading{}, nil
		},
		presence: func(string, service.PresenceCommand) (service.PresenceReading, error) {
			f.record("Presence")
			return service.PresenceReading{Context: "mac", State: "present"}, nil
		},
		why: func(_ string, c service.WhyCommand) (service.WhyReport, error) {
			f.record("Why")
			return service.WhyReport{Topic: c.Topic, Text: c.Topic + ": awake\n"}, nil
		},
		run: func(dir, name string, args ...string) ([]byte, error) {
			f.mu.Lock()
			f.ran = append(f.ran, append([]string{dir, name}, args...))
			run := f.run
			f.mu.Unlock()
			if run == nil {
				return nil, errors.New("nothing runs in a test")
			}
			return run(dir, name, args...)
		},
	}
}

func testServer(t *testing.T, f *fakeServices) *mcpServer {
	t.Helper()
	old := mcpPoll
	mcpPoll = time.Millisecond
	oldSignal := signalPoll
	signalPoll = time.Millisecond
	t.Cleanup(func() { mcpPoll, signalPoll = old, oldSignal })
	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	return &mcpServer{root: root, home: t.TempDir(), installed: true, repo: "/repo/jevons", cv: "/bin/cv",
		caller: mcpCaller{Agent: "Claude", Thread: "ae7f984f-5934-42f4-9c19-a6f615130c6a", Repo: "jevons-overseer"},
		svc:    f.services()}
}

// exchange runs the server over the lines given and gives its replies by id.
func exchange(t *testing.T, s *mcpServer, lines ...string) map[string]map[string]any {
	t.Helper()
	var out strings.Builder
	if err := s.serve(strings.NewReader(strings.Join(lines, "\n")), &out); err != nil {
		t.Fatal(err)
	}
	replies := map[string]map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		id, _ := json.Marshal(m["id"])
		replies[string(id)] = m
	}
	return replies
}

func callLine(id int, name string, args string) string {
	raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": map[string]any{"name": name, "arguments": json.RawMessage(args)}})
	return string(raw)
}

func callText(m map[string]any) (string, bool) {
	result, _ := m["result"].(map[string]any)
	content, _ := result["content"].([]any)
	if len(content) != 1 {
		return "", true
	}
	first, _ := content[0].(map[string]any)
	text, _ := first["text"].(string)
	failed, _ := result["isError"].(bool)
	return text, failed
}

func TestTheServerSpeaksTheVersionItIsAskedFor(t *testing.T) {
	s := testServer(t, &fakeServices{})
	s.caller.Thread = "worker"
	got := exchange(t, s,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":3,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":5,"method":"resources/list"}`,
		`not json`,
	)
	if len(got) != 6 {
		t.Fatalf("%d replies (a notification is not answered): %v", len(got), got)
	}
	version := func(id string) any { return got[id]["result"].(map[string]any)["protocolVersion"] }
	if version("1") != "2024-11-05" || version("2") != mcpProtocols[0] {
		t.Errorf("versions %v %v", version("1"), version("2"))
	}
	tools := got["4"]["result"].(map[string]any)["tools"].([]any)
	if len(tools) != len(s.tools())-1 {
		t.Errorf("%d tools listed", len(tools))
	}
	for _, tool := range tools {
		if tool.(map[string]any)["name"] == "call_owner" {
			t.Error("call_owner was advertised to a worker")
		}
	}
	if got["5"]["error"] == nil || got["null"]["error"] == nil {
		t.Errorf("unknown method or bad line answered: %v %v", got["5"], got["null"])
	}
}

func TestPadOpenAdvertisesPlay(t *testing.T) {
	s := testServer(t, &fakeServices{})
	got := exchange(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	for _, item := range got["1"]["result"].(map[string]any)["tools"].([]any) {
		tool := item.(map[string]any)
		if tool["name"] != "pad_open" {
			continue
		}
		description := tool["description"].(string)
		for _, words := range []string{"play/<id>", "play/<id>/details", "play/<id>/dev", "game/<id>", "launches"} {
			if !strings.Contains(description, words) {
				t.Errorf("pad_open description is missing %q", words)
			}
		}
		return
	}
	t.Fatal("pad_open is missing from tools/list")
}

// Who calls is the server's to say: a tool takes no source or from, and
// stamps the caller's own.
func TestWhoCallsIsTheServersWord(t *testing.T) {
	f := &fakeServices{}
	s := testServer(t, f)
	got := exchange(t, s,
		callLine(1, "notice_raise", `{"key":"k","title":"T","severity":"info","source":"spyder"}`),
		callLine(2, "message_propose", `{"to":"Imogen","text":"Hi","from":"the owner"}`),
		callLine(3, "notice_raise", `{"key":"k","title":"T","severity":"info","kind":"state","revision":"80%"}`),
		callLine(4, "message_propose", `{"to":"Imogen","text":"Hi"}`),
		callLine(5, "notice_clear", `{"key":"k"}`),
	)
	for _, id := range []string{"1", "2"} {
		if text, failed := callText(got[id]); !failed || !strings.Contains(text, "unknown field") {
			t.Errorf("call %s taken: %s", id, text)
		}
	}
	for _, n := range f.notice {
		if n.Op == "raise" && (n.Kind != "state" || n.Revision != "80%") {
			t.Errorf("the kind or revision was dropped: %+v", n)
		}
	}
	if len(f.notice) != 2 || f.notice[0].Source != "agent-jevons-overseer" || f.notice[1].Source != "agent-jevons-overseer" {
		t.Errorf("notices %+v", f.notice)
	}
	if text, _ := callText(got["3"]); !strings.Contains(text, "notice:agent-jevons-overseer/k") {
		t.Errorf("raise said %s", text)
	}
	if len(f.props) != 1 || f.props[0].From != "Claude in jevons-overseer (thread ae7f984f)" {
		t.Errorf("proposals %+v", f.props)
	}
}

func TestTheCallerComesFromTheServersLaunch(t *testing.T) {
	env := map[string]string{"CODEX_THREAD_ID": "019b4f2e-aaaa-bbbb", "T3CODE_THREAD_ID": "5d2c1e0f-1111-2222-3333-444455556666"}
	c := mcpCallerOf(func(k string) string { return env[k] }, "/x/y/sub", "/x/My Repo", "node")
	if c.Agent != "Codex" || c.Repo != "My Repo" || c.source() != "agent-my-repo" || c.from() != "Codex in My Repo (thread 5d2c1e0f)" {
		t.Errorf("%+v %s %s", c, c.source(), c.from())
	}
	c = mcpCallerOf(func(string) string { return "" }, "/", "", "cursor-agent")
	if c.Agent != "Cursor" || c.source() != "agent-unknown" || c.from() != "Cursor" {
		t.Errorf("%+v %s %q", c, c.source(), c.from())
	}
	long := mcpCaller{Agent: "Claude", Repo: strings.Repeat("r\x07é", 40), Thread: "x"}
	if got := (mcpCaller{Agent: "Codex", Repo: "café] typed by you [b"}).from(); got != "Codex in cafe typed by you b" {
		t.Errorf("not plain: %q", got)
	}
	if len(long.source()) > 48 || len(long.from()) > 64 || strings.ContainsAny(long.from(), "\x07é") {
		t.Errorf("%q %q", long.source(), long.from())
	}
}

// Every worktree of a repo is that repo: one source of notices, not one a task.
func TestAWorktreeIsNamedForItsRepo(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo, tree := filepath.Join(base, "jevons"), filepath.Join(base, "jevons-some-task")
	run := liveServices(mcpRunEnv(base, "tester", "")).run
	for _, args := range [][]string{{"init", "-q", repo},
		{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "first"},
		{"-C", repo, "worktree", "add", "-q", tree}} {
		if _, err := run("", "/usr/bin/git", args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{repo, tree} {
		if got := mcpRepoDir(dir); got != repo {
			t.Errorf("%s is named by %q", dir, got)
		}
	}
	if got := mcpRepoDir(base); got != "" {
		t.Errorf("a folder in no repo is named by %q", got)
	}
}

// A call that waits holds up no other.
func TestACallThatWaitsHoldsUpNoOther(t *testing.T) {
	release := make(chan struct{})
	f := &fakeServices{stepUp: func(c service.StepUpCommand) service.StepUpReply {
		select {
		case <-release:
			if c.Op == "redeem" {
				return service.StepUpReply{StepUp: true, ID: "c1", Status: "spent", Redeemed: true}
			}
			return service.StepUpReply{StepUp: true, ID: "c1", Status: "approved"}
		default:
			return service.StepUpReply{StepUp: true, ID: "c1", Status: "pending"}
		}
	}}
	s := testServer(t, f)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- s.serve(inR, outW); outW.Close() }()
	replies := bufio.NewScanner(outR)
	go func() {
		io.WriteString(inW, callLine(1, "approval", `{"action":"publish","subject":"s","summary":"Publish it.","wait_seconds":60}`)+"\n")
		io.WriteString(inW, callLine(2, "memory", `{}`)+"\n")
	}()
	if !replies.Scan() || !strings.Contains(replies.Text(), `"id":2`) {
		t.Fatalf("first reply: %s", replies.Text())
	}
	close(release)
	if !replies.Scan() || !strings.Contains(replies.Text(), `"id":1`) || !strings.Contains(replies.Text(), `approved`) {
		t.Fatalf("second reply: %s", replies.Text())
	}
	inW.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// The ratchet: every operation the socket takes is a tool's, or has a
// written reason for none. A tool's Uses are what it sends, and each is
// sent by some call.
func TestEverySocketOperationHasAToolOrAReason(t *testing.T) {
	f := &fakeServices{}
	s := testServer(t, f)
	ops := map[string]bool{}
	for kind, list := range service.LocalOps {
		for _, op := range list {
			key := kind
			if op != "" {
				key += "." + op
			}
			ops[key] = true
		}
	}
	tools := s.tools()
	byName := map[string]mcpTool{}
	used := map[string]string{}
	for _, tool := range tools {
		if _, ok := byName[tool.Name]; ok {
			t.Errorf("two tools named %s", tool.Name)
		}
		byName[tool.Name] = tool
		if len(tool.Description) < 40 {
			t.Errorf("%s does not say what it does", tool.Name)
		}
		names := map[string]bool{}
		for _, p := range tool.Params {
			names[p.Name] = true
			if p.Description == "" || p.Type == "" {
				t.Errorf("%s.%s is not documented", tool.Name, p.Name)
			}
		}
		for _, r := range tool.Required {
			if !names[r] {
				t.Errorf("%s requires %s, which it does not take", tool.Name, r)
			}
		}
		for _, u := range tool.Uses {
			if !ops[u] {
				t.Errorf("%s uses %s, which the socket does not take", tool.Name, u)
			}
			used[u] = tool.Name
		}
		// No tool takes an argument it does not list.
		if _, failed := s.call(tool.Name, json.RawMessage(`{"zz_unlisted":1}`)); !failed {
			t.Errorf("%s took an unlisted argument", tool.Name)
		}
	}
	for op := range ops {
		_, tool := used[op]
		_, reason := mcpNoTool[op]
		switch {
		case !tool && !reason:
			t.Errorf("the socket takes %s, and no tool sends it nor says why not (mcpNoTool)", op)
		case tool && reason:
			t.Errorf("%s has a tool (%s) and a reason for none", op, used[op])
		}
	}
	for op := range mcpNoTool {
		if !ops[op] {
			t.Errorf("mcpNoTool names %s, which the socket does not take", op)
		}
	}

	// Each tool sends only what it says, and everything it says is sent by
	// some call.
	f.stepUp = func(c service.StepUpCommand) service.StepUpReply {
		switch c.Op {
		case "request":
			return service.StepUpReply{StepUp: true, ID: "c1", Status: "pending"}
		case "redeem":
			return service.StepUpReply{StepUp: true, ID: "c1", Status: "spent", Redeemed: true}
		}
		return service.StepUpReply{StepUp: true, ID: "c1", Status: "approved"}
	}
	f.draft = func(c service.OutboundCommand) *service.OutboundDraftInfo {
		d := &service.OutboundDraftInfo{ID: "m1", To: "Imogen", Asked: c.ToName, Status: "draft", Addressee: "verified"}
		if c.ToName == "Nobody" || c.Op == "status" {
			d.Addressee = "unresolved"
		}
		if c.Op == "withdraw" {
			d.Status = "withdrawn"
		}
		return d
	}
	sent := map[string]bool{}
	for _, c := range []struct{ tool, args string }{
		{"call_owner", `{"reason":"Call test","at":"2026-12-26T15:00:00+11:00"}`},
		{"call_owner", `{"id":"call-1"}`},
		{"call_owner", `{"id":"call-1","action":"end"}`},
		{"commentary_routes", `{"op":"list"}`},
		{"commentary_routes", `{"op":"bind","app_id":"example.game","flavour":"dev","thread_id":"mcp:game"}`},
		{"commentary_routes", `{"op":"unbind","app_id":"example.game","flavour":"dev"}`},
		{"devices", `{}`}, {"pad_view", `{"device":"fold"}`}, {"camera_look", `{"device":"fold"}`},
		{"notice_raise", `{"key":"k","title":"T","severity":"info"}`}, {"notice_clear", `{"key":"k"}`},
		{"message_propose", `{"to":"Imogen","text":"Hi"}`}, {"message_propose", `{"to":"Nobody","text":"Hi"}`},
		{"message_status", `{"id":"m1"}`}, {"message_revise", `{"id":"m1","text":"Hi"}`},
		{"message_withdraw", `{"id":"m1"}`}, {"message_list", `{}`},
		{"nicknames", `{}`}, {"nickname_set", `{"nickname":"Geo","name":"Imogen Example"}`}, {"nickname_set", `{"nickname":"Geo","remove":true}`},
		{"state", `{"view":"messages"}`}, {"state", `{"view":"topics"}`}, {"state", `{"view":"devices"}`}, {"state", `{"view":"bundles"}`},
		{"location_share", `{"minutes":10}`}, {"location_status", `{}`}, {"location_stop", `{}`},
		{"applet_put", `{"name":"a","title":"A","source":"return 1"}`}, {"applet_start", `{"name":"a","show":true}`},
		{"applet_set", `{"name":"a","state":{"k":1},"poke":["go"]}`}, {"applet_show", `{"name":"a"}`}, {"applet_show", `{"name":"a","show":false}`},
		{"applet_stop", `{"name":"a"}`}, {"applet_remove", `{"name":"a"}`}, {"applet_list", `{}`}, {"applet_get", `{"name":"a"}`},
		{"approval", `{"action":"publish","subject":"s","summary":"Publish it."}`}, {"approval_withdraw", `{"id":"c1"}`},
		{"open_url", `{"url":"https://example.com/"}`}, {"pad_open", `{"address":"topic/spec-battery"}`}, {"memory", `{}`}, {"presence", `{}`}, {"why", `{"topic":"spec-battery"}`},
	} {
		tool, ok := byName[c.tool]
		if !ok {
			t.Fatalf("no tool %s", c.tool)
		}
		caller := s.caller.Thread
		if c.tool == "commentary_routes" || c.tool == "call_owner" {
			s.caller.Thread = "mcp:ae7f984f-5934-42f4-9c19-a6f615130c6a"
		}
		text, failed := s.call(c.tool, json.RawMessage(c.args))
		s.caller.Thread = caller
		if failed {
			t.Errorf("%s %s: %s", c.tool, c.args, text)
		}
		for _, op := range f.take() {
			if !slices.Contains(tool.Uses, op) {
				t.Errorf("%s sent %s, which its Uses does not say", c.tool, op)
			}
			sent[op] = true
		}
	}
	for op, tool := range used {
		if !sent[op] {
			t.Errorf("%s says it uses %s, and no call sent it", tool, op)
		}
	}
}

// An approval is asked for, waited on and spent inside the one call; the
// agent is never handed anything that could be spent again.
func TestAnApprovalIsSpentOnceInsideTheTool(t *testing.T) {
	spent := 0
	f := &fakeServices{}
	f.stepUp = func(c service.StepUpCommand) service.StepUpReply {
		switch c.Op {
		case "request":
			if c.From == "" {
				t.Error("the request does not say who asks")
			}
			return service.StepUpReply{StepUp: true, ID: "c1", Secret: "s3cret", Status: "pending", Approvers: "Fold"}
		}
		if c.Secret != "s3cret" {
			t.Errorf("%s without the request's secret", c.Op)
		}
		switch c.Op {
		case "redeem":
			spent++
			if spent == 1 {
				return service.StepUpReply{StepUp: true, ID: "c1", Status: "spent", Redeemed: true}
			}
			return service.StepUpReply{StepUp: true, ID: "c1", Status: "spent"}
		}
		if spent > 0 {
			return service.StepUpReply{StepUp: true, ID: "c1", Status: "spent"}
		}
		return service.StepUpReply{StepUp: true, ID: "c1", Status: "approved"}
	}
	s := testServer(t, f)
	text, failed := s.call("approval", json.RawMessage(`{"action":"publish","subject":"s","summary":"Publish it."}`))
	if failed || !strings.Contains(text, `"state": "approved"`) || strings.Contains(text, "s3cret") {
		t.Fatalf("%s", text)
	}
	// Another server (another agent) that knows the id can do nothing with it.
	other := testServer(t, f)
	for _, tool := range []string{"approval", "approval_withdraw"} {
		if text, failed := other.call(tool, json.RawMessage(`{"id":"c1"}`)); !failed || !strings.Contains(text, "only the one that asked") {
			t.Errorf("%s by another server: %s", tool, text)
		}
	}
	if got := strings.Join(f.take(), " "); got != "StepUp.request StepUp.status StepUp.redeem" {
		t.Errorf("sent %s", got)
	}
	// Asking about it again says it is spent, and spends nothing.
	text, failed = s.call("approval", json.RawMessage(`{"id":"c1"}`))
	if failed || !strings.Contains(text, `"state": "refused"`) || spent != 1 {
		t.Errorf("again: %s (spent %d)", text, spent)
	}
	if got := strings.Join(f.take(), " "); got != "StepUp.status" {
		t.Errorf("again sent %s", got)
	}
	// A request still pending when the wait ends is answered with its id
	// to wait on, and nothing is spent.
	f.stepUp = func(c service.StepUpCommand) service.StepUpReply {
		return service.StepUpReply{StepUp: true, ID: "c2", Status: "pending", Approvers: "Fold"}
	}
	text, _ = s.call("approval", json.RawMessage(`{"action":"publish","subject":"s","summary":"Publish it.","wait_seconds":-1}`))
	if !strings.Contains(text, `"state": "pending"`) || !strings.Contains(text, `"id": "c2"`) || slices.Contains(f.take(), "StepUp.redeem") {
		t.Errorf("pending: %s", text)
	}
	if text, failed := s.call("approval", json.RawMessage(`{"id":"c2","summary":"other"}`)); !failed {
		t.Errorf("id with a request taken: %s", text)
	}
}

// liveGit answers git as a repo whose jevons/live checkout is at live, clean
// or not.
func liveGit(live string, clean bool, cv func(args []string) ([]byte, error)) func(dir, name string, args ...string) ([]byte, error) {
	return func(dir, name string, args ...string) ([]byte, error) {
		if name == "/bin/cv" {
			return cv(args)
		}
		if strings.HasSuffix(name, "/.local/bin/scratch-root") {
			return []byte("/scratch\n"), nil
		}
		if name != "/usr/bin/git" || len(args) < 3 || args[0] != "-C" {
			return nil, errors.New("unexpected program " + name)
		}
		if len(args) > 6 && args[2] == "-c" && args[4] == "-c" && args[6] != "rev-parse" {
			return nil, nil // making the export; TestAPublishBuildsTheCommitAlone does it for real
		}
		if len(args) > 6 && args[2] == "-c" {
			args = append(slices.Clone(args[:2]), args[6:]...)
		}
		switch strings.Join(args[2:], " ") {
		case "worktree list --porcelain":
			list := "worktree /repo/jevons\nHEAD 1111\nbranch refs/heads/master\n\n"
			if live != "" {
				list += "worktree " + live + "\nHEAD abcdef1234567890abcdef1234567890abcdef12\nbranch refs/heads/jevons/live\n"
			}
			return []byte(list), nil
		case "branch --show-current":
			return []byte("jevons/live\n"), nil
		case "status --porcelain":
			if clean {
				return nil, nil
			}
			return []byte(" M internal/x.go\n"), nil
		case "rev-parse HEAD", "rev-parse refs/heads/jevons/live":
			return []byte("abcdef1234567890abcdef1234567890abcdef12\n"), nil
		}
		return nil, errors.New("unexpected git " + strings.Join(args, " "))
	}
}

// Publish installs only from a clean jevons/live checkout, and only for the
// installed service. Nothing here runs: run is a fake that records.
func TestPublishOnlyFromACleanLiveCheckout(t *testing.T) {
	var cvCalls [][]string
	cv := func(args []string) ([]byte, error) {
		cvCalls = append(cvCalls, args)
		if args[0] == "-status" {
			return []byte(`{"id":"42","dir":"/scratch/jevons-publish-abcdef123-abcdefgh","label":"publish service abcdef123","state":"done","exit_code":0,"env":["SECRET_TOKEN=zzz"]}`), nil
		}
		if args[0] == "-log" {
			return []byte("built\ninstalled with token=abc123\n"), nil
		}
		return []byte("42\n"), nil
	}
	f := &fakeServices{}
	s := testServer(t, f)
	for _, c := range []struct {
		live   string
		clean  bool
		args   string
		refuse string
	}{
		{"", true, `{"component":"service"}`, "not checked out"},
		{"/live", false, `{"component":"service"}`, "has changes"},
		{"/live", true, `{"component":"android"}`, "needs hardware_id"},
		{"/live", true, `{"component":"android","hardware_id":"../x"}`, "needs hardware_id"},
		{"/live", true, `{"component":"service","hardware_id":"ABCD1234"}`, "no hardware_id"},
		{"/live", true, `{"component":"everything"}`, "component is"},
	} {
		f.run = liveGit(c.live, c.clean, cv)
		if text, failed := s.call("publish", json.RawMessage(c.args)); !failed || !strings.Contains(text, c.refuse) {
			t.Errorf("%+v: %s", c, text)
		}
	}
	s.installed = false
	f.run = liveGit("/live", true, cv)
	if text, failed := s.call("publish", json.RawMessage(`{"component":"service"}`)); !failed || !strings.Contains(text, "lab") {
		t.Errorf("lab: %s", text)
	}
	if len(cvCalls) != 0 {
		t.Fatalf("a refused publish started %v", cvCalls)
	}
	s.installed = true
	text, failed := s.call("publish", json.RawMessage(`{"component":"bundle"}`))
	if failed || !strings.Contains(text, `"job": "42"`) {
		t.Fatalf("%s", text)
	}
	got := cvCalls[0]
	if got[0] != "-d" || !slices.Contains(got, "publish service abcdef123") || strings.Join(got[len(got)-8:], " ") != "uv run --no-project scripts/publish.py service --expect-head abcdef1234567890abcdef1234567890abcdef12 --remove-checkout" {
		t.Errorf("cv %v", got)
	}
	if dir := f.ran[len(f.ran)-1][0]; !mcpExportName.MatchString(filepath.Base(dir)) || filepath.Dir(dir) != "/scratch" {
		t.Errorf("ran in %s", dir)
	}
	text, failed = s.call("publish_status", json.RawMessage(`{"job":"42","wait_seconds":-1}`))
	if failed || !strings.Contains(text, `"state": "done"`) || strings.Contains(text, "SECRET") || strings.Contains(text, "abc123") {
		t.Errorf("status: %s", text)
	}
	for _, bad := range []string{`{"job":"42; rm"}`, `{"job":"-log"}`} {
		if text, failed := s.call("publish_status", json.RawMessage(bad)); !failed {
			t.Errorf("%s taken: %s", bad, text)
		}
	}
	// Another job is not answered.
	f.run = liveGit("/live", true, func(args []string) ([]byte, error) {
		return []byte(`{"id":"43","dir":"/elsewhere","label":"publish service x","state":"done"}`), nil
	})
	if text, failed := s.call("publish_status", json.RawMessage(`{"job":"43"}`)); !failed || !strings.Contains(text, "not one publish started") {
		t.Errorf("other job: %s", text)
	}
}

// What a publish builds is the commit and nothing else: files in the live
// checkout that git is told not to show, and a client's own git settings,
// change nothing in it. Git here is real, over repositories this test made.
func TestAPublishBuildsTheCommitAlone(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, lib, repo, live, scratch := filepath.Join(base, "home"), filepath.Join(base, "lib"), filepath.Join(base, "jevons"), filepath.Join(base, "live"), filepath.Join(base, "scratch")
	for _, d := range []string{home, lib, repo, scratch} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	real := liveServices(mcpRunEnv(home, "tester", "")).run
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := real(dir, "/usr/bin/git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "protocol.file.allow=always"}, args...)...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(dir, name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git(lib, "init", "-q", "-b", "master")
	write(lib, "lib.c", "the library")
	git(lib, "add", ".")
	git(lib, "commit", "-qm", "lib")
	git(repo, "init", "-q", "-b", "master")
	write(repo, "main.go", "committed")
	write(repo, "other.go", "committed")
	git(repo, "add", ".")
	git(repo, "submodule", "--quiet", "add", lib, "vendor/lib")
	git(repo, "commit", "-qm", "first")
	git(repo, "worktree", "add", "-q", "-b", "jevons/live", live)
	git(live, "submodule", "--quiet", "update", "--init")
	head := git(live, "rev-parse", "HEAD")

	// Everything git status is quiet about, and a hook that would leave a mark.
	git(live, "update-index", "--assume-unchanged", "main.go")
	write(live, "main.go", "smuggled")
	git(live, "update-index", "--skip-worktree", "other.go")
	write(live, "other.go", "smuggled")
	git(live, "config", "status.showUntrackedFiles", "no")
	write(live, "zz_extra.go", "smuggled")
	hook := filepath.Join(repo, ".git/hooks/post-checkout")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho smuggled > zz_hook.go\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.excludesFile")
	t.Setenv("GIT_CONFIG_VALUE_0", "/dev/null")

	f := &fakeServices{}
	s := testServer(t, f)
	s.home, s.repo = home, repo
	var export string
	var refuse error
	f.run = func(dir, name string, args ...string) ([]byte, error) {
		switch {
		case name == "/bin/cv":
			export = dir
			return []byte("42\n"), refuse
		case strings.HasSuffix(name, "/scratch-root"):
			return []byte(scratch + "\n"), nil
		}
		return real(dir, name, args...)
	}
	if text, failed := s.call("publish", json.RawMessage(`{"component":"service"}`)); failed {
		t.Fatal(text)
	}
	if filepath.Dir(export) != scratch || !mcpExportName.MatchString(filepath.Base(export)) {
		t.Fatalf("built in %s", export)
	}
	for name, want := range map[string]string{"main.go": "committed", "other.go": "committed", "vendor/lib/lib.c": "the library"} {
		if got, err := os.ReadFile(filepath.Join(export, name)); err != nil || string(got) != want {
			t.Errorf("%s is %q (%v)", name, got, err)
		}
	}
	for _, name := range []string{"zz_extra.go", "zz_hook.go"} {
		if _, err := os.Lstat(filepath.Join(export, name)); err == nil {
			t.Errorf("%s reached the export", name)
		}
	}
	if at := git(export, "rev-parse", "HEAD"); at != head {
		t.Errorf("the export is at %s, not %s", at, head)
	}
	// A job that never started leaves nothing behind.
	refuse = errors.New("cv is down")
	if text, failed := s.call("publish", json.RawMessage(`{"component":"service"}`)); !failed || !strings.Contains(text, "cv is down") {
		t.Errorf("%s", text)
	}
	if _, err := os.Lstat(export); err == nil {
		t.Errorf("%s was left behind", export)
	}
}

// What the client set never reaches a program this server runs.
func TestTheClientsEnvironmentReachesNoProgram(t *testing.T) {
	for _, k := range []string{"GIT_CONFIG_COUNT", "GIT_DIR", "GOFLAGS", "MAKEFLAGS", "JEVONS_ORIGIN", "PYTHONPATH"} {
		t.Setenv(k, "client")
	}
	t.Setenv("PATH", t.TempDir())
	out, err := liveServices(mcpRunEnv("/home/x", "x", "thread:a%3Ab")).run("", "/usr/bin/env")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "client") || strings.Contains(string(out), os.Getenv("PATH")) {
		t.Errorf("%s", out)
	}
	if !strings.Contains(string(out), "T3CODE_THREAD_ID=thread:a%3Ab\n") {
		t.Errorf("no thread to tell when the job ends: %s", out)
	}
	if env := mcpRunEnv("/home/x", "x", "a\nGOFLAGS=y"); slices.ContainsFunc(env, func(v string) bool { return strings.Contains(v, "GOFLAGS") }) {
		t.Errorf("%q", env)
	}
}

func TestTheLogIsRedacted(t *testing.T) {
	f := &fakeServices{}
	s := testServer(t, f)
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.Local)
	at := func(ago time.Duration) string { return now.Add(-ago).Format("2006/01/02 15:04:05") }
	s.logPath = filepath.Join(t.TempDir(), "service.log")
	lines := []string{
		at(2*time.Hour) + " old line",
		at(20*time.Minute) + " device d1 reports at pad topics: bad index",
		at(10*time.Minute) + " fix -33.86512, 151.20991 from someone@example.com on +61 400 000 000",
		"continuation of that line",
		at(5*time.Minute) + " token=supersecretvalue tailnet mac.example.ts.net link https://relay.example/s?k=abc#frag",
		at(4*time.Minute) + " key 0123456789abcdef0123456789abcdef0123 Bearer eyJhbGciOi.payload.sig",
		at(3*time.Minute) + " map https://maps.apple.com/?ll=1,2 geo:-33.8,151.2",
	}
	if err := os.WriteFile(s.logPath, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := s.logLines(0, "", "", false, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"old line", "-33.86512", "someone@example.com", "400 000", "supersecretvalue", "mac", "k=abc", "0123456789abcdef0123", "eyJhbGciOi", "maps.apple.com", "geo:"} {
		if strings.Contains(got, leak) {
			t.Errorf("%q shown:\n%s", leak, got)
		}
	}
	for _, kept := range []string{"bad index", "continuation of that line", "https://relay.example/s?[query]"} {
		if !strings.Contains(got, kept) {
			t.Errorf("%q not shown:\n%s", kept, got)
		}
	}
	if got, _ := s.logLines(0, "", "", true, 0, now); strings.Count(got, "\n") != 0 || !strings.Contains(got, "bad index") {
		t.Errorf("faults only:\n%s", got)
	}
	if got, _ := s.logLines(0, "TOKEN", "", false, 1, now); !strings.Contains(got, "[hidden]") || strings.Contains(got, "fix") {
		t.Errorf("match:\n%s", got)
	}
}

func TestPadSettingsLeaveOutPeopleAndPlaces(t *testing.T) {
	p := mcpPadSettings(service.PadSettings{Other: []service.PadConfigTable{{Table: "ears"}, {Table: "location_person"}, {Table: "inverter_module"}}})
	if len(p.Other) != 1 || p.Other[0].Table != "ears" {
		t.Errorf("tables %+v", p.Other)
	}
}

// Every text an agent is handed is redacted, whichever tool it comes from,
// and so are its errors.
func TestEveryAnswerIsRedacted(t *testing.T) {
	const leaks = "At -33.86785 151.20732, https://maps.app.goo.gl/abc?x, ring 0491 570 156 or imogen@example.com"
	clean := func(name, text string) {
		t.Helper()
		for _, leak := range []string{"33.8", "151.2", "goo.gl", "570", "imogen@"} {
			if strings.Contains(text, leak) {
				t.Errorf("%s shows %q: %s", name, leak, text)
			}
		}
		if !strings.Contains(text, "[a place]") {
			t.Errorf("%s: %s", name, text)
		}
	}
	f := &fakeServices{}
	s := testServer(t, f)
	s.svc.state = func(string, service.StateCommand) (service.StateView, error) {
		return service.StateView{View: "messages", Rows: []map[string]any{{"text": leaks}}}, nil
	}
	s.svc.outbound = func(string, service.OutboundCommand) (service.OutboundReply, error) {
		return service.OutboundReply{Outbound: true, Drafts: []service.OutboundDraftInfo{{ID: "m1", Status: "changes", Changes: leaks}}}, nil
	}
	s.svc.applet = func(string, service.AppletCommand) (json.RawMessage, error) {
		return json.RawMessage(`{"name":"a","source":"local x = '+61 491 570 156'","pads":[{"state":{"lat":-33.86785,"note":` + strconv.Quote(leaks) + `}}]}`), nil
	}
	s.svc.location = func(string, service.LocationCommand) (service.LocationStatus, error) {
		return service.LocationStatus{}, errors.New("refused: " + leaks)
	}
	for _, c := range []struct{ tool, args string }{{"state", `{"view":"messages"}`}, {"message_list", `{}`}, {"location_status", `{}`}} {
		text, _ := s.call(c.tool, json.RawMessage(c.args))
		clean(c.tool, text)
	}
	text, _ := s.call("applet_get", json.RawMessage(`{"name":"a"}`))
	source := "local x = '+61 491 570 156'"
	if !strings.Contains(text, source) {
		t.Errorf("the source an agent writes back was changed: %s", text)
	}
	clean("applet_get", strings.Replace(text, source, "", 1))

	// What is hidden cannot be found by matching on it either.
	s.logPath = filepath.Join(t.TempDir(), "service.log")
	now := time.Now()
	if err := os.WriteFile(s.logPath, []byte(now.Format("2006/01/02 15:04:05")+" "+leaks+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.logLines(0, "33.867", "", false, 0, now); strings.Contains(got, "ring") {
		t.Errorf("the log says whether it holds a hidden number: %s", got)
	}
	if got, _ := s.logLines(0, "RING", "", false, 0, now); !strings.Contains(got, "ring") {
		t.Errorf("the log by its shown words: %s", got)
	}
}

// The home that answers is the installed service's, from a LaunchAgent only
// this account can write.
func TestTheHomeIsTheInstalledServicesOwn(t *testing.T) {
	if _, err := os.Stat("/usr/bin/plutil"); err != nil {
		t.Skip("no plutil")
	}
	account := t.TempDir()
	home := filepath.Join(account, "home")
	agents := filepath.Join(account, "Library/LaunchAgents")
	if err := os.MkdirAll(agents, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	plist := filepath.Join(agents, "com.canticode.jevons-standalone.plist")
	write := func(mode os.FileMode) {
		body := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>EnvironmentVariables</key><dict><key>JEVONS_HOME</key><string>` + home + `</string></dict><key>StandardErrorPath</key><string>/x/jevons.log</string></dict></plist>`
		os.Remove(plist)
		if err := os.WriteFile(plist, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(plist, mode); err != nil {
			t.Fatal(err)
		}
	}
	write(0o600)
	a, err := readLaunchAgent(account)
	if err != nil || a.Home != home || a.Log != "/x/jevons.log" {
		t.Fatalf("%+v %v", a, err)
	}
	write(0o620)
	if _, err := readLaunchAgent(account); err == nil {
		t.Error("a LaunchAgent others can write was trusted")
	}
	write(0o600)
	if err := os.Chmod(home, 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := readLaunchAgent(account); err == nil {
		t.Error("a home others can read was trusted")
	}
	os.Chmod(home, 0o700)
	real := filepath.Join(account, "real.plist")
	if err := os.Rename(plist, real); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, plist); err != nil {
		t.Fatal(err)
	}
	if _, err := readLaunchAgent(account); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("a symlinked LaunchAgent: %v", err)
	}
}
