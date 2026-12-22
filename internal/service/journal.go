// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// A journal is a private, append-only file of JSON records, one per line.
// A conversation's history grows for as long as the conversation lasts, so
// adding a record costs that record alone, and reading has no total size
// limit. (Whole-file state, written by save and read by readPrivate, is
// capped at 4 MiB; history kept that way stops the service from opening
// once it passes the cap.)
type journal struct{ path string }

// One record holds at most two 64 KiB message texts and their identifiers.
// The answer journal stores the question identity, never the card.
const journalRecordMax = 1 << 20

// errJournalTooLarge is a record the journal will not store. The file is
// unchanged.
var errJournalTooLarge = errors.New("journal record too large")

// journalAppendHook, when a test sets it, runs before each append. A
// non-nil error fails that append and leaves the file unchanged.
var journalAppendHook func() error

// load calls each for every record in order. A last record without its
// newline is a write that a crash cut short: it is removed so the next
// append starts on a clean line. Any other unreadable record is an error,
// never skipped.
func (j journal) load(each func(json.RawMessage) error) error {
	raw, err := readPrivateFile(j.path, 0)
	if err != nil {
		return err
	}
	good := 0
	for good < len(raw) {
		end := bytes.IndexByte(raw[good:], '\n')
		if end < 0 {
			if err := os.Truncate(j.path, int64(good)); err != nil {
				return err
			}
			return nil
		}
		line := raw[good : good+end]
		if !json.Valid(line) {
			return fmt.Errorf("%s: unreadable record at byte %d", filepath.Base(j.path), good)
		}
		if err := each(line); err != nil {
			return err
		}
		good += end + 1
	}
	return nil
}

// append adds one record. A failed write is cut back off the file, so a
// partial line never sits in front of a later record.
func (j journal) append(record any) error {
	return j.appendLimited(record, journalRecordMax)
}

// appendLimited is append with an explicit size. A choice or a receipt
// stays within journalRecordMax. A larger record is a recorded refusal.
func (j journal) appendLimited(record any, max int) error {
	if journalAppendHook != nil {
		if err := journalAppendHook(); err != nil {
			return err
		}
	}
	b, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if len(b) > max {
		return errJournalTooLarge
	}
	f, err := os.OpenFile(j.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	fi, err := f.Stat()
	if err == nil && (!fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0) {
		err = errors.New("expected a private Jevons file")
	}
	if err == nil {
		if _, err = f.Write(append(b, '\n')); err == nil {
			err = f.Sync()
		}
		if err != nil {
			_ = f.Truncate(fi.Size())
		}
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// adopt starts a journal from a whole-file record written by an earlier
// build, the first time the journal is opened. The earlier file is left
// where it is, unchanged, so a downgrade still finds it.
func (j journal) adopt(legacy string, records func([]byte) ([]any, error)) error {
	if _, err := os.Lstat(j.path); !os.IsNotExist(err) {
		return err
	}
	raw, err := readPrivateFile(legacy, 0)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	list, err := records(raw)
	if err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(legacy), err)
	}
	var buf bytes.Buffer
	for _, r := range list {
		b, err := json.Marshal(r)
		if err != nil {
			return err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	file, err := os.CreateTemp(filepath.Dir(j.path), ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(buf.Bytes()); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(file.Name(), j.path)
}
