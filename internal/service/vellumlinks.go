// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"errors"
	"io/fs"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Where a pad opens a Markdown file named by its path on this Mac: Vellum's
// remote reader, a read-only page for one document that the owner publishes to
// their tailnet (Vellum's viewer.remote: url and folders). The pad gets the
// reader's address and folders in topic_source.links and links a path only
// under one of them (links.luau); a path elsewhere, or no reader configured,
// stays as text. The address is read from Vellum's own configuration, never
// written into the pad bundle.

// vellumEvery is how long a look at the configuration is trusted.
const vellumEvery = 10 * time.Second

// vellumReader is links' "vellum" entry.
type vellumReader struct {
	URL   string   `json:"url"`
	Roots []string `json:"roots"`
}

// vellumBook belongs to the topic watcher's goroutine, but for reader, which
// feed.mu guards and which is replaced whole, never changed.
type vellumBook struct {
	// path is Vellum's configuration file; "" is the usual place.
	path   string
	looked time.Time
	reader *vellumReader
	failed fault
}

// vellumConfigPath is Vellum's configuration file: $XDG_CONFIG_HOME/vellum
// when that is an absolute path, else ~/.config/vellum.
func vellumConfigPath() (string, error) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(dir) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "vellum", "config.yaml"), nil
}

// parseVellumReader reads the reader's address and folders from Vellum's
// configuration, or nil when it names no usable reader: no url, a url that
// is not http(s)://host with no path, or no absolute folder.
func parseVellumReader(data []byte, home string) (*vellumReader, error) {
	var cfg struct {
		Viewer struct {
			Remote struct {
				URL     string   `yaml:"url"`
				Folders []string `yaml:"folders"`
			} `yaml:"remote"`
		} `yaml:"viewer"`
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, errors.New("the file is not valid YAML")
	}
	r := cfg.Viewer.Remote
	if strings.TrimSpace(r.URL) == "" {
		return nil, nil
	}
	u, err := url.Parse(strings.TrimSpace(r.URL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("viewer.remote.url is not http(s)://host")
	}
	out := &vellumReader{URL: u.Scheme + "://" + u.Host}
	add := func(p string) {
		if !slices.Contains(out.Roots, p) {
			out.Roots = append(out.Roots, p)
		}
	}
	for _, f := range r.Folders {
		f = strings.TrimSpace(f)
		if f == "~" || strings.HasPrefix(f, "~/") {
			if home == "" {
				continue
			}
			f = home + f[1:]
		}
		if !filepath.IsAbs(f) {
			continue
		}
		f = filepath.Clean(f)
		add(f)
		// /tmp is /private/tmp on macOS, and agents write either.
		if rest, ok := strings.CutPrefix(f, "/private/tmp/"); ok {
			add("/tmp/" + rest)
		}
	}
	if len(out.Roots) == 0 {
		return nil, errors.New("viewer.remote.folders names no absolute folder")
	}
	return out, nil
}

func (b *vellumBook) read() (*vellumReader, error) {
	path := b.path
	if path == "" {
		var err error
		if path, err = vellumConfigPath(); err != nil {
			return nil, err
		}
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return parseVellumReader(data, home)
}

// lookForVellumReader brings the reader's address up to date with Vellum's
// configuration. A configuration that can't be read or understood is logged
// once, and there are no links until it is mended.
func (f *topicFeed) lookForVellumReader() {
	book := &f.vellum
	if time.Since(book.looked) < vellumEvery {
		return
	}
	// The first look is how things are, not news: only a change is logged.
	first := book.looked.IsZero()
	book.looked = time.Now()
	reader, err := book.read()
	if err != nil {
		faultOnce(&book.failed, "vellum links: %v", err)
	} else {
		faultCleared(&book.failed, "vellum links: the configuration is read again")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	same := reader == book.reader || reader != nil && book.reader != nil &&
		reader.URL == book.reader.URL && slices.Equal(reader.Roots, book.reader.Roots)
	if !same {
		book.reader = reader
		f.revision++
		switch {
		case first:
		case reader == nil:
			log.Print("vellum links: no reader now, Markdown paths stay as text")
		default:
			log.Printf("vellum links: now Markdown paths under %d folders open in the reader", len(reader.Roots))
		}
	}
}
