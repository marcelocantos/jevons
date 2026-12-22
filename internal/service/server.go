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
	"path/filepath"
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
	Thread            string                  `json:"thread"`
	Connection        conversation.Credential `json:"connection"`
	Soniox            string                  `json:"soniox"`
	Speech            string                  `json:"speech"`
	DailySeconds      int                     `json:"daily_seconds"`
	MonthlyCharacters int                     `json:"monthly_characters"`
	// DailyCharacters, when positive, also caps one day's spoken output.
	DailyCharacters int `json:"daily_characters,omitempty"`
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
}

type Server struct {
	// t3 is whether T3 answers sends, logged once per change (actions.go).
	t3         t3Health
	recognizer interface {
		Open(context.Context, string, voice.Brief) (voice.Stream, error)
	}
	// granter mints direct recognition credentials (credential.go); tests replace it.
	granter granter
	grants  grantBook
	// warmKeys are the recognition keys kept ready on the Mac (warm.go).
	warmKeys     warmBook
	registry     Registry
	config       Config
	mux          *http.ServeMux
	mu           sync.Mutex
	sessions     map[string]*session
	topics       *topicFeed
	page         atomic.Pointer[threadView]
	stopTopics   context.CancelFunc
	stopWatching context.CancelFunc
	watchers     sync.WaitGroup
	meter        sync.Mutex
	// told is what has been logged about the usage book (meterLog); meter
	// guards it.
	told       meterLog
	history    sync.RWMutex
	receipts   map[string]receipt
	byID       map[string]receipt
	submission sync.Mutex
	// ownerDB is the service's own record of what the owner said and chose
	// on their devices (owner.sql): words and remembered are its tables.
	practice   practiceBook
	ownerDB    *sqlpipe.Database
	words      *ownerWords
	remembered *rememberedFacts
	// pictures is this conversation's staged and sent images (picturesend.go).
	pictures *pictureBook
	// pictureSlots is one send of each owner message. pictureMu guards the map.
	pictureSlots map[string]*pictureSlot
	pictureMu    sync.Mutex
	answers      answerBook
	// order is the topic order the owner's devices share (topicorder.go).
	order *topicOrder
	// reactions is the emoji on each message, and the emoji the owner
	// uses, shared by their devices (reactions.go).
	reactions *sharedReactions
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
	s := &Server{registry: Registry{Root: root}, config: cfg, mux: http.NewServeMux(), sessions: map[string]*session{}, bundle: b}
	if cfg.Connection.AnswersSecrets() {
		s.secrets = newSecretBook()
	}
	if s.receipts, err = s.loadReceipts(); err != nil {
		return nil, err
	}
	s.ownerDB, err = openOwnerDB(filepath.Join(root, "owner.db"))
	missing := errors.Is(err, errMissingOwner)
	if missing {
		s.ownerDB, err = openOwnerDB(":memory:")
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
	s.practice.db = s.ownerDB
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
	s.pairing = newPairLimit()
	s.codes = newPairLimit()
	if err := s.loadAnswers(); err != nil {
		return nil, err
	}
	if err := s.convertSubmissions(); err != nil {
		return nil, err
	}
	if err = s.words.hold(""); err != nil {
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
	s.watchers.Go(func() { s.prunePractice(ctx) })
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
	if s.ownerDB != nil {
		if err := s.ownerDB.Close(); err != nil {
			log.Printf("close the owner's database: %v", err)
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
	sendJSON(w, record{"device": dev, "token": token, "bundle_hash": s.bundle.Hash})
}
func (s *Server) authorized(w http.ResponseWriter, r *http.Request) {
	dev, status := s.paired(r)
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		sendJSON(w, record{"app": "jevons", "device": dev, "version": "1", "bundle_hash": s.bundle.Hash})
		return
	}
	if !dev.Chat {
		w.WriteHeader(403)
		return
	}
	p, err := s.session(dev)
	if err != nil {
		w.WriteHeader(503)
		return
	}
	p.pipe(w, r)
}

// session is the one session of a device, opened the first time.
func (s *Server) session(dev Device) (*session, error) { return s.sessionFor(dev, true) }

// Open and register under the same lock as offline projections. Tests
// that drive the provider themselves omit the background watchers.
func (s *Server) sessionFor(dev Device, watch bool) (*session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.sessions[dev.ID]
	if p == nil {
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
	client   *conversation.Client
	service  *Server
	dev      Device
	lastPage string
	state    settings
	touched  bool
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
	// Running is the device's own row, projected here for offline pad list.
	Running RunningBundle `json:",omitzero"`
	// VoiceLogAt is the pad time of the newest client.voice line from
	// this device already in the service log (padvoice.go).
	VoiceLogAt int64 `json:",omitzero"`
	// DictationTimeAt and DictationEndAt are the pad times (started_at,
	// ended_at) of the newest dictation timing and outcome already in the
	// service log (dictationtime.go).
	DictationTimeAt int64 `json:",omitzero"`
	DictationEndAt  int64 `json:",omitzero"`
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
			l.padLogSeen, l.dictationSeen, l.dictationEnded, l.correctionSeen = 0, 0, 0, 0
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
		if readPrivate(filepath.Join(root, "device-"+digest(id)+".json"), &st) != nil {
			continue
		}
		seen := Seen{Position: -1, Synced: st.Synced, Running: st.Running}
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

func (s *Server) openChatMaster(id string) (*link, error) {
	return openLink(filepath.Join(s.registry.Root, "chat-"+digest(id)+".db"), chatDDL, true)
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
	l := &session{apkDir: filepath.Join(s.registry.Root, "builds", "android"), feed: s.topics, user: user, voice: record{}, order: s.order, reactions: s.reactions, cars: s.cars, location: s.location, trend: s.trend,
		pictureDir: s.pictureDir(), secrets: s.secrets}
	// The shared order and the shared reactions are written to the other
	// devices' databases outside this session's lock: two devices whose
	// facts arrive at once never wait on each other.
	l.orderChanged = func() { go s.shareTopicOrder() }
	l.reactionsChanged = func() { go s.shareReactions() }
	l.carsChanged = func() { go s.shareCars() }
	l.locationChanged = func() { go s.shareLocation() }
	var err error
	if l.device, err = openLink(":memory:", deviceDDL, false); err != nil {
		return nil, err
	}
	// The pad keeps this conversation. A fresh in-memory master starts its
	// history again, and the pad then refuses the new history and stays on
	// the copy it already has, retired questions included. The file is this
	// device's master and keeps its sequence.
	if l.chat, err = s.openChatMaster(dev.ID); err != nil {
		l.Close()
		return nil, err
	}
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
	// Publishing is this process serving the bundle. The hash is a row in
	// the chat replica the pad already syncs, not a separate offer.
	if err = l.publishServedBundle(s.bundle.Hash, time.Now().UnixMilli()); err != nil {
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
	return l, nil
}
func (p *personal) path() string {
	return filepath.Join(p.service.registry.Root, "device-"+digest(p.dev.ID)+".json")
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

// Each server follows one thread. Network I/O holds no session lock.
// A newly opened session catches up from page, even between polls.
func (s *Server) watchThread(ctx context.Context) {
	client := s.newT3Client()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	failing := false
	for {
		read, cancel := context.WithTimeout(ctx, 8*time.Second)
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
				requests["context:t3/"+s.config.Thread] = contextTopic{Title: "T3 needs your answer", Badge: "T3 request", Purpose: "answer",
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
			s.page.Store(view)
			for _, l := range s.openSessions() {
				l.mu.Lock()
				if !l.closed {
					if err := l.writePage(view); err != nil {
						log.Printf("writing conversation: %v", err)
					}
				}
				l.mu.Unlock()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (l *session) writePage(page *threadView) error {
	p := l.user
	// Only a successful submission is evidence that an agent-originated
	// message came from a device. Never infer authorship from its text.
	p.service.history.RLock()
	mine := p.service.byID
	next := -1
	l.messages = []record{}
	l.briefRows = make([]record, 0, len(page.Items))
	l.messageGap = !page.Whole // guard:taint-page-gap
	replies := make(map[string]record)
	for _, i := range page.Items {
		next = max(next, i.Position)
		m := record{"position": i.Position, "id": i.ItemID, "message_id": i.MessageID, "at": i.UpdatedAt, "run": i.RunID, "text": i.Text, "truncated": i.TextTruncated}
		switch {
		case i.Type == "assistant_message":
			m["from"] = "agent"
			m["live"] = i.Status == "running" || i.Status == "waiting" || i.Status == "pending"
			header, body, multiline := strings.Cut(i.Text, "\n")
			id, amendment := strings.CutPrefix(header, "JEVONS-AMEND ")
			if target := replies[id]; amendment && multiline && target != nil && !i.TextTruncated {
				switch {
				case m["live"] == true:
					m["from"], m["text"] = "revision", nil
				case i.Status == "completed" && strings.TrimSpace(body) != "":
					m["from"] = "revision"
					projectRevision(m, id, body, "", target)
				}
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
				l.briefRows = append(l.briefRows, nil)
			}
			if len(own.Pictures) > 0 {
				m["pictures"] = own.Pictures
			}
			if own.EditOf != "" {
				m["from"] = "edit"
				projectRevision(m, own.EditOf, own.Body, own.Was, nil)
			}
		case i.Type == "user_message" && i.CreatedBy == "user":
			m["from"] = "owner"
		case i.Type == "user_message": // guard:taint-unprojected
			// Unknown authorship cannot clear the turn. The pad still
			// sees neither the message nor the barrier.
			l.briefRows = append(l.briefRows, nil)
			continue
		default:
			continue
		}
		// Keep the presence of T3 attachments for dictation, without
		// projecting their identifiers or contents into the conversation.
		if len(i.Attachments) != 0 { // guard:taint-page-attachments
			m["attachments"] = true
		}
		l.messages = append(l.messages, m)
		l.briefRows = append(l.briefRows, m)
	}
	p.service.history.RUnlock()
	// A page can invalidate a cached reply before the next device sync.
	l.storeBrief() // guard:taint-refresh
	// The page as one row, for a pad still on the bundle before `message`:
	// T3's own latest page, as it always was, without what is held below it.
	latest := []record{}
	for _, m := range l.messages {
		if m["position"].(int) >= page.Floor {
			latest = append(latest, m)
		}
	}
	value := encoded(record{"configured": true, "edits": true, "thread_id": page.Thread.ThreadID, "title": page.Thread.Title, "messages": latest, "next": next, "running": page.Thread.ActiveRunID != "", "active_run": page.Thread.ActiveRunID, "voice": l.voice})
	if value != p.lastPage {
		if err := l.chat.db.Exec("INSERT INTO conversation(pk,value) VALUES(1,?) ON CONFLICT(pk) DO UPDATE SET value=excluded.value WHERE conversation.value != excluded.value", value); err != nil {
			return err
		}
		p.lastPage = value
	}
	if err := l.writeVoiceSettings(); err != nil {
		return err
	}
	return l.writeFacts(threadFacts{ID: page.Thread.ThreadID, Title: page.Thread.Title, ActiveRun: page.Thread.ActiveRunID,
		Running: page.Thread.ActiveRunID != "", Editable: true}, l.messages)
}

type usage struct {
	Day, Month          string
	Samples, Characters int
	// DayCharacters is spoken output today; Characters is this month's.
	DayCharacters int
	// Grants are the direct recognition grants whose charge is not yet
	// final, by id (credential.go).
	Grants map[string]*heldGrant `json:",omitempty"`
	// Keys are the recognition keys handed to devices within their life,
	// by grant id, counted whatever the hosts report (credential.go).
	Keys map[string]issuedKey `json:",omitempty"`
	// Waived are grants settled without a charge, by id, kept a week as
	// the record of why (settle).
	Waived map[string]waivedGrant `json:",omitempty"`
}

func (s *Server) usageAt(now time.Time) (usage, error) {
	var u usage
	if err := readPrivate(s.usagePath(), &u); err != nil && !os.IsNotExist(err) {
		return u, err
	}
	if day := now.Format(time.DateOnly); u.Day != day {
		u.Day = day
		u.Samples = 0
		u.DayCharacters = 0
	}
	if month := now.Format("2006-01"); u.Month != month {
		u.Month = month
		u.Characters = 0
	}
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
	if err := save(s.usagePath(), u); err != nil {
		return err
	}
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

// heldReason is why dictation is unavailable while the day is used up only
// by dictations whose length is not yet known. Like every reason, it is a
// phrase the pad puts after "Voice off: " or a provider's name.
const heldReason = "today's allowance is held by a dictation that has not reported its length yet, and comes back when it does"

func (s *Server) recognitionStatus() record {
	if s.config.Soniox == "" || s.config.DailySeconds <= 0 {
		return record{"available": false, "reason": "Soniox is not configured"}
	}
	s.meter.Lock()
	defer s.meter.Unlock()
	now := time.Now()
	u, err := s.usageAt(now)
	if err != nil {
		return record{"available": false, "reason": "Cannot check the dictation allowance"}
	}
	if u.Samples/voice.SampleRate >= s.config.DailySeconds {
		// A held dictation's unused seconds come back only when its host
		// reports how long it ran; if no report arrives before its grant
		// expires, they stay charged for the day. So while holds alone
		// use up the day, say that, and promise no time.
		held := 0
		for _, h := range u.Grants {
			if !h.Held.IsZero() && h.Day == u.Day && !h.expired(now) {
				held += h.Seconds
			}
		}
		if held > 0 && u.Samples/voice.SampleRate-held < s.config.DailySeconds {
			return record{"available": false, "reason": heldReason}
		}
		tomorrow := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
		return record{"available": false, "reason": "today's dictation allowance is used up", "back_at": tomorrow.Unix()}
	}
	return record{"available": true, "provider": "soniox", "name": "Soniox"}
}

func (s *Server) reserve(samples, characters int) bool {
	s.meter.Lock()
	defer s.meter.Unlock()
	now := time.Now()
	u, err := s.usageAt(now)
	if err != nil {
		return false
	}
	if samples > 0 && u.Samples+samples > s.config.DailySeconds*voice.SampleRate {
		return false
	}
	if characters > 0 && u.Characters+characters > s.config.MonthlyCharacters {
		return false
	}
	if characters > 0 && s.config.DailyCharacters > 0 && u.DayCharacters+characters > s.config.DailyCharacters {
		return false
	}
	u.Samples += samples
	u.Characters += characters
	u.DayCharacters += characters
	return s.saveUsage(u, now) == nil
}

func (s *Server) usagePath() string { return filepath.Join(s.registry.Root, "voice-usage.json") }
