// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// A picture for each topic (docs/sqlpipe-model.md, `topic_art`). The owner,
// 2026-12-23: "Each brand-new topic that's never been seen before, based on
// the title: if that title has never been seen before, hand it to a model to
// render a creative visualization of it." The picture stands for the topic
// in its open card and on the car's screen.
//
// A title is known by its hash. The first time one is seen, a local image
// model on this Mac draws it (topicart.py: FLUX.1 [schnell] through mflux;
// nothing leaves the Mac), and the picture is kept here by that hash, so a
// topic that comes back with the same title, or another topic with it, has
// it at once. Pictures are drawn one at a time, by one process at background
// priority that loads the model once for whatever is waiting and then exits,
// so nothing stays in memory between topics. It holds at most topicArtMaxGB,
// a few seconds at its peak, and ends itself when it would hold more, takes
// too long, or the Mac is short of memory (topicart.py): on 2026-12-23 it held
// 28.6 GiB for up to fourteen minutes, some of them after the service that
// started it was gone. Each picture has a time limit. One that
// fails is logged with why, tried again after topicArtRetry, and until then
// the topic shows its colour and symbol as before.
//
// Only the Overseer's topics have pictures: a notice or a context card
// (`contextual`) comes and goes and keeps its symbol.

//go:embed topicart.py
var topicArtScript []byte

const (
	// topicArtStyle names the look; a new look is a new folder, drawn again.
	topicArtStyle = "v1"
	// The pads' copy is a JPEG this many pixels square.
	topicArtSize = 256
	// The most a picture of the pads' may be; a bigger file is refused.
	topicArtMaxBytes = 96 << 10
	// How long the first picture of a run may take, loading the models
	// included, and each one after it.
	// Generous: at background priority a busy Mac (other builds, a load of
	// hundreds) starves it on purpose, and a picture then takes minutes.
	topicArtFirst = 10 * time.Minute
	topicArtEach  = 5 * time.Minute
	// A title whose picture failed is tried again after this long.
	topicArtRetry = time.Hour
	// How often a run waits to see whether another generator is done.
	topicArtWait = 15 * time.Second
	// The most memory the generator may hold. It holds about 5 GB while the
	// text model is loaded and 1.5 GB while it draws.
	topicArtMaxGB = 8
	// How long to leave the Mac alone when it is short of memory.
	topicArtShortWait = 5 * time.Minute
	// A picture no topic has asked for in this long is let go; it is read
	// from disk again if its title comes back.
	topicArtForget = time.Hour
	// The generator's exit code when it stopped for the Mac's memory
	// (EXIT_MAC_SHORT in topicart.py).
	topicArtExitShort = 75
)

// errTopicArtBusy: a generator is running already (one an earlier service
// started holds the lock until it exits).
var errTopicArtBusy = errors.New("another generator is drawing")

// errTopicArtShort: the Mac is short of memory, so the generator stopped, or
// never loaded a model. The titles it had left wait; none has failed.
var errTopicArtShort = errors.New("the Mac is short of memory")

// topicArtHome is where the model and its Python live
// (scripts/topic_art_setup.py puts them there).
func topicArtHome() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "share", "jevons-topic-art")
}

// topicTitleHash is what a title is known by: its words, spaced singly.
func topicTitleHash(title string) string {
	sum := sha256.Sum256([]byte(strings.Join(strings.Fields(title), " ")))
	return hex.EncodeToString(sum[:])
}

type topicArtJob struct {
	Hash  string `json:"hash"`
	Title string `json:"title"`
}

// topicArtResult is one line of the generator's.
type topicArtResult struct {
	Hash    string  `json:"hash"`
	OK      bool    `json:"ok"`
	Seconds float64 `json:"seconds"`
	// HeldGB is the most memory the generator has held so far, all told.
	HeldGB float64 `json:"footprint_gb"`
	Error  string  `json:"error"`
	// Stopped is why the generator ended itself: its last line, for no title.
	Stopped string `json:"stopped"`
}

type topicArtPic struct {
	data          string // base64 JPEG
	width, height int
	used          time.Time // when a topic last asked for it
}

type topicArtFailure struct {
	why string
	at  time.Time
}

// topicArtBook is every topic picture this Mac has, by title hash, shared by
// the sessions.
type topicArtBook struct {
	mu       sync.Mutex
	dir      string // the pictures, <hash>.jpg and <hash>.png
	pics     map[string]topicArtPic
	waiting  map[string]string // hash → title, not yet drawn
	failed   map[string]topicArtFailure
	running  bool
	retrying bool
	// on: the service draws (Server.DrawTopicArt, the serve command alone);
	// a test's or a tool's server never starts a model.
	on bool
	// changed has a new picture written to the pads; called without mu.
	changed func()
	// draw runs the generator for jobs, calling each with every line it
	// prints, and returns why it stopped early (tests replace it).
	draw func(ctx context.Context, jobs []topicArtJob, each func(topicArtResult)) error
	// args is the generator's command line, and first and each its time
	// limits (tests replace them).
	args        func() ([]string, error)
	first, each time.Duration
	// wait is between looks at another generator, shortWait between tries
	// while the Mac is short of memory.
	wait, shortWait time.Duration
	now             func() time.Time
}

func newTopicArtBook(root string) *topicArtBook {
	b := &topicArtBook{
		dir:     filepath.Join(root, "topic-art", topicArtStyle),
		pics:    map[string]topicArtPic{},
		waiting: map[string]string{},
		failed:  map[string]topicArtFailure{},
		now:     time.Now,
	}
	b.draw = b.runGenerator
	b.args = b.generatorArgs
	b.first, b.each, b.wait, b.shortWait = topicArtFirst, topicArtEach, topicArtWait, topicArtShortWait
	return b
}

// picture is the picture for a title hash, if there is one.
func (b *topicArtBook) picture(hash string) (topicArtPic, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p, ok := b.pics[hash]
	return p, ok
}

// want says these titles (by hash) are topics now. One with a picture on
// disk is read; one with none is drawn, unless it failed within the retry.
func (b *topicArtBook) want(titles map[string]string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.on {
		return
	}
	now := b.now()
	for h, title := range titles {
		if p, ok := b.pics[h]; ok {
			p.used = now
			b.pics[h] = p
			continue
		}
		if _, ok := b.waiting[h]; ok {
			continue
		}
		if p, err := b.load(h); err == nil {
			b.pics[h] = p
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			log.Printf("topic art: %s: kept picture unreadable (%v); drawing it again", h[:12], err)
		}
		if f, ok := b.failed[h]; ok && now.Sub(f.at) < topicArtRetry {
			continue
		}
		b.waiting[h] = title
	}
	for h, p := range b.pics {
		if now.Sub(p.used) > topicArtForget {
			delete(b.pics, h)
		}
	}
	for h, f := range b.failed {
		if now.Sub(f.at) > topicArtRetry+topicArtForget {
			delete(b.failed, h)
		}
	}
	if len(b.waiting) > 0 && !b.running {
		b.running = true
		go b.work()
	}
}

// load reads a kept picture. The caller holds mu.
func (b *topicArtBook) load(h string) (topicArtPic, error) {
	data, err := os.ReadFile(filepath.Join(b.dir, h+".jpg"))
	if err != nil {
		return topicArtPic{}, err
	}
	if len(data) == 0 || len(data) > topicArtMaxBytes {
		return topicArtPic{}, fmt.Errorf("%d bytes", len(data))
	}
	return topicArtPic{data: base64.StdEncoding.EncodeToString(data), width: topicArtSize, height: topicArtSize, used: b.now()}, nil
}

// work draws what is waiting, one run of the generator at a time, until
// nothing is.
func (b *topicArtBook) work() {
	short := false // said so in the log
	for {
		b.mu.Lock()
		if len(b.waiting) == 0 {
			b.running = false
			b.mu.Unlock()
			return
		}
		// One drawn meanwhile by a generator an earlier service started
		// (it outlives a restart and writes the same folder) is taken as is.
		jobs := make([]topicArtJob, 0, len(b.waiting))
		found := false
		for h, title := range b.waiting {
			if p, err := b.load(h); err == nil {
				b.pics[h] = p
				delete(b.waiting, h)
				found = true
				continue
			}
			jobs = append(jobs, topicArtJob{Hash: h, Title: title})
		}
		fn := b.changed
		b.mu.Unlock()
		if found && fn != nil {
			fn()
		}
		if len(jobs) == 0 {
			continue
		}

		done := map[string]bool{}
		err := b.draw(context.Background(), jobs, func(r topicArtResult) {
			done[r.Hash] = true
			b.finish(r)
		})
		if errors.Is(err, errTopicArtBusy) {
			// Another generator holds the models: wait for it, then see
			// what it drew.
			time.Sleep(b.wait)
			continue
		}
		if errors.Is(err, errTopicArtShort) {
			if !short {
				log.Printf("topic art: %v; %d titles wait, tried every %v", err, len(jobs)-len(done), b.shortWait)
			}
			short = true
			time.Sleep(b.shortWait)
			continue
		}
		short = false
		b.mu.Lock()
		// The generator draws in order. When it stopped early (a time-out,
		// a crash), the title it was on fails; those after it wait for the
		// next run. When it drew nothing at all, the fault is the
		// generator's (no models, a load that fails) and every title fails,
		// so a broken generator is not started again for each one.
		progressed := len(done) > 0
		blamed := false
		for _, j := range jobs {
			if done[j.Hash] {
				continue
			}
			if progressed && blamed {
				continue
			}
			blamed = true
			why := "not drawn"
			if err != nil {
				why = err.Error()
			}
			log.Printf("topic art: %s: failed (%s); the topic keeps its colour and symbol, tried again in %v", j.Hash[:12], why, topicArtRetry)
			b.failed[j.Hash] = topicArtFailure{why: why, at: b.now()}
			delete(b.waiting, j.Hash)
			b.retryLater()
		}
		b.mu.Unlock()
	}
}

// retryLater asks again for the topics' pictures once a failed one may be
// tried again. The caller holds mu.
func (b *topicArtBook) retryLater() {
	if b.retrying || b.changed == nil {
		return
	}
	b.retrying = true
	fn := b.changed
	time.AfterFunc(topicArtRetry+time.Second, func() {
		b.mu.Lock()
		b.retrying = false
		b.mu.Unlock()
		fn()
	})
}

// finish takes one result of the generator's.
func (b *topicArtBook) finish(r topicArtResult) {
	b.mu.Lock()
	title, ok := b.waiting[r.Hash]
	if !ok {
		b.mu.Unlock()
		return
	}
	delete(b.waiting, r.Hash)
	var p topicArtPic
	var err error
	if r.OK {
		p, err = b.load(r.Hash)
	} else {
		err = errors.New(r.Error)
	}
	if err != nil {
		b.failed[r.Hash] = topicArtFailure{why: err.Error(), at: b.now()}
		b.retryLater()
		b.mu.Unlock()
		log.Printf("topic art: %s: failed (%v); the topic keeps its colour and symbol, tried again in %v", r.Hash[:12], err, topicArtRetry)
		return
	}
	delete(b.failed, r.Hash)
	b.pics[r.Hash] = p
	fn := b.changed
	b.mu.Unlock()
	// The title is the owner's words: the log names it by its hash and size.
	log.Printf("topic art: %s: drawn (%d words) in %.1fs, generator held %.1f GB at most, %d bytes", r.Hash[:12], len(strings.Fields(title)), r.Seconds, r.HeldGB, len(p.data)*3/4)
	if fn != nil {
		fn()
	}
}

// generatorArgs is the command line of topicart.py at background priority,
// once the models are here.
func (b *topicArtBook) generatorArgs() ([]string, error) {
	home := topicArtHome()
	python := filepath.Join(home, "venv", "bin", "python")
	model := filepath.Join(home, "models", "flux-1-schnell-mflux-q8")
	text := filepath.Join(home, "models", "phi-4-mini-instruct-8bit")
	for _, need := range []string{python, filepath.Join(model, "transformer"), filepath.Join(text, "config.json")} {
		if _, err := os.Stat(need); err != nil {
			return nil, fmt.Errorf("no image model here (%s missing; run scripts/topic_art_setup.py)", need)
		}
	}
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		return nil, err
	}
	script := filepath.Join(filepath.Dir(b.dir), "topicart.py")
	if had, err := os.ReadFile(script); err != nil || !bytes.Equal(had, topicArtScript) {
		if err := os.WriteFile(script, topicArtScript, 0o600); err != nil {
			return nil, err
		}
	}
	// Background priority: the pads and the service come first.
	return []string{"/usr/sbin/taskpolicy", "-b", python, "-I", script, "--model", model, "--text-model", text, "--out", b.dir,
		"--max-gb", strconv.Itoa(topicArtMaxGB), "--first", seconds(b.first), "--each", seconds(b.each)}, nil
}

func seconds(d time.Duration) string { return strconv.FormatFloat(d.Seconds(), 'f', -1, 64) }

// runGenerator runs the generator for jobs, with nothing but the titles on
// its input and no network for the models, and stops it when a picture
// takes longer than its limit.
func (b *topicArtBook) runGenerator(ctx context.Context, jobs []topicArtJob, each func(topicArtResult)) error {
	argv, err := b.args()
	if err != nil {
		return err
	}
	// The lock goes with the generator: it holds it while it lives, so a
	// service started again while one runs waits rather than load the
	// models a second time.
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(filepath.Dir(b.dir), "generator.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return errTopicArtBusy
		}
		return err
	}
	var in bytes.Buffer
	enc := json.NewEncoder(&in)
	for _, j := range jobs {
		if err := enc.Encode(j); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = &in
	cmd.Env = []string{"HOME=" + os.Getenv("HOME"), "PATH=/usr/bin:/bin", "HF_HUB_OFFLINE=1", "HF_HUB_DISABLE_TELEMETRY=1", "TQDM_DISABLE=1"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.ExtraFiles = []*os.File{lock}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	var stderr tailBuffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	started := time.Now()
	if err := cmd.Start(); err != nil {
		return err
	}
	lines := make(chan topicArtResult)
	stopped := "" // the generator's own reason; read once lines is closed
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			var r topicArtResult
			if json.Unmarshal(sc.Bytes(), &r) != nil {
				continue
			}
			if r.Hash != "" {
				lines <- r
			} else if r.Stopped != "" {
				stopped = r.Stopped
			}
		}
		_, _ = io.Copy(io.Discard, out)
	}()
	limit := b.first
	var timedOut error
	timer := time.NewTimer(limit)
	defer timer.Stop()
wait:
	for {
		select {
		case r, ok := <-lines:
			if !ok {
				break wait
			}
			each(r)
			limit = b.each
			timer.Reset(limit)
		case <-timer.C:
			timedOut = fmt.Errorf("timed out after %v", limit)
			cancel()
			for range lines {
			}
			break wait
		}
	}
	err = cmd.Wait()
	if cmd.ProcessState.ExitCode() == topicArtExitShort {
		// Not logged here: this is tried again and again while it lasts.
		return fmt.Errorf("%w: %s", errTopicArtShort, stopped)
	}
	log.Printf("topic art: generator ran %v for %d titles", time.Since(started).Round(time.Second), len(jobs))
	switch {
	case timedOut != nil:
		return timedOut
	case err != nil && stopped != "":
		return errors.New(stopped)
	case err != nil:
		return fmt.Errorf("generator failed: %v: %s", err, stderr.lastLine())
	}
	return nil
}

// tailBuffer keeps the end of what a process wrote.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > 4096 {
		t.buf = t.buf[len(t.buf)-4096:]
	}
	return len(p), nil
}

// lastLine is the last line written that has words in it.
func (t *tailBuffer) lastLine() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := strings.FieldsFunc(string(t.buf), func(r rune) bool { return r == '\n' || r == '\r' })
	for i := len(lines) - 1; i >= 0; i-- {
		if s := strings.TrimSpace(lines[i]); s != "" {
			return s
		}
	}
	return "(nothing on stderr)"
}

// writeTopicArt asks for a picture for each of this pad's topics and makes
// its `topic_art` rows the pictures there are: one per topic whose current
// title has one, changed only where it differs. A topic whose title has no
// picture yet has no row, and the pad shows its colour and symbol. The
// caller holds l.mu.
func (l *session) writeTopicArt() error {
	if l.topicArt == nil || l.chat == nil || !l.hasTable(l.chat, "topic_art") {
		return nil
	}
	titles := map[string]string{}
	want := map[string]string{} // topic id → title hash
	for _, t := range l.topics {
		id, _ := t["id"].(string)
		title, _ := t["title"].(string)
		if id == "" || contextual(id) || strings.TrimSpace(title) == "" {
			continue
		}
		h := topicTitleHash(title)
		titles[h] = title
		want[id] = h
	}
	l.topicArt.want(titles)
	if l.artWritten == nil {
		l.artWritten = map[string]string{}
		for r := range l.chat.db.Rows("SELECT topic_id, title_hash FROM topic_art") {
			if err := r.Err(); err != nil {
				return err
			}
			l.artWritten[r.Text(0)] = r.Text(1)
		}
	}
	type row struct {
		id, hash string
		pic      topicArtPic
	}
	var changes []row
	have := map[string]bool{}
	for id, h := range want {
		pic, ok := l.topicArt.picture(h)
		if !ok {
			continue
		}
		have[id] = true
		if l.artWritten[id] != h {
			changes = append(changes, row{id, h, pic})
		}
	}
	var gone []string
	for id := range l.artWritten {
		if !have[id] {
			gone = append(gone, id)
		}
	}
	if len(gone) == 0 && len(changes) == 0 {
		return nil
	}
	now := time.Now().UnixMilli()
	err := inTx(l.chat.db, func(tx *sqlpipe.Tx) error {
		for _, id := range gone {
			if err := tx.Exec("DELETE FROM topic_art WHERE topic_id = ?", id); err != nil {
				return err
			}
		}
		for _, c := range changes {
			// In place when it is there: a topic keeps its row.
			if err := tx.Exec(`UPDATE topic_art SET title_hash = ?, data = ?, width = ?, height = ?, at = ? WHERE topic_id = ?`,
				c.hash, c.pic.data, c.pic.width, c.pic.height, now, c.id); err != nil {
				return err
			}
			if err := tx.Exec(`INSERT INTO topic_art (topic_id, title_hash, data, width, height, at)
				SELECT ?, ?, ?, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM topic_art WHERE topic_id = ?)`,
				c.id, c.hash, c.pic.data, c.pic.width, c.pic.height, now, c.id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		l.artWritten = nil
		return err
	}
	for _, id := range gone {
		delete(l.artWritten, id)
	}
	for _, c := range changes {
		l.artWritten[c.id] = c.hash
	}
	return nil
}

// DrawTopicArt has the service draw topics' pictures. Only the serve
// command calls it: a server a test or a tool opens never starts a model.
func (s *Server) DrawTopicArt() {
	s.topicArt.mu.Lock()
	s.topicArt.on = true
	s.topicArt.mu.Unlock()
	go s.shareTopicArt()
}

// shareTopicArt writes a picture just made to every open session.
func (s *Server) shareTopicArt() {
	for l := range s.eachOpenSession() { // l.mu held, session open
		var err error
		if !l.closed {
			err = l.writeTopicArt()
		}
		if err != nil {
			log.Printf("topic art: %v", err)
		}
	}
}
