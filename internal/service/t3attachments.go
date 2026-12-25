// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
)

// What was attached to a T3 message. T3's thread read (t3_thread_read) does
// not carry attachments, so they are read from T3's own database, read-only,
// by message id; the files are in T3's attachments folder beside it. The
// pictures go to the pads as reply_image rows (replyimages.go), so no pad
// holds a T3 credential or asks T3 for anything.

// t3Data is T3's data folder. Tests replace it.
var t3Data = func() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".t3", "userdata")
}

const (
	attachmentReadFor = 3 * time.Second
	// attachmentsRemembered is the most messages' attachments remembered
	// before they are all forgotten and read again.
	attachmentsRemembered = 4 * messageKeep
	// A user message of the last attachmentRecent with nothing found is
	// asked about attachmentLooks times in all, waiting attachmentAgain and
	// then twice as long each time: its row may be written after the thread
	// first lists it.
	attachmentRecent = 2 * time.Minute
	attachmentLooks  = 5
	attachmentAgain  = time.Second
)

var attachmentIDForm = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// attachmentBook remembers what each message had, the answer "nothing"
// included. A message is asked about again when it changes, and a recent one
// with nothing a few more times. Used by the thread watcher only.
type attachmentBook struct {
	of     map[string]attachmentSeen
	failed bool
	// now is time.Now; tests replace it.
	now func() time.Time
}

type attachmentSeen struct {
	list []conversation.Attachment
	// stamp is the message as it was when asked about; looks how often it
	// was asked so; again when to ask once more (zero: not until it changes).
	stamp string
	looks int
	again time.Time
}

func attachmentStamp(i conversation.Item) string {
	return i.Status + "|" + i.UpdatedAt.Format(time.RFC3339Nano)
}

// fill gives each message of the thread's items what was attached to it,
// asking the database only about messages not yet answered for.
func (b *attachmentBook) fill(ctx context.Context, thread string, items []conversation.Item) {
	if b.of == nil || len(b.of) > attachmentsRemembered {
		b.of = map[string]attachmentSeen{}
	}
	now := time.Now()
	if b.now != nil {
		now = b.now()
	}
	var ask []conversation.Item
	var ids []string
	// (A message copied from another thread is that thread's row.)
	threads := []string{thread}
	for _, i := range items {
		if !attachable(i) || len(i.Attachments) != 0 {
			continue
		}
		seen, known := b.of[i.MessageID]
		if known && seen.stamp == attachmentStamp(i) && (seen.again.IsZero() || now.Before(seen.again)) {
			continue
		}
		ask = append(ask, i)
		ids = append(ids, i.MessageID)
		if i.SourceThreadID != "" && !slices.Contains(threads, i.SourceThreadID) {
			threads = append(threads, i.SourceThreadID)
		}
	}
	if len(ask) > 0 {
		got, err := readAttachments(ctx, threads, ids)
		if err != nil {
			if !b.failed {
				log.Printf("reading what was attached to messages: %v", err)
			}
			b.failed = true
		} else {
			b.failed = false
			for _, i := range ask {
				stamp := attachmentStamp(i)
				seen := attachmentSeen{list: got[i.MessageID], stamp: stamp, looks: 1}
				if before := b.of[i.MessageID]; before.stamp == stamp {
					seen.looks = before.looks + 1
				}
				if len(seen.list) == 0 && i.Type == "user_message" && seen.looks < attachmentLooks && now.Sub(i.UpdatedAt) < attachmentRecent {
					seen.again = now.Add(attachmentAgain << (seen.looks - 1))
				}
				b.of[i.MessageID] = seen
			}
		}
	}
	for n := range items {
		if i := &items[n]; attachable(*i) && len(i.Attachments) == 0 {
			i.Attachments = b.of[i.MessageID].list
		}
	}
}

func attachable(i conversation.Item) bool {
	return i.MessageID != "" && (i.Type == "user_message" || i.Type == "assistant_message")
}

func sqlList(values []string) string {
	quoted := make([]string, len(values))
	for n, v := range values {
		quoted[n] = "'" + strings.ReplaceAll(v, "'", "''") + "'"
	}
	return strings.Join(quoted, ",")
}

func readAttachments(ctx context.Context, threads, ids []string) (map[string][]conversation.Attachment, error) {
	dir := t3Data()
	db := filepath.Join(dir, "statev2.sqlite")
	if dir == "" {
		return nil, nil
	}
	if _, err := os.Stat(db); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, attachmentReadFor)
	defer cancel()
	// (-init: no ~/.sqliterc is read.)
	out, err := exec.CommandContext(ctx, "/usr/bin/sqlite3", "-init", "/dev/null", "-readonly", "-json", "-cmd", ".timeout 2000", db,
		"SELECT message_id, json_extract(payload_json, '$.attachments') AS attachments, "+
			"json_extract(payload_json, '$.context.records') AS records FROM orchestration_v2_projection_messages "+
			"WHERE message_id IN ("+sqlList(ids)+") AND thread_id IN ("+sqlList(threads)+") "+
			"AND json_array_length(payload_json, '$.attachments') > 0").Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return nil, errors.New(strings.TrimSpace(string(exit.Stderr)))
		}
		return nil, err
	}
	var rows []struct {
		MessageID   string `json:"message_id"`
		Attachments string `json:"attachments"`
		// Records is what the text's t3-context links name.
		Records *string `json:"records"`
	}
	if len(bytes.TrimSpace(out)) > 0 {
		if err := json.Unmarshal(out, &rows); err != nil {
			return nil, err
		}
	}
	found := map[string][]conversation.Attachment{}
	for _, r := range rows {
		var list []conversation.Attachment
		if err := json.Unmarshal([]byte(r.Attachments), &list); err != nil {
			return nil, err
		}
		var records []struct{ ContextID, AttachmentID string }
		if r.Records != nil {
			if err := json.Unmarshal([]byte(*r.Records), &records); err != nil {
				return nil, err
			}
		}
		for n := range list {
			for _, ref := range records {
				if ref.AttachmentID == list[n].ID {
					list[n].ContextID = ref.ContextID
				}
			}
		}
		found[r.MessageID] = list
	}
	return found, nil
}

// attachmentPath is the file T3 keeps an image attachment in: its id, with
// the extension T3 gave it. Where no such file is there, the path its type
// says, so the pad says the image cannot be had.
func attachmentPath(a conversation.Attachment) string {
	dir := t3Data()
	if dir == "" || !attachmentIDForm.MatchString(a.ID) {
		return ""
	}
	base := filepath.Join(dir, "attachments", a.ID)
	for _, ext := range []string{".png", ".jpg", ".jpeg", ".webp", ".gif", ".heic", ".heif", ".avif", ".bmp", ".tif", ".tiff", ".svg"} {
		if _, err := os.Stat(base + ext); err == nil {
			return base + ext
		}
	}
	switch a.MimeType {
	case "image/jpeg":
		return base + ".jpg"
	}
	_, sub, _ := strings.Cut(a.MimeType, "/")
	if !attachmentIDForm.MatchString(sub) {
		sub = "png"
	}
	return base + "." + sub
}

func isImage(a conversation.Attachment) bool {
	return a.Type == "image" || strings.HasPrefix(a.MimeType, "image/")
}

// attachedTo splits what was attached to a message into the image files to
// draw and the names of everything else.
func attachedTo(i conversation.Item) (images, others []string) {
	for _, a := range i.Attachments {
		if isImage(a) {
			if p := attachmentPath(a); p != "" {
				images = append(images, p)
				continue
			}
		}
		name := a.Name
		if name == "" {
			name = "attachment"
		}
		others = append(others, name)
	}
	return images, others
}
