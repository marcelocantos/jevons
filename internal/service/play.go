// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

// Play (docs/design/play.md): the owner asks for a game on a pad and the
// spyder player opens on that same pad, streaming it from the Mac.
//
// The games are the stream servers spyder offers now (its relay's
// /stream/servers). The service writes them into the chat database of each
// device named in play_devices (play_game), with why none can be listed
// when that is so (play_status). A tap writes one fact, play_request (the
// game and the tap's own id); the service answers it once in play_launch,
// before and after it asks spyder, by `spyder launch-player <device>
// --server <game>`. Spyder chooses the player for the game's orientation
// (landscape, portrait or any) and deploys it if needed. The pad never names
// a device: the pairing names it, through play_devices. A request is never
// acted on twice: an answer still "starting" when the service starts again
// was interrupted and is told so, never retried.

const (
	// playFresh is how far a request's time may be from the Mac's: an older
	// tap (a pad that was offline) would start a game nobody is waiting for.
	playFresh = time.Minute
	// playTimeout bounds spyder's part: deploying the player can take a
	// while the first time, and a hung launch must end in an answer.
	playTimeout = 4 * time.Minute
	// playEvery is how often the catalogue is read.
	playEvery = 4 * time.Second
	// playOwner is who spyder is told is asking: a device reserved for a lab
	// run is not taken from it.
	playOwner = "jevons-play"
	// playMaxGames bounds what a pad is shown.
	playMaxGames = 32
)

// playGame is one stream server: its catalogue name, and the orientation
// it advertises (landscape, portrait, any), "" when it does not say.
type playGame struct {
	Name        string `json:"name"`
	Orientation string `json:"orientation,omitempty"`
}

// playOutcome is a request's answer: state is starting, playing or failed;
// problem is the owner's words for a failure, with what to do.
type playOutcome struct {
	State, Problem string
	At             int64
}

// playBook is the Mac's side of Play: the games now, the requests being
// started, the answers not yet written to their pad.
type playBook struct {
	mu sync.Mutex
	// target is the spyder device a pairing is, "" when Play is off for it.
	target func(device string) string
	// catalog reads the games; launch starts the player on a device with a
	// game and returns the player spyder chose. Tests replace both.
	catalog func(ctx context.Context) ([]playGame, error)
	launch  func(ctx context.Context, device, game string) (string, error)
	// wake writes what is waiting for a device into its session; called with
	// no lock held.
	wake func(device string)
	// share writes the games into every allowed session.
	share func()

	games   []playGame
	problem string
	read    bool
	// inflight is the request each device is starting now, by device.
	inflight map[string]string
	answers  map[string]map[string]playOutcome
	// life holds the book's goroutines (the launches, and the lab's reading
	// of the catalogue), which write into a session's databases: see
	// background.
	life *background
}

func newPlayBook(target func(string) string, catalog func(context.Context) ([]playGame, error), launch func(context.Context, string, string) (string, error)) *playBook {
	return &playBook{target: target, catalog: catalog, launch: launch, life: newBackground(), inflight: map[string]string{}, answers: map[string]map[string]playOutcome{}}
}

// refresh reads the catalogue, and says whether what a pad is shown changed.
func (b *playBook) refresh(ctx context.Context) bool {
	games, err := b.catalog(ctx)
	problem := ""
	if err != nil {
		problem = err.Error()
		games = nil
	}
	slices.SortFunc(games, func(a, b playGame) int { return strings.Compare(a.Name, b.Name) })
	if len(games) > playMaxGames {
		games = games[:playMaxGames]
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	changed := !b.read || problem != b.problem || !slices.Equal(games, b.games)
	if changed && problem != b.problem {
		if problem != "" {
			log.Printf("play: no games: %s", problem)
		} else {
			log.Printf("play: spyder answers again")
		}
	}
	b.games, b.problem, b.read = games, problem, true
	return changed
}

// stop ends the book's goroutines and waits for them (background.stop). Safe
// on a nil book.
func (b *playBook) stop() {
	if b != nil {
		b.life.stop()
	}
}

func (b *playBook) snapshot() ([]playGame, string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.games), b.problem, b.read
}

func (b *playBook) has(game string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.ContainsFunc(b.games, func(g playGame) bool { return g.Name == game })
}

// watch reads the catalogue every playEvery until ctx ends, and shares it
// when it changes.
func (b *playBook) watch(ctx context.Context) {
	t := time.NewTicker(playEvery)
	defer t.Stop()
	for {
		rctx, cancel := context.WithTimeout(ctx, playEvery)
		changed := b.refresh(rctx)
		cancel()
		if changed && b.share != nil && ctx.Err() == nil {
			b.share()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// MARK: Spyder

// spyderAddr is spyder's daemon, whose relay lists the stream servers.
func spyderAddr() string {
	if a := os.Getenv("SPYDER_ADDR"); a != "" {
		return a
	}
	return "127.0.0.1:3030"
}

// spyderBinary is the spyder command. The service's launchd PATH does not
// reach Homebrew's, so its places are tried too.
func spyderBinary() (string, error) {
	if p, err := exec.LookPath("spyder"); err == nil {
		return p, nil
	}
	for _, p := range []string{"/opt/homebrew/bin/spyder", "/usr/local/bin/spyder"} {
		if fi, err := os.Stat(p); err == nil && fi.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", errors.New("Spyder isn't installed on the Mac. Install it there (brew install marcelocantos/tap/spyder).")
}

// spyderCatalog reads the stream servers spyder's relay has now.
func spyderCatalog(ctx context.Context) ([]playGame, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+spyderAddr()+"/stream/servers", nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, errors.New("Spyder isn't answering on the Mac, so the games can't be listed. Start it there (svc start spyder).")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Spyder on the Mac answered %s when asked for its games. Check it there (svc status spyder).", resp.Status)
	}
	var body struct {
		Servers []playGame `json:"servers"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 1<<20)).Decode(&body); err != nil {
		return nil, errors.New("Spyder's list of games couldn't be read. Update spyder on the Mac.")
	}
	var games []playGame
	for _, g := range body.Servers {
		if g.Name == "" || len(g.Name) > 128 {
			continue
		}
		switch g.Orientation {
		case "landscape", "portrait", "any":
		default:
			g.Orientation = ""
		}
		games = append(games, g)
	}
	return games, nil
}

// spyderLaunch has spyder start the player on the device with the game.
// Spyder picks the player for the game's orientation, deploys it when it
// must, and connects it to the game. It returns the player spyder chose.
func spyderLaunch(ctx context.Context, device, game string) (string, error) {
	bin, err := spyderBinary()
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, bin, "launch-player", device, "--server", game, "--as", playOwner)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = cmd.Run()
	if err == nil {
		var res struct {
			Variant  string `json:"variant"`
			BundleID string `json:"bundle_id"`
		}
		if json.Unmarshal(out.Bytes(), &res) != nil {
			return "", fmt.Errorf("Spyder started something but its answer couldn't be read. Look at the device; if no game is showing, tap again.")
		}
		return strings.TrimSpace(res.BundleID + " " + res.Variant), nil
	}
	if ctx.Err() != nil {
		return "", errors.New("Spyder took too long to start the player. Tap again; if it keeps happening, check spyder on the Mac (svc status spyder).")
	}
	code := -1
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	}
	return "", errors.New(playProblem(device, game, code, errOut.String()+"\n"+out.String()))
}

// playProblem is the owner's words for spyder's refusal, with what to do,
// from its exit code (spyder's internal/cliexit) and what it said.
func playProblem(device, game string, code int, said string) string {
	lower := strings.ToLower(said)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(lower, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("unknown device", "not an inventory alias"):
		return fmt.Sprintf("Spyder on the Mac doesn't know a device called %s. Check play_devices in jevons.json on the Mac.", device)
	case has("not registered", "no streaming servers"):
		return game + " has stopped on the Mac. Start it there again, then tap it here."
	case code == 13 || code == 14 || has("reserved by", "reservation"):
		return "A lab run on the Mac is using this device. Tap again when it's done."
	case code == 40 || has("trust", "not paired", "pairing"):
		return "This device doesn't trust the Mac yet. Plug it into the Mac, unlock it and tap Trust, then tap again."
	case code == 41 || has("developer mode"):
		return "Developer Mode is off on this device. Turn it on in Settings, Privacy & Security, then tap again."
	case code == 42 || has("locked"):
		return "This device was locked when the Mac tried. Unlock it and tap again."
	case code == 11 || code == 12 || has("not connected", "offline", "no device", "unreachable device"):
		return "The Mac can't reach this device right now. Plug it into the Mac, or put it on the same Wi-Fi, then tap again."
	case code == 10:
		return "Spyder isn't answering on the Mac. Start it there (svc start spyder), then tap again."
	case code == 20 || code == 21 || has("no player artifact", "not installed"):
		return "The Spyder player isn't built for this device on the Mac. Build it in the spyder repo (player/README.md, Mobile), then tap again."
	case code == 30 || has("timed out", "deadline exceeded"):
		return "Spyder took too long to start the player. Tap again; if it keeps happening, check spyder on the Mac (svc status spyder)."
	}
	first := strings.TrimSpace(said)
	if i := strings.IndexByte(first, '\n'); i >= 0 {
		first = strings.TrimSpace(first[:i])
	}
	if r := []rune(first); len(r) > 200 {
		first = string(r[:200]) + "…"
	}
	if first == "" {
		first = fmt.Sprintf("spyder ended with code %d", code)
	}
	return "The player didn't start. Spyder said: " + first
}

// MARK: Sessions

// playBook is this session's Play, or nil when Play is off for its device:
// a paired device must be named in play_devices.
func (l *session) playBook() *playBook {
	if l.user == nil {
		return l.labPlay
	}
	s := l.user.service
	if s == nil || s.play == nil || !l.user.dev.Chat {
		return nil
	}
	if s.play.target(l.user.dev.ID) == "" {
		return nil
	}
	return s.play
}

// writePlayGames writes the games into this device's chat database, or
// none when Play is off for it. The caller holds l.mu.
func (l *session) writePlayGames() error {
	if l.closed || l.chat == nil || !l.hasTable(l.chat, "play_game") || !l.hasTable(l.chat, "play_status") {
		return nil
	}
	book := l.playBook()
	var games []playGame
	problem, read := "", false
	if book != nil {
		games, problem, read = book.snapshot()
	}
	keep := make([]string, 0, len(games))
	for _, g := range games {
		keep = append(keep, g.Name)
	}
	return l.chat.dashboard(func(tx *sqlpipe.Tx) error {
		for _, g := range games {
			if err := tx.Exec(`INSERT INTO play_game (name, orientation) VALUES (?, ?)
 ON CONFLICT(name) DO UPDATE SET orientation = excluded.orientation WHERE play_game.orientation != excluded.orientation`, g.Name, g.Orientation); err != nil {
				return err
			}
		}
		if err := tx.Exec(`DELETE FROM play_game WHERE name NOT IN (SELECT value FROM json_each(?))`, encoded(keep)); err != nil {
			return err
		}
		if book == nil || !read {
			return tx.Exec(`DELETE FROM play_status`)
		}
		return tx.Exec(`INSERT INTO play_status (pk, problem, at) VALUES (1, ?, ?)
 ON CONFLICT(pk) DO UPDATE SET problem = excluded.problem, at = excluded.at WHERE play_status.problem != excluded.problem`, problem, time.Now().UnixMilli())
	})
}

// resumePlay settles what a process that has since stopped left: an answer
// still "starting" that this process is not starting was interrupted, and is
// told as such, never retried. It runs when a session opens and on every
// sync, so a pad that is only reading hears of it too.
func (l *session) resumePlay(book *playBook, now time.Time) error {
	if l.chat == nil || !l.hasTable(l.chat, "play_launch") {
		return nil
	}
	device := l.deviceID()
	var starting []string
	for r := range l.chat.db.Rows("SELECT request FROM play_launch WHERE state = 'starting'") {
		if err := r.Err(); err != nil {
			return err
		}
		starting = append(starting, r.Text(0))
	}
	for _, id := range starting {
		if book != nil {
			book.mu.Lock()
			inflight := book.inflight[device] == id || book.answers[device][id].State != ""
			book.mu.Unlock()
			if inflight {
				continue
			}
		}
		log.Printf("play: device %s request %q: interrupted", device, terminalLogName(id))
		if err := l.chat.db.Exec(`UPDATE play_launch SET state = 'failed', problem = ?, at = ? WHERE request = ? AND state = 'starting'`,
			"Jevons restarted while the player was starting. Tap again if no game is showing.", now.UnixMilli(), id); err != nil {
			return err
		}
	}
	return nil
}

// takePlayRequests answers the pad's requests that have no answer yet,
// each once. The caller holds l.mu.
func (l *session) takePlayRequests(now time.Time) error {
	if !l.hasDeviceColumns("play_request", "pk", "id", "game", "at") || !l.hasTable(l.chat, "play_launch") {
		return nil
	}
	book := l.playBook()
	device := l.deviceID()
	answered := map[string]string{}
	for r := range l.chat.db.Rows("SELECT request, state FROM play_launch") {
		if err := r.Err(); err != nil {
			return err
		}
		answered[r.Text(0)] = r.Text(1)
	}
	type request struct {
		id, game string
		at       int64
	}
	var asked []request
	present := map[string]bool{}
	for r := range l.device.db.Rows("SELECT id, game, at FROM play_request ORDER BY pk") {
		if err := r.Err(); err != nil {
			return err
		}
		q := request{id: r.Text(0), game: r.Text(1), at: r.Int64(2)}
		present[q.id] = true
		asked = append(asked, q)
	}
	for id := range answered {
		if !present[id] {
			if err := l.chat.db.Exec("DELETE FROM play_launch WHERE request = ?", id); err != nil {
				return err
			}
		}
	}
	answer := func(id, game string, o playOutcome) error {
		return l.chat.db.Exec(`INSERT INTO play_launch (request, game, state, problem, at) VALUES (?, ?, ?, ?, ?)
 ON CONFLICT(request) DO UPDATE SET state = excluded.state, problem = excluded.problem, at = excluded.at`, id, game, o.State, o.Problem, o.At)
	}
	if err := l.resumePlay(book, now); err != nil {
		return err
	}
	for _, q := range asked {
		if _, done := answered[q.id]; done {
			continue
		}
		problem := ""
		target := ""
		switch {
		case book == nil:
			problem = "Play is off for this device."
		case q.id == "" || len(q.id) > 128 || q.game == "" || len(q.game) > 128:
			problem = "The request was not understood."
		case now.Sub(time.UnixMilli(q.at)).Abs() > playFresh:
			problem = "That tap is too old to act on now. Tap again."
		case !book.has(q.game):
			problem = q.game + " isn't running on the Mac now. Start it there, then tap it here."
		default:
			target = book.target(device)
			book.mu.Lock()
			if other := book.inflight[device]; other != "" {
				problem = "A game is already starting on this device. Wait a moment."
			} else {
				book.inflight[device] = q.id
			}
			book.mu.Unlock()
		}
		if problem != "" {
			log.Printf("play: device %s game %q: refused: %s", device, terminalLogName(q.game), problem)
			if err := answer(q.id, q.game, playOutcome{State: "failed", Problem: problem, At: now.UnixMilli()}); err != nil {
				return err
			}
			continue
		}
		// The answer is the service's before spyder acts: a restart now
		// leaves it starting, which the next process tells as interrupted.
		if err := answer(q.id, q.game, playOutcome{State: "starting", At: now.UnixMilli()}); err != nil {
			book.mu.Lock()
			delete(book.inflight, device)
			book.mu.Unlock()
			return err
		}
		log.Printf("play: device %s (%s) game %q: starting", device, target, q.game)
		id, game := q.id, q.game
		if !book.life.start(func(life context.Context) { book.finishLaunch(life, device, target, id, game) }) {
			// The book is stopping: the service is closing. The answer stays
			// "starting", which the next process tells as interrupted.
			book.mu.Lock()
			delete(book.inflight, device)
			book.mu.Unlock()
		}
	}
	return l.writePlayAnswers(book)
}

// writePlayAnswers writes spyder's answers waiting for this device into its
// chat database. The caller holds l.mu.
func (l *session) writePlayAnswers(book *playBook) error {
	if book == nil || l.closed || l.chat == nil || !l.hasTable(l.chat, "play_launch") {
		return nil
	}
	device := l.deviceID()
	book.mu.Lock()
	waiting := book.answers[device]
	delete(book.answers, device)
	book.mu.Unlock()
	for id, o := range waiting {
		if err := l.chat.db.Exec(`UPDATE play_launch SET state = ?, problem = ?, at = ? WHERE request = ? AND state = 'starting'`, o.State, o.Problem, o.At, id); err != nil {
			book.mu.Lock()
			if book.answers[device] == nil {
				book.answers[device] = map[string]playOutcome{}
			}
			book.answers[device][id] = o
			book.mu.Unlock()
			return err
		}
	}
	return nil
}

// finishLaunch is spyder's part of one request, on the book's own goroutine
// (playBook.life): it starts the player, records the answer for the pad, and
// wakes the session to write it unless the book is stopping.
func (b *playBook) finishLaunch(life context.Context, device, target, id, game string) {
	ctx, cancel := context.WithTimeout(life, playTimeout)
	player, err := b.launch(ctx, target, game)
	cancel()
	o := playOutcome{State: "playing", At: time.Now().UnixMilli()}
	if err != nil {
		o = playOutcome{State: "failed", Problem: err.Error(), At: time.Now().UnixMilli()}
		log.Printf("play: device %s (%s) game %q: failed: %v", device, target, game, err)
	} else {
		log.Printf("play: device %s (%s) game %q: playing (%s)", device, target, game, player)
	}
	b.mu.Lock()
	delete(b.inflight, device)
	if b.answers[device] == nil {
		b.answers[device] = map[string]playOutcome{}
	}
	b.answers[device][id] = o
	wake := b.wake
	b.mu.Unlock()
	if wake != nil && life.Err() == nil {
		wake(device)
	}
}

// wakePlay writes the answers waiting for a device into its open session.
// With no session open they wait for the next.
func (s *Server) wakePlay(device string) {
	for l := range s.eachOpenSession() { // l.mu held, session open
		if l.user == nil || l.user.dev.ID != device {
			continue
		}
		if !l.closed {
			if err := l.writePlayAnswers(s.play); err != nil {
				log.Printf("play: %v", err)
			}
		}
	}
}

// sharePlay writes the games into every open session.
func (s *Server) sharePlay() {
	for l := range s.eachOpenSession() { // l.mu held, session open
		err := l.writePlayGames()
		if err != nil {
			log.Printf("play: %v", err)
		}
	}
}

// labPlayBook is a lab session's Play: JEVONS_LAB_PLAY_DEVICE names the lab
// device (by its spyder alias) the session stands for, and the games and
// launches are spyder's own. Unset: Play is off in the lab.
func labPlayBook(l *session) *playBook {
	device := os.Getenv("JEVONS_LAB_PLAY_DEVICE")
	if device == "" {
		return nil
	}
	book := newPlayBook(func(string) string { return device }, spyderCatalog, spyderLaunch)
	book.wake = func(string) {
		l.mu.Lock()
		defer l.mu.Unlock()
		if err := l.writePlayAnswers(book); err != nil {
			log.Printf("play: %v", err)
		}
	}
	book.share = func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if err := l.writePlayGames(); err != nil {
			log.Printf("play: %v", err)
		}
	}
	return book
}
