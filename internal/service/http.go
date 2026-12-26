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
	// stored is what the pad was last given of the service's store: where
	// the owner is, and what holds which card (presence.go, holds.go).
	stored given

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
	labPairing       string    // second synthetic pairing in a two-pad journey
	labOutage        time.Time // lab outage: nothing is answered before this (LabOutages)
	device, chat     *link
	listen           *listen
	retiredListens   []string // ids of listens a newer one replaced, newest last
	seen             map[string]any
	messages         []record
	briefRows        []record // projected messages plus nil for each unknown input
	messageGap       bool     // a failed read left a gap in the thread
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
	// commands is what the owner said that a pad took as a command, and
	// what Jevons answered, shared by their devices (commandnotes.go), with
	// the same two beside it.
	commands        *sharedCommandNotes
	commandsWritten int
	commandsChanged func()
	// parked is the drafts the owner set aside, shared by their devices
	// (parkeddrafts.go), with the same two beside it.
	parked        *sharedParkedDrafts
	parkedWritten int
	parkedChanged func()
	// replyImages is the pictures agents' replies name, shared by the
	// devices (replyimages.go); replySrcs those this pad's newest messages
	// name, newest first, and replyWritten what its chat database holds of
	// each.
	replyImages  *replyImageBook
	replySrcs    []string
	replyWritten map[string]string
	// replyOver is those named that are not drawn, newest first, and
	// replyRefused those that are not read.
	replyOver    []string
	replyRefused []string
	// messageImages is every picture the messages name, newest first;
	// cardImages and cardImagesRefused those the cards' words name.
	messageImages      []string
	messageImagesKnown bool
	cardImages         []string
	cardImagesRefused  []string
	// topicArt is the topics' pictures, shared by the devices
	// (topicart.go); artWritten what this pad's chat database holds, the
	// title hash by topic id.
	topicArt   *topicArtBook
	artWritten map[string]string
	// drawingProblems is what was already logged of topics' drawings
	// (topicdrawings.go), so each is said once.
	drawingProblems map[string]bool
	// cars is which paired devices the owner counts as cars, shared by
	// their devices (cars.go), with the same two beside it.
	cars        *sharedCars
	carsWritten int
	// voiceBudgetWritten is the version of the voice budgets last written
	// to this pad's chat database (voicebudget.go); capsWritten each
	// capability row as last written (voicefacts.go).
	voiceBudgetWritten int
	capsWritten        map[string]string
	// speaking is the speech requests of this pad Google is being asked for,
	// by request id (speakRequest).
	speaking map[string]bool
	// loggedOnce is the lines already logged about a row a device wrote
	// (logOnce), so a row read again is not logged again.
	loggedOnce     map[string]struct{}
	loggedOnceFull bool
	// aheadLogged counts, by kind, the rows logged as dated ahead of the
	// clock (aheadOfClock, maxAheadLogged).
	aheadLogged map[string]int
	carsChanged func()
	// callsChanged tells the sweep of calls that an ask said something.
	callsChanged func()
	// Last authenticated chat pull, including held reads. Device
	// facts may be unchanged for hours and Synced is persisted sparingly.
	lastChat time.Time
	// lastPadExchange is the last accepted chat or device sync request.
	lastPadExchange time.Time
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
	// gone is closed for a reader that holds none of the session's locks: the
	// voice paths must not wait on them (TestVoicePathsDoNotWaitOnTheSessionLock).
	// Set in Close together with closed, never cleared.
	gone atomic.Bool
	// focus is the topic the agent marked as under discussion (topics.json).
	focus string
	voice record
	threadWrite
	wroteVoice               string
	specialistWrites         map[string]*threadWrite
	refusedSpecialistChoices map[string]bool
	// sentTopics is what each of the owner's pad messages on the page said
	// of its topic as it was sent, by T3 message id (messagetopic.go); nil
	// until this run has read a page. topicFixes are the agent's
	// corrections from the topic file and topicNames its cards' names.
	// wroteTopics is what this run has written of each message_topic row.
	sentTopics  map[string]sentTopic
	topicFixes  map[string]*string
	topicNames  map[string]string
	wroteTopics map[string]string

	// ownerNewest is the T3 id of the owner's newest message on the page and
	// ownerNewestAt when it was sent (ms), "" and 0 when there is none or
	// this run has read no page (followCorrection).
	ownerNewest   string
	ownerNewestAt int64

	feed           *topicFeed
	topicRevision  uint64
	topicVersion   string
	topicChanged   bool
	observedWishes map[string]int64 // last complete snooze_wish read from this replica
	refusedPick    pick             // the last pick this session declined, logged once
	// padLogSeen is the newest pad_log row already relayed to the log;
	// padFaults counts repeats of each fault the pad reports.
	padLogSeen int64
	// exitLogAt is how far a lab, which has no persisted device, has logged exits (padexits.go).
	exitLogAt int64
	powerAt   int64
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
	// evidenceSeen is the latest dictation_message row copied to owner.db
	// (dictationevidence.go).
	evidenceSeen int64
	// removalSeen is the latest removal of a learned word read from this
	// replica, and learnedWritten the version of the learned words this
	// pad's chat database holds (recognition_learning.go).
	removalSeen    int64
	learnedWritten int
	padFaults      map[string]*padFault
	// wordsWritten and rememberedWritten are the versions of the owner's
	// words and settings this pad's chat database holds (ownerwords.go,
	// remembered.go), and lastDevice when the device last synced its facts.
	wordsWritten, rememberedWritten int
	// padSettingsKept is what this device's Settings held when the service
	// last kept it (padsettings.go): unchanged, it is not written again.
	padSettingsKept string
	lastDevice      time.Time
	// sendRetry is when a send that T3 did not take may be tried again,
	// by its message key.
	sendRetry map[string]sendRetry
	// checking is the Check status tap of each message being answered.
	checking map[string]int64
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
	// carWritten is the car facts' revision and problem already in this chat.
	carWritten string
	// carPlanWritten is the car plan's version already in this chat.
	carPlanWritten int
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
	// labDictating stands in for the Mac's dictation (`mac-dictation`).
	labDictating bool
	// labReplyText, when set (lab control "reply-text <file>"), is what the
	// lab answers each sent message with, in place of labReply's line: a
	// reply long enough to be spoken over (scripts/android_barge_journey.py).
	labReplyText string
	// labSpeech, when set (lab control "speech-file <file>"), is the clip the
	// lab's hosted voice answers with, in place of its short silence.
	labSpeech []byte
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
	// labTerminal is the lab's Open on Mac, which opens nothing (terminal.go).
	labTerminal *terminalBook
	// labMacOff is a journey's word that the lab pad may not open on the Mac.
	labMacOff bool
	// stepUpWritten is the version of the step-up book this pad's chat
	// database holds (stepup_wire.go). labStepUp is the lab's own book, and
	// labStepUpOff a journey's word that the lab pad is not listed.
	stepUpWritten int
	// outboundWritten is the version of the outbound book this pad's chat
	// database holds (outbound_wire.go).
	outboundWritten int
	labStepUp       *stepUpBook
	labStepUpOff    atomic.Bool
	// labPlay is the lab's Play (play.go), on spyder's own games and a lab
	// device named by JEVONS_LAB_PLAY_DEVICE; nil when that is unset.
	labPlay *playBook
	// labWake is the lab's closed-app wakes (wake.go), nil unless --wake-fcm or --wake-apns.
	labWake *wakeBook
}

// Close ends the session: its databases are closed and nothing may use them
// again. It is safe to call twice. Every use of a session from outside it
// takes one of its locks and then checks closed (lockOpen, eachOpenSession,
// pipe): closed is only written with all three held, so any one of them is
// enough to read it, and a request that held the session past this Close
// is answered 410 instead of reaching a handle that was freed.
func (l *session) Close() {
	// A lab session's own books run goroutines that write into this
	// session's databases and take its lock: they are stopped, and waited for,
	// before either is touched (background says why, and in what order).
	l.mu.Lock()
	labTerminal, labPlay := l.labTerminal, l.labPlay
	l.mu.Unlock()
	labTerminal.stop()
	labPlay.stop()
	l.deviceMu.Lock()
	defer l.deviceMu.Unlock()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.audio.Lock()
	defer l.audio.Unlock()
	if l.closed {
		return
	}
	l.closed = true
	l.gone.Store(true)
	// A pad that goes while its owner spoke holds nobody else's replies.
	if l.user != nil {
		if _, was := l.user.service.speakers.LoadAndDelete(l); was {
			go l.user.service.shareReplies()
		}
	}
	if l.forwardTimer != nil {
		l.forwardTimer.Stop()
	}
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

// lockOpen takes lock (one of the session's three) and says whether the
// session is still open. When it is not, the lock is released: the caller
// answers 410 (or does nothing) and never touches the session's databases.
func (l *session) lockOpen(lock *sync.Mutex) bool {
	lock.Lock()
	if l.closed {
		lock.Unlock()
		return false
	}
	return true
}

// lockDevice takes the session's device lock and then its lock, in the order
// a device exchange does, and says whether the session is still open; when it
// is not, both are released. unlockDevice releases both.
func (l *session) lockDevice() bool {
	l.deviceMu.Lock()
	if !l.lockOpen(&l.mu) {
		l.deviceMu.Unlock()
		return false
	}
	return true
}
func (l *session) unlockDevice() {
	l.mu.Unlock()
	l.deviceMu.Unlock()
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
	commands, _ := openCommandNotes("")
	parked, _ := openParkedDrafts("")
	replyImages := newReplyImageBook()
	cars, _ := openCars("")
	relay, key := os.Getenv("JEVONS_LAB_LOCATION_RELAY"), os.Getenv("JEVONS_LAB_LOCATION_KEY")
	location, _ := openLocation("", relay)
	l := &session{feed: &topicFeed{}, mux: mux, code: code, offline: offline, seen: map[string]any{}, order: order, reactions: reactions, commands: commands, parked: parked, replyImages: replyImages, cars: cars, location: location, locationRelay: relay, locationKey: key, bundle: b}
	replyImages.changed = func() {
		go func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			if err := l.writeReplyImages(); err != nil {
				log.Printf("reply images: %v", err)
			}
		}()
	}
	if l.chat, err = openChat(":memory:"); err != nil {
		l.Close()
		return nil, err
	}
	l.device = l.chat.deviceLink()
	if err = l.seed(); err != nil {
		l.Close()
		return nil, err
	}
	if err = l.publishServedBundle(b.Hash, time.Now().UnixMilli()); err != nil {
		l.Close()
		return nil, err
	}
	if l.labPlay = labPlayBook(l); l.labPlay != nil {
		l.labPlay.life.start(l.labPlay.watch)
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
			status := record{"app": "jevons", "version": "lab", "bundle_hash": l.bundle.Hash, "device": record{"id": "lab", "name": "Lab"}}
			if l.labWake.ready(r.Header.Get(clientHeader)) {
				status["remote_notifications"] = true
			}
			sendJSON(w, status)
		}
	})
	mux.HandleFunc("POST /v1/pipe/{kind}", l.pipe)
	mux.HandleFunc("GET /v1/pad/alert", l.labAlert)
	// The ref an alert wake for this topic would carry, for a journey that
	// delivers the push itself (scripts/ios_alert_wake_journey.py). A ref is
	// opaque and reads back only with the pad's token.
	mux.HandleFunc("GET /lab/alert-ref", func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		if l.labWake == nil {
			l.labWake = &wakeBook{}
		}
		book := l.labWake
		l.mu.Unlock()
		sendJSON(w, record{"ref": book.ref("lab", r.URL.Query().Get("topic"))})
	})
	mux.HandleFunc("POST /v1/voice/credential", l.credential)
	mux.HandleFunc("POST /v1/wifi/network", l.wifiNetwork)
	mux.HandleFunc("POST /v1/wifi/credential", l.wifiCredential)
	mux.HandleFunc("POST /v1/secrets/answer", l.secretAnswer)
	mux.HandleFunc("GET /lab/secrets", l.labSecretReport)
	mux.HandleFunc("GET /lab/stepup", l.labStepUpReport)
	mux.HandleFunc("GET /lab/applets", l.labAppletReport)
	mux.HandleFunc("POST /v1/location/create", l.locationCreate)
	mux.HandleFunc("POST /v1/voice/dictation", l.dictation)
	mux.HandleFunc("POST /v1/voice/context", l.dictationContext)
	mux.HandleFunc("GET /lab/provider/{mode}", l.labProvider)
	// The lab's closed-app wake report. It must stay this small: whether the
	// device registered, its platform, and the book's counters. It carries no
	// address, no alert content and no credential, and it is not
	// authenticated, so anything added here is added to every caller's view.
	mux.HandleFunc("GET /lab/wake", func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		report := l.labWakeReport()
		a, _, ok := l.readWakeAddress()
		l.mu.Unlock()
		report["registered"] = ok && a.valid()
		report["platform"] = a.Platform
		sendJSON(w, report)
	})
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
	kind := r.PathValue("kind")
	if kind == "sync" {
		l.sync(w, r, raw, replica)
		return
	}
	// Provider IO and conversation reads can take seconds. Neither is
	// allowed to stall a stop, cancel, or frame on the microphone link.
	// A session closed after the request found it (its device was revoked)
	// is gone: Close freed the handles a pipe uses.
	if !l.lockOpen(&l.audio) {
		w.WriteHeader(http.StatusGone)
		return
	}
	defer l.audio.Unlock()
	var p *link
	switch kind {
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
		if err := l.listen.advance(); err != nil {
			http.Error(w, "Sync failed", 500)
			return
		}
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(data)
}

// sync is the one address of a device's database (docs/sqlpipe-model.md, "The
// exchange"). A request says which channel it is about by who its messages
// speak for, and may be about both: the device's own tables are taken in
// first, under both of the session's locks, and its copy of the service's is
// then answered under the session's lock alone, which a held read lets go of.
func (l *session) sync(w http.ResponseWriter, r *http.Request, raw []byte, replica string) {
	up, down, err := unpackBoth(raw)
	if err != nil {
		http.Error(w, "Invalid sync batch", 400)
		return
	}
	tables, wait := r.Header.Get(tablesHeader), r.Header.Get(waitHeader)
	if tables == "" && len(up) > 0 {
		http.Error(w, "Missing table names", 400)
		return
	}
	var reply []byte
	if tables != "" {
		out, status, words := l.takeDevice(tableNames(tables), up, len(raw) == 0)
		if status != 0 {
			http.Error(w, words, status)
			return
		}
		reply = packFrom(reply, sqlpipe.RoleAsReplica, out)
		if wait == "" && len(down) == 0 {
			sendBatch(w, reply)
			return
		}
		wait = "" // what this request brought is answered now
	}
	if !l.lockOpen(&l.mu) {
		w.WriteHeader(http.StatusGone)
		return
	}
	defer l.mu.Unlock()
	// The conversation is written when it changes, not while a pad syncs,
	// so one pad's exchange never waits on T3 for the other.
	if l.user == nil {
		l.labPulls++
		if l.labRefusals > 0 {
			l.labRefusals--
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if len(down) == 0 {
			l.labEmpty++
		}
	}
	l.shareAPK()
	l.lastChat = time.Now()
	l.serveChat(w, r, down, wait, replica, reply)
}

func sendBatch(w http.ResponseWriter, data []byte) {
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(data)
}

// takeDevice takes in what the device says of its own tables, acts on it, and
// returns the answer, or the status and words to refuse it with. begin has the
// channel start over (a request with no body).
func (l *session) takeDevice(tables []string, msgs []sqlpipe.Message, begin bool) (out []sqlpipe.OutMessage, status int, words string) {
	// Closed after the request found it: its device was revoked.
	if !l.lockDevice() {
		return nil, http.StatusGone, "Gone"
	}
	var tickers []AppletCommand
	defer func() {
		if l.user == nil {
			for _, t := range tickers {
				if err := l.labTicker(t); err != nil {
					log.Printf("lab ticker: %v", err)
				}
			}
		}
		changed := l.topicChanged
		l.topicChanged = false
		l.unlockDevice()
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
	if l.user == nil {
		l.labDevice++
	}
	defer l.storeBrief()
	if l.user != nil {
		l.user.synced()
	}
	if err := l.device.claim(tables); err != nil {
		l.refusedClaim(err)
		return nil, http.StatusBadRequest, "Tables refused"
	}
	out, err := l.device.answer(msgs, begin)
	if err != nil {
		if errors.Is(err, errClaim) {
			l.refusedClaim(err)
		}
		return nil, http.StatusBadRequest, "Invalid sync batch"
	}
	if l.device.sink.State() == sqlpipe.ReplicaLive {
		if err := l.consume(); err != nil {
			return nil, http.StatusInternalServerError, "Sync failed"
		}
		tickers = l.tickerFacts()
	}
	l.lastPadExchange = time.Now()
	return out, 0, ""
}

// Only a live replica's otherwise-empty read may wait. Keep below the
// tunnel's idle budget and bound recovery from a silently broken path.
// The usual 30s server write deadline still applies to all other requests.
const chatHold = 90 * time.Second
const waitHeader = "X-Jevons-Wait"

// serveChat answers the device's copy of the service's tables, after what is
// already in reply. The caller holds l.mu.
func (l *session) serveChat(w http.ResponseWriter, r *http.Request, msgs []sqlpipe.Message, mode, replica string, reply []byte) {
	chat := l.chat
	// This request is the pad's word that the response before it arrived.
	l.chatAcknowledged(replica)
	watch := chat.watch
	watch.interrupt() // a new exchange supersedes a stranded connection
	hold := len(msgs) == 0 && (mode == "active" || mode == "background")
	if hold {
		if chat.replica != replica {
			w.WriteHeader(http.StatusGone)
			return
		}
		w.Header().Set(waitHeader, mode)
	} else if len(msgs) == 0 || slices.ContainsFunc(msgs, opensRound) {
		// A pad copies the tables it is told of, and one that has not been told
		// of them all can match no schema: whatever it opens with, tell it.
		w.Header().Set(tablesHeader, strings.Join(chat.tables, ","))
	}
	if chat.replica != replica {
		chat.protocol = 0
		chat.replica = replica
	}
	data, err := chat.answer(msgs, false)
	if err == nil {
		l.lastPadExchange = time.Now()
	}
	if hold && err == nil && len(data) == 0 {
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
		for err == nil && len(data) == 0 {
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
			data, err = chat.answer(nil, false)
			if expired || !time.Now().Before(deadline) {
				break
			}
		}
	}
	if err != nil {
		http.Error(w, "Invalid sync batch", 400)
		return
	}
	// What this response carries counts as the pad's only when its next
	// request says it arrived: a write that returns no error is not a
	// delivery, and a handshake round carries nothing (wake.go).
	l.chatDelivered(replica, time.Now())
	sendBatch(w, packFrom(reply, sqlpipe.RoleAsMaster, data))
}

// opensRound is whether a replica starts to converge with this message: a
// Hello, or what it holds, which one that has rows may say at once.
func opensRound(m sqlpipe.Message) bool {
	switch m.(type) {
	case sqlpipe.HelloMsg, sqlpipe.BucketHashesMsg:
		return true
	}
	return false
}

type threadWrite struct {
	// wrote is what this run has written of each message's row, by item id
	// (messages.go), for the thread wroteThread; wroteFacts the thread row
	// and wroteVoice the voice settings row.
	wrote                   map[string]string
	wroteThread, wroteFacts string
	// wroteRev is the number of the last change written to the rows;
	// idleSince when this run last saw idleThread's agent stop.
	wroteRev, idleSince int64
	idleThread          string
}
