// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
	"github.com/marcelocantos/jevons/internal/padmod"
	"github.com/marcelocantos/jevons/internal/trend"
	"github.com/marcelocantos/jevons/internal/voice"
	"github.com/marcelocantos/sqlpipe/go/sqlpipe"
)

type Config struct {
	Thread     string                  `json:"thread"`
	Connection conversation.Credential `json:"connection"`
	Soniox     string                  `json:"soniox"`
	Speech     string                  `json:"speech"`
	// (daily_seconds, monthly_characters and daily_characters are ignored:
	// the month's voice budgets replaced them, voicebudget.go.)
	// Topics is an absolute path to a topics file kept outside this
	// directory, read in place so there is one copy. Empty means the
	// private topics.json here.
	Topics string `json:"topics,omitempty"`
	// SonioxInKeychain reads the Soniox key from the login keychain
	// (service com.canticode.jevons.soniox, account soniox) instead of soniox.
	SonioxInKeychain bool `json:"soniox_keychain,omitempty"`
	// SpeechInKeychain reads the Google speech key from the login keychain
	// (service com.canticode.jevons.speech, account google) instead of speech.
	SpeechInKeychain bool `json:"speech_keychain,omitempty"`
	// TailnetPairing, when set, pairs the listed tailnet nodes without a code.
	TailnetPairing TailnetPairing `json:"tailnet_pairing,omitempty"`
	// LocationRelay is the origin of the public host of live location
	// shares (relay/, docs/design/live-location.md), such as
	// https://share-relay.example.workers.dev. It is the only host this
	// service asks to stop a share. Empty: it asks none, and a stop
	// reaches the host through the device that started the share.
	LocationRelay string `json:"location_relay,omitempty"`
	// LocationDevice pins unattended Note to Self requests to a pairing,
	// never to a device-supplied name. Empty disables unattended starts.
	LocationDevice string `json:"location_device,omitempty"`
	// NearHomeName is how the near-home note names the owner ("<name> is
	// about 5 minutes from home."), the words the Signal sender holds.
	// Empty: "I am about 5 minutes from home."
	NearHomeName string `json:"near_home_name,omitempty"`
	// Otherapp is the origin of the Otherapp daemon on this Mac, asked
	// one thing: whether the owner drew on a topic's drawing
	// (topicdrawings.go, docs/design/topic-drawings.md). Empty: where
	// ~/.otherapp/daemon.json says it listens. "off": it is never asked.
	Otherapp string `json:"otherapp,omitempty"`
	// TerminalDevices are the pairings (by pairing ID, never a name) whose
	// tap may open a topic's command in a Terminal window on this Mac
	// (terminal.go, docs/design/open-on-mac.md). Empty: Open on Mac is off.
	TerminalDevices []string `json:"terminal_devices,omitempty"`
	// WifiDevices are the pairings (by pairing ID, never a name) that may be
	// told the home Wi-Fi's name and passphrase (wifi.go). A pad token is
	// otherwise enough to take it: the headers a request carries to prove its
	// host are only what it says of itself. Empty: no device is given them.
	WifiDevices []string `json:"wifi_devices,omitempty"`
	// RevokeDevices are the pairings (by pairing ID, never a name) that are
	// shown the paired devices and may end another's pairing from their own
	// screen (revokerequests.go). A lost device is cut off at once from the
	// other one. Empty: no device can; the Mac's `jevons revoke` always can.
	RevokeDevices []string `json:"revoke_devices,omitempty"`
	// StepUpDevices are the pairings (by pairing ID, never a name) whose
	// fingerprint may approve an especially unsafe action (stepup.go,
	// docs/design/step-up.md). Empty: nothing can be approved, so a gated
	// action is refused and Run on Mac only types.
	StepUpDevices []string `json:"step_up_devices,omitempty"`
	// StepUpApp says which Android app's step-up keys are taken: its package
	// name and the SHA-256 (hex) of each certificate that may sign it. A
	// device's key attestation names the app that made the key
	// (stepup_attest.go). Without it no Android device enrols.
	StepUpApp struct {
		Package string   `json:"package,omitempty"`
		Signers []string `json:"signers,omitempty"`
	} `json:"step_up_app,omitzero"`
	// PlayDevices maps a pairing (by pairing ID, never a name) to the spyder
	// device it is, by spyder's alias for it, such as "Fold": a pad named
	// here lists the games spyder streams and can start one on itself
	// (play.go, docs/design/play.md). Empty: Play is off.
	PlayDevices map[string]string `json:"play_devices,omitempty"`
	// AppAccounts says whose account each outside app's links open in, by
	// app: {"gmail": "name@example.com"} (applinks.go,
	// docs/design/app-links.md). A link itself carries ids only. Without an
	// entry, that app's links open on the web where the app needs to be told
	// the account.
	AppAccounts map[string]string `json:"app_accounts,omitempty"`
	// TeslaPipe is the origin of the Fly app that receives the cars' Fleet
	// Telemetry, such as https://example.fly.dev (teslacar.go,
	// docs/design/tesla.md). Its bearer token is in the login keychain
	// (service com.canticode.jevons.tesla, account car-pipe). Empty: no car
	// facts.
	TeslaPipe string `json:"tesla_pipe,omitempty"`
	// The keychain items that wake a device whose app is closed (wake.go,
	// wake_provider.go, docs/design/wake.md). None named: no wakes.
	wakeKeys
	// Commentary sends what the owner says while playing a development
	// build of a game to the thread that works on it (commentary.go,
	// docs/design/commentary.md). Empty: commentary is off.
	Commentary CommentaryConfig `json:"commentary,omitempty"`
	// ReviewCards shows how spyder's open app reviews stand, a card each
	// (reviewcards.go, docs/design/review-mode.md). Off unless asked for.
	ReviewCards ReviewCardsConfig `json:"review_cards,omitzero"`
}

type Server struct {
	// store is the service's store: where the owner is, the cards' wake
	// requests and the holds that follow, which its consumers subscribe to
	// (presence.go, holds.go). presenceFailed is the standing fault of a
	// presence source's write to it (faultOnce).
	store                *factStore
	presenceFailed       fault
	presenceExpiryFailed fault
	// presencePoll is how often the Mac is asked; zero is macPresencePoll.
	// A test sets it before UseMacPresence.
	presencePoll time.Duration

	specialistPages sync.Map // T3 thread id to immutable *threadView
	// bundles tells the owner about a pad that keeps declining the interface
	// being served (bundlewatch.go).
	bundles     *bundleWatch
	bundlesOnce sync.Once
	// wake is closed-app wakes (wake.go); idle unless jevons.json names a credential.
	wake wakeBook
	// padAbsence is how long a device may stay silent before its waiting
	// words are held (forward.go); zero is defaultPadAbsence. A test that
	// must not race this clock sets it before the first exchange.
	padAbsence time.Duration
	// t3 is whether T3 answers sends, logged once per change (actions.go).
	t3         t3Health
	recognizer interface {
		Open(context.Context, string, voice.Brief) (voice.Stream, error)
	}
	voicePace voicePacing // set by a test before the first listen
	// granter mints direct recognition credentials (credential.go); tests replace it.
	granter granter
	// speaker synthesizes Google speech the Mac asks for (voicebudget.go,
	// relaySpeech); nil is Google itself. Tests replace it.
	speaker interface {
		Synthesize(ctx context.Context, req *voice.Request, w io.Writer) error
	}
	grants grantBook
	// warmKeys are the recognition keys kept ready on the Mac (warm.go).
	warmKeys warmBook
	registry Registry
	config   Config
	mux      *http.ServeMux
	mu       sync.Mutex
	sessions map[string]*session
	// vouched are the devices that authenticated here with a token (paired):
	// when one stops being paired it was revoked (revoke.go). A stand-in
	// device a test gives a session was never paired and is never dropped.
	vouched sync.Map // device id → true
	// revoked are the devices that were paired and are not now (tombstones,
	// set by dropRevoked, never cleared: a pairing's id is never reused). No
	// session and no conversation file is made for one again, by a request
	// that was already in flight when the revoke landed or by a list read
	// before it (sessionFor, openChatMaster).
	revoked sync.Map // device id → true
	// sweepFailed is whether the last revoke sweep could not read the
	// registry (it is logged on the change, not every pass).
	sweepFailed fault
	// wakeFailed, topicsFailed and topicDevicesFailed are the same for the
	// wake check, the offline topics' projection and the look at the registry
	// file that decides when to project (faultOnce).
	wakeFailed, topicsFailed, topicDevicesFailed fault
	revokeNudge                                  chan struct{}
	topics                                       *topicFeed
	page                                         atomic.Pointer[threadView]
	stopTopics                                   context.CancelFunc
	stopWatching                                 context.CancelFunc
	watchers                                     sync.WaitGroup
	// callsPending: an ask may be owed its card (watchCalls).
	callsPending atomic.Bool
	meter        sync.Mutex
	// told is what has been logged about the usage book (meterLog); meter
	// guards it.
	told               meterLog
	history            sync.RWMutex
	receipts           map[string]receipt
	byID               map[string]receipt
	specialistReceipts map[string]map[string]receipt // by thread, then by T3 message ID
	submission         sync.Mutex
	// submissionCallLimit stays zero unless a test parks this instance's
	// T3 call until a competing exchange finishes.
	submissionCallLimit atomic.Int64
	// redeliver paces the tries of each message T3 has not answered
	// (redeliver.go); submission guards it.
	redeliver map[string]sendRetry
	// ownerDB is the service's own record of what the owner said and chose
	// on their devices (owner.sql): words and remembered are its tables.
	practice practiceBook
	ownerDB  *sqlpipe.Database
	// evidence is what the recogniser wrote beside what the owner sent
	// (dictationevidence.go), in owner.db.
	evidence   *dictationEvidence
	words      *ownerWords
	remembered *rememberedFacts
	// nicknames is what the owner calls people, over the same facts, and
	// nicknameTerms their words for the recogniser.
	nicknames     *nicknames
	nicknameTerms atomic.Pointer[[]string]
	// globalSettingsKept is the version of remembered last written to the
	// shared settings' file (padsettings.go); remembered's lock guards it.
	globalSettingsKept int
	// pictures is this conversation's staged and sent images (picturesend.go).
	pictures *pictureBook
	// pictureSlots is one send of each owner message. pictureMu guards the map.
	pictureSlots      map[string]*pictureSlot
	pictureMu         sync.Mutex
	beforePictureLock func(*sync.Mutex) // observes the chosen slot in a test
	answers           answerBook
	// order is the topic order the owner's devices share (topicorder.go).
	order *topicOrder
	// reactions is the emoji on each message, and the emoji the owner
	// uses, shared by their devices (reactions.go).
	reactions *sharedReactions
	// commands is what the owner said that a pad took as a command, and
	// what Jevons answered (commandnotes.go).
	commands *sharedCommandNotes
	// parked is the drafts the owner set aside (parkeddrafts.go).
	parked *sharedParkedDrafts
	// replyImages is the pictures agents' replies name (replyimages.go).
	replyImages *replyImageBook
	// topicArt is the topics' pictures (topicart.go).
	topicArt *topicArtBook
	// drawingFaults is the documents Otherapp could not be asked about
	// (topicdrawings.go), each logged once until it can be again.
	drawingFaults sync.Map
	// cars is which paired devices the owner counts as cars (cars.go).
	cars *sharedCars
	// location is the owner's live location shares (location.go).
	location        *sharedLocation
	locationChanged chan struct{}
	// identify reports a request's tailnet caller (tailnet.go); tests replace it.
	identify func(context.Context, *http.Request) (tailnetPeer, error)
	// pairing and codes bound the tailnet and code pairing checks
	// (tailnet.go), separately, so neither can starve the other.
	pairing, codes *pairLimit
	// trend counts the owner's usage over the year (usagetrend.go); nil
	// until UseUsageTrend.
	trend *trend.Collector
	// planUsage is the latest limits feed state, guarded by mu.
	planUsage planUsage
	// machine is the latest status heard from Loadmon, guarded by mu.
	machine machineFacts
	// plan is which car to plug in and when (carplan.go).
	plan carPlanState
	// car is the latest car facts from the Tesla feed (teslacar.go), guarded by mu.
	car carFacts
	// carFollowers counts the running car feed followers, so a test can wait
	// for them to stop before it removes the directory they write in.
	carFollowers sync.WaitGroup
	// voice is the voice budgets' state held in memory (voicebudget.go).
	voice voiceBudgets
	// macMic is whether another app has this Mac's microphone (macmic.go).
	macMic macMicState
	// speakers holds the sessions whose device says its owner is composing
	// by voice (replies.go).
	speakers sync.Map

	// applets is the applet library (applets.go), open with the notice socket.
	applets *appletBook
	// lists are the recognition glossary and corrections (recognition.go).
	lists recognitionLists
	// learning is the shared projection of devices' composer corrections.
	learning *recognitionLearning
	// bundle is the Luau the process is serving. A lab session may replace
	// its own copy; this one is what a paired device is offered.
	bundle padmod.Bundle
	// secrets is the conversation's secret prompts (secretcards.go), nil
	// unless the T3 sign-in holds secrets:answer. secretT3 is the T3 session
	// answers go through, made on first use under secretMu.
	secrets  *secretBook
	secretMu sync.Mutex
	secretT3 *conversation.Client
	// terminal is Open on Mac (terminal.go); nil when no device may use it.
	terminal *terminalBook
	// play is Play (play.go); nil when no device may use it.
	play *playBook
	// stepup is the owner's fingerprint approvals (stepup.go). Always set:
	// with no device listed it approves nothing. stepupChanged wakes the
	// watcher that writes it to the open sessions.
	trust         *trustStore
	stepup        *stepUpBook
	stepupChanged chan struct{}
	// trustNotice is what the owner was last told of trust.db (tendTrust).
	trustNotice int
	// outbound is the messages an agent proposed to send to a person and
	// the people the owner verified (outbound.go). Always set.
	outbound        *outboundBook
	outboundChanged chan struct{}
	// stepUpDevicesMu guards config.StepUpDevices after the service starts:
	// the book reads the list from its own goroutines (stepUpDeviceList),
	// and a test or a reload that changes it (setStepUpDevices) must not
	// race them.
	stepUpDevicesMu sync.RWMutex
}

func Open(root string) (*Server, error) {
	if !trend.LocalDir(root) {
		return nil, errors.New("Jevons home must be on local, unprotected storage")
	}
	if err := privateRoot(root); err != nil {
		return nil, err
	}
	var cfg Config
	if err := readPrivate(filepath.Join(root, "jevons.json"), &cfg); err != nil {
		return nil, err
	}
	if cfg.Connection.AccessToken == "" && cfg.Connection.ClientID != "" {
		// The token is kept in the login keychain, not in this file.
		token, err := loadSecret(keychainService, cfg.Connection.ClientID)
		if err != nil {
			return nil, err
		}
		cfg.Connection.AccessToken = token
	}
	if cfg.SonioxInKeychain {
		key, err := loadSecret(sonioxService, sonioxAccount)
		if err != nil {
			return nil, err
		}
		cfg.Soniox = key
	}
	if cfg.SpeechInKeychain {
		key, err := loadSecret(speechService, speechAccount)
		if err != nil {
			return nil, err
		}
		cfg.Speech = key
	}
	if cfg.Topics != "" && !filepath.IsAbs(cfg.Topics) {
		return nil, errors.New("topics must be an absolute path")
	}
	origin, err := conversation.Origin(cfg.Connection.Origin)
	if err != nil || origin != cfg.Connection.Origin || cfg.Connection.EnvironmentID == "" || cfg.Connection.AccessToken == "" || cfg.Connection.Expired(time.Now()) || cfg.Thread == "" {
		return nil, errors.New("a valid Jevons connection and conversation are required")
	}
	b, err := padmod.Load()
	if err != nil {
		return nil, err
	}
	s := &Server{registry: Registry{Root: root}, config: cfg, mux: http.NewServeMux(), sessions: map[string]*session{}, bundle: b, revokeNudge: make(chan struct{}, 1), redeliver: map[string]sendRetry{}}
	if cfg.Connection.AnswersSecrets() {
		s.secrets = newSecretBook()
	}
	if s.receipts, err = s.loadReceipts(); err != nil {
		return nil, err
	}
	if s.trust, err = openTrustStore(filepath.Join(root, "trust.db")); err != nil {
		return nil, fmt.Errorf("trust.db: %w", err)
	}
	s.ownerDB, err = openOwnerDB(filepath.Join(root, "owner.db"), s.trust)
	missing := errors.Is(err, errMissingOwner)
	if missing {
		s.ownerDB, err = openOwnerDB(":memory:", nil)
	}
	if err != nil {
		return nil, err
	}
	if s.words, err = openOwnerWords(s.ownerDB); err != nil {
		return nil, err
	}
	s.words.unavailable = missing
	s.words.path = filepath.Join(root, "owner.db")
	if !missing {
		s.words.original, err = os.Stat(s.words.path)
		if err != nil {
			return nil, err
		}
	}
	s.words.report, s.words.works = s.storageProblem, s.storageWorks
	s.remembered = &rememberedFacts{db: s.ownerDB, mu: &s.words.mu, version: 1}
	if err = s.remembered.splitVoice(); err != nil {
		return nil, err
	}
	if err = s.remembered.hold(time.Now()); err != nil {
		return nil, err
	}
	s.openNicknames()
	s.practice.db = s.ownerDB
	s.evidence = &dictationEvidence{db: s.ownerDB, mu: &s.words.mu}
	if s.pictures, err = openPictureBook(s.picturesPath(), cfg.Thread); err != nil {
		return nil, err
	}
	s.pictures.words = s.words
	if s.order, err = openTopicOrder(filepath.Join(root, "topic-order.json")); err != nil {
		return nil, err
	}
	if s.reactions, err = openReactions(filepath.Join(root, "reactions.json")); err != nil {
		return nil, err
	}
	if s.commands, err = openCommandNotes(filepath.Join(root, "command-notes.json")); err != nil {
		return nil, err
	}
	if s.parked, err = openParkedDrafts(filepath.Join(root, "parked-drafts.json")); err != nil {
		return nil, err
	}
	s.replyImages = newReplyImageBook()
	s.replyImages.changed = func() { go s.shareReplyImages() }
	s.topicArt = newTopicArtBook(root)
	s.topicArt.changed = func() { go s.shareTopicArt() }
	if s.cars, err = openCars(filepath.Join(root, "cars.json")); err != nil {
		return nil, err
	}
	if s.location, err = openLocation(filepath.Join(root, "location-shares.json"), cfg.LocationRelay); err != nil {
		return nil, err
	}
	s.location.near.words = nearHomeWordsFor(cfg.NearHomeName)
	s.locationChanged = make(chan struct{}, 1)
	s.location.wake = s.locationChanged
	s.location.sendSignal = runSignal
	s.location.authorize = s.authorizeLocation
	// A stop owed from before this process started is still owed. Watching
	// a device is a separate fact and must not be what makes the stop run.
	s.location.settle(time.Now())
	s.topics, err = openTopicFeed(s)
	if err != nil {
		return nil, err
	}
	if s.store, err = openPresence(filepath.Join(root, "presence.db"), wakeKinds...); err != nil {
		return nil, fmt.Errorf("the service's store: %w", err)
	}
	if err = errors.Join(s.topics.followStore(s.store), logPresence(s.store)); err != nil {
		return nil, fmt.Errorf("the service's store: %w", err)
	}
	if missing {
		s.storageProblem()
	} else if err = s.topics.replaceContext("notice:jevons/storage", false, nil); err != nil {
		return nil, err
	}
	if s.secrets == nil {
		if err := s.topics.replaceContext(privateTopicPrefix, true, nil); err != nil {
			return nil, err
		}
	}
	s.byID = make(map[string]receipt, len(s.receipts))
	for _, sent := range s.receipts {
		s.byID[sent.ID] = sent
	}
	if err = s.loadPictureSends(); err != nil {
		return nil, err
	}

	if err := s.adoptPictures(); err != nil {
		return nil, err
	}

	s.identify = identify
	if len(cfg.TerminalDevices) > 0 {
		dir := filepath.Join(root, "terminal")
		s.terminal = newTerminalBook(func(ctx context.Context, job terminalJob) (terminalOpened, error) { return openOnMac(ctx, dir, job) })
		s.terminal.browse = browseOnMac
		s.terminal.ended = func(token string) (terminalEnd, bool) { return peekTerminalEnd(dir, token) }
		s.terminal.consumeEnd = func(token string) { consumeTerminalEnd(dir, token) }
		s.terminal.store = s.store
		s.terminal.started = func(token string) (string, bool) { return readTerminalStart(dir, token) }
		// The record of requests is outside dir, which is swept of old files.
		// One that cannot be read leaves Open on Mac off, not unguarded.
		if ledger, err := openTerminalLedger(filepath.Join(root, "terminal-requests"), time.Now()); err != nil {
			log.Printf("terminal: Open on Mac is off: %v", err)
			s.terminal.ledgerErr = err
		} else {
			s.terminal.ledger = ledger
		}
		s.terminal.wake = s.wakeTerminal
		s.terminal.tabs = cmuxTabs()
		s.watchTerminalTabs()
	}
	if err := s.openStepUp(root); err != nil {
		return nil, err
	}
	if err := s.openOutbound(root); err != nil {
		return nil, err
	}
	if len(cfg.PlayDevices) > 0 {
		devices := maps.Clone(cfg.PlayDevices)
		s.play = newPlayBook(func(id string) string { return devices[id] }, spyderCatalog, spyderLaunch)
		s.play.wake = s.wakePlay
		s.play.share = s.sharePlay
	}
	s.pairing = newPairLimit()
	s.codes = newPairLimit()
	if err := s.loadAnswers(); err != nil {
		return nil, err
	}
	if err := s.convertSubmissions(); err != nil {
		return nil, err
	}
	if err = s.words.hold("", cfg.Connection.PairedAt); err != nil {
		return nil, err
	}
	if err := s.restoreSubmissions(); err != nil {
		return nil, err
	}
	s.pictures.expire(s.pictureDir(), time.Now())
	s.pictures.measure(s.pictureDir())
	if s.learning, err = openRecognitionLearning(filepath.Join(root, "recognition.db")); err != nil {
		return nil, err
	}
	s.learning.setOnChange(func() { go s.shareLearnedTerms() })
	manifest, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	s.recoverAnswers(context.Background())
	s.mux.HandleFunc(apkRoute, func(w http.ResponseWriter, r *http.Request) {
		if _, status := s.paired(r); status != 0 {
			w.WriteHeader(status)
			return
		}
		serveAPK(filepath.Join(root, "builds", "android"), w, r)
	})
	s.mux.HandleFunc("GET /v1/pad/bundle", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("since") == b.Hash {
			w.WriteHeader(204)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(manifest)
	})
	s.mux.HandleFunc("POST /v1/pad/pair", s.pair)
	s.mux.HandleFunc("POST /v1/pad/pair/tailnet", s.pairTailnet)
	s.mux.HandleFunc("GET /v1/deployment/dictation", s.deploymentDictation)
	s.mux.HandleFunc("GET /v1/status", s.authorized)
	s.mux.HandleFunc("GET /v1/pad/alert", s.alert)
	s.mux.HandleFunc("GET /v1/thread/attachment", s.attachment)
	s.mux.HandleFunc("POST /v1/pipe/{kind}", s.authorized)
	s.mux.HandleFunc("POST /v1/voice/credential", s.credential)
	s.mux.HandleFunc("POST /v1/wifi/network", s.wifiNetwork)
	s.mux.HandleFunc("POST /v1/wifi/credential", s.wifiCredential)
	s.mux.HandleFunc("POST /v1/secrets/answer", s.secretAnswer)
	s.mux.HandleFunc("POST /v1/location/create", s.locationCreate)
	s.mux.HandleFunc("POST /v1/voice/dictation", s.dictation)
	s.mux.HandleFunc("POST /v1/voice/context", s.dictationContext)
	// The topic file can change before the first pad returns after a
	// restart. Only the T3 watchers wait for an authenticated exchange.
	ctx, cancel := context.WithCancel(context.Background())
	s.stopTopics = cancel
	if cfg.LocationDevice != "" || cfg.LocationRelay != "" {
		s.watchers.Go(func() { s.watchLocation(ctx) })
	}
	s.watchers.Go(func() { s.watchTopics(ctx) })
	s.watchers.Go(func() { s.watchDelivery(ctx) })
	s.watchers.Go(func() { s.prunePractice(ctx) })
	if s.play != nil {
		s.watchers.Go(func() { s.play.watch(ctx) })
	}
	s.watchers.Go(func() { s.watchVoiceBudget(ctx) })
	s.watchers.Go(func() { s.watchRevoked(ctx) })
	s.watchers.Go(func() { s.watchStepUps(ctx) })
	s.watchers.Go(func() { s.watchOutbound(ctx) })
	s.watchers.Go(func() { s.watchCalls(ctx) })
	s.watchers.Go(func() { s.watchStepUpStatus(ctx) })
	return s, nil
}
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	s.mux.ServeHTTP(w, r)
}
func (s *Server) Close() {
	s.mu.Lock()
	if s.stopTopics != nil {
		s.stopTopics()
	}
	if s.stopWatching != nil {
		s.stopWatching()
	}
	s.mu.Unlock()
	s.watchers.Wait()
	// The books' goroutines wake sessions and write into their databases:
	// they end, and are waited for, before any session closes, and before
	// s.mu is held (they take it to find the sessions).
	s.terminal.stop()
	s.play.stop()
	s.closeVoiceBudget()
	if s.location != nil {
		s.location.close()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, p := range s.sessions {
		p.Close()
		delete(s.sessions, id)
	}
	if s.learning != nil {
		s.learning.close()
	}
	if s.remembered != nil {
		s.remembered.close()
	}
	if s.ownerDB != nil {
		if err := s.ownerDB.Close(); err != nil {
			log.Printf("close the owner's database: %v", err)
		}
	}
	if s.trust != nil {
		if err := s.trust.close(); err != nil {
			log.Printf("close the trust store: %v", err)
		}
	}
	if s.store != nil {
		if err := s.store.close(); err != nil {
			log.Printf("close the service's store: %v", err)
		}
	}
}
func (s *Server) pair(w http.ResponseWriter, r *http.Request) {
	// As for tailnet pairing: a web page cannot burn the live code, and no
	// one caller can exhaust its attempts.
	if !nativeRequest(r) {
		w.WriteHeader(403)
		return
	}
	var body struct{ Code, Name string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil {
		w.WriteHeader(400)
		return
	}
	release, ok := s.codes.take(caller(r))
	if !ok {
		w.WriteHeader(429)
		return
	}
	defer release()
	// A code bound to a tailnet node (a delivered one) is redeemed only from
	// that node, so its identity is looked up first, outside the lock.
	var bound bool
	if err := s.registry.access(false, func(d *devices) error {
		bound = d.Issued != "" && time.Now().Before(d.Expires) && d.For != ""
		return nil
	}); err != nil {
		w.WriteHeader(503)
		return
	}
	var peer *tailnetPeer
	if bound {
		ctx, cancel := context.WithTimeout(r.Context(), tailnetPairTimeout)
		p, err := s.identify(ctx, r)
		cancel()
		if err == nil {
			peer = &p
		} else {
			log.Printf("code pairing from no tailnet node: %v", err)
		}
	}
	dev, token, err := s.registry.redeemFrom(body.Code, body.Name, caller(r), bound, peer)
	if errors.Is(err, errLeaked) {
		log.Printf("a bound pairing code was presented from the wrong place (%s); withdrawn", caller(r))
		w.WriteHeader(403)
		return
	}
	if errors.Is(err, errBound) {
		w.WriteHeader(503)
		return
	}
	if errors.Is(err, errExpired) {
		w.WriteHeader(410)
		return
	}
	if errors.Is(err, errCode) {
		w.WriteHeader(403)
		return
	}
	if err != nil {
		w.WriteHeader(503)
		return
	}
	// The device is told what every later request will tell it: chat only
	// once this pairing has its approval (stepup_pairing.go).
	dev, _ = s.gateChat(dev, digest(token), false)
	sendJSON(w, record{"device": dev, "token": token, "bundle_hash": s.bundle.Hash})
}
func (s *Server) authorized(w http.ResponseWriter, r *http.Request) {
	dev, status := s.paired(r)
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		status := record{"app": "jevons", "device": dev, "version": "1", "bundle_hash": s.bundle.Hash}
		// Only a service that can deliver a wake asks for the address:
		// otherwise it would be kept for nothing (SceneModel.swift, PadSession.java).
		if dev.Chat && s.wake.ready(r.Header.Get(clientHeader)) {
			status["remote_notifications"] = true
		}
		sendJSON(w, status)
		return
	}
	if !dev.Chat {
		w.WriteHeader(403)
		return
	}
	p, err := s.session(dev)
	if errors.Is(err, errRevoked) {
		w.WriteHeader(http.StatusGone) // revoked after this request was let in
		return
	}
	if err != nil {
		w.WriteHeader(503)
		return
	}
	p.pipe(w, r)
}

// deviceRevoked says whether a request that was let in as a paired device
// has had its pairing ended since: the service has tombstoned it, or it
// authenticated here and is no longer in the registry (as sessionFor judges).
// A registry that cannot be read is an error, not a "no": the caller answers 503.
func (s *Server) deviceRevoked(id string) (bool, error) {
	if _, gone := s.revoked.Load(id); gone {
		return true, nil
	}
	if _, authenticated := s.vouched.Load(id); !authenticated {
		return false, nil
	}
	paired, err := s.registry.has(id)
	return !paired && err == nil, err
}

// session is the one session of a device, opened the first time.
func (s *Server) session(dev Device) (*session, error) { return s.sessionFor(dev, true) }

// Open and register under the same lock as offline projections. Tests
// that drive the provider themselves omit the background watchers.
func (s *Server) sessionFor(dev Device, watch bool) (*session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, gone := s.revoked.Load(dev.ID); gone {
		return nil, errRevoked
	}
	p := s.sessions[dev.ID]
	if p == nil {
		// A device that authenticated, revoked since: not given a session (and
		// so not its conversation again) by a request that was already in flight.
		// A registry that cannot be read is no word that it is revoked: no
		// tombstone, and the request is answered 503.
		if _, authenticated := s.vouched.Load(dev.ID); authenticated {
			paired, err := s.registry.has(dev.ID)
			if err != nil {
				return nil, err
			}
			if !paired {
				s.vouched.Delete(dev.ID)
				s.revoked.Store(dev.ID, true)
				return nil, errRevoked
			}
		}
		var err error
		p, err = s.newSession(dev)
		if err != nil {
			return nil, err
		}
		s.sessions[dev.ID] = p
		if watch && s.stopWatching == nil {
			ctx, cancel := context.WithCancel(context.Background())
			s.stopWatching = cancel
			s.watchers.Go(func() { s.watchThread(ctx) })
			s.watchers.Go(func() { s.watchSpecialists(ctx) })
			s.watchers.Go(func() { s.topics.watchSelection(ctx) })
			if s.secrets != nil {
				s.watchers.Go(func() { s.watchSecrets(ctx) })
			} else {
				logSecretsOff()
			}
		}
	}
	return p, nil
}

type personal struct {
	client  *conversation.Client
	service *Server
	dev     Device
	state   settings
	touched bool
}
type settings struct {
	Voice    record
	Revision int
	Selected string `json:"-"` // read-only cache of topic_selected for the recognition brief
	// DeviceView is the pad's own seen position for offline pad list.
	// Ignore legacy Seen values inferred from serving chat.
	DeviceView *Seen `json:",omitempty"`
	// Synced is when this device last made an authenticated request,
	// written on the first one after the service starts and then at most
	// every ten minutes. It tells an install flow the pairing survived.
	Synced time.Time `json:",omitzero"`
	// Used is when the owner last used the device, and Front whether it was in
	// the foreground then (its own device_view row, observeUse). It chooses
	// the pad an open goes to (openurl.go).
	Used  time.Time `json:",omitzero"`
	Front bool      `json:",omitempty"`
	// Running is the device's own row, projected here for offline pad list.
	Running RunningBundle `json:",omitzero"`
	// VoiceLogAt is the pad time of the newest client.voice line from
	// this device already in the service log (padvoice.go).
	VoiceLogAt int64 `json:",omitzero"`
	// ExitLogAt is the time of death of the newest process exit report from
	// this device already in the service log (padexits.go).
	ExitLogAt int64 `json:",omitzero"`
	// DictationTimeAt and DictationEndAt are the pad times (started_at,
	// ended_at) of the newest dictation timing and outcome already in the
	// service log (dictationtime.go).
	DictationTimeAt int64 `json:",omitzero"`
	DictationEndAt  int64 `json:",omitzero"`
	// Push is the device's own push address (wake.go), and PushAt the
	// time of the row it came from. PushRetired is an address its
	// provider said is dead, kept so replaying that row does not revive it.
	Push        wakeAddress `json:",omitzero"`
	PushAt      int64       `json:",omitzero"`
	PushRetired string      `json:",omitempty"`
}

// RunningBundle identifies a VM accepted by the device. LoadedAt is its
// wall clock in Unix milliseconds, independent of later reconnections.
type RunningBundle struct {
	Hash     string `json:"hash"`
	LoadedAt int64  `json:"loaded_at"`
}

// Loading a bundle and adopting its schema can happen in either order.
// Inspect only the catalog of the converged replica, once per schema.
// Never log row data or SQL supplied by a device.
func (l *session) observeDeviceSchema() {
	if l.device.sink == nil {
		return
	}
	version, err := l.device.sink.SchemaVersion()
	if err != nil {
		log.Printf("device %s schema unavailable: %v", l.user.dev.ID, err)
		return
	}
	if bytes.Equal(version, l.observedSchema) {
		return
	}
	l.observedSchema = version
	l.deviceColumns = make(map[string]map[string]bool)
	for r := range l.device.db.Rows(`SELECT
		EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='draft'),
		EXISTS(SELECT 1 FROM pragma_table_info('owner_message') WHERE name='draft_no')`) {
		if r.Err() != nil {
			log.Printf("device %s schema unavailable", l.user.dev.ID)
			return
		}
		log.Printf("device %s schema draft=%t owner_message.draft_no=%t",
			l.user.dev.ID, r.Int64(0) != 0, r.Int64(1) != 0)
	}
}

// observeNewDatabase starts the row cursors again when the device's
// database did (its app was installed again and kept its pairing): its rows
// count from one, below every cursor. The pad's log only ever loses its
// oldest rows, so its newest row going back means another database.
func (l *session) observeNewDatabase() {
	for r := range l.device.db.Rows("SELECT ifnull(max(pk), 0) FROM pad_log") {
		if r.Err() == nil && r.Int64(0) < l.padLogSeen {
			log.Printf("device %s has a new database", l.user.dev.ID)
			l.padLogSeen, l.dictationSeen, l.dictationEnded, l.correctionSeen, l.evidenceSeen = 0, 0, 0, 0, 0
		}
	}
}

// A device can be several bundles behind the service. Check each new
// projection against its actual replica, retaining the older reads until
// the columns arrive. observeDeviceSchema invalidates this cache on adoption.
func (l *session) hasDeviceColumns(table string, names ...string) bool {
	columns := l.deviceColumns[table]
	if columns == nil {
		columns = make(map[string]bool)
		for r := range l.device.db.Rows("SELECT name FROM pragma_table_info(?)", table) {
			if err := r.Err(); err != nil {
				log.Printf("could not inspect device table %s: %v", table, err)
				return false
			}
			columns[r.Text(0)] = true
		}
		if l.deviceColumns != nil {
			l.deviceColumns[table] = columns
		}
	}
	for _, name := range names {
		if !columns[name] {
			return false
		}
	}
	return len(columns) > 0
}

// Each authenticated device has its own replica. Its local pad_id names a
// row there, never another installation's settings. Only project a valid
// change. A diagnostic must never block the rest of a device exchange.
func (l *session) observeBundle() {
	p := l.user
	a := l.bundleAccount()
	l.observeBuild(a.Running)
	key := [3]string{a.status(), a.Running, a.Served}
	if a.Served != "" && key != l.lastBundle {
		l.lastBundle = key
		log.Print(bundleLine(p.dev.ID, key[0], a))
	}
	if p.service != nil {
		p.service.bundleWatch().observe(p.dev.ID, p.dev.Name, a)
	}
	if a.Running == "" || a.Running == p.state.Running.Hash {
		return
	}
	prev := p.state.Running
	p.state.Running = RunningBundle{Hash: a.Running, LoadedAt: a.LoadedAt}
	if err := p.persist(); err != nil {
		p.state.Running = prev
		log.Printf("could not save running bundle for %s: %v", p.dev.ID, err)
	}
}

// Seen records a message a device has received, and when.
type Seen struct {
	Position int
	ID       string
	At       time.Time
	// Synced, in Received's answer only: the device's last authenticated request.
	Synced  time.Time     `json:"-"`
	Running RunningBundle `json:"-"`
	// Used and Front, in Received's answer only: when the owner last used the
	// device, and whether it said it was in the foreground (observeUse).
	Used  time.Time `json:"-"`
	Front bool      `json:"-"`
}

// The pad can display only some of the items in a page. Keep its own
// device_view observation for the offline pad list. Serving a page says
// nothing about which items the owner saw.
func (l *session) observeView() error {
	if l.user == nil || !l.hasDeviceColumns("device_view", "pk", "seen_position", "updated_at") {
		return nil
	}
	p := l.user
	for r := range l.device.db.Rows("SELECT seen_position, updated_at FROM device_view WHERE pk=1") {
		if err := r.Err(); err != nil {
			return err
		}
		pos := int(r.Int64(0))
		if pos < 0 || (p.state.DeviceView != nil && pos <= p.state.DeviceView.Position) {
			return nil
		}
		seen := &Seen{Position: pos, At: time.UnixMilli(r.Int64(1))}
		for _, m := range l.messages {
			if m["position"] == pos {
				seen.ID, _ = m["id"].(string)
				break
			}
		}
		prev := p.state.DeviceView
		p.state.DeviceView = seen
		if err := p.persist(); err != nil {
			p.state.DeviceView = prev
			return err
		}
	}
	return nil
}

// synced records an authenticated request from this device.
// The caller holds the session's lock (l.mu), as every other change to
// p.state does: persist marshals maps that actions change under that lock.
func (p *personal) synced() {
	if time.Since(p.state.Synced) < 10*time.Minute && p.touched {
		return
	}
	prev := p.state.Synced
	p.state.Synced = time.Now()
	if err := p.persist(); err != nil {
		p.state.Synced = prev
		log.Printf("could not record device %s's sync: %v", p.dev.ID, err)
		return
	}
	p.touched = true
}

// Received reports, by device id, the newest message each device is known
// to have received, and when it last synced.
func Received(root string, ids []string) map[string]Seen {
	out := map[string]Seen{}
	for _, id := range ids {
		var st settings
		if readPrivate(deviceSettingsPath(root, id), &st) != nil {
			continue
		}
		seen := Seen{Position: -1, Synced: st.Synced, Running: st.Running, Used: st.Used, Front: st.Front}
		if st.DeviceView != nil {
			seen.Position, seen.ID, seen.At = st.DeviceView.Position, st.DeviceView.ID, st.DeviceView.At
		}
		out[id] = seen
	}
	return out
}

type receipt struct {
	ID, Body, EditOf, Was string
	// Pictures are the hashes of the images sent with the words, so the
	// thread's copy of the message shows them on every device.
	Pictures []string `json:",omitempty"`
}

// Every device with a chat grant sees the same confirmed messages. Request
// keys are local to a device, and receipts are local to a conversation.
func (s *Server) historyPath() string {
	return filepath.Join(s.registry.Root, "messages-"+digest(s.config.Thread)+".jsonl")
}
func (s *Server) choicesPath() string {
	return filepath.Join(s.registry.Root, "choices-"+digest(s.config.Thread)+".jsonl")
}

// A receipt as one journal line. A later line for the same key replaces an
// earlier one.
type receiptRecord struct {
	Key string
	receipt
}

func (s *Server) loadReceipts() (map[string]receipt, error) {
	j := journal{s.historyPath()}
	if err := j.adopt(strings.TrimSuffix(j.path, "l"), func(raw []byte) ([]any, error) {
		var old map[string]receipt
		if err := json.Unmarshal(raw, &old); err != nil {
			return nil, err
		}
		list := make([]any, 0, len(old))
		for key, r := range old {
			list = append(list, receiptRecord{key, r})
		}
		return list, nil
	}); err != nil {
		return nil, err
	}
	return readReceipts(j.path)
}

func readReceipts(path string) (map[string]receipt, error) {
	out := map[string]receipt{}
	err := journal{path}.load(func(line json.RawMessage) error {
		var r receiptRecord
		if err := json.Unmarshal(line, &r); err != nil || r.Key == "" || r.ID == "" {
			return errors.New("invalid receipt")
		}
		out[r.Key] = r.receipt
		return nil
	})
	if os.IsNotExist(err) {
		err = nil
	}
	return out, err
}

func (s *Server) chatMasterPath(id string) string {
	return chatDatabasePath(s.registry.Root, id)
}

// openChatMaster opens (making it if it is not there) the conversation of a
// device whose session is being opened: sessionFor has judged the device, and
// a stand-in a test gives a session is never paired. A tombstone still
// refuses it.
func (s *Server) openChatMaster(id string) (*link, error) {
	if _, gone := s.revoked.Load(id); gone {
		return nil, errRevoked
	}
	return openChat(s.chatMasterPath(id))
}

// pairedChatPath is the file of the conversation of a device that is paired
// now and has not been revoked here, or errRevoked (only on a clean "not
// paired"; a registry that cannot be read is errRegistryUnread, and no caller
// deletes on it). A route that reaches a
// conversation by a device id it read from a list, the configuration or the
// registry (and not from a session it holds) goes through it, and through it
// only: the list may have been read before a revoke, and a file made for a
// device after its revoke is never deleted again. Call it with s.mu held when
// the file is to be made (the revoke's tombstone is set under it).
// TestAConversationFileIsNamedOnlyByTheHelpersThatJudgeTheDevice holds the
// rest of the package to this.
func (s *Server) pairedChatPath(id string) (string, error) {
	if _, gone := s.revoked.Load(id); gone {
		return "", errRevoked
	}
	paired, err := s.registry.has(id)
	if err != nil {
		return "", err
	}
	if !paired {
		return "", errRevoked
	}
	return s.chatMasterPath(id), nil
}

// openPairedChatMaster opens the conversation of a paired device as its
// master, for a route that has no session of the device's to use.
func (s *Server) openPairedChatMaster(id string) (*link, error) {
	path, err := s.pairedChatPath(id)
	if err != nil {
		return nil, err
	}
	return openChat(path)
}

func (s *Server) newSession(dev Device) (*session, error) {
	user := &personal{service: s, dev: dev, client: s.newT3Client()}
	if err := readPrivate(user.path(), &user.state); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if len(user.state.Voice) != 0 && !s.words.unavailable {
		if err := s.remembered.importVoice(user.state.Voice, 1); err != nil {
			return nil, err
		}
	}
	l := &session{apkDir: filepath.Join(s.registry.Root, "builds", "android"), feed: s.topics, user: user, voice: record{}, order: s.order, reactions: s.reactions, commands: s.commands, parked: s.parked, replyImages: s.replyImages, topicArt: s.topicArt, cars: s.cars, location: s.location, trend: s.trend,
		pictureDir: s.pictureDir(), secrets: s.secrets}
	// The shared order and the shared reactions are written to the other
	// devices' databases outside this session's lock: two devices whose
	// facts arrive at once never wait on each other.
	l.orderChanged = func() { go s.shareTopicOrder() }
	l.reactionsChanged = func() { go s.shareReactions() }
	l.commandsChanged = func() { go s.shareCommandNotes() }
	l.parkedChanged = func() { go s.shareParkedDrafts() }
	l.carsChanged = func() { go s.shareCars() }
	l.callsChanged = func() { s.callsPending.Store(true) }
	l.locationChanged = func() { go s.shareLocation() }
	var err error
	// The pad keeps this conversation. A fresh in-memory master starts its
	// history again, and the pad then refuses the new history and stays on
	// the copy it already has, retired questions included. The file is this
	// device's master and keeps its sequence.
	if l.chat, err = s.openChatMaster(dev.ID); err != nil {
		l.Close()
		return nil, err
	}
	// Its other channel, for what the pad writes (channels.go).
	l.device = l.chat.deviceLink()
	if s.pictures != nil {
		if err = s.pictures.apply(l.chat.db); err != nil {
			log.Printf("pictures: %v", err)
		}
	}
	if err = s.topics.poll(); err != nil {
		log.Printf("topics: %v", err)
	}
	if err = l.projectTopics(); err != nil {
		l.Close()
		return nil, err
	}
	// This device's database comes under the service again: the shared
	// topic order, reactions and car choices and the trend catch up with what
	// changed while it was closed. From here on each is written when it
	// changes, never as the pad syncs.
	if err = l.writeTopicChoices(); err != nil {
		l.Close()
		return nil, err
	}
	if err = l.writeReactions(); err != nil {
		l.Close()
		return nil, err
	}
	if err = l.writeCommandNotes(); err != nil {
		l.Close()
		return nil, err
	}
	if err = l.writeParkedDrafts(); err != nil {
		l.Close()
		return nil, err
	}
	if err = l.writeCarChoices(); err != nil {
		l.Close()
		return nil, err
	}
	if err = l.writeOwnerWords(); err != nil {
		l.Close()
		return nil, err
	}
	if err = s.practice.project(l, dev.Name); err != nil {
		l.Close()
		return nil, err
	}
	if err = l.writeRemembered(); err != nil {
		l.Close()
		return nil, err
	}
	if err = l.writeLearnedTerms(); err != nil {
		log.Printf("learned terms: %v", err)
	}
	// The trend
	// catches up with what changed while it was closed. From here on it is
	// written when it changes (UseUsageTrend), never as the pad syncs.
	if err = l.shareUsageTrend(); err != nil {
		log.Printf("usage trend: %v", err)
	}
	if err = l.writePlanUsage(s.planUsage); err != nil {
		log.Printf("share plan usage: %v", err)
	}
	if s.applets != nil {
		var rows []appletRow
		if rows, err = s.applets.rows(""); err == nil {
			err = l.copyApplets(rows, nil, true)
		}
		if err != nil {
			l.Close()
			return nil, err
		}
	}
	if err = l.writeMachine(s.machine); err != nil {
		log.Printf("share machine status: %v", err)
	}
	if err = l.writeCar(s.car); err != nil {
		log.Printf("share car facts: %v", err)
	}
	if err = l.writeCarPlan(); err != nil {
		log.Printf("share car plan: %v", err)
	}
	if err = l.writePlayGames(); err != nil {
		log.Printf("play: %v", err)
	}
	if err = l.writePlayAnswers(l.playBook()); err != nil {
		log.Printf("play: %v", err)
	}
	if err = l.writePairedDevices(); err != nil {
		log.Printf("revoke: %v", err)
	}
	// What a stopped process left (a window whose command may still end, an
	// answer it never gave) is taken up now, not at the pad's next write: a
	// pad that only reads would otherwise wait on it.
	if err = l.resumeTerminal(l.terminalBook(), nil, time.Now()); err != nil {
		log.Printf("terminal: %v", err)
	}
	if err = l.resumeBrowse(l.terminalBook(), time.Now()); err != nil {
		log.Printf("browse: %v", err)
	}
	if err = l.writeTerminalAnswers(l.terminalBook()); err != nil {
		log.Printf("terminal: %v", err)
	}
	if err = l.resumePlay(l.playBook(), time.Now()); err != nil {
		log.Printf("play: %v", err)
	}
	// Publishing is this process serving the bundle. The hash is a row in
	// the chat replica the pad already syncs, not a separate offer.
	if err = l.publishServedBundle(s.bundle.Hash, time.Now().UnixMilli()); err != nil {
		l.Close()
		return nil, err
	}
	if err = l.publishPadDevice(); err != nil {
		l.Close()
		return nil, err
	}
	if page := s.page.Load(); page != nil {
		if err = l.writePage(page); err != nil {
			l.Close()
			return nil, err
		}
	}
	if err = l.writeSecretCards(); err != nil {
		log.Printf("secret prompts: %v", err)
	}
	// The device's key may already be among its facts (a pad listed after it
	// first offered it): it is read now, not when its facts next change.
	if err = l.takeStepUp(); err != nil {
		log.Printf("step-up: %v", err)
	}
	if err = l.writeOpenOnMac(); err != nil {
		log.Printf("Open on Mac: %v", err)
	}
	if err = l.writeStepUps(); err != nil {
		log.Printf("step-up: %v", err)
	}
	if err = l.takeOutbound(); err != nil {
		log.Printf("outbound: %v", err)
	}
	return l, nil
}
func (p *personal) path() string {
	return deviceSettingsPath(p.service.registry.Root, p.dev.ID)
}
func (p *personal) persist() error { return save(p.path(), p.state) }

// projectRevision puts the correction on its own transcript row so a
// position-filtered read can apply it even if the original row is older.
func projectRevision(row record, ref, text, original string, target record) {
	if target != nil {
		if first, ok := target["original"].(string); ok {
			original = first
		} else {
			original = target["text"].(string)
		}
		target["original"], target["text"], target["edited"] = original, text, true
	}
	row["edits"], row["text"], row["original"] = ref, text, original
}

// Calls in one MCP session serialize. Give each pad and each background
// reader or sender its own session under the same pairing.
func (s *Server) newT3Client() *conversation.Client {
	return conversation.NewClient(&conversation.ClientArgs{Credential: &s.config.Connection})
}

// How long the watcher's read of the thread, and the note of a topic the owner
// selected, may wait on T3 before the service gives the call up: 8 s and 12 s.
// They are held as atomics so that a test can lengthen them while the service
// runs (holdWatcher): "a held call does not hold up a device sync" is only
// told from "a device sync waited out the held call's deadline" when the
// deadline is longer than anything the machine can do to the test.
var watcherReadFor, selectionNoteFor atomic.Int64

func init() {
	watcherReadFor.Store(int64(8 * time.Second))
	selectionNoteFor.Store(int64(12 * time.Second))
}

// Each server follows one thread. Network I/O holds no session lock.
// A newly opened session catches up from page, even between polls.
func (s *Server) watchThread(ctx context.Context) {
	client := s.newT3Client()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	failing := false
	var attached attachmentBook
	for {
		read, cancel := context.WithTimeout(ctx, time.Duration(watcherReadFor.Load()))
		page, err := client.Read(read, s.config.Thread)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if !failing {
				log.Print("reading conversation failed")
			}
			failing = true
		} else {
			s.observeAnswers(page)
			s.observeSubmissions(page)
			requests := map[string]contextTopic{}
			if n := page.Thread.PendingRequestCount; n > 0 {
				requests["context:t3/"+s.config.Thread] = contextTopic{Title: "T3 needs your answer", Badge: "T3 request", Purpose: "answer", Kind: noticeState, Revision: strconv.Itoa(n),
					Summary: fmt.Sprintf("Pending requests in this conversation: %d", n), Thread: "t3-thread://v2/" + s.config.Connection.EnvironmentID + "/" + s.config.Thread}
			}
			if err := s.topics.replaceContext("context:t3/", true, requests); err != nil {
				log.Printf("T3 requests: %v", err)
			}
			if failing {
				s.recoverAnswers(ctx)
			}
			failing = false
			// What is held below the page stays, and the page's own items are
			// as T3 says now. Where the page does not reach back to what is
			// held (the first read, or more arrived than a page while the
			// service could not read), the thread is read back to it.
			before := s.page.Load()
			view := before.extend(page)
			if !view.Whole {
				quiet := before != nil && !before.Whole
				fill, cancel := context.WithTimeout(ctx, 20*time.Second)
				s.fill(fill, client, view, quiet)
				cancel()
				if ctx.Err() != nil {
					return
				}
			}
			attached.fill(ctx, view.Thread.ThreadID, view.Items)
			s.page.Store(view)
			for l := range s.eachOpenSession() { // l.mu held, session open
				if !l.closed {
					if err := l.writePage(view); err != nil {
						log.Printf("writing conversation: %v", err)
					}
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (l *session) pageRecords(page *threadView) (messages, brief []record, sent map[string]sentTopic, newest string, newestAt int64) {
	p := l.user
	// Only a successful submission is evidence that an agent-originated
	// message came from a device. Never infer authorship from its text.
	p.service.history.RLock()
	mine := p.service.byID
	if page.Thread.ThreadID != "" && page.Thread.ThreadID != p.service.config.Thread {
		mine = p.service.specialistReceipts[page.Thread.ThreadID]
	}
	messages = []record{}
	sent = map[string]sentTopic{}
	brief = make([]record, 0, len(page.Items))
	replies := make(map[string]record)
	for _, i := range page.Items {
		m := record{"position": i.Position, "id": i.ItemID, "message_id": i.MessageID, "at": i.UpdatedAt, "run": i.RunID, "text": i.Text, "truncated": i.TextTruncated}
		switch {
		case i.Type == "assistant_message":
			m["from"] = "agent"
			m["live"] = i.Status == "running" || i.Status == "waiting" || i.Status == "pending"
			// The cards the reply is about are named in a marker line the
			// owner never reads (replycard.go).
			said, cards := splitCards(i.Text, m["live"] == true)
			m["text"] = said
			header, body, multiline := strings.Cut(said, "\n")
			id, amendment := strings.CutPrefix(header, "JEVONS-AMEND ")
			if target := replies[id]; amendment && multiline && target != nil && !i.TextTruncated {
				switch {
				case m["live"] == true:
					m["from"], m["text"] = "revision", nil
				case i.Status == "completed" && strings.TrimSpace(body) != "":
					m["from"] = "revision"
					projectRevision(m, id, body, "", target)
					if len(cards) > 0 {
						target["cards"], cards = strings.Join(cards, "\n"), nil
					}
				}
			}
			if m["from"] == "agent" && len(cards) > 0 {
				m["cards"] = strings.Join(cards, "\n")
			}
			if m["from"] == "agent" && i.Status == "completed" && !i.TextTruncated && i.MessageID != "" {
				replies[i.MessageID] = m
			}
		case i.Type == "user_message" && mine[i.MessageID].ID != "":
			own := mine[i.MessageID]
			m["from"] = "owner"
			m["text"] = own.Body
			// The pad shows the body alone. The agent also saw the
			// card name. Keep a barrier in the dictation window only.
			if privatePadLabel(i.Text, own.Body) { // guard:taint-pad-label
				brief = append(brief, nil)
			}
			if len(own.Pictures) > 0 {
				m["pictures"] = own.Pictures
			}
			if own.EditOf != "" {
				m["from"] = "edit"
				projectRevision(m, own.EditOf, own.Body, own.Was, nil)
			} else if topic, name, ref, ok := padTopic(i.Text, own.Body); ok && !i.TextTruncated && i.MessageID != "" {
				sent[i.MessageID] = sentTopic{Topic: topic, Name: name, Ref: ref}
			}
			if own.EditOf == "" && i.MessageID != "" {
				newest, newestAt = i.MessageID, i.UpdatedAt.UnixMilli()
			}
		case i.Type == "user_message" && i.CreatedBy == "user":
			m["from"] = "owner"
			m["text"] = ownerDisplayText(i.Text, drawnContexts(i))
			if i.MessageID != "" {
				newest, newestAt = i.MessageID, i.UpdatedAt.UnixMilli()
			}
		case i.Type == "user_message": // guard:taint-unprojected
			// Unknown authorship cannot clear the turn. The pad still
			// sees neither the message nor the barrier.
			brief = append(brief, nil)
			continue
		default:
			continue
		}
		// What T3 says was attached is shown (a pad's own message already
		// has its pictures).
		if mine[i.MessageID].ID == "" && (len(i.Attachments) != 0 ||
			i.CreatedBy == "user" && i.Type == "user_message" && textOf(m["text"]) == "") {
			showAttachments(m, i)
		}
		// Keep the presence of T3 attachments for dictation.
		if len(i.Attachments) != 0 { // guard:taint-page-attachments
			m["attachments"] = true
		}
		messages = append(messages, m)
		brief = append(brief, m)
	}
	p.service.history.RUnlock()
	return
}

func (l *session) writePage(page *threadView) error {
	messages, brief, sent, newest, newestAt := l.pageRecords(page)
	l.messages, l.briefRows = messages, brief
	l.messageGap = !page.Whole // guard:taint-page-gap
	// A page can invalidate a cached reply before the next device sync.
	l.storeBrief() // guard:taint-refresh
	if err := l.writeVoiceSettings(); err != nil {
		return err
	}
	if err := l.writeFacts(threadFacts{ID: page.Thread.ThreadID, Title: page.Thread.Title, ActiveRun: page.Thread.ActiveRunID,
		Running: page.Thread.ActiveRunID != "", Editable: true}, l.messages); err != nil {
		return err
	}
	l.sentTopics, l.ownerNewest, l.ownerNewestAt = sent, newest, newestAt
	if err := l.writeMessageTopics(); err != nil {
		return err
	}
	return l.noteReplyImages(l.messages)
}

type usage struct {
	Day, Month string
	// Samples is recognition audio held or streamed today; Characters is
	// this month's spoken output.
	Samples, Characters int
	// Grants are the direct recognition grants whose charge is not yet
	// final, by id (credential.go).
	Grants map[string]*heldGrant `json:",omitempty"`
	// Keys are the recognition keys handed to devices within their life,
	// by grant id, counted whatever the hosts report (credential.go).
	Keys map[string]issuedKey `json:",omitempty"`
	// Waived are grants settled without a charge, by id, kept a week as
	// the record of why (settle).
	Waived map[string]waivedGrant `json:",omitempty"`
	// MonthSamples is this month's recognition audio, held or streamed,
	// as Samples is the day's; MonthContext is the characters of the start
	// messages Soniox was sent this month. With Characters (Google), they
	// are what the month's voice budgets are counted from (voicebudget.go),
	// mirrored in owner.db's voice_month so that a lost file does not
	// reset them.
	MonthSamples int `json:",omitempty"`
	MonthContext int `json:",omitempty"`
	// Raised is the providers whose limit the owner doubled this month,
	// with when (milliseconds).
	Raised map[string]int64 `json:",omitempty"`
	// Reached is when each provider reached the limit in force this month
	// (milliseconds): a raise tapped before then is not taken.
	Reached map[string]int64 `json:",omitempty"`
	// RaiseSeen is when the Mac first saw each pad's raise of a provider
	// for a month, by "month provider device" (milliseconds): a raise first
	// seen before that month's limit was reached is never taken. A row for
	// a month to come is noted in the month it is seen, and kept until that
	// month is past.
	RaiseSeen map[string]int64 `json:",omitempty"`
	// Crossed is the share of each provider's limit (50, 80 or 100; none
	// below 50) the settled spend stands at now, at the limit in force:
	// what its notice says. It follows the spend up and down (markBudget).
	Crossed map[string]int `json:",omitempty"`
	// Signs are the runaway signs seen today, by kind (voicebudget.go).
	Signs map[string]runawaySign `json:",omitempty"`
	// Unanswered is how many replies Google has spoken since the owner's
	// message at AnsweredAt (milliseconds; voicebudget.go, noteSpoken).
	Unanswered int   `json:",omitempty"`
	AnsweredAt int64 `json:",omitempty"`
	// SpokeAt is when the latest of those replies were counted
	// (milliseconds, at most spokeKept): a refund takes its own back and
	// the sign's latest is then the latest that stands.
	SpokeAt []int64 `json:",omitempty"`
}

func (s *Server) usageAt(now time.Time) (usage, error) {
	var u usage
	if err := readPrivate(s.usagePath(), &u); err != nil && !os.IsNotExist(err) {
		return u, err
	}
	if day := now.Format(time.DateOnly); u.Day != day {
		u.Day = day
		u.Samples = 0
		u.Signs = nil
	}
	if month := now.Format("2006-01"); u.Month != month {
		u.Month = month
		u.Characters = 0
		u.MonthSamples, u.MonthContext = 0, 0
		u.Raised, u.Crossed, u.Reached = nil, nil, nil
		// What was seen of the months still to come is kept (raiseBudget).
		for k := range u.RaiseSeen {
			if m, _, _ := strings.Cut(k, " "); len(m) != len(month) || m < month {
				delete(u.RaiseSeen, k)
			}
		}
	}
	// A month's count is never below what owner.db last recorded of it,
	// nor below the day's (which also counts a day begun before the month
	// was counted).
	if err := s.recallMonth(&u); err != nil {
		return u, err
	}
	u.MonthSamples = max(u.MonthSamples, u.Samples)
	if u.Grants == nil {
		u.Grants = map[string]*heldGrant{}
	}
	if u.Keys == nil {
		u.Keys = map[string]issuedKey{}
	}
	for id, k := range u.Keys {
		if now.Sub(k.At) >= k.life() {
			delete(u.Keys, id)
		}
	}
	// An expired grant is left as it is: settling it is a fact written
	// once, by the next write (settle), never on a read.
	return u, nil
}

// saveUsage settles u's expired grants and writes it, then logs what was
// settled: each settlement is written once and logged once, with the
// write that records it. Reads (usageAt) never settle.
func (s *Server) saveUsage(u usage, now time.Time) error {
	notes := u.settle(now)
	notes = append(notes, s.markBudget(&u, now)...)
	if err := save(s.usagePath(), u); err != nil {
		return err
	}
	if err := s.recordMonth(&u, now); err != nil {
		// The file holds the count; the mirror catches up on the next write.
		log.Printf("voice budget: the month's count was not mirrored to owner.db: %v", err)
	}
	s.budgetChanged()
	for _, n := range notes {
		log.Print(n)
	}
	return nil
}

// settle takes the grants whose charge is final out of the book and
// answers what to log about each. A held grant that no ending report
// settled keeps the seconds it held. A grant with no hold was made ahead
// of a tap by a service before holds (round 5 and earlier): nothing was
// charged for it, its key could open a stream only within 30 s of its mint,
// and no report says one did, so it is waived, with the record kept in
// Waived (waivedAhead).
func (u *usage) settle(now time.Time) []string {
	var notes []string
	for id, h := range u.Grants {
		if !h.expired(now) {
			continue
		}
		if h.Held.IsZero() {
			if u.Waived == nil {
				u.Waived = map[string]waivedGrant{}
			}
			u.Waived[id] = waivedGrant{Device: h.Device, Minted: h.Minted, Seconds: h.Seconds, Settled: now, Why: waivedAhead}
			notes = append(notes, fmt.Sprintf("voice: grant %s of device %s, made ahead of a tap with no hold, expired unreported; waived, its %d s not charged", id, h.Device, h.Seconds))
		} else {
			notes = append(notes, fmt.Sprintf("voice: grant %s of device %s ended unreported; the %d s held on %s stay charged", id, h.Device, h.Seconds, h.Day))
		}
		delete(u.Grants, id)
	}
	for id, w := range u.Waived {
		if now.Sub(w.Settled) >= waiverKept {
			delete(u.Waived, id)
		}
	}
	return notes
}

// A waivedGrant is the record of a grant settled without a charge.
type waivedGrant struct {
	Device  string
	Minted  time.Time
	Seconds int
	Settled time.Time
	Why     string
}

const (
	waivedAhead = "made ahead of a tap with no hold, by a service before holds; its key went to the host ahead of a tap, could open a stream only within 30 s of its mint, and no report says one did"
	waiverKept  = 7 * 24 * time.Hour
)

// heldReason is why dictation is unavailable while the month's Soniox
// budget is used up only by dictations whose length is not yet known. Like
// every reason, it is a phrase the pad puts after "Voice off: " or a
// provider's name.
const heldReason = "this month's Soniox budget is held by a dictation that has not reported its length yet, and comes back when it does"

func (s *Server) recognitionStatus() record {
	if s.config.Soniox == "" {
		return record{"available": false, "reason": "Soniox is not configured", "failure": "unavailable"}
	}
	s.meter.Lock()
	defer s.meter.Unlock()
	now := time.Now()
	u, err := s.usageAt(now)
	if err != nil {
		return record{"available": false, "reason": "Cannot check the dictation budget"}
	}
	if s.budgetSeconds(&u) < 1 {
		if s.recognitionBudgetHeld(&u, now) {
			return record{"available": false, "reason": heldReason}
		}
		return record{"available": false, "reason": s.budgetReason(sonioxBudget.key, &u), "failure": "unavailable", "back_at": nextMonth(now).Unix()}
	}
	return record{"available": true, "provider": "soniox", "name": "Soniox", "model": voice.SonioxModel}
}

// A held dictation's unused seconds return when its host reports completion.
func (s *Server) recognitionBudgetHeld(u *usage, now time.Time) bool {
	held := 0
	for _, h := range u.Grants {
		if !h.Held.IsZero() && strings.HasPrefix(h.Day, u.Month) && !h.expired(now) {
			held += h.Seconds
		}
	}
	left := (u.limit(sonioxBudget) - u.spent(sonioxBudget.key)) / sonioxPerSecond
	return held > 0 && left+float64(held) >= 1
}

// reserve charges samples of relayed recognition audio to the month's
// Soniox budget, and answers "" or, in a sentence for the owner, why not.
func (s *Server) reserve(samples int) string {
	return s.reserveRecognition(samples).words
}

func (s *Server) reserveRecognition(samples int) recognitionProblem {
	s.meter.Lock()
	defer s.meter.Unlock()
	now := time.Now()
	u, err := s.usageAt(now)
	if err != nil {
		log.Printf("voice usage cannot be read: %v", err)
		return recognitionProblem{words: "Jevons cannot read its voice usage record."}
	}
	if float64(samples)/voice.SampleRate > s.budgetSecondsExact(&u) {
		if s.recognitionBudgetHeld(&u, now) {
			return recognitionProblem{words: heldReason}
		}
		return recognitionProblem{words: sentence(s.budgetReason(sonioxBudget.key, &u)) + " Typing still works.", failure: "unavailable"}
	}
	u.charge(samples, u.Day)
	if err := s.saveUsage(u, now); err != nil {
		log.Printf("voice usage not recorded: %v", err)
		return recognitionProblem{words: "Jevons cannot record its voice usage."}
	}
	return recognitionProblem{}
}

func (s *Server) usagePath() string { return filepath.Join(s.registry.Root, "voice-usage.json") }
