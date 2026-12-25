// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An exit the pad wrote into pad_log (the platform's record of a process's death) is in the
// service log once, with the time it died and what the crash said, and not again on the next
// sync or after a restart; a row that is not an exit is not logged as one.
func TestPadExitsReachTheServiceLogOnce(t *testing.T) {
	f := newFakeT3(t)
	c, logged := f.c, f.logged
	dev := clientLink(t, deviceDDL, true)
	died := time.Now().Add(-90 * time.Minute).UnixMilli()
	exit := `{"id":"4321@%d","at":%d,"reason":"CRASH","process":"com.canticode.jevons","importance":"FOREGROUND","description":"crash","app_version":"0.1.3000","app_commit":"abc1234","crash":"IllegalStateException: bundle init failed https://x.example/secretseg/v1","trace":"SECRET-TRACE-TEXT"}`
	dev.write(t, "INSERT INTO pad_log(at,source,line) VALUES(?,'exit',?)", died, fmt.Sprintf(exit, died, died))
	dev.write(t, "INSERT INTO pad_log(at,source,line) VALUES(?,'host',?)", died+1, `{"t":1,"level":"fatal","tag":"crash","message":"HOST-LINE-NOT-AN-EXIT"}`)
	c.sync("device", dev)
	text := logged.String()
	stamp := time.UnixMilli(died).Format("2006-01-02 15:04:05.000")
	for _, part := range []string{" pad exit " + stamp + " CRASH process com.canticode.jevons (FOREGROUND) build 0.1.3000 abc1234 id 4321@", "crash: IllegalStateException: bundle init failed"} {
		if !strings.Contains(text, part) {
			t.Fatalf("the exit is not in the service log (%q):\n%s", part, text)
		}
	}
	if strings.Contains(text, "SECRET-TRACE-TEXT") || strings.Contains(text, "secretseg") || strings.Contains(text, "HOST-LINE-NOT-AN-EXIT") {
		t.Fatalf("the log carries more than the exit's account of itself:\n%s", text)
	}
	if n := strings.Count(text, " pad exit "); n != 1 {
		t.Fatalf("one exit logged %d times:\n%s", n, text)
	}
	// An exit older than the window is not replayed.
	dev.write(t, "INSERT INTO pad_log(at,source,line) VALUES(?,'exit',?)", time.Now().Add(-30*24*time.Hour).UnixMilli(), `{"id":"1@1","reason":"USER_REQUESTED","process":"com.canticode.jevons","description":"OLD-EXIT-NOT-REPLAYED"}`)
	// Another sync, and a later exit: only the new one.
	c.sync("device", dev)
	dev.write(t, "INSERT INTO pad_log(at,source,line) VALUES(?,'exit',?)", died+60000, `{"id":"4400@1","reason":"LOW_MEMORY","process":"com.canticode.jevons","importance":"CACHED","description":"empty #17"}`)
	c.sync("device", dev)
	if strings.Contains(logged.String(), "OLD-EXIT-NOT-REPLAYED") {
		t.Fatalf("an exit from a month ago was replayed:\n%s", logged.String())
	}
	if n := strings.Count(logged.String(), " pad exit "); n != 2 || !strings.Contains(logged.String(), "LOW_MEMORY process com.canticode.jevons (CACHED) id 4400@1 empty #17") {
		t.Fatalf("a second exit was logged %d exits in all:\n%s", n, logged.String())
	}
	// How far the log has got is kept with the device.
	kept, _ := filepath.Glob(filepath.Join(f.server.registry.Root, "device-*.json"))
	found := false
	for _, k := range kept {
		b, _ := os.ReadFile(k)
		found = found || strings.Contains(string(b), fmt.Sprintf(`"ExitLogAt":%d`, died+60000))
	}
	if !found {
		t.Fatalf("how far the exits are logged is not kept with the device: %v", kept)
	}
}
