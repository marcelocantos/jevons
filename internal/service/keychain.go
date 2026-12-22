// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Secrets live in the login keychain, never in jevons.json. The T3 sign-in
// token is kept under keychainService with the T3 client id as its account;
// the Soniox key under sonioxService, account "soniox", when jevons.json sets
// soniox_keychain.
var keychainService = "com.canticode.jevons.t3"

const sonioxService, sonioxAccount = "com.canticode.jevons.soniox", "soniox"

// The Google speech key, when jevons.json sets speech_keychain.
const speechService, speechAccount = "com.canticode.jevons.speech", "google"

// A variable so a test can stand in for the tool; nothing else sets it.
var securityTool = "/usr/bin/security"

// errSecretNotFound is nothing kept, as opposed to a keychain that would not say.
var errSecretNotFound = errors.New("no such keychain item")

// secretNotFound is the security tool's exit status for errSecItemNotFound.
func secretNotFound(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 44
}

// Tokens and client ids are URL-safe text. Anything else is refused rather
// than quoted, so neither can break out of the keychain command.
var keychainChars = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]+$`)

func keychainSafe(s string) bool { return len(s) <= 8192 && keychainChars.MatchString(s) }

// storeSecret saves a secret. The command travels on standard input, so the
// secret never appears in an argument list another process can read.
func storeSecret(service, account, secret string) error {
	if !keychainSafe(account) || !keychainSafe(secret) {
		return errors.New("a secret this version cannot store")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, securityTool, "-i")
	cmd.Stdin = strings.NewReader(fmt.Sprintf("add-generic-password -U -s %q -a %q -l %q -w %q\n",
		service, account, "Jevons", secret))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil || stderr.Len() > 0 {
		return errors.New("could not save to the login keychain")
	}
	if got, err := loadSecret(service, account); err != nil || got != secret {
		return errors.New("the secret did not read back from the login keychain")
	}
	return nil
}

func loadSecret(service, account string) (string, error) {
	if !keychainSafe(account) {
		return "", errors.New("invalid keychain account in jevons.json")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, securityTool, "find-generic-password", "-s", service, "-a", account, "-w").Output()
	if secretNotFound(err) {
		return "", fmt.Errorf("nothing in the login keychain under %s; set it up again (%w)", service, errSecretNotFound)
	}
	if err != nil {
		return "", fmt.Errorf("could not read the login keychain under %s: %v", service, err)
	}
	return strings.TrimSpace(string(out)), nil
}
