// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// allowReplyImageRoots makes these the only folders a picture is read from.
func allowReplyImageRoots(t *testing.T, roots ...string) {
	t.Helper()
	was := replyImageRoots
	replyImageRoots = func() []string { return roots }
	t.Cleanup(func() { replyImageRoots = was })
}

func TestReplyImageSrcs(t *testing.T) {
	text := "Look:\n\n![Level free-1](/a/free-1.png)\n\n![Four balls, 3× brightness](</a/b c.png> \"t\")\n" +
		"```\n![not this](/x.png)\n```\n![again](/a/free-1.png) and ![web](https://example.com/p.png) [link](/not.png)"
	got := replyImageSrcs(text)
	want := []string{"/a/free-1.png", "/a/b c.png", "https://example.com/p.png"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func writePNG(t *testing.T, path string, w, h int, alpha uint8) {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.NRGBA{uint8(x), uint8(y), 90, alpha})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRenderReplyImage(t *testing.T) {
	dir := t.TempDir()
	allowReplyImageRoots(t, dir)
	wide := filepath.Join(dir, "wide.png")
	writePNG(t, wide, 3000, 900, 255)
	r := renderReplyImage(wide, nil)
	if r.Problem != "" || r.Width != replyImageSmall || r.Height != 384 || r.FullWidth != replyImageFull || r.Full == "" {
		t.Fatalf("wide: %+v", r.Problem)
	}
	data, _ := base64.StdEncoding.DecodeString(r.Data)
	if !bytes.HasPrefix(data, []byte{0xFF, 0xD8}) {
		t.Fatal("an opaque picture is a JPEG")
	}
	clear := filepath.Join(dir, "clear.png")
	writePNG(t, clear, 200, 100, 128)
	r = renderReplyImage("file://"+clear, nil)
	data, _ = base64.StdEncoding.DecodeString(r.Data)
	if r.Problem != "" || r.Full != "" || r.Width != 200 || !bytes.HasPrefix(data, []byte("\x89PNG")) {
		t.Fatalf("clear: %+v", r.Problem)
	}
	text := filepath.Join(dir, "secret.txt")
	os.WriteFile(text, []byte("password=hunter2"), 0o600)
	for src, problem := range map[string]string{
		text:                         "not an image",
		filepath.Join(dir, "no.png"): "no such file",
		"relative.png":               "not a file this Mac can find",
		dir:                          "not a file",
	} {
		if r := renderReplyImage(src, nil); r.Problem != problem || r.Data != "" {
			t.Errorf("%s: %q, want %q", src, r.Problem, problem)
		}
	}
	web := func(ctx context.Context, src string) ([]byte, error) { return os.ReadFile(clear) }
	if r := renderReplyImage("https://example.com/p.png", web); r.Problem != "" || r.Width != 200 {
		t.Errorf("web: %q", r.Problem)
	}
	if r := renderReplyImage("https://example.com/p.png", func(context.Context, string) ([]byte, error) { return []byte("<html>"), nil }); r.Problem != "not an image" {
		t.Errorf("web page: %q", r.Problem)
	}
}

// The two pictures of the owner's reply of 2026-12-22, when this Mac has them.
func TestRenderReplyImageOwnerCase(t *testing.T) {
	for _, name := range []string{"free-1.png", "multiball-4-x3.png"} {
		dir := filepath.Join(os.Getenv("HOME"), "work/research/2026-12-20-rhrc-vs-gameb2-lighting")
		allowReplyImageRoots(t, dir)
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); err != nil {
			t.Skip("not on this Mac")
		}
		r := renderReplyImage(p, nil)
		if r.Problem != "" {
			t.Fatalf("%s: %s", name, r.Problem)
		}
		t.Logf("%s: %dx%d %d b64 bytes; full %dx%d %d", name, r.Width, r.Height, len(r.Data), r.FullWidth, r.FullHeight, len(r.Full))
		if !strings.HasPrefix(r.Data, "/9j/") {
			t.Errorf("%s: not a JPEG", name)
		}
	}
}

// A reply can name any file on this Mac; only those in the folders agents
// put pictures in are read, whatever the name says.
func TestReplyImageRefusesFilesOutsideTheRoots(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	allowReplyImageRoots(t, root)
	inside := filepath.Join(root, "ok.png")
	writePNG(t, inside, 40, 30, 255)
	outside := filepath.Join(other, "scan.png")
	writePNG(t, outside, 40, 30, 255)
	if err := os.Symlink(outside, filepath.Join(root, "link.png")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(root, "dir")); err != nil {
		t.Fatal(err)
	}
	const refused = "outside the folders a reply's pictures are shown from"
	for src, problem := range map[string]string{
		inside:                                 "",
		"file://" + inside:                     "",
		outside:                                refused,
		"file://" + outside:                    refused,
		filepath.Join(root, "link.png"):        refused, // a link out of the folder
		filepath.Join(root, "dir", "scan.png"): refused, // a folder link out
		filepath.Join(root, "..", filepath.Base(other), "scan.png"): refused,
		root + "/../" + filepath.Base(other) + "/scan.png":          refused,
	} {
		r := renderReplyImage(src, nil)
		if r.Problem != problem {
			t.Errorf("%s: %q, want %q", src, r.Problem, problem)
		}
		if problem != "" && (r.Data != "" || r.Hash != "") {
			t.Errorf("%s: no bytes of it may be kept", src)
		}
		if p := replyImagePath(src); (problem == "") != (p != "") {
			t.Errorf("%s: replyImagePath = %q", src, p)
		}
	}
	// The stamp of a refused file is empty: nothing of it is looked at again.
	if got := replyImageStamp(outside); got != "" {
		t.Errorf("stamp of a refused file: %q", got)
	}
	home, _ := os.UserHomeDir()
	allowReplyImageRoots(t, root)
	if p := replyImagePath("~/.ssh/id_ed25519"); p != "" || home == "" {
		t.Errorf("~/.ssh: %q", p)
	}
}

// The scratchpad root names any claude-* folder, but a link posing as one is
// not a root.
func TestReplyImageRootWildcard(t *testing.T) {
	base := t.TempDir()
	good := filepath.Join(base, "claude-501", "proj", "scratchpad")
	if err := os.MkdirAll(good, 0o700); err != nil {
		t.Fatal(err)
	}
	secret := t.TempDir()
	writePNG(t, filepath.Join(secret, "s.png"), 20, 20, 255)
	if err := os.Symlink(secret, filepath.Join(base, "claude-evil")); err != nil {
		t.Fatal(err)
	}
	writePNG(t, filepath.Join(good, "g.png"), 20, 20, 255)
	allowReplyImageRoots(t, filepath.Join(base, "claude-*"))
	if replyImagePath(filepath.Join(good, "g.png")) == "" {
		t.Error("a scratchpad picture is shown")
	}
	if p := replyImagePath(filepath.Join(base, "claude-evil", "s.png")); p != "" {
		t.Errorf("a link posing as a claude-* folder is a root: %q", p)
	}
}

func TestReplyImageRootsAreTheKnownOnes(t *testing.T) {
	home, _ := os.UserHomeDir()
	got := strings.Join(replyImageRoots(), "\n")
	for _, want := range []string{"/private/tmp/claude-*", filepath.Join(home, ".t3/userdata/attachments"), filepath.Join(home, ".local/share/owner-pages")} {
		if !strings.Contains(got, want) {
			t.Errorf("roots %q lack %q", got, want)
		}
	}
}

func TestReplyImageBlockedAddresses(t *testing.T) {
	for a, blocked := range map[string]bool{
		"127.0.0.1": true, "127.5.5.5": true, "::1": true, "0.0.0.0": true, "::": true,
		"10.0.0.1": true, "172.16.0.1": true, "172.31.255.255": true, "192.168.1.1": true,
		"169.254.169.254": true, "fe80::1": true,
		"100.64.0.1": true, "100.100.100.100": true, "100.127.255.255": true,
		"fd00::1": true, "fd7a:115c:a1e0::1": true, "fc00::1": true,
		"::ffff:127.0.0.1": true, "::ffff:10.1.2.3": true, "::ffff:100.64.1.1": true,
		"64:ff9b::7f00:1": true, "2002:7f00:1::1": true, // NAT64 and 6to4 carrying 127.0.0.1
		"224.0.0.1": true, "255.255.255.255": true, "240.0.0.1": true, "198.18.0.1": true,
		// A zone is no part of where an address is; a prefix never contains a zoned address.
		"64:ff9b::7f00:1%en0": true, "fe80::1%en0": true, "::1%lo0": true, "2002:7f00:1::1%en0": true,
		"fd7a:115c:a1e0::1%en0": true, "2606:4700:4700::1111%en0": false,
		// IPv4-compatible, site-local, discard, Teredo and documentation forms.
		"::127.0.0.1": true, "::7f00:1": true, "::10.0.0.1": true, "::8.8.8.8": true, "::a00:1%en0": true,
		"fec0::1": true, "feff::1": true, "100::1": true, "2001:0:4136:e378:8000:63bf:3fff:fdd2": true, "2001:db8::1": true,
		"8.8.8.8": false, "1.1.1.1": false, "100.63.255.255": false, "100.128.0.1": false,
		"172.32.0.1": false, "2606:4700:4700::1111": false, "::ffff:8.8.8.8": false,
	} {
		if got := replyImageBlocked(netip.MustParseAddr(a)); got != blocked {
			t.Errorf("%s: blocked = %v, want %v", a, got, blocked)
		}
	}
}

func TestFetchReplyImageRefusesThisMacAndItsNetworks(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer srv.Close()
	port := strings.TrimPrefix(srv.URL, "http://127.0.0.1")
	for _, src := range []string{
		srv.URL + "/p.png",
		"http://localhost" + port + "/p.png", // a name that resolves to loopback, judged as it is dialled
		"http://[::1]" + port + "/p.png",
		"http://100.100.100.100/p.png",
		"http://192.168.1.1/p.png",
		"http://169.254.169.254/latest/meta-data/",
	} {
		_, err := fetchReplyImage(context.Background(), src)
		if !errors.Is(err, errBlockedImageHost) {
			t.Errorf("%s: %v, want refused", src, err)
		}
	}
	if hits.Load() != 0 {
		t.Errorf("the local server was reached %d times", hits.Load())
	}
	// And the reply shows why, in words.
	r := renderReplyImage(srv.URL+"/p.png", fetchReplyImage)
	if !strings.Contains(r.Problem, "could not be fetched") || r.Data != "" {
		t.Errorf("render: %q", r.Problem)
	}
}

func TestFetchReplyImageFollowsNoRedirect(t *testing.T) {
	var target atomic.Int32
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { target.Add(1) }))
	defer dest.Close()
	hop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, dest.URL+"/p.png", http.StatusFound)
	}))
	defer hop.Close()
	// Loopback allowed here, so only the redirect rule is tried.
	client := newReplyImageClient(func(netip.Addr) bool { return false })
	_, err := fetchReplyImageWith(context.Background(), client, hop.URL+"/a.png", replyImageWebMaxBytes)
	if err == nil || !strings.Contains(err.Error(), "elsewhere") {
		t.Fatalf("a redirect: %v", err)
	}
	if target.Load() != 0 {
		t.Fatal("the redirect was followed")
	}
}

func TestFetchReplyImageCapsTheSize(t *testing.T) {
	var png bytes.Buffer
	png.Write(bytes.Repeat([]byte{1}, 5000))
	chunked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush() // no Content-Length
		w.Write(png.Bytes())
	}))
	defer chunked.Close()
	sized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(png.Bytes()) }))
	defer sized.Close()
	client := newReplyImageClient(func(netip.Addr) bool { return false })
	for _, u := range []string{chunked.URL, sized.URL} {
		if _, err := fetchReplyImageWith(context.Background(), client, u, 4096); err == nil || err.Error() != "too large" {
			t.Errorf("%s: %v", u, err)
		}
		if got, err := fetchReplyImageWith(context.Background(), client, u, 5000); err != nil || len(got) != 5000 {
			t.Errorf("%s at the limit: %d, %v", u, len(got), err)
		}
	}
	if replyImageWebMaxBytes >= replyImageMaxBytes {
		t.Error("a picture from the web is held to less than a file on this Mac")
	}
}

// A fetch's error is the owner's to read and goes to every pad and the log;
// net/http quotes the whole address in it, query and all, which can be a token.
func TestAReplyImageProblemNeverQuotesTheAddress(t *testing.T) {
	const secret = "tok3n-0f-the-owner"
	for _, src := range []string{
		"http://127.0.0.1:1/p.png?sig=" + secret, // refused as a local address
		"http://[::1]:1/p.png?sig=" + secret,
		"https://" + "nowhere.invalid/p.png?sig=" + secret, // does not resolve
		"http://exa mple.com/p.png?sig=" + secret,          // does not parse
	} {
		r := renderReplyImage(src, fetchReplyImage)
		if r.Problem == "" {
			t.Errorf("%s: no problem said", src)
		}
		if strings.Contains(r.Problem, secret) || strings.Contains(r.Problem, "/p.png") {
			t.Errorf("%s: the problem quotes the address: %q", logSafeSrc(src), r.Problem)
		}
	}
	// A fetch of another make that quotes it is redacted too.
	src := "https://example.com/p.png?sig=" + secret
	r := renderReplyImage(src, func(context.Context, string) ([]byte, error) {
		return nil, errors.New(`Get "` + src + `": boom`)
	})
	if strings.Contains(r.Problem, secret) {
		t.Errorf("a fetch's own words were kept: %q", r.Problem)
	}
}

// The file checked is the file read: a name swapped for a link to a file
// outside the roots after the check is not followed.
func TestAReplyImageSwappedForALinkAfterTheCheckIsNotRead(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	allowReplyImageRoots(t, root)
	dir := filepath.Join(root, "pics")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	pic := filepath.Join(dir, "ok.png")
	writePNG(t, pic, 40, 30, 255)
	secret := filepath.Join(other, "ok.png")
	writePNG(t, secret, 10, 10, 255)
	replyImageChecked = func() {
		// The folder is replaced by a link out of the root.
		_ = os.RemoveAll(dir)
		if err := os.Symlink(other, dir); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { replyImageChecked = nil })
	r := renderReplyImage(pic, nil)
	if r.Problem == "" || r.Data != "" || r.Hash != "" {
		t.Errorf("a file reached through a swapped link was read: %+v", r.Problem)
	}
	// Without the swap the file is read, and it is the one in the root.
	replyImageChecked = nil
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writePNG(t, pic, 40, 30, 255)
	if r := renderReplyImage(pic, nil); r.Problem != "" || r.Width != 40 {
		t.Errorf("an ordinary file: %q %dx%d", r.Problem, r.Width, r.Height)
	}
}

// A named pipe in an allowed folder is not a picture. Opening one for reading
// waits for a writer, so it must be refused without being waited for (it held
// one of the two render slots for good). The timeout makes a hang a failure.
func TestAReplyImageThatIsANamedPipeIsRefusedWithoutWaiting(t *testing.T) {
	root := t.TempDir()
	allowReplyImageRoots(t, root)
	pipe := filepath.Join(root, "pipe.png")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Skip("no named pipes here:", err)
	}
	done := make(chan replyImage, 1)
	go func() { done <- renderReplyImage(pipe, nil) }()
	select {
	case r := <-done:
		if r.Problem == "" || r.Data != "" {
			t.Errorf("a named pipe was read as a picture: %+v", r)
		}
	case <-time.After(5 * time.Second):
		// Let the stuck open go, so the goroutine does not outlive the test.
		if w, err := os.OpenFile(pipe, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			w.Close()
		}
		t.Fatal("rendering a named pipe waited for a writer")
	}
}
