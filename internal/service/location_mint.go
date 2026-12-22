// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/marcelocantos/jevons/internal/liveloc"
)

// POST /v1/location/create starts a share on the public host. The phone
// sends the public id, the write token, its hash, the deadline and the
// first sealed blob. The Mac alone holds the create key, puts the share
// on the host, and keeps the write token so any device can stop it. The
// phone never holds the long-lived key: a lost phone cannot start a new
// share. The secret and the link never travel on this path.
//
// A refusal is {"problem": words the owner can act on}. Success is
// {"origin": the configured relay}.

type locationCreate struct {
	Request   string `json:"request_id,omitempty"`
	ID        string `json:"id"`
	Write     string `json:"write"`
	WriteHash string `json:"write_hash"`
	Until     int64  `json:"until"`
	Blob      string `json:"blob"`
	// The Signal role the link will be sealed for, if it is not self.
	To string `json:"to,omitempty"`
}

func (s *Server) locationCreate(w http.ResponseWriter, r *http.Request) {
	dev, status := s.paired(r)
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	if !dev.Chat {
		w.WriteHeader(403)
		return
	}
	mintLocation(w, r, s.location, s.config.LocationRelay, func() (string, error) {
		return createKeyForRelay(s.config.LocationRelay, liveloc.CreateKey)
	}, dev.ID)
}

// createKeyForRelay reads the login-keychain create key only for the
// production relay. Any other origin, including a lab, must supply its
// own key and must not see this one.
func createKeyForRelay(relay string, production func() (string, error)) (string, error) {
	if relay != signalRelay {
		return "", errCreateKeyBound
	}
	return production()
}

func (l *session) locationCreate(w http.ResponseWriter, r *http.Request) {
	l.mu.Lock()
	ok := l.allow(w, r)
	relay, key := l.locationRelay, l.locationKey
	l.mu.Unlock()
	if !ok {
		return
	}
	mintLocation(w, r, l.location, relay, func() (string, error) {
		if key == "" {
			return "", errNoLabLocation
		}
		return key, nil
	}, "lab")
}

var errNoLabLocation = errString("the lab has no location host")
var errCreateKeyBound = errString("the create key is only for the production relay")

type errString string

func (e errString) Error() string { return string(e) }

func mintLocation(w http.ResponseWriter, r *http.Request, location *sharedLocation, relay string, key func() (string, error), device string) {
	if location == nil || relay == "" || liveloc.CredentialBound(relay) != nil {
		sendProblem(w, 404, "This Mac is not set up to start a live location share.")
		return
	}
	var req locationCreate
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil {
		sendProblem(w, 400, "The share request was not readable.")
		return
	}
	if !locationID.MatchString(req.ID) || req.Write == "" || req.WriteHash == "" {
		sendProblem(w, 400, "The share request was incomplete.")
		return
	}
	blob, err := base64.RawURLEncoding.DecodeString(req.Blob)
	if err != nil || len(blob) != liveloc.BlobSize {
		sendProblem(w, 400, "The first sealed position was not a share blob.")
		return
	}
	if req.To != "" && !signalRole(req.To) {
		sendProblem(w, 400, "A link can go only to you or your wife.")
		return
	}
	now := time.Now()
	until := time.UnixMilli(req.Until)
	minimum := 5 * time.Minute
	if req.Request != "" {
		if location.authorize == nil || location.authorize(device, req, false) != nil {
			sendProblem(w, 403, "This location request is no longer valid.")
			return
		}
		// The requested duration was checked at the socket. The phone
		// already started its clock before this HTTP round trip.
		minimum = 0
	} else if req.To == signalWife && (location.authorize == nil || location.authorize(device, req, false) != nil) {
		sendProblem(w, 403, "Only your phone can share your location with your wife.")
		return
	}
	if until.Before(now.Add(minimum)) || until.After(now.Add(locationLongest)) {
		sendProblem(w, 400, "A share lasts from five minutes to a day.")
		return
	}
	createKey, err := key()
	if err != nil {
		if errors.Is(err, errCreateKeyBound) {
			sendProblem(w, 404, "This Mac is not set up to start a live location share.")
			return
		}
		sendProblem(w, 404, "The Mac has no live location create key.")
		return
	}
	share := liveloc.Share{ID: req.ID, Write: req.Write}
	if share.WriteHash() != req.WriteHash {
		sendProblem(w, 400, "The share request was incomplete.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if err := (liveloc.Relay{Origin: relay}).Start(ctx, share, createKey, until, blob); err != nil {
		sendProblem(w, 404, "The location host refused to start the share.")
		return
	}
	if err := location.rememberMint(device, req); err != nil {
		// The host already accepted this share. Stop it with this request's
		// token so a failed save does not leave an orphan the Mac cannot name.
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 15*time.Second)
		if stopErr := (liveloc.Relay{Origin: relay}).Stop(stopCtx, share); stopErr != nil {
			log.Printf("location: a share the Mac could not save is still on the host (%s): %v", req.ID, stopErr)
		}
		stopCancel()
		sendProblem(w, 500, "The Mac could not save this share. Start a new share.")
		return
	}
	if req.Request != "" && location.authorize(device, req, true) != nil {
		// Stop may have raced the relay. Never release this mint to the phone.
		at := time.Now()
		if _, err := location.note("local", nil, map[string]int64{req.ID: at.UnixMilli()}, at); err != nil {
			log.Printf("cannot persist cancelled mint: %v", err)
		}
		location.settle(at)
		sendProblem(w, 403, "This location request was cancelled or expired.")
		return
	}
	sendJSON(w, record{"origin": relay})
}
