// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Package padmod embeds the Jevons interface in the signed service.
package padmod

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

//go:embed bundle/*.luau
var files embed.FS

// Read the limits from the same Luau source the pad executes. A missing
// constant is a broken build, not permission to publish a hidden option.
func OptionLimits() (card, child, depth int) {
	source, err := files.ReadFile("bundle/topics.luau")
	if err != nil {
		panic(err)
	}
	limit := func(name string) int {
		for line := range strings.Lines(string(source)) {
			if value, ok := strings.CutPrefix(line, "local "+name+" = "); ok {
				if n, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && n > 0 {
					return n
				}
			}
		}
		panic("missing or invalid pad limit: " + name)
	}
	return limit("MAX_OPTIONS"), limit("MAX_ASK_OPTIONS"), limit("MAX_ASK_DEPTH")
}

type Bundle struct {
	Entry   string            `json:"entry"`
	Hash    string            `json:"hash"`
	Modules map[string]string `json:"modules"`
}

func Load() (Bundle, error) {
	b := Bundle{Entry: "jevons", Modules: map[string]string{}}
	names, err := fs.Glob(files, "bundle/*.luau")
	if err != nil {
		return b, err
	}
	for _, path := range names {
		data, err := files.ReadFile(path)
		if err != nil {
			return b, err
		}
		b.Modules[strings.TrimSuffix(strings.TrimPrefix(path, "bundle/"), ".luau")] = string(data)
	}
	return Seal(b.Modules)
}

// Seal names a module set with the same hash Load gives the embedded
// sources. bundle_hash is not part of the manifest it hashes; it is added
// so a running VM can read its own identity.
func Seal(modules map[string]string) (Bundle, error) {
	b := Bundle{Entry: "jevons", Modules: map[string]string{}}
	for name, source := range modules {
		if name == "bundle_hash" {
			continue
		}
		b.Modules[name] = source
	}
	if b.Modules[b.Entry] == "" {
		return b, fmt.Errorf("missing Jevons entry")
	}
	hash, _, err := Digest(b.Modules)
	if err != nil {
		return b, err
	}
	b.Hash = hash
	// The identity is derived from the source manifest. Include it in the
	// bundle itself so even a cached VM knows its own hash, independently
	// of which version is now being offered by the service.
	b.Modules["bundle_hash"] = fmt.Sprintf("return %q", b.Hash)
	return b, nil
}

var moduleName = regexp.MustCompile("^[a-z0-9_]+$")

// Digest is the full SHA-256 of the module manifest, the same bytes Seal
// names a bundle with. bundle_hash is not part of the manifest. The pad
// computes this over a download and runs the bytes only when it equals the
// served fact. Go's encoding/json is the canonical form (sorted keys, HTML
// escaped).
func Digest(modules map[string]string) (string, []byte, error) {
	clean := make(map[string]string, len(modules))
	for name, source := range modules {
		if name == "bundle_hash" {
			continue
		}
		if !moduleName.MatchString(name) || !utf8.ValidString(source) {
			return "", nil, fmt.Errorf("invalid module name or encoding")
		}
		clean[name] = source
	}
	manifest, err := json.Marshal(clean)
	if err != nil {
		return "", nil, err
	}
	sum := sha256.Sum256(manifest)
	return hex.EncodeToString(sum[:]), manifest, nil
}
