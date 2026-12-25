// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
)

// The service's log is read by agents and pasted into reports, so it is the
// owner's alone: launchd creates the file the service writes to (stderr) with
// the default 0644 in a 0755 folder, and the service takes it back at every
// start. And no line names the tailnet: a tailnet's domain (tail1234.ts.net)
// says whose it is, so it is withheld wherever a line comes to carry it, not
// only where one is known to (scan 2026-12-23, J7).

// tailnetDomain is a tailnet's own name: the label before ".ts.net", as in
// "host.tail1234.ts.net." (the host's label stays; it says which node).
var tailnetDomain = regexp.MustCompile(`(?i)\b[a-z0-9-]+\.ts\.net\b`)

// withholdTailnet takes the tailnet's domain out of text.
func withholdTailnet(text string) string {
	return tailnetDomain.ReplaceAllString(text, "<tailnet>")
}

// withholdingTailnet writes to w with the tailnet's domain taken out. The
// log package writes one whole line at a time.
type withholdingTailnet struct{ w io.Writer }

func (t withholdingTailnet) Write(p []byte) (int, error) {
	if _, err := t.w.Write([]byte(withholdTailnet(string(p)))); err != nil {
		return 0, err
	}
	return len(p), nil
}

// ErrWriter is standard error with the tailnet's domain taken out of what is
// written to it: for the lines the service and its command write there
// directly (an error that ends a command, a topic link problem), which do not
// pass through the log package and so not through SecureLog's filter. Standard
// error is read when it is called, so a command that redirects it is followed.
func ErrWriter() io.Writer { return withholdingTailnet{os.Stderr} }

// SecureLog makes the service's log private and keeps the tailnet out of it:
// the file standard error is, if it is a file, 0600, and its folder 0700 (when
// it is the owner's), and the log package's lines go through withholdTailnet.
// Call it once, when the service starts.
func SecureLog() {
	log.SetOutput(ErrWriter())
	for _, f := range []*os.File{os.Stderr, os.Stdout} {
		if err := securePrivateLog(f, logFilePath(f)); err != nil {
			log.Printf("log: could not make the log private: %v", err)
		}
	}
}

// securePrivateLog makes f (a log file, at path when it is known) 0600 and
// the folder holding it 0700. Anything that is not a regular file (a
// terminal, a pipe) is left alone, as is a folder someone else owns.
func securePrivateLog(f *os.File, path string) error {
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	var first error
	if fi.Mode().Perm()&0o077 != 0 {
		first = f.Chmod(0o600)
	}
	if path == "" {
		return first
	}
	dir := filepath.Dir(path)
	di, err := os.Stat(dir)
	if err != nil || !di.IsDir() || !ownedByMe(di) {
		return first
	}
	if di.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(dir, 0o700); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func ownedByMe(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Uid == uint32(os.Geteuid())
}
