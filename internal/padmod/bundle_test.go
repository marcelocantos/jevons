// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package padmod

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestDigestVector(t *testing.T) {
	hash, manifest, err := Digest(map[string]string{"a": "x&y<z>", "jevons": "return \"hi\"\n"})
	if err != nil {
		t.Fatal(err)
	}
	const wantManifest = `{"a":"x\u0026y\u003cz\u003e","jevons":"return \"hi\"\n"}`
	const wantHash = "720d8d2c914229086f7beb16f971284b3ac479df871c210f4e81271896eb950a"
	if string(manifest) != wantManifest || hash != wantHash {
		t.Fatalf("manifest %s\nhash %s", manifest, hash)
	}
}

func TestBundleIdentifiesItsSource(t *testing.T) {
	b, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	identity := b.Modules["bundle_hash"]
	delete(b.Modules, "bundle_hash")
	manifest, err := json.Marshal(b.Modules)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(manifest)
	if b.Hash != hex.EncodeToString(digest[:]) || len(b.Hash) != 64 || identity != fmt.Sprintf("return %q", b.Hash) {
		t.Fatal("the running VM must see the source manifest's hash")
	}
}

// Text the owner reads is plain words: a backtick in a string is Markdown the
// screen does not render ("run `jevons pad pair`" showed its backticks). The
// modules that parse Markdown or match code spans use the character as syntax,
// and are not held to this.
func TestNoBackticksInOwnerFacingText(t *testing.T) {
	syntax := map[string]bool{"markdown": true, "links": true, "voice": true, "secrets": true}
	b, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for name, source := range b.Modules {
		if syntax[name] {
			continue
		}
		for i, line := range strings.Split(source, "\n") {
			code := strings.TrimSpace(line)
			if strings.HasPrefix(code, "--") {
				continue
			}
			if at := strings.Index(code, " -- "); at >= 0 {
				code = code[:at]
			}
			if strings.Contains(code, "`") {
				t.Errorf("%s.luau:%d has a backtick in text the owner reads: %s", name, i+1, strings.TrimSpace(line))
			}
		}
	}
}

func TestSharedVectors(t *testing.T) {
	data, err := os.ReadFile("vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct{ Name, Manifest, Expected string }
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, v := range cases {
		m := map[string]string{}
		var got string
		// The service seals files, not JSON. Preserve duplicate keys and
		// malformed UTF-16 in the fixture instead of silently repairing them.
		d := json.NewDecoder(strings.NewReader(v.Manifest))
		_, err := d.Token()
		for err == nil && d.More() {
			name, _ := d.Token()
			var raw json.RawMessage
			var text string
			if err = d.Decode(&raw); err != nil {
				break
			}
			err = json.Unmarshal(raw, &text)
			if _, duplicate := m[name.(string)]; duplicate || !validEscapes(raw) {
				err = fmt.Errorf("invalid test manifest")
			}
			m[name.(string)] = text
		}
		if err == nil {
			if b, err := Seal(m); err == nil {
				got = b.Hash
			}
		}
		if got != v.Expected {
			t.Errorf("%s got %q, expected %q", v.Name, got, v.Expected)
		}
	}
	if _, err := Seal(map[string]string{"jevons": string([]byte{0xff})}); err == nil {
		t.Error("accepted invalid UTF-8")
	}
}

// json.Unmarshal substitutes a replacement character for an unmatched
// surrogate. Decode the vector's escapes before that information is lost.
func validEscapes(raw []byte) bool {
	for i := 0; i+1 < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if raw[i] != 'u' {
			continue
		}
		if i+4 >= len(raw) {
			return false
		}
		x, err := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		if err != nil {
			return false
		}
		i += 4
		if x < 0xd800 || x > 0xdfff {
			continue
		}
		if x >= 0xdc00 || i+6 >= len(raw) || string(raw[i+1:i+3]) != "\\u" {
			return false
		}
		y, err := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
		if err != nil || y < 0xdc00 || y > 0xdfff {
			return false
		}
		i += 6
	}
	return true
}
