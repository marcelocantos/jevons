// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
)

func tailnetServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Thread: "scratch", Connection: conversation.Credential{Origin: "http://127.0.0.1:1", EnvironmentID: "lab", AccessToken: "synthetic", ExpiresAt: time.Now().Add(time.Hour)},
		TailnetPairing: TailnetPairing{User: "owner@example.com", Nodes: []string{"nPIPPA", "nFOLD"}}}
	if err := save(filepath.Join(root, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(s)
	t.Cleanup(func() { hs.Close(); s.Close() })
	return s, hs
}

func pairOverTailnet(t *testing.T, hs *httptest.Server, forwarded, login string) (int, Device, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", hs.URL+"/v1/pad/pair/tailnet", bytes.NewReader([]byte(`{"name":"iPad"}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(clientHeader, "test")
	if forwarded != "" {
		req.Header.Set("X-Forwarded-For", forwarded)
	}
	if login != "" {
		req.Header.Set("Tailscale-User-Login", login)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Device Device
		Token  string
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out.Device, out.Token
}

// A local process that sends Tailscale's headers itself is refused: only
// Tailscale's own signed proxy process may speak for a tailnet caller.
func TestTailnetPairingRefusesForgedHeaders(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the peer check reads macOS process signatures")
	}
	s, hs := tailnetServer(t)
	status, _, token := pairOverTailnet(t, hs, "100.64.0.26", "owner@example.com")
	if status != 403 || token != "" {
		t.Fatal("forged tailnet headers from a local process paired a device", status)
	}
	if list, _ := s.registry.Devices(); len(list) != 0 {
		t.Fatal("a refused request left a device", list)
	}
	if _, err := identify(context.Background(), &http.Request{RemoteAddr: "100.64.0.26:5000", Header: http.Header{"X-Forwarded-For": {"100.64.0.26"}}}); err == nil {
		t.Fatal("a non-loopback peer was trusted")
	}
}

// Only a listed node signed in as the owner pairs, with chat, and pairing a
// node again revokes its earlier session.
func TestTailnetPairingAllowList(t *testing.T) {
	s, hs := tailnetServer(t)
	who := tailnetPeer{Node: "nPIPPA", Name: "ipad.example.ts.net.", User: "owner@example.com"}
	s.identify = func(context.Context, *http.Request) (tailnetPeer, error) { return who, nil }
	root := s.registry.Root
	if status, _, _ := pairOverTailnet(t, hs, "", ""); status != 403 {
		t.Fatal("an allowed node paired with no window open", status)
	}
	if err := Expect(root, "nSTRANGER", time.Minute); err == nil {
		t.Fatal("a window opened for a node not on the allow-list")
	}
	if err := Expect(root, "nPIPPA", time.Minute); err != nil {
		t.Fatal(err)
	}
	status, first, token1 := pairOverTailnet(t, hs, "", "")
	if status != 200 || token1 == "" || !first.Chat || first.Node != "nPIPPA" {
		t.Fatal("an allowed node did not pair with chat", status, first)
	}
	if status, _, _ := pairOverTailnet(t, hs, "", ""); status != 403 {
		t.Fatal("a window was used twice", status)
	}
	if err := Expect(root, "nPIPPA", time.Minute); err != nil {
		t.Fatal(err)
	}
	status, second, token2 := pairOverTailnet(t, hs, "", "")
	if status != 200 || token2 == "" || second.ID == first.ID {
		t.Fatal("pairing again failed", status)
	}
	if list, _ := s.registry.Devices(); len(list) != 1 || list[0].ID != second.ID {
		t.Fatal("the node's earlier session was not revoked", list)
	}
	c := client{t: t, url: hs.URL, token: token1}
	c.call("GET", "status", nil, 401)
	for _, other := range []tailnetPeer{
		{Node: "nSTRANGER", User: "owner@example.com"},
		{Node: "nPIPPA", User: "someone@example.com"},
	} {
		_ = Expect(root, "nPIPPA", time.Minute)
		who = other
		if status, _, _ := pairOverTailnet(t, hs, "", ""); status != 403 {
			t.Fatal("paired an unlisted node or another user", other, status)
		}
	}
	// Revoking the device ends its session and takes its node off the list.
	cfg := s.config
	cfg.TailnetPairing = TailnetPairing{User: "owner@example.com", Nodes: []string{"nPIPPA", "nFOLD"}}
	if err := save(filepath.Join(s.registry.Root, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	if err := Revoke(s.registry.Root, second.ID); err != nil {
		t.Fatal(err)
	}
	var after Config
	if err := readPrivate(filepath.Join(s.registry.Root, "jevons.json"), &after); err != nil || len(after.TailnetPairing.Nodes) != 1 || after.TailnetPairing.Nodes[0] != "nFOLD" {
		t.Fatal("revoking did not take the node off the allow-list", after.TailnetPairing, err)
	}
	if list, _ := s.registry.Devices(); len(list) != 0 {
		t.Fatal("revoking left the session", list)
	}
	who = tailnetPeer{Node: "nPIPPA", User: "owner@example.com"}
	if Expect(root, "nPIPPA", time.Minute) == nil {
		t.Fatal("a window opened for a revoked node")
	}
	if status, _, _ := pairOverTailnet(t, hs, "", ""); status != 403 {
		t.Fatal("a revoked node paired again before a restart", status)
	}
	// Revoking by node id works with no device paired from it.
	if err := Revoke(root, "nFOLD"); err != nil {
		t.Fatal(err)
	}
	var cut Config
	if err := readPrivate(filepath.Join(root, "jevons.json"), &cut); err != nil || len(cut.TailnetPairing.Nodes) != 0 {
		t.Fatal("revoking a node id left it listed", cut.TailnetPairing, err)
	}
	cfg.TailnetPairing = TailnetPairing{}
	if err := save(filepath.Join(s.registry.Root, "jevons.json"), cfg); err != nil {
		t.Fatal(err)
	}
	if status, _, _ := pairOverTailnet(t, hs, "", ""); status != 403 {
		t.Fatal("tailnet pairing answered with no allow-list", status)
	}
	// What a web page could send is refused before any check runs.
	for _, h := range []http.Header{
		{"Content-Type": {"text/plain"}, clientHeader: {"x"}},
		{"Content-Type": {"application/json"}},
		{"Content-Type": {"application/json"}, clientHeader: {"x"}, "Origin": {"https://evil.example"}},
		{"Content-Type": {"application/json"}, clientHeader: {"x"}, "Sec-Fetch-Site": {"cross-site"}},
	} {
		req, _ := http.NewRequest("POST", hs.URL+"/v1/pad/pair/tailnet", bytes.NewReader([]byte(`{}`)))
		req.Header = h
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 403 {
			t.Fatal("a browser-shaped request got through", h, resp.StatusCode)
		}
	}
}

// Code pairing refuses what a web page could send, so a page cannot burn the
// live code; and a revoke ends sessions even when the allow-list cannot be read.
func TestCodePairingAndRevokeHold(t *testing.T) {
	s, hs := tailnetServer(t)
	root := s.registry.Root
	code, err := s.registry.Issue()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		req, _ := http.NewRequest("POST", hs.URL+"/v1/pad/pair", bytes.NewReader([]byte(`{"code":"0000000000"}`)))
		req.Header.Set("Content-Type", "text/plain")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 403 {
			t.Fatal("a browser-shaped code attempt reached the registry", resp.StatusCode)
		}
	}
	c := client{t: t, url: hs.URL}
	var answer struct {
		Token  string
		Device Device
	}
	if json.Unmarshal(c.call("POST", "pad/pair", []byte(`{"code":"`+code+`","name":"Lab"}`), 200), &answer) != nil || answer.Token == "" {
		t.Fatal("the live code was burnt")
	}
	tailnetDev, _, err := s.registry.pairNode("nPIPPA", "iPad", func(*devices) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := Revoke(root, answer.Device.ID); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "jevons.json"), []byte("{not json"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Revoke(root, tailnetDev.ID); err == nil {
		t.Fatal("an unreadable allow-list went unreported")
	}
	if list, _ := s.registry.Devices(); len(list) != 0 {
		t.Fatal("the session survived a revoke whose allow-list update failed", list)
	}
}

// One caller's wrong guesses cannot burn the live code for the device it was
// delivered to.
func TestWrongGuessesStayWithTheirCaller(t *testing.T) {
	_, hs := tailnetServer(t)
	reg := Registry{Root: hs.Config.Handler.(*Server).registry.Root}
	code, err := reg.Issue()
	if err != nil {
		t.Fatal(err)
	}
	guess := func(code, from string) int {
		req, _ := http.NewRequest("POST", hs.URL+"/v1/pad/pair", bytes.NewReader([]byte(`{"code":"`+code+`","name":"x"}`)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(clientHeader, "test")
		req.Header.Set("X-Forwarded-For", from)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	for i := 0; i < 6; i++ {
		if status := guess("WRONGWRONG", "100.64.0.9"); status != 403 {
			t.Fatal("a wrong guess was not refused", status)
		}
	}
	if status := guess(code, "100.64.0.9"); status != 403 {
		t.Fatal("a caller past its wrong guesses could still redeem", status)
	}
	if status := guess(code, "100.64.0.26"); status != 200 {
		t.Fatal("another caller's guesses burnt the live code", status)
	}
}

// A window opened for an install closes itself when the device it is waiting
// for makes its first authenticated request: no watcher has to notice.
func TestInstallWindowClosesWhenTheDeviceIsBack(t *testing.T) {
	s, hs := tailnetServer(t)
	root := s.registry.Root
	code, err := s.registry.Issue()
	if err != nil {
		t.Fatal(err)
	}
	c := client{t: t, url: hs.URL}
	var answer struct {
		Token  string
		Device Device
	}
	if json.Unmarshal(c.call("POST", "pad/pair", []byte(`{"code":"`+code+`","name":"Fold"}`), 200), &answer) != nil {
		t.Fatal("pairing failed")
	}
	if err := Expect(root, "nFOLD", time.Hour, answer.Device.ID); err != nil {
		t.Fatal(err)
	}
	open := func() bool {
		var w bool
		_ = s.registry.access(false, func(ds *devices) error { _, w = ds.Expect["nFOLD"]; return nil })
		return w
	}
	if !open() {
		t.Fatal("the window did not open")
	}
	c.token = answer.Token
	c.call("GET", "status", nil, 200)
	if open() {
		t.Fatal("the window stayed open after the device came back")
	}
}

// From the confirming review: an earlier devices.json still loads; a window
// names only a paired device of its own node; the device a window waited
// for gives way when the node re-pairs, and revoking it closes the window.
func TestWindowsHoldTogether(t *testing.T) {
	s, hs := tailnetServer(t)
	root := s.registry.Root
	old := `{"Issued":"","Paired":{},"Expect":{"nPIPPA":"2026-12-14T07:33:50Z"}}`
	if err := os.WriteFile(filepath.Join(root, "devices.json"), []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.registry.Devices(); err != nil {
		t.Fatal("an earlier devices.json no longer loads:", err)
	}
	if Expect(root, "nPIPPA", time.Hour, "nosuchdevice") == nil {
		t.Fatal("a window named a device that is not paired")
	}
	code, _ := s.registry.Issue()
	c := client{t: t, url: hs.URL}
	var answer struct {
		Token  string
		Device Device
	}
	json.Unmarshal(c.call("POST", "pad/pair", []byte(`{"code":"`+code+`","name":"iPad"}`), 200), &answer)
	if err := Expect(root, "nPIPPA", time.Hour, answer.Device.ID); err != nil {
		t.Fatal(err)
	}
	who := tailnetPeer{Node: "nPIPPA", User: "owner@example.com"}
	s.identify = func(context.Context, *http.Request) (tailnetPeer, error) { return who, nil }
	if status, dev, _ := pairOverTailnet(t, hs, "", ""); status != 200 || dev.Node != "nPIPPA" {
		t.Fatal("the node could not re-pair", status)
	}
	if list, _ := s.registry.Devices(); len(list) != 1 || list[0].ID == answer.Device.ID {
		t.Fatal("the session the window waited for was left alongside the new one", list)
	}
	code, _ = s.registry.Issue()
	c.token = ""
	json.Unmarshal(c.call("POST", "pad/pair", []byte(`{"code":"`+code+`","name":"iPad"}`), 200), &answer)
	if err := Expect(root, "nPIPPA", time.Hour, answer.Device.ID); err != nil {
		t.Fatal(err)
	}
	if err := Revoke(root, answer.Device.ID); err != nil {
		t.Fatal(err)
	}
	if w, _ := Windows(root); len(w) != 0 {
		t.Fatal("revoking the device left its window open", w)
	}
}

// A code the Mac delivers is bound to the device's node: it pairs with chat
// only from there, takes over the node's session, and is withdrawn when the
// right code comes from anywhere else. A code shown for typing pairs without
// chat. A revoke ends a live code.
func TestDeliveredCodesAreBoundToTheirNode(t *testing.T) {
	s, hs := tailnetServer(t)
	root := s.registry.Root
	if _, err := s.registry.Issue("nNOTLISTED"); err == nil {
		t.Fatal("a code was bound to a node off the allow-list")
	}
	pair := func(code string, status int) Device {
		c := client{t: t, url: hs.URL}
		var answer struct{ Device Device }
		json.Unmarshal(c.call("POST", "pad/pair", []byte(`{"code":"`+code+`","name":"x"}`), status), &answer)
		return answer.Device
	}
	// Typed: no chat.
	code, _ := s.registry.Issue()
	if dev := pair(code, 200); dev.Chat || dev.Node != "" {
		t.Fatal("a typed code paired with chat", dev)
	}
	old := pair(must(s.registry.Issue()), 200)
	// Bound, presented by a local process that is not Tailscale: withdrawn.
	s.identify = func(context.Context, *http.Request) (tailnetPeer, error) { return tailnetPeer{}, errNotTailscale }
	code, _ = s.registry.Issue("nPIPPA", old.ID)
	pair(code, 403)
	if st, _ := CodeState(root); st.Active || st.Used {
		t.Fatal("a leaked bound code stayed live", st)
	}
	// Bound, presented from another allowed node: withdrawn.
	s.identify = func(context.Context, *http.Request) (tailnetPeer, error) {
		return tailnetPeer{Node: "nFOLD", User: "owner@example.com"}, nil
	}
	code, _ = s.registry.Issue("nPIPPA", old.ID)
	pair(code, 403)
	// Bound, from its node: chat, the node's session, the old one gone.
	s.identify = func(context.Context, *http.Request) (tailnetPeer, error) {
		return tailnetPeer{Node: "nPIPPA", User: "owner@example.com"}, nil
	}
	code, _ = s.registry.Issue("nPIPPA", old.ID)
	dev := pair(code, 200)
	if !dev.Chat || dev.Node != "nPIPPA" {
		t.Fatal("a bound code did not pair with chat from its node", dev)
	}
	if st, _ := CodeState(root); st.Active || !st.Used {
		t.Fatal("redeeming did not show in the code state", st)
	}
	for _, d := range must(s.registry.Devices()) {
		if d.ID == old.ID {
			t.Fatal("the replaced session survived")
		}
	}
	// A revoke ends a live code, bound or not.
	if _, err := s.registry.Issue("nPIPPA"); err != nil {
		t.Fatal(err)
	}
	if err := Revoke(root, dev.ID); err != nil {
		t.Fatal(err)
	}
	if st, _ := CodeState(root); st.Active {
		t.Fatal("a revoke left a code live", st)
	}
	if _, err := s.registry.Issue("nPIPPA"); err == nil {
		t.Fatal("a code was bound to a revoked node")
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// From the second confirming review: a bound code cannot replace a session
// that is gone or from another node; revoking the device a live code was to
// replace takes its node off the list; Used is set by redemption, for the
// node the code was bound to; a node-scoped withdraw leaves another's code.
func TestBoundCodesFollowRevokes(t *testing.T) {
	s, hs := tailnetServer(t)
	root := s.registry.Root
	c := client{t: t, url: hs.URL}
	var answer struct{ Device Device }
	json.Unmarshal(c.call("POST", "pad/pair", []byte(`{"code":"`+must(s.registry.Issue())+`","name":"x"}`), 200), &answer)
	old := answer.Device
	if _, err := s.registry.Issue("nPIPPA", "nosuchdevice"); err == nil {
		t.Fatal("a bound code would replace a session that is not paired")
	}
	if err := s.registry.Withdraw("nFOLD"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.registry.Issue("nPIPPA", old.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.registry.Withdraw("nFOLD"); err != nil {
		t.Fatal(err)
	}
	if st, _ := CodeState(root); !st.Active || st.For != "nPIPPA" || st.Used {
		t.Fatal("a withdraw for another node touched this code, or Used was stale", st)
	}
	if err := Revoke(root, old.ID); err != nil {
		t.Fatal(err)
	}
	if st, _ := CodeState(root); st.Active {
		t.Fatal("the revoke left the code live", st)
	}
	if _, err := s.registry.Issue("nPIPPA"); err == nil {
		t.Fatal("revoking the device to be replaced left its node on the list")
	}
	s.identify = func(context.Context, *http.Request) (tailnetPeer, error) {
		return tailnetPeer{Node: "nFOLD", User: "owner@example.com"}, nil
	}
	json.Unmarshal(c.call("POST", "pad/pair", []byte(`{"code":"`+must(s.registry.Issue("nFOLD"))+`","name":"x"}`), 200), &answer)
	if st, _ := CodeState(root); !st.Used || st.UsedFor != "nFOLD" {
		t.Fatal("redemption did not mark the code used for its node", st)
	}
}

// From the third confirming review: an empty target revokes nothing; an
// empty node withdraws nothing; a node taken off the list keeps no session.
func TestRevokeEdges(t *testing.T) {
	s, hs := tailnetServer(t)
	root := s.registry.Root
	if _, err := s.registry.Issue("nFOLD"); err != nil {
		t.Fatal(err)
	}
	if Revoke(root, "") == nil || Revoke(root, " ") == nil {
		t.Fatal("an empty target revoked something")
	}
	if s.registry.Withdraw("") == nil {
		t.Fatal("an empty node was taken as a withdraw")
	}
	if st, _ := CodeState(root); !st.Active {
		t.Fatal("the code did not survive empty arguments", st)
	}
	s.registry.Withdraw()
	c := client{t: t, url: hs.URL}
	var answer struct{ Device Device }
	json.Unmarshal(c.call("POST", "pad/pair", []byte(`{"code":"`+must(s.registry.Issue())+`","name":"x"}`), 200), &answer)
	old := answer.Device
	s.identify = func(context.Context, *http.Request) (tailnetPeer, error) {
		return tailnetPeer{Node: "nPIPPA", User: "owner@example.com"}, nil
	}
	if status, _, _ := pairOverTailnet(t, hs, "", ""); status != 403 {
		t.Fatal("paired with no window open", status)
	}
	if err := Expect(root, "nPIPPA", time.Hour); err != nil {
		t.Fatal(err)
	}
	if status, _, _ := pairOverTailnet(t, hs, "", ""); status != 200 {
		t.Fatal("tailnet pairing failed", status)
	}
	if _, err := s.registry.Issue("nPIPPA", old.ID); err != nil {
		t.Fatal(err)
	}
	if err := Revoke(root, old.ID); err != nil {
		t.Fatal(err)
	}
	for _, d := range must(s.registry.Devices()) {
		if d.Node == "nPIPPA" {
			t.Fatal("a session from a node taken off the list survived", d)
		}
	}
}

// From the fourth confirming review: a flow withdraws only its own code;
// revoking a node ends the code-paired session its window names.
func TestRevokeLinkedAndOwnCode(t *testing.T) {
	s, hs := tailnetServer(t)
	root := s.registry.Root
	mine := must(s.registry.Issue())
	s.registry.Withdraw()
	theirs := must(s.registry.Issue("nFOLD"))
	if err := s.registry.WithdrawCode(mine); err != nil {
		t.Fatal(err)
	}
	if st, _ := CodeState(root); !st.Active {
		t.Fatal("withdrawing an ended code cancelled another's")
	}
	if err := s.registry.WithdrawCode(theirs); err != nil {
		t.Fatal(err)
	}
	if st, _ := CodeState(root); st.Active {
		t.Fatal("a flow could not withdraw its own code")
	}
	c := client{t: t, url: hs.URL}
	var answer struct{ Device Device }
	json.Unmarshal(c.call("POST", "pad/pair", []byte(`{"code":"`+must(s.registry.Issue())+`","name":"x"}`), 200), &answer)
	if err := Expect(root, "nPIPPA", time.Hour, answer.Device.ID); err != nil {
		t.Fatal(err)
	}
	if err := Revoke(root, "nPIPPA"); err != nil {
		t.Fatal(err)
	}
	for _, d := range must(s.registry.Devices()) {
		if d.ID == answer.Device.ID {
			t.Fatal("revoking the node left the session its window named")
		}
	}
}
