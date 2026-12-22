// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/marcelocantos/jevons/internal/padmod"
	"github.com/marcelocantos/jevons/internal/trend"
	"github.com/marcelocantos/jevons/internal/voice"
	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

const tokenHeader = "X-Jevons-Pad-Token"
const replicaHeader = "X-Jevons-Replica"

// maxRetiredListens bounds the listen ids a session remembers as replaced:
// enough for any link a device left behind to still be refused.
const maxRetiredListens = 16

type session struct {
	reportedSettings             bool
	settingsTables, settingsRows int
	user                         *personal
	mux                          *http.ServeMux
	apkDir                       string
	apk                          androidBuild
	apkKnown, apkFailed          bool
	mu, audio                    sync.Mutex
	// Only this pad's device exchanges, forwarding timer and Close take
	// deviceMu, before mu. Chat reads and shared projections need only mu.
	deviceMu         sync.Mutex
	code, token      string
	offline, refused bool
	labPairing       string // second synthetic pairing in a two-pad journey
	device, chat     *link
	listen           *listen
	retiredListens   []string // ids of listens a newer one replaced, newest last
	seen             map[string]any
	messages         []record
	onScreen         map[string]string // the text each reply had when voice.OnScreen was said for it (spokenWordsWhy)
	briefRows        []record          // projected messages plus nil for each unknown input
	messageGap       bool              // a failed read left a gap in the thread
	topics           []record
	known            map[string]string
	questions        map[string]questionSet
	asking           map[string]bool
	version          int
	// order is the topic order shared by the owner's devices (topicorder.go);
	// orderWritten the version of it this pad's chat database holds.
	order        *topicOrder
	orderWritten int
	// orderChanged has the shared order written to every other device's
	// chat database (Server.shareTopicOrder); nil in the lab.
	orderChanged func()
	// reactions is the emoji on each message and the recently used emoji,
	// shared by the owner's devices (reactions.go). reactionsWritten is the
	// version this pad's chat database holds. reactionsChanged writes that
	// version to every other device; nil in the lab.
	reactions        *sharedReactions
	reactionsWritten int
	reactionsChanged func()
	// cars is which paired devices the owner counts as cars, shared by
	// their devices (cars.go), with the same two beside it.
	cars        *sharedCars
	carsWritten int
	carsChanged func()
	// Last authenticated chat pull, including held reads. Device
	// facts may be unchanged for hours and Synced is persisted sparingly.
	lastChat time.Time
	// location is the owner's live location shares, shown on every device
	// (location.go). locationWritten is the version this pad's chat
	// database holds. locationChanged writes that version to every other
	// device; nil in the lab.
	location        *sharedLocation
	locationWritten int
	locationChanged func()
	// Lab mint: the loopback relay and its disposable create key. Empty
	// on a lab that is not exercising a share.
	locationRelay, locationKey string
	// forwardTimer holds waiting words when device exchanges stop.
	forwardTimer *time.Timer
	closed       bool
	// focus is the topic the agent marked as under discussion (topics.json).
	focus string
	voice record
	// wrote is what this run has written of each message's row, by item id
	// (messages.go), for the thread wroteThread; wroteFacts the thread row
	// and wroteVoice the voice settings row.
	wrote                               map[string]string
	wroteThread, wroteFacts, wroteVoice string
	// wroteRev is the number of the last change written to the rows;
	// idleSince when this run last saw idleThread's agent stop.
	wroteRev, idleSince int64
	idleThread          string
	feed                *topicFeed
	topicRevision       uint64
	topicVersion        string
	topicChanged        bool
	observedWishes      map[string]int64 // last complete snooze_wish read from this replica
	refusedPick         pick             // the last pick this session declined, logged once
	// padLogSeen is the newest pad_log row already relayed to the log;
	// padFaults counts repeats of each fault the pad reports.
	padLogSeen int64
	powerAt    int64
	// The last device schema observed on a live replica, independent of
	// which bundle the pad reported before or after the schema change.
	observedSchema sqlpipe.SchemaVersion
	deviceColumns  map[string]map[string]bool
	// dictationSeen is the newest timed dictation row already logged.
	dictationSeen int64
	// dictationEnded is the newest ended dictation row already logged.
	dictationEnded int64
	// correctionSeen is the latest composer correction read from this replica.
	correctionSeen int64
	// removalSeen is the latest removal of a learned word read from this
	// replica, and learnedWritten the version of the learned words this
	// pad's chat database holds (recognition_learning.go).
	removalSeen    int64
	learnedWritten int
	padFaults      map[string]*padFault
	// wordsWritten and rememberedWritten are the versions of the owner's
	// words and settings this pad's chat database holds (ownerwords.go,
	// remembered.go). editsAsked is the new wordings the device last asked
	// for, by name, and lastDevice when it last synced its facts.
	wordsWritten, rememberedWritten int
	editsAsked                      map[string]bool
	lastDevice                      time.Time
	// sendRetry is when a send that T3 did not take may be tried again,
	// by its message key.
	sendRetry map[string]sendRetry
	// live is the lab's real voice providers (UseLiveVoice); nil for a
	// paired device's session and for a lab without them.
	live *Server
	// hearing: the lab's own recogniser, keeping what it is sent (RecordVoice).
	hearing *labHearing
	// relayOnly: the lab refuses direct voice credentials (RelayVoiceOnly).
	relayOnly bool
	// trend counts the owner's usage over the year (usagetrend.go);
	// trendWritten names the counts this pad's chat database holds.
	trend        *trend.Collector
	trendWritten string
	// planUsageWritten is the limits feed state already in this chat.
	planUsageWritten string
	// machineWritten is the revision of Loadmon's status already in this chat.
	machineWritten int64
	// refuseVoice: the lab's own provider refuses the socket or the start
	// (RefuseVoice).
	refuseVoice string
	// slowVoice: the lab answers a dictation's own credential, and its
	// provider refuses a start, this late (SlowVoice).
	slowVoice time.Duration
	// labSelected is the lab device's selected topic; a paired device's is
	// in its settings.
	labSelected string
	// bundle is what GET /v1/pad/bundle returns. The lab replaces it on
	// publish; a paired device's session does not serve the bytes itself.
	bundle padmod.Bundle
	// Only the isolated lab has a deliberately unfinished HTTP response.
	lastBundle                                  [3]string
	labPause                                    chan struct{}
	labBlocked, labDownloads, labPulls          int
	labEmpty, labStatus, labDevice, labRenewals int
	labRefusals                                 int
	labUnpairedDownload                         bool
	labCheckpoint                               string
	labCorrupt                                  string
	labPractice                                 practiceBook
	labApplets                                  *appletBook
	// labShown is the lab's conversation when a journey has changed it, and
	// labOthers the messages of those not shown (Control, thread).
	labShown  string
	labOthers map[string][]record
	// labHeldReply names the conversation whose synthetic reply a journey
	// will finish after switching away (Control, hold-reply).
	labHeldReply string
	// pictureDir holds image bytes by their SHA-256. pictureTemp is a lab
	// directory this session created, removed when the session closes.
	pictureDir  string
	pictureTemp bool
	// brief is what the recogniser is told when a dictation starts,
	// relayed or direct (recognition.go): kept by every request under mu
	// and read without it. briefFrom is what it was made from.
	brief            atomic.Pointer[voice.Brief]
	briefFrom        briefInputs
	recognitionStart atomic.Pointer[recognitionStart]
	// secrets is the secret prompts shown on this pad (secretcards.go): the
	// service's, or the lab's own; nil when off. secretsWritten is the
	// version this pad's chat database holds.
	secrets        *secretBook
	secretsWritten int
	// labT3Secrets is the lab's stand-in for T3's secret prompts.
	labT3Secrets *labSecrets
}

func (l *session) Close() {
	l.deviceMu.Lock()
	defer l.deviceMu.Unlock()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	if l.forwardTimer != nil {
		l.forwardTimer.Stop()
	}
	l.audio.Lock()
	defer l.audio.Unlock()
	l.device.close()
	l.chat.close()
	l.listen.close()
	l.listen = nil
	if l.labPractice.db != nil {
		_ = l.labPractice.db.Close()
		l.labPractice.db = nil
	}
	if l.labApplets != nil {
		_ = l.labApplets.close()
		l.labApplets = nil
	}
	if l.pictureTemp && l.pictureDir != "" {
		_ = os.RemoveAll(l.pictureDir)
	}
}

func NewLab(code string, offline bool) (*session, error) {
	if !regexp.MustCompile("^[A-Z]{8}$").MatchString(code) {
		return nil, errors.New("lab expects eight uppercase letters")
	}
	b, err := padmod.Load()
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	order, _ := openTopicOrder("")
	reactions, _ := openReactions("")
	cars, _ := openCars("")
	relay, key := os.Getenv("JEVONS_LAB_LOCATION_RELAY"), os.Getenv("JEVONS_LAB_LOCATION_KEY")
	location, _ := openLocation("", relay)
	l := &session{feed: &topicFeed{}, mux: mux, code: code, offline: offline, seen: map[string]any{}, order: order, reactions: reactions, cars: cars, location: location, locationRelay: relay, locationKey: key, bundle: b}
	if l.device, err = openLink(":memory:", deviceDDL, false); err != nil {
		return nil, err
	}
	if l.chat, err = openLink(":memory:", chatDDL, true); err != nil {
		l.Close()
		return nil, err
	}
	if err = l.seed(); err != nil {
		l.Close()
		return nil, err
	}
	if err = l.publishServedBundle(b.Hash, time.Now().UnixMilli()); err != nil {
		l.Close()
		return nil, err
	}
	mux.HandleFunc("GET /v1/pad/bundle", func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		fail := l.offline
		l.offline = false
		current := l.bundle
		pause, corrupt := l.labPause, l.labCorrupt
		l.labDownloads++
		if l.token == "" || subtle.ConstantTimeCompare([]byte(l.token), []byte(r.Header.Get(tokenHeader))) != 1 {
			l.labUnpairedDownload = true
		}
		l.mu.Unlock()
		if pause != nil {
			// Put a partial response on the wire, then leave the connection open.
			w.Header().Set("Content-Type", "application/json")
			body, err := json.Marshal(current)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			_, _ = w.Write(body[:len(body)/2])
			w.(http.Flusher).Flush()
			l.mu.Lock()
			l.labBlocked++
			l.mu.Unlock()
			select {
			case <-pause:
			case <-r.Context().Done():
			}
			l.mu.Lock()
			l.labBlocked--
			l.mu.Unlock()
			_, _ = w.Write(body[len(body)/2:])
			return
		}
		switch corrupt {
		case "oversize":
			// Valid JSON, sent without Content-Length. A streaming reader
			// must stop at its own limit, even with an otherwise valid hash.
			w.Header().Set("Content-Type", "application/json")
			padding := strings.Repeat(" ", 64<<10)
			for range 64 {
				if _, err := io.WriteString(w, padding); err != nil {
					return
				}
			}
		case "deep":
			sendJSON(w, record{"hash": current.Hash, "entry": current.Entry, "modules": current.Modules,
				"extra": json.RawMessage(strings.Repeat("[", 40) + "0" + strings.Repeat("]", 40))})
			return
		case "label":
			current.Hash = strings.Repeat("0", 64)
		case "manifest":
			current.Modules = maps.Clone(current.Modules)
			current.Modules["jevons"] += "\n-- incomplete manifest"
		case "identity":
			current.Modules = maps.Clone(current.Modules)
			current.Modules["bundle_hash"] = "return 'unverified'"
		}
		if fail {
			http.Error(w, "Offline", 503)
			return
		}
		if r.URL.Query().Get("since") == current.Hash {
			w.WriteHeader(204)
			return
		}
		sendJSON(w, current)
	})
	mux.HandleFunc("GET /lab/bundle-state", func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		defer l.mu.Unlock()
		a := l.bundleAccount()
		gaps := int64(-1)
		for row := range l.device.db.Rows("SELECT count(*) FROM pad_state WHERE key GLOB 'bundle_gap/*'") {
			if row.Err() == nil {
				gaps = row.Int64(0)
			}
		}
		sendJSON(w, record{
			"gaps":   gaps,
			"served": a.Served, "running": a.Running, "kind": a.Kind, "reason": a.Reason,
			"count": a.Count, "stage": a.Stage, "module": a.Module, "error": a.Error, "at": a.At, "gap_at": a.GapAt, "until": a.Until,
			"paired": l.token != "", "unpaired_download": l.labUnpairedDownload,
			"waiting": l.chat.watch.waiting != nil, "background": l.chat.watch.background,
			"refusals": l.labRefusals, "renewals": l.labRenewals, "last_pull": l.lastChat.UnixMilli(),
			"empty": l.labEmpty, "status_reads": l.labStatus, "device": l.labDevice,
			"pulls": l.labPulls, "downloads": l.labDownloads, "blocked": l.labBlocked,
			"status": a.status(), "silent": a.silent(),
		})
	})
	mux.HandleFunc("POST /v1/pad/pair", l.pair)
	mux.HandleFunc("GET /v1/thread/attachment", func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		ok := l.allow(w, r)
		l.mu.Unlock()
		if ok {
			l.serveAttachment(w, r)
		}
	})
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.allow(w, r) {
			l.labStatus++
			sendJSON(w, record{"app": "jevons", "version": "lab", "bundle_hash": l.bundle.Hash, "device": record{"id": "lab", "name": "Lab"}})
		}
	})
	mux.HandleFunc("POST /v1/pipe/{kind}", l.pipe)
	mux.HandleFunc("POST /v1/voice/credential", l.credential)
	mux.HandleFunc("POST /v1/wifi/network", l.wifiNetwork)
	mux.HandleFunc("POST /v1/wifi/credential", l.wifiCredential)
	mux.HandleFunc("POST /v1/secrets/answer", l.secretAnswer)
	mux.HandleFunc("GET /lab/secrets", l.labSecretReport)
	mux.HandleFunc("GET /lab/applets", l.labAppletReport)
	mux.HandleFunc("POST /v1/location/create", l.locationCreate)
	mux.HandleFunc("POST /v1/voice/dictation", l.dictation)
	mux.HandleFunc("POST /v1/voice/context", l.dictationContext)
	mux.HandleFunc("GET /lab/provider/{mode}", l.labProvider)
	return l, nil
}
func (l *session) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	l.mux.ServeHTTP(w, r)
}

type record = map[string]any

func sendJSON(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(data)
}
func (l *session) allow(w http.ResponseWriter, r *http.Request) bool {
	if l.token == "" || subtle.ConstantTimeCompare([]byte(l.token), []byte(r.Header.Get(tokenHeader))) != 1 {
		w.WriteHeader(401)
		return false
	}
	return true
}
func (l *session) pair(w http.ResponseWriter, r *http.Request) {
	var p struct{ Code, Name, Pad string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&p) != nil {
		w.WriteHeader(400)
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.code == "" || strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(p.Code)) != l.code {
		w.WriteHeader(403)
		return
	}
	l.code = ""
	l.token = rand.Text()
	if p.Name == "" {
		p.Name = "Lab"
	}
	sendJSON(w, record{"token": l.token, "bundle_hash": l.bundle.Hash, "device": record{"id": "lab", "name": p.Name}})
}
func (l *session) pipe(w http.ResponseWriter, r *http.Request) {
	if l.user == nil {
		l.mu.Lock()
		ok := l.allow(w, r)
		l.mu.Unlock()
		if !ok {
			return
		}
	}
	replica := r.Header.Get(replicaHeader)
	if len(replica) == 0 || len(replica) > 128 {
		http.Error(w, "Missing replica", 400)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 20<<20))
	if err != nil {
		w.WriteHeader(413)
		return
	}
	// Provider IO and conversation reads can take seconds. Neither is
	// allowed to stall a stop, cancel, or frame on the microphone link.
	kind := r.PathValue("kind")
	if kind == "device" {
		l.deviceMu.Lock()
	}
	lock := &l.mu
	if kind == "mic" || kind == "words" {
		lock = &l.audio
	}
	var tickers []AppletCommand
	lock.Lock()
	defer func() {
		if l.user == nil {
			for _, t := range tickers {
				if err := l.labTicker(t); err != nil {
					log.Printf("lab ticker: %v", err)
				}
			}
		}
		changed := kind == "device" && l.topicChanged
		if changed {
			l.topicChanged = false
		}
		lock.Unlock()
		if kind == "device" {
			l.deviceMu.Unlock()
		}
		// Never hold two session locks. Finish the projection before returning
		// the device exchange so a single pull on another pad sees the change.
		if l.user != nil {
			for _, t := range tickers {
				if _, err := l.user.service.changeApplet(t); err != nil {
					log.Printf("ticker: %v", err)
				}
			}
		}
		if changed && l.user != nil {
			l.user.service.shareTopics()
		}
	}()
	if kind == "chat" {
		// The conversation is written when it changes, not while a pad syncs,
		// so one pad's exchange never waits on T3 for the other.
		if l.user == nil {
			l.labPulls++
			if l.labRefusals > 0 {
				l.labRefusals--
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if len(raw) == 0 {
				l.labEmpty++
			}
		}
		l.shareAPK()
		l.lastChat = time.Now()
		l.serveChat(w, r, raw, replica)
		return
	}
	if kind == "device" {
		if l.user == nil {
			l.labDevice++
		}
		defer l.storeBrief()
		if l.user != nil {
			l.user.synced()
		}
	}
	var p *link
	switch kind {
	case "device":
		p = l.device
	case "mic", "words":
		if l.listen == nil || l.listen.id != replica {
			// A device runs one listen at a time and opens a new one only
			// after leaving the last (HostedSpeech.listen closes it first),
			// so a new id is the device's current listen and ends the one
			// before. Refusing it while the old one was still fresh left the
			// owner's hands-free on the Fold with "Can't reach recognition"
			// for 15 s after every listen the pad stopped and then dropped
			// without a cancel (2026-12-22, 18h28 to 18h57). A late request
			// from a listen already left is refused, so it can never take
			// the slot back from the one that replaced it.
			if slices.Contains(l.retiredListens, replica) {
				w.WriteHeader(http.StatusGone)
				return
			}
			next, err := newListen(replica)
			if err != nil {
				w.WriteHeader(500)
				return
			}
			if l.listen != nil {
				if !l.listen.done {
					log.Printf("voice: device %s started a new listen; the one before, never ended, is closed", l.deviceID())
				}
				l.retiredListens = append(l.retiredListens, l.listen.id)
				if n := len(l.retiredListens); n > maxRetiredListens {
					l.retiredListens = l.retiredListens[n-maxRetiredListens:]
				}
			}
			l.listen.close()
			next.backend = l.backend()
			next.session = l
			l.listen = next
		}
		s := l.listen
		s.last = time.Now()
		if s.expire != nil {
			s.expire.Stop()
		}
		s.expire = time.AfterFunc(30*time.Second, func() {
			l.audio.Lock()
			defer l.audio.Unlock()
			if l.listen == s && time.Since(s.last) >= 30*time.Second {
				s.close()
				l.listen = nil
			}
		})
		p = s.mic
		if kind == "words" {
			if err := s.drain(); err != nil {
				w.WriteHeader(500)
				return
			}
			p = s.words
		}
	default:
		w.WriteHeader(404)
		return
	}
	data, err := p.exchange(raw)
	if err != nil {
		http.Error(w, "Invalid sync batch", 400)
		return
	}
	if p.sink != nil && p.sink.State() == sqlpipe.ReplicaLive {
		if p == l.device {
			err = l.consume()
			if err == nil {
				tickers = l.tickerFacts()
			}
		} else {
			err = l.listen.advance()
		}
		if err != nil {
			http.Error(w, "Sync failed", 500)
			return
		}
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(data)
}

// Only a live replica's otherwise-empty read may wait. Keep below the
// tunnel's idle budget and bound recovery from a silently broken path.
// The usual 30s server write deadline still applies to all other requests.
const chatHold = 90 * time.Second
const waitHeader = "X-Jevons-Wait"

func (l *session) serveChat(w http.ResponseWriter, r *http.Request, raw []byte, replica string) {
	chat := l.chat
	if l.closed {
		w.WriteHeader(http.StatusGone)
		return
	}
	watch := chat.watch
	watch.interrupt() // a new exchange supersedes a stranded connection
	mode := r.Header.Get(waitHeader)
	hold := len(raw) == 0 && (mode == "active" || mode == "background")
	if hold {
		if chat.replica != replica {
			w.WriteHeader(http.StatusGone)
			return
		}
		w.Header().Set(waitHeader, mode)
	}
	chat.replica = replica
	data, err := chat.exchange(raw)
	if hold && err == nil && len(data) == 4 {
		deadline := time.Now().Add(chatHold)
		if e := http.NewResponseController(w).SetWriteDeadline(deadline.Add(15 * time.Second)); e != nil && !errors.Is(e, http.ErrNotSupported) {
			http.Error(w, "Cannot hold chat", 503)
			return
		}
		signal := make(chan struct{}, 1)
		watch.waiting, watch.background = signal, mode == "background"
		defer func() {
			if watch.waiting == signal {
				watch.waiting = nil
				watch.background = false
			}
		}()
		// install_pad atomically switches a file outside this process.
		// While Android waits, discover that change on the Mac alone.
		// Only a changed publication writes the master and wakes the pad.
		var publication <-chan time.Time
		if l.apkDir != "" && r.Header.Get(clientHeader) == "android" {
			check := time.NewTicker(5 * time.Second)
			defer check.Stop()
			publication = check.C
		}
		timer := time.NewTimer(time.Until(deadline))
		defer timer.Stop()
		for err == nil && len(data) == 4 {
			l.mu.Unlock()
			expired, checkAPK := false, false
			select {
			case <-r.Context().Done():
			case <-signal:
			case <-publication:
				checkAPK = true
			case <-timer.C:
				expired = true
			}
			l.mu.Lock()
			if r.Context().Err() != nil {
				return
			}
			if l.closed || watch.waiting != signal {
				w.WriteHeader(http.StatusGone)
				return
			}
			if checkAPK {
				l.shareAPK()
				continue
			}
			// A grant may have changed during the wait. Recheck it before
			// consuming changes, using exactly the initial access rules.
			if l.user != nil {
				dev, status := l.user.service.paired(r)
				if status != 0 {
					w.WriteHeader(status)
					return
				}
				if !dev.Chat || dev.ID != l.user.dev.ID {
					w.WriteHeader(403)
					return
				}
			} else if !l.allow(w, r) {
				return
			}
			if expired && l.user == nil {
				l.labRenewals++
			}
			data, err = chat.exchange(nil)
			if expired || !time.Now().Before(deadline) {
				break
			}
		}
	}
	if err != nil {
		http.Error(w, "Invalid sync batch", 400)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(data)
}
