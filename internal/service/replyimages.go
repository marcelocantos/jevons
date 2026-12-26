// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"log"
	"maps"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
	xdraw "golang.org/x/image/draw"
)

// Images in an agent's reply (docs/sqlpipe-model.md, `reply_image`). The
// owner, 2026-12-22, on the Fold: "There are a couple of extremely helpful
// images appearing in T3 Code. Why don't I see them here?" A reply names a
// picture as Markdown, `![alt](src)`, with src a file on this Mac, a T3
// attachment or a web address. T3 Code draws it; the pads had nothing to
// draw it from. The service reads each picture the newest messages name,
// makes it small enough for a pad's screen, and writes it into every chat
// database whose thread names it, where the pad draws it in its place.
//
// A topic card's words name pictures too (summary, ask, detail and its
// questions'), and they are read and judged the same way.
//
// Only what a reply or a card names is read, and only images: a file that is not one
// becomes a problem on its row, never its bytes. Nothing is kept on disk.

const (
	// replyImagesMost is the most pictures a chat database holds at once,
	// newest first; an older one's row says it is not drawn.
	replyImagesMost = 16
	// The long edge of what is drawn in the reply, and of the close look.
	replyImageSmall = 1280
	replyImageFull  = 2560
	// The most bytes read of one picture from a file.
	replyImageMaxBytes = 32 << 20
	// The most bytes read of one picture from the web: a reply's picture is
	// drawn at a pad's size, so it needs far less than a file on this Mac.
	replyImageWebMaxBytes = 8 << 20
	replyImageFetchFor    = 20 * time.Second
	// replyImageQuality is the JPEG quality of an opaque picture.
	replyImageQuality = 85
	// Pictures made at once.
	replyImageRenders = 2
	// A picture no reply has named for this long is forgotten.
	replyImageForget = time.Hour
)

// replyImageRef is `![alt](src)`, `![alt](<src> "title")`. It finds exactly
// what the pad draws as a picture (replyimages.luau, find): anything the pad
// takes for one and this does not would have no row, and would be waited for.
var replyImageRef = regexp.MustCompile(`!\[[^\]\n]*\]\((?:\s*<([^>\n]*)>[^)]*|([^)]*))\)`)

// replyImageSrcs is every image src a text names, in order, once each, as
// written (the pad finds a row by the same string: markdown.luau). Fenced
// code is passed over.
func replyImageSrcs(text string) []string {
	if !strings.Contains(text, "![") {
		return nil
	}
	var kept []string
	fenced := false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
			continue
		}
		if !fenced {
			kept = append(kept, line)
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, m := range replyImageRef.FindAllStringSubmatch(strings.Join(kept, "\n"), -1) {
		src := strings.TrimSpace(m[1])
		if f := strings.Fields(m[2]); m[1] == "" && len(f) > 0 {
			src = f[0]
		}
		if src != "" && !seen[src] {
			seen[src] = true
			out = append(out, src)
		}
	}
	return out
}

// replyImage is one row of `reply_image`, less its src.
type replyImage struct {
	Hash                  string
	Width, Height         int
	Data                  string
	FullWidth, FullHeight int
	Full                  string
	Problem               string
}

// key is what a pad's row is compared by: its picture, or why it has none.
// A picture still being made is "|".
func (r replyImage) key() string {
	return r.Hash + "|" + r.Problem
}

type replyImageEntry struct {
	img   replyImage
	done  bool
	busy  bool
	stamp string // a file's size and time when it was read
	used  time.Time
}

// replyImageBook is the pictures every pad's replies name, shared by the
// sessions. A picture is made once, in the background, and made again only
// when its file changes.
type replyImageBook struct {
	mu      sync.Mutex
	entries map[string]*replyImageEntry
	version int
	slots   chan struct{}
	// changed has the pictures written to the pads; it is called without mu.
	changed func()
	// fetch reads a web address (tests replace it).
	fetch func(ctx context.Context, src string) ([]byte, error)
}

func newReplyImageBook() *replyImageBook {
	return &replyImageBook{entries: map[string]*replyImageEntry{}, version: 1, slots: make(chan struct{}, replyImageRenders), fetch: fetchReplyImage}
}

// want says these are named now: any not made, or whose file changed, is made.
func (b *replyImageBook) want(srcs []string) {
	now := time.Now()
	stamps := make([]string, len(srcs))
	for i, src := range srcs {
		stamps[i] = replyImageStamp(src)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, src := range srcs {
		e := b.entries[src]
		if e == nil {
			e = &replyImageEntry{}
			b.entries[src] = e
		}
		e.used = now
		if e.busy || e.done && e.stamp == stamps[i] {
			continue
		}
		e.busy, e.stamp = true, stamps[i]
		go b.make(src)
	}
	for src, e := range b.entries {
		if !e.busy && now.Sub(e.used) > replyImageForget {
			delete(b.entries, src)
		}
	}
}

func (b *replyImageBook) make(src string) {
	b.slots <- struct{}{}
	started := time.Now()
	img := renderReplyImage(src, b.fetch)
	<-b.slots
	if img.Problem != "" {
		log.Printf("reply image: %s: %s", logSafeSrc(src), img.Problem)
	} else {
		log.Printf("reply image: %s: %dx%d, %d bytes drawn, %d close up, in %v", logSafeSrc(src), img.Width, img.Height, len(img.Data), len(img.Full), time.Since(started).Round(time.Millisecond))
	}
	b.mu.Lock()
	e := b.entries[src]
	if e == nil {
		e = &replyImageEntry{used: time.Now()}
		b.entries[src] = e
	}
	changed := !e.done || e.img.key() != img.key()
	e.img, e.done, e.busy = img, true, false
	if changed {
		b.version++
	}
	fn := b.changed
	b.mu.Unlock()
	if changed && fn != nil {
		fn()
	}
}

// get is the picture for src, and whether it is made.
func (b *replyImageBook) get(src string) (replyImage, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.entries[src]
	if e == nil || !e.done {
		return replyImage{}, false
	}
	return e.img, true
}

// logSafeSrc names a src in the log by its file name or host only.
func logSafeSrc(src string) string {
	if u, err := url.Parse(src); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		return u.Scheme + "://" + u.Host + "/…"
	}
	return filepath.Base(src)
}

// replyImageRoots are the folders a reply's picture may be read from: what
// an agent has to show the owner is in one of them (T3 Code's attachments,
// an agent's scratchpad, an owner page). Anything else on this Mac is not
// offered to the pads, whatever an agent's text names: a reply that names
// ~/Documents/scan.png, or ~/.ssh/anything, gets "outside" and no bytes. A
// root ending in * stands for any folder that begins so (/private/tmp/claude-*:
// each Claude Code project has one). Tests replace it.
var replyImageRoots = func() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	roots := []string{"/private/tmp/claude-*"}
	if home != "" {
		roots = append(roots,
			filepath.Join(home, ".t3", "userdata", "attachments"),
			filepath.Join(home, ".local", "share", "owner-pages"))
	}
	return roots
}

// replyImageAllowed is the file a path really is (links followed) when it
// lies in one of the roots, else "". A link is followed before the check, so
// one inside a root that leads out of it is outside; a root that is itself a
// link (the * kind, which anyone able to write /private/tmp could point
// anywhere) is not one.
func replyImageAllowed(p string) string {
	base, rel := replyImageLocate(p)
	if base == "" {
		return ""
	}
	return filepath.Join(base, rel)
}

// replyImageLocate is the root p lies in and p's place under it (links
// followed, as replyImageAllowed says), or "", "" outside every root.
func replyImageLocate(p string) (base, rel string) {
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", ""
	}
	for _, root := range replyImageRoots() {
		matches := []string{root}
		if strings.HasSuffix(root, "*") {
			matches, _ = filepath.Glob(root)
		}
		for _, m := range matches {
			if fi, err := os.Lstat(m); err != nil || fi.Mode()&os.ModeSymlink != 0 && strings.HasSuffix(root, "*") {
				continue
			}
			base, err := filepath.EvalSymlinks(m)
			if err != nil {
				continue
			}
			if rel, err := filepath.Rel(base, real); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return base, rel
			}
		}
	}
	return "", ""
}

// replyImageRawPath is the file a src names, wherever it is, or "" when it
// names none (a web address, or a relative path, which has nothing to be
// relative to here).
func replyImageRawPath(src string) string {
	if rest, ok := strings.CutPrefix(src, "file://"); ok {
		if p, err := url.PathUnescape(rest); err == nil {
			rest = p
		}
		src = rest
	}
	if rest, ok := strings.CutPrefix(src, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		src = filepath.Join(home, rest)
	}
	if !filepath.IsAbs(src) {
		return ""
	}
	src = filepath.Clean(src)
	if _, err := os.Stat(src); err != nil && strings.Contains(src, "%") {
		// Written as an address: "%20" for a space.
		if p, err := url.PathUnescape(src); err == nil {
			return p
		}
	}
	return src
}

// replyImagePath is the file a src names and may be read from, or "" when it
// names none or one outside replyImageRoots. It is the file itself, links
// followed: that, not the name written, is what is read.
func replyImagePath(src string) string {
	p := replyImageRawPath(src)
	if p == "" {
		return ""
	}
	return replyImageAllowed(p)
}

func isWebAddress(src string) bool {
	u, err := url.Parse(src)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// replyImageStamp is a file's size and time, so a changed file is read again.
func replyImageStamp(src string) string {
	p := replyImagePath(src)
	if p == "" {
		return ""
	}
	st, err := os.Stat(p)
	if err != nil {
		return "missing"
	}
	return fmt.Sprintf("%d/%d", st.Size(), st.ModTime().UnixNano())
}

var errNotImage = errors.New("not an image")

// replyImageOver is the problem of a picture named but not among those drawn.
var replyImageOver = fmt.Sprintf("only the newest %d pictures are shown", replyImagesMost)

// otherPicture says data, sniffed as kind, is a picture in a format the pad
// does not draw: BMP, TIFF, HEIC, AVIF, SVG and the like.
func otherPicture(kind string, data []byte) bool {
	if strings.HasPrefix(kind, "image/") || bytes.HasPrefix(data, []byte("II*\x00")) || bytes.HasPrefix(data, []byte("MM\x00*")) {
		return true
	}
	if len(data) >= 12 && string(data[4:8]) == "ftyp" {
		switch string(data[8:12]) {
		case "heic", "heix", "hevc", "hevx", "heim", "heis", "mif1", "msf1", "avif", "avis":
			return true
		}
	}
	head := bytes.TrimSpace(data[:min(len(data), 1024)])
	return bytes.HasPrefix(head, []byte("<svg")) || bytes.HasPrefix(head, []byte("<?xml")) && bytes.Contains(head, []byte("<svg"))
}

// replyImageChecked is run between the check of a file and its opening, for
// the test that swaps the file there. Nil outside tests.
var replyImageChecked func()

// replyImageBlocked says an address is not one a reply's picture may be
// fetched from: this Mac itself, the home network, the tailnet (Tailscale's
// 100.64.0.0/10 and its fd7a:115c:a1e0::/48), a link-local or other
// non-public address. What a web address gives is the owner's to see, so it
// must not be a service only this Mac can reach.
func replyImageBlocked(a netip.Addr) bool {
	// A zone ("%en0") is no part of where an address is, and a prefix never
	// contains a zoned address: 64:ff9b::7f00:1%en0 would slip past every one.
	a = a.WithZone("").Unmap()
	if !a.IsValid() || !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsMulticast() || a.IsUnspecified() {
		return true
	}
	for _, p := range replyImageBlockedNets {
		if p.Contains(a) {
			return true
		}
	}
	// An IPv4 address carried inside an IPv6 one (NAT64, 6to4, Teredo-free
	// forms) is judged as the IPv4 address it reaches.
	if a.Is6() {
		b := a.As16()
		switch {
		case b[0] == 0x20 && b[1] == 0x02: // 2002::/16, 6to4: the IPv4 follows
			return replyImageBlocked(netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]}))
		case netip.MustParsePrefix("64:ff9b::/96").Contains(a): // NAT64
			return replyImageBlocked(netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}))
		}
	}
	return false
}

var replyImageBlockedNets = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // CGNAT, and the tailnet
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("fd7a:115c:a1e0::/48"), // the tailnet (also private)
	netip.MustParsePrefix("64:ff9b:1::/48"),
	// IPv6 forms that carry or stand for something else: the deprecated
	// IPv4-compatible ::a.b.c.d (::127.0.0.1), site-local fec0::/10, the
	// discard prefix, Teredo (the IPv4 is hidden in it) and documentation.
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("fec0::/10"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("2001:db8::/32"),
}

// replyImageClient is a client that refuses a redirect and judges the
// address it is about to connect to, at the moment it connects (Dialer.Control
// sees the resolved address): a name that resolves to a public address when
// checked and to 127.0.0.1 when dialled (DNS rebinding) is still refused.
// No proxy, which would be dialled in the web address's place.
func newReplyImageClient(blocked func(netip.Addr) bool) *http.Client {
	dialer := &net.Dialer{
		Timeout: 10 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return errors.New("an address could not be read")
			}
			if blocked(ap.Addr()) {
				return errBlockedImageHost
			}
			return nil
		},
	}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 10 * time.Second,
			DisableKeepAlives:     true,
		},
		// A redirect is another address chosen by the host named, and it is
		// followed to nowhere: the first answer is the answer.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

var errBlockedImageHost = errors.New("that address is on this Mac or its networks, which a reply's picture is not fetched from")

var replyImageClient = newReplyImageClient(replyImageBlocked)

func fetchReplyImage(ctx context.Context, src string) ([]byte, error) {
	return fetchReplyImageWith(ctx, replyImageClient, src, replyImageWebMaxBytes)
}

// withoutAddress is err without the web address it names: net/http's errors
// quote it in full, and it can carry a token in its query. The problem goes to
// every pad and the log; a reply's picture is named there by its host only
// (logSafeSrc).
func withoutAddress(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

func fetchReplyImageWith(ctx context.Context, client *http.Client, src string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
	if err != nil {
		return nil, withoutAddress(err)
	}
	req.Header.Set("Accept", "image/*")
	res, err := client.Do(req)
	if err != nil {
		if errors.Is(err, errBlockedImageHost) {
			return nil, errBlockedImageHost
		}
		return nil, withoutAddress(err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		return nil, errors.New("the address sent us elsewhere, which is not followed")
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the address answered %d", res.StatusCode)
	}
	if res.ContentLength > limit {
		return nil, errors.New("too large")
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("too large")
	}
	return data, nil
}

// renderReplyImage reads what src names and makes its row: the picture at
// the reply's size and at the close look's, or why there is none. The
// problem is words for the owner.
func renderReplyImage(src string, fetch func(context.Context, string) ([]byte, error)) replyImage {
	var data []byte
	switch {
	case isWebAddress(src):
		ctx, cancel := context.WithTimeout(context.Background(), replyImageFetchFor)
		defer cancel()
		got, err := fetch(ctx, src)
		if err != nil {
			// Whatever the fetch said, the address is not repeated (a
			// fetch of another make, or a test's, may quote it).
			return replyImage{Problem: "could not be fetched (" + strings.ReplaceAll(err.Error(), src, logSafeSrc(src)) + ")"}
		}
		data = got
	default:
		raw := replyImageRawPath(src)
		if raw == "" {
			return replyImage{Problem: "not a file this Mac can find"}
		}
		if _, err := os.Stat(raw); err != nil {
			return replyImage{Problem: "no such file"}
		}
		base, rel := replyImageLocate(raw)
		if base == "" {
			return replyImage{Problem: "outside the folders a reply's pictures are shown from"}
		}
		// Opened inside the root it was found in, and read by the handle it
		// gave: a name swapped for a link to elsewhere between the check
		// above and now is refused by the root, not followed, and what is
		// read is the file that was opened (os.Root).
		if replyImageChecked != nil {
			replyImageChecked()
		}
		root, err := os.OpenRoot(base)
		if err != nil {
			return replyImage{Problem: "no such file"}
		}
		defer root.Close()
		// Not blocking: a named pipe opened for reading waits for a writer
		// that never comes and would hold a render slot for good. The
		// IsRegular check below refuses it once it is open.
		f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return replyImage{Problem: "no such file"}
		}
		defer f.Close()
		st, err := f.Stat()
		switch {
		case err != nil:
			return replyImage{Problem: "no such file"}
		case !st.Mode().IsRegular():
			return replyImage{Problem: "not a file"}
		case st.Size() > replyImageMaxBytes:
			return replyImage{Problem: "too large"}
		}
		if data, err = io.ReadAll(io.LimitReader(f, replyImageMaxBytes+1)); err != nil {
			return replyImage{Problem: "could not be read"}
		}
		if int64(len(data)) > replyImageMaxBytes {
			return replyImage{Problem: "too large"}
		}
	}
	switch kind := http.DetectContentType(data); kind {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
	default:
		if otherPicture(kind, data) {
			return replyImage{Problem: "a picture format the pad can't show"}
		}
		return replyImage{Problem: errNotImage.Error()}
	}
	img, err := decodePicture(data)
	if err != nil {
		return replyImage{Problem: "could not be read as an image"}
	}
	if turn := jpegOrientation(data); turn > 1 {
		img = oriented(img, turn)
	}
	sum := sha256.Sum256(data)
	out := replyImage{Hash: hex.EncodeToString(sum[:])}
	b := img.Bounds()
	long := max(b.Dx(), b.Dy())
	small, w, h, err := encodeReplyImage(img, replyImageSmall)
	if err != nil {
		return replyImage{Problem: "could not be drawn"}
	}
	out.Data, out.Width, out.Height = small, w, h
	if long > replyImageSmall {
		full, fw, fh, err := encodeReplyImage(img, replyImageFull)
		if err == nil {
			out.Full, out.FullWidth, out.FullHeight = full, fw, fh
		}
	}
	return out
}

// encodeReplyImage is img no larger than long on its long edge, base64: a
// JPEG when it is opaque, a PNG when it can be seen through.
func encodeReplyImage(img image.Image, long int) (string, int, int, error) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	k := min(1, float64(long)/float64(max(w, h)))
	to := image.Rect(0, 0, max(1, int(math.Round(float64(w)*k))), max(1, int(math.Round(float64(h)*k))))
	out := image.NewNRGBA(to)
	if to.Dx() == w && to.Dy() == h {
		draw.Draw(out, to, img, b.Min, draw.Src)
	} else {
		xdraw.CatmullRom.Scale(out, to, img, b, draw.Src, nil)
	}
	var buf bytes.Buffer
	if out.Opaque() {
		if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: replyImageQuality}); err != nil {
			return "", 0, 0, err
		}
	} else if err := png.Encode(&buf, out); err != nil {
		return "", 0, 0, err
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), to.Dx(), to.Dy(), nil
}

// noteReplyImages takes the pictures the messages name, newest first, and
// writes this pad's rows. The caller holds l.mu.
func (l *session) noteReplyImages(records []record) error {
	if l.replyImages == nil {
		return nil
	}
	var srcs []string
	for i := len(records) - 1; i >= 0; i-- {
		m := records[i]
		named, _ := m["images"].([]string)
		// (A revision whose reply has left the page is drawn as a reply.)
		text := textOf(m["text"])
		// The owner's own words are shown as typed, but what they quote is
		// drawn as Markdown.
		if from := textOf(m["from"]); from == "owner" || from == "edit" {
			text = quotedLines(text)
		}
		srcs = append(append(srcs, named...), replyImageSrcs(text)...)
	}
	l.messageImages, l.messageImagesKnown = srcs, true
	return l.chooseReplyImages()
}

// quotedLines is the lines of text that are quotes, their markers taken off.
func quotedLines(text string) string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if t := strings.TrimLeft(line, " \t"); strings.HasPrefix(t, ">") {
			out = append(out, strings.TrimLeft(t, "> \t"))
		}
	}
	return strings.Join(out, "\n")
}

// noteCardImages takes the pictures the cards' words name, in the order
// given (the card that is open and those asking first), and writes this
// pad's rows. The caller holds l.mu.
func (l *session) noteCardImages(topics []record, selected string) error {
	if l.replyImages == nil {
		return nil
	}
	rank := func(t record) int {
		switch status := textOf(t["state"]); {
		case textOf(t["id"]) == selected:
			return 0
		case status == "" || status == "waiting_on_owner":
			return 1
		}
		return 2
	}
	ordered := slices.Clone(topics)
	slices.SortStableFunc(ordered, func(a, b record) int { return rank(a) - rank(b) })
	var srcs, refused []string
	for _, t := range ordered {
		named := cardImageSrcs(t)
		// A pad's own condition is text from a replica: nothing is read or
		// fetched for it.
		if strings.HasPrefix(textOf(t["id"]), "context:pad/") {
			refused = append(refused, named...)
		} else {
			srcs = append(srcs, named...)
		}
	}
	l.cardImages, l.cardImagesRefused = srcs, refused
	return l.chooseReplyImages()
}

// cardImageSrcs is the pictures a card's words name: its summary, ask and
// detail, and those of its questions and what follows their answers.
func cardImageSrcs(card record) []string {
	var all any
	if b, err := json.Marshal(card); err != nil || json.Unmarshal(b, &all) != nil {
		return nil
	}
	var out []string
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case []any:
			for _, x := range v {
				walk(x)
			}
		case map[string]any:
			for _, key := range []string{"summary", "ask", "detail"} {
				if text, ok := v[key].(string); ok {
					out = append(out, replyImageSrcs(text)...)
				}
			}
			for _, key := range slices.Sorted(maps.Keys(v)) {
				walk(v[key])
			}
		}
	}
	walk(all)
	return out
}

// chooseReplyImages picks which of the pictures named are drawn, the newest
// replyImagesMost of the messages' and as many of the cards', and writes
// this pad's rows: each other one's says why it is not, so no pad waits for
// it. The caller holds l.mu.
func (l *session) chooseReplyImages() error {
	var srcs, over []string
	seen := map[string]bool{}
	for _, named := range [][]string{l.messageImages, l.cardImages} {
		taken := 0
		for _, src := range named {
			switch {
			case seen[src]:
				continue
			case taken < replyImagesMost:
				srcs = append(srcs, src)
				taken++
			default:
				over = append(over, src)
			}
			seen[src] = true
		}
	}
	var refused []string
	for _, src := range l.cardImagesRefused {
		if !seen[src] {
			refused = append(refused, src)
			seen[src] = true
		}
	}
	// One past the cap among the messages may be among the cards' drawn.
	over = slices.DeleteFunc(over, func(src string) bool { return slices.Contains(srcs, src) })
	l.replySrcs, l.replyOver, l.replyRefused = srcs, over, refused
	return l.writeReplyImages()
}

// writeReplyImages makes this pad's `reply_image` rows the pictures its
// messages name: a row for each, changed only where it differs, and none for
// a picture no longer named. The caller holds l.mu.
func (l *session) writeReplyImages() error {
	if l.replyImages == nil || l.chat == nil || !l.hasTable(l.chat, "reply_image") {
		return nil
	}
	if l.replyWritten == nil {
		l.replyWritten = map[string]string{}
		for r := range l.chat.db.Rows("SELECT src, hash, problem FROM reply_image") {
			if err := r.Err(); err != nil {
				return err
			}
			l.replyWritten[r.Text(0)] = r.Text(1) + "|" + r.Text(2)
		}
	}
	// Asked for again each time: the book forgets a picture no pad has named
	// for a while, and this pad still shows it.
	if len(l.replySrcs) > 0 {
		l.replyImages.want(l.replySrcs)
	}
	named := slices.Concat(l.replySrcs, l.replyOver, l.replyRefused)
	want := map[string]bool{}
	for _, src := range named {
		want[src] = true
	}
	var gone []string
	for src := range l.replyWritten {
		// (Until the conversation has been read, a row may be a message's.)
		if !want[src] && l.messageImagesKnown {
			gone = append(gone, src)
		}
	}
	type row struct {
		src string
		img replyImage
	}
	var changes []row
	for n, src := range named {
		img := replyImage{Problem: replyImageOver}
		switch {
		case n < len(l.replySrcs):
			made := false
			img, made = l.replyImages.get(src)
			// Forgotten and being made again: the row keeps what it has.
			if _, had := l.replyWritten[src]; had && !made {
				continue
			}
		case n >= len(l.replySrcs)+len(l.replyOver):
			img = replyImage{Problem: "not shown in a card from a device"}
		}
		if had, ok := l.replyWritten[src]; ok && had == img.key() {
			continue
		}
		changes = append(changes, row{src, img})
	}
	if len(gone) == 0 && len(changes) == 0 {
		return nil
	}
	now := time.Now().UnixMilli()
	err := inTx(l.chat.db, func(tx *sqlpipe.Tx) error {
		for _, src := range gone {
			if err := tx.Exec("DELETE FROM reply_image WHERE src = ?", src); err != nil {
				return err
			}
		}
		for _, c := range changes {
			i := c.img
			// (In place when it is there: a src keeps its row.)
			if err := tx.Exec(`UPDATE reply_image SET hash = ?, width = ?, height = ?, data = ?, full_width = ?, full_height = ?, full = ?, problem = ?, at = ?
				WHERE src = ?`, i.Hash, i.Width, i.Height, i.Data, i.FullWidth, i.FullHeight, i.Full, i.Problem, now, c.src); err != nil {
				return err
			}
			if err := tx.Exec(`INSERT INTO reply_image (src, hash, width, height, data, full_width, full_height, full, problem, at)
				SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM reply_image WHERE src = ?)`,
				c.src, i.Hash, i.Width, i.Height, i.Data, i.FullWidth, i.FullHeight, i.Full, i.Problem, now, c.src); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		l.replyWritten = nil
		return err
	}
	for _, src := range gone {
		delete(l.replyWritten, src)
	}
	for _, c := range changes {
		l.replyWritten[c.src] = c.img.key()
	}
	return nil
}

// shareReplyImages writes the pictures made since to every open session.
func (s *Server) shareReplyImages() {
	for l := range s.eachOpenSession() { // l.mu held, session open
		err := l.writeReplyImages()
		if err != nil {
			log.Printf("reply images: %v", err)
		}
	}
}
