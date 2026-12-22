// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// install_pad.py atomically replaces current.json after the complete APK.
// Neither the replica nor a URL can name a file on the server.
type androidBuild struct {
	Rev                      string
	SHA256                   string
	Version, Size, Published int64
}

var (
	apkRevision = regexp.MustCompile("^[a-f0-9]{9,40}$")
	apkDigest   = regexp.MustCompile("^[a-f0-9]{64}$")
)

func currentAPK(dir string) (androidBuild, error) {
	var b androidBuild
	if err := readPrivate(filepath.Join(dir, "current.json"), &b); err != nil {
		return b, err
	}
	if !apkRevision.MatchString(b.Rev) || !apkDigest.MatchString(b.SHA256) ||
		b.Version < 1 || b.Version > 2_100_000_000 || b.Size < 1 || b.Size > 128<<20 || b.Published < 1 {
		return androidBuild{}, errors.New("invalid Android publication")
	}
	return b, nil
}

// Refresh before a chat pull, including after restart. Avoid a write or a
// new replication sequence for an unchanged publication.
func (l *session) shareAPK() {
	if l.apkDir == "" {
		return
	}
	b, err := currentAPK(l.apkDir)
	if errors.Is(err, os.ErrNotExist) {
		b = androidBuild{}
		err = nil
	}
	if err == nil && (!l.apkKnown || b != l.apk) {
		if b.Version == 0 {
			err = l.chat.db.Exec("DELETE FROM served_apk")
		} else {
			err = l.chat.db.Exec(`INSERT INTO served_apk(pk, rev, sha256, version, size, published)
				VALUES(1, ?, ?, ?, ?, ?)
				ON CONFLICT(pk) DO UPDATE SET rev=excluded.rev, sha256=excluded.sha256,
					version=excluded.version, size=excluded.size, published=excluded.published
				WHERE (rev,sha256,version,size,published) <>
					(excluded.rev,excluded.sha256,excluded.version,excluded.size,excluded.published)`,
				b.Rev, b.SHA256, b.Version, b.Size, b.Published)
		}
		if err == nil {
			l.apk, l.apkKnown = b, true
			if b.Version != 0 {
				log.Printf("Android build %s version=%d published=%d", b.Rev, b.Version, b.Published)
			}
		}
	}
	if err != nil && !l.apkFailed {
		log.Printf("sharing Android build: %v", err)
	}
	l.apkFailed = err != nil
}

const apkRoute = "GET /v1/pad/apk/{hash}"

func serveAPK(dir string, w http.ResponseWriter, r *http.Request) {
	b, err := currentAPK(dir)
	if err != nil || b.SHA256 != r.PathValue("hash") {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	f, err := os.OpenInRoot(dir, "jevons-debug-"+b.Rev+".apk")
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Size() != b.Size || stat.Mode().Perm()&0077 != 0 {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.android.package-archive")
	w.Header().Set("ETag", fmt.Sprintf("%q", b.SHA256))
	http.ServeContent(w, r, "base.apk", time.Time{}, f)
}

// LabAPK uses only the CLI lab's private home. There is no publish endpoint.
func (l *session) LabAPK(home string) {
	l.apkDir = filepath.Join(home, "builds", "android")
	l.mux.HandleFunc(apkRoute, func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		ok := l.allow(w, r)
		l.mu.Unlock()
		if ok {
			serveAPK(l.apkDir, w, r)
		}
	})
}
