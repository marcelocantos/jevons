// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A picture is named by the SHA-256 of its bytes. The file is that name.
// The chat database's picture row is the fact both pads see.

const maxPictureBytes = 10 << 20

var pictureTypes = map[string]bool{
	"image/gif": true, "image/jpeg": true, "image/png": true, "image/webp": true,
}

func (l *session) pictureFolder() (string, error) {
	if l.pictureDir == "" {
		dir, err := os.MkdirTemp("", "jevons-pictures-")
		if err != nil {
			return "", err
		}
		l.pictureDir = dir
		l.pictureTemp = true
	}
	if err := os.MkdirAll(l.pictureDir, 0o700); err != nil {
		return "", err
	}
	return l.pictureDir, nil
}

func (l *session) pictureThread() string {
	if l.user != nil {
		return l.user.service.config.Thread
	}
	return l.conversation()
}

func writePicture(dir, handle string, raw []byte) error {
	tmp, err := os.CreateTemp(dir, ".pic-")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err = tmp.Write(raw); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(name, filepath.Join(dir, handle))
}

func pictureName(handle string) bool {
	if len(handle) != 64 {
		return false
	}
	for _, c := range handle {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// keepImage stores one image and names it by its bytes. A second upload of
// the same bytes is the same picture. Called with the session lock held.
func (l *session) keepImage(dataB64, clientThread string) (int, any, error) {
	thread := l.pictureThread()
	if thread == "" || (clientThread != "" && clientThread != thread) {
		return 422, "That picture is for another conversation.", nil
	}
	if base64.StdEncoding.DecodedLen(len(dataB64)) > maxPictureBytes {
		return 413, "The image is too large.", nil
	}
	raw, err := base64.StdEncoding.DecodeString(dataB64)
	if err != nil || len(raw) == 0 {
		return 400, "That is not an image.", nil
	}
	if len(raw) > maxPictureBytes {
		return 413, "The image is too large.", nil
	}
	mime := sniffed(raw)
	if !pictureTypes[mime] {
		return 400, "This image has to be a JPEG, PNG, GIF or WebP.", nil
	}
	if raw, err = upright(raw, mime); err != nil {
		return 400, "That image could not be read.", nil
	}
	width, height := picturePixels(raw)
	sum := sha256.Sum256(raw)
	handle := hex.EncodeToString(sum[:])
	dir, err := l.pictureFolder()
	if err != nil {
		return 500, nil, err
	}
	if l.user != nil && l.user.service.pictures != nil {
		book := l.user.service.pictures
		book.expire(dir, time.Now())
		f := pictureFact{Hash: handle, Mime: mime, Thread: thread, Bytes: int64(len(raw)), Width: width, Height: height, At: time.Now().UTC()}
		if err := book.stage(dir, f, raw); err != nil {
			if errors.Is(err, errStageFull) {
				return 413, "Too many images are waiting to be sent.", nil
			}
			return 500, nil, err
		}
		go l.user.service.sharePictures()
	} else if err := writePicture(dir, handle, raw); err != nil {
		return 500, nil, err
	}
	if l.chat != nil {
		err = l.chat.db.Exec(`INSERT INTO picture (hash, mime, width, height, thread_id, message_id)
			VALUES (?, ?, ?, ?, ?, '')
			ON CONFLICT(hash) DO UPDATE SET mime = excluded.mime, width = excluded.width, height = excluded.height,
				thread_id = excluded.thread_id, message_id = '', crop = ''`,
			handle, mime, width, height, thread)
		if err != nil {
			return 500, nil, err
		}
	}
	return 200, record{"handle": handle}, nil
}

func sniffed(raw []byte) string {
	mime := http.DetectContentType(raw)
	if i := strings.Index(mime, ";"); i >= 0 {
		mime = mime[:i]
	}
	return mime
}

func (l *session) pictureBytes(hash string) ([]byte, string, error) {
	if !pictureName(hash) {
		return nil, "", os.ErrNotExist
	}
	dir, err := l.pictureFolder()
	if err != nil {
		return nil, "", err
	}
	return readPicture(dir, hash)
}

func readPicture(dir, hash string) ([]byte, string, error) {
	if !pictureName(hash) {
		return nil, "", os.ErrNotExist
	}
	data, err := os.ReadFile(filepath.Join(dir, hash))
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != hash {
		return nil, "", os.ErrNotExist
	}
	mime := sniffed(data)
	if !pictureTypes[mime] {
		return nil, "", os.ErrNotExist
	}
	return data, mime, nil
}

// pictureRecord is this conversation's row for the hash. The caller holds
// the session lock. An empty owner is not a match.
func (l *session) pictureRecord(handle string) (string, bool) {
	if l.chat == nil || !pictureName(handle) {
		return "", false
	}
	want := l.pictureThread()
	if want == "" {
		return "", false
	}
	if l.user != nil && l.user.service.pictures != nil {
		if f, ok := l.user.service.pictures.get(handle); !ok || f.Thread != want || f.Drop {
			return "", false
		}
	}
	for r := range l.chat.db.Rows("SELECT thread_id, mime FROM picture WHERE hash = ?", handle) {
		if err := r.Err(); err != nil {
			log.Printf("could not look for a picture: %v", err)
			return "", false
		}
		if r.Text(0) != want || !pictureTypes[r.Text(1)] {
			return "", false
		}
		return r.Text(1), true
	}
	return "", false
}

// dropImage forgets a staged picture that was never sent. A sent one stays.
func (l *session) dropImage(handle string) (int, any, error) {
	if !pictureName(handle) {
		return 200, record{"discarded": true}, nil
	}
	thread := l.pictureThread()
	if l.user != nil && l.user.service.pictures != nil {
		book := l.user.service.pictures
		if err := book.discard(l.pictureDir, handle); err != nil {
			return 500, nil, err
		}
		go l.user.service.sharePictures()
		if l.chat != nil {
			if err := book.apply(l.chat.db); err != nil {
				return 500, nil, err
			}
		}
		return 200, record{"discarded": true}, nil
	} else if mime, ok := l.pictureRecord(handle); ok && mime != "" {
		sent := false
		for r := range l.chat.db.Rows("SELECT message_id FROM picture WHERE hash = ? AND thread_id = ?", handle, thread) {
			if err := r.Err(); err != nil {
				return 500, nil, err
			}
			sent = r.Text(0) != ""
		}
		if !sent {
			if dir, err := l.pictureFolder(); err == nil {
				_ = os.Remove(filepath.Join(dir, handle))
			}
		}
	}
	if l.chat != nil && thread != "" {
		if err := l.chat.db.Exec("DELETE FROM picture WHERE hash = ? AND message_id = '' AND thread_id = ?", handle, thread); err != nil {
			return 500, nil, err
		}
	}
	return 200, record{"discarded": true}, nil
}

func (l *session) serveAttachment(w http.ResponseWriter, r *http.Request) {
	handle := r.URL.Query().Get("handle")
	crop, long, area, view, err := pictureView(r.URL.Query())
	if err != nil {
		http.Error(w, "No such view.", http.StatusBadRequest)
		return
	}
	l.mu.Lock()
	if l.closed || !pictureName(handle) {
		l.mu.Unlock()
		http.Error(w, "No such image.", http.StatusNotFound)
		return
	}
	mime, ok := l.pictureRecord(handle)
	dir := l.pictureDir
	l.mu.Unlock()
	if !ok || dir == "" || !pictureTypes[mime] {
		http.Error(w, "No such image.", http.StatusNotFound)
		return
	}
	data, err := os.ReadFile(filepath.Join(dir, handle))
	if err != nil {
		http.Error(w, "No such image.", http.StatusNotFound)
		return
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != handle || sniffed(data) != mime {
		http.Error(w, "No such image.", http.StatusNotFound)
		return
	}
	if view {
		out, kind, err := renderedView(dir, handle, data, mime, crop, long, area)
		if err == nil {
			data, mime = out, kind
		} else if !crop.Empty() {
			http.Error(w, "No such view.", http.StatusNotFound)
			return
		}
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func (s *Server) attachment(w http.ResponseWriter, r *http.Request) {
	dev, status := s.paired(r)
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	if !dev.Chat {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	s.mu.Lock()
	p := s.sessions[dev.ID]
	s.mu.Unlock()
	if p == nil {
		http.Error(w, "No such image.", http.StatusNotFound)
		return
	}
	p.serveAttachment(w, r)
}
