// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io/fs"
	"log"
	"maps"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// A topic's logo is its repo's (the owner, 2026-12-24: a topic with a product
// logo, such as Game A's, shows it). The repo is a folder, a ~/ path or
// "github.com/org/name", which may also be a T3 project kept somewhere else.
// The icon, first found wins: the one T3 Code's settings name for the project,
// the repo's t3.json, its one iOS AppIcon set, its Android icon, then the usual
// file names. It travels to the pads
// in topic_source.icons, keyed by the repo as the topic names it, as a small
// circle of pixels the pad draws on the chip's corner (topics.luau). A topic
// with no repo, or a repo with no icon, looks as before.
const (
	repoIconSize = 48
	// How often the icons are looked at again: T3's setting or the file may
	// have changed. A repo not yet looked at is looked at straight away.
	repoIconEvery = 30 * time.Second
	// A source picture larger than this is not an icon.
	repoIconMaxSource = 4 << 20
	// Each converter run.
	repoIconTimeout = 30 * time.Second
)

// repoIconCandidates are T3 Code's own (ProjectFaviconResolver.ts), in its
// order.
var repoIconCandidates = []string{
	"favicon.svg", "favicon.ico", "favicon.png",
	"public/favicon.svg", "public/favicon.ico", "public/favicon.png",
	"app/favicon.ico", "app/favicon.png", "app/icon.svg", "app/icon.png", "app/icon.ico",
	"src/favicon.ico", "src/favicon.svg", "src/app/favicon.ico", "src/app/icon.svg", "src/app/icon.png",
	"assets/icon.svg", "assets/icon.png", "assets/logo.svg", "assets/logo.png",
	".idea/icon.svg", "Resources/AppIcon.icns", "AppIcon.icns",
	"icon.png", "icon.svg", "logo.png", "logo.svg", "web/favicon.png",
}

// Folders an app icon is never looked for in: builds and dependencies.
var repoIconSkipDirs = map[string]bool{
	"node_modules": true, "build": true, "builds": true, "Pods": true, "vendor": true,
	"Library": true, "DerivedData": true, "dist": true, "out": true, "Temp": true,
}

// repoIconSource is what one repo's picture was drawn from, so that it is
// drawn again only when that changes.
type repoIconSource struct {
	path  string
	at    time.Time
	size  int64
	value record
}

// repoIconBook belongs to the topic watcher's goroutine, but for icons, which
// feed.mu guards and which is replaced whole, never changed.
type repoIconBook struct {
	// t3DB is T3 Code's state database; "" is the usual place.
	t3DB  string
	icons record
	seen  map[string]repoIconSource
	// origins are T3 projects' folders by the repo their git remote names,
	// asked once each.
	origins map[string]string
	looked  time.Time
	failed  fault
}

// lookForRepoIcons brings the logos up to date with the repos the topics name.
func (f *topicFeed) lookForRepoIcons(ctx context.Context) {
	f.mu.Lock()
	repos := map[string]bool{}
	for _, t := range f.source.Topics {
		if repo, _ := t["repo"].(string); repo != "" {
			repos[repo] = true
		}
	}
	f.mu.Unlock()
	book := &f.repoIcons
	due := time.Since(book.looked) >= repoIconEvery
	for repo := range repos {
		if _, ok := book.seen[repo]; !ok {
			due = true
		}
	}
	if !due {
		return
	}
	book.looked = time.Now()

	set, setErr := t3Favicons(ctx, book.t3DB)
	var problems []string
	if setErr != nil {
		problems = append(problems, "T3's project icons: "+setErr.Error())
	}
	seen := map[string]repoIconSource{}
	icons := record{}
	for repo := range repos {
		had := book.seen[repo]
		got := repoIconSource{}
		if dir, ok := book.repoDir(ctx, repo, set); ok {
			path := repoIconFile(dir, set[dir])
			// Without T3's settings, a logo already found by one stands.
			if setErr != nil && had.path != "" {
				path = had.path
			}
			if info, err := os.Stat(path); path != "" && err == nil {
				got = repoIconSource{path: path, at: info.ModTime(), size: info.Size()}
				if had.path == got.path && had.at.Equal(got.at) && had.size == got.size {
					got.value = had.value
				} else if value, err := drawRepoIcon(ctx, path); err != nil {
					problems = append(problems, fmt.Sprintf("%s: %v", path, err))
				} else {
					got.value = value
				}
			}
		}
		if got.path == "" && setErr != nil && had.value != nil {
			got = had
		}
		seen[repo] = got
		if got.value != nil {
			icons[repo] = got.value
		}
	}
	book.seen = seen
	if len(problems) > 0 {
		faultOnce(&book.failed, "repo icons: %s", strings.Join(problems, "; "))
	} else {
		faultCleared(&book.failed, "repo icons: all read again")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !maps.EqualFunc(book.icons, icons, func(a, b any) bool { return a.(record)["v"] == b.(record)["v"] }) {
		book.icons = icons
		f.revision++
		log.Printf("repo icons: %d of %d topic repos have a logo", len(icons), len(repos))
	}
}

// repoDir is the folder on this Mac the topic's repo names: a ~/ path, one
// terminalWorkDir takes, or else the T3 project whose git remote is that repo.
func (b *repoIconBook) repoDir(ctx context.Context, repo string, projects map[string]string) (string, bool) {
	name := strings.TrimRight(repo, "/")
	if rest, ok := strings.CutPrefix(name, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", false
		}
		name = filepath.Join(home, rest)
	}
	dir, err := terminalWorkDir(name)
	if err == nil {
		return dir, dir != ""
	}
	key, absolute, problem := terminalRepoPath(name)
	if absolute || problem != "" || key == "" {
		return "", false
	}
	for _, root := range slices.Sorted(maps.Keys(projects)) {
		origin, asked := b.origins[root]
		if !asked {
			origin = gitOriginKey(ctx, root)
			if b.origins == nil {
				b.origins = map[string]string{}
			}
			b.origins[root] = origin
		}
		if strings.EqualFold(origin, key) {
			return root, true
		}
	}
	return "", false
}

// gitOriginKey is a checkout's origin as "host/org/name", or "".
func gitOriginKey(ctx context.Context, dir string) string {
	ctx, cancel := context.WithTimeout(ctx, repoIconTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "remote", "get-url", "origin").Output()
	if err != nil {
		return ""
	}
	return remoteKey(strings.TrimSpace(string(out)))
}

// remoteKey is "host/org/name" from a remote's address, in either of git's
// forms (scheme://[user@]host/path or [user@]host:path), or "".
func remoteKey(remote string) string {
	var host, path string
	if u, err := url.Parse(remote); err == nil && u.Host != "" {
		host, path = u.Hostname(), u.Path
	} else if at, rest, ok := strings.Cut(remote, ":"); ok && !strings.Contains(at, "/") {
		host, path = at[strings.LastIndex(at, "@")+1:], rest
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if host == "" || strings.Count(path, "/") != 1 {
		return ""
	}
	return strings.ToLower(host) + "/" + path
}

// t3Favicons is T3 Code's projects, by folder with its links followed, and the
// icon file its settings name for each ("" for none). No T3 database is no
// projects.
func t3Favicons(ctx context.Context, db string) (map[string]string, error) {
	if db == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		db = filepath.Join(home, ".t3", "userdata", "statev2.sqlite")
	}
	if _, err := os.Stat(db); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, repoIconTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/sqlite3", "-readonly", "-json", "-cmd", ".timeout 2000", db,
		"SELECT workspace_root, COALESCE(favicon_path, '') AS favicon_path FROM projection_projects WHERE deleted_at IS NULL").Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return nil, errors.New(strings.TrimSpace(string(exit.Stderr)))
		}
		return nil, err
	}
	var rows []struct {
		Root string `json:"workspace_root"`
		Path string `json:"favicon_path"`
	}
	if len(bytes.TrimSpace(out)) > 0 {
		if err := json.Unmarshal(out, &rows); err != nil {
			return nil, err
		}
	}
	set := map[string]string{}
	for _, r := range rows {
		if root, err := filepath.EvalSymlinks(r.Root); err == nil {
			set[root] = r.Path
		}
	}
	return set, nil
}

// repoIconFile is the repo's icon file, or "". set is what T3's settings name,
// which may be anywhere; what the repo itself names stays inside it.
func repoIconFile(dir, set string) string {
	file := func(path string) bool {
		info, err := os.Stat(path)
		return err == nil && info.Mode().IsRegular() && info.Size() <= repoIconMaxSource
	}
	if set != "" {
		if !filepath.IsAbs(set) {
			set = filepath.Join(dir, set)
		}
		if file(set) {
			return set
		}
	}
	var names []string
	var project struct {
		IconPath string `json:"iconPath"`
	}
	if b, err := os.ReadFile(filepath.Join(dir, "t3.json")); err == nil && json.Unmarshal(b, &project) == nil && project.IconPath != "" {
		names = []string{project.IconPath}
	}
	inside := func(name string) string {
		path, err := filepath.EvalSymlinks(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil || !strings.HasPrefix(path, dir+string(filepath.Separator)) || !file(path) {
			return ""
		}
		return path
	}
	// The repo's own setting, then its app's icons, then the usual names.
	names = append(names, repoIconAppFiles(dir)...)
	for _, name := range append(names, repoIconCandidates...) {
		if path := inside(name); path != "" {
			return path
		}
	}
	return ""
}

// repoIconAppFiles is the icons of the repo's apps, under dir: the largest
// light picture of its one iOS AppIcon set within three folders of the top
// (several, a repo of sample apps, say nothing about the repo), then the Play
// listing's icon, then the launcher icon of the largest density.
func repoIconAppFiles(dir string) []string {
	var sets []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || p == dir {
			return nil
		}
		name := d.Name()
		rel, err := filepath.Rel(dir, p)
		switch {
		case err != nil || repoIconSkipDirs[name] || strings.HasPrefix(name, "."):
			return filepath.SkipDir
		case strings.HasSuffix(name, ".appiconset") && strings.HasPrefix(name, "AppIcon"):
			sets = append(sets, rel)
			return filepath.SkipDir
		case strings.Count(rel, string(filepath.Separator)) >= 3:
			return filepath.SkipDir
		}
		return nil
	})
	var out []string
	if len(sets) == 1 {
		if name := largestPicture(filepath.Join(dir, sets[0])); name != "" {
			out = append(out, filepath.Join(sets[0], name))
		}
	}
	for _, at := range []string{"", "android/"} {
		out = append(out, at+"fastlane/metadata/android/en-US/images/icon.png")
	}
	for _, density := range []string{"xxxhdpi", "xxhdpi", "xhdpi", "hdpi", "mdpi"} {
		for _, name := range []string{"ic_launcher.png", "ic_launcher.webp", "ic_launcher_round.png", "ic_launcher_round.webp"} {
			out = append(out, "android/app/src/main/res/mipmap-"+density+"/"+name)
		}
	}
	return out
}

// largestPicture is the name of the PNG in dir with the most pixels, not a
// dark or tinted variant, or "".
func largestPicture(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	best, bestArea := "", 0
	for _, e := range entries {
		low := strings.ToLower(e.Name())
		if !strings.HasSuffix(low, ".png") || strings.Contains(low, "dark") || strings.Contains(low, "tinted") {
			continue
		}
		f, err := os.Open(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		cfg, _, err := image.DecodeConfig(f)
		_ = f.Close()
		if err == nil && cfg.Width*cfg.Height > bestArea {
			best, bestArea = e.Name(), cfg.Width*cfg.Height
		}
	}
	return best
}

// drawRepoIcon is the picture as the pads draw it: {size, pixels, v}, pixels
// being size×size "RRGGBBAA" hex, clear outside the circle.
func drawRepoIcon(ctx context.Context, path string) (record, error) {
	ctx, cancel := context.WithTimeout(ctx, repoIconTimeout)
	defer cancel()
	src, err := loadRepoIcon(ctx, path)
	if err != nil {
		return nil, err
	}
	return repoIconRecord(src)
}

// loadRepoIcon reads any of the kinds T3 takes. SVG is drawn by rsvg-convert;
// the Mac's sips reads ico and icns.
func loadRepoIcon(ctx context.Context, path string) (image.Image, error) {
	var data []byte
	var err error
	switch strings.ToLower(filepath.Ext(path)) {
	case ".svg":
		tool, lookErr := exec.LookPath("rsvg-convert")
		if lookErr != nil {
			tool = "/opt/homebrew/bin/rsvg-convert"
		}
		side := strconv.Itoa(repoIconSize * 4)
		data, err = exec.CommandContext(ctx, tool, "-w", side, "-h", side, "--keep-aspect-ratio", "-f", "png", path).Output()
	case ".ico", ".icns":
		var tmp string
		if tmp, err = os.MkdirTemp("", "repoicon"); err != nil {
			return nil, err
		}
		defer os.RemoveAll(tmp)
		out := filepath.Join(tmp, "icon.png")
		if err = exec.CommandContext(ctx, "/usr/bin/sips", "-s", "format", "png", path, "--out", out).Run(); err == nil {
			data, err = os.ReadFile(out)
		}
	default:
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, err
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 4096 || cfg.Height > 4096 {
		return nil, fmt.Errorf("a %d×%d picture is not an icon", cfg.Width, cfg.Height)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	return img, err
}

func repoIconRecord(src image.Image) (record, error) {
	const size = repoIconSize
	b := src.Bounds()
	// A square tile (an app icon) fills the circle. A free shape, clear at
	// its corners, is drawn a little smaller so the circle does not cut it.
	fill := 1.0
	clearAt := func(x, y int) bool { _, _, _, a := src.At(x, y).RGBA(); return a < 0x8000 }
	if clearAt(b.Min.X, b.Min.Y) && clearAt(b.Max.X-1, b.Min.Y) && clearAt(b.Min.X, b.Max.Y-1) && clearAt(b.Max.X-1, b.Max.Y-1) {
		fill = 0.86
	}
	scale := fill * size / float64(max(b.Dx(), b.Dy()))
	w, h := max(1, int(math.Round(float64(b.Dx())*scale))), max(1, int(math.Round(float64(b.Dy())*scale)))
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	x, y := (size-w)/2, (size-h)/2
	xdraw.CatmullRom.Scale(dst, image.Rect(x, y, x+w, y+h), src, b, xdraw.Over, nil)
	seen := false
	for py := range size {
		for px := range size {
			d := math.Hypot(float64(px)+0.5-size/2, float64(py)+0.5-size/2)
			i := dst.PixOffset(px, py) + 3
			dst.Pix[i] = uint8(math.Round(float64(dst.Pix[i]) * min(1, max(0, size/2+0.5-d))))
			seen = seen || dst.Pix[i] > 0
		}
	}
	if !seen {
		return nil, errors.New("the picture is blank")
	}
	sum := sha256.Sum256(dst.Pix)
	return record{"size": size, "pixels": hex.EncodeToString(dst.Pix), "v": hex.EncodeToString(sum[:6])}, nil
}
