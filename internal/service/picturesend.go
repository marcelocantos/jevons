// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/marcelocantos/jevons/internal/conversation"
)

// A staged picture belongs to this conversation. The bytes are one file,
// named by their SHA-256. The journal and every device's chat row carry
// the same hash. The server stamps the conversation; a client-sent thread
// is not the owner.

const (
	maxStagedPictures = 32
	maxStagedBytes    = 100 << 20
	stagedPictureTTL  = 24 * time.Hour
)

type pictureFact struct {
	Hash, Mime, Thread, Message string
	Bytes                       int64
	Width, Height               int    `json:",omitempty"`
	Crop                        string `json:",omitempty"` // of the current draft's use, x,y,w,h
	At                          time.Time
	Drop                        bool `json:"drop,omitempty"`
}

type pictureBook struct {
	words   *ownerWords
	mu      sync.Mutex
	path    string
	thread  string
	rows    map[string]pictureFact // Message is empty for the current shared draft
	sent    map[string]string      // a confirmed use protects the bytes across later drafts
	active  map[string]int         // sends reading these bytes outside the book lock
	dropped map[string]bool
}

// Each conversation controls expiry and discard independently, so it
// needs its own file names even for identical bytes.
func (s *Server) pictureDir() string {
	return filepath.Join(s.registry.Root, "pictures-"+digest(s.config.Thread))
}

// Earlier versions shared one directory. Link only bytes this thread
// already knows, leaving the old names for any other conversation.
func (s *Server) adoptPictures() error {
	old := filepath.Join(s.registry.Root, "pictures")
	if _, err := os.Stat(old); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	dir := s.pictureDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for hash := range s.pictures.rows {
		err := os.Link(filepath.Join(old, hash), filepath.Join(dir, hash))
		if err != nil && !os.IsExist(err) && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func (s *Server) picturesPath() string {
	return filepath.Join(s.registry.Root, "pictures-"+digest(s.config.Thread)+".jsonl")
}

func (s *Server) pictureSendsPath() string {
	return filepath.Join(s.registry.Root, "picture-sends-"+digest(s.config.Thread)+".jsonl")
}

func openPictureBook(path, thread string) (*pictureBook, error) {
	if thread == "" {
		return nil, errors.New("a picture needs a conversation")
	}
	b := &pictureBook{path: path, thread: thread, rows: map[string]pictureFact{},
		sent: map[string]string{}, active: map[string]int{}, dropped: map[string]bool{}}
	err := journal{path}.load(func(raw json.RawMessage) error {
		var f pictureFact
		if json.Unmarshal(raw, &f) != nil || !pictureName(f.Hash) || f.Thread != thread {
			return errors.New("invalid picture")
		}
		if f.Drop && b.sent[f.Hash] != "" {
			return errors.New("conflicting picture history")
		}
		b.record(f)
		return nil
	})
	if os.IsNotExist(err) {
		err = nil
	}
	return b, err
}

// Stage and discard are facts about the shared draft. Older journals also
// contain confirmed uses. A new stage never erases a previous use.
func (b *pictureBook) record(f pictureFact) {
	if f.Drop {
		delete(b.rows, f.Hash)
		b.dropped[f.Hash] = true
		return
	}
	if f.Message != "" {
		b.sent[f.Hash] = f.Message
	}
	delete(b.dropped, f.Hash)
	b.rows[f.Hash] = f
}

func (b *pictureBook) noteLocked(f pictureFact) error {
	if err := (journal{b.path}).append(f); err != nil {
		return err
	}
	b.record(f)
	return nil
}

func (b *pictureBook) get(hash string) (pictureFact, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	f, ok := b.rows[hash]
	return f, ok && f.Thread == b.thread
}

var errStageFull = errors.New("too many staged images")

func (b *pictureBook) stage(dir string, f pictureFact, data []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if f.Thread != b.thread || !pictureName(f.Hash) {
		return errors.New("invalid picture")
	}
	if _, exists := b.rows[f.Hash]; !exists {
		n, size := 0, f.Bytes
		for hash, row := range b.rows {
			if b.sent[hash] == "" {
				n++
				size += row.Bytes
			}
		}
		if n >= maxStagedPictures || size > maxStagedBytes {
			return errStageFull
		}
	}
	_, known := b.rows[f.Hash]
	if known {
		if _, _, err := readPicture(dir, f.Hash); err == nil {
			return b.noteLocked(f)
		}
	}
	if err := writePicture(dir, f.Hash, data); err != nil {
		return err
	}
	if err := b.noteLocked(f); err != nil {
		if !known {
			return errors.Join(err, os.Remove(filepath.Join(dir, f.Hash)))
		}
		return err
	}
	return nil
}

// Every message names its own hashes in the send journal. Replay that
// journal before expiry. A completed send retains the file even if a
// newer draft has staged it again, but cannot consume that newer draft.
func (b *pictureBook) claim(intent pictureIntent) {
	for _, hash := range intent.Hashes {
		if intent.T3 != "" {
			b.sent[hash] = intent.ID
		}
		if f, ok := b.rows[hash]; ok && !f.At.After(intent.At) {
			f.Message = intent.ID
			b.rows[hash] = f
		}
	}
}

func (b *pictureBook) using(intent pictureIntent) func() {
	b.mu.Lock()
	b.claim(intent)
	for _, hash := range intent.Hashes {
		b.active[hash]++
	}
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		for _, hash := range intent.Hashes {
			b.active[hash]--
			if b.active[hash] == 0 {
				delete(b.active, hash)
			}
		}
	}
}

// Check retention and unlink under the same lock that stages and claims.
// A discard of reused bytes removes just the new draft's reference.
func (b *pictureBook) discardLocked(dir string, f pictureFact) error {
	if sent := b.sent[f.Hash]; sent != "" {
		f.Message = sent
		return b.noteLocked(f)
	}
	if w := b.words; w != nil {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.unavailable {
			return errMissingOwner
		}
		for row := range w.db.Rows("SELECT 1 FROM owner_words WHERE thread_id=? AND replaced=0 AND instr(pictures,?)>0 LIMIT 1", b.thread, f.Hash) {
			if err := row.Err(); err != nil {
				return err
			}
			return nil
		}
	}
	if b.active[f.Hash] != 0 {
		return nil
	}
	if err := b.noteLocked(pictureFact{Hash: f.Hash, Thread: b.thread, Drop: true}); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, f.Hash)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (b *pictureBook) discard(dir, hash string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if f, ok := b.rows[hash]; ok && f.Message == "" {
		return b.discardLocked(dir, f)
	}
	return nil
}

func (b *pictureBook) expire(dir string, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for hash, f := range b.rows {
		if b.sent[hash] == "" && !f.At.IsZero() && now.Sub(f.At) > stagedPictureTTL {
			if err := b.discardLocked(dir, f); err != nil {
				log.Printf("expiring picture: %v", err)
			}
		}
	}
}

func (b *pictureBook) apply(db interface{ Exec(string, ...any) error }) error {
	b.mu.Lock()
	var rows []pictureFact
	for _, f := range b.rows {
		if f.Thread == b.thread {
			rows = append(rows, f)
		}
	}
	var dropped []string
	for hash := range b.dropped {
		dropped = append(dropped, hash)
	}
	b.mu.Unlock()
	for _, f := range rows {
		if err := db.Exec(`INSERT INTO picture (hash, mime, width, height, thread_id, message_id, crop)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(hash) DO UPDATE SET mime = excluded.mime,
				width = excluded.width, height = excluded.height, crop = excluded.crop,
				thread_id = excluded.thread_id,
				message_id = excluded.message_id`,
			f.Hash, f.Mime, f.Width, f.Height, f.Thread, f.Message, f.Crop); err != nil {
			return err
		}
	}
	for _, hash := range dropped {
		if err := db.Exec("DELETE FROM picture WHERE hash = ? AND thread_id = ?", hash, b.thread); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) sharePictures() {
	if s == nil || s.pictures == nil {
		return
	}
	for l := range s.eachOpenSession() { // l.mu held, session open
		if l.chat != nil && !l.closed {
			if err := s.pictures.apply(l.chat.db); err != nil {
				log.Printf("pictures: %v", err)
			}
		}
	}
}

// pictureRefs is each picture a message names, with its crop. A line that
// names a picture and cannot be made out is kept, for the send to refuse:
// dropping it would send the words without their picture.
func pictureRefs(s string) []string {
	var out []string
	for line := range strings.SplitSeq(s, "\n") {
		line = strings.TrimSpace(line)
		hash, _, _ := strings.Cut(line, "#")
		hash, _, _ = strings.Cut(hash, "~")
		if pictureName(hash) {
			out = append(out, line)
		}
	}
	return out
}

func sameHashes(a, b []string) bool {
	return slices.Equal(a, b)
}

func pictureExt(mime string) string {
	switch mime {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	default:
		return ".img"
	}
}

// pictureIntent is written before T3 is called. Attachment send has no retry
// key. A later attempt may settle only when the thread read shows one of
// these upload ids. t3_thread_read's timeline item does not carry
// attachments (OrchestratorMcpThreadTimelineItem), so a read that shows
// none cannot prove the send is absent.
type pictureIntent struct {
	ID, Text, T3 string
	Body         *string `json:",omitempty"` // unprefixed, including a picture with no words
	Hashes       []string
	Crops        []string `json:",omitempty"` // x,y,w,h for each hash, or empty; none cropped: absent
	Uploads      []string
	At           time.Time
}

// refs are the pictures as the pads name them, crops included.
func (i pictureIntent) refs() []string {
	out := append([]string{}, i.Hashes...)
	for n, crop := range i.Crops {
		if n < len(out) && crop != "" {
			out[n] += "#" + crop
		}
	}
	return out
}

// name takes the pictures a message names into the intent.
func (i *pictureIntent) name(refs []string) error {
	crops := make([]string, len(refs))
	cropped := false
	for n, s := range refs {
		ref, err := parsePictureRef(s)
		if err != nil {
			return err
		}
		i.Hashes = append(i.Hashes, ref.Hash)
		if !ref.Crop.Empty() {
			crops[n], cropped = cropText(ref.Crop), true
		}
	}
	if cropped {
		i.Crops = crops
	}
	return nil
}

// pictureSlot serialises every send of one owner message, the way an
// answer slot serialises one question.
type pictureSlot struct {
	send   sync.Mutex
	intent pictureIntent
}

var errPictureChanged = errors.New("picture message changed")

func (s *Server) loadPictureSends() error {
	s.pictureSlots = map[string]*pictureSlot{}
	err := journal{s.pictureSendsPath()}.load(func(raw json.RawMessage) error {
		var intent pictureIntent
		if json.Unmarshal(raw, &intent) != nil || intent.ID == "" || intent.Text == "" || len(intent.Hashes) == 0 {
			return errors.New("invalid picture send")
		}
		slot := s.pictureSlots[intent.ID]
		if slot == nil {
			s.pictureSlots[intent.ID] = &pictureSlot{intent: intent}
		} else {
			prev := slot.intent
			if prev.Text != intent.Text || !sameHashes(prev.refs(), intent.refs()) || (prev.T3 != "" && intent.T3 != prev.T3) {
				return errors.New("conflicting picture send")
			}
			if intent.T3 == "" {
				intent.T3 = prev.T3
			}
			intent.Uploads = unionUploads(prev.Uploads, intent.Uploads)
			slot.intent = intent
		}
		if s.pictures != nil {
			s.pictures.claim(intent)
		}
		if intent.T3 != "" {
			if have, exists := s.byID[intent.T3]; exists && len(have.Pictures) == 0 {
				// A receipt from before receipts named their pictures.
				have.Pictures = intent.refs()
				s.byID[intent.T3] = have
			} else if !exists {
				body := intent.Text
				if intent.Body != nil {
					body = *intent.Body
				} else if strings.HasPrefix(body, "📐") {
					// Earlier journals kept only the device-prefixed text.
					if _, words, ok := strings.Cut(body, ": "); ok {
						body = words
					}
				}
				s.byID[intent.T3] = receipt{ID: intent.T3, Body: body, Pictures: intent.refs()}
			}
		}
		return nil
	})
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func unionUploads(a, b []string) []string {
	out := append([]string{}, a...)
	for _, id := range b {
		if id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// lockPicture returns the slot with its send lock held. The intent is on
// disk before the slot remembers a new one. A retry whose text or pictures
// differ is refused.
func (s *Server) lockPicture(id, text string, refs []string) (*pictureSlot, error) {
	intent := pictureIntent{ID: id, Text: text, At: time.Now().UTC()}
	if err := intent.name(refs); err != nil {
		return nil, err
	}
	s.pictureMu.Lock()
	if s.pictureSlots == nil {
		s.pictureSlots = map[string]*pictureSlot{}
	}
	slot := s.pictureSlots[id]
	if slot == nil {
		slot = &pictureSlot{}
		s.pictureSlots[id] = slot
	}
	s.pictureMu.Unlock()
	if s.beforePictureLock != nil {
		s.beforePictureLock(&slot.send)
	}
	slot.send.Lock()
	if slot.intent.ID != "" {
		if slot.intent.Text != text || !sameHashes(slot.intent.refs(), intent.refs()) {
			slot.send.Unlock()
			return nil, errPictureChanged
		}
		return slot, nil
	}
	slot.intent = intent
	return slot, nil
}

func (s *Server) beginPictureSend(id, text string, hashes []string) error {
	slot, err := s.lockPicture(id, text, hashes)
	if err != nil {
		return err
	}
	slot.send.Unlock()
	return nil
}

func (s *Server) notePictureUploads(id string, uploads []string) error {
	s.pictureMu.Lock()
	slot := s.pictureSlots[id]
	s.pictureMu.Unlock()
	if slot == nil {
		return nil
	}
	slot.send.Lock()
	defer slot.send.Unlock()
	return s.writeUploads(slot, uploads)
}

func (s *Server) writeUploads(slot *pictureSlot, uploads []string) error {
	next := slot.intent
	next.Uploads = unionUploads(slot.intent.Uploads, uploads)
	if err := s.words.change(next.ID, "UPDATE owner_words SET uploads=?,wire_text=?,attempted_at=? WHERE id=?", encoded(next.Uploads), next.Text, time.Now().UnixMilli(), next.ID); err != nil {
		return err
	}
	slot.intent = next
	return nil
}

func (s *Server) finishPictureSend(slot *pictureSlot, t3, body string) error {
	if t3 == "" {
		return errors.New("picture send has no message id")
	}
	next := slot.intent
	if next.T3 != "" && next.T3 != t3 {
		return errors.New("conflicting picture send")
	}
	next.T3, next.Body = t3, &body
	if _, err := s.record(next.ID, landing{T3: t3}); err != nil {
		return err
	}
	slot.intent = next
	return nil
}

var errPictureUnread = errors.New("picture send not confirmed")

// A positive upload ID match is the only proof of delivery. The timeline
// can omit attachments, even on a page that contains some IDs. Without
// a match, refuse to send again. The text can be truncated or absent.
func findPictureMessage(ctx context.Context, client *conversation.Client, thread string, intent pictureIntent) (string, error) {
	var before *int
	for range 20 {
		page, err := client.ReadMessageIDs(ctx, thread, before)
		if err != nil || len(page.Items) == 0 {
			break
		}
		for _, item := range page.Items {
			if pictureLanded(item, intent) {
				return item.MessageID, nil
			}
		}
		oldest := page.Items[0].UpdatedAt
		if page.EarlierPosition == nil || (!oldest.IsZero() && oldest.Before(intent.At)) {
			break
		}
		before = page.EarlierPosition
	}
	return "", errPictureUnread
}

func pictureLanded(item conversation.Item, intent pictureIntent) bool {
	if item.Type != "user_message" || item.MessageID == "" || len(item.Attachments) == 0 {
		return false
	}
	for _, a := range item.Attachments {
		if a.ID != "" && slices.Contains(intent.Uploads, a.ID) {
			return true
		}
	}
	return false
}

const pictureGone = "The picture is no longer here. Attach it again."
const unconfirmedPicture = "Couldn't confirm this picture arrived. Check the conversation before sending again."

// Waiting for another sender and talking to T3 must both leave the
// session available for reading. The slot serialises the whole decision,
// through recording the outcome, including the case of a recovered send.
func (l *session) sendPictures(a action) (int, any, error) {
	p, b := l.user, a.Body
	s := p.service
	if len(b.Attachments) > 8 {
		return 422, "A message carries at most eight images.", nil
	}
	key := digest(p.dev.ID + "\x00" + b.Key)
	if wait, ok := l.sendRetry[key]; ok && time.Now().Before(wait.at) {
		return statusNotYet, nil, nil
	}
	previous := l.sendRetry[key]
	delete(l.sendRetry, key)
	for _, name := range b.Attachments {
		ref, err := parsePictureRef(name)
		if errors.Is(err, errBadCrop) {
			return 422, badCrop, nil
		}
		if _, ok := l.pictureRecord(ref.Hash); err != nil || !ok {
			return 422, pictureGone, nil
		}
	}
	marker := headerMarker(b.Spoken, b.Speaker)
	about, aboutName := b.About.ID, b.About.Name
	if about != "" && cardName(aboutName) == "" {
		aboutName = l.topicName(about)
	}
	text := padMessageWith(marker, p.dev.Name, about, aboutName, b.Text, messageRef(p.dev.ID, b.Key), s.drawingTags(b.Key, about))
	dir := l.pictureDir
	var found string
	var callErr error
	l.withT3(func(client *conversation.Client) {
		slot, err := s.lockPicture(b.Key, text, b.Attachments)
		if err != nil {
			callErr = err
			return
		}
		defer slot.send.Unlock()
		if slot.intent.T3 != "" {
			found = slot.intent.T3
			return
		}
		release := s.pictures.using(slot.intent)
		defer release()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if len(slot.intent.Uploads) > 0 {
			found, callErr = findPictureMessage(ctx, client, s.config.Thread, slot.intent)
		} else {
			found, callErr = s.uploadPictures(ctx, client, dir, slot, a.requestID)
		}
		if callErr != nil {
			return
		}
		if err := s.finishPictureSend(slot, found, b.Text); err != nil {
			s.storageProblem()
			callErr = errPictureUnread
			return
		}
		s.pictures.mu.Lock()
		s.pictures.claim(slot.intent)
		s.pictures.mu.Unlock()

	})
	// An owner_message spends the shared stage even if it is refused.
	// Its own hashes remain available to Send again.
	if err := s.pictures.apply(l.chat.db); err != nil {
		log.Printf("projecting picture use: %v", err)
	}
	go s.sharePictures()
	switch {
	case errors.Is(callErr, errPictureChanged):
		return 409, "That message changed.", nil
	case errors.Is(callErr, errPictureUnread):
		return 422, unconfirmedPicture, nil
	case errors.Is(callErr, errBadCrop):
		return 422, badCrop, nil
	case errors.Is(callErr, os.ErrNotExist):
		return 422, pictureGone, nil
	case callErr != nil:
		if denied, why := t3Refused(callErr); denied {
			return 422, why, nil
		}
		if l.sendRetry == nil {
			l.sendRetry = map[string]sendRetry{}
		}
		l.sendRetry[key] = previous.after()
		return statusNotYet, nil, nil
	}
	return 200, record{"message_id": found}, nil
}

// Only preparation can be retried. Once T3 may have accepted the
// message, another call without an idempotency key risks a duplicate.
func (s *Server) uploadPictures(ctx context.Context, client *conversation.Client, dir string, slot *pictureSlot, requestID string) (string, error) {
	// T3 attachment sends always steer a running turn. Leave the picture
	// staged for normal retry before uploading or recording an attempt.
	pending, err := client.OwnerInputPending(ctx, s.config.Thread)
	if err != nil {
		return "", err
	}
	if pending {
		return "", errors.New("waiting for owner input")
	}
	var atts []conversation.OutgoingImage
	var uploads []string
	for _, s := range slot.intent.refs() {
		ref, err := parsePictureRef(s)
		if err != nil {
			return "", err
		}
		data, name, mime, err := agentPicture(dir, ref)
		if err != nil {
			return "", err
		}
		id, rel, err := client.PrepareImageUpload(ctx, name, mime, len(data))
		if err != nil {
			return "", err
		}
		if err := client.Upload(ctx, rel, mime, data); err != nil {
			return "", err
		}
		atts = append(atts, conversation.OutgoingImage{ID: id, Name: name, MimeType: mime, SizeBytes: len(data)})
		uploads = append(uploads, id)
	}
	if err := s.writeUploads(slot, uploads); err != nil {
		return "", err
	}
	sent, err := client.SendAttachments(ctx, s.config.Thread, requestID, slot.intent.Text, atts)
	if err != nil {
		if denied, _ := t3Refused(err); denied {
			return "", err
		}
		return "", errPictureUnread
	}
	return sent.MessageID, nil
}
