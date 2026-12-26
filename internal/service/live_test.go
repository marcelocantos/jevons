// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
)

// A live journey against the running Jevons service, on the conversation it
// is configured for, which must be a scratch conversation: the signed Mac lab
// app pairs, sends, edits, sends again 50 ms after typing, restarts and finds
// its edit again. T3 is then read to count what arrived. The lab device is
// revoked afterwards. Runs only when JEVONS_LIVE_HOME, JEVONS_LIVE_PORT,
// JEVONS_LIVE_APP and JEVONS_LIVE_SCRATCH (the expected conversation title) are set.
//
// The lab app refuses any port below 49152, so it can never reach a real
// service by accident. Here a loopback proxy on an ephemeral port stands in
// front of the service, and the first failed launch ends the run with its
// crash report named, never a relaunch.
func TestLiveService(t *testing.T) {
	home, port, app, scratch := os.Getenv("JEVONS_LIVE_HOME"), os.Getenv("JEVONS_LIVE_PORT"), os.Getenv("JEVONS_LIVE_APP"), os.Getenv("JEVONS_LIVE_SCRATCH")
	if home == "" || port == "" || app == "" || scratch == "" {
		t.Skip("live journey: set JEVONS_LIVE_HOME, JEVONS_LIVE_PORT, JEVONS_LIVE_APP and JEVONS_LIVE_SCRATCH")
	}
	var cfg Config
	if err := readPrivate(filepath.Join(home, "jevons.json"), &cfg); err != nil {
		t.Fatal(err)
	}
	keychainTests(t)
	token, err := loadSecret(keychainService, cfg.Connection.ClientID)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Connection.AccessToken = token
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
	defer cancel()
	c := conversation.NewClient(&conversation.ClientArgs{Credential: &cfg.Connection, ClientName: "Jevons live journey"})
	page, err := c.Read(ctx, cfg.Thread)
	if err != nil {
		t.Fatal("read the conversation:", err)
	}
	if page.Thread.Title != scratch {
		t.Fatalf("the service serves %q, not the scratch conversation %q: refusing to send", page.Thread.Title, scratch)
	}
	last := -1
	for _, i := range page.Items {
		last = max(last, i.Position)
	}
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	tag := "L" + hex.EncodeToString(b)

	target, err := url.Parse("http://127.0.0.1:" + port)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	proxy := &http.Server{Handler: httputil.NewSingleHostReverseProxy(target)}
	go proxy.Serve(ln)
	defer proxy.Close()
	labPort := ln.Addr().(*net.TCPAddr).Port
	if labPort < 49152 {
		t.Fatalf("the proxy took port %d, below the lab's ephemeral floor: not launching", labPort)
	}
	if resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/v1/pad/bundle", labPort)); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("the service is not answering through the proxy: %v", err)
	} else {
		resp.Body.Close()
	}

	reg := Registry{Root: home}
	code, err := reg.Issue()
	if err != nil {
		t.Fatal(err)
	}
	before := map[string]bool{}
	list, _ := reg.Devices()
	for _, d := range list {
		before[d.ID] = true
	}
	var lab []string
	defer func() {
		for _, id := range lab {
			if err := reg.Set(id, "revoke"); err != nil {
				t.Error("could not revoke the lab device", id, err)
			} else {
				t.Log("lab device revoked", id)
			}
		}
	}()
	go func() {
		for ctx.Err() == nil {
			list, _ := reg.Devices()
			for _, d := range list {
				if !before[d.ID] && !d.Chat && reg.Set(d.ID, "on") == nil {
					lab = append(lab, d.ID)
					return
				}
			}
			time.Sleep(200 * time.Millisecond)
		}
	}()
	for _, input := range []string{code, ""} {
		dir := t.TempDir()
		in, out := filepath.Join(dir, "in"), filepath.Join(dir, "out")
		if err := os.WriteFile(in, []byte(input+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		launched := time.Now()
		run, stop := context.WithTimeout(ctx, 150*time.Second)
		err := exec.CommandContext(run, "/usr/bin/open", "-n", "-W", "-g", "--env", fmt.Sprintf("LAB_PORT=%d", labPort),
			"--env", "LAB_LIVE="+tag, "--stdin", in, "--stdout", out, app).Run()
		stop()
		got, _ := os.ReadFile(out)
		for _, line := range strings.Split(string(got), "\n") {
			if line != "" && !strings.HasPrefix(line, "LAB image ") {
				t.Log(line)
			}
		}
		if err != nil || !bytes.Contains(got, []byte("LAB finished\n")) {
			crashes, _ := filepath.Glob(filepath.Join(os.Getenv("HOME"), "Library/Logs/DiagnosticReports/Jevons-*.ips"))
			for _, c := range crashes {
				if fi, e := os.Stat(c); e == nil && fi.ModTime().After(launched) {
					t.Log("crash report:", c)
				}
			}
			t.Fatalf("live launch did not finish (%v); stopping here rather than relaunching", err)
		}
	}
	page, err = c.Read(ctx, cfg.Thread)
	if err != nil {
		t.Fatal(err)
	}
	sent, edited, fast := 0, 0, 0
	for _, i := range page.Items {
		if i.Position <= last || i.Type != "user_message" {
			continue
		}
		switch {
		case strings.Contains(i.Text, "Jevons Mac live fast send "+tag):
			fast++
		case strings.Contains(i.Text, "Jevons Mac live check, edited "+tag):
			edited++
		case strings.Contains(i.Text, "Jevons Mac live check "+tag):
			sent++
		}
	}
	t.Log(fmt.Sprintf("T3 received: message %d, edit %d, fast send %d", sent, edited, fast))
	if sent != 1 || edited != 1 || fast != 1 {
		t.Fatal("each must arrive exactly once")
	}
}

// Hosted dictation and hosted speech through the running service, with no
// sound on the Mac: the words are rendered to a file by `say -o` (never
// played) and streamed in as a device's microphone; the spoken sample comes
// back as data and is only decoded. Runs only when JEVONS_LIVE_HOME and
// JEVONS_LIVE_PORT are set and JEVONS_LIVE_VOICE=1.
func TestLiveVoice(t *testing.T) {
	home, port := os.Getenv("JEVONS_LIVE_HOME"), os.Getenv("JEVONS_LIVE_PORT")
	if home == "" || port == "" || os.Getenv("JEVONS_LIVE_VOICE") != "1" {
		t.Skip("live voice: set JEVONS_LIVE_HOME, JEVONS_LIVE_PORT and JEVONS_LIVE_VOICE=1")
	}
	reg := Registry{Root: home}
	code, err := reg.Issue()
	if err != nil {
		t.Fatal(err)
	}
	d, token, err := reg.redeem(code, "Jevons live voice check")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := reg.Set(d.ID, "revoke"); err != nil {
			t.Error("could not revoke the check device", err)
		}
	}()
	if err := reg.Set(d.ID, "on"); err != nil {
		t.Fatal(err)
	}
	c := client{t: t, url: "http://127.0.0.1:" + port, token: token}

	wav := filepath.Join(t.TempDir(), "words.wav")
	if out, err := exec.Command("/usr/bin/say", "-o", wav, "--file-format=WAVE", "--data-format=LEI16@16000", "--channels=1",
		"Hello Jevons. This is a rehearsal of hosted dictation.").CombinedOutput(); err != nil {
		t.Fatal("say:", err, string(out))
	}
	raw, err := os.ReadFile(wav)
	if err != nil {
		t.Fatal(err)
	}
	at := bytes.Index(raw, []byte("data"))
	if at < 0 || len(raw) < at+8 {
		t.Fatal("no audio in the rendered file")
	}
	pcm := raw[at+8:]
	mic := clientLink(t, micDDL, true)
	words := clientLink(t, wordsDDL, false)
	pk := 1
	mic.write(t, "INSERT INTO mic(pk,value) VALUES(?,?)", pk, `{"type":"start"}`)
	const frame = 3200 // 100 ms of 16 kHz 16-bit mono
	for off := 0; off < len(pcm); off += frame {
		end := min(off+frame, len(pcm))
		pk++
		mic.write(t, "INSERT INTO mic(pk,value) VALUES(?,?)", pk, encoded(record{"type": "audio", "data": base64.StdEncoding.EncodeToString(pcm[off:end])}))
		if pk%10 == 0 {
			c.sync("mic", mic)
			time.Sleep(time.Second)
		}
	}
	pk++
	mic.write(t, "INSERT INTO mic(pk,value) VALUES(?,?)", pk, `{"type":"stop"}`)
	c.sync("mic", mic)
	deadline := time.Now().Add(30 * time.Second)
	var heard string
	for time.Now().Before(deadline) {
		c.sync("words", words)
		heard = words.scalar(t, "SELECT COALESCE(group_concat(value),'') FROM words")
		if strings.Contains(heard, `"reason":"stopped"`) {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if !strings.Contains(strings.ToLower(heard), "rehearsal") {
		t.Fatal("hosted dictation did not return the words; got:", heard)
	}
	t.Log("hosted dictation heard the rehearsal sentence")

	dev := clientLink(t, deviceDDL, true)
	chat := clientLink(t, chatDDL, false)
	dev.write(t, "INSERT INTO pad_state(pad_id,key,value,at) VALUES('pad','request/speak',?,1)",
		`{"method":"POST","path":"/v1/speech/sample","body":{"voice":"en-AU-Chirp3-HD-Leda"}}`)
	deadline = time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		c.sync("device", dev)
		c.sync("chat", chat)
		if chat.scalar(t, "SELECT count(*) FROM ack WHERE id='speak'") == "1" {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	status, result := ackOf(t, chat, "speak")
	var clip struct{ Data, Mime string }
	if status != "200" || json.Unmarshal([]byte(result), &clip) != nil {
		t.Fatal("hosted speech refused:", status, len(result))
	}
	audio, err := base64.StdEncoding.DecodeString(clip.Data)
	if err != nil || len(audio) < 1000 {
		t.Fatal("hosted speech returned no audio", len(audio), err)
	}
	t.Log(fmt.Sprintf("hosted speech returned %d bytes of %s (decoded, not played)", len(audio), clip.Mime))
}

// The cutover APK on an emulator, against the running service over its real
// origin: install over the previous Jevons APK (when given), pair through a
// jevons://pair link with one tap on Pair, send a message, read T3 for it
// exactly once, then come back after Back and Home to the chat. The device
// is revoked afterwards. Runs only when JEVONS_LIVE_HOME, JEVONS_LIVE_SCRATCH,
// JEVONS_LIVE_APK and an emulator ANDROID_SERIAL are set.
func TestLiveAndroid(t *testing.T) {
	home, scratch, apk, serial := os.Getenv("JEVONS_LIVE_HOME"), os.Getenv("JEVONS_LIVE_SCRATCH"), os.Getenv("JEVONS_LIVE_APK"), os.Getenv("ANDROID_SERIAL")
	if home == "" || scratch == "" || apk == "" {
		t.Skip("live Android: set JEVONS_LIVE_HOME, JEVONS_LIVE_SCRATCH, JEVONS_LIVE_APK and ANDROID_SERIAL")
	}
	if !strings.HasPrefix(serial, "emulator-") {
		t.Fatal("refusing to drive", serial, ": only an emulator")
	}
	var cfg Config
	if err := readPrivate(filepath.Join(home, "jevons.json"), &cfg); err != nil {
		t.Fatal(err)
	}
	keychainTests(t)
	token, err := loadSecret(keychainService, cfg.Connection.ClientID)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Connection.AccessToken = token
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()
	tc := conversation.NewClient(&conversation.ClientArgs{Credential: &cfg.Connection, ClientName: "Jevons live journey"})
	page, err := tc.Read(ctx, cfg.Thread)
	if err != nil || page.Thread.Title != scratch {
		t.Fatalf("the service does not serve the scratch conversation %q: refusing to send (%v)", scratch, err)
	}
	last := -1
	for _, i := range page.Items {
		last = max(last, i.Position)
	}
	// The pairing code is on screen while the sheet is up; it never goes into the output.
	var code string
	redact := func(s string) string {
		if code == "" {
			return s
		}
		return strings.ReplaceAll(s, code, "<pairing code>")
	}
	adb := func(args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, "adb", append([]string{"-s", serial}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("adb %s: %v %s", args[0], err, redact(string(out)))
		}
		return string(out)
	}
	type node struct {
		text, desc, class string
		x, y              int
	}
	screen := func() []node {
		// A dump that failed leaves the file of the dump before it: that is another screen, so it
		// is read as no screen and the wait goes round again.
		if !strings.Contains(adb("shell", "uiautomator", "dump", "/sdcard/live-ui.xml"), "dumped to") {
			return nil
		}
		xml := adb("exec-out", "cat", "/sdcard/live-ui.xml")
		var nodes []node
		for _, part := range strings.Split(xml, "<node ")[1:] {
			attr := func(k string) string {
				i := strings.Index(part, k+`="`)
				if i < 0 {
					return ""
				}
				rest := part[i+len(k)+2:]
				return rest[:strings.IndexByte(rest, '"')]
			}
			var x1, y1, x2, y2 int
			fmt.Sscanf(attr("bounds"), "[%d,%d][%d,%d]", &x1, &y1, &x2, &y2)
			nodes = append(nodes, node{attr("text"), attr("content-desc"), attr("class"), (x1 + x2) / 2, (y1 + y2) / 2})
		}
		return nodes
	}
	waitFor := func(what string, match func(node) bool, seconds int) node {
		t.Helper()
		var seen []string
		for i := 0; i < seconds; i++ {
			seen = seen[:0]
			for _, n := range screen() {
				if match(n) {
					return n
				}
				if n.text != "" {
					seen = append(seen, redact(n.text))
				} else if n.desc != "" {
					seen = append(seen, redact(n.desc))
				}
			}
			time.Sleep(time.Second)
		}
		t.Fatalf("%s not seen within %d s; on screen: %q", what, seconds, seen)
		return node{}
	}
	chatShown := func(n node) bool { return n.desc == "chatComposer" || n.desc == "chatTranscript" }

	if old := os.Getenv("JEVONS_LIVE_ROLLBACK_APK"); old != "" {
		adb("install", old)
		t.Log("installed the previous Jevons APK")
	}
	adb("install", "-r", apk)
	t.Log("installed the cutover APK over it")
	adb("shell", "input", "keyevent", "KEYCODE_WAKEUP")
	adb("shell", "wm", "dismiss-keyguard")

	reg := Registry{Root: home}
	if code, err = reg.Issue(); err != nil {
		t.Fatal(err)
	}
	before := map[string]bool{}
	list, _ := reg.Devices()
	for _, d := range list {
		before[d.ID] = true
	}
	var lab string
	defer func() {
		if lab != "" {
			if err := reg.Set(lab, "revoke"); err != nil {
				t.Error("could not revoke the emulator", err)
			} else {
				t.Log("emulator device revoked", lab)
			}
		}
	}()
	// As Spyder delivers it: the code as an extra on the launch intent.
	adb("shell", "am", "start", "-W", "-n", "com.canticode.jevons/.MainActivity", "--es", "JEVONS_PAIRING_CODE", code)
	// A delivered code pairs by itself: nothing is tapped.
	for i := 0; i < 60 && lab == ""; i++ {
		list, _ := reg.Devices()
		for _, d := range list {
			if !before[d.ID] {
				lab = d.ID
			}
		}
		time.Sleep(time.Second)
	}
	if lab == "" {
		t.Fatal("the emulator never paired")
	}
	if err := reg.Set(lab, "on"); err != nil {
		t.Fatal(err)
	}
	t.Log("paired through a launch extra with no tap; chat granted")
	waitFor("the chat", chatShown, 60)
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	tag := "A" + hex.EncodeToString(b)
	draft := waitFor("the message field", func(n node) bool { return strings.HasSuffix(n.class, "EditText") }, 60)
	adb("shell", "input", "tap", fmt.Sprint(draft.x), fmt.Sprint(draft.y))
	adb("shell", "input", "text", "Jevons%sAndroid%slive%scheck%s"+tag)
	send := waitFor("Send", func(n node) bool { return n.desc == "Send" }, 20)
	adb("shell", "input", "tap", fmt.Sprint(send.x), fmt.Sprint(send.y))
	got := 0
	for i := 0; i < 45 && got == 0; i++ {
		time.Sleep(time.Second)
		page, err := tc.Read(ctx, cfg.Thread)
		if err != nil {
			continue
		}
		got = 0
		for _, it := range page.Items {
			if it.Position > last && it.Type == "user_message" && strings.Contains(it.Text, "Jevons Android live check "+tag) {
				got++
			}
		}
	}
	time.Sleep(5 * time.Second)
	page, err = tc.Read(ctx, cfg.Thread)
	if err != nil {
		t.Fatal(err)
	}
	got = 0
	for _, it := range page.Items {
		if it.Position > last && it.Type == "user_message" && strings.Contains(it.Text, "Jevons Android live check "+tag) {
			got++
		}
	}
	if got != 1 {
		t.Fatalf("T3 received the Android message %d times", got)
	}
	t.Log("T3 received the Android message exactly once")
	waitFor("the sent message on screen", func(n node) bool { return strings.Contains(n.text, tag) || strings.Contains(n.desc, tag) }, 30)
	for _, away := range []string{"KEYCODE_BACK", "KEYCODE_HOME"} {
		adb("shell", "input", "keyevent", away)
		time.Sleep(3 * time.Second)
		adb("shell", "am", "start", "-W", "-f", "0x10200000", "-n", "com.canticode.jevons/.MainActivity")
		waitFor("the chat after "+away, chatShown, 45)
		t.Log("chat back after", away)
	}
}
