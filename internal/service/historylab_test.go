// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// The owner's history is in the service's own databases, and an upgrade or a rollback is another
// executable opened on the same files. An older build, this one and the older one again serve one
// home, each killed, as launchd ends the service, while a message the owner wrote has landed in T3
// and the pad has not heard. Each must find every earlier landing as it was written, by the
// message's own id and by the id it has in T3; the message caught in between must land once; a pad
// that is live must be told of a change without converging again; and an applet, which no pad can
// give back, must still be there.
//
// The older executable is built by `make service-history-lab OLD=...`.
func TestServiceHistorySurvivesAnUpgradeAndADowngrade(t *testing.T) {
	lab, tree := os.Getenv("JEVONS_HISTORY_LAB"), os.Getenv("JEVONS_HISTORY_OLD")
	if lab == "" || tree == "" {
		t.Skip("run make service-history-lab OLD=an older checkout")
	}
	f := newFakeT3(t)
	f.mode.Store("up")
	f.server.Close()
	home := filepath.Join(shortDir(t), "home")
	if err := os.Rename(f.server.registry.Root, home); err != nil {
		t.Fatal(err)
	}
	dev := clientLink(t, deviceDDL+"\n"+ownerMessageDDL, true)
	chat := clientLink(t, chatDDL, false)
	live := func() bool { return chat.sink.State() == sqlpipe.ReplicaLive }
	pad := &client{t: t, token: f.c.token, replica: "pad"}
	write := func(id string) {
		dev.write(t, "INSERT INTO owner_message(id,thread_id,text,written_at) VALUES(?,'scratch',?,CAST(unixepoch('subsec')*1000 AS INTEGER))", id, "words of "+id)
	}

	const landings = "SELECT pk || ' ' || owner_message || ' ' || t3_message_id || ' ' || landed_at || refused FROM landing ORDER BY pk"
	const applets = "SELECT pk || ' ' || name || ' ' || hash || ' ' || updated_at || ' ' || state FROM applet ORDER BY pk"
	// What the files hold, read by neither build.
	stored := func(name, query string) string {
		t.Helper()
		found, err := filepath.Glob(filepath.Join(home, name))
		if err != nil || len(found) != 1 {
			t.Fatalf("%s: %v %v", name, found, err)
		}
		out, err := exec.Command("sqlite3", "-readonly", found[0], query).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	var wrote []string // every message, in order
	var kept, applet string
	for n, version := range []string{"old", "new", "old"} {
		if n == 2 {
			// The downgrade is the older executable on the databases as install_service.py leaves them.
			out, err := exec.Command("python3", "-B", "../../scripts/schema_rollback.py", "--home", home, "--tree", tree, "--apply").CombinedOutput()
			if err != nil {
				t.Fatalf("the databases cannot be taken back: %v\n%s", err, out)
			}
			t.Logf("going back: %s", out)
		}
		phase := fmt.Sprintf("%d, %s", n+1, version)
		url, kill := serveLab(t, filepath.Join(lab, version), home)
		pad.url = url
		ask, err := http.NewRequest("POST", url+"/v1/pipe/sync", nil)
		if err != nil {
			t.Fatal(err)
		}
		ask.Header.Set(tokenHeader, pad.token)
		ask.Header.Set(replicaHeader, "probe")
		probe, err := http.DefaultClient.Do(ask)
		if err != nil {
			t.Fatal(err)
		}
		probe.Body.Close()
		pad.two = probe.StatusCode == http.StatusNotFound

		// The device's request failed while the service was away, so it converges, as both hosts do.
		pad.sync("device", dev)
		pad.sync("chat", chat)
		if n == 0 {
			if _, err := Applet(home, AppletCommand{Op: "put", Name: "beeper", Title: "Beeper", Source: "return {}"}); err != nil {
				t.Fatal(err)
			}
			pad.sync("chat", chat)
		} else {
			wrote = append(wrote, fmt.Sprintf("caught%d", n))
			got := strings.Join(chat.column(t, landings), "\n")
			if got != kept || strings.Count(got, "\n") != len(wrote)-1 {
				t.Fatalf("%s: the pad is told of these landings:\n%s\nbefore, they were:\n%s", phase, got, kept)
			}
			if got := stored("applets.db", applets); got != applet {
				t.Fatalf("%s: the applet is %q, and was %q", phase, got, applet)
			}
		}
		if got := chat.scalar(t, applets); !strings.Contains(got, "beeper") {
			t.Fatalf("%s: the pad holds the applet %q", phase, got)
		}

		// A live pad asks only for what changed, and is sent it without a word of convergence.
		if !live() {
			t.Fatalf("%s: the pad is not live", phase)
		}
		id, before := fmt.Sprintf("live%d", n+1), chat.sink.CurrentSeq()
		write(id)
		wrote = append(wrote, id)
		pad.sync("device", dev)
		reply, err := chat.exchange(pad.pipe("chat", nil, 200))
		if err != nil || !live() || chat.sink.CurrentSeq() <= before {
			t.Fatalf("%s: a live pad's poll: %v, state %v, sequence %d after %d", phase, err, chat.sink.State(), chat.sink.CurrentSeq(), before)
		}
		msgs, err := unpack(reply)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range msgs {
			if _, ack := m.(sqlpipe.AckMsg); !ack {
				t.Fatalf("%s: a live pad answered a poll with %T", phase, m)
			}
		}
		if n := countRows(t, chat, "SELECT count(*) FROM landing WHERE owner_message=? AND t3_message_id!=''", id); n != 1 {
			t.Fatalf("%s: the live pad holds %d landings of %s", phase, n, id)
		}

		// The service takes a message and T3 has it. The pad hears neither answer: both are cut off,
		// the service is killed, and the pad goes back to its own rows.
		caught := fmt.Sprintf("caught%d", n+1)
		write(caught)
		cutOff(t, pad, dev, func() bool { return f.landed.Load() == int32(len(wrote)+1) })
		cut(t, pad, "chat", nil)
		kill()
		if got := countRows(t, chat, "SELECT count(*) FROM landing WHERE owner_message=?", caught); got != 0 {
			t.Fatalf("%s: the pad heard of %s, so nothing was cut off", phase, caught)
		}
		kept, applet = stored("chat-*.db", landings), stored("applets.db", applets)
		if strings.Count(kept, "\n") != len(wrote) || !strings.Contains(kept, caught) {
			t.Fatalf("%s: with %v and %s written, the service kept:\n%s", phase, wrote, caught, kept)
		}
	}

	// T3 was sent each message once, whichever build sent it, and the landings name T3's ids.
	f.thread.Lock()
	defer f.thread.Unlock()
	wrote = append(wrote, "caught3")
	if len(f.thread.items) != len(wrote) {
		t.Fatalf("T3 holds %d messages, and %d were written", len(f.thread.items), len(wrote))
	}
	for i, line := range strings.Split(kept, "\n") {
		sent := f.thread.items[i]
		if !strings.Contains(sent["text"].(string), "words of "+wrote[i]) {
			t.Fatalf("message %d in T3 is %q, want the words of %s", i+1, sent["text"], wrote[i])
		}
		if !strings.HasPrefix(line, fmt.Sprintf("%d %s %s ", i+1, wrote[i], sent["messageId"])) {
			t.Fatalf("landing %q is not of %s at T3's %s", line, wrote[i], sent["messageId"])
		}
	}
	t.Logf("each build found every landing as it was:\n%s", kept)
}

// serveLab runs one build's service on home until kill, which gives it no warning.
func serveLab(t *testing.T, program, home string) (url string, kill func()) {
	t.Helper()
	cmd := exec.Command(program)
	cmd.Env = append(os.Environ(), "JEVONS_HOME="+home, "HOME="+home)
	said := &bytes.Buffer{}
	cmd.Stderr = said
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	kill = func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
	t.Cleanup(func() {
		kill()
		if t.Failed() {
			t.Logf("%s said:\n%s", filepath.Base(program), said)
		}
	})
	timer := time.AfterFunc(patience, func() { _ = cmd.Process.Kill() })
	defer timer.Stop()
	line, err := bufio.NewReader(out).ReadString('\n')
	addr, ready := strings.CutPrefix(strings.TrimSpace(line), "READY ")
	if err != nil || !ready {
		kill()
		t.Fatalf("%s did not start: %q %v\n%s", program, line, err, said)
	}
	return "http://" + addr, kill
}

// cutOff sends what dev has written until the service has acted on it, and drops the reply that says so.
func cutOff(t *testing.T, c *client, dev *link, acted func() bool) {
	t.Helper()
	out, err := dev.exchange(nil)
	for range 16 {
		if err != nil {
			t.Fatal(err)
		}
		c.tables = strings.Join(dev.tables, ",")
		reply := cut(t, c, "device", out)
		c.tables = ""
		if acted() {
			return
		}
		out, err = dev.exchange(reply)
	}
	t.Fatal("the service did not act on what the device wrote")
}

// cut makes one request and gives back its reply, which the pad has not seen unless it is passed on.
func cut(t *testing.T, c *client, kind string, body []byte) []byte {
	t.Helper()
	path := "sync"
	if c.two {
		path = kind
	} else {
		body = channelBatch(t, kind, body)
	}
	req, err := http.NewRequest("POST", c.url+"/v1/pipe/"+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(tokenHeader, c.token)
	req.Header.Set(replicaHeader, c.replica)
	if c.tables != "" {
		req.Header.Set(tablesHeader, c.tables)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("%s: status %d, %v", kind, res.StatusCode, err)
	}
	if c.two {
		return data
	}
	return ofChannel(t, kind, data)
}
