// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func writeIcon(t *testing.T, path string, c color.NRGBA) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for i := 0; i < len(img.Pix); i += 4 {
		copy(img.Pix[i:], []byte{c.R, c.G, c.B, c.A})
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

// T3's setting comes first, then the repo's usual files; a repo with neither,
// and a topic with no repo, get nothing.
func TestRepoIcons(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	set := filepath.Join(home, "work", "github.com", "o", "set")
	plain := filepath.Join(home, "work", "github.com", "o", "plain")
	bare := filepath.Join(home, "work", "github.com", "o", "bare")
	writeIcon(t, filepath.Join(set, "icons", "mine.png"), color.NRGBA{255, 0, 0, 255})
	writeIcon(t, filepath.Join(set, "assets", "icon.png"), color.NRGBA{0, 255, 0, 255})
	writeIcon(t, filepath.Join(plain, "public", "favicon.png"), color.NRGBA{0, 0, 255, 255})
	if err := os.MkdirAll(bare, 0o755); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(set)
	if err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(home, "t3.sqlite")
	sql := "CREATE TABLE projection_projects(workspace_root TEXT, favicon_path TEXT, deleted_at TEXT);" +
		"INSERT INTO projection_projects VALUES('" + real + "', 'icons/mine.png', NULL);"
	if out, err := exec.Command("/usr/bin/sqlite3", db, sql).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}

	f := &topicFeed{source: topicFile{Topics: []record{
		{"id": "a", "repo": "o/set"},
		{"id": "b", "repo": "github.com/o/plain"},
		{"id": "c", "repo": "o/bare"},
		{"id": "d", "repo": "o/absent"},
		{"id": "e"},
	}}}
	f.repoIcons.t3DB = db
	f.lookForRepoIcons(context.Background())
	icons := f.repoIcons.icons
	if len(icons) != 2 || f.revision != 1 {
		t.Fatalf("icons %d, revision %d", len(icons), f.revision)
	}
	centre := func(repo string) string {
		pixels := icons[repo].(record)["pixels"].(string)
		if len(pixels) != repoIconSize*repoIconSize*8 {
			t.Fatalf("%s: %d digits", repo, len(pixels))
		}
		if pixels[:8][6:] != "00" {
			t.Fatalf("%s: the corner is not clear", repo)
		}
		at := (repoIconSize/2*repoIconSize + repoIconSize/2) * 8
		return pixels[at : at+8]
	}
	if got := centre("o/set"); got != "ff0000ff" {
		t.Fatalf("T3's setting was not used: %s", got)
	}
	if got := centre("github.com/o/plain"); got != "0000ffff" {
		t.Fatalf("plain repo: %s", got)
	}

	// Nothing changed: nothing is projected again.
	f.repoIcons.looked = time.Time{}
	f.lookForRepoIcons(context.Background())
	if f.revision != 1 {
		t.Fatalf("unchanged icons moved the revision to %d", f.revision)
	}
	// A changed file is drawn again, under a new v.
	before := f.repoIcons.icons["github.com/o/plain"].(record)["v"]
	path := filepath.Join(plain, "public", "favicon.png")
	writeIcon(t, path, color.NRGBA{255, 255, 0, 255})
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	f.repoIcons.looked = time.Time{}
	f.lookForRepoIcons(context.Background())
	if f.revision != 2 || f.repoIcons.icons["github.com/o/plain"].(record)["v"] == before {
		t.Fatalf("a changed icon was kept, revision %d", f.revision)
	}
	// T3 unreadable: the logo it named stands.
	if err := os.WriteFile(db, []byte("not a database, at all, not even nearly one"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.repoIcons.looked = time.Time{}
	f.lookForRepoIcons(context.Background())
	if got := f.repoIcons.icons["o/set"].(record)["pixels"].(string); f.revision != 2 || len(got) == 0 {
		t.Fatalf("an unreadable T3 database changed the icons, revision %d", f.revision)
	}
}

// A repo's own names must stay inside it.
func TestRepoIconStaysInRepo(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo, outside := filepath.Join(root, "repo"), filepath.Join(root, "secret.png")
	writeIcon(t, outside, color.NRGBA{1, 2, 3, 255})
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "t3.json"), []byte(`{"iconPath":"../secret.png"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, "favicon.png")); err != nil {
		t.Fatal(err)
	}
	if got := repoIconFile(repo, ""); got != "" {
		t.Fatalf("took %s", got)
	}
}

// The places an app keeps its icon, a ~/ repo, a plain icon.png, and a repo
// that is a T3 project kept somewhere else.
func TestRepoIconsOfAppsAndProjects(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	red, green := color.NRGBA{255, 0, 0, 255}, color.NRGBA{0, 255, 0, 255}
	work := filepath.Join(home, "work", "github.com", "o")
	writeIcon(t, filepath.Join(work, "ios", "ios", "App", "AppIcon.appiconset", "icon-1024.png"), red)
	writeIcon(t, filepath.Join(work, "ios", "public", "favicon.png"), green)
	writeIcon(t, filepath.Join(work, "droid", "android", "app", "src", "main", "res", "mipmap-xxxhdpi", "ic_launcher.png"), red)
	writeIcon(t, filepath.Join(work, "plain", "icon.png"), red)
	writeIcon(t, filepath.Join(home, "tilde", "logo.png"), red)
	// Two sets say nothing about the repo.
	writeIcon(t, filepath.Join(work, "samples", "a", "AppIcon.appiconset", "i.png"), green)
	writeIcon(t, filepath.Join(work, "samples", "b", "AppIcon.appiconset", "i.png"), green)
	// A T3 project elsewhere, named by its remote.
	elsewhere := filepath.Join(home, "elsewhere")
	writeIcon(t, filepath.Join(elsewhere, "favicon.png"), red)
	for _, args := range [][]string{{"init", "-q", elsewhere}, {"-C", elsewhere, "remote", "add", "origin", "git@github.com:o/moved.git"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	real, err := filepath.EvalSymlinks(elsewhere)
	if err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(home, "t3.sqlite")
	sql := "CREATE TABLE projection_projects(workspace_root TEXT, favicon_path TEXT, deleted_at TEXT);" +
		"INSERT INTO projection_projects VALUES('" + real + "', NULL, NULL);"
	if out, err := exec.Command("/usr/bin/sqlite3", db, sql).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	f := &topicFeed{source: topicFile{Topics: []record{
		{"id": "a", "repo": "o/ios"}, {"id": "b", "repo": "o/droid"}, {"id": "c", "repo": "o/plain"},
		{"id": "d", "repo": "~/tilde"}, {"id": "e", "repo": "o/samples"}, {"id": "f", "repo": "github.com/o/moved"},
	}}}
	f.repoIcons.t3DB = db
	f.lookForRepoIcons(context.Background())
	for _, repo := range []string{"o/ios", "o/droid", "o/plain", "~/tilde", "github.com/o/moved"} {
		icon, _ := f.repoIcons.icons[repo].(record)
		if icon == nil {
			t.Errorf("%s: no logo", repo)
			continue
		}
		at := (repoIconSize/2*repoIconSize + repoIconSize/2) * 8
		if got := icon["pixels"].(string)[at : at+8]; got != "ff0000ff" {
			t.Errorf("%s: %s", repo, got)
		}
	}
	if f.repoIcons.icons["o/samples"] != nil {
		t.Error("a repo of samples was given one of their icons")
	}
}

func TestRemoteKey(t *testing.T) {
	for remote, want := range map[string]string{
		"git@github.com:o/r.git": "github.com/o/r", "https://GitHub.com/o/r": "github.com/o/r",
		"ssh://git@github.com:22/o/r.git": "github.com/o/r", "/srv/git/r": "", "https://h/a/b/c": "",
	} {
		if got := remoteKey(remote); got != want {
			t.Errorf("%s: %q", remote, got)
		}
	}
}
