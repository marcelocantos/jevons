// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

// The home network, for a device that sets something else up to join it
// (the inverters' Wi-Fi modules, inverterwifi.luau). The name and the
// passphrase are kept in the login keychain, never in jevons.json, and only
// for a while: `jevons wifi set` says for how many days, and past that the
// service gives nothing and forgets them. The passphrase reaches the Mac on
// standard input only.
//
// POST /v1/wifi/network answers {"ssid","until"} and POST /v1/wifi/credential
// {"ssid","key","until","ttl"}, with the pad token, to a paired device with
// chat whose native host is an Android one that can do the setup (wifiHost).
// The host asks, over the authenticated HTTPS channel and never through
// sqlpipe, holds the passphrase in memory no longer than ttl seconds and puts
// it only into the one command that gives it to a module on that module's own
// network. The pad's Luau, its logs and sqlpipe never hold it
// (LocalWifi.java). A refusal is {"problem": words the owner can act on}.
//
// Both answers go only to a device named in wifi_devices in jevons.json (by
// pairing ID, as terminal_devices is): a stolen pad token is not enough. Past
// that, what a stolen token of a named device can take is the passphrase
// while it is kept (the host checks are only what a request says of itself),
// so it is kept only while a setup is expected, and each answer is logged
// with the device that asked. An expired one is removed when it is asked for, shown, at the
// service's start and hourly while it runs.

const wifiService, wifiAccount = "com.canticode.jevons.wifi", "home"

// HomeWifiDays is how long the home network is kept unless told otherwise.
const HomeWifiDays = 7

// wifiPace is the least time between two passphrases to one device.
const wifiPace = 2 * time.Second

// wifiTTL is the longest a device may hold the passphrase: a setup takes
// about five minutes.
const wifiTTL = 10 * time.Minute

// wifiHostVersion is the least host that may have the passphrase. An older
// Android host sent it wherever the pad's Luau said.
const wifiHostVersion = 2

// HomeWifi is the home network as kept.
type HomeWifi struct {
	SSID  string    `json:"ssid"`
	Key   string    `json:"key"`
	Until time.Time `json:"until"`
}

// CheckHomeWifi says why a name or passphrase cannot be a WPA2 network's.
func CheckHomeWifi(ssid, key string) error {
	if len(ssid) == 0 || len(ssid) > 32 {
		return errors.New("a network name is 1 to 32 bytes")
	}
	if strings.TrimSpace(ssid) != ssid {
		return errors.New("a network name that starts or ends with a space cannot be set up reliably")
	}
	for _, c := range []byte(ssid) {
		if c < 0x20 || c == 0x7f {
			return errors.New("a network name cannot hold control characters")
		}
	}
	if len(key) < 8 || len(key) > 63 {
		return errors.New("a WPA2 passphrase is 8 to 63 characters")
	}
	for _, c := range []byte(key) {
		if c < 0x20 || c > 0x7e {
			return errors.New("a WPA2 passphrase is printable ASCII")
		}
	}
	return nil
}

// AwkwardHomeWifi names what in a name or passphrase a module's command
// line may not carry; the setup reads its settings back and says so if not.
func AwkwardHomeWifi(ssid, key string) string {
	var found []string
	if strings.ContainsAny(ssid, ",\"'\\") {
		found = append(found, "the name holds a comma, quote or backslash")
	}
	if strings.ContainsAny(key, ", \"'\\") {
		found = append(found, "the passphrase holds a comma, space, quote or backslash")
	}
	return strings.Join(found, "; ")
}

func encodeHomeWifi(h HomeWifi) (string, error) {
	raw, err := json.Marshal(h)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func decodeHomeWifi(kept string) (HomeWifi, error) {
	var h HomeWifi
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(kept))
	if err != nil || json.Unmarshal(raw, &h) != nil || CheckHomeWifi(h.SSID, h.Key) != nil {
		return HomeWifi{}, errors.New("the home Wi-Fi in the login keychain is unreadable; set it again")
	}
	return h, nil
}

// SetHomeWifi keeps the home network for days.
func SetHomeWifi(ssid, key string, days int) (HomeWifi, error) {
	if err := CheckHomeWifi(ssid, key); err != nil {
		return HomeWifi{}, err
	}
	if days < 1 || days > 90 {
		return HomeWifi{}, errors.New("keep it for 1 to 90 days")
	}
	h := HomeWifi{SSID: ssid, Key: key, Until: time.Now().Add(time.Duration(days) * 24 * time.Hour).UTC().Truncate(time.Second)}
	kept, err := encodeHomeWifi(h)
	if err != nil {
		return HomeWifi{}, err
	}
	return h, storeSecret(wifiService, wifiAccount, kept)
}

// errNoHomeWifi is nothing kept, as opposed to a keychain that cannot be read.
var errNoHomeWifi = errors.New("no home Wi-Fi is kept")

// errHomeWifiExpired is one kept past its time: it is removed, not given.
var errHomeWifiExpired = errors.New("the home Wi-Fi had expired")

// LoadHomeWifi is the home network as kept, expired or not.
func LoadHomeWifi() (HomeWifi, error) {
	kept, err := loadSecret(wifiService, wifiAccount)
	if errors.Is(err, errSecretNotFound) {
		return HomeWifi{}, errNoHomeWifi
	}
	if err != nil {
		return HomeWifi{}, err
	}
	return decodeHomeWifi(kept)
}

// ClearHomeWifi forgets the home network. Nothing kept is not an error.
func ClearHomeWifi() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, securityTool, "delete-generic-password", "-s", wifiService, "-a", wifiAccount)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil && !secretNotFound(err) {
		return fmt.Errorf("could not remove the home Wi-Fi from the login keychain, so it may still be there: %v", err)
	}
	return nil
}

// homeWifi answers a device's request; the handlers and tests share it.
// load and clear are the keychain's, or a test's.
type homeWifi struct {
	load  func() (HomeWifi, error)
	clear func() error
	now   func() time.Time
	mu    sync.Mutex
	last  map[string]time.Time
}

var keptHomeWifi = &homeWifi{load: LoadHomeWifi, clear: ClearHomeWifi, now: time.Now}

// current is the kept network; an expired one is removed first.
func (k *homeWifi) current() (HomeWifi, error) {
	h, err := k.load()
	if err != nil {
		return HomeWifi{}, err
	}
	if !k.now().Before(h.Until) {
		if err := k.clear(); err != nil {
			return HomeWifi{}, fmt.Errorf("%w and is still kept: %v", errHomeWifiExpired, err)
		}
		return HomeWifi{}, fmt.Errorf("%w and has been removed", errHomeWifiExpired)
	}
	return h, nil
}

// ShowHomeWifi is what `jevons wifi show` reports.
func ShowHomeWifi() (HomeWifi, error) { return keptHomeWifi.current() }

// StartHomeWifiSweep removes an expired home network at once and then hourly
// until ctx ends, so it does not outlive its days for want of being asked for.
func StartHomeWifiSweep(ctx context.Context) { go keptHomeWifi.sweep(ctx, time.Hour) }

func (k *homeWifi) sweep(ctx context.Context, every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		if _, err := k.current(); err != nil && !errors.Is(err, errNoHomeWifi) {
			log.Printf("home wifi: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// paced reports whether a device asked too soon after its last passphrase.
func (k *homeWifi) paced(device string) bool {
	now := k.now()
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.last == nil {
		k.last = map[string]time.Time{}
	}
	if now.Sub(k.last[device]) < wifiPace {
		return true
	}
	k.last[device] = now
	return false
}

// answer gives the network's name, and with key its passphrase.
func (k *homeWifi) answer(w http.ResponseWriter, device string, key bool) {
	if key && k.paced(device) {
		sendProblem(w, 429, "Asked again too soon. Try once more.")
		return
	}
	h, err := k.current()
	switch {
	case errors.Is(err, errNoHomeWifi):
		sendProblem(w, 404, "The Mac has no home Wi-Fi details to give. Ask the Overseer to set them.")
	case errors.Is(err, errHomeWifiExpired):
		log.Printf("home wifi: %v", err)
		sendProblem(w, 404, "The home Wi-Fi details on the Mac have expired. Ask the Overseer to set them again.")
	case err != nil:
		log.Printf("home wifi for device %s: %v", device, err)
		sendProblem(w, 500, "The Mac could not read the home Wi-Fi details.")
	case !key:
		sendJSON(w, record{"ssid": h.SSID, "until": h.Until.UnixMilli()})
	default:
		log.Printf("home wifi %q given to device %s", h.SSID, device)
		sendHomeWifi(w, h, k.now())
	}
}

func sendHomeWifi(w http.ResponseWriter, h HomeWifi, now time.Time) {
	ttl := min(h.Until.Sub(now), wifiTTL)
	sendJSON(w, record{"ssid": h.SSID, "key": h.Key, "until": h.Until.UnixMilli(), "ttl": int(ttl / time.Second)})
}

// wifiHost reports whether the request is from a native Android host that
// keeps the passphrase to the rules. It is what the request says of itself:
// it keeps out other platforms, web pages and older builds, not a thief of
// the token.
func wifiHost(r *http.Request) bool {
	if !nativeRequest(r) || r.Header.Get(clientHeader) != "android" {
		return false
	}
	var said struct {
		LocalWifi int `json:"local_wifi"`
	}
	return json.NewDecoder(io.LimitReader(r.Body, 256)).Decode(&said) == nil && said.LocalWifi >= wifiHostVersion
}

const wifiDeviceProblem = "The Mac does not give this device the home Wi-Fi. Ask the Overseer to allow it."

const wifiHostProblem = "This app cannot set up the inverters’ Wi-Fi. Update it."

func (s *Server) wifiAnswer(w http.ResponseWriter, r *http.Request, key bool) {
	dev, status := s.paired(r)
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	if !dev.Chat {
		w.WriteHeader(403)
		return
	}
	// Only a device the owner named has the home network, whatever it says
	// of its host: a pad token alone is not enough (wifi_devices).
	if !slices.Contains(s.config.WifiDevices, dev.ID) {
		log.Printf("home wifi: refused device %s: not in wifi_devices", dev.ID)
		sendProblem(w, 403, wifiDeviceProblem)
		return
	}
	if !wifiHost(r) {
		sendProblem(w, 403, wifiHostProblem)
		return
	}
	keptHomeWifi.answer(w, dev.ID, key)
}

func (s *Server) wifiCredential(w http.ResponseWriter, r *http.Request) { s.wifiAnswer(w, r, true) }
func (s *Server) wifiNetwork(w http.ResponseWriter, r *http.Request)    { s.wifiAnswer(w, r, false) }

// The lab's home network is made up and the same every run, so a journey
// can check what a stand-in module was sent.
const LabHomeSSID, LabHomeKey = "Lab Home", "lab-passphrase-0001"

func (l *session) wifiAnswer(w http.ResponseWriter, r *http.Request, key bool) {
	l.mu.Lock()
	ok := l.allow(w, r)
	l.mu.Unlock()
	if !ok {
		return
	}
	if !wifiHost(r) {
		sendProblem(w, 403, wifiHostProblem)
		return
	}
	now := time.Now()
	h := HomeWifi{SSID: LabHomeSSID, Key: LabHomeKey, Until: now.Add(HomeWifiDays * 24 * time.Hour)}
	if !key {
		sendJSON(w, record{"ssid": h.SSID, "until": h.Until.UnixMilli()})
		return
	}
	sendHomeWifi(w, h, now)
}

func (l *session) wifiCredential(w http.ResponseWriter, r *http.Request) { l.wifiAnswer(w, r, true) }
func (l *session) wifiNetwork(w http.ResponseWriter, r *http.Request)    { l.wifiAnswer(w, r, false) }

// HomeWifiSummary is what may be said of the kept network: never the passphrase.
func HomeWifiSummary(h HomeWifi) string {
	return fmt.Sprintf("%q, kept until %s", h.SSID, h.Until.Local().Format(time.DateTime))
}
