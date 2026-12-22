// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Package liveloc is the owner's side of a live location share
// (docs/design/live-location.md): the link's secret and what comes from
// it, the sealed position the public host stores without being able to
// read, and the requests that start, update and stop a share there.
//
// A credential travels only with the bound it was minted for, and dies
// with that bound. The link yields an id and a read key. The write token
// is a separate random value, not a function of the secret.
//
// This is the reference the Android host is held to. relay/vectors.json
// fixes the bytes for it, for this package and for the page
// (relay/client/seal.js).
package liveloc

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"strings"
)

const (
	info        = "jevons-live-location/v1/"
	version     = 1
	maxSequence = 1<<53 - 1 // Largest safe integer on the page.
	// plainSize is the length every sealed message is padded to, so a
	// blob's size says nothing about what it holds.
	plainSize = 160
	// BlobSize is the length of every sealed blob.
	BlobSize = 1 + 12 + plainSize + 16
)

var b64 = base64.RawURLEncoding

// Share is one live location. ID and the read key come from the secret.
// Write updates or deletes the share and is not derived from the secret:
// a link does not grant it. Neither value opens a position, and neither
// gives the secret.
type Share struct {
	Secret []byte
	ID     string
	Write  string
	key    []byte
}

// Message is what a blob says once opened. State is "wait" before the
// first position and "live" after it. At and Until are Unix milliseconds
// by the sender's clock, and Every is the seconds between updates, so the
// page knows when a position is late. Seq starts at zero for "wait"
// and increases on every fix, including after the track loops.
type Message struct {
	Seq      uint64  `json:"seq"`
	State    string  `json:"s"`
	Lat      float64 `json:"lat,omitempty"`
	Lon      float64 `json:"lon,omitempty"`
	Accuracy float64 `json:"acc,omitempty"`
	At       int64   `json:"at,omitempty"`
	Until    int64   `json:"until"`
	Every    int     `json:"every,omitempty"`
}

// New makes a share. The secret and the write token are independent
// 256-bit random values. The secret becomes the link; the write token
// does not.
func New() (Share, error) {
	secret := make([]byte, 32)
	write := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return Share{}, err
	}
	if _, err := rand.Read(write); err != nil {
		return Share{}, err
	}
	s, err := FromSecret(secret)
	if err != nil {
		return Share{}, err
	}
	s.Write = b64.EncodeToString(write)
	return s, nil
}

// FromSecret derives a share's id and read key from its secret. It does
// not produce a write token: holding the link is not authority to publish
// or to delete.
func FromSecret(secret []byte) (Share, error) {
	if len(secret) != 32 {
		return Share{}, errors.New("a share secret is 32 bytes")
	}
	expand := func(label string, n int) ([]byte, error) {
		return hkdf.Key(sha256.New, secret, nil, info+label, n)
	}
	id, err := expand("id", 16)
	if err != nil {
		return Share{}, err
	}
	key, err := expand("key", 32)
	if err != nil {
		return Share{}, err
	}
	return Share{Secret: secret, ID: b64.EncodeToString(id), key: key}, nil
}

// MarshalJSON emits latitude and longitude for a live position, including
// a position at 0,0. A wait message has no position, so those fields stay
// absent. encoding/json's omitempty would drop a real fix at the origin.
func (m Message) MarshalJSON() ([]byte, error) {
	type wire struct {
		Seq      uint64   `json:"seq"`
		State    string   `json:"s"`
		Lat      *float64 `json:"lat,omitempty"`
		Lon      *float64 `json:"lon,omitempty"`
		Accuracy float64  `json:"acc,omitempty"`
		At       int64    `json:"at,omitempty"`
		Until    int64    `json:"until"`
		Every    int      `json:"every,omitempty"`
	}
	w := wire{Seq: m.Seq, State: m.State, Accuracy: m.Accuracy, At: m.At, Until: m.Until, Every: m.Every}
	if m.State == "live" {
		lat, lon := m.Lat, m.Lon
		w.Lat, w.Lon = &lat, &lon
	}
	return json.Marshal(w)
}

// Link is what the recipient is sent. The secret is in the fragment, which
// a browser never puts in a request, so no host, log or Referer has it.
func (s Share) Link(origin string) string {
	return strings.TrimRight(origin, "/") + "/s#" + b64.EncodeToString(s.Secret)
}

// FromLink reads a link back into the host's origin and the share.
func FromLink(link string) (string, Share, error) {
	u, err := url.Parse(link)
	if err != nil || u.Scheme == "" || u.Host == "" || u.Path != "/s" {
		return "", Share{}, errors.New("not a live location link")
	}
	secret, err := b64.DecodeString(u.Fragment)
	if err != nil {
		return "", Share{}, errors.New("not a live location link")
	}
	share, err := FromSecret(secret)
	return u.Scheme + "://" + u.Host, share, err
}

// WriteHash is what the host keeps to recognise the write token.
func (s Share) WriteHash() string {
	sum := sha256.Sum256([]byte(s.Write))
	return hex.EncodeToString(sum[:])
}

func (s Share) aead() (cipher.AEAD, error) {
	block, err := aes.NewCipher(s.key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// Seal encrypts a message for the share: one version byte, a 12-byte
// random nonce, then AES-256-GCM over the message padded to a fixed
// length, with the share's id bound in.
func (s Share) Seal(m Message) ([]byte, error) {
	return s.seal(m, rand.Reader)
}

func (s Share) seal(m Message, random io.Reader) ([]byte, error) {
	if (m.State == "wait") != (m.Seq == 0) || m.Seq > maxSequence {
		return nil, errors.New("invalid position sequence")
	}
	plain, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	if len(plain) > plainSize {
		return nil, errors.New("message too long to seal")
	}
	plain = append(plain, strings.Repeat(" ", plainSize-len(plain))...)
	aead, err := s.aead()
	if err != nil {
		return nil, err
	}
	blob := make([]byte, 13, BlobSize)
	blob[0] = version
	if _, err := io.ReadFull(random, blob[1:13]); err != nil {
		return nil, err
	}
	return aead.Seal(blob, blob[1:13], plain, []byte(s.ID)), nil
}

// Open reads a blob sealed for this share, and fails on any other bytes.
func (s Share) Open(blob []byte) (Message, error) {
	var m Message
	if len(blob) < 13+16 || blob[0] != version {
		return m, errors.New("not a sealed position")
	}
	aead, err := s.aead()
	if err != nil {
		return m, err
	}
	plain, err := aead.Open(nil, blob[1:13], blob[13:], []byte(s.ID))
	if err != nil {
		return m, errors.New("not sealed for this share")
	}
	return m, json.Unmarshal(plain, &m)
}
