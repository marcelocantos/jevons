// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"io"

	"github.com/marcelocantos/jevons/internal/voice"
)

// speech is "jevons speech check": it reads a reply on in and says whether
// the pad would speak it or, with a failing exit, which rule refuses it and
// whether the opening or a later paragraph breaks it. It needs no service
// and no JEVONS_HOME, and prints fixed text only, never a word of the
// reply: what is refused is often a secret.
func speech(args []string, in io.Reader, out io.Writer) error {
	if len(args) != 1 || args[0] != "check" {
		return errors.New("usage: jevons speech check < reply.md")
	}
	reply, err := io.ReadAll(in)
	if err != nil {
		return err
	}
	if _, rule := voice.Check(string(reply)); rule != "" {
		return errors.New("Not spoken. " + rule)
	}
	_, err = fmt.Fprintln(out, "Spoken.")
	return err
}
